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

var (
	loopBeat      = time.Second
	loopStuck     = 5 * time.Second
	loopBeatOff   = offTick
	loopStuckOff  = 3 * offTick
	restartSteady = time.Minute
)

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
func (c *Core) WatchLoop() <-chan struct{} {
	w := &c.loop
	w.turned.Store(int64(sinceLoopEpoch()))
	beatOn, stuckOn, beatOff, stuckOff := loopBeat, loopStuck, loopBeatOff, loopStuckOff
	pet := sdWatchdogOn()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		var pending atomic.Bool
		stuck, stuckAt := false, time.Duration(0)
		var hang Report
		hangErr := errors.New("none")
		petted, petFailed := time.Duration(-1), false
		begun, steady := sinceLoopEpoch(), false
		for !c.stopping.Load() {
			beat, stuckAfter := beatOn, stuckOn
			if c.wakes.dark.Load() {
				beat, stuckAfter = beatOff, stuckOff
			}
			c.sleepOnBeat(beat)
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
			}
			switch {
			case now-turned >= stuckAfter && !stuck:
				stuck, stuckAt = true, turned
				where := w.where()
				c.screenLog("loop: has not turned for %s; %s", (now - turned).Round(time.Second), where)
				if hang, hangErr = c.loopHangReport(now-turned, where); hangErr != nil {
					c.screenLog("loop: report: %v", hangErr)
				}
			case now-turned < stuckAfter && stuck:
				stuck = false
				c.screenLog("loop: turned again after %s", (turned - stuckAt).Round(time.Second))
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
	s := "the loop's goroutine " + goroutineCalls(allStacks(), w.gid.Load())
	if n := w.keys.Load(); n > 0 {
		s += fmt.Sprintf("; %d keys from the renderer waiting", n)
	}
	if at := w.powerAt.Load(); at > 0 {
		s += fmt.Sprintf("; the last power key %s ago", (sinceLoopEpoch() - time.Duration(at)).Round(time.Second))
	}
	return s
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
