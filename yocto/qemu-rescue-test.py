#!/usr/bin/env python3
"""Test qemu-rescue.py without QEMU: a QMP server stands in for the
emulator and a phone behind it draws rescue mode's screens into the console
file as phone-rescue logs them, moving with the keys it is sent. The test
checks that the keys are held until the main screen comes, that a choice
moves to its item before enter, that a step waits for the screen after the
last key, that the outer display's dump is checked against the picture
phone-rescue logged, and that a missing item or line fails the run."""
import json
import os
import socket
import subprocess
import sys
import tempfile
import threading
import unittest
import zlib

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
        # The outer display: (its dump, how many dumps are blank before it,
        # the checksum phone-rescue logs), None without one; the dumps of it;
        # no_outer: QEMU has no device of that id.
        self.outer, self.outer_dumps, self.no_outer = None, 0, False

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
                    if self.outer:
                        self.write("[   1.0] phone-rescue: outer display /dev/dri/card1 (virtio_gpu, Virtual-1, 144x168): "
                                   f"Kario rescue mode / Open the lid; picture crc32 {self.outer[2]}")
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


def ppm(pic):
    """A picture (rows of booleans, True black) as QEMU dumps it: dark
    and light grays, not quite black and white."""
    return b"P6\n%d %d\n255\n" % (len(pic[0]), len(pic)) + bytes(
        v for row in pic for p in row for v in ((0x10, 0x20, 0x08) if p else (0xf0, 0xe0, 0xff)))


def pbm(pic):
    """The picture as phone-rescue hashes it: a binary PBM, 1 black."""
    return b"P4\n%d %d\n" % (len(pic[0]), len(pic)) + b"".join(
        bytes(sum(0x80 >> i for i in range(8) if x + i < len(row) and row[x + i]) for x in range(0, len(row), 8))
        for row in pic)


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
                device = msg["arguments"].get("device")
                if phone.no_dump or (device is not None and (device != "outer" or not phone.outer or phone.no_outer)):
                    desc = f"Device '{device}' not found" if device else "no surface"
                    f.write(json.dumps({"error": {"class": "GenericError", "desc": desc}}).encode() + b"\n")
                    f.flush()
                    continue
                with open(msg["arguments"]["filename"], "wb") as out:
                    if device:
                        phone.outer_dumps += 1
                        out.write(phone.outer[0] if phone.outer_dumps > phone.outer[1] else ppm([[False] * 144] * 168))
                    else:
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

    # The flip's outer display: its dump's dots are the picture phone-rescue
    # logged, dumped again until the picture reaches it. Another picture,
    # a QEMU without the device or no picture logged fails.
    def test_the_outer_display(self):
        pic = [[(x * y + x) % 7 == 0 for x in range(144)] for y in range(168)]
        black = sum(p for row in pic for p in row)
        digest = f"{zlib.crc32(pbm(pic)):08x}"
        d = tempfile.mkdtemp()
        phone = Phone(None)
        phone.outer = (ppm(pic), 2, digest)
        r, _ = self.run_steps("hold", f"outer:{d}/outer.ppm", "choose:poweroff", "quit", phone=phone)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn(f"outer:{d}/outer.ppm: 144x168, {black} black dots, crc32 {digest}\n", r.stdout)
        self.assertEqual((phone.outer_dumps, phone.dumps), (3, []))
        with open(f"{d}/outer.ppm", "rb") as f:
            self.assertEqual(f.read(), ppm(pic))

        other = [row[1:] + row[:1] for row in pic]
        phone = Phone(None)
        phone.outer = (ppm(other), 0, digest)
        r, _ = self.run_steps("hold", f"outer:{d}/outer.ppm", "quit", phone=phone)
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        self.assertIn(f"outer:{d}/outer.ppm: FAIL (the outer display (144x168 dots, crc32 "
                      f"{zlib.crc32(pbm(other)):08x}) is not phone-rescue's picture, crc32 {digest})", r.stdout)
        self.assertEqual(phone.outer_dumps, 5)

        # QEMU without the device (a qemuboot.conf before its id=outer).
        phone = Phone(None)
        phone.outer, phone.no_outer = (ppm(pic), 0, digest), True
        r, _ = self.run_steps("hold", f"outer:{d}/x.ppm", "quit", phone=phone)
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        self.assertIn(f"outer:{d}/x.ppm: FAIL (the outer display (Device 'outer' not found) is not phone-rescue's picture",
                      r.stdout)

        # No picture logged, and QEMU gone.
        console = os.path.join(d, "console.log")
        open(console, "w").close()
        phone = Phone(console, hold_needed=1)
        phone.on, phone.screen = True, "main"
        phone.draw()
        serve(os.path.join(d, "qmp.sock"), phone)
        r = subprocess.run([sys.executable, os.path.join(HERE, "qemu-rescue.py"), console, os.path.join(d, "qmp.sock"),
                            "999999999", f"outer:{d}/y.ppm"], capture_output=True, text=True, timeout=60)
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        self.assertIn(f"outer:{d}/y.ppm: FAIL (phone-rescue drew nothing on the outer display)", r.stdout)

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
