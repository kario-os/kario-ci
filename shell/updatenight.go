package shell

import (
	"errors"
	"strings"
	"time"

	"github.com/kario-os/kario/ui"
)

// Installing tonight (iOS's Install Tonight): instead of installing an
// offered update now, the user may have it installed at night. The phone
// installs it between nightFrom and nightTo o'clock, only on the charger
// (one the battery charges on: charges), with the screen off, no call, no alarm due within nightAlarmMargin and on
// Wi-Fi that is not metered, all of it looked at again right before the
// install starts; it then restarts into it as a restart chosen for tonight
// does (nightRestart). The install is an automatic one, watched the same
// way, and stops when the charger, the call, the network or the night go
// (nightTo): what it wrote stays, and the next look that night, or the
// next night, goes on from there. The choice is kept in update-auto.json,
// so it outlasts a Shell restart and a reboot; after a reboot the offer is
// fetched again at night. A night that ends with the update neither
// installed nor restarted into is skipped: the user is told why once, when
// the screen next comes on, and the next night tries again until the user
// cancels or installs it. The phone sleeps between looks: the RTC wakes it
// at nightFrom (nextWake), and within the night the maintenance wakes
// bring it back.

// nightLook: how often, at most, the night's conditions are looked at
// while the phone is awake.
const nightLook = time.Minute

// Why a night did not install, beside the conditions' own reasons.
const (
	nightNotCharging  = "not charging"
	nightWeakSource   = weakWhy
	nightScreenOn     = "the screen is on"
	nightAlarm        = "an alarm is due within the hour"
	nightOver         = "the night is over"
	nightNotRestarted = "installed, not restarted into"
	nightRefused      = "the system refused the restart"
	nightNoOffer      = "no update offered"
	nightFailed       = "the install failed"
)

// nightPlan: the user chose to install tonight (when, and the version then
// offered). Installed: the update is installed and waits for the night's
// restart. Why: why the last look that night did not install, and when it
// looked; FailedAt: when the night's install last failed for good (not
// tried again that night). Judged: the end of the last night judged;
// Skipped: why it did not install, and Told: the user heard.
type nightPlan struct {
	Version   string    `json:"version"`
	Chosen    time.Time `json:"chosen"`
	Installed bool      `json:"installed,omitempty"`
	Why       string    `json:"why,omitempty"`
	WhyAt     time.Time `json:"why_at,omitempty"`
	FailedAt  time.Time `json:"failed_at,omitempty"`
	Judged    time.Time `json:"judged,omitempty"`
	Skipped   string    `json:"skipped,omitempty"`
	Told      bool      `json:"told,omitempty"`
}

// inNight: t is between nightFrom and nightTo o'clock in the zone in force.
func (c *Core) inNight(t time.Time) bool {
	h := t.In(c.zone()).Hour()
	return h >= nightFrom && h < nightTo
}

// atHour is hour o'clock on t's day in the zone in force.
func (c *Core) atHour(t time.Time, hour int) time.Time {
	t = t.In(c.zone())
	return time.Date(t.Year(), t.Month(), t.Day(), hour, 0, 0, 0, t.Location())
}

// lastNightEnd is the end (nightTo) of the last night before now.
func (c *Core) lastNightEnd(now time.Time) time.Time {
	end := c.atHour(now, nightTo)
	if end.After(now) {
		end = end.AddDate(0, 0, -1)
	}
	return end
}

// nightWake is when the RTC wakes the phone for the night's install or
// restart: the next nightFrom o'clock, none within the night (the
// maintenance wakes look again) or with nothing chosen for tonight.
func (c *Core) nightWake(now time.Time) time.Time {
	a := &c.update.auto
	if a.Night == nil && !a.Tonight || c.inNight(now) {
		return time.Time{}
	}
	at := c.atHour(now, nightFrom)
	if !at.After(now) {
		at = at.AddDate(0, 0, 1)
	}
	return at
}

// updateTonight: the user's choice to install the offer tonight, or, for
// an update installed already, to restart into it tonight.
func (c *Core) updateTonight(reply func(any, error)) {
	u := &c.update
	u.init()
	if !u.auto.loaded {
		c.loadAutoUpdate()
	}
	st := c.updateStatus()
	switch {
	case !st.Supported:
		reply(nil, errors.New("this device has no A/B system slots"))
		return
	case u.state == "installed":
		c.updateNotifAction("tonight")
	case u.offer == nil:
		reply(nil, errors.New("check for an update first"))
		return
	case u.state == "installing":
		reply(nil, errors.New("an update is being installed"))
		return
	default:
		u.auto.Night = &nightPlan{Version: u.offer.Version, Chosen: c.now()}
		if u.paused == userPause {
			u.paused = ""
			c.keepPause()
		}
		c.saveAutoUpdate()
		c.log.Printf("system update: installing %s tonight", u.offer.Version)
	}
	reply(c.updateStatus(), nil)
}

// updateCancelTonight drops the install (and the restart) chosen for
// tonight; a night install running stops as the user's pause does.
func (c *Core) updateCancelTonight(reply func(any, error)) {
	u := &c.update
	u.init()
	if !u.auto.loaded {
		c.loadAutoUpdate()
	}
	if u.auto.Night == nil && !u.auto.Tonight {
		reply(nil, errors.New("nothing is planned for tonight"))
		return
	}
	u.auto.Night, u.auto.Tonight = nil, false
	c.saveAutoUpdate()
	c.log.Printf("system update: tonight cancelled")
	if u.state == "installing" && u.night && u.retryAt.IsZero() && u.stopping == "" {
		c.stopInstall(userPause)
	} else if u.state == "installing" && u.night && !u.retryAt.IsZero() {
		u.retryAt = time.Time{}
		c.installPaused(userPause)
	}
	reply(c.updateStatus(), nil)
}

// nightTick runs from updateTick, every nightLook at most, while an
// install is chosen for tonight: the update installed (by any way) waits
// for the night's restart, one restarted into (or away from) ends the
// plan, a night over is judged and told, and within the night the
// conditions are looked at.
func (c *Core) nightTick(now time.Time) {
	u := &c.update
	p := u.auto.Night
	if u.auto.nightBusy || ago(now, u.auto.nightAt) < nightLook {
		return
	}
	u.auto.nightAt = now
	switch {
	case p.Installed && c.updateStatus().Pending == "":
		c.log.Printf("system update: the night's update is no longer waiting for a restart")
		u.auto.Night = nil
		c.saveAutoUpdate()
		return
	case !p.Installed && u.state == "installed" && c.updateStatus().Pending != "":
		p.Installed = true
		c.saveAutoUpdate()
	}
	if end := c.lastNightEnd(now); p.Chosen.Before(end) && p.Judged.Before(end) && u.state != "installing" {
		thatNight := !p.WhyAt.Before(end.Add(-(nightTo-nightFrom)*time.Hour)) && p.WhyAt.Before(end)
		why := nightNotRestarted
		switch {
		case p.Installed && p.Why == nightRefused && thatNight:
			why = nightRefused
		case !p.Installed:
			why = nightOver
			if thatNight {
				why = p.Why
			}
		}
		p.Judged, p.Skipped, p.Told = end, why, false
		c.saveAutoUpdate()
		c.autoSays("the night's install was skipped: %s", why)
	}
	if p.Skipped != "" && !p.Told && !c.screen.off {
		p.Told = true
		c.saveAutoUpdate()
		c.tellNight(p.Skipped)
	}
	if p.Installed || !c.inNight(now) || u.state == "installing" || u.state == "installed" || !p.FailedAt.Before(c.atHour(now, nightFrom)) {
		return
	}
	if why := c.nightBlocked(now); why != "" {
		c.nightNote(why)
		return
	}
	u.auto.nightBusy = true
	c.nightNetwork(false)
}

// nightBlocked is what of the night's conditions the shell knows without
// looking at the network or the update server ("" when they hold).
func (c *Core) nightBlocked(now time.Time) string {
	st := c.updateStatus()
	switch {
	case !c.inNight(now):
		return nightOver
	case !c.power().Charging:
		return nightNotCharging
	case !c.charges():
		return nightWeakSource
	case !c.screen.off:
		return nightScreenOn
	case c.anyCall():
		return "in a call"
	case c.alarmWithin(now, nightAlarmMargin):
		return nightAlarm
	case !st.Supported:
		return "this device has no A/B system slots"
	case st.Pending != "" || st.Good != st.Slot:
		// A system on trial would have the update written over the slot
		// it falls back to.
		return "the system running is not yet marked good"
	}
	if free, ok := c.slotsRoom(); !ok {
		return "not enough storage (" + sizeText(free) + " free)"
	}
	return ""
}

// nightNetwork looks at the network (and, once, fetches the offer a reboot
// forgot), then looks at the rest of the conditions again and starts the
// night's install.
func (c *Core) nightNetwork(checked bool) {
	u := &c.update
	c.whenUnmetered(func(why string) {
		if why == "" && u.offer == nil && !checked && u.auto.Night != nil {
			c.updateCheck(func(_ any, err error) {
				if err != nil {
					u.auto.nightBusy = false
					c.nightNote("the check failed: " + err.Error())
					return
				}
				c.nightNetwork(true)
			})
			return
		}
		u.auto.nightBusy = false
		p := u.auto.Night
		if p == nil || u.state == "installing" || u.state == "installed" {
			return
		}
		if why == "" {
			why = c.nightBlocked(c.now())
		}
		if why == "" && u.offer == nil {
			if u.held != "" && releaseVersion.MatchString(SystemVersion) && !versionNewer(p.Version, SystemVersion) {
				c.autoSays("nothing to install tonight: %s already runs", SystemVersion)
				u.auto.Night = nil
				c.saveAutoUpdate()
				return
			}
			why = nightNoOffer
		}
		if why != "" {
			c.nightNote(why)
			return
		}
		c.autoSays("installing %s tonight", u.offer.Version)
		c.startInstall(nil)
		u.night = true
	})
}

// nightNote keeps why the night's look did not install, for the morning.
func (c *Core) nightNote(why string) {
	p := c.update.auto.Night
	if p == nil {
		return
	}
	if why != p.Why {
		c.autoSays("not installing tonight yet: %s", why)
	}
	p.Why, p.WhyAt = why, c.now()
	c.saveAutoUpdate()
}

// nightBlocks: what stops a night install running, beside the call and the
// network: the charger out or too weak, or the night over.
func (c *Core) nightBlocks(now time.Time) string {
	switch {
	case !c.inNight(now):
		return nightOver
	case !c.power().Charging:
		return nightNotCharging
	case !c.charges():
		return nightWeakSource
	}
	return ""
}

// tellNight tells the user, in Settings' name, why last night did not
// install the update; opening it shows System update.
func (c *Core) tellNight(why string) {
	s := c.appByID(healthApp)
	if s == nil {
		return
	}
	title := tr.T("The update was not installed last night")
	if why == nightNotRestarted || why == nightRefused {
		title = tr.T("The phone did not restart into the update last night")
	}
	c.addNotif(s, ui.Notification{ID: ui.NotifSystemUpdate, Title: title, Body: nightText(why)})
}

// nightText is why a night did not install the update, for Settings and
// the morning's notice.
func nightText(why string) string {
	switch {
	case why == nightNotRestarted:
		return tr.T("The update is installed, but the phone was in use or an alarm was due, so it did not restart. It restarts tonight, or restart it now.")
	case why == nightRefused:
		return tr.T("The update is installed, but the system refused to restart the phone during the night. It tries again tonight, or restart it now.")
	case why == nightNotCharging:
		return tr.T("The phone was not on the charger. Leave it charging tonight and the update installs then.")
	case why == nightWeakSource:
		return tr.T("The phone's power source, such as a computer's USB port, was too weak to charge it. Leave it on a charger tonight and the update installs then.")
	case why == nightOver:
		return tr.T("The update did not finish installing during the night; it goes on tonight from where it stopped.")
	case why == nightScreenOn, why == "in a call", why == nightAlarm:
		return tr.T("The phone was in use or an alarm was due; the update installs tonight.")
	case strings.HasPrefix(why, "not enough storage"):
		return tr.T("Storage was full. Free some space and the update installs tonight.")
	case why == "not on Wi-Fi", strings.HasPrefix(why, "on a metered network"):
		return tr.T("The phone was not on Wi-Fi that is not metered; the update installs tonight once it is.")
	}
	return tr.T("The update could not be installed during the night; it tries again tonight.")
}

// nightStatus fills in system.update's answer: the install chosen for
// tonight, when, and why the last night did not.
func (c *Core) nightStatus(s *UpdateStatus) {
	p := c.update.auto.Night
	if p == nil {
		return
	}
	now := c.now()
	from, to := c.atHour(now, nightFrom), c.atHour(now, nightTo)
	s.InstallTonight = true
	s.NightNote = tr.T("Installs tonight between %s and %s, while charging on Wi-Fi that is not metered, then restarts.", c.clockText(from), c.clockText(to))
	if p.Installed {
		s.Tonight = true
		s.NightNote = tr.T("Restarts into the update tonight between %s and %s while the phone is not in use.", c.clockText(from), c.clockText(to))
	}
	if p.Skipped != "" && (!p.Installed || p.Skipped == nightNotRestarted || p.Skipped == nightRefused) {
		s.NightSkipped = nightText(p.Skipped)
	}
}
