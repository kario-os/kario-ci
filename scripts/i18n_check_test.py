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


if __name__ == "__main__":
    unittest.main()
