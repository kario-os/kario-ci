package shell

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/ota/bootstate"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// The boot whose data partition phone-initramfs checked and repaired after
// an unclean shutdown (its data check record names this boot): the shell
// tells the user once, in Settings' name; not again when it restarts in
// the same boot, nor in a later boot. A check that could not repair says
// so; a record of an earlier boot is not told.
func TestDataCheckTold(t *testing.T) {
	const boot = "0b6f1c2e-5d3a-4f7e-9a1b-2c3d4e5f6a7b"
	settings := []*App{{M: &Manifest{ID: healthApp, Name: "Settings"}}}
	quiet := func(c *Core) {
		t.Helper()
		c.apps = settings
		time.Sleep(50 * time.Millisecond)
		for len(c.ev) > 0 {
			(<-c.ev)()
		}
		if n := dataCheckNotice(c); n != nil {
			t.Fatalf("told: %+v", n)
		}
	}
	setBootID(t, boot)
	c := updateCore(t, "true")
	_ = os.WriteFile(filepath.Join(c.update.slots, bootstate.DataCheckFile), []byte("result=repaired\nboot="+boot+"\n"), 0o644)
	c.apps = settings
	c.reportUpdate()
	pumpUntil(t, c, func() bool { return dataCheckNotice(c) != nil })
	if n := dataCheckNotice(c); n.Title != tr.T("Some files were repaired") ||
		n.Body != tr.T("The phone switched off unexpectedly; its storage was checked and repaired as it started again.") {
		t.Fatalf("notified %+v", n)
	}
	quiet(restarted(t, c, ""))
	quiet(restarted(t, c, "1d2c3b4a-0000-4000-8000-000000000001"))

	c = updateCore(t, "true")
	_ = os.WriteFile(filepath.Join(c.update.slots, bootstate.DataCheckFile), []byte("result=unrepaired\nboot="+boot+"\n"), 0o644)
	c.apps = settings
	setBootID(t, boot)
	c.reportUpdate()
	pumpUntil(t, c, func() bool { return dataCheckNotice(c) != nil })
	if n := dataCheckNotice(c); n.Title != tr.T("The phone's storage has errors") {
		t.Fatalf("notified %+v", n)
	}
}

// On a full data partition the mark that the user was told does not fit
// in the state directory: it goes into the run directory, which the boot
// keeps, so a restart of the shell in the same boot does not tell again,
// and Settings › Storage still says when the user was told.
func TestDataCheckToldOnAFullDataPartition(t *testing.T) {
	const boot = "0b6f1c2e-5d3a-4f7e-9a1b-2c3d4e5f6a7b"
	setBootID(t, boot)
	c := updateCore(t, "true")
	c.cfg.RunDir = t.TempDir()
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	c.clockSkew = time.Until(at)
	_ = os.WriteFile(filepath.Join(c.update.slots, bootstate.DataCheckFile), []byte("result=repaired\nboot="+boot+"\n"), 0o644)
	old := writeDataCheckTold
	t.Cleanup(func() { writeDataCheckTold = old })
	writeDataCheckTold = func(path string, data []byte, perm fs.FileMode) error {
		if strings.HasPrefix(path, c.cfg.StateDir+string(filepath.Separator)) {
			return &fs.PathError{Op: "write", Path: path, Err: syscall.ENOSPC}
		}
		return old(path, data, perm)
	}
	c.apps = []*App{{M: &Manifest{ID: healthApp, Name: "Settings"}}}
	c.reportUpdate()
	pumpUntil(t, c, func() bool { return dataCheckNotice(c) != nil })
	if _, err := os.Stat(c.dataCheckTold()); err == nil {
		t.Fatalf("%s written on the full partition", c.dataCheckTold())
	}

	c2 := restarted(t, c, "")
	c2.apps = c.apps
	time.Sleep(50 * time.Millisecond)
	for len(c2.ev) > 0 {
		(<-c2.ev)()
	}
	if n := dataCheckNotice(c2); n != nil {
		t.Fatalf("told again by the shell restarted in the same boot: %+v", n)
	}
	if v := c2.storageView(); v.DataCheck == nil || v.DataCheck.At < at.Unix()-2 || v.DataCheck.At > at.Unix()+2 {
		t.Fatalf("Settings › Storage after the restart: %+v", v.DataCheck)
	}
}

// A device key phone-keystored made anew where there had been one (a
// repair of the data partition cleared the keystore's files) is told once,
// in Settings' name, at its first answer: neither a later answer nor a
// restart of the Shell tells again, and a key made anew once more does. A
// phone's first start tells nothing.
func TestRemadeToldOnce(t *testing.T) {
	shellState, run, state := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "phone")
	var ks atomic.Pointer[keystore.Store]
	open := func() {
		t.Helper()
		s, err := keystore.Open(state)
		if err != nil {
			t.Fatal(err)
		}
		ks.Store(s)
	}
	lose := func() {
		t.Helper()
		for _, rel := range []string{"keystore/device.key", "keystore/device-sm2.key"} {
			if err := os.Remove(filepath.Join(state, rel)); err != nil {
				t.Fatal(err)
			}
		}
		open()
	}
	open()
	go wire.Serve(filepath.Join(run, svc.KeystoredSock), func(method string, _ json.RawMessage) (any, error) {
		if method == keystore.MethodLockStatus {
			return ks.Load().LockStatus(), nil
		}
		return nil, errors.New("unknown method " + method)
	})
	// start starts a Shell on the same state and run directories: the
	// notices it posted of a key made anew.
	start := func() (*Core, []*notif) {
		t.Helper()
		lt, _ := stCore(t)
		c := lt.c
		c.cfg.StateDir, c.cfg.RunDir = shellState, run
		c.broker.clients = map[string]*wire.Client{}
		c.startLock()
		lt.pump("phone-keystored's answer", func() bool { return c.lock.heard })
		return c, remadeNotices(c)
	}
	if _, told := start(); len(told) != 0 {
		t.Fatalf("a first start told %+v", told[0].n)
	}
	lose()
	id := ks.Load().LockStatus().Remade
	c, told := start()
	if id == "" || len(told) != 1 || told[0].app.M.ID != healthApp || told[0].n.Title != tr.T("The device's keys and certificates were made anew") ||
		noticePage(told[0].n.ID) != "storage" {
		t.Fatalf("the key made anew (%q): %d notices %+v", id, len(told), told)
	}
	if raw, err := os.ReadFile(filepath.Join(shellState, "shell", "identity-told")); err != nil || strings.TrimSpace(string(raw)) != id {
		t.Fatalf("the mark: %q %v", raw, err)
	}
	answered := false
	c.lockRefresh(func() { answered = true })
	pumpUntil(t, c, func() bool { return answered })
	if n := len(remadeNotices(c)); n != 1 {
		t.Fatalf("a later answer told again: %d notices", n)
	}
	if _, told := start(); len(told) != 0 {
		t.Fatalf("a restarted Shell told again: %+v", told[0].n)
	}
	lose()
	if _, told := start(); len(told) != 1 || ks.Load().LockStatus().Remade == id {
		t.Fatalf("a key made anew once more: %d notices", len(told))
	}
}

func remadeNotices(c *Core) []*notif {
	var told []*notif
	for _, n := range c.notifs {
		if n.n.ID == ui.NotifIdentity {
			told = append(told, n)
		}
	}
	return told
}

func dataCheckNotice(c *Core) *ui.Notification {
	for _, n := range c.notifs {
		if n.app != nil && n.app.M.ID == healthApp && n.n.ID == ui.NotifDataCheck {
			return &n.n
		}
	}
	return nil
}
