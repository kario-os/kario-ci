package main

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// upTo runs f on the app's loop and returns what the app sends from then
// until the toast mark f is followed by.
func upTo(t *testing.T, c *chat, msgs <-chan ui.Msg, f func()) []ui.Msg {
	t.Helper()
	const mark = "test mark"
	c.app.Post(func() { f(); c.app.Toast(mark) })
	var out []ui.Msg
	until(t, msgs, "no mark", func(m ui.Msg) bool {
		if m.T == ui.MsgToast && m.Text == mark {
			return true
		}
		out = append(out, m)
		return false
	})
	return out
}

func ofType(msgs []ui.Msg, t string) []ui.Msg {
	var out []ui.Msg
	for _, m := range msgs {
		if m.T == t {
			out = append(out, m)
		}
	}
	return out
}

// The caller hangs up before the call is answered (the server's hangup
// push): the app withdraws the incoming call it reported, and the chat
// notes a missed call, unread, without a notification of its own (the
// system leaves the missed-call notice), as for a call that rang out
// (notif_action "missed"). A hang-up with no call of that peer ringing
// withdraws nothing; a declined call is still noted as declined.
func TestCallerHangsUpBeforeTheAnswer(t *testing.T) {
	c, _, msgs := started(t)
	push := func(data string) []ui.Msg {
		t.Helper()
		return upTo(t, c, msgs, func() { c.pushData(ui.PushEvent{}, []byte(data)) })
	}
	last := func(peer string) (from, text string, unread int) {
		onLoop(c, func() {
			cv := c.find(peer)
			from, text, unread = cv.last().from, cv.last().text, cv.unread
		})
		return
	}
	reported := func(peer string) string {
		t.Helper()
		n := ofType(push(`{"type":"call","peer":"`+peer+`"}`), ui.MsgNotify)
		if len(n) != 1 || n[0].Notif.Kind != "call" {
			t.Fatalf("a call push for %s reported %+v", peer, n)
		}
		return n[0].Notif.ID
	}
	_, _, unread := last("lisi")

	id := reported("lisi")
	got := push(`{"type":"hangup","peer":"lisi"}`)
	if w := ofType(got, ui.MsgWithdrawCall); len(w) != 1 || w[0].Value != id {
		t.Fatalf("hung up, the app withdrew %+v, want call %s", w, id)
	}
	if n := ofType(got, ui.MsgNotify); len(n) != 0 {
		t.Errorf("hung up, the app notified %+v", n[0].Notif)
	}
	if from, text, u := last("lisi"); from != "lisi" || text != tr.T("[Missed video call]") || u != unread+1 {
		t.Errorf("hung up, the chat's last message is %q from %s (unread %d, was %d)", text, from, u, unread)
	}
	onLoop(c, func() {
		if len(c.ringing) != 0 {
			t.Errorf("hung up, still ringing: %v", c.ringing)
		}
	})
	if got := push(`{"type":"hangup","peer":"lisi"}`); len(ofType(got, ui.MsgWithdrawCall)) != 0 {
		t.Errorf("a hang-up with nothing ringing withdrew %+v", ofType(got, ui.MsgWithdrawCall))
	}

	id = reported("lisi")
	upTo(t, c, msgs, func() { c.notifAction(id, "missed") })
	if from, text, _ := last("lisi"); from != "lisi" || text != tr.T("[Missed video call]") {
		t.Errorf("rung out, the chat's last message is %q from %s", text, from)
	}
	id = reported("zhangsan")
	upTo(t, c, msgs, func() { c.notifAction(id, "decline") })
	if from, text, _ := last("zhangsan"); from != "me" || text != tr.T("[Video call declined]") {
		t.Errorf("declined, the chat's last message is %q from %s", text, from)
	}
}

// keyServer is a chat server that takes logins and hands each one's body
// to the test.
func keyServer(t *testing.T) (*httptest.Server, <-chan map[string]string) {
	logins := make(chan map[string]string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path == "/v1/login" {
			logins <- body
		}
	}))
	t.Cleanup(srv.Close)
	return srv, logins
}

// answer plays the Shell's answer to the app's next request for capability.
func answer(t *testing.T, shell *wire.Conn, msgs <-chan ui.Msg, capability string, res any) {
	t.Helper()
	req := until(t, msgs, "no "+capability, func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == capability })
	data, _ := json.Marshal(res)
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: data})
}

// logIn has the app log in to srv with the push key key ("": none), as it
// does at its start, and waits until the server has the login.
func logIn(t *testing.T, c *chat, shell *wire.Conn, msgs <-chan ui.Msg, srv *httptest.Server, logins <-chan map[string]string, key string) {
	t.Helper()
	loggedIn(t, shell, loggingIn(t, c, shell, msgs, srv), logins, key)
}

// loggingIn has the app start its login to srv, as at its start or on
// push.key_changed, and returns its request for the push key, unanswered.
func loggingIn(t *testing.T, c *chat, shell *wire.Conn, msgs <-chan ui.Msg, srv *httptest.Server) ui.Msg {
	t.Helper()
	c.app.Post(func() {
		c.srv, c.http = srv.URL, srv.Client()
		c.register()
	})
	answer(t, shell, msgs, ui.CapPushRegister, ui.PushToken{Token: "the app's token"})
	return until(t, msgs, "no "+ui.CapPushKey, func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapPushKey })
}

// loggedIn answers req, the app's request for its push key, with key and
// waits until the server has the login.
func loggedIn(t *testing.T, shell *wire.Conn, req ui.Msg, logins <-chan map[string]string, key string) {
	t.Helper()
	data, _ := json.Marshal(ui.PushKeyRes{Key: key})
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: data})
	select {
	case body := <-logins:
		if body["push_key"] != key {
			t.Fatalf("logged in with %v, want the push key %q", body, key)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the app did not log in")
	}
}

// unsealed hands the app a push whose data is plain, as the system does,
// and returns what the app sends for it.
func unsealed(t *testing.T, c *chat, msgs <-chan ui.Msg, data string) []ui.Msg {
	t.Helper()
	raw, _ := json.Marshal(ui.PushEvent{ID: "p1", Data: data})
	return upTo(t, c, msgs, func() { c.onPush(string(raw)) })
}

func ringing(c *chat) (r map[string]string) {
	onLoop(c, func() { r = maps.Clone(c.ringing) })
	return
}

// Once the app gave the chat server its push key, the server seals every
// push it sends, so an unsealed hang-up or call is someone else's (whoever
// learned the app's push token): the call ringing goes on, nothing is
// withdrawn and no call is reported. A sealed hang-up, which the system
// opens, still withdraws the call.
func TestUnsealedHangUpRefusedOnceKeyed(t *testing.T) {
	srv, logins := keyServer(t)
	c, shell, msgs := started(t)
	logIn(t, c, shell, msgs, srv, logins, "the app's push key")
	n := ofType(upTo(t, c, msgs, func() { c.ring("lisi") }), ui.MsgNotify)
	if len(n) != 1 {
		t.Fatalf("lisi's call reported %+v", n)
	}
	id := n[0].Notif.ID
	before := ringing(c)

	got := unsealed(t, c, msgs, `{"type":"hangup","peer":"lisi"}`)
	if w := ofType(got, ui.MsgWithdrawCall); len(w) != 0 {
		t.Errorf("an unsealed hang-up withdrew %+v", w)
	}
	if after := ringing(c); !maps.Equal(after, before) {
		t.Errorf("an unsealed hang-up left ringing %v, was %v", after, before)
	}
	if n := ofType(unsealed(t, c, msgs, `{"type":"call","peer":"zhangsan"}`), ui.MsgNotify); len(n) != 0 {
		t.Errorf("an unsealed call reported %+v", n[0].Notif)
	}

	raw, _ := json.Marshal(ui.PushEvent{ID: "p2", Data: "e1.sealed"})
	c.app.Post(func() { c.onPush(string(raw)) })
	answer(t, shell, msgs, ui.CapPushOpen, ui.PushOpenRes{Data: base64.StdEncoding.EncodeToString([]byte(`{"type":"hangup","peer":"lisi"}`))})
	until(t, msgs, "a sealed hang-up withdrew nothing", func(m ui.Msg) bool { return m.T == ui.MsgWithdrawCall && m.Value == id })
}

// The app keeps knowing it gave the server its key when it starts again
// (the system starts it on a VoIP push, before it logs in): an unsealed
// hang-up is refused then too. A login without a key, which the server
// takes as one, has unsealed pushes count again.
func TestUnsealedHangUpRefusedAfterARestart(t *testing.T) {
	srv, logins := keyServer(t)
	dir := t.TempDir()
	c, shell, msgs := startedIn(t, dir)
	logIn(t, c, shell, msgs, srv, logins, "the app's push key")
	onLoop(c, c.store.close)

	c, shell, msgs = startedIn(t, dir)
	upTo(t, c, msgs, func() { c.ring("lisi") })
	if w := ofType(unsealed(t, c, msgs, `{"type":"hangup","peer":"lisi"}`), ui.MsgWithdrawCall); len(w) != 0 {
		t.Errorf("started again, an unsealed hang-up withdrew %+v", w)
	}

	logIn(t, c, shell, msgs, srv, logins, "")
	if w := ofType(unsealed(t, c, msgs, `{"type":"hangup","peer":"lisi"}`), ui.MsgWithdrawCall); len(w) != 1 {
		t.Errorf("logged in without a key, an unsealed hang-up withdrew %+v, want lisi's call", w)
	}
}
