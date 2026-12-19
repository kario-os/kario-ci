package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// started runs the app on a socket the test plays the Shell on, on its
// list, with a new data dir; msgs gets what the app sends but its hello.
func started(t *testing.T) (*chat, *wire.Conn, <-chan ui.Msg) {
	t.Helper()
	return startedIn(t, t.TempDir())
}

// startedIn is started on the data dir dir, as the app starts again on
// what it saved there.
func startedIn(t *testing.T, dir string) (*chat, *wire.Conn, <-chan ui.Msg) {
	t.Helper()
	i18ntest.SetLang(t, "en")
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	t.Cleanup(func() { shell.Close() })
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	t.Setenv("PHONE_DATA_DIR", dir)
	app, err := sdk.New()
	if err != nil {
		t.Fatal(err)
	}
	c := &chat{app: app, ringing: map[string]string{}}
	c.load(openStore(filepath.Join(dir, "chat")))
	t.Cleanup(c.store.close)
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
	app.Post(func() { app.Reset(c.listScreen()) })
	return c, shell, msgs
}

// until reads what the app sends until ok says so.
func until(t *testing.T, msgs <-chan ui.Msg, why string, ok func(ui.Msg) bool) ui.Msg {
	t.Helper()
	end := time.After(2 * time.Second)
	for {
		select {
		case m := <-msgs:
			if ok(m) {
				return m
			}
		case <-end:
			t.Fatal(why)
			return ui.Msg{}
		}
	}
}

func shows(m ui.Msg, text string) bool {
	if m.Screen == nil {
		return false
	}
	for _, n := range m.Screen.Body {
		if strings.Contains(n.Text, text) {
			return true
		}
	}
	return false
}

// The call screen is up, connecting, before the system answers the call;
// refused, it goes and a toast says why.
func TestCallScreenFirst(t *testing.T) {
	c, shell, msgs := started(t)
	c.app.Post(func() { c.startCall("zhangsan", true) })
	first := until(t, msgs, "nothing for the call", func(m ui.Msg) bool {
		return m.T == ui.MsgReq || (m.T == ui.MsgPush && m.Screen != nil && m.Screen.ID == "call")
	})
	if first.T != ui.MsgPush || !first.Screen.Busy || !shows(first, tr.T("Connecting…")) {
		t.Fatalf("before the answer: %+v", first)
	}
	req := until(t, msgs, "no call.start", func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapCallStart })
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, Err: "phone-mediad unavailable"})
	until(t, msgs, "the refused call's screen stays", func(m ui.Msg) bool { return m.T == ui.MsgPop })
	until(t, msgs, "no toast says why", func(m ui.Msg) bool {
		return m.T == ui.MsgToast && strings.HasPrefix(m.Text, tr.T("Cannot call: %v", "")) && strings.Contains(m.Text, "phone-mediad unavailable")
	})
}

// A call that rang out unanswered is the caller's missed call in the chat,
// with no notification of the app's own (the system leaves one); one
// declined says so; an action the app does not know adds nothing.
func TestCallMissedOrDeclined(t *testing.T) {
	c, _, msgs := started(t)
	var got []string
	onLoop(c, func() {
		cv := c.find("zhangsan")
		n := len(cv.msgs)
		for i, action := range []string{"missed", "decline", "busy"} {
			id := "ring:" + strconv.Itoa(i)
			c.ringing[id] = "zhangsan"
			c.notifAction(id, action)
		}
		for _, m := range cv.msgs[n:] {
			got = append(got, m.from+": "+m.text)
		}
	})
	want := []string{"zhangsan: " + tr.T("[Missed video call]"), "me: " + tr.T("[Video call declined]")}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the chat got %q, want %q", got, want)
	}
	onLoop(c, func() { c.app.Toast("end of the calls") })
	until(t, msgs, "no toast after the calls", func(m ui.Msg) bool {
		if m.T == ui.MsgNotify {
			t.Fatalf("the app notified %+v of a call", m.Notif)
		}
		return m.T == ui.MsgToast && m.Text == "end of the calls"
	})
}

// Hung up while connecting, the call the system then starts is ended.
func TestHangUpWhileConnecting(t *testing.T) {
	c, shell, msgs := started(t)
	c.app.Post(func() { c.startCall("zhangsan", true) })
	req := until(t, msgs, "no call.start", func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapCallStart })
	c.app.Post(func() { c.callAction("hangup") })
	until(t, msgs, "the call screen stays", func(m ui.Msg) bool { return m.T == ui.MsgPop })
	data, _ := json.Marshal(ui.CallStartResult{CallID: "k1", Local: "s1", Remote: "s2"})
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: data})
	end := until(t, msgs, "the call goes on", func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapCallEnd })
	var args ui.CallControlArgs
	if json.Unmarshal(end.Args, &args); args.CallID != "k1" {
		t.Fatalf("call.end %s", end.Args)
	}
}
