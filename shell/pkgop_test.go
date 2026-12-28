package shell

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// here is a loopStep that runs each step where the operation runs: for a
// test whose goroutine is the loop, or that runs none.
func here(f func()) bool {
	f()
	return true
}

// unpackHere installs p, checked as m, on the test's goroutine.
func (c *Core) unpackHere(p *pkg.Package, m *Manifest) error {
	_, err := c.unpack(here, p, adsFound{}, func() (*Manifest, error) { return m, nil })
	return err
}

// removeHere uninstalls a on the test's goroutine.
func (c *Core) removeHere(a *App) { c.remove(here, a) }

// installVia installs p as the installer does, from a test whose loop runs
// on a goroutine of its own (runLoop), and waits for it.
func installVia(c *Core, p *pkg.Package) error {
	return c.onLoopThen(func(done func(error)) {
		c.install(p, func() (*Manifest, error) { return c.checkPackage(p) }, func(_ *Manifest, err error) { done(err) })
	})
}

// removeVia uninstalls the app id as the installer does, from a test whose
// loop runs on a goroutine of its own, and waits for it.
func removeVia(c *Core, id string) {
	_ = c.onLoopThen(func(done func(error)) { c.removeApp(c.appByID(id), func(bool) { done(nil) }) })
}

// startInstall starts installing p as the installer does, from a test whose
// loop runs on a goroutine of its own; the channel has how it went.
func startInstall(c *Core, p *pkg.Package) <-chan error {
	done := make(chan error, 1)
	c.Post(func() {
		c.install(p, func() (*Manifest, error) { return c.checkPackage(p) }, func(_ *Manifest, err error) { done <- err })
	})
	return done
}

// finished waits for an operation started so.
func finished(t *testing.T, done <-chan error, what string) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	case <-time.After(raceScale * time.Minute):
		t.Fatalf("%s did not finish", what)
	}
}

// heldSyncs holds the installs' and uninstalls' syncs (syncTree, syncDir)
// of the paths it picks: each says so on entered, then waits for free.
type heldSyncs struct {
	entered chan string
	release chan struct{}
	once    sync.Once
}

// holdSyncs holds from now on the syncs of the paths pick picks, until free
// or the test's end, whose cleanup waits for the operations under way
// before it puts the syncs back.
func holdSyncs(t *testing.T, c *Core, pick func(path string) bool) *heldSyncs {
	t.Helper()
	h := &heldSyncs{entered: make(chan string, 16), release: make(chan struct{})}
	savedTree, savedDir := syncTree, syncDir
	wait := func(path string) {
		if !pick(path) {
			return
		}
		select {
		case h.entered <- path:
		default:
		}
		<-h.release
	}
	syncTree = func(dir string) error {
		wait(dir)
		return savedTree(dir)
	}
	syncDir = func(dir string) {
		wait(dir)
		savedDir(dir)
	}
	t.Cleanup(func() {
		h.free()
		c.pkgs.w.flush(raceScale * time.Minute)
		syncTree, syncDir = savedTree, savedDir
	})
	return h
}

func (h *heldSyncs) free() { h.once.Do(func() { close(h.release) }) }

// held waits until a sync is held.
func (h *heldSyncs) held(t *testing.T, what string) {
	t.Helper()
	select {
	case <-h.entered:
	case <-time.After(raceScale * time.Minute):
		t.Fatalf("%s: no sync was held", what)
	}
}

// loopTurnWait is how long loopTurns gives the loop for a turn: far more
// than a loaded machine takes, far less than forever.
const loopTurnWait = 5 * time.Second

// loopTurns fails t unless the loop, on a goroutine of its own, takes a
// few closures in a row, each within loopTurnWait.
func loopTurns(t *testing.T, c *Core, what string) {
	t.Helper()
	for range 5 {
		turned := make(chan struct{})
		c.Post(func() { close(turned) })
		select {
		case <-turned:
		case <-time.After(loopTurnWait):
			t.Fatalf("%s: the loop has not turned for %v", what, loopTurnWait)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// devPackageBy is devPackage signed by another developer of the same
// development store.
func devPackageBy(t *testing.T, developer, storeDir string, files map[string]string, exec ...string) []byte {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		mode := os.FileMode(0o644)
		if slices.Contains(exec, name) {
			mode = 0o755
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	store, err := pkg.DevStore(storeDir, filepath.Join(storeDir, "trust"))
	if err != nil {
		t.Fatal(err)
	}
	dev, err := pkg.DevDeveloper(filepath.Join(storeDir, "developers"), developer, store)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := pkg.Build(dir, dev)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// opened is the package raw as the installer opens it, developer mode on
// and the development store of key trusted.
func opened(t *testing.T, c *Core, key string, raw []byte) *pkg.Package {
	t.Helper()
	var p *pkg.Package
	if err := c.onLoop(func() error {
		c.settings.DeveloperMode = true
		if _, err := c.devTrust(key); err != nil {
			return err
		}
		var err error
		p, err = pkg.Open(raw, c.storeRoots())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return p
}

// leftIn lists what an install or uninstall of id left in dir beside the
// app's own directory.
func leftIn(dir, id string) []string {
	var out []string
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), id+".") {
			out = append(out, e.Name())
		}
	}
	return out
}

// Installing, updating and uninstalling sync their files off the loop:
// with those syncs held the loop goes on, the apps stay as they were until
// the operation is done, and then they are as they would be without the
// hold. Before, all of it ran on the loop, which stood still until the
// disk was done: seconds on slow flash or beside a busy disk (an uninstall
// held it about 3 s there, wt-rigmemdisk's report).
func TestInstallsLeaveTheLoopFree(t *testing.T) {
	c := loopCore(t, t.TempDir())
	store := filepath.Join(t.TempDir(), "devstore")
	const id = "com.example.offloop"
	packages := filepath.Join(c.cfg.StateDir, "packages")
	version := func() (v string, listed bool) {
		_ = c.onLoop(func() error {
			if a := c.appByID(id); a != nil {
				v, listed = a.M.Version, true
			}
			return nil
		})
		return v, listed
	}
	newTree := func(p string) bool { return strings.HasPrefix(filepath.Base(p), id+".new-") }
	ofPackages := func(p string) bool { return p == packages }
	for _, step := range []struct {
		name, version string
		pick          func(string) bool
	}{
		{"install", "1.0", newTree},
		{"update", "2.0", ofPackages},
		{"uninstall", "", ofPackages},
	} {
		was, wasListed := version()
		h := holdSyncs(t, c, step.pick)
		var done <-chan error
		if step.version != "" {
			raw, key := devPackage(t, store, map[string]string{
				"manifest.json": `{"id": "` + id + `", "name": "Off", "runtime": "js", "version": "` + step.version + `"}`,
				"main.js":       `phone.ui.render({});`,
			})
			done = startInstall(c, opened(t, c, key, raw))
		} else {
			removed := make(chan error, 1)
			c.Post(func() { c.removeApp(c.appByID(id), func(bool) { removed <- nil }) })
			done = removed
		}
		h.held(t, step.name)
		loopTurns(t, c, step.name)
		if v, listed := version(); v != was || listed != wasListed {
			t.Errorf("%s: with its sync held the app is %q (listed %v), want %q (%v) until it is done", step.name, v, listed, was, wasListed)
		}
		h.free()
		finished(t, done, step.name)
		switch v, listed := version(); {
		case step.version != "" && (!listed || v != step.version):
			t.Fatalf("%s: the app is %q (listed %v) once done, want %s", step.name, v, listed, step.version)
		case step.version == "" && listed:
			t.Fatalf("%s: the app is still listed once done", step.name)
		}
		if left := leftIn(packages, id); len(left) > 0 {
			t.Errorf("%s: left in packages/: %v", step.name, left)
		}
	}
	if _, err := os.Stat(filepath.Join(packages, id)); !os.IsNotExist(err) {
		t.Errorf("the code outlived the uninstall: %v", err)
	}
}

// The Shell's own syncs in an update or an uninstall do not use up the
// grace of the app it asks to end: the grace starts once they are done.
// With them taking longer than the grace and the app's write held, the
// app still ends by itself once its write goes on. Before, the grace
// started with the ask and the app was killed during the Shell's syncs
// (TestUninstallAsksTheAppToEnd failed so with the rig's state beside a
// busy disk).
func TestInstallsLeaveTheAppItsWholeGrace(t *testing.T) {
	for _, op := range []string{"update", "uninstall"} {
		t.Run(op, func(t *testing.T) {
			const id = "com.example.store"
			r := storeRig(t, map[string]string{})
			r.install(id, "1.0")
			a := r.open(id)
			r.saved(a, "a", "b")
			packages, saved := r.c.packagesDir(), syncDir
			defer func() { syncDir = saved }()
			syncDir = func(dir string) {
				if dir == packages {
					time.Sleep(endGrace + 500*time.Millisecond)
				}
				saved(dir)
			}
			pid := a.proc.Pid
			if op == "update" {
				r.install(id, "2.0")
			} else {
				r.uninstall(a)
			}
			r.pump(100 * time.Millisecond)
			if !processAlive(pid) || strings.Contains(r.shellLog(), id+": still running") {
				t.Fatalf("the app, its write held, was killed during the Shell's own syncs; exit %q", r.exit(id))
			}
			r.finishedWriting(a, 500*time.Millisecond)
			if got := r.stored(id); op == "update" && got != "b" {
				t.Fatalf("storage %q after the update, want the acknowledged %q", got, "b")
			}
		})
	}
}

// While an update replaces an app's code, the app does not start: a launch
// waits on the screen for the new version, and a push that would start it
// in the background starts the new version once it is in place. Before,
// the loop could take neither until the update was done.
func TestUpdateHoldsTheAppsStart(t *testing.T) {
	ph := newCutPhone(t)
	c, _ := ph.start(true)
	open := func(version string) *pkg.Package {
		t.Helper()
		raw := ph.pkg(version)
		var p *pkg.Package
		if err := c.onLoop(func() error {
			var err error
			p, err = pkg.Open(raw, c.storeRoots())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ofPackages := func(p string) bool { return p == ph.packages() }
	finished(t, startInstall(c, open("1.0")), "installing 1.0")
	var a *App
	_ = c.onLoop(func() error { a = c.appByID(cutID); return nil })

	h := holdSyncs(t, c, ofPackages)
	done := startInstall(c, open("2.0"))
	h.held(t, "the update to 2.0")
	loopTurns(t, c, "the update to 2.0")
	var running, front bool
	_ = c.onLoop(func() error {
		c.Launch(a, "")
		running, front = a.running, c.fg == a
		return nil
	})
	if running || !front {
		t.Fatalf("launched during the update: running %v, on the screen %v; want it waiting on the screen", running, front)
	}
	h.free()
	finished(t, done, "the update to 2.0")
	until(t, c, "the page of 2.0", func() bool { return a.ready && title(a) == "v2.0" })

	h = holdSyncs(t, c, ofPackages)
	done = startInstall(c, open("3.0"))
	h.held(t, "the update to 3.0")
	loopTurns(t, c, "the update to 3.0")
	until(t, c, "2.0 ended for the update", func() bool { return !a.running })
	_ = c.onLoop(func() error {
		c.GoHome()
		c.deliverBackground(a, ui.Msg{T: ui.MsgEvent, Event: ui.EventPush, Value: `{"id":"p1"}`}, pushWakeBudget, true, "push p1")
		running = a.running
		return nil
	})
	if running {
		t.Fatal("a push started the app during the update")
	}
	h.free()
	finished(t, done, "the update to 3.0")
	until(t, c, "3.0 started in the background for the push", func() bool {
		return a.ready && c.fg != a && len(a.pushQ) == 0 && title(a) == "v3.0"
	})
}

// Installs and uninstalls take turns, each checked when its turn comes: an
// update asked for during the app's first install goes in after it, a
// package of the same id by another developer is refused as an update
// (asked for before the first was in place it looked like a first install),
// and an uninstall asked for during an update removes the updated app.
// Before, the loop could take none of them until the install was done.
func TestPackageOperationsTakeTurns(t *testing.T) {
	c := loopCore(t, t.TempDir())
	store := filepath.Join(t.TempDir(), "devstore")
	const id = "com.example.turns"
	packages := filepath.Join(c.cfg.StateDir, "packages")
	files := func(version string) map[string]string {
		return map[string]string{
			"manifest.json": `{"id": "` + id + `", "name": "Turns", "runtime": "js", "version": "` + version + `"}`,
			"main.js":       `phone.ui.render({});`,
		}
	}
	raw1, key := devPackage(t, store, files("1.0"))
	raw2, _ := devPackage(t, store, files("2.0"))
	raw3, _ := devPackage(t, store, files("3.0"))
	p1, p2, p3 := opened(t, c, key, raw1), opened(t, c, key, raw2), opened(t, c, key, raw3)
	p9 := opened(t, c, key, devPackageBy(t, "Other Developer", store, files("9.0")))
	type result struct {
		what string
		err  error
	}
	results := make(chan result, 8)
	start := func(what string, p *pkg.Package) {
		c.Post(func() {
			c.install(p, func() (*Manifest, error) { return c.checkPackage(p) }, func(_ *Manifest, err error) { results <- result{what, err} })
		})
	}
	next := func(want string) error {
		t.Helper()
		select {
		case r := <-results:
			if r.what != want {
				t.Fatalf("%s done next, want %s", r.what, want)
			}
			return r.err
		case <-time.After(raceScale * time.Minute):
			t.Fatalf("%s did not finish", want)
			return nil
		}
	}
	version := func() (v string) {
		_ = c.onLoop(func() error {
			if a := c.appByID(id); a != nil {
				v = a.M.Version
			}
			return nil
		})
		return v
	}

	h := holdSyncs(t, c, func(p string) bool { return strings.HasPrefix(filepath.Base(p), id+".new-") })
	start("1.0", p1)
	h.held(t, "the first install")
	loopTurns(t, c, "the first install")
	start("9.0 by another developer", p9)
	start("2.0", p2)
	if v := version(); v != "" {
		t.Fatalf("listed as %s before its code is in place", v)
	}
	h.free()
	if err := next("1.0"); err != nil {
		t.Fatal(err)
	}
	if err := next("9.0 by another developer"); err == nil || !strings.Contains(err.Error(), "same developer") {
		t.Fatalf("another developer's package of the same id, queued behind the first install: %v", err)
	}
	if err := next("2.0"); err != nil {
		t.Fatal(err)
	}
	if v := version(); v != "2.0" {
		t.Fatalf("version %q after the queued update, want 2.0", v)
	}

	h = holdSyncs(t, c, func(p string) bool { return p == packages })
	start("3.0", p3)
	h.held(t, "the update to 3.0")
	loopTurns(t, c, "the update to 3.0")
	c.Post(func() {
		c.removeApp(c.appByID(id), func(removed bool) { results <- result{"uninstall", map[bool]error{false: os.ErrNotExist}[removed]} })
	})
	h.free()
	if err := next("3.0"); err != nil {
		t.Fatal(err)
	}
	if err := next("uninstall"); err != nil {
		t.Fatalf("the uninstall queued behind the update: %v", err)
	}
	if v := version(); v != "" {
		t.Fatalf("still listed as %s after the queued uninstall", v)
	}
	if left := append(leftIn(packages, id), leftIn(filepath.Join(c.cfg.StateDir, "apps"), id)...); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	if _, err := os.Stat(filepath.Join(packages, id)); !os.IsNotExist(err) {
		t.Errorf("the code outlived the uninstall: %v", err)
	}
}

// An installed app's own order counts for nothing: installed after the
// bank's wallet, an app whose manifest asks for order -1 still comes after
// it, in the card order nfcd keeps too, and so once the Shell starts
// again; the system image's apps come first whatever their order. Before,
// the apps went by every manifest's order, and aaa.evil's card went ahead
// of the bank's.
func TestInstalledAppsKeepTheirInstallOrder(t *testing.T) {
	ph := newCutPhone(t)
	const card = `"permissions": ["nfc"], "nfc": [{"id": "visa", "category": "payment", "description": "Visa", "aids": ["A0000000031010"]}]`
	files := func(id, order string) map[string]string {
		return map[string]string{
			"manifest.json": `{"id": "` + id + `", "name": "Pay", "exec": "app", "version": "1.0"` + order + `, ` + card + `}`,
			"app":           "#!/bin/sh\nexec cat <&3 >/dev/null\n",
		}
	}
	cards := func(c *Core) []string {
		var apps []string
		for _, k := range c.nfcPolicy().Cards {
			apps = append(apps, k.App)
		}
		return apps
	}
	c, _ := ph.start(false)
	bank, _ := devPackage(t, ph.root, files("com.bank.wallet", ""), "app")
	evil := devPackageBy(t, "Evil Developer", ph.root, files("aaa.evil", `, "order": -1`), "app")
	for _, raw := range [][]byte{bank, evil} {
		p, err := pkg.Open(raw, c.storeRoots())
		if err != nil {
			t.Fatal(err)
		}
		m, err := c.checkPackage(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.unpackHere(p, m); err != nil {
			t.Fatal(err)
		}
	}
	if got := cards(c); len(got) != 2 || got[0] != "com.bank.wallet" {
		t.Fatalf("the cards' apps after the installs: %v, want the bank's first", got)
	}
	image := filepath.Join(ph.root, "apps", "pay")
	if err := os.MkdirAll(image, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(image, "manifest.json"), []byte(`{"id": "com.test.pay", "name": "Pay", "exec": "true", "order": 90, `+card+`}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c, _ = ph.start(false)
	if got, want := cards(c), []string{"com.test.pay", "com.bank.wallet", "aaa.evil"}; !slices.Equal(got, want) {
		t.Fatalf("the cards' apps once the Shell started again: %v, want %v", got, want)
	}
}
