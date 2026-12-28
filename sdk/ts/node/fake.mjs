// The module "kario" under kario test: the same runtime as kario run, its
// other end a test's fake Shell (@kario/test) instead of the socket. Each
// launch of the app imports main.js?kario=<n>, whose "kario" is
// fake.mjs?kario=<n>, that launch's Shell; "kario" imported by a test
// itself (a pure module that translates) is ?kario=0, which has no Shell.
// A launch's database is a file of its own (a relaunch's the one before
// it), closed when the launch ends: the launches share the process; its
// cache is the directory beside it (dbFile and ".cache").
import { cacheLimitOf, createDb, limitOf } from "./db.mjs";
import { createKario } from "./runtime.mjs";

const host = globalThis.__karioTest;
const id = new URL(import.meta.url).searchParams.get("kario") ?? "0";
const store = {};
const shell = host.shells.get(id) ?? {
  appId: host.manifest()?.id ?? "",
  lang: host.lang,
  platform: host.platform,
  storage: {
    load: () => store.text,
    save: (text) => {
      store.text = text;
    },
  },
  fromApp() {},
  attach() {},
  log: (line) => process.stderr.write(line + "\n"),
};
const database = shell.dbFile
  ? createDb(shell.dbFile, limitOf(process.env), { dir: shell.dbFile + ".cache", limit: cacheLimitOf(process.env) })
  : undefined;
shell.db = database;

// memFile's file under kario test: bytes in memory that grow as the app
// writes them, sealed as a memfd is (files.mjs's handle).
function memoryFile() {
  let bytes = new Uint8Array(0);
  let size = 0;
  let at = 0;
  let sealed = false;
  return {
    stat: () => ({ size, regular: true }),
    read(buf, position) {
      const from = position ?? at;
      const n = Math.max(0, Math.min(buf.byteLength, size - from));
      buf.set(bytes.subarray(from, from + n));
      if (position === null) at += n;
      return n;
    },
    write(buf, position) {
      if (sealed) throw new Error("EPERM: the file is sealed");
      const end = position + buf.byteLength;
      if (end > bytes.byteLength) {
        const grown = new Uint8Array(Math.max(end, 2 * bytes.byteLength));
        grown.set(bytes.subarray(0, size));
        bytes = grown;
      }
      bytes.set(buf, position);
      size = Math.max(size, end);
      return buf.byteLength;
    },
    close() {},
    seal() {
      sealed = true;
    },
    sealed: () => sealed,
  };
}

const permissions = host.manifest()?.permissions ?? [];
const k = createKario(
  {
    send: (line, hs) => shell.fromApp(line, hs),
    sendsFiles: true,
    catalog: (lang) => host.readFile(`locale/${lang}.json`),
    storage: shell.storage,
    db: database,
    log: (line) => shell.log(line),
    fetch: (req) => (shell.fetch ? shell.fetch(req) : Promise.reject(new TypeError("fetch: no answer in this test (launch's fetch)"))),
    connect: shell.connect ? (o) => shell.connect(o) : undefined,
    memFile: memoryFile,
  },
  { appId: shell.appId, lang: shell.lang, platform: shell.platform, net: permissions.includes("net"), keepalive: permissions.includes("keepalive") },
);
shell.attach(
  (line, files) => k.receive(line, files),
  () => {
    k.close();
    database?.close();
  },
);

export const { appId, lang, platform, reset, push, replace, update, pop, toast, notify, withdrawCall, call, on, tr, storage, db, cache, cancelled, memFile, fetch, WebSocket, Blob, File, FormData, Headers, Request, Response } =
  k.exports;
