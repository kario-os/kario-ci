#!/usr/bin/env python3
"""Test files/phone-fw-check.py and phone-fwcheck.bbclass (the image's
firmware against its device tree, 24-sku-framework.md §8.1) on device
trees and root file systems made up here, without an image build.

The trees stand in for a QCM6490 SKU's merged tree: sc7280.dtsi's
remoteprocs, the GPU's zap shader, IPA and Venus, with the firmware-name
the SKU's overlay gives them (tools/sku.py, the board's [firmware]). The
check must take an image with every file an enabled node names, in any
directory the kernel's loader looks in and through the image's own
symlinks; list a node that is disabled (or under a disabled parent)
without counting it; refuse a missing file and a tree it cannot read.
The class runs it on phone-image only, a missing file a warning unless
PHONE_FIRMWARE_STRICT, which phone-qcm6490.yml sets where the machine
has the product's firmware packages and product.yml (make product)
always; no other kas file has the class or includes phone-qcm6490.yml,
and nothing else of the layer reads the variable.

    fw-check-test.py
"""
import functools
import glob
import importlib.util
import os
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import textwrap
import types
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
FW = os.path.dirname(HERE)
LAYER = os.path.join(HERE, "meta-phone")
CHECK = os.path.join(LAYER, "files", "phone-fw-check.py")
CLASS = os.path.join(LAYER, "classes-recipe", "phone-fwcheck.bbclass")
QCM6490 = os.path.join(HERE, "kas", "phone-qcm6490.yml")
PRODUCT = os.path.join(HERE, "kas", "product.yml")
sys.path.insert(0, os.path.join(FW, "tools"))
import sku  # noqa: E402

spec = importlib.util.spec_from_file_location("phone_fw_check", CHECK)
fwcheck = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fwcheck)

# The nodes of sc7280.dtsi (Linux 6.18) the board's [firmware] names.
NODES = {
    "remoteproc_mpss": "/soc@0/remoteproc@4080000",
    "remoteproc_adsp": "/soc@0/remoteproc@3700000",
    "remoteproc_cdsp": "/soc@0/remoteproc@a300000",
    "remoteproc_wpss": "/soc@0/remoteproc@8a00000",
    "gpu_zap_shader": "/soc@0/gpu@3d00000/zap-shader",
    "ipa": "/soc@0/ipa@1e40000",
    "venus": "/soc@0/video-codec@aa00000",
}
SKU = "ref-t9-qcm6490-4g"
DTB = f"phone-sku-{SKU}.dtb"


def read(*p):
    with open(os.path.join(*p), encoding="utf-8") as f:
        return f.read()


def fdt(nodes):
    """A flattened device tree (version 17) of {path: {property: value}},
    a value bytes, a string or a list of strings; parents made where
    missing."""
    top = {"props": {}, "children": {}}
    for path, props in nodes.items():
        n = top
        for part in [p for p in path.split("/") if p]:
            n = n["children"].setdefault(part, {"props": {}, "children": {}})
        n["props"].update(props)
    body, strings, offsets = bytearray(), bytearray(), {}

    def pad(b):
        return b + b"\0" * (-len(b) % 4)

    def node(name, n):
        body.extend(struct.pack(">I", 1) + pad(name.encode() + b"\0"))
        for k, v in n["props"].items():
            if k not in offsets:
                offsets[k] = len(strings)
                strings.extend(k.encode() + b"\0")
            v = v if isinstance(v, bytes) else b"".join(s.encode() + b"\0" for s in ([v] if isinstance(v, str) else v))
            body.extend(struct.pack(">III", 3, len(v), offsets[k]) + pad(v))
        for child, c in n["children"].items():
            node(child, c)
        body.extend(struct.pack(">I", 2))

    node("", top)
    body.extend(struct.pack(">I", 9))
    off_struct = 40 + 16
    off_strings = off_struct + len(body)
    total = off_strings + len(strings)
    return struct.pack(">10I", 0xD00DFEED, total, off_struct, off_strings, 40, 17, 16, 0,
                       len(strings), len(body)) + bytes(16) + bytes(body) + bytes(strings)


@functools.lru_cache(maxsize=1)
def overlay_names():
    """The firmware-name the SKU's overlay gives each node, by label."""
    o = sku.overlay(sku.resolve(SKU))
    return tuple(re.findall(r'\n&(\w+) \{\n\tfirmware-name = "([^"]+)";\n\};\n', o))


def board_names():
    return dict(overlay_names())


def merged(names=None, over=None):
    """The SKU's merged tree: each node with its firmware-name, status
    okay, the gpu (the zap shader's parent) too; over: {path: props}."""
    names = board_names() if names is None else names
    nodes = {"/": {"model": "Fairphone 5"}, "/soc@0/gpu@3d00000": {"status": "okay"}}
    for label, name in names.items():
        path = NODES[label]
        nodes[path] = {"firmware-name": name} if label == "gpu_zap_shader" else {"firmware-name": name, "status": "okay"}
    nodes["/__symbols__"] = {label: path for label, path in NODES.items()}
    for path, props in (over or {}).items():
        nodes.setdefault(path, {}).update(props)
    return fdt(nodes)


class Image:
    """A root file system and a tree, made up in a temporary directory."""

    def __init__(self, test, tree=None, release="6.18.54-kario"):
        self.dir = tempfile.mkdtemp()
        test.addCleanup(shutil.rmtree, self.dir)
        self.root = os.path.join(self.dir, "rootfs")
        os.makedirs(os.path.join(self.root, "usr", "lib", "modules", release))
        os.symlink("usr/lib", os.path.join(self.root, "lib"))
        self.dtb = os.path.join(self.dir, DTB)
        with open(self.dtb, "wb") as f:
            f.write(merged() if tree is None else tree)

    def put(self, path, data=b"\x7fELF"):
        p = os.path.join(self.root, path)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "wb") as f:
            f.write(data)

    def firmware(self, names=None):
        for name in (board_names() if names is None else names).values():
            self.put("usr/lib/firmware/" + name)

    def link(self, path, target):
        p = os.path.join(self.root, path)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        os.symlink(target, p)

    def check(self):
        r = subprocess.run([sys.executable, CHECK, self.root, self.dtb], stdout=subprocess.PIPE,
                           stderr=subprocess.STDOUT, text=True)
        return r.returncode, r.stdout


class Check(unittest.TestCase):
    def ok(self, img, *want):
        code, out = img.check()
        self.assertEqual(code, 0, out)
        for w in want:
            self.assertIn(w, out)
        return out

    def refused(self, img, *why, code=1):
        got, out = img.check()
        self.assertEqual(got, code, out)
        for w in why:
            self.assertRegex(out, w)
        return out

    # The board's names, what the SKU's overlay gives the base tree.
    def test_the_boards_names(self):
        names = board_names()
        self.assertEqual(set(names), set(NODES))
        self.assertTrue(all(n.startswith("qcom/qcm6490/kario-ref/") for n in names.values()), names)
        img = Image(self)
        img.firmware()
        out = self.ok(img, "7 file(s) the enabled nodes of phone-sku-ref-t9-qcm6490-4g.dtb load: 7 in the image, 0 missing",
                      "present  /soc@0/remoteproc@4080000 (remoteproc_mpss): qcom/qcm6490/kario-ref/modem.mbn "
                      "= /usr/lib/firmware/qcom/qcm6490/kario-ref/modem.mbn",
                      "present  /soc@0/gpu@3d00000/zap-shader (gpu_zap_shader): qcom/qcm6490/kario-ref/a660_zap.mbn")
        self.assertEqual(out.count("present  "), 7, out)

    def test_none_in_an_open_build(self):
        out = self.refused(Image(self), r"MISSING  /soc@0/ipa@1e40000 \(ipa\): qcom/qcm6490/kario-ref/ipa_fws\.mbn",
                           r"7 file\(s\) .*: 0 in the image, 7 missing \(looked in /lib/firmware/updates/6\.18\.54-kario, "
                           r"/lib/firmware/updates, /lib/firmware/6\.18\.54-kario, /lib/firmware\)")
        self.assertEqual(out.count("MISSING"), 7, out)

    def test_one_missing(self):
        names = board_names()
        img = Image(self)
        img.firmware({k: v for k, v in names.items() if k != "venus"})
        out = self.refused(img, r"MISSING  /soc@0/video-codec@aa00000 \(venus\): qcom/qcm6490/kario-ref/venus\.mbn",
                           "6 in the image, 1 missing")
        self.assertEqual(out.count("MISSING"), 1, out)

    # The Fairphone 5's own names, as the base tree has them without the
    # board's [firmware]: the image's files are not there.
    def test_the_base_trees_names(self):
        fp5 = {k: v.replace("kario-ref", "fairphone5") for k, v in board_names().items()}
        img = Image(self, merged(fp5))
        img.firmware()
        self.refused(img, "MISSING  .*qcom/qcm6490/fairphone5/modem.mbn", "0 in the image, 7 missing")

    # A disabled node, or one under a disabled parent, loads nothing.
    def test_disabled(self):
        names = board_names()
        for over, label in (({NODES["venus"]: {"status": "disabled"}}, "venus"),
                            ({"/soc@0/gpu@3d00000": {"status": "disabled"}}, "gpu_zap_shader"),
                            ({NODES["ipa"]: {"status": "fail"}}, "ipa")):
            with self.subTest(label=label):
                img = Image(self, merged(over=over))
                img.firmware({k: v for k, v in names.items() if k != label})
                self.ok(img, f"disabled {NODES[label]} ({label}): {names[label]}", "6 file(s)", "6 in the image, 0 missing")
        img = Image(self, merged(over={NODES["venus"]: {"status": "ok"}}))
        img.firmware()
        self.ok(img, "7 in the image")

    # The kernel's search path: its updates directories first, its
    # release's directories, and the image's symlinks, absolute ones
    # inside the image.
    def test_where_the_loader_looks(self):
        names = board_names()
        img = Image(self)
        img.firmware({k: v for k, v in names.items() if k not in ("ipa", "venus", "remoteproc_cdsp", "remoteproc_wpss")})
        img.put("usr/lib/firmware/updates/6.18.54-kario/" + names["ipa"])
        img.put("usr/lib/firmware/6.18.54-kario/" + names["venus"])
        img.put("usr/lib/firmware/updates/" + names["remoteproc_cdsp"])
        img.link("usr/lib/firmware/" + names["remoteproc_wpss"], "/usr/lib/firmware/updates/wpss.mbn")
        img.put("usr/lib/firmware/updates/wpss.mbn")
        self.ok(img, f"= /usr/lib/firmware/updates/6.18.54-kario/{names['ipa']}",
                f"= /usr/lib/firmware/6.18.54-kario/{names['venus']}",
                f"= /usr/lib/firmware/updates/{names['remoteproc_cdsp']}",
                f"{names['remoteproc_wpss']} = /usr/lib/firmware/updates/wpss.mbn", "7 in the image")
        # The updates directory over the base one.
        img.put("usr/lib/firmware/updates/" + names["remoteproc_mpss"])
        self.ok(img, f"{names['remoteproc_mpss']} = /usr/lib/firmware/updates/{names['remoteproc_mpss']}")

    def test_links(self):
        names = board_names()
        img = Image(self)
        img.firmware({k: v for k, v in names.items() if k != "remoteproc_mpss"})
        # Dangling, a directory and a loop are not the file.
        img.link("usr/lib/firmware/" + names["remoteproc_mpss"], "modem.mbn.signed")
        self.refused(img, r"MISSING  .*: qcom/qcm6490/kario-ref/modem\.mbn\n", "1 missing")
        os.remove(os.path.join(img.root, "usr/lib/firmware", names["remoteproc_mpss"]))
        img.link("usr/lib/firmware/" + names["remoteproc_mpss"], ".")
        self.refused(img, "1 missing")
        os.remove(os.path.join(img.root, "usr/lib/firmware", names["remoteproc_mpss"]))
        img.link("usr/lib/firmware/" + names["remoteproc_mpss"], "modem.mbn")
        self.refused(img, "1 missing")
        # An absolute link to the host's file system stays in the image.
        host = os.path.join(img.dir, "host-modem.mbn")
        with open(host, "wb") as f:
            f.write(b"\x7fELF")
        os.remove(os.path.join(img.root, "usr/lib/firmware", names["remoteproc_mpss"]))
        img.link("usr/lib/firmware/" + names["remoteproc_mpss"], host)
        self.refused(img, "1 missing")
        # /lib itself an absolute link.
        os.remove(os.path.join(img.root, "lib"))
        img.link("lib", "/usr/lib")
        os.remove(os.path.join(img.root, "usr/lib/firmware", names["remoteproc_mpss"]))
        img.put("usr/lib/firmware/" + names["remoteproc_mpss"])
        self.ok(img, "7 in the image")

    # A remoteproc's two files (the firmware and its dtb image), each
    # looked for; and nodes without a label, by their path.
    def test_every_string(self):
        adsp = re.escape(NODES["remoteproc_adsp"])
        img = Image(self, merged(over={NODES["remoteproc_adsp"]: {"firmware-name": ["qcom/x/adsp.mbn", "qcom/x/adsp_dtb.mbn"]},
                                       "/soc@0/wifi@17a10040": {"firmware-name": "ath11k/wpss.mdt"}}))
        img.firmware()
        img.put("usr/lib/firmware/qcom/x/adsp.mbn")
        self.refused(img, rf"present  {adsp} \(remoteproc_adsp\): qcom/x/adsp\.mbn = ",
                     rf"MISSING  {adsp} \(remoteproc_adsp\): qcom/x/adsp_dtb\.mbn\n",
                     r"MISSING  /soc@0/wifi@17a10040: ath11k/wpss\.mdt\n", r"9 file\(s\) .*: 7 in the image, 2 missing")

    # No modules: the release directories are left out.
    def test_no_modules(self):
        img = Image(self)
        shutil.rmtree(os.path.join(img.root, "usr/lib/modules"))
        img.firmware()
        self.ok(img, "(looked in /lib/firmware/updates, /lib/firmware)")

    def test_not_a_tree(self):
        tree = merged()
        for data, why in ((b"", "shorter than a device tree's header"),
                          (b"\0" * 64, "not a flattened device tree"),
                          (tree[:200], "cut short"),
                          (tree[:56] + struct.pack(">I", 0x10) + tree[60:], "token 16 at 56"),
                          (tree[:56] + struct.pack(">I", 2) + tree[60:], "an end of node at 56 outside any node")):
            with self.subTest(why=why):
                self.refused(Image(self, data), why, code=2)
        img = Image(self)
        os.remove(img.dtb)
        self.refused(img, "No such file", code=2)

    def test_the_parser(self):
        tree = fwcheck.nodes(merged())
        paths = [p for p, _, _ in tree]
        self.assertEqual(paths[0], "/")
        for path in NODES.values():
            self.assertIn(path, paths)
        zap = paths.index(NODES["gpu_zap_shader"])
        self.assertEqual(tree[tree[zap][2]][0], "/soc@0/gpu@3d00000")
        self.assertEqual(fwcheck.strings(tree[zap][1]["firmware-name"]), [board_names()["gpu_zap_shader"]])
        self.assertEqual(fwcheck.strings(b"a\0b\0"), ["a", "b"])


class D:
    def __init__(self, **v):
        self.v = v
        self.flags = {}

    def getVar(self, name):
        return self.v.get(name, "")

    def appendVar(self, name, value):
        self.v[name] = self.v.get(name, "") + value

    def appendVarFlag(self, var, flag, value):
        self.flags[(var, flag)] = self.flags.get((var, flag), "") + value


def function(name):
    """The class's python function, as bitbake runs it: a function of d."""
    m = re.search(rf"^python {name}\(\) \{{\n(.*?)^\}}", read(CLASS), re.M | re.S)
    return f"def {name}(d):\n" + textwrap.indent(textwrap.dedent(m.group(1)), "    ")


def inline(text, var):
    """A variable's ${@...} expression, as a function of d."""
    m = re.search(rf'^\s*{var} \??\?= "\$\{{@(.*)\}}"$', text, re.M)
    return lambda d: eval(m.group(1), {"d": d})


def includes(path):
    """The kas files a kas file includes (header: includes:, paths from the
    repository's top), and the ones those include."""
    out, todo = [], [path]
    while todo:
        m = re.search(r"(?m)^  includes:\n((?:    - .*\n)+)", read(todo.pop()))
        for inc in re.findall(r"(?m)^    - (\S+)$", m.group(1) if m else ""):
            if os.path.join(FW, inc) not in out:
                out.append(os.path.join(FW, inc))
                todo.append(os.path.join(FW, inc))
    return out


class Class(unittest.TestCase):
    def run_it(self, img, name="phone_fw_check", **v):
        log = {"note": [], "warn": [], "error": []}
        bb = types.SimpleNamespace(note=lambda m: log["note"].append(m), warn=lambda m: log["warn"].append(m))
        oe = types.SimpleNamespace(qa=types.SimpleNamespace(
            handle_error=lambda qa, m, d: log["error"].append((qa, m))))
        d = D(**{"PN": "phone-image", "PHONE_FW_CHECK": CHECK, "IMAGE_ROOTFS": img.root if img else "",
                 "DEPLOY_DIR_IMAGE": img.dir if img else "", "PHONE_FIRMWARE_DTB": DTB,
                 "PHONE_FIRMWARE_STRICT": "0", "PHONE_FIRMWARE_IMAGES": "phone-image", **v})
        g = {"bb": bb, "oe": oe, "os": os}
        exec(function(name), g)
        g[name](d)
        return log, d

    def test_open(self):
        log, _ = self.run_it(Image(self))
        self.assertEqual(log["error"], [])
        self.assertEqual(len(log["warn"]), 1)
        self.assertIn("the image lacks firmware that phone-sku-ref-t9-qcm6490-4g.dtb names:\n", log["warn"][0])
        self.assertIn("MISSING  /soc@0/remoteproc@4080000 (remoteproc_mpss)", log["warn"][0])
        self.assertIn('PHONE_FIRMWARE_STRICT = "1"', log["warn"][0])
        self.assertIn("7 missing", log["note"][0])

    def test_strict(self):
        log, _ = self.run_it(Image(self), PHONE_FIRMWARE_STRICT="1")
        self.assertEqual(log["warn"], [])
        self.assertEqual([qa for qa, _ in log["error"]], ["firmware-files"])
        self.assertIn("MISSING", log["error"][0][1])
        img = Image(self)
        img.firmware()
        log, _ = self.run_it(img, PHONE_FIRMWARE_STRICT="1")
        self.assertEqual((log["warn"], log["error"]), ([], []))
        self.assertIn("phone-fwcheck: the firmware phone-sku-ref-t9-qcm6490-4g.dtb names, and where the image has it:\npresent",
                      log["note"][0])

    def test_unreadable_or_no_tree(self):
        log, _ = self.run_it(Image(self, b"\0" * 64))
        self.assertEqual([qa for qa, _ in log["error"]], ["firmware-files"])
        self.assertIn("not a flattened device tree", log["error"][0][1])
        log, _ = self.run_it(Image(self), PHONE_FIRMWARE_DTB="")
        self.assertIn("no device tree to check the image's firmware against", log["error"][0][1])

    # The machine's tree by its KERNEL_DEVICETREE path, its file in the
    # deploy directory by its name.
    def test_the_tree(self):
        dtb = inline(read(CLASS), "PHONE_FIRMWARE_DTB")
        self.assertEqual(dtb(D(PHONE_SKU=SKU, PHONE_SKU_DTB="qcm6490-fairphone-fp5.dtb",
                               KERNEL_DEVICETREE="qcom/qcm6490-fairphone-fp5.dtb")), DTB)
        self.assertEqual(dtb(D(KERNEL_DEVICETREE="qcom/qcm6490-fairphone-fp5.dtb qcom/x.dtb")), "qcom/qcm6490-fairphone-fp5.dtb")
        self.assertEqual(dtb(D()), "")
        img = Image(self)
        os.rename(img.dtb, os.path.join(img.dir, "qcm6490-fairphone-fp5.dtb"))
        log, _ = self.run_it(img, PHONE_FIRMWARE_DTB="qcom/qcm6490-fairphone-fp5.dtb")
        self.assertIn("the image lacks firmware that qcm6490-fairphone-fp5.dtb names:\n", log["warn"][0])

    # phone-image only: IMAGE_CLASSES gives the class to the initramfs too.
    def test_which_images(self):
        _, d = self.run_it(None, "__anonymous", PHONE_SKU_DTB="qcm6490-fairphone-fp5.dtb")
        self.assertEqual(d.getVar("IMAGE_QA_COMMANDS"), " phone_fw_check")
        self.assertEqual(d.flags[("do_image_qa", "depends")], " virtual/kernel:do_deploy phone-sku:do_deploy")
        _, d = self.run_it(None, "__anonymous")
        self.assertEqual(d.flags[("do_image_qa", "depends")], " virtual/kernel:do_deploy")
        for pn in ("phone-initramfs", "phone-image-dev"):
            _, d = self.run_it(None, "__anonymous", PN=pn)
            self.assertEqual((d.getVar("IMAGE_QA_COMMANDS"), d.flags), ("", {}), pn)


class Wiring(unittest.TestCase):
    def test_the_class(self):
        cls = read(CLASS)
        self.assertIn("files/phone-fw-check.py", cls)
        self.assertIn('ERROR_QA:append = " firmware-files"', cls)
        self.assertIn('do_image_qa[file-checksums] += "${PHONE_FW_CHECK}:True"', cls)
        self.assertIn('PHONE_FIRMWARE_STRICT ??= "0"', cls)

    # The QCM6490 images have it, strict where the machine has the
    # product's firmware packages and in every product build; the 6T's and
    # QEMU's do not: none of their kas files gives the class or includes
    # phone-qcm6490.yml, and nothing but the class reads the variable, so
    # product.yml's leaves their images as they were.
    def test_the_kas_files(self):
        kas = read(QCM6490)
        self.assertRegex(kas, r'(?m)^    IMAGE_CLASSES \+= "phone-fwcheck"$')
        strict = inline(kas, "PHONE_FIRMWARE_STRICT")
        self.assertIn('PHONE_FIRMWARE_STRICT ?= "', kas)
        self.assertEqual(strict(D()), "0")
        self.assertEqual(strict(D(PHONE_QCM6490_FIRMWARE=" ")), "0")
        self.assertEqual(strict(D(PHONE_QCM6490_FIRMWARE="firmware-kario-qcm6490")), "1")
        self.assertRegex(read(PRODUCT), r'(?m)^    PHONE_FIRMWARE_STRICT = "1"$')
        self.assertEqual(includes(os.path.join(HERE, "kas", "phone-fajita-ab.yml")),
                         [os.path.join(HERE, "kas", f) for f in ("phone-fajita.yml", "phone-qemuarm64.yml")])
        for path in glob.glob(os.path.join(HERE, "kas", "**", "*.yml"), recursive=True):
            if path != QCM6490:
                self.assertNotIn("phone-fwcheck", read(path), path)
                self.assertNotIn(QCM6490, includes(path), path)
            if path not in (QCM6490, PRODUCT):
                self.assertNotIn("PHONE_FIRMWARE_STRICT", read(path), path)
        for pattern in ("*.bb*", "*.conf", "*.inc"):
            for path in glob.glob(os.path.join(LAYER, "**", pattern), recursive=True):
                if path != CLASS:
                    self.assertNotIn("phone-fwcheck", read(path), path)
                    self.assertNotIn("PHONE_FIRMWARE_STRICT", read(path), path)


if __name__ == "__main__":
    unittest.main()
