"""Tests for tools/sku.py: the SKUs expand, and the tables the generator
keeps agree with the code that reads what it writes."""
import configparser
import contextlib
import datetime
import importlib.util
import io
import json
import os
import re
import subprocess
import sys
import tempfile
import textwrap
import time
import tomllib
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import sku  # noqa: E402

# How systemd merges a unit and its drop-ins (yocto-check.py's unit_network).
_spec = importlib.util.spec_from_file_location("yocto_check", os.path.join(sku.FW, "scripts", "yocto-check.py"))
yc = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(yc)

# This tree's SKUs only, but where SKUPathTest sets them.
os.environ.pop(sku.SKU_PATH, None)


def setUpModule():
    # The 6T's machine and kernel are kario-bsp's (meta-kario-sdm845):
    # without its layers the tests of its machine file would test nothing.
    if not sku.bsp_layers():
        raise RuntimeError(f"{sku.BSP_LAYERS} is not set: make sku-check fetches kario-bsp at the commit "
                           "yocto/kas/phone-fajita.yml pins and gives its layers")


def read(*path):
    with open(os.path.join(*path)) as f:
        return f.read()


class SKUTest(unittest.TestCase):
    def test_every_sku_expands(self):
        for s in sku.names("skus"):
            r = sku.resolve(s)
            j = sku.sku_json(r)
            self.assertEqual(j["id"], s)
            self.assertIn(j["device"], sku.DEVICES)
            if sku.is_phone(r["board"]):
                continue
            self.assertIn(f'PHONE_SKU = "{s}"', sku.kas(r))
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

    # The codes' numbers are the kernel's.
    def test_codes_are_the_kernels(self):
        header = "/usr/include/linux/input-event-codes.h"
        if not os.path.exists(header):
            self.skipTest("no kernel headers")
        defs = {}
        for name, value in re.findall(r"#define\s+(KEY_\w+)\s+(0x[0-9a-fA-F]+|\d+)", read(header)):
            defs[name] = int(value, 0)
        for name, (code, number) in sku.keys().items():
            if code in defs:
                self.assertEqual(defs[code], number, f"{name}: {code}")

    def test_keymap_cells(self):
        pad = sku.load("keypads", "t9-v1")
        cells = sku.keymap(pad)
        self.assertEqual(cells[0], "0x0000003b")  # 0,0 soft-left: KEY_F1 (59)
        self.assertIn("0x0403020b", cells)        # 4,3 pound: KEY_NUMERIC_POUND (0x20b)

    # The wiring's labels exist in the boards' trees (where a kernel tree is
    # at hand), and a wrong one is caught before the build.
    def test_wiring_labels(self):
        src = sku.kernel_src()
        if not src:
            self.skipTest("no kernel tree")
        for b in ("sm6115-fxtec-pro1x", "sm4250-oneplus-billie2", "qcm6490-ref", "qcm6490-flip"):
            board = sku.load("boards", b)
            self.assertFalse(sku.wiring_labels(board["wiring"]) - sku.dt_labels(src, board["dtb"]), b)
        billie = sku.load("boards", "sm4250-oneplus-billie2")
        self.assertNotIn("pm6125_l9a", sku.dt_labels(src, billie["dtb"]))
        ref = sku.load("boards", "qcm6490-ref")
        self.assertNotIn("mdss_dsi_out", sku.dt_labels(src, ref["dtb"]))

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
            self.assertFalse({"leds", "backlight", "keyboard_backlight", "light_sensor", "sensors", "proximity_near", "modem", "nfc", "fingerprint", "suspend", "gnss",
                              "audio", "rtc"} & set(s["shell"]))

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
                          ({"notify": "x", "notify_color": [256]}, "per channel"), ({"blink": 1}, "unknown")):
            with self.assertRaisesRegex(sku.Bad, why):
                sku.check_leds("x", dict(board, leds=leds))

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
        self.assertIn('case spec == "netlink" || strings.HasPrefix(spec, "netlink:")', read(sku.FW, "programs", "nfcd", "main.go"))

    def gen(self, ident):
        """What gen writes for a SKU: phone-sku's files by name, the kas overlay."""
        saved = sku.FILES, sku.OUT, sku.KAS
        with tempfile.TemporaryDirectory() as d:
            sku.FILES, sku.OUT, sku.KAS = os.path.join(d, "files"), os.path.join(d, "out"), os.path.join(d, "sku.yml")
            try:
                with contextlib.redirect_stdout(io.StringIO()):
                    sku.gen(ident, "HEAD")
            finally:
                sku.FILES, sku.OUT, sku.KAS = saved
            return {n: read(d, "files", n) for n in os.listdir(os.path.join(d, "files"))}, read(d, "sku.yml")

    # phone-nfcd parses whatever tag is held to the phone: the shared unit
    # keeps it in an empty network namespace with AF_UNIX sockets only. A
    # board whose controller is the kernel's NFC subsystem (the 6T), which
    # exists only in the initial namespace, gets a drop-in lifting both for
    # it; phone-sku fetches and installs it by the SKU's kas overlay. No
    # other board gets one.
    def test_nfcd_netlink_drop_in(self):
        unit = read(sku.LAYER, "recipes-phone", "phone-fw", "files", "phone-nfcd.service")
        self.assertRegex(unit, r"(?m)^PrivateNetwork=yes$")
        self.assertEqual(yc.unit_network(unit), (True, True, {"AF_UNIX"}))
        fajita, qemu = sku.load("boards", "oneplus-fajita"), sku.load("boards", "qemuarm64")
        conf = sku.nfcd_netlink_conf(fajita)
        self.assertEqual([line for line in conf.splitlines() if not line.startswith("#")],
                         ["[Service]", "PrivateNetwork=no", "RestrictAddressFamilies=", "RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_NFC"])
        self.assertEqual(yc.unit_network(unit + conf), (False, True, {"AF_UNIX", "AF_NETLINK", "AF_NFC"}))
        self.assertEqual(sku.nfcd_netlink_conf(dict(qemu, nfc="netlink:nfc1")).replace("qemuarm64", "oneplus-fajita"), conf)
        pro1x, mido = sku.load("boards", "sm6115-fxtec-pro1x"), sku.load("boards", "xiaomi-mido")
        self.assertNotIn("nfc", pro1x)
        self.assertNotIn("nfc", mido)
        for board in (qemu, dict(qemu, nfc="nci:/dev/nxpnfc"), pro1x, mido):
            self.assertIsNone(sku.nfcd_netlink_conf(board), board.get("nfc"))
        recipe = read(sku.LAYER, "recipes-phone", "phone-sku", "phone-sku_0.1.bb")
        uris = re.search(r'^SRC_URI = "([^"]*)"', recipe, re.M).group(1)

        def fetched(kas):
            v = dict(re.findall(r'^ +(\w+) = "([^"]*)"$', kas, re.M))
            d = type("D", (), {"getVar": lambda self, name: v.get(name, "")})()
            return re.sub(r"\$\{@(.*?)\}", lambda m: eval(m.group(1), {"d": d}), uris).replace("\\", " ").split()

        files, kas = self.gen("oneplus-fajita-t9")
        self.assertEqual(files["nfcd-netlink.conf"], conf)
        self.assertIn("file://nfcd-netlink.conf", fetched(kas))
        for ident in ("qemu-t9", "kario-t9-sd662-2g"):
            files, kas = self.gen(ident)
            self.assertNotIn("nfcd-netlink.conf", files, ident)
            self.assertNotIn("file://nfcd-netlink.conf", fetched(kas), ident)
        self.assertIn('if [ "${PHONE_SKU_NFC_NETLINK}" = 1 ]; then\n'
                      "        install -D -m 0644 ${S}/nfcd-netlink.conf ${D}${systemd_system_unitdir}/phone-nfcd.service.d/netlink.conf\n", recipe)
        self.assertIn("${systemd_system_unitdir}/phone-nfcd.service.d", re.search(r'^FILES:\$\{PN\} = "([^"]*)"', recipe, re.M).group(1))

    # A proximity sensor among the board's parts says so (the reference
    # phone's VCNL4040); the 6T's sits behind its DSP, named by no part.
    def test_proximity(self):
        self.assertTrue(sku.sku_json(sku.resolve("ref-t9-qcm6490-4g"))["proximity"])
        self.assertNotIn("proximity", sku.sku_json(sku.resolve("oneplus-fajita-t9")))
        self.assertNotIn("proximity", sku.sku_json(sku.resolve("qemu-t9")))
        self.assertIn('json:"proximity,omitempty"', read(sku.FW, "shell", "sku.go"))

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
    # the image's paint_gpu, only where the SKU's kas overlay says the board
    # has a GPU; unset, the image's sku.json is tools/sku.py's byte for byte.
    # The recipe's own Python runs here, with a stand-in for bitbake's d.
    def test_paint_gpu_default(self):
        recipe = read(sku.LAYER, "recipes-phone", "phone-sku", "phone-sku_0.1.bb")
        self.assertIn('PHONE_PAINT_GPU_DEFAULT ??= ""', recipe)
        self.assertIn("install -m 0644 ${B}/sku.json ${D}${datadir}/phone/sku.json", recipe)
        body = {name: textwrap.dedent(m) for name, m in re.findall(r"^python (\w*) ?\(\) \{\n(.*?)^\}", recipe, re.M | re.S)}

        class Fatal(Exception):
            pass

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
            raise Fatal(msg)

        bb = type("bb", (), {"fatal": staticmethod(fatal)})

        def run(name, **v):
            exec(body[name], {"d": D(**v), "bb": bb, "os": os})

        fajita, qemu = sku.resolve("oneplus-fajita-t9"), sku.resolve("qemu-t9")
        self.assertIn('PHONE_SKU_GPU = "1"\n', sku.kas(fajita))
        self.assertIn('PHONE_SKU_GPU_DRIVER = "msm"\n', sku.kas(fajita))
        self.assertNotIn("PHONE_SKU_GPU", sku.kas(qemu))
        split = dict(fajita, board={k: v for k, v in fajita["board"].items() if k != "gpu_driver"} | {"gpu_render": "panfrost"})
        self.assertIn('PHONE_SKU_GPU_DRIVER = "panfrost"\n', sku.kas(split))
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
            self.assertEqual(json.loads(image("compose")[1]), {**j, "paint_gpu": "compose"})
            self.assertEqual(json.loads(image("raster")[1]), {**j, "paint_gpu": "raster"})
            self.assertEqual(json.loads(image("off", {**j, "paint_gpu": "raster"})[1]), j, "off over a board's raster")
            self.assertEqual(json.loads(image("", {**j, "paint_gpu": "raster"})[1])["paint_gpu"], "raster")
        run("", PHONE_PAINT_GPU_DEFAULT="off")
        for v, why in (
            ({"PHONE_PAINT_GPU_DEFAULT": "1", "PHONE_SKU_GPU": "1"}, "'1' is not off, compose or raster"),
            ({"PHONE_PAINT_GPU_DEFAULT": "compose", "PHONE_SKU": "qemu-t9"}, "SKU qemu-t9 has no GPU"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(Fatal, why):
                run("", **v)
        overlay = read(sku.FW, "yocto", "kas", "paint-gpu.yml")
        self.assertIn('    PHONE_PAINT_GPU_DEFAULT = "compose"\n', overlay)
        self.assertNotIn("PHONE_PAINT_GPU_DEFAULT", read(sku.FW, "yocto", "kas", "phone-fajita.yml"))

    # The web view per SKU (39-oneplus-6t.md §14.29): the 6T's image had
    # none, so its browser opened nothing. Its kas overlay includes
    # yocto/kas/webview.yml by the repository's name (the internal
    # workspace's copy of the overlay resolves that too) and its pages
    # render on the CPU; QEMU's default image stays without. webview.yml is
    # the engine alone, at a pinned commit, and the QEMU web image takes it;
    # https does not hang on recommendations.
    def test_web(self):
        fajita, qemu = sku.resolve("oneplus-fajita-t9"), sku.resolve("qemu-t9")
        self.assertIn("header:\n  version: 14\n  includes:\n    - repo: kario\n      file: yocto/kas/webview.yml\n\n",
                      sku.kas(fajita))
        self.assertIs(sku.sku_json(fajita)["web_gpu"], False)
        self.assertNotIn("includes", sku.kas(qemu))
        self.assertIs(sku.sku_json(qemu)["web_gpu"], False)
        self.assertIs(sku.sku_json(sku.resolve("oneplus-enchilada-t9"))["web_gpu"], True, "the board's gpu by default")
        for sk, b, why in (
            ({"web": "yes"}, fajita["board"], "web is true or false, not 'yes'"),
            ({"web_gpu": 1}, fajita["board"], "web_gpu is true or false, not 1"),
            ({"web_gpu": True}, qemu["board"], "has no GPU .*: web_gpu must be false"),
        ):
            with self.subTest(why=why), self.assertRaisesRegex(sku.Bad, why):
                sku.check_web("x", sk, b)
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
        self.assertIn('-device virtio-multitouch-pci"', sku.kas(sku.resolve("qemu-t9")))
        self.assertNotIn("touch", sku.sku_json(sku.resolve("qemu-qwerty")))
        self.assertNotIn("multitouch", sku.kas(sku.resolve("qemu-qwerty")))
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
        self.assertEqual((j["keypad"], j["display"], j["modem"]), ("hid", "s6e3fc2x01", "modemmanager"))
        self.assertTrue(j["suspend"] and j["power_key"])
        self.assertNotIn("fn", j)
        j = sku.sku_json(sku.resolve("xiaomi-mido-t9"))
        self.assertEqual((j["width"], j["height"], j["leds"]["notify"]["name"]), (1080, 1920, "green:indicator"))
        # 1080 / 4.5: the 9-key bar phone's own logical width.
        self.assertEqual(j["width"] / j["scale"], sku.DEVICES["bar-t9"][0] / 2)

    # The 6T has a Yocto machine (39-oneplus-6t.md): the kernel's own device
    # tree, no keypad overlay, and the build's images flashed as they are.
    def test_a_machine(self):
        r = sku.resolve("oneplus-fajita-t9")
        k = sku.kas(r)
        self.assertIn("machine: oneplus-fajita\n", k)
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
        for f in (sku.kas, lambda r: sku.gen("oneplus-enchilada-t9")):
            with self.assertRaisesRegex(sku.Bad, "whole phone without a Yocto machine"):
                f(r)
        self.assertIn("KARIO_MACHINE=''\n", sku.phone_env(r))

    # The image records what it is built from, for a phone test's kit.txt:
    # the tree's commit and changes, or the commit SRC=git builds.
    def test_the_image_names_its_source(self):
        head = subprocess.run(["git", "rev-parse", "HEAD"], cwd=sku.FW, capture_output=True, text=True).stdout.strip()
        self.assertRegex(sku.source_note(), rf"^{head}, (no changes|with changes:\n  )")
        self.assertEqual(sku.source_note("HEAD"), f"{head}, no changes\n")
        saved = sku.FILES, sku.OUT, sku.KAS
        with tempfile.TemporaryDirectory() as d:
            sku.FILES, sku.OUT, sku.KAS = os.path.join(d, "files"), os.path.join(d, "out"), os.path.join(d, "sku.yml")
            try:
                with contextlib.redirect_stdout(io.StringIO()):
                    sku.gen("oneplus-fajita-t9", "HEAD")
            finally:
                sku.FILES, sku.OUT, sku.KAS = saved
            self.assertEqual(sorted(os.listdir(os.path.join(d, "files"))),
                             ["image-date.txt", "nfcd-netlink.conf", "partitions.conf", "profile.json", "sku.json", "source.txt",
                              "watchdog.conf"])
            self.assertEqual(read(d, "files", "source.txt"), f"{head}, no changes\n")
            when = subprocess.run(["git", "log", "-1", "--format=%cI", "HEAD"], cwd=sku.FW, capture_output=True, text=True).stdout.strip()
            self.assertEqual(datetime.datetime.fromisoformat(read(d, "files", "image-date.txt").strip()),
                             datetime.datetime.fromisoformat(when))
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
        self.assertEqual(a, {k: v for k, v in r["board"]["audio"].items() if k in sku.AUDIO})
        self.assertEqual(list(a), [k for k in sku.AUDIO if k in a])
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
    # board's ims goes into the SKU's kas overlay as PHONE_IMS, from which
    # the machine installs 81voltd and the carrier configuration's oneshot;
    # without ims nothing sets PHONE_IMS and the machine installs neither.
    def test_ims(self):
        r = sku.resolve("oneplus-fajita-t9")
        board = r["board"]
        self.assertIn('PHONE_IMS = "81voltd"\n', sku.kas(r))
        self.assertIn("ims", board["unverified"])
        path, text = sku.machine_conf(board)
        sku.check_ims("x", board, (path, text))
        self.assertIn("PHONE_IMS_PACKAGES = \"${@'81voltd phone-qcom-pdc' if d.getVar('PHONE_IMS') == '81voltd' else ''}\"", text)
        self.assertIn("${PHONE_IMS_PACKAGES}", text)
        self.assertIn('PHONE_IMS ??= ""', text)
        self.assertNotIn("PHONE_IMS", sku.kas(sku.resolve("qemu-t9")))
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
    # SKU's kas overlay runs the image check of them (phone-cpucheck), which
    # fails an image using what the processor lacks (the 6T's browser died
    # of SIGILL on DOTPROD's udot); words the check does not know, a word
    # twice, a list without fp and asimd are refused; without [cpu] nothing
    # is checked.
    def test_cpu(self):
        r = sku.resolve("oneplus-fajita-t9")
        features = r["board"]["cpu"]["features"]
        self.assertNotIn("asimddp", features)
        kas = sku.kas(r)
        self.assertIn(f'PHONE_CPU_FEATURES = "{" ".join(features)}"\n', kas)
        self.assertIn('IMAGE_CLASSES += "phone-cpucheck"\n', kas)
        self.assertNotIn("phone-cpucheck", sku.kas(sku.resolve("qemu-t9")))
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
        for bad in ("qmi", "android-radio", "", 1):
            with self.subTest(modem=bad), self.assertRaisesRegex(sku.Bad, "modem .* is not one of sim, modemmanager"):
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
        self.assertIn('json:"scale,omitempty"', read(sku.FW, "shell", "sku.go"))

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
        with self.assertRaisesRegex(sku.Bad, "rotate = 90 turns it"):
            self.resolve("xiaomi-mido-t9", sku_over={"device": "bar-qwerty"})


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
            self.assertEqual(j["leds"], {"notify": {"name": "white:status"}})
            self.assertEqual((j["backlight"], j["keyboard_backlight"], j["light_sensor"]),
                             ("backlight", "white:kbd_backlight", "vcnl4000"))
            self.assertNotIn("part", j)
            self.assertIsNone(sku.machine_conf(r["board"]))
            self.assertNotIn("kario-qcm6490", sku.generic_machines())
            self.assertIn("machine: kario-qcm6490", sku.kas(r))
            o = sku.overlay(r)
            self.assertIn("remote-endpoint = <&mdss_dsi0_out>;", o)
            self.assertIn("&mdss_dsi0_out {", o)
            self.assertNotIn("mdss_dsi_out", o)

    # The DSI host's endpoint is <panel_dsi>_out unless the board names it.
    def test_panel_dsi_out(self):
        pro1x = sku.load("boards", "sm6115-fxtec-pro1x")["wiring"]
        self.assertEqual(sku.dsi_out(pro1x), "mdss_dsi0_out")
        self.assertIn("&mdss_dsi0_out {", sku.overlay(sku.resolve("kario-t9-sd662-2g")))
        ref = sku.load("boards", "qcm6490-ref")["wiring"]
        self.assertEqual(sku.dsi_out(ref), "mdss_dsi0_out")
        self.assertIn("mdss_dsi0_out", sku.wiring_labels(ref))
        self.assertNotIn("mdss_dsi_out", sku.wiring_labels(ref))

    # phone-qcom.cfg is the kario-qcom machine's kernel: a board of another
    # layer's machine is not held to it, one of this layer's is.
    def test_kconfig_of_this_layers_machine(self):
        absent = {"kconfig": "CONFIG_NOT_IN_PHONE_QCOM"}
        self.resolve("ref-t9-qcm6490-4g", displays=absent)
        with self.assertRaisesRegex(sku.Bad, "CONFIG_NOT_IN_PHONE_QCOM is not in"):
            self.resolve("kario-t9-sd662-2g", displays=absent)
        self.resolve("kario-t9-sd662-2g", displays=absent, boards={"machine": "kario-elsewhere"})

    def test_parts(self):
        self.parts()
        self.parts(self.PART, dict(self.PART, kind=["light", "proximity"]),
                   dict(self.PART, kind="camera", facing="back", bus="csi"),
                   dict(self.PART, driver=["drivers/iio/light/vcnl4000.c", "sound/soc/codecs/wcd-mbhc-v2.c"]),
                   {"kind": "isp", "name": "Spectra ISP", "bus": "soc", "driver": "none"})
        p = self.PART
        for bad, why in (
            ({"name": "x"}, "a list of tables"),
            ([dict(p, name="")], "has no name"),
            ([dict(p, name=" x")], "has no name"),
            ([{k: v for k, v in p.items() if k != "name"}], "has no name"),
            ([dict(p, address=0x60)], "unknown 'address'"),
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
        with contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(sku.main(["parts", "qemuarm64"]), 0)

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
        self.assertNotIn("leds", j)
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
        if sku.kernel_src():
            with self.assertRaisesRegex(sku.Bad, "has no spi99"):
                self.resolve(flip, boards={"wiring": dict(w, outer_spi="spi99")})
        for vcom in ("pm8350c_pwm 0 0xfe502b", "pm8350c_pwm 0 16000000 0", "pm8350c_pwm 0 17543859"):
            self.resolve(flip, boards={"wiring": dict(w, outer_vcom=vcom)})
        # The board's outer wiring alone is no outer display, and a board
        # without it takes none.
        self.assertNotIn("outer", sku.sku_json(self.resolve(flip, skus={"outer_display": None})))
        with self.assertRaisesRegex(sku.Bad, "has no outer_spi"):
            self.resolve("ref-t9-qcm6490-4g", skus={"outer_display": "ls013b7dh05"})

    # QEMU's outer display: a second virtio-gpu device of its size.
    def test_virtual_outer_display(self):
        virtual = {"virtual": True, "compatible": None, "kconfig": None, "bus": None, "spi_max_hz": None,
                   "spi_cs_high": None, "drm_driver": "virtio_gpu"}
        r = self.resolve("qemu-t9", skus={"outer_display": "ls013b7dh05"}, ls013b7dh05=virtual)
        self.assertIn("-device virtio-gpu-pci,xres=480,yres=640 -device virtio-multitouch-pci "
                      "-device virtio-gpu-pci,xres=144,yres=168\"", sku.kas(r))
        self.assertEqual(sku.sku_json(r)["outer"]["drm_driver"], "virtio_gpu")
        self.assertNotIn("xres=144", sku.kas(sku.resolve("qemu-t9")))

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
        board = sku.load("boards", "qcm6490-ref")
        sku.check_wake("x", board, src)
        with self.assertRaisesRegex(sku.Bad, r"GPIO 64 of tlmm is not in sc7280_pdc_map"):
            sku.check_wake("x", dict(board, wiring=dict(board["wiring"], keypad_irq="tlmm 64 8")), src)
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(sku.main(["check"]), 0)
        self.assertIn(f"SKUs check out against the kernel tree {src}\n", out.getvalue())


# A kernel tree cut down to what the wake check reads: the reference
# boards' and the 6T's SoC trees with their GPIO controllers, and the
# pinctrl drivers with the kernel's map entries around the pins used.
WAKE_TREE = {
    "arch/arm64/boot/dts/qcom/qcm6490-fairphone-fp5.dts": '#include "sc7280.dtsi"\n',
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


class WakeTest(unittest.TestCase):
    """The GPIOs that wake the phone (24-sku-framework.md §2): each in its
    SoC's wake map, read from the pinctrl driver of the kernel tree
    (WAKE_TREE here, PHONE_KERNEL_SRC)."""

    resolve = ReferenceTest.resolve

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.src = self.tmp.name
        boards = [sku.load("boards", b) for b in ("qcm6490-ref", "qcm6490-flip")]
        labels = set().union(*(sku.wiring_labels(b["wiring"]) for b in boards)) - {"tlmm"}
        sc7280 = "".join(f"\t\t{l}: node{i} {{ }};\n" for i, l in enumerate(sorted(labels)))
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
        board = board.replace('dtb = "qcm6490-fairphone-fp5.dtb"', 'dtb = "qcm6490-secret.dtb"')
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
        self.assertIn("machine: secret-machine", sku.kas(r))
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(sku.main(["check"]), 0)
            self.assertEqual(sku.main(["list"]), 0)
        self.assertIn("secret-qwerty", out.getvalue())

    # The table git tracks is this tree's alone; the files gen writes are
    # all ignored by git.
    def test_never_in_this_trees_tracked_files(self):
        self.assertEqual(read(sku.SIMS), sku.sims_json())
        self.assertNotIn("secret", sku.sims_json())
        saved = sku.SIMS, sku.FILES, sku.OUT, sku.KAS
        with tempfile.TemporaryDirectory() as d:
            sku.SIMS = os.path.join(d, "skus.json")
            sku.FILES, sku.OUT, sku.KAS = os.path.join(d, "files"), os.path.join(d, "out"), os.path.join(d, "sku.yml")
            try:
                with contextlib.redirect_stdout(io.StringIO()):
                    self.assertEqual(sku.main(["sims"]), 0)
                    self.assertEqual(sku.main(["gen", "secret-qwerty"]), 0)
            finally:
                sku.SIMS, sku.FILES, sku.OUT, sku.KAS = saved
            self.assertEqual(read(d, "skus.json"), read(sku.SIMS))
            self.assertIn('"id": "secret-qwerty"', read(d, "files", "sku.json"))
            self.assertIn("machine: secret-machine", read(d, "sku.yml"))
        ignored = [os.path.join(sku.FILES, "sku.json"), os.path.join(sku.OUT, "secret-qwerty", "sku.json"), sku.KAS]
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
        self.assertRegex(out.getvalue(), r"machine files checked .*oneplus-fajita \(\S+meta-kario-sdm845/conf/machine/oneplus-fajita.conf\)")
        # The checks run on the BSP layer's file.
        with self.assertRaisesRegex(sku.Bad, r"meta-kario-sdm845/conf/machine/oneplus-fajita.conf has PHONE_AUDIO_PCM = 'plughw:0,2'"):
            sku.check_audio("x", {**board, "audio": {**board["audio"], "pcm": "plughw:0,0"}})
        self.assertEqual(sku.machine_kconfig(board)["CONFIG_RMI4_F12"], "y")
        self.assertEqual(sku.generic_machines(), ["kario-qcom", "qemuarm64"])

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
            sku.gen("oneplus-fajita-t9")
        self.assertIsNone(sku.given_machine(sku.load("boards", "qemuarm64")))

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
        with self.assertRaisesRegex(sku.Bad, "linux-x_1.0.bb: phone-x.cfg is neither beside it nor meta-phone's"):
            sku.machine_kconfig({"id": "x", "machine": "kario-x"})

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


class PartitionsTest(unittest.TestCase):
    """A board's partitions by role ([partitions], 43-phone-partitions.md):
    what a flash writes in each layout, what it never writes, and the one
    table the flash script, the initramfs and RAUC take their names from."""

    def board(self, **over):
        b = sku.load("boards", "oneplus-fajita")
        return dict(b, partitions={**b["partitions"], **over})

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
        k = sku.kas(r)
        for line in ('PHONE_SLOT_KEEPER = "abl"', 'PHONE_ROOT_SLOTS = "system_a system_b"', 'PHONE_BOOT_SLOTS = "boot_a boot_b"'):
            self.assertIn(line, k)
        self.assertTrue(sku.partitions_conf(r["board"]).endswith("slots=abl\nroot=system\ndata=userdata\nstate=\nrescue_keys=volumedown power\n"))
        self.assertIn("KARIO_PARTITIONS='boot_a:boot boot_b:boot dtbo_a:dtbo", sku.phone_env(r))
        q = sku.resolve("qemu-t9")
        self.assertIn('PHONE_ROOT_SLOTS = "rootfs_a rootfs_b"', sku.kas(q))
        self.assertTrue(sku.partitions_conf(q["board"]).endswith("slots=state\nroot=rootfs\ndata=data\nstate=state\nrescue_keys=volumedown power\n"))
        mido = sku.load("boards", "xiaomi-mido")
        self.assertEqual(sku.partitions_conf(mido), "")
        self.assertNotIn("PHONE_SLOT_KEEPER", sku.kas(sku.resolve("kario-t9-sd662-2g")))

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
            self.assertIn(line, sku.kas(r))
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
        def value(text, var, keeper, pn="rauc-conf"):
            expr = re.search(rf'^{re.escape(var)} \??\+?\??= "\$\{{@(.*)\}}"$', text, re.M).group(1)
            v = {"PHONE_SLOT_KEEPER": keeper, "PHONE_SUPER": "", "PN": pn}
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
        k = sku.kas(r)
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
        self.assertNotIn("PHONE_SUPER", sku.kas(sku.resolve("oneplus-fajita-t9")))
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
            k = sku.kas(sku.resolve(ident))
            for line in ('PHONE_SLOT_KEEPER = "abl"', 'PHONE_ROOT_SLOTS = "system_a system_b"', 'PHONE_BOOT_SLOTS = "boot_a boot_b"',
                         'PHONE_SUPER = "super"', f'PHONE_SUPER_SIZE = "{8 << 30}"', f'PHONE_SUPER_SLOT_SIZE = "{2 << 30}"',
                         f'PHONE_SUPER_GROUP_SIZE = "{4095 << 20}"', 'PHONE_AVB_SYSTEM = "vbmeta_system"',
                         'PHONE_VBMETA_SLOTS = "vbmeta_a vbmeta_b"', 'PHONE_VBMETA_SYSTEM_SLOTS = "vbmeta_system_a vbmeta_system_b"'):
                self.assertIn(line, k, ident)
        # The 6T keeps its vbmeta pair: no RAUC slots for it.
        self.assertNotIn("PHONE_VBMETA", sku.kas(sku.resolve("oneplus-fajita-t9")))
        # Where the initramfs checks the vbmeta, nothing is chained.
        unchecked = dict(ref, boot={"avb": "initramfs"}, partitions=dict(ref["partitions"], part=[
            dict(q, ab=False) if q["role"].startswith("vbmeta") else q for q in ref["partitions"]["part"]]))
        sku.check_partitions("x", unchecked)
        r = dict(sku.resolve("ref-t9-qcm6490-4g"), board=unchecked)
        self.assertNotIn("PHONE_AVB_SYSTEM", sku.kas(r))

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
        var = dict(re.findall(r'^    (PHONE_\w+) = "(.*)"$', sku.kas(r), re.M))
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
        variables: (exit status, system.conf, errors)."""
        append = read(os.path.dirname(sku.RAUC_DIR), "rauc-conf.bbappend")
        body = re.search(r"^do_install:append\(\) \{\n(.*?)^\}", append, re.M | re.S).group(1)
        with tempfile.TemporaryDirectory() as d:
            os.makedirs(os.path.join(d, "usr", "lib", "rauc"))
            with open(os.path.join(d, "usr", "lib", "rauc", "system.conf"), "w") as f:
                f.write(read(sku.RAUC_DIR, "system.conf"))
            var = {"PHONE_SLOT_KEEPER": "state", "PHONE_ROOT_SLOTS": "rootfs_a rootfs_b", "PHONE_BOOT_SLOTS": "",
                   "PHONE_SUPER": "", "PHONE_VERSION": "", "MACHINE": "qemuarm64", "UNPACKDIR": sku.RAUC_DIR,
                   "PHONE_VBMETA_SLOTS": "", "PHONE_VBMETA_SYSTEM_SLOTS": "", "D": d, "nonarch_libdir": "/usr/lib", **var}
            script = re.sub(r"\$\{(\w+)\}", lambda m: var[m.group(1)], body)
            r = subprocess.run(["sh", "-ec", 'bbfatal() { echo "$*" >&2; exit 1; }\n' + script], capture_output=True, text=True)
            return r.returncode, read(d, "usr", "lib", "rauc", "system.conf"), r.stderr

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
        self.assertEqual(sku.check_partition_xml("x", self.board, self.XML), 25)
        self.assertEqual(sku.check_partition_xml("x", sku.load("boards", "qcm6490-flip"), self.XML), 25)
        t = sku.partition_xml(self.XML)
        self.assertEqual(t["boot_a"], [(0, 64 << 20)])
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
        self.assertEqual(sku.check_partition_xml("x", self.with_parts(xbl=3584 << 10), self.XML), 25)

    def test_karios_partitions_on_the_lun_of_the_data_partition(self):
        moved = self.text.replace('    <partition label="state" size_in_kb="16384" readonly="false" filename="" '
                                 'type="0FC63DAF-8483-4772-8E79-3D69D8477DE4"/>\n', "")
        moved = moved.replace('    <partition label="devinfo"', '    <partition label="state" size_in_kb="16384"/>\n'
                              '    <partition label="devinfo"')
        with self.assertRaisesRegex(sku.Bad, r"state: on LUN 4, Kario's partitions are on LUN 0 with userdata"):
            sku.check_partition_xml("x", self.board, self.table(moved))
        # The vendor's rows are where the vendor puts them: persist on LUN 0, the EFS on LUN 5.
        self.assertIn('LUN 5 -->\n  <physical_partition>\n    <partition label="modemst1"', self.text)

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
        self.assertIn("board qcm6490-ref: tools/testdata/qcm6490-ref-partition.xml has its 25 partitions, Kario's on one "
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
