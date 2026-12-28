#!/usr/bin/env python3
"""The licence material of a user image (make product,
24-sku-framework.md §8.5): collected from what a SKU's build with
yocto/kas/product.yml left in its work directory, then checked.

    sourcepkg.py [--version V] [--keys DIR] SKU WORK
    sourcepkg.py --check [--tar TAR] [--keys DIR] SKU WORK

Into WORK/build/tmp/deploy/release/<machine>/, emptied first:
- license.manifest: Yocto's, of the image's packages; and
  initramfs-license.manifest, of the initramfs in the boot image;
- licenses.tar.gz: the licence texts deploy/licenses holds of each recipe
  of these or that the image deployed (image_license.manifest: the
  kernel, the bootloader), and the images' manifests;
- kario-<V>-<machine>-sources.tar (kario-<machine>-sources.tar without
  --version): what archiver.bbclass and phone-sources.bbclass left in
  deploy/sources of those recipes, the GPL* and LGPL* ones but those
  product.yml leaves out by name (PN_EXCLUDE): a directory of each (<PF>/)
  with the archive of its recipe (<PF>-recipe.tar.xz: the .bb, its
  .bbappends, its includes and classes of the public layers), index.tsv
  (recipe, version, licence, files, the recipe's archive) and README.txt;
- config-<machine>.txt: the kernel's .config.

Each check is printed with what it read. Refused, with every problem at
once:
- a file above missing, a recipe's licence texts, or a .config other than
  the kernel's; a text a licence wants with the binaries beside their
  recipe's own (AV1, QCOM: the AOM patent licence of an AV1
  implementation, LICENSE.qcom of Qualcomm's firmware) not in the
  recipe's licence directory, or not in licenses.tar.gz with its bytes;
- a package of the manifests (or a recipe of image_license.manifest) whose
  licence names a GPL or LGPL one, without its recipe's sources in the tar:
  the recipe's line in index.tsv (of the image's version), the files it
  lists, each of its SRC_URI entries archived (phone-sources.json), or its
  recipe left out by name; a file of the tar that index.tsv lists for no
  recipe;
- a recipe in the tar without the archive of its recipe, one without a
  .bb, one with a file of a layer its phone-sources.json does not name
  public (or naming none), or one with a .bb or .bbappend of a recipe of
  the images under a vendor's licence; the files of the other layers (a
  private layer's) the build left out of the archives are named, left
  out; a recipe of the images (its LICENSE, its packages') or of the tar
  under a GPL, LGPL, AGPL or MPL licence and a vendor's, which a human
  must decide: its sources are owed under the one, with the other's terms;
- a recipe in the tar under a vendor's licence: CLOSED, or with
  "proprietary" in its name in any case (Qualcomm-Proprietary), which
  the archiver leaves out by product.yml's COPYLEFT_LICENSE_EXCLUDE;
- a PEM private key (BEGIN line, base64, END line) in a file of the tar, or
  one of the build's own keys (--keys, default WORK/ota-keys) in an archive
  there (compressed, tar or zip): libraries name the words, and upstream
  sources carry test keys of their own;
- a PEM private key in a file of the image (the deployed ext4, or the
  emulator's ext4.zst, read with debugfs) or of the initramfs, or one of
  the build's own keys in a program or library (ELF) there, which may carry
  upstream's test keys (libgnutls its self-tests'); kernel-devsrc (the
  kernel's build tree) in the image;
- an image without /usr/share/phone/licenses.zip (phone-licenses.bbclass),
  or whose index there lacks a package of the image or its initramfs, or
  lacks a NOTICE file of an Apache-2.0 recipe of theirs (Apache 2.0
  §4(d)): one its phone-licenses.json in deploy/licenses names, or named
  NOTICE there (LIC_FILES_CHKSUM's, as picotts'), with the same bytes,
  for each Apache-2.0 package of that recipe; such a recipe whose licence
  directory has no phone-licenses.json, its source not looked through;
  a package under a vendor's licence with texts there (CLOSED, or with
  "proprietary" in its name in any case: Qualcomm-Proprietary), its
  recipe not letting them go (PHONE_LICENSE_TEXTS = "1", which its
  phone-licenses.json holds); a package whose line lacks such a text of
  its recipe (the AOM patent licence, LICENSE.qcom) with the same bytes,
  or withholds its texts; an index without a line of each recipe
  image_license.manifest names (the kernel and its device trees, the
  bootloader) naming each of its deployed files, with its licence's
  texts; or one whose lines of a Rust recipe (phone-paint, phone-gui)
  lack a crate's licence names or its licence file, of the crates the
  tree's Cargo.lock names that tools/cratelicenses.py lists as built for
  the recipe (one it does not list: its list is stale).

--check checks what is collected, or TAR in place of its sources tar.
"""
import argparse
import base64
import binascii
import bz2
import concurrent.futures
import fnmatch
import glob
import gzip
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
import threading
import zipfile
import zlib

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import cratelicenses  # noqa: E402
import productcheck  # noqa: E402
import sku  # noqa: E402

IMAGE, INITRAMFS = productcheck.IMAGE, "phone-initramfs"
MANIFEST, INITRAMFS_MANIFEST, LICENSES = "license.manifest", "initramfs-license.manifest", "licenses.tar.gz"
INDEX, README, SOURCES = "index.tsv", "README.txt", "phone-sources.json"
INDEX_HEAD = "recipe\tversion\tlicense\tfiles\tbuild"
VERSION = re.compile(r"[A-Za-z0-9][A-Za-z0-9._+~-]*")
# What COPYLEFT_LICENSE_INCLUDE and COPYLEFT_LICENSE_EXCLUDE (product.yml)
# match of a licence expression's names: the prefixes of the one, the
# patterns of the other (fnmatchcase, as oe.license matches them).
COPYLEFT, CLOSED = ("GPL", "LGPL"), ("CLOSED", "*[Pp][Rr][Oo][Pp][Rr][Ii][Ee][Tt][Aa][Rr][Yy]*")
# A vendor's licence, whose texts the phone does not carry unless its
# recipe says so (phone-licenses.py's rule), and whose recipe's sources
# the archiver leaves out (CLOSED): CLOSED, or this in its name in any
# case.
PROPRIETARY = "proprietary"
# The licences a program's sources are owed under (phone-sources.bbclass'
# PHONE_SOURCES_OWED): a recipe naming one and a vendor's is for a human
# to decide.
OWED = ("GPL", "LGPL", "AGPL", "MPL")
CLOSED_SAID = "a vendor's licence (CLOSED, or proprietary in its name)"
# product.yml's COPYLEFT_PN_EXCLUDE: recipes the archiver would take by
# their LICENSE, which names a GPL one, though no package of theirs an
# image installs is under it (linux-firmware: its whole tarball).
PN_EXCLUDE = ("linux-firmware",)
# The keys of phone-sources.json naming the archive of the recipe and the
# public layers of the build, whose files alone it holds
# (phone-sources.bbclass's do_ar_recipe).
RECIPE_ARCHIVE, RECIPE_LAYERS = "recipe_archive", "recipe_layers"
RECIPE_FILES = (".bb", ".bbappend", ".inc", ".bbclass")
# The class's PHONE_SOURCES_LAYERS but what a product's kas file adds.
LAYERS = ("meta", "meta-poky", "meta-oe", "meta-rauc", "meta-qcom", "meta-lts-mixins", "meta-arm", "meta-arm-toolchain",
          "meta-webkit", "meta-phone", "meta-phone-gkitest", "meta-phone-modtest", "meta-phone-webtest",
          "meta-kario-qcom", "meta-kario-sdm845", "meta-kario-qcm6490")
# Beside phone-sources.json in deploy/sources, never in the tar: the files
# of the other layers do_ar_recipe left out of the archive.
LEFT = "phone-sources-left.json"
# archiver.bbclass's include_package: the sources of gcc's runtime are
# gcc-source-<PV>'s, glibc-locale's are glibc's.
GCC_SOURCE = "gcc-source"
GCC_RUNTIME = {"gcc", "libgcc", "libgcc-initial", "gcc-runtime", "gcc-sanitizers", "libgfortran"}
DEVSRC = "kernel-devsrc"
# kas-container's mount of the work directory, which deploy/licenses' links
# name.
CONTAINER_WORK = "/work/"
# The image's file of its packages' licences (phone-licenses.bbclass), the
# class's index in a recipe's licence directory, and the names a NOTICE
# file goes by there: the class's copies, a source's name with
# do_populate_lic's .<n>. Its "texts" is the recipe's PHONE_LICENSE_TEXTS.
PHONE_LICENSES, PHONE_LICENSES_META = "/usr/share/phone/licenses.zip", "phone-licenses.json"
TEXTS_SHOWN = "1"
NOTICE = re.compile(r"(?i)notice_.+|notices?([.](txt|md|rst))?([.][0-9]+)?")
APACHE = "Apache-2.0"
# Texts a licence wants with the binaries beside their recipe's own
# (24-sku-framework.md §8.5), each a file of the recipe's licence
# directory that licenses.tar.gz and, with each package of the recipe in
# the images, the phone's index hold: the AOM patent licence (its
# 1.2.1(b)) with an AV1 implementation, the file that holds its title
# (dav1d's doc/PATENTS, which its PHONE_LICENSE_NOTICES names; libaom's
# PATENTS, which its LIC_FILES_CHKSUM does); Qualcomm's with a package
# under Firmware-qcom or Firmware-qcom-<x> (LICENSE.qcom's 1.2(iii):
# redistribution "must include the .txt file"), the licence's generic
# text (linux-firmware's NO_GENERIC_LICENSE).
AV1 = ("dav1d", "aom", "svt-av1", "rav1e")
AOM, AOM_TITLE = "the AOM patent licence", b"Alliance for Open Media Patent License 1.0"
QCOM = "Firmware-qcom"
# The Rust recipes and their crates (Cargo.lock) in the tree this file is
# in, and the licences of those crates tools/cratelicenses.py writes for
# the recipe.
TREE = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
CRATES = {"phone-paint": "paint", "phone-gui": "gui"}
CRATE_LICENSES = "yocto/meta-phone/recipes-phone/{pn}/{pn}-licenses.inc"
PEM_KEY = re.compile(
    rb"-----BEGIN ((?:[A-Z0-9]+ )*)PRIVATE KEY((?: BLOCK)?)-----\r?\n"
    rb"(?:[A-Za-z0-9-]+: [^\r\n]*\r?\n)*(?:\r?\n)?"
    rb"[A-Za-z0-9+/=]{40,76}\r?\n(?:[A-Za-z0-9+/=]{1,76}\r?\n)*"
    rb"-----END \1PRIVATE KEY\2-----")
WORDS = b"PRIVATE KEY"
ELF = b"\x7fELF"
# A key spans less than OVERLAP, which each chunk is searched with.
CHUNK, OVERLAP = 8 << 20, 64 << 10
EXTERNAL = {"zstd": ["zstd", "-dcq"], "lzip": ["lzip", "-dcq"], "lz4": ["lz4", "-dcq"]}
OK, FAIL = productcheck.OK, productcheck.FAIL
Fail = productcheck.Fail
read = productcheck.read


class Build:
    """Where a SKU's build in a work directory left what is collected."""

    def __init__(self, ident, work, keys=None):
        self.ident, self.work = ident, os.path.abspath(work)
        self.board = productcheck.board_of(ident)
        self.machine = self.board["machine"]
        # MACHINE_ARCH: the machine, - as _.
        self.arch = self.machine.replace("-", "_")
        tmp = os.path.join(self.work, "build", "tmp")
        deploy = os.path.join(tmp, "deploy")
        self.images = os.path.join(deploy, "images", self.machine)
        self.image = os.path.join(self.images, f"{IMAGE}-{self.machine}.rootfs")
        self.licenses = os.path.join(deploy, "licenses")
        self.sources = os.path.join(deploy, "sources")
        self.release = os.path.join(deploy, "release", self.machine)
        self.config = os.path.join(tmp, "work-shared", self.machine, "kernel-build-artifacts", ".config")
        self.config_name = f"config-{self.machine}.txt"
        self.keys = os.path.abspath(keys or os.path.join(self.work, "ota-keys"))
        self.scratch = os.path.join(self.work, "build")

    def shown(self, path):
        rel = os.path.relpath(path, self.work)
        return sku.shown(path) if rel.startswith("..") else rel

    def host_path(self, path):
        """A file of the work directory, through a link kas-container made."""
        if not os.path.islink(path):
            return path
        target = os.readlink(path)
        if target.startswith(CONTAINER_WORK):
            return os.path.join(self.work, target[len(CONTAINER_WORK):])
        return os.path.join(os.path.dirname(path), target)


def blocks(text):
    """The entries of one of Yocto's licence manifests: {key: value} each."""
    out, entry = [], {}
    for line in text.splitlines() + [""]:
        key, sep, value = line.partition(":")
        if sep and line.strip():
            entry[key.strip()] = value.strip()
        elif not line.strip() and entry:
            out.append(entry)
            entry = {}
    return out


def names(expr):
    return re.findall(r"[A-Za-z0-9][A-Za-z0-9.+_-]*", expr)


def copyleft(expr):
    return any(n.startswith(COPYLEFT) for n in names(expr))


def closed(expr):
    return any(fnmatch.fnmatchcase(n, p) for n in names(expr) for p in CLOSED)


def vendor(expr):
    return any(n == CLOSED[0] or PROPRIETARY in n.lower() for n in names(expr))


def mixed(expr):
    return closed(expr) and any(n.startswith(OWED) for n in names(expr))


def source_recipe(pn):
    """The recipe whose sources the archiver keeps for pn's."""
    if pn.startswith("glibc-locale"):
        return "glibc"
    return GCC_SOURCE if pn in GCC_RUNTIME else pn


def same_recipe(src, recipe):
    return recipe == src or src == GCC_SOURCE and recipe.startswith(GCC_SOURCE + "-")


class Image:
    """An image's manifests: its package listing in deploy/images and
    Yocto's licence manifests in deploy/licenses/<MACHINE_ARCH>/<IMAGE_NAME>/,
    the IMAGE_NAME the listing's link names (the dated one)."""

    def __init__(self, b, link, label):
        self.label = label
        self.listing = os.path.join(b.images, link + ".manifest")
        if not os.path.isfile(self.listing):
            raise Fail(f"no {b.shown(self.listing)}")
        name = os.path.basename(os.readlink(self.listing) if os.path.islink(self.listing) else self.listing)
        self.name = name.removesuffix(".manifest")
        self.dir = os.path.join(b.licenses, b.arch, self.name)
        self.packages = [line.split() for line in read(self.listing).splitlines() if line.strip()]
        self.manifest = os.path.join(self.dir, MANIFEST)
        self.entries = blocks(read(self.manifest))
        deployed = os.path.join(self.dir, "image_license.manifest")
        self.deployed = blocks(read(deployed)) if os.path.isfile(deployed) else []


def images_of(b):
    """The image's and, where the board has one, the initramfs's."""
    out = [Image(b, f"{IMAGE}-{b.machine}.rootfs", MANIFEST)]
    if os.path.lexists(os.path.join(b.images, f"{INITRAMFS}-{b.machine}.manifest")):
        out.append(Image(b, f"{INITRAMFS}-{b.machine}", INITRAMFS_MANIFEST))
    return out


def recipes(images):
    """{recipe: [(package, licence)]} of the images' licence manifests, a
    file an image deployed standing for a package."""
    out = {}
    for image in images:
        for e in image.entries:
            if e.get("RECIPE NAME"):
                out.setdefault(e["RECIPE NAME"], []).append((e.get("PACKAGE NAME", "?"), e.get("LICENSE", "")))
        for e in image.deployed:
            if e.get("RECIPE NAME"):
                out.setdefault(e["RECIPE NAME"], []).append((e.get("FILES") or "deployed", e.get("LICENSE", "")))
    return out


def licence_dirs(b, images, wanted):
    """{recipe: its directory of deploy/licenses}, of the architectures of
    the images' packages (all: allarch) and the machine's; the newest where
    several have it."""
    archs = {b.arch, "allarch"}
    for image in images:
        archs |= {"allarch" if p[1] == "all" else p[1] for p in image.packages if len(p) > 1}
    # The listing has RPM's names, a tune's hyphens made underscores
    # (cortexa76_cortexa55 of deploy/licenses/cortexa76-cortexa55).
    archs |= {a.replace("_", "-") for a in archs}
    out = {}
    for pn in wanted:
        dirs = [os.path.join(b.licenses, a, pn) for a in sorted(archs)]
        dirs = [d for d in dirs if os.path.isfile(os.path.join(d, "recipeinfo"))]
        if dirs:
            out[pn] = max(dirs, key=lambda d: os.path.getmtime(os.path.join(d, "recipeinfo")))
    return out


def recipeinfo(d):
    if not d:
        return {}
    pairs = (line.partition(": ") for line in read(os.path.join(d, "recipeinfo")).splitlines())
    return {k: v.strip() for k, sep, v in pairs if sep}


def archived(b):
    """{recipe: [(phone-sources.json, its directory)]} of deploy/sources."""
    out = {}
    for path in sorted(glob.glob(os.path.join(b.sources, "*", "*", SOURCES))):
        try:
            with open(path) as f:
                info = json.load(f)
        except (OSError, ValueError) as e:
            raise Fail(f"cannot read {b.shown(path)}: {e}")
        out.setdefault(info.get("recipe", ""), []).append((info, os.path.dirname(path)))
    return out


def selected(b, wanted, lic_dirs):
    """{source recipe: (phone-sources.json, its directory)} of the wanted
    recipes deploy/sources holds but those left out by name (a build before
    PN_EXCLUDE left them): of the version deploy/licenses names, the newest
    where several are."""
    have = archived(b)
    out = {}
    for pn in sorted(wanted):
        src = source_recipe(pn)
        if src in out or src in PN_EXCLUDE:
            continue
        found = [c for recipe, cs in have.items() if same_recipe(src, recipe) for c in cs]
        if not found:
            continue
        info = recipeinfo(lic_dirs.get(pn))
        same = [c for c in found if c[0].get("version") == info.get("PV")
                and (src != pn or c[0].get("revision") == info.get("PR"))]
        out[src] = max(same or found, key=lambda c: os.path.getmtime(os.path.join(c[1], SOURCES)))
    return out


def tarinfo(name, size, mtime, directory=False):
    info = tarfile.TarInfo(name)
    info.mtime = mtime
    if directory:
        info.type, info.mode = tarfile.DIRTYPE, 0o755
    else:
        info.size, info.mode = size, 0o644
    return info


def add_file(tar, name, path, mtime):
    with open(path, "rb") as f:
        tar.addfile(tarinfo(name, os.fstat(f.fileno()).st_size, mtime), f)


def add_text(tar, name, text, mtime):
    data = text.encode()
    tar.addfile(tarinfo(name, len(data), mtime), io.BytesIO(data))


def write_licences(b, path, images, lic_dirs, mtime):
    with open(path, "wb") as raw, gzip.GzipFile(fileobj=raw, mode="wb", mtime=mtime) as gz, \
            tarfile.open(fileobj=gz, mode="w", format=tarfile.GNU_FORMAT) as tar:
        tar.addfile(tarinfo("licenses", 0, mtime, True))
        for image in images:
            top = f"licenses/{INITRAMFS if image.label == INITRAMFS_MANIFEST else IMAGE}"
            tar.addfile(tarinfo(top, 0, mtime, True))
            for name in sorted(os.listdir(image.dir)):
                if os.path.isfile(os.path.join(image.dir, name)):
                    add_file(tar, f"{top}/{name}", os.path.join(image.dir, name), mtime)
        for pn, d in sorted(lic_dirs.items()):
            tar.addfile(tarinfo(f"licenses/{pn}", 0, mtime, True))
            for name in sorted(os.listdir(d)):
                src = b.host_path(os.path.join(d, name))
                if os.path.isfile(src):
                    add_file(tar, f"licenses/{pn}/{name}", src, mtime)


def readme(b, title, left):
    try:
        kas = os.path.relpath(sku.kas_file(b.board), sku.FW)
    except (sku.Bad, OSError):
        kas = "its kas file"
    left = (f"\nNot here: {', '.join(left)}, whose recipe's licence names a GPL one,\n"
            f"though none of its files the image installs is under it.\n") if left else ""
    return f"""The sources of the GPL and LGPL software of {title}

One directory per Yocto recipe of the image, of the initramfs in its boot
image, or of what the phone boots from beside them (the kernel, the
bootloader): <recipe>-<version>-<revision>/, holding what the
recipe fetched, as published (a tarball; a git checkout packed as
<directory>-<name>.tar.xz, whose commit phone-sources.json names), the
patches and configuration fragments of the build, and how it is built:
<recipe>-<version>-<revision>-recipe.tar.xz, the recipe (.bb), its
.bbappends and every include (.inc) and class (.bbclass) bitbake read for
it in a public layer, each under the directory name of its layer (the
layers: recipe_layers in its phone-sources.json). The file "series" lists
the patches in the order they are applied, each with its -p level.

index.tsv: a line per recipe: the recipe, its version, its licence (Yocto's
expression: & both, | either), its files here, the archive of its recipe.
{left}
The kernel's configuration is {b.config_name} beside this archive: the
defconfig and the fragments (*.cfg) in the kernel's directory here make it.
The licence texts are {LICENSES} beside it.

How it is built: Kario's repository at the release's tag holds Kario's own
code, its Yocto layer and {kas}, which pins the commit of every other layer.
"""


def write_sources(b, path, top, title, chosen, left, mtime):
    rows = []
    with tarfile.open(path, "w", format=tarfile.GNU_FORMAT) as tar:
        tar.addfile(tarinfo(top, 0, mtime, True))
        for src, (info, d) in sorted(chosen.items()):
            pf = os.path.basename(d)
            tar.addfile(tarinfo(f"{top}/{pf}", 0, mtime, True))
            files = [f for f in info.get("files", []) if os.path.isfile(os.path.join(d, f))]
            for name in files + [SOURCES]:
                add_file(tar, f"{top}/{pf}/{name}", os.path.join(d, name), mtime)
            build = info.get(RECIPE_ARCHIVE, "")
            rows.append("\t".join((info["recipe"], info.get("version", ""), info.get("license", ""),
                                   " ".join(f"{pf}/{f}" for f in info.get("files", []) if f != build),
                                   f"{pf}/{build}" if build else "")))
        add_text(tar, f"{top}/{INDEX}", "\n".join([INDEX_HEAD] + rows) + "\n", mtime)
        add_text(tar, f"{top}/{README}", readme(b, title, left), mtime)


def sources_name(b, version):
    return f"kario-{version}-{b.machine}-sources" if version else f"kario-{b.machine}-sources"


def collect(b, images, version):
    wanted = recipes(images)
    lic_dirs = licence_dirs(b, images, wanted)
    mtime = int(os.environ.get("SOURCE_DATE_EPOCH") or os.path.getmtime(images[0].manifest))
    shutil.rmtree(b.release, ignore_errors=True)
    os.makedirs(b.release)
    for image in images:
        shutil.copyfile(image.manifest, os.path.join(b.release, image.label))
    write_licences(b, os.path.join(b.release, LICENSES), images, lic_dirs, mtime)
    top = sources_name(b, version)
    title = f"Kario {version} for {b.machine}" if version else f"Kario for {b.machine}"
    left = sorted({source_recipe(pn) for pn in wanted} & set(PN_EXCLUDE))
    write_sources(b, os.path.join(b.release, top + ".tar"), top, title, selected(b, wanted, lic_dirs), left, mtime)
    if os.path.isfile(b.config):
        shutil.copyfile(b.config, os.path.join(b.release, b.config_name))


class Sources:
    """The sources tar as the check reads it: its files (by their path
    under its top directory), index.tsv's lines (build: the archive of the
    recipe, or "") and each recipe's phone-sources.json."""

    def __init__(self, path):
        self.path, self.name = path, os.path.basename(path)
        try:
            with tarfile.open(path, "r:") as t:
                members = t.getmembers()
                tops = {m.name.split("/", 1)[0] for m in members}
                if len(tops) != 1:
                    raise Fail(f"{self.name} has not one top directory but {len(tops)}")
                self.top = tops.pop()
                self.files = {m.name[len(self.top) + 1:]: m for m in members if m.isfile()}
                if INDEX not in self.files:
                    raise Fail(f"{self.name} has no {INDEX}")
                self.rows = []
                for line in t.extractfile(self.files[INDEX]).read().decode().splitlines():
                    if line and line != INDEX_HEAD:
                        recipe, version, licence, files, build = (line.split("\t") + [""] * 4)[:5]
                        self.rows.append({"recipe": recipe, "version": version, "license": licence,
                                          "files": files.split(), "build": build})
                self.infos = {}
                for rel, m in self.files.items():
                    if rel.count("/") == 1 and rel.endswith("/" + SOURCES):
                        info = json.load(t.extractfile(m))
                        self.infos[info.get("recipe", "")] = info
        except (OSError, tarfile.TarError, ValueError) as e:
            raise Fail(f"cannot read {path}: {e}")
        self.size = sum(m.size for m in self.files.values())


class Context:
    """What the checks read: the build, its images and the sources tar."""

    def __init__(self, b, images, tar):
        self.b, self.images, self.tar_path = b, images, tar
        self.wanted = recipes(images)
        self.lic_dirs = licence_dirs(b, images, self.wanted)
        self._tar = None

    def tar(self):
        if self._tar is None:
            if not self.tar_path or not os.path.isfile(self.tar_path):
                raise Fail(f"no sources tar ({self.b.shown(self.tar_path) if self.tar_path else 'none collected'})")
            self._tar = Sources(self.tar_path)
        return self._tar


def carried(c):
    """The texts a licence wants with the images' packages beside their
    recipes' own (AV1, QCOM): (recipe, what, its file in the recipe's
    licence directory or None, [package], how the recipe gives it) each."""
    wants = {}
    for image in c.images:
        for e in image.entries:
            pkg, pn = e.get("PACKAGE NAME"), e.get("RECIPE NAME")
            if not (pkg and pn):
                continue
            if pn in AV1:
                wants.setdefault((pn, ""), set()).add(pkg)
            for n in names(e.get("LICENSE", "")):
                if n == QCOM or n.startswith(QCOM + "-"):
                    wants.setdefault((pn, n), set()).add(pkg)
    out = []
    for (pn, lic), pkgs in sorted(wants.items()):
        d, name = c.lic_dirs.get(pn), None
        if not lic:
            for f in sorted(os.listdir(d)) if d else []:
                path = c.b.host_path(os.path.join(d, f))
                if f.startswith("generic_") or f in ("recipeinfo", PHONE_LICENSES_META) or not os.path.isfile(path):
                    continue
                with open(path, "rb") as fh:
                    if AOM_TITLE in fh.read(4096):
                        name = f
                        break
            out.append((pn, AOM, name, sorted(pkgs), "its recipe's PHONE_LICENSE_NOTICES or LIC_FILES_CHKSUM names it"))
            continue
        if d and os.path.isfile(c.b.host_path(os.path.join(d, "generic_" + lic))):
            name = "generic_" + lic
        out.append((pn, "LICENSE.qcom" if lic == QCOM else f"the text of {lic}", name, sorted(pkgs),
                    f"NO_GENERIC_LICENSE[{lic}] names it"))
    return out


def carried_bytes(c, pn, name):
    with open(c.b.host_path(os.path.join(c.lic_dirs[pn], name)), "rb") as f:
        return f.read()


def human(n):
    for unit in ("bytes", "KiB", "MiB", "GiB"):
        if n < 1024 or unit == "GiB":
            return f"{n:.0f} {unit}" if unit == "bytes" else f"{n:.1f} {unit}"
        n /= 1024


def check_release(c):
    b = c.b
    names = [i.label for i in c.images] + [LICENSES, b.config_name]
    said = [f"no {n}" for n in names if not os.path.isfile(os.path.join(b.release, n))]
    if not c.tar_path or not os.path.isfile(c.tar_path):
        said.append("no sources tar")
    licences = os.path.join(b.release, LICENSES)
    texts = carried(c)
    if os.path.isfile(licences):
        try:
            with tarfile.open(licences, "r:gz") as t:
                members = {m.name: m for m in t.getmembers() if m.isfile()}
                have = {n.split("/")[1] for n in members if n.count("/") == 2}
                unlike = [(pn, what, name) for pn, what, name, _, _ in texts if name and (
                    f"licenses/{pn}/{name}" not in members
                    or t.extractfile(members[f"licenses/{pn}/{name}"]).read() != carried_bytes(c, pn, name))]
        except (OSError, tarfile.TarError) as e:
            raise Fail(f"cannot read {b.shown(licences)}: {e}")
        lacking = sorted(set(c.wanted) - have)
        if lacking:
            said.append(f"no licence texts in {LICENSES} of {', '.join(lacking)}")
        said += [f"{LICENSES} lacks {what} of {pn} ({name})" for pn, what, name in unlike]
    said += [f"{pn}'s licence texts lack {what}, for {', '.join(pkgs)} ({how})"
             for pn, what, name, pkgs, how in texts if not name and pn in c.lic_dirs]
    config = os.path.join(b.release, b.config_name)
    if os.path.isfile(config):
        if not re.search(r"(?m)^CONFIG_\w+=", read(config)):
            said.append(f"{b.config_name} is no kernel configuration")
        elif os.path.isfile(b.config) and not productcheck.same(config, b.config):
            said.append(f"{b.config_name} is not {b.shown(b.config)}")
    if said:
        raise Fail(f"{b.shown(b.release)}: {'; '.join(said)}")
    return (f"{', '.join(n for n in names)} and {os.path.basename(c.tar_path)} in {b.shown(b.release)}, "
            f"the licence texts of all {len(c.wanted)} recipes"
            + (", with " + ", ".join(f"{what} of {pn}" for pn, what, _, _, _ in texts) if texts else ""))


def check_sources(c):
    t = c.tar()
    rows = {}
    for row in t.rows:
        rows.setdefault(row["recipe"], []).append(row)
    gpl = {pn: [u for u in uses if copyleft(u[1])] for pn, uses in c.wanted.items()}
    gpl = {pn: uses for pn, uses in gpl.items() if uses}
    missing, refused, said = [], [], []
    for pn in sorted(gpl):
        src = source_recipe(pn)
        found = [r for recipe, rs in rows.items() if same_recipe(src, recipe) for r in rs]
        if not found:
            packages = ", ".join(sorted({p for p, _ in gpl[pn]}))
            (refused if src in PN_EXCLUDE else missing).append(
                f"{pn} ({packages}: {'; '.join(sorted({lic for _, lic in gpl[pn]}))})")
            continue
        if len(found) > 1:
            said.append(f"{src} has {len(found)} lines in {INDEX}")
        row = found[0]
        want = recipeinfo(c.lic_dirs.get(pn)).get("PV")
        if src == pn and want and row["version"] != want:
            said.append(f"{pn}'s sources are of {row['version']}, the image's {pn} of {want}")
        absent = [f for f in row["files"] if f not in t.files]
        if absent:
            said.append(f"{src}: {', '.join(absent)} not in {t.name}")
        info = t.infos.get(row["recipe"])
        if info is None:
            said.append(f"{row['recipe']}: no {SOURCES}")
        else:
            lost = [s.get("uri", "?") for s in info.get("sources", []) if not s.get("file")]
            if lost:
                said.append(f"{row['recipe']}: {', '.join(lost)} archived in no file")
    listed = {f for r in t.rows for f in r["files"] + r["build"].split()}
    extra = sorted(f for f in t.files if f not in listed and f not in (INDEX, README) and not f.endswith("/" + SOURCES))
    if extra:
        said.append(f"{len(extra)} file(s) {INDEX} lists for no recipe: {', '.join(extra[:5])}" +
                    (", ..." if len(extra) > 5 else ""))
    if refused:
        said.insert(0, f"left out of {t.name} by name (product.yml's COPYLEFT_PN_EXCLUDE), though their packages name "
                       f"GPL or LGPL: {', '.join(refused)}")
    if missing:
        said.insert(0, f"no sources in {t.name} of {len(missing)} recipe(s) of GPL or LGPL packages: "
                       f"{', '.join(missing)}")
    if said:
        raise Fail("; ".join(said))
    left = []
    for src in PN_EXCLUDE:
        packages = {p for pn, uses in c.wanted.items() if source_recipe(pn) == src for p, _ in uses}
        what = f"{len(packages)} package(s) in the images, none under GPL or LGPL" if packages else "no package in the images"
        left.append(f"{src} ({what})")
    return (f"the {len(gpl)} recipes of GPL or LGPL packages in {', '.join(i.label for i in c.images)} each have their "
            f"sources in {t.name} ({len(t.rows)} recipes, {len(t.files)} files, {human(t.size)}), every SRC_URI "
            f"entry archived; left out by name: {', '.join(left)}")


def closed_recipes(c):
    return sorted(pn for pn, uses in c.wanted.items() if any(closed(lic) for _, lic in uses))


def mixed_recipes(c, t):
    """{recipe: licence} of the images' recipes (their LICENSE, with their
    packages') and the tar's under a copyleft licence and a vendor's."""
    out = {}
    for pn, uses in c.wanted.items():
        recipe = recipeinfo(c.lic_dirs.get(pn)).get("LICENSE", "")
        packages = sorted({lic for _, lic in uses if lic})
        if mixed(" & ".join([recipe] + packages if recipe else packages)):
            out[pn] = recipe or " & ".join(packages)
    out.update({r["recipe"]: r["license"] for r in t.rows if mixed(r["license"])})
    return out


def left_out(b, t):
    """{file of a layer not public: the recipes whose archives left it out}
    of the tar's recipes, as their directories of deploy/sources say
    (LEFT)."""
    out = {}
    for row in t.rows:
        if not row["build"]:
            continue
        found = glob.glob(os.path.join(b.sources, "*", row["build"].split("/")[0], LEFT))
        if not found:
            continue
        path = max(found, key=os.path.getmtime)
        try:
            with open(path) as f:
                left = json.load(f).get("left", [])
        except (OSError, ValueError) as e:
            raise Fail(f"cannot read {b.shown(path)}: {e}")
        for name in left:
            out.setdefault(name, []).append(row["recipe"])
    return out


def of_recipes(files, layer=False):
    """files ({file under its layer's name: recipes}) as the checks name
    them, each with its layer where asked."""
    out = []
    for name, pns in sorted(files.items()):
        read = ", ".join(sorted(pns)) if len(pns) <= 3 else f"{len(pns)} recipes"
        out.append(f"{name} (layer {name.split('/')[0]}; {read})" if layer else f"{name} ({read})")
    return ", ".join(out)


def check_recipes(c):
    t = c.tar()
    closed_pns = closed_recipes(c)
    of_closed = re.compile(rf"(?:{'|'.join(map(re.escape, closed_pns))})(?:_[^/]*)?\.(?:bb|bbappend)") if closed_pns else None
    lacking, unnamed, said, kinds = [], [], [], dict.fromkeys(RECIPE_FILES, 0)
    layers, added, private = set(), set(), {}
    for row in t.rows:
        build = row["build"]
        if not build:
            lacking.append(row["recipe"])
            continue
        m = t.files.get(build)
        if m is None:
            said.append(f"{build} not in {t.name}")
            continue
        try:
            with io.BufferedReader(Region(t.path, m.offset_data, m.size)) as raw, tarfile.open(fileobj=raw, mode="r:*") as a:
                names = [x.name for x in a.getmembers() if x.isfile()]
        except (OSError, EOFError, tarfile.TarError, lzma.LZMAError, zlib.error) as e:
            said.append(f"cannot read {build}: {e}")
            continue
        if not any(n.endswith(".bb") for n in names):
            said.append(f"{build} holds no recipe (.bb)")
        bad = [n for n in names if of_closed and of_closed.fullmatch(os.path.basename(n))]
        if bad:
            said.append(f"{build} holds the recipe of software under {CLOSED_SAID}: {', '.join(bad)}")
        public = t.infos.get(row["recipe"], {}).get(RECIPE_LAYERS)
        if public is None:
            unnamed.append(row["recipe"])
        else:
            added |= set(public) - set(LAYERS)
            for n in names:
                rel = n.partition("/")[2]
                layer = next((p for p in public if rel.startswith(p + "/")), None)
                if layer:
                    layers.add(layer)
                else:
                    private.setdefault(rel, []).append(row["recipe"])
        for n in names:
            kind = os.path.splitext(n)[1]
            if kind in kinds:
                kinds[kind] += 1
    left = left_out(c.b, t)
    if lacking:
        said.insert(0, f"no archive of the recipe of {len(lacking)} recipe(s) in {t.name}: {', '.join(lacking)}")
    if unnamed:
        said.append(f"no public layers named ({SOURCES}'s {RECIPE_LAYERS}: a build before PHONE_SOURCES_LAYERS) "
                    f"of {len(unnamed)} recipe(s): {', '.join(unnamed)}")
    if private:
        said.append(f"files of layers that are not public (PHONE_SOURCES_LAYERS) in the archives of the recipes: "
                    f"{of_recipes(private, layer=True)}")
    undecided = mixed_recipes(c, t)
    if undecided:
        said.insert(0, f"a human must decide on the recipes under a copyleft licence ({', '.join(OWED)}) and "
                       f"{CLOSED_SAID}, whose sources are owed under the one but carry the vendor's terms: " +
                       ", ".join(f"{pn} ({lic})" for pn, lic in sorted(undecided.items())))
    if said:
        raise Fail("; ".join(said + ([f"left out, private layer: {of_recipes(left)}"] if left else [])))
    counted = ", ".join(f"{n} {kind}" for kind, n in kinds.items())
    return (f"each of the {len(t.rows)} recipes in {t.name} has the archive of its recipe ({counted}, of the public "
            f"layers {', '.join(sorted(layers)) or 'none'})" +
            (f", none with the recipe of {', '.join(closed_pns)}" if closed_pns else "") +
            (f"; public by the product's kas file: {', '.join(sorted(added))}" if added else "") +
            (f"; left out, private layer: {of_recipes(left)}" if left else ""))


def check_closed(c):
    t = c.tar()
    bad = {r["recipe"]: r["license"] for r in t.rows if closed(r["license"])}
    bad.update({i.get("recipe", "?"): i.get("license", "") for i in t.infos.values() if closed(i.get("license", ""))})
    if bad:
        raise Fail(f"{t.name} has recipes under {CLOSED_SAID}: " +
                   ", ".join(f"{pn} ({lic})" for pn, lic in sorted(bad.items())))
    left = closed_recipes(c)
    return f"no recipe in {t.name} under {CLOSED_SAID}" + (f" ({', '.join(left)} left out)" if left else "")


def scan(stream, needles, pem=True):
    """What of a stream gives a key away: "a PEM private key", the name of
    the build's key whose piece it holds, or None."""
    tail = b""
    while True:
        chunk = stream.read(CHUNK)
        if not chunk:
            return None
        buf = tail + chunk
        if pem and WORDS in buf and PEM_KEY.search(buf):
            return "a PEM private key"
        for label, needle in needles:
            if needle in buf:
                return f"the key of {label}"
        tail = buf[-OVERLAP:]


def secret(der):
    """The bytes of a DER private key that are its secret, as (start, end):
    RSA's private exponent, an EC key's scalar, an Ed25519 key's seed, DSA's
    x, an encrypted key's ciphertext; None for another format."""
    def element(pos, end):
        if pos + 2 > end:
            raise ValueError
        tag, n, pos = der[pos], der[pos + 1], pos + 2
        if n & 0x80:
            k = n & 0x7F
            n, pos = int.from_bytes(der[pos:pos + k], "big"), pos + k
        if pos + n > end:
            raise ValueError
        return tag, pos, pos + n

    def walk(start, end):
        tag, start, end = element(start, end)
        if tag != 0x30:
            return None
        items = []
        while start < end:
            items.append(element(start, end))
            start = items[-1][2]
        tags = [t for t, _, _ in items]
        if tags[:3] == [0x02, 0x30, 0x04]:
            s, e = items[2][1:]
            if der[s] == 0x30:
                return walk(s, e)
            return element(s, e)[1:] if der[s] == 0x04 else (s, e)
        if tags[:2] == [0x30, 0x04]:
            return items[1][1:]
        if len(tags) >= 9 and set(tags[:9]) == {0x02}:
            return items[3][1:]
        if tags[:2] == [0x02, 0x04]:
            return items[1][1:]
        if len(tags) == 6 and set(tags) == {0x02}:
            return items[5][1:]
        return None

    try:
        return walk(0, len(der))
    except (ValueError, IndexError):
        return None


def key_piece(lines):
    """Up to 32 characters of a PEM key's base64 lines, inside one line and
    off its secret where the key's format is known (the rest of a key, its
    public half, is in certificates and public keys too), else off its
    last two thirds."""
    text = b"".join(lines)
    try:
        span = secret(base64.b64decode(text, validate=True))
    except (binascii.Error, ValueError):
        span = None
    lo, hi = (-(-span[0] // 3) * 4, span[1] // 3 * 4) if span else (len(text) // 3, len(text))
    best, pos = b"", 0
    for line in lines:
        piece = text[max(lo, pos):min(hi, pos + len(line))][:32]
        if len(piece) > len(best):
            best = piece
        pos += len(line)
    return best if len(best) >= 16 else None


def own_keys(keys):
    """(file, a piece of its base64) of each PEM private key under keys:
    what a copy of it shows."""
    out = []
    for top, _, files in sorted(os.walk(keys)):
        for name in sorted(files):
            path = os.path.join(top, name)
            try:
                with open(path, "rb") as f:
                    data = f.read()
            except OSError:
                continue
            for m in PEM_KEY.finditer(data):
                lines = [line.strip() for line in m.group(0).splitlines()[1:-1]]
                piece = key_piece([line for line in lines if re.fullmatch(rb"[A-Za-z0-9+/=]+", line)])
                if piece:
                    out.append((os.path.relpath(path, keys), piece))
    return out


class Region(io.RawIOBase):
    """A file of an uncompressed tar, read in place."""

    def __init__(self, path, offset, size):
        super().__init__()
        self.f, self.offset, self.size, self.pos = open(path, "rb"), offset, size, 0

    def readable(self):
        return True

    def seekable(self):
        return True

    def readinto(self, b):
        n = min(len(b), self.size - self.pos)
        if n <= 0:
            return 0
        self.f.seek(self.offset + self.pos)
        data = self.f.read(n)
        b[:len(data)] = data
        self.pos += len(data)
        return len(data)

    def seek(self, pos, whence=io.SEEK_SET):
        self.pos = {io.SEEK_SET: 0, io.SEEK_CUR: self.pos, io.SEEK_END: self.size}[whence] + pos
        return self.pos

    def tell(self):
        return self.pos

    def close(self):
        self.f.close()
        super().close()


def packed(head):
    """The compression or archive a file's first bytes say it is, or None."""
    for magic, kind in ((b"\x1f\x8b", "gzip"), (b"\xfd7zXZ\x00", "xz"), (b"\x28\xb5\x2f\xfd", "zstd"),
                        (b"PK\x03\x04", "zip"), (b"LZIP", "lzip"), (b"\x04\x22\x4d\x18", "lz4")):
        if head.startswith(magic):
            return kind
    if re.match(rb"BZh[1-9]1AY&SY", head):
        return "bz2"
    return "tar" if head[257:262] == b"ustar" else None


def scan_external(raw, kind, needles):
    cmd = EXTERNAL[kind]
    if not shutil.which(cmd[0]):
        raise Fail(f"no {cmd[0]} here to read it")
    p = subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)

    def feed():
        try:
            shutil.copyfileobj(raw, p.stdin)
            p.stdin.close()
        except OSError:
            pass

    feeder = threading.Thread(target=feed, daemon=True)
    feeder.start()
    found = scan(p.stdout, needles, pem=False)
    if found:
        p.kill()
    p.stdout.close()
    feeder.join()
    if p.wait() and not found:
        raise Fail(f"{cmd[0]} cannot read it")
    return found


def scan_packed(path, offset, size, kind, needles):
    """scan() of a file of the tar inside its compression or archive."""
    with io.BufferedReader(Region(path, offset, size), CHUNK) as raw:
        if kind == "tar":
            return scan(raw, needles, pem=False)
        if kind in ("gzip", "xz", "bz2"):
            opener = {"gzip": lambda f: gzip.GzipFile(fileobj=f), "xz": lzma.LZMAFile, "bz2": bz2.BZ2File}[kind]
            with opener(raw) as f:
                return scan(f, needles, pem=False)
        if kind == "zip":
            with zipfile.ZipFile(raw) as z:
                for info in z.infolist():
                    with z.open(info) as f:
                        found = scan(f, needles, pem=False)
                    if found:
                        return found
            return None
        return scan_external(raw, kind, needles)


def scan_job(job):
    name, path, offset, size, kind, needles = job
    try:
        return name, scan_packed(path, offset, size, kind, needles), None
    except (OSError, EOFError, lzma.LZMAError, zlib.error, zipfile.BadZipFile, RuntimeError, Fail) as e:
        return name, None, f"{kind}: {e}"


def check_tar_keys(c):
    t = c.tar()
    needles = own_keys(c.b.keys)
    found, unread, jobs = [], [], []
    plain = 0
    with open(t.path, "rb") as f:
        for rel, m in sorted(t.files.items()):
            f.seek(m.offset_data)
            kind = packed(f.read(min(512, m.size)))
            if kind:
                jobs.append((rel, t.path, m.offset_data, m.size, kind, needles))
                continue
            plain += 1
            with io.BufferedReader(Region(t.path, m.offset_data, m.size), CHUNK) as r:
                got = scan(r, needles)
            if got:
                found.append(f"{rel}: {got}")
    if needles and jobs:
        jobs.sort(key=lambda j: -j[3])
        with concurrent.futures.ProcessPoolExecutor(max_workers=min(16, os.cpu_count() or 1)) as pool:
            for rel, got, error in pool.map(scan_job, jobs):
                if got:
                    found.append(f"{rel}: {got}")
                if error:
                    unread.append(f"{rel} ({error})")
    said = []
    if found:
        said.append(f"{t.name} gives keys away: {'; '.join(found)}")
    if unread:
        said.append(f"cannot look into {', '.join(unread)}")
    if said:
        raise Fail("; ".join(said))
    keys = c.b.shown(c.b.keys)
    inside = (f"none of the {len(needles)} keys of {keys} in its {len(jobs)} archives" if needles else
              f"{keys} holds no key to look for in its {len(jobs)} archives")
    return f"no PEM private key in the {plain} other files of {t.name}, {inside}"


def image_files(debugfs, img, dest):
    """Copies an ext4 image's files into dest (debugfs rdump, whose copies
    take the image's modes); the paths of the regular ones."""
    r = subprocess.run([debugfs, "-R", "ls -p /", img], capture_output=True, text=True, errors="replace")
    if r.returncode != 0 or not r.stdout.strip():
        raise Fail(f"debugfs cannot list {img}: {(r.stderr.strip().splitlines() or ['?'])[-1]}")
    dirs, files = [], []
    for line in r.stdout.splitlines():
        parts = line.split("/")
        if len(parts) > 5 and parts[5] not in ("", ".", ".."):
            if parts[2].startswith("04"):
                dirs.append(parts[5])
            elif parts[2].startswith("10"):
                files.append(parts[5])
    os.makedirs(dest, exist_ok=True)
    if dirs:
        subprocess.run([debugfs, "-R", "rdump " + " ".join("/" + d for d in dirs) + " " + dest, img],
                       capture_output=True)
    for name in files:
        subprocess.run([debugfs, "-R", f"dump /{name} {os.path.join(dest, name)}", img], capture_output=True)
    out = []
    for top, subs, names in os.walk(dest):
        for s in subs:
            if not os.path.islink(os.path.join(top, s)):
                os.chmod(os.path.join(top, s), 0o755)
        for name in names:
            path = os.path.join(top, name)
            if os.path.isfile(path) and not os.path.islink(path):
                out.append(path)
    return out


def cpio_files(data):
    """(name, bytes) of each regular file of a newc cpio archive, or of
    several one after another (the initramfs's)."""
    pos = 0
    while pos + 110 <= len(data):
        if data[pos:pos + 6] not in (b"070701", b"070702"):
            if data[pos:pos + 4] == b"\0\0\0\0":
                pos += 4
                continue
            raise Fail(f"not a newc cpio archive at byte {pos}")
        fields = [int(data[pos + 6 + 8 * i:pos + 14 + 8 * i], 16) for i in range(13)]
        mode, size, namesize = fields[1], fields[6], fields[11]
        name = data[pos + 110:pos + 110 + namesize - 1].decode(errors="replace")
        start = (pos + 110 + namesize + 3) & ~3
        if name != "TRAILER!!!" and mode & 0o170000 == 0o100000:
            yield name, data[start:start + size]
        pos = (start + size + 3) & ~3


def initramfs_data(path):
    with open(path, "rb") as f:
        data = f.read()
    kind = packed(data[:512])
    if kind in ("gzip", "xz", "bz2"):
        return {"gzip": gzip.decompress, "xz": lzma.decompress, "bz2": bz2.decompress}[kind](data)
    if kind in EXTERNAL:
        if not shutil.which(EXTERNAL[kind][0]):
            raise Fail(f"no {EXTERNAL[kind][0]} here to read {path}")
        return subprocess.run(EXTERNAL[kind], input=data, capture_output=True, check=True).stdout
    return data


def image_ext4(b, tmp):
    """debugfs, the image's ext4 to read and its path to show: the deployed
    .ext4, or the .ext4.zst (the emulator deploys no other) unpacked into
    tmp."""
    img = b.image + ".ext4"
    if os.path.isfile(img) or not os.path.isfile(img + ".zst"):
        return productcheck.image_ext4(b) + (b.shown(img),)
    debugfs = productcheck.tool("debugfs")
    if not debugfs:
        raise Fail("no debugfs (e2fsprogs) here to read the image's files")
    if not shutil.which(EXTERNAL["zstd"][0]):
        raise Fail(f"no {EXTERNAL['zstd'][0]} here to read {b.shown(img + '.zst')}")
    out = os.path.join(tmp, os.path.basename(img))
    with open(out, "wb") as f:
        r = subprocess.run(EXTERNAL["zstd"] + [os.path.realpath(img + ".zst")], stdout=f, stderr=subprocess.PIPE,
                           text=True)
    if r.returncode != 0:
        raise Fail(f"cannot unpack {b.shown(img + '.zst')}: {r.stderr.strip() or f'zstd exited with {r.returncode}'}")
    return debugfs, out, b.shown(img + ".zst")


def check_image_keys(c):
    b = c.b
    rootfs = c.images[0]
    needles = own_keys(b.keys)
    said, elves = [], 0

    def look(stream, name, hits):
        nonlocal elves
        elf = stream.read(len(ELF)) == ELF
        stream.seek(0)
        elves += elf
        got = scan(stream, needles, pem=not elf)
        if got:
            hits.append(f"{name} ({got})")

    if DEVSRC in {p[0] for p in rootfs.packages}:
        said.append(f"{DEVSRC} (the kernel's build tree) in {b.shown(rootfs.listing)}")
    with tempfile.TemporaryDirectory(prefix="sourcepkg-", dir=b.scratch) as tmp:
        debugfs, img, shown = image_ext4(b, tmp)
        root = os.path.join(tmp, "root")
        files = image_files(debugfs, img, root)
        keys = []
        for path in files:
            try:
                f = open(path, "rb")
            except PermissionError:
                os.chmod(path, 0o600)
                f = open(path, "rb")
            with f:
                look(f, "/" + os.path.relpath(path, root), keys)
    if keys:
        said.append(f"a private key in {shown}'s {', '.join(keys)}")
    text = f"no PEM private key in the {len(files)} files of {shown}"
    if len(c.images) > 1:
        cpio = sorted(p for p in glob.glob(os.path.join(b.images, f"{INITRAMFS}-{b.machine}.cpio*"))
                      if os.path.basename(p).count(".cpio") == 1 and not p.endswith(".manifest"))
        if not cpio:
            said.append(f"no {INITRAMFS}-{b.machine}.cpio* in {b.shown(b.images)}")
        else:
            try:
                members = list(cpio_files(initramfs_data(cpio[0])))
            except (OSError, EOFError, lzma.LZMAError, zlib.error, subprocess.CalledProcessError, ValueError) as e:
                raise Fail(f"cannot read {b.shown(cpio[0])}: {e}")
            hits = []
            for name, data in members:
                look(io.BytesIO(data), name, hits)
            if hits:
                said.append(f"a private key in {b.shown(cpio[0])}'s {', '.join(hits)}")
            text += f" or the {len(members)} of {b.shown(cpio[0])}"
    if said:
        raise Fail("; ".join(said))
    return (f"{text} outside their {elves} ELF files, none of the {len(needles)} keys of {b.shown(b.keys)} "
            f"in any, no {DEVSRC}")


def notice_files(d):
    """The NOTICE files of a recipe's licence directory."""
    meta = os.path.join(d, PHONE_LICENSES_META)
    named = (json.loads(read(meta)).get("notices") or []) if os.path.isfile(meta) else []
    return sorted(set(named) | {f for f in os.listdir(d) if NOTICE.fullmatch(f)})


def texts_shown(d):
    """Whether a recipe's licence directory says it lets its texts go onto
    the phone."""
    meta = os.path.join(d or "", PHONE_LICENSES_META)
    return bool(d) and os.path.isfile(meta) and json.loads(read(meta)).get("texts") == TEXTS_SHOWN


def phone_licenses(debugfs, img, tmp):
    """The image's PHONE_LICENSES: its index by package, its texts and its
    size; None where the image has none."""
    out = os.path.join(tmp, os.path.basename(PHONE_LICENSES))
    subprocess.run([debugfs, "-R", f"dump {PHONE_LICENSES} {out}", img], capture_output=True)
    if not os.path.isfile(out) or os.path.getsize(out) == 0:
        return None
    try:
        with zipfile.ZipFile(out) as z:
            index = json.loads(z.read("index.json"))["packages"]
            texts = {n: z.read(n) for n in z.namelist() if n != "index.json"}
    except (zipfile.BadZipFile, KeyError, ValueError) as e:
        raise Fail(f"cannot read {PHONE_LICENSES}: {e}")
    return {e["name"]: e for e in index}, texts, os.path.getsize(out)


def deployed_file(b, name):
    """The file of the deploy directory a name there is (a link's target's
    name)."""
    path = os.path.join(b.images, name)
    for _ in range(8):
        if not os.path.islink(path):
            break
        path = os.path.normpath(os.path.join(os.path.dirname(path), b.host_path(path)))
    return os.path.basename(path)


def deployed_gaps(b, index, deployed):
    """What the index lacks of what image_license.manifest says the image
    deployed ({recipe: its entry}): a line of each recipe's deployed files
    naming each (or a link to it), with the texts of its licence."""
    out = []
    for pn, e in sorted(deployed.items()):
        lines = [x for x in index.values() if x.get("recipe") == pn and x.get("deployed")]
        files = (e.get("FILES") or "").split()
        if not files:
            continue
        if not lines:
            out.append(f"no line of {pn}'s deployed files ({', '.join(files)})")
            continue
        named = set()
        for x in lines:
            for n in x["deployed"]:
                named |= {n, deployed_file(b, n)}
        lacking = [f for f in files if f not in named]
        if lacking:
            out.append(f"{pn}'s deployed {', '.join(lacking)} not in its line")
        if not any(x.get("files") or x.get("withheld") for x in lines):
            out.append(f"no text of {pn}'s licence ({e.get('LICENSE', '')}) with its deployed files")
    return out


def crate_gaps(index, pn, crate):
    """What pn's lines of the index lack of the crates its Cargo.lock
    names, as tools/cratelicenses.py lists them for its recipe: each
    crate's licence names and its licence files (one is enough: a crate
    without any has its licence's generic text). Also how many crates."""
    lock = os.path.join(TREE, crate, "Cargo.lock")
    inc = CRATE_LICENSES.format(pn=pn)
    if not os.path.isfile(lock):
        return [], 0
    if not os.path.isfile(os.path.join(TREE, inc)):
        return [f"no {inc}, the licences of {crate}/Cargo.lock's crates (make crate-licenses)"], 0
    built, not_built = cratelicenses.read_inc(read(os.path.join(TREE, inc)))
    out = []
    stale = sorted(cratelicenses.lock_crates(lock) - set(built) - not_built)
    if stale:
        out.append(f"{len(stale)} crate(s) of {crate}/Cargo.lock not in {inc} ({', '.join(' '.join(s) for s in stale[:5])}"
                   f"{' ...' if len(stale) > 5 else ''}): make crate-licenses")
    for e in sorted((x for x in index.values() if x.get("recipe") == pn and not x.get("deployed")), key=lambda x: x["name"]):
        if e.get("withheld"):
            out.append(f"{e['name']}'s texts withheld: its crates' too")
            continue
        have = set(names(e.get("license", "")))
        shown = ["/" + f.get("name", "") for f in e.get("files") or []]
        lacking = []
        for (name, ver), (spdx, has_text) in sorted(built.items()):
            try:
                want = set(cratelicenses.names(cratelicenses.yocto(spdx)))
            except ValueError as err:
                lacking.append(f"{name} {ver} ({err})")
                continue
            gaps = sorted(want - have)
            if has_text and not any(f"/{name}-{ver}/" in f for f in shown):
                gaps.append("no text")
            if gaps:
                lacking.append(f"{name} {ver} ({', '.join(gaps)})")
        if lacking:
            out.append(f"{e['name']} lacks {len(lacking)} of the {len(built)} crates of {crate}/Cargo.lock: "
                       f"{', '.join(lacking[:6])}{' ...' if len(lacking) > 6 else ''}")
    return out, len(built)


def check_notices(c):
    b = c.b
    apache = {}
    for image in c.images:
        for e in image.entries:
            if e.get("PACKAGE NAME") and APACHE in names(e.get("LICENSE", "")):
                apache.setdefault(e["RECIPE NAME"], c.lic_dirs.get(e["RECIPE NAME"]))
    unread = sorted(pn for pn, d in apache.items() if d and not os.path.isfile(os.path.join(d, PHONE_LICENSES_META)))
    notices = {pn: notice_files(d) for pn, d in sorted(apache.items()) if d}
    notices = {pn: fs for pn, fs in notices.items() if fs}
    said = []
    if unread:
        said.append(f"no {PHONE_LICENSES_META} in the licence directories of {', '.join(unread)} "
                    f"(phone-licenses.bbclass): their sources were not looked through for NOTICE files")
    with tempfile.TemporaryDirectory(prefix="sourcepkg-", dir=b.scratch) as tmp:
        debugfs, img, shown = image_ext4(b, tmp)
        got = phone_licenses(debugfs, img, tmp)
    if got is None:
        lacking = f"neither the NOTICE files of {', '.join(notices)} ({APACHE}) nor any licence" if notices else "no licence"
        raise Fail("; ".join([f"{shown} has no {PHONE_LICENSES}: {lacking} is on the phone"] + said))
    index, texts, size = got
    listed = {p[0] for image in c.images for p in image.packages}
    missing = sorted(listed - set(index))
    if missing:
        more = f" and {len(missing) - 10} more" if len(missing) > 10 else ""
        said.append(f"{len(missing)} package(s) of the images not in its index: {', '.join(missing[:10])}{more}")
    vendors = [f"{e['name']} ({e.get('license', '')})" for _, e in sorted(index.items())
               if e.get("files") and vendor(e.get("license", "")) and not texts_shown(c.lic_dirs.get(e.get("recipe")))]
    if vendors:
        said.append(f"the texts of a CLOSED or proprietary licence (a vendor's terms), whose recipe does not let them "
                    f"go (PHONE_LICENSE_TEXTS = \"{TEXTS_SHOWN}\"), in it: {', '.join(vendors)}")
    for pn, files in notices.items():
        lacking = []
        entries = [e for e in index.values() if e.get("recipe") == pn and APACHE in names(e.get("license", ""))]
        if not entries:
            said.append(f"no {APACHE} package of {pn} in its index")
            continue
        for f in files:
            with open(os.path.join(apache[pn], f), "rb") as fh:
                data = fh.read()
            for e in entries:
                if not any(texts.get(t.get("text")) == data for t in e.get("files") or []):
                    lacking.append(f"{f} for {e['name']}" + (" (its texts withheld)" if e.get("withheld") else ""))
        if lacking:
            said.append(f"{pn}'s NOTICE file(s) not in it: {', '.join(lacking)}")
    carried_texts = carried(c)
    for pn, what, name, pkgs, _ in carried_texts:
        data = carried_bytes(c, pn, name) if name else None
        lacking = []
        for e in (index[p] for p in pkgs if p in index):
            if e.get("withheld"):
                lacking.append(f"{e['name']} (its texts withheld: its recipe's PHONE_LICENSE_TEXTS = \"{TEXTS_SHOWN}\" "
                               f"lets them go)")
            elif data is None or not any(texts.get(t.get("text")) == data for t in e.get("files") or []):
                lacking.append(e["name"])
        if lacking:
            said.append(f"{what} of {pn} not with {', '.join(lacking)}")
    deployed = {e["RECIPE NAME"]: e for image in c.images for e in image.deployed if e.get("RECIPE NAME")}
    said += deployed_gaps(b, index, deployed)
    crates = {}
    for pn, crate in CRATES.items():
        if pn in c.wanted:
            gaps, crates[pn] = crate_gaps(index, pn, crate)
            said += gaps
    if said:
        raise Fail(f"{PHONE_LICENSES} of {shown}: " + "; ".join(said))
    held = sorted(e["name"] for e in index.values() if e.get("withheld"))
    text = (f"{PHONE_LICENSES} of {shown} ({human(size)}, {len(texts)} texts) lists all {len(listed)} packages of the "
            f"images, with the NOTICE files of {len(notices)} {APACHE} recipe(s)")
    if notices:
        text += f" ({', '.join(notices)})"
    text += "".join(f", {what} with the {len(pkgs)} package(s) of {pn}" for pn, what, _, pkgs, _ in carried_texts)
    if deployed:
        text += f", the deployed files of {', '.join(sorted(deployed))}"
    if crates:
        text += ", the licences of the crates of " + ", ".join(f"{pn} ({n})" for pn, n in sorted(crates.items()))
    if held:
        text += f"; {len(held)} by their licence's name alone ({', '.join(held[:5])}{' ...' if len(held) > 5 else ''})"
    return text


CHECKS = (("release", check_release), ("sources", check_sources), ("recipes", check_recipes),
          ("closed", check_closed), ("tar keys", check_tar_keys), ("image keys", check_image_keys),
          ("notices", check_notices))


def main(argv):
    ap = argparse.ArgumentParser(prog="sourcepkg.py", description=__doc__.split("\n\n")[0])
    ap.add_argument("--version", default="", help="the release's version, in the sources tar's name")
    ap.add_argument("--keys", help="the build's keys, none of which the tar may hold (default WORK/ota-keys)")
    ap.add_argument("--check", action="store_true", help="check what is collected, collecting nothing")
    ap.add_argument("--tar", help="with --check: this tar in place of the collected sources tar")
    ap.add_argument("sku")
    ap.add_argument("work")
    a = ap.parse_args(argv)
    if a.tar and not a.check:
        ap.error("--tar goes with --check")
    if a.version and not VERSION.fullmatch(a.version):
        ap.error(f"--version {a.version!r}: letters, digits and ._+~- only")
    try:
        b = Build(a.sku, a.work, a.keys)
    except sku.Bad as e:
        print(f"sourcepkg: {e}", file=sys.stderr)
        return 1
    print(f"sourcepkg: {a.sku} (machine {b.machine}) in {b.work}")
    try:
        images = images_of(b)
        if not a.check:
            collect(b, images, a.version)
            print(f"sourcepkg: collected into {b.shown(b.release)}: {', '.join(sorted(os.listdir(b.release)))}")
    except (Fail, OSError) as e:
        print(f"sourcepkg: {e}", file=sys.stderr)
        return 1
    tar = os.path.abspath(a.tar) if a.tar else None
    if not tar:
        found = sorted(glob.glob(os.path.join(b.release, "kario-*-sources.tar")))
        tar = found[0] if len(found) == 1 else None
    c = Context(b, images, tar)
    rows = []
    for name, check in CHECKS:
        try:
            rows.append((OK, name, check(c)))
        except (Fail, sku.Bad) as e:
            rows.append((FAIL, name, str(e)))
    for status, name, text in rows:
        print(f"  {status:<4}  {name}: {text}")
    failed = sum(r[0] == FAIL for r in rows)
    if failed:
        print(f"sourcepkg: {a.sku} fails {failed} of {len(rows)} checks")
        return 1
    print(f"sourcepkg: {a.sku} passes {len(rows)} checks")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
