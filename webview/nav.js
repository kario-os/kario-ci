// Spatial navigation and form editing for keypads, injected into every page's
// top frame. The arrow keys move a focus ring between links and controls by
// their positions, a finger's tap moves it to what it pressed; text fields
// take what the system input method commits; a control of the page's own
// making (a map) takes the keys itself, and so does a page that listens for
// them itself while the ring is on nothing (a game), or a frame of it.
// TEXT translates the words it adds to labels (view.c puts the device's
// catalog in place of the empty one at the end).
(function (TEXT) {
  if (window.__phoneNav) return;
  const tr = s => (typeof TEXT[s] === 'string' ? TEXT[s] : s);
  const FOCUSABLE = 'a[href],button,input:not([type=hidden]),select,textarea,' +
    '[tabindex]:not([tabindex="-1"]),[onclick]';
  const style = document.createElement('style');
  style.textContent = '.__phone_focus{outline:3px solid #4ca3ff!important;outline-offset:1px;' +
    'background:rgba(76,163,255,.18)!important;border-radius:3px}.__phone_freed{outline-style:dashed!important}' +
    '.__phone_page{all:initial!important;position:fixed!important;left:0!important;top:0!important;right:0!important;' +
    'bottom:0!important;pointer-events:none!important;z-index:2147483647!important;' +
    'outline:3px solid #4ca3ff!important;outline-offset:-3px!important}' +
    '.__phone_page.__phone_freed{outline-style:dashed!important}.__phone_page[hidden]{display:none!important}';
  document.documentElement.appendChild(style);

  let cur = null;
  // A control the page makes of its own (a map, a game's board: an element
  // it gives a tabindex that is no link, button or field) handles keys
  // itself, as on a computer. While the ring is on one that has the page's
  // focus it holds the keys: the arrows and OK are its key presses first,
  // and move the ring or press it only when it lets them by (does not
  // prevent their default), and the Shell gives it the characters typed
  // (press). Back is its Escape first and lets go of it when it lets that
  // by too (escape): the arrows move the ring again (dashed), until OK, a
  // tap or the ring coming back takes it again.
  const OWN = 'a[href],button,input,select,textarea,summary,iframe';
  const keyed = e => !!e && e.matches('[tabindex]:not([tabindex="-1"])') && !e.matches(OWN) && !e.isContentEditable;
  let freed = null;
  const controlHolds = () => !!cur && cur === document.activeElement && keyed(cur) && freed !== cur;
  const free = e => {
    if (freed) freed.classList.remove('__phone_freed');
    freed = e;
    if (e) e.classList.add('__phone_freed');
  };
  // A page that listens for keys itself on its window, document or body (a
  // game, a slideshow, a map without a tabindex: bridge.js notes them as
  // they come) holds them the same way while nothing is under the ring and
  // its focus is on none of the browser's controls. Until it takes one,
  // Back stays its Back and the hint the links' (listens); once it took one
  // (took), Back is its Escape and lets go of them when it lets that by
  // (pageFreed), until OK or a tap on nothing takes them again.
  const K = window.__phoneKeys;
  const ON = ['onkeydown', 'onkeypress', 'onkeyup'];
  const listens = () => (!!K && K.listens()) || ON.some(p => !!(window[p] || document[p] || (document.body && document.body[p])));
  let took = false, pageFreed = false;
  const ringed = () => !!cur && document.contains(cur);
  const focusOf = () => {
    const a = document.activeElement;
    return a && a !== document.body && a !== document.documentElement ? a : null;
  };
  // A frame (a game, a player the page embeds) holds them the same way for
  // the page, WebKit giving the keys to the frame the page's focus is in:
  // that frame where it would (bridge.js: its focus is on none of the
  // browser's controls and it listens there, or its focus is in a frame of
  // its own that would), or, the page's focus on nothing on a page that
  // does not listen itself, the only frame a third of the screen or more
  // that would, which takes the page's focus as it is given a key. keysTo:
  // where the page's keys go with the ring on nothing, the page (its
  // document) or a frame, or none.
  const FRAMES = 'iframe,frame';
  const would = f => !!K && !!K.frame && K.frame(f.contentWindow);
  const big = f => {
    const r = f.getBoundingClientRect();
    const w = Math.min(r.right, innerWidth) - Math.max(r.left, 0), h = Math.min(r.bottom, innerHeight) - Math.max(r.top, 0);
    return w > 0 && h > 0 && 3 * w * h >= innerWidth * innerHeight;
  };
  const bigFrame = () => {
    const fs = Array.from(document.querySelectorAll(FRAMES)).filter(f => would(f) && big(f));
    return fs.length === 1 ? fs[0] : null;
  };
  const keysTo = () => {
    if (ringed()) return null;
    const a = focusOf();
    if (a && a.matches(FRAMES)) return would(a) ? a : null;
    if (a && (a.matches(OWN) || a.isContentEditable)) return null;
    return listens() ? document : bigFrame();
  };
  const pageHolds = () => !pageFreed && !!keysTo();
  const holds = () => controlHolds() || pageHolds();
  // The ring goes round the page itself while it takes keys, dashed once
  // it let go of them.
  let frame = null;
  const framed = (on, loose) => {
    if (!on && !frame) return;
    if (!frame) {
      frame = document.createElement('div');
      frame.className = '__phone_page';
      document.documentElement.appendChild(frame);
    }
    frame.hidden = !on;
    frame.classList.toggle('__phone_freed', loose);
  };
  const shown = e => {
    const r = e.getBoundingClientRect();
    return r.width > 0 && r.height > 0 && getComputedStyle(e).visibility !== 'hidden' && !e.disabled;
  };
  // A frame with text fields to type into (a sign-in's, a payment's: bridge.js)
  // is a control of the ring's too: the ring coming to it gives the focus to
  // its first field, or its last coming up or left, which is the system
  // input method's (call.js), and its next steps go from field to field in
  // the frame until past its first or last they come back to the page
  // (bridge.js's stepped and out).
  const fielded = e => !!K && !!K.fields && e.matches(FRAMES) && K.fields(e.contentWindow);
  const all = () => Array.from(document.querySelectorAll(FOCUSABLE + ',' + FRAMES))
    .filter(e => (!e.matches(FRAMES) || e.matches(FOCUSABLE) || fielded(e)) && shown(e));
  const mid = r => ({ x: r.left + r.width / 2, y: r.top + r.height / 2 });

  // The kind of text field, as the system's input method needs it: its
  // type, or the inputmode the page gives it; none for a field that cannot
  // be typed into.
  const KINDS = { text: 'text', search: 'search', email: 'email', url: 'url', password: 'password', tel: 'tel', number: 'number' };
  const MODES = { text: 'text', search: 'search', email: 'email', url: 'url', tel: 'tel', numeric: 'number' };
  const editKind = e => {
    const kind = !e || e.readOnly || e.disabled ? '' : e.tagName === 'TEXTAREA' ? 'text' :
      e.tagName === 'INPUT' ? KINDS[(e.type || 'text').toLowerCase()] || '' : '';
    const mode = kind && kind !== 'password' ? MODES[(e.getAttribute('inputmode') || '').toLowerCase()] : '';
    return typeof mode === 'string' && mode ? mode : kind;
  };
  // The ring's text field takes the keys only while it has the page's focus.
  const typing = () => (cur && cur === document.activeElement ? editKind(cur) : '');
  // A control's own name (aria-label) comes before its text, as a screen
  // reader takes it: a map's text is the blank lines between its layers.
  const label = e => {
    if (!e) return '';
    const field = e.tagName === 'INPUT' || e.tagName === 'TEXTAREA' || e.tagName === 'SELECT';
    let t = field
      ? (e.labels && e.labels[0] && e.labels[0].innerText) || e.getAttribute('aria-label') || e.placeholder || e.name || ''
      : e.getAttribute('aria-label') || (e.innerText || '').trim() || e.value || e.getAttribute('title') || '';
    if (e.tagName === 'SELECT' && e.selectedIndex >= 0) t += tr(': ') + e.options[e.selectedIndex].text;
    if (e.tagName === 'INPUT' && e.type === 'file') t = (t || tr('Choose file')) + (e.files && e.files.length ? tr(': ') + e.files[0].name : '');
    return t.trim().replace(/\s+/g, ' ').slice(0, 64);
  };

  // taken: the number of the last of the Shell's texts this page took
  // (setValue), with every report: one made before the page took the
  // Shell's last text says a value older than the Shell's. keys: the focus
  // or the page holds the keys (Back is its Escape); listens: the page
  // holding them took none yet; freed: OK takes back the keys the focus or
  // the page let go of.
  let taken = 0;
  const post = m => window.webkit.messageHandlers.phoneNav.postMessage(JSON.stringify(m));
  const report = () => {
    const edit = typing(), page = pageHolds(), loose = pageFreed && !!keysTo();
    framed((page && took) || loose, loose);
    post({
      focus: label(cur), edit: edit, value: edit ? cur.value : '', seq: taken,
      keys: controlHolds() || (page && took), listens: page && !took,
      freed: (!!cur && freed === cur && cur === document.activeElement) || loose,
    });
  };
  // A moved focus is reported two animation frames later, after the frame
  // that shows it (phone-webview.c).
  const later = () => requestAnimationFrame(() => requestAnimationFrame(report));

  // The last find in page's match, from the selection WebKit's find leaves
  // on it, and how far the page was scrolled to it (found: phone-webview's
  // call once the find is done). The arrows go on from it while the ring
  // is on nothing, until the selection leaves it or the page scrolls.
  let match = null;
  const sought = () => {
    const s = getSelection(), r = s.rangeCount ? s.getRangeAt(0) : null, m = match && match.r;
    if (m && (!r || m.collapsed || scrollX !== match.x || scrollY !== match.y || r.startContainer !== m.startContainer ||
      r.startOffset !== m.startOffset || r.endContainer !== m.endContainer || r.endOffset !== m.endOffset)) match = null;
    return match && match.r;
  };

  const ring = e => {
    if (cur) cur.classList.remove('__phone_focus');
    if (e !== freed) free(null);
    if (e) match = null;
    cur = e;
    if (e) e.classList.add('__phone_focus');
    later();
  };
  // The ring coming to a frame with text fields on a key gives it the focus,
  // and the step in is the frame's own on the key phone-webview makes for it
  // (stepping: bridge.js's stepped); without a key, a message says it.
  let keying = false, stepTo = '';
  const mark = (e, d) => {
    ring(e);
    if (!e) return;
    const into = fielded(e);
    if (into && e === document.activeElement) e.blur();
    try { e.focus(into ? { preventScroll: true, focusVisible: false } : { preventScroll: true }); } catch (x) {}
    e.scrollIntoView({ block: 'nearest' });
    if (into && keying) stepTo = d || 'down';
    else if (into) K.enter(e, d);
  };
  const stepping = f => {
    keying = true;
    try { f(); } finally { keying = false; }
    const d = stepTo;
    stepTo = '';
    return d ? 'enter-' + d : '';
  };
  // The frame with text fields that has the page's focus, while the ring
  // is on it or on nothing (a tap gave one of its fields the focus).
  const fieldFrame = () => {
    const a = focusOf();
    return a && fielded(a) && (!ringed() || cur === a) ? a : null;
  };
  const page = d => {
    window.scrollBy(0, (d === 'down' ? 1 : d === 'up' ? -1 : 0) * innerHeight * 0.8);
    later();
  };

  // A key press as a keyboard makes it (keydown, a character's keypress,
  // keyup) on the element to: whether the page took it (prevented its
  // default).
  const offer = (to, k, ch) => {
    const init = Object.assign({ bubbles: true, cancelable: true, composed: true, view: window, which: k.keyCode }, k);
    let go = to.dispatchEvent(new KeyboardEvent('keydown', init));
    if (go && ch) {
      const c = ch.charCodeAt(0);
      go = to.dispatchEvent(new KeyboardEvent('keypress', Object.assign({}, init, { keyCode: c, charCode: c, which: c })));
    }
    to.dispatchEvent(new KeyboardEvent('keyup', init));
    return !go;
  };
  // A key the focus or the page holds, to the page's focus. With bridge.js
  // it is a real one (WebKit's own: isTrusted and a user's gesture, which
  // some pages need), made by phone-webview on the answer 'real' ('real-in'
  // for a frame: first the keys that take the focus on into the frame of
  // its that would hold them for it, bridge.js's stepped); without,
  // a script's at once, the answer then's. then(taken, real) follows once
  // the page had it, taken when it prevented its default. A page that
  // moved its focus in answer (a list box of its own, tabs) takes the ring
  // with it, but for a frame, whose keys it takes; one holding the keys
  // itself that took one takes keys from then on (took).
  function give(k, ch, then) {
    const page = !controlHolds(), to = page && keysTo();
    // Another site's frame takes no focus by its window's focus() in WebKit.
    if (to && to !== document && to !== document.activeElement) try { to.focus({ preventScroll: true, focusVisible: false }); } catch (x) {}
    const before = document.activeElement;
    const had = taken => {
      const a = focusOf();
      if (taken && a && a !== before && a !== cur && shown(a) && !a.matches(FRAMES)) ring(a);
      if (taken && page && !took) {
        took = true;
        later();
      }
    };
    if (K && [...ch].length <= 1) {
      K.expect(k.key, taken => { had(taken); then(taken, true); });
      return to && to !== document ? 'real-in' : 'real';
    }
    const taken = offer(page ? focusOf() || document.body || document.documentElement : cur, k, ch);
    had(taken);
    return then(taken, false);
  }
  const ARROWS = { up: ['ArrowUp', 38], down: ['ArrowDown', 40], left: ['ArrowLeft', 37], right: ['ArrowRight', 39] };
  // What a keyboard says of a character's key: a digit's and a letter's
  // codes, + and - on the keys of = and -, * and # with the codes KaiOS
  // gives a phone keypad's, the others by the character alone.
  const keyOf = ch => {
    const up = ch.toUpperCase(), c = up.charCodeAt(0);
    if (ch.length === 1 && c >= 48 && c <= 57) return { key: ch, code: 'Digit' + ch, keyCode: c };
    if (ch.length === 1 && c >= 65 && c <= 90) return { key: ch, code: 'Key' + up, keyCode: c, shiftKey: ch === up };
    const k = { ' ': ['Space', 32], '+': ['Equal', 187, 1], '=': ['Equal', 187], '-': ['Minus', 189], '_': ['Minus', 189, 1],
      ',': ['Comma', 188], '.': ['Period', 190], '/': ['Slash', 191], '*': ['', 170], '#': ['', 163] }[ch];
    return k ? { key: ch, code: k[0], keyCode: k[1], shiftKey: !!k[2] } : { key: ch, code: '', keyCode: 0 };
  };

  // A character the Shell gives the page while the focus or the page holds
  // the keys: 'taken' when the page took it, '' to let the Shell have it;
  // 'real' to make it a real key press, after which an unused message
  // gives the Shell one the page let by.
  function press(ch) {
    if (typeof ch !== 'string' || !ch || typing() || (K && !holds())) return '';
    return give(keyOf(ch), ch, (taken, real) => {
      if (real && !taken) post({ unused: ch });
      return taken ? 'taken' : '';
    });
  }

  // Back: Escape for the focus or the page that holds the keys, which lets
  // go of them unless it took that; '' when none holds them, or the page
  // that does took none yet (Back is the page's).
  function escape() {
    const page = pageHolds(), c = cur;
    if (!holds() || (page && !took)) return '';
    return give({ key: 'Escape', code: 'Escape', keyCode: 27 }, '', taken => {
      if (taken) return 'held';
      if (page && !ringed()) pageFreed = true;
      else if (!page && cur === c) free(c);
      later();
      return 'held';
    });
  }

  // An arrow: the key press of the focus or the page that holds the keys
  // first, a step of the ring when it lets that by. In a frame with text
  // fields that has the page's focus the step is the frame's own, on the
  // key phone-webview makes for it ('step-' and the way: bridge.js's
  // stepped), or a message's after a key the page had.
  function move(d) {
    if (holds() && ARROWS[d]) {
      return give({ key: ARROWS[d][0], code: ARROWS[d][0], keyCode: ARROWS[d][1] }, '', taken => {
        const f = fieldFrame();
        if (taken) return '';
        if (f) K.move(f, d); else step(d);
        return '';
      });
    }
    if (fieldFrame()) return 'step-' + d;
    return stepping(() => step(d));
  }

  // The nearest control past the focus's edge in the direction (a control
  // on the same line a few pixels lower is not "down"), by the gap between
  // edges plus double the offset across. Up and down go a line at a time:
  // only the nearest control's line counts, the controls that start before
  // its middle, so that a link at the far end of the next line comes
  // before a control two lines on right under the focus. A target within
  // one more screen gets the focus (scrolled to, the text in between stays
  // on screen); one farther away pages first. With the ring on nothing,
  // down and right take the first control on screen, the first at least
  // half of which is below its top (one the page scrolled mostly past is
  // above); up and left page. After a find in page they go on from its
  // match in reading order instead, as Tab does on a computer: down and
  // right to the first control after it, up and left to the last before
  // it (a link it is in first; not one with other controls in it, a page
  // that takes clicks on its body), paging where there is none.
  const reach = (e, d) => {
    const r = e && e.getBoundingClientRect();
    if (!e || (d === 'down' && r.bottom > innerHeight * 1.8) || (d === 'up' && r.top < -innerHeight * 0.8)) page(d);
    else mark(e, d);
  };
  // From a frame with text fields that a tap gave the focus, the ring goes
  // on as from the frame.
  function step(d) {
    const es = all(), from = ringed() ? cur : sought() ? null : fieldFrame();
    if (!from) {
      const m = sought(), ahead = d === 'down' || d === 'right';
      if (m) {
        const side = e => m.intersectsNode(e) ? !es.some(o => o !== e && e.contains(o)) : m.comparePoint(e, 0) === (ahead ? 1 : -1);
        reach(ahead ? es.find(side) : es.filter(side).pop(), d);
        return;
      }
      const f = es.find(e => { const r = e.getBoundingClientRect(); return mid(r).y >= 0 && r.top < innerHeight; });
      if (f && (d === 'down' || d === 'right')) { mark(f, d); return; }
      page(d);
      return;
    }
    const a = from.getBoundingClientRect(), c = mid(a), T = 4, lines = d === 'down' || d === 'up';
    const gap = r => d === 'down' ? r.top - a.bottom : d === 'up' ? a.top - r.bottom : d === 'right' ? r.left - a.right : a.left - r.right;
    let past = es.filter(e => e !== from).map(e => ({ e, r: e.getBoundingClientRect() })).filter(t => gap(t.r) >= -T);
    if (lines && past.length) {
      const near = past.reduce((n, t) => (gap(t.r) < gap(n.r) ? t : n)), m = mid(near.r).y;
      past = past.filter(t => (d === 'down' ? t.r.top < m : t.r.bottom > m));
    }
    let best = null, bd = 1e9;
    for (const t of past) {
      const p = mid(t.r), across = lines ? Math.abs(p.x - c.x) : Math.abs(p.y - c.y);
      const v = Math.max(gap(t.r), 0) + 2 * across;
      if (v < bd) { bd = v; best = t.e; }
    }
    reach(best, d);
  }

  // A find in page that found something (n matches) takes the ring off
  // what it was on: the keys go on from the match.
  function found(n) {
    const s = getSelection(), r = n > 0 && s.rangeCount ? s.getRangeAt(0) : null;
    match = r && !r.collapsed && r.startContainer.getRootNode() === document ? { r: r.cloneRange(), x: scrollX, y: scrollY } : null;
    if (n > 0 && cur) ring(null);
  }

  // OK on the focus: a list box and a file field open with a real key press
  // (pages cannot open them from script), so they are left to phone-webview.
  // A text field the page took the focus from gets it back (a script's
  // click would not focus it). A control of the page's own, or a page with
  // the ring on nothing, that let go of the keys takes them again.
  function activate() {
    const enter = { key: 'Enter', code: 'Enter', keyCode: 13 };
    if (!ringed()) {
      if (pageFreed && keysTo()) {
        pageFreed = false;
        later();
        return '';
      }
      return pageHolds() ? give(enter, '\r', () => '') : '';
    }
    if (keyed(cur) && freed === cur && cur === document.activeElement) {
      free(null);
      later();
      return '';
    }
    const c = cur;
    if (controlHolds()) {
      return give(enter, '\r', taken => {
        if (!taken && cur === c) c.click();
        return '';
      });
    }
    if (cur.tagName === 'SELECT' || (cur.tagName === 'INPUT' && cur.type === 'file')) return 'native';
    if (fielded(cur)) return stepping(() => mark(cur, 'down'));
    if (editKind(cur) && cur !== document.activeElement) cur.focus(); else cur.click();
    return '';
  }

  // The input method's text into the focused field, through the native
  // setter so that pages that track their fields (React and the like) see it.
  // Text for a field that lost the focus is dropped, and the Shell told.
  function setValue(v, seq) {
    if (seq > taken) taken = seq;
    if (!typing()) { later(); return; }
    const proto = cur.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(proto, 'value').set.call(cur, v);
    cur.dispatchEvent(new Event('input', { bubbles: true }));
  }

  // Enter in a field: the page's own key handlers first, then its form.
  function submit() {
    if (!typing()) { later(); return; }
    cur.dispatchEvent(new Event('change', { bubbles: true }));
    const k = { key: 'Enter', code: 'Enter', keyCode: 13, which: 13, bubbles: true, cancelable: true };
    const go = cur.dispatchEvent(new KeyboardEvent('keydown', k));
    cur.dispatchEvent(new KeyboardEvent('keyup', k));
    if (go && cur.tagName === 'INPUT' && cur.form) {
      if (cur.form.requestSubmit) cur.form.requestSubmit(); else cur.form.submit();
    }
  }

  // A finger's tap is the page's own: phone-webview clicks where it came down
  // (view.c's view_tap), and WebKit focuses what is there, a text field's
  // caret at the point. The ring follows to the control it pressed (a
  // label's control), or goes where it pressed none, so that the keys and
  // the system's input method go on from there; a field the page's script
  // focuses in answer, within a second, takes it too. phone-webview logs
  // what it came down on. A drag the page takes as a touchscreen's
  // (touch.js) is no tap.
  const TAPPABLE = FOCUSABLE + ',[role=button],[role=link],summary';
  let tapped = -Infinity;
  const tag = e => '<' + e.tagName.toLowerCase() + (e.tagName === 'INPUT' ? ' type=' + e.type : '') + '>';
  const tap = e => {
    if (!e.isTrusted || e.pointerType === 'touch' || performance.now() - tapped < 100) return;
    tapped = performance.now();
    match = null;
    const hit = e.target instanceof Element ? e.target : null;
    const label = hit && hit.closest('label');
    const t = hit && (hit.closest(TAPPABLE) || (label && label.control));
    const to = t && shown(t) ? t : null;
    post({ tap: to ? tag(to) : (hit ? tag(hit) : 'the page') + ', nothing a key presses' });
    if (to !== cur) ring(to);
    else if (to && to === freed) { free(null); later(); }
    if (!to && pageFreed) {
      pageFreed = false;
      later();
    }
  };
  addEventListener('pointerdown', tap, true);
  addEventListener('mousedown', tap, true);
  addEventListener('focusin', e => {
    const t = e.target;
    if (performance.now() - tapped < 1000 && t !== cur && t instanceof Element && t.matches(TAPPABLE) && shown(t)) ring(t);
  }, true);
  // A tap in a frame (bridge.js tells of it) presses nothing of the page's
  // own: the ring goes, and the page or the frame has the keys again.
  const frameTap = f => {
    post({ tap: tag(f) });
    if (cur) ring(null);
    if (pageFreed) {
      pageFreed = false;
      later();
    }
  };
  // The page's focus going into a frame or out of one moves no element's.
  addEventListener('blur', e => { if (e.target === window) later(); });
  addEventListener('focus', e => { if (e.target === window) later(); });

  window.__phoneNav = { move, activate, setValue, submit, press, escape, found };
  if (K) K.told(later);
  if (K && K.tapped) K.tapped(frameTap);
  // Past its first or last field a frame gives the arrows back (fielded).
  if (K && K.out) K.out((f, d) => { if (fieldFrame() === f) step(d); });
  // A page back from the back-forward cache gives the focus back to the
  // text field that had it as the page went, where WebKit did not keep it.
  let held = null;
  addEventListener('pagehide', () => { held = typing() ? cur : null; });
  addEventListener('pageshow', e => {
    if (!e.persisted) return;
    if (held && held !== document.activeElement) try { held.focus({ preventScroll: true }); } catch (x) {}
    report();
  });
  document.addEventListener('change', e => { if (e.target === cur) later(); }, true);
  // A text field the page focuses itself (its script, a label, autofocus
  // before this script came) takes the ring and the keys, and the Shell
  // hears of every move of the page's focus: off the field, the keys stop.
  document.addEventListener('focusin', e => { if (e.target !== cur && editKind(e.target)) ring(e.target); else later(); }, true);
  document.addEventListener('focusout', later, true);
  if (editKind(document.activeElement)) ring(document.activeElement);
  report();
})(/*TEXT*/{});
