package main

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk/sdktest"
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
	t.Setenv("PHONE_DATA_DIR", dir)
	app, conn := sdktest.New(t)
	shell := wire.New(conn)
	t.Cleanup(func() { shell.Close() })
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

// lastCallPage is the last call page among msgs.
func lastCallPage(t *testing.T, msgs []ui.Msg) ui.Msg {
	t.Helper()
	for i := len(msgs) - 1; i >= 0; i-- {
		if s := msgs[i].Screen; s != nil && s.ID == "call" {
			return msgs[i]
		}
	}
	t.Fatalf("no call page in %+v", msgs)
	return ui.Msg{}
}

// onSpeakerShown: the call page says the call is on the speaker, its
// Speaker action turning it off; else neither.
func onSpeakerShown(t *testing.T, step string, m ui.Msg, on bool) {
	t.Helper()
	label := ""
	for _, a := range m.Screen.Actions {
		if a.ID == "speaker" {
			label = a.Label
		}
	}
	want := map[bool]string{false: tr.T("Speaker"), true: tr.T("Speaker off")}[on]
	if label != want || shows(m, tr.T("Speaker on")) != on {
		t.Fatalf("%s: the call page's speaker action is %q (want %q), says %q: %v", step, label, want, tr.T("Speaker on"), shows(m, tr.T("Speaker on")))
	}
}

// The call page's Speaker puts the app's own call on the speaker and back
// (audio.route); pressed while the call connects, it is asked once the
// system has the call. Refused (an older system wants the phone
// permission), the page goes back to the earpiece and a toast says why.
// Before, Speaker only showed a toast.
func TestCallSpeaker(t *testing.T) {
	c, shell, msgs := started(t)
	c.app.Post(func() { c.startCall("zhangsan", true) })
	start := until(t, msgs, "no call.start", func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapCallStart })
	got := upTo(t, c, msgs, func() { c.callAction("speaker") })
	for _, m := range got {
		if m.T == ui.MsgReq && m.Cap == ui.CapAudioRoute {
			t.Fatalf("audio.route %s asked before the system had the call", m.Args)
		}
	}
	onSpeakerShown(t, "pressed while connecting", lastCallPage(t, got), true)

	asked := func(step, route string) ui.Msg {
		t.Helper()
		req := until(t, msgs, step+": no audio.route", func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapAudioRoute })
		var args ui.AudioRouteArgs
		if json.Unmarshal(req.Args, &args); args.Route != route {
			t.Fatalf("%s: audio.route %s, want %q", step, req.Args, route)
		}
		return req
	}
	routed := func(req ui.Msg) { _ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: req.Args}) }
	data, _ := json.Marshal(ui.CallStartResult{CallID: "k1", Local: "s1", Remote: "s2"})
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: start.Req, OK: true, Data: data})
	routed(asked("connected", ui.RouteSpeaker))

	c.app.Post(func() { c.callAction("speaker") })
	req := asked("pressed again", ui.RouteEarpiece)
	page := until(t, msgs, "pressed again: no call page", func(m ui.Msg) bool { return m.Screen != nil && m.Screen.ID == "call" })
	onSpeakerShown(t, "pressed again", page, false)
	routed(req)

	c.app.Post(func() { c.callAction("speaker") })
	req = asked("pressed once more", ui.RouteSpeaker)
	page = until(t, msgs, "pressed once more: no call page", func(m ui.Msg) bool { return m.Screen != nil && m.Screen.ID == "call" })
	onSpeakerShown(t, "pressed once more", page, true)
	const why = "permission not declared in manifest: phone"
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, Err: why})
	until(t, msgs, "no toast says why", func(m ui.Msg) bool {
		return m.T == ui.MsgToast && m.Text == tr.T("Cannot switch the sound: %v", why)
	})
	page = until(t, msgs, "the refused speaker stays on the page", func(m ui.Msg) bool { return m.Screen != nil && m.Screen.ID == "call" })
	onSpeakerShown(t, "refused", page, false)
}

// The call page's Speaker follows where the system says the call's sound
// is (ui.EventAudioRoute): taken back to the earpiece, put on the speaker
// by the dialer, on a headset; the next press asks for the speaker.
// Before, the page went on saying the speaker was on.
func TestCallSpeakerFollowsTheSystem(t *testing.T) {
	c, shell, msgs := started(t)
	c.app.Post(func() { c.startCall("zhangsan", true) })
	start := until(t, msgs, "no call.start", func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapCallStart })
	data, _ := json.Marshal(ui.CallStartResult{CallID: "k1", Local: "s1", Remote: "s2"})
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: start.Req, OK: true, Data: data})
	speakerPage := func(step string, on bool) {
		t.Helper()
		page := until(t, msgs, step+": no call page with the speaker "+map[bool]string{false: "off", true: "on"}[on], func(m ui.Msg) bool {
			return m.Screen != nil && m.Screen.ID == "call" && shows(m, tr.T("Speaker on")) == on
		})
		onSpeakerShown(t, step, page, on)
	}
	asked := func(step, route string) {
		t.Helper()
		req := until(t, msgs, step+": no audio.route", func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapAudioRoute })
		var args ui.AudioRouteArgs
		if json.Unmarshal(req.Args, &args); args.Route != route {
			t.Fatalf("%s: audio.route %s, want %q", step, req.Args, route)
		}
		_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: req.Args})
	}
	c.app.Post(func() { c.callAction("speaker") })
	asked("pressed", ui.RouteSpeaker)
	speakerPage("pressed", true)
	for _, x := range []struct {
		step, route string
		on          bool
	}{
		{"taken back", ui.RouteEarpiece, false},
		{"the dialer's speaker", ui.RouteSpeaker, true},
		{"a headset", ui.RouteHeadset, false},
	} {
		c.app.Post(func() { c.onCallRoute(x.route) })
		speakerPage(x.step, x.on)
	}
	c.app.Post(func() { c.callAction("speaker") })
	asked("pressed after the headset", ui.RouteSpeaker)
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
