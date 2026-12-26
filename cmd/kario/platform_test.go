package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// kario new writes the SDK's platform level as the project's min_platform
// (a JSON number); manifest check takes no level the SDK does not know.
func TestTemplateMinPlatform(t *testing.T) {
	dir := newTestProject(t)
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if got := string(m["min_platform"]); got != strconv.Itoa(ui.PlatformLevel) {
		t.Fatalf("min_platform %s, want %d:\n%s", got, ui.PlatformLevel, raw)
	}
	rep, err := checkManifest(dir, "", false, nil)
	if err != nil || !rep.OK || rep.Schema.PlatformLevel != ui.PlatformLevel {
		t.Fatalf("the template: %v %+v", err, rep)
	}
	for _, level := range []int{ui.PlatformLevel + 1, -1} {
		bad := `{"id": "com.example.notes", "name": "Notes", "runtime": "js", "min_platform": ` + strconv.Itoa(level) + `}`
		var out bytes.Buffer
		if err := manifestCommand("-", "", false, false, strings.NewReader(bad), &out); !errors.Is(err, errSilent) || !strings.Contains(out.String(), "min_platform") {
			t.Errorf("min_platform %d: %v %s", level, err, out.String())
		}
	}
}

// The capability versions a manifest needs are ones the SDK knows, of a
// level its min_platform reaches; the problem is the field's.
func TestManifestCapabilities(t *testing.T) {
	check := func(minPlatform int, caps string) []problem {
		t.Helper()
		m := `{"id": "com.example.music", "name": "Music", "runtime": "js", "min_platform": ` + strconv.Itoa(minPlatform) + `, "capabilities": ` + caps + `}`
		var out bytes.Buffer
		err := manifestCommand("-", "", true, false, strings.NewReader(m), &out)
		var rep manifestReport
		if json.Unmarshal(out.Bytes(), &rep) != nil || rep.OK != (err == nil) {
			t.Fatalf("%s: %v %s", m, err, out.String())
		}
		return rep.Problems
	}
	if p := check(2, `["media.list@2", "media.list@1", "clipboard.set"]`); len(p) != 0 {
		t.Errorf("served versions: %+v", p)
	}
	for _, tc := range []struct {
		min        int
		caps, want string
	}{
		{1, `["media.list@2"]`, "media.list@2 came in at platform level 2, above min_platform 1"},
		{2, `["media.list@3"]`, `unknown capability "media.list@3" (served: media.list@1, media.list@2)`},
	} {
		if p := check(tc.min, tc.caps); len(p) != 1 || p[0].Field != "capabilities" || !strings.Contains(p[0].Message, tc.want) {
			t.Errorf("%s at %d: %+v, want %q", tc.caps, tc.min, p, tc.want)
		}
	}
}

// levelApp pages the library with media.list@2 where the system has it,
// else reads it whole, and then tries media.list@2 anyway.
const levelApp = `import * as kario from "kario";

const show = (text: string) => kario.reset({ id: "main", title: "Music", body: [{ kind: "text", text }] });

kario.on("start", async () => {
  const level = kario.platform ?? 1;
  const tracks = level >= 2 ? (await kario.call("media.list@2", { limit: 1 })).total : (await kario.call("media.list")).length;
  let paged: string;
  try {
    paged = "served " + (await kario.call("media.list@2", { limit: 1 })).total;
  } catch (e) {
    paged = (e as Error).message;
  }
  show("level " + level + ": " + tracks + " tracks; media.list@2 " + paged);
});
`

const levelTest = `import { expectEqual, launch, test } from "@kario/test";

const caps = {
  "media.list": () => [{ id: "a" }, { id: "b" }, { id: "c" }],
  "media.list@2": () => ({ items: [], total: 3 }),
};

test("on the SDK's platform level", async () => {
  const app = await launch({ capabilities: caps });
  await app.wait("level LEVEL: 3 tracks; media.list@2 served 3");
});

test("on a system of level 1", async () => {
  const app = await launch({ platform: 1, capabilities: caps });
  await app.wait('level 1: 3 tracks; media.list@2 unknown capability "media.list@2"');
  expectEqual(app.calls.map((c) => c.cap), ["media.list", "media.list@2"], "the calls");
});

test("a level that is none", async () => {
  let err = "";
  try {
    await launch({ platform: 0 });
  } catch (e) {
    err = String(e);
  }
  if (!err.includes("platform 0 is not a platform level")) throw new Error("launch with platform 0: " + err);
});
`

// kario test starts apps on the SDK's platform level, kario.platform; a
// launch on an older system answers a capability of a higher level
// "unknown capability", as that system does, whatever the test's answers.
// kario build keeps reading kario's exports through the module object, so
// on a kario-jsrt without platform the app sees undefined and still starts.
func TestKarioTestPlatform(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	for name, src := range map[string]string{"src/main.ts": levelApp, "test/main.test.ts": strings.ReplaceAll(levelTest, "LEVEL", strconv.Itoa(ui.PlatformLevel))} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 3\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
	if _, err := build(dir, buildOptions{minify: true}); err != nil {
		t.Fatal(err)
	}
	main, _ := os.ReadFile(filepath.Join(dir, "build", "main.js"))
	star := regexp.MustCompile(`import\s*\*\s*as\s*([\w$]+)\s*from\s*"kario"`).FindSubmatch(main)
	if star == nil || !bytes.Contains(main, []byte(string(star[1])+".platform")) || regexp.MustCompile(`import\s*\{[^}]*\bplatform\b`).Match(main) {
		t.Fatalf("main.js does not read platform through the module object:\n%s", main)
	}
}

// The names a bundle imports or re-exports from "kario" by name, as
// esbuild writes them minified or not; the module object, a default
// import and other modules are none.
func TestKarioImports(t *testing.T) {
	code := `import * as k from "kario";
import { call, platform as level } from "kario";
import {
  tr,
  "db" as d
} from "kario";
import x, { cache } from "kario";
import { pick } from "native:files";
import { push } from "karios";
export { storage, call } from "kario";
var a=1;import{WebSocket as W,on}from"kario";
`
	if got, want := karioImports([]byte(code)), []string{"call", "platform", "tr", "db", "cache", "storage", "WebSocket", "on"}; !slices.Equal(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
}

const (
	namedPlatformApp = `import { on, platform, reset } from "kario";

on("start", () => reset({ id: "main", title: "Level", body: [{ kind: "text", text: "level " + (platform ?? 1) }] }));
`
	starPlatformApp = `import * as kario from "kario";

kario.on("start", () => kario.reset({ id: "main", title: "Level", body: [{ kind: "text", text: "level " + (kario.platform ?? 1) }] }));
`
	karioUIPlatformApp = `import { Text, app, page, platform, tr } from "@kario/ui";

app(page("main", () => ({ title: tr("Counter"), body: [Text("level " + platform)] })));
`
	dbPassedOn = `export { db } from "kario";
`
	namedDBApp = `import { on, reset } from "kario";
import { db } from "./store";

on("start", async () => reset({ id: "main", title: "Rows", body: [{ kind: "text", text: String((await db.all("SELECT 1 AS one")).length) }] }));
`
)

// kario build and kario manifest check refuse a named import of an export
// of "kario" newer than min_platform, which an older system's runtime does
// not link, naming it, its level and the module object's way, as they
// refuse a capability above it. Read through the module object, with a
// min_platform that reaches it, or as KarioUI's platform, the app builds.
func TestKarioImportLevels(t *testing.T) {
	dir := newTestProject(t)
	replace(t, dir, "manifest.json", `"min_platform": `+strconv.Itoa(ui.PlatformLevel)+`,`, ``)
	refused := func(name string) {
		t.Helper()
		want := `import { ` + name + ` } from "kario": ` + name + ` came in at platform level 2, above min_platform 0`
		way := `read it as kario.` + name + ` through import * as kario from "kario"`
		for _, minify := range []bool{false, true} {
			if _, err := build(dir, buildOptions{minify: minify, quiet: true}); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), way) {
				t.Errorf("%s: build (minify %v): %v", name, minify, err)
			}
		}
		rep, err := checkManifest(dir, "", false, nil)
		if err != nil || rep.OK || len(rep.Problems) != 1 || rep.Problems[0].Field != "min_platform" || !strings.Contains(rep.Problems[0].Message, want) {
			t.Errorf("%s: manifest check: %v %+v", name, err, rep)
		}
	}
	builds := func(what string) []byte {
		t.Helper()
		if _, err := build(dir, buildOptions{minify: true, quiet: true}); err != nil {
			t.Errorf("%s: build: %v", what, err)
		}
		if rep, err := checkManifest(dir, "", false, nil); err != nil || !rep.OK {
			t.Errorf("%s: manifest check: %v %+v", what, err, rep)
		}
		main, _ := os.ReadFile(filepath.Join(dir, "build", "main.js"))
		return main
	}

	writeWhole(t, dir, "src/main.ts", namedPlatformApp)
	refused("platform")
	writeWhole(t, dir, "src/main.ts", starPlatformApp)
	builds("platform through the module object")
	writeWhole(t, dir, "src/store.ts", dbPassedOn)
	writeWhole(t, dir, "src/main.ts", namedDBApp)
	refused("db")

	writeWhole(t, dir, "src/main.ts", karioUIPlatformApp)
	main := builds("KarioUI's platform")
	if slices.Contains(karioImports(main), "platform") || !regexp.MustCompile(`import\s*\*\s*as\s*[\w$]+\s*from\s*"kario"`).Match(main) {
		t.Errorf("KarioUI's platform is not read through the module object:\n%s", main)
	}

	replace(t, dir, "manifest.json", `"runtime"`, `"min_platform": 2, "runtime"`)
	writeWhole(t, dir, "src/main.ts", namedPlatformApp)
	builds("platform by name at min_platform 2")
	writeWhole(t, dir, "src/main.ts", namedDBApp)
	builds("db by name at min_platform 2")
}

// kario manifest check -dir DIR - checks the manifest on stdin (Kario
// Studio's unsaved buffer) against the icon and the code in DIR, so a named
// import above the buffer's min_platform shows before it is saved.
func TestManifestCheckStdinDir(t *testing.T) {
	dir := newTestProject(t)
	replace(t, dir, "manifest.json", `"min_platform": `+strconv.Itoa(ui.PlatformLevel)+`,`, ``)
	writeWhole(t, dir, "src/main.ts", namedPlatformApp)
	saved, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	check := func(manifest string) manifestReport {
		t.Helper()
		var out bytes.Buffer
		err := manifestCommand("-", dir, true, false, strings.NewReader(manifest), &out)
		var rep manifestReport
		if json.Unmarshal(out.Bytes(), &rep) != nil || rep.OK != (err == nil) {
			t.Fatalf("%v %s", err, out.String())
		}
		return rep
	}
	want := `import { platform } from "kario": platform came in at platform level 2, above min_platform 0`
	if rep := check(string(saved)); len(rep.Problems) != 1 || rep.Problems[0].Field != "min_platform" || !strings.HasPrefix(rep.Problems[0].Message, want) {
		t.Fatalf("the code in -dir is not checked: %+v", rep.Problems)
	}
	raised := strings.Replace(string(saved), `"runtime"`, `"min_platform": 2, "runtime"`, 1)
	if rep := check(raised); !rep.OK {
		t.Fatalf("min_platform 2 on stdin, none on disk: %+v", rep.Problems)
	}
	icon := strings.Replace(raised, `"runtime"`, `"icon_image": "none.png", "runtime"`, 1)
	if rep := check(icon); len(rep.Problems) != 1 || rep.Problems[0].Field != "icon_image" {
		t.Fatalf("the icon is not looked for in -dir: %+v", rep.Problems)
	}
	if rep, err := checkManifest("-", "", false, strings.NewReader(string(saved))); err != nil || !rep.OK {
		t.Fatalf("stdin without -dir has no code to check: %v %+v", err, rep)
	}
	for _, tc := range []struct{ path, dir, want string }{
		{dir, dir, "-dir is for a manifest on stdin (-)"},
		{filepath.Join(dir, "manifest.json"), dir, "-dir is for a manifest on stdin (-)"},
		{"-", filepath.Join(dir, "none"), "not a directory"},
		{"-", filepath.Join(dir, "manifest.json"), "not a directory"},
	} {
		var out bytes.Buffer
		if err := manifestCommand(tc.path, tc.dir, true, false, strings.NewReader(raised), &out); err == nil || errors.Is(err, errSilent) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s -dir %s: %v, want %q", tc.path, tc.dir, err, tc.want)
		}
	}
}
