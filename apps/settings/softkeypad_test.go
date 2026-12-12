package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// More settings has the 9-key pad switch where the system names it (a
// phone that types on its touchscreen), not on a phone with keys, whose
// pages stay as they were.
func TestSoftKeypadT9Row(t *testing.T) {
	defer i18n.SetLang("en")
	i18n.SetLang("en")
	var p app
	rootLinesAsked(t)
	more := groupPrefix + "more"
	summary := func() string {
		for _, n := range p.root().Body {
			if n.ID == more {
				return n.Subtitle
			}
		}
		return ""
	}
	if _, ok := p.row(ui.SettingSoftKeypadT9); ok {
		t.Error("a 9-key pad switch on a phone with keys")
	}
	s, _ := p.groupScreen(more)
	for _, n := range s.Body {
		if n.ID == ui.SettingSoftKeypadT9 {
			t.Error("the switch is on More settings of a phone with keys")
		}
	}
	if strings.Contains(summary(), "9-key") {
		t.Errorf("More settings' summary %q names the switch on a phone with keys", summary())
	}
	if err := json.Unmarshal([]byte(`{"soft_keypad_t9": true}`), &p.s); err != nil {
		t.Fatal(err)
	}
	n, ok := p.row(ui.SettingSoftKeypadT9)
	if !ok || n.Role != ui.RoleSwitch || !n.Checked || n.Title != "9-key pad on screen" || groupOf(n.ID) != more {
		t.Errorf("the switch: %+v (%v)", n, ok)
	}
	if !strings.Contains(summary(), "9-key pad on screen") {
		t.Errorf("More settings' summary %q", summary())
	}
}

// The switch sends 1 and 0 as pressed, kept at once as the other switches.
func TestSoftKeypadT9Toggle(t *testing.T) {
	p, _, reqs := fakeShell(t)
	ready := make(chan struct{})
	p.a.Post(func() {
		off := false
		p.s.SoftKeypadT9 = &off
		close(ready)
	})
	<-ready
	for _, want := range []float64{1, 0} {
		p.a.Post(func() {
			p.action(sdk.ActionEvent{Screen: groupPrefix + "more", Node: ui.SettingSoftKeypadT9, Action: "toggle"})
		})
	wait:
		for {
			select {
			case m := <-reqs:
				if m.Cap != ui.CapSettingsSet {
					continue
				}
				var args ui.SettingArgs
				if err := json.Unmarshal(m.Args, &args); err != nil || args.Key != ui.SettingSoftKeypadT9 || args.Value != want {
					t.Fatalf("sent %s, want %v", m.Args, want)
				}
				p.a.Post(func() { p.sets = nil })
				break wait
			case <-time.After(3 * time.Second):
				t.Fatalf("nothing sent for %v", want)
			}
		}
	}
}
