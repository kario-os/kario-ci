// kario.cache's work under Node.js, on kario.db's worker thread
// (dbworker.mjs runs it), as kario-jsrt's thread does it (jsrt/src/cache.c):
// the same directory, index, parts, sweep, eviction and messages. Each
// operation returns its outcome or throws { message, over }.
import fs from "node:fs";
import path from "node:path";

const INDEX = "index.sqlite";
const PART = ".part";
const PARTS_MAX = 16;
const BUSY_MS = 5000;

class Failure {
  constructor(message, over) {
    this.message = message;
    if (over) this.over = true;
  }
}

const failed = (what, e) => new Failure(`${what}: ${e?.message ?? e}`);

export function createCacheCore(DatabaseSync, { dir, limit }) {
  let db;
  let nextFile = 0;
  let used = 0;
  const parts = new Map();
  const file = (n, suffix = "") => path.join(dir, `${n}${suffix}`);
  const unlink = (p) => {
    try {
      fs.unlinkSync(p);
    } catch {
      // Gone already.
    }
  };

  // sweep, with the index's lock held: what the index does not name goes,
  // and so do the rows whose file is gone.
  function sweep(d) {
    const named = new Set(d.prepare("SELECT file FROM entry").all().map((r) => Number(r.file)));
    const present = new Set();
    let top = named.size ? Math.max(...named) : 0;
    for (const name of fs.readdirSync(dir)) {
      const m = /^(\d+)(.*)$/s.exec(name);
      if (!m) continue;
      const n = Number(m[1]);
      if (n > top) top = n;
      if (m[2] === "" && named.has(n)) present.add(n);
      else if (m[2] === "" || m[2] === PART) unlink(path.join(dir, name));
    }
    const del = d.prepare("DELETE FROM entry WHERE file = ?");
    for (const n of named) if (!present.has(n)) del.run(n);
    nextFile = top + 1;
  }

  function open() {
    if (db) return;
    try {
      fs.mkdirSync(dir, { mode: 0o700 });
    } catch (e) {
      if (e.code !== "EEXIST") throw failed("the cache's directory", e);
    }
    const d = new DatabaseSync(path.join(dir, INDEX), { timeout: BUSY_MS });
    try {
      d.exec(
        `PRAGMA busy_timeout=${BUSY_MS}; PRAGMA locking_mode=EXCLUSIVE; PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL; PRAGMA journal_size_limit=1048576; ` +
          "CREATE TABLE IF NOT EXISTS entry(key TEXT PRIMARY KEY, file INTEGER NOT NULL UNIQUE, size INTEGER NOT NULL, time INTEGER NOT NULL, used INTEGER NOT NULL); " +
          "CREATE INDEX IF NOT EXISTS entry_used ON entry(used); BEGIN IMMEDIATE",
      );
      sweep(d);
      used = Number(d.prepare("SELECT coalesce(max(used), 0) AS n FROM entry").get().n);
      d.exec("COMMIT");
    } catch (e) {
      d.close();
      throw e instanceof Failure ? e : new Failure(e?.message ?? String(e));
    }
    db = d;
  }

  // create makes a new part file with bytes in it: its number.
  function create(bytes) {
    const n = nextFile++;
    const p = file(n, PART);
    let fd;
    try {
      fd = fs.openSync(p, "wx", 0o600);
      for (let at = 0; at < bytes.byteLength; ) at += fs.writeSync(fd, bytes, at);
    } catch (e) {
      if (fd !== undefined) unlink(p);
      throw failed("not written", e);
    } finally {
      if (fd !== undefined) fs.closeSync(fd);
    }
    return n;
  }

  // finish syncs part n's bytes and renames it to the entry's name.
  function finish(n) {
    const p = file(n, PART);
    try {
      const fd = fs.openSync(p, "r+");
      try {
        fs.fsyncSync(fd);
      } finally {
        fs.closeSync(fd);
      }
      fs.renameSync(p, file(n));
    } catch (e) {
      unlink(p);
      throw failed("not written", e);
    }
  }

  // add makes file n the entry of key in one transaction, dropping the
  // entry it replaces and those used longest ago while the entries are over
  // the limit; their files go once it is committed.
  function add(key, n, size, time) {
    const gone = [];
    try {
      db.exec("BEGIN IMMEDIATE");
      const old = db.prepare("SELECT file FROM entry WHERE key = ?").get(key);
      db.prepare("INSERT OR REPLACE INTO entry(key, file, size, time, used) VALUES (?, ?, ?, ?, ?)").run(key, n, size, time, ++used);
      let total = Number(db.prepare("SELECT coalesce(sum(size), 0) AS n FROM entry").get().n);
      const dropped = [];
      if (total > limit) {
        for (const r of db.prepare("SELECT file, size FROM entry WHERE key != ? ORDER BY used").all(key)) {
          if (total <= limit) break;
          dropped.push(Number(r.file));
          total -= Number(r.size);
        }
      }
      const del = db.prepare("DELETE FROM entry WHERE file = ?");
      for (const f of dropped) del.run(f);
      db.exec("COMMIT");
      if (old) gone.push(Number(old.file));
      gone.push(...dropped);
    } catch (e) {
      if (db.isTransaction !== false) {
        try {
          db.exec("ROLLBACK");
        } catch {
          // Rolled back already.
        }
      }
      unlink(file(n));
      throw new Failure(e?.message ?? String(e));
    }
    for (const f of gone) unlink(file(f));
    return { key, size, time };
  }

  // get names the entry's file, which the engine's thread opens: Node.js
  // closes the files a worker thread opened when it ends, and the engine's
  // KarioFile may outlast it (kario test's launches).
  function get(key) {
    const row = db.prepare("SELECT file FROM entry WHERE key = ?").get(key);
    if (!row) return undefined;
    const p = file(row.file);
    if (!fs.existsSync(p)) {
      db.prepare("DELETE FROM entry WHERE key = ?").run(key);
      return undefined;
    }
    db.prepare("UPDATE entry SET used = ? WHERE key = ?").run(++used, key);
    return { file: p };
  }

  function run(op, a, b, c) {
    if (op === "abort") {
      if (parts.has(a)) {
        unlink(file(a, PART));
        parts.delete(a);
      }
      return undefined;
    }
    open();
    switch (op) {
      case "put": {
        const n = create(b);
        finish(n);
        return add(a, n, b.byteLength, c);
      }
      case "begin": {
        if (parts.size === PARTS_MAX) throw new Failure(`${PARTS_MAX} puts under way at once`);
        const n = create(new Uint8Array(0));
        parts.set(n, 0);
        return n;
      }
      case "write": {
        const size = parts.get(a);
        if (size === undefined) throw new Failure("no such put under way");
        if (size + b.byteLength > limit) throw new Failure("", true);
        try {
          fs.appendFileSync(file(a, PART), b);
        } catch (e) {
          throw failed("not written", e);
        }
        parts.set(a, size + b.byteLength);
        return undefined;
      }
      case "commit": {
        const size = parts.get(a);
        if (size === undefined) throw new Failure("no such put under way");
        parts.delete(a);
        finish(a);
        return add(b, a, size, c);
      }
      case "get":
        return get(a);
      case "delete": {
        const row = db.prepare("SELECT file FROM entry WHERE key = ?").get(a);
        if (!row) return false;
        db.prepare("DELETE FROM entry WHERE key = ?").run(a);
        unlink(file(row.file));
        return true;
      }
      case "list":
        return db
          .prepare("SELECT key, size, time FROM entry WHERE substr(key, 1, length(?)) = ? ORDER BY used DESC")
          .all(a, a)
          .map((r) => ({ key: r.key, size: Number(r.size), time: Number(r.time) }));
      case "size":
        return Number(db.prepare("SELECT coalesce(sum(size), 0) AS n FROM entry").get().n);
    }
    throw new Failure("no such operation");
  }

  return {
    run(op, a, b, c) {
      try {
        return run(op, a, b, c);
      } catch (e) {
        throw e instanceof Failure ? e : new Failure(e?.message ?? String(e));
      }
    },
    close() {
      db?.close();
      db = undefined;
    },
  };
}
