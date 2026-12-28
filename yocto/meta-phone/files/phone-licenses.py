#!/usr/bin/env python3
"""The open-source licences an image carries, in one file on the phone
(24-sku-framework.md §8.5): Settings › About phone › Open-source licences
shows it through the Shell's system.licenses.

    phone-licenses.py image PACKAGES.json OUT.zip [--withheld 'PATTERNS'] [--public 'LAYERS']
    phone-licenses.py dev REPO OUT.zip

image: PACKAGES.json is phone-licenses.bbclass' list of the image's
packages, each with its name, version, recipe, licence, the canonical
names of its licences and those of them Yocto ships a generic text for
(generic: oe-core's common licences, a public layer's LICENSE_PATH), its
recipe's licence directory (deploy/licenses/<arch>/<recipe>) and the
files of it the package takes: Yocto's rule (license_image.bbclass),
every file but the generic texts of licences the package does not have;
and a line of each recipe whose deployed files the machine boots from
beside the root file system (the kernel, device trees, the bootloader),
named "<recipe> (deployed)", with those files' names (deployed).
phone-licenses.json in that directory, which the class writes as the
recipe's licences are collected, names each file by its path in the
recipe's source (by each path, "also", where do_populate_lic kept one
copy of the same file of several crates), says which are NOTICE files,
what the recipe says of its texts (texts: PHONE_LICENSE_TEXTS) and the
layers of its recipe, appends and includes (layers); a generic text is
named by its licence.
A package or deployed line is listed with its licence's name alone
(withheld), so that a vendor's terms never go onto the phone by accident,
unless its recipe lets its texts go (texts "1"); always where its recipe
says they may not (texts "0"); else where one of its licences is CLOSED,
has "proprietary" in its name or matches one of --withheld (fnmatch
patterns), or has no generic text while a file of its recipe is in a
layer not in --public (a private layer's recipe, or a public one a
private layer appends to).
dev: the dev build's (make build): Kario's own code, as phone-fw is on an
image, with the texts vendor/ has of the Go modules
yocto/meta-phone/recipes-phone/phone-fw/phone-fw-licenses.inc names and
the notices of the tree its recipe's PHONE_LICENSE_NOTICES names (the
input method's data's).

The zip holds index.json, {"packages": [...]} in the order of their
names, each {"name", "version", "recipe", "license", "files": [{"name",
"text", "notice"}], "withheld"} and, for a deployed line, "deployed": [file
names], and each text once as texts/<sha256>.
Its bytes depend on nothing but its contents. Prints what it wrote.
"""
import fnmatch
import hashlib
import json
import os
import re
import sys
import tempfile
import zipfile

META = "phone-licenses.json"
INFO = "recipeinfo"
# The patterns withheld beyond the rule (phone-licenses.bbclass'
# PHONE_LICENSES_WITHHELD default).
WITHHELD = ""
CLOSED, PROPRIETARY = "CLOSED", "proprietary"
# What a recipe's PHONE_LICENSE_TEXTS says: its texts go, they never do.
SHOWN, HELD = "1", "0"
# phone-fw's recipe's layer, the dev build's only one.
DEV_LAYER = "meta-phone"


def shown_files(d, files, meta):
    """Each of files (of licence directory d) with the name it is shown
    by and whether it is a NOTICE file, the generic texts first."""
    names, notices = meta.get("files") or {}, set(meta.get("notices") or [])
    also = meta.get("also") or {}
    out = []
    for f in files:
        generic = f.startswith("generic_")
        name = f[len("generic_"):] if generic else names.get(f, f)
        for shown in [name] + ([] if generic else also.get(f, [])):
            out.append((not generic, shown, os.path.join(d, f), f in notices))
    out.sort()
    return [(name, path, notice) for _, name, path, notice in out]


def vendor(lic):
    return lic == CLOSED or PROPRIETARY in lic.lower()


def withheld(p, meta, patterns, public):
    """Whether package p's texts stay off the phone. Of a recipe's
    phone-licenses.json from the class before "1" and "0" (texts true or
    false), false withholds and true leaves it to the rule; one without
    layers is of no public layer."""
    texts = meta.get("texts")
    if texts in (HELD, False):
        return True
    if texts == SHOWN:
        return False
    licenses = p.get("licenses") or []
    if any(vendor(lic) or any(fnmatch.fnmatchcase(lic, x) for x in patterns) for lic in licenses):
        return True
    layers = set(meta.get("layers") or [])
    if layers and layers <= public:
        return False
    generic = set(p.get("generic") or [])
    return any(lic not in generic for lic in licenses)


def entries(packages, patterns, public=frozenset()):
    """The index's packages, each once, and the texts by their names in
    the zip."""
    texts, out, metas = {}, [], {}
    for p in sorted(packages, key=lambda p: p["name"]):
        if out and out[-1]["name"] == p["name"]:
            continue
        d = p.get("dir") or ""
        if d not in metas:
            metas[d] = {}
            if d and os.path.exists(os.path.join(d, META)):
                with open(os.path.join(d, META), encoding="utf-8") as f:
                    metas[d] = json.load(f)
        meta = metas[d]
        e = {"name": p["name"], "version": p.get("version") or "", "recipe": p.get("recipe") or p["name"],
             "license": p.get("license") or "", "files": [], "withheld": withheld(p, meta, patterns, public)}
        if p.get("deployed"):
            e["deployed"] = sorted(p["deployed"])
        if not e["withheld"]:
            for name, path, notice in shown_files(d, p.get("files") or [], meta):
                with open(path, "rb") as f:
                    data = f.read()
                key = "texts/" + hashlib.sha256(data).hexdigest()
                texts[key] = data
                e["files"].append({"name": name, "text": key, "notice": notice})
        out.append(e)
    return out, texts


def write_zip(out, index, texts):
    """Writes the zip, its entries in order and dated 1980-01-01, so that
    the same contents make the same bytes."""
    tmp = out + ".tmp"
    with zipfile.ZipFile(tmp, "w") as z:
        for name, data in [("index.json", json.dumps({"packages": index}, ensure_ascii=False, sort_keys=True,
                                                    separators=(",", ":")).encode())] + sorted(texts.items()):
            info = zipfile.ZipInfo(name, (1980, 1, 1, 0, 0, 0))
            info.compress_type, info.create_system, info.external_attr = zipfile.ZIP_DEFLATED, 3, 0o644 << 16
            z.writestr(info, data, compresslevel=9)
    os.replace(tmp, out)


def dev_packages(repo, d):
    """Kario's own code as phone-fw on an image: Apache-2.0 (its LICENSE),
    the texts of its Go modules vendor/ has and the notices of the tree
    the recipe's PHONE_LICENSE_NOTICES names, each named as the recipe
    names it (pkg/mod/<module>@<version>/<file>, src/<GO_IMPORT>/<path>),
    copied to the empty directory d as a licence directory."""
    with open(os.path.join(repo, "yocto/meta-phone/recipes-phone/phone-fw/phone-fw-licenses.inc"), encoding="utf-8") as f:
        inc = f.read()
    with open(os.path.join(repo, "yocto/meta-phone/recipes-phone/phone-fw/phone-fw_0.1.bb"), encoding="utf-8") as f:
        recipe = f.read()
    more = re.search(r'^LICENSE \+= "& (.*)"$', inc, re.M)
    files, names = [], {}

    def take(src, stored, name):
        with open(src, "rb") as f, open(os.path.join(d, stored), "wb") as w:
            w.write(f.read())
        files.append(stored)
        if name:
            names[stored] = name

    take(os.path.join(repo, "LICENSE"), "generic_Apache-2.0", "")
    notices = []
    for i, m in enumerate(re.finditer(r"file://pkg/mod/([^@\s]+)@([^/\s]+)/([^;\s]+);", inc)):
        mod = re.sub(r"!([a-z])", lambda c: c.group(1).upper(), m.group(1))
        src = os.path.join(repo, "vendor", mod, m.group(3))
        if os.path.isfile(src):
            take(src, "LICENSE.%d" % i, "pkg/mod/%s@%s/%s" % (m.group(1), m.group(2), m.group(3)))
            for n in sorted(os.listdir(os.path.dirname(src))):
                if re.fullmatch(r"(?i)notices?([.](txt|md|rst))?", n):
                    take(os.path.join(os.path.dirname(src), n), "notice.%d.%s" % (i, n),
                         "pkg/mod/%s@%s/%s" % (m.group(1), m.group(2), n))
                    notices.append("notice.%d.%s" % (i, n))
    go_import = re.search(r'^GO_IMPORT = "([^"]+)"$', recipe, re.M).group(1)
    for listed in re.findall(r'^PHONE_LICENSE_NOTICES \+?= "((?:[^"\\]|\\\n)*)"', recipe, re.M):
        for path in re.findall(r"file://src/\$\{GO_IMPORT\}/([^;\s]+)", listed):
            shown = "src/%s/%s" % (go_import, path)
            stored = "notice_" + re.sub(r"[^A-Za-z0-9._+-]", "_", shown)
            take(os.path.join(repo, path), stored, shown)
            notices.append(stored)
    with open(os.path.join(d, META), "w", encoding="utf-8") as f:
        json.dump({"files": names, "notices": notices, "texts": "", "layers": [DEV_LAYER]}, f, sort_keys=True)
    lic = "Apache-2.0" + (" & " + more.group(1) if more else "")
    return [{"name": "phone-fw", "version": "", "recipe": "phone-fw", "license": lic,
             "licenses": sorted(set(lic.split(" & "))), "dir": d, "files": files}]


def main(argv):
    opts, args = {"--withheld": WITHHELD, "--public": ""}, []
    while argv:
        if argv[0] in opts and len(argv) > 1:
            opts[argv[0]] = argv[1]
            argv = argv[2:]
        else:
            args.append(argv.pop(0))
    argv, patterns, public = args, opts["--withheld"].split(), set(opts["--public"].split())
    if len(argv) != 3 or argv[0] not in ("image", "dev"):
        print(__doc__, file=sys.stderr)
        return 2
    if argv[0] == "image":
        with open(argv[1], encoding="utf-8") as f:
            index, texts = entries(json.load(f), patterns, public)
    else:
        with tempfile.TemporaryDirectory() as d:
            index, texts = entries(dev_packages(argv[1], d), patterns, {DEV_LAYER})
    os.makedirs(os.path.dirname(os.path.abspath(argv[2])), exist_ok=True)
    write_zip(argv[2], index, texts)
    held = sorted({"%s (%s)" % (e["recipe"], e["license"]) for e in index if e["withheld"]})
    deployed = sum(1 for e in index if e.get("deployed"))
    print("%s: %d packages of %d recipes%s, %d texts (%d bytes), %d bytes" % (
        argv[2], len(index) - deployed, len({e["recipe"] for e in index}),
        " and the deployed files of %d" % deployed if deployed else "", len(texts), sum(len(t) for t in texts.values()),
        os.path.getsize(argv[2])))
    if held:
        print("licence names only (texts withheld): " + ", ".join(held))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
