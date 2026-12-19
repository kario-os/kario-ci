// kario.db's thread under Node.js (db.mjs starts it): node:sqlite on the
// app's database, the operations db.js queues done one at a time as
// kario-jsrt's thread does them (jsrt/src/db.c), with the same PRAGMAs,
// limit, authorizer, values and messages; kario.cache's ("cache." and
// the operation, cachecore.mjs) among them, in the order they came.
import fs from "node:fs";
import path from "node:path";
import process from "node:process";
import { parentPort, workerData } from "node:worker_threads";
import { createCacheCore } from "./cachecore.mjs";

// Node.js 22 says node:sqlite is experimental on every start: not on the app's log.
const emit = process.emitWarning;
process.emitWarning = (w, ...rest) => {
  if (!String(w?.message ?? w).includes("SQLite")) emit.call(process, w, ...rest);
};
const { DatabaseSync } = await import("node:sqlite");
process.emitWarning = emit;

const { file, limit } = workerData;
const cache = workerData.cache ? createCacheCore(DatabaseSync, workerData.cache) : undefined;
const MAX_RESULT = 16 << 20;
const DISK_SPARE = 1 << 20;
const SQLITE_FULL = 13;
const SQLITE_AUTH = 23;
const SQLITE_PRAGMA = 19;
const SQLITE_ATTACH = 24;
const SQLITE_DETACH = 25;
const SQLITE_DENY = 1;
const KEPT = new Set(["max_page_count", "journal_mode", "locking_mode", "synchronous", "writable_schema", "temp_store", "temp_store_directory", "data_store_directory", "journal_size_limit", "mmap_size"]);
const SAFE = BigInt(Number.MAX_SAFE_INTEGER);

let db;
const statements = new Map();
let nextStatement = 0;

class Ours extends Error {}

// Node.js 22 has no setAuthorizer: there each statement's own text is
// read for what the authorizer refuses (ATTACH, DETACH, a PRAGMA of KEPT
// given a value), its strings, quoted names and comments left out, before
// it runs, with the authorizer's error.
let guarded = false;
const QUOTED = /'(?:[^']|'')*'|"(?:[^"]|"")*"|`(?:[^`]|``)*`|\[[^\]]*\]|--[^\n]*|\/\*[\s\S]*?(?:\*\/|$)/g;
const REFUSED = new RegExp(`^\\s*(?:EXPLAIN\\s+(?:QUERY\\s+PLAN\\s+)?)?(?:ATTACH|DETACH|PRAGMA\\s+(?:\\w+\\s*\\.\\s*)?(?:${[...KEPT].join("|")})\\s*[=(])`, "i");

function guard(sql) {
  if (guarded && REFUSED.test(sql.replace(QUOTED, " "))) throw Object.assign(new Error("not authorized"), { errcode: SQLITE_AUTH });
}

function open() {
  db = new DatabaseSync(file, { enableForeignKeyConstraints: true, enableDoubleQuotedStringLiterals: false, timeout: 5000 });
  try {
    db.enableDefensive?.(true);
    db.exec(
      "PRAGMA busy_timeout=5000; PRAGMA locking_mode=EXCLUSIVE; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA foreign_keys=ON; PRAGMA temp_store=MEMORY; PRAGMA journal_size_limit=4194304",
    );
    const page = Number(db.prepare("PRAGMA page_size").get().page_size) || 4096;
    db.exec(`PRAGMA max_page_count=${Math.floor(limit / page)}`);
    if (typeof db.setAuthorizer === "function")
      db.setAuthorizer((action, a1, a2) =>
        action === SQLITE_ATTACH || action === SQLITE_DETACH || (action === SQLITE_PRAGMA && a2 != null && KEPT.has(String(a1).toLowerCase())) ? SQLITE_DENY : 0,
      );
    else guarded = true;
  } catch (e) {
    db.close();
    db = undefined;
    throw e;
  }
}

const atLimit = () => {
  try {
    const st = fs.statfsSync(path.dirname(file));
    return st.bavail * st.bsize >= DISK_SPARE;
  } catch {
    return false;
  }
};

function failure(e) {
  if (e instanceof Ours) return { message: e.message };
  if (typeof e?.errcode === "number") {
    const out = { message: e.message, errcode: e.errcode };
    if ((e.errcode & 0xff) === SQLITE_FULL && atLimit()) out.full = true;
    return out;
  }
  return { message: e?.message ?? String(e) };
}

// prepared is sql's first statement, undefined when it holds none (only
// whitespace and comments): Node.js 24 throws then, 22 gives a statement
// that is finalized already.
function prepared(sql) {
  let st;
  try {
    st = db.prepare(sql);
  } catch (e) {
    if (e?.code === "ERR_INVALID_ARG_VALUE") return undefined;
    throw e;
  }
  try {
    void st.sourceSQL;
  } catch {
    return undefined;
  }
  return st;
}

// compile prepares sql, one statement: a second after it fails.
function compile(sql) {
  const st = prepared(sql);
  if (!st) throw new Ours("the SQL holds no statement");
  guard(st.sourceSQL);
  const tail = sql.slice(st.sourceSQL.length);
  if (tail.trim() && prepared(tail)) throw new Ours("one statement at a time (exec runs several)");
  st.setReadBigInts(true);
  return st;
}

// exec runs each statement of sql in turn, as sqlite3_exec does; guarded,
// one at a time, so that each is read before it runs.
function exec(sql) {
  if (!guarded) {
    db.exec(sql);
    return;
  }
  for (let rest = sql.replace(/^[\s;]+/, ""); rest; rest = rest.replace(/^[\s;]+/, "")) {
    const st = prepared(rest);
    if (!st) return;
    guard(st.sourceSQL);
    st.setReadBigInts(true);
    st.run();
    rest = rest.slice(st.sourceSQL.length);
  }
}

// An integer goes in as one (node:sqlite would make every number REAL);
// one comes out as a number while it is safe, else as a BigInt. No bytes
// came across the thread with a buffer Node.js 22 binds as NULL: a view
// of none of a buffer's bytes binds as a BLOB.
const bindable = (v) =>
  typeof v === "number" && Number.isSafeInteger(v) ? BigInt(v) : v instanceof Uint8Array && v.byteLength === 0 ? new Uint8Array(new ArrayBuffer(1), 0, 0) : v;
const value = (v) => (typeof v === "bigint" && v >= -SAFE && v <= SAFE ? Number(v) : v);

function fromRow(r) {
  for (const k of Object.keys(r)) r[k] = value(r[k]);
  return r;
}

const bytes = (v) => 8 + (typeof v === "string" ? Buffer.byteLength(v) : v instanceof Uint8Array ? v.byteLength : 0);

function query(op, target, params) {
  const st = typeof target === "string" ? compile(target) : statements.get(target);
  if (!st) throw new Ours("no such statement (finalized)");
  const values = params.map(bindable);
  if (op === "run") {
    const r = st.run(...values);
    return { changes: value(r.changes), lastInsertRowid: value(r.lastInsertRowid) };
  }
  const rows = [];
  let size = 0;
  for (const r of st.iterate(...values)) {
    for (const v of Object.values(r)) size += bytes(v);
    if (size > MAX_RESULT) throw new Ours(`the result is over ${MAX_RESULT >> 20} MB (read it in pages, with LIMIT)`);
    rows.push(fromRow(r));
    if (op === "get") break;
  }
  return op === "get" ? rows[0] : rows;
}

const inTransaction = () => db.isTransaction ?? true;

function run(op, a, b) {
  if (op === "close") cache?.close();
  if (op === "close" && !db) return undefined;
  if (!db) open();
  switch (op) {
    case "exec":
      exec(a);
      return undefined;
    case "begin":
      db.exec("BEGIN IMMEDIATE");
      return undefined;
    case "commit":
      try {
        db.exec("COMMIT");
      } catch (e) {
        if (inTransaction()) {
          try {
            db.exec("ROLLBACK");
          } catch {
            // Rolled back already.
          }
        }
        throw e;
      }
      return undefined;
    case "rollback":
      if (db.isTransaction !== false) {
        try {
          db.exec("ROLLBACK");
        } catch (e) {
          if (db.isTransaction !== undefined) throw e;
        }
      }
      return undefined;
    case "prepare": {
      const st = compile(a);
      statements.set(++nextStatement, st);
      return nextStatement;
    }
    case "finalize":
      statements.delete(a);
      return undefined;
    case "close":
      statements.clear();
      db.close();
      db = undefined;
      return undefined;
    case "size":
      return value(db.prepare("SELECT page_count * page_size AS n FROM pragma_page_count(), pragma_page_size()").get().n);
    default:
      return query(op, a, b ?? []);
  }
}

parentPort.on("message", ({ seq, op, a, b, c }) => {
  let reply;
  try {
    const value = op.startsWith("cache.") ? cache.run(op.slice(6), a, b, c) : run(op, a, b);
    reply = { seq, ok: true, value };
  } catch (e) {
    reply = { seq, ok: false, error: op.startsWith("cache.") ? { ...e } : failure(e) };
  }
  parentPort.postMessage(reply);
});
