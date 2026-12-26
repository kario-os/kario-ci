#!/usr/bin/env python3
"""Host tests of the OnePlus 6T's U-Boot (39-oneplus-6t.md §5.1), without a
phone or bitbake.

The image check (fajita-uboot.py): a boot image laid out as the recipe
makes it passes, and each field ABL or Kario's chain needs, made wrong,
is refused for its own reason; its AVB key in avbtool's format is byte
for byte the vendored avbtool's (with openssl). kario_bootimg.c, the part
of kario_boot that reads the boot image, ABL's GPT attributes and ABL's
command line, compiled here (cc -std=c99 -Wall -Wextra -Werror) and run on
images, GPTs and command lines made here. The sources agree: the board
name, the environment, the panel against the board file, the recipe, kas
file and Kconfig patches, and the boot image's page size and offsets
against the 6T's machine in kario-bsp (KARIO_BSP_LAYERS, which make test
gives; skipped without). FAJITA_UBOOT=<u-boot-oneplus-fajita.img>
(FAJITA_UBOOT_KEY=<avb.pub.pem>) also checks a built image.

    fajita-uboot-test.py
"""
import base64
import gzip
import importlib.util
import os
import random
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import unittest
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
UBOOT = os.path.join(HERE, "meta-phone", "recipes-bsp", "u-boot")
FILES = os.path.join(UBOOT, "files")
POLICY = os.path.join(ROOT, "boot", "policy")
spec = importlib.util.spec_from_file_location("fajita_uboot", os.path.join(HERE, "fajita-uboot.py"))
fu = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fu)
sys.path.insert(0, os.path.join(ROOT, "tools"))
import sku  # noqa: E402

FB_SIZE = 1080 * 2340 * 4

HELPER = r"""
#include "kario_bootimg.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static uint8_t *slurp(const char *path, size_t *len)
{
	FILE *f = fopen(path, "rb");
	uint8_t *b;
	long n;

	if (!f || fseek(f, 0, SEEK_END) || (n = ftell(f)) < 0 || fseek(f, 0, SEEK_SET))
		exit(2);
	b = malloc((size_t)n + 1);
	if (!b || fread(b, 1, (size_t)n, f) != (size_t)n)
		exit(2);
	fclose(f);
	*len = (size_t)n;
	return b;
}

static const char *color(enum kbp_color c)
{
	return kbp_color_word(c);
}

int main(int argc, char **argv)
{
	size_t len, at = 0, size = 0;
	uint8_t *b;

	if (argc == 3 && !strcmp(argv[1], "image")) {
		struct kbi_image img;
		int rc;

		b = slurp(argv[2], &len);
		rc = kbi_image(b, len, &img);
		if (rc)
			printf("%d\n", rc);
		else
			printf("%d %lu %lu %lu %llu %llu %llu %s\n", rc, (unsigned long)img.page,
			       (unsigned long)img.kernel_size, (unsigned long)img.ramdisk_size,
			       (unsigned long long)img.kernel_at, (unsigned long long)img.ramdisk_at,
			       (unsigned long long)img.size, img.name);
	} else if (argc == 3 && !strcmp(argv[1], "dtb")) {
		int rc;

		b = slurp(argv[2], &len);
		rc = kbi_appended_dtb(b, len, &at, &size);
		printf("%d %lu %lu\n", rc, (unsigned long)at, (unsigned long)size);
	} else if (argc == 5 && !strcmp(argv[1], "gpt")) {
		size_t bs = (size_t)atoi(argv[3]);
		struct kbi_gpt g;
		struct kbp_slot s;
		uint64_t attrs = 0;
		int rc, active;

		b = slurp(argv[2], &len);
		if (len < 2 * bs || kbi_gpt_header(b + bs, bs, &g)) {
			printf("header\n");
			return 0;
		}
		if (g.entries_lba * bs + (uint64_t)g.count * g.size > len) {
			printf("short\n");
			return 0;
		}
		rc = kbi_gpt_attrs(&g, b + g.entries_lba * bs, (size_t)g.count * g.size, argv[4], &attrs);
		if (rc) {
			printf("%d\n", rc);
			return 0;
		}
		active = kbi_slot_marks(attrs, &s);
		printf("0 %016llx %d %d %d\n", (unsigned long long)attrs, active, s.successful, s.unbootable);
	} else if (argc == 4 && !strcmp(argv[1], "words")) {
		char fwd[1024], v[16];
		char slot = kbi_abl_slot(argv[2]);
		int n = kbi_forward(argv[2], fwd, (size_t)atoi(argv[3]));
		int w = kbi_word(argv[2], "androidboot.verifiedbootstate=", v, sizeof(v));

		printf("slot=%c\n", slot ? slot : '-');
		printf("unlocked=%d\n", kbi_abl_unlocked(argv[2]));
		printf("color=%s,%s,%s,%s\n", color(kbi_color(argv[2], KBP_GREEN)), color(kbi_color(argv[2], KBP_YELLOW)),
		       color(kbi_color(argv[2], KBP_ORANGE)), color(kbi_color(argv[2], KBP_RED)));
		printf("forward=%d:%s\n", n, fwd);
		printf("state=%d:%s\n", w, v);
	} else {
		return 2;
	}
	return 0;
}
"""


def compiler():
    for cc in (os.environ.get("CC14"), os.environ.get("CC"), "cc", "gcc"):
        if cc and shutil.which(cc.split()[0]):
            return cc.split()
    return None


def u32s(*v):
    return struct.pack(f">{len(v)}I", *v)


def strs(*s):
    return b"".join(x.encode() + b"\0" for x in s)


def build_fdt(root):
    """A flattened device tree of nested dicts: a dict is a node, bytes a
    property."""
    strings, offs, body = bytearray(), {}, bytearray()

    def pad():
        body.extend(b"\0" * (-len(body) % 4))

    def node(name, d):
        body.extend(struct.pack(">I", 1) + name.encode() + b"\0")
        pad()
        for k, v in d.items():
            if not isinstance(v, dict):
                if k not in offs:
                    offs[k] = len(strings)
                    strings.extend(k.encode() + b"\0")
                body.extend(struct.pack(">III", 3, len(v), offs[k]) + v)
                pad()
        for k, v in d.items():
            if isinstance(v, dict):
                node(k, v)
        body.extend(struct.pack(">I", 2))

    node("", root)
    body.extend(struct.pack(">I", 9))
    off_struct = 40 + 16
    off_strings = off_struct + len(body)
    total = off_strings + len(strings)
    head = struct.pack(">10I", 0xD00DFEED, total, off_struct, off_strings, 40, 17, 16, 0, len(strings), len(body))
    return head + bytes(16) + bytes(body) + bytes(strings)


def tree():
    return {
        "#address-cells": u32s(2),
        "#size-cells": u32s(2),
        "model": strs("OnePlus 6T"),
        "compatible": strs("oneplus,fajita", "qcom,sdm845"),
        "qcom,msm-id": u32s(0x141, 0x20001),
        "qcom,board-id": u32s(8, 0, 18801, 41),
        "chosen": {
            "#address-cells": u32s(2),
            "#size-cells": u32s(2),
            "ranges": b"",
            "framebuffer@9d400000": {
                "compatible": strs("simple-framebuffer"),
                "reg": u32s(0, 0x9D400000, 0, FB_SIZE),
                "width": u32s(1080),
                "height": u32s(2340),
                "stride": u32s(1080 * 4),
                "format": strs("a8r8g8b8"),
            },
        },
        "reserved-memory": {
            "#address-cells": u32s(2),
            "#size-cells": u32s(2),
            "ranges": b"",
            "memory@9d400000": {"reg": u32s(0, 0x9D400000, 0, 0x2400000)},
        },
    }


def cpio(*names):
    out = bytearray()
    for i, n in enumerate([".", *names, "TRAILER!!!"]):
        nb = n.encode() + b"\0"
        mode = 0o40755 if n == "." else 0 if n == "TRAILER!!!" else 0o100644
        out += b"070701" + b"".join(b"%08x" % v for v in (i, mode, 0, 0, 1, 0, 0, 0, 0, 0, 0, len(nb), 0)) + nb
        out += b"\0" * (-len(out) % 4)
    return bytes(out)


def der(tag, body):
    n = len(body)
    size = bytes([n]) if n < 128 else bytes([0x80 | (n.bit_length() + 7) // 8]) + n.to_bytes((n.bit_length() + 7) // 8, "big")
    return bytes([tag]) + size + body


def spki_pem(n, e=65537):
    rsa = der(0x30, der(2, n.to_bytes(n.bit_length() // 8 + 1, "big")) + der(2, e.to_bytes(e.bit_length() // 8 + 1, "big")))
    alg = der(0x30, der(6, bytes.fromhex("2a864886f70d010101")) + der(5, b""))
    b64 = base64.b64encode(der(0x30, alg + der(3, b"\0" + rsa))).decode()
    return "-----BEGIN PUBLIC KEY-----\n" + "\n".join(b64[i:i + 64] for i in range(0, len(b64), 64)) + "\n-----END PUBLIC KEY-----\n"


def modulus(seed):
    r = random.Random(seed)
    return r.getrandbits(4096) | 1 << 4095 | 1


KEY = modulus(1)
ENV = fu.env_lines()


def payload(version=b"U-Boot 2026.01 (Dec 11 2026 - 00:00:00 +0000)", env=None, key=KEY, magic=b"ARM\x64"):
    head = bytearray(64)
    head[56:60] = magic
    blob = b"".join(line.encode() + b"\0" for line in (ENV if env is None else env)) + b"\0"
    return bytes(head) + bytes(100) + version + b"\0" + blob + (fu.avb_key(key) if key else b"") + bytes(64)


def kernel(uboot=None, dtb=None):
    return gzip.compress(payload() if uboot is None else uboot, mtime=0) + (build_fdt(tree()) if dtb is None else dtb)


def image(kern=None, ramdisk=None, page=4096, version=0, name=b"kario-u-boot", cmdline=b"", extra=b"",
          addrs=(0x8000, 0x1000000, 0x100), second_addr=0, second=b""):
    kern = kernel() if kern is None else kern
    ramdisk = cpio() if ramdisk is None else ramdisk
    head = struct.pack("<8s10I16s512s32s1024s", b"ANDROID!", len(kern), addrs[0], len(ramdisk), addrs[1], len(second),
                       second_addr, addrs[2], page, version, 0, name, cmdline, b"", extra)

    def padded(b):
        return b + b"\0" * (-len(b) % page)

    return padded(head) + padded(kern) + padded(ramdisk) + (padded(second) if second else b"")


def with_tree(change):
    t = tree()
    change(t)
    return image(kernel(dtb=build_fdt(t)))


class Check(unittest.TestCase):
    def problems(self, img, key=spki_pem(KEY), env=None):
        return fu.check(img, key, env)

    def test_the_recipes_layout_passes(self):
        self.assertEqual(self.problems(image()), [])
        self.assertEqual(self.problems(image(), key=None), [])

    def test_mkbootimg_second_address_passes(self):
        self.assertEqual(self.problems(image(second_addr=0x00F00000)), [])
        self.assertEqual(self.problems(image(second_addr=0)), [])

    def test_each_wrong_field_has_its_reason(self):
        def fb(prop, value):
            return lambda t: t["chosen"]["framebuffer@9d400000"].__setitem__(prop, value)

        cases = [
            ("magic", b"ANDROIX!" + image()[8:], "not an Android boot image"),
            ("header version", image(version=2), "header version 2, not 0"),
            ("page size", image(page=2048), "page size 2048, not 4096"),
            ("kernel offset", image(addrs=(0x80000, 0x1000000, 0x100)), "kernel address 0x00080000, not 0x00008000"),
            ("ramdisk offset", image(addrs=(0x8000, 0x2000000, 0x100)), "ramdisk address 0x02000000, not 0x01000000"),
            ("tags offset", image(addrs=(0x8000, 0x1000000, 0x1000)), "tags address 0x00001000, not 0x00000100"),
            ("second address", image(second_addr=0x1234), "second address 0x00001234"),
            ("second stage", image(second=b"x"), "a second stage of 1 bytes"),
            ("board name", image(name=b"fajita"), "board name 'fajita', not 'kario-u-boot'"),
            ("root=", image(cmdline=b"root=/dev/sda17"), "root= on the command line"),
            ("root= in extra", image(extra=b"root=PARTLABEL=system"), "root= on the command line"),
            ("command line", image(cmdline=b"console=ttyMSM0"), "a command line ('console=ttyMSM0')"),
            ("64 MiB", image() + bytes(64 << 20), "larger than the 64 MiB boot partition"),
            ("parts", image()[:4096 * 2], "beyond the image's"),
            ("gzip", image(kern=payload() + build_fdt(tree())), "the kernel is not gzip"),
            ("arm64 Image", image(kern=kernel(uboot=payload(magic=b"ARM\0"))), "not an arm64 Image"),
            ("U-Boot version", image(kern=kernel(uboot=payload(version=b"U-Boot 2025.10"))), "older than 2026.01"),
            ("no U-Boot", image(kern=kernel(uboot=payload(version=b"Linux"))), "no U-Boot version string"),
            ("environment", image(kern=kernel(uboot=payload(env=ENV[:-1] + ["bootcmd=run distro_bootcmd"]))),
             f"the default environment lacks {ENV[-1]!r}"),
            ("no device tree", image(kern=kernel(dtb=b"")), "no device tree at the kernel's end"),
            ("device tree not at the end", image(kern=kernel(dtb=build_fdt(tree()) + b"\0\0\0\0")),
             "no device tree at the kernel's end"),
            ("compatible", with_tree(lambda t: t.__setitem__("compatible", strs("oneplus,enchilada", "qcom,sdm845"))),
             "compatible ['oneplus,enchilada', 'qcom,sdm845']"),
            ("msm-id", with_tree(lambda t: t.__setitem__("qcom,msm-id", u32s(0x141, 0x10000))), "qcom,msm-id"),
            ("board-id", with_tree(lambda t: t.__setitem__("qcom,board-id", u32s(8, 0, 17819, 22))), "qcom,board-id"),
            ("no framebuffer", with_tree(lambda t: t["chosen"].pop("framebuffer@9d400000")),
             "no /chosen/framebuffer@9d400000"),
            ("framebuffer compatible", with_tree(fb("compatible", strs("simple-fb"))), "the framebuffer's compatible"),
            ("framebuffer width", with_tree(fb("width", u32s(1440))), "the framebuffer's width [1440], not [1080]"),
            ("framebuffer height", with_tree(fb("height", u32s(2280))), "the framebuffer's height [2280], not [2340]"),
            ("framebuffer stride", with_tree(fb("stride", u32s(1080 * 3))), "the framebuffer's stride"),
            ("framebuffer format", with_tree(fb("format", strs("r5g6b5"))), "the framebuffer's format ['r5g6b5']"),
            ("framebuffer reg", with_tree(fb("reg", u32s(0, 0x9C000000, 0, FB_SIZE))), "the framebuffer's reg"),
            ("splash reservation", with_tree(lambda t: t["reserved-memory"].pop("memory@9d400000")),
             "no reserved memory covers the framebuffer"),
            ("splash too small", with_tree(lambda t: t["reserved-memory"]["memory@9d400000"].__setitem__(
                "reg", u32s(0, 0x9D400000, 0, 0x100000))), "no reserved memory covers the framebuffer"),
            ("splash no-map", with_tree(lambda t: t["reserved-memory"]["memory@9d400000"].__setitem__("no-map", b"")),
             "/reserved-memory/memory@9d400000 is no-map"),
            ("ramdisk not cpio", image(ramdisk=b"\x1f\x8b" + bytes(30)), "the ramdisk is not a cpio archive"),
            ("ramdisk with a file", image(ramdisk=cpio("init")), "the ramdisk holds ['init']"),
            ("another key", image(kern=kernel(uboot=payload(key=modulus(2)))),
             "U-Boot does not carry the AVB key in avbtool's public key format"),
        ]
        for what, img, reason in cases:
            with self.subTest(what):
                got = self.problems(img)
                self.assertTrue(any(reason in p for p in got), got)
                self.assertNotEqual(self.problems(image()), got)

    def test_the_key_in_another_format_is_refused(self):
        raw = payload(key=None) + KEY.to_bytes(512, "big")
        got = self.problems(image(kern=kernel(uboot=raw)))
        self.assertEqual(got, ["U-Boot does not carry the AVB key in avbtool's public key format"])

    def test_a_key_avbtool_cannot_take_is_refused(self):
        self.assertIn("the AVB key's exponent is 3: avbtool takes only 65537",
                      self.problems(image(), key=spki_pem(KEY, 3)))
        self.assertTrue(any("not an RSA public key" in p for p in self.problems(image(), key="no key")))

    def test_the_avb_key_is_avbtools(self):
        openssl = shutil.which("openssl")
        if not openssl:
            self.skipTest("no openssl")
        avbtool = os.path.join(HERE, "meta-phone", "recipes-devtools", "avbtool", "files", "avbtool.py")
        with tempfile.TemporaryDirectory() as t:
            key, pub, out = (os.path.join(t, n) for n in ("k.pem", "pub.pem", "out.bin"))
            subprocess.run([openssl, "genrsa", "-out", key, "2048"], check=True, capture_output=True)
            subprocess.run([openssl, "rsa", "-in", key, "-pubout", "-out", pub], check=True, capture_output=True)
            subprocess.run([sys.executable, avbtool, "extract_public_key", "--key", pub, "--output", out], check=True)
            with open(pub) as f, open(out, "rb") as g:
                self.assertEqual(fu.avb_key(fu.rsa_public(f.read())[0]), g.read())

    def test_the_command(self):
        with tempfile.TemporaryDirectory() as t:
            good, bad, key = (os.path.join(t, n) for n in ("good.img", "bad.img", "avb.pub.pem"))
            for path, data in ((good, image()), (bad, image(name=b"fajita", cmdline=b"root=/dev/sda17"))):
                with open(path, "wb") as f:
                    f.write(data)
            with open(key, "w") as f:
                f.write(spki_pem(KEY))
            cmd = [sys.executable, os.path.join(HERE, "fajita-uboot.py"), "check"]
            r = subprocess.run(cmd + [good, "--key", key], capture_output=True, text=True)
            self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
            self.assertIn("ok (", r.stdout)
            self.assertIn("U-Boot 2026.01", r.stdout)
            r = subprocess.run(cmd + [bad, "--key", key], capture_output=True, text=True)
            self.assertEqual(r.returncode, 1)
            self.assertEqual(len(r.stdout.splitlines()), 2, r.stdout)
            r = subprocess.run(cmd + [os.path.join(t, "none.img")], capture_output=True, text=True)
            self.assertEqual(r.returncode, 1)

    def test_a_built_image(self):
        path = os.environ.get("FAJITA_UBOOT")
        if not path:
            self.skipTest("FAJITA_UBOOT names no built u-boot-oneplus-fajita.img")
        key = None
        if os.environ.get("FAJITA_UBOOT_KEY"):
            with open(os.environ["FAJITA_UBOOT_KEY"]) as f:
                key = f.read()
        with open(path, "rb") as f:
            self.assertEqual(fu.check(f.read(), key), [])


def gpt_disk(entries, bs=4096, count=128, size=128):
    """A primary GPT: (name, byte 6 of the attributes, in use) entries."""
    ents = bytearray(count * size)
    for i, (name, b6, used) in enumerate(entries):
        e = i * size
        if used:
            ents[e:e + 16] = bytes(range(1, 17))
            ents[e + 16:e + 32] = bytes([i + 1] * 16)
        struct.pack_into("<QQQ", ents, e + 32, 6 + i, 6 + i, b6 << 48 | 1 << 60)
        n = name.encode("utf-16-le")
        ents[e + 56:e + 56 + len(n)] = n
    head = bytearray(92)
    struct.pack_into("<8sIII", head, 0, b"EFI PART", 0x10000, 92, 0)
    struct.pack_into("<QQQQ16sQIII", head, 24, 1, 1000, 6, 900, bytes(16), 2, count, size, zlib.crc32(ents))
    struct.pack_into("<I", head, 16, zlib.crc32(bytes(head)))
    disk = bytearray(bs * 2 + len(ents) + bs)
    disk[bs:bs + 92] = head
    disk[2 * bs:2 * bs + len(ents)] = ents
    return disk


class BootImg(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.mkdtemp()
        cls.helper = None
        cc = compiler()
        if not cc:
            return
        src = os.path.join(cls.tmp, "helper.c")
        with open(src, "w") as f:
            f.write(HELPER)
        exe = os.path.join(cls.tmp, "helper")
        subprocess.run(cc + ["-std=c99", "-Wall", "-Wextra", "-Werror", "-pedantic", "-I", FILES, "-I", POLICY,
                             "-o", exe, src, os.path.join(FILES, "kario_bootimg.c"),
                             os.path.join(POLICY, "kario_bootpolicy.c")], check=True)
        cls.helper = exe

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.tmp)

    def c(self, *args):
        if not self.helper:
            self.skipTest("no C compiler")
        return subprocess.run([self.helper, *args], check=True, capture_output=True, text=True).stdout

    def file(self, data):
        path = os.path.join(self.tmp, f"f{random.getrandbits(32)}")
        with open(path, "wb") as f:
            f.write(data)
        return path

    def test_image(self):
        img = image()
        k = kernel()
        self.assertEqual(self.c("image", self.file(img)).split(),
                         ["0", "4096", str(len(k)), str(len(cpio())), "4096",
                          str(4096 + -(-len(k) // 4096) * 4096), str(len(img)), "kario-u-boot"])
        for bad in (image(version=1), image(page=1024), image(page=3072), b"ANDROIX!" + img[8:], img[:1631]):
            with self.subTest(bad=bad[:48].hex()):
                self.assertEqual(self.c("image", self.file(bad)).split(), ["-1"])
        self.assertEqual(self.c("image", self.file(image(name=b"0123456789abcdef"))).split()[-1], "0123456789abcdef")

    def test_appended_dtb(self):
        gz, dtb = gzip.compress(payload(), mtime=0), build_fdt(tree())
        self.assertEqual(self.c("dtb", self.file(gz + dtb)).split(), ["0", str(len(gz)), str(len(dtb))])
        self.assertEqual(self.c("dtb", self.file(gz + dtb + b"\0")).split()[0], "-1")
        self.assertEqual(self.c("dtb", self.file(gz)).split()[0], "-1")
        decoy = u32s(0xD00DFEED, 12345) + bytes(40)
        self.assertEqual(self.c("dtb", self.file(gz + decoy + dtb)).split(), ["0", str(len(gz + decoy)), str(len(dtb))])

    def test_gpt_attributes(self):
        disk = gpt_disk([("boot_a", 0x40 | 0x04 | 0x03, True), ("boot_b", 0x80 | 0x40, True), ("boot_ab", 0x04, True),
                         ("system_a", 0, True)])
        path = self.file(bytes(disk))
        self.assertEqual(self.c("gpt", path, "4096", "boot_a").split(), ["0", "1047000000000000", "1", "1", "0"])
        self.assertEqual(self.c("gpt", path, "4096", "boot_b").split(), ["0", "10c0000000000000", "0", "0", "1"])
        self.assertEqual(self.c("gpt", path, "4096", "boot_").split(), ["-1"])
        self.assertEqual(self.c("gpt", path, "4096", "boot_abc").split(), ["-1"])
        self.assertEqual(self.c("gpt", self.file(bytes(gpt_disk([("boot_a", 0x38, True)], bs=512))), "512",
                                "boot_a").split(), ["0", "1038000000000000", "0", "0", "0"])

    def test_gpt_crcs_and_unused_entries(self):
        disk = gpt_disk([("boot_a", 0x04, True)])
        head = bytearray(disk)
        head[4096 + 40] ^= 1
        self.assertEqual(self.c("gpt", self.file(bytes(head)), "4096", "boot_a").strip(), "header")
        ents = bytearray(disk)
        ents[2 * 4096 + 56 + 128] ^= 1
        self.assertEqual(self.c("gpt", self.file(bytes(ents)), "4096", "boot_a").strip(), "-1")
        unused = gpt_disk([("boot_a", 0x04, False), ("boot_a", 0x40, True)])
        self.assertEqual(self.c("gpt", self.file(bytes(unused)), "4096", "boot_a").split()[1], "1040000000000000")

    def words(self, cmdline, size=1024):
        return dict(line.split("=", 1) for line in self.c("words", cmdline, str(size)).splitlines())

    def test_abl_words(self):
        line = ("androidboot.slot_suffix=_b androidboot.verifiedbootstate=orange androidboot.serialno=abc123 "
                "androidboot.vbmeta.digest=00ff console=ttyMSM0 androidboot.hardware=qcom androidboot.keymaster=1")
        w = self.words(line)
        self.assertEqual(w["slot"], "b")
        self.assertEqual(w["unlocked"], "1")
        self.assertEqual(w["color"], "orange,orange,orange,red")
        self.assertEqual(w["forward"], "77:androidboot.serialno=abc123 androidboot.hardware=qcom androidboot.keymaster=1")
        self.assertEqual(w["state"], "6:orange")

    def test_abl_slot_and_state_edges(self):
        for line, slot in (("androidboot.slot_suffix=_a androidboot.slot_suffix=_b", "b"),
                           ("androidboot.slot_suffix=_c", "-"), ("androidboot.slot_suffix=b", "-"),
                           ("xandroidboot.slot_suffix=_a", "-"), ("androidboot.slot_suffix=_ab", "-"), ("", "-")):
            with self.subTest(line=line):
                self.assertEqual(self.words(line)["slot"], slot)
        for line, unlocked, color in (("androidboot.verifiedbootstate=green", "0", "green,yellow,orange,red"),
                                      ("androidboot.verifiedbootstate=yellow", "0", "yellow,yellow,orange,red"),
                                      ("androidboot.verifiedbootstate=orangex", "0", "green,yellow,orange,red"),
                                      ("androidboot.verifiedbootstate=orange androidboot.verifiedbootstate=green", "0",
                                       "green,yellow,orange,red"),
                                      ("console=ttyMSM0", "0", "green,yellow,orange,red")):
            with self.subTest(line=line):
                w = self.words(line)
                self.assertEqual((w["unlocked"], w["color"]), (unlocked, color))

    def test_forward_that_does_not_fit(self):
        self.assertEqual(self.words("androidboot.serialno=abc123", 10)["forward"], "-1:")
        self.assertEqual(self.words("androidboot.serialno=abc123", 28)["forward"], "27:androidboot.serialno=abc123")
        self.assertEqual(self.words("androidboot.serialno=abc123", 27)["forward"], "-1:")


def src(*rel):
    with open(os.path.join(ROOT, *rel)) as f:
        return f.read()


class Sources(unittest.TestCase):
    def test_board_name(self):
        self.assertIn(f"--board {fu.BOARD} ", src("yocto", "meta-phone", "recipes-bsp", "u-boot", "u-boot_%.bbappend"))
        self.assertIn(f'#define KBI_UBOOT_NAME "{fu.BOARD}"', src(os.path.relpath(FILES, ROOT), "kario_bootimg.h"))

    def test_environment(self):
        self.assertIn("bootcmd=scsi scan; kario_boot scsi; sleep 30; poweroff; reset", ENV)
        cfg = src(os.path.relpath(FILES, ROOT), "kario-boot-fajita.cfg").splitlines()
        self.assertIn('CONFIG_ENV_DEFAULT_ENV_TEXT_FILE="board/qualcomm/kario-fajita.env"', cfg)
        self.assertIn("CONFIG_ENV_USE_DEFAULT_ENV_TEXT_FILE=y", cfg)
        self.assertIn("kario-fajita.env:board/qualcomm/kario-fajita.env",
                      src("yocto", "meta-phone", "recipes-bsp", "u-boot", "u-boot_%.bbappend"))

    def test_panel_is_the_boards(self):
        board = src("sku", "boards", "oneplus-fajita.toml")
        display = board[board.index("[display]"):]
        width = int(re.search(r"^width = (\d+)", display, re.M).group(1))
        height = int(re.search(r"^height = (\d+)", display, re.M).group(1))
        self.assertEqual((fu.WIDTH, fu.HEIGHT), (width, height))
        dtsi = src(os.path.relpath(FILES, ROOT), "sdm845-oneplus-fajita-u-boot.dtsi")
        self.assertIn(f"width = <{width}>;", dtsi)
        self.assertIn(f"height = <{height}>;", dtsi)
        self.assertIn(f"stride = <({width} * 4)>;", dtsi)
        self.assertIn(f"reg = <0 {fu.FRAMEBUFFER:#x} 0 ({height} * {width} * 4)>;", dtsi)
        self.assertIn(f"framebuffer@{fu.FRAMEBUFFER:x}", dtsi)
        self.assertNotIn("no-map", dtsi)

    def test_recipe_kas_and_patches(self):
        bb = src("yocto", "meta-phone", "recipes-bsp", "u-boot", "u-boot_%.bbappend")
        for name in ("kario_bootimg.c", "kario_bootimg.h"):
            self.assertIn(f"file://{name}", bb)
        self.assertIn('PHONE_UBOOT_CFG:oneplus-fajita = "kario-boot-fajita.cfg"', bb)
        self.assertIn("-o ${DEPLOYDIR}/u-boot-${MACHINE}.img", bb)
        cfg = src(os.path.relpath(FILES, ROOT), "kario-boot-fajita.cfg").splitlines()
        for line in ('CONFIG_DEFAULT_DEVICE_TREE="qcom/sdm845-oneplus-fajita"', "CONFIG_CMD_KARIO_BOOT_ABL=y",
                     "CONFIG_BOOTDELAY=-2", "# CONFIG_USE_PREBOOT is not set", "# CONFIG_CMD_USB_MASS_STORAGE is not set"):
            self.assertIn(line, cfg)
        self.assertIn("CONFIG_CMD_KARIO_BOOT_BOOTCTL=y", src(os.path.relpath(FILES, ROOT), "kario-boot.cfg").splitlines())
        kas = src("yocto", "kas", "fajita-uboot.yml")
        self.assertIn('PHONE_UBOOT_KARIO = "1"', kas)
        self.assertIn('UBOOT_MACHINE:oneplus-fajita = "qcom_defconfig"', kas)
        p1 = src(os.path.relpath(FILES, ROOT), "0001-cmd-kario_boot-Kario-s-verified-A-B-boot.patch")
        for word in ("+config CMD_KARIO_BOOT_BOOTCTL", "+config CMD_KARIO_BOOT_ABL", "kario_bootimg.o",
                     "+CFLAGS_kario_bootimg.o += -include linux/types.h"):
            self.assertIn(word, p1)
        p2 = src(os.path.relpath(FILES, ROOT), "0002-fastboot-a-board-s-own-commands-and-rules.patch")
        self.assertIn("depends on CMD_KARIO_BOOT_BOOTCTL &&", p2)
        mk = src("Makefile")
        self.assertIn("yocto/fajita-uboot.py check $(WORK)/build/tmp/deploy/images/oneplus-fajita/u-boot-oneplus-fajita.img", mk)

    def test_page_and_offsets_are_the_machines(self):
        try:
            conf = sku.layer_file("conf", "machine", "oneplus-fajita.conf")
        except sku.Bad as e:
            self.skipTest(str(e))
        values = {}
        with open(os.path.join(HERE, "meta-phone", "classes-recipe", "phone-bootimg.bbclass")) as f:
            values.update(re.findall(r'^(PHONE_BOOTIMG_[A-Z_]+) \?\?= "(.*)"$', f.read(), re.M))
        with open(conf) as f:
            values.update(re.findall(r'^(PHONE_BOOTIMG_[A-Z_]+)\s*\??=\s*"(.*)"\s*$', f.read(), re.M))
        self.assertEqual(int(values["PHONE_BOOTIMG_PAGESIZE"]), fu.PAGE)
        for name, want in (("BASE", fu.BASE), ("KERNEL_OFFSET", fu.KERNEL_OFFSET), ("RAMDISK_OFFSET", fu.RAMDISK_OFFSET),
                           ("SECOND_OFFSET", fu.SECOND_OFFSET), ("TAGS_OFFSET", fu.TAGS_OFFSET)):
            with self.subTest(name):
                self.assertEqual(int(values["PHONE_BOOTIMG_" + name], 16), want)


if __name__ == "__main__":
    unittest.main()
