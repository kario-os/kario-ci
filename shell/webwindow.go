package shell

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/ui"
)

// A page's new windows (a link to one, window.open) open in the page
// itself unless its web node says Windows (14 §5): phone-webview is told so
// for the node's view (windows {on}) and then, instead of opening one the
// user's OK or tap opened to a web address, says it (window {uri}), and the
// host app opens it in a new page of its own (a browser) from the "web"
// event's Window.
//
// A window.open's window keeps its opener: phone-webview, told opener too,
// makes the window a view of its own related to the page's (window's
// opened), which WebKit loads, hidden; the Shell holds it (openedWindow)
// and gives it to the app's next new web node at its address instead of
// opening the address anew, so the page in it has window.opener and the
// two pages may post messages to each other. Its page's window.close()
// (phone-webview's window-close, said of no other view) is the node's
// "web" event's Closed: a browser closes the page (webWindowClosed).
// A held window with no web address of its own (webBlank: one the page
// writes into, a blob's) is given the app at webWindowScheme's, which
// only that window shows: no node loads a data: or blob: page, nor one of
// those addresses no window holds (webTopOpen).

// webWindowScheme starts the address the app opens a held window of no web
// address of its own at: the window's number follows.
const webWindowScheme = "kario-window:"

// webOpenedWait is how long a held window waits for the app's new web node
// at its address before the Shell closes it.
var webOpenedWait = 10 * time.Second

// webOpenedMost is the most messages of a held window the Shell keeps, a
// state or a frame in place of the one before: past it the window is
// closed.
const webOpenedMost = 64

// openedWindow is a window held for the app: phone-webview's view id (below
// 0, the Shell's own being above), related to the page that opened it and
// made at its size (w, h, scale), loading uri; said, what phone-webview
// said of it so far, with the descriptors those messages carried.
type openedWindow struct {
	id    int
	uri   string
	w, h  int
	scale float64
	said  []webSaid
}

type webSaid struct {
	m    webMsg
	file *os.File
}

// webWindows tells phone-webview whether a opens the new windows of wv's
// page itself, as its web node now says, if that changed.
func (c *Core) webWindows(wv *webView, a *App) {
	on := webNodeWindows(a, wv.key)
	if wv.windows == on {
		return
	}
	wv.windows = on
	wv.send(map[string]any{"t": "windows", "on": on, "opener": on})
}

// webNodeWindows: a's web node key says Windows.
func webNodeWindows(a *App, key string) bool {
	for _, v := range a.stack {
		for i := range v.S.Body {
			if n := &v.S.Body[i]; n.Kind == ui.KindWeb && webKey(a, v, n) == key {
				return n.Windows
			}
		}
	}
	return false
}

// webWebAddress: uri is an http or https address.
func webWebAddress(uri string) bool {
	return strings.HasPrefix(uri, "http://") || strings.HasPrefix(uri, "https://")
}

// webBlank: a window to uri has no address of its own away from the page
// that opened it: window.open() or to about:blank, which that page writes
// into, or a blob: address.
func webBlank(uri string) bool {
	u := strings.ToLower(uri)
	if rest, ok := strings.CutPrefix(u, "about:blank"); ok {
		return rest == "" || rest[0] == '#' || rest[0] == '?'
	}
	return u == "" || strings.HasPrefix(u, "blob:")
}

// webTopOpen is what a web node at src no held window took opens: a data:
// or blob: page shows only in a window its page opened, and a window's
// address of the Shell's is none for WebKit, so a blank page in their
// place.
func (c *Core) webTopOpen(key, src string) string {
	u := strings.ToLower(src)
	if !strings.HasPrefix(u, "data:") && !strings.HasPrefix(u, "blob:") && !strings.HasPrefix(u, webWindowScheme) {
		return src
	}
	c.log.Printf("web view %s: no page opens at %.80s here but a window held for it: a blank page in its place", key, src)
	return "about:blank"
}

// webWindow: the page in wv opened a new window to uri, phone-webview's
// view opened if it made one (openedWindow). The host app opens it if its
// node says Windows, one an OK, a tap or a form sent at most: a page whose
// one press opened several gets the first. A held window of no address of
// its own is the app's at webWindowScheme's.
func (c *Core) webWindow(wv *webView, uri string, opened int) {
	held := opened < 0
	if !wv.windows || wv.presses <= wv.windowPresses || !webWebAddress(uri) && !(held && webBlank(uri)) {
		c.log.Printf("web view %s: a new window of the page not opened: %.80s", wv.key, uri)
		if held {
			wv.proc.send(map[string]any{"t": "close", "view": opened})
		}
		return
	}
	wv.windowPresses = wv.presses
	window := uri
	if !webWebAddress(uri) {
		window = webWindowScheme + strconv.Itoa(-opened)
	}
	c.log.Printf("web view %s: a new window of the page, for the app to open: %.80s", wv.key, window)
	if held {
		p, o := wv.proc, &openedWindow{id: opened, uri: window, w: wv.w, h: wv.h, scale: wv.scale}
		p.opened = append(p.opened, o)
		time.AfterFunc(webOpenedWait, func() {
			c.Post(func() { c.webOpenedClose(p, o, "no new page took it") })
		})
	}
	c.webEvent(wv.proc.app, wv.key, ui.WebState{URL: wv.url, Title: wv.title, Loading: wv.loading, CanBack: wv.canBack,
		CanForward: wv.canForward, Zoom: wv.zoom, Error: wv.err, Link: wv.link, Window: window})
}

// webWindowClosed: the page in wv closed itself. Only a window's may, a
// view phone-webview made (below 0): the host app decides, told by the
// node's "web" event's Closed. A held window's comes once a node takes it
// (webHeld, webOpenedView).
func (c *Core) webWindowClosed(wv *webView) {
	if wv.id >= 0 {
		c.log.Printf("web view %s: its page said it closed itself, though no page opened it: not closed", wv.key)
		return
	}
	c.log.Printf("web view %s: the window's page closed itself, for the app to close", wv.key)
	c.webEvent(wv.proc.app, wv.key, ui.WebState{URL: wv.url, Title: wv.title, Loading: wv.loading, CanBack: wv.canBack,
		CanForward: wv.canForward, Zoom: wv.zoom, Error: wv.err, Link: wv.link, Scroll: wv.scroll, Closed: true})
}

// webHeld keeps m, a message of a view no node has, if it is a held
// window's: true then.
func (c *Core) webHeld(p *webProc, m webMsg, file *os.File) bool {
	i := slices.IndexFunc(p.opened, func(o *openedWindow) bool { return o.id == m.View })
	if i < 0 {
		return false
	}
	o := p.opened[i]
	if m.T == "state" || m.T == "frame" {
		o.said = slices.DeleteFunc(o.said, func(s webSaid) bool { return s.m.T == m.T })
	}
	o.said = append(o.said, webSaid{m, file})
	if len(o.said) > webOpenedMost {
		c.webOpenedClose(p, o, "it said too much before a page took it")
	}
	return true
}

// webOpenedView is the view of the web node key at src, whose page the
// Shell opens there (open, webOOMOpen's), if p holds a window at src: the
// window, shown from now on, with what phone-webview said of it so far. A
// window made at another size than the node's is closed. nil: the Shell
// opens the page anew.
func (c *Core) webOpenedView(p *webProc, key, open, src string) *webView {
	i := slices.IndexFunc(p.opened, func(o *openedWindow) bool { return o.uri == src })
	if i < 0 || open != src {
		return nil
	}
	o := p.opened[i]
	wv := &webView{proc: p, id: o.id, key: key, src: src, loading: true}
	wv.w, wv.h, wv.scale = c.webSize()
	if wv.w != o.w || wv.h != o.h || wv.scale != o.scale {
		c.webOpenedClose(p, o, "the new page is of another size")
		return nil
	}
	p.opened = slices.Delete(p.opened, i, i+1)
	c.webviews[key] = wv
	c.restWeb(p, false)
	wv.hz, wv.presented, wv.handover = c.webPanel()
	wv.send(map[string]any{"t": "panel", "hz": wv.hz, "presented": wv.presented, "handover": wv.handover})
	c.log.Printf("web view %s: the new window %d of a page, already loading: %s", key, o.id, src)
	c.webAsk(wv)
	for _, s := range o.said {
		c.webMessage(p, s.m, s.file)
	}
	return wv
}

// webOpenedClose closes a window p holds, if it still does.
func (c *Core) webOpenedClose(p *webProc, o *openedWindow, why string) {
	i := slices.Index(p.opened, o)
	if i < 0 {
		return
	}
	p.opened = slices.Delete(p.opened, i, i+1)
	for _, s := range o.said {
		if s.file != nil {
			s.file.Close()
		}
	}
	p.send(map[string]any{"t": "close", "view": o.id})
	c.log.Printf("web process for %s: the new window %d closed (%s): %.80s", p.app.M.ID, o.id, why, o.uri)
}
