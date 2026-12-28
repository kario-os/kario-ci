package shell

import (
	"errors"
	"maps"
	"time"

	"github.com/kario-os/kario/hal/pm"
	"github.com/kario-os/kario/hal/powerlog"
)

// The power log (hal/powerlog, 28-battery.md §5.1): on a phone that
// sleeps, a line at each suspend and resume, when the screen turns on or
// off, and every powerlog.Every awake; phone-powerlog report makes tables
// of it, phone-dev standby-report the standby report (devstandby.go). A
// line reads a few hundred small files, off the loop.

// powerCounts is what the Shell counts for the power log from its start
// (powerlog's sh. keys) beside the wake audit (wakes.go): the lines
// (heartbeats) and pushes on pushd's gateway connection, each app's
// network wakes by powerlog.NetKey and what held suspends up by
// powerlog.HeldKey.
type powerCounts struct {
	beats, pushes int64
	net           map[string]int64
	held          map[string]int64
}

// holdersSeen counts each holder of a suspend held up of a kind
// (powerlog.HeldAbort, HeldWait).
func (p *powerCounts) holdersSeen(holders []pm.Holder, kind string) {
	if p.held == nil {
		p.held = map[string]int64{}
	}
	for _, h := range holders {
		p.held[powerlog.HeldKey(h.Name, h.WakeLock, kind)]++
	}
}

// netWake counts a network wake of an app (powerlog.NetPush...).
func (c *Core) netWake(app, kind string) {
	c.sleep.brought++
	p := &c.sleep.counts
	if p.net == nil {
		p.net = map[string]int64{}
	}
	p.net[powerlog.NetKey(app, kind)]++
}

// setupPowerLog starts the log in the state directory.
func (c *Core) setupPowerLog() {
	if c.cfg.StateDir == "" {
		return
	}
	s := &c.sleep
	s.plog, s.plogAt = powerlog.Open(powerlog.Path(c.cfg.StateDir)), time.Now()
	s.plog.Add(powerlog.EvStart, "", c.standbyPhase(), c.powerGauges())
	c.measureNight()
	c.measureToday()
}

// powerGauges is what the Shell adds to a line: whether the screen is on,
// and its counters.
func (c *Core) powerGauges() map[string]int64 {
	on := int64(1)
	if c.screen.off {
		on = 0
	}
	g := map[string]int64{"screen": on}
	g[powerlog.ShellTimers], g[powerlog.ShellEvents] = c.wakes.totals()
	p := &c.sleep.counts
	g[powerlog.ShellBeats], g[powerlog.ShellPushes] = p.beats, p.pushes
	maps.Copy(g, p.net)
	maps.Copy(g, p.held)
	return g
}

// heldLine is a line asked for while a suspend was under way.
type heldLine struct {
	ev, why, standby string
	gauges           map[string]int64
}

// powerLine adds a line now. After a suspend's line it waits for wokeUp:
// the resume's line is written off the loop once the kernel is back, and
// the loop may hear of the wake (a key) before that; a line of its own
// first would put the suspend's Shell values after its newer ones, which
// reads as the Shell starting over and the suspend ending at the screen.
func (c *Core) powerLine(ev, why string) {
	s := &c.sleep
	if s.plog == nil {
		return
	}
	s.plogAt = time.Now()
	l := heldLine{ev, why, c.standbyPhase(), c.powerGauges()}
	if s.hold.Load() {
		s.held = append(s.held, l)
		return
	}
	s.plog.Add(l.ev, l.why, l.standby, l.gauges)
}

// flushHeld writes the lines held while the suspend was under way, after
// its resume's line.
func (c *Core) flushHeld() {
	s := &c.sleep
	for _, l := range s.held {
		s.plog.Add(l.ev, l.why, l.standby, l.gauges)
	}
	s.held = nil
}

// powerTick: a line every powerlog.Every awake (the monotonic clock stops
// while the phone is suspended) with what keeps it awake; with the
// housekeeping, after it decided.
func (c *Core) powerTick() {
	s := &c.sleep
	if s.plog == nil || time.Since(s.plogAt) < powerlog.Every {
		return
	}
	why := s.why
	if !s.allowed {
		why = "sleep off"
	}
	c.powerLine(powerlog.EvTick, why)
}

// resumeLine is the line after a suspend (off the loop, where it ended),
// with the standby phase and the gauges the suspend's line had: the Shell
// counted nothing while the phone slept.
func resumeLine(plog *powerlog.Log, sys pm.Sleeper, err error, standby string, gauges map[string]int64) {
	if plog == nil {
		return
	}
	ev, why := powerlog.EvResume, ""
	switch {
	case err == nil:
		why = sys.WokenBy()
	case errors.Is(err, pm.ErrAborted):
		ev, why = powerlog.EvAborted, err.Error()
	default:
		ev, why = powerlog.EvFailed, err.Error()
	}
	plog.Add(ev, why, standby, gauges)
}
