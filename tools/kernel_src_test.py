#!/usr/bin/env python3
"""tools/kernel-src.py: the kernel tree make sku-check checks the boards
against (24-sku-framework.md §2), fetched from a repository standing in for
linux-yocto."""
import contextlib
import hashlib
import importlib.util
import io
import os
import re
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest import mock

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import sku  # noqa: E402

_spec = importlib.util.spec_from_file_location("kernel_src", os.path.join(HERE, "kernel-src.py"))
ks = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(ks)


def git(d, *args):
    return subprocess.run(["git", "-C", d, *args], check=True, capture_output=True, text=True).stdout.strip()


def files(d):
    """The files under d, by their paths in it."""
    return sorted(os.path.relpath(os.path.join(r, f), d) for r, _, fs in os.walk(d) for f in fs)


class PinTest(unittest.TestCase):
    # QEMU's kernel moves with openembedded-core: the pin is read from its
    # recipe at the commit the kas file pins.
    def test_the_kas_files_openembedded_core(self):
        with open(os.path.join(sku.FW, "yocto", "kas", "phone-qemuarm64.yml")) as f:
            m = re.search(r"^  openembedded-core:\n(?:    .*\n)*?    commit: \"?(\w+)\"?$", f.read(), re.M)
        self.assertEqual(ks.OE_CORE, m[1], f"yocto/kas/phone-qemuarm64.yml pins another openembedded-core: set "
                                           f"OE_CORE, and COMMIT to SRCREV_machine:qemuarm64 of {ks.RECIPE} there")
        self.assertRegex(ks.COMMIT, r"^[0-9a-f]{40}$")

    # What is fetched is what the checks read.
    def test_paths(self):
        want = ks.paths()
        self.assertEqual(want, sku.kernel_paths())
        self.assertEqual(want, sorted(set(want)))
        for d in sku.KERNEL_DIRS:
            self.assertIn(d, want)
        for b in sku.names("boards"):
            for p in sku.load("boards", b).get("part", []):
                for d in sku.part_drivers(p):
                    self.assertTrue(d in want or d.startswith("drivers/pinctrl/"), d)
        self.assertIn("drivers/media/i2c/imx258.c", want)


class Upstream(unittest.TestCase):
    """A repository standing in for linux-yocto, and build/ beside it."""

    FILES = {
        "Makefile": "VERSION = 6\n",
        "Documentation/x.yaml": "x: one\n",
        "arch/arm64/boot/dts/qcom/x.dts": '#include "x.dtsi"\n',
        "arch/arm64/boot/dts/qcom/x.dtsi": "/ { };\n",
        "drivers/pinctrl/qcom/pinctrl-x.c": "x_pdc_map\n",
        "drivers/media/i2c/imx258.c": '"sony,imx258"\n',
        "drivers/media/i2c/other.c": "\n",
        "include/dt-bindings/x.h": "\n",
    }
    PATHS = ["arch/arm64/boot/dts", "drivers/media/i2c/imx258.c", "drivers/missing.c", "drivers/pinctrl"]
    GOT = ["arch/arm64/boot/dts/qcom/x.dts", "arch/arm64/boot/dts/qcom/x.dtsi", "drivers/media/i2c/imx258.c",
           "drivers/pinctrl/qcom/pinctrl-x.c"]

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = tmp.name
        self.up = os.path.join(self.tmp, "linux-yocto")
        os.makedirs(self.up)
        git(self.up, "init", "-q")
        git(self.up, "config", "uploadpack.allowAnySHA1InWant", "true")
        for path, text in self.FILES.items():
            self.put(path, text)
        self.commit = self.commit_all("one")
        self.dir = os.path.join(self.tmp, "build", "kernel-src")
        self.paths = list(self.PATHS)
        for name, value in (("URL", "file://" + self.up), ("COMMIT", self.commit)):
            p = mock.patch.object(ks, name, value)
            p.start()
            self.addCleanup(p.stop)
        p = mock.patch.object(ks, "paths", lambda: self.paths)
        p.start()
        self.addCleanup(p.stop)

    def put(self, path, text):
        path = os.path.join(self.up, path)
        if text is None:
            os.remove(path)
            return
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w") as f:
            f.write(text)

    def commit_all(self, msg):
        git(self.up, "add", "-A")
        git(self.up, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false",
            "commit", "-q", "-m", msg)
        return git(self.up, "rev-parse", "HEAD")

    def fetch(self, *downloads):
        with contextlib.redirect_stderr(io.StringIO()):
            return ks.fetch(self.dir, downloads)


class FetchTest(Upstream):
    """fetch from a repository standing in for linux-yocto."""

    def download_dir(self, commit=True, name="downloads"):
        """A Yocto download directory with bitbake's mirror of linux-yocto,
        with the commit or without."""
        dl = os.path.join(self.tmp, name)
        repo = os.path.join(dl, ks.MIRROR)
        os.makedirs(os.path.dirname(repo), exist_ok=True)
        if commit:
            subprocess.run(["git", "clone", "-q", "--mirror", self.up, repo], check=True)
        else:
            os.makedirs(repo)
            git(repo, "init", "-q", "--bare")
        return dl

    # Only what the checks read, at the commit, with its stamp: no .git, no
    # file elsewhere, nothing left beside it; a path the commit lacks is
    # left out (sku.py check names a part's driver it does not find).
    def test_from_the_url(self):
        self.assertIn(f"from file://{self.up} into {self.dir} (3 of 4 paths)", self.fetch())
        self.assertEqual(files(self.dir), sorted(self.GOT + [ks.STAMP]))
        with open(os.path.join(self.dir, ks.STAMP)) as f:
            self.assertEqual(f.read(), self.commit + "\n" + "".join(p + "\n" for p in self.PATHS))
        self.assertEqual(os.listdir(os.path.dirname(self.dir)), ["kernel-src"])
        with open(os.path.join(self.dir, "drivers/media/i2c/imx258.c")) as f:
            self.assertEqual(f.read(), self.FILES["drivers/media/i2c/imx258.c"])

    # The same commit and paths again: nothing fetched (no network needed);
    # another path or another commit: fetched anew.
    def test_fetched_before(self):
        self.fetch()
        with mock.patch.object(ks, "URL", os.path.join(self.tmp, "nowhere")):
            self.assertIn("(fetched before)", self.fetch())
        self.paths.append("drivers/media/i2c/other.c")
        self.assertIn("(4 of 5 paths)", self.fetch())
        self.assertIn("drivers/media/i2c/other.c", files(self.dir))
        self.put("drivers/pinctrl/qcom/pinctrl-x.c", "x_pdc_map, two\n")
        os.remove(os.path.join(self.up, "arch/arm64/boot/dts/qcom/x.dtsi"))
        with mock.patch.object(ks, "COMMIT", self.commit_all("two")):
            self.fetch()
        self.assertNotIn("arch/arm64/boot/dts/qcom/x.dtsi", files(self.dir))
        with open(os.path.join(self.dir, "drivers/pinctrl/qcom/pinctrl-x.c")) as f:
            self.assertEqual(f.read(), "x_pdc_map, two\n")

    # A download directory whose mirror has the commit is taken before the
    # network; one without it, or a directory that is none, is passed over.
    def test_from_a_download_directory(self):
        dl = self.download_dir()
        with mock.patch.object(ks, "URL", os.path.join(self.tmp, "nowhere")):
            self.assertIn(f"from {os.path.join(dl, ks.MIRROR)} into", self.fetch(os.path.join(self.tmp, "none"), dl))
        self.assertEqual(files(self.dir), sorted(self.GOT + [ks.STAMP]))

    def test_a_download_directory_without_the_commit(self):
        dl = self.download_dir(commit=False)
        self.assertIn(f"from file://{self.up} into", self.fetch(dl))

    # mirror names the mirror fetch takes, so that a caller that must not
    # fetch from the network can tell beforehand; none has the commit: exit
    # 1 and nothing on stdout. Never the network.
    def test_mirror(self):
        def run(*downloads):
            out, err = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                rc = ks.main(["mirror", *downloads])
            return rc, out.getvalue(), err.getvalue()

        none = os.path.join(self.tmp, "none")
        without = self.download_dir(commit=False, name="without")
        first, second = self.download_dir(name="first"), self.download_dir(name="second")
        with mock.patch.object(ks, "URL", os.path.join(self.tmp, "nowhere")):
            self.assertEqual(run(none, without, second), (0, os.path.join(second, ks.MIRROR) + "\n", ""))
            self.assertEqual(run(first, second)[:2], (0, os.path.join(first, ks.MIRROR) + "\n"))
            rc, out, err = run(none, without)
        self.assertEqual((rc, out), (1, ""))
        self.assertIn(f"kernel-src: no mirror of linux-yocto with {self.commit[:12]} in {none}, {without}", err)
        self.assertEqual(ks.mirror([none, without, second]), os.path.join(second, ks.MIRROR))
        with contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(ks.main(["mirror"]), 2)

    # A fetch that fails leaves the tree fetched before as it was, whole, and
    # nothing beside it: never a half tree that passes for a kernel tree.
    def test_a_failed_fetch(self):
        self.fetch()
        before = files(self.dir)
        self.paths.append("drivers/media/i2c/other.c")
        with mock.patch.object(tarfile.TarFile, "extractall", side_effect=OSError(28, "No space left on device")), \
                self.assertRaises(OSError):
            self.fetch()
        with mock.patch.object(ks, "COMMIT", "f" * 40), self.assertRaisesRegex(ks.Bad, "git fetch"):
            self.fetch()
        with mock.patch.object(ks, "URL", os.path.join(self.tmp, "nowhere")), self.assertRaisesRegex(ks.Bad, "git fetch"):
            self.fetch()
        self.assertEqual(files(self.dir), before)
        self.assertEqual(os.listdir(os.path.dirname(self.dir)), ["kernel-src"])
        err = io.StringIO()
        with mock.patch.object(ks, "URL", os.path.join(self.tmp, "nowhere")), contextlib.redirect_stderr(err):
            self.assertEqual(ks.main(["fetch", self.dir]), 1)
        self.assertIn("kernel-src: git fetch", err.getvalue())

    # A commit without the device trees or the pinctrl drivers is no kernel
    # tree (an empty path list would fetch the whole commit).
    def test_no_kernel_tree(self):
        git(self.up, "rm", "-q", "-r", "drivers/pinctrl")
        with mock.patch.object(ks, "COMMIT", self.commit_all("no pinctrl")), \
                self.assertRaisesRegex(ks.Bad, "has no drivers/pinctrl: no kernel tree"):
            self.fetch()
        self.assertFalse(os.path.exists(self.dir))

    def test_usage(self):
        with contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(ks.main(["fetch"]), 2)
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(ks.main(["paths"]), 0)
        self.assertEqual(out.getvalue(), "\n".join(self.PATHS) + "\n")


def read(d, path):
    with open(os.path.join(d, path)) as f:
        return f.read()


class PatchTest(Upstream):
    """patch: a fetched tree with the device tree hunks of a stand-in
    kario-bsp's kernel patches, for its machine's board."""

    APPEND = ('SRC_URI:append:kario-x = " file://x.cfg file://0001-dts.patch"',
              'SRC_URI:append:x = " file://0002-driver.patch"',
              'SRC_URI:append:other = " file://0003-other.patch"')
    BOARD_TREE = '#include "x.dtsi"\n/ { model = "x"; };\n'
    DTSI = "/ { };\nx_label: node { };\n"

    def setUp(self):
        super().setUp()
        # build/ in a work tree, as kario's is.
        git(self.tmp, "init", "-q")
        self.patched = os.path.join(self.tmp, "build", "kernel-src-bsp")
        self.bsp = os.path.join(self.tmp, "kario-bsp")
        self.layer = os.path.join(self.bsp, "meta-kario-x")
        self.files = os.path.join(self.layer, "recipes-kernel", "linux", "files")
        for path, text in {
            "conf/layer.conf": "\n",
            "conf/machine/kario-x.conf": 'MACHINEOVERRIDES =. "x:"\nPREFERRED_PROVIDER_virtual/kernel = "linux-yocto"\n',
            "recipes-kernel/linux/files/x.cfg": "CONFIG_X=y\n",
        }.items():
            path = os.path.join(self.layer, path)
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, "w") as f:
                f.write(text)
        # The board's tree and a label in the file it includes, beside a
        # binding (not fetched) and a pinctrl driver (fetched); a driver's
        # patch alone; another machine's tree.
        self.write_patch("0001-dts.patch", {
            "arch/arm64/boot/dts/qcom/x-board.dts": self.BOARD_TREE,
            "arch/arm64/boot/dts/qcom/x.dtsi": self.DTSI,
            "Documentation/x.yaml": "x: one\nboard: x\n",
            "drivers/pinctrl/qcom/pinctrl-x.c": "x_pdc_map, the board's\n",
        })
        self.write_patch("0002-driver.patch", {"drivers/media/i2c/imx258.c": '"sony,imx258", "x"\n'})
        self.write_patch("0003-other.patch", {"arch/arm64/boot/dts/qcom/other.dts": "/ { };\n"})
        self.append(*self.APPEND)
        git(self.bsp, "init", "-q")
        self.bsp_commit = self.commit_bsp("one")
        self.board = {"id": "x", "machine": "kario-x", "dtb": "x-board.dtb"}
        for p in (mock.patch.dict(os.environ, {sku.BSP_LAYERS: self.layer}),
                  mock.patch.object(ks, "boards", lambda: [self.board])):
            p.start()
            self.addCleanup(p.stop)

    def write_patch(self, name, change, before=None):
        """The patch of change to linux-yocto's files (None: removed), made
        on before's changes when given, into the layer's files/."""
        for step in ([before] if before else []) + [change]:
            for path, text in step.items():
                self.put(path, text)
            top = self.commit_all(name)
        with open(os.path.join(self.files, name), "w") as f:
            f.write(git(self.up, "format-patch", "-1", "--stdout", top) + "\n")
        git(self.up, "checkout", "-q", "--detach", self.commit)

    def append(self, *lines):
        with open(os.path.join(self.layer, "recipes-kernel", "linux", "linux-yocto_%.bbappend"), "w") as f:
            f.write('FILESEXTRAPATHS:prepend:kario-x := "${THISDIR}/files:"\n' + "".join(l + "\n" for l in lines))

    def commit_bsp(self, msg):
        git(self.bsp, "add", "-A")
        git(self.bsp, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false",
            "commit", "-q", "-m", msg)
        return git(self.bsp, "rev-parse", "HEAD")

    def patch(self):
        return ks.patch(self.patched, self.dir)

    def stamp(self, commit):
        out = read(self.dir, ks.STAMP)
        for name in ("0001-dts.patch", "0002-driver.patch"):
            path = os.path.join(self.files, name)
            with open(path, "rb") as f:
                out += f"{commit} {hashlib.sha256(f.read()).hexdigest()} {sku.shown(path)}\n"
        return out

    # Of the machine's patches, only the hunks in the device tree sources, in
    # a copy: the fetched tree is left as it was; the patch of a driver
    # alone and another machine's are not applied. The copy's stamp keys it
    # by the fetch's (linux-yocto's commit and paths), kario-bsp's commit and
    # each patch's digest.
    def test_the_device_tree_hunks(self):
        self.fetch()
        fetched = files(self.dir)
        self.assertEqual(self.patch(), f"kernel tree: linux-yocto {self.commit[:12]} from {self.dir} with the device "
                                       f"tree hunks of 0001-dts.patch into {self.patched}")
        self.assertEqual(files(self.patched), sorted(self.GOT + ["arch/arm64/boot/dts/qcom/x-board.dts", ks.STAMP]))
        self.assertEqual(read(self.patched, "arch/arm64/boot/dts/qcom/x-board.dts"), self.BOARD_TREE)
        self.assertEqual(read(self.patched, "arch/arm64/boot/dts/qcom/x.dtsi"), self.DTSI)
        for path in ("drivers/pinctrl/qcom/pinctrl-x.c", "drivers/media/i2c/imx258.c"):
            self.assertEqual(read(self.patched, path), self.FILES[path])
        self.assertEqual(files(self.dir), fetched)
        self.assertEqual(read(self.dir, "arch/arm64/boot/dts/qcom/x.dtsi"), self.FILES["arch/arm64/boot/dts/qcom/x.dtsi"])
        self.assertEqual(read(self.patched, ks.STAMP), self.stamp(self.bsp_commit))
        self.assertEqual(sorted(os.listdir(os.path.dirname(self.patched))), ["kernel-src", "kernel-src-bsp"])
        self.assertIn("x_label", sku.dt_labels(self.patched, "x-board.dtb"))

    # The same fetch, commit and patches again: nothing to do; another
    # kario-bsp commit or another fetch: patched anew.
    def test_patched_before(self):
        self.fetch()
        self.patch()
        self.assertIn("(patched before)", self.patch())
        with open(os.path.join(self.bsp, "README"), "w") as f:
            f.write("two\n")
        two = self.commit_bsp("two")
        self.assertNotIn("(patched before)", self.patch())
        self.assertEqual(read(self.patched, ks.STAMP), self.stamp(two))
        self.paths.append("drivers/media/i2c/other.c")
        self.fetch()
        self.assertNotIn("(patched before)", self.patch())
        self.assertIn("drivers/media/i2c/other.c", files(self.patched))
        self.assertEqual(read(self.patched, ks.STAMP), self.stamp(two))

    # A patch that does not apply (made on another tree; adding a tree
    # linux-yocto has, as when upstream takes it) fails, naming the patch
    # and git's reason, and leaves the copy made before as it was: never a
    # tree without the boards' trees passing for the patched one.
    def test_a_patch_that_does_not_apply(self):
        self.fetch()
        self.patch()
        before, stamp = files(self.patched), read(self.patched, ks.STAMP)
        dtsi = "arch/arm64/boot/dts/qcom/x.dtsi"
        self.write_patch("0001-dts.patch", {dtsi: "/ { other; };\nx_label: node { };\n"}, before={dtsi: "/ { other; };\n"})
        with self.assertRaisesRegex(ks.Bad, rf"(?s)0001-dts\.patch \(.*linux-yocto_%\.bbappend\) does not apply on "
                                            rf"linux-yocto {self.commit[:12]}: .*{re.escape(dtsi)}.*: no kernel tree$"):
            self.patch()
        tree = "arch/arm64/boot/dts/qcom/x.dts"
        self.write_patch("0001-dts.patch", {tree: self.BOARD_TREE}, before={tree: None})
        with self.assertRaisesRegex(ks.Bad, rf"(?s)does not apply on linux-yocto \w+: .*{re.escape(tree)}"):
            self.patch()
        self.assertEqual(files(self.patched), before)
        self.assertEqual(read(self.patched, ks.STAMP), stamp)
        self.assertEqual(sorted(os.listdir(os.path.dirname(self.patched))), ["kernel-src", "kernel-src-bsp"])
        err = io.StringIO()
        with contextlib.redirect_stderr(err):
            self.assertEqual(ks.main(["patch", self.patched, self.dir]), 1)
        self.assertRegex(err.getvalue(), r"^kernel-src: .*0001-dts\.patch .* does not apply")

    # A board whose tree the patches do not add (its patch left out of the
    # append, renamed) fails; so does a patch the append names that is not
    # beside it, one with parameters, one put where bitbake's order is not
    # followed, no BSP layers and a tree fetch did not make.
    def test_never_without_the_boards_trees(self):
        self.fetch()
        self.append('SRC_URI:append:kario-x = " file://x.cfg file://0002-driver.patch"')
        with self.assertRaisesRegex(ks.Bad, rf"^board x: x-board\.dtb is neither in linux-yocto {self.commit[:12]} nor "
                                            r"added by the patches of machine kario-x's linux-yocto appends \(none with "
                                            r"a device tree\): no kernel tree$"):
            self.patch()
        self.append('SRC_URI:append:kario-x = " file://0009-gone.patch"')
        with self.assertRaisesRegex(ks.Bad, r"linux-yocto_%\.bbappend: 0009-gone\.patch is not beside it \(in files/\)"):
            self.patch()
        self.append('SRC_URI:append:kario-x = " file://0001-dts.patch;apply=no"')
        with self.assertRaisesRegex(ks.Bad, "file://0001-dts.patch;apply=no: kernel-src.py applies no patch with parameters"):
            self.patch()
        self.append('SRC_URI:prepend:kario-x = "file://0001-dts.patch "')
        with self.assertRaisesRegex(sku.Bad, "tools/sku.py reads a kernel append's patches only as SRC_URI"):
            self.patch()
        self.append(*self.APPEND)
        with mock.patch.dict(os.environ, {sku.BSP_LAYERS: ""}), \
                self.assertRaisesRegex(ks.Bad, r"no BSP layers \(KARIO_BSP_LAYERS; make bsp-fetch"):
            self.patch()
        with self.assertRaisesRegex(ks.Bad, f"{re.escape(self.up)} is no tree kernel-src.py fetched"):
            ks.patch(self.patched, self.up)
        self.assertFalse(os.path.exists(self.patched))
        with contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(ks.main(["patch", self.patched]), 2)


class SkuCheckTest(unittest.TestCase):
    # make sku-check's kernel tree (PHONE_KERNEL_SRC, with KARIO_BSP_LAYERS)
    # has the own tree of every board whose machine builds linux-yocto, the
    # QCM6490 carriers' among them: none is checked against a stand-in or
    # skipped. A tree given as it is (no stamp of kernel-src.py's) may lack
    # them.
    def test_every_boards_own_tree(self):
        src = os.environ.get("PHONE_KERNEL_SRC", "")
        if not src or not os.environ.get(sku.BSP_LAYERS):
            self.skipTest("no kernel tree or no BSP layers (make sku-check gives both)")
        built = []
        for name in sku.names("boards"):
            board = sku.load("boards", name)
            conf = sku.machine_conf(board)
            if "dtb" in board and conf and sku.kernel_provider(conf[1]) == "linux-yocto":
                built.append(board)
        self.assertLessEqual({"qcm6490-ref", "qcm6490-flip"}, {b["id"] for b in built})
        missing = [b["dtb"] for b in built if sku.dt_files(src, b["dtb"], missing_ok=True) is None]
        if missing and not os.path.exists(os.path.join(src, ks.STAMP)):
            self.skipTest(f"PHONE_KERNEL_SRC={src}, a tree as it is, lacks {', '.join(missing)}")
        self.assertEqual(missing, [], f"make sku-check's kernel tree {src}")


if __name__ == "__main__":
    unittest.main()
