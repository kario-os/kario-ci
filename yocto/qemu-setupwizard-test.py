#!/usr/bin/env python3
"""Test yocto/qemu-setupwizard.py's walk of the setup wizard's language
step on a made-up guest: the Shell's lines as the console relays them, its
screen as the screen below the status bar, keys and taps on its soft keys
as shell/setup.go takes them (OK on the row in focus, Down moving it,
Back to the step before, the middle soft key OK, the right one Skip; a
language other than the one in force restarts the renderer in it). A
working wizard passes every step. Report 019-power §1.2's stall, a
wizard that takes no key at its language step, fails the first one and
the walk stops there; so do a screen that stays on the language step
while the log goes on, a language changed without the renderer back, a
Back that goes elsewhere, a wizard never begun and a touchscreen never
found. The made-up guest's clock is the walk's own (no real waits).

    qemu-setupwizard-test.py
"""
import importlib.util
import os
import sys
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
spec = importlib.util.spec_from_file_location("qemu_setupwizard", os.path.join(HERE, "qemu-setupwizard.py"))
sw = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sw)

LANGUAGES = ["auto", "zh-Hans", "zh-Hant", "en", "es"]
ORDER = ["language", "time", "wifi", "sim", "account", "privacy", "keys"]


class Guest:
    """The wizard at its language step; its faults: stuck (no key or tap
    taken there), still (the screen never changes), norestart (a new
    language without the renderer back), backto (Back goes there), off
    (never begun), notouch (no touchscreen)."""

    def __init__(self, **faults):
        self.f = faults
        self.lines = ["[    0.000000] Booting Linux on physical CPU 0x0000000000"]
        self.step, self.focus, self.lang, self.restarts, self.taps = 0, 0, "zh-Hans", 0, []
        if not faults.get("off"):
            self.lines += ["phone-shell: language zh-Hans", "phone-shell: setup: begun"]
        self.lines.append("PHONE-GUI-READY qemu-t9 phone-paint 0.1.0")
        if not faults.get("notouch"):
            self.lines.append("PHONE-GUI-INPUT touchscreen added QEMU Virtio MultiTouch")

    def said(self):
        return list(self.lines)

    def go(self, i):
        self.step = i
        self.lines.append(f'phone-shell: setup: step "{ORDER[i]}"')

    def ok(self):
        if self.step != 0 or self.f.get("stuck"):
            return
        lang = "zh-Hans" if self.focus == 0 else LANGUAGES[self.focus]
        if lang != self.lang:
            self.lang = lang
            self.lines.append(f"phone-shell: language {lang}")
            if not self.f.get("norestart"):
                self.restarts += 1
                self.lines.append("PHONE-GUI-RESTARTED")
        self.go(1)

    def key(self, name):
        if name == "ret":
            self.ok()
        elif name == "down" and self.step == 0 and not self.f.get("stuck"):
            self.focus = min(self.focus + 1, len(LANGUAGES) - 1)
        elif name == "esc" and self.step > 0:
            self.go(ORDER.index(self.f["backto"]) if "backto" in self.f else self.step - 1)

    def tap(self, x, y):
        self.taps.append((x, y))
        if (x, y) == sw.SOFT_OK:
            self.ok()
        elif (x, y) == sw.SOFT_RIGHT and self.step == 0 and not self.f.get("stuck"):
            self.go(1)

    def shot(self, name):
        page = bytes(range(200))
        if self.f.get("still"):
            return b"\x10\x20\x30" * 64 + page
        return bytes([self.step, LANGUAGES.index(self.lang), self.restarts]) * 64 + page


def walk(guest):
    said = []
    ok = sw.walk(guest.said, guest.key, guest.tap, guest.shot, lambda s: None,
                 lambda step, good, detail: said.append((step, good, detail)))
    return ok, said


class Walk(unittest.TestCase):
    def test_a_working_wizard_passes_every_step(self):
        g = Guest()
        ok, said = walk(g)
        self.assertTrue(ok, said)
        self.assertEqual([(s, good) for s, good, _ in said],
                         [("begun", True), ("ok", True), ("other-language", True), ("tap-ok", True), ("tap-skip", True)])
        self.assertIn("language en, the renderer started again", said[2][2])
        self.assertEqual(g.lang, "en")
        self.assertEqual(g.taps, [sw.SOFT_OK, sw.SOFT_RIGHT])
        self.assertEqual(g.step, 1)

    def test_a_wizard_stuck_at_its_language_step_fails_and_stops(self):
        ok, said = walk(Guest(stuck=True))
        self.assertFalse(ok)
        self.assertEqual([(s, good) for s, good, _ in said], [("begun", True), ("ok", False)])
        self.assertEqual(said[1][2], "still at the language step: nothing in the log")

    def test_a_screen_left_on_the_language_step_fails(self):
        ok, said = walk(Guest(still=True))
        self.assertFalse(ok)
        self.assertEqual(said[1][:2], ("ok", False))
        self.assertIn("the log went to the step 'time', but the screen stayed on the language step", said[1][2])

    def test_a_language_changed_without_the_renderer_back_fails(self):
        ok, said = walk(Guest(norestart=True))
        self.assertFalse(ok)
        self.assertEqual([(s, good) for s, good, _ in said], [("begun", True), ("ok", True), ("other-language", False)])
        self.assertIn("the renderer NOT started again", said[2][2])

    def test_a_back_that_goes_elsewhere_fails(self):
        ok, said = walk(Guest(backto="wifi"))
        self.assertFalse(ok)
        self.assertEqual(said[-1], ("03-back", False, "Back went to 'wifi'"))

    def test_a_wizard_never_begun_fails(self):
        ok, said = walk(Guest(off=True))
        self.assertFalse(ok)
        self.assertEqual(said, [("begun", False, "no setup: begun on the console")])

    def test_no_touchscreen_fails_the_taps(self):
        g = Guest(notouch=True)
        ok, said = walk(g)
        self.assertFalse(ok)
        self.assertEqual(said[-1], ("tap-ok", False, "the renderer did not find the touchscreen"))
        self.assertEqual(g.taps, [])


class Reading(unittest.TestCase):
    def test_steps_are_read_from_the_relayed_lines(self):
        lines = ['phone-shell: setup: step "language"', "x", 'Dec 25 setup: step "time" ', 'setup: step "Wifi"']
        self.assertEqual(sw.steps(lines), ["language", "time"])

    def test_a_blank_screen(self):
        self.assertTrue(sw.blank(b"\0\0\0" * 100))
        self.assertTrue(sw.blank(b""))
        self.assertFalse(sw.blank(bytes(range(256)) * 3))


if __name__ == "__main__":
    unittest.main()
