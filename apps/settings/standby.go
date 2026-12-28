package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Settings › Battery › Standby (28-battery.md §13.3): last night as the
// power log measured it (settings.get's "standby_budget", battery.go),
// the apps deep standby holds back that the user may exempt ("Not held
// back in standby", settings.set app_standby_exempt), each with the
// charge a day not holding it back costs (shell/standbykeep.go), and what
// deep standby holds back.

// standbyAppsInfo is settings.get's "standby_apps": the apps with an own
// connection, background jobs or the location all the time, and those
// exempted, the costliest first.
type standbyAppsInfo struct {
	StandbyApps []standbyApp `json:"standby_apps"`
}

type standbyApp struct {
	App    string `json:"app"`
	Name   string `json:"name"`
	Exempt bool   `json:"exempt"`
	// Own: an own connection, EverySec its heartbeat while open.
	Own      bool `json:"own"`
	EverySec int  `json:"every_s"`
	Jobs     int  `json:"jobs"`
	Location bool `json:"location"`
	// MAhDay: the charge a day of its own wakes in deep standby when not
	// held back.
	MAhDay float64 `json:"mah_day"`
}

// everyLabel is a heartbeat's interval in seconds.
func everyLabel(s int) string {
	if s >= 60 && s%60 == 0 {
		return lockLabel(s)
	}
	return tr.T("%d s", s)
}

// standbyItem is the Battery page's row for the Standby page.
func (p *app) standbyItem() ui.Node {
	n := ui.Node{Kind: ui.KindItem, ID: "standbypage", Title: tr.T("Standby"), Subtitle: tr.T("What deep standby holds back, and the apps it does not"),
		Actions: []ui.Action{sdk.Open(tr.T("Open"))}}
	if s := p.s.Standby; s != nil {
		n.Subtitle = tr.T("Last night: asleep %.1f%% of the time, %.1f wakes an hour", s.AsleepPct, s.WakesHour)
	}
	if k := len(slices.DeleteFunc(slices.Clone(p.s.StandbyApps), func(x standbyApp) bool { return !x.Exempt })); k > 0 {
		n.Trailing = tr.T("%d not held back", k)
	}
	return n
}

func (p *app) standbyScreen() ui.Screen {
	s := ui.Screen{ID: "standbypage", Title: tr.T("Standby")}
	s.Body = append(s.Body, sdk.Section(tr.T("Last night")))
	if n := p.s.Standby; n != nil {
		row := func(id, title, value string) ui.Node {
			return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Trailing: value}
		}
		asleep := row("night:asleep", tr.T("Asleep"), fmt.Sprintf("%.1f%%", n.AsleepPct))
		asleep.Subtitle = tr.T("Of %s on battery with the screen off, %s to %s", cpuLabel(int64(n.Hours*3600*1000)),
			n.From.Local().Format("15:04"), n.Until.Local().Format("15:04"))
		charge := row("night:charge", tr.T("Charge an hour"), tr.T("%.1f mAh", n.MA))
		if n.BudgetMA > 0 {
			charge.Subtitle = tr.T("This phone is made for %.1f mAh an hour or less", n.BudgetMA)
		}
		s.Body = append(s.Body, asleep, row("night:wakes", tr.T("Wakes an hour"), fmt.Sprintf("%.1f", n.WakesHour)), charge)
	} else {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Not measured yet: the phone measures a night of 3 hours or more on battery with the screen off")))
	}
	s.Body = append(s.Body, sdk.Section(tr.T("Not held back in standby")))
	for _, x := range p.s.StandbyApps {
		// The charge first: a narrow screen cuts the line's end.
		has := []string{tr.T("Not held back: no wakes of its own")}
		if x.MAhDay > 0 {
			has[0] = tr.T("Not held back: about %.1f mAh a day", x.MAhDay)
		}
		switch {
		case x.Own && x.EverySec > 0:
			has = append(has, tr.T("Own connection, a heartbeat every %s", everyLabel(x.EverySec)))
		case x.Own:
			has = append(has, tr.T("Own connection"))
		}
		if x.Jobs > 0 {
			has = append(has, tr.T("Background jobs: %d", x.Jobs))
		}
		if x.Location {
			has = append(has, tr.T("Location all the time"))
		}
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "sx:" + x.App, Title: x.Name, Subtitle: strings.Join(has, " · "),
			Role: ui.RoleSwitch, Checked: x.Exempt, Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}})
	}
	if len(p.s.StandbyApps) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No app has an own connection, background jobs or the location all the time")))
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Not held back, an app's heartbeats and jobs wake the phone on their own in deep standby, as just after the screen goes off, and it keeps the location where allowed all the time; the battery saver still holds it back. The charge is an estimate of those wakes, on the high side; the location receiver's own draw, tens of mA while it is on, comes on top")),
		sdk.Section(tr.T("Deep standby")),
		sdk.Styled(ui.StyleDim, tr.T("After 30 minutes with the screen off and the phone still (60 minutes where it cannot tell), off external power: apps' background jobs and heartbeats, data pushes that can wait, update checks and the contacts and calendar sync wait for a maintenance window, about every 2 hours; background apps get no location and Wi-Fi looks for a saved network only in those windows, once in each. Calls, messages, urgent pushes and alarms still come at once")))
	return s
}

// standbyAction handles the Battery page's row and the Standby page;
// false for the rest.
func (p *app) standbyAction(e sdk.ActionEvent) bool {
	switch {
	case e.Screen == "battery" && e.Node == "standbypage":
		p.push(p.standbyScreen())
	case e.Screen == "standbypage" && e.Action == "toggle" && strings.HasPrefix(e.Node, "sx:"):
		i := slices.IndexFunc(p.s.StandbyApps, func(x standbyApp) bool { return "sx:"+x.App == e.Node })
		if i < 0 {
			return true
		}
		// Kept at once, as the other switches are.
		x := &p.s.StandbyApps[i]
		x.Exempt = !x.Exempt
		p.a.Update(p.standbyScreen())
		p.setApp(ui.SettingAppStandbyExempt, x.App, map[bool]float64{true: 1, false: 0}[x.Exempt])
	default:
		return false
	}
	return true
}
