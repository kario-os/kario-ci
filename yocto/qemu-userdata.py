#!/usr/bin/env python3
"""The disks and the ramdisks of the OnePlus 6T's layouts' test on QEMU
(qemu-userdata.sh).

disk: a GPT disk with 4096-byte sectors, as the OnePlus 6T's UFS has, with
the phone's partition names around the image's root file system, which
fills "userdata" up to <extra> MiB short of its end (systemd grows it, as
on the phone). system_a and system_b hold no file system: a root= naming
one of them, as the 6T's bootloader appends one naming its Android system
partition by PARTUUID, finds nothing to start; each partition's PARTUUID
is printed.

abdisk: the same disk for the A/B layout (43-phone-partitions.md §3.3):
system_a holds the image's root slot (its file system and hash tree,
phone-verity), system_b and userdata nothing.

ramdisk: what the 6T's boot image carries (phone-bootimg): a small
uncompressed cpio archive naming the layout, then phone-initramfs; the
board's partitions.conf, which the 6T's initramfs has from
phone-sku-partitions, goes into the small archive. With a verity
descriptor, the A/B boot image's (phone-abboot): the descriptor and its
signature (<descriptor>.sig) in the small archive in place of the layout.

flip: the byte at <offset> of <file> inverted, as a write over an
unreliable cable may leave a slot.

conf: the image's qemuboot.conf for the disk, which runqemu attaches as a
SCSI disk (as the 6T's UFS is) with 4096-byte sectors; its paths made
absolute, as it is kept beside the disk.

fwparts: fakes of the partitions the 6T keeps its coprocessors' firmware
in (FIRMWARE, qemu-fwparts.sh), both slots', <dir>/<name>.img: each
file says whose it is ("modem_b image/modem.mdt"); the modem's and
bluetooth's vfat with upper-case short names, as OxygenOS writes them,
the vendor's ext4 (mke2fs -d).

fwdisk: the userdata layout's disk with those partitions after userdata.

fwramdisk: the ramdisk with the board's firmware.conf too, as an image
built without the coprocessors' firmware has it (phone-sku).

same: whether each of those partitions on the disk still holds its
image, byte for byte.

    qemu-userdata.py disk <out> <rootfs.ext4> <extra MiB>
    qemu-userdata.py abdisk <out> <rootfs.ext4.verity>
    qemu-userdata.py ramdisk <out> <phone-initramfs.cpio.gz> [<verity descriptor>]
    qemu-userdata.py flip <file> <offset>
    qemu-userdata.py conf <out> <qemuboot.conf>
    qemu-userdata.py fwparts <dir> <mke2fs>
    qemu-userdata.py fwdisk <out> <rootfs.ext4> <extra MiB> <dir>
    qemu-userdata.py fwramdisk <out> <phone-initramfs.cpio.gz>
    qemu-userdata.py same <disk> <dir>
"""
import configparser
import os
import shutil
import struct
import subprocess
import sys
import tempfile
import uuid
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(os.path.dirname(HERE), "tools"))
import sku  # noqa: E402

SECTOR = 4096
MIB = 1 << 20
ENTRIES = 128
ENTRY = 128
LINUX_DATA = uuid.UUID("0fc63daf-8483-4772-8e79-3d69d8477de4")
# The 6T's names (sku/boards/oneplus-fajita.toml), in MiB.
PARTS = [("boot_a", 4), ("boot_b", 4), ("system_a", 16), ("system_b", 16), ("userdata", 64)]
# Where the 6T's coprocessors' firmware is ([partitions] firmware): the
# file system and the files of each, a few of OxygenOS's names (split
# images, a directory, the amplifier's in vendor's etc/firmware/ as report
# 019 found it, ones the board does not read).
FIRMWARE = {
    "modem": ("vfat", ["IMAGE/MODEM.MDT", "IMAGE/MODEM.B00", "IMAGE/MODEM.B01", "IMAGE/MBA.MBN", "IMAGE/ADSP.MDT",
                       "IMAGE/ADSP.B00", "IMAGE/CDSP.MDT", "IMAGE/CDSP.B00", "IMAGE/WLANMDSP.MBN",
                       "IMAGE/MODEM_PR/MCFG.TXT", "VERINFO/VER_INFO.TXT"]),
    "bluetooth": ("vfat", ["IMAGE/CRBTFW21.TLV", "IMAGE/CRNV21.BIN"]),
    "vendor": ("ext4", ["firmware/a630_zap.mdt", "firmware/a630_zap.b00", "firmware/a630_zap.b01",
                        "firmware/ipa_fws.mdt", "firmware/ipa_fws.b00", "firmware/venus.mdt", "firmware/venus.b00",
                        "etc/firmware/tfa98xx.cnt", "etc/firmware/other.bin", "lib/modules.txt"]),
}
FIRMWARE_MIB = 20


def gpt(out, parts):
    """The disk of parts, (name, MiB, file it holds or None) in order; a
    file's partition is the file rounded up to a MiB and the MiB given."""
    elbas = ENTRIES * ENTRY // SECTOR
    first = MIB // SECTOR
    ents = bytearray(ENTRIES * ENTRY)
    lba = first
    spans, guids = {}, {}
    for i, (name, mib, src) in enumerate(parts):
        size = (os.path.getsize(src) + MIB - 1) // MIB * MIB if src else 0
        count = (size + mib * MIB) // SECTOR
        e = memoryview(ents)[i * ENTRY:(i + 1) * ENTRY]
        e[0:16] = LINUX_DATA.bytes_le
        guids[name] = uuid.uuid4()
        e[16:32] = guids[name].bytes_le
        struct.pack_into("<QQQ", e, 32, lba, lba + count - 1, 0)
        nm = name.encode("utf-16-le")
        e[56:56 + len(nm)] = nm
        spans[name] = lba
        lba += count
    total = lba + elbas + 1
    crc = zlib.crc32(ents) & 0xffffffff
    guid = uuid.uuid4().bytes_le

    def header(me, alt, at):
        h = bytearray(92)
        struct.pack_into("<8sII", h, 0, b"EFI PART", 0x00010000, 92)
        struct.pack_into("<QQQQ", h, 24, me, alt, first, lba - 1)
        h[56:72] = guid
        struct.pack_into("<QIII", h, 72, at, ENTRIES, ENTRY, crc)
        struct.pack_into("<I", h, 16, zlib.crc32(h) & 0xffffffff)
        return bytes(h)

    mbr = bytearray(512)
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
        f.seek((total - 1) * SECTOR)
        f.write(header(total - 1, 1, total - 1 - elbas))
        for name, _, src in parts:
            if src:
                f.seek(spans[name] * SECTOR)
                with open(src, "rb") as r:
                    shutil.copyfileobj(r, f, 16 * MIB)
    for i, (name, _, _) in enumerate(parts):
        print(f"{name}: partition {i + 1}, sector {spans[name]}, partuuid {guids[name]}")


def disk(out, rootfs, extra_mib):
    gpt(out, [(n, extra_mib, rootfs) if n == "userdata" else (n, mib, None) for n, mib in PARTS])


def abdisk(out, slot):
    gpt(out, [(n, 0, slot) if n == "system_a" else (n, mib, None) for n, mib in PARTS])


def cpio(files):
    """A newc cpio archive of (name, mode, data), padded to 512 bytes as
    GNU cpio pads it."""
    out = bytearray()
    for ino, (name, mode, data) in enumerate(files + [("TRAILER!!!", 0, b"")], 1):
        nm = name.encode() + b"\0"
        out += b"070701" + b"".join(b"%08X" % v for v in (ino if mode else 0, mode, 0, 0, 2 if mode & 0o40000 else 1,
                                                          0, len(data), 0, 0, 0, 0, len(nm), 0))
        out += nm + b"\0" * (-(110 + len(nm)) % 4)
        out += data + b"\0" * (-len(data) % 4)
    return bytes(out) + b"\0" * (-len(out) % 512)


def ramdisk(out, initramfs, desc=None, firmware=False):
    board = sku.load("boards", "oneplus-fajita")
    conf = sku.partitions_conf(board).encode()
    files = [("etc", 0o40755, b""), ("etc/phone", 0o40755, b"")]
    if not desc:
        files.append(("etc/phone/layout", 0o100644, b"layout=userdata\n"))
    files.append(("etc/phone/partitions.conf", 0o100644, conf))
    if firmware:
        files.append(("etc/phone/firmware.conf", 0o100644, sku.firmware_conf(board).encode()))
    for name, src in (("rootfs.verity", desc), ("rootfs.verity.sig", f"{desc}.sig")) if desc else ():
        with open(src, "rb") as f:
            files.append(("etc/phone/" + name, 0o100644, f.read()))
    with open(out, "wb") as f, open(initramfs, "rb") as i:
        f.write(cpio(files))
        shutil.copyfileobj(i, f)
    sys.stdout.write(conf.decode())


def flip(path, offset):
    with open(path, "r+b") as f:
        f.seek(offset)
        old = f.read(1)[0]
        f.seek(offset)
        f.write(bytes([old ^ 0xff]))
    print(f"byte {offset}: {old:#04x} -> {old ^ 0xff:#04x}")


def conf(out, src):
    cf = configparser.ConfigParser(interpolation=None)
    cf.read(src)
    base = os.path.dirname(os.path.abspath(src))
    for k, v in cf.items("config_bsp"):
        if v == "." or v.startswith("../"):
            cf.set("config_bsp", k, os.path.normpath(os.path.join(base, v)))
    cf.set("config_bsp", "qb_rootfs_opt", "-drive id=disk0,file=@ROOTFS@,if=none,format=raw -device virtio-scsi-pci,id=scsi0 "
           "-device scsi-hd,drive=disk0,logical_block_size=%d,physical_block_size=%d" % (SECTOR, SECTOR))
    with open(out, "w") as f:
        cf.write(f)


def fat16(out, files, mib):
    """A FAT16 file system of mib MiB holding files, {path: bytes}, their
    names upper-case 8.3 ones without long names. Its sectors are 4096
    bytes, a UFS's logical block, below which Linux mounts no FAT there."""
    sectors, roots = mib * MIB // SECTOR, 512
    rootsecs, fatsecs = roots * 32 // SECTOR, 1
    while (sectors - 1 - 2 * fatsecs - rootsecs + 2) * 2 > fatsecs * SECTOR:
        fatsecs += 1
    clusters = sectors - 1 - 2 * fatsecs - rootsecs
    if not 4085 <= clusters < 65525:
        raise SystemExit(f"{out}: {clusters} clusters is no FAT16")
    date = (2020 - 1980) << 9 | 1 << 5 | 1

    def short(n):
        base, _, ext = n.partition(".")
        if n != n.upper() or not 1 <= len(base) <= 8 or len(ext) > 3 or "." in ext:
            raise SystemExit(f"{out}: {n!r} is no upper-case 8.3 name")
        return base.ljust(8).encode() + ext.ljust(3).encode()

    def entry(name, attr, cluster, size):
        return struct.pack("<11sBBBHHHHHHHI", name, attr, 0, 0, 0, date, date, 0, 0, date, cluster, size)

    tree = {"": []}
    for path in sorted(files):
        names = path.split("/")
        for i in range(1, len(names)):
            d, sub = "/".join(names[:i - 1]), "/".join(names[:i])
            if sub not in tree:
                tree[sub] = []
                tree[d].append((names[i - 1], sub))
        tree["/".join(names[:-1])].append((names[-1], path))
    fat, at, free = [0xfff8, 0xffff] + [0] * clusters, {"": 0}, [2]

    def alloc(count):
        start = free[0]
        free[0] += count
        if free[0] > clusters + 2:
            raise SystemExit(f"{out}: full")
        for c in range(start, start + count):
            fat[c] = c + 1 if c + 1 < start + count else 0xffff
        return start
    for d in sorted(tree):
        if d:
            at[d] = alloc(1)
    for path, data in sorted(files.items()):
        at[path] = alloc((len(data) + SECTOR - 1) // SECTOR) if data else 0

    def listing(d):
        ents = b""
        if d:
            ents += entry(b".".ljust(11), 0x10, at[d], 0) + entry(b"..".ljust(11), 0x10, at[d.rpartition("/")[0]], 0)
        for name, path in tree[d]:
            ents += entry(short(name), 0x10, at[path], 0) if path in tree else \
                entry(short(name), 0x20, at[path], len(files[path]))
        if len(ents) > (rootsecs if not d else 1) * SECTOR:
            raise SystemExit(f"{out}: {d or 'the root'} holds too many")
        return ents

    first = 1 + 2 * fatsecs + rootsecs
    with open(out, "wb") as f:
        f.truncate(sectors * SECTOR)
        boot = bytearray(512)
        boot[0:11] = b"\xeb\x3c\x90MSWIN4.1"
        struct.pack_into("<HBHBHHBHHHII", boot, 11, SECTOR, 1, 1, 2, roots, sectors, 0xf8, fatsecs, 32, 64, 0, 0)
        struct.pack_into("<BBBI11s8s", boot, 36, 0x80, 0, 0x29, 0x6b617269, b"NO NAME    ", b"FAT16   ")
        boot[510:512] = b"\x55\xaa"
        f.write(boot)
        for i in range(2):
            f.seek((1 + i * fatsecs) * SECTOR)
            f.write(struct.pack(f"<{len(fat)}H", *fat))
        f.seek((1 + 2 * fatsecs) * SECTOR)
        f.write(listing(""))
        for path, cluster in at.items():
            if cluster:
                f.seek((first + cluster - 2) * SECTOR)
                f.write(listing(path) if path in tree else files[path])


def fwparts(d, mke2fs):
    for part, (kind, paths) in FIRMWARE.items():
        for slot in "ab":
            name, out = f"{part}_{slot}", os.path.join(d, f"{part}_{slot}.img")
            files = {p: f"{name} {p.lower()}\n".encode() for p in paths}
            if kind == "vfat":
                fat16(out, files, FIRMWARE_MIB)
            else:
                with tempfile.TemporaryDirectory(dir=d) as tree:
                    for p, data in files.items():
                        os.makedirs(os.path.dirname(os.path.join(tree, p)), exist_ok=True)
                        with open(os.path.join(tree, p), "wb") as f:
                            f.write(data)
                    subprocess.run([mke2fs, "-q", "-F", "-t", "ext4", "-b", str(SECTOR), "-L", name, "-d", tree,
                                    out, f"{FIRMWARE_MIB}M"], check=True)
            print(f"{name}: {kind}, {len(paths)} files")


def fwnames():
    return [f"{part}_{slot}" for part in FIRMWARE for slot in "ab"]


def fwdisk(out, rootfs, extra_mib, d):
    gpt(out, [(n, extra_mib, rootfs) if n == "userdata" else (n, mib, None) for n, mib in PARTS] +
        [(n, 0, os.path.join(d, n + ".img")) for n in fwnames()])


def same(disk, d):
    with open(disk, "rb") as f:
        f.seek(2 * SECTOR)
        ents = f.read(ENTRIES * ENTRY)
        starts = {}
        for i in range(ENTRIES):
            e = ents[i * ENTRY:(i + 1) * ENTRY]
            name = e[56:].decode("utf-16-le").rstrip("\0")
            if name:
                starts[name] = struct.unpack_from("<Q", e, 32)[0]
        changed = []
        for name in fwnames():
            with open(os.path.join(d, name + ".img"), "rb") as i:
                img = i.read()
            f.seek(starts[name] * SECTOR)
            ok = f.read(len(img)) == img
            print(f"{name}: {'as it was' if ok else 'changed'}")
            changed += [] if ok else [name]
    if changed:
        sys.exit(1)


def main(argv):
    if len(argv) == 4 and argv[0] == "disk":
        disk(argv[1], argv[2], int(argv[3]))
    elif len(argv) == 3 and argv[0] == "abdisk":
        abdisk(argv[1], argv[2])
    elif len(argv) in (3, 4) and argv[0] == "ramdisk":
        ramdisk(*argv[1:])
    elif len(argv) == 3 and argv[0] == "flip":
        flip(argv[1], int(argv[2]))
    elif len(argv) == 3 and argv[0] == "conf":
        conf(argv[1], argv[2])
    elif len(argv) == 3 and argv[0] == "fwparts":
        fwparts(argv[1], argv[2])
    elif len(argv) == 5 and argv[0] == "fwdisk":
        fwdisk(argv[1], argv[2], int(argv[3]), argv[4])
    elif len(argv) == 3 and argv[0] == "fwramdisk":
        ramdisk(argv[1], argv[2], firmware=True)
    elif len(argv) == 3 and argv[0] == "same":
        same(argv[1], argv[2])
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    main(sys.argv[1:])
