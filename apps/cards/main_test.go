package main

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/ui"
)

// testdata/hours.json: the line each language shows for these hours.
// The screen reader calls the name field what the line above it asks for.
func TestNameFieldSaysWhatItIs(t *testing.T) {
	for _, n := range nameScreen("Name the door card", "Door card 1").Body {
		if n.Kind == ui.KindInput && n.A11yLabel != tr.T("Card name") {
			t.Fatalf("the name field says %q", n.A11yLabel)
		}
	}
}

func TestUsualHoursLine(t *testing.T) {
	door := ui.NFCCardInfo{Kind: ui.NFCDoor, UID: "C3", Locked: true, Usual: []ui.NFCHours{
		{From: 8 * 60, To: 10 * 60}, {From: 12 * 60, To: 14 * 60}, {Weekend: true, From: 10*60 + 30, To: 11*60 + 30}}}
	raw, err := os.ReadFile("testdata/hours.json")
	if err != nil {
		t.Fatal(err)
	}
	var lines map[string]string
	if err := json.Unmarshal(raw, &lines); err != nil || len(lines) != 4 {
		t.Fatalf("testdata/hours.json: %v", err)
	}
	for lang, want := range lines {
		i18n.SetLang(lang)
		if got := cardLine(door); got != want {
			t.Errorf("%s: %q, want %q", lang, got, want)
		}
	}
	i18n.SetLang("en")
	door.Usual = nil
	if got := cardLine(door); got != "Door card · UID …C3" {
		t.Errorf("a door card never tapped: %q", got)
	}
	door.Locked = false
	if got := cardLine(door); got != "Door card · unlocked only · UID …C3" {
		t.Errorf("a door card kept for the phone unlocked: %q", got)
	}
	if got := cardLine(ui.NFCCardInfo{Kind: ui.NFCPayment, AppName: "Pay sample", LockedFixed: true}); got != "Payment card · Pay sample" {
		t.Errorf("a payment card: %q", got)
	}
	if got := cardLine(ui.NFCCardInfo{Kind: ui.NFCOther, AppName: "Pay sample", Locked: true}); got != "Pay sample · works with the screen off" {
		t.Errorf("the express transit card: %q", got)
	}
}

func TestHomeMarksAndActions(t *testing.T) {
	i18n.SetLang("en")
	p := &cards{loaded: true, st: ui.NFCState{Enabled: true, Express: "w/transit", DefaultPayment: "w", Cards: []ui.NFCCardInfo{
		{ID: "door:1", Name: "Home", Kind: ui.NFCDoor, UID: "C3"},
		{ID: "w/transit", Name: "Transit", Kind: ui.NFCOther, App: "w", AppName: "W", CanExpress: true},
		{ID: "w/pay", Name: "Pay", Kind: ui.NFCPayment, App: "w", AppName: "W", LockedFixed: true},
	}, PaymentApps: []ui.NFCApp{{ID: "w", Name: "W"}}}}
	s := p.home()
	acts := map[string][]string{}
	marks := map[string]string{}
	for _, n := range s.Body {
		for _, a := range n.Actions {
			acts[n.ID] = append(acts[n.ID], a.ID)
		}
		marks[n.ID] = n.Trailing
	}
	if marks["card:w/transit"] != "Express" || marks["card:w/pay"] != "Default" || marks["pay"] != "W" || marks["express"] != "Transit" {
		t.Fatalf("marks: %v", marks)
	}
	has := func(node, act string) bool {
		for _, a := range acts[node] {
			if a == act {
				return true
			}
		}
		return false
	}
	if !has("card:door:1", "rename") || !has("card:door:1", "delete") || has("card:w/pay", "delete") || !has("card:w/transit", "express") ||
		!has("card:door:1", "locked") || has("card:w/pay", "locked") {
		t.Fatalf("actions: %v", acts)
	}
	if p.loaded = false; len(p.home().Actions) != 0 {
		t.Fatal("a phone without NFC offers to add a door card")
	}
}

// A card in the secure element shows as the same card on the host does:
// its line, its mark and its options, the switch for the screen off and
// the phone locked among them (for it, the switch sets its route's power
// states).
func TestSECardLikeAnyOther(t *testing.T) {
	i18n.SetLang("en")
	row := func(se bool) ui.Node {
		c := ui.NFCCardInfo{ID: "w/transit", Name: "Transit", Kind: ui.NFCOther, App: "w", AppName: "W", CanExpress: true, Locked: true, SE: se}
		p := &cards{loaded: true, st: ui.NFCState{Enabled: true, Express: c.ID, Cards: []ui.NFCCardInfo{c}}}
		for _, n := range p.home().Body {
			if n.ID == "card:"+c.ID {
				return n
			}
		}
		t.Fatal("no row for the card")
		return ui.Node{}
	}
	host, se := row(false), row(true)
	if !reflect.DeepEqual(host, se) {
		t.Fatalf("on the host %+v, in the element %+v", host, se)
	}
	locked := false
	for _, a := range se.Actions {
		locked = locked || a.ID == "locked" && a.Label == "Only with the phone unlocked"
	}
	if se.Subtitle != "W · works with the screen off" || se.Trailing != "Express" || !locked {
		t.Fatalf("the card in the element: %+v", se)
	}
}

// On a phone whose NFC only reads, the pack says readers do not see the
// cards.
func TestHomeReadOnly(t *testing.T) {
	i18n.SetLang("en")
	note := "This phone's NFC only reads: readers do not see these cards"
	for _, ro := range []bool{false, true} {
		p := &cards{loaded: true, st: ui.NFCState{Enabled: true, ReadOnly: ro}}
		shown := false
		for _, n := range p.home().Body {
			shown = shown || n.Title == note || n.Text == note
		}
		if shown != ro {
			t.Errorf("read-only %v: note shown %v", ro, shown)
		}
	}
}
