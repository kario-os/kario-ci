#!/usr/bin/env python3
"""Test yocto/qemu-buttons.py against made-up consoles, monitors and QMP
sockets. Each request (a line of an .ask console file, as the selftest's
steps say it through the journal and charger-test.sh with console-file)
is answered once, in order: power with system_powerdown, a burst with its
presses the gap apart, a button the emulator lacks reported and not
pressed; a touch through QMP, a tap a finger down in slot 0 at the point
(in QEMU's 0..32767) and up again, a swipe moving it on the way, a long
press holding it. Requests that come while it runs are answered too, and
it ends with the QEMU process. A request said again is answered once, one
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
import socket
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
        # through QMP; a device it does not plug is not answered.
        plugs = "plug-0a1b2c3d.ask"
        asks = [JOURNAL + frame(plugs, i + 1, b"PHONE-SELFTEST-PLUG: %d %s" % (i + 1, a)) for i, a in enumerate(
            [b"usb-kbd on", b"usb-mouse on", b"usb-mouse off", b"usb-kbd off", b"usb-storage on"])]
        r = Run(tmp, asks, 3)
        r.end()
        got = [m for _, m in r.sent if m.get("execute") in ("device_add", "device_del")]
        check("usb-plug: device_add and device_del as asked", got == [
            {"execute": "device_add", "arguments": {"driver": "usb-kbd", "id": "selftest-usb-kbd"}},
            {"execute": "device_add", "arguments": {"driver": "usb-mouse", "id": "selftest-usb-mouse"}},
            {"execute": "device_del", "arguments": {"id": "selftest-usb-mouse"}},
            {"execute": "device_del", "arguments": {"id": "selftest-usb-kbd"}}], str(got))
        check("usb-plug: said what it did", r.said("PHONE-SELFTEST-PLUGGED:") == [
            "PHONE-SELFTEST-PLUGGED: usb-kbd 1 plugged in", "PHONE-SELFTEST-PLUGGED: usb-mouse 2 plugged in",
            "PHONE-SELFTEST-PLUGGED: usb-mouse 3 pulled out", "PHONE-SELFTEST-PLUGGED: usb-kbd 4 pulled out"], "\n".join(r.out))
        check("usb-plug: a device it does not plug is named and fails the run",
              r.rc == 1 and any("asks for nothing known" in l and "usb-storage" in l for l in r.out), "\n".join(r.out))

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
