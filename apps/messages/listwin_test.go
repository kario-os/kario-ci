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
	if len(s.Body) > listPage+4 || !s.View || got[1] != fmt.Sprintf("f:s%d", n) || !strings.HasPrefix(got[len(got)-1], "after:") {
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

// part are the IDs of one list's nodes on the Blocked page: its entries
// (IDs starting with prefix) and its lines (name-before:n, name-after:n).
func part(s ui.Screen, prefix, name string) []string {
	var out []string
	for _, id := range ids(s) {
		if strings.HasPrefix(id, prefix) || strings.HasPrefix(id, name+"-") {
			out = append(out, id)
		}
	}
	return out
}

// title is the title of the node id on s.
func title(s ui.Screen, id string) string {
	for _, n := range s.Body {
		if n.ID == id {
			return n.Title
		}
	}
	return ""
}

// A phone that blocked each spam number as it came holds thousands of
// blocked numbers, and of their conversations: the Blocked page carries a
// part of each of its lists, in a page under the Shell's limit (which cut
// the whole page there, the words and the conversations under the numbers
// out of reach), each part moving along its list as its ends come on the
// screen and the others staying. Down to the last number, which unblocks
// with the part staying there; to the oldest conversation, which opens,
// and back up; OK on the lines moves a part too (a renderer that sends no
// view), down to the last word.
func TestThousandsBlocked(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	const n = 3000
	threads := manyThreads(n)
	numbers, words := make([]string, n), make([]string, n)
	for i := range n {
		numbers[i], words[i] = threads[i].Peer, fmt.Sprintf("loan %d", i+1)
	}
	f := &fakeShell{threads: []ui.SMSThread{firstThread}, blocks: ui.BlockList{Numbers: slices.Clone(numbers), Words: words}, blockedThreads: threads}
	startMessages(t, f)
	s := f.do(action("list", "", "blocked", ""), "blocked")
	lists := [][2]string{{"b:", "numbers"}, {"w:", "words"}, {"bt:", "threads"}}
	firsts := []string{"b:" + numbers[0], "w:" + words[0], "bt:" + threads[0].Peer}
	// The conversations are read readPage at a time.
	afters := []int{n - listPage, n - listPage, readPage - listPage}
	if len(s.Body) > 3*(listPage+2)+4 || !s.View {
		t.Fatalf("opened: %d nodes, told what shows %v", len(s.Body), s.View)
	}
	for i, l := range lists {
		if p := part(s, l[0], l[1]); len(p) < 2 || p[0] != firsts[i] || p[len(p)-1] != fmt.Sprintf("%s-after:%d", l[1], afters[i]) {
			t.Fatalf("opened: the %s %v ... %v", l[1], p[:min(1, len(p))], p[max(0, len(p)-1):])
		}
	}
	// under fails the test unless each list's part on s carries listWindow
	// of its entries at most, those of the lists other than moved as on
	// the page before, was.
	under := func(was, s ui.Screen, moved string) {
		t.Helper()
		for _, l := range lists {
			p := part(s, l[0], l[1])
			if len(p) > listWindow+2 || l[1] != moved && p[0] != part(was, l[0], l[1])[0] {
				t.Fatalf("moving the %s: the %s %d nodes, %v ...", moved, l[1], len(p), p[0])
			}
		}
		if len(s.Body) >= ui.MaxScreenNodes {
			t.Fatalf("moving the %s: %d nodes", moved, len(s.Body))
		}
	}
	walk := func(prefix, name, last string) {
		t.Helper()
		for steps := 0; ; steps++ {
			p := part(s, prefix, name)
			if slices.Contains(p, last) {
				return
			}
			if steps > n/listPage {
				t.Fatalf("not at the last of the %s after %d views: %v", name, steps, p[len(p)-1])
			}
			was := s
			s = f.seen("blocked", p[len(p)-12], p[len(p)-2])
			under(was, s, name)
		}
	}

	walk("b:", "numbers", "b:"+numbers[n-1])
	if p := part(s, "b:", "numbers"); p[0] != fmt.Sprintf("numbers-before:%d", n-listWindow) || p[len(p)-1] != "b:"+numbers[n-1] {
		t.Fatalf("at the last number: %v ... %v", p[0], p[len(p)-1])
	}
	gone := numbers[n-50]
	s = f.do(action("blocked", "b:"+gone, "unblock", ""), "blocked")
	if p := part(s, "b:", "numbers"); slices.Contains(p, "b:"+gone) || p[0] != fmt.Sprintf("numbers-before:%d", n-listWindow) ||
		p[len(p)-1] != "b:"+numbers[n-1] || !says(s, tr.T("Blocked numbers (%d)", n-1)) {
		t.Fatalf("one unblocked far down: %v ... %v, %d nodes", p[0], p[len(p)-1], len(p))
	}

	oldest := "bt:" + threads[n-1].Peer
	walk("bt:", "threads", oldest)
	f.listed()
	f.do(action("blocked", oldest, ui.ActionOpen, ""), "thread")
	if l := f.listed(); len(l) == 0 || l[0].Peer != threads[n-1].Peer || l[0].Folder != ui.SMSFolderBlocked {
		t.Fatalf("the oldest opened with sms.list %+v", l)
	}
	s = f.do(ui.Msg{T: ui.MsgPopped, ScreenID: "thread"}, "blocked")
	p := part(s, "bt:", "threads")
	if p[0] != fmt.Sprintf("threads-before:%d", n-listWindow) || p[len(p)-1] != oldest {
		t.Fatalf("back from the oldest: %v ... %v", p[0], p[len(p)-1])
	}
	s = f.seen("blocked", p[0], p[10])
	if p := part(s, "bt:", "threads"); p[0] != fmt.Sprintf("threads-before:%d", n-listWindow-listPage) || p[len(p)-1] != fmt.Sprintf("threads-after:%d", listPage) {
		t.Fatalf("its start shown: %v ... %v", p[0], p[len(p)-1])
	}

	for steps := 0; ; steps++ {
		p := part(s, "w:", "words")
		if slices.Contains(p, "w:"+words[n-1]) {
			break
		}
		if steps > n/listPage {
			t.Fatalf("not at the last word after %d times OK: %v", steps, p[len(p)-1])
		}
		s = f.do(action("blocked", p[len(p)-1], "words-after", ""), "blocked")
		if p := part(s, "w:", "words"); len(p) > listWindow+2 {
			t.Fatalf("OK on the words' line: %d nodes", len(p))
		}
	}
}

// Thousands of blocked senders' conversations are read from phone-smsd a
// page at a time, newest first, each once, as the Blocked page's part of
// them moves along: each opening and each change read all of them, a
// summary each. Until the oldest is read the line under the part says how
// many more there are at least. A message from one far down reads them
// again from listPage before the part, which stays, in a few calls (each
// change with the part at the oldest read again from the newest, 26
// calls); those before come again as the part comes back up to them, the
// one the message came from at the top. A page that cannot be read
// (phone-smsd restarting) leaves what was read; the "sms" event reads
// again.
func TestBlockedThreadsReadByPages(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	const n = 5000
	threads := manyThreads(n)
	f := &fakeShell{threads: []ui.SMSThread{firstThread}, blocks: ui.BlockList{Numbers: []string{"1069*"}}, blockedThreads: slices.Clone(threads)}
	startMessages(t, f)
	read := map[string]bool{}
	// pages fails the test unless each sms.threads of the blocked folder
	// since it last looked read a page of conversations not read before;
	// it gives how many.
	pages := func(what string) int {
		t.Helper()
		l := f.blockedListed()
		for _, a := range l {
			f.mu.Lock()
			page, _ := smsdThreads(f.blockedThreads, a)
			f.mu.Unlock()
			if a.Limit <= 0 || a.Limit > listWindow {
				t.Fatalf("%s: sms.threads %+v", what, a)
			}
			for _, x := range page {
				if read[x.Thread] {
					t.Fatalf("%s: %s read again by sms.threads %+v", what, x.Thread, a)
				}
				read[x.Thread] = true
			}
		}
		return len(l)
	}
	s := f.do(action("list", "", "blocked", ""), "blocked")
	p := part(s, "bt:", "threads")
	if k := pages("opened"); k != 1 || !s.View || len(s.Body) > listPage+8 || len(p) < 2 || p[0] != "bt:"+threads[0].Peer ||
		title(s, p[len(p)-1]) != tr.T("At least %d more conversations", len(read)-listPage) {
		t.Fatalf("opened: %d sms.threads, %d nodes, told what shows %v, %v", k, len(s.Body), s.View, p[max(0, len(p)-1):])
	}
	oldest := "bt:" + threads[n-1].Peer
	for steps := 0; !slices.Contains(p, oldest); steps++ {
		if steps > n/listPage {
			t.Fatalf("not at the oldest after %d views: the part ends %v", steps, p[len(p)-1])
		}
		s = f.seen("blocked", p[len(p)-12], p[len(p)-2])
		pages("moving down")
		if p = part(s, "bt:", "threads"); len(p) > listWindow+2 || len(s.Body) > listWindow+8 || p[len(p)-1] != oldest && !strings.HasPrefix(p[len(p)-1], "threads-after:") {
			t.Fatalf("moving down: %d nodes, the part %d, ends %v", len(s.Body), len(p), p[len(p)-1])
		}
	}
	if len(read) != n || p[0] != fmt.Sprintf("threads-before:%d", n-listWindow) || p[len(p)-1] != oldest {
		t.Fatalf("at the oldest: %d read, %v ... %v", len(read), p[0], p[len(p)-1])
	}

	f.mu.Lock()
	moved := f.blockedThreads[n-10]
	moved.Count++
	moved.Last = ui.SMS{ID: "again", Dir: "in", Peer: moved.Peer, Text: "Your loan is approved", At: int64(10 * n), Read: true}
	f.blockedThreads = slices.Insert(slices.Delete(f.blockedThreads, n-10, n-9), 0, moved)
	f.mu.Unlock()
	clear(read)
	s = f.do(smsEvent, "blocked")
	k := pages("a message came")
	if p = part(s, "bt:", "threads"); k > 3 || len(read) > listWindow+2*listPage || p[0] != fmt.Sprintf("threads-before:%d", n-listWindow) ||
		p[len(p)-1] != oldest || slices.Contains(p, "bt:"+moved.Peer) {
		t.Fatalf("a message far down: %d sms.threads, %d read, %v ... %v", k, len(read), p[0], p[len(p)-1])
	}
	for steps := 0; p[0] != "bt:"+moved.Peer; steps++ {
		if steps > n/listPage {
			t.Fatalf("not at the newest after %d views: the part starts %v", steps, p[0])
		}
		s = f.seen("blocked", p[1], p[12])
		pages("moving up")
		if p = part(s, "bt:", "threads"); len(p) > listWindow+2 || len(s.Body) > listWindow+8 {
			t.Fatalf("moving up: %d nodes, the part %d", len(s.Body), len(p))
		}
	}
	if len(read) != n || p[1] != "bt:"+threads[0].Peer {
		t.Fatalf("back at the newest: %d read, %v", len(read), p[:2])
	}

	f.send(ui.Msg{T: ui.MsgPopped, ScreenID: "blocked"})
	clear(read)
	s = f.do(action("list", "", "blocked", ""), "blocked")
	if k := pages("opened again"); k != 1 || part(s, "bt:", "threads")[0] != "bt:"+moved.Peer {
		t.Fatalf("opened again: %d sms.threads, %v", k, part(s, "bt:", "threads")[0])
	}
	f.setDown(true)
	p = part(s, "bt:", "threads")
	s = f.seen("blocked", p[len(p)-12], p[len(p)-2])
	if p = part(s, "bt:", "threads"); says(s, awayText) || len(p) != readPage || p[len(p)-1] != "bt:"+threads[readPage-2].Peer {
		t.Fatalf("a page not read: %d, ends %v", len(p), p[len(p)-1])
	}
	f.setDown(false)
	f.blockedListed()
	clear(read)
	s = f.do(smsEvent, "blocked")
	pages("phone-smsd back")
	if p = part(s, "bt:", "threads"); len(read) != 2*readPage || title(s, p[len(p)-1]) != tr.T("At least %d more conversations", len(read)-readPage) {
		t.Fatalf("phone-smsd back: %d read, ends %v", len(read), p[len(p)-1])
	}
}

// With the Blocked page's part at the oldest of thousands of blocked
// conversations, a change reads them again from listPage before the part
// only, in two calls (each read them again from the newest, 25): the
// oldest deleted; all but the newest 4650 gone at once, one of those left
// come to the top, the part then on the last of them; all but 150 gone.
// The part shows the conversations as phone-smsd has them now. With a
// phone-smsd that does not know sms.threads' Offset (its answer is the
// newest page) the same changes read them again from the newest, as
// before.
func TestBlockedChangeAtTheOldest(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	const n = 5000
	for _, old := range []bool{false, true} {
		threads := manyThreads(n)
		f := &fakeShell{threads: []ui.SMSThread{firstThread}, blocks: ui.BlockList{Numbers: []string{"1069*"}},
			blockedThreads: slices.Clone(threads), noOffset: old}
		startMessages(t, f)
		s := f.do(action("list", "", "blocked", ""), "blocked")
		p := part(s, "bt:", "threads")
		for steps := 0; !slices.Contains(p, "bt:"+threads[n-1].Peer); steps++ {
			if steps > n/listPage {
				t.Fatalf("not at the oldest after %d views: the part ends %v", steps, p[len(p)-1])
			}
			s = f.seen("blocked", p[len(p)-12], p[len(p)-2])
			p = part(s, "bt:", "threads")
		}
		f.blockedListed()
		// shows fails the test unless the part on s is the blocked folder's
		// conversations from from to its end, read by calls sms.threads
		// (oldCalls with the phone-smsd without Offset).
		shows := func(s ui.Screen, what string, from, calls, oldCalls int) {
			t.Helper()
			if old {
				calls = oldCalls
			}
			l := f.blockedListed()
			f.mu.Lock()
			want := []string{fmt.Sprintf("threads-before:%d", from)}
			for _, x := range f.blockedThreads[from:] {
				want = append(want, "bt:"+x.Peer)
			}
			f.mu.Unlock()
			if p := part(s, "bt:", "threads"); len(l) != calls || !slices.Equal(p, want) {
				t.Fatalf("phone-smsd without Offset %v, %s: %d sms.threads %+v ..., the part %v ... %v, want %v ... %v (%d against %d)",
					old, what, len(l), l[:min(2, len(l))], p[:min(2, len(p))], p[max(0, len(p)-1):], want[:2], want[len(want)-1], len(p), len(want))
			}
		}
		shows(f.do(action("blocked", "bt:"+threads[n-1].Peer, "delete-thread", ""), "blocked"), "the oldest deleted",
			n-listWindow, 2, (n-1)/readPage+1)

		const left = n - 350
		f.mu.Lock()
		moved := f.blockedThreads[left-90]
		f.blockedThreads = slices.Insert(slices.Delete(f.blockedThreads[:left], left-90, left-89), 0, moved)
		f.mu.Unlock()
		shows(f.do(smsEvent, "blocked"), "all but the newest 4650 gone, one come to the top", left-listPage, 2, left/readPage+1)

		f.mu.Lock()
		f.blockedThreads = f.blockedThreads[:150]
		f.mu.Unlock()
		shows(f.do(smsEvent, "blocked"), "all but the newest 150 gone", 150-listPage, 2, 1)
	}
}

// A search finding thousands of messages reads them from phone-smsd a page
// at a time, newest first, each once, as the part of the results its page
// carries moves along them: each key typed read all of them. Until the
// oldest is read the page says how many it found at least. A message far
// down coming to the top reads them again from listPage before the part,
// which stays, in a few calls (each change with the part at the oldest
// read them again from the newest, 16 calls); those before come again as
// the part comes back up to them, the one that came at the top. A page
// that cannot be read (phone-smsd restarting) leaves what was read; the
// "sms" event reads again as far as the part the page carries.
func TestSearchReadsByPages(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	const n = 3000
	f := longFake(longThread(n))
	startMessages(t, f)
	f.do(action("list", "", "search", ""), "search")
	f.listed()
	read := map[string]bool{}
	// pages fails the test unless each sms.list since it last looked read
	// a page of the search's messages not read before; it gives how many.
	pages := func(what string) int {
		t.Helper()
		l := f.listed()
		for _, a := range l {
			f.mu.Lock()
			page, _ := smsdPage(f.msgs, a)
			f.mu.Unlock()
			if a.Query == "" || a.Limit <= 0 || a.Limit > listWindow {
				t.Fatalf("%s: sms.list %+v", what, a)
			}
			for _, x := range page {
				if read[x.ID] {
					t.Fatalf("%s: %s read again by sms.list %+v", what, x.ID, a)
				}
				read[x.ID] = true
			}
		}
		return len(l)
	}
	s := f.do(action("search", "q", "changed", "message"), "search")
	got := ids(s)
	if k := pages("searched"); k != 1 || !s.View || len(s.Body) > listPage+4 || got[1] != fmt.Sprintf("f:s%d", n) ||
		!says(s, tr.T("Found (at least %d)", len(read))) || title(s, got[len(got)-1]) != tr.T("At least %d more results", len(read)-listPage) {
		t.Fatalf("searched: %d sms.list, %d nodes, %v ... %v", k, len(s.Body), got[:min(2, len(got))], got[len(got)-1])
	}
	for steps := 0; !slices.Contains(got, "f:s1"); steps++ {
		if steps > n/listPage {
			t.Fatalf("not at the oldest after %d views: the page ends %v", steps, got[len(got)-1])
		}
		s = f.seen("search", got[len(got)-12], got[len(got)-2])
		pages("moving down")
		if got = ids(s); len(s.Body) > listWindow+4 || got[len(got)-1] != "f:s1" && !strings.HasPrefix(got[len(got)-1], "after:") {
			t.Fatalf("moving down: %d nodes, ends %v", len(s.Body), got[len(got)-1])
		}
	}
	if len(read) != n || !says(s, tr.T("Found (%d)", n)) || got[1] != fmt.Sprintf("before:%d", n-listWindow) {
		t.Fatalf("at the oldest: %d read, %v", len(read), got[:2])
	}

	f.mu.Lock()
	moved := f.msgs[9]
	moved.Text, moved.At = "message again", int64(10*n)
	f.msgs = append(slices.Delete(f.msgs, 9, 10), moved)
	f.mu.Unlock()
	clear(read)
	s = f.do(smsEvent, "search")
	k := pages("a message came")
	if got = ids(s); k > 3 || len(read) > listWindow+2*listPage || got[1] != fmt.Sprintf("before:%d", n-listWindow) ||
		got[len(got)-1] != "f:s1" || slices.Contains(got, "f:"+moved.ID) {
		t.Fatalf("a message far down: %d sms.list, %d read, %v ... %v", k, len(read), got[1], got[len(got)-1])
	}
	for steps := 0; got[1] != "f:"+moved.ID; steps++ {
		if steps > n/listPage {
			t.Fatalf("not at the newest after %d views: the part starts %v", steps, got[1])
		}
		s = f.seen("search", got[2], got[13])
		pages("moving up")
		if got = ids(s); len(s.Body) > listWindow+4 {
			t.Fatalf("moving up: %d nodes", len(s.Body))
		}
	}
	if len(read) != n || got[2] != fmt.Sprintf("f:s%d", n) {
		t.Fatalf("back at the newest: %d read, %v", len(read), got[1:3])
	}

	f.mu.Lock()
	f.msgs = longThread(n)
	f.mu.Unlock()
	clear(read)
	s = f.do(action("search", "q", "changed", "message 2"), "search")
	if k := pages("searched again"); k != 1 || ids(s)[1] != fmt.Sprintf("f:s%d", n) {
		t.Fatalf("searched again: %d sms.list, %v", k, ids(s)[:2])
	}
	f.setDown(true)
	got = ids(s)
	s = f.seen("search", got[len(got)-12], got[len(got)-2])
	got = ids(s)
	if says(s, awayText) || got[1] != fmt.Sprintf("f:s%d", n) || got[len(got)-1] != fmt.Sprintf("f:s%d", n-len(read)+1) {
		t.Fatalf("a page not read: %v ... %v", got[:2], got[len(got)-1])
	}
	f.setDown(false)
	f.listed()
	clear(read)
	s = f.do(smsEvent, "search")
	pages("phone-smsd back")
	got = ids(s)
	if got[1] != fmt.Sprintf("f:s%d", n) || got[len(got)-2] != fmt.Sprintf("f:s%d", n-2*listPage+1) || !strings.HasPrefix(got[len(got)-1], "after:") {
		t.Fatalf("phone-smsd back: %v ... %v", got[:2], got[len(got)-2:])
	}
}

// With the search's part at the oldest of thousands of messages it found,
// a change reads them again from listPage before the part only, in two
// calls (each read them again from the newest, 25): the oldest deleted;
// all but the newest 4650 gone at once, one of those left come to the
// top, the part then on the last of them; all but 150 gone. The part
// shows the messages as phone-smsd has them now, and OK in the field
// opens the conversation of the one that came to the top. With a
// phone-smsd that does not know sms.list's Offset (its answer is the
// newest page) the same changes read them again from the newest, as
// before.
func TestSearchChangeAtTheOldest(t *testing.T) {
	t.Setenv("PHONE_REGION", "CN")
	const n, bob = 5000, "13900000002"
	for _, old := range []bool{false, true} {
		f := longFake(longThread(n))
		f.noOffset = old
		startMessages(t, f)
		f.do(action("list", "", "search", ""), "search")
		s := f.do(action("search", "q", "changed", "message"), "search")
		got := ids(s)
		for steps := 0; !slices.Contains(got, "f:s1"); steps++ {
			if steps > n/listPage {
				t.Fatalf("not at the oldest after %d views: the page ends %v", steps, got[len(got)-1])
			}
			s = f.seen("search", got[len(got)-12], got[len(got)-2])
			got = ids(s)
		}
		f.listed()
		// shows fails the test unless the part on s is the messages found
		// from from to the oldest, read by calls sms.list (oldCalls with
		// the phone-smsd without Offset).
		shows := func(s ui.Screen, what string, from, calls, oldCalls int) {
			t.Helper()
			if old {
				calls = oldCalls
			}
			l := f.listed()
			f.mu.Lock()
			want := []string{fmt.Sprintf("before:%d", from)}
			for i := len(f.msgs) - 1 - from; i >= 0; i-- {
				want = append(want, "f:"+f.msgs[i].ID)
			}
			f.mu.Unlock()
			if p := ids(s)[1:]; len(l) != calls || !slices.Equal(p, want) {
				t.Fatalf("phone-smsd without Offset %v, %s: %d sms.list %+v ..., the part %v ... %v, want %v ... %v (%d against %d)",
					old, what, len(l), l[:min(2, len(l))], p[:min(2, len(p))], p[max(0, len(p)-1):], want[:2], want[len(want)-1], len(p), len(want))
			}
		}
		f.mu.Lock()
		f.msgs = f.msgs[1:]
		f.mu.Unlock()
		shows(f.do(smsEvent, "search"), "the oldest deleted", n-listWindow, 2, (n-1)/readPage+1)

		const left = n - 350
		f.mu.Lock()
		f.msgs = f.msgs[len(f.msgs)-left:]
		moved := f.msgs[89]
		moved.Peer = bob
		f.msgs = append(slices.Delete(f.msgs, 89, 90), moved)
		f.mu.Unlock()
		shows(f.do(smsEvent, "search"), "all but the newest 4650 gone, one come to the top", left-listPage, 2, left/readPage+1)
		f.do(action("search", "q", "open-first", "message"), "thread")
		if l := f.listed(); len(l) == 0 || l[len(l)-1].Peer != bob {
			t.Fatalf("phone-smsd without Offset %v: OK in the field opened with sms.list %+v, not %s's", old, l[max(0, len(l)-1):], bob)
		}
		f.do(ui.Msg{T: ui.MsgPopped, ScreenID: "thread"}, "search")
		f.listed()

		f.mu.Lock()
		f.msgs = f.msgs[len(f.msgs)-150:]
		f.mu.Unlock()
		shows(f.do(smsEvent, "search"), "all but the newest 150 gone", 150-listPage, 2, 1)
	}
}
