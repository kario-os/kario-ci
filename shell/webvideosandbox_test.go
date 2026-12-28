package shell

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/web/videopages"
)

// The player page: a player of one colour all over that shows its own bar
// of controls at a touch on it and takes the touch for that (prevents its
// default), as bilibili's mobile player does (its video's ontouchstart),
// and a button under it that listens for a finger without taking it. Its
// title counts what each had of a tap: touch starts and ends, clicks, the
// type of the player's last pointer, and whether the bar shows.
var (
	playerPad   = [3]byte{0xff, 0x00, 0xff}
	playerPlain = [3]byte{0x00, 0xff, 0x00}
)

const webTapPlayerPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>-</title>
<body style="margin:0;background:#fff">
<div id=player style="height:200px;background:#f0f"><div id=bar hidden style="height:40px;background:#000"></div></div>
<button id=plain style="display:block;width:100%;height:120px;margin-top:20px;border:0;background:#0f0;color:#0f0">Plain</button>
<script>
const n = { ts: 0, te: 0, c: 0, p: '-', bts: 0, bte: 0, bc: 0 };
const say = () => {
  document.title = 'player ts' + n.ts + ' te' + n.te + ' c' + n.c + ' p' + n.p + ' bar' + (bar.hidden ? 0 : 1) +
    ' plain ts' + n.bts + ' te' + n.bte + ' c' + n.bc;
};
player.ontouchstart = e => { n.ts++; bar.hidden = !bar.hidden; e.preventDefault(); say(); };
player.addEventListener('touchend', () => { n.te++; say(); });
player.addEventListener('pointerdown', e => { n.p = e.pointerType; say(); });
player.addEventListener('click', () => { n.c++; say(); });
plain.addEventListener('touchstart', () => { n.bts++; say(); }, { passive: true });
plain.addEventListener('touchend', () => { n.bte++; say(); });
plain.addEventListener('click', () => { n.bc++; say(); });
say();
</script>`

// titleSettles waits for the page's title to be want and gives the last
// state of the 700 ms after it, failing if the title changes in them (a
// click coming late).
func titleSettles(t *testing.T, w *sandboxedWeb, what, want string) webMsg {
	t.Helper()
	var last webMsg
	deadline := time.After(30 * time.Second)
	for last.Title != want {
		select {
		case m, open := <-w.msgs:
			if !open {
				t.Fatalf("phone-webview ended while waiting for %s", what)
			}
			if m.T == "state" {
				last = m
			}
		case <-deadline:
			t.Fatalf("%s: the title says %q, want %q", what, last.Title, want)
		}
	}
	quiet := time.After(700 * time.Millisecond)
	for {
		select {
		case m, open := <-w.msgs:
			if !open {
				t.Fatal("phone-webview ended")
			}
			if m.T != "state" {
				continue
			}
			if m.Title != want {
				t.Fatalf("%s: the title went on to %q after %q", what, m.Title, want)
			}
			last = m
		case <-quiet:
			return last
		}
	}
}

// A tap on a page at the reference phones' size is a touchscreen's, as a
// phone's browser has it: the page has its touch events (a touchstart and
// a touchend, a pointer of type touch), and WebKit clicks where it came
// down unless the page took the touch. A player that shows its controls
// at a touch alone and takes it (bilibili's mobile page) shows them, and
// nothing is clicked; the tap after hides them, and no click of WebKit's
// own gesture of the first comes with it. A button that listens for a
// finger without taking it has the touch, then the click, and the ring.
// Before, a tap was a mouse's click alone, and the player's controls never
// showed (the owner's report on image 019, 2026-12-23).
func TestWebSandboxTapIsATouch(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webTapPlayerPage)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(w.open(1, url+"/"))
	w.until(90*time.Second, "the loaded page's state", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && m.Title == "player ts0 te0 c0 p- bar0 plain ts0 te0 c0"
	})
	w.painted(1, 90*time.Second)
	at := w.place(1, 30*time.Second, playerPad, playerPlain)
	t.Logf("the player and the button at %v", at)
	tap := func(p [2]int) { w.send(map[string]any{"t": "tap", "view": 1, "x": p[0], "y": p[1]}) }

	tap(at[0])
	titleSettles(t, w, "a tap on the player", "player ts1 te1 c0 ptouch bar1 plain ts0 te0 c0")
	tap(at[1])
	if m := titleSettles(t, w, "a tap on the button", "player ts1 te1 c0 ptouch bar1 plain ts1 te1 c1"); m.Focus != "Plain" {
		t.Errorf("a tap on the button: the ring is on %q, want the button", m.Focus)
	}
	tap(at[0])
	titleSettles(t, w, "a second tap on the player", "player ts2 te2 c0 ptouch bar0 plain ts1 te1 c1")
	if want := fmt.Sprintf("phone-webview: view 1: tap at %d,%d\n", at[1][0], at[1][1]); !strings.Contains(w.logText(), want) {
		t.Errorf("webview.log has no %q", strings.TrimSuffix(want, "\n"))
	}
	if n := strings.Count(w.logText(), "phone-webview: view 1: the tap came down on "); n != 3 {
		t.Errorf("webview.log says what %d taps came down on, want 3", n)
	}
}

// The video page: a player as bilibili's mobile page has it, a video with
// no control of its own and the page's bar over it, shown at a touch on
// the video alone. The video is an MSE stream of two seconds of H.264
// (the DASH page's clip) that says it lasts two minutes, no end of stream
// said, so that it can be sought anywhere in them. The title says whether
// it plays, where it is to a tenth of a second, whether it is shown full
// screen and the touches it had; "no MSE" or "error <what>" where it
// cannot play. In a frame it tells the page above its title ("video ...").
const webVideoKeysPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>loading</title>
<body style="margin:0;background:#fff">
<div style="position:relative;width:100%;aspect-ratio:16/9;background:#000">
<video playsinline style="position:absolute;inset:0;width:100%;height:100%"></video>
<div id=bar hidden style="position:absolute;left:0;right:0;bottom:0;height:24px;background:#f0f"></div></div>
<p>Text under the player
<script>
const v = document.querySelector('video'), type = 'video/mp4; codecs="avc1.64001e"';
let said = 'loading', ts = 0;
v.addEventListener('touchstart', () => { ts++; bar.hidden = false; });
setInterval(() => {
  document.title = said !== 'ready' ? said : (v.paused ? 'paused' : 'playing') + ' t' + v.currentTime.toFixed(1) +
    (document.fullscreenElement === v ? ' full' : '') + ' ts' + ts;
  if (parent !== window) parent.postMessage('video ' + document.title, '*');
}, 100);
(async () => {
  if (!window.MediaSource || !MediaSource.isTypeSupported(type)) { said = 'no MSE'; return; }
  const ms = new MediaSource();
  v.src = URL.createObjectURL(ms);
  await new Promise(open => ms.addEventListener('sourceopen', open, { once: true }));
  const sb = ms.addSourceBuffer(type);
  sb.appendBuffer(await (await fetch('/clip/dash-1.mp4')).arrayBuffer());
  await new Promise(done => sb.addEventListener('updateend', done, { once: true }));
  ms.duration = 120;
  said = 'ready';
})().catch(e => { said = 'error ' + e; });
</script>`

var webVideoTitle = regexp.MustCompile(`^(paused|playing) t(\d+\.\d)( full)? ts(\d+)$`)

// videoPageSays waits for the next state ok says and gives it, failing at
// once where the page cannot play, and says the last states it saw if none
// comes.
func videoPageSays(t *testing.T, w *sandboxedWeb, what string, ok func(webMsg) bool) webMsg {
	t.Helper()
	var last []string
	deadline := time.After(60 * time.Second)
	for {
		select {
		case m, open := <-w.msgs:
			if !open {
				t.Fatalf("phone-webview ended while waiting for %s", what)
			}
			if m.T != "state" {
				continue
			}
			if m.Error != "" || m.Title == "no MSE" || strings.HasPrefix(m.Title, "error ") {
				t.Fatalf("%s: title %q, error %q; webview.log:\n%s", what, m.Title, m.Error, gstLines(w))
			}
			if ok(m) {
				return m
			}
			s := fmt.Sprintf("title %q, focus %q, full screen %v", m.Title, m.Focus, m.Fullscreen)
			if len(last) == 0 || last[len(last)-1] != s {
				last = append(last[max(0, len(last)-7):], s)
			}
		case <-deadline:
			t.Fatalf("no %s in 60s; the last states, the latest last:\n%s", what, strings.Join(last, "\n"))
		}
	}
}

// webVideoAt is where the video page's video is, in seconds, by m's title;
// -1 for a title that is not the video's.
func webVideoAt(m webMsg) float64 {
	f := webVideoTitle.FindStringSubmatch(m.Title)
	if f == nil {
		return -1
	}
	s, _ := strconv.ParseFloat(f[2], 64)
	return s
}

// videoSought waits for ← or → to have sought the video page's paused
// video to want and for phone-webview to have said that seek, of the
// video's two minutes (seek, the Shell's notice), failing at a seek said
// to anywhere else.
func videoSought(t *testing.T, w *sandboxedWeb, what string, want float64) {
	t.Helper()
	near := func(s float64) bool { return s > want-0.15 && s < want+0.15 }
	var said, there bool
	var last webMsg
	deadline := time.After(60 * time.Second)
	for !said || !there {
		select {
		case m, open := <-w.msgs:
			if !open {
				t.Fatalf("phone-webview ended while waiting for %s", what)
			}
			switch m.T {
			case "seek":
				if !near(m.At) || m.Length != 120 {
					t.Fatalf("%s: phone-webview said a seek to %.3f s of %.3f, want %.1f of 120", what, m.At, m.Length, want)
				}
				said = true
			case "state":
				last = m
				there = there || strings.HasPrefix(m.Title, "paused ") && near(webVideoAt(m))
			}
		case <-deadline:
			t.Fatalf("%s: in 60s, a seek said %v, the video there %v (title %q, focus %q)", what, said, there, last.Title, last.Focus)
		}
	}
}

// videoPressed waits for OK to have played the video page's video (paused
// false) or paused it, its state as ok wants, and for phone-webview to have
// said so, of the video's two minutes (played, the Shell's notice), failing
// at one said otherwise; it gives that state and what phone-webview said.
func videoPressed(t *testing.T, w *sandboxedWeb, what string, paused bool, ok func(webMsg) bool) (state, said webMsg) {
	t.Helper()
	var last webMsg
	deadline := time.After(60 * time.Second)
	for said.T == "" || state.T == "" {
		select {
		case m, open := <-w.msgs:
			if !open {
				t.Fatalf("phone-webview ended while waiting for %s", what)
			}
			switch {
			case m.T == "played":
				if m.Paused != paused || m.Length != 120 || !(m.At >= 0 && m.At <= 120) {
					t.Fatalf("%s: phone-webview said played at %.3f s of %.3f, paused %v; want paused %v, of 120", what, m.At, m.Length, m.Paused, paused)
				}
				said = m
			case m.T == "state" && state.T == "":
				if last = m; ok(m) {
					state = m
				}
			}
		case <-deadline:
			t.Fatalf("%s: in 60s, played said %v, the video so %v (title %q, focus %q)", what, said.T != "", state.T != "", last.Title, last.Focus)
		}
	}
	return state, said
}

// The keys play the video of a page whose player has no control a key
// reaches, its controls shown at a touch alone (bilibili's mobile page),
// in the 6T's sandbox with the image's GStreamer plugins: ↓ brings the
// ring to the video, which says what it is doing and where of how long;
// OK plays it and OK pauses it, phone-webview saying each and where for
// the Shell's notice (before, it said neither); → and ← go 10 s on and
// back, from where a seek still going is, and no further back than its
// start, phone-webview saying each for the Shell's notice; the host
// app's full screen key (control fullscreen) shows it alone, where the
// keys still play it, and Back ends that, the page staying. A tap on the
// video is a touch, which shows the page's controls. On a page without a
// video the full screen key says so (no-video). Before, a video was no
// stop of the ring's, the page's own play() was the only way to it, and
// WPE refused every full screen a page asked for.
func TestWebSandboxVideoKeys(t *testing.T) {
	webSandboxDir(t)
	clips := videopages.Handler()
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/clip/") {
			clips.ServeHTTP(rw, r)
			return
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/text" {
			fmt.Fprint(rw, `<!doctype html><meta charset=utf-8><title>text</title><p>No video here, a <a href="/">link</a>.`)
			return
		}
		fmt.Fprint(rw, webVideoKeysPage)
	})
	w := startSandboxedWeb(t, webMP4Env...)
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(w.open(1, url+"/"))
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	state := func(what string, ok func(webMsg) bool) webMsg { t.Helper(); return videoPageSays(t, w, what, ok) }

	state("the video ready", func(m webMsg) bool { return !m.Loading && m.Title == "paused t0.0 ts0" })
	w.painted(1, 60*time.Second)
	key("down")
	state("the ring on the video", func(m webMsg) bool { return m.Focus == "Video: Paused 0:00 / 2:00" })
	key("enter")
	if _, said := videoPressed(t, w, "OK played it", false, func(m webMsg) bool {
		return strings.HasPrefix(m.Title, "playing ") && webVideoAt(m) >= 0.3 && strings.HasPrefix(m.Focus, "Video: Playing ")
	}); said.At > 0.3 {
		t.Errorf("OK played the video from its start, said at %.3f s", said.At)
	}
	key("enter")
	m, said := videoPressed(t, w, "OK paused it", true, func(m webMsg) bool {
		return strings.HasPrefix(m.Title, "paused ") && strings.HasPrefix(m.Focus, "Video: Paused ")
	})
	from := webVideoAt(m)
	t.Logf("paused at %.1f s: %q", from, m.Focus)
	if said.At < from-0.3 || said.At > from+0.3 {
		t.Errorf("OK paused the video at %.1f s, said at %.3f s", from, said.At)
	}
	for _, s := range []struct {
		key  string
		want float64
	}{{"right", from + 10}, {"right", from + 20}, {"left", from + 10}, {"left", from}, {"left", 0}} {
		key(s.key)
		videoSought(t, w, fmt.Sprintf("%s to %.1f s", s.key, s.want), s.want)
	}

	w.send(map[string]any{"t": "control", "view": 1, "op": "fullscreen"})
	state("the video full screen", func(m webMsg) bool { return m.Fullscreen && m.Title == "paused t0.0 full ts0" })
	if !strings.Contains(w.logText(), "phone-webview: view 1: full screen\n") {
		t.Error("webview.log does not say the view went full screen")
	}
	key("right")
	state("→ full screen", func(m webMsg) bool { return m.Title == "paused t10.0 full ts0" })
	w.send(map[string]any{"t": "back", "view": 1})
	m = state("Back ended the full screen", func(m webMsg) bool { return !m.Fullscreen && m.Title == "paused t10.0 ts0" })
	if m.URL != url+"/" {
		t.Errorf("Back in full screen left the page for %q", m.URL)
	}
	// The video is the top 456×256 of the view.
	w.send(map[string]any{"t": "tap", "view": 1, "x": 228, "y": 100})
	state("a tap on the video showed the page's controls", func(m webMsg) bool { return strings.HasSuffix(m.Title, " ts1") })

	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/text"})
	state("the page without a video", func(m webMsg) bool { return !m.Loading && m.Title == "text" })
	w.send(map[string]any{"t": "control", "view": 1, "op": "fullscreen"})
	w.until(30*time.Second, "the answer that it has no video", func(m webMsg) bool {
		if m.T == "state" && m.Fullscreen {
			t.Fatal("a page without a video went full screen")
		}
		return m.T == "no-video" && m.View == 1
	})
	if n := strings.Count(w.logText(), "the web process ended: "); n != 0 {
		t.Errorf("the web process ended %d times", n)
	}
}

// The framed video page: a link over another site's frame with the video
// page in it ({{FRAME}}), which may show it full screen, as a page embeds
// a video site's player; its title is the video page's.
const webVideoFramePage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>loading</title>
<body style="margin:0;background:#fff">
<p style="margin:8px"><a href="#above">Above</a>
<iframe src="{{FRAME}}" allowfullscreen style="display:block;width:100%;height:170px;border:0"></iframe>
<script>
addEventListener('message', e => { if (typeof e.data === 'string' && e.data.startsWith('video ')) document.title = e.data.slice(6); });
</script>`

// A video in another site's frame (a page's embedded player) has the keys
// the top page's has, by the real keys phone-webview makes for a frame's
// stops: ↓ brings the ring into the frame onto the video, which says what
// it is doing; OK plays it and OK pauses it, → and ← seek it, phone-webview
// saying each for the Shell's notice (before, it said no play or pause of
// a frame's); the host app's full screen key shows
// it alone, with the ring on it and with the ring outside the frame, and
// the keys still seek it there; Back ends that. Before, a frame's video
// was no stop, and the full screen key looked for the top page's videos
// alone and said the page had none.
func TestWebSandboxVideoInFrame(t *testing.T) {
	webSandboxDir(t)
	clips := videopages.Handler()
	far := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/clip/") {
			clips.ServeHTTP(rw, r)
			return
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webVideoKeysPage)
	})
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.ReplaceAll(webVideoFramePage, "{{FRAME}}", far+"/"))
	})
	w := startSandboxedWeb(t, webMP4Env...)
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(w.open(1, url+"/"))
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	state := func(what string, ok func(webMsg) bool) webMsg { t.Helper(); return videoPageSays(t, w, what, ok) }
	full := func() { w.send(map[string]any{"t": "control", "view": 1, "op": "fullscreen"}) }
	ended := func(m webMsg) bool { return !m.Fullscreen && webVideoAt(m) >= 0 && !strings.Contains(m.Title, " full") }

	state("the framed video ready", func(m webMsg) bool { return !m.Loading && m.Title == "paused t0.0 ts0" })
	w.painted(1, 60*time.Second)
	key("down")
	state("the ring on the link", func(m webMsg) bool { return m.Focus == "Above" })
	key("down")
	state("the ring on the frame's video", func(m webMsg) bool { return m.Focus == "Video: Paused 0:00 / 2:00" })
	key("enter")
	if _, said := videoPressed(t, w, "OK played it", false, func(m webMsg) bool {
		return strings.HasPrefix(m.Title, "playing ") && webVideoAt(m) >= 0.3 && strings.HasPrefix(m.Focus, "Video: Playing ")
	}); said.At > 0.3 {
		t.Errorf("OK played the frame's video from its start, said at %.3f s", said.At)
	}
	key("enter")
	m, said := videoPressed(t, w, "OK paused it", true, func(m webMsg) bool {
		return strings.HasPrefix(m.Title, "paused ") && strings.HasPrefix(m.Focus, "Video: Paused ")
	})
	from := webVideoAt(m)
	if said.At < from-0.3 || said.At > from+0.3 {
		t.Errorf("OK paused the frame's video at %.1f s, said at %.3f s", from, said.At)
	}
	key("right")
	videoSought(t, w, fmt.Sprintf("→ to %.1f s", from+10), from+10)
	key("left")
	videoSought(t, w, fmt.Sprintf("← to %.1f s", from), from)

	full()
	state("the frame's video full screen", func(m webMsg) bool { return m.Fullscreen && strings.HasSuffix(m.Title, " full ts0") })
	key("right")
	videoSought(t, w, "→ full screen", from+10)
	w.send(map[string]any{"t": "back", "view": 1})
	state("Back ended the full screen", ended)

	key("up")
	state("↑ out of the frame to the link", func(m webMsg) bool { return m.Focus == "Above" })
	full()
	state("the frame's video full screen, the ring on the link", func(m webMsg) bool {
		return m.Fullscreen && strings.HasSuffix(m.Title, " full ts0")
	})
	w.send(map[string]any{"t": "back", "view": 1})
	if m = state("Back ended it", ended); m.URL != url+"/" {
		t.Errorf("Back in full screen left the page for %q", m.URL)
	}
	log := w.logText()
	if strings.Contains(log, "no video to show full screen") {
		t.Error("phone-webview said the page had no video to show full screen")
	}
	if n := strings.Count(log, "the web process ended: "); n != 0 {
		t.Errorf("the web process ended %d times", n)
	}
}

// The controls page: a video with the page's controls (WebKit's own) in a
// blue box taller than its 16:9 picture, so that the bands over and under
// the picture are blue where no control shows. The title says "ready"
// once it shows a picture and is paused, "playing" while it plays.
const webVideoControlsPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>loading</title>
<body style="margin:0;background:#fff">
<video controls src="/clip/dash-1.mp4" preload=auto playsinline style="display:block;width:228px;height:200px;background:#00f;object-fit:contain"></video>
<script>
const v = document.querySelector('video');
const say = () => { document.title = v.error ? 'error ' + v.error.code : !v.paused ? 'playing' : v.readyState >= 2 ? 'ready' : 'loading'; };
for (const e of ['loadeddata', 'play', 'pause', 'ended', 'error']) v.addEventListener(e, say);
say();
</script>`

// WebKit's own controls of a video with the page's controls show at a
// finger's tap in the 6T's sandbox, as on a phone: the tap plays the video
// and the controls come over the blue band under its picture. (WPE shows
// none on a video no pointer has been on; a mouse's click, a tap before,
// showed them too.) The ring stops at it, and OK plays it again once it
// has finished: before, a video was no stop of the ring's.
func TestWebSandboxVideoControls(t *testing.T) {
	webSandboxDir(t)
	clips := videopages.Handler()
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/clip/") {
			clips.ServeHTTP(rw, r)
			return
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webVideoControlsPage)
	})
	w := startSandboxedWeb(t, webMP4Env...)
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(w.open(1, url+"/"))
	state := func(what string, ok func(webMsg) bool) webMsg { t.Helper(); return videoPageSays(t, w, what, ok) }
	state("the video ready", func(m webMsg) bool { return !m.Loading && m.Title == "ready" })
	w.painted(1, 60*time.Second)
	// In surface pixels (scale 2) the box is rows 0-399 and its picture rows
	// 72-327; the band under the picture is sampled inside its edges.
	const all = 60 * 440
	band := func() (n int) {
		f := w.surface(1).Latest()
		if f == nil || f.W < 456 || f.H < 400 {
			t.Fatal("no frame of the page's size")
		}
		for y := 336; y < 396; y++ {
			for x := 8; x < 448; x++ {
				if p := f.Pix[(y*f.W+x)*3:]; p[0] > 40 || p[1] > 40 || p[2] < 200 {
					n++
				}
			}
		}
		return n
	}
	before := band()
	w.send(map[string]any{"t": "tap", "view": 1, "x": 228, "y": 200})
	state("a tap played it", func(m webMsg) bool { return m.Title == "playing" })
	after := band()
	for end := time.Now().Add(5 * time.Second); after < all/20 && time.Now().Before(end); after = band() {
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("pixels of the band under the picture not blue: %d of %d before the tap, %d after it", before, all, after)
	if after < all/20 {
		t.Errorf("a tap on the video showed none of WebKit's controls: %d of the band's %d pixels not blue", after, all)
	}
	state("the ring on the video tapped, which finished", func(m webMsg) bool {
		return m.Title == "ready" && strings.HasPrefix(m.Focus, "Video: Finished ")
	})
	w.send(map[string]any{"t": "key", "view": 1, "key": "enter"})
	state("OK played it again", func(m webMsg) bool {
		return m.Title == "playing" && strings.HasPrefix(m.Focus, "Video: Playing ")
	})
}
