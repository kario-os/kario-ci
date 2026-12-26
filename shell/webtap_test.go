package shell

import (
	"encoding/json"
	"net"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// webTapArea is the OnePlus 6T's body (1080×2180 at scale 4.5: 484.4
// logical pixels high, less the bars), as tall as its web pages' surfaces
// (1026×1892) show 228 logical pixels wide.
const webTapArea = 2180/4.5 - 64

// webTapRig is a touchRig whose app shows a web page filling the body, as
// the browser does, on a renderer that laid it out as phone-paint does on
// the 6T. The test plays the page's web process: web is its end.
type webTapRig struct {
	*touchRig
	wv  *webView
	web *net.UnixConn
}

func newWebTapRig(t *testing.T, features ...string) *webTapRig {
	t.Helper()
	r := &webTapRig{touchRig: newTouchRig(t, features...)}
	shell, web := webPair(t)
	r.web = web
	page := ui.Screen{ID: "page", Title: "Bing", Actions: []ui.Action{{ID: "find", Label: "Find in page"}},
		Body: []ui.Node{{Kind: ui.KindWeb, ID: "web", Src: "https://www.bing.com/"}}}
	surface := webMemfd(t, webSurfaceBytes(1026, 1892), 1026, 1892, true)
	_ = r.c.onLoop(func() error {
		v := newView(page)
		r.a.stack = append(r.a.stack, v)
		p := &webProc{app: r.a, cmd: &exec.Cmd{}, ctl: shell}
		r.c.webprocs[r.a.M.ID] = p
		key := webKey(r.a, v, &v.S.Body[0])
		r.wv = &webView{proc: p, id: 1, key: key, src: page.Body[0].Src, url: page.Body[0].Src, visible: true, file: surface, frames: 1}
		r.wv.w, r.wv.h, r.wv.scale = 1026, 1892, 4.5
		r.c.webviews[key] = r.wv
		return nil
	})
	r.laidOut(webTapArea, []float64{0}, webTapArea+2)
	r.toWeb()
	return r
}

// toWeb is what the Shell has sent the web process since it was last
// asked, but for showing and hiding the page.
func (r *webTapRig) toWeb() []string {
	r.t.Helper()
	r.idle()
	var got []string
	buf := make([]byte, 1<<16)
	for {
		_ = r.web.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		n, err := r.web.Read(buf)
		if err != nil {
			return got
		}
		if m := string(buf[:n]); !strings.Contains(m, `"t":"show"`) {
			got = append(got, m)
		}
	}
}

func (r *webTapRig) sent(what string, want ...string) {
	r.t.Helper()
	if got := r.toWeb(); !slices.Equal(got, want) {
		r.t.Fatalf("%s: the Shell sent the web process %q, want %q", what, got, want)
	}
}

func (r *webTapRig) page() TouchHit { return r.row(0) }

// A finger's tap on a web page is a tap on the page where it came down, in
// its surface's pixels (report 018 §7.1, OnePlus 6T): across the picture
// as drawn, below the bars, the body scrolled by a drag; with a text field
// of the page's focused too (OK there sends the form). A tap was OK on the
// focus ring of the keys (nav.js), which nothing had put anywhere on a
// page just opened.
func TestWebTapIsATapThere(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebTapRig(t, "touch", "drag")
	r.tap(120.1, 200.1, r.page())
	r.sent("a tap in the middle", `{"t":"tap","view":1,"x":513,"y":715}`)
	r.tap(6.1, 41.1, r.page())
	r.sent("a tap at the page's top left corner", `{"t":"tap","view":1,"x":0,"y":0}`)
	if f := r.focus(); f != "web" {
		t.Fatalf("focus on %q, want the page", f)
	}
	var presses int
	_ = r.c.onLoop(func() error { presses = r.wv.presses; return nil })
	if presses != 2 {
		t.Errorf("the page's presses count %d of the 2 taps (its link offers ask again after them)", presses)
	}

	_ = r.c.onLoop(func() error { r.wv.edit, r.wv.focus = "search", "Search"; return nil })
	r.tap(120.1, 300.1, r.page())
	r.sent("a tap with the page's search field focused", `{"t":"tap","view":1,"x":513,"y":1165}`)

	// The renderer led a drag of the body to the end of its 5 pixels.
	screen := r.screen()
	r.drag("scroll", "start", 1, screen, nil)
	r.drag("scroll", "end", 1, screen, map[string]any{"offset": 5})
	r.tap(120.1, 200.1, r.page())
	r.sent("a tap on the body dragged 5 pixels up", `{"t":"tap","view":1,"x":513,"y":738}`)
	r.tap(120.1, 200.1, r.page())
	r.sent("a tap after it (the key put the body back)", `{"t":"tap","view":1,"x":513,"y":715}`)
}

// Under the on-screen keypad the body is shorter and the page drawn
// smaller, centred across: a tap is where it shows. A tap beside its
// picture, and one before the page sends a frame of its own (the node says
// it is opening) or after its web process ended, only puts the focus on
// it: OK there would press the ring's link or send the form.
func TestWebTapOnlyOnThePicture(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebTapRig(t, "touch")
	r.laidOut(260, []float64{0}, 262)
	r.tap(120.1, 100.1, r.page())
	r.sent("a tap on the page drawn smaller", `{"t":"tap","view":1,"x":513,"y":430}`)
	r.tap(30, 100.1, r.page())
	r.sent("a tap beside the page's picture")
	r.tap(120.1, 302, r.page())
	r.sent("a tap below it")

	r.laidOut(webTapArea, []float64{0}, webTapArea+2)
	_ = r.c.onLoop(func() error { r.wv.crashed = true; return nil })
	r.tap(120.1, 200.1, r.page())
	r.sent("a tap on a page whose web process ended")
	_ = r.c.onLoop(func() error { r.wv.crashed, r.wv.frames = false, 0; return nil })
	r.tap(120.1, 200.1, r.page())
	r.sent("a tap on a page still opening")
	if f := r.focus(); f != "web" {
		t.Fatalf("focus on %q, want the page", f)
	}
}

// A long press and a sideways drag keep their meanings on a web page: the
// long press opens the page's Options menu, the drag is ← or →, moving the
// keys' ring; the page gets no tap (a drag up or down scrolls the page,
// webscroll_test.go). The keys go on as they did: ↑ ↓ move the ring, OK
// presses what it is on.
func TestWebTapNotLongPressOrDrag(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebTapRig(t, "touch")
	r.say("down", 120, 200, &TouchHit{Area: "body", Screen: r.screen(), Node: ip(0), Tile: ip(0)})
	until(t, r.c, "the Options menu", func() bool { return len(r.c.overlays) == 1 })
	r.say("up", 120, 200, nil)
	r.sent("a long press")
	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyEsc)); return nil })
	until(t, r.c, "the menu closed", func() bool { return len(r.c.overlays) == 0 })
	r.drawn()

	r.say("down", 140, 200, &TouchHit{Area: "body", Screen: r.screen(), Node: ip(0), Tile: ip(0)})
	for x := 140.0; x > 60; x -= 10 {
		r.say("move", x, 201, nil)
	}
	r.say("up", 60, 201, nil)
	r.sent("a drag to the left", `{"key":"right","t":"key","view":1}`)

	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyDown)); return nil })
	r.sent("↓", `{"key":"down","t":"key","view":1}`)
	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyEnter)); return nil })
	r.sent("OK", `{"key":"enter","t":"key","view":1}`)
}

// menuEntries is the open menu's entries, each label with its key.
func (r *touchRig) menuEntries() []string {
	var got []string
	_ = r.c.onLoop(func() error {
		if m, ok := overlayOf[*menuOverlay](r.c); ok {
			for _, e := range m.entries {
				got = append(got, e.label+" ["+e.key+"]")
			}
		}
		return nil
	})
	return got
}

// pointRig is a webTapRig whose web process takes a long press's point
// (its ready said so), whose app answers the page's state as the browser
// does: "Open in a new page", on OK held, while the ring is on a link.
func pointRig(t *testing.T) *webTapRig {
	r := newWebTapRig(t, "touch")
	_ = r.c.onLoop(func() error { r.wv.proc.point = true; return nil })
	page := ui.Screen{ID: "page", Title: "Bing", Body: []ui.Node{{Kind: ui.KindWeb, ID: "web", Src: "https://www.bing.com/"}}}
	answer := func(m ui.Msg) {
		var s ui.WebState
		if m.Event != ui.EventWeb || json.Unmarshal([]byte(m.Value), &s) != nil {
			return
		}
		p := page
		if s.Link != "" {
			p.Actions = []ui.Action{{ID: "linkpage", Label: "Open in a new page", Key: ui.KeyLongOK}}
		}
		r.send(ui.Msg{T: ui.MsgUpdate, Screen: &p})
	}
	r.events.Store(&answer)
	return r
}

// longPress is a finger held on the page at x, y until the Shell took it
// as a long press, then lifted.
func (r *webTapRig) longPress(x, y float64) {
	r.t.Helper()
	var n int
	_ = r.c.onLoop(func() error { n = r.wv.points; return nil })
	r.say("down", x, y, &TouchHit{Area: "body", Screen: r.screen(), Node: ip(0), Tile: ip(0)})
	until(r.t, r.c, "the long press", func() bool { return r.wv.points > n })
	r.say("up", x, y, nil)
}

// state is phone-webview's state of the page, the ring on focus (link: its
// address) after point n (0: none).
func (r *webTapRig) state(focus, link string, n int) {
	_ = r.c.onLoop(func() error {
		r.c.webMessage(r.wv.proc, webMsg{T: "state", View: 1, URL: "https://www.bing.com/", Title: "Bing", Focus: focus, Link: link, Pointed: n}, nil)
		return nil
	})
}

// A finger's long press on a web page has phone-webview put the ring on
// what is under it (point, where it came down in the surface's pixels,
// pressing nothing), and Options opens once the page said where the ring
// went and the app answered the link it heard of: on a link the browser's
// "Open in a new page" is in it, its key OK held; on no link it is not,
// though the keys had left the ring on one. Before, Options opened at once,
// for wherever the keys had put the ring.
func TestWebLongPressOptionsForWhatIsThere(t *testing.T) {
	if !alone(t) {
		return
	}
	webPointWait = time.Minute
	r := pointRig(t)
	r.longPress(120.1, 200.1)
	r.sent("a long press", `{"n":1,"t":"point","view":1,"x":513,"y":715}`)
	if r.optionsOpen() {
		t.Fatal("Options open before the page said where its ring went")
	}
	r.state("Images", "https://www.bing.com/images", 1)
	until(t, r.c, "Options", r.options)
	if got := r.menuEntries(); !slices.Contains(got, "Open in a new page ["+keyLabel(ui.KeyLongOK)+"]") {
		t.Fatalf("Options on a link: %q, want Open in a new page (OK held) in it", got)
	}
	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyEsc)); return nil })
	until(t, r.c, "the menu closed", func() bool { return len(r.c.overlays) == 0 })
	r.drawn()

	r.longPress(120.1, 300.1)
	r.sent("a long press on no link", `{"n":2,"t":"point","view":1,"x":513,"y":1165}`)
	r.state("", "", 2)
	until(t, r.c, "Options", r.options)
	for _, e := range r.menuEntries() {
		if strings.HasPrefix(e, "Open in a new page") {
			t.Fatalf("Options on no link has %q", e)
		}
	}
}

// A page that says nothing of a long press (its web process busy, no
// nav.js in it yet) has its Options after webPointWait, as the page is; a
// state that answers no point, or an older one, opens nothing. The keys go
// on as before: OK presses the ring's link.
func TestWebLongPressPageSilent(t *testing.T) {
	if !alone(t) {
		return
	}
	webPointWait = time.Second
	r := pointRig(t)
	r.longPress(120.1, 200.1)
	r.sent("a long press", `{"n":1,"t":"point","view":1,"x":513,"y":715}`)
	r.state("Images", "https://www.bing.com/images", 0)
	if r.optionsOpen() {
		t.Fatal("Options open on a state that answers no point")
	}
	until(t, r.c, "Options after the wait", r.options)
	r.state("News", "https://www.bing.com/news", 1)
	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyEsc)); return nil })
	until(t, r.c, "the menu closed", func() bool { return len(r.c.overlays) == 0 })
	time.Sleep(200 * time.Millisecond)
	if r.optionsOpen() {
		t.Fatal("Options again on the late answer")
	}
	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyEnter)); return nil })
	r.sent("OK", `{"key":"enter","t":"key","view":1}`)
}
