package main

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/examples/chat-sample/bot"
	"github.com/kario-os/kario/push"
)

type gateway struct {
	mu     sync.Mutex
	pushed []push.Send
	status int
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var p push.Send
	_ = json.NewDecoder(r.Body).Decode(&p)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.status != 0 {
		w.WriteHeader(g.status)
		return
	}
	g.pushed = append(g.pushed, p)
}

// got waits up to 5 s for n pushes and returns what the gateway has then.
func (g *gateway) got(n int) []push.Send {
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		g.mu.Lock()
		p := append([]push.Send(nil), g.pushed...)
		g.mu.Unlock()
		if len(p) >= n || time.Now().After(end) {
			return p
		}
	}
}

func newServer(t *testing.T) (*server, *gateway) {
	gw := &gateway{}
	ts := httptest.NewServer(gw)
	t.Cleanup(ts.Close)
	return &server{gwFlag: ts.URL, tokens: map[string]string{}, keys: map[string]string{},
		holdMax: heldMax, holdFor: heldFor, http: ts.Client()}, gw
}

func call(h http.HandlerFunc, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest("POST", "/", strings.NewReader(body)))
	return rec
}

func TestDeliverPushesAMessageFromAPeer(t *testing.T) {
	s, gw := newServer(t)
	if rec := call(s.login, `{"user":"me","push_token":"tok"}`); rec.Code != http.StatusOK {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	if rec := call(s.deliver, `{"from":"lisi","to":"me","text":"msg 7"}`); rec.Code != http.StatusOK {
		t.Fatalf("deliver: %d %s", rec.Code, rec.Body)
	}
	if len(gw.pushed) != 1 {
		t.Fatalf("pushed %d, want 1", len(gw.pushed))
	}
	p := gw.pushed[0]
	if p.Token != "tok" || p.Title != bot.Peers["lisi"] || p.Body != "msg 7" || p.Thread != "lisi" {
		t.Errorf("push %+v", p)
	}
	var data map[string]string
	if err := json.Unmarshal([]byte(p.Data), &data); err != nil || data["type"] != "msg" || data["peer"] != "lisi" || data["text"] != "msg 7" {
		t.Errorf("data %q (%v)", p.Data, err)
	}
}

func TestDeliverSealsToThePushKey(t *testing.T) {
	s, gw := newServer(t)
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub := base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
	call(s.login, `{"user":"me","push_token":"tok","push_key":"`+pub+`"}`)
	if rec := call(s.deliver, `{"from":"zhangsan","to":"me","text":"hi"}`); rec.Code != http.StatusOK {
		t.Fatalf("deliver: %d %s", rec.Code, rec.Body)
	}
	if len(gw.pushed) != 1 || !push.IsSealed(gw.pushed[0].Data) {
		t.Fatalf("pushed %+v", gw.pushed)
	}
	plain, err := push.Open(key, gw.pushed[0].Data)
	if err != nil || !strings.Contains(string(plain), `"text":"hi"`) {
		t.Errorf("opened %q (%v)", plain, err)
	}
}

// The app drops every unsealed push once it gave its push key, so every
// push to a user with a key is sealed to it: the bot's message replies and
// calls (a VoIP push) as well as a peer's message.
func TestEveryPushToAKeyedUserSealed(t *testing.T) {
	s, gw := newServer(t)
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub := base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
	call(s.login, `{"user":"me","push_token":"tok","push_key":"`+pub+`"}`)
	for _, m := range []bot.Message{{From: "me", To: "zhangsan", Kind: "photo"}, {From: "me", To: "zhangsan", Kind: "ring"}} {
		raw, _ := json.Marshal(m)
		if rec := call(s.send, string(raw)); rec.Code != http.StatusOK {
			t.Fatalf("send: %d %s", rec.Code, rec.Body)
		}
	}
	if rec := call(s.deliver, `{"from":"lisi","to":"me","text":"hi"}`); rec.Code != http.StatusOK {
		t.Fatalf("deliver: %d %s", rec.Code, rec.Body)
	}
	got := gw.got(3)
	var kinds []string
	for _, p := range got {
		var data struct {
			Type string `json:"type"`
			Peer string `json:"peer"`
		}
		plain, err := push.Open(key, p.Data)
		if err != nil || json.Unmarshal(plain, &data) != nil {
			t.Errorf("%s push %q opened %q (%v)", p.Kind, p.Data, plain, err)
			continue
		}
		kinds = append(kinds, strings.TrimSpace(data.Type+" "+data.Peer+" "+p.Kind))
	}
	slices.Sort(kinds)
	if want := []string{"call zhangsan voip", "msg lisi", "msg zhangsan"}; !slices.Equal(kinds, want) {
		t.Errorf("pushed %q, want %q", kinds, want)
	}
}

func TestDeliverRefuses(t *testing.T) {
	s, gw := newServer(t)
	call(s.login, `{"user":"me","push_token":"tok"}`)
	for _, c := range []struct {
		body string
		code int
	}{
		{`{"from":"lisi","to":"nobody","text":"x"}`, http.StatusNotFound},
		{`{"from":"stranger","to":"me","text":"x"}`, http.StatusBadRequest},
		{`{"from":"lisi","to":"me","text":""}`, http.StatusBadRequest},
		{`not json`, http.StatusBadRequest},
	} {
		if rec := call(s.deliver, c.body); rec.Code != c.code {
			t.Errorf("%s: %d, want %d", c.body, rec.Code, c.code)
		}
	}
	if len(gw.pushed) != 0 {
		t.Errorf("pushed %+v", gw.pushed)
	}
	gw.status = http.StatusGone
	if rec := call(s.deliver, `{"from":"lisi","to":"me","text":"x"}`); rec.Code != http.StatusBadGateway {
		t.Errorf("gateway refused: %d, want %d", rec.Code, http.StatusBadGateway)
	}
}

// The selftest's tombstone case: the app sent a message, was ended before it
// logged in, and its next process logs in only after the bot's answer was due.
func TestReplyDueBeforeTheLoginComesAtTheLogin(t *testing.T) {
	s, gw := newServer(t)
	m := bot.Message{From: "me", To: "zhangsan", Kind: "text", Text: "see you"}
	raw, _ := json.Marshal(m)
	if rec := call(s.send, string(raw)); rec.Code != http.StatusOK {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	time.Sleep(bot.Replies(m)[0].After + 300*time.Millisecond)
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub := base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
	if rec := call(s.login, `{"user":"me","push_token":"tok","push_key":"`+pub+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	got := gw.got(1)
	if len(got) != 1 {
		t.Fatalf("pushed %d after the login, want the reply", len(got))
	}
	p := got[0]
	if p.Token != "tok" || p.Title != bot.Peers["zhangsan"] || p.Body != bot.Replies(m)[0].Text || p.Thread != "zhangsan" {
		t.Errorf("push %+v", p)
	}
	if plain, err := push.Open(key, p.Data); err != nil || !strings.Contains(string(plain), `"type":"msg"`) {
		t.Errorf("data %q opened %q (%v): sealed to the key the login brought", p.Data, plain, err)
	}
}

func TestHeldRepliesInOrderAndBounded(t *testing.T) {
	s, gw := newServer(t)
	s.holdMax = 3
	for _, text := range []string{"1", "2", "3", "4"} {
		s.reply("me", push.Send{Body: text})
	}
	s.reply("other", push.Send{Body: "o"})
	call(s.login, `{"user":"me","push_token":"tok"}`)
	got := gw.got(3)
	var bodies []string
	for _, p := range got {
		bodies = append(bodies, p.Token+":"+p.Body)
	}
	if strings.Join(bodies, " ") != "tok:1 tok:2 tok:3" {
		t.Errorf("pushed %v, want the first three in order (the fourth did not fit, other's stays)", bodies)
	}
	s.reply("me", push.Send{Body: "5"})
	if got := gw.got(4); len(got) != 4 || got[3].Body != "5" {
		t.Errorf("after the login a reply goes at once: %+v", got)
	}
	s.mu.Lock()
	n := len(s.held["other"])
	s.mu.Unlock()
	if n != 1 {
		t.Errorf("other has %d held, want 1", n)
	}
}

func TestHeldReplyAgesOut(t *testing.T) {
	s, gw := newServer(t)
	s.holdFor = 20 * time.Millisecond
	s.reply("me", push.Send{Body: "late"})
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		s.mu.Lock()
		_, held := s.held["me"]
		s.mu.Unlock()
		if !held {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the reply is still held after 5 s")
		}
	}
	call(s.login, `{"user":"me","push_token":"tok"}`)
	time.Sleep(50 * time.Millisecond)
	if got := gw.got(0); len(got) != 0 {
		t.Errorf("pushed %+v, want nothing: it aged out", got)
	}
}
