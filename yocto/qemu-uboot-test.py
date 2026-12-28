#!/usr/bin/env python3
"""Host tests of qemu-uboot.py, the driver of make yocto-uboot-test: its
board passes tools/sku.py's checks and has the reference phones' reserved
metadata where their table has it, which each case starts with all a
pattern, and the driver takes the wipe of a lock state change as U-Boot's
kario_fastboot.c logs it: userdata, then metadata, each whole; the store
and misc records it writes
for U-Boot are byte for byte the ones of Kario's bootloader rules
(boot/policy, compiled here); AOSP's bootloader_control, the version 0
boot image and the cpio before phone-initramfs are laid out as their
readers take them; a boot run ends when its console matches, when QEMU
exits, and when its time is up; the fastboot client speaks U-Boot's UDP
fastboot (a stand-in answering as net/fastboot_udp.c does, answers lost
on the way), and the driver's fastboot words are the rules' and the
U-Boot configuration's. The kernel of the boot image that verifies and
does not start lacks the arm64 Image magic, and the words its case waits
for are kario_boot's. The disk's board keeps the slot where U-Boot does
(bootctl), and the U-Boot build's initramfs, RAUC configuration and the
update bundle the driver makes agree with it; the root slots are where
super has them, and the driver reads the system's reports of its slots
from the console. The system's own restart into rescue mode is asked
over the developer link as the selftest asks it, and the driver names
what went wrong in its three boots. The vbmeta pairs the driver writes
are chained as phone-avb.py chains them for a board with vbmeta_system.
The disk without its state partition that qemu-rescueerase.sh boots is
the same board but for that partition, as the initramfs reads it; the
driver leaves it locked with the plain boot image, and writes QEMU's
arguments as the harness takes them."""
import configparser
import contextlib
import hashlib
import importlib.util
import io
import os
import re
import shutil
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
spec = importlib.util.spec_from_file_location("qemu_uboot", os.path.join(HERE, "qemu-uboot.py"))
q = importlib.util.module_from_spec(spec)
spec.loader.exec_module(q)

HELPER = r"""
#include "kario_bootpolicy.h"
#include <stdio.h>
#include <string.h>
static void unhex(const char *s, uint8_t *out)
{
	size_t i;
	for (i = 0; i < KBP_STORE_SIZE; i++)
		sscanf(s + 2 * i, "%2hhx", &out[i]);
}
int main(int argc, char **argv)
{
	struct kbp_store s = {1, {3, 0x0102030405060708ull, 0, 0xffffffffffffffffull}, 0x0201}, t;
	uint8_t b[KBP_STORE_SIZE], r[KBP_RECORD_SIZE], in[2][KBP_STORE_SIZE];
	size_t i;
	int got;
	kbp_store_write(b, sizeof b, &s);
	kbp_record_ship(r, sizeof r);
	for (i = 0; i < sizeof b; i++)
		printf("%02x", b[i]);
	printf("\n");
	for (i = 0; i < sizeof r; i++)
		printf("%02x", r[i]);
	printf("\n");
	if (argc != 2 && argc != 3)
		return 0;
	unhex(argv[1], in[0]);
	if (argc == 3)
		unhex(argv[2], in[1]);
	got = argc == 2 ? kbp_store_read(in[0], KBP_STORE_SIZE, &t) : kbp_store_pick(in[0], in[1], KBP_STORE_SIZE, &t);
	printf("%d %d %llu %llu %u\n", got, t.unlocked, (unsigned long long)t.rollback[0],
	       (unsigned long long)t.rollback[3], (unsigned)t.seq);
	return 0;
}
"""


def compiler():
    for cc in (os.environ.get("CC14"), os.environ.get("CC"), "cc", "gcc"):
        if cc and shutil.which(cc.split()[0]):
            return cc.split()
    return None


def cpio_files(b):
    """{name: contents} of a newc cpio archive, in its order."""
    out, at = {}, 0
    while at + 110 <= len(b) and b[at:at + 6] == b"070701":
        size, namesize = int(b[at + 54:at + 62], 16), int(b[at + 94:at + 102], 16)
        name = b[at + 110:at + 110 + namesize - 1].decode()
        at += 110 + namesize
        at += -at % 4
        if name == "TRAILER!!!":
            break
        out[name] = b[at:at + size]
        at += size
        at += -at % 4
    return out


def read(*path):
    with open(os.path.join(*path)) as f:
        return f.read()


class Records(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.mkdtemp()
        cc = compiler()
        cls.helper = None
        if not cc:
            return
        src = os.path.join(cls.tmp, "helper.c")
        with open(src, "w") as f:
            f.write(HELPER)
        exe = os.path.join(cls.tmp, "helper")
        policy = os.path.join(ROOT, "boot", "policy")
        subprocess.run(cc + ["-std=c99", "-I", policy, "-o", exe, src, os.path.join(policy, "kario_bootpolicy.c")],
                       check=True)
        cls.helper = exe

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.tmp)

    def c(self, *args):
        if not self.helper:
            self.skipTest("no C compiler")
        return subprocess.run([self.helper, *args], check=True, capture_output=True, text=True).stdout.split("\n")

    def test_store_is_the_rules_record(self):
        out = self.c()
        py = q.store(True, [3, 0x0102030405060708, 0, 0xffffffffffffffff], seq=0x0201)
        self.assertEqual(len(py), q.STORE_SIZE)
        self.assertEqual(py.hex(), out[0])
        self.assertEqual(q.store_read(py), (0x0201, True, [3, 0x0102030405060708, 0, 0xffffffffffffffff]))

    def test_the_rules_read_the_store_written_here(self):
        self.assertEqual(self.c(q.store(False, [5]).hex())[2], "1 0 5 0 1")
        bad = bytearray(q.store(True, [5]))
        bad[8] ^= 1
        self.assertEqual(self.c(bytes(bad).hex())[2], "0 0 0 0 0")
        self.assertIsNone(q.store_read(bytes(bad)))

    def test_the_copy_read_is_the_rules(self):
        erased = b"\xff" * q.STORE_SIZE
        older, newer = q.store(False, [5], seq=0xffff), q.store(False, [6], seq=0)
        torn = newer[:q.STORE_SIZE // 2] + erased[q.STORE_SIZE // 2:]
        for copies, want in (((older, newer), "1 0 6 0 0"), ((newer, older), "0 0 6 0 0"),
                             ((older, torn), "0 0 5 0 65535"), ((torn, older), "1 0 5 0 65535"),
                             ((erased, torn), "-1 0 0 0 0"), ((q.store(True, [7], seq=0), erased), "0 1 7 0 0")):
            self.assertEqual(self.c(*(c.hex() for c in copies))[2], want, copies)
            pick = int(want.split()[0])
            self.assertEqual(q.store_pick(copies), None if pick < 0 else pick, copies)

    def test_misc_record_is_the_rules_shipped_record(self):
        self.assertEqual(q.shipped_record().hex(), self.c()[1])

    def test_pflash(self):
        path = os.path.join(self.tmp, "pflash.img")
        q.pflash(path, q.store(False, [7]))
        self.assertEqual(os.path.getsize(path), 64 << 20)
        self.assertEqual(q.pflash_read(path), (False, [7, 0, 0, 0]))
        self.assertEqual(q.pflash_copies(path), [q.store(False, [7]), b"\xff" * q.STORE_SIZE])
        with open(path, "rb") as f:
            self.assertEqual(f.read(16), b"\xff" * 16)
        # U-Boot's next record into copy 1, then a cut in the write after it.
        with open(path, "r+b") as f:
            f.seek(q.STORE_COPIES[1])
            f.write(q.store(False, [8], seq=2))
        self.assertEqual(q.pflash_read(path), (False, [8, 0, 0, 0]))
        q.pflash_erase(path, 1)
        self.assertEqual(q.pflash_read(path), (False, [7, 0, 0, 0]))
        with open(path, "rb") as f:
            f.seek(q.STORE_COPIES[1])
            self.assertEqual(f.read(q.STORE_SECT), b"\xff" * q.STORE_SECT)
        # U-Boot's CONFIG_CMD_KARIO_BOOT_STORE_ADDR and _SECT, in QEMU virt's
        # second flash at 0x04000000, copy 1 the sector below copy 0.
        files = os.path.join(HERE, "meta-phone", "recipes-bsp", "u-boot", "files")
        patch = read(files, "0001-cmd-kario_boot-Kario-s-verified-A-B-boot.patch")
        self.assertIn(f"default {0x04000000 + q.STORE_AT:#010x}", patch)
        sect = re.search(r"config CMD_KARIO_BOOT_STORE_SECT\n(?:\+\t.*\n)*?\+\tdefault (0x[0-9a-f]+)\n", patch)
        self.assertEqual(int(sect.group(1), 16), q.STORE_SECT)
        self.assertEqual(q.STORE_COPIES, (q.STORE_AT, q.STORE_AT - q.STORE_SECT))
        self.assertIn("return CONFIG_CMD_KARIO_BOOT_STORE_ADDR - copy * CONFIG_CMD_KARIO_BOOT_STORE_SECT;",
                      read(files, "kario_boot.c"))


class Misc(unittest.TestCase):
    def test_bootloader_control(self):
        b = q.abc([(15, 7, 1), (14, 2, 0)])
        self.assertEqual(len(b), 32)
        self.assertEqual(b[:4], b"_a\0\0")
        self.assertEqual(struct.unpack_from("<IB", b, 4), (0x42414342, 1))
        self.assertEqual(b[9] & 7, 2)
        # slot_metadata's bit fields, the first in the lowest bits: priority 4, tries 3, successful 1.
        self.assertEqual(b[12:16], bytes([0xff, 0, 0x2e, 0]))
        self.assertEqual(struct.unpack_from("<I", b, 28)[0], zlib.crc32(b[:28]))
        self.assertEqual(q.abc_read(b), [(15, 7, 1, 0), (14, 2, 0, 0)])
        for at in (5, 12, 28):
            bad = bytearray(b)
            bad[at] ^= 1
            self.assertIsNone(q.abc_read(bytes(bad)))

    def test_disk_misc(self):
        with tempfile.TemporaryDirectory() as t:
            path = os.path.join(t, "disk")
            with open(path, "wb") as f:
                f.truncate(4 << 20)
            d = q.Disk(path, {"misc": (1 << 20, 1 << 20)})
            d.misc([(15, 7, 1), (14, 7, 1)])
            self.assertEqual(d.slots(), [(15, 7, 1, 0), (14, 7, 1, 0)])
            self.assertEqual(d.read("misc", q.RECORD_AT, 16), q.shipped_record())
            self.assertEqual(d.read("misc", 0, 32), bytes(32))


class Images(unittest.TestCase):
    def test_boot_image(self):
        kernel, rd = b"K" * 5000, b"R" * 100
        cmd = "x" * 600
        img = q.bootimg(kernel, rd, cmd)
        magic, ksize, _, rsize, _, ssize, _, _, page, version = struct.unpack_from("<8s9I", img)
        self.assertEqual((magic, ksize, rsize, ssize, page, version), (b"ANDROID!", 5000, 100, 0, 4096, 0))
        self.assertEqual(img[64:576], b"x" * 512)
        self.assertEqual(img[608:608 + 88], b"x" * 88)
        self.assertEqual(img[608 + 88], 0)
        self.assertEqual(img[4096:4096 + 5000], kernel)
        self.assertEqual(img[3 * 4096:3 * 4096 + 100], rd)
        self.assertEqual(len(img), 4 * 4096)
        with self.assertRaises(SystemExit):
            q.bootimg(kernel, rd, "y" * 1536)

    def test_ramdisk(self):
        head = q.ramdisk(None)
        self.assertTrue(head.startswith(b"070701"))
        self.assertEqual(list(cpio_files(head)), ["etc", "etc/phone", "etc/phone/partitions.conf"])
        self.assertIn(b"slots=bootctl\n", cpio_files(head)["etc/phone/partitions.conf"])
        self.assertNotIn(b"init", head.replace(b"initramfs", b""))
        with tempfile.TemporaryDirectory() as t:
            rd = os.path.join(t, "initramfs")
            with open(rd, "wb") as f:
                f.write(b"\x1f\x8bINITRAMFS")
            self.assertEqual(q.ramdisk(rd), head + b"\x1f\x8bINITRAMFS")
            desc = os.path.join(t, "slot.desc")
            with open(desc, "w") as f:
                f.write("root_hash=" + "ab" * 32 + "\n")
            with open(desc + ".sig", "wb") as f:
                f.write(b"SIG")
            with_desc = q.ramdisk(rd, desc)
            self.assertTrue(with_desc.endswith(b"\x1f\x8bINITRAMFS"))
            files = cpio_files(with_desc[:-len(b"\x1f\x8bINITRAMFS")])
            self.assertEqual(files["etc/phone/rootfs.verity"], ("root_hash=" + "ab" * 32 + "\n").encode())
            self.assertEqual(files["etc/phone/rootfs.verity.sig"], b"SIG")
            self.assertNotIn("etc/phone/avb-system.pub.pem", files)
            key = os.path.join(t, "system.pub.pem")
            with open(key, "wb") as f:
                f.write(b"PUB")
            files = cpio_files(q.ramdisk(None, desc, key))
            self.assertEqual(files["etc/phone/avb-system.pub.pem"], b"PUB")
            self.assertEqual(files["etc/phone/rootfs.verity.sig"], b"SIG")

    def test_board(self):
        conf = q.sku.partitions_conf(q.board())
        for line in ("slots=bootctl", "root=system", "data=userdata", "state=state", "super=super", "avb=bootloader",
                     "vbmeta=vbmeta", "vbmeta_system=vbmeta_system"):
            self.assertIn(line + "\n", conf)
        names = [n for n, _, _, _ in q.sku.plan(q.board())]
        for n in ("boot_a", "boot_b", "vbmeta_a", "vbmeta_b", "vbmeta_system_a", "vbmeta_system_b", "misc", "frp", "super",
                  "system_a", "system_b", "state", "metadata", "userdata"):
            self.assertIn(n, names)

    def test_the_reference_phones_metadata(self):
        ref = q.sku.load("boards", "qcm6490-ref")["partitions"]["part"]
        meta = [p for p in ref if p["role"] == "reserved"]
        self.assertEqual(meta, [{"name": "metadata", "role": "reserved", "size": q.METADATA}])
        for b in (q.board(), q.board(False)):
            part = b["partitions"]["part"]
            self.assertEqual([p for p in part if p["role"] == "reserved"], meta, b["id"])
            names = [p["name"] for p in part]
            self.assertEqual(names[names.index("metadata") + 1], "userdata", b["id"])
            self.assertIn(("metadata", "reserved", "keep", "-"), q.sku.plan(b), b["id"])
            self.assertNotIn("metadata", q.sku.partitions_conf(b), b["id"])
        names = [p["name"] for p in ref]
        self.assertEqual(names[names.index("metadata") - 1:names.index("metadata") + 2], ["state", "metadata", "userdata"])


@unittest.skipUnless(shutil.which("openssl"), "needs openssl")
class Chained(unittest.TestCase):
    """The chained pairs the chain cases write, made with the vendored
    avbtool standing in for the native sysroot's."""

    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.mkdtemp()
        sysroot = os.path.join(cls.tmp, "sysroot")
        os.makedirs(os.path.join(sysroot, "usr", "bin"))
        os.symlink(os.path.join(HERE, "meta-phone", "recipes-devtools", "avbtool", "files", "avbtool.py"),
                   os.path.join(sysroot, "usr", "bin", "avbtool"))
        cls.avb = q.Avb(sysroot, cls.tmp)
        cls.key, cls.system, cls.other = (cls.avb.key(n) for n in ("avb", "system", "other"))
        # A root slot as phone-verity makes one: 40 blocks of data, the one
        # block of hashes after them, the descriptor beside it.
        data, salt = os.urandom(40 * q.PAGE), os.urandom(32)
        top = b"".join(hashlib.sha256(salt + data[i:i + q.PAGE]).digest() for i in range(0, len(data), q.PAGE)).ljust(q.PAGE, b"\0")
        cls.root_hash = hashlib.sha256(salt + top).hexdigest()
        cls.slot = os.path.join(cls.tmp, "slot.ext4.verity")
        with open(cls.slot, "wb") as f:
            f.write(data + top)
        with open(cls.slot + ".desc", "w") as f:
            f.write(f"data_blocks=40\nhash_offset={len(data)}\nsalt={salt.hex()}\nroot_hash={cls.root_hash}\n")
        cls.boot = os.path.join(cls.tmp, "boot.img")
        with open(cls.boot, "wb") as f:
            f.write(os.urandom(3 * q.PAGE))
        cls.root = cls.avb.root(cls.slot)

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.tmp)

    def info(self, path):
        return self.avb.run("info_image", "--image", path)

    def sha1(self, key):
        out = os.path.join(self.tmp, "k.avbpubkey")
        self.avb.run("extract_public_key", "--key", key, "--output", out)
        with open(out, "rb") as f:
            return hashlib.sha1(f.read()).hexdigest()

    def test_the_pair(self):
        vb, system, digest = self.avb.chained("pair", self.boot, self.root, self.key, self.system, 2)
        info = self.info(vb)
        self.assertRegex(info, r"Rollback Index:\s+2\n")
        self.assertRegex(info, r"Chain Partition descriptor:\n\s+Partition Name:\s+vbmeta_system\n"
                               rf"\s+Rollback Index Location:\s+1\n\s+Public key \(sha1\):\s+{self.sha1(self.system)}")
        self.assertIn("Partition Name:        boot", info)
        self.assertNotIn("Hashtree descriptor:", info)
        self.assertIn(f"Public key (sha1):        {self.sha1(self.key)}", info)
        # U-Boot's libavb refuses an image needing 1.2 (a rollback index
        # location in vbmeta_system's header).
        self.assertIn("Minimum libavb version:   1.0", info)
        info = self.info(system)
        self.assertIn("Minimum libavb version:   1.0", info)
        self.assertRegex(info, r"Rollback Index:\s+2\nFlags:\s+0\nRollback Index Location:\s+0\n")
        self.assertRegex(info, rf"Partition Name:\s+system\n\s+Salt:\s+\w+\n\s+Root Digest:\s+{self.root_hash}")
        self.assertIn(f"Public key (sha1):        {self.sha1(self.system)}", info)
        size = lambda b: 256 + int.from_bytes(b[12:20], "big") + int.from_bytes(b[20:28], "big")  # noqa: E731
        v, s = q.slurp(vb), q.slurp(system)
        self.assertEqual(digest, hashlib.sha256(v[:size(v)] + s[:size(s)]).hexdigest())
        self.assertLessEqual(max(len(v), len(s)), q.VBMETA)

    def test_the_refused_pairs(self):
        _, low, _ = self.avb.chained("low", self.boot, self.root, self.key, self.system, 6, 5)
        self.assertRegex(self.info(low), r"Rollback Index:\s+5\n")
        vb, system, _ = self.avb.chained("other", self.boot, self.root, self.key, self.other, 2, chain_key=self.system)
        self.assertRegex(self.info(vb), rf"Partition Name:\s+vbmeta_system\n.*\n\s+Public key \(sha1\):\s+{self.sha1(self.system)}")
        self.assertIn(f"Public key (sha1):        {self.sha1(self.other)}", self.info(system))

    def modulus(self, *args):
        return subprocess.run(["openssl", "rsa", *args, "-modulus", "-noout"], check=True, capture_output=True,
                              text=True).stdout

    def test_the_system_keys_public_half(self):
        pub = self.avb.public(self.system)
        self.assertEqual(pub, os.path.join(self.tmp, "system.pub.pem"))
        self.assertTrue(q.slurp(pub).startswith(b"-----BEGIN PUBLIC KEY-----\n"))
        self.assertEqual(self.modulus("-pubin", "-in", pub), self.modulus("-in", self.system))
        self.assertIn("openssl rsa -in $k.key.pem -pubout -out $k.pub.pem", read(ROOT, "yocto", "ota-keys.sh"))

    def test_another_roots_descriptor(self):
        keys = os.path.join(self.tmp, "keys")
        os.makedirs(keys)
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-subj", "/CN=Kario test", "-days", "1",
                        "-keyout", os.path.join(keys, "dev.key.pem"), "-out", os.path.join(keys, "dev.cert.pem")],
                       check=True, capture_output=True)
        with open(self.slot + ".desc.sig", "wb") as f:
            f.write(b"this root's signature")
        out = self.avb.descriptor(self.slot + ".desc", os.path.join(self.tmp, "another.desc"), keys)
        other = f"{int(self.root_hash, 16) ^ 1:064x}"
        self.assertEqual(q.slurp(out, "r"), q.slurp(self.slot + ".desc", "r").replace(self.root_hash, other))
        # open_slot's check in slot-init, the signer's certificate as the CA.
        r = subprocess.run(["openssl", "cms", "-verify", "-binary", "-inform", "DER", "-in", out + ".sig", "-content", out,
                            "-CAfile", os.path.join(keys, "dev.cert.pem"), "-purpose", "any", "-no_check_time",
                            "-out", os.devnull], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn('openssl cms -sign -binary -nosmimecap -md sha256 -in "$out.desc" -outform DER -out "$out.desc.sig"',
                      read(HERE, "meta-phone", "classes-recipe", "phone-verity.bbclass"))
        self.assertIn('PHONE_VERITY_KEY ??= "dev"', read(HERE, "meta-phone", "classes-recipe", "phone-verity.bbclass"))
        with self.assertRaises(SystemExit):
            self.avb.descriptor(self.slot + ".desc", os.path.join(self.tmp, "nokey.desc"), os.path.join(self.tmp, "none"))


class Runs(unittest.TestCase):
    def fake(self, body):
        return [sys.executable, "-c", "import sys, time\n" + body]

    def test_stops_on_the_line(self):
        with tempfile.TemporaryDirectory() as t:
            r = q.Run(self.fake("print('a\\r'); print('kario_boot: slot a: verified', flush=True); time.sleep(60)"),
                      os.path.join(t, "log"), stop=r"^kario_boot: slot a: verified$", timeout=30)
            self.assertEqual(r.how, "stopped")
            self.assertLess(r.secs, 20)
            self.assertTrue(r.has(r"^a$"))
            with open(os.path.join(t, "log"), "rb") as f:
                self.assertIn(b"verified", f.read())

    def test_exits(self):
        with tempfile.TemporaryDirectory() as t:
            r = q.Run(self.fake("print('\\x1b[0mStarting kernel ...')"), os.path.join(t, "log"), stop=r"^never", timeout=30)
            self.assertEqual(r.how, "exited")
            self.assertTrue(r.has(r"^Starting kernel"))

    def test_times_out(self):
        with tempfile.TemporaryDirectory() as t:
            r = q.Run(self.fake("print('x', flush=True); time.sleep(60)"), os.path.join(t, "log"), timeout=1)
            self.assertEqual(r.how, "timeout")
            self.assertLess(r.secs, 20)

    def test_console_waits_then_stops(self):
        with tempfile.TemporaryDirectory() as t:
            c = q.Console(self.fake("print('a', flush=True); time.sleep(1); print('\\x1b[0mkario_fastboot: listening at x', "
                                    "flush=True); time.sleep(1); print('Starting kernel ...', flush=True); time.sleep(60)"),
                          os.path.join(t, "log"))
            self.assertIsNone(c.wait(r"^never", 0.5))
            self.assertTrue(c.wait(r"^kario_fastboot: listening", 20))
            c.end(stop=r"^Starting kernel", timeout=20)
            self.assertEqual(c.how, "stopped")
            self.assertLess(c.secs, 30)
            with open(os.path.join(t, "log"), "rb") as f:
                self.assertIn(b"Starting kernel", f.read())

    def test_console_exits_and_times_out(self):
        with tempfile.TemporaryDirectory() as t:
            c = q.Console(self.fake("print('x')"), os.path.join(t, "log"))
            self.assertIsNone(c.wait(r"^never", 20))
            self.assertEqual(c.end(timeout=20).how, "exited")
            c = q.Console(self.fake("time.sleep(60)"), os.path.join(t, "log2"))
            self.assertEqual(c.end(timeout=1).how, "timeout")


class FakeUBoot:
    """U-Boot's net/fastboot_udp.c as the client sees it: its sequence
    numbers from 1, a command's packet answered empty and the command
    handled at the next packet, a download's data answered empty and its
    end with OKAY, its last answer sent again for a packet carrying the
    number before. The first answer to a packet number in drop is lost."""

    def __init__(self, handle, drop=()):
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.sock.bind(("127.0.0.1", 0))
        self.port = self.sock.getsockname()[1]
        self.handle = handle
        self.drop = set(drop)
        self.seq, self.last, self.pending, self.size, self.data = 1, b"", None, 0, b""
        self.handled = []
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        try:
            self.loop()
        except OSError:
            pass

    def loop(self):
        while True:
            pkt, addr = self.sock.recvfrom(2048)
            kind, _, seq = struct.unpack(">BBH", pkt[:4])
            data = pkt[4:]
            if kind == q.Fastboot.QUERY:
                self.sock.sendto(pkt[:4] + struct.pack(">H", self.seq), addr)
                continue
            if seq == self.seq - 1:
                self.sock.sendto(self.last, addr)
                continue
            if seq != self.seq:
                continue
            if kind == q.Fastboot.INIT:
                ans = struct.pack(">HH", 1, 1024)
            elif self.size:
                if data:
                    self.data += data
                    ans = b""
                else:
                    ans, self.size = b"OKAY", 0
            elif self.pending is None:
                self.pending, ans = data.decode(), b""
            else:
                ans = self.handle(self.pending).encode()
                self.handled.append(self.pending)
                self.pending = None
                if ans.startswith(b"DATA"):
                    self.size, self.data = int(ans[4:], 16), b""
            self.last = pkt[:4] + ans
            self.seq += 1
            if seq in self.drop:
                self.drop.discard(seq)
                continue
            self.sock.sendto(self.last, addr)

    def close(self):
        self.sock.close()


class FastbootUdp(unittest.TestCase):
    def answers(self, cmd):
        return {"getvar:unlocked": "OKAYno", "flashing unlock": "FAILunlocking is not allowed"}.get(
            cmd, "DATA%s" % cmd[9:] if cmd.startswith("download:") else "FAILunknown")

    def test_commands(self):
        dev = FakeUBoot(self.answers)
        fb = q.Fastboot(dev.port, wait=5, resend=0.2)
        try:
            self.assertEqual(fb.chunk, 1020)
            self.assertEqual(fb.command("getvar:unlocked"), ("OKAY", "no"))
            self.assertEqual(fb.command("flashing unlock"), ("FAIL", "unlocking is not allowed"))
            data = bytes(range(256)) * 12
            self.assertEqual(fb.download(data), ("OKAY", ""))
            self.assertEqual(dev.data, data)
            self.assertEqual(fb.command("getvar:unlocked"), ("OKAY", "no"))
            self.assertEqual(dev.handled, ["getvar:unlocked", "flashing unlock", "download:00000c00", "getvar:unlocked"])
        finally:
            fb.close()
            dev.close()

    def test_lost_answers_are_asked_again(self):
        # 1 is the init; 2 and 3 a command's packet and the one reading its answer.
        dev = FakeUBoot(self.answers, drop={2, 3})
        fb = q.Fastboot(dev.port, wait=5, resend=0.2)
        try:
            self.assertEqual(fb.command("getvar:unlocked"), ("OKAY", "no"))
            self.assertEqual(fb.command("flashing unlock"), ("FAIL", "unlocking is not allowed"))
            self.assertEqual(dev.handled, ["getvar:unlocked", "flashing unlock"])
        finally:
            fb.close()
            dev.close()

    def test_no_device(self):
        start = time.monotonic()
        with self.assertRaises(q.FastbootError):
            q.Fastboot(q.free_udp_port(), wait=1, resend=0.2)
        self.assertLess(time.monotonic() - start, 10)

    def test_reboot_without_answer(self):
        dev = FakeUBoot(lambda cmd: "OKAY")
        fb = q.Fastboot(dev.port, wait=5, resend=0.2)
        dev.close()
        try:
            self.assertIsNone(q.reboot(fb))
        finally:
            fb.close()


class FastbootBoot(unittest.TestCase):
    """Test.fastboot against a stand-in QEMU (its console) and U-Boot (its
    UDP fastboot)."""

    def test_talks_then_the_reboot_ends_it(self):
        with tempfile.TemporaryDirectory() as tmp:
            reset = os.path.join(tmp, "reset")

            def handle(cmd):
                if cmd == "reboot":
                    open(reset, "w").close()
                return {"getvar:unlocked": "OKAYno"}.get(cmd, "OKAY")

            dev = FakeUBoot(handle)
            t = object.__new__(q.Test)
            t.work, t.port, t.runs = tmp, dev.port, 0
            t.qemu = [sys.executable, "-c", "import os, time\n"
                      "print('kario_fastboot: listening at 10.0.2.15, UDP port 5554', flush=True)\n"
                      f"while not os.path.exists({reset!r}):\n    time.sleep(0.1)\n"
                      "print('resetting ...')"]
            a = {}
            try:
                c, err = t.fastboot("x", lambda fb: (t.ask(fb, a, "getvar:unlocked"), q.reboot(fb)))
            finally:
                dev.close()
            self.assertIsNone(err)
            self.assertEqual(c.how, "exited")
            self.assertEqual(a, {"getvar:unlocked": ("OKAY", "no")})
            self.assertTrue(c.has(r"^resetting"))

    def test_a_boot_without_fastboot_ends_soon(self):
        with tempfile.TemporaryDirectory() as tmp:
            t = object.__new__(q.Test)
            t.work, t.port, t.runs = tmp, q.free_udp_port(), 0
            t.qemu = [sys.executable, "-c", "import time\nprint('kario_boot: slot a (successful)', flush=True)\n"
                      "time.sleep(60)"]
            start = time.monotonic()
            c, err = t.fastboot("y", lambda fb: self.fail("no fastboot to talk to"))
            self.assertEqual(err, "U-Boot did not listen for fastboot")
            self.assertLess(time.monotonic() - start, 40)


class FastbootDisk(unittest.TestCase):
    def test_misc_frp_marks(self):
        with tempfile.TemporaryDirectory() as t:
            path = os.path.join(t, "disk")
            with open(path, "wb") as f:
                f.truncate(8 << 20)
            d = q.Disk(path, {"misc": (1 << 20, 1 << 20), "frp": (2 << 20, 1 << 20), "userdata": (4 << 20, 4 << 20)})
            d.misc([(15, 7, 1), (14, 7, 1)], q.BOOTLOADER, shipped=False)
            self.assertEqual(d.command(), b"bootonce-bootloader")
            self.assertEqual(d.read("misc", q.RECORD_AT, 16), bytes(16))
            self.assertEqual(d.slots(), [(15, 7, 1, 0), (14, 7, 1, 0)])
            d.misc([(15, 7, 1), (14, 7, 1)])
            self.assertEqual(d.command(), b"")
            d.fastboot_next()
            self.assertEqual(d.command(), q.BOOTLOADER)
            self.assertEqual(d.read("misc", q.RECORD_AT, 16), q.shipped_record())
            d.frp(True)
            self.assertEqual(d.frp_bit(), 1)
            self.assertEqual(d.read("frp", 0, (1 << 20) - 1), bytes((1 << 20) - 1))
            d.frp(False)
            self.assertEqual(d.frp_bit(), 0)
            self.assertEqual(d.marks(), (0, 2 << 20, (4 << 20) - 4096))

    def test_metadata_and_state(self):
        with tempfile.TemporaryDirectory() as t:
            path = os.path.join(t, "disk")
            with open(path, "wb") as f:
                f.truncate(4 << 20)
            d = q.Disk(path, {"state": (1 << 20, 1 << 20), "metadata": (2 << 20, 1 << 20)})
            self.assertEqual(d.metadata(), "zero")
            state = d.digest("state")
            d.mark_metadata()
            self.assertEqual(d.metadata(), "marked")
            self.assertEqual(d.read("metadata", 0, q.PAGE), q.META)
            self.assertEqual(d.read("metadata", (1 << 20) - q.PAGE, q.PAGE), q.META)
            self.assertEqual(d.digest("state"), state)
            with open(path, "rb") as f:
                f.seek(3 << 20)
                self.assertEqual(f.read(1), b"\0")
            d.write("metadata", bytes(q.PAGE))
            self.assertEqual(d.metadata(), "other")
            d.write("metadata", b"", fill=True)
            self.assertEqual(d.metadata(), "zero")
            d.write("metadata", b"\0" * ((1 << 20) - 1) + b"\1")
            self.assertEqual(d.metadata(), "other")
            d.write("state", b"\0" * ((1 << 20) - 1) + b"\1")
            self.assertNotEqual(d.digest("state"), state)
            self.assertNotEqual(q.META, q.MARK)

    def test_what_fastboot_wiped(self):
        t = object.__new__(q.Test)
        t.disk = q.Disk("disk", {"userdata": (32 << 20, 256 << 20), "metadata": (16 << 20, 16 << 20)})
        self.assertEqual(t.whole_wipe(), [("userdata", 256), ("metadata", 16)])
        both = ["kario_fastboot: wiping userdata (256 MiB)", "kario_fastboot: wiping metadata (16 MiB)",
                "kario_fastboot: unlocked"]
        self.assertEqual(t.wipes(run_of(both, "exited")), t.whole_wipe())
        for lines in (both[:1] + both[2:], both[1::-1] + both[2:], [both[0], both[1].replace("16", "8"), both[2]],
                      ["kario_fastboot: unlocked"]):
            self.assertNotEqual(t.wipes(run_of(lines, "exited")), t.whole_wipe(), lines)
        self.assertEqual(t.wipes(run_of(["foo: kario_fastboot: wiping metadata (16 MiB)"], "exited")), [])

    def test_arm64_image(self):
        img = q.arm64_image()
        self.assertEqual(len(img), 64 * 1024)
        self.assertEqual(img[56:60], b"ARM\x64")
        self.assertEqual(struct.unpack_from("<QQQ", img, 8), (0, 64 * 1024, 8))


class FastbootWords(unittest.TestCase):
    """The words the driver waits for are the ones the C sources write."""

    def src(self, *path):
        with open(os.path.join(ROOT, *path)) as f:
            return f.read()

    def test_rules(self):
        self.assertIn(f'#define KBP_SHIP_COMMAND "{q.SHIP}"', self.src("boot", "policy", "kario_bootpolicy.h"))
        self.assertIn(f'refuse(why, "{q.LOCKED}")', self.src("boot", "policy", "kario_bootpolicy.c"))

    def test_uboot(self):
        files = os.path.join(HERE, "meta-phone", "recipes-bsp", "u-boot", "files")
        cfg = self.src(files, "kario-boot.cfg").splitlines()
        for opt in ("CONFIG_UDP_FUNCTION_FASTBOOT=y", "CONFIG_CMD_DHCP=y", "CONFIG_CMD_KARIO_FASTBOOT=y",
                    "# CONFIG_FASTBOOT_UUU_SUPPORT is not set", "# CONFIG_FASTBOOT_OEM_RUN is not set"):
            self.assertIn(opt, cfg)
        self.assertFalse([ln for ln in cfg if ln.startswith("CONFIG_UDP_FUNCTION_FASTBOOT_PORT=")],
                         "the driver forwards U-Boot's default port")
        c = self.src(files, "kario_fastboot.c")
        self.assertIn(f'bootloader_cmd[] = "{q.BOOTLOADER.decode()}"', c)
        self.assertIn('"kario_fastboot: listening at %s', c)
        self.assertIn('"kario_fastboot: wiping %s (%llu MiB)\\n", names[i], ((u64)info.size * info.blksz) >> 20);', c)
        self.assertIn('static const char *const names[] = {"userdata", "metadata"};', c)
        self.assertIn("config CMD_KARIO_FASTBOOT", self.src(files, "0002-fastboot-a-board-s-own-commands-and-rules.patch"))
        bbappend = self.src(HERE, "meta-phone", "recipes-bsp", "u-boot", "u-boot_%.bbappend")
        for name in ("0002-fastboot-a-board-s-own-commands-and-rules.patch", "kario_fastboot.c", "kario_boot.h",
                     "permissive_test.c"):
            self.assertIn(f"file://{name}", bbappend)
        self.assertTrue(re.search(r"PHONE_UBOOT_POLICY_STUB = \"1\"", self.src(HERE, "kas", "uboot-qemu-stub.yml")))


class NoStart(unittest.TestCase):
    """no-start: a kernel booti refuses, and the words the driver waits for
    are kario_boot's."""

    def test_the_kernel_booti_refuses(self):
        good, bad = q.arm64_image(), q.refused_image()
        self.assertEqual(good[56:60], b"ARM\x64")
        self.assertEqual(bad[56:60], bytes(4))
        self.assertEqual(bad[:56] + bad[60:], good[:56] + good[60:])

    def test_the_words_are_kario_boots(self):
        c = read(HERE, "meta-phone", "recipes-bsp", "u-boot", "files", "kario_boot.c")
        for s in ('"kario_boot: slot %c\'s boot image did not start: taken as refused\\n"',
                  '"kario_boot: slot %c refused, marked unbootable: resetting into slot %c\\n"',
                  '"kario_boot: slot %c refused, boot state red: no slot to boot, powering off in %u s\\n"'):
            self.assertIn(s, c)


OTA_FILES = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-ota", "files")
RAUC_FILES = os.path.join(HERE, "meta-phone", "dynamic-layers", "rauc", "recipes-core", "rauc", "files")
BUNDLE = os.path.join(HERE, "meta-phone", "dynamic-layers", "rauc", "recipes-phone", "phone-bundle")


def console_file(name, lines):
    """The lines as console-file prints them: PHONE-FILE <name> <n> <Adler-32> <line>."""
    return [f"PHONE-FILE {name} {n} {zlib.adler32(ln.encode()):08x} {ln}" for n, ln in enumerate(lines, 1)]


class SlotRoot(unittest.TestCase):
    """The disk's board keeps the slot where U-Boot does (bootctl): the
    initramfs, RAUC and the update bundle of the U-Boot build agree with
    it, and the driver reads what the system says of its slots."""

    def overlay(self):
        return dict(re.findall(r'^\s+(PHONE_\w+):forcevariable = "([^"]*)"$', read(HERE, "kas", "uboot-qemu.yml"), re.M))

    def test_the_initramfs_reads_the_board(self):
        with tempfile.TemporaryDirectory() as t:
            conf = os.path.join(t, "partitions.conf")
            with open(conf, "w") as f:
                f.write(q.sku.partitions_conf(q.board()))
            r = subprocess.run(["sh", "-c", '. "$1"; parts_conf "$2"; echo "$slots $slotctl $root_part $data_part $state_part"',
                                "sh", os.path.join(OTA_FILES, "slot-abl"), conf], capture_output=True, text=True)
        self.assertEqual(r.stdout.strip(), "bootctl phone-bootctl system userdata state", r.stderr)

    def test_the_boot_images_carry_the_root_slots_descriptor(self):
        # Where phone-abboot.bbclass puts them, which slot-init opens the root slot against.
        abboot = read(HERE, "meta-phone", "classes-recipe", "phone-abboot.bbclass")
        names = re.findall(r" \$work/desc/(etc/phone/rootfs\.verity(?:\.sig)?)$", abboot, re.M)
        self.assertEqual(names, ["etc/phone/rootfs.verity", "etc/phone/rootfs.verity.sig"])
        self.assertIn('open_slot "$slot" "$(part "${root_part}_$slot")" /etc/phone/rootfs.verity', read(OTA_FILES, "slot-init"))
        with tempfile.TemporaryDirectory() as t:
            desc = os.path.join(t, "d")
            for path in (desc, desc + ".sig"):
                with open(path, "wb") as f:
                    f.write(path.encode())
            files = cpio_files(q.ramdisk(None, desc))
            self.assertEqual([files[n] for n in names], [desc.encode(), (desc + ".sig").encode()])

    def test_wrong_root(self):
        with tempfile.TemporaryDirectory() as t:
            desc = os.path.join(t, "slot.desc")
            text = "data_blocks=4\nhash_offset=16384\nsalt=" + "00" * 32 + "\nroot_hash=" + "0f" * 32 + "\n"
            with open(desc, "w") as f:
                f.write(text)
            with open(desc + ".sig", "wb") as f:
                f.write(b"SIG")
            out = q.wrong_root(desc, os.path.join(t, "bad.desc"))
            self.assertEqual(read(out), text.replace("0f" * 32, "0f" * 31 + "0e"))
            with open(out + ".sig", "rb") as f:
                self.assertEqual(f.read(), b"SIG")
            with open(desc, "w") as f:
                f.write("salt=00\n")
            with self.assertRaises(SystemExit):
                q.wrong_root(desc, os.path.join(t, "bad2.desc"))

    def test_the_overlay_is_the_boards(self):
        over = self.overlay()
        self.assertEqual(set(over), {"PHONE_SLOT_KEEPER", "PHONE_ROOT_SLOTS", "PHONE_BOOT_SLOTS", "PHONE_SUPER"})
        r = dict(q.sku.resolve("oneplus-fajita-t9"))
        b = q.board()
        r["board"] = dict(r["board"], partitions=b["partitions"], boot=b["boot"])
        conf = dict(re.findall(r'^(PHONE_\w+) = "([^"]*)"$', q.sku.conf(r), re.M))
        for k, v in over.items():
            self.assertEqual(v, conf[k], k)
        # The bootctl initramfs's own packages but phone-sku-partitions: the
        # boot images carry the disk's partitions.conf.
        recipe = read(HERE, "meta-phone", "recipes-core", "images", "phone-initramfs.bb")
        extra = re.search(r"'([^']*)' if d\.getVar\('PHONE_SLOT_KEEPER'\) == 'bootctl'", recipe).group(1).split()
        text = read(HERE, "kas", "uboot-qemu.yml")
        self.assertIn(f'    PHONE_INITRAMFS_EXTRA = "{" ".join(e for e in extra if e != "phone-sku-partitions")}"\n', text)
        self.assertIn('    PHONE_UBOOT_KARIO = "1"\n', text)
        self.assertRegex(text, r'DEPENDS:append:pn-phone-image = " rauc-native squashfs-tools-native"')
        self.assertIn("/phone-image/1.0/recipe-sysroot-native", read(HERE, "qemu-uboot.sh"))

    def rauc_conf(self, var):
        """rauc-conf.bbappend's do_install:append run with var over the
        append's own ??= defaults: system.conf."""
        append = read(os.path.dirname(RAUC_FILES), "rauc-conf.bbappend")
        body = re.search(r"^do_install:append\(\) \{\n(.*?)^\}", append, re.M | re.S).group(1)
        with tempfile.TemporaryDirectory() as d:
            os.makedirs(os.path.join(d, "usr", "lib", "rauc"))
            shutil.copyfile(os.path.join(RAUC_FILES, "system.conf"), os.path.join(d, "usr", "lib", "rauc", "system.conf"))
            var = {**dict(re.findall(r'^(PHONE_\w+) \?\?= "([^"]*)"$', append, re.M)), "MACHINE": q.board()["machine"],
                   "UNPACKDIR": RAUC_FILES, "D": d, "nonarch_libdir": "/usr/lib", "localstatedir": "/var", **var}
            script = re.sub(r"\$\{(\w+)\}", lambda m: var[m.group(1)], body)
            r = subprocess.run(["sh", "-ec", 'bbfatal() { echo "$*" >&2; exit 1; }\n' + script], capture_output=True, text=True)
            self.assertEqual(r.returncode, 0, r.stderr)
            return read(d, "usr", "lib", "rauc", "system.conf")

    def test_rauc_writes_the_disks_slots(self):
        conf = self.rauc_conf(self.overlay())
        self.assertIn("bootloader=custom\n", conf)
        self.assertIn("bootloader-custom-backend=/usr/lib/phone/rauc-bootctl\n", conf)
        self.assertEqual(re.findall(r"^device=(\S+)$", conf, re.M),
                         ["/dev/mapper/system_a", "/dev/mapper/system_b", "/dev/disk/by-partlabel/boot_a",
                          "/dev/disk/by-partlabel/boot_b"])
        self.assertEqual(re.findall(r"^bootname=(\S+)$", conf, re.M), ["a", "b"])
        # No vbmeta child slots: the install case writes slot b's pair itself.
        self.assertNotIn("[slot.vbmeta", conf)
        self.assertIn(re.search(r"^compatible=.*$", q.manifest(), re.M).group(0) + "\n", conf)
        self.assertIn('FILES:${PN}-rauc = "${nonarch_libdir}/phone/rauc-bootctl"',
                      read(HERE, "meta-phone", "recipes-phone", "phone-bootctl", "phone-bootctl_0.1.bb"))

    def test_the_bundle_is_phone_bundles(self):
        bb = read(BUNDLE, "phone-bundle.bb")

        def val(name):
            return re.search(rf'^{re.escape(name)} = "([^"]*)"$', bb, re.M).group(1)

        m = configparser.ConfigParser()
        m.read_string(q.manifest())
        self.assertEqual(m["update"]["compatible"], val("RAUC_BUNDLE_COMPATIBLE").replace("${MACHINE}", q.board()["machine"]))
        self.assertEqual(m["bundle"]["format"], val("RAUC_BUNDLE_FORMAT"))
        self.assertEqual(m["hooks"]["filename"], val("RAUC_BUNDLE_HOOKS[file]"))
        self.assertEqual(m["image.rootfs"]["filename"], val("RAUC_SLOT_rootfs[rename]"))
        self.assertEqual(m["image.rootfs"]["hooks"], val("RAUC_SLOT_rootfs[hooks]"))
        self.assertEqual(m["image.boot"]["filename"], val("RAUC_SLOT_boot[rename]"))
        self.assertEqual(q.HOOK, os.path.join(BUNDLE, "files", "verity-hook"))
        self.assertIn('"$RAUC_BUNDLE_MOUNT_POINT"/*.verity.desc', read(q.HOOK))

    def test_the_bundle(self):
        with tempfile.TemporaryDirectory() as t:
            sysroot, keys = os.path.join(t, "sysroot"), os.path.join(t, "keys")
            os.makedirs(os.path.join(sysroot, "usr", "bin"))
            os.makedirs(keys)
            rauc = os.path.join(sysroot, "usr", "bin", "rauc")
            # A stand-in rauc bundle: what it was given, the directory's files.
            with open(rauc, "w") as f:
                f.write('#!/bin/sh\nprintf "%s\\n" "$@" > "$5.args"\n[ -x "$4/verity-hook" ] && echo hook >> "$5.args"\n'
                        'cp "$4/manifest.raucm" "$5.manifest"\n(cd "$4" && ls) > "$5"\n[ "$RAUC_FAILS" != 1 ]\n')
            os.chmod(rauc, 0o755)
            slot = os.path.join(t, "phone-image-qemuarm64.rootfs-1.ext4.verity")
            for path, data in ((slot, b"ROOT"), (slot + ".desc", b"DESC"), (slot + ".desc.sig", b"SIG"),
                               (os.path.join(t, "up.bootimg"), b"BOOT")):
                with open(path, "wb") as f:
                    f.write(data)
            work = os.path.join(t, "work")
            os.makedirs(work)
            avb = q.Avb(sysroot, work)
            out = avb.bundle(os.path.join(t, "phone.raucb"), slot, os.path.join(t, "up.bootimg"), keys)
            names = read(out).split()
            self.assertEqual(sorted(names), sorted(["boot.img", "manifest.raucm", "rootfs.img", "verity-hook",
                                                    os.path.basename(slot) + ".desc", os.path.basename(slot) + ".desc.sig"]))
            self.assertTrue([n for n in names if n.endswith(".verity.desc")], "the hook takes no descriptor")
            self.assertEqual(read(out + ".args").split("\n")[:6],
                             ["bundle", f"--cert={keys}/dev.cert.pem", f"--key={keys}/dev.key.pem",
                              os.path.join(work, "bundle"), out, "hook"])
            self.assertEqual(read(out + ".manifest"), q.manifest())
            self.assertFalse(os.path.exists(os.path.join(work, "bundle")))
            avb.env["RAUC_FAILS"] = "1"
            with self.assertRaises(SystemExit):
                avb.bundle(out, slot, os.path.join(t, "up.bootimg"), keys)

    def test_the_system_installs_from_the_host(self):
        ota = read(OTA_FILES, "ota-test")
        self.assertIn(f"srv=http://10.0.2.2:{q.OTA_PORT}\n", ota)
        step = re.search(r"^install-cli\)\n(.*?)^\t;;", ota, re.M | re.S)
        self.assertTrue(step, "no install-cli step")
        self.assertIn('rauc install "$srv/phone.raucb"', step.group(1))
        self.assertIn('"PHONE-OTA: $*"', ota)
        self.assertEqual(q.OTA, "PHONE-OTA: ")
        self.assertIn("ExecStart=/usr/bin/rauc status mark-good\n", read(OTA_FILES, "phone-ota-good.service"))

    def test_every_case(self):
        for c in q.CASES:
            self.assertTrue(callable(getattr(q.Test, c.replace("-", "_"), None)), c)
            self.assertRegex(q.__doc__, rf"(?m)^  {re.escape(c)}\s", c)
        self.assertNotIn("trial", q.CASES)
        self.assertIn(f'recovery[] = "{q.RECOVERY.decode()}"', read(ROOT, "boot", "policy", "kario_bootpolicy.c"))

    def test_the_makefile_builds_the_image(self):
        mk = read(ROOT, "Makefile")
        rule = re.search(r"^yocto-uboot-test: (.*)\n\t(.*)$", mk, re.M)
        self.assertIn("yocto-src", rule.group(1).split())
        self.assertIn("bitbake u-boot phone-image &&", rule.group(2))

    def test_reports_from_the_console(self):
        lines = console_file("ota-test.txt", [
            "PHONE-OTA: booted=a primary=a good=a tries=0 root=/dev/mapper/root_a:ro health=none state=whole",
            "PHONE-OTA: installed",
            "PHONE-OTA: booted=a primary=b good=a tries=0 root=/dev/mapper/root_a:ro health=none state=whole"])
        # A kernel line inside the last, the rest after it; one that only quotes such a line.
        cut = lines[2].index("primary=b")
        raw = ["kario_boot: slot a (successful)", lines[0], "[   12.000000] foo: PHONE-OTA: booted=x", lines[1],
               lines[2][:cut] + "[   13.000000] random: crng init done", lines[2][cut:], "poweroff ..."]
        with tempfile.TemporaryDirectory() as t:
            log = os.path.join(t, "x.log")
            with open(log, "w") as f:
                f.write("\r\n".join(raw) + "\r\n")
            said = q.said(log)
        self.assertIn("PHONE-OTA: installed", said)
        reps = q.reports(said)
        self.assertEqual([r["primary"] for r in reps], ["a", "b"])
        self.assertTrue(q.report_is(reps, booted="a", primary="b", good="a", root="/dev/mapper/root_a:ro"))
        self.assertFalse(q.report_is(reps, primary="a"))
        self.assertFalse(q.report_is([], booted="a"))

    def test_what_a_run_shows(self):
        t = object.__new__(q.Test)
        t.runs = 3
        r = object.__new__(q.Run)
        r.log, r.how, r.secs = "x-3.log", "exited", 61.2
        r.lines = console_file("ota-test.txt", ["PHONE-OTA: installed"]) + [
            "kario_boot: slot a (successful)", "[    3.100000] phone-initramfs: slot a (/dev/dm-0, verified)",
            "[    3.200000] phone-initramfs: rescue mode: asked", "[    3.300000] phone-initramfs: slot b: the verity descriptor's "
            "signature does not check out", "[    3.400000] phone-initramfs: data", "systemd[1]: x", "poweroff ...",
            "resetting ..."]
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            t.show("x", r)
        self.assertEqual(out.getvalue().splitlines(), [
            "  run 3 (x): exited after 61 s, x-3.log", "    PHONE-OTA: installed", "    kario_boot: slot a (successful)",
            "    [    3.100000] phone-initramfs: slot a (/dev/dm-0, verified)",
            "    [    3.200000] phone-initramfs: rescue mode: asked",
            "    [    3.300000] phone-initramfs: slot b: the verity descriptor's signature does not check out",
            "    poweroff ...", "    resetting ..."])
        self.assertTrue(t.root(r, "a"))
        self.assertFalse(t.root(r, "b"))
        r.lines += ["[    3.500000] phone-initramfs: slot b does not start: rebooting in 10 s"]
        self.assertTrue(t.refused_root(r, "b"))
        self.assertFalse(t.refused_root(r, "a"))
        r.lines = ["[   95.100000] reboot: Restarting system with command 'recovery'", "[   40.000000] reboot: Power down",
                   "[   40.000000] systemd-shutdown[1]: Rebooting."]
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            t.show("x", r)
        self.assertEqual(out.getvalue().splitlines()[1:], [
            "    [   95.100000] reboot: Restarting system with command 'recovery'", "    [   40.000000] reboot: Power down"])


def run_of(lines, how):
    r = object.__new__(q.Run)
    r.lines, r.how = lines, how
    return r


class RebootRecovery(unittest.TestCase):
    """The system's own restart into rescue mode: ota-test has the Shell
    asked over the developer link as the selftest's dev step does, and the
    driver judges the three boots."""

    def step(self):
        step = re.search(r"^reboot-recovery\)\n(.*?)^\t;;", read(OTA_FILES, "ota-test"), re.M | re.S)
        self.assertTrue(step, "no reboot-recovery step")
        return step.group(1)

    def test_phone_dev_runs_as_over_the_cable(self):
        step = self.step()
        self.assertIn("phone-shell --services system --script /usr/share/phone/devlink.script ", step)
        # The session the selftest's dev step stands in for (devLocalCmd),
        # its phone's end the link's address, which devGate wants.
        via = re.search(r'^\tvia="(\S+) (\S+) (\S+) (\S+)"$', step, re.M)
        self.assertTrue(via, "no via=")
        local = re.search(r'devctl\.SSHEnv\+"=(\S+) (\S+) "\+usbAddr\+" (\S+)"', read(ROOT, "shell", "devbench.go"))
        self.assertEqual((via[1], via[2], via[4]), local.groups())
        self.assertEqual(via[3], re.search(r'^\s*usbAddr\s*= "([^"]+)"', read(ROOT, "shell", "usb.go"), re.M)[1])
        self.assertRegex(read(ROOT, "devctl", "devctl.go"), r'(?m)^\s*SSHEnv = "SSH_CONNECTION"$')
        self.assertIn("SSH_CONNECTION=$via phone-dev syslog -u shell -n 1 ", step)
        self.assertIn('say "asking: phone-dev reboot recovery"\n', step)
        self.assertIn('if asked=$(SSH_CONNECTION=$via phone-dev reboot recovery 2>&1); then\n\t\tsay "answer: $asked; ', step)
        self.assertIn("phone.ota-test=reboot-recovery", read(HERE, "qemu-uboot.py"))

    def test_the_link_opens_as_in_the_selftest(self):
        steps = [ln for ln in read(OTA_FILES, "devlink.script").splitlines() if ln and not ln.startswith(("#", "== "))]
        selftest = read(ROOT, "shell", "selftest.script")
        dev = selftest[selftest.index("\n#part dev\n"):]
        end = dev.find("\n#part ", 1)
        dev = dev[:end] if end > 0 else dev
        self.assertIn("\n" + "\n".join(steps[:-1]) + "\n", dev)
        self.assertIn("usb-cable on", steps)
        # The Shell outlasts ota-test's wait for the link and for the restart.
        step = self.step()
        tries = int(re.search(r"for i in \$\(seq 1 ([0-9]+)\)", step)[1])
        restart = int(re.search(r'^\t\tsay "answer: .*\n\t\tsleep ([0-9]+)$', step, re.M)[1])
        self.assertEqual(steps[-1].split()[0], "sleep")
        self.assertGreater(int(steps[-1].split()[1]), (tries + restart) * 1000)

    def test_the_image_has_the_script(self):
        bb = read(os.path.dirname(OTA_FILES), "phone-ota_0.1.bb")
        for where in ("file://devlink.script ", "${S}/devlink.script ", "${datadir}/phone/devlink.script "):
            self.assertIn(where, bb)

    SAID = ["PHONE-OTA: booted=a primary=a good=a tries=0 root=/dev/mapper/root_a:ro health=none state=whole",
            "PHONE-OTA: asking: phone-dev reboot recovery",
            "PHONE-OTA: answer: restarting into recovery; dev link: phone-bootctl: next boot: recovery;"
            "dev link: restarting into recovery, as the computer asked;"]
    SLOTS = [(15, 7, 1, 0), (14, 7, 1, 0)]
    RESCUE = "kario_boot: command line: console=ttyAMA0,115200 androidboot.slot_suffix=_a kario.rescue=1"
    NORMAL = "kario_boot: command line: console=ttyAMA0,115200 androidboot.slot_suffix=_a"
    ROOT_A = "[    2.900000] phone-initramfs: slot a (/dev/dm-0, verified)"
    RESTARTED = "[   95.100000] reboot: Restarting system with command 'recovery'"

    def failed(self, lines=None, r1=None, r2=None, r3=None, commands=None, slots=None):
        """What reboot-recovery's checks say of the boots that go right
        (the system restarts with the reason, rescue mode, a normal boot),
        any of them replaced."""
        t = object.__new__(q.Test)
        runs = (r1 or run_of(["kario_boot: slot a (successful)", self.ROOT_A, self.RESTARTED], "exited"),
                r2 or run_of([self.RESCUE, "[    2.800000] phone-initramfs: rescue mode: asked"], "stopped"),
                r3 or run_of([self.NORMAL, self.ROOT_A], "stopped"))
        return [why for ok, why in t.asked_rescue(self.SAID if lines is None else lines, runs,
                                                  commands or (q.RECOVERY, b""), slots or [self.SLOTS] * 4) if not ok]

    def test_the_system_restarts_into_rescue_mode(self):
        self.assertEqual(self.failed(), [])

    def test_what_goes_wrong_is_named(self):
        said, normal = self.SAID, run_of([self.NORMAL, self.ROOT_A], "stopped")
        no_restart = "the system did not restart with the reason recovery"
        for kw, whys in (
                # The bootloader's message not written: U-Boot found none.
                ({"commands": (b"", b""), "r2": normal},
                 ["misc's command after the system's restart: b''", "U-Boot did not ask for rescue mode",
                  "the initramfs did not go into rescue mode"]),
                # Written and not read: U-Boot booted as ever and left it.
                ({"commands": (q.RECOVERY, q.RECOVERY), "r2": normal},
                 ["U-Boot did not ask for rescue mode", "the initramfs did not go into rescue mode",
                  "misc's command after rescue mode: b'boot-recovery'"]),
                # The Shell restarted without phone-bootctl, or refused.
                ({"lines": said[:2] + ["PHONE-OTA: answer: restarting into recovery; dev link: restarting into recovery, "
                                       "as the computer asked;"]}, ["the Shell's answer and log:"]),
                ({"lines": said[:2] + ["PHONE-OTA: FAIL: phone-dev reboot recovery: phone-dev: no trusted computer"]},
                 ["the Shell's answer and log: ['PHONE-OTA: asking: phone-dev reboot recovery', 'PHONE-OTA: FAIL: "]),
                ({"lines": said[:1] + said[2:]}, ["phone-dev was not run:"]),
                ({"lines": said[1:]}, ["the system's report: []"]),
                ({"r1": run_of(["[   40.000000] reboot: Power down"], "exited")}, [no_restart + " (exited)"]),
                ({"r1": run_of(["[   40.000000] reboot: Restarting system"], "exited")}, [no_restart + " (exited)"]),
                ({"r1": run_of([self.RESTARTED], "timeout")}, [no_restart + " (timeout)"]),
                ({"r2": run_of([self.RESCUE, self.ROOT_A], "stopped")}, ["the initramfs did not go into rescue mode"]),
                ({"r3": run_of([self.RESCUE, "phone-initramfs: rescue mode: asked"], "stopped")},
                 ["the boot after rescue mode did not start the system"]),
                ({"slots": [self.SLOTS, [(15, 6, 1, 0), (14, 7, 1, 0)], self.SLOTS, self.SLOTS]}, ["the slots changed:"]),
                ({"slots": [None] * 4}, ["the slots changed:"])):
            got = self.failed(**kw)
            self.assertEqual(len(got), len(whys), (kw, got))
            for g, why in zip(got, whys):
                self.assertTrue(g.startswith(why), (g, why))

    def test_what_the_initramfs_says_of_a_pair(self):
        t = object.__new__(q.Test)
        r = object.__new__(q.Run)
        r.how = "exited"
        r.lines = ["[    3.000000] phone-initramfs: slot a: vbmeta signed with Kario's AVB key, rollback index 2, vbmeta_system "
                   "with Kario's system AVB key, rollback index 2, system as its verity descriptor, the vbmeta digest the "
                   "bootloader verified"]
        self.assertTrue(t.vouched(r, "a", 2))
        self.assertFalse(t.vouched(r, "a", 0))
        self.assertFalse(t.vouched(r, "b", 2))
        main = read(ROOT, "cmd", "phone-avb", "main.go")
        for s in ('"vbmeta signed with Kario\'s AVB key, rollback index %d"',
                  '", %s with Kario\'s system AVB key, rollback index %d"',
                  '", %s as its verity descriptor, the vbmeta digest the bootloader verified"',
                  '"the vbmeta digest %x is not the one the bootloader verified (%s)"',
                  '"the bootloader gave no vbmeta digest (androidboot.vbmeta.digest=%q): it vouched for no vbmeta"',
                  '"the hashtree descriptor of %s is not the slot\'s verity descriptor"'):
            self.assertIn(s, main)
        self.assertIn('log "slot $1: ${out#phone-avb: }"', read(OTA_FILES, "slot-avb"))
        why = r"the vbmeta digest 00 is not the one the bootloader verified \(11\)"
        r.lines = ["kario_boot: slot a: verified", "[    3.000000] phone-initramfs: slot a: the vbmeta digest 00 is not the "
                   "one the bootloader verified (11)", "[    3.100000] phone-initramfs: slot a does not start: rebooting in 10 s"]
        self.assertTrue(t.refused_pair(r, "a", why))
        self.assertFalse(t.refused_pair(r, "a", why.replace("00", "22")))
        self.assertFalse(t.refused_pair(r, "b", why))
        r.how = "stopped"
        self.assertFalse(t.refused_pair(r, "a", why))
        r.how = "exited"
        r.lines.insert(1, "[    2.900000] phone-initramfs: slot a: the verity descriptor's signature does not check out")
        self.assertFalse(t.refused_pair(r, "a", why))


class SlotDisk(unittest.TestCase):
    """The disk the driver makes: the root slots where super has them, and
    the partitions copied from the build's disk put back whole."""

    def make(self, t, state=True):
        ab = os.path.join(t, "ab.wic")
        spans = q.qsuper.gpt(ab, [("rootfs_a", 1 << 20), ("state", 2 << 20), ("data", 2 << 20)])
        with open(ab, "r+b") as f:
            for name in ("state", "data"):
                f.seek(spans[name][0])
                f.write(name.encode() * 100)
                f.seek(spans[name][0] + spans[name][1] - 4)
                f.write(b"LAST")
        slot = os.path.join(t, "slot")
        with open(slot, "wb") as f:
            f.write(b"ROOT" * 1024)
        return ab, slot, q.make_disk(os.path.join(t, "disk"), ab, slot, state)

    def test_the_root_slots_inside_super(self):
        with tempfile.TemporaryDirectory() as t:
            _, _, d = self.make(t)
            sup = d.spans["super"]
            for name in ("system_a", "system_b"):
                at, size = d.spans[name]
                self.assertEqual(size, q.SLOT)
                self.assertTrue(sup[0] < at and at + size <= sup[0] + sup[1], name)
                self.assertEqual(d.read(name, 0, 4096), b"ROOT" * 1024)
            self.assertGreaterEqual(abs(d.spans["system_b"][0] - d.spans["system_a"][0]), q.SLOT)
            d.write("system_b", bytes(4096))
            self.assertEqual(d.read("system_a", 0, 4096), b"ROOT" * 1024)
            self.assertEqual(d.read("system_b", 0, 4096), bytes(4096))
            self.assertEqual(d.read("state", 0, 5), b"state")
            self.assertEqual(d.read("userdata", 0, 4), b"data")

    def test_metadata_between_state_and_userdata(self):
        with tempfile.TemporaryDirectory() as t:
            _, _, d = self.make(t)
            names = list(q.qsuper.gpt_parts(d.path))
            self.assertEqual(names, [n for n, role, _, _ in q.sku.plan(q.board()) if role != "root"])
            self.assertEqual(names.index("userdata") + 1, 12)
            state, meta, data = (d.spans[n] for n in ("state", "metadata", "userdata"))
            self.assertEqual(meta, (state[0] + state[1], q.METADATA))
            self.assertEqual(data[0], meta[0] + meta[1])
            self.assertEqual(q.qsuper.gpt_parts(d.path)["metadata"], meta)
            self.assertEqual(d.metadata(), "zero")
            self.assertEqual(d.read("state", 0, 5), b"state")
            self.assertEqual(d.read("userdata", 0, 4), b"data")

    def test_a_pair_into_its_slot(self):
        with tempfile.TemporaryDirectory() as t:
            _, _, d = self.make(t)
            tst = object.__new__(q.Test)
            tst.disk = d
            vb, system = os.path.join(t, "vbmeta.img"), os.path.join(t, "vbmeta_system.img")
            for path, data in ((vb, b"VBMETA"), (system, b"SYSTEM")):
                with open(path, "wb") as f:
                    f.write(data)
            tst.vb = {"p": (vb, system, "00" * 32)}
            d.write("vbmeta_system_b", b"\xff" * q.VBMETA)
            tst.pair("b", "p")
            self.assertEqual(d.read("vbmeta_b", 0, q.VBMETA), b"VBMETA".ljust(q.VBMETA, b"\0"))
            self.assertEqual(d.read("vbmeta_system_b", 0, q.VBMETA), b"SYSTEM".ljust(q.VBMETA, b"\0"))
            self.assertEqual(d.read("vbmeta_a", 0, 6) + d.read("vbmeta_system_a", 0, 6), bytes(12))

    def test_back(self):
        with tempfile.TemporaryDirectory() as t:
            ab, _, d = self.make(t)
            tst = object.__new__(q.Test)
            tst.ab_disk, tst.disk = ab, d
            want = d.read("state", 0, d.spans["state"][1])
            self.assertEqual(want[-4:], b"LAST")
            d.write("state", b"\xff" * d.spans["state"][1])
            tst.back("state")
            self.assertEqual(d.read("state", 0, d.spans["state"][1]), want)
            d.write("userdata", b"\xff" * 4096)
            tst.back("userdata")
            self.assertEqual(d.read("userdata", 0, 4096), b"data" * 100 + bytes(4096 - 400))

    def test_without_a_state_partition(self):
        with tempfile.TemporaryDirectory() as t:
            _, _, d = self.make(t, state=False)
            self.assertNotIn("state", d.spans)
            names = list(q.qsuper.gpt_parts(d.path))
            self.assertEqual(names, [n for n, role, _, _ in q.sku.plan(q.board(False)) if role != "root"])
            # The kernel's vda11, which the harness reads from the GPT.
            self.assertEqual(names.index("userdata") + 1, 11)
            self.assertEqual(d.spans["metadata"][1], q.METADATA)
            size = d.spans["userdata"][1]
            self.assertEqual(d.read("userdata", 0, 4), b"data")
            self.assertEqual(d.read("userdata", size - 4, 4), b"LAST")
            self.assertEqual(d.read("system_a", 0, 4096), b"ROOT" * 1024)


class NoState(unittest.TestCase):
    """The disk without its state partition that qemu-rescueerase.sh boots:
    the board and the initramfs' reading of it, the disk as the driver
    leaves it for the harness's copies, QEMU's arguments the harness
    starts it with."""

    def test_the_board(self):
        conf = q.sku.partitions_conf(q.board(False))
        for line in ("slots=bootctl", "root=system", "data=userdata", "state=", "super=super", "avb=bootloader",
                     "vbmeta=vbmeta", "vbmeta_system=vbmeta_system"):
            self.assertIn(line + "\n", conf)
        self.assertNotIn("state=state\n", conf)
        self.assertEqual([n for n, _, _, _ in q.sku.plan(q.board(False))],
                         [n for n, _, _, _ in q.sku.plan(q.board()) if n != "state"])
        self.assertEqual(cpio_files(q.ramdisk(None, state=False))["etc/phone/partitions.conf"], conf.encode())
        self.assertIn(b"state=state\n", cpio_files(q.ramdisk(None))["etc/phone/partitions.conf"])
        self.assertNotEqual(q.board(False)["id"], q.board()["id"])

    def test_the_initramfs_finds_no_state_partition(self):
        # No state partition: slot-init's rescue gets none, and rescue mode
        # empties the data partition in place (rescue's rescue_erase).
        with tempfile.TemporaryDirectory() as t:
            conf = os.path.join(t, "partitions.conf")
            with open(conf, "w") as f:
                f.write(q.sku.partitions_conf(q.board(False)))
            r = subprocess.run(["sh", "-c", '. "$1"; parts_conf "$2"; echo "$slots $slotctl $root_part $data_part [$state_part]"',
                                "sh", os.path.join(OTA_FILES, "slot-abl"), conf], capture_output=True, text=True)
        self.assertEqual(r.stdout.strip(), "bootctl phone-bootctl system userdata []", r.stderr)
        self.assertIn('rescue "$why" "" "$state"', read(OTA_FILES, "slot-init"))

    def test_the_disk_the_harness_copies(self):
        with tempfile.TemporaryDirectory() as t:
            path = os.path.join(t, "uboot.img")
            names = ("boot_a", "boot_b", "vbmeta_a", "vbmeta_b", "vbmeta_system_a", "vbmeta_system_b", "misc", "frp",
                     "metadata", "userdata")
            with open(path, "wb") as f:
                f.truncate((len(names) + 1) << 20)
            d = q.Disk(path, {n: ((i + 1) << 20, 1 << 20) for i, n in enumerate(names)})
            d.write("userdata", b"DATA")
            d.misc([(15, 0, 0), (14, 7, 0)], q.RECOVERY, shipped=False)
            d.frp(True)
            files = {}
            for name in ("plain", "good", "vb-plain", "sys-plain", "vb-good0", "sys-good0"):
                files[name] = os.path.join(t, name)
                with open(files[name], "wb") as f:
                    f.write(name.upper().encode())
            tst = object.__new__(q.Test)
            tst.disk, tst.work, tst.state = d, t, False
            tst.flash = os.path.join(t, "pflash1.img")
            tst.boot = {"plain": files["plain"], "good": files["good"]}
            tst.vb = {n: (files["vb-" + n], files["sys-" + n], "00" * 32) for n in ("plain", "good0")}
            tst.qemu = ["qemu-system-aarch64", "-nographic", "-no-reboot", "-bios", "u-boot.bin",
                        "-drive", f"if=pflash,format=raw,unit=1,file={tst.flash}",
                        "-drive", f"id=disk0,file={path},if=none,format=raw", "-device", "virtio-blk-pci,drive=disk0",
                        "-netdev", "user,id=net0,hostfwd=udp:127.0.0.1:40000-:5554", "-device", "virtio-net-pci,netdev=net0"]
            tst.nostate()
            for s in "ab":
                self.assertEqual(d.read(f"boot_{s}", 0, 8), b"PLAIN" + bytes(3))
                self.assertEqual(d.read(f"vbmeta_{s}", 0, 12), b"VB-PLAIN" + bytes(4))
                self.assertEqual(d.read(f"vbmeta_system_{s}", 0, 12), b"SYS-PLAIN" + bytes(3))
            self.assertEqual(d.slots(), [(15, 7, 1, 0), (14, 7, 1, 0)])
            self.assertEqual(d.command(), b"")
            self.assertEqual(d.read("misc", q.RECORD_AT, 16), q.shipped_record())
            self.assertEqual(d.frp_bit(), 0)
            self.assertEqual(q.pflash_read(tst.flash), (False, [0, 0, 0, 0]))
            self.assertEqual(d.read("userdata", 0, 4), b"DATA")
            self.assertEqual(d.metadata(), "marked")
            args = read(t, "qemu.args").splitlines()
            self.assertEqual(args, [a if not a.startswith("user,id=net0,") else "user,id=net0" for a in tst.qemu])
            self.assertFalse([a for a in args if " " in a or "hostfwd" in a])
            # The paths the harness puts each case's copy in for.
            sh = read(HERE, "qemu-rescueerase.sh")
            self.assertIn(f"id=disk0,file={path},if=none,format=raw", args)
            self.assertIn('-e "s|file=$src/uboot.img,|file=$disk,|"', sh)
            self.assertIn(f"if=pflash,format=raw,unit=1,file={tst.flash}", args)
            self.assertIn('-e "s|file=$src/pflash1.img\\$|file=$disk.flash|"', sh)
            self.assertIn('qemu-uboot.py nostate "$(pwd)/$deploy"', sh)

    def test_the_plain_boot_image_logs_as_qemu_wiperepair_boots(self):
        wr = read(HERE, "qemu-wiperepair.sh")
        self.assertIn(f'bootparams="{q.SERVICES}"', wr)
        self.assertIn('("plain", desc, f"ip=dhcp {SERVICES}")', read(HERE, "qemu-uboot.py"))
        self.assertEqual(q.RECOVERY, b"boot-recovery")
        self.assertIn("printf 'boot-recovery'", read(HERE, "qemu-rescueerase.sh"))

    def test_the_makefile_runs_the_harness(self):
        mk = read(ROOT, "Makefile")
        rule = re.search(r"^yocto-rescueerase-test: yocto-src\n\t(.*)$", mk, re.M)
        self.assertIsNotNone(rule)
        self.assertIn("$(KASCONF):$(KAS_UBOOT)", rule.group(1))
        self.assertIn("bitbake u-boot phone-image && sh $(KAS_KARIO)/yocto/qemu-rescueerase.sh", rule.group(1))
        self.assertRegex(mk, r"(?m)^\.PHONY:.* yocto-rescueerase-test( |$)")


if __name__ == "__main__":
    unittest.main()
