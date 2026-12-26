// kario.cache (22-developer-api.md §9.2): the app's file cache, entries of
// bytes under string keys in its data directory, at most limit bytes of
// them (a put past it drops the entries used longest ago). One file for
// both engines: kario-jsrt compiles it the first time an app uses
// kario.cache (jsrt/src/cache.c), Node.js at start (db.mjs). A script
// whose value is a function of the runtime's core and the app's limit in
// bytes. core(op, a, b, c) queues an operation on kario.db's thread and
// returns a promise of its outcome: put(key, bytes, time) and
// commit(part, key, time) (the entry), begin() (a part's id), write(part,
// bytes), abort(part), get(key) (a KarioFile, or undefined), delete(key)
// (whether there was one), list(prefix) (the entries, the one used last
// first), size() (bytes); one that fails is rejected with { message, over }
// (over: the entry would be larger than the limit). Operations run one at
// a time in the order they came, among the database's.
(function (core, limit) {
  "use strict";

  const MB = 1 << 20;
  const KEY_MAX = 1024;
  // A stream's bytes go to the thread in parts of at least this much (its
  // last one aside), each once the one before is written.
  const PART = 256 << 10;
  const shown = (n) => (n % MB === 0 ? `${n / MB} MB` : `${Math.round(n / 1024)} KB`);
  const over = () => new RangeError(`cache: an entry over the app's ${shown(limit)} (cache.limit)`);

  function failure(e) {
    if (e instanceof Error) return e;
    if (e?.over) return over();
    return new Error(`cache: ${e?.message ?? e}`);
  }

  function call(op, a, b, c) {
    let p;
    try {
      p = core(op, a, b, c);
    } catch (e) {
      return Promise.reject(failure(e));
    }
    return p.then(undefined, (e) => {
      throw failure(e);
    });
  }

  // attempt is fn's promise, its throw a rejection: every method is asynchronous.
  function attempt(fn) {
    try {
      return fn();
    } catch (e) {
      return Promise.reject(e);
    }
  }

  function key(k) {
    if (typeof k !== "string" || k.length === 0 || k.length > KEY_MAX || k.includes("\0"))
      throw new TypeError(`cache: a key is a string of 1 to ${KEY_MAX} characters, without NUL`);
    return k;
  }

  const bytesOf = (v) =>
    v instanceof Uint8Array
      ? v
      : v instanceof ArrayBuffer
        ? new Uint8Array(v)
        : ArrayBuffer.isView(v)
          ? new Uint8Array(v.buffer, v.byteOffset, v.byteLength)
          : undefined;
  const object = (v) => v !== null && typeof v === "object";
  const isResponse = (v) => object(v) && typeof v.arrayBuffer === "function" && "body" in v && "status" in v;
  const isBlob = (v) => object(v) && typeof v.arrayBuffer === "function" && typeof v.size === "number" && !("body" in v);

  function joined(chunks, n) {
    if (chunks.length === 1) return chunks[0];
    const all = new Uint8Array(n);
    let at = 0;
    for (const c of chunks) {
      all.set(c, at);
      at += c.byteLength;
    }
    return all;
  }

  // streamed writes what reader reads into a part, which becomes the
  // entry once the stream ends; read no faster than the disk takes it.
  // When the stream fails, or the part cannot be written, the part goes.
  async function streamed(k, reader) {
    const part = await call("begin");
    let total = 0;
    try {
      let chunks = [];
      let n = 0;
      const flush = async () => {
        if (!n) return;
        const b = joined(chunks, n);
        chunks = [];
        n = 0;
        await call("write", part, b);
      };
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        const b = bytesOf(value);
        if (!b) throw new TypeError("cache: put: a stream's chunks are bytes (Uint8Array)");
        total += b.byteLength;
        if (total > limit) throw over();
        if (!b.byteLength) continue;
        chunks.push(b);
        n += b.byteLength;
        if (n >= PART) await flush();
      }
      await flush();
    } catch (e) {
      call("abort", part).catch(() => {});
      if (typeof reader.cancel === "function") reader.cancel(e).catch(() => {});
      throw e;
    }
    return call("commit", part, k, Date.now());
  }

  function put(k, data) {
    return attempt(() => {
      key(k);
      const b = bytesOf(data);
      if (b) {
        if (b.byteLength > limit) throw over();
        return call("put", k, b, Date.now());
      }
      if (isBlob(data)) {
        if (data.size > limit) throw over();
        return data.arrayBuffer().then((ab) => call("put", k, new Uint8Array(ab), Date.now()));
      }
      let stream = data;
      if (isResponse(data)) {
        if (data.bodyUsed) throw new TypeError("cache: put: the response's body is read already");
        stream = data.body;
        if (stream === null) return call("put", k, new Uint8Array(0), Date.now());
      }
      if (object(stream) && typeof stream.getReader === "function") return streamed(k, stream.getReader());
      throw new TypeError("cache: put takes bytes (a Uint8Array, an ArrayBuffer or a view), a Blob, a ReadableStream of bytes or a Response");
    });
  }

  return Object.freeze({
    put,
    get: (k) => attempt(() => call("get", key(k))),
    delete: (k) => attempt(() => call("delete", key(k))),
    list(prefix = "") {
      return attempt(() => {
        if (typeof prefix !== "string" || prefix.includes("\0")) throw new TypeError("cache: list takes a prefix of keys (a string, without NUL)");
        return call("list", prefix);
      });
    },
    size: () => call("size"),
    limit,
  });
});
