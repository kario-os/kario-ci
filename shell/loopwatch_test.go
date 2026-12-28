package shell

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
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

// loopPressureSays has the watchdog read a memory pressure file of the
// test's, its full avg10 at full; the function returned puts another in
// its place, which the watchdog opens.
func loopPressureSays(t *testing.T, full float64) func(full float64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "memory")
	set := func(full float64) {
		putPressure(t, path, full)
		loopPressureSwaps.Add(1)
	}
	set(full)
	saved := loopPressure
	loopPressure = path
	t.Cleanup(func() { loopPressure = saved })
	return set
}

// putPressure puts a memory pressure file at path, its full avg10 at full,
// renamed over the one there: a read never sees half of it.
func putPressure(t *testing.T, path string, full float64) {
	t.Helper()
	s := fmt.Sprintf("some avg10=%.2f avg60=0.00 avg300=0.00 total=9000000\nfull avg10=%.2f avg60=0.00 avg300=0.00 total=7000000\n", full+5, full)
	if err := os.WriteFile(path+".new", []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
}

// noLoopPressure: a kernel without memory PSI.
func noLoopPressure(t *testing.T) {
	saved := loopPressure
	loopPressure = filepath.Join(t.TempDir(), "none")
	t.Cleanup(func() { loopPressure = saved })
}

// loopWatchTimes shortens the watchdog's beat, its stall and the dump's
// wait under thrashing for a test; its own steps are never slow.
func loopWatchTimes(t *testing.T, thrashWait time.Duration) {
	savedBeat, savedStuck, savedWait, savedSlow := loopBeat, loopStuck, loopThrashWait, loopSlow
	loopBeat, loopStuck, loopThrashWait, loopSlow = 20*time.Millisecond, 200*time.Millisecond, thrashWait, time.Hour
	t.Cleanup(func() { loopBeat, loopStuck, loopThrashWait, loopSlow = savedBeat, savedStuck, savedWait, savedSlow })
}

// latePressure has the watchdog read a memory pressure file of the test's,
// its full avg10 at full; after the function returned, its next read
// answers late by delay: a /proc file read while the memory thrashes. (A
// FIFO cannot stand in for the file: pread on one fails.)
func latePressure(t *testing.T, full float64) (late func(delay time.Duration)) {
	t.Helper()
	loopPressureSays(t, full)
	var next atomic.Int64
	saved := loopPressureLate
	loopPressureLate = func() { time.Sleep(time.Duration(next.Swap(0))) }
	t.Cleanup(func() { loopPressureLate = saved })
	return func(delay time.Duration) { next.Store(int64(delay)) }
}

// slowFirstLine is a log whose first write with slow in it takes delay.
type slowFirstLine struct {
	*syncBuffer
	slow  string
	delay time.Duration
	once  *sync.Once
}

func (s slowFirstLine) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(s.slow)) {
		s.once.Do(func() { time.Sleep(s.delay) })
	}
	return s.syncBuffer.Write(p)
}

// stepTook is how long the step named what took in a line's steps.
func stepTook(t *testing.T, line, what string) time.Duration {
	t.Helper()
	m := regexp.MustCompile(regexp.QuoteMeta(what) + ` (\S+) \((ended on another thread|its thread: \d+ major page faults, \S+ on a CPU)\)`).FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("no slow %q in %q", what, line)
	}
	d, err := time.ParseDuration(m[1])
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A step of the watchdog's own that takes over loopSlow (here a memory
// pressure file that answers late, and a slow write of the line) has its
// line say how long each of its steps took, and the next line of the stall
// the write of the line before; a stall where none was slow says nothing
// of them.
func TestTheWatchdogSaysWhichOfItsStepsWasSlow(t *testing.T) {
	if !alone(t) {
		return
	}
	log := screenLogTo(t)
	ScreenLog = slowFirstLine{log, "loop: has not turned for ", 600 * time.Millisecond, &sync.Once{}}
	loopWatchTimes(t, time.Hour)
	loopSlow = 250 * time.Millisecond
	late := latePressure(t, 4)
	c := watchedLoopCore(t)
	loopBeatRan(t, c)
	late(600 * time.Millisecond)
	release := holdLoop(t, c)
	s := waitLog(t, log, "loop: has not turned for ")
	first := lineWith(s, "loop: has not turned for ")
	_, steps, ok := strings.Cut(first, "; memory full avg10 4.00; the watchdog's own steps: this line: ")
	if !ok {
		t.Fatalf("the line with a slow step: %q", first)
	}
	at := -1
	for _, what := range []string{"wake-up ", ", pressure read ", ", fault count read ", ", stacks ", ", fault count read ", ", fault count read "} {
		i := strings.Index(steps[at+1:], what)
		if i < 0 {
			t.Fatalf("no %q after %d in the steps %q", what, at, steps)
		}
		at += 1 + i
	}
	if took := stepTook(t, steps, "pressure read"); took < 590*time.Millisecond {
		t.Errorf("the pressure read took %s, want 600ms or more: %q", took, first)
	}
	release()
	s = waitLog(t, log, "loop: turned again after ")
	again := lineWith(s, "loop: turned again after ")
	if !strings.Contains(again, "; the watchdog's own steps: writing the line before: write ") || !strings.Contains(again, "; this line: wake-up ") {
		t.Fatalf("the line after a slow write: %q", again)
	}
	if took := stepTook(t, again, "writing the line before: write"); took < 590*time.Millisecond {
		t.Errorf("the write took %s, want 600ms or more: %q", took, again)
	}
	from := len(s)
	release = holdLoop(t, c)
	waitCount(t, log, "loop: has not turned for ", 2)
	release()
	waitCount(t, log, "loop: turned again after ", 2)
	if quick := log.String()[from:]; strings.Contains(quick, "own steps") {
		t.Errorf("a stall with no slow step says them:\n%s", quick)
	}
}

// waitCount waits for n lines with line in the log.
func waitCount(t *testing.T, log *syncBuffer, line string, n int) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); strings.Count(log.String(), line) < n; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("fewer than %d lines with %q:\n%s", n, line, log.String())
		}
	}
}

// Between two lines of a stall the watchdog keeps the beats with a slow
// step, the last loopBefore and how many more, and the write of the line
// before when it was slow, for the next line; quick ones, and anything
// before the stall, it drops.
func TestTheWatchdogKeepsItsSlowStepsForTheNextLine(t *testing.T) {
	if !alone(t) {
		return
	}
	saved := loopSlow
	loopSlow = 50 * time.Millisecond
	t.Cleanup(func() { loopSlow = saved })
	var s loopSteps
	beat := func(keep, slow bool) {
		s.begin(sinceLoopEpoch(), keep)
		if slow {
			time.Sleep(80 * time.Millisecond)
		}
		s.step("wake-up")
	}
	beat(false, true)
	beat(false, false)
	if said := s.said(); said != "" {
		t.Errorf("a quick line after a slow beat before the stall: %q", said)
	}
	s.step("write")
	beat(true, false)
	for range loopBefore + 2 {
		beat(true, true)
	}
	beat(true, false)
	if said := s.said(); !regexp.MustCompile(`^; the watchdog's own steps: 2 earlier ones with a slow step left out(; a beat between: wake-up \d+ms){3}; this line: wake-up 0s$`).MatchString(said) {
		t.Errorf("the line after slow beats: %q", said)
	}
	time.Sleep(80 * time.Millisecond)
	s.step("write")
	beat(true, false)
	if said := s.said(); !regexp.MustCompile(`^; the watchdog's own steps: writing the line before: write \d+ms \((ended on another thread|its thread: \d+ major page faults, \S+ on a CPU)\); this line: wake-up 0s$`).MatchString(said) {
		t.Errorf("the line after a slow write: %q", said)
	}
	time.Sleep(80 * time.Millisecond)
	s.step("write")
	beat(false, false)
	if said := s.said(); said != "" {
		t.Errorf("a slow write before the stall: %q", said)
	}
}

// holdLoop holds c's loop until release, or until the test ends: the
// cleanups that stop the loop wait for it.
func holdLoop(t *testing.T, c *Core) (release func()) {
	ch := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(ch) }) }
	t.Cleanup(release)
	c.Post(func() { stuckForTheWatchdog(ch) })
	return release
}

// loopBeatRan waits for the watchdog's first beat on the loop.
func loopBeatRan(t *testing.T, c *Core) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); c.loop.gid.Load() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no beat ran on the loop")
		}
	}
}

// The loop held up (report 006: a sysfs read that never returned): the
// watchdog says so once, with where the loop is and the keys waiting for
// it, and again when it turns. Without memory PSI the line has the dump at
// once and says nothing of the pressure.
func TestTheWatchdogSaysWhereTheLoopIs(t *testing.T) {
	if !alone(t) {
		return
	}
	log := screenLogTo(t)
	noLoopPressure(t)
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
	if strings.Contains(s, "memory full avg10") || strings.Contains(s, "put off") {
		t.Errorf("the memory's pressure said without PSI: %s", s)
	}
	t.Log(s)
	if n := strings.Count(s, "loop: has not turned"); n != 1 {
		t.Errorf("%d lines for one stall:\n%s", n, s)
	}
	close(release)
	waitLog(t, log, "loop: turned again after ")
}

// lineWith is the first line of s with all of want, "" if none.
func lineWith(s string, want ...string) string {
	for _, l := range strings.Split(s, "\n") {
		ok := true
		for _, w := range want {
			ok = ok && strings.Contains(l, w)
		}
		if ok {
			return l
		}
	}
	return ""
}

// While the memory thrashes (full avg10 10 or more) the phone's watchdog
// says at once that the loop has not turned, with the pressure and what
// waits for the loop, but without the dump, which then stops the Shell for
// seconds (12.6 s on QEMU at 485 MB); it takes the dump, one for the
// stall, once the pressure falls, and the hang report gets the place.
func TestTheWatchdogPutsItsDumpOffWhileMemoryThrashes(t *testing.T) {
	if !alone(t) {
		return
	}
	log := screenLogTo(t)
	psi := loopPressureSays(t, 34.2)
	loopWatchTimes(t, time.Hour)
	c := watchedLoopCore(t)
	loopBeatRan(t, c)
	release := holdLoop(t, c)
	c.loop.keyIn(false)
	c.Post(c.loop.keyTaken)
	first := lineWith(waitLog(t, log, "loop: has not turned for "), "loop: has not turned for ")
	if !strings.Contains(first, "; the dump put off: memory full avg10 34.20 (from 10 on it waits until that falls, 1h0m0s at most); 1 keys from the renderer waiting") ||
		strings.Contains(first, "stuckForTheWatchdog") || strings.Contains(first, "finding it took") {
		t.Errorf("the line while the memory thrashes: %q", first)
	}
	time.Sleep(15 * loopBeat)
	if s := log.String(); strings.Contains(s, "loop: still has not turned") || strings.Contains(s, "stuckForTheWatchdog") {
		t.Fatalf("a dump while the memory still thrashes:\n%s", s)
	}
	psi(4)
	still := lineWith(waitLog(t, log, "loop: still has not turned after "), "loop: still has not turned after ")
	if !strings.Contains(still, "[chan receive") || !strings.Contains(still, "shell.stuckForTheWatchdog") ||
		!strings.Contains(still, "; finding it took ") || !strings.HasSuffix(still, "; memory full avg10 4.00") {
		t.Errorf("the line once the pressure fell: %q", still)
	}
	if majorFaults() >= 0 && !strings.Contains(still, " major page faults of the Shell's since the last line; finding it took ") {
		t.Errorf("the faults since the first line are not said: %q", still)
	}
	time.Sleep(15 * loopBeat)
	if s := log.String(); strings.Count(s, "stuckForTheWatchdog") != 1 || strings.Count(s, "loop: still has not turned") != 1 {
		t.Errorf("not one dump for the stall:\n%s", s)
	}
	release()
	t.Log(waitLog(t, log, "loop: turned again after "))
	reports := readReports(c.reportDir())
	if len(reports) != 1 || len(reports[0].Log) == 0 || !strings.Contains(reports[0].Log[0], "shell.stuckForTheWatchdog") {
		t.Errorf("the hang report does not say where the loop stood: %+v", reports)
	}
}

// Memory that keeps thrashing: the dump comes all the same once the stall
// is loopThrashWait long, and says the pressure had not fallen.
func TestTheWatchdogsPutOffDumpComesAfterItsWait(t *testing.T) {
	if !alone(t) {
		return
	}
	log := screenLogTo(t)
	loopPressureSays(t, 34.2)
	loopWatchTimes(t, time.Second)
	c := watchedLoopCore(t)
	loopBeatRan(t, c)
	held := time.Now()
	release := holdLoop(t, c)
	first := lineWith(waitLog(t, log, "loop: has not turned for "), "loop: has not turned for ")
	if !strings.Contains(first, "the dump put off: memory full avg10 34.20") || strings.Contains(first, "stuckForTheWatchdog") {
		t.Errorf("the line while the memory thrashes: %q", first)
	}
	still := lineWith(waitLog(t, log, "loop: still has not turned after "), "loop: still has not turned after ")
	// The stall counts from the loop's last beat, a little before held.
	if took := time.Since(held); took < loopThrashWait/2 {
		t.Errorf("the dump %s into the stall, before its wait of %s", took, loopThrashWait)
	}
	if !strings.Contains(still, "shell.stuckForTheWatchdog") || !strings.HasSuffix(still, "; memory full avg10 34.20, still 10 or more after 1s") {
		t.Errorf("the line after the wait: %q", still)
	}
	time.Sleep(15 * loopBeat)
	if s := log.String(); strings.Count(s, "stuckForTheWatchdog") != 1 {
		t.Errorf("not one dump for the stall:\n%s", s)
	}
	release()
	waitLog(t, log, "loop: turned again after ")
}

// The selftest's lines (WatchLoopLines, the stress run's) while the memory
// thrashes: a line every loopStuck as before, each without the dump and
// with the faults since the line before; the dump once the pressure falls.
func TestTheWatchdogsLinesPutTheDumpOffWhileMemoryThrashes(t *testing.T) {
	if !alone(t) {
		return
	}
	log := screenLogTo(t)
	psi := loopPressureSays(t, 25)
	loopWatchTimes(t, time.Hour)
	var ended <-chan struct{}
	t.Cleanup(func() {
		if ended != nil {
			<-ended
		}
	})
	c := loopCore(t, t.TempDir())
	ended = c.WatchLoopLines()
	loopBeatRan(t, c)
	release := holdLoop(t, c)
	s := waitLog(t, log, "loop: has not turned for ", "loop: still has not turned after ")
	still := lineWith(s, "loop: still has not turned after ")
	if strings.Contains(s, "stuckForTheWatchdog") || !strings.Contains(still, "; the dump put off: memory full avg10 25.00") {
		t.Errorf("the lines while the memory thrashes:\n%s", s)
	}
	if majorFaults() >= 0 && !strings.HasSuffix(still, " major page faults of the Shell's since the last line") {
		t.Errorf("the faults since the line before are not said: %q", still)
	}
	psi(9.99)
	dumped := lineWith(waitLog(t, log, "shell.stuckForTheWatchdog"), "shell.stuckForTheWatchdog")
	if !strings.Contains(dumped, "loop: still has not turned after ") || !strings.HasSuffix(dumped, "; memory full avg10 9.99") {
		t.Errorf("the line once the pressure fell: %q", dumped)
	}
	release()
	if s := waitLog(t, log, "loop: turned again after "); !strings.Contains(lineWith(s, "loop: turned again after "), "since the last dump") {
		t.Errorf("the last line:\n%s", s)
	}
}

// A selftest run's watchdog (WatchLoopLines, the stress run's
// phone.watch-loop=1) says where the held loop is, again every loopStuck
// while it stays held, with what each dump cost and the Shell's major page
// faults between them, and leaves no hang report (a file and a
// notification in the run it measures).
func TestTheWatchdogsLinesSayWhereTheLoopStays(t *testing.T) {
	if !alone(t) {
		return
	}
	log := screenLogTo(t)
	noLoopPressure(t)
	savedBeat, savedStuck := loopBeat, loopStuck
	loopBeat, loopStuck = 20*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { loopBeat, loopStuck = savedBeat, savedStuck })
	var ended <-chan struct{}
	t.Cleanup(func() {
		if ended != nil {
			<-ended
		}
	})
	c := loopCore(t, t.TempDir())
	ended = c.WatchLoopLines()
	for end := time.Now().Add(3 * time.Second); c.loop.gid.Load() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no beat ran on the loop")
		}
	}
	release := make(chan struct{})
	c.Post(func() { stuckForTheWatchdog(release) })
	var first, still string
	for _, l := range strings.Split(waitLog(t, log, "loop: has not turned for ", "loop: still has not turned after "), "\n") {
		switch {
		case first == "" && strings.Contains(l, "loop: has not turned for "):
			first = l
		case still == "" && strings.Contains(l, "loop: still has not turned after "):
			still = l
		}
	}
	if !strings.Contains(first, "shell.stuckForTheWatchdog") || !strings.Contains(first, "; finding it took ") ||
		strings.Contains(first, "major page faults of the Shell's") {
		t.Errorf("the first line: %q", first)
	}
	if !strings.Contains(still, "[chan receive") || !strings.Contains(still, "shell.stuckForTheWatchdog") ||
		!strings.Contains(still, "major page faults of the Shell's since the last dump; finding it took ") {
		t.Errorf("the line while the loop stays held: %q", still)
	}
	close(release)
	s := waitLog(t, log, "loop: turned again after ")
	if !strings.Contains(s, "major page faults of the Shell's since the last dump") {
		t.Errorf("the faults while it was held are not said:\n%s", s)
	}
	t.Log(s)
	if files, _ := filepath.Glob(filepath.Join(c.reportDir(), "*.json")); len(files) != 0 || len(c.Reports()) != 0 {
		t.Errorf("a hang report from the lines alone: %v", files)
	}
}

// majorFaults counts this process's pages read back from storage, the
// majflt of /proc/self/stat: a number, and no fewer after more were read.
func TestMajorFaults(t *testing.T) {
	n := majorFaults()
	if n < 0 {
		t.Skip("no getrusage")
	}
	if m := majorFaults(); m < n {
		t.Errorf("major faults %d, then %d", n, m)
	}
	if before := statMajflt(); before >= 0 {
		if m, after := majorFaults(), statMajflt(); m < before || m > after {
			t.Errorf("major faults %d, /proc/self/stat's %d before and %d after", m, before, after)
		}
	}
	from := n
	if s := faultsSince(&from, "since the last dump"); !strings.HasPrefix(s, "; ") || !strings.HasSuffix(s, " major page faults of the Shell's since the last dump") || from < n {
		t.Errorf("faultsSince: %q, then from %d", s, from)
	}
	from = -1
	if s := faultsSince(&from, "since the last dump"); s != "" {
		t.Errorf("faultsSince with no count before: %q", s)
	}
}

// The fault count, which the watchdog takes for every line, allocates
// nothing: it is one raw syscall, not a file read, whose open, reads and
// close can each give up the goroutine's P (and allocate) under thrashing.
func TestMajorFaultsAllocateNothing(t *testing.T) {
	if majorFaults() < 0 {
		t.Skip("no getrusage")
	}
	if n := testing.AllocsPerRun(20, func() { majorFaults() }); n != 0 {
		t.Errorf("majorFaults allocates %v times a call", n)
	}
}

// The pressure read, which the watchdog makes in a stall, allocates
// nothing and opens nothing: one pread at 0 of the file it keeps open, not
// os.ReadFile's open, reads and close, after each of which it could wait
// for a P (up to 10.4 s on QEMU). The kernel's own file too, where it has
// one: its next read at 0 says it all again.
func TestTheWatchdogsPressureReadAllocatesNothing(t *testing.T) {
	mine := filepath.Join(t.TempDir(), "memory")
	putPressure(t, mine, 12.5)
	for _, path := range []string{mine, "/proc/pressure/memory"} {
		p := loopPSI{path: path, fd: -1}
		full := p.full()
		if full < 0 && path != mine {
			t.Logf("%s: no memory PSI", path)
			continue
		}
		fd := p.fd
		if n := testing.AllocsPerRun(20, func() { full = p.full() }); n != 0 {
			t.Errorf("%s: the pressure read allocates %v times a call", path, n)
		}
		if full < 0 || p.fd != fd || path == mine && full != 12.5 {
			t.Errorf("%s: full avg10 %v from file %d (first %d)", path, full, p.fd, fd)
		}
		p.close()
	}
}

// The watchdog keeps its pressure file open: a file put in its place is
// read only once it opens it again, which a test asks for
// (loopPressureSwaps) and a failed read does. Without the file (no memory
// PSI) it says -1 until there is one.
func TestTheWatchdogKeepsThePressureFileOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory")
	p := loopPSI{path: path, fd: -1}
	defer p.close()
	if full := p.full(); full != -1 {
		t.Errorf("no file: full avg10 %v", full)
	}
	putPressure(t, path, 34.2)
	if full := p.full(); full != 34.2 {
		t.Errorf("the file put there: full avg10 %v, want 34.2", full)
	}
	fd := p.fd
	putPressure(t, path, 4)
	if full := p.full(); full != 34.2 || p.fd != fd {
		t.Errorf("another file in its place: full avg10 %v from file %d, want the kept one's (%d) 34.2", full, p.fd, fd)
	}
	loopPressureSwaps.Add(1)
	if full := p.full(); full != 4 {
		t.Errorf("once the swap is counted: full avg10 %v, want 4", full)
	}
	dir, err := syscall.Open(t.TempDir(), syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	syscall.Close(p.fd)
	p.fd = dir
	putPressure(t, path, 9.99)
	if full := p.full(); full != 9.99 {
		t.Errorf("after a failed read: full avg10 %v, want 9.99", full)
	}
}

// statMajflt is /proc/self/stat's majflt, -1 where it cannot be read.
func statMajflt() int64 {
	raw, err := os.ReadFile("/proc/self/stat")
	i := bytes.LastIndexByte(raw, ')')
	if err != nil || i < 0 {
		return -1
	}
	// After the command's name: state, ppid, pgrp, session, tty_nr,
	// tpgid, flags, minflt, cminflt, majflt.
	f := strings.Fields(string(raw[i+1:]))
	if len(f) < 10 {
		return -1
	}
	n, err := strconv.ParseInt(f[9], 10, 64)
	if err != nil {
		return -1
	}
	return n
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

// A Shell whose loop has turned for restartSteady has systemd count its
// restarts from naught again, once: systemd counts a service's automatic
// restarts over the whole boot, so phone-display.service's RestartSteps=
// kept every restart after the third at 5 s, however far apart the crashes.
func TestASteadyShellHasItsRestartsCountedAgain(t *testing.T) {
	if !alone(t) {
		return
	}
	ln := sdWatchdogFor(t)
	savedBeat, savedSteady := loopBeat, restartSteady
	loopBeat, restartSteady = 20*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { loopBeat, restartSteady = savedBeat, savedSteady })
	start := time.Now()
	watchedLoopCore(t)
	made := time.Since(start)
	var got []string
	pets := 0
	buf := make([]byte, 64)
	// Under -race on a runner's 4 busy CPUs no reset came within 2 s of the
	// start (CI's race-shell): the wait starts once the Core runs and is
	// long; after the first message it goes on for a second one.
	end := time.Now().Add(restartSteady + 10*time.Second)
	for {
		_ = ln.SetReadDeadline(end)
		n, err := ln.Read(buf)
		if err != nil {
			break
		}
		m := string(buf[:n])
		if m == "WATCHDOG=1" {
			pets++
			continue
		}
		got = append(got, m)
		if since := time.Since(start); since < restartSteady {
			t.Errorf("%q %s after the start, before %s", m, since, restartSteady)
		}
		if len(got) == 1 {
			end = time.Now().Add(3 * restartSteady)
		}
	}
	if len(got) != 1 || got[0] != "RESTART_RESET=1" {
		t.Fatalf("notify messages besides the pets: %q; want one RESTART_RESET=1 (the Core made in %s, then %d pets in %s)", got, made.Round(time.Millisecond), pets, (time.Since(start) - made).Round(time.Millisecond))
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
