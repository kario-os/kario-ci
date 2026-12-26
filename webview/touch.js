// A finger on a page that handles it itself (a map, a canvas, a slider),
// injected at document start into every frame of a page, before the
// page's scripts add their listeners. As a finger comes down the Shell asks
// takes(x, y) what of its drag the page takes there, and gives it the drags
// along those axes as a touchscreen's (touch events, pointer events of type
// touch: view.c's view_touch); other drags scroll the page as before.
//
// What is under the finger is WebKit's own hit test (elementFromPoint, into
// open shadow roots). The page takes an axis where touch-action there and
// on its ancestors allows no pan along it, and both where one of them has a
// touch listener that can stop a scroll: touchstart or touchmove, not
// passive (on the window, the document, its root or body none counts, as a
// phone's browser makes those passive). A pointer listener alone takes
// nothing: a phone's browser pans there and cancels the pointer.
//
// Under a frame (an embedded map, a game) the finger is the frame's
// document's: what that takes at the finger counts, the frame element's
// touch-action and its ancestors' too, their listeners not (the finger's
// events are the frame's). A frame of this document's origin is looked at
// directly (look); another origin's, which this one cannot reach, is asked
// by a message to its touch.js, answered within FRAME_WAIT (each frame
// below FRAME_GAP sooner), else taken as wanting nothing, well within the
// Shell's 400 ms. Only touch.js asks it, with the key view.c gave this
// process's touch.js, which no page script sees: the messages carrying it
// go only to frames of other origins, whose documents run touch.js first,
// and are read with what the page had no time to change and stopped before
// any other listener (view.c injects touch.js first). The answer goes to
// the touch.js that asked and from there to the Shell alone: a page learns
// nothing from it of what another origin's frame holds. A question is
// looked into once its event is over, as a page's function that looking
// calls would read it as window.event; and touch.js is strict, so that
// such a function is not given touch.js's own as its caller.
//
// phone-webview asks only a page one of whose frames gave some element a
// touch or pointer listener (touchy, posted once a document); others get
// no drag at once.
(function () {
  'use strict';
  if (window.__phoneTouch) return;
  const KEY = /*KEY*/'';
  const phone = window.webkit.messageHandlers.phoneTouch;
  const ET = EventTarget.prototype;
  const add = ET.addEventListener, remove = ET.removeEventListener;
  const apply = Reflect.apply, stringify = JSON.stringify, parse = JSON.parse;
  const finite = Number.isFinite, min = Math.min, starts = String.prototype.startsWith;
  const timer = setTimeout.bind(window), P = Promise;
  const getter = (o, name) => {
    for (; o; o = Object.getPrototypeOf(o)) {
      const d = Object.getOwnPropertyDescriptor(o, name);
      if (d) return d.get;
    }
    return undefined;
  };
  const dataOf = getter(MessageEvent.prototype, 'data'), sourceOf = getter(MessageEvent.prototype, 'source');
  const stopNow = Event.prototype.stopImmediatePropagation, nameOf = getter(Element.prototype, 'localName');
  const frameGetters = C => (C ? { win: getter(C.prototype, 'contentWindow'), doc: getter(C.prototype, 'contentDocument') } : null);
  const IFRAME = frameGetters(window.HTMLIFrameElement), FRAME = frameGetters(window.HTMLFrameElement);
  const FINGER = { touchstart: 1, touchmove: 1, pointerdown: 1, pointermove: 1 };
  const FRAME_WAIT = 300, FRAME_GAP = 50;
  const root = t => t === window || t === document || t === document.documentElement || t === document.body;

  let touchy = false;
  const said = () => {
    touchy = true;
    phone.postMessage(stringify({ touchy: true }));
  };
  // The listeners that can stop a scroll, by element: type, listener and
  // capture of each, as removeEventListener matches them.
  const stoppers = new WeakMap();
  const options = o => (typeof o === 'object' && o !== null ? o : { capture: !!o });
  const note = (t, type, fn, o) => {
    type = String(type);
    if (!t || root(t) || !fn || !FINGER[type]) return;
    if (!touchy) said();
    if (!type.startsWith('touch') || options(o).passive) return;
    const c = !!options(o).capture, list = stoppers.get(t) || [];
    if (!list.some(l => l.type === type && l.fn === fn && l.c === c)) list.push({ type, fn, c });
    stoppers.set(t, list);
  };
  const forget = (t, type, fn, o) => {
    const list = t && stoppers.get(t), c = !!options(o).capture;
    type = String(type);
    if (list) stoppers.set(t, list.filter(l => !(l.type === type && l.fn === fn && l.c === c)));
  };
  ET.addEventListener = new Proxy(add, {
    apply(f, self, a) {
      note(self, a[0], a[1], a[2]);
      return Reflect.apply(f, self, a);
    },
  });
  ET.removeEventListener = new Proxy(remove, {
    apply(f, self, a) {
      forget(self, a[0], a[1], a[2]);
      return Reflect.apply(f, self, a);
    },
  });
  for (const proto of [HTMLElement.prototype, SVGElement.prototype]) {
    for (const name of ['ontouchstart', 'ontouchmove', 'onpointerdown', 'onpointermove']) {
      const d = Object.getOwnPropertyDescriptor(proto, name);
      if (!d || !d.set) continue;
      d.set = new Proxy(d.set, {
        apply(f, self, a) {
          if (a[0] && !touchy && !root(self)) said();
          return Reflect.apply(f, self, a);
        },
      });
      Object.defineProperty(proto, name, d);
    }
  }
  add.call(window, 'pageshow', e => { if (e.persisted && touchy) said(); });

  // A finger the page has is its alone: WebKit's own gestures of a touch
  // nobody prevents (a scroll by wheel events, a click, a menu) would come
  // on top. A tap (its touch view.c's TAP_TOUCH) is the page's as on a
  // phone: WebKit clicks where it came down unless the page prevents its
  // touchstart (a player showing its controls instead) or its touchend;
  // a touchend whose touchstart the page prevented is prevented here too,
  // as WebKit's gesture of an earlier tap would click with it. The
  // listeners make the document one with touch handlers too, without which
  // WebKit gives it no pointer events of a touch.
  const TAP = 1;
  const TE = window.TouchEvent;
  const changed = TE && getter(TE.prototype, 'changedTouches'), item = window.TouchList && TouchList.prototype.item;
  const ident = window.Touch && getter(Touch.prototype, 'identifier');
  const cancelable = getter(Event.prototype, 'cancelable'), prevented = getter(Event.prototype, 'defaultPrevented');
  const prevent = Event.prototype.preventDefault;
  let tapStart = null;
  const own = e => {
    let tap = false;
    try {
      const t = apply(item, apply(changed, e, []), [0]);
      tap = !!t && apply(ident, t, []) === TAP;
    } catch (err) {}
    if (tap && e.type === 'touchstart') {
      tapStart = e;
      return;
    }
    if (tap && e.type === 'touchend' && !(tapStart && apply(prevented, tapStart, []))) return;
    if (apply(cancelable, e, [])) apply(prevent, e, []);
  };
  for (const type of ['touchstart', 'touchmove', 'touchend']) add.call(window, type, own, { capture: true, passive: false });

  // What touch-action lets a finger pan: 1 sideways, 2 up and down. What
  // a document takes is the same bits: 1 sideways drags, 2 up and down.
  const pans = ta => {
    if (!ta || ta === 'auto' || ta === 'manipulation') return 3;
    return (/\bpan-x\b/.test(ta) ? 1 : 0) | (/\bpan-y\b/.test(ta) ? 2 : 0);
  };
  const stops = e => (stoppers.get(e) || []).length > 0 ||
    typeof e.ontouchstart === 'function' || typeof e.ontouchmove === 'function';
  const AXES = ['', 'x', 'y', 'xy'];
  const bits = t => (typeof t === 'number' ? t & 3 : 0);

  // f's window if f is a frame showing another origin's document, which
  // this one cannot reach, by the frames' own getters: f may come from a
  // page.
  const other = f => {
    try {
      const name = apply(nameOf, f, []);
      const k = name === 'iframe' ? IFRAME : name === 'frame' ? FRAME : null;
      return k && apply(k.doc, f, []) === null ? apply(k.win, f, []) : null;
    } catch (err) {
      return null;
    }
  };
  // The 2D part of what element e is drawn through, its own transforms and
  // its ancestors' (translate, rotate, scale, then transform, each): its
  // a, b, c, d turn, skew, scale and mirror; a perspective is not worked
  // out. As nav.js's and bridge.js's turn.
  const rotation = v => {
    const p = v.trim().split(/\s+/);
    return p.length === 4 ? 'rotate3d(' + p.join(',') + ')' :
      p.length === 2 ? 'rotate' + p[0].toUpperCase() + '(' + p[1] + ')' : 'rotate(' + p[0] + ')';
  };
  const turn = e => {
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
  // Where x, y of this viewport is in frame f's: null on its border, or
  // where its document runs no script (a sandbox without scripts). Its
  // box turned (turn) and put where it shows (its bounding box) gives the
  // scale the transforms leave out (a zoom) and where it is.
  const inside = (f, x, y) => {
    const r = f.getBoundingClientRect(), s = getComputedStyle(f), m = turn(f);
    const left = parseFloat(s.paddingLeft) || 0, right = parseFloat(s.paddingRight) || 0;
    const above = parseFloat(s.paddingTop) || 0, below = parseFloat(s.paddingBottom) || 0;
    const W = f.offsetWidth, H = f.offsetHeight, ax = m.a * W, bx = m.c * H, ay = m.b * W, by = m.d * H;
    const x0 = Math.min(0, ax, bx, ax + bx), y0 = Math.min(0, ay, by, ay + by);
    const w = Math.max(0, ax, bx, ax + bx) - x0, h = Math.max(0, ay, by, ay + by) - y0;
    const k = w >= h ? r.width / w : r.height / h, det = m.a * m.d - m.b * m.c;
    const u = (x - r.left) / k + x0, v = (y - r.top) / k + y0;
    const fx = (m.d * u - m.c * v) / det - f.clientLeft - left, fy = (m.a * v - m.b * u) / det - f.clientTop - above;
    if (!finite(fx) || !finite(fy) || fx < 0 || fy < 0 || fx >= f.clientWidth - left - right ||
      fy >= f.clientHeight - above - below) return null;
    if (f.hasAttribute('sandbox') && !/(^|\s)allow-scripts(\s|$)/i.test(f.getAttribute('sandbox'))) return null;
    return { x: fx, y: fy };
  };
  const found = (takes, frame, x, y) => ({ takes, frame, x, y });

  // What this document takes of a drag at x, y of its viewport (CSS
  // pixels), with its own origin's frames: takes, and the frame of another
  // origin under the finger with x, y in it, or a null frame.
  const look = (x, y) => {
    let e = document.elementFromPoint(x, y);
    while (e && e.shadowRoot) {
      const inner = e.shadowRoot.elementFromPoint(x, y);
      if (!inner || inner === e) break;
      e = inner;
    }
    let pan = 3, stopped = false;
    for (let n = e; n; n = n.parentNode || (n instanceof ShadowRoot ? n.host : null)) {
      if (n.nodeType !== Node.ELEMENT_NODE) continue;
      pan &= pans(getComputedStyle(n).touchAction);
      if (!root(n) && stops(n)) stopped = true;
    }
    if (!e || (e.localName !== 'iframe' && e.localName !== 'frame')) return found(stopped ? 3 : 3 & ~pan, null, 0, 0);
    const outer = 3 & ~pan, p = inside(e, x, y);
    if (!p) return found(outer, null, 0, 0);
    if (other(e)) return found(outer, e, p.x, p.y);
    let sub = null;
    try {
      const t = e.contentDocument.defaultView.__phoneTouch;
      sub = t ? t.look(p.x, p.y) : null;
    } catch (err) {}
    if (!sub) return found(outer, null, 0, 0);
    const takes = outer | bits(sub.takes), f = sub.frame, fx = +sub.x, fy = +sub.y;
    return f && other(f) && finite(fx) && finite(fy) ? found(takes, f, fx, fy) : found(takes, null, 0, 0);
  };

  // asked: touch.js's questions to other origins' frames, by number: the
  // frame's window and what takes the answer.
  const asked = Object.create(null);
  let asks = 0;
  // What frame f's document, another origin's, takes at x, y of its
  // viewport, to done within ms, else nothing.
  const ask = (f, x, y, ms, done) => {
    const w = other(f);
    if (!w || !KEY || ms <= 0) return done(0);
    const n = ++asks;
    asked[n] = { w, done };
    timer(() => {
      if (!asked[n]) return;
      delete asked[n];
      done(0);
    }, ms);
    try {
      w.postMessage('{"kario_touch":"probe","key":"' + KEY + '","n":' + n + ',"x":' + x + ',"y":' + y + ',"ms":' + (ms - FRAME_GAP) + '}', '*');
    } catch (err) {}
  };
  // What this document takes at x, y, another origin's frame there asked
  // too.
  const at = (x, y, ms, done) => {
    const l = look(x, y);
    if (!l.frame) return done(l.takes);
    ask(l.frame, l.x, l.y, ms, t => done(l.takes | t));
  };
  add.call(window, 'message', e => {
    const s = apply(dataOf, e, []);
    if (typeof s !== 'string' || !apply(starts, s, ['{"kario_touch"'])) return;
    apply(stopNow, e, []);
    let m;
    try {
      m = parse(s);
    } catch (err) {
      return;
    }
    if (!m || typeof m.n !== 'number') return;
    const from = apply(sourceOf, e, []), n = m.n;
    if (m.kario_touch === 'probe' && KEY && m.key === KEY && from) {
      const x = +m.x, y = +m.y, ms = min(+m.ms, FRAME_WAIT);
      if (!finite(x) || !finite(y) || !finite(ms)) return;
      timer(() => at(x, y, ms, t => {
        try {
          from.postMessage('{"kario_touch":"probed","n":' + n + ',"takes":' + t + '}', '*');
        } catch (err) {}
      }), 0);
    } else if (m.kario_touch === 'probed') {
      const a = asked[n];
      if (!a || a.w !== from) return;
      delete asked[n];
      a.done(bits(m.takes));
    }
  }, true);

  // x, y: the surface's pixels, w of them across the page; key: view.c's,
  // without which another origin's frame is not asked.
  const takes = (x, y, w, key) => {
    const k = innerWidth / w, l = look(x * k, y * k);
    if (!l.frame || !KEY || key !== KEY) return AXES[l.takes];
    return new P(done => ask(l.frame, l.x, l.y, FRAME_WAIT, t => done(AXES[l.takes | t])));
  };
  Object.defineProperty(window, '__phoneTouch', { value: Object.freeze({ takes, look }) });
})();
