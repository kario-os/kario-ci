package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Lift to wake's row is on Display and brightness only where the phone
// has an accelerometer, and says so where it is simulated; OK switches
// it, kept at once, and the system is told.
func TestLiftToWakeRow(t *testing.T) {
	p, _, reqs := fakeShell(t)
	got := make(chan []ui.Node)
	row := func() *ui.Node {
		p.a.Post(func() {
			s, _ := p.groupScreen(groupPrefix + "display")
			got <- s.Body
		})
		for _, n := range <-got {
			if n.ID == ui.SettingLiftToWake {
				return &n
			}
		}
		return nil
	}
	if r := row(); r != nil {
		t.Fatalf("a phone without an accelerometer has the row: %+v", r)
	}
	p.a.Post(func() {
		_ = json.Unmarshal([]byte(`{"accelerometer": {"simulated": false}}`), &p.s)
	})
	r := row()
	if r == nil || r.Title != "Lift to wake" || r.Subtitle != "Lifting the phone from lying flat lights the screen" || r.Role != ui.RoleSwitch || r.Checked {
		t.Fatalf("the row on a phone with an accelerometer: %+v", r)
	}
	for _, on := range []bool{true, false} {
		p.a.Post(func() {
			p.action(sdk.ActionEvent{Screen: groupPrefix + "display", Node: ui.SettingLiftToWake, Action: "toggle"})
		})
		select {
		case m := <-reqs:
			var args ui.SettingArgs
			if err := json.Unmarshal(m.Args, &args); err != nil || m.Cap != ui.CapSettingsSet || args.Key != ui.SettingLiftToWake || (args.Value == 1) != on {
				t.Fatalf("switched to %v: sent %s %s", on, m.Cap, m.Args)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("switched to %v: nothing sent", on)
		}
		if r := row(); r == nil || r.Checked != on {
			t.Fatalf("switched to %v: the row shows %+v", on, r)
		}
		p.a.Post(func() { p.sets = nil })
	}
	p.a.Post(func() {
		_ = json.Unmarshal([]byte(`{"accelerometer": {"simulated": true}}`), &p.s)
	})
	if r := row(); r == nil || r.Subtitle != "Lifting the phone from lying flat lights the screen" {
		t.Fatalf("a simulated accelerometer, lift to wake off: %+v", r)
	}
	p.a.Post(func() { p.s.Settings.LiftToWake = true })
	if r := row(); r == nil || r.Subtitle != "Simulated accelerometer: this machine has none" {
		t.Fatalf("a simulated accelerometer, lift to wake on: %+v", r)
	}
}
