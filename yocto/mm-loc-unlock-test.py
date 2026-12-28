#!/usr/bin/env python3
"""Test ModemManager's unlock of the location engine at modem start with the
layer's patches (meta-phone's modemmanager append), on the build machine.

Takes src/mm-shared-qmi.c of the ModemManager release the image builds,
applies that file's part of each patch the append lists, in its order and
without fuzz as do_patch does, cuts loc_unlock_location_engine_ready (0011,
0023, 0024) out of it and builds it with AddressSanitizer around
mm-loc-unlock-test.c, which answers its engine lock request not at all (the
transport failed: a use after free and a double free without 0024), with the
engine unlocked, refused, and refused for want of permission (an error never
freed without 0024). --without NNNN leaves out the patch whose name starts
with NNNN, so --without 0024 fails.

    mm-loc-unlock-test.py [--without NNNN] [mm-shared-qmi.c] [cc]

Without a file it takes build/mm-shared-qmi-VERSION.c, and downloads it from
ModemManager's repository into build/ when there is none.
"""
import hashlib
import os
import re
import shutil
import subprocess
import sys
import tempfile
import urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(HERE)
APPEND_DIR = os.path.join(HERE, "meta-phone", "recipes-connectivity", "modemmanager")
APPEND = os.path.join(APPEND_DIR, "modemmanager_1.24.%.bbappend")
HARNESS = os.path.join(HERE, "mm-loc-unlock-test.c")
# meta-oe's modemmanager_1.24.2.bb at the commit the kas files pin builds the
# tag 1.24.2 (f2b9ab1a); the file as it is there.
VERSION = "1.24.2"
SHA256 = "acd4d08cd3cfe85ca650c35521a3406cd3de097b140c9d51d69946aee25f5c5b"
SOURCE = "src/mm-shared-qmi.c"
URL = f"https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/raw/{VERSION}/{SOURCE}"
FUNCTION = re.compile(r"^static void\nloc_unlock_location_engine_ready \(.*?^\}\n", re.M | re.S)
SCENARIOS = ["transport", "unlocked", "refused", "no-permission"]


def patches():
    """The patches the append adds, in its order."""
    with open(APPEND) as f:
        text = f.read()
    return [os.path.join(APPEND_DIR, "files", p) for p in re.findall(r"file://([^\s\"\\]+\.patch)", text)]


def part(patch):
    """The part of patch that changes SOURCE ("" when none)."""
    with open(patch) as f:
        sections = re.split(r"(?m)^(?=diff --git )", f.read())
    return "".join(s for s in sections if s.startswith(f"diff --git a/{SOURCE} b/{SOURCE}\n"))


def source(given):
    if given:
        return given
    path = os.path.join(REPO, "build", f"mm-shared-qmi-{VERSION}.c")
    if not os.path.exists(path):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        print(f"downloading {URL}")
        urllib.request.urlretrieve(URL, path + ".part")
        os.rename(path + ".part", path)
    return path


def main():
    args = sys.argv[1:]
    without = None
    if "--without" in args:
        i = args.index("--without")
        without = args[i + 1]
        del args[i:i + 2]
    src = source(next((a for a in args if a.endswith(".c")), None))
    cc = next((a for a in args if not a.endswith(".c")), os.environ.get("CC", "cc"))
    with open(src, "rb") as f:
        if hashlib.sha256(f.read()).hexdigest() != SHA256:
            sys.exit(f"{src}: not {SOURCE} of ModemManager {VERSION} (sha256)")
    with tempfile.TemporaryDirectory() as tmp:
        tree = os.path.join(tmp, "ModemManager")
        os.makedirs(os.path.join(tree, "src"))
        shutil.copy(src, os.path.join(tree, SOURCE))
        left_out = []
        for p in patches():
            name = os.path.basename(p)
            if without and name.startswith(without):
                left_out.append(name)
                continue
            diff = part(p)
            if diff:
                if subprocess.run(["patch", "-s", "-p1", "-F0", "-d", tree], input=diff, text=True).returncode:
                    sys.exit(f"{name} does not apply to {SOURCE} without fuzz")
                print(f"applied {name}")
        if without and not left_out:
            sys.exit(f"--without {without}: the append has no such patch")
        with open(os.path.join(tree, SOURCE)) as f:
            m = FUNCTION.search(f.read())
        if not m:
            sys.exit(f"{SOURCE} with the patches has no loc_unlock_location_engine_ready")
        with open(os.path.join(tmp, "loc-unlock.c"), "w") as f:
            f.write(m.group(0))
        exe = os.path.join(tmp, "mm-loc-unlock-test")
        # The stand-ins are for the function with and without each patch.
        subprocess.run([cc, "-g", "-O1", "-fsanitize=address", "-fno-omit-frame-pointer", "-Wall", "-Werror",
                        "-Wno-unused-function", "-I", tmp, "-o", exe, HARNESS], check=True)
        failed = []
        env = dict(os.environ, ASAN_OPTIONS="detect_leaks=0")
        for s in SCENARIOS:
            r = subprocess.run([exe, s], capture_output=True, text=True, env=env, timeout=60)
            if r.returncode != 0:
                failed.append(s)
                err = [l for l in r.stderr.splitlines() if "ERROR: AddressSanitizer" in l or re.match(r"\s+#[0-3] ", l)]
                print(f"FAIL {s}: exit {r.returncode}\n  " + "\n  ".join(r.stdout.strip().splitlines() + err[:5]))
            else:
                print("ok   " + "\n     ".join(r.stdout.strip().splitlines()))
    what = f"without {' '.join(left_out)}" if left_out else "with the layer patches"
    if failed:
        sys.exit(f"loc_unlock_location_engine_ready ({what}): {' '.join(failed)} failed")
    print(f"loc_unlock_location_engine_ready {what}: {len(SCENARIOS)} scenarios ok")


if __name__ == "__main__":
    if shutil.which("patch") is None:
        sys.exit("mm-loc-unlock-test.py needs patch")
    main()
