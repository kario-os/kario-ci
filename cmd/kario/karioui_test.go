package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A KarioUI View as the Shell gets it, under kario test: each option is the
// Screen member of the same name (onView is view; focus only when the page
// is first shown), an option left out or false is not sent, and a page
// whose state turns secure off sends the page without it (update replaces
// the page).
func TestKarioUIViewScreen(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	for name, src := range map[string]string{"src/main.ts": viewApp, "test/main.test.ts": viewTest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 1\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
}

const viewApp = `import { Item, Text, act, app, nav, page, state } from "@kario/ui";

const secure = state(true);

const Plain = page("plain", () => ({ title: "Plain", body: [Text("Nothing set")] }));

const Every = page("every", () => ({
  title: "Every option",
  body: [Item("First", { id: "a" }), Item("Second", { id: "b" })],
  actions: [act("toggle", "Toggle secure", () => secure.set(!secure.value), { key: "s" })],
  right: act("back", "Back", () => nav.pop()),
  center: act("ok", "Open", () => {}),
  focus: "b",
  bottom: true,
  columns: 2,
  layout: "center",
  busy: true,
  secure: secure.value,
  onView: () => {},
}));

app({ root: Plain, onOpen: (link) => link === "every" && nav.push(Every, undefined) });
`

const viewTest = `import { expectEqual, launch, test } from "@kario/test";

const every = {
  id: "every",
  title: "Every option",
  body: [
    { kind: "item", id: "a", title: "First" },
    { kind: "item", id: "b", title: "Second" },
  ],
  actions: [
    { id: "toggle", label: "Toggle secure", key: "s" },
    { id: "back", label: "Back" },
    { id: "ok", label: "Open" },
  ],
  right: "back",
  center: "ok",
  bottom: true,
  columns: 2,
  layout: "center",
  busy: true,
  view: true,
};

test("a View's options are its Screen's", async () => {
  const app = await launch();
  expectEqual(app.screen, { id: "plain", title: "Plain", body: [{ kind: "text", id: "_0", text: "Nothing set" }] }, "the page without options");
  await app.event("open", "every");
  expectEqual(app.screen, { ...every, secure: true, focus: "b" }, "the page with every option");
  await app.choose("Toggle secure");
  expectEqual(app.screen, every, "the page no longer secure");
  await app.choose("Toggle secure");
  expectEqual(app.screen, { ...every, secure: true }, "the page secure again");
});
`
