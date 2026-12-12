package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/jsrt/nativetest"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// The storage app of jsrt/testdata under kario-jsrt in a Shell of the
// hostile-app rig, its fsyncs waiting while the test holds the writes
// (testdata/slowfs, holdWrites): what it saves is acknowledged at once (a
// toast) and written on a thread of its own, so an app ended while the
// write is under way loses it unless the Shell waits for it.
const storeID = "test.store"

func storeRig(t *testing.T, apps map[string]string) *hostileRig {
	t.Helper()
	bin := jsrtBin(t)
	r := newHostileRig(t, apps)
	if err := os.Symlink(bin, filepath.Join(r.c.cfg.AppBinDir, jsrt.Program)); err != nil {
		t.Fatal(err)
	}
	r.c.cfg.AppEnv = append(r.c.cfg.AppEnv, "LD_PRELOAD="+nativetest.SlowFS(t), "SLOWFS_GATE="+r.writesGate())
	t.Cleanup(r.releaseWrites)
	return r
}

// writesGate is the file that holds the storage app's fsyncs while it
// exists (SLOWFS_GATE).
func (r *hostileRig) writesGate() string { return filepath.Join(r.runDir, "slowfs.gate") }

func (r *hostileRig) holdWrites() {
	r.t.Helper()
	if err := os.WriteFile(r.writesGate(), nil, 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *hostileRig) releaseWrites() {
	if err := os.Remove(r.writesGate()); err != nil && !errors.Is(err, os.ErrNotExist) {
		r.t.Error(err)
	}
}

func storageMain(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "jsrt", "testdata", "storage", "main.js"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// systemStoreRig has the storage app in the system image.
func systemStoreRig(t *testing.T) *hostileRig {
	r := storeRig(t, map[string]string{storeID: `,"runtime":"js"`})
	if err := os.WriteFile(filepath.Join(r.app(storeID).M.dir, "main.js"), []byte(storageMain(t)), 0o644); err != nil {
		t.Fatal(err)
	}
	return r
}

// install installs (or updates to) version of the storage app from a
// development store the Shell trusts.
func (r *hostileRig) install(id, version string) *App {
	t := r.t
	t.Helper()
	files := map[string]string{
		"manifest.json": `{"id": "` + id + `", "name": "Store", "runtime": "js", "version": "` + version + `"}`,
		"main.js":       storageMain(t),
	}
	raw, key := devPackage(t, filepath.Join(filepath.Dir(r.state), "devstore"), files)
	r.c.settings.DeveloperMode = true
	if _, err := r.c.devTrust(key); err != nil {
		t.Fatal(err)
	}
	p, err := pkg.Open(raw, r.c.storeRoots())
	if err != nil {
		t.Fatal(err)
	}
	finished := false
	r.c.install(p, func() (*Manifest, error) { return r.c.checkPackage(p) }, func(_ *Manifest, e error) { err, finished = e, true })
	if !r.until(time.Minute, func() bool { return finished }) {
		t.Fatalf("installing %s %s did not finish", id, version)
	}
	if err != nil {
		t.Fatal(err)
	}
	return r.app(id)
}

// uninstall uninstalls a as the installer does, running the loop until it
// is done.
func (r *hostileRig) uninstall(a *App) {
	r.t.Helper()
	finished := false
	r.c.removeApp(a, func(bool) { finished = true })
	if !r.until(time.Minute, func() bool { return finished }) {
		r.t.Fatalf("uninstalling %s did not finish", a.M.ID)
	}
}

// open starts the app on the screen and waits for its page.
func (r *hostileRig) open(id string) *App {
	r.t.Helper()
	a := r.launch(id)
	if !r.until(10*time.Second, func() bool { return a.top() != nil && a.top().S.ID == "main" }) {
		r.t.Fatalf("%s shows no page", id)
	}
	return a
}

// save stores v and waits for the app to acknowledge it; the write may
// still be under way.
func (r *hostileRig) save(a *App, v string) {
	r.t.Helper()
	a.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "save", Value: v})
	if !r.until(10*time.Second, func() bool { return r.c.toast != nil && r.c.toast.body == "saved "+v }) {
		r.t.Fatalf("%s did not acknowledge saving %q", a.M.ID, v)
	}
}

// stored is the value the app's storage file holds ("" without one).
func (r *hostileRig) stored(id string) string {
	r.t.Helper()
	raw, err := os.ReadFile(filepath.Join(r.state, "apps", id, jsrt.StorageFile))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		r.t.Fatal(err)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		r.t.Fatalf("a torn storage file: %v\n%s", err, raw)
	}
	var v string
	_ = json.Unmarshal([]byte(m["v"]), &v)
	return v
}

// saved stores v, waits for its write, then holds the writes and stores
// next: when this returns, the write of next is under way, and stays so
// until releaseWrites.
func (r *hostileRig) saved(a *App, v, next string) {
	r.t.Helper()
	r.save(a, v)
	if !r.until(10*time.Second, func() bool { return r.stored(a.M.ID) == v }) {
		r.t.Fatalf("storage %q, want %q", r.stored(a.M.ID), v)
	}
	r.holdWrites()
	r.save(a, next)
	if got := r.stored(a.M.ID); got != v {
		r.t.Fatalf("the write of %q is done already (storage %q): fsync is not held", next, got)
	}
}

// shellLog is what the Shell logged so far.
func (r *hostileRig) shellLog() string {
	raw, _ := os.ReadFile(filepath.Join(r.runDir, "shell.log"))
	return string(raw)
}

// exit is how the app's last process ended, as the Shell logged it.
func (r *hostileRig) exit(id string) string {
	exit := ""
	for _, l := range strings.Split(r.shellLog(), "\n") {
		if _, rest, ok := strings.Cut(l, "app "+id+" exited: "); ok {
			exit = rest
		}
	}
	return exit
}

// endedOnItsOwn waits for a to end and fails unless it ended by itself
// (the Shell did not kill it).
func (r *hostileRig) endedOnItsOwn(a *App, within time.Duration) {
	t := r.t
	t.Helper()
	if !r.ended(a, within) {
		t.Fatalf("%s still running %v after it was asked to end", a.M.ID, within)
	}
	if r.killed(a.M.ID) {
		t.Errorf("%s was killed (exit %q), not left to end", a.M.ID, r.exit(a.M.ID))
	}
}

func (r *hostileRig) killed(id string) bool {
	return r.exit(id) == "signal: killed" || strings.Contains(r.shellLog(), id+": still running")
}

// endLooks is what the app's threads did between the writes being let go
// and the app's end, looked at (procThreads) each turn of the loop: how
// many looks found a thread waiting for the disk (state D) or on a CPU or
// waiting for one (R), and the last look.
type endLooks struct {
	n, disk, cpu int
	last         string
	lastAt       time.Duration
}

func (l *endLooks) look(pid int, since time.Time) {
	ts := procThreads(pid)
	l.n++
	l.last, l.lastAt = ts, time.Since(since)
	if strings.Contains(ts, " D ") {
		l.disk++
	}
	if strings.Contains(ts, " R ") {
		l.cpu++
	}
}

func (l *endLooks) String() string {
	return fmt.Sprintf("%d looks, a thread waiting for the disk (D) in %d, on or waiting for a CPU (R) in %d; the last, %v after: %s",
		l.n, l.disk, l.cpu, l.lastAt.Round(time.Millisecond), l.last)
}

// finishedWriting keeps the write of a, asked to end while the write is
// held (saved), under way for hold, then lets it finish and waits for a to
// end by itself; it fails unless the loop went on meanwhile: it turned
// while the process was still there, never standing still for long (its
// own stall: the time its thread waited for a CPU left out). A failure
// says what held the loop, or what the app's threads did once its write
// was let go.
func (r *hostileRig) finishedWriting(a *App, hold time.Duration) {
	t := r.t
	t.Helper()
	defer r.ownLoop()()
	pid, turns := a.proc.Pid, 0
	r.loop = nil
	var released time.Time
	var looks endLooks
	alive := func() bool {
		if processAlive(pid) {
			turns++
			if rec := r.c.ends[a.M.ID]; !released.IsZero() && a.running && (rec == nil || !rec.killed) {
				looks.look(pid, released)
			}
		}
		return !a.running
	}
	r.until(hold, alive)
	r.releaseWrites()
	released = time.Now()
	r.until(10*time.Second, alive)
	r.endedOnItsOwn(a, 0)
	if r.killed(a.M.ID) {
		t.Logf("%s once its write was let go: %v", a.M.ID, &looks)
	}
	if turns < 3 {
		t.Errorf("the loop turned %d times while %s finished its write", turns, a.M.ID)
	}
	p, wall := quantile(r.own, 1), quantile(r.loop, 1)
	t.Logf("the loop's longest stall while %s ended: %v (%v on the clock, %d samples)", a.M.ID, p, wall, len(r.own))
	if p > maxLoopLatency {
		t.Errorf("the loop stood still for %v while %s ended (%v on the clock); held by: %s", p, a.M.ID, wall, r.heldCalls())
	}
}

// The low-memory killer asks its victim to end: the save it acknowledged
// is on disk when it is gone, and it keeps its tombstone. Killed at once,
// the file kept the save before.
func TestLowMemoryKillLetsTheWriteFinish(t *testing.T) {
	r := systemStoreRig(t)
	a := r.open(storeID)
	r.saved(a, "a", "b")
	r.c.setForeground(nil)
	r.pump(50 * time.Millisecond)
	t0 := time.Now()
	r.c.SimulateLowMemory(1)
	r.c.checkMemory()
	if took := time.Since(t0); took > 100*time.Millisecond || r.c.LowMemoryKills() != 1 {
		t.Fatalf("the low-memory check took %v, %d kills", took, r.c.LowMemoryKills())
	}
	// Slow flash: the write goes on half a second after the ask, inside
	// the killer's short grace.
	r.finishedWriting(a, 500*time.Millisecond)
	if got := r.stored(storeID); got != "b" {
		t.Fatalf("storage %q after the low-memory kill, want the acknowledged %q", got, "b")
	}
	if a.tomb == nil {
		t.Fatal("no tombstone after the low-memory kill")
	}
	if ended, itself := r.c.EndedItself(storeID); !ended || !itself {
		t.Fatalf("EndedItself = %v, %v", ended, itself)
	}
}

// A frozen app is thawed before it is asked to end (stopped, it could not
// take the end in), and finishes its write.
func TestFrozenAppIsThawedToEnd(t *testing.T) {
	r := systemStoreRig(t)
	a := r.open(storeID)
	r.saved(a, "a", "b")
	r.c.setForeground(nil)
	r.pump(50 * time.Millisecond)
	if err := r.c.freezeApp(a, true); err != nil {
		t.Fatal(err)
	}
	a.frozen = true
	if !r.until(time.Second, func() bool { return r.c.ProcState(storeID) == "frozen" }) {
		t.Fatalf("the app is %s, not frozen", r.c.ProcState(storeID))
	}
	if err := r.c.EndInBackground(storeID); err != nil {
		t.Fatal(err)
	}
	r.finishedWriting(a, 500*time.Millisecond)
	if got := r.stored(storeID); got != "b" {
		t.Fatalf("storage %q after ending the frozen app, want %q", got, "b")
	}
}

// An update asks the old version to end: the new one is in place at once,
// the loop goes on, and the old one's acknowledged save is on disk when it
// is gone, for the new version to read.
func TestUpdateLetsTheWriteFinish(t *testing.T) {
	const id = "com.example.store"
	r := storeRig(t, map[string]string{})
	r.install(id, "1.0")
	a := r.open(id)
	r.saved(a, "a", "b")
	old := a.proc.Pid
	// From asking the old version to end to the new one in place: the
	// whole install also syncs the new files and packages/ to the disk.
	var asked, placed time.Time
	saved := unpackStep
	defer func() { unpackStep = saved }()
	unpackStep = func(step string) {
		switch step {
		case "synced":
			asked = time.Now()
		case "in place":
			placed = time.Now()
		}
	}
	t0 := time.Now()
	r.install(id, "2.0")
	whole := time.Since(t0)
	took := placed.Sub(asked)
	t.Logf("the update took %v, %v of it from asking the old version to end to the new one in place", whole, took)
	if asked.IsZero() || placed.IsZero() || took > time.Second || a.M.Version != "2.0" {
		t.Fatalf("the update took %v from asking the old version to end to the new one in place, version %s", took, a.M.Version)
	}
	if !processAlive(old) {
		t.Fatal("the old version was gone before its write was done")
	}
	// Seconds of slow flash, inside the end grace.
	r.finishedWriting(a, 1500*time.Millisecond)
	if got := r.stored(id); got != "b" {
		t.Fatalf("storage %q after the update, want the acknowledged %q", got, "b")
	}
	a = r.open(id)
	if a.proc.Pid == old {
		t.Fatal("the old process again")
	}
}

// Uninstalling asks the app to end too; its files go at once and its
// write in flight leaves nothing behind.
func TestUninstallAsksTheAppToEnd(t *testing.T) {
	const id = "com.example.store"
	r := storeRig(t, map[string]string{})
	r.install(id, "1.0")
	a := r.open(id)
	r.saved(a, "a", "b")
	data, pkgDir := filepath.Join(r.state, "apps", id), a.M.dir
	r.uninstall(a)
	gone := func() bool {
		_, e1 := os.Stat(data)
		_, e2 := os.Stat(pkgDir)
		return errors.Is(e1, os.ErrNotExist) && errors.Is(e2, os.ErrNotExist)
	}
	if !gone() || r.c.appByID(id) != nil {
		t.Fatal("the app's files or entry outlived the uninstall")
	}
	r.finishedWriting(a, 1500*time.Millisecond)
	r.pump(200 * time.Millisecond)
	if !gone() {
		t.Fatal("the app's last write left files behind")
	}
}

// Nor does the Shell's write of the jobs it forgot use up the grace of the
// app it uninstalls: the grace starts once they are on the disk. With the
// grace started while that write was still under way, a write as long as
// the grace had the app killed before its own write was done.
func TestUninstallLeavesTheGraceToTheApp(t *testing.T) {
	saved := writeJobs
	writeJobs = func(path string, raw []byte, perm fs.FileMode) error {
		time.Sleep(endGrace)
		return saved(path, raw, perm)
	}
	t.Cleanup(func() { writeJobs = saved })
	const id = "com.example.store"
	r := storeRig(t, map[string]string{})
	r.install(id, "1.0")
	a := r.open(id)
	r.saved(a, "a", "b")
	r.uninstall(a)
	r.finishedWriting(a, 1500*time.Millisecond)
}

// A push for an app that is ending waits for its next process, which the
// Shell starts in the background once the old one is gone, instead of
// going to the one that no longer reads.
func TestPushWhileEndingWakesTheNextProcess(t *testing.T) {
	r := systemStoreRig(t)
	a := r.open(storeID)
	r.saved(a, "a", "b")
	r.c.setForeground(nil)
	r.pump(50 * time.Millisecond)
	if err := r.c.EndInBackground(storeID); err != nil {
		t.Fatal(err)
	}
	old := a.proc.Pid
	ev := ui.Msg{T: ui.MsgEvent, Event: ui.EventPush, Value: `{"id":"p1"}`}
	r.c.deliverBackground(a, ev, pushWakeBudget, false, "push p1")
	r.releaseWrites()
	if !r.until(10*time.Second, func() bool { return a.running && a.proc.Pid != old && a.ready && len(a.pushQ) == 0 }) {
		t.Fatalf("no new process took the push: running %v, %d queued; log:\n%s", a.running, len(a.pushQ), r.shellLog())
	}
	if r.c.fg == a {
		t.Fatal("the push brought the app to the screen")
	}
}

// recordIOStall gives a a group of its own, as app scopes do (systemd's,
// which the Shell does not remove), holding only io.pressure, whose some
// total grows as the kernel's would while the app's write waits for the
// disk: while the writes are held. A write held at slowfs's gate is not a
// stall the kernel counts.
func (r *hostileRig) recordIOStall(a *App) {
	dir := memTempDir(r.t)
	path := filepath.Join(dir, "io.pressure")
	write := func(total time.Duration) error {
		us := total.Microseconds()
		raw := fmt.Appendf(nil, "some avg10=0.00 avg60=0.00 avg300=0.00 total=%d\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=%d\n", us, us)
		if err := os.WriteFile(path+".new", raw, 0o644); err != nil {
			return err
		}
		return os.Rename(path+".new", path)
	}
	if err := write(0); err != nil {
		r.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		var total time.Duration
		for last := time.Now(); ; {
			select {
			case <-done:
				return
			case <-time.After(10 * time.Millisecond):
			}
			now := time.Now()
			if _, err := os.Stat(r.writesGate()); err == nil {
				total += now.Sub(last)
			}
			last = now
			_ = write(total)
		}
	}()
	r.c.cg = &cgroups{scopes: true, dirs: map[string]string{a.M.ID: dir}}
	r.t.Cleanup(func() {
		close(done)
		r.c.cg = nil
	})
}

// Stop running in Switch apps leaves the app's I/O stall out of its grace
// too: its acknowledged save waits for slow or busy flash (an app update
// writing) past the 3 s grace on the clock, and it still ends by itself
// with the save on disk. The chat sample lost a transfer so at a part
// switch (docs/40 §6, 2026-12-08); a user who stops it at once can lose
// one the same way. With its wait for the disk counted it was killed at
// 3 s, the file keeping the save before.
func TestStopRunningLeavesOutTheSlowDisk(t *testing.T) {
	r := systemStoreRig(t)
	a := r.open(storeID)
	r.saved(a, "a", "b")
	r.recordIOStall(a)
	r.c.openSystem("sys.tasks")
	v := r.c.sys.top()
	var row *ui.Node
	for i := range v.S.Body {
		if v.S.Body[i].ID == "app:"+storeID {
			row = &v.S.Body[i]
		}
	}
	if row == nil {
		t.Fatalf("%s is not in Switch apps", storeID)
	}
	r.c.systemAction(v, row, ui.Action{ID: "kill"})
	if !a.killed {
		t.Fatal("Stop running did not ask the app to end")
	}
	r.finishedWriting(a, endGrace+1500*time.Millisecond)
	if got := r.stored(storeID); got != "b" {
		t.Fatalf("storage %q after Stop running, want the acknowledged %q", got, "b")
	}
	if ended, itself := r.c.EndedItself(storeID); !ended || !itself {
		t.Fatalf("EndedItself = %v, %v", ended, itself)
	}
}

// The low-memory killer leaves no I/O stall out (docs/17 §5.5): memory is
// short, and its victim, its save held on slow flash, is killed at the
// short grace all the same, the file keeping the save before.
func TestLowMemoryKillDoesNotWaitForTheSlowDisk(t *testing.T) {
	r := systemStoreRig(t)
	a := r.open(storeID)
	r.saved(a, "a", "b")
	r.c.setForeground(nil)
	r.pump(50 * time.Millisecond)
	r.recordIOStall(a)
	asked := time.Now()
	r.c.SimulateLowMemory(1)
	r.c.checkMemory()
	if r.c.LowMemoryKills() != 1 {
		t.Fatalf("%d low-memory kills", r.c.LowMemoryKills())
	}
	if !r.ended(a, lowMemSettled+2*time.Second) {
		t.Fatalf("still running %v after the low-memory killer asked it to end", time.Since(asked))
	}
	took := time.Since(asked)
	r.releaseWrites()
	line := regexp.MustCompile(regexp.QuoteMeta(storeID) + `: still running \S+ after it was asked to end \(\S+ of it waiting for a CPU\); killing it`)
	if !r.killed(storeID) || !line.MatchString(r.shellLog()) {
		t.Fatalf("not killed at its grace as the low-memory killer kills (exit %q); log:\n%s", r.exit(storeID), r.shellLog())
	}
	if took >= lowMemSettled {
		t.Errorf("killed %v after the ask: its wait for the disk was left out", took)
	}
	if got := r.stored(storeID); got != "a" {
		t.Errorf("storage %q after a kill during the write, want %q", got, "a")
	}
}

// Network given back to an app that had none restarts it the usual way;
// taken away, the app is killed at once: a grace would leave it the
// network a little longer.
func TestNetworkChangeRestart(t *testing.T) {
	r := systemStoreRig(t)
	sys := settingsApp()
	r.c.broker.perms[storeID] = map[string]string{ui.PermNet: "denied"}
	set := func(state string) {
		t.Helper()
		args, _ := json.Marshal(ui.PermSetArgs{App: storeID, Perm: ui.PermNet, State: state})
		r.c.broker.handle(sys, ui.Msg{T: ui.MsgReq, Req: 1, Cap: ui.CapPermSet, Args: args})
		if m := <-sys.out; m.m.Err != "" {
			t.Fatalf("perm.set %s: %s", state, m.m.Err)
		}
	}
	a := r.open(storeID)
	set("granted")
	r.endedOnItsOwn(a, 5*time.Second)
	a = r.open(storeID)
	set("denied")
	if !r.ended(a, 5*time.Second) {
		t.Fatal("still running with its network taken away")
	}
	if exit := r.exit(storeID); exit != "signal: killed" {
		t.Fatalf("exit %q with its network taken away, want killed", exit)
	}
}
