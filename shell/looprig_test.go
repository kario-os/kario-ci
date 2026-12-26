package shell

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stuckAfter is how long a test gives what waits for ever if it is wrong
// (a write or a decode held, a pipe without a writer) before it fails: a
// minute, far past what a loaded host takes, within half of what is left
// to the test's deadline.
func stuckAfter(t *testing.T) time.Duration {
	d := raceScale * time.Minute
	if end, ok := t.Deadline(); ok {
		d = min(d, time.Until(end)/2)
	}
	return d
}

// runLoop runs c's event loop on a goroutine of its own, as phone-shell's
// does, until the test ends: then c shuts down on its loop, and the loop
// and the Shell's writers end before the cleanups registered before
// runLoop (the Shell's directories) run.
func runLoop(t testing.TB, c *Core) {
	t.Helper()
	stop, ended := make(chan struct{}), make(chan struct{})
	loopsRunning.Add(1)
	go func() {
		defer close(ended)
		defer loopsRunning.Add(-1)
		for {
			select {
			case f := <-c.Events():
				loopEvent(f)
			case <-stop:
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = c.onLoop(func() error { c.Shutdown(); return nil })
		// The loop may still take events after Shutdown: it must be over
		// before the directories go, and so must what it gave the writers.
		close(stop)
		<-ended
		writersDone(t, c)
	})
}

// loopsRunning counts the loops runLoop runs in this process.
var loopsRunning atomic.Int32

// replaceHook sets the package-level hook *p to v until the test ends.
// The loop calls hooks whenever it runs (the housekeeping on every tick:
// the ANR clock's appCPUWait), so v goes in before the test starts its
// Shell, and the old hook comes back once runLoop's cleanup, registered
// after this one, has stopped the loop. With a loop running at either
// point the test fails at once: the race detector sees it only when a
// tick comes between.
func replaceHook[T any](t testing.TB, p *T, v T) {
	t.Helper()
	if err := loopsStopped(); err != nil {
		t.Fatalf("replacing a hook: %v", err)
	}
	saved := *p
	*p = v
	t.Cleanup(func() {
		if err := loopsStopped(); err != nil {
			t.Errorf("putting a hook back: %v", err)
		}
		*p = saved
	})
}

// loopsStopped: no loop of runLoop's runs in this process.
func loopsStopped() error {
	if n := loopsRunning.Load(); n > 0 {
		return fmt.Errorf("%d loop(s) of a Shell running, which may call it meanwhile: replace it before runLoop (the rig), or on the loop", n)
	}
	return nil
}

// loopEvent runs one event of a loop a test runs on a goroutine of its
// own. A t.Fatal, t.FailNow or t.Skip in it ends that goroutine
// (runtime.Goexit), and the test then waits for the loop until -timeout,
// holding the test lock (night pass 306: TestScreenReader, 10 minutes):
// the test binary stops at once instead, naming the line. The failure's
// own message is lost unless the run is -v; a closure on the loop reports
// with an error it returns or t.Errorf, and returns (docs/40 §6).
func loopEvent(f func()) {
	ok := false
	defer func() {
		if ok {
			return
		}
		if at, exiting := goexitAt(); exiting {
			panic("t.Fatal on the Shell's loop at " + at + ": the loop is over and the test would wait for it until -timeout; report with an error or t.Errorf and return")
		}
	}()
	f()
	ok = true
}

// goexitAt tells whether the calling goroutine is ending through
// runtime.Goexit and, if so, where: the first caller of the testing
// package's FailNow (t.Fatal's line, or a helper's).
func goexitAt() (string, bool) {
	pc := make([]uintptr, 64)
	frames := runtime.CallersFrames(pc[:runtime.Callers(2, pc)])
	exiting := false
	for {
		f, more := frames.Next()
		switch {
		case f.Function == "runtime.Goexit":
			exiting = true
		case exiting && !strings.HasPrefix(f.Function, "testing.") && !strings.HasPrefix(f.Function, "runtime."):
			return filepath.Base(f.File) + ":" + strconv.Itoa(f.Line), true
		}
		if !more {
			return "", exiting
		}
	}
}

// A t.Fatal in a closure on runLoop's loop ends the test binary within
// seconds, naming its line, where the test waited for the dead loop until
// -timeout. The bad closure runs in a child process.
func TestFatalOnTheLoopEndsTheRun(t *testing.T) {
	if os.Getenv(loopFatalEnv) != "" {
		c := &Core{ev: make(chan func(), 16)}
		runLoop(t, c)
		_ = c.onLoop(func() error {
			t.Fatal("the closure's own failure") // loopFatalLine
			return nil
		})
		return
	}
	src, err := os.ReadFile("looprig_test.go")
	if err != nil {
		t.Fatal(err)
	}
	line := 0
	for i, l := range strings.Split(string(src), "\n") {
		if strings.HasSuffix(l, "// loopFatalLine") {
			line = i + 1
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestFatalOnTheLoopEndsTheRun$", "-test.timeout=60s")
	cmd.Env = append(os.Environ(), loopFatalEnv+"=1")
	t0 := time.Now()
	out, err := cmd.CombinedOutput()
	took := time.Since(t0)
	want := fmt.Sprintf("t.Fatal on the Shell's loop at looprig_test.go:%d", line)
	if err == nil || !strings.Contains(string(out), want) || took > 30*time.Second {
		t.Fatalf("the child ended after %s with %v, want a failure within seconds naming %q:\n%s", took.Round(time.Millisecond), err, want, out)
	}
}

const loopFatalEnv = "KARIO_TEST_LOOP_FATAL"

// writersDone waits for the writers of a Shell that has shut down and
// whose loop is over, or of a rig's Shell that never runs one (newLocTest)
// (writesLeft): they write off the loop, under the state directory, what
// the loop's last tick or the test's last step gave them after Shutdown
// waited for them, and on a busy disk what Shutdown's budget did not see
// written. One still writing after a minute fails the test.
func writersDone(t testing.TB, c *Core) {
	t.Helper()
	if left := writesLeft(c, time.Minute); len(left) > 0 {
		t.Errorf("still writing a minute after the Shell shut down: %s", strings.Join(left, ", "))
	}
}

// Once runLoop's cleanup returns nothing runs on the loop. A select with
// an event waiting as well as the stop takes either: the rigs' loops went
// on to the screen tick, which saved screen time into the state while
// t.TempDir removed it ("directory not empty").
func TestRunLoopIsOverWithItsCleanup(t *testing.T) {
	for i := range 10 {
		var over atomic.Bool
		var late atomic.Int32
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			c := &Core{ev: make(chan func(), 16)}
			t.Cleanup(func() { over.Store(true) })
			runLoop(t, c)
			// An event is always waiting, as on a busy Shell (the
			// screen's ticks, an app's messages).
			var busy func()
			busy = func() {
				time.Sleep(time.Millisecond)
				if over.Load() {
					late.Add(1)
				}
				c.Post(busy)
			}
			c.Post(busy)
		})
		// What a loop still running takes ends within a few events' time.
		time.Sleep(10 * time.Millisecond)
		if n := late.Load(); n > 0 {
			t.Fatalf("round %d: %d events ran on the loop after its cleanup", i, n)
		}
	}
}

// A hook replaced before the rig's loop starts is the one the loop calls,
// and the old one is back only once the loop has stopped; while a loop
// runs, replaceHook refuses.
func TestHookReplacedOutsideTheLoop(t *testing.T) {
	hook := func() int { return 0 }
	t.Run("rig", func(t *testing.T) {
		replaceHook(t, &hook, func() int { return 1 })
		c := &Core{ev: make(chan func(), 16)}
		runLoop(t, c)
		if loopsStopped() == nil {
			t.Error("a hook may be replaced while the loop runs")
		}
		_ = c.onLoop(func() error {
			if got := hook(); got != 1 {
				t.Errorf("the loop calls the hook of before the test (%d)", got)
			}
			return nil
		})
	})
	if err := loopsStopped(); err != nil {
		t.Fatalf("after the rig's cleanup: %v", err)
	}
	if got := hook(); got != 0 {
		t.Errorf("the test's hook (%d) left in place", got)
	}
}

// Nor does anything still write the Shell's state once runLoop's cleanup
// returns. Screen time and the bytecode are saved off the loop, so a
// loop that is over no longer means the saves are: r115b's make test
// (2026-12-05) failed TestADragGoesThroughOnce in its TempDir's cleanup
// ("directory not empty"). Here the screen time's write is held until
// Shutdown gave up waiting for it.
func TestRunLoopWaitsForTheWriters(t *testing.T) {
	held, gaveUp := make(chan struct{}), make(chan struct{})
	release, giveUp := sync.OnceFunc(func() { close(held) }), sync.OnceFunc(func() { close(gaveUp) })
	var wrote atomic.Bool
	saved := writeScreenTime
	writeScreenTime = func(path string, raw []byte, perm fs.FileMode) error {
		<-held
		defer wrote.Store(true)
		return saved(path, raw, perm)
	}
	t.Cleanup(func() { writeScreenTime = saved })
	var c *Core
	var root string
	written := false
	t.Run("rig", func(t *testing.T) {
		root = t.TempDir()
		apps := filepath.Join(root, "apps")
		_ = os.MkdirAll(filepath.Join(apps, "sys"), 0o755)
		if err := os.WriteFile(filepath.Join(apps, "sys", "manifest.json"), []byte(`{"id": "com.test.sys", "name": "Sys", "exec": "true"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		run, err := os.MkdirTemp("", "looprig-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(run) })
		log := io.MultiWriter(seenLog{"shutdown: screen time still being written", giveUp}, testLog(t))
		c, err = New(Config{W: 40, H: 24, AppsDir: apps, AppBinDir: filepath.Join(root, "bin"), RunDir: run, StateDir: filepath.Join(root, "state"), FreezeAfter: -1, Log: log})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { written = wrote.Load() })
		runLoop(t, c)
		_ = c.onLoop(func() error { c.saveScreenTime(); return nil })
		go func() {
			select {
			case <-gaveUp:
				time.Sleep(200 * time.Millisecond)
			case <-time.After(30 * time.Second):
			}
			release()
		}()
	})
	release()
	c.stime.w.flush(time.Minute)
	_ = os.RemoveAll(root)
	if !written {
		t.Fatal("runLoop's cleanup returned with the screen time still being written into the state directory")
	}
}

// Nor does newLocTest's rig (stCore's, newLinkShell's), whose Shell has
// no loop and never shuts down: an installed app brought to the front has
// its use written off the loop. Before, the rig waited for the settings and
// the permissions' use only, and TestLinkUnverifiedHTTPSIgnored failed in
// its TempDir's cleanup ("directory not empty", 4 runs in 60 on the build
// host). Here the app use's write is held past the test's body.
func TestLocTestWaitsForTheWriters(t *testing.T) {
	held := make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	var wrote atomic.Bool
	saved := writeUse
	writeUse = func(path string, raw []byte, perm fs.FileMode) error {
		<-held
		defer wrote.Store(true)
		return saved(path, raw, perm)
	}
	t.Cleanup(func() {
		release()
		writeUse = saved
	})
	t.Run("rig", func(t *testing.T) {
		lt, _ := stCore(t)
		t.Cleanup(func() { time.AfterFunc(200*time.Millisecond, release) })
		notes := &App{M: &Manifest{ID: "com.example.notes", Name: "Notes", installed: true}, running: true, ready: true, out: make(chan outbound, 64)}
		lt.c.apps = append(lt.c.apps, notes)
		lt.c.setForeground(notes)
		if lt.c.useW.flush(0) {
			t.Fatal("the app's use is not being written")
		}
	})
	written := wrote.Load()
	release()
	if !written {
		t.Fatal("newLocTest's cleanup returned with the app use still being written into the state directory")
	}
}

// seenLog calls seen for each write naming line.
type seenLog struct {
	line string
	seen func()
}

func (l seenLog) Write(p []byte) (int, error) {
	if strings.Contains(string(p), l.line) {
		l.seen()
	}
	return len(p), nil
}
