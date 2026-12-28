#!/usr/bin/env python3
"""The Shell's Restart on QEMU (yocto/qemu-reboot.sh), through the human
monitor: once the Shell is up (PHONE-GUI-READY on the console), the power
button held for the power menu (system_powerdown again and again for
0.9 s, as qemu-gui-drive.py's power part: QEMU's virt machine holds its
gpio-keys line down 100 ms from each), then a key of it (chosen with a
key it acts at once, as a tapped entry does once confirmed). Each step
goes on stdout as a PHONE-REBOOT-DRIVE line; qemu-reboot.sh judges the
console. Exit status 1 when a step did not come. The plans:

  back        2 (Restart), the console watched until the Shell of the
              next boot is up, then QEMU quit (-action reboot=reset)
  off         2 (Restart), then QEMU's own end at the restart
              (-action reboot=shutdown: the 6T's restart that ended as a
              power-off)
  system-off  a boot in charger mode right after that: the Shell must come
              up, not the charger's screen; then 1 (Power off) and QEMU's
              end at the power-off
  charger     a boot in charger mode after that power-off: the charger's
              screen must come up, not the Shell; QEMU quit

Usage: qemu-reboot.py <console-log> <monitor-socket> <the run's pid> [plan]
"""
import os
import re
import socket
import sys
import time

log, mon_path, pid = sys.argv[1], sys.argv[2], int(sys.argv[3])
plan = sys.argv[4] if len(sys.argv) > 4 else "back"
TERMINAL = re.compile(rb"\x1b\[[0-9;?]*[A-Za-z]")
READY = re.compile(r"PHONE-GUI-READY")
CHARGER = re.compile(r"phone-charger: sleep: ")
MENU = re.compile(r"power key: long press.*: the power menu")
ASKED = {"2": re.compile(r"phone-shell: power: reboot"), "1": re.compile(r"phone-shell: power: poweroff")}
DOWN = re.compile(r"reboot: (Restarting system|Power down)")
# Seconds, at most: a boot to its Shell under TCG on a busy host, a
# shutdown, the Shell's answer to a key.
BOOT, SHUTDOWN, ANSWER = 900, 300, 30


def say(line):
    print("PHONE-REBOOT-DRIVE: " + line, flush=True)


def lines():
    try:
        with open(log, "rb") as f:
            raw = f.read()
    except FileNotFoundError:
        return []
    return [TERMINAL.sub(b"", l).decode(errors="replace") for l in raw.replace(b"\r", b"").split(b"\n")]


def found(pat):
    return [l for l in lines() if pat.search(l)]


def alive():
    try:
        os.kill(pid, 0)
        return True
    except OSError:
        return False


def wait(pat, n, timeout):
    """The console's lines pat finds once there are n; None after timeout
    seconds, or once the run is gone."""
    end = time.time() + timeout
    while True:
        got = found(pat)
        if len(got) >= n:
            return got
        if time.time() > end or not alive():
            return None
        time.sleep(1)


def gone(timeout):
    """Whether the run ended within timeout seconds."""
    end = time.time() + timeout
    while alive():
        if time.time() > end:
            return False
        time.sleep(1)
    return True


class Monitor:
    def __init__(self, path):
        for _ in range(120):
            try:
                self.s = socket.socket(socket.AF_UNIX)
                self.s.connect(path)
                break
            except OSError:
                time.sleep(1)
        else:
            sys.exit("PHONE-REBOOT-DRIVE: the monitor's socket did not appear")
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
        except (socket.timeout, OSError):
            pass
        return buf

    def cmd(self, line):
        try:
            self.s.sendall(line.encode() + b"\n")
        except OSError:
            return b""
        return self.read()


def up(want, other):
    """Waits for the boot's screen: want's line, or other's, which fails."""
    pats = {"the Shell": READY, "the charger's screen": CHARGER}
    end = time.time() + BOOT
    while time.time() < end and alive():
        for name, pat in pats.items():
            if found(pat):
                if name == other:
                    say(f"FAIL: {name} came up, not {want}: {found(pat)[0].strip()}")
                    return False
                say(f"{want} is up: {found(pat)[0].strip()}")
                return True
        time.sleep(1)
    say(f"FAIL: neither the Shell nor the charger's screen within {BOOT} s of the boot")
    return False


def choose(m, key):
    """The power menu, then key in it; whether the Shell asked systemd."""
    time.sleep(10)
    for attempt in (1, 2):
        before = len(found(MENU))
        t0 = time.monotonic()
        while time.monotonic() - t0 < 0.9:
            m.cmd("system_powerdown")
            time.sleep(0.05)
        got = wait(MENU, before + 1, ANSWER)
        if got:
            say(f"the power button held 0.9 s: {got[-1].strip()}")
            break
        say(f"the power button held 0.9 s: no power menu within {ANSWER} s (try {attempt})")
        time.sleep(5)
    else:
        say("FAIL: no power menu")
        return False
    m.cmd("sendkey " + key)
    got = wait(ASKED[key], 1, ANSWER)
    if not got:
        say(f"FAIL: {key} pressed in the power menu: no '{ASKED[key].pattern}' within {ANSWER} s")
        return False
    say(f"{key} pressed in the power menu: {got[-1].strip()}")
    return True


def ended(want):
    """The kernel's want ('Restarting system', 'Power down') and QEMU's end."""
    t0 = time.monotonic()
    got = wait(DOWN, 1, SHUTDOWN)
    if not got:
        say(f"FAIL: the kernel neither restarted nor powered down within {SHUTDOWN} s")
        return False
    say(f"after {time.monotonic() - t0:.0f} s: {got[-1].strip()}")
    if want not in got[-1]:
        say(f"FAIL: not '{want}'")
        return False
    if not gone(ANSWER):
        say(f"FAIL: QEMU still running {ANSWER} s after it")
        return False
    say("QEMU ended there")
    return True


def drive(m):
    if plan == "charger":
        if not up("the charger's screen", "the Shell"):
            return False
        time.sleep(5)
        return True
    if plan == "system-off":
        return up("the Shell", "the charger's screen") and choose(m, "1") and ended("Power down")
    if not wait(READY, 1, BOOT):
        say(f"FAIL: no PHONE-GUI-READY within {BOOT} s of the first boot")
        return False
    say("the first boot's Shell is up")
    if not choose(m, "2"):
        return False
    if plan == "off":
        return ended("Restarting system")
    t0 = time.monotonic()
    got = wait(DOWN, 1, SHUTDOWN)
    if not got:
        say(f"FAIL: the kernel neither restarted nor powered down within {SHUTDOWN} s")
        return False
    say(f"after {time.monotonic() - t0:.0f} s: {got[-1].strip()}")
    if "Power down" in got[-1]:
        say("FAIL: the machine powered off")
        return False
    if not wait(READY, len(found(READY)) + 1, BOOT):
        say(f"FAIL: no PHONE-GUI-READY within {BOOT} s of the restart")
        return False
    say(f"the next boot's Shell is up {time.monotonic() - t0:.0f} s after the restart began")
    time.sleep(5)
    return True


if plan not in ("back", "off", "system-off", "charger"):
    sys.exit(f"PHONE-REBOOT-DRIVE: no plan {plan}")
m = Monitor(mon_path)
ok = drive(m)
if alive():
    m.cmd("quit")
sys.exit(0 if ok else 1)
