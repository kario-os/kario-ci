package main

import (
	"encoding/json"
	"testing"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// About phone opens at its top on every screen, the system's name and the
// Version row first: no row takes the focus, which a renderer scrolls to
// as the page opens (App crashes, the last row, scrolled them off a
// 480×640 screen). OK, the page's centre action, opens the crash list,
// which the last row counts.
func TestAboutOpensAtItsTop(t *testing.T) {
	r := newBackupPagesRig(t)
	var s ui.Screen
	r.onApp(func() {
		raw := `{"about":{"system":"Kario","version":"0.6.0","product":"Kario T9"},"imei":"860123456789014",
			"last_restart":{"reason":"normal"},"crashes":[{"name":"Notes","reason":"panic"},{"name":"Chat","reason":"panic"}]}`
		if err := json.Unmarshal([]byte(raw), &r.p.s); err != nil {
			t.Error(err)
		}
		s = r.p.aboutScreen()
	})
	noFocus(t, s)
	if s.Body[0].Text != "Kario" || s.Body[1].ID != "version" || s.Body[1].Trailing != "0.6.0" {
		t.Fatalf("the page starts with %+v, %+v", s.Body[0], s.Body[1])
	}
	if last := s.Body[len(s.Body)-1]; last.ID != "crashes" || last.Trailing != tr.T("%d records", 2) {
		t.Fatalf("the last row %+v", last)
	}
	var ok *ui.Action
	for i := range s.Actions {
		if s.Actions[i].ID == s.Center {
			ok = &s.Actions[i]
		}
	}
	if ok == nil || ok.Label != tr.T("Crashes") {
		t.Fatalf("OK runs %q of %+v", s.Center, s.Actions)
	}
	r.act(sdk.ActionEvent{Screen: "about", Action: ok.ID})
	r.wait("the crash list", func() bool {
		c := r.screens["crashes"]
		return r.top() == "crashes" && len(c.Body) == 2 && c.Body[0].Title == "Chat"
	})
}
