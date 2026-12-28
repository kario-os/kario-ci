#!/usr/bin/env python3
"""Test yocto/qemu-buttons.py against made-up consoles, monitors and QMP
sockets. Each request (a line of an .ask console file, as the selftest's
steps say it through the journal and charger-test.sh with console-file)
is answered once, in order: power with system_powerdown, a burst with its
presses the gap apart, a button the emulator lacks reported and not
pressed; a touch through QMP, a tap a finger down in slot 0 at the point
(in QEMU's 0..32767) and up again, a swipe moving it on the way, a long
press holding it; a USB stick plugged as a FAT16 image (KARIO.ICS on it,
and a file whose GBK name is only a short one) attached before its
device is added and let go after it is pulled; pulled with a file asked
for, its image read back as the phone's vfat wrote it (long names, the
deleted entries a rename leaves): its root said, and the file missing,
short of its clusters or with its .part beside it failing the run. The
backup stick an empty FAT32 image of 64 MiB (fsck.fat finds nothing
wrong with it, where installed); pulled with a file asked for in its
KarioBackups folder by a pattern, as the phone's vfat writes a backup
there, the same.
Requests that come while it runs are answered too, and it ends with the
QEMU process. A request said again is answered once, one
another line quotes (the heartbeat's last line of the run) not at all; a
new asker (a Shell that took the script over) counts from 1 again.

A kernel line printed inside a request (selftest-heartbeat.sh's, as in
the night chain's d94, quoting the request) at its start, in its middle
and at its end, two in a row, in a press and in a touch, in two requests
one after the other: each answered as asked, the mended line named.
Before, such a request went unanswered or was answered with its numbers
cut short (one press for a burst, a tap elsewhere). A request whose rest
has not come yet, or that is still being written, waits for it. One
damaged past mending, said again otherwise or asking for nothing known:
not answered but named with the machine's console and its line, exit
status 1; its sound repeat answered.

A burst against a model of the virt machine's power button (QEMU's
100 ms pulse on the line, the PL061 latching each edge, a guest taking it
late and reading the line 5 ms later): the monitor answering one press
120 ms late, the line dropping 30 ms late with the guest 60 ms late,
presses asked for 120 ms apart, the PL061 unreadable: the guest sees
every press, each the gap after the one before at least, and the answer
says what waited. Before, the presses were timed from the burst's start
and two of them became one in each. Presses closer than the pulse are one
press held, the line never down (charger-test.sh's hold, as before).

    qemu-buttons-test.py
"""
import json
import os
import re
import shutil
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
BUTTONS = os.path.join(HERE, "qemu-buttons.py")
CONSOLE_FILE = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-fw", "files", "console-file")
JOURNAL = b"[   80.100000] selftest-boot.sh[400]: "
HEARTBEAT = b"[  329.315920] phone-heartbeat: up 329.21 s, MemAvailable: 1690748 kB, last: "
SYSRQ = b"[  331.002113] sysrq: Show Blocked State"
ASKER = "press-0a1b2c3d.ask"
TOUCHES = "touch-0a1b2c3d.ask"


class Board:
    """The virt machine's power button behind a human monitor that keeps
    every command it is sent, and when. system_powerdown raises the line
    for pulse seconds from its answer (one while it is up only makes it
    longer, as QEMU's gpio-key does); the PL061 latches an edge until the
    guest takes it, lag seconds after it was latched; the guest reads the
    line 5 ms after that (gpio-keys' debounce) and reports the key when it
    changed. Each at its own time, however late the test runs. late: the
    k-th system_powerdown answered, and its line raised, that many seconds
    late; xp=False: the monitor cannot read the PL061."""

    def __init__(self, path, pulse=0.1, lag=0.002, late=None, xp=True):
        self.pulse, self.lag, self.late, self.xp = pulse, lag, late or {}, xp
        self.got, self.at, self.keys = [], [], []
        self.up = self.latched = self.key = False
        self.falls = self.since = self.reads = None
        self.drops = 0
        self.mu = threading.Lock()
        self.srv = socket.socket(socket.AF_UNIX)
        self.srv.bind(path)
        self.srv.listen(1)
        threading.Thread(target=self.serve, daemon=True).start()

    def edge(self, t):
        if not self.latched:
            self.latched, self.since = True, t

    def step(self, now):
        """What happened up to now, in order."""
        while True:
            due = []
            if self.up:
                due.append((self.falls, "fall"))
            if self.latched:
                due.append((self.since + self.lag, "take"))
            if self.reads is not None:
                due.append((self.reads, "read"))
            if not due or min(due)[0] > now:
                return
            t, ev = min(due)
            if ev == "fall":
                self.up, self.drops = False, self.drops + 1
                self.edge(t)
            elif ev == "take":
                self.latched, self.reads = False, t + 0.005
            else:
                self.reads = None
                if self.key != self.up:
                    self.key = self.up
                    self.keys.append((t, self.up))

    def answer(self, cmd):
        if cmd == "system_powerdown":
            time.sleep(self.late.get(self.got.count(cmd), 0))
            with self.mu:
                now = time.monotonic()
                self.step(now)
                if not self.up:
                    self.up = True
                    self.edge(now)
                self.falls = now + self.pulse
        elif cmd.startswith("xp "):
            if not self.xp:
                return b"00000000090303fc: Cannot access memory\r\n"
            with self.mu:
                self.step(time.monotonic())
                data, ris = 8 * self.up, 8 * self.latched
            return (b"00000000090303fc: 0x%08x 0x00000000 0x00000000 0x00000008\r\n"
                    b"000000000903040c: 0x00000000 0x00000008 0x%08x 0x%08x\r\n" % (data, ris, ris))
        return b""

    def serve(self):
        conn, _ = self.srv.accept()
        conn.sendall(b"QEMU 10.0 monitor - type 'help' for more information\r\n(qemu) ")
        buf = b""
        while True:
            chunk = conn.recv(4096)
            if not chunk:
                return
            buf += chunk
            while b"\n" in buf:
                line, buf = buf.split(b"\n", 1)
                self.got.append(line.decode())
                self.at.append(time.monotonic())
                conn.sendall(line + b"\r\n" + self.answer(line.decode()) + b"(qemu) ")

    def held(self):
        """How long each press the guest saw was held, once the line has
        settled."""
        time.sleep(self.pulse + self.lag + 0.1)
        with self.mu:
            self.step(time.monotonic())
            keys = list(self.keys)
        return [round(up - down, 3) for (down, _), (up, _) in zip(keys[::2], keys[1::2])]


def qmp(path, got):
    """A QMP server: its greeting, an event now and then, and an answer to
    every command, which it keeps (with when it came)."""
    srv = socket.socket(socket.AF_UNIX)
    srv.bind(path)
    srv.listen(1)

    def serve():
        conn, _ = srv.accept()
        conn.sendall(b'{"QMP": {"version": {"qemu": {"major": 10, "minor": 2, "micro": 0}}, "capabilities": []}}\n')
        buf = b""
        while True:
            chunk = conn.recv(4096)
            if not chunk:
                return
            buf += chunk
            while b"\n" in buf:
                line, buf = buf.split(b"\n", 1)
                got.append((time.monotonic(), json.loads(line)))
                conn.sendall(b'{"event": "RTC_CHANGE", "data": {}}\n{"return": {}}\n')

    threading.Thread(target=serve, daemon=True).start()
    return srv


def stick_files(path):
    """What a stick's image holds as a FAT16 reader sees it: its first
    partition's type, the volume label in its root directory, the files
    there (short name: bytes), the image's size and the number of long name
    entries there; None if it is not FAT16."""
    with open(path, "rb") as f:
        img = f.read()
    start, = struct.unpack_from("<I", img, 454)
    bs = start * 512
    if img[bs + 54:bs + 62] != b"FAT16   " or img[bs + 510:bs + 512] != b"\x55\xaa":
        return None
    bps, spc, rsvd, nfats, roots = struct.unpack_from("<HBHBH", img, bs + 11)
    fatsz, = struct.unpack_from("<H", img, bs + 22)
    root = bs + (rsvd + nfats * fatsz) * bps
    data = root + roots * 32
    label, files, longnames = None, {}, 0
    for i in range(roots):
        e = img[root + 32 * i:root + 32 * i + 32]
        if e[0] == 0:
            break
        if e[11] == 0x0F:
            longnames += 1
            continue
        if e[11] & 0x08:
            label = e[:11].rstrip()
            continue
        clus, size = struct.unpack_from("<HI", e, 26)
        at = data + (clus - 2) * spc * bps
        files[e[:8].rstrip() + b"." + e[8:11].rstrip()] = img[at:at + size]
    return img[450], label, files, len(img), longnames


def long_entries(name, short):
    """The long name entries vfat writes for name before its short name's
    entry, the last part first."""
    s = 0
    for b in short:
        s = ((s & 1) << 7) + (s >> 1) + b & 0xFF
    u = name.encode("utf-16-le") + (b"\0\0" if len(name) % 13 else b"")
    u += b"\xff" * (-len(u) % 26)
    chunks = [u[i:i + 26] for i in range(0, len(u), 26)]
    return [bytes([k | (0x40 if k == len(chunks) else 0)]) + chunks[k - 1][:10] + bytes([0x0F, 0, s]) + chunks[k - 1][10:22] + b"\0\0" + chunks[k - 1][22:]
            for k in range(len(chunks), 0, -1)]


def put_file(path, name, short, body, gone=False, size=None):
    """Writes body into a stick's image as the phone's vfat does a name not
    all in capitals: its long name's entries, then its short one, in the
    root's first free entries, its bytes in the first free clusters, size
    (body's by default) in its entry; gone: the entries marked deleted, as
    a rename leaves them."""
    with open(path, "r+b") as f:
        img = bytearray(f.read())
        start, = struct.unpack_from("<I", img, 454)
        bs = start * 512
        bps, spc, rsvd, nfats, roots = struct.unpack_from("<HBHBH", img, bs + 11)
        fatsz, = struct.unpack_from("<H", img, bs + 22)
        fat, csize = bs + rsvd * bps, spc * bps
        root = fat + nfats * fatsz * bps
        data = root + roots * 32
        ents = long_entries(name, short)
        clusters, c = [], 2
        while len(clusters) < -(-len(body) // csize):
            if struct.unpack_from("<H", img, fat + 2 * c)[0] == 0:
                clusters.append(c)
            c += 1
        for i, c in enumerate(clusters):
            for k in range(nfats):
                struct.pack_into("<H", img, fat + k * fatsz * bps + 2 * c, clusters[i + 1] if i + 1 < len(clusters) else 0xFFFF)
            part = body[i * csize:(i + 1) * csize]
            img[data + (c - 2) * csize:data + (c - 2) * csize + len(part)] = part
        ents.append(struct.pack("<11sBBBHHHHHHHI", short, 0x20, 0, 0, 0, 0, 0, 0, 0, 0, clusters[0] if clusters else 0, len(body) if size is None else size))
        at = next(root + 32 * i for i in range(roots) if img[root + 32 * i] == 0)
        for e in ents:
            img[at:at + 32] = (b"\xe5" + e[1:]) if gone else e
            at += 32
        f.seek(0)
        f.write(img)


def fat32_files(path):
    """What a stick's image holds as a FAT32 reader sees it: its first
    partition's type, its sectors, the label in its boot sector and in its
    root directory, its clusters, the free ones its FS information sector
    says, whether the boot sector's backup and the second FAT match the
    first, the root's other entries (short names), the image's size; None if
    it is not FAT32."""
    with open(path, "rb") as f:
        img = f.read()
    start, sectors = struct.unpack_from("<II", img, 454)
    bs = start * 512
    if img[bs + 82:bs + 90] != b"FAT32   " or img[bs + 510:bs + 512] != b"\x55\xaa":
        return None
    bps, spc, rsvd, nfats, roots, total16, _, fat16 = struct.unpack_from("<HBHBHHBH", img, bs + 11)
    total, fatsz, _, _, root, info, backup = struct.unpack_from("<IIHHIHH", img, bs + 32)
    if bps != 512 or roots or total16 or fat16 or nfats != 2 or root != 2:
        return None
    fat = bs + rsvd * bps
    data = fat + nfats * fatsz * bps
    clusters = (total - rsvd - nfats * fatsz) // spc
    lead, = struct.unpack_from("<I", img, bs + info * bps)
    sig, free = struct.unpack_from("<II", img, bs + info * bps + 484)
    label, others = None, []
    for i in range(0, spc * bps, 32):
        e = img[data + i:data + i + 32]
        if e[0] == 0:
            break
        if e[11] == 0x08:
            label = e[:11].rstrip()
        else:
            others.append(e[:11])
    return (img[450], sectors, img[bs + 71:bs + 82].rstrip(), label, clusters, free if (lead, sig) == (0x41615252, 0x61417272) else None,
            img[bs:bs + 512] == img[bs + backup * bps:bs + (backup + 1) * bps] and img[fat:fat + fatsz * bps] == img[fat + fatsz * bps:data],
            others, len(img))


def put_fat32(path, files):
    """Writes files into the KarioBackups folder of a FAT32 stick's image
    as the phone's vfat does: the folder made first if missing (its long
    name, short name KARIOB~1, . and ..), then each (name, short, body[,
    gone[, size]]) as put_file writes one in the root, into both FATs."""
    with open(path, "r+b") as f:
        img = bytearray(f.read())
        start, = struct.unpack_from("<I", img, 454)
        bs = start * 512
        bps, spc, rsvd, nfats = struct.unpack_from("<HBHB", img, bs + 11)
        fatsz, root = struct.unpack_from("<I4xI", img, bs + 36)
        fat, csize = bs + rsvd * bps, spc * bps
        data = fat + nfats * fatsz * bps

        def take(n):
            got, c = [], 2
            while len(got) < n:
                if struct.unpack_from("<I", img, fat + 4 * c)[0] & 0x0FFFFFFF == 0:
                    got.append(c)
                c += 1
            for i, c in enumerate(got):
                for k in range(nfats):
                    struct.pack_into("<I", img, fat + k * fatsz * bps + 4 * c, got[i + 1] if i + 1 < len(got) else 0x0FFFFFFF)
            return got

        def entry(short, attr, clus, size):
            return struct.pack("<11sBBBHHHHHHHI", short, attr, 0, 0, 0, 0, 0, clus >> 16, 0, 0, clus & 0xFFFF, size)

        def add(clus, ents):
            at = data + (clus - 2) * csize
            while img[at] != 0:
                at += 32
            for e in ents:
                img[at:at + 32] = e
                at += 32

        top = data + (root - 2) * csize
        had = [i for i in range(0, csize, 32) if img[top + i:top + i + 11] == b"KARIOB~1   "]
        if had:
            hi, = struct.unpack_from("<H", img, top + had[0] + 20)
            lo, = struct.unpack_from("<H", img, top + had[0] + 26)
            folder = hi << 16 | lo
        else:
            folder, = take(1)
            add(root, long_entries("KarioBackups", b"KARIOB~1   ") + [entry(b"KARIOB~1   ", 0x10, folder, 0)])
            add(folder, [entry(b".          ", 0x10, folder, 0), entry(b"..         ", 0x10, 0, 0)])
        for name, short, body, *more in files:
            gone, size = (more + [False, None])[:2]
            clusters = take(-(-len(body) // csize))
            for i, c in enumerate(clusters):
                part = body[i * csize:(i + 1) * csize]
                img[data + (c - 2) * csize:data + (c - 2) * csize + len(part)] = part
            ents = long_entries(name, short) + [entry(short, 0x20, clusters[0] if clusters else 0, len(body) if size is None else size)]
            add(folder, [b"\xe5" + e[1:] for e in ents] if gone else ents)
        f.seek(0)
        f.write(img)


def frame(name, n, text):
    """A request as its asker says it: line n of its console file."""
    return b"PHONE-FILE %s %d %08x %s" % (name.encode(), n, zlib.adler32(text), text)


def press(n, rest=b"", button=b"power", asker=ASKER):
    return JOURNAL + frame(asker, n, b"PHONE-SELFTEST-%s: %s %d%s" % (b"PRESS", button, n, rest))


def touch(n, gesture):
    return JOURNAL + frame(TOUCHES, n, b"PHONE-SELFTEST-TOUCH: %d %s" % (n, gesture))


def quoting(line):
    """The heartbeat's line with the run's last line, as it is in its
    output (selftest.out), cut at 160 characters."""
    return HEARTBEAT + line[len(JOURNAL):][:160]


def splice(lines, which, at, kernel=None):
    """lines with the kernel's lines (the heartbeat quoting the line by
    default) printed at byte at of line which (negative: from its end),
    its rest on a line after them."""
    out = list(lines)
    line = out[which]
    kernel = kernel or (quoting(line),)
    k = at if at >= 0 else len(line) + at
    out[which:which + 1] = [line[:k] + kernel[0]] + list(kernel[1:]) + [line[k:]]
    return out


def start(line):
    """A few bytes into the line's own text, after the journal's prefix."""
    return len(JOURNAL) + 3


def inside(part, k):
    """Byte k of part in the request's text."""
    return lambda line: line.index(part, line.index(b"PHONE-SELFTEST-")) + k


def end(line):
    return len(line) - 2


def console(lines):
    return b"".join(line + b"\r\n" for line in lines)


def q(v):
    return round(v * 0x7FFF / 10000)


def plain(line):
    """An answer without what it says of its presses' times and waits."""
    return re.sub(r" \(system_powerdown\)[:;].*", " (system_powerdown)", line)


class Run:
    """qemu-buttons.py on vm3's console, a monitor (a Board, made with
    board) and a QMP socket, while a made-up QEMU process lasts that many
    seconds."""

    def __init__(self, tmp, lines, seconds, board=None):
        d = tempfile.mkdtemp(dir=tmp)
        os.makedirs(os.path.join(d, "vm3"))
        self.log, mon, qsock = os.path.join(d, "vm3", "console.log"), os.path.join(d, "monitor"), os.path.join(d, "qmp")
        self.write(console(lines))
        self.sent = []
        self.board, self.qsrv = Board(mon, **(board or {})), qmp(qsock, self.sent)
        self.got, self.at = self.board.got, self.board.at
        self.qemu = subprocess.Popen(["sleep", str(seconds)])
        self.proc = subprocess.Popen([sys.executable, BUTTONS, self.log, mon, str(self.qemu.pid), qsock], stdout=subprocess.PIPE, text=True)
        self.late = False

    def write(self, data):
        with open(self.log, "ab") as f:
            f.write(data)

    def end(self):
        self.qemu.wait()
        try:
            out, _ = self.proc.communicate(timeout=15)
        except subprocess.TimeoutExpired:
            self.proc.kill()
            out, _ = self.proc.communicate()
            self.late = True
        self.board.srv.close()
        self.qsrv.close()
        self.out, self.rc = out.splitlines(), self.proc.returncode
        return self

    def said(self, prefix):
        return [line for line in self.out if line.startswith(prefix)]

    def powerdowns(self):
        """When the monitor got each system_powerdown."""
        return [t for c, t in zip(self.got, self.at) if c == "system_powerdown"]

    def events(self):
        return [m["arguments"]["events"] for _, m in self.sent if m.get("execute") == "input-send-event"]

    def taps(self):
        """Where each gesture's finger came down, in QEMU's units."""
        return [(r[1]["data"]["value"], r[2]["data"]["value"]) for r in self.events() if r[0]["data"]["type"] == "begin"]


def main():
    failures = []

    def check(what, cond, out=""):
        if not cond:
            failures.append(f"{what}\n{out}")

    with tempfile.TemporaryDirectory() as tmp:
        # charger-test.sh asks with console-file itself.
        path = os.path.join(tmp, "asks")
        with open(path, "wb") as f:
            f.write(b"PHONE-SELFTEST-PRESS: power 1\n")
        charger = subprocess.run(["sh", CONSOLE_FILE, "charger-1f2e.ask", path, "1"], capture_output=True).stdout
        check("console-file says a request as the selftest's steps do",
              charger == frame("charger-1f2e.ask", 1, b"PHONE-SELFTEST-PRESS: power 1") + b"\n", charger)

        first = [press(1), press(2, button=b"home"), touch(1, b"tap 5000 9800")]
        first.append(quoting(first[-1]))
        r = Run(tmp, first, 5)
        time.sleep(1.5)
        p3 = press(3)
        r.write(console([p3, quoting(p3), p3, press(4, b" x5 150ms"), touch(2, b"swipe 100 5000 4000 5000 300"),
                         touch(3, b"long 10000 0 700"), press(1, asker="press-5e6f7a8b.ask"),
                         b"[  95.000000] charger-test.sh[300]: " + charger.rstrip(b"\n")]))
        r.end()
        check("it ended with the QEMU process", not r.late)
        check("all read: exit status 0", r.rc == 0, f"exit status {r.rc}")
        if [c for c in r.got if not c.startswith("xp ")] != ["system_powerdown"] * 9:
            failures.append(f"the monitor got {r.got}, want nine system_powerdown (and reads of the PL061)")
        down = r.powerdowns()
        gaps = [b - a for a, b in zip(down[2:6], down[3:7])]
        if len(gaps) != 4 or any(not 0.13 <= g <= 0.3 for g in gaps):
            failures.append(f"the burst's presses came {[round(g, 3) for g in gaps]} s apart, want 0.15")
        want = ["PHONE-SELFTEST-BUTTON: pressed power 1 (system_powerdown)",
                "PHONE-SELFTEST-BUTTON: the emulator has no home button",
                "PHONE-SELFTEST-TOUCH-DONE: touched tap 1 (2 reports through QMP)",
                "PHONE-SELFTEST-BUTTON: pressed power 3 (system_powerdown)",
                f"PHONE-SELFTEST-ASK: {r.log}: line 7: {ASKER} line 3 asked again (answered at line 5)",
                "PHONE-SELFTEST-BUTTON: pressed power 4 5 times 150 ms apart (system_powerdown)",
                "PHONE-SELFTEST-TOUCH-DONE: touched swipe 2 (12 reports through QMP)",
                "PHONE-SELFTEST-TOUCH-DONE: touched long 3 (2 reports through QMP)",
                "PHONE-SELFTEST-BUTTON: pressed power 1 (system_powerdown)",
                "PHONE-SELFTEST-BUTTON: pressed power 1 (system_powerdown)"]
        if [plain(line) for line in r.out] != want:
            failures.append(f"it printed {r.out}, want {want}")
        check("a burst's answer says when its presses went and the slowest answer",
              any(re.fullmatch(r"PHONE-SELFTEST-BUTTON: pressed power 4 5 times 150 ms apart \(system_powerdown\): "
                               r"at 0( \d+){4} ms, the slowest answer \d+ ms(; .*)?", line) for line in r.out), "\n".join(r.out))
        cmds = [m for _, m in r.sent]
        if not cmds or cmds[0] != {"execute": "qmp_capabilities"}:
            failures.append(f"QMP began with {cmds[:1]}, not qmp_capabilities")
        events = r.events()
        data = lambda e: (e["data"]["type"], e["data"]["slot"], e["data"]["tracking-id"]) + ((e["data"]["axis"], e["data"]["value"]) if e["data"]["type"] == "data" else ())
        tap = [[data(e) for e in ev] for ev in events[:2]]
        if tap != [[("begin", 0, 1), ("data", 0, 1, "x", 16384), ("data", 0, 1, "y", 32112)], [("end", 0, -1)]]:
            failures.append(f"the tap was {tap}")
        swipe = [[data(e) for e in ev] for ev in events[2:14]]
        xs = [ev[0][4] for ev in swipe[1:11] if ev and len(ev[0]) == 5]
        if len(swipe) != 12 or swipe[0][0] != ("begin", 0, 2) or swipe[11] != [("end", 0, -1)] or xs != sorted(xs) or xs[-1:] != [13107]:
            failures.append(f"the swipe was {swipe}")
        held = [t for t, m in r.sent if m.get("execute") == "input-send-event"][14:16]
        if len(held) != 2 or not 0.65 <= held[1] - held[0] <= 1.0:
            failures.append(f"the long press was held {[round(b - a, 3) for a, b in zip(held, held[1:])]} s, want 0.7")

        # The usb-plug step: a keyboard and a mouse plugged in and pulled
        # through QMP, a stick (a FAT image next to the console file)
        # plugged in; a device it does not plug is not answered.
        plugs = "plug-0a1b2c3d.ask"
        asks = [JOURNAL + frame(plugs, i + 1, b"PHONE-SELFTEST-PLUG: %d %s" % (i + 1, a)) for i, a in enumerate(
            [b"usb-kbd on", b"usb-mouse on", b"usb-mouse off", b"usb-kbd off", b"usb-storage on", b"usb-tablet on", b"usb-kbd off upan.ics"])]
        r = Run(tmp, asks, 3)
        r.end()
        img = os.path.join(os.path.dirname(r.log), "selftest-stick-5.img")
        got = [m for _, m in r.sent if m.get("execute") in ("device_add", "device_del", "blockdev-add", "blockdev-del")]
        check("usb-plug: device_add and device_del as asked, the stick's image added first", got == [
            {"execute": "device_add", "arguments": {"driver": "usb-kbd", "id": "selftest-usb-kbd"}},
            {"execute": "device_add", "arguments": {"driver": "usb-mouse", "id": "selftest-usb-mouse"}},
            {"execute": "device_del", "arguments": {"id": "selftest-usb-mouse"}},
            {"execute": "device_del", "arguments": {"id": "selftest-usb-kbd"}},
            {"execute": "blockdev-add", "arguments": {"driver": "raw", "node-name": "selftest-stick-5", "file": {"driver": "file", "filename": img}}},
            {"execute": "device_add", "arguments": {"driver": "usb-storage", "id": "selftest-usb-storage", "drive": "selftest-stick-5"}}], str(got))
        check("usb-plug: said what it did", r.said("PHONE-SELFTEST-PLUGGED:") == [
            "PHONE-SELFTEST-PLUGGED: usb-kbd 1 plugged in", "PHONE-SELFTEST-PLUGGED: usb-mouse 2 plugged in",
            "PHONE-SELFTEST-PLUGGED: usb-mouse 3 pulled out", "PHONE-SELFTEST-PLUGGED: usb-kbd 4 pulled out",
            "PHONE-SELFTEST-PLUGGED: usb-storage 5 plugged in"], "\n".join(r.out))
        check("usb-plug: a device it does not plug is named and fails the run",
              r.rc == 1 and any("asks for nothing known" in l and "usb-tablet" in l for l in r.out), "\n".join(r.out))
        check("usb-plug: a file asked for on anything but a stick pulled is named, not done",
              any("asks for nothing known" in l and "usb-kbd off upan.ics" in l for l in r.out), "\n".join(r.out))
        stick = stick_files(img) if os.path.exists(img) else None
        gbk = b"\xc8\xd5\xb3\xcc.ICS"
        check("usb-plug: the stick is 4 MiB, one FAT16 partition labelled KARIO with the event to import",
              stick is not None and stick[:2] == (0x0E, b"KARIO") and stick[3] == 4 << 20 and list(stick[2]) == [b"KARIO.ICS", gbk] and
              b"SUMMARY:upan\r\n" in stick[2][b"KARIO.ICS"] and stick[2][b"KARIO.ICS"].startswith(b"BEGIN:VCALENDAR"), str(stick))
        # The selftest's picker finds it by its Chinese name, which the
        # kernel's default code page, 437, reads otherwise.
        check("usb-plug: beside it an empty file named by its short name alone, in GBK",
              stick is not None and stick[4] == 0 and stick[2].get(gbk) == b"" and gbk.decode("cp936") == "\u65e5\u7a0b.ICS" and
              gbk.decode("cp437") != gbk.decode("cp936"), str(stick))

        # The stick pulled: the device goes, then its image's node, and
        # the image.
        asks = [JOURNAL + frame(plugs, i + 1, b"PHONE-SELFTEST-PLUG: %d %s" % (i + 1, a)) for i, a in enumerate([b"usb-storage on", b"usb-storage off"])]
        r = Run(tmp, asks, 3)
        r.end()
        got = [m["execute"] for _, m in r.sent if m.get("execute") in ("device_add", "device_del", "blockdev-add", "blockdev-del")]
        check("usb-plug: the stick pulled, then its node let go", got == ["blockdev-add", "device_add", "device_del", "blockdev-del"] and
              [m["arguments"] for _, m in r.sent if m.get("execute") == "blockdev-del"] == [{"node-name": "selftest-stick-1"}], str(got))
        check("usb-plug: the stick's image gone with it", r.rc == 0 and not os.path.exists(os.path.join(os.path.dirname(r.log), "selftest-stick-1.img")) and
              r.said("PHONE-SELFTEST-PLUGGED:") == ["PHONE-SELFTEST-PLUGGED: usb-storage 1 plugged in", "PHONE-SELFTEST-PLUGGED: usb-storage 2 pulled out"], "\n".join(r.out))

        # A stick pulled with a file asked for, written on it while plugged in
        # as the phone's vfat writes one (its long name; the .part it was
        # written as, renamed, left as deleted entries; two clusters): the
        # image read back, its root in the answer. The file not there, its
        # clusters short of its size, or its .part still there: named, and
        # the run fails.
        ics = b"BEGIN:VCALENDAR\r\n" + b"X-PAD:" + b"x" * 640 + b"\r\nEND:VCALENDAR\r\n"
        kario = len(stick[2][b"KARIO.ICS"]) if stick else "?"
        part = ("upan.ics.part", b"UPANIC~1PAR")
        saved = ("upan.ics", b"UPAN    ICS")
        for what, files, more, wrong in [
                ("saved", [(*part, b"", True), (*saved, ics)], f", upan.ics {len(ics)} bytes", None),
                ("not saved", [], "", "the stick pulled without upan.ics in its root"),
                ("cut short", [(*saved, ics[:512], False, len(ics))], ", upan.ics unreadable",
                 "the stick pulled with upan.ics in its root, but its clusters do not hold it"),
                ("its .part left", [(*saved, ics), (*part, b"x")], f", upan.ics {len(ics)} bytes, upan.ics.part 1 bytes",
                 "the stick pulled with upan.ics.part beside upan.ics")]:
            r = Run(tmp, [JOURNAL + frame(plugs, 1, b"PHONE-SELFTEST-PLUG: 1 usb-storage on")], 4)
            img = os.path.join(os.path.dirname(r.log), "selftest-stick-1.img")
            for _ in range(60):
                if any(m.get("execute") == "device_add" for _, m in r.sent):
                    break
                time.sleep(0.05)
            for f in files:
                put_file(img, *f)
            r.write(console([JOURNAL + frame(plugs, 2, b"PHONE-SELFTEST-PLUG: 2 usb-storage off upan.ics")]))
            r.end()
            root = f"KARIO.ICS {kario} bytes, \u65e5\u7a0b.ICS 0 bytes{more}"
            asked = [l for l in r.out if l.startswith("PHONE-SELFTEST-ASK:")]
            check(f"usb-plug: a stick pulled with the file asked for, {what}: {'fails the run' if wrong else 'passes'}, its root said",
                  r.rc == (1 if wrong else 0) and r.said("PHONE-SELFTEST-PLUGGED: usb-storage 2") == [f"PHONE-SELFTEST-PLUGGED: usb-storage 2 pulled out; its root: {root}"] and
                  (len(asked) == 1 and asked[0].endswith(f"line 2: {wrong}") if wrong else not asked) and not os.path.exists(img), "\n".join(r.out))

        # The backup stick: usb-plug usb-storage on fat32 plugs an empty
        # FAT32 image of 64 MiB, as the small one is plugged; a stick it
        # does not know, a file in a folder's folder, or one that climbs
        # out are not answered.
        asks = [JOURNAL + frame(plugs, i + 1, b"PHONE-SELFTEST-PLUG: %d %s" % (i + 1, a)) for i, a in enumerate(
            [b"usb-storage on fat32", b"usb-storage on fat16", b"usb-kbd on fat32", b"usb-storage off KarioBackups/2026/x.kbak", b"usb-storage off ../x.kbak"])]
        r = Run(tmp, asks, 3)
        r.end()
        img = os.path.join(os.path.dirname(r.log), "selftest-stick-1.img")
        got = [m for _, m in r.sent if m.get("execute") in ("device_add", "blockdev-add")]
        check("usb-plug fat32: its image added, then the stick", got == [
            {"execute": "blockdev-add", "arguments": {"driver": "raw", "node-name": "selftest-stick-1", "file": {"driver": "file", "filename": img}}},
            {"execute": "device_add", "arguments": {"driver": "usb-storage", "id": "selftest-usb-storage", "drive": "selftest-stick-1"}}], str(got))
        nothing = [l for l in r.out if "asks for nothing known" in l]
        check("usb-plug fat32: a stick it does not know, a folder's folder, a name climbing out: named, not done, the run fails",
              r.rc == 1 and len(nothing) == 4 and all(any(a in l for l in nothing) for a in ("on fat16", "usb-kbd on fat32", "KarioBackups/2026/x.kbak", "../x.kbak")) and
              r.said("PHONE-SELFTEST-PLUGGED:") == ["PHONE-SELFTEST-PLUGGED: usb-storage 1 plugged in"], "\n".join(r.out))
        stick = fat32_files(img) if os.path.exists(img) else None
        check("usb-plug fat32: 64 MiB, one FAT32 partition from sector 2048 labelled KARIOBAK, FAT32 by its clusters, its root empty",
              stick is not None and stick[0] == 0x0C and stick[1] == (64 << 20) // 512 - 2048 and stick[2:4] == (b"KARIOBAK", b"KARIOBAK") and
              stick[4] >= 65525 and stick[5] == stick[4] - 1 and stick[6] and stick[7] == [] and stick[8] == 64 << 20, str(stick))
        # mkfs.fat's own checker, where the machine has it: the partition
        # as one file.
        fsck = shutil.which("fsck.fat") or shutil.which("fsck.vfat")
        if fsck and stick:
            with open(img, "rb") as f:
                f.seek(2048 * 512)
                part = f.read()
            alone = os.path.join(tmp, "fat32-partition.img")
            with open(alone, "wb") as f:
                f.write(part)
            p = subprocess.run([fsck, "-n", alone], capture_output=True, text=True)
            check("usb-plug fat32: fsck.fat -n finds nothing wrong", p.returncode == 0, p.stdout + p.stderr)
        else:
            print("qemu-buttons-test: no fsck.fat on this machine: the FAT32 image not checked by it")

        # The backup written into its KarioBackups folder as the phone's
        # vfat writes one (the folder made, long names, the .part renamed
        # left as deleted entries, the file over several clusters), then
        # the stick pulled with "KarioBackups/kario-*.kbak" asked for: its
        # files said, folder and all. Missing, short of its clusters, or
        # with its .part beside it: named, and the run fails.
        kbak = b"kario-backup/1\n" * 200
        name, short = "kario-20261225-101500.kbak", b"KARIO-~1KBA"
        part = ("kario-20261225-101500.kbak.part", b"KARIO-~2PAR")
        want = "KarioBackups/kario-*.kbak"
        for what, files, more, wrong in [
                ("written", [(*part, b"", True), (name, short, kbak)], f", KarioBackups/{name} {len(kbak)} bytes", None),
                ("not written", [], "", f"the stick pulled without {want} on it"),
                ("cut short", [(name, short, kbak[:1024], False, len(kbak))], f", KarioBackups/{name} unreadable",
                 f"the stick pulled with KarioBackups/{name} on it, but its clusters do not hold it"),
                ("its .part left", [(name, short, kbak), (*part, b"x")], f", KarioBackups/{name} {len(kbak)} bytes, KarioBackups/{part[0]} 1 bytes",
                 f"the stick pulled with KarioBackups/{part[0]} beside KarioBackups/{name}")]:
            r = Run(tmp, [JOURNAL + frame(plugs, 1, b"PHONE-SELFTEST-PLUG: 1 usb-storage on fat32")], 4)
            img = os.path.join(os.path.dirname(r.log), "selftest-stick-1.img")
            for _ in range(60):
                if any(m.get("execute") == "device_add" for _, m in r.sent):
                    break
                time.sleep(0.05)
            put_fat32(img, files)
            r.write(console([JOURNAL + frame(plugs, 2, b"PHONE-SELFTEST-PLUG: 2 usb-storage off " + want.encode())]))
            r.end()
            asked = [l for l in r.out if l.startswith("PHONE-SELFTEST-ASK:")]
            check(f"usb-plug fat32: pulled with {want} asked for, {what}: {'fails the run' if wrong else 'passes'}, its files said",
                  r.rc == (1 if wrong else 0) and r.said("PHONE-SELFTEST-PLUGGED: usb-storage 2") == [f"PHONE-SELFTEST-PLUGGED: usb-storage 2 pulled out; its root: KarioBackups/{more}"] and
                  (len(asked) == 1 and asked[0].endswith(f"line 2: {wrong}") if wrong else not asked) and not os.path.exists(img), "\n".join(r.out))

        # A kernel line inside requests, each its own case: the presses
        # bursts and the touches taps, so a number cut short shows.
        two = (None, SYSRQ)
        cases = [
            ("at the start of a press", press(5, b" x3 20ms"), start, None, 3),
            ("in the middle of a touch", touch(4, b"tap 1234 5678"), inside(b"1234", 2), None, (1234, 5678)),
            ("at the end of a press", press(6, b" x4 20ms"), end, None, 4),
            ("at the start of a touch", touch(5, b"tap 2500 7500"), start, None, (2500, 7500)),
            ("in the middle of a press", press(7, b" x2 20ms"), inside(b"power", 2), None, 2),
            ("at the end of a touch", touch(6, b"tap 4321 8765"), end, None, (4321, 8765)),
            ("two in a row in a press", press(8, b" x5 20ms"), inside(b"x5", 1), two, 5),
            ("two in a row in a touch", touch(7, b"tap 6000 3000"), inside(b"6000", 2), two, (6000, 3000)),
            ("one after another, the press", press(9, b" x2 20ms"), inside(b"x2", 1), None, 2),
            ("one after another, the touch", touch(8, b"tap 7000 2000"), inside(b"7000", 1), None, (7000, 2000)),
        ]
        lines, mended = [b"[   70.000000] selftest-boot.sh[400]: phone-shell selftest: 3 cases"], []
        for _, line, at, kernel, _ in cases:
            mended.append(len(lines))
            lines = splice(lines + [line], len(lines), at(line), kernel and (quoting(line),) + kernel[1:])
        r = Run(tmp, lines, 3).end()
        for (what, line, _, _, want), at in zip(cases, mended):
            if isinstance(want, int):
                n = int(line.split(b"power ")[1].split(b" ")[0])
                said = f"PHONE-SELFTEST-BUTTON: pressed power {n} {want} times 20 ms apart (system_powerdown)"
                check(f"a kernel line {what}: pressed as asked", said in [plain(line) for line in r.out], "\n".join(r.out))
            else:
                check(f"a kernel line {what}: touched where asked", (q(want[0]), q(want[1])) in r.taps(), f"taps {r.taps()}\n" + "\n".join(r.out))
            named = f"PHONE-SELFTEST-ASK: {r.log}: line {at + 1}: "
            check(f"a kernel line {what}: the mended line named", any(s.startswith(named) and " mended, " in s for s in r.out), "\n".join(r.out))
        presses = sum(want for _, _, _, _, want in cases if isinstance(want, int))
        check("kernel lines inside requests: nothing else pressed", len(r.powerdowns()) == presses, f"{len(r.powerdowns())} presses, want {presses}")
        check("kernel lines inside requests: nothing else touched", len(r.taps()) == 5, f"taps {r.taps()}")
        check("kernel lines inside requests: exit status 0", r.rc == 0, "\n".join(r.out))

        # Damaged past mending, said again otherwise, asking for nothing
        # known, cut with its rest gone: not answered, named; the sound
        # repeat of the damaged one answered.
        hurt = press(10, b" x2 20ms").replace(b"x2 20ms", b"x3 20ms")
        gone = touch(9, b"tap 1000 1000")
        lines = [hurt, press(10, b" x2 20ms"), press(11), press(11, b" x9 20ms"),
                 JOURNAL + frame(ASKER, 12, b"PHONE-SELFTEST-SHAKE: 3"), splice([gone], 0, inside(b"1000", 2)(gone))[0]]
        r = Run(tmp, lines, 2).end()
        wrong = r.said("PHONE-SELFTEST-ASK")
        check("a request that cannot be read: exit status 1", r.rc == 1, f"exit status {r.rc}")
        check("damaged past mending: not answered, its sound repeat answered",
              [plain(line) for line in r.said("PHONE-SELFTEST-BUTTON")] == ["PHONE-SELFTEST-BUTTON: pressed power 10 2 times 20 ms apart (system_powerdown)",
                                                                           "PHONE-SELFTEST-BUTTON: pressed power 11 (system_powerdown)"]
              and len(r.powerdowns()) == 3, "\n".join(r.out))
        for what, says in [("damaged past mending", f"{r.log}: line 1: {ASKER} line 10 damaged, its sum holds neither as it is nor with a kernel line taken out: not answered: "),
                           ("said again otherwise", f"{r.log}: line 4: {ASKER} line 11 again, not as at line 3: not answered: "),
                           ("asking for nothing known", f"{r.log}: line 5: {ASKER} line 12 asks for nothing known: PHONE-SELFTEST-SHAKE: 3"),
                           ("a kernel line inside, its rest gone", f"{r.log}: line 6: {TOUCHES} line 9 damaged")]:
            check(f"{what}: named with the machine's console and line", any(says in s for s in wrong), "\n".join(r.out))
        check("a request that cannot be read: nothing touched", r.taps() == [], f"taps {r.taps()}")

        # As the console grows: a request still being written (QEMU writes
        # the serial port's bytes as they come), one cut by a kernel line
        # whose rest comes later.
        r = Run(tmp, [b"[   70.000000] selftest-boot.sh[400]: phone-shell selftest: 1 case"], 6)
        time.sleep(1)
        slow = touch(10, b"tap 5000 9800")
        r.write(slow[:-2])
        time.sleep(1.5)
        r.write(slow[-2:] + b"\r\n")
        time.sleep(1)
        late = press(13, b" x3 20ms")
        k = inside(b"x3", 1)(late)
        r.write(late[:k] + quoting(late) + b"\r\n")
        time.sleep(1.5)
        r.write(late[k:] + b"\r\n")
        r.end()
        check("a request still being written: touched where asked, once", r.taps() == [(q(5000), q(9800))], f"taps {r.taps()}")
        check("a request whose rest came later: pressed as asked",
              [plain(line) for line in r.said("PHONE-SELFTEST-BUTTON")] == ["PHONE-SELFTEST-BUTTON: pressed power 13 3 times 20 ms apart (system_powerdown)"],
              "\n".join(r.out))
        check("as the console grows: nothing damaged, exit status 0", r.rc == 0 and not [s for s in r.out if "damaged" in s], "\n".join(r.out))

        # A burst on a busy host: each press the gap after the one before
        # as sent, and once the line is down and the guest has taken the
        # drop. Before, presses were timed from the burst's start, and each
        # of these made two presses one (night chains d87b and r121: "9 of
        # 10 presses").
        bursts = [
            ("the monitor answering a press 120 ms late", dict(late={3: 0.12}), 150, None),
            ("the line dropping 30 ms late, the guest 60 ms late to take an edge", dict(pulse=0.13, lag=0.06), 150,
             "press \\d waited \\d+ ms: the line's drop not yet taken by the guest"),
            ("presses asked for 120 ms apart, the guest 30 ms late", dict(lag=0.03), 120, None),
            ("the PL061 unreadable, an answer 120 ms late", dict(late={3: 0.12}, xp=False), 150,
             "the PL061 not read \\(xp /8wx 0x090303fc: 00000000090303fc: Cannot access memory\\): paced by the monitor's answers alone"),
        ]
        for what, board, gap, note in bursts:
            r = Run(tmp, [press(1, b" x5 %dms" % gap)], 1, board).end()
            held = r.board.held()
            check(f"{what}: the guest saw five presses", len(held) == 5, f"held {held}\n" + "\n".join(r.out))
            answer = r.said("PHONE-SELFTEST-BUTTON")
            at = re.search(r": at ([\d ]+) ms", answer[0]) if len(answer) == 1 else None
            at = [int(v) for v in at.group(1).split()] if at else []
            check(f"{what}: each sent the gap after the one before at least",
                  len(at) == 5 and all(b - a >= gap - 1 for a, b in zip(at, at[1:])), "\n".join(r.out))
            check(f"{what}: said what waited", len(answer) == 1 and re.search(f"; {note}" if note else r"ms\Z", answer[0]), "\n".join(r.out))

        # Presses closer than the line's pulse are one press held
        # (charger-test.sh's hold of 2.4 s): the line never down between.
        # The pulse here is 300 ms, so that a press a slow test machine
        # sends late does not end the hold.
        r = Run(tmp, [press(1, b" x30 80ms")], 1, dict(pulse=0.3)).end()
        held = r.board.held()
        check("presses closer than the pulse: one press held 2.6 s", len(held) == 1 and 2.55 <= held[0] <= 3.3 and r.board.drops == 1,
              f"held {held}, the line down {r.board.drops} times")
        check("presses closer than the pulse: said so", any(re.search(r"\(system_powerdown\): one press held, at 0 \d+ ", line) for line in r.out),
              "\n".join(r.out))
    for f in failures:
        print("FAIL:", f)
    print("qemu-buttons-test:", "FAIL" if failures else "PASS")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
