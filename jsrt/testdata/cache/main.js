// What cache_test.go drives: kario.cache, its answers as toasts.
import * as kario from "kario";

const { cache } = kario;
const say = (t) => kario.toast(t);
const why = (e) => `${e.name} ${e.message}`;
const KB = 1024;

// bytes is n bytes of a pattern that tells seed from seed.
function bytes(n, seed = 1) {
  const b = new Uint8Array(n);
  for (let i = 0; i < n; i++) b[i] = (i * 31 + seed) & 0xff;
  return b;
}

const same = (a, b) => a.byteLength === b.byteLength && a.every((v, i) => v === b[i]);

// read is the entry's bytes, its file closed after.
async function read(key) {
  const f = await cache.get(key);
  if (!f) return undefined;
  try {
    return f.readAll();
  } finally {
    f.close();
  }
}

// streamOf is a stream of the chunks, given one a pull.
function streamOf(chunks) {
  let i = 0;
  return new ReadableStream({
    pull(c) {
      if (i < chunks.length) c.enqueue(chunks[i++]);
      else c.close();
    },
  });
}

const keys = async (prefix) => (await cache.list(prefix)).map((e) => `${e.key}:${e.size}`).join(",");

kario.on("start", () => kario.reset({ id: "main", title: "cache", body: [] }));

const actions = {
  setup() {
    say("ready");
  },
  // roundtrip: each kind of data a put takes comes back as it went in.
  async roundtrip() {
    const out = [];
    const check = async (key, data, want) => {
      const e = await cache.put(key, data);
      const got = await read(key);
      out.push(`${key} ${e.key === key && e.size === want.byteLength && typeof e.time === "number" && got && same(got, want) ? "ok" : "BAD"}`);
    };
    const b = bytes(5000);
    await check("bytes", b, b);
    await check("buffer", b.buffer, b);
    await check("view", new DataView(b.buffer, 10, 100), b.subarray(10, 110));
    await check("empty", new Uint8Array(0), new Uint8Array(0));
    await check("blob", new kario.Blob([b.subarray(0, 10), b.subarray(10)]), b);
    const big = bytes(600 * KB, 7);
    await check("stream", streamOf([big.subarray(0, 100 * KB), big.subarray(100 * KB, 400 * KB), new Uint8Array(0), big.subarray(400 * KB)]), big);
    await check("response", new kario.Response(b), b);
    await check("nobody", new kario.Response(null), new Uint8Array(0));
    out.push(`missing ${(await cache.get("none")) === undefined}`);
    // A file got before the entry is replaced or deleted reads what it was.
    const old = await cache.get("bytes");
    await cache.put("bytes", bytes(10, 2));
    const now = await read("bytes");
    out.push(`replaced ${same(old.readAll(), b) && same(now, bytes(10, 2))}`);
    out.push(`deleted ${await cache.delete("bytes")} ${await cache.delete("bytes")} ${(await cache.get("bytes")) === undefined}`);
    out.push(`kept ${same(old.readAll(), b)}`);
    old.close();
    await cache.put("p/1", bytes(1));
    await cache.put("p/2", bytes(2));
    await cache.put("q/1", bytes(3));
    (await cache.get("p/1")).close();
    out.push(`list ${await keys("p/")}`);
    const all = await cache.list();
    const sum = all.reduce((n, e) => n + e.size, 0);
    out.push(`size ${(await cache.size()) === sum} ${all.length}`);
    say(out.join("; "));
  },
  // errors: what a put, a get, a delete and a list refuse.
  async errors() {
    const out = [];
    const t = async (name, fn) => {
      try {
        await fn();
        out.push(`${name}: ok`);
      } catch (e) {
        out.push(`${name}: ${why(e)}`);
      }
    };
    await t("key", () => cache.put(1, bytes(1)));
    await t("empty", () => cache.get(""));
    await t("long", () => cache.delete("k".repeat(1025)));
    await t("nul", () => cache.put("a\0b", bytes(1)));
    await t("data", () => cache.put("k", "text"));
    await t("prefix", () => cache.list(3));
    await t("over", () => cache.put("k", new Uint8Array(cache.limit + 1)));
    await t("chunk", () => cache.put("k", streamOf(["text"])));
    await t(
      "failed",
      () =>
        cache.put(
          "k",
          new ReadableStream({
            pull(c) {
              c.error(new TypeError("the network went"));
            },
          }),
        ),
    );
    const r = new kario.Response(bytes(4));
    await r.body.getReader().read();
    await t("used", () => cache.put("k", r));
    out.push(`left ${(await cache.get("k")) === undefined}`);
    say(out.join("; "));
  },
  // fill puts entries of n KB under the keys given, in turn.
  async fill(v) {
    const [n, ...ks] = v.split(" ");
    for (const k of ks) await cache.put(k, bytes(Number(n) * KB, k.charCodeAt(0)));
    say(`filled; ${await keys()}`);
  },
  async touch(k) {
    say(`touched ${k} ${(await read(k)) !== undefined}`);
  },
  async list() {
    say(`list ${await keys()}; size ${await cache.size()}`);
  },
  // check: each entry's bytes are those fill put.
  async check() {
    const bad = [];
    for (const e of await cache.list()) {
      const got = await read(e.key);
      if (!got || !same(got, bytes(e.size, e.key.charCodeAt(0)))) bad.push(e.key);
    }
    say(`check ${bad.join(",") || "ok"}`);
  },
  // overflow: a stream larger than the limit fails and leaves nothing.
  async overflow() {
    const n = cache.limit / (16 * KB) + 2;
    const chunks = [];
    for (let i = 0; i < n; i++) chunks.push(bytes(16 * KB, 9));
    try {
      await cache.put("huge", streamOf(chunks));
      say("overflow put");
    } catch (e) {
      say(`overflow ${why(e)}; ${(await cache.get("huge")) === undefined}`);
    }
  },
  // queue: the put's promise resolves later (the loop goes on).
  queue(v) {
    const t0 = Date.now();
    cache.put(v, bytes(64 * KB, v.charCodeAt(0))).then(() => say(`put ${v} after ${Date.now() - t0}`));
    say(`queued ${v}`);
  },
  // timer: a timer due while the put is under way fires on time.
  timer(v) {
    const due = Date.now() + 200;
    setTimeout(() => say("late " + Math.max(0, Date.now() - due)), 200);
    cache.put(v, bytes(KB));
  },
  // busy keeps the app's thread v ms from its loop, saying nothing.
  busy(v) {
    const end = Date.now() + Number(v);
    while (Date.now() < end);
  },
  // stall: a streamed put of a first part (written while the stream waits
  // for the rest, which never comes).
  stall(v) {
    let pulls = 0;
    cache.put(
      v,
      new ReadableStream({
        pull(c) {
          if (++pulls === 1) {
            c.enqueue(bytes(300 * KB));
            return undefined;
          }
          say(`stalled ${v}`);
          return new Promise(() => {});
        },
      }),
    );
  },
  // series puts entries of 8 KB under s<n>, n from v on, one after another.
  async series(v) {
    for (let n = Number(v); ; n++) {
      await cache.put(`s${n}`, bytes(8 * KB, "s".charCodeAt(0)));
      say(`put ${n}`);
    }
  },
  // files: a get past the files open at once fails as a reply's would.
  async files() {
    await cache.put("f", bytes(1));
    const open = [];
    let err = "";
    try {
      for (let i = 0; i < 70; i++) open.push(await cache.get("f"));
    } catch (e) {
      err = why(e);
    }
    for (const f of open) f.close();
    say(`files ${open.length}; ${err}; after ${(await read("f")) !== undefined}`);
  },
  // send: a cached picture goes with image.put; the app's file reads on
  // where it was and stays open.
  async send() {
    await cache.put("pic", bytes(3000, 5));
    const f = await cache.get("pic");
    const head = f.read(10);
    const r = await kario.call("image.put", { id: "pic" }, { files: [f] });
    say(`sent ${r.id} ${r.w}x${r.h}; open ${!f.closed}; read on ${same(head, bytes(10, 5)) && same(f.read(10), bytes(20, 5).subarray(10))}`);
    f.close();
  },
  // sendbad: what a call's options refuse, before anything goes; no files
  // send none.
  async sendbad() {
    const out = [];
    const t = (name, fn) => {
      try {
        fn();
        out.push(`${name}: ok`);
      } catch (e) {
        out.push(`${name}: ${why(e)}`);
      }
    };
    await cache.put("pic", bytes(10));
    const f = await cache.get("pic");
    t("options", () => kario.call("image.put", { id: "x" }, 3));
    t("array", () => kario.call("image.put", { id: "x" }, { files: f }));
    t("object", () => kario.call("image.put", { id: "x" }, { files: [{}] }));
    t("nine", () => kario.call("image.put", { id: "x" }, { files: Array(9).fill(f) }));
    t("keepalive", () => kario.call("net.keepalive", undefined, { files: [3] }));
    t("getter", () =>
      kario.call("image.put", { id: "x" }, {
        get files() {
          f.close();
          return [f];
        },
      }),
    );
    const r = await kario.call("image.drop", { id: "x" }, { files: [] });
    say(`${out.join("; ")}; none ${r.dropped}`);
  },
  // sendlimit: a file sent counts as one open while the app holds it, and
  // the send takes no more.
  async sendlimit() {
    await cache.put("f", bytes(1));
    const open = [];
    for (let i = 0; i < 64; i++) open.push(await cache.get("f"));
    const r = await kario.call("image.put", { id: "f" }, { files: [open[0]] });
    let err = "";
    try {
      open.push(await cache.get("f"));
    } catch (e) {
      err = why(e);
    }
    open.shift().close();
    open.push(await cache.get("f"));
    for (const f of open) f.close();
    say(`limit ${open.length}; sent ${r.id}; ${err}`);
  },
  async nodata() {
    try {
      await cache.put("k", bytes(1));
      say("nodata put");
    } catch (e) {
      say(`nodata ${why(e)}; limit ${cache.limit}`);
    }
  },
};

kario.on("action", (e) => {
  const fn = actions[e.action];
  if (fn)
    Promise.resolve(fn(e.value ?? "")).catch((err) => {
      say(`${e.action} failed: ${why(err)}`);
    });
});

kario.on("save", () => ({ last: "saved" }));
