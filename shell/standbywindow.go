package shell

import (
	"slices"
	"time"

	"github.com/kario-os/kario/push"
)

// Deep standby's maintenance windows (28-battery.md §13.3), as Android's
// Doze. In deep standby the only periodic wake is the push connection's
// heartbeat, which the radio wakes the phone for anyway: the maintenance
// wake waits for it on every phone (maintenanceWake), and is maintenance
// as before only with no heartbeat to count on (the connection down, none
// heard yet, one overdue). What may wait waits for a window: apps' jobs
// and the contacts and calendar sync (their deadlines wake nothing,
// standbyDefers), so the store's update check and takedown list too (two
// of its jobs), the automatic system update's check and download
// (updateauto.go), the sync's retries (accounts.go), normal-priority data
// pushes (push.go), and the apps' own connections' heartbeats that no
// push heartbeat carried (standbykeep.go). A window opens at the 1st, 2nd
// and 4th periodic wake of a deep standby, then at the periodic wake
// nearest windowEvery after the window before; for windowAwake it keeps
// the phone up, and what waited runs in it as one batch. Where iwd's own
// scans are held, a window opens once iwd has looked for a saved network
// (wifistandby.go), the phone up meanwhile, so the batch finds the Wi-Fi
// it joined. Alarms, timers, scheduled notifications, calls, SMS,
// high-priority pushes and the family checks keep their time.
//
// A periodic wake is a line on pushd's gateway connection (its heartbeat)
// or, with none to count on, a housekeeping maintenance-wakeEarly or more
// after the last periodic wake.

const (
	windowEvery = 2 * time.Hour
	// windowAwake: the window's batch starts within it (the housekeeping
	// runs every offTick), and what it starts keeps the phone up itself
	// (an app woken, a sync).
	windowAwake = awakeAfterWake
	// standbyWhy is why what deep standby holds back waits, in the log.
	standbyWhy = "deep standby, until its maintenance window"
)

// windowBeats: the periodic wakes that open a window before they are
// windowEvery apart.
var windowBeats = []int{1, 2, 4}

type windowState struct {
	// deep: the start of the deep standby counted (standby.since);
	// periodic: its periodic wakes, the last at periodicAt; n: its
	// windows, the last opened at last; opening: window n is due, waiting
	// for Wi-Fi's look.
	deep, periodicAt, last time.Time
	periodic, n            int
	opening                bool
}

// windows is the state of the deep standby the phone is in, started over
// with each.
func (c *Core) windows() *windowState {
	w, st := &c.standby.win, &c.standby
	if !w.deep.Equal(st.since) {
		*w = windowState{deep: st.since, periodicAt: st.since}
	}
	return w
}

func (c *Core) deepStandby() bool { return c.standbyPhase() == standbyDeep }

// inWindow: a maintenance window is open.
func (c *Core) inWindow(now time.Time) bool {
	if !c.deepStandby() {
		return false
	}
	w := c.windows()
	return w.n > 0 && !now.Before(w.last) && now.Sub(w.last) < windowAwake
}

// windowOpening: a maintenance window is due, waiting for Wi-Fi's look.
func (c *Core) windowOpening() bool { return c.deepStandby() && c.windows().opening }

// standbyHolds: deep standby holds back what may wait, now between two
// windows.
func (c *Core) standbyHolds(now time.Time) bool { return c.deepStandby() && !c.inWindow(now) }

// standbyDefers: deep standby holds the job to its windows: every app's
// (the screen is off, none is in front) but those the user exempted
// (standbykeep.go), and the contacts and calendar sync; the family checks
// keep their deadlines.
func (c *Core) standbyDefers(j *job) bool {
	if j.App == systemJob {
		return c.deepStandby() && j.ID == accountJob
	}
	return c.standbyHeld(j.App)
}

// beatToCount is pushd's next heartbeat, if the phone can count on it
// from from: the connection up, a heartbeat heard and not overdue.
func (c *Core) beatToCount(now, from time.Time) (time.Time, bool) {
	beat := c.nextPushWindow()
	return beat, beat.After(now) && beat.Sub(from) <= push.HeartbeatMax
}

// standbyBeat: a line came on pushd's gateway connection, the periodic
// wake of deep standby.
func (c *Core) standbyBeat() {
	if c.deepStandby() {
		c.periodicWake(c.now(), "the push heartbeat")
	}
}

// windowCheck runs with the housekeeping: with no heartbeat to count on,
// the maintenance wake is the periodic one.
func (c *Core) windowCheck() {
	if !c.deepStandby() {
		return
	}
	now, w := c.now(), c.windows()
	if _, ok := c.beatToCount(now, now); !ok && ago(now, w.periodicAt) >= maintenance-wakeEarly {
		c.periodicWake(now, "the maintenance wake")
	}
}

// periodicWake counts a periodic wake of deep standby and opens the
// window due at it.
func (c *Core) periodicWake(now time.Time, why string) {
	w := c.windows()
	since := ago(now, w.periodicAt)
	w.periodic++
	w.periodicAt = now
	if c.inWindow(now) || w.opening {
		return
	}
	if !slices.Contains(windowBeats, w.periodic) && (w.periodic < windowBeats[len(windowBeats)-1] || ago(now, w.last) < windowEvery-since/2) {
		return
	}
	w.n++
	w.opening = true
	c.screenLog("standby: maintenance window %d (%s, periodic wake %d of deep standby)", w.n, why, w.periodic)
	c.wifiWindowLook(w.n, c.windowOpen)
}

// windowOpen opens the window due and runs what waited for it as one
// batch.
func (c *Core) windowOpen() {
	w := c.windows()
	if !c.deepStandby() || !w.opening {
		return
	}
	w.opening, w.last = false, c.now()
	c.keepaliveWindow("the maintenance window")
	c.keepaliveTellClosed("the maintenance window")
	c.runJobs()
	c.checkNormalPush()
}

// windowReport is the dump's standby "windows" in deep standby.
func (c *Core) windowReport() map[string]any {
	w := c.windows()
	out := map[string]any{"periodic_wakes": w.periodic, "windows": w.n, "open": c.inWindow(c.now())}
	if !w.last.IsZero() {
		out["last"] = w.last.Format(time.RFC3339)
	}
	return out
}
