package shell

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// webPointFrame, a page for a frame, is a link {{NAME}} 30 pixels high in
// {{COLOUR}} over 20 pixels of nothing. It tells the top page ready once
// it loaded, and that its link was followed once that page loaded.
const webPointFrame = `<!doctype html><meta charset=utf-8><title>{{NAME}}</title>
<body style="margin:0;font:16px sans-serif">
<a href="next" style="display:block;height:30px;background:{{COLOUR}};color:{{COLOUR}}">{{NAME}}</a>
<script>
const said = location.pathname.endsWith('/next') ? '{{NAME}} followed' : 'ready';
addEventListener('load', () => setTimeout(() => top.postMessage('Point: ' + said, '*'), 0));
</script>`

// webPointPage has a link of its own over three frames, {{NEAR}} of its
// own site, {{FAR}} of another and {{OUTER}} of a third holding a fourth's,
// each 50 pixels high. Its title says ready once the three links in them
// loaded, and which link was followed after.
const webPointPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Framed points</title>
<body style="margin:0;font:16px sans-serif">
<a href="next" style="display:block;height:40px;background:#f0f;color:#f0f">Next</a>
<iframe src="{{NEAR}}" style="display:block;width:100%;height:50px;border:0"></iframe>
<iframe src="{{FAR}}" style="display:block;width:100%;height:50px;border:0"></iframe>
<iframe src="{{OUTER}}" style="display:block;width:100%;height:50px;border:0"></iframe>
<div style="height:40px;background:#0ff"></div>
<script>
let ready = 0;
addEventListener('message', e => {
  if (typeof e.data !== 'string' || !e.data.startsWith('Point: ')) return;
  const s = e.data.slice(7);
  if (s !== 'ready') document.title = 'Framed points: ' + s;
  else if (++ready === 3) document.title = 'Framed points: ready';
});
</script>`

// A finger's long press on a link in a frame puts the ring on that link,
// as on one of the page's own: in a frame of the page's site, of another
// site, and of a third site inside another's, without following it. The
// state answering the point names the link and its address (the browser's
// "Open in a new page" on the 6T), as every state does while the ring is
// on a link in a frame (the browser's Options and OK held on a keypad): ↓
// from the pointed link goes on into the next frame's link, ↑ back; the
// page hidden (another of the browser's pages shown) and shown again has
// the ring still there, and OK follows the link in its frame. A long press
// on nothing in a frame takes the ring off, and one on the page's link
// after the frames names that link alone. Before, a long press on a frame
// put the ring on nothing, no state named a frame's link, and the page
// hidden took the ring off the frame's stop for good.
func TestWebSandboxPointedFramedLinks(t *testing.T) {
	w := startSandboxedWeb(t)
	frame := func(name, colour string) http.HandlerFunc {
		page := strings.NewReplacer("{{NAME}}", name, "{{COLOUR}}", colour).Replace(webPointFrame)
		return func(rw http.ResponseWriter, r *http.Request) {
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(rw, page)
		}
	}
	far := servePlainPages(t, frame("Far", "#0f0"))
	inner := servePlainPages(t, frame("Inner", "#f80"))
	outer := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.NewReplacer("{{INNER}}", inner+"/", "{{HEIGHT}}", "50px").Replace(webOuterFrame))
	})
	near := frame("Near", "#ff0")
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/near/") {
			near(rw, r)
			return
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/next" {
			fmt.Fprint(rw, `<!doctype html><title>Next</title><p><a href="/">Home</a>`)
			return
		}
		fmt.Fprint(rw, strings.NewReplacer("{{NEAR}}", "/near/", "{{FAR}}", far+"/", "{{OUTER}}", outer+"/").Replace(webPointPage))
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(w.open(1, url+"/"))
	state := webPageState(t, w)
	state("the page and the links in its frames loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Framed points: ready" })
	w.painted(1, 90*time.Second)
	at := w.place(1, 30*time.Second, [3]byte{0xff, 0x00, 0xff}, [3]byte{0xff, 0xff, 0x00}, [3]byte{0x00, 0xff, 0x00}, [3]byte{0xff, 0x88, 0x00})
	point := func(n int, p [2]int) webMsg {
		t.Helper()
		w.send(map[string]any{"t": "point", "view": 1, "x": p[0], "y": p[1], "n": n})
		var got webMsg
		state(fmt.Sprintf("the state answering point %d", n), func(m webMsg) bool {
			if m.Title != "Framed points: ready" {
				t.Fatalf("a long press pressed something: title %q", m.Title)
			}
			got = m
			return m.Pointed == n
		})
		return got
	}
	for i, c := range []struct {
		what        string
		at          [2]int
		focus, link string
	}{
		{"a link in a frame of the page's site", at[1], "Near", url + "/near/next"},
		{"a link in another site's frame", at[2], "Far", far + "/next"},
		{"a link in a third site's frame in another site's", at[3], "Inner", inner + "/next"},
		{"nothing in another site's frame, under its link", [2]int{at[2][0], at[2][1] + 50}, "", ""},
		{"the page's own link, after the frames", at[0], "Next", url + "/next"},
		{"the link in another site's frame again", at[2], "Far", far + "/next"},
	} {
		if m := point(i+1, c.at); m.Focus != c.focus || m.Link != c.link {
			t.Fatalf("a long press on %s: focus %q, link %q; want %q, %q", c.what, m.Focus, m.Link, c.focus, c.link)
		}
	}
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	var on webMsg
	key("down")
	state("↓ from the pointed link to the link in the frames under it", func(m webMsg) bool { on = m; return m.Focus == "Inner" })
	if on.Link != inner+"/next" {
		t.Fatalf("the ring on the link two frames down: link %q, want %q", on.Link, inner+"/next")
	}
	key("up")
	state("↑ back to the pointed link", func(m webMsg) bool { on = m; return m.Focus == "Far" })
	if on.Link != far+"/next" {
		t.Fatalf("the ring back on the link in another site's frame: link %q, want %q", on.Link, far+"/next")
	}
	w.send(map[string]any{"t": "show", "view": 1, "visible": false})
	state("the frame's stop no longer the focus, the page hidden", func(m webMsg) bool { return m.Focus != "Far" })
	w.send(map[string]any{"t": "show", "view": 1, "visible": true})
	state("the ring still on the link in another site's frame, the page shown again", func(m webMsg) bool { on = m; return m.Focus == "Far" })
	if on.Link != far+"/next" {
		t.Fatalf("the page shown again: link %q, want %q", on.Link, far+"/next")
	}
	key("enter")
	state("OK followed the link in another site's frame", func(m webMsg) bool { return m.Title == "Framed points: Far followed" })
}

// webTurnedFrame, a page for a frame 160 pixels wide and 140 high, has a
// button at its top left, a pad that keeps a finger's drags (touch-action
// none, a pointer listener) at its top right and a link at its bottom
// right, each of one colour all over. It tells the top page ready once it
// loaded, its button pressed, and its link followed.
const webTurnedFrame = `<!doctype html><meta charset=utf-8><title>Turned</title>
<body style="margin:0;font:12px sans-serif">
<button style="position:absolute;left:0;top:0;width:70px;height:60px;border:0;padding:0;-webkit-appearance:none;background:#f00;color:#f00">Turned button</button>
<div style="position:absolute;left:90px;top:0;width:70px;height:60px;background:#0f0;touch-action:none"></div>
<a href="next" style="position:absolute;left:90px;top:80px;width:70px;height:60px;background:#00f;color:#00f">Turned link</a>
<script>
const tell = s => top.postMessage('Turn: ' + s, '*');
document.querySelector('button').addEventListener('click', () => tell('Turned button pressed'));
document.querySelector('div').addEventListener('pointerdown', () => {});
const said = location.pathname.endsWith('/next') ? 'Turned link followed' : 'ready';
addEventListener('load', () => setTimeout(() => tell(said), 0));
</script>`

// webScaledFrame, for a frame 200 pixels wide and 160 high, has a button
// at its top left and a link at its bottom right, as webTurnedFrame.
const webScaledFrame = `<!doctype html><meta charset=utf-8><title>Scaled</title>
<body style="margin:0;font:12px sans-serif">
<button style="position:absolute;left:0;top:0;width:120px;height:60px;border:0;padding:0;-webkit-appearance:none;background:#f0f;color:#f0f">Scaled button</button>
<a href="next" style="position:absolute;left:80px;top:100px;width:120px;height:60px;background:#0ff;color:#0ff">Scaled link</a>
<script>
const tell = s => top.postMessage('Turn: ' + s, '*');
document.querySelector('button').addEventListener('click', () => tell('Scaled button pressed'));
const said = location.pathname.endsWith('/next') ? 'Scaled link followed' : 'ready';
addEventListener('load', () => setTimeout(() => tell(said), 0));
</script>`

// webInnerFrame, for a frame 180 pixels wide and 100 high, has a link at
// its top left; webMiddleFrame holds it as {{INNER}}, turned upside down.
const webInnerFrame = `<!doctype html><meta charset=utf-8><title>Inner</title>
<body style="margin:0;font:12px sans-serif">
<a href="next" style="position:absolute;left:0;top:0;width:80px;height:50px;background:#ff0;color:#ff0">Inner link</a>
<script>
const said = location.pathname.endsWith('/next') ? 'Inner link followed' : 'ready';
addEventListener('load', () => setTimeout(() => top.postMessage('Turn: ' + said, '*'), 0));
</script>`

const webMiddleFrame = `<!doctype html><meta charset=utf-8><title>Middle</title>
<body style="margin:0">
<iframe src="{{INNER}}" style="display:block;width:180px;height:100px;margin:10px;border:0;transform:rotate(180deg)"></iframe>`

// webTurnedPage holds {{FAR}}, another site's webTurnedFrame, turned a
// quarter clockwise; webScaledFrame of its own site at half its size; and
// webMiddleFrame of its own site, skewed, holding the other site's
// webInnerFrame. Its title says ready once the three loaded, and what was
// pressed or followed after.
const webTurnedPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Turned frames</title>
<body style="margin:0">
<iframe src="{{FAR}}/turned/" style="display:block;margin:20px 0 0 40px;width:160px;height:140px;border:0;transform:rotate(90deg)"></iframe>
<iframe src="/scaled/" style="display:block;margin-top:30px;width:200px;height:160px;border:0;transform:scale(.5)"></iframe>
<iframe src="/middle/" style="display:block;margin-top:10px;width:200px;height:120px;border:0;transform:skewX(-20deg)"></iframe>
<script>
let ready = 0;
addEventListener('message', e => {
  if (typeof e.data !== 'string' || !e.data.startsWith('Turn: ')) return;
  const s = e.data.slice(6);
  if (s !== 'ready') document.title = 'Turned frames: ' + s;
  else if (++ready === 3) document.title = 'Turned frames: ready';
});
</script>`

// A finger on a frame the page draws turned, scaled, skewed or upside down
// lands on what shows under it in the frame: the frame's place under the
// finger goes through the transforms of the frame and of what holds it, as
// WebKit draws it. A long press on a link there puts the ring on that link and
// names it with its address (the browser's "Open in a new page"), one on
// a button names the button, and neither presses anything; a tap on a
// button presses it; the pad that keeps a finger's drags is asked as such.
// The same goes for another site's frame in a frame of the page's own
// site, where nav.js gives the long press to the inner frame itself (the
// frame between has no key). Before, the place in a turned frame was
// worked out from its box and size alone, so a long press on its button
// or link put the ring on nothing and the pad was not asked, and a long
// press on another site's frame inside a frame of the page's site went
// nowhere.
func TestWebSandboxTurnedFrames(t *testing.T) {
	w := startSandboxedWeb(t)
	far := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		if strings.HasPrefix(r.URL.Path, "/inner/") {
			fmt.Fprint(rw, webInnerFrame)
			return
		}
		fmt.Fprint(rw, webTurnedFrame)
	})
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch {
		case strings.HasPrefix(r.URL.Path, "/scaled/"):
			fmt.Fprint(rw, webScaledFrame)
		case strings.HasPrefix(r.URL.Path, "/middle/"):
			fmt.Fprint(rw, strings.ReplaceAll(webMiddleFrame, "{{INNER}}", far+"/inner/"))
		default:
			fmt.Fprint(rw, strings.ReplaceAll(webTurnedPage, "{{FAR}}", far))
		}
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	open := w.open(1, url+"/")
	open["h"] = 1024
	w.send(open)
	state := webPageState(t, w)
	state("the page and its frames loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Turned frames: ready" })
	w.painted(1, 90*time.Second)
	at := w.place(1, 30*time.Second, [3]byte{0xff, 0x00, 0x00}, [3]byte{0x00, 0xff, 0x00}, [3]byte{0x00, 0x00, 0xff},
		[3]byte{0xff, 0x00, 0xff}, [3]byte{0x00, 0xff, 0xff}, [3]byte{0xff, 0xff, 0x00})
	t.Logf("turned button, pad and link, scaled button and link, inner link at %v", at)

	w.send(map[string]any{"t": "probe", "view": 1, "n": 1, "x": at[1][0], "y": at[1][1]})
	if m := w.until(30*time.Second, "the answer to the probe on the pad", func(m webMsg) bool {
		return m.T == "probed" && m.View == 1 && m.N == 1
	}); m.Takes != "xy" {
		t.Errorf("the pad in the turned frame takes %q of a drag, want xy", m.Takes)
	}

	point := func(n int, p [2]int) webMsg {
		t.Helper()
		w.send(map[string]any{"t": "point", "view": 1, "x": p[0], "y": p[1], "n": n})
		var got webMsg
		state(fmt.Sprintf("the state answering point %d", n), func(m webMsg) bool {
			if m.Title != "Turned frames: ready" {
				t.Fatalf("a long press pressed something: title %q", m.Title)
			}
			got = m
			return m.Pointed == n
		})
		return got
	}
	for i, c := range []struct {
		what        string
		at          [2]int
		focus, link string
	}{
		{"the link in another site's frame turned a quarter", at[2], "Turned link", far + "/turned/next"},
		{"the button in that frame", at[0], "Turned button", ""},
		{"the link in the frame of the page's site at half its size", at[4], "Scaled link", url + "/scaled/next"},
		{"the button in that frame", at[3], "Scaled button", ""},
		{"the link in another site's frame upside down in a skewed frame of the page's site", at[5], "Inner link", far + "/inner/next"},
	} {
		if m := point(i+1, c.at); m.Focus != c.focus || m.Link != c.link {
			t.Errorf("a long press on %s: focus %q, link %q; want %q, %q", c.what, m.Focus, m.Link, c.focus, c.link)
		}
	}

	for _, c := range []struct {
		what string
		at   [2]int
		said string
	}{
		{"the button in the frame turned a quarter", at[0], "Turned button pressed"},
		{"the button in the frame at half its size", at[3], "Scaled button pressed"},
	} {
		time.Sleep(200 * time.Millisecond)
		w.send(map[string]any{"t": "tap", "view": 1, "x": c.at[0], "y": c.at[1]})
		state("a tap on "+c.what+" pressed it", func(m webMsg) bool { return m.Title == "Turned frames: "+c.said })
	}
}
