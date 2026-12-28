package main

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/kario-os/kario/i18n/i18ntest"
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
		i18ntest.SetLang(t, lang)
		if got := cardLine(door); got != want {
			t.Errorf("%s: %q, want %q", lang, got, want)
		}
	}
	i18ntest.SetLang(t, "en")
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

// A card in a secure element the NFC chip has no room for says so in its
// row, whatever kind it is, and what to do: move it up; in the other
// languages too.
func TestNoRoomLine(t *testing.T) {
	want := "No room in the NFC chip: move it up"
	for _, lang := range []string{"en", "zh-Hans", "zh-Hant", "es"} {
		i18ntest.SetLang(t, lang)
		for _, c := range []ui.NFCCardInfo{
			{Kind: ui.NFCOther, AppName: "Feiqian", SE: true, Locked: true, NoRoom: true},
			{Kind: ui.NFCPayment, AppName: "Bank", SE: true, LockedFixed: true, NoRoom: true},
		} {
			if got := cardLine(c); got != tr.T(want) || (lang == "en") != (got == want) {
				t.Errorf("%s, %+v: %q", lang, c, got)
			}
		}
	}
}

func TestHomeMarksAndActions(t *testing.T) {
	i18ntest.SetLang(t, "en")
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
	i18ntest.SetLang(t, "en")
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

// A card in an element behind a controller that can answer with the phone
// off offers the switch for it once the card answers locked, and its row
// says when it is on, in the other languages too; picking the option
// shows at once, and the card no longer answering locked turns it off.
func TestPowerOffLine(t *testing.T) {
	want := "%s · works with the phone off"
	c := ui.NFCCardInfo{ID: "w/transit", Name: "Transit", Kind: ui.NFCOther, App: "w", AppName: "W", SE: true, Locked: true, CanPowerOff: true, PowerOff: true}
	for _, lang := range []string{"en", "zh-Hans", "zh-Hant", "es"} {
		i18ntest.SetLang(t, lang)
		if got := cardLine(c); got != tr.T(want, "W") || (lang == "en") != (got == "W · works with the phone off") {
			t.Errorf("%s: %q", lang, got)
		}
	}
	i18ntest.SetLang(t, "en")
	option := func(c ui.NFCCardInfo) string {
		p := &cards{loaded: true, st: ui.NFCState{Enabled: true, Cards: []ui.NFCCardInfo{c}}}
		for _, n := range p.home().Body {
			for _, a := range n.Actions {
				if n.ID == "card:"+c.ID && a.ID == "poweroff" {
					return a.Label
				}
			}
		}
		return ""
	}
	if got := option(c); got != "Only while the phone is on" {
		t.Errorf("on: option %q", got)
	}
	off := c
	off.PowerOff = false
	if got, line := option(off), cardLine(off); got != "Works with the phone off" || line != "W · works with the screen off" {
		t.Errorf("off: option %q, line %q", got, line)
	}
	unlocked := off
	unlocked.Locked = false
	cannot := off
	cannot.CanPowerOff = false
	if option(unlocked) != "" || option(cannot) != "" {
		t.Error("the option offered for a card answering only unlocked, or a controller that cannot")
	}

	st := ui.NFCState{Cards: []ui.NFCCardInfo{off}}
	got, ok := nfcChanged(st, ui.NFCSetArgs{Key: ui.NFCSetPowerOff, Card: c.ID, On: true})
	if !ok || !got.Cards[0].PowerOff || st.Cards[0].PowerOff {
		t.Fatalf("turned on: %+v", got.Cards)
	}
	if got, ok = nfcChanged(got, ui.NFCSetArgs{Key: ui.NFCSetLocked, Card: c.ID, On: false}); !ok || got.Cards[0].PowerOff || got.Cards[0].Locked {
		t.Fatalf("no longer answering locked: %+v", got.Cards)
	}
}

// rowOf is the row id of s as its menu lists it: its trailing text, then
// its actions, the one in force in brackets, a primary one starred.
func rowOf(s ui.Screen, id string) string {
	for _, n := range s.Body {
		if n.ID != id {
			continue
		}
		var as []string
		for _, a := range n.Actions {
			x := a.ID + "=" + a.Label
			if a.Checked {
				x = "[" + x + "]"
			}
			if a.Primary {
				x += "*"
			}
			as = append(as, x)
		}
		return n.Trailing + ": " + strings.Join(as, " ")
	}
	return "no row " + id
}

// The default payment app's and the express transit card's rows are
// choice rows: OK opens their values beside the row, an action each, the
// one in force checked, none primary. With several payment apps and none
// the default, None leads, in force; an app comes once however its cards
// are ordered. With no payment app the row opens the page saying so; with
// more cards than the menu lists, a page of them, on the one in force.
func TestPaymentAndTransitChoiceRows(t *testing.T) {
	i18ntest.SetLang(t, "en")
	p := &cards{loaded: true, st: ui.NFCState{Enabled: true, DefaultPayment: "w", Express: "w/transit",
		PaymentApps: []ui.NFCApp{{ID: "w", Name: "W"}, {ID: "b", Name: "Bank"}, {ID: "w", Name: "W"}},
		Cards: []ui.NFCCardInfo{homeDoor,
			{ID: "w/transit", Name: "Transit", Kind: ui.NFCOther, App: "w", AppName: "W", CanExpress: true},
			{ID: "b/metro", Name: "Metro", Kind: ui.NFCOther, App: "b", AppName: "Bank", CanExpress: true}}}}
	for _, tc := range []struct{ row, want string }{
		{"pay", "W: [pay:w=W] pay:b=Bank"},
		{"express", "Transit: x:=None [x:w/transit=Transit] x:b/metro=Metro"},
	} {
		if got := rowOf(p.home(), tc.row); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.row, got, tc.want)
		}
	}
	p.st.DefaultPayment, p.st.Express = "", ""
	if got, want := rowOf(p.home(), "pay"), "None: [pay:=None] pay:w=W pay:b=Bank"; got != want {
		t.Errorf("no default of two apps: %q, want %q", got, want)
	}
	if got, want := rowOf(p.home(), "express"), "None: [x:=None] x:w/transit=Transit x:b/metro=Metro"; got != want {
		t.Errorf("no express card: %q, want %q", got, want)
	}

	p.st.PaymentApps = nil
	if got, want := rowOf(p.home(), "pay"), "None: "+ui.ActionOpen+"=Choose*"; got != want {
		t.Errorf("no payment app: %q, want %q", got, want)
	}
	if s := p.payScreen(); s.ID != "pay" || !shows(s, "No app has a payment card") {
		t.Errorf("no payment app, the page: %+v", s)
	}

	p.st.Express = "t/3"
	for i := range ui.ChoiceMenuMax {
		p.st.Cards = append(p.st.Cards, ui.NFCCardInfo{ID: fmt.Sprintf("t/%d", i), Name: fmt.Sprintf("Card %d", i), Kind: ui.NFCOther, CanExpress: true})
	}
	if got, want := rowOf(p.home(), "express"), "Card 3: "+ui.ActionOpen+"=Express transit card*"; got != want {
		t.Errorf("%d cards: %q, want %q", ui.ChoiceMenuMax+2, got, want)
	}
	s := p.expressScreen()
	if s.ID != "express" || s.Title != "Express transit card" || s.Focus != "x:t/3" || len(s.Body) != ui.ChoiceMenuMax+3 || s.Body[0].Title != "None" {
		t.Fatalf("%d cards, the page: %+v", ui.ChoiceMenuMax+2, s)
	}
}

// On a phone whose NFC only reads, the pack says readers do not see the
// cards.
func TestHomeReadOnly(t *testing.T) {
	i18ntest.SetLang(t, "en")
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
