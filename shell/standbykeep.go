package shell

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/ui"
)

// Deep standby and the apps' own connections (28-battery.md §13.3, step 3;
// 21-push.md §8.2). In deep standby the system never wakes for one app's
// heartbeat alone (keepaliveTick, keepaliveNextWake): from half its
// interval on, a heartbeat rides the wakes that bring the radio up anyway
// (the push heartbeat, a push, data on a connection) and the maintenance
// windows (periodicWake), so it comes about as often as the push
// heartbeat. A connection the server closed between two windows is let go
// at once, but its app, frozen, is told (ui.KeepaliveClosed) only at the
// next window or when deep standby ends, and not at all should it connect
// again or end first: a server or a NAT that drops idle connections would
// have the app reconnect at each close. Who waits for that is in
// keepalive.json ("closed", with the app's pid), for a Shell that
// restarts.
//
// An app the user exempts ("Not held back in standby", settings.set
// app_standby_exempt) keeps light standby's rules in deep standby: its
// heartbeats wake the phone within keepaliveOwnPerHour, its jobs keep
// their deadlines (standbyDefers) and its background location goes on
// where it is allowed all the time (locHeld). The battery saver still
// holds it back. Settings › Battery › Standby lists the apps deep standby
// holds back, with what not holding each back costs (standbyApps).

// standbyExempt: the user exempted the app from deep standby's holds.
func (c *Core) standbyExempt(id string) bool { return c.settings.StandbyExempt[id] }

// standbyHeld: deep standby holds the app back.
func (c *Core) standbyHeld(id string) bool { return c.deepStandby() && !c.standbyExempt(id) }

// standbySetting is settings.set app_standby_exempt.
func (c *Core) standbySetting(args ui.SettingArgs) (bool, error) {
	if args.Key != ui.SettingAppStandbyExempt {
		return false, nil
	}
	a := c.appByID(args.Text)
	if a == nil {
		return true, fmt.Errorf("%s: %q is no app", args.Key, args.Text)
	}
	on := args.Value != 0
	if on == c.standbyExempt(a.M.ID) {
		return true, nil
	}
	was := c.settings.clone()
	c.settings.StandbyExempt = setFlag(c.settings.StandbyExempt, a.M.ID, on)
	if err := c.keepSettings(was); err != nil {
		return true, err
	}
	c.log.Printf("standby: %s %s", a.M.ID, map[bool]string{true: "not held back in deep standby", false: "held back in deep standby"}[on])
	c.locHeldChanged()
	c.keepaliveTellClosed("not held back in standby")
	return true, nil
}

// standbyForget drops an uninstalled app's exemption.
func (c *Core) standbyForget(id string) {
	if !c.standbyExempt(id) {
		return
	}
	c.settings.StandbyExempt = setFlag(c.settings.StandbyExempt, id, false)
	c.saveSettings()
}

// standbyExemptApps are the exempt apps, sorted (the dump).
func (c *Core) standbyExemptApps() []string {
	return slices.Sorted(maps.Keys(c.settings.StandbyExempt))
}

// standbyApp is a row of Settings › Battery › Standby (settings.get's
// "standby_apps"): an app deep standby holds back, or one the user
// exempted. Own: it has an own connection (EverySec its heartbeat while
// open); Jobs: its background jobs; Location: allowed it all the time.
// MAhDay: the charge a day of the wakes it makes on its own in deep
// standby when not held back (standbyWakes, push.LTEWake each).
type standbyApp struct {
	App      string  `json:"app"`
	Name     string  `json:"name"`
	Exempt   bool    `json:"exempt"`
	Own      bool    `json:"own,omitempty"`
	EverySec int     `json:"every_s,omitempty"`
	Jobs     int     `json:"jobs,omitempty"`
	Location bool    `json:"location,omitempty"`
	MAhDay   float64 `json:"mah_day"`
}

// standbyApps are the apps with an own connection, background jobs or
// the location all the time, and those exempted, the costliest first.
func (c *Core) standbyApps() []standbyApp {
	beat := cmp.Or(c.keep.pushEvery, push.HeartbeatMax)
	out := []standbyApp{}
	for _, a := range c.apps {
		id := a.M.ID
		x := standbyApp{App: id, Name: firstNonEmpty(a.M.Name, id), Exempt: c.standbyExempt(id), Own: c.KeepaliveUse(id) != nil, Location: c.locAllTime(a, id)}
		var every time.Duration
		if k := c.keep.conns[id]; k != nil {
			every = k.beat.Every
			x.EverySec = int(every / time.Second)
		}
		var jobs []time.Duration
		for _, j := range c.jobs {
			if j.App != id {
				continue
			}
			x.Jobs++
			if !j.Charging {
				jobs = append(jobs, j.every())
			}
		}
		if !x.Exempt && !x.Own && x.Jobs == 0 && !x.Location {
			continue
		}
		x.MAhDay = math.Round(standbyWakes(every, beat, jobs)*push.LTEWake.MAh()*10) / 10
		out = append(out, x)
	}
	slices.SortFunc(out, func(x, y standbyApp) int {
		return cmp.Or(cmp.Compare(y.MAhDay, x.MAhDay), strings.Compare(x.Name, y.Name), strings.Compare(x.App, y.App))
	})
	return out
}

// standbyWakes is how many wakes a day an app not held back makes on its
// own in deep standby (28-battery.md §13.3), on the high side: its own
// connection's heartbeat every every (0: none) beyond the push heartbeat
// beat, as §8 counts two schedules sharing their wakes (the more frequent
// of the two), at most keepaliveOwnPerHour an hour; and each of its jobs
// that may run on battery once a period and a deadline's flex, as nothing
// but a window or a push brings one forward.
func standbyWakes(every, beat time.Duration, jobs []time.Duration) float64 {
	n := 0.0
	if every > 0 && every < beat {
		n += max(0, min(push.WakesPerDay(every), 24*keepaliveOwnPerHour)-push.WakesPerDay(beat))
	}
	for _, e := range jobs {
		n += push.WakesPerDay(e + min(e/2, maxJobFlex))
	}
	return n
}

// keepaliveClosedLater: the server closed the app's connection while deep
// standby holds the app; it is told once it no longer does.
func (c *Core) keepaliveClosedLater(id string, pid int) {
	if c.keep.closed == nil {
		c.keep.closed = map[string]int{}
	}
	c.keep.closed[id] = pid
	c.keepaliveSave()
	c.log.Printf("keepalive: %s is told at the next maintenance window (deep standby)", id)
}

// keepaliveTellClosed tells the apps whose server closed their connection
// while deep standby held them, those it holds no longer (why); an app
// that ended since is not told.
func (c *Core) keepaliveTellClosed(why string) {
	now, changed := c.now(), false
	for id, pid := range c.keep.closed {
		if c.standbyHolds(now) && !c.standbyExempt(id) {
			continue
		}
		delete(c.keep.closed, id)
		changed = true
		a := c.appByID(id)
		if a == nil || !a.running || keepPid(a) != pid {
			continue
		}
		c.log.Printf("keepalive: told %s its server closed the connection (%s)", id, why)
		c.keepaliveWake(a, ui.KeepaliveClosed, keepaliveDataWake)
	}
	if changed {
		c.keepaliveSave()
	}
}

// keepPid is the app's process as its own connection records it (0: none).
func keepPid(a *App) int {
	if a.proc == nil {
		return 0
	}
	return a.proc.Pid
}
