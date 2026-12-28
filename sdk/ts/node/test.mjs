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
// The phone's clock (@kario/test's phoneTime): Date.now() and new Date()
// read the machine's clock plus an offset, the app's code too, which runs
// in this process. Date stays the machine's own while the offset is 0.
const MachineDate = Date;
let offset = 0;
function PhoneDate(...args) {
  const now = new MachineDate(MachineDate.now() + offset);
  if (!new.target) return now.toString();
  return args.length === 0 ? Reflect.construct(MachineDate, [now.getTime()], new.target) : Reflect.construct(MachineDate, args, new.target);
}
PhoneDate.prototype = MachineDate.prototype;
Object.setPrototypeOf(PhoneDate, MachineDate);
PhoneDate.now = () => MachineDate.now() + offset;
const clock = (ms) => {
  offset = ms;
  globalThis.Date = ms === 0 ? MachineDate : PhoneDate;
};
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
// The SDK's platform level and the level each capability version came in
// at (kario test's, from ui), by which a launch on an older system refuses
// what that system lacks.
const capLevels = new Map(Object.entries(JSON.parse(process.env.KARIO_TEST_CAP_LEVELS || "{}")));
globalThis.__karioTest = {
  test,
  shells: new Map(),
  appURL: pathToFileURL(path.join(appDir, "main.js")).href,
  lang: process.env.KARIO_TEST_LANG || "en",
  platform: Number(process.env.KARIO_TEST_PLATFORM) || 1,
  capLevel: (cap) => capLevels.get(cap.endsWith("@1") ? cap.slice(0, -2) : cap) ?? 0,
  zone,
  clock,
  machineNow: () => MachineDate.now(),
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
