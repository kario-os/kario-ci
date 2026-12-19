// window.phone.call(capability, args): the page's way to system capabilities,
// answered by the shell's broker under the host app and the page's origin.
// The calls and their answers go as events to and from call.js, which reads
// the page's origin where the page's scripts cannot reach. A frame has no
// window.phone, only navigator.geolocation (below).
(function () {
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

  // The keys a page listens for itself on its window, its document or its
  // body (a game, a slideshow, a map without a tabindex), noted from before
  // its first script as it adds them: nav.js gives them to it while its
  // ring is on nothing (listens), and is told when the first comes.
  const add = EventTarget.prototype.addEventListener, remove = EventTarget.prototype.removeEventListener;
  const timer = setTimeout.bind(window), untimer = clearTimeout.bind(window), now = performance.now.bind(performance);
  const stringify = JSON.stringify, parse = JSON.parse;
  const KEYS = ['keydown', 'keypress', 'keyup'], ON = ['onkeydown', 'onkeypress', 'onkeyup'];
  const top = window === window.top, up = window.parent;
  const noted = new WeakSet();
  let listening = false, told = null;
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

  // Real key events (WebKit's own, isTrusted) come from phone-webview alone:
  // the keys a page holds, each one nav.js expects, and a list box's space.
  // This, the window's first key listener, sees them before the page's
  // scripts. Of an expected one, the default (an arrow's scroll, a
  // keypress's) is prevented after the page's last listener where the page
  // let it by, for nav.js to do what the key does beside the page, and
  // then(taken) follows once the key is up. None types into a text field,
  // whose text is the system input method's: WebKit gives the keypress to
  // a field the page focuses in answer to the keydown. In a frame every
  // real key is one the top frame's nav.js gave the page (WebKit gives the
  // keys to the frame the page's focus is in), and what became of it goes
  // up to the top frame (took).
  const expected = [];
  let held = null;
  const field = function (t) { return t instanceof Element && (t.matches('input,textarea,select') || t.isContentEditable); };
  const settle = function () {
    const h = held;
    if (!h) return;
    held = null;
    untimer(h.timer);
    h.off.forEach(function (f) { f(); });
    h.then(!(h.down && (!h.press || h.typed)));
  };
  const stale = function () {
    while (expected.length && now() - expected[0].at > 5000) expected.shift().then(true);
  };
  const took = function (key, taken) {
    const i = expected.findIndex(function (x) { return x.key === key; });
    if (i >= 0) expected.splice(i, 1)[0].then(taken);
  };
  // The keys of nav.js's steps through a frame's fields (stepped, below),
  // by name and by code.
  const WAYS = Object.assign(Object.create(null), { F20: 'in', F21: 'up', F22: 'down', F23: 'left', F24: 'right' });
  const CODES = { 131: 'in', 132: 'up', 133: 'down', 134: 'left', 135: 'right' };
  const gate = function (e) {
    if (!e.isTrusted) return;
    const way = WAYS[e.key] || CODES[e.keyCode];
    if (way) {
      e.preventDefault();
      e.stopImmediatePropagation();
      if (e.type === 'keydown' && !top) stepped(way, e.shiftKey ? 'enter' : e.ctrlKey ? 'on' : 'move');
      return;
    }
    if (e.type === 'keydown') {
      settle();
      stale();
      let then;
      if (top) {
        const i = expected.findIndex(function (x) { return x.key === e.key; });
        if (i < 0) return;
        then = expected.splice(i, 1)[0].then;
      } else {
        const key = e.key;
        then = function (taken) { tell({ kario_keys: 'took', key: key, taken: taken }); };
      }
      held = { then: then, off: [], timer: timer(settle, 1000) };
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
      if (e.type === 'keypress' || /^Arrow/.test(e.key)) e.preventDefault();
    };
    add.call(window, e.type, last);
    h.off.push(function () { remove.call(window, e.type, last); });
  };
  KEYS.forEach(function (t) { add.call(window, t, gate, true); });

  // A frame (a game, a player a page embeds) tells the frame above it
  // whether it would hold the keys (state: its focus is on none of the
  // browser's controls and it listens for keys there or above, its window
  // included, or its focus is in a frame of its own that would, or on
  // nothing beside the only frame of its own a third of it or more that
  // would, which takes its focus as it takes the page's), what became of
  // each key it had (took, passed up from the frame the page's focus is in
  // alone) and a finger's tap in it (tap): the top frame's nav.js gives
  // such a frame the keys as it gives them to the page. These go to the
  // frames' own listeners, never to the pages'.
  const OWN = 'a[href],button,input,select,textarea,summary';
  const FRAMES = 'iframe,frame';
  const kids = new WeakMap();
  const kid = function (w) { return kids.get(w) || { holds: false, fields: false }; };
  let said = null, ontap = null, onout = null;
  const tell = function (m) {
    try {
      up.postMessage(stringify(m), '*');
    } catch (err) {}
  };
  const relay = function (f, m) {
    try {
      f.contentWindow.postMessage(stringify(m), '*');
    } catch (err) {}
  };
  const listens = function () {
    return listening || ON.some(function (p) { return !!(window[p] || document[p] || (document.body && document.body[p])); });
  };
  const heard = function (a) {
    for (let n = a; n; n = n.parentNode || n.host) {
      if (noted.has(n) || ON.some(function (p) { return !!n[p]; })) return true;
    }
    return listens();
  };
  const frameOf = function (w) {
    if (!w) return null;
    for (const f of document.querySelectorAll(FRAMES)) if (f.contentWindow === w) return f;
    return null;
  };
  const big = function (f) {
    const r = f.getBoundingClientRect(), W = innerWidth, H = innerHeight;
    const w = Math.min(r.right, W) - Math.max(r.left, 0), h = Math.min(r.bottom, H) - Math.max(r.top, 0);
    return w > 0 && h > 0 && 3 * w * h >= W * H;
  };
  const bigKid = function () {
    const fs = Array.from(document.querySelectorAll(FRAMES)).filter(function (f) { return kid(f.contentWindow).holds && big(f); });
    return fs.length === 1 ? fs[0] : null;
  };
  const focusOf = function () {
    const a = document.activeElement;
    return a && a !== document.body && a !== document.documentElement ? a : null;
  };
  const would = function () {
    const a = document.activeElement;
    if (a && a.matches(FRAMES)) return kid(a.contentWindow).holds;
    if (a && a !== document.body && a !== document.documentElement && (a.matches(OWN) || a.isContentEditable)) return false;
    return heard(a) || (!top && !focusOf() && !!bigKid());
  };

  // A frame with text fields to type into (a sign-in's, a payment's), its
  // frames' included, says so too (state: fields), for nav.js to take it
  // into its ring: the ring coming to it gives its first field the focus
  // (enter), its last one coming up or left, its arrows then go from field
  // to field in the order of the page (move), into a frame of its own with
  // fields and on out of it, and past its first or its last back to the
  // frame above it (out). Their kinds and texts are the system input
  // method's by call.js, never by these.
  const KINDS = ['text', 'search', 'email', 'url', 'password', 'tel', 'number'];
  const typable = function (e) {
    if (e.tagName === 'TEXTAREA') return !e.readOnly && !e.disabled;
    if (e.tagName === 'INPUT') return !e.readOnly && !e.disabled && KINDS.indexOf((e.type || 'text').toLowerCase()) >= 0;
    return e.isContentEditable && !(e.parentElement && e.parentElement.isContentEditable);
  };
  const shown = function (e) {
    const r = e.getBoundingClientRect();
    return r.width > 0 && r.height > 0 && getComputedStyle(e).visibility !== 'hidden';
  };
  const stops = function () {
    return Array.from(document.querySelectorAll('input,textarea,[contenteditable],' + FRAMES)).filter(function (e) {
      return (e.matches(FRAMES) ? kid(e.contentWindow).fields : typable(e)) && shown(e);
    });
  };
  // The next stop from the focus, the first or the last from none; past
  // the last, out to the frame above, but for a step in (quiet).
  const step = function (from, d, quiet) {
    const es = stops(), back = d === 'up' || d === 'left';
    const after = function (e) { return from.compareDocumentPosition(e) & (back ? Node.DOCUMENT_POSITION_PRECEDING : Node.DOCUMENT_POSITION_FOLLOWING); };
    const to = !from ? (back ? es[es.length - 1] : es[0]) : back ? es.filter(after).pop() : es.find(after);
    if (!to) {
      if (!top && !quiet) tell({ kario_keys: 'out', d: d });
      return;
    }
    const into = to.matches(FRAMES);
    if (into && to === document.activeElement) to.blur();
    try { to.focus(into ? { preventScroll: true, focusVisible: false } : { preventScroll: true }); } catch (err) {}
    to.scrollIntoView({ block: 'nearest' });
    if (into) relay(to, { kario_keys: 'enter', d: d });
  };
  const moved = function (d) {
    const a = focusOf();
    if (a && a.matches(FRAMES) && kid(a.contentWindow).fields) relay(a, { kario_keys: 'move', d: d });
    else step(a, d);
  };
  // A frame of another site gives the focus to its own fields only in the
  // course of a user's gesture until it had one (WebKit's rule), and a
  // message from the frame above is none. So nav.js's steps through the
  // fields are key presses of WebKit's own, which phone-webview makes for
  // them, of keys no phone has (WAYS), going to the frame the page's focus
  // is in: F21 to F24 a step up, down, left or right from its focus
  // (move), with Shift into it from the frame above (enter: its first stop,
  // or its last up or left), with Ctrl on into a frame the step before
  // gave the focus to (on: the same, if it has none yet). F20 before a key
  // nav.js gives a frame (in) takes the focus on into the frame that would
  // hold the keys for one with none. They are this frame's alone: its page
  // has none of them, nor of their default.
  const stepped = function (way, how) {
    const a = focusOf();
    if (way === 'in') {
      const b = !a && !heard(null) && bigKid();
      if (b) try { b.focus({ preventScroll: true, focusVisible: false }); } catch (err) {}
    } else if (how === 'move') {
      step(a, way);
    } else if (how === 'enter' || !a) {
      step(null, way, true);
    }
  };

  const state = function () { return { holds: would(), fields: !top && stops().length > 0 }; };
  const changed = function () {
    if (top) {
      if (told) timer(told, 0);
      return;
    }
    const s = state(), k = s.holds + ',' + s.fields;
    if (k === said) return;
    said = k;
    tell({ kario_keys: 'state', holds: s.holds, fields: s.fields });
  };
  const DS = ['up', 'down', 'left', 'right'];
  add.call(window, 'message', function (e) {
    if (typeof e.data !== 'string' || !e.data.startsWith('{"kario_keys"')) return;
    e.stopImmediatePropagation();
    let m;
    try {
      m = parse(e.data);
    } catch (err) {
      return;
    }
    if (!m) return;
    if (!top && e.source === up) {
      if (DS.indexOf(m.d) < 0) return;
      if (m.kario_keys === 'enter') step(null, m.d, true);
      else if (m.kario_keys === 'move') moved(m.d);
      return;
    }
    const f = frameOf(e.source);
    if (!f) return;
    if (m.kario_keys === 'state') {
      kids.set(e.source, { holds: m.holds === true, fields: m.fields === true });
      changed();
    } else if (m.kario_keys === 'took' && f === document.activeElement && typeof m.key === 'string') {
      if (top) took(m.key, m.taken !== false); else tell({ kario_keys: 'took', key: m.key, taken: m.taken !== false });
    } else if (m.kario_keys === 'tap') {
      if (!top) tell({ kario_keys: 'tap' });
      else if (ontap) ontap(f);
    } else if (m.kario_keys === 'out' && f === document.activeElement && DS.indexOf(m.d) >= 0) {
      if (!top) step(f, m.d);
      else if (onout) onout(f, m.d);
    }
  }, true);
  if (!top) {
    const later = function () { timer(changed, 0); };
    ['focusin', 'focusout', 'DOMContentLoaded'].forEach(function (t) { add.call(document, t, later, true); });
    add.call(window, 'load', later);
    add.call(window, 'resize', later);
    add.call(window, 'focus', function (e) {
      if (e.target !== window) return;
      said = null;
      const b = !focusOf() && !heard(null) && bigKid();
      if (b) try { b.focus({ preventScroll: true, focusVisible: false }); } catch (err) {}
      later();
    });
    // The fields come and go with the page's scripts (a sign-in form
    // built once its frame loaded).
    let soon = false;
    new MutationObserver(function () {
      if (soon) return;
      soon = true;
      timer(function () { soon = false; changed(); }, 250);
    }).observe(document, { childList: true, subtree: true, attributes: true,
      attributeFilter: ['type', 'disabled', 'readonly', 'contenteditable', 'hidden'] });
    let tapped = -Infinity;
    const tap = function (e) {
      if (!e.isTrusted || e.pointerType === 'touch' || now() - tapped < 100) return;
      tapped = now();
      tell({ kario_keys: 'tap' });
    };
    add.call(window, 'pointerdown', tap, true);
    add.call(window, 'mousedown', tap, true);
    changed();
  }

  Object.defineProperty(window, '__phoneKeys', {
    value: Object.freeze({
      listens: function () { return listening; },
      told: function (f) { told = f; },
      expect: function (key, then) { stale(); expected.push({ key: key, at: now(), then: then }); },
      frame: function (w) { return kid(w).holds; },
      tapped: function (f) { ontap = f; },
      fields: function (w) { return kid(w).fields; },
      enter: function (f, d) { relay(f, { kario_keys: 'enter', d: DS.indexOf(d) >= 0 ? d : 'down' }); },
      move: function (f, d) { relay(f, { kario_keys: 'move', d: d }); },
      out: function (f) { onout = f; },
    }),
  });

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
  const localName = Object.getOwnPropertyDescriptor(Element.prototype, 'localName').get;
  const iframeDocument = Object.getOwnPropertyDescriptor(HTMLIFrameElement.prototype, 'contentDocument').get;
  const frameDocument = Object.getOwnPropertyDescriptor(HTMLFrameElement.prototype, 'contentDocument').get;
  const covered = new WeakSet();
  const cover = function (f) {
    let d = null;
    try {
      const name = localName.call(f);
      d = name === 'iframe' ? iframeDocument.call(f) : name === 'frame' ? frameDocument.call(f) : null;
    } catch (err) {}
    const w = d && d.defaultView;
    if (!w || covered.has(w) || Object.prototype.hasOwnProperty.call(w, '__phoneKeys')) return;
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
