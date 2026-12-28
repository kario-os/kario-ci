package main

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// A flip's Settings has the Flip page after Sound, with Open to answer and
// Close to end call as the Shell has them; a phone without a lid has
// neither the page nor the switches, and its top stays as it was.
func TestFlipRows(t *testing.T) {
	i18ntest.SetLang(t, "en")
	var p app
	rootLinesAsked(t)
	top := func() []string {
		var ids []string
		for _, n := range p.root().Body {
			ids = append(ids, n.ID)
		}
		return ids
	}
	if ids := top(); slices.Contains(ids, flipGroup) {
		t.Errorf("a phone without a lid lists the Flip page: %q", ids)
	}
	for _, id := range []string{ui.SettingLidAnswer, ui.SettingLidHangup} {
		if _, ok := p.row(id); ok {
			t.Errorf("a phone without a lid has the row %q", id)
		}
	}
	if err := json.Unmarshal([]byte(`{"lid_answer": true, "lid_hangup": false}`), &p.s); err != nil {
		t.Fatal(err)
	}
	ids := top()
	if i := slices.Index(ids, flipGroup); i < 1 || ids[i-1] != "sound" {
		t.Errorf("the Flip page is not after Sound: %q", ids)
	}
	s, _ := p.groupScreen(flipGroup)
	var rows []ui.Node
	for _, n := range s.Body {
		if n.ID == ui.SettingLidAnswer || n.ID == ui.SettingLidHangup {
			rows = append(rows, n)
		}
	}
	if len(rows) != 2 || rows[0].Title != "Open to answer" || !rows[0].Checked || rows[0].Role != ui.RoleSwitch ||
		rows[1].Title != "Close to end call" || rows[1].Checked || rows[1].Role != ui.RoleSwitch {
		t.Errorf("the Flip page's switches: %+v", rows)
	}
}

// The switches send 0 and 1 as pressed, as the other switches do.
func TestFlipToggles(t *testing.T) {
	p, _, reqs := fakeShell(t)
	ready := make(chan struct{})
	p.a.Post(func() {
		answer, hangup := true, true
		p.s.LidAnswer, p.s.LidHangup = &answer, &hangup
		close(ready)
	})
	<-ready
	for _, key := range []string{ui.SettingLidAnswer, ui.SettingLidHangup} {
		for _, want := range []float64{0, 1} {
			p.a.Post(func() {
				p.action(sdk.ActionEvent{Screen: flipGroup, Node: key, Action: "toggle"})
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
