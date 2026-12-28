// window.phone.call(capability, args): the page's way to system capabilities,
// answered by the shell's broker under the host app and the page's origin.
// The calls and their answers go as events to and from call.js, which reads
// the page's origin where the page's scripts cannot reach. A frame has no
// window.phone, only navigator.geolocation (below).
(function () {
  // Strict: a page's function these call learns nothing of them by its
  // caller (a strict one's is not given): neither their functions nor
  // their arguments.
  'use strict';
  if (window.phone) return;
  let n = 0;
  const waiting = {};
  window.addEventListener('kario-reply', function (e) {
    let a, r;
    try {
      a = JSON.parse(e.detail);
      r = JSON.parse(a.reply);
    } catch (err) {
      return;
    }
    const w = waiting[a.id];
    if (!w) return;
    delete waiting[a.id];
    if (r.ok) w.resolve(r.value); else w.reject(new Error(r.value));
  });
  const call = function (cap, args) {
    return new Promise(function (resolve, reject) {
      const id = ++n;
      waiting[id] = { resolve: resolve, reject: reject };
      window.dispatchEvent(new CustomEvent('kario-call', { detail: JSON.stringify({ id: id, cap: String(cap), args: args || {} }) }));
    });
  };
  if (window === window.top) window.phone = { call: call };

  // What the page's scripts could replace, as it is before they run: the
  // frames' messages below are read, stopped and made with these, and
  // neither they, view.c's KEY, a frame's state nor nav.js's question
  // (listens) go to a function of the page's or where one would see them
  // (an object's prototype, an array's). But in a frame whose document is
  // of the origin of the one above they may be that page's already:
  // WebKit keeps for the document the window, prototypes and all, of the
  // frame's first, empty one, which the page above reaches. So only the
  // top frame's bridge.js and one below another origin's (aloft, by what
  // no page changes) have the key.
  const ancestors = location.ancestorOrigins;
  const aloft = window !== window.top && (ancestors ? ancestors[0] !== location.origin : window.frameElement === null);
  const KEY = window === window.top || aloft ? /*KEY*/'' : '';
  // A frame of the top page's origin, as are all the frames between: nav.js
  // reaches its document (aim). The top's window, from which nav.js gives a
  // frame of another origin in such a one a long press, with the key.
  const reached = !aloft && window !== window.top && !!ancestors && Array.prototype.every.call(ancestors, function (o) {
    return o === location.origin;
  });
  const summit = window.top;
  const TOKEN = (function () {
    const b = crypto.getRandomValues(new Uint8Array(16));
    let s = '';
    for (let i = 0; i < 16; i++) s += (b[i] < 16 ? '0' : '') + b[i].toString(16);
    return s;
  })();
  const apply = Reflect.apply, setProto = Object.setPrototypeOf, starts = String.prototype.startsWith;
  const postTo = window.postMessage;
  const getter = function (o, name) {
    for (; o; o = Object.getPrototypeOf(o)) {
      const d = Object.getOwnPropertyDescriptor(o, name);
      if (d) return d.get;
    }
    return undefined;
  };
  const dataOf = getter(MessageEvent.prototype, 'data'), sourceOf = getter(MessageEvent.prototype, 'source');
  const stopNow = Event.prototype.stopImmediatePropagation, activeOf = getter(Document.prototype, 'activeElement');
  const prevent = Event.prototype.preventDefault, dispatch = EventTarget.prototype.dispatchEvent, Ev = Event;
  const bodyOf = getter(Document.prototype, 'body'), hiddenOf = getter(Document.prototype, 'hidden');
  const select = Document.prototype.querySelectorAll, sizeOf = getter(NodeList.prototype, 'length');
  const fromPoint = Document.prototype.elementFromPoint;
  const nameOf = getter(Element.prototype, 'localName');
  const fromPoints = Document.prototype.elementsFromPoint;
  // A video's own (nav.js's player, below): the keys play a frame's video
  // whatever its page made of these, as nav.js plays the top page's.
  const M = window.HTMLMediaElement && HTMLMediaElement.prototype, T = window.TimeRanges && TimeRanges.prototype;
  const playIt = M && M.play, pauseIt = M && M.pause, timeOf = M && Object.getOwnPropertyDescriptor(M, 'currentTime');
  const pausedOf = M && getter(M, 'paused'), endedOf = M && getter(M, 'ended'), seekableOf = M && getter(M, 'seekable');
  const rangesOf = T && getter(T, 'length'), startOf = T && T.start, endOf = T && T.end;
  const fullIt = Element.prototype.requestFullscreen || Element.prototype.webkitRequestFullscreen, thenOf = Promise.prototype.then;
  const fullOf = getter(Document.prototype, 'fullscreenElement') || getter(Document.prototype, 'webkitFullscreenElement');
  const kidOf = WeakMap.prototype.get, setKid = WeakMap.prototype.set;
  const frameGetters = function (C) { return C ? { win: getter(C.prototype, 'contentWindow'), doc: getter(C.prototype, 'contentDocument') } : null; };
  const IFRAME = frameGetters(window.HTMLIFrameElement), FRAME = frameGetters(window.HTMLFrameElement);

  // The keys a page listens for itself on its window, its document or its
  // body (a game, a slideshow, a map without a tabindex), noted from before
  // its first script as it adds them, and its handlers there, read by
  // their own getters (the property where there is none): nav.js gives
  // them to it while its ring is on nothing (listens), and is told when
  // the first comes.
  const add = EventTarget.prototype.addEventListener, remove = EventTarget.prototype.removeEventListener;
  const timer = setTimeout.bind(window), untimer = clearTimeout.bind(window), now = performance.now.bind(performance);
  const stringify = JSON.stringify, parse = JSON.parse;
  const KEYS = ['keydown', 'keypress', 'keyup'], ON = ['onkeydown', 'onkeypress', 'onkeyup'];
  const HANDLERS = ON.map(function (p) {
    return { p: p, win: getter(window, p), doc: getter(Document.prototype, p), el: getter(HTMLElement.prototype, p) };
  });
  const top = window === window.top, up = window.parent;
  const noted = new WeakSet();
  let listening = false;
  EventTarget.prototype.addEventListener = new Proxy(add, {
    apply: function (f, that, args) {
      if (args[1] && KEYS.indexOf(args[0]) >= 0) {
        if (that == null || that === window || that === document || that === document.documentElement || that === document.body) {
          if (!listening) {
            listening = true;
            changed();
          }
        } else if (!top && that instanceof Node && !noted.has(that)) {
          noted.add(that);
          changed();
        }
      }
      return Reflect.apply(f, that, args);
    },
  });

  // A key the page stopped (stopPropagation, stopImmediatePropagation,
  // cancelBubble) without preventing its default is the page's, wherever
  // it stopped it, and its default goes on, as in desktop browsers: an
  // arrow scrolls the page.
  const stopped = new WeakSet();
  ['stopPropagation', 'stopImmediatePropagation'].forEach(function (n) {
    Event.prototype[n] = new Proxy(Event.prototype[n], {
      apply: function (f, that, args) {
        if (that instanceof Event) stopped.add(that);
        return Reflect.apply(f, that, args);
      },
    });
  });
  const bubble = Object.getOwnPropertyDescriptor(Event.prototype, 'cancelBubble');
  if (bubble && bubble.set && bubble.configurable) {
    Object.defineProperty(Event.prototype, 'cancelBubble', Object.assign({}, bubble, {
      set: new Proxy(bubble.set, {
        apply: function (f, that, args) {
          if (that instanceof Event && args[0]) stopped.add(that);
          return Reflect.apply(f, that, args);
        },
      }),
    }));
  }

  // Real key events (WebKit's own, isTrusted) come from phone-webview alone.
  // In a frame every one is one the top frame's nav.js gave the page
  // (WebKit gives the keys to the frame the page's focus is in), or a list
  // box's space; this, the window's first key listener, sees them before
  // the page's scripts. Of one the page had, the default (an arrow's or a
  // page key's scroll, a keypress's) is prevented after the page's last
  // listener where the page let it by, for nav.js or the Shell to do what
  // the key does beside the page, and what became of it goes up to the top
  // frame (took) once the key is up. None types into a text field, whose
  // text is the system input method's: WebKit gives the keypress to a field
  // the page focuses in answer to the keydown. The top frame's are nav.js's
  // own, in its world.
  let held = null;
  const field = function (t) { return t instanceof Element && (t.matches('input,textarea,select') || t.isContentEditable); };
  const settle = function () {
    const h = held;
    if (!h) return;
    held = null;
    untimer(h.timer);
    for (let i = 0; i < h.n; i++) apply(remove, window, [h.lasts[i].type, h.lasts[i].last]);
    h.then(!(h.down && (!h.press || h.typed)));
  };
  // The keys of nav.js's steps through a frame's stops (stepped, below),
  // by name and by code.
  const WAYS = Object.assign(Object.create(null), { F20: 'in', F21: 'up', F22: 'down', F23: 'left', F24: 'right' });
  const CODES = Object.assign(Object.create(null), { 131: 'in', 132: 'up', 133: 'down', 134: 'left', 135: 'right' });
  const SCROLLS = /^(Arrow(Up|Down|Left|Right)|PageUp|PageDown|Home|End)$/;
  const gate = function (e) {
    if (!e.isTrusted) return;
    const way = WAYS[e.key] || CODES[e.keyCode];
    if (way) {
      e.preventDefault();
      e.stopImmediatePropagation();
      if (e.type === 'keydown') stepped(way, e.shiftKey ? 'enter' : e.ctrlKey ? 'on' : e.altKey ? 'full' : 'move');
      return;
    }
    // The space phone-webview makes for OK on a list box or a file field
    // the ring is on (press) opens it as WebKit's own.
    if (e.key === ' ' && e.target === rung() && opens(e.target)) return;
    if (e.type === 'keydown') {
      settle();
      const key = e.key;
      const then = function (taken) { tell('took', ',"name":' + stringify(String(key)) + ',"taken":' + !!taken + ',"sure":true'); };
      held = { then: then, lasts: Object.create(null), n: 0, timer: timer(settle, 1000), down: false, press: false, typed: false };
    }
    const h = held;
    if (!h) return;
    if (e.type === 'keyup') { settle(); return; }
    if (e.type === 'keypress') {
      h.press = true;
      if (field(e.target)) e.preventDefault();
    }
    const last = function (ev) {
      if (ev !== e || e.defaultPrevented || stopped.has(e)) return;
      if (e.type === 'keydown') h.down = true; else h.typed = true;
      if (e.type === 'keypress' || SCROLLS.test(e.key)) e.preventDefault();
    };
    apply(add, window, [e.type, last]);
    h.lasts[h.n++] = { type: e.type, last: last };
  };
  if (!top) KEYS.forEach(function (t) { add.call(window, t, gate, true); });

  // A frame (a game, a player a page embeds) tells the frame above it
  // whether it shows a video, its own or a frame's of its own (state:
  // video, 2 where one plays), for nav.js's full screen key, whether it
  // would hold the keys (state: its focus is on none of the browser's
  // controls and it listens for keys there or above, its window included,
  // or its focus is in a frame of its own that would, or on
  // nothing beside the only frame of its own a third of it or more that
  // would, which takes its focus as it takes the page's; not while its
  // ring, below, is on a stop that has not its focus, which OK clicks),
  // what became of each key it had (took, passed up from the frame the
  // page's focus is in alone), a finger's tap in it (tap) and paging
  // nothing in it had room for (paged, pageIn below): the top frame's
  // nav.js gives such a frame the keys as it gives them to the page.
  // These go to the frames' own listeners, never to the pages': in
  // the top frame nav.js's, in its world, and below it each window's first
  // message listener but touch.js's (which takes its own alone), which
  // reads them with the functions above, stops them, and does what they
  // say once their event is over (a page's function it calls would read
  // that as window.event). Between documents of one origin they are
  // plain, as either page could do what they say itself. Of a frame of
  // another origin the one above takes a state by its window, the others
  // only with the token it gives that frame's bridge.js alone (hi). A step
  // into a frame of another origin (enter, move) or paging it (page)
  // carries the key, and is made only for a sure one: a key of WebKit's
  // own, or such a step or one out of a frame (out) that was. For any
  // other, enter without the key only asks that frame in, for the real
  // keys after the step (stepped).
  const OWN = 'a[href],button,input,select,textarea,summary';
  const FRAMES = 'iframe,frame';
  const kids = new WeakMap(), NONE = Object.freeze({ holds: false, stops: false, video: 0 });
  const kid = function (w) { return (w && apply(kidOf, kids, [w])) || NONE; };
  const DS = Object.freeze(Object.assign(Object.create(null), { up: true, down: true, left: true, right: true }));
  const isWay = function (d) { return typeof d === 'string' && DS[d] === true; };
  let said = null, given = '';
  const kindOf = function (e) {
    try {
      const name = apply(nameOf, e, []);
      return name === 'iframe' ? IFRAME : name === 'frame' ? FRAME : null;
    } catch (err) {
      return null;
    }
  };
  // Frame element f's window, and whether its document is out of this
  // one's reach (far), or null.
  const windowOf = function (f) {
    const k = kindOf(f);
    try {
      const w = k && apply(k.win, f, []);
      return w ? { w: w, far: apply(k.doc, f, []) === null } : null;
    } catch (err) {
      return null;
    }
  };
  const listOf = function (sel) { return apply(select, document, [sel]); };
  const count = function (es) { return apply(sizeOf, es, []); };
  // This document's frame element that shows window w, with w and whether
  // its document is far, or null.
  const frameOf = function (w) {
    if (!w) return null;
    const fs = listOf(FRAMES);
    for (let i = 0, n = count(fs); i < n; i++) {
      const k = windowOf(fs[i]);
      if (k && k.w === w) return { f: fs[i], w: w, far: k.far };
    }
    return null;
  };
  // To a far window by its own postMessage, which no page of this origin
  // replaces.
  const send = function (w, far, s) {
    try {
      if (far) w.postMessage(s, '*');
      else apply(postTo, w, [s, '*']);
    } catch (err) {}
  };
  const tell = function (what, rest) {
    send(up, aloft, '{"kario_keys":"' + what + '"' + (given ? ',"token":' + stringify(given) : '') + (rest || '') + '}');
  };
  const relay = function (k, what, d, sure) {
    if (!k || !isWay(d)) return;
    const keyed = !k.far || (KEY !== '' && sure);
    if (!keyed && what !== 'enter') return;
    send(k.w, k.far, '{"kario_keys":"' + what + '"' + (k.far && keyed ? ',"key":"' + KEY + '"' : '') + ',"d":"' + d + '"}');
  };
  const on = function (get, o, p) { return !!(get ? apply(get, o, []) : o[p]); };
  const listens = function () {
    if (listening) return true;
    const body = apply(bodyOf, document, []);
    for (let i = 0; i < HANDLERS.length; i++) {
      const h = HANDLERS[i];
      if (on(h.win, window, h.p) || on(h.doc, document, h.p) || (body && on(h.el, body, h.p))) return true;
    }
    return false;
  };
  const heard = function (a) {
    for (let n = a; n; n = n.parentNode || n.host) {
      if (noted.has(n) || ON.some(function (p) { return !!n[p]; })) return true;
    }
    return listens();
  };
  const big = function (f) {
    const r = f.getBoundingClientRect(), W = innerWidth, H = innerHeight;
    const w = Math.min(r.right, W) - Math.max(r.left, 0), h = Math.min(r.bottom, H) - Math.max(r.top, 0);
    return w > 0 && h > 0 && 3 * w * h >= W * H;
  };
  // The page's own functions (big's) are called alike whatever the frames
  // said, here and in stops below.
  const bigKid = function () {
    const fs = listOf(FRAMES);
    let one = null, n = 0;
    for (let i = 0, c = count(fs); i < c; i++) {
      const f = fs[i], b = big(f), k = windowOf(f);
      if (b && k && kid(k.w).holds) {
        one = f;
        n++;
      }
    }
    return n === 1 ? one : null;
  };
  const focusOf = function () {
    const a = apply(activeOf, document, []);
    return a && a !== document.body && a !== document.documentElement ? a : null;
  };
  const would = function () {
    const a = apply(activeOf, document, []), r = rung();
    if (a && kindOf(a)) {
      const k = windowOf(a);
      return !!k && kid(k.w).holds;
    }
    if (r && r !== a) return false;
    if (a && a !== document.body && a !== document.documentElement && (a.matches(OWN) || a.isContentEditable)) return false;
    return heard(a) || (!top && !focusOf() && !!bigKid());
  };

  // A frame with stops of the ring (links, buttons and the other controls
  // nav.js counts, text fields to type into, editable regions, frames of
  // its own with stops) says so too (state: stops), for nav.js to take it
  // into its ring: the ring coming to it goes into it (enter), to its
  // first stop on its screen, its last coming up or left; its arrows then
  // go from stop to stop by nav.js's rule (nearest), into a frame of its
  // own with stops and on out of it, one more than its screen away paging
  // first (the box the ring's stop is in, else the frame's page: pager),
  // and past its last one a way back to the frame above it (out): with
  // more than a third of that one's screen left to scroll that way it pages
  // first, with less it scrolls to its end as the ring leaves, so that the
  // last of a form a few pixels taller than its frame takes no press of
  // its own. OK on a stop (press) is as nav.js's on one of the top page's.
  // An editable region is one stop, as on the top page: its root, which
  // takes the caret at its end, and nothing in it (a link, a picture). The
  // ring in a frame is its own (cur), drawn as nav.js draws the top page's:
  // WebKit draws none round a focused frame, and a page may hide its own.
  // It follows the frame's focus to a stop or to a frame of its own,
  // whatever that frame said, and a tap to a stop, is drawn on no frame
  // (its own stop has it), and goes once the page's focus left the frame.
  // A stop's name, and a text field's kind and text, are the Shell's by
  // call.js, never by these. The stops are found and measured with the
  // page's functions alike for every frame, whatever it said, and gone
  // through by these alone.
  const FOCUSABLE = 'a[href],button,input:not([type=hidden]),select,textarea,' +
    '[tabindex]:not([tabindex="-1"]),[onclick]';
  const TAPPABLE = FOCUSABLE + ',[role=button],[role=link],summary';
  const STOPS = FOCUSABLE + ',[contenteditable],video,' + FRAMES;
  const KINDS = ['text', 'search', 'email', 'url', 'password', 'tel', 'number'];
  const typable = function (e) {
    if (e.tagName === 'TEXTAREA') return !e.readOnly && !e.disabled;
    if (e.tagName === 'INPUT') return !e.readOnly && !e.disabled && KINDS.indexOf((e.type || 'text').toLowerCase()) >= 0;
    return e.isContentEditable && !(e.parentElement && e.parentElement.isContentEditable);
  };
  // The root of the editable region e is in, as nav.js's regionOf.
  const regionOf = function (e) {
    let r = null;
    for (let n = e; n instanceof Element && n.isContentEditable; n = n.parentElement) r = n;
    return r;
  };
  // e's box, in numbers of its own.
  const box = function (e) {
    const r = e.getBoundingClientRect();
    return { left: r.left, top: r.top, right: r.right, bottom: r.bottom, width: r.width, height: r.height };
  };
  const shown = function (e, r) {
    return r.width > 0 && r.height > 0 && getComputedStyle(e).visibility !== 'hidden' && !e.disabled;
  };
  // A video is a stop the keys play, as on the top page (nav.js's player):
  // OK plays or pauses it, ← and → go SEEK seconds back and on, each said
  // to call.js (kario-played, kario-seek) for the Shell's notice of where
  // it is, and the host app's full screen key shows it alone (full, below).
  const SEEK = 10;
  const player = function (e) {
    return !!playIt && apply(nameOf, e, []) === 'video' && !(e.parentElement && e.parentElement.closest('a[href],button'));
  };
  const playing = function (e) { return !apply(pausedOf, e, []) && !apply(endedOf, e, []); };
  const playPause = function (e) {
    if (playing(e)) {
      apply(pauseIt, e, []);
    } else {
      try {
        const p = apply(playIt, e, []);
        if (p && typeof p.catch === 'function') p.catch(function () {});
      } catch (err) {}
    }
    apply(dispatch, window, [new Ev('kario-played')]);
  };
  const seek = function (e, d) {
    const s = apply(seekableOf, e, []), n = apply(rangesOf, s, []);
    const start = n ? apply(startOf, s, [0]) : 0, end = n ? apply(endOf, s, [n - 1]) : 0;
    if (!(end > start)) return;
    const t = apply(timeOf.get, e, []) + d * SEEK;
    apply(timeOf.set, e, [t < start ? start : t > end ? end : t]);
    apply(dispatch, window, [new Ev('kario-seek')]);
  };
  // ← or → with the ring on a video seeks it: whether it was one.
  const sideways = function (d) {
    const e = rung();
    if (!e || !player(e) || (d !== 'left' && d !== 'right')) return false;
    seek(e, d === 'left' ? -1 : 1);
    return true;
  };
  const fullEl = function () { return fullOf ? apply(fullOf, document, []) : null; };
  // e as a stop, with its box (r) and its frame's window (k) if it is a
  // frame, or null.
  const stopOf = function (e) {
    const r = box(e), k = kindOf(e) && windowOf(e), root = regionOf(e), seen = shown(e, r);
    const is = seen && (root ? root === e && !kindOf(e) : kindOf(e) ? !!k && kid(k.w).stops : e.matches(FOCUSABLE) || player(e));
    return is ? { e: e, k: k, r: r } : null;
  };
  // The stops, in the page's order, by number (0 to n); while an element
  // of it is shown full screen, those in that element.
  const stops = function () {
    const es = listOf(STOPS), s = Object.create(null), full = fullEl();
    s.n = 0;
    for (let i = 0, c = count(es); i < c; i++) {
      const t = stopOf(es[i]);
      if (t && (!full || full.contains(t.e))) s[s.n++] = t;
    }
    return s;
  };
  // Whether it has a stop: one of its own ends the look, never one of its
  // frames'.
  const any = function () {
    const es = listOf(STOPS);
    let theirs = false;
    for (let i = 0, c = count(es); i < c; i++) {
      const t = stopOf(es[i]);
      if (t && !t.k) return true;
      if (t) theirs = true;
    }
    return theirs;
  };
  // A list box and a file field open as the system's (view.c's press-in).
  const opens = function (e) { return e.tagName === 'SELECT' || (e.tagName === 'INPUT' && e.type === 'file'); };
  const RING = '__phone_focus';
  let cur = null, look = null;
  // Whether the page's focus is in this frame's own document, not in a
  // frame of its own (its window's focus and blur say so): a frame above
  // that takes the focus out of a frame of its own leaves that one's
  // element the focus here (activeElement), which WebKit does not clear.
  let within = document.hasFocus();
  // The way the frame above asked this frame in (enter), with the key or
  // without, since the page's focus last came or went, or '': a real key
  // with Ctrl that way may take the ring in (stepped).
  let asked = '';
  const rung = function () { return cur && cur.isConnected && !kindOf(cur) ? cur : null; };
  const here = function () { return cur && cur.isConnected ? cur : focusOf(); };
  const ring = function (e) {
    if (cur && cur !== e) cur.classList.remove(RING);
    cur = e;
    if (e && !kindOf(e)) {
      if (!look) {
        look = document.createElement('style');
        look.textContent = '.' + RING + '{outline:3px solid #4ca3ff!important;outline-offset:1px;' +
          'background:rgba(76,163,255,.18)!important;border-radius:3px}' +
          'video.' + RING + ':fullscreen{outline:none!important;background:#000!important}';
      }
      if (!look.isConnected) document.documentElement.appendChild(look);
      e.classList.add(RING);
    }
    window.dispatchEvent(new Event('kario-ring'));
  };
  const mid = function (r) { return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; };
  // The nearest of the stops s past the edge of a, from's box, the way d
  // (a control on the same line a few pixels lower is not "down"), by the
  // gap between edges plus double the offset across. Up and down go a line
  // at a time: only the nearest one's line counts, those that start before
  // its middle, so that a link at the far end of the next line comes
  // before a control two lines on right under from. nav.js's ring goes by
  // the same rule (its step).
  const nearest = function (from, a, s, d) {
    const c = mid(a), T = 4, lines = d === 'down' || d === 'up';
    const gap = function (r) {
      return d === 'down' ? r.top - a.bottom : d === 'up' ? a.top - r.bottom : d === 'right' ? r.left - a.right : a.left - r.right;
    };
    let line = null;
    for (let i = 0; lines && i < s.n; i++) {
      const t = s[i];
      if (t.e !== from && gap(t.r) >= -T && (!line || gap(t.r) < gap(line.r))) line = t;
    }
    const m = line ? mid(line.r).y : 0;
    let best = null, bd = 1e9;
    for (let i = 0; i < s.n; i++) {
      const t = s[i], g = gap(t.r);
      if (t.e === from || g < -T || (line && (d === 'down' ? t.r.top >= m : t.r.bottom <= m))) continue;
      const p = mid(t.r), x = lines ? p.x - c.x : p.y - c.y, v = (g > 0 ? g : 0) + 2 * (x < 0 ? -x : x);
      if (v < bd) {
        bd = v;
        best = t;
      }
    }
    return best;
  };
  // What pages the frame the way by (1 down, -1 up), as nav.js pages the
  // top page (its pageOn): from element e up, the first box that scrolls
  // (an overflow-y of auto or scroll) with room that way, e too, in an
  // open shadow root too, else the frame's page where it has room; with
  // how far it goes that way and its screen (its height, the frame's at
  // most). null where none has room.
  const BOXES = /^(auto|scroll|overlay)$/;
  const pager = function (e, by) {
    const root = document.documentElement, own = getComputedStyle(root).overflowY !== 'visible';
    for (; e instanceof Element && e !== root && e !== document.scrollingElement; e = e.assignedSlot || e.parentElement || (e.parentNode && e.parentNode.host)) {
      if (e === document.body && !own) break;
      const left = by > 0 ? e.scrollHeight - e.clientHeight - e.scrollTop : e.scrollTop;
      if (left >= 1 && BOXES.test(getComputedStyle(e).overflowY)) return { e: e, left: left, screen: Math.min(e.clientHeight, innerHeight) };
    }
    const page = document.scrollingElement || root, left = by > 0 ? page.scrollHeight - innerHeight - scrollY : scrollY;
    return left >= 1 ? { e: null, left: left, screen: innerHeight } : null;
  };
  // p (pager's) scrolled a screen the way by, or to its end that way.
  const pageBy = function (p, by, end) {
    const o = { top: end ? (by > 0 ? (p.e || document.scrollingElement || document.documentElement).scrollHeight : 0) : by * p.screen * 0.8, behavior: 'instant' };
    if (p.e && end) p.e.scrollTo(o);
    else if (p.e) p.e.scrollBy(o);
    else if (end) scrollTo(o);
    else scrollBy(o);
  };
  // The ring and the focus to stop t; one that takes no focus leaves the
  // frame's on nothing, so that no field or frame of its own keeps it.
  const mark = function (t, d, sure) {
    const e = t.e;
    ring(e);
    if (t.k && e === apply(activeOf, document, [])) e.blur();
    try { e.focus(t.k ? { preventScroll: true, focusVisible: false } : { preventScroll: true }); } catch (err) {}
    const a = focusOf();
    if (a && a !== e) a.blur();
    if (a === e && !t.k && e.isContentEditable) try { const s = getSelection(); s.selectAllChildren(e); s.collapseToEnd(); } catch (err) {}
    e.scrollIntoView({ block: 'nearest' });
    if (t.k) relay(t.k, 'enter', d, sure);
    // Told now, before call.js names the stop (on a timer): an OK the
    // Shell sends on that name finds whether this frame holds the keys.
    changed();
  };
  // A step from from (a stop, or a frame of its own the steps came out
  // of); from none, into the frame. Where none is, out to the frame above,
  // but for a step in (quiet).
  const step = function (from, d, quiet, sure) {
    const s = stops(), H = innerHeight;
    let to = null;
    if (from) {
      to = nearest(from, box(from), s, d);
    } else {
      const back = d === 'up' || d === 'left';
      let on = null;
      for (let i = 0; i < s.n; i++) {
        const t = s[i];
        if (!to || back) to = t;
        if ((!on || back) && mid(t.r).y >= 0 && t.r.top < H) on = t;
      }
      to = on || to;
    }
    const by = d === 'down' ? 1 : d === 'up' ? -1 : 0, p = from && by && !fullEl() ? pager(from, by) : null;
    const far = to ? (d === 'down' && to.r.bottom > H * 1.8) || (d === 'up' && to.r.top < -H * 0.8) : !!p && p.left > p.screen / 3;
    if (far && p) {
      pageBy(p, by, false);
      return;
    }
    if (to) {
      mark(to, d, sure);
      return;
    }
    if (p) pageBy(p, by, false);
    if (!top && !quiet) tell('out', ',"d":"' + d + '","sure":' + !!sure);
  };
  const moved = function (d, sure) {
    const a = focusOf(), k = a && kindOf(a) && windowOf(a);
    if (k && kid(k.w).stops) relay(k, 'move', d, sure);
    else if (!sideways(d)) step(here(), d, false, sure);
  };
  // The top page's paging handed to the frame (nav.js's pageBox: up, down,
  // top or bottom) goes on in it as there: into the frame of its own the
  // page's focus is in, else from the ring's stop, else from what is under
  // its middle (in an open shadow root too), the first box with room that
  // way, else its page (pager); where none has room, the frame above goes
  // on from this one (paged). leave: the ring leaves its stop, but for a
  // text field being typed in, as nav.js's does for the host app's scroll.
  // A frame of another origin is given it with the key alone (sure, as a
  // step), and is else paged round as an element.
  const isTo = function (t) { return t === 'up' || t === 'down' || t === 'top' || t === 'bottom'; };
  const pageOn = function (e, to) {
    const by = to === 'down' || to === 'bottom' ? 1 : -1, p = pager(e, by);
    if (p) pageBy(p, by, to === 'top' || to === 'bottom');
    else tell('paged', ',"to":"' + to + '"');
  };
  const pageIn = function (to, leave, sure) {
    if (fullEl()) return;
    const a = apply(activeOf, document, []), r = rung(), x = innerWidth / 2, y = innerHeight / 2;
    let e = document.hasFocus() && a && kindOf(a) ? a : r;
    if (!e) {
      try { e = apply(fromPoint, document, [x, y]); } catch (err) {}
      for (let s = e && e.shadowRoot; s; s = e.shadowRoot) {
        const at = s.elementFromPoint(x, y);
        if (!at || at === e) break;
        e = at;
      }
    }
    if (leave && r && !(r === a && typable(r))) {
      ring(null);
      if (r === a) r.blur();
    }
    const k = e && kindOf(e) ? windowOf(e) : null;
    if (k && kid(k.w) !== NONE && (!k.far || (KEY !== '' && sure))) {
      send(k.w, k.far, '{"kario_keys":"page","to":"' + to + '"' + (leave ? ',"leave":true' : '') + (k.far ? ',"key":"' + KEY + '"' : '') + '}');
    } else {
      pageOn(e, to);
    }
  };
  // OK on the ring, as nav.js's activate on the top page's: a text field
  // the page took the focus from gets it back, a video plays or pauses,
  // any other stop is clicked; with the ring and the focus on nothing, the
  // ring goes in.
  const press = function () {
    const e = rung();
    if (!e) {
      if (!focusOf()) step(null, 'down', true, true);
    } else if (player(e)) {
      playPause(e);
    } else if (typable(e) && e !== apply(activeOf, document, [])) {
      e.focus();
    } else {
      e.click();
    }
  };
  // A finger's long press on the frame (nav.js's point, the spot passed
  // down to it in its own pixels: aim) puts its ring where a tap there
  // would, pressing nothing, as nav.js's does on the top page: on a frame
  // of its own with stops it goes on into that one, as from the top page,
  // and elsewhere it gives the stop the focus, none to a text field, and
  // leaves no other the focus. The frame the page's focus is in then has
  // its call.js say its stop, pointed: that answers the point. A frame of
  // another site gives its stop the focus, or one of its own frames, only
  // in the course of a user's gesture, so phone-webview makes keys for
  // that too (Ctrl and F20: onward), for AIM ms. Into another site's frame
  // from one with no key, of the top page's origin all the way up
  // (reached), the point goes from nav.js, which reaches those frames'
  // documents (its aimIn): this one gives it the page's focus alone.
  const AIM = 1000;
  let aimedAt = -Infinity, pointedAt = -Infinity;
  // The 2D part of what element e is drawn through, its own transforms and
  // its ancestors' (nav.js's turn).
  const rotation = function (v) {
    const p = v.trim().split(/\s+/);
    return p.length === 4 ? 'rotate3d(' + p.join(',') + ')' :
      p.length === 2 ? 'rotate' + p[0].toUpperCase() + '(' + p[1] + ')' : 'rotate(' + p[0] + ')';
  };
  const turn = function (e) {
    let m = new DOMMatrix();
    for (let n = e; n; n = n.assignedSlot || n.parentElement || (n.parentNode && n.parentNode.host) || null) {
      const s = getComputedStyle(n);
      if (s.display === 'contents' || (n !== e && s.display === 'inline')) continue;
      let t = new DOMMatrix();
      try {
        if (s.rotate && s.rotate !== 'none') t = t.multiply(new DOMMatrix(rotation(s.rotate)));
        if (s.scale && s.scale !== 'none') {
          const k = s.scale.trim().split(/\s+/);
          t = t.multiply(new DOMMatrix('scale(' + k[0] + ',' + (k[1] || k[0]) + ')'));
        }
        if (s.transform && s.transform !== 'none') t = t.multiply(new DOMMatrix(s.transform));
      } catch (err) {}
      m = t.multiply(m);
    }
    return m;
  };
  // Where x, y of this viewport is in frame f's (touch.js's inside), or
  // null.
  const inside = function (f, x, y) {
    const r = f.getBoundingClientRect(), s = getComputedStyle(f), m = turn(f);
    const left = parseFloat(s.paddingLeft) || 0, right = parseFloat(s.paddingRight) || 0;
    const above = parseFloat(s.paddingTop) || 0, below = parseFloat(s.paddingBottom) || 0;
    const W = f.offsetWidth, H = f.offsetHeight, ax = m.a * W, bx = m.c * H, ay = m.b * W, by = m.d * H;
    const x0 = Math.min(0, ax, bx, ax + bx), y0 = Math.min(0, ay, by, ay + by);
    const w = Math.max(0, ax, bx, ax + bx) - x0, h = Math.max(0, ay, by, ay + by) - y0;
    const k = w >= h ? r.width / w : r.height / h, det = m.a * m.d - m.b * m.c;
    const u = (x - r.left) / k + x0, v = (y - r.top) / k + y0;
    const fx = (m.d * u - m.c * v) / det - f.clientLeft - left, fy = (m.a * v - m.b * u) / det - f.clientTop - above;
    if (!(fx - fx === 0) || !(fy - fy === 0) || fx < 0 || fy < 0 || fx >= f.clientWidth - left - right ||
      fy >= f.clientHeight - above - below) return null;
    if (f.hasAttribute('sandbox') && !/(^|\s)allow-scripts(\s|$)/i.test(f.getAttribute('sandbox'))) return null;
    return { x: fx, y: fy };
  };
  const conclude = function () {
    if (now() - aimedAt > AIM || !within || !document.hasFocus()) return;
    aimedAt = -Infinity;
    apply(dispatch, window, [new Ev('kario-pointed')]);
  };
  const aim = function (x, y, sure) {
    aimedAt = -Infinity;
    pointedAt = now();
    let hit = null;
    try { hit = apply(fromPoint, document, [x, y]); } catch (err) {}
    if (!(hit instanceof Element)) hit = null;
    const k = hit && kindOf(hit) ? windowOf(hit) : null, p = k && kid(k.w).stops ? inside(hit, x, y) : null;
    const keyed = !!k && (!k.far || (KEY !== '' && sure));
    if (p && (keyed || reached)) {
      ring(hit);
      if (hit !== apply(activeOf, document, [])) try { hit.focus({ preventScroll: true, focusVisible: false }); } catch (err) {}
      if (keyed) send(k.w, k.far, '{"kario_keys":"point","x":' + p.x + ',"y":' + p.y + (k.far ? ',"key":"' + KEY + '"' : '') + '}');
      changed();
      return;
    }
    const at = hit && !kindOf(hit) ? hit : null, label = at && at.closest('label');
    const t = at && (regionOf(at) || at.closest(TAPPABLE) || (label && label.control));
    const to = t && shown(t, box(t)) ? t : null;
    ring(to);
    if (to && !typable(to)) try { to.focus({ preventScroll: true }); } catch (err) {}
    const a = focusOf();
    if (a && a !== to) a.blur();
    changed();
    aimedAt = now();
    conclude();
  };
  const onward = function () {
    if (now() - pointedAt > AIM || !within || !document.hasFocus()) return;
    const r = cur && cur.isConnected ? cur : null;
    if (r && kindOf(r)) {
      if (r === apply(activeOf, document, [])) r.blur();
      try { r.focus({ preventScroll: true, focusVisible: false }); } catch (err) {}
    } else if (r && (!typable(r) || now() - hintedAt <= AIM) && r !== apply(activeOf, document, [])) {
      try { r.focus({ preventScroll: true }); } catch (err) {}
      const a = focusOf();
      if (a && a !== r) a.blur();
    }
    conclude();
  };

  // Link hints (nav.js's) on this frame's stops: the frame above asks
  // where those shown within c are (hints: c its part on the screen, in
  // this frame's pixels), and has the middles of their boxes, in the
  // page's order, a frame of its own's in its place, asked the same way
  // for up to wait ms less HINT_STEP and those of them this frame covers
  // left out (hinted); then the labels of those it took (hint-codes, ''
  // for none), drawn here as nav.js draws its own, z times as big; the
  // letters typed since (hint-typed); and the end (hint-end), with the
  // label typed where it is this frame's: the ring goes to that control,
  // or to the frame of its own whose it is, the page's focus with it as a
  // long press's (aim), and phone-webview's keys take the focus on to it
  // (onward, a text field too) and press it (press). Where the hints only
  // bring the ring (focus), call.js says the control picked (kario-picked).
  const HINT_STEP = 50, HINT_MAX = 512;
  const HINT_SET = Object.freeze(Object.assign(Object.create(null), { a: 1, s: 1, d: 1, f: 1, g: 1, h: 1, j: 1, k: 1 }));
  const isCode = function (s) {
    if (typeof s !== 'string' || s.length > 8) return false;
    for (let i = 0; i < s.length; i++) if (HINT_SET[s[i]] !== 1) return false;
    return true;
  };
  // A message's list of numbers, at most max of them, copied; or null.
  const numbers = function (a, max) {
    if (!a || typeof a !== 'object' || typeof a.length !== 'number' || a.length > max) return null;
    const out = [];
    for (let i = 0; i < a.length; i++) {
      const x = a[i];
      if (typeof x !== 'number' || x - x !== 0) return null;
      out[i] = x;
    }
    return out;
  };
  let hinting = null, hintedAt = -Infinity;
  // Frame f's document in this viewport, as inside maps a point: where its
  // top left is, its scale and its size.
  const framing = function (f) {
    const r = f.getBoundingClientRect(), s = getComputedStyle(f);
    const kx = f.offsetWidth ? r.width / f.offsetWidth : 1, ky = f.offsetHeight ? r.height / f.offsetHeight : 1;
    const left = parseFloat(s.paddingLeft) || 0, right = parseFloat(s.paddingRight) || 0;
    const above = parseFloat(s.paddingTop) || 0, below = parseFloat(s.paddingBottom) || 0;
    return { x: r.left + (f.clientLeft + left) * kx, y: r.top + (f.clientTop + above) * ky, kx: kx, ky: ky,
      w: f.clientWidth - left - right, h: f.clientHeight - above - below };
  };
  // The part of f's document shown within c, in its pixels, or null.
  const clipOf = function (f, c) {
    if (f.hasAttribute('sandbox') && !/(^|\s)allow-scripts(\s|$)/i.test(f.getAttribute('sandbox'))) return null;
    const g = framing(f);
    const x0 = Math.max(0, (c[0] - g.x) / g.kx), y0 = Math.max(0, (c[1] - g.y) / g.ky);
    const x1 = Math.min(g.w, (c[2] - g.x) / g.kx), y1 = Math.min(g.h, (c[3] - g.y) / g.ky);
    return x1 - x0 >= 1 && y1 - y0 >= 1 ? [x0, y0, x1, y1] : null;
  };
  // As nav.js's hintAt within c: the middle and the top left of the first
  // box of e's that shows e there, or null.
  const hintAt = function (e, c) {
    const rs = e.getClientRects();
    for (let i = 0; i < rs.length; i++) {
      const r = rs[i];
      const x0 = Math.max(r.left, c[0]), y0 = Math.max(r.top, c[1]), x1 = Math.min(r.right, c[2]), y1 = Math.min(r.bottom, c[3]);
      if (x1 - x0 < 1 || y1 - y0 < 1) continue;
      const x = (x0 + x1) / 2, y = (y0 + y1) / 2;
      let hit = null;
      try { hit = apply(fromPoint, document, [x, y]); } catch (err) {}
      if (!hit || hit === e || e.contains(hit) || hit.contains(e) || hit.control === e) return { x: x, y: y, left: x0, top: y0 };
    }
    return null;
  };
  const keyed = function (k) { return k.far ? ',"key":"' + KEY + '"' : ''; };
  const hintAsk = function (c, wait) {
    hintEnd('', false);
    const s = stops(), items = [];
    let n = 0, asked = 0;
    for (let i = 0; i < s.n; i++) {
      const t = s[i];
      if (!t.k) {
        const p = hintAt(t.e, c);
        if (p) items[n++] = { e: t.e, p: p, code: '' };
        continue;
      }
      const cc = wait >= 2 * HINT_STEP && (!t.k.far || KEY !== '') ? clipOf(t.e, c) : null;
      if (!cc) continue;
      items[n++] = { f: t.e, k: t.k, at: null, codes: null };
      asked++;
      send(t.k.w, t.k.far, '{"kario_keys":"hints","c":[' + cc[0] + ',' + cc[1] + ',' + cc[2] + ',' + cc[3] + '],"wait":' +
        (wait - 2 * HINT_STEP) + keyed(t.k) + '}');
    }
    hinting = { c: c, items: items, n: n, waiting: 0, said: false, host: null, typed: '', z: 1, raf: 0, again: null };
    if (asked) hinting.waiting = timer(hintSay, Math.max(0, wait - HINT_STEP));
    else hintSay();
  };
  const hintSay = function () {
    const h = hinting;
    if (!h || h.said) return;
    untimer(h.waiting);
    h.said = true;
    let at = '', m = 0;
    for (let i = 0; i < h.n && m < HINT_MAX; i++) {
      const it = h.items[i];
      if (it.e) {
        at += (m++ ? ',' : '') + it.p.x + ',' + it.p.y;
        continue;
      }
      for (let j = 0; it.at && j < it.at.length; j++) if (it.at[j]) at += (m++ ? ',' : '') + it.at[j].x + ',' + it.at[j].y;
    }
    tell('hinted', ',"at":[' + at + ']');
  };
  // A frame of this frame's answer (hinted): where those points are here.
  const hintedFrom = function (f, at) {
    const h = hinting;
    if (!h || h.said) return;
    let it = null;
    for (let i = 0; i < h.n; i++) if (h.items[i].f === f && !h.items[i].at) it = h.items[i];
    if (!it) return;
    const g = framing(f);
    it.at = [];
    for (let i = 0, j = 0; i + 1 < at.length && j < HINT_MAX; i += 2, j++) {
      const x = g.x + at[i] * g.kx, y = g.y + at[i + 1] * g.ky;
      let hit = null;
      try { hit = apply(fromPoint, document, [x, y]); } catch (err) {}
      it.at[j] = x >= h.c[0] && y >= h.c[1] && x < h.c[2] && y < h.c[3] && hit === f ? { x: x, y: y } : null;
    }
    for (let i = 0; i < h.n; i++) if (h.items[i].f && !h.items[i].at) return;
    hintSay();
  };
  const css = function (e, p) { for (const k in p) e.style.setProperty(k, p[k], 'important'); };
  const HINT_HOST = {
    all: 'initial', display: 'block', position: 'fixed', left: '0', top: '0', right: '0', bottom: '0',
    overflow: 'hidden', 'pointer-events': 'none', 'z-index': '2147483647',
  };
  const hintLabel = function (z) {
    return {
      display: 'block', position: 'absolute', margin: '0', padding: '0 ' + 2 * z + 'px',
      font: 'bold ' + 12 * z + 'px/' + 14 * z + 'px sans-serif',
      color: '#1a1a1a', background: '#ffd83d', border: '1px solid #8c6d00', 'border-radius': 3 * z + 'px',
      'box-shadow': '0 1px 2px rgba(0,0,0,.4)', 'white-space': 'nowrap', 'pointer-events': 'none',
    };
  };
  const hintPlace = function () {
    const h = hinting;
    if (!h || !h.host) return;
    h.raf = 0;
    for (let i = 0; i < h.n; i++) {
      const it = h.items[i];
      if (!it.s) continue;
      const p = it.e.isConnected && shown(it.e, box(it.e)) ? hintAt(it.e, h.c) : null;
      const on = !!p && it.code.slice(0, h.typed.length) === h.typed;
      it.s.style.setProperty('display', on ? 'block' : 'none', 'important');
      if (!on) continue;
      it.done.data = h.typed.toUpperCase();
      it.rest.data = it.code.slice(h.typed.length).toUpperCase();
      css(it.s, {
        left: Math.max(0, Math.min(p.left, innerWidth - it.s.offsetWidth)) + 'px',
        top: Math.max(0, Math.min(p.top, innerHeight - it.s.offsetHeight)) + 'px',
      });
    }
  };
  const hintDraw = function (codes, z) {
    const h = hinting;
    if (!h || !h.said || h.host) return;
    h.z = z;
    const host = document.createElement('div'), root = host.attachShadow({ mode: 'closed' });
    css(host, HINT_HOST);
    let i = 0;
    const next = function () { const c = codes[i++]; return isCode(c) ? c : ''; };
    for (let j = 0; j < h.n; j++) {
      const it = h.items[j];
      if (it.f) {
        if (!it.at) continue;
        let list = '';
        it.codes = [];
        for (let a = 0; a < it.at.length; a++) {
          it.codes[a] = it.at[a] ? next() : '';
          list += (a ? ',"' : '"') + it.codes[a] + '"';
        }
        send(it.k.w, it.k.far, '{"kario_keys":"hint-codes","codes":[' + list + '],"z":' + z + keyed(it.k) + '}');
        continue;
      }
      it.code = next();
      if (!it.code) continue;
      const s = document.createElement('span'), typed = document.createElement('span');
      it.done = document.createTextNode('');
      it.rest = document.createTextNode('');
      css(s, hintLabel(z));
      css(typed, { color: '#8c6d00' });
      typed.appendChild(it.done);
      s.appendChild(typed);
      s.appendChild(it.rest);
      root.appendChild(s);
      it.s = s;
    }
    document.documentElement.appendChild(host);
    h.host = host;
    h.again = function () { if (hinting === h && !h.raf) h.raf = requestAnimationFrame(hintPlace); };
    add.call(document, 'scroll', h.again, true);
    add.call(window, 'resize', h.again);
    hintPlace();
  };
  const hintTyped = function (typed) {
    const h = hinting;
    if (!h || !h.host) return;
    h.typed = typed;
    for (let i = 0; i < h.n; i++) {
      const it = h.items[i];
      if (it.f && it.codes) send(it.k.w, it.k.far, '{"kario_keys":"hint-typed","typed":"' + typed + '"' + keyed(it.k) + '}');
    }
    hintPlace();
  };
  const hintEnd = function (code, focus) {
    const h = hinting;
    if (!h) return;
    hinting = null;
    untimer(h.waiting);
    if (h.raf) cancelAnimationFrame(h.raf);
    if (h.host) {
      apply(remove, document, ['scroll', h.again, true]);
      apply(remove, window, ['resize', h.again]);
      h.host.remove();
    }
    let to = null;
    for (let i = 0; code && i < h.n; i++) {
      const it = h.items[i];
      if (it.e && it.code === code) to = it;
      for (let j = 0; it.f && it.codes && j < it.codes.length; j++) if (it.codes[j] === code) to = it;
    }
    if (to) {
      pointedAt = now();
      hintedAt = focus ? -Infinity : pointedAt;
      if (focus && !to.f && to.e.isConnected) apply(dispatch, window, [new Ev('kario-picked')]);
      if (to.f) {
        ring(to.f);
        if (to.f !== apply(activeOf, document, [])) try { to.f.focus({ preventScroll: true, focusVisible: false }); } catch (err) {}
      } else if (to.e.isConnected && typable(to.e)) {
        // Focused before this frame has the page's focus, a field would
        // have no focus event once it came: onward gives it the focus.
        ring(to.e);
        const a = focusOf();
        if (a) a.blur();
        changed();
      } else if (to.e.isConnected) {
        mark({ e: to.e, k: null }, 'down', true);
      }
    }
    for (let i = 0; i < h.n; i++) {
      const it = h.items[i];
      if (it.f) send(it.k.w, it.k.far, '{"kario_keys":"hint-end"' + (it === to ? ',"code":"' + code + '","focus":' + !!focus : '') + keyed(it.k) + '}');
    }
    if (to && to.f) changed();
  };
  // A frame of another site gives the focus to its own stops only in the
  // course of a user's gesture until it had one (WebKit's rule), and a
  // message from the frame above is none. So nav.js's steps through the
  // stops are key presses of WebKit's own, which phone-webview makes for
  // them, of keys no phone has (WAYS), going to the frame the page's focus
  // is in: F21 to F24 a step up, down, left or right from its ring
  // (move), with Shift into it from the frame above (enter: its first stop,
  // or its last up or left), with Ctrl on into a frame the step before
  // gave the focus to (on: the focus to its ring's stop, which a message
  // gave none; and where the frame above asked it in that way since the
  // focus came, as one asks that has no key to step in with, a step in as
  // with Shift, or on into the frame of its own its ring is on; only while
  // the page's focus is in the frame itself, as WebKit may send one late:
  // to the frame the ring just left, above it, or after the next step,
  // which may go another way).
  // F20 before a key nav.js gives a frame (in) takes the focus on into the
  // frame that would hold the keys for one with none; with Shift it is OK
  // (press), with Ctrl the focus to where a long press put the ring
  // (onward), with Alt the host app's full screen key (full). F23 and F24
  // with the ring on a video seek it. They are this frame's alone: its
  // page has none of them, nor of their default.
  const stepped = function (way, how) {
    if (how === 'full') {
      if (way === 'in') full();
    } else if (way === 'in' && how === 'enter') {
      press();
    } else if (way === 'in' && how === 'on') {
      onward();
    } else if (way === 'in') {
      const b = !focusOf() && !heard(null) && bigKid();
      if (b) try { b.focus({ preventScroll: true, focusVisible: false }); } catch (err) {}
    } else if (how === 'move') {
      asked = '';
      if (!sideways(way)) step(here(), way, false, true);
    } else if (how === 'enter') {
      asked = '';
      step(null, way, true, true);
    } else if (within && document.hasFocus()) {
      const r = cur && cur.isConnected ? cur : null, k = r && kindOf(r) && windowOf(r);
      if (r && !k && r !== apply(activeOf, document, [])) {
        mark({ e: r, k: null }, way, true);
      } else if (asked === way) {
        asked = '';
        if (!r) step(null, way, true, true);
        else if (k) mark({ e: r, k: k }, way, true);
      }
    }
  };
  // The host app's full screen key in the frame the page's focus is in
  // (nav.js's, for a frame that said it shows a video): the ring's video
  // shown alone, else the one playing, else the one most on screen, as
  // nav.js picks one on the top page, the ring going to it; with none of
  // its own, the focus and the ring go to the frame of its own that said
  // it shows one (one playing first), for the next of the keys
  // phone-webview makes for it. It asks no more while one of its own is
  // shown, nor while its last request goes on (WebKit takes a moment), for
  // FULL ms at most.
  const FULL = 1000;
  let fullAt = -Infinity, asking = null;
  const full = function () {
    if (!fullIt || fullEl() || (asking && now() - fullAt < FULL)) return;
    const W = innerWidth, H = innerHeight;
    const area = function (r) {
      const w = (r.right < W ? r.right : W) - (r.left > 0 ? r.left : 0), h = (r.bottom < H ? r.bottom : H) - (r.top > 0 ? r.top : 0);
      return w > 0 && h > 0 ? w * h : 0;
    };
    const r = rung();
    let v = r && player(r) ? r : null;
    if (!v) {
      const es = listOf('video');
      let most = -1;
      for (let i = 0, c = count(es); i < c; i++) {
        const e = es[i], b = box(e);
        if (!player(e) || !shown(e, b)) continue;
        if (playing(e)) {
          v = e;
          break;
        }
        if (area(b) > most) {
          v = e;
          most = area(b);
        }
      }
    }
    if (!v) {
      const fs = listOf(FRAMES);
      let f = null, best = 0, most = -1;
      for (let i = 0, c = count(fs); i < c; i++) {
        const k = windowOf(fs[i]), m = k ? kid(k.w).video : 0, a = area(box(fs[i]));
        if (m > best || (m && m === best && a > most)) {
          f = fs[i];
          best = m;
          most = a;
        }
      }
      if (!f) return;
      ring(f);
      if (f !== apply(activeOf, document, [])) try { f.focus({ preventScroll: true, focusVisible: false }); } catch (err) {}
      changed();
      return;
    }
    fullAt = now();
    if (v !== cur) ring(v);
    changed();
    try {
      const p = apply(fullIt, v, []), done = function () { if (asking === p) asking = null; };
      asking = p || true;
      if (p) apply(thenOf, p, [done, done]);
    } catch (err) {
      asking = null;
    }
  };

  // nav.js, in the top frame's world of its own, asks whether the page
  // listens for keys itself (listens) by an event named with view.c's KEY,
  // which no page has, so that none answers it nor learns that it was
  // asked: this listener alone hears it, and cancels it for yes. Another
  // tells nav.js when the first comes. Without a key nav.js takes the page
  // for one that does not.
  const told = function () { apply(dispatch, window, [new Ev('kario-told-' + KEY)]); };
  if (top && KEY) add.call(window, 'kario-listens-' + KEY, function (e) { if (listens()) apply(prevent, e, []); });

  // 2 where it shows a video that plays, its own or a frame's of its own
  // (by that frame's state), 1 where it shows one, 0 where none.
  const videos = function () {
    const es = listOf('video'), fs = listOf(FRAMES);
    let v = 0;
    for (let i = 0, c = count(es); i < c; i++) {
      const e = es[i];
      if (!player(e) || !shown(e, box(e))) continue;
      if (playing(e)) return 2;
      v = 1;
    }
    for (let i = 0, c = count(fs); i < c; i++) {
      const k = windowOf(fs[i]), m = k ? kid(k.w).video : 0;
      if (m > v) v = m;
    }
    return v;
  };
  const changed = function () {
    if (top) {
      if (KEY) timer(told, 0);
      return;
    }
    const holds = !!would(), has = any(), video = videos(), k = holds + ',' + has + ',' + video;
    if (k === said) return;
    said = k;
    tell('state', ',"holds":' + holds + ',"stops":' + has + ',"video":' + video);
  };
  if (!top) add.call(window, 'message', function (e) {
    const s = apply(dataOf, e, []);
    if (typeof s !== 'string' || !apply(starts, s, ['{"kario_keys"'])) return;
    apply(stopNow, e, []);
    let m;
    try {
      m = parse(s);
    } catch (err) {
      return;
    }
    if (!m || typeof m !== 'object') return;
    setProto(m, null);
    const from = apply(sourceOf, e, []), what = m.kario_keys, d = m.d;
    if (from === up || (aloft && what === 'point' && from === summit)) {
      if (what === 'hi') {
        if (typeof m.token === 'string') given = m.token;
      } else if ((what === 'enter' || what === 'move') && isWay(d)) {
        if (what === 'enter') asked = d;
        if (!aloft || (KEY !== '' && m.key === KEY)) {
          timer(function () {
            if (what === 'enter') step(null, d, true, aloft);
            else moved(d, aloft);
          }, 0);
        }
      } else if (what === 'point' && typeof m.x === 'number' && typeof m.y === 'number') {
        const x = m.x, y = m.y;
        if (!aloft || (KEY !== '' && m.key === KEY)) timer(function () { aim(x, y, aloft); }, 0);
      } else if ((what === 'hints' || what === 'hint-codes' || what === 'hint-typed' || what === 'hint-end') &&
        (!aloft || (KEY !== '' && m.key === KEY))) {
        const c = numbers(m.c, 4), wait = m.wait, codes = m.codes, z = m.z, typed = m.typed, code = m.code, focus = m.focus === true;
        timer(function () {
          if (what === 'hints' && c && c.length === 4 && typeof wait === 'number' && wait - wait === 0) hintAsk(c, wait);
          else if (what === 'hint-codes' && codes && typeof codes === 'object' && typeof z === 'number' && z >= 1 && z <= 3) hintDraw(codes, z);
          else if (what === 'hint-typed' && isCode(typed)) hintTyped(typed);
          else if (what === 'hint-end') hintEnd(isCode(code) ? code : '', focus);
        }, 0);
      } else if (what === 'page' && isTo(m.to)) {
        const to = m.to, leave = m.leave === true;
        if (!aloft || (KEY !== '' && m.key === KEY)) timer(function () { pageIn(to, leave, aloft); }, 0);
      }
      return;
    }
    const k = frameOf(from);
    if (!k) return;
    if (what === 'state') {
      apply(setKid, kids, [from, { holds: m.holds === true, stops: m.stops === true, video: m.video === 1 || m.video === 2 ? m.video : 0 }]);
      if (k.far) send(k.w, true, '{"kario_keys":"hi","token":"' + TOKEN + '"}');
      timer(changed, 0);
      return;
    }
    if (k.far && m.token !== TOKEN) return;
    const f = k.f, focused = f === apply(activeOf, document, []), sure = k.far && m.sure === true;
    const name = m.name, taken = m.taken !== false, at = what === 'hinted' ? numbers(m.at, 2 * HINT_MAX) : null, to = m.to;
    timer(function () {
      if (at) {
        hintedFrom(f, at);
      } else if (what === 'took' && focused && typeof name === 'string') {
        tell('took', ',"name":' + stringify(name) + ',"taken":' + taken + ',"sure":' + sure);
      } else if (what === 'tap') {
        ring(null);
        tell('tap');
      } else if (what === 'out' && focused && isWay(d)) {
        step(f, d, false, sure);
      } else if (what === 'paged' && isTo(to)) {
        pageOn(f, to);
      }
    }, 0);
  }, true);
  if (!top) {
    const later = function () { timer(changed, 0); };
    ['focusin', 'focusout', 'DOMContentLoaded'].forEach(function (t) { add.call(document, t, later, true); });
    ['play', 'pause', 'ended', 'emptied', 'loadedmetadata'].forEach(function (t) { add.call(document, t, later, true); });
    add.call(document, 'focusin', function (e) {
      const t = e.target;
      if (t !== cur && t instanceof Element && document.hasFocus() && (kindOf(t) || stopOf(t))) ring(t);
    }, true);
    add.call(window, 'load', later);
    add.call(window, 'resize', later);
    add.call(window, 'focus', function (e) {
      if (e.target !== window) return;
      within = true;
      asked = '';
      said = null;
      const b = !focusOf() && !heard(null) && bigKid();
      if (b) try { b.focus({ preventScroll: true, focusVisible: false }); } catch (err) {}
      later();
      conclude();
    });
    // The view hidden (another of the app's pages shown) takes the focus
    // from the frame it is in, and gives it back there shown again: the
    // ring stays on for then.
    add.call(window, 'blur', function (e) {
      if (e.target !== window) return;
      within = false;
      asked = '';
      timer(function () { if (cur && !document.hasFocus() && !apply(hiddenOf, document, [])) ring(null); }, 0);
    });
    // The stops come and go with the page's scripts (a sign-in form built
    // once its frame loaded, a banner shown).
    let soon = false;
    new MutationObserver(function () {
      if (soon) return;
      soon = true;
      timer(function () { soon = false; changed(); }, 250);
    }).observe(document, { childList: true, subtree: true, attributes: true,
      attributeFilter: ['type', 'disabled', 'readonly', 'contenteditable', 'hidden', 'href', 'tabindex', 'onclick', 'class', 'style'] });
    // A tap is its touch (view.c's TAP_TOUCH), as in nav.js: the click a
    // second after it is none. On a player's own layers it rings the video
    // under them, as nav.js does.
    let tapped = -Infinity, touched = -Infinity;
    const videoAt = function (x, y) {
      let es = null;
      try { es = apply(fromPoints, document, [x, y]); } catch (err) {}
      for (let i = 0, n = es ? es.length : 0; i < n; i++) if (player(es[i]) && shown(es[i], box(es[i]))) return es[i];
      return null;
    };
    const tapOn = function (hit, x, y) {
      const label = hit && hit.closest('label');
      const t = hit && (regionOf(hit) || hit.closest(TAPPABLE) || (label && label.control) || videoAt(x, y));
      ring(t && shown(t, box(t)) ? t : null);
      tell('tap');
    };
    const tap = function (e) {
      if (!e.isTrusted || e.pointerType === 'touch' || now() - tapped < 100 || now() - touched < 1000) return;
      tapped = now();
      tapOn(e.target instanceof Element ? e.target : null, e.clientX, e.clientY);
    };
    add.call(window, 'pointerdown', tap, true);
    add.call(window, 'mousedown', tap, true);
    add.call(window, 'touchstart', function (e) {
      const t = e.changedTouches[0];
      if (!e.isTrusted || !t || t.identifier !== 1) return;
      tapped = touched = now();
      tapOn(e.target instanceof Element ? e.target : null, t.clientX, t.clientY);
    }, { capture: true, passive: true });
    changed();
  }

  // navigator.geolocation asks the system (location.get), as a phone's own
  // browser does: the user allows the site in the system's dialog once, and
  // Settings › App permissions keeps the answer. WebKit's own is not the
  // page's here (view.c's on_permission; the phone's WebKit is built without
  // one). A page that is not secure gets none, as in any browser. A frame
  // asks under the top page's origin where the frames above it let it, by
  // their permissions policy, and is refused where they do not, as is a
  // page its own Permissions-Policy header forbids it (call.js).
  // watchPosition asks again every second while the page shows, every five
  // after a failure, and gives up once the user said no.
  if (!window.isSecureContext) return;
  const DENIED = 1, UNAVAILABLE = 2, TIMEOUT = 3;
  // The broker's words (shell/broker.go, ui.ErrLocationTimeout), and
  // call.js's for a frame its permissions policy refuses.
  const codeOf = function (m) {
    if (/permission denied by user|permission not declared in manifest|by its permissions policy/.test(m)) return DENIED;
    return m === 'no location fix in time' ? TIMEOUT : UNAVAILABLE;
  };

  // navigator.permissions.query({name: 'geolocation'}) says the system's
  // answer for the page (location.get's state: granted, denied, or prompt
  // while the system would ask), asking nobody; WebKit knows nothing of
  // it. Its statuses change, and fire change, as the page's requests learn
  // of another answer.
  const meta = new WeakMap(), statuses = [];
  const learnt = function (state) {
    for (let i = statuses.length - 1; i >= 0; i--) {
      const s = statuses[i].deref(), m = s && meta.get(s);
      if (!m) statuses.splice(i, 1);
      else if (m.state !== state) {
        m.state = state;
        s.dispatchEvent(new Event('change'));
      }
    }
  };
  const Permissions = window.Permissions, Status = window.PermissionStatus;
  if (Permissions && typeof Permissions.prototype.query === 'function' && typeof Status === 'function' && typeof WeakRef === 'function') {
    const native = Permissions.prototype.query;
    const GeoStatus = function () {};
    GeoStatus.prototype = Object.create(Status.prototype, {
      name: { configurable: true, enumerable: true, get: function () { return 'geolocation'; } },
      state: { configurable: true, enumerable: true, get: function () { const m = meta.get(this); return m ? m.state : undefined; } },
      onchange: {
        configurable: true, enumerable: true,
        get: function () { const m = meta.get(this); return m ? m.onchange : null; },
        set: function (f) { const m = meta.get(this); if (m) m.onchange = typeof f === 'function' ? f : null; },
      },
    });
    const status = function (state) {
      learnt(state);
      const s = Reflect.construct(EventTarget, [], GeoStatus), m = { state: state, onchange: null };
      meta.set(s, m);
      s.addEventListener('change', function (e) { if (m.onchange) m.onchange.call(s, e); });
      statuses.push(new WeakRef(s));
      return s;
    };
    const named = function (d) {
      try {
        return !!d && d.name === 'geolocation';
      } catch (err) {
        return false;
      }
    };
    const query = {
      query: function (d) {
        if (!named(d)) return native.apply(this, arguments);
        return call('location.get', { state: true }).then(function (r) {
          return status(r && (r.state === 'granted' || r.state === 'denied') ? r.state : 'prompt');
        }, function (err) {
          return status(codeOf(String(err && err.message)) === DENIED ? 'denied' : 'prompt');
        });
      },
    }.query;
    try {
      Object.defineProperty(Permissions.prototype, 'query', { configurable: true, enumerable: true, writable: true, value: query });
    } catch (err) {}
  }

  const failure = function (err) {
    const m = String(err && err.message), code = codeOf(m);
    if (code === DENIED) learnt('denied');
    return { code: code, message: m, PERMISSION_DENIED: DENIED, POSITION_UNAVAILABLE: UNAVAILABLE, TIMEOUT: TIMEOUT };
  };
  const position = function (l) {
    learnt('granted');
    const coords = {
      latitude: l.lat, longitude: l.lon, accuracy: l.accuracy_m,
      altitude: typeof l.altitude_m === 'number' ? l.altitude_m : null, altitudeAccuracy: null,
      heading: typeof l.bearing === 'number' ? l.bearing : null, speed: typeof l.speed_mps === 'number' ? l.speed_mps : null,
    };
    coords.toJSON = function () { return Object.assign({}, coords, { toJSON: undefined }); };
    return { coords: coords, timestamp: l.at * 1000, toJSON: function () { return { coords: coords.toJSON(), timestamp: l.at * 1000 }; } };
  };
  // The page's options in location.get's terms: up to a day old, waiting
  // up to its 120 s (0 for its default of 30).
  const ask = function (o) {
    const a = {};
    if (o && o.maximumAge > 0) a.max_age_s = Math.min(o.maximumAge, 864e5) / 1000;
    if (o && o.timeout >= 0 && o.timeout < Infinity) a.timeout_s = Math.min(Math.max(o.timeout, 1), 12e4) / 1000;
    return call('location.get', a);
  };
  const later = function (f) { setTimeout(f, 0); };
  const watches = new Map();
  let ids = 0;
  const geolocation = {
    getCurrentPosition: function (ok, fail, o) {
      if (typeof ok !== 'function') throw new TypeError('getCurrentPosition needs a function');
      ask(o).then(function (l) { later(function () { ok(position(l)); }); },
        function (err) { const f = failure(err); if (typeof fail === 'function') later(function () { fail(f); }); });
    },
    watchPosition: function (ok, fail, o) {
      if (typeof ok !== 'function') throw new TypeError('watchPosition needs a function');
      const id = ++ids;
      let last = '';
      const step = function () {
        if (!watches.has(id)) return;
        if (document.hidden) { watches.set(id, setTimeout(step, 1000)); return; }
        ask(o).then(function (l) {
          if (!watches.has(id)) return;
          watches.set(id, setTimeout(step, 1000));
          const p = position(l), at = l.lat + ',' + l.lon + ',' + l.accuracy_m;
          if (at !== last) { last = at; ok(p); }
        }, function (err) {
          if (!watches.has(id)) return;
          const f = failure(err);
          if (f.code === DENIED) watches.delete(id); else watches.set(id, setTimeout(step, 5000));
          if (typeof fail === 'function') fail(f);
        });
      };
      watches.set(id, 0);
      later(step);
      return id;
    },
    clearWatch: function (id) {
      clearTimeout(watches.get(id));
      watches.delete(id);
    },
  };
  try {
    Object.defineProperty(Navigator.prototype, 'geolocation', { configurable: true, enumerable: true, get: function () { return geolocation; } });
  } catch (err) {}

  // A frame's first, empty document, which it shows while its address
  // loads, has no injected script (WebKit puts none there; a frame given
  // no address gets an about:blank document that has them), and the
  // page's scripts can reach it at once: there geolocation was WebKit's
  // (refused, view.c, the answer lost once the frame's page commits) or,
  // on the phone, none. It gets one that refuses at once when the page
  // reaches it through its element; the frames of its own alike.
  const UNLOADED = 'geolocation is not available in a frame that has not loaded';
  const refuse = function (ok, fail) {
    if (typeof ok !== 'function') throw new TypeError('geolocation needs a function');
    if (typeof fail === 'function') {
      later(function () { fail({ code: DENIED, message: UNLOADED, PERMISSION_DENIED: DENIED, POSITION_UNAVAILABLE: UNAVAILABLE, TIMEOUT: TIMEOUT }); });
    }
  };
  const unloaded = {
    getCurrentPosition: refuse,
    watchPosition: function (ok, fail) { refuse(ok, fail); return ++ids; },
    clearWatch: function () {},
  };
  const covered = new WeakSet();
  const cover = function (f) {
    let d = null;
    try {
      const k = kindOf(f);
      d = k && apply(k.doc, f, []);
    } catch (err) {}
    const w = d && d.defaultView;
    if (!w || covered.has(w) || Object.prototype.hasOwnProperty.call(w, '__phoneTouch')) return;
    covered.add(w);
    try {
      Object.defineProperty(w.Navigator.prototype, 'geolocation', { configurable: true, enumerable: true, get: function () { return unloaded; } });
      guard(w);
    } catch (err) {}
  };
  const guard = function (w) {
    for (const I of [w.HTMLIFrameElement, w.HTMLFrameElement]) {
      for (const name of ['contentWindow', 'contentDocument']) {
        const p = Object.getOwnPropertyDescriptor(I.prototype, name);
        if (!p || !p.get) continue;
        p.get = new Proxy(p.get, { apply: function (get, that, args) { cover(that); return Reflect.apply(get, that, args); } });
        Object.defineProperty(I.prototype, name, p);
      }
    }
  };
  try {
    guard(window);
  } catch (err) {}
})();
