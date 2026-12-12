package shell

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"golang.org/x/sys/unix"
)

// slowLog stands in for slow work on the Shell's loop for an app's message
// (a dictionary built on first use): a log line naming slowMark keeps the
// loop on the CPU for slowFor, one naming briefMark for briefFor. One
// naming stallMark holds the loop for slowFor without work (a write
// waiting for a busy disk).
type slowLog struct{}

const (
	slowMark  = "slow-on-the-loop"
	stallMark = "stall-on-the-loop"
	slowFor   = 400 * time.Millisecond
	briefMark = "brief-on-the-loop"
	briefFor  = 25 * time.Millisecond
)

func (slowLog) Write(p []byte) (int, error) {
	switch {
	case strings.Contains(string(p), slowMark):
		busyFor(slowFor)
	case strings.Contains(string(p), stallMark):
		time.Sleep(slowFor)
	case strings.Contains(string(p), briefMark):
		busyFor(briefFor)
	}
	return len(p), nil
}

// busyFor keeps the calling thread on the CPU until it has used d of it.
func busyFor(d time.Duration) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	start, ok := threadCPU()
	for now := start; ok && now-start < d; now, ok = threadCPU() {
	}
}

// anrRig is a Shell whose foreground app the test plays over the app's
// connection (adopted from a "previous Shell"), its loop on a goroutine.
func anrRig(t *testing.T) (*Core, *App, *bufio.Reader, *os.File) {
	t.Helper()
	c, a, app := anrRigOf(t, func(*os.File) *exec.Cmd { return exec.Command("sleep", "60") })
	return c, a, bufio.NewReader(app), app
}

// anrRigOf is anrRig with the app's process made by start, given the app's
// end of the connection (the test's too).
func anrRigOf(t *testing.T, start func(app *os.File) *exec.Cmd) (*Core, *App, *os.File) {
	t.Helper()
	root := t.TempDir()
	apps := filepath.Join(root, "apps")
	dir := filepath.Join(apps, "test.slow")
	_ = os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"id":"test.slow","name":"Slow","exec":"none"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	run, err := os.MkdirTemp("", "anr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, AppBinDir: filepath.Join(root, "bin"), RunDir: run, StateDir: filepath.Join(root, "state"),
		Log: io.MultiWriter(slowLog{}, testLog(t)), FreezeAfter: -1, ANRAfter: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	runLoop(t, c)
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	app, shell := os.NewFile(uintptr(fds[0]), "app"), os.NewFile(uintptr(fds[1]), "shell")
	proc := start(app)
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proc.Process.Kill(); _ = proc.Wait() })
	t.Cleanup(func() { app.Close() })
	var a *App
	_ = c.onLoop(func() error {
		c.Adopt([]Inherited{{ID: "test.slow", Pid: proc.Process.Pid, File: shell, Major: ui.ProtoMajor}})
		a = c.appByID("test.slow")
		c.setForeground(a)
		return nil
	})
	return c, a, app
}

// nextPing reads what the Shell sends the app up to its next ping.
func nextPing(t *testing.T, rd *bufio.Reader, app *os.File) string {
	t.Helper()
	_ = app.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		line, err := rd.ReadBytes('\n')
		if err != nil {
			t.Fatalf("no ping: %v", err)
		}
		var m ui.Msg
		if json.Unmarshal(line, &m) == nil && m.T == ui.MsgPing {
			return m.Value
		}
	}
}

func anrShown(c *Core) bool {
	for _, o := range c.overlays {
		if _, ok := o.(*anrOverlay); ok {
			return true
		}
	}
	return false
}

// A message whose handling holds the Shell's loop (Contacts' first save,
// which spells the name with a dictionary built on first use) makes the
// Shell rest before it reads the app on (guard.go): the app answered the
// ping at once, so that rest is not the app failing to answer. An app that
// does not answer is still reported.
func TestANRNotForTheShellsOwnRest(t *testing.T) {
	if !alone(t) {
		return
	}
	c, a, rd, app := anrRig(t)
	send := func(m any) {
		b, _ := json.Marshal(m)
		if _, err := app.Write(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.onLoop(func() error { c.probe(a); return nil })
	seq := nextPing(t, rd, app)
	send(map[string]any{"t": slowMark})
	// It answers once the Shell is done with the message, as Contacts
	// answers once its save is answered.
	time.Sleep(slowFor + 100*time.Millisecond)
	send(ui.Msg{T: ui.MsgPong, Value: seq})
	answered := time.Now().Add(slowFor*(1+appLoopShare) + 2*time.Second)
	for {
		var out, shown bool
		_ = c.onLoop(func() error { out, shown = !a.ping.sent.IsZero(), anrShown(c); return nil })
		if shown {
			t.Fatal("reported as not responding while the Shell held its answer back")
		}
		if !out {
			break
		}
		if time.Now().After(answered) {
			t.Fatal("the answer to the ping never reached the loop")
		}
		time.Sleep(20 * time.Millisecond)
	}

	_ = c.onLoop(func() error { c.probe(a); return nil })
	nextPing(t, rd, app)
	send(map[string]any{"t": slowMark + "-again"})
	until(t, c, "the ANR dialog for an app that does not answer", func() bool { return anrShown(c) })
}

// While the Shell's loop itself stands still (work for another app, a
// process starved of the CPU), the app's answer waits behind it and behind
// the ticks posted meanwhile: the ANR clock does not run on, so the checks
// after the stall, before the answer is handled, do not report the app.
func TestANRNotForTheLoopsOwnStall(t *testing.T) {
	if !alone(t) {
		return
	}
	c, a, rd, app := anrRig(t)
	shown, answered := make(chan bool, 1), make(chan error, 1)
	c.Post(func() {
		// The ping goes out as the stall begins, so no check comes
		// between them; the app answers before the loop turns again,
		// behind the ticks posted meanwhile and a look at the screen.
		c.probe(a)
		time.Sleep(3 * time.Second / 2)
		c.Post(func() { shown <- anrShown(c) })
		b, _ := json.Marshal(ui.Msg{T: ui.MsgPong, Value: strconv.Itoa(a.ping.seq)})
		_, err := app.Write(append(b, '\n'))
		answered <- err
	})
	nextPing(t, rd, app)
	if err := <-answered; err != nil {
		t.Fatal(err)
	}
	if <-shown {
		t.Fatal("reported as not responding for the time the Shell's loop stood still")
	}
	until(t, c, "the answer to the ping", func() bool { return a.ping.sent.IsZero() })
}

// Once the loop turns again after a stall, the ticks posted during it run
// one after another, each after the housekeeping of the one before (the
// first after a start saves screen time and data usage, durable writes
// that take long on a busy disk), and the app's answer that came meanwhile
// runs after them: that catching up is the loop's time, not the app's. An
// app that does not answer is still reported once a tick posted after the
// stall finds it silent. The Shell's clock and the ticks are driven here,
// on the loop, in the order the loop would run them.
func TestANRNotForTheLoopsCatchingUp(t *testing.T) {
	if !alone(t) {
		return
	}
	c, a, _, _ := anrRig(t)
	const ms = time.Millisecond
	// From the ping, by the Shell's clock (ANRAfter 1 s, a tick 500 ms):
	// the loop stands still until 1.5 s; the ticks posted at 0.5, 1.0 and
	// 1.5 s run at 1.5, 1.9 and 2.3 s, each one's housekeeping taking
	// 400 ms. The tick posted at 2.5 s runs on time.
	type tick struct{ at, waited time.Duration }
	stall := []tick{{1500 * ms, 1000 * ms}, {1900 * ms, 900 * ms}, {2300 * ms, 800 * ms}}
	onTime := tick{2500 * ms, 0}
	_ = c.onLoop(func() error {
		if d := time.Duration(c.screen.tick.Load()); d != onTick || c.anrAfter() != time.Second {
			t.Errorf("a tick of %s, ANRAfter %s", d, c.anrAfter())
			return nil
		}
		run := func(sent time.Time, ticks ...tick) bool {
			for _, k := range ticks {
				moveTo(c, sent.Add(k.at))
				c.checkANR(k.waited)
				if anrShown(c) {
					t.Errorf("reported as not responding at the tick posted %s after the ping, run at %s", k.at-k.waited, k.at)
					return false
				}
			}
			return true
		}
		c.probe(a)
		if !run(a.ping.sent, stall...) {
			return nil
		}
		c.pong(a, strconv.Itoa(a.ping.seq))
		if !a.ping.sent.IsZero() || anrShown(c) {
			t.Error("the answer behind the ticks did not end the ping")
			return nil
		}

		c.probe(a)
		sent := a.ping.sent
		if !run(sent, stall...) {
			return nil
		}
		moveTo(c, sent.Add(onTime.at))
		c.checkANR(onTime.waited)
		if !anrShown(c) {
			t.Error("no ANR dialog for an app still silent at a tick posted a second after the stall")
		}
		return nil
	})
}

// showANR has the foreground app's ANR dialog come up at once.
func showANR(c *Core, a *App) bool {
	c.probe(a)
	a.ping.sent = a.ping.sent.Add(-2 * c.anrAfter())
	c.checkANR(0)
	return anrShown(c)
}

// The user goes on pressing OK at an app that is stuck: an OK pressed
// before its "not responding" dialog came up (waiting for the busy loop),
// or in the dialog's first moment, does not close the app. One pressed at
// the dialog does.
func TestANRDialogTakesOnlyKeysPressedAtIt(t *testing.T) {
	if !alone(t) {
		return
	}
	c, a, _, _ := anrRig(t)
	_ = c.onLoop(func() error {
		pressed := time.Now()
		if !showANR(c, a) {
			t.Error("no ANR dialog")
			return nil
		}
		c.Key(Key{Name: KeyEnter, At: pressed})
		if !anrShown(c) || a.killed {
			t.Error("an OK pressed before the dialog came up closed the app")
			return nil
		}
		c.Key(Key{Name: KeyEnter})
		if !anrShown(c) || a.killed {
			t.Errorf("an OK in the dialog's first %s closed the app", overlayArmDelay)
		}
		return nil
	})
	time.Sleep(overlayArmDelay + 100*time.Millisecond)
	_ = c.onLoop(func() error {
		c.Key(Key{Name: KeyEnter})
		if anrShown(c) || !a.killed {
			t.Error("an OK pressed at the dialog did not close the app")
		}
		return nil
	})
}

// The screen reader says the "not responding" dialog's two choices and
// their keys, as for the system's other confirmations; it is not a button
// to move to.
func TestTheReaderSaysTheANRChoices(t *testing.T) {
	o := &anrOverlay{confirmOverlay: confirmOverlay{text: "“Slow” is not responding", yes: "Close app", no: "Wait"}}
	_, title, focus, item := (&Core{}).readOverlay(o)
	if want := tr.T("OK: %s; Back: %s", "Close app", "Wait"); !strings.Contains(title, want) || focus != "" || item.role != "" {
		t.Errorf("the reader says %q (focus %q, %+v), want %q in it and no button", title, focus, item, want)
	}
}

// An app whose process ends while its "not responding" dialog is up (a
// crash, the kernel's OOM killer) takes the dialog with it: there is
// nothing left to close or to wait for.
func TestANRDialogGoesWithTheApp(t *testing.T) {
	if !alone(t) {
		return
	}
	c, a, _, app := anrRig(t)
	var proc *os.Process
	_ = c.onLoop(func() error {
		if !showANR(c, a) {
			t.Error("no ANR dialog")
		}
		proc = a.proc
		return nil
	})
	_ = proc.Kill()
	app.Close()
	until(t, c, "the app's end", func() bool { return !a.running })
	_ = c.onLoop(func() error {
		if anrShown(c) {
			t.Error("the ANR dialog of an app that ended is still up")
		}
		return nil
	})
}

// The app's own wait for a CPU is left out of the ANR clock, up to
// anrStarvedMax times ANRAfter: an app kept off the CPU for good is
// reported (here 3 s after the ping, ANRAfter 1 s), and "Wait" gives it as
// long again. The Shell's clock, the ticks and the app's wait are driven
// here, on the loop.
func TestANRLeavesOutTheAppsWaitForACPU(t *testing.T) {
	if !alone(t) {
		return
	}
	c, a, _, _ := anrRig(t)
	var wait time.Duration
	saved := appCPUWait
	appCPUWait = func(*Core, *App) (time.Duration, bool) { return wait, true }
	t.Cleanup(func() { appCPUWait = saved })
	_ = c.onLoop(func() error {
		if d := time.Duration(c.screen.tick.Load()); d != onTick || c.anrAfter() != time.Second {
			t.Errorf("a tick of %s, ANRAfter %s", d, c.anrAfter())
			return nil
		}
		var sent time.Time
		// tick runs the check n ticks after the ping, the app having waited
		// share of the tick since the last for a CPU; it says whether the
		// dialog is up.
		tick := func(n int, share float64) bool {
			moveTo(c, sent.Add(time.Duration(n)*onTick))
			wait += time.Duration(share * float64(onTick))
			c.checkANR(0)
			return anrShown(c)
		}
		c.probe(a)
		sent = a.ping.sent
		// Kept off the CPU 90% of the time: 0.7 s of its own by 2.5 s.
		for n := 1; n <= 5; n++ {
			if tick(n, 0.9) {
				t.Errorf("reported as not responding %s after the ping, waiting 90%% of the time for a CPU", time.Duration(n)*onTick)
				return nil
			}
		}
		c.pong(a, strconv.Itoa(a.ping.seq))

		// Never given a CPU: the first tick's 0.5 s counts, then 2 s are
		// left out, and the next second counts. ANRAfter is reached at 3 s,
		// on a tick: the test looks before and after it.
		c.probe(a)
		sent = a.ping.sent
		for n := 1; n <= 5; n++ {
			if tick(n, 1) {
				t.Errorf("reported %s after the ping, never given a CPU: before ANRAfter and the %d times of it left out", time.Duration(n)*onTick, anrStarvedMax)
				return nil
			}
		}
		tick(6, 1)
		if !tick(7, 1) {
			t.Error("no ANR dialog 3.5 s after the ping for an app never given a CPU")
			return nil
		}
		// Wait: nothing counts until 2 s are left out again.
		c.overlays[len(c.overlays)-1].key(c, Named(KeyEsc))
		for n := 8; n <= 12; n++ {
			if tick(n, 1) {
				t.Errorf("reported %s after Wait, never given a CPU", time.Duration(n-7)*onTick)
				return nil
			}
		}
		tick(13, 1)
		if !tick(14, 1) {
			t.Error("no ANR dialog 3.5 s after Wait for an app never given a CPU")
		}
		return nil
	})
}

// On a phone the app's wait for a CPU comes from its group's cpu.pressure
// (PSI's some total, µs); without the file, from its threads' schedstat.
func TestAppCPUWaitReadsTheGroupsPressure(t *testing.T) {
	sleep := exec.Command("sleep", "60")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sleep.Process.Kill(); _ = sleep.Wait() })
	base := t.TempDir()
	c := &Core{cg: &cgroups{base: base}}
	a := &App{M: &Manifest{ID: "test.slow"}, proc: sleep.Process}
	if _, err := os.Stat("/proc/self/task"); err != nil {
		t.Skip("no /proc: ", err)
	}
	if _, ok := appCPUWait(c, a); !ok {
		t.Error("no wait from the process's threads without the group's cpu.pressure")
	}
	dir := filepath.Join(base, "app.test.slow")
	_ = os.MkdirAll(dir, 0o755)
	pressure := "some avg10=1.50 avg60=0.40 avg300=0.10 total=2345678\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=1000\n"
	if err := os.WriteFile(filepath.Join(dir, "cpu.pressure"), []byte(pressure), 0o644); err != nil {
		t.Fatal(err)
	}
	if w, ok := appCPUWait(c, a); !ok || w != 2345678*time.Microsecond {
		t.Errorf("the wait from the group's cpu.pressure is %s (%v), want 2.345678s", w, ok)
	}
}

const (
	// starvedAppEnv has the test binary play an app on its fd 3
	// (TestFakeStarvedApp): "answer" answers the first ping at once and
	// each after it after 1.4 times the CPU of its own the last took, from
	// starvedWork; "spin" answers the first and spins on the next.
	starvedAppEnv = "KARIO_TEST_STARVED_APP"
	starvedWork   = 50 * time.Millisecond
)

func TestFakeStarvedApp(t *testing.T) {
	mode := os.Getenv(starvedAppEnv)
	if mode == "" {
		t.Skip("helper process")
	}
	conn := os.NewFile(3, "shell")
	rd := bufio.NewReader(conn)
	for pings, work := 0, time.Duration(0); ; {
		line, err := rd.ReadBytes('\n')
		if err != nil {
			os.Exit(0)
		}
		var m ui.Msg
		if json.Unmarshal(line, &m) != nil || m.T != ui.MsgPing {
			continue
		}
		if pings++; mode == "spin" && pings > 1 {
			for {
			}
		}
		busyFor(work)
		work = max(starvedWork, work*7/5)
		b, _ := json.Marshal(ui.Msg{T: ui.MsgPong, Value: m.Value})
		if _, err := conn.Write(append(b, '\n')); err != nil {
			os.Exit(0)
		}
	}
}

// squeezedApp is the foreground app as a process of its own at nice 10 on
// one CPU (the last this process may use: the watchdog's squeeze in
// loopwatch_test.go takes the first); squeeze puts 3 busy processes on that
// CPU. The app's process waits there for most of the time it is runnable,
// as an app's on a slow phone's few busy cores.
func squeezedApp(t *testing.T, mode string) (c *Core, a *App, squeeze func()) {
	t.Helper()
	var set unix.CPUSet
	if err := unix.SchedGetaffinity(0, &set); err != nil {
		t.Skip("no CPU affinity: ", err)
	}
	cpu := -1
	for i := 0; i < 1024; i++ {
		if set.IsSet(i) {
			cpu = i
		}
	}
	for _, p := range []string{"taskset", "nice"} {
		if _, err := exec.LookPath(p); err != nil || cpu < 0 {
			t.Skip("no ", p, " or no CPU: ", err)
		}
	}
	on := strconv.Itoa(cpu)
	c, a, _ = anrRigOf(t, func(app *os.File) *exec.Cmd {
		cmd := exec.Command("taskset", "-c", on, "nice", "-n", "10", os.Args[0], "-test.run=^TestFakeStarvedApp$", "-test.count=1")
		cmd.Env = append(os.Environ(), starvedAppEnv+"="+mode, fakeAppEnv+"=1")
		cmd.ExtraFiles = []*os.File{app}
		return cmd
	})
	squeeze = func() {
		for i := 0; i < 3; i++ {
			b := exec.Command("taskset", "-c", on, "sh", "-c", "while :; do :; done")
			if err := b.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = b.Process.Kill(); _ = b.Wait() })
		}
	}
	return c, a, squeeze
}

// pingAndWatch probes the foreground app and looks every 20 ms until it
// has answered or within; it says how long the answer took (0: none) and
// when the ANR dialog was first seen (0: never).
func pingAndWatch(c *Core, a *App, within time.Duration) (answered, shown time.Duration) {
	var sent time.Time
	_ = c.onLoop(func() error { c.probe(a); sent = time.Now(); return nil })
	for end := sent.Add(within); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		var out, up bool
		_ = c.onLoop(func() error { out, up = !a.ping.sent.IsZero(), anrShown(c); return nil })
		if up && shown == 0 {
			shown = time.Since(sent)
		}
		if !out {
			return time.Since(sent), shown
		}
	}
	return 0, shown
}

// On a slow phone under load the foreground app's process may wait long for
// a CPU (the renderer, a service, a background app ahead of it): slow, not
// stuck. Here an answer that takes 50 ms of its own CPU (more each time,
// until one takes a tick past ANRAfter) takes seconds on a squeezed CPU,
// and no dialog comes up meanwhile. ANRAfter is 2 s: up to a tick after
// the ping and the wait not yet added (a thread's comes when it runs
// again) still count, up to a second here.
func TestANRNotForTheAppsWaitOnASqueezedCPU(t *testing.T) {
	if !alone(t) {
		return
	}
	c, a, squeeze := squeezedApp(t, "answer")
	_ = c.onLoop(func() error { c.cfg.ANRAfter = 2 * time.Second; return nil })
	if took, _ := pingAndWatch(c, a, 10*time.Second); took == 0 {
		t.Fatal("the app never answered")
	}
	squeeze()
	// An answer the old clock would not have reported shows nothing: the
	// scheduler gives the app more at times, and how much the squeeze leaves
	// it depends on the test's own nice (from 10 on, the app's nice 10 is
	// clamped to the busy processes' 19: a quarter of the CPU, not a
	// thirtieth), so the work grows until it is half of ANRAfter.
	for work := starvedWork; ; work = work * 7 / 5 {
		took, shown := pingAndWatch(c, a, 10*time.Second)
		var left time.Duration
		_ = c.onLoop(func() error { left = a.ping.cpu.left; return nil })
		t.Logf("answered after %s on the squeezed CPU (%s of its own), %s of it left out as its wait for the CPU (ANRAfter %s)",
			took.Round(time.Millisecond), work.Round(time.Millisecond), left.Round(time.Millisecond), c.anrAfter())
		switch {
		case took == 0:
			t.Fatal("no answer on the squeezed CPU in 10 s")
		case shown > 0 && left >= anrStarvedMax*c.anrAfter():
			t.Skipf("the app waited for a CPU longer than the ANR clock leaves out (%d times ANRAfter): this machine is too busy to show it (TestANRLeavesOutTheAppsWaitForACPU drives the clock)", anrStarvedMax)
		case shown > 0:
			t.Fatalf("reported as not responding %s after the ping while its process waited for a CPU", shown.Round(time.Millisecond))
		case took > c.anrAfter()+onTick:
			return
		case work >= c.anrAfter()/2:
			t.Fatal("the squeeze never held the answer up a tick past ANRAfter: the test shows nothing")
		}
	}
}

// An app stuck spinning on a squeezed CPU, waiting for it most of the time
// as well, is still reported: its wait is left out up to anrStarvedMax times
// ANRAfter.
func TestANRForAStuckAppOnASqueezedCPU(t *testing.T) {
	if !alone(t) {
		return
	}
	c, a, squeeze := squeezedApp(t, "spin")
	if took, _ := pingAndWatch(c, a, 10*time.Second); took == 0 {
		t.Fatal("the app never answered its first ping")
	}
	squeeze()
	limit := (1+anrStarvedMax)*c.anrAfter() + 4*onTick
	_, shown := pingAndWatch(c, a, limit)
	if shown == 0 {
		t.Fatalf("no ANR dialog in %s for an app spinning on a squeezed CPU", limit)
	}
	t.Logf("reported after %s", shown.Round(time.Millisecond))
}
