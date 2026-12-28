package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

var (
	logAwayText = tr.T("Recent calls are not available right now. They will show again by themselves.")
	noCallsText = tr.T("No calls yet")
	telRefused  = errors.New("telephonyd unavailable: dial unix telephonyd.sock: connect: connection refused")
	missedCall  = []ui.TelLogEntry{{Number: "13800000002", Dir: "in", Result: "missed", At: 1}}
)

// Opened while phone-telephonyd restarts, the dialer could not read the
// call log and said "No calls yet" until something made it read again. It
// now says the recent calls are not there yet, and shows them once the
// Shell's tel.log event says telephonyd answers again.
func TestStartedWhileTelephonydRestarts(t *testing.T) {
	f := &fakePages{refuse: map[string]error{ui.CapTelLog: telRefused}, answers: map[string]any{ui.CapTelLog: missedCall}}
	d := newDialer(f)
	d.reload(f.Reset)
	if s := text(f.top()); !strings.Contains(s, logAwayText) || strings.Contains(s, noCallsText) {
		t.Fatalf("opened with telephonyd away: %q", s)
	}
	delete(f.refuse, ui.CapTelLog)
	d.event(ui.EventTelLog, "")
	if s := text(f.top()); !strings.Contains(s, "13800000002") || strings.Contains(s, logAwayText) {
		t.Fatalf("telephonyd back: %q", s)
	}
}

// followsC1 checks that the dialer follows a new call c1: one rung in and
// answered on the system's screen (in), else one dialled from the dialer.
func followsC1(t *testing.T, d *dialer, f *fakePages, in bool) {
	t.Helper()
	c := ui.TelCall{ID: "c1", Number: "13800000002", Dir: "in", State: "active", Connected: 10}
	if in {
		d.callEvent(ui.TelCall{ID: "c1", Number: c.Number, Dir: "in", State: "incoming"})
		d.open("c1")
		f.answer(t, ui.CapTelCalls, []ui.TelCall{c}, nil)
	} else {
		c.Number, c.Dir = "152", "out"
		d.dial(c.Number)
		f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
		d.callEvent(ui.TelCall{ID: "c1", Number: c.Number, Dir: "out", State: "alerting"})
		d.callEvent(c)
	}
	if s := d.shown(); f.top().ID != "call" || s == nil || s.ID != "c1" || s.State != "active" {
		t.Fatalf("the new call c1 (in %v): top %q, shown %+v", in, f.top().ID, s)
	}
	c.State, c.Reason, c.Ended = "ended", "remote", 15
	d.callEvent(c)
	if want := tr.T("The other party hung up %s", "00:05"); f.top().ID != "main" || len(f.toasts) == 0 || f.toasts[len(f.toasts)-1] != want {
		t.Errorf("the new call c1 (in %v) ended: top %q, toasts %q, want %q", in, f.top().ID, f.toasts, want)
	}
}

// A dial hung up before the modem answered it, whose end came before the
// answer, was kept among the calls whose events the dialer passes by, and
// no end would come to take it out: the next call with its id (a
// telephonyd started again counts from c1 again) got no call screen when
// answered on the system's screen, and dialled, its screen stayed at
// "Calling" while the call went on.
func TestADialEndedBeforeItsAnswerLeavesItsIDFree(t *testing.T) {
	for _, in := range []bool{true, false} {
		t.Run(map[bool]string{true: "answered", false: "dialled"}[in], func(t *testing.T) {
			f := &fakePages{answers: map[string]any{}}
			d := newDialer(f)
			d.reload(f.Reset)
			d.dial("10086")
			d.callEvent(ui.TelCall{ID: "c1", Number: "10086", Dir: "out", State: "dialing"})
			d.callAction(ui.ActionHangup)
			d.callEvent(ui.TelCall{ID: "c1", Number: "10086", Dir: "out", State: "ended", Reason: "failed"})
			f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
			if len(f.reqs) != 0 {
				t.Fatalf("a dial that has ended asked %q", f.reqs[0].cap)
			}
			followsC1(t, d, f, in)
		})
	}
}

// A dial hung up before the modem answered it waits for its end with its
// events passed by; a telephonyd that restarted meanwhile never sends that
// end and may give the id to its next call. Once the Shell says telephonyd
// answers again (tel.log), a call with that id is the user's.
func TestTelephonydBackForgetsTheDroppedDials(t *testing.T) {
	for _, in := range []bool{true, false} {
		t.Run(map[bool]string{true: "answered", false: "dialled"}[in], func(t *testing.T) {
			f := &fakePages{answers: map[string]any{}}
			d := newDialer(f)
			d.reload(f.Reset)
			d.dial("10086")
			d.callAction(ui.ActionHangup)
			f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
			f.answer(t, ui.CapTelHangup, nil, telRefused)
			d.callEvent(ui.TelCall{ID: "c1", Number: "10086", Dir: "out", State: "alerting"})
			if f.top().ID != "main" || len(d.calls) != 0 {
				t.Fatalf("the hung-up dial's event: top %q, calls %v", f.top().ID, d.calls)
			}
			d.event(ui.EventTelLog, "")
			followsC1(t, d, f, in)
		})
	}
}

// A call log read before stays while telephonyd restarts: Refresh (or
// coming back to the dialer) does not empty it; the tel.log event reads
// the new one.
func TestCallLogStaysWhileTelephonydRestarts(t *testing.T) {
	f := &fakePages{refuse: map[string]error{}, answers: map[string]any{ui.CapTelLog: missedCall}}
	d := newDialer(f)
	d.reload(f.Reset)
	f.refuse[ui.CapTelLog] = telRefused
	d.action(sdkAction("main", "refresh"))
	if s := text(f.top()); !strings.Contains(s, "13800000002") || strings.Contains(s, noCallsText) || strings.Contains(s, logAwayText) {
		t.Fatalf("telephonyd away: %q", s)
	}
	delete(f.refuse, ui.CapTelLog)
	f.answers[ui.CapTelLog] = append([]ui.TelLogEntry{{Number: "152", Dir: "out", Result: "outgoing", At: 2}}, missedCall...)
	d.event(ui.EventTelLog, "")
	if s := text(f.top()); !strings.Contains(s, "152") || !strings.Contains(s, "13800000002") {
		t.Fatalf("telephonyd back: %q", s)
	}
}
