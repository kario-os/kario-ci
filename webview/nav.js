// Spatial navigation and form editing for keypads, injected into every page's
// top frame. The arrow keys move a focus ring between links and controls by
// their positions, those in frames too (bridge.js), a finger's tap moves it
// to what it pressed, a long press to what is under it; text fields take
// what the system input method commits; a control of the page's own making
// (a map) takes the keys itself, and so does a page that listens for them
// itself while the ring is on nothing (a game), or a frame of it.
// It runs in call.js's script world (view.c's CALL_WORLD), which no page's
// script reaches, from the document's start: the functions it finds,
// measures, matches, focuses and draws with are that world's, never ones a
// page put in their place, no page sees its objects or what it does with
// them, and none calls or replaces its functions phone-webview calls
// (__phoneNav), which wait for the parsed document. The page's world it
// touches by the keys it gives the page alone (give), and by one question
// to bridge.js there (listens).
// TEXT translates the words it adds to labels (view.c puts the device's
// catalog in place of the empty one at the end); KEY, view.c's too, names
// the events of that question, and goes with its steps into other sites'
// frames. Strict, so that a page's function an event it sends runs is not
// given its own as its caller, nor their arguments.
(function (TEXT, KEY) {
  'use strict';
  if (window.__phoneNav) return;
  const tr = s => (typeof TEXT[s] === 'string' ? TEXT[s] : s);
  const FOCUSABLE = 'a[href],button,input:not([type=hidden]),select,textarea,' +
    '[tabindex]:not([tabindex="-1"]),[onclick]';
  const style = document.createElement('style');
  style.textContent = '.__phone_focus{outline:3px solid #4ca3ff!important;outline-offset:1px;' +
    'background:rgba(76,163,255,.18)!important;border-radius:3px}.__phone_freed{outline-style:dashed!important}' +
    'video.__phone_focus:fullscreen{outline:none!important;background:#000!important}' +
    '.__phone_page{all:initial!important;position:fixed!important;left:0!important;top:0!important;right:0!important;' +
    'bottom:0!important;pointer-events:none!important;z-index:2147483647!important;' +
    'outline:3px solid #4ca3ff!important;outline-offset:-3px!important}' +
    '.__phone_page.__phone_freed{outline-style:dashed!important}.__phone_page[hidden]{display:none!important}';
  // The style goes in after the page's once it is parsed (start), and
  // before then with the first ring.
  const styled = () => {
    if (!style.isConnected && document.documentElement) document.documentElement.appendChild(style);
  };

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
  const OWN = 'a[href],button,input,select,textarea,summary,iframe,video';
  const keyed = e => !!e && e.matches('[tabindex]:not([tabindex="-1"])') && !e.matches(OWN) && !e.isContentEditable;
  let freed = null;
  const controlHolds = () => !!cur && cur === document.activeElement && keyed(cur) && freed !== cur;
  const free = e => {
    if (freed) freed.classList.remove('__phone_freed');
    freed = e;
    if (e) e.classList.add('__phone_freed');
  };
  // A page that listens for keys itself on its window, document or body (a
  // game, a slideshow, a map without a tabindex) holds them the same way
  // while nothing is under the ring and its focus is on none of the
  // browser's controls. Until it takes one, Back stays its Back and the
  // hint the links' (listens); once it took one (took), Back is its Escape
  // and lets go of them when it lets that by (pageFreed), until OK or a tap
  // on nothing takes them again. Its listeners are known in its world
  // alone, where bridge.js notes them as they come: asked by an event named
  // with KEY, for which bridge.js's listener alone listens, it cancels the
  // event for yes, and it tells of the first by another (told, below).
  const listens = () => !!KEY && !dispatchEvent(new CustomEvent('kario-listens-' + KEY, { cancelable: true }));
  let took = false, pageFreed = false;
  const ringed = () => !!cur && document.contains(cur);
  const focusOf = () => {
    const a = document.activeElement;
    return a && a !== document.body && a !== document.documentElement ? a : null;
  };
  // A frame (a game, a player the page embeds) holds them the same way for
  // the page, WebKit giving the keys to the frame the page's focus is in:
  // that frame where it would (its bridge.js says so: its focus is on none
  // of the browser's controls and it listens there, or its focus is in a
  // frame of its own that would), or, the page's focus on nothing on a
  // page that does not listen itself, the only frame a third of the screen
  // or more that would, which takes the page's focus as it is given a key.
  // keysTo: where the page's keys go with the ring on nothing, the page
  // (its document) or a frame, or none.
  const FRAMES = 'iframe,frame';
  // What each frame's bridge.js said last (state, below), by its window:
  // video, 2 where it shows a video that plays, 1 where it shows one.
  const kids = new WeakMap(), NONE = Object.freeze({ holds: false, stops: false, video: 0 });
  // Frame element f's window, and whether its document is out of this
  // one's reach (far), or null.
  const windowOf = f => {
    try {
      const w = f.contentWindow;
      return w ? { w, far: f.contentDocument === null } : null;
    } catch (x) {
      return null;
    }
  };
  const kid = f => {
    const k = windowOf(f);
    return (k && kids.get(k.w)) || NONE;
  };
  const would = f => kid(f).holds;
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
  // A frame with stops of the ring in it (links, buttons, the other controls
  // counted here, text fields: a sign-in's, a payment's, a player's, a
  // banner's; bridge.js) is a stop too: the ring coming to it goes into it,
  // to its first stop, or its last coming up or left, and its next steps go
  // from stop to stop in the frame, by place as here, until past its last
  // one a way they come back to the page (bridge.js's stepped and out). The
  // ring is drawn there, on the frame's stop, not round the frame; a text
  // field's text is the system input method's, and the Shell names the
  // frame's stop, by call.js.
  const stopsIn = e => e.matches(FRAMES) && kid(e).stops;
  // An editable region (contenteditable: a comment box, a rich-text editor,
  // a chat's) is a text field of the ring's, its root the stop and the
  // page's focus; what is in it (a link, a picture) is none, here as in a
  // frame (bridge.js). Its kind, text and the system input method's text
  // for it are call.js's, as a frame's fields are.
  const regionOf = e => {
    let r = null;
    for (let n = e; n instanceof Element && n.isContentEditable; n = n.parentElement) r = n;
    return r;
  };
  const region = e => !!e && regionOf(e) === e;
  // A video is a stop too, the keys' own player (below); one in a link or
  // a button is the link's, and a WebKit without media playback has none
  // (its video an element of no kind). While an element of the page is
  // shown full screen, the stops are those in it.
  const player = e => !!e && e.localName === 'video' && typeof e.play === 'function' &&
    !(e.parentElement && e.parentElement.closest('a[href],button'));
  const fullOf = () => document.fullscreenElement || document.webkitFullscreenElement || null;
  const all = () => {
    const full = fullOf();
    return Array.from(document.querySelectorAll(FOCUSABLE + ',' + FRAMES + ',[contenteditable],video'))
      .filter(e => (regionOf(e) ? region(e) : e.matches(FOCUSABLE) || stopsIn(e) || player(e)) && shown(e) && (!full || full.contains(e)));
  };
  const mid = r => ({ x: r.left + r.width / 2, y: r.top + r.height / 2 });

  // The video under the ring is played by the keys, whatever the page makes
  // of a finger on it (a player whose controls show on a touch alone, which
  // a keypad phone has none of): OK plays or pauses it, ← and → go SEEK
  // seconds back and on, the host app's full screen key shows it alone
  // (fullscreen). They are the element's own play, pause and time, called
  // from this world, where none of the page's scripts stands between. A
  // seek is said (seek: where it is now, length: of how long, 0 where
  // that is not known), and so is a play or a pause (played: where it is,
  // paused: which), for the Shell's notice: a player whose controls show
  // at a touch alone shows no time on a phone without one.
  const SEEK = 10;
  const lengthOf = e => (Number.isFinite(e.duration) && e.duration > 0 ? e.duration : 0);
  const playPause = e => {
    if (!e.paused && !e.ended) {
      e.pause();
    } else {
      try {
        const p = e.play();
        if (p && typeof p.catch === 'function') p.catch(() => {});
      } catch (x) {}
    }
    post({ played: e.currentTime, length: lengthOf(e), paused: e.paused });
  };
  const seek = (e, d) => {
    const s = e.seekable, start = s.length ? s.start(0) : 0, end = s.length ? s.end(s.length - 1) : 0;
    if (!(end > start)) return;
    e.currentTime = Math.min(end, Math.max(start, e.currentTime + d * SEEK));
    post({ seek: e.currentTime, length: lengthOf(e) });
  };
  const clock = s => {
    const t = Math.max(0, Math.floor(s)), h = Math.floor(t / 3600), m = Math.floor(t / 60) % 60, x = t % 60;
    return (h ? h + ':' + (m < 10 ? '0' : '') : '') + m + ':' + (x < 10 ? '0' : '') + x;
  };
  const videoAt = (x, y) => {
    for (const e of document.elementsFromPoint(x, y)) if (player(e) && shown(e)) return e;
    return null;
  };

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
  const typable = e => !!editKind(e) || region(e);
  // A control's own name (aria-label) comes before its text, as a screen
  // reader takes it: a map's text is the blank lines between its layers.
  // An editable region's text is none of its name (call.js's name for it).
  // A video's is what it is doing, and where it is of how long.
  const label = e => {
    if (!e) return '';
    if (player(e)) {
      const state = e.ended ? tr('Finished') : e.paused ? tr('Paused') : tr('Playing');
      const at = Number.isFinite(e.duration) && e.duration > 0 ? ' ' + clock(e.currentTime) + ' / ' + clock(e.duration) : '';
      const name = (e.getAttribute('aria-label') || e.getAttribute('title') || '').trim() || tr('Video');
      return (name + tr(': ') + state + at).replace(/\s+/g, ' ').slice(0, 64);
    }
    const field = e.tagName === 'INPUT' || e.tagName === 'TEXTAREA' || e.tagName === 'SELECT';
    let t = field
      ? (e.labels && e.labels[0] && e.labels[0].innerText) || e.getAttribute('aria-label') || e.placeholder || e.name || ''
      : region(e) ? e.getAttribute('aria-label') || e.getAttribute('placeholder') || e.getAttribute('name') || ''
      : e.getAttribute('aria-label') || (e.innerText || '').trim() || e.value || e.getAttribute('title') || '';
    if (e.tagName === 'SELECT' && e.selectedIndex >= 0) t += tr(': ') + e.options[e.selectedIndex].text;
    if (e.tagName === 'INPUT' && e.type === 'file') t = (t || tr('Choose file')) + (e.files && e.files.length ? tr(': ') + e.files[0].name : '');
    return t.trim().replace(/\s+/g, ' ').slice(0, 64);
  };

  // taken: the number of the last of the Shell's texts this page took
  // (setValue), with every report: one made before the page took the
  // Shell's last text says a value older than the Shell's. said: the text
  // the Shell has of the ring's text field (saidOf), the last reported or
  // the Shell's last as the field took it; own: the page changed it itself
  // since (watch). keys: the focus or the page holds the keys (Back is its
  // Escape); listens: the page holding them took none yet; freed: OK takes
  // back the keys the focus or the page let go of. picked: a label of the
  // hints that only bring the ring brought it (hintKey), said in the next
  // report alone, the one that ends them. None is made before the document
  // is parsed.
  let taken = 0, said = null, saidOf = null, started = false, picked = false;
  const post = m => window.webkit.messageHandlers.phoneNav.postMessage(JSON.stringify(m));
  // A report made for a long press (point) carries its number, and says
  // whether a stop call.js said is still the Shell's: the top page's
  // editable region with the page's focus, never one of a frame's, which
  // the point took the focus from (unframed).
  const report = () => say(0);
  const say = n => {
    const edit = typing(), page = pageHolds(), loose = pageFreed && !!keysTo();
    const value = edit ? cur.value : '', own = !!edit && cur === saidOf && value !== said;
    said = edit ? value : null;
    saidOf = edit ? cur : null;
    framed((page && took) || loose, loose);
    const m = {
      focus: label(cur), edit: edit, value: value, seq: taken,
      keys: controlHolds() || (page && took), listens: page && !took,
      freed: (!!cur && freed === cur && cur === document.activeElement) || loose,
    };
    if (own) m.own = true;
    if (hinting) m.hints = true;
    if (picked) m.picked = true;
    picked = false;
    if (cur && cur.matches('a[href]') && /^https?:/i.test(cur.href)) m.link = cur.href;
    if (n) m.point = n;
    if (n && !region(document.activeElement)) m.unframed = true;
    post(m);
    if (edit) watch();
  };
  // The page's own changes to the text of the ring's field while it has
  // the focus (a chat's box emptied once its message went, an
  // autocomplete's word, a counter cutting what is too long) are reported
  // as they come, marked as its own, with the number of the Shell's last
  // text it took: the Shell takes the text where none of its own is on its
  // way, which wins otherwise (the page's change then reported against it
  // once taken, a task on). The field is looked at a task after its input
  // events, as the selection in it moves (a script's value takes the caret
  // to its end), a task after each of the Shell's texts and OK, and every
  // WATCH ms while the page is shown with the focus. A change is reported at
  // once, the next ones at most every PACE ms (a page changing the field
  // every frame), the last of them; the first after a text of the Shell's
  // at once again.
  const WATCH = 250, PACE = 200;
  let ownAt = -Infinity, paced = 0, watching = 0, checking = 0;
  const check = () => {
    if (!typing() || cur !== saidOf || cur.value === said) return;
    const wait = ownAt + PACE - performance.now();
    if (wait > 0) {
      if (!paced) paced = setTimeout(() => { paced = 0; check(); }, wait);
      return;
    }
    ownAt = performance.now();
    report();
  };
  const soon = () => { if (!checking) checking = setTimeout(() => { checking = 0; check(); }, 0); };
  const tick = () => {
    watching = 0;
    if (!typing() || document.hidden || !document.hasFocus()) return;
    check();
    watch();
  };
  const watch = () => { if (!watching) watching = setTimeout(tick, WATCH); };
  document.addEventListener('input', e => { if (e.target === cur) soon(); }, true);
  document.addEventListener('selectionchange', () => { if (typing()) soon(); });
  // A moved focus is reported two animation frames later, after the frame
  // that shows it (phone-webview.c).
  const later = () => {
    if (started) requestAnimationFrame(() => requestAnimationFrame(report));
  };
  if (KEY) addEventListener('kario-told-' + KEY, later);

  // How far down the page is scrolled is said once it rests, SCROLLED ms
  // after its last scroll, and as it comes back from the back-forward
  // cache: a browser opens a page it let go of there again (restore).
  const SCROLLED = 250;
  let resting = 0;
  const rested = () => {
    resting = 0;
    post({ scroll: Math.max(0, Math.round(scrollY)) });
  };
  addEventListener('scroll', e => {
    if (e.target !== document) return;
    clearTimeout(resting);
    resting = setTimeout(rested, SCROLLED);
  });
  addEventListener('pageshow', e => { if (e.persisted) rested(); });
  // A page opened where it was (phone-webview's open with a scroll), once
  // it has loaded: scrolled y CSS pixels down, and again as it grows for
  // RESTORE ms (its pictures, a page its script makes) until it is there,
  // unless something else scrolled it or moved the ring first (the user,
  // the page).
  const RESTORE = 3000;
  function restore(y) {
    const end = performance.now() + RESTORE, was = cur;
    let at = scrollY;
    const go = () => {
      if (scrollY !== at || cur !== was) return;
      try {
        scrollTo({ left: scrollX, top: y, behavior: 'instant' });
      } catch (x) {
        scrollTo(scrollX, y);
      }
      at = scrollY;
      if (at < y - 1 && performance.now() < end) setTimeout(go, 100);
    };
    go();
  }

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
    if (hinting) endHints();
    if (cur) cur.classList.remove('__phone_focus');
    if (e !== freed) free(null);
    if (e) match = null;
    cur = e;
    if (e && !stopsIn(e)) {
      styled();
      e.classList.add('__phone_focus');
    }
    later();
  };

  // The frames' messages to the top frame (bridge.js's kario_keys: whether
  // a frame would hold the keys and has stops, state; what became of a key
  // it had, took; a tap in it; a step out of it, out; paging nothing in it
  // had room for, paged; where its link hints go, hinted) come to this
  // world's listener, before any of the page's, which stops them; what they
  // say is done once their event is over. Of a frame of another origin a
  // state comes by its window, the others only with the token given its
  // bridge.js alone (hi); what one of this origin says is never sure (the
  // page could say it itself). A step into a frame of another origin
  // (enter, move) or paging it (page, pageBox) carries the key, and is made
  // only for a sure one: a key
  // of WebKit's own, or such a step or one out of a frame (out) that was.
  // For any other, enter without the key only asks that frame in, for the
  // real keys after the step (bridge.js's stepped).
  const isWay = d => d === 'up' || d === 'down' || d === 'left' || d === 'right';
  const TOKEN = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => (b < 16 ? '0' : '') + b.toString(16)).join('');
  // This document's frame element that shows window w, with w and whether
  // its document is far, or null.
  const frameOf = w => {
    if (!w) return null;
    for (const f of document.querySelectorAll(FRAMES)) {
      const k = windowOf(f);
      if (k && k.w === w) return { f, w, far: k.far };
    }
    return null;
  };
  const send = (w, s) => {
    try {
      w.postMessage(s, '*');
    } catch (x) {}
  };
  let doubt = false;
  const relay = (f, what, d) => {
    const k = windowOf(f);
    if (!k || !isWay(d)) return;
    const keyed = !k.far || (!!KEY && !doubt);
    if (!keyed && what !== 'enter') return;
    send(k.w, '{"kario_keys":"' + what + '"' + (k.far && keyed ? ',"key":"' + KEY + '"' : '') + ',"d":"' + d + '"}');
  };
  // What nav.js does on a message that was not sure makes no step into
  // another origin's frame, but only asks it in.
  const doubted = (sure, f) => {
    doubt = !sure;
    try {
      f();
    } finally {
      doubt = false;
    }
  };

  // The ring coming to a frame with stops on a key gives it the focus, and
  // the step in is the frame's own on the key phone-webview makes for it
  // (stepping: bridge.js's stepped); without a key, a message says it. A
  // control that takes no focus leaves none in the frame the ring left,
  // whose stop would be the Shell's still. Its caret goes to the end of an
  // editable region, where the Shell's text goes (call.js).
  let keying = false, stepTo = '';
  const mark = (e, d) => {
    ring(e);
    if (!e) return;
    const into = stopsIn(e);
    if (into && e === document.activeElement) e.blur();
    try { e.focus(into ? { preventScroll: true, focusVisible: false } : { preventScroll: true }); } catch (x) {}
    const a = focusOf();
    if (a && a !== e && a.matches(FRAMES)) a.blur();
    if (region(e) && e === document.activeElement) try { const s = getSelection(); s.selectAllChildren(e); s.collapseToEnd(); } catch (x) {}
    e.scrollIntoView({ block: 'nearest' });
    if (into && keying) stepTo = d || 'down';
    else if (into) relay(e, 'enter', isWay(d) ? d : 'down');
  };
  const stepping = f => {
    keying = true;
    try { f(); } finally { keying = false; }
    const d = stepTo;
    stepTo = '';
    return d ? 'enter-' + d : '';
  };
  // The frame with stops that has the page's focus, while the ring is on
  // it or on nothing (a tap in it, OK giving its control the keys).
  const stepFrame = () => {
    const a = focusOf();
    return a && stopsIn(a) && (!ringed() || cur === a) ? a : null;
  };
  // The keys page a box of the page's own that scrolls (a chat's log, a
  // code block, a single-page app's whole content: an overflow-y of auto
  // or scroll, more in it than it shows) before the page: the one the
  // ring's element is in, or the one under the screen's middle with the
  // ring on nothing, in an open shadow root too (a closed one no script
  // world reaches: its host is as any element); at its end that way the
  // one it is in, and the page past them all. A box's screen is its
  // height, the page's at most. A body whose overflow is the page's (its
  // root's is visible) is the page. A box paged ends a find's match, as
  // the page scrolled does (sought). A frame there (the ring in it, or
  // the one under the screen's middle) pages first: its bridge.js goes on
  // in it as here, into a frame of its own too, and where nothing in it
  // has room that way says so (paged), for the box around the frame and
  // the page to go on from it. Another origin's frame is given that with
  // the key alone, as a step; without, it is paged round as an element.
  // to: up, down, top or bottom; leave: its ring leaves what it was on,
  // as here (scroll).
  const BOXES = /^(auto|scroll|overlay)$/;
  const isTo = t => t === 'up' || t === 'down' || t === 'top' || t === 'bottom';
  // The element at x, y of the screen, in open shadow roots too.
  const shownAt = (x, y) => {
    let e = document.elementFromPoint(x, y);
    for (let s = e && e.shadowRoot; s; s = e.shadowRoot) {
      const at = s.elementFromPoint(x, y);
      if (!at || at === e) break;
      e = at;
    }
    return e;
  };
  const pageOn = (e, to) => {
    const by = to === 'down' || to === 'bottom' ? 1 : -1, end = to === 'top' || to === 'bottom';
    const root = document.documentElement, own = getComputedStyle(root).overflowY !== 'visible';
    for (; e instanceof Element && e !== root && e !== document.scrollingElement; e = e.assignedSlot || e.parentElement || (e.parentNode && e.parentNode.host)) {
      if (e === document.body && !own) break;
      if ((by > 0 ? e.scrollHeight - e.clientHeight - e.scrollTop : e.scrollTop) < 1 || !BOXES.test(getComputedStyle(e).overflowY)) continue;
      if (end) e.scrollTo(e.scrollLeft, by > 0 ? e.scrollHeight : 0);
      else e.scrollBy(0, by * Math.min(e.clientHeight, innerHeight) * 0.8);
      match = null;
      return;
    }
    if (end) window.scrollTo(scrollX, by > 0 ? (document.scrollingElement || root).scrollHeight : 0);
    else window.scrollBy(0, by * innerHeight * 0.8);
  };
  const pageBox = (e, to, leave) => {
    const k = e instanceof Element && e.matches(FRAMES) && kid(e) !== NONE ? windowOf(e) : null;
    if (!k || (k.far && (!KEY || doubt))) {
      pageOn(e, to);
      return;
    }
    match = null;
    send(k.w, '{"kario_keys":"page","to":"' + to + '"' + (leave ? ',"leave":true' : '') + (k.far ? ',"key":"' + KEY + '"' : '') + '}');
  };
  const middle = () => shownAt(innerWidth / 2, innerHeight / 2);
  const page = d => {
    if (fullOf()) return;
    if (d === 'down' || d === 'up') pageBox(ringed() ? cur : middle(), d, false);
    later();
  };
  // The host app's scroll (web.control's: the browser's digits, the page
  // keys), a screen as the arrows page or to an end, of a box first as
  // they page, the ring on nothing counting as in the frame with stops
  // that has the page's focus while that shows: the ring leaves what it
  // was on (not a field being typed in), and the arrows go on from the
  // screen shown, as on a page just opened.
  function scroll(to) {
    if (!isTo(to)) return;
    const f = ringed() ? null : stepFrame(), r = f && f.getBoundingClientRect();
    const seen = !!f && r.bottom > 0 && r.top < innerHeight && r.right > 0 && r.left < innerWidth;
    pageBox(ringed() ? cur : seen ? f : middle(), to, true);
    if (typing()) later();
    else ring(null);
  }

  // Real key events (WebKit's own, isTrusted) come from phone-webview alone:
  // the keys the focus or the page holds, each one expected (give), a list
  // box's space, and the keys of the steps through a frame's stops (WAYS),
  // which the frame the page's focus is in has (bridge.js's stepped), the
  // page none of them, nor their default. This world's listener on the
  // window sees them before any of the page's. Of an expected one, the
  // default (an arrow's or a page key's scroll, a keypress's) is prevented
  // after the page's last listener where the page let it by, for nav.js
  // or the Shell to do what the key does beside the page, and its
  // then(taken) follows once the key is up.
  // None types into a text field, whose text is the system input method's:
  // WebKit gives the keypress to a field the page focuses in answer to the
  // keydown. A key the page stopped (stopPropagation,
  // stopImmediatePropagation, cancelBubble) without preventing its default
  // is the page's, wherever it stopped it, and its default goes on, as in
  // desktop browsers: an arrow scrolls the page. What became of one WebKit
  // gave a frame its bridge.js tells (took). expected: the keys given, by
  // number, the oldest first (first to next), with what takes their fate.
  const expected = new Map();
  let first = 0, next = 0, held = null;
  const field = t => t instanceof Element && (t.matches('input,textarea,select') || t.isContentEditable);
  const settle = () => {
    const h = held;
    if (!h) return;
    held = null;
    clearTimeout(h.timer);
    for (const l of h.lasts) removeEventListener(l.type, l.last);
    h.then(!(h.down && (!h.press || h.typed)));
  };
  const stale = () => {
    while (first < next) {
      const x = expected.get(first);
      if (x && performance.now() - x.at <= 5000) return;
      expected.delete(first++);
      if (x) x.then(true);
    }
  };
  const expect = (key, then) => {
    stale();
    expected.set(next++, { key, at: performance.now(), then });
  };
  // What takes the fate of the first key expected that is key, no longer
  // expected.
  const due = key => {
    for (let i = first; i < next; i++) {
      const x = expected.get(i);
      if (x && x.key === key) {
        expected.delete(i);
        return x.then;
      }
    }
    return null;
  };
  const WAYS = new Set(['F20', 'F21', 'F22', 'F23', 'F24']), CODES = new Set([131, 132, 133, 134, 135]);
  const SCROLLS = /^(Arrow(Up|Down|Left|Right)|PageUp|PageDown|Home|End)$/;
  const gate = e => {
    if (!e.isTrusted) return;
    if (WAYS.has(e.key) || CODES.has(e.keyCode)) {
      e.preventDefault();
      e.stopImmediatePropagation();
      return;
    }
    if (e.type === 'keydown') {
      settle();
      stale();
      const then = due(e.key);
      if (!then) return;
      held = { then, lasts: [], timer: setTimeout(settle, 1000), down: false, press: false, typed: false };
    }
    const h = held;
    if (!h) return;
    if (e.type === 'keyup') {
      settle();
      return;
    }
    if (e.type === 'keypress') {
      h.press = true;
      if (field(e.target)) e.preventDefault();
    }
    const last = ev => {
      if (ev !== e || e.defaultPrevented || e.cancelBubble) return;
      if (e.type === 'keydown') h.down = true; else h.typed = true;
      if (e.type === 'keypress' || SCROLLS.test(e.key)) e.preventDefault();
    };
    addEventListener(e.type, last);
    h.lasts.push({ type: e.type, last });
  };
  for (const t of ['keydown', 'keypress', 'keyup']) addEventListener(t, gate, true);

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
  // A key the focus or the page holds, to the page's focus: a real one
  // (WebKit's own: isTrusted and a user's gesture, which some pages need),
  // made by phone-webview on the answer 'real' ('real-in' for a frame:
  // first the keys that take the focus on into the frame of its that would
  // hold them for it, bridge.js's stepped), or a script's at once for a
  // character no one key types. then(taken, real) follows once the page
  // had it, taken when it prevented its default. A page that moved its
  // focus in answer (a list box of its own, tabs) takes the ring with it,
  // but for a frame, whose keys it takes; one holding the keys itself that
  // took one takes keys from then on (took).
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
    if ([...ch].length <= 1) {
      expect(k.key, taken => { had(taken); then(taken, true); });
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
    if (hinting && typeof ch === 'string' && ch) return hintKey(ch);
    if (typeof ch !== 'string' || !ch || typing() || !holds()) return '';
    return give(keyOf(ch), ch, (taken, real) => {
      if (real && !taken) post({ unused: ch });
      return taken ? 'taken' : '';
    });
  }

  // A page key (Page Up, Page Down, Home, End) the Shell gives the focus or
  // the page that holds the keys, as press a character: one it lets by
  // comes back in an unused message (key: its name), for the Shell to
  // scroll by. The Shell gives every page one while the hints are up: it
  // ends them, as an arrow does, and goes on as without them.
  const PAGE_KEYS = { pageup: ['PageUp', 33], pagedown: ['PageDown', 34], home: ['Home', 36], end: ['End', 35] };
  function pageKey(name) {
    const k = PAGE_KEYS[name];
    if (!k) return '';
    if (hinting) endHints();
    if (typing() || !holds()) return '';
    return give({ key: k[0], code: k[0], keyCode: k[1] }, '', (taken, real) => {
      if (real && !taken) post({ unused: name, key: true });
      return taken ? 'taken' : '';
    });
  }

  // Back: Escape for the focus or the page that holds the keys, which lets
  // go of them unless it took that; '' when none holds them, or the page
  // that does took none yet (Back is the page's).
  function escape() {
    if (hinting) {
      endHints();
      return 'held';
    }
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
  // first, a step of the ring when it lets that by. In a frame with stops
  // that has the page's focus the step is the frame's own, on the key
  // phone-webview makes for it ('step-' and the way: bridge.js's stepped),
  // or a message's after a key the page had.
  function move(d) {
    if (hinting) {
      endHints();
      return '';
    }
    if (holds() && ARROWS[d]) {
      return give({ key: ARROWS[d][0], code: ARROWS[d][0], keyCode: ARROWS[d][1] }, '', taken => {
        const f = stepFrame();
        if (taken) return '';
        if (f) relay(f, 'move', d); else step(d);
        return '';
      });
    }
    if (ringed() && player(cur) && (d === 'left' || d === 'right')) {
      seek(cur, d === 'left' ? -1 : 1);
      return '';
    }
    if (stepFrame()) return 'step-' + d;
    return stepping(() => step(d));
  }

  // The nearest control past the focus's edge in the direction (a control
  // on the same line a few pixels lower is not "down"), by the gap between
  // edges plus double the offset across, as a frame's ring goes too
  // (bridge.js's nearest). Up and down go a line at a time: only the
  // nearest control's line counts, the controls that start before its
  // middle, so that a link at the far end of the next line comes before a
  // control two lines on right under the focus. A target within one more
  // screen gets the focus (scrolled to, the text in between stays on
  // screen); one farther away pages first. With the ring on nothing, down
  // and right take the first control on screen, the first at least half of
  // which is below its top (one the page scrolled mostly past is above);
  // up and left page. After a find in page they go on from its
  // match in reading order instead, as Tab does on a computer: down and
  // right to the first control after it, up and left to the last before
  // it (a link it is in first; not one with other controls in it, a page
  // that takes clicks on its body), paging where there is none.
  const reach = (e, d) => {
    const r = e && e.getBoundingClientRect();
    if (!e || (d === 'down' && r.bottom > innerHeight * 1.8) || (d === 'up' && r.top < -innerHeight * 0.8)) page(d);
    else mark(e, d);
  };
  // From a frame with stops that has the focus with the ring on nothing,
  // the ring goes on as from the frame.
  function step(d) {
    const es = all(), from = ringed() ? cur : sought() ? null : stepFrame();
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
    endHints();
    const s = getSelection(), r = n > 0 && s.rangeCount ? s.getRangeAt(0) : null;
    match = r && !r.collapsed && r.startContainer.getRootNode() === document ? { r: r.cloneRange(), x: scrollX, y: scrollY } : null;
    if (n > 0 && cur) ring(null);
  }

  // The host app's full screen key: the ring's video shown alone, else the
  // one playing, else the one most on screen, the ring going to it; '' on
  // a page without one. A frame that says it shows a video (bridge.js's
  // state) is as its video: the ring in it, its video playing, or it the
  // most on screen; the page's focus goes to it, and 'full-in' has
  // phone-webview make the key its bridge.js shows its video at (F20 with
  // Alt, bridge.js's full). phone-webview ends it (Back, the key again).
  function fullscreen() {
    const area = e => {
      const r = e.getBoundingClientRect();
      return Math.max(0, Math.min(r.right, innerWidth) - Math.max(r.left, 0)) * Math.max(0, Math.min(r.bottom, innerHeight) - Math.max(r.top, 0));
    };
    const vs = Array.from(document.querySelectorAll('video')).filter(e => player(e) && shown(e));
    const fs = Array.from(document.querySelectorAll(FRAMES)).filter(f => kid(f).video > 0 && shown(f)), f = stepFrame();
    const on = ringed() ? (player(cur) || fs.includes(cur) ? cur : null) : f && fs.includes(f) ? f : null;
    const v = on || vs.find(e => !e.paused && !e.ended) || fs.find(e => kid(e).video === 2) ||
      vs.concat(fs).reduce((b, e) => (b && area(b) >= area(e) ? b : e), null);
    if (v && v.matches(FRAMES)) {
      if (v !== cur) ring(v);
      if (v !== document.activeElement) try { v.focus({ preventScroll: true, focusVisible: false }); } catch (x) {}
      return 'full-in';
    }
    const go = v && (v.requestFullscreen || v.webkitRequestFullscreen);
    if (!go) return '';
    if (v !== cur) ring(v);
    try {
      const p = go.call(v);
      if (p && typeof p.catch === 'function') p.catch(() => {});
    } catch (x) {}
    return 'video';
  }
  // Link hints, as a keyboard's browser gives them (Vimium's): the Shell's
  // hint key (webhints.go) labels every link, button and field on the
  // screen with letters of the home row, the shortest that tell them
  // apart, in reading order, so that the same page scrolled the same way
  // has the same labels; the hint key itself is none of them, and ends
  // them typed again. They are drawn over the page in a closed shadow
  // root, fixed and taking no pointer: the page's layout is untouched, and
  // its scripts neither read nor style them, as big as the Shell's text
  // (zoom: Large text's). Typing a label does what OK does on what it is
  // on, the ring brought there (a field takes the focus for typing, a list
  // box opens), or only brings the ring there (focus: the Shell's other
  // hint key), the report that ends them saying so (picked), also where
  // the ring was on it already; a character no label goes on with, Back,
  // an arrow, OK, a press of the finger or the ring moving ends them. The
  // characters typed meanwhile are the labels' alone, none the page's. A
  // label follows its control as the page scrolls, and goes while it is
  // off the screen.
  // The stops of a frame on the screen get theirs too, in the page's
  // reading order where the frame is: its bridge.js says where those on
  // the screen are (hints, by the frame keys' way, kario_keys), each
  // frame of its own's first, and draws their labels with the letters
  // given here (hint-codes); those here cover are none. Until all said,
  // or HINT_WAIT ms, nothing is drawn and the letters typed wait. The
  // letters typed go on to them (hint-typed), and the end, with the label
  // typed to the frame whose it is (hint-end): its bridge.js brings its
  // ring to it, and phone-webview the page's focus on into the frame and
  // OK there, by real keys (hint-in; hint-on, the ring alone, the frame's
  // call.js saying its stop picked), as a frame of another site takes
  // neither but in a user's gesture.
  const HINT_KEYS = 'asdfghjk';
  const HINT_WAIT = 300;
  let hinting = null;
  // n labels: the first that is too few grows into longer ones, in turn,
  // until there are enough (one or two letters up to 64).
  const hintCodes = n => {
    const cs = [''];
    let i = 0;
    while (cs.length - i < n || cs.length === 1) {
      const p = cs[i++];
      for (const ch of HINT_KEYS) cs.push(p + ch);
    }
    return cs.slice(i, i + n);
  };
  // Where e's label goes: the top left of the first of its boxes on the
  // screen whose middle shows e and not something over it (a fixed header
  // over a link scrolled under it), or null.
  const hintAt = e => {
    for (const r of e.getClientRects()) {
      const x0 = Math.max(r.left, 0), y0 = Math.max(r.top, 0);
      const x1 = Math.min(r.right, innerWidth), y1 = Math.min(r.bottom, innerHeight);
      if (x1 - x0 < 1 || y1 - y0 < 1) continue;
      const hit = document.elementFromPoint((x0 + x1) / 2, (y0 + y1) / 2);
      if (!hit || hit === e || e.contains(hit) || hit.contains(e) || hit.control === e) return { x: x0, y: y0 };
    }
    return null;
  };
  // Styles set one by one (CSSOM), which no Content-Security-Policy of the
  // page refuses, as it may an inline style or a style sheet.
  const css = (e, p) => { for (const k of Object.keys(p)) e.style.setProperty(k, p[k], 'important'); };
  const HINT_HOST = {
    all: 'initial', display: 'block', position: 'fixed', left: '0', top: '0', right: '0', bottom: '0',
    overflow: 'hidden', 'pointer-events': 'none', 'z-index': '2147483647',
  };
  const hintLabel = z => ({
    display: 'block', position: 'absolute', margin: '0', padding: '0 ' + 2 * z + 'px',
    font: 'bold ' + 12 * z + 'px/' + 14 * z + 'px sans-serif',
    color: '#1a1a1a', background: '#ffd83d', border: '1px solid #8c6d00', 'border-radius': 3 * z + 'px',
    'box-shadow': '0 1px 2px rgba(0,0,0,.4)', 'white-space': 'nowrap', 'pointer-events': 'none',
  });
  const placeHints = () => {
    const h = hinting;
    if (!h || !h.host) return;
    h.raf = 0;
    if (!h.host.isConnected) {
      endHints();
      return;
    }
    for (const it of h.items) {
      if (it.f) continue;
      it.at = document.contains(it.e) && shown(it.e) ? hintAt(it.e) : null;
      const on = !!it.at && it.code.startsWith(h.typed);
      it.s.style.setProperty('display', on ? 'block' : 'none', 'important');
      if (!on) continue;
      it.done.data = h.typed.toUpperCase();
      it.rest.data = it.code.slice(h.typed.length).toUpperCase();
      css(it.s, {
        left: Math.max(0, Math.min(it.at.x, innerWidth - it.s.offsetWidth)) + 'px',
        top: Math.max(0, Math.min(it.at.y, innerHeight - it.s.offsetHeight)) + 'px',
      });
    }
  };
  // The frames asked, and the one whose label was typed (hit, with it).
  const endHints = (hit, code) => {
    const h = hinting;
    if (!h) return;
    hinting = null;
    clearTimeout(h.waiting);
    if (h.raf) cancelAnimationFrame(h.raf);
    if (h.host) {
      document.removeEventListener('scroll', h.again, true);
      removeEventListener('resize', h.again);
      document.removeEventListener('load', h.again, true);
      h.host.remove();
    }
    for (const it of h.items) {
      if (it.f) send(it.w, '{"kario_keys":"hint-end"' + (it === hit ? ',"code":"' + code + '","focus":' + h.focus : '') + hintKeyOf(it) + '}');
    }
    later();
  };
  addEventListener('pagehide', () => endHints());
  addEventListener('pointerdown', e => { if (e.isTrusted) endHints(); }, true);
  const hintKeyOf = it => (it.far ? ',"key":"' + KEY + '"' : '');
  // The part of frame f's document shown within c (x0, y0, x1, y1 of this
  // viewport), in its own pixels, as inside maps a point; null for none.
  const framing = f => {
    const r = f.getBoundingClientRect(), s = getComputedStyle(f);
    const kx = f.offsetWidth ? r.width / f.offsetWidth : 1, ky = f.offsetHeight ? r.height / f.offsetHeight : 1;
    const left = parseFloat(s.paddingLeft) || 0, right = parseFloat(s.paddingRight) || 0;
    const above = parseFloat(s.paddingTop) || 0, below = parseFloat(s.paddingBottom) || 0;
    return { x: r.left + (f.clientLeft + left) * kx, y: r.top + (f.clientTop + above) * ky, kx, ky,
      w: f.clientWidth - left - right, h: f.clientHeight - above - below };
  };
  const clipOf = (f, c) => {
    if (f.hasAttribute('sandbox') && !/(^|\s)allow-scripts(\s|$)/i.test(f.getAttribute('sandbox'))) return null;
    const g = framing(f);
    const x0 = Math.max(0, (c[0] - g.x) / g.kx), y0 = Math.max(0, (c[1] - g.y) / g.ky);
    const x1 = Math.min(g.w, (c[2] - g.x) / g.kx), y1 = Math.min(g.h, (c[3] - g.y) / g.ky);
    return [x0, y0, x1, y1].every(Number.isFinite) && x1 - x0 >= 1 && y1 - y0 >= 1 ? [x0, y0, x1, y1] : null;
  };
  // The labels drawn: their number, '0' with nothing on the screen to
  // label, '-1' while a text field has the focus (the characters are its);
  // 'wait' while frames are asked: the number comes as hinted (view.c),
  // with what a label typed meanwhile has phone-webview do (then).
  function hints(focus, zoom) {
    endHints();
    if (typing() || !document.documentElement) return '-1';
    const items = [], view = [0, 0, innerWidth, innerHeight];
    for (const e of all()) {
      if (!e.matches(FRAMES)) {
        if (hintAt(e)) items.push({ e });
        continue;
      }
      const k = windowOf(e), c = k && !(k.far && !KEY) && clipOf(e, view);
      if (c) items.push({ f: e, w: k.w, far: k.far, c, at: null });
    }
    const z = typeof zoom === 'number' && zoom >= 1 && zoom <= 3 ? zoom : 1;
    hinting = { focus: focus === true, z, items, typed: '', queue: '', host: null, raf: 0, again: null, waiting: 0 };
    const fs = items.filter(it => it.f);
    if (!fs.length) return String(drawHints());
    for (const it of fs) {
      send(it.w, '{"kario_keys":"hints","c":[' + it.c.join(',') + '],"wait":' + (HINT_WAIT - 50) + hintKeyOf(it) + '}');
    }
    hinting.waiting = setTimeout(hintsSaid, HINT_WAIT);
    report();
    return 'wait';
  }
  // A frame's answer: where the middles of its labels' controls are, in
  // its pixels; those here cover, or off the screen, get none.
  const HINT_MAX = 512;
  const hintedIn = (w, at) => {
    const h = hinting, it = h && h.waiting ? h.items.find(x => x.f && x.w === w && !x.at) : null;
    if (!it) return;
    const g = framing(it.f);
    it.at = [];
    for (let i = 0; i + 1 < at.length && i < 2 * HINT_MAX; i += 2) {
      const x = g.x + at[i] * g.kx, y = g.y + at[i + 1] * g.ky;
      it.at.push(x >= 0 && y >= 0 && x < innerWidth && y < innerHeight && document.elementFromPoint(x, y) === it.f);
    }
    if (h.items.every(x => !x.f || x.at)) hintsSaid();
  };
  const hintsSaid = () => {
    const h = hinting;
    if (!h || !h.waiting) return;
    clearTimeout(h.waiting);
    h.waiting = 0;
    const n = drawHints();
    let then = '';
    for (const ch of h.queue) {
      if (hinting !== h) break;
      then = hintKey(ch);
    }
    post({ hinted: n, then: then === 'taken' ? '' : then });
  };
  // The labels given out and drawn: the page's own here, a frame's sent
  // to it; their number (0: none, the hints end).
  const drawHints = () => {
    const h = hinting;
    let n = 0;
    for (const it of h.items) n += it.f ? (it.at || []).filter(Boolean).length : 1;
    if (!n) {
      endHints();
      return 0;
    }
    const codes = hintCodes(n), host = document.createElement('div'), root = host.attachShadow({ mode: 'closed' });
    css(host, HINT_HOST);
    let i = 0;
    for (const it of h.items) {
      if (it.f) {
        it.codes = (it.at || []).map(on => (on ? codes[i++] : ''));
        if (it.at) send(it.w, '{"kario_keys":"hint-codes","codes":' + JSON.stringify(it.codes) + ',"z":' + h.z + hintKeyOf(it) + '}');
        continue;
      }
      const s = document.createElement('span'), typed = document.createElement('span');
      const done = document.createTextNode(''), rest = document.createTextNode('');
      css(s, hintLabel(h.z));
      css(typed, { color: '#8c6d00' });
      typed.appendChild(done);
      s.append(typed, rest);
      root.appendChild(s);
      Object.assign(it, { code: codes[i++], s, done, rest, at: null });
    }
    document.documentElement.appendChild(host);
    h.host = host;
    h.again = () => { if (hinting && !hinting.raf) hinting.raf = requestAnimationFrame(placeHints); };
    document.addEventListener('scroll', h.again, true);
    addEventListener('resize', h.again);
    document.addEventListener('load', h.again, true);
    placeHints();
    report();
    return n;
  };
  // A label typed: what OK does on what it is on. A control of the page's
  // own that takes the keys is pressed only where it says it is a button
  // or a link; else it takes the keys, as from a tap.
  const PRESSED = '[role=button],[role=link],[role=checkbox],[role=menuitem],[role=option],[role=tab],[onclick]';
  const follow = e => {
    if (!document.contains(e) || !shown(e)) return 'taken';
    mark(e);
    if (e.tagName === 'SELECT' || (e.tagName === 'INPUT' && e.type === 'file')) return 'native';
    if (!typable(e) && (!keyed(e) || e.matches(PRESSED))) e.click();
    return 'taken';
  };
  // A character typed with the labels up: 'taken', 'native' for a list
  // box's real space (activate's), 'hint-in' or 'hint-on' for a frame's
  // label (hintIn). Those typed before the labels are drawn wait.
  const hintKey = ch => {
    const h = hinting;
    if (h.waiting) {
      h.queue += ch;
      return 'taken';
    }
    const typed = h.typed + ch.toLowerCase(), left = [];
    for (const it of h.items) {
      if (!it.f && it.at && it.code.startsWith(typed)) left.push({ it, code: it.code });
      for (const c of (it.f && it.codes) || []) if (c && c.startsWith(typed)) left.push({ it, code: c });
    }
    const hit = left.find(x => x.code === typed);
    if (hit && hit.it.f) return hintIn(hit.it, typed);
    if (!left.length || hit) {
      endHints();
      if (!hit) return 'taken';
      if (!h.focus) return follow(hit.it.e);
      if (document.contains(hit.it.e) && shown(hit.it.e)) {
        picked = true;
        mark(hit.it.e);
      }
      return 'taken';
    }
    h.typed = typed;
    for (const it of h.items) if (it.codes) send(it.w, '{"kario_keys":"hint-typed","typed":"' + typed + '"' + hintKeyOf(it) + '}');
    placeHints();
    return 'taken';
  };
  // A frame's label typed: the frame brings its ring to its control (or
  // on into a frame of its own), with the page's focus in the frame, as a
  // long press does (aimIn), and phone-webview the rest.
  const hintIn = (it, code) => {
    const focus = hinting.focus;
    endHints(it, code);
    if (cur) ring(null);
    pageFreed = false;
    if (it.f !== document.activeElement) try { it.f.focus({ preventScroll: true, focusVisible: false }); } catch (x) {}
    return focus ? 'hint-on' : 'hint-in';
  };

  // OK on the focus: a list box and a file field open with a real key press
  // (pages cannot open them from script), so they are left to phone-webview.
  // A text field the page took the focus from gets it back (a script's
  // click would not focus it). A control of the page's own, or a page with
  // the ring on nothing, that let go of the keys takes them again. On a
  // frame with stops OK is the frame's own, on the key phone-webview makes
  // for it ('press-in': bridge.js's press), and goes in where the frame
  // has not the focus; a control of its page's own that takes keys there
  // takes them from the page, as one a tap gave the focus would.
  function activate() {
    if (hinting) {
      endHints();
      return '';
    }
    const enter = { key: 'Enter', code: 'Enter', keyCode: 13 };
    if (!ringed()) {
      if (pageFreed && keysTo()) {
        pageFreed = false;
        later();
        return '';
      }
      if (pageHolds()) return give(enter, '\r', () => '');
      return stepFrame() ? 'press-in' : '';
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
    if (player(cur)) {
      playPause(cur);
      return '';
    }
    if (stopsIn(cur)) {
      if (cur !== document.activeElement) return stepping(() => mark(cur, 'down'));
      if (!would(cur)) return 'press-in';
      pageFreed = false;
      ring(null);
      return '';
    }
    if (typable(cur) && cur !== document.activeElement) cur.focus(); else cur.click();
    return '';
  }

  // The input method's text into the focused field, through the native
  // setter so that pages that track their fields (React and the like) see it.
  // Text for a field that lost the focus is dropped, and the Shell told.
  // What the field holds of it before the page hears of it is the Shell's
  // (said): its value as the browser keeps it (an e-mail address without
  // the spaces at its ends, a number field's "4." none), no change of the
  // page's.
  function setValue(v, seq) {
    if (seq > taken) taken = seq;
    if (!typing()) { later(); return; }
    const proto = cur.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(proto, 'value').set.call(cur, v);
    said = cur.value;
    saidOf = cur;
    ownAt = -Infinity;
    cur.dispatchEvent(new Event('input', { bubbles: true }));
    soon();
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
    soon();
  }

  // A finger's tap is the page's own: phone-webview gives it the touch, and
  // WebKit clicks where it came down unless the page prevented that (view.c's
  // view_tap), focusing what is there, a text field's caret at an end of the
  // word the finger came down on.
  // The ring follows to the control it pressed (a label's control, the
  // editable region it is in, the video under a player's own layers), or
  // goes where it pressed none, so that the keys and the system's input
  // method go on from there; a field the page's script focuses in answer,
  // within a second, takes it too. It is the tap's touch that counts (its
  // touchstart, TAP: view.c's TAP_TOUCH), the click a second after it
  // none. phone-webview logs what it came down on. A drag the page takes as
  // a touchscreen's (touch.js) is no tap.
  const TAPPABLE = FOCUSABLE + ',[role=button],[role=link],summary';
  const TAP = 1;
  let tapped = -Infinity, touched = -Infinity;
  const tag = e => '<' + e.tagName.toLowerCase() + (e.tagName === 'INPUT' ? ' type=' + e.type : '') + '>';
  const tapOn = (hit, x, y) => {
    match = null;
    const label = hit && hit.closest('label');
    const t = hit && (regionOf(hit) || hit.closest(TAPPABLE) || (label && label.control) || videoAt(x, y));
    const to = t && shown(t) ? t : null;
    post({ tap: to ? tag(to) : (hit ? tag(hit) : 'the page') + ', nothing a key presses' });
    if (to !== cur) ring(to);
    else if (to && to === freed) { free(null); later(); }
    if (!to && pageFreed) {
      pageFreed = false;
      later();
    }
  };
  const tap = e => {
    const now = performance.now();
    if (!e.isTrusted || e.pointerType === 'touch' || now - tapped < 100 || now - touched < 1000) return;
    tapped = now;
    tapOn(e.target instanceof Element ? e.target : null, e.clientX, e.clientY);
  };
  addEventListener('pointerdown', tap, true);
  addEventListener('mousedown', tap, true);
  addEventListener('touchstart', e => {
    const t = e.changedTouches[0];
    if (!e.isTrusted || !t || t.identifier !== TAP) return;
    tapped = touched = performance.now();
    tapOn(e.target instanceof Element ? e.target : null, t.clientX, t.clientY);
  }, { capture: true, passive: true });
  // A finger's long press (view.c's view_point: x, y of the surface, w its
  // width) presses nothing: the ring goes to what a tap there would press,
  // or off what it was on where that is nothing, so that the Shell's
  // Options are for what is under the finger, and the report that says so
  // goes at once, with n; a frame that had the page's focus has it no more.
  // In a frame with stops it goes on into the frame, as a tap's focus does
  // ('in'): the ring here off, the page's focus to the frame, and the spot
  // in the frame's pixels to its bridge.js (aim), by the key to another
  // origin's; the frame's call.js says what is there, and that answers the
  // point (view.c's pointing).
  // A text field is not focused: its caret and the input method are a
  // tap's.
  function point(x, y, w, n) {
    const k = w > 0 ? innerWidth / w : 1, px = x * k, py = y * k, at = document.elementFromPoint(px, py);
    const hit = at instanceof Element ? at : null;
    match = null;
    if (hit && stopsIn(hit) && aimIn(hit, px, py)) {
      report();
      return 'in';
    }
    const label = hit && hit.closest('label');
    const t = hit && (regionOf(hit) || hit.closest(TAPPABLE) || (label && label.control));
    const to = t && shown(t) && !t.matches(FRAMES) ? t : null;
    if (to !== cur) ring(to);
    if (to && !typable(to)) try { to.focus({ preventScroll: true }); } catch (e) {}
    const a = focusOf();
    if (a && a !== to && a.matches(FRAMES)) a.blur();
    say(n);
    return '';
  }
  // The 2D part of what element e is drawn through, its own transforms and
  // its ancestors' (translate, rotate, scale, then transform, each): its
  // a, b, c, d turn, skew, scale and mirror; a perspective is not worked
  // out. As touch.js's and bridge.js's turn.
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
      } catch (x) {}
      m = t.multiply(m);
    }
    return m;
  };
  // Where x, y of this viewport is in frame f's, as touch.js's inside:
  // null on its border, or where its document runs no script. Its box
  // turned (turn) and put where it shows (its bounding box) gives the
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
    if (!Number.isFinite(fx) || !Number.isFinite(fy) || fx < 0 || fy < 0 || fx >= f.clientWidth - left - right ||
      fy >= f.clientHeight - above - below) return null;
    if (f.hasAttribute('sandbox') && !/(^|\s)allow-scripts(\s|$)/i.test(f.getAttribute('sandbox'))) return null;
    return { x: fx, y: fy };
  };
  // A long press at x, y of this viewport, on frame f, into it: whether it
  // went. Another origin's frame under it in frames of this page's origin,
  // whose bridge.js has no key (a page reaches their scripts), gets it
  // from here, with the key, by its place in each (this world reaches
  // their documents); their bridge.js give it the page's focus (aim).
  const aimIn = (f, x, y) => {
    const k = windowOf(f), p = inside(f, x, y);
    if (!k || !p || (k.far && !KEY)) return false;
    if (cur) ring(null);
    pageFreed = false;
    if (f !== document.activeElement) try { f.focus({ preventScroll: true, focusVisible: false }); } catch (e) {}
    send(k.w, '{"kario_keys":"point","x":' + p.x + ',"y":' + p.y + (k.far ? ',"key":"' + KEY + '"' : '') + '}');
    for (let e = f, q = p, j = k; KEY && !j.far; ) {
      let d = null;
      try { d = e.contentDocument; } catch (x) {}
      const at = d && d.elementFromPoint(q.x, q.y);
      if (!at || !at.matches(FRAMES)) break;
      j = windowOf(at), q = j && inside(at, q.x, q.y), e = at;
      if (!q) break;
      if (j.far) send(j.w, '{"kario_keys":"point","x":' + q.x + ',"y":' + q.y + ',"key":"' + KEY + '"}');
    }
    return true;
  };
  addEventListener('focusin', e => {
    const t = e.target;
    if (performance.now() - tapped < 1000 && t !== cur && t instanceof Element && t.matches(TAPPABLE) && shown(t)) ring(t);
  }, true);
  // A tap in a frame (its bridge.js tells of it) presses nothing of the
  // page's own: the ring goes, and the page or the frame has the keys again.
  const frameTap = f => {
    post({ tap: tag(f) });
    endHints();
    if (cur) ring(null);
    if (pageFreed) {
      pageFreed = false;
      later();
    }
  };
  // The page's focus going into a frame or out of one moves no element's.
  addEventListener('blur', e => { if (e.target === window) later(); });
  addEventListener('focus', e => { if (e.target === window) later(); });

  addEventListener('message', e => {
    const s = e.data;
    if (typeof s !== 'string' || !s.startsWith('{"kario_keys"')) return;
    e.stopImmediatePropagation();
    let m;
    try {
      m = JSON.parse(s);
    } catch (x) {
      return;
    }
    const k = m && typeof m === 'object' ? frameOf(e.source) : null;
    if (!k) return;
    const what = m.kario_keys, f = k.f;
    if (what === 'state') {
      kids.set(k.w, { holds: m.holds === true, stops: m.stops === true, video: m.video === 1 || m.video === 2 ? m.video : 0 });
      if (k.far) send(k.w, '{"kario_keys":"hi","token":"' + TOKEN + '"}');
      setTimeout(later, 0);
      return;
    }
    if (k.far && m.token !== TOKEN) return;
    const focused = f === document.activeElement, sure = k.far && m.sure === true;
    const name = m.name, fate = m.taken !== false, d = m.d, at = m.at, to = m.to;
    setTimeout(() => {
      if (what === 'hinted' && Array.isArray(at) && at.every(Number.isFinite)) {
        hintedIn(k.w, at);
      } else if (what === 'took' && focused && typeof name === 'string') {
        const then = due(name);
        if (then) doubted(sure, () => then(fate));
      } else if (what === 'tap') {
        frameTap(f);
      } else if (what === 'out' && focused && isWay(d)) {
        // Past its last stop a way a frame gives the arrows back (stopsIn).
        doubted(sure, () => { if (stepFrame() === f) step(d); });
      } else if (what === 'paged' && isTo(to)) {
        pageOn(f, to);
      }
    }, 0);
  }, true);

  // A page back from the back-forward cache gives the focus back to the
  // text field that had it as the page went, where WebKit did not keep it.
  let kept = null;
  addEventListener('pagehide', () => { kept = cur && cur === document.activeElement && typable(cur) ? cur : null; });
  addEventListener('pageshow', e => {
    if (!e.persisted) return;
    if (kept && kept !== document.activeElement) try { kept.focus({ preventScroll: true }); } catch (x) {}
    report();
  });
  document.addEventListener('change', e => { if (e.target === cur) later(); }, true);
  for (const t of ['play', 'pause', 'seeked', 'ended', 'loadedmetadata']) document.addEventListener(t, e => { if (e.target === cur) later(); }, true);
  // A text field the page focuses itself (its script, a label, autofocus)
  // takes the ring and the keys, and the Shell hears of every move of the
  // page's focus: off the field, the keys stop.
  document.addEventListener('focusin', e => { if (e.target !== cur && typable(e.target)) ring(e.target); else later(); }, true);
  document.addEventListener('focusout', later, true);
  // phone-webview's calls, the ring on a text field that has the focus
  // already and the first report, once the document is parsed: first of
  // all the listeners of its DOMContentLoaded, which no page's stops.
  const start = () => {
    if (started) return;
    started = true;
    if (document.documentElement) document.documentElement.appendChild(style);
    Object.defineProperty(window, '__phoneNav', { value: Object.freeze({ move, activate, setValue, submit, press, pageKey, escape, found, fullscreen, point, scroll, hints, restore }) });
    if (typable(document.activeElement)) ring(document.activeElement);
    report();
  };
  if (document.readyState === 'loading') addEventListener('DOMContentLoaded', start, true);
  else start();
})(/*TEXT*/{}, /*KEY*/'');
