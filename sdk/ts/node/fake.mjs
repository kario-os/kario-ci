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

export const { appId, lang, platform, reset, push, replace, update, pop, toast, notify, withdrawCall, call, on, tr, storage, db, cache, cancelled, fetch, WebSocket, Blob, File, FormData, Headers, Request, Response } =
  k.exports;
