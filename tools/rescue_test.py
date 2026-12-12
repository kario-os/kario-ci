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
state partition, emptied in place without one), keeps the identity and
the anti-theft record, turns "Allow OEM unlocking" off once its request
is down, and asks first; it installs a bundle from the
storage with RAUC told the good slot is the booted one; the data
partition is mounted for the wipe only. Where the bootloader keeps the
slot, its logs show both slots as phone-abslot reads them."""
import json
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
FILES = os.path.join(FW, "yocto", "meta-phone", "recipes-phone", "phone-ota", "files")
WIPE = os.path.join(FW, "yocto", "meta-phone", "recipes-phone", "phone-wipe", "files", "data-wipe")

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
    "reboot": '#!/bin/sh\necho "reboot $*" >> "$CALLS"\n',
    "poweroff": '#!/bin/sh\necho "poweroff $*" >> "$CALLS"\n',
}


# What the initramfs' BusyBox has that the scripts use; nothing else of the
# host is on the tests' PATH (its own mkfs.ext4 or rauc).
HOST = ("cat chmod cp date dd dirname grep head ln ls mkdir mv od printf readlink rm rmdir "
        "sed sleep sync tail touch tr").split()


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
        script = (f'log() {{ echo "log: $*"; }}\ndata_part=data\n'
                  f'. {FILES}/slot-abl\n. {FILES}/slot-choose\n. {self.at("rescue")}\n{call}\n')
        env = {
            "PATH": self.at("bin") + os.pathsep + self.at("host"),
            "CALLS": self.calls, "ANSWERS": self.answers, "FS": self.at("fs"),
            "PHONE_SYSFS": self.at("sys"), "PHONE_DEV": self.at("dev"), "PHONE_RUN": self.at("run"),
            "PHONE_SLOTS": self.at("slots"), "PHONE_DATA_WIPE": WIPE,
            "REQUEST": self.at("state/wipe/request"),
        }
        env.update(self.env)
        r = subprocess.run([shutil.which("sh"), "-c", script], capture_output=True, text=True, env=env, timeout=60)
        with open(self.calls) as f:
            calls = f.read().splitlines()
        self.write("calls", "")
        return r.returncode, r.stdout + r.stderr, calls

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

    def test_logs_are_saved_to_usb(self):
        self.storage("sdb1", "usb", fat(), {"photo.jpg": "the user's photo"})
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
        self.assertIn("bundle.version=7002", slots)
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

    def test_slot_init_calls_it(self):
        with open(os.path.join(FILES, "slot-init")) as f:
            init = f.read()
        self.assertIn(". /usr/lib/phone/rescue\nrescue_keys_conf /etc/phone/partitions.conf\nrescue_keys_start\n", init)
        state = init[init.index('mount -t ext4 "$state" /state\n\t# Rescue mode before'):]
        # Before a slot is chosen (its tries stay), for the keys, the
        # bootloader's kario.rescue=1 or the count, in that order.
        self.assertLess(state.index("rescue keys /state"), state.index("slot=$(choose /state"))
        self.assertLess(state.index("rescue keys /state"),
                        state.index("elif rescue_asked /proc/cmdline; then\n\t\trescue asked /state\n"))
        self.assertLess(state.index("rescue asked /state"), state.index("rescue boots /state"))
        self.assertLess(state.index("rescue boots /state"), state.index("slot=$(choose /state"))
        # No slot that verifies: rescue mode, the shell only without it.
        self.assertLess(state.index("rescue verify /state"), state.index("exec sh"))
        abl = init[init.index('if [ "$slots" = abl ]'):]
        self.assertIn("if rescue_keys_held; then\n\t\twhy=keys\n\telif rescue_asked /proc/cmdline; then\n\t\twhy=asked\n", abl)
        self.assertLess(abl.index("why=asked"), abl.index('rescue "$why" /state'))
        self.assertLess(abl.index("why=asked"), abl.index('rescue "$why" ""'))
        self.assertLess(abl.index('rescue "$why" /state'), abl.index("if ! open_slot"))
        # The userdata layout has no rescue mode.
        self.assertLess(init.index("userdata_root"), init.index("rescue_keys_start"))
        with open(os.path.join(FILES, "phone-ota-good.service")) as f:
            self.assertIn("ExecStart=/bin/rm -f /var/lib/slots/rescue\n", f.read())


if __name__ == "__main__":
    unittest.main()
