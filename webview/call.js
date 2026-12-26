// The other half of window.phone.call (bridge.js), in a script world of its
// own that the page's scripts cannot reach: each call goes to phone-webview
// with the origin of the document that made it, read where the page cannot
// change it, and its answer comes back to that document alone.
// A frame's calls are its navigator.geolocation's alone, and go under the
// top page's origin, as browsers ask for the site in the address bar: each
// frame above it lets it have the location by its permissions policy (the
// iframe's allow attribute, by default only a frame of its own origin, and
// the Permissions-Policy header of the document holding it), and the top
// one gives phone-webview a token for the call to carry. These worlds'
// messages between the frames never reach the pages' scripts. A text field
// in a frame, and an editable region of the top page, is the system input
// method's from here too, and the Shell names the stop of the ring in a
// frame from here (below); TEXT translates the words that adds, as
// nav.js's.
(function (TEXT) {
  const post = window.webkit.messageHandlers.phone;
  const top = window === window.top;
  const NOT_ALLOWED = 'geolocation is not allowed in this frame by its permissions policy';
  const own = window.origin;
  const send = function (m) { window.parent.postMessage(JSON.stringify(m), '*'); };
  const token = function () {
    const b = new Uint8Array(16);
    crypto.getRandomValues(b);
    return Array.from(b, function (x) { return (x + 256).toString(16).slice(1); }).join('');
  };
  const originOf = function (u) {
    try {
      return new URL(u).origin;
    } catch (err) {
      return 'null';
    }
  };
  // Whether the allowlist's word a (the allow attribute's, or the header's
  // in those terms) names origin: an origin, its host *. for every
  // subdomain; 'src' is src.
  const names = function (a, origin, src) {
    if (a === '*') return true;
    if (a === "'self'") return origin === own;
    if (a === "'src'") return origin === src;
    const m = /^([a-z][a-z0-9+.-]*:\/\/)\*\.(.+)$/i.exec(a);
    if (!m) return a !== "'none'" && origin === originOf(a);
    const o = originOf(m[1] + m[2]);
    if (o === 'null') return false;
    const want = new URL(o), have = new URL(origin);
    return have.protocol === want.protocol && have.port === want.port && have.hostname.endsWith('.' + want.hostname);
  };
  // Whether frame f's container policy lets a document of origin in it
  // have the location: its allow attribute's geolocation (no origins: the
  // src's), else a document of this one's origin.
  const allows = function (f, origin) {
    if (origin === 'null') return false;
    let list = null;
    for (const d of (f.getAttribute('allow') || '').split(';')) {
      const w = d.trim().split(/\s+/);
      if (w[0] === 'geolocation') {
        list = w.length > 1 ? w.slice(1).map(function (a) { return a.toLowerCase(); }) : ["'src'"];
        break;
      }
    }
    if (!list) return origin === own;
    const src = f.hasAttribute('srcdoc') || !f.getAttribute('src') ? own : originOf(f.src);
    return list.some(function (a) { return names(a, origin, src); });
  };

  // The geolocation allowlist of a Permissions-Policy header, a structured
  // field dictionary (RFC 8941), in the allow attribute's words: null when
  // it names none, or does not parse (the spec's empty policy).
  const declared = function (h) {
    let i = 0, list = null;
    const fail = function () { throw new SyntaxError('Permissions-Policy'); };
    const ows = function () { while (h[i] === ' ' || h[i] === '\t') i++; };
    const key = function () {
      const m = /^[a-z*][a-z0-9_.*-]*/.exec(h.slice(i));
      if (!m) fail();
      i += m[0].length;
      return m[0];
    };
    const bare = function () {
      if (h[i] !== '"') {
        const m = /^(?:[A-Za-z*][!#$%&'*+.^_`|~0-9A-Za-z:\/-]*|-?[0-9]+(?:\.[0-9]+)?|\?[01]|:[A-Za-z0-9+\/=]*:)/.exec(h.slice(i));
        if (!m) fail();
        i += m[0].length;
        return { token: m[0] };
      }
      let s = '';
      for (i++; h[i] !== '"'; i++) {
        let c = h[i];
        if (c === '\\') {
          c = h[++i];
          if (c !== '"' && c !== '\\') fail();
        } else if (c === undefined || c < ' ' || c > '~') fail();
        s += c;
      }
      i++;
      return { string: s };
    };
    const params = function () {
      while (h[i] === ';') {
        i++;
        while (h[i] === ' ') i++;
        key();
        if (h[i] === '=') i++, bare();
      }
    };
    const item = function () { const v = bare(); params(); return v; };
    const word = function (v) {
      if (v.string !== undefined) return v.string.startsWith("'") ? null : v.string;
      return v.token === '*' ? '*' : v.token === 'self' ? "'self'" : null;
    };
    while (h[i] === ' ') i++;
    while (i < h.length) {
      const k = key();
      let value = [];
      if (h[i] !== '=') params();
      else if (h[++i] !== '(') value = [item()];
      else {
        for (i++; ; ) {
          while (h[i] === ' ') i++;
          if (h[i] === ')') break;
          value.push(item());
          if (h[i] !== ' ' && h[i] !== ')') fail();
        }
        i++;
        params();
      }
      if (k === 'geolocation') list = value.map(word).filter(function (w) { return w !== null; });
      ows();
      if (i >= h.length) break;
      if (h[i++] !== ',') fail();
      ows();
      if (i >= h.length) fail();
    }
    return list;
  };
  // This document's header's allowlist, which phone-webview took from its
  // response, asked for as it starts (a page back from the cache keeps it).
  const policy = !/^https?:$/.test(location.protocol) ? Promise.resolve(null)
    : post.postMessage(JSON.stringify({ origin: own, policy: location.href })).then(function (h) {
      try {
        return declared(String(h));
      } catch (err) {
        return null;
      }
    }, function () { return null; });
  // Whether that header lets a document of origin have the location here.
  const lets = function (list, origin) {
    return !list || list.some(function (a) { return names(a, origin, null); });
  };
  // The frame element of window w here, in the document or an open shadow
  // root: a closed one is out of this world's reach too.
  const frameOf = function (w) {
    const find = function (root) {
      for (const f of root.querySelectorAll('iframe,frame')) if (f.contentWindow === w) return f;
      for (const e of root.querySelectorAll('*')) {
        const f = e.shadowRoot && find(e.shadowRoot);
        if (f) return f;
      }
      return null;
    };
    return find(document);
  };

  // asked: this frame's own asks for a token, waiting for the frame
  // above; passed: a frame's below, passed up to it.
  const asked = new Map(), passed = new Map();
  const wait = function (map, t, done) {
    map.set(t, done);
    setTimeout(function () { if (map.delete(t)) done(false); }, 10000);
  };
  window.addEventListener('message', function (e) {
    if (typeof e.data !== 'string' || !e.data.startsWith('{"kario_frame"')) return;
    e.stopImmediatePropagation();
    let m;
    try {
      m = JSON.parse(e.data);
    } catch (err) {
      return;
    }
    if (!m || typeof m.t !== 'string') return;
    if (m.kario_frame === 'ask') {
      const from = e.source, origin = e.origin, to = origin === 'null' ? '*' : origin;
      const say = function (yes) {
        try {
          from.postMessage(JSON.stringify({ kario_frame: yes ? 'yes' : 'no', t: m.t }), to);
        } catch (err) {}
      };
      policy.then(function (list) {
        const f = frameOf(from);
        if (!f || !allows(f, origin) || !lets(list, own) || !lets(list, origin)) say(false);
        else if (!top) {
          wait(passed, m.t, say);
          send({ kario_frame: 'ask', t: m.t });
        } else {
          post.postMessage(JSON.stringify({ origin: own, delegate: m.t })).then(function () { say(true); }, function () { say(false); });
        }
      });
    } else if (e.source === window.parent && !top) {
      const done = asked.get(m.t) || passed.get(m.t);
      if (!done) return;
      asked.delete(m.t), passed.delete(m.t);
      done(m.kario_frame === 'yes');
    }
  }, true);

  window.addEventListener('kario-call', function (e) {
    let c;
    try {
      c = JSON.parse(e.detail);
    } catch (err) {
      return;
    }
    if (!c || typeof c.id !== 'number') return;
    const answer = function (r) {
      window.dispatchEvent(new CustomEvent('kario-reply', { detail: JSON.stringify({ id: c.id, reply: r }) }));
    };
    const fail = function (why) { answer(JSON.stringify({ ok: false, value: why })); };
    const call = function (m) {
      post.postMessage(JSON.stringify(m)).then(answer, function (err) { fail(String(err && err.message)); });
    };
    const cap = String(c.cap);
    if (top && cap !== 'location.get') {
      call({ origin: own, cap: cap, args: c.args || {} });
      return;
    }
    if (cap !== 'location.get') {
      fail(cap + ' is not available to frames');
      return;
    }
    policy.then(function (list) {
      if (!lets(list, own)) fail(NOT_ALLOWED);
      else if (top) call({ origin: own, cap: cap, args: c.args || {} });
      else {
        const t = token();
        wait(asked, t, function (yes) {
          if (yes) call({ origin: own, cap: cap, args: c.args || {}, token: t });
          else fail(NOT_ALLOWED);
        });
        send({ kario_frame: 'ask', t: t });
      }
    });
  });

  // A text field in a frame (a sign-in's, a payment's, another site's too)
  // is the system input method's as one of the top page's is (nav.js): the
  // frame whose field has the page's focus says its kind, name and text to
  // phone-webview from here, and the answer brings the Shell's next text
  // for it, OK, or nothing (it said again since, or the field is no longer
  // the Shell's), so that neither its text nor a password passes through
  // another page's scripts, the page holding the frame's or those of the
  // frames between. It says again as the focus moves (n counts the fields
  // it said), once it took a text (seq: the Shell's last it took), and as
  // the page changes the field's text itself (own: watchField).
  // The top page's editable regions (contenteditable: a comment box, a
  // rich-text editor, a chat's) go the same way, nav.js minding its inputs
  // and text areas. The ring's stop in a frame that is no text field (a
  // link, a button, a list box: bridge.js draws the ring on it) is said
  // the same way, by its name alone (edit ''), as nav.js names one of the
  // top page's, so that the Shell names it and the page holding the frame
  // learns nothing of it; native: OK opens it as the system's (view.c's
  // press-in); link: an http or https link's address (a browser opens it
  // in a new page); picked: a label of the link hints that only bring the
  // ring brought it there. The top page's are nav.js's. Where a finger's
  // long press put the ring (bridge.js's aim) it says so even of nothing
  // (pointed): that answers the point.
  const tr = function (s) { return typeof TEXT[s] === 'string' ? TEXT[s] : s; };
  const KINDS = { text: 'text', search: 'search', email: 'email', url: 'url', password: 'password', tel: 'tel', number: 'number' };
  const MODES = { text: 'text', search: 'search', email: 'email', url: 'url', tel: 'tel', numeric: 'number' };
  const kindOf = function (e) {
    if (top && !(e && e.isContentEditable)) return '';
    const kind = !e || e.readOnly || e.disabled ? '' : e.tagName === 'TEXTAREA' || e.isContentEditable ? 'text' :
      e.tagName === 'INPUT' ? KINDS[(e.type || 'text').toLowerCase()] || '' : '';
    const mode = kind && kind !== 'password' ? MODES[(e.getAttribute('inputmode') || '').toLowerCase()] : '';
    return typeof mode === 'string' && mode ? mode : kind;
  };
  // An editable region's text has no-break spaces where its editing keeps
  // a typed space from collapsing: the Shell's are plain spaces. It ends
  // in line breaks where it ends in a <br> or a paragraph (WebKit gives a
  // paragraph with a margin under it two): the Shell's text has none there.
  const plain = function (t) { return t.replace(/\u00a0/g, ' '); };
  const textOf = function (e) { return e.isContentEditable ? plain(e.innerText.replace(/\n+$/, '')) : e.value; };
  const nameOf = function (e) {
    const t = (e.labels && e.labels[0] && e.labels[0].innerText) || e.getAttribute('aria-label') || e.getAttribute('placeholder') ||
      e.getAttribute('name') || '';
    return t.trim().replace(/\s+/g, ' ').slice(0, 64);
  };
  const opens = function (e) { return e.tagName === 'SELECT' || (e.tagName === 'INPUT' && e.type === 'file'); };
  const video = function (e) { return !!e && e.localName === 'video' && typeof e.play === 'function'; };
  const clock = function (s) {
    const t = Math.max(0, Math.floor(s)), h = Math.floor(t / 3600), m = Math.floor(t / 60) % 60, x = t % 60;
    return (h ? h + ':' + (m < 10 ? '0' : '') : '') + m + ':' + (x < 10 ? '0' : '') + x;
  };
  const lengthOf = function (e) { return Number.isFinite(e.duration) && e.duration > 0 ? e.duration : 0; };
  // A video's name says what it is doing, and where it is of how long, as
  // nav.js's.
  const labelOf = function (e) {
    if (video(e)) {
      const state = e.ended ? tr('Finished') : e.paused ? tr('Paused') : tr('Playing');
      const at = lengthOf(e) ? ' ' + clock(e.currentTime) + ' / ' + clock(lengthOf(e)) : '';
      const name = (e.getAttribute('aria-label') || e.getAttribute('title') || '').trim() || tr('Video');
      return (name + tr(': ') + state + at).replace(/\s+/g, ' ').slice(0, 64);
    }
    const field = e.tagName === 'INPUT' || e.tagName === 'TEXTAREA' || e.tagName === 'SELECT' || e.isContentEditable;
    let t = field ? nameOf(e) : e.getAttribute('aria-label') || (e.innerText || '').trim() || e.value || e.getAttribute('title') || '';
    if (e.tagName === 'SELECT' && e.selectedIndex >= 0) t += tr(': ') + e.options[e.selectedIndex].text;
    if (e.tagName === 'INPUT' && e.type === 'file') t = (t || tr('Choose file')) + (e.files && e.files.length ? tr(': ') + e.files[0].name : '');
    return String(t).trim().replace(/\s+/g, ' ').slice(0, 64);
  };
  // Through the native setter and an input event, as nav.js's setValue; an
  // editable region's by the editing commands, which its page hears of as
  // of typing. The Shell's text has no caret and changes at its end, so
  // only what changed after the text the two share is replaced there,
  // with what has no text among it (a picture), and what comes before it
  // (bold, links, pictures) stays. All of it is replaced where they share
  // nothing, where more than REACH characters changed, and where the
  // selection does not come out as that text (a cut across paragraphs).
  const REACH = 64;
  const graphemes = typeof Intl === 'object' && typeof Intl.Segmenter === 'function' ? new Intl.Segmenter() : null;
  const chars = function (t) { return graphemes ? Array.from(graphemes.segment(t)).length : Array.from(t).length; };
  const put = function (e, v) {
    if (e.isContentEditable) {
      const was = textOf(e), s = getSelection();
      if (was === v) return;
      let p = 0;
      while (p < was.length && p < v.length && was[p] === v[p]) p++;
      if (p > 0 && was.charCodeAt(p - 1) >= 0xd800 && was.charCodeAt(p - 1) < 0xdc00) p--;
      const cut = was.slice(p), n = chars(cut);
      let whole = true;
      s.selectAllChildren(e);
      if (p > 0 && n <= REACH) {
        s.collapseToEnd();
        for (let i = 0; i < n; i++) s.modify('extend', 'backward', 'character');
        for (let i = 0; i < REACH && plain(s.toString()).length < cut.length; i++) s.modify('extend', 'backward', 'character');
        whole = plain(s.toString()) !== cut;
        if (whole) s.selectAllChildren(e);
      }
      if (whole) p = 0;
      document.execCommand(v.length > p ? 'insertText' : 'delete', false, v.slice(p));
      return;
    }
    const proto = e.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(proto, 'value').set.call(e, v);
    said = e.value;
    e.dispatchEvent(new Event('input', { bubbles: true }));
  };
  // As nav.js's submit: the page's own key handlers first, then its form.
  const submit = function (e) {
    e.dispatchEvent(new Event('change', { bubbles: true }));
    const k = { key: 'Enter', code: 'Enter', keyCode: 13, which: 13, bubbles: true, cancelable: true };
    const go = e.dispatchEvent(new KeyboardEvent('keydown', k));
    e.dispatchEvent(new KeyboardEvent('keyup', k));
    if (go && e.tagName === 'INPUT' && e.form) {
      if (e.form.requestSubmit) e.form.requestSubmit(); else e.form.submit();
    }
  };
  const id = token();
  // said: the text the Shell has of the field, the last said or the
  // Shell's last as it went in (an input's value as the browser keeps it,
  // as nav.js's). picked: a label of the link hints that only bring the
  // ring brought it (bridge.js's kario-picked), said with the next stop
  // said alone.
  let field = null, n = 0, taken = 0, gone = false, settling = null, said = null, picked = false;
  // What it took is said a task later, once an editor of the page's own
  // that does the editing itself (in a microtask: React's, Lexical's) has.
  const heard = function (r) {
    let m;
    try {
      m = JSON.parse(r);
    } catch (err) {
      return;
    }
    if (!m || m.n !== n || !field || field !== document.activeElement || !kindOf(field) || !document.hasFocus()) return;
    if (typeof m.value === 'string' && m.seq > taken) {
      taken = m.seq;
      said = m.value;
      ownAt = -Infinity;
      if (field.isContentEditable) {
        settle(field, m.value);
        return;
      }
      put(field, m.value);
    } else if (m.submit === true) {
      submit(field);
    } else {
      return;
    }
    later();
  };
  // An editor that cancels the editing command (its beforeinput) may edit
  // the region later still: in a frame, a timer, after a transaction of
  // its own. Said before it did, the region's old text would be the
  // Shell's as of the text it took, and the Shell's next text made of it.
  // So where the command changed nothing at once, the region is said once
  // it has the text put, a frame after it changed to another, or SETTLE
  // ms on, and not before (settling: what stops the wait).
  const SETTLE = 500;
  const settle = function (e, v) {
    if (settling) settling();
    let frame = 0, bound = 0;
    const watch = new MutationObserver(function () {
      cancelAnimationFrame(frame);
      if (textOf(e) === v) setTimeout(end, 0);
      else frame = requestAnimationFrame(end);
    });
    const stop = function () {
      settling = null;
      watch.disconnect();
      cancelAnimationFrame(frame);
      clearTimeout(bound);
    };
    const end = function () {
      if (settling !== stop) return;
      stop();
      say();
    };
    watch.observe(e, { childList: true, characterData: true, subtree: true });
    put(e, v);
    if (watch.takeRecords().length || textOf(e) === v) {
      watch.disconnect();
      later();
      return;
    }
    settling = stop;
    bound = setTimeout(end, SETTLE);
    setTimeout(function () { if (textOf(e) === v) end(); }, 0);
  };
  const say = function (pointed) {
    const on = !gone && document.hasFocus(), a = on ? document.activeElement : null, kind = kindOf(a);
    const f = kind ? a : on && !top ? document.querySelector('.__phone_focus') : null;
    if (settling && f === field && pointed !== true) return;
    if (settling) settling();
    if (f !== field) {
      field = f;
      n++;
      said = null;
    } else if (!f && pointed !== true) {
      return;
    }
    const value = kind ? textOf(f) : '';
    const m = { origin: own, field: id, n: n, edit: kind, value: value, focus: !f ? '' : kind ? nameOf(f) : labelOf(f), seq: taken };
    if (f && !kind && opens(f)) m.native = true;
    if (f && !kind && f.matches('a[href]') && /^https?:$/.test(f.protocol)) m.link = f.href;
    if (pointed === true) m.pointed = true;
    if (f && picked) m.picked = true;
    if (f) picked = false;
    if (kind && said !== null && value !== said) m.own = true;
    said = kind ? value : null;
    watchField(kind ? f : null);
    post.postMessage(JSON.stringify(m)).then(heard, function () {});
  };
  const later = function () { setTimeout(say, 0); };
  // The page's own changes to the field's text while it has the focus (a
  // chat's box emptied once its message went, a mention picker's word) are
  // said as they come, as nav.js's are: a region's by a MutationObserver
  // (not while it settles: that says it once it did), an input's or a text
  // area's a task after its input events, as the selection in it moves,
  // and every WATCH ms while the page is shown with the focus; at once,
  // the next ones at most every PACE ms, the last of them.
  const WATCH = 250, PACE = 200;
  let watched = null, watcher = null, watching = 0, checking = 0, paced = 0, ownAt = -Infinity;
  const check = function () {
    if (!field || field !== watched || settling || gone || field !== document.activeElement || !document.hasFocus() ||
      !kindOf(field) || said === null || textOf(field) === said) return;
    const wait = ownAt + PACE - performance.now();
    if (wait > 0) {
      if (!paced) paced = setTimeout(function () { paced = 0; check(); }, wait);
      return;
    }
    ownAt = performance.now();
    say();
  };
  const soon = function () {
    if (!checking) checking = setTimeout(function () { checking = 0; check(); }, 0);
  };
  const tick = function () {
    watching = 0;
    if (!watched || watched !== field || watched.isContentEditable || gone || document.hidden || !document.hasFocus()) return;
    check();
    if (!watching) watching = setTimeout(tick, WATCH);
  };
  const watchField = function (e) {
    if (e !== watched) {
      if (watcher) watcher.disconnect();
      watcher = null;
      watched = e;
      if (e && e.isContentEditable) {
        watcher = new MutationObserver(function () { if (!settling) soon(); });
        watcher.observe(e, { childList: true, characterData: true, subtree: true });
      }
    }
    if (e && !e.isContentEditable && !watching) watching = setTimeout(tick, WATCH);
  };
  document.addEventListener('input', function (e) { if (e.target === field) soon(); }, true);
  document.addEventListener('selectionchange', function () { if (field && !field.isContentEditable) soon(); });
  document.addEventListener('focusin', later, true);
  document.addEventListener('focusout', later, true);
  document.addEventListener('change', later, true);
  for (const t of ['play', 'pause', 'seeked', 'ended', 'loadedmetadata']) document.addEventListener(t, function (e) { if (e.target === field) later(); }, true);
  window.addEventListener('kario-ring', later);
  // The ring's video in a frame sought by ← or → (bridge.js's kario-seek)
  // or played or paused by OK (kario-played): where it is now, of how
  // long, and whether it is paused, for the Shell's notice, which
  // phone-webview gives only just after the key it made (video_said).
  const videoSaid = function (played) {
    const e = !top && document.hasFocus() ? document.querySelector('.__phone_focus') : null;
    if (!video(e)) return;
    const m = played ? { origin: own, played: e.currentTime, length: lengthOf(e), paused: e.paused } : { origin: own, seek: e.currentTime, length: lengthOf(e) };
    post.postMessage(JSON.stringify(m)).then(function () {}, function () {});
  };
  window.addEventListener('kario-seek', function () { videoSaid(false); });
  window.addEventListener('kario-played', function () { videoSaid(true); });
  window.addEventListener('kario-pointed', function () { setTimeout(function () { say(true); }, 0); });
  window.addEventListener('kario-picked', function () { picked = true; });
  window.addEventListener('focus', function (e) { if (e.target === window) later(); });
  window.addEventListener('blur', function (e) { if (e.target === window) later(); });
  window.addEventListener('pagehide', function () {
    gone = true;
    say();
  });
  window.addEventListener('pageshow', function () {
    gone = false;
    later();
  });
})(/*TEXT*/{});
