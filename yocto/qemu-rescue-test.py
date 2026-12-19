#!/usr/bin/env python3
"""Test qemu-rescue.py without QEMU: a QMP server stands in for the
emulator and a phone behind it draws rescue mode's screens into the console
file as phone-rescue logs them, moving with the keys it is sent. The test
checks that the keys are held until the main screen comes, that a choice
moves to its item before enter, that a step waits for the screen after the
last key, and that a missing item or line fails the run."""
import json
import os
import socket
import subprocess
import sys
import tempfile
import threading
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SCREENS = {
    "main": ["wipe", "install", "logs", "save", "reboot", "poweroff"],
    "wipe": ["cancel", "wipe"],
    "message saved": ["ok"],
}
NEXT = {("main", "save"): "message saved", ("main", "wipe"): "wipe", ("wipe", "cancel"): "main",
        ("message saved", "ok"): "main"}


class Phone:
    """Draws screens into the console file; keys come as QMP events."""

    def __init__(self, console, hold_needed=3, refuse=False):
        self.console, self.held, self.keys = console, set(), []
        self.screen, self.sel, self.hold_needed, self.on = None, 0, hold_needed, False
        self.refuse = refuse
        # The screens each dump showed; no_dump: QEMU refuses them.
        self.dumps, self.no_dump = [], False

    def write(self, line):
        with open(self.console, "ab") as f:
            f.write(line.encode() + b"\n")

    def draw(self):
        items = SCREENS[self.screen]
        self.write(f"[   1.0] phone-rescue: screen {self.screen}, selected {items[self.sel]} ({' '.join(items)}): Title")

    def key(self, name, down):
        if down:
            self.keys.append(name)
            self.held.add(name)
        else:
            self.held.discard(name)
        if not self.on:
            # The keys must be held across several of the driver's polls.
            if {"volumedown", "power"} <= self.held:
                self.hold_needed -= 1
                if self.hold_needed <= 0:
                    self.on, self.screen = True, "main"
                    self.draw()
            return
        if not down or name in ("volumedown", "power"):
            return
        items = SCREENS[self.screen]
        if name == "down" and self.sel < len(items) - 1:
            self.sel += 1
            self.draw()
        elif name == "up" and self.sel > 0:
            self.sel -= 1
            self.draw()
        elif name == "ret":
            chosen = items[self.sel]
            if chosen == "save":
                self.write("[   2.0] phone-initramfs: rescue mode: the boot logs saved in kario-rescue-1 on sda")
                self.write("[   2.0] phone-rescue: screen busy saving: Saving")
            self.screen, self.sel = NEXT.get((self.screen, chosen), "main"), 0
            self.draw()


def serve(path, phone):
    srv = socket.socket(socket.AF_UNIX)
    srv.bind(path)
    srv.listen(1)

    def run():
        conn, _ = srv.accept()
        f = conn.makefile("rwb")
        f.write(b'{"QMP": {"version": {}}}\n')
        f.flush()
        for line in f:
            msg = json.loads(line)
            if msg["execute"] == "input-send-event":
                # As QEMU: a device must be a display's console, which no
                # keyboard is.
                device = msg["arguments"].get("device")
                if device is not None or phone.refuse:
                    desc = f"Device {device or 'kbd'} (head 0) is not bound to a QemuConsole"
                    f.write(json.dumps({"error": {"class": "GenericError", "desc": desc}}).encode() + b"\n")
                    f.flush()
                    continue
                for e in msg["arguments"]["events"]:
                    phone.key(e["data"]["key"]["data"], e["data"]["down"])
            if msg["execute"] == "screendump":
                if phone.no_dump:
                    f.write(b'{"error": {"class": "GenericError", "desc": "no surface"}}\n')
                    f.flush()
                    continue
                with open(msg["arguments"]["filename"], "wb") as out:
                    out.write(b"P6\n1 1\n255\n\0\0\0")
                phone.dumps.append(phone.screen)
            f.write(b'{"event": "X"}\n{"return": {}}\n')
            f.flush()
            if msg["execute"] == "quit":
                break
        conn.close()
        srv.close()

    t = threading.Thread(target=run, daemon=True)
    t.start()
    return t


class Driver(unittest.TestCase):
    def run_steps(self, *steps, phone=None):
        d = tempfile.mkdtemp()
        console = os.path.join(d, "console.log")
        open(console, "w").close()
        phone = phone or Phone(console)
        phone.console = console
        serve(os.path.join(d, "qmp.sock"), phone)
        r = subprocess.run([sys.executable, os.path.join(HERE, "qemu-rescue.py"), console, os.path.join(d, "qmp.sock"),
                            str(os.getpid()), *steps], capture_output=True, text=True, timeout=120)
        return r, phone

    def test_hold_save_and_back(self):
        r, phone = self.run_steps("hold", "choose:save", "expect:the boot logs saved in kario-rescue-", "choose:ok",
                                  "choose:wipe", "choose:cancel", "choose:poweroff", "quit")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        moves = [k for k in phone.keys if k not in ("volumedown", "power")]
        self.assertEqual(moves, ["down"] * 3 + ["ret", "ret", "ret", "ret"] + ["down"] * 5 + ["ret"])

    def test_keys_qemu_refuses_fail_at_once(self):
        d = tempfile.mkdtemp()
        console = os.path.join(d, "console.log")
        open(console, "w").close()
        phone = Phone(console, hold_needed=1)
        phone.on, phone.screen = True, "main"
        phone.draw()
        phone.refuse = True
        serve(os.path.join(d, "qmp.sock"), phone)
        r = subprocess.run([sys.executable, os.path.join(HERE, "qemu-rescue.py"), console, os.path.join(d, "qmp.sock"),
                            str(os.getpid()), "choose:poweroff"], capture_output=True, text=True, timeout=30)
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        self.assertIn("choose:poweroff: FAIL (QEMU refused the keys: Device kbd (head 0) is not bound to a QemuConsole)",
                      r.stdout)

    def test_screen_dumps(self):
        shot = os.path.join(tempfile.mkdtemp(), "main.ppm")
        r, phone = self.run_steps("hold", f"shot:{shot}", "choose:wipe", "quit")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertTrue(os.path.isfile(shot))
        self.assertEqual(phone.dumps, ["main"])
        d = tempfile.mkdtemp()
        console = os.path.join(d, "console.log")
        open(console, "w").close()
        phone = Phone(console)
        phone.no_dump = True
        r, _ = self.run_steps("hold", f"shot:{d}/x.ppm", "quit", phone=phone)
        self.assertEqual(r.returncode, 1)
        self.assertIn(f"shot:{d}/x.ppm: FAIL (no screen dump: no surface)", r.stdout)

    def test_a_missing_item_fails(self):
        r, _ = self.run_steps("hold", "choose:format", "quit")
        self.assertEqual(r.returncode, 1)
        self.assertIn("choose:format: FAIL (screen main has no format)", r.stdout)

    def test_no_main_screen_fails(self):
        # A phone that never shows rescue mode: the driver gives up once
        # QEMU (here no process) is gone.
        d = tempfile.mkdtemp()
        console = os.path.join(d, "console.log")
        open(console, "w").close()
        serve(os.path.join(d, "qmp.sock"), Phone(console, hold_needed=10 ** 9))
        r = subprocess.run([sys.executable, os.path.join(HERE, "qemu-rescue.py"), console, os.path.join(d, "qmp.sock"),
                            "999999999", "hold"], capture_output=True, text=True, timeout=60)
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        self.assertIn("hold: FAIL (no main screen)", r.stdout)


if __name__ == "__main__":
    unittest.main()
