package main

import (
	"strings"
	"testing"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Over Bluetooth: the idle page leads there, the device page lists the
// paired ones (or says to pair), and a move under way shows no code but
// the old phone's question, then each kind's count and why not all came.
func TestSwitchBluetoothPages(t *testing.T) {
	defer func(saved ui.SwitchState) { swState.SwitchState = saved }(swState.SwitchState)
	i18ntest.SetLang(t, "en")
	var p app
	swState.SwitchState = ui.SwitchState{State: ui.SwitchIdle}
	s := p.switchScreen()
	if node(s, "sw_bt").ID == "" || !strings.Contains(texts(s), "Nothing to install on the old phone") {
		t.Fatalf("idle: %+v", s.Body)
	}

	p.bt = ui.BTState{Backend: "sim", Enabled: true, Devices: []ui.BTDevice{{Name: "Kario headset", Address: "02:00:00:00:00:01"}}}
	if pick := p.btPickScreen(); node(pick, "swbt:02:00:00:00:00:01").ID != "" || !strings.Contains(texts(pick), "pair the old phone") || node(pick, "sw_bt_pair").ID == "" {
		t.Fatalf("nothing paired: %+v", pick.Body)
	}
	p.bt.Devices = append(p.bt.Devices, ui.BTDevice{Name: "Redmi Note 9", Address: "02:00:00:00:00:02", Paired: true})
	if n := node(p.btPickScreen(), "swbt:02:00:00:00:00:02"); n.Title != "Redmi Note 9" || len(n.Actions) != 1 || !n.Actions[0].Primary {
		t.Fatalf("paired: %+v", n)
	}

	swState.SwitchState = ui.SwitchState{State: ui.SwitchWaiting, Bluetooth: "Redmi Note 9", Progress: []ui.SwitchProgress{{Kind: ui.SwitchContacts}}}
	s = p.switchScreen()
	if !strings.Contains(texts(s), "Allow it on “Redmi Note 9”") || strings.Contains(texts(s), "Scan this code") || len(s.Actions) != 1 || s.Actions[0].ID != "sw_stop" {
		t.Fatalf("waiting: %q %+v", texts(s), s.Actions)
	}
	swState.SwitchState = ui.SwitchState{State: ui.SwitchReceiving, Bluetooth: "Redmi Note 9", Progress: []ui.SwitchProgress{
		{Kind: ui.SwitchContacts, Expected: 3, Stored: 2, Skipped: 1}, {Kind: ui.SwitchSMS, Note: ui.SwitchNoteRefused}}}
	s = p.switchScreen()
	if n := node(s, "sw_got:contacts"); n.Trailing != "3 of 3" || n.Subtitle != "1 already here" {
		t.Fatalf("contacts: %+v", n)
	}
	if n := node(s, "sw_got:sms"); n.Subtitle != "Not allowed on the old phone" {
		t.Fatalf("messages: %+v", n)
	}
	swState.SwitchState = ui.SwitchState{State: ui.SwitchIdle, Last: &ui.SwitchSummary{Ended: ui.SwitchEndedDone, Device: "iPhone 12",
		Added: []ui.SwitchProgress{{Kind: ui.SwitchContacts, Stored: 2}, {Kind: ui.SwitchSMS, Note: ui.SwitchNotePartial}}}}
	if n := node(p.switchScreen(), "sw_added:sms"); n.Trailing != "0" || n.Subtitle != "Only part of them came over Bluetooth" {
		t.Fatalf("summary: %+v", n)
	}
}

// Contacts merged into those of the same person count apart, under way
// and in the summary; with none merged the rows are as they were.
func TestSwitchMergedCounts(t *testing.T) {
	defer func(saved ui.SwitchState) { swState.SwitchState = saved }(swState.SwitchState)
	i18ntest.SetLang(t, "en")
	var p app
	swState.SwitchState = ui.SwitchState{State: ui.SwitchReceiving, Bluetooth: "Redmi Note 9", Progress: []ui.SwitchProgress{
		{Kind: ui.SwitchContacts, Expected: 6, Stored: 2, Merged: 2, Skipped: 1, Failed: 1}, {Kind: ui.SwitchCallLog, Expected: 2, Merged: 0, Stored: 2}}}
	s := p.switchScreen()
	if n := node(s, "sw_got:contacts"); n.Trailing != "6 of 6" || n.Subtitle != "2 merged · 1 already here · 1 failed" {
		t.Fatalf("contacts: %+v", n)
	}
	if n := node(s, "sw_got:call_log"); n.Trailing != "2 of 2" || n.Subtitle != "" {
		t.Fatalf("calls: %+v", n)
	}
	swState.SwitchState = ui.SwitchState{State: ui.SwitchIdle, Last: &ui.SwitchSummary{Ended: ui.SwitchEndedDone, Device: "Redmi Note 9",
		Added: []ui.SwitchProgress{{Kind: ui.SwitchContacts, Merged: 3}, {Kind: ui.SwitchCallLog, Stored: 2, Note: ui.SwitchNotePartial}}}}
	s = p.switchScreen()
	if n := node(s, "sw_added:contacts"); n.Trailing != "0" || n.Subtitle != "3 merged into contacts of the same person" {
		t.Fatalf("summary: %+v", n)
	}
	if n := node(s, "sw_added:call_log"); n.Subtitle != "Only part of them came over Bluetooth" {
		t.Fatalf("summary: %+v", n)
	}
	if switchCounts(0, 2, 0) != "2 already here" || switchCounts(1, 0, 0) != "1 merged" {
		t.Fatal(switchCounts(0, 2, 0), switchCounts(1, 0, 0))
	}
}

// The page's refresh asked for before Start receiving was pressed, or
// while the system has not answered it, does not put the idle page back
// over the one getting ready; the start's answer is shown. A refresh asked
// for before Stop, answered after it, does not bring the code back.
func TestOldSwitchLoadDoesNotUndoStarting(t *testing.T) {
	saved := swState
	t.Cleanup(func() { swState = saved })
	others := make(chan ui.Msg, 256)
	p, shell, reqs := fakeShellWith(t, others)
	r := answerer{t, shell, reqs}
	idle := ui.SwitchState{State: ui.SwitchIdle}
	waiting := ui.SwitchState{State: ui.SwitchWaiting, Code: "kario-switch:1", Wifi: "home"}
	const (
		ready = "Getting ready to receive…"
		scan  = "Scan this code with “Kario Switch” on the old phone"
	)
	tick := func() { p.a.Post(func() { p.loadSwitch(p.switchUpdate) }) }
	shown := func() string { return texts(shownAs(t, others, "switch")) }
	p.a.Post(func() {
		swState.SwitchState = idle
		p.push(p.switchScreen())
		swState.shown = swState.State
	})
	shown()

	tick()
	old := r.next(ui.CapSwitchState)
	p.a.Post(func() { p.action(sdk.ActionEvent{Screen: "switch", Action: "sw_start"}) })
	start := r.next(ui.CapSwitchStart)
	if s := shown(); !strings.Contains(s, ready) {
		t.Fatalf("pressed: %q", s)
	}
	r.answer(old, idle)
	if s := shown(); !strings.Contains(s, ready) {
		t.Fatalf("a refresh asked for before Start receiving put the idle page back: %q", s)
	}
	tick()
	r.answer(r.next(ui.CapSwitchState), idle)
	if s := shown(); !strings.Contains(s, ready) {
		t.Fatalf("a refresh asked for before the system answered the start put the idle page back: %q", s)
	}
	r.answer(start, waiting)
	if s := shown(); !strings.Contains(s, scan) {
		t.Fatalf("the start's answer: %q", s)
	}

	tick()
	old = r.next(ui.CapSwitchState)
	p.a.Post(func() { p.action(sdk.ActionEvent{Screen: "switch", Action: "sw_stop"}) })
	r.answer(r.next(ui.CapSwitchStop), idle)
	if s := shown(); strings.Contains(s, scan) {
		t.Fatalf("stopped: %q", s)
	}
	r.answer(old, waiting)
	if s := shown(); strings.Contains(s, scan) {
		t.Fatalf("a refresh asked for before Stop brought the code back: %q", s)
	}
}
