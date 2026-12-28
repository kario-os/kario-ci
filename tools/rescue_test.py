"""phone-initramfs' rescue mode (phone-ota's rescue, 43-phone-partitions.md
§8.4), its shell half: the script sourced as slot-init sources it, with
slot-abl, slot-choose and data-wipe, against a made-up sysfs, /dev and
storage. phone-rescue (its screens), mount, umount, mkfs.ext4, rauc-rescue,
phone-abslot, dmesg, reboot and poweroff are stand-ins that log what they
are asked; the screens' answers come from a list. A device's file system is
a directory the stand-in mount links in.

Rescue mode follows the boots of the good slot that never came up healthy
and leaves charger and factory boots out, and comes when the bootloader
puts kario.rescue=1 on the command line; it finds USB storage and SD
cards and never the phone's own storage; it saves the logs into a new
directory there; its factory reset is the board's own (made anew with a
state partition, emptied in place without one), repairs a data partition
that does not mount first (and says when the repair left no device key),
keeps the identity and the anti-theft record,
turns "Allow OEM unlocking" off once its request is down, and asks first;
it installs a bundle from the
storage with RAUC told the good slot is the booted one; the data
partition is mounted for the wipe only. While the state partition does
not mount it neither erases nor installs, and says why. Where the
bootloader keeps the slot, its logs show both slots as phone-abslot reads
them."""
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import sku  # noqa: E402

FW = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
FILES = os.path.join(FW, "yocto", "meta-phone", "recipes-phone", "phone-ota", "files")
WIPE = os.path.join(FW, "yocto", "meta-phone", "recipes-phone", "phone-wipe", "files", "data-wipe")
LOST = "phone-wipe: the data partition's repair left no device key: the device's keys and certificates are lost"
# e2fsck repairing from a backup superblock clears the inodes it finds
# damaged: of the data partition only phone/factory/ and the persistent
# area (slots/) are left, the device's key gone with the rest.
E2FSCK_CLEARS = ('#!/bin/sh\necho "e2fsck $*" >> "$CALLS"\nd=$FS/vda5.damaged\n'
                 'mv "$d/phone/factory" "$FS/factory" && mv "$d/slots" "$FS/slots" && rm -r "$d" &&\n'
                 '\tmkdir -p "$d/phone" "$d/lost+found" && mv "$FS/factory" "$d/phone/" && mv "$FS/slots" "$d/" &&\n'
                 '\tmv "$d" "$FS/vda5"\nexit 1\n')
# e2fsck reconnecting slots/, its name gone, into lost+found under its
# inode number.
E2FSCK_MOVES_SLOTS = ('#!/bin/sh\necho "e2fsck $*" >> "$CALLS"\nd=$FS/vda5.damaged\n'
                      'mkdir -p "$d/lost+found" && mv "$d/slots" "$d/lost+found/#12" && mv "$d" "$FS/vda5"\nexit 1\n')

STUBS = {
    "phone-rescue": r'''#!/bin/sh
echo "phone-rescue $*" >> "$CALLS"
[ "$1" = held ] && exit "${HELD:-1}"
if [ "$1" = oemunlock ]; then
	[ -e "$REQUEST" ] && echo "oemunlock: the request is down" >> "$CALLS"
	echo "${OEM_SAID:-phone-oemunlock: not allowed}"
	exit "${OEM_RC:-0}"
fi
shift
while :; do
	case $1 in
	-lang | -idle | -tty) shift 2 ;;
	*) break ;;
	esac
done
case $1 in
main | wipe | bundles | install)
	a=$(head -n 1 "$ANSWERS")
	sed -i 1d "$ANSWERS"
	echo "${a:-poweroff}"
	;;
message) echo back ;;
esac
''',
    "mount": r'''#!/bin/sh
echo "mount $*" >> "$CALLS"
while [ $# -gt 2 ]; do
	case $1 in
	-t | -o) shift 2 ;;
	*) shift ;;
	esac
done
case $1 in
"$PHONE_DEV"/*) src=$FS/${1##*/} ;;
*) src=$1 ;;
esac
[ -d "$src" ] || { echo "mount: $1: no file system" >&2; exit 32; }
rmdir "$2" 2> /dev/null || rm -f "$2"
ln -s "$src" "$2"
''',
    "umount": '#!/bin/sh\necho "umount $*" >> "$CALLS"\n[ -L "$1" ] && rm "$1" && mkdir "$1"\nexit 0\n',
    "mkfs.ext4": '#!/bin/sh\necho "mkfs.ext4 $*" >> "$CALLS"\nfor a; do d=$a; done\nrm -rf "${FS:?}/${d##*/}" && mkdir "$FS/${d##*/}"\n',
    "rauc-rescue": '#!/bin/sh\necho "rauc-rescue $*" >> "$CALLS"\necho "${RAUC_OUT:-Installing done.}"\nexit "${RAUC_RC:-0}"\n',
    "phone-abslot": r'''#!/bin/sh
echo "phone-abslot $*" >> "$CALLS"
case $* in
status) printf 'boot_a: priority 14, tries left 0, unbootable\nboot_b: active, priority 15, tries left 0, successful\nbooted: b\n' ;;
"--booted "[ab]" slots") printf 'slot=b\ngood=b\ntries=0\nbooted=%s\n' "$2" ;;
*) echo "usage: phone-abslot ..." >&2; exit 2 ;;
esac
''',
    "dmesg": '#!/bin/sh\necho "[    0.000000] Booting Linux"\n',
    "modprobe": r'''#!/bin/sh
echo "modprobe $*" >> "$CALLS"
case " $MODPROBE_FAILS " in
*" $1 "*) echo "modprobe: module $1 not found in modules.dep" >&2; exit 1 ;;
esac
''',
    "reboot": '#!/bin/sh\necho "reboot $*" >> "$CALLS"\n',
    "poweroff": '#!/bin/sh\necho "poweroff $*" >> "$CALLS"\n',
}


# What the initramfs' BusyBox has that the scripts use; nothing else of the
# host is on the tests' PATH (its own mkfs.ext4 or rauc).
HOST = ("cat chmod cp date dd dirname grep head ln ls mkdir mv od printf readlink rm rmdir "
        "sed sleep sync tail touch tr wc").split()


def fat(magic_at=82):
    b = bytearray(1024)
    b[magic_at:magic_at + 3] = b"FAT"
    b[510:512] = b"\x55\xaa"
    return bytes(b)


def exfat():
    b = bytearray(1024)
    b[3:11] = b"EXFAT   "
    b[510:512] = b"\x55\xaa"
    return bytes(b)


class Rescue(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)
        for d in ("bin", "host", "sys/class/block", "dev", "fs", "run", "state", "slots", "sys/fs/pstore"):
            os.makedirs(self.at(d))
        for name, text in STUBS.items():
            self.write("bin/" + name, text, 0o755)
        for name in HOST:
            os.symlink(shutil.which(name), self.at("host/" + name))
        self.calls = self.at("calls")
        self.answers = self.at("answers")
        self.write("calls", "")
        self.env = {}
        # The phone's own disk: the root slots and the data partition.
        for dev, name in (("vda2", "rootfs_a"), ("vda3", "rootfs_b"), ("vda5", "data")):
            self.write(f"sys/class/block/{dev}/uevent", f"MAJOR=254\nDEVNAME={dev}\nPARTNAME={name}\n")
            self.write("dev/" + dev, "")
        self.data = self.at("fs/vda5")
        self.write("fs/vda5/phone/keystore/device.key", "the device's key")
        self.write("fs/vda5/phone/factory/cert.pem", "the factory's certificate")
        self.write("fs/vda5/phone/notes.db", "the user's notes")
        self.write("fs/vda5/iwd/home.psk", "the user's Wi-Fi")
        # slot-init makes the persistent area at every boot: on a board
        # without a state partition, the data partition's slots/.
        os.makedirs(self.at("fs/vda5/slots"))
        self.write("state/boot", "slot=a\ngood=a\ntries=0\nbooted=a\n")
        self.write("sys/fs/pstore/console-ramoops-0", "the last boot's console")

    def at(self, path):
        return os.path.join(self.dir, path)

    def write(self, path, text, mode=0o644):
        p = self.at(path)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "wb" if isinstance(text, bytes) else "w") as f:
            f.write(text)
        os.chmod(p, mode)

    def read(self, path):
        with open(self.at(path)) as f:
            return f.read()

    def storage(self, dev, bus, content, fs=None):
        """A block device on bus (usb, sd, mmc or virtio) with content's
        boot sector; fs the directory of its files."""
        under = {
            "usb": "devices/platform/xhci/usb1/1-1/1-1:1.0/host0/target0:0:0/0:0:0:0/block/sdb",
            "sd": "devices/platform/sdhci/mmc_host/mmc1/mmc1:0001/block/mmcblk1",
            "mmc": "devices/platform/sdhci/mmc_host/mmc0/mmc0:0001/block/mmcblk0",
            "virtio": "devices/platform/virtio/block/vdb",
        }[bus]
        node = os.path.join(under, dev) if dev != os.path.basename(under) else under
        os.makedirs(self.at("sys/" + node), exist_ok=True)
        if bus in ("sd", "mmc"):
            card = under.split("/block/")[0]
            self.write(f"sys/{card}/type", "SD\n" if bus == "sd" else "MMC\n")
        os.symlink(self.at("sys/" + node), self.at("sys/class/block/" + dev))
        self.write("dev/" + dev, content)
        if fs is not None:
            os.makedirs(self.at("fs/" + dev), exist_ok=True)
            for name, text in fs.items():
                self.write(f"fs/{dev}/{name}", text)

    def sh(self, call, answers=(), state=True, rauc=True):
        """call after rescue and what slot-init sources before it; its exit
        status, output, and what the stand-ins were asked."""
        self.write("answers", "".join(a + "\n" for a in answers))
        if not rauc:
            os.remove(self.at("bin/rauc-rescue"))
        with open(os.path.join(FILES, "rescue")) as f:
            self.write("rescue", f.read().replace("/dev/kmsg", self.at("kmsg")))
        # data-wipe's log on stderr (wipe_said), as root too: never the
        # host's kernel log.
        with open(WIPE) as f:
            self.write("data-wipe", f.read().replace("/dev/kmsg", self.at("nowhere/kmsg")))
        script = (f'log() {{ echo "log: $*"; }}\ndata_part=data\n'
                  f'. {FILES}/slot-abl\n. {FILES}/slot-choose\n. {self.at("rescue")}\n{call}\n')
        env = {
            "PATH": self.at("bin") + os.pathsep + self.at("host"),
            "CALLS": self.calls, "ANSWERS": self.answers, "FS": self.at("fs"),
            "PHONE_SYSFS": self.at("sys"), "PHONE_DEV": self.at("dev"), "PHONE_RUN": self.at("run"),
            "PHONE_SLOTS": self.at("slots"), "PHONE_DATA_WIPE": self.at("data-wipe"),
            "PHONE_SYSRQ": self.at("sysrq-trigger"), "PHONE_ETC": self.at("etc"), "REQUEST": self.at("state/wipe/request"),
        }
        env.update(self.env)
        r = subprocess.run([shutil.which("sh"), "-c", script], capture_output=True, text=True, env=env, timeout=60)
        with open(self.calls) as f:
            calls = f.read().splitlines()
        self.write("calls", "")
        return r.returncode, r.stdout + r.stderr, calls

    def wipe_said(self):
        """The erase's stderr, data-wipe's log in it, which rescue_wipe
        keeps for its failure's screen."""
        err = self.at("run/rescue/wipe.err")
        return self.read("run/rescue/wipe.err") if os.path.exists(err) else ""

    def screens(self, calls):
        return [c.split(" ui ", 1)[1] for c in calls if c.startswith("phone-rescue ui ")]

    def mounts(self, calls, dev):
        return [c for c in calls if c.startswith("mount ") and f"/dev/{dev} " in c + " "]

    def test_unhealthy_boots_bring_rescue_mode(self):
        for n in (1, 2, 3):
            rc, out, _ = self.sh(f'rescue_due {self.at("state")}')
            self.assertEqual(rc, 1, out)
            self.assertEqual(self.read("state/rescue"), f"unhealthy={n}\n")
        rc, out, _ = self.sh(f'rescue_due {self.at("state")} && echo "boots $rescue_boots"')
        self.assertEqual(rc, 0, out)
        self.assertIn("boots 3", out)
        self.assertFalse(os.path.exists(self.at("state/rescue")), "the count did not start over")
        # Parsed, never run.
        self.write("state/rescue", "unhealthy=$(touch pwned)\n")
        self.assertEqual(self.sh(f'cd {self.dir} && rescue_due {self.at("state")}')[0], 1)
        self.assertFalse(os.path.exists(self.at("pwned")))
        self.assertEqual(self.read("state/rescue"), "unhealthy=1\n")

    def test_state_is_synced_before_its_rename(self):
        self.write("bin/sync", '#!/bin/sh\necho sync >> "$CALLS"\n', 0o755)
        self.write("bin/mv", f'#!/bin/sh\necho "mv $*" >> "$CALLS"\nexec {shutil.which("mv")} "$@"\n', 0o755)
        state = self.at("state")
        for call, new, old in (("rescue_due", "rescue.new", "rescue"),
                               ("rescue_request", "wipe/request.new", "wipe/request")):
            _, out, calls = self.sh(f"{call} {state}")
            got = [c.strip() for c in calls if c.split()[0] in ("sync", "mv")]
            self.assertEqual(got, ["sync", f"mv {state}/{new} {state}/{old}", "sync"], out)
            self.assertFalse(os.path.exists(f"{state}/{new}"))
        self.assertEqual(self.read("state/rescue"), "unhealthy=1\n")
        self.assertRegex(self.read("state/wipe/request"), r"^kario-wipe/1 rescue [0-9]+\n$")

    def test_charger_and_factory_boots_do_not_count(self):
        for cmdline, counts in (("console=ttyAMA0 root=/dev/vda2", True),
                                ("androidboot.mode=charger console=ttyMSM0", False),
                                ("console=ttyMSM0 kario.factory=1", False),
                                ("kario.factory=10", True)):
            self.write("cmdline", cmdline + "\n")
            rc, out, _ = self.sh(f'rescue_counts {self.at("cmdline")}')
            self.assertEqual(rc == 0, counts, cmdline)

    def test_the_bootloader_asks_for_rescue_mode(self):
        for cmdline, asked in (("console=ttyMSM0 kario.rescue=1", True),
                               ("kario.rescue=1 androidboot.slot_suffix=_a", True),
                               ("kario.rescue=1", True),
                               ("console=ttyAMA0 root=/dev/vda2", False),
                               ("kario.rescue=0", False),
                               ("kario.rescue=10", False),
                               ("xkario.rescue=1", False),
                               ("console=ttyMSM0 kario.factory=1", False)):
            self.write("cmdline", cmdline + "\n")
            rc, out, _ = self.sh(f'rescue_asked {self.at("cmdline")}')
            self.assertEqual(rc == 0, asked, f"{cmdline}: {out}")
        self.assertNotEqual(self.sh(f'rescue_asked {self.at("no-cmdline")}')[0], 0)
        _, out, calls = self.sh(f'rescue asked {self.at("state")}', ["poweroff"])
        self.assertEqual(self.screens(calls)[0], "-idle 10m main asked ", out)
        self.assertIn("log: rescue mode: asked\n", out)

    def test_storage_is_usb_or_sd_never_the_phones_own(self):
        self.storage("sdb1", "usb", fat())
        self.storage("mmcblk1p1", "sd", exfat())
        self.storage("mmcblk0p1", "mmc", fat())
        self.storage("vdb", "virtio", fat(54))
        rc, out, _ = self.sh("rescue_storage")
        self.assertEqual(rc, 0, out)
        self.assertEqual(sorted(out.splitlines()), [f"{self.at('dev')}/mmcblk1p1 exfat", f"{self.at('dev')}/sdb1 vfat"])

    def test_storage_without_fat_or_exfat_is_not_used(self):
        self.storage("sdb1", "usb", b"\0" * 1024)
        self.assertEqual(self.sh("rescue_storage")[1], "")

    def test_the_keys_start_rescue_mode(self):
        self.env["HELD"] = "0"
        rc, out, calls = self.sh("rescue_keys_start\nrescue_keys_held && echo held")
        self.assertIn("held", out)
        self.assertIn("phone-rescue held -wait 2s -window 500ms volumedown power", calls)
        self.env["HELD"] = "1"
        self.assertNotIn("held", self.sh("rescue_keys_start\nrescue_keys_held && echo held")[1])

    def test_the_boards_keys(self):
        conf = self.at("partitions.conf")

        def held(text):
            if text is None:
                conf_path = self.at("no-partitions.conf")
            else:
                self.write("partitions.conf", text)
                conf_path = conf
            rc, out, calls = self.sh(f'cd {self.dir} && rescue_keys_conf {conf_path}\nrescue_keys_start\n'
                                     'rescue_keys_held && echo held')
            return out, [c for c in calls if c.startswith("phone-rescue held ")]

        self.env["HELD"] = "0"
        # As tools/sku.py writes them: the 6T's (the default pair) and a board's own.
        out, calls = held(sku.partitions_conf(sku.load("boards", "oneplus-fajita")))
        self.assertEqual(calls, ["phone-rescue held -wait 2s -window 500ms volumedown power"], out)
        self.assertIn("held", out)
        out, calls = held("slots=abl\nrescue_keys=volumeup  power\nrescue_keys=volumedown power\n")
        self.assertEqual(calls, ["phone-rescue held -wait 2s -window 500ms volumeup power"], out)
        # No line or no file: today's pair.
        for text in ("slots=abl\nroot=system\n", None):
            self.assertEqual(held(text)[1], ["phone-rescue held -wait 2s -window 500ms volumedown power"], text)
        # None: the initramfs reads none of the board's keys, so none are looked for.
        out, calls = held("slots=abl\nrescue_keys=\n")
        self.assertEqual(calls, [], out)
        self.assertNotIn("held", out.splitlines())
        self.assertIn("log: rescue mode: the board names no keys for it\n", out)
        # Parsed, never run: anything but phone-rescue's names leaves today's pair.
        self.write("power", "")
        for line in ("$(touch pwned) power", "volumedown;touch pwned", "volumedown `touch pwned`", "* power",
                     "volumedown f1", "volumedown mute", "volumedown\tpower", "VOLUMEDOWN power", "volumedown power -h"):
            out, calls = held(f"rescue_keys={line}\n")
            self.assertEqual(calls, ["phone-rescue held -wait 2s -window 500ms volumedown power"], line)
            self.assertIn(": volumedown power instead", out, line)
            self.assertFalse(os.path.exists(self.at("pwned")), line)

    def test_without_phone_rescue_it_returns(self):
        os.remove(self.at("bin/phone-rescue"))
        rc, out, _ = self.sh(f'rescue_keys_start\nrescue_keys_held || echo "no keys"\nrescue verify {self.at("state")} || echo returned')
        self.assertIn("no keys", out)
        self.assertIn("returned", out)
        self.assertIn("this initramfs has no phone-rescue", out)

    def test_the_main_screen_and_power_off(self):
        rc, out, calls = self.sh(f'rescue boots {self.at("state")}\necho "not reached"', ["reboot"])
        self.assertEqual(rc, 0, out)
        self.assertNotIn("not reached", out)
        self.assertEqual(self.screens(calls), ["-idle 10m main boots ", "busy reboot"])
        self.assertIn("reboot -f", calls)
        # Idle for 10 minutes: off.
        rc, out, calls = self.sh(f'rescue verify {self.at("state")}', ["idle"])
        self.assertIn("poweroff -f", calls)
        self.assertFalse(os.path.exists(self.at("sysrq-trigger")))

    def test_off_without_busybox_poweroff(self):
        # The initramfs' BusyBox has no poweroff: sysrq's o, then a wait for
        # the kernel's worker; its b only where that never powered off.
        os.remove(self.at("bin/poweroff"))
        os.remove(self.at("bin/reboot"))
        self.write("bin/sleep", '#!/bin/sh\necho "sleep $* after $(cat "$PHONE_SYSRQ")" >> "$CALLS"\n', 0o755)
        for answer, off in (("poweroff", True), ("idle", True), ("reboot", False)):
            rc, out, calls = self.sh(f'rescue verify {self.at("state")}\necho "not reached"', [answer])
            self.assertEqual(rc, 0, out)
            self.assertNotIn("not reached", out)
            self.assertEqual(self.screens(calls)[-1], "busy " + ("poweroff" if off else "reboot"), answer)
            self.assertEqual([c for c in calls if c.startswith("sleep ")], ["sleep 10 after o"] if off else [], answer)
            self.assertEqual(self.read("sysrq-trigger"), "b\n", answer)
            os.remove(self.at("sysrq-trigger"))

    def test_the_users_language(self):
        self.write("state/locale", "lang=es\n")
        _, _, calls = self.sh(f'rescue keys {self.at("state")}', ["poweroff"])
        self.assertEqual(self.screens(calls)[0], "-lang es -idle 10m main keys ")
        self.write("state/locale", "lang=es; reboot\n")
        _, _, calls = self.sh(f'rescue keys {self.at("state")}', ["poweroff"])
        self.assertEqual(self.screens(calls)[0], "-idle 10m main keys ")

    def test_the_shells_copy_of_each_language(self):
        # The Shell's copy (shell/language.go's keepLangCopy): its
        # langCopyFile in the persistent area, `lang=<tag>` and a newline,
        # for each language it offers.
        with open(os.path.join(FW, "shell", "language.go"), encoding="utf-8") as f:
            name = re.search(r'^const langCopyFile = "([^"/]+)"$', f.read(), re.M)
        self.assertIsNotNone(name, "the Shell writes no copy of the language")
        with open(os.path.join(FW, "i18n", "languages.json"), encoding="utf-8") as f:
            tags = [lang["id"] for lang in json.load(f)["languages"]]
        self.assertIn("zh-Hant", tags)
        for tag in tags:
            self.write("state/" + name.group(1), f"lang={tag}\n")
            _, _, calls = self.sh(f'rescue keys {self.at("state")}', ["poweroff"])
            self.assertEqual(self.screens(calls)[0], f"-lang {tag} -idle 10m main keys ", tag)

    # A flip's outer display (its outer.conf, as tools/sku.py writes it): in
    # the background, the display's modules loaded in their order, then
    # phone-rescue's message there in the user's language where rescue mode
    # has a copy of it, while the main screen comes up on the inner display.
    # Nothing without the file; a file naming no display refused, and
    # anything but names in it.
    def test_the_outer_display(self):
        def outer(text, lang=None):
            for f in ("etc/phone/outer.conf", "state/locale"):
                if os.path.exists(self.at(f)):
                    os.remove(self.at(f))
            if text is not None:
                self.write("etc/phone/outer.conf", text)
            if lang:
                self.write("state/locale", f"lang={lang}\n")
            _, out, calls = self.sh(f'cd {self.dir} && rescue keys {self.at("state")}', ["poweroff"])
            self.assertEqual(self.screens(calls)[0], ("-lang es " if lang else "") + "-idle 10m main keys ", text)
            return out, [c for c in calls if c.startswith(("modprobe ", "phone-rescue outer "))]

        qemu = sku.outer_conf(sku.resolve("qemu-flip"))
        self.assertEqual(outer(qemu)[1], ["phone-rescue outer -driver virtio_gpu -size 144x168"])
        settings = {"CONFIG_SPI_QCOM_GENI": ("m", "a.cfg"), "CONFIG_TINYDRM_SHARP_MEMORY": ("m", "a.cfg")}
        with mock.patch.object(sku, "machine_settings", return_value=(settings, None)):
            flip = sku.outer_conf({"sku": {"id": "ref-flip-qcm6490-4g"}, "board": sku.load("boards", "qcm6490-flip"),
                                   "outer": sku.load("displays", "ls013b7dh05")})
        want = ["modprobe spi-geni-qcom", "modprobe sharp-memory",
                "phone-rescue outer -lang es -driver sharp_memory_display -size 144x168"]
        out, calls = outer(flip, "es")
        self.assertEqual(calls, want, out)
        self.assertNotIn("outer display", out)
        # A module that does not load is said; the display is still waited for.
        self.env["MODPROBE_FAILS"] = "spi-geni-qcom"
        out, calls = outer(flip, "es")
        self.assertEqual(calls, want, out)
        self.assertIn("log: rescue mode: the outer display's module spi-geni-qcom does not load: "
                      "modprobe: module spi-geni-qcom not found in modules.dep\n", out)
        del self.env["MODPROBE_FAILS"]
        out, calls = outer(None)
        self.assertEqual(calls, [], out)
        self.assertNotIn("outer display", out)
        conf = self.at("etc/phone/outer.conf")
        for text in ("# no display\nmodules=sharp-memory\n", "drm_driver=sharp_memory_display\n", "size=144x168\n"):
            out, calls = outer(text)
            self.assertEqual(calls, [], text)
            self.assertIn(f"log: rescue mode: {conf} names no outer display\n", out)
        # Parsed, never run.
        for text in ("drm_driver=$(touch pwned)\nsize=144x168\n", "drm_driver=a b\nsize=144x168\n",
                     "drm_driver=x\nsize=144x168; touch pwned\n", "drm_driver=x\nsize=`touch pwned`\n"):
            out, calls = outer(text)
            self.assertEqual(calls, [], text)
            self.assertIn("names no outer display", out, text)
        for text in ("drm_driver=x\nsize=1x1\nmodules=sharp-memory; touch pwned\n",
                     "drm_driver=x\nsize=1x1\nmodules=$(touch pwned)\n", "drm_driver=x\nsize=1x1\nmodules=*\n"):
            self.assertEqual(outer(text)[1], ["phone-rescue outer -driver x -size 1x1"], text)
        self.assertFalse(os.path.exists(self.at("pwned")))

    def test_logs_are_saved_to_usb(self):
        self.storage("sdb1", "usb", fat(), {"photo.jpg": "the user's photo"})
        # RAUC's status where system.conf has it, and where an earlier build did.
        self.write("state/rauc.raucs", "[slot.rootfs.1]\nbundle.version=7003\n")
        self.write("state/rauc/rootfs.0.raucs", "[slot]\nbundle.version=7002\n")
        rc, out, calls = self.sh(f'rescue keys {self.at("state")}', ["save", "save"])
        self.assertEqual(rc, 0, out)
        saved = sorted(d for d in os.listdir(self.at("fs/sdb1")) if d.startswith("kario-rescue-"))
        self.assertEqual(len(saved), 2, os.listdir(self.at("fs/sdb1")))
        d = "fs/sdb1/" + saved[0]
        self.assertIn("Booting Linux", self.read(d + "/kernel.txt"))
        self.assertEqual(self.read(d + "/pstore-console-ramoops-0.txt"), "the last boot's console")
        slots = self.read(d + "/slots.txt")
        self.assertIn("rescue mode: keys", slots)
        self.assertIn("slot=a\ngood=a", slots)
        self.assertIn("--- rauc.raucs\n[slot.rootfs.1]\nbundle.version=7003", slots)
        self.assertIn("--- rauc/rootfs.0.raucs\n[slot]\nbundle.version=7002", slots)
        self.assertEqual(self.read("fs/sdb1/photo.jpg"), "the user's photo")
        self.assertEqual(len(self.mounts(calls, "sdb1")), 2)
        self.assertTrue(all("-o rw,nosuid,nodev,noexec" in m for m in self.mounts(calls, "sdb1")))
        self.assertIn(f"message saved {saved[0]} sdb1", self.screens(calls))
        self.assertEqual(self.mounts(calls, "vda5"), [], "the data partition was mounted")

    def test_logs_are_shown(self):
        rc, out, calls = self.sh(f'rescue verify {self.at("state")}', ["logs"])
        view = [s for s in self.screens(calls) if s.startswith("view ")]
        self.assertEqual(view, [f"view {self.at('run')}/rescue/logs.txt"])
        text = self.read("run/rescue/logs.txt")
        self.assertIn("=== slots.txt", text)
        self.assertIn("Booting Linux", text)
        self.assertEqual(self.mounts(calls, "vda5"), [])

    def test_the_bootloaders_slots_are_in_the_logs(self):
        # The 6T: the bootloader keeps the slot and there is no state
        # partition, so the GPT is the only slot information.
        self.storage("sdb1", "usb", fat(), {})
        rc, out, calls = self.sh('slots=abl slot=b\nrescue nowhere ""', ["logs", "save"])
        self.assertEqual(rc, 0, out)
        self.assertEqual([c for c in calls if c.startswith("phone-abslot ")],
                         ["phone-abslot status", "phone-abslot --booted b slots"] * 2)
        saved = [d for d in os.listdir(self.at("fs/sdb1")) if d.startswith("kario-rescue-")]
        for text in (self.read("run/rescue/logs.txt"), self.read(f"fs/sdb1/{saved[0]}/slots.txt")):
            self.assertIn("rescue mode: nowhere\n", text)
            self.assertIn("--- phone-abslot status\nboot_a: priority 14, tries left 0, unbootable\n"
                          "boot_b: active, priority 15, tries left 0, successful\nbooted: b\n"
                          "--- phone-abslot --booted b slots\nslot=b\ngood=b\ntries=0\nbooted=b\n", text)
        # The bootloader's slot unknown: its attributes only.
        _, out, calls = self.sh('slots=abl slot=\nrescue keys ""', ["logs"])
        self.assertEqual([c for c in calls if c.startswith("phone-abslot ")], ["phone-abslot status"], out)
        self.assertIn("booted: b\n", self.read("run/rescue/logs.txt"))
        # A state partition keeps the slot (QEMU): the boot state there, no phone-abslot.
        _, out, calls = self.sh(f'slots=state\nrescue verify {self.at("state")}', ["logs"])
        self.assertFalse([c for c in calls if c.startswith("phone-abslot ")], out)
        self.assertNotIn("phone-abslot", self.read("run/rescue/logs.txt"))

    def test_no_storage(self):
        rc, out, calls = self.sh(f'sleep() {{ :; }}\nrescue keys {self.at("state")}', ["save", "install"])
        self.assertEqual([s for s in self.screens(calls) if s.startswith("message")], ["message no-storage", "message no-storage"])

    def test_the_wipe_asks_first(self):
        rc, out, calls = self.sh(f'rescue keys {self.at("state")}', ["wipe", "cancel"])
        self.assertIn("wipe", self.screens(calls))
        self.assertEqual(self.mounts(calls, "vda5"), [])
        self.assertFalse(any(c.startswith("mkfs.ext4") for c in calls))
        self.assertNotIn("phone-rescue oemunlock off", calls)
        self.assertFalse(os.path.exists(self.at("state/wipe")))
        self.assertEqual(self.read("fs/vda5/phone/notes.db"), "the user's notes")

    def test_the_wipe_makes_the_data_partition_anew(self):
        self.write("state/antitheft.json", '{"locked": true}')
        rc, out, calls = self.sh(f'rescue keys {self.at("state")}', ["wipe", "wipe"])
        self.assertEqual(rc, 0, out)
        self.assertIn(f"mkfs.ext4 -F -q -L data {self.at('dev')}/vda5", calls)
        self.assertEqual(self.read("fs/vda5/phone/keystore/device.key"), "the device's key")
        self.assertEqual(self.read("fs/vda5/phone/factory/cert.pem"), "the factory's certificate")
        self.assertTrue(os.path.exists(self.at("fs/vda5/phone/keystore/data.salt")))
        self.assertFalse(os.path.exists(self.at("fs/vda5/phone/notes.db")))
        self.assertFalse(os.path.exists(self.at("fs/vda5/iwd")))
        self.assertFalse(os.path.exists(self.at("state/wipe")), "the request stayed")
        self.assertEqual(self.read("state/antitheft.json"), '{"locked": true}')
        self.assertIn("message wiped", self.screens(calls))
        self.assertIn("reboot -f", calls)

    def test_the_wipe_makes_the_data_partition_by_the_boards_crypt(self):
        # A board whose user data is encrypted: partitions.conf's crypt=,
        # which slot-init reads (parts_conf) before rescue mode, makes the
        # data partition anew with the features of encrypted directories
        # (43-phone-partitions.md §11.9); the same board without it, as before.
        board = sku.load("boards", "qemuarm64")
        conf = self.at("partitions.conf")
        for storage, opts in (({"crypt": "iv_ino_lblk_64"}, "-O encrypt,stable_inodes "), ({}, "")):
            self.write("partitions.conf", sku.partitions_conf(dict(board, storage=storage)))
            self.write("fs/vda5/phone/notes.db", "the user's notes")
            rc, out, calls = self.sh(f'parts_conf {conf}\nrescue keys {self.at("state")}', ["wipe", "wipe"])
            self.assertEqual(rc, 0, out)
            self.assertEqual([c for c in calls if c.startswith("mkfs.ext4")], [f"mkfs.ext4 -F -q {opts}-L data {self.at('dev')}/vda5"])
            self.assertEqual(self.read("fs/vda5/phone/keystore/device.key"), "the device's key")
            self.assertFalse(os.path.exists(self.at("fs/vda5/phone/notes.db")))
            self.assertFalse(os.path.exists(self.at("state/wipe")), "the request stayed")

    def test_the_wipe_repairs_a_data_partition_that_does_not_mount(self):
        # What a user whose data partition is broken reaches for: it does
        # not mount until e2fsck (a stand-in) repairs it, which the wipe
        # does first, the screen in the user's language, so the identity
        # is kept as on one that mounts.
        os.rename(self.data, self.data + ".damaged")
        self.write("bin/e2fsck", '#!/bin/sh\necho "e2fsck $*" >> "$CALLS"\nmv "$FS/vda5.damaged" "$FS/vda5"\nexit 1\n', 0o755)
        self.write("state/locale", "lang=es\n")
        self.env["TMPDIR"] = self.dir
        rc, out, calls = self.sh(f'rescue keys {self.at("state")}', ["wipe", "wipe"])
        self.assertEqual(rc, 0, out)
        self.assertTrue(os.path.exists(self.at("fs/vda5/phone/keystore/device.key")), out)
        self.assertEqual(self.read("fs/vda5/phone/keystore/device.key"), "the device's key")
        self.assertEqual(self.read("fs/vda5/phone/factory/cert.pem"), "the factory's certificate")
        self.assertFalse(os.path.exists(self.at("fs/vda5/phone/notes.db")))
        self.assertNotIn("are lost", self.wipe_said())
        self.assertEqual([c for c in calls if c.startswith("e2fsck ")], [f"e2fsck -f -y {self.at('dev')}/vda5"])
        screens = self.screens(calls)
        self.assertEqual(screens[screens.index("-lang es busy wiping"):screens.index("-lang es message wiped") + 1],
                         ["-lang es busy wiping", "-lang es busy checking", "-lang es message wiped"])

    def test_the_wipe_without_a_state_partition_empties_in_place(self):
        self.write("fs/vda5/slots/antitheft.json", '{"locked": true}')
        rc, out, calls = self.sh('rescue keys ""', ["wipe", "wipe"])
        self.assertEqual(rc, 0, out)
        self.assertFalse(any(c.startswith("mkfs.ext4") for c in calls), "made anew: the identity would be in memory only")
        self.assertEqual(self.read("fs/vda5/slots/antitheft.json"), '{"locked": true}')
        self.assertEqual(self.read("fs/vda5/phone/keystore/device.key"), "the device's key")
        self.assertFalse(os.path.exists(self.at("fs/vda5/phone/notes.db")))
        self.assertFalse(os.path.exists(self.at("fs/vda5/iwd/home.psk")))
        self.assertFalse(os.path.exists(self.at("fs/vda5/slots/wipe")))
        self.assertIn("reboot -f", calls)

    def test_the_wipe_keeps_the_record_of_the_ta(self):
        # Kario's TA keeps the lock screen PIN's record under a domain of
        # the data salt; phone-keystored's start ends the installation
        # before by the record of the TA's domains and the new salt
        # (43-phone-partitions.md §11.5). Both of rescue mode's erases,
        # in place and making the partition anew, keep the record byte
        # for byte and make the salt anew.
        record = '{"ta":"kario","pub":"the device key","data":["0a0b0c"]}'
        for state in (False, True):
            with self.subTest(state_partition=state):
                os.makedirs(self.at("fs/vda5/slots"), exist_ok=True)
                self.write("fs/vda5/phone/keystore/device-tee.json", record, 0o600)
                self.write("fs/vda5/phone/keystore/data.salt", b"the salt of the installation before", 0o600)
                self.write("fs/vda5/phone/notes.db", "the user's notes")
                rc, out, calls = self.sh(f'rescue keys {self.at("state") if state else ""!r}', ["wipe", "wipe"])
                self.assertEqual(rc, 0, out)
                self.assertEqual(any(c.startswith("mkfs.ext4") for c in calls), state)
                self.assertEqual(self.read("fs/vda5/phone/keystore/device-tee.json"), record)
                with open(self.at("fs/vda5/phone/keystore/data.salt"), "rb") as f:
                    salt = f.read()
                self.assertEqual(len(salt), 32)
                self.assertNotEqual(salt, b"the salt of the installation before")
                self.assertFalse(os.path.exists(self.at("fs/vda5/phone/notes.db")))

    def test_the_wipe_in_place_leaves_no_directory_under_the_destroyed_key(self):
        # Where the user data is encrypted (43-phone-partitions.md §11.6) a
        # directory's policy is its inode's: one only emptied would keep the
        # key the wipe destroyed, and the next boot's phone-datakeys would
        # hold back the units using it. Each directory held open stands for
        # its policy (an open inode's number is not reused): none is left at
        # its path. The Wi-Fi networks' and the pairings' directories are
        # gone (phone-datakeys or their units make them anew); the state
        # directory, the identity's parent, stays as the image makes it.
        self.write("fs/vda5/slots/antitheft.json", '{"locked": true}')
        self.write("fs/vda5/bluetooth/AA:BB:CC:DD:EE:FF/info", "paired")
        self.write("fs/vda5/phone/shell/settings.json", "{}")
        os.chmod(self.at("fs/vda5/phone"), 0o711)
        marked = {}
        for d in ("phone", "iwd", "bluetooth", "phone/shell"):
            marked[d] = os.open(self.at("fs/vda5/" + d), os.O_RDONLY | os.O_DIRECTORY)
            self.addCleanup(os.close, marked[d])
        rc, out, calls = self.sh('rescue keys ""', ["wipe", "wipe"])
        self.assertEqual(rc, 0, out)
        for d, fd in marked.items():
            p = self.at("fs/vda5/" + d)
            same = os.path.lexists(p) and os.path.samestat(os.fstat(fd), os.lstat(p))
            self.assertEqual(same, d == "phone", f"{d}: the same directory after the wipe: {same}")
        self.assertFalse(os.path.lexists(self.at("fs/vda5/iwd")))
        self.assertFalse(os.path.lexists(self.at("fs/vda5/bluetooth")))
        self.assertEqual(os.stat(self.at("fs/vda5/phone")).st_mode & 0o777, 0o711)
        self.assertEqual(self.read("fs/vda5/phone/keystore/device.key"), "the device's key")
        self.assertEqual(self.read("fs/vda5/phone/factory/cert.pem"), "the factory's certificate")
        self.assertFalse(os.path.lexists(self.at("fs/vda5/phone/shell")))
        self.assertEqual(self.read("fs/vda5/slots/antitheft.json"), '{"locked": true}')
        self.assertFalse(os.path.exists(self.at("fs/vda5/slots/wipe")), "the request stayed")

    def test_the_wipe_in_place_repairs_a_data_partition_that_does_not_mount(self):
        # Without a state partition the erase needs the data partition
        # mounted to empty it in place: one that does not mount until
        # e2fsck (a stand-in) repairs it is repaired first, never made
        # anew. Rescue mode has no copy of the language there (persist_lang
        # finds none); a stand-in gives it one, so the repair's screen is
        # seen to follow rescue mode's.
        self.write("fs/vda5/slots/antitheft.json", '{"locked": true}')
        os.rename(self.data, self.data + ".damaged")
        self.write("bin/e2fsck", '#!/bin/sh\necho "e2fsck $*" >> "$CALLS"\nmv "$FS/vda5.damaged" "$FS/vda5"\nexit 1\n', 0o755)
        self.env["TMPDIR"] = self.dir
        rc, out, calls = self.sh('persist_lang() { echo es; }\nrescue keys ""', ["wipe", "wipe"])
        self.assertEqual(rc, 0, out)
        self.assertEqual([c for c in calls if c.startswith("e2fsck ")], [f"e2fsck -f -y {self.at('dev')}/vda5"], out)
        self.assertFalse(any(c.startswith("mkfs.ext4") for c in calls), "made anew: the identity would be in memory only")
        self.assertNotIn("are lost", self.wipe_said())
        self.assertEqual(self.read("fs/vda5/slots/antitheft.json"), '{"locked": true}')
        self.assertEqual(self.read("fs/vda5/phone/keystore/device.key"), "the device's key")
        self.assertEqual(self.read("fs/vda5/phone/factory/cert.pem"), "the factory's certificate")
        self.assertFalse(os.path.exists(self.at("fs/vda5/phone/notes.db")))
        self.assertFalse(os.path.exists(self.at("fs/vda5/iwd/home.psk")))
        self.assertFalse(os.path.exists(self.at("fs/vda5/slots/wipe")), "the request stayed")
        screens = self.screens(calls)
        self.assertIn("-lang es message wiped", screens)
        self.assertEqual(screens[screens.index("-lang es busy wiping"):screens.index("-lang es message wiped") + 1],
                         ["-lang es busy wiping", "-lang es busy checking", "-lang es message wiped"])
        self.assertIn("reboot -f", calls)

    def test_the_wipe_in_place_fails_on_what_the_repair_leaves(self):
        # The identity is only on that partition: one that still does not
        # mount after a second repair is left as it is, and the erase says
        # it failed and that nothing tries it again: its request could
        # only have gone on that partition.
        os.rename(self.data, self.data + ".damaged")
        self.write("bin/e2fsck", '#!/bin/sh\necho "e2fsck $*" >> "$CALLS"\nexit 8\n', 0o755)
        self.env["TMPDIR"] = self.dir
        rc, out, calls = self.sh('rescue keys ""', ["wipe", "wipe"])
        self.assertEqual([c for c in calls if c.startswith("e2fsck ")], [f"e2fsck -f -y {self.at('dev')}/vda5"] * 2, out)
        self.assertIn(f"log: rescue mode: {self.at('dev')}/vda5 still does not mount after the repair: repairing it once more", out)
        self.assertFalse(any(c.startswith(("mkfs.ext4", "phone-rescue oemunlock")) for c in calls), calls)
        self.assertNotIn("reboot -f", calls)
        screens = self.screens(calls)
        self.assertFalse([s for s in screens if s.startswith("message wipe-failed")], screens)
        failed = [s for s in screens if s.startswith("message not-wiped")]
        self.assertEqual(len(failed), 1, screens)
        self.assertIn("no file system", failed[0])
        self.assertEqual(screens[screens.index("busy wiping"):screens.index(failed[0]) + 1],
                         ["busy wiping", "busy checking", "busy checking", failed[0]])
        self.assertIn("log: rescue mode: factory reset failed, nothing erased and nothing to do it again: ", out)
        self.assertNotIn("the next boot does it again", out)
        self.assertEqual(self.read("fs/vda5.damaged/phone/notes.db"), "the user's notes")
        self.assertFalse(os.path.exists(self.at("fs/vda5.damaged/slots/wipe")))
        self.assertEqual(out.count("log: data: not repaired (e2fsck's exit code 8)"), 2, out)

    def test_the_wipe_in_place_repairs_once_more(self):
        # What the first repair leaves the kernel still refuses; a second
        # pass sees what the refused mount marked and the partition mounts:
        # emptied in place, the identity kept.
        os.rename(self.data, self.data + ".damaged")
        self.write("bin/e2fsck", '#!/bin/sh\necho "e2fsck $*" >> "$CALLS"\n'
                   '[ -e "$FS/passed" ] && mv "$FS/vda5.damaged" "$FS/vda5"\n: > "$FS/passed"\nexit 1\n', 0o755)
        self.env["TMPDIR"] = self.dir
        rc, out, calls = self.sh('rescue keys ""', ["wipe", "wipe"])
        self.assertEqual(rc, 0, out)
        self.assertEqual([c for c in calls if c.startswith("e2fsck ")], [f"e2fsck -f -y {self.at('dev')}/vda5"] * 2, out)
        self.assertIn(f"log: rescue mode: {self.at('dev')}/vda5 still does not mount after the repair: repairing it once more", out)
        self.assertFalse(any(c.startswith("mkfs.ext4") for c in calls), "made anew: the identity would be in memory only")
        self.assertEqual(self.read("fs/vda5/phone/keystore/device.key"), "the device's key")
        self.assertEqual(self.read("fs/vda5/phone/factory/cert.pem"), "the factory's certificate")
        self.assertFalse(os.path.exists(self.at("fs/vda5/phone/notes.db")))
        self.assertFalse(os.path.exists(self.at("fs/vda5/slots/wipe")), "the request stayed")
        screens = self.screens(calls)
        self.assertEqual(screens[screens.index("busy wiping"):screens.index("message wiped") + 1],
                         ["busy wiping", "busy checking", "busy checking", "message wiped"])
        self.assertIn("log: rescue mode: factory reset done", out)
        self.assertIn("reboot -f", calls)

    def test_the_wipe_in_place_cut_short_is_done_again(self):
        # Once its request is down on the data partition's slots/, a wipe
        # in place that fails is done again by the next boot's
        # phone-wipe.service: that screen promises it (a stand-in rm fails
        # in lost+found).
        self.write("fs/vda5/lost+found/#16386/notes.db", "the user's notes, reconnected")
        self.write("bin/rm", f'#!/bin/sh\nfor a; do :; done\ncase $a in */lost+found/*) exit 1 ;; esac\nexec {self.at("host/rm")} "$@"\n', 0o755)
        rc, out, calls = self.sh('rescue keys ""', ["wipe", "wipe"])
        self.assertNotIn("reboot -f", calls)
        screens = self.screens(calls)
        self.assertFalse([s for s in screens if s.startswith("message not-wiped")], screens)
        self.assertEqual(len([s for s in screens if s.startswith("message wipe-failed")]), 1, screens)
        self.assertIn("log: rescue mode: factory reset failed, the next boot does it again: ", out)
        self.assertTrue(os.path.exists(self.at("fs/vda5/slots/wipe/request")))
        with open(os.path.join(FW, "yocto", "meta-phone", "recipes-phone", "phone-fw", "files", "phone-wipe.service")) as f:
            unit = f.read()
        self.assertIn("ConditionPathExists=/var/lib/slots/wipe/request\n", unit)
        self.assertIn("ExecStart=/usr/lib/phone/data-wipe empty /var/lib /var/lib/slots\n", unit)

    def test_the_wipe_in_place_empties_lost_found(self):
        # What an earlier repair moved into the data partition's lost+found
        # is the user's: the erase empties it, the directory kept.
        self.write("fs/vda5/lost+found/#16386/notes.db", "the user's notes, reconnected")
        self.write("fs/vda5/lost+found/#7", "a file without its name")
        rc, out, calls = self.sh('rescue keys ""', ["wipe", "wipe"])
        self.assertEqual(rc, 0, out)
        self.assertTrue(os.path.isdir(self.at("fs/vda5/lost+found")))
        self.assertEqual(os.listdir(self.at("fs/vda5/lost+found")), [])
        self.assertEqual(self.read("fs/vda5/phone/keystore/device.key"), "the device's key")
        self.assertIn("message wiped", self.screens(calls))
        self.assertIn("reboot -f", calls)

    def test_the_wipe_says_a_repair_lost_the_identity(self):
        # One that mounts once repaired, the device's key cleared with the
        # rest: the wipe says the keys are lost, keeps what is left of the
        # identity (the factory's certificate) and makes it anew as before.
        os.rename(self.data, self.data + ".damaged")
        self.write("bin/e2fsck", E2FSCK_CLEARS, 0o755)
        self.env["TMPDIR"] = self.dir
        rc, out, calls = self.sh(f'rescue keys {self.at("state")}', ["wipe", "wipe"])
        self.assertEqual(rc, 0, out)
        self.assertEqual(self.wipe_said().count(LOST), 1, out + self.wipe_said())
        self.assertIn("log: data: checked and repaired", out)
        self.assertIn(f"mkfs.ext4 -F -q -L data {self.at('dev')}/vda5", calls)
        self.assertEqual(self.read("fs/vda5/phone/factory/cert.pem"), "the factory's certificate")
        self.assertTrue(os.path.exists(self.at("fs/vda5/phone/keystore/data.salt")))
        self.assertFalse(os.path.exists(self.at("fs/vda5/phone/keystore/device.key")))
        self.assertFalse(os.path.exists(self.at("state/wipe")), "the request stayed")
        self.assertIn("message wiped", self.screens(calls))
        self.assertIn("reboot -f", calls)

    def test_the_wipe_in_place_says_a_repair_lost_the_identity(self):
        # The same without a state partition: said, and what is left
        # emptied in place, never made anew.
        os.rename(self.data, self.data + ".damaged")
        self.write("bin/e2fsck", E2FSCK_CLEARS, 0o755)
        self.env["TMPDIR"] = self.dir
        rc, out, calls = self.sh('rescue keys ""', ["wipe", "wipe"])
        self.assertEqual(rc, 0, out)
        self.assertEqual(self.wipe_said().count(LOST), 1, out + self.wipe_said())
        self.assertIn("log: data: checked and repaired", out)
        self.assertFalse(any(c.startswith("mkfs.ext4") for c in calls), "made anew: the identity would be in memory only")
        self.assertEqual(self.read("fs/vda5/phone/factory/cert.pem"), "the factory's certificate")
        self.assertTrue(os.path.exists(self.at("fs/vda5/phone/keystore/data.salt")))
        self.assertFalse(os.path.exists(self.at("fs/vda5/phone/keystore/device.key")))
        self.assertFalse(os.path.exists(self.at("fs/vda5/slots/wipe")), "the request stayed")
        self.assertIn("reboot -f", calls)

    def test_the_wipe_in_place_moves_the_persistent_area_back(self):
        # The repair found slots/'s name gone and reconnected it into
        # lost+found, which the erase empties: it goes back to slots/
        # first, the anti-theft record with it. Before, the request made a
        # new slots/ and the erase took the record with lost+found.
        self.write("fs/vda5/slots/antitheft.json", '{"locked": true}')
        self.write("fs/vda5/slots/boot", "slot=a\ngood=a\ntries=0\nbooted=a\n")
        self.write("fs/vda5/lost+found/#16386/notes.db", "the user's notes, reconnected")
        os.rename(self.data, self.data + ".damaged")
        self.write("bin/e2fsck", E2FSCK_MOVES_SLOTS, 0o755)
        self.env["TMPDIR"] = self.dir
        rc, out, calls = self.sh('rescue keys ""', ["wipe", "wipe"])
        screens = self.screens(calls)
        self.assertTrue(os.path.exists(self.at("fs/vda5/slots/antitheft.json")) or "message wiped" not in screens, screens)
        self.assertEqual(rc, 0, out)
        self.assertIn("message wiped", screens)
        self.assertEqual(self.read("fs/vda5/slots/antitheft.json"), '{"locked": true}')
        self.assertEqual(self.read("fs/vda5/slots/boot"), "slot=a\ngood=a\ntries=0\nbooted=a\n")
        self.assertIn("log: rescue mode: the persistent area the repair moved into lost+found (#12) is back as slots/", out)
        self.assertEqual(os.listdir(self.at("fs/vda5/lost+found")), [])
        self.assertFalse(os.path.exists(self.at("fs/vda5/slots/wipe")), "the request stayed")
        self.assertFalse(os.path.exists(self.at("fs/vda5/phone/notes.db")))
        self.assertEqual(self.read("fs/vda5/phone/keystore/device.key"), "the device's key")
        self.assertIn("reboot -f", calls)

    def refused(self, out, calls, why, slots=False):
        """The erase in place refused for want of its persistent area:
        said on its screen (why the line it ends with), nothing erased, no
        request, no slots/ made (slots: one there before is left), the
        partition unmounted."""
        screens = self.screens(calls)
        refused = [s for s in screens if s.startswith("message no-persist ")]
        self.assertEqual(len(refused), 1, screens)
        self.assertIn(why, refused[0])
        self.assertFalse([s for s in screens if s.startswith(("message wiped", "message wipe-failed", "message not-wiped"))], screens)
        self.assertIn("log: rescue mode: factory reset refused, nothing erased: ", out)
        if not slots:
            self.assertFalse(os.path.lexists(self.at("fs/vda5/slots")), "a persistent area made without its record")
        self.assertEqual(self.read("fs/vda5/phone/notes.db"), "the user's notes")
        self.assertEqual(self.read("fs/vda5/iwd/home.psk"), "the user's Wi-Fi")
        self.assertFalse(any(c.startswith(("phone-rescue oemunlock", "mkfs.ext4")) for c in calls), calls)
        mounts = [c.split()[0] for c in calls if c.startswith(("mount ", "umount "))]
        self.assertEqual(mounts[-1:], ["umount"], calls)
        self.assertNotIn("reboot -f", calls)

    def test_the_wipe_in_place_refuses_without_the_persistent_area(self):
        # The repair cleared slots/, and nothing in lost+found holds a boot
        # state: erasing would leave the phone without its anti-theft
        # record. Before, the request made a new slots/ and the erase went
        # on.
        self.write("fs/vda5/slots/antitheft.json", '{"locked": true}')
        self.write("fs/vda5/lost+found/#16386/notes.db", "the user's notes, reconnected")
        os.rename(self.data, self.data + ".damaged")
        self.write("bin/e2fsck", '#!/bin/sh\necho "e2fsck $*" >> "$CALLS"\nd=$FS/vda5.damaged\n'
                   'rm -r "$d/slots" && mv "$d" "$FS/vda5"\nexit 1\n', 0o755)
        self.env["TMPDIR"] = self.dir
        _, out, calls = self.sh('rescue keys ""', ["wipe", "wipe"])
        self.refused(out, calls, f"no slots/ on {self.at('dev')}/vda5 after its repair and none to move back from its lost+found")
        self.assertEqual(self.read("fs/vda5/lost+found/#16386/notes.db"), "the user's notes, reconnected")

    def test_the_wipe_in_place_refuses_two_persistent_areas_in_lost_found(self):
        # Two directories in lost+found hold a boot state (an earlier
        # repair's and this one's): which one holds the record is not
        # known, so neither is moved and nothing is erased.
        self.write("fs/vda5/slots/antitheft.json", '{"locked": true}')
        self.write("fs/vda5/slots/boot", "slot=a\ngood=a\ntries=0\nbooted=a\n")
        self.write("fs/vda5/lost+found/#300/boot.bak", "slot=b\ngood=b\ntries=0\nbooted=b\n")
        os.rename(self.data, self.data + ".damaged")
        self.write("bin/e2fsck", E2FSCK_MOVES_SLOTS, 0o755)
        self.env["TMPDIR"] = self.dir
        _, out, calls = self.sh('rescue keys ""', ["wipe", "wipe"])
        self.refused(out, calls, "after its repair and none to move back")
        self.assertEqual(self.read("fs/vda5/lost+found/#12/antitheft.json"), '{"locked": true}')
        self.assertTrue(os.path.exists(self.at("fs/vda5/lost+found/#300/boot.bak")))

    def test_the_wipe_in_place_never_makes_the_persistent_area(self):
        # A data partition that mounts without slots/: none is made for the
        # request, and nothing is erased.
        shutil.rmtree(self.at("fs/vda5/slots"))
        _, out, calls = self.sh('rescue keys ""', ["wipe", "wipe"])
        self.refused(out, calls, f"no slots/ on {self.at('dev')}/vda5 and none to move back from its lost+found")

    def lost_persistent_area(self, slots=True):
        """The data partition as slot-init leaves it where it found the
        persistent area lost after a repair (slot-abl's persist_point): its
        note slots.lost, two directories in lost+found holding a boot state
        (one with the record); slots: a slots/ a writer made since
        (phone-clock's offset, statefile making the directory)."""
        shutil.rmtree(self.at("fs/vda5/slots"))
        if slots:
            self.write("fs/vda5/slots/rtc-offset.json", '{"offset": 12}')
        self.write("fs/vda5/slots.lost", "why=several\nfound=#12 #13\nboot=b1\n")
        self.write("fs/vda5/lost+found/#12/antitheft.json", '{"locked": true}')
        self.write("fs/vda5/lost+found/#12/boot", "slot=a\ngood=a\ntries=0\nbooted=a\n")
        self.write("fs/vda5/lost+found/#13/boot", "slot=b\ngood=b\ntries=0\nbooted=b\n")

    def test_the_wipe_in_place_refuses_where_a_start_found_the_persistent_area_lost(self):
        # The Shell's mark that the phone is bound (or its copy, whole or
        # not) is on the data partition: the Shell keeps the phone locked,
        # and the erase must not empty lost+found with what is left of the
        # record, whatever slots/ a writer made since. Before 2026-12-16
        # the erase went on and took lost+found.
        self.lost_persistent_area()
        for name, mark in (("antitheft.json", '{"token":"tok-1"}'), ("antitheft.json.bak", "{")):
            with self.subTest(mark=name):
                self.write("fs/vda5/phone/shell/" + name, mark)
                _, out, calls = self.sh('rescue keys ""', ["wipe", "wipe"])
                self.refused(out, calls, f"{self.at('dev')}/vda5 lost its persistent area after a repair (slots.lost), "
                             "and the phone was bound to an account (phone/shell/antitheft.json)", slots=True)
                self.assertEqual(os.listdir(self.at("fs/vda5/slots")), ["rtc-offset.json"])
                self.assertEqual(self.read("fs/vda5/lost+found/#12/antitheft.json"), '{"locked": true}')
                self.assertEqual(self.read("fs/vda5/slots.lost"), "why=several\nfound=#12 #13\nboot=b1\n")
                self.assertEqual(self.read("fs/vda5/phone/shell/" + name), mark)
                os.remove(self.at("fs/vda5/phone/shell/" + name))

    def test_the_wipe_in_place_refuses_where_the_persistent_area_was_lost_and_the_data_is_encrypted(self):
        # Where the board encrypts its user data (crypt=, data_features)
        # the Shell's directory is encrypted and rescue mode, without its
        # key, cannot look for the mark by name: refused as before.
        self.lost_persistent_area()
        _, out, calls = self.sh('data_features=encrypt,stable_inodes\nrescue keys ""', ["wipe", "wipe"])
        self.refused(out, calls, f"{self.at('dev')}/vda5 lost its persistent area after a repair (slots.lost), "
                     "and whether the phone was bound to an account cannot be read here (its user data is encrypted)", slots=True)
        self.assertEqual(self.read("fs/vda5/lost+found/#12/antitheft.json"), '{"locked": true}')

    def test_the_wipe_in_place_erases_where_the_persistent_area_was_lost_and_no_binding_is_known(self):
        # Without the Shell's mark the phone was never bound (or its
        # binding was released): the Shell does not lock it, and the erase
        # goes on as on a phone without a record, into a slots/ made for
        # the request where a writer made none; lost+found is emptied, the
        # note stays. Before, refused: nothing but flashing the data
        # partition freed such a phone.
        for slots in (True, False):
            with self.subTest(slots=slots):
                self.write("fs/vda5/phone/notes.db", "the user's notes")
                self.lost_persistent_area(slots)
                rc, out, calls = self.sh('rescue keys ""', ["wipe", "wipe"])
                self.assertEqual(rc, 0, out)
                self.assertIn(f"log: rescue mode: {self.at('dev')}/vda5 lost its persistent area after a repair (slots.lost), "
                              "and no binding is known on it (no phone/shell/antitheft.json): erased as a phone without an anti-theft record", out)
                screens = self.screens(calls)
                self.assertEqual(screens[screens.index("busy wiping"):], ["busy wiping", "message wiped", "busy reboot"], screens)
                self.assertEqual(os.listdir(self.at("fs/vda5/slots")), ["rtc-offset.json"] if slots else [])
                self.assertEqual(os.listdir(self.at("fs/vda5/lost+found")), [])
                self.assertEqual(self.read("fs/vda5/slots.lost"), "why=several\nfound=#12 #13\nboot=b1\n")
                self.assertFalse(os.path.exists(self.at("fs/vda5/phone/notes.db")))
                self.assertEqual(self.read("fs/vda5/phone/keystore/device.key"), "the device's key")
                self.assertIn("reboot -f", calls)

    def oem_off(self, calls, before):
        """phone-rescue oemunlock off asked once, with the wipe's request
        down, before the call starting with before."""
        self.assertEqual(calls.count("phone-rescue oemunlock off"), 1, calls)
        at = calls.index("phone-rescue oemunlock off")
        self.assertEqual(calls[at + 1:at + 2], ["oemunlock: the request is down"], calls)
        then = [i for i, c in enumerate(calls) if c.startswith(before)]
        self.assertTrue(then and at < then[0], f"not before {before}: {calls}")

    def test_the_wipe_turns_oem_unlocking_off(self):
        rc, out, calls = self.sh(f'rescue keys {self.at("state")}', ["wipe", "wipe"])
        self.assertEqual(rc, 0, out)
        self.oem_off(calls, "mkfs.ext4 ")
        self.assertIn("log: rescue mode: OEM unlocking off: phone-oemunlock: not allowed", out)
        self.assertIn("reboot -f", calls)

    def test_the_wipe_in_place_turns_oem_unlocking_off(self):
        self.env["REQUEST"] = self.at("fs/vda5/slots/wipe/request")
        rc, out, calls = self.sh('rescue keys ""', ["wipe", "wipe"])
        self.assertEqual(rc, 0, out)
        self.oem_off(calls, "umount ")
        self.assertFalse(os.path.exists(self.at("fs/vda5/phone/notes.db")))
        self.assertIn("reboot -f", calls)

    def test_the_wipe_goes_on_when_oem_unlocking_stays(self):
        self.env.update(OEM_RC="1", OEM_SAID="phone-oemunlock: /dev/vda4 (frp): input/output error")
        rc, out, calls = self.sh(f'rescue keys {self.at("state")}', ["wipe", "wipe"])
        self.assertEqual(rc, 0, out)
        self.oem_off(calls, "mkfs.ext4 ")
        self.assertIn("log: rescue mode: OEM unlocking could not be turned off: phone-oemunlock: /dev/vda4 (frp): input/output error", out)
        self.assertFalse(os.path.exists(self.at("fs/vda5/phone/notes.db")))
        self.assertIn("message wiped", self.screens(calls))
        self.assertIn("reboot -f", calls)

    def test_the_wipe_without_frp(self):
        self.env.update(OEM_RC="3", OEM_SAID="phone-oemunlock: no frp partition")
        rc, out, calls = self.sh(f'rescue keys {self.at("state")}', ["wipe", "wipe"])
        self.assertEqual(rc, 0, out)
        self.assertNotIn("OEM unlocking", out)
        self.assertIn("message wiped", self.screens(calls))
        self.assertIn("reboot -f", calls)

    def test_a_failed_wipe_says_so(self):
        shutil.rmtree(self.data)
        os.remove(self.at("bin/mkfs.ext4"))
        rc, out, calls = self.sh(f'rescue keys {self.at("state")}', ["wipe", "wipe"])
        self.assertNotIn("reboot -f", calls)
        failed = [s for s in self.screens(calls) if s.startswith("message wipe-failed")]
        self.assertEqual(len(failed), 1, self.screens(calls))
        self.assertIn("no file system", failed[0])
        # The request stays: the next boot tries again.
        self.assertTrue(os.path.exists(self.at("state/wipe/request")))
        self.assertIn("log: rescue mode: factory reset failed, the next boot does it again: ", out)

    def test_a_wipe_without_its_data_partition_says_it_is_not_tried_again(self):
        # No data partition to erase: nothing is asked of the next boot,
        # and the screen does not promise it.
        os.remove(self.at("sys/class/block/vda5/uevent"))
        rc, out, calls = self.sh(f'rescue keys {self.at("state")}', ["wipe", "wipe"])
        self.assertEqual([s for s in self.screens(calls) if s.startswith("message ")], ["message not-wiped no partition data"])
        self.assertFalse(os.path.exists(self.at("state/wipe")))
        self.assertIn("log: rescue mode: factory reset failed, nothing erased and nothing to do it again: no partition data", out)

    def test_a_bundle_is_installed_from_usb(self):
        self.storage("sdb1", "usb", fat(), {"kario-7003.raucb": "bundle", "x;reboot.raucb": "bundle", "notes.txt": "x"})
        self.write("state/boot", "slot=b\ngood=b\ntries=0\nbooted=b\n")
        rc, out, calls = self.sh(f'rescue boots {self.at("state")}', ["install", "kario-7003.raucb", "install"])
        self.assertEqual(rc, 0, out)
        self.assertIn("bundles sdb1 kario-7003.raucb", self.screens(calls))
        rauc = [c for c in calls if c.startswith("rauc-rescue ")]
        self.assertEqual(rauc, [f"rauc-rescue install --override-boot-slot=b {self.at('run')}/rescue/usb/kario-7003.raucb"])
        self.assertTrue(all("-o ro,nosuid,nodev,noexec" in m for m in self.mounts(calls, "sdb1")))
        self.assertIn("message installed", self.screens(calls))
        self.assertEqual(os.readlink(self.at("dev/disk/by-partlabel/rootfs_a")), "../../vda2")
        self.assertEqual(os.readlink(self.at("dev/disk/by-partlabel/rootfs_b")), "../../vda3")
        self.assertEqual(os.readlink(self.at("slots")), self.at("state"), "RAUC's state is not the state partition")
        self.assertEqual(self.mounts(calls, "vda5"), [])

    def test_a_bundle_is_installed_over_the_slot_on_trial(self):
        """A new slot on trial that brought rescue mode is what its install
        replaces. RAUC around the write, with the system's backend
        (rauc-boot, which refuses to mark the good slot bad while a slot is
        on trial): the slot that is not --override-boot-slot is marked bad,
        then primary."""
        rauc_boot = os.path.join(FILES, "rauc-boot")
        self.write("bin/rauc-rescue", f'''#!/bin/sh
echo "rauc-rescue $*" >> "$CALLS"
to=a
[ "$2" = --override-boot-slot=a ] && to=b
export PATH="{os.environ["PATH"]}"
sh {rauc_boot} set-state $to bad || {{ echo "Failed marking slot rootfs non-bootable (bad)"; exit 1; }}
sh {rauc_boot} set-primary $to && echo "Installing done."
''', 0o755)
        self.env["PHONE_SLOT_CHOOSE"] = os.path.join(FILES, "slot-choose")
        self.storage("sdb1", "usb", fat(), {"kario-7003.raucb": "bundle"})
        self.write("state/boot", "slot=b\ngood=a\ntries=1\nbooted=b\n")
        rc, out, calls = self.sh(f'rescue boots {self.at("state")}', ["install", "kario-7003.raucb", "install"])
        self.assertEqual(rc, 0, out)
        self.assertIn(f"rauc-rescue install --override-boot-slot=a {self.at('run')}/rescue/usb/kario-7003.raucb", calls)
        self.assertIn("message installed", self.screens(calls))
        self.assertTrue(self.read("state/boot").startswith("slot=b\ngood=a\ntries=3\nbooted=b\n"), self.read("state/boot"))

    def test_the_install_asks_first(self):
        self.storage("sdb1", "usb", fat(), {"kario-7003.raucb": "bundle"})
        _, _, calls = self.sh(f'rescue keys {self.at("state")}', ["install", "kario-7003.raucb", "cancel"])
        self.assertFalse(any(c.startswith("rauc-rescue ") for c in calls))
        _, _, calls = self.sh(f'rescue keys {self.at("state")}', ["install", "back"])
        self.assertFalse(any(c.startswith("rauc-rescue ") for c in calls))

    def test_a_refused_bundle_says_why(self):
        self.storage("sdb1", "usb", fat(), {"other.raucb": "bundle"})
        self.env.update(RAUC_RC="1", RAUC_OUT="Failed to check bundle signature: signature verification failed")
        _, _, calls = self.sh(f'rescue keys {self.at("state")}', ["install", "other.raucb", "install"])
        self.assertIn("message install-failed Failed to check bundle signature: signature verification failed", self.screens(calls))

    def test_no_bundles_or_no_installer(self):
        self.storage("sdb1", "usb", fat(), {"notes.txt": "x"})
        _, _, calls = self.sh(f'rescue keys {self.at("state")}', ["install"])
        self.assertIn("message no-bundles sdb1", self.screens(calls))
        _, _, calls = self.sh('rescue keys ""', ["install"])
        self.assertIn("message no-installer", self.screens(calls))
        _, _, calls = self.sh(f'rescue keys {self.at("state")}', ["install"], rauc=False)
        self.assertIn("message no-installer", self.screens(calls))
        self.assertEqual(self.mounts(calls, "sdb1"), [])

    def test_without_the_state_partition_it_neither_erases_nor_installs(self):
        """slot-init's `rescue state "" <device>` (an A/B disk whose state
        partition does not mount) or `rescue keys "" <device>` (a board
        whose bootloader keeps the slot): there is no persistent area to
        keep the wipe's request and the identity, or RAUC's state, past
        the restart, so both say why instead, and the logs name the
        device."""
        self.storage("sdb1", "usb", fat(), {"kario-7003.raucb": "bundle"})
        self.write("fs/vda5/slots/antitheft.json", '{"locked": true}')
        dev = self.at("dev/vda1")
        for why in ("state", "keys"):
            rc, out, calls = self.sh(f'sleep() {{ :; }}\nrescue {why} "" {dev}',
                                     ["wipe", "wipe", "install", "kario-7003.raucb", "logs"])
            self.assertEqual(rc, 0, out)
            screens = self.screens(calls)
            self.assertEqual(screens[0], f"-idle 10m main {why} ", out)
            self.assertEqual([s for s in screens if s.startswith("message")], [f"message no-state {dev}"] * 3, screens)
            self.assertNotIn("wipe", screens)
            self.assertFalse([s for s in screens if s.startswith(("bundles", "install", "busy wiping"))], screens)
            self.assertFalse([c for c in calls if c.startswith(("mkfs.ext4", "rauc-rescue", "phone-rescue oemunlock", "mount "))], calls)
            self.assertEqual(self.read("fs/vda5/phone/notes.db"), "the user's notes")
            self.assertEqual(self.read("fs/vda5/slots/antitheft.json"), '{"locked": true}')
            self.assertFalse(os.path.exists(self.at("fs/vda5/slots/wipe")))
            self.assertFalse(os.path.islink(self.at("slots")), "the initramfs' own directory bound for /var/lib/slots")
            self.assertIn(f"log: rescue mode: the state partition {dev} does not mount: no factory reset or install here\n", out)
            self.assertIn(f"rescue mode: {why}\nthe state partition {dev} does not mount\n", self.read("run/rescue/logs.txt"))
            self.assertIn("poweroff -f", calls)
        # No installer at all: that is what the install says.
        _, _, calls = self.sh(f'rescue state "" {dev}', ["install"], rauc=False)
        self.assertEqual([s for s in self.screens(calls) if s.startswith("message")], ["message no-installer"])

    def test_slot_init_calls_it(self):
        with open(os.path.join(FILES, "slot-init")) as f:
            init = f.read()
        self.assertIn(". /usr/lib/phone/rescue\nrescue_keys_conf /etc/phone/partitions.conf\nrescue_keys_start\n", init)
        state = init[init.index('if ! state_mount "$state" "$state_part" /state; then\n'):]
        # The state partition does not mount: nothing can be chosen or
        # verified, so rescue mode with its device, before anything else.
        self.assertTrue(state.startswith('if ! state_mount "$state" "$state_part" /state; then\n'
                                         '\t\tlog "no system slot can be verified without the state partition"\n'
                                         '\t\trescue state "" "$state"\n\t\texec sh\n\tfi\n'), state[:300])
        self.assertLess(state.index('rescue state "" "$state"'), state.index("rescue keys /state"))
        # Before a slot is chosen (its tries stay), for the keys, the
        # bootloader's kario.rescue=1 or the count, in that order.
        self.assertLess(state.index("rescue keys /state"), state.index("slot=$(choose /state"))
        self.assertLess(state.index("rescue keys /state"),
                        state.index("elif rescue_asked /proc/cmdline; then\n\t\trescue asked /state\n"))
        self.assertLess(state.index("rescue asked /state"), state.index("rescue boots /state"))
        self.assertLess(state.index("rescue boots /state"), state.index("slot=$(choose /state"))
        # No slot that verifies: rescue mode, the shell only without it.
        self.assertIn('rescue verify /state\n\t\texec sh\n', state)
        abl = init[init.index('if [ "$slots" = abl ]'):]
        self.assertIn("if rescue_keys_held; then\n\t\twhy=keys\n\telif rescue_asked /proc/cmdline; then\n\t\twhy=asked\n", abl)
        self.assertLess(abl.index("why=asked"), abl.index('rescue "$why" /state'))
        # Where the state partition does not mount, rescue mode is told its
        # device (empty where the board has none).
        self.assertLess(abl.index("why=asked"), abl.index('rescue "$why" "" "$state"'))
        self.assertIn('rescue "$stay" "" "$state"', abl)
        self.assertLess(abl.index('rescue "$why" /state'), abl.index("if ! open_slot"))
        # The userdata layout has no rescue mode.
        self.assertLess(init.index("userdata_root"), init.index("rescue_keys_start"))
        with open(os.path.join(FILES, "phone-ota-good.service")) as f:
            self.assertIn("ExecStart=/bin/rm -f /var/lib/slots/rescue\n", f.read())


if __name__ == "__main__":
    unittest.main()
