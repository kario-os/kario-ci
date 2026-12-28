#!/usr/bin/env python3
"""License boundary check (D7, kario-internal's strategy/58-name-ip-open-source.md §3.2).

The platform (Go module: shell, services, SDK, apps) is Apache-2.0 and must
stay free of copyleft code so that anyone, including us, can build closed
products on it. The device's renderer (paint/: phone-paint, Apache-2.0 like
the platform) must be shippable without GPLv3 (D9); phone-gui (gui/) is
GPL-3.0-only, a renderer to compare with, never in a device image.

Exit status 1 when a platform dependency is copyleft or unrecognised, or
a notice of third-party data the Shell embeds does not go onto the phone
with it.
"""
import glob
import hashlib
import os
import re
import sys

FW = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

PERMISSIVE = {"MIT", "BSD-2-Clause", "BSD-3-Clause", "Apache-2.0", "ISC", "Zlib", "Unlicense", "CC0-1.0", "Unicode-3.0"}
WEAK = {"MPL-2.0"}  # file-level copyleft: fine unmodified, changes to those files stay MPL

# Order matters: the GNU texts mention other licences, so they go first;
# the Unicode licence's grant reads as MIT's does.
PATTERNS = [
    ("AGPL-3.0", r"GNU AFFERO GENERAL PUBLIC LICENSE"),
    ("LGPL", r"GNU LESSER GENERAL PUBLIC LICENSE|GNU LIBRARY GENERAL PUBLIC LICENSE"),
    ("GPL", r"GNU GENERAL PUBLIC LICENSE"),
    ("MPL-2.0", r"Mozilla Public License,? (version|Version) 2\.0"),
    ("Apache-2.0", r"Apache License[\s\S]{0,200}Version 2\.0"),
    ("Unicode-3.0", r"UNICODE LICENSE V3"),
    ("MIT", r"Permission is hereby granted, free of charge, to any person"),
    ("BSD-3-Clause", r"Redistribution and use in source and binary forms[\s\S]*(Neither the name|names of its\s+contributors)"),
    ("BSD-2-Clause", r"Redistribution and use in source and binary forms"),
    ("ISC", r"Permission to use, copy, modify, and(/or)? distribute this software for any"),
    ("Zlib", r"This software is provided 'as-is', without any express or implied"),
    ("Unlicense", r"This is free and unencumbered software released into the public domain"),
    ("CC0-1.0", r"CC0 1\.0 Universal"),
]
# Modules without a licence file, checked by hand: what their README says.
REVIEWED = {
    "github.com/mattn/go-localereader": ("MIT", "README.md, section License"),
}
LICENSE_FILES = re.compile(r"^(LICEN[CS]E|COPYING)(\.md|\.txt)?$", re.I)


def classify(text):
    for name, pat in PATTERNS:
        if re.search(pat, text):
            return name
    return "unknown"


def module_license(path):
    """The licence of a vendored module: its own file, else the nearest parent's."""
    d = os.path.join(FW, "vendor", path)
    while True:
        if os.path.isdir(d):
            for f in sorted(os.listdir(d)):
                if LICENSE_FILES.match(f):
                    with open(os.path.join(d, f), errors="replace") as fh:
                        return classify(fh.read()), os.path.relpath(os.path.join(d, f), FW)
        parent = os.path.dirname(d)
        if parent == d or not parent.startswith(os.path.join(FW, "vendor")):
            return "unknown", None
        d = parent


def go_modules():
    mods = []
    with open(os.path.join(FW, "vendor", "modules.txt")) as fh:
        for line in fh:
            m = re.match(r"^# (\S+) (\S+)", line)
            if m:
                mods.append((m.group(1), m.group(2)))
    return mods


SPDX_PERMISSIVE = PERMISSIVE | {"BSD-2-Clause", "BSL-1.0", "Unicode-3.0", "Unicode-DFS-2016", "0BSD", "Apache-2.0 WITH LLVM-exception", "MIT-0"}


def permissive_option(expr):
    """Some OR-alternative of an SPDX expression is all permissive."""
    if not expr or expr == "(licence file)":
        return False
    for alt in re.split(r"\s+OR\s+|/", expr.replace("(", "").replace(")", "")):
        parts = [p.strip() for p in re.split(r"\s+AND\s+", alt)]
        if all(p in SPDX_PERMISSIVE for p in parts):
            return True
    return False


GPL3 = "GPL-3.0"


# The C dependencies the Makefile fetches (its <NAME>_URL into <NAME>_SRC):
# kario-jsrt's, which `make jsrt` compiles into the runtime every
# TypeScript app runs on, and phone-midi's Sonivox EAS (`make midi`; the
# phone links the sonivox recipe's, the same release): each was reviewed
# (what its sources say), and a fetch the table does not name fails, so a
# new one gets a review. What the fetched sources say is checked against
# the review when they are there, from their first FIRST_BYTES only
# (SQLite's 9 MB amalgamation states its dedication at the top).
RUNTIME_C = {
    "QJS": ("QuickJS-ng", "LICENSE", "MIT"),
    "SQLITE": ("SQLite", "sqlite3.h", "blessing"),
    "SONIVOX": ("Sonivox EAS", "LICENSE", "Apache-2.0"),
}
BLESSING = r"The author disclaims copyright to this source code\.\s+In place of\s+(\*\*\s+)?a legal notice, here is a blessing"
FIRST_BYTES = 1 << 16


def makefile_vars():
    out = {}
    with open(os.path.join(FW, "Makefile")) as fh:
        for line in fh:
            m = re.match(r"^([A-Z][A-Z0-9_]*)\s*:?=\s*(.*?)\s*$", line)
            if m and m.group(1) not in out:
                out[m.group(1)] = m.group(2)

    def expand(v):
        return re.sub(r"\$\(([A-Z0-9_]+)\)", lambda m: expand(out.get(m.group(1), "")), v)

    return {k: expand(v) for k, v in out.items()}


def runtime_c_deps():
    """(name, licence, where, bad) of each release the Makefile fetches."""
    vars = makefile_vars()
    out = []
    for key in sorted(k[: -len("_URL")] for k in vars if k.endswith("_URL")):
        if key not in RUNTIME_C:
            out.append((key, "unknown", vars[key + "_URL"], True))
            continue
        name, rel, want = RUNTIME_C[key]
        path = os.path.join(FW, vars.get(key + "_SRC", ""), rel)
        if not os.path.exists(path):
            out.append((name, want, "reviewed; not fetched here (make jsrt, make midi)", False))
            continue
        with open(path, errors="replace") as fh:
            text = fh.read(FIRST_BYTES)
        got = "blessing" if re.search(BLESSING, text) else classify(text)
        out.append((name, got, os.path.relpath(path, FW), got != want))
    return out


# Third-party data checked into the platform's tree, built into its
# programs: the data, the notice its licence asks for beside it, and the
# licence that notice must be (a permissive one).
DATA = {
    "ime/data/emoji-names.tsv": ("ime/data/NOTICE.CLDR", "Unicode-3.0"),
}


def data_licenses():
    """(data, licence found, notice, bad) of each third-party data file."""
    out = []
    for data, (notice, want) in sorted(DATA.items()):
        path = os.path.join(FW, notice)
        got = "missing"
        if os.path.exists(path):
            with open(path, errors="replace") as fh:
                got = classify(fh.read())
        bad = not os.path.exists(os.path.join(FW, data)) or got != want or want not in PERMISSIVE
        out.append((data, got, notice, bad))
    return out


# The notices of third-party data the Shell embeds go onto the phone with
# it: phone-fw's PHONE_LICENSE_NOTICES names each as phone-licenses.bbclass
# reads it, by its path in the recipe's source and its md5. A Yocto build
# alone checks what it names; this also finds a notice it does not name.
FW_RECIPE = "yocto/meta-phone/recipes-phone/phone-fw/phone-fw_0.1.bb"
FW_NOTICES = "ime/data/NOTICE.*"
FW_SRC = "file://src/${GO_IMPORT}/"


def fw_notices(root=FW):
    """(notice, what is wrong or None) of each file FW_NOTICES finds and
    each the recipe names; None without yocto/ (the platform alone)."""
    if not os.path.isdir(os.path.join(root, "yocto")):
        return None
    text = ""
    if os.path.exists(os.path.join(root, FW_RECIPE)):
        with open(os.path.join(root, FW_RECIPE)) as fh:
            text = fh.read()
    named = {}
    for listed in re.findall(r'(?m)^PHONE_LICENSE_NOTICES \+?= "((?:[^"\\]|\\\n)*)"', text):
        for url in listed.replace("\\\n", " ").split():
            path, *parms = url.split(";")
            if path.startswith(FW_SRC):
                named[path[len(FW_SRC):]] = dict(p.split("=", 1) for p in parms if "=" in p).get("md5")
    found = {os.path.relpath(p, root).replace(os.sep, "/") for p in glob.glob(os.path.join(root, FW_NOTICES))}
    out = []
    for notice in sorted(found | set(named)):
        path = os.path.join(root, notice)
        got = None
        if os.path.isfile(path):
            with open(path, "rb") as fh:
                got = hashlib.md5(fh.read()).hexdigest()
        if notice not in named:
            why = (f"{notice} goes into the Shell, its notice not onto the phone: name it in {FW_RECIPE}'s "
                   f"PHONE_LICENSE_NOTICES ({FW_SRC}{notice};md5={got})")
        elif got is None:
            why = f"{FW_RECIPE}'s PHONE_LICENSE_NOTICES names {notice}, which is not in the tree"
        elif got != named[notice]:
            why = (f"{notice}'s md5 is {got}, not {named[notice] or 'none'} ({FW_RECIPE}'s PHONE_LICENSE_NOTICES): "
                   "read its new text, then name its md5")
        else:
            why = None
        out.append((notice, why))
    return out


# Third-party data written into the platform's sources by a generator
# beside it: each was reviewed, and its first lines must go on naming the
# source and the terms (a regeneration from elsewhere gets a review).
# Natural Earth puts all its data in the public domain
# (naturalearthdata.com/about/terms-of-use): no terms to keep.
GENERATED_DATA = {
    "telephonyd/src/emergency_table.hpp": ("Android's emergency number database", "Apache-2.0",
                                           (r"Android's emergency number", r"\(Apache-2\.0;")),
    "location/borders.txt": ("Natural Earth's admin-0 countries", "public domain",
                             (r"Natural Earth's admin-0 countries", r"\(public domain;")),
}
HEADER_BYTES = 1024


def renderer_dir(slot):
    return os.path.join(FW, slot)


def renderer_crates(slot="gui"):
    """name-version -> licence expression, from Cargo.lock and the local registry."""
    lock = os.path.join(renderer_dir(slot), "Cargo.lock")
    if not os.path.exists(lock):
        return {}
    with open(lock) as fh:
        pkgs = re.findall(r'\[\[package\]\]\nname = "([^"]+)"\nversion = "([^"]+)"', fh.read())
    home = os.environ.get("CARGO_HOME", os.path.expanduser("~/.cargo"))
    out = {}
    for name, ver in pkgs:
        lic = ""
        if name in ("phone-gui", "phone-paint"):
            src = [os.path.join(renderer_dir(slot), "Cargo.toml")]
        else:
            src = glob.glob(os.path.join(home, "registry", "src", "*", f"{name}-{ver}", "Cargo.toml"))
        for toml in src[:1]:
            with open(toml, errors="replace") as fh:
                m = re.search(r'^license\s*=\s*"([^"]+)"', fh.read(), re.M)
            lic = m.group(1) if m else "(licence file)"
        out[f"{name}-{ver}"] = lic
    return out


def main():
    bad = False
    with open(os.path.join(FW, "LICENSE")) as fh:
        own = classify(fh.read())
    print(f"platform (fw/LICENSE): {own}")
    if own != "Apache-2.0":
        print("  FAIL: the platform must be Apache-2.0")
        bad = True

    counts = {}
    for mod, ver in go_modules():
        lic, where = module_license(mod)
        if lic == "unknown" and mod in REVIEWED:
            lic, why = REVIEWED[mod]
            print(f"  reviewed: {mod} {ver} is {lic} ({why})")
        counts[lic] = counts.get(lic, 0) + 1
        if lic in PERMISSIVE:
            continue
        if lic in WEAK:
            print(f"  note: {mod} {ver} is {lic} (file-level copyleft; keep it unmodified)")
            continue
        print(f"  FAIL: {mod} {ver} is {lic}" + (f" ({where})" if where else " (no licence file found)"))
        bad = True
    print("platform Go dependencies: " + ", ".join(f"{n} {k}" for k, n in sorted(counts.items())))

    # SQLite's "blessing" dedicates it to the public domain: no licence
    # terms to keep, permissive for D7.
    for name, lic, where, failed in runtime_c_deps():
        print(f"fetched C dependency {name}: {lic} ({where})")
        if failed:
            print(f"  FAIL: {name} is not the reviewed licence, or a fetch the review does not name")
            bad = True

    for data, lic, notice, failed in data_licenses():
        print(f"third-party data {data}: {lic} ({notice})")
        if failed:
            print(f"  FAIL: {data} or its notice is missing, or the notice is not {DATA[data][1]}")
            bad = True

    notices = fw_notices()
    if notices is None:
        print("phone-fw's recipe: not in this tree (the platform repository alone), skipped")
    else:
        print(f"third-party notices on the phone ({FW_RECIPE}'s PHONE_LICENSE_NOTICES): "
              + (", ".join(n for n, _ in notices) or "none"))
        for _, why in notices:
            if why:
                print(f"  FAIL: {why}")
                bad = True

    for path, (name, lic, says) in GENERATED_DATA.items():
        try:
            with open(os.path.join(FW, path), encoding="utf-8", errors="replace") as fh:
                head = fh.read(HEADER_BYTES)
        except FileNotFoundError:
            head = None
        print(f"bundled data {name}: {lic} ({path})")
        if head is None or not all(re.search(s, head) for s in says):
            print(f"  FAIL: {path} does not say it is {name}'s, {lic}")
            bad = True

    # phone-gui is GPL-3.0-only (D10): each of its crates needs an option
    # the GPL-3.0 can take, a permissive licence or the GPL-3.0 itself.
    if not os.path.isdir(os.path.join(FW, "gui")):
        print("phone-gui: not in this tree (the platform repository alone), skipped")
        print("LICENSE-CHECK: " + ("FAIL" if bad else "PASS"))
        return 1 if bad else 0
    with open(os.path.join(FW, "gui", "Cargo.toml")) as fh:
        expr = re.search(r'^license\s*=\s*"([^"]+)"', fh.read(), re.M)
    expr = expr.group(1) if expr else ""
    print(f"phone-gui (gui/Cargo.toml): {expr}")
    if expr != "GPL-3.0-only":
        print("  FAIL: phone-gui is GPL-3.0-only")
        bad = True
    crates = renderer_crates()
    if crates:
        known = {n: l for n, l in crates.items() if l}
        gpl = sorted(n for n, l in known.items() if not permissive_option(l) and GPL3 in l)
        blocked = sorted(n for n, l in known.items()
                         if not n.startswith("phone-gui-") and not permissive_option(l) and GPL3 not in l)
        print(f"phone-gui crates: {len(crates)} in Cargo.lock, licence read for {len(known)} "
              f"(the rest are for other platforms and not fetched here); "
              f"GPL-3.0 (Slint): {len(gpl)}; neither permissive nor GPL-3.0: {len(blocked)}")
        for n in blocked:
            print(f"  FAIL: {n} is {known[n]}")
        bad = bad or bool(blocked)

    # phone-paint is Apache-2.0 and in every image: every dependency needs a
    # permissive option, read from the sources `cargo fetch` brought for all
    # platforms (make test), so none is skipped.
    paint = renderer_crates("paint")
    if paint:
        blocked = sorted(n for n, l in paint.items() if not n.startswith("phone-paint-") and not permissive_option(l))
        print(f"own renderer (paint/): {len(paint)} crates, licence read for {sum(1 for l in paint.values() if l)}; "
              f"without a permissive option: {len(blocked)}")
        for n in blocked:
            print(f"  FAIL: {n} is {paint[n] or 'unknown'}")
        bad = bad or bool(blocked)

    # The native-module crate (sdk/rust/kario-native) goes into apps' code:
    # Apache-2.0 like the platform, and whatever it ever depends on needs a
    # permissive option (today it depends on nothing).
    sdk = os.path.join(FW, "sdk", "rust", "kario-native")
    if os.path.isdir(sdk):
        with open(os.path.join(sdk, "Cargo.toml")) as fh:
            m = re.search(r'^license\s*=\s*"([^"]+)"', fh.read(), re.M)
        own = m.group(1) if m else ""
        deps = {n: l for n, l in renderer_crates(os.path.join("sdk", "rust", "kario-native")).items() if not n.startswith("kario-native-")}
        blocked = sorted(n for n, l in deps.items() if not permissive_option(l))
        print(f"native-module crate (sdk/rust/kario-native): {own}, {len(deps)} dependencies, without a permissive option: {len(blocked)}")
        if own != "Apache-2.0":
            print("  FAIL: the crate is Apache-2.0")
            bad = True
        for n in blocked:
            print(f"  FAIL: {n} is {deps[n] or 'unknown'}")
        bad = bad or bool(blocked)

    print("LICENSE-CHECK: " + ("FAIL" if bad else "PASS"))
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
