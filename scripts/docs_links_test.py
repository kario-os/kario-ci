"""Tests of scripts/docs-links.py, which checks the links in docs/ and
docs/en/ and the section numbers they name, on temporary docs trees.

    python3 -m unittest scripts/docs_links_test.py
"""
import importlib.util
import os
import shutil
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("docs_links", os.path.join(HERE, "docs-links.py"))
dl = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(dl)

TARGET = "# The phone\n\n## 8. What to check first\n\n### 8.2 When it does not come up\n\n## 9. Returning\n"


class Check(unittest.TestCase):
    def setUp(self):
        self.root = tempfile.mkdtemp(prefix="docs-links-")
        self.addCleanup(shutil.rmtree, self.root)
        os.mkdir(os.path.join(self.root, "en"))
        self.write("39-phone.md", TARGET)

    def write(self, name, text):
        with open(os.path.join(self.root, name), "w", encoding="utf-8") as f:
            f.write(text)

    def problems(self):
        missing, repeated, unknown = dl.check(self.root)
        strip = lambda lines: [line[len(self.root) + 1:] for line in lines]
        return strip(missing), strip(repeated), strip(unknown)

    def test_a_link_to_a_file_that_is_not_there(self):
        self.write("01-a.md", "See [2](02-gone.md) and [39](39-phone.md), [web](https://example.com/x.md).\n")
        self.assertEqual(self.problems(), (["01-a.md: missing 02-gone.md"], [], []))

    def test_a_section_number_given_twice(self):
        self.write("28-battery.md", "# Battery\n\n## 9. Not done\n\n### 9.1 One\n\n## 9. Charger mode\n\n### 9.1 Two\n"
                                    "\n## 10. Next\n")
        self.assertEqual(self.problems(), ([], ["28-battery.md:7: section 9 again (first at line 3)",
                                                "28-battery.md:9: section 9.1 again (first at line 5)"], []))

    def test_a_link_to_a_section_that_is_not_there(self):
        self.write("40-a.md", "Repack it as [39](39-phone.md) §8.2 does.\n\nOr as [39](39-phone.md) §9.2 does.\n")
        self.assertEqual(self.problems(), ([], [], ["40-a.md:3: 39-phone.md has no section 9.2"]))

    def test_the_numbers_after_the_link(self):
        self.write("40-a.md", "[39](39-phone.md) §8\u3001§8.2\u3001§7; [39](39-phone.md)'s §9, §6 and §5; "
                              "[39](39-phone.md) \u7684 §4.\n\n[39](39-phone.md) §8; §1.3 here is this file's.\n")
        self.assertEqual(self.problems()[2], ["40-a.md:1: 39-phone.md has no section 7",
                                              "40-a.md:1: 39-phone.md has no section 6",
                                              "40-a.md:1: 39-phone.md has no section 5",
                                              "40-a.md:1: 39-phone.md has no section 4"])

    def test_code_is_left_out_and_lines_kept(self):
        self.write("13-a.md", "## 1. Build\n\n```sh\n## 1. not a heading\necho '[39](39-phone.md) §3'\n```\n\n"
                              "`[39](39-phone.md) §3` and ``[](kario::module &m)``\n\n[39](39-phone.md) §3\n")
        self.assertEqual(self.problems(), ([], [], ["13-a.md:10: 39-phone.md has no section 3"]))

    def test_each_language_against_its_own_files(self):
        self.write("en/39-phone.md", TARGET.replace("### 8.2 When it does not come up\n", ""))
        self.write("40-a.md", "[39](39-phone.md) §8.2\n")
        self.write("en/40-a.md", "[39](39-phone.md) §8.2\n")
        self.assertEqual(self.problems(), ([], [], ["en/40-a.md:1: 39-phone.md has no section 8.2"]))

    def test_documents_without_en(self):
        os.rmdir(os.path.join(self.root, "en"))
        self.write("40-a.md", "[39](39-phone.md) §8.2 and [gone](41-gone.md)\n")
        self.assertEqual(self.problems(), (["40-a.md: missing 41-gone.md"], [], []))

    def test_the_command(self):
        script = os.path.join(HERE, "docs-links.py")
        self.write("40-a.md", "[39](39-phone.md) §8.2\n")
        ok = subprocess.run(["python3", script, self.root], capture_output=True, text=True)
        self.assertEqual(ok.returncode, 0, ok.stdout)
        self.assertIn("docs-links: 0 broken links, 0 repeated section numbers, "
                      "0 links to sections that do not exist", ok.stdout)
        self.write("40-a.md", "[39](39-phone.md) §8.3\n")
        bad = subprocess.run(["python3", script, self.root], capture_output=True, text=True)
        self.assertEqual(bad.returncode, 1)
        self.assertIn("40-a.md:1: 39-phone.md has no section 8.3", bad.stdout)
        self.assertIn("1 links to sections that do not exist", bad.stdout)


# The section sign as an escape: a citation spelled out here would be one of
# this file's own.
S = "\u00a7"


class Code(unittest.TestCase):
    def setUp(self):
        self.tree = tempfile.mkdtemp(prefix="docs-links-code-")
        self.addCleanup(shutil.rmtree, self.tree)
        subprocess.run(["git", "init", "-q", self.tree], check=True)
        self.docs = os.path.join(self.tree, "docs")
        self.write("docs/39-phone.md", TARGET)
        self.write("docs/en/39-phone.md", TARGET.replace("### 8.2 When it does not come up\n", ""))

    def write(self, name, text):
        path = os.path.join(self.tree, name)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as f:
            f.write(text)

    def test_sections_cited_in_code(self):
        self.write("shell/a.go", f"// Repacked as docs/39-phone.md {S}8.2 says, and\n// docs/39 {S}9, {S}7 and {S}8.\n"
                                 f"// (docs/39-phone.md\n// {S}8.3) wrapped; docs/en/39-phone.md {S}8.2.\n")
        self.write("tools/b.py", f'"""See 39-phone.md {S}8 and 41-gone.md {S}1;\n'
                                 f"kario-internal's strategy/60-repositories.md {S}1.\n" + '"""\n')
        self.write("Makefile", f"# docs/39-phone.md {S}9.1\n")
        self.write("yocto/files/slot-init", f"#!/bin/sh\n# (39-phone.md\n# {S}6)\n")
        self.write("yocto/files/notes", f"39-phone.md {S}6\n")
        self.write("shell/testdata/c.go", f"// docs/39-phone.md {S}6\n")
        self.write("brand.json", f'{{"note": "39-phone.md {S}6"}}\n')
        self.write("docs/40-a.md", f"docs/39-phone.md {S}6\n")
        cited, bad = dl.check_code(self.tree, self.docs)
        self.assertEqual(bad, ["Makefile:1: 39-phone.md has no section 9.1",
                               "shell/a.go:2: 39-phone.md has no section 7",
                               "shell/a.go:3: 39-phone.md has no section 8.3",
                               "shell/a.go:4: 39-phone.md has no section 8.2",
                               f"tools/b.py:1: 41-gone.md is not a document of {self.docs}",
                               "yocto/files/slot-init:2: 39-phone.md has no section 6"])
        self.assertEqual(cited, 10)

    def test_the_command(self):
        script = os.path.join(HERE, "docs-links.py")
        self.write("factory/report.go", f"// The report (docs/39-phone.md {S}8.3).\n")
        bad = subprocess.run(["python3", script, self.docs, "--code", self.tree], capture_output=True, text=True)
        self.assertEqual(bad.returncode, 1, bad.stdout)
        self.assertIn("factory/report.go:1: 39-phone.md has no section 8.3", bad.stdout)
        self.assertIn("docs-links: 1 sections cited in code, 1 of them not there", bad.stdout)
        self.write("factory/report.go", f"// The report (docs/39-phone.md {S}8.2).\n")
        ok = subprocess.run(["python3", script, self.docs, "--code", self.tree], capture_output=True, text=True)
        self.assertEqual(ok.returncode, 0, ok.stdout)
        self.assertIn("docs-links: 1 sections cited in code, 0 of them not there", ok.stdout)
        alone = subprocess.run(["python3", script, self.docs], capture_output=True, text=True)
        self.assertNotIn("cited in code", alone.stdout)


if __name__ == "__main__":
    unittest.main()
