package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ota/bootstate"
	"github.com/kario-os/kario/ui"
)

// readOnlyState has the stand-in say whether the state directory's file
// system is mounted read-only, for the rest of the test.
func readOnlyState(t *testing.T, ro bool) {
	t.Helper()
	saved := stateReadOnly
	stateReadOnly = func(string) bool { return ro }
	t.Cleanup(func() { stateReadOnly = saved })
}

// A start whose state directory is on a file system mounted read-only (the
// data partition mounted read-only, or on A/B not at all): the Shell tells
// the user, in Settings' name, once a boot: a restart in the same boot
// does not tell again, the next boot does. The marks of what it told are
// in the run directory, the data check's too (else its notice came again
// at every restart of the Shell). A writable state directory tells
// nothing.
func TestReadOnlyStorageTold(t *testing.T) {
	const boot = "6a0e1c2b-3d4f-4a5b-8c6d-7e8f9a0b1c2d"
	settings := []*App{{M: &Manifest{ID: healthApp, Name: "Settings"}}}
	started := func(c *Core) *Core {
		t.Helper()
		c.apps = settings
		time.Sleep(50 * time.Millisecond)
		for len(c.ev) > 0 {
			(<-c.ev)()
		}
		return c
	}
	setBootID(t, boot)

	readOnlyState(t, false)
	c := updateCore(t, "true")
	c.cfg.RunDir = t.TempDir()
	c.reportUpdate()
	if n := readOnlyNotice(started(c)); n != nil {
		t.Fatalf("writable, told: %+v", n)
	}

	readOnlyState(t, true)
	c = updateCore(t, "true")
	c.cfg.RunDir = t.TempDir()
	_ = os.WriteFile(filepath.Join(c.update.slots, bootstate.DataCheckFile), []byte("result=unrepaired\nboot="+boot+"\n"), 0o644)
	c.apps = settings
	c.reportUpdate()
	pumpUntil(t, c, func() bool { return readOnlyNotice(c) != nil && dataCheckNotice(c) != nil })
	if n := readOnlyNotice(c); n.Title != tr.T("The phone cannot save anything") ||
		n.Body != tr.T("Its storage could only be opened read-only as it started: what you change or save now is lost at the next restart. Restart the phone; if this happens again, back up what matters to you.") {
		t.Fatalf("notified %+v", n)
	}
	if _, err := os.Stat(filepath.Join(c.cfg.StateDir, "shell", "data-check-told")); err == nil {
		t.Fatal("the data check's mark was written into the read-only state directory")
	}
	again := started(restarted(t, c, ""))
	if n := readOnlyNotice(again); n != nil {
		t.Fatalf("told again in the same boot: %+v", n)
	}
	if n := dataCheckNotice(again); n != nil {
		t.Fatalf("the data check told again in the same boot: %+v", n)
	}
	next := restarted(t, c, "1d2c3b4a-0000-4000-8000-000000000002")
	next.apps = settings
	pumpUntil(t, next, func() bool { return readOnlyNotice(next) != nil })
}

// On a read-only state directory the saves that come back every half
// minute or minute while there is something new (data usage, screen time)
// are not tried: each would fail, log, and stay due.
func TestReadOnlyStorageNoSaves(t *testing.T) {
	readOnlyState(t, true)
	c := dataCore(t, "2026-11-20")
	c.cfg.RunDir = t.TempDir()
	c.tellReadOnly()
	saved := writeScreenTime
	tried := make(chan string, 4)
	writeScreenTime = func(path string, raw []byte, perm os.FileMode) error {
		tried <- path
		return saved(path, raw, perm)
	}
	t.Cleanup(func() {
		c.stime.w.flush(time.Minute)
		writeScreenTime = saved
	})
	c.addData("com.phone.store", mobile(1, 0))
	c.saveData(false)
	c.saveData(true)
	if _, err := os.Stat(c.dataPath()); err == nil {
		t.Fatal("data usage written")
	}
	if c.radios.data.dirty {
		t.Fatal("data usage still due")
	}
	c.stime.dirty = true
	c.saveScreenTime()
	c.stime.w.flush(time.Minute)
	select {
	case p := <-tried:
		t.Fatalf("screen time written to %s", p)
	default:
	}
	if c.stime.dirty {
		t.Fatal("screen time still due")
	}
}

// A change the user makes while the state directory is read-only (a
// setting, from Settings in front) is tried and lost at the next start: a
// toast says so once a boot, not at the second change nor after a restart
// of the Shell in the same boot. A request that writes nothing, the same
// change from an app not in front, and a writable state directory say
// nothing.
func TestReadOnlyChangeTold(t *testing.T) {
	setBootID(t, "6a0e1c2b-3d4f-4a5b-8c6d-7e8f9a0b1c2d")
	lost := tr.T("Changes are not kept: the phone's storage is read-only now; they are gone at the next restart")
	var toasts []string
	rig := func(ro bool, run string) (*Core, *App, *App) {
		t.Helper()
		readOnlyState(t, ro)
		c, store, _ := netCore(t, "2026-11-20")
		c.ime = &imeClient{keypad: ime.T9Pad}
		c.cfg.RunDir = run
		// What a phone that ran before saved at its first use (location's
		// grid, which settings.get makes on a fresh state directory) is
		// no change of the user's: made before the storage turns read-only.
		c.settingsGet()
		c.tellReadOnly()
		settings := c.appByID(appSettings)
		settings.M.Permissions = []string{ui.PermSystem}
		store.M.Permissions = append(store.M.Permissions, ui.PermSystem)
		c.fg = settings
		toasts = nil
		c.onToast = func(s string) { toasts = append(toasts, s) }
		return c, settings, store
	}
	request := func(c *Core, a *App, cap string, lock int) {
		t.Helper()
		raw, _ := json.Marshal(ui.SettingArgs{Key: ui.SettingAutoLock, Value: float64(lock)})
		c.broker.handle(a, ui.Msg{T: ui.MsgReq, Req: 1, Cap: cap, Args: raw})
		if m, ok := next(a); !ok || m.T != ui.MsgRes || m.Err != "" {
			t.Fatalf("%s from %s: %+v", cap, a.M.ID, m)
		}
	}

	c, settings, store := rig(false, t.TempDir())
	request(c, settings, ui.CapSettingsSet, 15)
	if len(toasts) != 0 || c.settings.AutoLock != 15 {
		t.Fatalf("writable: toasts %q, auto lock %d", toasts, c.settings.AutoLock)
	}

	run := t.TempDir()
	c, settings, store = rig(true, run)
	request(c, settings, ui.CapSettingsGet, 0)
	request(c, store, ui.CapSettingsSet, 30)
	if len(toasts) != 0 || c.settings.AutoLock != 30 {
		t.Fatalf("read-only, nothing written or not in front: toasts %q, auto lock %d", toasts, c.settings.AutoLock)
	}
	request(c, settings, ui.CapSettingsSet, 15)
	if len(toasts) != 1 || toasts[0] != lost {
		t.Fatalf("read-only, a setting changed: toasts %q", toasts)
	}
	c.showToast("Auto-lock: 15 seconds")
	if c.toast.body != lost {
		t.Fatalf("the app's own toast hid the warning: %q", c.toast.body)
	}
	c.toastEnds(c.toast.until.Add(time.Millisecond))
	if c.toast == nil || c.toast.body != "Auto-lock: 15 seconds" || len(toasts) != 2 {
		t.Fatalf("after the warning: %+v, toasts %q", c.toast, toasts)
	}
	request(c, settings, ui.CapSettingsSet, 60)
	if len(toasts) != 2 {
		t.Fatalf("read-only, a second change: toasts %q", toasts)
	}

	c, settings, _ = rig(true, run)
	request(c, settings, ui.CapSettingsSet, 30)
	if len(toasts) != 0 {
		t.Fatalf("read-only, the Shell restarted in the same boot: toasts %q", toasts)
	}
}

// A key on the Shell's own screens that saves (4 in the power menu, the
// battery saver) is told as well, and what the key shows itself comes
// after the warning.
func TestReadOnlyChangeToldOnAKey(t *testing.T) {
	setBootID(t, "6a0e1c2b-3d4f-4a5b-8c6d-7e8f9a0b1c2d")
	lost := tr.T("Changes are not kept: the phone's storage is read-only now; they are gone at the next restart")
	readOnlyState(t, true)
	c := menuCore(t)
	c.tellReadOnly()
	c.SetPower(Power{Level: 50})
	c.PowerKey(true)
	if _, ok := powerMenu(c); !ok {
		t.Fatal("a long press opened no power menu")
	}
	c.Key(Key{Name: KeyRunes, Runes: []rune("4")})
	if !c.settings.BatterySaver || c.toast == nil || c.toast.body != lost {
		t.Fatalf("4: battery saver %v, toast %+v", c.settings.BatterySaver, c.toast)
	}
	c.toastEnds(c.toast.until.Add(time.Millisecond))
	if c.toast == nil || c.toast.body != tr.T("Battery saver on") {
		t.Fatalf("after the warning: %+v", c.toast)
	}
}

func readOnlyNotice(c *Core) *ui.Notification {
	for _, n := range c.notifs {
		if n.app != nil && n.app.M.ID == healthApp && n.n.ID == ui.NotifReadOnly {
			return &n.n
		}
	}
	return nil
}
