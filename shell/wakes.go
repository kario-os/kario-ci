package shell

import (
	"cmp"
	"maps"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Waking with the screen off (docs/28-battery.md §3): a phone awake with
// its screen off (the seconds after each wake, an emulator, a board that
// cannot suspend) has each CPU leave its idle state for every timer that
// fires. So with the screen off the Shell's own timers (the housekeeping,
// the loop's watchdog, the renderer's watchdog) wake on one grid, every
// offTick since loopEpoch, and cost one wake-up a turn together; the
// watchdogs beat no faster than the housekeeping, and the frame loop arms
// no frame timer (nothing is drawn). Timers that sleep with onBeat for the
// same interval (or a multiple of it) fire at the same instant.
//
// wakeMeter counts from the screen going off until it comes on: the
// distinct instants a timer of the Shell's was due, the events its loop
// ran, the housekeeping's turns and the frame timers that fired (the
// dump's "screen_off_wakes"; TestScreenOffWakeBudget holds them to a
// budget a turn). Due instants, not the times the timers ran: a timer the
// machine's load holds up still counts once, with the others due then.
// The instants and events also add up over every time the screen was off
// since the Shell started, for the power log (powerlog.ShellTimers), and
// the events by what they ran: the function a post hands the loop, by
// Go's name for it.

// onBeat is how long until the next multiple of every since loopEpoch, and
// that instant.
func onBeat(every time.Duration) (time.Duration, time.Duration) {
	now := sinceLoopEpoch()
	due := now - now%every + every
	return due - now, due
}

// wakeRing: how many due instants wakeMeter remembers, enough for the
// timers held up by load to come in late.
const wakeRing = 16

type wakeMeter struct {
	dark atomic.Bool
	mu   sync.Mutex
	// since: when the screen went off; the counts are of the time since.
	since                   time.Time
	instants, events, turns int64
	frames                  int64
	seen                    [wakeRing]time.Duration
	next                    int
	// allInstants, allEvents: the instants and events counted with the
	// screen off since the Shell started (the power log's); by, allBy the
	// events by eventName, since the screen went off and since the start.
	allInstants, allEvents int64
	by, allBy              map[string]int64
}

// screenDark starts the counts over as the screen goes off (true) and
// stops them as it comes on.
func (m *wakeMeter) screenDark(dark bool, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if dark && !m.dark.Load() {
		m.since, m.instants, m.events, m.turns, m.frames = now, 0, 0, 0, 0
		m.seen, m.next = [wakeRing]time.Duration{}, 0
		m.by = nil
	}
	m.dark.Store(dark)
}

// due notes that a timer due at (since loopEpoch) woke the Shell.
func (m *wakeMeter) due(at time.Duration) {
	if !m.dark.Load() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.seen {
		if s == at {
			return
		}
	}
	m.seen[m.next] = at
	m.next = (m.next + 1) % wakeRing
	m.instants++
	m.allInstants++
}

func (m *wakeMeter) add(ns ...*int64) {
	if !m.dark.Load() {
		return
	}
	m.mu.Lock()
	for _, n := range ns {
		*n++
	}
	m.mu.Unlock()
}

// event: the loop ran f; turn: the housekeeping turned; frame: a frame
// timer fired.
func (m *wakeMeter) event(f func()) {
	if !m.dark.Load() {
		return
	}
	name := eventName(f)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events++
	m.allEvents++
	if m.by == nil {
		m.by = map[string]int64{}
	}
	if m.allBy == nil {
		m.allBy = map[string]int64{}
	}
	m.by[name]++
	m.allBy[name]++
}

func (m *wakeMeter) turn()  { m.add(&m.turns) }
func (m *wakeMeter) frame() { m.add(&m.frames) }

// eventNames: eventName's answers by the function's address.
var eventNames sync.Map

// eventName is Go's name for the function f runs, without the module's
// path ("shell.(*Core).trySleep.func1.1", a method value's ends in -fm).
func eventName(f func()) string {
	if f == nil {
		return "?"
	}
	pc := reflect.ValueOf(f).Pointer()
	if n, ok := eventNames.Load(pc); ok {
		return n.(string)
	}
	name := "?"
	if fn := runtime.FuncForPC(pc); fn != nil {
		name = strings.TrimPrefix(fn.Name(), "github.com/kario-os/kario/")
	}
	eventNames.Store(pc, name)
	return name
}

// wakeSources is the n largest of by (all: n <= 0).
func wakeSources(by map[string]int64, n int) map[string]int64 {
	names := slices.SortedFunc(maps.Keys(by), func(a, b string) int { return cmp.Or(cmp.Compare(by[b], by[a]), cmp.Compare(a, b)) })
	if n > 0 && len(names) > n {
		names = names[:n]
	}
	out := map[string]int64{}
	for _, k := range names {
		out[k] = by[k]
	}
	return out
}

// bySource: the events by what they ran since the Shell started, the n
// largest.
func (m *wakeMeter) bySource(n int) map[string]int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return wakeSources(m.allBy, n)
}

// totals: the instants and events counted with the screen off since the
// Shell started.
func (m *wakeMeter) totals() (instants, events int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.allInstants, m.allEvents
}

// WakeCounts is what the meter counted since the screen went off; Sources
// the events by what they ran, the wakeSourcesShown largest.
type WakeCounts struct {
	Dark     bool             `json:"dark"`
	Seconds  float64          `json:"seconds"`
	Instants int64            `json:"timer_instants"`
	Events   int64            `json:"loop_events"`
	Turns    int64            `json:"housekeeping_turns"`
	Frames   int64            `json:"frame_timers"`
	Sources  map[string]int64 `json:"sources,omitempty"`
}

// wakeSourcesShown: how many of the events' sources the counts name.
const wakeSourcesShown = 12

func (m *wakeMeter) counts(now time.Time) WakeCounts {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := WakeCounts{Dark: m.dark.Load(), Instants: m.instants, Events: m.events, Turns: m.turns, Frames: m.frames}
	if len(m.by) > 0 {
		w.Sources = wakeSources(m.by, wakeSourcesShown)
	}
	if !m.since.IsZero() && w.Dark {
		w.Seconds = now.Sub(m.since).Round(time.Second).Seconds()
	}
	return w
}

// sleepOnBeat sleeps until the next multiple of every since loopEpoch,
// notes the wake-up and returns that instant.
func (c *Core) sleepOnBeat(every time.Duration) time.Duration {
	d, due := onBeat(max(every, time.Millisecond))
	time.Sleep(d)
	c.wakes.due(due)
	return due
}
