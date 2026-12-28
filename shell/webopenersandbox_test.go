package shell

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// webOpenerPage's button opens a window with window.open; its title says
// what the window posted to it.
const webOpenerPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Opener</title>
<body style="margin:8px;font:16px sans-serif"><p><button onclick="window.open('popup')">Sign in</button>
<script>
addEventListener('message', e => { if (e.origin == location.origin) document.title = 'Opener: ' + e.data; });
</script>`

// webOpenerPopup says in its title whether it has an opener, and posts to
// it as a sign-in window does.
const webOpenerPopup = `<!doctype html><meta charset=utf-8><title>Popup</title>
<body style="margin:8px;font:16px sans-serif"><h2>Signed in</h2>
<script>
document.title = window.opener ? 'Popup with its opener' : 'Popup without an opener';
if (window.opener) window.opener.postMessage('signed in', location.origin);
</script>`

// A window.open's window in a view told windows and opener (a browser's
// page): phone-webview says the window with the view it made of it
// (opened, below 0), related to the page's, which loads the address
// itself, once, hidden: the page in it has window.opener and posts to it,
// and the page that opened it gets the message. Shown, the view paints.
// A view told windows without opener (an older Shell's) says the window
// without a view, as before, and nothing loads it.
func TestWebSandboxWindowOpener(t *testing.T) {
	w := startSandboxedWeb(t)
	var mu sync.Mutex
	popups := 0
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			fmt.Fprint(rw, webOpenerPage)
		case "/popup":
			mu.Lock()
			popups++
			mu.Unlock()
			fmt.Fprint(rw, webOpenerPopup)
		default:
			http.NotFound(rw, r)
		}
	})
	loads := func() int {
		mu.Lock()
		defer mu.Unlock()
		return popups
	}
	next := func(what string, ok func(webMsg) bool) webMsg {
		t.Helper()
		return w.until(90*time.Second, what, func(m webMsg) bool {
			if m.T == "state" && m.Error != "" {
				t.Fatalf("view %d: a page did not load: %s", m.View, m.Error)
			}
			return ok(m)
		})
	}
	state := func(view int, what string, ok func(webMsg) bool) webMsg {
		t.Helper()
		return next(what, func(m webMsg) bool { return m.T == "state" && m.View == view && ok(m) })
	}
	key := func(view int, k string) { w.send(map[string]any{"t": "key", "view": view, "key": k}) }

	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(w.open(1, url+"/"))
	w.send(map[string]any{"t": "windows", "view": 1, "on": true, "opener": true})
	state(1, "the page", func(m webMsg) bool { return !m.Loading && m.Title == "Opener" })
	key(1, "down")
	state(1, "the ring on the button", func(m webMsg) bool { return m.Focus == "Sign in" })
	key(1, "enter")
	win := next("the window", func(m webMsg) bool { return m.T == "window" })
	if win.View != 1 || win.URI != url+"/popup" || win.Opened >= 0 {
		t.Fatalf("OK on the button calling window.open: window %+v, want view 1's to %s/popup with a view below 0", win, url)
	}
	id := win.Opened
	state(id, "the window's page with its opener", func(m webMsg) bool { return !m.Loading && m.Title == "Popup with its opener" })
	state(1, "the window's message in the page that opened it", func(m webMsg) bool { return m.Title == "Opener: signed in" })
	if n := loads(); n != 1 {
		t.Fatalf("the window's page was loaded %d times, want once", n)
	}
	w.send(map[string]any{"t": "show", "view": id, "visible": true})
	w.painted(id, 60*time.Second)
	w.send(map[string]any{"t": "close", "view": id})

	w.send(map[string]any{"t": "windows", "view": 1, "on": true})
	key(1, "enter")
	if m := next("the window without opener", func(m webMsg) bool { return m.T == "window" }); m.Opened != 0 || m.URI != url+"/popup" {
		t.Fatalf("a view told windows without opener: window %+v, want one to %s/popup without a view", m, url)
	}
	if n := loads(); n != 1 {
		t.Fatalf("the window said without a view was loaded too: %d loads", n)
	}
}

// webBlankPage's buttons open windows with no web address of their own:
// one it writes a receipt into (window.open()), one at the blob: address of
// an HTML blob, one at a data: address. Each paints a heading on a colour
// of its own.
const webBlankPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Shop</title>
<body style="margin:8px;font:16px sans-serif"><p><button onclick="receipt()">Print receipt</button>
<p><button onclick="exported()">Export</button>
<p><button onclick="window.open('data:text/html,%3Ctitle%3EData%3C/title%3E%3Ch1 style=%22height:120px;background:%2320a040%22%3EData%3C/h1%3E')">Data</button>
<script>
function receipt() {
  const w = window.open('');
  w.document.write('<!doctype html><title>Receipt 42</title><h1 style="margin:0;height:120px;background:#d02030;color:#fff">Receipt 42</h1>' +
    '<p><button onclick="window.close()">Close</button>');
  w.document.close();
}
function exported() {
  const html = '<!doctype html><title>Export 7</title><h1 style="margin:0;height:120px;background:#2050d0;color:#fff">Export 7</h1>' +
    '<p><button onclick="window.close()">Close</button>';
  window.open(URL.createObjectURL(new Blob([html], {type: 'text/html'})));
}
</script>`

// A window.open's window with no web address of its own, in a view told
// windows and opener (a browser's page): phone-webview says it with the
// view it made of it (opened, below 0) as it says an http one, for the
// Shell to give the app at an address of its own (webWindowScheme). What
// the page writes into a blank window shows in that view: its title in the
// state, its heading painted once shown; so does the page of a blob: window.
// A data: window, which WebKit leaves empty (it loads no data: address in a
// top frame a page opened), is not opened, and phone-webview logs why.
// Before, phone-webview refused each ("not a web address") and said
// nothing. Logged, not judged: what WebKit says the written window's
// address is, and whether the arrows move the ring in each window.
func TestWebSandboxBlankWindow(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(rw, r)
			return
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webBlankPage)
	})
	next := func(what string, ok func(webMsg) bool) webMsg {
		t.Helper()
		return w.until(90*time.Second, what, func(m webMsg) bool {
			if m.T == "state" && m.Error != "" {
				t.Fatalf("view %d: a page did not load: %s", m.View, m.Error)
			}
			return ok(m)
		})
	}
	state := func(view int, what string, ok func(webMsg) bool) webMsg {
		t.Helper()
		return next(what, func(m webMsg) bool { return m.T == "state" && m.View == view && ok(m) })
	}
	key := func(view int, k string) { w.send(map[string]any{"t": "key", "view": view, "key": k}) }
	window := func(button string) webMsg {
		t.Helper()
		key(1, "down")
		state(1, "the ring on "+button, func(m webMsg) bool { return m.Focus == button })
		key(1, "enter")
		win := next("the window of "+button, func(m webMsg) bool { return m.T == "window" })
		if win.View != 1 || win.Opened >= 0 {
			t.Fatalf("OK on %s: window %+v, want view 1's with a view below 0", button, win)
		}
		return win
	}
	// ring logs whether ↓ in the window moves the ring to its Close.
	ring := func(view int, what string) {
		key(view, "down")
		for end := time.After(10 * time.Second); ; {
			select {
			case m, open := <-w.msgs:
				if !open {
					t.Fatal("phone-webview ended")
				}
				if m.T == "state" && m.View == view && m.Focus == "Close" {
					t.Logf("%s: the arrows move the ring", what)
					return
				}
			case <-end:
				t.Logf("%s: the arrows do not move the ring", what)
				return
			}
		}
	}

	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(w.open(1, url+"/"))
	w.send(map[string]any{"t": "windows", "view": 1, "on": true, "opener": true})
	state(1, "the page", func(m webMsg) bool { return !m.Loading && m.Title == "Shop" })

	win := window("Print receipt")
	if win.URI != "" && win.URI != "about:blank" {
		t.Fatalf("the window of window.open(''): %+v, want one without an address or at about:blank", win)
	}
	st := state(win.Opened, "the receipt written into the window", func(m webMsg) bool { return m.Title == "Receipt 42" })
	t.Logf("the written window's state: url %q, origin %q, can_back %v", st.URL, st.Origin, st.CanBack)
	w.send(map[string]any{"t": "show", "view": win.Opened, "visible": true})
	w.place(win.Opened, 60*time.Second, [3]byte{0xd0, 0x20, 0x30})
	ring(win.Opened, "the written window")
	w.send(map[string]any{"t": "close", "view": win.Opened})

	win = window("Export")
	if !strings.HasPrefix(win.URI, "blob:"+url+"/") {
		t.Fatalf("the window of a blob: %+v, want one at blob:%s/…", win, url)
	}
	st = state(win.Opened, "the blob's page", func(m webMsg) bool { return !m.Loading && m.Title == "Export 7" })
	t.Logf("the blob's window's state: url %q, origin %q", st.URL, st.Origin)
	w.send(map[string]any{"t": "show", "view": win.Opened, "visible": true})
	w.place(win.Opened, 60*time.Second, [3]byte{0x20, 0x50, 0xd0})
	ring(win.Opened, "the blob's window")
	w.send(map[string]any{"t": "close", "view": win.Opened})

	key(1, "down")
	state(1, "the ring on Data", func(m webMsg) bool { return m.Focus == "Data" })
	key(1, "enter")
	refused := "phone-webview: view 1: a new window not opened (not a web address): data:"
	for end := time.Now().Add(30 * time.Second); w.logLine(refused) == ""; {
		select {
		case m, open := <-w.msgs:
			if !open {
				t.Fatal("phone-webview ended")
			}
			if m.T == "window" {
				t.Fatalf("a window to data:, which WebKit leaves empty, said: %+v", m)
			}
		case <-time.After(100 * time.Millisecond):
		}
		if time.Now().After(end) {
			t.Fatalf("OK on Data: no %q in phone-webview's log", refused)
		}
	}
}

// webCloserPage is webOpenerPage with a button calling its own
// window.close().
const webCloserPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Opener</title>
<body style="margin:8px;font:16px sans-serif"><p><button onclick="window.open('popup')">Sign in</button>
<p><button onclick="window.close()">Close</button>
<script>
addEventListener('message', e => { if (e.origin == location.origin) document.title = 'Opener: ' + e.data; });
</script>`

// webCloserPopup posts to its opener and closes itself once loaded, as a
// sign-in window does.
const webCloserPopup = `<!doctype html><meta charset=utf-8><title>Popup</title>
<body style="margin:8px;font:16px sans-serif"><h2>Signed in</h2>
<script>
if (window.opener) window.opener.postMessage('signed in', location.origin);
addEventListener('load', () => window.close());
</script>`

// A window.open's window whose page posts to its opener and closes itself
// (window.close(), which WebKit says by the view's close): the page that
// opened it has the message, and phone-webview says window-close of the
// view it made for the window, for the Shell to tell the host app. A page
// no script opened (the view the Shell opened) that calls window.close(),
// which WebKit asks too as the page has one history entry, is not closed:
// nothing is said, and phone-webview logs why. Before, nothing was said of
// either.
func TestWebSandboxWindowClose(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			fmt.Fprint(rw, webCloserPage)
		case "/popup":
			fmt.Fprint(rw, webCloserPopup)
		default:
			http.NotFound(rw, r)
		}
	})
	next := func(what string, ok func(webMsg) bool) webMsg {
		t.Helper()
		return w.until(90*time.Second, what, func(m webMsg) bool {
			switch {
			case m.T == "state" && m.Error != "":
				t.Fatalf("view %d: a page did not load: %s", m.View, m.Error)
			case m.T == "window-close" && m.View > 0:
				t.Fatalf("window-close of view %d, a page no script opened", m.View)
			}
			return ok(m)
		})
	}
	state := func(view int, what string, ok func(webMsg) bool) webMsg {
		t.Helper()
		return next(what, func(m webMsg) bool { return m.T == "state" && m.View == view && ok(m) })
	}
	key := func(view int, k string) { w.send(map[string]any{"t": "key", "view": view, "key": k}) }

	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(w.open(1, url+"/"))
	w.send(map[string]any{"t": "windows", "view": 1, "on": true, "opener": true})
	state(1, "the page", func(m webMsg) bool { return !m.Loading && m.Title == "Opener" })
	key(1, "down")
	state(1, "the ring on the button", func(m webMsg) bool { return m.Focus == "Sign in" })
	key(1, "enter")
	win := next("the window", func(m webMsg) bool { return m.T == "window" })
	if win.Opened >= 0 {
		t.Fatalf("OK on the button calling window.open: window %+v, want a view below 0", win)
	}
	signed, closed := false, false
	next("the window's message in the page that opened it, and its page closing itself", func(m webMsg) bool {
		switch {
		case m.T == "state" && m.View == 1 && m.Title == "Opener: signed in":
			signed = true
		case m.T == "window-close" && m.View == win.Opened:
			closed = true
		}
		return signed && closed
	})
	w.send(map[string]any{"t": "close", "view": win.Opened})

	key(1, "down")
	state(1, "the ring on the page's own Close", func(m webMsg) bool { return m.Focus == "Close" })
	key(1, "enter")
	refused := "phone-webview: view 1: window.close() of a page no script opened: not closed"
	for end := time.Now().Add(30 * time.Second); w.logLine(refused) == ""; {
		select {
		case m, open := <-w.msgs:
			if !open {
				t.Fatal("phone-webview ended")
			}
			if m.T == "window-close" {
				t.Fatalf("window.close() of the page no script opened: %+v", m)
			}
		case <-time.After(100 * time.Millisecond):
		}
		if time.Now().After(end) {
			t.Fatalf("window.close() of the page no script opened: no %q in phone-webview's log", refused)
		}
	}
}
