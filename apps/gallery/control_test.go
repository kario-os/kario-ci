package main

import (
	"encoding/json"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// playing starts the gallery on a socket the test plays the Shell on,
// with video v1 playing on its page.
func playing(t *testing.T) (*gallery, *wire.Conn, <-chan ui.Msg) {
	t.Helper()
	g, shell, msgs := started(t)
	g.app.Post(func() {
		g.video, g.media = ui.VideoState{Player: "p1", State: ui.PlayPlaying, PosMS: 1000, DurMS: 60000}, "v1"
		g.app.Push(g.play("v1"))
	})
	return g, shell, msgs
}

// started is the gallery on a socket the test plays the Shell on, with
// video v1 in its library and no page yet.
func started(t *testing.T) (*gallery, *wire.Conn, <-chan ui.Msg) {
	t.Helper()
	i18ntest.SetLang(t, "en")
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	t.Cleanup(func() { shell.Close() })
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	app, err := sdk.New()
	if err != nil {
		t.Fatal(err)
	}
	g := &gallery{app: app, videos: []ui.MediaItem{{ID: "v1", Title: "Beach"}}}
	go app.Run()
	msgs := make(chan ui.Msg, 64)
	go func() {
		for {
			var m ui.Msg
			if shell.Recv(&m) != nil {
				return
			}
			if m.T != ui.MsgHello {
				msgs <- m
			}
		}
	}()
	return g, shell, msgs
}

// next is the next message from the app: a page, or a request.
func next(t *testing.T, msgs <-chan ui.Msg) ui.Msg {
	t.Helper()
	select {
	case m := <-msgs:
		return m
	case <-time.After(2 * time.Second):
		t.Fatal("nothing from the app")
	}
	return ui.Msg{}
}

func status(m ui.Msg) string {
	if m.Screen == nil || len(m.Screen.Body) < 2 {
		return ""
	}
	return m.Screen.Body[1].Trailing
}

// Pause shows paused before the player answers; refused, the player's
// own state shows again.
func TestPauseShowsAtOnce(t *testing.T) {
	g, shell, msgs := playing(t)
	if m := next(t, msgs); m.T != ui.MsgPush {
		t.Fatalf("the play page: %+v", m)
	}
	g.app.Post(func() { g.control(ui.OpPause, 0) })
	m := next(t, msgs)
	if m.T != ui.MsgUpdate || status(m) != tr.T("Paused") {
		t.Fatalf("before the answer: %s %q", m.T, status(m))
	}
	req := next(t, msgs)
	if req.T != ui.MsgReq || req.Cap != ui.CapVideoControl {
		t.Fatalf("the pause: %+v", req)
	}
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, Err: "phone-mediad unavailable"})
	for {
		m := next(t, msgs)
		if m.T == ui.MsgReq && m.Cap == ui.CapVideoControl {
			data, _ := json.Marshal(ui.VideoState{Player: "p1", State: ui.PlayPlaying, PosMS: 1500, DurMS: 60000})
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: data})
		}
		if m.T == ui.MsgUpdate && status(m) == tr.T("Playing") {
			return
		}
	}
}

// The answer to a request sent before a press does not undo the press.
func TestOlderAnswerKeepsPress(t *testing.T) {
	g, shell, msgs := playing(t)
	next(t, msgs)
	g.app.Post(func() { g.control(ui.OpState, 0) })
	poll := next(t, msgs)
	g.app.Post(func() { g.control(ui.OpPause, 0) })
	next(t, msgs)
	pause := next(t, msgs)
	data, _ := json.Marshal(ui.VideoState{Player: "p1", State: ui.PlayPlaying, PosMS: 1500, DurMS: 60000})
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: poll.Req, OK: true, Data: data})
	got := make(chan string)
	time.Sleep(100 * time.Millisecond)
	g.app.Post(func() { got <- g.video.State })
	if s := <-got; s != ui.PlayPaused {
		t.Fatalf("after the older answer: %s", s)
	}
	data, _ = json.Marshal(ui.VideoState{Player: "p1", State: ui.PlayPaused, PosMS: 1500, DurMS: 60000})
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: pause.Req, OK: true, Data: data})
}

// update is the app's next page update, past its toasts.
func update(t *testing.T, msgs <-chan ui.Msg) ui.Msg {
	t.Helper()
	for {
		if m := next(t, msgs); m.T != ui.MsgToast {
			return m
		}
	}
}

// refused is the play page of v1 after the Shell refused to open it.
func refused(t *testing.T) (*gallery, *wire.Conn, <-chan ui.Msg, ui.Msg) {
	t.Helper()
	g, shell, msgs := started(t)
	g.app.Post(func() { g.startVideo("v1") })
	if m := next(t, msgs); m.T != ui.MsgPush || status(m) != tr.T("Opening…") {
		t.Fatalf("the play page: %s %q", m.T, status(m))
	}
	req := next(t, msgs)
	if req.T != ui.MsgReq || req.Cap != ui.CapVideoOpen {
		t.Fatalf("the open: %+v", req)
	}
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, Err: "phone-mediad unavailable"})
	return g, shell, msgs, update(t, msgs)
}

// A refused open does not leave the page opening: it says why.
func TestRefusedOpenSaysWhy(t *testing.T) {
	_, _, _, m := refused(t)
	if m.T != ui.MsgUpdate || status(m) != tr.T("Cannot play: %s", "phone-mediad unavailable") {
		t.Fatalf("after the refusal: %s %q", m.T, status(m))
	}
}

// OK on a refused open asks again.
func TestReplayAfterRefusedOpen(t *testing.T) {
	g, shell, msgs, _ := refused(t)
	g.app.Post(g.toggle)
	if m := next(t, msgs); m.T != ui.MsgUpdate || status(m) != tr.T("Opening…") {
		t.Fatalf("after OK: %s %q", m.T, status(m))
	}
	req := next(t, msgs)
	if req.T != ui.MsgReq || req.Cap != ui.CapVideoOpen {
		t.Fatalf("OK did not open again: %+v", req)
	}
	data, _ := json.Marshal(ui.VideoState{Player: "p2", Stream: "p2", State: ui.PlayPlaying, DurMS: 15000})
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: data})
	if m := next(t, msgs); m.T != ui.MsgUpdate || status(m) != tr.T("Playing") {
		t.Fatalf("the second open: %s %q", m.T, status(m))
	}
}
