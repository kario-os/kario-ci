#!/usr/bin/env python3
"""Press the emulator's buttons and touch its screen when the selftest
asks for it. A request comes as a line of a console file of the asker's
own whose name ends in .ask (qemu-console.py; the button and touchscreen
steps, shell/ask_headless.go; charger-test.sh),

    PHONE-FILE <kind>-<id>.ask <n> <Adler-32 of the request> <request>

in one write, through the journal, and again, the same line, while the
asker has had no answer (no press, no finger yet); each name and n is
answered once. A kernel line printed inside one (selftest-heartbeat.sh's
every 30 s, any driver's) is taken out as qemu-console.py does, and the
mended request named; one whose sum holds neither so nor as it is, one
said again otherwise, one that asks for nothing known is not answered but
named with the machine's console and its line, and the exit status is 1.
A line that may be a request cut by a kernel line waits SETTLE seconds
for its rest.

"PHONE-SELFTEST-PRESS: <button> <n>" (the button step) is answered from
the QEMU human monitor; "PHONE-SELFTEST-PRESS: <button> <n> x<count>
<gap>ms" (button-burst) with count presses, each the gap after the one
before as sent. The virt machine's one button is its power button:
system_powerdown raises a line of its PL061 GPIO controller for 100 ms,
which gpio-keys reports as a short press of KEY_POWER. A press asked for
while the line is up only makes it longer, so presses closer than that
are one press held (charger-test.sh's hold). Otherwise a press that
follows another waits until the line has dropped and the guest has taken
the drop (the PL061's registers, read with xp), however late the monitor
answered or the guest ran on a busy host: else two presses become one.
The answer says when a burst's presses went, the slowest answer, and
each press that waited and why.

"PHONE-SELFTEST-TOUCH: <n> tap <x> <y>", "... long <x> <y> <ms>" and
"... swipe <x0> <y0> <x1> <y1> <ms>" (the touchscreen step,
shell/touch_headless.go; points in ten-thousandths of the screen's width
and height) are answered through QMP, a finger on QEMU's
virtio-multitouch-pci (qemu_touch.py).

"PHONE-SELFTEST-PLUG: <n> <usb-kbd|usb-mouse|usb-storage> <on|off>" (the
usb-plug step, shell/usbplug_headless.go) plugs a USB keyboard, mouse or
stick into the machine's xHCI or pulls it, through QMP's device_add and
device_del. The stick is a small FAT image written next to the console
file (stick_image), attached with blockdev-add and let go with
blockdev-del once pulled; "PHONE-SELFTEST-PLUG: <n> usb-storage on fat32"
plugs an empty FAT32 one big enough for a backup (fat32_image) instead.
"PHONE-SELFTEST-PLUG: <n> usb-storage off <name>" pulls it too, then
reads the image back (stick_files): the answer lists the files in its
root and in the folders there, and the file name not there whole, or its
.part beside it, is named as a request not answered as asked (exit
status 1), for the phone's own listing of a file it saved may come from
its kernel's caches. The name is one in the root or in a folder there
(<folder>/<name>), * in it any run of characters but /: each file it
matches must be whole, one at least.

A request is a line of the asker's own: at the start of the console's
line or after the journal's "[<seconds>] <name>[<pid>]: ". A kernel line
that quotes one (the heartbeat's "last:", selftest-heartbeat.sh) asks for
nothing: a gesture played again lands in a later step, which takes it for
its own.

Ends when the QEMU process does.

Usage: qemu-buttons.py <console-log> <monitor-socket> <qemu-pid> [<qmp-socket>]
"""
import importlib.util
import os
import re
import socket
import struct
import sys
import time

from qemu_touch import QMP, gesture, play

_spec = importlib.util.spec_from_file_location("qemu_console", os.path.join(os.path.dirname(os.path.abspath(__file__)), "qemu-console.py"))
console = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(console)

PRESS = re.compile(rb"PHONE-SELFTEST-PRESS: (\S+) (\d+)(?: x(\d+) (\d+)ms)?\Z")
TOUCH = re.compile(rb"PHONE-SELFTEST-TOUCH: (\d+) (tap|long|swipe)((?: \d+)+)\Z")
PLUG = re.compile(rb"PHONE-SELFTEST-PLUG: (\d+) (usb-kbd|usb-mouse|usb-storage) (on|off)(?: ([^\s\\]+))?\Z")
COMMANDS = {b"power": "system_powerdown"}
# system_powerdown keeps the power button's line up this long (QEMU's
# gpio-key), from the main loop's turn after the monitor answered.
PULSE = 0.1
# A press that follows another goes no sooner than this after the monitor
# answered that one: the pulse and a margin for a busy main loop...
FALLEN = 0.14
# ...and once the PL061 (at 0x09030000, the button on pin 3; xp reads DATA
# DIR IS IBE IEV IE RIS MIS) has the line down and no edge of it left for
# the guest to take; this much later when that took waiting, for
# gpio-keys to read the line (its 5 ms debounce) on a guest running late.
PL061 = "xp /8wx 0x090303fc"
PL061_DATA, PL061_MIS, POWER_LINE = 0x090303FC, 0x09030418, 1 << 3
READ = 0.04
# The longest a press waits for that before it goes all the same.
STUCK = 5
WORDS = re.compile(rb"\s*([0-9a-fA-F]+):((?:[ \t]+0x[0-9a-fA-F]+)+)[ \t]*\Z")
# The rest of a line cut by a kernel line follows that line at once; the
# host polls and the emulator lags behind on a busy machine.
SETTLE = 10


def alive(pid):
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        pass
    return True


class Monitor:
    def __init__(self, path):
        self.path, self.s = path, None
        # When it answered the last press.
        self.answered = None

    def cmd(self, line):
        """Sends a command, connecting first (the socket appears once QEMU
        has started); its answer, None when there is no monitor to send it
        to."""
        for _ in range(60):
            if self.s is None:
                try:
                    s = socket.socket(socket.AF_UNIX)
                    s.settimeout(5)
                    s.connect(self.path)
                    self.s = s
                    self.read()
                except OSError:
                    self.s = None
                    time.sleep(1)
                    continue
            try:
                self.s.sendall(line.encode() + b"\n")
                return self.read()
            except OSError:
                self.s = None
        return None

    def read(self):
        buf = b""
        try:
            while not buf.endswith(b"(qemu) "):
                chunk = self.s.recv(4096)
                if not chunk:
                    break
                buf += chunk
        except socket.timeout:
            pass
        return buf


class Asks:
    """The requests on a machine's console as its lines come: each name and
    n once; say is told what was mended, asked again, or cannot be read
    (bad counts those)."""

    def __init__(self, log, say):
        self.log, self.say = log, say
        # The bytes read and the console's lines in them.
        self.pos = self.at = 0
        # (name, n): (the request, its console line)
        self.answered = {}
        # console line: when it was first seen maybe cut, its rest to come
        self.since = {}
        self.bad = 0

    def tell(self, at, msg):
        self.say(f"PHONE-SELFTEST-ASK: {self.log}: line {at + 1}: {msg}")

    def wrong(self, at, msg):
        self.bad += 1
        self.tell(at, msg)

    def new(self, final):
        """The requests to answer that came since the last call, in order,
        each answered before the console is read on: (request, console
        line). final: the console has ended, its last line whole without
        its newline."""
        try:
            with open(self.log, "rb") as f:
                f.seek(self.pos)
                raw = f.read()
        except FileNotFoundError:
            return
        if not final:
            raw = raw[:raw.rfind(b"\n") + 1]
        whole = raw.split(b"\n")
        lines = console.console_lines(raw)
        if whole[-1] == b"":
            whole.pop()
            lines.pop()
        now, took = time.monotonic(), 0
        for ev in console.read(lines):
            k = ev[1]
            if ev[0] in ("other", "damaged") and not final and self.unsettled(ev[0], lines[k], self.at + k, now):
                break
            if ev[0] == "other":
                took = k + 1
            elif ev[0] == "damaged":
                self.damaged(ev[2], self.at + k, lines[k])
                took = k + 1
            else:
                p, _, end, taken = ev
                if p[0] == "line" and console.asks(p[1]):
                    yield from self.asked(p, self.at + k, taken)
                took = end
        self.pos += sum(len(w) + 1 for w in whole[:took])
        self.at += took
        self.since = {at: t for at, t in self.since.items() if at >= self.at}

    def unsettled(self, kind, line, at, now):
        """A line not read as a sound one may be one cut by a kernel line
        whose rest has not come yet."""
        if kind == "other" and not any(console.starts(line[:m.start()]) for m in console.KERNEL.finditer(line, 1)):
            return False
        return now - self.since.setdefault(at, now) < SETTLE

    def asked(self, p, at, taken):
        _, name, n, _, text = p
        if taken:
            self.tell(at, f"{name} line {n} mended, {len(taken)} kernel line{'s' if len(taken) > 1 else ''} taken out of it: {console.show(taken[0])}")
        had = self.answered.get((name, n))
        if had is not None:
            if had[0] != text:
                self.wrong(at, f"{name} line {n} again, not as at line {had[1] + 1}: not answered: {console.show(text)}")
            else:
                self.tell(at, f"{name} line {n} asked again (answered at line {had[1] + 1})")
            return []
        self.answered[(name, n)] = (text, at)
        if not PRESS.match(text) and not TOUCH.match(text) and not plugging(text):
            self.wrong(at, f"{name} line {n} asks for nothing known: {console.show(text)}")
            return []
        return [(text, at)]

    def damaged(self, seen, at, line):
        if seen[0] == "line" and console.asks(seen[1]):
            what = f"{seen[1]} line {seen[2]}"
        elif seen[0] is None and (b".ask " in line or b"PHONE-SELFTEST-" in line):
            what = "a request's line"
        else:
            return
        self.wrong(at, f"{what} damaged, its sum holds neither as it is nor with a kernel line taken out: not answered: {console.show(line)}")


class Blind(Exception):
    """The monitor did not give the PL061's registers."""


def power_line(mon):
    """Whether the power button's line is up, and whether an edge of it is
    still there for the guest to take (the PL061's masked interrupt
    status)."""
    out = mon.cmd(PL061)
    if out is None:
        raise Blind(f"no monitor at {mon.path}")
    words, other = {}, []
    for text in out.replace(b"\r", b"").split(b"\n"):
        m = WORDS.match(text)
        if m:
            at = int(m.group(1), 16)
            for k, w in enumerate(m.group(2).split()):
                words[at + 4 * k] = int(w, 16)
        elif text.strip() and PL061.encode() not in text and not text.startswith(b"(qemu)"):
            other.append(text.strip())
    if PL061_DATA not in words or PL061_MIS not in words:
        raise Blind(f"{PL061}: {console.show(other[0], 80) if other else 'no registers'}")
    return bool(words[PL061_DATA] & POWER_LINE), bool(words[PL061_MIS] & POWER_LINE)


def fallen(mon):
    """Waits until the power button's line is down and the guest has taken
    its drop; what it waited for, if it did."""
    first, why = time.monotonic(), []
    while True:
        up, untaken = power_line(mon)
        if not up and not untaken:
            break
        what = "the line still up" if up else "the line's drop not yet taken by the guest"
        if what not in why:
            why.append(what)
        if time.monotonic() - first >= STUCK:
            return f"went after {STUCK} s with {what}"
        time.sleep(0.005)
    if not why:
        return ""
    time.sleep(READ)
    return f"waited {(time.monotonic() - first) * 1000:.0f} ms: {', then '.join(why)}"


def press(mon, name, n, count, gap):
    what = f"{name.decode(errors='replace')} {n.decode()}"
    times, gap = int(count or 1), int(gap or 0) / 1000
    cmd = COMMANDS.get(name)
    if cmd is None:
        print(f"PHONE-SELFTEST-BUTTON: the emulator has no {what.split()[0]} button", flush=True)
        return
    held = gap < PULSE
    sent, slowest, notes, blind = [], 0, [], False
    for i in range(times):
        if held and sent:
            time.sleep(max(0, sent[0] + i * gap - time.monotonic()))
        elif mon.answered is not None:
            due = max(sent[-1] + gap if sent else 0, mon.answered + FALLEN)
            time.sleep(max(0, due - time.monotonic()))
            if not blind:
                try:
                    note = fallen(mon)
                    if note:
                        notes.append(f"press {i + 1} {note}" if times > 1 else note)
                except Blind as e:
                    blind = True
                    notes.append(f"the PL061 not read ({e}): paced by the monitor's answers alone")
        t = time.monotonic()
        if mon.cmd(cmd) is None:
            break
        mon.answered = time.monotonic()
        sent.append(t)
        slowest = max(slowest, mon.answered - t)
    if len(sent) < times:
        print(f"PHONE-SELFTEST-BUTTON: could not press {what}: no monitor at {mon.path}", flush=True)
        return
    said = f"PHONE-SELFTEST-BUTTON: pressed {what}"
    if times > 1:
        at = " ".join(f"{(t - sent[0]) * 1000:.0f}" for t in sent)
        said += f" {times} times {round(gap * 1000)} ms apart ({cmd}): {'one press held, ' if held else ''}at {at} ms, the slowest answer {slowest * 1000:.0f} ms"
    else:
        said += f" ({cmd})"
    print(said + "".join(f"; {note}" for note in notes), flush=True)


def touch(qmp, n, kind, nums):
    what = f"{kind.decode()} {n.decode()}"
    reports = gesture(kind.decode(), [int(v) for v in nums.split()], int(n))
    if reports is None:
        print(f"PHONE-SELFTEST-TOUCH-DONE: cannot make {what} of {nums.decode().strip()}", flush=True)
        return
    if qmp is None:
        print(f"PHONE-SELFTEST-TOUCH-DONE: could not touch {what}: no QMP socket given", flush=True)
        return
    if not play(qmp, reports):
        print(f"PHONE-SELFTEST-TOUCH-DONE: could not touch {what}: QMP at {qmp.path} refused it", flush=True)
        return
    print(f"PHONE-SELFTEST-TOUCH-DONE: touched {what} ({len(reports)} reports through QMP)", flush=True)


# The stick's file system: its label, and the one file on it, an event the
# calendar imports (shell/selftest.script's USB storage case).
STICK_LABEL = b"KARIO"
STICK_ICS = (b"BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Kario//selftest//EN\r\nBEGIN:VEVENT\r\n"
             b"UID:selftest-usb@kario\r\nDTSTAMP:20260101T000000Z\r\nDTSTART;VALUE=DATE:20301021\r\n"
             b"SUMMARY:upan\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
# And an empty file with a short (8.3) name alone, in GBK as a Chinese
# Windows writes one that fits: the picker shows it right only where the
# kernel reads short names in code page 936 (hal/usbhost's MountArgs).
STICK_GBK = b"\xc8\xd5\xb3\xcc    ICS"


def stick_image(path):
    """Writes a 4 MiB stick to path: a partition table with one FAT16
    partition (type 0x0e) from sector 2048, 6144 sectors of one a cluster,
    labelled STICK_LABEL, with KARIO.ICS (STICK_ICS) and the empty
    STICK_GBK in its root."""
    start, sectors, fat, roots = 2048, 6144, 24, 512
    root = 1 + 2 * fat
    data = root + roots * 32 // 512
    img = bytearray(512 * (start + data + 1))
    img[446 + 4] = 0x0E
    struct.pack_into("<II", img, 446 + 8, start, sectors)
    img[510:512] = b"\x55\xaa"
    bs = start * 512
    struct.pack_into("<3s8sHBHBHHBHHHII", img, bs, b"\xeb\x3c\x90", b"KARIO   ", 512, 1, 1, 2, roots, sectors, 0xF8, fat, 32, 64, start, 0)
    struct.pack_into("<BBBI11s8s", img, bs + 36, 0x80, 0, 0x29, 0x4B415249, STICK_LABEL.ljust(11), b"FAT16   ")
    img[bs + 510:bs + 512] = b"\x55\xaa"
    for i in range(2):
        struct.pack_into("<HHH", img, bs + 512 * (1 + i * fat), 0xFFF8, 0xFFFF, 0xFFFF)
    d = bs + 512 * root
    struct.pack_into("<11sB", img, d, STICK_LABEL.ljust(11), 0x08)
    day = (2026 - 1980) << 9 | 1 << 5 | 1
    struct.pack_into("<8s3sBBBHHHHHHHI", img, d + 32, b"KARIO   ", b"ICS", 0x20, 0, 0, 0, day, day, 0, 0, day, 2, len(STICK_ICS))
    struct.pack_into("<11sBBBHHHHHHHI", img, d + 64, STICK_GBK, 0x20, 0, 0, 0, day, day, 0, 0, day, 0, 0)
    at = bs + 512 * data
    img[at:at + len(STICK_ICS)] = STICK_ICS
    with open(path, "wb") as f:
        f.write(img)
        f.truncate(512 * (start + sectors))


# The backup stick (usb-plug usb-storage on fat32; shell/selftest.script's
# backup onto a USB stick case): empty, FAT32 as sticks below 32 GB come.
# 64 MiB: the smallest round size that is FAT32 with clusters of one
# sector (65525 clusters at least, fewer make it FAT16), and dozens of
# times the selftest's backup (its contacts, messages, call log, Files and
# apps' data; the sample photos are left out); the image is sparse.
FAT32_LABEL = b"KARIOBAK"
FAT32_SIZE = 64 << 20


def fat32_image(path):
    """Writes a FAT32_SIZE stick to path: a partition table with one FAT32
    partition (type 0x0c) from sector 2048, of one sector a cluster, two
    FATs, the FS information sector and the boot sector's backup where
    mkfs.fat puts them, labelled FAT32_LABEL, its root empty but for the
    label."""
    start, rsvd = 2048, 32
    sectors = FAT32_SIZE // 512 - start
    fat = 1
    while fat * 128 < sectors - rsvd - 2 * fat + 2:
        fat += 1
    clusters = sectors - rsvd - 2 * fat
    img = bytearray(512 * (start + rsvd + 2 * fat + 1))
    img[446 + 4] = 0x0C
    struct.pack_into("<II", img, 446 + 8, start, sectors)
    img[510:512] = b"\x55\xaa"
    boot, info = bytearray(512), bytearray(512)
    struct.pack_into("<3s8sHBHBHHBHHHII", boot, 0, b"\xeb\x58\x90", b"KARIO   ", 512, 1, rsvd, 2, 0, 0, 0xF8, 0, 32, 64, start, sectors)
    struct.pack_into("<IHHIHH12xBBBI11s8s", boot, 36, fat, 0, 0, 2, 1, 6, 0x80, 0, 0x29, 0x4B415242, FAT32_LABEL.ljust(11), b"FAT32   ")
    boot[510:512] = b"\x55\xaa"
    struct.pack_into("<I", info, 0, 0x41615252)
    struct.pack_into("<III", info, 484, 0x61417272, clusters - 1, 3)
    struct.pack_into("<I", info, 508, 0xAA550000)
    bs = start * 512
    for at in (0, 6):
        img[bs + 512 * at:bs + 512 * (at + 1)] = boot
        img[bs + 512 * (at + 1):bs + 512 * (at + 2)] = info
    for i in range(2):
        struct.pack_into("<III", img, bs + 512 * (rsvd + i * fat), 0x0FFFFFF8, 0x0FFFFFFF, 0x0FFFFFFF)
    struct.pack_into("<11sB", img, bs + 512 * (rsvd + 2 * fat), FAT32_LABEL.ljust(11), 0x08)
    with open(path, "wb") as f:
        f.write(img)
        f.truncate(FAT32_SIZE)


# The sticks a plug request can ask for: none named, the small FAT16 one.
STICKS = {None: stick_image, b"fat32": fat32_image}


def short_sum(short):
    """The checksum a long name's entries keep of their short name."""
    s = 0
    for b in short:
        s = ((s & 1) << 7) + (s >> 1) + b & 0xFF
    return s


def fat_entries(raw, fat32):
    """A FAT directory's files and folders as the phone names them, the
    long name where its entries hold, else the short one in code page 936:
    (name, attributes, first cluster, size); no label, no . or ..."""
    out, parts = [], []
    for i in range(0, len(raw) - 31, 32):
        e = raw[i:i + 32]
        if e[0] == 0:
            break
        if e[0] == 0xE5:
            parts = []
            continue
        if e[11] == 0x0F:
            parts.append(e)
            continue
        ours, parts = parts, []
        if e[11] & 0x08 or e[0] == 0x2E:
            continue
        short = (b"\xe5" if e[0] == 0x05 else e[:1]) + e[1:11]
        base, ext = short[:8].rstrip(b" "), short[8:].rstrip(b" ")
        name = (base.lower() if e[12] & 0x08 else base).decode("cp936", "replace")
        if ext:
            name += "." + (ext.lower() if e[12] & 0x10 else ext).decode("cp936", "replace")
        if ours and all(p[0] & 0x1F == len(ours) - k and p[13] == short_sum(short) for k, p in enumerate(ours)) and ours[0][0] & 0x40:
            u = b"".join(p[1:11] + p[14:26] + p[28:32] for p in reversed(ours))
            name = u.decode("utf-16-le", "replace").split("\x00")[0]
        hi, = struct.unpack_from("<H", e, 20)
        lo, size = struct.unpack_from("<HI", e, 26)
        out.append((name, e[11], (hi << 16 if fat32 else 0) | lo, size))
    return out


def stick_files(path):
    """The files in the root of a stick's image (its first partition, FAT16
    or FAT32) and in the folders there ("<folder>/<name>"; the folder
    itself as "<folder>/"), as the phone names them: {name: its bytes, None
    where its clusters do not hold them}; None if the image has no FAT16 or
    FAT32 partition."""
    with open(path, "rb") as f:
        img = f.read()
    start, = struct.unpack_from("<I", img, 446 + 8)
    bs = start * 512
    if img[bs + 510:bs + 512] != b"\x55\xaa":
        return None
    bps, spc, rsvd, nfats, roots, _, _, fatsz = struct.unpack_from("<HBHBHHBH", img, bs + 11)
    fat32 = fatsz == 0 and img[bs + 82:bs + 90] == b"FAT32   "
    if not fat32 and img[bs + 54:bs + 62] != b"FAT16   ":
        return None
    if fat32:
        fatsz, root = struct.unpack_from("<I4xI", img, bs + 36)
    fat = bs + rsvd * bps
    data, csize = fat + nfats * fatsz * bps + roots * 32, spc * bps
    end = 0x0FFFFFF7 if fat32 else 0xFFF7

    def chain(clus, size=None):
        """The clusters from clus on, as many as size takes (all of them for
        none); None where the chain ends short of size."""
        body, seen = bytearray(), set()
        while (size is None or len(body) < size) and 2 <= clus < end and clus not in seen:
            seen.add(clus)
            body += img[data + (clus - 2) * csize:data + (clus - 1) * csize]
            if fat32:
                clus = struct.unpack_from("<I", img, fat + 4 * clus)[0] & 0x0FFFFFFF
            else:
                clus, = struct.unpack_from("<H", img, fat + 2 * clus)
        if size is None:
            return bytes(body)
        return bytes(body[:size]) if len(body) >= size else None

    top = chain(root) if fat32 else img[data - roots * 32:data]
    files = {}
    for name, attr, clus, size in fat_entries(top, fat32):
        if not attr & 0x10:
            files[name] = chain(clus, size)
            continue
        files[name + "/"] = b""
        for inner, attr, clus, size in fat_entries(chain(clus), fat32):
            if not attr & 0x10:
                files[f"{name}/{inner}"] = chain(clus, size)
    return files


def stick_path(name):
    """Whether a pulled stick's image can be asked to hold name: a file in
    its root or in a folder there."""
    parts = name.split(b"/")
    return len(parts) <= 2 and all(p and p not in (b".", b"..") for p in parts)


def plugging(text):
    """A plug request's number, device, on or off, and the stick plugged
    (None for the small one) or the file the stick pulled must hold (None
    for none); None for one that asks for nothing known (a stick not known,
    a file named but no stick pulled)."""
    m = PLUG.match(text)
    if m is None:
        return None
    _, driver, on, arg = m.groups()
    if arg is not None and (driver != b"usb-storage" or (arg not in STICKS if on == b"on" else not stick_path(arg))):
        return None
    return m.groups()


# The sticks plugged in: the device's id, its image's node and file.
sticks = {}


def plug(qmp, n, driver, on, arg=None, where="."):
    """Plugs or pulls as asked: arg, the stick plugged (STICKS) or the file
    the stick pulled must hold; what went wrong with that file, if it did."""
    what, dev = f"{driver.decode()} {n.decode()}", f"selftest-{driver.decode()}"
    if qmp is None:
        print(f"PHONE-SELFTEST-PLUGGED: could not plug {what}: no QMP socket given", flush=True)
        return None
    stick, wrong = driver == b"usb-storage", None
    if on == b"on" and stick:
        node, img = f"selftest-stick-{n.decode()}", os.path.join(where, f"selftest-stick-{n.decode()}.img")
        STICKS[arg](img)
        done = qmp.cmd("blockdev-add", {"driver": "raw", "node-name": node, "file": {"driver": "file", "filename": img}}) and \
            qmp.cmd("device_add", {"driver": "usb-storage", "id": dev, "drive": node})
        did = "plugged in"
        if done:
            sticks[dev] = (node, img)
    elif on == b"on":
        done, did = qmp.cmd("device_add", {"driver": driver.decode(), "id": dev}), "plugged in"
    else:
        done, did = qmp.cmd("device_del", {"id": dev}), "pulled out"
        if done and dev in sticks:
            node, img = sticks.pop(dev)
            # The device goes once the guest's hub has let it go; its node is
            # in use until then.
            for _ in range(25):
                if qmp.cmd("blockdev-del", {"node-name": node}):
                    break
                time.sleep(0.2)
            else:
                did += f" (its image {node} kept: blockdev-del refused)"
            if arg is not None:
                did, wrong = checked(img, arg.decode("utf-8", "replace"), did)
            os.remove(img)
    print(f"PHONE-SELFTEST-PLUGGED: {what} {did}" if done else f"PHONE-SELFTEST-PLUGGED: QMP at {qmp.path} refused {what} {on.decode()}", flush=True)
    return wrong


def checked(img, want, did):
    """The answer for a stick pulled whose image must hold the file want
    (stick_path; * any run of characters but /), and what is wrong with
    it, if anything."""
    files = stick_files(img)
    if files is None:
        return did, f"the stick pulled: {want} asked for, but its image has no FAT16 or FAT32 partition"
    root = ", ".join(k if k.endswith("/") else f"{k} unreadable" if v is None else f"{k} {len(v)} bytes" for k, v in files.items())
    did += f"; its root: {root or 'empty'}"
    where = "in its root" if "/" not in want else "on it"
    match = re.compile("[^/]*".join(map(re.escape, want.split("*"))) + r"\Z").match
    hits = [k for k in files if not k.endswith("/") and match(k)]
    if not hits:
        return did, f"the stick pulled without {want} {where}"
    for k in hits:
        if files[k] is None:
            return did, f"the stick pulled with {k} {where}, but its clusters do not hold it"
    left = [k for k in files if k.endswith(".part") and match(k[:-5])]
    if left:
        return did, f"the stick pulled with {left[0]} beside {hits[0]}"
    return did, None


def main(argv):
    if len(argv) not in (4, 5):
        print(__doc__.strip(), file=sys.stderr)
        return 2
    log, mon, pid = argv[1], Monitor(argv[2]), int(argv[3])
    qmp = QMP(argv[4]) if len(argv) == 5 else None
    asks = Asks(log, lambda m: print(m, flush=True))
    while True:
        running = alive(pid)
        for text, at in asks.new(not running):
            m = PRESS.match(text)
            if m:
                press(mon, *m.groups())
            elif plugging(text):
                wrong = plug(qmp, *plugging(text), os.path.dirname(os.path.abspath(log)))
                if wrong:
                    asks.wrong(at, wrong)
            else:
                touch(qmp, *TOUCH.match(text).groups())
        if not running:
            return 1 if asks.bad else 0
        time.sleep(0.5)


if __name__ == "__main__":
    sys.exit(main(sys.argv))
