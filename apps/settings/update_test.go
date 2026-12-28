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

// With an incremental bundle chosen (system.update's available.delta), the
// size shown is the delta's, never the full bundle's alone.
func TestUpdateSize(t *testing.T) {
	i18ntest.SetLang(t, "en")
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
	i18ntest.SetLang(t, "en")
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
// full, a document with a paragraph to each line. Without notes there is
// nothing to open.
func TestUpdateNotes(t *testing.T) {
	i18ntest.SetLang(t, "en")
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
	if s.Title != "What's new in 0.8.0" || len(s.Body) != 1 || s.Body[0].Kind != ui.KindDoc || s.Body[0].Text != "Faster start\n\nFixes for calls on Wi-Fi" {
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
	i18ntest.SetLang(t, "en")
	var p app
	raw := `{"supported": true, "version": "0.8.0", "slot": "b", "state": "idle", "updated": {"version": "0.8.0", "notes": "Faster start\nFixes"}}`
	if err := json.Unmarshal([]byte(raw), &p.upd); err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, node := range p.updateScreen().Body {
		if node.Kind == ui.KindText || node.Kind == ui.KindDoc {
			texts = append(texts, node.Text)
		}
	}
	if got := strings.Join(texts, "|"); !strings.Contains(got, "Updated to 0.8.0|Faster start\n\nFixes") {
		t.Fatalf("the page says %q", got)
	}
}

// Release notes are Markdown: a line of text is a paragraph, a list's or
// a table's rows stay together, a fenced block (a diagram) stays as it
// is; the offer's row shows the first line of text, not a heading's
// marks or a fence.
func TestNotesMarkdown(t *testing.T) {
	notes := "## Faster start\nCalls on Wi-Fi\n- one\n- two\n| a | b |\n|---|---|\n| 1 | 2 |\nAfter\n```mermaid\nmindmap\n  root((New))\n    Calls\n```\nEnd"
	want := "## Faster start\n\nCalls on Wi-Fi\n\n- one\n- two\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\nAfter\n\n```mermaid\nmindmap\n  root((New))\n    Calls\n```\nEnd"
	if got := notesMarkdown(notes); got != want {
		t.Fatalf("notes:\n%s\nwant:\n%s", got, want)
	}
	if got := notesHeadline("```mermaid\npie\n```\n# Kario 0.8\nmore"); got != "Kario 0.8" {
		t.Fatalf("headline %q", got)
	}
}

// A version held for this phone's turn in a staged rollout: the page has
// a row to the rollout, whose page draws it on a timeline; an offer
// rolling out shows it under its release notes.
func TestUpdateRollout(t *testing.T) {
	i18ntest.SetLang(t, "en")
	var p app
	raw := `{"supported": true, "version": "0.7.0", "slot": "a", "state": "idle", "held": "This version is rolling out in stages (10%); this device's turn has not come yet",
		"rollout": {"version": "0.8.0", "share": 10, "turn": 38}}`
	if err := json.Unmarshal([]byte(raw), &p.upd); err != nil {
		t.Fatal(err)
	}
	var row *ui.Node
	for _, node := range p.updateScreen().Body {
		if node.ID == "rollout" {
			row = &node
		}
	}
	if row == nil || row.Subtitle != "10% of phones so far; this phone by 38%" || len(row.Actions) != 1 {
		t.Fatalf("rollout row %+v", row)
	}
	s := p.rolloutScreen()
	if len(s.Body) != 1 || s.Body[0].Kind != ui.KindDoc || !strings.Contains(s.Body[0].Text, "This phone's turn comes by 38%") ||
		!strings.Contains(s.Body[0].Text, "```mermaid\ntimeline\n  title Rollout of 0.8.0\n  10% : Now\n  38% : This phone\n  100% : Every phone\n```") {
		t.Fatalf("rollout page %+v", s.Body)
	}
	raw = `{"supported": true, "version": "0.7.0", "slot": "a", "state": "idle", "available": {"version": "0.8.0"}, "rollout": {"version": "0.8.0", "share": 10, "turn": 4}}`
	p.upd = update{}
	if err := json.Unmarshal([]byte(raw), &p.upd); err != nil {
		t.Fatal(err)
	}
	for _, node := range p.updateScreen().Body {
		if node.ID == "rollout" {
			t.Fatal("a rollout row beside the offer")
		}
	}
	n := p.notesScreen()
	if len(n.Body) != 2 || n.Body[0].Kind != ui.KindSection || !strings.Contains(n.Body[1].Text, "this phone among them") || !strings.Contains(n.Body[1].Text, "  4% : This phone\n  10% : Now") {
		t.Fatalf("notes of an offer rolling out: %+v", n.Body)
	}
}

// An automatic install that stopped part way: the page says why it waits
// (the shell's words), and still offers the update to install now.
func TestUpdatePaused(t *testing.T) {
	i18ntest.SetLang(t, "en")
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
	i18ntest.SetLang(t, "en")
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
	i18ntest.SetLang(t, "en")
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

// A new system on trial that did not pass its health check: the page says
// so in the shell's words, once, also when an install was refused for it.
func TestUpdateTrialFailed(t *testing.T) {
	i18ntest.SetLang(t, "en")
	said := "The new system did not pass its check after the restart; the phone restarts by itself while not in use to try it again, and goes back to the previous system if it keeps failing"
	for _, c := range []struct {
		raw  string
		want int
	}{
		{`{"supported": true, "version": "0.8.0", "slot": "b", "state": "idle", "trial_failed": "` + said + `"}`, 1},
		{`{"supported": true, "version": "0.8.0", "slot": "b", "state": "failed", "error": "` + said + `", "trial_failed": "` + said + `"}`, 1},
		{`{"supported": true, "version": "0.8.0", "slot": "b", "state": "idle"}`, 0},
	} {
		var p app
		if err := json.Unmarshal([]byte(c.raw), &p.upd); err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, node := range p.updateScreen().Body {
			if node.Kind == ui.KindText && strings.Contains(node.Text, said) {
				n++
			}
		}
		if n != c.want {
			t.Errorf("%s: said %d times, want %d", c.raw, n, c.want)
		}
	}
}

// The system running not yet marked good (good another slot than the one
// running): the Running row says it is on trial, and the page which slot
// the phone goes back to if it fails; the offer has no Install now or
// Resume, which the shell refuses then, only Install tonight, whose night
// waits for it. Once it failed its check the shell's words say what
// happens instead. Without good, or good the slot running, none of it.
func TestUpdateOnTrial(t *testing.T) {
	i18ntest.SetLang(t, "en")
	failed := "The new system did not pass its check after the restart; the phone restarts by itself while not in use to try it again, and goes back to the previous system if it keeps failing"
	offer := `, "available": {"version": "0.9.0", "size": 136314880}}`
	for _, c := range []struct {
		raw                  string
		trial, back, install bool
	}{
		{`{"supported": true, "version": "0.8.0", "slot": "b", "good": "a", "state": "idle"` + offer, true, true, false},
		{`{"supported": true, "version": "0.8.0", "slot": "b", "good": "a", "state": "idle", "paused": "Paused.", "paused_by_user": true` + offer, true, true, false},
		{`{"supported": true, "version": "0.8.0", "slot": "b", "good": "a", "state": "idle", "trial_failed": "` + failed + `"` + offer, true, false, false},
		{`{"supported": true, "version": "0.8.0", "slot": "b", "good": "b", "state": "idle"` + offer, false, false, true},
		{`{"supported": true, "version": "0.8.0", "slot": "b", "state": "idle"` + offer, false, false, true},
	} {
		var p app
		if err := json.Unmarshal([]byte(c.raw), &p.upd); err != nil {
			t.Fatal(err)
		}
		s := p.updateScreen()
		slot, _ := nodeOf(s, "slot")
		o, _ := nodeOf(s, "available")
		trial := slot.Trailing == "System slot B (on trial)"
		back := updateSays(s, "the phone goes back to System slot A")
		if install := hasAction(o, ui.UpdateInstall); trial != c.trial || back != c.back || install != c.install || !hasAction(o, ui.UpdateTonight) {
			t.Errorf("%s:\nrunning %q, says where it goes back %v, the offer's actions %+v", c.raw, slot.Trailing, back, o.Actions)
		}
	}
}

// While the system running is on trial the page refreshes, and Install now
// comes once it is marked good; it used to refresh only while installing,
// and kept the offer without it until opened again.
func TestUpdateTrialEnds(t *testing.T) {
	p, shell, reqs := fakeShell(t)
	r := answerer{t, shell, reqs}
	trial := updateFrom(t, `{"supported": true, "version": "0.8.0", "slot": "b", "good": "a", "state": "idle", "available": {"version": "0.9.0"}}`)
	showUpdate(p, trial)
	p.a.Post(p.pollUpdate)
	m := r.next(ui.CapSystemUpdate)
	if a := updateActionOf(t, m); a != ui.UpdateStatus {
		t.Fatalf("refreshed with %q", a)
	}
	r.answer(m, json.RawMessage(`{"supported": true, "version": "0.8.0", "slot": "b", "good": "b", "state": "idle", "available": {"version": "0.9.0"}}`))
	s := updateWhen(t, p, "the refresh's answer", func() bool { return !p.updPolling })
	if o, _ := nodeOf(s, "available"); !hasAction(o, ui.UpdateInstall) {
		t.Fatalf("marked good, the offer's actions are %+v", o.Actions)
	}
	p.a.Post(p.pollUpdate)
	select {
	case m := <-reqs:
		t.Fatalf("refreshed again, neither installing nor on trial: %s %s", m.Cap, m.Args)
	case <-time.After(300 * time.Millisecond):
	}
}

// An action's reply that is not system.update's state (each action's reply
// is today; one may answer something else): the page asks for the state.
// Taken for the state, it read as a device that cannot update online.
func TestUpdateReplyNotAState(t *testing.T) {
	p, shell, reqs := fakeShell(t)
	r := answerer{t, shell, reqs}
	tonight := updateFrom(t, `{"supported": true, "version": "0.7.0", "slot": "a", "good": "a", "state": "idle", "install_tonight": true,
		"night_note": "Installs tonight between 02:00 and 05:00", "available": {"version": "0.8.0"}}`)
	showUpdate(p, tonight)
	p.a.Post(func() { p.action(sdk.ActionEvent{Screen: "update", Action: ui.UpdateCancelTonight}) })
	m := r.next(ui.CapSystemUpdate)
	if a := updateActionOf(t, m); a != ui.UpdateCancelTonight {
		t.Fatalf("cancel tonight pressed, %q sent", a)
	}
	r.answer(m, map[string]bool{"ok": true})
	m = r.next(ui.CapSystemUpdate)
	if a := updateActionOf(t, m); a != ui.UpdateStatus {
		t.Fatalf("after a reply that is not the state, %q sent", a)
	}
	s := updateWhen(t, p, "the reply", func() bool { return p.updActing == "" })
	if _, ok := nodeOf(s, "available"); !ok || updateSays(s, "cannot update online") {
		t.Fatalf("before the state came, the page is %+v", s.Body)
	}
	r.answer(m, json.RawMessage(`{"supported": true, "version": "0.7.0", "slot": "a", "good": "a", "state": "idle", "available": {"version": "0.8.0"}}`))
	s = updateWhen(t, p, "the state", func() bool { return !p.upd.InstallTonight })
	if o, _ := nodeOf(s, "available"); !hasAction(o, ui.UpdateTonight) || updateSays(s, "cannot update online") {
		t.Fatalf("the state after cancelling: %+v", s.Body)
	}
}

// Restart pressed: while the system takes the restart, and once it has
// (the phone going down), the page says it restarts and has no Restart to
// press again; before, the answer put Restart back until the phone went
// off. A restart the system refused leaves Restart to try again, and so
// does the page opened anew.
func TestUpdateRestartTaken(t *testing.T) {
	p, shell, reqs := fakeShell(t)
	r := answerer{t, shell, reqs}
	installed := `{"supported": true, "version": "0.7.0", "slot": "a", "good": "a", "pending": "b", "state": "installed"}`
	showUpdate(p, updateFrom(t, installed))
	restart := func(s ui.Screen) bool {
		return slices.ContainsFunc(s.Actions, func(a ui.Action) bool { return a.ID == ui.UpdateReboot })
	}
	press := func() ui.Msg {
		p.a.Post(func() { p.action(sdk.ActionEvent{Screen: "update", Action: ui.UpdateReboot}) })
		m := r.next(ui.CapSystemUpdate)
		if a := updateActionOf(t, m); a != ui.UpdateReboot {
			t.Fatalf("restart pressed, %q sent", a)
		}
		return m
	}
	idle := func() bool { return p.updActing == "" }

	m := press()
	if err := shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: "The phone could not restart just now; the update stays installed. Try again in a moment."}); err != nil {
		t.Fatal(err)
	}
	if s := updateWhen(t, p, "the refusal", idle); !restart(s) || s.Busy {
		t.Fatalf("the restart refused: busy %v, actions %+v", s.Busy, s.Actions)
	}

	m = press()
	if s := updateWhen(t, p, "the press", func() bool { return true }); restart(s) || !s.Busy {
		t.Fatalf("while the system takes the restart: busy %v, actions %+v", s.Busy, s.Actions)
	}
	r.answer(m, json.RawMessage(installed))
	if s := updateWhen(t, p, "the restart taken", idle); restart(s) || !s.Busy || !updateSays(s, "Restarting…") {
		t.Fatalf("the restart taken: busy %v, actions %+v, %+v", s.Busy, s.Actions, s.Body)
	}

	p.a.Post(p.openUpdate)
	r.answer(r.next(ui.CapSystemUpdate), json.RawMessage(installed))
	if s := updateWhen(t, p, "the page opened anew", func() bool { return p.a.Top() == "update" }); !restart(s) || updateSays(s, "Restarting…") {
		t.Fatalf("opened anew: actions %+v, %+v", s.Actions, s.Body)
	}
}

func updateFrom(t *testing.T, raw string) update {
	t.Helper()
	var u update
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

func updateActionOf(t *testing.T, m ui.Msg) string {
	t.Helper()
	var a ui.UpdateArgs
	if err := json.Unmarshal(m.Args, &a); err != nil {
		t.Fatal(err)
	}
	return a.Action
}

func updateSays(s ui.Screen, text string) bool {
	return slices.ContainsFunc(s.Body, func(n ui.Node) bool { return n.Kind == ui.KindText && strings.Contains(n.Text, text) })
}

// showUpdate puts u on System update, open, as the system's answer would.
func showUpdate(p *app, u update) {
	onLoop(p, func() bool { p.upd, p.updatePage = u, true; return true })
}

// updateWhen waits up to 2 s for done, looked at on the app's loop, and
// returns the update page as the app draws it then.
func updateWhen(t *testing.T, p *app, what string, done func() bool) ui.Screen {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		s := onLoop(p, func() *ui.Screen {
			if !done() {
				return nil
			}
			s := p.updateScreen()
			return &s
		})
		if s != nil {
			return *s
		}
	}
	t.Fatalf("%s: not there after 2 s", what)
	return ui.Screen{}
}
