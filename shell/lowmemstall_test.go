package shell

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// stallCore is a Shell whose memory pressure is a file of the test's, with
// memory enough available, apps frozen and running in the background (in
// that order, each the cleanup's next pick: bg0, bg1, ...) and one in the
// foreground; psi writes the file.
func stallCore(t *testing.T, frozen, running int) (*Core, func(avg10 float64, total int64)) {
	t.Helper()
	recordOOMScores(t)
	savedMem, savedRead := appMemoryOf, readMemOf
	appMemoryOf = func(*Core, *App) int64 { return 1 }
	readMemOf = func(c *Core) memState { m := c.readMem(); m.totalKB, m.availKB = 1000, 900; return m }
	t.Cleanup(func() { appMemoryOf, readMemOf = savedMem, savedRead })
	dir := t.TempDir()
	fg := &App{M: &Manifest{ID: "fg"}, running: true, proc: &os.Process{}}
	c := &Core{log: log.New(io.Discard, "", 0), cg: &cgroups{base: dir}, apps: []*App{fg}, fg: fg, mru: []*App{fg}}
	for i := range frozen + running {
		c.apps = append(c.apps, &App{M: &Manifest{ID: fmt.Sprintf("bg%d", i)}, running: true, frozen: i < frozen, proc: &os.Process{}})
	}
	return c, func(avg10 float64, total int64) {
		s := fmt.Sprintf("some avg10=%.2f avg60=0.00 avg300=0.00 total=%d\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n", avg10, total)
		if err := os.WriteFile(filepath.Join(dir, "memory.pressure"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// memCheck is the cleanup's next check, the pauses before it over; it
// returns the app it ended, "" none. The checks come back to back: the
// cleanup counts the stall of a check sooner than lowMemEvery after the
// last against lowMemEvery, so each stands for a second.
func memCheck(c *Core) string {
	was := map[*App]bool{}
	for _, a := range c.apps {
		was[a] = a.ending
	}
	c.lowMem.checked, c.lowMem.killed = time.Time{}, time.Time{}
	c.checkMemory()
	for _, a := range c.apps {
		if a.ending && !was[a] {
			return a.M.ID
		}
	}
	return ""
}

// A burst of memory pressure, then none: avg10 falls only about a tenth a
// second (on QEMU 14 s from a burst to under 10%), and the cleanup ended a
// background app at every check meanwhile, running ones too while avg10
// was 20% or more. Now it ends one at most once the stall stops: at the
// check whose second the stall ended in.
func TestLowMemoryStopsWithThePressure(t *testing.T) {
	c, psi := stallCore(t, 4, 2)
	psi(0, 0)
	if e := memCheck(c); e != "" {
		t.Fatalf("no pressure: ended %s", e)
	}
	psi(30, 800_000)
	if e := memCheck(c); e != "bg0" {
		t.Fatalf("the burst: ended %q, want bg0", e)
	}
	var after []string
	for i, avg10 := range []float64{27.2, 24.6, 22.2, 20.1, 18.2, 16.5, 14.9, 13.5, 12.2, 11, 10, 9} {
		// The stall ends half way into the first of these seconds.
		psi(avg10, 1_300_000)
		if e := memCheck(c); e != "" {
			after = append(after, fmt.Sprintf("%s (avg10 %.1f%%, check %d)", e, avg10, i+1))
		}
	}
	if len(after) > 1 {
		t.Fatalf("ended %d after the stall stopped, want one at most: %s", len(after), strings.Join(after, ", "))
	}
}

// Steady pressure: the stall goes on, avg10 climbs, and the cleanup ends
// background apps as it did by avg10 alone: frozen ones once memory is
// tight, running ones too once it is low.
func TestLowMemoryUnderSteadyPressure(t *testing.T) {
	c, psi := stallCore(t, 2, 2)
	psi(0, 0)
	memCheck(c)
	var got []string
	for i, avg10 := range []float64{6, 11.5, 16, 20.5, 24.5, 28} {
		psi(avg10, int64(i+1)*900_000)
		got = append(got, memCheck(c))
	}
	if want := []string{"", "bg0", "bg1", "bg2", "bg3", ""}; !slices.Equal(got, want) {
		t.Fatalf("ended %q at each check, want %q", got, want)
	}
}

// The first check has no stall before it to judge by: avg10 alone (a
// burst's, long over) ends nothing; the next check judges the stall since.
func TestLowMemoryFirstCheck(t *testing.T) {
	c, psi := stallCore(t, 1, 1)
	psi(35, 5_000_000)
	if e := memCheck(c); e != "" {
		t.Fatalf("the first check: ended %s for avg10 alone", e)
	}
	psi(34, 5_000_000)
	if e := memCheck(c); e != "" {
		t.Fatalf("no stall since the first check: ended %s", e)
	}
	psi(34, 5_400_000)
	if e := memCheck(c); e != "bg0" {
		t.Fatalf("stalled 40%% since: ended %q, want bg0", e)
	}
}

// What the pressure trigger's firing counts for, by PHONE_PRESSURE_TRIGGER
// (17-app-sandbox.md §5.1). tight, the default (and for a value that is no
// mode): memory tight, so a frozen app goes with 90% available and nothing
// stalled. wake: the numbers alone, so only a check tight by them ends one.
// tight-under-25: tight only under 25% available. On QEMU the default ended
// pages and frozen apps with 25-49% available and under 1% stalled.
func TestPressureTriggerModes(t *testing.T) {
	for _, tc := range []struct {
		mode  string
		avail int     // kB of 1000
		avg10 float64 // and stalled: the stall in the second since the check before
		want  string
	}{
		{"", 900, 0.5, "bg0"},
		{"tight", 400, 0.5, "bg0"},
		{"no-such-mode", 900, 0.5, "bg0"},
		{"wake", 900, 0.5, ""},
		{"wake", 400, 5, ""},
		{"wake", 140, 0.5, "bg0"},
		{"wake", 900, 15, "bg0"},
		{"tight-under-25", 400, 5, ""},
		{"tight-under-25", 260, 0.5, ""},
		{"tight-under-25", 240, 0.5, "bg0"},
		{"tight-under-25", 900, 15, "bg0"},
	} {
		name := tc.mode
		if name == "" {
			name = "unset"
		}
		t.Run(fmt.Sprintf("%s,available=%d,avg10=%.1f", name, tc.avail, tc.avg10), func(t *testing.T) {
			t.Setenv("PHONE_PRESSURE_TRIGGER", tc.mode)
			c, psi := stallCore(t, 1, 1)
			avail := 900
			readMemOf = func(c *Core) memState { m := c.readMem(); m.totalKB, m.availKB = 1000, avail; return m }
			var logs strings.Builder
			c.log = log.New(&logs, "", 0)
			psi(0, 0)
			memCheck(c)
			avail = tc.avail
			psi(tc.avg10, int64(tc.avg10*10_000))
			c.lowMem.killed = time.Time{}
			c.memPressed()
			var got string
			for _, a := range c.apps {
				if a.ending {
					got = a.M.ID
				}
			}
			if got != tc.want {
				t.Fatalf("the trigger's check ended %q, want %q\n%s", got, tc.want, logs.String())
			}
			alone := tc.want != "" && tc.avail >= 150 && tc.avg10 < tightMemPSI
			if said := strings.Contains(logs.String(), "tight for the pressure trigger alone"); said != alone {
				t.Errorf("the log says the trigger alone made it tight: %v, want %v\n%s", said, alone, logs.String())
			}
			if tc.want != "" && !alone && !strings.Contains(logs.String(), ", the pressure trigger fired)") {
				t.Errorf("the log does not say the trigger fired:\n%s", logs.String())
			}
		})
	}
}

// The levels of a check after the trigger fired, by mode; tight-under-25
// counts what compressing would free as the levels do, for at most half
// its 25%, and so reads it under 25% available.
func TestPressedLevels(t *testing.T) {
	for _, tc := range []struct {
		m                  memState
		tight, wake, under memLevel
	}{
		{memState{totalKB: 1000, availKB: 900, psi: 0, stalled: 0}, memTight, memFine, memFine},
		{memState{totalKB: 1000, availKB: 300, psi: 1, stalled: 1}, memTight, memFine, memFine},
		{memState{totalKB: 1000, availKB: 249, psi: 1, stalled: 1}, memTight, memFine, memTight},
		{memState{totalKB: 1000, availKB: 200, swapKB: 50, psi: -1, stalled: -1}, memTight, memFine, memFine},
		{memState{totalKB: 1000, availKB: 120, swapKB: 200, psi: -1, stalled: -1}, memTight, memFine, memTight},
		{memState{totalKB: 1000, availKB: 140, psi: -1, stalled: -1}, memTight, memTight, memTight},
		{memState{totalKB: 1000, availKB: 900, psi: 12, stalled: 30}, memTight, memTight, memTight},
		{memState{totalKB: 1000, availKB: 900, psi: 25, stalled: 25}, memLow, memLow, memLow},
		{memState{totalKB: 1000, availKB: 90, psi: -1, stalled: -1}, memLow, memLow, memLow},
		{memState{psi: -1, stalled: -1}, memTight, memFine, memFine},
	} {
		for mode, want := range map[triggerMode]memLevel{triggerTight: tc.tight, triggerWake: tc.wake, triggerTightUnder: tc.under} {
			if got := tc.m.pressed(mode); got != want {
				t.Errorf("%+v, %v: %v, want %v", tc.m, mode, got, want)
			}
		}
	}
	for v, want := range map[string]struct {
		mode    triggerMode
		ok      bool
		counted int
		said    string
	}{
		"":               {triggerTight, true, tightMemFree, "which makes memory tight"},
		"tight":          {triggerTight, true, tightMemFree, "which makes memory tight (PHONE_PRESSURE_TRIGGER=tight)"},
		"wake":           {triggerWake, true, tightMemFree, "which only brings the check (the levels by the numbers alone) (PHONE_PRESSURE_TRIGGER=wake)"},
		"tight-under-25": {triggerTightUnder, true, triggerFree, "which makes memory tight under 25% available (PHONE_PRESSURE_TRIGGER=tight-under-25)"},
		"Wake":           {triggerTight, false, tightMemFree, `which makes memory tight (PHONE_PRESSURE_TRIGGER="Wake" is no mode: tight, wake, tight-under-25)`},
	} {
		t.Setenv("PHONE_PRESSURE_TRIGGER", v)
		mode, ok := pressureTrigger()
		if mode != want.mode || ok != want.ok || swapCounted() != want.counted || triggerSaid() != want.said {
			t.Errorf("%q: %v %v, compression counted under %d%%, said %q; want %v %v, %d%%, %q",
				v, mode, ok, swapCounted(), triggerSaid(), want.mode, want.ok, want.counted, want.said)
		}
	}
}

// The last step's window: the share of the time every task stalled
// together, over at least thrashFor, the oldest sample dropped once a
// newer one still spans it; a second without a stall in it does not
// start it over, a total that fell (a new group) or none does.
func TestLastStepWindow(t *testing.T) {
	t0 := time.Unix(1000, 0)
	var l lastStep
	at := func(s int, full int64) (float64, time.Duration) {
		return l.next(fullSample{t0.Add(time.Duration(s) * time.Second), full})
	}
	for s := range 10 {
		if share, d := at(s, int64(s)*700_000); share != 0 || d != time.Duration(s)*time.Second {
			t.Fatalf("%d s in: %.0f%% over %v, want nothing yet", s, share, d)
		}
	}
	if share, d := at(10, 7_000_000); share != 70 || d != 10*time.Second {
		t.Fatalf("10 s at 70%%: %.0f%% over %v", share, d)
	}
	if share, d := at(11, 7_000_000); share != 63 || d != 10*time.Second {
		t.Fatalf("then a second with no stall: %.0f%% over %v, want 63%% over the last 10 s", share, d)
	}
	if !strings.Contains(l.said(), "63% of the last 10.0 s") {
		t.Fatalf("said %q", l.said())
	}
	if share, d := at(12, 100); share != 0 || d != 0 || l.said() != "" {
		t.Fatalf("a total that fell: %.0f%% over %v, said %q", share, d, l.said())
	}
	if share, d := at(13, -1); share != 0 || d != 0 || len(l.at) != 0 {
		t.Fatalf("no full line: %.0f%% over %v, %d samples kept", share, d, len(l.at))
	}
}

// thrashCore is stallCore whose foreground app shows a page (its web
// process a sleep) and whose clock moves a second at each memCheck; psi
// writes avg10 and the some and full totals.
func thrashCore(t *testing.T, frozen, running int) (*Core, func(avg10 float64, some, full int64)) {
	t.Helper()
	c, _ := stallCore(t, frozen, running)
	clock := time.Unix(1000, 0)
	saved := memNow
	memNow = func() time.Time { clock = clock.Add(time.Second); return clock }
	t.Cleanup(func() { memNow = saved })
	fg := c.fg
	fg.out = make(chan outbound, 16)
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET, 0)
	if err != nil {
		t.Fatal(err)
	}
	syscall.Close(fds[1])
	fc, err := net.FileConn(os.NewFile(uintptr(fds[0]), "ctl"))
	if err != nil {
		t.Fatal(err)
	}
	p := &webProc{app: fg, cmd: cmd, ctl: fc.(*net.UnixConn)}
	c.webprocs = map[string]*webProc{fg.M.ID: p}
	c.webviews = map[string]*webView{"fg/main/page": {proc: p, key: "fg/main/page", src: "https://kario.example/big",
		url: "https://kario.example/big/2", title: "Big", visible: true}}
	dir := c.cg.base
	return c, func(avg10 float64, some, full int64) {
		s := fmt.Sprintf("some avg10=%.2f avg60=0.00 avg300=0.00 total=%d\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=%d\n", avg10, some, full)
		if err := os.WriteFile(filepath.Join(dir, "memory.pressure"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// The foreground app's own page holds the phone in reclaim (QEMU, 485 MB,
// no swap: over an hour, no OOM kill): every task stalls together most of
// the time and nothing is left in the background to end. A frozen app in
// the background goes first; then, every task having stalled together 30%
// of 10 s, the cleanup ends the foreground app's pages (the app itself
// stays), the page waits for Reload with why in its place, and the app is
// told. Before, it said only that no background app was left, once a
// minute, for as long as it lasted.
func TestLastStepEndsTheForegroundPages(t *testing.T) {
	c, psi := thrashCore(t, 1, 0)
	var some, full int64
	check := func(full1s int64) string {
		some, full = some+700_000, full+full1s
		psi(70, some, full)
		return memCheck(c)
	}
	check(300_000)
	if e := check(300_000); e != "bg0" {
		t.Fatalf("the frozen app in the background: ended %q first, want bg0", e)
	}
	for i := range 10 {
		check(300_000)
		if c.webprocs["fg"] == nil {
			t.Fatalf("the foreground's pages ended %d s after nothing else was left, want %v", i, thrashFor)
		}
	}
	check(300_000)
	if c.webprocs["fg"] != nil || c.fg.ending || c.LowMemoryForegroundPageStops() != 1 {
		t.Fatalf("10 s at 30%%: the pages still there %v, the app ending %v, %d foreground page stops",
			c.webprocs["fg"] != nil, c.fg.ending, c.LowMemoryForegroundPageStops())
	}
	if open, held := c.webOOMOpen(webWant{c.fg, "https://kario.example/big"}, "fg/main/page"); !held || open != "" {
		t.Fatalf("the page opens again at once (%q): it would fill the memory again", open)
	}
	if why := c.webOOMHeldWhy("fg/main/page", "https://kario.example/big"); why != webThrashWhy() {
		t.Fatalf("its place says %q, want %q", why, webThrashWhy())
	}
	var told ui.WebState
	for len(c.fg.out) > 0 {
		if m := (<-c.fg.out).m; m.Event == ui.EventWeb {
			_ = json.Unmarshal([]byte(m.Value), &told)
		}
	}
	if told.Error != webThrashWhy() || told.Node != "page" || told.URL != "https://kario.example/big/2" {
		t.Fatalf("the app was told %+v", told)
	}
	if !c.webOOMReload("fg/main/page", "https://kario.example/big") {
		t.Fatal("Reload does not open it again")
	}
	if open, held := c.webOOMOpen(webWant{c.fg, "https://kario.example/big"}, "fg/main/page"); held || open != "https://kario.example/big/2" {
		t.Fatalf("after Reload: %q, held %v", open, held)
	}
}

// Thrashing that does not hold every task (under thrashFull), or holds
// them only a while, ends no foreground page; nor does it while something
// in the background is left to end, nor without a page.
func TestLastStepOnlyWhenEverythingStalls(t *testing.T) {
	for _, tc := range []struct {
		what    string
		running int
		avg10   float64
		full    []int64
		noPage  bool
	}{
		{"20% of every second", 0, 90, slices.Repeat([]int64{200_000}, 15), false},
		{"5 s at 40%, then 5%", 0, 90, append(slices.Repeat([]int64{400_000}, 5), slices.Repeat([]int64{50_000}, 10)...), false},
		{"no page in front", 0, 90, slices.Repeat([]int64{900_000}, 15), true},
		{"tight, a running app left in the background", 1, 15, slices.Repeat([]int64{900_000}, 15), false},
	} {
		c, psi := thrashCore(t, 0, tc.running)
		if tc.noPage {
			c.webviews = map[string]*webView{}
			c.webprocs = map[string]*webProc{}
		}
		var some, full int64
		for _, f := range tc.full {
			some, full = some+950_000, full+f
			psi(tc.avg10, some, full)
			memCheck(c)
		}
		if c.LowMemoryForegroundPageStops() != 0 || !tc.noPage && c.webprocs["fg"] == nil || c.fg.ending {
			t.Errorf("%s: %d foreground page stops, the app ending %v", tc.what, c.LowMemoryForegroundPageStops(), c.fg.ending)
		}
	}
}

// The loop that runs the checks is stuck too (QEMU, 485 MB: no check for
// 246 s while every task stalled together 34-62% of the time, the pages
// ended 4 minutes late). The stuck watch's trigger, thrashFull of
// thrashFor, ends the foreground app's web process tree from outside the
// loop once the loop has made no check for thrashFor, and only once; the
// loop holds its pages as the last step's once it is back, at its next
// check or at the process's end, whichever comes first, and counts them
// once, not as a crash.
func TestStuckWatchEndsThePagesOffTheLoop(t *testing.T) {
	if got, want := stuckTrigger(), "full 2500000 10000000"; got != want {
		t.Fatalf("the trigger %q, want %q", got, want)
	}
	var killed []*stuckTarget
	saved := stuckKill
	stuckKill = func(x *stuckTarget) { killed = append(killed, x) }
	t.Cleanup(func() { stuckKill = saved })
	for _, back := range []string{"its next check", "the process's end"} {
		killed = nil
		c, psi := thrashCore(t, 0, 0)
		var logs strings.Builder
		c.log = log.New(&logs, "", 0)
		p := c.webprocs["fg"]
		psi(0, 0, 0)
		memCheck(c)
		checked := loopEpoch.Add(time.Duration(c.lowMem.stuck.checked.Load()))
		if c.stuckEnd(checked.Add(thrashFor-time.Second)) || len(killed) != 0 {
			t.Fatalf("%s: ended with the loop's last check %v before", back, thrashFor-time.Second)
		}
		if !c.stuckEnd(checked.Add(thrashFor)) || len(killed) != 1 || killed[0].p != p || killed[0].dir != c.cg.dir("fg.web") {
			t.Fatalf("%s: no check for %v: %d ended, want the foreground's web process tree", back, thrashFor, len(killed))
		}
		if c.stuckEnd(checked.Add(3*thrashFor)) || len(killed) != 1 {
			t.Fatalf("%s: ended again", back)
		}
		if !strings.Contains(logs.String(), "ending the pages of foreground app fg from outside the loop") {
			t.Fatalf("%s: logged %q", back, logs.String())
		}
		if back == "its next check" {
			memCheck(c)
		}
		c.webProcEnded(p)
		memCheck(c)
		if c.webprocs["fg"] != nil || c.LowMemoryForegroundPageStops() != 1 || c.webEnded != 0 || c.fg.ending {
			t.Fatalf("back at %s: the pages still there %v, %d foreground page stops, %d web process crashes, the app ending %v",
				back, c.webprocs["fg"] != nil, c.LowMemoryForegroundPageStops(), c.webEnded, c.fg.ending)
		}
		if why := c.webOOMHeldWhy("fg/main/page", "https://kario.example/big"); why != webThrashWhy() {
			t.Fatalf("back at %s: the page's place says %q, want %q", back, why, webThrashWhy())
		}
	}
	c, _ := thrashCore(t, 0, 0)
	c.webprocs = map[string]*webProc{}
	memCheck(c)
	if c.stuckEnd(memNow().Add(time.Minute)) {
		t.Fatal("ended something with no page in front")
	}
}

// stuckKill ends the target's whole tree: its group's cgroup.kill where it
// has one, and the process.
func TestStuckKill(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	kill := filepath.Join(dir, "cgroup.kill")
	if err := os.WriteFile(kill, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	stuckKill(&stuckTarget{p: &webProc{cmd: cmd}, dir: dir, kill: true})
	if err := cmd.Wait(); err == nil || !strings.Contains(err.Error(), "killed") {
		t.Errorf("the process: %v, want killed", err)
	}
	if raw, _ := os.ReadFile(kill); string(raw) != "1" {
		t.Errorf("cgroup.kill: %q, want 1", raw)
	}
}

// After a fill both wait, the cleanup held back, until the group stalls on
// memory under tightMemPSI of a while, not until avg10 is that low too (14
// s on QEMU). The cleanup then judges the stall from then on, not the
// fill's: with avg10 still at 35% it ends no background app.
func TestMemFillWaitsForTheStallToStop(t *testing.T) {
	shorten(t, &memSettleFor, 400*time.Millisecond)
	recordOOMScores(t)
	savedMem, savedPressure := readMemOf, memFillPressureOf
	t.Cleanup(func() { readMemOf, memFillPressureOf = savedMem, savedPressure })
	for _, stops := range []bool{true, false} {
		c, base := memFillCore(t)
		// settle takes the time of its first sample before it reads the
		// stall: a pause in between as long as the window reads as none.
		shorten(t, &memSettleIn, 500*time.Millisecond)
		canary := &App{M: &Manifest{ID: "com.test.canary", Name: "canary"}, running: true, frozen: true, proc: &os.Process{}}
		c.apps = append(c.apps, canary)
		// Not running at the Shutdown: it waits for a running app's process.
		t.Cleanup(func() { canary.running = false })
		// The group's stall (some, µs) when mem-fill or the cleanup reads
		// it, from the clock, as the loop may pause anywhere between
		// settle's samples: 2 s before the fill, 2.5 s more from the loop's
		// first turn in it; after it, unless it stops, all the time until
		// mem-fill gives the cleanup a sample of its own.
		avg10, filled := 0.0, time.Time{}
		total := func() int64 {
			switch {
			case filled.IsZero():
				return 2_000_000
			case stops:
				return 4_500_000
			case c.lowMem.sample.at.After(filled):
				return c.lowMem.sample.some
			}
			return 4_500_000 + time.Since(filled).Microseconds()
		}
		readMemOf = func(c *Core) memState {
			m := c.readMem()
			m.totalKB, m.availKB, m.psi, m.some = 1000, 900, avg10, total()
			return m
		}
		memFillPressureOf = func(*memFillRun) string {
			return fmt.Sprintf("some avg10=%.2f avg60=9.00 avg300=2.00 total=%d\n", avg10, total())
		}
		c.checkMemory()
		avg10 = 35
		k := &fakeOOMKiller{c: c, base: base, victims: []*App{c.appByID("com.test.frozen")}}
		k.start()
		c.Post(func() { filled = time.Now() })
		before := time.Unix(1, 0)
		c.lowMem.killed, c.lowMem.pressed = before, true
		var out strings.Builder
		err := (&Runner{C: c, Out: &out}).memFill("com.test.frozen 64")
		if stops {
			if err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			for _, s := range []string{"memory stall (some) 2.5 s", "memory some avg10 35.0% then"} {
				if !strings.Contains(out.String(), s) {
					t.Errorf("no %q in\n%s", s, out.String())
				}
			}
		} else if err == nil || !strings.Contains(err.Error(), "the group's memory still stalled") {
			t.Errorf("the stall goes on: error %v\n%s", err, out.String())
		}
		if !c.lowMem.killed.Equal(before) || c.lowMem.pressed {
			t.Errorf("the stall stops %v: the cleanup's last kill %v (want %v), pressed %v", stops, c.lowMem.killed, before, c.lowMem.pressed)
		}
		c.lowMem.checked = time.Time{}
		c.checkMemory()
		if canary.ending {
			t.Errorf("the stall stops %v: the cleanup ended a background app for the fill's stall (avg10 35%%)", stops)
		}
	}
}
