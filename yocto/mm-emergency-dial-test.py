#!/usr/bin/env python3
"""Test how ModemManager dials on a QMI modem with the layer's patches
(meta-phone's modemmanager append), on the build machine: which calls go
with Dial Call's call type emergency.

Takes src/mm-call-qmi.c and src/mm-iface-modem-voice.c of the ModemManager
release the image builds, applies each file's part of each patch the append
lists, in its order and without fuzz as do_patch does, cuts the dial and
Dial Call's answer out of the first and the emergency numbers
(authorize_outgoing_call, 0017's file) out of the second, and builds them
with AddressSanitizer around mm-emergency-dial-test.c, which starts calls on
a modem registered or not, with or without a SIM, and answers each Dial Call
as the scenario says. --without NNNN leaves out the patch whose name starts
with NNNN, so --without 0042 fails.

    mm-emergency-dial-test.py [--without NNNN] [cc]

The two files are build/mm-call-qmi-VERSION.c and
build/mm-iface-modem-voice-VERSION.c, downloaded from ModemManager's
repository into build/ when they are not there.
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
HARNESS = os.path.join(HERE, "mm-emergency-dial-test.c")
# meta-oe's modemmanager_1.24.2.bb at the commit the kas files pin builds the
# tag 1.24.2 (f2b9ab1a); the files as they are there, each with the functions
# the harness builds and those only some patches add.
VERSION = "1.24.2"
SOURCES = [
    ("src/mm-iface-modem-voice.c", "4e1b97e311c69df10afcb821095c7fa479a1e96a1b46bf2bc60180c6d9d7f05e",
     ["listed_emergency_number", "mm_iface_modem_voice_authorize_outgoing_call"], []),
    ("src/mm-call-qmi.c", "95245347556443e62cbe6daf78353c458c948dbe95f45ac98970a2f25e2da969",
     ["voice_dial_call_ready", "call_start"], ["dial_as_emergency_call", "voice_dial_call"]),
]
URL = "https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/raw/{version}/{source}"
SCENARIOS = ["112-not-registered", "112-registered", "listed-not-registered", "listed-registered",
             "longer-than-listed", "ending-in-listed", "sim-ecc", "no-sim-number", "no-sim-number-sim-in",
             "no-file", "call-type-refused", "both-refused", "transport-error", "normal-call-refused",
             "hung-up-before-refusal"]


def patches():
    """The patches the append adds, in its order."""
    with open(APPEND) as f:
        text = f.read()
    return [os.path.join(APPEND_DIR, "files", p) for p in re.findall(r"file://([^\s\"\\]+\.patch)", text)]


def part(patch, source):
    """The part of patch that changes source ("" when none)."""
    with open(patch) as f:
        sections = re.split(r"(?m)^(?=diff --git )", f.read())
    return "".join(s for s in sections if s.startswith(f"diff --git a/{source} b/{source}\n"))


def fetch(source):
    name = os.path.basename(source)[:-2]
    path = os.path.join(REPO, "build", f"{name}-{VERSION}.c")
    if not os.path.exists(path):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        url = URL.format(version=VERSION, source=source)
        print(f"downloading {url}")
        urllib.request.urlretrieve(url, path + ".part")
        os.rename(path + ".part", path)
    return path


def cut(text, source, functions, optional):
    """The functions the harness builds and their declarations, in the source's order."""
    found = []
    for name in functions + optional:
        m = re.search(r"^(?:static )?\w+\n" + name + r" \(.*?^\}\n", text, re.M | re.S)
        if not m:
            if name in optional:
                continue
            sys.exit(f"{source} with the patches has no {name}")
        found.append((m.start(), m.group(0)))
        for d in re.finditer(r"^static \w+ " + name + r" \([^;{]*\);\n", text, re.M):
            found.append((d.start(), d.group(0)))
    return "\n".join(code for _, code in sorted(found))


def main():
    args = sys.argv[1:]
    without = None
    if "--without" in args:
        i = args.index("--without")
        without = args[i + 1]
        del args[i:i + 2]
    cc = args[0] if args else os.environ.get("CC", "cc")
    with tempfile.TemporaryDirectory() as tmp:
        tree = os.path.join(tmp, "ModemManager")
        os.makedirs(os.path.join(tree, "src"))
        for source, sha256, _, _ in SOURCES:
            path = fetch(source)
            with open(path, "rb") as f:
                if hashlib.sha256(f.read()).hexdigest() != sha256:
                    sys.exit(f"{path}: not {source} of ModemManager {VERSION} (sha256)")
            shutil.copy(path, os.path.join(tree, source))
        left_out = []
        for p in patches():
            name = os.path.basename(p)
            if without and name.startswith(without):
                left_out.append(name)
                continue
            for source, _, _, _ in SOURCES:
                diff = part(p, source)
                if diff:
                    if subprocess.run(["patch", "-s", "-p1", "-F0", "-d", tree], input=diff, text=True).returncode:
                        sys.exit(f"{name} does not apply to {source} without fuzz")
                    print(f"applied {name} to {source}")
        if without and not left_out:
            sys.exit(f"--without {without}: the append has no such patch")
        code = []
        for source, _, functions, optional in SOURCES:
            with open(os.path.join(tree, source)) as f:
                code.append(cut(f.read(), source, functions, optional))
        with open(os.path.join(tmp, "dial.c"), "w") as f:
            f.write("\n".join(code))
        exe = os.path.join(tmp, "mm-emergency-dial-test")
        # Without a patch some stand-ins go unused.
        subprocess.run([cc, "-g", "-O1", "-fsanitize=address", "-fno-omit-frame-pointer", "-Wall", "-Werror",
                        "-Wno-unused-function", "-I", tmp, "-o", exe, HARNESS], check=True)
        failed = []
        # What telephonyd writes in France; a scenario without it names a file that is not there.
        listing = os.path.join(tmp, "emergency-numbers")
        with open(listing, "w") as f:
            f.write("112\n911\n15\n17\n18\n")
        # The harness counts the references, messages and errors it hands out and checks they came back.
        env = dict(os.environ, ASAN_OPTIONS="detect_leaks=0", DIAL_TEST_LIST=listing)
        for s in SCENARIOS:
            r = subprocess.run([exe, s], capture_output=True, text=True, env=env, timeout=60)
            if r.returncode != 0:
                failed.append(s)
                err = [l for l in r.stderr.splitlines() if "ERROR: " in l or re.match(r"\s+#[0-3] ", l)]
                print(f"FAIL {s}: exit {r.returncode}\n  " + "\n  ".join(r.stdout.rstrip().splitlines() + err[:5]))
            else:
                print("ok   " + "\n     ".join(r.stdout.strip().splitlines()))
    what = f"without {' '.join(left_out)}" if left_out else "with the layer patches"
    if failed:
        sys.exit(f"emergency dial ({what}): {' '.join(failed)} failed")
    print(f"emergency dial {what}: {len(SCENARIOS)} scenarios ok")


if __name__ == "__main__":
    if shutil.which("patch") is None:
        sys.exit("mm-emergency-dial-test.py needs patch")
    main()
