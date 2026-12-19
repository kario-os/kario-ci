"""Tests for tools/sourcepkg.py and make product's licence material
(24-sku-framework.md §8.5): the collection and its checks on a fake work
directory (the images' manifests, deploy/licenses, deploy/sources as
archiver.bbclass and phone-sources.bbclass leave it, the image and its
initramfs), each refusal and what passes; the overlay's archiver settings
and the class's parts; make product's order."""
import base64
import bz2
import contextlib
import gzip
import hashlib
import io
import json
import lzma
import os
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest
import zipfile

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import productcheck  # noqa: E402
import sku  # noqa: E402
import sourcepkg  # noqa: E402

QEMU, PHONE = "qemu-t9", "oneplus-fajita-t9"
STAMP = "20261216000000"
TUNE, SYS = "cortexa57", "aarch64-poky-linux"
# recipe: its version and licence, and the architecture of its directory in
# deploy/licenses (None: the machine's).
RECIPES = {
    "busybox": ("1.37.0", "GPL-2.0-only & bzip2-1.0.6", TUNE),
    "cryptsetup": ("2.8.1", "GPL-2.0-with-OpenSSL-exception", TUNE),
    "glibc": ("2.43", "GPL-2.0-only & LGPL-2.1-or-later", TUNE),
    "glibc-locale": ("2.43", "GPL-2.0-only & LGPL-2.1-or-later", TUNE),
    "libgcc": ("15.2.0", "GPL-3.0-with-GCC-exception", TUNE),
    "linux-yocto": ("6.18", "GPL-2.0-only", None),
    "openssl": ("3.5.4", "Apache-2.0", TUNE),
    "firmware-foo": ("1.0", "CLOSED", "allarch"),
    "phone-sku": ("0.1", "Apache-2.0", None),
}
# (package, recipe, licence, architecture) of the image and of its initramfs.
ROOTFS = [("busybox", "busybox", "GPL-2.0-only & bzip2-1.0.6", TUNE),
          ("busybox-syslog", "busybox", "GPL-2.0-only", TUNE),
          ("libc6", "glibc", "GPL-2.0-only & LGPL-2.1-or-later", TUNE),
          ("glibc-binary-localedata-en-us", "glibc-locale", "GPL-2.0-only & LGPL-2.1-or-later", TUNE),
          ("libgcc1", "libgcc", "GPL-3.0-with-GCC-exception", TUNE),
          ("kernel-module-foo", "linux-yocto", "GPL-2.0-only", None),
          ("libssl3", "openssl", "Apache-2.0", TUNE),
          ("firmware-foo", "firmware-foo", "CLOSED", "all")]
INITRAMFS = [("busybox", "busybox", "GPL-2.0-only & bzip2-1.0.6", TUNE),
             ("cryptsetup", "cryptsetup", "GPL-2.0-with-OpenSSL-exception", TUNE),
             ("libc6", "glibc", "GPL-2.0-only & LGPL-2.1-or-later", TUNE)]
# (recipe, licence, files) of image_license.manifest.
DEPLOYED = [("linux-yocto", "GPL-2.0-only", "Image"), ("phone-sku", "Apache-2.0", "")]
CONFIG = "CONFIG_MODULE_SIG=y\nCONFIG_MODULE_SIG_KEY=\"certs/kario-modules.pem\"\n"


def pem(kind, lines=6):
    """A PEM block of random base64, made here: the tree holds no key."""
    body = base64.b64encode(os.urandom(48 * lines)).decode()
    wrapped = "\n".join(body[i:i + 64] for i in range(0, len(body), 64))
    return f"-----BEGIN {kind}-----\n{wrapped}\n-----END {kind}-----\n".encode()


def private(kind=""):
    return pem(f"{kind}PRIVATE KEY")


def der(tag, content):
    n = len(content)
    size = n.to_bytes((n.bit_length() + 7) // 8, "big")
    return bytes([tag]) + (bytes([n]) if n < 0x80 else bytes([0x80 | len(size)]) + size) + content


def pem_of(kind, data):
    body = base64.b64encode(data).decode()
    wrapped = "\n".join(body[i:i + 64] for i in range(0, len(body), 64))
    return f"-----BEGIN {kind}-----\n{wrapped}\n-----END {kind}-----\n".encode()


def rsa_key():
    """An RSA private key's DER (PKCS#1) of random numbers, and its private
    exponent's bytes."""
    def integer(size):
        return der(0x02, b"\x01" + os.urandom(size - 1))
    d = b"\x01" + os.urandom(255)
    parts = [der(0x02, b"\x00"), integer(257), der(0x02, b"\x01\x00\x01"), der(0x02, d)]
    return der(0x30, b"".join(parts + [integer(129), integer(129), integer(128), integer(128), integer(128)])), d


def tar_bytes(files):
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w") as t:
        for name, data in files.items():
            info = tarfile.TarInfo(name)
            info.size = len(data)
            t.addfile(info, io.BytesIO(data))
    return buf.getvalue()


def packed(kind, files):
    """files as an archive: a compressed tar, a zip or a plain tar."""
    if kind == "zip":
        buf = io.BytesIO()
        with zipfile.ZipFile(buf, "w", zipfile.ZIP_DEFLATED) as z:
            for name, data in files.items():
                z.writestr(name, data)
        return buf.getvalue()
    raw = tar_bytes(files)
    return {"tar": lambda b: b, "gz": gzip.compress, "xz": lzma.compress, "bz2": bz2.compress}[kind](raw)


def cpio(files):
    """A newc cpio archive (what the initramfs's .cpio.gz holds)."""
    out, ino = b"", 1
    for name, data in list(files.items()) + [("TRAILER!!!", b"")]:
        mode = 0o040755 if data is None else (0 if name == "TRAILER!!!" else 0o100644)
        data = data or b""
        raw = name.encode() + b"\0"
        out += b"070701" + b"".join(b"%08X" % v for v in (ino, mode, 0, 0, 1, 0, len(data), 0, 0, 0, 0, len(raw), 0))
        out += raw
        out += b"\0" * (-len(out) % 4) + data
        out += b"\0" * (-len(out) % 4)
        ino += 1
    return out


def source(recipe, version, licence, files, uris, revision="r0", build=True):
    """A recipe's directory of deploy/sources: its files, and its
    phone-sources.json naming each SRC_URI entry's file and the archive of
    the recipe (build: its files, True for recipe_files', None for no
    archive) with the public layers (layers; None: named none), and the
    files of other layers left out of it (left)."""
    return {"recipe": recipe, "version": version, "revision": revision, "license": licence, "files": files,
            "sources": [{"uri": u, "file": f} for u, f in uris], "build": build, "layers": ("meta", "meta-phone"),
            "left": []}


def recipe_files(info):
    """What phone-sources.bbclass's do_ar_recipe packs of a recipe: its .bb,
    an include, a bbappend and two classes, each under its layer's name."""
    if info["build"] is not True:
        return dict(info["build"])
    pn, pv = info["recipe"], info["version"]
    return {f"meta/recipes-core/{pn}/{pn}_{pv}.bb": f'require {pn}.inc\nLICENSE = "{info["license"]}"\n'.encode(),
            f"meta/recipes-core/{pn}/{pn}.inc": b"inherit autotools\n",
            f"meta-phone/recipes-core/{pn}/{pn}_%.bbappend": b'FILESEXTRAPATHS:prepend := "${THISDIR}/files:"\n',
            "meta/classes-global/base.bbclass": b"addtask build\n",
            "meta/classes-recipe/autotools.bbclass": b"autotools_do_configure() {\n}\n"}


def default_sources():
    return {
        "busybox": source("busybox", "1.37.0", "GPL-2.0-only & bzip2-1.0.6", {
            "busybox-1.37.0.tar.bz2": packed("bz2", {"busybox-1.37.0/Makefile": b"all:\n"}),
            "0001-fix.patch": b"--- a/x\n+++ b/x\n",
            "series": b"0001-fix.patch -p1\n"},
            [("https://busybox.net/downloads/busybox-${PV}.tar.bz2", "busybox-1.37.0.tar.bz2"),
             ("file://0001-fix.patch", "0001-fix.patch")]),
        "cryptsetup": source("cryptsetup", "2.8.1", "GPL-2.0-with-OpenSSL-exception", {
            "cryptsetup-2.8.1.tar.xz": packed("xz", {"cryptsetup-2.8.1/README": b"cryptsetup\n"})},
            [("https://www.kernel.org/pub/linux/utils/cryptsetup/cryptsetup-2.8.1.tar.xz", "cryptsetup-2.8.1.tar.xz")]),
        "glibc": source("glibc", "2.43", "GPL-2.0-only & LGPL-2.1-or-later", {
            "glibc-2.43-r0.tar.xz": packed("xz", {"git/README": b"glibc\n"})},
            [("git://sourceware.org/git/glibc.git;protocol=https;branch=release/2.43/master", "glibc-2.43-r0.tar.xz")]),
        "gcc-source-15.2.0": source("gcc-source-15.2.0", "15.2.0", "GPL-3.0-with-GCC-exception & GPL-3.0-only", {
            "gcc-15.2.0.tar.xz": packed("xz", {"gcc-15.2.0/README": b"gcc\n"})},
            [("https://ftp.gnu.org/gnu/gcc/gcc-15.2.0/gcc-15.2.0.tar.xz", "gcc-15.2.0.tar.xz")]),
        "linux-yocto": source("linux-yocto", "6.18", "GPL-2.0-only", {
            "linux-yocto-6.18-r0-machine.tar.xz": packed("xz", {"linux/Makefile": b"VERSION = 6\n",
                                                                "linux/certs/Kconfig": b"config MODULE_SIG_KEY\n"}),
            "defconfig": b"CONFIG_ARM64=y\n",
            "phone-lockdown.cfg": b"CONFIG_MODULE_SIG_KEY=\"certs/kario-modules.pem\"\n"},
            [("git://git.yoctoproject.org/linux-yocto.git;name=machine;branch=v6.18/standard/base",
              "linux-yocto-6.18-r0-machine.tar.xz"),
             ("https://example.org/config-qemuarm64;downloadfilename=defconfig", "defconfig"),
             ("file://phone-lockdown.cfg", "phone-lockdown.cfg")]),
    }


def write(path, data):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "wb" if isinstance(data, bytes) else "w") as f:
        f.write(data)


def entries(rows, kind):
    if kind == "packages":
        return "".join(f"PACKAGE NAME: {p}\nPACKAGE VERSION: 1\nRECIPE NAME: {r}\nLICENSE: {lic}\n\n"
                       for p, r, lic, _ in rows)
    return "".join(f"RECIPE NAME: {r}\nVERSION: 1\nLICENSE: {lic}\nFILES: {files}\n\n" for r, lic, files in rows)


class Fake:
    """A SKU's work directory after make product's build."""

    def __init__(self, root, ident=QEMU):
        self.root, self.ident = root, ident
        self.work = os.path.join(root, "work")
        self.machine = productcheck.board_of(ident)["machine"]
        self.arch = self.machine.replace("-", "_")
        self.tmp = os.path.join(self.work, "build", "tmp")
        self.images = os.path.join(self.tmp, "deploy", "images", self.machine)
        self.licenses = os.path.join(self.tmp, "deploy", "licenses")
        self.release = os.path.join(self.tmp, "deploy", "release", self.machine)
        self.keys = os.path.join(self.work, "ota-keys")
        self.rootfs, self.initramfs, self.deployed = list(ROOTFS), list(INITRAMFS), list(DEPLOYED)
        self.recipes = dict(RECIPES)
        self.sources = default_sources()
        self.rootfs_files = {"etc/passwd": b"root:x:0:0:root:/home/root:/bin/sh\n"}
        self.initramfs_files = {"init": b"#!/bin/sh\n", "etc": None}
        # The NOTICE files of recipes (by their names in deploy/licenses);
        # whether phone-licenses.bbclass wrote its index beside each
        # recipe's texts and the image's file, and a change to that file's
        # index and texts.
        self.notices = {"openssl": {"NOTICE": b"OpenSSL's NOTICE\n"}}
        self.meta, self.phone_licenses = True, True
        self.edit_licences = lambda index, texts: None

    def licences_zip(self):
        """The image's file as phone-licenses.py writes it: each package of
        the image and the initramfs with its recipe's COPYING and NOTICE
        files, a CLOSED one by its licence's name alone."""
        index, texts = {}, {}
        for p, r, lic, _ in self.rootfs + (self.initramfs or []):
            held = "CLOSED" in lic
            files = [] if held else [("COPYING", f"the licence of {r}\n".encode())] + sorted(self.notices.get(r, {}).items())
            for name, data in files:
                texts["texts/" + hashlib.sha256(data).hexdigest()] = data
            index.setdefault(p, {"name": p, "version": "1", "recipe": r, "license": lic, "withheld": held,
                                 "files": [{"name": n, "text": "texts/" + hashlib.sha256(data).hexdigest(),
                                            "notice": n != "COPYING"} for n, data in files]})
        index = sorted(index.values(), key=lambda e: e["name"])
        self.edit_licences(index, texts)
        out = io.BytesIO()
        with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED) as z:
            z.writestr("index.json", json.dumps({"packages": index}))
            for name, data in sorted(texts.items()):
                z.writestr(name, data)
        return out.getvalue()

    def build(self):
        """Writes it all; the image's directory of deploy/licenses."""
        for pn, (version, licence, arch) in self.recipes.items():
            d = os.path.join(self.licenses, arch or self.arch, pn)
            write(os.path.join(d, "recipeinfo"), f"LICENSE: {licence}\nPR: r0\nPV: {version}\n")
            write(os.path.join(d, "COPYING"), f"the licence of {pn}\n")
            for name, data in self.notices.get(pn, {}).items():
                write(os.path.join(d, name), data)
            if self.meta:
                write(os.path.join(d, sourcepkg.PHONE_LICENSES_META), json.dumps(
                    {"files": {"COPYING": "COPYING"}, "notices": sorted(self.notices.get(pn, {})), "texts": True}))
        if self.phone_licenses:
            self.rootfs_files["usr/share/phone/licenses.zip"] = self.licences_zip()
        else:
            self.rootfs_files.pop("usr/share/phone/licenses.zip", None)
        # deploy/licenses' generic texts may be links kas-container made.
        common = os.path.join(self.work, "layers", "common-licenses", "GPL-2.0-only")
        write(common, "GNU GENERAL PUBLIC LICENSE Version 2\n")
        kernel = os.path.join(self.licenses, self.arch, "linux-yocto", "generic_GPL-2.0-only")
        if "linux-yocto" in self.recipes:
            os.symlink("/work/layers/common-licenses/GPL-2.0-only", kernel)
        for info in self.sources.values():
            pf = f"{info['recipe']}-{info['version']}-{info['revision']}"
            arch = "allarch-poky-linux" if info["recipe"].startswith("gcc-source") else SYS
            d = os.path.join(self.tmp, "deploy", "sources", arch, pf)
            files, meta = dict(info["files"]), {k: v for k, v in info.items() if k not in ("build", "layers", "left")}
            if info["build"] is not None:
                name = f"{pf}-recipe.tar.xz"
                files[name] = packed("xz", {f"{pf}-recipe/{p}": data for p, data in recipe_files(info).items()})
                meta["recipe_archive"] = name
                if info["layers"] is not None:
                    meta["recipe_layers"] = list(info["layers"])
                write(os.path.join(d, sourcepkg.LEFT), json.dumps({"left": info["left"]}, indent=1) + "\n")
            for name, data in files.items():
                write(os.path.join(d, name), data)
            meta.update(files=sorted(files), epoch="")
            write(os.path.join(d, sourcepkg.SOURCES), json.dumps(meta, indent=1, sort_keys=True) + "\n")
        image = self.image("phone-image", f"phone-image-{self.machine}.rootfs", self.rootfs, self.deployed)
        root = os.path.join(self.root, "rootfs")
        shutil.rmtree(root, ignore_errors=True)
        for path, data in self.rootfs_files.items():
            write(os.path.join(root, path), data)
        ext4 = os.path.join(self.images, f"phone-image-{self.machine}.rootfs.ext4")
        with open(ext4, "wb") as f:
            f.truncate(16 << 20)
        subprocess.run([productcheck.tool("mke2fs"), "-q", "-F", "-t", "ext4", "-d", root, ext4],
                       check=True, capture_output=True)
        if self.initramfs is not None:
            self.image("phone-initramfs", f"phone-initramfs-{self.machine}", self.initramfs, [])
            dated = f"phone-initramfs-{self.machine}-{STAMP}.cpio.gz"
            write(os.path.join(self.images, dated), gzip.compress(cpio(self.initramfs_files)))
            os.symlink(dated, os.path.join(self.images, f"phone-initramfs-{self.machine}.cpio.gz"))
        write(os.path.join(self.tmp, "work-shared", self.machine, "kernel-build-artifacts", ".config"), CONFIG)
        write(os.path.join(self.keys, "kernel-modules.pem"), private() + pem("CERTIFICATE"))
        write(os.path.join(self.keys, "avb.key.pem"), private("RSA "))
        write(os.path.join(self.keys, "avb.pub.pem"), pem("PUBLIC KEY"))
        return image

    def image(self, recipe, link, packages, deployed):
        """An image's package listing (deploy/images, by its dated name and
        the link) and its licence manifests (deploy/licenses/<machine>/)."""
        dated = f"{link}-{STAMP}"
        listing = "".join(f"{p} {('all' if a == 'all' else a or self.arch)} 1\n" for p, _, _, a in packages)
        write(os.path.join(self.images, dated + ".manifest"), listing)
        os.symlink(dated + ".manifest", os.path.join(self.images, link + ".manifest"))
        d = os.path.join(self.licenses, self.arch, dated)
        write(os.path.join(d, "license.manifest"), entries(packages, "packages"))
        write(os.path.join(d, "image_license.manifest"), entries(deployed, "deployed"))
        write(os.path.join(d, "package.manifest"), "".join(p + "\n" for p, _, _, _ in packages))
        # The link kas-container leaves, to the container's path.
        os.symlink(f"/work/build/tmp/deploy/licenses/{self.arch}/{dated}", os.path.join(self.licenses, self.arch, link))
        return d


def run(*argv):
    out = io.StringIO()
    with contextlib.redirect_stdout(out), contextlib.redirect_stderr(out):
        rc = sourcepkg.main(list(argv))
    return rc, out.getvalue()


def members(path):
    with tarfile.open(path) as t:
        return {m.name: (t.extractfile(m).read() if m.isfile() else None) for m in t.getmembers()}


class SourcepkgTest(unittest.TestCase):
    def setUp(self):
        if not productcheck.tool("mke2fs") or not productcheck.tool("debugfs"):
            self.skipTest("no mke2fs and debugfs (e2fsprogs)")
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = tmp.name
        self.fake = Fake(self.tmp)

    def collect(self, *extra):
        self.fake.build()
        return run(*extra, self.fake.ident, self.fake.work)

    def check(self, *extra):
        return run("--check", *extra, self.fake.ident, self.fake.work)

    def tar(self, version=""):
        name = f"kario-{version}-{self.fake.machine}-sources" if version else f"kario-{self.fake.machine}-sources"
        return os.path.join(self.fake.release, name + ".tar"), name

    def assertRow(self, out, status, name, pattern=""):
        self.assertRegex(out, rf"(?m)^  {re.escape(status)}\s+{re.escape(name)}: .*{pattern}", out)

    def test_a_build_passes_with_everything_in_one_directory(self):
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)
        path, top = self.tar()
        self.assertEqual(sorted(os.listdir(self.fake.release)), sorted([
            "license.manifest", "initramfs-license.manifest", "licenses.tar.gz", os.path.basename(path),
            "config-qemuarm64.txt"]))
        for name in ("release", "sources", "recipes", "closed", "tar keys", "image keys", "notices"):
            self.assertRow(out, "ok", name)
        self.assertIn(f"sourcepkg: {QEMU} passes 7 checks", out)
        got = members(path)
        index = got[f"{top}/index.tsv"].decode().splitlines()
        self.assertEqual(index[0], "recipe\tversion\tlicense\tfiles\tbuild")
        self.assertEqual([line.split("\t")[0] for line in index[1:]],
                         ["busybox", "cryptsetup", "gcc-source-15.2.0", "glibc", "linux-yocto"])
        kernel = [line.split("\t") for line in index if line.startswith("linux-yocto\t")][0]
        self.assertEqual(kernel[1:3], ["6.18", "GPL-2.0-only"])
        self.assertEqual(kernel[3].split(), ["linux-yocto-6.18-r0/defconfig", "linux-yocto-6.18-r0/linux-yocto-6.18-r0-machine.tar.xz",
                                             "linux-yocto-6.18-r0/phone-lockdown.cfg"])
        self.assertEqual(kernel[4], "linux-yocto-6.18-r0/linux-yocto-6.18-r0-recipe.tar.xz")
        for f in kernel[3].split() + [kernel[4], "linux-yocto-6.18-r0/phone-sources.json", "README.txt"]:
            self.assertIn(f"{top}/{f}", got)
        with tarfile.open(fileobj=io.BytesIO(got[f"{top}/{kernel[4]}"])) as recipe:
            self.assertIn("linux-yocto-6.18-r0-recipe/meta/recipes-core/linux-yocto/linux-yocto_6.18.bb", recipe.getnames())
        self.assertEqual(json.loads(got[f"{top}/linux-yocto-6.18-r0/phone-sources.json"])["recipe_layers"],
                         ["meta", "meta-phone"])
        self.assertFalse([n for n in got if n.endswith("/phone-sources-left.json")], sorted(got))
        self.assertRow(out, "ok", "recipes", re.escape(
            "each of the 5 recipes in kario-qemuarm64-sources.tar has the archive of its recipe (5 .bb, 5 .bbappend, "
            "5 .inc, 10 .bbclass, of the public layers meta, meta-phone), none with the recipe of firmware-foo") + "$")
        self.assertRow(out, "ok", "sources", re.escape("; left out by name: linux-firmware (no package in the images)"))
        self.assertEqual(got[f"{top}/busybox-1.37.0-r0/series"], b"0001-fix.patch -p1\n")
        readme = got[f"{top}/README.txt"].decode()
        self.assertIn("Kario for qemuarm64", readme)
        self.assertIn("<recipe>-<version>-<revision>-recipe.tar.xz", readme)
        self.assertNotIn("Not here", readme)
        self.assertNotIn(b"PRIVATE", got[f"{top}/README.txt"])
        self.assertFalse([n for n in got if "openssl" in n or "firmware-foo" in n])
        with open(os.path.join(self.fake.release, "config-qemuarm64.txt")) as f:
            self.assertEqual(f.read(), CONFIG)

    def test_the_licences_hold_every_recipe_of_both_images_and_the_manifests(self):
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)
        got = members(os.path.join(self.fake.release, "licenses.tar.gz"))
        for pn in RECIPES:
            self.assertEqual(got[f"licenses/{pn}/COPYING"], f"the licence of {pn}\n".encode())
        self.assertEqual(got["licenses/linux-yocto/generic_GPL-2.0-only"], b"GNU GENERAL PUBLIC LICENSE Version 2\n")
        for image in ("phone-image", "phone-initramfs"):
            for name in ("license.manifest", "image_license.manifest", "package.manifest"):
                self.assertIn(f"licenses/{image}/{name}", got)
        self.assertIn(b"RECIPE NAME: cryptsetup", got["licenses/phone-initramfs/license.manifest"])
        with open(os.path.join(self.fake.release, "license.manifest")) as f:
            self.assertIn("RECIPE NAME: busybox", f.read())

    def test_the_version_names_the_tar(self):
        rc, out = self.collect("--version", "0.7")
        self.assertEqual(rc, 0, out)
        path, top = self.tar("0.7")
        got = members(path)
        self.assertIn(f"{top}/index.tsv", got)
        self.assertIn("Kario 0.7 for qemuarm64", got[f"{top}/README.txt"].decode())

    def test_a_version_of_other_characters_is_refused(self):
        self.fake.build()
        for version in ("0.7 beta", "../x", "-x"):
            with self.subTest(version=version), self.assertRaises(SystemExit):
                run("--version", version, self.fake.ident, self.fake.work)

    def test_a_gpl_recipe_of_the_image_without_sources_fails_named(self):
        del self.fake.sources["busybox"]
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "sources", re.escape(
            "no sources in kario-qemuarm64-sources.tar of 1 recipe(s) of GPL or LGPL packages: "
            "busybox (busybox, busybox-syslog: GPL-2.0-only; GPL-2.0-only & bzip2-1.0.6)"))
        self.assertIn(f"sourcepkg: {QEMU} fails 1 of 7 checks", out)

    def test_a_recipe_of_the_initramfs_alone_needs_its_sources(self):
        del self.fake.sources["cryptsetup"]
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "sources", re.escape("cryptsetup (cryptsetup: GPL-2.0-with-OpenSSL-exception)"))

    def test_gcc_runtime_and_locales_take_gcc_source_and_glibc(self):
        for gone, named in (("gcc-source-15.2.0", "libgcc (libgcc1: "), ("glibc", "glibc (libc6: ")):
            with self.subTest(gone=gone):
                self.setUp()
                del self.fake.sources[gone]
                rc, out = self.collect()
                self.assertEqual(rc, 1, out)
                self.assertRow(out, "FAIL", "sources", re.escape(named))

    def test_a_tar_with_one_gpl_recipe_taken_out_fails(self):
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)
        path, top = self.tar()
        cut = os.path.join(self.tmp, "cut.tar")
        with tarfile.open(path) as src, tarfile.open(cut, "w") as dst:
            for m in src.getmembers():
                if m.name.startswith(f"{top}/glibc-"):
                    continue
                data = src.extractfile(m).read() if m.isfile() else None
                if m.name == f"{top}/index.tsv":
                    data = b"".join(line for line in io.BytesIO(data) if not line.startswith(b"glibc\t"))
                    m.size = len(data)
                dst.addfile(m, io.BytesIO(data) if data is not None else None)
        rc, out = self.check("--tar", cut)
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "sources", re.escape(
            "no sources in cut.tar of 2 recipe(s) of GPL or LGPL packages: glibc (libc6: "))
        self.assertRow(out, "FAIL", "sources", re.escape("glibc-locale (glibc-binary-localedata-en-us: "))
        rc, out = self.check()
        self.assertEqual(rc, 0, out)

    def test_a_source_entry_in_no_file_fails(self):
        # A git source DL_DIR holds as a shallow tarball only, which
        # phone-sources.bbclass could not pack either.
        kernel = self.fake.sources["linux-yocto"]
        del kernel["files"]["linux-yocto-6.18-r0-machine.tar.xz"]
        kernel["sources"][0]["file"] = None
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "sources", re.escape(
            "linux-yocto: git://git.yoctoproject.org/linux-yocto.git;name=machine;branch=v6.18/standard/base "
            "archived in no file"))

    def test_a_listed_file_missing_or_an_unlisted_one_fails(self):
        rc, out = self.collect()
        path, top = self.tar()
        cut = os.path.join(self.tmp, "cut.tar")
        with tarfile.open(path) as src, tarfile.open(cut, "w") as dst:
            for m in src.getmembers():
                if m.name != f"{top}/linux-yocto-6.18-r0/phone-lockdown.cfg":
                    dst.addfile(m, src.extractfile(m) if m.isfile() else None)
            extra = tarfile.TarInfo(f"{top}/busybox-1.37.0-r0/stray.patch")
            extra.size = 3
            dst.addfile(extra, io.BytesIO(b"x\n\n"))
        rc, out = self.check("--tar", cut)
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "sources", re.escape("linux-yocto: linux-yocto-6.18-r0/phone-lockdown.cfg not in cut.tar"))
        self.assertRow(out, "FAIL", "sources", re.escape("1 file(s) index.tsv lists for no recipe: busybox-1.37.0-r0/stray.patch"))

    def test_sources_of_another_version_fail_and_the_image_version_is_taken(self):
        old = source("busybox", "1.36.1", "GPL-2.0-only & bzip2-1.0.6", {"busybox-1.36.1.tar.bz2": b"BZh"},
                     [("https://busybox.net/downloads/busybox-${PV}.tar.bz2", "busybox-1.36.1.tar.bz2")])
        self.fake.sources["busybox-old"] = old
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)
        index = members(self.tar()[0])[f"{self.tar()[1]}/index.tsv"].decode()
        self.assertIn("busybox\t1.37.0\t", index)
        self.assertNotIn("1.36.1", index)
        self.setUp()
        self.fake.sources["busybox"] = old
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "sources", re.escape("busybox's sources are of 1.36.1, the image's busybox of 1.37.0"))

    def test_a_closed_recipe_in_the_tar_fails(self):
        for licence in ("CLOSED", "Proprietary & GPL-2.0-only"):
            with self.subTest(licence=licence):
                self.setUp()
                self.fake.recipes["firmware-foo"] = ("1.0", licence, "allarch")
                self.fake.sources["firmware-foo"] = source("firmware-foo", "1.0", licence, {"fw.bin": b"\0"},
                                                           [("git://example.org/fw.git", "fw.bin")])
                rc, out = self.collect()
                self.assertEqual(rc, 1, out)
                self.assertRow(out, "FAIL", "closed", re.escape(
                    f"kario-qemuarm64-sources.tar has CLOSED or Proprietary recipes: firmware-foo ({licence})"))

    def test_a_closed_recipe_of_the_image_is_named_left_out(self):
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)
        self.assertRow(out, "ok", "closed", re.escape("(firmware-foo left out)"))

    def test_a_recipe_without_the_archive_of_its_recipe_fails(self):
        # A build before ARCHIVER_MODE[recipe].
        for pn in ("busybox", "gcc-source-15.2.0"):
            self.fake.sources[pn]["build"] = None
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "recipes", re.escape(
            "no archive of the recipe of 2 recipe(s) in kario-qemuarm64-sources.tar: busybox, gcc-source-15.2.0"))
        self.assertIn(f"sourcepkg: {QEMU} fails 1 of 7 checks", out)

    def test_an_archive_of_a_recipe_taken_out_of_the_tar_or_without_its_recipe_fails(self):
        self.fake.sources["glibc"]["build"] = {"meta/classes-global/base.bbclass": b"addtask build\n"}
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "recipes", re.escape("glibc-2.43-r0/glibc-2.43-r0-recipe.tar.xz holds no recipe (.bb)"))
        self.setUp()
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)
        path, top = self.tar()
        cut = os.path.join(self.tmp, "cut.tar")
        with tarfile.open(path) as src, tarfile.open(cut, "w") as dst:
            for m in src.getmembers():
                if m.name != f"{top}/busybox-1.37.0-r0/busybox-1.37.0-r0-recipe.tar.xz":
                    dst.addfile(m, src.extractfile(m) if m.isfile() else None)
        rc, out = self.check("--tar", cut)
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "recipes", re.escape("busybox-1.37.0-r0/busybox-1.37.0-r0-recipe.tar.xz not in cut.tar"))
        self.assertRow(out, "ok", "sources")

    def test_the_recipe_of_a_closed_recipe_in_an_archive_of_a_recipe_fails(self):
        busybox = self.fake.sources["busybox"]
        files = recipe_files(busybox)
        files.update({"meta-kario-sdm845/recipes-firmware/firmware-foo/firmware-foo_1.0.bb": b'LICENSE = "CLOSED"\n',
                      "meta-phone/recipes-firmware/firmware-foo/firmware-foo_%.bbappend": b"\n",
                      "meta-kario-sdm845/recipes-firmware/firmware-foobar/firmware-foobar_1.0.bb": b"\n"})
        busybox["build"] = files
        busybox["layers"] = ("meta", "meta-kario-sdm845", "meta-phone")
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "recipes", re.escape(
            "busybox-1.37.0-r0/busybox-1.37.0-r0-recipe.tar.xz holds the recipe of CLOSED or Proprietary software: "
            "busybox-1.37.0-r0-recipe/meta-kario-sdm845/recipes-firmware/firmware-foo/firmware-foo_1.0.bb, "
            "busybox-1.37.0-r0-recipe/meta-phone/recipes-firmware/firmware-foo/firmware-foo_%.bbappend") + "$")

    def test_the_files_of_a_private_layer_left_out_are_named(self):
        # A private layer's bbappend of busybox and a global class of its,
        # which do_ar_recipe left out of the archives.
        acme = "meta-acme"
        self.fake.sources["busybox"]["left"] = [f"{acme}/classes-global/acme-flags.bbclass",
                                                f"{acme}/recipes-core/busybox/busybox_%.bbappend"]
        self.fake.sources["glibc"]["left"] = [f"{acme}/classes-global/acme-flags.bbclass"]
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)
        self.assertRow(out, "ok", "recipes", re.escape(
            f"of the public layers meta, meta-phone), none with the recipe of firmware-foo; left out, private layer: "
            f"{acme}/classes-global/acme-flags.bbclass (busybox, glibc), {acme}/recipes-core/busybox/busybox_%.bbappend "
            f"(busybox)") + "$")
        got = members(self.tar()[0])
        for name, data in got.items():
            self.assertNotIn(acme.encode(), data or b"", name)
            if name.endswith("-recipe.tar.xz"):
                with tarfile.open(fileobj=io.BytesIO(data)) as a:
                    self.assertFalse([n for n in a.getnames() if acme in n], name)
        self.assertFalse([n for n in got if n.endswith("/phone-sources-left.json")], sorted(got))
        # A recipe of a private layer: its archive has no .bb.
        self.setUp()
        kernel = self.fake.sources["linux-yocto"]
        kernel["build"] = {"meta-phone/recipes-kernel/linux/phone-kernel.inc": b"inherit kernel\n",
                           "meta/classes-recipe/kernel.bbclass": b"kernel_do_compile() {\n}\n"}
        kernel["left"] = ["meta-vendor-bsp/recipes-kernel/linux/linux-yocto_6.18.bb"]
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "recipes", re.escape(
            "linux-yocto-6.18-r0/linux-yocto-6.18-r0-recipe.tar.xz holds no recipe (.bb); left out, private layer: "
            "meta-vendor-bsp/recipes-kernel/linux/linux-yocto_6.18.bb (linux-yocto)") + "$")

    def test_a_file_of_a_layer_not_public_in_an_archive_fails(self):
        acme = "meta-acme"
        for public in (False, True):
            with self.subTest(public=public):
                self.setUp()
                for pn in ("busybox", "glibc"):
                    info = self.fake.sources[pn]
                    info["build"] = recipe_files(info)
                    info["build"][f"{acme}/classes-global/acme-flags.bbclass"] = b'CFLAGS += "-DACME"\n'
                    if public:
                        info["layers"] = ("meta", acme, "meta-phone")
                self.fake.sources["busybox"]["build"][f"{acme}/recipes-core/busybox/busybox_%.bbappend"] = b"\n"
                rc, out = self.collect()
                if public:
                    # The product's kas file made it public.
                    self.assertEqual(rc, 0, out)
                    self.assertRow(out, "ok", "recipes", re.escape(
                        f"of the public layers meta, {acme}, meta-phone), none with the recipe of firmware-foo; public by "
                        f"the product's kas file: {acme}") + "$")
                    continue
                self.assertEqual(rc, 1, out)
                self.assertRow(out, "FAIL", "recipes", re.escape(
                    "files of layers that are not public (PHONE_SOURCES_LAYERS) in the archives of the recipes: "
                    f"{acme}/classes-global/acme-flags.bbclass (layer {acme}; busybox, glibc), "
                    f"{acme}/recipes-core/busybox/busybox_%.bbappend (layer {acme}; busybox)") + "$")
                self.assertIn(f"sourcepkg: {QEMU} fails 1 of 7 checks", out)

    def test_an_archive_without_its_public_layers_named_fails(self):
        # The class before PHONE_SOURCES_LAYERS packed every layer's files.
        for pn in ("busybox", "linux-yocto"):
            self.fake.sources[pn]["layers"] = None
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "recipes", re.escape(
            "no public layers named (phone-sources.json's recipe_layers: a build before PHONE_SOURCES_LAYERS) of 2 "
            "recipe(s): busybox, linux-yocto") + "$")

    def firmware(self, licence):
        """linux-firmware (its recipe's licence names GPL) with a package of
        the image and the initramfs under licence, and what a build before
        COPYLEFT_PN_EXCLUDE left of it in deploy/sources."""
        recipe = "GPL-2.0-only & Firmware-qcom & WHENCE"
        self.fake.recipes["linux-firmware"] = ("20261019", recipe, "allarch")
        package = ("linux-firmware-qcom-adreno-a630", "linux-firmware", licence, "all")
        self.fake.rootfs.append(package)
        self.fake.initramfs.append(package)
        self.fake.sources["linux-firmware"] = source("linux-firmware", "20261019", recipe, {
            "linux-firmware-20261019.tar.xz": packed("xz", {"linux-firmware-20261019/WHENCE": b"qcom/a630_sqe.fw\n"})},
            [("https://cdn.kernel.org/pub/linux/kernel/firmware/linux-firmware-20261019.tar.xz",
              "linux-firmware-20261019.tar.xz")])

    def test_linux_firmware_is_left_out_by_name(self):
        self.firmware("Firmware-qcom")
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)
        path, top = self.tar()
        got = members(path)
        self.assertFalse([n for n in got if "linux-firmware" in n], sorted(got))
        self.assertIn("Not here: linux-firmware, whose recipe's licence names a GPL one,", got[f"{top}/README.txt"].decode())
        self.assertRow(out, "ok", "sources", re.escape(
            "; left out by name: linux-firmware (1 package(s) in the images, none under GPL or LGPL)"))
        self.assertRow(out, "ok", "release")

    def test_a_gpl_package_of_a_recipe_left_out_by_name_fails(self):
        for leftover in (False, True):
            with self.subTest(leftover=leftover):
                self.setUp()
                self.firmware("GPL-2.0-only")
                if not leftover:
                    del self.fake.sources["linux-firmware"]
                rc, out = self.collect()
                self.assertEqual(rc, 1, out)
                self.assertRow(out, "FAIL", "sources", re.escape(
                    "left out of kario-qemuarm64-sources.tar by name (product.yml's COPYLEFT_PN_EXCLUDE), though their "
                    "packages name GPL or LGPL: linux-firmware (linux-firmware-qcom-adreno-a630: GPL-2.0-only)"))

    def test_a_pem_key_in_a_file_of_the_tar_fails(self):
        for kind in ("", "RSA ", "EC ", "ENCRYPTED ", "OPENSSH "):
            with self.subTest(kind=kind):
                self.setUp()
                self.fake.sources["busybox"]["files"]["0002-test.patch"] = b"+" + private(kind)
                self.fake.sources["busybox"]["sources"].append({"uri": "file://0002-test.patch", "file": "0002-test.patch"})
                rc, out = self.collect()
                self.assertEqual(rc, 1, out)
                self.assertRow(out, "FAIL", "tar keys", re.escape(
                    "kario-qemuarm64-sources.tar gives keys away: busybox-1.37.0-r0/0002-test.patch: a PEM private key"))

    def test_the_words_alone_pass(self):
        # What libraries and MIME data hold: the BEGIN line as a string.
        words = b"\0-----BEGIN " + b"PRIVATE KEY-----\0" + b"-----BEGIN RSA " + b"PRIVATE KEY-----\n...\n"
        self.fake.sources["busybox"]["files"]["0002-pem.patch"] = words
        self.fake.sources["busybox"]["sources"].append({"uri": "file://0002-pem.patch", "file": "0002-pem.patch"})
        self.fake.rootfs_files["usr/lib/libcrypto.so.3"] = b"\x7fELF" + words
        self.fake.rootfs_files["usr/share/mime/magic"] = b"MIME-Magic\0\n" + words
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)

    def test_the_builds_own_key_inside_an_archive_fails(self):
        name = "linux-yocto-6.18-r0-machine.tar.xz"
        for kind in ("xz", "gz", "bz2", "zip", "tar"):
            with self.subTest(kind=kind):
                self.setUp()
                self.fake.build()
                with open(os.path.join(self.fake.keys, "kernel-modules.pem"), "rb") as f:
                    key = f.read()
                write(os.path.join(self.fake.tmp, "deploy", "sources", SYS, "linux-yocto-6.18-r0", name),
                      packed(kind, {"linux/Makefile": b"x\n", "linux/certs/kario-modules.pem": key}))
                rc, out = run(self.fake.ident, self.fake.work)
                self.assertEqual(rc, 1, out)
                self.assertRow(out, "FAIL", "tar keys", re.escape(
                    f"linux-yocto-6.18-r0/{name}: the key of kernel-modules.pem"))

    def test_an_upstream_test_key_inside_an_archive_passes(self):
        self.fake.sources["cryptsetup"]["files"]["cryptsetup-2.8.1.tar.xz"] = packed(
            "xz", {"cryptsetup-2.8.1/tests/test.key": private()})
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)
        self.assertRow(out, "ok", "tar keys", re.escape("none of the 2 keys of ota-keys in its 10 archives"))

    def test_a_pem_key_in_the_image_or_its_initramfs_fails(self):
        self.fake.rootfs_files["etc/ssl/private/leak.pem"] = private("EC ")
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "image keys", re.escape("'s /etc/ssl/private/leak.pem"))
        self.setUp()
        self.fake.initramfs_files["etc/leak.pem"] = private()
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "image keys", re.escape("phone-initramfs-qemuarm64.cpio.gz's etc/leak.pem"))

    def test_a_program_or_library_fails_only_with_the_builds_own_key(self):
        # libgnutls carries its self-tests' keys.
        elf = b"\x7fELF\x02\x01\x01" + bytes(9)
        self.fake.rootfs_files["usr/lib/libgnutls.so.30"] = elf + private("EC ") + private()
        self.fake.initramfs_files["usr/lib/libgnutls.so.30"] = elf + private("RSA ")
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)
        self.assertRow(out, "ok", "image keys", r"outside their [1-9]\d* ELF files, none of the 2 keys of ota-keys in any")
        with open(os.path.join(self.fake.keys, "avb.key.pem"), "rb") as f:
            leak = os.path.join(self.tmp, "libleak.so")
            write(leak, elf + f.read())
        ext4 = os.path.join(self.fake.images, f"phone-image-{self.fake.machine}.rootfs.ext4")
        subprocess.run([productcheck.tool("debugfs"), "-w", "-f", "-", ext4], input=f"cd /usr/lib\nwrite {leak} libleak.so\n",
                       text=True, check=True, capture_output=True)
        rc, out = run(self.fake.ident, self.fake.work)
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "image keys", re.escape("'s /usr/lib/libleak.so (the key of avb.key.pem)"))

    def test_the_public_half_of_the_builds_key_passes(self):
        rsa, _ = rsa_key()
        # The modulus, wrapped as in the key: what a certificate of it shows.
        self.fake.rootfs_files["etc/phone/update-ca.pem"] = pem_of("PUBLIC KEY", rsa[:270])
        self.fake.initramfs_files["etc/phone/update-ca.pem"] = pem_of("PUBLIC KEY", rsa[:270])
        self.fake.build()
        write(os.path.join(self.fake.keys, "ca.key.pem"), pem_of("RSA PRIVATE KEY", rsa))
        rc, out = run(self.fake.ident, self.fake.work)
        self.assertEqual(rc, 0, out)
        self.assertRow(out, "ok", "image keys", "none of the 3 keys of ota-keys in any")

    def test_the_emulators_compressed_image_is_read(self):
        if not shutil.which("zstd"):
            self.skipTest("no zstd")
        self.fake.rootfs_files["etc/ssl/private/leak.pem"] = private()
        self.fake.build()
        ext4 = os.path.join(self.fake.images, f"phone-image-{self.fake.machine}.rootfs.ext4")
        dated = f"phone-image-{self.fake.machine}.rootfs-{STAMP}.ext4.zst"
        subprocess.run(["zstd", "-q", "--rm", ext4, "-o", os.path.join(self.fake.images, dated)],
                       check=True, capture_output=True)
        os.symlink(dated, ext4 + ".zst")
        rc, out = run(self.fake.ident, self.fake.work)
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "image keys", re.escape("rootfs.ext4.zst's /etc/ssl/private/leak.pem"))
        self.assertEqual(os.listdir(os.path.join(self.fake.work, "build")), ["tmp"])

    def test_an_unreadable_file_of_the_image_is_read_all_the_same(self):
        self.fake.rootfs_files["etc/shadow-key"] = private()
        self.fake.build()
        ext4 = os.path.join(self.fake.images, f"phone-image-{self.fake.machine}.rootfs.ext4")
        subprocess.run([productcheck.tool("debugfs"), "-w", "-R", "sif /etc/shadow-key mode 0100000", ext4],
                       check=True, capture_output=True)
        rc, out = run(self.fake.ident, self.fake.work)
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "image keys", re.escape("/etc/shadow-key"))

    def test_kernel_devsrc_in_the_image_fails(self):
        self.fake.rootfs.append(("kernel-devsrc", "kernel-devsrc", "GPL-2.0-only", None))
        self.fake.recipes["kernel-devsrc"] = ("1.0", "GPL-2.0-only", None)
        self.fake.sources["kernel-devsrc"] = source("kernel-devsrc", "1.0", "GPL-2.0-only", {}, [])
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "image keys", re.escape("kernel-devsrc (the kernel's build tree) in "))

    def test_the_image_lists_every_package_with_the_apache_notices(self):
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)
        self.assertRow(out, "ok", "notices", re.escape(
            "/usr/share/phone/licenses.zip of build/tmp/deploy/images/qemuarm64/phone-image-qemuarm64.rootfs.ext4 (")
            + r"[0-9.]+ (bytes|KiB), 8 texts\) " + re.escape(
            "lists all 9 packages of the images, with the NOTICE files of 1 Apache-2.0 recipe(s) (openssl); "
            "1 by their licence's name alone (firmware-foo)") + "$")

    # A build before phone-licenses.bbclass (picotts' NOTICE, which its
    # LIC_FILES_CHKSUM names, was on no image): no file in the image and no
    # index beside the texts.
    def test_an_image_without_the_file_fails_naming_the_notices(self):
        self.fake.meta = self.fake.phone_licenses = False
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "notices", re.escape(
            "phone-image-qemuarm64.rootfs.ext4 has no /usr/share/phone/licenses.zip: neither the NOTICE files of openssl "
            "(Apache-2.0) nor any licence is on the phone; no phone-licenses.json in the licence directories of openssl "
            "(phone-licenses.bbclass): their sources were not looked through for NOTICE files") + "$")
        self.assertIn(f"sourcepkg: {QEMU} fails 1 of 7 checks", out)
        os.remove(os.path.join(self.fake.licenses, TUNE, "openssl", "NOTICE"))
        rc, out = self.check()
        self.assertRow(out, "FAIL", "notices", re.escape("has no /usr/share/phone/licenses.zip: no licence is on the phone;"))

    # A NOTICE of the source the class copied (or another one where the
    # file has an older one) must be in the file too.
    def test_a_notice_not_in_the_file_fails(self):
        def drop(index, texts):
            for e in index:
                e["files"] = [f for f in e["files"] if not f["notice"]]
        self.fake.edit_licences = drop
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "notices", re.escape("openssl's NOTICE file(s) not in it: NOTICE for libssl3") + "$")
        write(os.path.join(self.fake.licenses, TUNE, "openssl", "notice_crypto_NOTICE.txt"), "a part's\n")
        rc, out = self.check()
        self.assertRow(out, "FAIL", "notices", re.escape(
            "not in it: NOTICE for libssl3, notice_crypto_NOTICE.txt for libssl3") + "$")

    def test_a_package_not_listed_or_an_apache_one_withheld_fails(self):
        def edit(index, texts):
            index[:] = [e for e in index if e["name"] != "cryptsetup"]
            for e in index:
                if e["name"] == "libssl3":
                    e["withheld"], e["files"] = True, []
        self.fake.edit_licences = edit
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "notices", re.escape(
            "1 package(s) of the images not in its index: cryptsetup; "
            "openssl's NOTICE file(s) not in it: NOTICE for libssl3 (its texts withheld)") + "$")

    def test_an_empty_index_fails(self):
        self.fake.edit_licences = lambda index, texts: index.clear()
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "notices", re.escape(
            "9 package(s) of the images not in its index: busybox, busybox-syslog, cryptsetup, firmware-foo, "
            "glibc-binary-localedata-en-us, kernel-module-foo, libc6, libgcc1, libssl3; no Apache-2.0 package of openssl in its index") + "$")

    # A tune's architecture has hyphens in deploy/licenses (QCM6490's
    # cortexa76-cortexa55) and underscores in the image's package listing,
    # as RPM names it: its recipes' texts and NOTICE files are found.
    def test_a_tune_with_hyphens(self):
        tune = "cortexa76-cortexa55"
        self.fake.recipes = {pn: (v, lic, tune if a == TUNE else a) for pn, (v, lic, a) in self.fake.recipes.items()}
        for name in ("rootfs", "initramfs"):
            setattr(self.fake, name, [(p, r, lic, tune.replace("-", "_") if a == TUNE else a)
                                      for p, r, lic, a in getattr(self.fake, name)])
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)
        self.assertRow(out, "ok", "release", re.escape("the licence texts of all 9 recipes"))
        self.assertRow(out, "ok", "notices", re.escape("with the NOTICE files of 1 Apache-2.0 recipe(s) (openssl)"))

    def test_a_recipe_without_the_classs_index_fails(self):
        self.fake.meta = False
        rc, out = self.collect()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "notices", re.escape(": no phone-licenses.json in the licence directories of openssl"))

    def test_a_recipe_without_licence_texts_fails(self):
        self.fake.build()
        shutil.rmtree(os.path.join(self.fake.licenses, TUNE, "openssl"))
        rc, out = run(self.fake.ident, self.fake.work)
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "release", re.escape("no licence texts in licenses.tar.gz of openssl"))

    def test_a_config_other_than_the_kernels_or_a_missing_file_fails(self):
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)
        write(os.path.join(self.fake.release, "config-qemuarm64.txt"), "CONFIG_ARM64=y\n")
        os.remove(os.path.join(self.fake.release, "licenses.tar.gz"))
        rc, out = self.check()
        self.assertEqual(rc, 1, out)
        self.assertRow(out, "FAIL", "release", re.escape("no licenses.tar.gz; config-qemuarm64.txt is not "))

    def test_collecting_again_leaves_nothing_of_the_last_time(self):
        rc, out = self.collect("--version", "0.6")
        self.assertEqual(rc, 0, out)
        rc, out = run("--version", "0.7", self.fake.ident, self.fake.work)
        self.assertEqual(rc, 0, out)
        self.assertNotIn("kario-0.6-qemuarm64-sources.tar", os.listdir(self.fake.release))

    def test_a_board_without_an_initramfs(self):
        self.fake = Fake(self.tmp, PHONE)
        self.fake.initramfs = None
        del self.fake.sources["cryptsetup"]
        rc, out = self.collect()
        self.assertEqual(rc, 0, out)
        self.assertEqual(sorted(os.listdir(self.fake.release)), sorted([
            "license.manifest", "licenses.tar.gz", "kario-oneplus-fajita-sources.tar", "config-oneplus-fajita.txt"]))

    def test_no_build_is_refused(self):
        rc, out = run(QEMU, os.path.join(self.tmp, "none"))
        self.assertEqual(rc, 1)
        self.assertIn("no build/tmp/deploy/images/qemuarm64/phone-image-qemuarm64.rootfs.manifest", out)


class PartsTest(unittest.TestCase):
    def test_a_pem_private_key_is_its_begin_line_base64_and_end_line(self):
        for kind in ("PRIVATE KEY", "RSA PRIVATE KEY", "EC PRIVATE KEY", "ENCRYPTED PRIVATE KEY",
                     "OPENSSH PRIVATE KEY", "DSA PRIVATE KEY"):
            with self.subTest(kind=kind):
                self.assertTrue(sourcepkg.PEM_KEY.search(b"x\n" + pem(kind)))
                self.assertTrue(sourcepkg.PEM_KEY.search(pem(kind).replace(b"\n", b"\r\n")))
        legacy = pem("RSA PRIVATE KEY").replace(b"-----\n", b"-----\nProc-Type: 4,ENCRYPTED\nDEK-Info: AES-128-CBC,00\n\n", 1)
        self.assertTrue(sourcepkg.PEM_KEY.search(legacy))
        pgp = pem("PGP PRIVATE KEY BLOCK").replace(b"-----\n", b"-----\nVersion: x\n\n", 1)
        self.assertTrue(sourcepkg.PEM_KEY.search(pgp))
        for text in (pem("PUBLIC KEY"), pem("CERTIFICATE"), b"-----BEGIN " + b"PRIVATE KEY-----\n-----END " +
                     b"PRIVATE KEY-----\n", b"-----BEGIN " + b"PRIVATE KEY-----\n...\n-----END " + b"PRIVATE KEY-----",
                     pem("RSA PRIVATE KEY").replace(b"END RSA", b"END EC")):
            with self.subTest(text=text[:40]):
                self.assertFalse(sourcepkg.PEM_KEY.search(text))

    def test_the_piece_of_a_key_looked_for_is_off_its_secret(self):
        rsa, d = rsa_key()
        scalar, seed = os.urandom(32), os.urandom(32)
        ec = der(0x30, der(0x02, b"\x01") + der(0x04, scalar) + der(0xA0, der(0x06, bytes(8))) +
                 der(0xA1, der(0x03, b"\x00\x04" + os.urandom(64))))
        ed25519 = der(0x30, der(0x02, b"\x00") + der(0x30, der(0x06, b"\x2b\x65\x70")) + der(0x04, der(0x04, seed)))
        pkcs8 = der(0x30, der(0x02, b"\x00") + der(0x30, der(0x06, bytes(9)) + der(0x05, b"")) + der(0x04, rsa))
        cases = {"rsa.pem": ("RSA ", rsa, d), "ec.pem": ("EC ", ec, scalar), "ed25519.pem": ("", ed25519, seed),
                 "pkcs8.pem": ("", pkcs8, d)}
        with tempfile.TemporaryDirectory() as keys:
            for name, (kind, data, _) in cases.items():
                write(os.path.join(keys, name), pem_of(kind + "PRIVATE KEY", data))
            got = dict(sourcepkg.own_keys(keys))
        self.assertEqual(sorted(got), sorted(cases))
        for name, (_, data, inside) in cases.items():
            with self.subTest(key=name):
                piece = got[name]
                self.assertGreaterEqual(len(piece), 24)
                at = base64.b64encode(data).index(piece)
                start = data.index(inside)
                self.assertEqual(at % 4, 0)
                self.assertTrue(start <= at // 4 * 3 and (at + len(piece)) // 4 * 3 <= start + len(inside))

    def test_a_key_across_two_chunks_is_found(self):
        key = private()
        data = b"x" * (sourcepkg.CHUNK - 100) + key + b"y" * 100
        self.assertEqual(sourcepkg.scan(io.BytesIO(data), []), "a PEM private key")

    def test_the_cpio_reader_takes_archives_one_after_another(self):
        data = cpio({"a": b"1", "d": None}) + b"\0" * 8 + cpio({"bb/c": b"22"})
        self.assertEqual(list(sourcepkg.cpio_files(data)), [("a", b"1"), ("bb/c", b"22")])

    def test_licence_names(self):
        self.assertTrue(sourcepkg.copyleft("MPL-1.1 | LGPL-2.1-only"))
        self.assertTrue(sourcepkg.copyleft("(GPL-2.0-or-later) & Unicode-DFS-2016"))
        self.assertFalse(sourcepkg.copyleft("Apache-2.0 & AGPL-3.0-only"))
        self.assertTrue(sourcepkg.closed("GPL-2.0-only & CLOSED"))
        self.assertFalse(sourcepkg.closed("Firmware-qcom & WHENCE"))
        self.assertEqual(sourcepkg.source_recipe("glibc-locale"), "glibc")
        self.assertEqual(sourcepkg.source_recipe("gcc-runtime"), "gcc-source")
        self.assertEqual(sourcepkg.source_recipe("busybox"), "busybox")


def read(*path):
    with open(os.path.join(*path)) as f:
        return f.read()


def class_functions(*names):
    """The functions of phone-sources.bbclass, run here."""
    text = read(sku.LAYER, "classes-global", "phone-sources.bbclass")
    scope = {"os": os}
    for name in names:
        exec(re.search(rf"(?ms)^def {name}\(.*?(?=^\S)", text)[0], scope)
    return scope


def with_includes(path):
    """A kas file of yocto/kas and the files it includes, theirs too."""
    out = [path]
    for inc in re.findall(r"(?m)^    - (yocto/kas/[\w.-]+\.yml)$", read(path)):
        out += with_includes(os.path.join(sku.FW, inc))
    return out


def kas_layers(paths):
    """The names in the archives of the layers kas files name: a layer's
    directory's, a repository's named without layers (its checkout is the
    layer, under its name); bitbake's, disabled, left out."""
    repos = {}
    for path in paths:
        block = re.search(r"(?m)^repos:\n((?:[ #].*\n|\n)*)", read(path))
        for name, body in re.findall(r"(?m)^  ([\w.-]+):\n((?:    .*\n|\n)*)", block[1] if block else ""):
            layers = re.search(r"(?m)^    layers:\n((?:      .*\n?)*)", body)
            if layers:
                repos[name] = (repos.get(name) or []) + [
                    layer for layer, value in re.findall(r"(?m)^      ([\w./-]+):(.*)$", layers[1]) if value.strip() != "disabled"]
            else:
                repos.setdefault(name, None)
    return sorted({os.path.basename(layer) for name, layers in repos.items()
                   for layer in ([name] if layers is None else layers)})


class WiringTest(unittest.TestCase):
    # The licence filter here and the archiver's are the same rule.
    def test_the_overlay_archives_the_gpl_and_lgpl_target_recipes_as_fetched(self):
        section = re.search(r"(?m)^  zzzz-product: \|\n((?:    .*\n?)+)", read(sku.KAS_DIR, "product.yml"))[1]
        lines = [line.strip() for line in section.splitlines()]
        for line in ('INHERIT += "archiver phone-sources"', 'ARCHIVER_MODE[src] = "original"',
                     'ARCHIVER_MODE[recipe] = "1"', 'COPYLEFT_LICENSE_INCLUDE = "GPL* LGPL*"',
                     'COPYLEFT_LICENSE_EXCLUDE = "CLOSED Proprietary"', 'COPYLEFT_RECIPE_TYPES = "target"'):
            self.assertIn(line, lines)
        include = re.search(r'COPYLEFT_LICENSE_INCLUDE = "([^"]*)"', section)[1].split()
        self.assertEqual(tuple(p.rstrip("*") for p in include), sourcepkg.COPYLEFT)
        exclude = re.search(r'COPYLEFT_LICENSE_EXCLUDE = "([^"]*)"', section)[1].split()
        self.assertEqual(tuple(exclude), sourcepkg.CLOSED)
        by_name = re.search(r'COPYLEFT_PN_EXCLUDE = "([^"]*)"', section)[1].split()
        self.assertEqual(tuple(by_name), sourcepkg.PN_EXCLUDE)

    def test_the_class_writes_the_index_the_check_reads(self):
        text = read(sku.LAYER, "classes-global", "phone-sources.bbclass")
        self.assertRegex(text, rf'(?m)^PHONE_SOURCES_INDEX = "{re.escape(sourcepkg.SOURCES)}"$')
        self.assertRegex(text, r"(?m)^do_ar_original\[postfuncs\] \+= \"phone_sources_fill\"$")
        self.assertRegex(text, r"(?m)^do_ar_original\[cleandirs\] = ")
        # do_ar_original empties the directory the recipe's archive goes to.
        self.assertRegex(text, r"(?m)^addtask do_ar_recipe after do_ar_original$")
        self.assertRegex(text, r"(?m)^python do_ar_recipe \(\) \{$")
        self.assertIn(f"info['{sourcepkg.RECIPE_ARCHIVE}'] = archive", text)
        self.assertIn(f"info['{sourcepkg.RECIPE_LAYERS}'] = sorted(", text)
        self.assertRegex(text, rf'(?m)^PHONE_SOURCES_LEFT = "{re.escape(sourcepkg.LEFT)}"$')

    def test_the_class_packs_every_recipe_include_and_class_of_a_layer_but_its_configuration(self):
        scope = class_functions("phone_sources_layer_names", "phone_sources_recipe_files")

        def files(included, layers, public=("meta", "meta-phone", "openembedded-core/meta", "poky/meta")):
            taken, left = scope["phone_sources_recipe_files"](included, scope["phone_sources_layer_names"](layers), set(public))
            self.assertEqual(left, [])
            return taken

        with tempfile.TemporaryDirectory() as tmp:
            root = os.path.realpath(tmp)
            oe, phone, poky = (os.path.join(root, p) for p in ("layers/openembedded-core/meta", "repo/yocto/meta-phone",
                                                                 "layers/poky/meta"))
            taken = {f"{oe}/recipes-core/busybox/busybox_1.37.0.bb": "meta/recipes-core/busybox/busybox_1.37.0.bb",
                     f"{oe}/recipes-core/busybox/busybox.inc": "meta/recipes-core/busybox/busybox.inc",
                     f"{oe}/classes-global/base.bbclass": "meta/classes-global/base.bbclass",
                     f"{oe}/classes-recipe/autotools.bbclass": "meta/classes-recipe/autotools.bbclass",
                     f"{phone}/recipes-core/busybox/busybox_%.bbappend": "meta-phone/recipes-core/busybox/busybox_%.bbappend",
                     f"{phone}/classes-global/phone-sources.bbclass": "meta-phone/classes-global/phone-sources.bbclass"}
            left = [f"{oe}/conf/bitbake.conf", f"{oe}/conf/distro/include/no-gplv3.inc", f"{phone}/conf/layer.conf",
                    f"{root}/build/conf/local.conf", f"{root}/build/conf/hostlocal.inc", f"{oe}/lib/oe/path.py"]
            for path in list(taken) + left:
                write(path, "x\n")
            # Where bitbake looked for a class first, through a link.
            os.symlink(phone, os.path.join(root, "meta-phone"))
            included = left + [f"{phone}/classes/autotools.bbclass", f"{root}/meta-phone/classes-global/phone-sources.bbclass"] + \
                [p for p in taken if not p.endswith("phone-sources.bbclass")]
            got = files(included, [oe, phone + "/"])
            self.assertEqual(got, sorted(taken.items(), key=lambda item: item[1]))
            write(f"{poky}/classes-recipe/kernel.bbclass", "x\n")
            got = files(included + [f"{poky}/classes-recipe/kernel.bbclass"], [oe, phone, poky])
            self.assertEqual([name for _, name in got], sorted(
                [name.replace("meta/", "openembedded-core/meta/", 1) if name.startswith("meta/") else name
                 for name in taken.values()] + ["poky/meta/classes-recipe/kernel.bbclass"]))

    def test_the_class_leaves_out_and_names_the_files_of_a_layer_not_public(self):
        scope = class_functions("phone_sources_layer_names", "phone_sources_recipe_files")
        with tempfile.TemporaryDirectory() as tmp:
            root = os.path.realpath(tmp)
            oe, phone, acme, poky = (os.path.join(root, p) for p in (
                "layers/openembedded-core/meta", "repo/yocto/meta-phone", "acme-private/meta-acme",
                "layers/poky/meta"))
            kept = {f"{oe}/recipes-core/busybox/busybox_1.37.0.bb": "meta/recipes-core/busybox/busybox_1.37.0.bb",
                    f"{oe}/classes-global/base.bbclass": "meta/classes-global/base.bbclass",
                    f"{phone}/recipes-core/busybox/busybox_%.bbappend": "meta-phone/recipes-core/busybox/busybox_%.bbappend"}
            private = {f"{acme}/recipes-core/busybox/busybox_%.bbappend":
                       "meta-acme/recipes-core/busybox/busybox_%.bbappend",
                       f"{acme}/recipes-core/busybox/acme-busybox.inc": "meta-acme/recipes-core/busybox/acme-busybox.inc",
                       f"{acme}/classes-global/acme-flags.bbclass": "meta-acme/classes-global/acme-flags.bbclass"}
            included = list(kept) + list(private) + [f"{acme}/conf/layer.conf", f"{acme}/conf/machine/include/acme.inc"]
            for path in included:
                write(path, "x\n")
            names = scope["phone_sources_layer_names"]([oe, phone, acme])
            self.assertEqual(sorted(names.values()), ["meta", "meta-acme", "meta-phone"])
            taken, left = scope["phone_sources_recipe_files"](included, names, set(sourcepkg.LAYERS))
            self.assertEqual(taken, sorted(kept.items(), key=lambda item: item[1]))
            self.assertEqual(left, sorted(private.items(), key=lambda item: item[1]))
            # Made public by the product's kas file.
            taken, left = scope["phone_sources_recipe_files"](included, names, set(sourcepkg.LAYERS) | {"meta-acme"})
            self.assertEqual(taken, sorted({**kept, **private}.items(), key=lambda item: item[1]))
            self.assertEqual(left, [])
            # Two layers named meta are under their parents' names, which
            # the list names neither of.
            write(f"{poky}/classes-recipe/kernel.bbclass", "x\n")
            names = scope["phone_sources_layer_names"]([oe, phone, poky])
            taken, left = scope["phone_sources_recipe_files"](list(kept) + [f"{poky}/classes-recipe/kernel.bbclass"],
                                                              names, set(sourcepkg.LAYERS))
            self.assertEqual([name for _, name in taken], ["meta-phone/recipes-core/busybox/busybox_%.bbappend"])
            self.assertEqual([name for _, name in left], ["openembedded-core/meta/classes-global/base.bbclass",
                                                          "openembedded-core/meta/recipes-core/busybox/busybox_1.37.0.bb",
                                                          "poky/meta/classes-recipe/kernel.bbclass"])

    # A product's private layer is on no list of kario's: the public layers
    # are those of kario's own kas files, the 6T's and the emulator's
    # products' among them.
    def test_the_public_layers_are_those_of_kario_s_kas_files(self):
        text = read(sku.LAYER, "classes-global", "phone-sources.bbclass")
        default = re.search(r'(?ms)^PHONE_SOURCES_LAYERS \?= "(.*?)"$', text)[1].replace("\\\n", " ").split()
        self.assertEqual(tuple(default), sourcepkg.LAYERS)
        kas = [os.path.join(sku.KAS_DIR, f) for f in sorted(os.listdir(sku.KAS_DIR)) if f.endswith(".yml")]
        self.assertEqual(kas_layers(kas), sorted(default))
        for ident, layers in ((PHONE, ["meta", "meta-kario-qcom", "meta-kario-sdm845", "meta-lts-mixins", "meta-oe",
                                       "meta-phone", "meta-poky", "meta-qcom", "meta-rauc", "meta-webkit"]),
                              (QEMU, ["meta", "meta-oe", "meta-phone", "meta-poky", "meta-rauc"])):
            with self.subTest(sku=ident):
                files = with_includes(sku.kas_file(productcheck.board_of(ident)))
                # The SKU's generated overlay (tools/sku.py).
                if sku.load("skus", ident).get("web"):
                    files.append(os.path.join(sku.KAS_DIR, "webview.yml"))
                self.assertEqual(kas_layers(files), layers)
                self.assertLessEqual(set(layers), set(default))

    def test_the_class_packs_again_a_tree_with_a_path_the_archiver_leaves_out(self):
        text = read(sku.LAYER, "classes-global", "phone-sources.bbclass")
        names = re.search(r'(?m)^PHONE_SOURCES_DROPPED = "([^"]*)"$', text)[1].split()
        self.assertEqual(sorted(names), [".pc", "patches", "temp"])
        scope = {}
        exec(re.search(r"(?ms)^def phone_sources_dropped\(.*?(?=^\S)", text)[0], scope)
        paths = ["patches/boot/boot.scc", "lib/ext2fs/tdb/patches/series", "temp/libcamera/0001-ipa.patch",
                 "src/.pc/applied-patches", "patches", "src/patches.c", "doc/template/a", "temp.c", "x/.pcx/y"]
        self.assertEqual(scope["phone_sources_dropped"](paths, names), paths[:5])


class MakefileTest(unittest.TestCase):
    """make product as make -n prints it: the build, productcheck, then the
    licence material."""

    def commands(self, target, *args):
        env = {k: v for k, v in os.environ.items() if k not in (
            "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES", "KASFILE", "KASEXTRA", "KAS_PRODUCT", "KARIO_BSP",
            "OTAKEYS", "SKU", "SKUYML", "SRC", "WORK", "VERSION")}
        r = subprocess.run(["make", "-n", "--no-print-directory", "-C", sku.FW, target, "KAS=kas-container", *args],
                           capture_output=True, text=True, env=env, timeout=300)
        self.assertEqual(r.returncode, 0, r.stderr)
        return r.stdout.splitlines()

    def test_make_product_collects_and_checks_the_licence_material_last(self):
        for extra, version in (((), ""), (("VERSION=0.7",), re.escape(" --version '0.7'"))):
            with self.subTest(version=version):
                lines = self.commands("product", f"SKU={PHONE}", "WORK=/w", "KASEXTRA=", *extra)
                check = [i for i, line in enumerate(lines) if "python3 tools/productcheck.py " in line]
                pkg = [i for i, line in enumerate(lines) if re.search(
                    rf"python3 tools/sourcepkg\.py{version} --keys /w/ota-keys {PHONE} /w$", line)]
                self.assertEqual(len(check), 1, lines)
                self.assertEqual(len(pkg), 1, lines)
                self.assertEqual(pkg[0], len(lines) - 1)
                self.assertGreater(pkg[0], check[0])

    def test_sku_check_runs_these_tests(self):
        self.assertRegex(read(sku.FW, "Makefile"), r"(?m)^\t.*python3 -m unittest .*tools/sourcepkg_test\.py")


if __name__ == "__main__":
    unittest.main()
