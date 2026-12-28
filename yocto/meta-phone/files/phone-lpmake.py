#!/usr/bin/env python3
"""Android's logical partition metadata (dynamic partitions: the super
partition, AOSP's liblp in system/core/fs_mgr/liblp), written and read as
liblp lays it out, for a board whose partition table has a super partition
(43-phone-partitions.md §7.2). Written from the format's description
(liblp's metadata_format.h, Apache-2.0); no AOSP code.

    phone-lpmake.py make OUT --super-name NAME --size BYTES [--group-size BYTES] --partition NAME:BYTES[:IMAGE] ...
    phone-lpmake.py dump [--slot a|b] SUPER
    phone-lpmake.py table [--slot a|b] SUPER NAME DEVICE

make: a whole super image of BYTES, as lpmake makes one for an A/B phone
(metadata format 10.0, the version Android 10 reads; two metadata slots;
1 MiB alignment; 4 KiB logical blocks): 4 KiB left zero, the geometry and
its backup, each metadata slot and then each one's backup, all the same,
then the partitions. Each partition is one extent of BYTES (a multiple of
1 MiB), read-only, in the order given, in the group of its slot
(kario_a, kario_b; one without a slot suffix in the group "default"),
with IMAGE written at its start. The file is sparse where nothing is
written. A slot's group may grow to --group-size, by default and at most
half of the space after the metadata (whole MiB): a slot's partition can
grow into super's free space, never into the other slot's half.

dump: the metadata as liblp reads it: the geometry, then each partition,
its group and extents, after every check liblp makes (checksums, versions,
table bounds); slot a's copy (--slot b: slot b's), the backup when the
primary does not check out.

table: the device-mapper table of the partition NAME over DEVICE (the
super partition's block device), as Android's first-stage init maps it
from the slot's copy: one line per extent, in 512-byte sectors.
"""
import argparse
import hashlib
import os
import re
import struct
import sys

SECTOR = 512
RESERVED = 4096
GEOMETRY_SIZE = 4096
GEOMETRY_MAGIC = 0x616C4467
HEADER_MAGIC = 0x414C5030
MAJOR, MINOR = 10, 0
MINOR_MAX = 2
# Format 10.0's header; 10.2 adds flags and pads it to 256 bytes.
HEADER_V1_0 = 128
HEADER_V1_2 = 256
ATTR_READONLY = 1 << 0
# Attributes each minor version knows (READONLY, SLOT_SUFFIXED; then
# UPDATED, DISABLED).
ATTR_MASK = {0: 0x3, 1: 0xF, 2: 0xF}
TARGET_LINEAR, TARGET_ZERO = 0, 1
METADATA_MAX = 65536
SLOTS = 2
BLOCK = 4096
ALIGN = 1 << 20
DEFAULT_GROUP = "default"
NAME = re.compile(r"[A-Za-z0-9_]{1,36}")

GEOMETRY = struct.Struct("<II32sIII")
HEADER = struct.Struct("<IHHI32sI32s12I")
PARTITION = struct.Struct("<36sIIII")
EXTENT = struct.Struct("<QIQI")
GROUP = struct.Struct("<36sIQ")
DEVICE = struct.Struct("<QIIQ36sI")


class Bad(Exception):
    pass


def sha256(*parts):
    h = hashlib.sha256()
    for p in parts:
        h.update(p)
    return h.digest()


def name_of(raw):
    return raw.rstrip(b"\0").decode("ascii", "replace")


def total_metadata(max_size, slots):
    """The bytes before the first a partition may take: the reserved 4 KiB,
    the geometry and each metadata slot, all twice."""
    return RESERVED + (GEOMETRY_SIZE + max_size * slots) * 2


def metadata_offsets(max_size, slots):
    """Where each copy of the metadata is: each slot's primary, then each
    slot's backup."""
    start = RESERVED + GEOMETRY_SIZE * 2
    primary = [start + max_size * i for i in range(slots)]
    return primary + [start + max_size * slots + max_size * i for i in range(slots)]


def align(n, to):
    return (n + to - 1) // to * to


def geometry_blob(max_size=METADATA_MAX, slots=SLOTS, block=BLOCK):
    g = GEOMETRY.pack(GEOMETRY_MAGIC, GEOMETRY.size, bytes(32), max_size, slots, block)
    g = GEOMETRY.pack(GEOMETRY_MAGIC, GEOMETRY.size, sha256(g), max_size, slots, block)
    return g.ljust(GEOMETRY_SIZE, b"\0")


def metadata_blob(partitions, extents, groups, devices):
    """The serialized metadata (format 10.0): the header, then the tables
    of partitions, extents, groups and block devices, back to back."""
    tables = [b"".join(PARTITION.pack(*p) for p in partitions), b"".join(EXTENT.pack(*e) for e in extents),
              b"".join(GROUP.pack(*g) for g in groups), b"".join(DEVICE.pack(*d) for d in devices)]
    sizes = (PARTITION.size, EXTENT.size, GROUP.size, DEVICE.size)
    counts = (len(partitions), len(extents), len(groups), len(devices))
    descs, at = [], 0
    for t, n, size in zip(tables, counts, sizes):
        descs += [at, n, size]
        at += len(t)
    body = b"".join(tables)

    def header(checksum):
        return HEADER.pack(HEADER_MAGIC, MAJOR, MINOR, HEADER_V1_0, checksum, len(body), sha256(body), *descs)

    return header(sha256(header(bytes(32)))) + body


def first_sector_bytes():
    """Where the partitions may start: after the metadata, aligned."""
    return align(total_metadata(METADATA_MAX, SLOTS), ALIGN)


def group_cap(size):
    """The most a slot's group may hold in a super partition of size
    bytes: half of what the metadata leaves, in whole MiB."""
    return max(size - first_sector_bytes(), 0) // 2 // ALIGN * ALIGN


def layout(super_name, size, parts, group_size=None):
    """The metadata's tables for a super partition of size bytes holding
    parts, (name, bytes) each, one extent apiece from the first aligned
    sector on, each slot's group with a maximum of group_size (by default
    group_cap): (partitions, extents, groups, devices, where), where giving
    each partition's byte offset in the super partition."""
    if not NAME.fullmatch(super_name):
        raise Bad(f"{super_name!r} is not a partition name")
    first = first_sector_bytes()
    if size % BLOCK or size < first + BLOCK:
        raise Bad(f"the super partition is {size} bytes: a multiple of {BLOCK}, at least {first + BLOCK}")
    cap = group_cap(size)
    if group_size is None:
        group_size = cap
    elif group_size <= 0 or group_size % ALIGN or group_size > cap:
        raise Bad(f"a group of {group_size} bytes: a positive multiple of 1 MiB, at most half of the {size - first} "
                  f"bytes after the metadata ({cap})")
    groups = [(DEFAULT_GROUP, 0)]
    gidx, partitions, extents, where, at, seen = {DEFAULT_GROUP: 0}, [], [], {}, first, set()
    held = {}
    for name, nbytes in parts:
        if not NAME.fullmatch(name) or name in seen:
            raise Bad(f"{name!r} is not a partition name, or given twice")
        seen.add(name)
        if nbytes <= 0 or nbytes % ALIGN:
            raise Bad(f"{name}: {nbytes} bytes is not a positive multiple of 1 MiB")
        group = "kario" + name[-2:] if name[-2:] in ("_a", "_b") else DEFAULT_GROUP
        if group not in gidx:
            gidx[group] = len(groups)
            groups.append((group, group_size if group != DEFAULT_GROUP else 0))
        if group != DEFAULT_GROUP:
            held[group] = held.get(group, 0) + nbytes
            if held[group] > group_size:
                raise Bad(f"{name}: {nbytes} bytes do not fit its group {group}'s maximum of {group_size}")
        g = gidx[group]
        if at + nbytes > size:
            raise Bad(f"{name}: {nbytes} bytes at {at} do not fit the super partition's {size}")
        partitions.append((name.encode(), ATTR_READONLY, len(extents), 1, g))
        extents.append((nbytes // SECTOR, TARGET_LINEAR, at // SECTOR, 0))
        where[name] = at
        at += nbytes
    devices = [(first // SECTOR, ALIGN, 0, size, super_name.encode(), 0)]
    groups = [(n.encode(), 0, m) for n, m in groups]
    return partitions, extents, groups, devices, where


def make(out, super_name, size, parts, group_size=None):
    """The super image: parts are (name, bytes, image or None)."""
    partitions, extents, groups, devices, where = layout(super_name, size, [(n, b) for n, b, _ in parts], group_size)
    blob = metadata_blob(partitions, extents, groups, devices)
    if len(blob) > METADATA_MAX:
        raise Bad(f"the metadata is {len(blob)} bytes, more than a slot's {METADATA_MAX}")
    for name, nbytes, image in parts:
        if image and os.path.getsize(image) > nbytes:
            raise Bad(f"{name}: {image} is {os.path.getsize(image)} bytes, the partition {nbytes}")
    geometry = geometry_blob()
    with open(out, "wb") as f:
        f.truncate(size)
        f.seek(RESERVED)
        f.write(geometry + geometry)
        for at in metadata_offsets(METADATA_MAX, SLOTS):
            f.seek(at)
            f.write(blob)
        for name, _, image in parts:
            if not image:
                continue
            f.seek(where[name])
            with open(image, "rb") as src:
                while chunk := src.read(1 << 20):
                    if chunk.count(0) == len(chunk):
                        f.seek(len(chunk), os.SEEK_CUR)
                    else:
                        f.write(chunk)
    return where


def parse_geometry(raw):
    """The geometry block, checked as liblp checks it."""
    magic, struct_size, checksum, max_size, slots, block = GEOMETRY.unpack_from(raw)
    if magic != GEOMETRY_MAGIC:
        raise Bad("no geometry magic")
    if struct_size > GEOMETRY.size:
        raise Bad(f"geometry of {struct_size} bytes has fields this reader does not know")
    if sha256(raw[:8], bytes(32), raw[40:struct_size]) != checksum:
        raise Bad("the geometry's checksum does not match")
    if struct_size != GEOMETRY.size:
        raise Bad(f"geometry of {struct_size} bytes")
    if slots == 0 or max_size % SECTOR or block % SECTOR:
        raise Bad("the geometry's slot count, metadata size or block size is not usable")
    return {"metadata_max_size": max_size, "metadata_slot_count": slots, "logical_block_size": block}


def parse_metadata(raw, geometry):
    """One copy of the metadata, checked as liblp checks it."""
    if len(raw) < HEADER_V1_0:
        raise Bad("metadata cut short")
    f = HEADER.unpack_from(raw)
    magic, major, minor, header_size, checksum, tables_size, tables_checksum = f[:7]
    descs = [f[7 + 3 * i:10 + 3 * i] for i in range(4)]
    if magic != HEADER_MAGIC:
        raise Bad("no metadata header magic")
    if major != MAJOR or minor > MINOR_MAX:
        raise Bad(f"metadata version {major}.{minor}")
    if header_size != (HEADER_V1_2 if minor >= 2 else HEADER_V1_0):
        raise Bad(f"a header of {header_size} bytes for version {major}.{minor}")
    if sha256(raw[:12], bytes(32), raw[44:header_size]) != checksum:
        raise Bad("the metadata header's checksum does not match")
    for off, n, size in descs:
        if off > tables_size or tables_size - off < n * size:
            raise Bad("a table is out of bounds")
    for (_, _, size), want in zip(descs[:3], (PARTITION.size, EXTENT.size, GROUP.size)):
        if size != want:
            raise Bad("a table's entry size")
    if tables_size > geometry["metadata_max_size"]:
        raise Bad("the tables are larger than a metadata slot")
    body = raw[header_size:header_size + tables_size]
    if len(body) != tables_size or sha256(body) != tables_checksum:
        raise Bad("the metadata tables' checksum does not match")

    def entries(desc, st):
        off, n, size = desc
        return [st.unpack_from(body, off + i * size) for i in range(n)]

    partitions, extents = entries(descs[0], PARTITION), entries(descs[1], EXTENT)
    groups, devices = entries(descs[2], GROUP), entries(descs[3], DEVICE)
    for name, attrs, first, n, group in partitions:
        if attrs & ~ATTR_MASK[minor] or first + n > len(extents) or group >= len(groups):
            raise Bad(f"partition {name_of(name)}: attributes, extents or group out of range")
    for nsec, kind, data, source in extents:
        if kind == TARGET_LINEAR and source >= len(devices):
            raise Bad("an extent on no block device")
    if not devices:
        raise Bad("no super block device")
    if total_metadata(geometry["metadata_max_size"], geometry["metadata_slot_count"]) > devices[0][0] * SECTOR:
        raise Bad("the metadata overlaps the partitions")
    return {
        "version": (major, minor),
        "partitions": [{"name": name_of(p[0]), "attributes": p[1], "group": name_of(groups[p[4]][0]),
                        "extents": [{"sectors": e[0], "type": e[1], "target": e[2], "device": e[3]}
                                    for e in extents[p[2]:p[2] + p[3]]]} for p in partitions],
        "groups": [{"name": name_of(g[0]), "flags": g[1], "maximum_size": g[2]} for g in groups],
        "devices": [{"first_logical_sector": d[0], "alignment": d[1], "alignment_offset": d[2], "size": d[3],
                     "name": name_of(d[4]), "flags": d[5]} for d in devices],
    }


def read(path, slot=0):
    """The metadata of the super image or device at path, as liblp reads
    a slot's: the primary geometry or else its backup, then the slot's
    primary metadata or else its backup."""
    with open(path, "rb") as f:
        errors = []
        for at in (RESERVED, RESERVED + GEOMETRY_SIZE):
            f.seek(at)
            try:
                geometry = parse_geometry(f.read(GEOMETRY_SIZE))
                break
            except Bad as e:
                errors.append(f"geometry at {at}: {e}")
        else:
            raise Bad("; ".join(errors))
        offsets = metadata_offsets(geometry["metadata_max_size"], geometry["metadata_slot_count"])
        n = geometry["metadata_slot_count"]
        for at in (offsets[slot], offsets[n + slot]):
            f.seek(at)
            try:
                return dict(parse_metadata(f.read(geometry["metadata_max_size"]), geometry), geometry=geometry)
            except Bad as e:
                errors.append(f"metadata at {at}: {e}")
        raise Bad("; ".join(errors))


def table(meta, name, device):
    """The device-mapper table of the partition name over device."""
    for p in meta["partitions"]:
        if p["name"] == name:
            lines, at = [], 0
            for e in p["extents"]:
                if e["type"] == TARGET_LINEAR:
                    if e["device"] != 0:
                        raise Bad(f"{name}: an extent on a block device other than super")
                    lines.append(f"{at} {e['sectors']} linear {device} {e['target']}")
                elif e["type"] == TARGET_ZERO:
                    lines.append(f"{at} {e['sectors']} zero")
                else:
                    raise Bad(f"{name}: an extent of target type {e['type']}")
                at += e["sectors"]
            return lines
    raise Bad(f"no partition {name}")


def size_arg(s):
    """Bytes, or with a K, M or G suffix (powers of 1024)."""
    m = re.fullmatch(r"([0-9]+)([KMG]?)", s)
    if not m:
        raise argparse.ArgumentTypeError(f"{s!r} is not a size")
    return int(m.group(1)) << {"": 0, "K": 10, "M": 20, "G": 30}[m.group(2)]


def part_arg(s):
    name, _, rest = s.partition(":")
    nbytes, _, image = rest.partition(":")
    return name, size_arg(nbytes), image or None


def main(argv):
    ap = argparse.ArgumentParser(prog="phone-lpmake.py", description=__doc__.split("\n\n")[0])
    sub = ap.add_subparsers(dest="cmd", required=True)
    m = sub.add_parser("make")
    m.add_argument("out")
    m.add_argument("--super-name", default="super")
    m.add_argument("--size", type=size_arg, required=True)
    m.add_argument("--group-size", type=size_arg)
    m.add_argument("--partition", type=part_arg, action="append", required=True)
    d = sub.add_parser("dump")
    d.add_argument("--slot", choices="ab", default="a")
    d.add_argument("super")
    t = sub.add_parser("table")
    t.add_argument("--slot", choices="ab", default="a")
    t.add_argument("super")
    t.add_argument("name")
    t.add_argument("device")
    a = ap.parse_args(argv)
    try:
        if a.cmd == "make":
            for name, at in make(a.out, a.super_name, a.size, a.partition, a.group_size).items():
                print(f"{name}: at {at} bytes")
        elif a.cmd == "dump":
            meta = read(a.super, "ab".index(a.slot))
            g = meta["geometry"]
            print(f"metadata version {meta['version'][0]}.{meta['version'][1]}, {g['metadata_slot_count']} slots of "
                  f"{g['metadata_max_size']} bytes, logical block {g['logical_block_size']}")
            for dev in meta["devices"]:
                print(f"block device {dev['name']}: {dev['size']} bytes, first logical sector {dev['first_logical_sector']}")
            for gr in meta["groups"]:
                print(f"group {gr['name']}: maximum {gr['maximum_size']} bytes")
            for p in meta["partitions"]:
                ext = ", ".join(f"{e['sectors']} sectors at {e['target']}" for e in p["extents"])
                print(f"partition {p['name']} ({p['group']}{', readonly' if p['attributes'] & ATTR_READONLY else ''}): {ext}")
        else:
            print("\n".join(table(read(a.super, "ab".index(a.slot)), a.name, a.device)))
    except (Bad, OSError) as e:
        print(f"phone-lpmake: {e}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
