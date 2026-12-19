package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// manyThreads is a list of n conversations, newest first as phone-smsd
// orders it: a verification code from another 106 number each, every
// third one unread.
func manyThreads(n int) []ui.SMSThread {
	threads := make([]ui.SMSThread, n)
	for i := range threads {
		p := fmt.Sprintf("1069%07d", i+1)
		threads[i] = ui.SMSThread{Thread: p, Peer: p, Count: 1,
			Last: ui.SMS{ID: fmt.Sprintf("v%d", i+1), Dir: "in", Peer: p, Text: fmt.Sprintf("Your code is %06d", i+1), At: int64(2*n - i)}}
		if i%3 == 0 {
			threads[i].Unread = 1
		}
	}
	return threads
}

// seen is the system telling the app that page screen shows first to
// last; it returns the page the app sends again for it.
func (f *fakeShell) seen(screen, first, last string) ui.Screen {
	f.t.Helper()
	v, _ := json.Marshal(ui.ViewState{Screen: screen, First: first, Last: last})
	return f.do(ui.Msg{T: ui.MsgEvent, Event: ui.EventView, Value: string(v)}, screen)
}

// conversations are the conversations the list's page carries, by node ID.
func conversations(s ui.Screen) []string {
	var out []string
	for _, id := range ids(s) {
		if strings.HasPrefix(id, "t:") {
			out = append(out, id)
		}
	}
	return out
}

// A phone that has had codes from another number every week for years
// holds over a thousand conversations: the list opens on the newest, with
// their unread counts, in a page far under the Shell's limit (which left
// the oldest out of reach). Its end coming on the screen brings the next
// ones in and lets the first go, down to the oldest; its start coming on
// the screen brings them back.
func TestThousandsOfConversations(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	const n = 1500
	threads := manyThreads(n)
	f := &fakeShell{threads: threads}
	s := startMessages(t, f)
	got := ids(s)
	if len(s.Body) > listPage+2 || !s.View || got[0] != "all" || got[1] != "t:"+threads[0].Peer || got[len(got)-1] != fmt.Sprintf("after:%d", n-listPage) {
		t.Fatalf("opened: %d nodes, told what shows %v, %v ... %v", len(s.Body), s.View, got[:min(2, len(got))], got[len(got)-1])
	}
	if s.Body[1].Badge != "1" || s.Body[2].Badge != "" {
		t.Fatalf("unread counts: %q, %q", s.Body[1].Badge, s.Body[2].Badge)
	}
	oldest := "t:" + threads[n-1].Peer
	for steps := 0; !slices.Contains(got, oldest); steps++ {
		if steps > n/listPage {
			t.Fatalf("not at the oldest after %d views: the page ends %v", steps, got[len(got)-1])
		}
		s = f.seen("list", got[len(got)-12], got[len(got)-2])
		if got = ids(s); len(s.Body) > listWindow+2 {
			t.Fatalf("moving down: %d nodes", len(s.Body))
		}
	}
	if got[0] != fmt.Sprintf("before:%d", n-listWindow) || got[1] != "t:"+threads[n-listWindow].Peer || got[len(got)-1] != oldest {
		t.Fatalf("at the oldest: %v ... %v", got[:2], got[len(got)-1])
	}
	if s.Body[1].Badge != "1" || s.Body[2].Badge != "" {
		t.Fatalf("unread counts at the oldest: %q, %q", s.Body[1].Badge, s.Body[2].Badge)
	}
	s = f.seen("list", got[0], got[10])
	if got = ids(s); got[0] != fmt.Sprintf("before:%d", n-listWindow-listPage) || got[1] != "t:"+threads[n-listWindow-listPage].Peer || got[len(got)-1] != fmt.Sprintf("after:%d", listPage) {
		t.Fatalf("its start shown: %v ... %v", got[:2], got[len(got)-1])
	}
}

// A message that comes keeps the list's page where it is. At the top a new
// number's conversation shows first, under the line that holds the top in
// place (a page that is told what shows is held by its first node that
// showed). Far down, gone there with OK on the line under the page (a
// renderer that sends no view), the page keeps the conversations it
// carried, the oldest among them: a new number's coming at the top does
// not move it a place, and one it carries going to the top takes only
// that one away.
func TestNewMessageKeepsTheListWhereItIs(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	const n = 1500
	threads := manyThreads(n)
	f := &fakeShell{threads: slices.Clone(threads)}
	s := startMessages(t, f)
	came := func(th ui.SMSThread) ui.Screen {
		t.Helper()
		f.mu.Lock()
		f.threads = slices.DeleteFunc(f.threads, func(x ui.SMSThread) bool { return x.Peer == th.Peer })
		f.threads = slices.Insert(f.threads, 0, th)
		f.mu.Unlock()
		return f.do(smsEvent, "list")
	}
	code := func(p string, k int) ui.SMSThread {
		return ui.SMSThread{Thread: p, Peer: p, Count: 1, Unread: 1, Last: ui.SMS{ID: fmt.Sprintf("n%d", k), Dir: "in", Peer: p, Text: "Your code is 2468", At: int64(10*n + k)}}
	}
	s = came(code("10680000001", 1))
	got := ids(s)
	if got[0] != "all" || got[1] != "t:10680000001" || got[2] != "t:"+threads[0].Peer || s.Body[1].Badge != "1" || len(s.Body) > listPage+2 {
		t.Fatalf("a message at the top: %d nodes, %v", len(s.Body), got[:min(3, len(got))])
	}
	for steps := 0; strings.HasPrefix(got[len(got)-1], "after:"); steps++ {
		if steps > n/listPage+1 {
			t.Fatalf("not at the oldest after %d times OK: the page ends %v", steps, got[len(got)-1])
		}
		s = f.do(action("list", got[len(got)-1], "list-after", ""), "list")
		if got = ids(s); len(s.Body) > listWindow+2 {
			t.Fatalf("moving down: %d nodes", len(s.Body))
		}
	}
	carried := conversations(s)
	if got[0] != fmt.Sprintf("before:%d", n+1-listWindow) || carried[len(carried)-1] != "t:"+threads[n-1].Peer {
		t.Fatalf("at the oldest: %v ... %v", got[:2], got[len(got)-1])
	}
	s = came(code("10680000002", 2))
	if c := conversations(s); !slices.Equal(c, carried) || ids(s)[0] != fmt.Sprintf("before:%d", n+2-listWindow) {
		t.Fatalf("a new number's message far down: %v, %v ... %v; carried %v ... %v", ids(s)[0], c[0], c[len(c)-1], carried[0], carried[len(carried)-1])
	}
	moved := threads[n-100]
	moved.Unread, moved.Last = 1, ui.SMS{ID: "n3", Dir: "in", Peer: moved.Peer, Text: "Your code is 1357", At: int64(10*n + 3)}
	s = came(moved)
	want := slices.DeleteFunc(slices.Clone(carried), func(id string) bool { return id == "t:"+moved.Peer })
	if c := conversations(s); !slices.Equal(c, want) || len(s.Body) > listWindow+2 {
		t.Fatalf("one it carries went to the top: %d nodes, %v ... %v", len(s.Body), c[0], c[len(c)-1])
	}
}

// A search that finds thousands of messages (codes from one number for
// years) carries a part of them, in a page far under the Shell's limit,
// each message its own node: the Shell finds the focus by its ID, and the
// messages of one number all had that number's, so the focus going down
// past the second came back to the first. Its end coming on the screen
// brings the next ones, down to the oldest message, which opens its
// conversation; what the search holds changing starts again at the top.
func TestSearchFindingThousands(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	const n = 1500
	f := longFake(longThread(n))
	startMessages(t, f)
	f.do(action("list", "", "search", ""), "search")
	s := f.do(action("search", "q", "changed", "message"), "search")
	once := func(s ui.Screen) {
		t.Helper()
		got := ids(s)
		if len(slices.Compact(slices.Sorted(slices.Values(got)))) != len(got) {
			t.Fatalf("a node ID twice on the page: %v ...", got[:min(4, len(got))])
		}
	}
	got := ids(s)
	once(s)
	if len(s.Body) > listPage+4 || !s.View || got[1] != fmt.Sprintf("f:s%d", n) || got[len(got)-1] != fmt.Sprintf("after:%d", n-listPage) {
		t.Fatalf("searched: %d nodes, told what shows %v, %v ... %v", len(s.Body), s.View, got[:2], got[len(got)-1])
	}
	for steps := 0; !slices.Contains(got, "f:s1"); steps++ {
		if steps > n/listPage {
			t.Fatalf("not at the oldest after %d views: the page ends %v", steps, got[len(got)-1])
		}
		s = f.seen("search", got[len(got)-12], got[len(got)-2])
		once(s)
		if got = ids(s); len(s.Body) > listWindow+4 {
			t.Fatalf("moving down: %d nodes", len(s.Body))
		}
	}
	if got[1] != fmt.Sprintf("before:%d", n-listWindow) || got[len(got)-1] != "f:s1" {
		t.Fatalf("at the oldest: %v ... %v", got[:3], got[len(got)-1])
	}
	if s = f.do(action("search", "f:s1", ui.ActionOpen, ""), "thread"); !slices.Contains(ids(s), fmt.Sprintf("m:s%d", n)) {
		t.Fatalf("the oldest opened: %v", ids(s)[:min(3, len(ids(s)))])
	}
	f.do(ui.Msg{T: ui.MsgPopped, ScreenID: "thread"}, "search")
	if s = f.do(action("search", "q", "changed", "message 1"), "search"); ids(s)[1] != fmt.Sprintf("f:s%d", n) {
		t.Fatalf("searched again: %v", ids(s)[:2])
	}
}
