package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Developer options is listed under Developer mode only while that is on;
// its page has both switches as the system reports them, and says what
// holds now and why the computer's hold let go.
func TestDevOptionsRowAndPage(t *testing.T) {
	i18ntest.SetLang(t, "en")
	var p app
	more := groupPrefix + "more"
	listed := func() bool {
		s, _ := p.groupScreen(more)
		for _, n := range s.Body {
			if n.ID == "devoptions" {
				return true
			}
		}
		return false
	}
	if _, ok := p.row("devoptions"); ok || listed() {
		t.Fatal("Developer options listed with developer mode off")
	}
	if err := json.Unmarshal([]byte(`{"settings": {"developer_mode": true}, "developer": {"stay_awake": false, "usb_awake": true, "usb_awake_holds": true, "usb_awake_below": 15}}`), &p.s); err != nil {
		t.Fatal(err)
	}
	if !listed() || groupOf("devoptions") != more {
		t.Fatal("Developer options not listed in developer mode")
	}
	if n, _ := p.row("devoptions"); n.Subtitle != "Keeps the phone awake: uses more battery" {
		t.Errorf("the row: %+v", n)
	}
	s := p.devOptionsScreen()
	stay, usb := node(s, ui.SettingStayAwake), node(s, ui.SettingUSBAwake)
	if stay.Role != ui.RoleSwitch || stay.Checked || usb.Role != ui.RoleSwitch || !usb.Checked {
		t.Fatalf("the switches: %+v %+v", stay, usb)
	}
	if usb.Subtitle != "On now: the trusted computer keeps the phone awake" {
		t.Errorf("holding: %q", usb.Subtitle)
	}
	if deep := node(s, ui.SettingNoDeepStandby); deep.Role != ui.RoleSwitch || deep.Checked || !strings.Contains(deep.Subtitle, "light standby") {
		t.Errorf("No deep standby: %+v", deep)
	}
	p.s.Developer.NoDeepStandby = true
	if deep := node(p.devOptionsScreen(), ui.SettingNoDeepStandby); !deep.Checked {
		t.Errorf("No deep standby on: %+v", deep)
	}
	p.s.Developer.USBAwakeHolds, p.s.Developer.USBAwakeLow = false, true
	if usb := node(p.devOptionsScreen(), ui.SettingUSBAwake); usb.Subtitle != "Not now: the battery is below 15%" {
		t.Errorf("let go on a low battery: %q", usb.Subtitle)
	}
	p.s.Developer.USBAwake = false
	if usb := node(p.devOptionsScreen(), ui.SettingUSBAwake); !strings.Contains(usb.Subtitle, "below 15%") || strings.HasPrefix(usb.Subtitle, "Not now") {
		t.Errorf("off: %q", usb.Subtitle)
	}
	if n, _ := p.row("devoptions"); n.Subtitle != "Nothing keeps the phone awake" {
		t.Errorf("the row with both off: %q", n.Subtitle)
	}
}

// The switches send 1 and 0 as pressed, kept at once.
func TestDevOptionsToggle(t *testing.T) {
	p, _, reqs := fakeShell(t)
	ready := make(chan struct{})
	p.a.Post(func() {
		p.s.Settings.DeveloperMode = true
		close(ready)
	})
	<-ready
	for _, key := range []string{ui.SettingStayAwake, ui.SettingUSBAwake, ui.SettingNoDeepStandby} {
		for _, want := range []float64{1, 0} {
			p.a.Post(func() {
				p.action(sdk.ActionEvent{Screen: "devoptions", Node: key, Action: "toggle"})
			})
		wait:
			for {
				select {
				case m := <-reqs:
					if m.Cap != ui.CapSettingsSet {
						continue
					}
					var args ui.SettingArgs
					if err := json.Unmarshal(m.Args, &args); err != nil || args.Key != key || args.Value != want {
						t.Fatalf("sent %s, want %s %v", m.Args, key, want)
					}
					p.a.Post(func() { p.sets = nil })
					break wait
				case <-time.After(3 * time.Second):
					t.Fatalf("nothing sent for %s %v", key, want)
				}
			}
		}
	}
}

// The computers allowed to log in to the developer account are listed as
// the system reports them, by name and fingerprint, only where the phone
// has the account, and above Allow OEM unlocking, which the selftest finds
// from the end of the page; revoking them asks first, then sends the key
// once and shows none.
func TestDevOptionsComputers(t *testing.T) {
	i18ntest.SetLang(t, "en")
	var p app
	if err := json.Unmarshal([]byte(`{"settings": {"developer_mode": true}, "developer": {}}`), &p.s); err != nil {
		t.Fatal(err)
	}
	if n := node(p.devOptionsScreen(), ui.SettingDevKeysRevoke); n.ID != "" {
		t.Fatalf("listed without the account: %+v", n)
	}
	if err := json.Unmarshal([]byte(`{"developer": {"computers": [{"name": "carlos@laptop", "fingerprint": "SHA256:AAAA"}, {"name": "", "fingerprint": "SHA256:BBBB"}]}}`), &p.s); err != nil {
		t.Fatal(err)
	}
	s := p.devOptionsScreen()
	if a, b := node(s, "devkey-0"), node(s, "devkey-1"); a.Title != "carlos@laptop" || a.Subtitle != "SHA256:AAAA" || b.Title != "A computer" || b.Subtitle != "SHA256:BBBB" {
		t.Fatalf("the computers: %+v %+v", a, b)
	}
	revoke := node(s, ui.SettingDevKeysRevoke)
	if len(revoke.Actions) != 1 || revoke.Actions[0].ID != "revoke" || revoke.Actions[0].Confirm == "" {
		t.Fatalf("revoke: %+v", revoke)
	}
	if err := json.Unmarshal([]byte(`{"developer": {"oem_unlock": {"allowed": false}}}`), &p.s); err != nil {
		t.Fatal(err)
	}
	if b := p.devOptionsScreen().Body; b[len(b)-2].ID != ui.SettingOEMUnlock {
		t.Errorf("right above the problem reports: %+v", b[len(b)-2])
	}
	if err := json.Unmarshal([]byte(`{"developer": {"computers": []}}`), &p.s); err != nil {
		t.Fatal(err)
	}
	if n := node(p.devOptionsScreen(), ui.SettingDevKeysRevoke); n.Subtitle != "No computer may log in" || len(n.Actions) != 0 {
		t.Fatalf("none allowed: %+v", n)
	}

	p2, _, reqs := fakeShell(t)
	ready := make(chan struct{})
	p2.a.Post(func() {
		_ = json.Unmarshal([]byte(`{"settings": {"developer_mode": true}, "developer": {"computers": [{"name": "a", "fingerprint": "SHA256:AAAA"}]}}`), &p2.s)
		close(ready)
	})
	<-ready
	p2.a.Post(func() {
		p2.action(sdk.ActionEvent{Screen: "devoptions", Node: ui.SettingDevKeysRevoke, Action: "revoke"})
	})
wait:
	for {
		select {
		case m := <-reqs:
			if m.Cap != ui.CapSettingsSet {
				continue
			}
			var args ui.SettingArgs
			if err := json.Unmarshal(m.Args, &args); err != nil || args.Key != ui.SettingDevKeysRevoke {
				t.Fatalf("sent %s", m.Args)
			}
			break wait
		case <-time.After(3 * time.Second):
			t.Fatal("nothing sent")
		}
	}
	got := make(chan int)
	p2.a.Post(func() { got <- len(*p2.s.Developer.Computers) })
	if n := <-got; n != 0 {
		t.Errorf("%d computers listed after revoking", n)
	}
}

// Keypad lock offers the screen off after 10 and 30 minutes, which say in
// the row's menu that they cost battery, as the row and the Battery page
// do while one is chosen.
func TestLongScreenOffCostsBattery(t *testing.T) {
	i18ntest.SetLang(t, "en")
	var p app
	p.s.ScreenOffChoices = []int{15, 30, 60, 120, 300, 600, 1800}
	n := node(p.lockScreen(), ui.SettingScreenOff)
	if got := choices(t, n); got != "30 s: 15 s [30 s] 1 min 2 min 5 min 10 min, uses more battery 30 min, uses more battery" {
		t.Errorf("the menu: %q", got)
	}
	if n.Subtitle != "" {
		t.Errorf("the default says %q", n.Subtitle)
	}
	p.s.Settings.ScreenOff = 1800
	if n := node(p.lockScreen(), ui.SettingScreenOff); n.Trailing != "30 min" || !strings.Contains(n.Subtitle, "more battery") {
		t.Errorf("30 minutes: %+v", n)
	}
	p.s.Settings.ScreenOff = 0
	hint := func() bool {
		for _, n := range p.batteryScreen().Body {
			if strings.HasPrefix(n.Text, "The screen goes off only after") {
				return true
			}
		}
		return false
	}
	if hint() {
		t.Error("the Battery page warns with the default timeout")
	}
	p.s.Settings.ScreenOff = 1800
	if !hint() {
		t.Error("no word on the Battery page with 30 minutes")
	}
}

// "Allow OEM unlocking" is on the page only where the system reports it
// (an frp partition); not offered while the anti-theft lock is on or in
// minor mode, saying why; a press asks the system for the other state
// without flipping the switch itself (the PIN comes first).
func TestDevOptionsOEMUnlock(t *testing.T) {
	i18ntest.SetLang(t, "en")
	var p app
	if err := json.Unmarshal([]byte(`{"settings": {"developer_mode": true}, "developer": {"usb_awake_below": 15}}`), &p.s); err != nil {
		t.Fatal(err)
	}
	if n := node(p.devOptionsScreen(), ui.SettingOEMUnlock); n.ID != "" {
		t.Fatalf("a switch without frp: %+v", n)
	}
	page := func(oem string) ui.Node {
		t.Helper()
		p.s = settings{}
		if err := json.Unmarshal([]byte(`{"settings": {"developer_mode": true}, "developer": {"oem_unlock": `+oem+`}}`), &p.s); err != nil {
			t.Fatal(err)
		}
		return node(p.devOptionsScreen(), ui.SettingOEMUnlock)
	}
	n := page(`{"allowed": false}`)
	if n.Role != ui.RoleSwitch || n.Checked || len(n.Actions) != 1 || !strings.Contains(n.Subtitle, "fastboot flashing unlock") || !strings.Contains(n.Subtitle, "PIN") {
		t.Fatalf("off: %+v", n)
	}
	if n := page(`{"allowed": true}`); !n.Checked || len(n.Actions) != 1 || !strings.HasPrefix(n.Subtitle, "On: ") {
		t.Errorf("on: %+v", n)
	}
	if n := page(`{"allowed": false, "theft": true}`); len(n.Actions) != 0 || n.Subtitle != "Not while the anti-theft lock is on: sign out of the Kario account first" {
		t.Errorf("under the anti-theft lock: %+v", n)
	}
	if n := page(`{"allowed": true, "theft": true}`); len(n.Actions) != 1 || !strings.Contains(n.Subtitle, "turn it off") {
		t.Errorf("on with the anti-theft lock: %+v", n)
	}
	if n := page(`{"allowed": false, "minor": true}`); len(n.Actions) != 0 || n.Subtitle != "Not in minor mode" {
		t.Errorf("minor mode: %+v", n)
	}
	if n := page(`{"allowed": false, "error": "/dev/sda6 (frp) is read-only; nothing written"}`); n.Subtitle != "Could not change it: /dev/sda6 (frp) is read-only; nothing written" {
		t.Errorf("a failure: %q", n.Subtitle)
	}

	p2, _, reqs := fakeShell(t)
	for _, allowed := range []bool{false, true} {
		ready := make(chan struct{})
		p2.a.Post(func() {
			p2.sets = nil
			_ = json.Unmarshal([]byte(fmt.Sprintf(`{"settings": {"developer_mode": true}, "developer": {"oem_unlock": {"allowed": %v}}}`, allowed)), &p2.s)
			close(ready)
		})
		<-ready
		p2.a.Post(func() { p2.action(sdk.ActionEvent{Screen: "devoptions", Node: ui.SettingOEMUnlock, Action: "toggle"}) })
	wait:
		for {
			select {
			case m := <-reqs:
				if m.Cap != ui.CapSettingsSet {
					continue
				}
				var args ui.SettingArgs
				if err := json.Unmarshal(m.Args, &args); err != nil || args.Key != ui.SettingOEMUnlock || (args.Value == 1) == allowed {
					t.Fatalf("allowed %v: sent %s", allowed, m.Args)
				}
				break wait
			case <-time.After(3 * time.Second):
				t.Fatalf("allowed %v: nothing sent", allowed)
			}
		}
		got := make(chan bool)
		p2.a.Post(func() { got <- node(p2.devOptionsScreen(), ui.SettingOEMUnlock).Checked })
		if <-got != allowed {
			t.Errorf("allowed %v: the switch flipped before the system answered", allowed)
		}
	}
}
