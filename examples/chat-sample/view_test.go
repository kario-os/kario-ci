package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// A long chat opens on its newest chatPage messages under a line saying
// how many come before, with an ID for that count (the Shell keeps the
// messages that showed in place, not the line). The system saying that
// the page shows one of the
// first chatAhead messages, or that the line came on the screen
// (ui.EventView), puts chatPage more before them; what shows lower down,
// the line staying on the screen, or a chat no longer open, adds none; OK
// on the line does it too, and a message deleted above the page leaves
// it where it was.
func TestEarlierMessagesWhenTheTopShows(t *testing.T) {
	c, _, msgs := started(t)
	drain(msgs)
	const n = 120
	var cv *convo
	onLoop(c, func() {
		cv = c.find("lisi")
		var ms []*message
		for i := range n {
			ms = append(ms, &message{from: cv.id, text: fmt.Sprintf("message %d", i)})
		}
		c.addMsgs(cv, ms, false)
		c.enter(cv)
	})
	total := n + 2
	page := func(why string, earlier int, first string) ui.Screen {
		t.Helper()
		var s ui.Screen
		onLoop(c, func() { s = c.chatScreen(cv) })
		var row []ui.Node
		if earlier > 0 {
			row = []ui.Node{{ID: fmt.Sprintf("earlier:%d", earlier), Title: fmt.Sprintf("Earlier messages: %d", earlier)}}
		}
		wantLen := len(row) + total - earlier + 1
		switch {
		case !s.View:
			t.Fatalf("%s: the chat's page does not ask what shows", why)
		case len(s.Body) != wantLen:
			t.Fatalf("%s: %d nodes, want %d", why, len(s.Body), wantLen)
		case len(row) > 0 && (s.Body[0].ID != row[0].ID || s.Body[0].Title != row[0].Title || s.Body[0].PrimaryAction() == nil):
			t.Fatalf("%s: first %+v, want the line %q with OK on it", why, s.Body[0], row[0].Title)
		case s.Body[len(row)].Title != first:
			t.Fatalf("%s: the first message %q, want %q", why, s.Body[len(row)].Title, first)
		}
		return s
	}
	viewed := func(screen, first string) {
		onLoop(c, func() { c.viewed(sdk.ViewEvent{Screen: screen, First: first, Last: "compose"}) })
	}
	s := page("opened", total-chatPage, "message 70")
	viewed(s.ID, s.Body[1+chatAhead].ID)
	page("lower down shows", total-chatPage, "message 70")
	viewed(s.ID, s.Body[chatAhead].ID)
	s = page("the page's 10th message shows", total-2*chatPage, "message 20")
	onLoop(c, func() { c.deleteMsg(cv, cv.msgs[0]) })
	total--
	s = page("a message above it deleted", total-2*chatPage, "message 20")
	onLoop(c, func() { c.popped(s.ID) })
	viewed(s.ID, s.Body[0].ID)
	onLoop(c, func() { c.enter(cv) })
	s = page("opened again", total-chatPage, "message 70")
	viewed(s.ID, s.Body[0].ID)
	s = page("the line shows", total-2*chatPage, "message 20")
	viewed(s.ID, s.Body[0].ID)
	page("the line still shows", total-2*chatPage, "message 20")
	onLoop(c, func() { c.action(sdkAction(s.ID, "earlier", "earlier", "")) })
	page("OK on the line", 0, "Remember to reply before you leave work today")
}

// A push may bring a server's backlog: its messages come in one change,
// with one notification, of the last.
func TestBacklogInOnePush(t *testing.T) {
	c, _, msgs := started(t)
	onLoop(c, func() {
		c.pushData(ui.PushEvent{}, []byte(`{"type":"msg","peer":"lisi","texts":["one","two","three"]}`))
	})
	n := until(t, msgs, "no notification", func(m ui.Msg) bool { return m.T == ui.MsgNotify })
	if n.Notif.Body != "three" {
		t.Fatalf("notified %+v, want the last message", n.Notif)
	}
	end := time.After(300 * time.Millisecond)
	for wait := true; wait; {
		select {
		case m := <-msgs:
			if m.T == ui.MsgNotify {
				t.Fatalf("a second notification: %+v", m.Notif)
			}
		case <-end:
			wait = false
		}
	}
	var got []string
	onLoop(c, func() {
		cv := c.find("lisi")
		for _, m := range cv.msgs {
			got = append(got, m.text)
		}
		if cv.unread != 2+3 {
			t.Errorf("%d unread, want 5", cv.unread)
		}
	})
	if strings.Join(got[len(got)-3:], ",") != "one,two,three" {
		t.Errorf("Li Si's messages: %q", got)
	}
}
