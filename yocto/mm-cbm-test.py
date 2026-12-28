#!/usr/bin/env python3
"""Test ModemManager's cell broadcast receive path on QMI modems with the
layer's patches (meta-phone's modemmanager append), on the build machine.

Takes src/mm-broadband-modem-qmi.c of the ModemManager release the image
builds, applies that file's part of each patch the append lists, in its
order and without fuzz as do_patch does, cuts the WMS event report handlers
of Messaging and of the CellBroadcast interface (0032 to 0037), their
acknowledgements and reads, the load and the setting of the channels and
the activation at enable out of it and builds them with AddressSanitizer
around mm-cbm-test.c, which plays the modem: pages and messages handed
over, each taken and acknowledged once by its own interface, over IMS for a
message that came so (0039, after 0013), a page that does not parse said as
a warning, the channels' load ended on each answer (0040), and channels set
on an enabled modem activated again, the call failing with the modem's
error when it refuses (0041). --without NNNN leaves out the patch whose
name starts with NNNN, so --without 0039, 0040 and 0041 fail.

    mm-cbm-test.py [--without NNNN] [mm-broadband-modem-qmi.c] [cc]

Without a file it takes build/mm-broadband-modem-qmi-VERSION.c, and
downloads it from ModemManager's repository into build/ when there is none.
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
HARNESS = os.path.join(HERE, "mm-cbm-test.c")
# meta-oe's modemmanager_1.24.2.bb at the commit the kas files pin builds the
# tag 1.24.2 (f2b9ab1a); the file as it is there.
VERSION = "1.24.2"
SHA256 = "486cb89e5b72231a9a9c1fbd2605d2868c4ac0fafd7816489a4f4e12441bfc34"
SOURCE = "src/mm-broadband-modem-qmi.c"
URL = f"https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/raw/{VERSION}/{SOURCE}"
# In the source's order.
FUNCTIONS = ["add_new_read_sms_part", "indication_raw_read_context_free", "wms_indication_raw_read_ready",
             "wms_send_ack_ready", "messaging_event_report_indication_cb", "cbs_indication_raw_read_context_free",
             "add_new_read_cbm_part", "cbs_wms_indication_raw_read_ready", "cbs_wms_send_ack_ready",
             "cell_broadcast_event_report_indication_cb", "cell_broadcast_load_channels_finish",
             "cell_broadcast_get_broadcast_config_ready", "cell_broadcast_enable_unsolicited_events_finish",
             "cell_broadcast_set_broadcast_activation_ready", "cell_broadcast_enable_unsolicited_events",
             "cell_broadcast_set_channels_finish", "cell_broadcast_set_broadcast_config_ready",
             "cell_broadcast_set_channels"]
TYPES = ["IndicationRawReadContext", "CbsIndicationRawReadContext"]
SCENARIOS = ["broadcast", "broadcast-unparsable", "message-ims", "channels", "channels-refused", "channels-none",
             "channels-reversed", "channels-enabled", "channels-activation-refused", "channels-disabled",
             "channels-config-refused"]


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
    path = os.path.join(REPO, "build", f"mm-broadband-modem-qmi-{VERSION}.c")
    if not os.path.exists(path):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        print(f"downloading {URL}")
        urllib.request.urlretrieve(URL, path + ".part")
        os.rename(path + ".part", path)
    return path


def cut(text):
    """The types and functions the harness builds, in the source's order."""
    found = []
    for t in TYPES:
        m = re.search(r"^typedef struct \{\n(?:[^}].*\n)*?\} " + t + r";\n", text, re.M)
        if not m:
            sys.exit(f"{SOURCE} with the patches has no {t}")
        found.append((m.start(), m.group(0)))
    for name in FUNCTIONS:
        m = re.search(r"^static \w+ ?\*?\n" + name + r" \(.*?^\}\n", text, re.M | re.S)
        if not m:
            sys.exit(f"{SOURCE} with the patches has no {name}")
        found.append((m.start(), m.group(0)))
    return "\n".join(code for _, code in sorted(found))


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
            code = cut(f.read())
        with open(os.path.join(tmp, "cbm.c"), "w") as f:
            f.write(code)
        exe = os.path.join(tmp, "mm-cbm-test")
        # Without a patch some stand-ins go unused.
        subprocess.run([cc, "-g", "-O1", "-fsanitize=address", "-fno-omit-frame-pointer", "-Wall", "-Werror",
                        "-Wno-unused-function", "-I", tmp, "-o", exe, HARNESS], check=True)
        failed = []
        # The harness counts what it hands out and checks it all came back.
        env = dict(os.environ, ASAN_OPTIONS="detect_leaks=0")
        for s in SCENARIOS:
            r = subprocess.run([exe, s], capture_output=True, text=True, env=env, timeout=60)
            if r.returncode != 0:
                failed.append(s)
                err = [l for l in r.stderr.splitlines() if "ERROR: " in l or re.match(r"\s+#[0-3] ", l)]
                print(f"FAIL {s}: exit {r.returncode}\n  " + "\n  ".join(r.stdout.strip().splitlines() + err[:5]))
            else:
                print("ok   " + "\n     ".join(r.stdout.strip().splitlines()))
    what = f"without {' '.join(left_out)}" if left_out else "with the layer patches"
    if failed:
        sys.exit(f"cell broadcast receive ({what}): {' '.join(failed)} failed")
    print(f"cell broadcast receive {what}: {len(SCENARIOS)} scenarios ok")


if __name__ == "__main__":
    if shutil.which("patch") is None:
        sys.exit("mm-cbm-test.py needs patch")
    main()
