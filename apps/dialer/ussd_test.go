package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// The network message page is up at once, waiting, while the network
// takes its seconds; its answer, or why there is none, comes on it.
func TestUSSDPageFirst(t *testing.T) {
	d, f := newTest()
	d.ussd("*100#")
	if top := f.top(); top.ID != "ussd" || !top.Busy || !strings.Contains(text(top), tr.T("Sending %s…", "*100#")) {
		t.Fatalf("before the network answered: %+v", top)
	}
	f.answer(t, ui.CapTelUSSD, ui.USSDReply{State: "input", Text: "1 Balance\n2 Data"}, nil)
	if top := f.top(); top.ID != "ussd" || top.Busy || !strings.Contains(text(top), "1 Balance") || len(f.stack) != 2 {
		t.Fatalf("answered: %d pages, %+v", len(f.stack), top)
	}
	d.action(sdkAction("ussd", "ussd_reply"))
	f.answer(t, ui.CapTelUSSD, nil, errors.New("timeout"))
	if top := f.top(); top.ID != "ussd" || top.Busy || !strings.Contains(text(top), tr.T("No answer from the network: %v", "timeout")) || len(f.stack) != 2 {
		t.Fatalf("no answer: %d pages, %+v", len(f.stack), top)
	}
}

// Left while it waits, the page ends the session, and the network's late
// answer does not put it back.
func TestUSSDLeftWhileWaiting(t *testing.T) {
	d, f := newTest()
	d.ussd("*100#")
	f.Pop()
	d.popped("ussd")
	f.answer(t, ui.CapTelUSSD, ui.USSDReply{State: "done", Text: "Balance 10"}, nil)
	if top := f.top(); top.ID == "ussd" {
		t.Fatalf("the late answer came back: %+v", top)
	}
	for _, r := range f.reqs {
		if r.cap == ui.CapTelUSSD && r.args.(ui.USSDArgs).Cancel {
			return
		}
	}
	t.Fatal("the session was not ended")
}
