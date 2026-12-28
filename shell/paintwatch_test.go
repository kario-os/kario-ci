package shell

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// aliveRenderer is a renderer that declares "alive" and answers asks as
// mode says: "steady" each at once, "slow" each after 0.5 s, "frames" each
// after 2 s (a software GPU's frames, scaled down), "stuck" the
// first only (its frame loop stuck after it, the thread reading its input
// going on), "old" none, without declaring the feature. Every line it is
// sent goes to the file returned.
func aliveRenderer(t *testing.T, mode string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	p, got := filepath.Join(dir, mode), filepath.Join(dir, "got")
	features, answer := `"snap","alive"`, `echo "{\"t\":\"alive\",\"n\":$n}"`
	switch mode {
	case "slow":
		answer = "sleep 0.5; " + answer
	case "frames":
		answer = "sleep 2; " + answer
	case "stuck":
		answer = `[ -n "$once" ] || ` + answer + "; once=1"
	case "old":
		features, answer = `"snap"`, ":"
	}
	script := "#!/bin/sh\nread hello\necho '{\"t\":\"ready\",\"proto\":\"phone.frame/1\",\"renderer\":{\"name\":\"" + mode + "\"},\"features\":[" + features + "]}'\n" +
		"while read line; do\n  echo \"$line\" >>" + got + "\n  case $line in *'\"t\":\"alive\"'*) n=${line##*\\\"n\\\":}; n=${n%%[!0-9]*}; " + answer + ";; esac\ndone\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p, got
}

// paintWatchRig is a Shell in the device mode's loop (RunFrames) on a
// renderer of aliveRenderer's mode, with the watchdog's times short; it
// returns the first renderer, and each renderer it had started again is
// sent on the channel (RunFrames replaces the watch's G meanwhile).
func paintWatchRig(t *testing.T, mode string) (*Core, *GUI, <-chan *GUI, *syncBuffer, string) {
	t.Helper()
	saved := [2]time.Duration{paintBeat, paintStuck}
	paintBeat, paintStuck = 100*time.Millisecond, time.Second
	if mode == "slow" {
		// Its 0.5 s is a shell's sleep after reading the ask byte by byte:
		// beside the whole package a runner stretched that past 1 s.
		paintStuck = 4 * time.Second
	}
	t.Cleanup(func() { paintBeat, paintStuck = saved[0], saved[1] })
	log := screenLogTo(t)
	apps := t.TempDir()
	_ = os.MkdirAll(filepath.Join(apps, "x"), 0o755)
	_ = os.WriteFile(filepath.Join(apps, "x", "manifest.json"), []byte(`{"id": "com.test.x", "name": "x", "exec": "true"}`), 0o644)
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, RunDir: t.TempDir(), StateDir: t.TempDir(), Log: testLog(t)})
	if err != nil {
		t.Fatal(err)
	}
	path, got := aliveRenderer(t, mode)
	dev, _ := DeviceByID("bar-t9")
	w, err := WatchRenderer(c, dev, path, "")
	if err != nil {
		t.Fatal(err)
	}
	first := w.G
	restarts := make(chan *GUI, 8)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		w.RunFrames(func(err error) {
			if err != nil {
				t.Errorf("starting the renderer again: %v", err)
			}
			select {
			case restarts <- w.G:
			default:
			}
		})
	}()
	t.Cleanup(func() {
		c.Post(func() { c.quit = true })
		<-ended
		w.G.Close()
		c.Shutdown()
	})
	return c, first, restarts, log, got
}

// answered waits until the renderer has answered an ask.
func answered(t *testing.T, g *GUI) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if g.alive.answered.Load() > 0 {
			return
		}
	}
	t.Fatal("the renderer answered no ask")
}

// restartedWithin waits for the renderer to be started again, at least
// paintStuck and at most limit after from, and returns the new one.
func restartedWithin(t *testing.T, restarts <-chan *GUI, from time.Time, limit time.Duration) *GUI {
	t.Helper()
	select {
	case g := <-restarts:
		if took := time.Since(from); took < paintStuck {
			t.Fatalf("ended %s after its last answer, before paintStuck (%s)", took, paintStuck)
		}
		return g
	case <-time.After(limit):
		t.Fatalf("the renderer was not started again within %s", limit)
	}
	return nil
}

// A renderer whose frame loop is stuck (it reads the Shell's lines on but
// answers no ask) is ended and started again within paintStuck and a beat.
func TestRendererWatchdogEndsAStuckFrameLoop(t *testing.T) {
	if !alone(t) {
		return
	}
	_, old, restarts, log, _ := paintWatchRig(t, "stuck")
	answered(t, old)
	g := restartedWithin(t, restarts, time.Now(), paintStuck+3*paintBeat+2*time.Second)
	if !strings.Contains(log.String(), "renderer: has not answered for") || !strings.Contains(log.String(), "threads: ") {
		t.Fatalf("no line saying why it was ended:\n%s", log)
	}
	if g == old {
		t.Fatal("the same renderer after the restart")
	}
}

// A renderer stopped whole (SIGSTOP: the selftest's gui-stop) is ended
// and started again the same way.
func TestRendererWatchdogEndsAStoppedRenderer(t *testing.T) {
	if !alone(t) {
		return
	}
	_, old, restarts, _, _ := paintWatchRig(t, "steady")
	answered(t, old)
	if err := syscall.Kill(old.Pid(), syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	g := restartedWithin(t, restarts, time.Now(), paintStuck+3*paintBeat+2*time.Second)
	if g.Pid() == old.Pid() {
		t.Fatal("the stopped renderer is still the one in use")
	}
}

// Busy is not stuck: a renderer that takes longer than a beat to answer
// each ask, but less than paintStuck, keeps running.
func TestRendererWatchdogSparesASlowRenderer(t *testing.T) {
	if !alone(t) {
		return
	}
	_, g, restarts, _, _ := paintWatchRig(t, "slow")
	answered(t, g)
	watched := paintStuck + time.Second
	select {
	case <-restarts:
		t.Fatal("a renderer answering in 0.5 s was ended")
	case <-time.After(watched):
	}
	if n := g.alive.answered.Load(); n < 3 {
		t.Fatalf("%d asks answered in %s, want one each 0.5 s", n, watched)
	}
}

// PHONE_PAINT_STUCK spares a renderer whose frames take longer than
// paintStuck (softpipe in QEMU: up to a minute against 20 s): it answers
// each ask in 2 s against 1 s and keeps running, though systemd's watchdog
// would allow a write only 1 s: an unanswered ask leaves the loop going.
func TestRendererWatchdogSparesAsLongAsAsked(t *testing.T) {
	if !alone(t) {
		return
	}
	t.Setenv(PaintStuckEnv, "5")
	t.Setenv("WATCHDOG_USEC", "1200000")
	t.Setenv("WATCHDOG_PID", strconv.Itoa(os.Getpid()))
	_, g, restarts, _, _ := paintWatchRig(t, "frames")
	answered(t, g)
	select {
	case <-restarts:
		t.Fatalf("a renderer answering in 2 s was ended with %s=5", PaintStuckEnv)
	case <-time.After(7 * time.Second):
	}
	if n := g.alive.answered.Load(); n < 3 {
		t.Fatalf("%d asks answered in 7 s, want one each 2 s", n)
	}
}

// The limits: paintStuck, or PHONE_PAINT_STUCK's when longer; a write's
// two beats under systemd's watchdog of the Shell (60 s: 50 s with the
// screen on, 30 s off) too; neither under paintStuck.
func TestRendererStuckLimits(t *testing.T) {
	s, on, off, wd := time.Second, 5*time.Second, 15*time.Second, 60*time.Second
	for _, c := range []struct{ asked, beat, watchdog, ask, write time.Duration }{
		{0, on, wd, 20 * s, 20 * s},
		{10 * s, on, wd, 20 * s, 20 * s},
		{45 * s, on, wd, 45 * s, 45 * s},
		{300 * s, on, wd, 300 * s, 50 * s},
		{300 * s, off, wd, 300 * s, 30 * s},
		{300 * s, on, 0, 300 * s, 300 * s},
		{300 * s, on, 20 * s, 300 * s, 20 * s},
	} {
		if ask, write := stuckLimits(20*s, c.asked, c.beat, c.watchdog); ask != c.ask || write != c.write {
			t.Errorf("asked %s, a beat of %s, systemd's %s: %s for an ask, %s for a write, want %s and %s", c.asked, c.beat, c.watchdog, ask, write, c.ask, c.write)
		}
	}
}

// A Shell whose own loop stands still does not have its renderer ended:
// no ask goes out meanwhile, and the one out was answered.
func TestRendererWatchdogLeavesItToTheLoopsWatchdog(t *testing.T) {
	if !alone(t) {
		return
	}
	c, g, restarts, _, _ := paintWatchRig(t, "steady")
	answered(t, g)
	c.Post(func() { time.Sleep(3 * paintStuck) })
	select {
	case <-restarts:
		t.Fatal("the renderer was ended while the Shell's loop stood still")
	case <-time.After(3*paintStuck + time.Second):
	}
}

// A renderer that does not declare "alive" (phone-gui, an older
// phone-paint) is never asked nor ended.
func TestRendererWatchdogLeavesAnOldRenderer(t *testing.T) {
	if !alone(t) {
		return
	}
	_, _, restarts, _, got := paintWatchRig(t, "old")
	select {
	case <-restarts:
		t.Fatal("a renderer without the feature was ended")
	case <-time.After(2 * paintStuck):
	}
	if raw, _ := os.ReadFile(got); strings.Contains(string(raw), `"alive"`) {
		t.Fatalf("a renderer without the feature was asked:\n%s", raw)
	}
}

// What counts against the renderer: an ask unanswered while the Shell
// reads what it says, and a write of the Shell's it has not taken.
func TestRendererStuckForCountsOnlyTheRenderersWait(t *testing.T) {
	g := &GUI{fw: &frameWriter{}}
	now := time.Minute
	g.alive.asked.Store(2)
	g.alive.answered.Store(2)
	g.alive.askedAt.Store(int64(now - 25*time.Second))
	if a, w := g.stuckFor(now); a != 0 || w != 0 {
		t.Fatalf("every ask answered: stuck for %s on an ask, %s on a write, want 0", a, w)
	}
	g.alive.asked.Store(3)
	if a, w := g.stuckFor(now); a != 25*time.Second || w != 0 {
		t.Fatalf("an ask out for 25 s: stuck for %s on an ask, %s on a write", a, w)
	}
	g.alive.posting.Store(true)
	if a, w := g.stuckFor(now); a != 0 || w != 0 {
		t.Fatalf("the Shell's reader waits for its loop: stuck for %s on an ask, %s on a write, want 0", a, w)
	}
	g.fw.since.Store(int64(now - 40*time.Second))
	if a, w := g.stuckFor(now); a != 0 || w != 40*time.Second {
		t.Fatalf("a write waiting for 40 s: stuck for %s on an ask, %s on a write", a, w)
	}
}
