package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/apps/settings/guide"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// The Battery page: the charge, the battery saver (shell/saver.go), the
// row of the Standby page (standby.go), the CPU each app used over the
// last day, background first (the Shell counts it: shell/cpustats.go),
// and what the apps' own connections woke the phone for
// (shell/keepalive.go).

// longScreenOff: screen timeouts from this many seconds on are said to
// cost battery.
const longScreenOff = 600

// batteryInfo is settings.get's "battery"; Unknown: the battery has not
// answered since the Shell started (shell/power.go), Level says nothing.
type batteryInfo struct {
	Level     int  `json:"level"`
	Charging  bool `json:"charging"`
	Simulated bool `json:"simulated"`
	Unknown   bool `json:"unknown"`
}

// saverInfo is settings.get's "saver"; AtChoices is empty from a Shell
// without the battery saver.
type saverInfo struct {
	Saver struct {
		On        bool  `json:"on"`
		InForce   bool  `json:"in_force"`
		At        int   `json:"at"`
		AtChoices []int `json:"at_choices"`
		OffAt     int   `json:"off_at"`
		ScreenOff int   `json:"timeout"`
	} `json:"saver"`
}

// standbyInfo is settings.get's "standby_budget" (shell/standbybudget.go):
// the last night on battery with the screen off, From to Until, against
// what the SKU's battery is made to last (28-battery.md §13.4); absent
// where the SKU names no battery or no night of 3 hours was measured.
type standbyInfo struct {
	Standby *struct {
		Hours       float64   `json:"hours"`
		From        time.Time `json:"from"`
		Until       time.Time `json:"until"`
		MA          float64   `json:"ma"`
		BudgetMA    float64   `json:"budget_ma"`
		UseDays     float64   `json:"use_days"`
		StandbyDays float64   `json:"standby_days"`
		AsleepPct   float64   `json:"asleep_pct"`
		WakesHour   float64   `json:"wakes_hour"`
		// Over: far above the budget; Causes then what the Shell can
		// tell: "heartbeat" (HeartbeatMin), "awake" (AsleepPct).
		Over         bool     `json:"over"`
		Causes       []string `json:"causes"`
		HeartbeatMin int      `json:"heartbeat_min"`
	} `json:"standby_budget"`
	// Today is settings.get's "battery_today" (shell/batterytoday.go):
	// the day since midnight by the power log, minutes by guide's
	// BatteryStates; absent without a power log.
	Today *struct {
		Until   time.Time      `json:"until"`
		Minutes map[string]int `json:"minutes"`
		Charger []struct {
			At  time.Time `json:"at"`
			In  bool      `json:"in"`
			Pct int       `json:"pct"`
		} `json:"charger"`
	} `json:"battery_today"`
}

// todayRow leads to Battery › Today: the time with the screen on and the
// time asleep so far.
func (p *app) todayRow() []ui.Node {
	t := p.s.Today
	if t == nil {
		return nil
	}
	minutes := func(m int) string { return durLabel(int64(m) * 60000) }
	return []ui.Node{{Kind: ui.KindItem, ID: "today", Title: tr.T("Today"), Actions: []ui.Action{sdk.Open(tr.T("Open"))},
		Subtitle: tr.T("Screen on %s · asleep %s", minutes(t.Minutes[guide.ScreenOn]), minutes(t.Minutes[guide.Asleep]))}}
}

// todayScreen is how the day went: a pie of the minutes in each state, a
// row to each with what it means, and the charger's comings and goings
// on a timeline. Nothing on it takes the focus, so it scrolls and pans.
func (p *app) todayScreen() ui.Screen {
	s := ui.Screen{ID: "battoday", Title: tr.T("Battery today")}
	t := p.s.Today
	if t == nil {
		return s
	}
	s.Body = append(s.Body, ui.Node{Kind: ui.KindDoc, Text: guide.BatteryPie(t.Minutes)})
	for _, st := range guide.BatteryStates {
		short, long := guide.BatteryLabel(st)
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "t:" + st, Title: short, Subtitle: long, Trailing: durLabel(int64(t.Minutes[st]) * 60000)})
	}
	var plugs []guide.Plug
	for _, c := range t.Charger {
		plugs = append(plugs, guide.Plug{At: c.At.In(sdk.Zone()), In: c.In, Pct: c.Pct})
	}
	if tl := guide.ChargerTimeline(plugs); tl != "" {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindDoc, Text: tl})
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Since midnight, until %s, from the power log. Plug counts all the time on the charger, whatever the screen did.",
		t.Until.In(sdk.Zone()).Format("15:04"))))
	return s
}

// daysLabel is a number of days at this rate, rounded.
func daysLabel(d float64) string {
	if d < 1 {
		return tr.T("less than a day")
	}
	return tr.T("about %d days", int(math.Round(d)))
}

// standbyRows: "At this rate about N days" of light use from the last
// night, and when it drew far more than the budget, why: the causes the
// Shell saw and the apps whose own connections woke the phone (the
// page's own list below).
func (p *app) standbyRows() []ui.Node {
	n := p.s.Standby
	if n == nil {
		return nil
	}
	rows := []ui.Node{{Kind: ui.KindItem, ID: "standby", Title: tr.T("At this rate: %s", daysLabel(n.UseDays)), Trailing: tr.T("%.1f mA", n.MA),
		Subtitle: tr.T("Light use; with only standby %s. Last night: %s on battery with the screen off, until %s", daysLabel(n.StandbyDays),
			cpuLabel(int64(n.Hours*3600*1000)), n.Until.Local().Format("15:04"))}}
	if !n.Over {
		return rows
	}
	why := []string{tr.T("More than this phone is made for: %.1f mA or less in standby", n.BudgetMA)}
	for _, c := range n.Causes {
		switch c {
		case "heartbeat":
			why = append(why, tr.T("The mobile network drops quiet connections after a few minutes, so the push connection's heartbeat wakes the phone every %d min", n.HeartbeatMin))
		case "awake":
			why = append(why, tr.T("The phone slept only %.1f%% of the time with the screen off: something kept it awake", n.AsleepPct))
		}
	}
	for _, e := range p.s.Energy {
		if k := e.Keepalive; k != nil && k.Own > 0 {
			why = append(why, tr.T("%s woke the phone %d times for its own connection", e.Name, k.Own))
		}
	}
	if len(why) == 1 {
		why = append(why, tr.T("No cause the phone can see: the mobile network's paging or the hardware may draw more"))
	}
	for _, w := range why {
		rows = append(rows, sdk.Styled(ui.StyleDim, w))
	}
	return rows
}

func (p *app) batterySummary() string {
	switch {
	case p.s.Battery.Unknown:
		return tr.T("Unknown")
	case p.s.Battery.Charging:
		return tr.T("%d%% · charging", p.s.Battery.Level)
	case p.s.Saver.InForce:
		return tr.T("%d%% · battery saver", p.s.Battery.Level)
	}
	return fmt.Sprintf("%d%%", p.s.Battery.Level)
}

// saverAtLabel is a level the battery saver turns on by itself at, 0 for
// never.
func saverAtLabel(at int) string {
	if at == 0 {
		return tr.T("Never")
	}
	return fmt.Sprintf("%d%%", at)
}

// saverRows are the battery saver's switch and the level it turns on by
// itself at, chosen from the row's menu.
func (p *app) saverRows() []ui.Node {
	v := p.s.Saver
	if len(v.AtChoices) == 0 {
		return nil
	}
	sub := tr.T("Less motion, a lower refresh rate, the screen off after %d s; held back: apps' background jobs and location, automatic updates, thumbnails made ahead", v.ScreenOff)
	switch {
	case v.InForce:
		sub = tr.T("On: less motion, a lower refresh rate, the screen off after %d s; held back: apps' background jobs and location, automatic updates, thumbnails made ahead", v.ScreenOff)
	case v.On:
		sub = tr.T("On, waiting while external power is in")
	}
	rows := []ui.Node{sdk.Section(tr.T("Battery saver")),
		{Kind: ui.KindItem, ID: ui.SettingBatterySaver, Title: tr.T("Battery saver"), Subtitle: sub, Role: ui.RoleSwitch, Checked: v.On,
			Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}}}
	at := ui.Node{Kind: ui.KindItem, ID: ui.SettingBatterySaverAt, Title: tr.T("Turn on at"), Trailing: saverAtLabel(v.At),
		Subtitle: tr.T("When the battery falls to this level off external power"),
		Actions:  sdk.Choices("at:", v.At, append(slices.Clone(v.AtChoices), 0), saverAtLabel)}
	return append(rows, at, sdk.Styled(ui.StyleDim, tr.T("While it is on, the status bar's battery changes colour. It waits while the battery charges, and turns off by itself once charging reaches %d%%. Your own settings stay as they are and are back when it ends", v.OffAt)))
}

func (p *app) batteryItem() ui.Node {
	return ui.Node{Kind: ui.KindItem, ID: "battery", Title: tr.T("Battery"), Subtitle: p.batterySummary(), Actions: []ui.Action{sdk.Open(tr.T("Open"))}}
}

// cpuLabel is a CPU time for people: seconds, minutes, hours.
func cpuLabel(ms int64) string {
	s := ms / 1000
	switch {
	case s < 1:
		return tr.T("under 1 s")
	case s < 60:
		return tr.T("%d s", s)
	case s < 3600:
		return tr.T("%d min %d s", s/60, s%60)
	}
	return tr.T("%d h %d min", s/3600, s%3600/60)
}

func (p *app) batteryScreen() ui.Screen {
	s := ui.Screen{ID: "battery", Title: tr.T("Battery"), Actions: []ui.Action{{ID: "refresh", Label: tr.T("Refresh"), Key: "r"}}}
	s.Body = append(s.Body, ui.Node{Kind: ui.KindText, Style: ui.StyleTitle, Text: p.batterySummary()})
	if p.s.Battery.Simulated {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("This machine has no battery: the level is simulated")))
	}
	s.Body = append(s.Body, p.todayRow()...)
	s.Body = append(s.Body, p.standbyRows()...)
	if t := screenOff(p.s.Settings.ScreenOff); t >= longScreenOff {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("The screen goes off only after %s without a key, and it draws the most: a shorter time in Keypad lock lasts longer", lockLabel(t))))
	}
	if d := p.s.Developer; d.StayAwakeHolds || d.USBAwakeHolds {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("A developer option keeps the phone awake now, which uses more battery")))
	}
	s.Body = append(s.Body, p.saverRows()...)
	s.Body = append(s.Body, p.standbyItem())
	s.Body = append(s.Body, ui.Node{Kind: ui.KindSection, Text: tr.T("CPU by app, last 24 hours")})
	cpu, keep := 0, []ui.EnergyEntry{}
	for _, e := range p.s.Energy {
		if e.Keepalive != nil {
			keep = append(keep, e)
		}
		if e.Keepalive != nil && e.BackgroundMS+e.ForegroundMS < 100 {
			continue
		}
		cpu++
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "e:" + e.App, Title: e.Name, Trailing: cpuLabel(e.BackgroundMS),
			Subtitle: tr.T("Background %s · foreground %s", cpuLabel(e.BackgroundMS), cpuLabel(e.ForegroundMS))})
	}
	if cpu == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No app has used the CPU yet")))
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Counted every 30 seconds. An app that is not in a call and not playing sound but uses more than 5 percent of a core in the background over 10 minutes gets a notification, and you can stop it from there")))
	if len(keep) > 0 {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindSection, Text: tr.T("Own connections, last 24 hours")})
		for _, e := range keep {
			k := e.Keepalive
			s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "k:" + e.App, Title: e.Name, Trailing: tr.T("about %.1f mAh", k.MAh),
				Subtitle: tr.T("Woke the phone %d times · %d heartbeats rode other wakes · woken %d times for data", k.Own, k.Shared, k.Data)})
		}
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("These apps keep a connection of their own while frozen. Their heartbeats go out when the phone wakes anyway; it wakes for an app alone at most 6 times an hour. The charge is an estimate of those wakes")))
	}
	return s
}

func (p *app) batteryAction(e sdk.ActionEvent) bool {
	if p.standbyAction(e) {
		return true
	}
	switch {
	case onMenu(e.Screen) && e.Node == "battery":
		p.push(p.batteryScreen())
	case e.Screen == "battery" && e.Node == "today":
		p.push(p.todayScreen())
	case e.Screen == "battery" && e.Action == "toggle" && e.Node == ui.SettingBatterySaver:
		p.s.Saver.On = !p.s.Saver.On
		p.set(ui.SettingBatterySaver, map[bool]float64{true: 1, false: 0}[p.s.Saver.On])
	case e.Screen == "battery" && e.Node == ui.SettingBatterySaverAt && strings.HasPrefix(e.Action, "at:"):
		var at int
		fmt.Sscanf(e.Action, "at:%d", &at)
		p.s.Saver.At = at
		p.set(ui.SettingBatterySaverAt, float64(at))
	case e.Screen == "battery" && e.Action == "refresh":
		p.a.Go(ui.CapSettingsGet, nil, &p.s, func(err error) {
			if err != nil {
				p.a.Toast(sdk.Reason(err))
			}
			p.refresh()
		})
	default:
		return false
	}
	return true
}
