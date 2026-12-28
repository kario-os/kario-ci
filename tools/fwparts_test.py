"""phone-initramfs' firmware from the phone's own partitions (fw-parts,
39-oneplus-6t.md §10): the coprocessors' firmware of an image built
without it, linked at boot from the partitions Android keeps it in. The
script runs as slot-init sources it, after slot-abl, against a made-up
sysfs, /dev, /run and device tree: mount is a stand-in that copies a
device's files (<device>.tree) where it is mounted, a vfat's by the
upper-case short names on it but with shortname=lower, and records what
it was asked; the 6T's firmware.conf is tools/sku.py's. Then the build's
side: tools/sku.py's [partitions] firmware, phone-sku, phone-ota and
slot-init."""
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import sku  # noqa: E402

FW = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
OTA = os.path.join(FW, "yocto", "meta-phone", "recipes-phone", "phone-ota")
FILES = os.path.join(OTA, "files")
SKU_RECIPE = os.path.join(FW, "yocto", "meta-phone", "recipes-phone", "phone-sku", "phone-sku_0.1.bb")
FIRMWARE = "qcom/sdm845/OnePlus/enchilada"
EXT4 = "ro,nodev,nosuid,noexec,noload"
VFAT = "ro,nodev,nosuid,noexec,shortname=lower"
TMPFS = "nosuid,nodev,mode=0755,size=20%,nr_inodes=800k"
# The 6T's partitions as this test makes them, where report 019 found the
# files (the amplifier's in vendor's etc/firmware/, beside one the board
# does not name): each file's text names the partition and the file's
# path in it, in lower case.
PHONE = {
    "vendor": ("ext4", ["firmware/a630_zap.mdt", "firmware/a630_zap.b00", "firmware/a630_zap.b01",
                        "firmware/a630_zap.b02", "firmware/venus.mdt", "firmware/venus.b00", "firmware/ipa_fws.mdt",
                        "firmware/ipa_fws.b00", "etc/firmware/tfa98xx.cnt", "etc/firmware/other.bin"]),
    "modem": ("vfat", ["IMAGE/MODEM.MDT", "IMAGE/MODEM.B00", "IMAGE/MODEM.B01", "IMAGE/ADSP.MDT", "IMAGE/ADSP.B00",
                       "IMAGE/CDSP.MDT", "IMAGE/CDSP.B00", "IMAGE/MBA.MBN", "IMAGE/VENUS.MDT", "IMAGE/VENUS.B00",
                       "IMAGE/VENUS.B01", "IMAGE/WLANMDSP.MBN", "IMAGE/ADSPR.JSN", "IMAGE/MODEM_PR/MCFG.TXT"]),
    "bluetooth": ("vfat", ["IMAGE/CRBTFW21.TLV", "IMAGE/CRNV21.BIN"]),
}

# mount: a device of $PHONE_DEV mounts unless refused (<device>.bad), its
# files (<device>.tree) copied there, a vfat's names in lower case with
# shortname=lower alone; anything else (tmpfs, --move) is only recorded,
# --move failing with MOVE_FAILS.
MOUNT = r'''echo "mount $*" >> "$OPS"
case $1 in --move) [ -z "${MOVE_FAILS:-}" ] || exit 1 ;; esac
t= o=
while [ $# -gt 2 ]; do
	case $1 in
	-t) t=$2; shift 2 ;;
	-o) o=$2; shift 2 ;;
	*) shift ;;
	esac
done
case $1 in "$PHONE_DEV"/*) ;; *) exit 0 ;; esac
if [ -e "$1.bad" ] || [ ! -d "$2" ]; then
	echo "mount: $1: wrong fs type" >&2
	exit 32
fi
lower=
if [ "$t" = vfat ]; then
	case ,$o, in *,shortname=lower,*) lower=1 ;; esac
fi
(cd "$1.tree" && find . -mindepth 1 | sort) | while read -r f; do
	n=${f#./}
	[ -z "$lower" ] || n=$(printf %s "$n" | tr A-Z a-z)
	if [ -d "$1.tree/$f" ]; then mkdir -p "$2/$n"; else cp "$1.tree/$f" "$2/$n"; fi
done
'''
STUBS = {
    "mount": MOUNT,
    "umount": 'echo "umount $*" >> "$OPS"\n',
    # Passes no time; each second asked for is counted.
    "sleep": 'echo "$1" >> "$SLEPT"\n',
    "phone-abslot": '[ "$1" != booted ] || [ -z "$BOOTED" ] || echo "$BOOTED"\n',
}


def tree(top, lower=False):
    """{path: text} of the files under top."""
    out = {}
    for d, _, names in os.walk(top):
        for n in names:
            rel = os.path.relpath(os.path.join(d, n), top)
            with open(os.path.join(d, n)) as f:
                out[rel.lower() if lower else rel] = f.read()
    return out


class Parts(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)
        for d in ("bin", "lib", "etc", "sys/class/block", "dev", "run", "root/run", "dt"):
            os.makedirs(self.at(d))
        self.write("sys/module/firmware_class/parameters/path", "")
        for name, body in STUBS.items():
            self.write("bin/" + name, "#!/bin/sh\n" + body, 0o755)
        kmsg = self.at("kmsg")
        for name in ("slot-abl", "fw-parts"):
            with open(os.path.join(FILES, name)) as f:
                self.write("lib/" + name, f.read().replace("> /dev/kmsg", f">> {kmsg}").replace("/dev/kmsg", kmsg))
        self.env = {}
        self.lib = self.at("run/phone-firmware/lib")
        self.parts = self.at("run/phone-firmware/parts")

    def at(self, path):
        return os.path.join(self.dir, path)

    def write(self, path, text, mode=0o644):
        p = self.at(path)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "wb" if isinstance(text, bytes) else "w") as f:
            f.write(text)
        os.chmod(p, mode)

    def read(self, path):
        p = self.at(path)
        if not os.path.exists(p):
            return ""
        with open(p) as f:
            return f.read()

    def part(self, dev, name, kind, files=None):
        """A partition the kernel names dev, of the name given: an ext4 or a
        vfat by its magic (anything else neither), files its files
        ({path: text})."""
        self.write(f"sys/class/block/{dev}/uevent", f"MAJOR=8\nDEVNAME={dev}\nDEVTYPE=partition\nPARTNAME={name}\n")
        img = bytearray(4096)
        if kind == "ext4":
            img[1080:1082] = b"\x53\xef"
        elif kind == "vfat":
            img[54:62] = b"FAT16   "
        self.write("dev/" + dev, bytes(img))
        os.makedirs(self.at(f"dev/{dev}.tree"), exist_ok=True)
        for path, text in (files or {}).items():
            self.write(f"dev/{dev}.tree/{path}", text)
        return self.at("dev/" + dev)

    def phone(self, only=None):
        """The 6T's firmware partitions of PHONE, both slots (those of only)."""
        devs, n = {}, 10
        for part, (kind, paths) in PHONE.items():
            for s in "ab":
                n += 1
                name = f"{part}_{s}"
                if only is None or name in only:
                    devs[name] = self.part(f"sda{n}", name, kind, {p: f"{name} {p.lower()}\n" for p in paths})
        return devs

    def conf(self, text=None):
        self.write("etc/firmware.conf", sku.firmware_conf(sku.load("boards", "oneplus-fajita")) if text is None else text)
        return self.at("etc/firmware.conf")

    def sh(self, call, booted=""):
        script = (f'. "{self.at("lib/slot-abl")}"\n. "{self.at("lib/fw-parts")}"\n'
                  f'log() {{ echo "log: $*" >> "{self.at("log")}"; }}\nslotctl=phone-abslot\n{call}\n')
        env = {"PATH": self.at("bin") + os.pathsep + os.environ["PATH"], "PHONE_SYSFS": self.at("sys"),
               "PHONE_DEV": self.at("dev"), "PHONE_RUN": self.at("run"), "PHONE_DT": self.at("dt"),
               "OPS": self.at("ops"), "SLEPT": self.at("slept"), "BOOTED": booted, **self.env}
        return subprocess.run(["sh", "-c", script], capture_output=True, text=True, env=env, timeout=60)

    def boot(self, slot, conf=None):
        """fw_parts then fw_move, as slot-init runs them before switch_root."""
        r = self.sh(f'fw_parts "{conf or self.conf()}" "{self.at("root")}" "{slot}" && fw_move "{self.at("root")}"')
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        return self.read("ops").splitlines(), self.read("log")

    def linked(self, name):
        """What the kernel reads by that name in the firmware path."""
        with open(os.path.join(self.lib, name)) as f:
            return f.read()

    def dt(self, node, names, status=None):
        self.write(f"dt/{node}/firmware-name", "".join(n + "\0" for n in names))
        if status:
            self.write(f"dt/{node}/status", status + "\0")

    # The 6T's partitions of the slot started, read-only, their files linked
    # where the device tree and tqftpserv ask: vendor's first, a split
    # image as X.mbn too, the modem's own files beside them, Bluetooth's
    # under qca/, the speaker amplifier's settings at the top, from vendor's
    # etc/firmware/.
    def test_the_6t(self):
        devs = self.phone()
        self.dt("remoteproc-mss", [f"{FIRMWARE}/mba.mbn", f"{FIRMWARE}/modem.mbn"])
        self.dt("remoteproc-adsp", [f"{FIRMWARE}/adsp.mbn"], "okay")
        self.dt("remoteproc-slpi", [f"{FIRMWARE}/slpi.mbn"], "okay")
        self.dt("remoteproc-off", [f"{FIRMWARE}/none.mbn"], "disabled")
        self.dt("gpu-zap-shader", [f"{FIRMWARE}/a630_zap.mbn"])
        self.dt("bluetooth", ["OnePlus/enchilada/crnv21.bin"])
        ops, log = self.boot("b")
        run, root = self.at("run"), self.at("root")
        self.assertEqual(ops, [f"mount -t tmpfs -o {TMPFS} tmpfs {run}",
                               f"mount -t ext4 -o {EXT4} {devs['vendor_b']} {self.parts}/vendor_b",
                               f"mount -t vfat -o {VFAT} {devs['modem_b']} {self.parts}/modem_b",
                               f"mount -t vfat -o {VFAT} {devs['bluetooth_b']} {self.parts}/bluetooth_b",
                               f"mount --move {run} {root}/run"])
        for name, text in ((f"{FIRMWARE}/a630_zap.mbn", "vendor_b firmware/a630_zap.mdt\n"),
                           (f"{FIRMWARE}/a630_zap.b02", "vendor_b firmware/a630_zap.b02\n"),
                           (f"{FIRMWARE}/venus.mbn", "vendor_b firmware/venus.mdt\n"),
                           (f"{FIRMWARE}/venus.b00", "vendor_b firmware/venus.b00\n"),
                           (f"{FIRMWARE}/ipa_fws.mbn", "vendor_b firmware/ipa_fws.mdt\n"),
                           (f"{FIRMWARE}/modem.mbn", "modem_b image/modem.mdt\n"),
                           (f"{FIRMWARE}/modem.b01", "modem_b image/modem.b01\n"),
                           (f"{FIRMWARE}/mba.mbn", "modem_b image/mba.mbn\n"),
                           (f"{FIRMWARE}/adsp.mbn", "modem_b image/adsp.mdt\n"),
                           (f"{FIRMWARE}/cdsp.b00", "modem_b image/cdsp.b00\n"),
                           (f"{FIRMWARE}/wlanmdsp.mbn", "modem_b image/wlanmdsp.mbn\n"),
                           (f"{FIRMWARE}/modem_pr/mcfg.txt", "modem_b image/modem_pr/mcfg.txt\n"),
                           ("qca/OnePlus/enchilada/crnv21.bin", "bluetooth_b image/crnv21.bin\n"),
                           ("qca/crbtfw21.tlv", "bluetooth_b image/crbtfw21.tlv\n"),
                           ("tfa98xx.cnt", "vendor_b etc/firmware/tfa98xx.cnt\n")):
            with self.subTest(name=name):
                self.assertEqual(self.linked(name), text)
        # The modem's segment of an image vendor's venus.mdt is not: left
        # out, or the kernel would load it with vendor's headers.
        self.assertFalse(os.path.lexists(os.path.join(self.lib, FIRMWARE, "venus.b01")))
        # Of vendor's files only the one named goes to the top; nothing else
        # of etc/firmware/ anywhere.
        self.assertEqual(sorted(os.listdir(self.lib)), ["qca", "qcom", "tfa98xx.cnt"])
        self.assertNotIn("other.bin", [n for _, ds, ns in os.walk(self.lib) for n in ds + ns])
        self.assertEqual(self.read("sys/module/firmware_class/parameters/path"), self.lib)
        # Nothing written on the partitions, nothing of slot a's read.
        for name, dev in devs.items():
            if name.endswith("_b"):
                self.assertEqual(tree(os.path.join(self.parts, name)), tree(dev + ".tree", lower=True), name)
        self.assertEqual(sorted(os.listdir(self.parts)), ["bluetooth_b", "modem_b", "vendor_b"])
        for line in (f"firmware: vendor_b (ext4, {devs['vendor_b']}) mounted read-only",
                     f"firmware: modem_b (vfat, {devs['modem_b']}) mounted read-only",
                     f"firmware: 8 from vendor_b's firmware/ into {FIRMWARE}",
                     f"firmware: 11 from modem_b's image/ into {FIRMWARE}",
                     "firmware: 2 from bluetooth_b's image/ into qca/OnePlus/enchilada",
                     "firmware: 2 from bluetooth_b's image/ into qca",
                     "firmware: 0 from vendor_b's firmware/ into .",
                     "firmware: 1 from vendor_b's etc/firmware/ into .",
                     f"firmware: 24 linked; the kernel looks in {self.lib} first (firmware_class.path)",
                     f"firmware: the device tree names what is not there: {FIRMWARE}/slpi.mbn"):
            self.assertIn(f"log: {line}\n", log)
        self.assertEqual(self.read("slept"), "")

    # A vendor with the amplifier's settings in firmware/ too: firmware/'s,
    # the board's earlier source, is linked; one with no etc/firmware/
    # still gives firmware/'s.
    def test_the_amplifier_in_both(self):
        devs = self.phone()
        with open(devs["vendor_b"] + ".tree/firmware/tfa98xx.cnt", "w") as f:
            f.write("vendor_b firmware/tfa98xx.cnt\n")
        _, log = self.boot("b")
        self.assertEqual(self.linked("tfa98xx.cnt"), "vendor_b firmware/tfa98xx.cnt\n")
        self.assertIn("log: firmware: 1 from vendor_b's firmware/ into .\n", log)
        self.assertIn("log: firmware: 0 from vendor_b's etc/firmware/ into .\n", log)
        shutil.rmtree(devs["vendor_b"] + ".tree/etc")
        shutil.rmtree(self.at("run"))
        os.makedirs(self.at("run"))
        os.remove(self.at("log"))
        _, log = self.boot("b")
        self.assertEqual(self.linked("tfa98xx.cnt"), "vendor_b firmware/tfa98xx.cnt\n")
        self.assertIn("log: firmware: vendor_b has no etc/firmware/\n", log)

    # androidboot.slot_suffix, the last one, else the slot tool's (the slot
    # active in the GPT, which OnePlus's ABL starts without a suffix).
    def test_the_slot_started(self):
        for cmdline, booted, want in (("console=ttyMSM0 androidboot.slot_suffix=_b rootwait", "", "b"),
                                      ("androidboot.slot_suffix=_a androidboot.slot_suffix=_b", "", "b"),
                                      ("androidboot.slot_suffix=_a", "b", "a"),
                                      ("root=PARTUUID=0 androidboot.mode=normal", "b", "b"),
                                      ("androidboot.slot_suffix=_c", "", ""),
                                      ("androidboot.slot_suffix=_b0 rootwait", "", ""),
                                      ("rootwait", "c", "")):
            with self.subTest(cmdline=cmdline, booted=booted):
                self.write("cmdline", cmdline + "\n")
                r = self.sh(f'fw_slot "{self.at("cmdline")}"', booted)
                self.assertEqual(r.stdout, want + "\n" if want else "")

    def test_slot_a_where_the_slot_is_unknown(self):
        devs = self.phone()
        ops, log = self.boot("")
        self.assertIn(f"mount -t ext4 -o {EXT4} {devs['vendor_a']} {self.parts}/vendor_a", ops)
        for name in ("vendor_b", "modem_b", "bluetooth_b"):
            self.assertNotIn(name, " ".join(ops))
        self.assertIn("log: firmware: the slot this boot started is unknown: slot a's partitions\n", log)
        self.assertEqual(self.linked(f"{FIRMWARE}/modem.mbn"), "modem_a image/modem.mdt\n")

    # An image with the firmware package (yocto/kas/fajita-closedfw.yml):
    # its files are used, the partitions never touched.
    def test_an_image_with_its_own(self):
        self.phone()
        self.write(f"root/lib/firmware/{FIRMWARE}/adsp.mbn", "the image's\n")
        ops, log = self.boot("b")
        self.assertEqual(ops, [])
        self.assertEqual(log, f"log: firmware: the image has its own in {FIRMWARE}: the phone's partitions are not read\n")
        self.assertEqual(self.read("sys/module/firmware_class/parameters/path"), "")
        # An empty directory is no firmware.
        os.remove(self.at(f"root/lib/firmware/{FIRMWARE}/adsp.mbn"))
        ops, _ = self.boot("b")
        self.assertEqual(len(ops), 5, ops)

    def test_nothing_without_the_file(self):
        self.phone()
        ops, log = self.boot("b", conf=self.at("etc/none"))
        self.assertEqual((ops, log), ([], ""))
        ops, log = self.boot("b", conf=self.conf("# none here\nfirmware=\nfirmware=vendor ab /firmware x\n"))
        self.assertEqual(ops, [])
        self.assertEqual(log, f"log: firmware: {self.at('etc/firmware.conf')} names no source\n")

    # The partitions not there: waited for 10 s in all (the UFS's units
    # come up one after the other), then the start goes on without them.
    def test_partitions_that_never_come(self):
        ops, log = self.boot("b")
        self.assertEqual(self.read("slept").split(), ["1"] * 10)
        self.assertEqual(ops, [f"mount -t tmpfs -o {TMPFS} tmpfs {self.at('run')}",
                               f"mount --move {self.at('run')} {self.at('root')}/run"])
        for name in ("vendor_b", "modem_b", "bluetooth_b"):
            self.assertEqual(log.count(f"log: firmware: no partition {name}\n"), 1, log)
        self.assertIn("log: firmware: nothing linked: the coprocessors have no firmware\n", log)
        self.assertEqual(self.read("sys/module/firmware_class/parameters/path"), "")

    # One that comes late is waited for; what is not a file system, or does
    # not mount, is left out and the others are taken.
    def test_what_does_not_mount(self):
        devs = self.phone(only=("vendor_b", "bluetooth_b"))
        self.part("sda30", "modem_b", "none")
        self.write("dev/sda12.bad", "")
        ops, log = self.boot("b")
        self.assertIn(f"log: firmware: modem_b: neither vfat nor ext4 on {self.at('dev/sda30')}\n", log)
        self.assertIn(f"log: firmware: vendor_b (ext4, {devs['vendor_b']}) does not mount read-only\n", log)
        self.assertEqual([op for op in ops if " -t " in op and "tmpfs" not in op],
                         [f"mount -t ext4 -o {EXT4} {devs['vendor_b']} {self.parts}/vendor_b",
                          f"mount -t vfat -o {VFAT} {devs['bluetooth_b']} {self.parts}/bluetooth_b"])
        self.assertEqual(self.linked("qca/crbtfw21.tlv"), "bluetooth_b image/crbtfw21.tlv\n")
        self.assertFalse(os.path.exists(os.path.join(self.lib, FIRMWARE)))
        self.assertIn("log: firmware: 4 linked; ", log)
        self.assertEqual(self.read("slept"), "")

    def test_a_partition_without_the_directory(self):
        devs = self.phone(only=("vendor_b",))
        self.part("sda30", "modem_b", "vfat", {"VERINFO/VER_INFO.TXT": "x\n"})
        self.part("sda31", "bluetooth_b", "vfat", {"IMAGE/CRBTFW21.TLV": "bt\n"})
        _, log = self.boot("b")
        self.assertIn("log: firmware: modem_b has no image/\n", log)
        self.assertEqual(self.linked(f"{FIRMWARE}/a630_zap.mbn"), "vendor_b firmware/a630_zap.mdt\n")
        self.assertIn(devs["vendor_b"], self.read("ops"))

    def test_a_kernel_that_does_not_take_the_path(self):
        self.phone()
        shutil.rmtree(self.at("sys/module"))
        _, log = self.boot("b")
        self.assertIn(f"log: firmware: 24 linked, but firmware_class.path does not take {self.lib}: the kernel does "
                      "not look there\n", log)

    def test_run_that_does_not_move(self):
        self.phone()
        self.env["MOVE_FAILS"] = "1"
        _, log = self.boot("b")
        self.assertIn("log: firmware: /run does not move into the root file system: the kernel finds no firmware "
                      "there\n", log)

    # A source of a partition that is not a pair; a name of the sources
    # never runs.
    def test_the_lines(self):
        self.part("sda40", "modem", "vfat", {"IMAGE/ADSP.MDT": "adsp\n", "IMAGE/ADSP.B00": "seg\n"})
        ops, log = self.boot("b", conf=self.conf("firmware=modem single image qcom/x\n"))
        self.assertIn(f"mount -t vfat -o {VFAT} {self.at('dev/sda40')} {self.parts}/modem", ops)
        self.assertEqual(self.linked("qcom/x/adsp.mbn"), "adsp\n")
        lines = ["# a comment",
                 "firmware=vendor ab firmware qcom/x",
                 "firmware=modem single image qcom/x adsp.mdt wlanmdsp.mbn",
                 "firmware=bluetooth ab image . crbtfw21.tlv",
                 "firmware=vendor ab etc/firmware . tfa98xx.cnt",
                 "firmware=bad ab /image qcom/x",
                 "firmware=bad ab image ../x",
                 "firmware=bad ab image qcom/./x",
                 "firmware=bad ab image qcom/x/",
                 "firmware=bad ab image qcom//x",
                 "firmware=bad ab image",
                 "firmware=bad xy image qcom/x",
                 "firmware=b@d ab image qcom/x",
                 "firmware=0bad ab image qcom/x",
                 "firmware=bad ab image qcom/x *",
                 "firmware=bad ab image qcom/x .hidden",
                 "firmware=bad ab image qcom/x a/b",
                 "firmware=bad ab image qcom/x $(reboot)",
                 " firmware=bad ab image qcom/x"]
        r = self.sh(f'fw_sources "{self.conf(chr(10).join(lines) + chr(10))}"')
        self.assertEqual(r.stdout, "vendor ab firmware qcom/x\nmodem single image qcom/x adsp.mdt wlanmdsp.mbn\n"
                                   "bluetooth ab image . crbtfw21.tlv\nvendor ab etc/firmware . tfa98xx.cnt\n")

    def test_the_files_a_source_takes(self):
        for name, names, want in (("adsp.mdt", "", True), ("adsp.b03", "", True), ("x.cnt", "tfa98xx.cnt", False),
                                  ("tfa98xx.cnt", "a.mbn tfa98xx.cnt", True), ("adsp.b03", "adsp.mdt", True),
                                  ("adsp.b03", "adsp.mbn", False), ("adsp.b0", "adsp.mdt", False),
                                  ("cdsp.b00", "adsp.mdt", False), ("adsp.mdt.b00", "adsp.mdt", False)):
            with self.subTest(name=name, names=names):
                self.assertEqual(self.sh(f'fw_want "{name}" "{names}" && echo yes').stdout, "yes\n" if want else "")


class Board(unittest.TestCase):
    """tools/sku.py's [partitions] firmware and the firmware.conf it writes."""

    def test_the_6t(self):
        board = sku.load("boards", "oneplus-fajita")
        self.assertEqual(sku.firmware_conf(board).splitlines()[1:], [
            f"firmware=vendor ab firmware {FIRMWARE}",
            f"firmware=modem ab image {FIRMWARE}",
            "firmware=bluetooth ab image qca/OnePlus/enchilada",
            "firmware=bluetooth ab image qca",
            "firmware=vendor ab firmware . tfa98xx.cnt",
            "firmware=vendor ab etc/firmware . tfa98xx.cnt"])
        self.assertTrue(sku.firmware_conf(board).startswith("# "))
        self.assertIn("partitions.firmware", board["unverified"])
        self.assertEqual(sku.firmware_conf(sku.load("boards", "qemuarm64")), "")
        self.assertEqual(sku.firmware_conf(sku.load("boards", "qcm6490-ref")), "")

    def test_refused(self):
        b = sku.load("boards", "oneplus-fajita")
        good = b["partitions"]["firmware"]
        for fw, why in (([], "is a list of"),
                        ("vendor", "is a list of"),
                        ([dict(good[0], size=1)], "unknown 'size'"),
                        ([dict(good[0], part="system")], "part 'system' is not a partition of the table with the role "
                                                         "firmware or android"),
                        ([dict(good[0], part="boot")], "part 'boot' is not"),
                        ([dict(good[0], part="nowhere")], "part 'nowhere' is not"),
                        ([dict(good[0], dir="/firmware")], "dir '/firmware' is a directory below"),
                        ([dict(good[0], dir="firmware/../x")], "dir 'firmware/../x' is a directory below"),
                        ([good[0], dict(good[5], dir="etc/")], "dir 'etc/' is a directory below"),
                        ([dict(good[0], into="qcom/")], "into 'qcom/' is a directory below"),
                        ([dict(good[0], into=".")], "the first source's into is not \".\""),
                        ([good[0], dict(good[1], into="..")], "into '..' is a directory below"),
                        ([good[0], dict(good[4], files=[])], "files \\[\\] is a list of file names"),
                        ([good[0], dict(good[4], files=["a/b"])], "files \\['a/b'\\] is a list"),
                        ([good[0], dict(good[4], files="tfa98xx.cnt")], "files 'tfa98xx.cnt' is a list"),
                        ([good[0], good[1], good[0]], "vendor's firmware into qcom/sdm845/OnePlus/enchilada twice")):
            with self.subTest(fw=fw):
                with self.assertRaisesRegex(sku.Bad, why):
                    sku.check_partitions("x", dict(b, partitions={**b["partitions"], "firmware": fw}))
        sku.check_partitions("x", dict(b, partitions={**b["partitions"], "firmware": good[:1]}))


class Wiring(unittest.TestCase):
    def read(self, *path):
        with open(os.path.join(*path)) as f:
            return f.read()

    # In every layout before switch_root, after the data partition is
    # mounted: the userdata layout's slot from the command line, the A/B
    # one's the slot opened; /run moved before /dev.
    def test_slot_init(self):
        init = self.read(FILES, "slot-init")
        self.assertIn(". /usr/lib/phone/slot-choose\n. /usr/lib/phone/fw-parts\nparts_conf ", init)
        self.assertIn('\tdata_told /root/var/lib/slots\n\tfw_parts /etc/phone/firmware.conf /root "$(fw_slot /proc/cmdline)"\n'
                      '\tlog "starting /sbin/init"\n\tfw_move /root\n\tmount --move /dev /root/dev\n', init)
        self.assertTrue(init.endswith('fi\nfw_parts /etc/phone/firmware.conf /root "$slot"\nfw_move /root\n'
                                      'mount --move /dev /root/dev\numount /sys /proc\nexec switch_root /root /sbin/init\n'))
        self.assertEqual(init.count("exec switch_root"), 2)
        self.assertEqual(init.count("fw_move /root\n"), 2)

    def test_the_recipes(self):
        ota = self.read(OTA, "phone-ota_0.1.bb")
        self.assertRegex(ota, r'(?m)^SRC_URI = "[^"]*file://fw-parts ')
        self.assertRegex(ota, r"(?m)^    install -m 0644 [^\n]* \$\{S\}/fw-parts \$\{D\}\$\{nonarch_libdir\}/phone/$")
        self.assertRegex(ota, r'(?s)FILES:\$\{PN\}-init = "[^"]*\$\{nonarch_libdir\}/phone/fw-parts"')
        recipe = self.read(SKU_RECIPE)
        self.assertIn(" file://firmware.conf ", recipe)
        self.assertIn('PHONE_FIRMWARE_PARTS ??= "0"\n', recipe)
        self.assertIn('    if [ "${PHONE_FIRMWARE_PARTS}" = 1 ]; then\n', recipe)
        guarded = recipe[recipe.index('    if [ "${PHONE_FIRMWARE_PARTS}" = 1 ]; then\n'):]
        guarded = guarded[:guarded.index("\n    fi\n")]
        self.assertIn("install -m 0644 ${S}/firmware.conf ${D}${sysconfdir}/phone/firmware.conf", guarded)
        self.assertEqual(recipe.count("firmware.conf ${D}"), 1)
        self.assertIn('FILES:${PN}-partitions = "${sysconfdir}/phone/partitions.conf ${sysconfdir}/phone/firmware.conf"',
                      recipe)
        initramfs = self.read(FW, "yocto", "meta-phone", "recipes-core", "images", "phone-initramfs.bb")
        self.assertRegex(initramfs, r"PHONE_INITRAMFS_EXTRA \?\?= \"\$\{@'phone-sku-partitions phone-abslot' if "
                                    r"d\.getVar\('PHONE_SLOT_KEEPER'\) == 'abl'")


if __name__ == "__main__":
    unittest.main()
