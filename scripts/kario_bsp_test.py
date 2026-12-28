"""Tests of scripts/kario-bsp.py: the commit phone-fajita.yml pins, and
kario-bsp fetched at it, from a bare repository made up here and published
into as kario-bsp is (one root commit pushed over main each time, the
commits before kept under their tags pin-<sha7>).

    python3 -m unittest scripts/kario_bsp_test.py
"""
import importlib.util
import os
import shutil
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("kario_bsp", os.path.join(HERE, "kario-bsp.py"))
kb = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(kb)

KAS = """header:
  version: 15

repos:
  meta-qcom:
    url: https://github.com/qualcomm-linux/meta-qcom
    branch: wrynose
    commit: c791f2b7d050745ad83077e40a362c9b6c15fade

  # kario-bsp, as phone-fajita.yml has it.
  kario-bsp:
    url: {url}
    {ref}
    commit: {commit}
    layers:
      meta-kario-qcom:
      meta-kario-sdm845:

local_conf_header:
  x: ""
"""


def git(d, *args):
    return subprocess.run(["git", "-C", d, "-c", "user.name=t", "-c", "user.email=t@example.org", *args],
                          capture_output=True, text=True, check=True).stdout.strip()


def read(path):
    with open(path, encoding="utf-8") as f:
        return f.read()


def tag(commit):
    return "pin-" + commit[:7]


class Pin(unittest.TestCase):
    def test_phone_fajita_yml(self):
        p = kb.pin()
        self.assertEqual((p["url"], p["branch"], p["layers"]),
                         ("https://github.com/kario-os/kario-bsp", None, ["meta-kario-qcom", "meta-kario-sdm845"]))
        self.assertRegex(p["commit"], r"^[0-9a-f]{40}$")
        # By the tag its publish put on it, which stays when main moves on.
        self.assertEqual(p["tag"], tag(p["commit"]))
        self.assertIn("    tag: null\n", read(os.path.join(kb.FW, "yocto", "kas", "local-bsp.yml")))

    # The QCM6490 phones build from the same checkout (phone-qcm6490.yml):
    # one pin, and the layers given are both files'.
    def test_every_kas_file_that_pins_it(self):
        files = kb.pinned()
        self.assertEqual([os.path.basename(f) for f in files], ["phone-fajita.yml", "phone-qcm6490.yml"])
        self.assertEqual({p["commit"] for p in kb.pins(files)}, {kb.pin()["commit"]})
        self.assertIn("meta-kario-qcm6490", kb.pin(files[1])["layers"])


class Remote(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp)
        self.remote = os.path.join(self.tmp, "remote.git")
        subprocess.run(["git", "init", "-q", "--bare", "-b", "main", self.remote], check=True)
        self.work = os.path.join(self.tmp, "work")
        os.makedirs(self.work)
        git(self.work, "init", "-q", "-b", "main")
        for layer in ("meta-kario-qcom", "meta-kario-sdm845"):
            os.makedirs(os.path.join(self.work, layer, "conf"))
            with open(os.path.join(self.work, layer, "conf", "layer.conf"), "w") as f:
                f.write(f'BBFILE_COLLECTIONS += "{layer}"\n')
        self.commit = self.publish("one")
        self.out = os.path.join(self.tmp, "build", "kario-bsp")

    def publish(self, msg, parent=None, tagged=True):
        """The work tree as main's commit, pushed over main (as
        scripts/publish.sh does: a new root unless parent), tagged pin-<sha7>
        at once."""
        with open(os.path.join(self.work, "README.md"), "w") as f:
            f.write(msg + "\n")
        git(self.work, "add", "-A")
        c = git(self.work, "commit-tree", git(self.work, "write-tree"), "-m", msg, *(["-p", parent] if parent else []))
        git(self.work, "update-ref", "refs/heads/main", c)
        git(self.work, "push", "-q", "-f", self.remote, "main")
        if tagged:
            git(self.work, "push", "-q", self.remote, f"{c}:refs/tags/{tag(c)}")
        return c

    def kas(self, commit=None, url=None, ref=None, name="phone-fajita.yml", layers=("meta-kario-qcom", "meta-kario-sdm845")):
        path = os.path.join(self.tmp, name)
        commit = commit or self.commit
        text = KAS.format(url=url or self.remote, commit=commit, ref=ref or f"tag: {tag(commit)}")
        with open(path, "w") as f:
            f.write(text.replace("      meta-kario-qcom:\n      meta-kario-sdm845:\n", "".join(f"      {l}:\n" for l in layers)))
        return path


class Fetch(Remote):
    def test_fetched_at_the_pin(self):
        kas = self.kas()
        self.assertEqual(kb.pin(kas)["tag"], tag(self.commit))
        self.assertIn("fetched at", kb.fetch(self.out, kas))
        self.assertEqual(git(self.out, "rev-parse", "HEAD"), self.commit)
        self.assertEqual(kb.layers(self.out, kas), [os.path.join(self.out, "meta-kario-qcom"), os.path.join(self.out, "meta-kario-sdm845")])
        # A change in the copy is undone.
        with open(os.path.join(self.out, "meta-kario-qcom", "conf", "layer.conf"), "a") as f:
            f.write("# changed\n")
        self.assertIn("fetched at", kb.fetch(self.out, kas))
        self.assertEqual(git(self.out, "status", "--porcelain"), "")
        self.assertEqual(kb.pin(self.kas(f'"{self.commit}"'))["commit"], self.commit)

    # Every kas file that pins kario-bsp gives its layers, each once, in
    # order; two pins of different commits are refused (one checkout has
    # one commit). Before, only phone-fajita.yml's layers were given.
    def test_the_layers_of_every_pinning_kas_file(self):
        fajita = self.kas()
        qcm = self.kas(name="phone-qcm6490.yml", layers=("meta-kario-qcom", "meta-kario-qcm6490"))
        kb.fetch(self.out, fajita)
        os.makedirs(os.path.join(self.out, "meta-kario-qcm6490", "conf"))
        with open(os.path.join(self.out, "meta-kario-qcm6490", "conf", "layer.conf"), "w") as f:
            f.write('BBFILE_COLLECTIONS += "kario-qcm6490"\n')
        self.assertEqual(kb.layers(self.out, [fajita, qcm]),
                         [os.path.join(self.out, l) for l in ("meta-kario-qcom", "meta-kario-sdm845", "meta-kario-qcm6490")])
        self.assertEqual(kb.pinned(self.tmp), [fajita, qcm])
        local = os.path.join(self.tmp, "local-bsp.yml")
        with open(local, "w") as f:
            f.write("header:\n  version: 15\nrepos:\n  kario-bsp:\n    url: null\n    tag: null\n    path: /kario-bsp\n")
        self.assertEqual(kb.pinned(self.tmp), [fajita, qcm])
        two = self.publish("two")
        self.kas(two, name="phone-qcm6490.yml", layers=("meta-kario-qcm6490",))
        with self.assertRaisesRegex(kb.Bad, f"phone-qcm6490.yml pins kario-bsp at {tag(two)} {two}, .*phone-fajita.yml at {tag(self.commit)}"):
            kb.layers(self.out, [fajita, qcm])

    def test_a_new_pin(self):
        kb.fetch(self.out, self.kas())
        two = self.publish("two")
        kb.fetch(self.out, self.kas(two))
        self.assertEqual(git(self.out, "rev-parse", "HEAD"), two)

    # kario-bsp is published as one root commit each time, so main loses
    # the commit before: the tag keeps it, for a new copy too.
    def test_a_tag_pin_after_main_moved_on(self):
        self.publish("two")
        self.assertIn("fetched at", kb.fetch(self.out, self.kas()))
        self.assertEqual(git(self.out, "rev-parse", "HEAD"), self.commit)

    # A pin of branch and commit (every kario tree published before the
    # tag pin): main no longer has the commit, its tag pin-<sha7> has.
    def test_a_branch_pin_falls_back_to_the_tag(self):
        kas = self.kas(ref="branch: main")
        self.assertIn(f"fetched at {self.commit[:12]}", kb.fetch(self.out, kas))
        self.publish("two")
        for out in (self.out, os.path.join(self.tmp, "new")):
            with self.subTest(out=out):
                self.assertIn(f"tag {tag(self.commit)}", kb.fetch(out, kas))
                self.assertEqual(git(out, "rev-parse", "HEAD"), self.commit)
                self.assertEqual(git(out, "status", "--porcelain"), "")

    def test_a_branch_pin_main_and_tags_no_longer_have(self):
        two = self.publish("two", tagged=False)
        kas = self.kas(two, ref="branch: main")
        kb.fetch(self.out, kas)
        self.publish("three")
        with self.assertRaisesRegex(kb.Bad, f"main has no commit {two} .* nor a tag {tag(two)}"):
            kb.fetch(self.out, kas)
        with self.assertRaisesRegex(kb.Bad, f"main has no commit {two} .* nor a tag {tag(two)}"):
            kb.fetch(os.path.join(self.tmp, "new"), kas)

    # A tag moved, or one of a commit not the pinned one: refused, as kas
    # refuses it, never checked out.
    def test_a_tag_on_another_commit(self):
        two = self.publish("two")
        git(self.work, "push", "-q", "-f", self.remote, f"{two}:refs/tags/{tag(self.commit)}")
        for ref in (f"tag: {tag(self.commit)}", "branch: main"):
            with self.subTest(ref=ref), self.assertRaisesRegex(kb.Bad, f"tag {tag(self.commit)} is commit {two}, not .*{self.commit}"):
                kb.fetch(os.path.join(self.tmp, ref[:3]), self.kas(ref=ref))
        with self.assertRaisesRegex(kb.Bad, f"tag {tag(two)} is commit {two}, not .*{self.commit}"):
            kb.fetch(self.out, self.kas(ref=f"tag: {tag(two)}"))

    def test_a_tag_not_there(self):
        two = self.publish("two", tagged=False)
        with self.assertRaisesRegex(kb.Bad, f"has no tag {tag(two)}"):
            kb.fetch(self.out, self.kas(two))
        self.assertFalse(os.path.exists(os.path.join(self.out, "meta-kario-qcom")))

    def test_refused(self):
        with self.assertRaisesRegex(kb.Bad, "pins no kario-bsp commit yet"):
            kb.fetch(self.out, self.kas(f'"{kb.PLACEHOLDER}"'))
        with self.assertRaisesRegex(kb.Bad, "git ls-remote"):
            kb.fetch(self.out, self.kas(url=os.path.join(self.tmp, "none")))
        with self.assertRaisesRegex(kb.Bad, "git fetch"):
            kb.fetch(os.path.join(self.tmp, "b"), self.kas(url=os.path.join(self.tmp, "none"), ref="branch: main"))
        with self.assertRaisesRegex(kb.Bad, "not a full commit"):
            kb.pin(self.kas(self.commit[:12]))
        with self.assertRaisesRegex(kb.Bad, "both a branch and a tag"):
            kb.pin(self.kas(ref=f"branch: main\n    tag: {tag(self.commit)}"))
        with self.assertRaisesRegex(kb.Bad, "no Yocto layer"):
            kb.layers(os.path.join(self.tmp, "empty"), self.kas())


class Repin(Remote):
    def test_repin(self):
        kas = self.kas(ref="branch: main")
        before = read(kas)
        two = self.publish("two")
        self.assertIn(f"{tag(two)} {two[:12]}", kb.repin(two, [kas]))
        after = read(kas)
        self.assertEqual(after, before.replace("    branch: main\n", f"    tag: {tag(two)}\n")
                         .replace(f"    commit: {self.commit}\n", f'    commit: "{two}"\n'))
        self.assertIn("    branch: wrynose\n", after)
        self.assertEqual(kb.pin(kas)["tag"], tag(two))
        kb.fetch(self.out, kas)
        self.assertEqual(git(self.out, "rev-parse", "HEAD"), two)
        # From a tag pin, and back to an older commit still under its tag.
        three = self.publish("three")
        kb.repin(three, [kas])
        kb.repin(self.commit, [kas])
        self.assertEqual(read(kas), before.replace("    branch: main\n", f"    tag: {tag(self.commit)}\n")
                         .replace(f"    commit: {self.commit}\n", f'    commit: "{self.commit}"\n'))

    # Without kas files given, every one that pins kario-bsp is repinned,
    # so the QCM6490 phones' pin never lags the 6T's.
    def test_repin_every_pinning_kas_file(self):
        fajita, qcm = self.kas(), self.kas(name="phone-qcm6490.yml", layers=("meta-kario-qcm6490",))
        two = self.publish("two")
        saved = kb.pinned
        kb.pinned = lambda kas_dir=self.tmp: saved(kas_dir)
        self.addCleanup(setattr, kb, "pinned", saved)
        self.assertEqual(kb.repin(two).count(f"pinned at {tag(two)}"), 2)
        self.assertEqual([p["commit"] for p in kb.pins([fajita, qcm])], [two, two])

    def test_refused(self):
        kas = self.kas()
        before = read(kas)
        untagged = self.publish("two", tagged=False)
        moved = self.publish("three")
        git(self.work, "push", "-q", "-f", self.remote, f"{moved}:refs/tags/{tag(untagged)}")
        nothing = "0123456789" * 4
        for commit, why in (
            (nothing, f"has no tag {tag(nothing)}"),
            (untagged, f"tag {tag(untagged)} is commit {moved}"),
            (untagged[:12], "not a full commit"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(kb.Bad, why):
                kb.repin(commit, [kas])
            self.assertEqual(read(kas), before)


if __name__ == "__main__":
    unittest.main()
