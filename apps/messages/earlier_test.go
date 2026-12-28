package main

import (
	"slices"
	"testing"

	"github.com/kario-os/kario/ui"
)

// Earlier messages come in a page at a time down to the first, and the
// line above them goes once there are none before; a scheduled message
// stays at the end whatever part of the conversation shows.
func TestThreadPagesBackToTheFirst(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	m := &messages{thread: peer, msgs: longThread(threadPage + 20)}
	m.msgs = append(m.msgs, ui.SMS{ID: "later", Dir: "out", Peer: peer, Text: "later", State: ui.SMSScheduled, Due: 1})
	s := m.threadScreen()
	if got := ids(s); got[0] != "earlier:20" || got[1] != "m:s21" || got[len(got)-3] != "m:later" {
		t.Fatalf("opened: %v ... %v", got[:2], got[len(got)-3:])
	}
	from := m.back(m.shownFrom(), threadPage)
	m.oldest = m.msgs[from].ID
	s = m.threadScreen()
	if got := ids(s); got[0] != "m:s1" || got[len(got)-3] != "m:later" || len(got) != threadPage+20+3 {
		t.Fatalf("back to the first: %v ... %v (%d)", got[:2], got[len(got)-3:], len(got))
	}
}

// A message scheduled long ago, far back among a conversation's thousands
// of messages, is at the end of its page as soon as it opens, read with
// the newest page, and the "Earlier messages" line does not count it
// (phone-smsd's count of the conversation does); paged back to the first
// message it stays there.
func TestLongThreadScheduledLongAgo(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	msgs := slices.Insert(longThread(3000), 10, ui.SMS{ID: "plan", Dir: "out", Peer: peer, Text: "happy birthday", At: 10,
		State: ui.SMSScheduled, Due: 4102444800})
	f := longFake(msgs)
	startMessages(t, f)
	s := f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread")
	scheduledLast := func(s ui.Screen) bool {
		got := ids(s)
		i := slices.Index(got, "text")
		return i > 0 && got[i-1] == "m:plan"
	}
	if !scheduledLast(s) {
		t.Fatalf("opened: %v", ids(s))
	}
	counted(t, s, 3000)
	for steps := 0; ids(s)[0] != "m:s1"; steps++ {
		if steps > 3000/threadPage {
			t.Fatalf("not back at the first after %d views: the page starts %v", steps, ids(s)[:2])
		}
		s = f.view(ids(s)[1], ids(s)[5])
		counted(t, s, 3000)
	}
	if !scheduledLast(s) {
		t.Fatalf("back at the first: %v", ids(s))
	}
	paged(t, f, "paged back")
}
