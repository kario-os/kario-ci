package shell

import (
	"errors"
	"fmt"
	"slices"
	"time"

	halpower "github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/ui"
)

// Battery saver (28-battery.md §11), as Android's Battery Saver and iOS's
// Low Power Mode. The user turns it on in Settings › Battery or the power
// menu, or it turns on by itself once the battery, off external power, is
// down to the level set (BatterySaverAt, saverAtDefault unless set; 0
// never), leaving a notice (saverNotify), once a discharge: turned off
// below that level, it stays off until the phone is charged.
// Charging from below saverOffAt to it turns it off, as Android's
// does. On external power it stays on but is not in force, unless the
// battery has been discharging on it for saverWeakAfter (Power.Draining:
// a computer's USB port gives 500 mA, less than the phone draws with the
// screen on), until it has charged for as long again: such a source
// counts as no charger here, for turning it on by itself too, and for the
// jobs that ask for the charger, the night's install and the automatic
// update's battery floor (charges).
//
// In force it writes none of the user's settings: each part asks saverOn()
// beside the setting it follows, so leaving restores everything at once,
// a restarted Shell included:
//   - standard motion is reduced (motion.go);
//   - the refresh rate is capped at ui.StandardHz (display.go);
//   - apps' jobs wait while the app is not in front, and so does the
//     contacts sync: they neither run nor wake the phone (jobs.go,
//     sleep.go), and run in the first wake after it ends; the store's
//     update check and takedown list are two such jobs;
//   - the automatic system update neither checks nor downloads, and one
//     installing stops, paused (updateauto.go); it looks again as soon as
//     the saver ends. What the user installs goes on;
//   - photo grids get no thumbnails made ahead of the focus, only those
//     shown (thumbs.go);
//   - the system wakes for an app's own connection's heartbeat at
//     saverKeepStretch times its interval, at most saverKeepOwnPerHour
//     times an hour; heartbeats still ride the wakes that come anyway
//     (keepalive.go);
//   - apps out of the foreground get no location, and those kept running
//     for it freeze (location.go);
//   - the screen goes off after saverScreenOff at most (screen.go).
//
// The status bar's battery takes the warning colour (FrameStatus.Saver,
// the text renderer's saverMark) while it is on, on external power too,
// as iOS's yellow battery on the charger: the mark follows the switch.
//
// The family checks and the parent's location requests (family.go) go on:
// a child must not slip out of them by turning the saver on. Nor does
// pushd's heartbeat change: it is already the longest the network keeps
// the connection for (push.Heartbeat), and a longer one costs a
// reconnection.

const (
	saverAtDefault = 15 // percent
	// saverOffAt: charging up to this level turns the saver off.
	saverOffAt          = 90
	saverScreenOff      = 15 // seconds, the shortest of screenOffChoices
	saverKeepStretch    = 2
	saverKeepOwnPerHour = keepaliveOwnPerHour / 2
	// saverMark is the text renderer's sign of it, left of the battery.
	saverMark = "🍃"
	// saverWhy is why what it holds back waits, in the log.
	saverWhy = "battery saver"
	// saverWeakAfter: how long the battery discharges (or charges) on
	// external power at every check before the source counts as too weak
	// (or as a charger again): neither a plug's first seconds nor a burst
	// of work turns it.
	saverWeakAfter = time.Minute
	// weakWhy is why what waits for the charger waits on such a source,
	// in the log.
	weakWhy = "the power source is too weak to charge the phone"
)

// saverAtChoices are the levels it may turn on by itself at (0: never).
var saverAtChoices = []int{5, 10, 15, 20, 30}

var errSaverAt = errors.New("battery_saver_at must be one of the choices, or 0 for never")

type saverState struct {
	// on: in force at the last checkSaver (logged as it changes); filling:
	// charging from below saverOffAt.
	on, filling bool
	// weak: the source in is too weak (saverCharging); turned: since when
	// the battery has said otherwise (zero: it agrees).
	weak   bool
	turned time.Time
	// noticed: saverNotify's notice was put up since the switch was last
	// off.
	noticed bool
}

// saverOn: the battery saver is in force.
func (c *Core) saverOn() bool { return c.saver.on }

// saverCharging is checkSaver's word on whether the phone charges: on
// external power, unless the battery has been discharging on it for
// saverWeakAfter, until it has charged for as long again. Unplugged, the
// source is forgotten.
func (c *Core) saverCharging(p Power) bool {
	s := &c.saver
	if !p.Charging {
		s.weak, s.turned = false, time.Time{}
		return false
	}
	now := c.now()
	switch {
	case p.Draining == s.weak:
		s.turned = time.Time{}
	case s.turned.IsZero() || s.turned.After(now):
		s.turned = now
	case now.Sub(s.turned) >= saverWeakAfter:
		s.weak, s.turned = p.Draining, time.Time{}
	}
	return !s.weak
}

// charges: the phone charges by saverCharging's rule as checkSaver last
// judged it: external power in, unless the source counts as too weak. The
// jobs that ask for the charger, the night's install and the automatic
// update below autoUpdateBattery wait for it, as Android's JobScheduler
// waits for the battery to charge; the screen (Stay awake while charging,
// the toast), Settings' "charging" and the user's own install (its
// updateBattery floor) follow the cable.
func (c *Core) charges() bool { return c.power().Charging && !c.saver.weak }

// drainNote is the battery's discharge for the log, when its gauge gives
// the current: its size, as drivers differ in its sign.
func drainNote(p Power) string {
	if p.Simulated {
		return ""
	}
	g, ok := halpower.ReadGauge()
	if !ok || !g.HasCurrent {
		return ""
	}
	return fmt.Sprintf(" at %d mA", (max(g.Current, -g.Current)+500)/1000)
}

// saverMarked: the status bar marks the battery saver: it is on, in force
// or waiting while external power is in.
func (c *Core) saverMarked() bool { return c.settings.BatterySaver }

// checkSaver runs with the housekeeping and as the charger comes and goes:
// what saverTurns turns nobody asked for, so it is written off the loop.
func (c *Core) checkSaver() {
	if c.saverTurns() {
		c.saveSettingsLater()
	}
}

// saverTurns turns the saver on at the level set and off once charged,
// and applies a change of whether it is in force; true: it changed the
// settings, which the caller writes.
func (c *Core) saverTurns() (changed bool) {
	s, set := &c.saver, &c.settings
	p := c.power()
	// The developer machine's stand-in battery turns nothing on; a test's
	// does.
	known := (!p.Simulated || c.powerOverride != nil) && p.Level > 0
	charging := p.Charging && !s.weak
	if !p.NotReady {
		charging = c.saverCharging(p)
	}
	switch {
	case p.NotReady || p.Unknown:
		// The battery (or its level, with none read yet) does not answer:
		// nothing turns; in force or not as on the last reading it
		// answered, or, with none, as off external power.
	case charging:
		if set.BatterySaverFired {
			set.BatterySaverFired = false
			changed = true
		}
		switch {
		case p.Level < saverOffAt:
			s.filling = true
		case s.filling && set.BatterySaver:
			s.filling = false
			set.BatterySaver = false
			changed = true
			c.log.Printf("battery saver: off (charged to %d%%)", p.Level)
		}
	case known && !set.BatterySaverFired && set.BatterySaverAt > 0 && p.Level <= set.BatterySaverAt:
		s.filling = false
		set.BatterySaverFired = true
		if !set.BatterySaver {
			set.BatterySaver = true
			c.log.Printf("battery saver: on by itself (battery at %d%%, set to turn on at %d%%)", p.Level, set.BatterySaverAt)
			c.showToast(tr.T("Battery saver on: battery at %d%%", p.Level))
			c.saverNotify(p.Level)
		}
		changed = true
	default:
		s.filling = false
	}
	if !set.BatterySaver {
		c.saverDropNotice()
	}
	on := set.BatterySaver && !charging
	if on == s.on {
		return
	}
	s.on = on
	switch {
	case on && p.Charging:
		c.log.Printf("battery saver: in force (external power, but the battery discharging%s)", drainNote(p))
	case on:
		c.log.Printf("battery saver: in force")
	case set.BatterySaver:
		c.log.Printf("battery saver: not in force (external power)")
	default:
		c.log.Printf("battery saver: not in force (off)")
	}
	c.saverChanged()
	return
}

// saverChanged applies a change of whether the saver is in force to what
// does not look again by itself: the display's cap, the location, the
// apps it let freeze for want of the location, woken to go on with it,
// and the automatic system update, which looks at its conditions in the
// next tick rather than autoUpdateRetry (or autoPauseCheck) after the
// last look.
func (c *Core) saverChanged() {
	c.checkDisplay()
	if !c.saverOn() {
		c.update.auto.tried, c.update.pausedAt = time.Time{}, time.Time{}
	}
	c.locHeldChanged()
}

// setSaver is settings.set's battery_saver and battery_saver_at; the caller
// saves the settings (settings.set does after every key). What the saver
// then turns by itself (checkSaver) is written off the loop.
func (c *Core) setSaver(key string, v float64) error {
	set := &c.settings
	switch key {
	case ui.SettingBatterySaverAt:
		at := int(v)
		if float64(at) != v || at != 0 && !slices.Contains(saverAtChoices, at) {
			return errSaverAt
		}
		if at != set.BatterySaverAt {
			c.whenKept(func() { c.log.Printf("battery saver: turns on by itself at %d%% (0: never)", at) })
		}
		set.BatterySaverAt = at
	default:
		on := v != 0
		if on != set.BatterySaver {
			c.whenKept(func() { c.log.Printf("battery saver: %s (the user)", onOff(on)) })
		}
		set.BatterySaver = on
		// Turned off below the level, it does not turn on again by itself
		// until the phone is charged.
		if p := c.power(); !on && !p.Unknown && (!p.Charging || c.saver.weak) && p.Level <= set.BatterySaverAt {
			set.BatterySaverFired = true
		}
	}
	c.whenKept(c.checkSaver)
	return nil
}

// saverNotify puts up, in Settings' name, that the saver turned on by
// itself with the battery at level and what waits, offering to turn it
// off; opening it shows Settings › Battery. A state, not news (as
// locBgNotify's): no banner, sound or light, which would cost what the
// saver saves; on a lit screen the toast says it. It goes when the switch
// goes off (saverDropNotice); one the user cleared stays away.
func (c *Core) saverNotify(level int) {
	s := c.appByID(healthApp)
	if s == nil {
		return
	}
	c.locDropNotif(s, ui.NotifBatterySaver)
	c.notifs = append([]*notif{{app: s, at: time.Now(), seen: true, ongoing: true, n: ui.Notification{ID: ui.NotifBatterySaver,
		Title:   tr.T("Battery saver on"),
		Body:    tr.T("The battery was at %d%%. Until it ends, apps' background jobs and location, automatic updates and thumbnails made ahead wait, and the screen goes off sooner. It turns off once charging reaches %d%%.", level, saverOffAt),
		Actions: []ui.Action{{ID: "off", Label: tr.T("Turn off"), Key: "o"}}}}}, c.notifs...)
	c.trimNotifs(s)
	c.saver.noticed = true
	if c.sys != nil {
		c.refreshSystemTop()
	}
}

// saverDropNotice takes saverNotify's notice out of the centre: the
// switch is off.
func (c *Core) saverDropNotice() {
	if !c.saver.noticed {
		return
	}
	c.saver.noticed = false
	if s := c.appByID(healthApp); s != nil && c.locDropNotif(s, ui.NotifBatterySaver) && c.sys != nil {
		c.refreshSystemTop()
	}
}

// saverNotifAction takes the Turn off of saverNotify's notice
// (sendNotifAction); false for the other notifications.
func (c *Core) saverNotifAction(n *notif, action string) bool {
	if n.app == nil || n.app.M.ID != healthApp || n.n.ID != ui.NotifBatterySaver {
		return false
	}
	if action == "off" {
		_ = c.setSaver(ui.SettingBatterySaver, 0)
		c.saveSettings()
		c.showToast(tr.T("Battery saver off"))
	}
	return true
}

// toggleSaver is the power menu's entry, one press as airplane mode's
// beside it: Kario has no quick settings.
func (c *Core) toggleSaver() {
	on := !c.settings.BatterySaver
	_ = c.setSaver(ui.SettingBatterySaver, map[bool]float64{true: 1, false: 0}[on])
	c.saveSettings()
	switch {
	case !on:
		c.showToast(tr.T("Battery saver off"))
	case c.saverOn():
		c.showToast(tr.T("Battery saver on"))
	default:
		c.showToast(tr.T("Battery saver on, waiting while external power is in"))
	}
}

// saverTimeout is the screen's timeout t with the saver in force: at most
// saverScreenOff, unless ScreenOffEnv asks for longer (an emulator's slow
// renderer).
func (c *Core) saverTimeout(t time.Duration) time.Duration {
	if short := time.Duration(max(saverScreenOff, c.screen.offAfter)) * time.Second; c.saverOn() && t > short {
		return short
	}
	return t
}

// saverDefers: the saver holds the job back.
func (c *Core) saverDefers(j *job) bool { return c.saverOn() && c.deferrable(j) }

// deferrable: the battery saver and a warm phone (thermal.go) hold the job
// back: an app's while the app is not in front, the contacts sync.
func (c *Core) deferrable(j *job) bool {
	if j.App == systemJob {
		return j.ID == accountJob
	}
	return c.fg == nil || c.fg.M.ID != j.App
}

// saverView is settings.get's "saver".
func (c *Core) saverView() map[string]any {
	set := c.settings
	return map[string]any{"on": set.BatterySaver, "in_force": c.saverOn(), "at": set.BatterySaverAt,
		"at_choices": saverAtChoices, "off_at": saverOffAt, "timeout": saverScreenOff}
}
