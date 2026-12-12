"""Tests of scripts/docs-en-check.py on temporary trees: a docs/ with its
docs/en/, and the repository's README.md with its README.en.md.

    python3 -m unittest scripts/docs_en_check_test.py
"""
import importlib.util
import os
import shutil
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("docs_en_check", os.path.join(HERE, "docs-en-check.py"))
dec = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(dec)

ZH = "# Biaoti\n\n## 1. Yi jie\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n```sh\nmake\n```\n"
EN = "# Title\n\n## 1. A section\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n```sh\nmake\n```\n"


class Check(unittest.TestCase):
    def setUp(self):
        self.root = tempfile.mkdtemp(prefix="docs-en-check-")
        self.addCleanup(shutil.rmtree, self.root)
        os.makedirs(os.path.join(self.root, "docs", "en"))
        self.write("docs/01-a.md", ZH)
        self.write("docs/en/01-a.md", "> English translation of [the Chinese original](../01-a.md).\n\n" + EN)

    def write(self, name, text):
        with open(os.path.join(self.root, name), "w", encoding="utf-8") as f:
            f.write(text)

    def problems(self):
        return dec.check(os.path.join(self.root, "docs"))[1]

    def test_the_docs_alone(self):
        self.assertEqual(self.problems(), [])
        self.write("docs/en/01-a.md", "> English translation of [the Chinese original](../01-a.md).\n\n" + EN.replace("## 1. A section\n", ""))
        self.assertEqual(self.problems(), ["01-a.md: the English file differs: headings 2 vs 1"])

    def test_the_root_readme_and_its_translation(self):
        self.write("README.md", ZH)
        self.assertEqual(self.problems(), ["../README.md: no English translation README.en.md beside it"])
        self.write("README.en.md", "> English translation of [the Chinese original](README.md).\n\n" + EN)
        self.assertEqual(self.problems(), [])
        self.assertEqual(dec.check(os.path.join(self.root, "docs"))[0], 2)

    def test_a_root_translation_that_drifted(self):
        self.write("README.md", ZH + "\n## 2. Ling yi jie\n")
        self.write("README.en.md", "# Title\n\n## 1. A section\n\n| a | b |\n|---|---|\n\n```sh\nmake\n```\n")
        self.assertEqual(self.problems(), ["../README.en.md: the first line does not point to README.md",
                                           "../README.md: README.en.md differs: headings 3 vs 2, table rows 3 vs 2"])


if __name__ == "__main__":
    unittest.main()
