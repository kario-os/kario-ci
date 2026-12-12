// node --import test.mjs --test ...: what kario test sets up in each process
// that runs an app's test files (one file's, or every file's under -inspect).
// KARIO_TEST_APP is the app built for the test; its "kario"
// is fake.mjs, a test's fake Shell (@kario/test), and as on kario-jsrt its
// main.js imports nothing else.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import process from "node:process";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { appOnly, register } from "./hooks.mjs";
import { connect } from "./wstest.mjs";

const appDir = process.env.KARIO_TEST_APP;
if (!appDir) {
  process.stderr.write("kario test: no KARIO_TEST_APP\n");
  process.exit(2);
}
const read = (rel) => {
  try {
    return fs.readFileSync(path.join(appDir, rel), "utf8");
  } catch {
    return undefined;
  }
};
let manifest;
// Node's Date follows TZ once it is assigned: the phone's zone the tests
// set (@kario/test's phoneZone), else UTC, never the machine's.
const zone = (name) => {
  process.env.TZ = name;
};
zone("UTC");
// Files the launches keep (their databases), in a directory of the
// process's own, gone when it ends.
let temp;
let temps = 0;
const tempFile = (name) => {
  if (!temp) {
    temp = fs.mkdtempSync(path.join(os.tmpdir(), "kario-test-"));
    process.on("exit", () => fs.rmSync(temp, { recursive: true, force: true }));
  }
  return path.join(temp, `${++temps}-${name}`);
};
globalThis.__karioTest = {
  test,
  shells: new Map(),
  appURL: pathToFileURL(path.join(appDir, "main.js")).href,
  lang: process.env.KARIO_TEST_LANG || "en",
  zone,
  manifest: () => (manifest ??= JSON.parse(read("manifest.json") ?? "{}")),
  readFile: read,
  immediate: (fn) => setImmediate(fn),
  later: (fn, ms) => setTimeout(fn, ms),
  webSocket: connect,
  tempFile,
};
const fake = new URL("./fake.mjs", import.meta.url).href;
if (
  !register((specifier, parent) => {
    if (specifier !== "kario") return appOnly(specifier, parent, appDir);
    const n = parent ? new URL(parent).searchParams.get("kario") : null;
    return `${fake}?kario=${n ?? "0"}`;
  }, appDir)
) {
  process.stderr.write(`kario test: Node.js ${process.versions.node} has no module.registerHooks (22.15 or newer)\n`);
  process.exit(1);
}
