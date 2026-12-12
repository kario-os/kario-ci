package shell

import (
	"io"
	"io/fs"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// useWritten has t wait for c's app-use record before its directories go:
// an installed app brought to the front, a new one installed, the hourly
// check and a grant decided again write it off the loop.
func useWritten(t testing.TB, c *Core) {
	t.Cleanup(func() {
		if !c.useW.flush(raceScale * time.Minute) {
			t.Error("the app-use record still being written")
		}
	})
}

// An installed app not opened for three months loses its runtime grants,
// its mini-programs' too, and the user is told once; an app in use, a
// system app and the grants that are not runtime ones keep theirs.
func TestUnusedAppsLoseGrants(t *testing.T) {
	dir := t.TempDir()
	notes := &App{M: &Manifest{ID: "com.example.notes", Name: "Notes", installed: true}}
	maps := &App{M: &Manifest{ID: "com.example.maps", Name: "Maps", installed: true}}
	settings := &App{M: &Manifest{ID: healthApp, Name: "Settings"}}
	camera := &App{M: &Manifest{ID: "com.phone.camera", Name: "Camera"}}
	c := &Core{log: log.New(io.Discard, "", 0), cfg: Config{StateDir: dir}, apps: []*App{notes, maps, settings, camera}}
	useWritten(t, c)
	c.broker = &broker{c: c, path: filepath.Join(dir, "perms.json"), perms: map[string]map[string]string{
		"com.example.notes":      {ui.PermCamera: "granted", ui.PermLocation: "denied", ui.PermNet: "wifi"},
		"com.example.notes/mini": {ui.PermLocation: "granted"},
		"com.example.maps":       {ui.PermLocation: "granted"},
		"com.phone.camera":       {ui.PermCamera: "granted"},
	}}
	c.checkUnused()
	c.opened(maps)
	c.clockSkew = unusedAfter + time.Hour
	c.opened(maps)
	c.checkUnused()

	p := c.broker.perms
	if p["com.example.notes"][ui.PermCamera] != "" || p["com.example.notes/mini"][ui.PermLocation] != "" {
		t.Fatalf("unused app kept its grants: %v", p)
	}
	if p["com.example.notes"][ui.PermLocation] != "denied" || p["com.example.notes"][ui.PermNet] != "wifi" {
		t.Fatalf("a refusal or a network rule was undone: %v", p["com.example.notes"])
	}
	if p["com.example.maps"][ui.PermLocation] != "granted" || p["com.phone.camera"][ui.PermCamera] != "granted" {
		t.Fatalf("an app in use or a system app lost a grant: %v", p)
	}
	if len(c.notifs) != 1 || c.notifs[0].app != settings || c.notifs[0].n.ID != ui.NotifUnusedPerms {
		t.Fatalf("notifications %+v", c.notifs)
	}
	if e := c.broker.entry("com.example.notes", "Notes", ui.PermCamera, permLabel(ui.PermCamera), "ask"); e.Reset == 0 {
		t.Fatal("Settings does not show the grant was taken back")
	}
	c.clearReset("com.example.notes", ui.PermCamera)
	if c.resetAt("com.example.notes", ui.PermCamera) != 0 {
		t.Fatal("the mark stays after the user decided again")
	}
}

// An installed app comes to the front without waiting for the flash to
// take when it was last opened: that write goes off the loop, the next
// app's while it is held lands after it, never overtaken by the older
// record, and Shutdown waits for it. Before, every switch to an installed
// app made two fsyncs on the loop before its frame
// (TestTheLoopWaitsForTheFlashOnlyForTheUser).
func TestAnAppComesToTheFrontWithoutWaitingForTheFlash(t *testing.T) {
	c := menuCore(t)
	useWritten(t, c)
	notes := &App{M: &Manifest{ID: "com.example.notes", Name: "Notes", installed: true}}
	maps := &App{M: &Manifest{ID: "com.example.maps", Name: "Maps", installed: true}}
	c.apps = []*App{notes, maps}
	held, wrote := make(chan struct{}), make(chan string, 4)
	release := sync.OnceFunc(func() { close(held) })
	saved := writeUse
	writeUse = func(path string, raw []byte, perm fs.FileMode) error {
		<-held
		wrote <- string(raw)
		return saved(path, raw, perm)
	}
	t.Cleanup(func() {
		release()
		writeUse = saved
	})
	front := make(chan struct{})
	go func() {
		c.setForeground(notes)
		close(front)
	}()
	select {
	case <-front:
	case <-time.After(10 * time.Second):
		release()
		<-front
		t.Fatal("the app waited for its write to come to the front")
	}
	c.clockSkew = time.Hour
	c.setForeground(maps)
	if c.fg != maps {
		t.Fatal("the second app is not in front")
	}
	release()
	if !c.useW.flush(raceScale * time.Minute) {
		t.Fatal("the app-use writes did not end")
	}
	if first, second := <-wrote, <-wrote; strings.Contains(first, maps.M.ID) || !strings.Contains(second, maps.M.ID) {
		t.Fatalf("written out of order:\n%s\n%s", first, second)
	}
	var use appUse
	if _, err := statefile.ReadJSON(c.usePath(), &use); err != nil || use.Opened[maps.M.ID] != c.use.Opened[maps.M.ID] ||
		use.Opened[notes.M.ID] != c.use.Opened[notes.M.ID] {
		t.Fatalf("on the disk %+v, %v; in memory %+v", use, err, c.use)
	}
	if !slices.ContainsFunc(c.stopWriters(), func(w stateWriter) bool { return w.name == "app use" }) {
		t.Fatal("Shutdown does not wait for the app-use writes")
	}
}
