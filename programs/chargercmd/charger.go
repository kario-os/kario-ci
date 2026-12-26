package chargercmd

import (
	"fmt"
	"strings"
	"time"

	"github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/shell"
)

// screenTime: the screen goes off this long after it lit. unplugGrace: a
// charger gone this long powers the phone off (a cable that slipped and
// went back in keeps it charging).
const (
	screenTime  = 5 * time.Second
	unplugGrace = 3 * time.Second
)

// holdToStart: the power key held this long from its key-down (the
// kernel's, so that the resume from a suspend counts) starts the system,
// as Android's charger does (healthd's POWER_ON_KEY_TIME, from the
// key-down too). holdStep: the hold's progress moves on this often.
// tapMax: a press let go within this is a tap, which on a lit screen
// turns it off; held longer and let go early, it was a start given up,
// and the screen stays lit (Android's power key is long from 500 ms).
const (
	holdToStart = 2 * time.Second
	holdStep    = 100 * time.Millisecond
	tapMax      = 500 * time.Millisecond
)

// bootMinLevel: below this level, or while the gauge says Critical, a
// hold does not start the system but waits for the level. The gauge's 0%
// is already its empty voltage under load; the system's start (the
// modem's boot, the panel, every service) draws more than a computer's
// port gives, so the battery makes up the rest, and a phone at 0-2% would
// die on the way and be started by its charger again, over and over.
const bootMinLevel = 3

// batteryWait: a battery whose driver does not answer yet
// (power.Supply.NotReady: the QCM6490 phones' until their ADSP is up) is
// waited for this long: it is not taken for unplugged, a hold waits for
// its level, the phone stays awake to read it every second. Then it counts
// as a battery without a level, so that a phone whose ADSP never comes up
// (its firmware missing) still starts on a hold.
const batteryWait = 30 * time.Second

// Sleep with the screen off: not within sleepAfter of a key or of the
// screen going off; awake awakeAfterWake after a wake (the key that woke
// it and the supplies' uevents come after the thaw, and the bq27xxx gauge
// answers from a reading up to 5 s old by the kernel's tick, which stops
// in suspend); the RTC wakes it every refresh to read the battery (full,
// a charger gone that woke nothing), every startRefresh while a start
// waits for the level.
const (
	sleepAfter     = 5 * time.Second
	awakeAfterWake = 6 * time.Second
	refresh        = 10 * time.Minute
	startRefresh   = time.Minute
)

// The ways out of charger mode.
const (
	actReboot   = "reboot"
	actPoweroff = "poweroff"
)

// looks are the standby screen's words (shell.Standby).
type looks interface {
	Clock(t time.Time) string
	Date(t time.Time) string
	Theme() string
	Contrast() bool
}

// screen is what the charger shows on: the renderer's frame and the
// panel's power.
type screen interface {
	Frame(f shell.Frame)
	Screen(on bool)
}

// charger is charger mode's state: the battery, the screen and how it
// ends. Its methods are the events; the caller brings the time.
type charger struct {
	looks  looks
	screen screen
	// own: the renderer draws charger mode's own screen (feature
	// "charger", shell.FrameCharger); else it is shown the standby
	// screen's frame.
	own bool
	// act starts a way out (actReboot, actPoweroff); an error leaves the
	// charger as it was, so that the next press tries again.
	act func(what string) error
	log func(format string, a ...any)

	sup     power.Supply
	battery bool
	gauge   power.Gauge
	on      bool
	offAt   time.Time
	// unplugged: when the charger went (zero while one is plugged in).
	unplugged time.Time
	leaving   string
	// pending: held while the battery was too low; the system starts once
	// it is not.
	pending bool
	// keyAt: the last power key; darkAt: when the screen last went off;
	// woke: the last wake from a suspend.
	keyAt, darkAt, woke time.Time
	// held: when the power key went down, while the renderer has not said
	// how the press ended (zero from a renderer that does not report the
	// key-down); heldLit: the press lit the screen.
	held    time.Time
	heldLit bool
	// notReadyAt: when the battery stopped answering (zero while it
	// answers); gaveUp: it has not answered for batteryWait.
	notReadyAt time.Time
	gaveUp     bool
	// level: the last level the battery answered (leveled: one did),
	// kept for a read whose level did not answer (power.Supply.NoLevel);
	// noLevel: the last read was one.
	level            int
	leveled, noLevel bool
}

// begin: the renderer is up with the panel on.
func (c *charger) begin(now time.Time, sup power.Supply, battery bool, g power.Gauge) {
	c.sup, c.battery, c.gauge = c.kept(sup), battery, g
	c.answering(now)
	switch {
	case c.awaiting():
		c.log("the battery does not answer yet: waiting up to %s for it", batteryWait)
	case battery && !sup.Charging:
		c.unplugged = now
		c.log("no charger at the start: powering off in %s unless one is plugged in", unplugGrace)
	}
	c.light(now)
}

// answering follows whether the battery answers (batteryWait).
func (c *charger) answering(now time.Time) {
	switch {
	case !c.battery || !c.sup.NotReady:
		c.notReadyAt, c.gaveUp = time.Time{}, false
	case c.notReadyAt.IsZero():
		c.notReadyAt = now
	case !c.gaveUp && !now.Before(c.notReadyAt.Add(batteryWait)):
		c.gaveUp = true
		c.log("the battery has not answered for %s: going on without its level", batteryWait)
	}
}

// kept is sup with, for a read whose level did not answer while the
// chargers did (power.Supply.NoLevel: the 6T's bq27411 failing an I2C
// read), the last level that did; the level stopping and starting to
// answer is logged once each.
func (c *charger) kept(sup power.Supply) power.Supply {
	switch {
	case sup.NotReady:
	case !sup.NoLevel:
		if c.noLevel {
			c.log("the battery's level answers: %d%%", sup.Level)
		}
		c.level, c.leveled, c.noLevel = sup.Level, true, false
	default:
		switch {
		case c.noLevel:
		case c.leveled:
			c.log("the battery's level does not answer: keeping %d%% until it does", c.level)
		default:
			c.log("the battery's level does not answer yet")
		}
		c.noLevel = true
		sup.Level = c.level
	}
	return sup
}

// levelless: no level to show or go by: the battery has no capacity to
// read, or its level has not answered since charger mode started.
func (c *charger) levelless() bool {
	if c.sup.NoLevel {
		return !c.leveled
	}
	return c.gauge.NoCapacity
}

// awaiting: the battery does not answer yet, for less than batteryWait;
// its level and whether a charger is in are not known.
func (c *charger) awaiting() bool { return c.battery && c.sup.NotReady && !c.gaveUp }

// supply: the power supplies changed, or were read again.
func (c *charger) supply(now time.Time, sup power.Supply, battery bool, g power.Gauge) {
	was, awaited := c.sup, c.awaiting()
	c.sup, c.battery, c.gauge = c.kept(sup), battery, g
	c.answering(now)
	switch {
	case c.awaiting():
		if !awaited {
			c.log("the battery does not answer: waiting up to %s for it", batteryWait)
		}
		if c.on {
			c.draw(now)
		}
	case battery && was.NotReady && !sup.NotReady && !sup.Charging && c.unplugged.IsZero():
		c.unplugged = now
		c.log("the battery answers, no charger: powering off in %s unless one is plugged in", unplugGrace)
		c.light(now)
	case battery && was.Charging && !sup.Charging && c.unplugged.IsZero():
		c.unplugged = now
		c.log("charger unplugged: powering off in %s unless it comes back", unplugGrace)
		c.light(now)
	case battery && sup.Charging && !c.unplugged.IsZero():
		c.unplugged = time.Time{}
		c.log("charger back: charging")
		c.light(now)
	case c.pending && c.leaving == "" && c.unplugged.IsZero() && !c.tooLow():
		if c.sup.NotReady || c.levelless() {
			c.log("starting without the battery's level")
		} else {
			c.log("battery at %d%%: starting", c.sup.Level)
		}
		c.leave(now, actReboot)
	case c.on:
		c.draw(now)
	}
}

// press: the power key went down, ago before now by the kernel's clock
// (the renderer's report of the key-down): the screen lights at once and
// shows the hold's progress until the renderer says how the press ended.
func (c *charger) press(now time.Time, ago time.Duration) {
	c.keyAt = now
	if c.leaving != "" {
		return
	}
	c.held, c.heldLit = now.Add(-ago), !c.on
	c.light(now)
}

// key: the power key let go before holdToStart (a short press) or held
// for it.
func (c *charger) key(now time.Time, long bool) {
	c.keyAt = now
	held := c.held
	c.held = time.Time{}
	switch {
	case c.leaving != "":
	case long && c.tooLow():
		switch {
		case c.pending:
		case c.awaiting():
			c.log("the battery does not answer yet: starting once it does, at %d%% or more", bootMinLevel)
		default:
			c.log("battery at %d%%: too low to start; starting at %d%%", c.sup.Level, bootMinLevel)
		}
		c.pending = true
		c.light(now)
	case long:
		c.leave(now, actReboot)
	case !held.IsZero() && (c.heldLit || now.Sub(held) > tapMax):
		c.light(now)
	case c.on:
		c.dark(now)
	default:
		c.light(now)
	}
}

// holding: the power key is down and the charger shows its progress.
func (c *charger) holding() bool { return !c.held.IsZero() && c.leaving == "" }

// holdProgress: how far the hold has come, in holdSteps, 0 to 1.
func (c *charger) holdProgress(now time.Time) float64 {
	steps := int64(holdToStart / holdStep)
	return float64(min(max(int64(now.Sub(c.held)/holdStep), 0), steps)) / float64(steps)
}

// tick: time passed; the screen times out, an unplugged charger stays
// gone, the clock moves on.
func (c *charger) tick(now time.Time) {
	switch {
	case c.leaving != "":
	case !c.unplugged.IsZero() && !now.Before(c.unplugged.Add(unplugGrace)):
		c.leave(now, actPoweroff)
	case c.on && c.unplugged.IsZero() && !now.Before(c.offAt):
		c.dark(now)
	case c.on:
		c.draw(now)
	}
}

// busy: something is due soon (the screen is on, the phone powers off
// shortly, the battery may answer any moment), so ticks come every second
// rather than for the slow poll.
func (c *charger) busy() bool { return c.on || !c.unplugged.IsZero() || c.awaiting() }

// tooLow: the battery is too low to start the system (bootMinLevel), or
// its level is awaited. A board without a battery (on a bench supply)
// never is.
func (c *charger) tooLow() bool {
	return c.battery && (c.awaiting() || c.gauge.Critical || !c.levelless() && c.sup.Level < bootMinLevel)
}

// sleepPlan is when the phone must be awake again (its RTC wake) if it
// suspends now, or what keeps it awake.
func (c *charger) sleepPlan(now time.Time) (time.Time, string) {
	switch {
	case c.leaving != "":
		return time.Time{}, c.leaving
	case c.on:
		return time.Time{}, "screen on"
	case !c.unplugged.IsZero():
		return time.Time{}, "charger unplugged"
	case c.awaiting():
		return time.Time{}, "battery not answering"
	case c.sup.Detecting:
		return time.Time{}, "charger being identified"
	case now.Sub(c.keyAt) < sleepAfter:
		return time.Time{}, "key"
	case now.Sub(c.darkAt) < sleepAfter:
		return time.Time{}, "screen just off"
	case now.Sub(c.woke) < awakeAfterWake:
		return time.Time{}, "just woke"
	case c.pending:
		return now.Add(startRefresh), ""
	}
	return now.Add(refresh), ""
}

// woken: the phone runs again after a suspend (or one called off).
func (c *charger) woken(now time.Time) { c.woke = now }

func (c *charger) light(now time.Time) {
	c.offAt = now.Add(screenTime)
	c.draw(now)
	if !c.on {
		c.on = true
		c.screen.Screen(true)
	}
}

func (c *charger) dark(now time.Time) {
	c.held = time.Time{}
	if c.on {
		c.on, c.darkAt = false, now
		c.screen.Screen(false)
	}
}

func (c *charger) leave(now time.Time, what string) {
	c.leaving = what
	c.light(now)
	c.log("%s", what)
	if err := c.act(what); err != nil {
		c.log("%s: %v", what, err)
		c.leaving = ""
		c.draw(now)
	}
}

func (c *charger) draw(now time.Time) {
	hint := tr.T("Hold the power key to start")
	var progress *float64
	switch {
	case c.leaving == actReboot:
		hint = tr.T("Starting…")
	case c.leaving == actPoweroff:
		hint = tr.T("Powering off…")
	case c.holding():
		hint = tr.T("Keep holding to start")
		p := c.holdProgress(now)
		progress = &p
	case c.pending:
		hint = tr.T("Starting at %d%%", bootMinLevel)
	}
	f := shell.Frame{T: "frame", Screen: "charger", Body: []shell.FrameNode{}, Theme: c.looks.Theme(), Contrast: c.looks.Contrast()}
	if c.own {
		f.Charger = c.look(hint, progress)
		c.screen.Frame(f)
		return
	}
	lines := []string{c.line()}
	if l := c.current(); l != "" {
		lines = append(lines, l)
	}
	f.Status = shell.FrameStatus{Time: c.looks.Clock(now), Battery: c.sup.Level, Charging: c.sup.Charging && c.battery, Percent: !c.sup.NotReady && !c.levelless()}
	f.Idle = &shell.FrameIdle{Time: c.looks.Clock(now), Date: c.looks.Date(now), Lines: lines, Hint: hint, Progress: progress}
	c.screen.Frame(f)
}

// look is charger mode's own screen: the phone said to be off, the
// battery's level, what charges it, what is wrong; no clock, no network.
func (c *charger) look(hint string, progress *float64) *shell.FrameCharger {
	known := c.battery && !c.sup.NotReady && !c.levelless()
	on := c.battery && c.sup.Charging && c.unplugged.IsZero() && !c.sup.NotReady
	f := &shell.FrameCharger{Percent: known, Charging: on, Full: on && c.gauge.Status == "Full", Low: c.tooLow() && !c.awaiting(),
		Head: c.head(), Lines: []string{}, Hint: hint, Progress: progress}
	if known {
		f.Level = c.sup.Level
	}
	switch {
	case !c.unplugged.IsZero():
		f.Warn = tr.T("Charger unplugged: powering off")
	case f.Low:
		f.Warn = tr.T("Too low to start")
	}
	var about []string
	for _, s := range []string{c.kind(), c.current()} {
		if s != "" {
			about = append(about, s)
		}
	}
	if len(about) > 0 {
		f.Lines = append(f.Lines, strings.Join(about, " · "))
	}
	return f
}

// head says at a glance that the phone is off, and what its battery does.
func (c *charger) head() string {
	switch {
	case !c.battery:
		return tr.T("Off · No battery found")
	case !c.unplugged.IsZero():
		return tr.T("Off · Not charging")
	case c.sup.NotReady:
		return tr.T("Off · Reading the battery…")
	case c.gauge.Status == "Full":
		return tr.T("Off · Charged")
	case c.sup.Fast:
		return tr.T("Off · Fast charging")
	}
	return tr.T("Off · Charging")
}

// kind names the charger charging the battery, where its driver says
// what it is (not while it finds out).
func (c *charger) kind() string {
	if !c.battery || !c.sup.Charging || !c.unplugged.IsZero() || c.sup.NotReady {
		return ""
	}
	switch c.sup.Source {
	case power.USBPD:
		return "USB PD"
	case power.USBDCP:
		return tr.T("Wall charger")
	case power.USB:
		return "USB"
	case power.Mains:
		return tr.T("Power adapter")
	}
	return ""
}

// line says what the battery is doing.
func (c *charger) line() string {
	level := c.sup.Level
	switch {
	case !c.battery:
		return tr.T("No battery found")
	case !c.unplugged.IsZero():
		return tr.T("Charger unplugged: powering off")
	case c.sup.NotReady:
		return tr.T("Reading the battery…")
	case c.tooLow() && c.levelless():
		return tr.T("Charging - too low to start")
	case c.tooLow():
		return tr.T("Charging, %d%% - too low to start", level)
	case c.gauge.Status == "Full":
		return tr.T("Full")
	case c.levelless() && c.sup.Fast:
		return tr.T("Fast charging")
	case c.levelless():
		return tr.T("Charging")
	case c.sup.Fast:
		return tr.T("Fast charging, %d%%", level)
	}
	return tr.T("Charging, %d%%", level)
}

// current is the charge current when the battery reports one, as a size:
// drivers differ in its sign.
func (c *charger) current() string {
	if !c.battery || !c.sup.Charging || !c.unplugged.IsZero() || !c.gauge.HasCurrent {
		return ""
	}
	ua := c.gauge.Current
	if ua < 0 {
		ua = -ua
	}
	return fmt.Sprintf("%d mA", (ua+500)/1000)
}
