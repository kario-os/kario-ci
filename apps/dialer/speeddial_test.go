package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// A key held on the standby screen ("speed:<number>") calls its number at
// once, over the main page with nothing typed; during a call it opens New
// call with the number rather than holding the call. Before, the link did
// nothing.
func TestSpeedDialLink(t *testing.T) {
	d, f := newTest()
	d.query = "555"
	d.link("speed:13800000001")
	if len(f.stack) != 2 || f.stack[0].ID != "main" || f.top().ID != "call" || d.query != "" ||
		!strings.Contains(text(f.top()), "13800000001") {
		t.Fatalf("speed dial: %d pages, top %q %q, typed %q", len(f.stack), f.top().ID, text(f.top()), d.query)
	}
	if r := f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil); r.args.(ui.DialArgs).Number != "13800000001" {
		t.Errorf("dialled %+v", r.args)
	}
	d.callEvent(ui.TelCall{ID: "c1", Number: "13800000001", Dir: "out", State: "active", Connected: 1})
	d.link("speed:13800000002")
	if top := f.top(); top.ID != screenAdd || top.Body[1].Value != "13800000002" {
		t.Fatalf("during a call: top %q %+v", top.ID, top.Body)
	}
	for _, r := range f.reqs {
		if r.cap == ui.CapTelDial {
			t.Errorf("dialled during a call: %+v", r.args)
		}
	}
}

// Options › Speed dial lists the keys 2 to 9 as the system keeps them: OK
// on a key puts the contact picked there, x frees it, and the page follows
// a change made in Contacts.
func TestSpeedDialPage(t *testing.T) {
	d, f := newTest()
	if !hasAction(f.top(), "speeddial") {
		t.Fatalf("main page actions %+v", f.top().Actions)
	}
	ann := ui.SpeedDial{Key: "2", ID: "1", Name: "Ann", Number: "1001"}
	bob := ui.SpeedDial{Key: "3", ID: "2", Name: "Bob", Number: "2001"}
	f.answers = map[string]any{ui.CapContactsSpeedDial: []ui.SpeedDial{ann}}
	d.action(sdkAction("main", "speeddial"))
	top := f.top()
	if top.ID != screenSpeed || len(top.Body) != len(ui.SpeedDialKeys)+1 || top.Body[0].Title != "Ann" || top.Body[0].Subtitle != "1001" ||
		top.Body[1].Title != tr.T("Not set") || top.Body[1].Actions[0].Label != tr.T("Choose") {
		t.Fatalf("speed dial page %q: %+v", top.ID, top.Body)
	}

	set := sdkAction(screenSpeed, "sd-set")
	set.Node = "sd:3"
	d.action(set)
	f.answer(t, ui.CapContactsPick, nil, errors.New(ui.ErrCancelled))
	for _, r := range f.reqs {
		if r.cap == ui.CapContactsSpeedDial {
			t.Fatalf("a cancelled pick assigned %+v", r.args)
		}
	}
	d.action(set)
	f.answer(t, ui.CapContactsPick, ui.Contact{Name: "Bob", Number: "2001"}, nil)
	r := f.answer(t, ui.CapContactsSpeedDial, []ui.SpeedDial{ann, bob}, nil)
	if args := r.args.(ui.SpeedDialArgs); args != (ui.SpeedDialArgs{Key: "3", Number: "2001"}) {
		t.Errorf("assigned %+v", args)
	}
	if top := f.top(); top.Body[1].Title != "Bob" || f.toasts[len(f.toasts)-1] != tr.T("Speed dial %s: %s", "3", "Bob") {
		t.Errorf("after assigning: %+v, toasts %q", top.Body[1], f.toasts)
	}

	free := sdkAction(screenSpeed, "sd-clear")
	free.Node = "sd:2"
	d.action(free)
	r = f.answer(t, ui.CapContactsSpeedDial, []ui.SpeedDial{bob}, nil)
	if args := r.args.(ui.SpeedDialArgs); args != (ui.SpeedDialArgs{Key: "2"}) {
		t.Errorf("removed %+v", args)
	}
	if top := f.top(); top.Body[0].Title != tr.T("Not set") || f.toasts[len(f.toasts)-1] != tr.T("Speed dial %s removed", "2") {
		t.Errorf("after removing: %+v, toasts %q", top.Body[0], f.toasts)
	}

	d.event(ui.EventContacts, "")
	f.answer(t, ui.CapContactsSpeedDial, []ui.SpeedDial{ann, bob}, nil)
	if top := f.top(); top.Body[0].Title != "Ann" {
		t.Errorf("after a change in Contacts: %+v", top.Body[0])
	}
	f.Pop()
	d.popped(screenSpeed)
	d.event(ui.EventContacts, "")
	for _, r := range f.reqs {
		if r.cap == ui.CapContactsSpeedDial {
			t.Errorf("read the keys with their page closed")
		}
	}
}

// Ann and Bea share a number and the picker chose Bea: the key is asked
// for Bea by her ID, which the system's picker gives this app. Before, it
// was asked by the number alone, and the system put on it the first
// contact with that number.
func TestSpeedDialPickSharedNumber(t *testing.T) {
	d, f := newTest()
	f.answers = map[string]any{ui.CapContactsSpeedDial: []ui.SpeedDial{}}
	d.action(sdkAction("main", "speeddial"))
	set := sdkAction(screenSpeed, "sd-set")
	set.Node = "sd:2"
	d.action(set)
	f.answer(t, ui.CapContactsPick, ui.Contact{ID: "c7", Name: "Bea", Number: "2001", Numbers: []ui.ContactNumber{{Number: "2001"}}}, nil)
	bea := ui.SpeedDial{Key: "2", ID: "c7", Name: "Bea", Number: "2001"}
	r := f.answer(t, ui.CapContactsSpeedDial, []ui.SpeedDial{bea}, nil)
	if args := r.args.(ui.SpeedDialArgs); args != (ui.SpeedDialArgs{Key: "2", ID: "c7", Number: "2001"}) {
		t.Errorf("asked for %+v", args)
	}
	if top := f.top(); top.Body[0].Title != "Bea" || f.toasts[len(f.toasts)-1] != tr.T("Speed dial %s: %s", "2", "Bea") {
		t.Errorf("after assigning: %+v, toasts %q", top.Body[0], f.toasts)
	}
}

// A key the Shell did not keep for want of space (its write error, as it
// passes it on) has the system say so: its sentence, nothing more once its
// dialog said it, the app's own sentence where the system cannot say; the
// key stays as it was. Another refusal says why, as before. Before,
// "Failed: Not saved: write …: no space left on device".
func TestSpeedDialNotKeptStorageFull(t *testing.T) {
	const said = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again."
	full := &sdk.CallError{Cap: ui.CapContactsSpeedDial, Reason: "Not saved: write /var/lib/phone/shell/speed_dial.json.tmp: no space left on device"}
	own := tr.T("The phone's storage is full, so the change was not saved. Free some space in Settings › My device › Storage, then try again.")
	d, f := newTest()
	f.answers = map[string]any{ui.CapContactsSpeedDial: []ui.SpeedDial{}}
	d.action(sdkAction("main", "speeddial"))
	for _, tc := range []struct {
		what   string
		err    error
		full   ui.StorageFullRes
		refuse error
		want   []string
	}{
		{"the system's sentence", full, ui.StorageFullRes{Text: said}, nil, []string{said}},
		{"the dialog shown", full, ui.StorageFullRes{Shown: true, Text: said}, nil, nil},
		{"an older system", full, ui.StorageFullRes{}, errors.New(`unknown capability "storage.full": not served`), []string{own}},
		{"refused otherwise", &sdk.CallError{Cap: ui.CapContactsSpeedDial, Reason: "No contact has the number 2001"}, ui.StorageFullRes{}, nil,
			[]string{tr.T("Failed: %v", "No contact has the number 2001")}},
	} {
		f.toasts, f.called = nil, nil
		f.answers = map[string]any{ui.CapStorageFull: tc.full}
		f.refuse = map[string]error{ui.CapStorageFull: tc.refuse}
		set := sdkAction(screenSpeed, "sd-set")
		set.Node = "sd:2"
		d.action(set)
		f.answer(t, ui.CapContactsPick, ui.Contact{ID: "c1", Name: "Ann", Number: "2001"}, nil)
		f.answer(t, ui.CapContactsSpeedDial, nil, tc.err)
		asked := slices.ContainsFunc(f.called, func(r fakeReq) bool { return r.cap == ui.CapStorageFull })
		if top := f.top(); !slices.Equal(f.toasts, tc.want) || top.Body[0].Title != tr.T("Not set") || asked != (tc.err == full) {
			t.Errorf("%s: toasts %q, want %q; key 2 %q, storage.full asked %v", tc.what, f.toasts, tc.want, top.Body[0].Title, asked)
		}
	}
}
