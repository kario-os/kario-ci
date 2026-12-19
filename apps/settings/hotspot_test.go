package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

func node(s ui.Screen, id string) ui.Node {
	for _, n := range s.Body {
		if n.ID == id {
			return n
		}
	}
	return ui.Node{}
}

// switchState is what a switch row shows, "On" or "Off"; "" for a row that
// is no switch, or that also says its state in words.
func switchState(n ui.Node) string {
	if n.Role != ui.RoleSwitch || n.Trailing != "" {
		return ""
	}
	return onOff(n.Checked)
}

func texts(s ui.Screen) string {
	var b strings.Builder
	for _, n := range s.Body {
		b.WriteString(n.Text + "\n")
	}
	return b.String()
}

// The page shows the switch, the name and the password as the Shell
// reports them, the devices while it is on and what it shares; Wi-Fi's
// line says why it is off.
func TestHotspotPage(t *testing.T) {
	defer func(saved ui.HotspotState, loaded bool) { hsState.HotspotState, hsState.loaded = saved, loaded }(hsState.HotspotState, hsState.loaded)
	i18ntest.SetLang(t, "en")
	var p app
	hsState.HotspotState = ui.HotspotState{Backend: "iwd", SSID: "Kario-1A2B", Passphrase: "abcdefgh23"}
	hsState.loaded = true
	s := p.hotspotScreen()
	if n := node(s, "hs_on"); switchState(n) != "Off" || n.Subtitle != "Shares the phone's connection with other devices over Wi-Fi" {
		t.Fatalf("off: %+v", n)
	}
	if node(s, "hs_name").Trailing != "Kario-1A2B" || node(s, "hs_pass").Trailing != "abcdefgh23" {
		t.Fatalf("name and password: %+v", s.Body)
	}
	if p.hotspotSummary() != "Off" {
		t.Fatalf("summary %q", p.hotspotSummary())
	}

	hsState.Enabled = true
	if n := node(p.hotspotScreen(), "hs_on"); n.Subtitle != "Turning on…" {
		t.Fatalf("switched, not started: %+v", n)
	}
	hsState.Started, hsState.Clients, hsState.Upstream = true, 2, "wwan0"
	s = p.hotspotScreen()
	if n := node(s, "hs_on"); switchState(n) != "On" || n.Subtitle != "Connected devices: 2" {
		t.Fatalf("on: %+v", n)
	}
	if !strings.Contains(texts(s), "use the phone's connection (wwan0)") || p.hotspotSummary() != "On · Kario-1A2B" {
		t.Fatalf("sharing: %q, summary %q", texts(s), p.hotspotSummary())
	}
	hsState.Upstream = ""
	if !strings.Contains(texts(p.hotspotScreen()), "Nothing to share yet") {
		t.Fatalf("nothing to share: %q", texts(p.hotspotScreen()))
	}
	p.wifi = ui.WifiState{Backend: "iwd"}
	if got := p.wifiSummary(); got != "Off while the personal hotspot is on" {
		t.Fatalf("Wi-Fi's line: %q", got)
	}

	hsState.HotspotState = ui.HotspotState{}
	if s := p.hotspotScreen(); len(s.Body) != 1 || !strings.Contains(texts(s), "no Wi-Fi") {
		t.Fatalf("no Wi-Fi: %+v", s.Body)
	}
	if pass := hotspotEdit("hotspotpass"); pass.Title != "Password" || node(pass, "v").Submit != "save" || node(pass, "v").Keyboard != "email" {
		t.Fatalf("password page: %+v", pass)
	}
}

// The options the access point has, the device limit, what the devices
// used and who they are; a phone whose access point cannot do more says
// so instead of offering it.
func TestHotspotOptionsPage(t *testing.T) {
	defer func(saved ui.HotspotState, loaded bool) { hsState.HotspotState, hsState.loaded = saved, loaded }(hsState.HotspotState, hsState.loaded)
	i18ntest.SetLang(t, "en")
	var p app
	hsState.loaded = true
	hsState.HotspotState = ui.HotspotState{Backend: "sim", Enabled: true, Started: true, SSID: "Kario-1A2B", Passphrase: "abcdefgh23",
		Security: ui.HotspotWPA2WPA3, Band: ui.HotspotBand5, MaxClients: 3, Clients: 2,
		Securities: []string{ui.HotspotWPA2, ui.HotspotWPA2WPA3, ui.HotspotWPA3}, CanHide: true, Bands: []string{ui.HotspotBand24, ui.HotspotBand5},
		Devices: []ui.HotspotDevice{{MAC: "02:4b:41:52:48:01", Name: "Pixel 7", Address: "192.168.43.2", Since: 1700000000}, {MAC: "02:4b:41:52:48:02", Since: 1700000060}},
		Usage:   ui.HotspotUsage{SessionDown: 2048, SessionUp: 1024, TodayDown: 4096, TodayUp: 1024}}
	s := p.hotspotScreen()
	if n := node(s, "hs_security"); n.Trailing != "WPA2/WPA3" || node(s, "hs_pass").Subtitle != "WPA2/WPA3" {
		t.Fatalf("security: %+v", n)
	}
	if switchState(node(s, "hs_hidden")) != "Off" || node(s, "hs_band").Trailing != "5 GHz" || node(s, "hs_max").Trailing != "3 devices" {
		t.Fatalf("options: %+v", s.Body)
	}
	if n := node(s, "hs_devices"); n.Subtitle != "2 of at most 3" {
		t.Fatalf("devices: %+v", n)
	}
	if n := node(s, "hs_usage"); n.Trailing != "3.0 KB" || n.Subtitle != "This session ↓2.0 KB ↑1.0 KB · Today ↓4.0 KB ↑1.0 KB" {
		t.Fatalf("usage: %+v", n)
	}
	d := p.hotspotDevicesScreen()
	if n := node(d, "hd:02:4b:41:52:48:01"); n.Title != "Pixel 7" || !strings.HasPrefix(n.Subtitle, "02:4b:41:52:48:01 · since ") || !strings.HasSuffix(n.Subtitle, " · 192.168.43.2") {
		t.Fatalf("a named device: %+v", n)
	}
	if n := node(d, "hd:02:4b:41:52:48:02"); n.Title != "Unnamed device" {
		t.Fatalf("a device without a name: %+v", n)
	}
	if cycle(hsState.Securities, ui.HotspotWPA3, false) != ui.HotspotWPA2 || cycle(hsState.Securities, ui.HotspotWPA2, true) != ui.HotspotWPA3 {
		t.Fatal("cycling the security")
	}
	hsState.HotspotState = ui.HotspotState{Backend: "iwd", SSID: "Kario-1A2B", Security: ui.HotspotWPA2, Band: ui.HotspotBand24,
		Securities: []string{ui.HotspotWPA2}, Bands: []string{ui.HotspotBand24}}
	s = p.hotspotScreen()
	for _, id := range []string{"hs_security", "hs_hidden", "hs_band"} {
		if node(s, id).ID != "" {
			t.Errorf("%s offered by an access point that cannot", id)
		}
	}
	if !strings.Contains(texts(s), "WPA2 only and cannot hide its name") || node(s, "hs_max").Trailing != "No limit" || node(s, "hs_devices").Subtitle != "The hotspot is off" {
		t.Fatalf("iwd: %q %+v", texts(s), s.Body)
	}
	if len(p.hotspotDevicesScreen().Body) != 2 {
		t.Fatal("devices while off")
	}
}

// The page's refresh asked for before the switch was pressed, answered
// after it, does not turn the hotspot back off, so a second press turns it
// off rather than on again; the first press's answer does not undo the
// second.
func TestOldHotspotLoadDoesNotUndoASwitch(t *testing.T) {
	p, shell, reqs := fakeShell(t)
	r := answerer{t, shell, reqs}
	off := ui.HotspotState{Backend: "sim", SSID: "Kario"}
	on := off
	on.Enabled = true
	loaded := make(chan struct{}, 1)
	enabled := func() bool {
		got := make(chan bool)
		p.a.Post(func() { got <- hsState.Enabled })
		return <-got
	}
	var sets []ui.Msg
	press := func() bool {
		p.a.Post(func() { p.action(sdk.ActionEvent{Screen: "hotspot", Node: "hs_on", Action: "toggle"}) })
		var args ui.HotspotArgs
		m := r.next(ui.CapHotspotSet)
		if err := json.Unmarshal(m.Args, &args); err != nil || args.Enabled == nil {
			t.Fatalf("%s: %v", m.Args, err)
		}
		sets = append(sets, m)
		return *args.Enabled
	}
	p.a.Post(func() { hsState.HotspotState, hsState.loaded = off, true })
	p.a.Post(func() { p.loadHotspot(func() { loaded <- struct{}{} }) })
	old := r.next(ui.CapHotspotState)
	if !press() {
		t.Fatal("the first press did not turn the hotspot on")
	}
	r.answer(old, off)
	<-loaded
	if !enabled() {
		t.Fatal("a refresh asked for before the press turned the hotspot back off")
	}
	if press() {
		t.Fatal("the second press turned the hotspot on again, from the old value")
	}
	r.answer(sets[0], on)
	time.Sleep(200 * time.Millisecond)
	if enabled() {
		t.Fatal("the first press's answer undid the second press")
	}
}

// The hotspot's state a test's radios got, which answerer.next answers
// with an empty one ("No Wi-Fi"), is not left to the tests after it.
func TestAnsweredHotspotStateNotLeft(t *testing.T) {
	loaded := hsState.loaded
	t.Run("answered", func(t *testing.T) {
		p, shell, reqs := fakeShell(t)
		r := answerer{t, shell, reqs}
		p.a.Post(func() { p.loadRadios(func() {}) })
		r.answer(r.next(ui.CapHotspotState), struct{}{})
		for end := time.Now().Add(2 * time.Second); !onLoop(p, func() bool { return hsState.loaded }); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the hotspot's answer was not taken")
			}
		}
	})
	if hsState.loaded != loaded {
		t.Fatalf("after the test the hotspot's state is loaded %v, before it %v", hsState.loaded, loaded)
	}
}

// Settings left on the hotspot's page when the daily limit turned the
// hotspot off: the notice refreshes that page. A second page pushed on top
// came after the keys pressed on the first and put the focus back on the
// switch, so the selftest's `/` menu that was to move to the switch pressed
// it (night pass 359). From another page the notice opens the page, and the
// row pressed twice before the answer opens it once.
func TestHotspotNoticeOnItsPage(t *testing.T) {
	others := make(chan ui.Msg, 64)
	p, shell, reqs := fakeShellWith(t, others)
	states := make(chan ui.Msg, 4)
	go func() {
		for m := range reqs {
			if m.Cap == ui.CapHotspotState {
				states <- m
				continue
			}
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: []byte("null")})
		}
	}()
	r := answerer{t: t, shell: shell}
	used := ui.HotspotState{Backend: "sim", SSID: "Kario", DailyLimit: 500 << 20, Usage: ui.HotspotUsage{LimitReached: true}}
	answer := func() {
		t.Helper()
		select {
		case m := <-states:
			r.answer(m, used)
		case <-time.After(5 * time.Second):
			t.Fatal("no hotspot.state asked for")
		}
	}
	// page is the next message for the hotspot's page.
	page := func() ui.Msg {
		t.Helper()
		for {
			select {
			case m := <-others:
				if m.Screen != nil && m.Screen.ID == "hotspot" {
					return m
				}
			case <-time.After(5 * time.Second):
				t.Fatal("nothing for the hotspot's page")
			}
		}
	}
	shown := func(m ui.Msg, want, what string) {
		t.Helper()
		if m.T != want {
			t.Fatalf("%s: %s, want %s", what, m.T, want)
		}
		on := node(*m.Screen, "hs_on")
		if node(*m.Screen, "hs_limit").Subtitle != "Today's limit is used up" || len(on.Actions) != 1 || on.Actions[0].Confirm == "" {
			t.Fatalf("%s: not the answer's page: %+v", what, m.Screen.Body)
		}
	}
	root := ui.Screen{ID: "root", Title: "Settings"}
	p.a.Post(func() {
		hsState.HotspotState, hsState.loaded, hsState.polling = ui.HotspotState{Backend: "sim", SSID: "Kario"}, true, true
		p.started = true
		p.a.Reset(root)
		p.push(p.hotspotScreen())
		p.openNotif(ui.NotifHotspotLimit)
	})
	if m := page(); m.T != ui.MsgPush {
		t.Fatalf("the page Settings was left on: %s", m.T)
	}
	answer()
	shown(page(), ui.MsgUpdate, "the notice on the page")

	p.a.Post(func() {
		p.a.Reset(root)
		p.openNotif(ui.NotifHotspotLimit)
	})
	answer()
	shown(page(), ui.MsgPush, "the notice on another page")

	p.a.Post(func() {
		p.a.Reset(root)
		for range 2 {
			p.action(sdk.ActionEvent{Screen: "root", Node: "hotspot", Action: ui.ActionOpen})
		}
	})
	answer()
	shown(page(), ui.MsgPush, "the row's first press")
	answer()
	shown(page(), ui.MsgUpdate, "the row's second press")
}
