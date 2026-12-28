// kario.db under Node.js (kario run, kario test): db.js, the file
// kario-jsrt runs, over a core of node:sqlite on a worker thread
// (dbworker.mjs), as kario-jsrt works on the database on a thread of its
// own (jsrt/src/db.c); and kario.cache, cache.js over the same thread's
// cachecore.mjs, as kario-jsrt's cache works on the database's thread
// (jsrt/src/cache.c).
import fs from "node:fs";
import { fileURLToPath } from "node:url";
import vm from "node:vm";
import { Worker } from "node:worker_threads";

const script = (name) => {
  const u = new URL(name, import.meta.url);
  return vm.runInThisContext(fs.readFileSync(u, "utf8"), { filename: fileURLToPath(u) });
};
const factory = script("./db.js");
const cacheFactory = script("./cache.js");

export const DB_FILE = "kario-db.sqlite";
export const CACHE_DIR = "kario-cache";
const DB_LIMIT = 256 << 20;
const CACHE_LIMIT = 256 << 20;

const kbOf = (v, otherwise) => {
  const kb = Number.parseInt(v ?? "", 10);
  return kb > 0 ? kb * 1024 : otherwise;
};

/** limitOf is the app's limit in bytes (KARIO_JSRT_DB_LIMIT_KB, else 256 MB). */
export const limitOf = (env) => kbOf(env.KARIO_JSRT_DB_LIMIT_KB, DB_LIMIT);

/** cacheLimitOf is the cache's (KARIO_JSRT_CACHE_LIMIT_KB, else 256 MB). */
export const cacheLimitOf = (env) => kbOf(env.KARIO_JSRT_CACHE_LIMIT_KB, CACHE_LIMIT);

// fdFile is a cache entry's file, as a KarioFile reads it (files.mjs) and
// a call sends it (fd).
const fdFile = (n) => ({
  fd: n,
  stat: () => {
    const st = fs.fstatSync(n);
    return { size: st.size, regular: st.isFile() };
  },
  read: (buf, position) => fs.readSync(n, buf, 0, buf.byteLength, position),
  close: () => fs.closeSync(n),
  dup: () => fdFile(fs.openSync(`/proc/self/fd/${n}`, "r")),
});

/**
 * createDb is the database at file (the thread starts with the first
 * operation): api is the module's db; queued() the operations queued so
 * far, done(seq) whether the first seq are done, settled() a promise that
 * those queued so far are, busy() whether any is not; listen(fn) calls fn
 * after each one. close() (kario test, whose launches share the process)
 * closes the database once those queued are done, and refuses more.
 * cache ({ dir, limit }) is kario.cache's directory and limit: the
 * thread works on it too, and cache(adopt) is the module's cache, adopt
 * making a KarioFile of the file a get opened.
 */
export function createDb(file, limit, cache) {
  let worker;
  let queued = 0;
  let finished = 0;
  const pending = new Map();
  const waits = [];
  let listener;
  let closed = false;

  // The thread takes none of the process's options: kario test's --import
  // of test.mjs would run there too.
  function start() {
    worker = new Worker(new URL("./dbworker.mjs", import.meta.url), { workerData: { file, limit, cache }, execArgv: [] });
    worker.unref();
    worker.on("message", ({ seq, ok, value, error }) => {
      const p = pending.get(seq);
      pending.delete(seq);
      if (!pending.size) worker.unref();
      finished = seq;
      if (p.op === "cache.get" && ok && value) {
        // A get's file is opened here: an operation queued after the get
        // that drops the entry (a delete, a put's eviction) may come first
        // on the thread, and the get then finds none.
        try {
          value = p.adopt(fdFile(fs.openSync(value.file, "r")));
        } catch (e) {
          if (e?.code === "ENOENT") value = undefined;
          else {
            ok = false;
            error = e?.code ? { message: `not read: ${e.message}` } : e;
          }
        }
      } else if (!p.op.startsWith("cache.")) {
        // Rows cross the thread as plain objects; the engine's have no prototype.
        if (Array.isArray(value)) value = value.map(bare);
        else if (value && typeof value === "object" && p.op === "get") value = bare(value);
      }
      if (ok) p.resolve(value);
      else p.reject(error);
      while (waits.length && waits[0].seq <= finished) waits.shift().resolve();
      listener?.();
    });
    worker.on("error", (e) => {
      for (const p of pending.values()) p.reject({ message: e?.message ?? String(e) });
      pending.clear();
      finished = queued;
      while (waits.length) waits.shift().resolve();
      worker = undefined;
    });
  }

  function queue(op, a, b, c, adopt) {
    if (!worker) start();
    const seq = ++queued;
    if (!pending.size) worker.ref();
    return new Promise((resolve, reject) => {
      pending.set(seq, { op, resolve, reject, adopt });
      worker.postMessage({ seq, op, a, b, c });
    });
  }

  const core = (op, a, b) => (closed ? Promise.reject({ message: "the app has ended" }) : queue(op, a, b));

  const settled = () => {
    const seq = queued;
    return finished >= seq ? Promise.resolve() : new Promise((resolve) => waits.push({ seq, resolve }));
  };

  return {
    api: factory(core, limit),
    cache: (adopt) =>
      cacheFactory(
        // A view goes as its own bytes, not with the whole of its buffer.
        (op, a, b, c) =>
          closed
            ? Promise.reject({ message: "the app has ended" })
            : queue(`cache.${op}`, a, b instanceof Uint8Array && b.byteLength !== b.buffer.byteLength ? b.slice() : b, c, adopt),
        cache.limit,
      ),
    queued: () => queued,
    done: (seq) => finished >= seq,
    settled,
    busy: () => pending.size > 0,
    listen(fn) {
      listener = fn;
    },
    close() {
      if (closed) return;
      closed = true;
      if (worker)
        queue("close")
          .catch(() => {})
          .then(() => worker?.terminate());
    },
  };
}

function bare(row) {
  const o = Object.create(null);
  for (const k of Object.keys(row)) o[k] = row[k];
  return o;
}

// noDb is createDb's for an app without a data directory: each call of
// its db and its cache says so, as on kario-jsrt.
export function noDb(limit, cacheLimit) {
  const none = () => {
    throw new Error("db: the app has no data directory");
  };
  const noCache = () => {
    throw new Error("cache: the app has no data directory");
  };
  return {
    api: Object.freeze({ exec: none, run: none, all: none, get: none, prepare: none, transaction: none, size: none, limit }),
    cache: () => Object.freeze({ put: noCache, get: noCache, delete: noCache, list: noCache, size: noCache, limit: cacheLimit }),
    queued: () => 0,
    done: () => true,
    settled: () => Promise.resolve(),
    listen() {},
  };
}
