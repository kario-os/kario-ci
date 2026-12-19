package main

import (
	"net/http"
	"net/http/httptest"
	"os"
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

// running runs the browser on a socket the test plays the Shell on (shell);
// msgs gets what it sends but its hello.
func running(t *testing.T) (*browser, *wire.Conn, <-chan ui.Msg) {
	t.Helper()
	i18ntest.SetLang(t, "en")
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	t.Cleanup(func() { shell.Close() })
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	t.Setenv("PHONE_DATA_DIR", t.TempDir())
	app, err := sdk.New()
	if err != nil {
		t.Fatal(err)
	}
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

// until is the first message ok takes, the test failing (why) after 5 s.
func until(t *testing.T, msgs <-chan ui.Msg, why string, ok func(ui.Msg) bool) ui.Msg {
	t.Helper()
	end := time.After(5 * time.Second)
	for {
		select {
		case m := <-msgs:
			if m.Screen != nil {
				for _, n := range m.Screen.Body {
					if n.Kind == ui.KindWeb {
						t.Fatalf("a web node in reading mode: %+v", m.Screen)
					}
				}
			}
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
