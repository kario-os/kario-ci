// kario.db (22-developer-api.md §9.2): the app's SQLite database, one file
// in its data directory that a thread of the runtime's own works on, so the
// app's loop never waits for the disk. One file for both engines:
// kario-jsrt compiles it the first time an app uses kario.db
// (jsrt/src/db.c), Node.js at start (db.mjs). A script whose value is a
// function of the runtime's core and the app's limit in bytes. core(op, a,
// b) queues an operation and returns a promise of its outcome: exec(sql),
// prepare(sql) (a statement's id), run, all or get(sql or an id, params),
// finalize(id), begin(), commit() (rolling back when it fails), rollback(),
// size() (bytes); one that fails is rejected with { message, errcode,
// full } (SQLite's message and extended result code, full when the limit
// was reached). Operations run one at a time in the order they came.
(function (core, limit) {
  "use strict";

  const MB = 1 << 20;
  const INT64_MIN = -(2n ** 63n);
  const INT64_MAX = 2n ** 63n - 1n;
  const SQLITE_AUTH = 23;
  const shown = (n) => (n % MB === 0 ? `${n / MB} MB` : `${Math.round(n / 1024)} KB`);

  function failure(e) {
    if (e instanceof Error) return e;
    let err;
    if (e?.full) err = new RangeError(`db: over the app's ${shown(limit)} (db.limit)`);
    else if (e?.errcode === SQLITE_AUTH)
      err = new Error(`db: ${e.message}: an app's database keeps its file, journal and limit (no ATTACH, no PRAGMA that changes them)`);
    else err = new Error(`db: ${e?.message ?? e}`);
    if (e?.errcode !== undefined) err.errcode = e.errcode;
    return err;
  }

  function call(op, a, b) {
    let p;
    try {
      p = core(op, a, b);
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

  const what = (v) =>
    v === undefined ? "undefined" : typeof v === "function" ? "a function" : typeof v === "symbol" ? "a symbol" : Array.isArray(v) ? "an array" : "an object";

  function params(list) {
    return list.map((v, i) => {
      switch (typeof v) {
        case "string":
        case "number":
          return v;
        case "boolean":
          return v ? 1 : 0;
        case "bigint":
          if (v < INT64_MIN || v > INT64_MAX) throw new RangeError(`db: parameter ${i + 1} is beyond SQLite's 64-bit integers`);
          return v;
      }
      if (v === null) return null;
      if (v instanceof ArrayBuffer) return new Uint8Array(v);
      if (ArrayBuffer.isView(v)) return new Uint8Array(v.buffer, v.byteOffset, v.byteLength);
      throw new TypeError(`db: parameter ${i + 1} is ${what(v)}; SQLite takes null, a number, a bigint, a string, a boolean or bytes`);
    });
  }

  // ---- prepared statements ----

  // A statement's id and whether it was finalized; one the app drops is
  // finalized once the garbage collector gets to it.
  const ids = new WeakMap();
  const dropped =
    typeof FinalizationRegistry === "function"
      ? new FinalizationRegistry((id) => {
          call("finalize", id).catch(() => {});
        })
      : undefined;

  function target(x, name) {
    if (typeof x === "string") return x;
    const s = ids.get(x);
    if (!s) throw new TypeError(`db: ${name} takes SQL text or a statement from prepare`);
    if (s.done) throw new TypeError(`db: ${name}: the statement is finalized`);
    return s.id;
  }

  class Statement {
    constructor(id, sql) {
      ids.set(this, { id, done: false });
      this.sql = sql;
      dropped?.register(this, id, this);
      Object.freeze(this);
    }
    run(...p) {
      return db.run(this, ...p);
    }
    all(...p) {
      return db.all(this, ...p);
    }
    get(...p) {
      return db.get(this, ...p);
    }
    // finalize does not wait for a transaction under way (one the statement
    // takes no part in); a call already waiting with it then fails.
    finalize() {
      const s = ids.get(this);
      if (!s || s.done) return Promise.resolve();
      s.done = true;
      dropped?.unregister(this);
      return call("finalize", s.id).then(() => undefined);
    }
  }

  // ---- calls and transactions ----

  // While a transaction is under way, the calls not made on it (other
  // handlers', a statement's run) wait until it ends, in the order they
  // came: held. open is the transaction under way.
  const held = [];
  let open;

  function gate(start) {
    if (!open && !held.length) return start();
    return new Promise((resolve, reject) => {
      held.push(() => {
        try {
          start().then(resolve, reject);
        } catch (e) {
          reject(e);
        }
      });
    });
  }

  function release() {
    while (!open && held.length) held.shift()();
  }

  // queries are the calls of the database (state undefined: they wait for
  // a transaction under way) or of a transaction (its state: they go in it,
  // and fail once it is over).
  function queries(state) {
    const via = state ? (start) => (state.over ? Promise.reject(new Error("db: the transaction is over")) : start()) : gate;
    const query = (op) =>
      function (x, ...p) {
        return attempt(() => {
          const t = target(x, op);
          const values = params(p);
          return via(() => call(op, t, values));
        });
      };
    return {
      exec(sql) {
        return attempt(() => {
          if (typeof sql !== "string") throw new TypeError("db: exec takes SQL text");
          return via(() => call("exec", sql).then(() => undefined));
        });
      },
      run: query("run"),
      all: query("all"),
      get: query("get"),
      prepare(sql) {
        return attempt(() => {
          if (typeof sql !== "string") throw new TypeError("db: prepare takes SQL text");
          return via(() => call("prepare", sql).then((id) => new Statement(id, sql)));
        });
      },
    };
  }

  // transaction runs fn(tx) in a transaction (BEGIN IMMEDIATE): fn's calls
  // on tx go in it, and once fn's promise resolves it commits, the commit
  // on disk before transaction resolves with fn's value; when fn throws or
  // its promise rejects, or the commit fails, it rolls back and rejects.
  function transaction(fn) {
    return attempt(() => {
      if (typeof fn !== "function") throw new TypeError("db: transaction takes a function");
      return gate(() => {
        const state = { over: false };
        const tx = Object.freeze(queries(state));
        open = state;
        const end = (op) => {
          state.over = true;
          return call(op);
        };
        return call("begin")
          .then(() => fn(tx))
          .then(
            (value) => end("commit").then(() => value),
            (err) =>
              end("rollback").then(
                () => {
                  throw err;
                },
                () => {
                  throw err;
                },
              ),
          )
          .finally(() => {
            open = undefined;
            release();
          });
      });
    });
  }

  const db = Object.freeze({
    ...queries(undefined),
    transaction,
    size: () => gate(() => call("size")),
    limit,
  });
  return db;
});
