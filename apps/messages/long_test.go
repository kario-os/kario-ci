package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// longThread is a conversation of n messages, oldest first.
func longThread(n int) []ui.SMS {
	msgs := make([]ui.SMS, n)
	for i := range msgs {
		msgs[i] = ui.SMS{ID: fmt.Sprintf("s%d", i+1), Dir: "in", Peer: peer, Text: fmt.Sprintf("message %d", i+1), At: int64(i + 1), Read: true}
	}
	return msgs
}

// longFake is a fake Shell holding the conversation msgs, which its
// conversation list counts as phone-smsd does (scheduled ones too).
func longFake(msgs []ui.SMS) *fakeShell {
	return &fakeShell{threads: []ui.SMSThread{{Thread: "+86" + peer, Peer: peer, Count: len(msgs), Last: msgs[len(msgs)-1]}}, msgs: msgs}
}

// view is the system telling the app the thread page shows first to last.
func (f *fakeShell) view(first, last string) ui.Screen {
	f.t.Helper()
	v, _ := json.Marshal(ui.ViewState{Screen: "thread", First: first, Last: last})
	return f.do(ui.Msg{T: ui.MsgEvent, Event: ui.EventView, Value: string(v)}, "thread")
}

// paged fails the test unless each sms.list since the last look asked for
// a page: a Limit, at most threadWindow and threadPage more (what the page
// shows and what comes after it, read again after a change).
func paged(t *testing.T, f *fakeShell, what string) []ui.SMSListArgs {
	t.Helper()
	l := f.listed()
	for _, a := range l {
		if a.Limit <= 0 || a.Limit > threadWindow+threadPage {
			t.Fatalf("%s: sms.list %+v", what, l)
		}
	}
	return l
}

// counted fails the test unless the thread page of a conversation of the
// n messages s1 to sn shows some of them, in order without a gap, its
// "Earlier messages" line counting those before them and its "Later
// messages" line those after.
func counted(t *testing.T, s ui.Screen, n int) {
	t.Helper()
	var shown []int
	earlier, later := 0, 0
	for _, x := range s.Body {
		switch {
		case strings.HasPrefix(x.ID, "earlier:"):
			earlier, _ = strconv.Atoi(strings.TrimPrefix(x.ID, "earlier:"))
		case strings.HasPrefix(x.ID, "later:"):
			later, _ = strconv.Atoi(strings.TrimPrefix(x.ID, "later:"))
		case strings.HasPrefix(x.ID, "m:s"):
			if k, err := strconv.Atoi(strings.TrimPrefix(x.ID, "m:s")); err == nil {
				if len(shown) > 0 && k != shown[len(shown)-1]+1 {
					t.Fatalf("s%d after s%d", k, shown[len(shown)-1])
				}
				shown = append(shown, k)
			}
		}
	}
	if len(shown) == 0 || earlier != shown[0]-1 || later != n-shown[len(shown)-1] {
		t.Fatalf("earlier %d, later %d, around %d of the %d messages: %v", earlier, later, len(shown), n, ids(s))
	}
}

// A conversation of thousands of messages opens on its newest ones with
// its input, in a page far under the Shell's limit (which cut the newest
// messages and the input off it); the line above them coming on the
// screen brings earlier ones in before them, and each key typed sends the
// page again at that size. A message that comes is read with a page, not
// with the whole conversation.
func TestLongThreadOpensOnItsNewest(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	msgs := longThread(3000)
	f := longFake(msgs)
	startMessages(t, f)
	s := f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread")
	got := ids(s)
	if len(s.Body) > threadPage+3 || !slices.Contains(got, "m:s3000") || !slices.Contains(got, "text") || !s.View {
		t.Fatalf("opened: %d nodes; the newest %v, the input %v, told what shows %v", len(s.Body), slices.Contains(got, "m:s3000"), slices.Contains(got, "text"), s.View)
	}
	if got[0] != fmt.Sprintf("earlier:%d", 3000-threadPage) || got[1] != fmt.Sprintf("m:s%d", 3000-threadPage+1) {
		t.Fatalf("the page starts %v", got[:2])
	}
	view, _ := json.Marshal(ui.ViewState{Screen: "thread", First: got[0], Last: got[5]})
	s = f.do(ui.Msg{T: ui.MsgEvent, Event: ui.EventView, Value: string(view)}, "thread")
	if got := ids(s); got[0] != fmt.Sprintf("earlier:%d", 3000-2*threadPage) || !slices.Contains(got, "m:s3000") || !slices.Contains(got, "text") {
		t.Fatalf("the line above them shown: the page starts %v, %d nodes", got[:2], len(got))
	}
	s = f.do(action("thread", "text", "changed", "on my"), "thread")
	if len(s.Body) > 2*threadPage+3 || !slices.Contains(ids(s), "m:s3000") {
		t.Fatalf("a key typed: %d nodes", len(s.Body))
	}
	// A message that comes keeps the page where it starts and goes at its end.
	f.mu.Lock()
	f.msgs = append(slices.Clone(msgs), ui.SMS{ID: "s3001", Dir: "in", Peer: peer, Text: "new", At: 3001})
	f.threads[0].Count, f.threads[0].Last = 3001, f.msgs[3000]
	f.mu.Unlock()
	f.listed()
	s = f.do(smsEvent, "thread")
	if got := ids(s); got[0] != fmt.Sprintf("earlier:%d", 3000-2*threadPage) || !slices.Contains(got, "m:s3001") {
		t.Fatalf("a message came: the page starts %v", got[:2])
	}
	if l := paged(t, f, "a message came"); len(l) != 1 {
		t.Fatalf("a message came: sms.list %+v", l)
	}
	counted(t, s, 3001)
}

// Opening a conversation of thousands reads one page of it from
// phone-smsd, not all of it: of the 67 ms the longest took to open, 46
// were its 3000 messages read through phone-smsd and the Shell
// (docs/37-motion.md §9.2). The "Earlier messages" line counts the rest
// by the conversation list's count.
func TestLongThreadReadsOnePage(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	f := longFake(longThread(3000))
	startMessages(t, f)
	f.listed()
	s := f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread")
	if l := f.listed(); len(l) != 1 || l[0].Limit <= 0 || l[0].Limit > threadWindow || l[0].Before != "" {
		t.Fatalf("opened with sms.list %+v", l)
	}
	if got := ids(s); got[0] != fmt.Sprintf("earlier:%d", 3000-threadPage) || !slices.Contains(got, "m:s3000") {
		t.Fatalf("opened: %v ... %v", got[:2], got[max(0, len(got)-4):])
	}
	counted(t, s, 3000)
}

// Paging back through a conversation of thousands keeps its page under
// the Shell's limit with its input on it: the newest messages go under a
// "Later messages" line as earlier ones come in, and come back the same
// way as the end of the page comes on the screen; choosing the line, or
// sending, goes to the newest. Earlier messages are read a page at a time
// as the page needs them, each read once on the way back, and the two
// lines count right at every step.
func TestThreadPageStaysUnderTheLimit(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	f := longFake(longThread(3000))
	startMessages(t, f)
	s := f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread")
	view := func(first, last string) ui.Screen {
		v, _ := json.Marshal(ui.ViewState{Screen: "thread", First: first, Last: last})
		return f.do(ui.Msg{T: ui.MsgEvent, Event: ui.EventView, Value: string(v)}, "thread")
	}
	// end: the page's last two nodes above its input.
	end := func(s ui.Screen) []string {
		t.Helper()
		got := ids(s)
		i := slices.Index(got, "text")
		if i < 2 || len(s.Body) > threadWindow+5 {
			t.Fatalf("%d nodes, the input at %d: %v ... %v", len(s.Body), i, got[:2], got[max(0, len(got)-3):])
		}
		return got[i-2 : i]
	}
	for steps := 0; ids(s)[0] != "m:s1"; steps++ {
		if steps > 3000/threadPage {
			t.Fatalf("not back at the first after %d views: the page starts %v", steps, ids(s)[:2])
		}
		end(s)
		counted(t, s, 3000)
		s = view(ids(s)[1], ids(s)[5])
	}
	read := 0
	for _, a := range paged(t, f, "paged back") {
		read += a.Limit
	}
	if read > 3000+threadPage {
		t.Fatalf("paged back to the first: %d messages read", read)
	}
	if got := end(s); got[0] != fmt.Sprintf("m:s%d", threadWindow) || got[1] != fmt.Sprintf("later:%d", 3000-threadWindow) {
		t.Fatalf("back at the first: the page ends %v", got)
	}
	for steps := 0; strings.HasPrefix(end(s)[1], "later:"); steps++ {
		if steps > 3000/threadPage {
			t.Fatalf("not at the newest after %d views: the page ends %v", steps, end(s))
		}
		counted(t, s, 3000)
		got := ids(s)
		last := end(s)[0]
		s = view(got[slices.Index(got, last)-8], last)
	}
	if got := ids(s); got[0] != fmt.Sprintf("earlier:%d", 3000-threadWindow) || end(s)[1] != "m:s3000" {
		t.Fatalf("forward to the newest: the page starts %v, ends %v", got[:2], end(s))
	}
	back := func(times int) {
		t.Helper()
		for range times {
			s = view(ids(s)[1], ids(s)[5])
			counted(t, s, 3000)
		}
		if !strings.HasPrefix(end(s)[1], "later:") {
			t.Fatalf("paged back %d times: the page ends %v", times, end(s))
		}
	}
	back(1)
	s = f.do(action("thread", end(s)[1], "newest", ""), "thread")
	if got := ids(s); got[0] != fmt.Sprintf("earlier:%d", 3000-threadPage) || end(s)[1] != "m:s3000" {
		t.Fatalf("the line chosen: the page starts %v, ends %v", got[:2], end(s))
	}
	back(threadWindow/threadPage + 1)
	paged(t, f, "to the newest and back")
	send := action("thread", "text", "send", "")
	send.Fields = map[string]string{"text": "hi"}
	s = f.do(send, "thread")
	if got := ids(s); len(s.Body) > threadPage+5 || !slices.Contains(got, "m:s3000") || !slices.Contains(got, "o:1") {
		t.Fatalf("sent: %d nodes, ends %v", len(s.Body), got[max(0, len(got)-4):])
	}
}

// A change while the page is further back than the newest (a message
// came, one it shows was delivered) reads what the page shows and the
// newest messages, not all that was read: the page stays where it was
// with the change on it, its "Later messages" line counts the new one,
// and choosing that line shows it.
func TestLongThreadFarBackGetsChanges(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	msgs := longThread(3000)
	for i := range msgs {
		msgs[i].Dir, msgs[i].State = "out", ui.SMSSent
	}
	f := longFake(msgs)
	startMessages(t, f)
	s := f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread")
	for range 10 {
		s = f.view(ids(s)[1], ids(s)[5])
	}
	got := ids(s)
	later := got[slices.Index(got, "text")-1]
	if !strings.HasPrefix(later, "later:") {
		t.Fatalf("paged back: the page ends %v", got[len(got)-4:])
	}
	counted(t, s, 3000)
	first, _ := strconv.Atoi(strings.TrimPrefix(got[1], "m:s"))
	f.mu.Lock()
	f.msgs[first+5].State = ui.SMSDelivered
	f.msgs = append(f.msgs, ui.SMS{ID: "s3001", Dir: "in", Peer: peer, Text: "new", At: 3001})
	f.threads[0].Count = 3001
	delivered := tr.T("Delivered · %s", stamp(f.msgs[first+5].At))
	f.mu.Unlock()
	f.listed()
	s = f.do(smsEvent, "thread")
	if l := paged(t, f, "a change far back"); len(l) > 2 {
		t.Fatalf("a change far back: sms.list %+v", l)
	}
	if got := ids(s); got[1] != fmt.Sprintf("m:s%d", first) {
		t.Fatalf("a change far back: the page starts %v, not at s%d", got[:2], first)
	}
	if !slices.ContainsFunc(s.Body, func(n ui.Node) bool { return n.ID == fmt.Sprintf("m:s%d", first+6) && n.Subtitle == delivered }) {
		t.Fatalf("s%d not shown delivered", first+6)
	}
	counted(t, s, 3001)
	got = ids(s)
	s = f.do(action("thread", got[slices.Index(got, "text")-1], "newest", ""), "thread")
	if !slices.Contains(ids(s), "m:s3001") {
		t.Fatalf("the newest: %v", ids(s))
	}
	counted(t, s, 3001)
}
