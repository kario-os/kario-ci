package shell

import (
	"fmt"
	"os"
	"time"

	halpower "github.com/kario-os/kario/hal/power"
)

// The low and the empty battery (docs/28-battery.md §11). Off external
// power (a source too weak to charge it counts as off: saverCharging), a
// toast asks for the charger at batteryLowAt, once a discharge. Once the
// battery says it is empty (batteryEmpty) on two reads batteryEvery apart,
// the screen lights with a banner, and if the read batteryOffAfter later
// still says so the phone powers off in order, before the battery's
// protection cuts it off with the flash mid-write; a charger plugged in
// meanwhile calls it off. A real battery powers the phone off only with
// EmptyPowerOffEnv; without it the Shell logs that it would. The developer
// machine's stand-in battery is never empty; a test's goes as far as the
// power-off, which it logs instead. Where the empty battery powers the
// phone off, a sleeping phone near empty wakes for the housekeeping, which
// reads the battery, sooner than the maintenance wake (batteryWake), and
// suspends again soon after a read that is not empty (batterySettled).

// EmptyPowerOffEnv: "1" has the Shell power the phone off when its battery
// is empty.
const EmptyPowerOffEnv = "PHONE_EMPTY_POWEROFF"

const (
	// batteryLowAt: the low battery's toast, at Android's critical warning
	// level; the gauge is read for an empty battery only at this level and
	// under.
	batteryLowAt = 5
	// batteryNearEmptyAt: about where the bq27411 says Critical (its SOCF
	// flag, TI's default).
	batteryNearEmptyAt = 2
	// batteryEvery: the reads for an empty battery, at least this far
	// apart: the bq27xxx driver answers a read sooner from its cache.
	batteryEvery = 5 * time.Second
	// batteryOffAfter: the banner's warning before the power-off.
	batteryOffAfter = 10 * time.Second
	// batteryLowWake, batteryNearEmptyWake: the longest a sleeping phone
	// goes between two housekeepings at batteryLowAt and under, and at
	// batteryNearEmptyAt and under or once a read said empty; in deep
	// standby or with the lid shut it would wait for the push heartbeat,
	// up to 28 minutes (28-battery.md §8). The 6T's gauge and PMIC raise
	// no wake-up interrupt as the level falls (§11).
	batteryLowWake       = maintenance
	batteryNearEmptyWake = 2 * time.Minute
)

type batteryState struct {
	// warned: the low battery's toast was shown this discharge.
	warned bool
	// level: the last read's level off external power, of a real battery
	// or a test's (0: on external power, or not known).
	level int
	// readAt: the last read for an empty battery; empty: it said so, why
	// with what.
	readAt time.Time
	empty  bool
	why    string
	// offAt: when the phone powers off (zero: it does not); notice the
	// banner that says so. done: the empty battery was seen to (the
	// power-off asked for, or not by EmptyPowerOffEnv) until a read or a
	// charger says otherwise.
	offAt  time.Time
	notice *banner
	done   bool
}

// checkBattery runs at the end of checkCharger, with the power it read.
// A battery that does not answer, or whose level never has, changes
// nothing: its gauge says neither empty nor not.
func (c *Core) checkBattery(p Power) {
	if p.NotReady || p.Unknown {
		return
	}
	b := &c.battery
	b.level = 0
	if p.Charging && !c.saver.weak {
		b.warned = false
		c.batteryForget("external power in")
		return
	}
	known := (!p.Simulated || c.powerOverride != nil) && p.Level > 0
	if known {
		b.level = p.Level
	}
	if known && !b.warned && p.Level <= batteryLowAt && !c.screen.dark() {
		b.warned = true
		c.screenLog("battery: at %d%%: asking for the charger", p.Level)
		c.showToast(tr.T("Battery low (%d%%): connect the charger", p.Level))
	}
	now := c.now()
	if !b.readAt.After(now) && now.Sub(b.readAt) < batteryEvery {
		return
	}
	b.readAt = now
	// The clock set back (by the user or the network) starts the
	// countdown over.
	if b.offAt.Sub(now) > batteryOffAfter {
		b.offAt = now.Add(batteryOffAfter)
	}
	empty, why := c.batteryEmpty(p)
	switch {
	case !empty:
		if b.empty && b.offAt.IsZero() && !b.done {
			c.screenLog("battery: one read said empty (%s), the next did not: nothing done", b.why)
		}
		c.batteryForget("no longer empty")
	case !b.empty:
		b.empty, b.why = true, why
	case b.done:
	case b.offAt.IsZero():
		c.batteryEmptied(why)
	case now.Before(b.offAt):
	default:
		c.batteryPowerOff(why)
	}
}

// batteryEmpty: the battery says it is empty (halpower.Gauge.Empty; a
// test's battery at 0%), and with what. The developer machine's stand-in
// never is, nor is a battery above batteryLowAt, whose gauge is not read.
func (c *Core) batteryEmpty(p Power) (bool, string) {
	switch {
	case c.powerOverride != nil:
		return p.Level <= 0, "at 0%"
	case p.Simulated || p.Level > batteryLowAt:
		return false, ""
	}
	g, ok := halpower.ReadGauge()
	switch {
	case !ok || !g.Empty:
		return false, ""
	case !g.Critical:
		return true, "at 0%, the gauge without capacity_level"
	case g.NoCapacity:
		return true, "the gauge says Critical"
	}
	return true, fmt.Sprintf("the gauge says Critical at %d%%", p.Level)
}

// batteryEmptied: a second read in a row said the battery is empty.
func (c *Core) batteryEmptied(why string) {
	b := &c.battery
	if !c.emptyPowersOff() {
		b.done = true
		c.screenLog("battery: empty (%s) on two reads %s apart; not powering off: %s=1 turns that on", why, batteryEvery, EmptyPowerOffEnv)
		return
	}
	b.offAt = c.now().Add(batteryOffAfter)
	b.notice = &banner{title: tr.T("Battery empty"), body: tr.T("Powering off"), until: time.Now().Add(batteryOffAfter + batteryEvery)}
	c.banner = b.notice
	c.screenLog("battery: empty (%s) on two reads %s apart: powering off in %s unless a charger comes in", why, batteryEvery, batteryOffAfter)
	c.Wake("battery empty")
}

// batteryPowerOff: batteryOffAfter after the banner the battery still says
// it is empty, and no charger came in.
func (c *Core) batteryPowerOff(why string) {
	b := &c.battery
	b.offAt, b.done = time.Time{}, true
	if c.powerOverride != nil {
		c.screenLog("battery: still empty %s later (%s); a simulated battery powers nothing off", batteryOffAfter, why)
		return
	}
	c.screenLog("battery: still empty %s later (%s): powering off", batteryOffAfter, why)
	c.powerOff("poweroff")
}

// batteryForget forgets an empty battery; a power-off coming is called
// off, for why.
func (c *Core) batteryForget(why string) {
	b := &c.battery
	if !b.offAt.IsZero() {
		c.screenLog("battery: %s; not powering off", why)
	}
	if b.notice != nil && c.banner == b.notice {
		c.banner = nil
	}
	b.empty, b.why, b.offAt, b.notice, b.done = false, "", time.Time{}, nil, false
}

// batteryReading: a read said the battery is empty and it is not seen to
// yet; the phone stays awake for the next read and the power-off.
func (c *Core) batteryReading() bool { return c.battery.empty && !c.battery.done }

// emptyPowersOff: an empty battery powers the phone off (a test's goes as
// far as saying it would).
func (c *Core) emptyPowersOff() bool {
	return c.powerOverride != nil || os.Getenv(EmptyPowerOffEnv) == "1"
}

// batteryWake is the longest a sleeping phone goes between two
// housekeepings for its battery, and why, for the sleep's log; zero above
// batteryLowAt, on external power, and where an empty battery powers
// nothing off, which a wake would not change.
func (c *Core) batteryWake() (time.Duration, string) {
	b := &c.battery
	switch {
	case !c.emptyPowersOff():
	case b.empty:
		return batteryNearEmptyWake, "the battery read empty"
	case b.level > 0 && b.level <= batteryNearEmptyAt:
		return batteryNearEmptyWake, fmt.Sprintf("the battery at %d%%", b.level)
	case b.level > 0 && b.level <= batteryLowAt:
		return batteryLowWake, fmt.Sprintf("the battery at %d%%", b.level)
	}
	return 0, ""
}
