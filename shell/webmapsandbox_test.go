package shell

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ime"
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

// webPageKeysPage listens for keys on its document, as a game does: it
// takes a keyboard's Page Down, Home and x, lets the others by, and lists
// them in its title, with each scroll of it; it is four screens high. In
// a frame it tells the page above it its title.
const webPageKeysPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario page keys</title>
<body style="margin:0;height:400vh;font:16px sans-serif">
<script>
const got = [];
const say = () => {
  document.title = got.join(' ');
  if (parent !== window) parent.postMessage('Keys ' + document.title, '*');
};
document.addEventListener('keydown', e => {
  if (!e.isTrusted || !['PageDown', 'Home', 'x'].includes(e.key)) return;
  got.push(e.key + ':' + e.keyCode);
  say();
  e.preventDefault();
});
addEventListener('scroll', () => { got.push('scrolled ' + Math.round(scrollY)); say(); });
</script>`

// The page keys phone-webview is given go to a page that holds the keys
// as a keyboard's key presses (isTrusted, the keyCodes a keyboard's have),
// as the characters do: Page Down and Home it takes, and End and Page Up
// it lets by come back to the Shell by their names (unused key), for the
// Shell to scroll, their own scroll prevented: the page does not move
// under them. A page that listens for keys but took none yet has them
// first too, and taking one makes the keys its. Before, phone-webview did
// nothing with these keys.
func TestWebSandboxPageKeysToThePage(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webPageKeysPage)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	state("the page loaded, listening", func(m webMsg) bool {
		return !m.Loading && m.Title == "Kario page keys" && m.Listens && !m.Keys
	})
	key("pagedown")
	state("the page's Page Down", func(m webMsg) bool { return m.Title == "PageDown:34" && m.Keys && !m.Listens })
	webPageKeysLetBy(t, w, "")
}

// webPageKeysLetBy gives webPageKeysPage, which holds the keys and took a
// Page Down, End and Page Up, which it lets by and which come back to the
// Shell, then Home and x, which it takes: its title (after prefix) then
// lists those three alone, no scroll between them.
func webPageKeysLetBy(t *testing.T, w *sandboxedWeb, prefix string) {
	t.Helper()
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	state := webPageState(t, w)
	for _, k := range []string{"end", "pageup"} {
		key(k)
		w.until(30*time.Second, "the "+k+" the page let by", func(m webMsg) bool { return m.T == "unused" && m.Key == k && m.Text == "" })
	}
	time.Sleep(500 * time.Millisecond)
	key("home")
	w.send(map[string]any{"t": "key", "view": 1, "key": "text", "text": "x"})
	want := prefix + "PageDown:34 Home:36 x:88"
	state("the page's Home and x, and no scroll", func(m webMsg) bool { return m.Title == want && m.Keys })
}

// The page keys go to another site's frame that holds the keys for the
// page as they go to a page (bridge.js prevents the scroll of one it lets
// by, in the frame).
func TestWebSandboxPageKeysToAFrame(t *testing.T) {
	w := startSandboxedWeb(t)
	game := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webPageKeysPage)
	})
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario framed</title>
<body style="margin:0"><iframe src="`+game+`/" style="display:block;width:100%;height:75vh;border:0"></iframe>
<script>addEventListener('message', e => { if (typeof e.data === 'string' && e.data.startsWith('Keys ')) document.title = 'Framed: ' + e.data.slice(5); });</script>`)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	state("the framed game loaded, the page listening", func(m webMsg) bool {
		return !m.Loading && m.Title == "Kario framed" && m.Focus == "" && m.Listens && !m.Keys
	})
	w.send(map[string]any{"t": "key", "view": 1, "key": "pagedown"})
	state("the frame's Page Down", func(m webMsg) bool { return m.Title == "Framed: PageDown:34" && m.Keys })
	webPageKeysLetBy(t, w, "Framed: ")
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
		var last []string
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
				s := fmt.Sprintf("title %q, focus %q, keys %v, listens %v, freed %v, loading %v", m.Title, m.Focus, m.Keys, m.Listens, m.Freed, m.Loading)
				if len(last) == 0 || last[len(last)-1] != s {
					last = append(last[max(0, len(last)-7):], s)
				}
			case <-deadline:
				t.Fatalf("no %s in 90s; the last states, the latest last:\n%s", what, strings.Join(last, "\n"))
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

// webEditablePage has two editable regions in a form between two links: an
// empty Comment, and a Reply (a textbox's role) with bold text, a link and
// a picture in it. Its title says what the last input event left in the
// region it came to: its input type, the region's text, and how many of
// the bold text, the link and the picture are still there; Enter in a
// region says so, and the form, sent, Sent.
const webEditablePage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario editable</title>
<body style="margin:8px;font:16px sans-serif">
<p><a href="#top">Top</a>
<form id=f>
<div contenteditable aria-label=Comment style="min-height:40px;border:1px solid #999"></div>
<div contenteditable role=textbox aria-label=Reply style="min-height:40px;border:1px solid #999"><b>Hi</b> <a href="#x">Kario</a><img alt="" width=16 height=16 src="data:image/gif;base64,R0lGODlhAQABAAAAACH5BAEKAAEALAAAAAABAAEAAAICTAEAOw=="></div>
</form>
<p><a href="#end">End</a>
<script>
const named = r => r.getAttribute('aria-label');
document.addEventListener('input', e => {
  const r = e.target;
  document.title = named(r) + ' ' + e.inputType + ': ' + r.innerText.replace(/\u00a0/g, ' ').trim() + ' (' + r.querySelectorAll('b,a,img').length + ' kept)';
});
for (const r of document.querySelectorAll('[contenteditable]')) r.addEventListener('keydown', e => { if (e.key === 'Enter') document.title = 'Enter in ' + named(r); });
document.getElementById('f').addEventListener('submit', e => { e.preventDefault(); document.title = 'Sent'; });
</script>`

// An editable region of the page itself (contenteditable: a comment box, a
// rich-text editor) is a text field as the page's inputs are: ↓ from the
// page's link takes the ring and the focus to the empty Comment, and the
// state says it by its name, of kind text; the Shell's text, Chinese and
// Latin, goes in as typing (the page's input listener hears insertText).
// ↓ goes on to the Reply, whose text the state says; the Shell's text
// added to it, then a character taken off, change its end alone, its bold
// text, link and picture staying; cut back into the link, the picture
// between goes with the text, the bold text and the link stay. ↓ goes
// past it to the page's link, ↑ comes back to it; OK is an Enter key
// press there and sends no form, a region being of many lines, as a text
// area. Back goes back to the page before, and the region is the Shell's
// no more. The state's value_seq keeps docs/14 §5's rules: a region said
// anew is as of the Shell's last text, one that took a text as of that.
// Before, the ring passed both regions by, and the Shell never heard of
// them.
func TestWebSandboxEditableRegion(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/first" {
			fmt.Fprint(rw, `<!doctype html><meta charset=utf-8><title>Kario first</title><body><p>First`)
			return
		}
		fmt.Fprint(rw, webEditablePage)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	value := func(v string, seq int) { w.send(map[string]any{"t": "value", "view": 1, "value": v, "seq": seq}) }
	taken := func(m webMsg, seq uint32) bool { return m.ValueSeq != nil && *m.ValueSeq == seq }
	sent := func(m webMsg) {
		if m.Title == "Sent" {
			t.Fatal("OK in the Reply sent its form")
		}
	}
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/first", "w": 456, "h": 512, "scale": 2})
	state("the first page loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Kario first" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state("the regions' page loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Kario editable" && m.CanBack })
	key("down")
	state("the ring on the page's first link", func(m webMsg) bool { return m.Focus == "Top" && m.Edit == "" })
	key("down")
	state("the empty Comment, the system input method's", func(m webMsg) bool {
		return m.Focus == "Comment" && m.Edit == "text" && m.Value == ""
	})
	const typed = "\u952e\u76d8 kario"
	value(typed, 1)
	state("the text typed into the Comment", func(m webMsg) bool {
		return m.Title == "Comment insertText: "+typed+" (0 kept)" && m.Edit == "text" && m.Value == typed && taken(m, 1)
	})
	key("down")
	state("↓ to the Reply, with its text", func(m webMsg) bool {
		return m.Focus == "Reply" && m.Edit == "text" && m.Value == "Hi Kario" && taken(m, 1)
	})
	value("Hi Kario "+typed, 2)
	state("the text typed at the Reply's end, its bold text, link and picture kept", func(m webMsg) bool {
		return m.Title == "Reply insertText: Hi Kario "+typed+" (3 kept)" && m.Value == "Hi Kario "+typed && taken(m, 2)
	})
	const cut = "Hi Kario \u952e\u76d8 kari"
	value(cut, 3)
	state("a character taken off the Reply's end, the rest kept", func(m webMsg) bool {
		return strings.HasPrefix(m.Title, "Reply delete") && strings.HasSuffix(m.Title, ": "+cut+" (3 kept)") && m.Value == cut && taken(m, 3)
	})
	value("Hi Kari", 4)
	state("the Reply cut back into its link, the picture in between going, its bold text and link kept", func(m webMsg) bool {
		return strings.HasPrefix(m.Title, "Reply delete") && strings.HasSuffix(m.Title, ": Hi Kari (2 kept)") && m.Value == "Hi Kari" && taken(m, 4)
	})
	key("down")
	state("↓ past the Reply to the page's link", func(m webMsg) bool { return m.Focus == "End" && m.Edit == "" })
	key("up")
	state("↑ back to the Reply", func(m webMsg) bool { return m.Focus == "Reply" && m.Edit == "text" && m.Value == "Hi Kari" })
	w.send(map[string]any{"t": "submit", "view": 1})
	state("OK, an Enter key press in the Reply", func(m webMsg) bool { sent(m); return m.Title == "Enter in Reply" && m.Edit == "text" })
	key("down")
	state("↓ to the page's link, the form not sent", func(m webMsg) bool { sent(m); return m.Focus == "End" && m.Title == "Enter in Reply" })
	key("up")
	state("↑ back to the Reply again", func(m webMsg) bool { sent(m); return m.Focus == "Reply" && m.Edit == "text" })
	w.send(map[string]any{"t": "back", "view": 1})
	state("Back went back, no field the Shell's", func(m webMsg) bool {
		return !m.Loading && m.Title == "Kario first" && m.Edit == "" && m.Focus == ""
	})
}

// webChatPage is a chat's: its script gives its message box, an editable
// region, the focus as the page is parsed; its title says the box's text.
const webChatPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario chat</title>
<body style="margin:8px;font:16px sans-serif">
<p><a href="#top">Top</a>
<div id=box contenteditable aria-label=Message style="min-height:40px;border:1px solid #999"></div>
<p><a href="#send">Send</a>
<script>
const box = document.getElementById('box');
box.addEventListener('input', () => { document.title = 'Message: ' + box.innerText.trim(); });
box.focus();
</script>`

// An editable region the page's own script focuses (a chat's message box)
// is the Shell's with no key pressed, and has the ring: the Shell's text
// goes into it, and ↓ goes on from it to the link under it. Before, the
// Shell never heard of it, and the keypad typed nothing into it.
func TestWebSandboxFocusedEditableRegion(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webChatPage)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	state := webPageState(t, w)
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state("the message box the page's script focused, the system input method's", func(m webMsg) bool {
		return !m.Loading && m.Focus == "Message" && m.Edit == "text" && m.Value == ""
	})
	w.send(map[string]any{"t": "value", "view": 1, "value": "\u4f60\u597d", "seq": 1})
	state("the text in the message box", func(m webMsg) bool {
		return m.Title == "Message: \u4f60\u597d" && m.Edit == "text" && m.Value == "\u4f60\u597d"
	})
	w.send(map[string]any{"t": "key", "view": 1, "key": "down"})
	state("↓ from the box to the link under it", func(m webMsg) bool { return m.Focus == "Send" && m.Edit == "" })
}

// webShell is the Shell on the 6T (webFieldRig: its full keyboard on the
// screen, pinyin) with the sandboxed page in w's view 1 as its web node's:
// the texts it sets in the page's field go on to w, and w's states come
// back to it as its phone-webview's would.
type webShell struct {
	*webFieldRig
	w *sandboxedWeb
}

func newWebShell(t *testing.T, w *sandboxedWeb, url string) *webShell {
	t.Helper()
	page := ui.Screen{ID: "page", Title: "Page", Body: []ui.Node{{Kind: ui.KindWeb, ID: "web", Src: url}}}
	r := webFieldRigWith(t, keypadRig(t), page)
	r.pictured()
	return &webShell{r, w}
}

// press taps keys on the Shell's keyboard and gives the page the texts the
// Shell set in its field meanwhile, which it says, and its OK.
func (s *webShell) press(keys ...string) []string {
	s.t.Helper()
	s.keys(keys...)
	var texts []string
	for _, raw := range s.sent() {
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) != nil || m["t"] != "value" && m["t"] != "submit" {
			continue
		}
		if m["t"] == "value" {
			texts = append(texts, fmt.Sprint(m["value"]))
		}
		m["view"] = 1
		s.w.send(m)
	}
	return texts
}

// until waits for the page's state ok says, each state on the way going to
// the Shell, and says the last it saw if none comes in 30 s.
func (s *webShell) until(what string, ok func(webMsg) bool) webMsg {
	s.t.Helper()
	last := "none"
	deadline := time.After(30 * time.Second)
	for {
		select {
		case m, open := <-s.w.msgs:
			if !open {
				s.t.Fatalf("phone-webview ended while waiting for %s", what)
			}
			if m.T != "state" {
				continue
			}
			if m.Error != "" {
				s.t.Fatalf("the page did not load: %s", m.Error)
			}
			s.state(m)
			if ok(m) {
				return m
			}
			last = fmt.Sprintf("title %q, focus %q, edit %q, value %q as of %s", m.Title, m.Focus, m.Edit, m.Value, seqText(m.ValueSeq))
		case <-deadline:
			s.t.Fatalf("no %s in 30s; the last state: %s; the Shell's copy of the field: %q", what, last, s.mirror())
		}
	}
}

// mirror is the Shell's copy of the text of the page's field.
func (s *webShell) mirror() (v string) {
	s.do(func() { v = s.wv.value })
	return v
}

// webLatePage's region (Late) is an editor of the page's own that does the
// editing itself, as rich-text editors do: it cancels each beforeinput and
// makes the change in its own text {{WAIT}} ms later (0: in the next
// frame; below 0: never, refusing it), then shows that text. Its title
// counts the changes it made and says its text; its script gives it the
// focus.
const webLatePage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Late 0:</title>
<body style="margin:8px;font:16px sans-serif">
<div id=box contenteditable aria-label=Late style="min-height:40px;border:1px solid #999;white-space:pre-wrap"></div>
<p><a href="#end">End</a>
<script>
const box = document.getElementById('box'), wait = {{WAIT}};
let text = '', made = 0;
const at = (node, offset) => { const r = document.createRange(); r.setStart(box, 0); r.setEnd(node, offset); return r.toString().length; };
const later = f => wait < 0 ? 0 : wait ? setTimeout(f, wait) : requestAnimationFrame(f);
box.addEventListener('beforeinput', e => {
  e.preventDefault();
  const r = e.getTargetRanges()[0] || getSelection().getRangeAt(0);
  let from = at(r.startContainer, r.startOffset);
  const to = at(r.endContainer, r.endOffset), data = e.data || '';
  if (from === to && e.inputType === 'deleteContentBackward') from = Math.max(0, from - 1);
  later(() => {
    text = text.slice(0, from) + data + text.slice(to);
    box.textContent = text;
    getSelection().collapse(box, box.childNodes.length);
    document.title = 'Late ' + ++made + ': ' + text;
  });
});
box.focus();
</script>`

// webLate opens webLatePage making its changes wait ms later in a
// sandboxed web view, the Shell on the 6T typing into it, once its editor
// has the focus.
func webLate(t *testing.T, wait string) (*sandboxedWeb, *webShell) {
	t.Helper()
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.ReplaceAll(webLatePage, "{{WAIT}}", wait))
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	s := newWebShell(t, w, url+"/")
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	s.until("the editor the page's script focused, the system input method's", func(m webMsg) bool {
		return !m.Loading && m.Focus == "Late" && m.Edit == "text" && m.Value == ""
	})
	return w, s
}

// An editor of the page's own that makes each change itself later than
// the editing command, in the next frame or a timer's 50 ms on (as one
// that applies its own transactions): the Shell, typing pinyin on its
// keyboard, gives it nihao, then zhongguo after it, then a Backspace; the
// editor has each as typed, and the Shell's copy of its text stays what
// was typed, the page saying the region's text once the editor made the
// change. ↓ past it and ↑ back, the page says the text the editor has.
// One that refuses the change (never makes it) is said with its own text,
// unchanged, but not before half a second (call.js's SETTLE) went by
// waiting for it; the Shell follows it, its next word going into the
// empty region alone. Before, the page said the region's text a task
// after the command, the editor's old text, and the Shell took it for the
// text it had set: its copy went back to empty, and its next word went in
// over the one before (the editor had zhongguo alone, not nihao zhongguo).
func TestWebSandboxLateEditor(t *testing.T) {
	if !alone(t) {
		return
	}
	const nihao, zhongguo = "\u4f60\u597d", "\u4e2d\u56fd"
	for _, c := range []struct{ name, wait string }{{"frame", "0"}, {"timer", "50"}} {
		t.Run(c.name, func(t *testing.T) {
			w, s := webLate(t, c.wait)
			for i, step := range []struct {
				keys []string
				text string
			}{
				{[]string{"n", "i", "h", "a", "o", keySpace}, nihao},
				{[]string{"z", "h", "o", "n", "g", "g", "u", "o", keySpace}, nihao + zhongguo},
				{[]string{KeyBackspace}, nihao + "\u4e2d"},
			} {
				sent := s.press(step.keys...)
				made := fmt.Sprintf("Late %d:", i+1)
				m := s.until("the editor's change "+made, func(m webMsg) bool { return strings.HasPrefix(m.Title, made) })
				if m.Title != made+" "+step.text {
					t.Fatalf("%q typed: the Shell set %q, the editor has %q; want %q", step.keys, sent, m.Title, made+" "+step.text)
				}
				if got := s.mirror(); got != step.text {
					t.Errorf("%q typed, the editor having %q: the Shell's copy of its text is %q", step.keys, step.text, got)
				}
			}
			w.send(map[string]any{"t": "key", "view": 1, "key": "down"})
			s.until("↓ past the editor to the link", func(m webMsg) bool { return m.Focus == "End" && m.Edit == "" })
			w.send(map[string]any{"t": "key", "view": 1, "key": "up"})
			s.until("↑ back to the editor, with the text it has", func(m webMsg) bool {
				return m.Focus == "Late" && m.Edit == "text" && m.Value == nihao+"\u4e2d"
			})
		})
	}
	t.Run("refused", func(t *testing.T) {
		_, s := webLate(t, "-1")
		for _, step := range []struct {
			keys []string
			seq  uint32
		}{
			{[]string{"n", "i", "h", "a", "o", keySpace}, 1},
			{[]string{"z", "h", "o", "n", "g", "g", "u", "o", keySpace}, 2},
		} {
			sent := s.press(step.keys...)
			start := time.Now()
			m := s.until("the refusing editor said with its own text", func(m webMsg) bool { return m.ValueSeq != nil && *m.ValueSeq == step.seq })
			if took := time.Since(start); m.Value != "" || m.Title != "Late 0:" || took < 400*time.Millisecond {
				t.Errorf("%q typed, the Shell setting %q: the page said the editor's text %q (title %q) %v on, want empty, unchanged, after the wait for it",
					step.keys, sent, m.Value, m.Title, took.Round(time.Millisecond))
			}
			if got := s.mirror(); got != "" {
				t.Errorf("%q typed, the editor refusing it: the Shell's copy of its text is %q", step.keys, got)
			}
		}
	})
}

// quillCore is Quill 2.0.3's core build, as its npm package has it
// (testdata/quill: its licence, BSD-3-Clause, beside it).
//
//go:embed testdata/quill/quill.core.js
var quillCore string

// webQuillPage has a Quill editor named Note with Quill's own bold format
// (formats/bold.js, not in the core build), holding a bold Hi and a plain
// " there". Its title says the editor's text and its bold parts as Quill's
// model has them, after each change; its script gives it the focus.
const webQuillPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario Quill</title>
<style>.ql-editor{white-space:pre-wrap;min-height:40px;border:1px solid #999}</style>
<body style="margin:8px;font:16px sans-serif">
<div id=editor></div>
<p><a href="#end">End</a>
<script src="/quill.js"></script>
<script>
class Bold extends Quill.import('blots/inline') {
  static formats() { return true; }
  optimize(context) {
    super.optimize(context);
    if (this.domNode.tagName !== this.statics.tagName[0]) this.replaceWith(this.statics.blotName);
  }
}
Bold.blotName = 'bold';
Bold.tagName = ['STRONG', 'B'];
Quill.register(Bold);
const quill = new Quill('#editor');
quill.root.setAttribute('aria-label', 'Note');
const said = () => {
  const bold = quill.getContents().ops.filter(o => o.attributes && o.attributes.bold).map(o => o.insert);
  document.title = 'Note: ' + quill.getText().replace(/\n$/, '') + ' (bold ' + bold.join('|') + ')';
};
quill.on('text-change', said);
quill.setContents([{ insert: 'Hi', attributes: { bold: true } }, { insert: ' there\n' }]);
quill.focus();
</script>`

// A real rich-text editor, Quill (2.0.3), is a text field of the system
// input method's: its region, focused by the page's script, says Quill's
// text; the Shell, typing pinyin on its keyboard, gives it nihao, then
// zhongguo after it, then a Backspace, and Quill's own model has each as typed, the
// bold Hi before them still bold, the Shell's copy of the text the same.
// ↓ past it and ↑ back, the page says the text Quill has.
func TestWebSandboxQuillEditor(t *testing.T) {
	if !alone(t) {
		return
	}
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/quill.js" {
			rw.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(rw, quillCore)
			return
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webQuillPage)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	s := newWebShell(t, w, url+"/")
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	const there, nihao, zhongguo = "Hi there", "\u4f60\u597d", "\u4e2d\u56fd"
	s.until("Quill's editor, focused, the system input method's", func(m webMsg) bool {
		return !m.Loading && m.Title == "Note: "+there+" (bold Hi)" && m.Focus == "Note" && m.Edit == "text" && m.Value == there
	})
	for _, step := range []struct {
		keys []string
		text string
	}{
		{[]string{"n", "i", "h", "a", "o", keySpace}, there + nihao},
		{[]string{"z", "h", "o", "n", "g", "g", "u", "o", keySpace}, there + nihao + zhongguo},
		{[]string{KeyBackspace}, there + nihao + "\u4e2d"},
	} {
		sent := s.press(step.keys...)
		if len(sent) != 1 || sent[0] != step.text {
			t.Fatalf("%q typed: the Shell set %q, want %q", step.keys, sent, step.text)
		}
		want := "Note: " + step.text + " (bold Hi)"
		s.until(fmt.Sprintf("Quill's model with %q, Hi still bold", step.text), func(m webMsg) bool { return m.Title == want })
		if got := s.mirror(); got != step.text {
			t.Errorf("%q typed, Quill having %q: the Shell's copy of its text is %q", step.keys, step.text, got)
		}
	}
	w.send(map[string]any{"t": "key", "view": 1, "key": "down"})
	s.until("↓ past the editor to the link", func(m webMsg) bool { return m.Focus == "End" && m.Edit == "" })
	w.send(map[string]any{"t": "key", "view": 1, "key": "up"})
	s.until("↑ back to the editor, with the text Quill has", func(m webMsg) bool {
		return m.Focus == "Note" && m.Edit == "text" && m.Value == there+nihao+"\u4e2d"
	})
}

// webChatBoxPage is a chat's: its message box ({{BOX}}, named Message)
// sends its text on Enter (OK) and is emptied {{WAIT}} ms later, or, below
// 0, once the page's server took the message, as a chat's once its
// message went. Its title (in a frame, the page's above it) says what the
// box has as it is typed into, then counts the messages sent and says the
// last; in the page itself, its script gives the box the focus.
const webChatBoxPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Chat 0:</title>
<body style="margin:8px;font:16px sans-serif">
{{BOX}}
<p><a href="#end">End</a>
<script>
const box = document.getElementById('box'), wait = {{WAIT}};
const tell = t => { if (window === top) document.title = t; else parent.postMessage(t, '*'); };
const text = () => box.isContentEditable ? box.innerText.trim() : box.value;
let sent = 0;
box.addEventListener('input', () => tell('Typing: ' + text()));
box.addEventListener('keydown', e => {
  if (e.key !== 'Enter') return;
  e.preventDefault();
  const said = text();
  const done = () => {
    if (box.isContentEditable) box.textContent = ''; else box.value = '';
    tell('Chat ' + ++sent + ': ' + said);
  };
  if (wait < 0) fetch('/send', { method: 'POST', body: said }).then(done);
  else setTimeout(done, wait);
});
if (window === top) box.focus();
</script>`

// webChatBoxPage's boxes: an editable region, a text area, an input.
const (
	webChatRegion = `<div id=box contenteditable aria-label=Message style="min-height:40px;border:1px solid #999"></div>`
	webChatArea   = `<textarea id=box aria-label=Message rows=3 style="width:90%"></textarea>`
	webChatInput  = `<input id=box aria-label=Message style="width:90%">`
)

// webChatFramePage holds {{FRAME}}, another site's chat box, under a
// link, and says in its title what the frame tells it.
const webChatFramePage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Chat 0:</title>
<body style="margin:0;font:16px sans-serif">
<p style="margin:8px"><a href="#top">Top</a>
<iframe src="{{FRAME}}" style="display:block;width:100%;height:130px;border:0"></iframe>
<script>
addEventListener('message', e => { if (typeof e.data === 'string' && /^(Chat|Typing)/.test(e.data)) document.title = e.data; });
</script>`

// webChatBox is webChatBoxPage with box, emptied wait ms after OK.
func webChatBox(box, wait string) string {
	return strings.NewReplacer("{{BOX}}", box, "{{WAIT}}", wait).Replace(webChatBoxPage)
}

// serveChat serves page at / of a server of its own, which takes the
// messages sent at /send; it is that server's address.
func serveChat(t *testing.T, page string) string {
	return servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/send" {
			rw.WriteHeader(http.StatusNoContent)
			return
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, page)
	})
}

// webChatShell opens the page at url in a sandboxed web view, the Shell on
// the 6T typing into it, the Shell's log from then on in logged.
func webChatShell(t *testing.T, url string) (w *sandboxedWeb, s *webShell, logged *syncBuffer) {
	t.Helper()
	w = startSandboxedWeb(t)
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	s = newWebShell(t, w, url+"/")
	logged = &syncBuffer{}
	s.do(func() { s.c.log.SetOutput(io.MultiWriter(s.c.log.Writer(), logged)) })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	return w, s, logged
}

// webChatFocused waits for the empty chat box the page's script focused.
func webChatFocused(s *webShell) {
	s.t.Helper()
	s.until("the empty box the page's script focused, the system input method's", func(m webMsg) bool {
		return !m.Loading && m.Focus == "Message" && m.Edit == "text" && m.Value == ""
	})
}

// webOwnFollowed is the Shell's log line for a state that said its text
// was the page's own change, which the Shell took.
const webOwnFollowed = "the page changed its text field's text itself; the Shell follows"

// webSendAndEmpty types nihao into the chat box with the focus and sends
// it with OK; the page empties the box (how: when), and the Shell's copy
// of it is empty once the page said so, as its own; ni typed next goes in
// alone, the message sent not before it.
func webSendAndEmpty(t *testing.T, s *webShell, logged *syncBuffer, how string) {
	t.Helper()
	const nihao = "\u4f60\u597d"
	if sent := s.press("n", "i", "h", "a", "o", keySpace); !slices.Equal(sent, []string{nihao}) {
		t.Fatalf("nihao typed: the Shell set %q, want %q", sent, nihao)
	}
	s.until("the message in the box", func(m webMsg) bool { return m.Title == "Typing: "+nihao })
	s.press(KeyEnter)
	s.until("the box emptied "+how+", said as the page's own", func(m webMsg) bool {
		return m.Title == "Chat 1: "+nihao && m.Value == ""
	})
	if got := s.mirror(); got != "" {
		t.Fatalf("the page emptied its box %s: the Shell's copy of it is %q", how, got)
	}
	s.press("n", "i")
	cands := s.candidates()
	if len(cands) == 0 {
		t.Fatal("ni typed: no candidates")
	}
	if sent := s.press(keySpace); !slices.Equal(sent, []string{cands[0]}) {
		t.Errorf("ni typed into the box the page emptied %s: the Shell set %q, want %q alone", how, sent, cands[0])
	}
	s.until("ni's word alone in the box", func(m webMsg) bool { return m.Title == "Typing: "+cands[0] })
	if !strings.Contains(logged.String(), webOwnFollowed) {
		t.Errorf("the Shell did not log the page's own change (the state did not say it was):\n%s", logged)
	}
}

// A chat's message box, an editable region, that the page empties once
// its server took the message OK sent (a task after OK at the earliest,
// once the page's fetch came back): the Shell's copy of it is empty once
// the page said so, as its own change, and ni typed next goes in alone.
// Before, the page said its box a task after OK, still with the message,
// and nothing more until the focus moved: the Shell kept the message, and
// the next word went in after it, the message back in the box.
func TestWebSandboxChatBoxEmptiedAfterOK(t *testing.T) {
	if !alone(t) {
		return
	}
	_, s, logged := webChatShell(t, serveChat(t, webChatBox(webChatRegion, "-1")))
	webChatFocused(s)
	webSendAndEmpty(t, s, logged, "once the server took the message")
}

// A chat's message box, a text area, that the page empties 300 ms after
// OK (as one that waits on a timer): followed as the region is. Before,
// the page said its box two frames after OK, still with the message, and
// nothing after it.
func TestWebSandboxChatBoxEmptiedOnATimer(t *testing.T) {
	if !alone(t) {
		return
	}
	_, s, logged := webChatShell(t, serveChat(t, webChatBox(webChatArea, "300")))
	webChatFocused(s)
	webSendAndEmpty(t, s, logged, "300 ms after OK")
}

// webAutocorrectPage's message box, an input its script focuses, puts the
// right word in place of a wrong last one as it is typed (teh, then a
// space: the), as a page's autocorrect does, in its input listener; its
// title says the box's text after each change, in brackets (a title's
// spaces at its end do not count).
const webAutocorrectPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Typed: []</title>
<body style="margin:8px;font:16px sans-serif">
<input id=box aria-label=Message style="width:90%">
<p><a href="#end">End</a>
<script>
const box = document.getElementById('box');
box.addEventListener('input', () => {
  const v = box.value.replace(/\bteh $/, 'the ');
  if (v !== box.value) box.value = v;
  document.title = 'Typed: [' + box.value + ']';
});
box.focus();
</script>`

// A page's autocorrect that puts its word in place of the last one typed,
// in its input listener as the Shell's text goes in: the Shell's copy has
// the page's word, said as the page's own, and the next word typed goes
// in after it. Before, the page said nothing of it until the focus moved,
// and the Shell's next text put the wrong word back.
func TestWebSandboxAutocorrectedWord(t *testing.T) {
	if !alone(t) {
		return
	}
	_, s, logged := webChatShell(t, serveChat(t, webAutocorrectPage))
	webChatFocused(s)
	s.do(func() { s.c.SetIMEMode(string(ime.En)) })
	if sent := s.press("t", "e", "h", keySpace); !slices.Equal(sent, []string{"teh "}) {
		t.Fatalf("teh and a space typed in English: the Shell set %q", sent)
	}
	s.until("the page's word in place of teh, said as its own", func(m webMsg) bool { return m.Title == "Typed: [the ]" && m.Value == "the " })
	if got := s.mirror(); got != "the " {
		t.Fatalf("the page put the in place of teh: the Shell's copy of its box is %q", got)
	}
	if sent := s.press("c", "a", "t", keySpace); !slices.Equal(sent, []string{"the cat "}) {
		t.Errorf("cat and a space typed after the page's word: the Shell set %q, want \"the cat \"", sent)
	}
	s.until("the next word after the page's", func(m webMsg) bool { return m.Title == "Typed: [the cat ]" })
	if !strings.Contains(logged.String(), webOwnFollowed) {
		t.Errorf("the Shell did not log the page's own change (the state did not say it was):\n%s", logged)
	}
}

// A chat's box, an editable region, that the page empties a second after
// OK, while the next word's pinyin is being typed (ni, its candidates up,
// none chosen): the Shell's copy of the box is empty once the page said
// so, as its own; the pinyin and its candidates stay as they were, and
// the candidate chosen goes into the emptied box alone. Before, the Shell
// never heard of the box emptied, and the word went in after the message.
func TestWebSandboxChatBoxEmptiedWhileComposing(t *testing.T) {
	if !alone(t) {
		return
	}
	_, s, logged := webChatShell(t, serveChat(t, webChatBox(webChatRegion, "1000")))
	webChatFocused(s)
	const nihao = "\u4f60\u597d"
	if sent := s.press("n", "i", "h", "a", "o", keySpace); !slices.Equal(sent, []string{nihao}) {
		t.Fatalf("nihao typed: the Shell set %q, want %q", sent, nihao)
	}
	s.until("the message in the box", func(m webMsg) bool { return m.Title == "Typing: "+nihao })
	s.press(KeyEnter)
	s.press("n", "i")
	cands := s.candidates()
	if !s.composing() || len(cands) == 0 || s.mirror() != nihao {
		t.Fatalf("ni typed right after OK: composing %v, candidates %q, the Shell's copy %q; want ni composing, the message not yet emptied",
			s.composing(), cands, s.mirror())
	}
	s.until("the box emptied a second after OK, said as the page's own", func(m webMsg) bool {
		return m.Title == "Chat 1: "+nihao && m.Value == ""
	})
	if got := s.mirror(); got != "" {
		t.Fatalf("the page emptied its box while ni was composed: the Shell's copy of it is %q", got)
	}
	if got := s.candidates(); !s.composing() || !slices.Equal(got, cands) {
		t.Fatalf("the page emptied its box while ni was composed: composing %v, candidates %q, want ni's %q as they were", s.composing(), got, cands)
	}
	if sent := s.press(keySpace); !slices.Equal(sent, []string{cands[0]}) {
		t.Errorf("ni's first candidate chosen after the page emptied its box: the Shell set %q, want %q alone", sent, cands[0])
	}
	s.until("ni's word alone in the box", func(m webMsg) bool { return m.Title == "Typing: "+cands[0] })
	if !strings.Contains(logged.String(), webOwnFollowed) {
		t.Errorf("the Shell did not log the page's own change (the state did not say it was):\n%s", logged)
	}
}

// A chat box, an input, that the page empties 300 ms after OK is followed
// in another site's frame (call.js says it) as in the page itself (nav.js
// does). Before, neither said it until the focus moved.
func TestWebSandboxChatBoxEmptiedInFrameAndPage(t *testing.T) {
	if !alone(t) {
		return
	}
	t.Run("frame", func(t *testing.T) {
		frame := serveChat(t, webChatBox(webChatInput, "300"))
		w, s, logged := webChatShell(t, serveChat(t, strings.ReplaceAll(webChatFramePage, "{{FRAME}}", frame+"/")))
		s.until("the page with the frame loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Chat 0:" })
		w.send(map[string]any{"t": "key", "view": 1, "key": "down"})
		s.until("the ring on the page's link", func(m webMsg) bool { return m.Focus == "Top" && m.Edit == "" })
		w.send(map[string]any{"t": "key", "view": 1, "key": "down"})
		s.until("the frame's chat box, the system input method's", func(m webMsg) bool {
			return m.Focus == "Message" && m.Edit == "text" && m.Value == ""
		})
		webSendAndEmpty(t, s, logged, "in the frame 300 ms after OK")
	})
	t.Run("page", func(t *testing.T) {
		_, s, logged := webChatShell(t, serveChat(t, webChatBox(webChatInput, "300")))
		webChatFocused(s)
		webSendAndEmpty(t, s, logged, "300 ms after OK")
	})
}

// webTickerPage's box ({{BOX}}, named Message), focused by its script, has
// its text rewritten every animation frame, as a clock's or a counter's.
const webTickerPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Ticker</title>
<body style="margin:8px;font:16px sans-serif">
{{BOX}}
<script>
const box = document.getElementById('box');
let n = 0;
const tick = () => {
  const t = 'tick ' + ++n;
  if (box.isContentEditable) box.textContent = t; else box.value = t;
  requestAnimationFrame(tick);
};
box.focus();
requestAnimationFrame(tick);
</script>`

// A page that rewrites its focused field every frame (a clock, a counter)
// has its changes said at most every 200 ms (call.js's and nav.js's PACE),
// an editable region's and an input's alike: over two seconds the Shell
// hears of a few, not of 120, its copy following the page's. Before, it
// heard of none.
func TestWebSandboxFieldRewrittenEveryFrame(t *testing.T) {
	if !alone(t) {
		return
	}
	for _, c := range []struct{ name, box string }{{"region", webChatRegion}, {"input", webChatInput}} {
		t.Run(c.name, func(t *testing.T) {
			_, s, _ := webChatShell(t, serveChat(t, strings.ReplaceAll(webTickerPage, "{{BOX}}", c.box)))
			s.until("the box the page's script focused, ticking", func(m webMsg) bool {
				return !m.Loading && m.Focus == "Message" && m.Edit == "text"
			})
			n, last := 0, ""
			window := time.After(2 * time.Second)
		watch:
			for {
				select {
				case m, open := <-s.w.msgs:
					if !open {
						t.Fatal("phone-webview ended")
					}
					if m.T != "state" {
						continue
					}
					s.state(m)
					n++
					last = m.Value
				case <-window:
					break watch
				}
			}
			t.Logf("over two seconds of the page rewriting its box every frame, phone-webview said %d states", n)
			if n < 4 || n > 13 {
				t.Errorf("over two seconds of the page rewriting its box every frame, phone-webview said %d states (the last with %q), want 4 to 13", n, last)
			}
			if got := s.mirror(); !strings.HasPrefix(got, "tick ") || got != last {
				t.Errorf("the Shell's copy of the box is %q, the page's last said %q", got, last)
			}
		})
	}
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

// webLinksFrame, another site's page for a frame, has a list of links, a
// row of two buttons laid out right to left (Accept shows left of Reject,
// after it in the page's order) and a list box. It tells the page above
// it what was pressed and chosen, and ready with its address once it
// loaded; its links go to pages of its own.
const webLinksFrame = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Links</title>
<body style="margin:8px;font:16px sans-serif">
<p style="margin:0 0 8px"><a href="/one">One</a>
<p style="margin:0 0 8px"><a href="/two">Two</a>
<p style="margin:0 0 8px"><a href="/three">Three</a>
<p style="margin:0 0 8px;display:flex;flex-direction:row-reverse;justify-content:flex-end;gap:12px"><button>Reject</button><button>Accept</button>
<p style="margin:0"><select aria-label=Size><option>S<option selected>M<option>L</select>
<script>
const tell = s => parent.postMessage('Links: ' + s, '*');
for (const b of document.querySelectorAll('button')) b.addEventListener('click', () => tell('pressed ' + b.textContent));
document.querySelector('select').addEventListener('change', e => tell('size ' + e.target.value));
addEventListener('load', () => setTimeout(() => tell('ready ' + location.pathname), 0));
</script>`

// webLinksPage holds {{FRAME}} between two links, and says in its title
// what the frame (or the one inside it) tells it.
const webLinksPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario framed links</title>
<body style="margin:0;font:16px sans-serif">
<p style="margin:8px"><a href="#top">Top</a>
<iframe src="{{FRAME}}" style="display:block;width:100%;height:160px;border:0"></iframe>
<p style="margin:8px"><a href="#end">End</a>
<script>
addEventListener('message', e => { if (typeof e.data === 'string' && /^(Links|Inner): /.test(e.data)) document.title = 'Framed ' + e.data; });
</script>`

// webRingBox waits for the view's frames to show Kario's focus ring
// (nav.js's and bridge.js's colour) where ok says, and gives its box in
// the surface's pixels.
func webRingBox(t *testing.T, w *sandboxedWeb, what string, ok func(x0, y0, x1, y1 int) bool) [4]int {
	t.Helper()
	ring, box := [3]byte{0x4c, 0xa3, 0xff}, [4]int{}
	for deadline := time.Now().Add(10 * time.Second); ; {
		if f := w.surface(1).Latest(); f != nil {
			x0, y0, x1, y1 := colourBox(f, ring)
			if box = [4]int{x0, y0, x1, y1}; x1 > x0 && ok(x0, y0, x1, y1) {
				return box
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no ring %s in 10s; the ring's colour last showed in %v (x0, y0, x1, y1; none: x0 past x1)", what, box)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// The links, buttons and list box in another site's frame are stops of
// the ring as the page's own are: ↓ from the page's link goes into the
// frame and through them, the ring drawn round each in the frame (WebKit
// draws none there), and the Shell names each; ← and → go by place, not by
// the page's order; OK presses a button, opens the list box as the
// system's menu, whose choice the frame gets, and follows a link in the
// frame; ↓ past the last leaves the frame for the page's link under it,
// ↑ comes back to the last, and ↑ past the first leaves for the link above
// it. Before, the ring passed the frame by: it had no text field.
func TestWebSandboxFramedLinks(t *testing.T) {
	w := startSandboxedWeb(t)
	frame := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webLinksFrame)
	})
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.ReplaceAll(webLinksPage, "{{FRAME}}", frame+"/"))
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	at := func(what, focus string) {
		t.Helper()
		state(what, func(m webMsg) bool { return m.Focus == focus && m.Edit == "" })
	}
	state("the framed links loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Framed Links: ready /" })
	key("down")
	at("the ring on the page's first link", "Top")
	top := webRingBox(t, w, "round the page's first link", func(x0, y0, x1, y1 int) bool { return x1-x0 < 228 })
	key("down")
	at("↓ into the frame, to its first link", "One")
	// Round the link alone, not the frame, which is nearly the surface's
	// width (456).
	one := webRingBox(t, w, "round the frame's first link, under the page's", func(x0, y0, x1, y1 int) bool {
		return y0 > (top[1]+top[3])/2 && x1-x0 < 228
	})
	key("down")
	at("↓ to the frame's second link", "Two")
	webRingBox(t, w, "round the frame's second link, under the first's", func(x0, y0, x1, y1 int) bool {
		return y0 > one[1]+30 && x1-x0 < 228
	})
	key("down")
	at("↓ to the frame's third link", "Three")
	key("down")
	at("↓ to the row's left button, the second in the page's order", "Accept")
	key("right")
	at("→ to the button right of it", "Reject")
	key("enter")
	state("OK pressed Reject", func(m webMsg) bool { return m.Title == "Framed Links: pressed Reject" && m.Focus == "Reject" })
	key("left")
	at("← back to Accept", "Accept")
	key("enter")
	state("OK pressed Accept", func(m webMsg) bool { return m.Title == "Framed Links: pressed Accept" && m.Focus == "Accept" })
	key("down")
	at("↓ to the frame's list box", "Size: M")
	key("enter")
	menu := w.until(30*time.Second, "the frame's list box as the system's menu", func(m webMsg) bool { return m.T == "menu" })
	if len(menu.Items) != 3 || menu.Items[2].Label != "L" || !menu.Items[1].Selected {
		t.Fatalf("the list box's menu: %+v, want S, M (chosen), L", menu.Items)
	}
	w.send(map[string]any{"t": "choose", "view": 1, "id": menu.ID, "index": 2})
	state("the frame got the choice", func(m webMsg) bool { return m.Title == "Framed Links: size L" && m.Focus == "Size: L" })
	key("down")
	at("↓ past the frame's last stop to the page's link under it", "End")
	key("up")
	at("↑ back to the frame's last stop", "Size: L")
	for _, want := range []string{"Accept", "Three", "Two", "One"} {
		key("up")
		at("↑ to "+want, want)
	}
	key("up")
	at("↑ past the frame's first stop to the page's link above it", "Top")
	key("down")
	at("↓ into the frame again", "One")
	key("enter")
	state("OK followed the frame's link", func(m webMsg) bool { return m.Title == "Framed Links: ready /one" })
}

// webInnerLinks, a page for a frame in a frame, has two links and a
// button; it tells the frame above it what was pressed, and ready with its
// address once it loaded.
const webInnerLinks = `<!doctype html><meta charset=utf-8><title>Inner links</title>
<body style="margin:8px;font:16px sans-serif">
<p style="margin:0 0 8px"><a href="/one">One</a>
<p style="margin:0 0 8px"><a href="/two">Two</a>
<p style="margin:0"><button>Press</button>
<script>
const tell = t => parent.postMessage('Inner: ' + t, '*');
document.querySelector('button').addEventListener('click', () => tell('pressed'));
addEventListener('load', () => setTimeout(() => tell('ready ' + location.pathname), 0));
</script>`

// The links and the button of a frame in another site's frame, two levels
// down, are stops too: ↓ from the page's link goes into both frames and
// through them, OK presses the button, ↓ past it leaves both for the
// page's link under them and ↑ comes back to it; ↑ past the first link
// leaves both for the link above, and OK on that link, the ring back on
// it, follows it in the inner frame. Before, the ring passed both frames
// by.
func TestWebSandboxNestedFramedLinks(t *testing.T) {
	w := startSandboxedWeb(t)
	url := webNested(t, webLinksPage, webInnerLinks, "110px")
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	at := func(what, focus string) {
		t.Helper()
		state(what, func(m webMsg) bool { return m.Focus == focus && m.Edit == "" })
	}
	state("the nested links loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Framed Inner: ready /" })
	key("down")
	at("the ring on the page's first link", "Top")
	key("down")
	at("↓ into both frames, to the first link", "One")
	key("down")
	at("↓ to the second link", "Two")
	key("down")
	at("↓ to the button", "Press")
	key("enter")
	state("OK pressed the button two frames down", func(m webMsg) bool { return m.Title == "Framed Inner: pressed" && m.Focus == "Press" })
	key("down")
	at("↓ out of both frames to the page's link", "End")
	key("up")
	at("↑ back to the button", "Press")
	key("up")
	at("↑ to the second link", "Two")
	key("up")
	at("↑ to the first link", "One")
	key("up")
	at("↑ out of both frames to the page's first link", "Top")
	key("down")
	at("↓ into both frames again", "One")
	key("enter")
	state("OK followed the link two frames down", func(m webMsg) bool { return m.Title == "Framed Inner: ready /one" })
}

// webPadFrame, another site's page for a frame, has a link and a control
// of its own under it that takes the arrows (a tabindex and its keydown),
// and tells the page above it the keys it took.
const webPadFrame = `<!doctype html><meta charset=utf-8><title>Pad</title>
<body style="margin:8px;font:16px sans-serif">
<p style="margin:0 0 8px"><a href="/more">More</a>
<div id=pad tabindex=0 aria-label=Pad style="height:40px;background:#ddd"></div>
<script>
const got = [];
document.getElementById('pad').addEventListener('keydown', e => {
  if (!e.isTrusted || !e.key.startsWith('Arrow')) return;
  got.push(e.key.slice(5));
  parent.postMessage('Links: pad ' + got.join(' '), '*');
  e.preventDefault();
});
addEventListener('load', () => setTimeout(() => parent.postMessage('Links: ready', '*'), 0));
</script>`

// A control of its page's own in another site's frame (a tabindex that
// takes keys) is a stop the arrows pass, as on the page: OK on it gives it
// the keys, its arrows then, and Back takes them back; ↓ goes on from it
// out of the frame. Before, the ring passed the frame by.
func TestWebSandboxFramedControlTakesKeys(t *testing.T) {
	w := startSandboxedWeb(t)
	frame := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webPadFrame)
	})
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.ReplaceAll(webLinksPage, "{{FRAME}}", frame+"/"))
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	state("the framed pad loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Framed Links: ready" })
	key("down")
	state("the ring on the page's first link", func(m webMsg) bool { return m.Focus == "Top" })
	key("down")
	state("↓ into the frame, to its link", func(m webMsg) bool { return m.Focus == "More" })
	key("down")
	state("↓ to the frame's pad, the keys not its yet", func(m webMsg) bool { return m.Focus == "Pad" && !m.Keys && !m.Listens })
	key("enter")
	state("OK gave the pad the keys", func(m webMsg) bool { return m.Focus == "Pad" && m.Listens })
	key("left")
	key("down")
	state("the pad's ← and ↓", func(m webMsg) bool { return m.Title == "Framed Links: pad Left Down" && m.Keys })
	key("escape")
	state("Back took the keys back", func(m webMsg) bool { return !m.Keys && m.Freed })
	key("down")
	state("↓ from the pad out of the frame to the page's link", func(m webMsg) bool { return m.Focus == "End" && !m.Keys })
}

// webLongFrame, another site's page for a frame 100 pixels high, has a
// link at its top, another 290 pixels under it and 100 pixels of text
// under that. It tells the page above it how far it scrolled.
const webLongFrame = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Long</title>
<body style="margin:0;font:16px/20px sans-serif">
<a href="/first" style="display:block;height:20px">First</a>
<div style="height:290px"></div>
<a href="/last" style="display:block;height:20px">Last</a>
<div style="height:100px">The end of the page.</div>
<script>
const tell = s => parent.postMessage('Links: ' + s, '*');
addEventListener('scroll', () => tell('scrolled ' + Math.round(scrollY)));
addEventListener('load', () => setTimeout(() => tell('ready'), 0));
</script>`

// In a frame that scrolls, the ring goes as on the top page: a stop more
// than a screen away pages the frame first, by 0.8 of its height, the
// ring staying; past its last stop, a frame with more than a third of its
// height left to scroll pages first, and one with less scrolls to its end
// as the ring leaves for the page's link under it; ↑ comes back to its
// last link, out and in again: the keys phone-webview makes 50 ms after a
// step (Ctrl) never bring the ring back into the frame from the way the
// step before went. Before, the ring passed the frame by.
func TestWebSandboxFramedLinksPageTheFrame(t *testing.T) {
	w := startSandboxedWeb(t)
	frame := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webLongFrame)
	})
	page := strings.ReplaceAll(strings.ReplaceAll(webLinksPage, "{{FRAME}}", frame+"/"), "height:160px", "height:100px")
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, page)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	at := func(what, focus, scrolled string) {
		t.Helper()
		state(what, func(m webMsg) bool {
			return m.Focus == focus && m.Edit == "" && (scrolled == "" || m.Title == "Framed Links: scrolled "+scrolled)
		})
	}
	state("the long frame loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Framed Links: ready" })
	key("down")
	at("the ring on the page's first link", "Top", "")
	key("down")
	at("↓ into the frame, to its first link", "First", "")
	key("down")
	at("↓ paged the frame, its next link more than its screen away", "First", "80")
	key("down")
	at("↓ paged it again", "First", "160")
	key("down")
	at("↓ to the link now within a screen, scrolled to", "Last", "230")
	key("down")
	at("↓ paged the text under the frame's last link", "Last", "310")
	key("down")
	at("↓ with less than a third of the frame left scrolled it to its end and left it", "End", "330")
	key("up")
	at("↑ back into the frame, to its last link", "Last", "310")
	for range 3 {
		key("down")
		at("↓ out of the frame again", "End", "330")
		key("up")
		at("↑ in again to the frame's last link", "Last", "310")
	}
}

// webRegionLink is the colour of the link in webRegionFrame's region.
var webRegionLink = [3]byte{0x33, 0xcc, 0x99}

// webRegionFrame, another site's page for a frame, has an editable region
// in a form between two links, with bold text and a link in it. It tells
// the page above it what the last input event left in the region (its
// input type, the region's text, and how many of the bold text and the
// link are still there), Enter in the region, the form sent, and ready
// with its address once it loaded.
const webRegionFrame = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Region</title>
<body style="margin:8px;font:16px sans-serif">
<p style="margin:0 0 8px"><a href="/one">One</a>
<form id=f style="margin:0">
<div contenteditable aria-label=Note style="min-height:40px;border:1px solid #999"><b>Hi</b> <a href="/kario" style="display:inline-block;width:80px;height:24px;background:#33cc99">Kario</a></div>
</form>
<p style="margin:8px 0 0"><a href="/two">Two</a>
<script>
const tell = s => parent.postMessage('Links: ' + s, '*');
const n = document.querySelector('[contenteditable]');
n.addEventListener('input', e => tell(e.inputType + ': ' + n.innerText.replace(/\u00a0/g, ' ').trim() + ' (' + n.querySelectorAll('b,a').length + ' kept)'));
n.addEventListener('keydown', e => { if (e.key === 'Enter') tell('Enter in Note'); });
document.getElementById('f').addEventListener('submit', e => { e.preventDefault(); tell('sent'); });
addEventListener('load', () => setTimeout(() => tell('ready ' + location.pathname), 0));
</script>`

// An editable region in another site's frame is one stop, as on the top
// page: ↓ from the frame's first link takes the ring and the focus to the
// region, which the state names and says the text of; the Shell's text
// goes in at its end as typing, its bold text and link staying, and OK is
// an Enter key press there that sends no form. ↓ goes past it to the
// frame's link under it, never to the link in it, and ↑ comes back to it;
// a tap on the link in it puts the ring round the region, not the link,
// and opens nothing. Before, a frame's links were no stops: ↓ went from
// the page's link straight to the region.
func TestWebSandboxFramedEditableRegion(t *testing.T) {
	w := startSandboxedWeb(t)
	frame := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webRegionFrame)
	})
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.ReplaceAll(webLinksPage, "{{FRAME}}", frame+"/"))
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	// The ring never stops at the link in the region, the form is never
	// sent and the link never followed.
	never := func(m webMsg) {
		t.Helper()
		if m.Focus == "Kario" || m.Title == "Framed Links: sent" || m.Title == "Framed Links: ready /kario" {
			t.Fatalf("focus %q, title %q: the ring at the link in the region, the form sent or that link followed", m.Focus, m.Title)
		}
	}
	at := func(what, focus string) {
		t.Helper()
		state(what, func(m webMsg) bool { never(m); return m.Focus == focus && m.Edit == "" })
	}
	const typed = "Hi Kario \u952e\u76d8"
	region := func(what, value string) {
		t.Helper()
		state(what, func(m webMsg) bool { never(m); return m.Focus == "Note" && m.Edit == "text" && m.Value == value })
	}
	state("the framed region loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Framed Links: ready /" })
	key("down")
	at("the ring on the page's first link", "Top")
	key("down")
	at("↓ into the frame, to its first link", "One")
	key("down")
	region("↓ to the frame's region, the system input method's, with its text", "Hi Kario")
	w.send(map[string]any{"t": "value", "view": 1, "value": typed, "seq": 1})
	state("the text typed at the region's end, its bold text and link kept", func(m webMsg) bool {
		never(m)
		return m.Title == "Framed Links: insertText: "+typed+" (2 kept)" && m.Edit == "text" && m.Value == typed
	})
	w.send(map[string]any{"t": "submit", "view": 1})
	state("OK, an Enter key press in the region", func(m webMsg) bool {
		never(m)
		return m.Title == "Framed Links: Enter in Note" && m.Focus == "Note" && m.Edit == "text"
	})
	key("down")
	at("↓ past the region, not to the link in it, to the frame's link under it", "Two")
	key("up")
	region("↑ back to the region", typed)
	key("up")
	at("↑ to the frame's first link", "One")
	tap := w.place(1, 30*time.Second, webRegionLink)
	w.send(map[string]any{"t": "tap", "view": 1, "x": tap[0][0], "y": tap[0][1]})
	region("a tap on the link in the region, the region the system input method's", typed)
	// The region is nearly the surface's width (456), its link 160 pixels.
	webRingBox(t, w, "round the region, not the link in it", func(x0, y0, x1, y1 int) bool {
		return x1-x0 > 300 && y0 < tap[0][1] && y1 > tap[0][1]
	})
	key("down")
	at("↓ from the region to the frame's link under it", "Two")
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
