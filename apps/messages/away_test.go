package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk/sdktest"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakeShell plays the Shell for the app, with phone-smsd behind it: while
// down, every SMS and block list call fails, as the broker's do while
// phone-smsd restarts. pages are the pages the app sent, in order.
type fakeShell struct {
	t       testing.TB
	shell   *wire.Conn
	mu      sync.Mutex
	down    bool
	threads []ui.SMSThread
	msgs    []ui.SMS
	alerts  []ui.SMSAlert
	pages   []ui.Screen
	// sends, when set, gets the sms.send requests, which the test answers;
	// speech the speech.say and speech.stop requests, links the link.open
	// ones. toasts: the toasts.
	sends  chan ui.Msg
	speech chan ui.Msg
	links  chan ui.Msg
	toasts []string
	// lists, blockedLists: the sms.list calls and the blocked folder's
	// sms.threads calls; one asking a conversation longer than
	// threadWindow for all of it, or a blocked folder of more than
	// listWindow conversations for all of them, fails unless whole.
	lists, blockedLists []ui.SMSListArgs
	whole               bool
	// drafts: the sms.draft calls, failing with draftErr while it is set;
	// asked: the storage.full calls, answered full or failing with
	// fullErr. block.set and sms.block fail with blockErr while it is set;
	// pops counts the app's pops.
	drafts   []ui.SMSDraftArgs
	draftErr string
	asked    int
	full     ui.StorageFullRes
	fullErr  string
	blockErr string
	pops     int
	// blocks: the system's block list, which sms.block takes a number
	// off; blockedThreads: the conversations in the blocked folder, which
	// sms.delete takes one off; noOffset: phone-smsd is one that does not
	// know sms.threads' and sms.list's Offset.
	blocks         ui.BlockList
	blockedThreads []ui.SMSThread
	noOffset       bool
	// wake: a page came.
	wake chan struct{}
}

// startMessages starts the app against f and returns the page it starts
// with.
func startMessages(t testing.TB, f *fakeShell) ui.Screen {
	t.Helper()
	f.t, f.wake = t, make(chan struct{}, 1)
	a, shell := sdktest.New(t)
	f.shell = wire.New(shell)
	t.Cleanup(func() { f.shell.Close() })
	newMessages(a)
	go a.Run()
	go f.serve()
	return f.do(ui.Msg{T: ui.MsgStart}, "list")
}

func (f *fakeShell) serve() {
	for {
		var m ui.Msg
		if f.shell.Recv(&m) != nil {
			return
		}
		switch {
		case m.T == ui.MsgReq && m.Cap == ui.CapSMSSend && f.sends != nil:
			f.sends <- m
		case m.T == ui.MsgReq && (m.Cap == ui.CapSpeechSay || m.Cap == ui.CapSpeechStop) && f.speech != nil:
			f.speech <- m
		case m.T == ui.MsgReq && m.Cap == ui.CapLinkOpen && f.links != nil:
			f.links <- m
		case m.T == ui.MsgReq:
			f.answer(m)
		case m.T == ui.MsgToast:
			f.mu.Lock()
			f.toasts = append(f.toasts, m.Text)
			f.mu.Unlock()
		case m.T == ui.MsgPop:
			f.mu.Lock()
			f.pops++
			f.mu.Unlock()
		case m.Screen != nil:
			f.mu.Lock()
			f.pages = append(f.pages, *m.Screen)
			f.mu.Unlock()
			select {
			case f.wake <- struct{}{}:
			default:
			}
		}
	}
}

// wait waits a little for the next page.
func (f *fakeShell) wait() {
	select {
	case <-f.wake:
	case <-time.After(5 * time.Millisecond):
	}
}

// listed takes the sms.list calls made since it was last called.
func (f *fakeShell) listed() []ui.SMSListArgs {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := f.lists
	f.lists = nil
	return l
}

// blockedListed takes the blocked folder's sms.threads calls made since
// it was last called.
func (f *fakeShell) blockedListed() []ui.SMSListArgs {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := f.blockedLists
	f.blockedLists = nil
	return l
}

// smsdThreads is sms.threads' answer as phone-smsd gives it: all the
// conversations, or paged: the Limit after the one whose thread is Before
// and Offset more, read by Offset each with how many come before it.
func smsdThreads(threads []ui.SMSThread, a ui.SMSListArgs) ([]ui.SMSThread, error) {
	from := 0
	if a.Before != "" {
		from = slices.IndexFunc(threads, func(t ui.SMSThread) bool { return t.Thread == a.Before }) + 1
		if from == 0 {
			return nil, errors.New("no such conversation")
		}
	}
	from = min(from+a.Offset, len(threads))
	page := threads[from:]
	if a.Limit > 0 {
		page = page[:min(a.Limit, len(page))]
	}
	if a.Offset > 0 {
		page = slices.Clone(page)
		for i := range page {
			page[i].Newer = from + i
		}
	}
	return page, nil
}

// smsdPage is sms.list's answer as phone-smsd gives it: the whole
// conversation, or paged back from its newest end, scheduled messages
// counted as the newest: the Limit older than Before and Offset more, read
// by Offset each with how many come before it.
func smsdPage(msgs []ui.SMS, a ui.SMSListArgs) ([]ui.SMS, error) {
	if a.Limit <= 0 && a.Before == "" && a.Offset <= 0 {
		return msgs, nil
	}
	var order []ui.SMS // newest first
	for _, sched := range []bool{true, false} {
		for i := len(msgs) - 1; i >= 0; i-- {
			if (msgs[i].State == ui.SMSScheduled) == sched {
				order = append(order, msgs[i])
			}
		}
	}
	from := 0
	if a.Before != "" {
		from = slices.IndexFunc(order, func(x ui.SMS) bool { return x.ID == a.Before }) + 1
		if from == 0 {
			return nil, errors.New("no such message")
		}
	}
	from = min(from+max(a.Offset, 0), len(order))
	page := order[from:]
	if a.Limit > 0 {
		page = page[:min(a.Limit, len(page))]
	}
	page = slices.Clone(page)
	if a.Offset > 0 {
		for i := range page {
			page[i].Newer = from + i
		}
	}
	slices.Reverse(page)
	return page, nil
}

func (f *fakeShell) answer(m ui.Msg) {
	f.mu.Lock()
	var v any = map[string]bool{"ok": true}
	var err error
	switch m.Cap {
	case ui.CapSMSThreads:
		var args ui.SMSListArgs
		_ = json.Unmarshal(m.Args, &args)
		v = []ui.SMSThread{}
		switch {
		case args.Folder == "":
			v = f.threads
		case args.Folder == ui.SMSFolderBlocked && f.blockedThreads != nil:
			if f.noOffset {
				args.Offset = 0
			}
			f.blockedLists = append(f.blockedLists, args)
			var page []ui.SMSThread
			if page, err = smsdThreads(f.blockedThreads, args); args.Limit <= 0 && len(f.blockedThreads) > listWindow && !f.whole {
				err = errors.New("the whole blocked folder asked")
			}
			v = page
		}
	case ui.CapSMSList:
		var args ui.SMSListArgs
		_ = json.Unmarshal(m.Args, &args)
		if f.noOffset {
			args.Offset = 0
		}
		f.lists = append(f.lists, args)
		var page []ui.SMS
		if page, err = smsdPage(f.msgs, args); args.Peer != "" && args.Limit <= 0 && len(f.msgs) > threadWindow && !f.whole {
			err = errors.New("the whole conversation asked")
		}
		// As phone-smsd writes it and the Shell reads it to write it again.
		raw, _ := json.Marshal(page)
		var read []ui.SMS
		_ = json.Unmarshal(raw, &read)
		v = read
	case ui.CapSMSAlerts:
		v = f.alerts
	case ui.CapSMSDraft:
		var args ui.SMSDraftArgs
		_ = json.Unmarshal(m.Args, &args)
		f.drafts = append(f.drafts, args)
		if f.draftErr != "" {
			err = errors.New(f.draftErr)
		}
	case ui.CapStorageFull:
		f.asked++
		v = f.full
		if f.fullErr != "" {
			err = errors.New(f.fullErr)
		}
	case ui.CapBlockSet, ui.CapSMSBlock:
		v = ui.BlockList{}
		if m.Cap == ui.CapSMSBlock {
			var args ui.SMSBlockArgs
			_ = json.Unmarshal(m.Args, &args)
			if !args.On && f.blockErr == "" {
				f.blocks.Numbers = slices.DeleteFunc(f.blocks.Numbers, func(n string) bool { return n == args.Number })
			}
			v = append([]string{}, f.blocks.Numbers...)
		}
		if f.blockErr != "" {
			err = errors.New(f.blockErr)
		}
	case ui.CapSMSBlocked:
		v = []string{}
	case ui.CapSMSDelete:
		var args ui.SMSDeleteArgs
		_ = json.Unmarshal(m.Args, &args)
		f.blockedThreads = slices.DeleteFunc(f.blockedThreads, func(t ui.SMSThread) bool { return args.Peer != "" && t.Peer == args.Peer })
	case ui.CapBlockList:
		v = f.blocks
	}
	res := ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true}
	switch {
	case f.down && (strings.HasPrefix(m.Cap, "sms.") || strings.HasPrefix(m.Cap, "block.")):
		res = ui.Msg{T: ui.MsgRes, Req: m.Req, Err: "smsd unavailable: dial unix smsd.sock: connect: connection refused"}
	case err != nil:
		res = ui.Msg{T: ui.MsgRes, Req: m.Req, Err: err.Error()}
	default:
		res.Data, _ = json.Marshal(v)
	}
	f.mu.Unlock()
	_ = f.shell.Send(res)
}

func (f *fakeShell) send(m ui.Msg) {
	if err := f.shell.Send(m); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeShell) setDown(down bool) {
	f.mu.Lock()
	f.down = down
	f.mu.Unlock()
}

// do sends m and returns the next page id the app sends for it.
func (f *fakeShell) do(m ui.Msg, id string) ui.Screen {
	f.t.Helper()
	f.mu.Lock()
	n := len(f.pages)
	f.mu.Unlock()
	f.send(m)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); f.wait() {
		f.mu.Lock()
		for _, s := range f.pages[n:] {
			if s.ID == id {
				f.mu.Unlock()
				return s
			}
		}
		f.mu.Unlock()
	}
	f.t.Fatalf("no page %q after %s %s %s", id, m.T, m.Event, m.Action)
	return ui.Screen{}
}

// smsEvent is the system's "sms" event: a message came, or the Shell
// subscribed to a new phone-smsd.
var smsEvent = ui.Msg{T: ui.MsgEvent, Event: ui.EventSMS, Value: "{}"}

func action(screen, node, act, value string) ui.Msg {
	return ui.Msg{T: ui.MsgAction, ScreenID: screen, Node: node, Action: act, Value: value}
}

func ids(s ui.Screen) []string {
	var out []string
	for _, n := range s.Body {
		if n.ID != "" {
			out = append(out, n.ID)
		}
	}
	return out
}

func says(s ui.Screen, text string) bool {
	return slices.ContainsFunc(s.Body, func(n ui.Node) bool { return n.Text == text })
}

var (
	awayText    = tr.T("Messages are not available right now. They will show again by themselves.")
	noneText    = tr.T("No messages. Press the right soft key to write one.")
	peer        = "13800000016"
	firstThread = ui.SMSThread{Thread: "+86" + peer, Peer: peer, Last: ui.SMS{ID: "a", Dir: "in", Peer: peer, Text: "see you", At: 1}}
)

// While phone-smsd restarts, a list that could not be read again is not an
// empty inbox: the last one stays; the "sms" event the Shell sends once it
// is subscribed to the new phone-smsd reads it again.
func TestListStaysWhileSmsdRestarts(t *testing.T) {
	f := &fakeShell{threads: []ui.SMSThread{firstThread}}
	if s := startMessages(t, f); !slices.Contains(ids(s), "t:"+peer) {
		t.Fatalf("list %v", ids(s))
	}
	f.setDown(true)
	if s := f.do(smsEvent, "list"); !slices.Contains(ids(s), "t:"+peer) || says(s, noneText) {
		t.Fatalf("phone-smsd away: the list %v, %+v", ids(s), s.Body)
	}
	f.mu.Lock()
	f.down = false
	f.threads = append([]ui.SMSThread{{Thread: "+8613800000017", Peer: "13800000017", Last: ui.SMS{ID: "b", Dir: "in", Text: "new", At: 2}}}, f.threads...)
	f.mu.Unlock()
	if s := f.do(smsEvent, "list"); !slices.Equal(ids(s), []string{"t:13800000017", "t:" + peer}) || says(s, awayText) {
		t.Fatalf("phone-smsd back: the list %v, %+v", ids(s), s.Body)
	}
}

// Started while phone-smsd restarts (or before it at boot), the app says
// the messages are not there yet instead of "No messages", and shows them
// once the Shell's "sms" event comes.
func TestStartedWhileSmsdRestarts(t *testing.T) {
	f := &fakeShell{down: true, threads: []ui.SMSThread{firstThread}}
	if s := startMessages(t, f); !says(s, awayText) || says(s, noneText) {
		t.Fatalf("started with phone-smsd away: %+v", s.Body)
	}
	f.setDown(false)
	if s := f.do(smsEvent, "list"); !slices.Equal(ids(s), []string{"t:" + peer}) || says(s, awayText) {
		t.Fatalf("phone-smsd back: the list %v, %+v", ids(s), s.Body)
	}
}

// The open thread keeps its messages while phone-smsd restarts; one opened
// meanwhile says they are not there yet instead of showing none.
func TestThreadStaysWhileSmsdRestarts(t *testing.T) {
	f := &fakeShell{threads: []ui.SMSThread{firstThread}, msgs: []ui.SMS{firstThread.Last}}
	startMessages(t, f)
	if s := f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread"); !slices.Contains(ids(s), "m:a") {
		t.Fatalf("thread %v", ids(s))
	}
	f.setDown(true)
	if s := f.do(smsEvent, "thread"); !slices.Contains(ids(s), "m:a") || says(s, awayText) {
		t.Fatalf("phone-smsd away: the thread %v, %+v", ids(s), s.Body)
	}
	if s := f.do(ui.Msg{T: ui.MsgPopped, ScreenID: "thread"}, "list"); !slices.Contains(ids(s), "t:"+peer) {
		t.Fatalf("back on the list %v", ids(s))
	}
	s := f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread")
	if slices.Contains(ids(s), "m:a") || !says(s, awayText) || !slices.Contains(ids(s), "text") {
		t.Fatalf("opened with phone-smsd away: %v, %+v", ids(s), s.Body)
	}
	f.setDown(false)
	if s := f.do(smsEvent, "thread"); !slices.Contains(ids(s), "m:a") || says(s, awayText) {
		t.Fatalf("phone-smsd back: the thread %v, %+v", ids(s), s.Body)
	}
}

// Search, Blocked and Emergency alerts say the messages are not there yet
// while phone-smsd restarts, not that there are none; the alerts come
// with the Shell's "sms" event.
func TestPagesSayWhileSmsdRestarts(t *testing.T) {
	f := &fakeShell{down: true, threads: []ui.SMSThread{firstThread}, alerts: []ui.SMSAlert{{ID: "al1", Level: ui.AlertExtreme, Text: "Flood warning", At: 1}}}
	startMessages(t, f)
	f.do(action("list", "", "search", ""), "search")
	if s := f.do(action("search", "q", "changed", "see"), "search"); !says(s, awayText) ||
		slices.ContainsFunc(s.Body, func(n ui.Node) bool { return n.Text == tr.T("Found (%d)", 0) }) {
		t.Fatalf("search: %+v", s.Body)
	}
	f.send(ui.Msg{T: ui.MsgPopped, ScreenID: "search"})
	if s := f.do(action("list", "", "blocked", ""), "blocked"); !says(s, awayText) || says(s, tr.T("None")) {
		t.Fatalf("blocked: %+v", s.Body)
	}
	f.send(ui.Msg{T: ui.MsgPopped, ScreenID: "blocked"})
	if s := f.do(action("list", "", "alerts", ""), "alerts"); !says(s, awayText) || says(s, tr.T("No emergency alerts received")) {
		t.Fatalf("alerts: %+v", s.Body)
	}
	f.setDown(false)
	if s := f.do(smsEvent, "alerts"); !slices.Equal(ids(s), []string{"a:al1"}) || says(s, awayText) {
		t.Fatalf("phone-smsd back: the alerts %v, %+v", ids(s), s.Body)
	}
	if s := f.do(action("alerts", "a:al1", "alert", ""), "alert"); !says(s, "Flood warning") {
		t.Fatalf("alert: %+v", s.Body)
	}
}
