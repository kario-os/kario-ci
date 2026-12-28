package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Every row and group of the top is a palette command labelled as the row
// reads in each language, and every command finds its row; a command of
// another ID than its row's is labelled as a heading of the page the row
// opens (the Appearance row's Theme, the row's name before).
func TestMenuCommands(t *testing.T) {
	var m struct {
		Name     string `json:"name"`
		Commands []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
			Arg   string `json:"arg"`
		} `json:"commands"`
		Locales map[string]struct {
			Commands map[string]string `json:"commands"`
		} `json:"locales"`
	}
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	var p app
	rootLinesAsked(t)
	p.radio.Cellular = "4G"
	if err := json.Unmarshal([]byte(`{"sim": {"state": "ready"}, "display": {"rates": [60, 120]}, "power_ends_call": true, "soft_keypad_t9": false, "lid_answer": true, "lid_hangup": true, "accelerometer": {}, "datacrypt": {"state": "ask"}, "settings": {"developer_mode": true}}`), &p.s); err != nil {
		t.Fatal(err)
	}
	titles := func() map[string]string {
		out := map[string]string{}
		for _, g := range groups() {
			if g.id != "" {
				out[g.id] = g.title
			}
			for _, id := range g.rows {
				n, ok := p.row(id)
				if !ok {
					t.Fatalf("row %q is missing", id)
				}
				out[id] = n.Title
			}
		}
		for _, n := range p.soundScreen().Body {
			if n.ID == ui.SettingSilent {
				out[n.ID] = n.Title
			}
		}
		return out
	}
	// mislabelled says what is wrong with a command's label, "" nothing.
	mislabelled := func(id, arg, label string, want map[string]string) string {
		if id == arg {
			if label != want[id] {
				return fmt.Sprintf("the row reads %q", want[id])
			}
			return ""
		}
		s, _ := p.screenByID(arg)
		if !slices.ContainsFunc(s.Body, func(n ui.Node) bool { return n.Kind == ui.KindSection && n.Text == label }) {
			return fmt.Sprintf("no heading of %q's page", arg)
		}
		return ""
	}
	i18ntest.SetLang(t, "zh-Hans")
	want := titles()
	seen, args := map[string]bool{}, map[string]string{}
	for _, c := range m.Commands {
		if want[c.Arg] == "" || seen[c.ID] || c.ID != c.Arg && want[c.ID] != "" {
			t.Errorf("command %q (arg %q): not a row of the top, or twice", c.ID, c.Arg)
		}
		seen[c.ID], args[c.ID] = true, c.Arg
		if why := mislabelled(c.ID, c.Arg, c.Label, want); why != "" {
			t.Errorf("command %q is labelled %q: %s", c.ID, c.Label, why)
		}
	}
	for id := range want {
		if !seen[id] {
			t.Errorf("row %q has no command", id)
		}
	}
	for _, lang := range []string{"zh-Hant", "en", "es"} {
		i18ntest.SetLang(t, lang)
		want := titles()
		for id, label := range m.Locales[lang].Commands {
			if why := mislabelled(id, args[id], label, want); why != "" {
				t.Errorf("%s: command %q is labelled %q: %s", lang, id, label, why)
			}
		}
		if len(m.Locales[lang].Commands) != len(m.Commands) {
			t.Errorf("%s: %d command labels for %d commands", lang, len(m.Locales[lang].Commands), len(m.Commands))
		}
	}
}

// The messages that reach tr.T through a variable, which
// scripts/i18n-check.py does not see, are in every catalog.
func TestMessagesThroughVariablesTranslated(t *testing.T) {
	var msgs []string
	for _, l := range layerNames {
		msgs = append(msgs, l.label)
	}
	for _, a := range zoneAreas {
		msgs = append(msgs, a.Name)
	}
	for _, labels := range []map[string]string{stateLabel, meteredLabel, languageNames} {
		for _, m := range labels {
			msgs = append(msgs, m)
		}
	}
	if lack := i18n.Lacking(localeFS, msgs...); len(lack) > 0 {
		t.Errorf("no translation: %q", lack)
	}
}

// The top is in Xiaomi's blocks, an untitled section between two and none
// at the ends; My device is first and the crash record last (the selftest
// goes there by key first and key last). The status bar's page has the
// status bar's switches and what gives way, then the notifications.
func TestMenuBlocks(t *testing.T) {
	i18ntest.SetLang(t, "en")
	var p app
	rootLinesAsked(t)
	want := [][]string{
		{"g.device", "accounts"},
		{"g.mobile", "wifi", "bt", "hotspot", "vpn", "g.connect"},
		{"lock", "g.display", "sound", "g.status", "wallpaper"},
		{"security", "g.privacy", "safety", "battery", "g.apps"},
		{"g.wellbeing", a11yGroup, "g.more", "crashes"},
	}
	var got [][]string
	cur := []string{}
	for _, n := range p.root().Body {
		switch {
		case n.Kind == ui.KindSection && n.Text == "":
			got, cur = append(got, cur), []string{}
		case n.Kind == ui.KindItem:
			cur = append(cur, n.ID)
		default:
			t.Fatalf("on the top: %+v", n)
		}
	}
	got = append(got, cur)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("the top's blocks:\n%v\nwant\n%v", got, want)
	}
	s, _ := p.groupScreen("g.status")
	var kinds []string
	for _, n := range s.Body {
		kinds = append(kinds, n.Kind+":"+n.ID+n.Text[:min(len(n.Text), 10)])
	}
	if want := "section:Status bar item:net_speed item:battery_percent text:When the b section:Notificati item:alerts"; strings.Join(kinds, " ") != want {
		t.Fatalf("the status bar's page: %s\nwant %s", strings.Join(kinds, " "), want)
	}
}

// A deep link to a row of a group shows the group's page with the row
// focused; one to a row of the top focuses it there.
func TestMenuGroupOf(t *testing.T) {
	for row, want := range map[string]string{"update": "g.device", "net_speed": "g.status", "wifi": "", "g.mobile": "", "perms": "g.privacy", "location": "g.privacy"} {
		if got := groupOf(row); got != want {
			t.Errorf("groupOf(%q) = %q, want %q", row, got, want)
		}
	}
}

// updated waits for an update of the page with that ID that ok takes.
func (l *linkShell) updated(id, why string, ok func(ui.Screen) bool) {
	l.t.Helper()
	end := time.After(2 * time.Second)
	for {
		select {
		case m := <-l.msgs:
			if m.T == ui.MsgUpdate && m.Screen != nil && m.Screen.ID == id && ok(*m.Screen) {
				return
			}
		case <-end:
			l.t.Fatalf("%s: no such update of %s", why, id)
		}
	}
}

var aloneZones = []zoneEntry{{ID: "Asia/Shanghai", City: "Shanghai", Offset: "+08:00"}, {ID: "Asia/Tokyo", City: "Tokyo", Offset: "+09:00"}}

// aloneShell is a linkShell whose system has a Kario account server and
// no accounts yet, and takes any time zone as Tokyo; kept: the IDs of the
// pages Settings keeps (refreshes, OnSave).
func aloneShell(t *testing.T) (l *linkShell, kept func() []string) {
	l = newLinkShell(t)
	go func() {
		for m := range l.reqs {
			var data any
			switch m.Cap {
			case ui.CapAccountState:
				data = ui.AccountState{KarioServer: "https://account.example.cn"}
			case ui.CapSettingsSet:
				var st settings
				st.Zones, st.Settings.Zone = aloneZones, "Asia/Tokyo"
				data = st
			}
			raw, _ := json.Marshal(data)
			_ = l.shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: raw})
		}
	}()
	l.do(func() {
		l.p.s.Zones = aloneZones
		acctState.AccountState, acctState.loaded = ui.AccountState{}, false
	})
	t.Cleanup(func() { l.do(func() { acctState.AccountState, acctState.loaded = ui.AccountState{}, false }) })
	return l, func() (ids []string) {
		l.do(func() { ids = l.p.pages })
		return ids
	}
}

// The setup wizard's time zone (ui.LinkSettingsPage + "zone") is, as its
// Wi-Fi, Settings' only page, so that its Back goes back to the wizard; a
// zone chosen on an area's page above it shows on it at once. Leaving
// Settings puts the root back.
func TestZonePageAlone(t *testing.T) {
	l, kept := aloneShell(t)
	l.do(func() { l.p.show(ui.LinkSettingsPage + "zone") })
	l.until("zone", "the wizard's link")
	if !slices.Equal(l.pages, []string{"zone"}) {
		t.Fatalf("the wizard's link: pages %v", l.pages)
	}
	l.do(func() { l.p.action(sdk.ActionEvent{Screen: "zone", Node: "area:Asia", Action: ui.ActionOpen}) })
	l.until("zones:Asia", "Asia")
	l.do(func() { l.p.action(sdk.ActionEvent{Screen: "zones:Asia", Node: "zone:2", Action: "choose"}) })
	l.updated("zone", "Tokyo chosen", func(s ui.Screen) bool { return node(s, "zone:0").Badge == "" })
	l.do(func() { l.p.lifecycle(ui.StateBackground) })
	l.until("root", "leaving")
	if got := kept(); !slices.Equal(l.pages, []string{"root"}) || len(got) > 0 {
		t.Fatalf("left: pages %v, kept %v", l.pages, got)
	}
}

// The setup wizard's Sign in (ui.LinkSettingsPage + "accounts") is the
// accounts page as Settings' only page, the Kario account's row focused
// once the system's answer brings it. Leaving Settings puts the root back
// and ends the page's refreshes.
func TestAccountsPageAlone(t *testing.T) {
	l, kept := aloneShell(t)
	l.do(func() { l.p.show(ui.LinkSettingsPage + "accounts") })
	l.until("accounts", "the wizard's link")
	if !slices.Equal(l.pages, []string{"accounts"}) || l.last.Focus != "acct-kario" {
		t.Fatalf("the wizard's link: pages %v, focus %q", l.pages, l.last.Focus)
	}
	l.updated("accounts", "the system's answer", func(s ui.Screen) bool { return node(s, "acct-kario").ID != "" })
	l.do(func() { l.p.lifecycle(ui.StateBackground) })
	l.until("root", "leaving")
	if got := kept(); !slices.Equal(l.pages, []string{"root"}) || len(got) > 0 {
		t.Fatalf("left: pages %v, kept %v", l.pages, got)
	}
}

// In minor mode the system sends ui.LinkSettingsRoot as Settings leaves
// the front with a parent's PIN entered there: the root goes up alone with
// its first row focused, and the parent's pages are not kept for a new
// process either.
func TestRootLinkTakesTheParentsPagesAway(t *testing.T) {
	l, kept := aloneShell(t)
	l.do(func() { l.p.show("screentime") })
	l.until(groupPrefix+"wellbeing", "the palette's link")
	l.do(func() {
		l.p.action(sdk.ActionEvent{Screen: groupPrefix + "wellbeing", Node: "screentime", Action: ui.ActionOpen})
	})
	l.until("screentime", "screen time")
	l.do(func() { l.p.show(ui.LinkSettingsRoot) })
	l.until("root", "the link")
	if got := kept(); !slices.Equal(l.pages, []string{"root"}) || l.last.Focus != "" || len(got) > 0 {
		t.Fatalf("pages %v, focus %q, kept %v", l.pages, l.last.Focus, got)
	}
}
