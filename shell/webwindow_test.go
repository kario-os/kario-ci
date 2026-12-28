package shell

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// A web node with Windows (a browser's page, 14 §5) has its page's new
// windows: phone-webview is told so for the node's view as the node says
// (windows), and a new window it says (window) is the host app's "web"
// event's Window, with the page's state, one an OK or a tap at most. A
// node without it is not told, so phone-webview opens them in the page as
// before, and one said for it anyway is dropped, as is one to an address
// that is not the web's. Before, every page's new windows opened in the
// page.
func TestWebWindowsToTheApp(t *testing.T) {
	c := &Core{log: log.New(io.Discard, "", 0), ev: make(chan func(), 16), webprocs: map[string]*webProc{}, webviews: map[string]*webView{}}
	a := webPage(c, "https://a.example/")
	shell, web := webPair(t)
	p := &webProc{app: a, cmd: &exec.Cmd{}, ctl: shell}
	c.webprocs[a.M.ID] = p
	page := a.top()
	n := &page.S.Body[0]
	key := webKey(a, page, n)
	c.webviews[key] = &webView{proc: p, id: 1, key: key, src: n.Src, url: "https://a.example/", title: "A", visible: true}
	frame := func(what string, windows bool, want ...string) {
		t.Helper()
		n.Windows = windows
		c.wantWeb = map[string]webWant{key: {a, n.Src}}
		c.reconcileWeb()
		if got := webWindowsSent(web); !slices.Equal(got, want) {
			t.Fatalf("%s: sent %q, want %q", what, got, want)
		}
	}
	window := func(uri string) {
		c.webMessage(p, webMsg{T: "window", View: 1, URI: uri}, nil)
	}
	press := func() { c.webNodeKey(a, page, n, Key{Name: KeyEnter}) }
	events := func(what string, want ...ui.WebState) {
		t.Helper()
		got, err := webEvents(a)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: web events %+v, want %+v", what, got, want)
		}
	}

	frame("a node without Windows", false)
	frame("the node with Windows", true, "windows 1 true")
	frame("the node with Windows again", true)
	window("https://b.example/")
	events("a new window before any OK")
	press()
	window("https://b.example/")
	events("a new window the OK opened", ui.WebState{Screen: "page", Node: "web", URL: "https://a.example/", Title: "A", Window: "https://b.example/"})
	window("https://c.example/")
	events("a second new window of the same OK")
	press()
	window("javascript:alert(1)")
	events("a new window to an address that is not the web's")
	frame("the node without Windows again", false, "windows 1 false")
	press()
	window("https://d.example/")
	events("a new window of a node without Windows")
}

// A window.open's window, in a view told opener (every node with Windows),
// is phone-webview's view, related to the page's and already loading: the
// Shell holds it with what phone-webview says of it, and gives it to the
// app's next new web node at its address instead of opening the address
// anew: the view is shown, told the panel and the node's windows, and has
// the surface and the last state said. A node at another address opens
// anew; a window the Shell refuses, one no node takes within
// webOpenedWait and one made at another size than the node's are closed.
// Before, every window opened anew, so its page had no opener.
func TestWebWindowWithItsOpener(t *testing.T) {
	wait := webOpenedWait
	webOpenedWait = 50 * time.Millisecond
	t.Cleanup(func() { webOpenedWait = wait })
	c := &Core{log: log.New(io.Discard, "", 0), ev: make(chan func(), 16), webprocs: map[string]*webProc{}, webviews: map[string]*webView{}}
	c.webNextID = 1
	a := webPage(c, "https://a.example/")
	shell, web := webPair(t)
	p := &webProc{app: a, cmd: &exec.Cmd{}, ctl: shell}
	c.webprocs[a.M.ID] = p
	page := a.top()
	page.S.Body[0].Windows = true
	key := func(id string) string { return webKey(a, page, &ui.Node{ID: id}) }
	w, h, scale := c.webSize()
	opener := &webView{proc: p, id: 1, key: key("web"), src: "https://a.example/", url: "https://a.example/", title: "A",
		w: w, h: h, scale: scale, visible: true}
	c.webviews[opener.key] = opener
	frame := func(what string, want ...string) {
		t.Helper()
		c.wantWeb = map[string]webWant{}
		for i := range page.S.Body {
			n := &page.S.Body[i]
			c.wantWeb[webKey(a, page, n)] = webWant{a, n.Src}
		}
		c.reconcileWeb()
		if got := webSentAll(web); !slices.Equal(got, want) {
			t.Fatalf("%s: sent %q, want %q", what, got, want)
		}
	}
	node := func(id, src string) {
		page.S.Body = append(page.S.Body, ui.Node{Kind: ui.KindWeb, ID: id, Src: src, Windows: true})
	}
	press := func() {
		c.webNodeKey(a, page, &page.S.Body[0], Key{Name: KeyEnter})
		webSentAll(web)
	}
	said := func(m webMsg, f *os.File) { c.webMessage(p, m, f) }

	frame("the node with Windows", "windows 1 on=true opener=true")
	press()
	said(webMsg{T: "window", View: 1, URI: "https://b.example/", Opened: -1}, nil)
	surface := webMemfd(t, webSurfaceBytes(w, h), uint32(w), uint32(h), true)
	said(webMsg{T: "surface", View: -1, W: w, H: h}, surface)
	said(webMsg{T: "state", View: -1, URL: "https://b.example/", Title: "Loading", Loading: true}, nil)
	said(webMsg{T: "state", View: -1, URL: "https://b.example/", Title: "B"}, nil)
	if got, err := webEvents(a); err != nil || len(got) != 1 || got[0].Node != "web" || got[0].Window != "https://b.example/" {
		t.Fatalf("the window to the app: web events %+v (%v), want the opener's with Window", got, err)
	}
	node("web2", "https://b.example/")
	frame("the app's new node at the window's address", "panel -1", "show -1 visible=true", "windows -1 on=true opener=true")
	got := c.webviews[key("web2")]
	if got == nil || got.id != -1 || got.file != surface || got.url != "https://b.example/" || got.title != "B" || got.loading {
		t.Fatalf("the new node's view: %+v, want the window's view -1 with its surface and last state", got)
	}
	if ev, err := webEvents(a); err != nil || len(ev) != 1 || ev[0].Node != "web2" || ev[0].Title != "B" {
		t.Fatalf("the new node's web events %+v (%v), want its page's state", ev, err)
	}

	press()
	said(webMsg{T: "window", View: 1, URI: "https://c.example/", Opened: -2}, nil)
	node("web3", "https://d.example/")
	frame("a new node at another address", "open 2 url=https://d.example/", "windows 2 on=true opener=true")
	for end := time.Now().Add(5 * time.Second); len(p.opened) > 0 && time.Now().Before(end); {
		select {
		case f := <-c.ev:
			f()
		case <-time.After(10 * time.Millisecond):
		}
	}
	if got := webSentAll(web); !slices.Equal(got, []string{"close -2"}) {
		t.Fatalf("a window no node took in %v: sent %q, want it closed", webOpenedWait, got)
	}

	said(webMsg{T: "window", View: 1, URI: "https://e.example/", Opened: -3}, nil)
	if got := webSentAll(web); !slices.Equal(got, []string{"close -3"}) {
		t.Fatalf("a window with no press: sent %q, want it closed", got)
	}

	press()
	opener.w--
	said(webMsg{T: "window", View: 1, URI: "https://f.example/", Opened: -4}, nil)
	node("web4", "https://f.example/")
	frame("a new node of another size than the window's", "close -4", "open 3 url=https://f.example/", "windows 3 on=true opener=true")
	if len(p.opened) != 0 {
		t.Fatalf("windows still held: %d", len(p.opened))
	}
}

// A held window with no web address of its own (window.open() or to
// about:blank, which its opener writes into, a blob's) is the app's at a
// window address of the Shell's, kario-window: and its number, and the
// app's next new node at it takes the window as it takes an http one:
// shown, with its last state, nothing opened anew. One the Shell does not
// hold for the app (no press; phone-webview's without a view of its own)
// is not opened, nor one to data:, which WebKit leaves empty. A node at a
// data: or blob: address, or at a window address no window holds, opens a
// blank page, never that address. Before, every such window was closed and
// the app never heard of it.
func TestWebBlankWindowWithItsOpener(t *testing.T) {
	c := &Core{log: log.New(io.Discard, "", 0), ev: make(chan func(), 16), webprocs: map[string]*webProc{}, webviews: map[string]*webView{}}
	c.webNextID = 1
	a := webPage(c, "https://a.example/")
	shell, web := webPair(t)
	p := &webProc{app: a, cmd: &exec.Cmd{}, ctl: shell}
	c.webprocs[a.M.ID] = p
	page := a.top()
	page.S.Body[0].Windows = true
	key := func(id string) string { return webKey(a, page, &ui.Node{ID: id}) }
	w, h, scale := c.webSize()
	opener := &webView{proc: p, id: 1, key: key("web"), src: "https://a.example/", url: "https://a.example/shop", title: "Shop",
		w: w, h: h, scale: scale, visible: true}
	c.webviews[opener.key] = opener
	frame := func(what string, want ...string) {
		t.Helper()
		c.wantWeb = map[string]webWant{}
		for i := range page.S.Body {
			n := &page.S.Body[i]
			c.wantWeb[webKey(a, page, n)] = webWant{a, n.Src}
		}
		c.reconcileWeb()
		if got := webSentAll(web); !slices.Equal(got, want) {
			t.Fatalf("%s: sent %q, want %q", what, got, want)
		}
	}
	node := func(id, src string) {
		page.S.Body = append(page.S.Body, ui.Node{Kind: ui.KindWeb, ID: id, Src: src, Windows: true})
	}
	press := func() {
		c.webNodeKey(a, page, &page.S.Body[0], Key{Name: KeyEnter})
		webSentAll(web)
	}
	window := func(what, uri string, opened int, want string, sent ...string) {
		t.Helper()
		webEvents(a)
		c.webMessage(p, webMsg{T: "window", View: 1, URI: uri, Opened: opened}, nil)
		got, err := webEvents(a)
		if err != nil {
			t.Fatal(err)
		}
		if want == "" && len(got) > 0 || want != "" && (len(got) != 1 || got[0].Node != "web" || got[0].URL != opener.url || got[0].Window != want) {
			t.Fatalf("%s: web events %+v, want the opener's with Window %q", what, got, want)
		}
		if s := webSentAll(web); !slices.Equal(s, sent) {
			t.Fatalf("%s: sent %q, want %q", what, s, sent)
		}
	}

	frame("the node with Windows", "windows 1 on=true opener=true")
	for i, uri := range []string{"", "about:blank", "blob:https://a.example/0b6c4d"} {
		id, at, n := -1-i, "kario-window:"+strconv.Itoa(i+1), fmt.Sprint("w", i)
		press()
		window(fmt.Sprintf("a window to %q", uri), uri, id, at)
		c.webMessage(p, webMsg{T: "state", View: id, URL: firstNonEmpty(uri, "about:blank"), Title: "Receipt"}, nil)
		node(n, at)
		frame(fmt.Sprintf("the app's new node at %s", at), fmt.Sprintf("panel %d", id), fmt.Sprintf("show %d visible=true", id),
			fmt.Sprintf("windows %d on=true opener=true", id))
		if wv := c.webviews[key(n)]; wv == nil || wv.id != id || wv.src != at || wv.title != "Receipt" {
			t.Fatalf("the node at %s: view %+v, want the window's view %d with its last state", at, wv, id)
		}
	}
	window("a blank window with no press", "about:blank", -4, "", "close -4")
	press()
	window("a blank window phone-webview made no view of", "about:blank", 0, "")
	press()
	window("a window to data:, which WebKit leaves empty", "data:text/html,<h1>Receipt</h1>", -5, "", "close -5")
	press()
	window("a window to javascript:", "javascript:alert(1)", -6, "", "close -6")
	if len(p.opened) != 0 {
		t.Fatalf("windows still held: %d", len(p.opened))
	}

	node("x1", "kario-window:9")
	frame("a node at a window address no window holds", "open 2 url=about:blank", "windows 2 on=true opener=true")
	node("x2", "data:text/html,<h1>Phish</h1>")
	frame("a node at a data: address", "open 3 url=about:blank", "windows 3 on=true opener=true")
	node("x3", "BLOB:https://a.example/0b6c4d")
	frame("a node at a blob: address", "open 4 url=about:blank", "windows 4 on=true opener=true")
	page.S.Body[len(page.S.Body)-3].Src = "https://a.example/next"
	frame("the first of them sent to a web address", "open 2 url=https://a.example/next")
	page.S.Body[len(page.S.Body)-3].Src = "blob:https://a.example/0b6c4d"
	frame("sent on to a blob: address", "open 2 url=about:blank")
}

// A window's page that closes itself (window.close(): phone-webview's
// window-close, said of the views it made for window.open alone) is its
// node's "web" event with Closed and the page's state, for the app to
// close the page; the Shell closes nothing itself. One said of a view the
// Shell opened (a page no script opened) is no event. A held window that
// closed itself before a node took it says so once one does. Before, no
// app heard of it, and a sign-in window that closed itself stayed open.
func TestWebWindowClosesItself(t *testing.T) {
	c := &Core{log: log.New(io.Discard, "", 0), ev: make(chan func(), 16), webprocs: map[string]*webProc{}, webviews: map[string]*webView{}}
	c.webNextID = 1
	a := webPage(c, "https://a.example/")
	shell, web := webPair(t)
	p := &webProc{app: a, cmd: &exec.Cmd{}, ctl: shell}
	c.webprocs[a.M.ID] = p
	page := a.top()
	page.S.Body[0].Windows = true
	w, h, scale := c.webSize()
	opener := &webView{proc: p, id: 1, key: webKey(a, page, &page.S.Body[0]), src: "https://a.example/", url: "https://a.example/",
		title: "A", w: w, h: h, scale: scale, visible: true}
	c.webviews[opener.key] = opener
	frame := func() {
		c.wantWeb = map[string]webWant{}
		for i := range page.S.Body {
			n := &page.S.Body[i]
			c.wantWeb[webKey(a, page, n)] = webWant{a, n.Src}
		}
		c.reconcileWeb()
		webSentAll(web)
	}
	window := func(uri string, opened int, node string) {
		c.webNodeKey(a, page, &page.S.Body[0], Key{Name: KeyEnter})
		webSentAll(web)
		c.webMessage(p, webMsg{T: "window", View: 1, URI: uri, Opened: opened}, nil)
		c.webMessage(p, webMsg{T: "state", View: opened, URL: uri, Title: "Signed in"}, nil)
		page.S.Body = append(page.S.Body, ui.Node{Kind: ui.KindWeb, ID: node, Src: uri, Windows: true})
	}
	closed := func(what string, view int, want ...ui.WebState) {
		t.Helper()
		webEvents(a)
		c.webMessage(p, webMsg{T: "window-close", View: view}, nil)
		got, err := webEvents(a)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: web events %+v, want %+v", what, got, want)
		}
		if sent := webSentAll(web); len(sent) > 0 {
			t.Fatalf("%s: the Shell sent %q, want the app to close the page", what, sent)
		}
	}

	frame()
	window("https://b.example/", -1, "web2")
	frame()
	if wv := c.webviews[webKey(a, page, &page.S.Body[1])]; wv == nil || wv.id != -1 {
		t.Fatalf("the new node's view: %+v, want the window's", wv)
	}
	closed("the window's page closed itself", -1,
		ui.WebState{Screen: "page", Node: "web2", URL: "https://b.example/", Title: "Signed in", Closed: true})
	closed("the page no script opened closed itself", 1)

	window("https://c.example/", -2, "web3")
	closed("a held window closed itself", -2)
	frame()
	got, err := webEvents(a)
	if err != nil || len(got) == 0 || got[len(got)-1] != (ui.WebState{Screen: "page", Node: "web3", URL: "https://c.example/", Title: "Signed in", Closed: true}) {
		t.Fatalf("the node that took a window that had closed itself: web events %+v (%v), want the last with Closed", got, err)
	}
}

// webSentAll is what the Shell sent the web process until it sent nothing
// for 100 ms, in order of its text: each message's kind and view, with its
// visible, on, opener and url ("windows 1 on=true opener=true").
func webSentAll(web *net.UnixConn) []string {
	var got []string
	buf := make([]byte, 1<<16)
	defer web.SetReadDeadline(time.Time{})
	for {
		_ = web.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		n, err := web.Read(buf)
		if err != nil {
			slices.Sort(got)
			return got
		}
		var m map[string]any
		if json.Unmarshal(buf[:n], &m) != nil {
			continue
		}
		s := fmt.Sprint(m["t"], " ", m["view"])
		for _, k := range []string{"visible", "on", "opener", "url"} {
			if v, ok := m[k]; ok {
				s += fmt.Sprint(" ", k, "=", v)
			}
		}
		got = append(got, s)
	}
}

// webWindowsSent is what the Shell sent the web process of its windows
// messages until it sent nothing for 100 ms, each with its view and on
// ("windows 1 true").
func webWindowsSent(web *net.UnixConn) []string {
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
		if json.Unmarshal(buf[:n], &m) == nil && m["t"] == "windows" {
			got = append(got, fmt.Sprint("windows ", m["view"], " ", m["on"]))
		}
	}
}
