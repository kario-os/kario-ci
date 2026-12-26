#!/usr/bin/env python3
"""Test files/phone-cpu-check.py (phone-cpucheck.bbclass's image check) on
root file systems made up here, without an image build.

The OnePlus 6T's browser died of SIGILL on libfontconfig's udot: image
017b was built with oe-core's cortexa75-cortexa55 tune, whose GCC uses the
dot product instructions the 6T's Kryo 385 lacks, and QEMU's CPUs have
them, so nothing before the phone noticed. The check must refuse a file
with an instruction of an extension the board's features lack (each
extension it knows, by mnemonic and, where the mnemonic does not tell, by
operands: SVE's sdot is SVE's, the hint-space PACIASP is none) and take
what the board has; leave the words a literal load reads alone (Go's
literal pools, the load printed with a symbol or without); let the files
that choose their code at run time (glibc's ifuncs, OpenSSL, FFmpeg's
assembly, Go's) use what they are known to, and nothing else; refuse
words it does not know and an objdump that does not tell these
extensions apart. The scan runs on a stand-in objdump
everywhere and on a real one (binutils 2.41 or later for AArch64, as
binutils-aarch64-linux-gnu or the build's cross objdump, KARIO_OBJDUMP)
where there is one: the instructions around 017b's crash site fail the
6T's check there. The wiring: the 6T's board lists its features, the SKU's
sku.conf hands them to the class, the 6T's tune leaves DOTPROD out, and
the web test's QEMU runs a CPU without it.

    cpu-check-test.py
"""
import importlib.util
import os
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import tomllib
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
FW = os.path.dirname(HERE)
LAYER = os.path.join(HERE, "meta-phone")
WEBTEST = os.path.join(HERE, "meta-phone-webtest")
CHECK = os.path.join(LAYER, "files", "phone-cpu-check.py")
sys.path.insert(0, os.path.join(FW, "tools"))
import sku  # noqa: E402

spec = importlib.util.spec_from_file_location("phone_cpu_check", CHECK)
cpucheck = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cpucheck)

# The 6T's /proc/cpuinfo Features (report 017b).
FAJITA = "fp asimd evtstrm aes pmull sha1 sha2 crc32 atomics fphp asimdhp cpuid asimdrdm lrcpc dcpop".split()

# What binutils 2.46's objdump prints for each word (--no-show-raw-insn):
# every probe word, and the instructions the cases below build files of.
TEXT = {
    0x6E9B97BF: "udot\tv31.4s, v29.16b, v27.16b",
    0x4E829C20: "usdot\tv0.4s, v1.16b, v2.16b",
    0x6E42FC20: "bfdot\tv0.4s, v1.8h, v2.8h",
    0xA5E0A000: "ld1d\t{z0.d}, p0/z, [x0]",
    0xD503477F: "smstart",
    0xCE020C20: "eor3\tv0.16b, v1.16b, v2.16b, v3.16b",
    0xCE628020: "sha512h\tq0, q1, v2.2d",
    0xCE420C20: "sm3ss1\tv0.4s, v1.4s, v2.4s, v3.4s",
    0xCEC08420: "sm4e\tv0.4s, v1.4s",
    0x4E22EC20: "fmlal\tv0.4s, v1.4h, v2.4h",
    0x6E82CC20: "fcmla\tv0.4s, v1.4s, v2.4s, #90",
    0x1E7E0020: "fjcvtzs\tw0, d1",
    0x4E21E820: "frint32z\tv0.4s, v1.4s",
    0xD500401F: "cfinv",
    0xD500405F: "axflag",
    0xF8BFC020: "ldapr\tx0, [x1]",
    0xD9408020: "ldapur\tx0, [x1, #8]",
    0xD9411840: "ldiapp\tx0, x1, [x2]",
    0x19211040: "ldclrp\tx0, x1, [x2]",
    0xDAC10020: "pacia\tx0, x1",
    0x9AC23020: "pacga\tx0, x1, x2",
    0x9ADF1020: "irg\tx0, x1",
    0xD53B2400: "mrs\tx0, rndr",
    0x19010440: "cpyfp\t[x0]!, [x1]!, x2!",
    0x5AC01C20: "cnt\tw0, w1",
    0x9AC25C20: "crc32cx\tw0, w1, x2",
    0x4E284820: "aese\tv0.16b, v1.16b",
    0x0EE2E020: "pmull\tv0.1q, v1.1d, v2.1d",
    0x5E020020: "sha1c\tq0, s1, v2.4s",
    0x5E024020: "sha256h\tq0, q1, v2.4s",
    0x6E828420: "sqrdmlah\tv0.4s, v1.4s, v2.4s",
    0xD50B7C20: "dc\tcvap, x0",
    0xD50B7D20: "dc\tcvadp, x0",
    0xD50330FF: "sb",
    0xD5031000: "wfet\tx0",
    0xD65F03C0: "ret",
    0xD503233F: "paciasp",
    0x04000028: "add\tz8.b, p0/m, z8.b, z1.b",
    0x0E205820: "cnt\tv0.8b, v1.8b",
    0x44820020: "sdot\tz0.s, z1.b, z2.b",
    0xB87B6BE6: "ldr\tw6, [sp, x27]",
}
# 017b's libfontconfig.so.1.16.0 at 0x12050-0x1206c, FcCharSetSubtractCount:
# a popcount summed by a dot product with ones; the phone's SIGILL was at
# the udot (0x12068).
FONTCONFIG = [0xAD40795D, 0x4E7F1FBD, 0x4E7A1FDE, 0x4F00041F, 0x4E205BBD, 0x4E205BDE, 0x6E9B97BF, 0x4F00041D]
UDOT, SVE_DATA, SHA512H, RET = 0x6E9B97BF, 0x04000028, 0xCE628020, 0xD65F03C0
# ldr w0, <8 bytes on>: the literal load of the word two on.
LDR_LITERAL = 0x18000040
# ldr w6, [sp, x27]: a load from the stack, no literal.
LDR_REGISTER = 0xB87B6BE6

# A file with dynamic symbols (elf's syms: sym at .text's start) gets
# addresses as objdump prints them beside a symbol.
STANDIN = r'''#!/usr/bin/env python3
import struct, sys
TEXT = %r
args = [a for a in sys.argv[1:] if not a.startswith("-")]
opts = dict(a[2:].split("=", 1) for a in sys.argv[1:] if a.startswith("--") and "=" in a)
data = open(args[0], "rb").read()
shoff, = struct.unpack_from("<Q", data, 0x28)
shnum, = struct.unpack_from("<H", data, 0x3C)
start, stop = int(opts.get("start-address", "0"), 16), int(opts.get("stop-address", "0x7fffffffffffffff"), 16)
secs = [struct.unpack_from("<IQQQQ", data, shoff + i * 64 + 4) for i in range(shnum)]
syms = any(typ == 11 for typ, _, _, _, _ in secs)
for typ, flags, addr, off, size in secs:
    if typ != 1 or not flags & 4:
        continue
    print("\n%%016x <%%s>:" %% (addr, "sym" if syms else ".text"))
    for at in range(addr, addr + size, 4):
        if not start <= at < stop:
            continue
        w, = struct.unpack_from("<I", data, off + at - addr)
        if w & 0xFF000000 == 0x18000000:
            to = at + ((w >> 5) & 0x7FFFF) * 4
            text = "ldr\tw%%d, %%x <sym+0x%%x>" %% (w & 31, to, to - addr) if syms else "ldr\tw%%d, 0x%%x" %% (w & 31, to)
        else:
            text = TEXT.get(w, ".inst\t0x%%08x ; undefined" %% w)
        print("%%8x:\t%%s" %% (at, text))
'''


def read(*p):
    with open(os.path.join(*p), encoding="utf-8") as f:
        return f.read()


def elf(words, go=False, syms=False):
    """An AArch64 shared object whose .text holds the words; with go, a
    Go program's .go.buildinfo section too; with syms, a dynamic symbol
    table (a cgo program's) holding sym, a function at .text's start."""
    text = b"".join(struct.pack("<I", w) for w in words)
    names = b"\0.text\0.shstrtab\0.go.buildinfo\0.dynsym\0.dynstr\0"
    secs = [bytes(64), struct.pack("<IIQQQQIIQQ", 1, 1, 6, 0x1000, 64, len(text), 0, 0, 4, 0),
            struct.pack("<IIQQQQIIQQ", 7, 3, 0, 0, 64 + len(text), len(names), 0, 0, 1, 0)]
    if go:
        secs.append(struct.pack("<IIQQQQIIQQ", 17, 1, 3, 0x9000, 64, 0, 0, 0, 16, 0))
    body = text + names
    if syms:
        body += bytes(-(64 + len(body)) % 8)
        at = 64 + len(body)
        body += bytes(24) + struct.pack("<IBBHQQ", 1, 0x12, 0, 1, 0x1000, len(text)) + b"\0sym\0"
        secs += [struct.pack("<IIQQQQIIQQ", 31, 11, 2, 0, at, 48, len(secs) + 1, 1, 8, 24),
                 struct.pack("<IIQQQQIIQQ", 39, 3, 2, 0, at + 48, 5, 0, 0, 1, 0)]
    sh_off = (64 + len(body) + 7) & ~7
    head = struct.pack("<4sBBBBB7xHHIQQQIHHHHHH", b"\x7fELF", 2, 1, 1, 0, 0, 3, cpucheck.EM_AARCH64, 1, 0, 0, sh_off,
                       0, 64, 0, 0, 64, len(secs), 2)
    out = head + body
    return out + bytes(sh_off - len(out)) + b"".join(secs)


def real_objdump():
    for name in (os.environ.get("KARIO_OBJDUMP", ""), "aarch64-linux-gnu-objdump", "aarch64-poky-linux-objdump"):
        if name and shutil.which(name) and not cpucheck.probe(name):
            return name
    return None


class Root:
    """A root file system made up in a temporary directory."""

    def __init__(self, test):
        self.root = tempfile.mkdtemp()
        test.addCleanup(shutil.rmtree, self.root)

    def add(self, path, words, go=False, syms=False):
        p = os.path.join(self.root, path.lstrip("/"))
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "wb") as f:
            f.write(elf(words, go, syms))
        return self


class Classify(unittest.TestCase):
    def test_each_extension_by_its_probe_word(self):
        for f, (_, _, _, word) in cpucheck.EXTENSIONS.items():
            mn, _, ops = TEXT[word].partition("\t")
            self.assertEqual(cpucheck.extension(mn, ops), f, TEXT[word])

    def test_operands_decide_where_the_mnemonic_does_not(self):
        for text, want in (
            ("sdot\tz0.s, z1.b, z2.b", "sve"),
            ("eor3\tz0.d, z0.d, z1.d, z2.d", "sve"),
            ("mov\tz0.s, p0/m, za0h.s[w12, 0]", "sme"),
            ("str\tza[w15, 0], [x16]", "sme"),
            ("whilelo\tp0.s, x0, x1", "sve"),
            ("rdvl\tx0, #1", "sve"),
            ("cnt\tv0.8b, v1.8b", None),
            ("smax\tv0.4s, v1.4s, v2.4s", None),
            ("smax\tw0, w1, w2", "cssc"),
            ("pmull\tv0.8h, v1.8b, v2.8b", None),
            ("pmull2\tv0.1q, v1.2d, v2.2d", "pmull"),
            ("mrs\tx0, tpidr_el0", None),
            ("dc\tcivac, x0", None),
            ("paciasp", None),
            ("paciaz", None),
            ("autiasp", None),
            ("paciza\tx0", "paca"),
            ("retaa", "paca"),
            ("ldrab\tx13, [x16, #-128]", "paca"),
            ("setf8\tw0", "flagm"),
            ("setp\t[x0]!, x1!, x2", "mops"),
            ("stlr\tw0, [x1]", None),
            ("stlur\tw0, [x1, #-4]", "ilrcpc"),
            ("bfi\tw0, w1, #3, #4", None),
            ("bfcvtn2\tv0.8h, v1.4s", "bf16"),
            ("subs\tx0, x1, x2", None),
            ("bl\t1234 <handle_p0>", None),
            ("ldr\tx0, [x1]  // z0", None),
        ):
            mn, _, ops = text.partition("\t")
            with self.subTest(text=text):
                self.assertEqual(cpucheck.extension(mn, ops), want)

    def test_feature_words(self):
        self.assertEqual(cpucheck.unknown(FAJITA), [])
        self.assertEqual(cpucheck.unknown(FAJITA + ["dotprod", "asimddp"]), ["dotprod"])


class Scan(unittest.TestCase):
    """The scan, on a stand-in objdump that prints binutils' lines."""

    def setUp(self):
        tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, tmp)
        self.objdump = os.path.join(tmp, "objdump")
        with open(self.objdump, "w") as f:
            f.write(STANDIN % TEXT)
        os.chmod(self.objdump, 0o755)

    def scan(self, root, features=FAJITA):
        return cpucheck.scan(root.root, features, self.objdump, 2)

    def test_the_probe(self):
        self.assertIsNone(cpucheck.probe(self.objdump))
        old = os.path.join(os.path.dirname(self.objdump), "old")
        with open(old, "w") as f:
            f.write(STANDIN % {w: t for w, t in TEXT.items() if not t.startswith(("bfdot", "ldiapp"))})
        os.chmod(old, 0o755)
        self.assertRegex(cpucheck.probe(old), r"does not tell these extensions' instructions .*: bf16, lrcpc3$")
        self.assertRegex(cpucheck.probe("/nonexistent/objdump"), "not found")

    def test_what_the_board_lacks_fails_what_it_has_passes(self):
        words = [e[3] for e in cpucheck.EXTENSIONS.values()]
        found, allowed = self.scan(Root(self).add("/usr/lib/libx.so.1", words))
        self.assertEqual(allowed, {})
        self.assertEqual(set(found["/usr/lib/libx.so.1"]), set(cpucheck.EXTENSIONS) - set(FAJITA))
        found, _ = self.scan(Root(self).add("/usr/lib/libx.so.1", words), list(cpucheck.EXTENSIONS) + FAJITA)
        self.assertEqual(found, {})

    def test_017b_libfontconfig_fails_the_6t_and_passes_without_udot(self):
        root = Root(self).add("/usr/lib/libfontconfig.so.1.16.0", FONTCONFIG)
        found, _ = self.scan(root)
        self.assertEqual(found, {"/usr/lib/libfontconfig.so.1.16.0": {"asimddp": [(0x1018, ".text", "udot v31.4s, v29.16b, v27.16b")]}})
        lines = cpucheck.report(found, {}, FAJITA)
        self.assertEqual(lines[0], "/usr/lib/libfontconfig.so.1.16.0: dot product (DOTPROD), 1 instructions: "
                                   "0x1018 <.text>: udot v31.4s, v29.16b, v27.16b")
        self.assertIn("1 files use instructions this processor does not have", lines[1])
        found, _ = self.scan(Root(self).add("/usr/lib/libfontconfig.so.1.16.0", FONTCONFIG[:6] + FONTCONFIG[7:]))
        self.assertEqual(found, {})
        found, _ = self.scan(root, FAJITA + ["asimddp"])
        self.assertEqual(found, {})

    # Hongyan's phone-app-hongyan (2026-12-23) failed the 6T's check on six
    # words of a Go literal pool: a cgo program has dynamic symbols, and
    # objdump printed the loads reading them as ldr w27, 1815bc <...>.
    def test_a_literal_pool_is_data(self):
        for syms in (False, True):
            with self.subTest(syms=syms):
                found, _ = self.scan(Root(self).add("/usr/bin/go-prog", [LDR_LITERAL, RET, SVE_DATA], syms=syms))
                self.assertEqual(found, {})
                found, _ = self.scan(Root(self).add("/usr/bin/go-prog", [RET, RET, SVE_DATA], syms=syms))
                self.assertEqual(set(found["/usr/bin/go-prog"]), {"sve"})
                found, _ = self.scan(Root(self).add("/usr/bin/go-prog", [LDR_REGISTER, RET, SVE_DATA], syms=syms))
                self.assertEqual(set(found["/usr/bin/go-prog"]), {"sve"})

    def test_big_files_in_pieces_find_the_same(self):
        words = [RET] * 300 + [UDOT] + [RET] * 300 + [LDR_LITERAL, RET, SVE_DATA]
        old = cpucheck.CHUNK
        cpucheck.CHUNK = 256
        try:
            found, _ = self.scan(Root(self).add("/usr/lib/libbig.so", words))
        finally:
            cpucheck.CHUNK = old
        self.assertEqual({f: [h[0] for h in v] for f, v in found["/usr/lib/libbig.so"].items()}, {"asimddp": [0x1000 + 300 * 4]})

    def test_files_that_choose_at_run_time(self):
        root = (Root(self).add("/usr/lib/libc.so.6", [0xA5E0A000, 0x19010440, 0x9ADF1020, 0xD503477F])
                .add("/usr/sbin/ldconfig", [0xA5E0A000])
                .add("/usr/lib/libavcodec.so.62.11.103", [UDOT])
                .add("/usr/lib/libdav1d.so.7.0.0", [UDOT, 0x4E829C20, 0x44820020])
                .add("/usr/lib/libavif.so.16.4.1", [UDOT, 0x4E829C20, 0x44820020, 0xD503477F])
                .add("/usr/bin/kario-system", [SHA512H, 0xCE020C20, 0xCE420C20, 0xCEC08420], go=True))
        found, allowed = self.scan(root)
        self.assertEqual(found, {})
        self.assertEqual(allowed["/usr/lib/libc.so.6"][0], ["mops", "mte", "sme", "sve"])
        self.assertEqual(allowed["/usr/lib/libdav1d.so.7.0.0"][0], ["asimddp", "i8mm", "sve"])
        self.assertEqual(allowed["/usr/lib/libavif.so.16.4.1"][0], ["asimddp", "i8mm", "sme", "sve"])
        self.assertEqual(allowed["/usr/bin/kario-system"], (["sha3", "sha512", "sm3", "sm4"], cpucheck.GO[1]))
        lines = cpucheck.report(found, allowed, FAJITA)
        self.assertIn("/usr/lib/libavcodec.so.62.11.103: allowed, FFmpeg: its dotprod and i8mm assembly by av_get_cpu_flags "
                      "(HWCAP): asimddp", lines)
        # Only what each is known for: the compiler's udot is not glibc's,
        # Go's or a library's of the same name elsewhere.
        root = (Root(self).add("/usr/lib/libc.so.6", [0xA5E0A000, UDOT])
                .add("/usr/bin/kario-system", [SHA512H, UDOT], go=True)
                .add("/usr/bin/not-go", [SHA512H])
                .add("/usr/lib/libavif.so.16", [UDOT, 0x6E42FC20]))
        found, allowed = self.scan(root)
        self.assertEqual({p: set(v) for p, v in found.items()},
                         {"/usr/lib/libc.so.6": {"asimddp"}, "/usr/bin/kario-system": {"asimddp"}, "/usr/bin/not-go": {"sha512"},
                          "/usr/lib/libavif.so.16": {"bf16"}})
        self.assertEqual(allowed, {})

    # r122's web test image (2026-12-09): its initramfs has OpenSSL's
    # legacy provider, which links its own copy of OpenSSL's CPU probes
    # (an SM4, SHA-512, SHA-3, SVE, SM3 and RNDR instruction each, run only
    # where HWCAP says), and failed the 6T's check. The module is known by
    # its path: a legacy.so elsewhere is not OpenSSL's.
    def test_openssls_provider_modules(self):
        probes = [0xCEC08420, RET, SHA512H, RET, 0xCE020C20, RET, 0xA5E0A000, RET, 0xCE420C20, RET, 0xD53B2400, RET]
        root = (Root(self).add("/usr/lib/ossl-modules/legacy.so", probes)
                .add("/usr/lib64/ossl-modules/fips.so", probes)
                .add("/usr/lib/libcrypto.so.3", probes))
        found, allowed = self.scan(root)
        self.assertEqual(found, {})
        self.assertEqual(allowed["/usr/lib/ossl-modules/legacy.so"][0], ["rng", "sha3", "sha512", "sm3", "sm4", "sve"])
        self.assertEqual(set(allowed), {"/usr/lib/ossl-modules/legacy.so", "/usr/lib64/ossl-modules/fips.so",
                                        "/usr/lib/libcrypto.so.3"})
        root = (Root(self).add("/usr/lib/ossl-modules/legacy.so", probes + [UDOT])
                .add("/usr/lib/kodi/legacy.so", probes)
                .add("/usr/lib/ossl-modules/other.so", [SHA512H]))
        found, allowed = self.scan(root)
        self.assertEqual({p: set(v) for p, v in found.items()},
                         {"/usr/lib/ossl-modules/legacy.so": {"asimddp"},
                          "/usr/lib/kodi/legacy.so": {"rng", "sha3", "sha512", "sm3", "sm4", "sve"},
                          "/usr/lib/ossl-modules/other.so": {"sha512"}})
        self.assertEqual(allowed, {})

    def test_only_aarch64_programs_and_libraries(self):
        root = Root(self).add("/usr/lib/libx.so", [UDOT])
        p = os.path.join(root.root, "usr", "lib", "libx.so")
        with open(p, "rb") as f:
            data = bytearray(f.read())
        for field, value in ((16, 1), (18, 164)):
            changed = bytearray(data)
            struct.pack_into("<H", changed, field, value)
            with open(p, "wb") as f:
                f.write(changed)
            self.assertEqual(self.scan(root), ({}, {}), f"e_type/e_machine {value}")
        os.symlink("libx.so", os.path.join(root.root, "usr", "lib", "liby.so"))
        with open(p, "wb") as f:
            f.write(data)
        found, _ = self.scan(root)
        self.assertEqual(list(found), ["/usr/lib/libx.so"])

    def test_the_command(self):
        root = Root(self).add("/usr/lib/libfontconfig.so.1.16.0", FONTCONFIG)
        cmd = ["python3", CHECK, "--objdump", self.objdump, "--jobs", "2", root.root]
        r = subprocess.run(cmd + FAJITA, capture_output=True, text=True)
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        self.assertIn("libfontconfig.so.1.16.0: dot product (DOTPROD)", r.stdout)
        r = subprocess.run(cmd + FAJITA + ["asimddp"], capture_output=True, text=True)
        self.assertEqual((r.returncode, r.stdout), (0, ""))
        r = subprocess.run(cmd + FAJITA + ["dotprod"], capture_output=True, text=True)
        self.assertEqual(r.returncode, 2)
        self.assertIn("not words of /proc/cpuinfo's Features: dotprod", r.stdout)
        r = subprocess.run(["python3", CHECK, "--objdump", "/nonexistent/objdump", root.root] + FAJITA, capture_output=True, text=True)
        self.assertEqual(r.returncode, 2)


@unittest.skipUnless(real_objdump(), "no objdump for AArch64 (binutils-aarch64-linux-gnu, or KARIO_OBJDUMP)")
class RealObjdump(unittest.TestCase):
    """What binutils prints is what the stand-in prints and the check reads."""

    def test_the_words(self):
        objdump = real_objdump()
        with tempfile.TemporaryDirectory() as tmp:
            p = os.path.join(tmp, "lib.so")
            words = sorted(TEXT)
            with open(p, "wb") as f:
                f.write(elf(words))
            got, _ = cpucheck.disassemble(objdump, "\t", p, None, None)
        # Less objdump's notes (a MOPS sequence's next step).
        ops = [o.split("  //")[0] for _, _, _, o in got]
        self.assertEqual([f"{mn}\t{o}" if o else mn for (_, _, mn, _), o in zip(got, ops)], [TEXT[w] for w in words])

    def test_017b_libfontconfig(self):
        root = Root(self).add("/usr/lib/libfontconfig.so.1.16.0", FONTCONFIG + [LDR_LITERAL, RET, SVE_DATA])
        found, _ = cpucheck.scan(root.root, FAJITA, real_objdump(), 2)
        self.assertEqual(found, {"/usr/lib/libfontconfig.so.1.16.0": {"asimddp": [(0x1018, ".text", "udot v31.4s, v29.16b, v27.16b")]}})

    def test_a_literal_pool_beside_a_symbol(self):
        root = Root(self).add("/usr/bin/go-prog", [LDR_LITERAL, RET, SVE_DATA], syms=True)
        cmd = [real_objdump(), "-d", "-w", "--no-show-raw-insn", os.path.join(root.root, "usr", "bin", "go-prog")]
        out = subprocess.run(cmd, capture_output=True, text=True, env={**os.environ, "LC_ALL": "C"}).stdout
        self.assertRegex(out, r"\n0+1000 <sym>:\n +1000:\tldr\tw0, 1008 <sym\+0x8>\n")
        found, _ = cpucheck.scan(root.root, FAJITA, real_objdump(), 2)
        self.assertEqual(found, {})


class Wiring(unittest.TestCase):
    def test_the_class(self):
        cls = read(LAYER, "classes-recipe", "phone-cpucheck.bbclass")
        self.assertIn("files/phone-cpu-check.py", cls)
        self.assertIn('ERROR_QA:append = " cpu-features"', cls)
        self.assertIn('IMAGE_QA_COMMANDS += "phone_cpu_check"', cls)
        self.assertIn('do_image_qa[depends] += "binutils-cross-${TARGET_ARCH}:do_populate_sysroot"', cls)
        self.assertIn("d.getVar('PHONE_CPU_FEATURES')", cls)
        self.assertIn('oe.qa.handle_error("cpu-features"', cls)

    # The 6T's board lists its processor's features, without DOTPROD; the
    # SKU's overlay runs the check with them; the web test's image is
    # checked against the same list.
    def test_the_6t(self):
        board = sku.load("boards", "oneplus-fajita")
        self.assertEqual(board["cpu"]["features"], FAJITA)
        sku.check_cpu("x", board)
        conf = sku.conf(sku.resolve("oneplus-fajita-t9"))
        self.assertIn(f'PHONE_CPU_FEATURES = "{" ".join(FAJITA)}"\n', conf)
        self.assertIn('IMAGE_CLASSES += "phone-cpucheck"\n', conf)
        self.assertNotIn("PHONE_CPU_FEATURES", sku.conf(sku.resolve("qemu-t9")))
        web = read(FW, "yocto", "kas", "web-test.yml")
        self.assertIn(f'PHONE_CPU_FEATURES = "{" ".join(FAJITA)}"', web)
        self.assertIn('IMAGE_CLASSES += "phone-cpucheck"', web)
        for b in sku.names("boards"):
            sku.check_cpu(b, sku.load("boards", b))

    def test_board_cpu_rules(self):
        board = sku.load("boards", "oneplus-fajita")
        for cpu, why in (
            ("fp asimd", "cpu is a table"),
            ({"features": FAJITA, "tune": "kryo385"}, "unknown 'tune'"),
            ({"features": " ".join(FAJITA)}, "features is a list"),
            ({"features": []}, "features is a list"),
            ({"features": FAJITA + ["aes"]}, "names a word twice"),
            ({"features": FAJITA + ["dotprod"]}, "dotprod: not words of /proc/cpuinfo's Features"),
            ({"features": [w for w in FAJITA if w != "asimd"]}, "features without asimd"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_cpu("x", {**board, "cpu": cpu})

    # The 6T's tune: Kryo 385's -mcpu without DOTPROD, a package
    # architecture of its own; the web test's qemuarm64 takes it in place of
    # the Cortex-A57's and boots QEMU's model of the same processor.
    def test_the_tune_and_the_web_test(self):
        tune = read(LAYER, "conf", "machine", "include", "tune-kryo385.inc")
        self.assertIn('KRYO385_MCPU = "cortex-a75.cortex-a55+nodotprod"', tune)
        self.assertIn('KRYO385_MCPU:toolchain-clang = "cortex-a55+nodotprod"', tune)
        self.assertIn('ARMPKGARCH:tune-kryo385           = "kryo385"', tune)
        self.assertIn('DEFAULTTUNE ?= "kryo385"', tune)
        webtune = read(WEBTEST, "conf", "machine", "include", "arm", "armv8a", "tune-cortexa57.inc")
        self.assertIn("require conf/machine/include/tune-kryo385.inc", webtune)
        self.assertNotIn("cortexa75-cortexa55.inc", webtune)
        web = read(FW, "yocto", "kas", "web-test.yml")
        self.assertIn('QB_CPU:forcevariable = "-cpu kryo385"', web)
        self.assertRegex(read(WEBTEST, "conf", "layer.conf"), r'(?m)^BBFILES \+= "\$\{LAYERDIR\}/recipes-\*/\*/\*\.bbappend"$')
        append = read(WEBTEST, "recipes-devtools", "qemu", "qemu-system-native_%.bbappend")
        patch_name = re.search(r"file://(\S+\.patch)", append)[1]
        patch = read(WEBTEST, "recipes-devtools", "qemu", "files", patch_name)
        self.assertIn('+    { .name = "kryo385",            .initfn = aarch64_kryo385_initfn },', patch)
        for line in ("+    FIELD_DP64_IDREG(isar, ID_AA64ISAR0, DP, 0);", "+    FIELD_DP64_IDREG(isar, ID_AA64PFR1, SSBS, 0);",
                     "+    aarch64_a55_initfn(obj);"):
            self.assertIn(line, patch)
        # QEMU's virt machine refuses a CPU type its virt_get_valid_cpu_types() does not list.
        self.assertIn("\n--- a/hw/arm/virt.c\n", patch)
        virt = patch.split("\n--- a/hw/arm/virt.c\n", 1)[1].split("\n--- a/", 1)[0]
        self.assertIn('+        g_ptr_array_add(vct, g_strdup(ARM_CPU_TYPE_NAME("kryo385")));', virt)
        self.assertIn("Upstream-Status: Inappropriate", patch)
        board = tomllib.loads(read(FW, "sku", "boards", "oneplus-fajita.toml"))
        self.assertNotIn("asimddp", board["cpu"]["features"])


if __name__ == "__main__":
    unittest.main()
