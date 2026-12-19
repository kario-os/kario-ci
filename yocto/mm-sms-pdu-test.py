#!/usr/bin/env python3
"""Test the PDUs ModemManager makes of a text the phone sends, with the
layer's patches (meta-phone's modemmanager append) and the converters the
image's glibc has, on the build machine (report 018 §4.4: every Chinese text
from the 6T arrived empty).

Takes ModemManager's own files for SMS parts and character sets of the
release the image builds, applies each patch the append lists, in its order
and without fuzz as do_patch does, cuts MMBaseSms's making of the parts out
of src/mm-base-sms.c and builds them with AddressSanitizer around
mm-sms-pdu-test.c, whose iconv_open has glibc's built-in converters and the
UTF-16 gconv module when the append makes ModemManager depend on
glibc-gconv-utf-16. Then checks the bytes of the submit PDUs the modem is
given (3GPP TS 23.040) and what a phone shows of them: English in GSM 7-bit;
short Chinese, Chinese mixed with ASCII and an emoji in UCS-2 (DCS 0x08);
Chinese over 70 characters in parts of 67 with a concatenation header, one
message at the far end; an emoji whole in one part where the part ends.
Without the module a text that needs UCS-2 is refused, not sent empty, and
English still goes; a Chinese text received is read. --without NNNN leaves
out the patch whose name starts with NNNN, --without glibc-gconv-utf-16 the
module: either fails.

    mm-sms-pdu-test.py [--without NNNN|glibc-gconv-utf-16]... [DIR] [cc]

DIR holds the files (src/..., include/...) of ModemManager VERSION; without
it they are taken from build/mm-sms-VERSION/, downloaded from ModemManager's
repository when not there.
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
HARNESS = os.path.join(HERE, "mm-sms-pdu-test.c")
# meta-oe's modemmanager_1.24.2.bb at the commit the kas files pin builds the
# tag 1.24.2 (f2b9ab1a); the files as they are there.
VERSION = "1.24.2"
FILES = {
    "include/ModemManager-enums.h": "568eaede6368ab5500b056f57dbc8270315bd9241bbfe620c83590888dbfd1d7",
    "include/ModemManager-errors.h": "7db71daef567dca984a0f0ca7027c8623a981200842a35e7e9b841c78e891ed9",
    "src/mm-base-sms.c": "cc56df8cb23a35b593a1561bd0ac3ed8a028be36e46991b42c2ea3833ee781ef",
    "src/mm-charsets.c": "24c0874d520c5a037fc5f869b05fcf7a44554ae97b7b590350205415c31ffc57",
    "src/mm-charsets.h": "38d307554a8486d682b95c863df6d03f6502588e614002d4bee2a8c1d64b3822",
    "src/mm-sms-part-3gpp.c": "7f7f74986723846a4cd8cbe738582277ba097bd36ff729fb6e9455c5f8db3675",
    "src/mm-sms-part-3gpp.h": "1b4150622b2bd00c04ff46bc78fd8f3476bc153b5b5f1d66f404a7cbde6ff86d",
    "src/mm-sms-part.c": "e9c2ce98c1e8e469f168e67466f6a6a77c43ddd933100b4919ff5e8c7a4b3e40",
    "src/mm-sms-part.h": "abe4afb005a0f20c9d3edae71155e1d8f0de9c80778975b4f5beb0ef89c9d127",
}
URL = "https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/raw/{}/{}"
COMPILED = ["src/mm-charsets.c", "src/mm-sms-part.c", "src/mm-sms-part-3gpp.c"]
# prepare_sms_to_be_sent calls generate_submit_pdus, which the harness gives
# as its 3GPP branch.
CUT = ["get_validity_relative", "generate_3gpp_submit_pdus", "prepare_sms_to_be_sent"]
MODULE = "glibc-gconv-utf-16"
# What the files include from the rest of ModemManager and libmm-glib (the
# harness defines the functions).
STANDINS = {
    "config.h": "",
    "ModemManager-names.h": "",
    "ModemManager.h": """#ifndef _MODEM_MANAGER_H_
#define _MODEM_MANAGER_H_
#define __MODEM_MANAGER_H_INSIDE__
#include <ModemManager-enums.h>
#include <ModemManager-errors.h>
#undef __MODEM_MANAGER_H_INSIDE__
#endif
""",
    "libmm-glib.h": """#ifndef MM_TEST_LIBMM_GLIB_H
#define MM_TEST_LIBMM_GLIB_H
#include <glib.h>
#include <ModemManager.h>
#define MM_CORE_ERROR (g_quark_from_static_string ("mm-core-error-quark"))
#define MM_MESSAGE_ERROR (g_quark_from_static_string ("mm-message-error-quark"))
guint8 *mm_utils_hexstr2bin (const gchar *hex, gssize len, gsize *out_len, GError **error);
gchar *mm_utils_bin2hexstr (const guint8 *bin, gsize len);
gchar *mm_new_iso8601_time (guint year, guint month, guint day, guint hour, guint minute, guint second,
                            gboolean have_offset, gint offset_minutes, GError **error);
const gchar *mm_sms_pdu_type_get_string (MMSmsPduType val);
#endif
""",
    "mm-common-helpers.h": "#include <libmm-glib.h>\n",
    "mm-helper-enums-types.h": '#include "mm-sms-part.h"\nconst gchar *mm_sms_encoding_get_string (MMSmsEncoding val);\n',
    "mm-log.h": """#ifndef MM_TEST_LOG_H
#define MM_TEST_LOG_H
#include <glib.h>
void mm_test_dbg (gpointer obj, const gchar *fmt, ...) G_GNUC_PRINTF (2, 3);
#define mm_obj_dbg(obj, ...) mm_test_dbg ((gpointer) (obj), __VA_ARGS__)
#endif
""",
}

NUMBER = "+8613700000000"
ENGLISH = "Running late, see you at 7."
CHINESE = "\u4f60\u597d"
MIXED = "\u665a\u4e0a7\u70b9 KTV, ok?"
LONG = "".join(chr(0x4E00 + i) for i in range(100))
EMOJI = "OK\U0001F44D"
# 66 characters, then one that needs a surrogate pair: 68 units, past the 67
# of a part.
EMOJI_EDGE = LONG[:66] + "\U0001F600" + LONG[66:76]
# Characters with the same code in the GSM 7-bit default alphabet as in ASCII.
GSM_SAME = set("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789 !\"#%&'()*+,-./:;<=>?")


class Failed(Exception):
    pass


def patches():
    """The patches the append adds, in its order."""
    with open(APPEND) as f:
        text = f.read()
    return [os.path.join(APPEND_DIR, "files", p) for p in re.findall(r"file://([^\s\"\\]+\.patch)", text)]


def rdepends():
    """The packages the append makes ModemManager depend on at run time."""
    with open(APPEND) as f:
        text = f.read()
    deps = []
    for overrides, value in re.findall(r'^RDEPENDS:\$\{PN\}((?::[\w-]+)*)\s*(?:\+|\.)?=\s*"([^"]*)"', text, re.M):
        if "remove" not in overrides.split(":"):
            deps += value.split()
    return deps


def part(patch):
    """The part of patch that changes FILES ("" when none)."""
    with open(patch) as f:
        sections = re.split(r"(?m)^(?=diff --git )", f.read())
    return "".join(s for s in sections if any(s.startswith(f"diff --git a/{p} b/{p}\n") for p in FILES))


def sources(given):
    base = given or os.path.join(REPO, "build", f"mm-sms-{VERSION}")
    for path, sha in FILES.items():
        full = os.path.join(base, path)
        if not os.path.exists(full):
            if given:
                sys.exit(f"{full}: no such file")
            os.makedirs(os.path.dirname(full), exist_ok=True)
            print(f"downloading {URL.format(VERSION, path)}")
            urllib.request.urlretrieve(URL.format(VERSION, path), full + ".part")
            os.rename(full + ".part", full)
        with open(full, "rb") as f:
            if hashlib.sha256(f.read()).hexdigest() != sha:
                sys.exit(f"{full}: not {path} of ModemManager {VERSION} (sha256)")
    return base


def address(number):
    digits = number.lstrip("+")
    bcd = digits + "F" * (len(digits) % 2)
    swapped = "".join(bcd[i + 1] + bcd[i] for i in range(0, len(bcd), 2))
    return bytes([len(digits), 0x91 if number.startswith("+") else 0x81]) + bytes.fromhex(swapped)


def gsm7(text):
    assert set(text) <= GSM_SAME, text
    bits = sum(ord(c) << (7 * k) for k, c in enumerate(text))
    return bits.to_bytes((7 * len(text) + 7) // 8, "little")


def ucs2(text):
    return text.encode("utf-16-be")


def submit(first, dcs, ud, udh=b"", udl=None):
    """A submit PDU as ModemManager makes it for NUMBER: no SMSC (the modem's
    default), TP-MR 0 (the modem's to set), TP-PID 0, no validity period."""
    udl = len(udh) + len(ud) if udl is None else udl
    return bytes([0x00, first, 0x00]) + address(NUMBER) + bytes([0x00, dcs, udl]) + udh + ud


def read_submit(pdu):
    """(TP-DCS, UDL, concatenation (reference, parts, part) or None, text)."""
    i = 1 + pdu[0]
    first = pdu[i]
    if first & 0x03 != 0x01:
        raise Failed(f"not a submit PDU: {pdu.hex().upper()}")
    i += 2
    i += 2 + (pdu[i] + 1) // 2
    dcs = pdu[i + 1]
    i += 2
    i += {0: 0, 2: 1}.get((first >> 3) & 3, 7)
    udl, ud = pdu[i], pdu[i + 1:]
    head, concat = 0, None
    if first & 0x40:
        head = 1 + ud[0]
        j = 1
        while j < head:
            if ud[j] == 0x00 and ud[j + 1] == 3:
                concat = tuple(ud[j + 2:j + 5])
            j += 2 + ud[j + 1]
    if dcs & 0x0C == 0x08:
        if udl != len(ud):
            raise Failed(f"UDL {udl} with {len(ud)} octets of user data")
        try:
            text = ud[head:].decode("utf-16-be")
        except UnicodeDecodeError as e:
            raise Failed(f"user data is not UTF-16 ({e}): {ud.hex().upper()}")
    elif dcs & 0x0C == 0x00:
        bits = int.from_bytes(ud, "little")
        text = "".join(chr((bits >> (7 * k)) & 0x7F) for k in range((head * 8 + 6) // 7, udl))
    else:
        raise Failed(f"DCS {dcs:02X}")
    return dcs, udl, concat, text


def shown(pdus):
    """The messages a phone shows for these PDUs: parts with one reference put
    together in their order."""
    out, parts = [], {}
    for pdu in pdus:
        _, _, concat, text = read_submit(pdu)
        if concat:
            parts.setdefault(concat[:2], {})[concat[2]] = text
        else:
            out.append(text)
    for (ref, total), got in parts.items():
        if sorted(got) != list(range(1, total + 1)):
            raise Failed(f"message {ref}: parts {sorted(got)} of {total}")
        out.append("".join(got[n] for n in sorted(got)))
    return out


def described(pdus):
    out = []
    for pdu in pdus:
        try:
            dcs, udl, concat, text = read_submit(pdu)
            out.append(f"{pdu.hex().upper()} (DCS {dcs:02X}, UDL {udl}{f', part {concat[2]} of {concat[1]}' if concat else ''}, "
                       f"text {ascii(text)})")
        except Failed as e:
            out.append(f"{pdu.hex().upper()} ({e})")
    return "; ".join(out) or "no PDU"


def sent(rc, out):
    if rc != 0:
        raise Failed(f"refused (exit {rc}): {' '.join(out) or 'nothing said'}")
    return [bytes.fromhex(line.split()[1]) for line in out if line.startswith("pdu ")]


def one(text, dcs, ud, udl=None):
    def check(rc, out):
        pdus = sent(rc, out)
        want = submit(0x21, dcs, ud, udl=udl)
        if pdus != [want]:
            raise Failed(f"sent {described(pdus)}; want {described([want])}")
        if shown(pdus) != [text]:
            raise Failed(f"the far end shows {ascii(shown(pdus))}")
        return pdus[0].hex().upper()
    return check


def parts(text, lengths):
    """Text in parts of lengths characters, the last asking for the delivery
    report, all with one reference."""
    def check(rc, out):
        pdus = sent(rc, out)
        concat = read_submit(pdus[0])[2] if pdus else None
        ref = concat[0] if concat else 0
        if not 1 <= ref <= 254:
            raise Failed(f"no concatenation reference: sent {described(pdus)}")
        want, at = [], 0
        for n, length in enumerate(lengths, 1):
            udh = bytes([0x05, 0x00, 0x03, ref, len(lengths), n])
            want.append(submit(0x41 | (0x20 if n == len(lengths) else 0), 0x08, ucs2(text[at:at + length]), udh))
            at += length
        if pdus != want:
            raise Failed(f"sent {described(pdus)}; want {described(want)}")
        if shown(pdus) != [text]:
            raise Failed(f"the far end shows {ascii(shown(pdus))}")
        return " ".join(p.hex().upper() for p in pdus)
    return check


def refused(rc, out):
    errors = [line for line in out if line.startswith("error ")]
    if rc == 2 and errors and "UTF-16" in errors[0] and not any(line.startswith("pdu ") for line in out):
        return errors[0]
    raise Failed(f"not refused (exit {rc}): sent {described(sent(rc, out))}")


DELIVERED = (bytes([0x00, 0x04]) + address(NUMBER) + bytes([0x00, 0x08]) + bytes.fromhex("62214121435023")
             + bytes([len(ucs2(CHINESE))]) + ucs2(CHINESE))


def received(rc, out):
    texts = [bytes.fromhex(line.split()[1]).decode("utf-8") for line in out if line.startswith("text ")]
    if rc != 0 or texts != [CHINESE]:
        raise Failed(f"read {ascii(texts)} (exit {rc}: {' '.join(out)})")
    return ascii(texts[0])


def cases(image):
    """(name, the C library's converters, harness arguments, check); image is
    those of the image."""
    return [
        ("english", image, ["submit", NUMBER, ENGLISH], one(ENGLISH, 0x00, gsm7(ENGLISH), udl=len(ENGLISH))),
        ("chinese", image, ["submit", NUMBER, CHINESE], one(CHINESE, 0x08, ucs2(CHINESE))),
        ("mixed", image, ["submit", NUMBER, MIXED], one(MIXED, 0x08, ucs2(MIXED))),
        ("chinese-over-70", image, ["submit", NUMBER, LONG], parts(LONG, [67, 33])),
        ("emoji", image, ["submit", NUMBER, EMOJI], one(EMOJI, 0x08, ucs2(EMOJI))),
        ("emoji-at-a-part-end", image, ["submit", NUMBER, EMOJI_EDGE], parts(EMOJI_EDGE, [66, 11])),
        ("chinese-received", image, ["deliver", DELIVERED.hex().upper()], received),
        ("no-utf16-refused", "builtin", ["submit", NUMBER, CHINESE], refused),
        ("no-utf16-english", "builtin", ["submit", NUMBER, ENGLISH], one(ENGLISH, 0x00, gsm7(ENGLISH), udl=len(ENGLISH))),
    ]


def main():
    args = sys.argv[1:]
    without = []
    while "--without" in args:
        i = args.index("--without")
        without.append(args[i + 1])
        del args[i:i + 2]
    given = next((a for a in args if os.path.isdir(a)), None)
    cc = next((a for a in args if not os.path.isdir(a)), os.environ.get("CC", "cc"))
    module = MODULE in rdepends()
    for w in without:
        if w == MODULE and not module:
            sys.exit(f"--without {w}: the append does not make ModemManager depend on it")
        if w != MODULE and not any(os.path.basename(p).startswith(w) for p in patches()):
            sys.exit(f"--without {w}: the append has no such patch")
    with_module = module and MODULE not in without
    base = sources(given)
    glib = subprocess.run(["pkg-config", "--cflags", "--libs", "glib-2.0"], capture_output=True, text=True)
    if glib.returncode:
        sys.exit("mm-sms-pdu-test.py needs GLib's development files (libglib2.0-dev) and pkg-config")
    with tempfile.TemporaryDirectory() as tmp:
        tree = os.path.join(tmp, "ModemManager")
        for path in FILES:
            os.makedirs(os.path.dirname(os.path.join(tree, path)), exist_ok=True)
            shutil.copy(os.path.join(base, path), os.path.join(tree, path))
        left_out = []
        for p in patches():
            name = os.path.basename(p)
            if any(name.startswith(w) for w in without if w != MODULE):
                left_out.append(name)
                continue
            diff = part(p)
            if diff:
                if subprocess.run(["patch", "-s", "-p1", "-F0", "-d", tree], input=diff, text=True).returncode:
                    sys.exit(f"{name} does not apply without fuzz")
                print(f"applied {name}")
        standins = os.path.join(tmp, "standins")
        os.makedirs(standins)
        for name, text in STANDINS.items():
            with open(os.path.join(standins, name), "w") as f:
                f.write(text)
        with open(os.path.join(tree, "src/mm-base-sms.c")) as f:
            base_sms = f.read()
        cut = []
        for name in CUT:
            m = re.search(rf"^static \w+\n{name} \(.*?^\}}\n", base_sms, re.M | re.S)
            if not m:
                sys.exit(f"src/mm-base-sms.c with the patches has no {name}")
            cut.append(m.group(0))
        with open(os.path.join(tmp, "mm-base-sms-cut.c"), "w") as f:
            f.write("\n".join(cut))
        exe = os.path.join(tmp, "mm-sms-pdu-test")
        # -rdynamic: GLib's iconv_open is the harness's.
        subprocess.run([cc, "-g", "-O1", "-fsanitize=address", "-fno-omit-frame-pointer", "-Wall",
                        "-Werror=implicit-function-declaration", "-Wno-unused-function", "-DMM_COMPILATION",
                        "-I", standins, "-I", os.path.join(tree, "include"), "-I", os.path.join(tree, "src"),
                        "-I", tmp, "-o", exe, HARNESS] + [os.path.join(tree, c) for c in COMPILED]
                       + glib.stdout.split() + ["-ldl", "-rdynamic"], check=True)
        failed = []
        env = dict(os.environ, ASAN_OPTIONS="detect_leaks=0")
        for name, converters, argv, check in cases("utf16" if with_module else "builtin"):
            r = subprocess.run([exe, converters] + argv, capture_output=True, text=True, encoding="utf-8",
                               errors="replace", env=env, timeout=60)
            try:
                said = check(r.returncode, r.stdout.splitlines())
            except Failed as e:
                failed.append(name)
                err = [l for l in r.stderr.splitlines() if "AddressSanitizer" in l or re.match(r"\s+#[0-3] ", l)]
                print(f"FAIL {name}: {e}" + "".join(f"\n  {l}" for l in err[:5]))
            else:
                print(f"ok   {name}: {said}")
    what = (f"without {' '.join(left_out)}" if left_out else "with the layer's patches") + \
        (f", with {MODULE}" if with_module else f", without {MODULE}")
    if failed:
        sys.exit(f"ModemManager's SMS PDUs ({what}): {' '.join(failed)} failed")
    print(f"ModemManager's SMS PDUs {what}: {len(cases(''))} cases ok")


if __name__ == "__main__":
    if shutil.which("patch") is None:
        sys.exit("mm-sms-pdu-test.py needs patch")
    main()
