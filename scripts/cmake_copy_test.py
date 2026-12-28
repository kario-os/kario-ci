"""Tests of the Makefile's CMake build directories in a tree copied or moved
with its build/ (cp -a, rsync, a restored checkout): every target that
configures one goes through cmake_conf, which configures afresh a build
directory whose cache another tree made (CMake refuses it) and keeps one of
the tree's own, its second build compiling nothing. On a small tree: the
Makefile and made-up projects where the C SDK, telephonyd and the HAL host
are, each with the programs its target runs.

    python3 -m unittest scripts/cmake_copy_test.py
"""
import os
import re
import shutil
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
PROJECTS = {"capi": ("sdk/c", ["phoneui_test"]),
            "telephonyd": ("telephonyd", ["telephonyd_test"]),
            "halhost": ("halhost", ["halhost_test", "audiohal_test", "radio_test"])}
TARGETS = list(PROJECTS)


def make(tree, *args):
    drop = ("MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES")
    env = {k: v for k, v in os.environ.items() if k not in drop}
    return subprocess.run(["make", "-C", tree, *args], capture_output=True, text=True, timeout=300, env=env)


def cache_dir(tree, target):
    with open(os.path.join(tree, "build", target, "CMakeCache.txt"), encoding="utf-8") as f:
        return re.search(r"^CMAKE_CACHEFILE_DIR:INTERNAL=(.*)$", f.read(), re.M).group(1)


class Recipes(unittest.TestCase):
    def test_every_configure_step_goes_through_cmake_conf(self):
        with open(os.path.join(ROOT, "Makefile"), encoding="utf-8") as f:
            text = "".join(line for line in f if not line.startswith("#"))
        # cmake_conf's own, and mm-selftest's in its container, whose /src
        # and /out are the same in every tree.
        direct = re.findall(r"\bcmake -S (\S+)", text)
        self.assertEqual(sorted(direct), ["$(1)", "/src"])
        self.assertGreaterEqual(len(re.findall(r"\$\(call cmake_conf,", text)), 9)


@unittest.skipUnless(shutil.which("cmake") and shutil.which("ninja") and shutil.which("gcc"), "needs cmake, ninja and gcc")
class CopiedTree(unittest.TestCase):
    def setUp(self):
        self.tmp = os.path.realpath(tempfile.mkdtemp(prefix="cmake-copy-test-"))
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.tree = os.path.join(self.tmp, "a")
        os.makedirs(self.tree)
        shutil.copy(os.path.join(ROOT, "Makefile"), self.tree)
        for src, programs in PROJECTS.values():
            d = os.path.join(self.tree, src)
            os.makedirs(d)
            with open(os.path.join(d, "t.c"), "w", encoding="utf-8") as f:
                f.write("int main(void) { return 0; }\n")
            with open(os.path.join(d, "CMakeLists.txt"), "w", encoding="utf-8") as f:
                f.write("cmake_minimum_required(VERSION 3.20)\nproject(t C)\n" +
                        "".join(f"add_executable({p} t.c)\n" for p in programs))
        r = make(self.tree, *TARGETS)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)

    def check_built_here(self, tree):
        r = make(tree, *TARGETS)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        for t in TARGETS:
            self.assertEqual(cache_dir(tree, t), os.path.join(tree, "build", t))
        return r

    def test_a_copy_builds(self):
        copy = os.path.join(self.tmp, "copy")
        subprocess.run(["cp", "-a", self.tree, copy], check=True)
        r = self.check_built_here(copy)
        lines = r.stdout.splitlines()
        for t, (src, _) in PROJECTS.items():
            self.assertTrue(any(line.startswith(f"rm -rf build/{t} && cmake -S {src} -B build/{t} ") for line in lines),
                            r.stdout)
            self.assertEqual(cache_dir(self.tree, t), os.path.join(self.tree, "build", t))

    def test_a_moved_tree_builds(self):
        moved = os.path.join(self.tmp, "moved")
        os.rename(self.tree, moved)
        self.check_built_here(moved)

    def test_the_trees_own_build_directory_is_kept(self):
        kept = os.path.join(self.tree, "build", "capi", "kept")
        open(kept, "w").close()
        r = make(self.tree, "capi")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertTrue(os.path.exists(kept))
        self.assertIn("ninja: no work to do.", r.stdout)
        self.assertIn("\ncmake -S sdk/c -B build/capi ", r.stdout)
        self.assertNotIn("rm -rf", r.stdout)

    def test_only_below_build(self):
        r = make(self.tree, "--eval", "outside: ; $(call cmake_conf,sdk/c,sdk/c)", "outside")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("cmake_conf: sdk/c is not below build/", r.stderr)
        self.assertTrue(os.path.isfile(os.path.join(self.tree, "sdk/c/CMakeLists.txt")))


if __name__ == "__main__":
    unittest.main()
