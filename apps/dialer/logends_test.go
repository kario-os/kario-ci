package main

import (
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// logReads counts the dialer's reads of the call log.
func logReads(f *fakePages) int {
	n := 0
	for _, r := range f.called {
		if r.cap == ui.CapTelLog {
			n++
		}
	}
	return n
}

// A dial hung up on the call screen before the modem answered it brings the
// main page back at once, before telephonyd has logged the call, and the
// call's row came only when the dialer was opened again (r115's failure
// screen: no 10086 row 8 s after the call). Its end, after the dial's answer
// or before it, reads the recent calls again.
func TestDialHungUpEarlyShowsInRecentCalls(t *testing.T) {
	for _, endFirst := range []bool{false, true} {
		f := &fakePages{answers: map[string]any{}}
		d := newDialer(f)
		d.reload(f.Reset)
		d.dial("10086")
		d.callEvent(ui.TelCall{ID: "c1", Number: "10086", Dir: "out", State: "dialing"})
		d.callAction(ui.ActionHangup)
		if f.top().ID != "main" {
			t.Fatalf("hung up before the modem answered: top %q", f.top().ID)
		}
		f.answers[ui.CapTelLog] = []ui.TelLogEntry{{Number: "10086", Dir: "out", Result: "outgoing", At: 3}}
		if endFirst {
			d.callEvent(ui.TelCall{ID: "c1", Number: "10086", Dir: "out", State: "ended", Reason: "failed"})
			f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
		} else {
			f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
			f.answer(t, ui.CapTelHangup, nil, nil)
			d.callEvent(ui.TelCall{ID: "c1", Number: "10086", Dir: "out", State: "ended", Reason: "hangup"})
		}
		if s := text(f.top()); f.top().ID != "main" || !strings.Contains(s, "10086") {
			t.Errorf("ended before the dial's answer %v: top %q, recent calls %q", endFirst, f.top().ID, s)
		}
	}
}

// A call that rang in on the system's screen and ended there (missed,
// declined, or from a blocked number the Shell declined unheard: it passes
// on only that call's end) was missing from the recent calls while the
// dialer's main page stayed up.
func TestCallEndedAwayShowsInRecentCalls(t *testing.T) {
	for _, tc := range []struct {
		reason, result string
		rang           bool
	}{{"missed", "missed", true}, {"rejected", "rejected", true}, {"rejected", "blocked", false}} {
		f := &fakePages{answers: map[string]any{}}
		d := newDialer(f)
		d.reload(f.Reset)
		in := ui.TelCall{ID: "c2", Number: "13800000002", Dir: "in", State: "incoming"}
		if tc.rang {
			d.callEvent(in)
		}
		f.answers[ui.CapTelLog] = []ui.TelLogEntry{{Number: in.Number, Dir: "in", Result: tc.result, At: 4}}
		in.State, in.Reason = "ended", tc.reason
		d.callEvent(in)
		if s := text(f.top()); f.top().ID != "main" || !strings.Contains(s, in.Number) {
			t.Errorf("a %s call: top %q, recent calls %q", tc.result, f.top().ID, s)
		}
	}
}

// The call screen keeps the main page from being read under it: a waiting
// call that rang out reads nothing while the call goes on, and the end of
// the last call reads the lists once, as the call screen goes.
func TestRecentCallsReadOnceTheCallScreenGoes(t *testing.T) {
	d, f := newTest()
	d.dial("152")
	f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
	d.callEvent(ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "active", Connected: 100})
	n := logReads(f)
	d.callEvent(ui.TelCall{ID: "c2", Number: "13800000002", Dir: "in", State: "incoming"})
	d.callEvent(ui.TelCall{ID: "c2", Number: "13800000002", Dir: "in", State: "ended", Reason: "missed"})
	if logReads(f) != n || f.top().ID != "call" {
		t.Fatalf("a waiting call rang out: %d call log reads, top %q", logReads(f)-n, f.top().ID)
	}
	f.answers = map[string]any{ui.CapTelLog: []ui.TelLogEntry{
		{Number: "152", Dir: "out", Result: "outgoing", At: 6, Duration: 4},
		{Number: "13800000002", Dir: "in", Result: "missed", At: 5},
	}}
	d.callEvent(ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "ended", Reason: "hangup", Connected: 100, Ended: 104})
	if s := text(f.top()); logReads(f) != n+1 || f.top().ID != "main" || !strings.Contains(s, "152") || !strings.Contains(s, "13800000002") {
		t.Errorf("the call ended: %d call log reads, top %q, recent calls %q", logReads(f)-n, f.top().ID, s)
	}
}
