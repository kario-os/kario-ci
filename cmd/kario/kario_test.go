package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/subproc/subproctest"
	"github.com/kario-os/kario/tools/prebuilt"
)

func newTestProject(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "My App")
	if err := newProject(dir, "", ""); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestNewBuildPackage(t *testing.T) {
	dir := newTestProject(t)
	for _, f := range []string{"manifest.json", "src/main.ts", "src/locale/zh-Hans.json", "test/main.test.ts", "tsconfig.json", ".gitignore",
		"types/kario/index.d.ts", "types/kario/ui.d.ts", "types/karioui/index.ts", "types/kariotest/index.ts"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("kario new wrote no %s", f)
		}
	}
	m, _, err := readManifest(dir)
	if err != nil || m.ID != "com.example.my_app" || m.Name != "My App" {
		t.Fatalf("manifest %+v %v", m, err)
	}
	if err := newProject(dir, "", ""); err == nil {
		t.Fatal("kario new wrote over a project")
	}
	if s := nextSteps("apps/My App", "My App", "com.example.my_app"); !strings.HasPrefix(s, "apps/My App: My App (com.example.my_app). Next:\n") ||
		!strings.Contains(s, "kario run -preview 127.0.0.1:8790 'apps/My App'") || !strings.Contains(s, "kario test 'apps/My App'\n") {
		t.Fatalf("next steps:\n%s", s)
	}

	r, err := build(dir, buildOptions{minify: true})
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "build")
	main, _ := os.ReadFile(filepath.Join(out, "main.js"))
	if r.dir != out || !strings.HasPrefix(string(main), "import") || !strings.Contains(string(main), `from"kario"`) ||
		strings.Contains(string(main), "@kario/ui") || strings.Contains(string(main), ": Screen") || strings.Join(r.locales, " ") != "es zh-Hans zh-Hant" {
		t.Fatalf("build %+v:\n%s", r, main)
	}
	if _, err := build(dir, buildOptions{}); err != nil {
		t.Fatalf("a second build over the first: %v", err)
	}

	store := t.TempDir()
	file := filepath.Join(t.TempDir(), "app.phoneapp")
	if _, err := packageApp(dir, packageOptions{out: file, devStore: store, name: "Dev"}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(file)
	p, err := pkg.Open(raw, pkg.LoadRoots(filepath.Join(store, "trust")))
	if err != nil {
		t.Fatal(err)
	}
	if err := jsrt.Check(jsrt.App{Runtime: jsrt.Runtime, Main: "main.js"}, p.Files, jsrt.FromData(p.Data)); err != nil || p.ID != "com.example.my_app" || p.Data["locale/zh-Hans.json"] == nil {
		t.Fatalf("package %s: %v %v", p.ID, err, p.Files)
	}
	if _, err := packageApp(out, packageOptions{out: file, devStore: store, name: "Dev"}); err != nil {
		t.Fatalf("packaging a built directory: %v", err)
	}
	_ = os.WriteFile(filepath.Join(out, "main.jsc"), []byte("KJSC"), 0o644)
	if _, err := packageApp(out, packageOptions{out: file, devStore: store, name: "Dev"}); err == nil || !strings.Contains(err.Error(), "bytecode") {
		t.Fatalf("bytecode packaged: %v", err)
	}
}

func TestBuildRefuses(t *testing.T) {
	for _, c := range []struct {
		name, want string
		fix        func(dir string)
	}{
		{"exec", `no "exec"`, func(dir string) {
			replace(t, dir, "manifest.json", `"main": "main.js",`, `"main": "main.js", "exec": "app",`)
		}},
		{"runtime", `"runtime": "js"`, func(dir string) { replace(t, dir, "manifest.json", `"runtime": "js",`, "") }},
		{"id", "reverse domain", func(dir string) { replace(t, dir, "manifest.json", `"com.example.my_app"`, `"notes"`) }},
		{"permission", "needs a purpose", func(dir string) { replace(t, dir, "manifest.json", `"permissions": []`, `"permissions": ["camera"]`) }},
		{"system permission", "not one an app can declare", func(dir string) {
			replace(t, dir, "manifest.json", `"permissions": []`, `"permissions": ["system"]`)
		}},
		{"privacy label", `"location" permission opens location`, func(dir string) {
			replace(t, dir, "manifest.json", `"permissions": []`,
				`"permissions": ["net", "location"], "purposes": {"location": "Nearby notes"}, "privacy": {}`)
		}},
		// What the installer or the store's review refuses, build does.
		{"intent label", `intent "pay"`, func(dir string) {
			replace(t, dir, "manifest.json", `"permissions": []`, `"permissions": [], "intents": [{"action": "pay", "label": "Pay with Notes"}]`)
		}},
		{"command label", `command "new"`, func(dir string) {
			replace(t, dir, "manifest.json", `"permissions": []`, `"permissions": [], "commands": [{"id": "new", "label": "A new note, written now"}]`)
		}},
		{"nfc card", `need the "nfc" permission`, func(dir string) {
			replace(t, dir, "manifest.json", `"permissions": []`,
				`"permissions": [], "nfc": [{"id": "bus", "category": "other", "description": "Bus card", "aids": ["A000000003101001"]}]`)
		}},
		{"se_aids", `need the "secure_element" permission`, func(dir string) {
			replace(t, dir, "manifest.json", `"permissions": []`, `"permissions": [], "se_aids": ["A000000003101001"]`)
		}},
		{"keepalive purpose", `"keepalive" needs a purpose`, func(dir string) {
			replace(t, dir, "manifest.json", `"permissions": []`, `"permissions": ["net", "keepalive"]`)
		}},
		{"link", `link "tel:"`, func(dir string) {
			replace(t, dir, "manifest.json", `"permissions": []`, `"permissions": [], "links": ["tel:"]`)
		}},
		{"link path", `link "https://pay.example.com/a/../b"`, func(dir string) {
			replace(t, dir, "manifest.json", `"permissions": []`, `"permissions": [], "links": ["https://pay.example.com/a/../b"]`)
		}},
		{"the system's word in a command label", `command "clean"`, func(dir string) {
			replace(t, dir, "manifest.json", `"permissions": []`, `"permissions": [], "commands": [{"id": "clean", "label": "System cleaner"}]`)
		}},
		{"node module", `Could not resolve "fs"`, func(dir string) {
			_ = os.WriteFile(filepath.Join(dir, "src", "main.ts"), []byte(`import * as fs from "fs"; fs.readFileSync("x");`), 0o644)
		}},
		{"language", "not a language the system offers", func(dir string) {
			_ = os.WriteFile(filepath.Join(dir, "src", "locale", "fr.json"), []byte(`{}`), 0o644)
		}},
		{"two catalogs", "keep one", func(dir string) { _ = os.MkdirAll(filepath.Join(dir, "locale"), 0o755) }},
	} {
		dir := newTestProject(t)
		c.fix(dir)
		if _, err := build(dir, buildOptions{}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	dir := newTestProject(t)
	other := t.TempDir()
	_ = os.WriteFile(filepath.Join(other, "notes.txt"), []byte("mine"), 0o644)
	if _, err := build(dir, buildOptions{out: other}); err == nil {
		t.Fatal("a build overwrote a directory that is not a build")
	}
}

func replace(t *testing.T, dir, file, old, new string) {
	t.Helper()
	p := filepath.Join(dir, file)
	raw, err := os.ReadFile(p)
	if err != nil || !strings.Contains(string(raw), old) {
		t.Fatalf("%s lacks %q", file, old)
	}
	writeWhole(t, dir, file, strings.Replace(string(raw), old, new, 1))
}

// writeWhole puts file in place at once, through a temporary file in the
// project's top directory, which watch does not look at: a watch polling
// every few milliseconds on a loaded machine saw os.WriteFile's truncated,
// empty file settle and built it (TestWatch).
func writeWhole(t *testing.T, dir, file, body string) {
	t.Helper()
	f, err := os.CreateTemp(dir, ".write-*")
	if err == nil {
		_, err = f.WriteString(body)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, file))
	}
	if err != nil {
		t.Fatal(err)
	}
}

// With kario-jsrt at hand, -bytecode writes main.jsc beside main.js.
func TestBuildBytecode(t *testing.T) {
	bin := prebuilt.JSRT(t)
	dir := newTestProject(t)
	r, err := build(dir, buildOptions{bytecode: true, jsrt: bin})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "build", "main.jsc"))
	if err != nil || r.bytecode != len(raw) || !strings.HasPrefix(string(raw), "KJSC") {
		t.Fatalf("bytecode %d: %v", r.bytecode, err)
	}
}

// -sourcemap writes main.js.map beside main.js, its sources relative to it,
// so a debugger finds src/main.ts; packages carry none.
func TestBuildSourceMap(t *testing.T) {
	dir := newTestProject(t)
	if _, err := build(dir, buildOptions{sourcemap: true}); err != nil {
		t.Fatal(err)
	}
	main, _ := os.ReadFile(filepath.Join(dir, "build", "main.js"))
	m, err := os.ReadFile(filepath.Join(dir, "build", "main.js.map"))
	if err != nil || !strings.Contains(string(m), `"../src/main.ts"`) || !strings.Contains(string(m), `kario-sdk:@kario/ui`) ||
		!strings.HasSuffix(strings.TrimSpace(string(main)), "//# sourceMappingURL=main.js.map") {
		t.Fatalf("source map %v:\n%.300s", err, m)
	}
	if _, err := build(dir, buildOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "build", "main.js.map")); err == nil {
		t.Fatal("a build without -sourcemap kept the map")
	}
}

// node is Node.js with synchronous module hooks, for kario run and test.
func node(t *testing.T) string {
	p, err := findNode("")
	if err != nil {
		t.Skip(err)
	}
	if out, err := exec.Command(p, "-e", `process.exit(typeof require("node:module").registerHooks === "function" ? 0 : 1)`).CombinedOutput(); err != nil {
		t.Skipf("node without module.registerHooks: %v %s", err, out)
	}
	return p
}

// kario test runs the template's tests against the fake Shell, and fails
// when one fails.
func TestKarioTest(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	replace(t, dir, "test/main.test.ts", `app.expect("Tapped 2 times")`, `app.expect("Tapped 3 times")`)
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err == nil || err.Error() != "tests failed" {
		t.Fatalf("a failing test: %v:\n%s", err, out)
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en", run: "outlives"}); err != nil {
		t.Fatalf("-run: %v:\n%s", err, out)
	}
	_ = os.RemoveAll(filepath.Join(dir, "test"))
	if _, err := testOutput(t, dir, testOptions{node: n}); err == nil || !strings.Contains(err.Error(), "no tests") {
		t.Fatalf("no tests: %v", err)
	}
}

// netApp is an app of the network: a WebSocket on start, an upload of a
// FormData through a Request, and one from a stream read back as one.
const netApp = `import * as kario from "kario";

const log: string[] = [];
const show = () =>
  kario.reset({
    id: "main",
    title: "Chat",
    body: log.map((text) => ({ kind: "text" as const, text })),
    actions: [
      { id: "upload", label: "Upload" },
      { id: "stream", label: "Stream" },
    ],
  });

kario.on("start", () => {
  const ws = new kario.WebSocket("wss://chat.example.com/live?room=1", ["chat.v2", "chat.v1"], { headers: { "X-Token": "t1" } });
  ws.onopen = () => {
    log.push("open " + ws.protocol);
    ws.send("hello");
    show();
  };
  ws.onmessage = (e) => {
    log.push(typeof e.data === "string" ? "got " + e.data : "bytes " + e.data.byteLength);
    if (e.data === "bye?") ws.close(1000, "done");
    show();
  };
  ws.onerror = (e) => {
    log.push("error " + e.message);
    show();
  };
  ws.onclose = (e) => {
    log.push("closed " + e.code + " " + e.wasClean);
    show();
  };
  show();
});

kario.on("action", async (e) => {
  if (e.action === "stream") {
    const enc = new TextEncoder();
    const body = ReadableStream.from(["a", "b", "c"].map((s) => enc.encode(s)));
    const res = await kario.fetch("https://api.example.com/log", { method: "PUT", body, duplex: "half" });
    let got = "";
    for await (const chunk of res.body!) got += new TextDecoder().decode(chunk);
    log.push("stream " + res.status + " " + got);
    show();
    return;
  }
  if (e.action !== "upload") return;
  const form = new kario.FormData();
  form.append("note", "hi");
  form.append("photo", new kario.Blob([new Uint8Array([1, 2, 3])], { type: "image/png" }), "p.png");
  const res = await kario.fetch(new kario.Request("https://api.example.com/upload", { method: "POST", body: form }));
  const body = (await res.json()) as { ok: boolean };
  log.push("upload " + res.status + " " + res.headers.get("x-id") + " " + res.headers["x-id"] + " " + body.ok + " " + (res instanceof kario.Response));
  show();
});
`

const netTests = `import { expectEqual, launch, test } from "@kario/test";

test("the app's WebSocket talks to the test's server", async () => {
  const app = await launch({ websocket: (req) => ({ protocol: req.protocols.includes("chat.v2") ? "chat.v2" : undefined }) });
  const ws = await app.websocket();
  expectEqual([ws.url, ws.protocols, ws.headers["x-token"]], ["wss://chat.example.com/live?room=1", ["chat.v2", "chat.v1"], "t1"], "the handshake");
  expectEqual(await ws.next(), "hello", "the app's first message");
  await app.wait("open chat.v2");
  ws.send("welcome");
  ws.send(new Uint8Array([1, 2, 3, 4]));
  ws.ping("p");
  await app.wait("bytes 4");
  app.expect("got welcome");
  ws.send("bye?");
  expectEqual(await ws.closed, { code: 1000, reason: "done", clean: true }, "the app's close");
  await app.wait("closed 1000 true");
  expectEqual(app.websockets.length, 1, "connections");
});

test("a refused handshake, a dropped connection, the server's close", async () => {
  const refused = await launch({ websocket: () => ({ status: 403 }) });
  await refused.wait("closed 1006 false");
  refused.expect("error ");
  const dropped = await launch();
  (await dropped.websocket()).drop();
  await dropped.wait("closed 1006 false");
  const app = await launch();
  const ws = await app.websocket();
  await ws.next();
  await ws.close(4001, "go away");
  await app.wait("closed 4001 true");
});

test("a FormData through a Request, and fetch's Response", async () => {
  const app = await launch({ fetch: () => ({ status: 201, headers: { "X-Id": "7", "Content-Type": "application/json" }, body: '{"ok":true}' }) });
  await app.choose("Upload");
  await app.wait("upload 201 7 7 true true");
  const req = app.fetches[0];
  const type = Object.entries(req.headers).find(([k]) => k.toLowerCase() === "content-type")?.[1] ?? "";
  const body = new TextDecoder().decode(req.body);
  if (req.method !== "POST" || !type.startsWith("multipart/form-data; boundary=") || !body.includes('name="photo"; filename="p.png"') || !body.includes("Content-Type: image/png"))
    throw new Error(req.method + " " + type + "\n" + body);
});

test("a body from a stream reaches the test whole, an answer's chunks come as a stream", async () => {
  const app = await launch({
    fetch: (req) => ({
      body: (async function* () {
        yield "x";
        yield new TextEncoder().encode(req.method);
      })(),
    }),
  });
  await app.choose("Stream");
  await app.wait("stream 200 xPUT");
  expectEqual(new TextDecoder().decode(app.fetches[0].body), "abc", "the body that went");
});
`

// kario test plays the server for an app's WebSocket (the handshake's
// URL, protocols and headers; messages both ways, a ping, closes from
// either side, a refused handshake, a dropped connection), hands a
// FormData body over as multipart and a body from a stream as its bytes,
// with fetch's answer a Response.
func TestKarioTestNetwork(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	replace(t, dir, "manifest.json", `"permissions": []`, `"permissions": ["net"]`)
	if err := os.WriteFile(filepath.Join(dir, "src", "main.ts"), []byte(netApp), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(dir, "test", "main.test.ts"))
	if err := os.WriteFile(filepath.Join(dir, "test", "net.test.ts"), []byte(netTests), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
}

// dbApp keeps notes in kario.db: Add commits one, Fail rolls one back.
const dbApp = `import * as kario from "kario";

let notes: string[] = [];
const show = () =>
  kario.reset({
    id: "main",
    title: "Notes",
    body: [{ kind: "text" as const, text: notes.length + " notes" }, ...notes.map((text) => ({ kind: "text" as const, text }))],
    actions: [
      { id: "add", label: "Add" },
      { id: "fail", label: "Fail" },
    ],
  });

async function load() {
  await kario.db.exec("CREATE TABLE IF NOT EXISTS n(t TEXT)");
  notes = (await kario.db.all("SELECT t FROM n ORDER BY rowid")).map((r) => String(r.t));
  show();
}

kario.on("start", () => {
  show();
  load();
});

kario.on("action", async (e) => {
  if (e.action === "add") await kario.db.run("INSERT INTO n VALUES (?)", "note " + (notes.length + 1));
  if (e.action === "fail")
    await kario.db
      .transaction(async (tx) => {
        await tx.run("INSERT INTO n VALUES ('lost')");
        throw new Error("given up");
      })
      .catch(() => {});
  await load();
});
`

const dbTests = `import { launch, test } from "@kario/test";

test("notes outlive a relaunch, a rolled back one does not", async () => {
  const app = await launch();
  app.expect("0 notes");
  await app.choose("Add");
  await app.choose("Add");
  await app.choose("Fail");
  app.expect("2 notes");
  const again = await app.relaunch();
  again.expect("2 notes");
  again.expect("note 2");
  again.expectGone("lost");
});

test("each launch starts with a database of its own", async () => {
  (await launch()).expect("0 notes");
});
`

// Under kario test an app's database is node:sqlite on a worker thread, a
// file of its own a launch: the driver waits for its work as for the
// app's handlers, a relaunch finds what the process before it committed,
// and another launch starts empty.
func TestKarioTestDB(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	if err := os.WriteFile(filepath.Join(dir, "src", "main.ts"), []byte(dbApp), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(dir, "test", "main.test.ts"))
	if err := os.WriteFile(filepath.Join(dir, "test", "db.test.ts"), []byte(dbTests), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
}

const cacheApp = `import * as kario from "kario";

async function show() {
  const n = (await kario.cache.list()).length;
  const first = await kario.cache.get("pic0");
  const head = first ? Array.from(first.readAll()).join(",") : "none";
  first?.close();
  kario.reset({
    id: "main",
    title: "Pictures",
    body: [{ kind: "text", text: n + " cached, first " + head }],
    actions: [
      { id: "add", label: "Add" },
      { id: "drop", label: "Drop" },
    ],
  });
}

kario.on("start", () => {
  show();
});

kario.on("action", async (e) => {
  const n = (await kario.cache.list()).length;
  if (e.action === "add") await kario.cache.put("pic" + n, new Uint8Array([n, n + 1, n + 2]));
  if (e.action === "drop") await kario.cache.delete("pic0");
  await show();
});
`

const cacheTests = `import { launch, test } from "@kario/test";

test("cached pictures outlive a relaunch", async () => {
  const app = await launch();
  app.expect("0 cached, first none");
  await app.choose("Add");
  await app.choose("Add");
  app.expect("2 cached, first 0,1,2");
  const again = await app.relaunch();
  again.expect("2 cached, first 0,1,2");
  await again.choose("Drop");
  again.expect("1 cached, first none");
});

test("each launch starts with a cache of its own", async () => {
  (await launch()).expect("0 cached, first none");
});
`

// Under kario test an app's cache works on its database's thread, a
// directory of its own a launch: the driver waits for its work, a
// relaunch finds what the process before it put, another launch starts
// empty.
func TestKarioTestCache(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	if err := os.WriteFile(filepath.Join(dir, "src", "main.ts"), []byte(cacheApp), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(dir, "test", "main.test.ts"))
	if err := os.WriteFile(filepath.Join(dir, "test", "cache.test.ts"), []byte(cacheTests), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
}

// zoneApp shows noon UTC on the phone's clock.
const zoneApp = `import * as kario from "kario";

kario.on("start", () =>
  kario.reset({ id: "main", title: "Clock", body: [{ kind: "text", text: "noon UTC is " + new Date(Date.UTC(2026, 0, 15, 12)).getHours() + ":00 here" }] }),
);
`

const zoneUTCTest = `import { launch, test } from "@kario/test";

test("the phone is in UTC", async () => {
  (await launch()).expect("noon UTC is 12:00 here");
});
`

const zoneAppTests = `import { launch, phoneZone, test } from "@kario/test";

test("the phone is in UTC", async () => {
  (await launch()).expect("noon UTC is 12:00 here");
});

test("an app starts in the phone's zone", async () => {
  phoneZone("America/New_York");
  (await launch()).expect("noon UTC is 7:00 here");
});
`

const tokyoTests = `import { expectEqual, phoneZone, test } from "@kario/test";

phoneZone("Asia/Tokyo");
const noon = Date.UTC(2026, 0, 15, 12);
const atLoad = new Date(noon).getHours();

test("a file's zone holds for its code and its tests", () => {
  expectEqual([atLoad, new Date(noon).getHours()], [21, 21], "noon UTC in Tokyo");
  phoneZone("America/New_York");
  expectEqual(new Date(noon).getHours(), 7, "noon UTC in New York");
});

test("each test starts in its file's zone", () => {
  expectEqual(new Date(noon).getHours(), 21, "noon UTC in Tokyo");
});
`

const utcTests = `import { expectEqual, test } from "@kario/test";

const atLoad = new Date(Date.UTC(2026, 0, 15, 12)).getHours();

test("a file that sets no zone is in UTC, whatever the one before it set", () => {
  expectEqual(atLoad, 12, "noon UTC as the file loads");
});
`

// kario test's phone is in UTC, whatever the machine's zone, or in the
// zone a test file sets (phoneZone): the file's code and its tests run in
// it, an app starts in it, and each test starts in its own file's zone,
// whatever the others set.
func TestKarioTestZone(t *testing.T) {
	n := node(t)
	t.Setenv("TZ", "Asia/Shanghai")
	dir := newTestProject(t)
	write := func(name, src string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("src/main.ts", zoneApp)
	_ = os.Remove(filepath.Join(dir, "test", "main.test.ts"))
	write("test/app.test.ts", zoneUTCTest)
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil {
		t.Fatalf("on a machine in Shanghai: %v:\n%s", err, out)
	}
	write("test/app.test.ts", zoneAppTests)
	write("test/tokyo.test.ts", tokyoTests)
	write("test/utc.test.ts", utcTests)
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
}

const clockApp = `import * as kario from "kario";

kario.on("start", () =>
  kario.reset({ id: "main", title: "Clock", body: [{ kind: "text", text: "started " + new Date().toISOString().slice(0, 16) + ", " + new Date(Date.now()).toISOString().slice(0, 16) }] }),
);
`

const clockTests = `import { expectEqual, launch, phoneTime, test } from "@kario/test";

const early = new Date(0);
const at = Date.UTC(2031, 2, 1, 6, 30);
phoneTime(at);
const atLoad = Date.now();

test("a file's clock holds for its code, its tests and the app", async () => {
  if (atLoad < at || atLoad > at + 30000) throw new Error("Date.now() as the file loads is " + (atLoad - at) + " ms from the phone's time");
  if (Date.now() < atLoad) throw new Error("the phone's clock went back");
  expectEqual(new Date().toISOString().slice(0, 16), "2031-03-01T06:30", "new Date()");
  expectEqual(Date().slice(0, 15), "Sat Mar 01 2031", "Date()");
  expectEqual([new Date(0).getTime(), Date.UTC(2031, 2, 1, 6, 30), Date.parse("2031-03-01T06:30:00Z")], [0, at, at], "dates given");
  expectEqual([early instanceof Date, new Date() instanceof Date, Object.prototype.toString.call(new Date())], [true, true, "[object Date]"], "Date's objects");
  (await launch()).expect("started 2031-03-01T06:30, 2031-03-01T06:30");
  phoneTime(Date.UTC(2040, 0, 1));
  expectEqual(new Date().getUTCFullYear(), 2040, "the year after phoneTime in a case");
});

test("each test starts on its file's clock", () => {
  expectEqual(new Date().toISOString().slice(0, 16), "2031-03-01T06:30", "new Date()");
});
`

const machineClockTests = `import { test } from "@kario/test";

test("a file that sets no clock has the machine's", () => {
  const machine = performance.timeOrigin + performance.now();
  if (Math.abs(Date.now() - machine) > 60000) throw new Error("Date.now() is " + (Date.now() - machine) + " ms from the machine's clock");
  if (Math.abs(new Date().getTime() - machine) > 60000) throw new Error("new Date() is " + (new Date().getTime() - machine) + " ms from the machine's clock");
});
`

// kario test's phone runs on the developer machine's clock, or from the
// instant a test file sets (phoneTime): the file's code and its tests, and
// the apps they start, read it through Date.now(), new Date() and Date();
// each test starts on its own file's clock, whatever another test set.
func TestKarioTestClock(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	write := func(name, src string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("src/main.ts", clockApp)
	_ = os.Remove(filepath.Join(dir, "test", "main.test.ts"))
	write("test/clock.test.ts", clockTests)
	write("test/machine.test.ts", machineClockTests)
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
}

// tapApp counts taps; started with "tick" it also runs a clock, which it
// stops only after two minutes.
const tapApp = `import * as kario from "kario";

let taps = 0;
let ticks = 0;
const show = () =>
  kario.reset({ id: "main", title: "Taps", body: [{ kind: "text", text: "taps " + taps + ", ticks " + ticks }], actions: [{ id: "tap", label: "Tap" }] });

kario.on("start", (arg) => {
  if (arg === "tick") {
    const clock = setInterval(() => {
      ticks++;
      show();
    }, 10);
    setTimeout(() => clearInterval(clock), 120000);
  }
  show();
});

kario.on("action", (e) => {
  if (e.action === "tap") taps++;
  show();
});
`

const tapFirstFile = `import { launch, test } from "@kario/test";

test("a: its own app", async () => {
  const app = await launch();
  await app.choose("Tap");
  await new Promise((r) => setTimeout(r, 300));
  app.expect("taps 1,");
});
`

const tapTwiceFile = `import { launch, test } from "@kario/test";

test("b: a file that launches twice has two apps", async () => {
  const one = await launch();
  await one.choose("Tap");
  const two = await launch();
  two.expect("taps 0,");
  await two.choose("Tap");
  await two.choose("Tap");
  one.expect("taps 1,");
  two.expect("taps 2,");
});
`

const tapLastFile = `import { launch, test } from "@kario/test";

test("c: the last file's app starts afresh", async () => {
  if ((globalThis as { leaked?: string }).leaked) throw new Error("a's global reached c");
  (await launch()).expect("taps 0, ticks 0");
});
`

const tapFailingFile = `import { launch, test } from "@kario/test";

(globalThis as { leaked?: string }).leaked = "a";

test("a: fails with its app still running", async () => {
  const app = await launch();
  await app.choose("Tap");
  app.expect("taps 2,");
});
`

const tapBrokenFile = `import { launch } from "@kario/test";

await launch();
throw new Error("b breaks as it loads");
`

const tapClockFile = `import { launch, test } from "@kario/test";

test("its app's clock outlives the test", async () => {
  await (await launch({ arg: "tick" })).wait("ticks 3");
});
`

// testOutput is kario test's error and what it printed. One that has not
// ended shortly before the test's deadline (testLimit) is stopped, and is
// an error: a busy machine fails only a kario test that hangs.
func testOutput(t *testing.T, dir string, o testOptions) (string, error) {
	t.Helper()
	return testOutputUntil(t, dir, o, time.After(testLimit(t)))
}

// testLimit leaves the test the time to report what kario test printed
// before the test binary's deadline ends it, printing only stacks.
func testLimit(t *testing.T) time.Duration {
	if d, ok := t.Deadline(); ok {
		left := time.Until(d)
		return max(left-30*time.Second, left/2)
	}
	return 10 * time.Minute
}

// testOutputUntil is testOutput with a limit of the caller's: kario test
// still running then is stopped, and has ended (node and what it started
// killed) when testOutputUntil returns.
func testOutputUntil(t *testing.T, dir string, o testOptions, limit <-chan time.Time) (string, error) {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	stop := make(chan struct{})
	o.stdout, o.stderr, o.stop = f, f, stop
	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- testApp(dir, o) }()
	select {
	case err = <-done:
	case <-limit:
		close(stop)
		<-done
		err = fmt.Errorf("kario test has not ended after %v: stopped", time.Since(start).Round(time.Second))
	}
	out, _ := os.ReadFile(f.Name())
	return string(out), err
}

// A kario test that has not ended in time is stopped: node and the
// processes it started (one per test file) are gone when testOutput
// returns, and it never touched this process's os.Stdout and os.Stderr.
// testOutput used to swap them for its file and, on its limit, put them
// back and return while testApp's goroutine still read them and node
// still ran: under -race, a data race.
func TestKarioTestStoppedOnTime(t *testing.T) {
	dir := newTestProject(t)
	tmp := t.TempDir()
	pids, node := filepath.Join(tmp, "pids"), filepath.Join(tmp, "node")
	// This node starts a process, as node --test does for each file; both
	// write their pids, node after its output, and never end.
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo v22.15.0; exit; fi\n" +
		"sh -c 'echo $$ >> \"$0\"; exec sleep 600' '" + pids + "' &\n" +
		"echo node runs\necho $$ >> '" + pids + "'\nexec sleep 600\n"
	if err := os.WriteFile(node, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	running := func() []int {
		raw, _ := os.ReadFile(pids)
		var out []int
		for _, f := range strings.Fields(string(raw)) {
			if pid, err := strconv.Atoi(f); err == nil {
				out = append(out, pid)
			}
		}
		return out
	}
	t.Cleanup(func() {
		for _, pid := range running() {
			if subproctest.Alive(pid) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	limit, ctx := make(chan time.Time), t.Context()
	go func() {
		for len(running()) < 2 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
		close(limit)
	}()
	out, err := testOutputUntil(t, dir, testOptions{node: node, lang: "en"}, limit)
	if err == nil || !strings.Contains(err.Error(), "has not ended") || !strings.Contains(out, "node runs\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
	for _, pid := range running() {
		if !subproctest.Gone(pid, 10*time.Second) {
			t.Errorf("pid %d, started by kario test's node, outlived it", pid)
		}
	}
}

// Each test file has its own app and fake Shell, however many it launches
// and in whatever order the files finish: each runs in its own process,
// reported in the files' order, and one file's failure (a case that fails
// with its app running, a global it sets, a file that breaks as it loads)
// does not reach the next. A file's process ends with its tests, though its
// app's clock still runs. Under -inspect one process runs them all.
func TestKarioTestFiles(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	if err := os.WriteFile(filepath.Join(dir, "src", "main.ts"), []byte(tapApp), 0o644); err != nil {
		t.Fatal(err)
	}
	files := func(t *testing.T, srcs ...string) {
		_ = os.RemoveAll(filepath.Join(dir, "test"))
		_ = os.Mkdir(filepath.Join(dir, "test"), 0o755)
		for i := 0; i < len(srcs); i += 2 {
			if err := os.WriteFile(filepath.Join(dir, "test", srcs[i]), []byte(srcs[i+1]), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Run("in order", func(t *testing.T) {
		files(t, "a.test.ts", tapFirstFile, "b[2].test.ts", tapTwiceFile, "c.test.ts", tapLastFile)
		out, err := testOutput(t, dir, testOptions{node: n, lang: "en"})
		if err != nil {
			t.Fatalf("%v:\n%s", err, out)
		}
		a, b, c := strings.Index(out, "✔ a: its own app"), strings.Index(out, "✔ b: a file that launches twice"), strings.Index(out, "✔ c: the last file's app")
		if a < 0 || b < a || c < b || !strings.Contains(out, "ℹ pass 3\n") {
			t.Fatalf("the files' cases, in order:\n%s", out)
		}
	})
	t.Run("a failing file", func(t *testing.T) {
		files(t, "a.test.ts", tapFailingFile, "b[2].test.ts", tapBrokenFile, "c.test.ts", tapLastFile)
		out, err := testOutput(t, dir, testOptions{node: n, lang: "en"})
		if err == nil || err.Error() != "tests failed" {
			t.Fatalf("%v:\n%s", err, out)
		}
		if !strings.Contains(out, "✖ a: fails with its app still running") || !strings.Contains(out, "b breaks as it loads") ||
			!strings.Contains(out, "✔ c: the last file's app starts afresh") || !strings.Contains(out, "ℹ pass 1\n") {
			t.Fatalf("the files after a failing one:\n%s", out)
		}
	})
	t.Run("a clock", func(t *testing.T) {
		files(t, "clock.test.ts", tapClockFile)
		if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 1\n") {
			t.Fatalf("%v:\n%s", err, out)
		}
	})
	t.Run("-inspect", func(t *testing.T) {
		// This node leaves the inspector out, so that nothing waits for a debugger.
		args := filepath.Join(t.TempDir(), "args")
		wrap := filepath.Join(t.TempDir(), "node")
		script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + args + "'\nfor a; do\n\tshift\n\t[ \"$a\" = --inspect-brk ] || set -- \"$@\" \"$a\"\ndone\nexec '" + n + "' \"$@\"\n"
		if err := os.WriteFile(wrap, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		files(t, "a.test.ts", tapFirstFile, "b[2].test.ts", tapTwiceFile, "c.test.ts", tapLastFile)
		out, err := testOutput(t, dir, testOptions{node: wrap, lang: "en", inspect: true})
		raw, _ := os.ReadFile(args)
		given := strings.Fields(string(raw))
		if err != nil || !strings.Contains(out, "ℹ pass 3\n") || len(given) < 2 || given[len(given)-2] != "--inspect-brk" || given[0] != "--max-http-header-size=65536" {
			t.Fatalf("%v, node %q:\n%s", err, given, out)
		}
	})
}

// kario run hands the Shell the app and, under Node.js, the runner.
func TestRunArgs(t *testing.T) {
	o := runOptions{inspect: "127.0.0.1:9229", brk: true, device: "bar-t9", preview: "127.0.0.1:8790"}
	runner := nodeRunner("/n/node", "/rt", o)
	if strings.Join(runner, " ") != "/n/node --max-http-header-size=65536 --enable-source-maps --inspect-brk=127.0.0.1:9229 /rt/run.mjs" {
		t.Fatalf("runner %q", runner)
	}
	args := shellArgs("/w/a/build", runner, "/p/phone-paint", o)
	want := `--dev-app /w/a/build --dev-runner ["/n/node","--max-http-header-size=65536","--enable-source-maps","--inspect-brk=127.0.0.1:9229","/rt/run.mjs"] --device bar-t9 --gui /p/phone-paint --preview 127.0.0.1:8790`
	if strings.Join(args, " ") != want {
		t.Fatalf("args %q", args)
	}
	if args := shellArgs("/w/a/build", nil, "", runOptions{}); strings.Join(args, " ") != "--dev-app /w/a/build" {
		t.Fatalf("jsrt args %q", args)
	}
	if args := shellArgs("/w/a/build", nil, "", runOptions{simDir: "/t/sim"}); strings.Join(args, " ") != "--dev-app /w/a/build --sim-dir /t/sim" {
		t.Fatalf("-sim-dir args %q", args)
	}
	if _, err := findShell(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("a -shell that is not there")
	}
	if err := runApp(newTestProject(t), runOptions{engine: "v8"}); err == nil || !strings.Contains(err.Error(), "node or jsrt") {
		t.Fatalf("engine: %v", err)
	}
}

// In make build's layout kario finds the staged Shell (build/usr/bin), not
// the program go build also leaves beside it.
func TestLookShell(t *testing.T) {
	t.Setenv("KARIO_SHELL", "")
	root := t.TempDir()
	exe := filepath.Join(root, "build", "bin", "kario")
	staged := filepath.Join(root, "build", "usr", "bin", "phone-shell")
	beside := filepath.Join(root, "build", "bin", "phone-shell")
	for _, p := range []string{exe, beside, staged} {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, nil, 0o755)
	}
	if got, err := lookShell("", exe); err != nil || filepath.Clean(got) != staged {
		t.Fatalf("make build's layout: %s %v", got, err)
	}
	_ = os.Remove(staged)
	if got, err := lookShell("", exe); err != nil || got != beside {
		t.Fatalf("beside kario: %s %v", got, err)
	}
	if got, err := lookShell(staged, exe); err == nil {
		t.Fatalf("a -shell that is not there: %s", got)
	}
}

// Node.js older than 22.15 is refused with the version it is, not left to
// fail on the runtime's flags.
func TestFindNodeVersion(t *testing.T) {
	t.Setenv("KARIO_NODE", "")
	dir := t.TempDir()
	fake := func(name, version string) string {
		p := filepath.Join(dir, name)
		_ = os.WriteFile(p, []byte("#!/bin/sh\necho "+version+"\n"), 0o755)
		return p
	}
	if _, err := findNode(fake("node18", "v18.0.0")); err == nil || !strings.Contains(err.Error(), "is Node.js v18.0.0: apps run on Node.js 22.15 or newer") {
		t.Fatalf("Node.js 18: %v", err)
	}
	for _, v := range []string{"v22.15.0", "v24.14.0"} {
		if p, err := findNode(fake("node-"+v, v)); err != nil || p == "" {
			t.Fatalf("Node.js %s: %v", v, err)
		}
	}
	t.Setenv("KARIO_NODE", fake("node22", "v22.14.1"))
	if _, err := findNode(""); err == nil {
		t.Fatal("$KARIO_NODE 22.14")
	}
	for v, want := range map[string]bool{"v22.15.0": true, "v23.0.0": true, "v22.9.0": false, "v8.0.0": false, "22.15.0": false} {
		if nodeAtLeast(v, 22, 15) != want {
			t.Errorf("%s: %v", v, !want)
		}
	}
}

// kario run takes an app written in C, C++, Rust or Go as it is: a
// manifest with "exec" and the program built beside it.
func TestNativeProgram(t *testing.T) {
	if p, err := nativeProgram(newTestProject(t)); err != nil || p != "" {
		t.Fatalf("a TypeScript project: %q %v", p, err)
	}
	dir := t.TempDir()
	app := func(manifest string) {
		_ = os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o644)
	}
	app(`{"id": "com.example.hello", "name": "Hello", "exec": "hello"}`)
	if _, err := nativeProgram(dir); err == nil || !strings.Contains(err.Error(), "build the app's program first") {
		t.Fatalf("not built: %v", err)
	}
	_ = os.WriteFile(filepath.Join(dir, "hello"), []byte("source"), 0o644)
	if _, err := nativeProgram(dir); err == nil || !strings.Contains(err.Error(), "not an executable program") {
		t.Fatalf("not executable: %v", err)
	}
	_ = os.Chmod(filepath.Join(dir, "hello"), 0o755)
	if p, err := nativeProgram(dir); err != nil || p != filepath.Join(dir, "hello") {
		t.Fatalf("built: %q %v", p, err)
	}
	for _, c := range []struct{ manifest, want string }{
		{`{"id": "com.example.hello", "name": "Hello", "exec": "bin/hello"}`, "a program beside manifest.json"},
		{`{"id": "hello", "name": "Hello", "exec": "hello"}`, "reverse domain"},
		{`{"id": "com.example.hello", "exec": "hello"}`, "needs a name"},
	} {
		app(c.manifest)
		if _, err := nativeProgram(dir); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.manifest, err, c.want)
		}
	}
	app(`{"id": "com.example.hello", "name": "Hello", "exec": "hello"}`)
	for _, c := range []struct {
		o    runOptions
		want string
	}{
		{runOptions{engine: "jsrt"}, "-engine"},
		{runOptions{engine: "node", inspect: "127.0.0.1:9229"}, "gdb -p"},
		{runOptions{engine: "node", preview: "127.0.0.1:0", watch: true}, "-watch"},
		{runOptions{engine: "node", native: dir}, "-native"},
	} {
		if err := runApp(dir, c.o); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.o, err, c.want)
		}
	}
}

// kario run of a Go app on the developer machine's Shell: not built, its
// own program started from its directory; the timeline has its pages. The
// Shell keeps its run and state directories under -sim-dir, apart from
// every other kario run on the machine.
func TestRunNativeApp(t *testing.T) {
	shell, paint := stagedShell(t)
	dir := filepath.Join(t.TempDir(), "notes")
	if msg, err := exec.Command("go", "build", "-o", filepath.Join(dir, "notes"), "../../examples/notes").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, msg)
	}
	_ = os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"id": "com.example.gonotes", "name": "Go notes", "exec": "notes"}`), 0o644)
	file := filepath.Join(t.TempDir(), "trace.json")
	addr := freeAddr(t)
	sim := t.TempDir()
	done := make(chan error, 1)
	go func() {
		done <- runApp(dir, runOptions{engine: "node", shell: shell, gui: paint, preview: addr, profile: file, device: "bar-t9", simDir: sim})
	}()
	up := false
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end) && !up; time.Sleep(100 * time.Millisecond) {
		if r, err := http.Get("http://" + addr + "/"); err == nil {
			r.Body.Close()
			up = true
		}
	}
	if !up {
		t.Fatal("the preview did not come up")
	}
	time.Sleep(3 * time.Second)
	_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("kario run did not stop")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var tf struct {
		TraceEvents []struct{ Name, Cat, Ph string } `json:"traceEvents"`
		OtherData   map[string]string                `json:"otherData"`
	}
	if err := json.Unmarshal(raw, &tf); err != nil {
		t.Fatal(err)
	}
	reset := false
	for _, e := range tf.TraceEvents {
		reset = reset || e.Ph == "X" && e.Cat == "page" && strings.HasPrefix(e.Name, "reset")
	}
	if !reset || tf.OtherData["app"] != "com.example.gonotes" || tf.OtherData["engine"] != "native" {
		t.Fatalf("the app's page in the trace: %v %v", reset, tf.OtherData)
	}
	if _, err := os.Stat(filepath.Join(dir, "build")); err == nil {
		t.Fatal("kario run built a native app")
	}
	for _, f := range []string{"run/shell.log", "run/phone-keystored.log", "state"} {
		if _, err := os.Stat(filepath.Join(sim, f)); err != nil {
			t.Errorf("the Shell's %s is not under -sim-dir: %v", f, err)
		}
	}
}

// The Shell kario run starts ends with kario, killed too: kario killed by
// hand, or a test of this package killed while it ran, left the Shell
// running with its preview's port.
func TestRunShellEndsWithKario(t *testing.T) {
	dir := os.Getenv("STANDIN_DIR")
	if subproctest.Child(t) {
		t.Fatal(runApp(dir, runOptions{engine: "node", shell: filepath.Join(dir, "phone-shell")}))
	}
	dir = t.TempDir()
	for name, body := range map[string]string{
		"manifest.json": `{"id": "com.example.native", "name": "Native", "exec": "app"}`,
		"app":           "#!/bin/sh\n",
		"phone-shell":   subproctest.StandIn,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if pid := subproctest.Survivor(t, "STANDIN_DIR="+dir); pid != 0 {
		t.Fatalf("the Shell (pid %d) outlived kario", pid)
	}
}

// -watch builds the app again when a source changes and asks for a reload;
// a build that fails asks for none, the next good one does.
func TestWatch(t *testing.T) {
	if err := runApp(newTestProject(t), runOptions{engine: "node", watch: true}); err == nil || !strings.Contains(err.Error(), "-watch needs -preview") {
		t.Fatalf("-watch without -preview: %v", err)
	}
	dir := newTestProject(t)
	out := filepath.Join(t.TempDir(), "build")
	if _, err := build(dir, buildOptions{out: out}); err != nil {
		t.Fatal(err)
	}
	reloads, stop, ended := make(chan bool, 4), make(chan struct{}), make(chan struct{})
	// A build under way when the test ends still writes into out.
	defer func() {
		close(stop)
		select {
		case <-ended:
		case <-time.After(time.Minute):
			t.Error("the watcher still building a minute after the test")
		}
	}()
	last := snapshot(dir)
	go func() {
		defer close(ended)
		watch(dir, last, buildOptions{out: out, quiet: true}, 20*time.Millisecond, func() {
			select {
			case reloads <- true:
			case <-stop:
			}
		}, stop)
	}()
	// A build takes seconds on a busy machine: a reload is waited for, and
	// a failed build given a second to ask for one.
	wait := func(want bool) {
		t.Helper()
		limit := time.Second
		if want {
			limit = time.Minute
		}
		select {
		case <-reloads:
			if !want {
				t.Fatal("a reload after a failed build")
			}
		case <-time.After(limit):
			if want {
				t.Fatal("no reload in a minute")
			}
		}
	}
	replace(t, dir, "src/main.ts", "Tapped", "Pressed")
	wait(true)
	if main, _ := os.ReadFile(filepath.Join(out, "main.js")); !strings.Contains(string(main), "Pressed") {
		t.Fatal("main.js was not built again")
	}
	// Each tree on the way to the broken build fails too: the import of a
	// module not there yet, then the module with its error.
	replace(t, dir, "src/main.ts", `import {`, `import "./broken";`+"\nimport {")
	writeWhole(t, dir, "src/broken.ts", "export const x = ;")
	wait(false)
	writeWhole(t, dir, "src/broken.ts", "export const x = 1;")
	wait(true)
}

// kario publish posts the package to the store's submissions and reports
// what the review said, or the store's error.
func TestPublish(t *testing.T) {
	file := filepath.Join(t.TempDir(), "app.phoneapp")
	_ = os.WriteFile(file, []byte("signed package"), 0o644)
	var got struct{ path, query, body string }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got.path, got.query, got.body = r.URL.Path, r.URL.RawQuery, string(raw)
		if string(raw) != "signed package" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":"not signed by a developer this store certified"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"review","entry":{"id":"com.example.notes","version":"1.0"}}`))
	}))
	defer srv.Close()
	s, err := publish(file, publishOptions{store: srv.URL + "/", rollout: 10})
	if err != nil || s.Status != "review" || s.Entry.ID != "com.example.notes" || got.path != "/v1/submissions" || got.query != "rollout=10" {
		t.Fatalf("%+v %v %+v", s, err, got)
	}
	if _, err := publish(file, publishOptions{store: srv.URL, rollout: 100}); err != nil || got.query != "" {
		t.Fatalf("full rollout: %v %q", err, got.query)
	}
	_ = os.WriteFile(file, []byte("tampered"), 0o644)
	if _, err := publish(file, publishOptions{store: srv.URL, rollout: 100}); err == nil || err.Error() != "store: not signed by a developer this store certified" {
		t.Fatalf("refused: %v", err)
	}
	if _, err := publish(file, publishOptions{rollout: 100}); err == nil {
		t.Fatal("no store")
	}
}

// The TypeScript apps in this tree pass their own tests: the system's
// calculator and calendar, the tutorial's sample, the native module's
// sample (its library built for this machine), Kario Studio's example,
// whose previews evaluate too, the keepalive WebSocket's sample, the
// in-app purchases' sample and the call sample (relative paths, as make
// runs it).
func TestRepoApps(t *testing.T) {
	n := node(t)
	native := ""
	if jsrt.HostArch() != "" {
		native = t.TempDir()
		buildExampleModule(t, native)
	}
	for _, dir := range []string{"../../apps/calc", "../../apps/calendar", "../../examples/karioui-notes", "../../examples/imgproc", "../../examples/studio-tour", "../../examples/keepalive-ts", "../../examples/gems", "../../examples/hello-ts", "../../examples/call-ts"} {
		if out, err := testOutput(t, dir, testOptions{node: n, lang: "en", native: native}); err != nil {
			t.Errorf("%s: %v:\n%s", dir, err, out)
		}
		if _, err := build(dir, buildOptions{out: filepath.Join(t.TempDir(), "app"), minify: true, native: native}); err != nil {
			t.Errorf("%s: %v", dir, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "src", "previews.ts")); err != nil {
			continue
		}
		if _, err := projectPreviews(t, n, dir, native); err != nil {
			t.Errorf("%s: %v", dir, err)
		}
	}
}

// projectPreviews evaluates the previews of the project in dir as kario
// preview does, without the Shell; each must give a page.
func projectPreviews(t *testing.T, n, dir, native string) ([]previewScreen, error) {
	out := t.TempDir()
	app, bundle, rt := filepath.Join(out, "app"), filepath.Join(out, "preview.mjs"), filepath.Join(out, "rt")
	_, err := build(dir, buildOptions{out: app, quiet: true, native: native})
	if err == nil {
		err = bundlePreviews(dir, bundle)
	}
	if err == nil {
		err = writeNode(rt)
	}
	var screens []previewScreen
	if err == nil {
		screens, err = evalPreviews(n, rt, bundle, app, "en")
	}
	if err != nil || len(screens) == 0 {
		return nil, fmt.Errorf("previews: %v %+v", err, screens)
	}
	for _, s := range screens {
		if s.Error != "" || s.Screen == nil {
			return nil, fmt.Errorf("preview %s: %q", s.Name, s.Error)
		}
	}
	return screens, nil
}
