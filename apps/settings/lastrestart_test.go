package main

import (
	"encoding/json"
	"testing"
)

// About phone › Last restart: the reason the Shell's settings.get passes
// (hal/lastboot), a panic with its line; a reset or a power loss with
// what it does not tell, or the cause the PMIC proved; no row from a
// Shell without it.
func TestAboutLastRestart(t *testing.T) {
	p := &app{}
	if err := json.Unmarshal([]byte(`{"about":{"system":"Kario"},"crashes":[]}`), &p.s); err != nil {
		t.Fatal(err)
	}
	if n := node(p.aboutScreen(), "last_restart"); n.ID != "" {
		t.Fatalf("a row without a record: %+v", n)
	}
	for _, c := range []struct{ reason, summary, cause, shown, sub string }{
		{"panic", "Kernel panic - not syncing: sysrq triggered crash", "", tr.T("Kernel panic"), "Kernel panic - not syncing: sysrq triggered crash"},
		{"normal", "", "", tr.T("Normal"), ""},
		{"watchdog", "", "", tr.T("Watchdog"), ""},
		{"watchdog", "Kernel panic - not syncing: softlockup: hung tasks", "", tr.T("Watchdog"), "Kernel panic - not syncing: softlockup: hung tasks"},
		{"reset", "", "", tr.T("Reset (not shut down)"), tr.T("Cause unknown")},
		{"reset", "", "power-key", tr.T("Reset (not shut down)"), tr.T("The power key was held")},
		{"reset", "", "ps-hold", tr.T("Reset (not shut down)"), tr.T("The processor reset the phone: its watchdog, the firmware or a forced restart")},
		{"reset", "", "pmic-watchdog", tr.T("Reset (not shut down)"), tr.T("The power chip's watchdog")},
		{"reset", "", "a cause of a later Shell", tr.T("Reset (not shut down)"), tr.T("Cause unknown")},
		{"power-loss", "", "", tr.T("Power loss"), tr.T("Or a reset that did not keep the memory")},
		{"power-loss", "", "under-voltage", tr.T("Power loss"), tr.T("The battery ran out or was disconnected")},
		{"power-loss", "", "smpl", tr.T("Power loss"), tr.T("A brief power loss; the phone turned itself back on")},
	} {
		raw, _ := json.Marshal(map[string]any{"last_restart": map[string]any{"reason": c.reason, "summary": c.summary, "cause": c.cause, "boot": "b1"}})
		if err := json.Unmarshal(raw, &p.s); err != nil {
			t.Fatal(err)
		}
		s := p.aboutScreen()
		n := node(s, "last_restart")
		if n.Title != tr.T("Last restart") || n.Trailing != c.shown || n.Subtitle != c.sub {
			t.Fatalf("%s %s: %+v", c.reason, c.cause, n)
		}
		if last := s.Body[len(s.Body)-1]; last.ID != "crashes" {
			t.Fatalf("%s: the app crashes no longer last: %+v", c.reason, last)
		}
	}
}
