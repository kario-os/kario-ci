package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/sdk/sdktest"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// running runs the browser on a socket the test plays the Shell on (shell);
// msgs gets what it sends but its hello.
func running(t *testing.T) (*browser, *wire.Conn, <-chan ui.Msg) {
	t.Helper()
	i18ntest.SetLang(t, "en")
	t.Setenv("PHONE_DATA_DIR", t.TempDir())
	app, conn := sdktest.New(t)
	shell := wire.New(conn)
	t.Cleanup(func() { shell.Close() })
	b := &browser{app: app, client: newReadClient()}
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
	return b, shell, msgs
}

// until is the first message ok takes (sent), none showing a web node.
func until(t *testing.T, msgs <-chan ui.Msg, why string, ok func(ui.Msg) bool) ui.Msg {
	t.Helper()
	return sent(t, msgs, why, func(m ui.Msg) bool {
		if m.Screen != nil {
			for _, n := range m.Screen.Body {
				if n.Kind == ui.KindWeb {
					t.Fatalf("a web node in reading mode: %+v", m.Screen)
				}
			}
		}
		return ok(m)
	})
}

// sent is the first message ok takes, the test failing (why) after 5 s.
func sent(t *testing.T, msgs <-chan ui.Msg, why string, ok func(ui.Msg) bool) ui.Msg {
	t.Helper()
	end := time.After(5 * time.Second)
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

// shown: m shows a page's text as reading mode does, a doc.
func shown(m ui.Msg, text string) bool {
	return m.Screen != nil && len(m.Screen.Body) > 0 && m.Screen.Body[0].Kind == ui.KindDoc && strings.Contains(m.Screen.Body[0].Text, text)
}

// A link handed over in reading mode (the Shell's "read:", on a phone
// without the memory for the browser) shows the page's text as a doc with
// no web node, its title the page's; a link in it (the system's "link:N"
// action) reads on a screen over it, Back drops it; a page that is not
// there says what the site answered, and an address that is not the web's
// is not fetched.
func TestReadingMode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/article":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><head><title>Second spring</title><script>alert(1)</script></head><body><nav>Home</nav>
<article><h1>Second spring</h1><p>Keyboard phones are back, and they read the web as text.</p><p>More in <a href="/arch">the architecture</a>.</p></article></body></html>`))
		case "/arch":
			_, _ = w.Write([]byte(`<html><head><title>Architecture</title></head><body><main><p>Semantic nodes all the way down.</p></main></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	b, _, msgs := running(t)
	b.app.Post(func() { b.read(srv.URL+"/article", false) })
	until(t, msgs, "no reading screen", func(m ui.Msg) bool { return m.T == ui.MsgReset && m.Screen.ID == "read:0" })
	page := until(t, msgs, "the article never read", func(m ui.Msg) bool { return m.T == ui.MsgUpdate && shown(m, "read the web as text") })
	if page.Screen.ID != "read:0" || page.Screen.Title != "Second spring" || strings.Contains(page.Screen.Body[0].Text, "alert") || strings.Contains(page.Screen.Body[0].Text, "Home") {
		t.Fatalf("the article: %+v", page.Screen)
	}

	b.app.Post(func() {
		b.readAction(sdk.ActionEvent{Screen: "read:0", Action: "link:1", Value: srv.URL + "/arch"})
	})
	until(t, msgs, "the link not pushed", func(m ui.Msg) bool { return m.T == ui.MsgPush && m.Screen.ID == "read:1" })
	until(t, msgs, "the link never read", func(m ui.Msg) bool {
		return m.T == ui.MsgUpdate && m.Screen.ID == "read:1" && shown(m, "Semantic nodes")
	})
	done := make(chan []string)
	b.app.Post(func() { b.readPopped("read:1"); done <- append([]string(nil), b.reads...) })
	if got := <-done; len(got) != 1 || got[0] != srv.URL+"/article" {
		t.Fatalf("after Back the pages read are %q", got)
	}

	b.app.Post(func() { b.read(srv.URL+"/gone", false) })
	gone := until(t, msgs, "no answer for a page not there", func(m ui.Msg) bool {
		return m.T == ui.MsgUpdate && m.Screen.ID == "read:0" && strings.HasPrefix(m.Screen.Title, "Cannot open")
	})
	if got := gone.Screen.Body[0].Text; got != tr.T("The site answered %d", 404) {
		t.Fatalf("a page not there: %q", got)
	}
	if _, err := readPage(b.client, "file:///etc/passwd"); err == nil || err.Error() != tr.T("Reading mode opens web addresses (http and https) only") {
		t.Fatalf("a file address: %v", err)
	}
}

// offline is a transport with no network: each fetch fails at once.
type offline struct{}

func (offline) RoundTrip(*http.Request) (*http.Response, error) { return nil, errors.New("no network") }

// * on an open page (14 §5, the browser's digits) reads it in reading mode:
// its address fetched again here, as a link handed over is, its text on a
// screen pushed over the page screen, a link in it read on a screen over
// that. The page stays as it was under them, neither reloaded nor sent
// again, where it was scrolled to kept, and Back shows it again; a link
// handed over meanwhile takes every screen read away. A page whose text
// comes only with its scripts (or a sign-in) says so in a line instead of
// an empty page. Before, * reloaded the page.
func TestPageReadingMode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/article":
			_, _ = w.Write([]byte(`<html><head><title>Second spring</title></head><body><nav>Home</nav>
<article><h1>Second spring</h1><p>Keyboard phones are back, and they read the web as text.</p><p>More in <a href="/arch">the architecture</a>.</p></article></body></html>`))
		case "/arch":
			_, _ = w.Write([]byte(`<html><head><title>Architecture</title></head><body><main><p>Semantic nodes all the way down.</p></main></body></html>`))
		case "/app":
			_, _ = w.Write([]byte(`<html><head><title>Web app</title><script src="/app.js"></script></head><body><div id="root"></div>
<noscript>Turn on JavaScript to use this app.</noscript></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	b, _, msgs := running(t)
	// read is the first message ok takes, the page under the screens read
	// neither sent again nor controlled (a reload) meanwhile.
	read := func(why string, ok func(ui.Msg) bool) ui.Msg {
		t.Helper()
		return until(t, msgs, why, func(m ui.Msg) bool {
			if m.T == ui.MsgReq && m.Cap == ui.CapWebControl {
				t.Fatalf("%s: the page controlled: %s", why, m.Args)
			}
			return ok(m)
		})
	}
	pushed := func(n int) func(ui.Msg) bool {
		return func(m ui.Msg) bool { return m.T == ui.MsgPush && m.Screen.ID == readID(n) }
	}
	article := srv.URL + "/article"
	on(b, func() { b.start("open:" + article) })
	pageWith(t, msgs, "the page not pushed", shows("p1"))
	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: article, Title: "Second spring"})
	s := pageWith(t, msgs, "the page loaded not shown", func(s ui.Screen) bool { return s.Title == "Second spring" })
	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: article, Title: "Second spring", Scroll: 900})
	star := keyed(s.Actions, "*")
	if star == nil {
		t.Fatalf("nothing on *: %+v", s.Actions)
	}

	act(b, "page", "p1", star.ID, nil)
	read("* did not push a reading screen", pushed(0))
	got := read("the page never read", func(m ui.Msg) bool { return m.T == ui.MsgUpdate && shown(m, "read the web as text") }).Screen
	if got.ID != readID(0) || got.Title != "Second spring" || strings.Contains(got.Body[0].Text, "Home") {
		t.Fatalf("the page read: %+v", got)
	}
	if last := got.Body[len(got.Body)-1].Text; last != tr.T("Reading mode: the page's text, fetched again without its cookies or scripts; its links in the menu.") {
		t.Fatalf("the reading screen over a page ends %q", last)
	}
	on(b, func() { b.action(sdk.ActionEvent{Screen: readID(0), Action: "link:1", Value: srv.URL + "/arch"}) })
	read("the link not read over it", pushed(1))
	read("the link never read", func(m ui.Msg) bool {
		return m.T == ui.MsgUpdate && m.Screen.ID == readID(1) && shown(m, "Semantic nodes")
	})
	on(b, func() { b.popped(readID(1)) })
	on(b, func() { b.popped(readID(0)) })
	b.app.Post(func() { b.app.Toast("mark") })
	read("no mark", func(m ui.Msg) bool { return m.T == ui.MsgToast && m.Text == "mark" })
	var p page
	var over string
	var left int
	on(b, func() { p, over, left = *b.cur, b.over, len(b.reads) })
	if p.id != 1 || !p.live || p.src != article || p.state.Scroll != 900 || over != "" || left != 0 {
		t.Fatalf("after Back the page is %+v (over it %q, %d read), want p1 as it was, 900 px down", p, over, left)
	}

	act(b, "page", "p1", star.ID, nil)
	read("* again did not push a reading screen", pushed(0))
	on(b, func() { b.action(sdk.ActionEvent{Screen: readID(0), Action: "link:1", Value: srv.URL + "/arch"}) })
	read("the link not read over it", pushed(1))
	on(b, func() { b.event(ui.EventOpen, "open:"+srv.URL+"/app") })
	pops := 0
	sent(t, msgs, "the link handed over not shown", func(m ui.Msg) bool {
		if m.T == ui.MsgPop {
			pops++
		}
		return (m.T == ui.MsgPush || m.T == ui.MsgUpdate) && m.Screen != nil && m.Screen.ID == "page" && shows("p2")(*m.Screen)
	})
	if pops != 2 {
		t.Fatalf("%d screens taken away for a link handed over, want the 2 read", pops)
	}
	on(b, func() { b.popped(readID(1)) })
	on(b, func() { b.popped(readID(0)) })

	webEvent(b, ui.WebState{Screen: "page", Node: "p2", URL: srv.URL + "/app", Title: "Web app"})
	pageWith(t, msgs, "the script's page not shown", func(s ui.Screen) bool { return s.Title == "Web app" })
	act(b, "page", "p2", star.ID, nil)
	read("* did not push a reading screen for the script's page", pushed(0))
	got = read("the script's page never read", func(m ui.Msg) bool {
		return m.T == ui.MsgUpdate && m.Screen.ID == readID(0) && m.Screen.Title == "Web app"
	}).Screen
	if n := got.Body[0]; n.Kind != ui.KindText || n.Text != tr.T("No text came back: this page most likely shows it only with its scripts or a sign-in.") {
		t.Fatalf("the script's page read: %+v, want the line saying why it has no text", got.Body)
	}
	for _, n := range got.Body {
		if n.Kind == ui.KindDoc {
			t.Fatalf("the script's page read as a doc: %+v", got.Body)
		}
	}
}
