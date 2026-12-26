"""Tests of scripts/i18n-check.py, which checks the message catalogs against
the code, on temporary source trees.

    python3 -m unittest scripts/i18n_check_test.py
"""
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPT = os.path.join(HERE, "i18n-check.py")


class Check(unittest.TestCase):
    def setUp(self):
        self.root = tempfile.mkdtemp(prefix="i18n-check-")
        self.addCleanup(shutil.rmtree, self.root)

    def app(self, d, catalogs):
        os.makedirs(os.path.join(self.root, d, "locale"))
        with open(os.path.join(self.root, d, "main.go"), "w", encoding="utf-8") as f:
            f.write('package main\n\nvar a, b = tr.T("Save"), tr.T("Delete %d")\n')
        for lang, msgs in catalogs.items():
            with open(os.path.join(self.root, d, "locale", lang + ".json"), "w", encoding="utf-8") as f:
                json.dump(msgs, f)

    def run_check(self, *args):
        p = subprocess.run([sys.executable, SCRIPT, *args, self.root], capture_output=True, text=True)
        return p.returncode, p.stdout

    def test_complete_catalogs_pass_strict(self):
        full = {"Save": "x", "Delete %d": "x %d"}
        self.app("apps/notes", {"zh-Hans": full, "zh-Hant": full, "es": full})
        code, out = self.run_check("--strict", "zh-Hant", "--strict", "es")
        self.assertEqual(code, 0, out)
        self.assertIn("apps/notes: zh-Hant 2/2, es 2/2", out)

    def test_a_missing_translation_fails_only_strict(self):
        full = {"Save": "x", "Delete %d": "x %d"}
        self.app("apps/notes", {"zh-Hans": full, "zh-Hant": full, "es": {"Save": "x"}})
        self.assertEqual(self.run_check()[0], 0)
        code, out = self.run_check("--strict", "zh-Hant", "--strict", "es")
        self.assertEqual(code, 1, out)
        self.assertIn("apps/notes/locale/es.json: no translation for 'Delete %d'", out)

    def test_testdata_fixtures_are_left_out_of_strict(self):
        full = {"Save": "x", "Delete %d": "x %d"}
        self.app("jsrt/testdata/app", {"zh-Hans": full, "zh-Hant": {"Save": "x"}})
        code, out = self.run_check("--strict", "zh-Hant", "--strict", "es")
        self.assertEqual(code, 0, out)
        self.assertIn("jsrt/testdata/app: zh-Hant 1/2, es 0/2", out)

    def test_a_missing_base_translation_always_fails(self):
        self.app("apps/notes", {"zh-Hans": {"Save": "x"}})
        code, out = self.run_check()
        self.assertEqual(code, 1, out)
        self.assertIn("no translation for 'Delete %d'", out)

    def test_shared_words_read_alike_in_the_system_apps(self):
        def app(d, call):
            self.app(d, {"zh-Hans": {"Save": "x", "Delete %d": "x %d", "Call": call}})
            with open(os.path.join(self.root, d, "main.go"), "a", encoding="utf-8") as f:
                f.write('var c = tr.T("Call")\n')
        app("apps/dialer", "\u62e8\u6253")
        app("shell", "\u62e8\u6253")
        app("examples/chat", "\u6253\u7535\u8bdd")
        code, out = self.run_check()
        self.assertEqual(code, 0, out)
        app("apps/messages", "\u6253\u7535\u8bdd")
        code, out = self.run_check()
        self.assertEqual(code, 1, out)
        self.assertIn("zh-Hans: 'Call' is translated differently", out)
        self.assertIn("in apps/messages", out)
        self.assertNotIn("examples/chat", out.split("translated differently")[1])

    def test_the_glossary_holds_in_the_system_apps(self):
        os.makedirs(os.path.join(self.root, "i18n"))
        with open(os.path.join(self.root, "i18n", "glossary.json"), "w", encoding="utf-8") as f:
            json.dump({"terms": {"Save": {"es": "Guardar"}},
                       "avoid": {"en": {"Gallery": "Pictures"}, "es": {"A\u00f1adir": "Agregar"}, "zh-Hant": {"\u8996\u983b": "\u5f71\u7247"}},
                       "short": {"es": {"correo electr\u00f3nico": "correo"}}}, f)

        def app(d, es, hant=None):
            self.app(d, {"zh-Hans": {"Save": "x", "Delete %d": "x %d", "Saved to Gallery": "x"}, "es": es,
                         **({"zh-Hant": hant} if hant else {})})
            with open(os.path.join(self.root, d, "main.go"), "a", encoding="utf-8") as f:
                f.write('var g = tr.T("Saved to Gallery")\n')
        # Another word ("A\u00f1adirlos") is not the one avoided; examples/ are not the system's.
        app("apps/notes", {"Save": "Guardar", "Delete %d": "A\u00f1adirlos %d"})
        app("examples/chat", {"Save": "Salvar", "Delete %d": "A\u00f1adir %d"})
        code, out = self.run_check()
        self.assertEqual(code, 1, out)
        self.assertEqual([l for l in out.splitlines() if "glossary" in l], [
            "i18n-check: apps/notes/locale/zh-Hans.json: 'Saved to Gallery' says 'Gallery', the glossary's is 'Pictures'",
        ])
        app("apps/days", {"Save": "Salvar", "Delete %d": "A\u00f1adir %d"}, {"Save": "\u8996\u983b"})
        code, out = self.run_check()
        self.assertEqual(code, 1, out)
        self.assertEqual([l for l in out.splitlines() if "glossary" in l and "apps/days" in l], [
            "i18n-check: apps/days/locale/zh-Hans.json: 'Saved to Gallery' says 'Gallery', the glossary's is 'Pictures'",
            "i18n-check: apps/days/locale/zh-Hant.json: 'Save' says '\u8996\u983b', the glossary's is '\u5f71\u7247'",
            "i18n-check: apps/days/locale/es.json: 'Save' is 'Salvar', the glossary's is 'Guardar'",
            "i18n-check: apps/days/locale/es.json: 'Delete %d' says 'A\u00f1adir', the glossary's is 'Agregar'",
        ])

    def test_soft_key_labels(self):
        self.app("apps/notes", {"zh-Hans": {"Open": "\u6253\u5f00", "New note": "\u65b0\u4fbf\u7b7e"}, "es": {"New note": "Nota nueva"}})
        with open(os.path.join(self.root, "apps/notes/main.go"), "w", encoding="utf-8") as f:
            f.write('package main\n\nvar s = ui.Screen{ID: "list", Right: "new", Actions: []ui.Action{\n'
                    '\t{ID: "new", Label: tr.T("New note")},\n\t{ID: "find", Label: tr.T("Find")},\n'
                    '}, Body: []ui.Node{\n'
                    '\t{Kind: ui.KindItem, Actions: []ui.Action{{ID: "open", Label: tr.T("Open"), Primary: true}, {ID: "del", Label: tr.T("Delete")}}},\n'
                    '\tsdk.Button("save", tr.T("Save"), "save"),\n'
                    '\t{Kind: ui.KindItem, Actions: []ui.Action{{ID: "n", Label: tr.T("Note %d"), Primary: true}}},\n'
                    '}}\n')
        with open(os.path.join(self.root, "apps/notes/main_test.go"), "w", encoding="utf-8") as f:
            f.write('package main\n\nvar t = ui.Action{Label: tr.T("Test only"), Primary: true}\n')
        self.app("shell", {"zh-Hans": {}})
        with open(os.path.join(self.root, "shell/main.go"), "w", encoding="utf-8") as f:
            f.write('package shell\n\nfunc (c *Core) frame(f *Frame) {\n\tf.Soft[0] = tr.T("Options")\n}\n\n'
                    'func (c *Core) softLabels(v *View) (center, right string) {\n\treturn tr.T("Pick"), ""\n}\n\n'
                    'var menu = tr.T("Menu items")\n')
        self.app("apps/hello", {"zh-Hans": {}})
        with open(os.path.join(self.root, "apps/hello/main.ts"), "w", encoding="utf-8") as f:
            f.write('const s = { id: "home", right: "back", actions: [{ id: "back", label: tr("Back") }],\n'
                    '  body: [{ kind: "item", actions: [{ id: "go", label: tr("Go"), primary: true }, { id: "x", label: tr("Other") }] }] };\n')
        code, out = self.run_check("--soft-keys")
        self.assertEqual(code, 0, out)
        report = json.loads(out)
        labels = report["labels"]
        self.assertEqual([(l["where"], l["slot"], l["msg"]) for l in labels], [
            ("apps/hello", 1, "Go"), ("apps/hello", 2, "Back"),
            ("apps/notes", 1, "Open"), ("apps/notes", 1, "Save"), ("apps/notes", 2, "New note"),
            ("shell", 0, "Options"), ("shell", 1, "Pick"),
        ])
        self.assertEqual(labels[2]["text"], {"en": "Open", "zh-Hans": "\u6253\u5f00", "zh-Hant": "\u6253\u5f00", "es": "Open"})
        self.assertEqual(labels[4]["text"]["es"], "Nota nueva")
        self.assertEqual(report["missed"], [])

    def test_soft_key_labels_followed(self):
        self.app("apps/notes", {"zh-Hans": {}})
        with open(os.path.join(self.root, "apps/notes/main.go"), "w", encoding="utf-8") as f:
            f.write('''package main

func (p *app) screen() ui.Screen {
	toggle, retry := tr.T("Turn on"), tr.T("Try again")
	if p.on {
		toggle = tr.T("Turn off") // the user's
	}
	undo := ui.Action{ID: "undo", Label: tr.T("Undo this import"), Key: "u"}
	edit := ui.Action{ID: "edit", Label: tr.T("View and edit")}
	edit.Primary = true
	pin := ui.Action{ID: "pin", Label: tr.T("Pin"), Primary: true}
	if p.pinned {
		pin.Label = tr.T("Unpin")
	}
	row := func(id, title, label string) ui.Node {
		return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Actions: []ui.Action{{ID: id, Label: label, Primary: true}}}
	}
	s := ui.Screen{ID: "main", Right: ui.ActionHide, Actions: []ui.Action{undo, {ID: ui.ActionHide, Label: tr.T("Minimize")}, {ID: "find", Label: tr.T("Find")}}, Body: []ui.Node{
		{Kind: ui.KindItem, Actions: []ui.Action{{ID: "t", Label: toggle, Primary: true}, edit, pin}},
		{Kind: ui.KindItem, Actions: []ui.Action{{ID: "u", Label: undo.Label, Primary: true}}},
		{Kind: ui.KindItem, Actions: []ui.Action{{ID: "r", Label: retry, Primary: p.ok}, {ID: "x", Label: tr.T("Close"), Primary: false}}},
		row("a", tr.T("Account"), tr.T("Sign in")),
		{Kind: ui.KindInput, ID: "q", Submit: "go"},
		{Kind: ui.KindItem, Actions: []ui.Action{{ID: "n", Label: p.name, Primary: true}}},
		{Kind: ui.KindItem, Actions: []ui.Action{{ID: "v", Label: tr.T("Update to %s", p.v), Primary: true}}},
		sdk.Button("b", p.title, "b"),
	}}
	n := row("b", tr.T("Other"), tr.T("Log out"))
	n.Actions[0].Label = tr.T("Switch")
	s.Actions = append(s.Actions, ui.Action{ID: "go", Label: tr.T("Search")})
	if p.more {
		s.Center = "more"
		s.Actions = append(s.Actions, ui.Action{ID: "more", Label: tr.T("Show more")})
	}
	key := ui.Node{Kind: ui.KindItem, Actions: []ui.Action{{ID: "key", Label: tr.T("Make"), Primary: true}}}
	key.Subtitle, key.Actions[0].Label = p.sub, tr.T("Show")
	return s
}
''')
        self.app("apps/days", {"zh-Hans": {}})
        os.remove(os.path.join(self.root, "apps/days/main.go"))
        with open(os.path.join(self.root, "apps/days/main.ts"), "w", encoding="utf-8") as f:
            f.write('''const Home = page("home", () => {
  const add = act("add", tr("Add"), () => {});
  const send = act("send", tr("Send the invitation"), () => {});
  const go = (d: string): void => {};
  const noop = () => {};
  const choices = [act("yes", tr("Yes"), () => {})];
  return () => ({
    title: tr("Home"),
    body: [
      Item(tr("Today"), { id: "today", onOk: act("open", tr("Open the day"), () => {}) }),
      Item(tr("Flip"), { onOk: act("flip", on ? tr("Hide") : tr("Show all"), () => {}) }),
      Button(tr("Add it"), add, { id: "addbtn" }),
      Button(tr("Go there"), () => go("it's")),
      Button(tr("Retry"), noop),
      Button(tr("Pick"), choices[0]),
      Item(tr("Star"), { actions: [act("star", tr("Star it"), () => {}, { key: "s", primary: true })] }),
      Item(tr("Other"), { actions: [act("other", tr("Something else"), () => {})] }),
    ],
    right: list.length ? send : add,
    center: choices[0],
  });
});
''')
        code, out = self.run_check("--soft-keys")
        self.assertEqual(code, 0, out)
        report = json.loads(out)
        self.assertEqual([(l["where"], l["slot"], l["msg"]) for l in report["labels"]], [
            ("apps/days", 1, "Add"), ("apps/days", 1, "Go there"), ("apps/days", 1, "Hide"), ("apps/days", 1, "Open the day"),
            ("apps/days", 1, "Retry"), ("apps/days", 1, "Show all"), ("apps/days", 1, "Star it"), ("apps/days", 1, "Yes"),
            ("apps/days", 2, "Add"), ("apps/days", 2, "Send the invitation"),
            ("apps/notes", 1, "Log out"), ("apps/notes", 1, "Make"), ("apps/notes", 1, "Pin"), ("apps/notes", 1, "Search"),
            ("apps/notes", 1, "Show"), ("apps/notes", 1, "Show more"), ("apps/notes", 1, "Sign in"), ("apps/notes", 1, "Switch"),
            ("apps/notes", 1, "Try again"), ("apps/notes", 1, "Turn off"), ("apps/notes", 1, "Turn on"),
            ("apps/notes", 1, "Undo this import"), ("apps/notes", 1, "Unpin"), ("apps/notes", 1, "View and edit"),
            ("apps/notes", 2, "Minimize"),
        ])
        self.assertEqual(report["missed"], ["apps/notes/main.go: p.name", "apps/notes/main.go: p.title"])

    def test_frame_soft_keys(self):
        # The keys the Shell and the data locked screen give a frame
        # themselves: each of the three, through what a function returns, a
        # variable and the field of a node's literal; a copy of another
        # frame's key is not one more.
        self.app("shell", {"zh-Hans": {}})
        with open(os.path.join(self.root, "shell/main.go"), "w", encoding="utf-8") as f:
            f.write('''package shell

func (c *Core) frame(f, p *Frame) {
	f.Soft[0] = tr.T("Options")
	if c.keylock {
		f.Soft = [3]string{tr.T("Unlock"), "", c.lockRight()}
	}
	d := &Frame{Soft: [3]string{tr.T("Options"), p.Soft[1], p.Soft[2]}}
	f.Soft[1], f.Soft[2] = c.softLabels(v)
}

func (c *Core) lockRight() string {
	if !c.info {
		return ""
	}
	return tr.T("Emergency")
}
''')
        self.app("programs/locked", {"zh-Hans": {}})
        with open(os.path.join(self.root, "programs/locked/main.go"), "w", encoding="utf-8") as f:
            f.write('''package locked

func (d *screen) page(f *shell.Frame) {
	for i, a := range acts {
		n := shell.FrameNode{ID: a, Title: label(a), Focused: i == d.focus}
		if n.Focused {
			f.Focus, f.Soft[1] = len(f.Body), n.Title
		}
	}
	title := tr.T("Answer")
	if d.ring {
		title = tr.T("Decline")
	}
	f.Focus, f.Soft[1] = 0, title
	f.Soft[2] = tr.T("Back")
	f.Soft[2] = d.name
}

func label(a string) string {
	if a == "off" {
		return tr.T("Power off")
	}
	return tr.T("Restart")
}
''')
        code, out = self.run_check("--soft-keys")
        self.assertEqual(code, 0, out)
        report = json.loads(out)
        self.assertEqual([(l["where"], l["slot"], l["msg"]) for l in report["labels"]], [
            ("programs/locked", 1, "Answer"), ("programs/locked", 1, "Decline"), ("programs/locked", 1, "Power off"),
            ("programs/locked", 1, "Restart"), ("programs/locked", 2, "Back"),
            ("shell", 0, "Options"), ("shell", 0, "Unlock"), ("shell", 2, "Emergency"),
        ])
        self.assertEqual(report["missed"], ["programs/locked/main.go: d.name"])

    def test_tables_followed(self):
        # Titles from tables: a function's slice of structs, another
        # package's (its own catalog), a variable's literal, a literal
        # ranged over, a map indexed, a parameter of the struct's type and
        # one a call in another file of the package passes.
        self.app("apps/settings", {"zh-Hans": {}, "es": {"Display": "Pantalla"}})
        self.app("apps/settings/guide", {"zh-Hans": {"The keys": "\u6309\u952e"}, "es": {"The keys": "Las teclas"}})
        with open(os.path.join(self.root, "apps/settings/guide/main.go"), "w", encoding="utf-8") as f:
            f.write('''package guide

type Topic struct {
	ID, Title string
}

func Topics() []Topic {
	return []Topic{{"keys", tr.T("The keys")}, {ID: "calls", Title: tr.T("Calls")}}
}
''')
        with open(os.path.join(self.root, "apps/settings/main.go"), "w", encoding="utf-8") as f:
            f.write('''package main

import (
	"github.com/kario-os/kario/apps/settings/guide"
)

type group struct {
	id, title string
	rows      []string
}

func groups() []group {
	return []group{{"display", tr.T("Display"), nil}, {id: "sound", title: tr.T("Sound")}}
}

var zones = []struct{ ID, Name string }{{"af", "Africa"}, {"eu", "Europe"}}

var levels = map[int]string{1: "Minor", 2: "Severe"}

func (p *app) screens() []ui.Screen {
	var out []ui.Screen
	for _, g := range groups() {
		out = append(out, ui.Screen{ID: g.id, Title: g.title})
	}
	topics := guide.Topics()
	out = append(out, ui.Screen{ID: "help", Title: topics[0].Title})
	for _, z := range zones {
		out = append(out, ui.Screen{ID: z.ID, Title: tr.T(z.Name)})
	}
	for _, m := range []struct{ id, title string }{{"a", tr.T("All apps")}, {"b", tr.T("Some apps")}} {
		out = append(out, ui.Screen{ID: m.id, Title: m.title})
	}
	return append(out, ui.Screen{ID: "lvl", Title: tr.T(levels[p.level])}, p.grid("menu", tr.T("Menu")))
}

type tab struct{ name string }

var home = tab{name: tr.T("Home tab")}

func (p *app) tabScreen(t tab) ui.Screen {
	return ui.Screen{ID: "tab", Title: t.name}
}
''')
        with open(os.path.join(self.root, "apps/settings/grid.go"), "w", encoding="utf-8") as f:
            f.write('package main\n\nfunc (p *app) grid(id, title string) ui.Screen {\n\treturn ui.Screen{ID: id, Title: title}\n}\n')
        code, out = self.run_check("--titles")
        self.assertEqual(code, 0, out)
        report = json.loads(out)
        titles = [t for t in report["titles"] if t["where"] == "apps/settings"]
        self.assertEqual([t["msg"] for t in titles], [
            "Africa", "All apps", "Calls", "Display", "Europe", "Home tab", "Menu", "Minor", "Severe", "Some apps", "Sound", "The keys",
        ])
        shown = {t["msg"]: t["text"] for t in titles}
        self.assertEqual(shown["The keys"], {"en": "The keys", "zh-Hans": "\u6309\u952e", "zh-Hant": "\u6309\u952e", "es": "Las teclas"})
        self.assertEqual(shown["Display"]["es"], "Pantalla")
        self.assertEqual(report["missed"], [])

    def test_returned_parameters_bound_to_the_call(self):
        # A helper returning a parameter (or a value of its variadic one)
        # gives what this call passes, not what every call of it does.
        self.app("apps/settings", {"zh-Hans": {}})
        with open(os.path.join(self.root, "apps/settings/main.go"), "w", encoding="utf-8") as f:
            f.write('''package main

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

func (p *app) screens() []ui.Screen {
	row := ui.Node{Kind: ui.KindItem, Subtitle: firstOf(p.note, tr.T("Not allowed"))}
	other := firstNonEmpty(p.why, tr.T("Unknown"))
	a := ui.Screen{ID: "a", Title: firstOf(tr.T("Hotspot"), tr.T("Wi-Fi")), Body: []ui.Node{row, sdk.Text(other)}}
	b := ui.Screen{ID: "b", Title: firstNonEmpty(p.name, tr.T("Unnamed"), tr.T("Phone"))}
	return []ui.Screen{a, b}
}
''')
        code, out = self.run_check("--titles")
        self.assertEqual(code, 0, out)
        report = json.loads(out)
        self.assertEqual([t["msg"] for t in report["titles"]], ["Hotspot", "Phone", "Unnamed", "Wi-Fi"])
        self.assertEqual(report["missed"], [])

    def test_typescript_tables_followed(self):
        # A key's name from an object by the key, the keys a .map() runs
        # over, a helper making the act, the first of an array of acts.
        self.app("apps/calc", {"zh-Hans": {}})
        os.remove(os.path.join(self.root, "apps/calc/main.go"))
        with open(os.path.join(self.root, "apps/calc/main.ts"), "w", encoding="utf-8") as f:
            f.write('''const KEYS = ["7", "+"];
const SAID: Record<string, () => string> = { "+": () => tr("Plus"), "7": () => tr("Seven") };
const Home = page("home", () => {
  const ans = (id: string, label: string, key: string) => act(id, label, () => {}, { key });
  const actions = me ? [ans("yes", tr("Accept"), "1"), ans("no", tr("Decline"), "2")] : [];
  const more = repeating ? [act("one", tr("Edit this one"), () => {})] : [act("all", tr("Edit"), () => {})];
  return () => ({
    title: tr("Home"),
    body: KEYS.map((k) => Tile(k, { onOk: act("press", SAID[k]?.() ?? k, () => {}) })),
    right: actions[0],
    center: more[0],
  });
});
''')
        code, out = self.run_check("--soft-keys")
        self.assertEqual(code, 0, out)
        report = json.loads(out)
        self.assertEqual([(l["slot"], l["msg"]) for l in report["labels"]], [
            (1, "+"), (1, "7"), (1, "Edit"), (1, "Edit this one"), (1, "Plus"), (1, "Seven"), (2, "Accept"),
        ])
        self.assertEqual(report["missed"], [])
        code, out = self.run_check("--rows")
        self.assertEqual(code, 0, out)
        menus = json.loads(out)["menus"]
        self.assertIn(("Decline", "2"), [(m["msg"], m["key"]) for m in menus])

    def test_rows(self):
        self.app("apps/notes", {"zh-Hans": {}, "es": {"Language": "Idioma"}})
        with open(os.path.join(self.root, "apps/notes/main.go"), "w", encoding="utf-8") as f:
            f.write('''package main

func (p *app) row(id, title, value string, sw *bool) ui.Node {
	return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Trailing: value, Switch: sw}
}

func (p *app) screen() ui.Screen {
	return ui.Screen{ID: "s", Actions: []ui.Action{
		{ID: "del", Label: tr.T("Delete all"), Key: "d", Group: ui.GroupDanger},
		{ID: "clr", Label: tr.T("Clear"), Confirm: tr.T("Clear the list?\\nIt cannot be undone")},
		{ID: "k", Label: tr.T("Hidden key"), Hidden: true},
		{ID: "on", Label: tr.T("On"), Checked: p.on},
		{ID: "back", Label: tr.T("Back a page"), Key: "left"},
	}, Body: []ui.Node{
		p.row("a", tr.T("Language"), tr.T("English"), nil),
		p.row("b", tr.T("Wi-Fi calling"), "", &p.calling),
		{Kind: ui.KindItem, Title: tr.T("Photos"), Icon: "P", Badge: "3"},
		{Kind: ui.KindItem, Title: p.name},
	}}
}
''')
        self.app("shell", {"zh-Hans": {"Confirm %s?": "\u786e\u8ba4%s\uff1f"}, "es": {"Confirm %s?": "\u00bfConfirmar %s?"}})
        with open(os.path.join(self.root, "shell/main.go"), "w", encoding="utf-8") as f:
            f.write('''package shell

func (c *Core) ask(name string) {
	c.pushOverlay(&confirmOverlay{text: tr.T("Remove \u201c%s\u201d?", name), yes: tr.T("Remove")})
}

func (c *Core) unlock(k key) {
	c.pushOverlay(&confirmOverlay{trust: true, yes: tr.T("Allow"),
		text: tr.T("Allow unlocking?") + "\\n" +
			tr.T("It erases the phone.")})
	c.pushOverlay(&confirmOverlay{text: tr.T("Allow this key?") + "\\n" + k.Fingerprint()})
}

func (o *pinOverlay) frame(c *Core) *FrameOverlay {
	return &FrameOverlay{Kind: "auth", Title: tr.T("Enter the PIN"), Lines: []string{tr.T("For %s", o.who)}, PIN: [2]int{len(o.d), 4},
		Footer: []string{tr.T("Back cancel")}}
}

func (c *Core) scan() *FrameOverlay {
	return &FrameOverlay{Kind: "scan", Title: tr.T("Scan")}
}

func (c *Core) entries() []menuEntry {
	return []menuEntry{{group: tr.T("System"), label: tr.T("Switch apps"), key: "F3"}}
}
''')
        code, out = self.run_check("--rows")
        self.assertEqual(code, 0, out)
        report = json.loads(out)
        self.assertEqual(sorted((m["where"], m["text"]["en"], m["key"], m["header"]) for m in report["menus"]), [
            ("apps/notes", "Back a page", "\u2190", False), ("apps/notes", "Clear", "", False), ("apps/notes", "Delete all", "d", False),
            ("apps/notes", "\u2713 On", "", False),
            ("shell", "Switch apps", "F3", False), ("shell", "System", "", True),
        ])
        self.assertEqual(sorted((r["msg"], r["icon"], r["switch"], [t["en"] for t in r["trailing"]], [t["en"] for t in r["badge"]]) for r in report["items"]), [
            ("Language", False, False, ["English"], []), ("Photos", True, False, [], ["3"]), ("Wi-Fi calling", False, True, [], []),
        ])
        self.assertEqual([r["text"]["es"] for r in report["items"] if r["msg"] == "Language"], ["Idioma"])
        dialogs = {(d["where"], d["msg"]): d for d in report["dialogs"]}
        self.assertEqual(sorted(dialogs), [
            ("apps/notes", "Clear the list?\nIt cannot be undone"), ("apps/notes", "Delete all"),
            ("shell", "Allow unlocking?"), ("shell", "Enter the PIN"), ("shell", "Remove \u201c%s\u201d?"),
        ])
        unlock = dialogs["shell", "Allow unlocking?"]
        self.assertEqual((unlock["lines"][0][0]["en"], [[t["en"] for t in c] for c in unlock["choices"]]), ("Allow unlocking?\nIt erases the phone.", [["Allow"], ["Cancel"]]))
        self.assertEqual(dialogs["apps/notes", "Delete all"]["lines"], [[{"en": "Confirm Delete all?", "zh-Hans": "\u786e\u8ba4Delete all\uff1f",
                                                                          "zh-Hant": "\u786e\u8ba4Delete all\uff1f", "es": "\u00bfConfirmar Delete all?"}]])
        remove = dialogs["shell", "Remove \u201c%s\u201d?"]
        self.assertEqual((remove["lines"][0][0]["en"], [[t["en"] for t in c] for c in remove["choices"]]), ("Remove \u201cCalendar\u201d?", [["Remove"], ["Cancel"]]))
        pin = dialogs["shell", "Enter the PIN"]
        self.assertEqual((pin["kind"], pin["title"][0]["en"], pin["lines"][0][0]["en"], pin["footer"][0][0]["en"], pin["pin"]),
                         ("auth", "Enter the PIN", "For Calendar", "Back cancel", True))
        self.assertEqual(report["missed"], ["apps/notes/main.go: item: p.name", 'shell/main.go: dialog: tr.T("Allow this key?") + "\\n" + k.Fingerprint()'])

    def test_page_titles(self):
        self.app("apps/notes", {"zh-Hans": {"Notes": "\u4fbf\u7b7e", "Syncing": "\u540c\u6b65\u4e2d"}, "es": {"Notes": "Notas"}})
        with open(os.path.join(self.root, "apps/notes/main.go"), "w", encoding="utf-8") as f:
            f.write('''package main

func (p *app) screens() []ui.Screen {
	list := ui.Screen{ID: "list", Title: tr.T("Notes")}
	sync := ui.Screen{ID: "sync", Title: tr.T("Syncing"), Busy: p.syncing}
	idle := ui.Screen{ID: "idle", Title: tr.T("Idle"), Busy: false}
	var s ui.Screen
	s.Title = tr.T("Note")
	wifi := ui.Screen{ID: "wifi", Title: "Wi-Fi"}
	who := ui.Screen{ID: "who", Title: p.name}
	n := ui.Screen{ID: "n", Title: tr.T("Notes (%d)", p.n)}
	return []ui.Screen{list, sync, idle, s, wifi, who, n}
}
''')
        with open(os.path.join(self.root, "apps/notes/manifest.json"), "w", encoding="utf-8") as f:
            json.dump({"name": "\u4fbf\u7b7e", "locales": {"en": {"name": "Notes"}, "es": {"name": "Notas"}}}, f)
        self.app("apps/days", {"zh-Hans": {}})
        os.remove(os.path.join(self.root, "apps/days/main.go"))
        with open(os.path.join(self.root, "apps/days/main.ts"), "w", encoding="utf-8") as f:
            f.write('const Home = page("home", () => ({ title: tr("Today"), busy: loading,\n'
                    '  body: [{ kind: "item", title: tr("A row") }] }));\n'
                    'notify({ title: tr("Reminder") });\n')
        code, out = self.run_check("--titles")
        self.assertEqual(code, 0, out)
        report = json.loads(out)
        self.assertEqual([(t["where"], t["spin"], t["msg"]) for t in report["titles"]], [
            ("apps/days", True, "Today"),
            ("apps/notes", False, "Idle"), ("apps/notes", False, "Note"), ("apps/notes", False, "Notes"), ("apps/notes", False, "Wi-Fi"),
            ("apps/notes", True, "Syncing"),
            ("apps/notes/manifest.json", True, "Notes"),
        ])
        self.assertEqual(report["titles"][3]["text"], {"en": "Notes", "zh-Hans": "\u4fbf\u7b7e", "zh-Hant": "\u4fbf\u7b7e", "es": "Notas"})
        self.assertEqual(report["titles"][4]["text"]["es"], "Wi-Fi")
        self.assertEqual(report["titles"][6]["text"], {"en": "Notes", "zh-Hans": "\u4fbf\u7b7e", "zh-Hant": "\u4fbf\u7b7e", "es": "Notas"})
        self.assertEqual(report["missed"], ["apps/notes/main.go: p.name"])


if __name__ == "__main__":
    unittest.main()
