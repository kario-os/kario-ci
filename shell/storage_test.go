package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The low level is 5% of the partition up to 500 MB, the full one 50 MB or
// half the low one; a level is left only with a quarter of it more free.
func TestStorageLevels(t *testing.T) {
	const mb, gb = 1 << 20, 1 << 30
	for _, tc := range []struct {
		free, total uint64
		before      int
		want        int
	}{
		{600 * mb, 16 * gb, storageOK, storageOK},
		{499 * mb, 16 * gb, storageOK, storageLow},
		{550 * mb, 16 * gb, storageLow, storageLow},
		{626 * mb, 16 * gb, storageLow, storageOK},
		{49 * mb, 16 * gb, storageOK, storageFull},
		{60 * mb, 16 * gb, storageFull, storageFull},
		{63 * mb, 16 * gb, storageFull, storageLow},
		{700 * mb, 16 * gb, storageFull, storageOK},
		{40 * mb, 1 * gb, storageOK, storageLow},
		{20 * mb, 1 * gb, storageOK, storageFull},
	} {
		if got := storageLevelOf(tc.free, tc.total, tc.before); got != tc.want {
			t.Errorf("%d MB free of %d MB after level %d: level %d, want %d", tc.free/mb, tc.total/mb, tc.before, got, tc.want)
		}
	}
}

// storageCore is dataCore with a state directory holding photos, an app's
// data and messages.
func storageCore(t *testing.T) *Core {
	t.Helper()
	c := dataCore(t, "2026-11-29")
	for p, n := range map[string]int{"media/photos/a.jpg": 3 << 20, "apps/com.example.x/data": 2 << 20, "smsd/log": 1 << 20, "shell/settings.json": 100} {
		p = filepath.Join(c.cfg.StateDir, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

// runEvents runs what comes to the main loop until a storage notice titled
// title is up, for at most wait; false when none is by then.
func runEvents(c *Core, title string, wait time.Duration) bool {
	end := time.After(wait)
	for {
		select {
		case f := <-c.ev:
			f()
			if n := dataNotifs(c, ui.NotifStorage); len(n) > 0 && n[0].Title == title {
				return true
			}
		case <-end:
			return false
		}
	}
}

// Low storage is notified once in Settings' name with what uses the most,
// full storage again saying what is refused; freeing space takes the
// notice away, without a reboot. A notice the user cleared stays away at
// that level, and a partition hovering at the line does not notify again.
func TestStorageNotice(t *testing.T) {
	i18n.SetLang("en")
	c := storageCore(t)
	const mb = 1 << 20
	c.SimulateStorage(400*mb, storageSimTotal)
	if c.StorageLevel() != storageLow {
		t.Fatalf("level %d", c.StorageLevel())
	}
	runEvents(c, "Storage running out", 5*time.Second)
	n := dataNotifs(c, ui.NotifStorage)
	if len(n) != 1 || n[0].Title != "Storage running out" || !strings.HasPrefix(n[0].Body, "400.0 MB free of 16.00 GB.") ||
		!strings.Contains(n[0].Body, "Using the most: Photos, videos and music 3.0 MB, Apps and their data 2.0 MB, Messages 1.0 MB.") {
		t.Fatalf("low: %+v", n)
	}
	if c.banner == nil {
		t.Fatal("no banner")
	}

	c.SimulateStorage(30*mb, storageSimTotal)
	runEvents(c, "Storage full", 5*time.Second)
	if n = dataNotifs(c, ui.NotifStorage); len(n) != 1 || n[0].Title != "Storage full" || !strings.Contains(n[0].Body, "apps are not installed until you free space") {
		t.Fatalf("full: %+v", n)
	}

	c.SimulateStorage(55*mb, storageSimTotal)
	if n = dataNotifs(c, ui.NotifStorage); c.StorageLevel() != storageFull || len(n) != 1 || n[0].Title != "Storage full" {
		t.Fatalf("hovering above the full level: level %d, %+v", c.StorageLevel(), n)
	}

	c.SimulateStorage(2000*mb, storageSimTotal)
	if n = dataNotifs(c, ui.NotifStorage); c.StorageLevel() != storageOK || len(n) != 0 {
		t.Fatalf("freed: level %d, %+v", c.StorageLevel(), n)
	}

	c.SimulateStorage(400*mb, storageSimTotal)
	if !runEvents(c, "Storage running out", 5*time.Second) {
		t.Fatal("low again: no notice")
	}
	c.notifs = nil
	c.SimulateStorage(450*mb, storageSimTotal)
	c.SimulateStorage(480*mb, storageSimTotal)
	if runEvents(c, "Storage running out", 200*time.Millisecond) {
		t.Fatalf("notified again at the same level: %+v", dataNotifs(c, ui.NotifStorage))
	}
}

// The partition is read off the state directory's file system, at most
// every storageEvery; a level the count of the use comes back after is
// not notified.
func TestStorageStatfs(t *testing.T) {
	i18n.SetLang("en")
	c := storageCore(t)
	free, read := uint64(100<<20), 0
	old := storageStatfs
	storageStatfs = func(dir string) (uint64, uint64, error) {
		if dir != c.cfg.StateDir {
			t.Errorf("read %s", dir)
		}
		read++
		return free, 8 << 30, nil
	}
	t.Cleanup(func() { storageStatfs = old })
	c.checkStorage()
	c.checkStorage()
	if read != 1 || c.StorageLevel() != storageLow {
		t.Fatalf("%d reads, level %d", read, c.StorageLevel())
	}
	free, c.storage.checked = 8<<30, time.Time{}
	c.checkStorage()
	runEvents(c, "Storage running out", 300*time.Millisecond)
	if n := dataNotifs(c, ui.NotifStorage); c.StorageLevel() != storageOK || len(n) != 0 {
		t.Fatalf("freed before the count came: level %d, %+v", c.StorageLevel(), n)
	}
}

// An app that does not fit with the system's reserve left is refused
// before anything is written, saying why; with space freed it installs.
func TestStorageRefusesInstall(t *testing.T) {
	c := loopCore(t, t.TempDir())
	raw, key := devPackage(t, filepath.Join(t.TempDir(), "devstore"), map[string]string{
		"manifest.json": `{"id": "com.example.big", "name": "Big", "runtime": "js", "version": "1.0"}`,
		"main.js":       `phone.ui.render({});`,
	})
	final := filepath.Join(c.cfg.StateDir, "packages", "com.example.big")
	install := func(free uint64) error {
		return c.onLoopThen(func(done func(error)) {
			c.settings.DeveloperMode = true
			if _, err := c.devTrust(key); err != nil {
				done(err)
				return
			}
			c.SimulateStorage(free, storageSimTotal)
			i18n.SetLang("en")
			c.devInstall(raw, func(_ string, err error) { done(err) })
		})
	}
	if err := install(storageFullBytes); err == nil || !strings.Contains(err.Error(), "Not enough storage: 50.0 MB free") {
		t.Fatalf("full: %v", err)
	}
	if _, err := os.Stat(final); !os.IsNotExist(err) {
		t.Fatalf("written while full: %v", err)
	}
	if err := install(1 << 30); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(final, "main.js")); err != nil {
		t.Fatal(err)
	}
}

// While smsd holds received messages it could not store, the SMS app
// notifies once that they wait for space, also when the shell learns it
// on subscribing; the notice goes once they are stored.
func TestSMSHeldNotice(t *testing.T) {
	i18n.SetLang("en")
	c := storageCore(t)
	msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages"}, out: make(chan outbound, 64)}
	c.apps = append(c.apps, msgs)
	held := func() []ui.Notification {
		var out []ui.Notification
		for _, n := range c.notifs {
			if n.app == msgs && n.n.ID == smsHeldNotif {
				out = append(out, n.n)
			}
		}
		return out
	}
	c.smsEvent(svc.SMSEvent{Event: svc.SMSEventHeld, Held: 1})
	if n := held(); len(n) != 1 || n[0].Title != "Messages waiting" || !strings.Contains(n[0].Body, "once you free some space") {
		t.Fatalf("held: %+v", n)
	}
	c.notifs = nil
	c.smsEvent(svc.SMSEvent{Event: svc.SMSEventHeld, Held: 2})
	if n := held(); len(n) != 0 {
		t.Fatalf("notified again: %+v", n)
	}
	c.smsUnnotified(svc.SMSUnnotifiedRes{Held: 2})
	c.smsEvent(svc.SMSEvent{Event: svc.SMSEventHeld})
	c.smsUnnotified(svc.SMSUnnotifiedRes{Held: 1})
	if n := held(); len(n) != 1 {
		t.Fatalf("held when subscribing: %+v", n)
	}
	c.smsEvent(svc.SMSEvent{Event: svc.SMSEventHeld})
	if n := held(); len(n) != 0 {
		t.Fatalf("stored: %+v", n)
	}
}

// Without room for a photo the system camera is not opened, and an app's
// picture is not offered for saving: both say why at once. Before, the
// viewfinder opened and the photo taken failed to save; media.save asked
// the user first. A small partition (QEMU's 256 MB) keeps its own full
// level, not 50 MB.
func TestStorageRefusesPhotos(t *testing.T) {
	c := loopCore(t, t.TempDir())
	total := uint64(storageSimTotal)
	try := func(free uint64, f func(a *App, reply func(any, error))) (err error, replied, overlay bool) {
		_ = c.onLoop(func() error {
			c.SimulateStorage(free, total)
			i18n.SetLang("en")
			before := len(c.overlays)
			f(c.appByID("com.test.sys"), func(_ any, e error) { err, replied = e, true })
			overlay = len(c.overlays) > before
			return nil
		})
		return err, replied, overlay
	}
	capture := func(a *App, reply func(any, error)) { c.capturePhoto(a, "", reply) }
	save := func(a *App, reply func(any, error)) { c.savePhoto(a, "", ui.MediaSaveArgs{Src: "gen:sunset"}, reply) }
	for name, f := range map[string]func(*App, func(any, error)){"camera.capture": capture, "media.save": save} {
		if err, replied, overlay := try(30<<20, f); !replied || err == nil || !strings.HasPrefix(err.Error(), "Not enough storage: 30.0 MB free") || overlay {
			t.Errorf("%s while full: replied %v, %v, overlay %v", name, replied, err, overlay)
		}
	}
	if _, _, overlay := try(1<<30, save); !overlay {
		t.Error("media.save with space: no question")
	}
	total = 256 << 20
	if err, _, overlay := try(20<<20, save); !overlay {
		t.Errorf("media.save with 20 of 256 MB free: %v", err)
	}
}

// What uses the space is counted by the state directory's top
// directories, the most first; the shell's own state is the system's.
func TestStorageUse(t *testing.T) {
	i18n.SetLang("en")
	c := storageCore(t)
	use := storageUse(c.cfg.StateDir)
	want := []storageShare{{"media", 3 << 20}, {"apps", 2 << 20}, {"messages", 1 << 20}, {"system", 100}}
	if len(use) != len(want) {
		t.Fatalf("%+v", use)
	}
	for i := range want {
		if use[i] != want[i] {
			t.Fatalf("%+v, want %+v", use, want)
		}
	}
}
