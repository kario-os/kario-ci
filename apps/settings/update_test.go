package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/ui"
)

// With an incremental bundle chosen (system.update's available.delta), the
// size shown is the delta's, never the full bundle's alone.
func TestUpdateSize(t *testing.T) {
	i18n.SetLang("en")
	n := func(v int64) *int64 { return &v }
	for _, c := range []struct {
		full  int64
		delta *int64
		want  string
	}{
		{130 << 20, nil, "130.0 MB"},
		{130 << 20, n(7 << 20), "7.0 MB incremental (the full system is 130.0 MB)"},
		{0, n(7 << 20), "7.0 MB incremental"},
		{130 << 20, n(0), "Incremental"},
		{0, nil, ""},
	} {
		if got := offerSize(c.full, c.delta); got != c.want {
			t.Errorf("offerSize(%d, %v) = %q, want %q", c.full, c.delta, got, c.want)
		}
	}
	var p app
	raw := `{"supported": true, "version": "0.7.0", "slot": "a", "state": "idle",
		"available": {"version": "0.8.0", "size": 136314880, "notes": "Kario 0.8.0", "delta": {"from": "0.7.0", "size": 1572864, "url": "d.raucb"}}}`
	if err := json.Unmarshal([]byte(raw), &p.upd); err != nil {
		t.Fatal(err)
	}
	for _, node := range p.updateScreen().Body {
		if node.ID == "available" {
			if !strings.Contains(node.Subtitle, "1.5 MB incremental") {
				t.Fatalf("the offer reads %q", node.Subtitle)
			}
			return
		}
	}
	t.Fatal("no offer on the update page")
}

// While installing, the page says how far: a download tried again, an
// incremental bundle's operations (where it resumed), or RAUC's percent.
func TestInstallProgress(t *testing.T) {
	i18n.SetLang("en")
	for raw, want := range map[string]string{
		`{"state": "installing", "progress": {"percent": 40}}`:                                     "40% done",
		`{"state": "installing", "progress": {"percent": 40, "done": 52, "total": 83}}`:            "Operation 52 of 83",
		`{"state": "installing", "progress": {"done": 52, "total": 83, "resumed": 40}}`:            "Operation 52 of 83 (resumed at 40)",
		`{"state": "installing", "progress": {}, "retry": {"attempt": 1, "of": 3, "at": "14:05"}}`: "The download stopped; trying again at 14:05 (1 of 3)",
		`{"state": "installing", "progress": {"percent": 0}}`:                                      "",
	} {
		var u update
		if err := json.Unmarshal([]byte(raw), &u); err != nil {
			t.Fatal(err)
		}
		if got := installProgress(u); got != want {
			t.Errorf("%s: %q, want %q", raw, got, want)
		}
	}
}

// The offer shows the first line of its release notes; n opens them in
// full, a paragraph to each line. Without notes there is nothing to open.
func TestUpdateNotes(t *testing.T) {
	i18n.SetLang("en")
	var p app
	raw := `{"supported": true, "version": "0.7.0", "slot": "a", "state": "idle",
		"available": {"version": "0.8.0", "size": 136314880, "notes": "Faster start\n\nFixes for calls on Wi-Fi\n"}}`
	if err := json.Unmarshal([]byte(raw), &p.upd); err != nil {
		t.Fatal(err)
	}
	offer := func() ui.Node {
		for _, node := range p.updateScreen().Body {
			if node.ID == "available" {
				return node
			}
		}
		t.Fatal("no offer on the update page")
		return ui.Node{}
	}
	o := offer()
	if o.Subtitle != "Faster start · 130.0 MB" || len(o.Actions) != 3 || o.Actions[2].ID != "notes" || o.Actions[2].Key != "n" {
		t.Fatalf("offer %q, actions %+v", o.Subtitle, o.Actions)
	}
	s := p.notesScreen()
	if s.Title != "What's new in 0.8.0" || len(s.Body) != 2 || s.Body[0].Text != "Faster start" || s.Body[1].Text != "Fixes for calls on Wi-Fi" {
		t.Fatalf("notes page %q: %+v", s.Title, s.Body)
	}
	p.upd.Available.Notes = " "
	if o := offer(); len(o.Actions) != 2 || o.Subtitle != "130.0 MB" {
		t.Fatalf("without notes: %q, %+v", o.Subtitle, o.Actions)
	}
}

// The start after an update found its system good: the page says which
// version the phone now runs, with its release notes.
func TestUpdated(t *testing.T) {
	i18n.SetLang("en")
	var p app
	raw := `{"supported": true, "version": "0.8.0", "slot": "b", "state": "idle", "updated": {"version": "0.8.0", "notes": "Faster start\nFixes"}}`
	if err := json.Unmarshal([]byte(raw), &p.upd); err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, node := range p.updateScreen().Body {
		if node.Kind == ui.KindText {
			texts = append(texts, node.Text)
		}
	}
	if got := strings.Join(texts, "|"); !strings.Contains(got, "Updated to 0.8.0|Faster start|Fixes") {
		t.Fatalf("the page says %q", got)
	}
}

// An automatic install that stopped part way: the page says why it waits
// (the shell's words), and still offers the update to install now.
func TestUpdatePaused(t *testing.T) {
	i18n.SetLang("en")
	var p app
	raw := `{"supported": true, "version": "0.7.0", "slot": "a", "state": "idle", "paused": "The automatic update is paused during the call; it goes on afterwards",
		"available": {"version": "0.8.0", "size": 136314880}}`
	if err := json.Unmarshal([]byte(raw), &p.upd); err != nil {
		t.Fatal(err)
	}
	paused, offer := false, false
	for _, node := range p.updateScreen().Body {
		paused = paused || node.Text == p.upd.Paused || node.Title == p.upd.Paused
		offer = offer || node.ID == "available"
	}
	if !paused || !offer {
		t.Fatalf("paused shown %v, the offer %v", paused, offer)
	}
}

// While it installs, p pauses it; paused by the user, the offer's OK
// resumes it, with no question asked again.
func TestUpdateUserPause(t *testing.T) {
	i18n.SetLang("en")
	var p app
	if err := json.Unmarshal([]byte(`{"supported": true, "version": "0.7.0", "slot": "a", "state": "installing", "progress": {"percent": 40}}`), &p.upd); err != nil {
		t.Fatal(err)
	}
	pause := false
	for _, a := range p.updateScreen().Actions {
		pause = pause || a.ID == ui.UpdatePause && a.Key == "p"
	}
	if !pause {
		t.Fatalf("no pause while installing: %+v", p.updateScreen().Actions)
	}
	raw := `{"supported": true, "version": "0.7.0", "slot": "a", "state": "idle", "paused": "Paused. Resume to go on from where it stopped.", "paused_by_user": true,
		"available": {"version": "0.8.0", "size": 136314880}}`
	if err := json.Unmarshal([]byte(raw), &p.upd); err != nil {
		t.Fatal(err)
	}
	s := p.updateScreen()
	for _, a := range s.Actions {
		if a.ID == ui.UpdatePause {
			t.Fatal("pause offered while paused")
		}
	}
	for _, node := range s.Body {
		if node.ID == "available" {
			if a := node.Actions[0]; a.ID != "install" || a.Label != "Resume" || !a.Primary || a.Confirm != "" {
				t.Fatalf("paused, the offer's action is %+v", a)
			}
			return
		}
	}
	t.Fatal("no offer on the update page")
}

// Install tonight sits next to Install now; chosen, the page says when it
// installs (the shell's words), why last night did not, and t cancels it.
func TestUpdateTonight(t *testing.T) {
	i18n.SetLang("en")
	page := func(raw string) (ui.Screen, ui.Node, []string) {
		var p app
		if err := json.Unmarshal([]byte(raw), &p.upd); err != nil {
			t.Fatal(err)
		}
		s := p.updateScreen()
		var offer ui.Node
		var texts []string
		for _, node := range s.Body {
			if node.ID == "available" {
				offer = node
			}
			if node.Kind == ui.KindText {
				texts = append(texts, node.Text)
			}
		}
		return s, offer, texts
	}
	cancel := func(s ui.Screen) bool {
		for _, a := range s.Actions {
			if a.ID == ui.UpdateCancelTonight && a.Key == "t" {
				return true
			}
		}
		return false
	}
	s, o, _ := page(`{"supported": true, "version": "0.7.0", "slot": "a", "state": "idle", "available": {"version": "0.8.0", "size": 136314880}}`)
	if len(o.Actions) != 2 || o.Actions[0].Label != "Install now" || !o.Actions[0].Primary || o.Actions[1].ID != ui.UpdateTonight || o.Actions[1].Key != "t" || o.Actions[1].Confirm != "" {
		t.Fatalf("the offer's actions: %+v", o.Actions)
	}
	if cancel(s) {
		t.Fatal("cancel offered with nothing chosen for tonight")
	}

	note := "Installs tonight between 02:00 and 05:00, while charging on Wi-Fi that is not metered, then restarts."
	skipped := "The phone was not on the charger. Leave it charging tonight and the update installs then."
	s, o, texts := page(`{"supported": true, "version": "0.7.0", "slot": "a", "state": "idle", "install_tonight": true,
		"night_note": "` + note + `", "night_skipped": "` + skipped + `", "available": {"version": "0.8.0", "size": 136314880}}`)
	if len(o.Actions) != 1 || o.Actions[0].ID != "install" {
		t.Fatalf("chosen for tonight, the offer's actions: %+v", o.Actions)
	}
	if got := strings.Join(texts, "|"); !strings.Contains(got, note) || !strings.Contains(got, skipped) || !cancel(s) {
		t.Fatalf("chosen for tonight, the page says %q, actions %+v", got, s.Actions)
	}

	restart := "Restarts into the update tonight between 02:00 and 05:00 while the phone is not in use."
	s, _, texts = page(`{"supported": true, "version": "0.7.0", "slot": "a", "pending": "b", "state": "installed", "tonight": true, "install_tonight": true,
		"night_note": "` + restart + `"}`)
	if got := strings.Join(texts, "|"); !strings.Contains(got, restart) || strings.Contains(got, "It restarts tonight while") || !cancel(s) {
		t.Fatalf("installed for tonight, the page says %q, actions %+v", got, s.Actions)
	}
}
