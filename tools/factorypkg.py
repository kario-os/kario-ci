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
written once, by Kario's row. Each is then ptool's rawprogram<LUN>.xml
(the name kario-oemsign vip and the line take the vendor's rows by), and
the package also gets what ptool wrote beside it that the line runs for
that LUN: patch<LUN>.xml and the GPT files its PrimaryGPT and BackupGPT
rows name (gpt_main<LUN>.bin, gpt_backup<LUN>.bin). Never ptool's other
rawprogram files (_BLANK_GPT, _WIPE_PARTITIONS, unsparse): vip runs every
rawprogram*.xml of the package. The GPT must hold the partition.xml's
partitions of its LUN, each of its size, each starting where the rows
put it; the backup the primary's partition array; the patch file must
patch that LUN in the rows' sectors, the disk or those GPT files.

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
named for the partition Kario only erases. With --vendor-rows also: a
rawprogram file of no LUN's or of several, of another name than ptool's
for its LUN, or one of ptool's other files; two for one LUN; a missing
GPT row, GPT file or patch file; a GPT file of another size than its row
writes, or whose partitions, sizes or starts are not the partition.xml's
and the rows'; a patch file for another LUN, sector size or file.
"""
import argparse
import hashlib
import os
import re
import shutil
import struct
import sys
import xml.etree.ElementTree as ET
import zlib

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
# ptool's name for a LUN's rows, the rows of the LUN's GPT in them, and its
# rawprogram files for other uses (a blank GPT, wiping partitions, unsparse
# rows), which vip would run too.
RAWPROGRAM = re.compile(r"rawprogram(\d+)\.xml")
GPT_ROWS = ("PrimaryGPT", "BackupGPT")
NOT_FLASHED = re.compile(r"rawprogram\d*_(BLANK_GPT|WIPE_PARTITIONS)\.xml|rawprogram_unsparse\d*\.xml")
# UEFI's GPT header up to its partition array's CRC, and a partition entry.
GPT_SIGNATURE = b"EFI PART"
GPT_HEADER = struct.Struct("<8s4sII4xQQQQ16sQIII")
GPT_ENTRY = struct.Struct("<16s16sQQQ72s")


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


def ptool_files(raw_paths, table_path, files):
    """What ptool wrote beside the rawprogram files that the package carries
    with the vendor's rows: {name: path} of each one's patch<LUN>.xml and
    GPT files, or Bad with every problem (files: the package's already)."""
    table = sku.partition_xml(table_path)
    out, luns, bad = {}, {}, []
    for path in raw_paths:
        name, shown = os.path.basename(path), sku.shown(path)
        try:
            rows = [dict(e.attrib) for e in ET.parse(path).getroot().iter("program")]
        except (OSError, ET.ParseError) as e:
            bad.append(f"{shown}: {e}")
            continue
        if NOT_FLASHED.fullmatch(name):
            bad.append(f"{shown}: ptool's rows for a blank GPT, a wipe or unsparse images, not the line's: "
                       "vip runs every rawprogram*.xml of the package")
            continue
        found = sorted({r.get("physical_partition_number", "") for r in rows})
        if len(found) != 1 or not found[0].isdigit():
            bad.append(f"{shown}: " + (f"rows on LUNs {', '.join(found)}: ptool writes each LUN's into a file of its own"
                                       if found else "no rows"))
            continue
        lun, m = int(found[0]), RAWPROGRAM.fullmatch(name)
        if not m or int(m[1]) != lun:
            bad.append(f"{shown}: LUN {lun}'s rows, which ptool names rawprogram{lun}.xml, the name vip and the line take")
            continue
        if lun in luns:
            bad.append(f"{shown}: LUN {lun}'s rows are in {sku.shown(luns[lun])} too")
            continue
        luns[lun] = path
        theirs, more = lun_files(path, rows, lun, table)
        bad += more
        for n, src in theirs.items():
            if n in files or out.get(n, src) != src:
                bad.append(f"{n} would be both {sku.shown(files.get(n) or out[n])} and {sku.shown(src)}")
            else:
                out[n] = src
    if bad:
        raise sku.Bad("no factory package:\n  " + "\n  ".join(bad))
    return out


def lun_files(path, rows, lun, table):
    """ptool's patch<lun>.xml and the GPT files the rows of a rawprogram
    file name, beside it: ({name: path}, problems)."""
    d, raw, shown = os.path.dirname(path), os.path.basename(path), sku.shown(path)
    out, gpt, named, bad = {}, {}, set(), []
    for label in GPT_ROWS:
        found = [r for r in rows if r.get("label") == label]
        if len(found) != 1:
            bad.append(f"{shown}: {len(found)} {label} rows, ptool writes one" if found else
                       f"{shown}: no {label} row, with which ptool writes the LUN's GPT")
            continue
        row = found[0]
        name, count, sector = row.get("filename", ""), whole(row, "num_partition_sectors"), whole(row, "SECTOR_SIZE_IN_BYTES")
        src = os.path.join(d, name)
        named.add(name)
        if name in ("", ".", "..", SUMS) or os.path.basename(name) != name:
            bad.append(f"{shown}: its {label} row names the file {name!r}, not a plain name of its own")
        elif not count or not sector:
            bad.append(f"{shown}: its {label} row has no whole num_partition_sectors and SECTOR_SIZE_IN_BYTES")
        elif not os.path.isfile(src):
            bad.append(f"{shown}: its {label} row writes {name}, which is not beside it")
        elif os.path.getsize(src) != count * sector:
            bad.append(f"{sku.shown(src)}: {os.path.getsize(src)} bytes, its {label} row in {shown} writes {count * sector}")
        else:
            gpt[label] = (name, src, sector)
            out[name] = src
    if len(gpt) == 2:
        labels = {label: size for label, found in table.items() for at, size in found if at == lun}
        bad += gpt_problems(raw, rows, lun, labels, gpt["PrimaryGPT"], gpt["BackupGPT"])
    patch = os.path.join(d, f"patch{lun}.xml")
    if not os.path.isfile(patch):
        return out, bad + [f"{shown}: no patch{lun}.xml beside it, ptool's for LUN {lun}: the line runs it to fit "
                           "the GPT to the disk"]
    out[os.path.basename(patch)] = patch
    try:
        root = ET.parse(patch).getroot()
    except (OSError, ET.ParseError) as e:
        return out, bad + [f"{sku.shown(patch)}: {e}"]
    if root.tag != "patches":
        return out, bad + [f"{sku.shown(patch)}: <{root.tag}>, ptool's patch file is a <patches>"]
    sector, why = next((g[2] for g in gpt.values()), None), []
    for p in root.iter("patch"):
        if whole(p.attrib, "physical_partition_number") != lun:
            w = f"patches LUN {p.get('physical_partition_number')}, it is LUN {lun}'s"
        elif sector and whole(p.attrib, "SECTOR_SIZE_IN_BYTES") != sector:
            w = f"{p.get('SECTOR_SIZE_IN_BYTES')}-byte sectors, the GPT's are {sector}-byte"
        elif p.get("filename") != "DISK" and p.get("filename") not in named:
            w = f"patches {p.get('filename')!r}, neither the disk nor a GPT file of {raw}"
        else:
            continue
        if w not in why:
            why.append(w)
    return out, bad + [f"{sku.shown(patch)}: {w}" for w in why]


def gpt_problems(raw, rows, lun, labels, main, backup):
    """What is wrong with a LUN's GPT files (main, backup: (name, path,
    sector size)) for the partition.xml's partitions on the LUN (labels:
    {label: bytes or None}) and the rows of its rawprogram file raw."""
    (mname, mpath, sector), (bname, bpath, bsector) = main, backup
    if bsector != sector:
        return [f"{raw}: {bname} in {bsector}-byte sectors, {mname} in {sector}-byte"]
    with open(mpath, "rb") as f:
        data = f.read()
    with open(bpath, "rb") as f:
        back = f.read()
    head = gpt_header(data, sector)
    if head is None:
        return [f"{sku.shown(mpath)}: no GPT header in its second sector"]
    lba, entries, crc = head
    array = data[lba * sector:lba * sector + entries * GPT_ENTRY.size]
    if len(array) != entries * GPT_ENTRY.size or zlib.crc32(array) != crc:
        return [f"{sku.shown(mpath)}: its partition array is not the one its header gives"]
    tail = gpt_header(back, len(back) - sector)
    if tail is None or tail[1:] != (entries, crc) or back[:len(array)] != array:
        return [f"{sku.shown(bpath)}: not the backup of {mname} (its partition array, a header in the last sector)"]
    parts, bad = gpt_parts(array), []
    for label in sorted(set(parts) | set(labels)):
        if label not in labels:
            bad.append(f"{mname}: {label} is in it, not on LUN {lun} in the partition.xml (another table's GPT?)")
        elif label not in parts:
            bad.append(f"{mname}: no {label}, which the partition.xml has on LUN {lun}")
        elif len(parts[label]) > 1:
            bad.append(f"{mname}: {label} {len(parts[label])} times")
        elif labels[label] and (parts[label][0][1] + 1 - parts[label][0][0]) * sector != labels[label]:
            bad.append(f"{label}: {(parts[label][0][1] + 1 - parts[label][0][0]) * sector} bytes in {mname}, "
                       f"{labels[label]} in the partition.xml")
    for row in rows:
        label = row.get("label", "")
        if label in GPT_ROWS or len(parts.get(label, [])) > 1:
            continue
        if label not in parts:
            if label not in labels:
                bad.append(f"{label}: a row of {raw}, no partition of {mname}")
            continue
        (first, last), = parts[label]
        start, count = whole(row, "start_sector"), whole(row, "num_partition_sectors")
        if start != first or count not in (0, last + 1 - first):
            bad.append(f"{label}: {row.get('num_partition_sectors')} sectors from {row.get('start_sector')} in {raw}, "
                       f"{last + 1 - first} from {first} in {mname}")
    return bad


def gpt_header(data, at):
    """(The partition array's LBA, its entries, its CRC) of the GPT header
    at byte at, or None where there is none (signature, size, CRC)."""
    if len(data) < at + GPT_HEADER.size:
        return None
    sig, _, size, crc, _, _, _, _, _, lba, entries, entry, array_crc = GPT_HEADER.unpack_from(data, at)
    head = bytearray(data[at:at + size])
    if sig != GPT_SIGNATURE or size < GPT_HEADER.size or len(head) != size or entry != GPT_ENTRY.size:
        return None
    head[16:20] = bytes(4)
    return (lba, entries, array_crc) if zlib.crc32(head) == crc else None


def gpt_parts(array):
    """{name: [(first LBA, last LBA), ...]} of a GPT partition array's
    entries in use."""
    parts = {}
    for at in range(0, len(array), GPT_ENTRY.size):
        kind, _, first, last, _, name = GPT_ENTRY.unpack_from(array, at)
        if kind != bytes(16):
            parts.setdefault(name.decode("utf-16-le", "replace").split("\0")[0], []).append((first, last))
    return parts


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
                    help="also carry the rawprogram files, Kario's partitions' files emptied, for the line to run instead, "
                         "with ptool's patch and GPT files beside them")
    ap.add_argument("out")
    a = ap.parse_args(argv)
    try:
        files, rows = plan(sku.load("boards", a.board), a.partition_xml, a.rawprogram, a.deploy, a.image)
        theirs = ptool_files(a.rawprogram, a.partition_xml, files) if a.vendor_rows else {}
        vendor = vendor_rows(a.rawprogram, {**files, **theirs}, rows) if a.vendor_rows else {}
        write({**files, **theirs}, rows, a.out, vendor)
    except sku.Bad as e:
        print(f"factorypkg: {e}", file=sys.stderr)
        return 1
    for lun, tag, attrs, name in rows:
        print(f"{name:<18} LUN {lun} sector {attrs['start_sector']:>9} {tag:<7} {attrs['filename']}")
    for name in sorted(vendor):
        print(f"{name:<18} the vendor's rows, without a file for Kario's partitions")
    for name in sorted(theirs):
        print(f"{name:<18} ptool's, run with the vendor's rows")
    print(f"factorypkg: {a.out}: {len(files)} images, {len(rows)} rows, " +
          (f"{len(vendor)} of the vendor's rawprogram files, " if vendor else "") +
          (f"{len(theirs)} of ptool's GPT and patch files, " if theirs else "") + SUMS)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
