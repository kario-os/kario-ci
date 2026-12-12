package shell

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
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

// syncBuffer is a log that goroutines write and the test reads.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// watchedLoopCore is loopCore with the loop's watchdog started. Its goroutine
// reads ScreenLog and the like: the cleanup waits for it to stop (after
// runLoop's Shutdown) before the test's earlier cleanups put those back.
func watchedLoopCore(t *testing.T) *Core {
	t.Helper()
	var ended <-chan struct{}
	t.Cleanup(func() {
		if ended != nil {
			<-ended
		}
	})
	c := loopCore(t, t.TempDir())
	ended = c.WatchLoop()
	return c
}

// screenLogTo has the Shell's screen lines (the journal's on a phone) go
// to a buffer for the test.
func screenLogTo(t *testing.T) *syncBuffer {
	t.Helper()
	buf := &syncBuffer{}
	saved := ScreenLog
	ScreenLog = buf
	t.Cleanup(func() { ScreenLog = saved })
	return buf
}

func waitLog(t *testing.T, log *syncBuffer, want ...string) string {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		s := log.String()
		ok := true
		for _, w := range want {
			ok = ok && strings.Contains(s, w)
		}
		if ok {
			return s
		}
	}
	t.Fatalf("the log lacks %q:\n%s", want, log.String())
	return ""
}

// stuckForTheWatchdog is a call on the loop that does not return until
// released.
func stuckForTheWatchdog(release <-chan struct{}) { <-release }

// The loop held up (report 006: a sysfs read that never returned): the
// watchdog says so once, with where the loop is and the keys waiting for
// it, and again when it turns.
func TestTheWatchdogSaysWhereTheLoopIs(t *testing.T) {
	if !alone(t) {
		return
	}
	log := screenLogTo(t)
	savedBeat, savedStuck := loopBeat, loopStuck
	loopBeat, loopStuck = 20*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { loopBeat, loopStuck = savedBeat, savedStuck })
	c := watchedLoopCore(t)
	for end := time.Now().Add(3 * time.Second); c.loop.gid.Load() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no beat ran on the loop")
		}
	}
	release := make(chan struct{})
	c.Post(func() { stuckForTheWatchdog(release) })
	c.loop.keyIn(true)
	c.Post(c.loop.keyTaken)
	s := waitLog(t, log, "loop: has not turned for ", "shell.stuckForTheWatchdog", "1 keys from the renderer waiting", "the last power key")
	if !strings.Contains(s, "[chan receive") {
		t.Errorf("the loop's state is not named: %s", s)
	}
	t.Log(s)
	if n := strings.Count(s, "loop: has not turned"); n != 1 {
		t.Errorf("%d lines for one stall:\n%s", n, s)
	}
	close(release)
	waitLog(t, log, "loop: turned again after ")
}

// The watchdog's dump is whole however many goroutines the process has: a
// dump cut at 1 MiB left out the goroutines made last, and with them the
// loop's ("7946: not found" in r120's whole Shell package).
func TestTheWatchdogFindsTheLoopInABigDump(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	for range 8000 {
		go func() { <-release }()
	}
	ids := make(chan int64)
	go func() { ids <- goroutineID(); stuckForTheWatchdog(release) }()
	w := &loopWatch{}
	w.gid.Store(<-ids)
	if s := w.where(); !strings.Contains(s, "shell.stuckForTheWatchdog") {
		t.Fatalf("the loop's goroutine is not in the dump: %s", s)
	}
}

// sdWatchdogFor has systemd's watchdog variables name this process and
// returns the notify socket's other end.
func sdWatchdogFor(t *testing.T) *net.UnixConn {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "notify")
	ln, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: sock, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	t.Setenv("NOTIFY_SOCKET", sock)
	t.Setenv("WATCHDOG_USEC", "60000000")
	t.Setenv("WATCHDOG_PID", strconv.Itoa(os.Getpid()))
	return ln
}

// nextPet waits up to d for a WATCHDOG=1; false if none came.
func nextPet(t *testing.T, ln *net.UnixConn, d time.Duration) bool {
	t.Helper()
	buf := make([]byte, 64)
	for end := time.Now().Add(d); ; {
		_ = ln.SetReadDeadline(end)
		n, err := ln.Read(buf)
		if err != nil {
			return false
		}
		if string(buf[:n]) == "WATCHDOG=1" {
			return true
		}
		t.Errorf("notify message %q", buf[:n])
	}
}

// A Shell whose loop is held up stops petting systemd's watchdog, so that
// systemd restarts it; it pets again once the loop turns.
func TestTheLoopPetsSystemdsWatchdog(t *testing.T) {
	if !alone(t) {
		return
	}
	ln := sdWatchdogFor(t)
	log := screenLogTo(t)
	savedBeat, savedStuck := loopBeat, loopStuck
	loopBeat, loopStuck = 20*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { loopBeat, loopStuck = savedBeat, savedStuck })
	c := watchedLoopCore(t)
	if !nextPet(t, ln, 3*time.Second) {
		t.Fatal("the turning loop does not pet systemd's watchdog")
	}
	release := make(chan struct{})
	c.Post(func() { stuckForTheWatchdog(release) })
	waitLog(t, log, "loop: has not turned for ")
	for nextPet(t, ln, time.Millisecond) {
	}
	if nextPet(t, ln, 15*loopBeat) {
		t.Error("systemd's watchdog petted while the loop is held up")
	}
	close(release)
	if !nextPet(t, ln, 3*time.Second) {
		t.Fatal("no pet after the loop turned again")
	}
}

// On a slow phone under load (here: one CPU, busy processes beside the
// Shell and busy goroutines in it) the loop still turns and pets well
// within WatchdogSec: no restart of a Shell that is only slow.
func TestTheLoopPetsSystemdsWatchdogUnderLoad(t *testing.T) {
	if !alone(t) {
		return
	}
	// "pid 42's current affinity list: 0-7,16"
	list, err := exec.Command("taskset", "-c", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		t.Skip("no taskset: ", err)
	}
	_, list, _ = bytes.Cut(bytes.TrimSpace(list), []byte(": "))
	cpus := strings.FieldsFunc(string(list), func(r rune) bool { return r == ',' || r == '-' })
	if len(cpus) == 0 {
		t.Skipf("taskset's affinity list %q", list)
	}
	cpu := cpus[0]
	if out, err := exec.Command("taskset", "-a", "-p", "-c", cpu, strconv.Itoa(os.Getpid())).CombinedOutput(); err != nil {
		t.Skipf("taskset: %v %s", err, out)
	}
	var burners []*exec.Cmd
	for i := 0; i < 3; i++ {
		burner := exec.Command("taskset", "-c", cpu, "sh", "-c", "while :; do :; done")
		if err := burner.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = burner.Process.Kill(); _ = burner.Wait() })
		burners = append(burners, burner)
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	var done atomic.Bool
	t.Cleanup(func() { done.Store(true) })
	for i := 0; i < 2; i++ {
		go func() {
			for !done.Load() {
			}
		}()
	}
	ln := sdWatchdogFor(t)
	savedBeat := loopBeat
	loopBeat = 20 * time.Millisecond
	t.Cleanup(func() { loopBeat = savedBeat })
	watchedLoopCore(t)
	if !nextPet(t, ln, 5*time.Second) {
		t.Fatal("no pet under load")
	}
	// WatchdogSec is 60 beats of the phone's loop. A gap counts what this
	// process and its busy ones ran on the CPU (their schedstat; without
	// it, the clock): the gap with nothing else there. The busy goroutines
	// keep the process runnable, so the rest is its wait while something
	// else ran there (another job's processes pinned to it): not the Shell's.
	squeezed := func() time.Duration {
		ran := threadsCPU("/proc", os.Getpid())
		for _, b := range burners {
			ran += threadsCPU("/proc", b.Process.Pid)
		}
		return ran
	}
	limit := 30 * loopBeat
	var longest, longestWall, leftOut time.Duration
	last, ran := time.Now(), squeezed()
	for end := last.Add(3 * time.Second); time.Now().Before(end); {
		if !nextPet(t, ln, 5*time.Second) {
			t.Fatal("no pet for 5s under load")
		}
		now, nowRan := time.Now(), squeezed()
		gap := now.Sub(last)
		longestWall = max(longestWall, gap)
		if nowRan > 0 && nowRan-ran < gap {
			leftOut += gap - (nowRan - ran)
			gap = nowRan - ran
		}
		longest = max(longest, gap)
		last, ran = now, nowRan
	}
	t.Logf("longest gap between pets under load: %s (beat %s; %s on the clock, %s of the gaps left out as other processes' on CPU %s)",
		longest, loopBeat, longestWall, leftOut.Round(time.Millisecond), cpu)
	if longest > limit {
		t.Errorf("a gap of %s between pets under load, over %s", longest, limit)
	}
}

// The power key is logged as it comes from the renderer, before the loop
// takes it: here no loop runs at all.
func TestThePowerKeyIsLoggedAsItComes(t *testing.T) {
	log := screenLogTo(t)
	apps := t.TempDir()
	_ = os.MkdirAll(filepath.Join(apps, "sys"), 0o755)
	_ = os.WriteFile(filepath.Join(apps, "sys", "manifest.json"), []byte(`{"id": "com.test.sys", "name": "Sys", "exec": "true"}`), 0o644)
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, RunDir: t.TempDir(), StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.stopping.Store(true) })
	r, w := io.Pipe()
	g := &GUI{c: c, ready: make(chan guiMsg, 1), acks: make(chan guiMsg, 4), done: make(chan struct{})}
	go g.read(r, c.frameVersions())
	raw, _ := json.Marshal(map[string]any{"t": "key", "key": "power", "text": "", "long": true, "ms": 650})
	_, _ = w.Write(append(raw, '\n'))
	_ = w.Close()
	<-g.done
	waitLog(t, log, "power key: from the renderer: long press (held 650 ms)")
	if n := c.loop.keys.Load(); n != 1 {
		t.Errorf("%d keys waiting for the loop, want 1", n)
	}
}
