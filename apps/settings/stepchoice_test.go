package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// steps says whether ← and → step through a row's values, one a press, by
// its actions "next" and "prev", which its menu leaves out.
func steps(n ui.Node) bool {
	keys := map[string]string{}
	for _, a := range n.Actions {
		if a.Hidden {
			keys[a.ID] = a.Key
		}
	}
	return keys["next"] == "right" && keys["prev"] == "left"
}

// stepping is choices of a row OK used to step through, which ← and →
// still do.
func stepping(t *testing.T, n ui.Node) string {
	t.Helper()
	if !steps(n) {
		t.Errorf("%s: ← and → do not step through its values: %+v", n.ID, n.Actions)
	}
	return choices(t, n)
}

// steppingState is the settings the tests of the rows that stepped on OK
// start from.
func steppingState(p *app) {
	p.s.Settings.A11y = a11yInfo{RepeatDelay: 250, RepeatRate: 30, LongPress: 600}
	p.s.Display.Rates = []int{60, 120}
	p.s.Security.PIN, p.s.Security.Grace, p.s.Security.GraceChoices = true, 5, []int{0, 5, 30, 60, 300}
	p.s.Data.Plan = ui.DataPlan{Limit: 10 << 30, CycleDay: 15, WarningPercent: 80, Warning: 8 << 30}
	hsState.HotspotState = ui.HotspotState{Backend: "sim", SSID: "Kario", Security: ui.HotspotWPA2WPA3, Band: ui.HotspotBand5, MaxClients: 3, DailyLimit: 1 << 30,
		Securities: []string{ui.HotspotWPA2, ui.HotspotWPA2WPA3, ui.HotspotWPA3}, Bands: []string{ui.HotspotBand24, ui.HotspotBand5}}
	hsState.loaded = true
	apnDraft.APN, apnDraft.unread = ui.APN{ID: "u1", Name: "Office", Types: []string{"default", "supl"}, IPType: "ipv4v6", Auth: "none"}, false
	p.apps = []ui.AppSettings{{App: "com.phone.weather", Name: "Weather", Settings: []ui.AppSetting{
		{Key: "unit", Title: "Temperature unit", Type: "choice", Choices: []string{"c", "f"}, Labels: []string{"Celsius", "Fahrenheit"}, Value: "c"},
		{Key: "days", Title: "Forecast days", Type: "choice", Choices: []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}, Value: "3"}}}}
}

// The rows where OK stepped to the next value (48-app-todo.md, "Picking one
// of a few values"): Animations, Refresh rate, Accessibility's choices,
// Lock after screen off, the hotspot's, the data plan's, the APN's, the
// enterprise Wi-Fi method and an app's choice setting. OK opens their
// values beside them, the one in force ticked, none primary; ← and →
// still step. A row of more values than the menu lists opens a page of
// them.
func TestSteppingRowsAreChoiceRows(t *testing.T) {
	i18ntest.SetLang(t, "en")
	hs, draft := hsState, apnDraft
	t.Cleanup(func() { hsState, apnDraft = hs, draft })
	var p app
	steppingState(&p)
	row := func(id string) ui.Node {
		n, _ := p.row(id)
		return n
	}
	hotspot, plan, apn, weather := p.hotspotScreen(), p.planScreen(), apnEditScreen(), p.appScreen("com.phone.weather")
	for _, c := range []struct {
		row  ui.Node
		want string
	}{
		{row(ui.SettingMotion), "Standard: [Standard] Reduced Off Springy"},
		{row(ui.SettingRefreshRate), "Automatic: [Automatic] Standard 60 Hz High 120 Hz"},
		{row(ui.SettingLargeText), "Off: [Off] Large Larger"},
		{row(ui.SettingReaderOnDemand), "When the focus moves: [When the focus moves] On demand"},
		{row(ui.SettingColorCorrection), "Off: [Off] Deuteranomaly (red-green) Protanomaly (red-green) Tritanomaly (blue-yellow)"},
		{row(ui.SettingMagnification), "2×: [2×] 3×"},
		{row(ui.SettingKeyRepeatDelay), "0.25 s: [0.25 s] 0.5 s 1 s 2 s"},
		{row(ui.SettingKeyRepeatRate), "30 a second: [30 a second] 15 a second 8 a second 4 a second No repeat"},
		{row(ui.SettingLongPress), "0.6 s: 0.4 s [0.6 s] 1 s 1.5 s"},
		{row(ui.SettingSlowKeys), "Off: [Off] 0.3 s 0.5 s 1 s"},
		{row(ui.SettingKeyFeedback), "None: [None] Sound Vibration Sound and vibration"},
		{row(ui.SettingA11yShortcut), "Magnification: [Magnification] Screen reader Colour inversion Off"},
		{node(p.securityScreen(), "grace"), "5 s: Immediately [5 s] 30 s 1 min 5 min"},
		{node(hotspot, "hs_security"), "WPA2/WPA3: WPA2 [WPA2/WPA3] WPA3"},
		{node(hotspot, "hs_band"), "5 GHz: 2.4 GHz [5 GHz]"},
		{node(hotspot, "hs_limit"), "1.00 GB a day: No daily limit 500.0 MB a day [1.00 GB a day] 2.00 GB a day 5.00 GB a day 10.00 GB a day"},
		// The amount of one's own (c) is in the menu too.
		{node(plan, "dp_warn"), "80% · 8.00 GB: Off 50% · 5.00 GB 75% · 7.50 GB [80% · 8.00 GB] 90% · 9.00 GB Set an amount"},
		{node(apn, "types"), "Internet, SUPL: [Internet, SUPL] Internet, MMS, SUPL MMS IMS LTE attach Internet, LTE attach, SUPL, XCAP"},
		{node(apn, "iptype"), "IPv4/IPv6: [IPv4/IPv6] IPv4 IPv6"},
		{node(apn, "roamingiptype"), "Same as the IP type: [Same as the IP type] IPv4/IPv6 IPv4 IPv6"},
		{node(apn, "auth"), "None: [None] PAP CHAP PAP or CHAP"},
		{node(p.eapScreen("Corp"), "eap"), "PEAP · MSCHAPv2: [PEAP · MSCHAPv2] TTLS · PAP TTLS · MSCHAPv2"},
		{node(weather, "k:unit"), "Celsius: [Celsius] Fahrenheit"},
	} {
		if got := stepping(t, c.row); got != c.want {
			t.Errorf("%s: %q, want %q", c.row.ID, got, c.want)
		}
	}

	// A value the row does not offer is the menu's first, ticked: a
	// warning of one's own amount, the APN's types as the carrier set them.
	p.s.Data.Plan.WarningPercent, p.s.Data.Plan.Warning = 0, 3<<30
	if got := stepping(t, node(p.planScreen(), "dp_warn")); got != "3.00 GB: [3.00 GB] Off 50% · 5.00 GB 75% · 7.50 GB 80% · 8.00 GB 90% · 9.00 GB Set an amount" {
		t.Errorf("a warning of its own amount: %q", got)
	}
	apnDraft.Types = []string{"default", "mms"}
	if got := stepping(t, node(apnEditScreen(), "types")); got != "Internet, MMS: [Internet, MMS] Internet, SUPL Internet, MMS, SUPL MMS IMS LTE attach Internet, LTE attach, SUPL, XCAP" {
		t.Errorf("the carrier's types: %q", got)
	}

	for _, c := range []struct {
		row      ui.Node
		trailing string
	}{{node(hotspot, "hs_max"), "3 devices"}, {node(plan, "dp_day"), "Day 15"}, {node(weather, "k:days"), "3"}} {
		if open := c.row.PrimaryAction(); open == nil || open.ID != ui.ActionOpen || c.row.Trailing != c.trailing || !steps(c.row) {
			t.Errorf("%s, of more values than the menu lists: %+v", c.row.ID, c.row)
		}
	}
}

// A value picked from a stepping row's menu or page goes to the system as
// the steps did; ← and → still step from the value in force, and the page
// goes back once a value is picked on it.
func TestSteppingRowsTakeTheChoice(t *testing.T) {
	draft := apnDraft
	t.Cleanup(func() { apnDraft = draft })
	others := make(chan ui.Msg, 256)
	p, _, reqs := fakeShellWith(t, others)
	nav := make(chan ui.Msg, 64)
	go func() {
		for m := range others {
			if m.T == ui.MsgPush || m.T == ui.MsgPop {
				nav <- m
			}
		}
	}()
	p.a.Post(func() { steppingState(p) })
	ev := func(screen, node, action string) sdk.ActionEvent {
		return sdk.ActionEvent{Screen: screen, Node: node, Action: action}
	}
	set := func(key string, v float64) any { return ui.SettingArgs{Key: key, Value: v} }
	n4, n1 := 4, 1
	g5, g10 := uint64(5<<30), uint64(10<<30)
	display, a11y, weather := groupPrefix+"display", a11yGroup, "aps:com.phone.weather"
	for _, c := range []struct {
		ev  sdk.ActionEvent
		cap string
		// args is what the request carries; a page opens: its ID, and
		// its row focused.
		args any
		page string
	}{
		{ev(display, ui.SettingMotion, "v:"+ui.MotionOff), ui.CapSettingsSet, set(ui.SettingMotion, 2), ""},
		{ev(display, ui.SettingMotion, "next"), ui.CapSettingsSet, set(ui.SettingMotion, 3), ""},
		{ev(effectsPage, ui.SettingMotion, "v:"+ui.MotionReduced), ui.CapSettingsSet, set(ui.SettingMotion, 1), ""},
		{ev(display, ui.SettingRefreshRate, "v:2"), ui.CapSettingsSet, set(ui.SettingRefreshRate, 2), ""},
		{ev(display, ui.SettingRefreshRate, "prev"), ui.CapSettingsSet, set(ui.SettingRefreshRate, 1), ""},
		{ev(display, ui.SettingLargeText, "v:2"), ui.CapSettingsSet, set(ui.SettingLargeText, 2), ""},
		{ev(ui.SettingTheme, ui.SettingLargeText, "v:0"), ui.CapSettingsSet, set(ui.SettingLargeText, 0), ""},
		{ev(a11y, ui.SettingReaderOnDemand, "v:true"), ui.CapSettingsSet, set(ui.SettingReaderOnDemand, 1), ""},
		{ev(a11y, ui.SettingColorCorrection, "v:"+ui.CorrectTritanomaly), ui.CapSettingsSet, set(ui.SettingColorCorrection, 3), ""},
		{ev(a11y, ui.SettingColorCorrection, "next"), ui.CapSettingsSet, set(ui.SettingColorCorrection, 0), ""},
		{ev(a11y, ui.SettingKeyRepeatRate, "v:0"), ui.CapSettingsSet, set(ui.SettingKeyRepeatRate, 0), ""},
		{ev(a11y, ui.SettingKeyRepeatRate, "prev"), ui.CapSettingsSet, set(ui.SettingKeyRepeatRate, 4), ""},
		{ev(a11y, ui.SettingMagnification, "v:3"), ui.CapSettingsSet, set(ui.SettingMagnification, 3), ""},
		{ev("security", "grace", "v:60"), ui.CapSettingsSet, set(ui.SettingLockGrace, 60), ""},
		{ev("security", "grace", "prev"), ui.CapSettingsSet, set(ui.SettingLockGrace, 0), ""},
		{ev("hotspot", "hs_security", "v:"+ui.HotspotWPA3), ui.CapHotspotSet, ui.HotspotArgs{Security: ui.HotspotWPA3}, ""},
		{ev("hotspot", "hs_band", "prev"), ui.CapHotspotSet, ui.HotspotArgs{Band: ui.HotspotBand24}, ""},
		{ev("hotspot", "hs_limit", fmt.Sprint("v:", g5)), ui.CapHotspotSet, ui.HotspotArgs{DailyLimit: &g5}, ""},
		{ev("hotspot", "hs_limit", "next"), ui.CapHotspotSet, ui.HotspotArgs{DailyLimit: &g10}, ""},
		{ev("hotspot", "hs_max", "next"), ui.CapHotspotSet, ui.HotspotArgs{MaxClients: &n4}, ""},
		{ev("hotspot", "hs_max", ui.ActionOpen), "", nil, "hotspotmax v:4"},
		{ev("hotspotmax", "v:1", "v:1"), ui.CapHotspotSet, ui.HotspotArgs{MaxClients: &n1}, ""},
		{ev("dataplan", "dp_warn", "v:50"), ui.CapSettingsSet, set(ui.SettingDataWarningPercent, 50), ""},
		{ev("dataplan", "dp_day", "prev"), ui.CapSettingsSet, set(ui.SettingDataCycleDay, 14), ""},
		{ev("dataplan", "dp_day", ui.ActionOpen), "", nil, "dataplanday v:14"},
		{ev("dataplanday", "v:20", "v:20"), ui.CapSettingsSet, set(ui.SettingDataCycleDay, 20), ""},
		{ev(weather, "k:unit", "v:f"), ui.CapSettingsAppSet, ui.AppSettingArgs{App: "com.phone.weather", Key: "unit", Value: "f"}, ""},
		{ev(weather, "k:days", "next"), ui.CapSettingsAppSet, ui.AppSettingArgs{App: "com.phone.weather", Key: "days", Value: "4"}, ""},
		{ev(weather, "k:days", ui.ActionOpen), "", nil, "apc:com.phone.weather:days v:3"},
		{ev("apc:com.phone.weather:days", "v:9", "v:9"), ui.CapSettingsAppSet, ui.AppSettingArgs{App: "com.phone.weather", Key: "days", Value: "9"}, ""},
	} {
		what := c.ev.Screen + " " + c.ev.Node + " " + c.ev.Action
		p.a.Post(func() { p.action(c.ev) })
		if c.page != "" {
			select {
			case m := <-nav:
				if m.T != ui.MsgPush || m.Screen == nil || m.Screen.ID+" "+m.Screen.Focus != c.page {
					t.Fatalf("%s: %s %+v, want the page %s", what, m.T, m.Screen, c.page)
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("%s: no page opened", what)
			}
			continue
		}
		want, _ := json.Marshal(c.args)
	sent:
		for {
			select {
			case m := <-reqs:
				if m.Cap != c.cap {
					continue
				}
				if string(m.Args) != string(want) {
					t.Fatalf("%s: sent %s, want %s", what, m.Args, want)
				}
				break sent
			case <-time.After(2 * time.Second):
				t.Fatalf("%s: nothing sent", what)
			}
		}
		// Unanswered, as the system leaves a press it has not taken yet;
		// the next press is sent at once.
		p.a.Post(func() { p.sets = nil })
		select {
		case m := <-nav:
			if m.T != ui.MsgPop || !slices.Contains([]string{"hotspotmax", "dataplanday", "apc:com.phone.weather:days"}, c.ev.Screen) {
				t.Errorf("%s: %s", what, m.T)
			}
		case <-time.After(100 * time.Millisecond):
			if slices.Contains([]string{"hotspotmax", "dataplanday", "apc:com.phone.weather:days"}, c.ev.Screen) {
				t.Errorf("%s: the page stayed", what)
			}
		}
	}

	// The edit pages' lines change what the page holds until it is saved.
	for _, c := range []struct {
		ev   sdk.ActionEvent
		want string
	}{
		{ev("apnedit:u1", "types", "v:mms"), "mms ipv4v6  none"},
		{ev("apnedit:u1", "iptype", "v:ipv6"), "mms ipv6  none"},
		{ev("apnedit:u1", "roamingiptype", "prev"), "mms ipv6 ipv6 none"},
		{ev("apnedit:u1", "auth", "v:chap"), "mms ipv6 ipv6 chap"},
		{ev("apnedit:u1", "types", "next"), "ims ipv6 ipv6 chap"},
		{ev("wifieap:Corp", "eap", "v:2"), "ims ipv6 ipv6 chap 2"},
		{ev("wifieap:Corp", "eap", "next"), "ims ipv6 ipv6 chap 0"},
	} {
		p.a.Post(func() { p.action(c.ev) })
		got := onLoop(p, func() string {
			d := apnDraft
			s := strings.Join([]string{strings.Join(d.Types, ","), d.IPType, d.RoamingIPType, d.Auth}, " ")
			if c.ev.Node == "eap" {
				s += fmt.Sprint(" ", p.eapMethod)
			}
			return s
		})
		if got != c.want {
			t.Errorf("%s %s %s: %q, want %q", c.ev.Screen, c.ev.Node, c.ev.Action, got, c.want)
		}
	}
}
