package shell

import (
	"encoding/json"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// usageWritten has t wait for c's record of the grants' use before its
// directories go: a capability call under a runtime permission and an
// app's records forgotten write it off the loop.
func usageWritten(t testing.TB, c *Core) {
	t.Cleanup(func() {
		if c.broker != nil && !c.broker.usageW.flush(raceScale*time.Minute) {
			t.Error("the permissions' use still being written")
		}
	})
}

func TestPermissionUsage(t *testing.T) {
	c := &Core{cfg: Config{StateDir: t.TempDir()}}
	b, err := newBroker(c)
	if err != nil {
		t.Fatal(err)
	}
	c.broker = b
	usageWritten(t, c)
	b.used("com.example.a", []string{ui.PermCamera, ui.PermNet})
	b.used("com.example.a", []string{ui.PermCamera})
	b.used("com.example.a/mini", []string{ui.PermLocation})
	if e := b.entry("com.example.a", "A", ui.PermCamera, permLabel(ui.PermCamera), "granted"); e.Uses != 2 || e.LastUsed == 0 {
		t.Fatalf("camera: %+v", e)
	}
	if _, ok := b.usage["com.example.a"][ui.PermNet]; ok {
		t.Fatal("an install-time permission was recorded")
	}
	if !b.usageW.flush(raceScale * time.Minute) {
		t.Fatal("the use still being written")
	}
	again, _ := newBroker(c)
	if e := again.entry("com.example.a/mini", "A mini", ui.PermLocation, permLabel(ui.PermLocation), "granted"); e.Uses != 1 {
		t.Fatalf("not kept across a restart: %+v", e)
	}
	again.forgetUsage("com.example.a")
	if !again.usageW.flush(raceScale * time.Minute) {
		t.Fatal("the forgotten use still being written")
	}
	if len(again.usage) != 0 {
		t.Fatalf("usage left after uninstall: %v", again.usage)
	}
	if third, _ := newBroker(c); len(third.usage) != 0 {
		t.Fatalf("usage back after a restart: %v", third.usage)
	}
}

// An app's call under a runtime permission goes on without waiting for the
// flash to take its use: that write goes off the loop. Settings' list of
// the permissions shows each use at once, from memory, while the write is
// held; the calls made meanwhile queue one write between them, which lands
// after it with the latest record, never overtaken by the older one; the
// file reads back as the memory holds it, and Shutdown waits for the
// writer. Before, every such call made two fsyncs on the loop (a cold
// dialer start makes two contacts.list before the keys typed go on;
// TestTheLoopWaitsForTheFlashOnlyForTheUser).
func TestAnAppUsesAGrantWithoutWaitingForTheFlash(t *testing.T) {
	app := func(id string, perm string) *App {
		return &App{M: &Manifest{ID: id, Name: id, Permissions: []string{perm}}, running: true, ready: true, out: make(chan outbound, appOutQueue)}
	}
	mail, settings := app("com.example.mail", ui.PermContacts), app(appSettings, ui.PermSystem)
	c, b := contactsRig(t, mail, settings)
	usageWritten(t, c)
	b.perms[mail.M.ID] = map[string]string{ui.PermContacts: "granted"}
	entered, held, wrote := make(chan struct{}, 4), make(chan struct{}), make(chan string, 4)
	release := sync.OnceFunc(func() { close(held) })
	saved := writeUsage
	writeUsage = func(path string, raw []byte, perm fs.FileMode) error {
		entered <- struct{}{}
		<-held
		wrote <- string(raw)
		return saved(path, raw, perm)
	}
	t.Cleanup(func() {
		release()
		writeUsage = saved
	})
	call := func(a *App, cap string) ui.Msg {
		t.Helper()
		var res ui.Msg
		done := make(chan struct{})
		go func() {
			b.handleFor(a, ui.Msg{T: ui.MsgReq, Req: 1, Cap: cap}, func(m ui.Msg, files []*os.File) {
				closeFiles(files)
				res = m
			})
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			release()
			<-done
			t.Fatalf("%s from %s waited for the use's write", cap, a.M.ID)
		}
		if res.T != ui.MsgRes || res.Err != "" {
			t.Fatalf("%s from %s: %+v", cap, a.M.ID, res)
		}
		return res
	}
	call(mail, ui.CapContacts)
	select {
	case <-entered:
	case <-time.After(raceScale * time.Minute):
		t.Fatal("the use is not being written")
	}
	const calls = 5
	for range calls - 1 {
		call(mail, ui.CapContacts)
	}
	var list []ui.PermEntry
	_ = json.Unmarshal(call(settings, ui.CapPermList).Data, &list)
	at := slices.IndexFunc(list, func(e ui.PermEntry) bool { return e.App == mail.M.ID && e.Perm == ui.PermContacts })
	if at < 0 || list[at].Uses != calls || list[at].LastUsed == 0 {
		t.Fatalf("Settings lists %+v", list)
	}
	release()
	if !b.usageW.flush(raceScale * time.Minute) {
		t.Fatal("the use's writes did not end")
	}
	close(wrote)
	var writes []string
	for w := range wrote {
		writes = append(writes, w)
	}
	if len(writes) != 2 || !strings.Contains(writes[0], `"count":1}`) || !strings.Contains(writes[1], `"count":5}`) {
		t.Fatalf("%d writes, want the first use and then the latest:\n%s", len(writes), strings.Join(writes, "\n"))
	}
	var onDisk map[string]map[string]*permUse
	if _, err := statefile.ReadJSON(b.usagePath(), &onDisk); err != nil || onDisk[mail.M.ID][ui.PermContacts] == nil ||
		*onDisk[mail.M.ID][ui.PermContacts] != *b.usage[mail.M.ID][ui.PermContacts] {
		t.Fatalf("on the disk %v, %v; in memory %v", onDisk, err, b.usage)
	}
	if !slices.ContainsFunc(c.stopWriters(), func(w stateWriter) bool { return w.name == "permission use" }) {
		t.Fatal("Shutdown does not wait for the use's writes")
	}
}

// A runtime permission granted beforehand in the manifest is the system
// image's to give: an installed app whose manifest carries one (an older
// installer let the field through) is asked as any other app.
func TestPresetGrantsOnlyForSystemApps(t *testing.T) {
	c := &Core{cfg: Config{StateDir: t.TempDir()}}
	b, err := newBroker(c)
	if err != nil {
		t.Fatal(err)
	}
	c.broker = b
	usageWritten(t, c)
	m := Manifest{ID: "com.example.cam", Permissions: []string{ui.PermCamera}, Granted: []string{ui.PermCamera}}
	if !b.holds(&App{M: &m}, ui.PermCamera) {
		t.Error("a system app's preset grant does not hold")
	}
	m.installed = true
	if b.holds(&App{M: &m}, ui.PermCamera) {
		t.Error("an installed app's preset grant holds")
	}
}
