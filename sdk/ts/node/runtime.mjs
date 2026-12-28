// The module "kario" on Node.js (29-app-development.md): what kario-jsrt
// does in C (jsrt/src/kario.c, dispatch.c, store.c) over a transport, so the same
// main.js runs on the developer machine as on the device. kario.mjs gives it
// the Shell's socket on fd 3 (kario run), fake.mjs a test's fake Shell
// (kario test). Only what the protocol carries is here: no file, socket or
// process for the app (Node itself is not a sandbox; the device's engine is).
import { cacheLimitOf, limitOf, noDb } from "./db.mjs";
import { replyFiles } from "./files.mjs";
import { defaultLang, languages } from "./languages.mjs";
import { createNet } from "./net.mjs";

export const PROTO = "phone.ui/0";
// At most this much JSON in an app's storage (as the mini-program host).
const MAX_STORAGE = 1 << 20;
// The Shell keeps at most this many pages; a push beyond replaces the top.
const MAX_STACK = 32;
// The largest state a Shell keeps for a tombstone (ui.MaxSavedState).
const MAX_SAVED_STATE = 64 << 10;
// The pictures kept for a new Shell: at most the Shell's own limits on an
// app's, this many (ui.ImagesMax) of this many bytes together
// (ui.ImageBytesMax).
const IMAGES_MAX = 64;
const IMAGE_BYTES_MAX = 8 << 20;
// The longest line the Shell reads, its newline included (wire.MaxLine): it
// ends an app that sends a longer one.
const MAX_LINE = 4 << 20;
const MESSAGE_TOO_LONG = "the message is over 4 MB";
const EVENTS = new Set(["start", "action", "key", "input", "popped", "foreground", "background", "save", "event", "notif", "resync"]);
const KEEPALIVE_REFUSED = "net.keepalive: a TypeScript app keeps its own connection as a WebSocket (new WebSocket(url, protocols, { keepalive }))";
const FILES_BEFORE_START = "call: files go with a call once the system has started the app";
const FILES_WITHOUT_ADDON =
  "call: files go from Node.js to the system through kario-native.node, which kario builds with a C compiler; it is not there (kario run -engine jsrt runs the app on kario-jsrt instead)";
const MEMFILE_WITHOUT_ADDON =
  "memFile: Node.js makes a memfd through kario-native.node, which kario builds with a C compiler; it is not there (kario run -engine jsrt runs the app on kario-jsrt instead)";
const utf8 = new TextEncoder();

/** canonical is the language a PHONE_LANG tag names, as package i18n reads it. */
export function canonical(tag) {
  const t = String(tag ?? "").trim().replaceAll("_", "-").toLowerCase();
  if (!t) return defaultLang;
  const [base, ...rest] = t.split("-");
  if (base === "zh") return rest.some((p) => ["hant", "tw", "hk", "mo"].includes(p)) ? "zh-Hant" : "zh-Hans";
  const l = languages.find((l) => l.id.toLowerCase() === base || l.id.toLowerCase() === t);
  return l ? l.id : "en";
}

// The platform level PHONE_PLATFORM says, as libphoneui's phoneui_platform
// reads it: a whole number from 1; a system that says none, or something
// else, is level 1.
function platformLevel(v) {
  const s = String(v ?? "");
  const n = /^\d+$/.test(s) ? Number(s) : 0;
  return n > 0 && n < 1000000 ? n : 1;
}

/** chain is where a message comes from: the language, its fallbacks, English. */
export function chain(lang) {
  const l = languages.find((l) => l.id === canonical(lang));
  const out = l ? [l.id, ...l.fallbacks] : [];
  if (out.at(-1) !== "en") out.push("en");
  return out;
}

/** format is how the log shows a value: text as it is, an error with its stack, data as JSON. */
export function format(v) {
  if (typeof v === "string") return v;
  if (v instanceof Error) return v.stack && !v.stack.startsWith(String(v)) ? `${v}\n${v.stack}` : String(v.stack ?? v);
  if (v !== null && typeof v === "object") {
    try {
      const j = JSON.stringify(v);
      if (j !== undefined) return j;
    } catch {
      // Not JSON (a cycle, a BigInt): shown as text below.
    }
  }
  try {
    return String(v);
  } catch {
    return "?";
  }
}

function toJSON(v) {
  const j = JSON.stringify(v);
  if (j === undefined) throw new TypeError("not representable as JSON");
  return j;
}

function text(v) {
  try {
    return String(v);
  } catch {
    return "?";
  }
}

// %d as Go prints an integer: truncated, -0 kept, no exponent.
function integer(x) {
  if (!Number.isFinite(x)) return "0";
  const t = Math.trunc(x);
  return Object.is(t, -0) ? "-0" : BigInt(t).toString();
}

// Other majors (22-developer-api.md §2.1): each a form (ui.ProtoForm) of
// renames from this runtime's names to the major's; a rule with t renames
// the type t to as and the fields of messages of that type, one without t
// the fields of every message.
const PROTO_BASE = "phone.ui/";
const OWN_MAJOR = Number(PROTO.slice(PROTO_BASE.length));

function readForms(json) {
  if (!json) return [];
  try {
    const forms = JSON.parse(json);
    return Array.isArray(forms) ? forms.filter((f) => Number.isInteger(f?.major) && f.major >= 0 && f.major !== OWN_MAJOR) : [];
  } catch {
    return [];
  }
}

function renamed(m, from, to) {
  if (Object.hasOwn(m, from)) {
    m[to] = m[from];
    delete m[from];
  }
}

function toMajor(f, m) {
  const t = m.t;
  for (const r of f.rules ?? []) {
    if (r.t && r.t !== t) continue;
    for (const [own, theirs] of Object.entries(r.fields ?? {})) renamed(m, own, theirs);
    if (r.t && r.as) m.t = r.as;
  }
  return m;
}

// fromMajor turns m back; false for a type the major does not have.
function fromMajor(f, m) {
  const t = m.t;
  const rules = f.rules ?? [];
  const theirs = (r) => r.as || r.t;
  if (!rules.some((r) => r.t && theirs(r) === t) && rules.some((r) => r.t === t && r.as)) return false;
  for (const r of rules) {
    if (r.t && theirs(r) !== t) continue;
    for (const [own, their] of Object.entries(r.fields ?? {})) renamed(m, their, own);
    if (r.t) m.t = r.t;
  }
  return true;
}

function callError(message, cap) {
  const e = new Error(message);
  if (cap !== undefined) e.cap = cap;
  return e;
}

// tooLong: whether line, with its newline, is longer than the Shell reads.
// A UTF-16 code unit is at most 3 bytes of UTF-8.
function tooLong(line) {
  return line.length >= MAX_LINE || (line.length * 3 >= MAX_LINE && utf8.encode(line).length >= MAX_LINE);
}

// sized is line; one the Shell would end the app for throws instead, named
// for what (the app's call).
function sized(what, line) {
  if (tooLong(line)) throw new RangeError(`${what}: ${MESSAGE_TOO_LONG}`);
  return line;
}

/**
 * createKario is one app process's module "kario". io:
 *   send(line, hs)    a message to the Shell (one line of JSON), with the files it
 *                     carries (handles, the app's KarioFiles' own); sendsFiles: whether
 *                     send can carry any
 *   catalog(lang)     the app's locale/<lang>.json as text, or undefined
 *   storage           load(): the store's text or undefined; save(text): writes it whole,
 *                     returning or resolving once it is on disk, throwing or rejecting on
 *                     failure (one save at a time); undefined when the app has no data directory
 *   db                the database (db.mjs's createDb) with the cache, or undefined without a
 *                     data directory
 *   log(line)         a line on the app's log
 *   fetch(req)        a request (net.mjs); connect(o) a WebSocket's connection
 *   adopt(h, o)       a keepalive WebSocket's connection on the socket the Shell
 *                     dialled (a reply's handle), or undefined: it connects as others do
 *   cookies           the cookie jar's load() and save(text), or undefined
 *   clock(ms)         the system clock's new offset (time.clock), before the app hears of it;
 *                     optional
 *   memFile()         a handle of a new memfd the app writes, with seal() and sealed()
 *                     (files.mjs), or undefined: memFile throws
 * env: appId, lang, platform, net and keepalive (PHONE_APP_ID, PHONE_LANG,
 * PHONE_PLATFORM, the "net" and "keepalive" permissions), forms: the other
 * majors spoken (PHONE_UI_TEST_FORMS, for tests).
 * It returns the module's exports and receive(line, files), what the
 * transport hands it from the Shell.
 */
export function createKario(io, env) {
  const appId = env.appId ?? "";
  const lang = canonical(env.lang);
  const platform = platformLevel(env.platform);
  const handlers = Object.create(null);
  const calls = new Map();
  let nextReq = 0;
  let stack = [];
  // images: the pictures put in a file, kept for a Shell that takes over
  // (resync), in the order put, as kario-jsrt keeps them (image.c): a
  // handle of the file of the runtime's own (the handle's dup), the
  // picture's id and page. shown: its page has been on the stack since the
  // put; req: the request putting it, until its answer; again: put again
  // for a new Shell; wait: in resync, the app's put the Shell before never
  // answered.
  let images = [];
  // closed: nothing can be sent any more; ended: the Shell ended the
  // connection, and only the state the runtime holds for the writes and
  // database operations under way still goes (the Shell reads what an
  // ending app sends).
  let closed = false;
  let ended = false;
  let store;
  let messages;

  const report = (what, e) => io.log(`kario-node: ${what}: ${format(e)}`);
  const held = replyFiles((line) => io.log(line));
  // With other majors, lines wait in unstarted until start names the major
  // (form: undefined for this runtime's own).
  const forms = readForms(env.forms);
  const majors = [...new Set([OWN_MAJOR, ...forms.map((f) => f.major)])].sort((a, b) => b - a);
  let form;
  let started = forms.length === 0;
  const unstarted = [];
  // hadStart: start has come, with or without other majors.
  let hadStart = false;

  function writeLine(line, hs = []) {
    if (closed) return false;
    try {
      io.send(line, hs);
      return true;
    } catch {
      closed = true;
      return false;
    }
  }

  // sendLine sends line (with the files of hs, only once started).
  function sendLine(line, last = false, hs = []) {
    if (closed || (ended && !last)) return false;
    if (!started) {
      unstarted.push(line);
      return true;
    }
    return writeLine(form ? JSON.stringify(toMajor(form, JSON.parse(line))) : line, hs);
  }

  // choose takes the major start names (none: a system that does not
  // negotiate, so hello's proto, the oldest) and sends what waited.
  function choose(proto) {
    const major = typeof proto === "string" && proto.startsWith(PROTO_BASE) ? Number(proto.slice(PROTO_BASE.length)) : majors.at(-1);
    form = forms.find((f) => f.major === major);
    started = true;
    for (const line of unstarted.splice(0)) sendLine(line);
  }

  function mirror(t, id, json) {
    if (t === "update") {
      for (const p of stack) if (p.id === id) p.json = json;
      return;
    }
    if (t === "reset") stack = [];
    if (stack.length && (t === "replace" || (t === "push" && stack.length >= MAX_STACK))) {
      stack[stack.length - 1] = { id, json };
      return;
    }
    stack.push({ id, json });
  }

  const holds = (id) => stack.some((p) => p.id === id);

  // letGo lets go of the kept pictures gone says.
  function letGo(gone) {
    images = images.filter((k) => {
      if (!gone(k)) return true;
      try {
        k.h.close();
      } catch {
        // Already gone: nothing to give back.
      }
      return false;
    });
  }

  // imageCall takes request req of image.put or image.drop (argsJSON: its
  // args) sent with hs: a picture in one file whose handle can be had again
  // (dup) is kept; any other put of its id, as a drop, lets go of the one
  // kept.
  function imageCall(cap, argsJSON, req, hs) {
    let args;
    try {
      args = JSON.parse(argsJSON ?? "null");
    } catch {
      return;
    }
    // Without an ID the Shell refuses it, and keeps what it had.
    if (args === null || typeof args !== "object" || typeof args.id !== "string") return;
    letGo((k) => k.id === args.id);
    // A MemFile not sealed could change after the put (image.c's writable).
    if (cap !== "image.put" || hs.length !== 1 || typeof hs[0].dup !== "function" || hs[0].sealed?.() === false) return;
    let size;
    let h;
    try {
      const st = hs[0].stat();
      // Larger, the Shell refuses it too (8 MB a picture at most).
      if (!st.regular || st.size > IMAGE_BYTES_MAX) return;
      size = st.size;
      h = hs[0].dup();
    } catch (e) {
      report(`image.put ${JSON.stringify(args.id)} not kept for a new Shell`, e);
      return;
    }
    while (images.length && (images.length >= IMAGES_MAX || images.reduce((n, k) => n + k.size, 0) + size > IMAGE_BYTES_MAX)) {
      const old = images[0];
      io.log(`kario-node: image.put: ${IMAGES_MAX} pictures of ${IMAGE_BYTES_MAX >> 10} KB kept for a new Shell at most; ${JSON.stringify(old.id)} is let go`);
      letGo((k) => k === old);
    }
    const screen = typeof args.screen === "string" ? args.screen : "";
    images.push({ id: args.id, screen, h, size, shown: screen !== "" && holds(screen), req, again: false, wait: undefined });
  }

  // imageAnswered takes the Shell's answer msg to request id: a picture it
  // refused is not kept.
  function imageAnswered(id, msg) {
    const k = images.find((k) => k.req !== 0 && k.req === id);
    if (!k) return;
    k.req = 0;
    if (msg.ok) return;
    if (k.again) io.log(`kario-node: image.put ${JSON.stringify(k.id)} again for a new Shell: ${typeof msg.err === "string" ? msg.err : "failed"}`);
    letGo((o) => o === k);
  }

  // imagesFollow lets go of the pictures put for a page that has left the
  // stack since it was on it, as the Shell does.
  function imagesFollow() {
    for (const k of images) if (k.screen !== "" && holds(k.screen)) k.shown = true;
    letGo((k) => k.screen !== "" && k.shown && !holds(k.screen));
  }

  // putAgain gives a new Shell the picture k, its answer to the app's put
  // the Shell before never answered (k.wait), if any.
  function putAgain(k) {
    const w = k.wait;
    k.wait = undefined;
    const id = ++nextReq;
    const args = JSON.stringify(k.screen ? { id: k.id, screen: k.screen } : { id: k.id });
    if (sendLine(`{"t":"req","req":${id},"cap":"image.put","args":${args},"fds":1}`, false, [k.h])) {
      k.req = id;
      k.again = true;
      if (w) calls.set(id, w);
      return;
    }
    io.log(`kario-node: image.put ${JSON.stringify(k.id)} again for a new Shell: connection lost`);
    w?.reject(callError("the shell restarted", w.cap));
    letGo((o) => o === k);
  }

  const page = (t) => (screen) => {
    if (screen === null || typeof screen !== "object" || Array.isArray(screen)) throw new TypeError(`${t}: the argument is a screen object`);
    if (typeof screen.id !== "string") throw new TypeError(`${t}: the screen needs an id`);
    const json = toJSON(screen);
    const line = sized(t, `{"t":"${t}","screen":${json}}`);
    mirror(t, screen.id, json);
    imagesFollow();
    sendLine(line);
  };

  function emit(name, args) {
    const fn = handlers[name];
    if (!fn) return undefined;
    try {
      return fn(...args);
    } catch (e) {
      report(`uncaught exception in on("${name}")`, e);
      return undefined;
    }
  }

  function catalog() {
    if (messages) return messages;
    messages = Object.create(null);
    for (const l of chain(lang).reverse()) {
      const raw = io.catalog(l);
      if (raw === undefined) continue;
      try {
        const obj = JSON.parse(raw);
        if (obj && typeof obj === "object") for (const [k, v] of Object.entries(obj)) if (typeof v === "string") messages[k] = v;
      } catch (e) {
        report(`locale/${l}.json`, e);
      }
    }
    return messages;
  }

  function tr(...a) {
    if (a.length === 0) return "";
    const [msg, ...args] = a;
    const m = text(msg);
    const f = catalog()[m] ?? m;
    let out = "";
    let next = 0;
    for (let i = 0; i < f.length; i++) {
      const c = f[i];
      if (c !== "%" || i + 1 >= f.length) {
        out += c;
        continue;
      }
      const verb = f[++i];
      if (verb === "%") {
        out += "%";
      } else if (verb !== "s" && verb !== "v" && verb !== "d") {
        out += "%" + verb;
      } else if (next >= args.length) {
        out += `%!${verb}(MISSING)`;
      } else {
        const a = args[next++];
        out += verb === "d" && typeof a === "number" ? integer(a) : text(a);
      }
    }
    return out;
  }

  function open() {
    if (store) return store;
    if (!io.storage) throw new Error("storage: the app has no data directory");
    store = Object.create(null);
    const raw = io.storage.load();
    if (raw !== undefined) {
      try {
        const obj = JSON.parse(raw);
        if (obj && typeof obj === "object") for (const [k, v] of Object.entries(obj)) if (typeof v === "string") store[k] = v;
      } catch (e) {
        report("storage", e);
      }
    }
    return store;
  }

  const database = io.db ?? noDb(limitOf(process.env), cacheLimitOf(process.env));
  const cache = database.cache((h) => held.adopt(h));

  // The store's writes, as kario-jsrt's writer thread does them (store.c):
  // one at a time, saves made meanwhile coalescing into the next, which
  // carries the newest content. Saves are numbered; a write carries the
  // newest save's number, waiting lists the flushes and the exit waiting
  // for a number, unsent is the state waiting to be sent (and the
  // database's operations it waits for).
  let next;
  let writing = false;
  let queued = 0;
  let done = 0;
  let ok = 0;
  let failure;
  const waiting = [];
  let unsent;

  const storageError = (e) => new Error(`storage: ${e?.message ?? e}`);

  async function pump() {
    writing = true;
    while (next !== undefined) {
      const text = next;
      const seq = queued;
      next = undefined;
      try {
        await io.storage.save(text);
        ok = seq;
      } catch (e) {
        failure = e;
        io.log(`kario-node: storage not saved: ${e?.message ?? e}`);
      }
      done = seq;
      while (waiting.length && waiting[0].seq <= done) {
        const w = waiting.shift();
        w.settle(ok >= w.seq);
      }
      sendUnsent();
    }
    writing = false;
  }

  function sendUnsent() {
    if (!unsent || done < unsent.seq || !database.done(unsent.ops)) return;
    sendLine(unsent.line, true);
    unsent = undefined;
  }
  database.listen(sendUnsent);

  // after calls settle(stored) once the saves made so far are written:
  // stored says whether what they carried is on disk.
  function after(settle) {
    const seq = queued;
    if (done >= seq) settle(ok >= seq);
    else waiting.push({ seq, settle });
  }

  // sendAfterWrites sends line once the saves made so far are written and
  // the database's operations queued so far are done; a later one replaces
  // a line still waiting.
  function sendAfterWrites(line) {
    unsent = { line, seq: queued, ops: database.queued() };
    sendUnsent();
  }

  function write(s) {
    const json = JSON.stringify(s);
    if (utf8.encode(json).length > MAX_STORAGE) throw new RangeError(`storage: over ${MAX_STORAGE >> 10} KB`);
    next = json;
    queued++;
    if (!writing) pump();
  }

  // put sets key to json (undefined removes it) and saves the store; over
  // its size the key keeps what it had.
  function put(key, json) {
    const s = open();
    const k = typeof key === "symbol" ? key : String(key);
    const had = Object.hasOwn(s, k);
    const old = s[k];
    if (json === undefined) delete s[k];
    else s[k] = json;
    try {
      write(s);
    } catch (e) {
      if (had) s[k] = old;
      else delete s[k];
      throw e;
    }
  }

  const storage = {
    get(key) {
      const v = open()[typeof key === "symbol" ? key : String(key)];
      return typeof v === "string" ? JSON.parse(v) : undefined;
    },
    set(key, value) {
      put(key, value === undefined ? undefined : toJSON(value));
    },
    remove(key) {
      put(key, undefined);
    },
    keys() {
      return Object.keys(open());
    },
    clear() {
      const old = open();
      store = Object.create(null);
      try {
        write(store);
      } catch (e) {
        store = old;
        throw e;
      }
    },
    flush() {
      return new Promise((resolve, reject) => after((stored) => (stored ? resolve() : reject(storageError(failure)))));
    },
  };

  // request sends a call (its args as JSON), with hs (the handles of the
  // files it sends).
  function request(cap, argsJSON, own, hs = []) {
    return new Promise((resolve, reject) => {
      if (hs.length && !io.sendsFiles) {
        reject(callError(FILES_WITHOUT_ADDON, cap));
        return;
      }
      const id = ++nextReq;
      if (hs.length && !started) {
        reject(callError(FILES_BEFORE_START, cap));
        return;
      }
      const fds = hs.length ? `,"fds":${hs.length}` : "";
      const line = `{"t":"req","req":${id},"cap":${JSON.stringify(cap)}${argsJSON === undefined ? "" : `,"args":${argsJSON}`}${fds}}`;
      if (tooLong(line)) {
        reject(callError(MESSAGE_TOO_LONG, cap));
        return;
      }
      if (!sendLine(line, false, hs)) {
        reject(callError("connection lost", cap));
        return;
      }
      calls.set(id, { cap, resolve, reject, own });
      if (!own && (cap === "image.put" || cap === "image.drop")) imageCall(cap, argsJSON, id, hs);
    });
  }

  function call(cap, args, opts) {
    if (typeof cap !== "string") throw new TypeError("call: the capability's name is a string");
    const argsJSON = args === undefined ? undefined : toJSON(args);
    const hs = held.sending(opts);
    // The socket comes only to the runtime's own call (net.mjs).
    if (cap === "net.keepalive") return Promise.reject(callError(KEEPALIVE_REFUSED, cap));
    return request(cap, argsJSON, false, hs);
  }

  // own is a call of the runtime's own: it resolves with the reply's data
  // and the handles of its files, which no JavaScript of the app sees.
  const own = (cap, args) => request(cap, args === undefined ? undefined : toJSON(args), true);

  function on(name, fn) {
    const n = text(name);
    if (!EVENTS.has(n)) throw new TypeError(`on: no event "${n}"`);
    if (typeof fn !== "function" && fn !== undefined && fn !== null) throw new TypeError("on: the handler is a function");
    if (typeof fn === "function") handlers[n] = fn;
    else delete handlers[n];
  }

  function cancelled(err) {
    return err !== null && typeof err === "object" && typeof err.message === "string" && err.message.endsWith("cancelled");
  }

  const prop = (msg, name, dflt) => (msg[name] === undefined || msg[name] === null ? dflt : msg[name]);

  function action(msg) {
    const e = {
      screen: prop(msg, "screen_id", ""),
      node: prop(msg, "node", ""),
      action: prop(msg, "action", ""),
      value: prop(msg, "value", ""),
      fields: prop(msg, "fields", {}),
    };
    // A focused canvas's keys and a live input's edits have handlers of
    // their own; without one they are actions like any other.
    if (msg.action === "key" && handlers.key) emit("key", [e.value, e]);
    else if (msg.action === "changed" && handlers.input) emit("input", [e]);
    else emit("action", [e]);
  }

  // stateLine asks the app for its state (on "save"): the state message to
  // send, or undefined without one.
  function stateLine() {
    const saved = emit("save", []);
    if (saved === undefined) return undefined;
    let json;
    try {
      json = toJSON(saved);
    } catch (e) {
      report(`on("save") returned what JSON cannot hold`, e);
    }
    const n = json === undefined ? 0 : utf8.encode(json).length;
    if (n > MAX_SAVED_STATE) io.log(`kario-node: saved state not sent: ${n} bytes (at most ${MAX_SAVED_STATE})`);
    else if (json !== undefined) return `{"t":"state","data":${json}}`;
    return undefined;
  }

  // afterTurn runs f once the handlers' microtasks are done (the next
  // turn); turned settles once the last f ran, which end waits for.
  let turned = Promise.resolve();
  function afterTurn(f) {
    turned = new Promise((resolve) =>
      setImmediate(() => {
        try {
          f();
        } finally {
          resolve();
        }
      }),
    );
  }

  // The Shell may end the app as soon as it has the state: what the
  // handlers stored, their microtasks included, is on disk first.
  function lifecycle(msg) {
    if (msg.state === "background") {
      const line = stateLine();
      emit("background", []);
      if (line !== undefined) afterTurn(() => sendAfterWrites(line));
    } else if (msg.state === "foreground") {
      emit("foreground", []);
    }
  }

  function result(msg, hs) {
    const id = Number(msg.req);
    imageAnswered(id, msg);
    const c = calls.get(id);
    if (!c) {
      held.closeAll(hs);
      return;
    }
    calls.delete(id);
    if (!msg.ok) {
      held.closeAll(hs);
      c.reject(callError(typeof msg.err === "string" ? msg.err : "failed", c.cap));
      return;
    }
    let why;
    if (Number(msg.fds) > hs.length) {
      held.closeAll(hs);
      why = "files from replies reach Node.js through kario-native.node, which kario builds with a C compiler; it is not there (kario run -engine jsrt runs the app on kario-jsrt instead)";
    } else if (c.own) {
      c.resolve({ data: msg.data, hs });
      return;
    } else if (hs.length) {
      why = held.attach(c.cap, msg.data, hs);
    }
    if (why) c.reject(callError(why, c.cap));
    else c.resolve(msg.data);
  }

  // resync answers a Shell that took over the connection: calls the
  // previous one never answered fail, and the pages it held are sent again,
  // then the pictures kept (a put it never answered goes again instead of
  // failing). One before start (the previous Shell went after it read
  // hello) gets hello again, which the new Shell answers with start; the
  // handler waits for start.
  function resync() {
    const pending = [...calls];
    calls.clear();
    for (const [id, c] of pending) {
      const k = images.find((k) => k.req === id);
      if (k) k.wait = c;
      else c.reject(callError("the shell restarted", c.cap));
    }
    if (!hadStart) writeLine(JSON.stringify(hello));
    stack.forEach((p, i) => sendLine(`{"t":"${i ? "push" : "reset"}","screen":${p.json}}`));
    for (const k of [...images]) putAgain(k);
    if (hadStart) emit("resync", []);
  }

  function popped(msg) {
    const id = typeof msg.screen_id === "string" ? msg.screen_id : undefined;
    if (id !== undefined && stack.length > 1 && stack.at(-1).id === id) {
      stack.pop();
      imagesFollow();
    }
    emit("popped", [id ?? ""]);
  }

  // receive takes a line from the Shell and the files (io's handles) that
  // came with it, the runtime's from then on.
  function receive(line, hs = []) {
    let msg;
    try {
      msg = JSON.parse(line);
    } catch (e) {
      held.closeAll(hs);
      report("a message from the shell", e);
      return;
    }
    if (msg === null || typeof msg !== "object" || typeof msg.t !== "string") {
      held.closeAll(hs);
      return;
    }
    if (!started && msg.t === "start") choose(msg.proto);
    if (form && !fromMajor(form, msg)) {
      held.closeAll(hs);
      report("a message from the shell", `${PROTO_BASE}${form.major} has no ${msg.t}`);
      return;
    }
    if (msg.t !== "res") held.closeAll(hs);
    switch (msg.t) {
      case "ping":
        sendLine(JSON.stringify({ t: "pong", value: typeof msg.value === "string" ? msg.value : "" }));
        break;
      case "start":
        hadStart = true;
        if (msg.net !== undefined) net.netStart(msg.net);
        emit("start", [prop(msg, "value", ""), msg.data]);
        break;
      case "action":
        action(msg);
        break;
      case "lifecycle":
        lifecycle(msg);
        break;
      case "res":
        result(msg, hs);
        break;
      case "popped":
        popped(msg);
        break;
      case "event":
        // Node's Date follows TZ once it is assigned.
        if (prop(msg, "event", "") === "time.zone" && prop(msg, "value", "")) process.env.TZ = prop(msg, "value", "");
        if (prop(msg, "event", "") === "keepalive") net.keepaliveEvent(prop(msg, "value", ""));
        if (prop(msg, "event", "") === "net.state") net.netStateEvent(prop(msg, "value", ""));
        if (prop(msg, "event", "") === "time.clock") io.clock?.(prop(msg, "value", ""));
        emit("event", [prop(msg, "event", ""), prop(msg, "value", ""), prop(msg, "text", "")]);
        // About to be stopped: the app stores what it holds (its
        // microtasks too), then hands over its state as it is now.
        if (prop(msg, "event", "") === "stopping") {
          afterTurn(() => {
            const line = stateLine();
            if (line !== undefined) sendAfterWrites(line);
          });
        }
        break;
      case "notif_action":
        emit("notif", [{ id: prop(msg, "value", ""), action: prop(msg, "action", ""), text: prop(msg, "text", "") }]);
        break;
      case "resync":
        resync();
        break;
    }
  }

  // fetch and WebSocket: kario-jsrt's rules, the network itself io's.
  const net = createNet(io, env, own);

  const hello = { t: "hello", app: appId, proto: forms.length ? PROTO_BASE + majors.at(-1) : PROTO };
  if (forms.length) hello.protos = majors.map((m) => PROTO_BASE + m);
  writeLine(JSON.stringify(hello));

  return {
    exports: {
      appId,
      lang,
      platform,
      reset: page("reset"),
      push: page("push"),
      replace: page("replace"),
      update: page("update"),
      pop: () => {
        sendLine('{"t":"pop"}');
      },
      toast: (t) => {
        sendLine(sized("toast", JSON.stringify({ t: "toast", text: text(t) })));
      },
      notify: (n) => {
        if (n === null || typeof n !== "object") throw new TypeError("notify: the argument is a notification object");
        sendLine(sized("notify", `{"t":"notify","notif":${toJSON(n)}}`));
      },
      withdrawCall: (id) => {
        if (typeof id !== "string") throw new TypeError("withdrawCall: the argument is the call notification's id");
        sendLine(sized("withdraw_call", JSON.stringify({ t: "withdraw_call", value: id })));
      },
      call,
      on,
      tr,
      storage,
      db: database.api,
      cache,
      cancelled,
      memFile: () => {
        if (!io.memFile) throw new Error(MEMFILE_WITHOUT_ADDON);
        return held.adopt(io.memFile(), true);
      },
      fetch: net.fetch,
      WebSocket: net.WebSocket,
      Blob: net.Blob,
      File: net.File,
      FormData: net.FormData,
      Headers: net.Headers,
      Request: net.Request,
      Response: net.Response,
    },
    receive,
    close() {
      closed = true;
      letGo(() => true);
    },
    // end: the Shell ended the connection; the app's messages from now on
    // are dropped, the state the messages before asked for still goes. It
    // resolves once that state is sent, what was stored is written (or
    // failed to be) and the database's operations queued are done.
    end() {
      ended = true;
      letGo(() => true);
      return turned.then(() => Promise.all([new Promise((resolve) => after(() => resolve())), database.settled()]));
    },
    // settled: the database's operations queued so far are done.
    settled: () => database.settled(),
  };
}
