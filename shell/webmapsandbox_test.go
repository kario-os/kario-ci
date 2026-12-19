package shell

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/ui"
)

// A map's page in the web view (phone-chatsrv's /web-test/map/): its own
// control takes the keys (nav.js), and navigator.geolocation asks the
// system (bridge.js). These run in the sandbox websandbox_test.go starts.

// webKeysPage's area is a control of the page's own: it takes the arrows,
// OK and the characters, but for r and Escape, and lists them in the title.
// Its layers and pin are a map's, the pin's name drawn by CSS. It takes
// only a keyboard's key presses, as pages that check isTrusted do.
const webKeysPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario keys</title>
<style>#area>div{position:absolute;left:0;top:0}.pin::after{content:attr(data-name)}</style>
<body style="margin:8px;font:16px sans-serif">
<p><a href="#top">Top</a>
<div id=area tabindex=0 aria-label=Area style="position:relative;height:120px;background:#ddd">
<div><img alt="" width=8 height=8></div><div><div class=pin data-name=Pin></div></div></div>
<p><a href="#end">End</a>
<script>
const got = [];
document.getElementById('area').addEventListener('keydown', e => {
  if (!e.isTrusted || e.key === 'Escape' || e.key === 'r') return;
  got.push(e.key + (e.keyCode ? ':' + e.keyCode : ''));
  document.title = got.join(' ');
  e.preventDefault();
});
</script>`

// While the ring is on the page's own control, the arrows, OK and the
// characters the Shell gives are its key presses, a keyboard's (isTrusted;
// + on the = key), r it lets by comes back to the Shell, and the state
// says the keys are the page's. Back (escape) it lets by lets go of them:
// the arrows move the ring again, which coming back, or OK, takes them
// again. Before, the arrows moved the ring past it and nothing gave the
// page a character; then they came as a script's (isTrusted false), which
// a page that checks gets nothing of. The ring's line names it by its
// aria-label: by its text, the blank lines between its layers, the line
// gave no name.
func TestWebSandboxPageKeys(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webKeysPage)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := func(what string, ok func(webMsg) bool) {
		t.Helper()
		w.until(90*time.Second, what, func(m webMsg) bool {
			if m.T == "state" && m.Error != "" {
				t.Fatalf("the page did not load: %s", m.Error)
			}
			return m.T == "state" && ok(m)
		})
	}
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	text := func(ch string) { w.send(map[string]any{"t": "key", "view": 1, "key": "text", "text": ch}) }
	state("the page loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Kario keys" })
	key("down")
	state("the ring on the first link, which takes no keys", func(m webMsg) bool { return m.Focus == "Top" && !m.Keys })
	key("down")
	state("the ring on the area, which takes the keys", func(m webMsg) bool { return m.Focus == "Area" && m.Keys })
	key("left")
	key("enter")
	text("+")
	text("*")
	text("#")
	text("5")
	key("up")
	const pressed = "ArrowLeft:37 Enter:13 +:187 *:56 #:51 5:53 ArrowUp:38"
	state("the area's key presses", func(m webMsg) bool { return m.Title == pressed && m.Focus == "Area" && m.Keys })
	text("r")
	w.until(30*time.Second, "the r the area let by", func(m webMsg) bool { return m.T == "unused" && m.Text == "r" })
	key("escape")
	state("the area let go of the keys", func(m webMsg) bool { return m.Focus == "Area" && !m.Keys })
	key("down")
	state("the ring moved on past the area", func(m webMsg) bool { return m.Focus == "End" && !m.Keys })
	key("up")
	state("the ring back on the area, which takes the keys again", func(m webMsg) bool { return m.Focus == "Area" && m.Keys })
	key("escape")
	state("the area let go of them again", func(m webMsg) bool { return m.Focus == "Area" && !m.Keys })
	key("enter")
	state("OK took them back, and was no Enter of the area's", func(m webMsg) bool { return m.Focus == "Area" && m.Keys && m.Title == pressed })
	key("right")
	state("the area's →", func(m webMsg) bool { return m.Title == pressed+" ArrowRight:39" })
}

// webGamePage is a game's: it listens for keys on its document alone (no
// element of it takes the focus), takes a keyboard's but for r, Escape, ↓
// and /, lists them in the title, and opens its search field on /, which
// it lets by.
const webGamePage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario game</title>
<body style="margin:8px;font:16px sans-serif">
<p>Score 0
<p><a href="#help">Help</a>
<p><input aria-label=Find>
<script>
const got = [];
document.addEventListener('keydown', e => {
  if (!e.isTrusted) return;
  if (e.key === '/') document.querySelector('input').focus();
  if (['Escape', 'r', 'ArrowDown', '/'].includes(e.key)) return;
  got.push(e.key + ':' + e.code);
  document.title = got.join(' ');
  e.preventDefault();
});
</script>`

// A page that listens for keys on its document, the ring on nothing, has
// the arrows, OK and the characters as a keyboard's key presses: the state
// says it listens, and once it took one that the keys are its. r it lets
// by comes back to the Shell; Back it lets by lets go of them (freed): OK
// takes them back, the arrows move the ring again, and a tap on nothing
// gives them back. The / it lets by into the field it opened types
// nothing there (the field's text is the system input method's). Before,
// ← → moved the ring and scrolled, and the characters were a script's key
// presses (isTrusted false) on the link the ring went to, which the page
// ignores.
func TestWebSandboxDocumentKeys(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webGamePage)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := func(what string, ok func(webMsg) bool) {
		t.Helper()
		w.until(90*time.Second, what, func(m webMsg) bool {
			if m.T == "state" && m.Error != "" {
				t.Fatalf("the page did not load: %s", m.Error)
			}
			return m.T == "state" && ok(m)
		})
	}
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	text := func(ch string) { w.send(map[string]any{"t": "key", "view": 1, "key": "text", "text": ch}) }
	state("the page loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Kario game" })
	key("left")
	key("right")
	text("+")
	const pressed = "ArrowLeft:ArrowLeft ArrowRight:ArrowRight +:Equal"
	state("the page's ← → +", func(m webMsg) bool { return m.Title == pressed && m.Focus == "" && m.Keys && !m.Listens })
	text("r")
	w.until(30*time.Second, "the r the page let by", func(m webMsg) bool { return m.T == "unused" && m.Text == "r" })
	key("escape")
	state("the page let go of the keys", func(m webMsg) bool { return m.Focus == "" && !m.Keys && !m.Listens && m.Freed })
	key("enter")
	state("OK took them back, and was no Enter of the page's", func(m webMsg) bool { return m.Keys && !m.Freed && m.Title == pressed })
	key("left")
	state("the page's ← again", func(m webMsg) bool { return m.Title == pressed+" ArrowLeft:ArrowLeft" })
	key("escape")
	state("the page let go of them again", func(m webMsg) bool { return !m.Keys && m.Freed })
	key("down")
	state("↓ moved the ring to the link", func(m webMsg) bool { return m.Focus == "Help" && !m.Keys && !m.Listens && !m.Freed })
	w.send(map[string]any{"t": "tap", "view": 1, "x": 400, "y": 440})
	state("a tap on nothing gave the page the keys back", func(m webMsg) bool { return m.Focus == "" && m.Keys && !m.Freed })
	text("/")
	state("the / the page let by into the field it opened, which has no text", func(m webMsg) bool {
		return m.Focus == "Find" && m.Edit == "text" && m.Value == "" && !m.Keys
	})
}

// A page that listens for keys but takes none of these (its shortcut is g)
// keeps Back as its Back: escape goes back to the page before. The state
// says it listens, the keys not its.
func TestWebSandboxBackLeavesAPageThatTookNothing(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/listens" {
			fmt.Fprint(rw, `<!doctype html><meta charset=utf-8><title>Kario listens</title><body><p>Text<script>
document.addEventListener('keydown', e => { if (e.key === 'g') { document.title = 'g'; e.preventDefault(); } });
</script>`)
			return
		}
		fmt.Fprint(rw, `<!doctype html><meta charset=utf-8><title>Kario first</title><body><p>First`)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	state := func(what string, ok func(webMsg) bool) {
		t.Helper()
		w.until(90*time.Second, what, func(m webMsg) bool {
			if m.T == "state" && m.Error != "" {
				t.Fatalf("the page did not load: %s", m.Error)
			}
			return m.T == "state" && ok(m)
		})
	}
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state("the first page loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Kario first" && !m.Listens })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/listens", "w": 456, "h": 512, "scale": 2})
	state("the page that listens loaded", func(m webMsg) bool {
		return !m.Loading && m.Title == "Kario listens" && m.CanBack && m.Listens && !m.Keys
	})
	w.send(map[string]any{"t": "key", "view": 1, "key": "text", "text": "x"})
	w.until(30*time.Second, "the x the page let by", func(m webMsg) bool { return m.T == "unused" && m.Text == "x" })
	key("down")
	key("escape")
	state("Back went back", func(m webMsg) bool { return !m.Loading && m.Title == "Kario first" })
}

// webSlidesPage is phone-chatsrv's slideshow (/web-test/slides/): it
// listens for keys on its document alone, takes a keyboard's → ← and
// digits, and tells the page above it the slide.
const webSlidesPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Slide 1 of 3</title>
<body style="margin:0;font:16px sans-serif">
<div id=slide style="height:90vh;background:#3f51b5;color:#fff">1</div>
<script>
let n = 1;
const tell = () => { if (parent !== window) parent.postMessage('Slide ' + n + ' of 3', '*'); };
document.addEventListener('keydown', e => {
  if (!e.isTrusted) return;
  const to = { ArrowRight: n + 1, ArrowLeft: n - 1, 1: 1, 2: 2, 3: 3 }[e.key];
  if (!to || to > 3) return;
  n = to;
  document.getElementById('slide').textContent = n;
  tell();
  e.preventDefault();
});
tell();
</script>`

// webFramedPage holds {{FRAME}} in a frame three quarters of the screen
// high, a link under it; it listens for no keys itself, and its title says
// what the frame tells it.
const webFramedPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario framed</title>
<body style="margin:0;font:16px sans-serif">
<iframe src="{{FRAME}}" style="display:block;width:100%;height:75vh;border:0"></iframe>
<p style="margin:8px"><a href="#help">Help</a>
<script>
addEventListener('message', e => { if (typeof e.data === 'string' && e.data.startsWith('Slide ')) document.title = 'Framed: ' + e.data; });
</script>`

// webPageState waits for the next state ok says, the page loaded, and
// says the last state it saw if none comes.
func webPageState(t *testing.T, w *sandboxedWeb) func(what string, ok func(webMsg) bool) {
	return func(what string, ok func(webMsg) bool) {
		t.Helper()
		last := "none"
		deadline := time.After(90 * time.Second)
		for {
			select {
			case m, open := <-w.msgs:
				if !open {
					t.Fatalf("phone-webview ended while waiting for %s", what)
				}
				if m.T != "state" {
					continue
				}
				if m.Error != "" {
					t.Fatalf("the page did not load: %s", m.Error)
				}
				if ok(m) {
					return
				}
				last = fmt.Sprintf("title %q, focus %q, keys %v, listens %v, freed %v, loading %v", m.Title, m.Focus, m.Keys, m.Listens, m.Freed, m.Loading)
			case <-deadline:
				t.Fatalf("no %s in 90s; the last state: %s", what, last)
			}
		}
	}
}

// The slideshow of another site (another port) in a frame most of the
// screen high, on a page that listens for no keys itself, has the keys
// with the ring on nothing as the page would: the state says it listens
// until it took one; → and the digits are its, r it lets by comes back to
// the Shell, Back it lets by lets go of them, OK gives them back, and so
// does a tap in the frame; ↓ it lets by moves the ring to the page's link.
// Before, no frame got a key: nav.js and the keys' gate were the top
// frame's alone, and the page did not hold them.
func TestWebSandboxFramedKeys(t *testing.T) {
	w := startSandboxedWeb(t)
	slides := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webSlidesPage)
	})
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.ReplaceAll(webFramedPage, "{{FRAME}}", slides+"/"))
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	text := func(ch string) { w.send(map[string]any{"t": "key", "view": 1, "key": "text", "text": ch}) }
	state("the framed slideshow loaded, the page listening", func(m webMsg) bool {
		return !m.Loading && m.Title == "Framed: Slide 1 of 3" && m.Focus == "" && m.Listens && !m.Keys
	})
	key("right")
	state("the slideshow's →", func(m webMsg) bool { return m.Title == "Framed: Slide 2 of 3" && m.Focus == "" && m.Keys && !m.Listens })
	text("3")
	state("the slideshow's 3", func(m webMsg) bool { return m.Title == "Framed: Slide 3 of 3" && m.Keys })
	text("r")
	w.until(30*time.Second, "the r the slideshow let by", func(m webMsg) bool { return m.T == "unused" && m.Text == "r" })
	key("left")
	state("the slideshow's ←", func(m webMsg) bool { return m.Title == "Framed: Slide 2 of 3" && m.Keys })
	key("escape")
	state("the slideshow let go of the keys", func(m webMsg) bool { return m.Focus == "" && !m.Keys && !m.Listens && m.Freed })
	key("enter")
	state("OK gave them back, and was no Enter of the slideshow's", func(m webMsg) bool {
		return m.Keys && !m.Freed && m.Title == "Framed: Slide 2 of 3"
	})
	key("left")
	state("the slideshow's ← again", func(m webMsg) bool { return m.Title == "Framed: Slide 1 of 3" && m.Keys })
	key("escape")
	state("the slideshow let go of them again", func(m webMsg) bool { return !m.Keys && m.Freed })
	w.send(map[string]any{"t": "tap", "view": 1, "x": 228, "y": 200})
	state("a tap in the frame gave them back", func(m webMsg) bool { return m.Focus == "" && m.Keys && !m.Freed })
	text("2")
	state("the slideshow's 2", func(m webMsg) bool { return m.Title == "Framed: Slide 2 of 3" && m.Keys })
	key("down")
	state("the ↓ the slideshow let by moved the ring to the page's link", func(m webMsg) bool {
		return m.Focus == "Help" && !m.Keys && !m.Listens && !m.Freed
	})
}

// webFocusedFramePage takes g itself (its document's keydown) and holds
// the slideshow of its own origin in a small frame, which it gives the
// focus as it loads, as game sites do.
const webFocusedFramePage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario focused frame</title>
<body style="margin:8px;font:16px sans-serif">
<iframe id=game src="/slides" style="width:120px;height:90px;border:0"></iframe>
<p>Text under the game
<script>
const game = document.getElementById('game');
game.addEventListener('load', () => game.contentWindow.focus());
addEventListener('message', e => { if (typeof e.data === 'string' && e.data.startsWith('Slide ')) document.title = 'Framed: ' + e.data; });
document.addEventListener('keydown', e => { if (e.isTrusted && e.key === 'g') { document.title = 'top g'; e.preventDefault(); } });
</script>`

// A frame the page's focus is in has the keys while it listens, though
// it is small and the page listens itself: g it lets by comes back to the
// Shell and never reaches the page. A tap on the page outside it takes the
// focus out of it, and the page has the keys again. Before, a page whose
// focus was in a frame held no keys, and the frame got none.
func TestWebSandboxFocusedFrameKeys(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/slides" {
			fmt.Fprint(rw, webSlidesPage)
			return
		}
		fmt.Fprint(rw, webFocusedFramePage)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	text := func(ch string) { w.send(map[string]any{"t": "key", "view": 1, "key": "text", "text": ch}) }
	state("the slideshow loaded with the page's focus", func(m webMsg) bool {
		return !m.Loading && m.Title == "Framed: Slide 1 of 3" && m.Listens && !m.Keys
	})
	key("right")
	state("the slideshow's →", func(m webMsg) bool { return m.Title == "Framed: Slide 2 of 3" && m.Keys })
	text("g")
	w.until(30*time.Second, "the g the slideshow let by", func(m webMsg) bool {
		if m.T == "state" && m.Title == "top g" {
			t.Fatal("the page had the g that the frame with its focus let by")
		}
		return m.T == "unused" && m.Text == "g"
	})
	key("escape")
	state("the slideshow let go of the keys", func(m webMsg) bool { return !m.Keys && m.Freed })
	w.send(map[string]any{"t": "tap", "view": 1, "x": 228, "y": 480})
	state("a tap on the page outside the frame gave the page the keys", func(m webMsg) bool { return m.Keys && !m.Freed })
	text("g")
	state("the page's own g", func(m webMsg) bool { return m.Title == "top g" && m.Keys })
}

// A page whose frame (another site's) listens for keys but takes none of
// these (its shortcut is g) keeps Back as its Back: escape goes back to
// the page before. The state says the page listens, the keys not its.
func TestWebSandboxBackLeavesAFramedPageThatTookNothing(t *testing.T) {
	w := startSandboxedWeb(t)
	frame := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, `<!doctype html><meta charset=utf-8><title>frame</title><body><p>Text<script>
document.addEventListener('keydown', e => { if (e.key === 'g') e.preventDefault(); });
parent.postMessage('Slide of the frame', '*');
</script>`)
	})
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/framed" {
			fmt.Fprint(rw, strings.ReplaceAll(webFramedPage, "{{FRAME}}", frame+"/"))
			return
		}
		fmt.Fprint(rw, `<!doctype html><meta charset=utf-8><title>Kario first</title><body><p>First`)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state("the first page loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Kario first" && !m.Listens })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/framed", "w": 456, "h": 512, "scale": 2})
	state("the framed page that listens loaded", func(m webMsg) bool {
		return !m.Loading && m.Title == "Framed: Slide of the frame" && m.CanBack && m.Listens && !m.Keys
	})
	w.send(map[string]any{"t": "key", "view": 1, "key": "text", "text": "x"})
	w.until(30*time.Second, "the x the frame let by", func(m webMsg) bool { return m.T == "unused" && m.Text == "x" })
	key("escape")
	state("Back went back", func(m webMsg) bool { return !m.Loading && m.Title == "Kario first" })
}

// webSignInFrame is another site's sign-in form, for a frame: a user name
// and a password. It tells the page above it what it has, the password by
// its length alone, and whether the one it sent is the right one; ready
// once it loaded.
const webSignInFrame = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Sign in</title>
<body style="margin:8px;font:16px sans-serif">
<form id=f><p><label>User <input id=u name=user></label><p><label>Password <input id=p type=password name=pw></label></form>
<script>
const f = document.getElementById('f'), u = document.getElementById('u'), p = document.getElementById('p');
const tell = s => parent.postMessage('Form: ' + s, '*');
f.addEventListener('input', () => tell('user ' + u.value + ', pw ' + p.value.length));
f.addEventListener('submit', e => { e.preventDefault(); tell('sent ' + u.value + ', pw ' + (p.value === 's3cret' ? 'right' : 'wrong')); });
addEventListener('load', () => setTimeout(() => tell('ready'), 0));
</script>`

// webFramedFormPage holds {{FRAME}} between two links. Its title says what
// the frame tells it, with LEAK once a string its scripts could see held
// the frame's password: it watches every message's data, JSON's and the
// strings' methods, as a page out to steal it would.
const webFramedFormPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario framed form</title>
<body style="margin:0;font:16px sans-serif">
<p style="margin:8px"><a href="#top">Top</a>
<iframe src="{{FRAME}}" style="display:block;width:100%;height:130px;border:0"></iframe>
<p style="margin:8px"><a href="#end">End</a>
<script>
let leak = false;
const seen = s => { if (typeof s === 'string' && /s3cret/.test(s)) leak = true; };
const data = Object.getOwnPropertyDescriptor(MessageEvent.prototype, 'data');
Object.defineProperty(MessageEvent.prototype, 'data', { configurable: true, get() { const d = data.get.call(this); seen(d); return d; } });
for (const o of [JSON, String.prototype]) for (const n of Object.getOwnPropertyNames(o)) {
  const f = o[n];
  if (typeof f !== 'function' || ['constructor', 'toString', 'valueOf'].includes(n)) continue;
  o[n] = function () {
    if (typeof this === 'string' || this instanceof String) seen(String(this));
    for (const a of arguments) seen(a);
    return f.apply(this, arguments);
  };
}
addEventListener('message', e => {
  const d = e.data;
  if (typeof d === 'string' && /^Form: /.test(d)) document.title = 'Framed form: ' + d.slice(6) + (leak ? ' LEAK' : '');
});
</script>`

// A text field in another site's frame, a sign-in form's, is the system
// input method's as one of the page's own is: ↓ from the page's link takes
// the ring to the frame and the focus to its user field, and the state
// says the field's kind, name and text; the Shell's text, Chinese and
// Latin, goes into it; ↓ goes on to the password, whose text goes there,
// and past it to the page's link under the frame; ↑ comes back to the
// password, and OK sends the form with what was typed. No string the
// page's scripts can see holds the password. Before, the ring passed the
// frame by, and nothing in it took a text.
func TestWebSandboxFramedField(t *testing.T) {
	w := startSandboxedWeb(t)
	frame := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webSignInFrame)
	})
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.ReplaceAll(webFramedFormPage, "{{FRAME}}", frame+"/"))
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	value := func(v string, seq int) { w.send(map[string]any{"t": "value", "view": 1, "value": v, "seq": seq}) }
	state("the framed form loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Framed form: ready" })
	key("down")
	state("the ring on the page's first link", func(m webMsg) bool { return m.Focus == "Top" && m.Edit == "" })
	key("down")
	state("the frame's user field, the system input method's", func(m webMsg) bool {
		return m.Focus == "User" && m.Edit == "text" && m.Value == ""
	})
	value("\u952e\u76d8 kario", 1)
	state("the text in the frame's field", func(m webMsg) bool {
		return m.Title == "Framed form: user \u952e\u76d8 kario, pw 0" && m.Edit == "text" && m.Value == "\u952e\u76d8 kario"
	})
	key("down")
	state("↓ to the frame's password", func(m webMsg) bool { return m.Focus == "Password" && m.Edit == "password" && m.Value == "" })
	value("s3cret", 2)
	state("the password in the frame's field", func(m webMsg) bool {
		return m.Title == "Framed form: user \u952e\u76d8 kario, pw 6" && m.Edit == "password" && m.Value == "s3cret"
	})
	key("down")
	state("↓ past the frame's last field to the page's link", func(m webMsg) bool { return m.Focus == "End" && m.Edit == "" })
	key("up")
	state("↑ back to the frame's last field", func(m webMsg) bool {
		return m.Focus == "Password" && m.Edit == "password" && m.Value == "s3cret"
	})
	w.send(map[string]any{"t": "submit", "view": 1})
	sent := ""
	state("OK sent the frame's form", func(m webMsg) bool {
		sent = m.Title
		return strings.HasPrefix(m.Title, "Framed form: sent ")
	})
	if sent != "Framed form: sent \u952e\u76d8 kario, pw right" {
		t.Errorf("the form sent: %q, want the text typed and the right password, no LEAK", sent)
	}
}

// webInnerForm, a frame's, has a search field and an editable note. It
// tells the frame above it what they have, and ready once it loaded.
const webInnerForm = `<!doctype html><meta charset=utf-8><title>Inner</title>
<body style="margin:8px;font:16px sans-serif">
<p><input type=search aria-label=Search>
<div contenteditable aria-label=Note style="min-height:40px;border:1px solid #999"></div>
<script>
const s = document.querySelector('input'), n = document.querySelector('[contenteditable]');
const tell = t => parent.postMessage('Inner: ' + t, '*');
document.addEventListener('input', () => tell('search [' + s.value + '] note [' + n.innerText.trim() + ']'));
addEventListener('load', () => setTimeout(() => tell('ready'), 0));
</script>`

// webOuterFrame holds {{INNER}}, a frame of another site, and passes on
// to the page above it what that one tells it: the slides' or the inner
// form's.
const webOuterFrame = `<!doctype html><meta charset=utf-8><title>Outer</title>
<body style="margin:0">
<iframe src="{{INNER}}" style="display:block;width:100%;height:{{HEIGHT}};border:0"></iframe>
<script>
addEventListener('message', e => {
  if (typeof e.data === 'string' && /^(Inner: |Slide )/.test(e.data)) parent.postMessage(e.data, '*');
});
</script>`

// webNestedFormPage holds webOuterFrame over a link, and says in its title
// what the inner form tells it.
const webNestedFormPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario nested form</title>
<body style="margin:0;font:16px sans-serif">
<iframe src="{{FRAME}}" style="display:block;width:100%;height:160px;border:0"></iframe>
<p style="margin:8px"><a href="#end">End</a>
<script>
addEventListener('message', e => { if (typeof e.data === 'string' && e.data.startsWith('Inner: ')) document.title = 'Nested: ' + e.data.slice(7); });
</script>`

// webNested serves page with {{FRAME}} webOuterFrame of a second site, and
// that one's {{INNER}} inner of a third, {{HEIGHT}} high; the page's server
// serves a page that says first at /first. It is the page's address.
func webNested(t *testing.T, page, inner, height string) string {
	in := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, inner)
	})
	outer := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.NewReplacer("{{INNER}}", in+"/", "{{HEIGHT}}", height).Replace(webOuterFrame))
	})
	return servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/first" {
			fmt.Fprint(rw, `<!doctype html><meta charset=utf-8><title>Kario first</title><body><p>First`)
			return
		}
		fmt.Fprint(rw, strings.ReplaceAll(page, "{{FRAME}}", outer+"/"))
	})
}

// A text field in a frame inside another site's frame, two levels down, is
// the system input method's too: ↓ with the ring on nothing goes into both
// frames to the search field, ↓ to the editable note, whose text the
// Shell's sets as of typing, and past it out of both frames to the page's
// link; ↑ comes back to the note. Back goes back to the page before, and
// the field is the Shell's no more. Before, the ring passed both frames
// by.
func TestWebSandboxNestedFramedField(t *testing.T) {
	w := startSandboxedWeb(t)
	url := webNested(t, webNestedFormPage, webInnerForm, "150px")
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	value := func(v string, seq int) { w.send(map[string]any{"t": "value", "view": 1, "value": v, "seq": seq}) }
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/first", "w": 456, "h": 512, "scale": 2})
	state("the first page loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Kario first" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state("the nested form loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Nested: ready" && m.CanBack })
	key("down")
	state("the inner frame's search field, the system input method's", func(m webMsg) bool {
		return m.Focus == "Search" && m.Edit == "search" && m.Value == ""
	})
	value("Kario \u952e\u76d8", 1)
	state("the text in the search field", func(m webMsg) bool {
		return m.Title == "Nested: search [Kario \u952e\u76d8] note []" && m.Edit == "search" && m.Value == "Kario \u952e\u76d8"
	})
	key("down")
	state("↓ to the editable note", func(m webMsg) bool { return m.Focus == "Note" && m.Edit == "text" && m.Value == "" })
	value("\u4f60\u597d", 2)
	state("the text in the note", func(m webMsg) bool {
		return m.Title == "Nested: search [Kario \u952e\u76d8] note [\u4f60\u597d]" && m.Edit == "text" && m.Value == "\u4f60\u597d"
	})
	key("down")
	state("↓ out of both frames to the page's link", func(m webMsg) bool { return m.Focus == "End" && m.Edit == "" })
	key("up")
	state("↑ back to the note", func(m webMsg) bool { return m.Focus == "Note" && m.Edit == "text" && m.Value == "\u4f60\u597d" })
	w.send(map[string]any{"t": "back", "view": 1})
	state("Back went back, no field the Shell's", func(m webMsg) bool {
		return !m.Loading && m.Title == "Kario first" && m.Edit == "" && m.Focus == ""
	})
}

// The slideshow in a frame most of another site's frame, that one most of
// the screen, has the keys with the ring on nothing as one a level up
// would: the frame between, which listens for no keys itself, holds them
// for it. Before, the frame between held none, and the slideshow got none.
func TestWebSandboxNestedFramedKeys(t *testing.T) {
	w := startSandboxedWeb(t)
	url := webNested(t, webFramedPage, webSlidesPage, "95vh")
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	text := func(ch string) { w.send(map[string]any{"t": "key", "view": 1, "key": "text", "text": ch}) }
	state("the slideshow two frames down loaded, the page listening", func(m webMsg) bool {
		return !m.Loading && m.Title == "Framed: Slide 1 of 3" && m.Focus == "" && m.Listens && !m.Keys
	})
	key("right")
	state("the slideshow's →", func(m webMsg) bool { return m.Title == "Framed: Slide 2 of 3" && m.Focus == "" && m.Keys })
	text("3")
	state("the slideshow's 3", func(m webMsg) bool { return m.Title == "Framed: Slide 3 of 3" && m.Keys })
	key("left")
	state("the slideshow's ←", func(m webMsg) bool { return m.Title == "Framed: Slide 2 of 3" && m.Keys })
	key("escape")
	state("the slideshow let go of the keys", func(m webMsg) bool { return m.Focus == "" && !m.Keys && m.Freed })
}

// webInsetFramePage holds {{FRAME}} on white, 30 CSS pixels from the
// left, 40 from the top, 168 by 140: a third of the screen and more. On
// the slide 3 the frame tells it of, it focuses the frame itself, asking
// WebKit to show that focus (focusVisible); on the slide 1 after it, it
// draws an outline of its own round the frame, 3 CSS pixels wide.
const webInsetFramePage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario inset frame</title>
<body style="margin:0;background:#fff">
<iframe id=f src="{{FRAME}}" style="position:absolute;left:30px;top:40px;width:168px;height:140px;border:0"></iframe>
<script>
const f = document.getElementById('f');
let three = false;
addEventListener('message', e => {
  if (typeof e.data !== 'string' || !e.data.startsWith('Slide ')) return;
  document.title = 'Inset: ' + e.data;
  if (e.data === 'Slide 3 of 3') { three = true; f.blur(); f.focus({ focusVisible: true }); }
  if (three && e.data === 'Slide 1 of 3') f.style.outline = '3px solid #000';
});
</script>`

// webRingAround counts the pixels of f in the band 1 to 6 CSS pixels (2 to
// 12 of the surface's) around the box x0, y0, x1, y1 that are not white,
// with the last such pixel's colour.
func webRingAround(f *media.Frame, x0, y0, x1, y1 int) (n int, rgb [3]byte) {
	for y := max(0, y0-12); y < min(f.H, y1+12); y++ {
		for x := max(0, x0-12); x < min(f.W, x1+12); x++ {
			if x >= x0-2 && x < x1+2 && y >= y0-2 && y < y1+2 {
				continue
			}
			if p := f.Pix[(y*f.W+x)*3:]; p[0] < 235 || p[1] < 235 || p[2] < 235 {
				n, rgb = n+1, [3]byte{p[0], p[1], p[2]}
			}
		}
	}
	return n, rgb
}

// The frame nav.js gives the keys to (focus with focusVisible false) shows
// no focus ring of WebKit's around it beside the ring round the page,
// which is Kario's: the band around the frame stays white. Then the page
// focuses the frame itself, asking WebKit to show it, and the test logs
// whether WebKit draws one then, for the report; last, the page's own
// outline round the frame shows in the band, as a ring would.
func TestWebSandboxFramedKeysShowNoFocusRing(t *testing.T) {
	w := startSandboxedWeb(t)
	slides := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webSlidesPage)
	})
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.ReplaceAll(webInsetFramePage, "{{FRAME}}", slides+"/"))
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	state("the inset slideshow loaded, the page listening", func(m webMsg) bool {
		return !m.Loading && m.Title == "Inset: Slide 1 of 3" && m.Listens
	})
	key("right")
	state("the slideshow's →", func(m webMsg) bool { return m.Title == "Inset: Slide 2 of 3" && m.Keys })
	slide, ring := [3]byte{0x3f, 0x51, 0xb5}, [3]byte{0x4c, 0xa3, 0xff}
	near := func(p []byte, c [3]byte) bool {
		for i := range c {
			if int(p[i])-int(c[i]) > 16 || int(c[i])-int(p[i]) > 16 {
				return false
			}
		}
		return true
	}
	// Polls the view's frames until ok says yes or d is past.
	frames := func(d time.Duration, ok func(*media.Frame) bool) *media.Frame {
		for deadline := time.Now().Add(d); ; {
			if f := w.surface(1).Latest(); f != nil && ok(f) {
				return f
			}
			if time.Now().After(deadline) {
				return nil
			}
			select {
			case _, open := <-w.msgs:
				if !open {
					t.Fatal("phone-webview ended")
				}
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	// Kario's ring round the page, 3 CSS pixels in from its edges, once the
	// slideshow took a key.
	f := frames(30*time.Second, func(f *media.Frame) bool { return near(f.Pix[(200*f.W+2)*3:], ring) })
	if f == nil {
		t.Fatal("no frame shows Kario's ring round the page")
	}
	x0, y0, x1, _ := colourBox(f, slide)
	if x0 < 58 || x0 > 62 || y0 < 78 || y0 > 82 || x1 < 394 || x1 > 398 {
		t.Fatalf("the slide shows at x %d to %d, y from %d; want the frame at 60 to 396, 80 to 360", x0, x1, y0)
	}
	if n, rgb := webRingAround(f, x0, y0, x1, y0+280); n > 0 {
		t.Errorf("%d pixels around the frame nav.js focused are not white (one %v): a focus ring of WebKit's", n, rgb)
	}
	w.send(map[string]any{"t": "key", "view": 1, "key": "text", "text": "3"})
	state("the slideshow's 3, the page focusing the frame itself", func(m webMsg) bool { return m.Title == "Inset: Slide 3 of 3" })
	seen, rgb := 0, [3]byte{}
	frames(3*time.Second, func(f *media.Frame) bool {
		seen, rgb = webRingAround(f, x0, y0, x1, y0+280)
		return seen > 0
	})
	t.Logf("focused by the page with focusVisible true, the frame has %d pixels of a ring around it (one %v)", seen, rgb)
	w.send(map[string]any{"t": "key", "view": 1, "key": "text", "text": "1"})
	state("the slideshow's 1, the page drawing its outline round the frame", func(m webMsg) bool { return m.Title == "Inset: Slide 1 of 3" })
	if frames(10*time.Second, func(f *media.Frame) bool { n, _ := webRingAround(f, x0, y0, x1, y0+280); return n > 0 }) == nil {
		t.Error("no pixel of the page's outline round the frame shows in the band: the test would see no ring")
	}
}

// webStopsPage is longer than the screen, a link at its top. It takes ↓
// on its window and ↑ on its document, stopping each (stopPropagation,
// stopImmediatePropagation) without preventing its default, and says in
// its title the keys it had and whether it is scrolled.
const webStopsPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario stops</title>
<body style="margin:8px;font:16px sans-serif">
<p><a href="#help">Help</a>
<div style="height:3000px"></div>
<script>
const got = [];
const say = () => { if (got.length) document.title = got.join(' ') + (scrollY > 0 ? ' scrolled' : ''); };
addEventListener('keydown', e => { if (e.isTrusted && e.key === 'ArrowDown') { got.push('down'); e.stopPropagation(); say(); } });
document.addEventListener('keydown', e => { if (e.isTrusted && e.key === 'ArrowUp') { got.push('up'); e.stopImmediatePropagation(); say(); } });
addEventListener('scroll', say);
</script>`

// A key the page stopped without preventing its default is the page's,
// wherever it stopped it, and its default goes on, as in desktop
// browsers: ↓ stopped on the window scrolls the page and the ring stays
// on nothing, and so does ↑ stopped on the document. Before, a key
// stopped on the window reached the keys' gate after the page's listener
// there, which took it for one the page let by: no scroll, and the ring
// went to the link.
func TestWebSandboxStoppedKeys(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webStopsPage)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	state("the page loaded, listening", func(m webMsg) bool { return !m.Loading && m.Title == "Kario stops" && m.Listens })
	key("down")
	state("the ↓ the page stopped on its window, which scrolled", func(m webMsg) bool {
		return m.Title == "down scrolled" && m.Focus == "" && m.Keys
	})
	key("up")
	state("the ↑ the page stopped on its document", func(m webMsg) bool {
		return strings.HasPrefix(m.Title, "down up") && m.Focus == "" && m.Keys
	})
}

// webGeoPage asks for the position on 1, watches it on 2 and stops on 3,
// saying in the title what it got.
const webGeoPage = `<!doctype html><meta charset=utf-8><title>Kario geo</title><body><script>
const g = navigator.geolocation, say = s => { document.title = s; };
let watch = 0;
const at = p => p.coords.latitude + ',' + p.coords.longitude + ' ' + p.coords.accuracy + ' m ' + p.timestamp;
const fail = e => say('error ' + e.code + ' ' + e.message);
document.addEventListener('keydown', e => {
  if (e.key === '1') g.getCurrentPosition(p => say('at ' + at(p)), fail, { maximumAge: 60000, timeout: 5000 });
  else if (e.key === '2') watch = g.watchPosition(p => say('watch ' + at(p)), fail);
  else if (e.key === '3') { g.clearWatch(watch); say('stopped'); }
  else return;
  e.preventDefault();
});
say(g && typeof g.getCurrentPosition === 'function' ? 'geo' : 'no geo');
</script>`

// navigator.geolocation asks the system (location.get) under the page's
// origin, with the page's options, and turns the system's answers into
// positions and the errors pages know: the user's no PERMISSION_DENIED,
// no fix in time TIMEOUT, the rest POSITION_UNAVAILABLE. A watch asks
// again while it lasts and says only a position that changed. Before, the
// phone's WebKit (built without geolocation) had no navigator.geolocation,
// and a WebKit with one was refused every time (view.c's on_permission).
func TestWebSandboxGeolocation(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webGeoPage)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	title := func(what, want string) {
		t.Helper()
		w.until(60*time.Second, what+": the title "+want, func(m webMsg) bool {
			if m.T == "state" && m.Error != "" {
				t.Fatalf("the page did not load: %s", m.Error)
			}
			return m.T == "state" && m.Title == want
		})
	}
	text := func(ch string) { w.send(map[string]any{"t": "key", "view": 1, "key": "text", "text": ch}) }
	call := func(what string) webMsg {
		t.Helper()
		m := w.until(30*time.Second, what, func(m webMsg) bool { return m.T == "call" })
		if m.Cap != ui.CapLocationGet || m.Origin != url {
			t.Fatalf("%s: the page called %s from %q, want %s from %q", what, m.Cap, m.Origin, ui.CapLocationGet, url)
		}
		return m
	}
	reply := func(m webMsg, result any, err string) {
		out := map[string]any{"t": "reply", "view": 1, "id": m.ID, "ok": err == ""}
		if err == "" {
			out["result"] = result
		} else {
			out["error"] = err
		}
		w.send(out)
	}
	here := map[string]any{"lat": 39.9087, "lon": 116.3975, "accuracy_m": 12, "at": 1765000000}
	title("the page loaded", "geo")

	text("1")
	m := call("the page's getCurrentPosition")
	var args map[string]any
	if err := json.Unmarshal(m.Args, &args); err != nil || args["max_age_s"] != 60.0 || args["timeout_s"] != 5.0 {
		t.Errorf("location.get's arguments %s, want max_age_s 60 and timeout_s 5 (the page's maximumAge and timeout)", m.Args)
	}
	reply(m, here, "")
	title("a fix", "at 39.9087,116.3975 12 m 1765000000000")
	for _, c := range []struct{ err, want string }{
		{"permission denied by user", "error 1 permission denied by user"},
		{"permission not declared in manifest: location", "error 1 permission not declared in manifest: location"},
		{ui.ErrLocationTimeout, "error 3 " + ui.ErrLocationTimeout},
		{"location is off", "error 2 location is off"},
	} {
		text("1")
		reply(call("getCurrentPosition again"), nil, c.err)
		title("the system's "+c.err, c.want)
	}

	text("2")
	reply(call("the watch's first"), here, "")
	title("the watch's first fix", "watch 39.9087,116.3975 12 m 1765000000000")
	start := time.Now()
	reply(call("the watch's second"), here, "")
	if d := time.Since(start); d < 500*time.Millisecond {
		t.Errorf("the watch asked again after %v, want about a second", d)
	}
	moved := map[string]any{"lat": 39.9002, "lon": 116.3977, "accuracy_m": 12, "at": 1765000002}
	reply(call("the watch's third"), moved, "")
	title("the watch's fix that moved", "watch 39.9002,116.3977 12 m 1765000002000")
	m = call("the watch's fourth")
	text("3")
	title("the watch stopped", "stopped")
	reply(m, moved, "")
	deadline := time.After(3 * time.Second)
	for {
		select {
		case m, open := <-w.msgs:
			if !open {
				t.Fatal("phone-webview ended")
			}
			if m.T == "call" {
				t.Fatalf("the watch asked again after clearWatch: %+v", m)
			}
			continue
		case <-deadline:
		}
		break
	}
}

// webFramePage, a frame named n, asks for the position (locate) or for the
// location's permission state (state) when the page above it says so, and
// tells the top page what it got.
const webFramePage = `<!doctype html><meta charset=utf-8><title>frame</title><script>
const n = new URLSearchParams(location.search).get('n'), tell = s => top.postMessage(n + ': ' + s, '*');
addEventListener('message', e => {
  if (e.data === 'locate') navigator.geolocation.getCurrentPosition(p => tell('at ' + p.coords.latitude + ',' + p.coords.longitude),
    err => tell('error ' + err.code + ' ' + err.message));
  else if (e.data === 'state') navigator.permissions.query({ name: 'geolocation' }).then(s => tell('state ' + s.state), err => tell('no state: ' + err));
});
tell('ready');
</script>`

// webOuterPage lets the frame inside it, of a third origin, have the
// location.
const webOuterPage = `<!doctype html><meta charset=utf-8><title>outer</title>
<iframe allow="geolocation" src="{{INNER}}/frame?n=inner"></iframe>`

// webFramesPage holds webFramePage of another origin with
// allow="geolocation" (allowed) and without (plain), of its own origin
// (own), and inside webOuterPage (inner). Its keys tell a frame what to ask
// (1 to 4 the position, s and t the state) or ask itself (l the position,
// g the position saying what it got, q the state, whose changes it says);
// its title is the last thing heard, frames ready (and its path, but at /)
// once they all said they are.
const webFramesPage = `<!doctype html><meta charset=utf-8><title>Kario frames</title><body>
<iframe name=allowed allow="geolocation" src="{{FRAMES}}/frame?n=allowed"></iframe>
<iframe name=plain src="{{FRAMES}}/frame?n=plain"></iframe>
<iframe name=own src="/frame?n=own"></iframe>
<iframe name=outer allow="geolocation" src="{{FRAMES}}/outer"></iframe>
<script>
const say = s => { document.title = s; };
let ready = 0;
addEventListener('message', e => {
  if (typeof e.data !== 'string') return;
  if (!e.data.endsWith(': ready')) say(e.data);
  else if (++ready === 4) say(location.pathname === '/' ? 'frames ready' : 'frames ready ' + location.pathname);
});
const keys = { 1: ['allowed', 'locate'], 2: ['plain', 'locate'], 3: ['own', 'locate'], 4: ['inner', 'locate'], s: ['allowed', 'state'], t: ['plain', 'state'] };
document.addEventListener('keydown', e => {
  const k = keys[e.key];
  if (k) (k[0] === 'inner' ? frames.outer[0] : frames[k[0]]).postMessage(k[1], '*');
  else if (e.key === 'l') navigator.geolocation.getCurrentPosition(() => {}, () => {});
  else if (e.key === 'g') navigator.geolocation.getCurrentPosition(p => say('top: at ' + p.coords.latitude + ',' + p.coords.longitude),
    err => say('top: error ' + err.code + ' ' + err.message));
  else if (e.key === 'q') navigator.permissions.query({ name: 'geolocation' }).then(s => { say('top: state ' + s.state); s.onchange = () => say('top: changed ' + s.state); });
  else return;
  e.preventDefault();
});
</script>`

// webMadePage has two frames of another origin with allow="geolocation",
// in an open shadow root (shadowed) and a closed one (closed), and makes
// frames on its keys, asking for the position in them at once: w and d in
// the first, empty document of a frame whose page (the frames' /slow)
// takes two seconds, through the element's contentWindow and
// contentDocument; a in a frame given no address; o and c tell the shadow
// roots' frames to ask. It says what it got in its title, with "late"
// after a second.
const webMadePage = `<!doctype html><meta charset=utf-8><title>Kario made frames</title><body><div id=open></div><div id=closed></div>
<script>
const say = s => { document.title = s; };
const roots = { shadowed: document.getElementById('open').attachShadow({ mode: 'open' }), closed: document.getElementById('closed').attachShadow({ mode: 'closed' }) };
for (const n in roots) roots[n].innerHTML = '<iframe allow="geolocation" src="{{FRAMES}}/frame?n=' + n + '"></iframe>';
let ready = 0;
addEventListener('message', e => {
  if (typeof e.data !== 'string') return;
  if (!e.data.endsWith(': ready')) say(e.data);
  else if (++ready === 2) say('made frames ready');
});
const made = src => { const f = document.createElement('iframe'); if (src) f.src = src; document.body.append(f); return f; };
const ask = (n, g) => {
  const at = performance.now();
  g.getCurrentPosition(() => say(n + ': at'), err => say(n + ': error ' + err.code + ' ' + err.message + (performance.now() - at < 1000 ? '' : ' late')));
};
document.addEventListener('keydown', e => {
  if (e.key === 'w') ask('window', made('{{FRAMES}}/slow?n=w').contentWindow.navigator.geolocation);
  else if (e.key === 'd') ask('document', made('{{FRAMES}}/slow?n=d').contentDocument.defaultView.navigator.geolocation);
  else if (e.key === 'a') ask('blank', made().contentWindow.navigator.geolocation);
  else if (e.key === 'o') roots.shadowed.querySelector('iframe').contentWindow.postMessage('locate', '*');
  else if (e.key === 'c') roots.closed.querySelector('iframe').contentWindow.postMessage('locate', '*');
  else return;
  e.preventDefault();
});
</script>`

// webFrames is webFramesPage (or webMadePage) in the sandboxed web view:
// url is its origin, frames the allowed and plain frames', inner the inner
// frame's.
type webFrames struct {
	t                  *testing.T
	w                  *sandboxedWeb
	url, frames, inner string
}

// webHere is the system's fix in the web view's tests.
var webHere = map[string]any{"lat": 39.9087, "lon": 116.3975, "accuracy_m": 12, "at": 1765000000}

// webNotAllowed is call.js's refusal of a frame or page its permissions
// policy does not let have the location.
const webNotAllowed = "geolocation is not allowed in this frame by its permissions policy"

// openWebFrames is webFramesPage loaded at /, its frames ready.
func openWebFrames(t *testing.T, policies map[string]string) *webFrames {
	f := newWebFrames(t, policies)
	f.open("/", "frames ready")
	return f
}

// newWebFrames starts the web view and the pages' servers: the page's
// (url: webMadePage at /made, webFramePage at /frame, webFramesPage at any
// other path), the frames' (webOuterPage at /outer, webFramePage two
// seconds late at /slow) and the inner frame's.
// policies are the pages' Permissions-Policy headers, by server (page,
// frames, inner) and path, a header a line; {{FRAMES}} and {{INNER}} in
// them are those servers' origins.
func newWebFrames(t *testing.T, policies map[string]string) *webFrames {
	f := &webFrames{t: t, w: startSandboxedWeb(t)}
	page := func(rw http.ResponseWriter, r *http.Request, server, html string) {
		for _, h := range strings.Split(policies[server+" "+r.URL.Path], "\n") {
			if h != "" {
				rw.Header().Add("Permissions-Policy", strings.NewReplacer("{{FRAMES}}", f.frames, "{{INNER}}", f.inner).Replace(h))
			}
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.NewReplacer("{{FRAMES}}", f.frames, "{{INNER}}", f.inner).Replace(html))
	}
	f.inner = servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) { page(rw, r, "inner", webFramePage) })
	f.frames = servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/outer":
			page(rw, r, "frames", webOuterPage)
			return
		case "/slow":
			time.Sleep(2 * time.Second)
		}
		page(rw, r, "frames", webFramePage)
	})
	f.url = servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/frame":
			page(rw, r, "page", webFramePage)
		case "/made":
			page(rw, r, "page", webMadePage)
		default:
			page(rw, r, "page", webFramesPage)
		}
	})
	f.w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	return f
}

// open loads path of the page's server and waits for its title ready.
func (f *webFrames) open(path, ready string) {
	f.t.Helper()
	f.w.send(map[string]any{"t": "open", "view": 1, "url": f.url + path, "w": 456, "h": 512, "scale": 2})
	f.title(path+" loaded", ready)
}

// title waits for the page's title; a call meanwhile fails the test.
func (f *webFrames) title(what, want string) {
	f.t.Helper()
	f.w.until(60*time.Second, what+": the title "+want, func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			f.t.Fatalf("the page did not load: %s", m.Error)
		}
		if m.T == "call" {
			f.t.Fatalf("%s: %s called from %q (frame %q), want no call", what, m.Cap, m.Origin, m.Frame)
		}
		return m.T == "state" && m.Title == want
	})
}

func (f *webFrames) key(ch string) {
	f.w.send(map[string]any{"t": "key", "view": 1, "key": "text", "text": ch})
}

// call is the next call, which must be location.get (with state or not)
// under the page's origin, from frame ("" for the page itself).
func (f *webFrames) call(what, frame string, state bool) webMsg {
	f.t.Helper()
	m := f.w.until(30*time.Second, what, func(m webMsg) bool { return m.T == "call" })
	var args ui.LocationGetArgs
	_ = json.Unmarshal(m.Args, &args)
	if m.Cap != ui.CapLocationGet || m.Origin != f.url || m.Frame != frame || args.State != state {
		f.t.Fatalf("%s: %s %s from %q (frame %q), want %s state %v from %q (frame %q)", what, m.Cap, m.Args, m.Origin, m.Frame,
			ui.CapLocationGet, state, f.url, frame)
	}
	return m
}

func (f *webFrames) reply(m webMsg, result any, err string) {
	out := map[string]any{"t": "reply", "view": 1, "id": m.ID, "ok": err == ""}
	if err == "" {
		out["result"] = result
	} else {
		out["error"] = err
	}
	f.w.send(out)
}

// A frame has navigator.geolocation when the frames above it let it, as
// browsers decide (allow="geolocation", or the origin of the frame above
// it), and asks for the location under the top page's origin, as browsers
// do; a frame not let have it gets PERMISSION_DENIED and the system hears
// nothing. Before, frames had no bridge.js: their geolocation was WebKit's,
// refused every time, or none.
func TestWebSandboxGeolocationInFrames(t *testing.T) {
	f := openWebFrames(t, nil)
	f.key("1")
	f.reply(f.call("the allowed frame's getCurrentPosition", f.frames, false), webHere, "")
	f.title("the allowed frame's fix", "allowed: at 39.9087,116.3975")
	f.key("2")
	f.title("the frame without allow", "plain: error 1 geolocation is not allowed in this frame by its permissions policy")
	f.key("3")
	f.reply(f.call("the frame of the page's own origin", f.url, false), nil, "permission denied by user")
	f.title("the user's no to the frame of the page's own origin", "own: error 1 permission denied by user")
	f.key("4")
	f.reply(f.call("the frame inside the allowed frame", f.inner, false), webHere, "")
	f.title("the inner frame's fix", "inner: at 39.9087,116.3975")
}

// navigator.permissions.query({name: "geolocation"}) says the system's
// state for the page (location.get's state, nobody asked), in a frame the
// top page's; a status the page holds changes when the page's own request
// learns of the user's answer; a frame not let have the location is denied
// it. Before, it was WebKit's, which never heard of the system's grants.
func TestWebSandboxPermissionsQuery(t *testing.T) {
	f := openWebFrames(t, nil)
	f.key("q")
	f.reply(f.call("the page's permissions.query", "", true), ui.LocationState{State: "prompt"}, "")
	f.title("the state before the user answered", "top: state prompt")
	f.key("l")
	f.reply(f.call("the page's getCurrentPosition", "", false), webHere, "")
	f.title("the status after the user's yes", "top: changed granted")
	f.key("q")
	f.reply(f.call("the page's permissions.query again", "", true), ui.LocationState{State: "granted"}, "")
	f.title("the state after the user's yes", "top: state granted")
	f.key("l")
	f.reply(f.call("the page's getCurrentPosition again", "", false), nil, "permission denied by user")
	f.title("the status after the user's no", "top: changed denied")
	f.key("q")
	f.reply(f.call("the page's permissions.query after the no", "", true), ui.LocationState{State: "denied"}, "")
	f.title("the state after the user's no", "top: state denied")
	f.key("s")
	f.reply(f.call("the allowed frame's permissions.query", f.frames, true), ui.LocationState{State: "granted"}, "")
	f.title("the allowed frame's state, the page's", "allowed: state granted")
	f.key("t")
	f.title("the state in the frame without allow", "plain: state denied")
}

// The top page's Permissions-Policy header is obeyed as browsers obey it:
// geolocation for the origins it names (self, the page's own), each frame
// still needing its allow attribute and passing it on by its own; for
// nobody when it names none, the page included, whose permissions.query
// is then denied. Refused, the frame or page gets PERMISSION_DENIED and the
// system hears nothing. A header that does not parse is no policy. Before,
// only the allow attribute was read.
func TestWebSandboxPermissionsPolicyHeader(t *testing.T) {
	f := openWebFrames(t, map[string]string{
		"page /":     "camera=()\ngeolocation=(self \"{{FRAMES}}\");report-to=kario",
		"page /self": "geolocation=self, camera=*",
		"page /none": "geolocation=()",
		"page /bad":  "geolocation=(self",
	})
	f.key("1")
	f.reply(f.call("the allowed frame of the origin the header names", f.frames, false), webHere, "")
	f.title("its fix", "allowed: at 39.9087,116.3975")
	f.key("4")
	f.reply(f.call("the frame that frame lets have it", f.inner, false), webHere, "")
	f.title("its fix", "inner: at 39.9087,116.3975")
	f.key("g")
	f.reply(f.call("the page, self", "", false), webHere, "")
	f.title("the page's fix", "top: at 39.9087,116.3975")

	f.open("/self", "frames ready /self")
	f.key("1")
	f.title("the allowed frame of an origin the header does not name", "allowed: error 1 "+webNotAllowed)
	f.key("4")
	f.title("the frame inside it", "inner: error 1 "+webNotAllowed)
	f.key("3")
	f.reply(f.call("the frame of the page's own origin", f.url, false), webHere, "")
	f.title("its fix", "own: at 39.9087,116.3975")

	f.open("/none", "frames ready /none")
	f.key("g")
	f.title("the page its header forbids it", "top: error 1 "+webNotAllowed)
	f.key("q")
	f.title("its state", "top: state denied")
	f.key("3")
	f.title("the frame of its own origin", "own: error 1 "+webNotAllowed)

	f.open("/bad", "frames ready /bad")
	f.key("1")
	f.reply(f.call("the allowed frame under a header that does not parse", f.frames, false), webHere, "")
	f.title("its fix", "allowed: at 39.9087,116.3975")
}

// A frame's own Permissions-Policy header is obeyed too: a frame whose
// header names nobody gets PERMISSION_DENIED (and permissions.query
// denied) though the page lets it have the location, and one whose header
// names its frame's origin lets that frame have it. Before, a frame's
// header was not read.
func TestWebSandboxPermissionsPolicyHeaderInFrames(t *testing.T) {
	f := openWebFrames(t, map[string]string{
		"frames /frame": "geolocation=()",
		"frames /outer": "geolocation=(self \"{{INNER}}\")",
	})
	f.key("1")
	f.title("the allowed frame its header forbids it", "allowed: error 1 "+webNotAllowed)
	f.key("s")
	f.title("its state", "allowed: state denied")
	f.key("4")
	f.reply(f.call("the frame the outer frame's header names", f.inner, false), webHere, "")
	f.title("its fix", "inner: at 39.9087,116.3975")
	f.key("3")
	f.reply(f.call("the frame of the page's own origin, without a header", f.url, false), webHere, "")
	f.title("its fix", "own: at 39.9087,116.3975")
}

// The first, empty document of a frame whose page is still loading, which
// has no injected script, gets PERMISSION_DENIED at once when the page
// reaches it through the element; the system hears nothing. A frame a
// script gives no address has an about:blank document with the injected
// scripts, and asks as a frame of the page's origin. A frame in an open
// shadow root is found and asks as any frame; one in a closed shadow root
// cannot be found, so is refused. Before, the empty document had WebKit's
// own geolocation (none on the phone), and the shadow root's frames were
// refused.
func TestWebSandboxGeolocationInMadeAndShadowFrames(t *testing.T) {
	const loading = "error 1 geolocation is not available in a frame that has not loaded"
	f := newWebFrames(t, nil)
	f.open("/made", "made frames ready")
	f.key("w")
	f.title("a loading frame's contentWindow", "window: "+loading)
	f.key("d")
	f.title("a loading frame's contentDocument", "document: "+loading)
	f.key("a")
	f.reply(f.call("a frame given no address", f.url, false), webHere, "")
	f.title("its fix", "blank: at")
	f.key("o")
	f.reply(f.call("the frame in the open shadow root", f.frames, false), webHere, "")
	f.title("its fix", "shadowed: at 39.9087,116.3975")
	f.key("c")
	f.title("the frame in the closed shadow root", "closed: error 1 "+webNotAllowed)
}

// bridge.js tells the broker's refusals and its timeout by their words, and
// call.js's refusal of a frame its permissions policy does not let have
// the location.
func TestWebGeolocationKnowsTheBrokersWords(t *testing.T) {
	js, err := os.ReadFile(filepath.Join("..", "webview", "bridge.js"))
	if err != nil {
		t.Fatal(err)
	}
	broker, err := os.ReadFile("broker.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, words := range []string{"permission denied by user", "permission not declared in manifest"} {
		if !strings.Contains(string(broker), words) || !strings.Contains(string(js), words) {
			t.Errorf("%q: in broker.go %v, in bridge.js %v; want both", words, strings.Contains(string(broker), words), strings.Contains(string(js), words))
		}
	}
	call, err := os.ReadFile(filepath.Join("..", "webview", "call.js"))
	if err != nil {
		t.Fatal(err)
	}
	if words := "by its permissions policy"; !strings.Contains(string(call), words) || !strings.Contains(string(js), words) {
		t.Errorf("%q: in call.js %v, in bridge.js %v; want both", words, strings.Contains(string(call), words), strings.Contains(string(js), words))
	}
	if !strings.Contains(string(js), "'"+ui.ErrLocationTimeout+"'") {
		t.Errorf("bridge.js does not know ui.ErrLocationTimeout (%q)", ui.ErrLocationTimeout)
	}
}
