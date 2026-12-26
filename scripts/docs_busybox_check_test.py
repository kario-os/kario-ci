"""Tests of scripts/docs-busybox-check.py: what it takes as a document's
code, which head and od calls in it it refuses, and the repository's own phone
checklists.

    python3 -m unittest scripts/docs_busybox_check_test.py
"""
import importlib.util
import os
import re
import shutil
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("docs_busybox_check", os.path.join(HERE, "docs-busybox-check.py"))
dbc = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(dbc)

DOC = """# Checklist

Prose that names head -1 outside code is not a command.

1. The image: `head -1 /usr/share/phone/source.txt`; `date '+%F %T'; head -n 1 /usr/share/phone/source.txt`.
2. The magic: `for f in $D/*; do head -c 3 "$f" | od -An -tx1; done`, or ``tail -1 x; head -n 3 y``.

```
p=$(pidof phone-paint | head -1)
# head -5 in a comment
f=$(ls -t /var/lib/kario-test/results/*/perf.play | head -n 1)
dd bs=4 count=1 <&3 2>/dev/null | od -An -tx1      # 40 00 01 00
```

~~~sh
dmesg | head -20
~~~

On the computer: `go tool pprof -top x.pprof | head -n 20`.
"""


class Code(unittest.TestCase):
    def test_spans_and_fenced_lines(self):
        got = dbc.code(DOC)
        self.assertIn((5, "head -1 /usr/share/phone/source.txt"), got)
        self.assertIn((6, "tail -1 x; head -n 3 y"), got)
        self.assertIn((9, "p=$(pidof phone-paint | head -1)"), got)
        self.assertIn((16, "dmesg | head -20"), got)
        self.assertFalse([c for n, c in got if n == 3], "prose is no code")
        self.assertFalse([c for n, c in got if c.startswith("```") or c.startswith("~~~")])


class Refused(unittest.TestCase):
    def test_what_it_refuses(self):
        self.assertEqual(dbc.refused(DOC), [(5, "head -1"), (6, "head -c"), (6, "od -An -tx1"), (9, "head -1"),
                                            (12, "od -An -tx1"), (16, "head -20")])

    def test_what_it_takes(self):
        ok = ("`head -n 1 a`; `x | head -n 5`; `tail -30 b`; `ahead -1`; `od -b f`; `x | od -x`; `odd -A x`\n\n"
              "```\nhead -n 80 c\nhead - < d\nhexdump -n 3 -v -e '/1 \"%02x \"' f\nod -bc -- -A\n```\n")
        self.assertEqual(dbc.refused(ok), [])


class Check(unittest.TestCase):
    def setUp(self):
        self.root = tempfile.mkdtemp(prefix="docs-busybox-check-")
        self.addCleanup(shutil.rmtree, self.root)
        os.makedirs(os.path.join(self.root, "docs", "en"))

    def write(self, name, text):
        with open(os.path.join(self.root, name), "w", encoding="utf-8") as f:
            f.write(text)

    def test_every_checklist_and_its_translation(self):
        for d in ("docs", "docs/en"):
            for name in dbc.CHECKLISTS:
                self.write(f"{d}/{name}", "`head -n 1 a`\n")
        self.assertEqual(dbc.check(self.root), [])
        self.write("docs/en/46-qcm6490-checklist.md", "x\n\n`dmesg | head -5`\n")
        bad = dbc.check(self.root)
        self.assertEqual(len(bad), 1)
        self.assertTrue(bad[0].startswith("docs/en/46-qcm6490-checklist.md:3: head -5: "), bad[0])

    def test_a_checklist_that_is_not_there(self):
        self.write("docs/45-6t-checklist.md", "`head -n 1 a`\n")
        bad = dbc.check(self.root)
        self.assertEqual([b.split(":")[0] for b in bad],
                         ["docs/46-qcm6490-checklist.md", "docs/47-6t-checklist-part1.md", "docs/en/45-6t-checklist.md",
                          "docs/en/46-qcm6490-checklist.md", "docs/en/47-6t-checklist-part1.md"])

    def test_the_repository_s_checklists(self):
        self.assertEqual(dbc.check(os.path.dirname(HERE)), [])

    # A checklist added under docs/, or a part split off one, is checked
    # only once its name is in CHECKLISTS.
    def test_every_checklist_of_the_repository_is_checked(self):
        docs = os.path.join(os.path.dirname(HERE), "docs")
        self.assertEqual(sorted(n for n in os.listdir(docs) if re.fullmatch(r"\d\d-[\w-]*checklist[\w-]*\.md", n)),
                         sorted(dbc.CHECKLISTS))


if __name__ == "__main__":
    unittest.main()
