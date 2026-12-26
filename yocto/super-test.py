#!/usr/bin/env python3
"""Test Android's dynamic partitions as Kario uses them (43-phone-partitions.md
§7.2): the super image phone-lpmake.py writes, and phone-initramfs mapping
the root slots from it (slot-super), without bitbake, QEMU or root.

The metadata is AOSP liblp's: what phone-lpmake.py writes is byte for byte
what AOSP's lpmake writes for the same partitions (the golden values below
are of lpmake's own output: android-tools 35.0.2 of Alpine 3.22, run on
2026-11-29), and reads back as liblp reads it, the primary copy or else
its backup, refusing what liblp refuses (checksums, versions, bounds). An
lpdump on PATH reads it too.

slot-super reads the same metadata in the initramfs' shell (dd, busybox's
od -b, openssl, as busybox has them) and gives dmsetup the tables
phone-lpmake.py computes; a stand-in for dmsetup maps them as the kernel
would (a dm-N device in sysfs, its contents the extents), and slot-abl's
part finds the slots by name. Then the whole of slot-init on a super
board, the bootloader's slot (abl) and the state partition's (the QEMU
disk's): the slot opens through dm-verity on its dm-linear device and
the system starts. Before slot-super the initramfs found no root on such
a board and rebooted (abl) or stopped in a shell (state).

With root, losetup and dmsetup, the mapping runs against a loop device
with the kernel's device mapper (skipped otherwise).

    super-test.py
"""
import contextlib
import hashlib
import importlib.util
import io
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
import uuid

HERE = os.path.dirname(os.path.abspath(__file__))
FW = os.path.dirname(HERE)
LPMAKE = os.path.join(HERE, "meta-phone", "files", "phone-lpmake.py")
OTA = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-ota", "files")
WIPE = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-wipe", "files", "data-wipe")
MIB = 1 << 20

spec = importlib.util.spec_from_file_location("lpmake", LPMAKE)
lp = importlib.util.module_from_spec(spec)
spec.loader.exec_module(lp)
sys.path.insert(0, os.path.join(FW, "tools"))
import sku  # noqa: E402

# sha256 of the first MiB (the metadata) of lpmake's whole image of
#   --metadata-size 65536 --metadata-slots 2 --super-name super --device super:12582912
#   --group kario_a:5242880 --group kario_b:5242880
#   --partition system_a:readonly:4194304:kario_a --image system_a=<image>
#   --partition system_b:readonly:4194304:kario_b
# (each group half of the 11 MiB after the metadata, in whole MiB; run on
# 2026-12-04, the same lpmake), and with each group exactly its slot's
# size (--group kario_a:4194304 --group kario_b:4194304).
GOLDEN_IMAGE = "c2cf1cc146c442cadc1a4ab6732bd281b4fe2d9d35f7bba06a667f2e1650f4ca"
GOLDEN_IMAGE_SLOT_GROUPS = "38ebfa812d3e9a209302ac742c0a7b29fef60c295534b74a41e48633f3d9d9a1"
# sha256 of lpmake's metadata-only image (the geometry, then one metadata
# copy) for a 64 MiB super with system_a and system_b of 20 MiB each, the
# groups 31 MiB (2026-12-04), and 20 MiB.
GOLDEN_EMPTY = "9aaef28c771fa0d869beae6b1a84c50825cb36bf5cba0215b00565938dd7b011"
GOLDEN_EMPTY_SLOT_GROUPS = "c86d078d36cdfe4da6181d98d266ce2a4a799f944f9d22376d1c23557aa0d915"


def pattern(n, seed):
    """n bytes no run of zeros makes sparse."""
    block = hashlib.sha256(seed.encode()).digest() * 128
    return (block * (n // len(block) + 1))[:n]


class Format(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)

    def file(self, name, data):
        path = os.path.join(self.dir, name)
        with open(path, "wb") as f:
            f.write(data)
        return path

    def test_as_aosp_lpmake_writes_it(self):
        out = os.path.join(self.dir, "super.img")
        a = self.file("a", pattern(2998272, "a"))
        for group, golden in ((None, GOLDEN_IMAGE), (4 * MIB, GOLDEN_IMAGE_SLOT_GROUPS)):
            lp.make(out, "super", 12 * MIB, [("system_a", 4 * MIB, a), ("system_b", 4 * MIB, None)], group)
            with open(out, "rb") as f:
                self.assertEqual(hashlib.sha256(f.read(MIB)).hexdigest(), golden, group)
        for group, golden in ((None, GOLDEN_EMPTY), (20 * MIB, GOLDEN_EMPTY_SLOT_GROUPS)):
            lp.make(out, "super", 64 * MIB, [("system_a", 20 * MIB, None), ("system_b", 20 * MIB, None)], group)
            with open(out, "rb") as f:
                f.seek(4096)
                geometry = f.read(4096)
                f.seek(12288)
                metadata = f.read(488)
            self.assertEqual(hashlib.sha256(geometry + metadata).hexdigest(), golden, group)

    def test_the_group_cap(self):
        """Each slot's group may grow to half of what the metadata leaves
        (whole MiB): the reference phones' 8 GiB super, the QEMU disk's
        (just its two slots: no room to grow), this file's 12 MiB."""
        self.assertEqual(lp.group_cap(8 << 30), 4095 * MIB)
        qs = qemu_super()
        self.assertEqual(lp.group_cap(qs.SUPER), qs.SLOT)
        self.assertEqual(lp.group_cap(12 * MIB), 5 * MIB)
        self.assertEqual(lp.group_cap(12 * MIB + 4096), 5 * MIB)
        out = os.path.join(self.dir, "super.img")
        lp.make(out, "super", 12 * MIB, [("system_a", 4 * MIB, None), ("system_b", 4 * MIB, None)])
        for slot in (0, 1):
            self.assertEqual([(g["name"], g["maximum_size"]) for g in lp.read(out, slot)["groups"]],
                             [("default", 0), ("kario_a", 5 * MIB), ("kario_b", 5 * MIB)])
        # The two groups' maxima never add up to more than super has.
        for size in (12 * MIB, 13 * MIB, 64 * MIB + 4096, 8 << 30):
            self.assertLessEqual(2 * lp.group_cap(size), size - MIB)
        r = subprocess.run([sys.executable, LPMAKE, "make", out, "--size", "12M", "--group-size", "4M",
                            "--partition", "system_a:4M", "--partition", "system_b:4M"], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        r = subprocess.run([sys.executable, LPMAKE, "dump", out], capture_output=True, text=True)
        self.assertIn("group kario_b: maximum 4194304 bytes", r.stdout)

    def test_round_trip(self):
        a, b = pattern(3 * MIB + 4096, "a"), pattern(MIB, "b")
        out = os.path.join(self.dir, "super.img")
        where = lp.make(out, "super", 20 * MIB, [("system_a", 8 * MIB, self.file("a", a)),
                                                 ("system_b", 8 * MIB, self.file("b", b))])
        self.assertEqual(where, {"system_a": MIB, "system_b": 9 * MIB})
        self.assertEqual(os.path.getsize(out), 20 * MIB)
        for slot in (0, 1):
            m = lp.read(out, slot)
            self.assertEqual(m["version"], (10, 0))
            self.assertEqual(m["geometry"], {"metadata_max_size": 65536, "metadata_slot_count": 2, "logical_block_size": 4096})
            self.assertEqual(m["devices"], [{"first_logical_sector": 2048, "alignment": MIB, "alignment_offset": 0,
                                             "size": 20 * MIB, "name": "super", "flags": 0}])
            self.assertEqual([(g["name"], g["maximum_size"]) for g in m["groups"]],
                             [("default", 0), ("kario_a", 9 * MIB), ("kario_b", 9 * MIB)])
            self.assertEqual(m["partitions"], [
                {"name": "system_a", "attributes": lp.ATTR_READONLY, "group": "kario_a",
                 "extents": [{"sectors": 16384, "type": 0, "target": 2048, "device": 0}]},
                {"name": "system_b", "attributes": lp.ATTR_READONLY, "group": "kario_b",
                 "extents": [{"sectors": 16384, "type": 0, "target": 18432, "device": 0}]}])
        m = lp.read(out)
        self.assertEqual(lp.table(m, "system_b", "/dev/sda5"), ["0 16384 linear /dev/sda5 18432"])
        with open(out, "rb") as f:
            f.seek(MIB)
            self.assertEqual(f.read(len(a)), a)
            self.assertEqual(f.read(8 * MIB - len(a)), bytes(8 * MIB - len(a)))
            self.assertEqual(f.read(len(b)), b)
        # The command, as the build runs it.
        r = subprocess.run([sys.executable, LPMAKE, "dump", out], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("partition system_b (kario_b, readonly): 16384 sectors at 18432", r.stdout)
        r = subprocess.run([sys.executable, LPMAKE, "table", out, "system_a", "/dev/sda5"], capture_output=True, text=True)
        self.assertEqual(r.stdout, "0 16384 linear /dev/sda5 2048\n")
        r = subprocess.run([sys.executable, LPMAKE, "table", "--slot", "b", out, "system_b", "/dev/sda5"],
                           capture_output=True, text=True)
        self.assertEqual(r.stdout, "0 16384 linear /dev/sda5 18432\n")

    def corrupt(self, path, at):
        with open(path, "r+b") as f:
            f.seek(at)
            byte = f.read(1)
            f.seek(at)
            f.write(bytes([byte[0] ^ 0xFF]))

    def test_the_backups_and_the_checksums(self):
        out = os.path.join(self.dir, "super.img")
        lp.make(out, "super", 12 * MIB, [("system_a", 4 * MIB, None), ("system_b", 4 * MIB, None)])
        want = lp.read(out)
        # The primary geometry, slot 0's primary metadata (its tables):
        # the backups serve.
        self.corrupt(out, 4096 + 44)
        self.corrupt(out, 12288 + 128 + 3)
        self.assertEqual(lp.read(out), want)
        with open(out, "rb") as f:
            f.seek(12288)
            primary = f.read(65536)
        with self.assertRaisesRegex(lp.Bad, "tables' checksum"):
            lp.parse_metadata(primary, want["geometry"])
        # Slot 0's backup broken too: slot 1's copies are still whole.
        self.corrupt(out, 12288 + 2 * 65536 + 20)
        with self.assertRaisesRegex(lp.Bad, "header's checksum"):
            lp.read(out, 0)
        self.assertEqual(lp.read(out, 1)["partitions"], want["partitions"])
        self.corrupt(out, 8192 + 44)
        with self.assertRaisesRegex(lp.Bad, "geometry's checksum"):
            lp.read(out)

    def test_what_liblp_refuses(self):
        good = lp.metadata_blob(*lp.layout("super", 12 * MIB, [("system_a", 4 * MIB)])[:4])
        geometry = lp.parse_geometry(lp.geometry_blob())
        lp.parse_metadata(good, geometry)

        def resum(raw):
            raw = bytearray(raw)
            raw[12:44] = bytes(32)
            raw[12:44] = hashlib.sha256(raw[:128]).digest()
            return bytes(raw)

        for what, raw, why in (
            ("major version", resum(good[:4] + b"\x0b\x00" + good[6:]), "version 11.0"),
            ("minor version", resum(good[:6] + b"\x03\x00" + good[8:]), "version 10.3"),
            ("10.2 without its header", resum(good[:6] + b"\x02\x00" + good[8:]), "a header of 128 bytes for version 10.2"),
            ("table bounds", resum(good[:84] + (99).to_bytes(4, "little") + good[88:]), "out of bounds"),
            ("entry size", resum(good[:88] + (53).to_bytes(4, "little") + good[92:]), "entry size"),
            ("header checksum", good[:20] + b"\0" + good[21:], "header's checksum"),
            ("tables", good[:200] + bytes([good[200] ^ 1]) + good[201:], "tables' checksum"),
            ("magic", b"\0" + good[1:], "no metadata header magic"),
        ):
            with self.subTest(what), self.assertRaisesRegex(lp.Bad, why):
                lp.parse_metadata(raw, geometry)

    def test_refused(self):
        img = self.file("big", pattern(4 * MIB + 1, "x"))
        out = os.path.join(self.dir, "super.img")
        for parts, size, why in (
            ([("system_a", 4 * MIB, None), ("system_b", 4 * MIB, None)], 8 * MIB, "do not fit"),
            ([("system_a", 4 * MIB + 4096, None)], 12 * MIB, "not a positive multiple of 1 MiB"),
            ([("system_a", 4 * MIB, img)], 12 * MIB, "is 4194305 bytes, the partition 4194304"),
            ([("system_a", 4 * MIB, None), ("system_a", 4 * MIB, None)], 12 * MIB, "given twice"),
            ([("system-a", 4 * MIB, None)], 12 * MIB, "not a partition name"),
            ([("system_a", 4 * MIB, None)], 12 * MIB + 512, "a multiple of 4096"),
            # A slot bigger than its group may grow: half of super after
            # the metadata.
            ([("system_a", 6 * MIB, None)], 12 * MIB, "6291456 bytes do not fit its group kario_a's maximum of 5242880"),
        ):
            with self.subTest(why), self.assertRaisesRegex(lp.Bad, why):
                lp.make(out, "super", size, parts)
        for group, why in ((6 * MIB, "at most half of the 11534336 bytes after the metadata \\(5242880\\)"),
                           (4 * MIB + 4096, "a positive multiple of 1 MiB"), (0, "a positive multiple of 1 MiB"),
                           (3 * MIB, "4194304 bytes do not fit its group kario_a's maximum of 3145728")):
            with self.subTest(group=group), self.assertRaisesRegex(lp.Bad, why):
                lp.make(out, "super", 12 * MIB, [("system_a", 4 * MIB, None), ("system_b", 4 * MIB, None)], group)

    def test_aosp_lpdump_reads_it(self):
        if not shutil.which("lpdump"):
            self.skipTest("no lpdump (AOSP's, android-tools) on PATH")
        out = os.path.join(self.dir, "super.img")
        lp.make(out, "super", 12 * MIB, [("system_a", 4 * MIB, None), ("system_b", 4 * MIB, None)])
        r = subprocess.run(["lpdump", out], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("Metadata version: 10.0", r.stdout)
        self.assertIn("super: 10240 .. 18432: system_b (8192 sectors)", r.stdout)


# A stand-in for dmsetup create: the device the kernel would make (dm-N in
# sysfs, named; its contents the table's extents) and the table, logged.
# /dev/mapper/<name> only under DM_DISABLE_UDEV, as libdevmapper with udev
# sync makes it (lvm2's dmsetup leaves it to udev otherwise).
DMSETUP = """#!/bin/sh
[ "$1" = create ] || exit 1
[ -z "$DM_REFUSE" ] || exit 1
n=0
while [ -e "$PHONE_SYSFS/class/block/dm-$n" ]; do n=$((n + 1)); done
mkdir -p "$PHONE_SYSFS/class/block/dm-$n/dm"
echo "$2" > "$PHONE_SYSFS/class/block/dm-$n/dm/name"
printf 'MAJOR=253\\nMINOR=%s\\nDEVNAME=dm-%s\\nDEVTYPE=disk\\n' $n $n > "$PHONE_SYSFS/class/block/dm-$n/uevent"
: > "$PHONE_DEV/dm-$n"
if [ "$DM_DISABLE_UDEV" = 1 ]; then
	mkdir -p "$PHONE_DEV/mapper"
	ln -s "../dm-$n" "$PHONE_DEV/mapper/$2"
fi
while read -r start len kind dev at; do
	echo "dmsetup create $2: $start $len $kind${dev:+ $dev $at}" >> "$DM_LOG"
	case $kind in
	linear) dd if="$dev" of="$PHONE_DEV/dm-$n" bs=512 skip="$at" seek="$start" count="$len" conv=notrunc 2> /dev/null ;;
	zero) dd if=/dev/zero of="$PHONE_DEV/dm-$n" bs=512 seek="$start" count="$len" conv=notrunc 2> /dev/null ;;
	esac
done
"""


class Disk:
    """A fake sysfs and /dev: GPT partitions by name, each a file."""

    def __init__(self, root):
        self.sys = os.path.join(root, "sys")
        self.dev = os.path.join(root, "dev")
        os.makedirs(os.path.join(self.sys, "class", "block"))
        os.makedirs(self.dev)

    def part(self, devname, partname, data=b"", size=None, tree=None):
        d = os.path.join(self.sys, "class", "block", devname)
        os.makedirs(d)
        with open(os.path.join(d, "uevent"), "w") as f:
            f.write(f"MAJOR=8\nMINOR=1\nDEVNAME={devname}\nDEVTYPE=partition\nPARTN=1\nPARTNAME={partname}\n")
        path = os.path.join(self.dev, devname)
        if isinstance(data, str):
            shutil.copyfile(data, path)
        else:
            with open(path, "wb") as f:
                f.write(data)
                if size:
                    f.truncate(size)
        with open(os.path.join(d, "size"), "w") as f:
            f.write(f"{os.path.getsize(path) // 512}\n")
        if tree:
            shutil.copytree(tree, path + ".tree")
        return path


def ext4(n=8192):
    img = bytearray(n)
    img[1080:1082] = b"\x53\xef"
    return bytes(img)


class Mapping(unittest.TestCase):
    """slot-super against a super partition phone-lpmake.py wrote."""

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)
        self.disk = Disk(self.dir)
        self.bin = os.path.join(self.dir, "bin")
        os.makedirs(self.bin)
        self.log = os.path.join(self.dir, "dm.log")
        path = os.path.join(self.bin, "dmsetup")
        with open(path, "w") as f:
            f.write(DMSETUP)
        os.chmod(path, 0o755)
        self.a, self.b = pattern(2 * MIB + 4096, "slot a"), pattern(MIB, "slot b")
        self.img = os.path.join(self.dir, "super.img")
        lp.make(self.img, "super", 12 * MIB, [("system_a", 4 * MIB, self.file("a", self.a)),
                                              ("system_b", 4 * MIB, self.file("b", self.b))])

    def file(self, name, data):
        path = os.path.join(self.dir, name)
        with open(path, "wb") as f:
            f.write(data)
        return path

    def sh(self, script, env=None):
        e = {"PATH": self.bin + os.pathsep + os.environ["PATH"], "PHONE_SYSFS": self.disk.sys,
             "PHONE_DEV": self.disk.dev, "DM_LOG": self.log, **(env or {})}
        return subprocess.run(["sh", "-c", f'. "{OTA}/slot-abl"; . "{OTA}/slot-super"; log() {{ echo "log: $*"; }}; '
                               f'root_part=system super_part=super; {script}'], capture_output=True, text=True, env=e)

    def tables(self):
        if not os.path.exists(self.log):
            return []
        with open(self.log) as f:
            return f.read().splitlines()

    def test_the_root_pair_mapped(self):
        sda5 = self.disk.part("sda5", "super", self.img)
        self.disk.part("sda6", "userdata", ext4())
        r = self.sh('super_map && echo "a=$(part system_a) b=$(part system_b) data=$(part userdata)"')
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        meta = lp.read(self.img)
        self.assertEqual(self.tables(), [f"dmsetup create system_{s}: {line}" for s in "ab"
                                         for line in lp.table(meta, f"system_{s}", sda5)])
        self.assertIn(f"a={self.disk.dev}/dm-0 b={self.disk.dev}/dm-1 data={self.disk.dev}/sda6", r.stdout)
        self.assertIn(f"log: super: system_a, 8192 sectors of {sda5} (dm-linear): 0 8192 linear {sda5} 2048;", r.stdout)
        with open(os.path.join(self.disk.dev, "dm-0"), "rb") as f:
            self.assertEqual(f.read(len(self.a)), self.a)
        with open(os.path.join(self.disk.dev, "dm-1"), "rb") as f:
            got = f.read()
        self.assertEqual((len(got), got[:len(self.b)]), (4 * MIB, self.b))
        # The names RAUC's system.conf gives the slots (/dev/mapper/<name>).
        with open(os.path.join(self.disk.dev, "mapper", "system_a"), "rb") as f:
            self.assertEqual(f.read(len(self.a)), self.a)
        with open(os.path.join(self.disk.dev, "mapper", "system_b"), "rb") as f:
            self.assertEqual(f.read(len(self.b)), self.b)
        # A GPT partition comes before a device-mapper device of its name.
        self.disk.part("sdf1", "system_b")
        self.assertEqual(self.sh("part system_b").stdout, f"{self.disk.dev}/sdf1\n")

    def test_the_conf(self):
        conf = self.file("partitions.conf", sku.partitions_conf({"id": "x", "partitions": {"slots": "abl", "part": [
            {"name": "super", "role": "super", "size": 12 * MIB},
            {"name": "system", "ab": True, "role": "root", "super": True, "size": 4 * MIB}]}}).encode())
        self.assertEqual(self.sh(f'super_conf "{conf}"; echo "[$super_part]"').stdout, "[super]\n")
        bad = self.file("bad.conf", b"super=$(reboot)\nsuper=../x\n")
        self.assertEqual(self.sh(f'super_conf "{bad}"; echo "[$super_part]"').stdout, "[]\n")
        self.assertEqual(self.sh(f'super_conf "{self.dir}/none"; echo "[$super_part]"').stdout, "[]\n")

    def corrupt(self, path, at):
        with open(path, "r+b") as f:
            f.seek(at)
            byte = f.read(1)
            f.seek(at)
            f.write(bytes([byte[0] ^ 0xFF]))

    def test_the_backups(self):
        sda5 = self.disk.part("sda5", "super", self.img)
        # The primary geometry; slot 0's header and tables, slot 1's
        # magic: each slot's backup serves.
        for at in (4096 + 40, 12288 + 20, 12288 + 128 + 60, 12288 + 65536 + 2):
            self.corrupt(sda5, at)
        r = self.sh("super_map")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertEqual(len(self.tables()), 2)
        for s in "ab":
            self.assertIn(f"log: super: slot {s}'s primary metadata on {sda5} does not check out: its backup", r.stdout)

    def slot_copy(self, path, slot, parts):
        """Slot <slot>'s copy of the metadata (its primary and its backup)
        rewritten with parts, (name, [(sectors, first sector), ...]) each,
        as an update that resized the slot it wrote leaves it; the other
        slot's copy stays as it was."""
        partitions, extents = [], []
        for name, ext in parts:
            partitions.append((name.encode(), lp.ATTR_READONLY, len(extents), len(ext), 1 if name.endswith("_a") else 2))
            extents += [(n, lp.TARGET_LINEAR, at, 0) for n, at in ext]
        groups = [(b"default", 0, 0), (b"kario_a", 0, 5 * MIB), (b"kario_b", 0, 5 * MIB)]
        devices = [(2048, MIB, 0, 12 * MIB, b"super", 0)]
        blob = lp.metadata_blob(partitions, extents, groups, devices)
        offsets = lp.metadata_offsets(lp.METADATA_MAX, lp.SLOTS)
        with open(path, "r+b") as f:
            for at in (offsets[slot], offsets[lp.SLOTS + slot]):
                f.seek(at)
                f.write(blob.ljust(lp.METADATA_MAX, b"\0"))

    def test_each_slot_from_its_own_copy(self):
        """An update grew system_b into super's free space and rewrote
        slot b's copy only (liblp's copy per slot): system_b comes from
        slot b's copy, system_a from slot a's. Before, the first copy that
        checked out (slot a's) gave both, system_b without its new extent."""
        grown = pattern(MIB, "grown b")
        with open(self.img, "r+b") as f:
            f.seek(9 * MIB)
            f.write(grown)
        self.slot_copy(self.img, 1, [("system_a", [(8192, 2048)]), ("system_b", [(8192, 10240), (2048, 18432)])])
        self.assertEqual(lp.table(lp.read(self.img, 1), "system_b", "x"),
                         ["0 8192 linear x 10240", "8192 2048 linear x 18432"])
        self.assertEqual(lp.table(lp.read(self.img, 0), "system_b", "x"), ["0 8192 linear x 10240"])
        sda5 = self.disk.part("sda5", "super", self.img)
        r = self.sh("super_map")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertEqual(self.tables(), [f"dmsetup create system_a: 0 8192 linear {sda5} 2048",
                                         f"dmsetup create system_b: 0 8192 linear {sda5} 10240",
                                         f"dmsetup create system_b: 8192 2048 linear {sda5} 18432"])
        with open(os.path.join(self.disk.dev, "dm-1"), "rb") as f:
            got = f.read()
        self.assertEqual((len(got), got[:len(self.b)], got[4 * MIB:]), (5 * MIB, self.b, grown))
        # Slot b's primary broken: its backup, never slot a's copy.
        os.remove(self.log)
        shutil.rmtree(os.path.join(self.disk.sys, "class", "block", "dm-0"))
        shutil.rmtree(os.path.join(self.disk.sys, "class", "block", "dm-1"))
        self.corrupt(sda5, 12288 + 65536 + 300)
        r = self.sh("super_map")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn(f"dmsetup create system_b: 8192 2048 linear {sda5} 18432", self.tables())
        self.assertIn(f"log: super: slot b's primary metadata on {sda5} does not check out: its backup", r.stdout)
        # Neither copy of slot a's: system_a is not mapped (slot b's copy
        # may be older than slot a's last install), system_b still is.
        os.remove(self.log)
        shutil.rmtree(os.path.join(self.disk.sys, "class", "block", "dm-0"))
        shutil.rmtree(os.path.join(self.disk.sys, "class", "block", "dm-1"))
        shutil.copyfile(self.img, sda5)
        self.corrupt(sda5, 12288 + 300)
        self.corrupt(sda5, 12288 + 2 * 65536 + 300)
        r = self.sh("super_map")
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        self.assertEqual([t.split(":")[0] for t in self.tables()], ["dmsetup create system_b"] * 2)
        self.assertIn(f"log: super: no copy of slot a's metadata on {sda5} checks out: system_a is not mapped", r.stdout)

    def test_what_is_not_mapped(self):
        sda5 = self.disk.part("sda5", "super", self.img)
        # Every copy of the metadata broken.
        for i in range(4):
            self.corrupt(sda5, 12288 + i * 65536 + 300)
        r = self.sh("super_map")
        self.assertEqual((r.returncode, self.tables()), (1, []))
        for s in "ab":
            self.assertIn(f"no copy of slot {s}'s metadata on {sda5} checks out: system_{s} is not mapped", r.stdout)
        # No metadata at all (the geometry and its backup).
        shutil.copyfile(self.img, sda5)
        self.corrupt(sda5, 4096)
        self.corrupt(sda5, 8192)
        r = self.sh("super_map")
        self.assertEqual((r.returncode, self.tables()), (1, []))
        self.assertIn("holds no logical partition metadata that checks out", r.stdout)
        # A super partition shorter than system_b's extent: system_a only.
        shutil.copyfile(self.img, sda5)
        with open(os.path.join(self.disk.sys, "class", "block", "sda5", "size"), "w") as f:
            f.write(f"{8 * MIB // 512}\n")
        r = self.sh("super_map; echo $?")
        self.assertEqual(r.stdout.splitlines()[-1], "1")
        self.assertEqual([t.split(":")[0] for t in self.tables()], ["dmsetup create system_a"])
        self.assertIn("super: system_b: an extent off", r.stdout)
        # Logical partitions of other names; dmsetup refusing.
        r = self.sh("root_part=vendor; super_map")
        self.assertIn("super: no logical partition vendor_a", r.stdout)
        r = self.sh("super_map", env={"DM_REFUSE": "1"})
        self.assertIn("super: system_a: dmsetup refused the table", r.stdout)
        # No super partition: given up after 30 s.
        r = self.sh("sleep() { :; }; super_part=nosuch; super_map")
        self.assertEqual(r.returncode, 1)
        self.assertIn("super: no partition nosuch after 30 s", r.stdout)


class SlotInit(unittest.TestCase):
    """All of slot-init on a super board, in a fake root: the paths it
    names under /etc, /proc, /state, /root and /usr/lib/phone moved there,
    the programs that need the kernel stood in for, a block device a
    file."""

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)
        self.disk = Disk(self.dir)
        self.bin = os.path.join(self.dir, "bin")
        self.lib = os.path.join(self.dir, "lib")
        self.etc = os.path.join(self.dir, "etc", "phone")
        self.ops = os.path.join(self.dir, "ops")
        for d in (self.bin, self.lib, self.etc, os.path.join(self.dir, "proc"), os.path.join(self.dir, "state"),
                  os.path.join(self.dir, "root")):
            os.makedirs(d)
        for name in ("slot-abl", "slot-super", "slot-avb", "slot-choose", "rescue", "fw-parts"):
            if os.path.exists(os.path.join(OTA, name)):
                os.symlink(os.path.join(OTA, name), os.path.join(self.lib, name))
        os.symlink(WIPE, os.path.join(self.lib, "data-wipe"))
        with open(os.path.join(self.bin, "dmsetup"), "w") as f:
            f.write(DMSETUP)
        openssl = shutil.which("openssl")
        stubs = {
            "dmsetup": None,
            # The descriptor's signature is the A/B tests' (slots_test.py,
            # rauc-abl); here it checks out.
            "openssl": f'if [ "$1" = cms ]; then echo "openssl cms -verify" >> {self.ops}; exit 0; fi\nexec {openssl} "$@"\n',
            # The slot's vbmeta is phone-avb's (slot_avb_test.py); here it
            # checks out.
            "phone-avb": 'echo "vbmeta checked"\n',
            "veritysetup": f'echo "veritysetup $*" >> {self.ops}\n',
            "mount": f'echo "mount $*" >> {self.ops}\neval "dev=\\${{$(($#-1))}} dir=\\${{$#}}"\n'
                     '[ ! -d "$dev.tree" ] || cp -R "$dev.tree/." "$dir/"\n',
            "umount": f'echo "umount $*" >> {self.ops}\n',
            "switch_root": f'echo "switch_root $*" >> {self.ops}\n',
            "reboot": f'echo "reboot $*" >> {self.ops}\n',
            "sh": f'echo "a shell" >> {self.ops}\n',
            "sleep": "",
            "mkfs.ext4": f'echo "mkfs.ext4 $*" >> {self.ops}\n',
            "phone-abslot": 'case $1 in booted) echo "$ABSLOT" ;; --booted) printf "slot=%s\\ngood=%s\\ntries=0\\nbooted=%s\\n" "$2" "$2" "$2" ;; esac\n',
        }
        for name, body in stubs.items():
            path = os.path.join(self.bin, name)
            if body is not None:
                with open(path, "w") as f:
                    f.write("#!/bin/sh\n" + body)
            os.chmod(path, 0o755)
        self.a, self.b = pattern(MIB, "slot a"), pattern(MIB, "slot b")
        self.img = os.path.join(self.dir, "super.img")

    def super_image(self, root):
        a, b = os.path.join(self.dir, "a.img"), os.path.join(self.dir, "b.img")
        for path, data in ((a, self.a), (b, self.b)):
            with open(path, "wb") as f:
                f.write(data)
        lp.make(self.img, "super", 12 * MIB, [(f"{root}_a", 4 * MIB, a), (f"{root}_b", 4 * MIB, b)])

    def descriptor(self, path):
        with open(path, "w") as f:
            f.write(f"data_blocks=256\nhash_offset={MIB}\nsalt={'ab' * 32}\nroot_hash={'cd' * 32}\n")
        with open(path + ".sig", "wb") as f:
            f.write(b"signature")

    def run_init(self, conf, abslot="a", files=OTA):
        with open(os.path.join(self.etc, "partitions.conf"), "w") as f:
            f.write(conf)
        with open(os.path.join(self.dir, "proc", "cmdline"), "w") as f:
            f.write("console=ttyMSM0 phone.layout=ab root=/dev/dm-0 androidboot.serialno=1\n")
        with open(os.path.join(files, "slot-init")) as f:
            script = f.read()
        d = self.dir
        script = script.replace("PATH=/bin:/sbin:/usr/bin:/usr/sbin", f"PATH={self.bin}:$PATH")
        script = script.replace("/usr/lib/phone/", self.lib + "/").replace("/etc/phone/", self.etc + "/")
        script = script.replace("/proc/cmdline", f"{d}/proc/cmdline").replace("> /dev/kmsg", f">> {d}/kmsg")
        script = re.sub(r"(?<![\w/$])/(state|root)\b", lambda m: f"{d}/{m.group(1)}", script)
        script = script.replace('[ ! -b "$dev" ]', '[ ! -e "$dev" ]')
        path = os.path.join(d, "init")
        with open(path, "w") as f:
            f.write(script)
        env = {"PATH": os.environ["PATH"], "PHONE_SYSFS": self.disk.sys, "PHONE_DEV": self.disk.dev,
               "DM_LOG": self.ops, "ABSLOT": abslot, "PHONE_RUN": os.path.join(d, "run")}
        r = subprocess.run(["/bin/sh", path], capture_output=True, text=True, env=env, stdin=subprocess.DEVNULL)
        with open(self.ops) as f:
            ops = f.read().splitlines()
        log = ""
        if os.path.exists(os.path.join(d, "kmsg")):
            with open(os.path.join(d, "kmsg")) as f:
                log = f.read()
            os.remove(os.path.join(d, "kmsg"))
        return r, ops, log

    def test_the_bootloaders_slot(self):
        """slots = abl (a phone launched with Android 10 or later): the
        slot ABL started, b, from system_b in super."""
        self.super_image("system")
        self.descriptor(os.path.join(self.etc, "rootfs.verity"))
        self.disk.part("sde11", "boot_a")
        self.disk.part("sde12", "boot_b")
        sda5 = self.disk.part("sda5", "super", self.img)
        self.disk.part("sda6", "userdata", ext4())
        conf = sku.partitions_conf({"id": "super-phone", "partitions": {"slots": "abl", "part": [
            {"name": "boot", "ab": True, "role": "boot"}, {"name": "super", "role": "super", "size": 12 * MIB},
            {"name": "system", "ab": True, "role": "root", "super": True, "size": 4 * MIB},
            {"name": "userdata", "role": "data"}]}})
        r, ops, log = self.run_init(conf, abslot="b")
        dm1 = f"{self.disk.dev}/dm-1"
        self.assertIn(f"dmsetup create system_b: 0 8192 linear {sda5} 10240", ops)
        self.assertIn(f"veritysetup open --no-superblock --format=1 --hash=sha256 --data-block-size=4096 "
                      f"--hash-block-size=4096 --data-blocks=256 --hash-offset={MIB} --salt={'ab' * 32} "
                      f"{dm1} root_b {dm1} {'cd' * 32}", ops)
        self.assertIn(f"phone-initramfs: slot b ({dm1}, verified)", log)
        self.assertIn(f"mount -t ext4 -o rw {self.disk.dev}/sda6 {self.dir}/root/var/lib", ops)
        self.assertEqual(ops[-1], f"switch_root {self.dir}/root /sbin/init", log)
        self.assertNotIn("reboot -f", ops)
        # phone-abslot's lines, with their md5= line, and the copy the same
        # (slot-choose's state_save).
        lines = "slot=b\ngood=b\ntries=0\nbooted=b\n"
        for name in ("boot", "boot.bak"):
            with open(f"{self.dir}/root/var/lib/slots/{name}") as f:
                self.assertEqual(f.read(), lines + "md5=" + hashlib.md5(lines.encode()).hexdigest() + "\n")

    def test_the_state_partitions_slot(self):
        """slots = state, on the QEMU super disk (qemu-super.py, its slots
        smaller): the slot the state partition chooses, each from its
        logical partition."""
        qs = qemu_super()
        ab = os.path.join(self.dir, "ab.wic")
        spans = qs.gpt(ab, [("state", MIB), ("rootfs_a", 4 * MIB), ("rootfs_b", 4 * MIB), ("data", MIB)])
        with open(ab, "r+b") as f:
            for name in ("state", "data"):
                f.seek(spans[name][0])
                f.write(ext4())
        slot = os.path.join(self.dir, "slot.img")
        with open(slot, "wb") as f:
            f.write(self.a)
        disk = os.path.join(self.dir, "super.wic")
        with contextlib.redirect_stdout(io.StringIO()):
            qs.disk(disk, ab, slot)
        state = os.path.join(self.dir, "state-tree")
        os.makedirs(state)
        for s in "ab":
            self.descriptor(os.path.join(state, f"rootfs_{s}.verity"))
        devs = {}
        with open(disk, "rb") as f:
            for i, (name, (at, size)) in enumerate(qs.gpt_parts(disk).items(), 1):
                f.seek(at)
                devs[name] = self.disk.part(f"vda{i}", name, f.read(size), tree=state if name == "state" else None)
        conf = sku.partitions_conf(qs.board())
        for s, dm in (("a", "dm-0"), ("b", "dm-1")):
            with open(os.path.join(devs["state"] + ".tree", "boot"), "w") as f:
                f.write(f"slot={s}\ngood={s}\ntries=0\n")
            shutil.rmtree(self.disk.sys + "/class/block/dm-0", ignore_errors=True)
            shutil.rmtree(self.disk.sys + "/class/block/dm-1", ignore_errors=True)
            if os.path.exists(self.ops):
                os.remove(self.ops)
            r, ops, log = self.run_init(conf)
            self.assertIn(f"dmsetup create rootfs_a: 0 8192 linear {devs['super']} 2048", ops)
            self.assertIn(f"dmsetup create rootfs_b: 0 8192 linear {devs['super']} 10240", ops)
            self.assertIn(f"phone-initramfs: slot {s} ({self.disk.dev}/{dm}, verified)", log)
            self.assertIn(f"mount -t ext4 -o rw {devs['data']} {self.dir}/root/var/lib", ops)
            self.assertIn(f"mount -t ext4 {devs['state']} {self.dir}/root/var/lib/slots", ops)
            self.assertEqual(ops[-1], f"switch_root {self.dir}/root /sbin/init", log)
            with open(f"{self.disk.dev}/{dm}", "rb") as f:
                self.assertEqual(f.read(len(self.a)), self.a)

    def test_a_board_without_super_is_as_it_was(self):
        """The 6T's A/B layout: GPT root slots, no dmsetup."""
        self.descriptor(os.path.join(self.etc, "rootfs.verity"))
        self.disk.part("sde11", "boot_a")
        self.disk.part("sde12", "boot_b")
        sda3 = self.disk.part("sda3", "system_a", self.a)
        self.disk.part("sda4", "system_b", self.b)
        self.disk.part("sda17", "userdata", ext4())
        r, ops, log = self.run_init(sku.partitions_conf(sku.load("boards", "oneplus-fajita")))
        self.assertFalse([o for o in ops if o.startswith("dmsetup")])
        self.assertIn(f"phone-initramfs: slot a ({sda3}, verified)", log)
        self.assertEqual(ops[-1], f"switch_root {self.dir}/root /sbin/init", log)


def qemu_super():
    """qemu-super.py, its slots 4 MiB for the test's while it runs."""
    spec = importlib.util.spec_from_file_location("qemu_super", os.path.join(HERE, "qemu-super.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    mod.SLOT = 4 * MIB
    mod.SUPER = sku.SUPER_FIRST + 2 * mod.SLOT
    return mod


class QemuDisk(unittest.TestCase):
    """qemu-super.py's disk: the A/B disk's state and data around a super
    partition holding the slot image twice."""

    def test_the_disk(self):
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        qs = qemu_super()
        ab = os.path.join(d, "ab.wic")
        spans = qs.gpt(ab, [("state", 2 * MIB), ("rootfs_a", 4 * MIB), ("rootfs_b", 4 * MIB), ("data", 3 * MIB)])
        state, data, slot = pattern(2 * MIB, "state"), pattern(3 * MIB, "data"), pattern(3 * MIB, "slot")
        with open(ab, "r+b") as f:
            f.seek(spans["state"][0])
            f.write(state)
            f.seek(spans["data"][0])
            f.write(data)
        with open(os.path.join(d, "slot.img"), "wb") as f:
            f.write(slot)
        out = os.path.join(d, "super.rootfs.wic")
        printed = io.StringIO()
        with contextlib.redirect_stdout(printed):
            qs.main(["disk", out, ab, os.path.join(d, "slot.img")])
        self.assertEqual(printed.getvalue().splitlines(), [f"state: partition 1, byte {MIB}, {2 * MIB} bytes",
                                                 f"super: partition 2, byte {3 * MIB}, {9 * MIB} bytes",
                                                 f"data: partition 3, byte {12 * MIB}, {3 * MIB} bytes"])
        parts = qs.gpt_parts(out)
        self.assertEqual(list(parts), ["state", "super", "data"])
        with open(out, "rb") as f:
            f.seek(parts["state"][0])
            self.assertEqual(f.read(2 * MIB), state)
            f.seek(parts["data"][0])
            self.assertEqual(f.read(3 * MIB), data)
            f.seek(parts["super"][0])
            sup = f.read(parts["super"][1])
        with open(os.path.join(d, "super.img"), "wb") as f:
            f.write(sup)
        meta = lp.read(os.path.join(d, "super.img"))
        self.assertEqual([(p["name"], p["extents"][0]["target"]) for p in meta["partitions"]],
                         [("rootfs_a", 2048), ("rootfs_b", 10240)])
        self.assertEqual((sup[MIB:MIB + len(slot)], sup[5 * MIB:5 * MIB + len(slot)]), (slot, slot))
        # The table as another reader of GPT has it.
        if shutil.which("sfdisk"):
            r = subprocess.run(["sfdisk", "--dump", out], capture_output=True, text=True)
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertEqual(re.findall(r"start=\s*(\d+), size=\s*(\d+),.*name=\"(\w+)\"", r.stdout),
                             [("2048", "4096", "state"), ("6144", "18432", "super"), ("24576", "6144", "data")])
        # The real disk's board, the one tools/sku.py checks.
        r = subprocess.run([sys.executable, os.path.join(HERE, "qemu-super.py"), "board"], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertTrue(r.stdout.endswith("\nslots=state\nroot=rootfs\ndata=data\nstate=state\nsuper=super\n"
                                          "rescue_keys=volumedown power\n"), r.stdout)

    def test_the_ramdisk(self):
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        with open(os.path.join(d, "initramfs.cpio.gz"), "wb") as f:
            f.write(b"\x1f\x8b initramfs")
        out = os.path.join(d, "ramdisk")
        r = subprocess.run([sys.executable, os.path.join(HERE, "qemu-super.py"), "ramdisk", out, os.path.join(d, "initramfs.cpio.gz")],
                           capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        with open(out, "rb") as f:
            raw = f.read()
        self.assertTrue(raw.endswith(b"\x1f\x8b initramfs"))
        self.assertIn(b"etc/phone/partitions.conf\0", raw)
        self.assertIn(b"super=super\n", raw)


class Build(unittest.TestCase):
    """phone-super.bbclass's IMAGE_CMD, run as bitbake runs it, with the
    variables tools/sku.py writes for a super board."""

    def run_cmd(self, d, **var):
        with open(os.path.join(HERE, "meta-phone", "classes-recipe", "phone-super.bbclass")) as f:
            body = re.search(r"^IMAGE_CMD:super\(\) \{\n(.*?)^\}", f.read(), re.M | re.S).group(1)
        var = {"PHONE_ROOT_SLOTS": "system_a system_b", "PHONE_SUPER": "super", "PHONE_SUPER_SIZE": str(12 * MIB),
               "PHONE_SUPER_SLOT_SIZE": str(4 * MIB), "PHONE_SUPER_GROUP_SIZE": "", "IMGDEPLOYDIR": d,
               "IMAGE_NAME": "phone-image-x.rootfs", "PHONE_LPMAKE": LPMAKE, **var}
        script = re.sub(r"\$\{(\w+)\}", lambda m: var[m.group(1)], body)
        return subprocess.run(["sh", "-ec", 'bbfatal() { echo "$*" >&2; exit 1; }\n' + script], capture_output=True, text=True)

    def test_the_image(self):
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        slot = pattern(3 * MIB, "slot")
        with open(os.path.join(d, "phone-image-x.rootfs.ext4.verity"), "wb") as f:
            f.write(slot)
        r = self.run_cmd(d)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("partition system_b (kario_b, readonly): 8192 sectors at 10240", r.stdout)
        self.assertIn(f"group kario_b: maximum {5 * MIB} bytes", r.stdout)
        out = os.path.join(d, "phone-image-x.rootfs.super")
        self.assertEqual(os.path.getsize(out), 12 * MIB)
        with open(out, "rb") as f:
            f.seek(MIB)
            self.assertEqual(f.read(len(slot)), slot)
            f.seek(5 * MIB)
            self.assertEqual(f.read(len(slot)), slot)
        r = self.run_cmd(d, PHONE_SUPER_SIZE="")
        self.assertEqual(r.returncode, 1)
        self.assertIn("are the board's (tools/sku.py gen)", r.stderr)
        r = self.run_cmd(d, PHONE_SUPER_SIZE=str(8 * MIB))
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("do not fit", r.stderr)
        # A group size from the SKU's sku.conf (tools/sku.py's, where it
        # writes one): the class passes it; more than half is refused.
        r = self.run_cmd(d, PHONE_SUPER_GROUP_SIZE=str(4 * MIB))
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn(f"group kario_a: maximum {4 * MIB} bytes", r.stdout)
        r = self.run_cmd(d, PHONE_SUPER_GROUP_SIZE=str(6 * MIB))
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("at most half of the", r.stderr)
        # What the board's sku.conf sets is what the class reads.
        b = dict(sku.load("boards", "oneplus-fajita"), partitions={"layout": "ab", "slots": "abl", "part": [
            {"name": "boot", "ab": True, "role": "boot"}, {"name": "super", "role": "super", "size": 12 * MIB},
            {"name": "system", "ab": True, "role": "root", "super": True, "size": 4 * MIB},
            {"name": "userdata", "role": "data"}]})
        sku.check_partitions(b["id"], b)
        conf = sku.conf(dict(sku.resolve("oneplus-fajita-t9"), board=b))
        self.assertIn('IMAGE_CLASSES += "phone-super"', conf)
        got = dict(re.findall(r'^(PHONE_SUPER\w*|PHONE_ROOT_SLOTS) = "([^"]*)"$', conf, re.M))
        self.assertEqual(got, {"PHONE_ROOT_SLOTS": "system_a system_b", "PHONE_SUPER": "super",
                               "PHONE_SUPER_SIZE": str(12 * MIB), "PHONE_SUPER_SLOT_SIZE": str(4 * MIB),
                               "PHONE_SUPER_GROUP_SIZE": str(5 * MIB)})
        self.assertEqual(self.run_cmd(d, **got).returncode, 0)


class Loop(unittest.TestCase):
    """slot-super with the kernel's device mapper, on a loop device."""

    def test_on_a_loop_device(self):
        if os.geteuid() != 0 or not shutil.which("dmsetup") or not shutil.which("losetup"):
            self.skipTest("needs root, dmsetup and losetup")
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        # Names no other device mapper user on this machine has.
        root = "kariolp" + uuid.uuid4().hex[:8]
        a = os.path.join(d, "a.img")
        with open(a, "wb") as f:
            f.write(pattern(MIB, "loop a"))
        img = os.path.join(d, "super.img")
        lp.make(img, "super", 12 * MIB, [(f"{root}_a", 4 * MIB, a), (f"{root}_b", 4 * MIB, None)])
        loop = subprocess.run(["losetup", "--find", "--show", img], capture_output=True, text=True, check=True).stdout.strip()
        self.addCleanup(subprocess.run, ["losetup", "-d", loop])
        disk = Disk(d)
        os.rmdir(disk.dev)
        u = os.path.join(disk.sys, "class", "block", os.path.basename(loop))
        os.makedirs(u)
        with open(os.path.join(u, "uevent"), "w") as f:
            f.write(f"DEVNAME={os.path.basename(loop)}\nPARTNAME=super\n")
        for s in "ab":
            self.addCleanup(subprocess.run, ["dmsetup", "remove", f"{root}_{s}"], capture_output=True,
                            env=dict(os.environ, DM_DISABLE_UDEV="1"))
        r = subprocess.run(["sh", "-c", f'. "{OTA}/slot-abl"; . "{OTA}/slot-super"; log() {{ echo "log: $*"; }}; '
                            f'root_part={root} super_part=super; super_map'], capture_output=True, text=True,
                           env={"PATH": os.environ["PATH"], "PHONE_SYSFS": disk.sys})
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        meta = lp.read(img)
        for s in "ab":
            t = subprocess.run(["dmsetup", "table", f"{root}_{s}"], capture_output=True, text=True, check=True).stdout
            major_minor = os.stat(loop).st_rdev
            want = lp.table(meta, f"{root}_{s}", f"{os.major(major_minor)}:{os.minor(major_minor)}")
            self.assertEqual(t.splitlines(), want)
        with open(f"/dev/mapper/{root}_a", "rb") as f:
            self.assertEqual(f.read(MIB), pattern(MIB, "loop a"))


if __name__ == "__main__":
    unittest.main()
