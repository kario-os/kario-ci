package shell

import (
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLowMemory(t *testing.T) {
	psi := "some avg10=23.50 avg60=4.00 avg300=1.00 total=123\nfull avg10=1.00 avg60=0.00 avg300=0.00 total=9\n"
	if v := parsePSI(psi); v != 23.5 {
		t.Fatalf("parsePSI = %v", v)
	}
	if v := parsePSI("full avg10=1.00\n"); v != -1 {
		t.Fatalf("parsePSI without a some line = %v", v)
	}
	for _, c := range []struct {
		m   memState
		low bool
	}{
		{memState{totalKB: 1000, availKB: 500, psi: -1}, false},
		{memState{totalKB: 1000, availKB: 99, psi: -1}, true},
		{memState{totalKB: 1000, availKB: 500, psi: 25, stalled: 25}, true},
		{memState{totalKB: 1000, availKB: 500, psi: 25, stalled: 3}, false},
		{memState{totalKB: 1000, availKB: 500, psi: 25, stalled: -1}, false},
		{memState{psi: -1}, false},
	} {
		if c.m.low() != c.low {
			t.Errorf("%+v: low = %v", c.m, !c.low)
		}
	}
}

// With swap, what compressing the frozen apps would free counts as
// available, for at most half of each level's share; without it the
// levels are what they were, and memory pressure counts as before.
func TestSwapRoomCountsAsAvailable(t *testing.T) {
	for _, c := range []struct {
		m    memState
		want memLevel
	}{
		{memState{totalKB: 1000, availKB: 120, psi: -1}, memTight},
		{memState{totalKB: 1000, availKB: 99, psi: -1}, memLow},
		{memState{totalKB: 1000, availKB: 120, swapKB: 100, psi: -1}, memFine},
		{memState{totalKB: 1000, availKB: 80, swapKB: 100, psi: -1}, memFine},
		{memState{totalKB: 1000, availKB: 70, swapKB: 100, psi: -1}, memTight},
		{memState{totalKB: 1000, availKB: 60, swapKB: 30, psi: -1}, memLow},
		{memState{totalKB: 1000, availKB: 40, swapKB: 1000, psi: -1}, memLow},
		{memState{totalKB: 1000, availKB: 500, swapKB: 500, psi: 25, stalled: 25}, memLow},
		{memState{totalKB: 1000, availKB: 120, swapKB: 100, psi: 12, stalled: 12}, memTight},
	} {
		if got := c.m.level(); got != c.want {
			t.Errorf("%+v: %v, want %v", c.m, got, c.want)
		}
	}
}

// swapRoom: the frozen groups' anonymous and shared memory (frozen apps',
// their pages', pages resting without a view), as far as the swap holds
// it, times what compressing saves: zram's own count once it holds enough.
// Running groups do not swap, nor does anything without the freezer.
func TestSwapRoom(t *testing.T) {
	base := memTempDir(t)
	for group, mb := range map[string][2]int{"frozen": {100, 20}, "frozen.web": {50, 0}, "idle": {300, 0}, "idle.web": {0, 10},
		"running": {300, 0}, "running.web": {200, 0}, "gone": {0, 0}, "gone.web": {500, 0}} {
		d := filepath.Join(base, "app."+group)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		st := "anon " + strconv.Itoa(mb[0]<<20) + "\nfile 999999999\nkernel 4096\nshmem " + strconv.Itoa(mb[1]<<20) + "\n"
		if err := os.WriteFile(filepath.Join(d, "memory.stat"), []byte(st), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	app := func(id string, frozen bool) *App {
		return &App{M: &Manifest{ID: id}, running: true, frozen: frozen, proc: &os.Process{}}
	}
	frozen, idle, running, gone := app("frozen", true), app("idle", false), app("running", false), app("gone", true)
	c := &Core{cg: &cgroups{base: base, feat: cgFeatures{Freezer: true}}, apps: []*App{frozen, idle, running, gone},
		webprocs: map[string]*webProc{"frozen": {app: frozen}, "idle": {app: idle, resting: true}, "running": {app: running},
			"gone": {app: gone, ended: true}}}
	saved := zramStat
	defer func() { zramStat = saved }()
	zramStat = filepath.Join(base, "mm_stat")
	const swappable = 180 << 10 // kB: frozen 120 MB, its pages 50, the resting pages 10
	if got := c.swapRoom(1 << 30); got != swappable/2 {
		t.Errorf("no zram count: %d kB, want %d (half of %d)", got, swappable/2, swappable)
	}
	if got := c.swapRoom(100 << 10); got != 50<<10 {
		t.Errorf("swap for 100 MB: %d kB, want %d", got, 50<<10)
	}
	if got := c.swapRoom(0); got != 0 {
		t.Errorf("swap full: %d kB", got)
	}
	for stat, want := range map[string]int{"67108864 20000000 16777216 0 16777216 5 0 0 0\n": swappable * 3 / 4,
		"1048576 100000 200000 0 200000 0 0 0 0\n": swappable / 2} {
		if err := os.WriteFile(zramStat, []byte(stat), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := c.swapRoom(1 << 30); got != want {
			t.Errorf("mm_stat %q: %d kB, want %d", stat, got, want)
		}
	}
	c.cg.feat.Freezer = false
	if got := c.swapRoom(1 << 30); got != 0 {
		t.Errorf("without the freezer: %d kB", got)
	}
	if got := meminfoKB("MemTotal:  2000 kB\nSwapTotal: 0 kB\nSwapFree:   512 kB\n", "SwapFree:"); got != 512 {
		t.Errorf("meminfoKB = %d", got)
	}
}

func TestLowMemoryVictimOrder(t *testing.T) {
	mem := map[string]int64{"bg-small": 10, "bg-big": 50, "old-small": 5, "old-big": 90, "recent1": 500, "recent2": 400, "fg": 900}
	saved := appMemoryOf
	appMemoryOf = func(_ *Core, a *App) int64 { return mem[a.M.ID] }
	defer func() { appMemoryOf = saved }()
	app := func(id string) *App { return &App{M: &Manifest{ID: id}, running: true, proc: &os.Process{}} }
	apps := map[string]*App{}
	c := &Core{}
	for _, id := range []string{"bg-small", "bg-big", "old-small", "old-big", "recent1", "recent2", "fg"} {
		apps[id] = app(id)
		c.apps = append(c.apps, apps[id])
	}
	c.fg = apps["fg"]
	c.mru = []*App{apps["fg"], apps["recent1"], apps["recent2"], apps["old-big"], apps["old-small"]}
	var order []string
	for {
		v := c.lowMemVictim(false)
		if v == nil {
			break
		}
		order = append(order, v.M.ID)
		v.ending = true
	}
	want := []string{"bg-big", "bg-small", "old-big", "old-small", "recent1", "recent2"}
	if strings.Join(order, " ") != strings.Join(want, " ") {
		t.Fatalf("order %v, want %v", order, want)
	}
}

// Frozen apps go before running ones, whatever their class: they saved
// their state as they left the screen; a running one may be saving it.
func TestLowMemoryEndsFrozenAppsFirst(t *testing.T) {
	saved := appMemoryOf
	appMemoryOf = func(_ *Core, a *App) int64 { return int64(len(a.M.ID)) }
	defer func() { appMemoryOf = saved }()
	app := func(id string, frozen bool) *App {
		return &App{M: &Manifest{ID: id}, running: true, frozen: frozen, proc: &os.Process{}}
	}
	pushed, old, recent, fg := app("pushed", false), app("old", false), app("recent", true), app("fg", false)
	oldFrozen := app("old-frozen", true)
	c := &Core{apps: []*App{pushed, old, recent, oldFrozen, fg}, fg: fg}
	c.mru = []*App{fg, recent, old, oldFrozen}
	var order []string
	for v := c.lowMemVictim(false); v != nil; v = c.lowMemVictim(false) {
		order = append(order, v.M.ID)
		v.ending = true
	}
	if got, want := strings.Join(order, " "), "old-frozen recent pushed old"; got != want {
		t.Fatalf("order %q, want %q", got, want)
	}
}

// Tight memory (before it is low) ends pages and frozen apps only; running
// background apps wait until memory is low. The pressure trigger counts as
// tight whatever the numbers say.
func TestTightMemoryEndsOnlyFrozenApps(t *testing.T) {
	savedMem, savedRead := appMemoryOf, readMemOf
	appMemoryOf = func(*Core, *App) int64 { return 1 }
	defer func() { appMemoryOf, readMemOf = savedMem, savedRead }()
	got := recordOOMScores(t)
	app := func(id string, frozen bool) *App {
		return &App{M: &Manifest{ID: id}, running: true, frozen: frozen, proc: &os.Process{}}
	}
	frozen, frozen2, running, fg := app("frozen", true), app("frozen2", true), app("running", false), app("fg", false)
	c := &Core{log: log.New(io.Discard, "", 0), apps: []*App{frozen, frozen2, running, fg}, fg: fg}
	c.mru = []*App{fg, frozen, running, frozen2}
	ended := func() (out []string) {
		for _, a := range c.apps {
			if a.ending {
				out = append(out, a.M.ID)
			}
		}
		return out
	}
	c.SimulateTightMemory(1)
	c.checkMemory()
	if e := ended(); strings.Join(e, " ") != "frozen2" {
		t.Fatalf("tight: ended %v, want the frozen app used longest ago", e)
	}
	if len(got) == 0 {
		t.Fatal("no oom_score_adj written with the check")
	}
	readMemOf = func(*Core) memState { return memState{totalKB: 1000, availKB: 900, psi: 0} }
	c.lowMem.killed = time.Time{}
	c.memPressed()
	if e := ended(); strings.Join(e, " ") != "frozen frozen2" {
		t.Fatalf("pressure trigger: ended %v", e)
	}
	c.lowMem.killed = time.Time{}
	c.memPressed()
	if e := ended(); len(e) != 2 {
		t.Fatalf("tight with only a running app left: ended %v", e)
	}
	c.lowMem.checked = time.Time{}
	c.checkMemory()
	if e := ended(); len(e) != 2 {
		t.Fatalf("fine again: ended %v", e)
	}
	c.SimulateLowMemory(1)
	c.checkMemory()
	if e := ended(); strings.Join(e, " ") != "frozen frozen2 running" || fg.ending {
		t.Fatalf("low: ended %v", e)
	}
}

// A selftest's Shell on a developer machine reads the machine's memory,
// which other work shares: read as tight, the low-memory cleanup ended a
// background app as it froze and the case waiting for it frozen found it
// gone. There only mem-low and mem-tight count, and the pressure trigger
// does not.
func TestSelftestLeavesTheMachinesMemory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("as root the machine's memory is the phone's")
	}
	if !alone(t) {
		return
	}
	saved := readMemOf
	readMemOf = func(*Core) memState { return memState{totalKB: 1000, availKB: 900, psi: tightMemPSI + 5} }
	t.Cleanup(func() { readMemOf = saved })
	c := snapCore(t)
	sleep := exec.Command("sleep", "60")
	sleep.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-sleep.Process.Pid, syscall.SIGKILL); _ = sleep.Wait() })
	a := c.appByID("test.still")
	a.running, a.ready, a.proc, a.bgSince = true, true, sleep.Process, time.Now()
	var out strings.Builder
	script := "== frozen in the background\nfreeze-after 100\nappstate test.still frozen 3000\nsleep 2500\nappstate test.still frozen 100\n"
	if !(&Runner{C: c, Out: &out, Scale: raceScale}).Run(script) {
		t.Fatalf("the machine's memory read as tight:\n%s", out.String())
	}
	c.memPressed()
	if n := c.LowMemoryKills(); n != 0 {
		t.Fatalf("%d apps ended for the machine's memory", n)
	}
	c.SimulateTightMemory(1)
	c.checkMemory()
	if n := c.LowMemoryKills(); n != 1 || !a.ending {
		t.Fatalf("mem-tight ended %d apps (the frozen one: %v)", n, a.ending)
	}
}

// A failed appstate names what its wait went through, each process with its
// pid: the 2026-12-12 race run's chat case said only "running, want
// frozen", and just the process's age showed that the one that went to the
// background had been ended and a push had started another.
func TestAppStateTrail(t *testing.T) {
	var trail stateTrail
	for _, s := range []struct {
		state string
		pid   int
	}{{"running", 7}, {"running", 7}, {"gone, its exit not yet taken in", 7}, {"stopped", 0}, {"stopped", 0}, {"running", 9}} {
		trail.add(s.state, s.pid)
	}
	if got, want := trail.String(), "running (pid 7), then gone, its exit not yet taken in (pid 7), then stopped, then running (pid 9)"; got != want {
		t.Errorf("trail %q, want %q", got, want)
	}
	for i := range 3 * appStateSeen {
		trail.add("frozen", 100+i)
	}
	if last := "frozen (pid " + strconv.Itoa(100+3*appStateSeen-1) + ")"; len(trail) != appStateSeen || trail[0] != "running (pid 7)" || trail[len(trail)-1] != last {
		t.Errorf("a long trail: %d states, %q first, %q last; want %d, running (pid 7), %s", len(trail), trail[0], trail[len(trail)-1], appStateSeen, last)
	}
}

func TestAppStateFailureNamesTheProcess(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	sleep := exec.Command("sleep", "60")
	sleep.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-sleep.Process.Pid, syscall.SIGKILL); _ = sleep.Wait() })
	a := c.appByID("test.still")
	a.running, a.ready, a.proc, a.bgSince = true, true, sleep.Process, time.Now()
	var out strings.Builder
	if (&Runner{C: c, Out: &out}).Run("== never frozen\nappstate test.still frozen 200\n") {
		t.Fatalf("an app never frozen passed:\n%s", out.String())
	}
	if want := "test.still is running, want frozen (in the wait: running (pid " + strconv.Itoa(sleep.Process.Pid) + "))"; !strings.Contains(out.String(), want) {
		t.Errorf("no %q in\n%s", want, out.String())
	}
}

func TestMemoryLevels(t *testing.T) {
	for _, c := range []struct {
		m    memState
		want memLevel
	}{
		{memState{totalKB: 1000, availKB: 500, psi: 1, stalled: 1}, memFine},
		{memState{totalKB: 1000, availKB: 149, psi: -1, stalled: -1}, memTight},
		{memState{totalKB: 1000, availKB: 500, psi: 12, stalled: 30}, memTight},
		{memState{totalKB: 1000, availKB: 99, psi: -1, stalled: -1}, memLow},
		{memState{totalKB: 1000, availKB: 140, psi: 25, stalled: 25}, memLow},
		// avg10 lags: the stall since the last check says how much of it lasts.
		{memState{totalKB: 1000, availKB: 500, psi: 25, stalled: 2}, memFine},
		{memState{totalKB: 1000, availKB: 500, psi: 25, stalled: 15}, memTight},
		{memState{totalKB: 1000, availKB: 500, psi: 25, stalled: -1}, memFine},
		{memState{totalKB: 1000, availKB: 99, psi: 25, stalled: 0}, memLow},
	} {
		if got := c.m.level(); got != c.want {
			t.Errorf("%+v: %v, want %v", c.m, got, c.want)
		}
	}
}

// With app scopes the Shell has no group above the apps: the pressure is
// the system's, not a file named memory.pressure wherever it runs.
func TestPressureWithAppScopes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "memory.pressure"), []byte("some avg10=42.00 avg60=0.00 avg300=0.00 total=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	c := &Core{cg: &cgroups{scopes: true}}
	want := -1.0
	if raw, err := os.ReadFile("/proc/pressure/memory"); err == nil {
		want = parsePSI(string(raw))
	}
	if m := c.readMem(); m.psi == 42 || want == -1 && m.psi != -1 {
		t.Fatalf("psi %v read with app scopes, want the system's (%v)", m.psi, want)
	}
}

func TestLowMemoryEndsBackgroundPagesFirst(t *testing.T) {
	app := func(id string, system bool) *App {
		return &App{M: &Manifest{ID: id}, running: true, system: system, proc: &os.Process{}}
	}
	browser, news, calc, clock := app("browser", true), app("news", false), app("calc", false), app("clock", false)
	c := &Core{log: log.New(io.Discard, "", 0), webprocs: map[string]*webProc{}, webviews: map[string]*webView{}}
	c.apps = []*App{browser, news, calc, clock}
	c.fg = clock
	c.mru = []*App{clock, browser, calc, news}
	for _, a := range []*App{browser, news, clock} {
		cmd := exec.Command("sleep", "60")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET, 0)
		if err != nil {
			t.Fatal(err)
		}
		syscall.Close(fds[1])
		fc, err := net.FileConn(os.NewFile(uintptr(fds[0]), "ctl"))
		if err != nil {
			t.Fatal(err)
		}
		p := &webProc{app: a, cmd: cmd, ctl: fc.(*net.UnixConn)}
		c.webprocs[a.M.ID] = p
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	}
	saved := appMemoryOf
	appMemoryOf = func(*Core, *App) int64 { return 1 }
	defer func() { appMemoryOf = saved }()
	var ended []string
	for i := 0; i < 6; i++ {
		before := map[string]bool{}
		for id := range c.webprocs {
			before[id] = true
		}
		c.SimulateLowMemory(1)
		c.checkMemory()
		for id := range before {
			if c.webprocs[id] == nil {
				ended = append(ended, "pages:"+id)
			}
		}
		for _, a := range c.apps {
			if a.ending && !slices.Contains(ended, a.M.ID) {
				ended = append(ended, a.M.ID)
			}
		}
	}
	want := "pages:news pages:browser news calc"
	if got := strings.Join(ended, " "); got != want {
		t.Fatalf("ended %q, want %q", got, want)
	}
	if c.webprocs["clock"] == nil || c.LowMemoryPageStops() != 2 {
		t.Fatalf("the foreground app's pages were ended, or %d page stops", c.LowMemoryPageStops())
	}
}

// The cleanup ends a background app's pages (17 §5.1); back on the page,
// it opens where it was scrolled to (14 §5), its address as the app wrote
// it the one WebKit said it was at. Before, at its top.
func TestLowMemoryPagesOpenWhereTheyWere(t *testing.T) {
	const page = "https://Kario.example"
	c := &Core{log: log.New(io.Discard, "", 0), ev: make(chan func(), 16), webprocs: map[string]*webProc{}, webviews: map[string]*webView{}}
	a := webPage(c, page)
	a.proc = &os.Process{}
	clock := &App{M: &Manifest{ID: "clock"}, running: true, proc: &os.Process{}}
	c.apps = append(c.apps, clock)
	key := webKey(a, a.top(), &a.top().S.Body[0])
	// shown shows the page in front with a new web process and says what
	// the Shell told it to open.
	shown := func() []string {
		shell, web := webPair(t)
		c.webprocs[a.M.ID] = &webProc{app: a, cmd: &exec.Cmd{}, ctl: shell}
		c.fg = a
		c.wantWeb = map[string]webWant{key: {a, page}}
		c.reconcileWeb()
		return webOpened(web)
	}
	shown()
	wv := c.webviews[key]
	wv.url, wv.scroll = "https://kario.example/", 1800
	c.fg, c.mru, c.wantWeb = clock, []*App{clock, a}, nil
	c.SimulateLowMemory(1)
	c.checkMemory()
	if c.webprocs[a.M.ID] != nil || c.webviews[key] != nil {
		t.Fatal("the cleanup did not end the background app's pages")
	}
	if got, want := shown(), []string{page + " 1800"}; !slices.Equal(got, want) {
		t.Fatalf("back on the page: opened %q, want %q", got, want)
	}
}

// The foreground app's pages the cleanup's last step ended open, at the
// user's Reload, where they were scrolled to (14 §5). Before, at their top.
func TestLastStepPagesOpenWhereTheyWere(t *testing.T) {
	c, psi := thrashCore(t, 0, 0)
	c.ev = make(chan func(), 16)
	const key, src = "fg/main/page", "https://kario.example/big"
	c.webviews[key].scroll = 900
	var some, full int64
	for i := 0; c.webprocs["fg"] != nil; i++ {
		if i == 30 {
			t.Fatal("the last step did not end the foreground app's pages")
		}
		some, full = some+700_000, full+300_000
		psi(70, some, full)
		memCheck(c)
	}
	if !c.webOOMReload(key, src) {
		t.Fatal("Reload does not open the page again")
	}
	shell, web := webPair(t)
	c.webprocs["fg"] = &webProc{app: c.fg, cmd: &exec.Cmd{}, ctl: shell}
	c.wantWeb = map[string]webWant{key: {c.fg, src}}
	c.reconcileWeb()
	if got, want := webOpened(web), []string{"https://kario.example/big/2 900"}; !slices.Equal(got, want) {
		t.Fatalf("Reload: opened %q, want %q", got, want)
	}
}
