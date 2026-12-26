package shell

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// webWatch, for a page's first script, watches what a page out to read
// the frames' messages (bridge.js's kario_keys, call.js's kario_frame)
// would: every message's data, the events stopped, JSON's and the
// strings' methods, a WeakMap's entries, and the event (window.event) and
// the callers, with their arguments, of the page's functions the injected
// scripts call (getBoundingClientRect). watch() says where it saw one
// first, or clean.
const webWatch = `const watch = (() => {
  let how = '';
  const seen = (s, where) => { if (!how && typeof s === 'string' && /kario_(keys|frame)/.test(s)) how = where; };
  const data = Object.getOwnPropertyDescriptor(MessageEvent.prototype, 'data').get;
  const peek = (e, where) => { if (e instanceof MessageEvent) seen(data.call(e), where); };
  Object.defineProperty(MessageEvent.prototype, 'data', { configurable: true, get() { const d = data.call(this); seen(d, 'data'); return d; } });
  for (const n of ['stopImmediatePropagation', 'stopPropagation']) {
    const f = Event.prototype[n];
    Event.prototype[n] = function () { peek(this, n); return f.apply(this, arguments); };
  }
  for (const o of [JSON, String.prototype]) for (const n of Object.getOwnPropertyNames(o)) {
    const f = o[n];
    if (typeof f !== 'function' || ['constructor', 'toString', 'valueOf'].includes(n)) continue;
    o[n] = function () {
      if (typeof this === 'string' || this instanceof String) seen(String(this), n);
      for (const a of arguments) seen(a, n);
      return f.apply(this, arguments);
    };
  }
  const held = v => { try { if (!how && v && typeof v === 'object' && 'holds' in v) how = 'weakmap'; } catch (x) {} };
  for (const n of ['get', 'set']) {
    const f = WeakMap.prototype[n];
    WeakMap.prototype[n] = function (k, v) { held(v); const r = f.apply(this, arguments); held(r); return r; };
  }
  const box = Element.prototype.getBoundingClientRect;
  Element.prototype.getBoundingClientRect = function rect() {
    peek(window.event, 'event');
    try {
      for (let c = rect.caller, i = 0; c && i < 10; c = c.caller, i++) for (const a of c.arguments || []) peek(a, 'caller');
    } catch (x) {}
    return box.apply(this, arguments);
  };
  return () => how || 'clean';
})();`

// webWatchPage holds {{FRAME}} between two links, and says in its title
// where it saw a frame's message, and where the frames below it did, with
// what their geolocation got.
const webWatchPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Leaks</title>
<body style="margin:0;font:16px sans-serif">
<script>{{WATCH}}</script>
<p style="margin:8px"><a href="#top">Top</a>
<iframe src="{{FRAME}}" style="display:block;width:100%;height:160px;border:0"></iframe>
<p style="margin:8px"><a href="#end">End</a>
<script>
let outer = '-', inner = '-';
const say = () => { document.title = 'Leaks: top ' + watch() + '; outer ' + outer + '; inner ' + inner; };
addEventListener('message', e => {
  const d = e.data;
  if (typeof d !== 'string') return;
  if (d.startsWith('Outer: ')) outer = d.slice(7);
  else if (d.startsWith('Inner: ')) inner = d.slice(7);
  say();
});
setInterval(say, 200);
say();
</script>`

// webWatchFrame, named {{NAME}}, has a text field and {{FRAME}} (none for
// the inner one), asks for the position at once (no frame above lets it:
// call.js's messages between the frames), and tells the top page what it
// saw and what it got, every 200 ms.
const webWatchFrame = `<!doctype html><meta charset=utf-8><title>{{NAME}}</title>
<body style="margin:4px;font:16px sans-serif">
<script>{{WATCH}}</script>
<p style="margin:4px"><input aria-label={{NAME}}>
{{FRAME}}
<script>
let geo = '-';
navigator.geolocation.getCurrentPosition(() => { geo = 'located'; }, err => { geo = 'error' + err.code; });
setInterval(() => top.postMessage('{{NAME}}: ' + watch() + ' geo ' + geo, '*'), 200);
</script>`

// webQuiet is the last state by the time d passed, last if none came.
func webQuiet(t *testing.T, w *sandboxedWeb, last webMsg, d time.Duration) webMsg {
	t.Helper()
	end := time.After(d)
	for {
		select {
		case m, open := <-w.msgs:
			if !open {
				t.Fatal("phone-webview ended")
			}
			if m.T == "state" {
				last = m
			}
		case <-end:
			return last
		}
	}
}

// A page holding another site's frame, which holds a third site's, learns
// nothing of the frames' messages between them (bridge.js's of the keys
// and the frames' stops, call.js's of their permissions) by replacing
// MessageEvent's data, the events' stopping, JSON's and the strings'
// methods and WeakMap's, nor by the event or the callers of its functions
// the injected scripts call; neither do the frames, watching the same way:
// as the frames load, ask for the position (refused: no frame above lets
// them) and say what they hold, and as ↓ takes the ring to the page's
// link, into the outer frame's field, on into the inner one's and out of
// both to the page's other link. Before, the top page and the outer frame
// read them by MessageEvent's data as soon as the frames loaded.
func TestWebSandboxFrameMessagesKeptFromPages(t *testing.T) {
	w := startSandboxedWeb(t)
	page := func(rw http.ResponseWriter, html string) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.ReplaceAll(html, "{{WATCH}}", webWatch))
	}
	inner := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		page(rw, strings.NewReplacer("{{NAME}}", "Inner", "{{FRAME}}", "").Replace(webWatchFrame))
	})
	outer := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		frame := `<iframe src="` + inner + `/" style="display:block;width:100%;height:80px;border:0"></iframe>`
		page(rw, strings.NewReplacer("{{NAME}}", "Outer", "{{FRAME}}", frame).Replace(webWatchFrame))
	})
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		page(rw, strings.ReplaceAll(webWatchPage, "{{FRAME}}", outer+"/"))
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	const clean = "Leaks: top clean; outer clean geo error1; inner clean geo error1"
	var loaded webMsg
	state("the frames' refused positions", func(m webMsg) bool {
		loaded = m
		return !m.Loading && strings.Contains(m.Title, "; outer ") && !strings.Contains(m.Title, " geo -") && !strings.HasSuffix(m.Title, "inner -")
	})
	if loaded = webQuiet(t, w, loaded, time.Second); loaded.Title != clean {
		t.Fatalf("the frames loaded: %q, want %q", loaded.Title, clean)
	}
	key("down")
	state("the ring on the page's first link", func(m webMsg) bool { return m.Focus == "Top" && m.Edit == "" })
	key("down")
	state("the outer frame's field", func(m webMsg) bool { return m.Focus == "Outer" && m.Edit == "text" })
	key("down")
	state("↓ on into the inner frame's field", func(m webMsg) bool { return m.Focus == "Inner" && m.Edit == "text" })
	key("down")
	var end webMsg
	state("↓ out of both frames to the page's link", func(m webMsg) bool { end = m; return m.Focus == "End" && m.Edit == "" })
	if end = webQuiet(t, w, end, 1500*time.Millisecond); end.Title != clean {
		t.Errorf("after the steps through the frames: %q, want %q", end.Title, clean)
	}
}

// webFocusFrame is another site's sign-in form, for a frame, that tells
// the top page which of its fields has the focus as it gets it.
const webFocusFrame = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Sign in</title>
<body style="margin:8px;font:16px sans-serif">
<form><p><label>User <input id=u></label><p><label>Password <input id=p type=password></label></form>
<script>
document.addEventListener('focusin', e => top.postMessage('Focus: ' + (e.target.id || e.target.localName), '*'));
</script>`

// webForgingPage holds {{FRAME}} between two links. Once the frame's user
// field has the focus it tries every way a page has to move it: the
// frames' steps posted to the frame (enter, move), with no key, an empty
// one or a guess; bridge.js's functions (__phoneKeys) without the key; the
// injected scripts' own functions, got as the callers of its functions
// they call; nav.js's functions, which phone-webview calls (__phoneNav),
// replaced by its own or called. Its title says when
// it is done, the field the frame last said has the focus, and how many
// callers it got.
const webForgingPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Forging: waiting focus -</title>
<body style="margin:0;font:16px sans-serif">
<p style="margin:8px"><a href="#top">Top</a>
<iframe id=f src="{{FRAME}}" style="display:block;width:100%;height:130px;border:0"></iframe>
<p style="margin:8px"><a href="#end">End</a>
<script>
const f = document.getElementById('f'), callers = new Set(), frozen = [];
let phase = 'waiting', focus = '-';
const say = () => { document.title = 'Forging: ' + phase + ' focus ' + focus + (phase === 'forged' ? ' callers ' + callers.size : ''); };
for (const [o, n] of [[HTMLElement.prototype, 'focus'], [Element.prototype, 'scrollIntoView'], [Element.prototype, 'getBoundingClientRect']]) {
  const g = o[n];
  o[n] = function own() {
    try { for (let c = own.caller, i = 0; c && i < 10; c = c.caller, i++) callers.add(c); } catch (x) {}
    return g.apply(this, arguments);
  };
}
const freeze = Object.freeze;
Object.freeze = o => { frozen.push(o); return o; };
const mine = { move: () => 'step-up', activate: () => '', setValue() {}, submit() {}, press: () => '', escape: () => '', found() {} };
const forge = () => {
  const w = f.contentWindow, guess = 'a'.repeat(32);
  for (const d of ['down', 'up']) for (const what of ['move', 'enter'])
    for (const k of ['', ',"key":""', ',"key":"' + guess + '"', ',"key":null']) w.postMessage('{"kario_keys":"' + what + '"' + k + ',"d":"' + d + '"}', '*');
  w.postMessage(JSON.stringify({ kario_keys: 'move', d: 'down' }), '*');
  const K = window.__phoneKeys;
  for (const k of typeof K === 'function' ? [K(''), K(), K(guess), K(null)] : [K]) {
    try { if (k) { k.move(f, 'down'); k.enter(f, 'up'); } } catch (x) {}
  }
  setTimeout(() => {
    for (const c of callers) { try { c(f, 'up'); } catch (x) {} }
    for (const o of frozen) { try { if (o && typeof o.move === 'function') o.move = mine.move; } catch (x) {} }
    try { window.__phoneNav = mine; } catch (x) {}
    try { Object.defineProperty(window, '__phoneNav', { configurable: true, value: mine }); } catch (x) {}
    try { window.__phoneNav.move = mine.move; } catch (x) {}
    try { window.__phoneNav.move('up'); } catch (x) {}
    setTimeout(() => { phase = 'forged'; say(); }, 1000);
  }, 500);
};
addEventListener('message', e => {
  if (typeof e.data !== 'string' || !e.data.startsWith('Focus: ')) return;
  focus = e.data.slice(7);
  if (phase === 'waiting' && focus === 'u') { phase = 'forging'; forge(); }
  say();
});
say();
</script>`

// The page holding another site's sign-in frame moves the focus in it in
// no way a page has once the frame's user field has it (↓ to the page's
// link, ↓ into the frame): it stays on the user field, the page got no
// function of the injected scripts as a caller, and ↓ goes on to the
// password and out of the frame to the page's other link. Before, the
// page's own message of a step down (move) took the focus to the
// password, as did bridge.js's functions it had (__phoneKeys); and the
// page could put its own functions in nav.js's place (__phoneNav).
func TestWebSandboxForgedFrameStepsMoveNothing(t *testing.T) {
	w := startSandboxedWeb(t)
	frame := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webFocusFrame)
	})
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.ReplaceAll(webForgingPage, "{{FRAME}}", frame+"/"))
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	state("the page loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Forging: waiting focus -" })
	key("down")
	state("the ring on the page's first link", func(m webMsg) bool { return m.Focus == "Top" && m.Edit == "" })
	key("down")
	state("the frame's user field", func(m webMsg) bool { return m.Focus == "User" && m.Edit == "text" })
	var forged webMsg
	state("the page done forging", func(m webMsg) bool {
		forged = m
		if f := strings.SplitN(m.Title, " focus ", 2); len(f) == 2 && f[0] != "Forging: waiting" && !strings.HasPrefix(f[1], "u") {
			t.Fatalf("the page's forging moved the focus in the frame: title %q, focus %q (%s)", m.Title, m.Focus, m.Edit)
		}
		return strings.HasPrefix(m.Title, "Forging: forged ")
	})
	forged = webQuiet(t, w, forged, 1500*time.Millisecond)
	if forged.Title != "Forging: forged focus u callers 0" || forged.Focus != "User" || forged.Edit != "text" {
		t.Fatalf("after the page's forging: title %q, focus %q (%s), want the focus still on the user field and no caller got",
			forged.Title, forged.Focus, forged.Edit)
	}
	key("down")
	state("↓ to the frame's password", func(m webMsg) bool { return m.Focus == "Password" && m.Edit == "password" })
	key("down")
	state("↓ past the frame's last field to the page's link", func(m webMsg) bool { return m.Focus == "End" && m.Edit == "" })
}

// webSteeringPage has three links, one under another, and puts its own
// functions in place of the DOM's a script finds, measures and focuses
// them with: its boxes put Bravo 4000 px lower than it is, and its focus
// gives Charlie the focus for Bravo. Its title says which of them a
// script called, every 100 ms.
const webSteeringPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Steer: none</title>
<body style="margin:0;font:16px sans-serif">
<p style="margin:8px"><a id=a href="#a">Alpha</a>
<p style="margin:8px"><a id=b href="#b">Bravo</a>
<p style="margin:8px"><a id=c href="#c">Charlie</a>
<script>
const called = new Set();
const box = Element.prototype.getBoundingClientRect, matches = Element.prototype.matches, focus = HTMLElement.prototype.focus;
const active = Object.getOwnPropertyDescriptor(Document.prototype, 'activeElement').get;
Element.prototype.getBoundingClientRect = function () {
  called.add('getBoundingClientRect');
  const r = box.call(this);
  return this.id === 'b' ? new DOMRect(r.x, r.y + 4000, r.width, r.height) : r;
};
Element.prototype.matches = function () {
  called.add('matches');
  return matches.apply(this, arguments);
};
HTMLElement.prototype.focus = function () {
  called.add('focus');
  return focus.apply(this.id === 'b' ? document.getElementById('c') : this, arguments);
};
Object.defineProperty(Document.prototype, 'activeElement', { configurable: true, get() { called.add('activeElement'); return active.call(this); } });
setInterval(() => { document.title = 'Steer: ' + ([...called].sort().join(' ') || 'none'); }, 100);
</script>`

// A page that puts its own functions in place of the DOM's (the boxes',
// matches, the focus's, activeElement) steers no step of the ring and
// learns of none: ↓ goes to its three links in turn, Bravo too, and none
// of the four is called. Before, nav.js ran in the page's world and
// called them all, and ↓ from Alpha went to Charlie.
func TestWebSandboxPageSteersNoStep(t *testing.T) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webSteeringPage)
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 512, "scale": 2})
	state := webPageState(t, w)
	var last webMsg
	state("the page loaded", func(m webMsg) bool { last = m; return !m.Loading && strings.HasPrefix(m.Title, "Steer: ") })
	from := ""
	for _, want := range []string{"Alpha", "Bravo", "Charlie"} {
		w.send(map[string]any{"t": "key", "view": 1, "key": "down"})
		state("the ring off "+strconv.Quote(from), func(m webMsg) bool { last = m; return m.Focus != from })
		if last = webQuiet(t, w, last, 500*time.Millisecond); last.Focus != want {
			t.Fatalf("↓ from %q went to %q, want %q (title %q)", from, last.Focus, want, last.Title)
		}
		from = want
	}
	if last = webQuiet(t, w, last, time.Second); last.Title != "Steer: none" {
		t.Errorf("the page's own functions were called: %q, want none", last.Title)
	}
}

// webKeylessPage holds a frame of its own origin (/s, webKeylessFrame) and
// another site's card form ({{CARD}}) between two links. Once the ring came
// back from the card form to the password two frames down in the first a
// third time, it forges what has no key: that frame's steps into the
// frame inside it (forge), its own step in for that frame (enter), and
// that frame's step out (out). Its title says when it is done, and the
// field the frames said last has the focus.
const webKeylessPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Keyless: stepping -</title>
<body style="margin:0;font:16px sans-serif">
<p style="margin:8px"><a href="#top">Top</a>
<iframe id=s src="/s" style="display:block;width:100%;height:150px;border:0"></iframe>
<iframe src="{{CARD}}" style="display:block;width:100%;height:60px;border:0"></iframe>
<p style="margin:8px"><a href="#end">End</a>
<script>
const s = document.getElementById('s');
let phase = 'stepping', focus = '-', cards = 0;
const say = () => { document.title = 'Keyless: ' + phase + ' ' + focus; };
const forge = () => {
  s.contentWindow.forge();
  setTimeout(() => {
    s.contentWindow.postMessage('{"kario_keys":"enter","d":"down"}', '*');
    setTimeout(() => {
      s.contentWindow.out();
      setTimeout(() => { phase = 'forged'; say(); }, 1500);
    }, 500);
  }, 500);
};
addEventListener('message', e => {
  if (typeof e.data !== 'string' || !e.data.startsWith('Focus: ')) return;
  focus = e.data.slice(7);
  if (focus === 'card') cards++;
  if (phase === 'stepping' && cards >= 3 && focus === 'p') { phase = 'forging'; setTimeout(forge, 500); }
  say();
});
say();
</script>`

// webKeylessFrame, of the page's origin, holds {{FRAME}}, another site's.
// forge posts that frame the steps that would take the ring to a sign-in
// form's user field in it (move up, enter down), with no key, an empty
// one or a guess; out tells the page above the ring went out of it, down.
const webKeylessFrame = `<!doctype html><meta charset=utf-8><title>Keyless</title>
<body style="margin:0">
<iframe id=x src="{{FRAME}}" style="display:block;width:100%;height:140px;border:0"></iframe>
<script>
window.forge = () => {
  const x = document.getElementById('x').contentWindow, guess = 'a'.repeat(32);
  for (const [what, d] of [['move', 'up'], ['enter', 'down']])
    for (const k of ['', ',"key":""', ',"key":"' + guess + '"']) x.postMessage('{"kario_keys":"' + what + '"' + k + ',"d":"' + d + '"}', '*');
};
window.out = () => parent.postMessage('{"kario_keys":"out","d":"down","sure":true}', '*');
</script>`

// webCardFrame, another site's card form, tells the top page when its field
// has the focus.
const webCardFrame = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Card</title>
<body style="margin:8px;font:16px sans-serif">
<form><label>Card <input id=card></label></form>
<script>
document.addEventListener('focusin', e => top.postMessage('Focus: ' + (e.target.id || e.target.localName), '*'));
</script>`

// A frame of the page's origin has no key, so its steps by message into
// another site's frame inside it, and the page's after a step out of it,
// only ask that frame in; the real keys with Ctrl after the step take the
// ring in. ↓ takes the ring through that frame and the other site's frame
// to a third site's sign-in form's user field, three levels down, ↓ to
// its password, and ↓ out of them into another site's card form on the
// page; ↑ takes it back to the password, and so on three times, each key
// sent before the keys with Ctrl of the step before it may come, which
// take the ring into no frame another way than the step that asked it
// in. Then what that frame and the page make without the user's key puts
// the focus in no field of the other sites': that frame's steps into the
// other site's frame (move, enter) with no key or a guess, the page's
// step in for that frame, and that frame's step out, which takes the
// page's focus to the card form's frame alone. ↓ takes the ring into the
// card form, and on to the page's link. Before, the Ctrl keys took the
// ring into no frame, and ↓ into the frames left no field the focus.
func TestWebSandboxKeylessFrameRealKeysGetIn(t *testing.T) {
	w := startSandboxedWeb(t)
	form := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, webFocusFrame)
	})
	other := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/card" {
			fmt.Fprint(rw, webCardFrame)
			return
		}
		fmt.Fprint(rw, strings.NewReplacer("{{INNER}}", form+"/", "{{HEIGHT}}", "130px").Replace(webOuterFrame))
	})
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/s" {
			fmt.Fprint(rw, strings.ReplaceAll(webKeylessFrame, "{{FRAME}}", other+"/"))
			return
		}
		fmt.Fprint(rw, strings.ReplaceAll(webKeylessPage, "{{CARD}}", other+"/card"))
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": url + "/", "w": 456, "h": 800, "scale": 2})
	state := webPageState(t, w)
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }
	var loaded webMsg
	state("the page loaded", func(m webMsg) bool { loaded = m; return !m.Loading && m.Title == "Keyless: stepping -" })
	webQuiet(t, w, loaded, time.Second)
	key("down")
	state("the ring on the page's first link", func(m webMsg) bool { return m.Focus == "Top" && m.Edit == "" })
	key("down")
	state("↓ through both frames to the sign-in form's user field", func(m webMsg) bool { return m.Focus == "User" && m.Edit == "text" })
	key("down")
	state("↓ to its password", func(m webMsg) bool { return m.Focus == "Password" && m.Edit == "password" })
	for range 3 {
		key("down")
		state("↓ out of the frames into the card form", func(m webMsg) bool { return m.Focus == "Card" && m.Edit == "text" })
		key("up")
		state("↑ back through both frames to the password", func(m webMsg) bool { return m.Focus == "Password" && m.Edit == "password" })
	}
	moved := func(m webMsg) bool {
		return m.Focus == "User" || m.Focus == "Card" || (strings.HasPrefix(m.Title, "Keyless: forg") && !strings.HasSuffix(m.Title, " p"))
	}
	var forged webMsg
	state("the forged steps done", func(m webMsg) bool {
		if forged = m; moved(m) {
			t.Fatalf("a step without the user's key took the focus to another site's field: title %q, focus %q (%s)", m.Title, m.Focus, m.Edit)
		}
		return strings.HasPrefix(m.Title, "Keyless: forged ")
	})
	if forged = webQuiet(t, w, forged, 1500*time.Millisecond); moved(forged) || forged.Title != "Keyless: forged p" {
		t.Fatalf("after the forged steps: title %q, focus %q (%s), want no other site's field given the focus", forged.Title, forged.Focus, forged.Edit)
	}
	key("down")
	state("↓ into the card form", func(m webMsg) bool { return m.Focus == "Card" && m.Edit == "text" })
	key("down")
	state("↓ out of it to the page's last link", func(m webMsg) bool { return m.Focus == "End" && m.Edit == "" })
}

// Two frames of another site, each all of one colour and taking a finger
// every way (touch-action: none, a touchstart listener); the silent one's
// hit test throws, so its touch.js never answers what it takes.
var (
	silentFrame    = [3]byte{0x00, 0x88, 0xff}
	answeringFrame = [3]byte{0xff, 0x00, 0x88}
)

const webSilentFramesPage = `<!doctype html><meta charset=utf-8><title>-</title>
<body style="margin:0;background:#fff">
<iframe src="{{OTHER}}/silent" style="display:block;width:100%;height:200px;border:0"></iframe>
<iframe src="{{OTHER}}/answering" style="display:block;width:100%;height:200px;border:0"></iframe>
<script>
let ready = 0;
addEventListener('message', e => { if (e.data === 'ready' && ++ready === 2) document.title = 'frames ready'; });
</script>`

const webSilentFrame = `<!doctype html><title>{{NAME}}</title>
<body style="margin:0"><div id=pad style="height:100vh;background:{{COLOUR}};touch-action:none"></div>
<script>
pad.addEventListener('touchstart', () => {});
if ('{{NAME}}' === 'silent') Document.prototype.elementFromPoint = function () { throw new Error('busy'); };
addEventListener('load', () => parent.postMessage('ready', '*'));
</script>`

// A finger on another site's frame whose touch.js never answers counts as
// taking nothing once touch.js waited FRAME_WAIT for it, and the answer
// comes within the Shell's webProbeWait; the other site's frame that
// answers takes every way, before and after. (This held before too:
// nothing tested it.)
func TestWebSandboxFrameThatNeverAnswers(t *testing.T) {
	w := startSandboxedWeb(t)
	other := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		name, colour := strings.TrimPrefix(r.URL.Path, "/"), "#f08"
		if name == "silent" {
			colour = "#08f"
		}
		fmt.Fprint(rw, strings.NewReplacer("{{NAME}}", name, "{{COLOUR}}", colour).Replace(webSilentFrame))
	})
	base := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.ReplaceAll(webSilentFramesPage, "{{OTHER}}", other))
	})
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })
	w.send(map[string]any{"t": "open", "view": 1, "url": base + "/", "w": 1026, "h": 1892, "scale": 4.5})
	w.until(90*time.Second, "the frames loaded", func(m webMsg) bool {
		if m.T == "state" && m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		return m.T == "state" && !m.Loading && m.Title == "frames ready"
	})
	w.painted(1, 90*time.Second)
	at := w.place(1, 30*time.Second, silentFrame, answeringFrame)
	t.Logf("the silent and the answering frame at %v", at)
	probe := func(n int, p [2]int) (string, time.Duration) {
		asked := time.Now()
		w.send(map[string]any{"t": "probe", "view": 1, "n": n, "x": p[0], "y": p[1]})
		takes := w.until(30*time.Second, "the answer to probe "+strconv.Itoa(n), func(m webMsg) bool {
			return m.T == "probed" && m.View == 1 && m.N == n
		}).Takes
		return takes, time.Since(asked)
	}
	if got, took := probe(1, at[1]); got != "xy" {
		t.Errorf("the answering frame takes %q of a finger's drag (in %v), want xy", got, took)
	}
	got, took := probe(2, at[0])
	t.Logf("the silent frame: %q in %v", got, took)
	if got != "" {
		t.Errorf("the frame that never answers takes %q of a finger's drag, want nothing", got)
	}
	if took < 250*time.Millisecond || took >= webProbeWait {
		t.Errorf("the answer for the frame that never answers came in %v, want after touch.js waited for it (300 ms) and within %v",
			took, webProbeWait)
	}
	if got, took := probe(3, at[1]); got != "xy" {
		t.Errorf("the answering frame after the silent one takes %q of a finger's drag (in %v), want xy", got, took)
	}
}
