#!/usr/bin/env python3
"""Walk the setup wizard's language step on a phone.gui=1 QEMU boot from a
new data partition (yocto/qemu-setupwizard.sh; 19-core-apps.md §1.7): the
Shell must begin the wizard, and each way off the language step must reach
the next step in the Shell's log and on the screen, then Back returns to
it. The ways, in order: OK on Automatic (the language kept); another
language, English, chosen with the keys (the language changes, so the
renderer starts again in it and must be back); a tap on the middle soft
key (OK on the language chosen) and one on the right soft key (Skip), as
on the OnePlus 6T without a keyboard. The Shell's log comes relayed on the
console (phone.gui-console), read with qemu-console.py; keys go through the
human monitor, the finger through QMP (qemu_touch.py); each screen is
screendumped into <out-dir>. A line each:

    PHONE-SETUPWIZARD: <name>-<step>: PASS|FAIL (<detail>)

The monitor quits QEMU at the end. Exit status 0 when every step passed.

Usage: qemu-setupwizard.py <name> <console-log> <monitor-socket> <qmp-socket> <out-dir>
"""
import os
import re
import socket
import subprocess
import sys
import time

import qemu_touch

HERE = os.path.dirname(os.path.abspath(__file__))
# The status bar's rows (its clock), left out when screens are compared.
STATUS_ROWS = 32
# The soft keys' bar on the 480x640 screen, in ten-thousandths: its middle
# key (OK) and its right one (the page's own: the wizard's Skip).
SOFT_OK = (5000, 9810)
SOFT_RIGHT = (8333, 9810)
STEP = re.compile(r'setup: step "([a-z]+)"')
# The language three rows below Automatic (i18n/languages.json: Simplified
# Chinese, Traditional Chinese, English), not the emulator's region's (CN).
OTHER = ("en", ["down", "down", "down", "ret"])


def steps(lines):
    """The steps the Shell's log says the wizard went to, in order."""
    return [m.group(1) for l in lines for m in [STEP.search(l)] if m]


def count(lines, text):
    return sum(text in l for l in lines)


def blank(shot):
    """Whether a screendump's picture below the status bar is one colour."""
    return len(set(shot[::97])) <= 1


def walk(said, key, tap, shot, wait, say, scale=1):
    """The walk: said() the console's lines so far, key(name) presses a key,
    tap(x, y) taps there, shot(name) the screen below the status bar
    screendumped as name, wait(seconds) lets time pass, say(step, ok,
    detail) reports a step. Whether every step passed."""
    def until(cond, seconds):
        end = seconds * scale
        while True:
            lines = said()
            if cond(lines):
                return lines
            if end <= 0:
                return None
            wait(2)
            end -= 2

    ok = True

    def report(step, good, detail):
        nonlocal ok
        say(step, good, detail)
        ok = ok and good

    lines = until(lambda l: count(l, "setup: begun") and count(l, "PHONE-GUI-READY"), 900)
    if lines is None:
        lines = said()
        report("begun", False, f"no {'setup: begun' if not count(lines, 'setup: begun') else 'PHONE-GUI-READY'} on the console")
        return False
    report("begun", True, "a new data partition: the Shell began the wizard, the renderer ready")
    wait(8)
    at = shot("01-language")
    touch = until(lambda l: count(l, "PHONE-GUI-INPUT touchscreen added"), 60) is not None

    def forward(step, name, act, language=None):
        """act() on the language step: the next step in the log, the
        screen another, not blank; with language, that one in force and
        the renderer started again in it."""
        before = said()
        n, restarted = len(steps(before)), count(before, "PHONE-GUI-RESTARTED")
        act()

        def done(l):
            new = steps(l)[n:]
            return new and (not language or count(l, f"language {language}") and count(l, "PHONE-GUI-RESTARTED") > restarted)
        lines = until(done, 120)
        new = steps(lines or said())[n:]
        if lines is None or new[0] == "language":
            if new and new[0] != "language":
                detail = f"to the step {new[0]!r}"
            else:
                detail = f"still at the language step: {'the log says ' + ', '.join(new) if new else 'nothing in the log'}"
            if language:
                now = said()
                detail += (f"; language {language} {'in force' if count(now, f'language {language}') else 'NOT in force'}, the renderer "
                           f"{'started again' if count(now, 'PHONE-GUI-RESTARTED') > restarted else 'NOT started again'}")
            report(step, False, detail)
            return False
        wait(6 if language else 4)
        after = shot(name)
        if after == at or blank(after):
            report(step, False, f"the log went to the step {new[0]!r}, but the screen {'stayed on the language step' if after == at else 'is blank'}")
            return False
        report(step, True, f"to the step {new[0]!r}, on the screen too" + (f"; language {language}, the renderer started again" if language else ""))
        return True

    def back(step):
        nonlocal at
        n = len(steps(said()))
        key("esc")
        lines = until(lambda l: steps(l)[n:], 60)
        new = steps(lines or said())[n:]
        if not new or new[0] != "language":
            report(step, False, f"Back went to {new[0]!r}" if new else "Back: nothing in the log")
            return False
        wait(4)
        at = shot(step)
        return True

    def keys(names):
        for k in names:
            key(k)
            wait(1.5)

    if forward("ok", "02-ok", lambda: key("ret")) and back("03-back"):
        lang, presses = OTHER
        if forward("other-language", "04-other-language", lambda: keys(presses), lang) and back("05-back"):
            if not touch:
                report("tap-ok", False, "the renderer did not find the touchscreen")
            elif forward("tap-ok", "06-tap-ok", lambda: tap(*SOFT_OK)) and back("07-back"):
                forward("tap-skip", "08-tap-skip", lambda: tap(*SOFT_RIGHT))
    return ok


class Monitor:
    """QEMU's human monitor on a socket: a line in, its answer to the prompt."""

    def __init__(self, path):
        for _ in range(120):
            try:
                self.s = socket.socket(socket.AF_UNIX)
                self.s.connect(path)
                break
            except OSError:
                time.sleep(1)
        else:
            sys.exit(f"{path}: the monitor did not come")
        self.s.settimeout(5)
        self.read()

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

    def cmd(self, line):
        self.s.sendall(line.encode() + b"\n")
        return self.read()


def main(argv):
    if len(argv) != 5:
        sys.exit(__doc__)
    name, log, mon_path, qmp_path, out = argv
    os.makedirs(out, exist_ok=True)

    def said():
        r = subprocess.run([sys.executable, os.path.join(HERE, "qemu-console.py"), "text", log],
                           stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
        return r.stdout.decode(errors="replace").splitlines()

    m = Monitor(mon_path)
    qmp = qemu_touch.QMP(qmp_path)
    taps = [0]

    def tap(x, y):
        taps[0] += 1
        qemu_touch.play(qmp, qemu_touch.gesture("tap", [x, y], taps[0]))

    def shot(what):
        path = os.path.join(out, what + ".ppm")
        if os.path.exists(path):
            os.remove(path)
        m.cmd(f"screendump {path}")
        for _ in range(20):
            if os.path.exists(path) and os.path.getsize(path) > 0:
                break
            time.sleep(0.5)
        try:
            with open(path, "rb") as f:
                data = f.read()
            w, h = (int(v) for v in data.split(maxsplit=3)[1:3])
            return data[-(h - STATUS_ROWS) * w * 3:]
        except (OSError, ValueError):
            return b""

    def say(step, good, detail):
        print(f"PHONE-SETUPWIZARD: {name}-{step}: {'PASS' if good else 'FAIL'} ({detail})", flush=True)

    try:
        ok = walk(said, lambda k: m.cmd(f"sendkey {k}"), tap, shot, time.sleep, say)
    finally:
        m.cmd("quit")
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
