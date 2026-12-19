package main

import (
	"encoding/base64"
	"encoding/json"
	"log"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// pushOf is the push event id with data, as the system hands it over.
func pushOf(id, data string) string {
	raw, _ := json.Marshal(ui.PushEvent{ID: id, Data: data})
	return string(raw)
}

// sealedPush hands the app a push whose data is sealed and has the system
// open it to plain.
func sealedPush(t *testing.T, c *chat, shell *wire.Conn, msgs <-chan ui.Msg, id, plain string) {
	t.Helper()
	ev := pushOf(id, "e1.sealed")
	c.app.Post(func() { c.onPush(ev) })
	answer(t, shell, msgs, ui.CapPushOpen, ui.PushOpenRes{Data: base64.StdEncoding.EncodeToString([]byte(plain))})
}

func notifiedOf(text string) func(ui.Msg) bool {
	return func(m ui.Msg) bool { return m.T == ui.MsgNotify && m.Notif.Body == text }
}

// texts is peer's messages.
func texts(c *chat, peer string) (out []string) {
	onLoop(c, func() {
		cv := c.find(peer)
		c.loadMsgs(cv)
		for _, m := range cv.msgs {
			out = append(out, m.text)
		}
	})
	return
}

// row is peer's row in the chat list.
func row(c *chat, peer string) (n ui.Node) {
	onLoop(c, func() {
		for _, b := range c.listScreen().Body {
			if b.ID == "c:"+peer {
				n = b
			}
		}
	})
	return
}

// logged has what the app logs from now on come in lines.
func logged(t *testing.T) logLines {
	lines := make(logLines, 64)
	log.SetOutput(lines)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return lines
}

// saw waits for a line in lines that has want.
func saw(t *testing.T, lines logLines, want string) {
	t.Helper()
	end := time.After(2 * time.Second)
	for {
		select {
		case l := <-lines:
			if strings.Contains(l, want) {
				return
			}
		case <-end:
			t.Fatalf("nothing logged has %q", want)
		}
	}
}

// Once the app gave the chat server its push key, the server seals every
// push it sends, so an unsealed message or backlog is someone else's
// (whoever learned the app's push token): it adds nothing to the chat list
// or to the store, and the app logs what it dropped. A sealed message,
// which the system opens, comes in and is kept.
func TestUnsealedMessageRefusedOnceKeyed(t *testing.T) {
	srv, logins := keyServer(t)
	dir := t.TempDir()
	c, shell, msgs := startedIn(t, dir)
	logIn(t, c, shell, msgs, srv, logins, "the app's push key")
	lines := logged(t)
	before, listed := texts(c, "zhangsan"), row(c, "zhangsan")

	for _, p := range []struct{ id, data string }{
		{"p1", `{"type":"msg","peer":"zhangsan","text":"forged"}`},
		{"p2", `{"type":"msg","peer":"zhangsan","texts":["forged 1","forged 2"]}`},
	} {
		ev := pushOf(p.id, p.data)
		if n := ofType(upTo(t, c, msgs, func() { c.onPush(ev) }), ui.MsgNotify); len(n) != 0 {
			t.Errorf("unsealed push %s notified %+v", p.id, n[0].Notif)
		}
		saw(t, lines, "dropped an unsealed msg push "+p.id)
	}
	if got := texts(c, "zhangsan"); !slices.Equal(got, before) {
		t.Errorf("after the unsealed pushes Zhang San's messages are %q, were %q", got, before)
	}
	if r := row(c, "zhangsan"); r.Subtitle != listed.Subtitle || r.Badge != listed.Badge {
		t.Errorf("after the unsealed pushes Zhang San's row reads %q (badge %q), was %q (badge %q)", r.Subtitle, r.Badge, listed.Subtitle, listed.Badge)
	}

	sealedPush(t, c, shell, msgs, "p3", `{"type":"msg","peer":"zhangsan","text":"sealed"}`)
	until(t, msgs, "a sealed message was not notified", notifiedOf("sealed"))
	if r := row(c, "zhangsan"); r.Subtitle != "sealed" {
		t.Errorf("after a sealed message Zhang San's row reads %q", r.Subtitle)
	}
	onLoop(c, c.store.close)

	c, _, msgs = startedIn(t, dir)
	drain(msgs)
	if got, want := texts(c, "zhangsan"), append(slices.Clone(before), "sealed"); !slices.Equal(got, want) {
		t.Errorf("started again, Zhang San's messages are %q, want %q", got, want)
	}
}

// Without a key to give the server (an older system without push.key), the
// server's pushes are plain and the app takes them: a message and a backlog
// come into the chat list and the store.
func TestPlainMessageTakenUnkeyed(t *testing.T) {
	srv, logins := keyServer(t)
	dir := t.TempDir()
	c, shell, msgs := startedIn(t, dir)
	logIn(t, c, shell, msgs, srv, logins, "")
	before := texts(c, "lisi")

	for _, p := range []struct{ id, data, last string }{
		{"p1", `{"type":"msg","peer":"lisi","text":"plain"}`, "plain"},
		{"p2", `{"type":"msg","peer":"lisi","texts":["plain 1","plain 2"]}`, "plain 2"},
	} {
		ev := pushOf(p.id, p.data)
		c.app.Post(func() { c.onPush(ev) })
		until(t, msgs, "plain push "+p.id+" was not notified", notifiedOf(p.last))
	}
	want := append(slices.Clone(before), "plain", "plain 1", "plain 2")
	if got := texts(c, "lisi"); !slices.Equal(got, want) {
		t.Errorf("Li Si's messages are %q, want %q", got, want)
	}
	if r := row(c, "lisi"); r.Subtitle != "plain 2" {
		t.Errorf("Li Si's row reads %q", r.Subtitle)
	}
	onLoop(c, c.store.close)

	c, _, msgs = startedIn(t, dir)
	drain(msgs)
	if got := texts(c, "lisi"); !slices.Equal(got, want) {
		t.Errorf("started again, Li Si's messages are %q, want %q", got, want)
	}
}

// The app started again (the system starts it for a push, before it logs
// in) knows its server has its key: while it logs in, an unsealed message
// is dropped and a sealed one opens. After the system replaced the key
// (push.key_changed), a push sealed to the key it dropped, which push.open
// can no longer open, is logged and shown nowhere.
func TestSealedPushesWhileLoggingIn(t *testing.T) {
	srv, logins := keyServer(t)
	dir := t.TempDir()
	c, shell, msgs := startedIn(t, dir)
	logIn(t, c, shell, msgs, srv, logins, "the first key")
	onLoop(c, c.store.close)

	c, shell, msgs = startedIn(t, dir)
	lines := logged(t)
	before := texts(c, "zhangsan")
	req := loggingIn(t, c, shell, msgs, srv)
	ev := pushOf("p1", `{"type":"msg","peer":"zhangsan","text":"forged"}`)
	if n := ofType(upTo(t, c, msgs, func() { c.onPush(ev) }), ui.MsgNotify); len(n) != 0 {
		t.Errorf("while logging in, an unsealed message notified %+v", n[0].Notif)
	}
	saw(t, lines, "dropped an unsealed msg push p1")
	sealedPush(t, c, shell, msgs, "p2", `{"type":"msg","peer":"zhangsan","text":"while logging in"}`)
	until(t, msgs, "while logging in, a sealed message was not notified", notifiedOf("while logging in"))
	loggedIn(t, shell, req, logins, "the first key")

	req = loggingIn(t, c, shell, msgs, srv)
	ev = pushOf("p3", "e1.sealed to the first key")
	c.app.Post(func() { c.onPush(ev) })
	open := until(t, msgs, "no "+ui.CapPushOpen, func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapPushOpen })
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: open.Req, Err: "cannot open sealed push data"})
	saw(t, lines, "push p3: cannot open: ")
	if n := ofType(upTo(t, c, msgs, func() {}), ui.MsgNotify); len(n) != 0 {
		t.Errorf("a push the system could not open notified %+v", n[0].Notif)
	}
	loggedIn(t, shell, req, logins, "the second key")
	if got, want := texts(c, "zhangsan"), append(slices.Clone(before), "while logging in"); !slices.Equal(got, want) {
		t.Errorf("Zhang San's messages are %q, want %q", got, want)
	}
}
