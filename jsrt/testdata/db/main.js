// What db_test.go drives: kario.db, its answers as toasts.
import * as kario from "kario";

const { db } = kario;
const say = (t) => kario.toast(t);
const why = (e) => `${e.name} ${e.message}${e.errcode !== undefined ? ` errcode ${e.errcode}` : ""}`;
const schema = () => db.exec("CREATE TABLE IF NOT EXISTS m(id INTEGER PRIMARY KEY, batch INTEGER, body TEXT, b BLOB)");
const count = async () => (await db.get("SELECT count(*) AS n FROM m")).n;
let last = "";

kario.on("start", () => kario.reset({ id: "main", title: "db", body: [] }));

const actions = {
  async setup() {
    await schema();
    say("ready");
  },
  async insert(v) {
    const r = await db.run("INSERT INTO m(body) VALUES (?)", v);
    last = v;
    say(`inserted ${r.lastInsertRowid} ${r.changes}`);
  },
  // queued: the action's handler returns before the commit (the loop goes on).
  queue(v) {
    const t0 = Date.now();
    db.run("INSERT INTO m(body) VALUES (?)", v).then(() => say(`committed ${v} after ${Date.now() - t0}`));
    last = v;
    say(`queued ${v}`);
  },
  // timer: a timer due while the commit is under way fires on time.
  timer(v) {
    const due = Date.now() + 200;
    setTimeout(() => say("late " + Math.max(0, Date.now() - due)), 200);
    db.run("INSERT INTO m(body) VALUES (?)", v);
  },
  async count() {
    say(`count ${await count()}`);
  },
  async bodies() {
    const rows = await db.all("SELECT body FROM m ORDER BY id");
    say("bodies " + rows.map((r) => r.body).join(","));
  },
  async tx(v) {
    try {
      const value = await db.transaction(async (tx) => {
        for (let i = 1; i <= 3; i++) await tx.run("INSERT INTO m(body) VALUES (?)", `${v}${i}`);
        if (v === "fail") throw new Error("given up");
        const inside = await tx.get("SELECT count(*) AS n FROM m");
        return inside.n;
      });
      say(`tx committed ${value}, count ${await count()}`);
    } catch (e) {
      say(`tx rolled back (${e.message}), count ${await count()}`);
    }
  },
  // held: a call made on db while a transaction is under way waits for it
  // (it sees the commit); one made on its tx after it is over fails.
  async held() {
    const seen = [];
    let late;
    const tx = db.transaction(async (t) => {
      late = t;
      await t.run("INSERT INTO m(body) VALUES ('h1')");
      await new Promise((r) => setTimeout(r, 100));
      await t.run("INSERT INTO m(body) VALUES ('h2')");
      seen.push("tx");
    });
    const outside = db.get("SELECT count(*) AS n FROM m WHERE body LIKE 'h%'").then((r) => seen.push(`outside ${r.n}`));
    await Promise.all([tx, outside]);
    const over = await late.run("INSERT INTO m(body) VALUES ('h3')").then(
      () => "ran",
      (e) => e.message,
    );
    say(`held ${seen.join(",")}; ${over}`);
  },
  async types() {
    await db.exec("CREATE TABLE IF NOT EXISTS t(v)");
    await db.run("DELETE FROM t");
    const values = [null, 42, -0, 1.5, 2 ** 53 + 2, 9007199254740993n, -9007199254740993n, "héllo", true, new Uint8Array([1, 2, 255]), new ArrayBuffer(0)];
    const st = await db.prepare("INSERT INTO t(v) VALUES (?)");
    await db.transaction(async (tx) => {
      for (const v of values) await tx.run(st, v);
    });
    await st.finalize();
    const rows = await db.all("SELECT v, typeof(v) AS type FROM t ORDER BY rowid");
    const show = (v) =>
      v instanceof Uint8Array ? `bytes[${[...v].join(" ")}]` : typeof v === "bigint" ? `${v}n` : typeof v === "string" ? JSON.stringify(v) : String(v);
    const proto = Object.getPrototypeOf(rows[0]) === null ? "null" : "object";
    const run = await db.run("DELETE FROM t WHERE v IS NULL");
    say(`types ${rows.map((r) => `${show(r.v)}:${r.type}`).join(" ")}; proto ${proto}; deleted ${run.changes}`);
  },
  async errors() {
    const out = [];
    const tryIt = async (label, p) => {
      try {
        await p();
        out.push(`${label}: ok`);
      } catch (e) {
        out.push(`${label}: ${why(e)}`);
      }
    };
    await db.exec("CREATE TABLE IF NOT EXISTS u(x UNIQUE)");
    await db.run("DELETE FROM u");
    await tryIt("syntax", () => db.run("SELEC 1"));
    await tryIt("unique", () => db.exec("INSERT INTO u VALUES (1); INSERT INTO u VALUES (1)"));
    await tryIt("param", () => db.run("SELECT ?", undefined));
    await tryIt("object", () => db.run("SELECT ?", {}));
    await tryIt("bigint", () => db.run("SELECT ?", 2n ** 64n));
    await tryIt("two", () => db.run("SELECT 1; SELECT 2"));
    await tryIt("tail", () => db.run("SELECT 1; -- done"));
    await tryIt("empty", () => db.run(" -- nothing"));
    await tryIt("many", () => db.run("SELECT ?", 1, 2));
    await tryIt("attach", () => db.exec("ATTACH ':memory:' AS o"));
    await tryIt("limit", () => db.exec("PRAGMA max_page_count = 1000000000"));
    await tryIt("journal", () => db.exec("PRAGMA journal_mode = DELETE"));
    await tryIt("sync", () => db.exec("PRAGMA main.synchronous(0)"));
    await tryIt("quoted", () => db.exec("CREATE TABLE IF NOT EXISTS q(attach TEXT); INSERT INTO q VALUES ('ATTACH x'); -- ATTACH y\n"));
    await tryIt("read", () => db.get("PRAGMA journal_mode"));
    await tryIt("target", () => db.run(42));
    const st = await db.prepare("SELECT 1");
    await st.finalize();
    await tryIt("finalized", () => st.get());
    say("errors " + out.join("; "));
  },
  // fill: rows of 16 KB until the limit; then a delete makes room again.
  async fill() {
    await schema();
    const blob = new Uint8Array(16 << 10);
    let n = 0;
    let err;
    for (;;) {
      try {
        await db.run("INSERT INTO m(b) VALUES (?)", blob);
        n++;
      } catch (e) {
        err = e;
        break;
      }
      if (n > 10000) break;
    }
    const size = await db.size();
    await db.run("DELETE FROM m WHERE id IN (SELECT id FROM m LIMIT 4)");
    const again = await db.run("INSERT INTO m(b) VALUES (?)", blob).then(
      () => "inserted",
      (e) => why(e),
    );
    say(`fill ${n} rows; ${err ? why(err) : "no error"}; size ${size <= db.limit ? "within" : "over"} ${db.limit}; after a delete ${again}`);
  },
  // batches: a transaction of 100 rows after another, each said once its
  // commit resolved, until the process is killed.
  async batches(v) {
    await schema();
    const start = Number(v) || 1;
    for (let k = start; ; k++) {
      await db.transaction(async (tx) => {
        const st = await tx.prepare("INSERT INTO m(batch, body) VALUES (?, ?)");
        for (let i = 0; i < 100; i++) tx.run(st, k, "x".repeat(200));
        await tx.get("SELECT 1");
        st.finalize();
      });
      say(`committed ${k}`);
    }
  },
  async check() {
    const ok = (await db.get("PRAGMA integrity_check")).integrity_check;
    const batches = await db.all("SELECT batch, count(*) AS n FROM m WHERE batch IS NOT NULL GROUP BY batch ORDER BY batch");
    const partial = batches.filter((b) => b.n !== 100).map((b) => b.batch);
    const max = batches.length ? batches[batches.length - 1].batch : 0;
    say(`check ${ok} batches ${batches.length} max ${max} partial [${partial.join(",")}]`);
  },
  async size() {
    say(`size ${(await db.size()) > 0 ? "some" : "none"} limit ${db.limit}`);
  },
  nodata() {
    try {
      db.get("SELECT 1");
      say("nodata ran");
    } catch (e) {
      say("nodata " + why(e));
    }
  },
};

kario.on("action", (e) => {
  const fn = actions[e.action];
  if (fn) Promise.resolve(fn(e.value)).catch((err) => say(`failed ${e.action}: ${why(err)}`));
});

// About to be stopped: one more insert, and the state names it.
kario.on("event", (name) => {
  if (name !== "stopping") return;
  db.run("INSERT INTO m(body) VALUES ('stopped')");
  last = "stopped";
});

kario.on("save", () => ({ last }));
