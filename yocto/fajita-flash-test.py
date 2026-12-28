#!/usr/bin/env python3
"""Test yocto/fajita-flash.sh against a simulated OnePlus 6T: fastboot and
adb stand-ins keep its partitions as files and log every command.

backup copies the partitions through TWRP, or without it through the
build's own initramfs started once with phone.backup=read (backup-read
itself, under sh over the stand-in's partitions, its USB serial port a
pseudo-terminal): the same backup either way, nothing written to the
phone; nothing kept after a read short of its partition or differing from
the phone's SHA-256, or from a phone giving another serial number; nothing
booted on a phone that is not a 6T or from an image without the reader;
dtbo erased only where ABL refuses the image over it and the owner agrees.
It never replaces a backup; test and flash refuse a phone without a backup
that checks out (none, changed, another phone's, one without the phone's
own partitions, OnePlus's two copies of the modem's settings among them)
and touch nothing then; a backup taken by hand without
boot and dtbo, which the phone had lost, is taken with a warning;
restore-efs writes the IMEI and calibration partitions back.
A build whose rmtfs writes the modem's partitions (no -r in its unit's
drop-in) is flashed only with a whole copy of each in the backup (as big
as the phone's partition; a partition rmtfs serves and the board file does
not name counts too), or with --rmtfs-without-backup, which skips only
that; a read-only one as before; backup-check checks a backup against the
phone and writes nothing.
restore (report 011): the stand-in's ABL and OxygenOS keep restarting
after what restore did before (boot and dtbo, set_active, a fastboot -w
failing without mke2fs); restore now writes one OxygenOS package's five
images (built here with their vbmeta, as avbtool lays it out) to both
slots, the slot whose boot the backup shows ran the build last, an empty
ext4 to userdata (or only zeros at its start where the fstab says
formattable), and OxygenOS starts; it refuses without --stock, with an
image missing, of another build or without its hash tree, a vbmeta
describing another partition, an f2fs-only /data, or an ext4 needed and
no mke2fs, writing nothing, dry runs too, and never runs fastboot -w or
format.
test and flash refuse a boot image without phone-initramfs (the 6T's
until 2026-11-24, whose kernel mounted the bootloader's root=) or whose
ramdisk does not name its layout.
boot-with boots the build's boot image once with words appended to its
command line, and without those written -WORD (the soak's -phone.gui=1
phone.soak=140), the rest in the image's order, from a copy that differs
from the image only there, and writes nothing; it boots nothing without
a backup, with a word to add already in the command line or one to drop
not in it, a word both dropped and added, named twice, '-' or not a
printable ASCII word, with a
command line over the header's 511 bytes, a header of another version
or with an extra command line, another system's image, or where ABL
boots a slot marked unbootable. uboot-test boots Kario's U-Boot for the 6T
(u-boot-oneplus-fajita.img, or the image named) once and writes nothing,
not even the slots' attributes; it boots nothing without a backup, where
ABL boots a slot marked unbootable, or an image that is not that U-Boot
(another board name, a command line, another header version, a kernel
that is not gzip, another phone's device tree, over 64 MiB), dry runs
too. Every image goes in downloads of at
most 64M (fastboot -S, --chunk), which a phone dropping a 512M one
takes.
The partitions come from the board file (tools/sku.py partitions): in the
userdata layout flash writes boot and userdata, in the A/B layout boot,
system_a and system_b and erases userdata; each checks every partition's
size before it writes anything and refuses one too small or missing;
neither touches a partition the table keeps, nor one of the phone's own,
even when a table says to; with a super partition (dynamic partitions)
flash writes it whole, exactly its size, and both slots' boot, never a
logical partition by name, and test writes no super; a dry run lists
what it would write. flash
names the whole phone's test that comes next, and the system image it
writes is the chroot kit's root file system too
(tools/phone-chroot/unsparse.py).

    fajita-flash-test.py
"""
import gzip
import hashlib
import json
import os
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import time

HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPT = os.path.join(HERE, "fajita-flash.sh")
STOCKPY = os.path.join(HERE, "fajita-stock.py")
SKU = os.path.join(os.path.dirname(HERE), "tools", "sku.py")
UNSPARSE = os.path.join(os.path.dirname(HERE), "tools", "phone-chroot", "unsparse.py")
SBIN = os.pathsep.join((os.environ.get("PATH", ""), "/sbin", "/usr/sbin"))
# The computer's mke2fs, which restore's empty ext4 needs; without one
# those checks are skipped.
MKE2FS = shutil.which("mke2fs", path=SBIN)
SERIAL = "a1b2c3d4"
BYNAME = "/dev/block/bootdevice/by-name"
EFS = ["persist", "modemst1", "modemst2", "fsg", "fsc", "oem_dycnvbk", "oem_stanvbk"]
KEPT = ["vbmeta_a", "vbmeta_b", "misc", "modem_a", "modem_b", "vendor_a", "vendor_b", "frp"]
PARTS = EFS + ["boot_a", "boot_b", "dtbo_a", "dtbo_b", "system_a", "system_b", "userdata"] + KEPT
MIB = 1 << 20
# Each partition's contents on the stand-in.
PART_BYTES = 8192
# The phone's partition sizes, as its bootloader reports them; its own are
# as big as what they hold, so that a copy of one is whole.
SIZES = {**{p: 64 * MIB for p in PARTS}, **{p: PART_BYTES for p in EFS}, "system_a": 3072 * MIB, "system_b": 3072 * MIB,
         "userdata": 65536 * MIB}

# The stand-ins: one program, called as fastboot or adb. FAKE_USB_MAX: the
# phone's USB drops a download bigger than that, as a 6T's did with 512M
# of the userdata image; the stand-in counts a sparse image by the bytes
# it unpacks to.
#
# reboot runs ABL and OxygenOS as the stand-in sees them: a slot whose boot
# names an OxygenOS build (oxygenos-build=) starts only if its dtbo,
# vbmeta, system and vendor name the same, and userdata holds an ext4, or
# is empty and the fstab in vendor says formattable (fs_mgr makes /data
# itself then); otherwise it spends a try. Another system's boot image
# starts, but one saying kario-test=fails (a Kario build that does not
# come up) spends a try too. A slot not yet successful with
# no tries left is unbootable, and ABL goes on with the other bootable
# slot, or stays in fastboot when there is none. fastboot -w and format
# fail as Debian's platform-tools do, without a mke2fs of their own, after
# the erase (report 011).
#
# fastboot boot of an image whose command line has phone.backup=read
# starts backup mode (backup_mode below); one with OxygenOS's dtbo in the
# active slot, on a phone with abl-applies-dtbo, stays in fastboot mode, as
# a 6T's ABL did (39-oneplus-6t.md §5), and on a phone with hangs nothing
# answers at all. The phone's product (getvar product) is sdm845, or what
# its file product says.
FAKE = r'''#!/usr/bin/env python3
import glob, hashlib, json, os, re, select, shutil, struct, subprocess, sys, time
phone = os.environ["FAKE_PHONE"]
tool = os.path.basename(sys.argv[0])
args = sys.argv[1:]
if args[:1] != ["--backup-mode"]:
    with open(os.path.join(phone, "log"), "a") as f:
        f.write(tool + " " + " ".join(args) + "\n")
def rd(name):
    with open(os.path.join(phone, name), "rb") as f:
        return f.read()
def wr(name, data):
    with open(os.path.join(phone, name), "wb") as f:
        f.write(data)
mode = rd("mode").decode()
serial = rd("serial").decode()
if args[:1] == ["-s"]:
    if args[1] != serial:
        sys.exit(1)
    args = args[2:]
chunk = None
if args[:1] == ["-S"]:
    chunk = args[1]
    args = args[2:]
def nbytes(s):
    units = {"K": 1 << 10, "M": 1 << 20, "G": 1 << 30}
    return int(s[:-1]) * units[s[-1]] if s[-1] in units else int(s)
def image_size(path):
    with open(path, "rb") as f:
        head = f.read(28)
    if head[:4] == b"\x3a\xff\x26\xed":
        return struct.unpack_from("<I", head, 12)[0] * struct.unpack_from("<I", head, 16)[0]
    return os.path.getsize(path)
def part(path):
    return "parts/" + path.rsplit("/", 1)[1]
BUILD = re.compile(rb"oxygenos-build=([0-9.]+);")
DATA = re.compile(rb"\n/dev/block/\S*userdata[ \t]+/data[ \t]+\S+[ \t]+\S+[ \t]+(\S+)")
def has_ext4(data):
    if data[:4] != b"\x3a\xff\x26\xed":
        return data[1080:1082] == b"\x53\xef"
    head, chead, block, _, chunks = struct.unpack_from("<HHIII", data, 8)
    at, pos = head, 0
    for _ in range(chunks):
        kind, _, n, total = struct.unpack_from("<HHII", data, at)
        if kind == 0xCAC1 and pos <= 1080 < pos + n * block:
            return data[at + chead + 1080 - pos:at + chead + 1082 - pos] == b"\x53\xef"
        pos, at = pos + n * block, at + total
    return False
def starts(slot):
    builds = {m.group(1) if m else None for m in (BUILD.search(rd("parts/%s_%s" % (p, slot))) for p in ("boot", "dtbo", "vbmeta", "system", "vendor"))}
    if len(builds) != 1 or None in builds:
        return False
    data = rd("parts/userdata")
    lines = DATA.findall(rd("parts/vendor_" + slot))
    return has_ext4(data) or (not any(data[:4096]) and bool(lines) and all(b"formattable" in f.split(b",") for f in lines))
def abl():
    slots, active, booted = json.loads(rd("slots")), rd("active").decode(), "none"
    for _ in range(4 * 8):
        st = slots[active]
        boot = rd("parts/boot_" + active)
        m = BUILD.search(boot)
        if not st["unbootable"] and not m and b"kario-test=fails" not in boot:
            booted = "other " + active
            break
        if not st["successful"] and st["retry"] == 0:
            st["unbootable"] = True
        if st["unbootable"]:
            rest = [s for s in sorted(slots) if s != active and not slots[s]["unbootable"]]
            if not rest:
                break
            active = rest[0]
            continue
        if not st["successful"]:
            st["retry"] -= 1
        if starts(active):
            st["successful"] = True
            booted = "oxygenos %s %s" % (active, m.group(1).decode())
            break
        if st["successful"]:
            booted = "bootloop " + active
            break
    wr("slots", json.dumps(slots).encode())
    wr("active", active.encode())
    wr("booted", booted.encode())
    wr("mode", b"fastboot" if booted == "none" else b"android")
DTBO = bytes.fromhex("d7b7ab1e")
# Backup mode: backup-read sourced as phone-initramfs' /init sources it,
# with the phone's partitions and LUNs as /sys and /dev, its USB serial
# port (ttyGS0) a pseudo-terminal and the computer's another, what goes
# between them copied as the cable would; usb_acm makes the link udev
# would, from the gadget's product and serial number backup-read gives it;
# the restart into the bootloader (phone-rescue restart bootloader) puts
# the phone in fastboot mode. Files in the phone's directory:
# initramfs-serial, the androidboot.serialno= ABL appends instead of the
# phone's; fault, "<short|flip|flip-once> <partition>": the phone's reads
# of it stop short, or the bytes it sends differ in a bit from those it
# hashes (each time, or the first); modemmanager: an AT probe reaches the
# phone before the computer's first request.
SERVE = r"""
. "$FILES/slot-abl"
. "$ROOT/backup-read"
log() { echo "phone-initramfs: $*" >> "$FAKE_PHONE/kmsg"; }
usb_acm() {
	udc=a600000.usb
	echo "usb_acm $*" >> "$FAKE_PHONE/kmsg"
	ln -s "$(cat "$ROOT/computer")" "$PHONE_SERIAL_BY_ID/usb-Kario_$(echo "$2" | tr ' ' _)${4:+_$4}-if00"
}
backup_serve "$FAKE_PHONE/partitions.conf" "$ROOT/cmdline"
"""
DD = r"""#!/bin/sh
for a; do
	case $a in
	if=*) src=${a#if=} ;;
	esac
done
if [ -f "$FAKE_PHONE/fault" ] && [ "$(basename "$(readlink -f "$src")")" = "$(cut -d ' ' -f 2 "$FAKE_PHONE/fault")" ]; then
	n=$(cat "$FAKE_PHONE/fault-n" 2> /dev/null || echo 0)
	echo $((n + 1)) > "$FAKE_PHONE/fault-n"
	case $(cut -d ' ' -f 1 "$FAKE_PHONE/fault"):$((n % 2)):$n in
	short:*) REAL "$@" | head -c 4096; exit 1 ;;
	flip:0:* | flip-once:0:0) REAL "$@" | python3 -c 'import sys; b = bytearray(sys.stdin.buffer.read()); b[len(b) // 2] ^= 1; sys.stdout.buffer.write(b)'; exit 0 ;;
	esac
fi
exec REAL "$@"
"""
def backup_mode():
    root = os.path.join(phone, "backup-mode")
    shutil.rmtree(root, ignore_errors=True)
    blk, dev, bin_ = (os.path.join(root, d) for d in ("sys/class/block", "dev", "bin"))
    def put(path, text, mode=0o644):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w") as f:
            f.write(text)
        os.chmod(path, mode)
    os.makedirs(dev)
    for i, name in enumerate(sorted(os.listdir(os.path.join(phone, "parts"))), 1):
        n, path = "sda%d" % i, os.path.join(phone, "parts", name)
        put(os.path.join(blk, n, "uevent"), "MAJOR=8\nDEVNAME=%s\nDEVTYPE=partition\nPARTNAME=%s\n" % (n, name))
        put(os.path.join(blk, n, "size"), "%d\n" % (os.path.getsize(path) // 512))
        os.symlink(path, os.path.join(dev, n))
    for lun in sorted(os.listdir(os.path.join(phone, "luns"))):
        put(os.path.join(blk, lun, "uevent"), "MAJOR=8\nDEVNAME=%s\nDEVTYPE=disk\n" % lun)
        os.symlink(os.path.join(phone, "luns", lun), os.path.join(dev, lun))
    said = rd("initramfs-serial").decode() if os.path.exists(os.path.join(phone, "initramfs-serial")) else serial
    put(os.path.join(root, "cmdline"), rd("ram")[64:576].split(b"\0")[0].decode() + " androidboot.serialno=" + said + "\n")
    m1, s1 = os.openpty()
    m2, s2 = os.openpty()
    os.symlink(os.ttyname(s1), os.path.join(dev, "ttyGS0"))
    put(os.path.join(root, "computer"), os.ttyname(s2))
    put(os.path.join(bin_, "phone-rescue"),
        '#!/bin/sh\necho "phone-rescue $*" >> "$FAKE_PHONE/kmsg"\nprintf fastboot > "$FAKE_PHONE/mode"\nkill -9 $PPID\n', 0o755)
    put(os.path.join(bin_, "dd"), DD.replace("REAL", shutil.which("dd")), 0o755)
    put(os.path.join(bin_, "reboot"), '#!/bin/sh\necho "reboot $*" >> "$FAKE_PHONE/kmsg"\n', 0o755)
    with open(os.path.join(os.environ["FAKE_OTA_FILES"], "backup-read")) as f:
        put(os.path.join(root, "backup-read"), f.read().replace("/proc/sysrq-trigger", '"$FAKE_PHONE/sysrq-trigger"'))
    if os.path.exists(os.path.join(phone, "modemmanager")):
        os.write(m1, b"AT\rAT+GCAP\r\n")
    server = subprocess.Popen(["sh", "-c", SERVE], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                              env={**os.environ, "PATH": bin_ + os.pathsep + os.environ["PATH"], "ROOT": root,
                                   "FILES": os.environ["FAKE_OTA_FILES"], "PHONE_SYSFS": os.path.join(root, "sys"), "PHONE_DEV": dev})
    deadline = time.monotonic() + 300
    while server.poll() is None and time.monotonic() < deadline:
        for f in select.select([m1, m2], [], [], 0.2)[0]:
            os.write(m2 if f == m1 else m1, os.read(f, 1 << 16))
    if server.poll() is None:
        server.kill()
    while select.select([m1], [], [], 0.5)[0]:
        os.write(m2, os.read(m1, 1 << 16))
    for link in glob.glob(os.path.join(os.environ["PHONE_SERIAL_BY_ID"], "usb-Kario_Kario_backup*")):
        os.remove(link)
    # The computer reads what is left before the cable's end goes.
    time.sleep(3)
if args[:1] == ["--backup-mode"]:
    backup_mode()
    sys.exit(0)
if tool == "fastboot":
    if mode != "fastboot":
        sys.exit("< waiting for any device >")
    c = args[0]
    if c == "devices":
        print(serial + "\tfastboot")
    elif c == "getvar":
        v = {"product": rd("product").decode() if os.path.exists(os.path.join(phone, "product")) else "sdm845", "unlocked": rd("unlocked").decode(), "serialno": serial, "current-slot": rd("active").decode()}
        for name, st in json.loads(rd("slots")).items():
            v["slot-unbootable:" + name] = "yes" if st["unbootable"] else "no"
            v["slot-retry-count:" + name] = str(st["retry"])
            v["slot-successful:" + name] = "yes" if st["successful"] else "no"
        if args[1].startswith("partition-size:"):
            sizes = json.loads(rd("sizes"))
            name = args[1].split(":", 1)[1]
            if name not in sizes:
                sys.exit("getvar:%s FAILED (remote: 'GetVar Variable Not found')" % args[1])
            v[args[1]] = "0x%x" % sizes[name]
        print("%s: %s" % (args[1], v.get(args[1], "")), file=sys.stderr)
    elif c.startswith("--set-active=") or c == "set_active":
        # ABL's set_active: the slot active, bootable, all its tries, not
        # yet successful.
        name = c.split("=", 1)[1] if c != "set_active" else args[1]
        slots = json.loads(rd("slots"))
        slots[name] = {"unbootable": False, "retry": 7, "successful": False}
        wr("slots", json.dumps(slots).encode())
        wr("active", name.encode())
    elif c == "erase":
        wr("parts/" + args[1], b"")
    elif c == "flash":
        size = image_size(args[2])
        if "FAKE_USB_MAX" in os.environ and min(size, nbytes(chunk) if chunk else size) > nbytes(os.environ["FAKE_USB_MAX"]):
            sys.exit("fastboot: error: Write to device failed in SendBuffer() (no link)")
        shutil.copyfile(args[2], os.path.join(phone, "parts", args[1]))
    elif c in ("-w", "format") or c.startswith("format:"):
        wr("parts/userdata", b"")
        print("Erasing 'userdata'    OKAY", file=sys.stderr)
        print("mke2fs failed with status 1\nfastboot: error: Cannot generate image for userdata", file=sys.stderr)
        sys.exit(1)
    elif c == "boot":
        if json.loads(rd("slots"))[rd("active").decode()]["unbootable"]:
            sys.exit("FAILED (remote: 'Load Error')")
        with open(args[1], "rb") as f:
            img = f.read()
        wr("ram", img)
        if b"TWRP" in img:
            wr("mode", b"recovery")
        elif os.path.exists(os.path.join(phone, "hangs")):
            wr("mode", b"off")
        elif os.path.exists(os.path.join(phone, "abl-applies-dtbo")) and rd("parts/dtbo_" + rd("active").decode())[:4] == DTBO:
            pass
        elif b"phone.backup=read" in img[64:576].split(b"\0")[0].split():
            wr("mode", b"backup")
            with open(os.path.join(phone, "backup-mode.log"), "ab") as err:
                subprocess.Popen([sys.executable, os.path.abspath(sys.argv[0]), "--backup-mode"], stdin=subprocess.DEVNULL,
                                 stdout=err, stderr=err, start_new_session=True)
        else:
            wr("mode", b"kario")
    elif c == "reboot":
        abl()
    else:
        sys.exit("fastboot: unknown " + c)
else:
    c = args[0]
    if c == "wait-for-recovery":
        sys.exit(0 if mode == "recovery" else 1)
    if mode != "recovery":
        sys.exit("adb: no device")
    if c == "shell":
        cmd = args[1]
        if cmd.startswith("for d in"):
            print("/dev/block/bootdevice/by-name")
        elif cmd.startswith("sha256sum "):
            p = cmd.split()[1]
            print(hashlib.sha256(rd(part(p))).hexdigest() + "  " + p)
        elif cmd.startswith("dd if=/tmp/"):
            src = cmd.split()[1][len("if=/tmp/"):]
            dst = cmd.split()[2][len("of="):]
            shutil.copyfile(os.path.join(phone, "tmp", src), os.path.join(phone, part(dst)))
            os.remove(os.path.join(phone, "tmp", src))
        else:
            sys.exit("adb shell: unknown " + cmd)
    elif c == "exec-out":
        src = args[1].split()[1][len("if="):]
        data = rd(part(src)) if src.startswith(BYNAME) else rd("luns/" + src.rsplit("/", 1)[1])
        sys.stdout.buffer.write(data)
    elif c == "push":
        shutil.copyfile(args[1], os.path.join(phone, "tmp", os.path.basename(args[2])))
    elif c == "reboot" and args[1:] == ["bootloader"]:
        wr("mode", b"fastboot")
    else:
        sys.exit("adb: unknown " + c)
'''.replace("BYNAME", repr(BYNAME))

failed = 0


def check(ok, what):
    global failed
    print(("ok   " if ok else "FAIL ") + what)
    if not ok:
        failed += 1


class Phone:
    def __init__(self, root, serial=SERIAL):
        self.dir = os.path.join(root, "phone")
        for d in ("parts", "luns", "tmp"):
            os.makedirs(os.path.join(self.dir, d))
        self.write("mode", b"fastboot")
        self.write("serial", serial.encode())
        self.write("unlocked", b"yes")
        self.write("active", b"a")
        self.slots({"a": {"unbootable": False, "retry": 7, "successful": True},
                    "b": {"unbootable": False, "retry": 7, "successful": True}})
        self.sizes(SIZES)
        for p in PARTS:
            data = os.urandom(PART_BYTES)
            if p.startswith("boot_"):
                data = b"ANDROID!" + b"\0" * 56 + b"androidboot.hardware=qcom " + p.encode() + data
            elif p.startswith("dtbo_"):
                data = DTBO + data
            self.write("parts/" + p, data)
        for lun in "abcdef":
            self.write("luns/sd" + lun, b"EFI PART" + bytes([ord(lun)]) * 100)
        self.original = self.parts()

    def write(self, name, data):
        with open(os.path.join(self.dir, name), "wb") as f:
            f.write(data)

    def sizes(self, sizes):
        self.write("sizes", json.dumps(sizes).encode())

    def slots(self, slots=None):
        """The slots' attributes as ABL reports them (getvar slot-*);
        with an argument, set them."""
        if slots is not None:
            self.write("slots", json.dumps(slots).encode())
        return json.loads(self.read("slots"))

    def read(self, name):
        with open(os.path.join(self.dir, name), "rb") as f:
            return f.read()

    def parts(self):
        return {p: self.read("parts/" + p) for p in PARTS}

    def log(self):
        """The commands, without the -s naming the phone."""
        path = os.path.join(self.dir, "log")
        lines = open(path).read().splitlines() if os.path.exists(path) else []
        return [" ".join(w for i, w in enumerate(l.split()) if not (w == "-s" or (i > 0 and l.split()[i - 1] == "-s")))
                for l in lines]

    def clear_log(self):
        path = os.path.join(self.dir, "log")
        if os.path.exists(path):
            os.remove(path)


def writes(log):
    return [l for l in log if l.split()[:1] == ["fastboot"] and
            any(w in ("erase", "flash", "-w", "format") or w.startswith(("--set-active", "format:")) for w in l.split())]


def sparse(blocks, data=b"kario"):
    """An Android sparse image's header: its blocks of 4096 bytes."""
    return struct.pack("<IHHHHIIII", 0xed26ff3a, 1, 0, 28, 12, 4096, blocks, 0, 0) + data


def newc(files):
    """A cpio archive (newc) of (name, data), padded to 512 bytes as cpio
    pads it."""
    out = bytearray()
    for i, (name, data) in enumerate(files + [("TRAILER!!!", b"")], 1):
        nm = name.encode() + b"\0"
        out += b"070701" + b"".join(b"%08X" % v for v in (i, 0o100644, 0, 0, 1, 0, len(data), 0, 0, 0, 0, len(nm), 0))
        out += nm + b"\0" * (-(110 + len(nm)) % 4) + data + b"\0" * (-len(data) % 4)
    return bytes(out) + b"\0" * (-len(out) % 512)


# Android's device tree overlay table starts with it (dt_table_header).
DTBO = bytes.fromhex("d7b7ab1e")
# phone-initramfs, compressed (only its magic is looked at).
INITRAMFS = gzip.compress(b"070701 phone-initramfs" * 64)
# What the userdata layout's boot image carries (phone-bootimg), the A/B
# layout's (phone-abboot), and the 6T's before 2026-11-24: an empty archive.
USERDATA_RAMDISK = newc([("etc/phone/layout", b"layout=userdata\n")]) + INITRAMFS
AB_RAMDISK = newc([("etc/phone/rootfs.verity", b"root_hash=00\n"), ("etc/phone/rootfs.verity.sig", b"sig")]) + INITRAMFS
EMPTY_RAMDISK = newc([])
# A build since 2026-12-16: its initramfs has backup-read (39-oneplus-6t.md §3.5).
READER_RAMDISK = newc([("etc/phone/layout", b"layout=userdata\n")]) + gzip.compress(
    newc([("init", b"#!/bin/sh\n"), ("usr/lib/phone/backup-read", b"backup_serve() {\n}\n")]))
OTA_FILES = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-ota", "files")

STOCK = ("boot", "dtbo", "vbmeta", "system", "vendor")
# The /data line of a OnePlus SDM845 fstab (vendor/etc/fstab.qcom, as
# LineageOS keeps it), ext4 and f2fs.
FSTAB = ("/dev/block/bootdevice/by-name/userdata /data {fs} noatime,nosuid,nodev,barrier=1,noauto_da_alloc,discard "
         "wait,check,{extra}fileencryption=ice,quota,reservedsize=512M\n")


def verity_tree(data, salt):
    """avbtool's dm-verity hash tree of data (sha256): the root digest and
    the tree, its top level first."""
    def level(blob):
        out = b"".join(hashlib.sha256(salt + blob[i:i + 4096].ljust(4096, b"\0")).digest() for i in range(0, len(blob), 4096))
        return out + b"\0" * (-len(out) % 4096)
    levels = [level(data)]
    while len(levels[-1]) > 4096:
        levels.append(level(levels[-1]))
    return hashlib.sha256(salt + levels[-1]).digest(), b"".join(levels[::-1])


def avb_descriptor(tag, body):
    body += b"\0" * (-len(body) % 8)
    return struct.pack(">QQ", tag, len(body)) + body


def avb_hash(name, data, salt=b"\x11" * 32):
    digest = hashlib.sha256(salt + data).digest()
    return avb_descriptor(2, struct.pack(">Q32sIIII60x", len(data), b"sha256", len(name), len(salt), len(digest), 0)
                          + name.encode() + salt + digest)


def avb_hashtree(name, data, root, tree_size, salt):
    return avb_descriptor(1, struct.pack(">IQQQIIIQQ32sIIII60x", 1, len(data), len(data), tree_size, 4096, 4096, 0, 0, 0,
                                         b"sha256", len(name), len(salt), len(root), 0) + name.encode() + salt + root)


def avb_property(key, value):
    return avb_descriptor(0, struct.pack(">QQ", len(key), len(value)) + key.encode() + b"\0" + value.encode() + b"\0")


def avb_chain(name):
    key = b"\x22" * 520
    return avb_descriptor(4, struct.pack(">III", 1, len(name), len(key)) + b"\0" * 64 + name.encode() + key)


def vbmeta_image(descriptors, flags=0):
    """An unsigned vbmeta image (AVB 2.0, algorithm NONE)."""
    desc = b"".join(descriptors)
    aux = desc + b"\0" * (-len(desc) % 64)
    return struct.pack(">4sIIQQI11QII48s80x", b"AVB0", 1, 0, 0, len(aux), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, len(desc), 0,
                       flags, 0, b"avbtool 1.1.0") + aux


def stock_set(d, build, fs=("ext4", "f2fs"), formattable=False, tree=True, chain=False, extra=()):
    """What payload-dumper-go takes out of an OxygenOS package's
    payload.bin: boot, dtbo, vbmeta, system and vendor, each naming the
    build for the stand-in, vbmeta describing the rest. tree=False: system
    without its hash tree (zeros there), as a payload dumper leaving it to
    update_engine writes it; chain: vbmeta hands system to the vbmeta in
    its AVB footer."""
    os.makedirs(d)
    tag = b"oxygenos-build=" + build.encode() + b";"
    fstab = "".join(FSTAB.format(fs=f, extra="formattable," if formattable else "") for f in fs).encode()
    img = {"boot": b"ANDROID!" + b"\0" * 56 + b"androidboot.hardware=qcom " + tag + os.urandom(16384),
           "dtbo": DTBO + tag + os.urandom(8192)}
    data = {"system": (tag + os.urandom(600 * 4096))[:600 * 4096],
            "vendor": (b"# Android fstab file.\n" + fstab + tag + os.urandom(300 * 4096))[:300 * 4096]}
    desc = [avb_hash("boot", img["boot"]), avb_hash("dtbo", img["dtbo"])]
    for p, blob in data.items():
        salt = hashlib.sha256(p.encode() + tag).digest()
        root, t = verity_tree(blob, salt)
        img[p] = blob + (t if tree or p != "system" else b"\0" * len(t))
        if chain and p == "system":
            own = vbmeta_image([avb_hashtree(p, blob, root, len(t), salt)])
            at = len(img[p]) + (-len(img[p]) % 4096)
            img[p] = img[p].ljust(at, b"\0") + own
            img[p] += b"\0" * (-(len(img[p]) + 64) % 4096) + struct.pack(">4sIIQQQ28x", b"AVBf", 1, 0, len(blob), at, len(own))
            desc.append(avb_chain(p))
        else:
            desc.append(avb_hashtree(p, blob, root, len(t), salt))
    desc.append(avb_property("com.android.build.system.fingerprint",
                             "OnePlus/OnePlus6T/OnePlus6T:11/RKQ1.201217.002/2108051:user/release-keys " + tag.decode()))
    img["vbmeta"] = vbmeta_image(desc + list(extra))
    for p in STOCK:
        with open(os.path.join(d, p + ".img"), "wb") as f:
            f.write(img[p])
    return d


def stock_mix(d, base, **others):
    """base's images with some taken from other directories (system=dir)."""
    os.makedirs(d)
    for p in STOCK:
        shutil.copyfile(os.path.join(others.get(p, base), p + ".img"), os.path.join(d, p + ".img"))
    return d


def skip(what):
    print("skip " + what + " (no mke2fs here)")


def test_restore(root, env, images, hand_backup):
    """Back to OxygenOS (39-oneplus-6t.md §9, report 011)."""
    tmp = os.path.join(root, "restore-tmp")
    os.makedirs(tmp)

    def run(e, *args):
        r = subprocess.run(["sh", SCRIPT, "-y", "-d", images] + list(args), env={**e, "TMPDIR": tmp}, capture_output=True, text=True)
        return r.returncode, r.stdout + r.stderr

    def img(d, p):
        with open(os.path.join(d, p + ".img"), "rb") as f:
            return f.read()

    def put(phone, slot, d):
        for p in STOCK:
            phone.write("parts/%s_%s" % (p, slot), img(d, p))

    def holds(phone, slot, d):
        return all(phone.read("parts/%s_%s" % (p, slot)) == img(d, p) for p in STOCK)

    def norm(lines):
        return [re.sub(r"\S*/userdata\.img$", "USERDATA", l) for l in lines]

    def nothing(phone):
        return not writes(phone.log()) and phone.parts() == phone.original

    def no_format(log):
        return not any(w in ("-w", "format") or w.startswith("format:") for l in log for w in l.split())

    oos = stock_set(os.path.join(root, "oos-11.1.2.2"), "11.1.2.2")
    older = stock_set(os.path.join(root, "oos-11.1.1.1"), "11.1.1.1")
    with open(os.path.join(images, "boot-oneplus-fajita.img"), "rb") as f:
        kario_boot = f.read()
    nura_boot = b"ANDROID!" + b"\0" * 56 + b"pmos_root_uuid=1 console=ttyMSM0" + os.urandom(4096)

    def report_phone(name):
        """The 6T of report 011 before its restore: Kario on slot a, the
        system, vendor and vbmeta there the build before OxygenOS
        11.1.2.2, which slot b ran last; dtbo erased; a backup taken by
        hand with Nura's boot in boot_a."""
        p = Phone(os.path.join(root, name))
        put(p, "a", older)
        put(p, "b", oos)
        p.write("parts/boot_a", kario_boot)
        for s in "ab":
            p.write("parts/dtbo_" + s, b"")
        p.write("parts/userdata", sparse(1000, b"kario userdata"))
        p.original = p.parts()
        return p, hand_backup("home-" + name, p, {**{q: None for q in EFS}, "boot_a": nura_boot, "boot_b": None}, "no")

    # What restore did until now, on the stand-in: OxygenOS's boot and
    # dtbo to both slots, set_active, fastboot -w.
    r011, e = report_phone("report011")
    def fb(*a):
        return subprocess.run(["fastboot", "-s", SERIAL] + list(a), env=e, capture_output=True, text=True)
    for s in "ab":
        fb("-S", "64M", "flash", "boot_" + s, os.path.join(oos, "boot.img"))
        fb("-S", "64M", "flash", "dtbo_" + s, os.path.join(oos, "dtbo.img"))
    fb("--set-active=a")
    w = fb("-w")
    fb("reboot")
    a = r011.slots()["a"]
    check(w.returncode != 0 and "Cannot generate image for userdata" in w.stderr and r011.read("parts/userdata") == b"",
          "the stand-in's fastboot -w fails as Debian's does, after it erased userdata (report 011)")
    check(not r011.read("booted").startswith(b"oxygenos") and a["retry"] == 0 and not a["successful"] and a["unbootable"],
          "so OxygenOS does not start and slot a has no tries left, as on the 6T of report 011: %s" % r011.read("booted").decode())
    r011.write("mode", b"fastboot")
    r011.slots({s: {"unbootable": False, "retry": 7, "successful": False} for s in "ab"})
    r011.write("active", b"a")
    with open(os.path.join(root, "ext4-head"), "wb") as f:
        f.write(bytes(1080) + b"\x53\xef" + bytes(4096))
    fb("flash", "userdata", os.path.join(root, "ext4-head"))
    fb("reboot")
    check(r011.read("booted") == b"oxygenos b 11.1.2.2" and r011.slots()["a"]["unbootable"],
          "with an ext4 on userdata slot a still does not start (its system is the build before), slot b does")

    if MKE2FS:
        r, e = report_phone("restore011")
        rc, out = run(e, "--stock", oos, "restore")
        log = r.log()
        want = (["fastboot -S 64M flash %s_%s %s" % (p, s, os.path.join(oos, p + ".img"))
                 for s in "ab" for p in ("vbmeta", "boot", "dtbo", "vendor", "system")]
                + ["fastboot erase userdata", "fastboot -S 64M flash userdata USERDATA", "fastboot --set-active=a", "fastboot --set-active=b"])
        check(rc == 0 and r.read("booted") == b"oxygenos b 11.1.2.2",
              "restore brings the 6T of report 011 back to OxygenOS 11.1.2.2: %s" % (out.strip().splitlines() or [""])[-1])
        check(norm(writes(log)) == want, "it writes vbmeta, boot, dtbo, vendor and system to slot a, then to slot b, erases "
                                         "userdata and writes an empty ext4, makes a then b active: %s" % norm(writes(log)))
        check(holds(r, "a", oos) and holds(r, "b", oos), "both slots hold the package's five images")
        check("slot b ran this build" in out and "backup's boot_b: this package" in out and "backup's boot_a" not in out,
              "the backup's boot_b, this package's, makes slot b the one to start (its firmware came with it)")
        check("userdata: not formattable" in out and "OxygenOS's fstab: /dev/block/bootdevice/by-name/userdata /data ext4" in out,
              "restore says what OxygenOS's fstab asks of userdata")
        check(no_format(log), "restore never runs fastboot -w or format")
        sized = [l for l in log if "partition-size:" in l]
        check(len(sized) == 12 and all(log.index(l) < log.index(writes(log)[0]) for l in sized),
              "it reads the size of every partition it writes (and userdata's for the image) before the first write")
        check(r.slots()["b"]["successful"] and r.slots()["a"] == {"unbootable": False, "retry": 7, "successful": False},
              "slot b started and is successful, slot a has all its tries to fall back on")
        check(all(r.read("parts/" + p) == r.original[p] for p in EFS + ["misc", "modem_a", "modem_b", "frp"]),
              "restore leaves persist, the IMEI's partitions, misc, the modem's and frp alone")
        check(not os.listdir(tmp), "restore leaves no temporary files")

        spent, e = report_phone("spent")
        spent.slots({s: {"unbootable": True, "retry": 0, "successful": False} for s in "ab"})
        rc, out = run(e, "--stock", oos, "restore")
        check(rc == 0 and spent.read("booted") == b"oxygenos b 11.1.2.2" and spent.slots()["a"]["retry"] == 7
              and not spent.slots()["a"]["unbootable"] and "slot a: unbootable yes, retry-count 0, successful no" in out
              and "fajita-flash: both slots are unbootable" in out,
              "restore says the slots' state and makes two spent, unbootable slots bootable again")
        after = out[out.find("fajita-flash: slots after restore: current-slot b"):]
        check("slot a: unbootable no, retry-count 7, successful no" in after and "slot b: unbootable no, retry-count 7, successful no" in after,
              "and says it again once both slots have their tries back: %s" % after.splitlines()[:3])

        plain = Phone(os.path.join(root, "plain"))
        e = hand_backup("home-plain", plain, {q: None for q in EFS}, "no")
        rc, out = run(e, "--stock", oos, "restore")
        real = norm(writes(plain.log())) + ["fastboot reboot"]
        check(rc == 0 and plain.read("booted") == b"oxygenos a 11.1.2.2" and real[-3:-1] == ["fastboot --set-active=b", "fastboot --set-active=a"],
              "without a slot's boot in the backup, restore makes the slot it booted active")
        rc, out = run({**env, "PATH": os.environ["PATH"]}, "-n", "--stock", oos, "restore")
        dry = norm([l for l in out.splitlines() if l.startswith("fastboot ")])
        check(rc == 0 and dry == real, "a dry run needs no phone and lists the same fastboot commands: %s" % dry)
        check("userdata: not formattable" in out and "# userdata: an empty ext4" in out and "e2fsck" in out
              and "# write system_b: system.img" in out, "the dry run says what userdata gets, makes a trial image, and what each write is checked against")

        # The images of two builds, of a dumper without the hash tree, one
        # describing a partition restore does not write: refused before
        # anything is written.
        for what, d, why in (
                ("system.img of another build", stock_mix(os.path.join(root, "mix-system"), oos, system=older),
                 "system.img's blocks are not those vbmeta.img describes"),
                ("vendor.img of another build", stock_mix(os.path.join(root, "mix-vendor"), oos, vendor=older),
                 "vendor.img's blocks are not those vbmeta.img describes"),
                ("boot.img of another build", stock_mix(os.path.join(root, "mix-boot"), oos, boot=older),
                 "boot.img is not the boot vbmeta.img describes"),
                ("vbmeta.img of another build", stock_mix(os.path.join(root, "mix-vbmeta"), oos, vbmeta=older),
                 "is not the boot vbmeta.img describes"),
                ("a system.img without its hash tree", stock_set(os.path.join(root, "notree"), "11.1.2.2", tree=False),
                 "system.img carries none (zeros) where vbmeta.img puts its hash tree"),
                ("a vbmeta.img describing odm", stock_set(os.path.join(root, "odm"), "11.1.2.2", extra=[avb_hash("odm", b"o" * 4096)]),
                 "vbmeta.img describes odm, which restore does not write"),
                ("an f2fs-only /data", stock_set(os.path.join(root, "f2fs"), "11.1.2.2", fs=("f2fs",)),
                 "OxygenOS's /data is f2fs, not formattable")):
            p, e = report_phone("refuse-" + d.rsplit("/", 1)[1])
            rc, out = run(e, "--stock", d, "restore")
            check(rc != 0 and why in out and "nothing written" in out and nothing(p), "restore refuses %s, nothing written" % what)
        chained = stock_set(os.path.join(root, "chained"), "11.1.2.2", chain=True)
        p, e = report_phone("chained")
        rc, out = run(e, "--stock", chained, "restore")
        check(rc == 0 and "chains to system.img's own vbmeta" in out and p.read("booted") == b"oxygenos a 11.1.2.2" and False not in
              [holds(p, s, chained) for s in "ab"], "a vbmeta.img chaining system to its footer's vbmeta is checked there and restored")
    else:
        skip("restore with an empty ext4")

    p, e = report_phone("refuse-missing")
    for gone in ("vendor", "vbmeta", "system"):
        d = os.path.join(root, "no-" + gone)
        stock_mix(d, oos)
        os.remove(os.path.join(d, gone + ".img"))
        rc, out = run(e, "--stock", d, "restore")
        check(rc != 0 and "has no %s.img" % gone in out and nothing(p), "restore refuses a --stock without %s.img, nothing written" % gone)
    d = stock_mix(os.path.join(root, "kario-boot"), oos)
    shutil.copyfile(os.path.join(images, "boot-oneplus-fajita.img"), os.path.join(d, "boot.img"))
    rc, out = run(e, "--stock", d, "restore")
    check(rc != 0 and "is not OxygenOS's boot image" in out and nothing(p), "restore refuses Kario's boot.img as OxygenOS's")
    d = stock_mix(os.path.join(root, "zero-dtbo"), oos)
    with open(os.path.join(d, "dtbo.img"), "wb") as f:
        f.write(b"\0" * 8192)
    rc, out = run(e, "--stock", d, "restore")
    check(rc != 0 and "is not a device tree overlay image" in out and nothing(p), "restore refuses a dtbo.img that is not an overlay table")

    # Without a mke2fs: a /data fstab saying formattable needs none, one
    # that does not is refused before anything is written, dry runs too.
    nomke2fs = {"MKE2FS": os.path.join(root, "no-mke2fs")}
    fmt = stock_set(os.path.join(root, "formattable"), "11.1.2.2", formattable=True)
    p, e = report_phone("formattable")
    rc, out = run({**e, **nomke2fs}, "--stock", fmt, "restore")
    check(rc == 0 and p.read("booted") == b"oxygenos a 11.1.2.2" and p.read("parts/userdata") == bytes(MIB)
          and "fastboot erase userdata" in p.log() and "userdata: formattable" in out and no_format(p.log()),
          "with /data formattable restore erases userdata and zeroes its start, no mke2fs needed, and OxygenOS starts")
    p, e = report_phone("nomke2fs")
    rc, out = run({**e, **nomke2fs}, "--stock", oos, "restore")
    check(rc != 0 and "no mke2fs here" in out and "install e2fsprogs" in out and nothing(p),
          "without a mke2fs restore refuses a /data that is not formattable, nothing written")
    rc, out = run({**env, **nomke2fs, "PATH": os.environ["PATH"]}, "-n", "--stock", oos, "restore")
    check(rc != 0 and "no mke2fs here" in out and "userdata: not formattable" in out, "and says so in a dry run")
    rc, out = run({**env, **nomke2fs, "PATH": os.environ["PATH"]}, "-n", "--stock", fmt, "restore")
    check(rc == 0 and "userdata: erased, its first MiB zeros" in out and "fastboot erase userdata" in out,
          "a dry run with /data formattable says userdata is only erased")

    # The empty ext4 itself.
    if MKE2FS:
        out = os.path.join(root, "userdata.simg")
        r = subprocess.run([sys.executable, STOCKPY, "userdata", str(64 * MIB), out], capture_output=True, text=True)
        raw = subprocess.run([sys.executable, UNSPARSE, out], capture_output=True).stdout if r.returncode == 0 else b""
        sb = raw[1024:2048]
        compat, incompat, ro = struct.unpack_from("<III", sb, 0x5C) if len(sb) == 1024 else (0, 0, 0)
        check(r.returncode == 0 and len(raw) == 64 * MIB and sb[0x38:0x3A] == b"\x53\xef" and os.path.getsize(out) < MIB,
              "fajita-stock.py userdata makes an Android sparse image of an empty ext4, its holes left out: %s" % r.stderr.strip())
        check(compat & 0x4 and incompat & 0x40 and ro & 0x10 and not ro & 0x400 and not incompat & 0x80
              and struct.unpack_from("<H", sb, 0x58)[0] == 256,
              "with Android's features (journal, extents, uninit_bg; no metadata_csum, no 64bit) and 256-byte inodes")
        e2fsck = shutil.which("e2fsck", path=SBIN)
        if e2fsck:
            with open(os.path.join(root, "userdata.raw"), "wb") as f:
                f.write(raw)
            r = subprocess.run([e2fsck, "-fn", os.path.join(root, "userdata.raw")], capture_output=True, text=True)
            check(r.returncode == 0, "e2fsck finds it clean, read back from the sparse image")
        r = subprocess.run([sys.executable, STOCKPY, "userdata", "1000", out], capture_output=True, text=True)
        check(r.returncode != 0 and "not a whole number" in r.stderr, "a size not in 4096-byte blocks is refused")
    else:
        skip("the empty ext4")


# meta-qcom's rmtfs unit as rmtfs 1.3 installs it, and kario-bsp's drop-in
# that lets the modem keep what it writes (39-oneplus-6t.md §3.5): text in
# the root file system's blocks.
RMTFS_UNIT = (b"[Unit]\nDescription=Qualcomm remotefs service\nBefore=NetworkManager.service\n"
              b"ConditionPathExists=/dev/qcom_rmtfs_mem1\n\n[Service]\nExecStart=/usr/bin/rmtfs -r -P -s\n"
              b"Restart=always\nRestartSec=1\n\n[Install]\nWantedBy=multi-user.target\n")
RMTFS_WRITABLE = b"[Service]\nExecStart=\nExecStart=/usr/bin/rmtfs -P -s\n"


def test_rmtfs(root, env, images_dir, boot_image, hand_backup, ab_phone, run_in):
    """A build whose rmtfs writes the modem's partitions (no -r): flash
    takes it only with a backup holding a whole copy of each (as many bytes
    as the phone's partition) of the phone's own and of those rmtfs serves,
    or with --rmtfs-without-backup, which skips that check alone; a build
    whose rmtfs is read-only is flashed as before. backup-check checks a
    backup against the phone, writing nothing."""
    boot = boot_image(b"root=PARTLABEL=userdata phone.gui=1", b"oneplus,fajita")
    rw = images_dir("rmtfs-rw", boot, sparse(1000, b"kario userdata\n" + RMTFS_UNIT + b"\0" * 64 + RMTFS_WRITABLE))
    ro = images_dir("rmtfs-ro", boot, sparse(1000, b"kario userdata\n" + RMTFS_UNIT))
    rootfs = "phone-image-oneplus-fajita.rootfs.ext4.sparse"
    flashed = ["fastboot erase dtbo_a", "fastboot erase dtbo_b", "fastboot -S 64M flash boot_a " + os.path.join(rw, "boot-oneplus-fajita.img"),
               "fastboot -S 64M flash boot_b " + os.path.join(rw, "boot-oneplus-fajita.img"),
               "fastboot -S 64M flash userdata " + os.path.join(rw, rootfs), "fastboot --set-active=a"]

    def phone(name, sizes=None, parts=None):
        """A phone and a backup of it taken by hand: parts as hand_backup
        takes them (all of its own whole by default)."""
        p, _ = ab_phone(name, sizes)
        return p, hand_backup("home-" + name, p, parts if parts is not None else {q: None for q in EFS}, "no")

    def noted(e):
        path = os.path.join(e["HOME"], "kario-phone-backup", "oneplus-fajita-" + SERIAL, "kario.txt")
        return open(path).read() if os.path.exists(path) else ""

    def untouched(p):
        return not writes(p.log()) and p.parts() == p.original

    # The backup a 6T had before (report 017): the five of its own then,
    # without OnePlus's two copies of the modem's settings.
    old, e = phone("rmtfs-old", parts={q: None for q in EFS[:5]})
    for d in (rw, ro):
        rc, out = run_in(e, d, "flash")
        check(rc != 0 and "no backup of phone %s that checks out" % SERIAL in out and "(it has no oem_dycnvbk.img, oem_stanvbk.img)" in out
              and untouched(old), "a backup without oem_dycnvbk and oem_stanvbk is refused, saying so, nothing written (%s)" % d.rsplit("/", 1)[1])
    rc, out = run_in(e, rw, "--rmtfs-without-backup", "flash")
    check(rc != 0 and "no backup of phone" in out and untouched(old), "--rmtfs-without-backup does not do without the backup itself")

    # A copy short of its partition: its checksum checks out.
    short, e = phone("rmtfs-short", parts={**{q: None for q in EFS}, "modemst2": os.urandom(PART_BYTES // 2)})
    rc, out = run_in(e, rw, "flash")
    check(rc != 0 and "modemst2.img is 4096 bytes and the phone's modemst2 8192: not a whole copy" in out and untouched(short),
          "a build whose rmtfs writes the modem's partitions is refused over a copy short of its partition, nothing written")
    log = short.log()
    check(all("fastboot getvar partition-size:" + q in log for q in EFS[:2]), "the copies are measured against the phone's partitions")
    rc, out = run_in(e, ro, "flash")
    check(rc == 0 and writes(short.log())[-1] == "fastboot --set-active=a" and "rmtfs=read-only\n" in noted(e)
          and "runs rmtfs writing" not in out,
          "a build whose rmtfs is read-only (-r) is flashed over the same backup, as before, and noted so")
    short.write("mode", b"fastboot")
    short.clear_log()
    rc, out = run_in(e, rw, "--rmtfs-without-backup", "flash")
    check(rc == 0 and "--rmtfs-without-backup leaves the backup's copies of them unchecked" in out
          and writes(short.log()) == flashed and "rmtfs=writable\n" in noted(e),
          "--rmtfs-without-backup flashes it all the same, warning, and notes rmtfs=writable")
    for cmd in (["test"], ["boot-with", "kario.factory=1"], ["backup-check"]):
        rc, out = run_in(e, rw, "--rmtfs-without-backup", *cmd)
        check(rc != 0 and "--rmtfs-without-backup is for flash" in out, "--rmtfs-without-backup is refused for %s" % cmd[0])

    # A partition rmtfs serves that the board file does not name.
    study, e = phone("rmtfs-study", {**SIZES, "study": PART_BYTES})
    rc, out = run_in(e, rw, "flash")
    check(rc != 0 and "the phone has study, which rmtfs serves the modem" in out and "has no study.img" in out and untouched(study),
          "a partition the phone has and rmtfs serves, missing from the backup, is refused, nothing written")

    good, e = phone("rmtfs-good")
    rc, out = run_in(e, rw, "flash")
    log = good.log()
    first = log.index(writes(log)[0]) if writes(log) else 0
    check(rc == 0 and writes(log) == flashed
          and "%s runs rmtfs writing the modem's partitions (ExecStart=/usr/bin/rmtfs -P -s): the backup holds a whole copy of each of %s\n"
          % (rootfs, " ".join(EFS)) in out, "with whole copies of all of them the build is flashed: %s" % writes(log))
    sized = ["fastboot getvar partition-size:" + q for q in EFS + ["study", "tunning"]]
    check(all(l in log and log.index(l) < first for l in sized),
          "every copy is measured, and the partitions rmtfs serves looked for, before the first write")
    check("rmtfs=writable\n" in noted(e) and all(good.read("parts/" + q) == good.original[q] for q in EFS),
          "flash notes rmtfs=writable beside the backup and writes none of the phone's own partitions")
    good.write("mode", b"fastboot")
    good.clear_log()
    rc, out = run_in(e, rw, "backup-check")
    check(rc == 0 and "with a whole copy of each of %s; nothing written" % " ".join(EFS) in out and not writes(good.log()),
          "backup-check finds the backup whole and writes nothing")
    for p, e2, why in ((old, hand_backup("home-rmtfs-old2", old, {q: None for q in EFS[:5]}, "no"), "it has no oem_dycnvbk.img"),
                       (short, hand_backup("home-rmtfs-short2", short, {**{q: None for q in EFS}, "fsc": b"x"}, "no"),
                        "fsc.img is 1 bytes and the phone's fsc 8192")):
        p.write("mode", b"fastboot")
        p.clear_log()
        rc, out = run_in(e2, rw, "backup-check")
        check(rc != 0 and why in out and not writes(p.log()), "backup-check refuses %s" % why)
    rc, out = run_in(e, rw, "-n", "backup-check")
    check(rc != 0 and "backup-check has no dry run" in out, "backup-check has no dry run")

    # Dry runs say what flash checks; how rmtfs's options are read.
    for i, (line, want) in enumerate(((b"ExecStart=/usr/bin/rmtfs -P -s", "rw"), (b"ExecStart=/usr/bin/rmtfs -r -P -s", "ro"),
                                      (b"ExecStart=/usr/bin/rmtfs -Ps", "rw"), (b"ExecStart=/usr/bin/rmtfs -rPs", "ro"),
                                      (b"ExecStart=-/usr/bin/rmtfs -v -P -s", "rw"),
                                      (b"ExecStart=/usr/bin/rmtfs -s -o /var/lib/rmtfs", "ro"),
                                      (b"ExecStart=/usr/bin/rmtfs -o/srv/rmtfs -P -s", "rw"), (b"ExecStart=/usr/bin/rmtfs -Pso /r", "rw"),
                                      (b"ExecStart=/usr/bin/rmtfs -S r -P -s", "rw"), (b"ExecStart=/usr/bin/rmtfsd -P -s", None))):
        d = images_dir("rmtfs-line-%d" % i, boot, sparse(1000, b"kario\n[Service]\n" + line + b"\n"))
        r = subprocess.run(["sh", SCRIPT, "-n", "-d", d, "flash"], env={**env, "PATH": os.environ["PATH"]}, capture_output=True, text=True)
        said = ("rw" if "runs rmtfs writing the modem's partitions (%s): the backup must hold a whole copy" % line.decode() in r.stdout
                else "ro" if "# rmtfs does not write the modem's partitions (%s)" % line.decode() in r.stdout else None)
        check(r.returncode == 0 and said == want, "a dry run reads %s as %s" % (line.decode(), want or "no rmtfs"))
    r = subprocess.run(["sh", SCRIPT, "-n", "-d", rw, "--rmtfs-without-backup", "flash"], env={**env, "PATH": os.environ["PATH"]},
                       capture_output=True, text=True)
    check(r.returncode == 0 and "--rmtfs-without-backup: the backup's copies of them are not checked (DANGEROUS" in r.stdout,
          "a dry run with --rmtfs-without-backup says the copies go unchecked")

    # The A/B layout: the slot image is the root.
    abboot = boot_image(b"root=/dev/dm-0 phone.gui=1 phone.layout=ab", b"oneplus,fajita", AB_RAMDISK)
    ab = images_dir("rmtfs-ab", boot, abboot=abboot, slot=sparse(2000, b"kario slot\n" + RMTFS_UNIT + RMTFS_WRITABLE))
    short, e = phone("rmtfs-ab-short", parts={**{q: None for q in EFS}, "modemst1": b""})
    rc, out = run_in(e, ab, "--layout", "ab", "flash")
    check(rc != 0 and "modemst1.img is 0 bytes" in out and untouched(short), "the A/B layout's slot image is read too: refused, nothing written")
    good, e = phone("rmtfs-ab-good")
    rc, out = run_in(e, ab, "--layout", "ab", "flash")
    check(rc == 0 and "phone-image-oneplus-fajita.rootfs.ext4.verity.sparse runs rmtfs writing the modem's partitions" in out
          and "rmtfs=writable\n" in noted(e), "and flashed with whole copies")


def test_self_backup(root, env, images_dir, boot_image, hand_backup, run_in, twrp):
    """backup without TWRP (39-oneplus-6t.md §3.5): the build's boot image
    once from RAM with phone.backup=read, its initramfs (backup-read
    itself, under sh, over the stand-in's partitions) serving reads of what
    a backup takes over a USB serial port, fajita-backup.py copying them:
    the backup TWRP takes, byte for byte, nothing written to the phone. It
    keeps nothing after a read short of its partition or a copy differing
    from the phone's SHA-256 three times (after once it asks again), or a
    phone giving another serial number, and boots nothing on a phone that
    is not a 6T, from an image without the reader, or where ABL refuses the
    slot; where ABL stays in fastboot over OxygenOS's dtbo it erases dtbo_a
    and dtbo_b only once the owner agrees, and keeps no copy of a dtbo that
    is not OxygenOS's."""
    taken = EFS + ["boot_a", "boot_b", "dtbo_a", "dtbo_b"]
    # The 6T's partitions.conf as tools/sku.py writes it (tools/sku_test.py
    # holds it to this backup= line).
    conf = "# The board oneplus-fajita's partitions by role.\nbackup=%s\nslots=abl\nroot=system\ndata=userdata\n" % " ".join(taken)
    cmdline = b"root=PARTLABEL=userdata phone.gui=1"
    reader = images_dir("self-images", boot_image(cmdline, b"oneplus,fajita", READER_RAMDISK))
    bootimg = open(os.path.join(reader, "boot-oneplus-fajita.img"), "rb").read()
    old = images_dir("self-images-old", boot_image(cmdline, b"oneplus,fajita"))
    gpts = ["gpt-sd%s.bin" % l for l in "abcdef"]

    def phone(name, **files):
        """A phone whose partitions are whole sectors, as its kernel sees
        them, each as big as its bootloader says, each LUN's first 24 KiB
        its GPT; files (product, fault, ...: the stand-in's) in its
        directory."""
        p = Phone(os.path.join(root, name))
        for q in PARTS:
            data = p.read("parts/" + q)
            p.write("parts/" + q, data + bytes(-len(data) % 4096))
        for lun in "abcdef":
            p.write("luns/sd" + lun, (b"EFI PART" + bytes([ord(lun)]) * 100).ljust(24576, b"\0"))
        p.sizes({**SIZES, **{q: len(p.read("parts/" + q)) for q in taken}})
        p.write("partitions.conf", conf.encode())
        for f, data in files.items():
            p.write(f.replace("_", "-"), data)
        p.original = p.parts()
        e = {**env, "FAKE_PHONE": p.dir, "HOME": os.path.join(root, "home-" + name), "FAKE_OTA_FILES": OTA_FILES,
             "PHONE_SERIAL_BY_ID": os.path.join(root, "by-id-" + name), "PHONE_BACKUP_WAIT": "30"}
        os.makedirs(e["HOME"])
        os.makedirs(e["PHONE_SERIAL_BY_ID"])
        return p, e

    def backup_of(e):
        return os.path.join(e["HOME"], "kario-phone-backup", "oneplus-fajita-" + SERIAL)

    def held(e, name):
        with open(os.path.join(backup_of(e), name), "rb") as f:
            return f.read()

    def booted(p):
        return [l.split()[2] for l in p.log() if l.startswith("fastboot boot ")]

    def back(p):
        """Whether the phone is in fastboot mode, within 30 s."""
        for _ in range(300):
            if p.read("mode") == b"fastboot":
                return True
            time.sleep(0.1)
        return False

    def kept_nothing(p, e):
        return not os.path.exists(backup_of(e)) and not writes(p.log()) and p.parts() == p.original and back(p)

    p, e = phone("self")
    rc, out = run_in(e, reader, "backup")
    d = backup_of(e)
    check(rc == 0 and "fajita-flash: backup in %s; copy it to another disk too" % d in out,
          "backup without TWRP runs: " + (out.strip().splitlines() or [""])[-1])
    check(not writes(p.log()) and p.parts() == p.original, "it writes nothing to the phone")
    ram = p.read("ram")
    check(len(booted(p)) == 1 and ram[64:576].split(b"\0")[0] == cmdline + b" phone.backup=read" and ram[:64] == bootimg[:64]
          and ram[576:] == bootimg[576:] and not os.path.exists(booted(p)[0]),
          "it boots the build's boot image once, from a copy (removed again) whose command line adds phone.backup=read")
    kmsg = p.read("kmsg").decode()
    check("usb_acm kario-backup Kario backup backup %s\n" % SERIAL in kmsg and "nothing mounted, nothing written" in kmsg
          and kmsg.endswith("phone-initramfs: backup: restarting into the bootloader\nphone-rescue restart bootloader\n")
          and p.read("mode") == b"fastboot",
          "the initramfs serves the reads on a USB serial port under the phone's serial number, then restarts into the bootloader")
    names = sorted(os.listdir(d))
    check(names == sorted([q + ".img" for q in taken] + gpts + ["SHA256SUMS", "phone.txt"]),
          "the backup holds persist, the IMEI's four, OnePlus's two copies of the modem's settings, boot and dtbo of both "
          "slots, each LUN's GPT, phone.txt and SHA256SUMS: %s" % names)
    check(all(held(e, q + ".img") == p.original[q] for q in taken) and all(held(e, g) == p.read("luns/" + g[4:7]) for g in gpts),
          "every copy byte for byte")
    info = held(e, "phone.txt").decode()
    check(re.fullmatch(r"serial=%s\nslot=a\ntaken=\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ\nstock-boot=yes\n" % SERIAL, info) is not None,
          "phone.txt as backup writes it: the phone, the slot, when, stock-boot=yes: %r" % info)
    sums = held(e, "SHA256SUMS").decode().splitlines()
    check(sorted(sums) == sorted("%s  %s" % (hashlib.sha256(held(e, n)).hexdigest(), n) for n in names if n not in ("SHA256SUMS", "phone.txt")),
          "SHA256SUMS lists each copy's SHA-256")
    e2 = {**e, "HOME": os.path.join(root, "home-self-twrp")}
    os.makedirs(e2["HOME"])
    rc, out = run_in(e2, reader, "backup", twrp)
    untimed = lambda t: re.sub(rb"taken=.*\n", b"", t)
    check(rc == 0 and sorted(os.listdir(backup_of(e2))) == names and held(e2, "SHA256SUMS") == held(e, "SHA256SUMS")
          and untimed(held(e2, "phone.txt")) == untimed(held(e, "phone.txt")),
          "TWRP's backup of the same phone is the same: its files, its SHA256SUMS, its phone.txt but the time")
    p.clear_log()
    rc, out = run_in(e, reader, "backup-check")
    check(rc == 0 and "with a whole copy of each of %s; nothing written" % " ".join(EFS) in out and not writes(p.log()),
          "backup-check finds it this phone's, unchanged, a whole copy of each of its own")
    p.clear_log()
    before = os.path.getmtime(os.path.join(d, "persist.img"))
    rc, out = run_in(e, reader, "backup")
    check(rc == 0 and "never replaced" in out and not booted(p) and os.path.getmtime(os.path.join(d, "persist.img")) == before,
          "a second backup replaces nothing and boots nothing")

    p, e = phone("self-retry", fault=b"flip-once fsg", modemmanager=b"")
    rc, out = run_in(e, reader, "backup")
    check(rc == 0 and held(e, "fsg.img") == p.original["fsg"] and p.read("fault-n") == b"4\n" and not writes(p.log()),
          "with ModemManager's AT probe on the port and fsg's bytes once differing from the phone's SHA-256, fsg is asked "
          "for again and the backup is whole")

    p, e = phone("self-short", fault=b"short persist")
    rc, out = run_in(e, reader, "backup")
    check(rc != 0 and "fajita-backup: persist: the phone could not read it to its end (the read of " in out
          and "stopped short; 4096 of 8192 bytes came) (3 tries); nothing kept" in out
          and "the backup is not complete (above): nothing kept in " + backup_of(e) in out and kept_nothing(p, e),
          "a read short of its partition three times: nothing kept, nothing written, the phone back in fastboot mode")

    p, e = phone("self-sum", fault=b"flip modemst1")
    rc, out = run_in(e, reader, "backup")
    check(rc != 0 and "fajita-backup: modemst1: the copy differs from the phone (" in out and "(3 tries); nothing kept" in out
          and kept_nothing(p, e),
          "a copy differing from the phone's SHA-256 three times: nothing kept, nothing written, the phone back in fastboot mode")

    p, e = phone("self-serial", initramfs_serial=b"ffff0000")
    rc, out = run_in(e, reader, "backup")
    check(rc != 0 and "says it is ffff0000, fastboot said %s: not the phone that was started; nothing copied" % SERIAL in out
          and kept_nothing(p, e), "a phone giving another serial number in backup mode: nothing copied, the phone back in fastboot mode")

    p, e = phone("self-sdm660", product=b"sdm660")
    rc, out = run_in(e, reader, "backup")
    check(rc != 0 and "the phone says product 'sdm660', a OnePlus 6T says sdm845: refusing" in out and not booted(p)
          and kept_nothing(p, e), "a phone that is not an SDM845 is refused, nothing booted")
    p, e = phone("self-no-oem")
    sizes = json.loads(p.read("sizes"))
    del sizes["oem_stanvbk"]
    p.sizes(sizes)
    rc, out = run_in(e, reader, "backup")
    check(rc != 0 and "the phone reports no partition oem_stanvbk (fastboot getvar partition-size:oem_stanvbk), one of its own "
          "the board file names: not a OnePlus 6T? nothing booted" in out and not booted(p) and kept_nothing(p, e),
          "an SDM845 without one of the 6T's own partitions is refused, nothing booted")
    p, e = phone("self-old")
    rc, out = run_in(e, old, "backup")
    check(rc != 0 and "initramfs has no backup reader" in out and "nothing booted" in out and not booted(p) and kept_nothing(p, e),
          "a boot image whose initramfs has no backup-read (it would mount userdata) is refused, nothing booted")
    p, e = phone("self-unbootable")
    p.slots({"a": {"unbootable": True, "retry": 0, "successful": False}, "b": {"unbootable": False, "retry": 7, "successful": True}})
    rc, out = run_in(e, reader, "backup")
    check(rc != 0 and "is marked unbootable" in out and "nothing booted" in out and not booted(p) and kept_nothing(p, e),
          "a slot ABL refuses to fastboot boot from: refused, nothing booted")

    p, e = phone("self-dtbo", abl_applies_dtbo=b"")
    r = subprocess.run(["sh", SCRIPT, "-d", reader, "backup"], env=e, input="no\n", capture_output=True, text=True)
    out = r.stdout + r.stderr
    check(r.returncode != 0 and "applies those device tree overlays to Kario's mainline device tree" in out and "Type yes:" in out
          and "nothing done" in out and len(booted(p)) == 1 and kept_nothing(p, e),
          "where ABL stays in fastboot over OxygenOS's dtbo, erasing it is asked first; told no, nothing written")
    p.clear_log()
    rc, out = run_in(e, reader, "backup")
    without = sorted([q + ".img" for q in EFS + ["boot_a", "boot_b"]] + gpts + ["SHA256SUMS", "phone.txt"])
    check(rc == 0 and writes(p.log()) == ["fastboot erase dtbo_a", "fastboot erase dtbo_b"] and len(booted(p)) == 2
          and sorted(os.listdir(backup_of(e))) == without and all(held(e, q + ".img") == p.original[q] for q in EFS + ["boot_a", "boot_b"]),
          "agreed to (-y): dtbo_a and dtbo_b erased, nothing else written, the image booted again, the backup taken without dtbo")
    rc, out = run_in(e, reader, "backup-check")
    check(rc == 0 and "nothing written" in out, "backup-check finds that backup whole")

    p, e = phone("self-hangs", hangs=b"")
    e["PHONE_BACKUP_WAIT"] = "3"
    rc, out = run_in(e, reader, "backup")
    check(rc != 0 and "no backup port within 3 s, and the phone is not in fastboot mode" in out and not writes(p.log())
          and not os.path.exists(backup_of(e)), "a phone that neither brings up the port nor returns to fastboot: nothing written")

    # The 6T of 39-oneplus-6t.md §9.1: Nura's boot in boot_a, dtbo erased,
    # and a backup of it taken by hand.
    p, e = phone("self-nura")
    p.write("parts/boot_a", (b"ANDROID!" + b"\0" * 56 + b"pmos_root_uuid=1 console=ttyMSM0").ljust(len(p.original["boot_a"]), b"\0"))
    for q in ("dtbo_a", "dtbo_b"):
        p.write("parts/" + q, bytes(len(p.original[q])))
    p.original = p.parts()
    rc, out = run_in(e, reader, "backup")
    check(rc == 0 and "stock-boot=no\n" in held(e, "phone.txt").decode()
          and "dtbo_a holds no table of device tree overlays (erased before?): its copy is not kept" in out
          and not any(n.startswith("dtbo_") for n in os.listdir(backup_of(e))) and held(e, "boot_a.img") == p.original["boot_a"]
          and not writes(p.log()), "a phone that had lost boot_a (Nura's boot) and dtbo (erased): stock-boot=no, no copy of dtbo kept")
    eh = hand_backup("home-self-nura-hand", p, {**{q: None for q in EFS}, "boot_b": None}, "no")
    with open(os.path.join(backup_of(eh), "SHA256SUMS")) as f:
        hand = set(f.read().splitlines())
    check(hand <= set(held(e, "SHA256SUMS").decode().splitlines()),
          "it holds every copy a backup of that phone taken by hand holds, byte for byte (45-6t-checklist.md compares them)")


def test_super(root, ab_phone, ab, abboot, run_in):
    """A board with dynamic partitions (43-phone-partitions.md §7.2): the
    6T's A/B table with its root pair moved into a super partition, as
    tools/sku.py prints such a table. flash writes the super image whole
    (both root slots, this build in each) and so both slots' boot, and
    never system_a or system_b by name; test writes no super. Before,
    every such table was refused."""
    t = subprocess.run([sys.executable, SKU, "partitions", "oneplus-fajita", "ab"], capture_output=True, text=True, check=True).stdout
    t = t.replace("system_a root write slot\nsystem_b root write slot\n",
                  "super super write super\nsystem_a root logical -\nsystem_b root logical -\n")
    table = os.path.join(root, "table-super")
    with open(table, "w") as f:
        f.write(t)
    img = os.path.join(ab, "phone-image-oneplus-fajita.rootfs.super.sparse")
    with open(img, "wb") as f:
        f.write(sparse(3072, b"kario super"))
    image = open(img, "rb").read()
    sizes = {**SIZES, "super": 12 * MIB}
    both = ["fastboot erase dtbo_a", "fastboot erase dtbo_b", "fastboot -S 64M flash boot_a " + abboot,
            "fastboot -S 64M flash boot_b " + abboot, "fastboot -S 64M flash super " + img]

    def run(phone_env, *args):
        return run_in({**phone_env, "PHONE_PARTITIONS": table}, ab, "--layout", "ab", *args)

    sup, envs = ab_phone("super", sizes)
    rc, out = run(envs, "flash")
    log = sup.log()
    check("super super write super" in t and rc == 0
          and writes(log) == both + ["fastboot --set-active=b", "fastboot --set-active=a"],
          "flash writes super whole and both slots' boot, then gives slot b its tries back and makes a active: %s" % writes(log))
    check(os.path.exists(os.path.join(sup.dir, "parts", "super")) and sup.read("parts/super") == image
          and all(sup.read("parts/" + p) == sup.original[p] for p in ("system_a", "system_b", "userdata", "vbmeta_a", "vbmeta_b")),
          "super holds the image; system_a and system_b (logical, never by name), userdata and vbmeta are as they were")
    first = next((i for i, l in enumerate(log) if l.startswith("fastboot erase ")), len(log))
    check("fastboot getvar partition-size:super" in log[:first]
          and "fajita-flash: super: 12582912 bytes, phone-image-oneplus-fajita.rootfs.super.sparse 12582912" in out
          and "super holds both slots' roots (system_a system_b) and is written whole: both slots get this build" in out,
          "super is measured before anything is written, and flash says both slots get this build")
    rc, out = run(ab_phone("super-b", sizes)[1], "--slot", "b", "flash")
    check(rc == 0 and "slot b is made active, slot a gets its tries back" in out, "--slot b makes slot b the active one")
    for name, phone_sizes, why in (
            ("super-big", {**sizes, "super": 16 * MIB},
             "super is 16777216 bytes, and phone-image-oneplus-fajita.rootfs.super.sparse was made for one of 12582912"),
            ("super-small", {**sizes, "super": 8 * MIB}, "super is 8388608 bytes, phone-image-oneplus-fajita.rootfs.super.sparse needs 12582912"),
            ("super-none", SIZES, "the phone reports no partition super")):
        bad, envb = ab_phone(name, phone_sizes)
        rc, out = run(envb, "flash")
        check(rc != 0 and why in out and not writes(bad.log()) and bad.parts() == bad.original,
              "%s: refused, nothing written" % why.split(",")[0])
    r = subprocess.run(["sh", SCRIPT, "-n", "-d", ab, "--layout", "ab", "flash"],
                       env={**os.environ, "PHONE_PARTITIONS": table}, capture_output=True, text=True)
    fb = [l for l in r.stdout.splitlines() if l.startswith("fastboot ")]
    check(r.returncode == 0 and fb == both + ["fastboot --set-active=b", "fastboot --set-active=a", "fastboot reboot"]
          and "# write super: phone-image-oneplus-fajita.rootfs.super.sparse, 12582912 bytes (partition-size:super must be "
              "exactly that: the image's metadata names the partition's size)\n" in r.stdout
          and "# in super, never written by their names: system_a system_b\n" in r.stdout,
          "a dry run lists super written whole, checked against its exact size, and the logical partitions: %s" % fb)
    tst, envt = ab_phone("super-test", sizes)
    rc, out = run(envt, "test")
    check(rc == 0 and writes(tst.log()) == ["fastboot erase dtbo_a", "fastboot --set-active=a"]
          and all(tst.read("parts/" + p) == tst.original[p] for p in PARTS if p != "dtbo_a")
          and not os.path.exists(os.path.join(tst.dir, "parts", "super")),
          "test writes no super (only dtbo_a erased, as without one): %s" % writes(tst.log()))
    os.remove(img)


def main():
    root = tempfile.mkdtemp(prefix="fajita-flash-test.")
    try:
        bin_dir = os.path.join(root, "bin")
        os.makedirs(bin_dir)
        for tool in ("fastboot", "adb"):
            with open(os.path.join(bin_dir, tool), "w") as f:
                f.write(FAKE)
            os.chmod(os.path.join(bin_dir, tool), 0o755)
        def boot_image(cmdline, compatible, ramdisk=USERDATA_RAMDISK):
            """A boot image (header version 0, pages of 4096 bytes): the
            header with the command line at byte 64, a kernel with a device
            tree appended, the ramdisk."""
            kernel = b"\x1f\x8b kernel" + b"\xd0\x0d\xfe\xed\0compatible\0" + compatible + b"\0qcom,sdm845\0"
            head = struct.pack("<8sIIIIIIIIII16s", b"ANDROID!", len(kernel), 0x8000, len(ramdisk), 0x1000000, 0, 0xf00000,
                               0x100, 4096, 0, 0, b"") + cmdline
            page = lambda b: b + b"\0" * (-len(b) % 4096)
            return page(head) + page(kernel) + page(ramdisk)

        def images_dir(name, boot, userdata=sparse(1000, b"kario userdata"), abboot=None, slot=sparse(2000, b"kario slot")):
            d = os.path.join(root, name)
            os.makedirs(d)
            files = {"boot-oneplus-fajita.img": boot, "phone-image-oneplus-fajita.rootfs.ext4.sparse": userdata,
                     "phone-image-oneplus-fajita.rootfs.ext4.verity.sparse": slot}
            if abboot:
                files["phone-image-oneplus-fajita.rootfs.abboot"] = abboot
            for f, data in files.items():
                with open(os.path.join(d, f), "wb") as out:
                    out.write(data)
            return d

        images = images_dir("images", boot_image(b"root=PARTLABEL=userdata phone.gui=1", b"oneplus,fajita"))
        others = {
            "the OnePlus 6's build": (images_dir("enchilada", boot_image(b"root=PARTLABEL=userdata phone.gui=1", b"oneplus,enchilada")),
                                      "its device tree says oneplus,enchilada, not oneplus,fajita"),
            "Nura's boot image": (images_dir("nura", boot_image(b"pmos_root_uuid=1 console=ttyMSM0", b"oneplus,fajita")),
                                  "is not Kario's boot image"),
            "a userdata that is not sparse": (images_dir("raw", boot_image(b"phone.gui=1", b"oneplus,fajita"), b"\x53\xef" + b"\0" * 64),
                                              "is not an Android sparse image"),
            # The 6T's boot image as built before 2026-11-24.
            "a boot image without an initramfs": (
                images_dir("noinitramfs", boot_image(b"root=PARTLABEL=userdata rootfstype=ext4 rootwait rw console=ttyMSM0,115200 phone.gui=1 console=tty0",
                                                     b"oneplus,fajita", EMPTY_RAMDISK)),
                "has no initramfs (its ramdisk is 512 bytes)"),
            "a ramdisk naming no layout": (images_dir("nolayout", boot_image(b"root=PARTLABEL=userdata phone.gui=1", b"oneplus,fajita", AB_RAMDISK)),
                                           "ramdisk does not name the userdata layout"),
        }
        twrp = os.path.join(root, "twrp-fajita.img")
        with open(twrp, "wb") as f:
            f.write(b"ANDROID!" + b"TWRP" * 64)
        home = os.path.join(root, "home")
        os.makedirs(home)
        phone = Phone(root)
        env = {**os.environ, "PATH": bin_dir + os.pathsep + os.environ["PATH"], "HOME": home,
               "FAKE_PHONE": phone.dir, "WORK": os.path.join(root, "work")}
        backup = os.path.join(home, "kario-phone-backup", "oneplus-fajita-" + SERIAL)

        def run(*args):
            r = subprocess.run(["sh", SCRIPT, "-y", "-d", images] + list(args), env=env, capture_output=True, text=True)
            return r.returncode, r.stdout + r.stderr

        def run_in(e, d, *args):
            r = subprocess.run(["sh", SCRIPT, "-y", "-d", d] + list(args), env=e, capture_output=True, text=True)
            return r.returncode, r.stdout + r.stderr

        def booted(log):
            """The images fastboot boot started."""
            return [l.split()[2] for l in log if l.startswith("fastboot boot ")]

        def with_cmdline(img, cmdline):
            """The boot image with another command line in its header."""
            return img[:64] + cmdline + bytes(512 - len(cmdline)) + img[576:]

        rc, out = run("flash")
        check(rc != 0 and "no backup" in out and not writes(phone.log()), "flash without a backup is refused, nothing written")
        phone.clear_log()
        rc, out = run("test")
        check(rc != 0 and not writes(phone.log()), "test without a backup is refused, nothing written")
        phone.clear_log()
        rc, out = run("boot-with", "kario.factory=1")
        check(rc != 0 and "no backup" in out and not booted(phone.log()) and not writes(phone.log()),
              "boot-with without a backup is refused, nothing booted")

        phone.clear_log()
        rc, out = run("backup", twrp)
        check(rc == 0, "backup runs: " + out.strip().splitlines()[-1] if out.strip() else "backup runs")
        check(not writes(phone.log()) and phone.parts() == phone.original, "backup writes nothing to the phone")
        check(phone.read("mode") == b"fastboot", "backup leaves the phone in fastboot mode")
        sums = open(os.path.join(backup, "SHA256SUMS")).read()
        names = [l.split("  ")[1] for l in sums.splitlines()]
        backed = EFS + ["boot_a", "boot_b", "dtbo_a", "dtbo_b"]
        check(sorted(n for n in names if n.endswith(".img")) == sorted(p + ".img" for p in backed),
              "the backup has persist, the IMEI's four, OnePlus's two copies of the modem's settings, boot and dtbo of both "
              "slots, not userdata or system")
        check(all(open(os.path.join(backup, p + ".img"), "rb").read() == phone.original[p] for p in backed),
              "every partition copied byte for byte")
        check(all(("gpt-sd%s.bin" % l) in names for l in "abcdef"), "each LUN's GPT copied")
        info = open(os.path.join(backup, "phone.txt")).read()
        check("serial=" + SERIAL in info and "stock-boot=yes" in info, "phone.txt names the phone, its boot is OxygenOS's")

        persist = os.path.join(backup, "persist.img")
        os.chmod(persist, 0o644)
        before = os.path.getmtime(persist)
        phone.clear_log()
        rc, out = run("backup", twrp)
        check(rc == 0 and "never replaced" in out and os.path.getmtime(persist) == before,
              "a second backup replaces nothing")
        check(not any(l.startswith("fastboot boot") for l in phone.log()), "a second backup does not even start TWRP")

        # boot-with (47-6t-checklist-part1.md §14.24, 45-6t-checklist.md §14.64): the build's boot
        # image once, with words after its own command line.
        bootimg = os.path.join(images, "boot-oneplus-fajita.img")
        boot = open(bootimg, "rb").read()
        phone.clear_log()
        rc, out = run("boot-with", "module_blacklist=ipa", "qcom_scm.download_mode=full")
        log = phone.log()
        b = booted(log)
        check(rc == 0 and len(b) == 1 and not writes(log) and phone.parts() == phone.original and phone.read("mode") == b"kario",
              "boot-with boots once and writes nothing to the phone: %s" % b)
        check(phone.read("ram") == with_cmdline(boot, b"root=PARTLABEL=userdata phone.gui=1 module_blacklist=ipa qcom_scm.download_mode=full"),
              "it boots the build's boot image with the words after its own command line, every other byte the same")
        check(b and b[0] != bootimg and not os.path.exists(b[0]) and open(bootimg, "rb").read() == boot,
              "the copy was in a temporary directory, removed again, and the build's image is unchanged")
        check("fajita-flash: slots before boot-with: current-slot a\n" in out
              and "cat /proc/cmdline holds module_blacklist=ipa qcom_scm.download_mode=full" in out,
              "boot-with says the slots' state first and what /proc/cmdline will hold")
        phone.write("mode", b"fastboot")
        # 511 bytes fit in a version 0 header's command line, with its NUL.
        own = len(b"root=PARTLABEL=userdata phone.gui=1 ")
        fits = "x=" + "y" * (511 - own - 2)
        phone.clear_log()
        rc, out = run("boot-with", fits)
        check(rc == 0 and phone.read("ram") == with_cmdline(boot, b"root=PARTLABEL=userdata phone.gui=1 " + fits.encode()),
              "a command line of 511 bytes is taken")
        phone.write("mode", b"fastboot")
        for words, why in ((["phone.gui=1"], "command line already has phone.gui=1"),
                           (["kario.factory=1", "kario.factory=1"], "names kario.factory=1 twice"),
                           (["a b"], "not 'a b'"), ([""], "not ''"), (['x="y'], "not 'x=\"y'"), (["caf\u00e9=1"], "printable ASCII"),
                           ([fits + "y"], "the command line would be 512 bytes")):
            phone.clear_log()
            rc, out = run("boot-with", *words)
            check(rc != 0 and why in out and not booted(phone.log()) and not writes(phone.log()) and phone.read("mode") == b"fastboot",
                  "boot-with %s is refused, nothing booted" % " ".join(repr(w[:20]) for w in words))
        rc, out = run("boot-with")
        check(rc == 2 and not booted(phone.log()), "boot-with without a word is refused")
        # The soak (47-6t-checklist-part1.md §14.38) needs phone.gui=1 replaced:
        # -WORD drops WORD, the rest keeps the image's order. Image 017's own
        # command line.
        own017 = b"root=PARTLABEL=userdata console=ttyMSM0,115200 phone.gui=1 vt.global_cursor_default=0"
        img017 = with_cmdline(boot, own017)
        d017 = images_dir("boot-with-017", img017)
        phone.clear_log()
        rc, out = run_in(env, d017, "boot-with", "-phone.gui=1", "phone.soak=140")
        log = phone.log()
        check(rc == 0 and len(booted(log)) == 1 and not writes(log) and phone.parts() == phone.original
              and phone.read("ram") == with_cmdline(img017, b"root=PARTLABEL=userdata console=ttyMSM0,115200 vt.global_cursor_default=0 phone.soak=140"),
              "boot-with -phone.gui=1 phone.soak=140 boots the image without phone.gui=1, its other words in their order, then phone.soak=140")
        check("cat /proc/cmdline holds phone.soak=140, and no longer phone.gui=1" in out,
              "it says what /proc/cmdline will hold and what it no longer holds")
        phone.write("mode", b"fastboot")
        phone.clear_log()
        rc, out = run_in(env, d017, "boot-with", "-vt.global_cursor_default=0")
        check(rc == 0 and phone.read("ram") == with_cmdline(img017, b"root=PARTLABEL=userdata console=ttyMSM0,115200 phone.gui=1")
              and "cat /proc/cmdline no longer holds vt.global_cursor_default=0" in out,
              "a word can be dropped alone")
        phone.write("mode", b"fastboot")
        twice = with_cmdline(boot, b"console=tty0 root=PARTLABEL=userdata console=tty0 phone.gui=1")
        phone.clear_log()
        rc, out = run_in(env, images_dir("boot-with-twice", twice), "boot-with", "-console=tty0")
        check(rc == 0 and phone.read("ram") == with_cmdline(twice, b"root=PARTLABEL=userdata phone.gui=1"),
              "a word the image has twice is dropped both times")
        phone.write("mode", b"fastboot")
        for words, why in ((["-kario.factory=1"], "command line has no kario.factory=1 to drop"),
                           (["-phone.gui"], "command line has no phone.gui to drop"),
                           (["-phone.gui=1", "phone.gui=1"], "both drops and adds phone.gui=1"),
                           (["-phone.gui=1", "-phone.gui=1"], "names -phone.gui=1 twice"),
                           (["-"], "'-' names none"), (["--"], "command line has no - to drop"),
                           (["--phone.gui=1"], "command line has no -phone.gui=1 to drop")):
            phone.clear_log()
            rc, out = run_in(env, d017, "boot-with", *words)
            check(rc != 0 and why in out and not booted(phone.log()) and not writes(phone.log()) and phone.read("mode") == b"fastboot",
                  "boot-with %s is refused, nothing booted" % " ".join(words))
            phone.write("mode", b"fastboot")
        r = subprocess.run(["sh", SCRIPT, "-n", "-d", d017, "boot-with", "-phone.gui=1", "phone.soak=140"],
                           env={**env, "PATH": os.environ["PATH"]}, capture_output=True, text=True)
        check(r.returncode == 0 and "whose command line is its own without phone.gui=1, then phone.soak=140: "
              "root=PARTLABEL=userdata console=ttyMSM0,115200 vt.global_cursor_default=0 phone.soak=140\n" in r.stdout,
              "a dry run of boot-with says what it drops and adds and prints the new command line: %s"
              % [l for l in r.stdout.splitlines() if l.startswith("# boot-with: ")])
        v1, extra = bytearray(boot), bytearray(boot)
        v1[40] = 1
        extra[608:613] = b"quiet"
        for name, img, why in (("version 1", v1, "header is version 1"),
                               ("an extra command line", extra, "more command line in its header's extra field")):
            d = images_dir("boot-with-" + name.split()[-1], bytes(img))
            phone.clear_log()
            rc, out = run_in(env, d, "boot-with", "kario.factory=1")
            check(rc != 0 and why in out and not booted(phone.log()), "boot-with refuses a header of %s, nothing booted" % name)
        r = subprocess.run(["sh", SCRIPT, "-n", "-d", images, "boot-with", "kario.factory=1"], env={**env, "PATH": os.environ["PATH"]},
                           capture_output=True, text=True)
        fb = [l for l in r.stdout.splitlines() if l.startswith("fastboot ")]
        check(r.returncode == 0 and len(fb) == 1 and fb[0].startswith("fastboot boot ") and fb[0].endswith("/boot-with.img")
              and "# boot-with: a copy of boot-oneplus-fajita.img (in a temporary directory, removed again) whose command line is "
                  "its own, then kario.factory=1: root=PARTLABEL=userdata phone.gui=1 kario.factory=1\n" in r.stdout
              and "the size of each partition" not in r.stdout,
              "a dry run of boot-with needs no phone and no backup, and prints the command line and its one fastboot boot: %s" % fb)

        # uboot-test (39-oneplus-6t.md §5.1): Kario's U-Boot for the 6T,
        # once from RAM; nothing written.
        def uboot_image(name=b"kario-u-boot", cmdline=b"", extra=b"", compatible=b"oneplus,fajita", version=0, gz=True, pad=0):
            """u-boot-oneplus-fajita.img as make yocto-fajita-uboot lays it
            out: gzip of U-Boot with its device tree appended as the
            kernel, an empty cpio archive, no command line."""
            kernel = (b"\x1f\x8b u-boot" if gz else b"u-boot") + b"\xd0\x0d\xfe\xed\0compatible\0" + compatible + b"\0qcom,sdm845\0"
            ramdisk = EMPTY_RAMDISK
            head = struct.pack("<8sIIIIIIIIII16s", b"ANDROID!", len(kernel), 0x8000, len(ramdisk), 0x1000000, 0, 0, 0x100, 4096,
                               version, 0, name) + cmdline + bytes(544 - len(cmdline)) + extra
            page = lambda b: b + b"\0" * (-len(b) % 4096)
            return page(head) + page(kernel) + page(ramdisk) + bytes(pad)

        uboot = uboot_image()
        ud = images_dir("uboot", boot)
        with open(os.path.join(ud, "u-boot-oneplus-fajita.img"), "wb") as f:
            f.write(uboot)
        uimg = os.path.join(ud, "u-boot-oneplus-fajita.img")
        r = subprocess.run(["sh", SCRIPT, "-n", "-d", ud, "uboot-test"], env={**env, "PATH": os.environ["PATH"]},
                           capture_output=True, text=True)
        fb = [l for l in r.stdout.splitlines() if l.startswith("fastboot ")]
        check(r.returncode == 0 and fb == ["fastboot boot " + uimg] and "# dry run of uboot-test" in r.stdout
              and "# slots before uboot-test" in r.stdout,
              "a dry run of uboot-test needs no phone and no backup, and prints its one fastboot boot of the build's U-Boot: %s" % fb)
        phone.clear_log()
        rc, out = run_in(env, ud, "-b", os.path.join(root, "no-backup"), "uboot-test")
        check(rc != 0 and "no backup" in out and not booted(phone.log()) and not writes(phone.log()),
              "uboot-test without a backup is refused, nothing booted")
        phone.clear_log()
        slots = phone.slots()
        rc, out = run_in(env, ud, "uboot-test")
        log = phone.log()
        check(rc == 0 and booted(log) == [uimg] and not writes(log) and phone.parts() == phone.original
              and phone.slots() == slots and phone.read("ram") == uboot,
              "uboot-test boots the build's U-Boot once and writes nothing, not even the slots' attributes: %s" % booted(log))
        check("fajita-flash: slots before uboot-test: current-slot a\n" in out and "it verifies boot_a against Kario's AVB key" in out
              and "kario_boot: started by ABL" in out,
              "uboot-test says the slots' state first, which slot U-Boot boots and what the panel shows")
        phone.write("mode", b"fastboot")
        other = os.path.join(root, "other-u-boot.img")
        with open(other, "wb") as f:
            f.write(uboot)
        phone.clear_log()
        rc, out = run_in(env, ud, "uboot-test", other)
        check(rc == 0 and booted(phone.log()) == [other], "uboot-test IMG boots that image")
        phone.write("mode", b"fastboot")
        phone.clear_log()
        rc, out = run_in(env, images, "uboot-test")
        check(rc != 0 and "u-boot-oneplus-fajita.img (make yocto-fajita-uboot builds it" in out and not booted(phone.log()),
              "uboot-test without the build's U-Boot says what builds it, nothing booted")
        for what, img, why in (
                ("Kario's own boot image", boot, "is not Kario's U-Boot (its header names the board '', not kario-u-boot"),
                ("a command line", uboot_image(cmdline=b"root=/dev/sda17"), "has a command line in its header"),
                ("an extra command line", uboot_image(extra=b"quiet"), "has a command line in its header"),
                ("header version 2", uboot_image(version=2), "header is version 2, not 0"),
                ("a kernel that is not gzip", uboot_image(gz=False), "kernel is not gzip-compressed U-Boot"),
                ("the OnePlus 6's U-Boot", uboot_image(compatible=b"oneplus,enchilada"), "its device tree says oneplus,enchilada"),
                ("an image over 64 MiB", uboot_image(pad=64 * MIB), "more than the 64 MiB of a boot partition"),
                ("not a boot image", b"\x7fELF" + uboot[4:], "is not an Android boot image")):
            bad = os.path.join(root, "bad-u-boot.img")
            with open(bad, "wb") as f:
                f.write(img)
            phone.clear_log()
            rc, out = run_in(env, ud, "uboot-test", bad)
            r = subprocess.run(["sh", SCRIPT, "-n", "-d", ud, "uboot-test", bad], env={**env, "PATH": os.environ["PATH"]},
                               capture_output=True, text=True)
            check(rc != 0 and why in out and "nothing booted" in out and not booted(phone.log()) and not writes(phone.log())
                  and r.returncode != 0 and why in r.stderr,
                  "uboot-test refuses %s, nothing booted, dry runs too" % what)
        for args, why in ((["uboot-test", uimg, uimg], "Puts the Kario image"), (["--slot", "a", "uboot-test"], "--slot is for test and flash")):
            phone.clear_log()
            rc, out = run_in(env, ud, *args)
            check(rc != 0 and why in out and not booted(phone.log()), "uboot-test refuses %s" % " ".join(args[:2]))

        for what, (d, why) in others.items():
            for cmd in (["flash"], ["test"], ["boot-with", "kario.factory=1"]):
                if cmd[0] != "flash" and "userdata" in what:
                    continue
                phone.clear_log()
                r = subprocess.run(["sh", SCRIPT, "-y", "-d", d] + cmd, env=env, capture_output=True, text=True)
                check(r.returncode != 0 and why in r.stderr and not writes(phone.log()) and not booted(phone.log())
                      and phone.parts() == phone.original,
                      "%s refuses %s, nothing written" % (cmd[0], what))
            r = subprocess.run(["sh", SCRIPT, "-n", "-d", d, "flash"], env=env, capture_output=True, text=True)
            check(r.returncode != 0 and why in r.stderr, "a dry run refuses %s too" % what)

        phone.clear_log()
        rc, out = run("flash")
        check(rc == 0, "flash with the backup runs")
        check("tools/phone-chroot/kario-phone.sh --whole --sku oneplus-fajita-t9 push setup selftest pixel collect" in out,
              "flash names the whole phone's test that comes next")
        lines = out.splitlines()
        up = [i for i, l in enumerate(lines) if l.startswith("fajita-flash: once Kario is up, ")]
        hint = lines[up[0]:up[0] + 2] if len(up) == 1 else []
        check(len(hint) == 2
              and hint[0].startswith("fajita-flash: once Kario is up, test a development image as it is, as root over bring-up's USB "
                                     "network (ssh root@172.16.42.1): tools/phone-chroot/kario-phone.sh --whole ")
              and hint[1].startswith("fajita-flash: a user image (make product) lets no one in as root and has no bring-up network, "
                                     "so test the development image of the same commit; ")
              and "kario device logs in as the developer account" in hint[1] and hint[1].endswith(" (27-usb-typec.md §4.2)"),
              "its hint fits both kinds of image: the whole phone's test as root on a development image, kario device as the "
              "developer account on a user image: %s" % hint)
        w = writes(phone.log())
        check(w == ["fastboot erase dtbo_a", "fastboot erase dtbo_b",
                    "fastboot -S 64M flash boot_a " + os.path.join(images, "boot-oneplus-fajita.img"),
                    "fastboot -S 64M flash boot_b " + os.path.join(images, "boot-oneplus-fajita.img"),
                    "fastboot -S 64M flash userdata " + os.path.join(images, "phone-image-oneplus-fajita.rootfs.ext4.sparse"),
                    "fastboot --set-active=a"],
              "flash erases dtbo, writes boot_a, boot_b and userdata in downloads of at most 64M, makes the slot it booted "
              "active again, and nothing else")
        check(phone.slots()["a"] == {"unbootable": False, "retry": 7, "successful": False}
              and phone.slots()["b"]["successful"], "set_active gave slot a all its tries, slot b is untouched")
        check(all(phone.read("parts/" + p) == phone.original[p] for p in EFS + KEPT + ["system_a", "system_b"]),
              "flash leaves persist, the IMEI's partitions, the system slots and what the table keeps alone")
        check("layout=userdata" in open(os.path.join(backup, "kario.txt")).read(), "flash notes the layout beside the backup")
        check("fastboot getvar partition-size:userdata" in phone.log(), "flash reads userdata's size first")
        before, _, after = out.partition("fajita-flash: slots after flash: current-slot a\n")
        log = phone.log()
        check("fajita-flash: slots before flash: current-slot a\nfajita-flash:   slot a: unbootable no, retry-count 7, successful yes\n"
              "fajita-flash:   slot b: unbootable no, retry-count 7, successful yes\n" in before
              and after.startswith("fajita-flash:   slot a: unbootable no, retry-count 7, successful no\n")
              and log.index("fastboot getvar slot-successful:b") < log.index(writes(log)[0])
              and len(log) - log[::-1].index("fastboot getvar slot-successful:b") > log.index("fastboot --set-active=a"),
              "flash says the slots' state before it writes anything and after set_active: %s" % after.splitlines()[:1])

        phone.write("mode", b"fastboot")
        phone.clear_log()
        rc, out = run("restore")
        check(rc != 0 and "restore wants --stock DIR" in out and not writes(phone.log()),
              "restore without --stock is refused, even with the backup's boot and dtbo: nothing written")

        # A slot whose tries failed boots spent: ABL marks it unbootable and
        # refuses even fastboot boot ("Load Error") until set_active, as on
        # the 6T of 2026-11-24 (39-oneplus-6t.md §8.2).
        spent = {"a": {"unbootable": True, "retry": 0, "successful": False}, "b": {"unbootable": True, "retry": 0, "successful": False}}
        stuck = Phone(os.path.join(root, "stuck"))
        stuck.slots(spent)
        envs = {**env, "FAKE_PHONE": stuck.dir}
        r = subprocess.run(["fastboot", "boot", os.path.join(images, "boot-oneplus-fajita.img")], env=envs, capture_output=True, text=True)
        check(r.returncode != 0 and "Load Error" in r.stderr, "the stand-in refuses fastboot boot from an unbootable slot")
        stuck.clear_log()
        rc, out = run_in(envs, images, "boot-with", "kario.factory=1")
        check(rc != 0 and "slot a, the one ABL boots, is marked unbootable" in out and "fajita-flash.sh test makes it active again" in out
              and not booted(stuck.log()) and not writes(stuck.log()) and stuck.slots() == spent,
              "boot-with where ABL boots a slot marked unbootable is refused: nothing booted, the slots as they were")
        stuck.clear_log()
        rc, out = run_in(envs, ud, "uboot-test")
        check(rc != 0 and "slot a, the one ABL boots, is marked unbootable" in out and not booted(stuck.log())
              and not writes(stuck.log()) and stuck.slots() == spent,
              "uboot-test where ABL boots a slot marked unbootable is refused: nothing booted, the slots as they were")
        stuck.clear_log()
        rc, out = run_in(envs, images, "test")
        log = stuck.log()
        check(rc == 0 and "fastboot --set-active=a" in log and "fastboot boot " + os.path.join(images, "boot-oneplus-fajita.img") in log
              and log.index("fastboot --set-active=a") < log.index("fastboot boot " + os.path.join(images, "boot-oneplus-fajita.img"))
              and stuck.read("mode") == b"kario", "test makes the unbootable slot active, then boots Kario from it")
        check(stuck.slots()["a"] == {"unbootable": False, "retry": 7, "successful": False} and stuck.slots()["b"] == spent["b"],
              "set_active cleared slot a's unbootable mark and gave it its tries back, slot b untouched")
        stuck.write("mode", b"fastboot")
        stuck.slots(spent)
        rc, out = run_in(envs, images, "flash")
        check(rc == 0 and stuck.slots()["a"]["retry"] == 7 and not stuck.slots()["a"]["unbootable"],
              "flash leaves the slot it wrote bootable, with all its tries")

        data = bytearray(open(persist, "rb").read())
        data[0] ^= 1
        open(persist, "wb").write(bytes(data))
        phone.write("mode", b"fastboot")
        phone.clear_log()
        rc, out = run("flash")
        check(rc != 0 and not writes(phone.log()), "a changed backup is refused, nothing written")
        data[0] ^= 1
        open(persist, "wb").write(bytes(data))

        other = Phone(os.path.join(root, "other"), serial="ffff0000")
        env2 = {**env, "FAKE_PHONE": other.dir}
        r = subprocess.run(["sh", SCRIPT, "-y", "-d", images, "-b", backup, "flash"], env=env2, capture_output=True, text=True)
        check(r.returncode != 0 and not writes(other.log()), "another phone's backup is refused, nothing written")

        lost = Phone(os.path.join(root, "lost"))
        for p in EFS:
            lost.write("parts/" + p, b"\0" * PART_BYTES)
        env3 = {**env, "FAKE_PHONE": lost.dir}
        r = subprocess.run(["sh", SCRIPT, "-y", "-d", images, "restore-efs", twrp], env=env3, capture_output=True, text=True)
        check(r.returncode == 0 and all(lost.read("parts/" + p) == phone.original[p] for p in EFS),
              "restore-efs writes persist, the IMEI's partitions and OnePlus's copies of the modem's settings back")
        check(lost.read("parts/boot_a") == lost.original["boot_a"] and lost.read("mode") == b"fastboot",
              "restore-efs touches nothing else and ends in fastboot mode")

        kario = Phone(os.path.join(root, "kario"))
        kario.write("parts/boot_a", open(os.path.join(images, "boot-oneplus-fajita.img"), "rb").read())
        env4 = {**env, "FAKE_PHONE": kario.dir, "HOME": os.path.join(root, "home4")}
        os.makedirs(env4["HOME"])
        r = subprocess.run(["sh", SCRIPT, "-y", "-d", images, "backup", twrp], env=env4, capture_output=True, text=True)
        check(r.returncode == 0, "a backup taken over Kario runs")
        kario.clear_log()
        r = subprocess.run(["sh", SCRIPT, "-y", "-d", images, "restore"], env=env4, capture_output=True, text=True)
        check(r.returncode != 0 and not writes(kario.log()), "restore refuses a backup whose boot is Kario's")
        # Only boot and dtbo, as restore took them before report 011.
        stock = os.path.join(root, "stock")
        os.makedirs(stock)
        shutil.copyfile(os.path.join(phone.dir, "parts", "boot_a"), os.path.join(stock, "boot.img"))
        shutil.copyfile(os.path.join(phone.dir, "parts", "dtbo_a"), os.path.join(stock, "dtbo.img"))
        r = subprocess.run(["sh", SCRIPT, "-y", "-d", images, "--stock", stock, "restore"], env=env4, capture_output=True, text=True)
        check(r.returncode != 0 and "has no vbmeta.img" in r.stderr and "nothing written" in r.stderr and not writes(kario.log()),
              "restore --stock with only boot.img and dtbo.img is refused, nothing written")

        # A backup taken by hand after the phone had lost boot_a (Nura's boot
        # in it) and dtbo (erased), as on a 6T (39-oneplus-6t.md §9.1).
        def hand_backup(name, phone_, parts, stock_boot):
            home_ = os.path.join(root, name)
            d = os.path.join(home_, "kario-phone-backup", "oneplus-fajita-" + SERIAL)
            os.makedirs(d)
            for p, data in parts.items():
                with open(os.path.join(d, p + ".img"), "wb") as f:
                    f.write(phone_.original[p] if data is None else data)
            with open(os.path.join(d, "phone.txt"), "w") as f:
                f.write("serial=%s\nstock-boot=%s\n" % (SERIAL, stock_boot))
            sums = "".join("%s  %s.img\n" % (hashlib.sha256(open(os.path.join(d, p + ".img"), "rb").read()).hexdigest(), p)
                           for p in parts)
            with open(os.path.join(d, "SHA256SUMS"), "w") as f:
                f.write(sums)
            return {**env, "FAKE_PHONE": phone_.dir, "HOME": home_}

        nura = Phone(os.path.join(root, "nura-phone"))
        envn = hand_backup("home-nura", nura, {**{p: None for p in EFS}, "boot_b": None}, "no")
        rc, out = run_in(envn, images, "flash")
        check(rc == 0 and all("the backup has no %s.img" % p in out for p in ("boot_a", "dtbo_a", "dtbo_b"))
              and "the backup has no boot_b.img" not in out,
              "flash takes a backup without boot_a, dtbo_a and dtbo_b, saying so")
        nura.write("mode", b"fastboot")
        nura.clear_log()
        rc, out = run_in(envn, images, "restore")
        check(rc != 0 and "restore wants --stock DIR" in out and not writes(nura.log()),
              "restore from it without --stock is refused, nothing written")
        noefs = Phone(os.path.join(root, "noefs-phone"))
        envx = hand_backup("home-noefs", noefs, {p: None for p in EFS if p != "fsc"}, "no")
        rc, out = run_in(envx, images, "flash")
        check(rc != 0 and "no backup of phone" in out and not writes(noefs.log()), "a backup without fsc, one of the phone's own, is refused")

        # The A/B layout (43-phone-partitions.md): the same backup, another
        # phone with the same serial.
        abboot_data = boot_image(b"root=/dev/dm-0 phone.gui=1 phone.layout=ab", b"oneplus,fajita", AB_RAMDISK)
        ab = images_dir("ab", boot_image(b"root=PARTLABEL=userdata phone.gui=1", b"oneplus,fajita"), abboot=abboot_data)
        abboot = os.path.join(ab, "phone-image-oneplus-fajita.rootfs.abboot")
        slotimg = os.path.join(ab, "phone-image-oneplus-fajita.rootfs.ext4.verity.sparse")
        # One slot only, the other and userdata left as they are; both slots
        # marked successful here, so the current one.
        want_ab = ["fastboot erase dtbo_a", "fastboot -S 64M flash boot_a " + abboot, "fastboot -S 64M flash system_a " + slotimg,
                   "fastboot --set-active=a"]
        slot_b = ["fastboot erase dtbo_b", "fastboot -S 64M flash boot_b " + abboot, "fastboot -S 64M flash system_b " + slotimg]

        def ab_phone(name, sizes=None):
            p = Phone(os.path.join(root, name))
            if sizes is not None:
                p.sizes(sizes)
            return p, {**env, "FAKE_PHONE": p.dir}

        r = subprocess.run(["sh", SCRIPT, "-n", "-d", ab, "--layout", "ab", "flash"], env={**env, "PATH": os.environ["PATH"]},
                           capture_output=True, text=True)
        fb = [l for l in r.stdout.splitlines() if l.startswith("fastboot ")]
        check(r.returncode == 0 and fb == slot_b + ["fastboot --set-active=b", "fastboot reboot"],
              "a dry run of the A/B layout lists one slot's fastboot commands (slot a taken for the one marked successful): %s" % fb)
        check("# write system_b: phone-image-oneplus-fajita.rootfs.ext4.verity.sparse, 8192000 bytes "
              "(partition-size:system_b must be at least that)\n" in r.stdout and "# erase dtbo_b\n" in r.stdout
              and "# erase userdata\n" not in r.stdout and "# write system_a" not in r.stdout
              and "# slot b gets this build; slot a, marked successful, stays as it is (boot_a dtbo_a system_a), and userdata with it" in r.stdout,
              "the dry run says each partition written, the image's size and what it is checked against, and what stays")
        kept = [l for l in r.stdout.splitlines() if l.startswith("# kept, never written: ")]
        check(kept and "vbmeta_a" in kept[0] and "vendor_b" in kept[0] and " userdata " in kept[0] and "persist" not in kept[0]
              and "system_a" not in kept[0]
              and "# the phone's own, never written (in the backup): %s\n" % " ".join(EFS) in r.stdout,
              "the dry run lists what is kept, userdata too, and the phone's own partitions")
        r = subprocess.run(["sh", SCRIPT, "-n", "-d", ab, "--layout", "ab", "--slot", "a", "flash"], env={**env, "PATH": os.environ["PATH"]},
                           capture_output=True, text=True)
        fb = [l for l in r.stdout.splitlines() if l.startswith("fastboot ")]
        check(r.returncode == 0 and fb == want_ab + ["fastboot reboot"], "a dry run with --slot a lists slot a's: %s" % fb)

        abphone, envab = ab_phone("abphone")
        rc, out = run_in(envab, images, "--layout", "ab", "flash")
        check(rc != 0 and "rootfs.abboot" in out and not writes(abphone.log()), "--layout ab without its images is refused, nothing written")
        mixed = images_dir("mixed", abboot_data)
        rc, out = run_in(envab, mixed, "flash")
        check(rc != 0 and "is the A/B layout's boot image: --layout ab" in out and not writes(abphone.log()),
              "the A/B layout's boot image is refused in the userdata layout")
        plain = images_dir("plain", boot_image(b"phone.gui=1", b"oneplus,fajita"), abboot=boot_image(b"phone.gui=1", b"oneplus,fajita"))
        rc, out = run_in(envab, plain, "--layout", "ab", "flash")
        check(rc != 0 and "not the A/B layout's boot image" in out and not writes(abphone.log()),
              "a boot image without phone.layout=ab is refused in the A/B layout")
        nodesc = images_dir("nodesc", boot_image(b"phone.gui=1", b"oneplus,fajita"),
                            abboot=boot_image(b"root=/dev/dm-0 phone.gui=1 phone.layout=ab", b"oneplus,fajita"))
        rc, out = run_in(envab, nodesc, "--layout", "ab", "flash")
        check(rc != 0 and "ramdisk holds no verity descriptor of the root" in out and not writes(abphone.log()),
              "an A/B boot image whose ramdisk has no root descriptor is refused")

        abphone.clear_log()
        rc, out = run_in(envab, ab, "--layout", "ab", "flash")
        check(rc == 0, "flash in the A/B layout runs: " + out.strip().splitlines()[-1])
        check(writes(abphone.log()) == want_ab, "it erases slot a's dtbo, writes its boot and system, makes it active again, "
                                                "nothing else: %s" % writes(abphone.log()))
        check(abphone.read("parts/system_a") == open(slotimg, "rb").read() and abphone.read("parts/boot_a") == abboot_data
              and all(abphone.read("parts/" + p) == abphone.original[p] for p in ("boot_b", "dtbo_b", "system_b", "userdata")),
              "system_a holds the slot image, boot_a the A/B boot image; slot b's boot, dtbo and system and userdata are as they were")
        check(all(abphone.read("parts/" + p) == abphone.original[p] for p in EFS + KEPT),
              "the A/B layout leaves persist, the IMEI's partitions, vbmeta, misc, the modem's, vendor and frp alone")
        check(abphone.slots()["b"]["successful"] and "slot a gets this build; slot b, marked successful, stays as it is (boot_b dtbo_b system_b)" in out,
              "slot b keeps its successful mark (no set_active), and flash says why it stays")
        sized = [l for l in abphone.log() if "partition-size:" in l]
        first = abphone.log().index(writes(abphone.log())[0])
        check(all(abphone.log().index(l) < first for l in sized) and len(sized) == 3,
              "every partition it changes is sized before the first write: %s" % sized)
        noted = open(os.path.join(backup, "kario.txt")).read()
        check("layout=ab\n" in noted and "slot=a\n" in noted, "the A/B layout and its slot noted beside the backup")

        abphone.write("mode", b"fastboot")
        abphone.clear_log()
        rc, out = run_in(envab, ab, "--layout", "ab", "test")
        check(rc == 0 and writes(abphone.log()) == ["fastboot erase dtbo_a", "fastboot --set-active=a"] and "fastboot boot " + abboot in abphone.log()
              and "fajita-flash: slots before test: current-slot a" in out and "fajita-flash: slots after set_active, before the boot: current-slot a" in out,
              "test in the A/B layout boots its boot image, writes nothing but the slot's dtbo and attributes, and says the slots' state")
        abphone.write("mode", b"fastboot")
        abphone.clear_log()
        rc, out = run_in(envab, ab, "--layout", "ab", "boot-with", "qcom_scm.download_mode=full")
        check(rc == 0 and not writes(abphone.log()) and len(booted(abphone.log())) == 1
              and abphone.read("ram") == with_cmdline(abboot_data, b"root=/dev/dm-0 phone.gui=1 phone.layout=ab qcom_scm.download_mode=full"),
              "boot-with in the A/B layout boots the A/B boot image with the word appended, and writes nothing")
        abphone.write("mode", b"fastboot")
        abphone.clear_log()
        rc, out = run_in(envab, ab, "--layout", "ab", "boot-with", "-phone.gui=1", "phone.soak=140")
        check(rc == 0 and not writes(abphone.log()) and len(booted(abphone.log())) == 1
              and abphone.read("ram") == with_cmdline(abboot_data, b"root=/dev/dm-0 phone.layout=ab phone.soak=140"),
              "boot-with -phone.gui=1 phone.soak=140 in the A/B layout keeps root= and phone.layout=ab in their order, and writes nothing")

        small, envs = ab_phone("small", {**SIZES, "system_a": 4 * MIB})
        rc, out = run_in(envs, ab, "--layout", "ab", "flash")
        check(rc != 0 and "system_a is 4194304 bytes, phone-image-oneplus-fajita.rootfs.ext4.verity.sparse needs 8192000: nothing written" in out
              and not writes(small.log()) and small.parts() == small.original, "a system slot too small is refused before anything is written")
        missing, envm = ab_phone("missing", {k: v for k, v in SIZES.items() if k != "system_a"})
        rc, out = run_in(envm, ab, "--layout", "ab", "flash")
        check(rc != 0 and "the phone reports no partition system_a" in out and not writes(missing.log()),
              "a phone without system_a is refused, nothing written")

        # Never two untried slots (39-oneplus-6t.md §8.2): the 6T of report
        # 015 got the A/B build in both slots and userdata erased, never
        # started, and ABL spent both slots' tries. Here an A/B build that
        # does not start goes into one slot; ABL falls back to the other.
        fails = images_dir("ab-fails", boot_image(b"root=PARTLABEL=userdata phone.gui=1", b"oneplus,fajita"),
                           abboot=boot_image(b"root=/dev/dm-0 phone.gui=1 phone.layout=ab kario-test=fails", b"oneplus,fajita", AB_RAMDISK))
        failboot = os.path.join(fails, "phone-image-oneplus-fajita.rootfs.abboot")
        oosab = stock_set(os.path.join(root, "oos-ab"), "11.1.2.2")
        good, spent_slot = {"unbootable": False, "retry": 7, "successful": True}, {"unbootable": False, "retry": 7, "successful": False}

        def oxygen_phone(name):
            """OxygenOS 11.1.2.2 in both slots, started last from slot b
            (a restore, 39-oneplus-6t.md §15.2), its /data an ext4."""
            p, e = ab_phone(name)
            for s in "ab":
                for q in STOCK:
                    p.write("parts/%s_%s" % (q, s), open(os.path.join(oosab, q + ".img"), "rb").read())
            p.write("parts/userdata", bytes(1080) + b"\x53\xef" + bytes(4096))
            p.write("active", b"b")
            p.slots({"a": spent_slot, "b": good})
            p.original = p.parts()
            return p, e

        oxy, envo = oxygen_phone("ab-oxygen")
        rc, out = run_in(envo, fails, "--layout", "ab", "flash")
        log = oxy.log()
        check(rc == 0 and writes(log) == ["fastboot erase dtbo_a", "fastboot -S 64M flash boot_a " + failboot,
                                         "fastboot -S 64M flash system_a " + os.path.join(fails, os.path.basename(slotimg)),
                                         "fastboot --set-active=a"],
              "with OxygenOS started last from slot b, the A/B build goes into slot a only: %s" % writes(log))
        check(oxy.read("booted") == b"oxygenos b 11.1.2.2" and oxy.slots()["a"]["unbootable"] and oxy.slots()["b"]["successful"],
              "it does not start; ABL spends slot a's tries and falls back to OxygenOS in slot b: %s" % oxy.read("booted").decode())
        check(all(oxy.read("parts/" + p) == oxy.original[p] for p in ["userdata"] + ["%s_b" % q for q in STOCK]),
              "slot b's five partitions and OxygenOS's /data are as they were")
        # Once more, with ABL now on slot b: the slot written is still a.
        oxy.write("mode", b"fastboot")
        oxy.clear_log()
        rc, out = run_in(envo, ab, "--layout", "ab", "flash")
        check(rc == 0 and writes(oxy.log()) == want_ab and oxy.read("booted") == b"other a"
              and all(oxy.read("parts/" + p) == oxy.original[p] for p in ["userdata"] + ["%s_b" % q for q in STOCK])
              and "fajita-flash: slots before flash: current-slot b" in out,
              "flashed again after the fallback it writes slot a again, not slot b, which ABL boots now: %s" % writes(oxy.log()))

        # Kario in the userdata layout in both slots, started from slot a (as
        # 011's trial image): the A/B build goes into slot b, and slot a,
        # with its root file system on userdata, starts after it.
        old, envk = ab_phone("ab-kario")
        kario_boot = open(os.path.join(images, "boot-oneplus-fajita.img"), "rb").read()
        for s in "ab":
            old.write("parts/boot_" + s, kario_boot)
            old.write("parts/dtbo_" + s, b"")
        old.write("parts/userdata", sparse(1000, b"kario userdata"))
        old.slots({"a": good, "b": spent_slot})
        old.original = old.parts()
        rc, out = run_in(envk, fails, "--layout", "ab", "flash")
        check(rc == 0 and [l.split()[-2] for l in writes(old.log()) if " flash " in l] == ["boot_b", "system_b"]
              and old.read("booted") == b"other a" and old.slots()["b"]["unbootable"]
              and all(old.read("parts/" + p) == old.original[p] for p in ("boot_a", "system_a", "userdata")),
              "with Kario's userdata layout started from slot a, the A/B build goes into slot b, and slot a starts again "
              "with its root on userdata: %s" % old.read("booted").decode())

        # Neither slot marked successful (after a restore, before OxygenOS
        # started): none is known to start, so nothing is written unless
        # --slot names the slot.
        none, envn2 = ab_phone("ab-none")
        none.slots({"a": spent_slot, "b": spent_slot})
        rc, out = run_in(envn2, ab, "--layout", "ab", "flash")
        check(rc != 0 and "refusing: neither slot is marked successful" in out and not writes(none.log()) and none.parts() == none.original,
              "with neither slot marked successful flash is refused, nothing written")
        rc, out = run_in(envn2, ab, "--layout", "ab", "--slot", "b", "flash")
        check(rc == 0 and writes(none.log()) == slot_b + ["fastboot --set-active=a", "fastboot --set-active=b"]
              and "slot a is not marked successful either (--slot b)" in out and none.slots()["a"]["retry"] == 7,
              "--slot b writes slot b and gives slot a its tries back first, with a warning: %s" % writes(none.log()))
        only, envo2 = ab_phone("ab-only")
        only.slots({"a": good, "b": spent_slot})
        rc, out = run_in(envo2, ab, "--layout", "ab", "--slot", "a", "flash")
        check(rc != 0 and "slot a is the only slot marked successful" in out and not writes(only.log()),
              "--slot naming the only slot marked successful is refused, nothing written")
        dead, envd = ab_phone("ab-dead")
        dead.slots(spent)
        rc, out = run_in(envd, ab, "--layout", "ab", "flash")
        check(rc != 0 and "both slots are unbootable" in out and "--set-active=b, then --set-active=a" in out and not writes(dead.log()),
              "with both slots unbootable it says how to get out (39-oneplus-6t.md §8.2), and writes nothing")

        # slots: the slots' state, nothing written.
        dead.clear_log()
        rc, out = run_in(envd, ab, "slots")
        check(rc == 0 and "fajita-flash: slots: current-slot a\n" in out
              and "fajita-flash:   slot a: unbootable yes, retry-count 0, successful no\n" in out
              and "fajita-flash:   slot b: unbootable yes, retry-count 0, successful no\n" in out and not writes(dead.log()),
              "slots prints current-slot and each slot's unbootable, retry-count and successful, and writes nothing")
        r = subprocess.run(["sh", SCRIPT, "-n", "slots"], env={**env, "PATH": os.environ["PATH"]}, capture_output=True, text=True)
        check(r.returncode == 0 and "# slots: fastboot getvar current-slot" in r.stdout, "a dry run of slots needs no phone")
        for args, why in ((["--slot", "b", "flash"], "--slot is for the A/B layout"), (["--layout", "ab", "--slot", "c", "flash"], "--slot is a or b"),
                          (["--slot", "a", "slots"], "--slot is for test and flash"),
                          (["--layout", "ab", "--slot", "a", "boot-with", "kario.factory=1"], "--slot is for test and flash")):
            rc, out = run_in(envd, ab, *args)
            check(rc != 0 and why in out and not writes(dead.log()), "%s is refused" % " ".join(args))
        tiny, envt = ab_phone("tiny", {**SIZES, "userdata": 1 * MIB})
        rc, out = run_in(envt, images, "flash")
        check(rc != 0 and "userdata is 1048576 bytes" in out and not writes(tiny.log()), "a userdata too small for the image is refused")

        # Whatever the table says, the phone's own partitions and the
        # firmware are never written.
        table = subprocess.run([sys.executable, SKU, "partitions", "oneplus-fajita"], capture_output=True, text=True, check=True).stdout
        for what, layout, old, new in (("persist as the data", "userdata", "userdata data write rootfs", "persist data write rootfs"),
                                       ("modem_a as a root slot", "ab", "system_a root write slot", "modem_a root write slot"),
                                       ("fsg erased", "userdata", "dtbo_b dtbo erase -", "fsg dtbo erase -")):
            t = table if layout == "userdata" else subprocess.run([sys.executable, SKU, "partitions", "oneplus-fajita", "ab"],
                                                                 capture_output=True, text=True, check=True).stdout
            path = os.path.join(root, "table-" + what.split()[0])
            with open(path, "w") as f:
                f.write(t.replace(old, new))
            bad, envb = ab_phone("bad-" + what.split()[0])
            for dry in ([], ["-n"]):
                r = subprocess.run(["sh", SCRIPT, "-y", "-d", ab, "--layout", layout] + dry + ["flash"],
                                   env={**envb, "PHONE_PARTITIONS": path}, capture_output=True, text=True)
                check(r.returncode != 0 and "refusing: the partition table lets a flash change " + new.split()[0] in r.stderr
                      and not writes(bad.log()) and bad.parts() == bad.original,
                      "a table with %s is refused%s, nothing written" % (what, " in a dry run" if dry else ""))
        test_rmtfs(root, env, images_dir, boot_image, hand_backup, ab_phone, run_in)
        test_self_backup(root, env, images_dir, boot_image, hand_backup, run_in, twrp)
        test_super(root, ab_phone, ab, abboot, run_in)

        test_restore(root, env, images, hand_backup)
        # Back to OxygenOS from the A/B layout: the same five images to
        # both slots, the A/B layout's root in system_a and system_b
        # replaced.
        oos = os.path.join(root, "oos-11.1.2.2")
        abphone.write("mode", b"fastboot")
        abphone.clear_log()
        if MKE2FS:
            rc, out = run_in(envab, ab, "--stock", oos, "restore")
            check(rc == 0 and all(abphone.read("parts/%s_%s" % (p, s)) == open(os.path.join(oos, p + ".img"), "rb").read()
                                  for p in STOCK for s in "ab")
                  and abphone.read("booted").startswith(b"oxygenos ") and not os.path.exists(os.path.join(backup, "kario.txt")),
                  "restore after the A/B layout writes the package to both slots, its system over Kario's root, and OxygenOS starts")
            check(all(abphone.read("parts/" + p) == abphone.original[p] for p in EFS + ["misc", "modem_a", "modem_b", "frp"]),
                  "restore leaves persist, the IMEI's partitions, misc, the modem's and frp alone")
        else:
            skip("restore after the A/B layout")

        r = subprocess.run(["sh", SCRIPT, "-n", "-d", images, "flash"], env={**env, "PATH": os.environ["PATH"]},
                           capture_output=True, text=True)
        fb = [l for l in r.stdout.splitlines() if l.startswith("fastboot ")]
        check(r.returncode == 0 and "flash boot_a" in r.stdout and fb[-2:] == ["fastboot --set-active=a", "fastboot reboot"]
              and "# slots before flash: fastboot getvar current-slot" in r.stdout and "# slots after flash: " in r.stdout,
              "a dry run needs no phone and no backup, and lists the set_active and where the slots are read")

        # tools/sku.py imports tomllib: a python3 older than 3.11 (Ubuntu
        # 22.04's 3.10) is named, not left to a traceback and "gives no
        # partitions".
        oldpy = os.path.join(root, "oldpython")
        os.makedirs(oldpy)
        with open(os.path.join(oldpy, "python3"), "w") as f:
            f.write("#!/bin/sh\ncase \"$*\" in\n"
                    "*tomllib*) echo \"ModuleNotFoundError: No module named 'tomllib'\" >&2; exit 1 ;;\n"
                    "*platform*) echo 3.10.12 ;;\n"
                    "*) exit 1 ;;\nesac\n")
        os.chmod(os.path.join(oldpy, "python3"), 0o755)
        r = subprocess.run(["sh", SCRIPT, "-n", "-d", images, "flash"], env={**env, "PATH": oldpy + os.pathsep + os.environ["PATH"]},
                           capture_output=True, text=True)
        check(r.returncode != 0 and "python3 is 3.10.12" in r.stderr and "needs 3.11 or later" in r.stderr
              and "gives no partitions" not in r.stderr, "a python3 older than 3.11 is named: %s" % r.stderr.strip()[-160:])

        # Downloads of at most --chunk; a phone whose USB drops a download
        # over 100M (a 6T dropped the userdata image's first 512M after
        # 471 MB) takes the default, not 512M.
        r = subprocess.run(["sh", SCRIPT, "-n", "-d", images, "--chunk", "16M", "flash"], env={**env, "PATH": os.environ["PATH"]},
                           capture_output=True, text=True)
        fb = [l for l in r.stdout.splitlines() if l.startswith("fastboot ") and " flash " in l]
        check(r.returncode == 0 and len(fb) == 3 and all(l.startswith("fastboot -S 16M flash ") for l in fb), "--chunk 16M: %s" % fb)
        for i, bad_chunk in enumerate(("0", "64MB", "1.5G", "M", "", "64M; reboot")):
            usb, envu = ab_phone("chunk-%d" % i)
            rc, out = run_in(envu, images, "--chunk", bad_chunk, "flash")
            check(rc != 0 and "--chunk is a size such as 64M" in out and not writes(usb.log()), "--chunk %r is refused, nothing written" % bad_chunk)
        big = images_dir("big", boot_image(b"root=PARTLABEL=userdata phone.gui=1", b"oneplus,fajita"), sparse(30000, b"kario userdata"))
        bigdata = os.path.join(big, "phone-image-oneplus-fajita.rootfs.ext4.sparse")
        usb, envu = ab_phone("usb")
        envu["FAKE_USB_MAX"] = "100M"
        rc, out = run_in(envu, big, "flash")
        check(rc == 0 and usb.read("parts/userdata") == open(bigdata, "rb").read(),
              "flash writes a 117 MiB userdata image to a phone that drops downloads over 100M")
        usb, envu = ab_phone("usb512")
        envu["FAKE_USB_MAX"] = "100M"
        rc, out = run_in(envu, big, "--chunk", "512M", "flash")
        check(rc != 0 and "SendBuffer" in out and usb.read("parts/userdata") == usb.original["userdata"],
              "in downloads of 512M the same phone fails at userdata, as the 6T did")

        # The userdata image flash writes (phone-img2simg.py's sparse form of
        # the root file system) is the chroot kit's image as well: unpacked,
        # it is the ext4 again, byte for byte.
        raw = os.path.join(root, "rootfs.ext4")
        ext4 = bytearray(64 * 4096)
        ext4[1080:1082] = b"\x53\xef"
        ext4[4096:3 * 4096] = os.urandom(2 * 4096)
        ext4[8 * 4096:9 * 4096] = b"\x01\x00\x00\x00" * 1024
        with open(raw, "wb") as f:
            f.write(ext4)
        simg = os.path.join(root, "rootfs.ext4.sparse")
        subprocess.run([sys.executable, os.path.join(HERE, "meta-phone", "files", "phone-img2simg.py"), raw, simg], check=True)
        with open(simg, "rb") as f:
            check(f.read(4) == b"\x3a\xff\x26\xed", "phone-img2simg writes the sparse format flash checks for")
        back = subprocess.run([sys.executable, os.path.join(os.path.dirname(HERE), "tools", "phone-chroot", "unsparse.py"), simg],
                              capture_output=True)
        check(back.returncode == 0 and back.stdout == bytes(ext4), "the kit unpacks the userdata image to the root file system")
    finally:
        shutil.rmtree(root, ignore_errors=True)
    print("fajita-flash-test: " + ("all passed" if not failed else "%d failed" % failed))
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
