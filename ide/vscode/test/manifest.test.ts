// The manifest editor's decisions, and its rules coming from kario manifest
// check -json (node --test).
import * as assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { test } from "node:test";
import * as manifest from "../src/manifest";

const schema: manifest.Schema = {
  runtime: "js",
  main: "main.js",
  permissions: [
    { name: "camera", label: "Camera", runtime: true, data: "photos" },
    { name: "location", label: "Location", runtime: true, data: "location" },
    { name: "net", label: "Network", runtime: false },
  ],
  max_purpose: 80,
  privacy_data: ["location", "photos", "usage"],
  privacy_uses: ["app", "analytics"],
  net_permission: "net",
  languages: ["zh-Hans", "zh-Hant", "en", "es"],
};

const original = `{
  "id": "com.example.notes",
  "name": "Notes",
  "runtime": "js",
  "main": "main.js",
  "permissions": ["location"],
  "purposes": {"location": "Nearby notes"},
  "locales": {"en": {"name": "Notes"}},
  "settings": [{"key": "sort", "choices": ["a", "b"]}]
}`;

test("the form reads a manifest and writes back only what it shows", () => {
  const f = manifest.formOf(original)!;
  assert.equal(f.id, "com.example.notes");
  assert.deepEqual(f.permissions, ["location"]);
  assert.equal(f.purposes.location, "Nearby notes");
  assert.equal(f.privacy, false);
  assert.equal(manifest.formOf("[1]"), undefined);
  assert.equal(manifest.formOf("{"), undefined);

  const out = JSON.parse(
    manifest.applyForm(
      original,
      {
        ...f,
        version: "1.1",
        permissions: ["camera", "net"],
        purposes: { camera: "Scan a note", location: "stale" },
        privacy: true,
        collects: [{ data: "photos", use: ["app"], linked: false, shared: true }],
        local: ["location"],
      },
      schema,
    ),
  );
  assert.deepEqual(Object.keys(out), ["id", "name", "runtime", "main", "permissions", "purposes", "locales", "settings", "version", "privacy"]);
  assert.equal(out.version, "1.1");
  assert.deepEqual(out.permissions, ["camera", "net"]);
  assert.deepEqual(out.purposes, { camera: "Scan a note" });
  assert.deepEqual(out.privacy, { collects: [{ data: "photos", use: ["app"], shared: true }], local: ["location"] });
  assert.deepEqual(out.settings, [{ key: "sort", choices: ["a", "b"] }]);
  assert.equal(out.description, undefined);

  const none = JSON.parse(manifest.applyForm(original, { ...f, permissions: [], privacy: false }, schema));
  assert.equal(none.purposes, undefined);
  assert.equal(none.privacy, undefined);
  assert.equal(manifest.applyForm(manifest.applyForm(original, f, schema), f, schema), manifest.applyForm(original, f, schema));
});

test("problems go beside their fields, the rest at the top", () => {
  const f = manifest.formOf(original)!;
  const by = manifest.problemsByField(
    [
      { field: "purposes.camera", message: "needs a purpose" },
      { field: "permissions.bogus", message: "not one an app can declare" },
      { field: "locales", message: "too long" },
      { field: "name", message: "the app needs a name" },
    ],
    { ...f, permissions: ["camera", "bogus"] },
    schema,
  );
  assert.deepEqual(by.get("purposes.camera"), ["needs a purpose"]);
  assert.deepEqual(by.get("permissions.bogus"), ["not one an app can declare"]);
  assert.deepEqual(by.get(""), ["too long"]);
  assert.deepEqual(by.get("name"), ["the app needs a name"]);
});

test("min_platform: read, written back, chosen up to the SDK's level, its problems beside it", () => {
  const f = manifest.formOf(original)!;
  assert.equal(f.min_platform, 0);
  const two = manifest.applyForm(original, { ...f, min_platform: 2 }, schema);
  assert.equal(JSON.parse(two).min_platform, 2);
  assert.equal(manifest.formOf(two)!.min_platform, 2);
  assert.equal(JSON.parse(manifest.applyForm(two, f, schema)).min_platform, undefined);
  const odd = original.replace(`"runtime"`, `"min_platform": "2", "runtime"`);
  assert.equal(manifest.formOf(odd)!.min_platform, 0);
  assert.equal(JSON.parse(manifest.applyForm(odd, manifest.formOf(odd)!, schema)).min_platform, "2");

  const problems = [{ field: "min_platform", message: `import { db } from "kario": db came in at platform level 2` }];
  assert.deepEqual(manifest.problemsByField(problems, f, schema).get("min_platform"), [problems[0].message]);
  const html = manifest.editorHTML({ ...f, min_platform: 3 }, { ok: false, problems, schema: { ...schema, platform_level: 2 } }, "n0nce", "vscode-resource:");
  assert.match(
    html,
    /<select data-text="min_platform"><option value="0">\(not set: any level\)<\/option><option value="1">1<\/option><option value="2">2<\/option><option value="3" selected>3<\/option><\/select><\/label><div class="problem" data-for="min_platform">import \{ db \} from &quot;kario&quot;/,
  );
});

test("a project's manifest is checked with the project's directory, by it as saved, on stdin with -dir while unsaved; anything else on stdin alone", () => {
  const root = path.resolve("/work/notes");
  const disk: Record<string, string> = {
    [path.join(root, "manifest.json")]: original,
    [path.join(root, "src", "main.ts")]: "",
    [path.join(root, "assets", "manifest.json")]: original,
  };
  const fake = { exists: (p: string) => p in disk, read: (p: string) => disk[p] };
  const file = path.join(root, "manifest.json");
  const assets = path.join(root, "assets", "manifest.json");
  assert.deepEqual(manifest.checkArgs(file, true, original, fake), { args: ["manifest", "check", "-json", root], stdin: "" });
  assert.deepEqual(manifest.checkArgs(file, false, "{}", fake), { args: ["manifest", "check", "-json", "-dir", root, "-"], stdin: "{}" });
  assert.deepEqual(manifest.checkArgs(assets, true, original, fake), { args: ["manifest", "check", "-json", "-"], stdin: original });
  assert.deepEqual(manifest.checkArgs(assets, false, "{}", fake), { args: ["manifest", "check", "-json", "-"], stdin: "{}" });
  assert.deepEqual(manifest.withoutDir(manifest.checkArgs(file, false, "{}", fake).args), ["manifest", "check", "-json", "-"]);
  assert.equal(manifest.withoutDir(manifest.checkArgs(file, true, original, fake).args), undefined);
  assert.equal(manifest.withoutDir(manifest.checkArgs(assets, false, "{}", fake).args), undefined);
});

test("the page: one checkbox per permission, purposes for runtime ones, the label's table, scripts by nonce only", () => {
  const f = manifest.formOf(original)!;
  const html = manifest.editorHTML(
    f,
    { ok: false, problems: [{ field: "purposes.location", message: "the purpose <is> long" }], schema },
    "n0nce",
    "vscode-resource:",
  );
  for (const p of schema.permissions) assert.match(html, new RegExp(`data-perm="${p.name}"`));
  assert.match(html, /data-perm="location" checked/);
  assert.match(html, /data-purpose="location" maxlength="80"[^>]*value="Nearby notes"/);
  assert.match(html, /data-purpose="camera"[^>]*disabled/);
  assert.doesNotMatch(html, /data-purpose="net"/);
  assert.match(html, /data-for="purposes.location">the purpose &lt;is&gt; long/);
  assert.match(html, /data-collect="usage"/);
  assert.match(html, /data-use="photos:analytics"/);
  assert.match(html, /script-src 'nonce-n0nce'/);
  assert.match(html, /<table id="label" hidden>/);
  assert.match(html, /<option value="zh-Hant">/);
});

// kario built from this tree (go build), when Go is at hand.
function karioCLI(): string | undefined {
  if (process.env.KARIO_CLI) return process.env.KARIO_CLI;
  const root = path.resolve(__dirname, "..", "..", "..", "..");
  if (!fs.existsSync(path.join(root, "go.mod"))) return undefined;
  const out = path.join(os.tmpdir(), `kario-studio-test-${process.pid}`, "kario");
  try {
    execFileSync("go", ["build", "-o", out, "./cmd/kario"], { cwd: root, stdio: "pipe" });
  } catch {
    return undefined;
  }
  return out;
}

test("the rules are kario's: kario manifest check -json on what the form wrote", (t) => {
  const cli = karioCLI();
  if (!cli) {
    t.skip("no kario (set KARIO_CLI, or have Go)");
    return;
  }
  const check = (text: string) => {
    try {
      return manifest.parseReport(execFileSync(cli, ["manifest", "check", "-json", "-"], { input: text, encoding: "utf8" }));
    } catch (e) {
      return manifest.parseReport((e as { stdout: string }).stdout);
    }
  };
  const good = check(original);
  assert.equal(good.ok, true, JSON.stringify(good.problems));
  assert.ok(good.schema.permissions.some((p) => p.name === "camera" && p.runtime));
  const f = manifest.formOf(original)!;
  const bad = check(manifest.applyForm(original, { ...f, permissions: ["camera", "net", "location"], purposes: { location: "Nearby notes" }, privacy: true, collects: [], local: ["location"] }, good.schema));
  const fields = bad.problems.map((p) => p.field);
  assert.ok(fields.includes("purposes.camera"), JSON.stringify(bad.problems));
  assert.ok(fields.includes("privacy"), JSON.stringify(bad.problems));
  const fixed = check(
    manifest.applyForm(
      original,
      { ...f, permissions: ["camera", "net", "location"], purposes: { location: "Nearby notes", camera: "Scan a note" }, privacy: true, collects: [], local: ["location", "photos"] },
      good.schema,
    ),
  );
  assert.equal(fixed.ok, true, JSON.stringify(fixed.problems));
});

test("a project's manifest, saved or not: kario reads the code too, a named import above min_platform under min_platform", (t) => {
  const cli = karioCLI();
  if (!cli) {
    t.skip("no kario (set KARIO_CLI, or have Go)");
    return;
  }
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "kario-studio-project-"));
  try {
    fs.mkdirSync(path.join(dir, "src"));
    const file = path.join(dir, "manifest.json");
    const disk = { exists: fs.existsSync, read: (p: string) => (fs.existsSync(p) ? fs.readFileSync(p, "utf8") : undefined) };
    // text is the editor's buffer, onDisk the manifest as saved.
    const check = (saved: boolean, text: string, onDisk = text) => {
      fs.writeFileSync(file, onDisk);
      const q = manifest.checkArgs(file, saved, text, disk);
      try {
        return manifest.parseReport(execFileSync(cli, q.args, { cwd: dir, input: q.stdin, encoding: "utf8" }));
      } catch (e) {
        return manifest.parseReport((e as { stdout: string }).stdout);
      }
    };
    fs.writeFileSync(path.join(dir, "src", "main.ts"), `import { on, platform, reset } from "kario";\n\non("start", () => reset({ id: "main", title: "Level", body: [{ kind: "text", text: "level " + platform }] }));\n`);
    const named = check(true, original);
    assert.deepEqual(named.problems.map((p) => p.field), ["min_platform"], JSON.stringify(named.problems));
    assert.match(named.problems[0].message, /^import \{ platform \} from "kario": platform came in at platform level 2, above min_platform 0/);
    const two = manifest.applyForm(original, { ...manifest.formOf(original)!, min_platform: 2 }, named.schema);
    const raised = check(true, two);
    assert.equal(raised.ok, true, JSON.stringify(raised.problems));
    const lowered = check(false, original, two);
    assert.deepEqual(lowered.problems, named.problems, "unsaved: the buffer's min_platform against the code");
    const unsavedRaise = check(false, two, original);
    assert.equal(unsavedRaise.ok, true, JSON.stringify(unsavedRaise.problems));

    fs.writeFileSync(path.join(dir, "src", "main.ts"), `import * as kario from "kario";\n\nkario.on("start", () => kario.reset({ id: "main", title: "Level", body: [{ kind: "text", text: "level " + (kario.platform ?? 1) }] }));\n`);
    const star = check(true, original);
    assert.equal(star.ok, true, JSON.stringify(star.problems));
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});
