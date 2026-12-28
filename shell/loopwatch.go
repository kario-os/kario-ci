package shell

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The loop's watchdog (WatchLoop, phone-shell's device mode): everything
// the Shell does runs on its loop, so a call there that never returns (a
// sysfs read parked for good, docs/39-oneplus-6t.md §16.10) stops all of
// it without a word: no keys, no screen timeout, no log line. A beat
// posted every loopBeat notes when the loop last ran one; once it has not
// for loopStuck, one line says where the loop is (its goroutine's state
// and calls, as the runtime has them) and what waits for it, and another
// line when it turns again.
//
// Under systemd with WatchdogSec (phone-display.service) the watchdog pets
// the service's watchdog once for each beat the loop ran, never on its own:
// a loop held up for WatchdogSec has systemd abort the Shell (SIGABRT: the
// runtime writes every goroutine's stack to the journal) and start it
// again, the apps waiting in the fd store. Once the loop has turned for
// restartSteady it has systemd count the Shell's restarts from naught
// again (RESTART_RESET=1): systemd counts them over the whole boot, so the
// unit's RestartSteps= stayed at its longest after a few crashes however
// far apart.
//
// With the screen off it beats every loopBeatOff, on the housekeeping's
// grid (wakes.go), and a loop that has not turned for loopStuckOff is
// stuck: a pet every beat still comes well within WatchdogSec.
//
// Each line with where the loop stands says what finding it cost (dump),
// and the next line counts the Shell's major page faults since: a loop
// held up because its process reads its own pages back from storage
// (memory thrashing, 17-app-sandbox.md §5.1) shows tens in seconds, a
// call that waits on something else hardly any. The dumps' own faults are
// not in that count.
//
// Under memory thrashing the dump itself stopped the Shell for seconds
// (every thread must stop first, each waiting on its page faults, and the
// runtime reads its tables back from storage: up to 12.6 s on QEMU with
// 485 MB), lengthening the stall it reported and holding up the stuck
// watch (lowmem.go) meanwhile. So while the system's memory thrashes,
// every task stalled together loopThrashFull percent of the last 10 s or
// more (loopPressure's full avg10), a line goes without the dump and says
// so; the dump comes once that falls under loopThrashFull, or
// loopThrashWait after the stall began (or after its last dump), whichever
// comes first. Without memory PSI every line has its dump, as before.
//
// The watchdog's goroutine starves under thrashing too: in a 1 min 56 s
// stall on QEMU (485 MB) its first line came 109 s after its beat, its
// dump 15.8 s of that. So each of its own steps is timed (loopSteps), and
// a line says them all once one took over loopSlow, and otherwise nothing.

var (
	loopBeat      = time.Second
	loopStuck     = 5 * time.Second
	loopBeatOff   = offTick
	loopStuckOff  = 3 * offTick
	restartSteady = time.Minute
	// loopPressure: the system's memory pressure, not the apps' group's:
	// the Shell is outside that group, and its own faults stall the dump.
	loopPressure = "/proc/pressure/memory"
	// loopThrashWait: past the stuck watch, which ends the foreground
	// app's pages once the loop has made no memory check for thrashFor
	// (the long stalls on QEMU ended 10-24 s in), and early enough that
	// even the dump's worst measured cost ends before phone-display's
	// WatchdogSec (60 s), when systemd aborts the Shell and the runtime
	// writes every stack itself.
	loopThrashWait = 30 * time.Second
	// loopSlow: a step of the watchdog's own that takes longer has its
	// line say how long each step took.
	loopSlow = time.Second
)

// loopPressureSwaps counts the files tests put at loopPressure (renamed
// over it): the watchdog opens its kept file again after each.
var loopPressureSwaps atomic.Int64

// loopPressureLate is called before each read of the kept pressure file
// (a test's answers late, as /proc did under thrashing).
var loopPressureLate = func() {}

// loopThrashFull: the full avg10 from which the dump waits. Full stays 0
// while some tasks still run; the cleanup's tight level starts at some
// avg10 tightMemPSI, which full never exceeds.
const loopThrashFull = 10.0

// loopFrames: the calls of the loop's goroutine a line names, innermost
// first.
const loopFrames = 16

// loopEpoch: the watchdog's times are durations since it (monotonic: a
// suspend does not count).
var loopEpoch = time.Now()

func sinceLoopEpoch() time.Duration { return time.Since(loopEpoch) }

// loopWatch is what the watchdog knows: when the loop last ran a beat,
// the goroutine it ran on, the renderer's keys posted to the loop and not
// taken yet, and when the last power key came.
type loopWatch struct {
	turned  atomic.Int64
	gid     atomic.Int64
	keys    atomic.Int32
	powerAt atomic.Int64
}

// WatchLoop starts the loop's watchdog, until Shutdown; the channel closes
// once it has stopped.
func (c *Core) WatchLoop() <-chan struct{} { return c.watchLoop(true) }

// WatchLoopLines is the loop's watchdog for a selftest run that asks for
// it (phone-shell's PHONE_WATCH_LOOP=1, the stress run's
// phone.watch-loop=1): its lines only, no hang report, and where the loop
// stands again every loopStuck while it is stuck, which tells a loop held
// in one call from one that moves slowly.
func (c *Core) WatchLoopLines() <-chan struct{} { return c.watchLoop(false) }

func (c *Core) watchLoop(report bool) <-chan struct{} {
	w := &c.loop
	w.turned.Store(int64(sinceLoopEpoch()))
	beatOn, stuckOn, beatOff, stuckOff := loopBeat, loopStuck, loopBeatOff, loopStuckOff
	pet := sdWatchdogOn()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		psi := loopPSI{path: loopPressure, fd: -1}
		defer psi.close()
		// The kernel makes the file's buffer at its first read: here, not
		// in a stall.
		psi.full()
		var pending atomic.Bool
		stuck, stuckAt, said := false, time.Duration(0), time.Duration(0)
		// dumped: when the stall's last dump ended, or when it began
		// before one; owed: the last line put its dump off.
		dumped, owed := time.Duration(0), false
		faults, since := int64(-1), ""
		var hang Report
		hangErr := errors.New("none")
		petted, petFailed := time.Duration(-1), false
		begun, steady := sinceLoopEpoch(), false
		var steps loopSteps
		// look is a line's account of the loop (loopWatch.look), and
		// what the next line counts the faults from.
		look := func(full float64, putOff bool) (where, cost string) {
			where, cost = w.look(full, putOff, &steps)
			owed, since = putOff, "since the last line"
			if !putOff {
				dumped, since = sinceLoopEpoch(), "since the last dump"
			}
			return where, cost
		}
		for !c.stopping.Load() {
			beat, stuckAfter := beatOn, stuckOn
			if c.wakes.dark.Load() {
				beat, stuckAfter = beatOff, stuckOff
			}
			steps.begin(c.sleepOnBeat(beat), stuck)
			if pending.CompareAndSwap(false, true) {
				select {
				case c.ev <- func() {
					w.turned.Store(int64(sinceLoopEpoch()))
					w.gid.Store(goroutineID())
					pending.Store(false)
				}:
				default:
					pending.Store(false)
				}
			}
			now, turned := sinceLoopEpoch(), time.Duration(w.turned.Load())
			steps.step("wake-up")
			if pet && turned != petted {
				petted = turned
				if err := sdNotify("WATCHDOG=1"); err != nil && !petFailed {
					petFailed = true
					c.screenLog("loop: systemd's watchdog: %v", err)
				}
				if !steady && turned-begun >= restartSteady {
					steady = true
					_ = sdNotify("RESTART_RESET=1")
				}
				steps.step("pet")
			}
			held, full := now-turned, -1.0
			if !stuck {
				dumped = turned
			}
			due := held >= stuckAfter && (!stuck || !report && now-said >= stuckAfter)
			if due || stuck && owed {
				full = psi.full()
				steps.step("pressure read")
			}
			putOff := full >= loopThrashFull && now-dumped < loopThrashWait
			switch {
			case due && !stuck:
				stuck, stuckAt = true, turned
				where, cost := look(full, putOff)
				said, faults = sinceLoopEpoch(), majorFaults()
				steps.step("fault count read")
				c.screenLog("loop: has not turned for %s; %s%s%s", held.Round(time.Second), where, cost, steps.said())
				steps.step("write")
				if report {
					if hang, hangErr = c.loopHangReport(held, where); hangErr != nil {
						c.screenLog("loop: report: %v", hangErr)
					}
					steps.step("hang report")
				}
			case held >= stuckAfter && (due || owed && !putOff):
				between := faultsSince(&faults, since)
				steps.step("fault count read")
				where, cost := look(full, putOff)
				said, faults = sinceLoopEpoch(), majorFaults()
				steps.step("fault count read")
				c.screenLog("loop: still has not turned after %s; %s%s%s%s", held.Round(time.Second), where, between, cost, steps.said())
				steps.step("write")
				if report && !putOff && hangErr == nil {
					if err := c.loopHangWhere(&hang, held, where); err != nil {
						c.screenLog("loop: report: %v", err)
					}
					steps.step("hang report")
				}
			case held < stuckAfter && stuck:
				stuck, owed = false, false
				between := faultsSince(&faults, since)
				steps.step("fault count read")
				c.screenLog("loop: turned again after %s%s%s", (turned - stuckAt).Round(time.Second), between, steps.said())
				if hangErr == nil {
					r := hang
					go c.Post(func() { c.adoptReport(r) })
				}
			}
		}
	}()
	return ended
}

// sdWatchdogOn: systemd watches this process (sd_watchdog_enabled's test:
// the variables are inherited by the apps and the renderer).
func sdWatchdogOn() bool {
	if usec, err := strconv.ParseInt(os.Getenv("WATCHDOG_USEC"), 10, 64); err != nil || usec <= 0 {
		return false
	}
	pid := os.Getenv("WATCHDOG_PID")
	return pid == "" || pid == strconv.Itoa(os.Getpid())
}

// keyIn: a key from the renderer is on its way to the loop; the power
// key's time is kept.
func (w *loopWatch) keyIn(power bool) {
	w.keys.Add(1)
	if power {
		w.powerAt.Store(int64(sinceLoopEpoch()))
	}
}

func (w *loopWatch) keyTaken() { w.keys.Add(-1) }

// where is the loop's goroutine and what waits for it.
func (w *loopWatch) where() string {
	return "the loop's goroutine " + goroutineCalls(allStacks(), w.gid.Load()) + w.waiting()
}

// waiting is what waits for the loop: the renderer's keys, and when the
// last power key came.
func (w *loopWatch) waiting() string {
	var s string
	if n := w.keys.Load(); n > 0 {
		s += fmt.Sprintf("; %d keys from the renderer waiting", n)
	}
	if at := w.powerAt.Load(); at > 0 {
		s += fmt.Sprintf("; the last power key %s ago", (sinceLoopEpoch() - time.Duration(at)).Round(time.Second))
	}
	return s
}

// look is a line's account of the loop: where it stands and what finding
// it cost (dump) with the memory's full avg10 (full; -1, not known: not
// said), or, putOff, why it was not looked for and what waits for it.
func (w *loopWatch) look(full float64, putOff bool, steps *loopSteps) (where, cost string) {
	if putOff {
		return fmt.Sprintf("the dump put off: memory full avg10 %.2f (from %g on it waits until that falls, %s at most)",
			full, loopThrashFull, loopThrashWait) + w.waiting(), ""
	}
	where, cost = w.dump(steps)
	switch {
	case full >= loopThrashFull:
		cost += fmt.Sprintf("; memory full avg10 %.2f, still %g or more after %s", full, loopThrashFull, loopThrashWait)
	case full >= 0:
		cost += fmt.Sprintf("; memory full avg10 %.2f", full)
	}
	return where, cost
}

// loopPSI is the memory pressure file kept open, so that reading its full
// avg10 is one raw pread at 0 (where the kernel writes the file afresh)
// into buf: no open, fstat or close (under thrashing the P may be gone
// after each syscall that gives it up) and no allocation. The file is
// opened again after any error.
type loopPSI struct {
	path  string
	fd    int
	swaps int64
	buf   [256]byte
}

// full is the file's full avg10, -1 without memory PSI.
func (p *loopPSI) full() float64 {
	for range 2 {
		if swaps := loopPressureSwaps.Load(); p.fd < 0 || swaps != p.swaps {
			p.close()
			fd, err := unix.Open(p.path, unix.O_RDONLY|unix.O_CLOEXEC, 0)
			if err != nil {
				return -1
			}
			p.fd, p.swaps = fd, swaps
		}
		loopPressureLate()
		n, _, errno := unix.RawSyscall6(unix.SYS_PREAD64, uintptr(p.fd), uintptr(unsafe.Pointer(&p.buf[0])), uintptr(len(p.buf)), 0, 0, 0)
		if errno == 0 {
			return psiFull(p.buf[:n])
		}
		p.close()
	}
	return -1
}

func (p *loopPSI) close() {
	if p.fd >= 0 {
		unix.Close(p.fd)
		p.fd = -1
	}
}

// psiFull is psiAvg10(string(b), "full"), allocating nothing.
func psiFull(b []byte) float64 {
	for len(b) > 0 {
		line := b
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			line, b = b[:i], b[i+1:]
		} else {
			b = nil
		}
		if len(line) < len("full ") || string(line[:len("full ")]) != "full " {
			continue
		}
		for line = line[len("full "):]; len(line) > 0; {
			f := line
			if i := bytes.IndexByte(line, ' '); i >= 0 {
				f, line = line[:i], line[i+1:]
			} else {
				line = nil
			}
			if len(f) > len("avg10=") && string(f[:len("avg10=")]) == "avg10=" {
				if x, ok := psiDecimal(f[len("avg10="):]); ok {
					return x
				}
			}
		}
	}
	return -1
}

// psiDecimal is a number of a pressure file (the kernel's "%lu.%02lu"),
// as strconv.ParseFloat has it: n/10^k of two exact float64s is rounded
// once, to the nearest.
func psiDecimal(b []byte) (float64, bool) {
	var n, scale uint64 = 0, 1
	digits, dot := 0, false
	for _, c := range b {
		switch {
		case c == '.' && !dot:
			dot = true
		case '0' <= c && c <= '9' && digits < 15:
			n, digits = n*10+uint64(c-'0'), digits+1
			if dot {
				scale *= 10
			}
		default:
			return 0, false
		}
	}
	return float64(n) / float64(scale), digits > 0
}

// dump is where the loop stands and what finding it cost: all goroutines'
// stacks stop the world, which waits for every thread's page fault, and
// read the program's own tables, which the kernel may have dropped and
// reads back from storage.
func (w *loopWatch) dump(steps *loopSteps) (where, cost string) {
	t0, f0 := time.Now(), majorFaults()
	steps.step("fault count read")
	where = w.where()
	steps.step("stacks")
	cost = fmt.Sprintf("; finding it took %s", time.Since(t0).Round(time.Millisecond))
	if f1 := majorFaults(); f0 >= 0 && f1 >= 0 {
		cost += fmt.Sprintf(" and %d major page faults", f1-f0)
	}
	steps.step("fault count read")
	return where, cost
}

// loopSteps are the watchdog's own steps for a beat on the monotonic
// clock, each from the end of the one before, the first from the instant
// the beat was due. A line says them (said) once one since the last line
// took over loopSlow: its own beat's, and while the loop stays stuck the
// write of the line before and the beats between that had such a step.
type loopSteps struct {
	at     time.Duration
	thread loopThread
	n      int
	steps  [10]watchStep
	// written: the steps are a line's write; before: the slow ones since
	// the last line, more: how many of them were left out.
	written bool
	before  []string
	more    int
}

// loopBefore: how many slow sets of steps between two lines the second
// says, the last ones.
const loopBefore = 3

// watchStep is one of the watchdog's steps: how long it took and, on the
// same thread from the step before, that thread's major page faults and
// time on a CPU meanwhile (faults -1: not known; other goroutines' too if
// the watchdog's was preempted and came back to it), or that it ended on
// another one: the goroutine waited for the Go scheduler (for a P, or
// while the world stopped).
type watchStep struct {
	what   string
	took   time.Duration
	moved  bool
	faults int64
	cpu    time.Duration
}

// loopThread is the calling thread and what getrusage counts for it: raw
// syscalls, which neither give up the goroutine's P nor allocate.
type loopThread struct {
	tid    int
	faults int64
	cpu    time.Duration
}

func thisThread() loopThread {
	// Locked: a goroutine preempted between the two calls may go on on
	// another thread, pairing one thread's id with another's counts.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t := loopThread{tid: unix.Gettid(), faults: -1}
	var ru unix.Rusage
	if unix.Getrusage(unix.RUSAGE_THREAD, &ru) == nil {
		t.faults, t.cpu = int64(ru.Majflt), time.Duration(ru.Utime.Nano()+ru.Stime.Nano())
	}
	return t
}

// begin starts the steps of a beat due at due; keep: the slow steps since
// the last line stay for the next one.
func (s *loopSteps) begin(due time.Duration, keep bool) {
	switch {
	case !keep:
		s.before, s.more = s.before[:0], 0
	case s.slow():
		what := "a beat between: "
		if s.written {
			what = "writing the line before: "
		}
		if len(s.before) == loopBefore {
			s.before, s.more = append(s.before[:0], s.before[1:]...), s.more+1
		}
		s.before = append(s.before, what+s.text())
	}
	s.at, s.thread, s.n, s.written = due, loopThread{}, 0, false
}

// step ends a step, what.
func (s *loopSteps) step(what string) {
	now, t := sinceLoopEpoch(), thisThread()
	if s.n < len(s.steps) {
		p := watchStep{what: what, took: now - s.at, faults: -1}
		if s.thread.tid != 0 {
			p.moved = t.tid != s.thread.tid
			if !p.moved && t.faults >= 0 && s.thread.faults >= 0 {
				p.faults, p.cpu = t.faults-s.thread.faults, t.cpu-s.thread.cpu
			}
		}
		s.steps[s.n] = p
		s.n++
	}
	s.at, s.thread = now, t
}

func (s *loopSteps) slow() bool {
	for _, p := range s.steps[:s.n] {
		if p.took > loopSlow {
			return true
		}
	}
	return false
}

func (s *loopSteps) text() string {
	var b strings.Builder
	for i, p := range s.steps[:s.n] {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s %s", p.what, p.took.Round(time.Millisecond))
		switch {
		case p.took <= loopSlow:
		case p.moved:
			b.WriteString(" (ended on another thread)")
		case p.faults >= 0:
			fmt.Fprintf(&b, " (its thread: %d major page faults, %s on a CPU)", p.faults, p.cpu.Round(time.Millisecond))
		}
	}
	return b.String()
}

// said is what a line says of the steps, "" when none since the last line
// was slow; the steps after it are the line's write.
func (s *loopSteps) said() string {
	var said string
	if len(s.before) > 0 || s.slow() {
		var parts []string
		if s.more > 0 {
			parts = append(parts, fmt.Sprintf("%d earlier ones with a slow step left out", s.more))
		}
		parts = append(append(parts, s.before...), "this line: "+s.text())
		said = "; the watchdog's own steps: " + strings.Join(parts, "; ")
	}
	s.before, s.more, s.n, s.written = s.before[:0], 0, 0, true
	return said
}

// majorFaults is the Shell's major page faults so far (getrusage's, the
// majflt of /proc/self/stat: pages read back from storage, its own
// program's among them), -1 where it cannot be read. One raw syscall,
// which neither gives up the goroutine's P nor allocates: reading
// /proc/self/stat (open, reads, close) under thrashing kept the watchdog
// waiting for seconds.
func majorFaults() int64 {
	var ru unix.Rusage
	if unix.Getrusage(unix.RUSAGE_SELF, &ru) != nil {
		return -1
	}
	return int64(ru.Majflt)
}

// faultsSince says the Shell's major page faults since *from, when, and
// moves *from on to now; "" where either count is not known.
func faultsSince(from *int64, when string) string {
	now := majorFaults()
	was := *from
	*from = now
	if now < 0 || was < 0 {
		return ""
	}
	return fmt.Sprintf("; %d major page faults of the Shell's %s", now-was, when)
}

// allStacks is runtime.Stack's dump of every goroutine, whole: a dump that
// fills the buffer was cut off, and the goroutines made last (the loop's,
// in a long-running process) are the ones it leaves out.
func allStacks() []byte {
	buf := make([]byte, 1<<20)
	for {
		if n := runtime.Stack(buf, true); n < len(buf) {
			return buf[:n]
		}
		buf = make([]byte, 2*len(buf))
	}
}

// goroutineID is the calling goroutine's number, from its stack's header
// ("goroutine 7 [running]:").
func goroutineID() int64 {
	var b [64]byte
	f := bytes.Fields(b[:runtime.Stack(b[:], false)])
	if len(f) < 2 {
		return 0
	}
	id, _ := strconv.ParseInt(string(f[1]), 10, 64)
	return id
}

// goroutineCalls is goroutine id of a dump of all stacks (runtime.Stack's)
// in one line: its state ("[IO wait, 3 minutes]") and its calls, innermost
// first, each package by its last element.
func goroutineCalls(dump []byte, id int64) string {
	head := fmt.Sprintf("goroutine %d ", id)
	for _, g := range strings.Split(string(dump), "\n\n") {
		if !strings.HasPrefix(g, head+"[") {
			continue
		}
		lines := strings.Split(g, "\n")
		state := strings.TrimSuffix(strings.TrimPrefix(lines[0], head), ":")
		var calls []string
		for _, l := range lines[1:] {
			if l == "" || strings.HasPrefix(l, "\t") || strings.HasPrefix(l, "created by ") {
				continue
			}
			if len(calls) == loopFrames {
				calls = append(calls, "…")
				break
			}
			if i := strings.LastIndex(l, "("); i > 0 && strings.HasSuffix(l, ")") {
				l = l[:i]
			}
			if i := strings.LastIndex(l, "/"); i >= 0 {
				l = l[i+1:]
			}
			calls = append(calls, l)
		}
		return state + " " + strings.Join(calls, " < ")
	}
	return fmt.Sprintf("%d: not found", id)
}
