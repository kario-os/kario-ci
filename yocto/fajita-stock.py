#!/usr/bin/env python3
"""What fajita-flash.sh restore checks of OxygenOS's images before it
writes any, and the empty userdata it writes (39-oneplus-6t.md §9).

    fajita-stock.py check DIR [SLOT=BOOT ...]
    fajita-stock.py userdata SIZE OUT

check: DIR holds boot.img, dtbo.img, vbmeta.img, system.img and vendor.img
of one OxygenOS package (its payload.bin), each the partition's whole
image, raw or Android sparse. vbmeta.img describes the other four as AVB
2.0 does, and the phone checks them against it: the bootloader boot and
dtbo (a digest each), the kernel system and vendor (dm-verity, with the
hash tree the image carries). So boot and dtbo must hash to their
descriptors' digests, and the hash tree of system and vendor, made again
from their blocks, must be the one each carries, with the descriptor's
root digest: dm-verity fails a system from another build, and one whose
tree a payload dumper left out (for the phone's update_engine to make),
at every block it reads, and OxygenOS starts again and again.
vbmeta.img may describe no partition restore does not write; one it
chains to is checked against the vbmeta at the end of its own image
instead (an AVB footer). The /data lines of the fstab in vendor.img
then say what userdata needs: OxygenOS makes the file system itself on an
empty partition only where they say formattable (fs_mgr; a stock 6T's do
not), otherwise there must be one. SLOT=BOOT is a slot's boot as the
phone's backup holds it: if it is this package's, the slot ran this build,
and its firmware came with it. On standard output, a line each:

    userdata erase      erasing it is enough (formattable)
    userdata ext4       it needs an empty ext4 (the userdata command)
    same-build SLOT     that slot's boot was this package's

and on standard error what was checked. Exit status 1, with why, when
the images do not belong together or userdata needs what is not made here.

userdata: an empty ext4 of SIZE bytes in OUT, an Android sparse image:
what fastboot -w makes with its own mke2fs and mke2fs.conf (AOSP's
fastboot/fs.cpp and ext4_utils/mke2fs.conf), here with the computer's
mke2fs (MKE2FS, else mke2fs on PATH, in /sbin or /usr/sbin), which without
Android's libsparse cannot write that format: it writes a raw image with
holes beside OUT, and each hole becomes a "don't care" chunk. Inode tables
and the journal are left to the kernel (lazy_itable_init,
lazy_journal_init), so nothing in the partition is taken for zeros that
were not written. The superblock's features are checked against those
OxygenOS's kernel and e2fsck read, and the computer's e2fsck reads the
image when it has one.
"""
import errno
import hashlib
import importlib.util
import os
import re
import shutil
import struct
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("unsparse", os.path.join(os.path.dirname(HERE), "tools", "phone-chroot", "unsparse.py"))
unsparse = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(unsparse)

# What restore writes to both slots, by partition (and image) name.
WRITTEN = ("boot", "dtbo", "vbmeta", "system", "vendor")
DESCRIBED = ("boot", "dtbo", "system", "vendor")
PIECE = 1 << 20

# libavb's AvbVBMetaImageHeader and descriptors, big-endian.
VBMETA = struct.Struct(">4sIIQQI11QII48s80x")
DESCRIPTOR = struct.Struct(">QQ")
HASH = struct.Struct(">Q32sIIII60x")
HASHTREE = struct.Struct(">IQQQIIIQQ32sIIII60x")
PROPERTY = struct.Struct(">QQ")
CHAIN = struct.Struct(">III")
CHAIN_NAME_AT = 76
FOOTER = struct.Struct(">4sIIQQQ28x")
TAG_PROPERTY, TAG_HASHTREE, TAG_HASH, TAG_CMDLINE, TAG_CHAIN = range(5)

# Android's mke2fs.conf for ext4, which fastboot -w hands its mke2fs.
MKE2FS_CONF = """[defaults]
	base_features = sparse_super,large_file,filetype,dir_index,ext_attr
	default_mntopts = acl,user_xattr
	enable_periodic_fsck = 0
	blocksize = 4096
	inode_size = 256
	inode_ratio = 16384
	reserved_ratio = 1.0

[fs_types]
	ext4 = {
		features = has_journal,extent,huge_file,dir_nlink,extra_isize,uninit_bg
		inode_size = 256
	}
"""
BLOCK = 4096
# The ext4 features OxygenOS 11's kernel (4.9) and e2fsck (1.45) both
# take, by superblock field; any other is refused. fs_mgr adds encrypt
# and quota itself at the first mount (tune2fs).
FEATURES = {
    "compat": {0x4: "has_journal", 0x8: "ext_attr", 0x10: "resize_inode", 0x20: "dir_index"},
    "incompat": {0x2: "filetype", 0x40: "extent", 0x80: "64bit", 0x200: "flex_bg"},
    "ro_compat": {0x1: "sparse_super", 0x2: "large_file", 0x8: "huge_file", 0x10: "uninit_bg", 0x20: "dir_nlink",
                  0x40: "extra_isize", 0x400: "metadata_csum"},
}
NEEDED = {"has_journal", "extent", "filetype"}
# Data written by mke2fs beyond this means the directory's file system
# keeps no holes, and the image would carry the whole partition.
WRITTEN_MAX = 256 << 20

DATA_LINE = re.compile(rb"/dev/block/[^\s#]*userdata[ \t]+/data[ \t]")


class Bad(Exception):
    pass


class Enough(Exception):
    pass


def say(msg):
    print("fajita-stock: " + msg, file=sys.stderr)


def feed(path, sink):
    """Hands the image's bytes, unpacked when it is sparse, to sink.write
    in order, until it raises Enough; how many it took."""
    with open(path, "rb") as f:
        sparse = f.read(4) == struct.pack("<I", unsparse.MAGIC)
        f.seek(0)
        try:
            if sparse:
                unsparse.unsparse(f, sink)
            else:
                while data := f.read(PIECE):
                    sink.write(data)
        except Enough:
            pass
        except unsparse.Bad as e:
            raise Bad(f"{os.path.basename(path)}: {e}")
    return sink.pos


class Tee:
    def __init__(self, *sinks):
        self.sinks, self.pos = sinks, 0

    def write(self, data):
        self.pos += len(data)
        for s in self.sinks:
            s.write(data)


class Digest:
    """The salted digest of an image's first size bytes."""

    def __init__(self, alg, salt, size):
        self.h, self.left, self.pos = hashlib.new(alg, salt), size, 0

    def write(self, data):
        take = memoryview(data)[:self.left]
        self.h.update(take)
        self.left -= len(take)
        self.pos += len(take)
        if not self.left:
            raise Enough


def round_pow2(n):
    p = 1
    while p < n:
        p *= 2
    return p


class Tree:
    """dm-verity's hash tree of an image as avbtool makes it (salted
    digests, each padded to a power of two, every level padded to a block,
    the top level first), from its blocks as they go past, and the tree
    the image carries at the descriptor's offset."""

    def __init__(self, d):
        self.d = d
        self.base = hashlib.new(d["alg"], d["salt"])
        self.pad = bytes(round_pow2(self.base.digest_size) - self.base.digest_size)
        self.pos, self.pending, self.leaves, self.carried = 0, bytearray(), bytearray(), bytearray()
        self.end = max(d["image_size"], d["tree_offset"] + d["tree_size"])

    def write(self, data):
        mv, start = memoryview(data), self.pos
        self.pos += len(mv)
        if start < self.d["image_size"]:
            self.blocks(mv[:self.d["image_size"] - start])
        lo, hi = max(start, self.d["tree_offset"]), min(self.pos, self.d["tree_offset"] + self.d["tree_size"])
        if lo < hi:
            self.carried += mv[lo - start:hi - start]
        if self.pos >= self.end:
            raise Enough

    def blocks(self, mv):
        if self.pending:
            need = BLOCK - len(self.pending)
            self.pending += mv[:need]
            mv = mv[need:]
            if len(self.pending) < BLOCK:
                return
            self.leaf(self.pending)
            self.pending = bytearray()
        whole = len(mv) - len(mv) % BLOCK
        for i in range(0, whole, BLOCK):
            self.leaf(mv[i:i + BLOCK])
        self.pending += mv[whole:]

    def leaf(self, block):
        h = self.base.copy()
        h.update(block)
        self.leaves += h.digest() + self.pad

    def level(self, src):
        out = bytearray()
        for i in range(0, len(src), BLOCK):
            h = self.base.copy()
            h.update(src[i:i + BLOCK])
            out += h.digest() + self.pad
        return out + bytes(-len(out) % BLOCK)

    def done(self):
        """The root digest and the tree, made from the image's blocks."""
        if self.pending:
            self.leaf(bytes(self.pending.ljust(BLOCK, b"\0")))
        levels = [self.leaves + bytes(-len(self.leaves) % BLOCK)]
        while len(levels[-1]) > BLOCK:
            levels.append(self.level(levels[-1]))
        root = self.base.copy()
        root.update(levels[-1])
        return root.digest(), b"".join(reversed(levels))


class Fstab:
    """The fstab lines for /data in an image, as text, from its bytes as
    they go past (a line is shorter than the overlap kept)."""

    def __init__(self):
        self.tail, self.base, self.pos, self.found = b"", 0, 0, {}

    def write(self, data):
        self.pos += len(data)
        buf = self.tail + bytes(data)
        for m in DATA_LINE.finditer(buf):
            start = buf.rfind(b"\n", 0, m.start()) + 1
            end = buf.find(b"\n", m.end())
            if end < 0 or (start == 0 and self.base > 0):
                continue
            line = buf[start:end].strip()
            if line.startswith(b"/dev/block/"):
                self.found[self.base + start] = line.decode("ascii", "replace")
        self.tail = buf[-BLOCK:]
        self.base += len(buf) - len(self.tail)

    def lines(self):
        seen = []
        for _, line in sorted(self.found.items()):
            if line not in seen:
                seen.append(line)
        return seen


def cstr(b):
    return b.split(b"\0", 1)[0].decode("ascii", "replace")


def vbmeta(path, at=0):
    """The header and descriptors of the vbmeta at byte at of a raw image."""
    name = os.path.basename(path)
    with open(path, "rb") as f:
        f.seek(at)
        head = f.read(VBMETA.size)
        if len(head) < VBMETA.size or head[:4] != b"AVB0":
            raise Bad(f"{name} has no vbmeta at byte {at} (no AVB0)")
        v = VBMETA.unpack(head)
        auth, aux, desc_at, desc_size, flags, release = v[3], v[4], v[14], v[15], v[17], cstr(v[19])
        f.seek(at + VBMETA.size + auth)
        block = f.read(aux)
    if len(block) < aux or desc_at + desc_size > aux:
        raise Bad(f"{name} ends before its vbmeta's descriptors")
    raw, out, i = block[desc_at:desc_at + desc_size], [], 0
    while i + DESCRIPTOR.size <= len(raw):
        tag, n = DESCRIPTOR.unpack_from(raw, i)
        body = raw[i + DESCRIPTOR.size:i + DESCRIPTOR.size + n]
        i += DESCRIPTOR.size + n
        if tag == TAG_HASH:
            size, alg, nlen, slen, dlen, _ = HASH.unpack_from(body)
            at = HASH.size
            out.append({"kind": "hash", "image_size": size, "alg": cstr(alg), "name": body[at:at + nlen].decode(),
                        "salt": body[at + nlen:at + nlen + slen], "digest": body[at + nlen + slen:at + nlen + slen + dlen]})
        elif tag == TAG_HASHTREE:
            (_, size, tree_at, tree_size, data_block, hash_block, _, _, _, alg, nlen, slen, rlen, _) = HASHTREE.unpack_from(body)
            at = HASHTREE.size
            out.append({"kind": "hashtree", "image_size": size, "tree_offset": tree_at, "tree_size": tree_size,
                        "data_block": data_block, "hash_block": hash_block, "alg": cstr(alg),
                        "name": body[at:at + nlen].decode(), "salt": body[at + nlen:at + nlen + slen],
                        "root": body[at + nlen + slen:at + nlen + slen + rlen]})
        elif tag == TAG_PROPERTY:
            klen, vlen = PROPERTY.unpack_from(body)
            at = PROPERTY.size
            out.append({"kind": "property", "key": body[at:at + klen].decode("ascii", "replace"),
                        "value": body[at + klen + 1:at + klen + 1 + vlen].decode("ascii", "replace")})
        elif tag == TAG_CHAIN:
            _, nlen, _ = CHAIN.unpack_from(body)
            out.append({"kind": "chain", "name": body[CHAIN_NAME_AT:CHAIN_NAME_AT + nlen].decode()})
    return flags, release, out


def footer(path):
    """The descriptors of the vbmeta a raw partition image carries at its
    end (an AVB footer), for a partition vbmeta.img chains to."""
    name = os.path.basename(path)
    with open(path, "rb") as f:
        if f.read(4) == struct.pack("<I", unsparse.MAGIC):
            raise Bad(f"{name} is an Android sparse image, and vbmeta.img chains to the vbmeta at its end: "
                      "unpack it first (tools/phone-chroot/unsparse.py)")
        f.seek(0, os.SEEK_END)
        if f.tell() < FOOTER.size:
            raise Bad(f"{name} is shorter than an AVB footer")
        f.seek(-FOOTER.size, os.SEEK_END)
        magic, _, _, _, at, _ = FOOTER.unpack(f.read(FOOTER.size))
    if magic != b"AVBf":
        raise Bad(f"vbmeta.img chains to {name}'s own vbmeta, and it has no AVB footer at its end: not this package's")
    return vbmeta(path, at)[2]


def check_hash(path, d):
    name = os.path.basename(path)
    s = Digest(d["alg"], d["salt"], d["image_size"])
    if feed(path, s) < d["image_size"]:
        raise Bad(f"{name} is shorter than the {d['image_size']} bytes vbmeta.img describes: not this package's {d['name']}")
    if s.h.digest() != d["digest"]:
        raise Bad(f"{name} is not the {d['name']} vbmeta.img describes (its {d['alg']} differs): the images are of two packages")


def check_tree(path, d, *more):
    name = os.path.basename(path)
    if d["data_block"] != BLOCK or d["hash_block"] != BLOCK or d["image_size"] <= BLOCK:
        raise Bad(f"vbmeta.img's hash tree of {d['name']} has blocks of {d['data_block']} and {d['hash_block']} bytes "
                  f"over {d['image_size']}: not a tree this checks")
    t = Tree(d)
    if feed(path, Tee(*more, t)) < t.end:
        raise Bad(f"{name} ends before byte {t.end}, where vbmeta.img puts its hash tree: not this package's {d['name']}")
    root, tree = t.done()
    if root != d["root"]:
        raise Bad(f"{name}'s blocks are not those vbmeta.img describes (another root digest): the images are of two packages")
    if bytes(t.carried) != tree:
        why = "none (zeros)" if not any(t.carried) else "another"
        raise Bad(f"{name} carries {why} where vbmeta.img puts its hash tree, and dm-verity would fail every block: "
                  "extract it with a payload dumper that writes the whole partition")


def check(d, slot_boots):
    files = {p: os.path.join(d, p + ".img") for p in WRITTEN}
    missing = [p + ".img" for p in WRITTEN if not os.path.isfile(files[p])]
    if missing:
        raise Bad(f"{d} has no {', '.join(missing)}: restore writes boot, dtbo, vbmeta, system and vendor of one "
                  "OxygenOS package to both slots (all from its payload.bin)")
    flags, release, descs = vbmeta(files["vbmeta"])
    say(f"vbmeta.img: {release or 'no release string'}, flags {flags}"
        + (" (verified boot and dm-verity on, as OxygenOS ships it)" if flags == 0 else " (verity or verification turned off)"))
    for p in descs:
        if p["kind"] == "property" and p["key"].endswith("fingerprint"):
            say(f"vbmeta.img: {p['key']} {p['value']}")
    by = {}
    for p in descs:
        if p["kind"] == "chain":
            if p["name"] not in DESCRIBED:
                raise Bad(f"vbmeta.img hands {p['name']} to its own vbmeta (a chained partition), which restore does not write")
            chained = [c for c in footer(files[p["name"]]) if c["kind"] in ("hash", "hashtree")]
            if [c["name"] for c in chained] != [p["name"]]:
                raise Bad(f"the vbmeta at the end of {p['name']}.img describes {', '.join(c['name'] for c in chained) or 'nothing'}, "
                          f"not {p['name']} alone")
            say(f"vbmeta.img chains to {p['name']}.img's own vbmeta (its AVB footer)")
            descs = descs + chained
    for p in descs:
        if p["kind"] in ("hash", "hashtree"):
            if p["name"] not in DESCRIBED:
                raise Bad(f"vbmeta.img describes {p['name']}, which restore does not write: the phone would check its old "
                          f"{p['name']} against this package")
            by[p["name"]] = p
    for p in DESCRIBED:
        if p not in by:
            raise Bad(f"vbmeta.img does not describe {p}: nothing shows {p}.img is of its package")
    for p in ("boot", "dtbo"):
        if by[p]["kind"] != "hash":
            raise Bad(f"vbmeta.img describes {p} by a hash tree, not a digest: not OxygenOS's vbmeta")
        check_hash(files[p], by[p])
        say(f"{p}.img: the {by[p]['alg']} of its {by[p]['image_size']} bytes is vbmeta.img's")
    fstab = Fstab()
    for p in ("system", "vendor"):
        if by[p]["kind"] != "hashtree":
            raise Bad(f"vbmeta.img describes {p} by a digest, not a hash tree: not OxygenOS's vbmeta")
        say(f"{p}.img: making its hash tree again ({by[p]['image_size']} bytes)")
        check_tree(files[p], by[p], *([fstab] if p == "vendor" else []))
        say(f"{p}.img: its hash tree is the one it carries, with vbmeta.img's root digest")
    for slot, boot in slot_boots:
        s = Digest(by["boot"]["alg"], by["boot"]["salt"], by["boot"]["image_size"])
        same = feed(boot, s) == by["boot"]["image_size"] and s.h.digest() == by["boot"]["digest"]
        say(f"the backup's boot_{slot}: {'this package' if same else 'another build'}")
        if same:
            print("same-build " + slot)
    print("userdata " + userdata_needs(fstab.lines()))


def userdata_needs(lines):
    """What userdata needs before OxygenOS can mount /data, from its fstab
    lines: an empty partition is enough where each says formattable, else
    fs_mgr fails the mount and init does not get past it."""
    if not lines:
        raise Bad("vendor.img holds no fstab line for /data: cannot tell what OxygenOS's userdata needs")
    entries = []
    for line in lines:
        say("OxygenOS's fstab: " + line)
        f = line.split()
        if len(f) < 5:
            raise Bad(f"vendor.img's fstab line for /data has {len(f)} fields: {line}")
        entries.append((f[2], f[4].split(",")))
    if all("formattable" in flags for _, flags in entries):
        say("userdata: formattable: OxygenOS makes its file system on an empty partition at its first start")
        return "erase"
    if any(t == "ext4" for t, _ in entries):
        say("userdata: not formattable: OxygenOS mounts only a file system that is there, so restore writes an empty ext4")
        return "ext4"
    raise Bad("OxygenOS's /data is " + " or ".join(sorted({t for t, _ in entries}))
              + ", not formattable, and only an empty ext4 is made here")


def find_tool(name, env=None):
    """One of e2fsprogs: the one env names, else on PATH, in /sbin or /usr/sbin."""
    if env and os.environ.get(env):
        return os.environ[env] if os.access(os.environ[env], os.X_OK) else None
    return shutil.which(name, path=os.pathsep.join((os.environ.get("PATH", ""), "/sbin", "/usr/sbin")))


def superblock(raw):
    with open(raw, "rb") as f:
        f.seek(1024)
        sb = f.read(1024)
    magic, = struct.unpack_from("<H", sb, 0x38)
    if magic != 0xEF53:
        raise Bad("mke2fs wrote no ext4 superblock")
    compat, incompat, ro_compat = struct.unpack_from("<III", sb, 0x5C)
    blocks_lo, = struct.unpack_from("<I", sb, 0x4)
    blocks_hi, = struct.unpack_from("<I", sb, 0x150)
    log_block, = struct.unpack_from("<I", sb, 0x18)
    inode_size, = struct.unpack_from("<H", sb, 0x58)
    blocks = blocks_lo | (blocks_hi << 32 if incompat & 0x80 else 0)
    have, odd = set(), []
    for field, value in (("compat", compat), ("incompat", incompat), ("ro_compat", ro_compat)):
        for bit in range(32):
            if value & (1 << bit):
                if (1 << bit) in FEATURES[field]:
                    have.add(FEATURES[field][1 << bit])
                else:
                    odd.append(f"{field} 0x{1 << bit:x}")
    return have, odd, blocks, 1024 << log_block, inode_size


def sparse_of_holes(raw, out, size):
    """The Android sparse image of a raw image whose holes are "don't
    care"; the bytes it carries."""
    extents, pos = [], 0
    fd = os.open(raw, os.O_RDONLY)
    try:
        while pos < size:
            try:
                data = os.lseek(fd, pos, os.SEEK_DATA)
            except OSError as e:
                if e.errno == errno.ENXIO:
                    break
                raise
            hole = os.lseek(fd, data, os.SEEK_HOLE)
            start, end = data // BLOCK * BLOCK, min(size, -(-hole // BLOCK) * BLOCK)
            if extents and start <= extents[-1][1]:
                extents[-1] = (extents[-1][0], max(end, extents[-1][1]))
            else:
                extents.append((start, end))
            pos = end
        written = sum(e - s for s, e in extents)
        if written > WRITTEN_MAX:
            raise Bad(f"mke2fs's image has {written} bytes of data: {os.path.dirname(raw)}'s file system keeps no holes "
                      "(TMPDIR names another)")
        chunks, at = [], 0
        for s, e in extents:
            if s > at:
                chunks.append((unsparse.DONT_CARE, (s - at) // BLOCK, None))
            for p in range(s, e, 4096 * BLOCK):
                n = min(e, p + 4096 * BLOCK) - p
                chunks.append((unsparse.RAW, n // BLOCK, p))
            at = e
        if at < size:
            chunks.append((unsparse.DONT_CARE, (size - at) // BLOCK, None))
        with open(out, "wb") as f:
            f.write(unsparse.HEADER.pack(unsparse.MAGIC, 1, 0, unsparse.HEADER.size, unsparse.CHUNK.size, BLOCK,
                                         size // BLOCK, len(chunks), 0))
            for kind, n, p in chunks:
                body = n * BLOCK if kind == unsparse.RAW else 0
                f.write(unsparse.CHUNK.pack(kind, 0, n, unsparse.CHUNK.size + body))
                if kind == unsparse.RAW:
                    f.write(os.pread(fd, body, p).ljust(body, b"\0"))
        return written
    finally:
        os.close(fd)


def userdata(size, out):
    if size <= 0 or size % BLOCK:
        raise Bad(f"userdata's size {size} is not a whole number of {BLOCK}-byte blocks")
    mke2fs = find_tool("mke2fs", "MKE2FS")
    if not mke2fs:
        raise Bad("no mke2fs here (e2fsprogs; MKE2FS names one): OxygenOS needs an empty ext4 on userdata "
                  "and fastboot's own format wants an Android build of mke2fs")
    version = subprocess.run([mke2fs, "-V"], capture_output=True, text=True).stderr.split("\n", 1)[0].strip()
    raw, conf = out + ".raw", out + ".mke2fs.conf"
    try:
        with open(conf, "w") as f:
            f.write(MKE2FS_CONF)
        with open(raw, "wb") as f:
            f.truncate(size)
        r = subprocess.run([mke2fs, "-q", "-F", "-t", "ext4", "-b", str(BLOCK), "-O", "uninit_bg",
                            "-E", "lazy_itable_init=1,lazy_journal_init=1,nodiscard,root_owner=0:0", raw, str(size // BLOCK)],
                           env={**os.environ, "MKE2FS_CONFIG": conf}, capture_output=True, text=True)
        if r.returncode:
            raise Bad(f"{mke2fs} failed ({r.returncode}): {(r.stderr or r.stdout).strip()}")
        have, odd, blocks, block, inode_size = superblock(raw)
        # mke2fs leaves out a last block group too small for its overhead.
        if odd or not NEEDED <= have or not size - (128 << 20) < blocks * block <= size or block != BLOCK or inode_size != 256:
            raise Bad(f"{mke2fs} made an ext4 OxygenOS may not take: features {', '.join(sorted(have) + odd)}, "
                      f"{blocks} blocks of {block} bytes, inodes of {inode_size}")
        e2fsck = find_tool("e2fsck")
        if e2fsck:
            r = subprocess.run([e2fsck, "-fn", raw], capture_output=True, text=True)
            if r.returncode:
                raise Bad(f"{e2fsck} finds errors in the empty ext4: {(r.stdout + r.stderr).strip()}")
        written = sparse_of_holes(raw, out, size)
        say(f"userdata: an empty ext4 of {size} bytes ({version}, Android's settings: {', '.join(sorted(have))}), "
            f"{written} bytes of it written, {'e2fsck: clean' if e2fsck else 'no e2fsck here to read it'}")
    finally:
        for f in (raw, conf):
            if os.path.exists(f):
                os.remove(f)


def main(argv):
    try:
        if argv[:1] == ["check"] and len(argv) >= 2:
            boots = []
            for a in argv[2:]:
                slot, _, path = a.partition("=")
                if not path:
                    return usage()
                boots.append((slot, path))
            check(argv[1], boots)
        elif argv[:1] == ["userdata"] and len(argv) == 3 and argv[1].isdigit():
            userdata(int(argv[1]), argv[2])
        else:
            return usage()
    except (Bad, OSError) as e:
        print(f"fajita-stock: {e}", file=sys.stderr)
        return 1
    return 0


def usage():
    print(__doc__.strip().split("\n\n")[1], file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
