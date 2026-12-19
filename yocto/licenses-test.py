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
and the images it is told of (the file) only. The generator must keep
each text once, name the files, mark the NOTICEs, list a package under a
withheld licence or of a recipe that withholds its texts by its licence
alone, and write the same bytes for the same contents; its dev mode
gives the dev build Kario's own licence and its Go modules' texts.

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

spec = importlib.util.spec_from_file_location("phone_licenses", PACK)
pack = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pack)

APACHE = b"Apache License\nVersion 2.0, January 2004\n"
PICO_NOTICE = b"Copyright (C) 2008-2009 SVOX AG, Baslerstr. 30, 8048 Zuerich, Switzerland\n"


def read(*p):
    with open(os.path.join(*p), encoding="utf-8") as f:
        return f.read()


def write(path, data=b"x"):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "wb") as f:
        f.write(data if isinstance(data, bytes) else data.encode())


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


class Generator(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp)
        lic = os.path.join(self.tmp, "licenses")
        pico = licdir(lic, "picotts", {"generic_Apache-2.0": APACHE, "NOTICE": PICO_NOTICE},
                      {"files": {"NOTICE": "lib/NOTICE"}, "notices": ["NOTICE"], "texts": True})
        jsrt = licdir(lic, "kario-jsrt", {"generic_Apache-2.0": APACHE, "LICENSE": APACHE},
                      {"files": {"LICENSE": "LICENSE"}, "notices": [], "texts": True})
        kernel = licdir(lic, "linux-yocto", {"COPYING": "GPL-2.0 with the syscall note",
                                             "generic_GPL-2.0-with-Linux-syscall-note": "GPL-2.0"})
        vendor = licdir(lic, "fw-vendor", {"LICENSE.qcom": "terms"}, {"files": {}, "notices": [], "texts": True})
        held = licdir(lic, "fw-held", {"generic_MIT": "MIT"}, {"files": {}, "notices": [], "texts": False})
        self.packages = [
            {"name": "libttspico0", "version": "1.0+git0+21089d223e", "recipe": "picotts", "license": "Apache-2.0",
             "licenses": ["Apache-2.0"], "dir": pico, "files": ["NOTICE", "generic_Apache-2.0"]},
            {"name": "libttspico-voice-en-us", "version": "1.0+git0+21089d223e", "recipe": "picotts",
             "license": "Apache-2.0", "licenses": ["Apache-2.0"], "dir": pico, "files": ["NOTICE", "generic_Apache-2.0"]},
            {"name": "kario-jsrt", "version": "0.1", "recipe": "kario-jsrt", "license": "Apache-2.0",
             "licenses": ["Apache-2.0"], "dir": jsrt, "files": ["LICENSE", "generic_Apache-2.0"]},
            {"name": "kernel-module-a", "version": "6.18", "recipe": "linux-yocto",
             "license": "GPL-2.0-with-Linux-syscall-note", "licenses": ["GPL-2.0-with-Linux-syscall-note"],
             "dir": kernel, "files": ["COPYING", "generic_GPL-2.0-with-Linux-syscall-note"]},
            {"name": "firmware-closed", "version": "1", "recipe": "fw-closed", "license": "CLOSED",
             "licenses": ["CLOSED"], "dir": "", "files": []},
            {"name": "firmware-vendor", "version": "2", "recipe": "fw-vendor", "license": "Proprietary",
             "licenses": ["Proprietary"], "dir": vendor, "files": ["LICENSE.qcom"]},
            {"name": "firmware-held", "version": "3", "recipe": "fw-held", "license": "MIT",
             "licenses": ["MIT"], "dir": held, "files": ["generic_MIT"]},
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

    def test_withheld_patterns(self):
        out, said = self.run_pack(self.packages, "--withheld", "CLOSED Qualcomm-*")
        by = {e["name"]: e for e in unzip(out)[0]}
        self.assertFalse(by["firmware-vendor"]["withheld"])
        self.assertEqual([f["name"] for f in by["firmware-vendor"]["files"]], ["LICENSE.qcom"])
        self.packages[5]["licenses"] = ["Qualcomm-Proprietary-1"]
        out, _ = self.run_pack(self.packages, "--withheld", "CLOSED Qualcomm-*")
        self.assertTrue({e["name"]: e for e in unzip(out)[0]}["firmware-vendor"]["withheld"])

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


class Dev(unittest.TestCase):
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
            ("pkg/mod/golang.org/x/sys@v0.47.0/LICENSE", False), ("pkg/mod/golang.org/x/sys@v0.47.0/NOTICE", True)])
        self.assertEqual(texts[e["files"][0]["text"]], APACHE)
        self.assertEqual(texts[e["files"][3]["text"]], b"sys notice")
        # Again, after a module left vendor/: nothing of it stays.
        os.remove(os.path.join(tmp, "vendor/golang.org/x/sys/NOTICE"))
        subprocess.run([sys.executable, PACK, "dev", tmp, out], check=True, capture_output=True)
        self.assertEqual(len(unzip(out)[0][0]["files"]), 3)

    # The generated include as gomodinc.py writes it: every entry read.
    def test_the_real_include(self):
        inc = read(LAYER, "recipes-phone", "phone-fw", "phone-fw-licenses.inc")
        self.assertRegex(inc, r'(?m)^LICENSE \+= "& .*"$')
        self.assertEqual(len(re.findall(r"file://pkg/mod/([^@\s]+)@([^/\s]+)/([^;\s]+);", inc)), inc.count("file://"))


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

    def getVar(self, name):
        return self.v.get(name, "")

    def appendVar(self, name, value):
        self.v[name] = self.v.get(name, "") + value

    def appendVarFlag(self, var, flag, value):
        self.flags[(var, flag)] = self.flags.get((var, flag), "") + value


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
        self.bb = types.SimpleNamespace(
            note=self.log["note"].append, warn=self.log["warn"].append, fatal=fatal,
            fetch=types.SimpleNamespace(decodeurl=decodeurl),
            data=types.SimpleNamespace(inherits_class=lambda c, d: c in d.inherits))

    def run_it(self, name, d, **g):
        env = {"bb": self.bb, "os": os, **g}
        exec(definition("phone_licenses_stored"), env)
        exec(definition("phone_licenses_packages"), env)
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
                texts="1", s=None):
        unpack = os.path.join(self.tmp, "sources")
        s = s or os.path.join(unpack, s_rel)
        dest = os.path.join(self.tmp, "license-destdir", "picotts")
        os.makedirs(dest, exist_ok=True)
        d = D(PN="picotts", LICSSTATEDIR=os.path.join(self.tmp, "license-destdir"), S=s, UNPACKDIR=unpack,
              WORKDIR=self.tmp, LIC_FILES_CHKSUM=lic, PHONE_LICENSES_META="phone-licenses.json", PHONE_LICENSE_TEXTS=texts,
              PHONE_LICENSES_NOTICE=default("PHONE_LICENSES_NOTICE"), PHONE_LICENSES_NOTICE_MAX="100")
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
        self.assertTrue(meta["texts"])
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
        self.assertFalse(meta["texts"])

    # A licence LIC_FILES_CHKSUM names by its absolute path (phone-paint's
    # checkout's LICENSE above S) is named by its path in UNPACKDIR, else in
    # WORKDIR, else by its base name: never by a path of the build host.
    def test_absolute_paths(self):
        unpack = os.path.join(self.tmp, "sources")
        os.makedirs(os.path.join(unpack, "paint"))
        meta, _ = self.notices(s_rel="paint", lic="file://%s/LICENSE;md5=a file://%s/x/COPYING;md5=b file:///usr/share/common/MIT;md5=c"
                               % (unpack, self.tmp))
        self.assertEqual(meta["files"], {"LICENSE": "LICENSE", "COPYING": "x/COPYING", "MIT": "MIT"})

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
        libttspico0), busybox (in the initramfs too), the kernel's module."""
        w = os.path.join(self.tmp, "tmp")
        pkgdata = os.path.join(w, "pkgdata")
        lic = os.path.join(w, "deploy", "licenses")
        data = {
            "picotts": ("libttspico0", {"PN": "picotts", "PV": "1.0", "LICENSE": "Apache-2.0"}),
            "busybox": ("busybox", {"PN": "busybox", "PV": "1.37.0", "LICENSE:busybox": "GPL-2.0-only & bzip2-1.0.6"}),
            "kernel-module-a": ("kernel-module-a", {"PN": "linux-yocto", "PV": "6.18", "LICENSE": "GPLv2"}),
            "dropbear": ("dropbear", {"PN": "dropbear", "PV": "2025", "LICENSE": "(MIT | BSD-3-Clause) & Unlicense"}),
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
        deploy = os.path.join(w, "deploy", "images", "qemuarm64")
        write(os.path.join(deploy, "phone-initramfs-qemuarm64.manifest"), "busybox cortexa57 1.37.0\nkernel-module-a qemuarm64 6.18\n")
        rootfs = os.path.join(w, "rootfs")
        os.makedirs(rootfs)
        return D(PKGDATA_DIR=pkgdata, LICENSE_DIRECTORY=lic, SSTATE_ARCHS="all aarch64 cortexa57 qemuarm64",
                 PHONE_LICENSES_META="phone-licenses.json", INCOMPATIBLE_LICENSE="GPL-3.0*", WORKDIR=w,
                 PHONE_LICENSES_WITH="phone-initramfs", MACHINE="qemuarm64", DEPLOY_DIR_IMAGE=deploy, IMAGE_ROOTFS=rootfs,
                 PHONE_LICENSES_FILE="/usr/share/phone/licenses.zip", PHONE_LICENSES_PACK=PACK,
                 PHONE_LICENSES_WITHHELD=default("PHONE_LICENSES_WITHHELD"))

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
        self.run_pack(d, ["libttspico0", "busybox", "dropbear"])
        index, texts = unzip(os.path.join(d.getVar("IMAGE_ROOTFS"), "usr/share/phone/licenses.zip"))
        by = {e["name"]: e for e in index}
        self.assertEqual(sorted(by), ["busybox", "dropbear", "kernel-module-a", "libttspico0"])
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
        self.assertTrue(any("4 packages of 4 recipes" in n for n in self.log["note"]), self.log["note"])
        lst = json.loads(read(d.getVar("WORKDIR"), "phone-licenses-packages.json"))
        self.assertEqual({p["name"]: p["licenses"] for p in lst}["kernel-module-a"], ["GPL-2.0-only"])

    def test_no_initramfs_manifest(self):
        d = self.image()
        os.remove(os.path.join(d.getVar("DEPLOY_DIR_IMAGE"), "phone-initramfs-qemuarm64.manifest"))
        with self.assertRaises(SystemExit):
            self.run_pack(d, ["libttspico0"])
        self.assertIn("no manifest of phone-initramfs", self.log["fatal"][0])
        d.v["PHONE_LICENSES_WITH"] = ""
        self.run_pack(d, ["libttspico0"])
        self.assertEqual([e["name"] for e in unzip(os.path.join(d.getVar("IMAGE_ROOTFS"), "usr/share/phone/licenses.zip"))[0]],
                         ["libttspico0"])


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
