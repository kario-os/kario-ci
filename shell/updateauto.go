package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// Automatic system updates, as Android installs them in the background:
// with Settings › System update › Automatic updates on (a product turns it
// on by default in its profile's settings), the shell checks the update
// server once a day and installs what it offers while the phone is on
// Wi-Fi that is not metered (never mobile data, metered.go), has the
// battery at least autoUpdateBattery percent full or charges (charges: a
// computer's USB port the battery discharges on does not count), and is
// not in a call, under the battery saver (saver.go) nor warm
// (thermal.go); in deep standby it checks and downloads in maintenance
// windows only (standbywindow.go). RAUC, and the
// incremental bundle's applier under it, run at a low CPU and I/O priority
// (rauc.service's drop-in, phone-priority.conf). A notification then offers
// to restart now or tonight: between nightFrom and nightTo o'clock, with
// the screen off, no call and no alarm due within nightAlarmMargin.
//
// When the conditions go away while it installs (a call, the charger out
// or too weak with the battery low, the saver, the heat, a metered network), the install stops: RAUC can
// neither pause nor cancel, so the install fails on purpose, leaving what
// it wrote. An incremental bundle's applier stops at a checkpoint once
// the stop file appears (delta-hook gives it --stop); a full bundle's
// download, which goes through the shell (updateproxy.go), ends as when
// the network goes, and so does the
// download under an applier that does not stop within updateStopGrace.
// The update waits, paused, and goes on once the conditions hold again:
// the incremental bundle resumes at its checkpoint, and the full bundle's
// adaptive install takes the blocks it already wrote from the slot. The
// slot written is never bootable meanwhile: RAUC marks it bad before
// writing and primary only after an install that succeeded, and the hooks
// remove its descriptor before it is written.

const (
	autoUpdateEvery = 24 * time.Hour
	// autoUpdateRetry: after a check that failed or found the phone not
	// meeting the conditions.
	autoUpdateRetry   = time.Hour
	autoUpdateBattery = 50
	nightFrom         = 2
	nightTo           = 5
	nightAlarmMargin  = time.Hour
	updateNotif       = "system-update"
	// While an automatic install runs, the network is looked at this
	// often; a paused one checks its conditions this often.
	autoWatchNetwork = 30 * time.Second
	autoPauseCheck   = time.Minute
	// updateStopGrace: how long an applier asked to stop has before the
	// download ends under it.
	updateStopGrace = 30 * time.Second
	// nightRestartAgain: after the system refused the night's restart,
	// the wait before the next try.
	nightRestartAgain = 15 * time.Minute
)

// autoUpdate is kept in the state directory: the last automatic check that
// came to an end (nothing to install, installed, or failed), whether the
// user chose to restart tonight, and the install chosen for tonight
// (updatenight.go). last is what the last automatic step came to, for the
// log and the selftest; nightAt is when the night's conditions were last
// looked at, nightBusy while a look waits for the network or the server;
// refused is when the system last refused the night's restart.
type autoUpdate struct {
	Checked   time.Time  `json:"checked"`
	Tonight   bool       `json:"tonight,omitempty"`
	Night     *nightPlan `json:"night,omitempty"`
	tried     time.Time
	busy      bool
	loaded    bool
	last      string
	nightAt   time.Time
	nightBusy bool
	refused   time.Time
}

// autoSays records what an automatic step came to.
func (c *Core) autoSays(format string, a ...any) {
	c.update.auto.last = fmt.Sprintf(format, a...)
	c.log.Printf("automatic update: %s", c.update.auto.last)
}

func (c *Core) autoUpdatePath() string {
	return filepath.Join(c.cfg.StateDir, "shell", "update-auto.json")
}

func (c *Core) loadAutoUpdate() {
	a := &c.update.auto
	a.loaded = true
	readState(c.log.Printf, c.autoUpdatePath(), a)
	// Restarted since the user chose tonight: nothing waits for it.
	if a.Tonight && c.updateStatus().Pending == "" {
		a.Tonight = false
		c.saveAutoUpdate()
	}
}

func (c *Core) saveAutoUpdate() {
	raw, _ := json.Marshal(c.update.auto)
	_ = statefile.Write(c.autoUpdatePath(), raw, 0o600)
}

// updateTick runs from the shell's tick: a download retry that is due, the
// conditions of an automatic install running, the install RAUC went on
// with as the shell restarted, the day report once due, the restart of a
// slot on trial that failed its health check, an install or a
// restart chosen for tonight, a paused install that may go on, and the
// daily automatic check.
func (c *Core) updateTick() {
	u := &c.update
	u.init()
	c.retryInstall()
	c.watchInstall()
	if !u.auto.loaded {
		c.loadAutoUpdate()
	}
	now := c.now()
	c.lookTaken(now)
	c.dayReportTick(now)
	c.trialTick(now)
	if u.auto.Night != nil {
		c.nightTick(now)
	}
	if u.auto.Tonight || u.auto.Night != nil && u.auto.Night.Installed {
		c.nightRestart(now)
	}
	if u.paused != "" && (!c.settings.AutoSystemUpdate && u.paused != userPause || u.state != "idle" || u.offer == nil) {
		u.paused = ""
		c.keepPause()
	}
	if !c.settings.AutoSystemUpdate || c.cfg.UpdateURL == "" || u.auto.busy || u.state == "installing" || u.state == "installed" {
		return
	}
	if c.standbyHolds(now) {
		return
	}
	if u.paused != "" {
		c.resumePaused(now)
		return
	}
	if ago(now, u.auto.Checked) < autoUpdateEvery || ago(now, u.auto.tried) < autoUpdateRetry {
		return
	}
	u.auto.tried = now
	// A system still on trial (not yet marked good) would have the update
	// written over the slot it falls back to.
	if st := c.updateStatus(); !st.Supported || st.Pending != "" || st.Good != st.Slot {
		return
	}
	u.auto.busy = true
	c.autoConditions(func(why string) {
		if why != "" {
			u.auto.busy = false
			c.autoSays("not now: %s", why)
			return
		}
		c.updateCheck(func(_ any, err error) {
			u.auto.busy = false
			switch {
			case err != nil:
				c.autoSays("the check failed: %v", err)
			case u.offer == nil:
				u.auto.Checked = c.now()
				c.saveAutoUpdate()
				c.autoSays("nothing to install (%s)", firstNonEmpty(u.held, "none offered"))
			case u.state == "installing" || u.state == "installed":
			default:
				c.autoSays("installing %s", u.offer.Version)
				c.startInstall(nil)
			}
		})
	})
}

// autoConditions says why the phone should not install an update in the
// background now ("" when it may). Storage only keeps one from starting:
// an install under way needs little more of it.
func (c *Core) autoConditions(then func(why string)) {
	if why := c.autoBlocked(); why != "" {
		then(why)
		return
	}
	if free, ok := c.slotsRoom(); !ok {
		then(fmt.Sprintf("not enough storage (%s free)", sizeText(free)))
		return
	}
	c.whenUnmetered(then)
}

// autoBlocked is what of the conditions the shell knows without looking at
// the network: a call, the battery, the battery saver, the heat; for the
// night's install the charger and the night (nightBlocks).
func (c *Core) autoBlocked() string {
	pw := c.power()
	switch {
	case c.anyCall():
		return "in a call"
	case c.update.night && c.update.state == "installing":
		return c.nightBlocks(c.now())
	case !pw.Unknown && !pw.Charging && pw.Level < autoUpdateBattery:
		return fmt.Sprintf("the battery is at %d%% and not charging", pw.Level)
	case !pw.Unknown && !c.charges() && pw.Level < autoUpdateBattery:
		return fmt.Sprintf("the battery is at %d%% and %s", pw.Level, weakWhy)
	case c.saverOn():
		return saverWhy
	case c.thermalWarm():
		return c.thermalHeld()
	}
	return ""
}

// watchInstall stops an automatic install whose conditions went away:
// a call or the battery at once, the network as often as it is looked at.
// An applier asked to stop (the user's install too) that has not within
// updateStopGrace has the download end under it.
func (c *Core) watchInstall() {
	u := &c.update
	if u.state != "installing" || !u.retryAt.IsZero() {
		return
	}
	now := c.now()
	if u.stopping != "" {
		if !u.streamCut && now.Sub(u.stopAt) >= updateStopGrace {
			u.streamCut = true
			c.cutStream()
		}
		return
	}
	if !u.automatic {
		return
	}
	if why := c.autoBlocked(); why != "" {
		c.stopInstall(why)
		return
	}
	if u.watching || ago(now, u.watchAt) < autoWatchNetwork {
		return
	}
	u.watchAt, u.watching = now, true
	c.whenUnmetered(func(why string) {
		u.watching = false
		if why != "" && u.state == "installing" && u.automatic && u.retryAt.IsZero() && u.stopping == "" {
			c.stopInstall(why)
		}
	})
}

// stopInstall makes the install running fail where it can go on from: an
// incremental bundle's applier stops at a checkpoint, a full bundle's
// download ends.
func (c *Core) stopInstall(why string) {
	u := &c.update
	u.stopping, u.stopAt = why, c.now()
	c.autoSays("stopping: %s", why)
	if len(u.plan) > 1 {
		err := os.WriteFile(u.stopFile, nil, 0o644)
		if err == nil {
			return
		}
		c.log.Printf("system update: %v", err)
	}
	u.streamCut = true
	c.cutStream()
}

// installPaused: the install stopped on purpose waits, paused, with the
// offer kept, through a restart too (pausedInstall); the user's request to
// install is answered.
func (c *Core) installPaused(why string) {
	u := &c.update
	u.state, u.plan, u.paused, u.pausedAt = "idle", nil, why, c.now()
	if u.night && why != userPause {
		// The night's next look goes on with it, not the automatic one.
		u.paused = ""
		c.nightNote(why)
	}
	c.noteInstalling(false)
	c.keepPause()
	if u.reply != nil {
		c.log.Printf("system update: paused (%s)", why)
		u.reply(c.updateStatus(), nil)
		u.reply = nil
	} else {
		c.autoSays("paused (%s)", why)
	}
	c.postFrame()
}

// cutStream ends the download of the install running: what it downloads
// through the shell (installProxy).
func (c *Core) cutStream() {
	u := &c.update
	switch {
	case u.cutStream != nil:
		if err := u.cutStream(); err != nil {
			c.log.Printf("system update: ending the download: %v", err)
		}
	case u.proxy != nil:
		u.proxy.stop()
	default:
		c.log.Printf("system update: ending the download: it does not go through the shell")
	}
}

// resumePaused goes on with an automatic install that stopped, once the
// conditions hold again; never with one the user paused.
func (c *Core) resumePaused(now time.Time) {
	u := &c.update
	if u.paused == userPause || ago(now, u.pausedAt) < autoPauseCheck {
		return
	}
	u.pausedAt, u.auto.busy = now, true
	c.autoConditions(func(why string) {
		u.auto.busy = false
		switch {
		case u.paused == "" || u.state != "idle" || u.offer == nil:
		case why != "":
			u.paused = why
		default:
			c.autoSays("going on with %s", u.offer.Version)
			c.startInstall(nil)
		}
	})
}

// pauseText is why a paused install waits, for Settings.
func pauseText(why string) string {
	switch {
	case why == "":
		return ""
	case why == userPause:
		return tr.T("Paused. Resume to go on from where it stopped.")
	case why == "in a call":
		return tr.T("The automatic update is paused during the call; it goes on afterwards")
	case strings.HasPrefix(why, "the battery") && strings.HasSuffix(why, weakWhy):
		var level int
		_, _ = fmt.Sscanf(why, "the battery is at %d%%", &level)
		return tr.T("The automatic update is paused: the battery is at %d%% and the power source, such as a computer's USB port, is too weak to charge the phone; it goes on once the phone is on a charger", level)
	case strings.HasPrefix(why, "the battery"):
		return tr.T("The automatic update is paused: the battery is low; it goes on once the phone charges")
	case why == saverWhy:
		return tr.T("The automatic update is paused while battery saver is on; it goes on once it is off or the phone charges")
	case strings.HasPrefix(why, thermalWhy):
		return tr.T("The automatic update is paused while the phone is warm; it goes on once it cools down")
	case strings.HasPrefix(why, "not enough storage"):
		return tr.T("The automatic update is paused: storage is full; it goes on once space is freed")
	}
	return tr.T("The automatic update is paused until the phone is on Wi-Fi that is not metered")
}

// whenUnmetered tells then why the network the phone is on is not one to
// download an update on ("" it is: unmetered Wi-Fi), looking off the loop.
func (c *Core) whenUnmetered(then func(why string)) {
	if f := c.update.unmetered; f != nil {
		f(func(ok bool) {
			then(map[bool]string{false: "not on Wi-Fi"}[ok])
		})
		return
	}
	c.lookNetwork(func(n netNow) { then(unmeteredWhy(n)) })
}

// autoInstalled: an automatic install is done; the user picks the restart.
func (c *Core) autoInstalled() {
	u := &c.update
	u.auto.Checked = c.now()
	if p := u.auto.Night; u.night && p != nil {
		// Nothing to say at night: the restart follows (nightRestart).
		p.Installed = true
		c.saveAutoUpdate()
		c.autoSays("installed %s tonight", u.version)
		return
	}
	c.saveAutoUpdate()
	c.autoSays("installed %s", u.version)
	c.installedNotice()
}

// installedNotice offers the restart into the update installed, now or
// tonight, in the system's name.
func (c *Core) installedNotice() {
	if c.sys == nil {
		return
	}
	c.addNotif(c.sys, ui.Notification{ID: updateNotif, Title: tr.T("System update installed"),
		Body:    tr.T("%s is ready. Restart now, or tonight while the phone is not in use.", c.update.version),
		Actions: []ui.Action{{ID: "restart", Label: tr.T("Restart now"), Key: "r"}, {ID: "tonight", Label: tr.T("Tonight"), Key: "t"}}})
}

// autoFailed: an automatic install failed for good; tomorrow's check tries
// again.
func (c *Core) autoFailed() {
	u := &c.update
	u.auto.Checked = c.now()
	if p := u.auto.Night; u.night && p != nil {
		p.FailedAt = c.now()
		c.nightNote(nightFailed)
	}
	c.saveAutoUpdate()
	c.autoSays("failed: %s", u.err)
}

// updateNotifAction is the user's answer to the installed update's
// notification.
func (c *Core) updateNotifAction(action string) {
	switch action {
	case "restart":
		if c.updateStatus().Pending != "" {
			c.restartIntoUpdate("from its notification", func(err error) {
				if err != nil {
					c.showToast(err.Error())
				}
			})
		}
	case "tonight":
		c.update.auto.Tonight = true
		c.saveAutoUpdate()
		c.log.Printf("system update: restarting tonight")
		c.showToast(tr.T("The phone restarts tonight while not in use"))
	}
}

// nightRestart restarts into the slot installed, once it is night and
// nobody is using the phone. A restart the system refused keeps the
// choice: the next try is nightRestartAgain later, and when the night
// chosen to install in ends without the restart, the morning's notice
// says the system refused it.
func (c *Core) nightRestart(now time.Time) {
	a := &c.update.auto
	if !c.inNight(now) || !c.screen.off || c.anyCall() || c.alarmWithin(now, nightAlarmMargin) || ago(now, a.refused) < nightRestartAgain {
		return
	}
	tonight, plan := a.Tonight, a.Night
	a.Tonight = false
	if p := a.Night; p != nil && p.Installed {
		a.Night = nil
	}
	c.saveAutoUpdate()
	if c.updateStatus().Pending == "" {
		return
	}
	c.autoSays("restarting into the update: it is night and the phone is not in use")
	c.restartIntoUpdate("tonight, the phone not in use", func(err error) {
		if err == nil {
			return
		}
		a.refused, a.Tonight = c.now(), a.Tonight || tonight
		if a.Night == nil {
			a.Night = plan
		}
		if p := a.Night; p != nil && p == plan && p.Installed {
			p.Why, p.WhyAt = nightRefused, a.refused
		}
		c.saveAutoUpdate()
		c.autoSays("the system refused the restart; trying again in %s", nightRestartAgain)
	})
}

// alarmWithin: an alarm rings within d of now.
func (c *Core) alarmWithin(now time.Time, d time.Duration) bool {
	if c.alarms == nil {
		return false
	}
	for _, e := range c.alarms.list {
		if !e.Next.IsZero() && !e.Next.Before(now) && e.Next.Sub(now) < d {
			return true
		}
	}
	return false
}
