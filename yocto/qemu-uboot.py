#!/usr/bin/env python3
"""Kario's verified A/B boot on QEMU (qemu-uboot.sh,
43-phone-partitions.md §8.8.4): U-Boot as QEMU's firmware (-bios), its
kario_boot command (yocto/meta-phone/recipes-bsp/u-boot) on a disk laid
out like the reference phones' (§8.8.3): boot_a/b, vbmeta_a/b,
vbmeta_system_a/b, misc, frp, super with system_a/b, state, metadata (the
reserved 16 MiB, each case starting with it all a pattern) and userdata.
U-Boot takes the slot from
AOSP's bootloader_control in misc, verifies that slot's vbmeta and boot
image with Kario's AVB key built into it, and boots the kernel and the
initramfs from the boot image with the bootloader rules' words
(androidboot.slot_suffix, androidboot.verifiedbootstate,
androidboot.vbmeta.digest); the lock state and the rollback indexes are in
a record on QEMU's second pflash (boot/policy's store record, two copies in
two sectors: the newer whole one read, the other written over). The disk's
board keeps the slot where U-Boot does (slots=bootctl): each boot image
carries the board's partitions.conf and the root slot's verity descriptor
before phone-initramfs, which opens system<suffix> by
androidboot.slot_suffix (phone-bootctl), and the system (the image of the
build with yocto/kas/uboot-qemu.yml) marks its slot successful and
switches slots for an update in misc itself (rauc-bootctl). Each case
checks that the slot U-Boot booted and the root slot are the same one.
Each slot's vbmeta and vbmeta_system are a chained pair as phone-avb.py
makes it for a board with vbmeta_system (§8.8.1): vbmeta with boot's hash
descriptor and a chain descriptor to vbmeta_system (location 1), signed by
Kario's AVB key; vbmeta_system with the root's hashtree descriptor, signed
by a system key the test makes, whose public half the boot images carry
(/etc/phone/avb-system.pub.pem: the build sets no PHONE_AVB_SYSTEM). The
initramfs checks the pair in the slot's partitions against the root slot's
descriptor and U-Boot's androidboot.vbmeta.digest (slot-avb's avb_chain).

board: the disk's partitions as a board file has them, checked as
tools/sku.py checks a board's; its partitions.conf is printed.

nostate <deploy dir> <slot image> <native sysroot> <keys dir> <work dir>:
the same disk without its state partition, for qemu-rescueerase.sh: the
persistent area is the data partition's slots/, as on the 6T, so rescue
mode erases in place. <work dir>/uboot.img and pflash1.img as a case
leaves them before its boot (locked, both slots marked successful, each
with the plain boot image and its pair), QEMU's arguments in
<work dir>/qemu.args, one a line, without the fastboot port.

test <deploy dir> <slot image> <native sysroot> <keys dir> <work dir>: the
cases, each a QEMU run per boot (-no-reboot: a reset ends the run, the
next run is the next boot), its console in <work dir>/<case>-<n>.log:

  good         slot a on trial, its pair with rollback index 2: green, the
               indexes kept, the kernel gets the words, the initramfs
               finds the pair U-Boot verified, the root slot is a's; the
               system marks slot a successful in misc itself (rauc status
               mark-good), and the next boot raises both stored indexes
               to 2
  boot-changed a byte of boot_a changed: refused, slot a marked
               unbootable; the next boot is slot b's, green, its root slot
               b's, the system up (the selftest's first case)
  key-locked   vbmeta_a signed by another key, locked: refused
  key-unlocked the same, unlocked: orange, 10 s, booted with the words
  tries        slot b on trial (2 tries) whose root slot fails
               verification: two boots of b, each try counted, then slot
               a's kernel and root slot
  rollback     stored indexes 5 and 5, slot a's pair 3: refused; slot b's
               5 boots
  store-cut    stored indexes 5 and 5 in the store's copy 0, slot a's pair
               6: the boot raises both to 6 into copy 1; the host erases
               copy 1's sector, as a power cut in that write leaves it:
               the next boot reads copy 0's 5, raises them again and
               writes copy 1, never copy 0
  install      the system of slot a installs an update bundle (rauc
               install, served by the host) into slot b: RAUC writes boot_b
               and system_b and makes b active in misc; the next boot is
               slot b on trial, its root slot b's, and that system marks b
               successful
  install-grow super laid out with system_b smaller than the update's
               root slot image and a partition after it: install's
               update; RAUC's pre-install hook (phone-super) grows
               system_b past that partition, in slot b's copies of the
               metadata alone, RAUC writes the image across both
               extents, and slot b boots from them, verified
  no-slot      both vbmeta signed by another key, locked: a refused, then
               b: red, 30 s, power off; the next start finds no bootable
               slot and powers off after 30 s too
  no-start     slot a marked successful, its pair Kario's and verified,
               but booti refuses the boot image's kernel: slot a marked
               unbootable, a reset; the next boot is slot b's, its root
               slot b's; with both slots so, a then b: red, 30 s, power
               off
  recovery     misc's bootloader message says boot-recovery: U-Boot clears
               it and adds kario.rescue=1, the initramfs starts rescue
               mode; the next boot is a normal one
  reboot-recovery
               the system asks for rescue mode itself, the host writing
               nothing into misc: phone-dev reboot recovery over the
               developer link (ota-test's reboot-recovery), the Shell has
               phone-bootctl write boot-recovery and restarts with the
               reason recovery; the next boot is rescue mode, the command
               cleared, the one after it a normal one; no slot changes

The chained cases (§8.8.1: the chain itself, as U-Boot and the initramfs
check it):

  chain-good     both slots' pairs with index 2: green, both locations
                 raised to 2, the digest on the command line the pair's,
                 the initramfs finds the pair the one U-Boot verified, the
                 root slot a's
  chain-tampered a byte of vbmeta_system_a's descriptors changed: refused,
                 slot a marked unbootable, the next boot is slot b's
  chain-key      vbmeta_system_a signed by another key than the chain
                 descriptor names: refused
  chain-rollback stored 6 and 6, vbmeta_a's 6 but vbmeta_system_a's 5:
                 refused; slot b's pair with 6 boots, the indexes kept
  chain-root     boot_a carries another root's verity descriptor, signed
                 as phone-verity signs one, and vbmeta_a hashes that boot
                 image, but vbmeta_system_a vouches for this root: U-Boot
                 boots it green, the initramfs refuses the root and gives
                 slot a up; the next boot is slot b's
  chain-digest   once U-Boot verified slot a's pair and started its
                 kernel, another pair Kario signed (index 6) replaces it:
                 the initramfs refuses it, its digest not the one U-Boot
                 passed, and gives slot a up; the next boot is slot b's
  chain-fb-boot  unlocked: fastboot boot of this build's boot image, which
                 U-Boot starts orange without androidboot.vbmeta.digest:
                 the initramfs refuses it and leaves misc as it is; the
                 next boot is slot a's, its pair checked

The fastboot cases (misc's bootloader message says bootonce-bootloader;
U-Boot's fastboot over UDP, QEMU's port forwarded to the host, where the
Fastboot class below speaks fastboot's UDP protocol):

  fb-locked    locked: the state getvars answer; download, flash, erase,
               boot, set_active, continue, oem, getvar all and partition
               sizes refused; nothing on the disk or in the store
               changes; reboot-bootloader comes back to fastboot
  fb-unlock    flashing unlock refused while frp's bit is clear; with it
               set: userdata wiped, then all of metadata, state kept,
               unlocked, the next boot orange
  fb-lock      unlocked: erase, download and flash, set_active work, a
               vendor oem command is still refused; erase reaches misc
               (the shipped flag cleared) and frp (unlocking no longer
               allowed); flashing lock wipes userdata and metadata again,
               state kept, the next boot green with kario.factory=1, slot
               a on trial in the A/B metadata U-Boot made anew
  fb-ship      locked, not shipped (kario.factory=1): oem kario-ship sets
               the flag, again is a no-op, there is no command clearing
               it; the next boot has no kario.factory=1
  fb-boot      unlocked: fastboot boot boots the downloaded image orange
               with the words, after the 10 s warning

Each prints PHONE-UBOOT: <case>: PASS or FAIL (why); the last line is
PHONE-UBOOT-RESULT: PASS or FAIL.

    qemu-uboot.py board
    qemu-uboot.py test <deploy dir> <slot image> <native sysroot> <keys dir> <work dir> [<case>...]
    qemu-uboot.py nostate <deploy dir> <slot image> <native sysroot> <keys dir> <work dir>
"""
import configparser
import hashlib
import importlib.util
import os
import re
import shutil
import signal
import socket
import struct
import subprocess
import sys
import threading
import time
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(os.path.dirname(HERE), "tools"))
import sku  # noqa: E402

spec = importlib.util.spec_from_file_location("qemu_super", os.path.join(HERE, "qemu-super.py"))
qsuper = importlib.util.module_from_spec(spec)
spec.loader.exec_module(qsuper)
lp = qsuper.lp
cpio = qsuper.userdata.cpio

MIB = 1 << 20
SLOT = 1024 * MIB
SUPER = sku.SUPER_FIRST + 2 * SLOT
BOOT = 64 * MIB
VBMETA = 64 * 1024
METADATA = 16 * MIB
# QEMU's virt machine: two 64 MiB pflash devices, of which U-Boot sees
# the first 32 MiB each; the store record's copy 0 256 KiB below the end of
# what it sees of the second (U-Boot's CONFIG_CMD_KARIO_BOOT_STORE_ADDR,
# 0x05fc0000, less the device's base 0x04000000), its copy 1 a sector
# (CONFIG_CMD_KARIO_BOOT_STORE_SECT) below that.
PFLASH = 64 * MIB
STORE_AT = 0x01fc0000
STORE_SECT = 0x40000
STORE_COPIES = (STORE_AT, STORE_AT - STORE_SECT)
STORE_SIZE = 44
LOCATIONS = 4
# misc: AOSP's bootloader_message (its command at 0), bootloader_control
# at 2 KiB (bootloader_message_ab's slot_suffix), Kario's record at 4 KiB
# (boot/policy's KBP_RECORD_OFFSET).
ABC_AT = 2048
RECORD_AT = 4096
BOOT_CTRL_MAGIC = 0x42414342
PAGE = 4096
# The selftest's first case (qemu-super.sh's): the standby screen.
ONLY = "5ee5be85e69cba"
# U-Boot's CONFIG_UDP_FUNCTION_FASTBOOT_PORT; the misc command that sends
# kario_boot to fastboot (AOSP's reboot bootloader); boot/policy's
# KBP_SHIP_COMMAND; the misc command that asks for rescue mode (AOSP's
# reboot recovery, boot/policy's kbp_rescue).
FASTBOOT_PORT = 5554
BOOTLOADER = b"bootonce-bootloader"
RECOVERY = b"boot-recovery"
SHIP = "oem kario-ship"
LOCKED = "the device is locked"
MARK = (b"KARIO-USERDATA-" * (PAGE // 15 + 1))[:PAGE]
META = (b"KARIO-METADATA-" * (PAGE // 15 + 1))[:PAGE]
# Where ota-test (phone-ota) fetches its bundle: the host as QEMU's user
# network shows it, this port; how its lines start (its say).
OTA_PORT = 8789
OTA = "PHONE-OTA: "
# The update bundle's hook (phone-bundle.bb's): the slot's descriptor
# into the boot state once RAUC wrote the slot.
HOOK = os.path.join(HERE, "meta-phone", "dynamic-layers", "rauc", "recipes-phone", "phone-bundle", "files", "verity-hook")
# The partitions copied from the build's A/B disk, by their names there.
FROM_AB = {"state": "state", "userdata": "data"}
# The plain boot image's words: systemd's lines in the kernel log, so that
# the console shows the services as qemu-wiperepair.sh's boots do.
SERVICES = "printk.devkmsg=on systemd.log_target=kmsg systemd.log_ratelimit_kmsg=0"


def board(state=True):
    """The disk's board; without state the same disk without its state
    partition (nostate)."""
    part = [{"name": "boot", "ab": True, "role": "boot", "size": BOOT},
            {"name": "vbmeta", "ab": True, "role": "vbmeta", "size": VBMETA},
            {"name": "vbmeta_system", "ab": True, "role": "vbmeta_system", "size": VBMETA},
            {"name": "misc", "role": "misc", "size": MIB},
            {"name": "frp", "role": "android", "size": MIB},
            {"name": "super", "role": "super", "size": SUPER},
            {"name": "system", "ab": True, "role": "root", "super": True, "size": SLOT},
            {"name": "state", "role": "state"},
            {"name": "metadata", "role": "reserved", "size": METADATA},
            {"name": "userdata", "role": "data"}]
    b = {"id": "qemu-uboot" if state else "qemu-uboot-nostate",
         "name": "QEMU U-Boot disk" if state else "QEMU U-Boot disk without a state partition", "machine": "qemuarm64",
         "boot": {"avb": "bootloader"},
         "partitions": {"layout": "ab", "slots": "bootctl", "part": [p for p in part if state or p["role"] != "state"]}}
    sku.check_boot(b["id"], b)
    sku.check_partitions(b["id"], b)
    return b


def crc32(b):
    return zlib.crc32(b) & 0xffffffff


def abc(slots, suffix="_a"):
    """AOSP's bootloader_control: slots are (priority, tries remaining,
    successful) of a and b."""
    b = bytearray(32)
    b[0:4] = suffix.encode().ljust(4, b"\0")
    struct.pack_into("<IB", b, 4, BOOT_CTRL_MAGIC, 1)
    b[9] = len(slots)
    for i, (prio, tries, ok) in enumerate(slots):
        b[12 + 2 * i] = prio | tries << 4 | (1 << 7 if ok else 0)
    struct.pack_into("<I", b, 28, crc32(b[:28]))
    return bytes(b)


def abc_read(b):
    """[(priority, tries remaining, successful, verity corrupted)] of a and
    b, or None for no valid bootloader_control."""
    if len(b) < 32 or struct.unpack_from("<I", b, 4)[0] != BOOT_CTRL_MAGIC or struct.unpack_from("<I", b, 28)[0] != crc32(b[:28]):
        return None
    return [(b[12 + 2 * i] & 15, b[12 + 2 * i] >> 4 & 7, b[12 + 2 * i] >> 7, b[13 + 2 * i] & 1) for i in range(b[9] & 7)]


def shipped_record():
    """boot/policy's misc record saying shipped (kbp_record_ship)."""
    head = b"KRBP" + bytes([1, 1, 0, 0]) + bytes(4)
    return head + struct.pack("<I", crc32(head))


def store(unlocked=False, rollback=(), seq=1):
    """boot/policy's store record (kbp_store_write), seq its sequence
    number."""
    idx = list(rollback) + [0] * (LOCATIONS - len(rollback))
    head = b"KRBS" + bytes([1, 1 if unlocked else 0]) + struct.pack(f"<H{LOCATIONS}Q", seq, *idx)
    return head + struct.pack("<I", crc32(head))


def store_read(b):
    """(sequence number, unlocked, [indexes]) of a whole record, else None
    (kbp_store_read)."""
    if len(b) < STORE_SIZE or b[:4] != b"KRBS" or b[4] != 1 or struct.unpack_from("<I", b, 40)[0] != crc32(b[:40]):
        return None
    return struct.unpack_from("<H", b, 6)[0], bool(b[5] & 1), list(struct.unpack_from(f"<{LOCATIONS}Q", b, 8))


def store_pick(copies):
    """The copy of the store's two U-Boot reads, the newer whole record
    (kbp_store_pick), else None."""
    r = [store_read(c) for c in copies]
    if r[1] and (not r[0] or 0 < (r[1][0] - r[0][0]) % 0x10000 < 0x8000):
        return 1
    return 0 if r[0] else None


def pflash(path, record):
    """QEMU's second pflash with record as the store's copy 0, copy 1 erased."""
    with open(path, "wb") as f:
        f.write(b"\xff" * PFLASH)
        f.seek(STORE_AT)
        f.write(record)


def pflash_copies(path):
    with open(path, "rb") as f:
        out = []
        for at in STORE_COPIES:
            f.seek(at)
            out.append(f.read(STORE_SIZE))
        return out


def pflash_erase(path, copy):
    """The sector of the store's copy erased, as a power cut after the
    erase leaves it while U-Boot writes it."""
    with open(path, "r+b") as f:
        f.seek(STORE_COPIES[copy])
        f.write(b"\xff" * STORE_SECT)


def pflash_read(path):
    """(unlocked, [indexes]) of the record U-Boot reads, else None."""
    copies = pflash_copies(path)
    i = store_pick(copies)
    return None if i is None else store_read(copies[i])[1:]


def slurp(path, mode="rb"):
    with open(path, mode) as f:
        return f.read()


def pad(b, to):
    return b + b"\0" * (-len(b) % to)


def bootimg(kernel, ramdisk, cmdline):
    """An Android boot image of header version 0, as mkbootimg makes the
    6T's (phone-abboot.bbclass) with its default addresses."""
    cmd = cmdline.encode()
    if len(cmd) > 512 + 1023:
        raise SystemExit("the boot image's command line is too long")
    sha = hashlib.sha1()
    for part in (kernel, ramdisk, b""):
        sha.update(part)
        sha.update(struct.pack("<I", len(part)))
    base = 0x10000000
    head = struct.pack("<8s10I16s512s32s1024s", b"ANDROID!", len(kernel), base + 0x8000, len(ramdisk), base + 0x1000000,
                       0, base + 0xf00000, base + 0x100, PAGE, 0, 0, b"", cmd[:512], sha.digest(), cmd[512:])
    return pad(head, PAGE) + pad(kernel, PAGE) + pad(ramdisk, PAGE)


def arm64_image(size=64 * 1024):
    """A stand-in kernel booti takes (the arm64 Image header of Linux's
    booting.rst: text offset 0, the size, anywhere in memory, the magic),
    for a boot that is ended at Starting kernel."""
    head = struct.pack("<IIQQQQQQII", 0, 0, 0, size, 1 << 3, 0, 0, 0, 0x644d5241, 0)
    return head + bytes(size - len(head))


def refused_image():
    """arm64_image without its magic, which booti refuses (Bad Linux ARM64
    Image magic!): a boot image of it verifies and does not start."""
    img = bytearray(arm64_image())
    img[56:60] = bytes(4)
    return bytes(img)


def ramdisk(initramfs, desc=None, system_key=None, state=True):
    """The board's (board(state)) partitions.conf and, with desc, a root slot's verity
    descriptor and its signature (desc.sig) where phone-abboot.bbclass puts
    them, which slot-init checks the root slot of the slot the bootloader
    started against, and with system_key the system AVB public key where
    phone-ota puts it on a board with vbmeta_system (slot-avb checks
    vbmeta_system with it), in a small cpio archive before phone-initramfs
    (qemu-super.py's): the emulator's initramfs has none of them. Without
    initramfs: the archive alone, no /init (a system that never starts)."""
    conf = sku.partitions_conf(board(state)).encode()
    files = [("etc", 0o40755, b""), ("etc/phone", 0o40755, b""), ("etc/phone/partitions.conf", 0o100644, conf)]
    if desc:
        files += [("etc/phone/rootfs.verity", 0o100644, slurp(desc)),
                  ("etc/phone/rootfs.verity.sig", 0o100644, slurp(desc + ".sig"))]
    if system_key:
        files.append(("etc/phone/avb-system.pub.pem", 0o100644, slurp(system_key)))
    head = cpio(files)
    if not initramfs:
        return head
    with open(initramfs, "rb") as f:
        return head + f.read()


def wrong_root(desc, out):
    """The verity descriptor desc with another root hash as out, its
    signature (desc.sig) kept as out.sig: it no longer checks out."""
    text = slurp(desc, "r")
    m = re.search(r"^root_hash=([0-9a-f]{64})$", text, re.M)
    if not m:
        raise SystemExit(f"{desc}: no root hash")
    with open(out, "w") as f:
        f.write(text.replace(m.group(0), f"root_hash={int(m.group(1), 16) ^ 1:064x}"))
    shutil.copyfile(desc + ".sig", out + ".sig")
    return out


def manifest(version="1.0"):
    """The update bundle's manifest as meta-rauc writes phone-bundle.bb's
    where the bootloader keeps the slot: compatible per machine, the verity
    format, its hook, the slot image as rootfs.img with the hook's two
    steps, the boot image as boot.img."""
    return (f"[update]\ncompatible=kario-{board()['machine']}\nversion={version}\n\n[bundle]\nformat=verity\n\n"
            "[hooks]\nfilename=verity-hook\n\n[image.rootfs]\nfilename=rootfs.img\nhooks=pre-install;post-install\n\n"
            "[image.boot]\nfilename=boot.img\n")


def said(log):
    """The console log's lines as qemu-console.py's text gives them: a
    console file's line (ota-test's say, a selftest's) as its text alone,
    the kernel's lines taken out of it."""
    r = subprocess.run([sys.executable, os.path.join(HERE, "qemu-console.py"), "text", log], capture_output=True)
    return r.stdout.decode(errors="replace").splitlines()


def reports(lines):
    """ota-test's reports among the lines (its report: booted=, primary=,
    good=, tries=, root=, ...), each as a dict."""
    return [dict(re.findall(r"(\w+)=(\S*)", ln[len(OTA):])) for ln in lines if ln.startswith(OTA + "booted=")]


def report_is(reps, **want):
    """Whether the last report says what want does."""
    return bool(reps) and all(reps[-1].get(k) == v for k, v in want.items())


class Avb:
    """avbtool and rauc from the build's native sysroot; openssl and
    mksquashfs the system's where it has them, else the sysroot's (whose
    openssl is a wrapper wanting the system's readlink and dirname)."""

    def __init__(self, sysroot, work):
        dirs = [os.path.join(sysroot, d) for d in ("usr/bin", "usr/sbin", "sbin", "bin")]
        self.env = dict(os.environ, PATH=os.pathsep.join([os.environ.get("PATH", "")] + dirs))
        self.tool = [sys.executable, os.path.join(sysroot, "usr/bin/avbtool")]
        self.rauc = os.path.join(sysroot, "usr/bin/rauc")
        self.openssl = shutil.which("openssl", path=self.env["PATH"]) or "openssl"
        self.work = work

    def run(self, *args):
        r = subprocess.run(self.tool + list(args), env=self.env, capture_output=True, text=True)
        if r.returncode:
            raise SystemExit(f"avbtool {args[0]}: {r.stderr.strip()}")
        return r.stdout

    def root(self, slot):
        """The root slot's hashtree descriptor as partition "system", from
        its data and verity descriptor (phone-avb.py's); its root digest
        must be the descriptor's root hash."""
        desc = dict(re.findall(r"^(\w+)=(\S*)$", slurp(slot + ".desc", "r"), re.M))
        data = os.path.join(self.work, "root.img")
        subprocess.run(["cp", "--sparse=always", "--reflink=auto", slot, data], check=True)
        os.truncate(data, int(desc["hash_offset"]))
        out = os.path.join(self.work, "root.vbmeta")
        self.run("add_hashtree_footer", "--image", data, "--partition_name", "system", "--hash_algorithm", "sha256",
                 "--block_size", "4096", "--salt", desc["salt"], "--do_not_generate_fec", "--do_not_append_vbmeta_image",
                 "--output_vbmeta_image", out)
        os.remove(data)
        if desc["root_hash"] not in self.run("info_image", "--image", out):
            raise SystemExit("the system hashtree descriptor's root digest is not the verity descriptor's root hash")
        return out

    def chained(self, name, boot, root, key, system_key, index, system_index=None, chain_key=None):
        """The chained pair as phone-avb.py makes it on the reference
        phones: vbmeta with boot's hash descriptor and a chain descriptor
        to vbmeta_system (chain_key's public half, system_key's unless
        given; location 1), signed by key with rollback index index;
        vbmeta_system with the root's hashtree descriptor, signed by
        system_key with system_index (index unless given).
        Returns both and their digest, as androidboot.vbmeta.digest gives
        it."""
        d = os.path.join(self.work, name)
        os.makedirs(d, exist_ok=True)
        img = os.path.join(d, "boot.footer")
        shutil.copyfile(boot, img)
        self.run("add_hash_footer", "--image", img, "--partition_name", "boot", "--hash_algorithm", "sha256",
                 "--dynamic_partition_size")
        # calculate_vbmeta_digest finds a chained image by its partition's
        # name beside vbmeta.
        vb, system, pub = (os.path.join(d, n) for n in ("vbmeta.img", "vbmeta_system.img", "system.avbpubkey"))
        self.run("make_vbmeta_image", "--output", system, "--key", system_key, "--algorithm", "SHA256_RSA4096",
                 "--rollback_index", str(index if system_index is None else system_index), "--padding_size", "4096",
                 "--include_descriptors_from_image", root)
        self.run("extract_public_key", "--key", chain_key or system_key, "--output", pub)
        self.run("make_vbmeta_image", "--output", vb, "--key", key, "--algorithm", "SHA256_RSA4096", "--rollback_index",
                 str(index), "--padding_size", "4096", "--include_descriptors_from_image", img,
                 "--chain_partition", f"vbmeta_system:1:{pub}")
        os.remove(img)
        digest = self.run("calculate_vbmeta_digest", "--image", vb, "--hash_algorithm", "sha256").strip()
        return vb, system, digest

    def key(self, name):
        out = os.path.join(self.work, name + ".pem")
        subprocess.run([self.openssl, "genrsa", "-out", out, "4096"], env=self.env, check=True, capture_output=True)
        return out

    def public(self, key):
        """key's public half in PEM, as ota-keys.sh writes avb-system.pub.pem."""
        out = key[:-len(".pem")] + ".pub.pem"
        subprocess.run([self.openssl, "rsa", "-in", key, "-pubout", "-out", out], env=self.env, check=True,
                       capture_output=True)
        return out

    def descriptor(self, desc, out, keys):
        """Another root's verity descriptor as out: desc with another root
        hash, signed as phone-verity.bbclass signs a root's (the
        development signing key in keys), so its signature checks out."""
        wrong_root(desc, out)
        r = subprocess.run([self.openssl, "cms", "-sign", "-binary", "-nosmimecap", "-md", "sha256", "-in", out,
                            "-outform", "DER", "-out", out + ".sig", "-signer", f"{keys}/dev.cert.pem",
                            "-inkey", f"{keys}/dev.key.pem"], env=self.env, capture_output=True, text=True)
        if r.returncode:
            raise SystemExit(f"openssl cms -sign: {r.stderr.strip()}")
        return out

    def bundle(self, out, slot, boot, keys):
        """An update bundle as phone-bundle.bb makes one for this disk's
        slots (manifest): the slot image as rootfs.img, its verity
        descriptor and phone-bundle's hook beside it, boot as boot.img;
        signed with the development update key in keys (rauc bundle)."""
        d = os.path.join(self.work, "bundle")
        shutil.rmtree(d, ignore_errors=True)
        os.makedirs(d)
        subprocess.run(["cp", "--sparse=always", "--reflink=auto", slot, os.path.join(d, "rootfs.img")], check=True)
        shutil.copyfile(boot, os.path.join(d, "boot.img"))
        for ext in (".desc", ".desc.sig"):
            shutil.copyfile(slot + ext, os.path.join(d, os.path.basename(slot) + ext))
        shutil.copyfile(HOOK, os.path.join(d, "verity-hook"))
        os.chmod(os.path.join(d, "verity-hook"), 0o755)
        with open(os.path.join(d, "manifest.raucm"), "w") as f:
            f.write(manifest())
        if os.path.exists(out):
            os.remove(out)
        r = subprocess.run([self.rauc, "bundle", f"--cert={keys}/dev.cert.pem", f"--key={keys}/dev.key.pem", d, out],
                           env=self.env, capture_output=True, text=True)
        shutil.rmtree(d)
        if r.returncode:
            raise SystemExit(f"rauc bundle: {r.stderr.strip()}")
        return out


class Disk:
    def __init__(self, path, spans):
        self.path = path
        self.spans = spans

    def write(self, name, data, fill=False):
        at, size = self.spans[name]
        if len(data) > size:
            raise SystemExit(f"{name}: {len(data)} bytes, the partition {size}")
        with open(self.path, "r+b") as f:
            f.seek(at)
            f.write(data)
            if fill:
                f.write(bytes(size - len(data)))

    def read(self, name, at, n):
        with open(self.path, "rb") as f:
            f.seek(self.spans[name][0] + at)
            return f.read(n)

    def misc(self, slots, command=b"", shipped=True):
        record = shipped_record() if shipped else bytes(16)
        self.write("misc", command.ljust(ABC_AT, b"\0") + abc(slots) + bytes(RECORD_AT - ABC_AT - 32) + record, fill=True)

    def slots(self):
        return abc_read(self.read("misc", ABC_AT, 32))

    def command(self):
        """misc's bootloader message's command."""
        return self.read("misc", 0, 32).rstrip(b"\0")

    def fastboot_next(self):
        self.write("misc", BOOTLOADER.ljust(32, b"\0"))

    def recovery_next(self):
        self.write("misc", RECOVERY.ljust(32, b"\0"))

    def frp(self, allow):
        """frp all zero but its last byte's lowest bit, the system's Allow
        OEM unlocking."""
        self.write("frp", bytes(self.spans["frp"][1] - 1) + bytes([1 if allow else 0]))

    def frp_bit(self):
        return self.read("frp", self.spans["frp"][1] - 1, 1)[0] & 1

    def marks(self):
        """Where the test leaves marks in userdata: its first, middle and
        last 4 KiB."""
        size = self.spans["userdata"][1]
        return (0, size // 2 // PAGE * PAGE, size - PAGE)

    def mark_metadata(self):
        self.write("metadata", META * (self.spans["metadata"][1] // PAGE))

    def metadata(self):
        """'marked' or 'zero' where all of metadata is, else 'other'."""
        got = self.read("metadata", 0, self.spans["metadata"][1])
        if got == META * (len(got) // PAGE):
            return "marked"
        return "zero" if got.count(0) == len(got) else "other"

    def digest(self, name):
        """The whole partition's sha256."""
        return hashlib.sha256(self.read(name, 0, self.spans[name][1])).digest()


def make_disk(out, ab_disk, slot, state=True):
    """The disk, in the board's (board(state)) order: the boot, vbmeta,
    misc, frp and metadata partitions empty, super with the slot image in
    system_a and system_b (phone-lpmake.py), the A/B disk's state (where
    the board has one) and data partitions. The spans name system_a and
    system_b too, where they are inside super."""
    have = qsuper.gpt_parts(ab_disk)
    sizes = []
    b = board(state)
    for name, role, _, _ in sku.plan(b):
        if role == "root":
            continue
        part = next((p for p in b["partitions"]["part"] if name.startswith(p["name"])), {})
        if name in FROM_AB:
            sizes.append((name, have[FROM_AB[name]][1]))
        else:
            sizes.append((name, part["size"]))
    spans = qsuper.gpt(out, sizes)
    tmp = out + ".super"
    where = lp.make(tmp, "super", SUPER, [("system_a", SLOT, slot), ("system_b", SLOT, slot)])
    for name, at in where.items():
        spans[name] = (spans["super"][0] + at, SLOT)
    with open(out, "r+b") as f, open(ab_disk, "rb") as ab, open(tmp, "rb") as s:
        qsuper.copy(s, 0, SUPER, f, spans["super"][0])
        for name, frm in FROM_AB.items():
            if name in spans:
                qsuper.copy(ab, have[frm][0], have[frm][1], f, spans[name][0])
    os.remove(tmp)
    return Disk(out, spans)


def qemu_conf(deploy):
    cf = configparser.ConfigParser(interpolation=None)
    path = os.path.join(deploy, "phone-image-qemuarm64.rootfs.qemuboot.conf")
    cf.read(path)
    c = dict(cf.items("config_bsp"))
    base = os.path.dirname(os.path.realpath(path))
    for k, v in c.items():
        if v == "." or v.startswith("../"):
            c[k] = os.path.normpath(os.path.join(base, v))
    return c


def clean(raw):
    """A console line without its colours and carriage returns."""
    return re.sub(r"\x1b\[[0-9;]*[A-Za-z]", "", raw.decode(errors="replace")).replace("\r", "")


class Run:
    """One boot: QEMU until it exits (a reset, a power-off), a line of the
    console matches stop (then QEMU is ended), or the time is up."""

    def __init__(self, qemu, log, stop=None, timeout=300):
        self.log = log
        self.lines = []
        self.how = "timeout"
        start = time.monotonic()
        with open(log, "wb") as out:
            p = subprocess.Popen(qemu, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
            os.set_blocking(p.stdout.fileno(), False)
            buf = b""
            while True:
                chunk = p.stdout.read()
                if chunk:
                    out.write(chunk)
                    buf += chunk
                    *done, buf = buf.split(b"\n")
                    for raw in done:
                        line = clean(raw)
                        self.lines.append(line)
                        if stop and re.search(stop, line):
                            self.how = "stopped"
                            break
                if self.how == "stopped" or p.poll() is not None:
                    if self.how != "stopped":
                        self.how = "exited"
                    break
                if time.monotonic() - start > timeout:
                    break
                time.sleep(0.05)
            if p.poll() is None:
                p.send_signal(signal.SIGTERM)
                try:
                    p.wait(20)
                except subprocess.TimeoutExpired:
                    p.kill()
                    p.wait()
            rest = p.stdout.read() or b""
            p.stdout.close()
            out.write(rest)
            self.lines += [line.replace("\r", "") for line in rest.decode(errors="replace").split("\n")]
        self.secs = time.monotonic() - start

    def has(self, pattern):
        return any(re.search(pattern, line) for line in self.lines)

    def find(self, pattern):
        for line in self.lines:
            m = re.search(pattern, line)
            if m:
                return m
        return None


class Console(Run):
    """A boot the test talks to while it runs: QEMU in the background, its
    console read into lines (and the log) by a thread; end() as Run."""

    def __init__(self, qemu, log):
        self.log = log
        self.lines = []
        self.how = "running"
        self.start = time.monotonic()
        self.cond = threading.Condition()
        self.out = open(log, "wb")
        self.p = subprocess.Popen(qemu, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        self.reader = threading.Thread(target=self.read, daemon=True)
        self.reader.start()

    def read(self):
        buf = b""
        while True:
            chunk = self.p.stdout.read1(65536)
            if not chunk:
                break
            self.out.write(chunk)
            buf += chunk
            *done, buf = buf.split(b"\n")
            with self.cond:
                self.lines += [clean(raw) for raw in done]
                self.cond.notify_all()
        with self.cond:
            if buf:
                self.lines.append(clean(buf))
            self.cond.notify_all()

    def wait(self, pattern, timeout):
        """The first line matching pattern, waited for; None when QEMU
        ends or the time is up first."""
        deadline = time.monotonic() + timeout
        seen = 0
        with self.cond:
            while True:
                for line in self.lines[seen:]:
                    m = re.search(pattern, line)
                    if m:
                        return m
                seen = len(self.lines)
                left = deadline - time.monotonic()
                if left <= 0 or not self.reader.is_alive():
                    return None
                self.cond.wait(min(left, 1))

    def end(self, stop=None, timeout=120):
        deadline = time.monotonic() + timeout
        if stop and self.wait(stop, timeout):
            self.how = "stopped"
        else:
            try:
                self.p.wait(max(0, deadline - time.monotonic()))
                self.how = "exited"
            except subprocess.TimeoutExpired:
                self.how = "timeout"
        if self.p.poll() is None:
            self.p.send_signal(signal.SIGTERM)
            try:
                self.p.wait(20)
            except subprocess.TimeoutExpired:
                self.p.kill()
                self.p.wait()
        self.reader.join(10)
        self.p.stdout.close()
        self.out.close()
        self.secs = time.monotonic() - self.start
        return self


class FastbootError(Exception):
    pass


class Fastboot:
    """The host's side of fastboot over UDP (AOSP's fastboot/README.md, as
    U-Boot's net/fastboot_udp.c answers it): a query for the device's
    sequence number, an init, then each command in one packet and its
    answer read with an empty one. A packet whose answer does not come is
    sent again with the same number (the device sends its last answer
    again); answers to older packets are dropped."""
    ERROR, QUERY, INIT, FASTBOOT = 0, 1, 2, 3

    def __init__(self, port, host="127.0.0.1", wait=30, resend=0.5):
        self.addr = (host, port)
        self.wait = wait
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.sock.settimeout(resend)
        self.seq = 0
        try:
            self.seq = struct.unpack(">H", self.packet(self.QUERY, b"")[:2])[0]
            _, size = struct.unpack(">HH", self.packet(self.INIT, struct.pack(">HH", 1, 1024))[:4])
        except FastbootError:
            self.sock.close()
            raise
        self.chunk = size - 4

    def close(self):
        self.sock.close()

    def packet(self, kind, data, wait=None):
        seq = self.seq
        msg = struct.pack(">BBH", kind, 0, seq) + data
        wait = wait or self.wait
        deadline = time.monotonic() + wait
        while time.monotonic() < deadline:
            self.sock.sendto(msg, self.addr)
            try:
                got = self.sock.recv(65536)
                while len(got) < 4 or struct.unpack_from(">H", got, 2)[0] != seq:
                    got = self.sock.recv(65536)
            except (socket.timeout, ConnectionRefusedError):
                continue
            if kind != self.QUERY:
                self.seq = (seq + 1) & 0xffff
            if got[0] == self.ERROR:
                raise FastbootError(got[4:].decode(errors="replace"))
            return got[4:]
        raise FastbootError(f"no answer to packet {seq} in {wait} s")

    def command(self, cmd, wait=None):
        """(OKAY, FAIL or DATA, the rest of the answer)."""
        self.packet(self.FASTBOOT, cmd.encode(), wait)
        while True:
            ans = self.packet(self.FASTBOOT, b"", wait)
            tag = ans[:4].decode(errors="replace")
            if tag in ("OKAY", "FAIL", "DATA"):
                return tag, ans[4:].decode(errors="replace")
            if ans and tag != "INFO":
                raise FastbootError(f"{cmd}: answer {ans!r}")

    def download(self, data, wait=None):
        tag, text = self.command(f"download:{len(data):08x}", wait)
        if tag != "DATA":
            return tag, text
        for at in range(0, len(data), self.chunk):
            self.packet(self.FASTBOOT, data[at:at + self.chunk], wait)
        ans = self.packet(self.FASTBOOT, b"", wait)
        return ans[:4].decode(errors="replace"), ans[4:].decode(errors="replace")


def reboot(fb, cmd="reboot"):
    """A reboot's answer, None when the device reset before it came."""
    try:
        return fb.command(cmd, wait=10)
    except FastbootError:
        return None


def free_udp_port():
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


class Test:
    def __init__(self, deploy, slot, sysroot, keys, work, state=True):
        self.work = work
        self.deploy = deploy
        self.slot = slot
        self.keys = keys
        self.state = state
        os.makedirs(work, exist_ok=True)
        conf = qemu_conf(deploy)
        self.avb = Avb(sysroot, work)
        self.key = os.path.join(keys, "avb.key.pem")
        self.uboot = os.path.realpath(os.path.join(deploy, "u-boot.bin"))
        qemu = os.path.join(conf["staging_bindir_native"], conf.get("qb_system_name", "qemu-system-aarch64"))
        self.flash = os.path.join(work, "pflash1.img")
        disk = os.path.join(work, "uboot.img")
        self.port = free_udp_port()
        self.qemu = [qemu] + conf["qb_machine"].split() + conf["qb_cpu"].split() + conf["qb_smp"].split() + \
            conf["qb_mem"].split() + ["-nographic", "-no-reboot", "-bios", self.uboot,
                                      "-drive", f"if=pflash,format=raw,unit=1,file={self.flash}",
                                      "-drive", f"id=disk0,file={disk},if=none,format=raw",
                                      "-device", "virtio-blk-pci,drive=disk0",
                                      "-netdev", f"user,id=net0,hostfwd=udp:127.0.0.1:{self.port}-:{FASTBOOT_PORT}",
                                      "-device", "virtio-net-pci,netdev=net0"] + \
            " ".join(conf.get(k, "") for k in ("qb_rng", "qb_graphics", "qb_serial_opt", "qb_opt_append")).split()
        cmdline = " ".join(["console=ttyAMA0,115200", conf.get("qb_kernel_cmdline_append", "").strip()]).strip()
        kernel = slurp(os.path.realpath(os.path.join(deploy, "Image-qemuarm64.bin")))
        initramfs = os.path.realpath(os.path.join(deploy, "phone-initramfs-qemuarm64.cpio.gz"))
        say(f"disk: {disk}")
        self.ab_disk = os.path.realpath(os.path.join(deploy, "phone-image-qemuarm64.rootfs.wic"))
        self.disk = make_disk(disk, self.ab_disk, slot, state)
        # U-Boot trusts only Kario's AVB key; the system key is the one
        # vbmeta's chain descriptor names, which the initramfs checks
        # vbmeta_system with.
        self.system = self.avb.key("system")
        system_pub = self.avb.public(self.system)
        # Each boot image that starts the system carries the slot image's
        # descriptor (U-Boot boots a boot slot with its root slot) and
        # ip=dhcp, as runqemu adds it for QEMU's user network; badroot one
        # whose root hash its signature does not vouch for, otherroot
        # another root's, signed.
        desc = slot + ".desc"
        bad = wrong_root(desc, os.path.join(work, "badroot.desc"))
        another = self.avb.descriptor(desc, os.path.join(work, "otherroot.desc"), keys)
        self.boot = {}
        for name, d, extra in (("good", desc, f"ip=dhcp phone.selftest=1 phone.selftest-only={ONLY}"),
                               ("up", desc, "ip=dhcp phone.ota-test=report"),
                               ("install", desc, "ip=dhcp phone.ota-test=install-cli"),
                               ("reboot", desc, "ip=dhcp phone.ota-test=reboot-recovery"),
                               ("plain", desc, f"ip=dhcp {SERVICES}"),
                               ("badroot", bad, ""), ("otherroot", another, "")):
            path = os.path.join(work, name + ".bootimg")
            with open(path, "wb") as f:
                f.write(bootimg(kernel, ramdisk(initramfs, d, system_pub, state), f"{cmdline} {extra}".strip()))
            self.boot[name] = path
        self.boot["nostart"] = os.path.join(work, "nostart.bootimg")
        with open(self.boot["nostart"], "wb") as f:
            f.write(bootimg(refused_image(), ramdisk(None, state=state), cmdline))
        root = self.avb.root(slot)
        other = self.avb.key("other")
        # Each pair: (vbmeta, vbmeta_system, their digest).
        self.vb = {}
        for name, boot, key, index in (("good0", "good", self.key, 0), ("good3", "good", self.key, 3),
                                       ("good5", "good", self.key, 5), ("other", "good", other, 0),
                                       ("up0", "up", self.key, 0), ("up2", "up", self.key, 2),
                                       ("install", "install", self.key, 0), ("reboot", "reboot", self.key, 0),
                                       ("plain", "plain", self.key, 0), ("badroot", "badroot", self.key, 0),
                                       ("otherroot", "otherroot", self.key, 0), ("chain2", "good", self.key, 2),
                                       ("chain6", "good", self.key, 6), ("nostart", "nostart", self.key, 0)):
            self.vb[name] = self.avb.chained(name, self.boot[boot], root, key, self.system, index)
        self.vb["chain-low"] = self.avb.chained("chain-low", self.boot["good"], root, self.key, self.system, 6, 5)
        self.vb["chain-other"] = self.avb.chained("chain-other", self.boot["good"], root, self.key, other, 2,
                                                  chain_key=self.system)
        self.runs = 0
        self.failed = []

    def setup(self, slots, boot=("good", "good"), vbmeta=("good0", "good0"), unlocked=False, rollback=(),
              fastboot=False, frp=False, shipped=True):
        # The initramfs counts boots of a slot marked successful towards
        # rescue mode in the state partition, and only a boot that comes
        # up healthy takes the count away: each case starts from none.
        if self.state:
            self.back("state")
        self.disk.mark_metadata()
        for s, b, v in zip("ab", boot, vbmeta):
            self.disk.write(f"boot_{s}", slurp(self.boot[b]), fill=True)
            self.pair(s, v)
        self.disk.misc(slots, BOOTLOADER if fastboot else b"", shipped)
        self.disk.frp(frp)
        pflash(self.flash, store(unlocked, rollback))

    def nostate(self):
        """The disk as qemu-rescueerase.sh copies it before each boot: locked,
        both slots marked successful (U-Boot counts no tries of slot a),
        each with the plain boot image and its pair; QEMU's arguments into
        qemu.args. The fastboot port is left out: no boot there speaks
        fastboot, and the port found free now may be taken by then."""
        self.setup([(15, 7, 1), (14, 7, 1)], boot=("plain", "plain"), vbmeta=("plain", "plain"))
        with open(os.path.join(self.work, "qemu.args"), "w") as f:
            f.write("".join(("user,id=net0" if a.startswith("user,id=net0,") else a) + "\n" for a in self.qemu))

    def pair(self, slot, name):
        """The pair name into slot's vbmeta and vbmeta_system partitions."""
        vb, system, _ = self.vb[name]
        self.disk.write(f"vbmeta_{slot}", slurp(vb), fill=True)
        self.disk.write(f"vbmeta_system_{slot}", slurp(system), fill=True)

    def run(self, case, stop=None, timeout=300):
        self.runs += 1
        r = Run(self.qemu, os.path.join(self.work, f"{case}-{self.runs}.log"), stop, timeout)
        self.show(case, r)
        return r

    def show(self, case, r):
        say(f"  run {self.runs} ({case}): {r.how} after {r.secs:.0f} s, {r.log}")
        for line in r.lines:
            m = re.search(r"PHONE-FILE ota-test\.txt [0-9]+ [0-9a-f]{8} (" + OTA + ".*)", line)
            if m:
                say(f"    {m.group(1)}")
            elif line.startswith(("kario_boot:", "kario_fastboot:", "ANDROID:", "Starting kernel", "resetting",
                                  "poweroff")) or "Kernel panic" in line or \
                    re.search(r"phone-initramfs: (command line:|slot [ab]|rescue mode: )|reboot: (Restarting|Power down)", line):
                say(f"    {line}")

    def root(self, r, slot):
        """Whether the initramfs opened slot's root slot, verified."""
        return r.has(rf"phone-initramfs: slot {slot} \(/dev/dm-[0-9]+, verified\)")

    def selftest(self, r):
        """The selftest's result line in run r's console (its results.txt),
        else ""."""
        files = r.log[:-len(".log")] + "-files"
        subprocess.run([sys.executable, os.path.join(HERE, "qemu-console.py"), "files", r.log, files],
                       capture_output=True)
        try:
            return next((ln for ln in slurp(os.path.join(files, "results.txt"), "r").splitlines()
                         if ln.startswith("PHONE-SELFTEST-RESULT: ")), "")
        except OSError:
            return ""

    def fastboot(self, case, act, stop=None, timeout=180):
        """A boot into fastboot (misc says bootonce-bootloader): act(fb)
        talks to U-Boot once it listens, then the boot goes on until QEMU
        exits (a reboot) or a line matches stop. Returns the console and
        why the talk broke off (None when it did not)."""
        self.runs += 1
        log = os.path.join(self.work, f"{case}-{self.runs}.log")
        c = Console(self.qemu, log)
        err = "U-Boot did not listen for fastboot"
        m = c.wait(r"^kario_fastboot: listening|^kario_boot: slot ", 120)
        if m and m.group(0).startswith("kario_fastboot"):
            err = None
            fb = None
            try:
                fb = Fastboot(self.port)
                act(fb)
            except FastbootError as e:
                err = str(e)
            finally:
                if fb:
                    fb.close()
        c.end(stop, timeout if err is None else 5)
        self.show(case, c)
        if err:
            say(f"    fastboot: {err}")
        return c, err

    def ask(self, fb, answers, cmd, key=None, wait=None, data=None):
        """A command's answer kept under key (the command), and shown."""
        a = fb.download(data, wait) if data is not None else fb.command(cmd, wait)
        answers[key or cmd] = a
        say(f"    fastboot {cmd}: {a[0]} {a[1]}")
        return a

    def mark_userdata(self):
        with open(self.disk.path, "r+b") as f:
            for at in self.disk.marks():
                f.seek(self.disk.spans["userdata"][0] + at)
                f.write(MARK)

    def userdata(self):
        """'marked' or 'zero' where all the marks are, else 'other'."""
        got = {self.disk.read("userdata", at, PAGE) for at in self.disk.marks()}
        if got == {MARK}:
            return "marked"
        return "zero" if got == {bytes(PAGE)} else "other"

    def wipes(self, r):
        """What fastboot said it wiped in run r, in its order: (name, MiB)."""
        found = (re.match(r"kario_fastboot: wiping (\S+) \(([0-9]+) MiB\)", line) for line in r.lines)
        return [(m.group(1), int(m.group(2))) for m in found if m]

    def whole_wipe(self):
        """The wipe of a change of the lock state: userdata, then metadata,
        each all of it."""
        return [(name, self.disk.spans[name][1] // MIB) for name in ("userdata", "metadata")]

    def back(self, name):
        """A partition copied from the build's disk (state, userdata) as
        that has it, zeros included, after a case changed it."""
        at, size = qsuper.gpt_parts(self.ab_disk)[FROM_AB[name]]
        with open(self.ab_disk, "rb") as src, open(self.disk.path, "r+b") as dst:
            src.seek(at)
            dst.seek(self.disk.spans[name][0])
            while size:
                chunk = src.read(min(size, 4 * MIB))
                if not chunk:
                    break
                dst.write(chunk)
                size -= len(chunk)

    def unchanged(self):
        """What the locked device's fastboot must not change, hashed."""
        h = hashlib.sha256()
        for name, n in (("boot_a", 2 * PAGE), ("boot_b", 2 * PAGE), ("vbmeta_a", VBMETA), ("vbmeta_b", VBMETA),
                        ("vbmeta_system_a", VBMETA), ("vbmeta_system_b", VBMETA), ("frp", MIB), ("state", MIB),
                        ("metadata", METADATA)):
            h.update(self.disk.read(name, 0, n))
        h.update(self.disk.read("misc", ABC_AT, RECORD_AT + 16 - ABC_AT))
        for copy in pflash_copies(self.flash):
            h.update(copy)
        return h.hexdigest()

    def check(self, case, conds):
        bad = [why for ok, why in conds if not ok]
        if bad:
            self.failed.append(case)
            say(f"PHONE-UBOOT: {case}: FAIL ({'; '.join(bad)})")
        else:
            say(f"PHONE-UBOOT: {case}: PASS")

    def words(self, r, slot, color, digest):
        return r.has(rf"phone-initramfs: command line:.* androidboot\.slot_suffix=_{slot} "
                     rf"androidboot\.verifiedbootstate={color} androidboot\.vbmeta\.digest={digest}(\s|$)")

    def vouched(self, r, slot, index):
        """Whether the initramfs found slot's pair (both with index) the one
        U-Boot verified, vouching for the root slot (slot-avb's avb_chain)."""
        return r.has(rf"phone-initramfs: slot {slot}: vbmeta signed with Kario's AVB key, rollback index {index}, "
                     rf"vbmeta_system with Kario's system AVB key, rollback index {index}, system as its verity "
                     r"descriptor, the vbmeta digest the bootloader verified")

    def good(self):
        # The system's ota-test reports once phone-ota-good marked the slot
        # (rauc status mark-good, through rauc-bootctl), then powers off: a
        # selftest boot never gets there (multi-user.target waits for the
        # selftest, which powers off at its end).
        self.setup([(15, 7, 0), (14, 7, 1)], boot=("up", "good"), vbmeta=("up2", "good0"))
        r1 = self.run("good", timeout=900)
        reps = reports(said(r1.log))
        st1, s1 = pflash_read(self.flash), self.disk.slots()
        r2 = self.run("good", stop=r"^Starting kernel")
        st2 = pflash_read(self.flash)
        self.check("good", [
            (r1.has(r"^kario_boot: slot a \(on trial\)"), "slot a not chosen on trial"),
            (r1.has(r"^kario_boot: slot a: verified"), "slot a not verified"),
            (r1.has(r"^kario_boot: boot state green"), "not green"),
            (r1.has(r"^kario_boot: rollback indexes kept") and st1 == (False, [0, 0, 0, 0]),
             f"the trial boot changed the store: {st1}"),
            (self.words(r1, "a", "green", self.vb["up2"][2]), "the kernel's command line lacks the words or the digest"),
            (not r1.has(r"phone-initramfs: command line:.*kario\.factory=1"), "kario.factory=1 on a shipped device"),
            (self.vouched(r1, "a", 2), "the initramfs did not find slot a's pair the one U-Boot verified"),
            (self.root(r1, "a") and not self.root(r1, "b"), "the root slot is not slot a's"),
            (report_is(reps, booted="a", primary="a", good="a", root="/dev/mapper/root_a:ro"),
             f"ota-test's report: {reps}"),
            (s1 and s1[0][:3] == (15, 1, 1) and s1[1][:3] == (14, 7, 1),
             f"misc after the system came up (slot a successful, one try): {s1}"),
            (r2.has(r"^kario_boot: slot a \(successful\)"), "slot a marked successful not taken as such"),
            (r2.has(r"^kario_boot: rollback index 0: 0 -> 2") and r2.has(r"^kario_boot: rollback index 1: 0 -> 2") and
             st2 == (False, [2, 2, 0, 0]), f"the successful slot's boot did not raise both indexes to 2: the store holds {st2}"),
        ])

    def boot_changed(self):
        self.setup([(15, 7, 1), (14, 7, 1)])
        self.disk.write("boot_a", self.flip(self.disk.read("boot_a", 0, 2 * PAGE), PAGE + 100))
        r1 = self.run("boot-changed")
        after = self.disk.slots()
        r2 = self.run("boot-changed", timeout=900)
        result = self.selftest(r2)
        self.check("boot-changed", [
            (r1.has(r"^kario_boot: slot a: ERROR_VERIFICATION"), "the changed boot image was not caught"),
            (r1.has(r"^kario_boot: slot a refused, marked unbootable: resetting into slot b"), "slot a was not refused"),
            (r1.how == "exited" and not r1.has(r"^Starting kernel"), "a kernel was started"),
            (after and after[0][:3] == (0, 0, 0), f"misc's slot a after the refusal: {after}"),
            (r2.has(r"^kario_boot: slot b \(successful\)") and r2.has(r"^kario_boot: boot state green"),
             "the next boot did not start slot b, green"),
            (self.words(r2, "b", "green", self.vb["good0"][2]), "the kernel's command line lacks slot b's words"),
            (self.root(r2, "b") and not self.root(r2, "a"), "the root slot is not slot b's"),
            (result.startswith("PHONE-SELFTEST-RESULT: PASS"), f"selftest: {result.strip() or 'no result'}"),
        ])

    def flip(self, b, at):
        b = bytearray(b)
        b[at] ^= 0xff
        return bytes(b)

    def key_locked(self):
        self.setup([(15, 7, 1), (14, 7, 1)], vbmeta=("other", "good0"))
        r = self.run("key-locked")
        after = self.disk.slots()
        self.check("key-locked", [
            (r.has(r"^kario_boot: slot a: ERROR_PUBLIC_KEY_REJECTED"), "the other key was not rejected"),
            (r.has(r"^kario_boot: slot a refused, marked unbootable"), "slot a was not refused"),
            (not r.has(r"^Starting kernel"), "a kernel was started"),
            (after and after[0][:3] == (0, 0, 0), f"misc's slot a after the refusal: {after}"),
        ])

    def key_unlocked(self):
        self.setup([(15, 7, 1), (14, 7, 1)], vbmeta=("other", "good0"), unlocked=True)
        r = self.run("key-unlocked", stop=r"phone-initramfs: command line", timeout=600)
        after = self.disk.slots()
        self.check("key-unlocked", [
            (r.has(r"^kario_boot: store: unlocked"), "the store did not read unlocked"),
            (r.has(r"^kario_boot: slot a: ERROR_PUBLIC_KEY_REJECTED"), "libavb's verdict not shown"),
            (r.has(r"^kario_boot: boot state orange"), "not orange"),
            (r.has(r"^kario_boot: the bootloader is unlocked, the system cannot be trusted: booting in 10 s"),
             "no 10 s warning"),
            (r.has(r"^kario_boot: rollback indexes kept"), "an index changed while unlocked"),
            (self.words(r, "a", "orange", self.vb["other"][2]), "the kernel's command line lacks the words or the digest"),
            (after and after[0][:3] == (15, 7, 1), f"misc's slot a changed: {after}"),
        ])

    def refused_root(self, r, slot):
        """Whether the initramfs refused slot's root slot and rebooted for
        U-Boot to count the try."""
        return (r.has(rf"phone-initramfs: slot {slot}: the verity descriptor's signature does not check out") and
                r.has(rf"phone-initramfs: slot {slot} does not start: rebooting in 10 s") and r.how == "exited" and
                not self.root(r, slot))

    def tries(self):
        self.setup([(14, 7, 1), (15, 2, 0)], boot=("good", "badroot"), vbmeta=("good0", "badroot"))
        r1 = self.run("tries", timeout=600)
        s1 = self.disk.slots()
        r2 = self.run("tries", timeout=600)
        s2 = self.disk.slots()
        r3 = self.run("tries", stop=r"phone-initramfs: slot [ab] \(/dev/", timeout=600)
        self.check("tries", [
            (r1.has(r"^kario_boot: slot b \(on trial\)") and self.words(r1, "b", "green", self.vb["badroot"][2]),
             "the first boot did not start slot b's kernel"),
            (self.refused_root(r1, "b"), "the first boot did not refuse slot b's root slot and reboot"),
            (s1 and s1[1][:3] == (15, 1, 0), f"misc after the first boot: {s1}"),
            (r2.has(r"^kario_boot: slot b \(on trial\)") and self.refused_root(r2, "b"),
             "the second boot did not try slot b, its root slot refused"),
            (s2 and s2[1][:3] == (15, 0, 0), f"misc after the second boot: {s2}"),
            (r3.has(r"^kario_boot: slot a \(successful\)") and r3.has(r"^kario_boot: boot state green"),
             "the third boot did not fall back to slot a"),
            (self.words(r3, "a", "green", self.vb["good0"][2]) and self.root(r3, "a"),
             "the third boot's words or root slot are not slot a's"),
        ])

    def rollback(self):
        self.setup([(15, 7, 1), (14, 7, 1)], vbmeta=("good3", "good5"), rollback=(5, 5))
        r1 = self.run("rollback")
        r2 = self.run("rollback", stop=r"^Starting kernel")
        st = pflash_read(self.flash)
        self.check("rollback", [
            (r1.has(r"^kario_boot: store: locked, rollback indexes 5 5 0 0"), "the store's indexes 5 not read"),
            (r1.has(r"^kario_boot: slot a: ERROR_ROLLBACK_INDEX"), "index 3 below 5 was not caught"),
            (r1.has(r"^kario_boot: slot a refused, marked unbootable") and not r1.has(r"^Starting kernel"),
             "slot a was not refused"),
            (r2.has(r"^kario_boot: slot b: verified") and r2.has(r"^kario_boot: rollback indexes kept"),
             "slot b with index 5 did not boot, the indexes kept"),
            (st == (False, [5, 5, 0, 0]), f"the store holds {st}"),
        ])

    def store_cut(self):
        self.setup([(15, 7, 1), (14, 7, 1)], vbmeta=("chain6", "good5"), rollback=(5, 5))
        before = pflash_copies(self.flash)
        r1 = self.run("store-cut", stop=r"^Starting kernel")
        wrote = [i for i, (b, a) in enumerate(zip(before, pflash_copies(self.flash))) if b != a]
        for i in wrote:
            pflash_erase(self.flash, i)
        r2 = self.run("store-cut", stop=r"^Starting kernel")
        after = pflash_copies(self.flash)
        raised = (r"^kario_boot: rollback index 0: 5 -> 6", r"^kario_boot: rollback index 1: 5 -> 6")
        self.check("store-cut", [
            (r1.has(r"^kario_boot: store: locked, rollback indexes 5 5 0 0"), "the store's indexes 5 not read"),
            (all(r1.has(p) for p in raised), "the first boot did not raise both indexes to 6"),
            (wrote == [1], f"the first boot wrote over copies {wrote} of the store, not copy 1 alone"),
            (r2.has(rf"^kario_boot: store: locked, rollback indexes 5 5 0 0 \(record 1 at 0x{0x04000000 + STORE_AT:x}\)$"),
             "after the cut the boot did not read copy 0's indexes 5"),
            (all(r2.has(p) for p in raised), "the boot after the cut did not raise both indexes to 6 again"),
            (after[0] == before[0], f"copy 0, the record read, was written over: {store_read(after[0])}"),
            (store_read(after[1]) == (2, False, [6, 6, 0, 0]),
             f"copy 1 after the boot after the cut: {store_read(after[1])}"),
        ])

    def install(self):
        # The U-Boot build's RAUC has no vbmeta slots (its overlay sets no
        # PHONE_VBMETA_SLOTS): slot b's pair is the update's from the start,
        # as an update with them would write it.
        self.setup([(15, 7, 1), (14, 7, 1)], boot=("install", "good"), vbmeta=("install", "up0"))
        self.disk.write("system_b", bytes(MIB))
        www = os.path.join(self.work, "www")
        os.makedirs(www, exist_ok=True)
        self.avb.bundle(os.path.join(www, "phone.raucb"), self.slot, self.boot["up"], self.keys)
        with open(os.path.join(self.work, "ota-www.log"), "wb") as log:
            srv = subprocess.Popen([sys.executable, os.path.join(HERE, "ota-www.py"), str(OTA_PORT), www],
                                   stdout=log, stderr=subprocess.STDOUT)
            try:
                r1 = self.run("install", timeout=900)
            finally:
                srv.terminate()
                srv.wait()
        lines = said(r1.log)
        reps = reports(lines)
        s1 = self.disk.slots()
        boot_b = self.disk.read("boot_b", 0, os.path.getsize(self.boot["up"]))
        with open(self.slot, "rb") as f:
            head = f.read(MIB)
        root_b = self.disk.read("system_b", 0, MIB)
        r2 = self.run("install", timeout=900)
        reps2 = reports(said(r2.log))
        s2 = self.disk.slots()
        self.disk.write("system_b", head)
        self.check("install", [
            (OTA + "installed" in lines, f"the install: {[ln for ln in lines if 'FAIL' in ln]}"),
            (report_is(reps[-1:], booted="a", primary="b", good="a"), f"the boot state after the install: {reps}"),
            (s1 and s1[0][:3] == (14, 7, 1) and s1[1][:3] == (15, 6, 0), f"misc after the install: {s1}"),
            (boot_b == slurp(self.boot["up"]), "RAUC did not write boot_b"),
            (root_b == head, "RAUC did not write system_b"),
            (r2.has(r"^kario_boot: slot b \(on trial\)") and r2.has(r"^kario_boot: boot state green"),
             "the next boot did not start slot b on trial, green"),
            (self.words(r2, "b", "green", self.vb["up0"][2]), "the kernel's command line lacks slot b's words"),
            (self.root(r2, "b") and not self.root(r2, "a"), "the root slot is not slot b's"),
            (report_is(reps2, booted="b", primary="b", good="b", root="/dev/mapper/root_b:ro"),
             f"the new system's boot state: {reps2}"),
            (s2 and s2[1][:3] == (15, 1, 1) and s2[0][:3] == (14, 7, 1), f"misc after the new system came up: {s2}"),
        ])

    def write_super(self, parts):
        """super as phone-lpmake.py makes it of parts, every byte written
        (qsuper.copy leaves the old bytes where the new are zero)."""
        tmp = os.path.join(self.work, "super.img")
        where = lp.make(tmp, "super", SUPER, parts)
        with open(tmp, "rb") as s, open(self.disk.path, "r+b") as f:
            f.seek(self.disk.spans["super"][0])
            shutil.copyfileobj(s, f, 16 * MIB)
        os.remove(tmp)
        return where

    def metadata_copies(self):
        """super's metadata area, and what slot a's and b's copies say
        (phone-lpmake.py's read, as slot-super reads them)."""
        raw = self.disk.read("super", 0, sku.SUPER_FIRST)
        tmp = os.path.join(self.work, "super-meta.img")
        with open(tmp, "wb") as f:
            f.write(raw)
        meta = [lp.read(tmp, slot) for slot in (0, 1)]
        os.remove(tmp)
        return raw, meta

    def install_grow(self):
        size = os.path.getsize(self.slot)
        whole = -(-size // MIB) * MIB
        small = max(MIB, whole // 2 // MIB * MIB)
        after = MIB if whole + MIB <= SLOT else 0
        parts = [("system_a", whole, self.slot), ("system_b", small, None)] + ([("scratch", after, None)] if after else [])
        where = self.write_super(parts)
        self.setup([(15, 7, 1), (14, 7, 1)], boot=("install", "good"), vbmeta=("install", "up0"))
        raw0, meta0 = self.metadata_copies()
        www = os.path.join(self.work, "www")
        os.makedirs(www, exist_ok=True)
        self.avb.bundle(os.path.join(www, "phone.raucb"), self.slot, self.boot["up"], self.keys)
        with open(os.path.join(self.work, "ota-www.log"), "wb") as log:
            srv = subprocess.Popen([sys.executable, os.path.join(HERE, "ota-www.py"), str(OTA_PORT), www],
                                   stdout=log, stderr=subprocess.STDOUT)
            try:
                r1 = self.run("install-grow", timeout=900)
            finally:
                srv.terminate()
                srv.wait()
        lines = said(r1.log)
        raw1, meta1 = self.metadata_copies()
        offsets = lp.metadata_offsets(lp.METADATA_MAX, lp.SLOTS)
        slot_a = [raw[at:at + lp.METADATA_MAX] for raw in (raw0, raw1) for at in (offsets[0], offsets[2])]
        ext = {p["name"]: [(e["sectors"], e["target"]) for e in p["extents"]] for p in meta1[1]["partitions"]}
        new_at = where["scratch"] + after if after else where["system_b"] + small
        want = [(small // 512, where["system_b"] // 512), ((whole - small) // 512, new_at // 512)]
        if not after:
            want = [(whole // 512, where["system_b"] // 512)]
        # The image as RAUC wrote it, through slot b's extents as its copy
        # of the metadata now says.
        wrote = hashlib.sha256()
        left = size
        for sectors, target in ext.get("system_b", []):
            n = min(left, sectors * 512)
            with open(self.disk.path, "rb") as f:
                f.seek(self.disk.spans["super"][0] + target * 512)
                while n:
                    chunk = f.read(min(n, 16 * MIB))
                    wrote.update(chunk)
                    n -= len(chunk)
                    left -= len(chunk)
        image = hashlib.sha256()
        with open(self.slot, "rb") as f:
            while chunk := f.read(16 * MIB):
                image.update(chunk)
        r2 = self.run("install-grow", timeout=900)
        reps2 = reports(said(r2.log))
        self.write_super([("system_a", SLOT, self.slot), ("system_b", SLOT, self.slot)])
        self.check("install-grow", [
            (OTA + "installed" in lines, f"the install: {[ln for ln in lines if 'FAIL' in ln]}"),
            (ext.get("system_b") == want, f"system_b in slot b's copy: {ext.get('system_b')}, want {want}"),
            (ext.get("system_a") == [(whole // 512, where["system_a"] // 512)], f"system_a in slot b's copy: {ext.get('system_a')}"),
            (slot_a[:2] == slot_a[2:] and meta1[0] == meta0[0], "slot a's copies of the metadata changed"),
            (left == 0 and wrote.digest() == image.digest(), "system_b's extents do not hold the update's image"),
            (r2.has(r"^kario_boot: slot b \(on trial\)") and self.root(r2, "b") and not self.root(r2, "a"),
             "the next boot did not start slot b, its root slot b's, verified"),
            (report_is(reps2, booted="b", primary="b", good="b", root="/dev/mapper/root_b:ro"),
             f"the new system's boot state: {reps2}"),
        ])

    def no_slot(self):
        self.setup([(15, 7, 1), (14, 7, 1)], vbmeta=("other", "other"))
        r1 = self.run("no-slot")
        r2 = self.run("no-slot", timeout=120)
        after = self.disk.slots()
        r3 = self.run("no-slot", timeout=120)
        self.check("no-slot", [
            (r1.has(r"^kario_boot: slot a: ERROR_PUBLIC_KEY_REJECTED") and
             r1.has(r"^kario_boot: slot a refused, marked unbootable: resetting into slot b"), "slot a was not refused"),
            (r2.has(r"^kario_boot: slot b: ERROR_PUBLIC_KEY_REJECTED") and
             r2.has(r"^kario_boot: slot b refused, boot state red: no slot to boot, powering off in 30 s"),
             "slot b, the last, was not refused with the 30 s message"),
            (r2.has(r"^kario_boot: 1 s") and r2.has(r"^poweroff") and not r2.has(r"^resetting"),
             "no countdown to a power-off"),
            (r2.how == "exited" and r2.secs >= 30 and not r2.has(r"^Starting kernel"),
             f"the device did not stay off 30 s first ({r2.how} after {r2.secs:.0f} s)"),
            (after and [s[:3] for s in after] == [(0, 0, 0), (0, 0, 0)], f"misc after both were refused: {after}"),
            (r3.has(r"^kario_boot: no bootable slot: powering off in 30 s") and r3.has(r"^poweroff") and
             not r3.has(r"^resetting"), "the next power-on did not find no slot and power off"),
            (r3.how == "exited" and r3.secs >= 30 and not r3.has(r"^Starting kernel"),
             f"the next power-on: {r3.how} after {r3.secs:.0f} s"),
        ])

    def no_start(self):
        self.setup([(15, 7, 1), (14, 7, 1)], boot=("nostart", "good"), vbmeta=("nostart", "good0"))
        r1 = self.run("no-start")
        after = self.disk.slots()
        r2 = self.run("no-start", stop=r"phone-initramfs: slot [ab] \(/dev/", timeout=600)
        self.setup([(15, 7, 1), (14, 7, 1)], boot=("nostart", "nostart"), vbmeta=("nostart", "nostart"))
        r3 = self.run("no-start")
        r4 = self.run("no-start", timeout=120)
        both = self.disk.slots()
        self.check("no-start", [
            (r1.has(r"^kario_boot: slot a \(successful\)") and r1.has(r"^kario_boot: slot a: verified") and
             r1.has(r"^kario_boot: boot state green"), "slot a, successful, was not verified green"),
            (r1.has(r"^Bad Linux ARM64 Image magic"), "booti did not refuse the kernel"),
            (r1.has(r"^kario_boot: slot a's boot image did not start: taken as refused") and
             r1.has(r"^kario_boot: slot a refused, marked unbootable: resetting into slot b"), "slot a was not refused"),
            (r1.how == "exited" and not r1.has(r"^Starting kernel"), "a kernel was started"),
            (after and after[0][:3] == (0, 0, 0) and after[1][:3] == (14, 7, 1), f"misc after the refusal: {after}"),
            (r2.has(r"^kario_boot: slot b \(successful\)") and r2.has(r"^kario_boot: boot state green"),
             "the next boot did not start slot b, green"),
            (self.words(r2, "b", "green", self.vb["good0"][2]) and self.root(r2, "b") and not self.root(r2, "a"),
             "the next boot's words or root slot are not slot b's"),
            (r3.has(r"^kario_boot: slot a refused, marked unbootable: resetting into slot b"),
             "with both slots so, slot a was not refused"),
            (r4.has(r"^kario_boot: slot b's boot image did not start: taken as refused") and
             r4.has(r"^kario_boot: slot b refused, boot state red: no slot to boot, powering off in 30 s"),
             "slot b, the last, was not refused with the 30 s message"),
            (r4.has(r"^kario_boot: 1 s") and r4.has(r"^poweroff") and not r4.has(r"^resetting"),
             "no countdown to a power-off"),
            (r4.how == "exited" and r4.secs >= 30, f"the device did not stay off 30 s first ({r4.how} after {r4.secs:.0f} s)"),
            (both and [s[:3] for s in both] == [(0, 0, 0), (0, 0, 0)], f"misc after both were refused: {both}"),
        ])

    def recovery(self):
        self.setup([(15, 7, 1), (14, 7, 1)])
        self.disk.recovery_next()
        stop = r"phone-initramfs: (rescue mode: |slot [ab] \()"
        r1 = self.run("recovery", stop=stop, timeout=600)
        command = self.disk.read("misc", 0, 32).rstrip(b"\0")
        r2 = self.run("recovery", stop=stop, timeout=600)
        self.check("recovery", [
            (r1.has(r"^kario_boot: command line:.* kario\.rescue=1(\s|$)"), "U-Boot did not ask for rescue mode"),
            (command == b"", f"misc's command after the boot: {command!r}"),
            (r1.has(r"phone-initramfs: rescue mode: asked") and not self.root(r1, "a"),
             "the initramfs did not go into rescue mode"),
            (not r2.has(r"kario\.rescue=1") and self.root(r2, "a") and not r2.has(r"phone-initramfs: rescue mode: "),
             "the next boot did not start the system"),
        ])

    def reboot_recovery(self):
        self.setup([(15, 7, 1), (14, 7, 1)], boot=("reboot", "good"), vbmeta=("reboot", "good0"))
        stop = r"phone-initramfs: (rescue mode: |slot [ab] \()"
        s0 = self.disk.slots()
        r1 = self.run("reboot-recovery", timeout=900)
        s1, c1 = self.disk.slots(), self.disk.command()
        r2 = self.run("reboot-recovery", stop=stop, timeout=600)
        s2, c2 = self.disk.slots(), self.disk.command()
        r3 = self.run("reboot-recovery", stop=stop, timeout=600)
        s3 = self.disk.slots()
        # Developer mode and the trusted computer are in the data partition.
        self.back("userdata")
        self.check("reboot-recovery", self.asked_rescue(said(r1.log), (r1, r2, r3), (c1, c2), (s0, s1, s2, s3)))

    def asked_rescue(self, lines, runs, commands, slots):
        """reboot-recovery's checks: the system's boot (runs[0]; lines, its
        console files' lines), rescue mode, the boot after it; misc's
        command after the first two, the slots before the first and after
        each."""
        r1, r2, r3 = runs
        told = [ln for ln in lines if ln.startswith((OTA + "asking: ", OTA + "answer: ", OTA + "FAIL"))]
        answer = next((ln for ln in lines if ln.startswith(OTA + "answer: ")), "")
        return [
            (report_is(reports(lines), booted="a", primary="a", good="a"), f"the system's report: {reports(lines)}"),
            (OTA + "asking: phone-dev reboot recovery" in lines, f"phone-dev was not run: {told}"),
            (answer.startswith(OTA + "answer: restarting into recovery;") and
             "dev link: phone-bootctl: next boot: recovery;" in answer, f"the Shell's answer and log: {told}"),
            (r1.how == "exited" and r1.has(r"reboot: Restarting system with command 'recovery'$"),
             f"the system did not restart with the reason recovery ({r1.how})"),
            (commands[0] == RECOVERY, f"misc's command after the system's restart: {commands[0]!r}"),
            (r2.has(r"^kario_boot: command line:.* kario\.rescue=1(\s|$)"), "U-Boot did not ask for rescue mode"),
            (r2.has(r"phone-initramfs: rescue mode: asked") and not self.root(r2, "a"),
             "the initramfs did not go into rescue mode"),
            (commands[1] == b"", f"misc's command after rescue mode: {commands[1]!r}"),
            (not r3.has(r"kario\.rescue=1") and self.root(r3, "a") and not r3.has(r"phone-initramfs: rescue mode: "),
             "the boot after rescue mode did not start the system"),
            (slots[0] is not None and all(s == slots[0] for s in slots), f"the slots changed: {slots}"),
        ]

    def chain_good(self):
        self.setup([(15, 7, 1), (14, 7, 1)], vbmeta=("chain2", "chain2"))
        r = self.run("chain-good", stop=r"phone-initramfs: slot [ab] \(/dev/", timeout=600)
        st = pflash_read(self.flash)
        self.check("chain-good", [
            (r.has(r"^kario_boot: slot a: verified"), "slot a's chain not verified"),
            (r.has(r"^kario_boot: boot state green"), "not green"),
            (r.has(r"^kario_boot: rollback index 0: 0 -> 2") and r.has(r"^kario_boot: rollback index 1: 0 -> 2"),
             "vbmeta's and vbmeta_system's indexes were not raised to 2"),
            (st == (False, [2, 2, 0, 0]), f"the store holds {st}"),
            (self.words(r, "a", "green", self.vb["chain2"][2]), "the kernel's command line lacks the words or the chain's digest"),
            (self.vouched(r, "a", 2), "the initramfs did not find slot a's pair the one U-Boot verified"),
            (self.root(r, "a"), "the root slot is not slot a's"),
        ])

    def chain_tampered(self):
        self.setup([(15, 7, 1), (14, 7, 1)], vbmeta=("chain2", "chain2"))
        b = self.disk.read("vbmeta_system_a", 0, PAGE)
        # A byte of its descriptors, which its signature covers.
        self.disk.write("vbmeta_system_a", self.flip(b, 256 + int.from_bytes(b[12:20], "big") + 100))
        r1 = self.run("chain-tampered")
        after = self.disk.slots()
        r2 = self.run("chain-tampered", stop=r"^Starting kernel")
        self.check("chain-tampered", [
            (r1.has(r"^kario_boot: slot a: ERROR_VERIFICATION"), "the changed vbmeta_system was not caught"),
            (r1.has(r"^kario_boot: slot a refused, marked unbootable: resetting into slot b"), "slot a was not refused"),
            (not r1.has(r"^Starting kernel"), "a kernel was started"),
            (after and after[0][:3] == (0, 0, 0), f"misc's slot a after the refusal: {after}"),
            (r2.has(r"^kario_boot: slot b \(successful\)") and r2.has(r"^kario_boot: boot state green"),
             "the next boot did not start slot b, green"),
        ])

    def chain_key(self):
        self.setup([(15, 7, 1), (14, 7, 1)], vbmeta=("chain-other", "chain2"))
        r = self.run("chain-key")
        self.check("chain-key", [
            (r.has(r"^kario_boot: slot a: ERROR_PUBLIC_KEY_REJECTED"),
             "a vbmeta_system signed by another key than vbmeta's chain descriptor names was not rejected"),
            (r.has(r"^kario_boot: slot a refused, marked unbootable"), "slot a was not refused"),
            (not r.has(r"^Starting kernel"), "a kernel was started"),
        ])

    def chain_rollback(self):
        self.setup([(15, 7, 1), (14, 7, 1)], vbmeta=("chain-low", "chain6"), rollback=(6, 6))
        r1 = self.run("chain-rollback")
        r2 = self.run("chain-rollback", stop=r"^Starting kernel")
        st = pflash_read(self.flash)
        self.check("chain-rollback", [
            (r1.has(r"^kario_boot: store: locked, rollback indexes 6 6 0 0"), "the store's indexes not read"),
            (r1.has(r"^kario_boot: slot a: ERROR_ROLLBACK_INDEX"), "vbmeta_system's index 5 below the stored 6 was not caught"),
            (r1.has(r"^kario_boot: slot a refused, marked unbootable") and not r1.has(r"^Starting kernel"),
             "slot a was not refused"),
            (r2.has(r"^kario_boot: slot b: verified") and r2.has(r"^kario_boot: rollback indexes kept"),
             "slot b's pair with index 6 did not boot, the indexes kept"),
            (st == (False, [6, 6, 0, 0]), f"the store holds {st}"),
        ])

    def refused_pair(self, r, slot, why):
        """Whether U-Boot booted slot's pair, the initramfs refused the
        slot for why (a regular expression) after its descriptor's
        signature checked out, and rebooted without opening its root."""
        return (r.has(rf"^kario_boot: slot {slot}: verified") and
                not r.has(rf"phone-initramfs: slot {slot}: the verity descriptor's signature does not check out") and
                r.has(rf"phone-initramfs: slot {slot}: {why}") and
                r.has(rf"phone-initramfs: slot {slot} does not start: rebooting in 10 s") and r.how == "exited" and
                not self.root(r, slot))

    def chain_root(self):
        self.setup([(15, 7, 1), (14, 7, 1)], boot=("otherroot", "good"), vbmeta=("otherroot", "good0"))
        r1 = self.run("chain-root", timeout=600)
        after = self.disk.slots()
        r2 = self.run("chain-root", stop=r"phone-initramfs: slot [ab] \(/dev/", timeout=600)
        self.check("chain-root", [
            (r1.has(r"^kario_boot: boot state green") and self.words(r1, "a", "green", self.vb["otherroot"][2]),
             "U-Boot did not start slot a green with its pair's digest"),
            (self.refused_pair(r1, "a", "vbmeta_system: the hashtree descriptor of system is not the slot's verity descriptor"),
             "the root vbmeta_system does not vouch for was not refused"),
            (after and after[0][:3] == (14, 0, 0) and after[1][:3] == (15, 6, 1), f"misc after the refusal: {after}"),
            (r2.has(r"^kario_boot: slot b \(successful\)") and self.vouched(r2, "b", 0) and self.root(r2, "b"),
             "the next boot did not open slot b's root"),
        ])

    def chain_digest(self):
        self.setup([(15, 7, 1), (14, 7, 1)], vbmeta=("chain2", "chain2"))
        self.runs += 1
        c = Console(self.qemu, os.path.join(self.work, f"chain-digest-{self.runs}.log"))
        started = c.wait(r"^Starting kernel", 120)
        # The kernel takes seconds to reach the initramfs, which reads the
        # pair only then; U-Boot is done with it.
        if started:
            self.pair("a", "chain6")
        c.end(timeout=600)
        self.show("chain-digest", c)
        after = self.disk.slots()
        r2 = self.run("chain-digest", stop=r"phone-initramfs: slot [ab] \(/dev/", timeout=600)
        self.check("chain-digest", [
            (started and self.words(c, "a", "green", self.vb["chain2"][2]),
             "U-Boot did not start slot a with the digest of the pair it verified"),
            (self.refused_pair(c, "a", rf"the vbmeta digest {self.vb['chain6'][2]} is not the one the bootloader verified "
                                   rf"\({self.vb['chain2'][2]}\)"),
             "the pair written after U-Boot verified slot a's was not refused for its digest"),
            (after and after[0][:3] == (14, 0, 0) and after[1][:3] == (15, 6, 1), f"misc after the refusal: {after}"),
            (r2.has(r"^kario_boot: slot b \(successful\)") and self.vouched(r2, "b", 2) and self.root(r2, "b"),
             "the next boot did not open slot b's root"),
        ])

    def chain_fb_boot(self):
        self.setup([(15, 7, 1), (14, 7, 1)], vbmeta=("chain2", "chain2"), fastboot=True, unlocked=True)
        img = slurp(self.boot["good"])
        a = {}

        def act(fb):
            self.ask(fb, a, f"download:{len(img):08x}", "download", wait=60, data=img)
            self.ask(fb, a, "boot")

        c, err = self.fastboot("chain-fb-boot", act, timeout=600)
        after = self.disk.slots()
        r2 = self.run("chain-fb-boot", stop=r"phone-initramfs: slot [ab] \(/dev/", timeout=600)
        self.check("chain-fb-boot", [
            (err is None, f"fastboot broke off: {err}"),
            (a.get("download") == ("OKAY", "") and a.get("boot") == ("OKAY", ""),
             f"download and boot: {a.get('download')} {a.get('boot')}"),
            (c.has(r"^kario_fastboot: booting the downloaded image, boot state orange"), "not orange"),
            (c.has(r"phone-initramfs: command line:.* androidboot\.slot_suffix=_a androidboot\.verifiedbootstate=orange$"),
             "the kernel's command line is not the downloaded image's with U-Boot's words and no digest"),
            (c.has(r'phone-initramfs: slot a: the bootloader gave no vbmeta digest \(androidboot\.vbmeta\.digest=""\): '
                   r"it vouched for no vbmeta"), "the boot no vbmeta was verified for was not refused"),
            (c.has(r"phone-initramfs: slot a, marked successful: the bootloader verified no vbmeta \(started with fastboot "
                   r"boot\?\), the slots left as they are"), "the initramfs did not leave the slots as they are"),
            (c.has(r"phone-initramfs: slot a does not start: rebooting in 10 s") and c.how == "exited" and
             not self.root(c, "a"), "slot a's root was opened"),
            (after and [s[:3] for s in after] == [(15, 7, 1), (14, 7, 1)], f"misc after the refusal: {after}"),
            (r2.has(r"^kario_boot: slot a \(successful\)") and r2.has(r"^kario_boot: boot state orange") and
             self.vouched(r2, "a", 2) and self.root(r2, "a"), "the next boot did not open slot a's root"),
        ])

    def fb_locked(self):
        self.setup([(15, 7, 1), (14, 7, 1)], fastboot=True)
        self.mark_userdata()
        before = self.unchanged()
        a = {}
        state = {"getvar:unlocked": ("OKAY", "no"), "getvar:secure": ("OKAY", "yes"),
                 "getvar:current-slot": ("OKAY", "a"), "getvar:slot-count": ("OKAY", "2"),
                 "getvar:slot-successful:a": ("OKAY", "yes"), "getvar:slot-retry-count:b": ("OKAY", "7"),
                 "getvar:kario-shipped": ("OKAY", "yes"), "flashing get_unlock_ability": ("OKAY", "0")}
        refused = ("download:00001000", "flash:boot_a", "erase:userdata", "boot", "set_active:b", "continue",
                   "oem format", "oem run:reset", "getvar:all", "getvar:partition-size:userdata",
                   "getvar:max-download-size", "reboot-recovery", "flashing unlock_critical")

        def act(fb):
            for cmd in list(state) + list(refused):
                self.ask(fb, a, cmd, wait=10)
            a["reboot-bootloader"] = reboot(fb, "reboot-bootloader")

        c1, e1 = self.fastboot("fb-locked", act)
        after = self.unchanged()
        bcb = self.disk.command()
        c2, e2 = self.fastboot("fb-locked", lambda fb: reboot(fb))
        r3 = self.run("fb-locked", stop=r"^Starting kernel")
        self.check("fb-locked", [
            (e1 is None and e2 is None, f"fastboot broke off: {e1 or e2}"),
            (c1.has(r"^kario_fastboot: fastboot, locked"), "fastboot did not start locked"),
            *[(a.get(cmd) == want, f"{cmd}: {a.get(cmd)}") for cmd, want in state.items()],
            *[(a.get(cmd) == ("FAIL", LOCKED), f"{cmd} not refused: {a.get(cmd)}") for cmd in refused],
            (after == before, "the disk or the store changed"),
            (self.userdata() == "marked", "userdata changed"),
            (bcb == BOOTLOADER, f"reboot-bootloader left misc's command {bcb!r}"),
            (c2.has(r"^kario_fastboot: listening"), "the next boot did not come back to fastboot"),
            (r3.has(r"^kario_boot: slot a \(successful\)") and r3.has(r"^kario_boot: boot state green"),
             "the boot after fastboot was not slot a, green"),
            (self.disk.command() == b"", f"misc's command after: {self.disk.command()!r}"),
        ])

    def fb_unlock(self):
        self.setup([(15, 7, 1), (14, 7, 1)], fastboot=True)
        self.mark_userdata()
        a, b = {}, {}

        def refused(fb):
            for cmd in ("flashing get_unlock_ability", "flashing unlock", "getvar:unlocked"):
                self.ask(fb, a, cmd)
            reboot(fb)

        def unlock(fb):
            self.ask(fb, b, "flashing get_unlock_ability")
            self.ask(fb, b, "flashing unlock", wait=300)
            self.ask(fb, b, "getvar:unlocked")
            reboot(fb)

        state = self.disk.digest("state")
        c1, e1 = self.fastboot("fb-unlock", refused)
        st1, data1, meta1 = pflash_read(self.flash), self.userdata(), self.disk.metadata()
        self.disk.frp(True)
        self.disk.fastboot_next()
        c2, e2 = self.fastboot("fb-unlock", unlock, timeout=300)
        st2, data2, meta2 = pflash_read(self.flash), self.userdata(), self.disk.metadata()
        state2 = self.disk.digest("state")
        r3 = self.run("fb-unlock", stop=r"^Starting kernel")
        self.back("userdata")
        self.check("fb-unlock", [
            (e1 is None and e2 is None, f"fastboot broke off: {e1 or e2}"),
            (a.get("flashing get_unlock_ability") == ("OKAY", "0"), f"frp clear: {a.get('flashing get_unlock_ability')}"),
            (a.get("flashing unlock", ("",))[0] == "FAIL" and "not allowed" in a["flashing unlock"][1],
             f"unlock with frp's bit clear: {a.get('flashing unlock')}"),
            (a.get("getvar:unlocked") == ("OKAY", "no") and st1 == (False, [0, 0, 0, 0]),
             f"unlocked without frp's bit: {a.get('getvar:unlocked')}, store {st1}"),
            (data1 == "marked" and meta1 == "marked" and not self.wipes(c1),
             f"userdata {data1}, metadata {meta1} after the refused unlock, wiped {self.wipes(c1)}"),
            (b.get("flashing get_unlock_ability") == ("OKAY", "1"), f"frp set: {b.get('flashing get_unlock_ability')}"),
            (b.get("flashing unlock") == ("OKAY", ""), f"unlock: {b.get('flashing unlock')}"),
            (self.wipes(c2) == self.whole_wipe(), f"wiped {self.wipes(c2)}, not {self.whole_wipe()}"),
            (data2 == "zero" and meta2 == "zero", f"userdata {data2}, metadata {meta2} after the unlock"),
            (b.get("getvar:unlocked") == ("OKAY", "yes") and st2 == (True, [0, 0, 0, 0]),
             f"not unlocked: {b.get('getvar:unlocked')}, store {st2}"),
            (self.disk.frp_bit() == 1 and state2 == state, "frp or the state partition changed"),
            (r3.has(r"^kario_boot: store: unlocked") and r3.has(r"^kario_boot: boot state orange"),
             "the next boot not orange"),
            (r3.has(r"^kario_boot: the bootloader is unlocked, the system cannot be trusted: booting in 10 s"),
             "no 10 s warning"),
            (r3.has(r"^kario_boot: command line:.* androidboot\.verifiedbootstate=orange( |$)"),
             "the kernel's words not orange"),
        ])

    def fb_lock(self):
        self.setup([(15, 7, 1), (14, 7, 1)], fastboot=True, unlocked=True, frp=True)
        self.mark_userdata()
        state = self.disk.digest("state")
        vb = slurp(self.vb["good0"][0])
        # The disk's partition: the board's size up to a whole MiB (qemu-super.py's gpt).
        size = self.disk.spans["vbmeta_b"][1]
        misc = self.disk.spans["misc"][1]
        a, seen = {}, {}

        def act(fb):
            self.ask(fb, a, "getvar:unlocked", "unlocked")
            self.ask(fb, a, "getvar:partition-size:vbmeta_b")
            self.ask(fb, a, "erase:vbmeta_b")
            seen["erased"] = self.disk.read("vbmeta_b", 0, size)
            self.ask(fb, a, f"download:{len(vb):08x}", "download", data=vb)
            self.ask(fb, a, "flash:vbmeta_b")
            seen["flashed"] = self.disk.read("vbmeta_b", 0, len(vb))
            self.ask(fb, a, "set_active:b")
            seen["b"] = self.disk.slots()
            self.ask(fb, a, "set_active:_a")
            seen["a"] = self.disk.slots()
            self.ask(fb, a, "oem format")
            self.ask(fb, a, "getvar:kario-shipped", "shipped")
            self.ask(fb, a, "erase:misc")
            seen["misc"] = self.disk.read("misc", 0, misc)
            self.ask(fb, a, "getvar:kario-shipped", "unshipped")
            self.ask(fb, a, "erase:frp")
            seen["frp"] = self.disk.frp_bit()
            self.ask(fb, a, "flashing get_unlock_ability")
            seen["data"], seen["meta"] = self.userdata(), self.disk.metadata()
            self.ask(fb, a, "flashing lock", wait=300)
            self.ask(fb, a, "getvar:unlocked", "locked")
            reboot(fb)

        c1, e1 = self.fastboot("fb-lock", act, timeout=300)
        st, data, meta = pflash_read(self.flash), self.userdata(), self.disk.metadata()
        state2 = self.disk.digest("state")
        r2 = self.run("fb-lock", stop=r"^Starting kernel")
        slots = self.disk.slots()
        self.back("userdata")
        self.check("fb-lock", [
            (e1 is None, f"fastboot broke off: {e1}"),
            (a.get("unlocked") == ("OKAY", "yes"), f"getvar:unlocked: {a.get('unlocked')}"),
            (a.get("getvar:partition-size:vbmeta_b") == ("OKAY", f"0x{size:016x}"),
             f"partition-size: {a.get('getvar:partition-size:vbmeta_b')}, the disk's {size:#x}"),
            (a.get("erase:vbmeta_b") == ("OKAY", "") and seen.get("erased") == bytes(size), "erase did not zero it"),
            (a.get("download") == ("OKAY", "") and a.get("flash:vbmeta_b") == ("OKAY", "") and seen.get("flashed") == vb,
             f"download and flash: {a.get('download')} {a.get('flash:vbmeta_b')}"),
            (a.get("set_active:b") == ("OKAY", "") and seen.get("b") == [(14, 7, 1, 0), (15, 6, 1, 0)],
             f"set_active:b: {a.get('set_active:b')}, misc {seen.get('b')}"),
            (a.get("set_active:_a") == ("OKAY", "") and seen.get("a") == [(15, 6, 1, 0), (14, 6, 1, 0)],
             f"set_active:_a: {a.get('set_active:_a')}, misc {seen.get('a')}"),
            (a.get("oem format", ("",))[0] == "FAIL", f"a vendor oem command unlocked: {a.get('oem format')}"),
            (a.get("shipped") == ("OKAY", "yes") and a.get("erase:misc") == ("OKAY", "") and
             seen.get("misc") == bytes(misc) and a.get("unshipped") == ("OKAY", "no"),
             f"erase:misc: shipped {a.get('shipped')}, {a.get('erase:misc')}, then shipped {a.get('unshipped')}"),
            (a.get("erase:frp") == ("OKAY", "") and seen.get("frp") == 0 and
             a.get("flashing get_unlock_ability") == ("OKAY", "0"),
             f"erase:frp: {a.get('erase:frp')}, then unlock ability {a.get('flashing get_unlock_ability')}"),
            (seen.get("data") == "marked" and seen.get("meta") == "marked",
             f"before the lock: userdata {seen.get('data')}, metadata {seen.get('meta')}"),
            (a.get("flashing lock") == ("OKAY", "") and self.wipes(c1) == self.whole_wipe() and data == "zero" and
             meta == "zero", f"lock: {a.get('flashing lock')}, wiped {self.wipes(c1)}, userdata {data}, metadata {meta}"),
            (state2 == state, "the state partition changed"),
            (a.get("locked") == ("OKAY", "no") and st == (False, [0, 0, 0, 0]), f"not locked: {a.get('locked')}, store {st}"),
            (r2.has(r"^kario_boot: store: locked") and r2.has(r"^kario_boot: slot a \(on trial\)") and
             r2.has(r"^kario_boot: boot state green"), "the next boot not slot a on trial, locked, green"),
            (r2.has(r"^kario_boot: command line:.* kario\.factory=1"), "misc erased, but no kario.factory=1"),
            (slots == [(15, 6, 0, 0), (15, 7, 0, 0)],
             f"misc's slots after the next boot (made anew, slot a's try counted): {slots}"),
        ])

    def fb_ship(self):
        self.setup([(15, 7, 1), (14, 7, 1)], shipped=False)
        r1 = self.run("fb-ship", stop=r"^Starting kernel")
        self.disk.fastboot_next()
        a = {}

        def act(fb):
            self.ask(fb, a, "getvar:kario-shipped", "before")
            self.ask(fb, a, SHIP, "ship")
            self.ask(fb, a, "getvar:kario-shipped", "after")
            self.ask(fb, a, SHIP, "again")
            self.ask(fb, a, "oem kario-unship", "unship")
            self.ask(fb, a, "getvar:unlocked", "unlocked")
            reboot(fb)

        c2, e2 = self.fastboot("fb-ship", act)
        rec = self.disk.read("misc", RECORD_AT, 16)
        r3 = self.run("fb-ship", stop=r"^Starting kernel")
        self.check("fb-ship", [
            (r1.has(r"^kario_boot: command line:.* kario\.factory=1"), "not shipped, but no kario.factory=1"),
            (e2 is None, f"fastboot broke off: {e2}"),
            (a.get("unlocked") == ("OKAY", "no"), f"not locked: {a.get('unlocked')}"),
            (a.get("before") == ("OKAY", "no"), f"shipped before: {a.get('before')}"),
            (a.get("ship") == ("OKAY", "") and a.get("after") == ("OKAY", "yes"),
             f"{SHIP}: {a.get('ship')}, then {a.get('after')}"),
            (rec == shipped_record(), f"misc's record {rec.hex()}"),
            (a.get("again") == ("OKAY", ""), f"{SHIP} again: {a.get('again')}"),
            (a.get("unship") == ("FAIL", LOCKED), f"oem kario-unship: {a.get('unship')}"),
            (r3.has(r"^kario_boot: command line:") and not r3.has(r"kario\.factory=1"),
             "kario.factory=1 after the shipped flag"),
        ])

    def fb_boot(self):
        self.setup([(15, 7, 1), (14, 7, 1)], fastboot=True, unlocked=True)
        img = bootimg(arm64_image(), ramdisk(None), "console=ttyAMA0,115200")
        a = {}

        def act(fb):
            self.ask(fb, a, f"download:{len(img):08x}", "download", data=img)
            self.ask(fb, a, "boot")

        c, err = self.fastboot("fb-boot", act, stop=r"^Starting kernel")
        self.check("fb-boot", [
            (err is None, f"fastboot broke off: {err}"),
            (a.get("download") == ("OKAY", "") and a.get("boot") == ("OKAY", ""),
             f"download and boot: {a.get('download')} {a.get('boot')}"),
            (c.has(r"^kario_fastboot: booting the downloaded image, boot state orange"), "not orange"),
            (c.has(r"^kario_fastboot: the bootloader is unlocked, the system cannot be trusted: booting in 10 s"),
             "no 10 s warning"),
            (c.has(r"^kario_boot: command line: console=ttyAMA0,115200 androidboot\.slot_suffix=_a "
                   r"androidboot\.verifiedbootstate=orange$"), "the kernel's command line lacks the words"),
            (c.how == "stopped", f"no kernel started ({c.how})"),
        ])


CASES = ("good", "boot-changed", "key-locked", "key-unlocked", "tries", "rollback", "store-cut", "install", "install-grow", "no-slot",
         "no-start", "recovery", "reboot-recovery", "chain-good", "chain-tampered", "chain-key", "chain-rollback", "chain-root",
         "chain-digest", "chain-fb-boot", "fb-locked", "fb-unlock", "fb-lock", "fb-ship", "fb-boot")


def say(msg):
    print(msg, flush=True)


def main(argv):
    if argv == ["board"]:
        sys.stdout.write(sku.partitions_conf(board()))
    elif len(argv) >= 6 and argv[0] == "test":
        cases = argv[6:] or CASES
        unknown = [c for c in cases if c not in CASES]
        if unknown:
            sys.exit(f"no case {' '.join(unknown)}; the cases: {' '.join(CASES)}")
        t = Test(*argv[1:6])
        for c in cases:
            say(f"=== {c}")
            getattr(t, c.replace("-", "_"))()
        say(f"PHONE-UBOOT-RESULT: {'FAIL (' + ' '.join(t.failed) + ')' if t.failed else 'PASS'}")
        sys.exit(1 if t.failed else 0)
    elif len(argv) == 6 and argv[0] == "nostate":
        Test(*argv[1:6], state=False).nostate()
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    main(sys.argv[1:])
