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

// Always-on and blocking on the profile's page (blocking only for the
// always-on one), the warning while it blocks, and the apps' page.
func TestVPNPolicyPages(t *testing.T) {
	defer func(saved ui.VPNState, loaded bool) { vpnState.VPNState, vpnState.loaded = saved, loaded }(vpnState.VPNState, vpnState.loaded)
	i18ntest.SetLang(t, "en")
	var p app
	vpnState.loaded = true
	vpnState.VPNState = ui.VPNState{Backend: "sim", AlwaysOn: "v1", KillSwitch: true, Blocking: true, Apps: ui.VPNAppsExcept,
		Profiles: []ui.VPNProfile{{ID: "v1", Name: "office", Endpoint: "192.0.2.77:51820", FullTunnel: true, State: ui.VPNConnecting}, {ID: "v2", Name: "home", Endpoint: "192.0.2.78:51820"}},
		AppList:  []ui.VPNApp{{ID: "com.phone.browser", Name: "Browser", Chosen: true}, {ID: "com.phone.store", Name: "Store"}}}
	s := p.vpnScreen()
	if !strings.Contains(texts(s), "Connections without VPN are blocked") {
		t.Fatalf("no warning: %q", texts(s))
	}
	if node(s, "vp:v1").Badge != "Always on" || node(s, "vp:v2").Badge != "" {
		t.Fatalf("badges: %+v", s.Body)
	}
	if n := node(s, "vpn-apps"); n.Subtitle != "All apps but 1" {
		t.Fatalf("apps: %+v", n)
	}
	if a := vpnToggle(vpnState.Profiles[0]); a.Label != "Disconnect" || !strings.Contains(a.Confirm, "always on") {
		t.Fatalf("disconnecting the always-on profile: %+v", a)
	}
	office := p.vpnProfileScreen("v1")
	if switchState(node(office, "always")) != "On" || switchState(node(office, "kill")) != "On" {
		t.Fatalf("office: %+v", office.Body)
	}
	home := p.vpnProfileScreen("v2")
	if switchState(node(home, "always")) != "Off" || node(home, "kill").ID != "" {
		t.Fatalf("home: %+v", home.Body)
	}
	apps := p.vpnAppsScreen()
	if node(apps, "apps:except").Badge != "Current" || node(apps, "apps:all").Badge != "" || switchState(node(apps, "app:com.phone.browser")) != "On" || switchState(node(apps, "app:com.phone.store")) != "Off" {
		t.Fatalf("apps page: %+v", apps.Body)
	}
	vpnState.Apps, vpnState.Blocking = ui.VPNAppsAll, false
	if apps := p.vpnAppsScreen(); node(apps, "app:com.phone.store").ID != "" || node(apps, "apps:all").Badge != "Current" {
		t.Fatalf("all apps: %+v", apps.Body)
	}
	if strings.Contains(texts(p.vpnScreen()), "blocked") || appsSummary() != "All apps" {
		t.Fatal("all apps, not blocking")
	}
}

// Where the phone cannot block connections without VPN (no per-app
// firewall), the switch says why and offers nothing to press; one turned on
// before is shown as not in force, on the VPN page too, and can be turned
// off.
func TestVPNKillSwitchNotInForce(t *testing.T) {
	defer func(saved ui.VPNState, loaded bool) { vpnState.VPNState, vpnState.loaded = saved, loaded }(vpnState.VPNState, vpnState.loaded)
	i18ntest.SetLang(t, "en")
	var p app
	why := "This phone has no per-app firewall (nftables in its kernel), which the block needs"
	vpnState.loaded = true
	vpnState.VPNState = ui.VPNState{Backend: "networkd", AlwaysOn: "v1", KillSwitchOff: why,
		Profiles: []ui.VPNProfile{{ID: "v1", Name: "office", Endpoint: "192.0.2.77:51820"}}}
	kill := node(p.vpnProfileScreen("v1"), "kill")
	if switchState(kill) != "Off" || kill.Subtitle != "Cannot be turned on: "+why || len(kill.Actions) != 0 {
		t.Fatalf("off, cannot be turned on: %+v", kill)
	}
	if strings.Contains(texts(p.vpnScreen()), "not blocked") {
		t.Fatalf("a warning with the switch off: %q", texts(p.vpnScreen()))
	}
	vpnState.KillSwitch = true
	kill = node(p.vpnProfileScreen("v1"), "kill")
	if kill.Trailing != "Not in force" || kill.Role != ui.RoleSwitch || !kill.Checked || kill.Subtitle != why || len(kill.Actions) != 1 {
		t.Fatalf("on, not in force: %+v", kill)
	}
	if s := texts(p.vpnScreen()); !strings.Contains(s, "Connections without VPN are not blocked: "+why) || strings.Contains(s, "are blocked") {
		t.Fatalf("the VPN page: %q", s)
	}
	vpnState.KillSwitchOff = ""
	if kill = node(p.vpnProfileScreen("v1"), "kill"); switchState(kill) != "On" || len(kill.Actions) != 1 {
		t.Fatalf("with the firewall: %+v", kill)
	}
}

// The pages' refresh asked for before a change was pressed, or while the
// system has not answered it, does not put the old state back: choosing
// all but the chosen apps took the apps away again under the next keys,
// so the store's switch was never pressed (QEMU, r93), and a press on an
// app switched it from the old value. An answer to an older press does not
// undo a newer one; a refresh asked for after the answers is shown.
func TestOldVPNLoadDoesNotUndoAChange(t *testing.T) {
	saved := vpnState
	t.Cleanup(func() { vpnState = saved })
	p, shell, reqs := fakeShell(t)
	r := answerer{t, shell, reqs}
	all := ui.VPNState{Backend: "networkd", AlwaysOn: "v1", KillSwitch: true, Apps: ui.VPNAppsAll,
		Profiles: []ui.VPNProfile{{ID: "v1", Name: "lan", State: ui.VPNConnected}},
		AppList:  []ui.VPNApp{{ID: "com.phone.store", Name: "Store"}}}
	except := all
	except.Apps = ui.VPNAppsExcept
	chosen := except
	chosen.AppList = []ui.VPNApp{{ID: "com.phone.store", Name: "Store", Chosen: true}}
	loaded := make(chan struct{}, 4)
	tick := func() { p.a.Post(func() { p.loadVPN(func() { p.refreshVPN(); loaded <- struct{}{} }) }) }
	press := func(node, action string) {
		p.a.Post(func() { p.action(sdk.ActionEvent{Screen: "vpnapps", Node: node, Action: action}) })
	}
	store := func() ui.Node {
		got := make(chan ui.Node)
		p.a.Post(func() { got <- node(p.vpnAppsScreen(), "app:com.phone.store") })
		return <-got
	}
	sent := func(m ui.Msg) bool {
		var args ui.VPNArgs
		if err := json.Unmarshal(m.Args, &args); err != nil || args.Chosen == nil {
			t.Fatalf("%s %s: %v", m.Cap, m.Args, err)
		}
		return *args.Chosen
	}
	p.a.Post(func() {
		vpnState.VPNState, vpnState.loaded = all, true
		// vpnSet writes into the app's list: the states above must not change under it
		vpnState.AppList = slices.Clone(all.AppList)
	})

	tick()
	old := r.next(ui.CapVPNList)
	press("apps:"+ui.VPNAppsExcept, "choose")
	choose := r.next(ui.CapVPNSet)
	r.answer(old, all)
	<-loaded
	if n := store(); n.ID == "" {
		t.Fatal("a refresh asked for before choosing all but the chosen apps took the apps away")
	}
	tick()
	r.answer(r.next(ui.CapVPNList), all)
	<-loaded
	if n := store(); n.ID == "" {
		t.Fatal("a refresh asked for before the system answered the choice took the apps away")
	}
	r.answer(choose, except)

	tick()
	old = r.next(ui.CapVPNList)
	press("app:com.phone.store", "toggle")
	on := r.next(ui.CapVPNSet)
	if !sent(on) {
		t.Fatal("the store's first press did not choose it")
	}
	r.answer(old, except)
	<-loaded
	if n := store(); switchState(n) != "On" {
		t.Fatalf("a refresh asked for before the press switched the store back: %+v", n)
	}
	press("app:com.phone.store", "toggle")
	off := r.next(ui.CapVPNSet)
	if sent(off) {
		t.Fatal("the store's second press chose it again, from the old value")
	}
	r.answer(on, chosen)
	time.Sleep(200 * time.Millisecond)
	if n := store(); switchState(n) != "Off" {
		t.Fatalf("the first press's answer undid the second press: %+v", n)
	}
	r.answer(off, except)
	time.Sleep(200 * time.Millisecond)
	tick()
	older := r.next(ui.CapVPNList)
	tick()
	r.answer(r.next(ui.CapVPNList), chosen)
	<-loaded
	if n := store(); switchState(n) != "On" {
		t.Fatalf("a refresh after the answers was not shown: %+v", n)
	}
	r.answer(older, except)
	<-loaded
	if n := store(); switchState(n) != "On" {
		t.Fatalf("an older refresh answered last replaced the newer one: %+v", n)
	}
}
