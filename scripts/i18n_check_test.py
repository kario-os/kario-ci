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
            ("apps/days", 1, "Retry"), ("apps/days", 1, "Show all"), ("apps/days", 1, "Star it"),
            ("apps/days", 2, "Add"), ("apps/days", 2, "Send the invitation"),
            ("apps/notes", 1, "Log out"), ("apps/notes", 1, "Make"), ("apps/notes", 1, "Pin"), ("apps/notes", 1, "Search"),
            ("apps/notes", 1, "Show"), ("apps/notes", 1, "Show more"), ("apps/notes", 1, "Sign in"), ("apps/notes", 1, "Try again"),
            ("apps/notes", 1, "Turn off"), ("apps/notes", 1, "Turn on"), ("apps/notes", 1, "Undo this import"),
            ("apps/notes", 1, "Unpin"), ("apps/notes", 1, "View and edit"),
            ("apps/notes", 2, "Minimize"),
        ])
        self.assertEqual(report["missed"], [
            "apps/days/main.ts: choices[0]",
            "apps/notes/main.go: n.Actions[0].Label", "apps/notes/main.go: p.name", "apps/notes/main.go: p.title",
        ])


if __name__ == "__main__":
    unittest.main()
