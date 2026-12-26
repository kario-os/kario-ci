package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// fakePages records what the dialer does; Go requests wait in reqs until
// the test answers them (a slow modem is one never answered in time).
// during is the page on top at each blocking Call, while the system goes
// on handling keys against it; tops is the page on top at each toast.
// A blocking Call fails with refuse's error for its capability, else
// gets answers' result for it, if any.
type fakePages struct {
	stack   []ui.Screen
	toasts  []string
	reqs    []*fakeReq
	during  []string
	tops    []string
	called  []fakeReq
	answers map[string]any
	refuse  map[string]error
}

type fakeReq struct {
	cap  string
	args any
	out  any
	done func(error)
}

func (f *fakePages) Push(s ui.Screen) { f.stack = append(f.stack, s) }
func (f *fakePages) Replace(s ui.Screen) {
	f.stack[len(f.stack)-1] = s
}
func (f *fakePages) Update(s ui.Screen) {
	for i := range f.stack {
		if f.stack[i].ID == s.ID {
			f.stack[i] = s
		}
	}
}
func (f *fakePages) Reset(s ui.Screen) { f.stack = []ui.Screen{s} }
func (f *fakePages) Pop() {
	if len(f.stack) > 1 {
		f.stack = f.stack[:len(f.stack)-1]
	}
}
func (f *fakePages) Toast(s string) {
	f.toasts = append(f.toasts, s)
	if len(f.stack) > 0 {
		f.tops = append(f.tops, f.top().ID)
	}
}
func (f *fakePages) Call(capName string, args, out any) error {
	if len(f.stack) > 0 {
		f.during = append(f.during, f.top().ID)
	}
	f.called = append(f.called, fakeReq{cap: capName, args: args})
	if err := f.refuse[capName]; err != nil {
		return err
	}
	if v, ok := f.answers[capName]; ok && out != nil {
		raw, _ := json.Marshal(v)
		return json.Unmarshal(raw, out)
	}
	return nil
}
func (f *fakePages) Go(capName string, args, out any, done func(error)) {
	f.reqs = append(f.reqs, &fakeReq{cap: capName, args: args, out: out, done: done})
}
func (f *fakePages) TellStorageFull() (ui.StorageFullRes, error) {
	var res ui.StorageFullRes
	err := f.Call(ui.CapStorageFull, struct{}{}, &res)
	return res, err
}

// answer answers the oldest request for capName with result (JSON) or err.
func (f *fakePages) answer(t *testing.T, capName string, result any, err error) *fakeReq {
	t.Helper()
	for i, r := range f.reqs {
		if r.cap != capName {
			continue
		}
		f.reqs = append(f.reqs[:i], f.reqs[i+1:]...)
		if result != nil && r.out != nil {
			raw, _ := json.Marshal(result)
			_ = json.Unmarshal(raw, r.out)
		}
		if r.done != nil {
			r.done(err)
		}
		return r
	}
	t.Fatalf("no %s request (have %d)", capName, len(f.reqs))
	return nil
}

func (f *fakePages) top() ui.Screen { return f.stack[len(f.stack)-1] }

func sdkAction(screen, action string) sdk.ActionEvent {
	return sdk.ActionEvent{Screen: screen, Action: action, Fields: map[string]string{}}
}

func text(s ui.Screen) string {
	var b strings.Builder
	for _, n := range s.Body {
		b.WriteString(n.Text + n.Title + "|")
	}
	return b.String()
}

func hasAction(s ui.Screen, id string) bool {
	for _, a := range s.Actions {
		if a.ID == id {
			return true
		}
	}
	return false
}

func newTest() (*dialer, *fakePages) {
	f := &fakePages{}
	d := newDialer(f)
	d.reload(f.Reset)
	return d, f
}

// The call screen shows at once, saying whom it calls, whatever the modem
// takes to answer the dial; hung up before that answer, the call is ended
// as soon as it comes.
func TestDialShowsTheCallAtOnce(t *testing.T) {
	d, f := newTest()
	d.dial("152")
	if top := f.top(); top.ID != "call" || !strings.Contains(text(top), "152") || !strings.Contains(text(top), tr.T("Calling…")) {
		t.Fatalf("before the modem answered: %q %q", top.ID, text(top))
	}
	if top := f.top(); top.Right != ui.ActionHide || !hasAction(top, ui.ActionHide) || !hasAction(top, ui.ActionHangup) {
		t.Errorf("call screen actions %+v, right %q", top.Actions, top.Right)
	}
	f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
	d.callEvent(ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "alerting"})
	if !strings.Contains(text(f.top()), tr.T("Ringing…")) {
		t.Errorf("alerting: %q", text(f.top()))
	}

	d, f = newTest()
	d.dial("152")
	d.callAction(ui.ActionHangup)
	if f.top().ID != "main" {
		t.Fatalf("hung up before the modem answered: top %q", f.top().ID)
	}
	f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
	if r := f.answer(t, ui.CapTelHangup, nil, nil); r.args.(ui.CallIDArgs).CallID != "c1" {
		t.Errorf("hung up %+v", r.args)
	}
	toasts := len(f.toasts)
	d.callEvent(ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "dialing"})
	d.callEvent(ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "ended", Reason: "hangup"})
	if len(d.calls) != 0 || f.top().ID != "main" || len(f.toasts) != toasts {
		t.Errorf("the hung-up call came back: calls %v, top %q, toasts %q", d.calls, f.top().ID, f.toasts[toasts:])
	}

	d, f = newTest()
	d.dial("152")
	f.answer(t, ui.CapTelDial, nil, errors.New("the radio is off"))
	if f.top().ID != "main" || len(f.toasts) == 0 || !strings.Contains(f.toasts[len(f.toasts)-1], "the radio is off") {
		t.Errorf("a failed dial: top %q, toasts %q", f.top().ID, f.toasts)
	}
}

// The call screen says an emergency call is one as telephonyd marks it,
// which goes by where the phone is: 120 in China, not in the United
// States, where it is an ordinary call.
func TestCallScreenSaysEmergencyCall(t *testing.T) {
	for _, sos := range []bool{true, false} {
		d, f := newTest()
		d.dial("120")
		f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
		d.callEvent(ui.TelCall{ID: "c1", Number: "120", Dir: "out", State: "alerting", Emergency: sos})
		want := map[bool]string{true: tr.T("Emergency call"), false: tr.T("Phone call")}[sos]
		if top := f.top(); top.ID != "call" || top.Title != want {
			t.Errorf("emergency %v: %q titled %q, want %q", sos, top.ID, top.Title, want)
		}
	}
}

// An emergency call telephonyd holds back before the modem has it says on
// the call screen what it waits for (TelCall.Waiting): the radio turned on
// (the owner's choice of 2026-12-14) or a modem, in Chinese in Chinese,
// from an event that came before the dial's answer too; "Calling…" once
// it goes to the modem. It used to say "Calling 112…" throughout.
func TestCallScreenSaysWhatTheCallWaitsFor(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	for _, lang := range []string{i18n.English, i18n.SimplifiedChinese} {
		i18n.SetLang(lang)
		d, f := newTest()
		d.dial("112")
		calling := tr.T("Calling…")
		for i, step := range []struct{ waiting, says string }{
			{ui.TelWaitRadio, tr.T("Turning on the radio…")},
			{ui.TelWaitModem, tr.T("Waiting for the modem…")},
			{ui.TelWaitRadio, tr.T("Turning on the radio…")},
			{"", calling},
		} {
			d.callEvent(ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "dialing", Emergency: true, Waiting: step.waiting})
			if i == 0 {
				f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
			}
			top := f.top()
			if top.ID != "call" || !strings.Contains(text(top), step.says) || step.waiting != "" && strings.Contains(text(top), calling) {
				t.Errorf("%s, waiting %q: %q %q, want %q", lang, step.waiting, top.ID, text(top), step.says)
			}
			if bad := notChinese(step.says); lang == i18n.SimplifiedChinese && bad != "" {
				t.Errorf("waiting %q says %q in Chinese: %s", step.waiting, step.says, bad)
			}
		}
	}
}

// A dial or a hang-up the system refuses says why in the system's words,
// without the capability's name the error carries for logs (a SIM card
// locked: the selftest's 47-sim-pin).
func TestRefusedCallSaysWhy(t *testing.T) {
	const locked = "the SIM card is locked: enter its PIN first"
	d, f := newTest()
	d.dial("152")
	f.answer(t, ui.CapTelDial, nil, &sdk.CallError{Cap: ui.CapTelDial, Reason: locked})
	if want := tr.T("Cannot call: %v", locked); len(f.toasts) == 0 || f.toasts[len(f.toasts)-1] != want {
		t.Errorf("a refused dial says %q, want %q", f.toasts, want)
	}

	d.dial("152")
	f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
	d.callEvent(ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "active", Connected: 100})
	d.callAction(ui.ActionHangup)
	f.answer(t, ui.CapTelHangup, nil, &sdk.CallError{Cap: ui.CapTelHangup, Reason: "the modem refused"})
	if len(f.toasts) == 0 || f.toasts[len(f.toasts)-1] != "the modem refused" {
		t.Errorf("a refused hang-up says %q", f.toasts)
	}
}

// A call the network dropped (out of its reach, the SIM taken out,
// airplane mode) says so, not that it ended as if someone hung up.
func TestDroppedCallSaysSo(t *testing.T) {
	d, f := newTest()
	d.dial("152")
	f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
	d.callEvent(ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "active", Connected: 100})
	d.callEvent(ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "ended", Reason: "dropped", Connected: 100, Ended: 112})
	if want := tr.T("The call was cut off %s", "00:12"); len(f.toasts) == 0 || f.toasts[len(f.toasts)-1] != want {
		t.Errorf("a dropped call says %q, want %q", f.toasts, want)
	}
}

// When the last call ends the call screen goes before anything else: the
// end key pressed again (to go to the standby screen) while the dialer
// reloads its lists, or as soon as "Call ended" shows, must not land on
// the ended call's Hang up and leave the user in the dialer.
func TestCallScreenGoesAtOnceWhenTheCallEnds(t *testing.T) {
	d, f := newTest()
	d.dial("13700001234")
	f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
	d.callEvent(ui.TelCall{ID: "c1", Number: "13700001234", Dir: "out", State: "active", Connected: 100})
	f.during, f.tops = nil, nil
	d.callEvent(ui.TelCall{ID: "c1", Number: "13700001234", Dir: "out", State: "ended", Reason: "hangup", Connected: 100, Ended: 104})
	if len(f.during) == 0 {
		t.Fatal("the lists were not reloaded after the call")
	}
	for _, id := range append(append([]string{}, f.during...), f.tops...) {
		if id != "main" {
			t.Fatalf("the call screen was still up after the call ended: while reloading %q, at the toast %q", f.during, f.tops)
		}
	}
	if len(f.tops) != 1 || len(f.stack) != 1 || f.top().ID != "main" {
		t.Errorf("toasts at %q, stack of %d with %q on top", f.tops, len(f.stack), f.top().ID)
	}

	d, f = newTest()
	d.dial("152")
	f.tops = nil
	d.callAction(ui.ActionHangup)
	if len(f.tops) != 1 || f.tops[0] != "main" {
		t.Errorf("hung up before the modem answered: toast over %q", f.tops)
	}

	d, f = newTest()
	d.dial("152")
	d.callEvent(ui.TelCall{ID: "c2", Number: "152", Dir: "out", State: "ended", Reason: "busy"})
	f.tops = nil
	f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c2"}, nil)
	if len(f.tops) != 1 || f.tops[0] != "main" {
		t.Errorf("ended before the dial's answer: toast over %q", f.tops)
	}
}

// Hang up shows on the call page at once, before telephonyd ends the call;
// the page goes when the call has ended, and a refused hang-up puts the
// call back as it was and says why.
func TestHangUpShowsAtOnce(t *testing.T) {
	connected := func() (*dialer, *fakePages) {
		d, f := newTest()
		d.dial("152")
		f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
		d.callEvent(ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "active", Connected: 100})
		return d, f
	}
	d, f := connected()
	d.callAction(ui.ActionHangup)
	if top := f.top(); top.ID != "call" || !top.Busy || !strings.Contains(text(top), tr.T("Ending call…")) {
		t.Fatalf("before telephonyd answered the hang-up: %q busy %v %q", top.ID, top.Busy, text(top))
	}
	f.answer(t, ui.CapTelHangup, nil, nil)
	d.callEvent(ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "ended", Reason: "hangup", Connected: 100, Ended: 104})
	if f.top().ID != "main" || len(d.ending) != 0 {
		t.Errorf("after the call ended: top %q, ending %v", f.top().ID, d.ending)
	}

	d, f = connected()
	d.callAction(ui.ActionHangup)
	f.answer(t, ui.CapTelHangup, nil, errors.New("the modem refused"))
	if top := f.top(); top.ID != "call" || top.Busy || strings.Contains(text(top), tr.T("Ending call…")) {
		t.Errorf("a refused hang-up: %q busy %v %q", top.ID, top.Busy, text(top))
	}
	if len(f.toasts) == 0 || !strings.Contains(f.toasts[len(f.toasts)-1], "the modem refused") {
		t.Errorf("a refused hang-up says %q", f.toasts)
	}
}

// A call answered on the system's incoming screen shows as being answered
// until the modem connects it, not the main page; one that fails, answered
// or dialled, says why.
func TestAnsweredAndFailedCalls(t *testing.T) {
	d, f := newTest()
	in := ui.TelCall{ID: "c3", Number: "13900001111", Dir: "in", State: "incoming"}
	d.callEvent(in)
	if len(d.calls) != 0 || f.top().ID != "main" {
		t.Fatalf("a ringing call is the system's: calls %v, top %q", d.calls, f.top().ID)
	}
	d.open("c3")
	f.answer(t, ui.CapTelCalls, []ui.TelCall{in}, nil)
	if top := f.top(); top.ID != "call" || !strings.Contains(text(top), tr.T("Answering…")) {
		t.Fatalf("answered, not connected yet: %q %q", top.ID, text(top))
	}
	in.State, in.Reason, in.Error, in.Cause = "ended", "failed", "answering failed: modem busy", ui.TelWhyModem
	d.callEvent(in)
	if f.top().ID != "main" || len(f.toasts) == 0 || f.toasts[len(f.toasts)-1] != tr.T("Call failed: the modem or the network reported an error") {
		t.Errorf("the answer failed: top %q, toasts %q", f.top().ID, f.toasts)
	}
	// The id again after telephonyd restarted: a call ringing, not answered.
	d.callEvent(ui.TelCall{ID: "c3", Number: "13900002222", Dir: "in", State: "incoming"})
	if len(d.calls) != 0 || f.top().ID != "main" {
		t.Errorf("a new call with the failed one's id: calls %v, top %q", d.calls, f.top().ID)
	}

	d, f = newTest()
	in = ui.TelCall{ID: "c4", Number: "13900001111", Dir: "in", State: "incoming"}
	d.open("c4")
	f.answer(t, ui.CapTelCalls, []ui.TelCall{in}, nil)
	in.State, in.Connected = "active", 5
	d.callEvent(in)
	if top := f.top(); top.ID != "call" || !strings.Contains(text(top), tr.T("In call")) {
		t.Errorf("connected: %q %q", top.ID, text(top))
	}

	d, f = newTest()
	d.dial("152")
	f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c5"}, nil)
	d.callEvent(ui.TelCall{ID: "c5", Number: "152", Dir: "out", State: "ended", Reason: "failed", Error: "the modem did not place the call: no service"})
	if f.top().ID != "main" || len(f.toasts) == 0 || f.toasts[len(f.toasts)-1] != tr.T("The call failed") {
		t.Errorf("a dial the modem failed: top %q, toasts %q", f.top().ID, f.toasts)
	}

	// On 4G without IMS: the registration, not the network's words.
	d, f = newTest()
	d.dial("152")
	f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c6"}, nil)
	d.callEvent(ui.TelCall{ID: "c6", Number: "152", Dir: "out", State: "ended", Reason: "failed",
		Error: "the network ended the call before it rang", IMS: "not-registered"})
	if want := tr.T("Call failed: VoLTE is not registered"); len(f.toasts) == 0 || f.toasts[len(f.toasts)-1] != want {
		t.Errorf("a dial 4G could not place without IMS: toasts %q, want %q", f.toasts, want)
	}
}

// Events for the call may come before the dial's answer.
func TestEventsBeforeTheDialAnswer(t *testing.T) {
	d, f := newTest()
	d.dial("10086")
	d.callEvent(ui.TelCall{ID: "c7", Number: "10086", Dir: "out", State: "dialing"})
	d.callEvent(ui.TelCall{ID: "c7", Number: "10086", Dir: "out", State: "alerting"})
	f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c7"}, nil)
	if c := d.shown(); c == nil || c.ID != "c7" || c.State != "alerting" || len(d.calls) != 1 {
		t.Fatalf("shown %+v, calls %v", c, d.calls)
	}
}

// Digits typed during a call (the system opens the dialer with them) start
// a second call's page over the call screen; dialling from it puts the
// call screen back with both calls, and Swap resumes the held one.
func TestSecondCall(t *testing.T) {
	d, f := newTest()
	d.open("c1")
	f.answer(t, ui.CapTelCalls, []ui.TelCall{{ID: "c1", Number: "152", Dir: "out", State: "active", Connected: 1}}, nil)
	if f.top().ID != "call" {
		t.Fatalf("open: top %q", f.top().ID)
	}
	if !hasAction(f.top(), "new") || !hasAction(f.top(), dtmfPrefix+"5") {
		t.Errorf("connected call's actions: %+v", f.top().Actions)
	}
	d.link("dial:5")
	if top := f.top(); top.ID != screenAdd || top.Body[1].Value != "5" || len(f.stack) != 3 {
		t.Fatalf("digits during the call: %d pages, top %q %+v", len(f.stack), top.ID, top.Body)
	}
	d.dial("10086")
	if len(f.stack) != 2 || f.top().ID != "call" || !strings.HasPrefix(text(f.top()), "10086|"+tr.T("Calling…")+"|") {
		t.Fatalf("second call: %d pages, top %q %q", len(f.stack), f.top().ID, text(f.top()))
	}
	f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c2"}, nil)
	d.callEvent(ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "held", Connected: 1})
	d.callEvent(ui.TelCall{ID: "c2", Number: "10086", Dir: "out", State: "active", Connected: 2})
	// New call stays for an emergency number (TestNoSecondCall).
	if c := d.shown(); c.ID != "c2" || !hasAction(f.top(), "swap") || !hasAction(f.top(), "new") {
		t.Fatalf("two calls: shown %+v, actions %+v", c, f.top().Actions)
	}
	if !strings.Contains(text(f.top()), "152") {
		t.Errorf("the held call is not on the call screen: %q", text(f.top()))
	}
	d.callAction("swap")
	if r := f.answer(t, ui.CapTelHold, nil, nil); r.args.(ui.CallIDArgs) != (ui.CallIDArgs{CallID: "c1"}) {
		t.Errorf("swap asked %+v", r.args)
	}
	// The active call ends: the held one stays on the call screen.
	d.callEvent(ui.TelCall{ID: "c2", Number: "10086", Dir: "out", State: "ended", Reason: "remote", Connected: 2, Ended: 9})
	if f.top().ID != "call" || d.shown().ID != "c1" || f.toasts[len(f.toasts)-1] != tr.T("Call with %s ended %s", "10086", "00:07") {
		t.Fatalf("one of two ended: top %q, shown %+v, toasts %q", f.top().ID, d.shown(), f.toasts)
	}
	d.callEvent(ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "ended", Reason: "remote", Connected: 1, Ended: 61})
	if f.top().ID != "main" || len(f.stack) != 1 || f.toasts[len(f.toasts)-1] != tr.T("The other party hung up %s", "01:00") {
		t.Errorf("both ended: %d pages, top %q, toasts %q", len(f.stack), f.top().ID, f.toasts)
	}
}

// A call being placed is named once on the call screen: its state line,
// under the name and the number, does not say the number again (it read
// "152 / Calling 152…", "China Mobile / 10086 / Calling 10086…"), nor
// does the other call's line ("Also: 152, Calling 152…").
func TestDialingNamesTheCallOnce(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	for _, lang := range []string{i18n.English, i18n.SimplifiedChinese, i18n.TraditionalChinese, i18n.Spanish} {
		i18n.SetLang(lang)
		for _, tc := range []struct{ number, shown string }{{"152", "152"}, {"10086", "China Mobile"}} {
			d, f := newTest()
			d.contacts = []ui.Contact{{Name: "China Mobile", Number: "10086"}}
			d.dial(tc.number)
			once := func(when string) {
				t.Helper()
				page := text(f.top())
				if f.top().ID != "call" || strings.Count(page, tc.number) != 1 || strings.Count(page, tc.shown) != 1 || !strings.Contains(page, "|"+tr.T("Calling…")+"|") {
					t.Errorf("%s, %s %s: %q", lang, tc.number, when, page)
				}
			}
			once("before the modem answered the dial")
			f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
			d.callEvent(ui.TelCall{ID: "c1", Number: tc.number, Dir: "out", State: "dialing"})
			once("dialing")
			d.dial("112")
			page := text(f.top())
			if also := tr.T("Also: %s, %s", tc.shown, tr.T("Calling…")); !strings.HasPrefix(page, "112|"+tr.T("Calling…")+"|"+also+"|") ||
				strings.Count(page, tc.shown) != 1 || strings.Count(page, "112") != 1 {
				t.Errorf("%s, 112 dialled while %s is: %q, want the line %q", lang, tc.number, page, also)
			}
		}
	}
}

// A call placed while the first is being hung up names that one as ending
// on its call page, not as connected; a refused hang-up gives the first its
// state back.
func TestOtherCallEnding(t *testing.T) {
	for _, refused := range []bool{false, true} {
		d, f := newTest()
		d.dial("13800138000")
		f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
		d.callEvent(ui.TelCall{ID: "c1", Number: "13800138000", Dir: "out", State: "active", Connected: 100})
		d.callAction(ui.ActionHangup)
		d.dial("152")
		ending := tr.T("Also: %s, %s", "13800138000", tr.T("Ending call…"))
		if page := text(f.top()); !strings.HasPrefix(page, "152|"+tr.T("Calling…")+"|"+ending+"|") {
			t.Fatalf("152 dialled as 13800138000 is hung up: %q, want the line %q", page, ending)
		}
		if !refused {
			continue
		}
		f.answer(t, ui.CapTelHangup, nil, errors.New("the modem refused"))
		if page := text(f.top()); strings.Contains(page, ending) || !strings.Contains(page, tr.T("Also: %s, %s", "13800138000", "")) {
			t.Errorf("the hang-up of 13800138000 refused: %q, want its state back in its line", page)
		}
	}
}

// A call the system hangs up (the end key away from the call screen, the
// notification centre: ui.EventTelEnding) is being hung up as after the
// call screen's Hang up: the screen says so, and an emergency call hung up
// that way no longer stops the next number, which the New call page
// takes. A hang-up telephonyd refuses makes it a call in progress again;
// the end forgets it. The dialer used to know only its own hang-ups: a
// digit typed on the standby screen after the end key there only brought
// the emergency call's screen back.
func TestHungUpByTheSystem(t *testing.T) {
	d, f := newTest()
	d.open("c1")
	f.answer(t, ui.CapTelCalls, []ui.TelCall{{ID: "c1", Number: "112", Dir: "out", State: "active", Connected: 1, Emergency: true}}, nil)
	ending := func(on bool) {
		raw, _ := json.Marshal(ui.CallIDArgs{CallID: "c1", On: on})
		d.event(ui.EventTelEnding, string(raw))
	}
	inTheWay := tr.T("An emergency call is in progress")
	ending(true)
	if top := f.top(); top.ID != "call" || !strings.Contains(text(top), "|"+tr.T("Ending call…")+"|") || !hasAction(top, "new") {
		t.Fatalf("hung up by the system: page %q saying %q, New call %v", top.ID, text(top), hasAction(top, "new"))
	}
	d.link("dial:1")
	if top := f.top(); top.ID != screenAdd || top.Body[0].Text != tr.T("Back to the call") || top.Body[1].Value != "1" || len(f.toasts) != 0 {
		t.Fatalf("1 typed as the system hangs up: page %q saying %q (toasts %q)", top.ID, text(top), f.toasts)
	}
	f.Pop()
	d.popped(screenAdd)
	ending(false)
	if top := f.top(); top.ID != "call" || strings.Contains(text(top), tr.T("Ending call…")) || hasAction(top, "new") {
		t.Fatalf("the hang-up refused: page %q saying %q, New call %v", top.ID, text(top), hasAction(top, "new"))
	}
	d.link("dial:1")
	if top := f.top(); top.ID != "call" || len(f.toasts) != 1 || f.toasts[0] != inTheWay {
		t.Fatalf("1 typed after the refused hang-up: page %q (toasts %q), want the call and %q", top.ID, f.toasts, inTheWay)
	}
	ending(true)
	d.callEvent(ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "ended", Reason: "hangup", Connected: 1, Ended: 9})
	if len(d.ending) != 0 || f.top().ID != "main" {
		t.Errorf("the call ended: still ending %v, page %q", d.ending, f.top().ID)
	}
}

// Started while the system hangs a call up (it crashed during the call),
// the dialer hears of the hang-up before any word on the call (the Shell's
// ui.EventTelEnding at its start): the call's word before its end adds it
// as one being hung up, which stops no other call, and the New call page
// takes the digits without saying the call will be held.
func TestEndingHeardBeforeTheCall(t *testing.T) {
	for _, c1 := range []ui.TelCall{
		{ID: "c1", Number: "10086", Dir: "out", State: "active", Connected: 1},
		{ID: "c1", Number: "112", Dir: "out", State: "active", Connected: 1, Emergency: true},
	} {
		d, f := newTest()
		word := func(c ui.TelCall) {
			raw, _ := json.Marshal(c)
			d.event(ui.EventTelCall, string(raw))
		}
		d.event(ui.EventTelEnding, `{"call_id":"c1","on":true}`)
		word(c1)
		d.link("dial:1")
		if top := f.top(); top.ID != screenAdd || top.Body[0].Text != tr.T("Back to the call") || top.Body[1].Value != "1" || len(f.toasts) != 0 {
			t.Errorf("%s: 1 typed after its word: page %q saying %q (toasts %q)", c1.Number, top.ID, text(top), f.toasts)
		}
		ended := c1
		ended.State, ended.Reason, ended.Ended = "ended", "hangup", 9
		word(ended)
		if v, _ := numberOf(f.top()); len(d.ending) != 0 || f.top().ID != "main" || v != "1" {
			t.Errorf("%s ended: still ending %v, page %q with %q in the number", c1.Number, d.ending, f.top().ID, v)
		}
	}
}

// While the call is still connecting or with two already, only an emergency
// number goes out (telephonyd ends the calls in its way): the New call page
// opens all the same and says so, and the system, which knows the
// emergency numbers, refuses the others. During an emergency call nothing
// else goes out: the dialer says why and stays on the call.
func TestNoSecondCall(t *testing.T) {
	for _, tc := range []struct {
		calls []ui.TelCall
		why   string
	}{
		{[]ui.TelCall{{ID: "c1", Number: "152", Dir: "out", State: "alerting"}}, tr.T("The call is still connecting")},
		{[]ui.TelCall{{ID: "c1", Number: "152", State: "held"}, {ID: "c2", Number: "10086", State: "active"}}, tr.T("Two calls already")},
	} {
		d, f := newTest()
		d.open("c1")
		f.answer(t, ui.CapTelCalls, tc.calls, nil)
		if !hasAction(f.top(), "new") {
			t.Errorf("%v: no New call (%+v)", tc.calls, f.top().Actions)
		}
		d.link("dial:1")
		note := tr.T("%s: only emergency numbers can be called · Back returns to the call", tc.why)
		if top := f.top(); top.ID != screenAdd || top.Body[1].Value != "1" || !strings.Contains(text(top), note) {
			t.Fatalf("%v: top %q %q", tc.calls, top.ID, text(top))
		}
		d.dial("10086")
		refused := tc.why + ": press Call to go back to the call"
		f.answer(t, ui.CapTelDial, nil, &sdk.CallError{Cap: ui.CapTelDial, Reason: refused})
		if f.top().ID != "call" || len(d.calls) != len(tc.calls) || f.toasts[len(f.toasts)-1] != tr.T("Cannot call: %v", refused) {
			t.Errorf("%v: an ordinary number: top %q, calls %v, toasts %q", tc.calls, f.top().ID, d.calls, f.toasts)
		}
		d.callAction("new")
		d.dial("112")
		// The simulated modem ends c1 before it answers the dial.
		d.callEvent(ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "ended", Reason: "hangup"})
		if f.top().ID != "call" || f.toasts[len(f.toasts)-1] != tr.T("Call with %s ended %s", "152", "00:00") {
			t.Errorf("%v: c1 ended for the emergency call: top %q, toasts %q", tc.calls, f.top().ID, f.toasts)
		}
		if r := f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c3"}, nil); r.args.(ui.DialArgs).Number != "112" {
			t.Errorf("%v: dialled %+v", tc.calls, r.args)
		}
		if f.top().ID != "call" || d.shown().ID != "c3" {
			t.Errorf("%v: the emergency call: top %q, shown %+v", tc.calls, f.top().ID, d.shown())
		}
	}

	d, f := newTest()
	d.open("c1")
	f.answer(t, ui.CapTelCalls, []ui.TelCall{{ID: "c1", Number: "112", State: "dialing", Emergency: true}}, nil)
	d.link("dial:1")
	if hasAction(f.top(), "new") || f.top().ID != "call" || len(f.toasts) == 0 || f.toasts[len(f.toasts)-1] != tr.T("An emergency call is in progress") {
		t.Errorf("during an emergency call: top %q, toasts %q", f.top().ID, f.toasts)
	}
	d.dial("110")
	if len(f.reqs) != 0 {
		t.Errorf("during an emergency call: dialled anyway (%+v)", f.reqs[0])
	}
}

// shellPages is fakePages with each page's number field as the Shell
// keeps it (View.syncInputs): the page's own value when it comes, a value
// the dialer sets other than the one it set before, the digits typed
// since.
type shellPages struct {
	*fakePages
	fields []shellField
}

type shellField struct{ text, set string }

func numberOf(s ui.Screen) (string, bool) {
	for _, n := range s.Body {
		if n.Kind == ui.KindInput && n.ID == "number" {
			return n.Value, true
		}
	}
	return "", false
}

func (s *shellPages) Push(p ui.Screen) {
	s.fakePages.Push(p)
	v, _ := numberOf(p)
	s.fields = append(s.fields, shellField{v, v})
}
func (s *shellPages) Replace(p ui.Screen) {
	s.fakePages.Replace(p)
	v, _ := numberOf(p)
	s.fields[len(s.fields)-1] = shellField{v, v}
}
func (s *shellPages) Reset(p ui.Screen) {
	s.fakePages.Reset(p)
	v, _ := numberOf(p)
	s.fields = []shellField{{v, v}}
}
func (s *shellPages) Update(p ui.Screen) {
	s.fakePages.Update(p)
	v, _ := numberOf(p)
	for i := range s.stack {
		if s.stack[i].ID == p.ID && v != s.fields[i].set {
			s.fields[i] = shellField{v, v}
		}
	}
}
func (s *shellPages) Pop() {
	s.fakePages.Pop()
	s.fields = s.fields[:len(s.stack)]
}

// key is a key on the top page's number field as the Shell sends it: a
// digit typed into it ("changed"), or OK (its submit, "dial").
func (s *shellPages) key(t *testing.T, k string) sdk.ActionEvent {
	t.Helper()
	top := s.top()
	if _, ok := numberOf(top); !ok {
		t.Fatalf("%s pressed on %q, a page without the number", k, top.ID)
	}
	f := &s.fields[len(s.fields)-1]
	action := "dial"
	if k != "OK" {
		f.text += k
		action = "changed"
	}
	return sdk.ActionEvent{Screen: top.ID, Node: "number", Action: action, Value: f.text, Fields: map[string]string{"number": f.text}}
}

// 152 and OK typed on the standby screen just after the last call was
// hung up dial 152, wherever telephonyd's word that the call ended comes
// in. The system holds each key until the dialer has handled the action
// before it (shell/input.go), so the end can reach the dialer between any
// two of these steps. Before the end the dialer still has the call, and
// the first digit opens its New call page, which goes back to the call
// and holds none: the call being hung up stops no other, not even as an
// emergency call or one still ringing (CI run kario-122: 152 typed 290 ms
// after the end key on an emergency call, telephonyd's word 23 ms after
// OK). The end then puts the main page back with the number typed there.
// It used to come back empty, and the keys after it made the number:
// release chain r127's QEMU selftest dialled "2" (the end between the 5
// and the 2). A call the system hung up (the end key on the standby
// screen, ui.EventTelEnding) is no different; the dialer used to know only
// its own hang-ups, and the first digit only brought an emergency call's
// screen back.
func TestNumberTypedAsTheLastCallEnds(t *testing.T) {
	steps := []string{"the digit 1 opened the dialer", "5 typed", "5 handled", "2 typed", "2 handled", "OK pressed", "OK handled"}
	for _, bySystem := range []bool{false, true} {
		for _, hungUp := range []ui.TelCall{
			{ID: "c1", Number: "10086", Dir: "out", State: "active", Connected: 1},
			{ID: "c1", Number: "112", Dir: "out", State: "active", Connected: 1, Emergency: true},
			{ID: "c1", Number: "10086", Dir: "out", State: "alerting"},
		} {
			numberTypedAsTheLastCallEnds(t, steps, hungUp, bySystem)
		}
	}

	// Left with Back, the New call page takes its number along.
	d, f := newTest()
	d.open("c1")
	f.answer(t, ui.CapTelCalls, []ui.TelCall{{ID: "c1", Number: "10086", Dir: "out", State: "active", Connected: 1}}, nil)
	d.link("dial:5")
	f.Pop()
	d.popped(screenAdd)
	d.callEvent(ui.TelCall{ID: "c1", Number: "10086", Dir: "out", State: "ended", Reason: "remote", Connected: 1, Ended: 9})
	if v, _ := numberOf(f.top()); f.top().ID != "main" || v != "" {
		t.Errorf("the call ended after Back from the New call page: %q with %q in the number", f.top().ID, v)
	}
}

func numberTypedAsTheLastCallEnds(t *testing.T, steps []string, hungUp ui.TelCall, bySystem bool) {
	ended := hungUp
	ended.State, ended.Reason, ended.Ended = "ended", "hangup", 9
	how := hungUp.Number + " " + hungUp.State
	if bySystem {
		how += " hung up by the system"
	}
	for at := 0; at <= len(steps); at++ {
		name := how + ", the end first"
		if at > 0 {
			name = how + ", the end after " + steps[at-1]
		}
		t.Run(name, func(t *testing.T) {
			s := &shellPages{fakePages: &fakePages{}}
			d := newDialer(s)
			d.reload(s.Reset)
			d.open("c1")
			s.answer(t, ui.CapTelCalls, []ui.TelCall{hungUp}, nil)
			if bySystem {
				d.event(ui.EventTelEnding, `{"call_id":"c1","on":true}`)
			} else {
				d.callAction(ui.ActionHangup)
				s.answer(t, ui.CapTelHangup, nil, nil)
			}
			var sent sdk.ActionEvent
			for i := 0; i <= len(steps); i++ {
				if i == at {
					d.callEvent(ended)
				}
				switch i {
				case 0:
					d.link("dial:1")
					if top := s.top(); at > 0 && (top.ID != screenAdd || top.Body[0].Text != tr.T("Back to the call")) {
						t.Errorf("1 typed as the call ends: page %q saying %q (toasts %q)", top.ID, text(top), s.toasts)
					}
				case 1:
					sent = s.key(t, "5")
				case 3:
					sent = s.key(t, "2")
				case 5:
					sent = s.key(t, "OK")
				case 2, 4, 6:
					d.action(sent)
				}
			}
			var dialled, pages []string
			for _, r := range s.reqs {
				if r.cap == ui.CapTelDial {
					dialled = append(dialled, r.args.(ui.DialArgs).Number)
				}
			}
			for _, p := range s.stack {
				pages = append(pages, p.ID)
			}
			if !slices.Equal(dialled, []string{"152"}) {
				t.Errorf("dialled %q, want 152 (pages %q, toasts %q)", dialled, pages, s.toasts)
			}
		})
	}
}

// Keypad tones go into the connected call; the call screen's letters leave
// the full keyboard's Fn digits (w e r s d f z x c, q a) to the tones.
func TestCallScreenKeys(t *testing.T) {
	d, f := newTest()
	d.open("c1")
	f.answer(t, ui.CapTelCalls, []ui.TelCall{{ID: "c1", Number: "10086", State: "active", Connected: 1}}, nil)
	for _, a := range f.top().Actions {
		if a.Key != "" && !a.Hidden && strings.ContainsAny(a.Key, "wersdfzxcqa") {
			t.Errorf("%s takes %q, a digit with Fn", a.ID, a.Key)
		}
	}
	d.action(sdkAction("call", dtmfPrefix+"1"))
	if r := f.answer(t, ui.CapTelDTMF, nil, nil); r.args.(ui.DTMFArgs) != (ui.DTMFArgs{CallID: "c1", Tones: "1"}) {
		t.Errorf("tones %+v", r.args)
	}
	// The green key on the empty number field of the main page during a
	// call (the system's fallback) goes back to the call.
	d.onCall = false
	f.stack = f.stack[:1]
	d.dial("")
	if f.top().ID != "call" {
		t.Errorf("empty number during a call: top %q", f.top().ID)
	}
}

// A call from the log can be blocked (the system's block list); a blocked
// call reads as blocked, and its number can be unblocked.
func TestBlockFromTheLog(t *testing.T) {
	f := &fakePages{}
	d := newDialer(f)
	d.log = []ui.TelLogEntry{{Number: "13700000001", Dir: "in", Result: "blocked", At: 1}, {Number: "13700000002", Dir: "in", Result: "missed", At: 1}}
	d.blocks = ui.BlockList{Numbers: []string{ui.NumberKey("13700000001")}}
	s := d.mainScreen()
	var blockedRow, otherRow ui.Node
	for _, n := range s.Body {
		switch n.ID {
		case "log:0":
			blockedRow = n
		case "log:1":
			otherRow = n
		}
	}
	has := func(n ui.Node, id string) bool {
		for _, a := range n.Actions {
			if a.ID == id {
				return true
			}
		}
		return false
	}
	if !strings.HasPrefix(blockedRow.Subtitle, tr.T("Blocked")) || !has(blockedRow, "unblock") || has(blockedRow, "block") {
		t.Fatalf("blocked row %+v", blockedRow)
	}
	if !has(otherRow, "block") {
		t.Fatalf("other row %+v", otherRow)
	}
	f.Reset(s)
	d.action(sdk.ActionEvent{Screen: "main", Node: "log:1", Action: "block"})
	var set *fakeReq
	for _, r := range f.reqs {
		if r.cap == ui.CapBlockSet {
			set = r
		}
	}
	if set == nil || set.args.(ui.BlockSetArgs).Number != "13700000002" || !set.args.(ui.BlockSetArgs).On {
		t.Fatalf("block.set %+v", f.reqs)
	}
	row := func() ui.Node {
		for _, n := range f.top().Body {
			if n.ID == "log:1" {
				return n
			}
		}
		return ui.Node{}
	}
	// Shown blocked while phone-smsd takes it, but not said to be: a call
	// in that moment still rings. Refused, not blocked again.
	if !has(row(), "unblock") || len(f.toasts) != 0 {
		t.Fatalf("before the answer: %+v, toasts %q", row(), f.toasts)
	}
	f.answer(t, ui.CapBlockSet, nil, errors.New("phone-smsd unavailable"))
	if !has(row(), "block") || len(f.toasts) != 1 || !strings.HasPrefix(f.toasts[0], tr.T("Failed: %v", "")) {
		t.Fatalf("after a refusal: %+v, toasts %q", row(), f.toasts)
	}

	// Said once the block is in force, and the same for unblocking.
	both := ui.BlockList{Numbers: []string{ui.NumberKey("13700000001"), ui.NumberKey("13700000002")}}
	f.toasts = nil
	d.action(sdk.ActionEvent{Screen: "main", Node: "log:1", Action: "block"})
	if len(f.toasts) != 0 {
		t.Fatalf("block before the answer: toasts %q", f.toasts)
	}
	f.answers = map[string]any{ui.CapBlockList: both}
	f.answer(t, ui.CapBlockSet, both, nil)
	if !has(row(), "unblock") || len(f.toasts) != 1 || f.toasts[0] != tr.T("%s blocked", "13700000002") {
		t.Fatalf("block answered: %+v, toasts %q", row(), f.toasts)
	}
	f.toasts = nil
	d.action(sdk.ActionEvent{Screen: "main", Node: "log:1", Action: "unblock"})
	if has(row(), "unblock") || len(f.toasts) != 0 {
		t.Fatalf("unblock before the answer: %+v, toasts %q", row(), f.toasts)
	}
	f.answers = map[string]any{ui.CapBlockList: ui.BlockList{Numbers: both.Numbers[:1]}}
	f.answer(t, ui.CapBlockSet, nil, nil)
	if !has(row(), "block") || len(f.toasts) != 1 || f.toasts[0] != tr.T("%s unblocked", "13700000002") {
		t.Fatalf("unblock answered: %+v, toasts %q", row(), f.toasts)
	}
}

// A block phone-smsd did not keep for want of space (its write error, as
// the Shell passes it on) has the system say so: its sentence, nothing
// more once its dialog said it, the app's own sentence where the system
// cannot say; the row is not shown blocked. Another refusal says why, as
// before. Before, "Failed: write …: no space left on device".
func TestBlockNotKeptStorageFull(t *testing.T) {
	const said = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again."
	full := &sdk.CallError{Cap: ui.CapBlockSet, Reason: "write /var/lib/phone/sms/log: no space left on device"}
	own := tr.T("The phone's storage is full, so the change was not saved. Free some space in Settings › My device › Storage, then try again.")
	f := &fakePages{}
	d := newDialer(f)
	d.log = []ui.TelLogEntry{{Number: "13700000002", Dir: "in", Result: "missed", At: 1}}
	f.Reset(d.mainScreen())
	blocked := func() bool {
		for _, n := range f.top().Body {
			if n.ID == "log:0" {
				return slices.ContainsFunc(n.Actions, func(a ui.Action) bool { return a.ID == "unblock" })
			}
		}
		t.Fatal("no row for the call")
		return false
	}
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
		{"refused otherwise", &sdk.CallError{Cap: ui.CapBlockSet, Reason: "phone-smsd unavailable"}, ui.StorageFullRes{}, nil,
			[]string{tr.T("Failed: %v", "phone-smsd unavailable")}},
	} {
		f.toasts, f.called = nil, nil
		f.answers = map[string]any{ui.CapStorageFull: tc.full}
		f.refuse = map[string]error{ui.CapStorageFull: tc.refuse}
		d.action(sdk.ActionEvent{Screen: "main", Node: "log:0", Action: "block"})
		f.answer(t, ui.CapBlockSet, nil, tc.err)
		asked := slices.ContainsFunc(f.called, func(r fakeReq) bool { return r.cap == ui.CapStorageFull })
		if !slices.Equal(f.toasts, tc.want) || blocked() || asked != (tc.err == full) {
			t.Errorf("%s: toasts %q, want %q; shown blocked %v, storage.full asked %v", tc.what, f.toasts, tc.want, blocked(), asked)
		}
	}
}

// The main page's Contacts heading stands over the contacts it can call:
// a phone without any (a new one, or only e-mail addresses) shows none.
func TestNoContactsHeadingWithoutContacts(t *testing.T) {
	f := &fakePages{}
	d := newDialer(f)
	heading := func() int {
		n := 0
		for _, row := range d.mainScreen().Body {
			if row.Kind == ui.KindSection && row.Text == tr.T("Contacts") {
				n++
			}
		}
		return n
	}
	if n := heading(); n != 0 {
		t.Fatalf("no contacts: %d headings", n)
	}
	d.contacts = []ui.Contact{{Name: "Li Ming"}}
	if n := heading(); n != 0 {
		t.Fatalf("a contact without a number: %d headings", n)
	}
	d.contacts = append(d.contacts, ui.Contact{Name: "Wang Fang", Number: "13800000001"}, ui.Contact{Name: "Zhao Liu", Number: "13800000002"})
	if n := heading(); n != 1 {
		t.Fatalf("two contacts with numbers: %d headings", n)
	}
}

// The call screen shows the system's word on how the call is hung up on
// this phone and whether touch works (ui.EventCallHint), a line each
// under Hang up, as it changes; the main page shows none of it.
func TestCallScreenShowsHowToHangUp(t *testing.T) {
	d, f := newTest()
	d.setHint("Press the power key to hang up")
	if strings.Contains(text(f.top()), "power key") {
		t.Fatalf("the main page shows the call's hint: %q", text(f.top()))
	}
	d.dial("152")
	f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
	d.callEvent(ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "active", Connected: 100})
	lines := func() []string {
		var out []string
		after := false
		for _, n := range f.top().Body {
			if after && n.Style == ui.StyleAccent {
				out = append(out, n.Text)
			}
			after = after || n.ID == "hangup"
		}
		return out
	}
	if got := lines(); len(got) != 1 || got[0] != "Press the power key to hang up" {
		t.Fatalf("under Hang up: %q", got)
	}
	d.setHint("Press the power key to hang up\nTouch is off at the ear")
	if got := lines(); len(got) != 2 || got[1] != "Touch is off at the ear" {
		t.Fatalf("a second line: %q", got)
	}
	d.setHint("")
	if got := lines(); len(got) != 0 {
		t.Fatalf("no hint: %q", got)
	}
}

// The speaker key follows the system's word on where the call's sound is
// (ui.EventCallRoute): a call the system put on the speaker (the SOS under
// a flip's shut lid) shows it on, and one press takes it to the earpiece.
// Before, the dialer knew only its own presses: the first asked for the
// speaker the call was already on.
func TestSpeakerFollowsTheSystem(t *testing.T) {
	d, f := newTest()
	d.open("c1")
	f.answer(t, ui.CapTelCalls, []ui.TelCall{{ID: "c1", Number: "110", Dir: "out", State: "alerting", Emergency: true}}, nil)
	key := func() string {
		for _, a := range f.top().Actions {
			if a.ID == "speaker" {
				return a.Label
			}
		}
		return ""
	}
	if key() != tr.T("Speaker") || strings.Contains(text(f.top()), "|"+tr.T("Speaker")+"|") {
		t.Fatalf("before the system's word: the key %q, the screen %q", key(), text(f.top()))
	}
	d.event(ui.EventCallRoute, ui.RouteSpeaker)
	if key() != tr.T("Speaker off") || !strings.Contains(text(f.top()), "|"+tr.T("Speaker")+"|") {
		t.Fatalf("on the speaker: the key %q, the screen %q", key(), text(f.top()))
	}
	d.callAction("speaker")
	if r := f.answer(t, ui.CapAudioRoute, nil, nil); r.args.(ui.AudioRouteArgs).Route != ui.RouteEarpiece {
		t.Fatalf("the speaker key asked for %+v", r.args)
	}
	d.event(ui.EventCallRoute, ui.RouteEarpiece)
	if key() != tr.T("Speaker") || strings.Contains(text(f.top()), "|"+tr.T("Speaker")+"|") || len(f.reqs) != 0 {
		t.Fatalf("back on the earpiece: the key %q, the screen %q, asked %d more", key(), text(f.top()), len(f.reqs))
	}
}
