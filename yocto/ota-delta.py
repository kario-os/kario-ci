#!/usr/bin/env python3
"""What an update across versions has to move (25-system-update.md §3).

    ota-delta.py files <rootfs dir> > files.tsv
        path, size and SHA-256 of every regular file (symlinks: their target)
    ota-delta.py report <base slot image> <new slot image> <base files.tsv> <new rootfs dir>
        the 4 KiB blocks of the new slot image found in neither slot of a
        phone running the base (both slots hold the base image there): no
        block-level delta can send less; and the files that changed, the
        biggest first
    ota-delta.py ranges <ota-www.py log> <url path> <bundle> [<payload>]
        how much of a bundle a streamed install requested, how much of it
        twice, and in which part of the bundle (RAUC's verity format: the
        squashfs image, its hash tree, the signature; the image's tail that
        dm-verity reads ahead with the tree, which phone-verity-pad.py pads
        away); with the payload, where it sits in the squashfs image (stored
        as it is, being compressed already); the totals in bytes on a line
        of their own
    ota-delta.py cut <payload>
        the MiB of the slot an install of the payload has written once most
        of its data lies before the applier's last checkpoint (one per 32
        MiB written), for the power cut lane: the install after the cut
        resumes past that data and downloads less
    ota-delta.py outage <bundle>
        where in the bundle the network goes in the lost network lane, by
        the payload's run of blocks in its squashfs image, which the applier
        reads from the bundle's device a squashfs block at first, then twice
        as much each time (ota/delta/squashfs): "checkpoint <byte>", a byte
        of a later read (60 % into the run, or the second read's first),
        so that the applier has operations written whole to resume after;
        "header <byte>", within the one read of a run no longer than a
        block, before its manifest, past what can-apply reads; "none" for a
        payload in a fragment block, read with the hook's small files
    ota-delta.py canapply <bundle>
        where the network goes in the can-apply step: "<byte> <n>", the
        first byte of the payload's run of blocks, where the hook's
        can-apply reads its header from (one device block, decompressing
        as far as the format number), and which of can-apply's reads to
        reach that byte is the header's: the second where the run starts
        in the image's first device block, whose superblock can-apply
        reads first; "none" for a payload in a fragment block

RAUC's adaptive install looks blocks up by hash, wherever they sit in the
local slots, so a file that only moved costs nothing; a changed file costs
the blocks it changed, which for a rebuilt binary is usually all of them.
"""
import hashlib
import importlib.util
import json
import lzma
import os
import struct
import sys
import zlib

BLOCK = 4096
PAD = os.path.join(os.path.dirname(os.path.abspath(__file__)), "meta-phone", "dynamic-layers", "rauc",
                   "recipes-phone", "phone-bundle", "files", "phone-verity-pad.py")


def read_ahead(image):
    """The bytes at the end of a squashfs image of image bytes that
    dm-verity reads ahead with the bundle's hash tree."""
    spec = importlib.util.spec_from_file_location("phone_verity_pad", PAD)
    pad = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(pad)
    return pad.reach(-(-image // BLOCK)) * BLOCK


def walk(root):
    out = {}
    for dirpath, dirs, files in os.walk(root):
        dirs.sort()
        for name in sorted(files):
            p = os.path.join(dirpath, name)
            rel = "/" + os.path.relpath(p, root)
            if os.path.islink(p):
                out[rel] = (0, "link:" + os.readlink(p))
            elif os.path.isfile(p):
                h = hashlib.sha256()
                with open(p, "rb") as f:
                    for chunk in iter(lambda: f.read(1 << 20), b""):
                        h.update(chunk)
                out[rel] = (os.path.getsize(p), h.hexdigest())
    return out


def blocks(path):
    with open(path, "rb") as f:
        while True:
            b = f.read(BLOCK)
            if not b:
                return
            yield hashlib.sha256(b.ljust(BLOCK, b"\0")).digest()


def mb(n):
    return f"{n / (1 << 20):.1f} MB"


def report(base_img, new_img, base_tsv, new_root):
    have = set(blocks(base_img))
    total = missing = 0
    seen = set()
    for h in blocks(new_img):
        total += 1
        if h not in have and h not in seen:
            missing += 1
            seen.add(h)
    print(f"PHONE-OTA-DELTA: slot image {mb(total * BLOCK)}, {missing} of {total} blocks not on the phone: {mb(missing * BLOCK)}")
    base = {}
    with open(base_tsv) as f:
        for line in f:
            path, size, digest = line.rstrip("\n").split("\t")
            base[path] = (int(size), digest)
    new = walk(new_root)
    changed = [(size, path) for path, (size, digest) in new.items() if base.get(path, (0, ""))[1] != digest]
    removed = [p for p in base if p not in new]
    changed.sort(reverse=True)
    print(f"PHONE-OTA-DELTA: files changed or added {len(changed)} ({mb(sum(s for s, _ in changed))}), removed {len(removed)}")
    for size, path in changed[:15]:
        print(f"PHONE-OTA-DELTA:   {mb(size):>9}  {path}{'' if path in base else ' (new)'}")


def parts(bundle, payload):
    """(start, end, name) of a RAUC verity bundle's parts."""
    size = os.path.getsize(bundle)
    with open(bundle, "rb") as f:
        sb = f.read(96)
        f.seek(size - 8)
        sig = int.from_bytes(f.read(8), "big")
        f.seek(0)
        image = f.read()
    squash = int.from_bytes(sb[40:48], "little") if sb[:4] == b"hsqs" else 0
    sig_start = size - 8 - sig
    tree = -(-squash // BLOCK) * BLOCK
    out = [(min(squash, tree - read_ahead(squash)), squash, "the image's tail dm-verity reads ahead with the hash tree")]
    if payload:
        with open(payload, "rb") as f:
            data = f.read()
        # The first 128 KiB block holds the (compressible) manifest; later
        # blocks are stored as they are, so one of them places the payload.
        at = image.find(data[1 << 17:(1 << 17) + 4096], 0, squash) if len(data) > (1 << 17) + 4096 else -1
        if at >= 0:
            out.append((max(0, at - (1 << 17)), min(squash, at - (1 << 17) + len(data)), "payload"))
    out.append((0, squash, "squashfs image (applier, hook, descriptor, metadata)"))
    out.append((squash, sig_start, "dm-verity hash tree"))
    out.append((sig_start, size, "signature"))
    return out, size


def ranges(log, path, bundle, payload=None):
    spans = []
    with open(log, errors="replace") as f:
        for line in f:
            w = line.split()
            if len(w) >= 4 and w[0] == "SENT" and w[1] == path:
                spans.append((int(w[3]), int(w[3]) + int(w[2])))
    named, size = parts(bundle, payload)
    edges = sorted({0, size} | {s for s, _ in spans} | {e for _, e in spans} | {p for a, b, _ in named for p in (a, b)})
    total = sum(e - s for s, e in spans)
    once = again = 0
    by_part = {}
    for lo, hi in zip(edges, edges[1:]):
        n = sum(1 for s, e in spans if s <= lo and hi <= e)
        if not n:
            continue
        once += hi - lo
        if n > 1:
            again += (n - 1) * (hi - lo)
            name = next((nm for a, b, nm in named if a <= lo and hi <= b), "?")
            by_part[name] = by_part.get(name, 0) + (n - 1) * (hi - lo)
    print(f"PHONE-OTA-DELTA: {path}: {len(spans)} requests, {mb(total)} requested; {mb(once)} of the {mb(size)} bundle distinct, {mb(again)} read again")
    print(f"PHONE-OTA-DELTA-RANGES: {path} requested={total} distinct={once} again={again} size={size}")
    for a, b, nm in named:
        print(f"PHONE-OTA-DELTA:   {nm}: {mb(b - a)} at {a}, read again {mb(by_part.get(nm, 0))}")


def cut(payload):
    with open(payload, "rb") as f:
        magic, _, n = struct.unpack(">4sIQ", f.read(16))
        if magic != b"KDLT":
            sys.exit(f"{payload}: not a payload")
        ops = json.loads(f.read(n))["operations"]
    total = sum(op.get("data_length", 0) for op in ops)
    image = sum(e[1] for op in ops for e in op["dst"]) * BLOCK
    written = data = 0
    at = image
    for op in ops:
        written += sum(e[1] for e in op["dst"]) * BLOCK
        data += op.get("data_length", 0)
        if data * 10 >= total * 6:
            at = written
            break
    # A checkpoint up to 32 MiB behind what the device has written, and the
    # cut before the end, so that the install does not finish first.
    print(min((at + (48 << 20)) >> 20, (image * 85 // 100) >> 20))


def metadata(image, comp, table, block, offset, n):
    """n bytes of a squashfs metadata table at table, from offset bytes into
    what its block at block bytes into the table holds."""
    out = b""
    at = table + block
    while len(out) < offset + n:
        h = int.from_bytes(image[at:at + 2], "little")
        if h & 0x7FFF == 0 or at + 2 + (h & 0x7FFF) > len(image):
            raise ValueError("squashfs: a metadata block past the image")
        raw = image[at + 2:at + 2 + (h & 0x7FFF)]
        if h & 0x8000:
            out += raw
        elif comp == 1:
            out += zlib.decompress(raw)
        elif comp == 4:
            out += lzma.decompress(raw)
        else:
            raise ValueError(f"squashfs: compression {comp}")
        at += 2 + len(raw)
    return out[offset:offset + n]


def squashfs_file(image, name):
    """(start, end, block size): where on the device the data blocks of file
    name in the root directory of a squashfs image lie, one run after
    another; None when there is no such file."""
    if image[:4] != b"hsqs":
        return None
    block_size, = struct.unpack_from("<I", image, 12)
    comp, = struct.unpack_from("<H", image, 20)
    root, _, _, _, inodes, dirs = struct.unpack_from("<6Q", image, 32)

    def inode(ref, n):
        return metadata(image, comp, inodes, ref >> 16, ref & 0xFFFF, n)

    kind, = struct.unpack("<H", inode(root, 2))
    if kind == 1:
        block, _, size, offset, _ = struct.unpack_from("<IIHHI", inode(root, 32), 16)
    elif kind == 8:
        _, size, block, _, _, offset, _ = struct.unpack_from("<IIIIHHI", inode(root, 40), 16)
    else:
        return None
    # A directory's size counts 3 for the "." and ".." it does not list.
    listing = metadata(image, comp, dirs, block, offset, size - 3)
    at = 0
    while at < len(listing):
        count, start, _ = struct.unpack_from("<III", listing, at)
        at += 12
        for _ in range(count + 1):
            off, _, _, n = struct.unpack_from("<HhHH", listing, at)
            entry, at = listing[at + 8:at + 9 + n], at + 9 + n
            if entry != name.encode():
                continue
            ref = start << 16 | off
            kind, = struct.unpack("<H", inode(ref, 2))
            if kind == 2:
                blocks, frag, _, length = struct.unpack_from("<IIII", inode(ref, 32), 16)
                head = 32
            elif kind == 9:
                blocks, length, _, _, frag, _, _ = struct.unpack_from("<QQQIIII", inode(ref, 56), 16)
                head = 56
            else:
                return None
            # Without a fragment the last block holds the tail.
            k = length // block_size if frag != 0xFFFFFFFF else -(-length // block_size)
            sizes = struct.unpack_from(f"<{k}I", inode(ref, head + 4 * k), head)
            return blocks, blocks + sum(s & 0xFFFFFF for s in sizes), block_size
    return None


def outage(bundle):
    with open(bundle, "rb") as f:
        image = f.read()
    run = squashfs_file(image, "rootfs.kdelta")
    if run is None:
        raise ValueError(f"{bundle}: no rootfs.kdelta in a squashfs image")
    if run[0] == run[1]:
        return "none"
    start, end, block = run
    aligned = start & ~(BLOCK - 1)
    second = aligned + block
    if end > second:
        return f"checkpoint {max(second, start + (end - start) * 6 // 10)}"
    # can-apply reads the header's first device blocks, as far as gzip gets
    # the format number; the network going there is not the applier's.
    at = start + (end - start) // 2
    if aligned + (64 << 10) < end:
        at = max(at, aligned + (64 << 10))
    return f"header {at}"


def canapply(bundle):
    with open(bundle, "rb") as f:
        image = f.read()
    run = squashfs_file(image, "rootfs.kdelta")
    if run is None:
        raise ValueError(f"{bundle}: no rootfs.kdelta in a squashfs image")
    if run[0] == run[1]:
        return "none"
    return f"{run[0]} {2 if run[0] < BLOCK else 1}"


if __name__ == "__main__":
    if len(sys.argv) == 3 and sys.argv[1] == "files":
        for path, (size, digest) in sorted(walk(sys.argv[2]).items()):
            print(f"{path}\t{size}\t{digest}")
    elif len(sys.argv) == 6 and sys.argv[1] == "report":
        report(*sys.argv[2:])
    elif len(sys.argv) in (5, 6) and sys.argv[1] == "ranges":
        ranges(*sys.argv[2:])
    elif len(sys.argv) == 3 and sys.argv[1] == "cut":
        cut(sys.argv[2])
    elif len(sys.argv) == 3 and sys.argv[1] in ("outage", "canapply"):
        try:
            print((outage if sys.argv[1] == "outage" else canapply)(sys.argv[2]))
        except (OSError, ValueError, struct.error, zlib.error, lzma.LZMAError) as e:
            sys.exit(f"ota-delta.py {sys.argv[1]}: {e}")
    else:
        sys.exit(__doc__)
