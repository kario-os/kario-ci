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

// standbyApps is what settings.get's "standby_apps" says, a line per row:
// the app, its switch and what the row says it costs and has.
func standbyApps(s ui.Screen) string {
	var out []string
	for _, n := range s.Body {
		if strings.HasPrefix(n.ID, "sx:") {
			out = append(out, n.Title+" ["+switchState(n)+"] "+n.Subtitle)
		}
	}
	return strings.Join(out, "\n")
}

// Settings › Battery › Standby: last night's share asleep, wakes and
// charge an hour against what the phone is made for, or that none was
// measured; each app deep standby holds back with what it has there and
// what not holding it back costs a day, its switch on where the user
// exempted it; what deep standby holds back, Wi-Fi's look for a saved
// network once in each window among it. The Battery page's row,
// below the battery saver's (whose switch stays the page's first row),
// says last night's share and wakes and how many apps are exempt.
func TestStandbyPage(t *testing.T) {
	i18ntest.SetLang(t, "en")
	p := &app{}
	s := p.standbyScreen()
	if s.ID != "standbypage" || s.Title != "Standby" || node(s, "night:asleep").ID != "" ||
		!strings.Contains(texts(s), "Not measured yet: the phone measures a night of 3 hours or more on battery with the screen off") ||
		!strings.Contains(texts(s), "No app has an own connection, background jobs or the location all the time") {
		t.Fatalf("nothing measured, no app: %s", texts(s))
	}
	if !strings.Contains(texts(s), "apps' background jobs and heartbeats, data pushes that can wait, update checks and the contacts and calendar sync wait for a maintenance window") {
		t.Errorf("what deep standby holds back: %s", texts(s))
	}
	if !strings.Contains(texts(s), "background apps get no location and Wi-Fi looks for a saved network only in those windows, once in each. Calls, messages, urgent pushes and alarms still come at once") {
		t.Errorf("Wi-Fi's look in each window, and what still comes at once: %s", texts(s))
	}
	if n := node(p.batteryScreen(), "standbypage"); n.Subtitle != "What deep standby holds back, and the apps it does not" || n.Trailing != "" || n.PrimaryAction() == nil {
		t.Errorf("the Battery page's row: %+v", n)
	}

	until := time.Date(2026, 12, 9, 7, 5, 0, 0, time.Local)
	raw := `{"standby_budget": {"hours": 8.25, "from": "` + until.Add(-8*time.Hour-15*time.Minute).Format(time.RFC3339) + `", "until": "` + until.Format(time.RFC3339) + `", "ma": 6.1, "budget_ma": 6.93, "use_days": 7.4, "standby_days": 15.4, "asleep_pct": 99.6, "wakes_hour": 2.4},
		"standby_apps": [
			{"app": "org.example.chat", "name": "Chat", "exempt": true, "own": true, "every_s": 600, "mah_day": 42.2},
			{"app": "com.phone.weather", "name": "Weather", "jobs": 2, "location": true, "mah_day": 7.3},
			{"app": "org.example.relay", "name": "Relay", "own": true, "every_s": 90, "mah_day": 42.2},
			{"app": "org.example.maps", "name": "Maps", "location": true, "mah_day": 0},
			{"app": "org.example.mail", "name": "Mail", "own": true, "mah_day": 0}],
		"saver": {"at": 15, "at_choices": [5, 10, 15, 20, 30], "off_at": 90, "timeout": 15}}`
	if err := json.Unmarshal([]byte(raw), &p.s); err != nil {
		t.Fatal(err)
	}
	s = p.standbyScreen()
	if n := node(s, "night:asleep"); n.Title != "Asleep" || n.Trailing != "99.6%" || n.Subtitle != "Of 8 h 15 min on battery with the screen off, 22:50 to 07:05" {
		t.Errorf("asleep: %+v", n)
	}
	if n := node(s, "night:wakes"); n.Title != "Wakes an hour" || n.Trailing != "2.4" {
		t.Errorf("wakes: %+v", n)
	}
	if n := node(s, "night:charge"); n.Title != "Charge an hour" || n.Trailing != "6.1 mAh" || n.Subtitle != "This phone is made for 6.9 mAh an hour or less" {
		t.Errorf("charge: %+v", n)
	}
	if strings.Contains(texts(s), "Not measured yet") {
		t.Error("measured, and says it was not")
	}
	want := strings.Join([]string{
		"Chat [On] Not held back: about 42.2 mAh a day · Own connection, a heartbeat every 10 min",
		"Weather [Off] Not held back: about 7.3 mAh a day · Background jobs: 2 · Location all the time",
		"Relay [Off] Not held back: about 42.2 mAh a day · Own connection, a heartbeat every 90 s",
		"Maps [Off] Not held back: no wakes of its own · Location all the time",
		"Mail [Off] Not held back: no wakes of its own · Own connection",
	}, "\n")
	if got := standbyApps(s); got != want {
		t.Fatalf("the apps:\n%s\nwant\n%s", got, want)
	}
	if n := node(s, "sx:org.example.chat"); n.Role != ui.RoleSwitch || !n.Checked || node(s, "sx:com.phone.weather").Checked {
		t.Errorf("the switches: %+v", n)
	}
	if strings.Contains(texts(s), "No app has") {
		t.Error("apps, and says there are none")
	}

	b := p.batteryScreen()
	n := node(b, "standbypage")
	if n.Title != "Standby" || n.Subtitle != "Last night: asleep 99.6% of the time, 2.4 wakes an hour" || n.Trailing != "1 not held back" {
		t.Errorf("the Battery page's row: %+v", n)
	}
	at := func(id string) int { return slices.IndexFunc(b.Body, func(n ui.Node) bool { return n.ID == id }) }
	if at(ui.SettingBatterySaverAt) < 0 || at("standbypage") < at(ui.SettingBatterySaverAt) {
		t.Errorf("the row at %d, above the battery saver's level at %d", at("standbypage"), at(ui.SettingBatterySaverAt))
	}

	p.s.Standby.BudgetMA = 0
	if n := node(p.standbyScreen(), "night:charge"); n.Subtitle != "" {
		t.Errorf("no target (the 6T): %q", n.Subtitle)
	}
}

// The Battery page's row opens the page; an app's switch is kept at once
// and goes to settings.set app_standby_exempt with the app's ID, and the
// page then shows what the Shell answered: its own answer, or, when it
// refused, its state read back.
func TestStandbyExemptRoundTrip(t *testing.T) {
	others := make(chan ui.Msg, 64)
	p, shell, all := fakeShellWith(t, others)
	// Only what the page asks is answered: the root page's lines ask for
	// their summaries once a process (hotspot.state), and an unread request
	// holds up the pages sent after it.
	reqs := make(chan ui.Msg, 16)
	go func() {
		for m := range all {
			if m.Cap == ui.CapSettingsSet || m.Cap == ui.CapSettingsGet {
				reqs <- m
			}
		}
	}()
	apps := func(exempt bool) string {
		return `{"standby_apps": [{"app": "com.phone.weather", "name": "Weather", "exempt": ` + map[bool]string{true: "true", false: "false"}[exempt] + `, "jobs": 1, "mah_day": 7.3}]}`
	}
	p.a.Post(func() { _ = json.Unmarshal([]byte(apps(false)), &p.s) })
	p.a.Post(func() { p.action(sdk.ActionEvent{Screen: "battery", Node: "standbypage", Action: ui.ActionOpen}) })
	shown := func(what string) ui.Screen {
		t.Helper()
		for end := time.After(3 * time.Second); ; {
			select {
			case m := <-others:
				if m.Screen != nil && m.Screen.ID == "standbypage" {
					return *m.Screen
				}
			case <-end:
				t.Fatalf("%s: the page not shown", what)
			}
		}
	}
	if s := shown("opened"); node(s, "sx:com.phone.weather").Checked {
		t.Fatalf("opened: %+v", node(s, "sx:com.phone.weather"))
	}
	for _, step := range []struct {
		refused bool
		want    float64
		shown   bool
	}{{false, 1, true}, {false, 0, false}, {true, 1, false}} {
		p.a.Post(func() {
			p.action(sdk.ActionEvent{Screen: "standbypage", Node: "sx:com.phone.weather", Action: "toggle"})
		})
		if s := shown("pressed"); node(s, "sx:com.phone.weather").Checked != (step.want == 1) {
			t.Fatalf("pressed for %v: not kept at once", step.want)
		}
		var set ui.Msg
		for set.Cap != ui.CapSettingsSet {
			select {
			case set = <-reqs:
			case <-time.After(3 * time.Second):
				t.Fatalf("%v: nothing sent", step.want)
			}
		}
		var args ui.SettingArgs
		if err := json.Unmarshal(set.Args, &args); err != nil || args != (ui.SettingArgs{Key: ui.SettingAppStandbyExempt, Value: step.want, Text: "com.phone.weather"}) {
			t.Fatalf("sent %s, want %s %v com.phone.weather", set.Args, ui.SettingAppStandbyExempt, step.want)
		}
		if step.refused {
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: set.Req, Err: "settings.set: refused"})
			var get ui.Msg
			for get.Cap != ui.CapSettingsGet {
				select {
				case get = <-reqs:
				case <-time.After(3 * time.Second):
					t.Fatal("refused: the state not read back")
				}
			}
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: get.Req, OK: true, Data: []byte(apps(false))})
		} else {
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: set.Req, OK: true, Data: []byte(apps(step.want == 1))})
		}
		if s := shown("answered"); node(s, "sx:com.phone.weather").Checked != step.shown {
			t.Fatalf("%v answered (refused %v): the switch %v, want %v", step.want, step.refused, !step.shown, step.shown)
		}
	}
}
