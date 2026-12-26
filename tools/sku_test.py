"""Tests for tools/sku.py: the SKUs expand, and the tables the generator
keeps agree with the code that reads what it writes."""
import configparser
import contextlib
import datetime
import glob
import hashlib
import importlib.util
import io
import json
import os
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
import textwrap
import time
import tomllib
import unittest
import xml.etree.ElementTree as ET
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import sku  # noqa: E402

# How systemd merges a unit and its drop-ins (yocto-check.py's unit_network).
_spec = importlib.util.spec_from_file_location("yocto_check", os.path.join(sku.FW, "scripts", "yocto-check.py"))
yc = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(yc)

# This tree's SKUs only, but where SKUPathTest sets them.
os.environ.pop(sku.SKU_PATH, None)

# kario-bsp's scripts/abl_check.py --built as the package's tests need it
# (productcheck_test.py's): the key built into LinuxLoader.efi or not.
FAKE_ABL_CHECK = """import os, sys
a = sys.argv[1:]
built, key = a[a.index("--built") + 1], a[a.index("--key") + 1]
efi = open(os.path.join(built, "LinuxLoader.efi"), "rb").read()
elf = open(os.path.join(built, "abl.elf"), "rb").read()
if open(key, "rb").read() not in efi:
    sys.exit("abl-check: LinuxLoader.efi: the AVB public key is not built in")
print(f"abl-check: OK: LinuxLoader.efi {len(efi)} bytes, abl.elf {len(elf)} bytes; built only, not run")
"""


def setUpModule():
    # The 6T's machine and kernel are kario-bsp's (meta-kario-sdm845):
    # without its layers the tests of its machine file would test nothing.
    if not sku.bsp_layers():
        raise RuntimeError(f"{sku.BSP_LAYERS} is not set: make sku-check fetches kario-bsp at the commit "
                           "yocto/kas/phone-fajita.yml pins and gives its layers")


def read(*path):
    with open(os.path.join(*path)) as f:
        return f.read()


def generated(ident, kas=None, mounts=""):
    """What gen writes for a SKU into a work directory: phone-sku's files
    by name, sku.conf (kas, mounts: gen's)."""
    saved = sku.OUT, sku.STALE
    with tempfile.TemporaryDirectory() as d:
        sku.OUT, sku.STALE = os.path.join(d, "out"), (os.path.join(d, "files"), os.path.join(d, "sku.yml"))
        try:
            with contextlib.redirect_stdout(io.StringIO()):
                sku.gen(ident, os.path.join(d, "work"), "HEAD", kas, mounts)
        finally:
            sku.OUT, sku.STALE = saved
        files = os.path.join(d, "work", sku.WORK_FILES)
        return {n: read(files, n) for n in os.listdir(files)}, read(d, "work", sku.WORK_CONF)


def capabilities(text, key):
    """A capability setting of a unit (its drop-ins appended), merged as
    systemd's config_parse_capability_set merges the assignments: an empty
    one resets to none, a list replaces the setting's default and adds to
    what an earlier one holds. None: never set (AmbientCapabilities none,
    CapabilityBoundingSet every capability)."""
    got = None
    for v in re.findall(rf"^{key}=(.*)$", text, re.M):
        assert not v.startswith("~"), v
        names = set(v.split())
        got = names if not names or got is None else got | names
    return got


# Mainline's QCM6490 phone, on the sc7280.dtsi and PMICs the carriers'
# trees include: where the kernel tree at hand lacks those (kario-bsp's
# kernel patch adds them), the reference boards' checks against the
# kernel's code run on it.
FP5_DTB = "qcm6490-fairphone-fp5.dtb"


def kernel_tree_board(name, src):
    """Board name with its own tree where the kernel tree src has it
    (make sku-check's and kario-bsp's kario-qcm6490 kernel source have the
    carriers'), else with FP5_DTB; None where src has neither."""
    board = sku.load("boards", name)
    for dtb in (board["dtb"], FP5_DTB):
        if src and sku.dt_files(src, dtb, missing_ok=True) is not None:
            return dict(board, dtb=dtb)
    return None


class RecipeFatal(Exception):
    """bb.fatal in sku_recipe's Python."""


def sku_recipe():
    """phone-sku's recipe, and run(name, **vars): its Python function name
    ("" the anonymous one) run here with a stand-in for bitbake's d that
    holds vars."""
    recipe = read(sku.LAYER, "recipes-phone", "phone-sku", "phone-sku_0.1.bb")
    body = {name: textwrap.dedent(m) for name, m in re.findall(r"^python (\w*) ?\(\) \{\n(.*?)^\}", recipe, re.M | re.S)}

    class D:
        def __init__(self, **v):
            self.v = v

        def getVar(self, name):
            return self.v.get(name, "")

        def appendVar(self, *a):
            pass

        def appendVarFlag(self, *a):
            pass

    def fatal(msg):
        raise RecipeFatal(msg)

    bb = type("bb", (), {"fatal": staticmethod(fatal)})

    def run(name, **v):
        exec(body[name], {"d": D(**v), "bb": bb, "os": os})

    return recipe, run


class SKUTest(unittest.TestCase):
    def test_every_sku_expands(self):
        for s in sku.names("skus"):
            r = sku.resolve(s)
            j = sku.sku_json(r)
            self.assertEqual(j["id"], s)
            self.assertIn(j["device"], sku.DEVICES)
            if sku.is_phone(r["board"]):
                continue
            self.assertIn(f'PHONE_SKU = "{s}"', sku.conf(r))
            if not r["board"].get("virtual"):
                o = sku.overlay(r)
                self.assertIn('compatible = "ti,tca8418"', o)
                self.assertIn(r["display"]["compatible"][0], o)

    # The generator's form factors are the shell's (shell/device.go).
    def test_devices_match_the_shell(self):
        src = read(sku.FW, "shell", "device.go")
        found = {m[0]: (int(m[1]), int(m[2]), m[3]) for m in re.findall(
            r'ID: "([a-z0-9-]+)".*?Keypad: "([a-z0-9]+)",\s*Width: (\d+), Height: (\d+)', src, re.S)
            for m in [(m[0], m[2], m[3], m[1])]}
        self.assertEqual(found, sku.DEVICES)

    # Every key a keypad may report is one phone-paint turns into a key.
    def test_paint_maps_every_key(self):
        kms = read(sku.FW, "paint", "src", "kms.rs")
        mapped = set(re.findall(r"KeyCode::(KEY_\w+)", kms))
        with open(os.path.join(sku.SKUS, "keys.toml"), "rb") as f:
            table = sku.tomllib.load(f)["keys"]
        for name, (code, _) in table.items():
            self.assertIn(code, mapped, f"{name}: phone-paint does not map {code}")

    # A PC keyboard's code for a key ([pc]) is one phone-paint reads on its
    # US layout as that key's character, with shift where [pc] says so.
    def test_paint_reads_pc_keys(self):
        kms = read(sku.FW, "paint", "src", "kms.rs")
        layout = {m[0]: (m[1], m[2]) for m in re.findall(r"\(KeyCode::(KEY_\w+), '(.)', '(.)'\)", kms)}
        with open(os.path.join(sku.SKUS, "keys.toml"), "rb") as f:
            pc = sku.tomllib.load(f)["pc"]
        chars = {"star": "*", "pound": "#", **{str(d): str(d) for d in range(10)}}
        self.assertEqual(set(pc), set(chars))
        for name, v in pc.items():
            plain, shifted = layout[v[0]]
            self.assertEqual(shifted if v[2:] == ["shift"] else plain, chars[name], name)
        self.assertEqual(sku.pc_keys()["pound"], (4, True))
        self.assertEqual(sku.pc_keys()["star"], (55, False))

    # The codes' numbers are the kernel's.
    def test_codes_are_the_kernels(self):
        header = "/usr/include/linux/input-event-codes.h"
        if not os.path.exists(header):
            self.skipTest("no kernel headers")
        defs = {}
        for name, value in re.findall(r"#define\s+(KEY_\w+)\s+(0x[0-9a-fA-F]+|\d+)", read(header)):
            defs[name] = int(value, 0)
        with open(os.path.join(sku.SKUS, "keys.toml"), "rb") as f:
            pc = sku.tomllib.load(f)["pc"]
        for name, (code, number, *_) in [*sku.keys().items(), *pc.items()]:
            if code in defs:
                self.assertEqual(defs[code], number, f"{name}: {code}")

    def test_keymap_cells(self):
        pad = sku.load("keypads", "t9-v1")
        cells = sku.keymap(pad)
        self.assertEqual(cells[0], "0x0000003b")  # 0,0 soft-left: KEY_F1 (59)
        self.assertIn("0x0403020b", cells)        # 4,3 pound: KEY_NUMERIC_POUND (0x20b)

    # The wiring's labels exist in the boards' trees (where a kernel tree is
    # at hand), and a wrong one is caught before the build. The reference
    # boards' trees are their carriers' where the kernel tree has them
    # (kernel_tree_board).
    def test_wiring_labels(self):
        src = sku.kernel_src()
        if not src:
            self.skipTest("no kernel tree")
        for b in ("sm6115-fxtec-pro1x", "sm4250-oneplus-billie2"):
            board = sku.load("boards", b)
            self.assertFalse(sku.wiring_labels(board["wiring"]) - sku.dt_labels(src, board["dtb"]), b)
        billie = sku.load("boards", "sm4250-oneplus-billie2")
        self.assertNotIn("pm6125_l9a", sku.dt_labels(src, billie["dtb"]))
        for b in ("qcm6490-ref", "qcm6490-flip"):
            board = kernel_tree_board(b, src)
            if board is None:
                self.skipTest(f"no SC7280 tree in the kernel tree {src}")
            labels = sku.dt_labels(src, board["dtb"])
            self.assertFalse(sku.wiring_labels(board["wiring"]) - labels, b)
            self.assertNotIn("mdss_dsi_out", labels)

    def test_mismatches_are_refused(self):
        r = sku.resolve("kario-t9-sd662-2g")
        bad = dict(r["keypad"], matrix={k: v for k, v in r["keypad"]["matrix"].items() if v != "pound"})
        with self.assertRaisesRegex(sku.Bad, "lacks pound"):
            sku.check_matrix("x", bad)

    def test_fn_layer(self):
        r = sku.resolve("kario-qwerty-sd662-4g")
        self.assertEqual(sku.sku_json(r)["fn"]["w"], "1")
        self.assertEqual(sku.sku_json(r)["fn"]["."], "0")
        for layer, why in (({"ok": "1"}, "not a character key"), ({"w": "12"}, "not one character")):
            with self.assertRaisesRegex(sku.Bad, why):
                sku.check_matrix("x", dict(r["keypad"], fn=layer))

    # A keypad without a Ctrl key says what stands in for it; the Shell and
    # the simulated SKU carry it to the renderer.
    def test_ctrl(self):
        r = sku.resolve("kario-qwerty-sd662-4g")
        self.assertEqual(sku.sku_json(r)["ctrl"], "fn+sym")
        self.assertEqual(sku.sim(r)["shell"]["ctrl"], "fn+sym")
        self.assertNotIn("ctrl", sku.sku_json(sku.resolve("kario-t9-sd460-2g")))
        for ctrl, why in (("sym", "is not"), ("shift+sym", "is not"), ("fn+fn", "is not"), ("fn+ctrl", "no ctrl key"), (1, "is not")):
            with self.assertRaisesRegex(sku.Bad, why):
                sku.check_matrix("x", dict(r["keypad"], ctrl=ctrl))
        with self.assertRaisesRegex(sku.Bad, "has a ctrl key"):
            sku.check_matrix("x", dict(r["keypad"], matrix=dict(r["keypad"]["matrix"], **{"6,1": "ctrl"})))
        self.assertIn('json:"ctrl,omitempty"', read(sku.FW, "shell", "sku.go"))

    # A keypad with the fingerprint sensor in its OK key says so; sku.json and
    # the simulated SKU carry it to keystored and the Shell.
    def test_fingerprint_in_the_ok_key(self):
        r = sku.resolve("kario-t9-sd460-2g")
        self.assertNotIn("fingerprint_at", sku.sku_json(r))
        r["keypad"] = dict(r["keypad"], fingerprint="ok-key")
        sku.check_fingerprint_place("x", r["keypad"])
        self.assertEqual(sku.sku_json(r)["fingerprint_at"], "ok-key")
        self.assertEqual(sku.sim(r)["shell"]["fingerprint_at"], "ok-key")
        with self.assertRaisesRegex(sku.Bad, "is not one of"):
            sku.check_fingerprint_place("x", dict(r["keypad"], fingerprint="back"))
        no_ok = {k: v for k, v in r["keypad"]["matrix"].items() if v != "ok"}
        with self.assertRaisesRegex(sku.Bad, "no ok key"):
            sku.check_fingerprint_place("x", dict(r["keypad"], matrix=no_ok))
        self.assertIn('json:"fingerprint_at,omitempty"', read(sku.FW, "shell", "sku.go"))
        self.assertIn('json:"fingerprint_at"', read(sku.FW, "programs", "keystored", "main.go"))

    # The long form says what "ok-key" means: an area sensor on the OK key's
    # surface that reads a resting finger, no press; it writes what "ok-key"
    # writes, and a sensor read by pressing OK, or of another kind, is refused.
    def test_fingerprint_on_the_ok_key_surface(self):
        r = sku.resolve("kario-t9-sd460-2g")
        self.assertEqual(sku.FINGERPRINT_OK_KEY, {"at": "ok-key", "sensor": "area", "read": "touch"})
        long = {"at": "ok-key", "sensor": "area", "read": "touch"}
        r["keypad"] = dict(r["keypad"], fingerprint=long)
        sku.check_fingerprint_place("x", r["keypad"])
        self.assertEqual(sku.sku_json(r)["fingerprint_at"], "ok-key")
        self.assertEqual(sku.sim(r)["shell"]["fingerprint_at"], "ok-key")
        for bad, why in (
            (dict(long, read="press"), "read 'press' is not touch"),
            (dict(long, sensor="swipe"), "sensor 'swipe' is not area"),
            (dict(long, at="back"), "'back' is not one of ok-key"),
            ({"sensor": "area", "read": "touch"}, "names at, read, sensor, not read, sensor"),
            (dict(long, size="9mm"), "not at, read, sensor, size"),
            ({}, "not nothing"),
        ):
            with self.assertRaisesRegex(sku.Bad, re.escape(why)):
                sku.check_fingerprint_place("x", dict(r["keypad"], fingerprint=bad))
        no_ok = {k: v for k, v in r["keypad"]["matrix"].items() if v != "ok"}
        with self.assertRaisesRegex(sku.Bad, "no ok key"):
            sku.check_fingerprint_place("x", dict(r["keypad"], matrix=no_ok))
        self.assertEqual(sku.fingerprint_at({}), "")
        self.assertEqual(sku.fingerprint_at({"fingerprint": "ok-key"}), "ok-key")

    # kario carries the table it simulates; it is regenerated with the SKUs.
    def test_sims_are_current(self):
        self.assertEqual(read(sku.SIMS), sku.sims_json(), "cmd/kario/skus.json is stale: python3 tools/sku.py sims")
        for s in sku.json.loads(sku.sims_json()):
            self.assertNotIn("id", s["shell"])
            self.assertFalse({"leds", "backlight", "keyboard_backlight", "light_sensor", "sensors", "proximity_near", "modem", "modem_modes", "nfc",
                              "nfc_ese", "fingerprint", "suspend", "gnss", "audio", "rtc"} & set(s["shell"]))

    # The emulator reads NMEA from a pipe in the Shell's run directory; the
    # boards read the modem's GPS (the 6T's through the parts kario-bsp's
    # tests/gnss-stack-test.py checks its image has); a malformed receiver
    # is refused.
    def test_gnss(self):
        self.assertEqual(sku.sku_json(sku.resolve("qemu-t9"))["gnss"], "fifo:gnss.nmea")
        self.assertEqual(sku.sku_json(sku.resolve("kario-t9-sd460-2g"))["gnss"], "modemmanager")
        self.assertEqual(sku.sku_json(sku.resolve("oneplus-fajita-t9"))["gnss"], "modemmanager")
        board = sku.load("boards", "qemuarm64")
        for good in ("sim", "modemmanager", "nmea:/dev/gnss0", "nmea:/dev/ttyHS1@115200", "fifo:gnss.nmea", "fifo:/run/phone/gnss.nmea"):
            sku.check_gnss("x", dict(board, gnss=good))
        for bad in ("gps", "sim:x", "nmea:gnss0", "nmea:/dev/../etc/x", "nmea:/dev/ttyS0@1234", "fifo:a/b", "fifo:..", "fifo:", 1):
            with self.assertRaisesRegex(sku.Bad, "gnss"):
                sku.check_gnss("x", dict(board, gnss=bad))

    # What the Shell reads (shell/sku.go) has the field the generator writes.
    def test_gnss_field_in_the_shell(self):
        self.assertIn('json:"gnss,omitempty"', read(sku.FW, "shell", "sku.go"))

    def test_leds(self):
        j = sku.sku_json(sku.resolve("kario-qwerty-sd662-4g"))
        self.assertEqual(j["leds"]["notify"], {"name": "rgb:status", "color": [0, 255, 0]})
        self.assertNotIn("leds", sku.sku_json(sku.resolve("kario-t9-sd460-2g")))
        board = sku.load("boards", "qemuarm64")
        for leds, why in (({"notify": "a/b"}, "not an LED class name"), ({"notify_color": [1]}, "per channel"),
                          ({"notify": "x", "notify_color": [256]}, "per channel"), ({"blink": 1}, "unknown"),
                          ({"torch": "../flash"}, "torch LED .* not an LED class name")):
            with self.assertRaisesRegex(sku.Bad, why):
                sku.check_leds("x", dict(board, leds=leds))

    # The torch is the camera's flash LED by its LED class name; a board may
    # have it without a notification LED (the 6T).
    def test_torch(self):
        self.assertEqual(sku.sku_json(sku.resolve("qemu-t9"))["leds"]["torch"], {"name": "white:flash"})
        self.assertEqual(sku.sku_json(sku.resolve("qemu-qwerty"))["leds"]["torch"], {"name": "white:flash"})
        j = sku.sku_json(sku.resolve("oneplus-fajita-t9"))
        self.assertEqual(j["leds"], {"torch": {"name": "white:flash"}})
        self.assertNotIn("leds", sku.sku_json(sku.resolve("kario-t9-sd460-2g")))
        self.assertIn('json:"torch,omitzero"', read(sku.FW, "shell", "sku.go"))

    # A board may name its keyboard backlight LED; the Shell reads the field.
    def test_keyboard_backlight(self):
        board = sku.load("boards", "qemuarm64")
        sku.check_leds("x", dict(board, keyboard_backlight="pm8xxx::kbd_backlight"))
        with self.assertRaisesRegex(sku.Bad, "keyboard_backlight"):
            sku.check_leds("x", dict(board, keyboard_backlight="a/b"))
        r = sku.resolve("kario-qwerty-sd662-4g")
        self.assertNotIn("keyboard_backlight", sku.sku_json(r))
        r = dict(r, board=dict(r["board"], keyboard_backlight="white::kbd_backlight"))
        self.assertEqual(sku.sku_json(r)["keyboard_backlight"], "white::kbd_backlight")
        self.assertIn('json:"keyboard_backlight,omitempty"', read(sku.FW, "shell", "sku.go"))

    # phone-nfcd's controller (programs/nfcd openController): the 6T's
    # PN553 through the kernel's NFC subsystem; what nfcd cannot open is
    # refused.
    def test_nfc(self):
        board = sku.load("boards", "qemuarm64")
        for good in ("sim", "nci:/dev/nxpnfc", "netlink", "netlink:nfc0"):
            sku.check_leds("x", dict(board, nfc=good))
        for bad in ("nci:nxpnfc", "netlink:", "netlink:wlan0", "netlink nfc0", "kernel", 1):
            with self.assertRaisesRegex(sku.Bad, "nfc"):
                sku.check_leds("x", dict(board, nfc=bad))
        self.assertEqual(sku.sku_json(sku.resolve("oneplus-fajita-t9"))["nfc"], "netlink")
        self.assertIn('if spec != "netlink" && !strings.HasPrefix(spec, "netlink:")', read(sku.FW, "programs", "nfcd", "main.go"))

    # phone-nfcd's eSE1 over the eSE's own SPI (programs/nfcd/ese.go): the
    # node of NXP's p73 driver, beside the raw NCI controller that powers
    # it; the reference candybars have it, the 6T, the flip and QEMU not.
    def test_nfc_ese(self):
        board = sku.load("boards", "qemuarm64")
        sku.check_leds("x", dict(board, nfc="nci:/dev/nxp-nci", nfc_ese="spi:/dev/p73"))
        for bad in ("/dev/p73", "spi:p73", "spi:/dev/p73 ", "i2c:/dev/p73", 1):
            with self.assertRaisesRegex(sku.Bad, "nfc_ese .* is not spi:/dev/<node>"):
                sku.check_leds("x", dict(board, nfc="nci:/dev/nxp-nci", nfc_ese=bad))
        for nfc in ("sim", "netlink", None):
            b = dict(board, nfc_ese="spi:/dev/p73")
            if nfc is None:
                b.pop("nfc", None)
            else:
                b["nfc"] = nfc
            with self.assertRaisesRegex(sku.Bad, "nfc_ese without a raw NCI controller"):
                sku.check_leds("x", b)
        for ident in ("ref-t9-qcm6490-4g", "ref-qwerty-qcm6490-4g"):
            self.assertEqual(sku.sku_json(sku.resolve(ident))["nfc_ese"], "spi:/dev/p73")
        for ident in ("oneplus-fajita-t9", "ref-flip-qcm6490-4g", "qemu-t9"):
            self.assertNotIn("nfc_ese", sku.sku_json(sku.resolve(ident)))
        self.assertIn('json:"nfc_ese"', read(sku.FW, "programs", "nfcd", "main.go"))

    def fetched(self, conf):
        """What phone-sku's SRC_URI fetches with a SKU's sku.conf."""
        recipe = read(sku.LAYER, "recipes-phone", "phone-sku", "phone-sku_0.1.bb")
        uris = re.search(r'^SRC_URI = "([^"]*)"', recipe, re.M).group(1)
        v = dict(re.findall(r'^(\w+) = "([^"]*)"$', conf, re.M))
        d = type("D", (), {"getVar": lambda self, name: v.get(name, "")})()
        return re.sub(r"\$\{@(.*?)\}", lambda m: eval(m.group(1), {"d": d}), uris).replace("\\", " ").split()

    # Rescue mode on the outer display (§9.11): gen writes outer.conf, the
    # display's DRM driver, its size and the modules of it the machine's
    # kernel builds as modules (the flip's SPI controller and panel; none
    # on the emulator, whose virtio-gpu is built in), and sku.conf has
    # phone-sku fetch and package it and phone-initramfs take it with
    # those modules' packages. The candybars' and the 6T's have neither,
    # so their initramfs stays as it was.
    def test_outer_conf(self):
        files, conf = generated("qemu-flip")
        self.assertEqual(files["outer.conf"].splitlines()[2:], ["drm_driver=virtio_gpu", "size=144x168", "modules="])
        self.assertIn('\nPHONE_SKU_OUTER = "1"\nPHONE_INITRAMFS_OUTER = "phone-sku-outer"\n', conf)
        self.assertIn("file://outer.conf", self.fetched(conf))
        r = sku.resolve("ref-flip-qcm6490-4g")
        self.assertEqual(sku.outer_modules(r), ["spi-geni-qcom", "sharp-memory"])
        self.assertEqual(sku.outer_conf(r).splitlines()[2:],
                         ["drm_driver=sharp_memory_display", "size=144x168", "modules=spi-geni-qcom sharp-memory"])
        self.assertTrue(all(line.startswith("# ") for line in sku.outer_conf(r).splitlines()[:2]))
        self.assertIn('\nPHONE_INITRAMFS_OUTER = "phone-sku-outer kernel-module-spi-geni-qcom kernel-module-sharp-memory"\n',
                      sku.conf(r))
        for ident in sku.names("skus", own=True):
            r = sku.resolve(ident)
            if (sku.is_phone(r["board"]) and "machine" not in r["board"]) or "outer" in r:
                continue
            self.assertIsNone(sku.outer_conf(r), ident)
            self.assertNotIn("PHONE_SKU_OUTER", sku.conf(r), ident)
            self.assertNotIn("PHONE_INITRAMFS_OUTER", sku.conf(r), ident)
            self.assertNotIn("file://outer.conf", self.fetched(sku.conf(r)), ident)
        for ident in ("qemu-t9", "oneplus-fajita-t9"):
            files, conf = generated(ident)
            self.assertNotIn("outer.conf", files, ident)
        # By the machine's kernel: the controllers' modules first, then the
        # panel's; one built as a module that no module is known for, or a
        # machine whose settings are not read, refused.
        flip = sku.resolve("ref-flip-qcm6490-4g")
        settings = {"CONFIG_QCOM_GENI_SE": ("m", "a.cfg"), "CONFIG_SPI_QCOM_GENI": ("y", "a.cfg"), "CONFIG_PWM": ("y", "a.cfg"),
                    "CONFIG_LEDS_QCOM_LPG": ("m", "b.cfg"), "CONFIG_TINYDRM_SHARP_MEMORY": ("m", "b.cfg")}
        with mock.patch.object(sku, "machine_settings", return_value=(settings, None)):
            self.assertEqual(sku.outer_modules(flip), ["qcom-geni-se", "leds-qcom-lpg", "sharp-memory"])
        with mock.patch.object(sku, "machine_settings", return_value=({k: ("y", "a.cfg") for k in settings}, None)):
            self.assertEqual(sku.outer_conf(flip).splitlines()[-1], "modules=")
            self.assertIn('\nPHONE_INITRAMFS_OUTER = "phone-sku-outer"\n', sku.conf(flip))
        with mock.patch.object(sku, "machine_settings", return_value=(dict(settings, CONFIG_PWM=("m", "c.cfg")), None)), \
                self.assertRaisesRegex(sku.Bad, re.escape("CONFIG_PWM=m in c.cfg: no module known for it (tools/sku.py OUTER_MODULES)")):
            sku.outer_modules(flip)
        with mock.patch.object(sku, "machine_settings", return_value=None), \
                self.assertRaisesRegex(sku.Bad, "its machine's kernel settings are not read here"):
            sku.outer_modules(flip)
        recipe = read(sku.LAYER, "recipes-phone", "phone-sku", "phone-sku_0.1.bb")
        self.assertIn('if [ "${PHONE_SKU_OUTER}" = 1 ]; then\n'
                      "        install -m 0644 ${S}/outer.conf ${D}${sysconfdir}/phone/outer.conf\n", recipe)
        self.assertIn('FILES:${PN}-outer = "${sysconfdir}/phone/outer.conf"\n', recipe)
        initramfs = read(sku.LAYER, "recipes-core", "images", "phone-initramfs.bb")
        self.assertIn('PACKAGE_INSTALL += "${PHONE_INITRAMFS_OUTER}"\n', initramfs)

    # phone-nfcd parses whatever tag is held to the phone: its unit keeps it
    # in an empty network namespace with AF_UNIX sockets only and no
    # capability, on every board. A board whose controller is the kernel's
    # NFC subsystem (the 6T), which exists only in the initial namespace and
    # asks CAP_NET_ADMIN of the task sending its commands, gets phone-fw's
    # phone-nfcnetlink.socket enabled (phone-sku, by the SKU's kas overlay):
    # its instances, a user of their own, hold that capability alone, in the
    # initial namespace, with no device node, for phone-nfcd's connections
    # alone. gen writes no drop-in for phone-nfcd on any board.
    def test_nfcd_netlink_helper(self):
        fw_files = (sku.LAYER, "recipes-phone", "phone-fw", "files")
        unit = read(*fw_files, "phone-nfcd.service")
        self.assertRegex(unit, r"(?m)^PrivateNetwork=yes$")
        self.assertEqual(yc.unit_network(unit), (True, True, {"AF_UNIX"}))
        caps = ("AmbientCapabilities", "CapabilityBoundingSet")
        self.assertEqual([capabilities(unit, k) for k in caps], [None, set()])
        helper = read(*fw_files, "phone-nfcnetlink@.service")
        self.assertRegex(helper, r"(?m)^User=phone-nfcnetlink$")
        self.assertRegex(helper, r"(?m)^ExecStart=/usr/lib/phone/bin/phone-nfcnetlink$")
        self.assertEqual([capabilities(helper, k) for k in caps], [{"CAP_NET_ADMIN"}] * 2)
        self.assertEqual(yc.unit_network(helper), (False, True, {"AF_NETLINK", "AF_NFC"}))
        self.assertIsNone(yc.open_devices(helper))
        socket = read(*fw_files, "phone-nfcnetlink.socket")
        self.assertIn("ListenSequentialPacket=/run/phone/nfcnetlink.sock\nSocketGroup=phone-nfcd\nSocketMode=0660\n",
                      re.sub(r"(?m)^#.*\n", "", socket))
        self.assertRegex(socket, r"(?m)^Accept=yes$")
        fajita, qemu = sku.load("boards", "oneplus-fajita"), sku.load("boards", "qemuarm64")
        self.assertTrue(sku.nfc_netlink(fajita))
        self.assertTrue(sku.nfc_netlink(dict(qemu, nfc="netlink:nfc1")))
        pro1x, mido = sku.load("boards", "sm6115-fxtec-pro1x"), sku.load("boards", "xiaomi-mido")
        self.assertNotIn("nfc", pro1x)
        self.assertNotIn("nfc", mido)
        # The QCM6490 candybars' controller is a raw NCI node, which phone-nfcd
        # opens itself, with no capability: nothing of this for them.
        ref = sku.load("boards", "qcm6490-ref")
        self.assertEqual(ref["nfc"], "nci:/dev/nxp-nci")
        for board in (qemu, dict(qemu, nfc="nci:/dev/nxpnfc"), pro1x, mido, ref):
            self.assertFalse(sku.nfc_netlink(board), board.get("nfc"))
        recipe = read(sku.LAYER, "recipes-phone", "phone-sku", "phone-sku_0.1.bb")
        for ident in ("oneplus-fajita-t9", "qemu-t9", "kario-t9-sd662-2g", "ref-t9-qcm6490-4g"):
            files, kas = generated(ident)
            self.assertEqual([n for n in files if "nfc" in n], [], ident)
            self.assertEqual([u for u in self.fetched(kas) if "nfc" in u], [], ident)
            self.assertEqual('PHONE_SKU_NFC_NETLINK = "1"' in kas, ident == "oneplus-fajita-t9", ident)
        self.assertNotIn("phone-nfcd.service.d", recipe)
        self.assertIn('if [ "${PHONE_SKU_NFC_NETLINK}" = 1 ]; then\n'
                      "        install -d ${D}${systemd_system_unitdir}/sockets.target.wants\n"
                      "        ln -s ../phone-nfcnetlink.socket ${D}${systemd_system_unitdir}/sockets.target.wants/phone-nfcnetlink.socket\n",
                      recipe)
        self.assertIn("${systemd_system_unitdir}/sockets.target.wants/phone-nfcnetlink.socket",
                      re.search(r'^FILES:\$\{PN\} = "([^"]*)"', recipe, re.M).group(1))
        fw = read(sku.LAYER, "recipes-phone", "phone-fw", "phone-fw_0.1.bb")
        for name in ("phone-nfcnetlink.socket", "phone-nfcnetlink@.service"):
            self.assertIn(f"file://{name} ", fw)
            self.assertIn(f"${{systemd_system_unitdir}}/{name}", " ".join(re.findall(r'^FILES:\$\{PN\} \+= "([^"]*)"', fw, re.M)))
            self.assertNotIn(name, " ".join(re.findall(r'^SYSTEMD_SERVICE:\$\{PN\} \+?= "([^"]*)"', fw, re.M)))
        # The QEMU servicepaths test holds the emulator's systemd to the
        # helper's settings (servicepaths-test.sh): phone-nfcd's unit gets no
        # drop-in there any more.
        guest = read(*fw_files, "servicepaths-test.sh")
        self.assertIn("phone-nfcnetlink@", guest)
        self.assertNotIn("phone-nfcd.service.d", guest)

    # A board whose cellular calls only the vendor's audio HAL sets up, with
    # no card to set up (the emulator's: call_route = "hal"), gets
    # phone-audiod's drop-in: the shared unit's command with --hal-call to
    # phone-hal-audio's socket (the link phone-halhost's tmpfiles makes), and
    # the bridge's group, which that socket lets in. phone-sku fetches and
    # installs it by the SKU's sku.conf, and pulls in phone-halhost; the
    # 6T and the reference phones keep their card's UCM.
    def test_audiod_hal_drop_in(self):
        unit = read(sku.LAYER, "recipes-phone", "phone-fw", "files", "phone-audiod.service")
        execs = re.findall(r"^ExecStart=(.*)$", unit, re.M)
        self.assertEqual(len(execs), 1)
        qemu, fajita = sku.load("boards", "qemuarm64"), sku.load("boards", "oneplus-fajita")
        conf = sku.audiod_hal_conf(qemu)
        want = ["[Service]", "ExecStart=", f"ExecStart={execs[0]} --hal-call /run/phone/hal-audio.sock",
                "SupplementaryGroups=phone-hal-audio"]
        self.assertEqual([line for line in conf.splitlines() if not line.startswith("#")], want)
        hal = os.path.join(sku.LAYER, "recipes-phone", "phone-halhost")
        self.assertIn("--system --gid 9818 phone-hal-audio", read(hal, "phone-halhost_0.1.bb"))
        self.assertRegex(read(hal, "files", "phone-hal-audio.service"), r"(?m)^Group=phone-hal-audio$")
        self.assertRegex(read(hal, "files", "phone-halhost-tmpfiles.conf"),
                         r"(?m)^L /run/phone/hal-audio\.sock - - - - hal-audio/hal-audio\.sock$")
        self.assertIn('"hal-call"', read(sku.FW, "programs", "audiod", "ucm.go"))
        flip = sku.load("boards", "qemuarm64-flip")
        self.assertEqual(sku.audiod_hal_conf(flip).replace("qemuarm64-flip", "qemuarm64"), conf)
        for board in (fajita, dict(qemu, call_route="ucm")):
            self.assertIsNone(sku.audiod_hal_conf(board), board["id"])
        sku.check_audio("x", qemu, ("m.conf", ""))
        sku.check_audio("x", dict(qemu, call_route="ucm"), ("m.conf", ""))
        with self.assertRaisesRegex(sku.Bad, "call_route 'modem' is not one of ucm, hal"):
            sku.check_audio("x", dict(qemu, call_route="modem"), ("m.conf", ""))
        with self.assertRaisesRegex(sku.Bad, "call_route hal is for a board with no card to set up"):
            sku.check_audio("x", dict(fajita, call_route="hal"), ("m.conf", ""))
        for ident in ("qemu-t9", "qemu-t9-1g", "qemu-qwerty", "qemu-flip"):
            self.assertTrue(sku.audiod_hal(sku.resolve(ident)["board"]), ident)
        for ident in ("oneplus-fajita-t9", "oneplus-enchilada-t9", "ref-t9-qcm6490-4g", "ref-flip-qcm6490-4g",
                      "ref-qwerty-qcm6490-4g", "kario-t9-sd662-2g"):
            self.assertFalse(sku.audiod_hal(sku.resolve(ident)["board"]), ident)
        for ident in ("qemu-t9", "qemu-flip"):
            files, kas = generated(ident)
            self.assertEqual([line for line in files["audiod-hal.conf"].splitlines() if not line.startswith("#")], want)
            self.assertIn('PHONE_SKU_AUDIOD_HAL = "1"', kas)
            self.assertIn("file://audiod-hal.conf", self.fetched(kas), ident)
        for ident in ("oneplus-fajita-t9", "kario-t9-sd662-2g"):
            files, kas = generated(ident)
            self.assertNotIn("audiod-hal.conf", files, ident)
            self.assertNotIn("file://audiod-hal.conf", self.fetched(kas), ident)
        recipe = read(sku.LAYER, "recipes-phone", "phone-sku", "phone-sku_0.1.bb")
        self.assertIn('if [ "${PHONE_SKU_AUDIOD_HAL}" = 1 ]; then\n'
                      "        install -D -m 0644 ${S}/audiod-hal.conf ${D}${systemd_system_unitdir}/phone-audiod.service.d/hal-call.conf\n", recipe)
        self.assertIn("${systemd_system_unitdir}/phone-audiod.service.d", re.search(r'^FILES:\$\{PN\} = "([^"]*)"', recipe, re.M).group(1))
        self.assertIn("""RDEPENDS:${PN} += "${@'phone-halhost' if d.getVar('PHONE_SKU_AUDIOD_HAL') == '1' else ''}\"""", recipe)

    # A proximity sensor among the board's parts says so (the reference
    # phone's VCNL4040); the 6T's sits behind its DSP, named by no part.
    def test_proximity(self):
        self.assertTrue(sku.sku_json(sku.resolve("ref-t9-qcm6490-4g"))["proximity"])
        self.assertNotIn("proximity", sku.sku_json(sku.resolve("oneplus-fajita-t9")))
        self.assertNotIn("proximity", sku.sku_json(sku.resolve("qemu-t9")))
        self.assertIn('json:"proximity,omitempty"', read(sku.FW, "shell", "sku.go"))

    # An accelerometer among the board's parts is read through IIO (the
    # reference phones' BMA400); the emulator's is simulated; the 6T's
    # sits behind its DSP, named by no part, and a board reading its
    # sensors through a sensor program gets none (the program serves no
    # accelerometer). Only a virtual board simulates one.
    def test_accelerometer(self):
        for ident in ("ref-t9-qcm6490-4g", "ref-flip-qcm6490-4g"):
            self.assertEqual(sku.sku_json(sku.resolve(ident))["accelerometer"], "iio", ident)
        for ident in ("qemu-t9", "qemu-flip"):
            self.assertEqual(sku.sku_json(sku.resolve(ident))["accelerometer"], "sim", ident)
        self.assertNotIn("accelerometer", sku.sku_json(sku.resolve("oneplus-fajita-t9")))
        r = sku.resolve("ref-t9-qcm6490-4g")
        self.assertNotIn("accelerometer", sku.sku_json(dict(r, board=dict(r["board"], sensors="hub"))))
        for bad in ("iio", "yes", True):
            with self.assertRaisesRegex(sku.Bad, "accelerometer .* is not sim or none"):
                sku.check_leds("x", dict(r["board"], accelerometer=bad))
        with self.assertRaisesRegex(sku.Bad, "a simulated accelerometer on a board that is not virtual"):
            sku.check_leds("x", dict(r["board"], accelerometer="sim"))
        self.assertIn('json:"accelerometer,omitempty"', read(sku.FW, "shell", "sku.go"))

    # Where its driver has no near level (in_proximity_nearlevel), the board
    # gives the raw count from which its proximity sensor is near.
    def test_proximity_near(self):
        r = sku.resolve("ref-t9-qcm6490-4g")
        self.assertNotIn("proximity_near", sku.sku_json(r))
        board = dict(r["board"], proximity_near=1200)
        sku.check_leds("x", board)
        self.assertEqual(sku.sku_json(dict(r, board=board))["proximity_near"], 1200)
        for bad in (0, -5, 1.5, True, "1200"):
            with self.assertRaisesRegex(sku.Bad, "proximity_near .* is not a raw count above 0"):
                sku.check_leds("x", dict(r["board"], proximity_near=bad))
        with self.assertRaisesRegex(sku.Bad, "proximity_near without a proximity sensor among its parts"):
            sku.check_leds("x", dict(sku.load("boards", "qemuarm64"), proximity_near=1200))
        self.assertIn('json:"proximity_near,omitempty"', read(sku.FW, "shell", "sku.go"))
        self.assertIn("proximity_near", read(sku.FW, "hal", "sensor", "proximity.go"))

    # The real-time clock: the 6T's is read-only and keeps the time as an
    # offset, QEMU's pl031 is set; both wake with "+N" alarms. A board
    # without [rtc] writes none (the Shell's zero value: settable).
    def test_rtc(self):
        self.assertEqual(sku.sku_json(sku.resolve("oneplus-fajita-t9"))["rtc"], {"read_only": True, "offset": True, "alarm": "relative"})
        self.assertEqual(sku.sku_json(sku.resolve("qemu-t9"))["rtc"], {"read_only": False, "offset": False, "alarm": "relative"})
        self.assertNotIn("rtc", sku.sku_json(sku.resolve("kario-t9-sd460-2g")))
        board = sku.load("boards", "qemuarm64")
        for good in ({}, {"alarm": "absolute"}, {"read_only": True}, {"read_only": True, "offset": True, "alarm": "relative"}):
            sku.check_rtc("x", dict(board, rtc=good))
        for bad, why in (
            ({"offset": True}, "from a read-only RTC only"),
            ({"read_only": True, "alarm": "absolute"}, "its alarm is relative"),
            ({"alarm": "+N"}, "relative or absolute"),
            ({"read_only": "yes"}, "true or false"),
            ({"settable": False}, "unknown 'settable'"),
            ("read_only", "rtc is a table"),
        ):
            with self.subTest(rtc=bad), self.assertRaisesRegex(sku.Bad, why):
                sku.check_rtc("x", dict(board, rtc=bad))
        self.assertIn("rtc.offset", sku.load("boards", "oneplus-fajita")["unverified"])

    # What the Shell reads (shell/sku.go) has every [rtc] field, with the
    # same rules (its LoadSKUFile refuses what check_rtc refuses).
    def test_rtc_in_the_shell(self):
        src = read(sku.FW, "shell", "sku.go")
        self.assertIn('json:"rtc,omitempty"', src)
        for k in sku.RTC:
            self.assertRegex(src, rf'json:"{k}(,omitempty)?"')
        for a in sku.ALARMS:
            self.assertIn(f'"{a}"', src)

    # The USB-C port as a host: the emulator's (its own xHCI) and the
    # QCM6490 boards' (PM7250B's Type-C through pmic_glink) are; the 6T's
    # device tree makes it a device only, so it writes none (the Shell's
    # zero value: a device).
    def test_usb(self):
        self.assertEqual(sku.sku_json(sku.resolve("qemu-t9"))["usb"], {"host": True, "vbus_ma": 500})
        flip = sku.sku_json(sku.resolve("ref-flip-qcm6490-4g"))["usb"]
        self.assertEqual(flip["controller"], "a600000.usb")
        self.assertNotIn("usb", sku.sku_json(sku.resolve("oneplus-fajita-t9")))
        self.assertIn("usb.host", sku.load("boards", "qcm6490-ref")["unverified"])
        board = sku.load("boards", "qemuarm64")
        for good in ({}, {"host": False}, {"host": True}, {"host": True, "vbus_ma": 1500, "controller": "a600000.usb"}):
            sku.check_usb("x", dict(board, usb=dict(good, device="none")))
        for bad, why in (
            ({"vbus_ma": 900}, "without host"),
            ({"controller": "a600000.usb"}, "without host"),
            ({"host": True, "vbus_ma": 5000}, "100 to 3000"),
            ({"host": True, "vbus_ma": True}, "100 to 3000"),
            ({"host": True, "controller": "../x"}, "sysfs path"),
            ({"host": "yes"}, "true or false"),
            ({"otg": True}, "unknown 'otg'"),
            ("host", "usb is a table"),
        ):
            with self.subTest(usb=bad), self.assertRaisesRegex(sku.Bad, why):
                sku.check_usb("x", dict(board, usb=dict(bad, device="none") if isinstance(bad, dict) else bad))

    # The port's device controller and PHY ([usb] device, phy): every board
    # with a machine names them (or device "none"), each from the tables of
    # what its driver needs; a board without a machine may leave them out.
    def test_usb_device_keys(self):
        board = sku.load("boards", "qemuarm64")
        self.assertEqual(board["usb"]["device"], "none")
        self.assertNotIn("device", sku.sku_json(sku.resolve("qemu-t9"))["usb"])
        nomachine = {k: v for k, v in board.items() if k != "machine"}
        for good in ({"device": "qcom,sdm845-dwc3", "phy": "qcom,sdm845-qusb2-phy"},
                     {"device": "qcom,sc7280-dwc3", "phy": "qcom,sc7280-usb-hs-phy"}, {"device": "none"}):
            sku.check_usb("x", dict(board, usb=good))
        sku.check_usb("x", dict(nomachine, usb={}))
        for bad, why in (
            ({}, "names its device controller"),
            ({"host": True}, "names its device controller"),
            ({"device": "qcom,sm8550-dwc3", "phy": "qcom,sdm845-qusb2-phy"}, "no kernel options known for device controller"),
            ({"device": "qcom,sdm845-qusb2-phy", "phy": "qcom,sdm845-qusb2-phy"}, "device controller 'qcom,sdm845-qusb2-phy'"),
            ({"device": "qcom,sdm845-dwc3", "phy": "qcom,sdm845-dwc3"}, "no kernel options known for PHY"),
            ({"device": "qcom,sdm845-dwc3"}, "phy goes with"),
            ({"device": "none", "phy": "qcom,sdm845-qusb2-phy"}, "phy goes with"),
        ):
            with self.subTest(usb=bad), self.assertRaisesRegex(sku.Bad, why):
                sku.check_usb("x", dict(board, usb=bad))
        for b in sku.names("boards"):
            data = sku.load("boards", b)
            if "machine" in data:
                self.assertIn("device", data.get("usb", {}), b)

    # The 6T's device controller and PHY drivers are built into its
    # machine's kernel (the initramfs' debug hold and USB console come up
    # before any module can load): a fragment that drops one, or makes it
    # a module, is refused; the controller's mode is dual-role or gadget-only.
    def test_usb_device_kconfig(self):
        r = sku.resolve("oneplus-fajita-t9")
        self.assertEqual(r["board"]["usb"], {"device": "qcom,sdm845-dwc3", "phy": "qcom,sdm845-qusb2-phy"})
        have = sku.machine_kconfig(r["board"])
        sku.check_usb_kconfig("x", r["board"], have)
        for opt in ("CONFIG_USB_DWC3", "CONFIG_USB_DWC3_QCOM", "CONFIG_USB_DWC3_DUAL_ROLE", "CONFIG_PHY_QCOM_QUSB2"):
            self.assertEqual(have[opt], "y", opt)
        for opt in ("CONFIG_USB_DWC3", "CONFIG_USB_DWC3_QCOM", "CONFIG_PHY_QCOM_QUSB2"):
            for value in ("m", "n", None):
                with self.subTest(opt=opt, value=value), self.assertRaisesRegex(sku.Bad, opt):
                    sku.check_usb_kconfig("x", r["board"], {k: v for k, v in dict(have, **{opt: value}).items() if v})
        gadget = {k: v for k, v in dict(have, CONFIG_USB_DWC3_DUAL_ROLE=None, CONFIG_USB_DWC3_GADGET="y").items() if v}
        sku.check_usb_kconfig("x", r["board"], gadget)
        neither = {k: v for k, v in dict(have, CONFIG_USB_DWC3_DUAL_ROLE="m").items() if v}
        with self.assertRaisesRegex(sku.Bad, "CONFIG_USB_DWC3_DUAL_ROLE or CONFIG_USB_DWC3_GADGET"):
            sku.check_usb_kconfig("x", r["board"], neither)
        # The whole SKU check holds the machine's fragments to it (before: a
        # fragment without the Qualcomm glue passed).
        without = {k: v for k, v in have.items() if k != "CONFIG_USB_DWC3_QCOM"}
        with mock.patch.object(sku, "machine_kconfig", return_value=without), \
                self.assertRaisesRegex(sku.Bad, "does not build CONFIG_USB_DWC3_QCOM in"):
            sku.resolve("oneplus-fajita-t9")
        # No device controller, or no kernel recipe of the machine's in the
        # layers given (QEMU's, the QCM6490 boards'): nothing to hold it to.
        sku.check_usb_kconfig("x", sku.load("boards", "qemuarm64"), {})
        sku.check_usb_kconfig("x", sku.load("boards", "qcm6490-ref"))

    # What the Shell reads (shell/sku.go) has every [usb] field, with the
    # same limit.
    def test_usb_in_the_shell(self):
        src = read(sku.FW, "shell", "sku.go")
        self.assertIn('json:"usb,omitempty"', src)
        for k in sku.USB:
            self.assertRegex(src, rf'json:"{k}(,omitempty)?"')
        self.assertIn(f"usbVBUSMax = {sku.VBUS_MAX}", src)

    # phone-paint's GPU path by default: off unless the board (or the SKU
    # over it) says compose or raster, only on a board with a GPU; a board
    # whose display cannot render names its GPU's render node by driver.
    # The 6T stays off until it is checked on the phone.
    def test_paint_gpu(self):
        for s in sku.names("skus"):
            self.assertNotIn("paint_gpu", sku.sku_json(sku.resolve(s)), f"{s}: on by default before a phone checked it")
        fajita = sku.load("boards", "oneplus-fajita")
        self.assertEqual(fajita["paint_gpu"], "off")
        r = sku.resolve("kario-t9-sd662-2g")
        board = dict(r["board"], paint_gpu="compose", gpu_render="panfrost")
        self.assertEqual(sku.check_gpu("x", r["sku"], board), ("compose", "panfrost"))
        self.assertEqual(sku.check_gpu("x", dict(r["sku"], paint_gpu="raster"), board), ("raster", "panfrost"))
        self.assertEqual(sku.check_gpu("x", dict(r["sku"], paint_gpu="off"), board), ("off", "panfrost"))
        j = sku.sku_json(dict(r, paint_gpu="raster", gpu_render="powervr"))
        self.assertEqual((j["paint_gpu"], j["gpu_render"]), ("raster", "powervr"))
        qemu = sku.load("boards", "qemuarm64")
        # A GPU on the display's device names its kernel driver instead.
        self.assertEqual(fajita["gpu_driver"], "msm")
        self.assertEqual(sku.check_gpu("x", {"paint_gpu": "compose"}, fajita), ("compose", ""))
        alone = {k: v for k, v in board.items() if k != "gpu_render"}
        for sk, b, why in (
            ({}, dict(board, paint_gpu="on"), "paint_gpu 'on' is not one of off, compose, raster"),
            ({"paint_gpu": True}, board, "paint_gpu True is not"),
            ({}, dict(board, gpu_render="../renderD128"), "not a kernel driver's name"),
            ({}, dict(board, gpu_render="Panfrost"), "not a kernel driver's name"),
            ({}, dict(qemu, paint_gpu="compose"), "has no GPU"),
            ({}, dict(qemu, gpu_render="virtio_gpu"), "has no GPU"),
            ({}, dict(qemu, gpu_driver="virtio_gpu"), "has no GPU"),
            ({}, dict(fajita, gpu_driver="Adreno 630"), "gpu_driver 'Adreno 630' is not a kernel driver's name"),
            ({}, dict(board, gpu_driver="panfrost"), "gpu_render is the GPU's driver"),
            ({}, alone, "paint_gpu 'compose' needs the GPU's kernel driver"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_gpu("x", sk, b)
        src = read(sku.FW, "shell", "sku.go")
        self.assertIn('json:"paint_gpu,omitempty"', src)
        self.assertIn('json:"gpu_render,omitempty"', src)
        self.assertNotIn("paint_gpu", json.dumps(sku.json.loads(sku.sims_json())))

    # An image on the GPU by default without changing the board
    # (yocto/kas/paint-gpu.yml): phone-sku's PHONE_PAINT_GPU_DEFAULT sets
    # the image's paint_gpu, only where the SKU's sku.conf says the board
    # has a GPU; unset, the image's sku.json is tools/sku.py's byte for byte.
    # The recipe's own Python runs here, with a stand-in for bitbake's d.
    def test_paint_gpu_default(self):
        recipe, run = sku_recipe()
        self.assertIn('PHONE_PAINT_GPU_DEFAULT ??= ""', recipe)
        self.assertIn("install -m 0644 ${B}/sku.json ${D}${datadir}/phone/sku.json", recipe)
        fajita, qemu = sku.resolve("oneplus-fajita-t9"), sku.resolve("qemu-t9")
        self.assertIn('PHONE_SKU_GPU = "1"\n', sku.conf(fajita))
        self.assertIn('PHONE_SKU_GPU_DRIVER = "msm"\n', sku.conf(fajita))
        self.assertNotIn("PHONE_SKU_GPU", sku.conf(qemu))
        split = dict(fajita, board={k: v for k, v in fajita["board"].items() if k != "gpu_driver"} | {"gpu_render": "panfrost"})
        self.assertIn('PHONE_SKU_GPU_DRIVER = "panfrost"\n', sku.conf(split))
        j = sku.sku_json(fajita)
        with tempfile.TemporaryDirectory() as src, tempfile.TemporaryDirectory() as b:
            def image(paint, given=j):
                text = json.dumps(given, ensure_ascii=False, indent=2) + "\n"
                with open(os.path.join(src, "sku.json"), "w") as f:
                    f.write(text)
                run("", PHONE_PAINT_GPU_DEFAULT=paint, PHONE_SKU_GPU="1", PHONE_SKU=j["id"])
                run("do_compile", PHONE_PAINT_GPU_DEFAULT=paint, S=src, B=b)
                return text, read(b, "sku.json")
            text, out = image("")
            self.assertEqual(out, text, "unset: the SKU's sku.json as it is")
            # do_install enables phone-nfcd.socket where this is not empty.
            self.assertEqual(j["nfc"], "netlink")
            self.assertEqual(read(b, "nfc"), "yes\n", "the 6T's NFC: phone-nfcd.socket listens")
            image("", {k: v for k, v in j.items() if k != "nfc"})
            self.assertEqual(read(b, "nfc"), "", "no NFC: no phone-nfcd.socket, or the Shell would take it for NFC")
            self.assertEqual(json.loads(image("compose")[1]), {**j, "paint_gpu": "compose"})
            self.assertEqual(json.loads(image("raster")[1]), {**j, "paint_gpu": "raster"})
            self.assertEqual(json.loads(image("off", {**j, "paint_gpu": "raster"})[1]), j, "off over a board's raster")
            self.assertEqual(json.loads(image("", {**j, "paint_gpu": "raster"})[1])["paint_gpu"], "raster")
        run("", PHONE_PAINT_GPU_DEFAULT="off")
        for v, why in (
            ({"PHONE_PAINT_GPU_DEFAULT": "1", "PHONE_SKU_GPU": "1"}, "'1' is not off, compose or raster"),
            ({"PHONE_PAINT_GPU_DEFAULT": "compose", "PHONE_SKU": "qemu-t9"}, "SKU qemu-t9 has no GPU"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(RecipeFatal, why):
                run("", **v)
        overlay = read(sku.FW, "yocto", "kas", "paint-gpu.yml")
        self.assertIn('    PHONE_PAINT_GPU_DEFAULT = "compose"\n', overlay)
        self.assertNotIn("PHONE_PAINT_GPU_DEFAULT", read(sku.FW, "yocto", "kas", "phone-fajita.yml"))

    # The renderer on the GPU wherever pages are, once a phone says reading
    # a page's frame handed over costs the CPU more than about 4 ms
    # (42-gpu-rendering.md §4.9.1): phone-sku's PHONE_WEB_PAINT_COMPOSE,
    # off by default, sets paint_gpu = compose in the image of a SKU with
    # web_gpu and paint_gpu off; PHONE_PAINT_GPU_DEFAULT decides over it,
    # and a SKU without web_gpu, or with a board's paint_gpu, is as it was.
    def test_web_paint_compose(self):
        recipe, run = sku_recipe()
        self.assertIn('PHONE_WEB_PAINT_COMPOSE ??= "0"\n', recipe)
        kas = os.path.join(sku.FW, "yocto", "kas")
        for name in sorted(os.listdir(kas)):
            if name.endswith(".yml"):
                self.assertNotIn("PHONE_WEB_PAINT_COMPOSE", read(kas, name), f"{name}: off by default")
        webs = [sku.sku_json(sku.resolve(s)) for s in ("ref-t9-qcm6490-4g", "ref-qwerty-qcm6490-4g", "ref-flip-qcm6490-4g", "oneplus-fajita-t9")]
        for j in webs:
            self.assertTrue(j["web_gpu"], j["id"])
            self.assertNotIn("paint_gpu", j, j["id"])
        plain = sku.sku_json(sku.resolve("qemu-t9"))
        self.assertFalse(plain["web_gpu"])
        with tempfile.TemporaryDirectory() as src, tempfile.TemporaryDirectory() as b:
            def image(j, **v):
                text = json.dumps(j, ensure_ascii=False, indent=2) + "\n"
                with open(os.path.join(src, "sku.json"), "w") as f:
                    f.write(text)
                run("", PHONE_SKU_GPU="1" if j["web_gpu"] else "", PHONE_SKU=j["id"], **v)
                run("do_compile", S=src, B=b, **v)
                return text, read(b, "sku.json")
            for j in webs:
                text, out = image(j, PHONE_WEB_PAINT_COMPOSE="0")
                self.assertEqual(out, text, f"{j['id']}: off, the SKU's sku.json as it is")
                self.assertEqual(json.loads(image(j, PHONE_WEB_PAINT_COMPOSE="1")[1]), {**j, "paint_gpu": "compose"}, j["id"])
            j = webs[0]
            self.assertEqual(json.loads(image(j, PHONE_WEB_PAINT_COMPOSE="1", PHONE_PAINT_GPU_DEFAULT="off")[1]), j, "PHONE_PAINT_GPU_DEFAULT decides")
            self.assertEqual(json.loads(image(j, PHONE_WEB_PAINT_COMPOSE="1", PHONE_PAINT_GPU_DEFAULT="raster")[1]), {**j, "paint_gpu": "raster"})
            self.assertEqual(json.loads(image({**j, "paint_gpu": "raster"}, PHONE_WEB_PAINT_COMPOSE="1")[1])["paint_gpu"], "raster", "the board's own")
            text, out = image(plain, PHONE_WEB_PAINT_COMPOSE="1")
            self.assertEqual(out, text, "no web_gpu: as it is")
        with self.assertRaisesRegex(RecipeFatal, "PHONE_WEB_PAINT_COMPOSE = 'yes' is not 0 or 1"):
            run("", PHONE_WEB_PAINT_COMPOSE="yes")

    # telephonyd's backend by the image over the SKU's
    # (yocto/kas/radio-qemu.yml: the emulator's through the HAL host's radio
    # relay, 24-sku-framework.md §8.9.1): phone-sku's PHONE_MODEM_DEFAULT
    # sets the image's modem, one of tools/sku.py's MODEMS; unset, the
    # image's sku.json is tools/sku.py's byte for byte.
    def test_modem_default(self):
        recipe, run = sku_recipe()
        self.assertIn('PHONE_MODEM_DEFAULT ??= ""', recipe)
        j = sku.sku_json(sku.resolve("qemu-t9"))
        self.assertEqual(j["modem"], "sim")
        with tempfile.TemporaryDirectory() as src, tempfile.TemporaryDirectory() as b:
            text = json.dumps(j, ensure_ascii=False, indent=2) + "\n"
            with open(os.path.join(src, "sku.json"), "w") as f:
                f.write(text)
            run("do_compile", S=src, B=b)
            self.assertEqual(read(b, "sku.json"), text, "unset: the SKU's sku.json as it is")
            run("do_compile", PHONE_MODEM_DEFAULT="android-radio", S=src, B=b)
            self.assertEqual(json.loads(read(b, "sku.json")), {**j, "modem": "android-radio"})
            run("do_compile", PHONE_MODEM_DEFAULT="android-radio", PHONE_PAINT_GPU_DEFAULT="raster", S=src, B=b)
            self.assertEqual(json.loads(read(b, "sku.json")), {**j, "modem": "android-radio", "paint_gpu": "raster"})
        for modem in ("",) + sku.MODEMS:
            run("", PHONE_MODEM_DEFAULT=modem, PHONE_SKU=j["id"])
        with self.assertRaisesRegex(RecipeFatal, "PHONE_MODEM_DEFAULT = 'ril' is not sim, modemmanager or android-radio"):
            run("", PHONE_MODEM_DEFAULT="ril")
        self.assertEqual(sku.MODEMS, ("sim", "modemmanager", "android-radio"), "the recipe's list and its message")
        kas = os.path.join(sku.FW, "yocto", "kas")
        self.assertIn('    PHONE_MODEM_DEFAULT = "android-radio"\n', read(kas, "radio-qemu.yml"))
        for name in sorted(os.listdir(kas)):
            if name.endswith(".yml") and name != "radio-qemu.yml":
                self.assertNotIn("PHONE_MODEM_DEFAULT", read(kas, name), name)

    # The emulator's camera through the HAL host (yocto/kas/camerahal-qemu.yml):
    # phone-sku's PHONE_CAMERA_BACKEND sets the image's camera, which
    # phone-mediad and the camera's helper read (camerad.BoardBackend);
    # libcamera's is absent, as tools/sku.py writes it.
    def test_camera_backend(self):
        recipe = read(sku.LAYER, "recipes-phone", "phone-sku", "phone-sku_0.1.bb")
        self.assertIn('PHONE_CAMERA_BACKEND ??= ""', recipe)
        body = {name: textwrap.dedent(m) for name, m in re.findall(r"^python (\w*) ?\(\) \{\n(.*?)^\}", recipe, re.M | re.S)}

        class Fatal(Exception):
            pass

        def fatal(msg):
            raise Fatal(msg)

        bb = type("bb", (), {"fatal": staticmethod(fatal)})

        def run(name, **v):
            d = type("D", (), {"getVar": lambda self, k: v.get(k, ""), "appendVar": lambda self, *a: None,
                               "appendVarFlag": lambda self, *a: None})()
            exec(body[name], {"d": d, "bb": bb, "os": os})

        j = sku.sku_json(sku.resolve("qemu-t9"))
        self.assertNotIn("camera", j)
        with tempfile.TemporaryDirectory() as src, tempfile.TemporaryDirectory() as b:
            def image(camera, given=j, paint=""):
                text = json.dumps(given, ensure_ascii=False, indent=2) + "\n"
                with open(os.path.join(src, "sku.json"), "w") as f:
                    f.write(text)
                run("", PHONE_CAMERA_BACKEND=camera, PHONE_PAINT_GPU_DEFAULT=paint, PHONE_SKU_GPU="1")
                run("do_compile", PHONE_CAMERA_BACKEND=camera, PHONE_PAINT_GPU_DEFAULT=paint, S=src, B=b)
                return text, read(b, "sku.json")
            text, out = image("")
            self.assertEqual(out, text, "unset: the SKU's sku.json as it is")
            self.assertEqual(json.loads(image("hal")[1]), {**j, "camera": "hal"})
            self.assertEqual(json.loads(image("libcamera", {**j, "camera": "hal"})[1]), j, "libcamera over a board's hal")
            self.assertEqual(json.loads(image("", {**j, "camera": "hal"})[1])["camera"], "hal")
            self.assertEqual(json.loads(image("hal", paint="compose")[1]), {**j, "camera": "hal", "paint_gpu": "compose"})
        with self.assertRaisesRegex(Fatal, "'v4l2' is not libcamera or hal"):
            run("", PHONE_CAMERA_BACKEND="v4l2")
        overlay = read(sku.FW, "yocto", "kas", "camerahal-qemu.yml")
        self.assertIn('    PHONE_CAMERA_BACKEND = "hal"\n', overlay)
        self.assertIn('    PACKAGECONFIG:append:pn-phone-camerad = " hal"\n', overlay)
        self.assertEqual(sku.CAMERA_BACKENDS, ("libcamera", "hal"))

    # The web view per SKU (47-6t-checklist-part1.md §14.29): the 6T's image had
    # none, so its browser opened nothing. make yocto-build takes
    # yocto/kas/webview.yml for it (sku.py kasextra, the Makefile's
    # SKUEXTRA, which reads the SKU's file alone and says what resolving it
    # says), not sku.conf, which is no kas file, and its pages are
    # composed on the GPU (14-tui-route-and-app-framework.md §5), as the
    # QCM6490 phones' by their board's gpu; QEMU's default image stays
    # without. The 4 GB QCM6490 reference phones carry it too (the owner,
    # 2026-12-19: the browser on the products, on the GPU), with the
    # browser. The factory's test SKUs say the same. webview.yml is the
    # engine alone, at a pinned commit, and the QEMU web image takes it;
    # https does not hang on recommendations.
    def test_web(self):
        fajita, qemu = sku.resolve("oneplus-fajita-t9"), sku.resolve("qemu-t9")
        webview = ["yocto/kas/webview.yml"]
        self.assertEqual(sku.kas_extra(fajita["sku"]), webview)
        self.assertIs(sku.sku_json(fajita)["web_gpu"], True)
        self.assertEqual(sku.kas_extra(qemu["sku"]), [])
        self.assertIs(sku.sku_json(qemu)["web_gpu"], False)
        for ident in ("ref-t9-qcm6490-4g", "ref-qwerty-qcm6490-4g", "ref-flip-qcm6490-4g"):
            r = sku.resolve(ident)
            self.assertEqual(sku.kas_extra(r["sku"]), webview, ident)
            self.assertEqual((r["sku"].get("web"), r["sku"].get("web_gpu"), sku.sku_json(r)["memory_mb"]), (True, True, 4096), ident)
        for ident in sku.names("skus", own=True):
            r = sku.resolve(ident)
            if sku.is_phone(r["board"]) and "machine" not in r["board"]:
                continue
            self.assertEqual(sku.kas_extra(sku.load("skus", ident)), webview if r["web"] else [], ident)
            self.assertNotRegex(sku.conf(r), r"(?m)^(header|includes|local_conf_header|machine):|webview", ident)
        for ident, want in (("oneplus-fajita-t9", "yocto/kas/webview.yml\n"), ("qemu-t9", "\n")):
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                sku.main(["kasextra", ident])
            self.assertEqual(out.getvalue(), want, ident)
        enchilada = sku.resolve("oneplus-enchilada-t9")
        self.assertNotIn("web_gpu", enchilada["sku"])
        self.assertIs(sku.sku_json(enchilada)["web_gpu"], True, "the board's gpu by default")
        for f in sorted(os.listdir(os.path.join(sku.FW, "factory", "testdata"))):
            ident = f.removesuffix(".json")
            with self.subTest(testdata=ident):
                have = json.loads(read(sku.FW, "factory", "testdata", f))["web_gpu"]
                self.assertIs(have, sku.sku_json(sku.resolve(ident))["web_gpu"])
        for sk, b, why in (
            ({"web": "yes"}, fajita["board"], "web is true or false, not 'yes'"),
            ({"web_gpu": 1}, fajita["board"], "web_gpu is true or false, not 1"),
            ({"web_gpu": True}, qemu["board"], "has no GPU .*: web_gpu must be false"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_web("x", sk, b)
        # web_min_mb: the least MemTotal pages open with, the Shell's default when not written.
        self.assertNotIn("web_min_mb", sku.sku_json(qemu))
        self.assertEqual(sku.sku_json(dict(qemu, web_min=0))["web_min_mb"], 0)
        self.assertEqual((sku.check_web_min("x", {"web_min_mb": 900}), sku.check_web_min("x", {})), (900, None))
        for v in (-1, "700", True, 1.5):
            with self.subTest(web_min_mb=v), self.assertRaisesRegex(sku.Bad, "web_min_mb is a number of MB"):
                sku.check_web_min("x", {"web_min_mb": v})
        self.assertIn('json:"web_min_mb,omitempty"', read(sku.FW, "shell", "sku.go"))
        webview = read(sku.FW, "yocto", "kas", "webview.yml")
        self.assertRegex(webview, r"\n  meta-webkit:\n(    .*\n)*    commit: [0-9a-f]{40}\n")
        self.assertIn('    PHONE_IMAGE_PACKAGES:append = " phone-webview"\n', webview)
        self.assertNotRegex(webview, r"\b(cog|python3|QB_MEM|IMAGE_ROOTFS_EXTRA_SPACE)\b")
        self.assertIn("  includes:\n    - yocto/kas/webview.yml\n", read(sku.FW, "yocto", "kas", "web.yml"))
        recipe = read(sku.LAYER, "recipes-phone", "phone-webview", "phone-webview_0.1.bb")
        rdepends = " ".join(re.findall(r'^RDEPENDS:\$\{PN\} \+= "([^"]*)"', recipe, re.M)).split()
        for p in ("glib-networking", "ca-certificates"):
            self.assertIn(p, rdepends)

    # A display with a touchscreen: the Shell is told (sku.json's touch) and
    # QEMU's gets the virtio multitouch device, another device on a virtual
    # display is refused; the 6T's driver is built into its machine's
    # kernel, and a fragment that drops it or makes it a module is refused.
    def test_touch(self):
        self.assertTrue(sku.sku_json(sku.resolve("qemu-t9"))["touch"])
        self.assertIn('-device virtio-multitouch-pci"', sku.conf(sku.resolve("qemu-t9")))
        self.assertNotIn("touch", sku.sku_json(sku.resolve("qemu-qwerty")))
        self.assertNotIn("multitouch", sku.conf(sku.resolve("qemu-qwerty")))
        self.assertNotIn("touch", sku.sku_json(sku.resolve("kario-t9-sd460-2g")))
        self.assertTrue(sku.sku_json(sku.resolve("oneplus-fajita-t9"))["touch"])
        r = sku.resolve("qemu-t9")
        with self.assertRaisesRegex(sku.Bad, "not QEMU's"):
            sku.check_touch("x", r["board"], dict(r["display"], touchscreen="usb-tablet"))
        r = sku.resolve("oneplus-fajita-t9")
        have = sku.machine_kconfig(r["board"])
        for opt in sku.TOUCHSCREENS["syna,rmi4-i2c"]:
            self.assertEqual(have[opt], "y", opt)
            for value in ("m", "n", None):
                with self.subTest(opt=opt, value=value), self.assertRaisesRegex(sku.Bad, opt):
                    sku.check_touch("x", r["board"], r["display"], {k: v for k, v in dict(have, **{opt: value}).items() if v})
        with self.assertRaisesRegex(sku.Bad, "no kernel options known"):
            sku.check_touch("x", r["board"], dict(r["display"], touchscreen="goodix,gt9271"), have)
        # No machine of this layer (Nura's kernel, in the chroot): nothing to hold it to.
        sku.check_touch("x", sku.load("boards", "oneplus-enchilada"), {"touchscreen": "goodix,gt9271"})
        self.assertIn('json:"touch,omitempty"', read(sku.FW, "shell", "sku.go"))

    # A board may name its light sensor (an IIO device's name).
    def test_light_sensor(self):
        board = sku.load("boards", "qemuarm64")
        sku.check_leds("x", dict(board, light_sensor="stk3310"))
        with self.assertRaisesRegex(sku.Bad, "light_sensor"):
            sku.check_leds("x", dict(board, light_sensor="../x"))
        r = sku.resolve("kario-qwerty-sd662-4g")
        r = dict(r, board=dict(r["board"], light_sensor="stk3310"))
        self.assertEqual(sku.sku_json(r)["light_sensor"], "stk3310")
        self.assertIn('json:"light_sensor,omitempty"', read(sku.FW, "shell", "sku.go"))

    # A board whose sensors a program outside Kario serves (hal/sensor's
    # hub backend) says so; IIO, the default, is not written.
    def test_sensors(self):
        board = sku.load("boards", "qemuarm64")
        for b in ("iio", "hub"):
            sku.check_leds("x", dict(board, sensors=b))
        with self.assertRaisesRegex(sku.Bad, "sensors 'ssc' is not one of iio, hub"):
            sku.check_leds("x", dict(board, sensors="ssc"))
        r = sku.resolve("kario-qwerty-sd662-4g")
        self.assertNotIn("sensors", sku.sku_json(r))
        self.assertNotIn("sensors", sku.sku_json(dict(r, board=dict(r["board"], sensors="iio"))))
        j = sku.sku_json(dict(r, board=dict(r["board"], sensors="hub", light_sensor="stk3310")))
        self.assertEqual((j["sensors"], j["light_sensor"]), ("hub", "stk3310"))
        self.assertIn('json:"sensors,omitempty"', read(sku.FW, "shell", "sku.go"))
        go = read(sku.FW, "hal", "sensor", "hub.go")
        for b in sku.SENSOR_BACKENDS:
            self.assertIn(f'= "{b}"', go)
        # The emulator reads its light and proximity sensors through
        # phone-hal-sensors and the fake sensors HAL (the HAL host's), its
        # accelerometer still simulated; the phones through IIO.
        for ident in ("qemu-t9", "qemu-t9-1g", "qemu-qwerty", "qemu-flip"):
            j = sku.sku_json(sku.resolve(ident))
            self.assertEqual((j["sensors"], j["accelerometer"]), ("hub", "sim"), ident)
        for ident in ("oneplus-fajita-t9", "oneplus-enchilada-t9", "ref-t9-qcm6490-4g", "ref-flip-qcm6490-4g",
                      "ref-qwerty-qcm6490-4g"):
            self.assertNotIn("sensors", sku.sku_json(sku.resolve(ident)), ident)

    # The board picks phone-camerad's backend; mediad reads it from sku.json
    # and camerad knows each.
    def test_camera_backend(self):
        board = sku.load("boards", "qemuarm64")
        for b in ("libcamera", "hal"):
            sku.check_leds("x", dict(board, camera=b))
        with self.assertRaisesRegex(sku.Bad, "camera 'v4l2' is not one of libcamera, hal"):
            sku.check_leds("x", dict(board, camera="v4l2"))
        r = sku.resolve("oneplus-fajita-t9")
        self.assertNotIn("camera", sku.sku_json(r))
        self.assertNotIn("camera", sku.sku_json(dict(r, board=dict(r["board"], camera="libcamera"))))
        self.assertEqual(sku.sku_json(dict(r, board=dict(r["board"], camera="hal")))["camera"], "hal")
        go = read(sku.FW, "camerad", "camerad.go")
        self.assertIn('json:"camera"', go)
        for b in sku.CAMERA_BACKENDS:
            self.assertIn(f'= "{b}"', go)


    # The line's hardware test (40-testing.md §10): the generator's check ids
    # are factory/plan.go's, and sku.json's factory section is what the
    # test reads (factory/sku.go).
    def test_factory(self):
        plan = re.findall(r'^\t\{"([a-z.-]+)", (?:Auto|Interactive),', read(sku.FW, "factory", "plan.go"), re.M)
        self.assertEqual(tuple(plan), sku.FACTORY_CHECKS)
        q = sku.sku_json(sku.resolve("qemu-t9"))["factory"]
        self.assertEqual(q["keypad"], {"chip": "usb"})
        self.assertEqual(q["optional"], ["bluetooth"])
        self.assertIn("ok", q["keys"])
        f = sku.sku_json(sku.resolve("oneplus-fajita-t9"))["factory"]
        self.assertEqual(f["keys"], ["power", "vol-down", "vol-up"])
        self.assertNotIn("keypad", f)
        self.assertEqual((f["optional"], f["storage_gb"]), (["camera.*"], 100))
        self.assertIn("haptics", f["parts"])
        for testdata in ("qemu-t9", "oneplus-fajita-t9"):
            with self.subTest(testdata=testdata):
                have = json.loads(read(sku.FW, "factory", "testdata", testdata + ".json"))["factory"]
                self.assertEqual(have, sku.sku_json(sku.resolve(testdata))["factory"])
        sku.check_factory("x", {"factory": {"optional": ["camera.*", "sim"], "storage_gb": 64}})
        for bad, why in (({"factory": {"panel": 1}}, "unknown"), ({"factory": {"optional": ["radio"]}}, "optional"),
                         ({"factory": {"optional": ["nothing.*"]}}, "optional"), ({"factory": {"storage_gb": 0}}, "storage_gb"),
                         ({"factory": {"storage_gb": True}}, "storage_gb"), ({"factory": []}, "table")):
            with self.subTest(bad=bad), self.assertRaisesRegex(sku.Bad, why):
                sku.check_factory("x", bad)
        self.assertIn('json:"factory"', read(sku.FW, "factory", "sku.go"))

    # The battery and its targets (28-battery.md §13.1): the reference
    # phones' least cells, the 6T's rated one without a target; sku.json
    # carries them as hal/powerlog's Battery reads them (the Shell's SKU
    # passes them to its standby report), and the budget counts on the
    # numbers the check does.
    def test_battery(self):
        for s, want in (("ref-t9-qcm6490-4g", {"capacity_mah": 2500, "use_target_days": 7}),
                        ("ref-qwerty-qcm6490-4g", {"capacity_mah": 2500, "use_target_days": 7}),
                        ("ref-flip-qcm6490-4g", {"capacity_mah": 1800, "standby_target_days": 7, "use_target_days": 3}),
                        ("oneplus-fajita-t9", {"capacity_mah": 3700}), ("qemu-t9", None)):
            with self.subTest(sku=s):
                self.assertEqual(sku.sku_json(sku.resolve(s)).get("battery"), want)
        sku.check_battery("x", {"battery": {"capacity_mah": 1800, "standby_target_days": 7, "use_target_days": 3}})
        sku.check_battery("x", {})
        for bad, why in (({"battery": []}, "table"), ({"battery": {"capacity_mah": 2500, "volts": 3.85}}, "unknown"),
                         ({"battery": {"use_target_days": 7}}, "capacity_mah"),
                         ({"battery": {"capacity_mah": 2500.0}}, "capacity_mah"), ({"battery": {"capacity_mah": 50}}, "capacity_mah"),
                         ({"battery": {"capacity_mah": True}}, "capacity_mah"),
                         ({"battery": {"capacity_mah": 2500, "use_target_days": 0}}, "use_target_days"),
                         ({"battery": {"capacity_mah": 2500, "standby_target_days": "7"}}, "standby_target_days"),
                         ({"battery": {"capacity_mah": 2500, "standby_target_days": 3, "use_target_days": 7}}, "fewer"),
                         ({"battery": {"capacity_mah": 1200, "use_target_days": 7}}, "cannot last")):
            with self.subTest(bad=bad), self.assertRaisesRegex(sku.Bad, why):
                sku.check_battery("x", bad)
        src = read(sku.FW, "hal", "powerlog", "budget.go")
        for tag in ('json:"capacity_mah"', 'json:"standby_target_days,omitempty"', 'json:"use_target_days,omitempty"'):
            self.assertIn(tag, src)
        self.assertEqual(re.search(r"UsableShare = ([0-9.]+)", src).group(1), str(sku.BATTERY_USABLE))
        self.assertEqual(re.search(r"LightUseMAh = ([0-9]+)", src).group(1), str(sku.LIGHT_USE_MAH))
        self.assertIn('json:"battery,omitempty"', read(sku.FW, "shell", "sku.go"))


class PhoneTest(unittest.TestCase):
    """Whole phones (class = "phone"): the board brings its panel and
    buttons, the SKU only the form factor."""

    def resolve(self, ident="oneplus-fajita-t9", sku_over=None, board_over=None, display_over=None):
        """resolve with the SKU's, its board's or its panel's fields replaced
        (None drops one)."""
        real = sku.load

        def patched(kind, name):
            data = real(kind, name)
            for over, k in ((sku_over, "skus"), (board_over, "boards")):
                if over is not None and kind == k:
                    data = {**data, **over}
            if display_over is not None and kind == "boards":
                data = {**data, "display": {**data["display"], **display_over}}
            return {k: v for k, v in data.items() if v is not None}

        sku.load = patched
        try:
            return sku.resolve(ident)
        finally:
            sku.load = real

    def test_the_panel_as_drawn(self):
        j = sku.sku_json(sku.resolve("oneplus-fajita-t9"))
        self.assertEqual((j["device"], j["width"], j["height"], j["scale"]), ("bar-t9", 1080, 2340 - 160, 4.5))
        # The rows drawn of the 68 x 148 mm panel: the Shell's web pages are
        # laid out by them.
        self.assertEqual((j["width_mm"], j["height_mm"]), (68, round(148 * 2180 / 2340, 2)))
        self.assertEqual((j["keypad"], j["display"], j["modem"]), ("hid", "s6e3fc2x01", "modemmanager"))
        self.assertTrue(j["suspend"] and j["power_key"])
        self.assertNotIn("fn", j)
        j = sku.sku_json(sku.resolve("xiaomi-mido-t9"))
        self.assertEqual((j["width"], j["height"], j["leds"]["notify"]["name"]), (1080, 1920, "green:indicator"))
        self.assertEqual((j["width_mm"], j["height_mm"]), (68, 122))
        # 1080 / 4.5: the 9-key bar phone's own logical width.
        self.assertEqual(j["width"] / j["scale"], sku.DEVICES["bar-t9"][0] / 2)

    # The 6T has a Yocto machine (39-oneplus-6t.md): the kernel's own device
    # tree, no keypad overlay, and the build's images flashed as they are.
    def test_a_machine(self):
        r = sku.resolve("oneplus-fajita-t9")
        k = sku.conf(r)
        self.assertIn('MACHINE = "oneplus-fajita"\n', k)
        self.assertIn('PHONE_SKU = "oneplus-fajita-t9"', k)
        self.assertNotIn("PHONE_SKU_DTB", k)
        path, conf = sku.machine_conf(r["board"])
        self.assertEqual(os.path.basename(os.path.dirname(os.path.dirname(os.path.dirname(path)))), "meta-kario-sdm845")
        self.assertIn(f'KERNEL_DEVICETREE = "qcom/{r["board"]["dtb"]}"', conf)
        self.assertTrue(os.path.exists(os.path.join(sku.FW, r["board"]["flash"])))
        with self.assertRaisesRegex(sku.Bad, "no firmware package.*yocto/fajita-flash.sh"):
            sku.package("oneplus-fajita-t9", "/nonexistent")

    # Nothing to build yet: the image runs in a chroot on Nura, a generic one.
    def test_no_machine(self):
        r = sku.resolve("oneplus-enchilada-t9")
        for f in (sku.conf, lambda r: sku.gen("oneplus-enchilada-t9", "/nonexistent")):
            with self.assertRaisesRegex(sku.Bad, "whole phone without a Yocto machine"):
                f(r)
        self.assertIn("KARIO_MACHINE=''\n", sku.phone_env(r))

    # The image records what it is built from, for a phone test's kit.txt:
    # the tree's commit and changes, or the commit SRC=git builds.
    def test_the_image_names_its_source(self):
        head = subprocess.run(["git", "rev-parse", "HEAD"], cwd=sku.FW, capture_output=True, text=True).stdout.strip()
        self.assertRegex(sku.source_note(), rf"^{head}, (no changes|with changes:\n  )")
        self.assertEqual(sku.source_note("HEAD"), f"{head}, no changes\n")
        files, _ = generated("oneplus-fajita-t9")
        self.assertEqual(sorted(files), ["boardprobe.json", "firmware.conf", "image-date.txt", "partitions.conf", "profile.json",
                                         "sku.json", "source.txt", "watchdog.conf"])
        self.assertEqual(json.loads(files["boardprobe.json"]), sku.boardprobe_json(sku.resolve("oneplus-fajita-t9")))
        self.assertEqual(files["source.txt"], f"{head}, no changes\n")
        when = subprocess.run(["git", "log", "-1", "--format=%cI", "HEAD"], cwd=sku.FW, capture_output=True, text=True).stdout.strip()
        self.assertEqual(datetime.datetime.fromisoformat(files["image-date.txt"].strip()), datetime.datetime.fromisoformat(when))
        recipe = read(sku.LAYER, "recipes-phone", "phone-sku", "phone-sku_0.1.bb")
        for f in ("source.txt", "image-date.txt"):
            self.assertIn(f"file://{f}", recipe)
            self.assertIn(f"${{datadir}}/phone/{f}", recipe)

    # The image's date, before which no clock is set: a commit's is the same
    # for every build of it; a tree with changes, or none, is dated when
    # its files are made.
    def test_the_image_date(self):
        head = subprocess.run(["git", "rev-parse", "HEAD"], cwd=sku.FW, capture_output=True, text=True).stdout.strip()
        ct = int(subprocess.run(["git", "log", "-1", "--format=%ct", "HEAD"], cwd=sku.FW, capture_output=True, text=True).stdout)
        stamp = time.strftime("%Y-%m-%dT%H:%M:%SZ\n", time.gmtime(ct))
        self.assertEqual(sku.image_date(f"{head}, no changes\n", now=0), stamp)
        self.assertEqual(sku.image_date(f"{head}, with changes:\n   M x\n", now=1_796_000_000), "2026-11-30T00:53:20Z\n")
        self.assertEqual(sku.image_date("not a git tree (/x)\n", now=1_796_000_000), "2026-11-30T00:53:20Z\n")

    def test_files_for_the_chroot(self):
        with tempfile.TemporaryDirectory() as d:
            self.assertEqual(sku.files("oneplus-fajita-t9", d), ["phone.env", "profile.json", "sku.json"])
            r = sku.resolve("oneplus-fajita-t9")
            self.assertEqual(json.loads(read(d, "sku.json")), sku.sku_json(r))
            env = read(d, "phone.env")
            self.assertIn("KARIO_COMPATIBLE=oneplus,fajita\n", env)
            self.assertIn("KARIO_BUTTONS='pm8941_pwrkey|Volume keys'\n", env)
            # The board's own image first; the generic machines' run too.
            self.assertIn("KARIO_MACHINE=oneplus-fajita\n", env)
            self.assertIn("KARIO_GENERIC_MACHINES='kario-qcom qemuarm64'\n", env)
            out = subprocess.run(["sh", "-c", f". {d}/phone.env && echo \"$KARIO_BUTTONS\""], capture_output=True, text=True)
            self.assertEqual(out.stdout, "pm8941_pwrkey|Volume keys\n")
        with tempfile.TemporaryDirectory() as d:
            self.assertEqual(sku.files("qemu-t9", d), ["profile.json", "sku.json"])

    # A SKU's own [profile] goes over its product's, table by table, as the
    # Shell merges its layers: the 6T has BeaconDB for its network location
    # and keeps the product's name; the product's other phones have none.
    def test_sku_profile(self):
        self.assertEqual(sku.merged({"a": {"b": 1, "c": {"d": 2}}, "e": 1}, {"a": {"c": {"d": 3}}, "e": {"f": 4}}),
                         {"a": {"b": 1, "c": {"d": 3}}, "e": {"f": 4}})
        r = sku.resolve("oneplus-fajita-t9")
        p = json.loads(sku.profile_json(r))
        self.assertEqual(p["product"], r["product"]["profile"]["product"])
        self.assertEqual(p["location"]["network"], {"provider": "http", "url": "https://api.beacondb.net/v1/geolocate", "max_per_hour": 30})
        self.assertEqual(json.loads(sku.profile_json(sku.resolve("oneplus-enchilada-t9"))), r["product"]["profile"])
        with tempfile.TemporaryDirectory() as d:
            sku.files("oneplus-fajita-t9", d)
            self.assertEqual(json.loads(read(d, "profile.json")), p)

    # The 6T's sound card: the board file's [audio] goes into sku.json (the
    # Shell's own audiod plays to its pcm) and, for the chroot kit's setup,
    # into phone.env; boards without one have neither.
    def test_audio(self):
        r = sku.resolve("oneplus-fajita-t9")
        a = sku.sku_json(r)["audio"]
        self.assertEqual(a, {k: v for k, v in r["board"]["audio"].items() if k in sku.AUDIO or k in ("call_controls", "call_mute")})
        self.assertEqual(list(a), [k for k in sku.AUDIO if k in a] + ["call_controls", "call_mute"])
        self.assertEqual((a["pcm"], a["card"], a["verb"], a["device"]), ("plughw:0,2", "hw:0", "HiFi", "Speaker"))
        self.assertNotIn("audio", sku.sku_json(sku.resolve("qemu-t9")))
        self.assertNotIn("audio", sku.sku_json(sku.resolve("xiaomi-mido-t9")))
        with tempfile.TemporaryDirectory() as d:
            sku.files("oneplus-fajita-t9", d)
            out = subprocess.run(["sh", "-c", f'. {d}/phone.env && echo "$KARIO_AUDIO_PCM|$KARIO_AUDIO_CARD|$KARIO_AUDIO_VERB|$KARIO_AUDIO_DEVICE"'],
                                 capture_output=True, text=True)
            j = json.loads(read(d, "sku.json"))["audio"]
            self.assertEqual(out.stdout, f"{j['pcm']}|{j['card']}|{j['verb']}|{j['device']}\n")
        with tempfile.TemporaryDirectory() as d:
            sku.files("xiaomi-mido-t9", d)
            self.assertIn("KARIO_AUDIO_VERB=''\n", read(d, "phone.env"))

    # What a test on the phone turns down before its media cases play (the
    # board's quiet_controls and quiet_level): the kit's alone, in
    # phone.env; not sku.json's, not the machine's.
    def test_quiet(self):
        r = sku.resolve("oneplus-fajita-t9")
        self.assertNotIn("quiet_controls", sku.sku_json(r)["audio"])
        with tempfile.TemporaryDirectory() as d:
            sku.files("oneplus-fajita-t9", d)
            out = subprocess.run(["sh", "-c", f'. {d}/phone.env && echo "$KARIO_AUDIO_QUIET|$KARIO_AUDIO_QUIET_LEVEL"'],
                                 capture_output=True, text=True)
            self.assertEqual(out.stdout, "RX0 Digital|RX1 Digital|RX2 Digital|RX3 Digital|RX4 Digital|15%\n")
        with tempfile.TemporaryDirectory() as d:
            sku.files("xiaomi-mido-t9", d)
            self.assertIn("KARIO_AUDIO_QUIET=''\n", read(d, "phone.env"))
        a = sku.load("boards", "oneplus-fajita")["audio"]
        board = sku.load("boards", "xiaomi-mido")
        for audio, why in (
            ({**a, "quiet_controls": "RX0 Digital"}, "quiet_controls are the card's mixer controls"),
            ({**a, "quiet_controls": ["RX0 'Digital'"]}, "quiet_controls are the card's mixer controls"),
            ({**a, "quiet_controls": []}, "quiet_controls are the card's mixer controls"),
            ({**a, "quiet_level": "15"}, "quiet_level = '15' is not a level"),
            ({**a, "quiet_level": "150%"}, "quiet_level = '150%' is not a level"),
            ({k: v for k, v in a.items() if k != "quiet_level"}, "quiet_controls needs quiet_level"),
            ({k: v for k, v in a.items() if k != "quiet_controls"}, "quiet_level needs quiet_controls"),
            ({"pcm": "plughw:0,0", "quiet_controls": ["Master"], "quiet_level": "10%"}, "quiet_controls needs card"),
        ):
            with self.subTest(audio=audio), self.assertRaisesRegex(sku.Bad, why):
                sku.check_audio("x", dict(board, audio=audio), ("m.conf", ""))
        self.assertIn("audio.quiet_controls", sku.load("boards", "oneplus-fajita")["unverified"])

    # The controls phone-audiod logs at a cellular call's start and end
    # (the board's call_controls, 20-audio.md §10): the 6T's uplink from
    # the voice's capture route to the bottom microphone, then the voice's
    # port to the earpiece or the speaker, the uplink's processing and the
    # speaker amplifier's profile (report 019b: on the speaker the far end
    # heard nothing and the call's log had none of these), in sku.json,
    # where audiod reads them; not the machine's.
    def test_call_controls(self):
        r = sku.resolve("oneplus-fajita-t9")
        c = r["board"]["audio"]["call_controls"]
        for name in ("VoiceMMode1 Capture Mixer SLIMBUS_0_TX", "AIF1_CAP Mixer SLIM TX7", "CDC_IF TX7 MUX", "ADC4 Volume", "DEC7 Volume",
                     "SLIMBUS_0_RX Voice Mixer VoiceMMode1", "QUAT_MI2S_RX Voice Mixer VoiceMMode1", "VoiceMMode1 TX Topology", "mono Profile"):
            self.assertIn(name, c)
        with tempfile.TemporaryDirectory() as d:
            sku.files("oneplus-fajita-t9", d)
            self.assertEqual(json.loads(read(d, "sku.json"))["audio"]["call_controls"], c)
        self.assertNotIn("call_controls", sku.AUDIO)
        a = sku.load("boards", "oneplus-fajita")["audio"]
        board = sku.load("boards", "xiaomi-mido")
        for audio, why in (
            ({**a, "call_controls": "CDC_IF TX7 MUX"}, "call_controls are the card's mixer controls"),
            ({**a, "call_controls": ["CDC_IF 'TX7' MUX"]}, "call_controls are the card's mixer controls"),
            ({**a, "call_controls": []}, "call_controls are the card's mixer controls"),
            ({"pcm": "plughw:0,0", "call_controls": ["Master"]}, "call_controls needs call_verb"),
        ):
            with self.subTest(audio=audio), self.assertRaisesRegex(sku.Bad, why):
                sku.check_audio("x", dict(board, audio=audio), ("m.conf", ""))
        self.assertIn("audio.call_controls", sku.load("boards", "oneplus-fajita")["unverified"])

    # What phone-audiod puts at its floor while a cellular call is muted
    # (the board's call_mute, 20-audio.md §10): the codec's digital gain on
    # the call microphone's way, in sku.json, where audiod reads it, and
    # among the controls boardprobe looks for on the card; not the
    # machine's.
    def test_call_mute(self):
        for ident, want in (("oneplus-fajita-t9", "DEC7 Volume"), ("ref-t9-qcm6490-4g", "TX_DEC0 Volume"),
                            ("ref-qwerty-qcm6490-4g", "TX_DEC0 Volume"), ("ref-flip-qcm6490-4g", "TX_DEC0 Volume")):
            with self.subTest(sku=ident):
                r = sku.resolve(ident)
                self.assertEqual(sku.sku_json(r)["audio"]["call_mute"], want)
                self.assertIn(want, sku.boardprobe_json(r)["audio"]["controls"])
        self.assertNotIn("call_mute", sku.sku_json(sku.resolve("qemu-t9")).get("audio", {}))
        self.assertNotIn("call_mute", sku.AUDIO)
        a = sku.load("boards", "oneplus-fajita")["audio"]
        board = sku.load("boards", "xiaomi-mido")
        for audio, why in (
            ({**a, "call_mute": ["DEC7 Volume"]}, "call_mute = .* is not a mixer control of the card"),
            ({**a, "call_mute": "DEC7 'Volume'"}, "call_mute = .* is not a mixer control of the card"),
            ({**a, "call_mute": ""}, "call_mute = .* is not a mixer control of the card"),
            ({"pcm": "plughw:0,0", "call_mute": "DEC7 Volume"}, "call_mute needs call_mic"),
        ):
            with self.subTest(audio=audio), self.assertRaisesRegex(sku.Bad, why):
                sku.check_audio("x", dict(board, audio=audio), ("m.conf", ""))

    # The hardware watchdog as systemd arms it: the 6T's takes 32 s at most,
    # so its run-time and reboot watchdogs are 30 s (systemd's 10 min for a
    # reboot is refused by the driver), its bark 10 s before the bite, where
    # the kernel panics into pstore; QEMU's i6300esb (no bark) runs with
    # 2 min. A board without one leaves systemd's own. They go into the
    # image as a system.conf drop-in, which phone-sku installs.
    def test_watchdog(self):
        fajita, qemu = sku.load("boards", "oneplus-fajita"), sku.load("boards", "qemuarm64")
        self.assertEqual(sku.watchdog_conf(fajita).splitlines()[1:],
                         ["[Manager]", "RuntimeWatchdogSec=30s", "RuntimeWatchdogPreSec=10s", "RebootWatchdogSec=30s"])
        self.assertEqual(sku.watchdog_conf(sku.load("boards", "oneplus-enchilada")).splitlines()[1:],
                         ["[Manager]", "RuntimeWatchdogSec=30s", "RuntimeWatchdogPreSec=10s", "RebootWatchdogSec=30s"])
        self.assertEqual(sku.watchdog_conf(qemu).splitlines()[1:], ["[Manager]", "RuntimeWatchdogSec=2min"])
        self.assertEqual(sku.watchdog_conf(dict(qemu, watchdog={})).splitlines()[1:], ["# None given: systemd's own."])
        self.assertIn("watchdog.reboot", fajita["unverified"])
        self.assertIn("watchdog.runtime", fajita["unverified"])
        self.assertIn("watchdog.pretimeout", fajita["unverified"])
        for good in ({}, {"reboot": "off"}, {"runtime": "20s", "reboot": "default", "kexec": "1min"},
                     {"max_timeout": 32, "reboot": "32s"}, {"max_timeout": 600}, {"max_timeout": 32, "reboot": "default"},
                     {"runtime": "30s", "pretimeout": "29s"}, {"runtime": "2min", "pretimeout": "1min"}, {"pretimeout": "off"},
                     {"max_timeout": 32, "runtime": "30s", "pretimeout": "10s", "reboot": "30s"}):
            sku.check_watchdog("x", dict(qemu, watchdog=good))
        for bad, why in (
            ({"max_timeout": 32}, "reboot 10min \\(systemd default\\) is more than the watchdog takes \\(32 s\\)"),
            ({"max_timeout": 32, "reboot": "1min"}, "reboot 1min is more than the watchdog takes"),
            ({"max_timeout": 32, "reboot": "off", "runtime": "33s"}, "runtime 33s is more"),
            ({"reboot": "10"}, "reboot = '10' is not off, default or a time"),
            ({"reboot": 30}, "reboot = 30 is not off"),
            ({"max_timeout": "32"}, "max_timeout is the longest timeout"),
            ({"shutdown": "off"}, "unknown 'shutdown'"),
            ("off", "watchdog is a table"),
            ({"runtime": "30s", "pretimeout": "30s"}, "pretimeout 30s is not shorter than runtime 30s: the kernel refuses it"),
            ({"runtime": "30s", "pretimeout": "1min"}, "pretimeout 1min is not shorter than runtime 30s"),
            ({"pretimeout": "10s"}, "pretimeout 10s needs a runtime time"),
            ({"runtime": "default", "pretimeout": "10s"}, "pretimeout 10s needs a runtime time"),
            ({"runtime": "30s", "pretimeout": "default"}, "pretimeout = 'default' is not off or a time"),
            ({"runtime": "30s", "pretimeout": 10}, "pretimeout = 10 is not off, default or a time"),
        ):
            with self.subTest(watchdog=bad), self.assertRaisesRegex(sku.Bad, why):
                sku.check_watchdog("x", dict(qemu, watchdog=bad))
        recipe = read(sku.LAYER, "recipes-phone", "phone-sku", "phone-sku_0.1.bb")
        self.assertIn("file://watchdog.conf", recipe)
        self.assertIn("${systemd_unitdir}/system.conf.d/50-phone-watchdog.conf", recipe)

    # What the Shell reads (shell/sku.go) has every field the generator writes.
    def test_audio_in_the_shell(self):
        src = read(sku.FW, "shell", "sku.go")
        self.assertIn('json:"audio,omitempty"', src)
        for k in sku.AUDIO:
            self.assertRegex(src, rf'json:"{k}(,omitempty)?"')

    # One source: the Yocto machine's PHONE_AUDIO_* are the board's [audio],
    # and a difference either way is refused.
    def test_audio_is_the_machines(self):
        board = sku.load("boards", "oneplus-fajita")
        path, text = sku.machine_conf(board)
        sku.check_audio("x", board, (path, text))
        for k, var in sku.AUDIO.items():
            self.assertIn(f'{var} = "{board["audio"][k]}"\n', text)
        for conf, why in (
            (text.replace('PHONE_AUDIO_PCM = "plughw:0,2"', 'PHONE_AUDIO_PCM = "plughw:0,0"'), "pcm is 'plughw:0,2'.*PHONE_AUDIO_PCM = 'plughw:0,0'"),
            (text.replace('PHONE_AUDIO_UCM_CALL_MIC = "Mic"\n', ""), "call_mic is 'Mic'.*PHONE_AUDIO_UCM_CALL_MIC = None"),
            (text + 'PHONE_AUDIO_HEADSET = "Headset"\n', "PHONE_AUDIO_HEADSET is none of the board's"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_audio("x", board, (path, conf))
        for over, why in (
            ({**board["audio"], "device": "Speaker1"}, "device is 'Speaker1'.*PHONE_AUDIO_UCM_DEVICE = 'Speaker'"),
            (None, "has no \\[audio\\], .*oneplus-fajita.conf sets PHONE_AUDIO_CALL_SPEAKER_PCM, PHONE_AUDIO_EARPIECE_PCM"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                self.resolve(board_over={"audio": over})

    def test_audio_refused(self):
        a = sku.load("boards", "oneplus-fajita")["audio"]
        board = sku.load("boards", "xiaomi-mido")
        for audio, why in (
            ({"pcm": "default"}, "pcm = 'default' is not an ALSA PCM"),
            ({"pcm": "plughw:0,2", "card": "0", "verb": "HiFi"}, "card = '0' is not a sound card"),
            ({"pcm": "plughw:0,2", "card": "hw:0", "verb": 'Hi"Fi'}, "is not a UCM verb or device"),
            ({"pcm": "plughw:0,2", "card": "hw:0"}, "card needs verb"),
            ({"pcm": "plughw:0,2", "verb": "HiFi"}, "verb needs card"),
            ({"pcm": "plughw:1,2", "card": "hw:0", "verb": "HiFi"}, "pcm plughw:1,2 is not on card hw:0"),
            ({k: v for k, v in a.items() if k != "earpiece"}, "call_verb needs earpiece"),
            ({k: v for k, v in a.items() if k not in ("call_verb", "earpiece", "earpiece_pcm", "call_speaker", "call_speaker_pcm")}, "call_mic needs call_verb"),
            ({k: v for k, v in a.items() if k != "pcm"}, "no pcm"),
            ({**a, "headset": "Headset"}, "unknown 'headset'"),
            ("plughw:0,2", "audio is a table"),
        ):
            with self.subTest(audio=audio), self.assertRaisesRegex(sku.Bad, why):
                sku.check_audio("x", dict(board, audio=audio))
        sku.check_audio("x", dict(board, audio={"pcm": "plughw:0,1"}))

    # The 6T's modem asks the system for its IMS (VoLTE) bearers: the
    # board's ims goes into the SKU's sku.conf as PHONE_IMS, from which
    # the machine installs 81voltd and the carrier configuration's oneshot;
    # without ims nothing sets PHONE_IMS and the machine installs neither.
    def test_ims(self):
        r = sku.resolve("oneplus-fajita-t9")
        board = r["board"]
        self.assertIn('PHONE_IMS = "81voltd"\n', sku.conf(r))
        self.assertIn("ims", board["unverified"])
        path, text = sku.machine_conf(board)
        sku.check_ims("x", board, (path, text))
        self.assertIn("PHONE_IMS_PACKAGES = \"${@'81voltd phone-qcom-pdc' if d.getVar('PHONE_IMS') == '81voltd' else ''}\"", text)
        self.assertIn("${PHONE_IMS_PACKAGES}", text)
        self.assertIn('PHONE_IMS ??= ""', text)
        self.assertNotIn("PHONE_IMS", sku.conf(sku.resolve("qemu-t9")))
        self.assertNotIn("ims", sku.load("boards", "oneplus-enchilada"))
        without = {k: v for k, v in board.items() if k != "ims"}
        sku.check_ims("x", without, (path, text))
        mido = sku.load("boards", "xiaomi-mido")
        for b, conf, why in (
            ({**mido, "ims": "imsd"}, None, "ims 'imsd' is not one of 81voltd"),
            ({**mido, "ims": "81voltd", "modem": "sim"}, None, "opens the bearers through the modemmanager backend"),
            (board, (path, text.replace("PHONE_IMS", "PHONE_VOLTE")), "has ims = '81voltd', .*oneplus-fajita.conf does not install it from PHONE_IMS"),
            (board, (path, text.replace("    ${PHONE_IMS_PACKAGES} \\\n", "    81voltd \\\n")), "installs 81voltd whatever the SKU"),
            (without, (path, text + 'IMAGE_INSTALL:append = " 81voltd"\n'), "installs 81voltd whatever the SKU"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_ims("x", b, conf)
        with self.assertRaisesRegex(sku.Bad, "ims 'yes' is not one of"):
            self.resolve(board_over={"ims": "yes"})

    # A board's processor ([cpu] features, its /proc/cpuinfo Features): the
    # SKU's sku.conf runs the image check of them (phone-cpucheck), which
    # fails an image using what the processor lacks (the 6T's browser died
    # of SIGILL on DOTPROD's udot); words the check does not know, a word
    # twice, a list without fp and asimd are refused; without [cpu] nothing
    # is checked.
    def test_cpu(self):
        r = sku.resolve("oneplus-fajita-t9")
        features = r["board"]["cpu"]["features"]
        self.assertNotIn("asimddp", features)
        kas = sku.conf(r)
        self.assertIn(f'PHONE_CPU_FEATURES = "{" ".join(features)}"\n', kas)
        self.assertIn('IMAGE_CLASSES += "phone-cpucheck"\n', kas)
        self.assertNotIn("phone-cpucheck", sku.conf(sku.resolve("qemu-t9")))
        for cpu, why in (
            (["fp", "asimd"], "cpu is a table"),
            ({"features": features, "tune": "kryo385"}, "unknown 'tune'"),
            ({"features": "fp asimd"}, "features is a list"),
            ({"features": features + ["fp"]}, "names a word twice"),
            ({"features": features + ["dotprod"]}, "dotprod: not words of /proc/cpuinfo's Features"),
            ({"features": ["asimd", "aes"]}, "features without fp"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                self.resolve(board_over={"cpu": cpu})

    # A board's modem is one of the backends telephonyd is built with (the
    # names in telephonyd/src/backend.cpp); anything else would leave the
    # phone without telephony at boot.
    def test_modem(self):
        built = re.findall(r'BackendKind\{"([\w-]+)"', read(sku.FW, "telephonyd", "src", "backend.cpp"))
        self.assertEqual(tuple(built), sku.MODEMS)
        self.assertEqual(sku.sku_json(sku.resolve("qemu-t9"))["modem"], "sim")
        self.assertEqual(sku.sku_json(sku.resolve("oneplus-fajita-t9"))["modem"], "modemmanager")
        mido = sku.load("boards", "xiaomi-mido")
        sku.check_modem("x", {k: v for k, v in mido.items() if k != "modem"})
        for good in sku.MODEMS:
            sku.check_modem("x", dict(mido, modem=good))
        for bad in ("qmi", "android", "", 1):
            with self.subTest(modem=bad), self.assertRaisesRegex(sku.Bad, "modem .* is not one of sim, modemmanager, android-radio"):
                sku.check_modem("x", dict(mido, modem=bad))
        with self.assertRaisesRegex(sku.Bad, "modem 'vendor' is not one of"):
            self.resolve(board_over={"modem": "vendor"})

    # The 6T's alert slider: the board names its input device ([input]
    # sound_switch), sku.json carries it for the Shell (which hands it to
    # the renderer) and phone.env for the chroot kit's facts; boards
    # without one have neither, and a name that is no device name, or a
    # button's, is refused.
    def test_sound_switch(self):
        r = sku.resolve("oneplus-fajita-t9")
        self.assertEqual(sku.sku_json(r)["sound_switch"], "Alert slider")
        self.assertIn("input.sound_switch", r["board"]["unverified"])
        self.assertIn("KARIO_SOUND_SWITCH='Alert slider'\n", sku.phone_env(r))
        for s in sku.names("skus"):
            if s != "oneplus-fajita-t9":
                self.assertNotIn("sound_switch", sku.sku_json(sku.resolve(s)), s)
        self.assertIn("KARIO_SOUND_SWITCH=''\n", sku.phone_env(sku.resolve("xiaomi-mido-t9")))
        self.assertNotIn("sound_switch", json.dumps(json.loads(sku.sims_json())))
        board = sku.load("boards", "oneplus-fajita")
        for s, why in (
            ("", "is an input device's name"),
            (" Alert slider", "is an input device's name"),
            ("Alert|slider", "is an input device's name"),
            ("Alert\nslider", "is an input device's name"),
            ("x" * 80, "is an input device's name"),
            (["Alert slider"], "is an input device's name"),
            ("Volume keys", "is a button and the sound switch"),
        ):
            with self.subTest(s=s), self.assertRaisesRegex(sku.Bad, why):
                sku.check_input_devices("x", dict(board, input={**board["input"], "sound_switch": s}))
        with self.assertRaisesRegex(sku.Bad, "unknown 'slider'"):
            self.resolve(board_over={"input": {"buttons": [], "slider": "Alert slider"}})
        # A board that is not a whole phone may have one too.
        r = sku.resolve("kario-t9-sd662-2g")
        r = dict(r, board=dict(r["board"], input={"sound_switch": "gpio-keys-slider"}))
        self.assertEqual(sku.sku_json(r)["sound_switch"], "gpio-keys-slider")
        src = read(sku.FW, "shell", "sku.go")
        self.assertIn('json:"sound_switch,omitempty"', src)

    # A whole phone's own outer display ([outer_display] of its board), as
    # a display file has it; the SKU cannot name one.
    def test_outer_display(self):
        outer = {"id": "cover", "name": "Cover", "panel": "sharp,ls013b7dh05", "width": 144, "height": 168,
                 "kind": "memory-lcd", "color": "mono", "drm_driver": "sharp_memory_display"}
        j = sku.sku_json(self.resolve(board_over={"outer_display": outer}))
        self.assertEqual(j["outer"], {"display": "cover", "width": 144, "height": 168, "kind": "memory-lcd",
                                      "color": "mono", "drm_driver": "sharp_memory_display"})
        for bad, why in (
            ({"spi_max_hz": 1}, "unknown 'spi_max_hz'"),
            ({"name": ""}, "has no name"),
            ({"drm_driver": None}, "names its DRM driver"),
            ({"kind": "crt"}, "kind 'crt'"),
            ({"panel": "Sharp"}, "panel is a device tree compatible"),
        ):
            o = {k: v for k, v in {**outer, **bad}.items() if v is not None}
            with self.subTest(bad=bad), self.assertRaisesRegex(sku.Bad, why):
                self.resolve(board_over={"outer_display": o})

    # The 6T's kernel has what the slider's driver needs, built in.
    def test_sound_switch_kernel(self):
        have = sku.machine_kconfig(sku.load("boards", "oneplus-fajita"))
        for opt in ("CONFIG_KEYBOARD_GPIO", "CONFIG_INPUT_EVDEV"):
            self.assertEqual(have.get(opt), "y", opt)

    def test_not_in_the_simulated_table(self):
        ids = {s["id"] for s in json.loads(sku.sims_json())}
        self.assertIn("qemu-t9", ids)
        self.assertFalse({"oneplus-fajita-t9", "oneplus-enchilada-t9", "xiaomi-mido-t9"} & ids)

    def test_the_shell_reads_the_scale(self):
        src = read(sku.FW, "shell", "sku.go")
        self.assertIn('json:"scale,omitempty"', src)
        # The panel's millimetres and the outer display's.
        for tag in ("width_mm", "height_mm"):
            self.assertEqual(src.count(f'json:"{tag},omitempty"'), 2, tag)

    def test_mismatches_are_refused(self):
        for kw, why in (
            ({"sku_over": {"display": "dmt028"}}, "its display is its own"),
            ({"sku_over": {"keypad": "t9-v1"}}, "its keypad is its own"),
            ({"sku_over": {"device": None}}, "no form factor"),
            ({"sku_over": {"device": "bar-qwerty"}}, "rotate = 90 turns it"),
            ({"sku_over": {"rotate": 90}}, "inset rows cannot be turned"),
            ({"display_over": {"scale": 2}}, "well smaller than on the 2.8"),
            ({"display_over": {"scale": 8}}, "over twice as big"),
            ({"display_over": {"width_mm": 148, "height_mm": 68}}, "not the shape"),
            ({"display_over": {"inset": 1200}}, "rows left dark"),
            ({"display_over": {"dpi": 400}}, "unknown 'dpi'"),
            ({"display_over": {"width": None}}, "width is the panel's pixels"),
            ({"display_over": {"height": sku.PANEL_MAX + 1}}, "over 4096 pixels"),
            ({"board_over": {"display": None}}, "without a \\[display\\]"),
            ({"board_over": {"compatible": None}}, "root compatible"),
            ({"board_over": {"input": {"buttons": "Volume keys"}}}, "input device names"),
            ({"board_over": {"unverified": ["display.dpi"]}}, "not one of its values"),
        ):
            with self.subTest(kw=kw), self.assertRaisesRegex(sku.Bad, why):
                self.resolve(**kw)

    # A KaiOS phone's own keypad: its device tree's codes, each to one of
    # our keys (KEY_MENU, KEY_BACK, KEY_SEND, KEY_POWER as the red key,
    # KEY_OK, the number row as the 9-key pad).
    KAIOS = {"139": "soft-left", "158": "soft-right", "231": "call", "116": "end", "352": "ok", "14": "clear", "1": "back",
             "103": "up", "108": "down", "105": "left", "106": "right", "522": "star", "523": "pound",
             **{str(2 + i): str((i + 1) % 10) for i in range(10)}}

    def test_keymap(self):
        r = self.resolve("xiaomi-mido-t9", board_over={"keymap": dict(self.KAIOS)})
        j = sku.sku_json(r)
        self.assertEqual(j["keypad"], "builtin")
        self.assertEqual(list(j["keymap"])[:3], ["1", "2", "3"], "keymap in code order")
        self.assertEqual((j["keymap"]["139"], j["keymap"]["11"], j["keymap"]["116"]), ("soft-left", "0", "end"))
        self.assertNotIn("keymap", sku.sku_json(sku.resolve("xiaomi-mido-t9")))
        self.assertEqual(sku.sku_json(sku.resolve("xiaomi-mido-t9"))["keypad"], "hid")
        # A value to confirm on the phone may be one of its codes.
        self.resolve("xiaomi-mido-t9", board_over={"keymap": dict(self.KAIOS), "unverified": ["keymap.139"]})

    def test_keymap_refused(self):
        less = {k: v for k, v in self.KAIOS.items() if v != "pound"}
        for km, why in (
            ({}, "table of input codes"),
            ("139=soft-left", "table of input codes"),
            (dict(self.KAIOS, **{"0": "ok"}), "'0' is not an input code"),
            (dict(self.KAIOS, **{"768": "ok"}), "'768' is not an input code"),
            (dict(self.KAIOS, **{"KEY_MENU": "ok"}), "'KEY_MENU' is not an input code"),
            (dict(self.KAIOS, **{"0139": "ok"}), "'0139' is not an input code"),
            (dict(self.KAIOS, **{"139": "menu"}), "139 = 'menu' is no key"),
            (less, "lacks pound"),
        ):
            with self.subTest(km=km), self.assertRaisesRegex(sku.Bad, why):
                self.resolve("xiaomi-mido-t9", board_over={"keymap": km})
        # The qwerty form factor needs the letters a 9-key keypad lacks.
        with self.assertRaisesRegex(sku.Bad, "lacks a, b"):
            self.resolve("xiaomi-mido-t9", sku_over={"device": "bar-qwerty", "rotate": 90}, board_over={"keymap": dict(self.KAIOS)})
        # A module board's keypad has its matrix.
        real = sku.load

        def patched(kind, name):
            data = real(kind, name)
            return dict(data, keymap=dict(self.KAIOS)) if kind == "boards" else data

        sku.load = patched
        try:
            with self.assertRaisesRegex(sku.Bad, "a keymap is a whole phone's"):
                sku.resolve("kario-t9-sd662-2g")
        finally:
            sku.load = real

    # The Shell reads the keymap and maps every key the generator accepts to
    # the code phone-paint reads it as (shell/sku.go's keyCodes).
    def test_keymap_in_the_shell(self):
        src = read(sku.FW, "shell", "sku.go")
        self.assertIn('json:"keymap,omitempty"', src)
        block = src[src.index("var keyCodes = map[string]int{"):]
        block = block[:block.index("\n}\n")]
        shell = {k: int(v) for k, v in re.findall(r'"([a-z0-9-]+)": (\d+)', block)}
        self.assertEqual(shell, {k: v[1] for k, v in sku.keys_mapped().items()})

    # A panel without inset rows may show a landscape form factor turned, as
    # the module boards' sideways panel.
    def test_turned(self):
        r = self.resolve("xiaomi-mido-t9", sku_over={"device": "bar-qwerty", "rotate": 90})
        j = sku.sku_json(r)
        self.assertEqual((j["width"], j["height"], j["rotate"]), (1920, 1080, 90))
        self.assertEqual((j["width_mm"], j["height_mm"]), (122, 68))
        with self.assertRaisesRegex(sku.Bad, "rotate = 90 turns it"):
            self.resolve("xiaomi-mido-t9", sku_over={"device": "bar-qwerty"})


# A product's kas files as an internal workspace writes them: kario's files
# through repo: kario, a file of its own by its path, a layer kas fetches
# at a commit (credentials in its URL), a private layer and an app from
# checkouts kas-container mounts.
PRODUCT_KAS = """\
header:
  version: 14
  includes:
    - repo: kario
      file: yocto/kas/sku.yml
    - kas/common.yml

repos:
  kario:
    path: /kario
  private:
    path: /private
    layers:
      meta-private:
"""
COMMON_KAS = """\
header:
  version: 14

repos:
  # Pinned.
  vendor:
    url: https://builder:secret@git.example.com/vendor.git
    branch: main
    commit: "0123456789abcdef0123456789abcdef01234567"  # its tag's
    layers:
      meta-vendor:
"""
APPS_KAS = """\
header:
  version: 14
repos:
  app:
    path: /app
    layers:
      meta-app:
local_conf_header:
  apps: |
    PHONE_IMAGE_PACKAGES:append = " app"
"""


class SourceNoteTest(unittest.TestCase):
    """The image's share/phone/source.txt (24-sku-framework.md §8.7.4):
    kario's line as tree-note.sh gives it, then a line for each other
    repository of the build's kas files with its commit; on temporary
    checkouts, git's global and system configuration off."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp)
        patch = mock.patch.dict(os.environ, {"GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1"})
        patch.start()
        self.addCleanup(patch.stop)
        self.head = self.git(sku.FW, "rev-parse", "HEAD").strip()

    def git(self, d, *args):
        return subprocess.run(["git", "-C", d, *args], capture_output=True, text=True, check=True).stdout

    def checkout(self, name, files):
        """A checkout under tmp with one commit of files: its path, commit."""
        d = os.path.join(self.tmp, name)
        for path, text in files.items():
            os.makedirs(os.path.dirname(os.path.join(d, path)), exist_ok=True)
            with open(os.path.join(d, path), "w") as f:
                f.write(text)
        self.git(d, "init", "-q")
        self.git(d, "add", ".")
        self.git(d, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "start")
        return d, self.git(d, "rev-parse", "HEAD").strip()

    def product(self):
        """The product's kas files, the private layer's and the app's
        checkouts (the app's with a change and a new file), their
        commits and kas-container's mounts of them."""
        ws, _ = self.checkout("ws", {"kas/product.yml": PRODUCT_KAS, "kas/common.yml": COMMON_KAS, "kas/apps.yml": APPS_KAS})
        private, p = self.checkout("private", {"meta-private/conf/layer.conf": "\n"})
        app, a = self.checkout("app", {"README": "app\n"})
        with open(os.path.join(app, "README"), "a") as f:
            f.write("more\n")
        with open(os.path.join(app, "new.txt"), "w") as f:
            f.write("new\n")
        mounts = f"-v {sku.FW}:/kario:ro -v {private}:/private:ro -v {app}:/app:ro"
        return [os.path.join(ws, "kas", f) for f in ("product.yml", "apps.yml")], p, a, mounts

    # Two other repositories (one fetched at its commit, by its URL without
    # the credentials; one taken from a checkout, by its commit) and an
    # app's checkout with changes, said as kario's line says them; kario's
    # line first and as before, all a build without another repository
    # has. Before, kario's line alone, whatever the build took.
    def test_every_repository_with_its_commit(self):
        (product, apps), p, a, mounts = self.product()
        kario = f"{self.head}, no changes\n"
        two = f"vendor: 0123456789abcdef0123456789abcdef01234567, pinned (https://git.example.com/vendor.git)\nprivate: {p}, no changes\n"
        dirty = f"app: {a}, with changes:\n   M README\n  ?? new.txt\n"
        self.assertEqual(sku.source_note("HEAD", [product], mounts, self.tmp), kario + two)
        self.assertEqual(sku.source_note("HEAD", [product, apps], mounts, self.tmp), kario + two + dirty)
        self.assertEqual(sku.source_note("HEAD", [os.path.join(sku.KAS_DIR, "sku.yml")], mounts, self.tmp), kario)
        self.assertEqual(sku.source_note("HEAD"), kario)
        # Not where the mounts say: its line says so.
        self.assertEqual(sku.repos_note([apps], "", self.tmp), "app: not a git tree (/app)\n")
        files, _ = generated("qemu-t9", [product, apps], mounts)
        self.assertEqual(files["source.txt"], kario + two + dirty)
        self.assertEqual(files["image-date.txt"], sku.image_date(kario))

    # The QCM6490 phones' images (make yocto-build's chain for
    # ref-t9-qcm6490-4g): the upstream layers at phone-qemuarm64.yml's
    # commits (meta-openembedded's too, which webview.yml names by its
    # branch alone), meta-qcom, meta-lts-mixins and kario-bsp at
    # phone-qcm6490.yml's, meta-webkit at webview.yml's; with
    # local-bsp.yml, kario-bsp's checkout as it is.
    def test_the_qcm6490_images_repositories(self):
        chain = [os.path.join(sku.KAS_DIR, f) for f in ("phone-qcm6490.yml", "webview.yml", "sku.yml")]
        lines = sku.repos_note(chain, f"-v {sku.FW}:/kario:ro", self.tmp).splitlines()
        self.assertEqual([line.split(":")[0] for line in lines],
                         ["bitbake", "openembedded-core", "meta-rauc", "meta-openembedded", "meta-yocto", "meta-qcom",
                          "meta-lts-mixins", "kario-bsp", "meta-webkit"])
        pin = sku.kario_bsp().pin(chain[0])
        self.assertEqual(lines[7], f"kario-bsp: {pin['commit']}, pinned ({pin['url']})")
        oe = re.search(r"^  meta-openembedded:\n(?:    .*\n)*?    commit: (\w+)\n", read(sku.KAS_DIR, "phone-qemuarm64.yml"), re.M)
        self.assertEqual(lines[3], f"meta-openembedded: {oe[1]}, pinned (https://git.openembedded.org/meta-openembedded)")
        for line in lines:
            self.assertRegex(line, r"^[\w.-]+: [0-9a-f]{40}, pinned \(https://[^@\s]+\)$")
        bsp, b = self.checkout("bsp", {"meta-kario-qcom/conf/layer.conf": "\n"})
        local = sku.repos_note(chain + [os.path.join(sku.KAS_DIR, "local-bsp.yml")], f"-v {bsp}:/kario-bsp:ro", self.tmp)
        self.assertEqual(local.splitlines()[7], f"kario-bsp: {b}, no changes")
        webkit = re.search(r"^    commit: (\w+)$", read(chain[1]), re.M)[1]
        self.assertEqual(sku.repos_note([chain[1]]),
                         "meta-openembedded: no commit pinned (https://git.openembedded.org/meta-openembedded, branch wrynose)\n"
                         f"meta-webkit: {webkit}, pinned (https://github.com/Igalia/meta-webkit)\n")

    # A repository written on its line would be read as none: refused.
    def test_a_repository_on_its_line(self):
        path = os.path.join(self.tmp, "flow.yml")
        with open(path, "w") as f:
            f.write("header:\n  version: 14\nrepos:\n  vendor: {url: https://git.example.com/v.git, commit: abc}\n")
        with self.assertRaisesRegex(sku.Bad, r"repos\.vendor: .* is not read here"):
            sku.repos_note([path])

    # make sku-gen's line: the kas files ':'-separated, the mounts as one
    # argument.
    def test_gen_takes_the_kas_files(self):
        with mock.patch.object(sku, "gen") as gen:
            self.assertEqual(sku.main(["gen", "qemu-t9", "--work", "/w", "--kas", "a.yml:b.yml", "--rev", "HEAD",
                                       "--mounts", "-v /x:/y:ro"]), 0)
            self.assertEqual(sku.main(["gen", "qemu-t9", "--work", "/w"]), 0)
        self.assertEqual(gen.call_args_list, [mock.call("qemu-t9", "/w", "HEAD", ["a.yml", "b.yml"], "-v /x:/y:ro"),
                                              mock.call("qemu-t9", "/w", None, None, "")])


class ReferenceTest(unittest.TestCase):
    """The open reference phones (24-sku-framework.md §9): a board whose
    machine is not this layer's, its DSI endpoint's own label, and the
    [[part]] table."""

    PART = {"kind": "light", "name": "VCNL4040", "bus": "i2c", "compatible": "vishay,vcnl4040",
            "driver": "drivers/iio/light/vcnl4000.c"}

    def resolve(self, ident, **overs):
        """resolve with the fields of the SKU's board, display, ... (by
        kind: boards=, displays=; or by name: dmt028=) replaced, a field
        set to None left out."""
        real = sku.load

        def patched(kind, name):
            data = real(kind, name)
            for key in (kind, name):
                if key in overs:
                    data = {k: v for k, v in {**data, **overs[key]}.items() if v is not None}
            return data

        sku.load = patched
        try:
            return sku.resolve(ident)
        finally:
            sku.load = real

    # A board with no parts of its own (QEMU's, as a real board: its parts
    # would be on the virtual bus).
    def board(self, parts):
        board = sku.load("boards", "qemuarm64")
        return {k: v for k, v in board.items() if k != "virtual"} | {"part": parts}

    def parts(self, *parts, src=""):
        sku.check_parts("x", self.board(list(parts)), src)

    def test_the_reference_phones(self):
        for ident, device, rotate in (("ref-qwerty-qcm6490-4g", "bar-qwerty", 90), ("ref-t9-qcm6490-4g", "bar-t9", 0)):
            r = sku.resolve(ident)
            j = sku.sku_json(r)
            self.assertEqual((j["board"], j["device"], j.get("rotate", 0), j["memory_mb"]), ("qcm6490-ref", device, rotate, 4096))
            self.assertEqual((j["region"], j["product"], j["modem"]), ("", "ref", "modemmanager"))
            self.assertEqual(j["leds"], {"notify": {"name": "white:status"}, "torch": {"name": "white:flash"}})
            self.assertEqual((j["backlight"], j["keyboard_backlight"], j["light_sensor"]),
                             ("backlight", "white:kbd_backlight", "vcnl4000"))
            self.assertNotIn("part", j)
            # kario-bsp's machine (meta-kario-qcm6490), never this layer's.
            self.assertIsNone(sku.machine_conf(r["board"], own=True))
            path, _ = sku.machine_conf(r["board"])
            self.assertTrue(any(path == os.path.join(l, "conf", "machine", "kario-qcm6490.conf")
                                for l in sku.bsp_layers() if os.path.basename(l) == "meta-kario-qcm6490"), path)
            self.assertNotIn("kario-qcm6490", sku.generic_machines())
            self.assertIn('MACHINE = "kario-qcm6490"\n', sku.conf(r))
            o = sku.overlay(r)
            self.assertIn("remote-endpoint = <&mdss_dsi0_out>;", o)
            self.assertIn("&mdss_dsi0_out {", o)
            self.assertNotIn("mdss_dsi_out", o)

    # Each reference board's tree is its carrier's own, which kario-bsp's
    # kario-qcm6490 builds beside the Fairphone 5's (KERNEL_DEVICETREE):
    # phone-sku merges the SKU's overlay into the kernel's build of it.
    # Before, the boards took the Fairphone 5's.
    def test_the_carriers_trees(self):
        for b, dtb in (("qcm6490-ref", "qcm6490-kario-ref.dtb"), ("qcm6490-flip", "qcm6490-kario-flip.dtb")):
            board = sku.load("boards", b)
            self.assertEqual(board["dtb"], dtb)
            _, conf = sku.machine_conf(board)
            built = re.search(r'^KERNEL_DEVICETREE\s*=\s*"([^"]*)"', conf, re.M)[1].split()
            self.assertIn(f"qcom/{dtb}", built, b)
        for ident, dtb in (("ref-t9-qcm6490-4g", "qcm6490-kario-ref.dtb"), ("ref-qwerty-qcm6490-4g", "qcm6490-kario-ref.dtb"),
                           ("ref-flip-qcm6490-4g", "qcm6490-kario-flip.dtb")):
            self.assertIn(f'PHONE_SKU_DTB = "{dtb}"\n', sku.conf(sku.resolve(ident)))

    # The DSI host's endpoint is <panel_dsi>_out unless the board names it.
    def test_panel_dsi_out(self):
        pro1x = sku.load("boards", "sm6115-fxtec-pro1x")["wiring"]
        self.assertEqual(sku.dsi_out(pro1x), "mdss_dsi0_out")
        self.assertIn("&mdss_dsi0_out {", sku.overlay(sku.resolve("kario-t9-sd662-2g")))
        ref = sku.load("boards", "qcm6490-ref")["wiring"]
        self.assertEqual(sku.dsi_out(ref), "mdss_dsi0_out")
        self.assertIn("mdss_dsi0_out", sku.wiring_labels(ref))
        self.assertNotIn("mdss_dsi_out", sku.wiring_labels(ref))

    # phone-qcom.cfg is the kario-qcom machine's kernel: a board of this
    # layer's machine is held to it, one of another layer's machine to that
    # machine's kernel (BSPLayersTest.test_a_bsp_machines_keypad_and_panel),
    # one of a machine in no layer given to neither.
    def test_kconfig_of_this_layers_machine(self):
        absent = {"kconfig": "CONFIG_NOT_IN_PHONE_QCOM"}
        with mock.patch.dict(os.environ, {sku.BSP_LAYERS: ""}):
            self.resolve("ref-t9-qcm6490-4g", displays=absent)
        with self.assertRaisesRegex(sku.Bad, "CONFIG_NOT_IN_PHONE_QCOM is not =y or =m in"):
            self.resolve("kario-t9-sd662-2g", displays=absent)
        self.resolve("kario-t9-sd662-2g", displays=absent, boards={"machine": "kario-elsewhere"})

    # phone-qcom.cfg's values count: =y and =m build an option, =n (valid
    # in a fragment) and "is not set" do not, a later line over an earlier.
    def test_kconfig_values(self):
        with open(sku.KCONFIG) as f:
            real = f.read()
        self.assertIn("\nCONFIG_KEYBOARD_TCA8418=y\n", real)
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "phone-qcom.cfg")
            with mock.patch.object(sku, "KCONFIG", path):
                with open(path, "w") as f:
                    f.write("CONFIG_A=y\nCONFIG_B=m\nCONFIG_C=n\n# CONFIG_D is not set\nCONFIG_E=y\nCONFIG_E=n\n"
                            "CONFIG_F=n\nCONFIG_F=m\n")
                self.assertEqual(sku.kconfig(), {"CONFIG_A", "CONFIG_B", "CONFIG_F"})
                for off in ("CONFIG_KEYBOARD_TCA8418=n", "# CONFIG_KEYBOARD_TCA8418 is not set",
                            "CONFIG_KEYBOARD_TCA8418=y\nCONFIG_KEYBOARD_TCA8418=n"):
                    with open(path, "w") as f:
                        f.write(real.replace("CONFIG_KEYBOARD_TCA8418=y", off))
                    with self.subTest(off=off), self.assertRaisesRegex(
                            sku.Bad, "^kario-t9-sd662-2g: CONFIG_KEYBOARD_TCA8418 is not =y or =m in "):
                        sku.resolve("kario-t9-sd662-2g")
                with open(path, "w") as f:
                    f.write(real.replace("CONFIG_KEYBOARD_TCA8418=y", "CONFIG_KEYBOARD_TCA8418=m"))
                sku.resolve("kario-t9-sd662-2g")

    def test_parts(self):
        self.parts()
        self.parts(self.PART, dict(self.PART, kind=["light", "proximity"]),
                   dict(self.PART, kind="camera", facing="back", bus="csi", on={"i2c": "cci0_i2c0"}),
                   dict(self.PART, driver=["drivers/iio/light/vcnl4000.c", "sound/soc/codecs/wcd-mbhc-v2.c"]),
                   dict(self.PART, on={"i2c": "i2c9"}),
                   {"kind": "isp", "name": "Spectra ISP", "bus": "soc", "driver": "none"},
                   {"kind": "nfc", "name": "SN220", "bus": "i2c", "driver": "none", "on": {"i2c": "i2c9", "spi": "spi10"}})
        p = self.PART
        # An I2C part's address (phone-boardprobe asks the chip there), on
        # its own bus or a camera's CCI.
        self.parts(dict(p, address=0x60), dict(p, on={"i2c": "i2c9"}, address=0x08),
                   dict(p, name="DRV2605L", on={"i2c": "i2c9"}, address=0x77),
                   dict(p, kind="camera", facing="back", bus="csi", on={"i2c": "cci0_i2c0"}, address=0x60))
        for bad, why in (
            ({"name": "x"}, "a list of tables"),
            ([dict(p, name="")], "has no name"),
            ([dict(p, name=" x")], "has no name"),
            ([{k: v for k, v in p.items() if k != "name"}], "has no name"),
            ([dict(p, reg=0x60)], "unknown 'reg'"),
            ([dict(p, address=0x07)], "7-bit address"),
            ([dict(p, address=0x78)], "7-bit address"),
            ([dict(p, address=True)], "7-bit address"),
            ([dict(p, address="0x60")], "7-bit address"),
            ([dict(p, bus="spi", address=0x60)], "of a part on an I2C bus"),
            ([dict(p, on={"i2c": "i2c9"}, address=0x60), dict(p, name="other", on={"i2c": "i2c9"}, address=0x60)],
             "VCNL4040 and other are both at 0x60 on i2c9"),
            ([dict(p, kind="toaster")], "kind"),
            ([dict(p, kind=[])], "kind"),
            ([dict(p, kind=["light", "light"])], "kind"),
            ([dict(p, bus="can")], "bus"),
            ([{k: v for k, v in p.items() if k != "bus"}], "bus"),
            ([dict(p, kind="camera")], "faces front or back"),
            ([dict(p, facing="front")], "faces front or back"),
            ([dict(p, kind="camera", facing="up")], "faces front or back"),
            ([dict(p, driver="none")], "binds a compatible"),
            ([{k: v for k, v in p.items() if k != "driver"}], "is not \"none\""),
            ([dict(p, driver=[])], "is not \"none\""),
            ([dict(p, driver=["none"])], "is not \"none\""),
            ([dict(p, driver="drivers/iio/light/vcnl4000.h")], "is not \"none\""),
            ([dict(p, driver="/drivers/iio/light/vcnl4000.c")], "is not \"none\""),
            ([dict(p, driver="drivers/../etc/x.c")], "is not \"none\""),
            ([dict(p, driver="fs/x.c")], "is not \"none\""),
            ([{k: v for k, v in p.items() if k != "compatible"}], "not a device tree compatible"),
            ([dict(p, compatible="Vishay,VCNL4040")], "not a device tree compatible"),
            ([dict(p, compatible="vishay,vcnl4040 ")], "not a device tree compatible"),
            ([dict(p, on="i2c9")], "on 'i2c9' is a table of i2c, spi, i2s, usb to the label of the bus it is on"),
            ([dict(p, on={"uart": "uart7"})], "is a table of i2c, spi, i2s, usb"),
            ([dict(p, on={"i2c": "i2c 9"})], "is a table of"),
            ([dict(p, on={"i2c": "&i2c9"})], "is a table of"),
            ([dict(p, on={"i2c": ""})], "is a table of"),
            ([dict(p, on={"i2c": 9})], "is a table of"),
            ([{"kind": "nfc", "name": "SN220", "bus": "i2c", "driver": "none", "on": {"spi": "spi 10"}}], "SN220: on"),
        ):
            with self.subTest(bad=bad), self.assertRaisesRegex(sku.Bad, why):
                sku.check_parts("x", self.board(bad), "")
        # The virtual bus is QEMU's: devices the kernel makes, in no device tree.
        virtual = {"kind": "wifi", "name": "hwsim", "bus": "virtual", "driver": "drivers/net/wireless/virtual/mac80211_hwsim.c"}
        qemu = sku.load("boards", "qemuarm64")
        sku.check_parts("x", dict(qemu, part=[virtual]), "")
        for board, bad in ((self.board([virtual]), "virtual bus"), (dict(qemu, part=[p]), "virtual bus"),
                           (dict(qemu, part=[dict(virtual, compatible="x,y")]), "no compatible")):
            with self.subTest(bad=bad), self.assertRaisesRegex(sku.Bad, bad):
                sku.check_parts("x", board, "")
        # Two parts at one address of different buses are not in each
        # other's way; a part at the keypad's address on its bus is.
        self.parts(dict(p, on={"i2c": "i2c9"}, address=0x60), dict(p, name="other", on={"i2c": "i2c1"}, address=0x60))
        ref = sku.load("boards", "qcm6490-ref")
        t9 = sku.load("keypads", "t9-v1")
        sku.check_keypad_address("x", ref, t9)
        with self.assertRaisesRegex(sku.Bad, r"VCNL4040 is at 0x34 on i2c9, where keypad t9-v1 is"):
            sku.check_keypad_address("x", dict(ref, part=[dict(p, on={"i2c": "i2c9"}, address=0x34)]), t9)
        sku.check_keypad_address("x", dict(ref, part=[dict(p, on={"i2c": "i2c1"}, address=0x34)]), t9)

    # With a kernel tree, each driver file is in it and one matches the
    # compatible.
    def test_parts_against_a_kernel_tree(self):
        with tempfile.TemporaryDirectory() as src:
            os.makedirs(os.path.join(src, "drivers", "iio", "light"))
            with open(os.path.join(src, "drivers", "iio", "light", "vcnl4000.c"), "w") as f:
                f.write('{ .compatible = "vishay,vcnl4040", },\n')
            self.parts(self.PART, {"kind": "isp", "name": "ISP", "bus": "soc", "driver": "none"}, src=src)
            with self.assertRaisesRegex(sku.Bad, "is not in the kernel tree"):
                self.parts(dict(self.PART, driver=["drivers/iio/light/vcnl4000.c", "drivers/iio/light/ltr501.c"]), src=src)
            with self.assertRaisesRegex(sku.Bad, "does not match 'vishay,vcnl4000'"):
                self.parts(dict(self.PART, compatible="vishay,vcnl4000"), src=src)
            with self.assertRaisesRegex(sku.Bad, "does not match 'vishay,vcnl404'"):
                self.parts(dict(self.PART, compatible="vishay,vcnl404"), src=src)

    def test_parts_command(self):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(sku.main(["parts", "qcm6490-ref"]), 0)
        lines = out.getvalue().splitlines()
        self.assertEqual(len(lines), 1 + len(sku.load("boards", "qcm6490-ref")["part"]))
        self.assertTrue(any(l.startswith("camera(back) ") and "sony,imx258" in l for l in lines))
        self.assertTrue(any(re.search(r"^isp +soc +- +none  QCM6490 Spectra ISP$", l) for l in lines))
        self.assertTrue(any(re.search(r"^light,proximity +i2c@0x60 +vishay,vcnl4040 ", l) for l in lines))
        with contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(sku.main(["parts", "qemuarm64"]), 0)

    # phone-boardprobe's plan (46-qcm6490-checklist.md §1.5): the parts with
    # their addresses, the keypad on its bus, the labels the overlay adds,
    # the keys pressed once; the probe's tests plan from its testdata, which
    # is the generator's, and each key the generator writes is a field of
    # the probe's Plan (boardprobe/plan.go).
    MAPS = {"on", "files", "leds", "switches"}

    def test_boardprobe(self):
        ref = sku.boardprobe_json(sku.resolve("ref-t9-qcm6490-4g"))
        table = sku.keys()
        self.assertEqual((ref["board"], ref["dtb"], ref["overlay"], ref["modem"]),
                         ("qcm6490-ref", "qcm6490-kario-ref.dtb", ["sku_panel_in"], "modemmanager"))
        self.assertEqual(ref["keypad"], {"chip": "tca8418", "compatible": "ti,tca8418", "bus": "i2c9", "address": 0x34,
                                         "codes": sorted({table[k][1] for k in sku.load("keypads", "t9-v1")["matrix"].values()})})
        self.assertEqual({p["compatible"] if "compatible" in p else p["name"].split()[1]: p["address"]
                          for p in ref["parts"] if "address" in p},
                         {"vishay,vcnl4040": 0x60, "bosch,bma400": 0x14, "ti,drv2605l": 0x5a, "SN220": 0x28})
        nfc = next(p for p in ref["parts"] if p["kind"] == ["nfc"])
        self.assertEqual((nfc["drivers"], nfc["on"]), ([], {"i2c": "i2c9", "spi": "spi10"}))
        self.assertNotIn("compatible", nfc)
        self.assertTrue({"power", "vol-up", "vol-down", "ok", "0", "pound"} <= {k["key"] for k in ref["keys"]})
        self.assertIn({"key": "power", "code": 116}, ref["keys"])
        self.assertEqual(ref["display"], {"width": 480, "height": 640, "compatible": ["densitron,dmt028vghmcmi-1a", "sitronix,st7701"]})
        self.assertEqual(ref["firmware"]["files"]["remoteproc_mpss"], "modem.mbn")
        self.assertEqual((ref["audio"]["card"], ref["audio"]["pcms"]), ("hw:0", ["plughw:0,0", "plughw:0,2"]))
        self.assertEqual(ref["usb"], {"host": True, "device": "qcom,sc7280-dwc3", "phy": "qcom,sc7280-usb-hs-phy"})
        self.assertEqual((ref["rtc"], ref["watchdog"]), ({"read_only": True}, {"max_timeout": 32, "runtime": "30s", "pretimeout": "10s"}))
        self.assertEqual((ref["nfc"], ref["nfc_ese"], ref["suspend"]), ("nci:/dev/nxp-nci", "spi:/dev/p73", True))
        flip = sku.boardprobe_json(sku.resolve("ref-flip-qcm6490-4g"))
        self.assertEqual(flip["overlay"], ["sku_panel_in", "sku_outer", "sku_lid"])
        self.assertEqual(flip["outer"], {"width": 144, "height": 168, "drm_driver": "sharp_memory_display",
                                         "compatible": ["sharp,ls013b7dh05"]})
        self.assertEqual((flip["switches"], flip["usb"]["controller"]), ({"lid": "Lid"}, "a600000.usb"))
        self.assertNotIn("nfc", flip)
        fajita = sku.boardprobe_json(sku.resolve("oneplus-fajita-t9"))
        self.assertEqual((fajita["compatible"], fajita["buttons"], fajita["switches"]),
                         ("oneplus,fajita", ["pm8941_pwrkey", "Volume keys"], {"sound": "Alert slider"}))
        self.assertEqual([k["key"] for k in fajita["keys"]], ["power", "vol-down", "vol-up"])
        self.assertEqual(fajita["display"], {"width": 1080, "height": 2340, "compatible": ["samsung,s6e3fc2x01"],
                                             "touchscreen": "syna,rmi4-i2c"})
        self.assertEqual(fajita["audio"]["controls"][0], "RX0 Digital")
        for k in ("overlay", "keypad", "firmware"):
            self.assertNotIn(k, fajita)
        qemu = sku.boardprobe_json(sku.resolve("qemu-t9"))
        self.assertTrue(qemu["virtual"])
        self.assertEqual({p["bus"] for p in qemu["parts"]}, {"virtual"})
        for k in ("suspend", "keypad", "dtb", "overlay"):
            self.assertNotIn(k, qemu)
        # QEMU's USB keyboard has no phone keypad's codes: its number row,
        # the keypad's * and # as shift and 3, as phone-paint reads them.
        keys = {k["key"]: k for k in qemu["keys"]}
        self.assertEqual([keys[k] for k in ("1", "0", "star", "pound", "ok")],
                         [{"key": "1", "code": 2}, {"key": "0", "code": 11}, {"key": "star", "code": 55},
                          {"key": "pound", "code": 4, "shift": True}, {"key": "ok", "code": 28}])
        self.assertEqual({k["code"] for k in qemu["keys"]} & set(range(512, 524)), set())
        self.assertIn({"key": "0", "code": 512}, ref["keys"])
        # The emulator's lid is the selftest's input device, not its kernel's;
        # its outer display is told by its driver and size.
        qflip = sku.boardprobe_json(sku.resolve("qemu-flip"))
        self.assertEqual(qflip["outer"], {"width": 144, "height": 168, "drm_driver": "virtio_gpu"})
        self.assertNotIn("switches", qflip)
        self.assertEqual(qflip["keys"], qemu["keys"])
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(sku.main(["boardprobe", "ref-t9-qcm6490-4g"]), 0)
        self.assertEqual(json.loads(out.getvalue()), ref)

        def keys_of(v):
            if isinstance(v, dict):
                for k, x in v.items():
                    yield k
                    if k not in self.MAPS:
                        yield from keys_of(x)
            elif isinstance(v, list):
                for x in v:
                    yield from keys_of(x)

        tags = set(re.findall(r'json:"(\w+)', read(sku.FW, "boardprobe", "plan.go")))
        idents = sorted(f.removesuffix(".json") for f in os.listdir(os.path.join(sku.FW, "boardprobe", "testdata")))
        self.assertEqual(idents, ["oneplus-fajita-t9", "qemu-flip", "qemu-t9", "ref-flip-qcm6490-4g", "ref-qwerty-qcm6490-4g",
                                  "ref-t9-qcm6490-4g"])
        for ident in idents:
            with self.subTest(testdata=ident):
                plan = sku.boardprobe_json(sku.resolve(ident))
                self.assertEqual(set(keys_of(plan)) - tags, set())
                self.assertEqual(json.loads(read(sku.FW, "boardprobe", "testdata", ident + ".json")), plan)

    # The controls a UCM profile sets (cset), in its use cases' files too,
    # each once; none named through a variable.
    def test_ucm_controls(self):
        with tempfile.TemporaryDirectory() as d:
            os.makedirs(os.path.join(d, "Kario", "x"))
            with open(os.path.join(d, "Kario", "x", "x.conf"), "w") as f:
                f.write('Syntax 4\nSectionUseCase."HiFi" {\n\tFile "/Kario/x/HiFi.conf"\n\tComment "Play"\n}\n'
                        "BootSequence [\n\tcset \"name='Boot Switch' 1\"\n]\n")
            with open(os.path.join(d, "Kario", "x", "HiFi.conf"), "w") as f:
                f.write("SectionVerb {\n\tEnableSequence [\n\t\tcset \"name='PRI_MI2S_RX Audio Mixer MultiMedia1' 1\"\n"
                        "\t\tcset 'name=\"Speaker Volume\" 80'\n\t\tcset \"name='${var:x} Switch' 1\"\n\t]\n}\n"
                        'SectionDevice."Speaker" {\n\tEnableSequence [\n\t\tcset "name=\'Boot Switch\' 0"\n\t]\n}\n')
            self.assertEqual(sku.ucm_controls(os.path.join(d, "Kario", "x", "x.conf"), "Kario/x/x.conf"),
                             ["Boot Switch", "PRI_MI2S_RX Audio Mixer MultiMedia1", "Speaker Volume"])

    # [module] (§9.2.1): Quectel's catalog gives the reference phones'
    # module 8 I2C, one SPI, two I2S and two USB; a board takes no more,
    # counting its parts' (on), its [wiring]'s and the USB-C port.
    def test_module(self):
        ref, flip = (sku.load("boards", b) for b in ("qcm6490-ref", "qcm6490-flip"))
        m = {"name": "Quectel SG560D", "i2c": 8, "spi": 1, "i2s": 2, "usb": 2}
        self.assertEqual((ref["module"], flip["module"]), (m, m))
        self.assertEqual(sku.module_buses(ref), {"i2c": {"i2c9", "cci0_i2c0", "cci1_i2c0"}, "spi": {"spi10"},
                                                 "i2s": {"primary_mi2s"}, "usb": {sku.USB_PORT}})
        self.assertEqual(sku.module_buses(flip), {"i2c": {"i2c9", "cci0_i2c0"}, "spi": {"spi10"},
                                                  "i2s": {"primary_mi2s"}, "usb": {sku.USB_PORT, "usb_2"}})
        for ident in ("ref-t9-qcm6490-4g", "ref-qwerty-qcm6490-4g", "ref-flip-qcm6490-4g"):
            sku.resolve(ident)
        # A board without one is not counted.
        sku.check_module("x", self.board([self.PART]))
        # The flip with one more bus of a kind than the module has, or a part
        # on a counted bus that does not say which.
        parts = flip["part"]
        amp = next(p for p in parts if p["kind"] == "amplifier")
        fp = next(p for p in parts if p["kind"] == "fingerprint")
        swap = lambda name, on: [dict(p, on=on) if name in p["name"] else p for p in parts]  # noqa: E731
        for overs, why in (
            ({"part": swap("SN220", {"i2c": "i2c9", "spi": "spi11"})},
             r"^ref-flip-qcm6490-4g: board qcm6490-flip takes 2 spi buses \(spi10, spi11\), "
             r"its module Quectel SG560D has 1 \(\[module\]\)$"),
            ({"part": parts + [dict(fp, name="A second USB sensor", on={"usb": "usb_3"})]},
             r"takes 3 usb buses \(the USB-C port, usb_2, usb_3\)"),
            ({"part": parts + [dict(amp, name="Earpiece amplifier", on={"i2s": "secondary_mi2s"}),
                               dict(amp, name="Second loudspeaker's", on={"i2s": "tertiary_mi2s"})]}, "takes 3 i2s buses"),
            ({"part": swap("MAX98357A", {})}, r"\[\[part\]\] MAX98357A loudspeaker amplifier: no i2s bus it is on"),
            ({"part": swap("VCNL4040", {"spi": "spi10"})}, "VCNL4040 .*: no i2c bus it is on"),
            ({"module": dict(m, usb=1)}, r"takes 2 usb buses \(the USB-C port, usb_2\), its module Quectel SG560D has 1"),
            ({"module": dict(m, spi=0)}, r"takes 1 spi buses \(spi10\)"),
            ({"module": {"i2c": 1}}, r"takes 2 i2c buses \(cci0_i2c0, i2c9\), its module has 1"),
            ({"module": "Quectel SG560D"}, "module is a table"),
            ({"module": dict(m, uart=2)}, r"\[module\]: unknown 'uart'"),
            ({"module": dict(m, i2c=-1)}, "i2c is how many i2c buses the module brings out"),
            ({"module": dict(m, spi=True)}, "spi is how many"),
            ({"module": dict(m, usb=2.0)}, "usb is how many"),
            ({"module": dict(m, i2s="2")}, "i2s is how many"),
            ({"module": dict(m, name="")}, "name is the module's name"),
            ({"module": dict(m, name=" Quectel SG560D")}, "name is the module's name"),
        ):
            with self.subTest(overs=overs), self.assertRaisesRegex(sku.Bad, why):
                self.resolve("ref-flip-qcm6490-4g", boards=overs)
        # The [wiring]'s buses count: the keypad on an I2C of its own.
        with self.assertRaisesRegex(sku.Bad, r"takes 3 i2c buses \(cci0_i2c0, i2c1, i2c9\), its module Quectel SG560D has 2"):
            sku.check_module("x", dict(flip, module=dict(m, i2c=2), wiring=dict(flip["wiring"], keypad_bus="i2c1")))
        sku.check_module("x", dict(flip, wiring=dict(flip["wiring"], keypad_bus="i2c1")))

    # The reference phones' module is SG560D-CE, the China variant (the
    # owner, 2026-12-14; §9.2.3): it has no GSM, so calls need IMS and both
    # boards keep ims; no board or document names -EM, the overseas one.
    def test_module_variant(self):
        for b in ("qcm6490-ref", "qcm6490-flip"):
            board = sku.load("boards", b)
            self.assertIn("SG560D-CE", board["name"], b)
            self.assertEqual(board["ims"], "81voltd", b)
        named = [os.path.relpath(os.path.join(d, f), sku.FW)
                 for top in ("sku", "docs") for d, _, files in os.walk(os.path.join(sku.FW, top))
                 for f in files if f.endswith((".toml", ".md")) and "SG560D-EM" in read(d, f)]
        self.assertEqual(named, [])

    # The QCM6490 boards let their SG560D-CE use LTE, looked for first, and
    # WCDMA, never 5G NR, whose idle costs the week of standby (§9.10.10,
    # item 6): sku.json carries modem_modes for telephonyd, which sets them
    # through ModemManager. Every other board has none and its modem keeps
    # the modes it has (the 6T keeps 2G, which China Mobile's calls may fall
    # back to). Malformed modes, and modes beside another backend, are refused.
    def test_modem_modes(self):
        for ident in ("ref-t9-qcm6490-4g", "ref-qwerty-qcm6490-4g", "ref-flip-qcm6490-4g"):
            r = sku.resolve(ident)
            self.assertEqual(sku.sku_json(r)["modem_modes"], {"allowed": ["3g", "4g"], "preferred": "4g"}, ident)
            self.assertIn("modem_modes.allowed", r["board"]["unverified"], ident)
        for ident in sku.names("skus", own=True):
            r = sku.resolve(ident)
            if r["board"]["id"] not in ("qcm6490-ref", "qcm6490-flip"):
                self.assertNotIn("modem_modes", sku.sku_json(r), ident)
        board = sku.load("boards", "qcm6490-ref")
        for modes, why in (
            (["4g", "3g"], "modem_modes is a table"),
            ({"allowed": ["4g", "3g"], "standby": ["4g"]}, "unknown 'standby'"),
            ({"preferred": "4g"}, "allowed is a list of 2g, 3g, 4g, 5g"),
            ({"allowed": []}, "allowed is a list of"),
            ({"allowed": "4g"}, "allowed is a list of"),
            ({"allowed": ["4g", "lte"]}, "allowed 'lte' is not one of 2g, 3g, 4g, 5g"),
            ({"allowed": ["4g", "4g"]}, "allowed names a mode twice"),
            ({"allowed": ["4g", "3g"], "preferred": "5g"}, "preferred '5g' is not one of allowed"),
            ({"allowed": ["4g"], "preferred": "4g"}, "a preferred mode needs another one allowed"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_modem_modes("x", dict(board, modem_modes=modes))
        for modem in ("sim", "android-radio"):
            with self.subTest(modem=modem), self.assertRaisesRegex(sku.Bad, "modem_modes go to the modem through ModemManager: modem is modemmanager"):
                sku.check_modem_modes("x", dict(board, modem=modem))
        sku.check_modem_modes("x", dict(board, modem_modes={"allowed": ["5g", "4g", "3g", "2g"]}))
        sku.check_modem_modes("x", {k: v for k, v in board.items() if k != "modem_modes"})
        self.assertEqual(sku.modem_modes({"modem_modes": {"allowed": ["5g", "4g"]}}), {"allowed": ["4g", "5g"]})
        with self.assertRaisesRegex(sku.Bad, "allowed 'nr' is not one of"):
            self.resolve("ref-t9-qcm6490-4g", boards={"modem_modes": {"allowed": ["nr"]}})

    # Section 9 of 24-sku-framework.md is the reference board's hardware:
    # it names every part's compatible, in both languages.
    def test_docs_list_the_parts(self):
        for doc in (("docs", "24-sku-framework.md"), ("docs", "en", "24-sku-framework.md")):
            text = read(sku.FW, *doc)
            for b in sku.names("boards"):
                for p in sku.load("boards", b).get("part", []):
                    if "compatible" in p:
                        self.assertIn(f"`{p['compatible']}`", text, f"{os.path.join(*doc)}: {b} {p['name']}")
            for d in sku.names("displays"):
                for c in sku.load("displays", d).get("compatible", []):
                    self.assertIn(f"`{c}`", text, f"{os.path.join(*doc)}: display {d}")

    # The flip (§9.10): the outer display, the lid and the OK key's
    # fingerprint in sku.json, the outer panel on its SPI bus and the lid's
    # gpio-keys in the overlay.
    def test_the_flip(self):
        r = sku.resolve("ref-flip-qcm6490-4g")
        j = sku.sku_json(r)
        self.assertEqual((j["board"], j["device"], j["display"], j["keypad"], j["memory_mb"]),
                         ("qcm6490-flip", "bar-t9", "dmt028", "t9-fp-v1", 4096))
        self.assertEqual(j["outer"], {"display": "ls013b7dh05", "width": 144, "height": 168, "kind": "memory-lcd",
                                      "color": "mono", "drm_driver": "sharp_memory_display", "width_mm": 20.88, "height_mm": 24.36})
        self.assertEqual((j["lid"], j["fingerprint_at"]), ("Lid", "ok-key"))
        self.assertNotIn("fingerprint", j)
        self.assertNotIn("fingerprint_mm", j)
        self.assertEqual(j["leds"], {"torch": {"name": "white:flash"}})
        o = sku.overlay(r)
        for want in ("&spi10 {", 'compatible = "sharp,ls013b7dh05";', "spi-max-frequency = <1000000>;", "spi-cs-high;",
                     "enable-gpios = <&tlmm 82 0>;", 'sharp,vcom-mode = "pwm";', "pwms = <&pm8350c_pwm 0 16666667>;",
                     '&pm8350c_pwm {\n\tstatus = "okay";', '&{/} {', 'compatible = "gpio-keys";\n\t\tlabel = "Lid";',
                     "gpios = <&tlmm 90 1>;", "linux,input-type = <5>;", "linux,code = <0>;",
                     "interrupts-extended = <&tlmm 77 8>;"):
            self.assertIn(want, o)
        lines = sku.parts_table(r["board"])
        self.assertTrue(any(re.match(r"lid +gpio +gpio-keys ", l) for l in lines))
        self.assertTrue(any(re.match(r"fingerprint +usb +- +none ", l) for l in lines))
        for ident in ("ref-t9-qcm6490-4g", "ref-qwerty-qcm6490-4g", "kario-t9-sd662-2g", "qemu-t9"):
            r = sku.resolve(ident)
            self.assertFalse({"outer", "lid", "fingerprint_at"} & set(sku.sku_json(r)), ident)
            if not r["board"].get("virtual"):
                self.assertNotIn("sku_outer", sku.overlay(r))
                self.assertNotIn("sku_lid", sku.overlay(r))
        src = read(sku.FW, "shell", "sku.go")
        for tag in ("lid,omitempty", "outer,omitempty", "drm_driver"):
            self.assertIn(f'json:"{tag}', src)
        self.assertNotIn("outer", json.dumps(json.loads(sku.sims_json())))

    def test_outer_display_refused(self):
        flip = "ref-flip-qcm6490-4g"
        w = sku.load("boards", "qcm6490-flip")["wiring"]
        less = lambda *keys: {"wiring": {k: v for k, v in w.items() if k not in keys}}  # noqa: E731
        for overs, why in (
            ({"ls013b7dh05": {"bus": "dsi"}}, "wires an outer panel on SPI, not dsi"),
            ({"ls013b7dh05": {"bus": "i2c"}}, "bus 'i2c' is dsi or spi"),
            ({"ls013b7dh05": {"kind": "crt"}}, "kind 'crt'"),
            ({"ls013b7dh05": {"color": "sepia"}}, "color 'sepia'"),
            ({"ls013b7dh05": {"drm_driver": "Sharp memory"}}, "is a kernel DRM driver's name"),
            ({"ls013b7dh05": {"drm_driver": None}}, "names its DRM driver"),
            ({"ls013b7dh05": {"kconfig": "CONFIG_DRM_PANEL_MIPI_DBI"}}, "the overlay wires CONFIG_TINYDRM_SHARP_MEMORY"),
            ({"ls013b7dh05": {"compatible": "sharp,ls013b7dh05"}}, "compatible is the panel's"),
            ({"ls013b7dh05": {"spi_max_hz": None}}, "spi_max_hz is"),
            ({"ls013b7dh05": {"spi_max_hz": True}}, "spi_max_hz is"),
            ({"ls013b7dh05": {"spi_cs_high": "yes"}}, "spi_cs_high is"),
            ({"ls013b7dh05": {"lanes": 1}}, "lanes on an SPI panel"),
            ({"ls013b7dh05": {"width_mm": None}}, "both or neither"),
            ({"ls013b7dh05": {"width": 0}}, "width is the panel's pixels"),
            ({"ls013b7dh05": {"touchscreen": "x"}}, "nothing reads it"),
            ({"ls013b7dh05": {"refresh": 1}}, "unknown 'refresh'"),
            ({"ls013b7dh05": {"virtual": True}}, "QEMU's displays"),
            ({"ls013b7dh05": {"vcom_hz": None}}, "vcom_hz is the \\[lowest, highest\\] VCOM rate"),
            ({"ls013b7dh05": {"vcom_hz": [66, 57]}}, "vcom_hz is the"),
            ({"ls013b7dh05": {"vcom_hz": [60]}}, "vcom_hz is the"),
            ({"ls013b7dh05": {"vcom_hz": [0, 60]}}, "vcom_hz is the"),
            ({"ls013b7dh05": {"vcom_hz": [True, 60]}}, "vcom_hz is the"),
            ({"ls013b7dh05": {"vcom_hz": "57-66"}}, "vcom_hz is the"),
            ({"dmt028": {"bus": "spi"}}, "wires the main panel on DSI, not spi"),
            ({"dmt028": {"spi_max_hz": 1}}, "spi_max_hz on a DSI panel"),
            ({"dmt028": {"vcom_hz": [57, 66]}}, "vcom_hz on a DSI panel"),
            ({"boards": less("outer_vcom")}, "has no outer_vcom for display ls013b7dh05"),
            ({"boards": {"wiring": dict(w, outer_vcom="pm8350c_pwm 0 1000000000")}},
             "display ls013b7dh05 takes a VCOM of 57-66 Hz, a period of 15151515-17543860 ns"),
            ({"boards": {"wiring": dict(w, outer_vcom="pm8350c_pwm 0 20000000")}}, "takes a VCOM of 57-66 Hz"),
            ({"boards": {"wiring": dict(w, outer_vcom="pm8350c_pwm 0 0")}}, "takes a VCOM of 57-66 Hz"),
            ({"boards": {"wiring": dict(w, outer_vcom="pm8350c_pwm 0")}}, "takes a VCOM of 57-66 Hz"),
            ({"boards": less("outer_spi")}, "has no outer_spi"),
            ({"boards": {"wiring": dict(w, outer_spi="spi 10")}}, "the SPI controller's label"),
            ({"boards": {"wiring": dict(w, outer_enable="tlmm")}}, "a phandle's label and its cells"),
            ({"boards": {"wiring": dict(w, lid_gpio="&tlmm 78 1")}}, "a phandle's label and its cells"),
            ({"boards": {"input": {}}}, "a lid_gpio without \\[input\\] lid"),
            ({"boards": {"outer_display": {"id": "x"}}}, "an \\[outer_display\\] is a whole phone's"),
        ):
            with self.subTest(overs=overs), self.assertRaisesRegex(sku.Bad, why):
                self.resolve(flip, **overs)
        with self.assertRaisesRegex(sku.Bad, "its outer_display is its own"):
            self.resolve("oneplus-fajita-t9", skus={"outer_display": "ls013b7dh05"})
        with self.assertRaisesRegex(sku.Bad, "QEMU's displays"):
            self.resolve("qemu-t9", skus={"outer_display": "ls013b7dh05"})
        tree = kernel_tree_board("qcm6490-flip", sku.kernel_src())
        if tree:
            spi99 = {"wiring": dict(w, outer_spi="spi99"), "dtb": tree["dtb"]}
            # The tree's labels, with no machine's kernel to check (no BSP
            # layer given).
            with mock.patch.dict(os.environ, {sku.BSP_LAYERS: ""}), self.assertRaisesRegex(sku.Bad, "has no spi99"):
                self.resolve(flip, boards=spi99)
            # kario-bsp's kario-qcm6490: its kernel's options come first,
            # and a label the tree lacks names no driver.
            with self.assertRaisesRegex(sku.Bad, re.escape(
                    f"no kernel options known for {tree['dtb']}'s spi99 (no compatible), the outer display's "
                    "SPI controller")):
                self.resolve(flip, boards=spi99)
        for vcom in ("pm8350c_pwm 0 0xfe502b", "pm8350c_pwm 0 16000000 0", "pm8350c_pwm 0 17543859"):
            self.resolve(flip, boards={"wiring": dict(w, outer_vcom=vcom)})
        # The board's outer wiring alone is no outer display, and a board
        # without it takes none.
        self.assertNotIn("outer", sku.sku_json(self.resolve(flip, skus={"outer_display": None})))
        with self.assertRaisesRegex(sku.Bad, "has no outer_spi"):
            self.resolve("ref-t9-qcm6490-4g", skus={"outer_display": "ls013b7dh05"})

    # QEMU's outer display: a second virtio-gpu device of its size, without
    # the EDID that would lose that size.
    def test_virtual_outer_display(self):
        virtual = {"virtual": True, "compatible": None, "kconfig": None, "bus": None, "spi_max_hz": None,
                   "spi_cs_high": None, "drm_driver": "virtio_gpu"}
        r = self.resolve("qemu-t9", skus={"outer_display": "ls013b7dh05"}, ls013b7dh05=virtual)
        self.assertIn("-device virtio-gpu-pci,xres=480,yres=640 -device virtio-multitouch-pci "
                      "-device virtio-gpu-pci,xres=144,yres=168,edid=off,id=outer\"", sku.conf(r))
        self.assertEqual(sku.sku_json(r)["outer"]["drm_driver"], "virtio_gpu")
        self.assertNotIn("xres=144", sku.conf(sku.resolve("qemu-t9")))

    # QEMU's flip (§9.10.14): qemu-t9 with the outer display of the
    # reference flip's size and a lid, on the emulator's board with a lid;
    # the emulator's other SKUs have neither.
    def test_qemu_flip(self):
        board, flip = sku.load("boards", "qemuarm64"), sku.load("boards", "qemuarm64-flip")
        self.assertEqual(flip.pop("input"), {"lid": "Lid"})
        self.assertEqual({k: v for k, v in flip.items() if k not in ("id", "name")},
                         {k: v for k, v in board.items() if k not in ("id", "name")})
        t9, s = sku.load("skus", "qemu-t9"), sku.load("skus", "qemu-flip")
        self.assertEqual((s.pop("board"), s.pop("outer_display")), ("qemuarm64-flip", "qemu-144x168"))
        self.assertEqual({k: v for k, v in s.items() if k not in ("id", "board")},
                         {k: v for k, v in t9.items() if k not in ("id", "board")})
        r = sku.resolve("qemu-flip")
        j = sku.sku_json(r)
        self.assertEqual(j["lid"], "Lid")
        self.assertEqual(j["outer"], {"display": "qemu-144x168", "width": 144, "height": 168, "kind": "memory-lcd",
                                      "color": "mono", "drm_driver": "virtio_gpu", "width_mm": 20.88, "height_mm": 24.36})
        ls = sku.load("displays", "ls013b7dh05")
        self.assertEqual({k: ls[k] for k in ("width", "height", "kind", "color", "width_mm", "height_mm")},
                         {k: j["outer"][k] for k in ("width", "height", "kind", "color", "width_mm", "height_mm")})
        self.assertIn('QB_GRAPHICS:forcevariable = "-device virtio-gpu-pci,xres=480,yres=640 -device virtio-multitouch-pci '
                      '-device virtio-gpu-pci,xres=144,yres=168,edid=off,id=outer"', sku.conf(r))
        for ident in sku.names("skus", own=True):
            r = sku.resolve(ident)
            if r["board"].get("virtual") and ident != "qemu-flip":
                self.assertFalse({"outer", "lid"} & set(sku.sku_json(r)), ident)
                self.assertNotIn("xres=144", sku.conf(r), ident)

    # The outer display's bitmap font (§9.10.14): the image of a SKU with an
    # outer display installs the layer's recipe of it; the candybars' and
    # the 6T's overlays do not name it, so their images stay as they were.
    def test_outer_font(self):
        line = f'\nPHONE_IMAGE_PACKAGES:append = " {sku.OUTER_FONT}"\n'
        for ident in sku.names("skus", own=True):
            r = sku.resolve(ident)
            if sku.is_phone(r["board"]) and "machine" not in r["board"]:
                continue
            self.assertEqual(line in sku.conf(r), "outer" in r, ident)
        for ident in ("qemu-flip", "ref-flip-qcm6490-4g"):
            self.assertIn(line, sku.conf(sku.resolve(ident)), ident)
        for ident in ("qemu-t9", "qemu-qwerty", "kario-t9-sd662-2g", "kario-qwerty-sd662-4g", "ref-t9-qcm6490-4g",
                      "ref-qwerty-qcm6490-4g", "oneplus-fajita-t9"):
            self.assertNotIn(sku.OUTER_FONT, sku.conf(sku.resolve(ident)), ident)
        recipes = os.listdir(os.path.join(sku.LAYER, "recipes-graphics", sku.OUTER_FONT))
        self.assertEqual([f for f in recipes if f.endswith(".bb")], ["fusion-pixel-font_2026.11.10.bb"])

    # [input] lid: the Hall switch's input device, on any board, refused as
    # the sound switch's name is.
    def test_lid(self):
        board = sku.load("boards", "qcm6490-flip")
        self.assertIn("input.lid", board["unverified"])
        for inp, why in (
            ({"lid": ""}, "lid '' is an input device's name"),
            ({"lid": "Lid|x"}, "is an input device's name"),
            ({"lid": "x" * 80}, "is an input device's name"),
            ({"lid": 1}, "is an input device's name"),
            ({"lid": "gpio-keys", "buttons": ["gpio-keys"]}, "is a button and the lid switch"),
            ({"lid": "Hall", "sound_switch": "Hall"}, "is the sound switch and the lid switch"),
            ({"hall": "Lid"}, "unknown 'hall'"),
        ):
            with self.subTest(inp=inp), self.assertRaisesRegex(sku.Bad, why):
                sku.check_input_devices("x", dict(board, input=inp))
        with self.assertRaisesRegex(sku.Bad, "unknown 'hall'"):
            self.resolve("ref-flip-qcm6490-4g", boards={"input": {"lid": "Lid", "hall": "x"}})
        r = self.resolve("kario-t9-sd662-2g", boards={"input": {"lid": "Lid"}})
        self.assertEqual(sku.sku_json(r)["lid"], "Lid")

    # A keypad's fingerprint sensor: where it is in sku.json (keystored's
    # fingerprint_at); a real board lists the sensor.
    def test_key_fingerprint(self):
        parts = [p for p in sku.load("boards", "qcm6490-flip")["part"] if p["kind"] != "fingerprint"]
        with self.assertRaisesRegex(sku.Bad, "keypad t9-fp-v1 has a fingerprint sensor, board qcm6490-flip no fingerprint part"):
            self.resolve("ref-flip-qcm6490-4g", boards={"part": parts})
        for at in ("power-key", "ok", "", 1):
            with self.subTest(at=at), self.assertRaisesRegex(sku.Bad, "is not one of ok-key"):
                self.resolve("ref-flip-qcm6490-4g", keypads={"fingerprint": at})
        r = self.resolve("qemu-t9", keypads={"fingerprint": "ok-key"})
        self.assertEqual(sku.sku_json(r)["fingerprint_at"], "ok-key")
        with self.assertRaisesRegex(sku.Bad, "no fingerprint part"):
            self.resolve("ref-t9-qcm6490-4g", keypads={"fingerprint": "ok-key"})

    # The OK key's sensor is the cap's surface: its sensing area inside the
    # cap, both given on a real board.
    def test_fingerprint_size(self):
        keypad = sku.resolve("ref-flip-qcm6490-4g")["keypad"]
        self.assertEqual((keypad["fingerprint_mm"], keypad["fingerprint_cap_mm"]), ([8.0, 8.0], [12.0, 12.0]))
        self.resolve("ref-flip-qcm6490-4g", keypads={"fingerprint_mm": [12, 12]})
        for overs, why in (
            ({"fingerprint_mm": None, "fingerprint_cap_mm": None}, "a fingerprint sensor without its size"),
            ({"fingerprint_cap_mm": None}, "fingerprint_cap_mm is \\[width, height\\] in mm"),
            ({"fingerprint_mm": None}, "fingerprint_mm is"),
            ({"fingerprint_mm": [8]}, "fingerprint_mm is"),
            ({"fingerprint_mm": [0, 8]}, "fingerprint_mm is"),
            ({"fingerprint_mm": [True, 8]}, "fingerprint_mm is"),
            ({"fingerprint_mm": "8x8"}, "fingerprint_mm is"),
            ({"fingerprint_cap_mm": [12, 12, 2]}, "fingerprint_cap_mm is"),
            ({"fingerprint_mm": [13, 8]}, "a 13x8 mm sensing area is larger than its 12.0x12.0 mm key cap"),
            ({"fingerprint_mm": [8, 12.5]}, "larger than its"),
            ({"fingerprint": None}, "fingerprint_mm and fingerprint_cap_mm without a fingerprint sensor"),
        ):
            with self.subTest(overs=overs), self.assertRaisesRegex(sku.Bad, why):
                self.resolve("ref-flip-qcm6490-4g", keypads=overs)
        self.resolve("qemu-t9", keypads={"fingerprint": "ok-key"})
        with self.assertRaisesRegex(sku.Bad, "without a fingerprint sensor"):
            self.resolve("ref-t9-qcm6490-4g", keypads={"fingerprint_mm": [8, 8], "fingerprint_cap_mm": [12, 12]})

    # WAKE_WIRING is every line the overlay makes wake the phone.
    def test_wake_wiring_is_the_overlays(self):
        for ident in ("ref-flip-qcm6490-4g", "ref-t9-qcm6490-4g", "kario-t9-sd662-2g"):
            r = sku.resolve(ident)
            w = r["board"]["wiring"]
            want = {(w[k].split()[0], int(w[k].split()[1])) for k in sku.WAKE_WIRING if k in w}
            got = {(ctl, pin) for _, ctl, pin in sku.dt_wake_lines(sku.dt_nodes(sku.overlay(r)))}
            self.assertEqual(got, want, ident)
        self.assertEqual(len(want), 1)

    # Against the kernel tree at hand: the candybars' first keypad pin.
    def test_wake_pins_in_the_kernel_tree(self):
        src = sku.kernel_src()
        if not src:
            self.skipTest("no kernel tree")
        board = kernel_tree_board("qcm6490-ref", src)
        if board is None:
            self.skipTest(f"no SC7280 tree in the kernel tree {src}")
        sku.check_wake("x", board, src)
        with self.assertRaisesRegex(sku.Bad, r"GPIO 64 of tlmm is not in sc7280_pdc_map"):
            sku.check_wake("x", dict(board, wiring=dict(board["wiring"], keypad_irq="tlmm 64 8")), src)
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(sku.main(["check"]), 0)
        self.assertIn(f"SKUs check out against the kernel tree {src}\n", out.getvalue())


# A kernel tree cut down to what the wake check reads: the reference
# boards' (their carriers', on the SoC's tree) and the 6T's SoC trees with
# their GPIO controllers, and the pinctrl drivers with the kernel's map
# entries around the pins used.
WAKE_TREE = {
    "arch/arm64/boot/dts/qcom/qcm6490-kario.dtsi": '#include "sc7280.dtsi"\n',
    "arch/arm64/boot/dts/qcom/qcm6490-kario-ref.dts": '#include "qcm6490-kario.dtsi"\n',
    "arch/arm64/boot/dts/qcom/qcm6490-kario-flip.dts": '#include "qcm6490-kario.dtsi"\n',
    "arch/arm64/boot/dts/qcom/sdm845.dtsi": """
        / {
        	soc@0 {
        		tlmm: pinctrl@3400000 {
        			compatible = "qcom,sdm845-pinctrl";
        			#gpio-cells = <2>;
        			wakeup-parent = <&pdc_intc>;
        		};
        	};
        };
        """,
    "arch/arm64/boot/dts/qcom/pm8998.dtsi": """
        / {
        	pmic@0 {
        		pm8998_gpios: gpio@c000 {
        			compatible = "qcom,pm8998-gpio", "qcom,spmi-gpio";
        		};
        	};
        };
        """,
    "arch/arm64/boot/dts/qcom/sdm845-oneplus-fajita.dts": """
        /dts-v1/;
        #include <dt-bindings/input/linux-event-codes.h>
        #include "sdm845.dtsi"
        #include "pm8998.dtsi"

        / {
        	alert-slider {
        		compatible = "gpio-keys";
        		label = "Alert slider";

        		switch-top {
        			label = "Silent";
        			gpios = <&tlmm 126 GPIO_ACTIVE_LOW>;@TOP@
        		};

        		switch-bottom {
        			label = "Ring";
        			gpios = <&tlmm 24 GPIO_ACTIVE_LOW>;
        		};
        	};

        	gpio-hall-sensor {
        		compatible = "gpio-keys";
        		label = "Hall effect sensor";

        		event-hall-sensor {
        			gpios = <&tlmm 124 GPIO_ACTIVE_LOW>;
        			wakeup-source;
        		};
        	};

        	gpio-keys {
        		compatible = "gpio-keys";
        		label = "Volume keys";

        		key-vol-up {
        			gpios = <&pm8998_gpios 6 GPIO_ACTIVE_LOW>; /* wakeup-source; */@VOL@
        		};
        	};
        };
        """,
    "drivers/pinctrl/qcom/pinctrl-sc7280.c": """
        static const struct msm_gpio_wakeirq_map sc7280_pdc_map[] = {
        	{ 63, 104 }, { 68, 127 }, { 77, 125 }, { 78, 105 }, { 90, 149 },
        };

        static const struct msm_pinctrl_soc_data sc7280_pinctrl = {
        	.wakeirq_map = sc7280_pdc_map,
        	.nwakeirq_map = ARRAY_SIZE(sc7280_pdc_map),
        };

        static const struct of_device_id sc7280_pinctrl_of_match[] = {
        	{ .compatible = "qcom,sc7280-pinctrl", },
        	{ },
        };
        """,
    "drivers/pinctrl/qcom/pinctrl-sdm845.c": """
        static const struct msm_gpio_wakeirq_map sdm845_pdc_map[] = {
        	{ 24, 37 }, { 52, 54 }, { 124, 99 }, { 125, 100 }, { 127, 102 },
        };

        static const struct msm_pinctrl_soc_data sdm845_pinctrl = {
        	.wakeirq_map = sdm845_pdc_map,
        	.nwakeirq_map = ARRAY_SIZE(sdm845_pdc_map),
        };

        static const struct msm_pinctrl_soc_data sdm845_acpi_pinctrl = {
        	.ngpios = 150,
        };

        static const struct of_device_id sdm845_pinctrl_of_match[] = {
        	{ .compatible = "qcom,sdm845-pinctrl", },
        	{ },
        };
        """,
    "drivers/pinctrl/qcom/pinctrl-spmi-gpio.c": """
        static const struct of_device_id pmic_gpio_of_match[] = {
        	{ .compatible = "qcom,pm8998-gpio", .data = (void *) 26 },
        	{ .compatible = "qcom,spmi-gpio" },
        	{ },
        };
        """,
}

# The flip's outer display's SPI controller and VCOM PWM with their
# compatibles as sc7280.dtsi and pm8350c.dtsi have them: a machine whose
# kernel's options are known (kario-bsp's kario-qcm6490) has their drivers
# checked by them (check_outer_kconfig).
WAKE_COMPATIBLES = {"spi10": "qcom,geni-spi", "pm8350c_pwm": "qcom,pm8350c-pwm"}


class WakeTest(unittest.TestCase):
    """The GPIOs that wake the phone (24-sku-framework.md §2): each in its
    SoC's wake map, read from the pinctrl driver of the kernel tree
    (WAKE_TREE here, PHONE_KERNEL_SRC)."""

    resolve = ReferenceTest.resolve

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.src = self.tmp.name
        boards = [sku.load("boards", b) for b in ("qcm6490-ref", "qcm6490-flip")]
        labels = set().union(*(sku.wiring_labels(b["wiring"]) | sku.firmware_labels(b) for b in boards)) - {"tlmm"}
        sc7280 = "".join(f"\t\t{l}: node{i} {{ " + (f'compatible = "{WAKE_COMPATIBLES[l]}"; ' if l in WAKE_COMPATIBLES else "")
                         + "};\n" for i, l in enumerate(sorted(labels)))
        self.put("arch/arm64/boot/dts/qcom/sc7280.dtsi", "/ {\n\tsoc@0 {\n\t\ttlmm: pinctrl@f100000 {\n"
                 '\t\t\tcompatible = "qcom,sc7280-pinctrl";\n\t\t\twakeup-parent = <&pdc>;\n\t\t};\n' + sc7280 + "\t};\n};\n")
        for path, text in WAKE_TREE.items():
            self.put(path, textwrap.dedent(text))
        self.fajita(top="", vol="")
        for b in boards + [sku.load("boards", "oneplus-fajita")]:
            for p in b["part"]:
                for d in sku.part_drivers(p):
                    os.makedirs(os.path.dirname(os.path.join(self.src, d)), exist_ok=True)
                    with open(os.path.join(self.src, d), "a") as f:
                        f.write(f'{{ .compatible = "{p["compatible"]}", }},\n')
        self.saved = os.environ.get("PHONE_KERNEL_SRC")
        os.environ["PHONE_KERNEL_SRC"] = self.src

    def tearDown(self):
        if self.saved is None:
            os.environ.pop("PHONE_KERNEL_SRC", None)
        else:
            os.environ["PHONE_KERNEL_SRC"] = self.saved
        self.tmp.cleanup()

    def put(self, path, text):
        path = os.path.join(self.src, path)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w") as f:
            f.write(text)

    def fajita(self, top, vol):
        """The 6T's tree, the slider's top position and the volume up key
        waking or not."""
        path = "arch/arm64/boot/dts/qcom/sdm845-oneplus-fajita.dts"
        self.put(path, textwrap.dedent(WAKE_TREE[path]).replace("@TOP@", top).replace("@VOL@", vol))

    # The candybars' keypad interrupt was GPIO 64, which SC7280's PDC does
    # not route: a key press would not have woken them from deep sleep.
    def test_the_candybars_old_pin(self):
        self.assertEqual(sku.kernel_src(), self.src)
        w = sku.load("boards", "qcm6490-ref")["wiring"]
        for ident in ("ref-t9-qcm6490-4g", "ref-qwerty-qcm6490-4g", "ref-flip-qcm6490-4g"):
            self.resolve(ident)
        self.resolve("ref-t9-qcm6490-4g", boards={"wiring": dict(w, keypad_irq="tlmm 0x4d 8")})
        for irq in ("tlmm 64 8", "tlmm 0x40 8"):
            with self.subTest(irq=irq), self.assertRaisesRegex(sku.Bad, re.escape(
                    "ref-t9-qcm6490-4g: board qcm6490-ref [wiring] keypad_irq: GPIO 64 of tlmm is not in sc7280_pdc_map "
                    "(drivers/pinctrl/qcom/pinctrl-sc7280.c), the GPIOs that can wake the SoC from deep sleep: "
                    "a key press would not wake the phone")):
                self.resolve("ref-t9-qcm6490-4g", boards={"wiring": dict(w, keypad_irq=irq)})
        fw = sku.load("boards", "qcm6490-flip")["wiring"]
        with self.assertRaisesRegex(sku.Bad, r"\[wiring\] lid_gpio: GPIO 64 of tlmm is not in sc7280_pdc_map .*: "
                                    "opening the lid would not wake the phone$"):
            self.resolve("ref-flip-qcm6490-4g", boards={"wiring": dict(fw, lid_gpio="tlmm 64 1")})

    # A whole phone's buttons and switches are its own tree's: the waking
    # keys of the gpio-keys devices its [input] names. The 6T's slider does
    # not wake it (no wakeup-source), and GPIO 126 is not in the map.
    def test_the_6t(self):
        self.resolve("oneplus-fajita-t9")
        self.fajita(top="\n\t\t\twakeup-source;", vol="")
        with self.assertRaisesRegex(sku.Bad, re.escape(
                "oneplus-fajita-t9: board oneplus-fajita [input] sound_switch: GPIO 126 of tlmm is not in sdm845_pdc_map "
                "(drivers/pinctrl/qcom/pinctrl-sdm845.c), the GPIOs that can wake the SoC from deep sleep: "
                "Alert slider (switch-top) would not wake the phone")):
            self.resolve("oneplus-fajita-t9")
        # A PMIC's GPIOs wake by the PMIC's interrupt: not checked.
        self.fajita(top="", vol="\n\t\t\twakeup-source;")
        self.resolve("oneplus-fajita-t9")
        # Its Hall sensor, were it the lid: GPIO 124 is in the map.
        inp = sku.load("boards", "oneplus-fajita")["input"]
        self.resolve("oneplus-fajita-t9", boards={"input": dict(inp, lid="Hall effect sensor")})

    # Without a kernel tree nothing is checked, and check says so.
    def test_without_a_kernel_tree(self):
        board = sku.load("boards", "qcm6490-ref")
        sku.check_wake("x", dict(board, wiring=dict(board["wiring"], keypad_irq="tlmm 64 8")), "")
        real, out = sku.kernel_src, io.StringIO()
        sku.kernel_src = lambda: None
        try:
            with contextlib.redirect_stdout(out):
                self.assertEqual(sku.main(["check"]), 0)
        finally:
            sku.kernel_src = real
        self.assertIn("; no kernel tree (PHONE_KERNEL_SRC): device tree labels, part drivers and wake GPIOs not checked",
                      out.getvalue())

    # A PHONE_KERNEL_SRC given that is no kernel tree (a typo, a tree not
    # fetched) is an error, not a run that skips the tree's checks; an
    # empty one is none given.
    def test_a_kernel_tree_given_is_one(self):
        for bad in (os.path.join(self.src, "nowhere"), os.path.join(self.src, "drivers")):
            os.environ["PHONE_KERNEL_SRC"] = bad
            why = f"PHONE_KERNEL_SRC={bad} is no kernel tree (no arch/arm64/boot/dts in it)"
            with self.subTest(bad=bad):
                with self.assertRaisesRegex(sku.Bad, "^" + re.escape(why) + "$"):
                    sku.kernel_src()
                with self.assertRaisesRegex(sku.Bad, re.escape(why)):
                    sku.check_parts("x", sku.load("boards", "qcm6490-ref"))
                out, err = io.StringIO(), io.StringIO()
                with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                    self.assertEqual(sku.main(["check"]), 1)
                self.assertEqual(err.getvalue(), f"sku: {why}\n")
                self.assertNotIn("check out", out.getvalue())
        os.environ["PHONE_KERNEL_SRC"] = ""
        self.assertNotEqual(sku.kernel_src(), "")

    # The checks read only what tools/kernel-src.py fetches of a kernel tree
    # (sku.kernel_paths()).
    def test_reads_only_the_kernel_paths(self):
        read = set()

        def noting(real):
            def f(path, *args, **kwargs):
                if isinstance(path, (str, os.PathLike)):
                    rel = os.path.relpath(os.fspath(path), self.src)
                    if rel != "." and not rel.startswith(".."):
                        read.add(rel)
                return real(path, *args, **kwargs)
            return f

        with mock.patch("builtins.open", noting(open)), mock.patch("os.walk", noting(os.walk)), \
                mock.patch("os.listdir", noting(os.listdir)), mock.patch("os.path.exists", noting(os.path.exists)), \
                mock.patch("os.path.isfile", noting(os.path.isfile)), mock.patch("os.path.isdir", noting(os.path.isdir)):
            for ident in ("ref-t9-qcm6490-4g", "ref-flip-qcm6490-4g", "oneplus-fajita-t9"):
                sku.resolve(ident)
        paths = sku.kernel_paths()
        self.assertEqual([r for r in sorted(read) if not any(r == p or r.startswith(p + "/") for p in paths)], [])
        for d in sku.KERNEL_DIRS:
            self.assertTrue(any(r.startswith(d + "/") for r in read), d)
        self.assertIn("drivers/media/i2c/imx258.c", read)

    # The driver of a controller's compatible and its map; a driver of two
    # SoCs has each one's map in the soc data its match entry names.
    def test_wake_map(self):
        self.assertEqual(sku.wake_map(self.src, ["qcom,sc7280-pinctrl"]),
                         ("drivers/pinctrl/qcom/pinctrl-sc7280.c", "sc7280_pdc_map", {63, 68, 77, 78, 90}))
        self.assertEqual(sku.wake_map(self.src, ["qcom,pm8998-gpio", "qcom,spmi-gpio"]),
                         ("drivers/pinctrl/qcom/pinctrl-spmi-gpio.c", None, None))
        self.assertIsNone(sku.wake_map(self.src, ["qcom,sc9999-pinctrl"]))
        self.put("drivers/pinctrl/qcom/pinctrl-two.c", textwrap.dedent("""
            static const struct msm_gpio_wakeirq_map one_pdc_map[] = {
            	{ 1, 10 }, { 2, 11 },
            };

            static const struct msm_gpio_wakeirq_map two_pdc_map[] = {
            	{3, 12},
            };

            static const struct msm_pinctrl_soc_data one_tlmm = {
            	.wakeirq_map = one_pdc_map,
            };

            static const struct msm_pinctrl_soc_data two_tlmm = {
            	.wakeirq_map = two_pdc_map,
            };

            static const struct of_device_id two_tlmm_of_match[] = {
            	{ .compatible = "qcom,one-tlmm", .data = &one_tlmm },
            	{ .compatible = "qcom,two-tlmm", .data = &two_tlmm },
            	{ .compatible = "qcom,which-tlmm" },
            };
            """))
        self.assertEqual(sku.wake_map(self.src, ["qcom,two-tlmm"])[1:], ("two_pdc_map", {3}))
        self.assertEqual(sku.wake_map(self.src, ["qcom,one-tlmm"])[1:], ("one_pdc_map", {1, 2}))
        with self.assertRaisesRegex(sku.Bad, "which of the wake maps one_pdc_map, two_pdc_map is qcom,which-tlmm's"):
            sku.wake_map(self.src, ["qcom,which-tlmm"])


class FirmwareTest(unittest.TestCase):
    """Where a board's coprocessors load their signed firmware from
    ([firmware], 24-sku-framework.md §8.1): the overlay points the nodes of
    the base tree at the board's directory, every node of it that names a
    file (the carriers' trees name the boards' own; the Fairphone 5's, its
    qcom/qcm6490/fairphone5/ ones)."""

    resolve = ReferenceTest.resolve
    setUp, tearDown, put, fajita = WakeTest.setUp, WakeTest.tearDown, WakeTest.put, WakeTest.fajita

    FILES = {"remoteproc_mpss": "modem.mbn", "remoteproc_adsp": "adsp.mbn", "remoteproc_cdsp": "cdsp.mbn",
             "remoteproc_wpss": "wpss.mbn", "gpu_zap_shader": "a660_zap.mbn", "ipa": "ipa_fws.mbn", "venus": "venus.mbn"}
    QCM6490 = ("ref-t9-qcm6490-4g", "ref-qwerty-qcm6490-4g", "ref-flip-qcm6490-4g")
    FP5 = "arch/arm64/boot/dts/qcom/qcm6490-fairphone-fp5.dts"
    CARRIER = "arch/arm64/boot/dts/qcom/qcm6490-kario.dtsi"

    def carrier(self, *labels):
        """The carriers' common tree, the boards' firmware-name on the
        nodes of labels, as kario-bsp's has them."""
        self.put(self.CARRIER, '#include "sc7280.dtsi"\n' + "".join(
            f'\n&{label} {{\n\tfirmware-name = "qcom/qcm6490/kario-ref/{self.FILES[label]}";\n'
            '\tstatus = "okay";\n};\n' for label in labels))

    def real_tree(self):
        """PHONE_KERNEL_SRC as the run has it, not the tree of setUp."""
        if self.saved is None:
            os.environ.pop("PHONE_KERNEL_SRC", None)
        else:
            os.environ["PHONE_KERNEL_SRC"] = self.saved

    def test_the_overlay(self):
        self.real_tree()
        for ident in self.QCM6490:
            r = sku.resolve(ident)
            self.assertEqual(r["board"]["firmware"]["dir"], "qcom/qcm6490/kario-ref")
            o = sku.overlay(r)
            for label, name in self.FILES.items():
                self.assertIn(f'\n&{label} {{\n\tfirmware-name = "qcom/qcm6490/kario-ref/{name}";\n}};\n', o)
            self.assertEqual(o.count("firmware-name"), len(self.FILES), ident)
            self.assertNotIn("fairphone5", o)
        for ident in sku.names("skus"):
            r = sku.resolve(ident)
            if "firmware" not in r["board"] and not sku.is_phone(r["board"]) and not r["board"].get("virtual"):
                self.assertNotIn("firmware-name", sku.overlay(r), ident)

    def test_bad_fields(self):
        fw = {"dir": "qcom/qcm6490/kario-ref", "files": self.FILES}
        self.resolve("ref-t9-qcm6490-4g", boards={"firmware": dict(fw, dir="qcom/qcm6490/kario-ref_v2.1")})
        for bad, why in (
                ("qcom/qcm6490", "is a table"),
                (dict(fw, path="x"), "unknown 'path'"),
                (dict(fw, dir="/lib/firmware/qcom"), "without a leading or trailing /"),
                (dict(fw, dir="qcom/qcm6490/"), "without a leading"),
                (dict(fw, dir="qcom/../etc"), "is a directory under /lib/firmware"),
                (dict(fw, dir="qcom//x"), "is a directory under"),
                (dict(fw, dir=""), "is a directory under"),
                ({"files": self.FILES}, "dir None is"),
                (dict(fw, files={}), "files is the file each node loads"),
                (dict(fw, files="modem.mbn"), "files is the file each node loads"),
                (dict(fw, files={"remoteproc-mpss": "modem.mbn"}), "'remoteproc-mpss' is not a device tree label"),
                (dict(fw, files={"&ipa": "ipa_fws.mbn"}), "is not a device tree label"),
                (dict(fw, files={"ipa": "../ipa_fws.mbn"}), "ipa = '../ipa_fws.mbn' is not the name of a file in dir"),
                (dict(fw, files={"ipa": "x/ipa_fws.mbn"}), "is not the name of a file"),
                (dict(fw, files={"ipa": ""}), "is not the name of a file"),
                (dict(fw, files={"ipa": 1}), "is not the name of a file"),
                (dict(fw, files={"remoteproc_adsp": "adsp.mbn", "remoteproc_cdsp": "adsp.mbn"}), "adsp.mbn for two nodes")):
            with self.subTest(bad=bad), self.assertRaisesRegex(
                    sku.Bad, r"^ref-t9-qcm6490-4g: board qcm6490-ref \[firmware\]: .*" + re.escape(why)):
                self.resolve("ref-t9-qcm6490-4g", boards={"firmware": bad})
        # A whole phone's tree names its own files; QEMU's board loads none.
        for ident, board in (("oneplus-fajita-t9", "oneplus-fajita"), ("qemu-t9", "qemuarm64")):
            with self.subTest(ident=ident), self.assertRaisesRegex(sku.Bad, re.escape(
                    f"{ident}: board {board} [firmware]: only a board whose tree the SKU's overlay goes onto")):
                self.resolve(ident, boards={"firmware": fw})

    # Against the kernel tree: each label is a node of the board's tree,
    # and each node there that names its firmware is in files.
    def test_the_base_tree(self):
        self.carrier(*self.FILES)
        for dtb in ("qcm6490-kario-ref.dtb", "qcm6490-kario-flip.dtb"):
            self.assertEqual(sku.dt_firmware(self.src, dtb),
                             {label: [f"qcom/qcm6490/kario-ref/{name}"] for label, name in self.FILES.items()}, dtb)
        for ident in self.QCM6490:
            self.resolve(ident)
        files = {k: v for k, v in self.FILES.items() if k != "venus"}
        with self.assertRaisesRegex(sku.Bad, re.escape(
                "ref-t9-qcm6490-4g: board qcm6490-ref [firmware]: qcm6490-kario-ref.dtb names the firmware of "
                "venus (qcom/qcm6490/kario-ref/venus.mbn); files has no file for it, so the overlay leaves it there")):
            self.resolve("ref-t9-qcm6490-4g", boards={"firmware": {"dir": "qcom/qcm6490/kario-ref", "files": files}})
        with self.assertRaisesRegex(sku.Bad, re.escape("ref-flip-qcm6490-4g: qcm6490-kario-flip.dtb has no remoteproc_lpass")):
            self.resolve("ref-flip-qcm6490-4g", boards={"firmware": {
                "dir": "qcom/qcm6490/kario-ref", "files": dict(self.FILES, remoteproc_lpass="lpass.mbn")}})

    # A node by its label, the label of the reference that sets it, or its
    # name; the board's dts over what it includes.
    def test_dt_firmware(self):
        self.put("arch/arm64/boot/dts/qcom/sc7280.dtsi", textwrap.dedent("""
            / {
            	soc@0 {
            		remoteproc_adsp: remoteproc@3700000 {
            			firmware-name = "qcom/sc7280/adsp.mbn";
            		};
            		wifi@17a10040 {
            			firmware-name = "a.mdt", "a.b00";
            		};
            	};
            };
            """))
        self.put(self.FP5, textwrap.dedent("""
            #include "sc7280.dtsi"

            &remoteproc_adsp {
            	firmware-name = "qcom/qcm6490/fairphone5/adsp.mbn"; // its own
            };

            / {
            	pil_x: pil {
            		/* firmware-name = "none"; */
            		firmware-name = "x.mbn";
            	};
            };
            """))
        self.assertEqual(sku.dt_firmware(self.src, "qcm6490-fairphone-fp5.dtb"), {
            "remoteproc_adsp": ["qcom/qcm6490/fairphone5/adsp.mbn"], "wifi@17a10040": ["a.mdt", "a.b00"],
            "pil_x": ["x.mbn"]})

    # The machine's kernel tree (make sku-check's, with kario-bsp's device
    # tree patches, or kario-qcm6490's kernel source as PHONE_KERNEL_SRC:
    # both have the carriers' trees): the nodes that name their firmware
    # are the board's, at the board's own paths.
    def test_the_kernels_tree(self):
        self.real_tree()
        src = sku.kernel_src()
        boards = [sku.load("boards", b) for b in ("qcm6490-ref", "qcm6490-flip")]
        if not src or any(sku.dt_files(src, b["dtb"], missing_ok=True) is None for b in boards):
            self.skipTest("no kernel tree with the carriers' trees (make sku-check's, or kario-qcm6490's kernel "
                          "source as PHONE_KERNEL_SRC)")
        for board in boards:
            self.assertFalse(sku.firmware_labels(board) - sku.dt_labels(src, board["dtb"]), board["id"])
            fw = board["firmware"]
            self.assertEqual(sku.dt_firmware(src, board["dtb"]),
                             {label: [f"{fw['dir']}/{name}"] for label, name in fw["files"].items()}, board["id"])
        for ident in self.QCM6490:
            sku.resolve(ident)


# A kernel tree's SoC zones as sc7280.dtsi writes them (a label on the
# thermal-zones node, trips under each zone), a PMIC's added through that
# label as pm7325.dtsi adds its own, and a board's thermistor in its dts.
THERMAL_TREE = {
    "arch/arm64/boot/dts/qcom/qcm6490-kario-ref.dts": """
        /dts-v1/;
        #include "soc.dtsi"
        #include "pmic.dtsi"

        / {
        	thermal-zones {
        		quiet-thermal {
        			thermal-sensors = <&adc_tm 3>;

        			trips {
        				trip-point0 {
        					temperature = <125000>;
        					hysteresis = <1000>;
        					type = "critical";
        				};
        			};
        		};
        	};
        };
        """,
    "arch/arm64/boot/dts/qcom/soc.dtsi": """
        / {
        	thermal_zones: thermal-zones {
        		cpu0-thermal {
        			polling-delay-passive = <250>;
        			thermal-sensors = <&tsens0 1>;

        			trips {
        				cpu0_alert0: trip-point0 {
        					temperature = <90000>;
        					hysteresis = <2000>;
        					type = "passive";
        				};

        				cpu0_crit: cpu-crit {
        					temperature = <110000>;
        					hysteresis = <0>;
        					type = "critical";
        				};
        			};
        		};

        		gpuss0-thermal {
        			thermal-sensors = <&tsens1 1>;

        			trips {
        				gpuss0_alert0: trip-point0 {
        					temperature = <95000>;
        					hysteresis = <2000>;
        					type = "passive";
        				};

        				gpuss0-crit {
        					temperature = <110000>;
        					hysteresis = <0>;
        					type = "critical";
        				};
        			};
        		};
        	};
        };
        """,
    "arch/arm64/boot/dts/qcom/pmic.dtsi": """
        &thermal_zones {
        	pm7325_thermal: pm7325-thermal {
        		thermal-sensors = <&pm7325_temp_alarm>;

        		trips {
        			pm7325_trip0: trip0 {
        				temperature = <95000>;
        				hysteresis = <0>;
        				type = "passive";
        			};

        			pm7325_crit: pm7325-crit {
        				temperature = <115000>;
        				hysteresis = <0>;
        				type = "critical";
        			};
        		};
        	};
        };
        """,
}


class ThermalTest(unittest.TestCase):
    """The board's thermal zones as the Shell counts them ([thermal],
    28-battery.md §12): the table's checks, against the board's tree where
    the kernel tree has it, sku.json's "thermal", and the QCM6490 boards'
    tables."""

    resolve = ReferenceTest.resolve
    REF = ("ref-t9-qcm6490-4g", "ref-qwerty-qcm6490-4g", "ref-flip-qcm6490-4g")
    ZONES = {"cpu*-thermal": "cpu", "gpuss*-thermal": "gpu", "qcom-battmgr-bat": "battery"}

    def board(self, thermal):
        """The candybars' board with thermal as its [thermal], None for none."""
        b = {k: v for k, v in sku.load("boards", "qcm6490-ref").items() if k != "thermal"}
        return b if thermal is None else dict(b, thermal=thermal)

    def tree(self, files):
        """A kernel tree of files (path: text) for the test's time."""
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        for path, text in files.items():
            os.makedirs(os.path.dirname(os.path.join(tmp.name, path)), exist_ok=True)
            with open(os.path.join(tmp.name, path), "w") as f:
                f.write(textwrap.dedent(text))
        return tmp.name

    # Without [thermal] a board's sku.json has no "thermal": the Shell goes
    # by the zones' names at its own limits, as before. The 6T's zones are
    # sorted right by their names (shell TestThermalKind), so it has none.
    def test_without_a_table(self):
        for ident in ("oneplus-fajita-t9", "oneplus-enchilada-t9", "qemu-t9", "kario-t9-sd460-2g"):
            self.assertNotIn("thermal", sku.sku_json(sku.resolve(ident)), ident)
        self.assertNotIn("thermal", sku.load("boards", "oneplus-fajita"))
        sku.check_thermal("x", self.board(None), src="")

    # The reference phones' [thermal] as gen writes it into sku.json, where
    # the Shell reads it at start: SC7280's cores and CPU subsystem, its
    # GPU and the ADSP's battery, the cores' and the GPU's limits.
    def test_the_reference_boards(self):
        want = {"zones": self.ZONES, "limits": {"cpu": [80, 90, 105], "gpu": [80, 90, 105]}}
        for ident in self.REF:
            j = sku.sku_json(sku.resolve(ident))
            self.assertEqual(j["thermal"], want, ident)
            self.assertEqual(list(j["thermal"]["zones"]), sorted(want["zones"]), ident)
        zones = sku.load("boards", "qcm6490-flip")["thermal"]["zones"]
        self.assertEqual(zones, self.ZONES)
        for typ, kind in {"cpu0-thermal": "cpu", "cpu11-thermal": "cpu", "cpuss1-thermal": "cpu", "gpuss0-thermal": "gpu",
                          "qcom-battmgr-bat": "battery", "pm7325-thermal": None, "mdmss0-thermal": None,
                          "nspss0-thermal": None, "qcom-battmgr-usb": None}.items():
            self.assertEqual(sku.thermal_kind(zones, typ), kind, typ)
        for name in ("qcm6490-ref", "qcm6490-flip"):
            board = sku.load("boards", name)
            self.assertTrue({"thermal.zones", "thermal.cpu", "thermal.gpu"} <= set(board["unverified"]), name)

    # gen writes the table into the sku.json the image installs.
    def test_gen(self):
        saved = sku.SIMS, sku.OUT, sku.STALE
        with tempfile.TemporaryDirectory() as d:
            sku.SIMS = os.path.join(d, "skus.json")
            sku.OUT, sku.STALE = os.path.join(d, "out"), (os.path.join(d, "files"), os.path.join(d, "sku.yml"))
            work = os.path.join(d, "work")
            try:
                with contextlib.redirect_stdout(io.StringIO()):
                    self.assertEqual(sku.main(["gen", "ref-flip-qcm6490-4g", "--work", work]), 0)
                    got = json.loads(read(work, sku.WORK_FILES, "sku.json"))
                    self.assertEqual(sku.main(["gen", "oneplus-fajita-t9", "--work", work]), 0)
                    fajita = json.loads(read(work, sku.WORK_FILES, "sku.json"))
            finally:
                sku.SIMS, sku.OUT, sku.STALE = saved
        self.assertEqual(got["thermal"]["zones"], self.ZONES)
        self.assertEqual(got["thermal"]["limits"], {"cpu": [80, 90, 105], "gpu": [80, 90, 105]})
        self.assertNotIn("thermal", fajita)

    # A board's [thermal] passes resolve's checks only when the Shell can
    # hold to it (shell's SKUThermal.check refuses the same in sku.json).
    def test_refused(self):
        sku.check_thermal("x", self.board({"zones": {"quiet-thermal": "skin", "pm*-thermal": "ignore", "bq27???-0": "battery"},
                                           "skin": [-40, 0, 150], "cpu": [70.5, 80, 95.5]}), src="")
        sku.check_thermal("x", self.board({"gpu": [70, 80, 95]}), src="")
        rising = "is not [warm, hot, critical] degrees, rising, within -40..150"
        for thermal, why in (
                (["cpu0-thermal"], "x: board qcm6490-ref: thermal is a table"),
                ({}, "[thermal]: says nothing"),
                ({"zones": {}}, "[thermal]: says nothing"),
                ({"zones": ["cpu0-thermal"]}, "[thermal]: zones is a table of zone types"),
                ({"fan": [1, 2, 3]}, "[thermal]: unknown 'fan' (zones, or a kind's limits: cpu, gpu, battery, skin)"),
                ({"ignore": [1, 2, 3]}, "[thermal]: unknown 'ignore'"),
                ({"zones": {"cpu[0-3]-thermal": "cpu"}}, "[thermal]: zone 'cpu[0-3]-thermal' is not a zone's type or a glob"),
                ({"zones": {"": "cpu"}}, "[thermal]: zone '' is not"),
                ({"zones": {"cpu0 thermal": "cpu"}}, "[thermal]: zone 'cpu0 thermal' is not"),
                ({"zones": {"camera-front-thermal": "skin"}},
                 "[thermal]: zone camera-front-thermal: longer than the 19 characters the kernel keeps of a type"),
                ({"zones": {"quiet-thermal": "case"}}, "[thermal]: zone quiet-thermal: kind 'case' is not cpu, gpu, battery, skin or ignore"),
                ({"zones": {"quiet-thermal": "Skin"}}, "kind 'Skin' is not"),
                ({"cpu": [90, 80, 105]}, f"[thermal]: cpu = [90, 80, 105] {rising}"),
                ({"gpu": [80, 80, 105]}, f"gpu = [80, 80, 105] {rising}"),
                ({"cpu": [80, 90]}, f"cpu = [80, 90] {rising}"),
                ({"cpu": [80, 90, 105, 110]}, "cpu = [80, 90, 105, 110] is not"),
                ({"skin": [40, 44, 151]}, "skin = [40, 44, 151] is not"),
                ({"battery": [-41, 47, 60]}, "battery = [-41, 47, 60] is not"),
                ({"gpu": [80, 90, True]}, "gpu = [80, 90, True] is not"),
                ({"gpu": [80, "90", 105]}, "gpu = [80, '90', 105] is not"),
                ({"gpu": "80/90/105"}, "gpu = '80/90/105' is not"),
                ({"cpu": [float("nan"), 90, 105]}, "cpu = [nan, 90, 105] is not"),
        ):
            with self.subTest(thermal=thermal), self.assertRaisesRegex(sku.Bad, re.escape(why)):
                sku.check_thermal("x", self.board(thermal), src="")
        with self.assertRaisesRegex(sku.Bad, re.escape(
                "ref-t9-qcm6490-4g: board qcm6490-ref [thermal]: zone cpu0-thermal: kind 'case' is not")):
            self.resolve("ref-t9-qcm6490-4g", boards={"thermal": {"zones": {"cpu0-thermal": "case"}}})

    # Where the order of [thermal]'s zones matters: an exact type before a
    # glob, a longer glob before a shorter, then by their text (shell
    # globBefore: one type, one kind, whichever order TOML gives them).
    def test_which_zone_names_a_type(self):
        zones = {"cpu*": "skin", "cpuss*-thermal": "ignore", "cpuss1-thermal": "cpu", "c?u0-thermal": "gpu", "cpu?-thermal": "battery"}
        for typ, kind in {"cpuss1-thermal": "cpu", "cpuss0-thermal": "ignore", "cpu12-thermal": "skin",
                          "cpu0-thermal": "gpu", "cpu1-thermal": "battery", "gpu0-thermal": None}.items():
            self.assertEqual(sku.thermal_kind(zones, typ), kind, typ)
            self.assertEqual(sku.thermal_kind(dict(reversed(zones.items())), typ), kind, typ)

    # With the board's tree in the kernel tree: a device tree zone the
    # table names is one of the tree's (a PMIC's added through the
    # thermal-zones label too), a power supply's name is not looked for,
    # and a kind's critical limit sits under the critical trip of each
    # zone the table gives that kind. No tree, or one without zones: not
    # checked.
    def test_against_the_tree(self):
        src = self.tree(THERMAL_TREE)
        dtb = "qcm6490-kario-ref.dtb"
        self.assertEqual(sku.dt_thermal_zones(src, dtb), {"cpu0-thermal": [110], "gpuss0-thermal": [110],
                                                          "pm7325-thermal": [115], "quiet-thermal": [125]})
        ok = {"zones": dict(self.ZONES, **{"quiet-thermal": "skin", "pm7325-thermal": "ignore", "quiet": "skin"}),
              "cpu": [80, 90, 105], "gpu": [80, 90, 109.5]}
        sku.check_thermal("x", self.board(ok), src)
        sku.check_thermal("x", self.board({"zones": {"cpu*-thermal": "ignore"}, "cpu": [90, 100, 120]}), src)
        sku.check_thermal("x", self.board({"cpu": [90, 100, 120]}), src)
        known = "(cpu0-thermal, gpuss0-thermal, pm7325-thermal, quiet-thermal)"
        for thermal, why in (
                ({"zones": {"skin-thermal": "skin"}}, f"zone skin-thermal is none of {dtb}'s thermal zones {known}"),
                ({"zones": {"mdmss*-thermal": "ignore"}}, f"zone mdmss*-thermal is none of {dtb}'s thermal zones"),
                ({"zones": {"cpu*-thermal": "cpu"}, "cpu": [90, 100, 110]},
                 f"cpu's critical limit 110 is not under {dtb}'s critical trip of cpu0-thermal (110 degrees): "
                 "the kernel would power the phone off before the Shell"),
                ({"zones": {"quiet-thermal": "cpu"}, "cpu": [80, 90, 130]},
                 f"cpu's critical limit 130 is not under {dtb}'s critical trip of quiet-thermal (125 degrees)"),
                ({"zones": {"pm7325-thermal": "gpu"}, "gpu": [100, 110, 115]},
                 f"gpu's critical limit 115 is not under {dtb}'s critical trip of pm7325-thermal (115 degrees)"),
        ):
            with self.subTest(thermal=thermal), self.assertRaisesRegex(sku.Bad, re.escape(f"x: board qcm6490-ref [thermal]: {why}")):
                sku.check_thermal("x", self.board(thermal), src)
        bad = self.board({"zones": {"skin-thermal": "skin"}})
        sku.check_thermal("x", bad, src="")
        sku.check_thermal("x", bad, self.tree({"arch/arm64/boot/dts/qcom/qcm6490-kario-ref.dts": "/dts-v1/;\n/ {\n};\n"}))
        sku.check_thermal("x", dict(bad, dtb="qcm6490-none.dtb"), src)

    # The kernel tree's own (make sku-check's, with kario-bsp's carriers;
    # else the Fairphone 5's on the same sc7280.dtsi): the boards' globs
    # take SC7280's twelve cores, its CPU subsystem and its GPU, under
    # their critical trips at 110; pm7325.dtsi's zone comes through the
    # thermal-zones label; the carriers' own trees have no skin sensor.
    def test_the_kernel_trees_zones(self):
        src = sku.kernel_src()
        boards = [kernel_tree_board(b, src) for b in ("qcm6490-ref", "qcm6490-flip")]
        if None in boards:
            self.skipTest("no kernel tree with an SC7280 board's tree")
        cpus = sorted([f"cpu{i}-thermal" for i in range(12)] + ["cpuss0-thermal", "cpuss1-thermal"])
        for board in boards:
            with self.subTest(dtb=board["dtb"]):
                tree = sku.dt_thermal_zones(src, board["dtb"])
                zones = board["thermal"]["zones"]
                self.assertEqual(sorted(z for z in tree if sku.thermal_kind(zones, z) == "cpu"), cpus)
                self.assertEqual(sorted(z for z in tree if sku.thermal_kind(zones, z) == "gpu"), ["gpuss0-thermal", "gpuss1-thermal"])
                for z in cpus + ["gpuss0-thermal", "gpuss1-thermal"]:
                    self.assertEqual(tree[z], [110], z)
                self.assertIn("pm7325-thermal", tree)
                if board["dtb"] != FP5_DTB:
                    self.assertEqual([z for z in tree if "skin" in z], [])
                sku.check_thermal("x", board, src)
                with self.assertRaisesRegex(sku.Bad, re.escape("critical trip of cpu0-thermal (110 degrees)")):
                    sku.check_thermal("x", dict(board, thermal=dict(board["thermal"], cpu=[80, 90, 110])), src)

    # The kinds, the limits and their range, and the form of a type are
    # the Shell's (shell/thermal.go), and sku.json's "thermal" is
    # shell.SKU's Thermal.
    def test_as_the_shell(self):
        go = read(sku.FW, "shell", "thermal.go")
        consts = dict(re.findall(r'^\tthermal(\w+)\s+= "(\w+)"$', go, re.M))
        self.assertEqual(tuple(consts[k] for k in ("CPU", "GPU", "Battery", "Skin")), sku.THERMAL_KINDS)
        self.assertEqual(consts["Ignore"], sku.THERMAL_IGNORE)
        limits = {consts[k]: tuple(int(x) for x in v.split(", "))
                  for k, v in re.findall(r"^\tthermal(\w+):\s+\{([\d, ]+)\},$", go, re.M)}
        self.assertEqual(limits, sku.THERMAL_LIMITS)
        lo, hi = (float(re.search(rf"^\t{k}\s+= (-?[\d.]+)", go, re.M)[1]) for k in ("thermalMinC", "thermalMaxC"))
        self.assertEqual((lo, hi), sku.THERMAL_RANGE)
        self.assertIn(f"regexp.MustCompile(`^{sku.THERMAL_ZONE.pattern}$`)", go)
        self.assertIn('Zones  map[string]string    `json:"zones,omitempty"`', go)
        self.assertIn('Limits map[string][]float64 `json:"limits,omitempty"`', go)
        self.assertIn('Thermal SKUThermal `json:"thermal,omitzero"`', read(sku.FW, "shell", "sku.go"))


class SKUPathTest(unittest.TestCase):
    """KARIO_SKU_PATH (24-sku-framework.md §8.7.1): a private repository's
    SKU tree, which builds use and this tree's git-tracked files never name."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = os.path.join(self.tmp.name, "sku")
        for kind in ("boards", "skus", "products"):
            os.makedirs(os.path.join(self.dir, kind))
        board = read(sku.SKUS, "boards", "qcm6490-ref.toml")
        board = board.replace('id = "qcm6490-ref"', 'id = "secret-board"')
        board = board.replace('machine = "kario-qcm6490"', 'machine = "secret-machine"')
        board = re.sub(r'(?m)^dtb = ".*"$', 'dtb = "qcm6490-secret.dtb"', board)
        self.put("boards", "secret-board", board)
        self.put("products", "secret", 'id = "secret"\nname = "Secret product"\n')
        s = read(sku.SKUS, "skus", "ref-qwerty-qcm6490-4g.toml")
        s = s.replace('id = "ref-qwerty-qcm6490-4g"', 'id = "secret-qwerty"')
        s = s.replace('board = "qcm6490-ref"', 'board = "secret-board"').replace('product = "ref"', 'product = "secret"')
        self.put("skus", "secret-qwerty", s)
        os.environ[sku.SKU_PATH] = self.dir

    def tearDown(self):
        os.environ.pop(sku.SKU_PATH, None)
        self.tmp.cleanup()

    def put(self, kind, ident, text):
        with open(os.path.join(self.dir, kind, ident + ".toml"), "w") as f:
            f.write(text)

    def test_a_private_sku_resolves(self):
        self.assertIn("secret-qwerty", sku.names("skus"))
        self.assertNotIn("secret-qwerty", sku.names("skus", own=True))
        self.assertIn("ref-qwerty-qcm6490-4g", sku.names("skus"))
        r = sku.resolve("secret-qwerty")
        self.assertEqual((r["board"]["id"], r["product"]["id"], r["display"]["id"]), ("secret-board", "secret", "dmt028"))
        self.assertIn('MACHINE = "secret-machine"\n', sku.conf(r))
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(sku.main(["check"]), 0)
            self.assertEqual(sku.main(["list"]), 0)
        self.assertIn("secret-qwerty", out.getvalue())

    # The table git tracks is this tree's alone; the files gen writes are
    # in the build's work directory, their copy here ignored by git.
    def test_never_in_this_trees_tracked_files(self):
        self.assertEqual(read(sku.SIMS), sku.sims_json())
        self.assertNotIn("secret", sku.sims_json())
        saved = sku.SIMS, sku.OUT, sku.STALE
        with tempfile.TemporaryDirectory() as d:
            sku.SIMS = os.path.join(d, "skus.json")
            sku.OUT, sku.STALE = os.path.join(d, "out"), (os.path.join(d, "files"), os.path.join(d, "sku.yml"))
            work = os.path.join(d, "work")
            try:
                with contextlib.redirect_stdout(io.StringIO()):
                    self.assertEqual(sku.main(["sims"]), 0)
                    self.assertEqual(sku.main(["gen", "secret-qwerty", "--work", work]), 0)
            finally:
                sku.SIMS, sku.OUT, sku.STALE = saved
            self.assertEqual(read(d, "skus.json"), read(sku.SIMS))
            self.assertIn('"id": "secret-qwerty"', read(work, sku.WORK_FILES, "sku.json"))
            self.assertIn('MACHINE = "secret-machine"\n', read(work, sku.WORK_CONF))
            self.assertEqual(read(d, "out", "secret-qwerty", "sku.conf"), read(work, sku.WORK_CONF))
        ignored = [os.path.join(sku.OUT, "secret-qwerty", "sku.json"), os.path.join(sku.OUT, "secret-qwerty", "sku.conf")]
        res = subprocess.run(["git", "check-ignore", "--no-index", *ignored], cwd=sku.FW, capture_output=True, text=True)
        self.assertEqual(sorted(res.stdout.split()), sorted(ignored))
        res = subprocess.run(["git", "check-ignore", "--no-index", "-q", sku.SIMS], cwd=sku.FW)
        self.assertEqual(res.returncode, 1, "skus.json is tracked")

    def test_refused(self):
        self.put("boards", "qcm6490-ref", 'id = "qcm6490-ref"\n')
        with self.assertRaisesRegex(sku.Bad, "board 'qcm6490-ref' is in sku/boards/qcm6490-ref.toml and "):
            sku.load("boards", "qcm6490-ref")
        os.remove(os.path.join(self.dir, "boards", "qcm6490-ref.toml"))
        with open(os.path.join(self.dir, "keys.toml"), "w") as f:
            f.write("[keys]\n")
        with self.assertRaisesRegex(sku.Bad, "keys.toml: the key names are this tree's"):
            sku.names("skus")
        os.remove(os.path.join(self.dir, "keys.toml"))
        for path, why in ((os.path.join(self.tmp.name, "none"), "is no directory"),
                          (sku.SKUS, "is there twice"), (f"{self.dir}:{self.dir}", "is there twice")):
            os.environ[sku.SKU_PATH] = path
            with self.subTest(path=path), self.assertRaisesRegex(sku.Bad, why):
                sku.names("skus")
        os.environ[sku.SKU_PATH] = f":{self.dir}:"
        self.assertIn("secret-qwerty", sku.names("skus"))
        os.environ.pop(sku.SKU_PATH)
        with self.assertRaisesRegex(sku.Bad, r"no sku 'secret-qwerty' \(sku/skus/secret-qwerty.toml\)"):
            sku.resolve("secret-qwerty")

    # A board's tree the kernel source lacks: an error for this layer's
    # machine, left to the build for another layer's (which adds the tree).
    def test_a_tree_another_layer_adds(self):
        with tempfile.TemporaryDirectory() as src:
            os.makedirs(os.path.join(src, "arch", "arm64", "boot", "dts", "qcom"))
            self.assertIsNone(sku.dt_labels(src, "qcm6490-secret.dtb", missing_ok=True))
            with self.assertRaisesRegex(sku.Bad, "no such tree"):
                sku.dt_labels(src, "qcm6490-secret.dtb")
            saved = os.environ.get("PHONE_KERNEL_SRC")
            os.environ["PHONE_KERNEL_SRC"] = src
            real, machine = sku.load, {}

            def patched(kind, name):
                data = real(kind, name)
                if kind != "boards":
                    return data
                return {**{k: v for k, v in data.items() if k != "part"}, **machine}
            sku.load = patched
            try:
                sku.resolve("secret-qwerty")
                machine["machine"] = "kario-qcom"
                with self.assertRaisesRegex(sku.Bad, "qcm6490-secret.dtb: no such tree"):
                    sku.resolve("secret-qwerty")
            finally:
                sku.load = real
                if saved is None:
                    os.environ.pop("PHONE_KERNEL_SRC")
                else:
                    os.environ["PHONE_KERNEL_SRC"] = saved

    # A board that is not a whole phone has only its switches in [input].
    def test_input_of_a_board(self):
        board = sku.load("boards", "secret-board")
        sku.check_input_devices("x", dict(board, input={"sound_switch": "Mute switch", "lid": "Lid"}))
        with self.assertRaisesRegex(sku.Bad, "'buttons': a board that is not a whole phone"):
            sku.check_input_devices("x", dict(board, input={"buttons": ["Volume keys"]}))


class BSPLayersTest(unittest.TestCase):
    """KARIO_BSP_LAYERS (24-sku-framework.md §8.7.3): the machine files of
    BSP layers in other repositories, checked as this layer's are; a
    machine kario's kas files build is never left unchecked."""

    def setUp(self):
        self.saved = os.environ[sku.BSP_LAYERS]
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.addCleanup(sku.provided.cache_clear)

    def tearDown(self):
        os.environ[sku.BSP_LAYERS] = self.saved

    def layer(self, name, files):
        d = os.path.join(self.tmp.name, name)
        for rel, text in {"conf/layer.conf": 'BBFILE_COLLECTIONS += "x"\n', **files}.items():
            os.makedirs(os.path.dirname(os.path.join(d, rel)), exist_ok=True)
            with open(os.path.join(d, rel), "w") as f:
                f.write(text)
        return d

    def test_the_6t_machine_is_a_bsp_layers(self):
        board = sku.load("boards", "oneplus-fajita")
        path, _ = sku.machine_conf(board)
        self.assertTrue(any(path.startswith(l + os.sep) for l in sku.bsp_layers()), path)
        self.assertIsNone(sku.machine_conf(board, own=True))
        machines = sku.checked_machines()
        self.assertEqual(machines["oneplus-fajita"], path)
        self.assertEqual(machines["kario-qcom"], os.path.join(sku.LAYER, "conf", "machine", "kario-qcom.conf"))
        self.assertEqual(sku.kas_machines()["oneplus-fajita"], os.path.join(sku.KAS_DIR, "phone-fajita.yml"))
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(sku.main(["check"]), 0)
        self.assertRegex(out.getvalue(), r"machine files checked .*oneplus-fajita \(\S+meta-kario-sdm845/conf/machine/oneplus-fajita.conf "
                                         r"with yocto/meta-phone/conf/machine/include/tune-kryo385.inc\)")
        # The reference phones' machine is in the kario-bsp kario pins
        # (pin-21a0a4f on): checked as the 6T's, the flip's outer display too.
        self.assertRegex(out.getvalue(), r"machine files checked \([^)]*\): kario-qcm6490 "
                                         r"\(\S+meta-kario-qcm6490/conf/machine/kario-qcm6490.conf\), ")
        self.assertRegex(out.getvalue(), r"\nouter displays checked in their machine's kernel \(built in or a module\): "
                                         r"ref-flip-qcm6490-4g \(ls013b7dh05: CONFIG_TINYDRM_SHARP_MEMORY=[ym] in \S+\)\n")
        # The checks run on the BSP layer's file.
        with self.assertRaisesRegex(sku.Bad, r"meta-kario-sdm845/conf/machine/oneplus-fajita.conf has PHONE_AUDIO_PCM = 'plughw:0,2'"):
            sku.check_audio("x", {**board, "audio": {**board["audio"], "pcm": "plughw:0,0"}})
        self.assertEqual(sku.machine_kconfig(board)["CONFIG_RMI4_F12"], "y")
        self.assertEqual(sku.generic_machines(), ["kario-qcom", "qemuarm64"])

    # meta-phone gives the kernel's test drivers to the emulator alone
    # (24-sku-framework.md §8.10.2); the 6T's kernel recipe adds them
    # itself: vivid, the camera its mediad falls back to (47-6t-checklist-part1.md
    # §14.35), and the virtio sound card it has always had.
    def test_the_6t_keeps_vivid_and_virtio_sound(self):
        have = sku.machine_kconfig(sku.load("boards", "oneplus-fajita"))
        for opt in ("CONFIG_MEDIA_TEST_SUPPORT", "CONFIG_V4L_TEST_DRIVERS", "CONFIG_VIDEO_VIVID", "CONFIG_SND_VIRTIO"):
            self.assertEqual(have.get(opt), "y", opt)

    # Without kario-bsp's layers, the 6T's checks would not run: refused.
    def test_a_machine_built_and_not_given_is_refused(self):
        os.environ[sku.BSP_LAYERS] = ""
        with self.assertRaisesRegex(sku.Bad, r"board oneplus-fajita: machine oneplus-fajita \(yocto/kas/phone-fajita.yml\) is in no layer given"):
            sku.checked_machines()
        err = io.StringIO()
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(err):
            self.assertEqual(sku.main(["check"]), 1)
        self.assertIn(sku.BSP_LAYERS, err.getvalue())
        with self.assertRaisesRegex(sku.Bad, "machine oneplus-fajita .* is in no layer given"):
            sku.gen("oneplus-fajita-t9", os.path.join(self.tmp.name, "work"))
        self.assertIsNone(sku.given_machine(sku.load("boards", "qemuarm64")))

    # A SKU's files never depend on whether kario-bsp was fetched before
    # (24-sku-framework.md §8.7.1). A board whose machine is kario-bsp's
    # (bsp_kas: one of this tree's boards builds it with a kas file pinning
    # kario-bsp, and it is not this layer's) is refused without its layers,
    # as the 6T's always was: the reference phones' too, though no kas file
    # names kario-qcm6490. Every other SKU gens the same files either way;
    # a product's board with a machine of its own is the product's to give
    # (SKUPathTest's). Before, ref-t9 gen'd without them, a boardprobe.json
    # without its UCM profile's controls.
    def test_files_never_depend_on_kario_bsp(self):
        bsp = {"oneplus-fajita-t9": "phone-fajita.yml", "ref-flip-qcm6490-4g": "phone-qcm6490.yml",
               "ref-qwerty-qcm6490-4g": "phone-qcm6490.yml", "ref-t9-qcm6490-4g": "phone-qcm6490.yml"}
        os.environ[sku.BSP_LAYERS] = ""
        for ident, kas in bsp.items():
            with self.subTest(ident=ident), self.assertRaisesRegex(
                    sku.Bad, rf"machine \S+ \(yocto/kas/{re.escape(kas)}\) is in no layer given, .*make bsp-fetch, "
                             "which make sku-gen runs first"):
                files, _ = generated(ident)
                self.fail(f"gen wrote {ident}'s files without kario-bsp's layers, boardprobe.json's audio "
                          f"{json.loads(files['boardprobe.json']).get('audio')}")
        err = io.StringIO()
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(err):
            self.assertEqual(sku.main(["boardprobe", "ref-t9-qcm6490-4g"]), 1)
        self.assertIn("make bsp-fetch", err.getvalue())
        without = {s: generated(s) for s in sku.names("skus") if s not in bsp and "machine" in sku.resolve(s)["board"]}
        self.assertLessEqual({"qemu-t9", "qemu-flip", "kario-t9-sd662-2g"}, set(without))
        os.environ[sku.BSP_LAYERS] = self.saved
        for ident, files in without.items():
            with self.subTest(ident=ident):
                self.assertEqual(generated(ident), files)
        ref = json.loads(generated("ref-t9-qcm6490-4g")[0]["boardprobe.json"])
        self.assertEqual(ref, json.loads(read(sku.FW, "boardprobe", "testdata", "ref-t9-qcm6490-4g.json")))
        self.assertIn("RX_CODEC_DMA_RX_0 Voice Mixer VoiceMMode1", ref["audio"]["controls"])
        for ident in list(bsp) + list(without):
            path = sku.bsp_kas(sku.resolve(ident)["board"])
            self.assertEqual(path and os.path.basename(path), bsp.get(ident), ident)
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                self.assertEqual(sku.main(["bsp", ident]), 0)
            self.assertEqual(out.getvalue(), f"yocto/kas/{bsp[ident]}\n" if ident in bsp else "", ident)
        board = sku.load("boards", "qcm6490-ref")
        self.assertEqual(sku.bsp_kas(dict(board, id="private")), os.path.join(sku.KAS_DIR, "phone-qcm6490.yml"))
        self.assertIsNone(sku.bsp_kas(dict(board, id="private", machine="private-machine")))

    # make sku-gen, and so make yocto-build, fetches kario-bsp first for a
    # SKU whose machine is kario-bsp's, as make sku does, and for no other
    # SKU; with KARIO_BSP, a checkout taken as it is, it fetches nothing.
    # Before, only where gen refused, which it did not for ref-t9.
    def test_sku_gen_fetches_kario_bsp_first(self):
        env = {k: v for k, v in os.environ.items() if k not in (
            "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES", "KASFILE", "KASEXTRA", "KARIO_BSP", "OTAKEYS", "SKU",
            "SKUYML", "SRC", "WORK", "VERSION", "VERSIONYML")}
        fetch, given = r"python3 scripts/kario-bsp\.py fetch \S+/build/kario-bsp", r"python3 scripts/kario-bsp\.py layers /b > /dev/null"
        for target, ident, args, first in (("sku-gen", "ref-t9-qcm6490-4g", (), fetch), ("yocto-build", "ref-flip-qcm6490-4g", (), fetch),
                                           ("sku-gen", "oneplus-fajita-t9", (), fetch), ("sku-gen", "ref-t9-qcm6490-4g", ("KARIO_BSP=/b",), given),
                                           ("sku-gen", "qemu-t9", (), None), ("yocto-build", "qemu-flip", (), None),
                                           ("sku-gen", "kario-t9-sd662-2g", (), None)):
            with self.subTest(target=target, ident=ident, args=args):
                r = subprocess.run(["make", "-n", "--no-print-directory", "-C", sku.FW, target, "KAS=kas-container",
                                    "WORK=/w", f"SKU={ident}", *args], capture_output=True, text=True, env=env, timeout=300)
                self.assertEqual(r.returncode, 0, r.stderr)
                lines = r.stdout.splitlines()
                gens = [i for i, line in enumerate(lines) if f" tools/sku.py gen {ident} " in line]
                self.assertEqual(len(gens), 1, lines)
                bsp = [(i, line) for i, line in enumerate(lines) if line.startswith("python3 scripts/kario-bsp.py ")]
                if first is None:
                    self.assertEqual(bsp, [], lines)
                    continue
                self.assertTrue(bsp and bsp[0][0] < gens[0] and re.fullmatch(first, bsp[0][1]), lines)
                self.assertEqual([line for _, line in bsp if " fetch " in line], [bsp[0][1]] if first == fetch else [], lines)

    def test_refused_layers(self):
        plain = os.path.join(self.tmp.name, "plain")
        os.makedirs(plain)
        for path, why in ((os.path.join(self.tmp.name, "none"), "is no Yocto layer"), (plain, "is no Yocto layer"),
                          (sku.LAYER, "is there twice"), (f"{self.saved}:{self.saved}", "is there twice")):
            os.environ[sku.BSP_LAYERS] = path
            with self.subTest(path=path), self.assertRaisesRegex(sku.Bad, why):
                sku.bsp_layers()
        os.environ[sku.BSP_LAYERS] = f"{self.saved}:{self.layer('meta-copy', {'conf/machine/oneplus-fajita.conf': ''})}"
        with self.assertRaisesRegex(sku.Bad, "machine oneplus-fajita is in .*oneplus-fajita.conf and .*meta-copy"):
            sku.machine_conf(sku.load("boards", "oneplus-fajita"))

    # A machine file read as bitbake reads it (24-sku-framework.md §8.7.1):
    # what it requires or includes where the line is, found in the layers
    # given in their order, so that the including file's later lines win.
    # A require of a file in no layer given is refused (but oe-core's tunes),
    # an include of one left out, a loop refused. Before, only the machine's
    # own file was read.
    def test_a_machine_with_what_it_requires(self):
        base = self.layer("meta-kario-base", {
            "conf/machine/kario-base.conf": ('PREFERRED_PROVIDER_virtual/kernel = "linux-base"\n'
                                             "require conf/machine/include/arm/tune-base.inc\n"
                                             'PHONE_KERNEL_KCONFIG = "CONFIG_A=y \\\n    CONFIG_B=y"\n'
                                             'MACHINEOVERRIDES =. "soc-base:"\n'),
            "conf/machine/include/family-base.inc": 'MACHINEOVERRIDES =. "family-base:"\n'})
        prod = self.layer("meta-kario-prod", {
            "conf/machine/kario-prod.conf": ("require conf/machine/kario-base.conf\n"
                                             "include conf/machine/include/family-base.inc conf/kario-none.inc\n"
                                             'PREFERRED_PROVIDER_virtual/kernel = "linux-prod"\n'
                                             'PHONE_KERNEL_KCONFIG:append = " CONFIG_B=m"\n')})
        early = self.layer("meta-kario-early", {"conf/machine/kario-base.conf": 'PREFERRED_PROVIDER_virtual/kernel = "linux-early"\n'})
        path, b, inc = (os.path.join(prod, "conf", "machine", "kario-prod.conf"), os.path.join(base, "conf", "machine", "kario-base.conf"),
                        os.path.join(base, "conf", "machine", "include", "family-base.inc"))
        board = {"id": "x", "machine": "kario-prod"}
        os.environ[sku.BSP_LAYERS] = f"{base}:{prod}:{early}"
        read = sku.machine_files(path)
        self.assertEqual([p for p, _ in read], [path, b, path, inc, path])
        self.assertEqual(sku.machine_conf(board), (path, "".join(text for _, text in read)))
        text = sku.machine_conf(board)[1]
        self.assertLess(text.index('"linux-base"'), text.index('"linux-prod"'))
        self.assertEqual(sku.kernel_provider(text), "linux-prod")
        self.assertEqual(sku.required_kconfig(text), {"CONFIG_A": "y", "CONFIG_B": "m"})
        self.assertEqual(sku.machine_overrides("kario-prod", path), {"kario-prod", "soc-base", "family-base"})
        self.assertEqual(sku.machine_settings(board), ({"CONFIG_A": ("y", "kario-base.conf's PHONE_KERNEL_KCONFIG"),
                                                        "CONFIG_B": ("m", "kario-prod.conf's PHONE_KERNEL_KCONFIG")},
                                                       "kario-base.conf's and kario-prod.conf's PHONE_KERNEL_KCONFIG"))
        # The first layer given that has the file.
        os.environ[sku.BSP_LAYERS] = f"{early}:{base}:{prod}"
        self.assertEqual([p for p, _ in sku.machine_files(path)][:2], [path, os.path.join(early, "conf", "machine", "kario-base.conf")])
        self.assertEqual(sku.kernel_provider(sku.machine_conf(board)[1]), "linux-prod")

        def write(p, text):
            with open(p, "w") as f:
                f.write(text)

        os.environ[sku.BSP_LAYERS] = f"{base}:{prod}"
        write(path, read[0][1] + "require conf/kario-none.inc\n")
        with self.assertRaisesRegex(sku.Bad, r"^\S+meta-kario-prod/conf/machine/kario-prod.conf requires conf/kario-none.inc, "
                                             r"which is in no layer given \(yocto/meta-phone, KARIO_BSP_LAYERS\)"):
            sku.machine_conf(board)
        write(path, read[0][1] + "include conf/kario-none.inc\n")
        self.assertEqual([p for p, _ in sku.machine_files(path)], [path, b, path])
        write(b, "include conf/machine/kario-prod.conf\n")
        with self.assertRaisesRegex(sku.Bad, r"kario-base.conf: include conf/machine/kario-prod.conf: a loop \(\S+/kario-prod.conf, "
                                             r"\S+/kario-base.conf, then \S+/kario-prod.conf again\)"):
            sku.machine_conf(board)
        write(path, "require conf/machine/kario-prod.conf\n")
        with self.assertRaisesRegex(sku.Bad, r"kario-prod.conf: require conf/machine/kario-prod.conf: a loop"):
            sku.machine_conf(board)
        # A line a backslash continues is no require.
        write(path, 'X = "a \\\nrequire conf/kario-none.inc"\n')
        self.assertEqual(sku.machine_files(path), [(path, 'X = "a \\\nrequire conf/kario-none.inc"\n')])

    # The business QWERTY's case (kario-internal's qcm6490-biz): a machine
    # with PHONE_AUDIO_* only from the machine it requires. The board's
    # [audio] equal to them passes; one different is refused with the file
    # that set the value, the including file's when it sets it again after
    # the require. Without [audio] the inherited values are refused as the
    # machine's own are. Before, an [audio] equal to the inherited values was
    # refused (the machine's own file "has PHONE_AUDIO_CALL_MIC = None").
    def test_audio_from_a_required_machine(self):
        ref = sku.load("boards", "qcm6490-ref")
        audio = {k: v for k, v in ref["audio"].items() if k != "ucm"}
        base = self.layer("meta-kario-base", {"conf/machine/kario-base.conf": "".join(
            f'{var} = "{audio[k]}"\n' for k, var in sku.AUDIO.items())})
        prod = self.layer("meta-kario-prod", {"conf/machine/kario-prod.conf": "require conf/machine/kario-base.conf\n"})
        os.environ[sku.BSP_LAYERS] = f"{base}:{prod}"
        board = dict(ref, machine="kario-prod", audio=audio)
        sku.check_audio("x", board)
        with self.assertRaisesRegex(sku.Bad, r"x: board qcm6490-ref \[audio\] pcm is 'plughw:0,1', \S+meta-kario-base/conf/machine/"
                                             r"kario-base.conf has PHONE_AUDIO_PCM = 'plughw:0,0': the board file is the source"):
            sku.check_audio("x", dict(board, audio={**audio, "pcm": "plughw:0,1"}))
        with self.assertRaisesRegex(sku.Bad, r"\[audio\] call_mic is None, \S+meta-kario-base/conf/machine/kario-base.conf has "
                                             r"PHONE_AUDIO_UCM_CALL_MIC = 'Mic'"):
            sku.check_audio("x", dict(board, audio={k: v for k, v in audio.items() if k not in ("call_mic", "call_mute")}))
        bare = {k: v for k, v in board.items() if k != "audio"}
        with self.assertRaisesRegex(sku.Bad, r"^x: board qcm6490-ref has no \[audio\], \S+meta-kario-base/conf/machine/"
                                             r"kario-base.conf sets PHONE_AUDIO_CALL_SPEAKER_PCM, .* PHONE_AUDIO_UCM_VERB: the board file "
                                             r"is the source, give it those values$"):
            sku.check_audio("x", bare)
        with open(os.path.join(prod, "conf", "machine", "kario-prod.conf"), "a") as f:
            f.write('PHONE_AUDIO_PCM = "plughw:0,1"\n')
        sku.check_audio("x", dict(board, audio={**audio, "pcm": "plughw:0,1"}))
        with self.assertRaisesRegex(sku.Bad, r"\[audio\] pcm is 'plughw:0,0', \S+meta-kario-prod/conf/machine/kario-prod.conf has "
                                             r"PHONE_AUDIO_PCM = 'plughw:0,1'"):
            sku.check_audio("x", board)
        with self.assertRaisesRegex(sku.Bad, r"^x: board qcm6490-ref has no \[audio\], \S+/kario-base.conf sets PHONE_AUDIO_CALL_SPEAKER_PCM, "
                                             r"PHONE_AUDIO_EARPIECE_PCM, PHONE_AUDIO_UCM_CALL_MIC, .* PHONE_AUDIO_UCM_VERB; "
                                             r"\S+/kario-prod.conf sets PHONE_AUDIO_PCM: the board file"):
            sku.check_audio("x", bare)

    # The business QWERTY's machine as kario-bsp-qcom-private writes it: the
    # reference phones' (kario-bsp's kario-qcm6490) required, its override
    # after it. Every check reads the reference machine's lines: the
    # kernel, its PHONE_KERNEL_KCONFIG (named by the file setting it), the
    # overrides, the IMS, the audio (equal to the reference boards' [audio];
    # without [audio], refused).
    def test_a_machine_requiring_the_reference_phones(self):
        x = self.layer("meta-kario-qcm6490-x", {"conf/machine/kario-qcm6490-x.conf": (
            'require conf/machine/kario-qcm6490.conf\nMACHINEOVERRIDES =. "kario-qcm6490:"\n'
            'KERNEL_DEVICETREE = "qcom/qcm6490-kario-ref.dtb"\n')})
        os.environ[sku.BSP_LAYERS] = f"{self.saved}:{x}"
        if not sku.checked_ucm():
            os.environ[sku.BSP_LAYERS] += f":{self.ucm_layer()}"
        ref = sku.load("boards", "qcm6490-ref")
        board = dict(ref, machine="kario-qcm6490-x")
        refpath, reftext = sku.machine_conf(ref)
        path, text = sku.machine_conf(board)
        self.assertEqual(path, os.path.join(x, "conf", "machine", "kario-qcm6490-x.conf"))
        self.assertIn(reftext, text)
        self.assertEqual(sku.kernel_provider(text), "linux-yocto")
        self.assertEqual(sku.machine_overrides("kario-qcm6490-x", path), {"kario-qcm6490-x", "kario-qcm6490", "qcm6490"})
        settings, chain = sku.machine_settings(board)
        self.assertEqual(settings["CONFIG_KEYBOARD_TCA8418"], ("y", "kario-qcm6490.conf's PHONE_KERNEL_KCONFIG"))
        self.assertTrue(chain.endswith("; then kario-qcm6490.conf's PHONE_KERNEL_KCONFIG"), chain)
        self.assertEqual((settings, chain), sku.machine_settings(ref))
        sku.check_kernel_recipe("x", board)
        sku.check_ims("x", board)
        sku.check_audio("x", board)
        with self.assertRaisesRegex(sku.Bad, r"^x: board qcm6490-ref has no \[audio\], " + re.escape(sku.shown(refpath)) +
                                    r" sets PHONE_AUDIO_CALL_SPEAKER_PCM, .*: the board file is the source, give it those values$"):
            sku.check_audio("x", {k: v for k, v in board.items() if k != "audio"})

    # A BSP layer's kernel takes its own fragments and meta-phone's.
    def test_a_bsp_layers_kernel(self):
        d = self.layer("meta-kario-x", {
            "conf/machine/kario-x.conf": 'PREFERRED_PROVIDER_virtual/kernel = "linux-x"\n',
            "recipes-kernel/linux/linux-x_1.0.bb": 'SRC_URI += "file://phone-qcom.cfg file://phone-x.cfg"\n',
            "recipes-kernel/linux/files/phone-x.cfg": "CONFIG_X=y\n# CONFIG_RMI4_CORE is not set\n"})
        os.environ[sku.BSP_LAYERS] = d
        have = sku.machine_kconfig({"id": "x", "machine": "kario-x"})
        self.assertEqual((have["CONFIG_X"], have["CONFIG_RMI4_CORE"]), ("y", "n"))
        self.assertIn("CONFIG_KEYBOARD_TCA8418", have)
        os.remove(os.path.join(d, "recipes-kernel", "linux", "files", "phone-x.cfg"))
        with self.assertRaisesRegex(sku.Bad, "linux-x_1.0.bb: phone-x.cfg is neither in a directory of kario's its "
                                             "FILESEXTRAPATHS names, beside it nor meta-phone's"):
            sku.machine_kconfig({"id": "x", "machine": "kario-x"})
        # What the machine's PHONE_KERNEL_KCONFIG requires goes over the
        # fragments: phone-kernel.inc holds the .config to it.
        with open(os.path.join(d, "conf", "machine", "kario-x.conf"), "a") as f:
            f.write('PHONE_KERNEL_KCONFIG = "CONFIG_X=m"\n')
        os.remove(os.path.join(d, "recipes-kernel", "linux", "linux-x_1.0.bb"))
        self.assertEqual(sku.machine_kconfig({"id": "x", "machine": "kario-x"}), {"CONFIG_X": "m"})

    HARDENING = os.path.join(sku.LAYER, "recipes-kernel", "linux", "files-hardening", "phone-hardening.cfg")

    # kario-bsp's linux-sdm845 taking kario's own phone-hardening.cfg from
    # the kario checkout as bitbake finds it, its FILESEXTRAPATHS naming
    # the directory under PHONE_FW_SRCDIR (24-sku-framework.md §8.10.8):
    # found there before beside the recipe, merged last; a directory
    # without it is refused. Before, gen and check refused such a recipe
    # ("is neither beside it nor meta-phone's").
    def test_a_kernel_recipe_takes_a_fragment_from_kario(self):
        board = sku.load("boards", "oneplus-fajita")
        layer = os.path.dirname(os.path.dirname(os.path.dirname(sku.machine_conf(board)[0])))
        copy = os.path.join(self.tmp.name, os.path.basename(layer))
        shutil.copytree(layer, copy)
        os.environ[sku.BSP_LAYERS] = ":".join(copy if l == layer else l for l in sku.bsp_layers())
        recipe = os.path.join(copy, "recipes-kernel", "linux", "linux-sdm845_7.1.bb")
        bb = read(recipe)
        if "file://phone-hardening.cfg" not in bb:
            bb += ('FILESEXTRAPATHS:prepend := "${PHONE_FW_SRCDIR}/yocto/meta-phone/recipes-kernel/linux/files-hardening:"\n'
                   'SRC_URI += "file://phone-hardening.cfg"\n')

        def write(text, beside=None):
            with open(recipe, "w") as f:
                f.write(text)
            path = os.path.join(copy, "recipes-kernel", "linux", "files", "phone-hardening.cfg")
            if beside is None:
                if os.path.exists(path):
                    os.remove(path)
            else:
                with open(path, "w") as f:
                    f.write(beside)

        def gen():
            saved = sku.OUT, sku.STALE
            sku.OUT, sku.STALE = os.path.join(self.tmp.name, "out"), tuple(os.path.join(self.tmp.name, n) for n in ("files", "sku.yml"))
            try:
                with contextlib.redirect_stdout(io.StringIO()):
                    sku.gen("oneplus-fajita-t9", os.path.join(self.tmp.name, "work"), "HEAD")
            finally:
                sku.OUT, sku.STALE = saved

        write(bb)
        settings, chain = sku.machine_settings(board)
        self.assertRegex(chain, r", phone-hardening.cfg; then oneplus-fajita.conf's PHONE_KERNEL_KCONFIG$")
        self.assertEqual(sku.fw_extra_paths(recipe, {"oneplus-fajita"}),
                         ["yocto/meta-phone/recipes-kernel/linux/files-hardening"])
        have = sku.machine_kconfig(board)
        frag = sku.fragment(self.HARDENING)
        self.assertEqual({o: have.get(o) for o in frag}, frag)
        for o, v in (("CONFIG_USER_NS", "n"), ("CONFIG_KEXEC", "n"), ("CONFIG_KEXEC_FILE", "n"),
                     ("CONFIG_HARDENED_USERCOPY", "y"), ("CONFIG_INIT_ON_ALLOC_DEFAULT_ON", "y")):
            self.assertEqual((have[o], settings[o][1]), (v, "phone-hardening.cfg"), o)
        gen()
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(sku.main(["check"]), 0)
        self.assertIn(f"oneplus-fajita ({sku.shown(os.path.join(copy, 'conf', 'machine', 'oneplus-fajita.conf'))} with "
                      "yocto/meta-phone/conf/machine/include/tune-kryo385.inc)", out.getvalue())
        # kario's directory is searched first, as bitbake searches
        # FILESEXTRAPATHS before the recipe's own.
        write(bb, beside="CONFIG_USER_NS=y\n")
        self.assertEqual(sku.machine_kconfig(board)["CONFIG_USER_NS"], "n")
        # A directory without it is refused, by gen and check too.
        write(bb.replace("/files-hardening:", "/files-emulator:"))
        refused = re.escape(f"{sku.shown(recipe)}: phone-hardening.cfg is neither in kario's "
                            "yocto/meta-phone/recipes-kernel/linux/files-emulator (its FILESEXTRAPATHS), beside it "
                            "nor meta-phone's")
        with self.assertRaisesRegex(sku.Bad, refused):
            sku.machine_kconfig(board)
        with self.assertRaisesRegex(sku.Bad, refused):
            gen()
        err = io.StringIO()
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(err):
            self.assertEqual(sku.main(["check"]), 1)
        self.assertRegex(err.getvalue(), refused)
        # Beside the recipe, it is found there as before.
        write(bb.replace("/files-hardening:", "/files-emulator:"), beside=read(self.HARDENING))
        self.assertEqual(sku.machine_kconfig(board)["CONFIG_USER_NS"], "n")
        write(re.sub(r'^FILESEXTRAPATHS:prepend := "\$\{PHONE_FW_SRCDIR\}/[^"]*"\n', "", bb, flags=re.M))
        with self.assertRaisesRegex(sku.Bad, "linux-sdm845_7.1.bb: phone-hardening.cfg is neither in a directory of "
                                             "kario's its FILESEXTRAPATHS names, beside it nor meta-phone's"):
            sku.machine_kconfig(board)

    # A BSP layer's append of oe-core's linux-yocto (a QCM6490 product's)
    # may take a kario fragment so too: for the machines its
    # FILESEXTRAPATHS' override names, the last prepended searched first.
    def test_a_kernel_append_takes_a_fragment_from_kario(self):
        ref = sku.load("boards", "qcm6490-ref")
        conf = 'PREFERRED_PROVIDER_virtual/kernel = "linux-yocto"\nMACHINEOVERRIDES =. "qcm6490:"\n'
        append = ('FILESEXTRAPATHS:prepend:qcm6490 := "${PHONE_FW_SRCDIR}/yocto/meta-phone/recipes-kernel/linux/files-hardening:"\n'
                  'SRC_URI:append:kario-qcm6490 = " file://phone-qcom.cfg file://phone-hardening.cfg"\n')
        d = self.layer("meta-kario-h", {"conf/machine/kario-qcm6490.conf": conf,
                                        "recipes-kernel/linux/linux-yocto_%.bbappend": append})
        os.environ[sku.BSP_LAYERS] = d
        have = sku.machine_kconfig(ref)
        self.assertEqual({o: have.get(o) for o in sku.fragment(self.HARDENING)}, sku.fragment(self.HARDENING))
        self.assertEqual(have["CONFIG_KEYBOARD_TCA8418"], "y")
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-i", {
            "conf/machine/kario-qcm6490.conf": conf,
            "recipes-kernel/linux/linux-yocto_%.bbappend": append.replace(":prepend:qcm6490 ", ":prepend:qemuarm64 ")})
        with self.assertRaisesRegex(sku.Bad, "linux-yocto_%.bbappend: phone-hardening.cfg is neither in a directory of "
                                             "kario's its FILESEXTRAPATHS names, beside it nor meta-phone's"):
            sku.machine_kconfig(ref)
        path = os.path.join(self.tmp.name, "x.bbappend")
        with open(path, "w") as f:
            f.write('FILESEXTRAPATHS:prepend := "${THISDIR}/files:${PHONE_FW_SRCDIR}/a:"\n'
                    'FILESEXTRAPATHS:prepend:kario-y := "${PHONE_FW_SRCDIR}/b: \\\n    ${PHONE_FW_SRCDIR}/c/:"\n'
                    'FILESEXTRAPATHS:prepend:kario-z := "${PHONE_FW_SRCDIR}/d:"\n'
                    'FILESEXTRAPATHS:append := "${PHONE_FW_SRCDIR}/e:"\n')
        self.assertEqual(sku.fw_extra_paths(path, {"kario-y"}), ["b", "c/", "a"])

    # A kernel recipe's fragments with the machine's PHONE_KERNEL_KCONFIG
    # over them, also in its ??= and :append forms.
    def test_the_machines_requirement_over_its_kernels_fragments(self):
        conf = ('PREFERRED_PROVIDER_virtual/kernel = "linux-x"\n'
                'PHONE_KERNEL_KCONFIG = "CONFIG_USB_DWC3=y CONFIG_USB_DWC3_QCOM=y \\\n'
                '    CONFIG_USB_DWC3_DUAL_ROLE=y CONFIG_PHY_QCOM_USB_SNPS_FEMTO_V2=y"\n')
        board = {"id": "y", "machine": "kario-y", "usb": {"device": "qcom,sc7280-dwc3", "phy": "qcom,sc7280-usb-hs-phy"}}
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-x", {
            "conf/machine/kario-y.conf": conf,
            "recipes-kernel/linux/linux-x_1.0.bb": 'SRC_URI += "file://phone-x.cfg"\n',
            "recipes-kernel/linux/files/phone-x.cfg": "CONFIG_X=y\nCONFIG_USB_DWC3=m\n"})
        have = sku.machine_kconfig(board)
        self.assertEqual((have["CONFIG_X"], have["CONFIG_USB_DWC3"]), ("y", "y"))
        self.assertEqual(sku.required_kconfig('PHONE_KERNEL_KCONFIG ??= ""\nPHONE_KERNEL_KCONFIG:append = " CONFIG_A=m"\n'),
                         {"CONFIG_A": "m"})

    # A machine on oe-core's linux-yocto (the QCM6490 phones' kario-qcm6490)
    # has no kernel recipe of its own, its append adds the fragments: the
    # checks hold the board to what the machine's PHONE_KERNEL_KCONFIG
    # requires, which the contract task holds the built .config to (before,
    # to nothing: a machine without the USB PHY's driver passed).
    def test_a_linux_yocto_machines_kernel(self):
        conf = ('PREFERRED_PROVIDER_virtual/kernel = "linux-yocto"\n'
                'PHONE_KERNEL_KCONFIG = "CONFIG_USB_DWC3=y CONFIG_USB_DWC3_QCOM=y \\\n'
                '    CONFIG_USB_DWC3_DUAL_ROLE=y CONFIG_PHY_QCOM_USB_SNPS_FEMTO_V2=y"\n')
        board = {"id": "y", "machine": "kario-y", "usb": {"device": "qcom,sc7280-dwc3", "phy": "qcom,sc7280-usb-hs-phy"}}
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-y", {"conf/machine/kario-y.conf": conf})
        self.assertEqual(sku.machine_kconfig(board), {"CONFIG_USB_DWC3": "y", "CONFIG_USB_DWC3_QCOM": "y",
                                                      "CONFIG_USB_DWC3_DUAL_ROLE": "y",
                                                      "CONFIG_PHY_QCOM_USB_SNPS_FEMTO_V2": "y"})
        sku.check_usb_kconfig("y", board)
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-z", {
            "conf/machine/kario-y.conf": conf.replace(" CONFIG_PHY_QCOM_USB_SNPS_FEMTO_V2=y", "")})
        with self.assertRaisesRegex(sku.Bad, r"does not build CONFIG_PHY_QCOM_USB_SNPS_FEMTO_V2 in .*PHONE_KERNEL_KCONFIG"):
            sku.check_usb_kconfig("y", board)
        # Neither a recipe nor a requirement: nothing to hold it to.
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-w", {
            "conf/machine/kario-y.conf": 'PREFERRED_PROVIDER_virtual/kernel = "linux-yocto"\n'})
        self.assertIsNone(sku.machine_kconfig(board))
        sku.check_usb_kconfig("y", board)

    # Trees like SC7280's (the controller one node, dwc3-qcom.c) and
    # SDM845's (its core a snps,dwc3 child, dwc3-qcom-legacy.c).
    USB_TREE = {
        "soc-a.dtsi": """
            / {
            	soc@0 {
            		usb_1_hsphy: phy@88e3000 {
            			compatible = "qcom,sc7280-usb-hs-phy", "qcom,usb-snps-hs-7nm-phy";
            			status = "disabled";
            		};

            		usb_1_qmpphy: phy@88e8000 {
            			compatible = "qcom,sc7280-qmp-usb3-dp-phy";
            			status = "disabled";
            		};

            		usb_2: usb@8c00000 {
            			compatible = "qcom,sc7280-dwc3", "qcom,snps-dwc3";
            			status = "disabled";
            			phys = <&usb_2_hsphy>, <&usb_2_qmpphy>;
            			phy-names = "usb2-phy", "usb3-phy";
            		};

            		usb_1: usb@a600000 {
            			compatible = "qcom,sc7280-dwc3", "qcom,snps-dwc3";
            			status = "disabled";
            			phys = <&usb_1_hsphy>, <&usb_1_qmpphy QMP_USB43DP_USB3_PHY>;
            			phy-names = "usb2-phy", "usb3-phy";

            			ports {
            				port@0 {
            					usb_1_dwc3_hs: endpoint {
            					};
            				};
            			};
            		};
            	};
            };
            """,
        "kario-a-ss.dts": """
            #include "soc-a.dtsi"

            &usb_1 {
            	dr_mode = "otg";
            	status = "okay";
            };
            """,
        "kario-a-hs.dts": """
            #include "soc-a.dtsi"

            &usb_1 {
            	phys = <&usb_1_hsphy>;
            	phy-names = "usb2-phy";
            	status = "okay";
            };
            """,
        "soc-b.dtsi": """
            / {
            	soc@0 {
            		usb_1_hsphy: phy@88e2000 {
            			compatible = "qcom,sdm845-qusb2-phy", "qcom,qusb2-v2-phy";
            		};

            		usb_1_qmpphy: phy@88e8000 {
            			compatible = "vendor,usb3-phy";
            		};

            		usb_1: usb@a6f8800 {
            			compatible = "qcom,sdm845-dwc3", "qcom,dwc3";
            			status = "disabled";

            			usb_1_dwc3: usb@a600000 {
            				compatible = "snps,dwc3";
            				phys = <&usb_1_hsphy>, <&usb_1_qmpphy 0>;
            				phy-names = "usb2-phy", "usb3-phy";
            			};
            		};
            	};
            };
            """,
        "kario-b-ss.dts": """
            #include "soc-b.dtsi"

            &usb_1 {
            	status = "okay";
            };
            """,
        "kario-b-hs.dts": """
            #include "soc-b.dtsi"

            &usb_1 {
            	status = "okay";
            };

            &usb_1_dwc3 {
            	phys = <&usb_1_hsphy>;
            	phy-names = "usb2-phy";
            };
            """,
        "kario-b-none.dts": """
            #include "soc-b.dtsi"

            &usb_1 {
            	status = "okay";
            };

            &usb_1_dwc3 {
            	/delete-property/ phys;
            };
            """,
    }

    # The drivers of the PHYs the board's tree gives its USB controller's
    # core (phys, phy-names) are held to the machine's kernel too: the
    # dwc3 core defers its probe until each has probed. Before, only
    # [usb]'s high-speed PHY was: a QCM6490 machine without the QMP combo
    # PHY's driver passed, and its USB console would never have come up in
    # the initramfs. A disabled controller's PHYs do not count.
    def test_the_phys_of_the_usb_core(self):
        src = os.path.join(self.tmp.name, "linux")
        for name, text in self.USB_TREE.items():
            path = os.path.join(src, "arch", "arm64", "boot", "dts", "qcom", name)
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, "w") as f:
                f.write(textwrap.dedent(text))
        conf = ('PREFERRED_PROVIDER_virtual/kernel = "linux-yocto"\n'
                'PHONE_KERNEL_KCONFIG = "CONFIG_USB_DWC3=y CONFIG_USB_DWC3_QCOM=y CONFIG_USB_DWC3_DUAL_ROLE=y \\\n'
                '    CONFIG_PHY_QCOM_USB_SNPS_FEMTO_V2=y CONFIG_PHY_QCOM_QUSB2=y"\n')
        a = {"id": "y", "machine": "kario-y", "usb": {"device": "qcom,sc7280-dwc3", "phy": "qcom,sc7280-usb-hs-phy"}}
        b = {"id": "y", "machine": "kario-y", "usb": {"device": "qcom,sdm845-dwc3", "phy": "qcom,sdm845-qusb2-phy"}}
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-y", {"conf/machine/kario-y.conf": conf})
        with mock.patch.dict(os.environ, {"PHONE_KERNEL_SRC": src}):
            with self.assertRaisesRegex(sku.Bad, re.escape(
                    "y: board y: its machine's kernel does not build CONFIG_PHY_QCOM_QMP_COMBO in (USB device controller "
                    "qcom,sc7280-dwc3, PHY qcom,sc7280-usb-hs-phy; kario-a-ss.dtb gives the controller usb3-phy "
                    "usb_1_qmpphy (qcom,sc7280-qmp-usb3-dp-phy), which dwc3 waits for; the kernel recipe's fragments, "
                    "the machine's PHONE_KERNEL_KCONFIG)")):
                sku.check_usb_kconfig("y", dict(a, dtb="kario-a-ss.dtb"))
            sku.check_usb_kconfig("y", dict(a, dtb="kario-a-hs.dtb"))
            with self.assertRaisesRegex(sku.Bad, re.escape(
                    "y: board y: no kernel options known for kario-b-ss.dtb's usb3-phy usb_1_qmpphy (vendor,usb3-phy) "
                    "of its USB device controller (tools/sku.py USB_PHYS, USB3_PHYS)")):
                sku.check_usb_kconfig("y", dict(b, dtb="kario-b-ss.dtb"))
            sku.check_usb_kconfig("y", dict(b, dtb="kario-b-hs.dtb"))
            sku.check_usb_kconfig("y", dict(b, dtb="kario-b-none.dtb"))
            os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-qmp", {
                "conf/machine/kario-y.conf": conf.replace('QUSB2=y"', 'QUSB2=y CONFIG_PHY_QCOM_QMP_COMBO=y"')})
            sku.check_usb_kconfig("y", dict(a, dtb="kario-a-ss.dtb"))
            os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-qmp-m", {
                "conf/machine/kario-y.conf": conf.replace('QUSB2=y"', 'QUSB2=y CONFIG_PHY_QCOM_QMP_COMBO=m"')})
            with self.assertRaisesRegex(sku.Bad, "does not build CONFIG_PHY_QCOM_QMP_COMBO in"):
                sku.check_usb_kconfig("y", dict(a, dtb="kario-a-ss.dtb"))
        hs = ["qcom,sc7280-usb-hs-phy", "qcom,usb-snps-hs-7nm-phy"]
        self.assertEqual(sku.dt_usb_phys(src, "kario-a-ss.dtb", "qcom,sc7280-dwc3"),
                         [("usb2-phy", "usb_1_hsphy", hs), ("usb3-phy", "usb_1_qmpphy", ["qcom,sc7280-qmp-usb3-dp-phy"])])
        self.assertEqual(sku.dt_usb_phys(src, "kario-a-hs.dtb", "qcom,sc7280-dwc3"), [("usb2-phy", "usb_1_hsphy", hs)])
        self.assertEqual(sku.dt_usb_phys(src, "kario-b-hs.dtb", "qcom,sdm845-dwc3"),
                         [("usb2-phy", "usb_1_hsphy", ["qcom,sdm845-qusb2-phy", "qcom,qusb2-v2-phy"])])
        self.assertEqual(sku.dt_usb_phys(src, "kario-b-none.dtb", "qcom,sdm845-dwc3"), [])
        self.assertEqual(sku.dt_usb_phys(src, "kario-a-ss.dtb", "qcom,sdm845-dwc3"), [])
        # Without the board's tree (a BSP layer's own) or a kernel tree:
        # [usb] alone.
        self.assertIsNone(sku.dt_usb_phys(src, "kario-c.dtb", "qcom,sc7280-dwc3"))
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-x", {"conf/machine/kario-y.conf": conf})
        sku.check_usb_kconfig("y", dict(a, dtb="kario-c.dtb"), src=src)
        sku.check_usb_kconfig("y", dict(a, dtb="kario-a-ss.dtb"), src="")

    # The kernel tree's own trees (PHONE_KERNEL_SRC): the QCM6490 boards'
    # (their carriers', else the Fairphone 5's: kernel_tree_board) give
    # usb_1 the QMP combo PHY as its usb3-phy, so kario-qcm6490 without its
    # driver (the draft's PHONE_KERNEL_KCONFIG) is refused; the flip's own
    # adds usb_2, its fingerprint sensor's host, on the same HS PHY; the
    # 6T's drops its USB 3 PHY (sdm845-oneplus-common.dtsi), so the 6T's
    # kernel, which builds no QMP PHY, passes as before.
    def test_the_usb_phys_of_the_kernels_trees(self):
        src = sku.kernel_src()
        boards = [kernel_tree_board(b, src) for b in ("qcm6490-ref", "qcm6490-flip")]
        if None in boards:
            self.skipTest("no kernel tree with qcm6490-fairphone-fp5.dts")
        fajita = sku.load("boards", "oneplus-fajita")
        sku.check_usb_kconfig("x", fajita)
        self.assertNotIn("CONFIG_PHY_QCOM_QMP_COMBO", sku.machine_kconfig(fajita))
        conf = ('PREFERRED_PROVIDER_virtual/kernel = "linux-yocto"\n'
                'PHONE_KERNEL_KCONFIG = "CONFIG_USB_DWC3=y CONFIG_USB_DWC3_QCOM=y CONFIG_USB_DWC3_DUAL_ROLE=y '
                'CONFIG_PHY_QCOM_USB_SNPS_FEMTO_V2=y"\n')
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-qcm6490", {"conf/machine/kario-qcm6490.conf": conf})
        for board in boards:
            with self.subTest(board=board["id"]), self.assertRaisesRegex(
                    sku.Bad, rf"does not build CONFIG_PHY_QCOM_QMP_COMBO in .*; {re.escape(board['dtb'])} gives the "
                             r"controller usb3-phy usb_1_qmpphy \(qcom,sc7280-qmp-usb3-dp-phy\), which dwc3 waits for"):
                sku.check_usb_kconfig("x", board)
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-qcm6490-qmp", {
            "conf/machine/kario-qcm6490.conf": conf.replace('V2=y"', 'V2=y CONFIG_PHY_QCOM_QMP_COMBO=y"')})
        hs = ["qcom,sc7280-usb-hs-phy", "qcom,usb-snps-hs-7nm-phy"]
        for board in boards:
            sku.check_usb_kconfig("x", board)
            want = [("usb2-phy", "usb_1_hsphy", hs), ("usb3-phy", "usb_1_qmpphy", ["qcom,sc7280-qmp-usb3-dp-phy"])]
            if board["dtb"] == "qcm6490-kario-flip.dtb":
                want.append(("usb2-phy", "usb_2_hsphy", hs))
            self.assertCountEqual(sku.dt_usb_phys(src, board["dtb"], board["usb"]["device"]), want, board["id"])
        self.assertEqual(sku.dt_usb_phys(src, fajita["dtb"], fajita["usb"]["device"]),
                         [("usb2-phy", "usb_1_hsphy", ["qcom,sdm845-qusb2-phy", "qcom,qusb2-v2-phy"])])

    # A flip's outer display and lid in its machine's kernel: the panel's
    # driver, gpio-keys for the lid and, known by their compatibles in the
    # board's tree, the drivers of the SPI controller and of the VCOM PWM
    # the [wiring] names; built in or modules. Before, nothing held a BSP
    # layer's machine (kario-qcm6490's) to them.
    def test_the_outer_display_and_the_lid_in_the_kernel(self):
        src = os.path.join(self.tmp.name, "linux")
        for name, text in {
            "soc-f.dtsi": """
                spi10: spi@a88000 {
                	compatible = "qcom,geni-spi";
                	status = "disabled";
                };
                spi11: spi@a8c000 {
                	compatible = "vendor,spi";
                	status = "disabled";
                };
                pm8350c_pwm: pwm {
                	compatible = "qcom,pm8350c-pwm";
                	status = "disabled";
                };
                """,
            "kario-f.dts": '#include "soc-f.dtsi"\n',
        }.items():
            path = os.path.join(src, "arch", "arm64", "boot", "dts", "qcom", name)
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, "w") as f:
                f.write(textwrap.dedent(text))
        outer = sku.load("displays", "ls013b7dh05")
        board = {"id": "f", "dtb": "kario-f.dtb",
                 "wiring": {"outer_spi": "spi10", "outer_vcom": "pm8350c_pwm 0 16666667", "lid_gpio": "tlmm 90 1"}}
        have = {"CONFIG_TINYDRM_SHARP_MEMORY": "m", "CONFIG_QCOM_GENI_SE": "y", "CONFIG_SPI_QCOM_GENI": "m",
                "CONFIG_PWM": "y", "CONFIG_LEDS_QCOM_LPG": "m", "CONFIG_KEYBOARD_GPIO": "y"}
        sku.check_outer_kconfig("f", board, outer, have, src)
        for opt in have:
            with self.subTest(missing=opt), self.assertRaisesRegex(sku.Bad, re.escape(
                    f"f: board f: its machine's kernel builds neither in nor as a module {opt} (")):
                sku.check_outer_kconfig("f", board, outer, dict(have, **{opt: "n"}), src)
        with self.assertRaisesRegex(sku.Bad, re.escape(
                "f: board f: its machine's kernel builds neither in nor as a module CONFIG_SPI_QCOM_GENI (spi10, the "
                "outer display's SPI controller), CONFIG_LEDS_QCOM_LPG (pm8350c_pwm, the outer display's VCOM PWM) (")):
            sku.check_outer_kconfig("f", board, outer, {k: v for k, v in have.items()
                                                        if k not in ("CONFIG_SPI_QCOM_GENI", "CONFIG_LEDS_QCOM_LPG")}, src)
        with self.assertRaisesRegex(sku.Bad, re.escape(
                "f: board f: no kernel options known for kario-f.dtb's spi11 (vendor,spi), the outer display's SPI "
                "controller (tools/sku.py SPI_CONTROLLERS, PWM_CONTROLLERS)")):
            sku.check_outer_kconfig("f", dict(board, wiring=dict(board["wiring"], outer_spi="spi11")), outer, have, src)
        # A lid without an outer display takes gpio-keys alone; without the
        # board's tree or a kernel tree, the panel's driver and gpio-keys
        # are what is checked; a board with neither is not looked at.
        sku.check_outer_kconfig("f", board, None, {"CONFIG_KEYBOARD_GPIO": "m"}, src)
        alone = {"CONFIG_TINYDRM_SHARP_MEMORY": "y", "CONFIG_KEYBOARD_GPIO": "y"}
        sku.check_outer_kconfig("f", dict(board, dtb="kario-g.dtb"), outer, alone, src)
        sku.check_outer_kconfig("f", board, outer, alone, "")
        sku.check_outer_kconfig("f", {"id": "f", "wiring": {}}, None, {})
        # The kernel tree's own (the flip's carrier's, else the Fairphone
        # 5's: kernel_tree_board): spi10 is a GENI SPI, pm8350c_pwm the
        # PM8350C's LPG.
        real = sku.kernel_src()
        flip = kernel_tree_board("qcm6490-flip", real)
        if flip:
            with self.assertRaisesRegex(sku.Bad, re.escape(
                    "CONFIG_QCOM_GENI_SE (spi10, the outer display's SPI controller), CONFIG_SPI_QCOM_GENI (spi10, "
                    "the outer display's SPI controller), CONFIG_PWM (pm8350c_pwm, the outer display's VCOM PWM), "
                    "CONFIG_LEDS_QCOM_LPG (pm8350c_pwm, the outer display's VCOM PWM)")):
                sku.check_outer_kconfig("x", flip, outer, alone, real)

    # The keypad chip's and the panel's drivers are built into a BSP layer's
    # machine's kernel as the kario-qcom boards' are into phone-qcom.cfg's,
    # and built in: rescue mode's keys and screen come up in the initramfs,
    # which loads no module for them. Before, a board whose machine is
    # another layer's was not checked: its panel's driver made a module
    # passed. The flip's outer panel's driver may be a module, which rescue
    # mode loads (test_outer_conf).
    def test_a_bsp_machines_keypad_and_panel(self):
        conf = ('PREFERRED_PROVIDER_virtual/kernel = "linux-yocto"\n'
                'PHONE_KERNEL_KCONFIG = "CONFIG_KEYBOARD_TCA8418=y CONFIG_DRM_PANEL_SITRONIX_ST7701=m"\n')
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-m", {"conf/machine/kario-qcm6490.conf": conf})
        with self.assertRaisesRegex(sku.Bad, re.escape(
                "ref-t9-qcm6490-4g: board qcm6490-ref: its machine's kernel does not build "
                "CONFIG_DRM_PANEL_SITRONIX_ST7701 in (keypad chip tca8418, display dmt028: rescue mode's keys and "
                "screen come up in the initramfs, which loads no module; the kernel recipe's fragments, the "
                "machine's PHONE_KERNEL_KCONFIG)")):
            sku.resolve("ref-t9-qcm6490-4g")
        flip = (sku.load("boards", "qcm6490-flip"), sku.load("keypads", "t9-fp-v1"), sku.load("displays", "dmt028"))
        with self.assertRaisesRegex(sku.Bad, "does not build CONFIG_DRM_PANEL_SITRONIX_ST7701 in"):
            sku.check_keypad_panel_kconfig("x", *flip)
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-y", {"conf/machine/kario-qcm6490.conf": conf.replace("=m", "=y")})
        sku.check_keypad_panel_kconfig("x", *flip)
        self.assertNotIn(sku.load("displays", "ls013b7dh05")["kconfig"], sku.machine_kconfig(flip[0]))
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-n", {
            "conf/machine/kario-qcm6490.conf": conf.replace("CONFIG_KEYBOARD_TCA8418=y ", "")})
        with self.assertRaisesRegex(sku.Bad, "does not build CONFIG_KEYBOARD_TCA8418, CONFIG_DRM_PANEL_SITRONIX_ST7701 in"):
            sku.check_keypad_panel_kconfig("x", *flip)
        # A kernel recipe's fragments count, phone-qcom.cfg's panel module too.
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-r", {
            "conf/machine/kario-qcm6490.conf": 'PREFERRED_PROVIDER_virtual/kernel = "linux-x"\n',
            "recipes-kernel/linux/linux-x_1.0.bb": 'SRC_URI += "file://phone-qcom.cfg"\n'})
        with self.assertRaisesRegex(sku.Bad, r"does not build CONFIG_DRM_PANEL_SITRONIX_ST7701 in"):
            sku.check_keypad_panel_kconfig("x", *flip)
        # The kario-qcom boards' kernel states no option (its
        # PHONE_KERNEL_KCONFIG, from meta-phone's linux-yocto_%.bbappend, is
        # the contract's word hardening alone): phone-qcom.cfg's =m is theirs.
        os.environ[sku.BSP_LAYERS] = self.saved
        self.assertIsNone(sku.machine_kconfig(sku.load("boards", "sm6115-fxtec-pro1x")))
        sku.resolve("kario-t9-sd662-2g")

    # A machine on oe-core's linux-yocto (kario-bsp's kario-qcm6490) is
    # configured by its BSP layer's append: the fragments it adds for the
    # machine (by its name or one of its MACHINEOVERRIDES), in SRC_URI's
    # order, the last setting an option winning, as the kernel contract
    # task merges them. The flip's outer panel is held to them: =m passes;
    # left out, or turned off by a later fragment, it is refused with the
    # fragments named. Before, only the machine's PHONE_KERNEL_KCONFIG was
    # read, which leaves the outer panel out.
    def test_the_outer_panel_in_a_bsp_appends_fragments(self):
        conf = ('PREFERRED_PROVIDER_virtual/kernel = "linux-yocto"\n'
                'MACHINEOVERRIDES =. "qcm6490:"\n'
                'PHONE_KERNEL_KCONFIG = "CONFIG_KEYBOARD_GPIO=y"\n')
        append = ('FILESEXTRAPATHS:prepend:kario-qcm6490 := "${THISDIR}/files:"\n'
                  'SRC_URI:append:kario-qcm6490 = " file://phone-qcom.cfg file://phone-a.cfg"\n'
                  'SRC_URI:append:kario-qcm6490 = " file://0001-arm64-dts-qcom-Add-a-carrier.patch"\n'
                  'SRC_URI:append:qcm6490 = " \\\n    file://phone-b.cfg"\n'
                  'SRC_URI:append:qemuarm64 = " file://phone-c.cfg"\n')
        flip, outer = sku.load("boards", "qcm6490-flip"), sku.load("displays", "ls013b7dh05")

        def layer(name, a, b):
            d = self.layer(name, {"conf/machine/kario-qcm6490.conf": conf,
                                  "recipes-kernel/linux/linux-yocto_%.bbappend": append,
                                  "recipes-kernel/linux/files/phone-a.cfg": a,
                                  "recipes-kernel/linux/files/phone-b.cfg": b,
                                  "recipes-kernel/linux/files/phone-c.cfg": "# CONFIG_TINYDRM_SHARP_MEMORY is not set\n"})
            os.environ[sku.BSP_LAYERS] = d
            return os.path.join(d, "recipes-kernel", "linux", "linux-yocto_%.bbappend")

        with self.subTest("a module"):
            layer("meta-kario-m", "CONFIG_TINYDRM_SHARP_MEMORY=m\n", "")
            sku.check_outer_kconfig("x", flip, outer, src="")
            have = sku.machine_kconfig(flip)
            self.assertEqual([have.get(o) for o in ("CONFIG_TINYDRM_SHARP_MEMORY", "CONFIG_KEYBOARD_TCA8418",
                                                    "CONFIG_KEYBOARD_GPIO")], ["m", "y", "y"])
            self.assertIsNone(sku.machine_kconfig(sku.load("boards", "sm6115-fxtec-pro1x")))
        with self.subTest("left out"):
            path = layer("meta-kario-u", "", "")
            with self.assertRaisesRegex(sku.Bad, "^" + re.escape(
                    "x: board qcm6490-flip: its machine's kernel builds neither in nor as a module "
                    "CONFIG_TINYDRM_SHARP_MEMORY (display ls013b7dh05) (its kernel's fragments, the last setting an "
                    f"option winning: {sku.shown(path)}: phone-qcom.cfg, phone-a.cfg, phone-b.cfg; then "
                    "kario-qcm6490.conf's PHONE_KERNEL_KCONFIG)") + "$"):
                sku.check_outer_kconfig("x", flip, outer, src="")
        with self.subTest("a later fragment wins"):
            layer("meta-kario-o", "CONFIG_TINYDRM_SHARP_MEMORY=m\n", "# CONFIG_TINYDRM_SHARP_MEMORY is not set\n")
            with self.assertRaisesRegex(sku.Bad, re.escape(
                    "module CONFIG_TINYDRM_SHARP_MEMORY (display ls013b7dh05; not set in phone-b.cfg) (its kernel's "
                    "fragments")):
                sku.check_outer_kconfig("x", flip, outer, src="")
            layer("meta-kario-p", "CONFIG_TINYDRM_SHARP_MEMORY=n\n", "CONFIG_TINYDRM_SHARP_MEMORY=y\n")
            sku.check_outer_kconfig("x", flip, outer, src="")
            self.assertEqual(sku.machine_settings(flip)[0]["CONFIG_TINYDRM_SHARP_MEMORY"], ("y", "phone-b.cfg"))

    # An append's fragments as bitbake puts them into SRC_URI: "+=" and
    # ".=" where they stand (after the recipe's, appends in the layers'
    # order), every ":append" after those, an override the machine lacks
    # left out; what would go elsewhere is refused, not guessed. The 6T's
    # kernel (a recipe, no append of it) reads as before.
    def test_how_a_bsp_append_adds_fragments(self):
        d = self.layer("meta-kario-a", {
            "conf/machine/kario-y.conf": ('MACHINEOVERRIDES =. "soc-y:"\nrequire conf/machine/include/family-y.inc\n'
                                          "require conf/machine/include/arm/arch-armv8a.inc\n"),
            "conf/machine/include/family-y.inc": 'MACHINEOVERRIDES =. "family-y:${SOC_FAMILY}:"\n',
            "recipes-kernel/linux/linux-yocto_%.bbappend": (
                'SRC_URI:append:kario-y = " file://phone-late.cfg"\n'
                'SRC_URI += "file://phone-early.cfg file://0001-a.patch"\n'
                'SRC_URI:append:family-y = " file://phone-family.cfg"\n'
                'SRC_URI:append:kario-z = " file://phone-z.cfg"\n'),
            "recipes-kernel/linux/linux-yocto_6.18.bbappend": 'SRC_URI .= " file://phone-version.cfg"\n'})
        os.environ[sku.BSP_LAYERS] = d
        a, v = (os.path.join(d, "recipes-kernel", "linux", n) for n in ("linux-yocto_%.bbappend", "linux-yocto_6.18.bbappend"))
        overrides = sku.machine_overrides("kario-y", os.path.join(d, "conf", "machine", "kario-y.conf"))
        self.assertEqual(overrides, {"kario-y", "soc-y", "family-y"})
        self.assertEqual(sku.appended_fragments([a, v], overrides), [
            ("phone-early.cfg", a), ("phone-version.cfg", v), ("phone-late.cfg", a), ("phone-family.cfg", a)])
        self.assertEqual(sku.appended_fragments([a], {"kario-x"}), [("phone-early.cfg", a)])
        for n, line in enumerate(('SRC_URI:remove:kario-y = "file://phone-early.cfg"', 'SRC_URI:prepend = "file://phone-p.cfg "',
                                  'SRC_URI:kario-y = "file://phone-o.cfg"', 'SRC_URI = "file://phone-o.cfg"')):
            bad = self.layer(f"meta-kario-b{n}", {"recipes-kernel/linux/linux-yocto_%.bbappend": line + "\n"})
            with self.subTest(line=line), self.assertRaisesRegex(sku.Bad, re.escape(
                    f"{line}: tools/sku.py reads a kernel append's configuration fragments only as SRC_URI +=, .= or "
                    ":append add them")):
                sku.appended_fragments([os.path.join(bad, "recipes-kernel", "linux", "linux-yocto_%.bbappend")], overrides)
        os.environ[sku.BSP_LAYERS] = self.saved
        fajita = sku.load("boards", "oneplus-fajita")
        recipes, appends = sku.kernel_files("linux-sdm845")
        self.assertEqual(appends, [])
        # Until the pinned kario-bsp's recipe takes kario's
        # phone-hardening.cfg (last), without it.
        hardening = ", phone-hardening.cfg" if "file://phone-hardening.cfg" in read(recipes[0]) else ""
        self.assertEqual(sku.machine_settings(fajita)[1], f"{sku.shown(recipes[0])}: phone-qcom.cfg, phone-usb-console.cfg, "
                                                          f"phone-fajita.cfg, phone-camera-sim.cfg, phone-sound-sim.cfg{hardening}; "
                                                          "then oneplus-fajita.conf's PHONE_KERNEL_KCONFIG")
        for p in (os.path.join(os.path.dirname(recipes[0]), "files", "phone-fajita.cfg"), sku.KCONFIG):
            self.assertEqual({o: "n" if v is None else v for o, (v, _) in sku.contract().read_fragments([p]).items()},
                             sku.fragment(p), p)

    # A board's video codec (14-tui-route-and-app-framework.md §5) in its
    # machine's kernel: its driver's options (VIDEO_CODEC_KCONFIG), built in
    # or modules, as the kernel's fragments leave them. The 6T's and the
    # QCM6490 boards' pass on phone-qcom.cfg, which sets both; before it
    # did, they were refused. A codec whose driver has no options there is
    # refused, not passed; a board without a codec is not looked at.
    def test_the_video_codec_in_the_machines_kernel(self):
        venus = {"kind": "video-codec", "name": "V (Venus)", "bus": "soc", "compatible": "qcom,sc7280-venus",
                 "driver": "drivers/media/platform/qcom/venus/core.c"}
        board = {"id": "v", "part": [venus]}
        have = {"CONFIG_V4L_MEM2MEM_DRIVERS": "y", "CONFIG_VIDEO_QCOM_VENUS": "m"}
        sku.check_video_codec_kconfig("v", board, have)
        for opt in have:
            with self.subTest(missing=opt), self.assertRaisesRegex(sku.Bad, "^" + re.escape(
                    f"v: board v: its machine's kernel builds neither in nor as a module {opt} (V (Venus)): a "
                    "page's H.264 and HEVC would not play (the kernel recipe's fragments, the machine's "
                    "PHONE_KERNEL_KCONFIG)") + "$"):
                sku.check_video_codec_kconfig("v", board, dict(have, **{opt: "n"}))
        with self.assertRaisesRegex(sku.Bad, re.escape(
                "v: board v: no kernel options known for its video codec W (drivers/media/platform/w/w.c; "
                "tools/sku.py VIDEO_CODEC_KCONFIG)")):
            sku.check_video_codec_kconfig("v", {"id": "v", "part": [
                dict(venus, name="W", driver="drivers/media/platform/w/w.c")]}, have)
        sku.check_video_codec_kconfig("v", {"id": "v", "part": [dict(venus, driver="none")]}, {})
        sku.check_video_codec_kconfig("v", {"id": "v", "part": [dict(venus, kind="wifi")]}, {})
        for b in ("oneplus-fajita", "qcm6490-ref", "qcm6490-flip"):
            board = sku.load("boards", b)
            self.assertIn("video-codec", [k for p in board["part"] for k in sku.part_kinds(p)], b)
            self.assertIsNotNone(sku.machine_settings(board), b)
            sku.check_video_codec_kconfig("x", board)
        # A later fragment of the machine's kernel that turns the codec off
        # is named.
        ref = sku.load("boards", "qcm6490-ref")
        d = self.layer("meta-kario-v", {
            "conf/machine/kario-qcm6490.conf": 'PREFERRED_PROVIDER_virtual/kernel = "linux-yocto"\n',
            "recipes-kernel/linux/linux-yocto_%.bbappend":
                'SRC_URI:append:kario-qcm6490 = " file://phone-qcom.cfg file://phone-a.cfg"\n',
            "recipes-kernel/linux/files/phone-a.cfg": "# CONFIG_VIDEO_QCOM_VENUS is not set\n"})
        os.environ[sku.BSP_LAYERS] = d
        path = os.path.join(d, "recipes-kernel", "linux", "linux-yocto_%.bbappend")
        with self.assertRaisesRegex(sku.Bad, "^" + re.escape(
                "x: board qcm6490-ref: its machine's kernel builds neither in nor as a module CONFIG_VIDEO_QCOM_VENUS "
                "(QCM6490 video codec (Venus); not set in phone-a.cfg): a page's H.264 and HEVC would not play (its "
                f"kernel's fragments, the last setting an option winning: {sku.shown(path)}: phone-qcom.cfg, "
                "phone-a.cfg; then kario-qcm6490.conf's PHONE_KERNEL_KCONFIG)") + "$"):
            sku.check_video_codec_kconfig("x", ref)

    # A machine's kernel gets the kernel contract only through
    # phone-kernel.inc (24-sku-framework.md §8.7.3): its contract task,
    # phone-lockdown.cfg, Kario's module key. Before, only recipes named
    # linux-*.bb in recipes-kernel/linux were looked at
    # (yocto/boot-console-test.py): a kernel recipe without it, or one
    # named or placed otherwise, passed every check. Here the 6T's.
    def test_the_machines_kernel_requires_phone_kernel_inc(self):
        board = sku.load("boards", "oneplus-fajita")
        layer = os.path.dirname(os.path.dirname(os.path.dirname(sku.machine_conf(board)[0])))
        copy = os.path.join(self.tmp.name, os.path.basename(layer))
        shutil.copytree(layer, copy)
        os.environ[sku.BSP_LAYERS] = ":".join(copy if l == layer else l for l in sku.bsp_layers())

        def write(rel, text):
            os.makedirs(os.path.dirname(os.path.join(copy, rel)), exist_ok=True)
            with open(os.path.join(copy, rel), "w") as f:
                f.write(text)

        line = "require recipes-kernel/linux/phone-kernel.inc\n"
        bb = read(copy, "recipes-kernel", "linux", "linux-sdm845_7.1.bb")
        self.assertIn(line, bb)
        sku.resolve("oneplus-fajita-t9")
        write("recipes-kernel/linux/linux-sdm845_7.1.bb", bb.replace(line, ""))
        refused = (r"oneplus-fajita-t9: board oneplus-fajita: machine oneplus-fajita \(\S+/oneplus-fajita.conf\): its "
                   r"kernel \S+/recipes-kernel/linux/linux-sdm845_7.1.bb requires no phone-kernel.inc .*: it would be "
                   r"built without the kernel contract \(do_phone_kernel_contract\)")
        with self.assertRaisesRegex(sku.Bad, refused):
            sku.resolve("oneplus-fajita-t9")
        err = io.StringIO()
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(err):
            self.assertEqual(sku.main(["check"]), 1)
        self.assertRegex(err.getvalue(), refused)
        # Through a file it requires.
        write("recipes-kernel/linux/linux-sdm845.inc", line)
        write("recipes-kernel/linux/linux-sdm845_7.1.bb", bb.replace(line, "require linux-sdm845.inc\n"))
        sku.resolve("oneplus-fajita-t9")
        # Placed otherwise: found, its fragments read too.
        os.renames(os.path.join(copy, "recipes-kernel", "linux"), os.path.join(copy, "recipes-bsp", "kernel"))
        sku.resolve("oneplus-fajita-t9")
        self.assertEqual(sku.machine_kconfig(board)["CONFIG_RMI4_F12"], "y")
        write("recipes-bsp/kernel/linux-sdm845_7.1.bb", bb.replace(line, ""))
        with self.assertRaisesRegex(sku.Bad, r"its kernel \S+/recipes-bsp/kernel/linux-sdm845_7.1.bb requires no"):
            sku.resolve("oneplus-fajita-t9")
        # Named otherwise.
        write("conf/machine/oneplus-fajita.conf",
              read(copy, "conf", "machine", "oneplus-fajita.conf").replace('"linux-sdm845"', '"kernel-fajita"'))
        os.rename(os.path.join(copy, "recipes-bsp", "kernel", "linux-sdm845_7.1.bb"),
                  os.path.join(copy, "recipes-bsp", "kernel", "kernel-fajita_7.1.bb"))
        with self.assertRaisesRegex(sku.Bad, r"its kernel \S+/kernel-fajita_7.1.bb requires no"):
            sku.resolve("oneplus-fajita-t9")
        write("recipes-bsp/kernel/kernel-fajita_7.1.bb", bb)
        sku.resolve("oneplus-fajita-t9")

    # A kernel with no recipe in the layers given (oe-core's linux-yocto,
    # the QCM6490 phones') gets phone-kernel.inc through an append of it:
    # meta-phone's linux-yocto_%.bbappend, or a BSP layer's. An append
    # counts for the versions bitbake gives it to.
    def test_the_kernel_through_its_appends(self):
        board = {"id": "y", "machine": "kario-y"}
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-y", {
            "conf/machine/kario-y.conf": 'PREFERRED_PROVIDER_virtual/kernel = "linux-yocto"\n',
            "recipes-kernel/linux/linux-yocto_%.bbappend": 'SRC_URI:append:kario-y = " file://phone-y.cfg"\n'})
        sku.check_kernel_recipe("y", board)
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-v", {
            "conf/machine/kario-y.conf": 'PREFERRED_PROVIDER_virtual/kernel ?= "linux-vendor"\n'})
        with self.assertRaisesRegex(sku.Bad, r"y: board y: machine kario-y \(\S+/kario-y.conf\): no recipe or append of "
                                             r"its kernel linux-vendor in the layers given \(yocto/meta-phone, "
                                             r"KARIO_BSP_LAYERS\) requires phone-kernel.inc"):
            sku.check_kernel_recipe("y", board)
        d = self.layer("meta-kario-u", {
            "conf/machine/kario-y.conf": 'PREFERRED_PROVIDER_virtual/kernel = "linux-vendor"\n',
            "recipes-kernel/linux/linux-vendor_5.10.bb": "inherit kernel\n",
            "recipes-kernel/linux/linux-vendor_6.1.bb": "inherit kernel\n",
            "recipes-kernel/linux/linux-vendor_5.%.bbappend": "require recipes-kernel/linux/phone-kernel.inc\n"})
        os.environ[sku.BSP_LAYERS] = d
        with self.assertRaisesRegex(sku.Bad, r"its kernel \S+/linux-vendor_6.1.bb requires no phone-kernel.inc"):
            sku.check_kernel_recipe("y", board)
        os.remove(os.path.join(d, "recipes-kernel", "linux", "linux-vendor_6.1.bb"))
        sku.check_kernel_recipe("y", board)
        os.environ[sku.BSP_LAYERS] = self.layer("meta-kario-t", {"conf/machine/kario-y.conf": 'KERNEL_IMAGETYPE = "Image"\n'})
        with self.assertRaisesRegex(sku.Bad, r"machine kario-y \(\S+\) names no kernel \(PREFERRED_PROVIDER_virtual/kernel\)"):
            sku.check_kernel_recipe("y", board)
        # A machine in no layer given (QEMU's): its kernel is the build's to check.
        sku.check_kernel_recipe("x", sku.load("boards", "qemuarm64"))

    # phone-initramfs names no vendor's package where the bootloader keeps
    # the slot; the machine's layers provide it.
    def test_the_slot_program_is_the_contracts(self):
        recipe = read(sku.LAYER, "recipes-core", "images", "phone-initramfs.bb")
        extra = re.search(r"^PHONE_INITRAMFS_EXTRA \?\?= \"\$\{@'([^']*)' if", recipe, re.M).group(1).split()
        self.assertIn(sku.ABSLOT, extra)
        self.assertFalse([p for p in extra if "qcom" in p], extra)
        self.assertIn(sku.ABSLOT, sku.provided(tuple(sku.layers())))
        conf = sku.machine_conf(sku.load("boards", "oneplus-fajita"))[1]
        os.environ[sku.BSP_LAYERS] = self.layer("meta-copy", {"conf/machine/oneplus-fajita.conf": conf})
        with self.assertRaisesRegex(sku.Bad, 'slots = "abl"\\), and no recipe of .* RPROVIDES phone-abslot'):
            sku.resolve("oneplus-fajita-t9")

    # The QCM6490 boards' [audio] ucm (24-sku-framework.md §9.13): the
    # profile a recipe of the machine's layers installs, written here as
    # kario-bsp's alsa-ucm-conf-qcm6490 is to be. The earpiece plays where
    # its use case says (SectionVerb's Value), Speaker1 where it says itself.
    UCM_CARD = "\n".join((
        "Syntax 4",
        'SectionUseCase."HiFi" {',
        '    File "/Kario/qcm6490/HiFi.conf"',
        '    Comment "Media"',
        "}",
        'SectionUseCase."Voice Call" {',
        '    File "/Kario/qcm6490/VoiceCall.conf"',
        '    Comment "Phone call"',
        "}",
        "BootSequence [",
        "    cset \"name='RX_RX0 Digital Volume' 84\"",
        "]",
    )) + "\n"
    UCM_HIFI = "\n".join((
        "SectionVerb {",
        "    EnableSequence [",
        "        cset \"name='PRI_MI2S_RX Audio Mixer MultiMedia1' 1\"",
        "    ]",
        '    Value.TQ "HiFi"',
        "}",
        'SectionDevice."Speaker" {',
        "    Value {",
        "        PlaybackPriority 100",
        '        PlaybackPCM "hw:${CardId},0"',
        "    }",
        "}",
        'SectionDevice."Mic1" {',
        '    Value.CapturePCM "hw:${CardId},1"',
        "}",
    )) + "\n"
    UCM_CALL = "\n".join((
        "SectionVerb {",
        "    EnableSequence [",
        "        cset \"name='RX_CODEC_DMA_RX_0 Voice Mixer VoiceMMode1' 1\"",
        "    ]",
        "    Value {",
        '        TQ "Voice"',
        '        PlaybackPCM "hw:${CardId},2"',
        "    }",
        "}",
        'SectionDevice."Earpiece" {',
        "    EnableSequence [",
        "        cset \"name='EAR_RDAC Switch' 1\"",
        "    ]",
        "}",
        'SectionDevice."Speaker1" {',
        '    Value.PlaybackPCM "hw:${CardId},0"',
        "}",
        'SectionDevice."Mic" {',
        '    Value.CapturePCM "hw:${CardId},1"',
        "}",
    )) + "\n"

    def ucm_layer(self, name="meta-kario-audio", card=UCM_CARD, hifi=UCM_HIFI, call=UCM_CALL):
        files = {"qcm6490.conf": card, "HiFi.conf": hifi, "VoiceCall.conf": call}
        return self.layer(name, {f"recipes-bsp/alsa-ucm-conf-test/files/ucm2/Kario/qcm6490/{f}": text
                                 for f, text in files.items() if text is not None})

    @staticmethod
    def audio_machine(board):
        return ("kario-qcm6490.conf", "".join(f'{var} = "{board["audio"][k]}"\n'
                                              for k, var in sku.AUDIO.items() if k in board["audio"]))

    def test_ucm_profile(self):
        os.environ[sku.BSP_LAYERS] = self.ucm_layer()
        for b in ("qcm6490-ref", "qcm6490-flip"):
            board = sku.load("boards", b)
            with self.subTest(board=b):
                self.assertTrue(sku.ucm_profile(board).endswith("/files/ucm2/Kario/qcm6490/qcm6490.conf"))
                sku.check_audio("x", board, self.audio_machine(board))
                self.assertIn("audio", board["unverified"])
        verbs = sku.ucm_verbs(sku.ucm_profile(board), board["audio"]["ucm"])
        self.assertEqual(verbs["HiFi"], {"Speaker": {"TQ": "HiFi", "PlaybackPriority": "100", "PlaybackPCM": "hw:${CardId},0"},
                                         "Mic1": {"TQ": "HiFi", "CapturePCM": "hw:${CardId},1"}})
        self.assertEqual(verbs["Voice Call"]["Earpiece"]["PlaybackPCM"], "hw:${CardId},2")
        self.assertEqual(verbs["Voice Call"]["Speaker1"]["PlaybackPCM"], "hw:${CardId},0")

    # A use case, a device or a PCM the profile lacks is refused, and so is
    # a profile the machine's layers do not install. Before, a board's call
    # verb was held to nothing but the machine's copy of it.
    def test_ucm_refused(self):
        board = sku.load("boards", "qcm6490-ref")
        a, conf = board["audio"], self.audio_machine(board)
        card, hifi, call = self.UCM_CARD, self.UCM_HIFI, self.UCM_CALL
        for n, (files, why) in enumerate((
            ({"card": card.replace('"Voice Call"', '"Call"')},
             r"call_verb 'Voice Call' is not a use case of \S+/Kario/qcm6490/qcm6490.conf \(HiFi, Call\)"),
            ({"call": call.replace('"Earpiece"', '"Handset"')},
             r"earpiece 'Earpiece' is not a device of 'Voice Call' in \S+ \(Handset, Speaker1, Mic\)"),
            ({"call": call.replace('"Speaker1"', '"Speaker"')}, "call_speaker 'Speaker1' is not a device of 'Voice Call'"),
            ({"call": call.replace('"Mic"', '"Headset Mic"')}, "call_mic 'Mic' is not a device of 'Voice Call'"),
            ({"hifi": hifi.replace('"Speaker"', '"Speakers"')}, "device 'Speaker' is not a device of 'HiFi'"),
            ({"call": call.replace("},2", "},3")},
             r"earpiece_pcm plughw:0,2 is not where 'Voice Call' plays 'Earpiece' in \S+ \(PlaybackPCM hw:\$\{CardId\},3\)"),
            ({"call": call.replace('        PlaybackPCM "hw:${CardId},2"\n', "")}, r"earpiece_pcm plughw:0,2 .* \(no PlaybackPCM\)"),
            ({"hifi": hifi.replace("${CardId},0", "1,0")}, r"pcm plughw:0,0 is not where 'HiFi' plays 'Speaker' .* \(PlaybackPCM hw:1,0\)"),
            ({"call": None}, "use case 'Voice Call': its File /Kario/qcm6490/VoiceCall.conf is not in"),
            ({"card": card.replace('File "/Kario/qcm6490/HiFi.conf"', 'Comment "x"')}, "SectionUseCase.HiFi names no File"),
            ({"call": call + 'SectionDevice."Headphones" {\n'}, r"VoiceCall.conf: not UCM: a \{ or \[ is not closed"),
        )):
            os.environ[sku.BSP_LAYERS] = self.ucm_layer(f"meta-audio-{n}", **files)
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_audio("x", board, conf)
        os.environ[sku.BSP_LAYERS] = self.ucm_layer()
        for audio, why in (
            ({**a, "call_verb": "Voice"}, "call_verb 'Voice' is not a use case"),
            ({**a, "call_speaker_pcm": "plughw:0,2"},
             r"call_speaker_pcm plughw:0,2 is not where 'Voice Call' plays 'Speaker1' .* \(PlaybackPCM hw:\$\{CardId\},0\)"),
            ({**a, "ucm": "../qcm6490.conf"}, "ucm = '../qcm6490.conf' is not a UCM file"),
            ({**a, "ucm": "/Kario/qcm6490/qcm6490.conf"}, "is not a UCM file"),
            ({**a, "ucm": "Kario/qcm6490"}, "is not a UCM file"),
            ({"pcm": "plughw:0,0", "ucm": a["ucm"]}, "ucm needs verb"),
            ({**a, "ucm": "Kario/other/other.conf"}, r"ucm Kario/other/other.conf is in no layer given, its machine is \(\S*kario-qcm6490.conf\)"),
        ):
            with self.subTest(audio=audio), self.assertRaisesRegex(sku.Bad, why):
                sku.check_audio("x", dict(board, audio=audio), conf)
        # Without the machine's layers there is nothing to hold it to.
        sku.check_ucm("x", dict(board, audio={**a, "ucm": "Kario/other/other.conf"}), None)
        # The card's number where ${CardId} would be.
        os.environ[sku.BSP_LAYERS] = self.ucm_layer("meta-audio-card", hifi=hifi.replace("${CardId},0", "0,0"))
        sku.check_audio("x", board, conf)
        os.environ[sku.BSP_LAYERS] = f"{self.ucm_layer('meta-audio-a')}:{self.ucm_layer('meta-audio-b')}"
        with self.assertRaisesRegex(sku.Bad, r"ucm Kario/qcm6490/qcm6490.conf is in \S+meta-audio-a\S+ and \S+meta-audio-b\S+: one recipe"):
            sku.check_audio("x", board, conf)

    def test_ucm_checked(self):
        # Until kario-bsp installs the boards' profile, this test's does.
        if not sku.checked_ucm():
            os.environ[sku.BSP_LAYERS] = f"{self.saved}:{self.ucm_layer()}"
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(sku.main(["check"]), 0)
        self.assertRegex(out.getvalue(), r"UCM profiles checked \(\[audio\] ucm\): qcm6490-flip \(\S+/ucm2/Kario/qcm6490/qcm6490.conf\), "
                                         r"qcm6490-ref \(\S+/ucm2/Kario/qcm6490/qcm6490.conf\)\n")


class ProductImagesTest(unittest.TestCase):
    """The QCM6490 reference phones' images (24-sku-framework.md §9.12):
    the kas file a SKU's board builds with (make yocto-build SKU=...), the
    device tree its boot image carries, and the firmware package of a board
    with a partition table, collected from its A/B build by the names
    tools/factorypkg.py flashes."""

    def test_the_kas_file_of_a_skus_board(self):
        for ident, want in (("ref-t9-qcm6490-4g", "phone-qcm6490.yml"), ("ref-qwerty-qcm6490-4g", "phone-qcm6490.yml"),
                            ("ref-flip-qcm6490-4g", "phone-qcm6490.yml"), ("oneplus-fajita-t9", "phone-fajita.yml"),
                            ("qemu-t9", "phone-qemuarm64.yml")):
            out = io.StringIO()
            with self.subTest(sku=ident):
                with contextlib.redirect_stdout(out):
                    self.assertEqual(sku.main(["kasfile", ident]), 0)
                self.assertEqual(out.getvalue(), f"yocto/kas/{want}\n")
        self.assertIn("KASFILE ?= $(or $(shell python3 tools/sku.py kasfile $(SKU) 2>/dev/null),yocto/kas/phone-qemuarm64.yml)",
                      read(sku.FW, "Makefile"))
        # The file names no machine, the SKU's sku.conf does: a tree whose
        # kario-bsp has no kario-qcm6490 yet still checks (given_machine).
        self.assertNotRegex(read(sku.KAS_DIR, "phone-qcm6490.yml"), r"(?m)^machine:")
        self.assertNotIn("kario-qcm6490", sku.kas_machines())

    # gen writes into the build's work directory (--work, the Makefile's
    # WORK), nothing into this tree's yocto/, which a build at a commit
    # takes from git as it is: phone-sku's files where the recipe looks
    # (${TOPDIR}/phone-sku, TOPDIR the work directory's build/), sku.conf
    # where yocto/kas/sku.yml requires it. What an older gen wrote into
    # yocto/ is removed, so that a build still reading it fails instead of
    # taking an older gen's SKU. Before: gen took no work directory and
    # wrote both into yocto/.
    def test_gen_writes_into_the_work_directory(self):
        def status():
            r = subprocess.run(["git", "status", "--porcelain", "--ignored", "--untracked-files=all", "--", "yocto/"],
                               cwd=sku.FW, capture_output=True, text=True)
            self.assertEqual(r.returncode, 0, r.stderr)
            return set(r.stdout.splitlines())

        before = status()
        saved = sku.OUT, sku.STALE
        with tempfile.TemporaryDirectory() as d:
            sku.OUT = os.path.join(d, "out")
            files = os.path.join(d, sku.WORK_FILES)
            try:
                with contextlib.redirect_stdout(io.StringIO()):
                    self.assertEqual(sku.main(["gen", "ref-t9-qcm6490-4g", "--work", d]), 0)
                    self.assertIn("overlay.dts", os.listdir(files))
                    self.assertEqual(sku.main(["gen", "qemu-t9", "--work", d, "--rev", "HEAD"]), 0)
            finally:
                sku.OUT = saved[0]
            self.assertEqual(status() - before, set(), "gen wrote into yocto/")
            for path in sku.STALE:
                self.assertFalse(os.path.exists(path), path)
            got = {n: read(files, n) for n in os.listdir(files)}
            self.assertNotIn("overlay.dts", got, "the previous SKU's files are gone")
            self.assertEqual(got["sku.json"], json.dumps(sku.sku_json(sku.resolve("qemu-t9")), ensure_ascii=False, indent=2) + "\n")
            self.assertEqual(read(d, sku.WORK_CONF), sku.conf(sku.resolve("qemu-t9")))
            self.assertEqual(read(d, "out", "qemu-t9", "sku.conf"), read(d, sku.WORK_CONF))
        self.assertEqual((sku.WORK_FILES, sku.WORK_CONF), (os.path.join("build", "phone-sku"), os.path.join("build", "conf", "sku.conf")))
        recipe = read(sku.LAYER, "recipes-phone", "phone-sku", "phone-sku_0.1.bb")
        self.assertIn('\nFILESEXTRAPATHS:prepend := "${TOPDIR}/phone-sku:"\n', recipe)
        text = read(sku.KAS_DIR, "sku.yml")
        self.assertRegex(text, r"(?m)^local_conf_header:\n(  #.*\n)*  zzz-sku: \|\n    require conf/sku\.conf\n\Z")
        self.assertNotRegex(text, r"(?m)^machine:")
        with tempfile.TemporaryDirectory() as d:
            sku.OUT, sku.STALE = os.path.join(d, "out"), (os.path.join(d, "files"), os.path.join(d, "sku.yml"))
            try:
                os.makedirs(sku.STALE[0])
                for path in (os.path.join(sku.STALE[0], "sku.json"), sku.STALE[1]):
                    with open(path, "w") as f:
                        f.write("an older gen's\n")
                with contextlib.redirect_stdout(io.StringIO()):
                    sku.gen("qemu-t9", os.path.join(d, "work"))
                self.assertEqual([p for p in sku.STALE if os.path.exists(p)], [])
            finally:
                sku.OUT, sku.STALE = saved

    # sku.conf's first line names the board's machine (MACHINE =, over the
    # MACHINE ??= kas writes for the chain's machine:), then what the kas
    # overlay of an older gen had under zzz-sku, as bitbake reads it: no
    # kas file's keys, no indentation. A kas file naming a machine no
    # board builds with (tee-qemu.yml's, after the SKU's) sets it again in
    # a section kas writes after zzz-sku and before product.yml's.
    def test_sku_conf_names_the_machine(self):
        for ident, machine, lines in (
                ("qemu-t9", "qemuarm64", ['PHONE_SKU = "qemu-t9"', 'PHONE_SKU_AUDIOD_HAL = "1"']),
                ("ref-t9-qcm6490-4g", "kario-qcm6490", ['PHONE_SKU = "ref-t9-qcm6490-4g"', 'PHONE_SKU_DTB = "qcm6490-kario-ref.dtb"',
                                                        'PHONE_SKU_GPU_DRIVER = "msm"']),
                ("oneplus-fajita-t9", "oneplus-fajita", ['PHONE_SKU = "oneplus-fajita-t9"', 'PHONE_SLOT_KEEPER = "abl"'])):
            with self.subTest(sku=ident):
                r = sku.resolve(ident)
                got = sku.conf(r).splitlines()
                self.assertEqual(got[:3], [f"# Generated by tools/sku.py for SKU {ident}; do not edit.", f'MACHINE = "{machine}"', lines[0]])
                self.assertEqual(r["board"]["machine"], machine)
                for line in lines:
                    self.assertIn(line, got)
                for line in got[1:]:
                    self.assertRegex(line, r'^[A-Za-z_][\w:${}./-]* (=|\+=|\?=|\?\?=|:=) "', line)
        machines = {sku.load("boards", b).get("machine") for b in sku.names("boards")}
        keys = re.compile(r"(?m)^  ([\w-]+): \|\n((?:    .*\n?)*)")
        others = {}
        for f in sorted(os.listdir(sku.KAS_DIR)):
            m = re.search(r"(?m)^machine: (\S+)$", read(sku.KAS_DIR, f)) if f.endswith(".yml") else None
            if m and m[1] not in machines:
                sections = dict(keys.findall(read(sku.KAS_DIR, f)))
                others[f] = [k for k, body in sections.items()
                             if "zzz-sku" < k < "zzzz-product" and f'    MACHINE = "{m[1]}"\n' in body]
        self.assertEqual(others, {"tee-qemu.yml": ["zzz-sku-tee"]})

    # make yocto-build's kas chain: the board's kas file, the SKU's others
    # (sku.py kasextra, SKUEXTRA: the web view's for a web SKU), then
    # yocto/kas/sku.yml, whose sku.conf sku-gen writes into WORK. The
    # internal workspace's (SKUYML empty) takes none of them: its own
    # configuration names what it builds. Before: the web view came in
    # through the generated sku.yml in this tree.
    def test_the_builds_kas_chain(self):
        env = {k: v for k, v in os.environ.items() if k not in (
            "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES", "KASFILE", "KASEXTRA", "KARIO_BSP", "OTAKEYS", "SKU",
            "SKUYML", "SKUEXTRA", "SRC", "WORK", "VERSION", "VERSIONYML")}

        def build(*args):
            r = subprocess.run(["make", "-n", "--no-print-directory", "-C", sku.FW, "yocto-build", "KAS=kas-container",
                                "WORK=/w", "KASEXTRA=", *args], capture_output=True, text=True, env=env, timeout=300)
            self.assertEqual(r.returncode, 0, r.stderr)
            lines = r.stdout.splitlines()
            builds = [line for line in lines if re.search(r"\bkas-container\b.* build \S+$", line)]
            gens = [line for line in lines if " tools/sku.py gen " in line]
            self.assertEqual((len(builds), len(gens)), (1, 1), lines)
            return builds[0].rsplit(" ", 1)[1], gens[0]

        for ident, chain in (("qemu-t9", "yocto/kas/phone-qemuarm64.yml:yocto/kas/sku.yml"),
                             ("ref-t9-qcm6490-4g", "yocto/kas/phone-qcm6490.yml:yocto/kas/webview.yml:yocto/kas/sku.yml"),
                             ("oneplus-fajita-t9", "yocto/kas/phone-fajita.yml:yocto/kas/webview.yml:yocto/kas/sku.yml")):
            with self.subTest(sku=ident):
                got, gen = build(f"SKU={ident}")
                self.assertEqual(got, chain)
                self.assertRegex(gen, rf" tools/sku\.py gen {ident} --work /w ")
                # source.txt's other repositories: those of the same chain.
                self.assertRegex(gen, rf" --kas '{re.escape(chain)}' --mounts \"-v \S+:/kario:ro\"")
        got, gen = build("SKU=ref-t9-qcm6490-4g", "KASFILE=/ws/kas/release.yml", "SKUYML=", "KASRUNTIME=-v /k:/kario:ro -v /p:/private:ro")
        self.assertEqual(got, "/ws/kas/release.yml")
        self.assertIn(" --kas '/ws/kas/release.yml' --mounts \"-v /k:/kario:ro -v /p:/private:ro\"", gen)
        self.assertEqual(build("SKU=qemu-t9", "SKUEXTRA=yocto/kas/webview.yml")[0],
                         "yocto/kas/phone-qemuarm64.yml:yocto/kas/webview.yml:yocto/kas/sku.yml")

    # What the images' checks read from the board (24-sku-framework.md
    # §9.3): the GPU's kernel driver, by which phone-gpu looks for Mesa's
    # freedreno where paint_gpu is on (the display and the Adreno 643 are
    # one msm device, as on the 6T; paint_gpu stays off); the watchdog
    # either driver a QCM6490 phone can get takes, 32 s (qcom_wdt where the
    # boot chain leaves it to Linux, Gunyah's over SMCCC), so systemd's
    # 10 min for a reboot is not left to it. Today's images have neither
    # driver: what needs the board is unverified.
    def test_the_boards_gpu_driver_and_watchdog(self):
        fajita = sku.load("boards", "oneplus-fajita")
        for ident in ("ref-t9-qcm6490-4g", "ref-qwerty-qcm6490-4g", "ref-flip-qcm6490-4g"):
            with self.subTest(sku=ident):
                r = sku.resolve(ident)
                self.assertIn('\nPHONE_SKU_GPU = "1"\nPHONE_SKU_GPU_DRIVER = "msm"\n', sku.conf(r))
                self.assertNotIn("paint_gpu", sku.sku_json(r))
                self.assertEqual(sku.check_gpu(ident, {"paint_gpu": "compose"}, r["board"]), ("compose", ""))
                self.assertEqual(sku.watchdog_conf(r["board"]).splitlines()[1:],
                                 ["[Manager]", "RuntimeWatchdogSec=30s", "RuntimeWatchdogPreSec=10s", "RebootWatchdogSec=30s"])
                self.assertEqual(r["board"]["watchdog"], fajita["watchdog"])
                sku.check_watchdog(ident, r["board"])
                for k in ("runtime", "pretimeout", "reboot"):
                    self.assertIn(f"watchdog.{k}", r["board"]["unverified"])
                self.assertNotIn("gpu_driver", r["board"]["unverified"])

    def test_a_boards_kas_is_checked(self):
        board = sku.load("boards", "qcm6490-ref")
        sku.check_kas("x", board)
        for kas, why in (("nope.yml", "is not a file of yocto/kas"), ("../Makefile", "is not a file of yocto/kas"),
                         ("generated/sku.yml", "is not a file of yocto/kas"), (1, "is not a file of yocto/kas"),
                         ("phone-fajita.yml", "kas phone-fajita.yml builds machine oneplus-fajita, the board's is kario-qcm6490")):
            with self.subTest(kas=kas), self.assertRaisesRegex(sku.Bad, why):
                sku.check_kas("x", dict(board, kas=kas))
        with self.assertRaisesRegex(sku.Bad, "a board with a machine of its own"):
            sku.check_kas("x", dict(sku.load("boards", "qemuarm64"), kas="phone-qcm6490.yml"))
        with mock.patch.object(sku, "check_kas", side_effect=sku.Bad("kas checked")), self.assertRaisesRegex(sku.Bad, "kas checked"):
            sku.resolve("ref-t9-qcm6490-4g")

    # Before: the package wanted a kernel and an ext4 root, which an A/B
    # board's build makes neither of; and it lacked the build's
    # LinuxLoader.efi, in which the ABL's AVB key is checked.
    def test_an_ab_boards_package(self):
        spec = importlib.util.spec_from_file_location("factorypkg", os.path.join(sku.FW, "tools", "factorypkg.py"))
        factorypkg = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(factorypkg)
        ident, image = "ref-t9-qcm6490-4g", "phone-image-kario-qcm6490.rootfs"
        built = {f"{image}.{suffix}": name for suffix, name in factorypkg.IMAGES.values()}
        built.update({f"phone-sku-{ident}.dtb": "sku.dtb", "abl-unsigned.elf": "abl-unsigned.elf",
                      "LinuxLoader.efi": "LinuxLoader.efi"})
        saved = sku.OUT
        self.addCleanup(setattr, sku, "OUT", saved)
        with tempfile.TemporaryDirectory() as d:
            sku.OUT = os.path.join(d, "out")
            deploy = os.path.join(d, "images", "kario-qcm6490")
            os.makedirs(deploy)
            os.makedirs(os.path.join(sku.OUT, ident))
            with open(os.path.join(sku.OUT, ident, "sku.json"), "w") as f:
                f.write("{}\n")
            for src in built:
                with open(os.path.join(deploy, src), "w") as f:
                    f.write(src)
            with contextlib.redirect_stdout(io.StringIO()):
                sku.package(ident, os.path.join(d, "images"))
            out = os.path.join(sku.OUT, ident, "firmware")
            self.assertEqual(sorted(os.listdir(out)), sorted(list(built.values()) + ["manifest.json", "sku.json"]))
            for src, name in built.items():
                self.assertEqual(read(out, name), src, name)
            manifest = json.loads(read(out, "manifest.json"))
            self.assertEqual((manifest["machine"], sorted(manifest["files"])), ("kario-qcm6490", sorted(built.values())))
            self.assertEqual(manifest["files"]["LinuxLoader.efi"],
                             {"sha256": hashlib.sha256(b"LinuxLoader.efi").hexdigest(), "size": len("LinuxLoader.efi")})
            # A deploy without it: the package as before.
            os.remove(os.path.join(deploy, "LinuxLoader.efi"))
            with contextlib.redirect_stdout(io.StringIO()):
                sku.package(ident, os.path.join(d, "images"))
            without = sorted(set(built.values()) - {"LinuxLoader.efi"})
            self.assertEqual(sorted(os.listdir(out)), sorted(without + ["manifest.json", "sku.json"]))
            self.assertEqual(sorted(json.loads(read(out, "manifest.json"))["files"]), without)
            os.remove(os.path.join(deploy, "abl-unsigned.elf"))
            with self.assertRaisesRegex(sku.Bad, "abl-unsigned.elf is not in .*kario-qcm6490"):
                sku.package(ident, os.path.join(d, "images"))

    @staticmethod
    def ab_deploy(d, efi):
        """A QCM6490 T9's build under d as make sku packs it: its deploy
        (LinuxLoader.efi holding efi, none when None), and the SKU's
        sku.json under sku.OUT; its deploy/images."""
        ident, image = "ref-t9-qcm6490-4g", "phone-image-kario-qcm6490.rootfs"
        deploy = os.path.join(d, "images", "kario-qcm6490")
        shutil.rmtree(deploy, ignore_errors=True)
        os.makedirs(deploy)
        os.makedirs(os.path.join(sku.OUT, ident), exist_ok=True)
        files = {os.path.join(sku.OUT, ident, "sku.json"): "{}\n",
                 os.path.join(deploy, f"phone-sku-{ident}.dtb"): "the SKU's tree\n",
                 os.path.join(deploy, "abl-unsigned.elf"): "\x7fELF of this build\n"}
        for suffix in ("abboot", "vbmeta", "vbmeta_system", "super.sparse"):
            files[os.path.join(deploy, f"{image}.{suffix}")] = f"{suffix} of this build\n"
        if efi is not None:
            files[os.path.join(deploy, "LinuxLoader.efi")] = efi
        for path, text in files.items():
            with open(path, "w") as f:
                f.write(text)
        return os.path.join(d, "images")

    @staticmethod
    def run_main(*argv):
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            rc = sku.main(list(argv))
        return rc, out.getvalue(), err.getvalue()

    # make sku's package (--key): Kario's ABL is packed only when it carries
    # the build's AVB key. Before: make sku packed it unchecked; only make
    # product's productcheck ran kario-bsp's check, and no QCM6490 build
    # ever got that far (its user image waits for the module's signed
    # firmware), so the check had never run on one.
    def test_the_package_checks_the_abls_key(self):
        ident = "ref-t9-qcm6490-4g"
        saved = sku.OUT
        self.addCleanup(setattr, sku, "OUT", saved)
        with tempfile.TemporaryDirectory() as d:
            sku.OUT = os.path.join(d, "out")
            bsp, key = os.path.join(d, "kario-bsp"), os.path.join(d, "ota-keys", "avb.pub.pem")
            script = os.path.join(bsp, "scripts", "abl_check.py")
            for path, text in ((script, FAKE_ABL_CHECK), (key, "the build's AVB key\n")):
                os.makedirs(os.path.dirname(path))
                with open(path, "w") as f:
                    f.write(text)
            deploy, firmware = os.path.join(d, "images", "kario-qcm6490"), os.path.join(sku.OUT, ident, "firmware")
            images = self.ab_deploy(d, "MZ...the build's AVB key\n...kario.factory=1")
            args = ("package", ident, images, "--key", key, "--bsp", bsp)
            rc, out, err = self.run_main(*args)
            self.assertEqual((rc, err), (0, ""))
            self.assertIn(f"\nthe AVB key built into Kario's ABL for {ident}: abl-check: OK: LinuxLoader.efi 43 bytes, "
                          f"abl.elf 19 bytes; built only, not run (key {key})\n", out)
            self.assertIn("LinuxLoader.efi", os.listdir(firmware))
            # Another build's key: no package, the one before gone too.
            self.ab_deploy(d, "MZ...another build's AVB key\n...kario.factory=1")
            rc, out, err = self.run_main(*args)
            self.assertEqual((rc, err), (1, f"sku: {ident}: no firmware package: Kario's ABL in {deploy} does not pass "
                                            f"kario-bsp's check against the AVB key {key}: abl-check: LinuxLoader.efi: "
                                            f"the AVB public key is not built in\n"))
            self.assertFalse(os.path.exists(firmware))
            # Without --key (productcheck's own call, which checks the ABL
            # in a row of its own) packed as before.
            rc, out, err = self.run_main("package", ident, images)
            self.assertEqual((rc, err), (0, ""))
            self.assertNotIn("AVB key", out)
            self.assertIn("LinuxLoader.efi", os.listdir(firmware))
            # kario-bsp without the check: no package.
            os.remove(script)
            rc, out, err = self.run_main(*args)
            self.assertEqual((rc, err), (1, f"sku: {ident}: no firmware package: Kario's ABL in {deploy} does not pass "
                                            f"kario-bsp's check against the AVB key {key}: no scripts/abl_check.py in "
                                            f"kario-bsp: {script}\n"))
            self.assertFalse(os.path.exists(firmware))
            # A build of a kario-bsp whose abl-kario deploys no
            # LinuxLoader.efi: said, and packed.
            self.ab_deploy(d, None)
            rc, out, err = self.run_main(*args)
            self.assertEqual((rc, err), (0, ""))
            self.assertIn(f"\nthe AVB key built into Kario's ABL for {ident}: not checked: no LinuxLoader.efi in "
                          f"{deploy} (a kario-bsp whose abl-kario deploys none), in which the key built into the ABL "
                          f"is found\n", out)
            self.assertIn("abl-unsigned.elf", os.listdir(firmware))
            for bad in (("--key",), ("--key", key, "--key", key), ("--bsp", bsp, "--abl", key), ("--keys", key)):
                with self.subTest(args=bad):
                    self.assertEqual(self.run_main("package", ident, images, *bad)[0], 2)

    @staticmethod
    def make_n_sku(*args):
        """make -n sku for a QCM6490 T9 (args: make's)."""
        env = {k: v for k, v in os.environ.items() if k not in (
            "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES", "KASFILE", "KASEXTRA", "KARIO_BSP", "OTAKEYS", "SKU",
            "SKUYML", "SKUEXTRA", "SRC", "WORK", "VERSION", "VERSIONYML")}
        return subprocess.run(["make", "-n", "--no-print-directory", "-C", sku.FW, "sku", "KAS=kas-container",
                               "SKU=ref-t9-qcm6490-4g", *args], capture_output=True, text=True, env=env, timeout=300)

    # make sku gives the package the key the build signs with (yocto/kas's
    # PHONE_OTA_KEYS, ota-keys.sh's) and the kario-bsp checkout make product
    # gives productcheck, fetched first unless KARIO_BSP names one. Before:
    # neither, so nothing was checked; then no fetch, so make sku in a copy
    # without build/ found no abl_check.py and packed nothing.
    def test_make_sku_checks_the_abl_against_the_builds_key(self):
        for args, bsp in (((), r"\S+/build/kario-bsp"), (("KARIO_BSP=/b",), "/b")):
            with self.subTest(args=args):
                r = self.make_n_sku("WORK=/w", *args)
                self.assertEqual(r.returncode, 0, r.stderr)
                lines = r.stdout.splitlines()
                builds = [i for i, line in enumerate(lines) if re.search(r"\bkas-container\b.* build \S+$", line)]
                packs = [i for i, line in enumerate(lines) if "tools/sku.py package" in line]
                fetches = [i for i, line in enumerate(lines) if line.startswith("python3 scripts/kario-bsp.py fetch ")]
                self.assertEqual((len(builds), len(packs), len(fetches)), (1, 1, 0 if args else 1), lines)
                self.assertRegex(lines[packs[0]], r"^python3 tools/sku\.py package ref-t9-qcm6490-4g "
                                                  rf"/w/build/tmp/deploy/images --key /w/ota-keys/avb\.pub\.pem "
                                                  rf"--bsp {bsp}$")
                self.assertGreater(packs[0], builds[0])
                for i in fetches:
                    self.assertRegex(lines[i], rf"^python3 scripts/kario-bsp\.py fetch {bsp}$")
                    self.assertLess(i, packs[0])
        self.assertIn('PHONE_OTA_KEYS = "${TOPDIR}/../ota-keys"', read(sku.KAS_DIR, "phone-qcm6490.yml"))

    # The package command make sku runs after the build, on a build whose
    # ABL carries a key other than the one in its WORK: no package.
    # Before: packed.
    def test_make_sku_packs_no_abl_with_another_key(self):
        ident = "ref-t9-qcm6490-4g"
        saved = sku.OUT
        self.addCleanup(setattr, sku, "OUT", saved)
        with tempfile.TemporaryDirectory() as d:
            sku.OUT = os.path.join(d, "out")
            work, bsp = os.path.join(d, "work"), os.path.join(d, "kario-bsp")
            for path, text in ((os.path.join(bsp, "scripts", "abl_check.py"), FAKE_ABL_CHECK),
                               (os.path.join(work, "ota-keys", "avb.pub.pem"), "this build's AVB key\n")):
                os.makedirs(os.path.dirname(path))
                with open(path, "w") as f:
                    f.write(text)
            r = self.make_n_sku(f"WORK={work}", f"KARIO_BSP={bsp}")
            self.assertEqual(r.returncode, 0, r.stderr)
            packs = [shlex.split(line) for line in r.stdout.splitlines() if "tools/sku.py package" in line]
            self.assertEqual([argv[:3] for argv in packs], [["python3", "tools/sku.py", "package"]])
            deploy, firmware = os.path.join(work, "build", "tmp", "deploy"), os.path.join(sku.OUT, ident, "firmware")
            self.ab_deploy(deploy, "MZ...another build's AVB key\n...")
            rc, out, err = self.run_main(*packs[0][2:])
            self.assertEqual(rc, 1, out)
            self.assertIn(": abl-check: LinuxLoader.efi: the AVB public key is not built in\n", err)
            self.assertFalse(os.path.exists(firmware))
            self.ab_deploy(deploy, "MZ...this build's AVB key\n...")
            rc, out, err = self.run_main(*packs[0][2:])
            self.assertEqual((rc, err), (0, ""))
            self.assertIn("LinuxLoader.efi", os.listdir(firmware))

    # kario-bsp's own abl_check.py (the checkout its layers are in): the
    # names it reads from --built and the key as abl-kario builds it in
    # (its abl-pubkey.py), for which the fake above stands in.
    def test_kario_bsps_check_of_a_built_abl(self):
        roots = dict.fromkeys(os.path.dirname(layer) for layer in sku.bsp_layers())
        bsp = next((r for r in roots if os.path.isfile(os.path.join(r, "scripts", "abl_check.py"))), None)
        if bsp is None:
            self.skipTest(f"no scripts/abl_check.py in the kario-bsp of {sku.BSP_LAYERS} (an older one)")
        if not shutil.which("openssl"):
            self.skipTest("no openssl")
        words = re.search(r"(?m)^WORDS = \[([^\]]*)\]", read(bsp, "scripts", "abl_check.py"))
        words = [w.encode() for w in re.findall(r'b"([^"]*)"', words[1])]
        self.assertTrue(words)
        pubkey = glob.glob(os.path.join(bsp, "meta-*", "recipes-bsp", "abl", "files", "abl-pubkey.py"))
        self.assertEqual(len(pubkey), 1, pubkey)
        with tempfile.TemporaryDirectory() as d:
            keys = {}
            for name in ("build", "other"):
                pem = os.path.join(d, f"{name}.pub.pem")
                rsa = subprocess.run(["openssl", "genrsa", "2048"], check=True, capture_output=True).stdout
                subprocess.run(["openssl", "rsa", "-pubout", "-out", pem], input=rsa, check=True, capture_output=True)
                h = subprocess.run([sys.executable, "-B", pubkey[0], pem], check=True, capture_output=True, text=True)
                keys[name] = pem, bytes(int(b, 16) for b in re.findall(r"0x([0-9a-f]{2}),", h.stdout.split("{", 1)[1]))
            self.assertEqual(len(keys["build"][1]), 8 + 2 * 256)
            # A PE32+ image for AArch64 with the key and Kario's words.
            pe = bytearray(0x80)
            pe[:2], pe[0x3C:0x40], pe[0x40:0x44] = b"MZ", (0x40).to_bytes(4, "little"), b"PE\0\0"
            pe[0x44:0x46], pe[0x58:0x5A] = (0xAA64).to_bytes(2, "little"), (0x20B).to_bytes(2, "little")
            efi, elf = os.path.join(d, "LinuxLoader.efi"), os.path.join(d, "abl-unsigned.elf")
            for path, data in ((efi, bytes(pe) + keys["build"][1] + b"".join(words)), (elf, b"\x7fELF")):
                with open(path, "wb") as f:
                    f.write(data)
            self.assertRegex(sku.abl_check(efi, elf, keys["build"][0], bsp),
                             r"^abl-check: OK: LinuxLoader\.efi \d+ bytes \(sha256 [0-9a-f]{16}\), abl\.elf 4 bytes; "
                             r"built only, not run$")
            with self.assertRaisesRegex(sku.Bad, r"^abl-check: LinuxLoader\.efi: the AVB public key is not built in$"):
                sku.abl_check(efi, elf, keys["other"][0], bsp)

    # Only a board whose ABL is Kario's carries it: QEMU's package is the
    # same with an ABL in its deploy, and the 6T (a whole phone, its
    # vendor's ABL) has no package at all.
    def test_no_abl_in_other_boards_packages(self):
        ident, image = "qemu-t9", "phone-image-qemuarm64.rootfs"
        built = {f"{image}.abboot": "boot.img", f"{image}.vbmeta": "vbmeta.img", f"{image}.ext4.verity": "system.img",
                 f"phone-sku-{ident}.dtb": "sku.dtb"}
        saved = sku.OUT
        self.addCleanup(setattr, sku, "OUT", saved)
        with tempfile.TemporaryDirectory() as d:
            sku.OUT = os.path.join(d, "out")
            os.makedirs(os.path.join(sku.OUT, ident))
            with open(os.path.join(sku.OUT, ident, "sku.json"), "w") as f:
                f.write("{}\n")
            packages = []
            for extra in ((), ("abl-unsigned.elf", "LinuxLoader.efi")):
                deploy = os.path.join(d, "images", "qemuarm64")
                shutil.rmtree(deploy, ignore_errors=True)
                os.makedirs(deploy)
                for src in list(built) + list(extra):
                    with open(os.path.join(deploy, src), "w") as f:
                        f.write(src)
                with contextlib.redirect_stdout(io.StringIO()):
                    sku.package(ident, os.path.join(d, "images"))
                out = os.path.join(sku.OUT, ident, "firmware")
                packages.append({name: read(out, name) for name in sorted(os.listdir(out))})
            self.assertEqual(sorted(packages[0]), sorted(list(built.values()) + ["manifest.json", "sku.json"]))
            self.assertEqual(packages[1], packages[0])
            # make sku's key checks nothing there (no kario-bsp to check with).
            rc, out, err = self.run_main("package", ident, os.path.join(d, "images"), "--key", os.path.join(d, "no.pem"),
                                         "--bsp", os.path.join(d, "no-bsp"))
            self.assertEqual((rc, err), (0, ""))
            self.assertNotIn("AVB key", out)
            deploy = os.path.join(d, "images", "oneplus-fajita")
            os.makedirs(deploy)
            for src in ("abl-unsigned.elf", "LinuxLoader.efi"):
                with open(os.path.join(deploy, src), "w") as f:
                    f.write(src)
            with self.assertRaisesRegex(sku.Bad, "no firmware package.*yocto/fajita-flash.sh"):
                sku.package("oneplus-fajita-t9", os.path.join(d, "images"))

    # Before: the A/B boot image carried the machine's first tree, the
    # Fairphone 5's, without the SKU's keypad, display and lid.
    def test_the_boot_image_carries_the_skus_tree(self):
        text = read(sku.FW, "yocto", "meta-phone", "classes-recipe", "phone-abboot.bbclass")
        dtb = re.search(r'(?m)^PHONE_BOOTIMG_DTB \?\?= "\$\{@(.*)\}"$', text)[1]
        dep = re.search(r'(?m)^do_image_abboot\[depends\] \+= "\$\{@(.*)\}"$', text)[1]

        class D:
            def __init__(self, **v):
                self.v = v

            def getVar(self, name):
                return self.v.get(name)

        self.assertIn('PHONE_SKU_DTB = "qcm6490-kario-ref.dtb"', sku.conf(sku.resolve("ref-t9-qcm6490-4g")))
        overlaid = D(PHONE_SKU="ref-t9-qcm6490-4g", PHONE_SKU_DTB="qcm6490-kario-ref.dtb",
                     KERNEL_DEVICETREE="qcom/qcm6490-fairphone-fp5.dtb qcom/qcm6490-kario-ref.dtb "
                                       "qcom/qcm6490-kario-flip.dtb")
        self.assertEqual((eval(dtb, {"d": overlaid}), eval(dep, {"d": overlaid})),
                         ("phone-sku-ref-t9-qcm6490-4g.dtb", "phone-sku:do_deploy"))
        # A whole phone's own tree (the 6T), no overlay to wait for.
        self.assertNotIn("PHONE_SKU_DTB", sku.conf(sku.resolve("oneplus-fajita-t9")))
        own = D(PHONE_SKU="oneplus-fajita-t9", KERNEL_DEVICETREE="qcom/sdm845-oneplus-fajita.dtb qcom/other.dtb")
        self.assertEqual((eval(dtb, {"d": own}), eval(dep, {"d": own})), ("qcom/sdm845-oneplus-fajita.dtb", ""))
        self.assertEqual(eval(dtb, {"d": D()}), "")


class PartitionsTest(unittest.TestCase):
    """A board's partitions by role ([partitions], 43-phone-partitions.md):
    what a flash writes in each layout, what it never writes, and the one
    table the flash script, the initramfs and RAUC take their names from."""

    def board(self, **over):
        b = sku.load("boards", "oneplus-fajita")
        # The 6T's firmware sources name partitions of its own table.
        p = {k: v for k, v in b["partitions"].items() if k != "firmware" or "part" not in over}
        return dict(b, partitions={**p, **over})

    def test_the_6t(self):
        b = sku.load("boards", "oneplus-fajita")
        rows = {n: (role, action, image) for n, role, action, image in sku.plan(b, "userdata")}
        self.assertEqual({n for n, r in rows.items() if r[1] == "write"}, {"boot_a", "boot_b", "userdata"})
        self.assertEqual(rows["userdata"], ("data", "write", "rootfs"))
        self.assertEqual(rows["system_a"], ("root", "keep", "-"))
        rows = {n: (role, action, image) for n, role, action, image in sku.plan(b, "ab")}
        self.assertEqual({n for n, r in rows.items() if r[1] == "write"}, {"boot_a", "boot_b", "system_a", "system_b"})
        self.assertEqual((rows["boot_b"][2], rows["system_b"][2]), ("abboot", "slot"))
        self.assertEqual({n for n, r in rows.items() if r[1] == "erase"}, {"dtbo_a", "dtbo_b"})
        # Its ABL checks nothing of Kario's and is never relocked (39-oneplus-6t.md §9).
        self.assertEqual((sku.avb_checker(b), rows["vbmeta_a"], rows["vbmeta_b"]), ("initramfs",) + (("vbmeta", "keep", "-"),) * 2)
        # The other slot's system needs userdata as it is (39-oneplus-6t.md §8.2).
        self.assertEqual(rows["userdata"], ("data", "keep", "-"))
        self.assertEqual([n for n, r in rows.items() if r[1] == "efs"],
                         ["persist", "modemst1", "modemst2", "fsg", "fsc", "oem_dycnvbk", "oem_stanvbk"])
        # The default layout is the one Kario has been flashed with.
        self.assertEqual(sku.plan(b), sku.plan(b, "userdata"))
        for n, r in rows.items():
            if sku.never(n):
                self.assertIn(r[1], ("keep", "efs"), n)

    # What the build takes from the table: RAUC's slots and backend, the
    # initramfs' partitions.conf, the chroot kit's map.
    def test_what_the_build_gets(self):
        r = sku.resolve("oneplus-fajita-t9")
        k = sku.conf(r)
        for line in ('PHONE_SLOT_KEEPER = "abl"', 'PHONE_ROOT_SLOTS = "system_a system_b"', 'PHONE_BOOT_SLOTS = "boot_a boot_b"'):
            self.assertIn(line, k)
        self.assertTrue(sku.partitions_conf(r["board"]).endswith("slots=abl\nroot=system\ndata=userdata\nstate=\nrescue_keys=volumedown power\n"))
        self.assertIn("KARIO_PARTITIONS='boot_a:boot boot_b:boot dtbo_a:dtbo", sku.phone_env(r))
        # What phone.backup=read serves (backup-read): the phone's own, then
        # both slots' boot and dtbo, as fajita-flash.sh backup takes them.
        self.assertIn("\nbackup=persist modemst1 modemst2 fsg fsc oem_dycnvbk oem_stanvbk boot_a boot_b dtbo_a dtbo_b\nslots=abl\n",
                      sku.partitions_conf(r["board"]))
        q = sku.resolve("qemu-t9")
        self.assertIn('PHONE_ROOT_SLOTS = "rootfs_a rootfs_b"', sku.conf(q))
        self.assertTrue(sku.partitions_conf(q["board"]).endswith("slots=state\nroot=rootfs\ndata=data\nstate=state\nrescue_keys=volumedown power\n"))
        self.assertNotIn("backup=", sku.partitions_conf(q["board"]))
        mido = sku.load("boards", "xiaomi-mido")
        self.assertEqual(sku.partitions_conf(mido), "")
        self.assertNotIn("PHONE_SLOT_KEEPER", sku.conf(sku.resolve("kario-t9-sd662-2g")))

    # User data encryption ([storage] crypt, 43-phone-partitions.md §11.2):
    # the fscrypt policy flag. No board sets it, so no SKU's build changes;
    # one that does gets the kernel contract's fscrypt and the ext4 features
    # of encrypted directories on its root image and its A/B disk's data.
    def test_storage(self):
        for b in sku.names("boards"):
            self.assertNotIn("storage", sku.load("boards", b), b)
        crypt_vars = ("PHONE_CRYPT", "PHONE_DATA_WKS", "-O encrypt")
        for s in sku.names("skus"):
            r = sku.resolve(s)
            if sku.is_phone(r["board"]) and "machine" not in r["board"]:
                continue
            for v in crypt_vars:
                self.assertNotIn(v, sku.conf(r), s)
        board = sku.load("boards", "qemuarm64")
        for good in ({}, {"crypt": "iv_ino_lblk_64"}, {"crypt": "iv_ino_lblk_32"}):
            sku.check_storage("x", dict(board, storage=good))
        for bad, why in (
            ({"crypt": "IV_INO_LBLK_64"}, "crypt 'IV_INO_LBLK_64' is not one of iv_ino_lblk_64, iv_ino_lblk_32 "
                                          r"\(43-phone-partitions.md §11.2\)"),
            ({"crypt": "v2"}, "crypt 'v2' is not one of"),
            ({"crypt": ""}, "crypt '' is not one of"),
            ({"crypt": True}, "crypt True is not one of"),
            ({"policy": "iv_ino_lblk_64"}, r"\[storage\]: unknown 'policy'"),
            ("iv_ino_lblk_64", "storage is a table"),
        ):
            with self.subTest(storage=bad), self.assertRaisesRegex(sku.Bad, why):
                sku.check_storage("x", dict(board, storage=bad))
        load = sku.load

        def with_storage(kind, ident):
            data = load(kind, ident)
            return dict(data, storage={"crypt": "aes-256-xts"}) if kind == "boards" else data

        with mock.patch.object(sku, "load", with_storage), \
                self.assertRaisesRegex(sku.Bad, r"^qemu-t9: board qemuarm64 \[storage\]: crypt 'aes-256-xts'"):
            sku.resolve("qemu-t9")

        def encrypted(ident, crypt):
            r = sku.resolve(ident)
            return sku.conf(dict(r, board=dict(r["board"], storage={"crypt": crypt})))

        for ident in ("qemu-t9", "oneplus-fajita-t9"):
            with self.subTest(sku=ident):
                k = encrypted(ident, "iv_ino_lblk_64")
                self.assertIn('\nPHONE_CRYPT = "iv_ino_lblk_64"\n', k)
                self.assertIn('\nEXTRA_IMAGECMD:ext4:append:pn-phone-image = " -O encrypt,stable_inodes"\n', k)
                self.assertIn("\nPHONE_DATA_WKS = \"--mkfs-extraopts '-i 8192 -O encrypt,stable_inodes'\"\n", k)
                self.assertEqual([line for line in k.splitlines() if not any(v in line for v in crypt_vars)],
                                 sku.conf(sku.resolve(ident)).splitlines())
        self.assertIn('\nPHONE_CRYPT = "iv_ino_lblk_32"\n', encrypted("qemu-t9", "iv_ino_lblk_32"))
        # yocto/kas/crypt-qemu.yml: the emulator's image with exactly the
        # lines a crypt board's gets, QEMU's board file without [storage].
        # yocto/kas/crypt-fajita.yml likewise for the 6T's measurements
        # (45-6t-checklist.md §14.137), its board file without [storage].
        for name, ident in (("crypt-qemu.yml", "qemu-t9"), ("crypt-fajita.yml", "oneplus-fajita-t9")):
            with self.subTest(overlay=name):
                overlay = read(sku.FW, "yocto", "kas", name)
                self.assertEqual([line.strip() for line in overlay.splitlines() if any(v in line for v in crypt_vars)],
                                 [line.strip() for line in encrypted(ident, "iv_ino_lblk_64").splitlines() if any(v in line for v in crypt_vars)])
        # yocto/kas/crypt-olddisk-qemu.yml: a crypt board's kernel line and
        # the crypt= its partitions.conf has (phone-sku's
        # PHONE_PARTITIONS_CRYPT), nothing that makes the root image or the
        # data partition with the features.
        overlay = read(sku.FW, "yocto", "kas", "crypt-olddisk-qemu.yml")
        self.assertEqual([line.strip() for line in overlay.splitlines() if line.startswith("    ")],
                         [line.strip() for line in encrypted("qemu-t9", "iv_ino_lblk_64").splitlines() if "PHONE_CRYPT " in line]
                         + ['PHONE_PARTITIONS_CRYPT = "iv_ino_lblk_64"'])
        recipe, run = sku_recipe()
        self.assertIn('PHONE_PARTITIONS_CRYPT ??= ""\n', recipe)
        self.assertIn('        echo "crypt=${PHONE_PARTITIONS_CRYPT}" >> ${D}${sysconfdir}/phone/partitions.conf\n', recipe)
        for crypt in sku.CRYPT:
            run("", PHONE_PARTITIONS_CRYPT=crypt, PHONE_CRYPT=crypt)
        for v, why in (({"PHONE_PARTITIONS_CRYPT": "iv_ino_lblk_64"}, "the kernel's PHONE_CRYPT is ''"),
                       ({"PHONE_PARTITIONS_CRYPT": "iv_ino_lblk_32", "PHONE_CRYPT": "iv_ino_lblk_64"}, "the kernel's PHONE_CRYPT is 'iv_ino_lblk_64'"),
                       ({"PHONE_PARTITIONS_CRYPT": "v2", "PHONE_CRYPT": "v2"}, "'v2' is not iv_ino_lblk_64 or iv_ino_lblk_32")):
            with self.subTest(**v), self.assertRaisesRegex(RecipeFatal, why):
                run("", **v)
        # And phone-initramfs, which makes the data partition anew at the
        # first boot or a factory reset: partitions.conf's crypt= (slot-abl's
        # parts_conf, 43-phone-partitions.md §11.9), the rest as without it.
        for ident in ("qemuarm64", "oneplus-fajita", "qcm6490-ref"):
            b = load("boards", ident)
            for crypt in sku.CRYPT:
                self.assertEqual(sku.partitions_conf(dict(b, storage={"crypt": crypt})), sku.partitions_conf(b) + f"crypt={crypt}\n")
            self.assertEqual(sku.partitions_conf(dict(b, storage={})), sku.partitions_conf(b))
        for ident in sku.names("boards"):
            self.assertNotIn("crypt=", sku.partitions_conf(load("boards", ident)), ident)
        self.assertEqual(sku.partitions_conf(dict(load("boards", "xiaomi-mido"), storage={"crypt": "iv_ino_lblk_64"})), "")
        # Who reads them: the kernel contract's task, which knows the same
        # flags; the emulator's disk, with a default for every other board.
        spec = importlib.util.spec_from_file_location("kernel_contract", os.path.join(sku.FW, "tools", "kernel-contract.py"))
        kc = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(kc)
        self.assertEqual(kc.CRYPT, sku.CRYPT)
        self.assertIn(' --crypt "${PHONE_CRYPT}" ', read(sku.LAYER, "recipes-kernel", "linux", "phone-kernel.inc"))
        self.assertRegex(read(sku.WKS), r"(?m)^part --part-name data --label data [^$\n]* \$\{PHONE_DATA_WKS\}$")
        self.assertRegex(read(sku.LAYER, "recipes-core", "images", "phone-image.bb"), r'(?m)^PHONE_DATA_WKS \?\?= ""$')

    def test_refused(self):
        part = sku.load("boards", "oneplus-fajita")["partitions"]["part"]

        def with_part(which, **over):
            return [dict(q, **over) if q["name"] == which else q for q in part]

        for over, why in (
            ({"layout": "flat"}, "layout 'flat' is not one"),
            ({"slots": "misc"}, "slots 'misc' is not one of abl, bootctl, state"),
            ({"part": with_part("frp", name="misc")}, "misc twice"),
            ({"part": with_part("persist", role="data")}, "persist and userdata are both the data"),
            ({"part": [dict(q, name="fsg") if q["name"] == "userdata" else q for q in part if q["name"] != "fsg"]},
             "fsg holds what no flash may write"),
            ({"part": [dict(q, name="modem") if q["name"] == "system" else q for q in part if q["name"] != "modem"]},
             "modem holds what no flash may write"),
            ({"part": with_part("dtbo", name="persistbak")}, "persistbak holds what no flash may write"),
            ({"part": with_part("frp", role="efs")}, "frp: a phone's own partition \\(efs\\) is one no flash writes"),
            ({"part": with_part("boot", name="boot_a")}, "boot_a: an A/B pair is named without its slot suffix"),
            ({"part": with_part("boot", ab=False)}, "no boot pair"),
            ({"part": with_part("system", ab=False)}, "the root is an A/B pair"),
            ({"part": with_part("misc", role="cache")}, "role 'cache' is not one of"),
            ({"part": with_part("misc", name="my-misc")}, "'my-misc' is not a partition name"),
            ({"part": with_part("misc", size=1000)}, "size is the partition's bytes"),
            ({"part": with_part("misc", start=0)}, "unknown 'start'"),
            ({"part": [q for q in part if q["role"] != "data"]}, "layout 'userdata' is not one this board's partitions allow \\(none\\)"),
            ({"part": "boot"}, "part is a list"),
            ({"slots": "state"}, "slots = \"state\" keeps the slot in the state partition: none"),
            ({"bootloader": "abl"}, "unknown 'bootloader'"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_partitions("x", self.board(**over))
        sku.check_partitions("x", self.board(part=with_part("misc", size=1 << 20)))
        with self.assertRaisesRegex(sku.Bad, "layout 'flat' is not one its partitions allow"):
            sku.plan(sku.load("boards", "oneplus-fajita"), "flat")
        with self.assertRaisesRegex(sku.Bad, "has no \\[partitions\\]"):
            sku.plan(sku.load("boards", "xiaomi-mido"))

    # Where U-Boot keeps the slot (43-phone-partitions.md §5, §8.2): AOSP's
    # bootloader_control in misc, Kario's record of the bootloader rules
    # after AOSP's structures; the emulator's U-Boot disk (qemu-uboot.py)
    # is the first board so.
    @staticmethod
    def uboot_board(**over):
        spec = importlib.util.spec_from_file_location("qemu_uboot", os.path.join(sku.FW, "yocto", "qemu-uboot.py"))
        q = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(q)
        b = q.board()
        return q, dict(b, partitions={**b["partitions"], "slots": "bootctl", **over})

    def test_bootctl(self):
        q, b = self.uboot_board()
        sku.check_boot("x", b)
        sku.check_partitions("x", b)
        rows = {n: (role, action, image) for n, role, action, image in sku.plan(b)}
        # A flash writes one slot as where ABL keeps it: the data and the
        # state partitions as for abl.
        self.assertEqual((rows["userdata"], rows["state"], rows["misc"]),
                         (("data", "keep", "-"), ("state", "erase", "-"), ("misc", "keep", "-")))
        self.assertEqual(sku.layouts(b["partitions"]), ["ab"])
        self.assertTrue(sku.partitions_conf(b).startswith(
            "# The board qemu-uboot's partitions by role (tools/sku.py, sku/boards/qemu-uboot.toml).\n"
            "slots=bootctl\nroot=system\ndata=userdata\nstate=state\nsuper=super\n"))
        r = dict(sku.resolve("oneplus-fajita-t9"))
        r["board"] = dict(r["board"], partitions=b["partitions"], boot=b["boot"])
        for line in ('PHONE_SLOT_KEEPER = "bootctl"', 'PHONE_ROOT_SLOTS = "system_a system_b"', 'PHONE_BOOT_SLOTS = "boot_a boot_b"'):
            self.assertIn(line, sku.conf(r))
        # misc as the bootloader rules and kario_boot's test driver lay it
        # out: bootloader_control in bootloader_message_ab, Kario's record
        # after it, both in the bootloader's space.
        h = read(sku.FW, "boot", "policy", "kario_bootpolicy.h")
        record = tuple(int(re.search(rf"^#define KBP_RECORD_{k} (\d+)$", h, re.M).group(1)) for k in ("OFFSET", "SIZE"))
        self.assertEqual(record, sku.MISC_RECORD)
        self.assertEqual((q.ABC_AT, q.RECORD_AT), (2048, sku.MISC_RECORD[0]))
        self.assertLessEqual(q.ABC_AT + 32, sku.MISC_AOSP_END)
        self.assertLessEqual(sku.MISC_AOSP_END, sku.MISC_RECORD[0])
        self.assertLessEqual(sum(sku.MISC_RECORD), sku.MISC_MIN)

    def test_bootctl_refused(self):
        _, b = self.uboot_board()
        part = b["partitions"]["part"]

        def with_part(which, **over):
            return [dict(q, **over) if q["name"] == which else q for q in part]

        for over, why in (
            ({"part": with_part("boot", ab=False)}, "slots = \"bootctl\": the bootloader starts boot_a or boot_b: no boot pair"),
            ({"part": [q for q in part if q["name"] != "misc"]}, "bootloader_control in misc: no misc partition"),
            ({"part": with_part("misc", name="bootmisc")}, "bootmisc: .* in the one partition named misc"),
            ({"part": with_part("misc", ab=True)}, "misc_a, _b: .* in the one partition named misc"),
            ({"part": [{k: v for k, v in q.items() if k != "size"} if q["name"] == "misc" else q for q in part]},
             "misc: slots = \"bootctl\": its size, at least 16384 bytes"),
            ({"part": with_part("misc", size=8192)}, "Kario's record after them \\(16 bytes at 4096\\)"),
            ({"part": with_part("misc", size=16384), "layout": "userdata"}, "layout 'userdata' is not one this board's partitions allow"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_partitions("x", dict(b, partitions={**b["partitions"], **over}))
        sku.check_partitions("x", dict(b, partitions={**b["partitions"], "part": with_part("misc", size=16384)}))

    # What the build takes by the slot keeper: the initramfs' program, the
    # bundle's boot slot, RAUC's backend, which the configuration needs.
    def test_what_the_build_takes_by_the_slot_keeper(self):
        def value(text, var, keeper, pn="rauc-conf", crypt=""):
            expr = re.search(rf'^{re.escape(var)} \??\+?\??= "\$\{{@(.*)\}}"$', text, re.M).group(1)
            v = {"PHONE_SLOT_KEEPER": keeper, "PHONE_SUPER": "", "PHONE_CRYPT": crypt, "PN": pn}
            return eval(expr, {"d": type("D", (), {"getVar": lambda self, name: v.get(name, "")})()})

        initramfs = read(sku.LAYER, "recipes-core", "images", "phone-initramfs.bb")
        bundles = [read(os.path.dirname(sku.RAUC_DIR), "..", "..", "recipes-phone", "phone-bundle", f)
                   for f in ("phone-bundle.bb", "phone-bundle-delta.bb")]
        conf = read(os.path.dirname(sku.RAUC_DIR), "rauc-conf.bbappend")
        for keeper, extra, boot, rdep in (("abl", "phone-sku-partitions phone-abslot", "boot", ""),
                                          ("bootctl", "phone-sku-partitions phone-bootctl", "boot", "phone-bootctl-rauc"),
                                          ("state", "", "", "")):
            self.assertEqual(value(initramfs, "PHONE_INITRAMFS_EXTRA", keeper), extra, keeper)
            for text in bundles:
                self.assertEqual(value(text, "PHONE_BUNDLE_BOOT", keeper), boot, keeper)
            self.assertEqual(value(conf, "RDEPENDS:${PN}", keeper), rdep, keeper)
        # A board whose user data is encrypted has its partitions.conf, crypt=
        # in it, whoever keeps the slot (the emulator's A/B disk too).
        for keeper, extra in (("abl", "phone-sku-partitions phone-abslot"),
                              ("bootctl", "phone-sku-partitions phone-bootctl"),
                              ("state", "phone-sku-partitions")):
            self.assertEqual(value(initramfs, "PHONE_INITRAMFS_EXTRA", keeper, crypt="iv_ino_lblk_64"), extra, keeper)
        self.assertRegex(initramfs, r'(?m)^PHONE_CRYPT \?\?= ""$')
        recipe = read(sku.LAYER, "recipes-phone", "phone-bootctl", "phone-bootctl_0.1.bb")
        self.assertIn('FILES:${PN}-rauc = "${nonarch_libdir}/phone/rauc-bootctl"', recipe)
        self.assertIn("install -m 0755 ${S}/rauc-bootctl ${D}${nonarch_libdir}/phone/", recipe)

    # Dynamic partitions (43-phone-partitions.md §7.2): the root pair as
    # logical partitions of one super partition, which the build writes
    # whole and the initramfs maps the slots from.
    def super_table(self, **over):
        return {"layout": "ab", "slots": "abl", "part": [
            {"name": "boot", "ab": True, "role": "boot"},
            {"name": "super", "role": "super", "size": 4 << 30},
            {"name": "system", "ab": True, "role": "root", "super": True, "size": 1 << 30},
            {"name": "userdata", "role": "data"},
            {"name": "modemst1", "role": "efs"},
        ], **over}

    def test_super(self):
        b = self.board(**self.super_table())
        sku.check_partitions("x", b)
        rows = {n: (role, action, image) for n, role, action, image in sku.plan(b)}
        self.assertEqual(rows["super"], ("super", "write", "super"))
        self.assertEqual((rows["system_a"], rows["system_b"]), (("root", "logical", "-"),) * 2)
        self.assertEqual({n for n, r in rows.items() if r[1] == "write"}, {"boot_a", "boot_b", "super"})
        self.assertEqual(sku.part_names(b, "root"), ["system_a", "system_b"])
        self.assertTrue(sku.partitions_conf(b).endswith("slots=abl\nroot=system\ndata=userdata\nstate=\nsuper=super\n"
                                                        "rescue_keys=volumedown power\n"))
        r = dict(sku.resolve("oneplus-fajita-t9"))
        r["board"] = b
        k = sku.conf(r)
        # A slot's group may hold half of what the metadata leaves, in whole MiB.
        for line in ('PHONE_ROOT_SLOTS = "system_a system_b"', 'PHONE_SUPER = "super"', f'PHONE_SUPER_SIZE = "{4 << 30}"',
                     f'PHONE_SUPER_SLOT_SIZE = "{1 << 30}"', f'PHONE_SUPER_GROUP_SIZE = "{2047 << 20}"',
                     'IMAGE_CLASSES += "phone-super"'):
            self.assertIn(line, k)
        self.assertNotIn("PHONE_AVB_SYSTEM", k)
        # The chroot kit lists GPT partitions: the logical ones are not.
        self.assertIn("KARIO_PARTITIONS='boot_a:boot boot_b:boot super:super userdata:data modemst1:efs'", sku.phone_env(r))
        # The userdata layout leaves super as it is.
        rows = {n: action for n, _, action, _ in sku.plan(b, "userdata")}
        self.assertEqual((rows["super"], rows["system_a"], rows["userdata"]), ("keep", "logical", "write"))
        # A board without super: nothing of it in what the build gets.
        self.assertNotIn("super", sku.partitions_conf(sku.load("boards", "oneplus-fajita")))
        self.assertNotIn("PHONE_SUPER", sku.conf(sku.resolve("oneplus-fajita-t9")))
        q = sku.load("boards", "qemuarm64")
        sku.check_partition_files("x", dict(q, partitions={**q["partitions"], "part": [
            {"name": "state", "role": "state"}, {"name": "super", "role": "super", "size": 3 << 30},
            {"name": "rootfs", "ab": True, "role": "root", "super": True, "size": 1 << 30}, {"name": "data", "role": "data"}]}))

    def test_super_refused(self):
        part = self.super_table()["part"]

        def with_part(which, **over):
            return [dict(q, **over) if q["name"] == which else q for q in part]

        for over, why in (
            ({"part": with_part("super", ab=True)}, "one super partition for both slots"),
            ({"part": [dict(q) for q in part if q["name"] != "super"] + [{"name": "super", "role": "super"}]},
             "the super partition's size"),
            ({"part": with_part("super", size=(2 << 30) + (1 << 20) - 4096)}, "need 2148532224 bytes, super has 2148528128"),
            ({"part": [q for q in part if q["name"] != "super"]}, "system: super = true, and no partition is the super"),
            ({"part": with_part("system", super=False)}, "the root pair is not in it"),
            ({"part": with_part("system", super="yes")}, "super is true or false"),
            ({"part": with_part("userdata", super=True)}, "only the root pair is a logical partition"),
            ({"part": with_part("system", size=(1 << 30) + 4096)}, "a logical partition's size, each slot's, is a multiple of 1 MiB"),
            ({"part": [{k: v for k, v in q.items() if k != "size"} if q["name"] == "system" else q for q in part]},
             "a logical partition's size"),
            ({"part": with_part("system", name="root")}, "not named root"),
            ({"part": with_part("super", name="modem")}, "modem holds what no flash may write"),
            ({"part": part + [{"name": "super2", "role": "super", "size": 1 << 30}]}, "super2 and super are both the super"),
            ({"part": part + [{"name": "system_a", "role": "android"}]}, "system_a twice"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_partitions("x", self.board(**self.super_table(part=over["part"])))

    # The reference phones (43-phone-partitions.md §8.8.3): one table for
    # the three; Kario's ABL checks the slot's vbmeta, chained to
    # vbmeta_system, so both pairs are written with the slot; the root
    # slots are in super.
    def test_the_reference_phones(self):
        ref, flip = sku.load("boards", "qcm6490-ref"), sku.load("boards", "qcm6490-flip")
        self.assertEqual(ref["partitions"], flip["partitions"])
        self.assertEqual((sku.avb_checker(ref), sku.avb_checker(flip)), ("bootloader", "bootloader"))
        sku.check_boot("x", ref)
        sku.check_partitions("x", ref)
        rows = {n: (role, action, image) for n, role, action, image in sku.plan(ref)}
        self.assertEqual({n: r[2] for n, r in rows.items() if r[1] == "write"},
                         {"boot_a": "abboot", "boot_b": "abboot", "vbmeta_a": "vbmeta", "vbmeta_b": "vbmeta",
                          "vbmeta_system_a": "vbmeta_system", "vbmeta_system_b": "vbmeta_system", "super": "super"})
        self.assertEqual({n for n, r in rows.items() if r[1] == "erase"}, {"state"})
        self.assertEqual((rows["system_a"], rows["system_b"]), (("root", "logical", "-"),) * 2)
        self.assertEqual([n for n, r in rows.items() if r[1] == "efs"], ["persist", "modemst1", "modemst2", "fsg", "fsc"])
        for n, r in rows.items():
            if sku.never(n):
                self.assertIn(r[1], ("keep", "efs"), n)
        # The userdata layout's boot image is in no vbmeta: it writes none.
        rows = {n: action for n, _, action, _ in sku.plan(ref, "userdata")}
        self.assertEqual({rows[n] for n in ("vbmeta_a", "vbmeta_b", "vbmeta_system_a", "vbmeta_system_b")}, {"keep"})
        self.assertTrue(sku.partitions_conf(ref).endswith("slots=abl\nroot=system\ndata=userdata\nstate=state\nsuper=super\n"
                                                          "avb=bootloader\nvbmeta=vbmeta\nvbmeta_system=vbmeta_system\n"
                                                          "rescue_keys=volumedown power\n"))
        for ident in ("ref-t9-qcm6490-4g", "ref-qwerty-qcm6490-4g", "ref-flip-qcm6490-4g"):
            k = sku.conf(sku.resolve(ident))
            for line in ('PHONE_SLOT_KEEPER = "abl"', 'PHONE_ROOT_SLOTS = "system_a system_b"', 'PHONE_BOOT_SLOTS = "boot_a boot_b"',
                         'PHONE_SUPER = "super"', f'PHONE_SUPER_SIZE = "{8 << 30}"', f'PHONE_SUPER_SLOT_SIZE = "{2 << 30}"',
                         f'PHONE_SUPER_GROUP_SIZE = "{4095 << 20}"', 'PHONE_AVB_SYSTEM = "vbmeta_system"',
                         'PHONE_VBMETA_SLOTS = "vbmeta_a vbmeta_b"', 'PHONE_VBMETA_SYSTEM_SLOTS = "vbmeta_system_a vbmeta_system_b"'):
                self.assertIn(line, k, ident)
        # The 6T keeps its vbmeta pair: no RAUC slots for it.
        self.assertNotIn("PHONE_VBMETA", sku.conf(sku.resolve("oneplus-fajita-t9")))
        # Where the initramfs checks the vbmeta, nothing is chained.
        unchecked = dict(ref, boot={"avb": "initramfs"}, partitions=dict(ref["partitions"], part=[
            dict(q, ab=False) if q["role"].startswith("vbmeta") else q for q in ref["partitions"]["part"]]))
        sku.check_partitions("x", unchecked)
        r = dict(sku.resolve("ref-t9-qcm6490-4g"), board=unchecked)
        self.assertNotIn("PHONE_AVB_SYSTEM", sku.conf(r))

    def test_vbmeta_refused(self):
        ref = sku.load("boards", "qcm6490-ref")
        part = ref["partitions"]["part"]

        def with_part(which, **over):
            return [dict(q, **over) if q["name"] == which else q for q in part]

        def board(boot=None, **over):
            b = dict(ref, partitions={**ref["partitions"], **over})
            return b if boot is None else dict(b, boot=boot)

        for b, why in (
            (board(boot={"avb": "abl"}), "avb 'abl' is not one of initramfs, bootloader"),
            (board(boot={"avb": "bootloader", "key": "avb"}), "unknown 'key'"),
            (board(boot="bootloader"), "\\[boot\\]: is a table"),
            ({k: v for k, v in ref.items() if k != "partitions"}, "checks the vbmeta of each slot: no \\[partitions\\]"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_boot("x", b)
        for over, why in (
            ({"part": with_part("vbmeta", ab=False)}, "checks the vbmeta of the slot it boots: no vbmeta pair"),
            ({"part": [q for q in part if q["role"] != "vbmeta"]}, "vbmeta_system is chained from the vbmeta: none"),
            ({"part": with_part("vbmeta_system", ab=False)}, "vbmeta_system: .* an A/B pair"),
            ({"part": part + [{"name": "vbmeta_vendor", "role": "vbmeta_system"}]},
             "vbmeta_vendor and vbmeta_system are both the vbmeta_system"),
            ({"part": with_part("vbmeta_system", role="vbmeta_sys")}, "role 'vbmeta_sys' is not one of"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_partitions("x", board(**over))
        # Where the initramfs alone checks (the 6T), the vbmeta is the
        # phone's as it came: one or a pair, never written.
        b = dict(board(part=with_part("vbmeta", ab=False)), boot={})
        sku.check_partitions("x", b)
        self.assertEqual({action for n, _, action, _ in sku.plan(b) if n.startswith("vbmeta")}, {"keep"})

    # The reference phones' metadata (43-phone-partitions.md §8.8.3, the
    # owner's insurance of 2026-12-19): Android's 16 MiB, reserved for the
    # key of an encryption layer under userdata. No layout writes, erases or
    # formats it, and nothing the initramfs or the build reads names it; the
    # bootloader wipes it with userdata by its name. No other board has one.
    def test_the_reference_phones_reserve_metadata(self):
        for b in ("qcm6490-ref", "qcm6490-flip"):
            board = sku.load("boards", b)
            sku.check_partitions("x", board)
            self.assertEqual([q for q in board["partitions"]["part"] if q["role"] == "reserved"],
                             [{"name": "metadata", "role": "reserved", "size": 16 << 20}], b)
            for layout in sku.LAYOUTS:
                self.assertIn(("metadata", "reserved", "keep", "-"), sku.plan(board, layout), (b, layout))
            self.assertNotIn("metadata", sku.partitions_conf(board), b)
        for ident in ("ref-t9-qcm6490-4g", "ref-qwerty-qcm6490-4g", "ref-flip-qcm6490-4g"):
            self.assertNotIn("metadata", sku.conf(sku.resolve(ident)), ident)
        for b in sku.names("boards"):
            if b not in ("qcm6490-ref", "qcm6490-flip"):
                part = sku.load("boards", b).get("partitions", {}).get("part", [])
                self.assertEqual([q["name"] for q in part if q["role"] == "reserved" or q["name"] == "metadata"], [], b)

    def test_reserved_refused(self):
        ref = sku.load("boards", "qcm6490-ref")
        part = ref["partitions"]["part"]

        def with_meta(**over):
            return [dict(q, **over) if q["name"] == "metadata" else q for q in part]

        for p, why in (
            (with_meta(name="spare"), r"spare: a reserved partition is one the bootloader wipes with the data partition by "
                                      r"its name \(metadata\), not a pair"),
            (with_meta(ab=True), r"metadata_a, _b: a reserved partition is one .*, not a pair"),
            ([{k: v for k, v in q.items() if k != "size"} if q["name"] == "metadata" else q for q in part],
             r"metadata: reserved, its size is what the table keeps for it \(size = <bytes>\)"),
            ([q for q in part if q["role"] != "data"], r"metadata is reserved, wiped with the data partition: none"),
            (part + [{"name": "metadata", "role": "reserved", "size": 4096}], "metadata twice"),
            (with_meta(role="reserve"), r"metadata: role 'reserve' is not one of .*, reserved$"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_partitions("x", dict(ref, partitions={**ref["partitions"], "part": p}))

    # Rescue mode's keys (43-phone-partitions.md §8.4): the board's own,
    # volume down and power without [input] rescue_keys, in
    # partitions.conf as phone-rescue names them.
    def test_rescue_keys(self):
        fajita = sku.load("boards", "oneplus-fajita")

        def keys(k):
            return dict(fajita, input={**fajita["input"], "rescue_keys": k})

        for ident in ("oneplus-fajita", "qcm6490-ref", "qcm6490-flip", "qemuarm64"):
            b = sku.load("boards", ident)
            self.assertNotIn("rescue_keys", b.get("input", {}), ident)
            sku.check_rescue_keys("x", b)
            self.assertEqual(sku.partitions_conf(b).splitlines()[-1], "rescue_keys=volumedown power", ident)
        b = keys(["vol-up", "power"])
        sku.check_rescue_keys("x", b)
        self.assertEqual(sku.partitions_conf(b).splitlines()[-1], "rescue_keys=volumeup power")
        b = keys(["vol-up", "vol-down", "power"])
        sku.check_rescue_keys("x", b)
        self.assertEqual(sku.partitions_conf(b).splitlines()[-1], "rescue_keys=volumeup volumedown power")
        # None the initramfs can read: the board says so.
        sku.check_rescue_keys("x", keys([]))
        self.assertEqual(sku.partitions_conf(keys([])).splitlines()[-1], "rescue_keys=")
        # The emulator's keys are the test's: any phone-rescue looks for.
        q = sku.load("boards", "qemuarm64")
        sku.check_rescue_keys("x", dict(q, input={"rescue_keys": ["up", "ok"]}))
        no_power = {k: v for k, v in fajita.items() if k != "power_key"}
        for b, why in (
            (keys(["vol-down", "camera"]), "no key 'camera' in keys.toml"),
            (keys(["vol-down", "ime"]), "'ime' \\(KEY_F6\\) is no key phone-rescue looks for"),
            (keys(["vol-down", "ok"]), "'ok' is not one of the board's own keys"),
            (no_power, "'power' is not one of the board's own keys"),
            (dict(keys(["vol-up", "vol-down"]), input={"keys": ["vol-up"], "rescue_keys": ["vol-up", "vol-down"]}),
             "'vol-down' is not one of the board's own keys"),
            (keys(["power"]), "rescue_keys 'power' alone: one key is held in a pocket"),
            (keys(["power", "power"]), "keys.toml's names, once each"),
            (keys("vol-down power"), "keys.toml's names, once each"),
            ({k: v for k, v in keys(["vol-down", "power"]).items() if k != "partitions"},
             "rescue_keys without \\[partitions\\]"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_rescue_keys("x", b)
        # A board without rescue mode (no A/B disk) has nothing to check.
        sku.check_rescue_keys("x", sku.load("boards", "xiaomi-mido"))
        sku.check_input_devices("x", dict(sku.load("boards", "qcm6490-ref"), input={"rescue_keys": ["vol-down", "power"]}))

    # The names partitions.conf gives the initramfs are the ones phone-rescue
    # looks for (its keyNames) and the rescue script takes.
    def test_rescue_names_are_phone_rescues(self):
        with open(os.path.join(sku.FW, "cmd", "phone-rescue", "main.go")) as f:
            go = f.read()
        table = go[go.index("var keyNames = map[string]int{"):]
        table = table[:table.index("\n}\n")]
        names = dict((n, int(c)) for n, c in re.findall(r'"([a-z]+)": ([0-9]+)', table))
        self.assertEqual(set(sku.RESCUE_NAMES.values()), set(names))
        for key, (const, code) in sku.keys().items():
            if const in sku.RESCUE_NAMES:
                self.assertEqual(names[sku.RESCUE_NAMES[const]], code, key)
        with open(os.path.join(sku.FW, "yocto", "meta-phone", "recipes-phone", "phone-ota", "files", "rescue")) as f:
            m = re.search(r'^RESCUE_NAMES="([a-z ]+)"$', f.read(), re.M)
        self.assertEqual(set(m.group(1).split()), set(names))

    # The table 43-phone-partitions.md §8.8.3 shows is the board files'.
    def test_the_docs_show_the_reference_table(self):
        want = sku.load("boards", "qcm6490-ref")["partitions"]
        for doc in (("docs", "43-phone-partitions.md"), ("docs", "en", "43-phone-partitions.md")):
            blocks = re.findall(r"^```toml\n(.*?)^```", read(sku.FW, *doc), re.M | re.S)
            self.assertEqual([tomllib.loads(t)["partitions"] for t in blocks if "vbmeta_system" in t], [want], doc)

    # One list of what no flash writes, in tools/sku.py and in the flash
    # script, which does not trust the table for it.
    def test_never_is_the_flash_scripts(self):
        text = read(sku.FW, "yocto", "fajita-flash.sh")
        m = re.search(r'^NEVER="([^"]*)"', text, re.M)
        self.assertEqual(set(m.group(1).replace("\\\n", " ").split()), set(sku.NEVER))

    # The emulator's board is its A/B disk's partitions and RAUC's slots;
    # a difference is refused.
    def test_the_emulators_disk(self):
        b = sku.load("boards", "qemuarm64")
        sku.check_partition_files("x", b)
        part = [dict(q, name="system") if q["role"] == "root" else q for q in b["partitions"]["part"]]
        with self.assertRaisesRegex(sku.Bad, "phone-ab.wks.in data, rootfs_a, rootfs_b, state"):
            sku.check_partition_files("x", dict(b, partitions={**b["partitions"], "part": part}))

    def rauc_confs(self, old, new):
        """A copy of RAUC's two configurations with old put new in each,
        for sku.RAUC_DIR."""
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        for name in ("system.conf", "system-abl.conf.in"):
            text = read(sku.RAUC_DIR, name)
            self.assertIn(old, text, name)
            with open(os.path.join(d, name), "w") as f:
                f.write(text.replace(old, new))
        return mock.patch.object(sku, "RAUC_DIR", d)

    # RAUC's block hash indexes (1/128 of a slot's image each, three of a
    # full slot while it installs) are on the data partition, its status on
    # the state partition (25-system-update.md §1). Where both were in the
    # state partition (before 2026-12-14), the emulator's 16 MiB had no room
    # for its 1 GiB slots' indexes, the reference boards' none for their 2 GiB
    # ones'; the 6T, whose /var/lib/slots is on userdata, is not checked.
    def test_rauc_indexes_where_there_is_room(self):
        self.assertEqual(sku.wks_sizes(), {"state": 16 << 20, "rootfs_a": 1 << 30, "rootfs_b": 1 << 30, "data": 256 << 20})
        boards = {s: sku.resolve(s)["board"] for s in ("qemu-t9", "ref-t9-qcm6490-4g", "ref-flip-qcm6490-4g", "oneplus-fajita-t9")}
        for s, b in boards.items():
            sku.check_rauc_room(s, b)
        old = "data-directory=/var/lib/slots/rauc\n"
        with self.rauc_confs("data-directory=/var/lib/rauc\nstatusfile=/var/lib/slots/rauc.raucs\n", old):
            for s, want in (("qemu-t9", r"system\.conf: the state partition \(16 MiB\) has no room for its own 6 MiB and "
                                        r"RAUC's block hash indexes \(data-directory /var/lib/slots/rauc\): 3 of 8 MiB, "
                                        r"1/128 of a full 1024 MiB root slot .*: 30 MiB in all"),
                            ("ref-t9-qcm6490-4g", r"system-abl\.conf\.in: the state partition \(16 MiB\) has no room .* "
                                                  r"3 of 16 MiB, 1/128 of a full 2048 MiB root slot .*: 54 MiB in all"),
                            ("ref-flip-qcm6490-4g", r"54 MiB in all")):
                with self.assertRaisesRegex(sku.Bad, want):
                    sku.check_rauc_room(s, boards[s])
            sku.check_rauc_room("x", boards["oneplus-fajita-t9"])
        # The indexes on the data partition and the status with them: an
        # install fails where RAUC cannot write the status.
        with self.rauc_confs("statusfile=/var/lib/slots/rauc.raucs\n", ""):
            with self.assertRaisesRegex(sku.Bad, r"RAUC's status /var/lib/rauc/central\.raucs is not on the state partition"):
                sku.check_rauc_room("x", boards["qemu-t9"])
            sku.check_rauc_room("x", boards["oneplus-fajita-t9"])
        with self.rauc_confs("data-directory=/var/lib/rauc\n", "data-directory=/data/rauc\n"):
            with self.assertRaisesRegex(sku.Bad, r"data-directory /data/rauc: RAUC's block hash indexes go on the state partition"):
                sku.check_rauc_room("x", boards["oneplus-fajita-t9"])
        # A board's own sizes: a state partition with room for the indexes
        # and its own takes them; a data partition without room does not.
        ref = boards["ref-t9-qcm6490-4g"]
        sized = lambda **size: dict(ref, partitions={**ref["partitions"], "part": [  # noqa: E731
            dict(q, size=size[q["role"]]) if q["role"] in size else q for q in ref["partitions"]["part"]]})
        with self.rauc_confs("data-directory=/var/lib/rauc\nstatusfile=/var/lib/slots/rauc.raucs\n", old):
            sku.check_rauc_room("x", sized(state=54 << 20))
            with self.assertRaisesRegex(sku.Bad, r"the state partition \(48 MiB\)"):
                sku.check_rauc_room("x", sized(state=48 << 20))
        with self.assertRaisesRegex(sku.Bad, r"the data partition \(32 MiB\) has no room for RAUC's block hash indexes "
                                             r"\(data-directory /var/lib/rauc\): 3 of 16 MiB, .*: 48 MiB in all"):
            sku.check_rauc_room("x", sized(data=32 << 20))
        with self.assertRaisesRegex(sku.Bad, r"the state partition \(4 MiB\) has no room for its own 6 MiB: 6 MiB in all"):
            sku.check_rauc_room("x", sized(state=4 << 20))
        # The state's own room holds the Shell's before an update.
        space = re.search(r"^const updateSpace = (\d+) << 20$", read(sku.FW, "shell", "update.go"), re.M)
        self.assertLess(int(space.group(1)) << 20, sku.STATE_ROOM)

    # RAUC's configuration where the bootloader keeps the slot: the board's
    # root and boot pairs and the keeper's backend, filled in by
    # rauc-conf.bbappend; ABL's (the 6T) and U-Boot's (the emulator's U-Boot
    # disk).
    def test_rauc_where_the_bootloader_keeps_the_slot(self):
        for board, backend in ((sku.resolve("oneplus-fajita-t9")["board"], "rauc-abl"),
                               (self.uboot_board()[1], "rauc-bootctl")):
            names = sku.part_names(board, "root") + sku.part_names(board, "boot")
            rc, conf, err = self.rauc_install(PHONE_SLOT_KEEPER=board["partitions"]["slots"],
                                              PHONE_ROOT_SLOTS=" ".join(names[:2]), PHONE_BOOT_SLOTS=" ".join(names[2:]))
            self.assertEqual(rc, 0, err)
            self.assertEqual(re.findall(r"^device=/dev/disk/by-partlabel/(\S+)$", conf, re.M), names)
            self.assertIn(f"bootloader-custom-backend=/usr/lib/phone/{backend}\n", conf)
            self.assertEqual(re.findall(r"^parent=(\S+)$", conf, re.M), ["rootfs.0", "rootfs.1"])
            self.assertIn("compatible=kario-qemuarm64\n", conf)
            self.assertNotIn("@", conf)
        rc, _, err = self.rauc_install(PHONE_SLOT_KEEPER="uboot")
        self.assertEqual(rc, 1)
        self.assertIn("PHONE_SLOT_KEEPER is state, abl or bootctl", err)

    # Where the bootloader verifies the slot (the reference phones,
    # 43-phone-partitions.md §8.8.3): vbmeta and vbmeta_system are child
    # slots of the root slots, in the first release's system.conf; the
    # bundles carry their images.
    def test_rauc_vbmeta_slots(self):
        r = sku.resolve("ref-t9-qcm6490-4g")
        var = dict(re.findall(r'^(PHONE_\w+) = "(.*)"$', sku.conf(r), re.M))
        rc, conf, err = self.rauc_install(**{k: var[k] for k in ("PHONE_SLOT_KEEPER", "PHONE_ROOT_SLOTS", "PHONE_BOOT_SLOTS",
                                                                 "PHONE_SUPER", "PHONE_VBMETA_SLOTS", "PHONE_VBMETA_SYSTEM_SLOTS")})
        self.assertEqual(rc, 0, err)
        cp = configparser.ConfigParser()
        cp.read_string(conf)
        slots = {s: dict(cp[s]) for s in cp.sections() if s.startswith("slot.")}
        self.assertEqual(slots, {
            "slot.rootfs.0": {"device": "/dev/mapper/system_a", "type": "raw", "bootname": "a"},
            "slot.rootfs.1": {"device": "/dev/mapper/system_b", "type": "raw", "bootname": "b"},
            "slot.boot.0": {"device": "/dev/disk/by-partlabel/boot_a", "type": "raw", "parent": "rootfs.0"},
            "slot.boot.1": {"device": "/dev/disk/by-partlabel/boot_b", "type": "raw", "parent": "rootfs.1"},
            "slot.vbmeta.0": {"device": "/dev/disk/by-partlabel/vbmeta_a", "type": "raw", "parent": "rootfs.0"},
            "slot.vbmeta.1": {"device": "/dev/disk/by-partlabel/vbmeta_b", "type": "raw", "parent": "rootfs.1"},
            "slot.vbmeta_system.0": {"device": "/dev/disk/by-partlabel/vbmeta_system_a", "type": "raw", "parent": "rootfs.0"},
            "slot.vbmeta_system.1": {"device": "/dev/disk/by-partlabel/vbmeta_system_b", "type": "raw", "parent": "rootfs.1"},
        })
        boards = dict(PHONE_SLOT_KEEPER="abl", PHONE_ROOT_SLOTS="system_a system_b", PHONE_BOOT_SLOTS="boot_a boot_b")
        for extra, why in (({"PHONE_VBMETA_SLOTS": "vbmeta_a"}, "the vbmeta slots name two partitions, not 'vbmeta_a'"),
                           ({"PHONE_VBMETA_SYSTEM_SLOTS": "vbmeta_system_a vbmeta_system_b"},
                            "vbmeta_system slots without the vbmeta slots"),
                           ({"PHONE_SLOT_KEEPER": "state", "PHONE_ROOT_SLOTS": "rootfs_a rootfs_b", "PHONE_BOOT_SLOTS": "",
                             "PHONE_VBMETA_SLOTS": "vbmeta_a vbmeta_b"}, "the state partition keeps the vbmeta")):
            rc, _, err = self.rauc_install(**{**boards, **extra})
            self.assertEqual(rc, 1, why)
            self.assertIn(why, err)
        # The bundles: the vbmeta images as those slots' images.
        for f in ("phone-bundle.bb", "phone-bundle-delta.bb"):
            text = read(os.path.dirname(sku.RAUC_DIR), "..", "..", "recipes-phone", "phone-bundle", f)
            expr = re.search(r'^PHONE_BUNDLE_VBMETA = "\$\{@(.*)\}"$', text, re.M).group(1)
            for v, want in ((var, "vbmeta vbmeta_system"), ({"PHONE_VBMETA_SLOTS": "vbmeta_a vbmeta_b"}, "vbmeta"), ({}, "")):
                self.assertEqual(eval(expr, {"d": type("D", (), {"getVar": lambda self, name, v=v: v.get(name, "")})()}), want, f)
            self.assertIn('RAUC_BUNDLE_SLOTS = "rootfs ${PHONE_BUNDLE_BOOT} ${PHONE_BUNDLE_VBMETA}"', text)
            for c, suffix in (("vbmeta", "vbmeta"), ("vbmeta_system", "vbmeta_system")):
                self.assertIn(f'RAUC_SLOT_{c}[file] = "phone-image${{IMAGE_MACHINE_SUFFIX}}${{IMAGE_NAME_SUFFIX}}.{suffix}"', text)
                self.assertIn(f'RAUC_SLOT_{c}[rename] = "{c}.img"', text)

    def rauc_install(self, **var):
        """rauc-conf.bbappend's do_install:append run with var for its
        variables: (exit status, system.conf, errors); the directories it
        made with their modes in self.rauc_dirs."""
        append = read(os.path.dirname(sku.RAUC_DIR), "rauc-conf.bbappend")
        body = re.search(r"^do_install:append\(\) \{\n(.*?)^\}", append, re.M | re.S).group(1)
        with tempfile.TemporaryDirectory() as d:
            os.makedirs(os.path.join(d, "usr", "lib", "rauc"))
            with open(os.path.join(d, "usr", "lib", "rauc", "system.conf"), "w") as f:
                f.write(read(sku.RAUC_DIR, "system.conf"))
            var = {"PHONE_SLOT_KEEPER": "state", "PHONE_ROOT_SLOTS": "rootfs_a rootfs_b", "PHONE_BOOT_SLOTS": "",
                   "PHONE_SUPER": "", "PHONE_VERSION": "", "MACHINE": "qemuarm64", "UNPACKDIR": sku.RAUC_DIR,
                   "PHONE_VBMETA_SLOTS": "", "PHONE_VBMETA_SYSTEM_SLOTS": "", "D": d, "nonarch_libdir": "/usr/lib",
                   "localstatedir": "/var", **var}
            script = re.sub(r"\$\{(\w+)\}", lambda m: var[m.group(1)], body)
            r = subprocess.run(["sh", "-ec", 'bbfatal() { echo "$*" >&2; exit 1; }\n' + script], capture_output=True, text=True)
            self.rauc_dirs = {os.path.relpath(os.path.join(top, n), d): os.stat(os.path.join(top, n)).st_mode & 0o7777
                              for top, dirs, _ in os.walk(d) for n in dirs}
            return r.returncode, read(d, "usr", "lib", "rauc", "system.conf"), r.stderr

    # RAUC's data directory is in the image too: where the data partition
    # does not mount, /var/lib is the root's, read-only, and RAUC does not
    # start without it.
    def test_rauc_data_directory_in_the_image(self):
        for keeper in ({}, {"PHONE_SLOT_KEEPER": "abl", "PHONE_ROOT_SLOTS": "system_a system_b",
                            "PHONE_BOOT_SLOTS": "boot_a boot_b"}):
            rc, conf, err = self.rauc_install(**keeper)
            self.assertEqual(rc, 0, err)
            data_dir = re.search(r"^data-directory=(\S+)$", conf, re.M).group(1)
            self.assertEqual(self.rauc_dirs.get(data_dir.lstrip("/")), 0o700, (data_dir, self.rauc_dirs))
        self.assertIn('FILES:${PN} += "${localstatedir}/lib/rauc"\n', read(os.path.dirname(sku.RAUC_DIR), "rauc-conf.bbappend"))

    # A build before 2026-12-14 kept RAUC's data directory, its status
    # central.raucs beside the block hash indexes, in /var/lib/slots
    # (43-phone-partitions.md §3.4). As rauc.service starts, the drop-in
    # rauc_%.bbappend installs has rauc-olddir move that status to RAUC's
    # status file where there is none yet and remove the rest; nothing else
    # of the persistent area changes, a status that does not move keeps the
    # directory, and a failure never keeps RAUC from starting.
    def test_an_earlier_builds_rauc_directory_goes(self):
        append = read(os.path.dirname(sku.RAUC_DIR), "rauc_%.bbappend")
        body = re.search(r"^do_install:append\(\) \{\n(.*?)^\}", append, re.M | re.S).group(1)
        service = re.search(r'^FILES:\$\{PN\}-service \+= "(.*)"$', append, re.M).group(1).split()
        self.assertIn("${nonarch_libdir}/phone/rauc-olddir", service)
        tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, tmp)
        d = os.path.join(tmp, "image")
        var = {"D": d, "UNPACKDIR": sku.RAUC_DIR, "systemd_system_unitdir": "/usr/lib/systemd/system",
               "nonarch_libdir": "/usr/lib", "nonarch_base_libdir": "/usr/lib", "datadir": "/usr/share"}
        # RAUC's own D-Bus policy, as its do_install leaves it for the append's guard.
        policy = os.path.join(d, "usr", "share", "dbus-1", "system.d", "de.pengutronix.rauc.conf")
        os.makedirs(os.path.dirname(policy))
        with open(policy, "w") as f:
            f.write("<busconfig>\n  <!-- This config allows anyone to control rauc -->\n</busconfig>\n")
        subprocess.run(["sh", "-ec", re.sub(r"\$\{(\w+)\}", lambda m: var[m.group(1)], body)], check=True)
        self.assertEqual(read(policy), read(sku.RAUC_DIR, "de.pengutronix.rauc.conf"))
        drop_in = read(d, "usr", "lib", "systemd", "system", "rauc.service.d", "phone-olddir.conf")
        self.assertIn("[Service]\n", drop_in)
        self.assertEqual(re.findall(r"^ExecStartPre=(.*)$", drop_in, re.M), ["-/usr/lib/phone/rauc-olddir"])
        prog = os.path.join(d, "usr", "lib", "phone", "rauc-olddir")
        self.assertEqual(os.stat(prog).st_mode & 0o7777, 0o755)
        # Its persistent area and its status file are both configurations',
        # and the data directory it removes is neither's.
        slots = re.search(r"^dir=\$\{PHONE_SLOTS:-(\S+)\}$", read(prog), re.M).group(1)
        for name in ("system.conf", "system-abl.conf.in"):
            conf = read(sku.RAUC_DIR, name)
            self.assertEqual(re.findall(r"^statusfile=(\S+)$", conf, re.M), [slots + "/rauc.raucs"], name)
            data_dir = re.search(r"^data-directory=(\S+)$", conf, re.M).group(1)
            self.assertFalse((data_dir + "/").startswith(slots + "/rauc/"), name)

        def run(files, path=os.environ["PATH"]):
            area = tempfile.mkdtemp(dir=tmp)
            for p, data in files.items():
                os.makedirs(os.path.dirname(os.path.join(area, p)), exist_ok=True)
                with open(os.path.join(area, p), "wb") as f:
                    f.write(data)
            r = subprocess.run(["sh", prog], env={**os.environ, "PHONE_SLOTS": area, "PATH": path},
                               capture_output=True, text=True)
            left = {}
            for top, _, names in os.walk(area):
                for n in names:
                    with open(os.path.join(top, n), "rb") as f:
                        left[os.path.relpath(os.path.join(top, n), area)] = f.read()
            return r.returncode, r.stdout, left

        kept = {"boot": b"slot=b\ngood=b\ntries=0\nbooted=b\n", "boot.bak": b"slot=b\ngood=b\ntries=0\nbooted=b\n",
                "rootfs_a.verity": b"root_hash=" + b"1" * 64 + b"\n", "rootfs_a.verity.sig": b"sig a",
                "rootfs_b.verity": b"root_hash=" + b"2" * 64 + b"\n", "rootfs_b.verity.sig": b"sig b",
                "vbmeta_a.img": b"AVB0a", "vbmeta_b.img": b"AVB0b", "rootfs_b.good": b"good", "rollback_index": b"0\n",
                "rescue": b"1\n", "lang": b"zh-Hans\n", "wipe/request": b"kario-wipe/1 shell 0\n"}
        central = b"[slot.rootfs.0]\nbundle.version=0.5\n\n[slot.rootfs.1]\nbundle.version=0.6\n"
        old = {"rauc/central.raucs": central, "rauc/slot.rootfs.0/hash-ab12/block-hash-index": os.urandom(8192),
               "rauc/slot.rootfs.1/hash-cd34/block-hash-index": os.urandom(8192),
               "rauc/slot.rootfs.1/hash-unknown/block-hash-index": os.urandom(8192)}
        rc, out, left = run({**kept, **old})
        self.assertEqual((rc, left), (0, {**kept, "rauc.raucs": central}), out)
        self.assertRegex(out, r"^RAUC's status from an earlier build moved: \S+/rauc/central\.raucs to \S+/rauc\.raucs\n"
                              r"RAUC's directory from an earlier build removed: \S+/rauc, \d+ KiB\n$")
        # A status file of RAUC's own already: kept, the old one goes.
        newer = b"[slot.rootfs.0]\nbundle.version=0.7\n"
        rc, out, left = run({**kept, "rauc.raucs": newer, **old})
        self.assertEqual((rc, left), (0, {**kept, "rauc.raucs": newer}), out)
        self.assertRegex(out, r"^RAUC's directory from an earlier build removed: \S+/rauc, \d+ KiB\n$")
        # Only indexes: they go, and no status is made up.
        rc, _, left = run({**kept, **{p: v for p, v in old.items() if p != "rauc/central.raucs"}})
        self.assertEqual((rc, left), (0, kept))
        # Nothing of an earlier build: nothing changes, nothing said.
        self.assertEqual(run(kept), (0, "", kept))
        # The status does not move: all stays for the next start.
        bin_dir = os.path.join(tmp, "bin")
        os.makedirs(bin_dir)
        with open(os.path.join(bin_dir, "mv"), "w") as f:
            f.write("#!/bin/sh\nexit 1\n")
        os.chmod(os.path.join(bin_dir, "mv"), 0o755)
        rc, out, left = run({**kept, **old}, bin_dir + os.pathsep + os.environ["PATH"])
        self.assertEqual((rc, out, left), (1, "", {**kept, **old}))

    # A super board's root slots are written through their dm-linear
    # devices, which phone-initramfs maps (slot-super); its boot slots by
    # GPT name as on any board.
    def test_rauc_on_a_super_board(self):
        devices = lambda conf: re.findall(r"^device=(\S+)$", conf, re.M)  # noqa: E731
        self.assertEqual(devices(self.rauc_install()[1]), ["/dev/disk/by-partlabel/rootfs_a", "/dev/disk/by-partlabel/rootfs_b"])
        rc, conf, err = self.rauc_install(PHONE_SUPER="super")
        self.assertEqual((rc, devices(conf)), (0, ["/dev/mapper/rootfs_a", "/dev/mapper/rootfs_b"]), err)
        self.assertIn("compatible=kario-qemuarm64\n", conf)
        rc, conf, err = self.rauc_install(PHONE_SLOT_KEEPER="abl", PHONE_ROOT_SLOTS="system_a system_b",
                                          PHONE_BOOT_SLOTS="boot_a boot_b", PHONE_SUPER="super")
        self.assertEqual((rc, devices(conf)), (0, ["/dev/mapper/system_a", "/dev/mapper/system_b",
                                                   "/dev/disk/by-partlabel/boot_a", "/dev/disk/by-partlabel/boot_b"]), err)
        rc, conf, err = self.rauc_install(PHONE_ROOT_SLOTS="system_a system_b", PHONE_SUPER="super")
        self.assertEqual(rc, 1)
        self.assertIn("are not the two root slots of system.conf", err)

    def test_the_command(self):
        out = subprocess.run([sys.executable, os.path.join(sku.FW, "tools", "sku.py"), "partitions", "oneplus-fajita", "ab"],
                             capture_output=True, text=True)
        self.assertEqual(out.returncode, 0, out.stderr)
        lines = out.stdout.splitlines()
        self.assertEqual(lines[0], "# oneplus-fajita: layout ab, slots abl")
        self.assertIn("system_a root write slot", lines)
        self.assertIn("persist efs efs -", lines)
        out = subprocess.run([sys.executable, os.path.join(sku.FW, "tools", "sku.py"), "partitions", "oneplus-fajita", "flat"],
                             capture_output=True, text=True)
        self.assertEqual(out.returncode, 1)
        self.assertIn("layout 'flat' is not one", out.stderr)


class PartitionXMLTest(unittest.TestCase):
    """A board's [partitions] against the vendor's partition.xml
    (43-phone-partitions.md §8.5): a hand-written table for qcm6490-ref in
    ptool's format (tools/testdata), then one change at a time."""

    XML = os.path.join(sku.FW, "tools", "testdata", "qcm6490-ref-partition.xml")

    def setUp(self):
        self.board = sku.load("boards", "qcm6490-ref")
        self.text = read(self.XML)

    def table(self, text):
        fd, path = tempfile.mkstemp(suffix=".xml")
        with os.fdopen(fd, "w") as f:
            f.write(text)
        self.addCleanup(os.unlink, path)
        return path

    def changed(self, old, new, board=None):
        self.assertIn(old, self.text)
        return lambda: sku.check_partition_xml("x", board or self.board, self.table(self.text.replace(old, new, 1)))

    def with_parts(self, *extra, **sizes):
        parts = [dict(q, size=sizes[q["name"]]) if q["name"] in sizes else q for q in self.board["partitions"]["part"]]
        return dict(self.board, partitions=dict(self.board["partitions"], part=parts + list(extra)))

    def test_the_reference_boards_table(self):
        self.assertEqual(sku.check_partition_xml("x", self.board, self.XML), 26)
        self.assertEqual(sku.check_partition_xml("x", sku.load("boards", "qcm6490-flip"), self.XML), 26)
        t = sku.partition_xml(self.XML)
        self.assertEqual(t["boot_a"], [(0, 64 << 20)])
        self.assertEqual(t["metadata"], [(0, 16 << 20)])
        self.assertEqual(t["userdata"], [(0, None)])
        self.assertEqual(t["xbl_b"], [(2, 3584 << 10)])
        self.assertEqual(t["fsc"], [(5, 128 << 10)])

    def test_every_partition_with_the_boards_size(self):
        with self.assertRaisesRegex(sku.Bad, r"\n  state: not in the table"):
            self.changed('<partition label="state" ', '<partition label="spare" ')()
        with self.assertRaisesRegex(sku.Bad, r"boot_a: the board gives 67108864 bytes, the table 33554432 bytes"):
            self.changed('label="boot_a" size_in_kb="65536"', 'label="boot_a" size_in_kb="32768"')()
        with self.assertRaisesRegex(sku.Bad, r"super: the board gives 8589934592 bytes, the table no size"):
            self.changed('label="super" size_in_kb="8388608"', 'label="super" size_in_kb="0"')()
        # Vendor-sized partitions are compared with nothing, but a pair's halves with each other.
        with self.assertRaisesRegex(sku.Bad, r"modem_a and modem_b are not the same size \(188743680 and 94371840 bytes\)"):
            self.changed('label="modem_b" size_in_kb="184320"', 'label="modem_b" size_in_kb="92160"')()

    def test_both_halves_of_a_pair(self):
        with self.assertRaisesRegex(sku.Bad, r"vbmeta_system_b: not in the table, its other half is: an A/B pair has both"):
            self.changed('<partition label="vbmeta_system_b" ', '<partition label="vbmeta_system_c" ')()

    def test_nothing_on_the_never_list_added_or_resized(self):
        with self.assertRaisesRegex(sku.Bad, r"keymaster_a: on the NEVER list and not in the vendor's table: the board "
                                    r"cannot add it\n  keymaster_b: on the NEVER list"):
            sku.check_partition_xml("x", self.with_parts({"name": "keymaster", "ab": True, "role": "firmware"}), self.XML)
        with self.assertRaisesRegex(sku.Bad, r"xbl_a: on the NEVER list: the board gives 4194304 bytes, the vendor's table "
                                    r"3670016 bytes: the board cannot resize it"):
            sku.check_partition_xml("x", self.with_parts(xbl=4 << 20), self.XML)
        self.assertEqual(sku.check_partition_xml("x", self.with_parts(xbl=3584 << 10), self.XML), 26)

    def test_karios_partitions_on_the_lun_of_the_data_partition(self):
        moved = self.text.replace('    <partition label="state" size_in_kb="16384" readonly="false" filename="" '
                                 'type="0FC63DAF-8483-4772-8E79-3D69D8477DE4"/>\n', "")
        moved = moved.replace('    <partition label="devinfo"', '    <partition label="state" size_in_kb="16384"/>\n'
                              '    <partition label="devinfo"')
        with self.assertRaisesRegex(sku.Bad, r"state: on LUN 4, Kario's partitions are on LUN 0 with userdata"):
            sku.check_partition_xml("x", self.board, self.table(moved))
        # The vendor's rows are where the vendor puts them: persist on LUN 0, the EFS on LUN 5.
        self.assertIn('LUN 5 -->\n  <physical_partition>\n    <partition label="modemst1"', self.text)

    # The reserved metadata is one of Kario's rows: in the table, of the
    # board's size, on the LUN of userdata (which the bootloader wipes it with).
    def test_the_reserved_metadata_partition(self):
        row = '    <partition label="metadata" size_in_kb="16384" readonly="false" filename="" ' \
              'type="0FC63DAF-8483-4772-8E79-3D69D8477DE4"/>\n'
        self.assertIn(row, self.text)
        with self.assertRaisesRegex(sku.Bad, r"\n  metadata: not in the table$"):
            sku.check_partition_xml("x", self.board, self.table(self.text.replace(row, "")))
        with self.assertRaisesRegex(sku.Bad, r"metadata: the board gives 16777216 bytes, the table 8388608 bytes"):
            self.changed('label="metadata" size_in_kb="16384"', 'label="metadata" size_in_kb="8192"')()
        moved = self.text.replace(row, "").replace('    <partition label="modemst1"', row + '    <partition label="modemst1"')
        with self.assertRaisesRegex(sku.Bad, r"metadata: on LUN 5, Kario's partitions are on LUN 0 with userdata"):
            sku.check_partition_xml("x", self.board, self.table(moved))

    # metadata's 16 MiB come out of userdata, the last row of LUN 0 that grows
    # to its end, in the rows ptool wrote for the table (tools/testdata):
    # state, metadata and userdata one after another, nothing else moved.
    # On the smaller module's 64 GB (24-sku-framework.md §9.2.2) the rows
    # before it and the other LUNs still leave userdata the 50 GB
    # 43-phone-partitions.md §8.8.3 estimates (the vendor's rows here are an
    # illustration).
    def test_userdata_after_metadata(self):
        raw = os.path.join(os.path.dirname(self.XML), "qcm6490-ref-rawprogram0.xml")
        rows = {e.get("label"): e.attrib for e in ET.parse(raw).getroot().iter("program")}
        sector = int(rows["userdata"]["SECTOR_SIZE_IN_BYTES"])
        start = {n: int(r["start_sector"]) for n, r in rows.items() if r["start_sector"].isdigit()}
        count = {n: int(r["num_partition_sectors"]) for n, r in rows.items()}
        self.assertEqual(count["metadata"] * sector, 16 << 20)
        self.assertEqual(start["metadata"], start["state"] + count["state"])
        self.assertEqual(start["userdata"], start["metadata"] + count["metadata"])
        self.assertEqual(count["userdata"], 0)
        self.assertEqual(max(start, key=start.get), "userdata")
        table = sku.partition_xml(self.XML)
        luns = 1 + max(lun for found in table.values() for lun, _ in found)
        gpts = (count["PrimaryGPT"] + count["BackupGPT"]) * sector
        others = sum(size or 0 for found in table.values() for lun, size in found if lun)
        left = 64 * 10**9 - start["userdata"] * sector - luns * gpts - others
        self.assertGreater(left, 50 * 10**9)

    def test_a_logical_partition_is_not_in_the_gpt(self):
        with self.assertRaisesRegex(sku.Bad, r"system_a is a logical partition in super, not one of the GPT"):
            self.changed('<partition label="state" ', '<partition label="system_a" size_in_kb="4" />\n'
                         '    <partition label="state" ')()

    def test_a_label_twice(self):
        with self.assertRaisesRegex(sku.Bad, r"xbl_a: 2 times in the table \(LUNs 1, 2\)"):
            self.changed('<partition label="xbl_b" ', '<partition label="xbl_a" size_in_kb="3584"/>\n'
                         '    <partition label="xbl_b" ')()

    def test_every_problem_at_once(self):
        two = self.text.replace('label="boot_b" size_in_kb="65536"', 'label="boot_b" size_in_kb="1"')
        two = two.replace('<partition label="frp" ', '<partition label="frq" ')
        with self.assertRaises(sku.Bad) as e:
            sku.check_partition_xml("x", self.board, self.table(two))
        self.assertIn("boot_b: the board gives 67108864 bytes, the table 1024 bytes", str(e.exception))
        self.assertIn("frp: not in the table", str(e.exception))

    def test_a_file_that_is_not_a_partition_table(self):
        for text, want in (("<configuration><physical_partition/></configuration>", "no partition"),
                           ("<data><physical_partition><partition label='a' size_in_kb='4'/></physical_partition></data>",
                            "<data>, a partition.xml is a <configuration>"),
                           ("<configuration><physical_partition><partition size_in_kb='4'/></physical_partition>"
                            "</configuration>", "LUN 0: a partition without a label"),
                           ("<configuration><physical_partition><partition label='a' size_in_kb='1.5'/>"
                            "</physical_partition></configuration>", "a: size_in_kb '1.5' is not a whole number of KiB"),
                           ("<configuration><physical_partition>", "no element found")):
            with self.assertRaisesRegex(sku.Bad, re.escape(want)):
                sku.partition_xml(self.table(text))
        with self.assertRaisesRegex(sku.Bad, "board oneplus-fajita-x"):
            sku.check_partition_xml("x", dict(self.board, id="oneplus-fajita-x", partitions={}), self.XML)

    def test_the_command(self):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(sku.main(["check", "--partition-xml", "qcm6490-ref", self.XML]), 0)
        self.assertIn("board qcm6490-ref: tools/testdata/qcm6490-ref-partition.xml has its 26 partitions, Kario's on one "
                      "LUN with the data partition\n", out.getvalue())
        err = io.StringIO()
        bad = self.table(self.text.replace('<partition label="state" ', '<partition label="spare" '))
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(err):
            self.assertEqual(sku.main(["check", "--partition-xml", "qcm6490-ref", bad]), 1)
            self.assertEqual(sku.main(["check", "--partition-xml", "qcm6490-ref"]), 2)
            self.assertEqual(sku.main(["check", "--partitionxml", "qcm6490-ref", bad]), 2)
        self.assertIn("sku: qcm6490-ref: board qcm6490-ref against " + bad + ":\n  state: not in the table", err.getvalue())


if __name__ == "__main__":
    unittest.main()
