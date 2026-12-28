// Kario Studio clicked through in a real editor (scripts/e2e.mjs starts it
// with @vscode/test-electron): new project, build, the manifest editor, the
// preview panel with keys, the view previews, a profiling run, debugging on
// a (fake) phone and a package, each through the extension's own commands;
// then the repo's example for Kario Studio (examples/studio-tour): its
// previews on every target it names, drawn again when a source is saved,
// and a breakpoint in it hit through the debug configuration Studio writes.
// The workspace's settings (written by e2e.mjs) name the kario, phone-shell
// and renderer to use. The dialogs New App opens are answered here.
import * as assert from "node:assert/strict";
import * as fs from "node:fs";
import * as http from "node:http";
import * as path from "node:path";
import * as vscode from "vscode";
import * as logic from "../../src/logic";

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

async function until<T>(what: string, f: () => T | undefined | false | Promise<T | undefined | false>, ms = 30000): Promise<T> {
  const end = Date.now() + ms;
  for (;;) {
    const v = await f();
    if (v) return v;
    if (Date.now() > end) throw new Error(`timed out waiting for ${what}`);
    await sleep(200);
  }
}

function get(url: string): Promise<{ status: number; body: Buffer }> {
  return new Promise((resolve, reject) => {
    http
      .get(url, (res) => {
        const parts: Buffer[] = [];
        res.on("data", (b: Buffer) => parts.push(b));
        res.on("end", () => resolve({ status: res.statusCode ?? 0, body: Buffer.concat(parts) }));
      })
      .on("error", reject);
  });
}

function post(url: string, form: string): Promise<number> {
  return new Promise((resolve, reject) => {
    const req = http.request(url, { method: "POST", headers: { "Content-Type": "application/x-www-form-urlencoded" } }, (res) => {
      res.resume();
      res.on("end", () => resolve(res.statusCode ?? 0));
    });
    req.on("error", reject);
    req.end(form);
  });
}

function tabs(): vscode.Tab[] {
  return vscode.window.tabGroups.all.flatMap((g) => g.tabs);
}

// F5 on the configuration Add a Debug Configuration wrote: its task starts
// the app under Node.js's inspector, VS Code's own Node.js debugger
// attaches; a breakpoint in the list page's function stops it there in
// src/main.ts, where the page's locals can be read.
async function debugTour(doc: vscode.TextDocument, config: vscode.DebugConfiguration, task: string): Promise<void> {
  const folder = vscode.workspace.workspaceFolders![0];
  const line = doc.getText().split("\n").findIndex((l) => l.includes("const done = all.filter(finished).length;"));
  assert.ok(line >= 0, "no line to break on in src/main.ts");
  await until("the task in tasks.json", async () => (await vscode.tasks.fetchTasks()).some((t) => t.name === task));
  const bp = new vscode.SourceBreakpoint(new vscode.Location(doc.uri, new vscode.Position(line, 0)));
  vscode.debug.addBreakpoints([bp]);
  let stopped: vscode.DebugSession | undefined;
  const tracker = vscode.debug.registerDebugAdapterTrackerFactory("*", {
    createDebugAdapterTracker: (session) => ({
      onDidSendMessage: (m: { type?: string; event?: string }) => {
        if (m.type === "event" && m.event === "stopped") stopped = session;
      },
    }),
  });
  try {
    try {
      assert.ok(await vscode.debug.startDebugging(folder, config), "the debugger did not start");
    } catch (e) {
      const errors = vscode.languages
        .getDiagnostics()
        .flatMap(([uri, ds]) => ds.filter((d) => d.severity === vscode.DiagnosticSeverity.Error).map((d) => `${uri.fsPath}:${d.range.start.line + 1}: ${d.message}`));
      throw new Error(`${(e as Error).message}; errors in the Problems view: ${errors.join("; ") || "none"}`);
    }
    const session = await until("the stop at the breakpoint", () => stopped, 120000);
    const { threads } = await session.customRequest("threads");
    const st = await session.customRequest("stackTrace", { threadId: threads[0].id });
    const top = st.stackFrames[0];
    assert.equal(top.source?.path, doc.uri.fsPath);
    assert.equal(top.line, line + 1);
    const r = await session.customRequest("evaluate", { expression: "Array.isArray(all)", frameId: top.id, context: "watch" });
    assert.equal(r.result, "true");
    await session.customRequest("continue", { threadId: threads[0].id });
    await vscode.debug.stopDebugging();
  } finally {
    tracker.dispose();
    vscode.debug.removeBreakpoints([bp]);
    for (const e of vscode.tasks.taskExecutions) if (e.task.name === task) e.terminate();
  }
}

export async function run(): Promise<void> {
  const ws = vscode.workspace.workspaceFolders![0].uri.fsPath;
  const app = path.join(ws, "e2e-app");
  const cfg = vscode.workspace.getConfiguration("kario");
  const addr = cfg.get<string>("previewAddress")!;
  const steps: [string, () => Promise<void>][] = [
    [
      "Kario: New App",
      async () => {
        const w = vscode.window as { showOpenDialog: unknown; showInputBox: unknown };
        const c = vscode.commands as { executeCommand: (id: string, ...a: unknown[]) => Thenable<unknown> };
        const saved = { open: w.showOpenDialog, input: w.showInputBox, exec: c.executeCommand };
        let opened: vscode.Uri | undefined;
        w.showOpenDialog = async () => [vscode.Uri.file(ws)];
        w.showInputBox = async () => "e2e-app";
        c.executeCommand = (id: string, ...a: unknown[]) => {
          if (id === "vscode.openFolder") {
            opened = a[0] as vscode.Uri;
            return Promise.resolve();
          }
          return saved.exec.call(vscode.commands, id, ...a);
        };
        try {
          await vscode.commands.executeCommand("kario.new");
        } finally {
          w.showOpenDialog = saved.open;
          w.showInputBox = saved.input;
          c.executeCommand = saved.exec;
        }
        assert.ok(fs.existsSync(path.join(app, "manifest.json")), "no manifest.json");
        assert.equal(opened?.fsPath, app);
      },
    ],
    [
      "Kario: Build",
      async () => {
        await vscode.window.showTextDocument(vscode.Uri.file(path.join(app, "src", "main.ts")));
        await vscode.commands.executeCommand("kario.build");
        assert.ok(fs.existsSync(path.join(app, "build", "main.js")));
        assert.ok(fs.existsSync(path.join(app, "build", "main.js.map")));
      },
    ],
    [
      "Kario: Edit the Manifest",
      async () => {
        await vscode.commands.executeCommand("kario.editManifest");
        const tab = await until("the manifest editor", () =>
          tabs().find((t) => t.input instanceof vscode.TabInputCustom && t.input.viewType === "kario.manifestEditor"),
        );
        await vscode.window.tabGroups.close(tab);
        await vscode.window.showTextDocument(vscode.Uri.file(path.join(app, "src", "main.ts")));
      },
    ],
    [
      "Kario: Run in the Preview Panel",
      async () => {
        await vscode.commands.executeCommand("kario.preview");
        await until("the preview panel", () => tabs().find((t) => t.input instanceof vscode.TabInputWebview && t.label.startsWith("Kario:")));
        const first = await until("a frame", async () => (await get(`http://${addr}/frame.png`)).body.length > 0 && true, 30000);
        assert.ok(first);
        await sleep(2500);
        const before = (await get(`http://${addr}/frame.png`)).body;
        assert.equal(before.subarray(1, 4).toString(), "PNG");
        assert.equal(await post(`http://${addr}/key`, "key=enter"), 200);
        let after = before;
        await until("the frame after OK", async () => {
          after = (await get(`http://${addr}/frame.png`)).body;
          return !after.equals(before);
        });
        await vscode.commands.executeCommand("kario.stop");
      },
    ],
    [
      "Kario: Preview the Views",
      async () => {
        const images = await vscode.commands.executeCommand<logic.PreviewImage[] | undefined>("kario.viewPreview");
        assert.ok(images, "kario preview listed no pictures");
        const dev = cfg.get<string>("device")!;
        for (const name of ["new", "tapped"]) {
          const png = logic.previewFile(images, dev, name);
          assert.ok(png && fs.statSync(png).size > 1000, `${dev}/${name}: ${png}`);
        }
        await until("the previews panel", () => tabs().find((t) => t.label === "Kario: previews"));
      },
    ],
    [
      "Kario: Run with the Performance Timeline",
      async () => {
        await vscode.commands.executeCommand("kario.profile");
        await sleep(2500);
        await post(`http://${addr}/key`, "key=enter");
        await sleep(1000);
        await vscode.commands.executeCommand("kario.stop");
        const trace = path.join(app, ".kario", "profile", "trace.json");
        await until("the timeline", () => fs.existsSync(trace), 20000);
        const t = JSON.parse(fs.readFileSync(trace, "utf8"));
        assert.ok(t.traceEvents.some((e: { ph: string }) => e.ph === "C"), "no counters");
        assert.ok(t.traceEvents.some((e: { cat: string }) => e.cat === "page"), "no pages");
      },
    ],
    [
      "Kario: Debug on the Phone",
      async () => {
        // The fake phone (e2e.mjs) runs the app on kario-jsrt: a breakpoint
        // where the app starts, the stop at it in src/main.ts, an expression
        // in TypeScript evaluated in its frame, then the app runs on.
        const main = path.join(app, "src", "main.ts");
        const line = fs.readFileSync(main, "utf8").split("\n").findIndex((l) => l.startsWith("app(Main)"));
        assert.ok(line >= 0, "no line to break on");
        const bp = new vscode.SourceBreakpoint(new vscode.Location(vscode.Uri.file(main), new vscode.Position(line, 0)));
        vscode.debug.addBreakpoints([bp]);
        let stops = 0;
        const tracker = vscode.debug.registerDebugAdapterTrackerFactory("kario", {
          createDebugAdapterTracker: () => ({
            onDidSendMessage: (m: { type?: string; event?: string }) => {
              if (m.type === "event" && m.event === "stopped") stops++;
            },
          }),
        });
        try {
          await vscode.commands.executeCommand("kario.debugDevice");
          await until("the stop at the breakpoint", () => stops > 0, 120000);
          const session = vscode.debug.activeDebugSession;
          assert.ok(session, "no debug session");
          const st = await session.customRequest("stackTrace", { threadId: 1 });
          const top = st.stackFrames[0];
          assert.equal(top.source?.path, main);
          assert.equal(top.line, line + 1);
          const r = await session.customRequest("evaluate", { expression: "(count.value as number) + 1", frameId: top.id, context: "watch" });
          assert.equal(r.result, "1");
          await session.customRequest("continue", { threadId: 1 });
          const pages = process.env.KARIO_E2E_PAGES!;
          await until("the page after continue", () => fs.existsSync(pages) && fs.readFileSync(pages, "utf8").includes("Tapped 0 times"));
          await vscode.debug.stopDebugging(session);
        } finally {
          tracker.dispose();
          vscode.debug.removeBreakpoints([bp]);
        }
      },
    ],
    [
      "Kario: Package",
      async () => {
        await vscode.commands.executeCommand("kario.package");
        const out = fs.readdirSync(path.join(app, "build")).filter((f) => f.endsWith(".phoneapp"));
        assert.equal(out.length, 1, String(out));
      },
    ],
    [
      "examples/studio-tour: Every Form Factor, drawn again on save; Add a Debug Configuration, F5, a breakpoint",
      async () => {
        const repo = path.resolve(__dirname, "..", "..", "..", "..", "..");
        const tour = path.join(ws, "studio-tour");
        fs.cpSync(path.join(repo, "examples", "studio-tour"), tour, { recursive: true, filter: (f) => !/[\\/](build|\.kario)$/.test(f) });
        // The copy's types come from the tree's SDK as the example's do: a
        // TypeScript error in the Problems view stops F5 at a dialog.
        const tsconfig = path.join(tour, "tsconfig.json");
        const ts = JSON.parse(fs.readFileSync(tsconfig, "utf8"));
        for (const [k, v] of Object.entries<string[]>(ts.compilerOptions.paths)) {
          ts.compilerOptions.paths[k] = v.map((p) => path.resolve(repo, "examples", "studio-tour", p));
        }
        fs.writeFileSync(tsconfig, JSON.stringify(ts, null, 2));
        const own = JSON.parse(logic.stripComments(fs.readFileSync(path.join(tour, ".vscode", "settings.json"), "utf8")));
        const W = vscode.ConfigurationTarget.Workspace;
        await cfg.update("previewDevices", own["kario.previewDevices"], W);
        await cfg.update("previewSkus", own["kario.previewSkus"], W);
        try {
          const doc = await vscode.workspace.openTextDocument(path.join(tour, "src", "main.ts"));
          await vscode.window.showTextDocument(doc);
          const images = await vscode.commands.executeCommand<logic.PreviewImage[] | undefined>("kario.viewPreviewAll");
          assert.ok(images, "kario preview listed no pictures");
          const targets = [...own["kario.previewDevices"].split(","), ...own["kario.previewSkus"].split(",")];
          for (const t of targets) {
            for (const n of ["list-empty", "list-full", "detail", "form-error", "large-text"]) {
              const png = logic.previewFile(images, t, n);
              assert.ok(png && fs.statSync(png).size > 1000, `${t}/${n}: ${png}`);
              assert.equal(path.dirname(path.dirname(png)), path.join(tour, ".kario", "preview"));
              assert.match(path.basename(path.dirname(png)), /^[a-z0-9._-]+$/, `${t}: not a directory name every system takes`);
            }
          }
          // A picture is whole once its last chunk (IEND) is written.
          const shot = logic.previewFile(images, "bar-t9", "list-full")!;
          const drawn = () => {
            try {
              const b = fs.readFileSync(shot);
              return b.subarray(-8).toString("hex") === "49454e44ae426082" ? b : undefined;
            } catch {
              return undefined;
            }
          };
          const before = drawn()!;
          const from = 'tr("Reading")';
          const at = doc.getText().indexOf(from);
          assert.ok(at >= 0, `no ${from} in src/main.ts`);
          const edit = new vscode.WorkspaceEdit();
          edit.replace(doc.uri, new vscode.Range(doc.positionAt(at), doc.positionAt(at + from.length)), 'tr("My reading")');
          await vscode.workspace.applyEdit(edit);
          const t0 = Date.now();
          await doc.save();
          await until("the previews drawn again after the save", () => {
            const b = drawn();
            return b && !b.equals(before);
          });
          console.log(`KARIO-E2E time from save to the previews drawn again on ${targets.length} targets: ${Date.now() - t0} ms`);
          await vscode.commands.executeCommand("kario.launchConfig");
          const launch = JSON.parse(logic.stripComments(fs.readFileSync(path.join(ws, ".vscode", "launch.json"), "utf8")));
          assert.deepEqual(launch.configurations[0].outFiles, ["${workspaceFolder}/studio-tour/build/**/*.js"]);
          const tasks = JSON.parse(logic.stripComments(fs.readFileSync(path.join(ws, ".vscode", "tasks.json"), "utf8")));
          assert.equal(tasks.tasks[0].args.at(-1), "${workspaceFolder}/studio-tour");
          await debugTour(doc, launch.configurations[0], tasks.tasks[0].label);
        } finally {
          await cfg.update("previewDevices", undefined, W);
          await cfg.update("previewSkus", undefined, W);
        }
      },
    ],
  ];
  const failed: string[] = [];
  for (const [name, step] of steps) {
    try {
      await step();
      console.log(`KARIO-E2E ok   ${name}`);
    } catch (e) {
      failed.push(name);
      console.log(`KARIO-E2E FAIL ${name}: ${(e as Error).stack ?? e}`);
    }
  }
  if (failed.length) throw new Error(`failed: ${failed.join(", ")}`);
}
