#!/usr/bin/env python3
"""The factory package of a board whose partition table Kario lays out
(43-phone-partitions.md §8.5): what the production line's EDL flash tool
writes of Kario's, taken from a build's deploy directory.

    factorypkg.py --board BOARD --partition-xml FILE --rawprogram FILE [--rawprogram FILE ...]
                  --deploy DIR [--image NAME] [--vendor-rows] OUT

OUT (a new directory) gets the boot image, vbmeta, vbmeta_system and the
sparse super that the board's A/B layout writes (tools/sku.py plan), one
kario-rawprogram<LUN>.xml per LUN with Kario's rows (a <program> for each
partition it writes, an <erase> for the state partition), and SHA256SUMS
of every file in it. With --vendor-rows it also gets each rawprogram file
given, under its own name, with the file of every row for one of Kario's
partitions emptied and every other byte as ptool wrote it: the line runs
these instead of the vendor's own, so each of Kario's partitions is
written once, by Kario's row.

Where each partition starts is never worked out here: the rows are the
ones the vendor's ptool.py wrote for the same partition.xml (its
rawprogram<LUN>.xml), with Kario's file names filled in. ptool places a
partition by rules of its own (write-protect boundaries, a default one
when the file names none, performance alignment), and a start of ours
that differed from the GPT it made would write over a neighbour. Each row
is checked against the partition.xml (its LUN and size) and the board file
(sku.py check --partition-xml) first. Refused, with every problem at once
and nothing written: a partition on the NEVER list, an image bigger than
its partition, a row ptool gave no size (the partition that grows to the
end of the LUN), a missing image, row or label, two images under one name,
a file name that a row for one of Kario's partitions shares with a row of
the vendor's (the line would find one file under it for both), a file
named for the partition Kario only erases.
"""
import argparse
import hashlib
import os
import re
import shutil
import struct
import sys
import xml.etree.ElementTree as ET

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import sku  # noqa: E402

# The build's file for each image the A/B layout writes (sku.plan), after
# <image>-<machine>.rootfs. in the deploy directory, and its name in the
# package when ptool's row names none.
IMAGES = {
    "abboot": ("abboot", "boot.img"),
    "vbmeta": ("vbmeta", "vbmeta.img"),
    "vbmeta_system": ("vbmeta_system", "vbmeta_system.img"),
    "super": ("super.sparse", "super.img"),
}
# The images that go in Android's sparse format (phone-sparse.bbclass).
SPARSE_IMAGES = ("super",)
SPARSE_MAGIC = 0xED26FF3A
SPARSE_HEADER = struct.Struct("<IHHHHIIII")
SUMS = "SHA256SUMS"
# ptool's attributes of an <erase> row, in its order (ptool.py -e).
ERASE_KEYS = ("start_sector", "physical_partition_number", "num_partition_sectors", "filename", "SECTOR_SIZE_IN_BYTES")
# A rawprogram file's comments and <program> tags as bytes, for changing one
# attribute's value and nothing else.
PROGRAM_TAG = re.compile(rb"<!--.*?-->|<program((?:\s+[^\s=/>]+\s*=\s*(?:\"[^\"]*\"|'[^']*'))*)\s*/?>", re.S)
ATTRIBUTE = re.compile(rb"\s+([^\s=/>]+)\s*=\s*(\"[^\"]*\"|'[^']*')")


def rawprogram(paths):
    """ptool's rows: {label: [(file, attributes), ...]} of every <program>
    in the files (the GPT's own rows are in every LUN's file)."""
    rows = {}
    for path in paths:
        try:
            root = ET.parse(path).getroot()
        except (OSError, ET.ParseError) as e:
            raise sku.Bad(f"{sku.shown(path)}: {e}")
        if root.tag != "data":
            raise sku.Bad(f"{sku.shown(path)}: <{root.tag}>, ptool's rawprogram is a <data>")
        for e in root.iter("program"):
            rows.setdefault(e.get("label", ""), []).append((path, dict(e.attrib)))
    return rows


def sparse_size(path):
    """The bytes an Android sparse image writes, or None when the file is
    not one (version 1.0, its header as phone-img2simg.py writes it)."""
    with open(path, "rb") as f:
        head = f.read(SPARSE_HEADER.size)
    if len(head) < SPARSE_HEADER.size:
        return None
    magic, major, _, file_hdr, chunk_hdr, blk, blocks, _, _ = SPARSE_HEADER.unpack(head)
    if magic != SPARSE_MAGIC or major != 1 or file_hdr != SPARSE_HEADER.size or chunk_hdr != 12 or not blk or blk % 4:
        return None
    return blk * blocks


def whole(row, key):
    v = row.get(key, "")
    return int(v) if v.isdigit() else None


def plan(board, table_path, raw_paths, deploy, image="phone-image"):
    """What the package holds: ({package name: build file}, [(LUN, tag,
    attributes, partition), ...]), or Bad with every problem."""
    ident = board["id"]
    sku.check_boot(ident, board)
    sku.check_partitions(ident, board)
    p = board.get("partitions")
    if not p or "ab" not in sku.layouts(p):
        raise sku.Bad(f"board {ident}: a factory package is for the A/B layout, which its [partitions] do not allow")
    files, named, out, bad, sector = {}, {}, [], [], None
    try:
        sku.check_partition_xml(ident, board, table_path)
    except sku.Bad as e:
        bad.append(str(e))
    table = sku.partition_xml(table_path)
    rows = rawprogram(raw_paths)
    prefix = os.path.join(deploy, f"{image}-{board['machine']}.rootfs")
    planned = [q for q in sku.plan(board, "ab") if q[2] in ("write", "erase")]
    ours = {q[0] for q in planned}
    for name, role, action, kind in planned:
        if sku.never(name):
            bad.append(f"{name}: on the NEVER list: a factory package writes or erases none of them")
            continue
        if action == "write" and kind not in IMAGES:
            bad.append(f"{name}: the {role}'s image ({kind}) is not one a factory package carries")
            continue
        found = rows.get(name, [])
        if len(found) != 1:
            bad.append(f"{name}: " + (f"{len(found)} rows in the rawprogram files" if found else "no row in the rawprogram files"))
            continue
        path, row = found[0]
        lun, start, count, size = (whole(row, k) for k in
                                   ("physical_partition_number", "start_sector", "num_partition_sectors", "SECTOR_SIZE_IN_BYTES"))
        if None in (lun, start, count, size):
            bad.append(f"{name}: {sku.shown(path)}'s row has no whole physical_partition_number, start_sector, "
                       "num_partition_sectors and SECTOR_SIZE_IN_BYTES")
            continue
        if len(table.get(name, [])) != 1:
            continue
        (tlun, tbytes), = table[name]
        if lun != tlun:
            bad.append(f"{name}: on LUN {lun} in {sku.shown(path)}, LUN {tlun} in the partition.xml")
        if not count:
            bad.append(f"{name}: {sku.shown(path)} gives it no size (the partition that grows to the end of its LUN)")
            continue
        if tbytes and count * size != tbytes:
            bad.append(f"{name}: {count * size} bytes in {sku.shown(path)}, {tbytes} in the partition.xml")
        if sector is None:
            sector = size
        elif size != sector:
            bad.append(f"{name}: {size}-byte sectors in {sku.shown(path)}, {sector}-byte in the other rows")
        if action == "erase":
            if row.get("filename"):
                bad.append(f"{name}: {sku.shown(path)} names the file {row['filename']!r} for it, "
                           "but Kario only erases it")
                continue
            out.append((lun, "erase", {k: ("" if k == "filename" else row[k]) for k in ERASE_KEYS}, name))
            continue
        suffix, default = IMAGES[kind]
        src = f"{prefix}.{suffix}"
        if not os.path.isfile(src):
            bad.append(f"{name}: no {sku.shown(src)}")
            continue
        sparse = kind in SPARSE_IMAGES
        writes = sparse_size(src) if sparse else os.path.getsize(src)
        if writes is None:
            bad.append(f"{name}: {sku.shown(src)} is not an Android sparse image")
            continue
        if writes > count * size:
            bad.append(f"{name}: {sku.shown(src)} writes {writes} bytes, the partition has {count * size}")
        pkg = row.get("filename") or default
        if os.path.basename(pkg) != pkg or pkg in (SUMS, "") or pkg.startswith("kario-rawprogram"):
            bad.append(f"{name}: {sku.shown(path)} names the file {pkg!r}, not a plain name of its own")
            continue
        if files.setdefault(pkg, src) != src:
            bad.append(f"{name}: {pkg} would be both {sku.shown(files[pkg])} and {sku.shown(src)}")
            continue
        named.setdefault(pkg, []).append((name, path))
        out.append((lun, "program", dict(row, filename=pkg, sparse="true" if sparse else "false"), name))
    for pkg, kario in named.items():
        theirs = sorted({label for label, found in rows.items() if label not in ours
                         for _, row in found if row.get("filename") == pkg})
        if theirs:
            bad += [f"{name}: {sku.shown(path)} names {pkg!r} for it, and for the vendor's {', '.join(theirs)} too: "
                    "the line would find one file under that name for both" for name, path in kario]
    if bad:
        raise sku.Bad(f"board {ident}: no factory package:\n  " + "\n  ".join(bad))
    return files, out


def vendor_rows(raw_paths, files, rows):
    """The rawprogram files as the package carries them with --vendor-rows:
    {name: bytes}, each byte as in the file but the value of `filename` in
    every <program> for one of Kario's partitions, which is emptied."""
    ours = {r[3] for r in rows}
    out, bad = {}, []
    for path in raw_paths:
        name = os.path.basename(path)
        if name in out or name in files or name == SUMS or name.startswith("kario-rawprogram"):
            bad.append(f"{sku.shown(path)}: the package has a file {name} already")
            continue
        with open(path, "rb") as f:
            text = f.read()
        tags = [m for m in PROGRAM_TAG.finditer(text) if not m.group().startswith(b"<!--")]
        labels = [e.get("label", "") for e in ET.fromstring(text).iter("program")]
        if len(tags) != len(labels):
            bad.append(f"{sku.shown(path)}: {len(labels)} <program> rows, {len(tags)} found in its text")
            continue
        parts, at = [], 0
        for m, label in zip(tags, labels):
            if label not in ours:
                continue
            for a in ATTRIBUTE.finditer(m.group(1)):
                if a.group(1) == b"filename":
                    parts += [text[at:m.start(1) + a.start(2)], a.group(2)[:1] * 2]
                    at = m.start(1) + a.end(2)
        out[name] = b"".join(parts + [text[at:]])
    if bad:
        raise sku.Bad("no factory package:\n  " + "\n  ".join(bad))
    return out


def sha256(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()


def write(files, rows, out, vendor=None):
    """The package in out, which must not exist; it appears only whole."""
    if os.path.lexists(out):
        raise sku.Bad(f"{out} exists: every package goes into a new directory")
    part = out + ".part"
    shutil.rmtree(part, ignore_errors=True)
    os.makedirs(part)
    try:
        for pkg, src in sorted(files.items()):
            shutil.copyfile(src, os.path.join(part, pkg))
        for name, text in sorted((vendor or {}).items()):
            with open(os.path.join(part, name), "wb") as f:
                f.write(text)
        for lun in sorted({r[0] for r in rows}):
            lines = ['<?xml version="1.0" ?>', "<data>",
                     "  <!--Kario's rows (tools/factorypkg.py): ptool's for the same partition.xml, Kario's files filled in-->"]
            lines += ["  " + ET.tostring(ET.Element(tag, attrs), encoding="unicode") for n, tag, attrs, _ in rows if n == lun]
            with open(os.path.join(part, f"kario-rawprogram{lun}.xml"), "w") as f:
                f.write("\n".join(lines + ["</data>", ""]))
        names = sorted(os.listdir(part))
        with open(os.path.join(part, SUMS), "w") as f:
            f.writelines(f"{sha256(os.path.join(part, n))}  {n}\n" for n in names)
        os.rename(part, out)
    except BaseException:
        shutil.rmtree(part, ignore_errors=True)
        raise


def main(argv):
    ap = argparse.ArgumentParser(prog="factorypkg.py", description=__doc__.split("\n\n")[0])
    ap.add_argument("--board", required=True)
    ap.add_argument("--partition-xml", required=True)
    ap.add_argument("--rawprogram", action="append", required=True)
    ap.add_argument("--deploy", required=True)
    ap.add_argument("--image", default="phone-image")
    ap.add_argument("--vendor-rows", action="store_true",
                    help="also carry the rawprogram files, Kario's partitions' files emptied, for the line to run instead")
    ap.add_argument("out")
    a = ap.parse_args(argv)
    try:
        files, rows = plan(sku.load("boards", a.board), a.partition_xml, a.rawprogram, a.deploy, a.image)
        vendor = vendor_rows(a.rawprogram, files, rows) if a.vendor_rows else {}
        write(files, rows, a.out, vendor)
    except sku.Bad as e:
        print(f"factorypkg: {e}", file=sys.stderr)
        return 1
    for lun, tag, attrs, name in rows:
        print(f"{name:<18} LUN {lun} sector {attrs['start_sector']:>9} {tag:<7} {attrs['filename']}")
    for name in sorted(vendor):
        print(f"{name:<18} the vendor's rows, without a file for Kario's partitions")
    print(f"factorypkg: {a.out}: {len(files)} images, {len(rows)} rows, " +
          (f"{len(vendor)} of the vendor's rawprogram files, " if vendor else "") + SUMS)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
