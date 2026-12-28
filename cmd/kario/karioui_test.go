package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// A KarioUI View as the Shell gets it, under kario test: each option is the
// Screen member of the same name (onView is view, onFocus view_focus; focus
// only when the page is first shown), an option left out or false is not
// sent, and a page whose state turns secure off sends the page without it
// (update replaces the page).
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

// A KarioUI ListWindow under kario test, as sdk.ListWindow: a list of
// thousands is its first page and a line for the rest, the view nearing
// the part's end brings more (the focus staying), never past max, down to
// the end; OK on the line before moves it back, and a list shrunk under a
// page is shown whole, without lines.
func TestKarioUIListWindow(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	for name, src := range map[string]string{"src/main.ts": listWindowApp, "test/main.test.ts": listWindowTest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 1\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
}

// OK on a row without a primary action, under kario test as on the Shell
// (shell/core.go's KeyEnter, openChoices): a choice row's values open
// beside it on the one in force, ↑↓ move, OK or a value's key picks one,
// Back closes the menu alone; a row of other actions, or of more values
// than that menu lists, opens the Options menu, the row's actions then the
// page's.
func TestKarioTestChoiceMenu(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	for name, src := range map[string]string{"src/main.ts": choiceMenuApp, "test/main.test.ts": choiceMenuTest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 1\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
}

const choiceMenuApp = `import * as kario from "kario";

let lock = "5";
let said = "Nothing yet";
const screen = (): kario.Screen => ({
  id: "main",
  title: "Settings",
  body: [
    {
      kind: "item",
      id: "lock",
      title: "Lock after",
      trailing: lock + " min",
      actions: ["1", "5", "10"].map((m) => ({ id: "lock:" + m, label: m + " min", key: m.length === 1 ? m : undefined, checked: m === lock })),
    },
    { kind: "item", id: "sound", title: "Sound", actions: [{ id: "loud", label: "Loud" }, { id: "quiet", label: "Quiet" }] },
    { kind: "item", id: "many", title: "Many", actions: Array.from({ length: 9 }, (_, i) => ({ id: "many:" + i, label: "Value " + i, checked: i === 2 })) },
    { kind: "text", text: said },
  ],
  actions: [{ id: "help", label: "Help" }],
});

kario.on("start", () => kario.reset(screen()));
kario.on("action", (e) => {
  if (e.action.startsWith("lock:")) lock = e.action.slice(5);
  else said = e.action + " on " + e.node;
  kario.update(screen());
});
`

const choiceMenuTest = `import { expectEqual, launch, test } from "@kario/test";

test("OK on a row without a primary action opens its menu", async () => {
  const app = await launch();
  expectEqual(app.focus, "lock", "the focus");
  await app.key("enter");
  expectEqual(app.shownMenu, { row: "lock", entries: ["1 min", "5 min", "10 min"], selected: 1 }, "the values beside the row, on the one in force");
  await app.key("down", 2);
  expectEqual(app.shownMenu?.selected, 2, "down stops at the last");
  await app.key("enter");
  expectEqual([app.shownMenu, app.find("lock")?.trailing], [undefined, "10 min"], "OK picked the value");
  await app.key("enter");
  await app.key("up", 3);
  expectEqual(app.shownMenu?.selected, 0, "up stops at the first");
  await app.key("esc");
  expectEqual([app.shownMenu, app.stack.length, app.find("lock")?.trailing], [undefined, 1, "10 min"], "Back closed the menu alone");
  await app.key("enter");
  await app.key("1");
  expectEqual([app.shownMenu, app.find("lock")?.trailing], [undefined, "1 min"], "a value's key picked it");
  await app.key("enter");
  expectEqual(app.menu(), ["1 min", "5 min", "10 min"], "menu() is the menu open");
  await app.choose("5 min");
  expectEqual([app.shownMenu, app.find("lock")?.trailing], [undefined, "5 min"], "choose picked from it");

  await app.key("down");
  await app.key("enter");
  expectEqual(app.shownMenu, { row: "", entries: ["Loud", "Quiet", "Help"], selected: 0 }, "no value in force: the Options menu");
  await app.key("down");
  await app.key("enter");
  app.expect("quiet on sound");
  await app.key("down");
  await app.key("enter");
  const many = Array.from({ length: 9 }, (_, i) => "Value " + i);
  expectEqual(app.shownMenu, { row: "", entries: [...many, "Help"], selected: 2 }, "more values than the menu beside a row lists: the Options menu, on the one in force");
  await app.key("down", 8);
  await app.key("enter");
  app.expect("help on many");
});
`

// KarioUI's KeyLongOK is the system's ui.KeyLongOK, and under kario test
// OK held runs the focused node's action with it, as on the Shell
// (shell/longok.go), OK held where none has it being OK.
func TestKarioTestLongOK(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	for name, src := range map[string]string{"src/main.ts": longOKApp, "test/main.test.ts": fmt.Sprintf(longOKTest, ui.KeyLongOK, ui.KeyLongOK, ui.KeyLongOK)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 1\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
}

const longOKApp = `import { Item, KeyLongOK, Text, act, app, page, state } from "@kario/ui";

const said = state("Nothing yet");

const Links = page("links", () => ({
  title: "Links",
  body: [
    Item("Kario", { id: "link", onOk: () => said.set("Opened here"), actions: [act("newpage", "Open in a new page", () => said.set("Opened in a new page"), { key: KeyLongOK })] }),
    Item("Other", { id: "other", onOk: () => said.set("Other opened") }),
    Text(said.value),
  ],
}));

app(Links);
`

const longOKTest = `import { expectEqual, launch, test } from "@kario/test";

test("OK held runs the action whose key is long-ok", async () => {
  const app = await launch();
  expectEqual(app.find("link")?.actions?.[1]?.key, %q, "the action's key");
  await app.key(%q);
  app.expect("Opened in a new page");
  await app.key("enter");
  app.expect("Opened here");
  app.focusOn("other");
  await app.key(%q);
  app.expect("Other opened");
});
`

// KarioUI's components carry the screen reader's fields as the plain SDK's
// nodes do (22-developer-api.md §3), under kario test: a section with text
// is a heading, an app's role, checked and a11yLabel reach the node of each
// component taking them, and what set them before stays (a live text, a
// long Choice's page of radio buttons, an action's checked).
func TestKarioUIRoles(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	test := fmt.Sprintf(rolesTest, ui.RoleHeading, ui.RoleSwitch, ui.RoleCheckbox, ui.RoleLink, ui.RoleButton, ui.RoleLive, ui.RoleRadio)
	for name, src := range map[string]string{"src/main.ts": rolesApp, "test/main.test.ts": test} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 3\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
}

const rolesApp = `import { Button, Choice, Drawing, Image, Item, Section, Text, Tile, Web, act, app, page, state } from "@kario/ui";

const bold = state(true);
const sync = state(false);
const size = state("3");
const sizes = Array.from({ length: 9 }, (_, i): [string, string] => [String(i), "Size " + i]);

const Settings = page("settings", () => ({
  title: "Settings",
  body: [
    Section("Seeing"),
    Item("Bold text", { id: "bold", role: "switch", checked: bold.value, onOk: act("toggle", "Switch", () => bold.set(!bold.value)) }),
    Item("Sync photos", { id: "sync", role: "checkbox", checked: sync.value, onOk: act("tick", "Tick", () => sync.set(!sync.value)) }),
    Item("Privacy policy", { id: "policy", role: "link", onOk: () => {} }),
    Tile("+", { id: "add", role: "button", a11yLabel: "Add", onOk: () => {} }),
    Choice("Size", { id: "size", value: size, choices: sizes }),
    Item("Mode", { id: "mode", actions: [act("a", "A", () => {}, { checked: true }), act("b", "B", () => {})] }),
    Section(""),
    Text("About", { style: "title", role: "heading" }),
    Text("Saved", { live: true, a11yLabel: "All saved" }),
    Text("Plain"),
    Item("Plain row", { id: "plain", onOk: () => {} }),
    Button("?", () => {}, { id: "help", a11yLabel: "Help" }),
    Image("qr:kario", { id: "qr", a11yLabel: "Pairing code", onOk: act("share", "Share", () => {}) }),
    Drawing({ w: 4, h: 4 }, { id: "game", a11yLabel: "Snake", onKey: () => {} }),
    Web("https://example.com/help", { id: "web", a11yLabel: "Help page" }),
  ],
}));

app(Settings);
`

const rolesTest = `import { expectEqual, launch, test } from "@kario/test";
import type { Node } from "kario";

const said = (n: Node | undefined) => [n?.role, n?.checked, n?.a11y_label];

test("a section with text is a heading, one without a rule", async () => {
  const app = await launch();
  expectEqual(said(app.screen.body[0]), [%[1]q, undefined, undefined], "a section");
  expectEqual(said(app.screen.body[7]), [undefined, undefined, undefined], "a section without text");
});

test("an app's role, checked and a11yLabel reach the node", async () => {
  const app = await launch();
  expectEqual(said(app.find("bold")), [%[2]q, true, undefined], "a switch row, on");
  await app.press("bold");
  expectEqual(said(app.find("bold")), [%[2]q, undefined, undefined], "the switch row, off");
  expectEqual(said(app.find("sync")), [%[3]q, undefined, undefined], "a checkbox row, not ticked");
  await app.press("sync");
  expectEqual(said(app.find("sync")), [%[3]q, true, undefined], "the checkbox row, ticked");
  expectEqual(said(app.find("policy")), [%[4]q, undefined, undefined], "a row that is a link");
  expectEqual(said(app.find("add")), [%[5]q, undefined, "Add"], "a tile that is a button");
  expectEqual(said(app.screen.body[8]), [%[1]q, undefined, undefined], "a text that is a heading");
  expectEqual(said(app.find("help")), [undefined, undefined, "Help"], "a button");
  expectEqual(said(app.find("qr")), [undefined, undefined, "Pairing code"], "an image");
  expectEqual(said(app.find("game")), [undefined, undefined, "Snake"], "a drawing");
  expectEqual(said(app.find("web")), [undefined, undefined, "Help page"], "a web view");
});

test("what set them before stays", async () => {
  const app = await launch();
  expectEqual(said(app.screen.body[9]), [%[6]q, undefined, "All saved"], "a live text");
  expectEqual([said(app.screen.body[10]), said(app.find("plain"))], [[undefined, undefined, undefined], [undefined, undefined, undefined]], "a plain text and row");
  expectEqual(app.find("mode")?.actions?.map((a) => a.checked), [true, undefined], "act's checked");
  await app.press("size");
  app.at("karioui.choice");
  expectEqual(app.screen.body.map((n) => [n.role, n.checked]), Array.from({ length: 9 }, (_, i) => [%[7]q, i === 3]), "a long Choice's values");
});
`

const listWindowApp = `import { Item, ListWindow, act, app, page, state } from "@kario/ui";

const count = state(3000);
const win = new ListWindow({ page: 100, ahead: 20, max: 300 });
const lines = { before: (n: number) => n + " before these", after: (n: number) => n + " more", label: "Show them" };

const Names = page("names", () => ({
  title: "Names",
  body: win.nodes(Array.from({ length: count.value }, (_, i) => "n" + i), (name) => Item(name, { id: name, onOk: () => {} }), lines),
  actions: [act("few", "Keep 30", () => count.set(30))],
  onView: (first, last) => void win.view(first, last),
}));

app(Names);
`

const listWindowTest = `import { expectEqual, launch, test } from "@kario/test";

test("a ListWindow carries part of a long list", async () => {
  const app = await launch();
  const ids = () => app.screen.body.map((n) => n.id ?? "");
  const view = (first: string, last: string) => app.event("view", JSON.stringify({ screen: "names", first, last }));
  expectEqual([ids().length, ids()[0], ids()[99], ids()[100]], [101, "n0", "n99", "after:2900"], "the first page");
  const line = app.screen.body[100];
  expectEqual([line.title, line.style, line.actions?.map((a) => [a.id, a.label, a.primary])], ["2900 more", "dim", [["after", "Show them", true]]], "the line after");
  await view("n40", "n79");
  expectEqual(ids().length, 101, "the middle of the part shown");
  app.focusOn("n90");
  await view("n80", "n99");
  expectEqual([ids().length, ids()[200], app.focus], [201, "after:2800", "n90"], "the part's end shown");
  for (let i = 0; i < 40 && ids().at(-1) !== "n2999"; i++) {
    const body = ids();
    await view(body.at(-12)!, body.at(-2)!);
    if (ids().length > 302) throw new Error(ids().length + " nodes");
  }
  expectEqual([ids()[0], ids()[1], ids().at(-1)], ["before:2700", "n2700", "n2999"], "the end");
  await view("n2990", "n2999");
  expectEqual(ids()[0], "before:2700", "the end shown again");
  await app.press("before:2700");
  expectEqual([ids()[0], ids()[1], ids().at(-1)], ["before:2600", "n2600", "after:100"], "OK on the line before");
  await app.choose("Keep 30");
  expectEqual([ids().length, ids()[0], ids()[29]], [30, "n0", "n29"], "a list shrunk under a page");
});
`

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
  onFocus: () => {},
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
  view_focus: true,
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

// A KarioUI theme picker under kario test: the page with onFocus previews
// the row the focus is on before it is chosen, the test playing the
// system's view event (app.event) after ↓ moved the focus.
func TestKarioUIOnFocusPreview(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	for name, src := range map[string]string{"src/main.ts": focusPreviewApp, "test/main.test.ts": focusPreviewTest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 1\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
}

const focusPreviewApp = `import { Item, Text, act, app, page, state } from "@kario/ui";

const themes = ["light", "dark", "paper"];
const theme = state("light");
const preview = state("light");

const Themes = page("themes", () => ({
  title: "Theme",
  body: [
    Text("preview " + preview.value),
    ...themes.map((t) => Item(t, { id: t, trailing: t === theme.value ? "✓" : undefined, onOk: act("pick", "Use", () => theme.set(t)) })),
  ],
  focus: theme.value,
  onFocus: (id) => preview.set(themes.includes(id) ? id : theme.value),
}));

app(Themes);
`

const focusPreviewTest = `import { expectEqual, launch, test } from "@kario/test";

test("onFocus previews the row the focus is on", async () => {
  const app = await launch();
  const told = () => app.event("view", JSON.stringify({ screen: app.screen.id, first: "", last: "", focus: app.focus }));
  expectEqual(app.screen.view_focus, true, "the page asks where the focus is");
  await app.key("down");
  await told();
  expectEqual([app.find("preview")?.text, app.find("dark")?.trailing], ["preview dark", undefined], "dark previewed, not chosen");
  await app.key("enter");
  expectEqual(app.find("dark")?.trailing, "✓", "dark chosen");
});
`

// kario test's fake Shell tells a page with view_focus where the focus is,
// as the Shell does (shell/appview.go): once when the page shows, and after
// each key or focusOn that moved the focus, first and last "" (it lays
// nothing out); never when the focus stayed, to a page without view_focus,
// or to an app in the background, which hears of a page opened there once
// it is in front. A theme picker's preview follows ↓ without app.event.
func TestKarioTestViewFocus(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	for name, src := range map[string]string{"src/main.ts": viewFocusApp, "test/main.test.ts": viewFocusTest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 1\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
}

const viewFocusApp = `import { Item, Text, act, app, nav, page, state } from "@kario/ui";

const themes = ["light", "dark", "paper"];
const theme = state("light");
const preview = state("none");
const heard = state<string[]>([]);
const edges = state<string[]>([]);
const views = state(0);

const Themes = page("themes", () => ({
  title: "Theme",
  body: [
    Text("preview " + preview.value, { id: "preview" }),
    ...themes.map((t) => Item(t, { id: t, trailing: t === theme.value ? "✓" : undefined, onOk: act("pick", "Use", () => theme.set(t)) })),
    Text("heard " + heard.value.join(" "), { id: "heard" }),
    Text("edges " + JSON.stringify(edges.value), { id: "edges" }),
  ],
  focus: theme.value,
  actions: [act("more", "More", () => nav.push(More, undefined))],
  onView: (first, last) => edges.set([first, last]),
  onFocus: (id) => {
    preview.set(id);
    heard.set([...heard.value, id]);
  },
}));

const More = page("more", () => ({
  title: "More",
  body: [Item("One", { id: "one", onOk: () => {} }), Item("Two", { id: "two", onOk: () => {} }), Text("views " + views.value, { id: "views" })],
  onView: () => views.set(views.value + 1),
}));

app({ root: Themes, onNotif: () => nav.push(Themes, undefined) });
`

const viewFocusTest = `import { expectEqual, launch, test } from "@kario/test";

test("a page with view_focus hears where the focus moved", async () => {
  const app = await launch();
  const said = () => ["preview", "heard", "edges"].map((id) => app.find(id)?.text);
  const heard = () => app.find("heard")?.text;
  expectEqual(said(), ["preview light", "heard light", 'edges ["",""]'], "the page shown: told once where the focus is, first and last empty");
  await app.key("down");
  expectEqual(said(), ["preview dark", "heard light dark", 'edges ["",""]'], "↓: the preview follows the focus without app.event");
  await app.key("up", 2);
  expectEqual(heard(), "heard light dark light", "↑ to the first row, then ↑ where the focus stayed: told once");
  await app.key("down");
  await app.key("enter");
  expectEqual([heard(), app.find("dark")?.trailing], ["heard light dark light dark", "✓"], "dark chosen, the focus staying: nothing more");
  await app.focusOn("paper");
  expectEqual(said().slice(0, 2), ["preview paper", "heard light dark light dark paper"], "focusOn: told");
  await app.choose("More");
  await app.key("down");
  expectEqual([app.screen.id, app.focus, app.find("views")?.text], ["more", "two", "views 0"], "a page without view_focus: nothing");
  await app.key("esc");
  expectEqual([app.screen.id, heard()], ["themes", "heard light dark light dark paper"], "Back to the page told last, its focus where it was: nothing");
  await app.background();
  await app.notif("n1", "open");
  expectEqual([app.screen.id, heard()], ["themes~2", "heard light dark light dark paper"], "a page opened in the background: nothing yet");
  await app.foreground();
  expectEqual(heard(), "heard light dark light dark paper dark", "in front again: the new page told");
});
`
