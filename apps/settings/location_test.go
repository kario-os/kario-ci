package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

func hasAction(n ui.Node, id string) bool {
	for _, a := range n.Actions {
		if a.ID == id {
			return true
		}
	}
	return false
}

// Settings › Location shows the network location's switch with the
// service it sends to, what assisted the receiver, which app uses the
// location in the background now, background use in the recent access,
// and for an app that asks for it the location all the time; App
// permissions shows each grant's precision and all the time.
func TestLocationRows(t *testing.T) {
	saved := locState
	defer func() { locState = saved }()
	p := &app{perms: []ui.PermEntry{
		{App: "com.phone.weather", Name: "Weather", Perm: ui.PermLocation, State: "granted", Approximate: true},
		{App: "com.phone.weather", Name: "Weather", Perm: ui.PermLocationBackground, State: "granted"},
		{App: "com.example.maps", Name: "Maps", Perm: ui.PermLocation, State: "granted"},
	}}
	err := json.Unmarshal([]byte(`{"on": true, "receiver": "modemmanager", "error": "modemmanager: the modem's GPS sent no NMEA in 30s", "approximate": ["com.phone.weather"],
		"using": ["com.example.maps", "com.phone.weather"], "using_background": ["com.phone.weather"],
		"recent": [{"app": "com.phone.weather", "name": "Weather", "at": 1795000000000, "bg_at": 1795000000000}, {"app": "com.example.maps", "name": "Maps", "at": 1795000000000}],
		"network": {"provider": "http", "host": "geo.example.net", "on": true},
		"assistance": {"modem": "/m/0", "supl": "supl.example.net:7275", "injected": 30000}}`), &locState.locationInfo)
	if err != nil {
		t.Fatal(err)
	}
	s := p.locationScreen()
	if n := node(s, "loc_net"); !strings.Contains(n.Subtitle, "geo.example.net") || !hasAction(n, "toggle") {
		t.Fatalf("the network location's switch: %+v", n)
	}
	weather, maps := node(s, "lp:com.phone.weather"), node(s, "lp:com.example.maps")
	if weather.Trailing != tr.T("Allowed all the time") || !hasAction(weather, "always") || !strings.Contains(weather.Subtitle, tr.T("Approximate location")) {
		t.Fatalf("%+v", weather)
	}
	if hasAction(maps, "always") || strings.Contains(maps.Subtitle, tr.T("Approximate location")) {
		t.Fatalf("an app that does not ask for all the time: %+v", maps)
	}
	if r := node(s, "rec:com.phone.weather"); !strings.Contains(r.Subtitle, strings.TrimSpace(tr.T("in the background at %s", ""))) {
		t.Fatalf("background use: %+v", r)
	}
	if bg, fg := node(s, "use:com.phone.weather"), node(s, "use:com.example.maps"); !strings.Contains(bg.Subtitle, tr.T("in the background")) || strings.Contains(fg.Subtitle, tr.T("in the background")) {
		t.Fatalf("in use now: %+v, %+v", bg, fg)
	}
	if !strings.Contains(texts(s), "supl.example.net:7275") {
		t.Fatalf("no A-GNSS line:\n%s", texts(s))
	}
	if !strings.Contains(texts(s), tr.T("Receiver: the modem's GPS")+" · modemmanager: the modem's GPS sent no NMEA") {
		t.Fatalf("no receiver's error:\n%s", texts(s))
	}
	locState.Network.On = false
	if n := node(p.locationScreen(), "loc_net"); n.Subtitle != tr.T("Off: only satellites place the phone") {
		t.Fatalf("%+v", n)
	}
	locState.Network.Provider = ""
	if n := node(p.locationScreen(), "loc_net"); n.ID != "" {
		t.Fatal("a switch for a service the phone does not have")
	}

	if r := node(p.locationScreen(), "rec:com.example.maps"); !hasAction(r, ui.ActionOpen) {
		t.Fatalf("a record that does not open: %+v", r)
	}

	sub, actions := locationPermRow(p.perms[0], "com.phone.weather", nil)
	if !strings.Contains(sub, tr.T("Approximate location")) || len(actions) != 1 || actions[0].ID != "approx" {
		t.Fatalf("%q %+v", sub, actions)
	}
	if _, actions := locationPermRow(p.perms[1], "com.phone.weather", nil); len(actions) != 2 || actions[0].ID != "granted" || actions[1].ID != "denied" {
		t.Fatalf("%+v", actions)
	}
}

// A record opens its page: the app's location permission with its choices,
// kept there, then each use the latest first, in the foreground or the
// background; the parent's requests by remote management are a record of
// their own, with no permission to change.
func TestLocationRecord(t *testing.T) {
	saved := locState
	others := make(chan ui.Msg, 16)
	p, _, reqs := fakeShellWith(t, others)
	t.Cleanup(func() {
		done := make(chan bool)
		p.a.Post(func() { locState = saved; close(done) })
		<-done
	})
	at := func(day, h, m int) int64 { return time.Date(2020, 1, day, h, m, 0, 0, sdk.Zone()).UnixMilli() }
	raw := fmt.Sprintf(`{"on": true, "recent": [
		{"app": "com.example.maps", "name": "Maps", "at": %d, "bg_at": %d, "uses": [{"from": %d, "to": %d}, {"from": %d, "to": %d, "bg": true}, {"from": %d, "to": %d}]},
		{"app": "family", "name": "mum@example.com", "at": %d, "bg_at": %d, "uses": [{"from": %d, "to": %d, "bg": true}], "system": "family"}]}`,
		at(3, 0, 1), at(2, 23, 59), at(2, 14, 2), at(2, 14, 5), at(2, 23, 59), at(3, 0, 1), at(3, 0, 1), at(3, 0, 1),
		at(2, 9, 0), at(2, 9, 0), at(2, 9, 0), at(2, 9, 0))
	pages := make(chan ui.Screen, 16)
	go func() {
		for m := range others {
			if m.T == ui.MsgPush && m.Screen != nil && strings.HasPrefix(m.Screen.ID, "locuse:") {
				pages <- *m.Screen
			}
		}
	}()
	got := make(chan [3]ui.Screen)
	p.a.Post(func() {
		locState.locationInfo = locationInfo{}
		if err := json.Unmarshal([]byte(raw), &locState.locationInfo); err != nil {
			t.Error(err)
		}
		p.perms = []ui.PermEntry{{App: "com.example.maps", Name: "Maps", Perm: ui.PermLocation, State: "granted"}}
		got <- [3]ui.Screen{p.locationScreen(), p.locUsesScreen("com.example.maps"), p.locUsesScreen(locFamily)}
	})
	s := <-got
	if r := node(s[0], "rec:com.example.maps"); !strings.HasPrefix(r.Subtitle, "in the background at 01-02 23:59 · Uses: 3 · com.example.maps") {
		t.Fatalf("the app's record: %+v", r)
	}
	if r := node(s[0], "rec:family"); r.Title != "Remote management" || r.Subtitle != "Asked by mum@example.com" || !hasAction(r, ui.ActionOpen) {
		t.Fatalf("the parent's requests: %+v", r)
	}
	var uses []string
	for _, n := range s[1].Body {
		if strings.HasPrefix(n.ID, "u:") {
			uses = append(uses, n.Title+" "+n.Subtitle)
		}
	}
	want := []string{"01-03 00:01 In the foreground", "01-02 23:59–01-03 00:01 In the background", "01-02 14:02–14:05 In the foreground"}
	if s[1].Title != "Maps" || !hasAction(node(s[1], "lp:com.example.maps"), "denied") || strings.Join(uses, "|") != strings.Join(want, "|") {
		t.Fatalf("the app's page %q: permission %+v, uses %q, want %q", s[1].Title, node(s[1], "lp:com.example.maps"), uses, want)
	}
	if n := node(s[2], "u:0"); s[2].Title != "Remote management" || n.Subtitle != "Sent to mum@example.com" || strings.Contains(fmt.Sprint(s[2].Body), "lp:") {
		t.Fatalf("the parent's page: %+v", s[2])
	}

	p.a.Post(func() {
		p.action(sdk.ActionEvent{Screen: "location", Node: "rec:com.example.maps", Action: ui.ActionOpen})
	})
	select {
	case pg := <-pages:
		if pg.ID != "locuse:com.example.maps" {
			t.Fatalf("opened %s", pg.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the record's page did not open")
	}
	p.a.Post(func() {
		p.action(sdk.ActionEvent{Screen: "locuse:com.example.maps", Node: "lp:com.example.maps", Action: "denied"})
	})
	select {
	case m := <-reqs:
		var args ui.PermSetArgs
		if err := json.Unmarshal(m.Args, &args); err != nil || m.Cap != ui.CapPermSet || args != (ui.PermSetArgs{App: "com.example.maps", Perm: ui.PermLocation, State: "denied"}) {
			t.Fatalf("sent %s %s", m.Cap, m.Args)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the permission was not changed from the record's page")
	}
}
