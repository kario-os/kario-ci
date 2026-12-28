#!/usr/bin/env python3
"""Test files/phone-licenses.py and phone-licenses.bbclass (the licences
and NOTICE files of an image's packages on the phone, 24-sku-framework.md
§8.5) on licence directories, sources and pkgdata made up here, without
an image build.

The class must name each file do_populate_lic copies by its path in the
source as license.bbclass names it (<name>.<n> where files of one base
name differ), copy each NOTICE file of the fetched source that
LIC_FILES_CHKSUM does not name (not under .git, not a link, not too
large), give each package of the image and of its initramfs the files
license_image.bbclass gives it, and run on target recipes (the NOTICEs)
and the images it is told of (the file) only, and give the generator what
it decides by: the recipe's PHONE_LICENSE_TEXTS, the layers of its
recipe, appends and includes, and those of a package's licences with a
generic text Yocto ships (oe-core's, a public layer's, never a private
layer's LICENSE_PATH). The generator must keep each text once, name the
files, mark the NOTICEs, list by its licence's name alone a package under
a vendor's licence (CLOSED, a name with "proprietary", a pattern of
PHONE_LICENSES_WITHHELD, one without a generic text of a recipe of a
private layer, as the private BSP repository's) unless its recipe lets its
texts go, and one whose recipe withholds them, and write the same bytes
for the same contents; its dev mode gives the dev build Kario's own
licence, its Go modules' texts and the notices phone-fw's recipe names.
scripts/license-check.py must refuse a notice of the Shell's third-party
data (ime/data) phone-fw's PHONE_LICENSE_NOTICES does not name, names by
another md5, or names while the tree lacks it.

    licenses-test.py
"""
import glob
import hashlib
import importlib.util
import io
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import textwrap
import types
import unittest
import zipfile

HERE = os.path.dirname(os.path.abspath(__file__))
FW = os.path.dirname(HERE)
LAYER = os.path.join(HERE, "meta-phone")
PACK = os.path.join(LAYER, "files", "phone-licenses.py")
CLASS = os.path.join(LAYER, "classes-global", "phone-licenses.bbclass")
BASE = os.path.join(HERE, "kas", "phone-qemuarm64.yml")
CHECK = os.path.join(FW, "scripts", "license-check.py")
FW_RECIPE = os.path.join(LAYER, "recipes-phone", "phone-fw", "phone-fw_0.1.bb")

spec = importlib.util.spec_from_file_location("phone_licenses", PACK)
pack = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pack)
spec = importlib.util.spec_from_file_location("license_check", CHECK)
check = importlib.util.module_from_spec(spec)
spec.loader.exec_module(check)

APACHE = b"Apache License\nVersion 2.0, January 2004\n"
PICO_NOTICE = b"Copyright (C) 2008-2009 SVOX AG, Baslerstr. 30, 8048 Zuerich, Switzerland\n"
AOM = b"Alliance for Open Media Patent License 1.0\n\n1. License Terms.\n"


def md5(data):
    return hashlib.md5(data).hexdigest()


def read(*p):
    with open(os.path.join(*p), encoding="utf-8") as f:
        return f.read()


def write(path, data=b"x"):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "wb") as f:
        f.write(data if isinstance(data, bytes) else data.encode())


def meta(files=None, notices=(), texts="", layers=("meta-phone",)):
    """A recipe's phone-licenses.json as the class writes it."""
    return {"files": files or {}, "notices": list(notices), "texts": texts, "layers": list(layers)}


def licdir(root, recipe, files, meta=None):
    d = os.path.join(root, recipe)
    for name, data in files.items():
        write(os.path.join(d, name), data)
    write(os.path.join(d, "recipeinfo"), "PV: 1.0\nPR: r0\nLICENSE: x\n")
    if meta is not None:
        write(os.path.join(d, pack.META), json.dumps(meta))
    return d


def unzip(path):
    with zipfile.ZipFile(path) as z:
        return json.loads(z.read("index.json"))["packages"], {n: z.read(n) for n in z.namelist() if n != "index.json"}


def words(path, name):
    """The words of a class' ?= default, over its continued lines."""
    m = re.search(rf'^{name} \?\??= "((?:[^"\\]|\\\n)*)"$', read(path), re.M)
    return m.group(1).replace("\\\n", " ").split()


# The rule's cases: recipe, its licences, those of them with a generic text
# Yocto ships, its phone-licenses.json (None: none, an older build's; texts
# true or false: the class before PHONE_LICENSE_TEXTS was "1" or "0"),
# whether its texts are withheld. Recipes like the private BSP
# repository's DEMO ones first: their licences' texts are in their layer's
# LICENSE_PATH, which do_populate_lic copies as generic ones, but in no
# public layer's.
VENDORS = (
    ("camera-tuning-demo", ["Qualcomm-DEMO-Proprietary"], [], meta(layers=["meta-vendor-demo"]), True),
    ("factory-kit-demo", ["ODM-DEMO-Proprietary"], [], meta(layers=["meta-vendor-demo"]), True),
    ("modem-fw-demo", ["Module-DEMO-Proprietary"], [], meta(layers=["meta-module-demo"]), True),
    ("closed-app-demo", ["CLOSED"], [], meta(layers=["meta-product-demo"]), True),
    # A private layer's licence by any name, and a public recipe a private
    # layer appends to that has one; not a private recipe or append of
    # licences with generic texts only (a board's kernel .cfg and .dts).
    ("acme-modem-fw", ["Acme-EULA"], [], meta(layers=["meta-acme"]), True),
    ("linux-firmware-acme", ["Firmware-qcom"], [], meta(layers=["meta", "meta-acme"]), True),
    ("acme-tool", ["MIT"], ["MIT"], meta(layers=["meta-acme"]), False),
    ("linux-yocto", ["GPL-2.0-only"], ["GPL-2.0-only"], meta(layers=["meta", "meta-vendor-demo"]), False),
    # A public recipe's licence without a generic text: linux-firmware's.
    ("linux-firmware", ["Firmware-qcom"], [], meta(layers=["meta"]), False),
    ("fw-proprietary", ["Proprietary"], [], meta(layers=["meta-kario-sdm845"]), True),
    ("fw-lower", ["acme-proprietary"], [], meta(), True),
    ("dual", ["MIT", "ODM-DEMO-Proprietary"], ["MIT"], meta(), True),
    # The recipe's say: "1" lets a vendor's notice go, "0" keeps any back.
    ("sensorhub-demo", ["Qualcomm-DEMO-Proprietary"], [], meta(texts="1", layers=["meta-vendor-demo"]), False),
    ("acme-allowed", ["Acme-EULA"], [], meta(texts="1", layers=["meta-acme"]), False),
    ("mit-held", ["MIT"], ["MIT"], meta(texts="0"), True),
    # PHONE_LICENSES_WITHHELD (the run's: "Acme-Extra-*") adds to the rule.
    ("acme-extra", ["Acme-Extra-1.0"], [], meta(), True),
    ("acme-extra-allowed", ["Acme-Extra-2.0"], [], meta(texts="1"), False),
    # Where the layers are not known, only generic texts go.
    ("legacy-vendor", ["Qualcomm-Proprietary"], [], {"files": {}, "notices": [], "texts": True}, True),
    ("legacy-mit", ["MIT"], ["MIT"], {"files": {}, "notices": [], "texts": True}, False),
    ("legacy-held", ["MIT"], ["MIT"], {"files": {}, "notices": [], "texts": False}, True),
    ("older-eula", ["Acme-EULA"], [], None, True),
    ("older-mit", ["MIT"], ["MIT"], None, False),
    ("no-layer", ["Firmware-qcom"], [], meta(layers=[]), True),
)


class Generator(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp)
        lic = os.path.join(self.tmp, "licenses")
        pico = licdir(lic, "picotts", {"generic_Apache-2.0": APACHE, "NOTICE": PICO_NOTICE},
                      meta({"NOTICE": "lib/NOTICE"}, ["NOTICE"], layers=["meta-oe"]))
        jsrt = licdir(lic, "kario-jsrt", {"generic_Apache-2.0": APACHE, "LICENSE": APACHE}, meta({"LICENSE": "LICENSE"}))
        kernel = licdir(lic, "linux-yocto", {"COPYING": "GPL-2.0 with the syscall note",
                                             "generic_GPL-2.0-with-Linux-syscall-note": "GPL-2.0"})
        vendor = licdir(lic, "fw-vendor", {"LICENSE.qcom": "terms"}, meta(layers=["meta-kario-sdm845"]))
        held = licdir(lic, "fw-held", {"generic_MIT": "MIT"}, meta(texts="0"))
        self.packages = [
            {"name": "libttspico0", "version": "1.0+git0+21089d223e", "recipe": "picotts", "license": "Apache-2.0",
             "licenses": ["Apache-2.0"], "generic": ["Apache-2.0"], "dir": pico, "files": ["NOTICE", "generic_Apache-2.0"]},
            {"name": "libttspico-voice-en-us", "version": "1.0+git0+21089d223e", "recipe": "picotts",
             "license": "Apache-2.0", "licenses": ["Apache-2.0"], "generic": ["Apache-2.0"], "dir": pico,
             "files": ["NOTICE", "generic_Apache-2.0"]},
            {"name": "kario-jsrt", "version": "0.1", "recipe": "kario-jsrt", "license": "Apache-2.0",
             "licenses": ["Apache-2.0"], "generic": ["Apache-2.0"], "dir": jsrt, "files": ["LICENSE", "generic_Apache-2.0"]},
            {"name": "kernel-module-a", "version": "6.18", "recipe": "linux-yocto",
             "license": "GPL-2.0-with-Linux-syscall-note", "licenses": ["GPL-2.0-with-Linux-syscall-note"],
             "generic": ["GPL-2.0-with-Linux-syscall-note"], "dir": kernel,
             "files": ["COPYING", "generic_GPL-2.0-with-Linux-syscall-note"]},
            {"name": "firmware-closed", "version": "1", "recipe": "fw-closed", "license": "CLOSED",
             "licenses": ["CLOSED"], "generic": [], "dir": "", "files": []},
            {"name": "firmware-vendor", "version": "2", "recipe": "fw-vendor", "license": "Proprietary",
             "licenses": ["Proprietary"], "generic": [], "dir": vendor, "files": ["LICENSE.qcom"]},
            {"name": "firmware-held", "version": "3", "recipe": "fw-held", "license": "MIT",
             "licenses": ["MIT"], "generic": ["MIT"], "dir": held, "files": ["generic_MIT"]},
        ]

    def run_pack(self, packages, *more):
        lst, out = os.path.join(self.tmp, "packages.json"), os.path.join(self.tmp, "out", "licenses.zip")
        write(lst, json.dumps(packages))
        r = subprocess.run([sys.executable, PACK, "image", lst, out, *more], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        return out, r.stdout

    def test_the_index(self):
        out, said = self.run_pack(self.packages)
        index, texts = unzip(out)
        self.assertEqual([e["name"] for e in index], sorted(p["name"] for p in self.packages))
        by = {e["name"]: e for e in index}
        pico = by["libttspico0"]
        self.assertEqual((pico["version"], pico["recipe"], pico["license"], pico["withheld"]),
                         ("1.0+git0+21089d223e", "picotts", "Apache-2.0", False))
        self.assertEqual([(f["name"], f["notice"]) for f in pico["files"]], [("Apache-2.0", False), ("lib/NOTICE", True)])
        self.assertEqual(texts[pico["files"][1]["text"]], PICO_NOTICE)
        self.assertEqual(texts[pico["files"][0]["text"]], APACHE)
        # A text is stored once, under its digest, however many packages
        # and recipes have it.
        self.assertEqual(pico["files"][0]["text"], "texts/" + hashlib.sha256(APACHE).hexdigest())
        self.assertEqual(by["kario-jsrt"]["files"][1], {"name": "LICENSE", "text": pico["files"][0]["text"], "notice": False})
        self.assertEqual(len(texts), 4)
        # Without phone-licenses.json (a directory of an older build), a
        # file is shown by its name there.
        self.assertEqual([f["name"] for f in by["kernel-module-a"]["files"]], ["GPL-2.0-with-Linux-syscall-note", "COPYING"])
        for name in ("firmware-closed", "firmware-vendor", "firmware-held"):
            self.assertTrue(by[name]["withheld"], name)
            self.assertEqual(by[name]["files"], [], name)
        self.assertEqual(by["firmware-vendor"]["license"], "Proprietary")
        self.assertIn("7 packages of 6 recipes, 4 texts", said)
        self.assertIn("licence names only (texts withheld): fw-closed (CLOSED), fw-held (MIT), fw-vendor (Proprietary)", said)

    # The patterns add to the rule; they take nothing from it.
    def test_withheld_patterns(self):
        out, _ = self.run_pack(self.packages, "--withheld", "GPL-2.0-with-*")
        by = {e["name"]: e for e in unzip(out)[0]}
        self.assertTrue(by["kernel-module-a"]["withheld"])
        self.assertEqual(by["kernel-module-a"]["files"], [])
        for name in ("firmware-closed", "firmware-vendor", "firmware-held"):
            self.assertTrue(by[name]["withheld"], name)
        self.assertFalse(by["libttspico0"]["withheld"])

    def test_vendor_licences(self):
        lic, packages = os.path.join(self.tmp, "vendors"), []
        for recipe, licenses, generic, m, _ in VENDORS:
            files = {"generic_" + l: "%s's %s" % (recipe, l) for l in licenses if l != "CLOSED"}
            files["LICENSE"] = "%s's terms" % recipe
            d = licdir(lic, recipe, files, m)
            packages.append({"name": recipe, "version": "1", "recipe": recipe, "license": " & ".join(licenses),
                             "licenses": licenses, "generic": generic, "dir": d, "files": sorted(files)})
        public = " ".join(words(CLASS, "PHONE_LICENSES_LAYERS"))
        out, said = self.run_pack(packages, "--withheld", "Acme-Extra-*", "--public", public)
        index, texts = unzip(out)
        by = {e["name"]: e for e in index}
        for recipe, licenses, _, _, held in VENDORS:
            with self.subTest(recipe=recipe):
                self.assertEqual(by[recipe]["withheld"], held)
                self.assertEqual(sorted(f["name"] for f in by[recipe]["files"]),
                                 [] if held else sorted([l for l in licenses if l != "CLOSED"] + ["LICENSE"]))
        self.assertFalse([t for t in texts.values() if any(t.startswith(b"%s's" % r.encode()) for r, *_, h in VENDORS if h)])
        held = sorted("%s (%s)" % (r, " & ".join(lics)) for r, lics, _, _, h in VENDORS if h)
        self.assertIn("licence names only (texts withheld): " + ", ".join(held) + "\n", said)
        # The options before the arguments as after them.
        lst, again = os.path.join(self.tmp, "packages.json"), os.path.join(self.tmp, "again.zip")
        subprocess.run([sys.executable, PACK, "--public", public, "image", "--withheld", "Acme-Extra-*", lst, again],
                       check=True, capture_output=True)
        with open(out, "rb") as a, open(again, "rb") as b:
            self.assertEqual(a.read(), b.read())
        # Without --public every layer is a private one's: only generic
        # texts go, and a recipe's say.
        out, _ = self.run_pack(packages)
        by = {e["name"]: e for e in unzip(out)[0]}
        self.assertTrue(by["linux-firmware"]["withheld"])
        self.assertFalse(by["linux-yocto"]["withheld"])
        self.assertFalse(by["acme-allowed"]["withheld"])

    def test_same_bytes(self):
        out, _ = self.run_pack(self.packages)
        with open(out, "rb") as f:
            first = f.read()
        os.utime(self.packages[0]["dir"], (0, 0))
        out, _ = self.run_pack(list(reversed(self.packages)) + self.packages[:1])
        with open(out, "rb") as f:
            self.assertEqual(f.read(), first)
        with zipfile.ZipFile(io.BytesIO(first)) as z:
            self.assertEqual(z.namelist()[0], "index.json")
            self.assertEqual({i.date_time for i in z.infolist()}, {(1980, 1, 1, 0, 0, 0)})
            self.assertEqual({i.compress_type for i in z.infolist()}, {zipfile.ZIP_DEFLATED})

    def test_usage(self):
        r = subprocess.run([sys.executable, PACK, "image", "x"], capture_output=True, text=True)
        self.assertEqual(r.returncode, 2)

    # A line of a recipe's deployed files keeps their names; it is not
    # counted as a package.
    def test_deployed(self):
        kernel = dict(self.packages[3], name="linux-yocto (deployed)", deployed=["dtb/b.dtb", "Image"])
        out, said = self.run_pack(self.packages + [kernel])
        by = {e["name"]: e for e in unzip(out)[0]}
        self.assertEqual(by["linux-yocto (deployed)"]["deployed"], ["Image", "dtb/b.dtb"])
        self.assertEqual(by["linux-yocto (deployed)"]["files"], by["kernel-module-a"]["files"])
        self.assertNotIn("deployed", by["kernel-module-a"])
        self.assertIn("7 packages of 6 recipes and the deployed files of 1, 4 texts", said)

    # One stored file of several crates (the same base name and checksum):
    # an entry by each crate's path, one text.
    def test_a_file_of_several_paths(self):
        paint = licdir(os.path.join(self.tmp, "licenses"), "phone-paint", {"LICENSE.0": "MIT of a and b", "LICENSE.1": "kario"},
                       dict(meta({"LICENSE.0": "a-1.0/LICENSE", "LICENSE.1": "LICENSE"}), also={"LICENSE.0": ["b-2.0/LICENSE"]}))
        out, said = self.run_pack([{"name": "phone-paint", "version": "0.1", "recipe": "phone-paint", "license": "MIT",
                                    "licenses": ["MIT"], "generic": ["MIT"], "dir": paint, "files": ["LICENSE.0", "LICENSE.1"]}])
        index, texts = unzip(out)
        files = index[0]["files"]
        self.assertEqual([f["name"] for f in files], ["LICENSE", "a-1.0/LICENSE", "b-2.0/LICENSE"])
        self.assertEqual(files[1]["text"], files[2]["text"])
        self.assertEqual(len(texts), 2)
        self.assertIn("2 texts", said)


class Dev(unittest.TestCase):
    # The notices the recipe names in the tree come by the names the image
    # gives them (their paths in the recipe's source).
    def test_kario_and_its_modules(self):
        tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, tmp)
        write(os.path.join(tmp, "LICENSE"), APACHE)
        write(os.path.join(tmp, "yocto/meta-phone/recipes-phone/phone-fw/phone-fw-licenses.inc"), textwrap.dedent('''\
            LICENSE += "& Apache-2.0 & MIT"

            LIC_FILES_CHKSUM += "\\
                file://pkg/mod/github.com/!burnt!sushi/toml@v1.5.0/COPYING;md5=1;spdx=MIT \\
                file://pkg/mod/golang.org/x/sys@v0.47.0/LICENSE;md5=2;spdx=BSD-3-Clause \\
                file://pkg/mod/example.com/gone@v1.0.0/LICENSE;md5=3;spdx=MIT \\
            "
            '''))
        write(os.path.join(tmp, "yocto/meta-phone/recipes-phone/phone-fw/phone-fw_0.1.bb"), textwrap.dedent('''\
            LIC_FILES_CHKSUM = "file://src/${GO_IMPORT}/LICENSE;md5=4"
            PHONE_LICENSE_NOTICES = "\\
                file://src/${GO_IMPORT}/ime/data/NOTICE.CLDR;md5=5 \\
            "
            GO_IMPORT = "github.com/kario-os/kario"
            '''))
        write(os.path.join(tmp, "ime/data/NOTICE.CLDR"), "UNICODE LICENSE V3")
        write(os.path.join(tmp, "vendor/github.com/BurntSushi/toml/COPYING"), "MIT toml")
        write(os.path.join(tmp, "vendor/golang.org/x/sys/LICENSE"), "BSD sys")
        write(os.path.join(tmp, "vendor/golang.org/x/sys/NOTICE"), "sys notice")
        out = os.path.join(tmp, "build/usr/share/phone/licenses.zip")
        r = subprocess.run([sys.executable, PACK, "dev", tmp, out], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        index, texts = unzip(out)
        self.assertEqual(len(index), 1)
        e = index[0]
        self.assertEqual((e["name"], e["recipe"], e["license"], e["withheld"]), ("phone-fw", "phone-fw", "Apache-2.0 & Apache-2.0 & MIT", False))
        self.assertEqual([(f["name"], f["notice"]) for f in e["files"]], [
            ("Apache-2.0", False), ("pkg/mod/github.com/!burnt!sushi/toml@v1.5.0/COPYING", False),
            ("pkg/mod/golang.org/x/sys@v0.47.0/LICENSE", False), ("pkg/mod/golang.org/x/sys@v0.47.0/NOTICE", True),
            ("src/github.com/kario-os/kario/ime/data/NOTICE.CLDR", True)])
        self.assertEqual(texts[e["files"][0]["text"]], APACHE)
        self.assertEqual(texts[e["files"][3]["text"]], b"sys notice")
        self.assertEqual(texts[e["files"][4]["text"]], b"UNICODE LICENSE V3")
        # Again, after a module left vendor/: nothing of it stays.
        os.remove(os.path.join(tmp, "vendor/golang.org/x/sys/NOTICE"))
        subprocess.run([sys.executable, PACK, "dev", tmp, out], check=True, capture_output=True)
        self.assertEqual(len(unzip(out)[0][0]["files"]), 4)

    # make build's file: phone-fw with the input method's four notices, as
    # an image has them.
    def test_the_real_tree(self):
        tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, tmp)
        out = os.path.join(tmp, "licenses.zip")
        subprocess.run([sys.executable, PACK, "dev", FW, out], check=True, capture_output=True)
        index, texts = unzip(out)
        files = {f["name"]: f for f in index[0]["files"] if f["notice"]}
        for name in ("NOTICE.CLDR", "NOTICE.LatinIME", "NOTICE.PinyinIME", "NOTICE.cnchar"):
            with open(os.path.join(FW, "ime", "data", name), "rb") as f:
                self.assertEqual(texts[files["src/github.com/kario-os/kario/ime/data/" + name]["text"]], f.read(), name)

    # The generated include as gomodinc.py writes it: every entry read.
    def test_the_real_include(self):
        inc = read(LAYER, "recipes-phone", "phone-fw", "phone-fw-licenses.inc")
        self.assertRegex(inc, r'(?m)^LICENSE \+= "& .*"$')
        self.assertEqual(len(re.findall(r"file://pkg/mod/([^@\s]+)@([^/\s]+)/([^;\s]+);", inc)), inc.count("file://"))


# scripts/license-check.py: each notice of the input method's data, which
# the Shell embeds, goes onto the phone in phone-fw's PHONE_LICENSE_NOTICES.
class FwNotices(unittest.TestCase):
    def tree(self, notices, named, recipe=True, yocto=True):
        """check.fw_notices of a tree of ime/data's notices whose recipe
        names named (each <path>;md5=<sum> in src/${GO_IMPORT})."""
        root = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, root)
        write(os.path.join(root, "ime", "data", "zh.tsv.gz"), "not a notice")
        for name, data in notices.items():
            write(os.path.join(root, "ime", "data", name), data)
        if yocto:
            os.makedirs(os.path.join(root, "yocto"))
        if recipe:
            write(os.path.join(root, check.FW_RECIPE), 'LICENSE = "Apache-2.0"\nPHONE_LICENSE_NOTICES = "\\\n%s"\n' % "".join(
                "    file://src/${GO_IMPORT}/%s \\\n" % n for n in named))
        return check.fw_notices(root)

    def test_named(self):
        self.assertEqual(self.tree({"NOTICE.CLDR": "unicode", "NOTICE.cnchar": "mit"},
                                   ["ime/data/NOTICE.CLDR;md5=" + md5(b"unicode"), "ime/data/NOTICE.cnchar;md5=" + md5(b"mit")]),
                         [("ime/data/NOTICE.CLDR", None), ("ime/data/NOTICE.cnchar", None)])

    # A notice the recipe does not name, names without its md5 or by
    # another (a new text), or names while the tree lacks it.
    def test_refused(self):
        got = dict(self.tree({"NOTICE.CLDR": "unicode", "NOTICE.new": "apache", "NOTICE.cnchar": "mit 2", "NOTICE.LatinIME": "a"},
                             ["ime/data/NOTICE.CLDR;md5=" + md5(b"unicode"), "ime/data/NOTICE.cnchar;md5=" + md5(b"mit"),
                              "ime/data/NOTICE.LatinIME", "ime/data/NOTICE.gone;md5=" + md5(b"x")]))
        recipe = check.FW_RECIPE
        self.assertEqual(got, {
            "ime/data/NOTICE.CLDR": None,
            "ime/data/NOTICE.LatinIME": "ime/data/NOTICE.LatinIME's md5 is %s, not none (%s's PHONE_LICENSE_NOTICES): read its new "
                                        "text, then name its md5" % (md5(b"a"), recipe),
            "ime/data/NOTICE.new": "ime/data/NOTICE.new goes into the Shell, its notice not onto the phone: name it in %s's "
                                   "PHONE_LICENSE_NOTICES (file://src/${GO_IMPORT}/ime/data/NOTICE.new;md5=%s)" % (recipe, md5(b"apache")),
            "ime/data/NOTICE.cnchar": "ime/data/NOTICE.cnchar's md5 is %s, not %s (%s's PHONE_LICENSE_NOTICES): read its new text, "
                                      "then name its md5" % (md5(b"mit 2"), md5(b"mit"), recipe),
            "ime/data/NOTICE.gone": "%s's PHONE_LICENSE_NOTICES names ime/data/NOTICE.gone, which is not in the tree" % recipe})

    # Without the recipe every notice is refused; without yocto/ (the
    # platform alone) there is nothing to check.
    def test_no_recipe(self):
        got = self.tree({"NOTICE.CLDR": "unicode"}, [], recipe=False)
        self.assertEqual([n for n, _ in got], ["ime/data/NOTICE.CLDR"])
        self.assertIn("its notice not onto the phone", got[0][1])
        self.assertIsNone(self.tree({"NOTICE.CLDR": "unicode"}, [], recipe=False, yocto=False))

    # The tree: the input method's four notices, each named by its md5.
    def test_the_tree(self):
        self.assertEqual(check.fw_notices(), [("ime/data/" + n, None)
                                              for n in ("NOTICE.CLDR", "NOTICE.LatinIME", "NOTICE.PinyinIME", "NOTICE.cnchar")])
        self.assertEqual(check.FW_RECIPE, os.path.relpath(FW_RECIPE, FW))


def function(name):
    """The class's python function, as bitbake runs it: a function of d."""
    m = re.search(rf"^python {name}\(\) \{{\n(.*?)^\}}", read(CLASS), re.M | re.S)
    return f"def {name}(d):\n" + textwrap.indent(textwrap.dedent(m.group(1)), "    ")


def definition(name):
    m = re.search(rf"^def {name}\(.*?(?=^\S)", read(CLASS), re.M | re.S)
    return m.group(0)


def default(name):
    return re.search(rf'^{name} \??\??= "(.*)"$', read(CLASS), re.M).group(1)


def decodeurl(url):
    path, *parms = url[len("file://"):].split(";")
    return "file", "", path, "", "", dict(p.split("=", 1) for p in parms)


class D:
    def __init__(self, inherits=(), **v):
        self.v = v
        self.flags = {}
        self.inherits = set(inherits)

    def getVar(self, name, expand=True):
        return self.v.get(name, "")

    def setVar(self, name, value):
        self.v[name] = value

    def appendVar(self, name, value):
        self.v[name] = self.v.get(name, "") + value

    def appendVarFlag(self, var, flag, value):
        self.flags[(var, flag)] = self.flags.get((var, flag), "") + value

    def getVarFlag(self, var, flag):
        return self.flags.get((var, flag))

    def setVar(self, name, value):
        self.v[name] = value

    def keys(self):
        return list(self.v) + [var for var, _ in self.flags]


def class_flags(d):
    """d with the class's flags (PHONE_LICENSES_LINKED_*[recipe])."""
    for var, name, value in re.findall(r'(?m)^(PHONE_LICENSES_\w+)\[([^]]+)\] = "(.*)"$', read(CLASS)):
        d.flags[(var, name)] = value
    return d


def canonical(d, lic):
    return {"GPLv2": "GPL-2.0-only"}.get(lic, lic)


def manifest_licenses(lic, bad, canon, d):
    """oe.license.manifest_licenses for the expressions here: & and |,
    the first choice of an |."""
    lics = [canon(d, part.split("|")[0].strip(" ()")) for part in lic.split("&")]
    return " & ".join(lics), lics


class Class(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp)
        self.log = {"note": [], "warn": [], "fatal": []}

        def fatal(m):
            self.log["fatal"].append(m)
            raise SystemExit(m)
        # bitbake's parse.get_file_depends: the files the recipe's parse has
        # read so far, here those a test gives D.
        self.bb = types.SimpleNamespace(
            note=self.log["note"].append, warn=self.log["warn"].append, fatal=fatal,
            fetch=types.SimpleNamespace(decodeurl=decodeurl),
            data=types.SimpleNamespace(inherits_class=lambda c, d: c in d.inherits),
            parse=types.SimpleNamespace(get_file_depends=lambda d: " ".join(getattr(d, "read", []))))

    def run_it(self, name, d, **g):
        env = {"bb": self.bb, "os": os, **g}
        for f in re.findall(r"(?m)^def (\w+)\(", read(CLASS)):
            exec(definition(f), env)
        exec(function(name), env)
        env[name](d)
        return env

    def test_stored_names(self):
        env = {"bb": self.bb, "os": os}
        exec(definition("phone_licenses_stored"), env)
        got = env["phone_licenses_stored"](
            "file://lib/NOTICE;md5=a file://COPYING;md5=b file://x/LICENSE;md5=c file://y/LICENSE;md5=d "
            "file://z/LICENSE;md5=c file://main.c;beginline=3;endline=20;md5=e")
        self.assertEqual(sorted(got), [
            ("COPYING", "COPYING", None, None), ("LICENSE.0", "x/LICENSE", None, None),
            ("LICENSE.0", "z/LICENSE", None, None), ("LICENSE.1", "y/LICENSE", None, None),
            ("NOTICE", "lib/NOTICE", None, None), ("main.c", "main.c", "3", "20")])

    def notices(self, s_rel="picotts-1.0/pico", lic="file://lib/NOTICE;md5=a file://main.c;beginline=3;endline=20;md5=e",
                texts="1", s=None, layers="meta-oe meta-phone", pn="picotts", listed=""):
        unpack = os.path.join(self.tmp, "sources")
        s = s or os.path.join(unpack, s_rel)
        dest = os.path.join(self.tmp, "license-destdir", pn)
        os.makedirs(dest, exist_ok=True)
        d = D(PN=pn, LICSSTATEDIR=os.path.join(self.tmp, "license-destdir"), S=s, UNPACKDIR=unpack,
              WORKDIR=self.tmp, LIC_FILES_CHKSUM=lic, PHONE_LICENSES_META="phone-licenses.json", PHONE_LICENSE_TEXTS=texts,
              PHONE_LICENSES_NOTICE=default("PHONE_LICENSES_NOTICE"), PHONE_LICENSES_NOTICE_MAX="100",
              PHONE_LICENSES_RECIPE_LAYERS=layers, PHONE_LICENSE_NOTICES=listed)
        self.run_it("phone_licenses_notices", d)
        with open(os.path.join(dest, "phone-licenses.json")) as f:
            return json.load(f), dest

    def test_notices(self):
        src = os.path.join(self.tmp, "sources", "picotts-1.0")
        write(os.path.join(src, "pico", "lib", "NOTICE"), PICO_NOTICE[:50])
        write(os.path.join(self.tmp, "license-destdir", "picotts", "NOTICE"), PICO_NOTICE[:50])
        write(os.path.join(src, "NOTICE"), "the project's")
        write(os.path.join(src, "pico", "tts", "notice.txt"), "a part's")
        write(os.path.join(src, "pico", "big", "NOTICE.md"), "x" * 101)
        write(os.path.join(src, ".git", "NOTICE"), "git's")
        write(os.path.join(src, "pico", "NOTICES", "x.c"), "a directory")
        write(os.path.join(self.tmp, "sources", "cargo_home", "bitbake", "crate-1.0", "NOTICE"), "a crate's")
        os.symlink("NOTICE", os.path.join(src, "pico", "lib", "NOTICE.txt"))
        meta, dest = self.notices()
        # Above S, a file is named by its path in UNPACKDIR (a crate's).
        self.assertEqual(meta["files"], {
            "NOTICE": "lib/NOTICE", "main.c": "main.c (lines 3-20)",
            "notice_picotts-1.0_NOTICE": "picotts-1.0/NOTICE", "notice_tts_notice.txt": "tts/notice.txt",
            "notice_cargo_home_bitbake_crate-1.0_NOTICE": "cargo_home/bitbake/crate-1.0/NOTICE"})
        self.assertEqual(meta["notices"], ["NOTICE", "notice_cargo_home_bitbake_crate-1.0_NOTICE",
                                           "notice_picotts-1.0_NOTICE", "notice_tts_notice.txt"])
        self.assertEqual((meta["texts"], meta["layers"]), ("1", ["meta-oe", "meta-phone"]))
        self.assertEqual(read(dest, "notice_tts_notice.txt"), "a part's")
        self.assertEqual(len(self.log["warn"]), 1)
        self.assertIn("big/NOTICE.md is larger than 100 bytes", self.log["warn"][0])

    # A NOTICE LIC_FILES_CHKSUM names in part, or not at all, is copied
    # whole; a source outside UNPACKDIR (the kernel's work-shared tree) is
    # looked through too; a recipe can withhold its texts.
    def test_partial_outside_and_withheld(self):
        s = os.path.join(self.tmp, "work-shared", "kernel-source")
        write(os.path.join(s, "NOTICE"), "kernel notice")
        os.makedirs(os.path.join(self.tmp, "sources"))
        meta, dest = self.notices(lic="file://NOTICE;beginline=1;endline=2;md5=a", texts="0", s=s)
        self.assertEqual(meta["notices"], ["notice_NOTICE"])
        self.assertEqual(meta["files"]["NOTICE"], "NOTICE (lines 1-2)")
        self.assertEqual(meta["texts"], "0")

    # PHONE_LICENSE_TEXTS is "1", "0" or unset: a recipe that means to let
    # its texts go and misspells it is told, not taken for one that did not.
    def test_texts_values(self):
        os.makedirs(os.path.join(self.tmp, "sources"))
        self.assertEqual(self.notices(texts="")[0]["texts"], "")
        for texts in ("yes", "true", "0 "):
            with self.subTest(texts=texts), self.assertRaises(SystemExit):
                self.notices(texts=texts)
        self.assertIn('picotts: PHONE_LICENSE_TEXTS is "1" (its licence texts go onto the phone), "0" (they never do) '
                      'or unset, not "yes"', self.log["fatal"][0])

    # A text a licence other than the recipe's wants with its binaries,
    # which LIC_FILES_CHKSUM does not name and no NOTICE name finds (the AOM
    # patent licence, dav1d's doc/PATENTS), goes as a NOTICE does where
    # PHONE_LICENSE_NOTICES names it with its checksum; one LIC_FILES_CHKSUM
    # names whole (libaom's PATENTS) is marked, not copied again.
    def test_listed_notices(self):
        src = os.path.join(self.tmp, "sources", "dav1d-1.5.3")
        write(os.path.join(src, "doc", "PATENTS"), AOM)
        meta, dest = self.notices(s_rel="dav1d-1.5.3", lic="file://COPYING;md5=a", texts="", pn="dav1d",
                                  listed="file://doc/PATENTS;md5=%s" % md5(AOM))
        self.assertEqual(meta["files"], {"COPYING": "COPYING", "notice_doc_PATENTS": "doc/PATENTS"})
        self.assertEqual(meta["notices"], ["notice_doc_PATENTS"])
        with open(os.path.join(dest, "notice_doc_PATENTS"), "rb") as f:
            self.assertEqual(f.read(), AOM)
        src = os.path.join(self.tmp, "sources", "aom-3.13.1")
        write(os.path.join(src, "PATENTS"), AOM)
        write(os.path.join(self.tmp, "license-destdir", "aom", "PATENTS"), AOM)
        meta, dest = self.notices(s_rel="aom-3.13.1", lic="file://LICENSE;md5=a file://PATENTS;md5=%s" % md5(AOM), pn="aom",
                                  listed="file://PATENTS;md5=%s" % md5(AOM))
        self.assertEqual((meta["files"], meta["notices"]), ({"LICENSE": "LICENSE", "PATENTS": "PATENTS"}, ["PATENTS"]))
        self.assertEqual(sorted(os.listdir(dest)), ["PATENTS", "phone-licenses.json"])

    # A listed text the source lacks, or whose checksum is not the one named
    # (a new version of the licence), stops do_populate_lic.
    def test_a_listed_notice_missing_or_changed_stops(self):
        write(os.path.join(self.tmp, "sources", "dav1d-1.5.3", "doc", "PATENTS"), AOM)
        for listed, said in (
                ("file://PATENTS;md5=%s" % md5(AOM), "dav1d: PHONE_LICENSE_NOTICES names PATENTS, which is not in its source"),
                ("file://doc/PATENTS;md5=0123", "dav1d: doc/PATENTS's md5 is %s, not 0123 (PHONE_LICENSE_NOTICES): read its "
                                                "new text, then name its md5" % md5(AOM)),
                ("file://doc/PATENTS", "dav1d: doc/PATENTS's md5 is %s, not none (PHONE_LICENSE_NOTICES): read its new text, "
                                       "then name its md5" % md5(AOM))):
            with self.subTest(listed=listed):
                self.log["fatal"].clear()
                with self.assertRaises(SystemExit):
                    self.notices(s_rel="dav1d-1.5.3", lic="", pn="dav1d", listed=listed)
                self.assertEqual(self.log["fatal"], [said])

    # The list is in the task's hash: a recipe that names a text anew
    # collects its licences anew.
    def test_listed_notices_in_the_hash(self):
        d = D(PN="dav1d")
        self.run_it("__anonymous", d)
        self.assertIn(" PHONE_LICENSE_NOTICES ", d.flags[("do_populate_lic", "vardeps")] + " ")

    # The layers of a recipe's .bb, appends and includes, by the names
    # phone-sources.bbclass gives them; not its classes', not the layers'
    # configuration's, not a file of no layer's, not a path bitbake looked
    # for and did not find (a require searched along BBPATH: every layer's,
    # on the build host).
    def test_recipe_layers(self):
        top = os.path.join(self.tmp, "work")
        poky, phone, demo, x1, x2 = (os.path.join(top, p) for p in (
            "poky/meta", "kario/yocto/meta-phone", "bsp-private/meta-vendor-demo", "a/meta-x", "b/meta-x"))
        d = D(PN="linux-yocto", BBLAYERS=" ".join((poky, phone, demo, x1, x2)),
              FILE=os.path.join(poky, "recipes-kernel/linux/linux-yocto_6.18.bb"))
        d.read = [os.path.join(poky, "conf/bitbake.conf"), os.path.join(demo, "conf/layer.conf"),
                  os.path.join(demo, "conf/machine/include/demo.inc"), os.path.join(demo, "classes/demo-sign.bbclass"),
                  os.path.join(poky, "recipes-kernel/linux/linux-yocto.inc"),
                  os.path.join(x2, "recipes-kernel/linux/linux-yocto_%.bbappend"), "/elsewhere/linux.inc"]
        for path in [d.getVar("FILE")] + d.read:
            if path.startswith(top):
                write(path, "")
        d.read += [os.path.join(demo, "recipes-kernel/linux/linux-yocto.inc"), os.path.join(phone, "linux-yocto.inc")]
        self.run_it("__anonymous", d)
        self.assertEqual(d.getVar("PHONE_LICENSES_RECIPE_LAYERS"), "b/meta-x meta")
        self.assertIn(" PHONE_LICENSES_RECIPE_LAYERS ", d.flags[("do_populate_lic", "vardeps")])
        # A private layer's append: its layer too, and so the task's hash.
        d = D(PN="linux-yocto", BBLAYERS=d.getVar("BBLAYERS"), FILE=d.getVar("FILE"))
        d.read = [os.path.join(demo, "recipes-kernel/linux/linux-yocto_%.bbappend")]
        write(d.read[0], "")
        self.run_it("__anonymous", d)
        self.assertEqual(d.getVar("PHONE_LICENSES_RECIPE_LAYERS"), "meta meta-vendor-demo")
        # A native recipe's licences are not the phone's.
        d = D(("native",), PN="linux-yocto-native", BBLAYERS=d.getVar("BBLAYERS"), FILE=d.getVar("FILE"))
        self.run_it("__anonymous", d)
        self.assertEqual(d.getVar("PHONE_LICENSES_RECIPE_LAYERS"), "")

    # A licence LIC_FILES_CHKSUM names by its absolute path (phone-paint's
    # checkout's LICENSE above S) is named by its path in UNPACKDIR, else in
    # WORKDIR, else by its base name: never by a path of the build host.
    def test_absolute_paths(self):
        unpack = os.path.join(self.tmp, "sources")
        os.makedirs(os.path.join(unpack, "paint"))
        meta, _ = self.notices(s_rel="paint", lic="file://%s/LICENSE;md5=a file://%s/x/COPYING;md5=b file:///usr/share/common/MIT;md5=c"
                               % (unpack, self.tmp))
        self.assertEqual(meta["files"], {"LICENSE": "LICENSE", "COPYING": "x/COPYING", "MIT": "MIT"})

    # A crate's licence (cratelicenses.py's include: under the vendored
    # crates) is named <crate>-<version>/<file>, a licence of what the
    # recipe links in (in a licence directory) <recipe>/<file>.
    def test_crates_and_linked_licences(self):
        unpack = os.path.join(self.tmp, "sources")
        vendored = os.path.join(unpack, "cargo_home", "bitbake")
        lics = os.path.join(self.tmp, "deploy", "licenses")
        os.makedirs(os.path.join(unpack, "paint"))
        d = D(PN="phone-paint", LICSSTATEDIR=os.path.join(self.tmp, "license-destdir"), S=os.path.join(unpack, "paint"),
              UNPACKDIR=unpack, WORKDIR=self.tmp, CARGO_VENDORING_DIRECTORY=vendored, LICENSE_DIRECTORY=lics,
              LIC_FILES_CHKSUM="file://LICENSE;md5=a file://{0}/ab_glyph-0.2.32/LICENSE;md5=b "
                               "file://{0}/arrayvec-0.7.8/LICENSE;md5=b "
                               "file://{1}/cortexa57/libstd-rs/COPYRIGHT;md5=c".format(vendored, lics),
              PHONE_LICENSES_META="phone-licenses.json", PHONE_LICENSE_TEXTS="1",
              PHONE_LICENSES_NOTICE=default("PHONE_LICENSES_NOTICE"), PHONE_LICENSES_NOTICE_MAX="100")
        os.makedirs(os.path.join(self.tmp, "license-destdir", "phone-paint"))
        self.run_it("phone_licenses_notices", d)
        meta = json.loads(read(self.tmp, "license-destdir", "phone-paint", "phone-licenses.json"))
        self.assertEqual(meta["files"], {"LICENSE.0": "ab_glyph-0.2.32/LICENSE", "LICENSE.1": "LICENSE",
                                         "COPYRIGHT": "libstd-rs/COPYRIGHT"})
        # do_populate_lic keeps one copy of the files of a base name with
        # the same checksum: every crate's own path still names it.
        self.assertEqual(meta["also"], {"LICENSE.0": ["arrayvec-0.7.8/LICENSE"]})

    # What a recipe's programs link in whole: Go's standard library (a Go
    # recipe), Rust's (a Rust one), what PHONE_LICENSES_LINKED names; never
    # the recipe itself, a native recipe, or a library twice.
    def test_linked(self):
        go = "file://${LICENSE_DIRECTORY}/${TUNE_PKGARCH}/go-runtime/LICENSE;md5=7998cb338f82d15c0eff93b7004d272a"
        rust = "file://${LICENSE_DIRECTORY}/${TUNE_PKGARCH}/libstd-rs/COPYRIGHT;md5=11a3899825f4376896e438c8c753f8dc"
        for inherits, pn, linked, licence, files, recipes in (
                (("go",), "phone-fw", "go-runtime", " & BSD-3-Clause", [go], "go-runtime"),
                (("cargo_common",), "phone-paint", "", " & ((MIT | Apache-2.0) & Unicode-3.0)", [rust], "libstd-rs"),
                ((), "kario-jsrt", "quickjs", " & MIT", ["file://${LICENSE_DIRECTORY}/${TUNE_PKGARCH}/quickjs/LICENSE;md5=q"],
                 "quickjs"),
                (("go",), "go-runtime", "", "", [], None),
                (("native", "go"), "phone-fw-native", "", "", [], None)):
            d = class_flags(D(inherits, PN=pn, LICENSE="Apache-2.0", LIC_FILES_CHKSUM="file://LICENSE;md5=k",
                              PHONE_LICENSES_LINKED=linked))
            d.flags[("PHONE_LICENSES_LINKED_LICENSE", "quickjs")] = "MIT"
            d.flags[("PHONE_LICENSES_LINKED_FILES", "quickjs")] = "LICENSE;md5=q"
            self.run_it("__anonymous", d)
            self.assertEqual(d.getVar("LICENSE"), "Apache-2.0" + licence, pn)
            self.assertEqual(d.getVar("LIC_FILES_CHKSUM").split(), ["file://LICENSE;md5=k"] + files, pn)
            self.assertEqual(d.getVar("PHONE_LICENSES_LINKED_RECIPES") or None, recipes, pn)
            self.assertEqual(d.getVarFlag("do_populate_lic", "depends"), recipes and " %s:do_populate_lic" % recipes, pn)
            self.assertEqual(d.getVarFlag("do_populate_lic", "prefuncs"), recipes and " phone_licenses_linked_check", pn)
        d = class_flags(D(PN="phone-tee", PHONE_LICENSES_LINKED="optee-os-tadevkit"))
        with self.assertRaises(SystemExit):
            self.run_it("__anonymous", d)
        self.assertIn("phone-tee links optee-os-tadevkit in: PHONE_LICENSES_LINKED_LICENSE[optee-os-tadevkit] and "
                      "PHONE_LICENSES_LINKED_FILES[optee-os-tadevkit] name", self.log["fatal"][0])

    # do_populate_lic stops when what is linked in has another licence than
    # the one named (its recipeinfo, as do_populate_lic wrote it).
    def test_linked_check(self):
        lics = os.path.join(self.tmp, "licenses")
        write(os.path.join(lics, "cortexa57", "go-runtime", "recipeinfo"), "LICENSE: BSD-3-Clause\nPR: r0\nPV: 1.26\n")
        write(os.path.join(lics, "cortexa57", "libstd-rs", "recipeinfo"), "LICENSE: (MIT | Apache-2.0)  &  Unicode-3.0\nPV: 1.94\n")
        d = class_flags(D(PN="phone-x", LICENSE_DIRECTORY=lics, TUNE_PKGARCH="cortexa57",
                          PHONE_LICENSES_LINKED_RECIPES="go-runtime libstd-rs"))
        self.run_it("phone_licenses_linked_check", d)
        self.assertEqual(self.log["fatal"], [])
        write(os.path.join(lics, "cortexa57", "libstd-rs", "recipeinfo"), "LICENSE: (MIT | Apache-2.0) & BSD-2-Clause\n")
        with self.assertRaises(SystemExit):
            self.run_it("phone_licenses_linked_check", d)
        self.assertEqual(self.log["fatal"], [
            "phone-licenses: phone-x links libstd-rs in, whose licence is (MIT | Apache-2.0) & BSD-2-Clause, not "
            "(MIT | Apache-2.0) & Unicode-3.0: PHONE_LICENSES_LINKED_LICENSE[libstd-rs] and "
            "PHONE_LICENSES_LINKED_FILES[libstd-rs] say what is linked in"])

    # The recipes whose deployed files the image's line names: the
    # kernel's provider, the image's task dependencies on a do_deploy, and
    # EXTRA_IMAGEDEPENDS, without native recipes and the images; do_rootfs
    # waits for them.
    def test_deployed_recipes(self):
        d = D(PN="phone-image", PHONE_LICENSES_IMAGES="phone-image", PHONE_LICENSES_WITH="phone-initramfs",
              **{"PREFERRED_PROVIDER_virtual/kernel": "linux-yocto"})
        d.flags[("do_image_abboot", "depends")] = " mkbootimg-native:do_populate_sysroot phone-sku:do_deploy virtual/kernel:do_deploy"
        d.flags[("do_image_wic", "depends")] = " qemu-helper-native:do_deploy phone-initramfs:do_image_complete"
        env = {"bb": self.bb, "os": os}
        exec(definition("phone_licenses_deploy_waits"), env)
        waits = env["phone_licenses_deploy_waits"](d)
        self.assertEqual(waits, "phone-sku virtual/kernel qemu-helper-native")
        d.v["PHONE_LICENSES_DEPLOYED"] = "virtual/kernel abl-kario:do_deploy qemu-system-native nativesdk-x gcc-cross-aarch64 " \
                                         "phone-initramfs phone-image " + waits
        self.run_it("__anonymous", d)
        self.assertEqual(d.getVar("PHONE_LICENSES_DEPLOYED_RECIPES"), "linux-yocto abl-kario phone-sku")
        self.assertEqual(sorted(d.getVarFlag("do_rootfs", "depends").split()), [
            "abl-kario:do_deploy", "abl-kario:do_populate_lic", "linux-yocto:do_deploy", "linux-yocto:do_populate_lic",
            "phone-initramfs:do_image_complete", "phone-sku:do_deploy", "phone-sku:do_populate_lic"])
        # Not every dependency's do_deploy, as image_license.manifest's
        # task waits for: do_rootfs's sysroot would get their sysroots.
        self.assertIsNone(d.getVarFlag("do_rootfs", "recrdeptask"))
        self.assertIn(" PHONE_LICENSES_DEPLOYED_RECIPES", d.getVarFlag("do_rootfs", "vardeps"))
        self.assertEqual(default("PHONE_LICENSES_DEPLOYED"), "virtual/kernel ${EXTRA_IMAGEDEPENDS} ${@phone_licenses_deploy_waits(d)}")

    def test_which_recipes(self):
        for inherits, pn, notices, pack in (((), "picotts", True, False), (("native",), "picotts-native", False, False),
                                            (("nativesdk",), "nativesdk-zlib", False, False),
                                            (("cross",), "gcc-cross-aarch64", False, False),
                                            ((), "phone-image", True, True), ((), "phone-initramfs", True, False)):
            d = D(inherits, PN=pn, PHONE_LICENSES_IMAGES="phone-image", PHONE_LICENSES_WITH="phone-initramfs")
            self.run_it("__anonymous", d)
            self.assertEqual(" phone_licenses_notices" in d.flags.get(("do_populate_lic", "postfuncs"), ""), notices, pn)
            self.assertEqual(d.getVar("ROOTFS_POSTPROCESS_COMMAND") == " phone_licenses_pack", pack, pn)
            self.assertEqual(d.flags.get(("do_rootfs", "depends"), ""), " phone-initramfs:do_image_complete" if pack else "", pn)
            if pack:
                self.assertIn("${PHONE_LICENSES_PACK}:True", d.flags[("do_rootfs", "file-checksums")])

    def image(self):
        """A build's pkgdata and licence directories: picotts (Debian-renamed
        libttspico0), busybox (in the initramfs too), the kernel's module,
        a private layer's vendor recipe and linux-firmware; its layers and
        their licences' texts."""
        w = os.path.join(self.tmp, "tmp")
        pkgdata = os.path.join(w, "pkgdata")
        lic = os.path.join(w, "deploy", "licenses")
        layers = os.path.join(self.tmp, "layers")
        poky, phone, demo = (os.path.join(layers, p) for p in ("poky/meta", "meta-phone", "bsp-private/meta-vendor-demo"))
        for n in ("Apache-2.0", "GPL-2.0-only", "GPL-3.0-only", "MIT", "BSD-3-Clause", "Unlicense", "bzip2-1.0.6"):
            write(os.path.join(poky, "files", "common-licenses", n), n)
        write(os.path.join(phone, "licenses", "Kario-Fonts-1.0"), "a public layer's")
        write(os.path.join(demo, "licenses", "Qualcomm-DEMO-Proprietary"), "the vendor's terms")
        data = {
            "picotts": ("libttspico0", {"PN": "picotts", "PV": "1.0", "LICENSE": "Apache-2.0"}),
            "busybox": ("busybox", {"PN": "busybox", "PV": "1.37.0", "LICENSE:busybox": "GPL-2.0-only & bzip2-1.0.6"}),
            "kernel-module-a": ("kernel-module-a", {"PN": "linux-yocto", "PV": "6.18", "LICENSE": "GPLv2"}),
            "dropbear": ("dropbear", {"PN": "dropbear", "PV": "2025", "LICENSE": "(MIT | BSD-3-Clause) & Unlicense"}),
            "camera-tuning-demo": ("camera-tuning-demo", {"PN": "camera-tuning-demo", "PV": "0.1",
                                                          "LICENSE": "Qualcomm-DEMO-Proprietary"}),
            "linux-firmware-qcom-a660": ("linux-firmware-qcom-a660", {
                "PN": "linux-firmware", "PV": "20250311", "LICENSE:linux-firmware-qcom-a660": "Firmware-qcom"}),
            "phone-fonts": ("phone-fonts", {"PN": "phone-fonts", "PV": "1", "LICENSE": "Kario-Fonts-1.0"}),
        }
        for name, (pkg, info) in data.items():
            write(os.path.join(pkgdata, "runtime", name), json.dumps(info))
            os.makedirs(os.path.join(pkgdata, "runtime-reverse"), exist_ok=True)
            os.symlink("../runtime/" + name, os.path.join(pkgdata, "runtime-reverse", pkg))
        licdir(os.path.join(lic, "cortexa57"), "picotts", {"generic_Apache-2.0": APACHE, "NOTICE": PICO_NOTICE},
               {"files": {"NOTICE": "lib/NOTICE"}, "notices": ["NOTICE"], "texts": True})
        licdir(os.path.join(lic, "cortexa57"), "busybox", {"generic_GPL-2.0-only": "GPL", "generic_bzip2-1.0.6": "bzip2",
                                                          "LICENSE.0": "busybox", "LICENSE.1": "archival"})
        licdir(os.path.join(lic, "qemuarm64"), "linux-yocto", {"COPYING": "kernel", "generic_GPL-2.0-only": "GPL",
                                                              "generic_GPL-3.0-only": "GPL3"})
        licdir(os.path.join(lic, "cortexa57"), "linux-yocto", {"COPYING": "an older build's"})
        licdir(os.path.join(lic, "cortexa57"), "dropbear", {"generic_MIT": "MIT", "generic_BSD-3-Clause": "BSD",
                                                           "generic_Unlicense": "Unlicense", "LICENSE.0": "dropbear"})
        licdir(os.path.join(lic, "all"), "camera-tuning-demo", {"generic_Qualcomm-DEMO-Proprietary": "the vendor's terms",
                                                               "LICENSE.0": "the vendor's terms again"},
               meta({"LICENSE.0": "LICENSE"}, layers=["meta-vendor-demo"]))
        licdir(os.path.join(lic, "all"), "linux-firmware", {"generic_Firmware-qcom": "qcom", "LICENSE.0": "WHENCE"},
               meta({"LICENSE.0": "WHENCE"}, layers=["meta"]))
        licdir(os.path.join(lic, "all"), "phone-fonts", {"generic_Kario-Fonts-1.0": "a public layer's"},
               meta(layers=["meta-vendor-demo"]))
        write(os.path.join(lic, "qemuarm64", "linux-yocto", "recipeinfo"), "LICENSE: GPLv2\nPR: r0\nPV: 6.18\n")
        deploy = os.path.join(w, "deploy", "images", "qemuarm64")
        write(os.path.join(deploy, "phone-initramfs-qemuarm64.manifest"), "busybox cortexa57 1.37.0\nkernel-module-a qemuarm64 6.18\n")
        # The kernel's do_deploy: its Image by the dated name, two links to
        # it, a device tree, a directory (its sstate manifest's lines).
        dated = "Image--6.18-r0-qemuarm64-20261216000000.bin"
        write(os.path.join(deploy, dated), "the kernel")
        os.symlink(dated, os.path.join(deploy, "Image-qemuarm64.bin"))
        os.symlink("Image-qemuarm64.bin", os.path.join(deploy, "Image"))
        write(os.path.join(deploy, "dtb", "qemuarm64-board.dtb"), "a device tree")
        manifests = os.path.join(w, "sstate-control")
        write(os.path.join(manifests, "manifest-qemuarm64-linux-yocto.deploy"), "".join(
            os.path.join(deploy, p) + "\n" for p in ("dtb/", "dtb/qemuarm64-board.dtb", "Image", "Image-qemuarm64.bin", dated)))
        # The SKU's device tree.
        write(os.path.join(deploy, "phone-sku-qemu-t9.dtb"), "the SKU's tree")
        write(os.path.join(manifests, "manifest-qemuarm64-phone-sku.deploy"), os.path.join(deploy, "phone-sku-qemu-t9.dtb") + "\n")
        licdir(os.path.join(lic, "qemuarm64"), "phone-sku", {"generic_Apache-2.0": APACHE})
        write(os.path.join(lic, "qemuarm64", "phone-sku", "recipeinfo"), "LICENSE: Apache-2.0\nPR: r0\nPV: 0.1\n")
        rootfs = os.path.join(w, "rootfs")
        os.makedirs(rootfs)
        return D(PN="phone-image", PKGDATA_DIR=pkgdata, LICENSE_DIRECTORY=lic, SSTATE_ARCHS="all aarch64 cortexa57 qemuarm64 x86_64",
                 PHONE_LICENSES_META="phone-licenses.json", INCOMPATIBLE_LICENSE="GPL-3.0*", WORKDIR=w,
                 PHONE_LICENSES_WITH="phone-initramfs", MACHINE="qemuarm64", DEPLOY_DIR_IMAGE=deploy, IMAGE_ROOTFS=rootfs,
                 PHONE_LICENSES_FILE="/usr/share/phone/licenses.zip", PHONE_LICENSES_PACK=PACK,
                 PHONE_LICENSES_WITHHELD=default("PHONE_LICENSES_WITHHELD"), SSTATE_MANIFESTS=manifests,
                 PHONE_LICENSES_LAYERS=" ".join(words(CLASS, "PHONE_LICENSES_LAYERS")), BBLAYERS=" ".join((poky, phone, demo)),
                 COMMON_LICENSE_DIR=os.path.join(poky, "files", "common-licenses"),
                 LICENSE_PATH=" ".join((os.path.join(phone, "licenses"), os.path.join(demo, "licenses"))),
                 PHONE_LICENSES_DEPLOYED_RECIPES="linux-yocto abl-kario phone-sku",
                 PHONE_LICENSES_DEPLOYED_NAME=default("PHONE_LICENSES_DEPLOYED_NAME"))

    def oe(self, installed):
        def read_pkgdatafile(path):
            with open(path) as f:
                return json.load(f)
        return types.SimpleNamespace(
            license=types.SimpleNamespace(
                expand_wildcard_licenses=lambda d, lics: lics, apply_pkg_license_exception=lambda pkg, bad, exc: bad,
                manifest_licenses=manifest_licenses, canonical_license=canonical,
                license_ok=lambda lic, bad: not any(re.fullmatch(b.replace("*", ".*"), lic) for b in bad)),
            packagedata=types.SimpleNamespace(read_pkgdatafile=read_pkgdatafile),
            rootfs=types.SimpleNamespace(image_list_installed_packages=lambda d: installed))

    def run_pack(self, d, installed):
        oe = self.oe(installed)
        sys.modules.update({"oe": oe, "oe.license": oe.license, "oe.packagedata": oe.packagedata, "oe.rootfs": oe.rootfs})
        self.addCleanup(lambda: [sys.modules.pop(m, None) for m in ("oe", "oe.license", "oe.packagedata", "oe.rootfs")])
        return self.run_it("phone_licenses_pack", d, oe=oe)

    def test_the_image(self):
        d = self.image()
        env = self.run_pack(d, ["libttspico0", "busybox", "dropbear", "camera-tuning-demo", "linux-firmware-qcom-a660",
                                "phone-fonts"])
        index, texts = unzip(os.path.join(d.getVar("IMAGE_ROOTFS"), "usr/share/phone/licenses.zip"))
        by = {e["name"]: e for e in index}
        self.assertEqual(sorted(by), ["busybox", "camera-tuning-demo", "dropbear", "kernel-module-a", "libttspico0",
                                      "linux-firmware-qcom-a660", "linux-yocto (deployed)", "phone-fonts",
                                      "phone-sku (deployed)"])
        # The generic texts Yocto ships: oe-core's and a public layer's
        # LICENSE_PATH, not a private layer's, whose vendor's terms
        # do_populate_lic copies as generic ones all the same.
        self.assertEqual(env["phone_licenses_common"](d), {"Apache-2.0", "GPL-2.0-only", "GPL-3.0-only", "MIT", "BSD-3-Clause",
                                                         "Unlicense", "bzip2-1.0.6", "Kario-Fonts-1.0"})
        lst = {p["name"]: p for p in json.loads(read(d.getVar("WORKDIR"), "phone-licenses-packages.json"))}
        self.assertEqual({n: p["generic"] for n, p in lst.items()}, {
            "libttspico0": ["Apache-2.0"], "busybox": ["GPL-2.0-only", "bzip2-1.0.6"], "kernel-module-a": ["GPL-2.0-only"],
            "dropbear": ["MIT", "Unlicense"], "camera-tuning-demo": [], "linux-firmware-qcom-a660": [],
            "phone-fonts": ["Kario-Fonts-1.0"], "linux-yocto (deployed)": ["GPL-2.0-only"],
            "phone-sku (deployed)": ["Apache-2.0"]})
        self.assertEqual((by["camera-tuning-demo"]["withheld"], by["camera-tuning-demo"]["files"]), (True, []))
        self.assertNotIn(b"the vendor's terms", texts.values())
        self.assertEqual([f["name"] for f in by["linux-firmware-qcom-a660"]["files"]], ["Firmware-qcom", "WHENCE"])
        self.assertEqual([f["name"] for f in by["phone-fonts"]["files"]], ["Kario-Fonts-1.0"])
        self.assertEqual([(f["name"], f["notice"]) for f in by["libttspico0"]["files"]], [("Apache-2.0", False), ("lib/NOTICE", True)])
        self.assertEqual((by["libttspico0"]["recipe"], by["libttspico0"]["version"]), ("picotts", "1.0"))
        self.assertEqual(by["busybox"]["license"], "GPL-2.0-only & bzip2-1.0.6")
        self.assertEqual([f["name"] for f in by["busybox"]["files"]], ["GPL-2.0-only", "bzip2-1.0.6", "LICENSE.0", "LICENSE.1"])
        # The directory of the newest architecture first (SSTATE_ARCHS
        # reversed), canonical names, and no generic text of a licence the
        # package does not have or the build refuses.
        self.assertEqual(by["kernel-module-a"]["license"], "GPL-2.0-only")
        self.assertEqual([f["name"] for f in by["kernel-module-a"]["files"]], ["GPL-2.0-only", "COPYING"])
        self.assertEqual(texts[by["kernel-module-a"]["files"][1]["text"]], b"kernel")
        self.assertEqual([f["name"] for f in by["dropbear"]["files"]], ["MIT", "Unlicense", "LICENSE.0"])
        self.assertTrue(any("7 packages of 8 recipes and the deployed files of 2, " in n for n in self.log["note"]), self.log["note"])
        self.assertTrue(any("licence names only (texts withheld): camera-tuning-demo (Qualcomm-DEMO-Proprietary)" in n
                            for n in self.log["note"]), self.log["note"])
        self.assertEqual(lst["kernel-module-a"]["licenses"], ["GPL-2.0-only"])
        # The kernel's deployed files (abl-kario deployed nothing here): the
        # licence its directory of the machine has, its texts as for a
        # package of it, each file once by its shortest name.
        kernel = by["linux-yocto (deployed)"]
        self.assertEqual((kernel["recipe"], kernel["version"], kernel["license"], kernel["withheld"]),
                         ("linux-yocto", "6.18", "GPL-2.0-only", False))
        self.assertEqual(kernel["files"], by["kernel-module-a"]["files"])
        self.assertEqual(kernel["deployed"], ["Image", "dtb/qemuarm64-board.dtb"])
        self.assertNotIn("deployed", by["kernel-module-a"])
        sku = by["phone-sku (deployed)"]
        self.assertEqual((sku["license"], sku["deployed"], [f["name"] for f in sku["files"]]),
                         ("Apache-2.0", ["phone-sku-qemu-t9.dtb"], ["Apache-2.0"]))

    # dav1d's doc/PATENTS from its source to the phone: do_populate_lic's
    # postfunc copies it beside COPYING, and libdav1d7 shows it as a NOTICE.
    def test_the_aom_patent_licence_reaches_the_phone(self):
        d = self.image()
        write(os.path.join(self.tmp, "layers", "poky", "meta", "files", "common-licenses", "BSD-2-Clause"), "BSD-2")
        unpack = os.path.join(self.tmp, "dav1d", "sources")
        s = os.path.join(unpack, "dav1d-1.5.3")
        write(os.path.join(s, "COPYING"), "dav1d's")
        write(os.path.join(s, "doc", "PATENTS"), AOM)
        tune = os.path.join(d.getVar("LICENSE_DIRECTORY"), "cortexa57")
        licdir(tune, "dav1d", {"generic_BSD-2-Clause": "BSD-2", "COPYING": "dav1d's"})
        self.run_it("phone_licenses_notices", D(
            PN="dav1d", LICSSTATEDIR=tune, S=s, UNPACKDIR=unpack, WORKDIR=os.path.join(self.tmp, "dav1d"),
            LIC_FILES_CHKSUM="file://COPYING;md5=a", PHONE_LICENSES_META="phone-licenses.json",
            PHONE_LICENSES_NOTICE=default("PHONE_LICENSES_NOTICE"), PHONE_LICENSES_NOTICE_MAX=default("PHONE_LICENSES_NOTICE_MAX"),
            PHONE_LICENSES_RECIPE_LAYERS="meta-phone", PHONE_LICENSE_NOTICES="file://doc/PATENTS;md5=%s" % md5(AOM)))
        pkgdata = d.getVar("PKGDATA_DIR")
        write(os.path.join(pkgdata, "runtime", "libdav1d"), json.dumps({"PN": "dav1d", "PV": "1.5.3", "LICENSE": "BSD-2-Clause"}))
        os.symlink("../runtime/libdav1d", os.path.join(pkgdata, "runtime-reverse", "libdav1d7"))
        self.run_pack(d, ["libdav1d7"])
        index, texts = unzip(os.path.join(d.getVar("IMAGE_ROOTFS"), "usr/share/phone/licenses.zip"))
        dav1d = {e["name"]: e for e in index}["libdav1d7"]
        self.assertEqual((dav1d["recipe"], dav1d["withheld"]), ("dav1d", False))
        self.assertEqual([(f["name"], f["notice"]) for f in dav1d["files"]],
                         [("BSD-2-Clause", False), ("COPYING", False), ("doc/PATENTS", True)])
        self.assertEqual(texts[dav1d["files"][2]["text"]], AOM)

    # The input method's notices from phone-fw's source to the phone: the
    # recipe's PHONE_LICENSE_NOTICES as bitbake expands it, on a source laid
    # out as the recipe unpacks the tree, takes each by the md5 it names,
    # and the Shell's package shows them as NOTICE files.
    def test_the_input_method_notices_reach_the_phone(self):
        d = self.image()
        recipe = read(FW_RECIPE)
        go_import = re.search(r'(?m)^GO_IMPORT = "([^"]+)"$', recipe).group(1)
        listed = re.search(r'(?m)^PHONE_LICENSE_NOTICES = "((?:[^"\\]|\\\n)*)"', recipe).group(1)
        names = ("NOTICE.CLDR", "NOTICE.LatinIME", "NOTICE.PinyinIME", "NOTICE.cnchar")
        unpack = os.path.join(self.tmp, "phone-fw", "sources")
        src = os.path.join(unpack, "phone-fw-0.1", "src", go_import)
        notices = {}
        for name in names:
            with open(os.path.join(FW, "ime", "data", name), "rb") as f:
                notices[name] = f.read()
            write(os.path.join(src, "ime", "data", name), notices[name])
        write(os.path.join(src, "LICENSE"), APACHE)
        tune = os.path.join(d.getVar("LICENSE_DIRECTORY"), "cortexa57")
        licdir(tune, "phone-fw", {"generic_Apache-2.0": APACHE, "LICENSE": APACHE})
        self.run_it("phone_licenses_notices", D(
            PN="phone-fw", LICSSTATEDIR=tune, S=os.path.join(unpack, "phone-fw-0.1"), UNPACKDIR=unpack,
            WORKDIR=os.path.join(self.tmp, "phone-fw"), LIC_FILES_CHKSUM="file://src/%s/LICENSE;md5=a" % go_import,
            PHONE_LICENSES_META="phone-licenses.json", PHONE_LICENSES_NOTICE=default("PHONE_LICENSES_NOTICE"),
            PHONE_LICENSES_NOTICE_MAX=default("PHONE_LICENSES_NOTICE_MAX"), PHONE_LICENSES_RECIPE_LAYERS="meta-phone",
            PHONE_LICENSE_NOTICES=listed.replace("\\\n", " ").replace("${GO_IMPORT}", go_import)))
        pkgdata = d.getVar("PKGDATA_DIR")
        write(os.path.join(pkgdata, "runtime", "phone-fw"), json.dumps({"PN": "phone-fw", "PV": "0.1", "LICENSE": "Apache-2.0"}))
        os.symlink("../runtime/phone-fw", os.path.join(pkgdata, "runtime-reverse", "phone-fw"))
        self.run_pack(d, ["phone-fw"])
        index, texts = unzip(os.path.join(d.getVar("IMAGE_ROOTFS"), "usr/share/phone/licenses.zip"))
        fw = {e["name"]: e for e in index}["phone-fw"]
        self.assertEqual([(f["name"], f["notice"]) for f in fw["files"]],
                         [("Apache-2.0", False), ("src/%s/LICENSE" % go_import, False)]
                         + [("src/%s/ime/data/%s" % (go_import, n), True) for n in names])
        for f, name in zip(fw["files"][2:], names):
            self.assertEqual(texts[f["text"]], notices[name], name)

    def test_a_deployed_recipe_without_licences(self):
        d = self.image()
        uboot = os.path.join(d.getVar("DEPLOY_DIR_IMAGE"), "u-boot.bin")
        write(uboot, "u-boot")
        write(os.path.join(d.getVar("SSTATE_MANIFESTS"), "manifest-qemuarm64-u-boot.deploy"), uboot + "\n")
        d.v["PHONE_LICENSES_DEPLOYED_RECIPES"] += " u-boot"
        with self.assertRaises(SystemExit):
            self.run_pack(d, ["libttspico0"])
        self.assertEqual(self.log["fatal"], ["phone-licenses: no licence directory of u-boot, which deploys u-boot.bin"])

    def test_no_initramfs_manifest(self):
        d = self.image()
        os.remove(os.path.join(d.getVar("DEPLOY_DIR_IMAGE"), "phone-initramfs-qemuarm64.manifest"))
        with self.assertRaises(SystemExit):
            self.run_pack(d, ["libttspico0"])
        self.assertIn("no manifest of phone-initramfs", self.log["fatal"][0])
        d.v["PHONE_LICENSES_WITH"] = ""
        self.run_pack(d, ["libttspico0"])
        self.assertEqual([e["name"] for e in unzip(os.path.join(d.getVar("IMAGE_ROOTFS"), "usr/share/phone/licenses.zip"))[0]],
                         ["libttspico0", "linux-yocto (deployed)", "phone-sku (deployed)"])


class Wiring(unittest.TestCase):
    def test_the_class(self):
        cls = read(CLASS)
        self.assertIn("files/phone-licenses.py", cls)
        self.assertEqual(default("PHONE_LICENSES_IMAGES"), "phone-image")
        # The initramfs of every machine's boot image: INITRAMFS_IMAGE only
        # QEMU's configuration sets (a board's boot image takes
        # phone-bootimg.bbclass' PHONE_BOOTIMG_INITRAMFS), the one
        # tools/sourcepkg.py checks.
        self.assertEqual(default("PHONE_LICENSES_WITH"), "phone-initramfs")
        self.assertRegex(read(BASE), r'(?m)^    INITRAMFS_IMAGE = "phone-initramfs"$')
        self.assertRegex(read(LAYER, "classes-recipe", "phone-bootimg.bbclass"), r'(?m)^PHONE_BOOTIMG_INITRAMFS \?\?= "phone-initramfs"$')
        self.assertRegex(read(FW, "tools", "sourcepkg.py"), r'(?m)^IMAGE, INITRAMFS = productcheck\.IMAGE, "phone-initramfs"$')
        self.assertEqual(default("PHONE_LICENSES_WITHHELD"), pack.WITHHELD)
        self.assertEqual(default("PHONE_LICENSES_FILE"), "${datadir}/phone/licenses.zip")
        self.assertEqual(default("PHONE_LICENSES_META"), pack.META)
        # A weak default a recipe's own setting, or a .bbappend's, replaces.
        self.assertRegex(read(CLASS), r'(?m)^PHONE_LICENSE_TEXTS \?\?= ""$')
        self.assertEqual((pack.SHOWN, pack.HELD), ("1", "0"))

    # The public layers are phone-sources.bbclass' (the sources tar's), by
    # the same names: what is public for the sources is for the licences.
    def test_the_public_layers(self):
        sources = os.path.join(LAYER, "classes-global", "phone-sources.bbclass")
        public = words(CLASS, "PHONE_LICENSES_LAYERS")
        self.assertEqual(public, words(sources, "PHONE_SOURCES_LAYERS"))
        self.assertIn("meta-phone", public)
        self.assertIn(pack.DEV_LAYER, public)
        body = definition("phone_licenses_layer_names").split('"""')[2]
        self.assertEqual(body, re.search(r"^def phone_sources_layer_names\(.*?(?=^\S)", read(sources), re.M | re.S)
                         .group(0).split('"""')[2])

    # Each Rust program's recipe takes its crates' licences, the include
    # tools/cratelicenses.py writes: every built crate with a licence and
    # each licence file under that crate's vendored directory.
    def test_the_crate_includes(self):
        sys.path.insert(0, os.path.join(FW, "tools"))
        self.addCleanup(sys.path.remove, os.path.join(FW, "tools"))
        import cratelicenses
        for pn in ("phone-paint", "phone-gui"):
            recipe = read(LAYER, "recipes-phone", pn, pn + "_0.1.bb")
            self.assertRegex(recipe, r"(?m)^require \$\{BPN\}-crates\.inc\n(#.*\n)*require \$\{BPN\}-licenses\.inc$", pn)
            inc = read(LAYER, "recipes-phone", pn, pn + "-licenses.inc")
            crates, _ = cratelicenses.read_inc(inc)
            self.assertGreater(len(crates), 20, pn)
            names = set(cratelicenses.names(re.search(r'(?m)^LICENSE \+= "& (.*)"$', inc).group(1)))
            for (name, version), (spdx, _) in crates.items():
                self.assertLessEqual(set(cratelicenses.names(cratelicenses.yocto(spdx))), names, name)
            for name, version in re.findall(r"file://\$\{CARGO_VENDORING_DIRECTORY\}/([^/\s]+?)-(\d[^/\s]*)/[^;\s]+;md5=[0-9a-f]{32};spdx=",
                                            inc):
                self.assertIn((name, version), crates)
            self.assertEqual(len(re.findall(r"file://\$\{CARGO_VENDORING_DIRECTORY\}/", inc)), inc.count("file://"), pn)
            self.assertEqual(sum(has for _, has in crates.values()),
                             len(set(re.findall(r"file://\$\{CARGO_VENDORING_DIRECTORY\}/([^/\s]+)/", inc))), pn)

    # kario-jsrt links QuickJS-ng in: its licence and file are the quickjs
    # recipe's.
    def test_what_kario_jsrt_links_in(self):
        jsrt = read(LAYER, "recipes-phone", "kario-jsrt", "kario-jsrt_0.1.bb")
        qjs = read(LAYER, "recipes-phone", "quickjs", "quickjs_0.18.0.bb")
        self.assertRegex(jsrt, r'(?m)^PHONE_LICENSES_LINKED = "quickjs"$')
        licence = re.search(r'(?m)^LICENSE = "(.*)"$', qjs).group(1)
        files = re.search(r'(?m)^LIC_FILES_CHKSUM = "(.*)"$', qjs).group(1)
        self.assertIn('PHONE_LICENSES_LINKED_LICENSE[quickjs] = "%s"' % licence, jsrt)
        self.assertIn('PHONE_LICENSES_LINKED_FILES[quickjs] = "%s"' % files.replace("file://", ""), jsrt)

    # The AOM patent licence goes with the images' AV1 decoder, dav1d: its
    # doc/PATENTS by its checksum. FFmpeg decodes AV1 with it alone (no
    # native av1 decoder, no libaom), and tools/sourcepkg.py checks the
    # release carries it.
    def test_the_av1_decoder_carries_the_aom_patent_licence(self):
        self.assertRegex(read(CLASS), r'(?m)^PHONE_LICENSE_NOTICES \?\?= ""$')
        recipe = read(LAYER, "recipes-multimedia", "dav1d", "dav1d_1.5.3.bb")
        self.assertRegex(recipe, r'(?m)^PHONE_LICENSE_NOTICES = "file://doc/PATENTS;md5=[0-9a-f]{32}"$')
        self.assertRegex(read(FW, "tools", "sourcepkg.py"), r'(?m)^AV1 = \(.*"dav1d".*\)$')
        for path in glob.glob(os.path.join(HERE, "kas", "*.yml")):
            for codecs in re.findall(r"--enable-(?:de|en)coder=(\S+)", read(path)):
                self.assertLessEqual({c for c in codecs.split(",") if "av1" in c or "aom" in c}, {"libdav1d"}, path)

    # The AOM patent licence goes with the images' AV1 decoder, dav1d: its
    # doc/PATENTS by its checksum. FFmpeg decodes AV1 with it alone (no
    # native av1 decoder, no libaom), and tools/sourcepkg.py checks the
    # release carries it.
    def test_the_av1_decoder_carries_the_aom_patent_licence(self):
        self.assertRegex(read(CLASS), r'(?m)^PHONE_LICENSE_NOTICES \?\?= ""$')
        recipe = read(LAYER, "recipes-multimedia", "dav1d", "dav1d_1.5.3.bb")
        self.assertRegex(recipe, r'(?m)^PHONE_LICENSE_NOTICES = "file://doc/PATENTS;md5=[0-9a-f]{32}"$')
        self.assertRegex(read(FW, "tools", "sourcepkg.py"), r'(?m)^AV1 = \(.*"dav1d".*\)$')
        for path in glob.glob(os.path.join(HERE, "kas", "*.yml")):
            for codecs in re.findall(r"--enable-(?:de|en)coder=(\S+)", read(path)):
                self.assertLessEqual({c for c in codecs.split(",") if "av1" in c or "aom" in c}, {"libdav1d"}, path)

    # The AOM patent licence goes with the images' AV1 decoder, dav1d: its
    # doc/PATENTS by its checksum. FFmpeg decodes AV1 with it alone (no
    # native av1 decoder, no libaom), and tools/sourcepkg.py checks the
    # release carries it.
    def test_the_av1_decoder_carries_the_aom_patent_licence(self):
        self.assertRegex(read(CLASS), r'(?m)^PHONE_LICENSE_NOTICES \?\?= ""$')
        recipe = read(LAYER, "recipes-multimedia", "dav1d", "dav1d_1.5.3.bb")
        self.assertRegex(recipe, r'(?m)^PHONE_LICENSE_NOTICES = "file://doc/PATENTS;md5=[0-9a-f]{32}"$')
        self.assertRegex(read(FW, "tools", "sourcepkg.py"), r'(?m)^AV1 = \(.*"dav1d".*\)$')
        for path in glob.glob(os.path.join(HERE, "kas", "*.yml")):
            for codecs in re.findall(r"--enable-(?:de|en)coder=(\S+)", read(path)):
                self.assertLessEqual({c for c in codecs.split(",") if "av1" in c or "aom" in c}, {"libdav1d"}, path)

    # The AOM patent licence goes with the images' AV1 decoder, dav1d: its
    # doc/PATENTS by its checksum. FFmpeg decodes AV1 with it alone (no
    # native av1 decoder, no libaom), and tools/sourcepkg.py checks the
    # release carries it.
    def test_the_av1_decoder_carries_the_aom_patent_licence(self):
        self.assertRegex(read(CLASS), r'(?m)^PHONE_LICENSE_NOTICES \?\?= ""$')
        recipe = read(LAYER, "recipes-multimedia", "dav1d", "dav1d_1.5.3.bb")
        self.assertRegex(recipe, r'(?m)^PHONE_LICENSE_NOTICES = "file://doc/PATENTS;md5=[0-9a-f]{32}"$')
        self.assertRegex(read(FW, "tools", "sourcepkg.py"), r'(?m)^AV1 = \(.*"dav1d".*\)$')
        for path in glob.glob(os.path.join(HERE, "kas", "*.yml")):
            for codecs in re.findall(r"--enable-(?:de|en)coder=(\S+)", read(path)):
                self.assertLessEqual({c for c in codecs.split(",") if "av1" in c or "aom" in c}, {"libdav1d"}, path)

    # The firmware the image boots under where it is built with it: U-Boot
    # (the emulator's, the 6T's), and OP-TEE and TF-A under it on the
    # emulator, are deployed entries of the image's licences.
    def test_the_firmware_overlays(self):
        for name, recipes in (("uboot-qemu.yml", "u-boot"), ("tee-qemu.yml", "u-boot optee-os trusted-firmware-a"),
                              ("fajita-uboot.yml", "u-boot")):
            self.assertRegex(read(HERE, "kas", name), r'(?m)^    PHONE_LICENSES_DEPLOYED:append = " %s"$' % recipes, name)

    # Every image build: the base kas file every machine's includes.
    def test_the_kas_files(self):
        self.assertRegex(read(BASE), r'(?m)^    INHERIT \+= "phone-licenses"$')
        for path in glob.glob(os.path.join(HERE, "kas", "*.yml")):
            text = read(path)
            if path != BASE:
                self.assertNotIn("phone-licenses", text, path)
            if re.search(r"(?m)^target:", text) or re.search(r"(?m)^machine: (?!qemuarm64-secureboot)", text):
                self.assertTrue(path == BASE or "yocto/kas/phone-qemuarm64.yml" in text
                                or "yocto/kas/phone-fajita.yml" in text, path)


if __name__ == "__main__":
    unittest.main()
