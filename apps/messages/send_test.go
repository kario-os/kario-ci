package main

import (
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// after waits for a page id the app sent after the first n that satisfies ok.
func (f *fakeShell) after(n int, id string, ok func(ui.Screen) bool) ui.Screen {
	f.t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		for _, s := range f.pages[n:] {
			if s.ID == id && ok(s) {
				f.mu.Unlock()
				return s
			}
		}
		f.mu.Unlock()
	}
	f.t.Fatalf("no such page %q", id)
	return ui.Screen{}
}

func (f *fakeShell) sendReq() ui.Msg {
	f.t.Helper()
	select {
	case m := <-f.sends:
		return m
	case <-time.After(3 * time.Second):
		f.t.Fatal("no sms.send")
	}
	return ui.Msg{}
}

func sending(s ui.Screen, text string) bool {
	return slices.ContainsFunc(s.Body, func(n ui.Node) bool {
		return n.Style == ui.StyleBubbleOut && n.Title == text && n.Subtitle == tr.T("Sending…")
	})
}

func inputHolds(s ui.Screen, text string) bool {
	return slices.ContainsFunc(s.Body, func(n ui.Node) bool { return n.ID == "text" && n.Value == text })
}

// A message sent is in its thread at once, as sending, before phone-smsd
// answers; refused before phone-smsd kept it, its text goes back to the
// input instead of being lost with the cleared field.
func TestSentShowsAtOnce(t *testing.T) {
	f := &fakeShell{threads: []ui.SMSThread{firstThread}, msgs: []ui.SMS{firstThread.Last}, sends: make(chan ui.Msg, 4)}
	startMessages(t, f)
	f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread")
	send := action("thread", "text", "send", "")
	send.Fields = map[string]string{"text": "on my way"}
	if s := f.do(send, "thread"); !sending(s, "on my way") || inputHolds(s, "on my way") {
		t.Fatalf("pressed send: %+v", s.Body)
	}
	m := f.sendReq()
	f.mu.Lock()
	n := len(f.pages)
	f.mu.Unlock()
	f.send(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: "smsd unavailable: dial unix smsd.sock: connect: connection refused"})
	f.after(n, "thread", func(s ui.Screen) bool { return !sending(s, "on my way") && inputHolds(s, "on my way") })
}

// Kept by phone-smsd, the message is its bubble alone: listed as sending
// it is not shown twice, and failed it stays as a message to resend with
// the input left empty.
func TestSentListedOnce(t *testing.T) {
	f := &fakeShell{threads: []ui.SMSThread{firstThread}, msgs: []ui.SMS{firstThread.Last}, sends: make(chan ui.Msg, 4)}
	startMessages(t, f)
	f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread")
	send := action("thread", "text", "send", "")
	send.Fields = map[string]string{"text": "on my way"}
	f.do(send, "thread")
	m := f.sendReq()
	kept := ui.SMS{ID: "o1", Dir: "out", Peer: peer, Text: "on my way", At: time.Now().Unix(), State: ui.SMSSending}
	f.mu.Lock()
	f.msgs = append(f.msgs, kept)
	f.mu.Unlock()
	shown := func(s ui.Screen) []ui.Node {
		return slices.DeleteFunc(slices.Clone(s.Body), func(n ui.Node) bool { return n.Title != "on my way" })
	}
	if s := f.do(smsEvent, "thread"); !sending(s, "on my way") || len(shown(s)) != 1 {
		t.Fatalf("listed while sending: %+v", s.Body)
	}
	f.mu.Lock()
	f.msgs[1].State = ui.SMSFailed
	n := len(f.pages)
	f.mu.Unlock()
	f.send(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: "the modem did not take it"})
	s := f.after(n, "thread", func(s ui.Screen) bool { return slices.Contains(ids(s), "m:o1") })
	if sending(s, "on my way") || inputHolds(s, "on my way") {
		t.Fatalf("failed and kept: %+v", s.Body)
	}
}
