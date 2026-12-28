package shell

import (
	"cmp"
	"fmt"
	"time"

	"github.com/kario-os/kario/hal/sensor"
)

// The standby phases (28-battery.md §13.3), the default standby's state
// machine: deep standby's one periodic wake and its maintenance windows
// follow it (standbywindow.go); in deep standby apps out of the foreground
// have no location and iwd does not scan while the station is on no
// network (standbyChanged), and the apps' own connections make no wake
// of their own (standbykeep.go), but for the apps the user exempted.
//
//   - awake: the screen on or off for less than sleepAfter, or something
//     the user started keeps the phone up: a call (or one ringing), an
//     alarm ringing, sound, an update installing, a computer using the USB
//     link (or kept by its developer option).
//   - light: the screen off past that with none of them: the suspend of
//     sleep.go. A wake within it (the housekeeping, a job, a push, the
//     heartbeat, an NFC reader) leaves the phase as it is.
//   - deep: the phone light and quiet for deepAfter, quiet meaning not
//     moved by the accelerometer's activity engine (read off the loop
//     around each suspend, never a wake-up source: hal/sensor's Motion)
//     or, on a board without one (the 6T's sensors are behind its SLPI,
//     the emulator), for deepAfterByTime; never on external power (a
//     source too weak to charge the phone counts as none, charges) nor
//     with Developer options' "No deep standby". Motion seen, external
//     power and that option bring it back to light and start the quiet
//     over; what brings it to awake also does.
//
// The phase changes at the decisions that look at it (the housekeeping,
// every offTick with the screen off and at each wake; the screen going on
// and off; a developer option set), so deep begins at the first of them
// past its time: the maintenance wake comes within maintenance.

const (
	deepAfter       = 30 * time.Minute
	deepAfterByTime = 60 * time.Minute
)

const (
	standbyAwake = "awake"
	standbyLight = "light"
	standbyDeep  = "deep"
)

type phaseState struct {
	// phase, why: the phase and the reason it changed to it, at since.
	phase, why string
	since      time.Time
	// quiet: light from then on with nothing that starts it over.
	quiet time.Time
	// motion: the accelerometer's activity engine (nil: by time);
	// motionFailed: it did not read once, and the phases go by time.
	motion       sensor.Motion
	motionFailed bool
	// win: deep standby's maintenance windows (standbywindow.go).
	win windowState
}

// setupStandby finds the accelerometer's activity engine on a phone.
func (c *Core) setupStandby(sku SKU) {
	if sku.ID == "" {
		return
	}
	if m := sensor.OpenMotion(); m != nil {
		c.standby.motion = m
		c.screenLog("standby: deep after %s still with the screen off (accelerometer %s)", deepAfter, m.Name())
		return
	}
	c.screenLog("standby: deep after %s with the screen off (no accelerometer)", deepAfterByTime)
}

// standbyPhase is the phase now (awake before the first decision).
func (c *Core) standbyPhase() string { return cmp.Or(c.standby.phase, standbyAwake) }

// standbyMotion is what can tell whether the phone moved, nil when the
// phases go by time.
func (c *Core) standbyMotion() sensor.Motion {
	if c.standby.motionFailed {
		return nil
	}
	return c.standby.motion
}

// standbyNow is the phase the phone is in at now and why, quiet moved on
// where it starts over.
func (c *Core) standbyNow(now time.Time) (string, string) {
	st, s := &c.standby, &c.screen
	if st.quiet.After(now) {
		st.quiet = now
	}
	if s.off && st.quiet.Before(s.offAt) {
		st.quiet = s.offAt
	}
	held := ""
	switch {
	case !s.off:
		st.quiet = now
		return standbyAwake, "screen on"
	case now.Sub(s.offAt) < sleepAfter:
		return standbyAwake, "screen just off"
	case c.anyCall() || c.ringing():
		held = "call"
	case c.alarmRinging():
		held = "alarm ringing"
	case c.soundPlaying():
		held = "sound"
	case c.update.state == "installing":
		held = "update installing"
	case c.bk.run != nil:
		held = "backup or restore running"
	case c.usbAwake() || c.usbInUse():
		held = "computer using USB"
	}
	if held != "" {
		st.quiet = now
		return standbyAwake, held
	}
	switch {
	case c.charges():
		st.quiet = now
		return standbyLight, "external power"
	case c.settings.DeveloperMode && c.settings.NoDeepStandby:
		st.quiet = now
		return standbyLight, "developer option"
	case st.phase == standbyDeep:
		return standbyDeep, st.why
	}
	after, how := deepAfterByTime, "no accelerometer"
	if c.standbyMotion() != nil {
		after, how = deepAfter, "still"
	}
	if q := now.Sub(st.quiet); q >= after {
		return standbyDeep, fmt.Sprintf("quiet for %s with the screen off, %s", q.Round(time.Minute), how)
	}
	if st.phase == standbyLight {
		return standbyLight, st.why
	}
	return standbyLight, "screen off, nothing keeps the phone awake"
}

// standbyCheck moves to the phase the phone is in now, logging the change.
func (c *Core) standbyCheck() {
	now := c.now()
	phase, why := c.standbyNow(now)
	st := &c.standby
	if st.phase == "" {
		st.phase, st.why, st.since = standbyAwake, "screen on", now
	}
	if phase == st.phase {
		return
	}
	was := st.phase
	st.phase, st.why, st.since = phase, why, now
	c.screenLog("standby: %s (%s)", phase, why)
	c.standbyChanged(was)
}

// standbyChanged follows the phase into deep standby and out of it: apps
// out of the foreground have no location in it (location.go), iwd does
// not scan while the station is on no network (wifistandby.go), and the
// apps whose server closed their connection in it are told as it ends
// (standbykeep.go).
func (c *Core) standbyChanged(was string) {
	if (was == standbyDeep) == (c.standby.phase == standbyDeep) {
		return
	}
	c.locHeldChanged()
	c.wifiStandby()
	c.keepaliveTellClosed("deep standby ended")
}

// readMotion asks the activity engine whether the phone moved (off the
// loop: an I2C read may hang).
func readMotion(m sensor.Motion) (bool, error) {
	if m == nil {
		return false, nil
	}
	return m.Moved()
}

// standbyMoved: what the activity engine said around a suspend. Motion
// brings deep standby back to light and starts the quiet over; an engine
// that does not read leaves the phases to go by time from then on.
func (c *Core) standbyMoved(moved bool, err error) {
	st := &c.standby
	switch {
	case err != nil:
		if !st.motionFailed {
			st.motionFailed = true
			c.screenLog("standby: the accelerometer does not read (%v): deep after %s by time", err, deepAfterByTime)
		}
		return
	case !moved || !c.screen.off:
		return
	}
	st.quiet = c.now()
	if st.phase == standbyDeep {
		st.phase, st.why, st.since = standbyLight, "moved", st.quiet
		c.screenLog("standby: light (moved)")
		c.standbyChanged(standbyDeep)
	}
}

// standbyReport is the dump's "standby".
func (c *Core) standbyReport() map[string]any {
	st := &c.standby
	out := map[string]any{"phase": c.standbyPhase(), "why": st.why, "motion": "none: by time"}
	if !st.since.IsZero() {
		out["since"] = st.since.Format(time.RFC3339)
	}
	if !st.quiet.IsZero() && st.phase != standbyAwake {
		out["quiet_since"] = st.quiet.Format(time.RFC3339)
	}
	if m := c.standbyMotion(); m != nil {
		out["motion"] = "accelerometer " + m.Name()
	} else if st.motionFailed {
		out["motion"] = "accelerometer does not read: by time"
	}
	if c.deepStandby() {
		out["windows"] = c.windowReport()
	}
	if c.radios.wifiHold.held {
		out["wifi_scans"] = "held"
	}
	if ids := c.standbyExemptApps(); len(ids) > 0 {
		out["exempt"] = ids
	}
	return out
}
