#!/usr/bin/env python3
"""The open-source licences an image carries, in one file on the phone
(24-sku-framework.md §8.5): Settings › About phone › Open-source licences
shows it through the Shell's system.licenses.

    phone-licenses.py image PACKAGES.json OUT.zip [--withheld 'CLOSED Proprietary']
    phone-licenses.py dev REPO OUT.zip

image: PACKAGES.json is phone-licenses.bbclass' list of the image's
packages, each with its name, version, recipe, licence, the canonical
names of its licences, its recipe's licence directory
(deploy/licenses/<arch>/<recipe>) and the files of it the package takes:
Yocto's rule (license_image.bbclass), every file but the generic texts of
licences the package does not have. phone-licenses.json in that
directory, which the class writes as the recipe's licences are
collected, names each file by its path in the recipe's source and says
which are NOTICE files; a generic text is named by its licence. A package
whose licences include one of --withheld (fnmatch patterns), or whose
recipe says its texts may not be handed on (texts false), is listed with
its licence's name alone.
dev: the dev build's (make build): Kario's own code, as phone-fw is on an
image, with the texts vendor/ has of the Go modules
yocto/meta-phone/recipes-phone/phone-fw/phone-fw-licenses.inc names.

The zip holds index.json, {"packages": [...]} in the order of their
names, each {"name", "version", "recipe", "license", "files": [{"name",
"text", "notice"}], "withheld"}, and each text once as texts/<sha256>.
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
WITHHELD = "CLOSED Proprietary"


def shown_files(d, files, meta):
    """Each of files (of licence directory d) with the name it is shown
    by and whether it is a NOTICE file, the generic texts first."""
    names, notices = meta.get("files") or {}, set(meta.get("notices") or [])
    out = []
    for f in files:
        generic = f.startswith("generic_")
        name = f[len("generic_"):] if generic else names.get(f, f)
        out.append((not generic, name, os.path.join(d, f), f in notices))
    out.sort()
    return [(name, path, notice) for _, name, path, notice in out]


def withheld(licenses, patterns, meta):
    if meta.get("texts") is False:
        return True
    return any(fnmatch.fnmatchcase(lic, p) for lic in licenses for p in patterns)


def entries(packages, patterns):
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
             "license": p.get("license") or "", "files": [], "withheld": withheld(p.get("licenses") or [], patterns, meta)}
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
    """Kario's own code as phone-fw on an image: Apache-2.0 (its LICENSE)
    and the texts of its Go modules vendor/ has, named as the recipe
    names them (pkg/mod/<module>@<version>/<file>), copied to the empty
    directory d as a licence directory."""
    with open(os.path.join(repo, "yocto/meta-phone/recipes-phone/phone-fw/phone-fw-licenses.inc"), encoding="utf-8") as f:
        inc = f.read()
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
    with open(os.path.join(d, META), "w", encoding="utf-8") as f:
        json.dump({"files": names, "notices": notices, "texts": True}, f, sort_keys=True)
    lic = "Apache-2.0" + (" & " + more.group(1) if more else "")
    return [{"name": "phone-fw", "version": "", "recipe": "phone-fw", "license": lic,
             "licenses": sorted(set(lic.split(" & "))), "dir": d, "files": files}]


def main(argv):
    patterns = WITHHELD.split()
    if "--withheld" in argv:
        i = argv.index("--withheld")
        patterns = argv[i + 1].split()
        argv = argv[:i] + argv[i + 2:]
    if len(argv) != 3 or argv[0] not in ("image", "dev"):
        print(__doc__, file=sys.stderr)
        return 2
    if argv[0] == "image":
        with open(argv[1], encoding="utf-8") as f:
            index, texts = entries(json.load(f), patterns)
    else:
        with tempfile.TemporaryDirectory() as d:
            index, texts = entries(dev_packages(argv[1], d), patterns)
    os.makedirs(os.path.dirname(os.path.abspath(argv[2])), exist_ok=True)
    write_zip(argv[2], index, texts)
    held = sorted({"%s (%s)" % (e["recipe"], e["license"]) for e in index if e["withheld"]})
    print("%s: %d packages of %d recipes, %d texts (%d bytes), %d bytes" % (
        argv[2], len(index), len({e["recipe"] for e in index}), len(texts), sum(len(t) for t in texts.values()),
        os.path.getsize(argv[2])))
    if held:
        print("licence names only (texts withheld): " + ", ".join(held))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
