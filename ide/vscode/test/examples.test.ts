// The repo's Kario Studio example (examples/studio-tour) is what the
// extension makes of a project: its .vscode files are the ones Add a Debug
// Configuration writes, its settings draw the previews on every target its
// walkthrough names (node --test).
import * as assert from "node:assert/strict";
import * as fs from "node:fs";
import * as path from "node:path";
import { test } from "node:test";
import * as logic from "../src/logic";
import * as manifest from "../src/manifest";

const dir = path.resolve(__dirname, "..", "..", "..", "..", "examples", "studio-tour");
const disk: logic.Files = {
  exists: (p) => fs.existsSync(p),
  read: (p) => (fs.existsSync(p) ? fs.readFileSync(p, "utf8") : undefined),
};
const read = (...p: string[]) => fs.readFileSync(path.join(dir, ...p), "utf8");

test("the example is a project with previews", () => {
  assert.equal(logic.findProject(path.join(dir, "src", "previews.ts"), disk), dir);
  assert.equal(logic.findProject(path.join(dir, "test"), disk), dir);
  assert.match(read("src", "previews.ts"), /\bpreview\("/);
});

test("its launch.json and tasks.json are what Add a Debug Configuration writes", () => {
  const at = logic.inWorkspace(dir, dir);
  assert.equal(at, "${workspaceFolder}");
  assert.equal(read(".vscode", "launch.json"), logic.launchJSON(undefined, logic.attachConfig(at, logic.defaults)));
  assert.equal(read(".vscode", "tasks.json"), logic.tasksJSON(undefined, logic.debugTask(at, logic.defaults)));
});

test("Every Form Factor draws on the walkthrough's five targets", () => {
  const vs = JSON.parse(logic.stripComments(read(".vscode", "settings.json")));
  const s = { ...logic.defaults, previewDevices: vs["kario.previewDevices"], previewSkus: vs["kario.previewSkus"] };
  const args = logic.viewPreviewArgs(dir, s, true);
  const after = (flag: string) => args[args.indexOf(flag) + 1].split(",");
  assert.deepEqual(after("-device"), ["bar-t9", "bar-qwerty", "communicator", "bar-t9:1080x2180@4.5"]);
  assert.deepEqual(after("-sku"), ["ref-flip-qcm6490-4g"]);
});

test("the manifest editor keeps the example's manifest as it is", () => {
  const text = read("manifest.json");
  const f = manifest.formOf(text)!;
  assert.deepEqual(f.permissions, ["camera"]);
  assert.ok(f.purposes.camera);
  assert.deepEqual(f.local, ["photos"]);
  const schema: manifest.Schema = {
    runtime: "js",
    main: "main.js",
    permissions: [{ name: "camera", label: "Camera", runtime: true, data: "photos" }],
    max_purpose: 80,
    privacy_data: ["photos"],
    privacy_uses: ["app"],
    net_permission: "net",
    languages: ["zh-Hans", "zh-Hant", "en", "es"],
  };
  assert.equal(manifest.applyForm(text, f, schema), text);
});
