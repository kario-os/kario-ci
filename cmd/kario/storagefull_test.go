package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// KarioUI's storageFull and tellStorageFull under kario test: a full disk
// as storage.flush (the test's diskFull), db, a file write under Node and
// the cache say it, and not the app's own limit or another error;
// tellStorageFull asks storage.full once and has the system's sentence.
func TestKarioUIStorageFull(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	for name, src := range map[string]string{"src/main.ts": storageFullApp, "test/main.test.ts": storageFullTest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 1\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
}

const storageFullApp = `import { Text, app, page, state, storage, storageFull, tellStorageFull } from "@kario/ui";

const said = state("saving");

const Main = page("main", () => ({ title: "Notes", body: [Text(said.value)] }));

const errors: unknown[] = [
  new Error("storage: No space left on device"),
  Object.assign(new Error("db: database or disk is full"), { errcode: 13 }),
  Object.assign(new Error("ENOSPC: no space left on device, write"), { code: "ENOSPC" }),
  new Error("cache: not written: Disk quota exceeded"),
  new RangeError("db: the database is at its limit (256 MB)"),
  new Error("storage: Permission denied"),
  "No space left on device",
];

app({
  root: Main,
  onStart: async () => {
    storage.set("note", "x");
    let flushed = "written";
    try {
      await storage.flush();
    } catch (e) {
      flushed = (storageFull(e) ? "full: " : "other: ") + (e as Error).message;
    }
    const told = await tellStorageFull();
    said.set(flushed + " " + errors.map((e) => storageFull(e)).join(",") + " " + told.text + " " + told.shown);
  },
});
`

const storageFullTest = `import { expectEqual, launch, test } from "@kario/test";

test("a full disk is told from other errors, and the system's words are shown", async () => {
  const app = await launch({ diskFull: true, capabilities: { "storage.full": () => ({ shown: false, text: "Storage full: only 30.0 MB free of 16.00 GB." }) } });
  await app.wait("full: storage: No space left on device true,true,true,true,false,false,false Storage full: only 30.0 MB free of 16.00 GB. false");
  expectEqual(app.calls.filter((c) => c.cap === "storage.full").length, 1, "one call");
  expectEqual(app.storage, {}, "nothing written");
});
`
