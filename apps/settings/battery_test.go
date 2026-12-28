package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// saverAt is the level row's value and its choices as its menu lists them,
// the one in force ticked: "15%: 5% 10% [15%] 20% 30% Never".
func saverAt(t *testing.T, s ui.Screen) string {
	t.Helper()
	return choices(t, node(s, ui.SettingBatterySaverAt))
}

// Settings › Battery › Battery saver: the switch as the Shell reports it,
// what it does now (what it holds back named: the automatic updates and
// the thumbnails made ahead were not), nothing from a Shell without it;
// the level it turns on by itself at is one row showing it, whose menu
// (OK, or a tap: no primary action) lists the levels, the one in force
// ticked, and picks one (report 017b §4.3: a row for each level only
// said which one was in force). The switch and a level go to settings.set.
func TestBatterySaverRows(t *testing.T) {
	i18ntest.SetLang(t, "en")
	var p app
	if s := p.batteryScreen(); node(s, ui.SettingBatterySaver).ID != "" {
		t.Fatal("a battery saver from a Shell without it")
	}
	raw := `{"battery": {"level": 12}, "saver": {"on": true, "in_force": true, "at": 15, "at_choices": [5, 10, 15, 20, 30], "off_at": 90, "timeout": 15}}`
	if err := json.Unmarshal([]byte(raw), &p.s); err != nil {
		t.Fatal(err)
	}
	s := p.batteryScreen()
	sw := node(s, ui.SettingBatterySaver)
	if sw.Role != ui.RoleSwitch || !sw.Checked || sw.Subtitle != "On: less motion, a lower refresh rate, the screen off after 15 s; held back: apps' background jobs and location, automatic updates, thumbnails made ahead" {
		t.Fatalf("the switch: %+v", sw)
	}
	if n := node(s, ui.SettingBatterySaverAt); n.Title != "Turn on at" || n.Subtitle != "When the battery falls to this level off external power" {
		t.Errorf("the level row: %+v", n)
	}
	if got := saverAt(t, s); got != "15%: 5% 10% [15%] 20% 30% Never" {
		t.Errorf("the level: %q", got)
	}
	for _, n := range s.Body {
		if strings.HasPrefix(n.ID, "saverat:") {
			t.Errorf("a row of its own for a level: %+v", n)
		}
	}
	p.s.Saver.At = 0
	if got := saverAt(t, p.batteryScreen()); got != "Never: 5% 10% 15% 20% 30% [Never]" {
		t.Errorf("never: %q", got)
	}
	p.s.Saver.At = 15
	if got := p.batterySummary(); got != "12% · battery saver" {
		t.Errorf("the summary: %q", got)
	}
	p.s.Saver.InForce = false
	if sw := node(p.batteryScreen(), ui.SettingBatterySaver); sw.Subtitle != "On, waiting while external power is in" {
		t.Errorf("on external power: %q", sw.Subtitle)
	}
	p.s.Saver.On = false
	if sw := node(p.batteryScreen(), ui.SettingBatterySaver); sw.Subtitle != "Less motion, a lower refresh rate, the screen off after 15 s; held back: apps' background jobs and location, automatic updates, thumbnails made ahead" {
		t.Errorf("off: %q", sw.Subtitle)
	}
	p.s.Saver.On = true

	f, _, reqs := fakeShell(t)
	raw = `{"battery": {"level": 40}, "saver": {"at": 15, "at_choices": [5, 10, 15, 20, 30], "off_at": 90, "timeout": 15}}`
	f.a.Post(func() { _ = json.Unmarshal([]byte(raw), &f.s) })
	for _, step := range []struct {
		ev    sdk.ActionEvent
		want  ui.SettingArgs
		shown string
	}{
		{sdk.ActionEvent{Screen: "battery", Node: ui.SettingBatterySaver, Action: "toggle"}, ui.SettingArgs{Key: ui.SettingBatterySaver, Value: 1}, "15%: 5% 10% [15%] 20% 30% Never"},
		{sdk.ActionEvent{Screen: "battery", Node: ui.SettingBatterySaverAt, Action: "at:20"}, ui.SettingArgs{Key: ui.SettingBatterySaverAt, Value: 20}, "20%: 5% 10% 15% [20%] 30% Never"},
		{sdk.ActionEvent{Screen: "battery", Node: ui.SettingBatterySaverAt, Action: "at:0"}, ui.SettingArgs{Key: ui.SettingBatterySaverAt, Value: 0}, "Never: 5% 10% 15% 20% 30% [Never]"},
	} {
		shown := make(chan string, 1)
		f.a.Post(func() {
			f.action(step.ev)
			shown <- saverAt(t, f.batteryScreen())
		})
		select {
		case got := <-shown:
			if got != step.shown {
				t.Errorf("%s %s: the level row shows %q, want %q", step.ev.Node, step.ev.Action, got, step.shown)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s %s: not taken", step.ev.Node, step.ev.Action)
		}
	wait:
		for {
			select {
			case m := <-reqs:
				if m.Cap != ui.CapSettingsSet {
					continue
				}
				var args ui.SettingArgs
				if err := json.Unmarshal(m.Args, &args); err != nil || args.Key != step.want.Key || args.Value != step.want.Value {
					t.Fatalf("%s %s: sent %s, want %+v", step.ev.Node, step.ev.Action, m.Args, step.want)
				}
				f.a.Post(func() { f.sets = nil })
				break wait
			case <-time.After(3 * time.Second):
				t.Fatalf("%s %s: nothing sent", step.ev.Node, step.ev.Action)
			}
		}
	}
}

// Settings › Battery before the battery first answers (settings.get's
// battery "unknown", shell/power.go): its level is unknown, on the page and
// on the menu's row, not 0% (nor 0% with the battery saver in force); once
// it answered, its percentage.
func TestBatteryLevelNotKnownYet(t *testing.T) {
	i18ntest.SetLang(t, "en")
	page := func(raw string) (title, row string) {
		t.Helper()
		var p app
		if err := json.Unmarshal([]byte(raw), &p.s); err != nil {
			t.Fatal(err)
		}
		return p.batteryScreen().Body[0].Text, p.batteryItem().Subtitle
	}
	saver := `"saver": {"on": true, "in_force": true, "at": 15, "at_choices": [5, 10, 15, 20, 30], "off_at": 90, "timeout": 15}`
	for _, tc := range []struct{ raw, want string }{
		{`{"battery": {"level": 0, "unknown": true}}`, "Unknown"},
		{`{"battery": {"level": 0, "unknown": true}, ` + saver + `}`, "Unknown"},
		{`{"battery": {"level": 64, "charging": true, "unknown": false}}`, "64% · charging"},
		{`{"battery": {"level": 64}}`, "64%"},
	} {
		if title, row := page(tc.raw); title != tc.want || row != tc.want {
			t.Errorf("%s: the page says %q, the menu's row %q, want %q", tc.raw, title, row, tc.want)
		}
	}
}

// Settings › Battery says how long the battery lasts at last night's
// rate where the Shell measured one, and why when that was far above the
// budget: the causes the Shell saw, the apps whose own connections woke
// the phone, or that it saw none.
func TestBatteryStandbyBudget(t *testing.T) {
	i18ntest.SetLang(t, "en")
	p := &app{}
	if s := p.batteryScreen(); node(s, "standby").ID != "" {
		t.Fatal("a standby row without a night measured")
	}
	until := time.Date(2026, 12, 7, 7, 5, 0, 0, time.Local)
	raw := `{"standby_budget": {"hours": 8.25, "until": "` + until.Format(time.RFC3339) + `", "ma": 6.1, "budget_ma": 6.93, "use_days": 7.4, "standby_days": 15.4, "asleep_pct": 99.6}}`
	if err := json.Unmarshal([]byte(raw), &p.s); err != nil {
		t.Fatal(err)
	}
	s := p.batteryScreen()
	n := node(s, "standby")
	if n.Title != "At this rate: about 7 days" || n.Trailing != "6.1 mA" ||
		n.Subtitle != "Light use; with only standby about 15 days. Last night: 8 h 15 min on battery with the screen off, until 07:05" {
		t.Fatalf("the row: %+v", n)
	}
	// why: the dim lines right below the row.
	why := func(s ui.Screen) string {
		var out []string
		at := slices.IndexFunc(s.Body, func(b ui.Node) bool { return b.ID == "standby" })
		for _, b := range s.Body[at+1:] {
			if b.Kind != ui.KindText || b.Style != ui.StyleDim {
				break
			}
			out = append(out, b.Text)
		}
		return strings.Join(out, "\n")
	}
	if got := why(s); got != "" {
		t.Fatalf("within the budget, reasons: %q", got)
	}

	p.s.Standby.MA, p.s.Standby.UseDays, p.s.Standby.Over = 20.1, 0.6, true
	p.s.Standby.Causes, p.s.Standby.HeartbeatMin, p.s.Standby.AsleepPct = []string{"heartbeat", "awake"}, 5, 97.2
	p.s.Energy = []ui.EnergyEntry{
		{App: "org.example.chat", Name: "Chat", Keepalive: &ui.KeepaliveUse{Own: 6, Shared: 40}},
		{App: "org.example.mail", Name: "Mail", Keepalive: &ui.KeepaliveUse{Shared: 12}},
	}
	s = p.batteryScreen()
	if n := node(s, "standby"); n.Title != "At this rate: less than a day" {
		t.Errorf("under a day: %q", n.Title)
	}
	got := why(s)
	want := strings.Join([]string{
		"More than this phone is made for: 6.9 mA or less in standby",
		"The mobile network drops quiet connections after a few minutes, so the push connection's heartbeat wakes the phone every 5 min",
		"The phone slept only 97.2% of the time with the screen off: something kept it awake",
		"Chat woke the phone 6 times for its own connection",
	}, "\n")
	if got != want {
		t.Fatalf("far above the budget:\n%s\nwant\n%s", got, want)
	}

	p.s.Standby.Causes, p.s.Energy = nil, nil
	if got := why(p.batteryScreen()); got != "More than this phone is made for: 6.9 mA or less in standby\nNo cause the phone can see: the mobile network's paging or the hardware may draw more" {
		t.Fatalf("no cause seen:\n%s", got)
	}
}

// The Shell's notice that the battery saver turned on by itself opens
// Settings › Battery, its switch on and saying what it holds back.
func TestBatterySaverNoticeOpensBattery(t *testing.T) {
	i18ntest.SetLang(t, "en")
	others := make(chan ui.Msg, 64)
	p, shell, reqs := fakeShellWith(t, others)
	got := `{"battery": {"level": 15}, "saver": {"on": true, "in_force": true, "at": 15, "at_choices": [5, 10, 15, 20, 30], "off_at": 90, "timeout": 15}}`
	go func() {
		for m := range reqs {
			data := []byte("null")
			switch m.Cap {
			case ui.CapPermList:
				data = []byte("[]")
			case ui.CapSettingsGet:
				data = []byte(got)
			}
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: data})
		}
	}()
	p.a.Post(func() {
		p.started = true
		p.openNotif(ui.NotifBatterySaver)
	})
	var s *ui.Screen
	for s == nil {
		select {
		case m := <-others:
			if m.T == ui.MsgPush && m.Screen != nil {
				s = m.Screen
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the notice opened no page")
		}
	}
	if sw := node(*s, ui.SettingBatterySaver); s.ID != "battery" || !sw.Checked || !strings.Contains(sw.Subtitle, "automatic updates, thumbnails made ahead") {
		t.Fatalf("the notice opened %s: %+v", s.ID, sw)
	}
}

// Settings › Battery lists the apps' own connections with their wakes and
// charge; one with no CPU to speak of is not in the CPU list.
func TestBatteryOwnConnections(t *testing.T) {
	p := &app{}
	p.s.Energy = []ui.EnergyEntry{
		{App: "com.phone.calc", Name: "Calculator", BackgroundMS: 40000},
		{App: "org.example.chat", Name: "Chat", Keepalive: &ui.KeepaliveUse{Own: 3, Shared: 40, Data: 2, MAh: 2.3}},
	}
	s := p.batteryScreen()
	if node(s, "e:org.example.chat").ID != "" || node(s, "e:com.phone.calc").ID == "" {
		t.Fatalf("the CPU list: %+v", s.Body)
	}
	k := node(s, "k:org.example.chat")
	if k.Trailing != tr.T("about %.1f mAh", 2.3) || k.Subtitle != tr.T("Woke the phone %d times · %d heartbeats rode other wakes · woken %d times for data", 3, 40, 2) {
		t.Fatalf("the own connection: %+v", k)
	}

	p.s.Energy = p.s.Energy[:1]
	if s := p.batteryScreen(); node(s, "k:org.example.chat").ID != "" {
		t.Fatal("an own connection without any app having one")
	}
}
