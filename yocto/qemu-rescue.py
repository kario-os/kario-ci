#!/usr/bin/env python3
"""The keys of rescue mode's QEMU test (qemu-rescue.sh, 43-phone-partitions.md
§8.4): follows one boot's console and works rescue mode's screens through
QMP's input-send-event, as a user holding the phone's keys would. The
events name no device: QEMU's device argument takes a display's console
only, and the emulator's USB keyboards are bound to none; they go to the
keyboard added last, and phone-rescue reads every keyboard. A key QEMU
refuses fails the step. phone-rescue logs every screen it draws to
the kernel log, so the console tells which screen is up and what is
selected:

    phone-rescue: screen <id>, selected <item> (<items>): <title>

Steps, in order (each waits for its screen):
    hold            volume down and power held from the start until the
                    main screen is up (a USB reset forgets held keys, so
                    they are pressed again until then)
    expect:<regex>  a console line matching <regex>
    choose:<item>   on the screen up now: down to <item>, then enter
    key:<qcode>     one key pressed
    shot:<file>     the display into <file> (PPM, QMP's screendump), a
                    moment after the step before: the framebuffer reaches
                    the display a little after the console line
    outer:<file>    the flip's outer display (QEMU's device outer) into
                    <file> once phone-rescue has logged its picture there,
                    and that picture on it: the dump's dots (black where
                    under half bright) as a binary PBM have the checksum
                    phone-rescue logged of its own; dumped again a few
                    times while the picture reaches the display. It sends
                    no key; failing, it stops QEMU
    quit            QEMU stops (QMP quit)

Usage: qemu-rescue.py <console-log> <qmp-socket> <qemu-pid> <step>...
Prints PHONE-RESCUE: lines; exits 1 when a step is not done in time."""
import json
import os
import re
import socket
import sys
import time
import zlib

SCREEN = re.compile(rb"phone-rescue: screen ([^,:]+), selected (\S+) \(([^)]*)\)")
OUTER = re.compile(rb"phone-rescue: outer display .*; picture crc32 ([0-9a-f]{8})")
WAIT = 300
SETTLE = 2
DUMPS = 5
# phone-rescue waits 30 s for the outer display's card.
OUTER_WAIT = 60


def ppm_dots(data):
    """A binary PPM's (P6, QEMU's screendump) width, height and dots as a
    binary PBM (P4), black where a pixel is under half bright; None for
    anything else."""
    m = re.match(rb"P6\s+(\d+)\s+(\d+)\s+255\s", data)
    if not m:
        return None
    w, h = int(m.group(1)), int(m.group(2))
    px = data[m.end():m.end() + 3 * w * h]
    if len(px) != 3 * w * h:
        return None
    rows = bytearray()
    for y in range(h):
        row = bytearray((w + 7) // 8)
        for x in range(w):
            i = 3 * (y * w + x)
            if px[i] + px[i + 1] + px[i + 2] < 3 * 128:
                row[x // 8] |= 0x80 >> (x % 8)
        rows += row
    return w, h, b"P4\n%d %d\n" % (w, h) + bytes(rows)


class QMPError(Exception):
    pass


class QMP:
    def __init__(self, path):
        self.path, self.s, self.buf = path, None, b""
        # QEMU's last refusal: {"error": {"class": ..., "desc": ...}}.
        self.error = None

    def cmd(self, execute, arguments=None):
        for _ in range(60):
            if self.s is None:
                try:
                    s = socket.socket(socket.AF_UNIX)
                    s.settimeout(10)
                    s.connect(self.path)
                    self.s, self.buf = s, b""
                    self.reply()
                    self.send("qmp_capabilities")
                except OSError:
                    self.s = None
                    time.sleep(1)
                    continue
            try:
                return self.send(execute, arguments)
            except OSError:
                self.s = None
        return False

    def send(self, execute, arguments=None):
        msg = {"execute": execute}
        if arguments:
            msg["arguments"] = arguments
        self.s.sendall(json.dumps(msg).encode() + b"\n")
        r = self.reply()
        if "error" in r:
            self.error = r["error"].get("desc") or str(r["error"])
        return "return" in r

    def reply(self):
        while True:
            while b"\n" not in self.buf:
                chunk = self.s.recv(4096)
                if not chunk:
                    raise OSError("QMP closed")
                self.buf += chunk
            line, self.buf = self.buf.split(b"\n", 1)
            msg = json.loads(line)
            if "event" not in msg:
                return msg

    def keys(self, names, down):
        events = [{"type": "key", "data": {"down": down, "key": {"type": "qcode", "data": n}}} for n in names]
        self.error = None
        if not self.cmd("input-send-event", {"events": events}) and self.error:
            raise QMPError(self.error)
        return True

    def press(self, name):
        self.keys([name], True)
        time.sleep(0.1)
        self.keys([name], False)
        time.sleep(0.3)


class Console:
    def __init__(self, path, pid):
        self.path, self.pid, self.at, self.seen = path, pid, 0, []
        # The screen drawn last and how many screen lines came so far.
        self.screen, self.screens = None, 0

    def alive(self):
        try:
            os.kill(self.pid, 0)
        except ProcessLookupError:
            return False
        except PermissionError:
            pass
        return True

    def lines(self):
        """The lines written since the last call."""
        try:
            with open(self.path, "rb") as f:
                f.seek(self.at)
                data = f.read()
        except FileNotFoundError:
            return []
        end = data.rfind(b"\n") + 1
        self.at += end
        new = data[:end].splitlines()
        for line in new:
            m = SCREEN.search(line)
            if m:
                self.screen, self.screens = m, self.screens + 1
        self.seen += new
        return new

    def wait(self, test, tick=None, wait=WAIT):
        """The first new line test accepts; tick runs between polls."""
        deadline = time.time() + wait
        while time.time() < deadline:
            for line in self.lines():
                got = test(line)
                if got:
                    return got
            if not self.alive():
                return None
            if tick:
                tick()
            time.sleep(0.2)
        return None

    def drawn(self, after, tick=None):
        """The screen once a screen line beyond the after-th came."""
        if self.screens > after:
            return self.screen
        return self.wait(lambda _: self.screens > after and self.screen, tick)


def say(msg):
    print("PHONE-RESCUE: " + msg, flush=True)


def main(argv):
    if len(argv) < 5:
        print(__doc__, file=sys.stderr)
        return 2
    con, qmp = Console(argv[1], int(argv[3])), QMP(argv[2])
    # A choice is made on a screen drawn after the last key: the count of
    # screen lines before it.
    after = 0
    # Where the last key went: what an expect step looks for may come
    # before the screen line that followed it.
    mark = 0
    step = None
    try:
        for step in argv[4:]:
            if not step.startswith(("expect:", "outer:")):
                mark = len(con.seen)
            if step == "hold":
                got = con.drawn(con.screens, lambda: qmp.keys(["volumedown", "power"], True))
                qmp.keys(["volumedown", "power"], False)
                if not got or got.group(1) != b"main":
                    say(f"{step}: FAIL (no main screen)")
                    return 1
                after = con.screens - 1
            elif step.startswith("expect:"):
                rx = re.compile(step[7:].encode())
                if not any(rx.search(l) for l in con.seen[mark:]) and not con.wait(rx.search):
                    say(f"{step}: FAIL (not on the console)")
                    return 1
            elif step.startswith("choose:"):
                want = step[7:].encode()
                screen = con.drawn(after)
                if not screen or want not in screen.group(3).split():
                    say(f"{step}: FAIL (screen {screen and screen.group(1).decode()} has no {want.decode()})")
                    return 1
                items, at = screen.group(3).split(), screen.group(1)
                n = items.index(want) - items.index(screen.group(2))
                for _ in range(abs(n)):
                    before = con.screens
                    qmp.press("down" if n > 0 else "up")
                    moved = con.drawn(before)
                    if not moved or moved.group(1) != at:
                        say(f"{step}: FAIL (screen {at.decode()} did not move)")
                        return 1
                after = con.screens
                qmp.press("ret")
            elif step.startswith("key:"):
                after = con.screens
                qmp.press(step[4:])
            elif step.startswith("shot:"):
                time.sleep(SETTLE)
                qmp.error = None
                if not qmp.cmd("screendump", {"filename": step[5:]}) or not os.path.isfile(step[5:]):
                    say(f"{step}: FAIL (no screen dump: {qmp.error or 'no file'})")
                    return 1
            elif step.startswith("outer:"):
                said = next((m for m in map(OUTER.search, con.seen) if m), None) or con.wait(OUTER.search, wait=OUTER_WAIT)
                if not said:
                    say(f"{step}: FAIL (phone-rescue drew nothing on the outer display)")
                    qmp.cmd("quit")
                    return 1
                want, got, digest = said.group(1).decode(), None, None
                for _ in range(DUMPS):
                    time.sleep(SETTLE)
                    qmp.error = None
                    if qmp.cmd("screendump", {"filename": step[6:], "device": "outer"}) and os.path.isfile(step[6:]):
                        with open(step[6:], "rb") as f:
                            got = ppm_dots(f.read())
                        digest = got and f"{zlib.crc32(got[2]):08x}"
                        if digest == want:
                            break
                if digest != want:
                    on = f"{got[0]}x{got[1]} dots, crc32 {digest}" if got else (qmp.error or "no PPM")
                    say(f"{step}: FAIL (the outer display ({on}) is not phone-rescue's picture, crc32 {want})")
                    qmp.cmd("quit")
                    return 1
                black = sum(bin(b).count("1") for b in got[2][got[2].index(b"\n", 3) + 1:])
                say(f"{step}: {got[0]}x{got[1]}, {black} black dots, crc32 {want}")
            elif step == "quit":
                qmp.cmd("quit")
            else:
                say(f"{step}: unknown step")
                return 2
            say(f"{step}: done")
    except QMPError as e:
        say(f"{step}: FAIL (QEMU refused the keys: {e})")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
