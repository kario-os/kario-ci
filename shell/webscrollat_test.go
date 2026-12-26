package shell

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// How far down the page is scrolled (phone-webview's state's "scroll", as
// nav.js says once the page rests) is the app's web event's Scroll, told
// when only it changes: a browser opens the page there again once it let
// it go (14 §5).
func TestWebStateScroll(t *testing.T) {
	c := loopCore(t, t.TempDir())
	if err := c.onLoop(func() error {
		a := webPage(c, "https://a.example/")
		p := &webProc{app: a}
		key := a.M.ID + "/page/web"
		c.webviews[key] = &webView{proc: p, id: 1, key: key, src: "https://a.example/", loading: true}
		defer delete(c.webviews, key)
		for _, raw := range []string{
			`{"t":"state","view":1,"url":"https://a.example/","title":"A"}`,
			`{"t":"state","view":1,"url":"https://a.example/","title":"A","scroll":1200}`,
			`{"t":"state","view":1,"url":"https://a.example/","title":"A","scroll":1200,"focus":"More"}`,
			`{"t":"state","view":1,"url":"https://a.example/","title":"A","focus":"More"}`,
		} {
			var m webMsg
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				return err
			}
			c.webMessage(p, m, nil)
		}
		ev, err := webEvents(a)
		if err != nil {
			return err
		}
		if len(ev) != 3 || ev[0].Scroll != 0 || ev[1].Scroll != 1200 || ev[2].Scroll != 0 {
			return fmt.Errorf("web events %+v, want the scrolls 0, 1200 and 0", ev)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A web node's Scroll (22 §4.6.1) goes with the open of its page, a new
// view's or one whose Src changed, for phone-webview to scroll the page
// there once loaded; a Scroll that changes alone sends nothing, and at the
// top none is said.
func TestWebOpenScroll(t *testing.T) {
	c := &Core{log: log.New(io.Discard, "", 0), ev: make(chan func(), 16), webprocs: map[string]*webProc{}, webviews: map[string]*webView{}}
	a := webPage(c, "https://a.example/")
	shell, web := webPair(t)
	p := &webProc{app: a, cmd: &exec.Cmd{}, ctl: shell}
	c.webprocs[a.M.ID] = p
	page := a.top()
	key := webKey(a, page, &ui.Node{ID: "web"})
	frame := func(what, src string, scroll int, want ...string) {
		t.Helper()
		page.S.Body = []ui.Node{{Kind: ui.KindWeb, ID: "web", Src: src, Scroll: scroll}}
		c.wantWeb = map[string]webWant{key: {a, src}}
		c.reconcileWeb()
		if got := webOpened(web); !slices.Equal(got, want) {
			t.Fatalf("%s: opened %q, want %q", what, got, want)
		}
	}
	frame("a new view", "https://a.example/long", 1200, "https://a.example/long 1200")
	frame("the Scroll alone changed", "https://a.example/long", 1500)
	frame("the Src changed", "https://b.example/", 300, "https://b.example/ 300")
	frame("the Src changed, at the top", "https://c.example/", 0, "https://c.example/ <nil>")
}

// webOpened are the pages the Shell opened in the web process until it sent
// nothing for 100 ms, each as its address and where it scrolls to ("<nil>"
// for none said).
func webOpened(web *net.UnixConn) []string {
	var got []string
	buf := make([]byte, 1<<16)
	defer web.SetReadDeadline(time.Time{})
	for {
		_ = web.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		n, err := web.Read(buf)
		if err != nil {
			return got
		}
		var m map[string]any
		if json.Unmarshal(buf[:n], &m) == nil && m["t"] == "open" {
			got = append(got, fmt.Sprint(m["url"], " ", m["scroll"]))
		}
	}
}
