// phone-chatsrv is the chat sample's server (examples/chat-sample), the
// reference of an app server that reaches its app through the system push:
// the app logs in with its push token and sends messages here; replies and
// calls come back only through the push gateway, so the app need not stay
// resident (it is frozen in the background like every app).
//
//	phone-chatsrv [--listen 127.0.0.1:8791] [--addr-file PATH] (--gateway URL | --gateway-file PATH)
//	              [--merchant-dir DIR [--merchant-registry FILE]]
//
// HTTP, JSON bodies:
//
//	POST /v1/login    {user, push_token, push_key}
//	POST /v1/send     {from, to, kind, text, secs}   (see examples/chat-sample/bot)
//	POST /v1/deliver  {from, to, text}
//	POST /v1/orders   {app, item} or {app, items}    (the demo merchant, merchant.go)
//
// A message reply is pushed with a notification (title: the peer, body: the
// text, thread: the conversation) plus the data the app files away, sealed
// to the app's push key; a call is a VoIP push. deliver is a message a peer
// (another account, bot.Peers) sends the user to of its own accord, pushed
// the same way at once: the second account's traffic of a standby test
// (tools/android-compare/traffic.sh); 404 when to has not logged in.
//
// A reply due before its user has logged in (the app was ended before it
// logged in and comes back later) is kept for that user, as a real server
// keeps an account's messages: at most heldMax replies for heldFor each,
// pushed in order at the login; what ages out or does not fit is dropped and
// logged.
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/kario-os/kario/examples/chat-sample/bot"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/svc"
)

// testClip is the browser test's video download (2 s of VP8, 96×72).
//
//go:embed testdata/clip.webm
var testClip []byte

// testClipVP9 is the web video test's other clip (2 s of VP9 with Opus
// sound, 96×72).
//
//go:embed testdata/clip-vp9.webm
var testClipVP9 []byte

// testManual is the browser test's text download.
//
//go:embed testdata/manual.txt
var testManual []byte

const (
	heldMax = 16
	heldFor = 10 * time.Second
)

type server struct {
	gwFlag, gwFile string
	mu             sync.Mutex
	tokens         map[string]string // user -> push token
	keys           map[string]string // user -> the app's push key (seals data)
	held           map[string][]heldReply
	heldID         uint64
	holdMax        int
	holdFor        time.Duration
	http           *http.Client
	shop           *shop // nil: no orders
}

type heldReply struct {
	id uint64
	p  push.Send
}

var errNotLoggedIn = errors.New("not logged in")

func (s *server) push(user string, p push.Send) error {
	s.mu.Lock()
	var key string
	p.Token, key = s.tokens[user], s.keys[user]
	s.mu.Unlock()
	if key != "" && p.Data != "" {
		sealed, err := push.Seal(key, []byte(p.Data))
		if err != nil {
			return fmt.Errorf("seal for %s: %w", user, err)
		}
		p.Data = sealed
	}
	if p.Token == "" {
		return fmt.Errorf("%s is %w", user, errNotLoggedIn)
	}
	// Any instance of the gateway cluster takes the push; an unreachable one
	// is skipped, a refusal (bad token, too large) is final.
	gws, err := push.Gateways(s.gwFlag, s.gwFile)
	raw, _ := json.Marshal(p)
	start := time.Now()
	var took struct {
		ID     string `json:"id"`
		Online bool   `json:"online"`
	}
	for _, gw := range gws {
		var resp *http.Response
		if resp, err = s.http.Post(gw+"/v1/push", "application/json", bytes.NewReader(raw)); err != nil {
			continue
		}
		if resp.StatusCode != http.StatusOK {
			err = errors.New(resp.Status)
		} else {
			_ = json.NewDecoder(resp.Body).Decode(&took)
		}
		resp.Body.Close()
		break
	}
	if err != nil {
		return fmt.Errorf("push to %s: %w", user, err)
	}
	log.Printf("pushed to %s: %s, device online %v (%v)", user, took.ID, took.Online, time.Since(start).Round(time.Millisecond))
	return nil
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	var q struct {
		User      string `json:"user"`
		PushToken string `json:"push_token"`
		PushKey   string `json:"push_key"`
	}
	if !decode(w, r, &q) || q.User == "" || q.PushToken == "" {
		return
	}
	s.mu.Lock()
	s.tokens[q.User] = q.PushToken
	s.keys[q.User] = q.PushKey
	held := s.held[q.User]
	delete(s.held, q.User)
	s.mu.Unlock()
	log.Printf("%s logged in", q.User)
	if len(held) > 0 {
		log.Printf("%d replies held for %s pushed now", len(held), q.User)
	}
	for _, h := range held {
		if err := s.push(q.User, h.p); err != nil {
			log.Printf("reply dropped: %v", err)
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}

// reply pushes p to user, or keeps it until user logs in.
func (s *server) reply(user string, p push.Send) {
	s.mu.Lock()
	if s.tokens[user] == "" {
		if len(s.held[user]) >= s.holdMax {
			s.mu.Unlock()
			log.Printf("reply dropped: %s is %v and already has %d replies held", user, errNotLoggedIn, s.holdMax)
			return
		}
		if s.held == nil {
			s.held = map[string][]heldReply{}
		}
		s.heldID++
		id := s.heldID
		s.held[user] = append(s.held[user], heldReply{id, p})
		s.mu.Unlock()
		time.AfterFunc(s.holdFor, func() { s.expire(user, id) })
		log.Printf("reply held: %s is %v", user, errNotLoggedIn)
		return
	}
	s.mu.Unlock()
	if err := s.push(user, p); err != nil {
		log.Printf("reply dropped: %v", err)
	}
}

func (s *server) expire(user string, id uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.held[user]
	for i, h := range list {
		if h.id != id {
			continue
		}
		if list = append(list[:i:i], list[i+1:]...); len(list) == 0 {
			delete(s.held, user)
		} else {
			s.held[user] = list
		}
		log.Printf("reply dropped: %s did not log in within %v", user, s.holdFor)
		return
	}
}

func (s *server) send(w http.ResponseWriter, r *http.Request) {
	var m bot.Message
	if !decode(w, r, &m) || m.From == "" || m.To == "" {
		return
	}
	name := bot.Peers[m.To]
	replies := bot.Replies(m)
	log.Printf("%s sent %s a %s message: %d replies", m.From, m.To, m.Kind, len(replies))
	for _, rep := range replies {
		rep := rep
		time.AfterFunc(rep.After, func() {
			if rep.Call {
				data, _ := json.Marshal(map[string]string{"type": "call", "peer": m.To})
				s.reply(m.From, push.Send{Kind: "voip", Data: string(data)})
			} else {
				data, _ := json.Marshal(map[string]string{"type": "msg", "peer": m.To, "text": rep.Text})
				s.reply(m.From, push.Send{Title: name, Body: rep.Text, Data: string(data), Thread: m.To})
			}
		})
	}
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}

func (s *server) deliver(w http.ResponseWriter, r *http.Request) {
	var q struct {
		From string `json:"from"`
		To   string `json:"to"`
		Text string `json:"text"`
	}
	if !decode(w, r, &q) {
		return
	}
	name, known := bot.Peers[q.From]
	if !known || q.To == "" || q.Text == "" {
		http.Error(w, "from is a peer the server knows, to a user, text not empty", http.StatusBadRequest)
		return
	}
	data, _ := json.Marshal(map[string]string{"type": "msg", "peer": q.From, "text": q.Text})
	if err := s.push(q.To, push.Send{Title: name, Body: q.Text, Data: string(data), Thread: q.From}); err != nil {
		code := http.StatusBadGateway
		if errors.Is(err, errNotLoggedIn) {
			code = http.StatusNotFound
		}
		http.Error(w, err.Error(), code)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}

func main() {
	listen := flag.String("listen", "127.0.0.1:8791", "address the app connects to")
	addrFile := flag.String("addr-file", "", "write the server URL here once listening")
	gw := flag.String("gateway", "", "push gateway URL")
	gwFile := flag.String("gateway-file", "", "read the push gateway URLs from these files, comma-separated")
	gwCert := flag.String("gateway-cert", "", "pin the push gateway's TLS certificate (PEM)")
	merchantDir := flag.String("merchant-dir", "", "the demo merchant's directory, where it keeps its key; without it no orders")
	registry := flag.String("merchant-registry", "", "register the demo merchant's public key in this file, the pay sample's merchants")
	flag.Parse()
	if (*gw == "") == (*gwFile == "") {
		log.Fatal("give exactly one of --gateway and --gateway-file")
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	client, err := push.Client(*gwCert, 10*time.Second)
	if err != nil {
		log.Fatal(err)
	}
	s := &server{gwFlag: *gw, gwFile: *gwFile, tokens: map[string]string{}, keys: map[string]string{},
		holdMax: heldMax, holdFor: heldFor, http: client}
	// The chat server serves without its shop when the shop cannot open.
	if *merchantDir != "" {
		if s.shop, err = openShop(*merchantDir, *registry); err != nil {
			log.Printf("the demo merchant takes no orders: %v", err)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/login", s.login)
	mux.HandleFunc("POST /v1/send", s.send)
	mux.HandleFunc("POST /v1/deliver", s.deliver)
	mux.HandleFunc("POST /v1/orders", s.orders)
	// The apps in network namespaces of their own reach it at the service
	// address, and so do the links in its pages (bot.Base).
	ln, err := svc.Listen(*listen)
	if err != nil {
		log.Fatal(err)
	}
	url := "http://" + ln.Addr().String()
	bot.Base = url
	for path, page := range map[string]string{"/article": bot.Article, "/arch": bot.Arch, "/search": bot.Search, "/tools": bot.Tools} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(page))
		})
	}
	webTest(mux)
	vendorSite(mux)
	// The browser test's ad (the content blocker drops it) and download.
	mux.HandleFunc("GET /phone-test-ad.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write([]byte("window.phoneAd = true;\n"))
	})
	mux.HandleFunc("GET /clip.webm", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/webm")
		w.Header().Set("Content-Disposition", `attachment; filename="clip.webm"`)
		_, _ = w.Write(testClip)
	})
	mux.HandleFunc("GET /manual.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="manual.txt"`)
		_, _ = w.Write(testManual)
	})
	if *addrFile != "" {
		if err := os.WriteFile(*addrFile+".tmp", []byte(url+"\n"), 0o644); err != nil {
			log.Fatal(err)
		}
		if err := os.Rename(*addrFile+".tmp", *addrFile); err != nil {
			log.Fatal(err)
		}
	}
	log.Printf("phone-chatsrv (the chat sample's server): %s", url)
	log.Fatal(http.Serve(ln, mux))
}

// vendorSite is the browser test's ad network's site, its ad script and
// its ad frame. The browser reaches them by the content blocker's test
// domain (adscan's browser_test_domains), a .localhost name, which is this
// server on the phone's loopback.
func vendorSite(mux *http.ServeMux) {
	serve := func(kind, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", kind)
			_, _ = w.Write([]byte(body))
		}
	}
	mux.HandleFunc("GET /vendor", serve("text/html; charset=utf-8", bot.Vendor))
	mux.HandleFunc("GET /vendor/sdk.js", serve("text/javascript", "window.phoneVendorAd = true;\n"))
	mux.HandleFunc("GET /vendor/frame", serve("text/html; charset=utf-8", "<!doctype html><script>parent.phoneVendorFrame = true;</script>\n"))
}
