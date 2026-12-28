package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// OK in the search is OK on the first result, the centre soft key naming
// it (docs/33 §1.2: an input comes with its submit), as in Contacts: it
// opens the first conversation whose name holds what was typed, else that
// of the newest message found. With nothing typed or found the field has
// no submit, and OK goes on down the page as in any field without one.
// Over a hundred results the first is the newest still, whichever part of
// them the page carries.
func TestOKInTheSearchOpensTheFirstFound(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	const bob = "13900000002"
	field := func(s ui.Screen) (submit, label string) {
		for _, n := range s.Body {
			if n.ID == "q" {
				submit = n.Submit
			}
		}
		for _, a := range s.Actions {
			if a.ID == submit && a.Hidden {
				label = a.Label
			}
		}
		return submit, label
	}
	lunchAnn := ui.SMS{ID: "a1", Dir: "in", Peer: peer, Name: "Ann", Text: "lunch at noon", At: 1}
	lunchBob := ui.SMS{ID: "b1", Dir: "in", Peer: bob, Text: "lunch tomorrow?", At: 2}
	f := &fakeShell{threads: []ui.SMSThread{
		{Thread: "+86" + bob, Peer: bob, Count: 1, Last: lunchBob},
		{Thread: "+86" + peer, Peer: peer, Name: "Ann", Count: 1, Last: lunchAnn},
	}, msgs: []ui.SMS{lunchAnn, lunchBob}}
	startMessages(t, f)
	if submit, _ := field(f.do(action("list", "", "search", ""), "search")); submit != "" {
		t.Errorf("search opened: submit %q", submit)
	}
	for _, tc := range []struct{ query, submit string }{{" ", ""}, {"lunch", "open-first"}, {"ann", "open-first"}, {"", ""}} {
		s := f.do(action("search", "q", "changed", tc.query), "search")
		if submit, label := field(s); submit != tc.submit || tc.submit != "" && label != tr.T("Open") {
			t.Errorf("searching %q: submit %q labelled %q", tc.query, submit, label)
		}
	}

	// ok presses OK in the field holding query and gives the conversation
	// that opened, then goes back to the search.
	ok := func(query string) string {
		t.Helper()
		f.listed()
		f.do(action("search", "q", "open-first", query), "thread")
		opened := ""
		for _, a := range f.listed() {
			if a.Peer != "" {
				opened = a.Peer
			}
		}
		f.do(ui.Msg{T: ui.MsgPopped, ScreenID: "thread"}, "search")
		return opened
	}
	f.do(action("search", "q", "changed", "lunch"), "search")
	if p := ok("lunch"); p != bob {
		t.Errorf("OK searching “lunch” opened %q, not the newest message's %s", p, bob)
	}
	f.do(action("search", "q", "changed", "ann"), "search")
	if p := ok("ann"); p != peer {
		t.Errorf("OK searching “ann” opened %q, not Ann's conversation %s", p, peer)
	}

	f.mu.Lock()
	f.msgs = nil
	f.mu.Unlock()
	if submit, _ := field(f.do(action("search", "q", "changed", "zzz"), "search")); submit != "" {
		t.Errorf("nothing found: submit %q", submit)
	}
	n := f.pageCount()
	f.send(action("search", "q", "open-first", "zzz"))
	f.do(action("search", "q", "changed", "zz"), "search")
	f.mu.Lock()
	pushed := slices.ContainsFunc(f.pages[n:], func(s ui.Screen) bool { return s.ID == "thread" })
	f.mu.Unlock()
	if pushed {
		t.Errorf("an OK that came with nothing found opened a conversation")
	}

	msgs := longThread(500)
	msgs[len(msgs)-1].Peer = bob
	f.mu.Lock()
	f.msgs = msgs
	f.mu.Unlock()
	s := f.do(action("search", "q", "changed", "message"), "search")
	for steps := 0; !strings.HasPrefix(ids(s)[1], "before:"); steps++ {
		if steps > len(msgs)/listPage {
			t.Fatalf("the results' part still at their start after %d views", steps)
		}
		got := ids(s)
		s = f.seen("search", got[len(got)-12], got[len(got)-2])
	}
	if p := ok("message"); p != bob {
		t.Errorf("OK with the part at %s opened %q, not the newest message's %s", ids(s)[1], p, bob)
	}
}
