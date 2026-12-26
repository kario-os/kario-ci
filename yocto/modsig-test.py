#!/usr/bin/env python3
"""Test files/phone-modsig-check.py (phone-modsig.bbclass's image check)
and files/phone-modsign.py (phone-module.bbclass's signing step) without
a kernel build.

Keys come from yocto/ota-keys.sh (two build directories' kernel module
keys); a kernel image is a release banner and the build's certificate
amid other bytes, raw, gzip-compressed and in an Android boot image;
modules are signed as the kernel's sign-file signs them (openssl cms:
detached, no certificates, no attributes; by issuer and serial number or
by key identifier) with struct module_signature and the marker appended.
The check must pass such modules and refuse unsigned ones, those signed by
the other build's key (the 6T's first whole-phone image), those changed
after signing, those of another release, and a kernel without the given
certificate; in the root file system and in an initramfs (a newc cpio
archive) alike; and it must fail, not crash, on a boot image cut short. A
module key ota-keys.sh could not write whole is not kept.

The signing step runs on a kernel build directory as OE shares it, whose
sign-file and the strip given are stand-ins (the real ones need a kernel
build) that log their calls: sign-file signs as above, refusing a key that
is not the certificate's, as the real one does; strip blanks the module's
debug information. Its modules are ELF files with a .modinfo section; it
must sign those of the kernel's release, stripped first, replacing a
signature they have, so that the check passes them, and refuse before
changing any what is not a module of that release.

    modsig-test.py
"""
import gzip
import lzma
import os
import shutil
import struct
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
CHECK = os.path.join(HERE, "meta-phone", "files", "phone-modsig-check.py")
SIGN = os.path.join(HERE, "meta-phone", "files", "phone-modsign.py")
RELEASE = "7.1.0-rc1-sdm845"
VERMAGIC = f"{RELEASE} SMP preempt mod_unload aarch64"
MARKER = b"~Module signature appended~\n"
SIGN_FILE = f"""#!{sys.executable}
import os, struct, subprocess, sys
hash_, key, x509, module = sys.argv[1:]
with open(os.environ["MODSIGN_TEST_LOG"], "a") as log:
    log.write(" ".join(["sign-file", *sys.argv[1:], os.environ.get("LD_LIBRARY_PATH", "")]) + "\\n")
cert = subprocess.run(["openssl", "x509", "-in", key, "-outform", "DER"], check=True, capture_output=True).stdout
if cert != open(x509, "rb").read():
    sys.exit("sign-file: CMS_add1_signer: private key does not match certificate")
sig = subprocess.run(["openssl", "cms", "-sign", "-binary", "-nocerts", "-nosmimecap", "-noattr", "-md", hash_,
                      "-signer", key, "-inkey", key, "-in", module, "-outform", "DER"],
                     check=True, capture_output=True).stdout
data = open(module, "rb").read()
open(module, "wb").write(data + sig + struct.pack(">BBBBB3xI", 0, 0, 2, 0, 0, len(sig)) + {MARKER!r})
"""
STRIP = f"""#!{sys.executable}
import os, sys
with open(os.environ["MODSIGN_TEST_LOG"], "a") as log:
    log.write(" ".join(["strip", *sys.argv[1:]]) + "\\n")
if sys.argv[1:2] != ["--strip-debug"]:
    sys.exit("strip: not --strip-debug")
data = open(sys.argv[2], "rb").read()
open(sys.argv[2], "wb").write(data.replace(b"DEBUGINFO", bytes(9)))
"""


def keys(d):
    subprocess.run(["sh", os.path.join(HERE, "ota-keys.sh"), d], check=True, stdout=subprocess.DEVNULL)
    return os.path.join(d, "kernel-modules.pem")


def cert_der(pem):
    return subprocess.run(["openssl", "x509", "-in", pem, "-outform", "DER"], check=True, capture_output=True).stdout


def sign(body, pem, tmp, keyid=False, attrs=False):
    """body with a signature appended as sign-file appends one."""
    src, sig = os.path.join(tmp, "body"), os.path.join(tmp, "sig")
    with open(src, "wb") as f:
        f.write(body)
    args = ["openssl", "cms", "-sign", "-binary", "-nocerts", "-nosmimecap", "-md", "sha512",
            "-signer", pem, "-inkey", pem, "-in", src, "-outform", "DER", "-out", sig]
    if not attrs:
        args.append("-noattr")
    if keyid:
        args.append("-keyid")
    subprocess.run(args, check=True)
    with open(sig, "rb") as f:
        s = f.read()
    return body + s + struct.pack(">BBBBB3xI", 0, 0, 2, 0, 0, len(s)) + MARKER


def module_body(name):
    return b"\x7fELF\x02\x01\x01" + os.urandom(3000) + f"\0vermagic={RELEASE} SMP mod_unload aarch64\0name={name}\0".encode()


def elf_module(info, elf_class=2, section=".modinfo"):
    """An ELF relocatable file as far as phone-modsign.py reads a module:
    its header, info's key=value strings in section, debug information and
    the section names (little-endian, EM_AARCH64)."""
    names = [b"", section.encode(), b".debug_info", b".shstrtab"]
    strtab, name_at = b"\0", [0]
    for n in names[1:]:
        name_at.append(len(strtab))
        strtab += n + b"\0"
    contents = [b"", b"".join(f"{k}={v}\0".encode() for k, v in info.items()), b"DEBUGINFO" * 40, strtab]
    ehsize, header, shentsize, section_header = ((52, "<HHIIIIIHHHHHH", 40, "<IIIIIIIIII") if elf_class == 1
                                                 else (64, "<HHIQQQIHHHHHH", 64, "<IIQQQQIIQQ"))
    data, offsets = bytearray(ehsize), []
    for c in contents:
        offsets.append(len(data) if c else 0)
        data += c
    shoff = len(data)
    for name, kind, offset, c in zip(name_at, (0, 1, 1, 3), offsets, contents):
        data += struct.pack(section_header, name, kind, 0, 0, offset, len(c), 0, 0, 1, 0)
    data[:16] = b"\x7fELF" + bytes([elf_class, 1, 1]) + bytes(9)
    struct.pack_into(header, data, 16, 1, 183, 1, 0, 0, shoff, 0, ehsize, 0, 0, shentsize, len(names), 3)
    return bytes(data)


def kernel_image(pem):
    return (b"\0" * 4096 + f"Linux version {RELEASE} (kario@build) (gcc 15) #1 SMP PREEMPT\n".encode()
            + os.urandom(2048) + cert_der(pem) + os.urandom(2048))


def cpio(files):
    """A newc cpio archive of files {path: data}, their directories first, as
    OE writes an initramfs."""
    dirs = set()
    for p in files:
        d = os.path.dirname(p)
        while d:
            dirs.add(d)
            d = os.path.dirname(d)
    entries = ([(f"./{d}", 0o40755, b"") for d in sorted(dirs)] + [(f"./{p}", 0o100644, files[p]) for p in sorted(files)]
               + [("TRAILER!!!", 0, b"")])
    out = b""
    for ino, (name, mode, data) in enumerate(entries, 1):
        n = name.encode() + b"\0"
        head = b"070701" + b"".join(b"%08X" % v for v in (ino, mode, 0, 0, 1, 0, len(data), 0, 0, 0, 0, len(n), 0))
        out += head + n + bytes(-(len(head) + len(n)) % 4) + data + bytes(-len(data) % 4)
    return out + bytes(-len(out) % 512)


def run_check(root, kernels, cert=None, initramfs=()):
    args = [sys.executable, CHECK]
    for k in kernels:
        args += ["--kernel", k]
    if cert:
        args += ["--cert", cert]
    for f in initramfs:
        args += ["--initramfs", f]
    r = subprocess.run(args + [root], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    return r.returncode, r.stdout


class Check(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.dir = tempfile.mkdtemp(prefix="modsig-test-")
        cls.ours = keys(os.path.join(cls.dir, "ours"))
        cls.theirs = keys(os.path.join(cls.dir, "theirs"))
        image = kernel_image(cls.ours)
        cls.image = cls.write("Image", image)
        cls.gz = cls.write("Image.gz", gzip.compress(image))
        # Header version 0, page size 4096: the kernel (Image.gz and the
        # device tree) at the second page.
        dtb = b"\xd0\x0d\xfe\xed" + os.urandom(500)
        kernel = gzip.compress(image) + dtb
        header = b"ANDROID!" + struct.pack("<10I", len(kernel), 0x8000, 0, 0x1000000, 0, 0xf00000, 0x100, 4096, 0, 0)
        cls.boot = cls.write("boot.img", header.ljust(4096, b"\0") + kernel.ljust(-(-len(kernel) // 4096) * 4096, b"\0"))
        cls.other = cls.write("Image-other", image.replace(cert_der(cls.ours), cert_der(cls.theirs)))

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.dir)

    @classmethod
    def write(cls, name, data):
        path = os.path.join(cls.dir, name)
        with open(path, "wb") as f:
            f.write(data)
        return path

    def modules(self, mods, release=RELEASE):
        root = tempfile.mkdtemp(dir=self.dir)
        for rel, data in mods.items():
            path = os.path.join(root, release, "kernel", rel)
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, "wb") as f:
                f.write(data)
        return root

    def run_check(self, root, *kernels, cert=None, initramfs=()):
        return run_check(root, kernels or (self.image,), cert, initramfs)

    def initramfs(self, name, mods, release=RELEASE, compress=gzip.compress, top="lib/modules"):
        """An initramfs with mods {path below <top>/<release>: data}."""
        files = {"init": b"#!/bin/sh\n", f"{top}/README": b"not a module\n"}
        files.update({f"{top}/{release}/{rel}": data for rel, data in mods.items()})
        return self.write(name, compress(cpio(files)))

    def signed(self, name, pem=None, **kw):
        return sign(module_body(name), pem or self.ours, self.dir, **kw)

    def test_signed_with_the_kernel_key(self):
        root = self.modules({"drivers/rtc/rtc-pm8xxx.ko": self.signed("rtc_pm8xxx"),
                             "net/qrtr/qrtr.ko": self.signed("qrtr", keyid=True),
                             "net/netfilter/nft_ct.ko": self.signed("nft_ct", attrs=True)})
        for kernels in ((self.image,), (self.gz,), (self.boot,), (self.gz, self.boot)):
            rc, out = self.run_check(root, *kernels, cert=self.ours)
            self.assertEqual(rc, 0, out)
            self.assertIn("3 modules for Linux " + RELEASE, out)
            self.assertIn("Kario kernel modules (development)", out)
            self.assertIn("PASS", out)
        rc, out = self.run_check(root)
        self.assertEqual(rc, 0, out)

    def test_signed_by_another_build(self):
        # What the 6T refused: every module signed with the other build's key.
        root = self.modules({"drivers/rtc/rtc-pm8xxx.ko": self.signed("rtc_pm8xxx", self.theirs),
                             "drivers/power/supply/bq27xxx_battery.ko": self.signed("bq27xxx_battery", self.theirs)})
        rc, out = self.run_check(root, self.boot)
        self.assertEqual(rc, 1, out)
        self.assertIn("rtc-pm8xxx.ko: signed by a key the kernel does not have: Kario kernel modules (development) (issuer), serial", out)
        self.assertIn("FAIL", out)
        rc, out = self.run_check(self.modules({"a.ko": self.signed("a", self.theirs, keyid=True)}))
        self.assertEqual(rc, 1, out)
        self.assertIn("signed by a key the kernel does not have: key identifier", out)

    def test_unsigned_and_changed(self):
        good = self.signed("rtc_pm8xxx")
        flipped = bytearray(good)
        flipped[100] ^= 1
        root = self.modules({"unsigned.ko": module_body("unsigned"), "changed.ko": bytes(flipped),
                             "appended.ko": good + b"\n", "ok.ko": good})
        rc, out = self.run_check(root, cert=self.ours)
        self.assertEqual(rc, 1, out)
        self.assertIn("unsigned.ko: unsigned", out)
        self.assertIn("appended.ko: unsigned", out)
        self.assertIn("changed.ko: signature does not verify", out)
        self.assertNotIn("ok.ko", out)
        self.assertIn("(3 problems)", out)

    def test_signed_attributes_changed(self):
        good = bytearray(self.signed("nft_ct", attrs=True))
        good[100] ^= 1
        rc, out = self.run_check(self.modules({"nft_ct.ko": bytes(good)}))
        self.assertEqual(rc, 1, out)
        self.assertIn("nft_ct.ko: signature does not verify", out)

    def test_another_release(self):
        root = self.modules({"a.ko": self.signed("a")}, release="6.18.54-yocto-standard")
        rc, out = self.run_check(root)
        self.assertEqual(rc, 1, out)
        self.assertIn("for Linux 6.18.54-yocto-standard, the kernel is " + RELEASE, out)

    def test_a_kernel_without_the_certificate(self):
        root = self.modules({"a.ko": self.signed("a")})
        rc, out = self.run_check(root, self.other, cert=self.ours)
        self.assertEqual(rc, 1, out)
        self.assertIn("the kernel does not carry the certificate of " + self.ours, out)
        # Two kernels that trust different keys: no module verifies against both.
        rc, out = self.run_check(root, self.image, self.other)
        self.assertEqual(rc, 1, out)
        self.assertIn("no certificate", out)

    def test_no_modules(self):
        rc, out = self.run_check(os.path.join(self.dir, "none"), cert=self.ours)
        self.assertEqual(rc, 0, out)
        self.assertIn("no modules to check", out)

    def test_a_boot_image_cut_short(self):
        # Before, a header cut short escaped as struct.error: a traceback and no FAIL line.
        root = self.modules({"a.ko": self.signed("a")})
        with open(self.boot, "rb") as f:
            boot = f.read()
        for name, data, why in (("header.img", boot[:30], "an Android boot image too short for its header (30 bytes)"),
                                ("kernel.img", boot[:6000], "an Android boot image shorter than the kernel its header gives")):
            rc, out = self.run_check(root, self.write(name, data), cert=self.ours)
            self.assertEqual(rc, 1, out)
            self.assertIn(why, out)
            self.assertIn("phone-modsig-check: FAIL", out)
            self.assertNotIn("Traceback", out)

    def test_the_initramfs(self):
        rootfs = self.modules({"a.ko": self.signed("a")})
        mods = {"kernel/b.ko": self.signed("b"), "updates/c.ko": self.signed("c", keyid=True)}
        for f in (self.initramfs("good.cpio.gz", mods), self.initramfs("good.cpio.xz", mods, compress=lzma.compress),
                  self.initramfs("good.cpio", mods, compress=bytes),
                  # usrmerge: /lib a link to usr/lib, the modules under usr/lib/modules (what OE's QEMU build has).
                  self.initramfs("usrmerge.cpio.gz", mods, top="usr/lib/modules")):
            rc, out = self.run_check(rootfs, cert=self.ours, initramfs=(f,))
            self.assertEqual(rc, 0, out)
            self.assertIn("1 modules for Linux " + RELEASE, out)
            self.assertIn(f"{f}: 2 modules for Linux {RELEASE}; signed by Kario kernel modules (development)", out)
            self.assertIn("PASS", out)
        none = self.initramfs("none.cpio.gz", {})
        rc, out = self.run_check(rootfs, cert=self.ours, initramfs=(none,))
        self.assertEqual(rc, 0, out)
        self.assertIn(none + ": no modules in it", out)

    def test_modules_of_the_initramfs_the_kernel_refuses(self):
        rootfs = self.modules({"a.ko": self.signed("a")})
        bad = self.initramfs("bad.cpio.gz", {"kernel/u.ko": module_body("u"), "kernel/t.ko": self.signed("t", self.theirs),
                                             "kernel/ok.ko": self.signed("ok")})
        other = self.initramfs("other.cpio.gz", {"kernel/o.ko": self.signed("o")}, release="6.18.54-yocto-standard")
        merged = self.initramfs("merged.cpio.gz", {"updates/m.ko": module_body("m")}, top="usr/lib/modules")
        rc, out = self.run_check(rootfs, cert=self.ours, initramfs=(bad, other, merged))
        self.assertEqual(rc, 1, out)
        self.assertIn(f"{RELEASE}/kernel/u.ko in bad.cpio.gz: unsigned", out)
        self.assertIn(f"{RELEASE}/kernel/t.ko in bad.cpio.gz: signed by a key the kernel does not have", out)
        self.assertIn("6.18.54-yocto-standard/kernel/o.ko in other.cpio.gz: for Linux 6.18.54-yocto-standard, "
                      "the kernel is " + RELEASE, out)
        self.assertIn(f"{RELEASE}/updates/m.ko in merged.cpio.gz: unsigned", out)
        self.assertNotIn("ok.ko", out)
        self.assertIn("(4 problems)", out)

    def test_an_initramfs_it_cannot_read(self):
        # The root file system's modules are still checked.
        rootfs = self.modules({"a.ko": self.signed("a")})
        whole = cpio({f"lib/modules/{RELEASE}/kernel/b.ko": self.signed("b")})
        for name, data, why in (("cut.cpio", whole[:2000], "cut.cpio: a cpio archive cut short in ./lib/modules/"),
                                ("cut.cpio.gz", gzip.compress(whole)[:500], "cut.cpio.gz: Compressed file ended"),
                                ("x.cpio.zst", b"\x28\xb5\x2f\xfd" + os.urandom(100),
                                 "x.cpio.zst: not a cpio archive, nor one compressed in a way this check reads"),
                                ("junk.cpio.gz", gzip.compress(b"070701" + b"x" * 200), "junk.cpio.gz: a broken cpio header at byte 0")):
            rc, out = self.run_check(rootfs, cert=self.ours, initramfs=(self.write(name, data),))
            self.assertEqual(rc, 1, out)
            self.assertIn(why, out)
            self.assertIn("1 modules for Linux " + RELEASE, out)
            self.assertNotIn("Traceback", out)


class Sign(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.dir = tempfile.mkdtemp(prefix="modsign-test-")
        cls.ours = keys(os.path.join(cls.dir, "ours"))
        cls.theirs = keys(os.path.join(cls.dir, "theirs"))
        cls.image = cls.write("Image", kernel_image(cls.ours))
        cls.build = cls.kernel_build("kernel-build-artifacts")
        cls.strip = cls.write("strip", STRIP.encode(), 0o755)

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.dir)

    @classmethod
    def write(cls, rel, data, mode=0o644):
        path = os.path.join(cls.dir, rel)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "wb") as f:
            f.write(data)
        os.chmod(path, mode)
        return path

    @classmethod
    def kernel_build(cls, name, config='CONFIG_MODULE_SIG=y\nCONFIG_MODULE_SIG_HASH="sha512"\n', leave_out=()):
        """A kernel build directory as do_shared_workdir and make-mod-scripts leave it."""
        files = {".config": config.encode(), "include/config/kernel.release": (RELEASE + "\n").encode(),
                 "certs/signing_key.x509": cert_der(cls.ours), "scripts/sign-file": SIGN_FILE.encode()}
        for rel, data in files.items():
            if rel not in leave_out:
                cls.write(os.path.join(name, rel), data, 0o755 if rel.startswith("scripts/") else 0o644)
        return os.path.join(cls.dir, name)

    def setUp(self):
        self.tmp = tempfile.mkdtemp(dir=self.dir)
        self.log = os.path.join(self.tmp, "log")

    def installed(self, files):
        """A recipe's ${D} with files {path: data}."""
        root = os.path.join(self.tmp, "image")
        os.makedirs(root, exist_ok=True)
        for rel, data in files.items():
            path = os.path.join(root, rel)
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, "wb") as f:
                f.write(data)
        return root

    def run_sign(self, root, build=None, key=None):
        args = [sys.executable, SIGN, "--kernel-build", build or self.build, "--key", key or self.ours,
                "--strip", self.strip, "--libdir", "/sysroot-native/usr/lib", root]
        r = subprocess.run(args, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
                           env=dict(os.environ, MODSIGN_TEST_LOG=self.log))
        return r.returncode, r.stdout

    def calls(self):
        if not os.path.exists(self.log):
            return []
        with open(self.log) as f:
            return f.read().splitlines()

    def test_signs_what_the_recipe_installs(self):
        files = {f"lib/modules/{RELEASE}/updates/a.ko": elf_module({"name": "a", "vermagic": VERMAGIC}),
                 f"lib/modules/{RELEASE}/extra/b.ko": elf_module({"vermagic": VERMAGIC, "name": "b"}, elf_class=1),
                 "usr/share/doc/phone-modtest/README": b"DEBUGINFO\n"}
        root = self.installed(files)
        rc, out = self.run_sign(root)
        self.assertEqual(rc, 0, out)
        self.assertIn(f"phone-modsign: lib/modules/{RELEASE}/updates/a.ko: signed (sha512) for Linux {RELEASE}", out)
        a, b = (os.path.join(root, f"lib/modules/{RELEASE}/{m}") for m in ("updates/a.ko", "extra/b.ko"))
        cert = os.path.join(self.build, "certs", "signing_key.x509")
        calls = self.calls()
        # Each stripped, then signed with the kernel's hash and certificate and the build's key.
        self.assertEqual([c.rsplit(" ", 1)[0] if c.startswith("sign-file") else c for c in calls],
                         [f"strip --strip-debug {b}", f"sign-file sha512 {self.ours} {cert} {b}",
                          f"strip --strip-debug {a}", f"sign-file sha512 {self.ours} {cert} {a}"])
        for c in calls[1::2]:
            self.assertTrue(c.rsplit(" ", 1)[1].startswith("/sysroot-native/usr/lib"), c)
        for path in (a, b):
            with open(path, "rb") as f:
                data = f.read()
            self.assertNotIn(b"DEBUGINFO", data)
            self.assertEqual(data.count(MARKER), 1)
        with open(os.path.join(root, "usr/share/doc/phone-modtest/README"), "rb") as f:
            self.assertEqual(f.read(), b"DEBUGINFO\n")
        rc, out = run_check(os.path.join(root, "lib", "modules"), (self.image,), self.ours)
        self.assertEqual(rc, 0, out)
        self.assertIn("2 modules for Linux " + RELEASE, out)
        self.assertIn("PASS", out)

    def test_a_signature_it_has_is_replaced(self):
        # A vendor's module signed with another key; then this step run again.
        path = f"lib/modules/{RELEASE}/extra/vendor.ko"
        root = self.installed({path: sign(elf_module({"vermagic": VERMAGIC}), self.theirs, self.tmp)})
        for _ in range(2):
            rc, out = self.run_sign(root)
            self.assertEqual(rc, 0, out)
            with open(os.path.join(root, path), "rb") as f:
                self.assertEqual(f.read().count(MARKER), 1)
            rc, out = run_check(os.path.join(root, "lib", "modules"), (self.image,), self.ours)
            self.assertEqual(rc, 0, out)
            self.assertIn("PASS", out)

    def test_a_module_of_another_kernel_stops_it(self):
        good = elf_module({"vermagic": VERMAGIC})
        root = self.installed({f"lib/modules/{RELEASE}/extra/good.ko": good,
                               f"lib/modules/{RELEASE}/extra/vendor.ko":
                                   elf_module({"vermagic": "4.9.337-perf SMP preempt mod_unload modversions aarch64"})})
        rc, out = self.run_sign(root)
        self.assertEqual(rc, 1, out)
        self.assertIn(f"phone-modsign: lib/modules/{RELEASE}/extra/vendor.ko: built for Linux 4.9.337-perf "
                      f"(vermagic '4.9.337-perf SMP preempt mod_unload modversions aarch64'), the kernel is {RELEASE}", out)
        self.assertEqual(self.calls(), [])
        with open(os.path.join(root, f"lib/modules/{RELEASE}/extra/good.ko"), "rb") as f:
            self.assertEqual(f.read(), good)

    def test_what_is_no_module_stops_it(self):
        root = self.installed({"m/text.ko": b"not an ELF file",
                               "m/cut.ko": b"\x7fELF\x02\x01\x01" + bytes(9),
                               "m/no-modinfo.ko": elf_module({"vermagic": VERMAGIC}, section=".rodata"),
                               "m/no-vermagic.ko": elf_module({"name": "x"}),
                               "m/half-signed.ko": elf_module({"vermagic": VERMAGIC})
                                                   + struct.pack(">BBBBB3xI", 0, 0, 2, 0, 0, 1 << 20) + MARKER,
                               "m/xz.ko.xz": lzma.compress(elf_module({"vermagic": VERMAGIC}))})
        rc, out = self.run_sign(root)
        self.assertEqual(rc, 1, out)
        for line in ("m/text.ko: not an ELF file", "m/cut.ko: a broken ELF file",
                     "m/no-modinfo.ko: no .modinfo section: not a kernel module",
                     "m/no-vermagic.ko: no vermagic in its .modinfo section",
                     "m/half-signed.ko: a signature marker without a whole signature before it",
                     "m/xz.ko.xz: compressed: sign-file signs a module before it is compressed"):
            self.assertIn("phone-modsign: " + line, out)
        self.assertNotIn("Traceback", out)
        self.assertEqual(self.calls(), [])

    def test_what_it_cannot_sign_with(self):
        root = self.installed({f"lib/modules/{RELEASE}/extra/a.ko": elf_module({"vermagic": VERMAGIC})})
        for build, why in (
                (self.kernel_build("no-config", leave_out=(".config",)), "the kernel's do_shared_workdir copies it"),
                (self.kernel_build("no-hash", config="# CONFIG_MODULE_SIG is not set\n"),
                 "has no CONFIG_MODULE_SIG_HASH: the kernel checks no module signatures"),
                (self.kernel_build("no-cert", leave_out=("certs/signing_key.x509",)), "from a kernel that signs modules"),
                (self.kernel_build("no-sign-file", leave_out=("scripts/sign-file",)), "make-mod-scripts builds it")):
            rc, out = self.run_sign(root, build=build)
            self.assertEqual(rc, 1, out)
            self.assertIn(why, out)
        rc, out = self.run_sign(root, key=os.path.join(self.tmp, "none.pem"))
        self.assertEqual(rc, 1, out)
        self.assertIn("no kernel module signing key", out)
        # Another build's key: sign-file refuses a key that is not the certificate's.
        rc, out = self.run_sign(root, key=self.theirs)
        self.assertEqual(rc, 1, out)
        self.assertIn("private key does not match certificate", out)
        self.assertEqual([c.split(" ")[0] for c in self.calls()], ["strip", "sign-file"])

    def test_no_modules(self):
        root = self.installed({"usr/bin/tool": b"#!/bin/sh\n"})
        rc, out = self.run_sign(root)
        self.assertEqual(rc, 0, out)
        self.assertIn("phone-modsign: no kernel modules under " + root, out)
        self.assertEqual(self.calls(), [])


class Keys(unittest.TestCase):
    def test_a_module_key_cut_short_is_made_again(self):
        # A full disk as the key is written: a cat that writes part of it.
        tmp = tempfile.mkdtemp(prefix="modsig-test-")
        self.addCleanup(shutil.rmtree, tmp)
        bin_dir = os.path.join(tmp, "bin")
        os.mkdir(bin_dir)
        with open(os.path.join(bin_dir, "cat"), "w") as f:
            f.write('#!/bin/sh\nhead -c 100 "$1"\nexit 1\n')
        os.chmod(os.path.join(bin_dir, "cat"), 0o755)
        d = os.path.join(tmp, "keys")
        env = dict(os.environ, PATH=bin_dir + os.pathsep + os.environ["PATH"])
        r = subprocess.run(["sh", os.path.join(HERE, "ota-keys.sh"), d], env=env, capture_output=True, text=True)
        self.assertNotEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertFalse(os.path.exists(os.path.join(d, "kernel-modules.pem")))
        pem = keys(d)
        subprocess.run(["openssl", "pkey", "-in", pem, "-noout"], check=True, capture_output=True)
        self.assertTrue(cert_der(pem))


if __name__ == "__main__":
    unittest.main()
