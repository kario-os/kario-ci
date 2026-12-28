package main

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// speechReq is the next speech.say or speech.stop the app asked for.
func (f *fakeShell) speechReq() ui.Msg {
	f.t.Helper()
	select {
	case m := <-f.speech:
		return m
	case <-time.After(3 * time.Second):
		f.t.Fatal("no speech request")
	}
	return ui.Msg{}
}

func (f *fakeShell) pageCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.pages)
}

// readOption is the label of the thread's first option if it reads aloud.
func readOption(s ui.Screen) string {
	if len(s.Actions) == 0 || s.Actions[0].ID != "aloud" || s.Actions[0].Key != "" {
		return ""
	}
	return s.Actions[0].Label
}

// said answers the speech.say req, refused with refusal ("" it reads),
// and returns what it asked for.
func (f *fakeShell) said(req ui.Msg, refusal string) ui.SpeechArgs {
	f.t.Helper()
	if req.Cap != ui.CapSpeechSay {
		f.t.Fatalf("%s, want speech.say", req.Cap)
	}
	var args ui.SpeechArgs
	if err := json.Unmarshal(req.Args, &args); err != nil {
		f.t.Fatal(err)
	}
	res := ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: json.RawMessage(`{"ms":3000}`)}
	if refusal != "" {
		res = ui.Msg{T: ui.MsgRes, Req: req.Req, Err: refusal}
	}
	f.send(res)
	return args
}

// The thread's first option, without a letter key (a 9-key pad has none),
// reads a message aloud through the system: the newest with no bubble
// focused, else the focused one, its sender's name first ("Me" for one of
// the user's). Pressed again it stops; the system's "speech" event (the
// reading done, or stopped by Back) makes it Read aloud again. Refused
// during a call, it says so.
func TestReadAloud(t *testing.T) {
	mine := ui.SMS{ID: "o", Dir: "out", Peer: peer, Text: "on my way", At: 1, State: ui.SMSSent}
	theirs := ui.SMS{ID: "a", Dir: "in", Peer: peer, Name: "Li Si", Text: "home at seven", At: 2}
	f := &fakeShell{threads: []ui.SMSThread{{Thread: "+86" + peer, Peer: peer, Last: theirs}},
		msgs: []ui.SMS{mine, theirs}, speech: make(chan ui.Msg, 4)}
	startMessages(t, f)
	s := f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread")
	if readOption(s) != tr.T("Read aloud") {
		t.Fatalf("the thread's options: %+v", s.Actions)
	}
	isLabel := func(label string) func(ui.Screen) bool {
		return func(s ui.Screen) bool { return readOption(s) == label }
	}

	n := f.pageCount()
	f.send(action("thread", "text", "aloud", ""))
	if got := f.said(f.speechReq(), ""); got != (ui.SpeechArgs{From: "Li Si", Text: "home at seven"}) {
		t.Fatalf("read aloud with the input focused: %+v", got)
	}
	f.after(n, "thread", isLabel(tr.T("Stop reading")))
	n = f.pageCount()
	f.send(action("thread", "text", "aloud", ""))
	if m := f.speechReq(); m.Cap != ui.CapSpeechStop {
		t.Fatalf("pressed again: %s", m.Cap)
	}
	f.after(n, "thread", isLabel(tr.T("Read aloud")))

	n = f.pageCount()
	f.send(action("thread", "m:o", "aloud", ""))
	if got := f.said(f.speechReq(), ""); got != (ui.SpeechArgs{From: tr.T("Me"), Text: "on my way"}) {
		t.Fatalf("read aloud on the user's own message: %+v", got)
	}
	f.after(n, "thread", isLabel(tr.T("Stop reading")))
	n = f.pageCount()
	f.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventSpeech, Value: ui.SpeechStopped})
	f.after(n, "thread", isLabel(tr.T("Read aloud")))

	n = f.pageCount()
	f.send(action("thread", "m:a", "aloud", ""))
	f.said(f.speechReq(), ui.ErrSpeechInCall)
	f.after(n, "thread", isLabel(tr.T("Read aloud")))
	f.mu.Lock()
	toasts := slices.Clone(f.toasts)
	f.mu.Unlock()
	if !slices.Contains(toasts, tr.T("Messages are not read aloud during a call")) {
		t.Fatalf("refused in a call, toasts %q", toasts)
	}
}

// A thread with nothing in it has nothing to read aloud; a message from
// someone not in the contacts is read with the number first.
func TestReadAloudNumber(t *testing.T) {
	f := &fakeShell{threads: []ui.SMSThread{firstThread}, speech: make(chan ui.Msg, 4)}
	startMessages(t, f)
	if s := f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread"); readOption(s) != "" {
		t.Fatalf("an empty thread's options: %+v", s.Actions)
	}
	f.do(ui.Msg{T: ui.MsgPopped, ScreenID: "thread"}, "list")
	f.mu.Lock()
	f.msgs = []ui.SMS{firstThread.Last}
	f.mu.Unlock()
	if s := f.do(action("list", "t:"+peer, ui.ActionOpen, ""), "thread"); readOption(s) != tr.T("Read aloud") {
		t.Fatalf("the thread's options: %+v", s.Actions)
	}
	f.send(action("thread", "text", "aloud", ""))
	if got := f.said(f.speechReq(), ""); got != (ui.SpeechArgs{From: ui.NumberText(peer), Text: "see you"}) {
		t.Fatalf("read aloud: %+v", got)
	}
}
