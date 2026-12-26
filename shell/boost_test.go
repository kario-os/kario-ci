package shell

import (
	"bytes"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// boostTest is a Core on a cgroupfs laid out as the phone's: the Shell
// (and the renderer) in phone-display.service, apps in scopes under
// phone-apps.slice, on cores as the 6T's (four little at 385, four big).
type boostTest struct {
	t          *testing.T
	c          *Core
	root, cpus string
	logs       *bytes.Buffer
}

const boostShellRel = "system.slice/phone-display.service"

func newBoostTest(t *testing.T, apps ...string) *boostTest {
	t.Helper()
	root, cpus := t.TempDir(), t.TempDir()
	files := map[string]string{"system.slice/cpu.uclamp.min": "0.00", boostShellRel + "/cpu.uclamp.min": "0.00",
		boostShellRel + "/cpu.uclamp.max": "max", boostShellRel + "/cpu.stat": "usage_usec 1000\nuser_usec 800\n",
		"phone-apps.slice/cpu.uclamp.min": "0.00"}
	cg := &cgroups{scopes: true, dirs: map[string]string{}}
	for _, id := range apps {
		scope := "phone-apps.slice/app-" + id + "-1.scope"
		files[scope+"/cpu.uclamp.min"], files[scope+"/cpu.uclamp.max"] = "0.00", "max"
		cg.dirs[id] = filepath.Join(root, scope)
	}
	for i := 0; i < 8; i++ {
		files[filepath.Join(cpus, "cpu"+strconv.Itoa(i), "cpu_capacity")] = map[bool]string{true: "385", false: "1024"}[i < 4]
	}
	for name, body := range files {
		p := name
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, name)
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var logs bytes.Buffer
	c := &Core{log: log.New(&logs, "", 0), ev: make(chan func(), 64), cg: cg}
	c.boost.setup(root, boostShellRel, cpus, 40, 50*time.Millisecond)
	if c.boost.off != "" {
		t.Fatal(c.boost.off)
	}
	c.boost.cpu = c.uiCPU()
	return &boostTest{t: t, c: c, root: root, cpus: cpus, logs: &logs}
}

// used sets the CPU time the Shell's group used so far.
func (bt *boostTest) used(ms int) {
	bt.t.Helper()
	p := filepath.Join(bt.root, boostShellRel, "cpu.stat")
	if err := os.WriteFile(p, []byte("usage_usec "+strconv.Itoa(ms*1000)+"\n"), 0o644); err != nil {
		bt.t.Fatal(err)
	}
}

func (bt *boostTest) app(id string) *App {
	return &App{M: &Manifest{ID: id, Name: id}, running: true}
}

// at is the value of a group's file.
func (bt *boostTest) at(group, file string) string {
	return cgRead(filepath.Join(bt.root, group, file))
}

// floors are the Shell's and the app scopes' cpu.uclamp.min.
func (bt *boostTest) floors(ids ...string) []string {
	out := []string{bt.at(boostShellRel, "cpu.uclamp.min")}
	for _, id := range ids {
		out = append(out, bt.at("phone-apps.slice/app-"+id+"-1.scope", "cpu.uclamp.min"))
	}
	return out
}

func (bt *boostTest) want(what string, got []string, want ...string) {
	bt.t.Helper()
	if strings.Join(got, " ") != strings.Join(want, " ") {
		bt.t.Errorf("%s: floors %v, want %v", what, got, want)
	}
}

// pump runs the loop's closures until cond holds.
func (bt *boostTest) pump(what string, cond func() bool) {
	bt.t.Helper()
	end := time.After(5 * time.Second)
	for !cond() {
		select {
		case f := <-bt.c.ev:
			f()
		case <-time.After(5 * time.Millisecond):
		case <-end:
			bt.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (bt *boostTest) off() bool { return bt.c.boost.since.IsZero() }

// A key or a touch boosts the Shell's group and the app in front for the
// window after it, an animation for as long as it lasts; then the floor
// is 0 again. The parents' floors are lifted so that the groups' count.
func TestBoostOnInputAndMotion(t *testing.T) {
	bt := newBoostTest(t, "calc")
	c := bt.c
	c.fg = bt.app("calc")
	c.boostFront(nil)
	bt.want("idle", bt.floors("calc"), "0.00", "0.00")

	c.displayInput()
	bt.want("after a key", bt.floors("calc"), "40", "40")
	for _, p := range []string{"system.slice", "phone-apps.slice"} {
		if got := bt.at(p, "cpu.uclamp.min"); got != "40" {
			t.Errorf("%s: cpu.uclamp.min %q, want the boost's allowed", p, got)
		}
	}
	keyAt := time.Now()
	for i := 0; i < 3; i++ {
		time.Sleep(20 * time.Millisecond)
		c.displayInput()
	}
	bt.pump("the window to end", bt.off)
	if held := time.Since(keyAt); held < 50*time.Millisecond+60*time.Millisecond {
		t.Errorf("dropped %s after the first of keys 20 ms apart, before the last one's window", held)
	}
	bt.want("idle again", bt.floors("calc"), "0", "0")
	if got := bt.at("system.slice", "cpu.uclamp.min"); got != "40" {
		t.Errorf("the parent's allowance went: %q", got)
	}

	c.displayMotion(true)
	bt.want("animating", bt.floors("calc"), "40", "40")
	time.Sleep(120 * time.Millisecond)
	for len(c.ev) > 0 {
		(<-c.ev)()
	}
	bt.want("still animating past the window", bt.floors("calc"), "40", "40")
	c.displayMotion(false)
	bt.want("the animation over", bt.floors("calc"), "0", "0")

	r := c.boostReport()
	if r["boosts"] != 2 || r["on"] != false || r["boosted_ms"].(int64) < 150 || r["little"] != "37.59" {
		t.Errorf("report %v", r)
	}
}

// With the screen off there is no floor: a key that lights the screen
// boosts once it is on, an animation left running does not hold it.
func TestBoostDropsWithTheScreenOff(t *testing.T) {
	bt := newBoostTest(t, "calc")
	c := bt.c
	c.fg = bt.app("calc")
	c.boostMotion(true)
	c.boostInput()
	bt.want("boosted", bt.floors("calc"), "40", "40")
	c.screenOff("power key")
	bt.want("screen off", bt.floors("calc"), "0", "0")
	c.boostInput()
	bt.want("a key with the screen off", bt.floors("calc"), "0", "0")
	c.screen.off = false
	c.boostInput()
	bt.want("lit", bt.floors("calc"), "40", "40")
}

// The boost follows the app in front; the one that left it is capped at
// the little cores and the one in front may use any core.
func TestBoostFollowsTheFront(t *testing.T) {
	bt := newBoostTest(t, "calc", "music")
	c := bt.c
	calc, music := bt.app("calc"), bt.app("music")
	c.fg = calc
	c.boostFront(nil)
	// An animation holds the boost with no window to outlast: the groups
	// here are files on a disk, where a write may take milliseconds.
	c.boostMotion(true)
	bt.want("calc in front", bt.floors("calc", "music"), "40", "40", "0.00")
	c.fg = music
	c.boostFront(calc)
	bt.want("music in front", bt.floors("calc", "music"), "40", "0", "40")
	if got := bt.at("phone-apps.slice/app-calc-1.scope", "cpu.uclamp.max"); got != "37.59" {
		t.Errorf("calc in the background: cpu.uclamp.max %q, want the little cores'", got)
	}
	c.fg = calc
	c.boostFront(music)
	for id, want := range map[string]string{"calc": "max", "music": "37.59"} {
		if got := bt.at("phone-apps.slice/app-"+id+"-1.scope", "cpu.uclamp.max"); got != want {
			t.Errorf("%s: cpu.uclamp.max %q, want %q", id, got, want)
		}
	}
	c.fg = nil
	c.boostFront(calc)
	bt.want("home", bt.floors("calc", "music"), "40", "0", "0")
	if got := bt.at("phone-apps.slice/app-calc-1.scope", "cpu.uclamp.max"); got != "37.59" {
		t.Errorf("calc behind the idle screen: cpu.uclamp.max %q", got)
	}
}

// A parent's floor is only ever raised: one above the boost's stays, and
// a slice systemd made again (at 0) is lifted at the next boost.
func TestBoostLiftsParentsOnly(t *testing.T) {
	bt := newBoostTest(t, "calc")
	c := bt.c
	if err := os.WriteFile(filepath.Join(bt.root, "system.slice", "cpu.uclamp.min"), []byte("60.00"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.fg = bt.app("calc")
	c.boostInput()
	if got := bt.at("system.slice", "cpu.uclamp.min"); got != "60.00" {
		t.Errorf("a higher parent's floor lowered to %q", got)
	}
	bt.pump("the window to end", bt.off)
	if err := os.WriteFile(filepath.Join(bt.root, "phone-apps.slice", "cpu.uclamp.min"), []byte("0.00"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.boostInput()
	if got := bt.at("phone-apps.slice", "cpu.uclamp.min"); got != "40" {
		t.Errorf("a slice made again: cpu.uclamp.min %q, want lifted", got)
	}
	if _, err := os.Stat(filepath.Join(bt.root, "cpu.uclamp.min")); err == nil {
		t.Error("wrote the root group's floor, which the kernel does not have")
	}
}

// coldOpen starts a's cold boost and puts a in front, as Launch does.
func (bt *boostTest) coldOpen(a *App) {
	started := bt.c.boostCold(a)
	was := bt.c.fg
	bt.c.fg = a
	bt.c.boostFront(was)
	started()
}

func (bt *boostTest) page(a *App, id string) {
	bt.c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: &ui.Screen{ID: id, Title: id}})
}

func (bt *boostTest) colds(want map[string]int) {
	bt.t.Helper()
	r := bt.c.boostReport()
	got, _ := r["cold_ended"].(map[string]int)
	if len(got) != len(want) {
		bt.t.Errorf("cold boosts ended %v, want %v", got, want)
		return
	}
	for k, n := range want {
		if got[k] != n {
			bt.t.Errorf("cold boosts ended %v, want %v", got, want)
		}
	}
}

// An app opened from cold has the floor, with the Shell's group, from its
// start until its first page, past a key's window; the page then has a
// key's window to reach the panel. A later page boosts nothing.
func TestBoostColdStartUntilTheFirstPage(t *testing.T) {
	bt := newBoostTest(t, "calc")
	c := bt.c
	c.crashes = []CrashRecord{}
	calc := bt.app("calc")
	bt.coldOpen(calc)
	bt.want("starting", bt.floors("calc"), "40", "40")
	time.Sleep(3 * c.boost.hold)
	for len(c.ev) > 0 {
		(<-c.ev)()
	}
	bt.want("starting past a key's window", bt.floors("calc"), "40", "40")
	bt.page(calc, "main")
	paged := time.Now()
	if c.boost.cold != nil {
		t.Fatal("the first page did not end the cold start's boost")
	}
	bt.want("the first page on its way to the panel", bt.floors("calc"), "40", "40")
	bt.pump("the page's window to end", bt.off)
	if d := time.Since(paged); d < c.boost.hold || d > c.boost.coldMax {
		t.Errorf("the floor went %s after the first page, want a key's window (%s)", d, c.boost.hold)
	}
	bt.want("shown", bt.floors("calc"), "0", "0")
	bt.page(calc, "detail")
	bt.want("a later page", bt.floors("calc"), "0", "0")
	r := c.boostReport()
	if r["boosts"] != 1 || r["cold_on"] != false || r["cold_ms"].(int64) < 150 || r["cold_max_ms"] != coldBoostMax.Milliseconds() {
		t.Errorf("report %v", r)
	}
	bt.colds(map[string]int{"page": 1})
}

// A start whose first page never comes loses the floor at the cap; its
// page after that boosts nothing.
func TestBoostColdStartCapped(t *testing.T) {
	bt := newBoostTest(t, "calc")
	c := bt.c
	c.crashes = []CrashRecord{}
	c.boost.coldMax = 150 * time.Millisecond
	calc := bt.app("calc")
	opened := time.Now()
	bt.coldOpen(calc)
	bt.want("starting", bt.floors("calc"), "40", "40")
	bt.pump("the cap", bt.off)
	if d := time.Since(opened); d < c.boost.coldMax {
		t.Errorf("the floor went %s after the start, before the cap", d)
	}
	bt.want("capped", bt.floors("calc"), "0", "0")
	bt.page(calc, "main")
	bt.want("its page after the cap", bt.floors("calc"), "0", "0")
	bt.colds(map[string]int{"cap": 1})
}

// The cold boost ends at once when the app leaves the front (home, or
// another app opened: one at a time), when the screen goes off (it does
// not come back with the screen) and when its process ends. Only the
// starting app's group and the Shell's are written.
func TestBoostColdStartEnds(t *testing.T) {
	bt := newBoostTest(t, "calc", "music", "notes")
	c := bt.c
	c.crashes = []CrashRecord{}
	calc, music := bt.app("calc"), bt.app("music")
	bt.coldOpen(calc)
	bt.want("calc starting", bt.floors("calc", "music", "notes"), "40", "40", "0.00", "0.00")
	bt.coldOpen(music)
	bt.want("music opened while calc starts", bt.floors("calc", "music", "notes"), "40", "0", "40", "0.00")
	c.fg = nil
	c.boostFront(music)
	bt.want("home", bt.floors("calc", "music", "notes"), "0", "0", "0", "0.00")
	bt.coldOpen(calc)
	c.screenOff("power key")
	bt.want("screen off", bt.floors("calc", "music", "notes"), "0", "0", "0", "0.00")
	c.screen.off = false
	c.boostSync()
	bt.want("lit again", bt.floors("calc", "music", "notes"), "0", "0", "0", "0.00")
	bt.coldOpen(music)
	music.running = false
	c.boostSync()
	bt.want("music ended while it started", bt.floors("calc", "music", "notes"), "0", "0", "0", "0.00")
	if c.boost.cold != nil {
		t.Error("a cold boost outlived its app")
	}
	bt.colds(map[string]int{"left": 2, "off": 1, "ended": 1})
}

// An app that keeps crashing gets no boost for its start, and the screen
// off none either.
func TestBoostColdStartNotForACrashLoop(t *testing.T) {
	bt := newBoostTest(t, "calc")
	c := bt.c
	calc := bt.app("calc")
	for i := 0; i < crashLoopCount; i++ {
		c.crashes = append(c.crashes, CrashRecord{Time: c.now().Add(-time.Duration(i) * time.Minute), App: "calc"})
	}
	bt.coldOpen(calc)
	bt.want("crash looping", bt.floors("calc"), "0.00", "0.00")
	c.crashes = []CrashRecord{}
	c.screen.off = true
	bt.coldOpen(calc)
	bt.want("screen off", bt.floors("calc"), "0.00", "0.00")
	if r := c.boostReport(); r["boosts"] != 0 || r["cold_on"] != false {
		t.Errorf("report %v", r)
	}
}

// A cold start has the floor before its process is there: the Shell's
// group from Launch's decision on, the app's new group from when spawn has
// made it (boostBorn), the app it leaves none; it holds while Launch puts
// the app in front. A start that fails ends it. PHONE_BOOST_COLD_MS=0
// turns off the cold start's boost, not the keys'.
func TestBoostColdStartBeforeItsProcess(t *testing.T) {
	bt := newBoostTest(t, "calc", "music")
	c := bt.c
	c.crashes = []CrashRecord{}
	calc, music := bt.app("calc"), bt.app("music")
	calc.running = false
	c.fg = music
	c.boostFront(nil)
	c.boostInput()
	bt.want("a key in music", bt.floors("calc", "music"), "40", "0.00", "40")
	started := c.boostCold(calc)
	bt.want("calc about to start", bt.floors("calc", "music"), "40", "0.00", "0")
	time.Sleep(2 * c.boost.hold)
	for len(c.ev) > 0 {
		(<-c.ev)()
	}
	if c.boost.cold != calc {
		t.Fatal("the start's boost ended before Launch put the app in front")
	}
	c.boostBorn(music)
	bt.want("another app's group", bt.floors("calc", "music"), "40", "0.00", "0")
	c.boostBorn(calc)
	bt.want("its group made", bt.floors("calc", "music"), "40", "40", "0")
	calc.running = true
	c.fg = calc
	c.boostFront(music)
	started()
	bt.want("in front", bt.floors("calc", "music"), "40", "40", "0")
	bt.page(calc, "main")
	bt.pump("the first page's window to end", bt.off)
	bt.want("shown", bt.floors("calc", "music"), "0", "0", "0")

	calc.running = false
	c.boostCold(calc)()
	if c.boost.cold != nil || c.boost.coldStarting {
		t.Errorf("a start that failed kept its boost: cold %v, starting %v", c.boost.cold != nil, c.boost.coldStarting)
	}
	bt.colds(map[string]int{"page": 1, "ended": 1})

	t.Setenv("PHONE_BOOST_COLD_MS", "0")
	off := &Core{log: log.New(io.Discard, "", 0), ev: make(chan func(), 4), cgOff: "test"}
	off.setupBoost()
	if off.boost.coldMax != 0 || off.boost.hold != boostHold {
		t.Errorf("PHONE_BOOST_COLD_MS=0: the cap %s, the window %s", off.boost.coldMax, off.boost.hold)
	}
	c.fg = nil
	c.boostFront(calc)
	c.boost.coldMax = 0
	c.boostCold(calc)()
	bt.want("a cold start, its boost off", bt.floors("calc", "music"), "0", "0", "0")
	c.boostInput()
	bt.want("a key, the cold start's boost off", bt.floors("calc", "music"), "40", "0", "0")
}

// Opened with no process, an app has the floor at once, before it says
// hello, and loses it once its first page is in; opened again while it
// runs, or started in the background (a push), it has none. A real
// Launch: the groups are the fake tree's, the Shell's alone (no app
// groups without cgroups).
func TestBoostColdOpen(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{"test.slowchoice": ""})
	bt := newBoostTest(t)
	r.c.boost = boostShell{}
	r.c.boost.setup(bt.root, boostShellRel, t.TempDir(), 40, 50*time.Millisecond)
	floor := func() string { return bt.at(boostShellRel, "cpu.uclamp.min") }
	a := r.app(probeID)
	r.c.Launch(a, "")
	if got := floor(); got != "40" {
		t.Fatalf("opened from cold: the Shell's group's floor %q, want 40", got)
	}
	if !r.until(fakeAppHello, func() bool { return a.ready && len(a.stack) > 0 && !a.stale || !a.running }) || !a.running {
		t.Fatal("the probe showed no page")
	}
	if !r.until(5*time.Second, func() bool { return floor() == "0" }) {
		t.Fatalf("the floor %q after the first page", floor())
	}
	r.c.GoHome()
	r.c.Launch(a, "")
	r.pump(100 * time.Millisecond)
	if got := floor(); got != "0" {
		t.Errorf("opened again while it runs: the floor %q", got)
	}
	bg := r.app("test.slowchoice")
	r.c.GoHome()
	r.c.deliverBackground(bg, ui.Msg{T: ui.MsgEvent, Event: ui.EventPushKeyChanged}, pushWakeBudget, true, "test")
	if !bg.running {
		t.Fatal("not started in the background")
	}
	if got := floor(); got != "0" {
		t.Errorf("started in the background: the floor %q", got)
	}
	if !r.until(fakeAppHello, func() bool { return len(bg.stack) > 0 || !bg.running }) {
		t.Fatal("the background app showed no page")
	}
	if got := floor(); got != "0" {
		t.Errorf("a background start's page: the floor %q", got)
	}
	r.c.kill(a)
	r.c.kill(bg)
	r.ended(a, 5*time.Second)
	r.ended(bg, 5*time.Second)
}

// The floor is in the app's group before the app's first instruction:
// held by the launcher until the Shell has moved it into its group (a
// kernel without CLONE_INTO_CGROUP; systemd's scopes on the phone), the
// app finds its group and the Shell's at 40 once let go. A real Launch on
// a fake group tree; the app's script reads what it finds, then the
// group's cpu.uclamp.max, a pipe the Shell writes as it puts the app in
// front, so a Shell that wrote the floor only after that fails.
func TestBoostColdOpenFloorBeforeTheFirstInstruction(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{})
	bt := newBoostTest(t)
	r.c.boost = boostShell{}
	r.c.boost.setup(bt.root, boostShellRel, bt.cpus, 40, 50*time.Millisecond)
	base := filepath.Join(bt.root, "phone-apps.slice")
	group := filepath.Join(base, "app."+probeID)
	// A directory made on a disk has no group files: this group is one
	// left from an earlier start, which the Shell reuses.
	if err := os.MkdirAll(group, 0o755); err != nil {
		t.Fatal(err)
	}
	for file, v := range map[string]string{"cpu.uclamp.min": "0.00", "cgroup.procs": ""} {
		if err := os.WriteFile(filepath.Join(group, file), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	front := filepath.Join(group, "cpu.uclamp.max")
	if err := syscall.Mkfifo(front, 0o644); err != nil {
		t.Fatal(err)
	}
	r.c.cg = &cgroups{base: base, feat: cgFeatures{Freezer: true, Memory: true, Pids: true, CPU: true}}
	defer func() { r.c.cg = nil }()
	seen := filepath.Join(t.TempDir(), "seen")
	script := "#!/bin/sh\neval \"head -c 1 <&$PHONE_SANDBOX_HOLD\" >/dev/null\n" +
		"echo \"$(cat " + strconv.Quote(filepath.Join(bt.root, boostShellRel, "cpu.uclamp.min")) + ") $(cat " +
		strconv.Quote(filepath.Join(group, "cpu.uclamp.min")) + ")\" >" + strconv.Quote(seen) + "\n" +
		"cat " + strconv.Quote(front) + " >/dev/null\n" +
		"exec " + strconv.Quote(os.Args[0]) + " -test.run='^TestFakeApp$'\n"
	if err := os.WriteFile(filepath.Join(r.c.cfg.AppBinDir, fakeAppExec), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	a := r.app(probeID)
	// A script that never reads the pipe fails the test instead of holding
	// the Shell.
	unblock := time.AfterFunc(20*time.Second, func() {
		if f, err := os.OpenFile(front, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
			time.Sleep(time.Second)
			f.Close()
		}
	})
	r.c.Launch(a, "")
	unblock.Stop()
	got, err := os.ReadFile(seen)
	for file, v := range map[string]string{"cpu.uclamp.max": "max", "cgroup.procs": ""} {
		_ = os.Remove(filepath.Join(group, file))
		if err := os.WriteFile(filepath.Join(group, file), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err != nil || string(got) != "40 40\n" {
		t.Errorf("let go, the app found the Shell's and its group's floors %q (%v), want 40 40", got, err)
	}
	if !r.until(fakeAppHello, func() bool { return a.ready && len(a.stack) > 0 && !a.stale || !a.running }) || !a.running {
		t.Fatal("the probe showed no page")
	}
	floors := func() string {
		return bt.at(boostShellRel, "cpu.uclamp.min") + " " + cgRead(filepath.Join(group, "cpu.uclamp.min"))
	}
	if !r.until(5*time.Second, func() bool { return floors() == "0 0" }) {
		t.Errorf("the floors %q after the first page", floors())
	}
	r.c.kill(a)
	r.ended(a, 5*time.Second)
}

// A start that says hello but sends no page keeps the floor (hello is no
// page) until the user leaves it, or until its process ends, not until
// the cap.
func TestBoostColdOpenEndsWithTheApp(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{"test.dict": ""})
	bt := newBoostTest(t)
	r.c.boost = boostShell{}
	r.c.boost.setup(bt.root, boostShellRel, t.TempDir(), 40, 50*time.Millisecond)
	r.c.boost.coldMax = time.Minute
	floor := func() string { return bt.at(boostShellRel, "cpu.uclamp.min") }
	a := r.launch("test.dict")
	if got := floor(); !a.running || got != "40" {
		t.Fatalf("said hello, no page yet: running %v, the floor %q", a.running, got)
	}
	r.c.GoHome()
	if got := floor(); got != "0" {
		t.Errorf("left while it starts: the floor %q", got)
	}
	r.c.kill(a)
	if !r.ended(a, 5*time.Second) {
		t.Fatal("did not end")
	}
	r.launch("test.dict")
	if got := floor(); got != "40" {
		t.Fatalf("opened from cold again: the floor %q", got)
	}
	r.c.kill(a)
	if !r.ended(a, 5*time.Second) {
		t.Fatal("did not end")
	}
	if got := floor(); got != "0" || r.c.boost.cold != nil {
		t.Errorf("its process ended: the floor %q, cold %v", got, r.c.boost.cold != nil)
	}
	if got := r.c.boostReport()["cold_ended"].(map[string]int); got["left"] != 1 || got["ended"] != 1 || got["cap"] != 0 {
		t.Errorf("cold boosts ended %v", got)
	}
}

// The CPU time the Shell's group uses within the boosts is told from the
// rest: what a measurement weighs against the keys' times.
func TestBoostCountsCPU(t *testing.T) {
	bt := newBoostTest(t)
	c := bt.c
	bt.used(3)
	c.boostInput()
	bt.used(10)
	bt.pump("the window to end", bt.off)
	bt.used(12)
	c.boostMotion(true)
	bt.used(20)
	r := c.boostReport()
	if r["cpu_ms"] != int64(19) || r["cpu_boosted_ms"] != int64(15) || r["on"] != true {
		t.Errorf("report %v, want 19 ms of CPU, 15 of it boosted", r)
	}
	// A group read back lower (a renderer started again, without groups)
	// adds nothing.
	bt.used(5)
	c.boostMotion(false)
	bt.used(6)
	if r := c.boostReport(); r["cpu_ms"] != int64(20) || r["cpu_boosted_ms"] != int64(15) {
		t.Errorf("after a restart: %v", r)
	}
}

// Without uclamp for the groups nothing is written, and it says why; the
// windows are kept and counted all the same. A write that fails is logged
// once.
func TestBoostOffWithoutUclamp(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, boostShellRel), 0o755); err != nil {
		t.Fatal(err)
	}
	var b boostShell
	b.setup(root, boostShellRel, t.TempDir(), 40, 20*time.Millisecond)
	if !strings.Contains(b.off, "CONFIG_UCLAMP_TASK_GROUP") {
		t.Errorf("off %q", b.off)
	}
	c := &Core{log: log.New(io.Discard, "", 0), ev: make(chan func(), 4), boost: b}
	c.boostInput()
	c.boostMotion(true)
	c.boostMotion(false)
	end := time.After(5 * time.Second)
	for !c.boost.since.IsZero() {
		select {
		case f := <-c.ev:
			f()
		case <-end:
			t.Fatal("the window did not end")
		}
	}
	c.fg, c.crashes = &App{M: &Manifest{ID: "calc"}, running: true}, []CrashRecord{}
	c.boostCold(c.fg)()
	c.fg = nil
	c.boostFront(nil)
	if r := c.boostReport(); r["off"] == nil || r["boosts"] != 2 || r["boosted_ms"].(int64) < 20 || r["cold_ended"].(map[string]int)["left"] != 1 {
		t.Errorf("report %v", r)
	}
	if files, _ := filepath.Glob(filepath.Join(root, "*", "*", "cpu.uclamp.*")); len(files) != 0 {
		t.Errorf("wrote %v without uclamp", files)
	}
	bare := &Core{log: log.New(io.Discard, "", 0), ev: make(chan func(), 4)}
	bare.boostInput()
	bare.boostMotion(true)
	bare.fg = &App{M: &Manifest{ID: "calc"}, running: true}
	bare.boostCold(bare.fg)()
	if time.Sleep(10 * time.Millisecond); len(bare.ev) != 0 || !bare.boost.since.IsZero() {
		t.Errorf("a Core with no setupBoost boosted: %+v", bare.boost)
	}

	bt := newBoostTest(t, "bad", "gone")
	bad := filepath.Join(bt.root, "phone-apps.slice", "app-bad-1.scope", "cpu.uclamp.min")
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(bt.root, "phone-apps.slice", "app-gone-1.scope")
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"bad", "gone"} {
		bt.c.fg = bt.app(id)
		for i := 0; i < 3; i++ {
			bt.c.boostInput()
			bt.c.boostSync()
			bt.c.screen.off = i%2 == 0
			bt.c.boostSync()
		}
		bt.c.screen.off = false
	}
	if n := strings.Count(bt.logs.String(), "app-bad-1.scope cpu.uclamp.min"); n != 1 {
		t.Errorf("a failing write logged %d times:\n%s", n, bt.logs.String())
	}
	if strings.Contains(bt.logs.String(), "gone") {
		t.Errorf("a group gone (its app ended) logged:\n%s", bt.logs.String())
	}
	if _, err := os.Stat(gone); err == nil {
		t.Error("made the group of an app that ended")
	}
}

func TestLittleShare(t *testing.T) {
	for _, c := range []struct {
		caps []string
		want string
	}{
		{nil, ""},
		{[]string{"1024", "1024"}, ""},
		{[]string{"385", "385", "1024", "1024"}, "37.59"},
		{[]string{"512", "1024", "x"}, "50.00"},
	} {
		cpus := t.TempDir()
		for i, v := range c.caps {
			p := filepath.Join(cpus, "cpu"+strconv.Itoa(i), "cpu_capacity")
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(v+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if got := littleShare(cpus); got != c.want {
			t.Errorf("%v: %q, want %q", c.caps, got, c.want)
		}
	}
	// The kernel turns a percent into a capacity rounding to the closest
	// (capacity_from_percent); a cap above the little core's would let the
	// scheduler move the task to a big one.
	for lo := 1; lo < 1024; lo++ {
		share := sharePercent(lo, 1024)
		hundredths, err := strconv.Atoi(strings.Replace(share, ".", "", 1))
		if err != nil {
			t.Fatal(err)
		}
		if got := (hundredths*1024 + 5000) / 10000; got != lo {
			t.Fatalf("little core %d: %s%% is %d to the kernel", lo, share, got)
		}
	}
}

func TestThreadsCPU(t *testing.T) {
	proc := t.TempDir()
	for tid, stat := range map[string]string{"42": "1500000 20 3\n", "43": "2500000 1 1\n", "44": ""} {
		p := filepath.Join(proc, "42", "task", tid, "schedstat")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(stat), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := threadsCPU(proc, 42); got != 4*time.Millisecond {
		t.Errorf("fake threads: %s, want 4ms", got)
	}
	if got := threadsCPU(proc, 7); got != 0 {
		t.Errorf("no process: %s", got)
	}
	if _, err := os.Stat("/proc/self/task"); err == nil && threadsCPU("/proc", os.Getpid()) <= 0 {
		t.Error("this process ran no time")
	}
}

func TestBoostTuning(t *testing.T) {
	for _, c := range []struct {
		min, hold, cold    string
		wantMin            float64
		wantHold, wantCold time.Duration
		bad                bool
	}{
		{"", "", "", boostMin, boostHold, coldBoostMax, false},
		{"0", "", "", 0, boostHold, coldBoostMax, false},
		{"30", "100", "", 30, 100 * time.Millisecond, coldBoostMax, false},
		{"62.5", "", "", 62.5, boostHold, coldBoostMax, false},
		{"", "", "0", boostMin, boostHold, 0, false},
		{"", "", "3000", boostMin, boostHold, 3 * time.Second, false},
		{"-1", "", "", 0, 0, 0, true},
		{"101", "", "", 0, 0, 0, true},
		{"high", "", "", 0, 0, 0, true},
		{"", "0", "", 0, 0, 0, true},
		{"", "1s", "", 0, 0, 0, true},
		{"", "", "-1", 0, 0, 0, true},
		{"", "", "1.5s", 0, 0, 0, true},
	} {
		m, h, cold, err := boostTuning(c.min, c.hold, c.cold)
		if (err != nil) != c.bad || (!c.bad && (m != c.wantMin || h != c.wantHold || cold != c.wantCold)) {
			t.Errorf("%q %q %q: %v %v %v %v", c.min, c.hold, c.cold, m, h, cold, err)
		}
	}
}
