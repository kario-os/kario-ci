package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/usbshare"
	"github.com/kario-os/kario/wipe"
	"github.com/kario-os/kario/wire"
)

// truncate cuts the file to half, as a write cut short by a power cut or a
// kill left it before state files were written whole.
func truncate(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw[:len(raw)/2], 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	raw, _ := json.Marshal(v)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// startPhone starts a Shell on root's state as the phone's next start does,
// with nothing answering for phone-keystored (it has not started yet, or
// cannot); with changes the configuration first.
func startPhone(t *testing.T, root string, with ...func(*Config)) (*Core, *bytes.Buffer) {
	t.Helper()
	run, err := os.MkdirTemp("", "statefiles-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	app := filepath.Join(root, "apps", "test.still")
	_ = os.MkdirAll(app, 0o755)
	if err := os.WriteFile(filepath.Join(app, "manifest.json"), []byte(`{"id":"test.still","name":"Still","exec":"none","permissions":["net"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	cfg := Config{W: 40, H: 24, AppsDir: filepath.Join(root, "apps"), AppBinDir: filepath.Join(root, "bin"), RunDir: run,
		StateDir: filepath.Join(root, "state"), FreezeAfter: -1, Log: io.MultiWriter(&logs, testLog(t))}
	for _, f := range with {
		f(&cfg)
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	return c, &logs
}

// A phone with a lock-screen PIN starts locked however lock.json was lost:
// cut short, removed, or written again without the PIN. Before, each
// started unlocked until phone-keystored answered, and stayed unlocked
// when it did not. Without a PIN a damaged lock.json starts unlocked, as
// before, and says so in the log.
func TestLockStartsLockedWithLockFileDamaged(t *testing.T) {
	for _, damage := range []string{"cut short", "removed", "rewritten"} {
		t.Run(damage, func(t *testing.T) {
			root := t.TempDir()
			state := filepath.Join(root, "state")
			ks, err := keystore.Open(state)
			if err != nil {
				t.Fatal(err)
			}
			if r, err := ks.SetLockPIN("", "2468"); err != nil || !r.OK {
				t.Fatalf("set PIN: %+v, %v", r, err)
			}
			lockFile := filepath.Join(state, "shell", "lock.json")
			writeJSONFile(t, lockFile, lockPrefs{Grace: 30, FingerUnlock: true, Secure: true})
			switch damage {
			case "cut short":
				truncate(t, lockFile)
			case "removed":
				_ = os.Remove(lockFile)
			case "rewritten":
				writeJSONFile(t, lockFile, lockPrefs{FingerUnlock: true})
			}
			c, _ := startPhone(t, root)
			if !c.Locked() || !c.secureLocked() {
				t.Fatalf("lock.json %s: locked %v, secure %v", damage, c.Locked(), c.secureLocked())
			}
		})
	}
	root := t.TempDir()
	lockFile := filepath.Join(root, "state", "shell", "lock.json")
	writeJSONFile(t, lockFile, lockPrefs{FingerUnlock: true})
	truncate(t, lockFile)
	c, logs := startPhone(t, root)
	if c.Locked() {
		t.Fatal("no PIN: started locked")
	}
	if !strings.Contains(logs.String(), "state: "+lockFile+": damaged") {
		t.Fatalf("not in the log:\n%s", logs)
	}
}

// phone-keystored's record of the lock-screen PIN damaged with its copy:
// phone-keystored starts, the phone starts locked and stays so (no PIN
// unlocks it), the lock screen says so and offers at once the erase a
// forgotten PIN gets after forgotAfter wrong ones, and the erase takes the
// record with the data. Before, phone-keystored did not start.
func TestLockWithThePINsRecordDamaged(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	ks, err := keystore.Open(c.cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := ks.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatalf("set PIN: %+v, %v", r, err)
	}
	lock := keystore.LockPath(c.cfg.StateDir)
	for _, p := range []string{lock, lock + statefile.Bak} {
		if _, err := os.Stat(p); err == nil {
			truncate(t, p)
		}
	}
	if ks, err = keystore.Open(c.cfg.StateDir); err != nil {
		t.Fatalf("phone-keystored does not start: %v", err)
	}
	c.cfg.RunDir = t.TempDir()
	c.broker.clients = map[string]*wire.Client{}
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.KeystoredSock), func(method string, params json.RawMessage) (any, error) {
		var p struct{ PIN string }
		_ = json.Unmarshal(params, &p)
		switch method {
		case keystore.MethodLockStatus:
			return ks.LockStatus(), nil
		case keystore.MethodLockVerify:
			return ks.VerifyLockPIN(p.PIN, 0)
		}
		return nil, errors.New("unknown method " + method)
	})
	c.startLock()
	rt.pump("phone-keystored's answer", func() bool { return c.lock.heard })
	if !c.secureLocked() || !c.lock.st.Damaged {
		t.Fatalf("locked %v, secure %v, %+v", c.Locked(), c.secureLocked(), c.lock.st)
	}
	damaged := tr.T("The lock-screen PIN's record is damaged: no PIN unlocks this phone.")
	c.openLockPad("", false)
	pad, _ := overlayOf[*lockPadOverlay](c)
	if lines, _, _ := pad.lines(c); !slices.Contains(lines, damaged) || !slices.Contains(lines, tr.T("# erases this phone and everything on it.")) {
		t.Fatalf("the pad says %q", lines)
	}
	rt.pin(pad, "2468")
	rt.pump("the key service", func() bool { return !pad.busy })
	if !c.secureLocked() || pad.note != damaged {
		t.Fatalf("the PIN: locked %v, %q", c.secureLocked(), pad.note)
	}
	pad.key(c, Runes("#"))
	o := rt.confirmShown()
	if !strings.Contains(o.text, tr.T("Erase this phone without its PIN?")) {
		t.Fatalf("confirmation %q", o.text)
	}
	o.key(c, Named(KeyEnter))
	rt.pump("the restart", func() bool { return rt.restarts == 1 })
	if wipe.Why(c.cfg.PersistDir) != wipe.FromLockScreen {
		t.Fatalf("request %q", wipe.Why(c.cfg.PersistDir))
	}
	rt.boot()
	if keystore.LockPINSet(c.cfg.StateDir) {
		t.Fatal("the damaged record outlived the erase")
	}
}

// installStoreApp puts an app installed from the store (or a computer)
// into the state.
func installStoreApp(t *testing.T, state, id string, perms ...string) {
	t.Helper()
	m, _ := json.Marshal(map[string]any{"id": id, "name": id, "exec": "none", "permissions": perms})
	dir := filepath.Join(state, "packages", id)
	_ = os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), m, 0o644); err != nil {
		t.Fatal(err)
	}
}

// A damaged perms.json grants nothing. Before, the Shell did not start at
// all. With the copy kept, its refusals stay and its grants do not; with
// neither file whole, installed apps lose the network and notifications as
// well, the system's own apps keep theirs.
func TestGrantsFromADamagedFile(t *testing.T) {
	for _, copyKept := range []bool{true, false} {
		t.Run(map[bool]string{true: "copy kept", false: "no copy"}[copyKept], func(t *testing.T) {
			root := t.TempDir()
			state := filepath.Join(root, "state")
			installStoreApp(t, state, "test.store", ui.PermCamera, ui.PermNet, ui.PermNotify)
			installStoreApp(t, state, "test.other", ui.PermNet)
			path := filepath.Join(state, "shell", "perms.json")
			raw, _ := json.Marshal(map[string]map[string]string{"test.store": {ui.PermCamera: "granted", ui.PermNotify: "denied"}, "test.other": {ui.PermNet: "wifi"}})
			if copyKept {
				if err := statefile.WriteKeep(path, raw, 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				writeJSONFile(t, path, json.RawMessage(raw))
			}
			truncate(t, path)
			c, _ := startPhone(t, root)
			store, other := c.appByID("test.store"), c.appByID("test.other")
			if store == nil || other == nil || !store.M.installed {
				t.Fatalf("apps %v %v", store, other)
			}
			if c.broker.holds(store, ui.PermCamera) {
				t.Error("the camera is granted")
			}
			want := map[string]map[string]string{"test.store": {ui.PermNotify: "denied"}, "test.other": {ui.PermNet: "wifi"}}
			if !copyKept {
				want = map[string]map[string]string{"test.store": {ui.PermNet: "denied", ui.PermNotify: "denied"}, "test.other": {ui.PermNet: "denied"}}
			}
			if !reflect.DeepEqual(c.broker.perms, want) {
				t.Errorf("perms %v, want %v", c.broker.perms, want)
			}
			if got := c.netState("test.still"); got != "granted" {
				t.Errorf("the system's app's network is %q", got)
			}
			var again map[string]map[string]string
			if _, err := statefile.ReadJSON(path, &again); err != nil || !reflect.DeepEqual(again, want) {
				t.Errorf("written again %v, %v", again, err)
			}
		})
	}
}

// A parent's daily limits and downtime outlive a damaged screen-time.json:
// they are read from the copy kept. Before, a damaged file read as none.
func TestScreenTimeLimitsSurviveADamagedFile(t *testing.T) {
	lt, _ := stCore(t)
	c := lt.c
	st := c.screenTime()
	st.Limits[appMessages] = 30
	st.Downtime = downtime{On: true, Start: 20 * 60, End: 7 * 60, Apps: []string{appDialer}}
	c.saveScreenTime()
	c.stime.w.flush(time.Minute)
	truncate(t, c.stPath())
	next, _ := stCore(t)
	next.c.cfg.StateDir = c.cfg.StateDir
	var logs bytes.Buffer
	next.c.log = log.New(&logs, "", 0)
	got := next.c.screenTime()
	if got.Limits[appMessages] != 30 || !reflect.DeepEqual(got.Downtime, st.Downtime) {
		t.Fatalf("limits %v, downtime %+v", got.Limits, got.Downtime)
	}
	if !strings.Contains(logs.String(), "read the copy kept of it") {
		t.Fatalf("not in the log:\n%s", logs.String())
	}
}

// The store's takedowns outlive a damaged revocations.json (from the copy
// kept); with neither whole, no installed app starts until the store's
// next list, the system's own still do. Before, a damaged list took
// nothing down.
func TestTakedownsSurviveADamagedFile(t *testing.T) {
	setup := func(t *testing.T) (*Core, []*App) {
		apps := []*App{{M: &Manifest{ID: "test.store", installed: true}}, {M: &Manifest{ID: "test.other", installed: true}}, {M: &Manifest{ID: "test.image"}}}
		c := &Core{log: log.New(io.Discard, "", 0), cfg: Config{StateDir: t.TempDir()}, apps: apps}
		raw, _ := json.Marshal(revocations{Issued: 100, Revoked: []pkg.Revoked{{App: "test.store", Reason: "malware"}}})
		if err := statefile.WriteKeep(c.revocationsPath(), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		truncate(t, c.revocationsPath())
		return c, apps
	}
	t.Run("copy kept", func(t *testing.T) {
		c, _ := setup(t)
		if !c.Revoked("test.store") || c.Revoked("test.other") || c.loadRevocations().Issued != 100 {
			t.Fatalf("store %v, other %v, %+v", c.Revoked("test.store"), c.Revoked("test.other"), c.loadRevocations())
		}
	})
	t.Run("neither whole", func(t *testing.T) {
		c, apps := setup(t)
		truncate(t, c.revocationsPath()+statefile.Bak)
		for _, a := range apps[:2] {
			err := c.verifyInstalled(a)
			if !c.Revoked(a.M.ID) || err == nil || err.Error() != tr.T("The store's list of apps taken down was lost: open the Store to fetch it again") {
				t.Fatalf("%s revoked %v, %v", a.M.ID, c.Revoked(a.M.ID), err)
			}
		}
		if c.Revoked("test.image") || c.verifyInstalled(apps[2]) != nil {
			t.Fatal("the system's own app is held")
		}
	})
}

// The anti-theft record in the persistent area and its mark in the data
// area are read from their copies when damaged, so the owner's phone is
// not locked, or locked to an unknown account; with neither copy of the
// record whole the phone still locks, as before.
func TestTheftRecordFromItsCopy(t *testing.T) {
	setup := func(t *testing.T) *Core {
		lt, _ := stCore(t)
		c := lt.c
		c.cfg.PersistDir = t.TempDir()
		c.theft.rec = &theftRecord{Account: "acct-1", Email: "o***r@example.com", Device: "dev-1", Token: "tok-1", Since: 1}
		if err := c.saveTheft(); err != nil {
			t.Fatal(err)
		}
		if err := statefile.WriteKeep(c.theftMarkPath(), []byte(`{"token":"tok-1"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		c.theft, c.overlays = theftShell{}, nil
		return c
	}
	for _, name := range []string{"record", "mark"} {
		t.Run(name+" cut short", func(t *testing.T) {
			c := setup(t)
			truncate(t, map[string]string{"record": c.theftPath(), "mark": c.theftMarkPath()}[name])
			c.startTheft()
			if c.theft.locked || !c.theft.armed || c.theft.rec.Email != "o***r@example.com" {
				t.Fatalf("locked %v, armed %v, %+v", c.theft.locked, c.theft.armed, c.theft.rec)
			}
		})
	}
	t.Run("neither whole", func(t *testing.T) {
		c := setup(t)
		truncate(t, c.theftPath())
		truncate(t, c.theftPath()+statefile.Bak)
		c.startTheft()
		if !c.theft.locked || c.theft.rec.Account != "?" {
			t.Fatalf("locked %v, %+v", c.theft.locked, c.theft.rec)
		}
	})
}

// Where slot-init found the persistent area lost after a repair of the
// data partition (slot-abl's persist_point leaves slots.lost beside where
// it was) and the data area's mark says the phone was bound, the Shell
// starts locked as when neither copy of the record is whole, its account
// not known, asks the server nothing, and keeps nothing in a persistent
// area made anew: no copy of the language, no factory reset's request.
// Before, it started unlocked on a new, empty one. A mark not whole (not
// JSON, no token, unreadable) locks as well. Without a mark no binding is
// known: the phone starts unlocked, the log says why, and nothing is kept
// in the persistent area all the same; before, it was locked as well, a
// phone never signed in to a Kario account too, and nothing released it.
// Without the note nothing changes.
func TestTheftLockWhenThePersistentAreaWasLost(t *testing.T) {
	start := func(t *testing.T, note string, mark func(path string) error) (*Core, *bytes.Buffer, string) {
		root := t.TempDir()
		persist := filepath.Join(root, "lib", "slots")
		if err := os.MkdirAll(filepath.Dir(persist), 0o755); err != nil {
			t.Fatal(err)
		}
		if note != "" {
			if err := os.WriteFile(persist+".lost", []byte(note), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if mark != nil {
			path := filepath.Join(root, "state", "shell", "antitheft.json")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := mark(path); err != nil {
				t.Fatal(err)
			}
		}
		c, logs := startPhone(t, root, func(cfg *Config) { cfg.PersistDir, cfg.AccountURL = persist, "https://accounts.kario.test" })
		return c, logs, persist
	}
	markOf := func(text string) func(string) error {
		return func(path string) error { return os.WriteFile(path, []byte(text), 0o600) }
	}
	keptNothing := func(t *testing.T, c *Core, persist string) {
		t.Helper()
		var refused error
		c.resetSetting(ui.SettingArgs{Key: ui.SettingFactoryReset}, func(err error) { refused = err })
		if refused == nil {
			t.Fatal("a factory reset was asked for")
		}
		c.applyLocale()
		for _, w := range c.stopWriters() {
			if !w.flush(5 * time.Second) {
				t.Fatalf("%s still being written after 5s", w.name)
			}
		}
		if _, err := os.Stat(persist); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("a persistent area was made anew: %v", err)
		}
		if _, err := os.Stat(persist + ".lost"); err != nil {
			t.Fatalf("the note went: %v", err)
		}
	}
	t.Run("lost, bound", func(t *testing.T) {
		c, logs, persist := start(t, "why=several\nfound=#12 #13\nboot=b1\n", markOf(`{"token":"tok-1"}`))
		th, ok := overlayOf[*theftOverlay](c)
		if !c.TheftLocked() || !ok || c.theft.rec == nil || c.theft.rec.Account != "?" || c.theft.rec.Locked != "lost" {
			t.Fatalf("locked %v, screen %v, record %+v", c.TheftLocked(), ok, c.theft.rec)
		}
		if want := "anti-theft lock: the persistent area was lost after a repair of the data partition (why=several found=#12 #13 boot=b1): the phone is locked"; !strings.Contains(logs.String(), want) {
			t.Fatalf("the log lacks %q:\n%s", want, logs)
		}
		lines, _, _ := th.lines(c)
		if want := tr.T("A repair of this phone's storage lost the folder that keeps its anti-theft lock, so it is locked as if erased without its owner's PIN. The Kario account it was signed in to, if any, is not known."); len(lines) != 1 || lines[0] != want {
			t.Fatalf("the screen says %q", lines)
		}
		if f := th.footer(); len(f) != 1 || f[0] != tr.T("Call key: emergency numbers only") {
			t.Fatalf("footer %q", f)
		}
		for _, k := range []Key{Named(KeyTab), Named(KeyEnter)} {
			th.note = ""
			th.key(c, k)
			if th.busy || !th.bad || th.note != tr.T("The Kario account this phone was bound to is not known: it cannot be released here") {
				t.Fatalf("%v: busy %v, note %q", k.Name, th.busy, th.note)
			}
		}
		keptNothing(t, c, persist)
	})
	t.Run("lost, never bound", func(t *testing.T) {
		c, logs, persist := start(t, "why=none\nfound=\nboot=b1\n", nil)
		mark := filepath.Join(c.cfg.StateDir, "shell", "antitheft.json")
		if _, ok := overlayOf[*theftOverlay](c); c.TheftLocked() || ok || c.theft.rec != nil {
			t.Fatalf("locked %v, screen %v, record %+v", c.TheftLocked(), ok, c.theft.rec)
		}
		if want := "anti-theft lock: the persistent area was lost after a repair of the data partition (why=none found= boot=b1), and the data area knows of no binding (no " + mark + "): the phone is not locked"; !strings.Contains(logs.String(), want) {
			t.Fatalf("the log lacks %q:\n%s", want, logs)
		}
		if strings.Contains(logs.String(), "the phone is locked") || c.cfg.PersistDir != "" {
			t.Fatalf("persistent area %q, log:\n%s", c.cfg.PersistDir, logs)
		}
		keptNothing(t, c, persist)
		if _, err := os.Stat(mark); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("a mark was made: %v", err)
		}
	})
	for name, mark := range map[string]func(string) error{
		"not JSON":   markOf(`{"tok`),
		"no token":   markOf(`{"token":""}`),
		"unreadable": func(path string) error { return os.Mkdir(path, 0o700) },
	} {
		t.Run("lost, the mark "+name, func(t *testing.T) {
			c, logs, persist := start(t, "why=several\nfound=#12 #13\nboot=b1\n", mark)
			th, ok := overlayOf[*theftOverlay](c)
			if !c.TheftLocked() || !ok || !th.lost || c.theft.rec == nil || c.theft.rec.Account != "?" {
				t.Fatalf("locked %v, screen %v, record %+v", c.TheftLocked(), ok, c.theft.rec)
			}
			if want := "anti-theft lock: the persistent area was lost after a repair of the data partition (why=several found=#12 #13 boot=b1): the phone is locked"; !strings.Contains(logs.String(), want) {
				t.Fatalf("the log lacks %q:\n%s", want, logs)
			}
			keptNothing(t, c, persist)
		})
	}
	t.Run("no note", func(t *testing.T) {
		c, _, persist := start(t, "", nil)
		if c.TheftLocked() || c.cfg.PersistDir != persist {
			t.Fatalf("locked %v, persistent area %q", c.TheftLocked(), c.cfg.PersistDir)
		}
	})
}

// The temporary file the VPN's writer before statefile made (.vpn-<digits>,
// the profiles with their private keys) and a Shell killed before the
// rename left goes as the next Shell starts, with a line in the log naming
// it; nothing else by a look-alike name does: a link, a directory, the
// same name in another directory, other names.
func TestOldVPNTemporaryFileGoesAtStart(t *testing.T) {
	root := t.TempDir()
	shellDir := filepath.Join(root, "state", "shell")
	elsewhere := filepath.Join(root, "state", "media")
	key := `{"profiles":[{"id":"p1","conf":"[Interface]\nPrivateKey = not-a-real-key\n"}]}`
	before := time.Now().Add(-time.Hour)
	leave := func(path string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(key), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, before, before); err != nil {
			t.Fatal(err)
		}
		return path
	}
	stale := leave(filepath.Join(shellDir, ".vpn-123456"))
	kept := []string{
		leave(filepath.Join(elsewhere, ".vpn-123456")),
		leave(filepath.Join(shellDir, ".vpn-notes")),
		leave(filepath.Join(shellDir, "vpn-123456")),
		leave(filepath.Join(shellDir, "vpn.json.123456")),
	}
	link := filepath.Join(shellDir, ".vpn-654321")
	if err := os.Symlink(kept[0], link); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(shellDir, ".vpn-777")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	_, logs := startPhone(t, root)
	if _, err := os.Lstat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s, left by a Shell killed in mid-save: %v", stale, err)
	}
	for _, p := range append(kept, link, dir) {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if raw, err := os.ReadFile(link); err != nil || string(raw) != key {
		t.Errorf("the file the link points to: %q, %v", raw, err)
	}
	var said []string
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.Contains(l, ".vpn-") || strings.Contains(l, "PrivateKey") {
			said = append(said, l)
		}
	}
	if len(said) != 1 || !strings.Contains(said[0], "removed "+stale) {
		t.Errorf("log lines about the VPN's temporary files: %q, want one naming %s and nothing of its content", said, stale)
	}
}

// Minor mode outlives a damaged minor.json: the parent's choices from the
// copy, or, with neither file there while phone-keystored's file of the
// parental PIN is, minor mode with the apps it allows at first. Before,
// the phone started out of minor mode until phone-keystored answered.
func TestMinorModeSurvivesADamagedFile(t *testing.T) {
	t.Run("copy kept", func(t *testing.T) {
		lt, _ := stCore(t)
		c := lt.c
		c.parental.p = &minorPolicy{On: true, Apps: []string{"com.phone.calc"}, Contacts: []minorContact{{Name: "Mum", Number: "+861"}}}
		c.saveMinor()
		truncate(t, c.minorPath())
		want := *c.parental.p
		c.parental.p = nil
		if got := c.minor(); !reflect.DeepEqual(*got, want) {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("lost with a parental PIN", func(t *testing.T) {
		lt, _ := stCore(t)
		c := lt.c
		ks, err := keystore.Open(c.cfg.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		if r, err := ks.SetParentPIN("", "1357"); err != nil || !r.OK {
			t.Fatalf("set the parental PIN: %+v, %v", r, err)
		}
		c.parental.p = nil
		if got := c.minor(); !got.On || len(got.Apps) == 0 {
			t.Fatalf("%+v", got)
		}
	})
}

// The app uids outlive a damaged uids.json; with neither whole none is
// given out (as before), rather than one that may be another app's.
func TestAppUIDsFromTheirCopy(t *testing.T) {
	c := &Core{log: log.New(io.Discard, "", 0), cfg: Config{StateDir: t.TempDir()}}
	a, err := c.appUID("test.a")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := c.appUID("test.b")
	path := filepath.Join(c.cfg.StateDir, "shell", "uids.json")
	truncate(t, path)
	if got := c.appUIDs(); got["test.a"] != a || got["test.b"] != b {
		t.Fatalf("for the firewall: %v", got)
	}
	if again, err := c.appUID("test.a"); err != nil || again != a {
		t.Fatalf("test.a again: %d, %v (was %d)", again, err, a)
	}
	if n, err := c.appUID("test.c"); err != nil || n == a || n == b {
		t.Fatalf("test.c: %d, %v (a %d, b %d)", n, err, a, b)
	}
	truncate(t, path)
	truncate(t, path+statefile.Bak)
	if n, err := c.appUID("test.d"); err == nil {
		t.Fatalf("neither whole: given %d", n)
	}
}

// The VPN's profiles and policies outlive a damaged vpn.json: the copy
// kept gives back the profiles with their keys, the always-on profile,
// the kill switch (holding from the start) and the per-app choice, and
// vpn.json is written whole again from it; both files are 0600, holding
// the keys. A save takes away the temporary file of vpn.json a killed
// writer left. With neither whole the Shell starts with no profiles, as
// with no file, and says so in the log. Before, vpn.json kept no copy and
// a damaged one read as no profiles: always-on and the kill switch off,
// the apps' packets around the tunnel.
func TestVPNSurvivesADamagedFile(t *testing.T) {
	c := vpnCore(t, &fakeVPN{})
	v := &c.vpn
	c.apps = []*App{{M: &Manifest{ID: "com.example.x", Name: "X", Permissions: []string{ui.PermNet}}}}
	a, err := c.vpnImportFile(vpnFile(t, c, "a.conf", vpnConf(true, "198.51.100.1:51820")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.vpnImportFile(vpnFile(t, c, "b.conf", vpnConf(true, "198.51.100.2:51820"))); err != nil {
		t.Fatal(err)
	}
	except := ui.VPNAppsExcept
	for _, args := range []ui.VPNArgs{{ID: a.ID, AlwaysOn: on(true)}, {KillSwitch: on(true)}, {Apps: &except}, {App: "com.example.x", Chosen: on(true)}} {
		if _, err := vpnSetCall(t, c, args); err != nil {
			t.Fatalf("vpn.set %+v: %v", args, err)
		}
	}
	vpnPump(t, c, "the always-on profile connected", c.vpnUp)
	stale := filepath.Join(filepath.Dir(v.path), ".vpn.json.4242.tmp")
	if err := os.WriteFile(stale, []byte(`{"profiles":[{"conf":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := v.save(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the temporary file a killed writer left: %v", err)
	}
	saved, _ := os.ReadFile(v.path)
	modes := func(when string) {
		t.Helper()
		for _, p := range []string{v.path, v.path + statefile.Bak} {
			raw, _ := os.ReadFile(p)
			if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 || !bytes.Equal(raw, saved) {
				t.Fatalf("%s: %s: %v, %v, the same as saved %v", when, filepath.Base(p), st, err, bytes.Equal(raw, saved))
			}
		}
	}
	modes("saved")
	truncate(t, v.path)
	var logs bytes.Buffer
	again := &Core{log: log.New(&logs, "", 0), cfg: c.cfg, ev: make(chan func(), 64)}
	again.loadVPN()
	st := &again.vpn.st
	if got, _ := json.Marshal(st); !bytes.Equal(got, saved) || len(st.Profiles) != 2 || st.AlwaysOn != a.ID || !st.KillSwitch ||
		st.Apps != except || !slices.Equal(st.Chosen, []string{"com.example.x"}) {
		t.Fatalf("read back:\n%s\nwant\n%s", got, saved)
	}
	if !strings.Contains(logs.String(), "state: "+v.path+" was damaged; read the copy kept of it") {
		t.Errorf("not in the log:\n%s", logs.String())
	}
	modes("written again")
	again.vpn.backend, again.vpn.kind, again.vpn.errs = &fakeVPN{}, "fake", map[string]string{}
	again.resumeVPN()
	if !again.vpnLockOn() || !again.vpnBlocking() {
		t.Fatalf("at the start: kill switch %v, blocking %v", again.vpnLockOn(), again.vpnBlocking())
	}
	vpnPump(t, again, "the always-on profile connected", func() bool { return again.vpnUp() && st.Active == a.ID })

	truncate(t, v.path)
	truncate(t, v.path+statefile.Bak)
	logs.Reset()
	next := &Core{log: log.New(&logs, "", 0), cfg: c.cfg}
	next.loadVPN()
	if st := next.vpn.st; len(st.Profiles) != 0 || st.AlwaysOn != "" || st.KillSwitch || len(st.Chosen) != 0 {
		t.Fatalf("neither whole: %+v", st)
	}
	if !strings.Contains(logs.String(), "state: "+v.path+": damaged") {
		t.Errorf("neither whole, not in the log:\n%s", logs.String())
	}
}

// watchSyncs replaces syncFile with one that notes the file synced, what
// it held and whether the index named the item then, and fails with fail.
func watchSyncs(t *testing.T, index, item string, fail *error) *[]string {
	var seen []string
	saved := syncFile
	t.Cleanup(func() { syncFile = saved })
	syncFile = func(p string) error {
		raw, _ := os.ReadFile(p)
		idx, _ := os.ReadFile(index)
		seen = append(seen, fmt.Sprintf("%s %q named=%v", filepath.Base(p), raw, bytes.Contains(idx, []byte(item))))
		if *fail != nil {
			return *fail
		}
		return saved(p)
	}
	return &seen
}

// A video taken into the gallery, from Files or from a computer over USB,
// is whole on the disk before the index names it: a power cut leaves the
// item with its whole file, or neither. A copy cut short is not listed,
// and the next start removes what it left. Before, the index could name
// a file still in the page cache (an empty or short video after the cut),
// and a computer's video was listed with an empty file before it came.
func TestVideoWholeBeforeTheIndexNamesIt(t *testing.T) {
	c := loopCore(t, t.TempDir())
	var lib usbshare.Library = usbLibrary{c}
	var dir string
	_ = c.onLoop(func() error { dir = c.media.dir; return nil })
	var fail error
	copyName := regexp.MustCompile(`^\.copy-[0-9]+ `)
	check := func(what string, seen *[]string, want string) {
		t.Helper()
		if len(*seen) != 1 || !copyName.MatchString((*seen)[0]) || !strings.HasSuffix((*seen)[0], want) {
			t.Errorf("%s: synced %q, want one copy %s", what, *seen, want)
		}
		*seen = nil
		if left, _ := filepath.Glob(filepath.Join(dir, libraryCopy)); len(left) != 0 {
			t.Errorf("%s: left %v", what, left)
		}
	}

	seen := watchSyncs(t, filepath.Join(dir, "index.json"), "Lake", &fail)
	src := filepath.Join(t.TempDir(), "lake.webm")
	_ = os.WriteFile(src, []byte("lake webm"), 0o600)
	var it *mediaItem
	if err := c.onLoop(func() (err error) { it, err = c.media.addVideo(src, "Lake", "webm", c.now()); return err }); err != nil {
		t.Fatal(err)
	}
	check("from Files", seen, `"lake webm" named=false`)
	if raw, _ := os.ReadFile(filepath.Join(dir, it.ID+".webm")); string(raw) != "lake webm" || it.Size != 9 {
		t.Fatalf("from Files: %q, size %d", raw, it.Size)
	}

	seen = watchSyncs(t, filepath.Join(dir, "index.json"), "Holiday", &fail)
	got, err := lib.Save("videos", "Holiday.webm", strings.NewReader("usb webm"))
	if err != nil {
		t.Fatal(err)
	}
	check("over USB", seen, `"usb webm" named=false`)
	var size int64
	_ = c.onLoop(func() error {
		for _, it := range c.media.items {
			if mediaFileName(it) == got {
				size = it.Size
			}
		}
		return nil
	})
	if size != 8 {
		t.Fatalf("over USB: %s of size %d", got, size)
	}

	seen = watchSyncs(t, filepath.Join(dir, "index.json"), "Cut", &fail)
	fail = syscall.EIO
	before, _ := os.ReadDir(dir)
	if _, err := lib.Save("videos", "Cut.webm", strings.NewReader("cut webm")); !errors.Is(err, syscall.EIO) {
		t.Fatalf("a copy that did not sync: %v", err)
	}
	check("a copy that did not sync", seen, `"cut webm" named=false`)
	fail = nil
	if after, _ := os.ReadDir(dir); len(after) != len(before) {
		t.Fatalf("a copy that did not sync left files: %d, were %d", len(after), len(before))
	}
	if idx, _ := os.ReadFile(filepath.Join(dir, "index.json")); bytes.Contains(idx, []byte("Cut")) {
		t.Fatal("a copy that did not sync is listed")
	}

	left := filepath.Join(dir, ".copy-123")
	_ = os.WriteFile(left, []byte("half a vid"), 0o600)
	var n int
	_ = c.onLoop(func() error { n = len(c.media.items); return nil })
	again := openMedia(dir, "", t.Logf)
	if _, err := os.Stat(left); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a copy cut short is still there at the next start: %v", err)
	}
	if len(again.items) != n {
		t.Fatalf("the next start lists %d items, were %d", len(again.items), n)
	}
}

// A photo or video a device switch brought is whole on the disk before the
// index of Files names it. Before, only the index was synced.
func TestSwitchedFileWholeBeforeTheIndexNamesIt(t *testing.T) {
	s := openFiles(filepath.Join(t.TempDir(), "files"), t.Logf)
	var fail error
	seen := watchSyncs(t, filepath.Join(s.dir, "index.json"), "IMG_1.jpg", &fail)
	_ = os.MkdirAll(s.dir, 0o700)
	staged := filepath.Join(s.dir, "0a1b.part")
	_ = os.WriteFile(staged, []byte("photo bytes"), 0o600)
	f, err := s.addPath("IMG_1.jpg", staged, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{`0a1b.part "photo bytes" named=false`}; !slices.Equal(*seen, want) {
		t.Fatalf("synced %q, want %q", *seen, want)
	}
	if raw, _ := os.ReadFile(s.path(f)); string(raw) != "photo bytes" {
		t.Fatalf("in Files: %q", raw)
	}
	if idx, _ := os.ReadFile(filepath.Join(s.dir, "index.json")); !bytes.Contains(idx, []byte("IMG_1.jpg")) {
		t.Fatal("not listed")
	}

	fail = syscall.EIO
	_ = os.WriteFile(staged, []byte("more bytes"), 0o600)
	if _, err := s.addPath("IMG_2.jpg", staged, "", time.Now()); !errors.Is(err, syscall.EIO) {
		t.Fatalf("a file that did not sync: %v", err)
	}
	if idx, _ := os.ReadFile(filepath.Join(s.dir, "index.json")); bytes.Contains(idx, []byte("IMG_2.jpg")) || len(s.Items) != 1 {
		t.Fatal("a file that did not sync is listed")
	}
}
