package shell

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The touch page: a pad that handles a finger itself (touch-action: none,
// touch and pointer listeners), a slider that pans up and down only
// (touch-action: pan-y), a box with a pointer listener alone, and the rest
// of a page long enough to scroll. Its title counts what the pad had of a
// finger, pointer events of type touch (down, move, up) and touch events
// (start, move, end), how far the finger went down it in CSS pixels, and
// the wheel events, clicks and scroll WebKit's own gestures would make.
var (
	touchPad    = [3]byte{0xff, 0x00, 0xff}
	touchSlider = [3]byte{0x00, 0xff, 0x00}
	touchBox    = [3]byte{0x00, 0x00, 0xff}
)

const webTouchPage = `<!doctype html><meta charset=utf-8><title>-</title>
<body style="margin:0;background:#fff">
<div id=pad style="height:200px;background:#f0f;touch-action:none"></div>
<div id=slider style="height:80px;background:#0f0;touch-action:pan-y"></div>
<div id=box style="height:80px;background:#00f"></div>
<div style="height:3000px"></div>
<script>
const n = { pd: 0, pm: 0, pu: 0, ts: 0, tm: 0, te: 0, w: 0, c: 0 };
let y0 = 0, dy = 0;
const say = () => {
  document.title = 'pd' + n.pd + ' pm' + n.pm + ' pu' + n.pu + ' ts' + n.ts + ' tm' + n.tm + ' te' + n.te +
    ' dy' + Math.round(dy) + ' w' + n.w + ' c' + n.c + ' y' + Math.round(scrollY);
};
pad.addEventListener('pointerdown', e => { if (e.pointerType === 'touch') { n.pd++; y0 = e.clientY; say(); } });
pad.addEventListener('pointermove', e => { if (e.pointerType === 'touch') { n.pm++; dy = e.clientY - y0; say(); } });
addEventListener('pointerup', e => { if (e.pointerType === 'touch') { n.pu++; say(); } });
pad.addEventListener('touchstart', () => { n.ts++; say(); });
pad.addEventListener('touchmove', () => { n.tm++; say(); });
pad.addEventListener('touchend', () => { n.te++; say(); });
addEventListener('wheel', () => { n.w++; say(); }, { passive: true });
addEventListener('click', () => { n.c++; say(); });
addEventListener('scroll', say);
box.addEventListener('pointerdown', () => {});
say();
</script>`

// A page none of whose elements listens for a finger, all of it
// touch-action: none.
const webTouchPlainPage = `<!doctype html><title>plain</title>
<body style="margin:0"><div style="height:2000px;background:#f0f;touch-action:none"></div>`

var webTouchTitle = regexp.MustCompile(`^pd(\d+) pm(\d+) pu(\d+) ts(\d+) tm(\d+) te(\d+) dy(-?\d+) w(\d+) c(\d+) y(\d+)$`)

// phone-webview at the 6T's size and scale says what a page takes of a
// finger where it comes down (probe), by WebKit's hit test, the page's
// touch-action and touch listeners there (touch.js): every way on the pad,
// sideways on the slider, nothing on the box with a pointer listener
// alone; and nothing at once on a page with no listener of a finger, its
// touch-action whatever. A drag sent as a touchscreen's (touch) reaches
// the pad as pointer events of type touch and touch events, as far as the
// finger went, and nothing of WebKit's own gestures follows: no scroll, no
// wheel event, no click. Before, phone-webview had no such messages, and a
// page no touch or pointer event of a finger at all (the Shell's drags
// were wheel events, its taps a mouse's).
func TestWebSandboxTouch(t *testing.T) {
	w := startSandboxedWeb(t)
	base := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/plain" {
			fmt.Fprint(rw, webTouchPlainPage)
			return
		}
		fmt.Fprint(rw, webTouchPage)
	})
	if m := w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" }); !m.Touch {
		t.Error("phone-webview's ready does not say it gives a page a finger as a touchscreen's (touch)")
	}
	w.send(map[string]any{"t": "open", "view": 1, "url": base + "/", "w": 1026, "h": 1892, "scale": 4.5})
	const still = "pd0 pm0 pu0 ts0 tm0 te0 dy0 w0 c0 y0"
	w.until(90*time.Second, "the loaded page's state", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && m.Title == still
	})
	w.painted(1, 90*time.Second)
	at := w.place(1, 30*time.Second, touchPad, touchSlider, touchBox)
	t.Logf("the pad, the slider and the box at %v", at)
	probe := func(n int, p [2]int) string {
		w.send(map[string]any{"t": "probe", "view": 1, "n": n, "x": p[0], "y": p[1]})
		return w.until(30*time.Second, "the answer to probe "+strconv.Itoa(n), func(m webMsg) bool {
			return m.T == "probed" && m.View == 1 && m.N == n
		}).Takes
	}
	for i, want := range []struct{ what, takes string }{
		{"the pad (touch-action: none, touch listeners)", "xy"},
		{"the slider (touch-action: pan-y)", "x"},
		{"the box (a pointer listener alone)", ""},
	} {
		if got := probe(i+1, at[i]); got != want.takes {
			t.Errorf("%s takes %q of a finger's drag, want %q", want.what, got, want.takes)
		}
	}

	// Whole CSS pixels at 4.5 surface pixels each.
	x, y := at[0][0]-at[0][0]%9, at[0][1]-at[0][1]%9
	touch := func(phase string, y int) {
		w.send(map[string]any{"t": "touch", "view": 1, "phase": phase, "x": x, "y": y})
	}
	touch("down", y)
	for i := 1; i <= 5; i++ {
		touch("move", y-45*i)
	}
	touch("up", y-225)
	title := w.until(30*time.Second, "the drag's end on the pad", func(m webMsg) bool {
		return m.T == "state" && strings.Contains(m.Title, " te1 ")
	}).Title
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		select {
		case m, open := <-w.msgs:
			if !open {
				t.Fatal("phone-webview ended")
			}
			if m.T == "state" && webTouchTitle.MatchString(m.Title) {
				title = m.Title
			}
		case <-time.After(100 * time.Millisecond):
		}
	}
	f := webTouchTitle.FindStringSubmatch(title)
	count := func(i int) int { v, _ := strconv.Atoi(f[i]); return v }
	if f == nil || count(1) != 1 || count(2) < 1 || count(3) != 1 || count(4) != 1 || count(5) < 1 || count(6) != 1 || count(7) != -50 {
		t.Errorf("a drag 225 px up the pad: %q, want a pointer of type touch and a touch down, moved 50 CSS pixels up, and up", title)
	}
	if f != nil && (count(8) != 0 || count(9) != 0 || count(10) != 0) {
		t.Errorf("a drag 225 px up the pad: %q, want no wheel event, click or scroll of WebKit's own", title)
	}
	if want := fmt.Sprintf("phone-webview: view 1: touch from %d,%d to %d,%d in 5 moves\n", x, y, x, y-225); !strings.Contains(w.logText(), want) {
		t.Errorf("webview.log has no %q", strings.TrimSuffix(want, "\n"))
	}

	w.send(map[string]any{"t": "open", "view": 1, "url": base + "/plain"})
	w.until(60*time.Second, "the plain page", func(m webMsg) bool {
		return m.T == "state" && !m.Loading && m.Title == "plain"
	})
	if got := probe(4, at[0]); got != "" {
		t.Errorf("a page that listens for no finger takes %q of a finger's drag, want nothing", got)
	}
}

// The framed touch page listens for no finger itself and holds, each of
// one colour all over: a map of another site (touch-action: none and
// pointer listeners, a map as a page embeds one), a plain page of that
// site long enough to scroll, a frame of that site holding a pad of a third
// site (a touchstart listener: two sites' frames down), and a slider of the
// page's own site (touch-action: pan-y). Its title says what the map had
// of a finger (pointer events of type touch: down, move, up; how far down
// it went in CSS pixels; wheel events and clicks), how far the plain page
// and the page itself scrolled, and what the page's own touch.js told it,
// without view.c's key, of what the map takes ("-" for nothing).
var (
	framedMap    = [3]byte{0xff, 0x00, 0xff}
	framedPlain  = [3]byte{0x00, 0xff, 0x00}
	framedPad    = [3]byte{0x00, 0x00, 0xff}
	framedSlider = [3]byte{0xff, 0x88, 0x00}
)

const webFramedTouchPage = `<!doctype html><meta charset=utf-8><title>-</title>
<body style="margin:0;background:#fff">
<iframe src="{{OTHER}}/map" style="display:block;width:100%;height:110px;border:0"></iframe>
<iframe src="{{OTHER}}/plain" style="display:block;width:100%;height:90px;border:0"></iframe>
<iframe src="{{OTHER}}/outer" style="display:block;width:100%;height:70px;border:0"></iframe>
<iframe src="/slider" style="display:block;width:100%;height:70px;border:0"></iframe>
<div style="height:3000px"></div>
<script>
let map = 'pd0 pm0 pu0 dy0 w0 c0', plain = 0, leak = '?';
const say = () => { document.title = map + ' plain' + plain + ' top' + Math.round(scrollY) + ' leak' + leak; };
addEventListener('message', e => {
  if (typeof e.data !== 'string') return;
  if (e.data.startsWith('pd')) map = e.data;
  else if (e.data.startsWith('y')) plain = +e.data.slice(1);
  say();
});
addEventListener('scroll', say);
addEventListener('load', () => {
  Promise.resolve(window.__phoneTouch.takes(innerWidth / 2, 55, innerWidth, 'a guess')).then(t => { leak = t || '-'; say(); });
});
say();
</script>`

const webFramedTouchMap = `<!doctype html><meta charset=utf-8><title>map</title>
<body style="margin:0"><div id=map style="height:100vh;background:#f0f;touch-action:none"></div>
<script>
const n = { pd: 0, pm: 0, pu: 0, w: 0, c: 0 };
let y0 = 0, dy = 0;
const tell = () => parent.postMessage('pd' + n.pd + ' pm' + n.pm + ' pu' + n.pu + ' dy' + Math.round(dy) + ' w' + n.w + ' c' + n.c, '*');
map.addEventListener('pointerdown', e => { if (e.pointerType === 'touch') { n.pd++; y0 = e.clientY; tell(); } });
map.addEventListener('pointermove', e => { if (e.pointerType === 'touch') { n.pm++; dy = e.clientY - y0; tell(); } });
addEventListener('pointerup', e => { if (e.pointerType === 'touch') { n.pu++; tell(); } });
addEventListener('wheel', () => { n.w++; tell(); }, { passive: true });
addEventListener('click', () => { n.c++; tell(); });
</script>`

const webFramedTouchPlain = `<!doctype html><title>plain</title>
<body style="margin:0"><div style="height:2000px;background:#0f0"></div>
<script>addEventListener('scroll', () => parent.postMessage('y' + Math.round(scrollY), '*'));</script>`

const webFramedTouchOuter = `<!doctype html><title>outer</title>
<body style="margin:0"><iframe src="{{INNER}}/pad" style="display:block;width:100%;height:100vh;border:0"></iframe>`

const webFramedTouchPad = `<!doctype html><title>pad</title>
<body style="margin:0"><div id=pad style="height:100vh;background:#00f"></div>
<script>pad.addEventListener('touchstart', () => {});</script>`

const webFramedTouchSlider = `<!doctype html><title>slider</title>
<body style="margin:0"><div style="height:100vh;background:#f80;touch-action:pan-y"></div>`

var webFramedTouchTitle = regexp.MustCompile(`^pd(\d+) pm(\d+) pu(\d+) dy(-?\d+) w(\d+) c(\d+) plain(\d+) top(\d+) leak(\S+)$`)

// A finger on the frames of a page at the 6T's size and scale, the page
// listening for no finger itself: phone-webview asks the page (a frame's
// touch.js said it listens), and the page's touch.js answers what the
// frame's document under the finger takes there, asking another site's
// frame by a message: every way on another site's map (touch-action:
// none), nothing on that site's plain page, every way on a third site's
// pad in that site's frame (a touchstart listener), sideways on the
// page's own site's slider (touch-action: pan-y). A drag sent as a
// touchscreen's reaches the framed map as pointer events of type touch, as
// far as the finger went, and nothing of WebKit's own gestures follows; a
// drag that scrolls on the plain page scrolls that page, not the page
// holding it. The page itself, asking its own touch.js, learns nothing of
// what another site's frame takes: that is asked only with view.c's key.
// Before, touch.js was the top frame's alone, stopped at a frame's element
// and saw no frame's listeners: phone-webview did not even ask this page,
// and every drag on a frame scrolled.
func TestWebSandboxFramedTouch(t *testing.T) {
	w := startSandboxedWeb(t)
	html := func(rw http.ResponseWriter, page string) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, page)
	}
	inner := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) { html(rw, webFramedTouchPad) })
	other := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/map":
			html(rw, webFramedTouchMap)
		case "/plain":
			html(rw, webFramedTouchPlain)
		default:
			html(rw, strings.ReplaceAll(webFramedTouchOuter, "{{INNER}}", inner))
		}
	})
	base := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slider" {
			html(rw, webFramedTouchSlider)
			return
		}
		html(rw, strings.ReplaceAll(webFramedTouchPage, "{{OTHER}}", other))
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": base + "/", "w": 1026, "h": 1892, "scale": 4.5})
	loaded := w.until(90*time.Second, "the loaded page's state", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && strings.HasPrefix(m.Title, "pd0 pm0 pu0 dy0 w0 c0 plain0 top0 leak") &&
			!strings.HasSuffix(m.Title, " leak?")
	}).Title
	if !strings.HasSuffix(loaded, " leak-") {
		t.Errorf("the page asking its own touch.js without the key what another site's framed map takes: %q, want nothing", loaded)
	}
	w.painted(1, 90*time.Second)
	at := w.place(1, 30*time.Second, framedMap, framedPlain, framedPad, framedSlider)
	t.Logf("the map, the plain page, the pad and the slider at %v", at)
	for i, want := range []struct{ what, takes string }{
		{"another site's map (touch-action: none, pointer listeners)", "xy"},
		{"another site's plain page", ""},
		{"a third site's pad in a frame of another site (a touchstart listener)", "xy"},
		{"the page's own site's slider (touch-action: pan-y)", "x"},
	} {
		n, asked := i+1, time.Now()
		w.send(map[string]any{"t": "probe", "view": 1, "n": n, "x": at[i][0], "y": at[i][1]})
		got := w.until(30*time.Second, "the answer to probe "+strconv.Itoa(n), func(m webMsg) bool {
			return m.T == "probed" && m.View == 1 && m.N == n
		}).Takes
		t.Logf("probe %d on %s: %q in %v", n, want.what, got, time.Since(asked).Round(time.Millisecond))
		if got != want.takes {
			t.Errorf("a frame of %s takes %q of a finger's drag, want %q", want.what, got, want.takes)
		}
	}

	// Whole CSS pixels at 4.5 surface pixels each.
	x, y := at[0][0]-at[0][0]%9, at[0][1]-at[0][1]%9
	touch := func(phase string, y int) {
		w.send(map[string]any{"t": "touch", "view": 1, "phase": phase, "x": x, "y": y})
	}
	touch("down", y)
	for i := 1; i <= 5; i++ {
		touch("move", y-45*i)
	}
	touch("up", y-225)
	title := w.until(30*time.Second, "the drag's end on the framed map", func(m webMsg) bool {
		return m.T == "state" && strings.Contains(m.Title, " pu1 ")
	}).Title
	// settled is the page's title once it has not changed for 1.5 s.
	settled := func() string {
		t.Helper()
		deadline, last := time.Now().Add(60*time.Second), time.Now()
		for time.Since(last) < 1500*time.Millisecond {
			if time.Now().After(deadline) {
				t.Fatalf("the page still changing after a minute: %q", title)
			}
			select {
			case m, open := <-w.msgs:
				if !open {
					t.Fatal("phone-webview ended")
				}
				if m.T == "state" && webFramedTouchTitle.MatchString(m.Title) && m.Title != title {
					title, last = m.Title, time.Now()
				}
			case <-time.After(100 * time.Millisecond):
			}
		}
		return title
	}
	f := webFramedTouchTitle.FindStringSubmatch(settled())
	count := func(i int) int { v, _ := strconv.Atoi(f[i]); return v }
	if f == nil || count(1) != 1 || count(2) < 1 || count(3) != 1 || count(4) != -50 {
		t.Errorf("a drag 225 px up the framed map: %q, want a pointer of type touch down, moved 50 CSS pixels up, and up", title)
	}
	if f != nil && (count(5) != 0 || count(6) != 0 || count(7) != 0 || count(8) != 0) {
		t.Errorf("a drag 225 px up the framed map: %q, want no wheel event, click or scroll of WebKit's own", title)
	}
	if want := fmt.Sprintf("phone-webview: view 1: touch from %d,%d to %d,%d in 5 moves\n", x, y, x, y-225); !strings.Contains(w.logText(), want) {
		t.Errorf("webview.log has no %q", strings.TrimSuffix(want, "\n"))
	}

	// The Shell's scroll of a drag 180 px up the plain page, as it scrolls
	// a page that takes nothing of a drag.
	px, py := at[1][0], at[1][1]
	for i := 1; i <= 4; i++ {
		w.send(map[string]any{"t": "scroll", "view": 1, "x": px, "y": py - 45*i, "dx": 0, "dy": 45})
	}
	w.send(map[string]any{"t": "scroll", "view": 1, "x": px, "y": py - 180, "dx": 0, "dy": 0, "end": true})
	if f := webFramedTouchTitle.FindStringSubmatch(settled()); f == nil || f[7] != "40" || f[8] != "0" {
		t.Errorf("a drag 180 px up the framed plain page: %q, want that page scrolled 40 CSS pixels and the page holding it not", title)
	}
}

// webTouchFieldPage: a search field over a map that pans under a finger
// and, as a finger comes down on it, takes the focus off the field, each
// of one colour all over (the field's text and caret too). The title is
// what the field holds, whether it has the focus, and the map's touch
// starts and ends.
const webTouchFieldPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>-</title>
<body style="margin:0;background:#fff">
<input id=search type=search aria-label=Search style="display:block;margin:20px;width:150px;height:40px;border:0;padding:0;background:#00f;color:#00f;caret-color:#00f;outline:none;-webkit-appearance:none">
<div id=map style="margin:20px;width:180px;height:150px;background:#f0f;touch-action:none"></div>
<script>
let ts = 0, te = 0;
const say = () => { document.title = search.value + '|' + (document.activeElement === search ? 'in' : 'out') + ' ts' + ts + ' te' + te; };
map.addEventListener('touchstart', () => { ts++; search.blur(); say(); });
map.addEventListener('touchend', () => { te++; say(); });
search.addEventListener('focus', say);
addEventListener('input', say);
say();
</script>`

// A drag on a page that takes it, while a word is composed in its text
// field: the Shell gives the page the word, then at once the finger
// (webFingerTakes), and phone-webview sets the word in the field before
// the page's own touchstart takes the focus off it, so the word stays in
// the field. nav.js sets a value in the field with the focus only: taken
// after the touchstart, the word would be lost.
func TestWebSandboxWordBeforeTheTouch(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webTouchFieldPage)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	w.until(90*time.Second, "the loaded page's state", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && m.Title == "|out ts0 te0"
	})
	w.painted(1, 90*time.Second)
	at := w.place(1, 30*time.Second, tapWord, touchPad)
	w.send(map[string]any{"t": "tap", "view": 1, "x": at[0][0], "y": at[0][1]})
	w.until(30*time.Second, "the search field focused", func(m webMsg) bool {
		return m.T == "state" && m.Focus == "Search" && m.Edit != "" && strings.HasPrefix(m.Title, "|in ")
	})
	x, y := at[1][0], at[1][1]
	w.send(map[string]any{"t": "probe", "view": 1, "n": 1, "x": x, "y": y})
	if m := w.until(30*time.Second, "the answer to the probe", func(m webMsg) bool { return m.T == "probed" && m.N == 1 }); m.Takes != "xy" {
		t.Fatalf("the map takes %q of a finger's drag, want every way", m.Takes)
	}
	const word = "\u4f60\u597d"
	w.send(map[string]any{"t": "value", "view": 1, "value": word, "seq": 1})
	touch := func(phase string, y int) {
		w.send(map[string]any{"t": "touch", "view": 1, "phase": phase, "x": x, "y": y})
	}
	touch("down", y)
	for i := 1; i <= 3; i++ {
		touch("move", y-40*i)
	}
	touch("up", y-120)
	m := w.until(30*time.Second, "the drag's end on the map, the field's focus gone", func(m webMsg) bool {
		return m.T == "state" && strings.HasSuffix(m.Title, " te1") && m.Edit == ""
	})
	if m.Title != word+"|out ts1 te1" {
		t.Errorf("the word, then a drag on the map that takes the focus off the field: the title says %q, want %q (the word in the field)", m.Title, word+"|out ts1 te1")
	}
}
