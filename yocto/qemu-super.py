#!/usr/bin/env python3
"""The disk and the ramdisk of the super partition's test on QEMU
(qemu-super.sh): the emulator's A/B disk (phone-ab.wks.in) with its root
pair moved into a super partition (Android's dynamic partitions,
43-phone-partitions.md §7.2).

board: the disk's partitions, as a board file has them ([partitions]:
the state partition keeps the slot, rootfs_a and rootfs_b are logical
partitions of super), checked as tools/sku.py checks a board's; its
partitions.conf is printed.

disk: a GPT disk with 512-byte sectors, as the A/B disk has: the A/B
disk's state partition (both slots' verity descriptors, the boot state)
and data partition copied from it, and between them a super partition
phone-lpmake.py writes, the slot image in both rootfs_a and rootfs_b,
as the build writes one (phone-super.bbclass). Each partition's first
byte and size are printed.

ramdisk: the board's partitions.conf (which names super) in a small
uncompressed cpio archive, then phone-initramfs: the emulator's
initramfs has none (its slots are the A/B disk's).

    qemu-super.py board
    qemu-super.py disk <out> <A/B disk image> <slot image>
    qemu-super.py ramdisk <out> <phone-initramfs.cpio.gz>
"""
import importlib.util
import os
import shutil
import struct
import sys
import uuid
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(os.path.dirname(HERE), "tools"))
import sku  # noqa: E402

spec = importlib.util.spec_from_file_location("lpmake", os.path.join(HERE, "meta-phone", "files", "phone-lpmake.py"))
lp = importlib.util.module_from_spec(spec)
spec.loader.exec_module(lp)
spec = importlib.util.spec_from_file_location("qemu_userdata", os.path.join(HERE, "qemu-userdata.py"))
userdata = importlib.util.module_from_spec(spec)
spec.loader.exec_module(userdata)

SECTOR = 512
MIB = 1 << 20
ENTRIES = 128
ENTRY = 128
LINUX_DATA = uuid.UUID("0fc63daf-8483-4772-8e79-3d69d8477de4")
# A slot as large as the A/B disk's (phone-ab.wks.in), both with the
# metadata in front.
SLOT = 1024 * MIB
SUPER = sku.SUPER_FIRST + 2 * SLOT


def board():
    b = {"id": "qemu-super", "name": "QEMU super disk", "machine": "qemuarm64", "partitions": {
        "layout": "ab", "slots": "state", "part": [
            {"name": "state", "role": "state"},
            {"name": "super", "role": "super", "size": SUPER},
            {"name": "rootfs", "ab": True, "role": "root", "super": True, "size": SLOT},
            {"name": "data", "role": "data"}]}}
    sku.check_partitions(b["id"], b)
    return b


def gpt_parts(path):
    """The GPT partitions of a disk image with 512-byte sectors:
    {name: (first byte, bytes)}."""
    parts = {}
    with open(path, "rb") as d:
        d.seek(SECTOR)
        h = d.read(92)
        if h[:8] != b"EFI PART":
            raise SystemExit(f"{path}: no GPT with 512-byte sectors")
        start, count, size = struct.unpack_from("<QII", h, 72)
        d.seek(start * SECTOR)
        for _ in range(count):
            e = d.read(size)
            first, last = struct.unpack_from("<QQ", e, 32)
            name = e[56:128].decode("utf-16-le").rstrip("\0")
            if name:
                parts[name] = (first * SECTOR, (last - first + 1) * SECTOR)
    return parts


def copy(src, at, size, dst, to):
    """size bytes of src from at into dst at to, holes where they are zero."""
    src.seek(at)
    dst.seek(to)
    while size:
        chunk = src.read(min(size, 4 * MIB))
        if not chunk:
            break
        size -= len(chunk)
        if chunk.count(0) == len(chunk):
            dst.seek(len(chunk), os.SEEK_CUR)
        else:
            dst.write(chunk)


def gpt(out, sizes):
    """A disk image of the partitions (name, bytes), in that order, each
    from a MiB boundary, all zero: {name: (first byte, bytes)}."""
    ents = bytearray(ENTRIES * ENTRY)
    elbas = ENTRIES * ENTRY // SECTOR
    lba = MIB // SECTOR
    spans = {}
    for i, (name, size) in enumerate(sizes):
        e = memoryview(ents)[i * ENTRY:(i + 1) * ENTRY]
        e[0:16] = LINUX_DATA.bytes_le
        e[16:32] = uuid.uuid4().bytes_le
        count = (size + MIB - 1) // MIB * MIB // SECTOR
        struct.pack_into("<QQQ", e, 32, lba, lba + count - 1, 0)
        nm = name.encode("utf-16-le")
        e[56:56 + len(nm)] = nm
        spans[name] = (lba * SECTOR, count * SECTOR)
        lba += count
    total = lba + elbas + 1
    crc = zlib.crc32(ents) & 0xffffffff
    guid = uuid.uuid4().bytes_le

    def header(me, alt, at):
        h = bytearray(92)
        struct.pack_into("<8sII", h, 0, b"EFI PART", 0x00010000, 92)
        struct.pack_into("<QQQQ", h, 24, me, alt, MIB // SECTOR, lba - 1)
        h[56:72] = guid
        struct.pack_into("<QIII", h, 72, at, ENTRIES, ENTRY, crc)
        struct.pack_into("<I", h, 16, zlib.crc32(h) & 0xffffffff)
        return bytes(h)

    mbr = bytearray(SECTOR)
    mbr[446:462] = struct.pack("<BBBBBBBBII", 0, 0, 2, 0, 0xee, 0xff, 0xff, 0xff, 1, min(total - 1, 0xffffffff))
    mbr[510:512] = b"\x55\xaa"
    with open(out, "wb") as f:
        f.truncate(total * SECTOR)
        f.write(mbr)
        f.seek(SECTOR)
        f.write(header(1, total - 1, 2))
        f.seek(2 * SECTOR)
        f.write(ents)
        f.seek((total - 1 - elbas) * SECTOR)
        f.write(ents)
        f.write(header(total - 1, 1, total - 1 - elbas))
    return spans


def disk(out, ab_disk, slot):
    have = gpt_parts(ab_disk)
    plan = sku.plan(board())
    root = [n for n, r, _, _ in plan if r == "root"]
    sup = next(n for n, r, _, _ in plan if r == "super")
    sizes = []
    for name, role, _, _ in plan:
        if role == "super":
            sizes.append((name, SUPER))
        elif role == "root":
            continue
        elif name in have:
            sizes.append((name, have[name][1]))
        else:
            raise SystemExit(f"{ab_disk}: no partition {name}")
    spans = gpt(out, sizes)
    tmp = out + ".super"
    lp.make(tmp, sup, SUPER, [(name, SLOT, slot) for name in root])
    with open(out, "r+b") as f, open(ab_disk, "rb") as ab, open(tmp, "rb") as s:
        for name, (to, size) in spans.items():
            if name == sup:
                copy(s, 0, SUPER, f, to)
            else:
                copy(ab, have[name][0], have[name][1], f, to)
    os.remove(tmp)
    for i, (name, (to, size)) in enumerate(spans.items()):
        print(f"{name}: partition {i + 1}, byte {to}, {size} bytes")


def ramdisk(out, initramfs):
    conf = sku.partitions_conf(board()).encode()
    head = userdata.cpio([("etc", 0o40755, b""), ("etc/phone", 0o40755, b""),
                          ("etc/phone/partitions.conf", 0o100644, conf)])
    with open(out, "wb") as f, open(initramfs, "rb") as i:
        f.write(head)
        shutil.copyfileobj(i, f)
    sys.stdout.write(conf.decode())


def main(argv):
    if argv == ["board"]:
        sys.stdout.write(sku.partitions_conf(board()))
    elif len(argv) == 4 and argv[0] == "disk":
        disk(argv[1], argv[2], argv[3])
    elif len(argv) == 3 and argv[0] == "ramdisk":
        ramdisk(argv[1], argv[2])
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    main(sys.argv[1:])
