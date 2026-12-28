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
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); f.wait() {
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

// A draft phone-smsd could not keep for want of space is not lost: the
// system says so (its sentence here), the list shows it, its thread holds
// it when it opens again, and leaving the thread once there is room saves
// it; the new-message form's comes back in the next form. Before, both
// were dropped without a word.
func TestDraftKeptStorageFull(t *testing.T) {
	const said = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again."
	const full = "phone-smsd: write /data/phone/sms/sms.log: no space left on device"
	f := &fakeShell{threads: []ui.SMSThread{firstThread}, msgs: []ui.SMS{firstThread.Last}, draftErr: full, full: ui.StorageFullRes{Text: said}}
	startMessages(t, f)
	locked := func(do func()) {
		f.mu.Lock()
		defer f.mu.Unlock()
		do()
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			f.mu.Lock()
			done := ok()
			f.mu.Unlock()
			if done {
				return
			}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		t.Fatalf("%s: drafts %+v, storage.full asked %d times, toasts %q", what, f.drafts, f.asked, f.toasts)
	}
	holds := func(s ui.Screen, id, text string) bool {
		return slices.ContainsFunc(s.Body, func(n ui.Node) bool { return n.ID == id && n.Value == text })
	}

	f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread")
	f.do(action("thread", "text", "changed", "see you at 6"), "thread")
	var n int
	locked(func() { n = len(f.pages) })
	f.send(ui.Msg{T: ui.MsgPopped, ScreenID: "thread"})
	draft := tr.T("Draft: %s", "see you at 6")
	f.after(n, "list", func(s ui.Screen) bool {
		return slices.ContainsFunc(s.Body, func(row ui.Node) bool { return row.ID == "t:"+peer && row.Subtitle == draft })
	})
	until("the system's sentence", func() bool { return slices.Equal(f.toasts, []string{said}) && f.asked == 1 })
	if s := f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread"); !inputHolds(s, "see you at 6") {
		t.Fatalf("the thread opened again: %+v", s.Body)
	}
	locked(func() { f.draftErr = "" })
	f.send(ui.Msg{T: ui.MsgPopped, ScreenID: "thread"})
	until("saved with room again", func() bool {
		return len(f.drafts) == 2 && f.drafts[1] == ui.SMSDraftArgs{Peer: peer, Text: "see you at 6"}
	})

	locked(func() { f.draftErr = full })
	f.do(action("list", "", "new", ""), "new")
	f.send(action("new", "to", "changed", "10086"))
	f.do(action("new", "body", "changed", "balance?"), "new")
	f.send(ui.Msg{T: ui.MsgPopped, ScreenID: "new"})
	until("the new form's draft", func() bool { return len(f.toasts) == 2 && f.toasts[1] == said && f.asked == 2 })
	if s := f.do(action("list", "", "new", ""), "new"); !holds(s, "to", "10086") || !holds(s, "body", "balance?") {
		t.Fatalf("the next new-message form: %+v", s.Body)
	}
}

// A block list change phone-smsd did not keep for want of space has the
// system say so: its sentence, nothing more once its dialog said it, the
// app's own sentence where the system cannot say. The word's and the
// number's pages stay, with what was typed, and the word saved once there
// is room is blocked. Another refusal says why, as before. Before,
// "Failed: <raw>", and the page went with what was typed.
func TestBlockNotKeptStorageFull(t *testing.T) {
	const said = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again."
	const full = "write /var/lib/phone/sms/log: no space left on device"
	own := tr.T("The phone's storage is full, so the change was not saved. Free some space in Settings › My device › Storage, then try again.")
	f := &fakeShell{blockErr: full, full: ui.StorageFullRes{Text: said}}
	startMessages(t, f)
	locked := func(do func()) {
		f.mu.Lock()
		defer f.mu.Unlock()
		do()
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			f.mu.Lock()
			done := ok()
			f.mu.Unlock()
			if done {
				return
			}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		t.Fatalf("%s: storage.full asked %d times, %d pops, toasts %q", what, f.asked, f.pops, f.toasts)
	}

	f.do(action("list", "", "blocked", ""), "blocked")
	f.do(action("blocked", "", "block-word", ""), "block-word")
	word := action("block-word", "word", "word-save", "")
	word.Fields = map[string]string{"word": "loan"}
	f.send(word)
	until("a refused word", func() bool { return f.asked == 1 && len(f.toasts) == 1 })
	locked(func() { f.fullErr = `unknown capability "storage.full": not served` })
	f.send(word)
	until("a refused word, an older system", func() bool { return f.asked == 2 && len(f.toasts) == 2 })

	locked(func() { f.fullErr, f.full = "", ui.StorageFullRes{Shown: true, Text: said} })
	f.do(action("blocked", "", "block-number", ""), "block-number")
	number := action("block-number", "number", "block-save", "")
	number.Fields = map[string]string{"number": "10086"}
	f.send(number)
	until("a refused number, the dialog shown", func() bool { return f.asked == 3 })

	locked(func() { f.blockErr = "at most 100 words" })
	f.send(word)
	until("refused otherwise", func() bool { return len(f.toasts) == 3 })
	locked(func() { f.blockErr = "" })
	f.send(word)
	until("blocked with room", func() bool { return len(f.toasts) == 4 && f.pops == 1 })

	f.mu.Lock()
	defer f.mu.Unlock()
	want := []string{said, own, tr.T("Failed: %v", "at most 100 words"), tr.T("Messages with “%s” now go to Blocked", "loan")}
	if !slices.Equal(f.toasts, want) || f.asked != 3 || f.pops != 1 {
		t.Errorf("toasts %q, want %q; storage.full asked %d times, %d pops", f.toasts, want, f.asked, f.pops)
	}
}
