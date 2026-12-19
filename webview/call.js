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
// in a frame is the system input method's from here too (below).
(function () {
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
  // it said) and once it took a text (seq: the Shell's last it took).
  if (top) return;
  const KINDS = { text: 'text', search: 'search', email: 'email', url: 'url', password: 'password', tel: 'tel', number: 'number' };
  const MODES = { text: 'text', search: 'search', email: 'email', url: 'url', tel: 'tel', numeric: 'number' };
  const kindOf = function (e) {
    const kind = !e || e.readOnly || e.disabled ? '' : e.tagName === 'TEXTAREA' || e.isContentEditable ? 'text' :
      e.tagName === 'INPUT' ? KINDS[(e.type || 'text').toLowerCase()] || '' : '';
    const mode = kind && kind !== 'password' ? MODES[(e.getAttribute('inputmode') || '').toLowerCase()] : '';
    return typeof mode === 'string' && mode ? mode : kind;
  };
  const textOf = function (e) { return e.isContentEditable ? e.innerText.replace(/\n$/, '') : e.value; };
  const nameOf = function (e) {
    const t = (e.labels && e.labels[0] && e.labels[0].innerText) || e.getAttribute('aria-label') || e.getAttribute('placeholder') ||
      e.getAttribute('name') || '';
    return t.trim().replace(/\s+/g, ' ').slice(0, 64);
  };
  // Through the native setter and an input event, as nav.js's setValue; an
  // editable region's by the editing commands, which its page hears of as
  // of typing.
  const put = function (e, v) {
    if (e.isContentEditable) {
      document.execCommand('selectAll');
      document.execCommand(v ? 'insertText' : 'delete', false, v);
      return;
    }
    const proto = e.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(proto, 'value').set.call(e, v);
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
  let field = null, n = 0, taken = 0, gone = false;
  const heard = function (r) {
    let m;
    try {
      m = JSON.parse(r);
    } catch (err) {
      return;
    }
    if (!m || m.n !== n || !field || field !== document.activeElement || !document.hasFocus()) return;
    if (typeof m.value === 'string' && m.seq > taken) {
      taken = m.seq;
      put(field, m.value);
    } else if (m.submit === true) {
      submit(field);
    } else {
      return;
    }
    say();
  };
  const say = function () {
    const a = gone ? null : document.activeElement, kind = a && document.hasFocus() ? kindOf(a) : '';
    const f = kind ? a : null;
    if (f !== field) {
      field = f;
      n++;
    } else if (!f) {
      return;
    }
    const m = { origin: own, field: id, n: n, edit: kind, value: f ? textOf(f) : '', focus: f ? nameOf(f) : '', seq: taken };
    post.postMessage(JSON.stringify(m)).then(heard, function () {});
  };
  const later = function () { setTimeout(say, 0); };
  document.addEventListener('focusin', later, true);
  document.addEventListener('focusout', later, true);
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
})();
