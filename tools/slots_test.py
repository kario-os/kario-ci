"""The A/B slot logic (R37): RAUC's backend (rauc-boot) and the boot-time
choice of phone-initramfs (slot-choose), run on one state directory the way
an update, boots and the health mark use it; and what phone-initramfs reads
where the bootloader keeps the slot (slot-abl, 43-phone-partitions.md).
RAUC's backend for ABL's slots, rauc-abl, is kario-bsp's (its
tests/rauc-abl-test.py); for U-Boot's in AOSP's bootloader_control
(phone-bootctl, rauc-bootctl) it is here, with a model of U-Boot's choice."""
import hashlib
import importlib.util
import os
import random
import shutil
import signal
import struct
import subprocess
import sys
import tempfile
import time
import unittest
import zlib

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import sku  # noqa: E402

FW = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
FILES = os.path.join(FW, "yocto", "meta-phone", "recipes-phone", "phone-ota", "files")

# How systems before the boot state's copy read it (slot-choose's state;
# rauc-abl and the Shell parse the same lines): what an older slot an A/B
# disk falls back to reads.
OLD_STATE = r"""state() {
	slot=$(sed -n 's/^slot=\([ab]\)$/\1/p' "$1" 2>/dev/null)
	good=$(sed -n 's/^good=\([ab]\)$/\1/p' "$1" 2>/dev/null)
	tries=$(sed -n 's/^tries=\([0-9]\{1,2\}\)$/\1/p' "$1" 2>/dev/null)
	booted=$(sed -n 's/^booted=\([ab]\)$/\1/p' "$1" 2>/dev/null)
	: "${slot:=a}" "${good:=a}" "${tries:=0}" "${booted:=$slot}"
}
"""


def whole(lines):
    """A boot state as slot-choose's state_save writes it."""
    return lines + "md5=" + hashlib.md5(lines.encode()).hexdigest() + "\n"


class Slots(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)
        # The dm-verity devices open (state_running): none, as in the initramfs.
        self.devs = os.path.join(self.dir, "mapper")
        os.makedirs(self.devs)
        self.env = {"PHONE_SLOTS": self.dir, "PHONE_SLOT_CHOOSE": os.path.join(FILES, "slot-choose"),
                    "PHONE_SLOT_DEVICES": self.devs, "PATH": os.environ["PATH"]}

    def rauc(self, *args):
        out = subprocess.run(["sh", os.path.join(FILES, "rauc-boot"), *args], env=self.env,
                             capture_output=True, text=True, check=True)
        return out.stdout.strip()

    def boot(self):
        """A boot: phone-initramfs picks the slot."""
        out = subprocess.run(["sh", "-c", f'. "{FILES}/slot-choose"; choose "$0"', self.dir],
                             capture_output=True, text=True, check=True, env=self.env)
        self.assertEqual(self.rauc("get-current"), out.stdout.strip())
        self.log = out.stderr
        return out.stdout.strip()

    def write(self, name, text):
        with open(os.path.join(self.dir, name), "w") as f:
            f.write(text)

    def read(self, name):
        with open(os.path.join(self.dir, name)) as f:
            return f.read()

    def install(self, slot):
        """What RAUC does around writing a slot."""
        self.rauc("set-state", slot, "bad")
        self.rauc("set-primary", slot)

    def test_update_then_healthy(self):
        self.assertEqual(self.boot(), "a")
        self.install("b")
        self.assertEqual(self.rauc("get-primary"), "b")
        self.assertEqual(self.rauc("get-state", "b"), "bad")
        self.assertEqual(self.boot(), "b")
        self.rauc("set-state", self.rauc("get-current"), "good")  # rauc status mark-good
        self.assertEqual(self.rauc("get-state", "b"), "good")
        for _ in range(5):
            self.assertEqual(self.boot(), "b")

    def test_update_that_never_comes_up_rolls_back(self):
        self.boot()
        self.install("b")
        self.assertEqual([self.boot() for _ in range(3)], ["b", "b", "b"])  # never marked good
        self.assertEqual(self.boot(), "a")
        self.assertEqual(self.rauc("get-primary"), "a")
        self.assertEqual(self.boot(), "a")

    def test_the_good_slot_marked_bad_is_left(self):
        self.boot()
        self.install("b")
        self.boot()
        self.rauc("set-state", "b", "bad")
        self.assertEqual(self.rauc("get-primary"), "a")
        self.assertEqual(self.boot(), "a")

    def try_rauc(self, *args):
        return subprocess.run(["sh", os.path.join(FILES, "rauc-boot"), *args], env=self.env, capture_output=True, text=True)

    def test_the_slot_to_go_back_to_is_not_written_on_trial(self):
        """Running a new slot not yet marked good, an install (rauc install
        from the command line; the Shell refuses one itself) would write the
        good slot, the one to go back to. RAUC marks it bad before writing
        anything: that fails and nothing changes, so a trial that fails
        still has it. Once the new slot is marked good, the install goes."""
        self.write("rootfs_a.good", f"root_hash={'a' * 64}\n")
        self.boot()
        self.install("b")
        self.assertEqual(self.boot(), "b")
        before = self.read("boot")
        out = self.try_rauc("set-state", "a", "bad")
        self.assertEqual(out.returncode, 1, out.stderr)
        self.assertIn("slot b is on trial and slot a is the one to go back to: not marked bad", out.stderr)
        self.assertEqual((self.read("boot"), self.read("boot.bak")), (before, before))
        self.assertEqual(self.read("rootfs_a.good"), f"root_hash={'a' * 64}\n")
        self.assertEqual([self.boot() for _ in range(3)], ["b", "b", "a"])
        # Marked good: no longer on trial, the next install writes a.
        self.install("b")
        self.assertEqual(self.boot(), "b")
        self.rauc("set-state", "b", "good")
        self.install("a")
        self.assertEqual(self.read("boot"), whole("slot=a\ngood=b\ntries=3\nbooted=b\n"))

    def test_install_on_trial_lets_one_install_through(self):
        """install-on-trial, made by hand, lets the next install write the
        slot to go back to on trial, once; a slot marked good removes one
        left behind (an install that failed its checks before RAUC marked
        a slot)."""
        self.boot()
        self.install("b")
        self.boot()
        self.write("install-on-trial", "")
        self.install("a")
        self.assertFalse(os.path.exists(os.path.join(self.dir, "install-on-trial")))
        self.assertEqual(self.read("boot"), whole("slot=a\ngood=a\ntries=0\nbooted=b\n"))
        self.assertEqual(self.try_rauc("set-state", "a", "bad").returncode, 1)
        self.write("install-on-trial", "")
        self.rauc("set-state", "b", "good")
        self.assertFalse(os.path.exists(os.path.join(self.dir, "install-on-trial")))

    def test_a_slot_that_fails_verification_is_refused_at_once(self):
        self.boot()
        self.install("b")
        self.assertEqual(self.boot(), "b")
        out = subprocess.run(["sh", "-c", f'. "{FILES}/slot-choose"; refuse "$0"', self.dir],
                             capture_output=True, text=True, check=True)
        self.assertEqual(out.stdout.strip(), "a")
        self.assertIn("slot b failed verification", out.stderr)
        self.assertEqual(self.rauc("get-current"), "a")
        self.assertEqual(self.rauc("get-primary"), "a")
        self.assertEqual(self.boot(), "a")

    def test_a_broken_state_file_boots_slot_a(self):
        with open(os.path.join(self.dir, "boot"), "w") as f:
            f.write("slot=x\ngood=../etc\ntries=lots\n")
        self.assertEqual(self.boot(), "a")
        self.assertIn("no slot is known to have booted", self.log)

    def test_each_change_is_written_whole_with_its_copy(self):
        self.boot()
        self.install("b")
        self.assertEqual(self.read("boot"), whole("slot=b\ngood=a\ntries=3\nbooted=a\n"))
        self.assertEqual(self.read("boot.bak"), self.read("boot"))
        self.boot()
        self.assertEqual(self.read("boot"), whole("slot=b\ngood=a\ntries=2\nbooted=b\n"))
        self.assertEqual(self.read("boot.bak"), self.read("boot"))
        # A slot that is not a or b is never written.
        with self.assertRaises(subprocess.CalledProcessError):
            self.rauc("set-primary", "c")
        self.assertEqual(self.read("boot"), whole("slot=b\ngood=a\ntries=2\nbooted=b\n"))

    def test_an_empty_state_reads_its_copy(self):
        """Running b, a written and made primary, then the storage left boot
        empty: the copy still says a, on trial. Before the copy an empty
        boot read as slot a, good a (as it happens, a here), and the slot
        running as a."""
        self.write("boot", "")
        self.write("boot.bak", whole("slot=a\ngood=b\ntries=3\nbooted=b\n"))
        self.assertEqual((self.rauc("get-primary"), self.rauc("get-current"), self.rauc("get-state", "b")), ("a", "b", "good"))
        self.assertEqual(self.boot(), "a")
        self.assertIn("boot is damaged: read its copy", self.log)
        self.assertEqual(self.read("boot"), whole("slot=a\ngood=b\ntries=2\nbooted=a\n"))
        # The copy damaged (cut short), boot whole: boot.
        self.write("boot.bak", "slot=a\ngo")
        self.assertEqual(self.rauc("get-primary"), "a")
        # A changed value is damage too, whatever the copy says.
        self.write("boot", self.read("boot").replace("good=b", "good=a"))
        self.write("boot.bak", whole("slot=b\ngood=b\ntries=0\nbooted=b\n"))
        self.assertEqual(self.boot(), "b")

    def test_both_damaged_boot_the_slot_that_booted(self):
        """Running b, a half written: both copies damaged boot b, not the
        defaults' a (which has no descriptor and would leave no slot)."""
        garbled = "slot=\x00\x00\ngood=?\ntries=2\nbooted=b\nmd5=0123\n"
        self.write("boot", garbled)
        self.write("boot.bak", garbled[:20])
        self.assertEqual(self.boot(), "b")
        self.assertIn("boot and its copy are damaged: slot b, the slot that booted last", self.log)
        self.assertEqual(self.read("boot"), whole("slot=b\ngood=b\ntries=0\nbooted=b\n"))
        self.assertEqual(self.read("boot.bak"), self.read("boot"))
        # No booted= line left: the only slot with a descriptor.
        self.write("boot", "")
        self.write("boot.bak", "\x00" * 64)
        self.write("rootfs_b.verity", "b's descriptor")
        self.assertEqual(self.boot(), "b")
        self.assertIn("slot b, the only slot with a descriptor", self.log)
        # RAUC's backend in the running system: the slot whose dm-verity
        # device is open, before any booted= line.
        self.write("boot", "booted=a\n")
        self.write("boot.bak", "")
        os.remove(os.path.join(self.dir, "rootfs_b.verity"))
        open(os.path.join(self.devs, "root_b"), "w").close()
        self.assertEqual((self.rauc("get-current"), self.rauc("get-primary"), self.rauc("get-state", "a")), ("b", "b", "bad"))

    def test_an_older_systems_state_is_read_and_rewritten(self):
        """A state an older system wrote (no md5= line, no copy) reads as it
        did, and the next change writes it whole with its copy."""
        self.write("boot", "slot=b\ngood=a\ntries=3\nbooted=a\n")
        self.assertEqual((self.rauc("get-primary"), self.rauc("get-current")), ("b", "a"))
        self.assertEqual(self.boot(), "b")
        self.assertEqual(self.log, "")
        self.assertEqual(self.read("boot"), whole("slot=b\ngood=a\ntries=2\nbooted=b\n"))
        self.assertEqual(self.read("boot.bak"), self.read("boot"))
        # An older system's change after the copy was written (an A/B disk
        # gone back to it): boot, as it wrote it, not the stale copy.
        self.write("boot", "slot=a\ngood=a\ntries=0\nbooted=b\n")
        self.assertEqual(self.boot(), "a")
        # Older files without tries or booted (qemu-super.sh writes one).
        self.write("boot", "slot=b\ngood=b\n")
        self.assertEqual((self.rauc("get-primary"), self.rauc("get-current")), ("b", "b"))

    def test_a_copy_older_than_boot_is_read_and_told(self):
        """An older system wrote boot alone after the copy (an A/B disk gone
        back to it), then boot was damaged: the copy, what this system last
        wrote, is read all the same and the log says it is older. Written
        at the same time, as state_save writes both, it is not."""
        boot, copy = os.path.join(self.dir, "boot"), os.path.join(self.dir, "boot.bak")
        self.write("boot.bak", whole("slot=a\ngood=a\ntries=0\nbooted=a\n"))
        self.write("boot", "slot=b\ngo")
        now = int(time.time())
        os.utime(copy, (now - 60, now - 60))
        os.utime(boot, (now, now))
        self.assertEqual(self.boot(), "a")
        self.assertIn(f"{boot} is damaged: read its copy, which is older (an older system wrote {boot} alone since)\n", self.log)
        self.assertEqual(self.read("boot"), whole("slot=a\ngood=a\ntries=0\nbooted=a\n"))
        self.assertEqual(self.read("boot.bak"), self.read("boot"))
        self.write("boot", "")
        st = os.stat(copy)
        os.utime(boot, ns=(st.st_atime_ns, st.st_mtime_ns))
        self.assertEqual(self.boot(), "a")
        self.assertIn(f"{boot} is damaged: read its copy\n", self.log)

    def test_an_older_reader_reads_the_new_state(self):
        """Each state written now reads the same to an older system's reader
        (an A/B disk falling back to an older slot): its four lines come
        first and as they were."""
        def old():
            out = subprocess.run(["sh", "-c", OLD_STATE + 'state "$0/boot"; echo "$slot $good $tries $booted"', self.dir],
                                 capture_output=True, text=True, check=True)
            return out.stdout.split()

        def new():
            out = subprocess.run(["sh", "-c", f'. "{FILES}/slot-choose"; state "$0/boot"; echo "$slot $good $tries $booted"',
                                  self.dir], capture_output=True, text=True, check=True, env=self.env)
            return out.stdout.split()

        self.boot()
        for step in (lambda: self.install("b"), self.boot, lambda: self.rauc("set-state", "b", "good"), self.boot,
                     lambda: self.install("a"), self.boot, self.boot, self.boot, self.boot):
            step()
            self.assertIn("\nmd5=", self.read("boot"))
            self.assertEqual(old(), new())
        self.assertEqual(new(), ["b", "b", "0", "b"])


class Fallback(unittest.TestCase):
    """phone-initramfs on an A/B disk when the slot it chose fails
    verification: slot-init's own choice, with open_state_slot a stand-in
    that refuses the slots in BAD. A new slot on trial is refused for the
    good one; the good one falls back to the other, once, and only to a
    slot marked good as it is now (the root hash it had then, which RAUC's
    backend and the factory's state partition record), and the boot state
    says so; otherwise rescue mode."""

    BOOT_ID = "0b6f1c2e-5d3a-4f7e-9a1b-2c3d4e5f6a7b"

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)
        self.state = os.path.join(self.dir, "state")
        os.makedirs(self.state)
        self.kmsg = os.path.join(self.dir, "kmsg")
        self.tried = os.path.join(self.dir, "tried")
        self.opened = os.path.join(self.dir, "opened")
        with open(os.path.join(self.dir, "boot_id"), "w") as f:
            f.write(self.BOOT_ID + "\n")
        self.env = {"PATH": os.environ["PATH"], "PHONE_BOOT_ID": os.path.join(self.dir, "boot_id"),
                    "PHONE_SLOTS": self.state, "PHONE_SLOT_CHOOSE": os.path.join(FILES, "slot-choose"),
                    "PHONE_SLOT_DEVICES": os.path.join(self.dir, "mapper")}
        for s in "ab":
            self.descriptor(s, s * 64)

    def write(self, name, text):
        with open(os.path.join(self.state, name), "w") as f:
            f.write(text)

    def read(self, name):
        with open(os.path.join(self.state, name)) as f:
            return f.read()

    def exists(self, name):
        return os.path.exists(os.path.join(self.state, name))

    def descriptor(self, slot, root):
        self.write(f"rootfs_{slot}.verity", f"data_blocks=150\nhash_offset=614400\nsalt=00\nroot_hash={root}\n")

    def factory(self):
        """Both slots as the factory wrote them, marked good."""
        for s in "ab":
            self.write(f"rootfs_{s}.good", f"root_hash={s * 64}\n")

    def start(self, bad=""):
        """A start: the slots tried in turn, the one started ("rescue" for
        rescue mode), and the kernel log."""
        with open(os.path.join(FILES, "slot-init")) as f:
            init = f.read()
        funcs = init[init.index("# open_slot <slot>"):init.index(". /usr/lib/phone/slot-abl")]
        at = init.index('slot=$(choose /state 2> /dev/kmsg)')
        block = init[at:init.index('data=$(part "$data_part")', at)]
        script = (funcs + f'. "{FILES}/slot-choose"\n'
                  'log() { echo "phone-initramfs: $*" >> /dev/kmsg; }\n'
                  'open_state_slot() { echo "$1" >> "$TRIED"; case " $BAD " in *" $1 "*) return 1 ;; esac; echo "$1" > "$OPENED"; }\n'
                  'rescue() { echo rescue > "$OPENED"; exit 0; }\n' + block)
        script = script.replace("2> /dev/kmsg", "2>> /dev/kmsg").replace("/dev/kmsg", self.kmsg).replace("/state", self.state)
        for f in (self.tried, self.opened, self.kmsg):
            if os.path.exists(f):
                os.remove(f)
        subprocess.run(["sh", "-c", script], env={**self.env, "BAD": bad, "TRIED": self.tried, "OPENED": self.opened},
                       check=True, capture_output=True, text=True)
        out = []
        for f in (self.tried, self.opened, self.kmsg):
            with open(f) if os.path.exists(f) else open(os.devnull) as fh:
                out.append(fh.read())
        return out[0].split(), out[1].strip(), out[2]

    def test_the_good_slot_falls_back_to_the_other(self):
        self.factory()
        self.write("boot", whole("slot=a\ngood=a\ntries=0\nbooted=a\n"))
        tried, started, log = self.start(bad="a")
        self.assertEqual((tried, started), (["a", "b"], "b"))
        self.assertIn("slot a, the good one, failed verification: trying slot b, marked good before", log)
        self.assertEqual(self.read("boot"), whole("slot=b\ngood=b\ntries=0\nbooted=b\n"))
        self.assertEqual(self.read("boot.bak"), self.read("boot"))
        self.assertEqual(self.read("fallback"), f"from=a\nto=b\nboot={self.BOOT_ID}\n")
        self.assertEqual((self.exists("rootfs_a.good"), self.exists("rootfs_b.good")), (False, True))
        # b from now on; b failing later goes to rescue mode, never back to a.
        self.assertEqual(self.start()[:2], (["b"], "b"))
        self.assertEqual(self.start(bad="a b")[:2], (["b"], "rescue"))

    def test_both_copies_damaged_and_the_slot_chosen_does_not_verify(self):
        """Both copies of the boot state damaged, nothing says which slot
        booted (both have descriptors): a, which fails; b, marked good,
        starts and is the good slot from then on."""
        self.factory()
        self.write("boot", "\0" * 64)
        self.write("boot.bak", "\0" * 64)
        tried, started, log = self.start(bad="a")
        self.assertEqual((tried, started), (["a", "b"], "b"))
        self.assertIn("boot and its copy are damaged: slot a, no slot is known to have booted", log)
        self.assertEqual(self.read("boot"), whole("slot=b\ngood=b\ntries=0\nbooted=b\n"))
        self.assertEqual(self.read("fallback"), f"from=a\nto=b\nboot={self.BOOT_ID}\n")

    def test_never_to_a_slot_not_marked_good_as_it_is(self):
        self.write("boot", whole("slot=a\ngood=a\ntries=0\nbooted=a\n"))
        # Never marked good (an update installed and rolled back).
        self.write("rootfs_a.good", f"root_hash={'a' * 64}\n")
        tried, started, log = self.start(bad="a")
        self.assertEqual((tried, started), (["a"], "rescue"))
        self.assertIn("slot b was never marked good as it is: not tried", log)
        # Marked good, then written anew (by a system that left the mark).
        self.write("rootfs_b.good", f"root_hash={'b' * 64}\n")
        self.descriptor("b", "c" * 64)
        self.assertEqual(self.start(bad="a")[:2], (["a"], "rescue"))
        # Marked good as it is, but it fails too: each tried once, nothing
        # written for a fallback.
        self.descriptor("b", "b" * 64)
        self.assertEqual(self.start(bad="a b")[:2], (["a", "b"], "rescue"))
        self.assertEqual(self.read("boot"), whole("slot=a\ngood=a\ntries=0\nbooted=a\n"))
        self.assertEqual((self.exists("fallback"), self.exists("rootfs_a.good")), (False, True))

    def test_a_new_slot_on_trial_is_refused_for_the_good_one(self):
        self.factory()
        os.remove(os.path.join(self.state, "rootfs_b.good"))
        self.write("boot", whole("slot=b\ngood=a\ntries=3\nbooted=a\n"))
        self.assertEqual(self.start(bad="b")[:2], (["b", "a"], "a"))
        self.assertEqual(self.read("boot"), whole("slot=a\ngood=a\ntries=0\nbooted=a\n"))
        self.assertFalse(self.exists("fallback"))
        # The good one failing as well: rescue mode, no third try.
        self.write("boot", whole("slot=b\ngood=a\ntries=3\nbooted=a\n"))
        self.assertEqual(self.start(bad="a b")[:2], (["b", "a"], "rescue"))

    def rauc(self, *args):
        return subprocess.run(["sh", os.path.join(FILES, "rauc-boot"), *args], env=self.env, capture_output=True, text=True)

    def test_rauc_records_the_slot_marked_good(self):
        self.write("boot", whole("slot=b\ngood=a\ntries=2\nbooted=b\n"))
        self.assertEqual(self.rauc("set-state", "b", "good").returncode, 0)
        self.assertEqual(self.read("rootfs_b.good"), f"root_hash={'b' * 64}\n")
        # Marked good again at each start: written only when it changed.
        ino = os.stat(os.path.join(self.state, "rootfs_b.good")).st_ino
        self.rauc("set-state", "b", "good")
        self.assertEqual(os.stat(os.path.join(self.state, "rootfs_b.good")).st_ino, ino)
        # Marked bad before RAUC writes it: the record goes.
        self.assertEqual(self.rauc("set-state", "b", "bad").returncode, 0)
        self.assertFalse(self.exists("rootfs_b.good"))
        # No descriptor to record: the slot is marked good all the same.
        os.remove(os.path.join(self.state, "rootfs_a.verity"))
        r = self.rauc("set-state", "a", "good")
        self.assertEqual(r.returncode, 0)
        self.assertIn("cannot record slot a as marked good", r.stderr)
        self.assertEqual(self.rauc("get-state", "a").stdout, "good\n")


# Byte 6 of a GPT entry's attributes, as ABL keeps the A/B slot in it.
SS = 4096
PRIORITY, ACTIVE, RETRIES, SUCCESSFUL, UNBOOTABLE = 0x03, 0x04, 0x38, 0x40, 0x80


def abslot_source():
    """kario-bsp's phone-abslot, from the layers KARIO_BSP_LAYERS names
    (make sku-check gives them)."""
    for layer in filter(None, os.environ.get(sku.BSP_LAYERS, "").split(os.pathsep)):
        src = os.path.join(layer, "recipes-bsp", "phone-qcom", "files", "abslot.c")
        if os.path.exists(src):
            return src
    return None


def gpt_disk(path, parts):
    """A GPT disk of SS-byte sectors (the 6T's UFS) with the named entries,
    each with its byte 6, in the primary GPT and the backup."""
    n, size = 128, 128
    elbas = n * size // SS
    total = 2 + elbas + len(parts) + elbas + 1
    back = total - 1 - elbas
    ents = bytearray(n * size)
    for i, (name, a6) in enumerate(parts):
        e = i * size
        ents[e:e + 32] = bytes([0xaf]) * 16 + bytes([i + 1]) * 16
        struct.pack_into("<QQQ", ents, e + 32, 2 + elbas + i, 2 + elbas + i, a6 << 48)
        nm = name.encode("utf-16-le")
        ents[e + 56:e + 56 + len(nm)] = nm
    img = bytearray(total * SS)
    for lba, alt, at in ((1, total - 1, 2), (total - 1, 1, back)):
        h = bytearray(92)
        struct.pack_into("<8sIIIIQQQQ", h, 0, b"EFI PART", 0x00010000, 92, 0, 0, lba, alt, 2 + elbas, back - 1)
        struct.pack_into("<QIII", h, 72, at, n, size, zlib.crc32(ents))
        struct.pack_into("<I", h, 16, zlib.crc32(h))
        img[lba * SS:lba * SS + 92] = h
        img[at * SS:at * SS + len(ents)] = ents
    with open(path, "wb") as f:
        f.write(img)


def gpt_attrs(path, change=None):
    """Byte 6 of each named entry in the primary GPT and the backup, each
    checked against its CRCs; with change ({name: byte}), those written
    first and the CRCs made again, as the bootloader writes them."""
    with open(path, "rb") as f:
        data = bytearray(f.read())
    out = []
    for lba in (1, struct.unpack_from("<Q", data, SS + 32)[0]):
        h = lba * SS
        at, n, size, ecrc = struct.unpack_from("<QIII", data, h + 72)
        names = {data[at * SS + i * size + 56:at * SS + i * size + 128].decode("utf-16-le").rstrip("\0"): at * SS + i * size + 54
                 for i in range(n)}
        names.pop("", None)
        if change:
            for name, v in change.items():
                data[names[name]] = v
            struct.pack_into("<I", data, h + 88, zlib.crc32(data[at * SS:at * SS + n * size]))
            struct.pack_into("<I", data, h + 16, 0)
            struct.pack_into("<I", data, h + 16, zlib.crc32(data[h:h + 92]))
        hdr = bytearray(data[h:h + 92])
        crc = struct.unpack_from("<I", hdr, 16)[0]
        struct.pack_into("<I", hdr, 16, 0)
        assert zlib.crc32(hdr) == crc, f"header CRC at LBA {lba}"
        assert zlib.crc32(data[at * SS:at * SS + n * size]) == struct.unpack_from("<I", data, h + 88)[0], f"entries CRC at LBA {lba}"
        out.append({name: data[off] for name, off in names.items()})
    if change:
        with open(path, "wb") as f:
            f.write(data)
    return out


def newc(files):
    """A cpio archive in the newc format, as phone-abboot.bbclass packs the
    descriptor."""
    out = bytearray()
    for i, (name, data) in enumerate(files + [("TRAILER!!!", b"")], 1):
        nm = name.encode() + b"\0"
        out += b"070701" + b"".join(b"%08X" % v for v in (i, 0o100644 if data else 0, 0, 0, 1, 0, len(data), 0, 0, 0, 0, len(nm), 0))
        out += nm + bytes(-(110 + len(nm)) % 4)
        out += data + bytes(-len(data) % 4)
    return bytes(out)


def descriptor(root):
    return f"data_blocks=150\nhash_offset=614400\nsalt=00\nroot_hash={root}\n".encode()


def boot_image(desc=None):
    """A boot partition's contents: an Android boot image's header page and
    kernel, then (an A/B boot image, phone-abboot.bbclass) the descriptor's
    uncompressed cpio before the compressed initramfs."""
    rng = random.Random(len(desc or b""))
    out = b"ANDROID!" + bytes(SS - 8) + rng.randbytes(256 * 1024)
    if desc:
        out += newc([("etc/phone/rootfs.verity", desc), ("etc/phone/rootfs.verity.sig", rng.randbytes(1200))])
    return out + b"\x1f\x8b\x08\x00" + rng.randbytes(256 * 1024)


@unittest.skipUnless(shutil.which(os.environ.get("CC", "cc")), "no C compiler")
class AblGivesUp(unittest.TestCase):
    """phone-initramfs where ABL keeps the slot, when the slot started fails
    verification: slot-init's own code before its reboot, with open_slot a
    stand-in that fails, kario-bsp's phone-abslot on a GPT disk image, and
    ABL as read from Qualcomm's source (kario-bsp's tests/rauc-abl-test.py
    models it so too; 39-oneplus-6t.md §15.4 is the phone's word). ABL
    counts no tries of a slot marked successful, so slot-init gives that
    one up for the other, when the other is marked successful and when
    the slot's boot partition carries this very boot image, and starts
    rescue mode where the other is not; a slot on trial is left to ABL's
    tries; the other's start then records the fallback for the Shell."""

    ROOT = "5e" * 32
    BOOT_IDS = ("0b6f1c2e-5d3a-4f7e-9a1b-2c3d4e5f6a7b", "3c1d2e4f-6a7b-4c8d-9e0f-1a2b3c4d5e6f", "7f6e5d4c-3b2a-4190-8f7e-6d5c4b3a2910")
    TOOL = "phone-abslot"

    @classmethod
    def setUpClass(cls):
        src = abslot_source()
        if not src:
            raise unittest.SkipTest(f"no kario-bsp ({sku.BSP_LAYERS}: make sku-check gives it)")
        cls.tmp = tempfile.mkdtemp()
        cls.tool = os.path.join(cls.tmp, "phone-abslot")
        subprocess.run([os.environ.get("CC", "cc"), "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror", "-o", cls.tool, src], check=True)

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.tmp)

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)
        self.sys, self.dev, self.bin, self.etc, self.keep = (os.path.join(self.dir, d) for d in ("sys", "dev", "bin", "etc", "keep"))
        for d in (self.dev, self.bin, self.etc, self.keep):
            os.makedirs(d)
        self.ops, self.kmsg = os.path.join(self.dir, "ops"), os.path.join(self.dir, "kmsg")
        self.disk, self.cmdline = os.path.join(self.dir, "disk.img"), os.path.join(self.dir, "cmdline")
        with open(self.cmdline, "w") as f:
            f.write("root=/dev/dm-0 phone.layout=ab root=PARTUUID=92049492-a5ea-df35-d8ed-7572de28983a\n")
        with open(os.path.join(self.etc, "rootfs.verity"), "wb") as f:
            f.write(descriptor(self.ROOT))
        with open(os.path.join(self.etc, "rootfs.verity.sig"), "wb") as f:
            f.write(random.Random(1).randbytes(1200))
        with open(os.path.join(self.etc, "partitions.conf"), "w") as f:
            f.write(sku.partitions_conf(sku.load("boards", "oneplus-fajita")))
        # Rescue mode's screen chooses power-off at once.
        for name, body in {"sleep": "", "sync": "", "reboot": f'echo "reboot $*" >> {self.ops}\n',
                           "poweroff": f'echo "poweroff $*" >> {self.ops}\n', "sh": f'echo "a shell" >> {self.ops}\n',
                           "phone-rescue": f'echo "phone-rescue $*" >> {self.ops}\ncase " $* " in *" main "*) echo poweroff ;; esac\n',
                           "phone-abslot": f'echo "phone-abslot $*" >> {self.ops}\n'
                                           f'exec {self.tool} --disk {self.disk} --sector-size {SS} --cmdline {self.cmdline} "$@"\n'}.items():
            with open(os.path.join(self.bin, name), "w") as f:
                f.write("#!/bin/sh\n" + body)
            os.chmod(os.path.join(self.bin, name), 0o755)
        for devname, partname in (("sde11", "boot_a"), ("sde12", "boot_b"), ("sda3", "system_a"), ("sda4", "system_b"),
                                  ("sda17", "userdata")):
            self.part(devname, partname)
        for s in "ab":
            self.write_boot(s, boot_image(descriptor(self.ROOT)))

    def part(self, devname, partname):
        d = os.path.join(self.sys, "class", "block", devname)
        os.makedirs(d)
        with open(os.path.join(d, "uevent"), "w") as f:
            f.write(f"MAJOR=8\nMINOR=1\nDEVNAME={devname}\nDEVTYPE=partition\nPARTN=1\nPARTNAME={partname}\n")
        open(os.path.join(self.dev, devname), "wb").close()

    def write_boot(self, slot, data):
        with open(os.path.join(self.dev, {"a": "sde11", "b": "sde12"}[slot]), "wb") as f:
            f.write(data)

    def gpt(self, a, b):
        gpt_disk(self.disk, [("boot_a", a), ("boot_b", b), ("system_a", 0), ("system_b", 0), ("userdata", 0)])

    def image(self):
        with open(self.disk, "rb") as f:
            return f.read()

    def slots(self):
        prim, back = gpt_attrs(self.disk)
        self.assertEqual(prim, back)
        self.assertEqual((prim["system_a"], prim["system_b"], prim["userdata"]), (0, 0, 0))
        return prim["boot_a"], prim["boot_b"]

    def abl(self):
        """ABL starting the phone: the active slot starts, and spends a try
        when it is not marked successful; one marked unbootable, or with no
        try left and not successful, is marked unbootable and the other made
        active, if that one can start; with neither, fastboot (None)."""
        a = dict(zip("ab", self.slots()))
        slot = "a" if a["a"] & ACTIVE else "b"
        other = "b" if slot == "a" else "a"

        def can(v):
            return not v & UNBOOTABLE and v & (SUCCESSFUL | RETRIES)
        if not can(a[slot]):
            if not can(a[other]):
                return None
            gpt_attrs(self.disk, {"boot_" + slot: (a[slot] | UNBOOTABLE) & ~(ACTIVE | RETRIES),
                                  "boot_" + other: a[other] | ACTIVE | PRIORITY})
            slot = other
        v = gpt_attrs(self.disk)[0]["boot_" + slot]
        if not v & SUCCESSFUL:
            gpt_attrs(self.disk, {"boot_" + slot: v - 0x08})
        return slot

    def start(self, hold=False):
        """slot-init on a slot that fails verification: what it ran (ops)
        and its log; it ends in the reboot, or in rescue mode (its library,
        the screen a stand-in). hold: a debug_hold standing in for
        phone.debug=hold's, which never returns."""
        with open(os.path.join(FILES, "slot-init")) as f:
            init = f.read()
        funcs = init[init.index("# debug_hold <why>"):init.index(". /usr/lib/phone/slot-abl")]
        at = init.index('\tif ! open_slot "$slot" "$(part "${root_part}_$slot")" /etc/phone/rootfs.verity; then\n')
        block = init[at:init.index("\n\tfi\n", at) + 4]
        script = (funcs + f'. "{FILES}/slot-abl"\n. "{FILES}/slot-avb"\n. "{FILES}/rescue"\n'
                  'log() { echo "phone-initramfs: $*" > /dev/kmsg; }\n'
                  'parts_conf /etc/phone/partitions.conf\navb_conf /etc/phone/partitions.conf\n'
                  'open_slot() { echo "open_slot $1 $2" >> "$OPS"; return 1; }\n'
                  + ('debug_hold() { echo "debug_hold $1" >> "$OPS"; exit 0; }\n' if hold else '')
                  + 'slot=$($slotctl booted)\n' + block)
        script = (script.replace("/etc/phone/", self.etc + "/").replace("/proc/cmdline", self.cmdline)
                  .replace("> /dev/kmsg", ">> /dev/kmsg").replace("/dev/kmsg", self.kmsg))
        for f in (self.ops, self.kmsg):
            if os.path.exists(f):
                os.remove(f)
        r = subprocess.run(["/bin/sh", "-c", script], capture_output=True, text=True, stdin=subprocess.DEVNULL,
                           env={"PATH": self.bin + os.pathsep + os.environ["PATH"], "PHONE_SYSFS": self.sys,
                                "PHONE_DEV": self.dev, "PHONE_RUN": os.path.join(self.dir, "run"), "OPS": self.ops})
        with open(self.ops) as f:
            ops = f.read().splitlines()
        with open(self.kmsg) if os.path.exists(self.kmsg) else open(os.devnull) as f:
            log = f.read()
        if hold:
            self.assertTrue(ops[-1].startswith("debug_hold "), r.stderr + log)
        else:
            self.assertIn(ops[-2:], (["reboot -f", "a shell"], ["phone-rescue ui busy poweroff", "poweroff -f"]), r.stderr + log)
        return [o for o in ops if o.split()[:2] != [self.TOOL, "get-state"] and o != f"{self.TOOL} booted"], log

    def mark_good(self, slot):
        """phone-ota-good's mark through rauc-abl."""
        subprocess.run([self.tool, "--disk", self.disk, "--sector-size", str(SS), "mark-good", slot], check=True, capture_output=True)

    def test_the_good_slot_failing_is_given_up_for_the_other(self):
        for bad, other in (("a", "b"), ("b", "a")):
            # The good slot: active, priority 3, one of its tries spent before
            # the health check marked it successful; the other, the system
            # before, priority 2 and still successful, as set_active left it.
            self.gpt(**{bad: ACTIVE | PRIORITY | 6 << 3 | SUCCESSFUL, other: 2 | 7 << 3 | SUCCESSFUL})
            self.assertEqual(self.abl(), bad)
            ops, log = self.start()
            self.assertEqual(self.abl(), other, log)
            self.assertIn(f"slot {bad}, marked successful, failed verification: marked unbootable, slot {other} made active "
                          "for the bootloader to start", log)
            self.assertEqual(ops, [f"open_slot {bad} {self.dev}/sda{3 if bad == 'a' else 4}", f"phone-abslot set-active {other}",
                                   f"phone-abslot mark-unbootable {bad}", "reboot -f", "a shell"])
            # The slot given up: unbootable, no longer successful; the other
            # on trial, one of its 7 tries spent, until its health check.
            want = {bad: UNBOOTABLE | 6 << 3 | 2, other: ACTIVE | PRIORITY | 6 << 3}
            self.assertEqual(self.slots(), (want["a"], want["b"]))
            self.mark_good(other)
            self.assertEqual([self.abl() for _ in range(3)], [other] * 3)

    def test_started_from_ram_over_another_system_writes_nothing(self):
        """fastboot boot of an A/B boot image while the slot holds another
        system (OxygenOS, the userdata layout, another build): its boot
        partition does not carry this image's descriptor."""
        for boot in (boot_image(), boot_image(descriptor("a7" * 32))):
            self.gpt(a=ACTIVE | PRIORITY | 6 << 3 | SUCCESSFUL, b=2 | 7 << 3 | SUCCESSFUL)
            self.write_boot("a", boot)
            before = self.image()
            ops, log = self.start()
            self.assertEqual(ops[1:], ["reboot -f", "a shell"])
            self.assertIn("slot a, marked successful: boot_a is not this boot image (started with fastboot boot?), "
                          "the slots left as they are", log)
            self.assertEqual(self.image(), before)

    def test_nowhere_to_turn(self):
        """The other slot is not marked successful: unbootable (an install cut
        short), on trial with tries left (both slots set active by hand), or
        with none left. ABL would start the slot at every boot: rescue mode
        instead of the reboot, at each of them, the slots left as they are."""
        for b in (UNBOOTABLE | 7 << 3 | 2, 7 << 3 | 2, 2):
            self.gpt(a=ACTIVE | PRIORITY | 6 << 3 | SUCCESSFUL, b=b)
            before = self.image()
            for _ in range(3):
                self.assertEqual(self.abl(), "a")
                ops, log = self.start()
                self.assertEqual(ops[1:], ["phone-rescue ui -idle 10m main nowhere ", "phone-rescue ui busy poweroff", "poweroff -f"],
                                 log)
                self.assertIn("slot a, marked successful, failed verification; slot b is not marked successful: nowhere to turn", log)
                self.assertIn("rescue mode: nowhere", log)
                self.assertEqual(self.image(), before)

    def refuse(self, cmd):
        """phone-abslot refusing cmd, writing nothing (a GPT it cannot write
        or read back)."""
        with open(os.path.join(self.bin, "phone-abslot"), "w") as f:
            f.write(f'#!/bin/sh\necho "phone-abslot $*" >> {self.ops}\n'
                    f'[ "$1" = {cmd} ] && {{ echo "phone-abslot: cannot write the GPT" >&2; exit 1; }}\n'
                    f'exec {self.tool} --disk {self.disk} --sector-size {SS} --cmdline {self.cmdline} "$@"\n')

    def test_set_active_refused(self):
        """The other slot is marked successful but cannot be made active:
        nothing was written, and ABL would start the slot at every boot, so
        rescue mode comes instead of the reboot, at each of them, with a
        reason of its own (nowhere's sentence would not be true)."""
        self.refuse("set-active")
        for bad, other in (("a", "b"), ("b", "a")):
            self.gpt(**{bad: ACTIVE | PRIORITY | 6 << 3 | SUCCESSFUL, other: 2 | 7 << 3 | SUCCESSFUL})
            for _ in range(3):
                self.assertEqual(self.abl(), bad)
                before = self.image()
                ops, log = self.start()
                self.assertEqual(ops[1:], [f"phone-abslot set-active {other}", "phone-rescue ui -idle 10m main stuck ",
                                           "phone-rescue ui busy poweroff", "poweroff -f"], log)
                self.assertIn(f"slot {bad}, marked successful, failed verification: cannot make slot {other} active, "
                              "the slots left as they are", log)
                self.assertIn("rescue mode: stuck", log)
                self.assertEqual(self.image(), before)
            ops, log = self.start(hold=True)
            self.assertEqual(ops[1:], [f"phone-abslot set-active {other}",
                                       f"debug_hold slot {bad} does not start (system_{bad}: {self.dev}/sda{3 if bad == 'a' else 4})"], log)

    def test_mark_unbootable_refused(self):
        """The other slot made active, the slot given up not marked: the other
        is active with its tries, so the reboot is right and ABL starts it;
        the slot given up stays marked successful."""
        self.refuse("mark-unbootable")
        for bad, other in (("a", "b"), ("b", "a")):
            self.gpt(**{bad: ACTIVE | PRIORITY | 6 << 3 | SUCCESSFUL, other: 2 | 7 << 3 | SUCCESSFUL})
            self.assertEqual(self.abl(), bad)
            ops, log = self.start()
            self.assertEqual(ops[1:], [f"phone-abslot set-active {other}", f"phone-abslot mark-unbootable {bad}", "reboot -f",
                                       "a shell"], log)
            self.assertIn(f"slot {bad}, marked successful, failed verification: slot {other} made active for the bootloader "
                          f"to start; cannot mark slot {bad} unbootable", log)
            self.assertEqual(self.abl(), other, log)
            self.assertEqual(self.slots()[0 if bad == "a" else 1] & SUCCESSFUL, SUCCESSFUL)
            self.mark_good(other)
            self.assertEqual([self.abl() for _ in range(3)], [other] * 3)

    def test_debug_hold_before_rescue_mode(self):
        """phone.debug=hold: the start stays held up with its shells, as for
        any start that fails, before rescue mode could come."""
        self.gpt(a=ACTIVE | PRIORITY | 6 << 3 | SUCCESSFUL, b=2)
        ops, log = self.start(hold=True)
        self.assertEqual(ops[1:], [f"debug_hold slot a does not start (system_a: {self.dev}/sda3)"], log)

    def test_no_root_partition_writes_nothing(self):
        """The kernel did not find system_a (a UFS slow to come up): not the
        slot's fault, so it is started again."""
        shutil.rmtree(os.path.join(self.sys, "class", "block", "sda3"))
        self.gpt(a=ACTIVE | PRIORITY | 6 << 3 | SUCCESSFUL, b=2 | 7 << 3 | SUCCESSFUL)
        before = self.image()
        ops, log = self.start()
        self.assertEqual(ops, ["open_slot a ", "reboot -f", "a shell"])
        self.assertIn("slot a, marked successful: no partition system_a, the slots left as they are", log)
        self.assertEqual(self.image(), before)
        self.assertEqual(self.abl(), "a")

    def test_a_slot_on_trial_is_left_to_the_bootloader(self):
        """An update that does not verify: ABL spends its 7 tries, then
        turns to the good slot, as before. So too where neither is marked
        successful (both set active by hand): no rescue mode, ABL counts."""
        for a in (2 | 6 << 3 | SUCCESSFUL, 2 | 7 << 3):
            self.gpt(a=a, b=ACTIVE | PRIORITY | 7 << 3)
            boots = []
            while len(boots) < 10 and (not boots or boots[-1] == "b"):
                boots.append(self.abl())
                if boots[-1] == "b":
                    self.assertEqual(self.start()[0], ["open_slot b " + self.dev + "/sda4", "reboot -f", "a shell"])
            self.assertEqual(boots, ["b"] * 7 + ["a"])
            self.assertEqual(self.slots()[1] & UNBOOTABLE, UNBOOTABLE)

    def started(self, boot_id):
        """slot-init on the slot ABL started, which verifies: its own code
        once the persistent area is mounted (here self.keep, the data
        partition's /var/lib/slots on the 6T), in the boot boot_id; its
        log."""
        with open(os.path.join(FILES, "slot-init")) as f:
            init = f.read()
        funcs = init[init.index("# debug_hold <why>"):init.index(". /usr/lib/phone/slot-abl")]
        at = init.index('\t\tmount -t ext4 "$state" /root/var/lib/slots || log "cannot mount the state partition"\n\tfi\n')
        at = init.index("\n", init.index("\tfi\n", at)) + 1
        block = init[at:init.index("\tdata_told /root/var/lib/slots\n", at)]
        script = (funcs + f'. "{FILES}/slot-abl"\n. "{FILES}/slot-choose"\n'
                  'log() { echo "phone-initramfs: $*" > /dev/kmsg; }\n'
                  'parts_conf /etc/phone/partitions.conf\n'
                  'slot=$($slotctl booted)\n' + block)
        script = (script.replace("/root/var/lib/slots", self.keep).replace("/etc/phone/", self.etc + "/")
                  .replace("> /dev/kmsg", ">> /dev/kmsg").replace("/dev/kmsg", self.kmsg))
        with open(os.path.join(self.dir, "boot_id"), "w") as f:
            f.write(boot_id + "\n")
        if os.path.exists(self.kmsg):
            os.remove(self.kmsg)
        subprocess.run(["/bin/sh", "-c", script], check=True, capture_output=True, text=True, stdin=subprocess.DEVNULL,
                       env={"PATH": self.bin + os.pathsep + os.environ["PATH"], "PHONE_SYSFS": self.sys,
                            "PHONE_DEV": self.dev, "OPS": self.ops, "PHONE_BOOT_ID": os.path.join(self.dir, "boot_id")})
        with open(self.kmsg) if os.path.exists(self.kmsg) else open(os.devnull) as f:
            return f.read()

    def rauc_abl(self, *args):
        """kario-bsp's RAUC backend on the disk image and self.keep."""
        subprocess.run(["sh", os.path.join(os.path.dirname(abslot_source()), "rauc-abl"), *args], check=True, capture_output=True,
                       env={"PATH": os.environ["PATH"], "PHONE_SLOTS": self.keep, "PHONE_SLOT_CHOOSE": os.path.join(FILES, "slot-choose"),
                            "PHONE_SLOT_DEVICES": os.path.join(self.dir, "mapper"),
                            "PHONE_ABSLOT": f"{self.tool} --disk {self.disk} --sector-size {SS} --cmdline {self.cmdline}"})

    def fresh_keep(self):
        shutil.rmtree(self.keep)
        os.makedirs(self.keep)

    def kept(self, name):
        path = os.path.join(self.keep, name)
        if not os.path.exists(path):
            return None
        with open(path) as f:
            return f.read()

    def write_kept(self, name, text):
        with open(os.path.join(self.keep, name), "w") as f:
            f.write(text)

    def given_up_from(self, bad, other):
        """bad, the good slot, started last; it fails verification and is
        given up; ABL starts other."""
        self.gpt(**{bad: ACTIVE | PRIORITY | 6 << 3 | SUCCESSFUL, other: 2 | 7 << 3 | SUCCESSFUL})
        self.assertEqual(self.abl(), bad)
        self.started(self.BOOT_IDS[0])
        self.assertEqual(self.abl(), bad)
        self.start()
        self.assertEqual(self.abl(), other)

    def test_the_slot_given_up_is_told_at_the_others_start(self):
        """The fallback is recorded as on an A/B disk (Fallback), for the
        Shell to tell in that boot (TestFallbackTold), and only then."""
        for bad, other in (("a", "b"), ("b", "a")):
            self.fresh_keep()
            self.given_up_from(bad, other)
            log = self.started(self.BOOT_IDS[1])
            self.assertIn(f"slot {bad}, the good one, was given up when it failed verification: slot {other} started instead", log)
            self.assertEqual(self.kept("fallback"), f"from={bad}\nto={other}\nboot={self.BOOT_IDS[1]}\n")
            self.assertEqual(self.kept("boot"), whole(f"slot={other}\ngood={other}\ntries=0\nbooted={other}\n"))
            # Its health check marks it good; later starts record nothing.
            self.rauc_abl("set-state", other, "good")
            self.assertEqual(self.abl(), other)
            self.assertNotIn("given up", self.started(self.BOOT_IDS[2]))
            self.assertEqual(self.kept("fallback"), f"from={bad}\nto={other}\nboot={self.BOOT_IDS[1]}\n")

    def test_the_boot_state_read_as_slot_choose_reads_it(self):
        """The boot state as the last start wrote it, else its copy; with
        neither whole, nothing is known of the start before: no record."""
        self.given_up_from("a", "b")
        self.write_kept("boot", "\0" * 64)
        self.started(self.BOOT_IDS[1])
        self.assertEqual(self.kept("fallback"), f"from=a\nto=b\nboot={self.BOOT_IDS[1]}\n")
        self.fresh_keep()
        self.given_up_from("a", "b")
        self.write_kept("boot", "\0" * 64)
        self.write_kept("boot.bak", "\0" * 64)
        self.assertNotIn("given up", self.started(self.BOOT_IDS[1]))
        self.assertIsNone(self.kept("fallback"))
        self.assertEqual(self.kept("boot"), whole("slot=b\ngood=b\ntries=0\nbooted=b\n"))

    def test_other_turns_record_nothing(self):
        """An update's slot starting, ABL turning back from it once its
        tries are spent (the Shell tells that as the update rolled back),
        and fastboot set_active by hand, which leaves the slot before
        marked successful."""
        self.gpt(a=ACTIVE | PRIORITY | 6 << 3 | SUCCESSFUL, b=2 | 7 << 3 | SUCCESSFUL)
        self.assertEqual(self.abl(), "a")
        self.started(self.BOOT_IDS[0])
        self.rauc_abl("set-state", "b", "bad")
        self.rauc_abl("set-primary", "b")
        boots = []
        while len(boots) < 10 and (not boots or boots[-1] == "b"):
            boots.append(self.abl())
            self.assertNotIn("given up", self.started(self.BOOT_IDS[len(boots) % 3]))
        self.assertEqual(boots, ["b"] * 7 + ["a"])
        subprocess.run([self.tool, "--disk", self.disk, "--sector-size", str(SS), "set-active", "b"], check=True, capture_output=True)
        self.assertEqual(self.abl(), "b")
        self.assertNotIn("given up", self.started(self.BOOT_IDS[1]))
        self.assertIsNone(self.kept("fallback"))

    def test_both_set_active_by_hand(self):
        """Neither slot marked successful: phone-abslot names the slot on
        trial good, so ABL turning from it once its tries are spent is
        recorded too."""
        self.gpt(a=ACTIVE | PRIORITY | 6 << 3 | SUCCESSFUL, b=2 | 7 << 3 | SUCCESSFUL)
        for s in "ba":
            subprocess.run([self.tool, "--disk", self.disk, "--sector-size", str(SS), "set-active", s], check=True, capture_output=True)
        boots = []
        while len(boots) < 10 and (not boots or boots[-1] == "a"):
            boots.append(self.abl())
            boot = self.BOOT_IDS[len(boots) % 3]
            log = self.started(boot)
        self.assertEqual(boots, ["a"] * 7 + ["b"])
        self.assertIn("slot a, the good one, was given up when it failed verification: slot b started instead", log)
        self.assertEqual(self.kept("fallback"), f"from=a\nto=b\nboot={boot}\n")


class SlotAbl(unittest.TestCase):
    """What phone-initramfs reads where the bootloader keeps the slot
    (slot-abl): the board's partitions.conf, and whether a data partition
    holds a file system, which it makes only on a blank one."""

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)

    def sh(self, script, *args, path=None):
        env = {"PATH": (path + os.pathsep if path else "") + os.environ["PATH"]}
        return subprocess.run(["sh", "-c", f'. "{FILES}/slot-abl"; log() {{ echo "log: $*"; }}; {script}', "sh", *args],
                              capture_output=True, text=True, env=env)

    def conf(self, text):
        path = os.path.join(self.dir, "partitions.conf")
        with open(path, "w") as f:
            f.write(text)
        return path

    def parts(self, path):
        return self.sh('parts_conf "$1"; echo "$slots|$root_part|$data_part|$state_part"', path).stdout

    def test_parts_conf(self):
        board = sku.load("boards", "oneplus-fajita")
        self.assertEqual(self.parts(self.conf(sku.partitions_conf(board))), "abl|system|userdata|\n")
        self.assertEqual(self.parts(self.conf(sku.partitions_conf(sku.load("boards", "qemuarm64")))), "state|rootfs|data|state\n")
        # No file (a board without [partitions]): the emulator's disk.
        self.assertEqual(self.parts(os.path.join(self.dir, "none")), "state|rootfs|data|state\n")
        self.assertEqual(self.parts(self.conf("")), "state|rootfs|data|\n")
        # Parsed, never run.
        bad = self.conf("slots=abl; reboot\nroot=$(reboot)\ndata=../etc\nstate=a b\n")
        self.assertEqual(self.parts(bad), "state|rootfs|data|\n")

    def image(self, name, at=0, data=b""):
        path = os.path.join(self.dir, name)
        with open(path, "wb") as f:
            f.write(b"\0" * 8192)
            f.seek(at)
            f.write(data)
        return path

    def test_fs_kind(self):
        for name, at, data, kind in (("ext4", 1080, b"\x53\xef", "ext4"), ("f2fs", 1024, b"\x10\x20\xf5\xf2", "f2fs"),
                                     ("blank", 0, b"", "none"), ("other", 1080, b"\x53\xee", "none")):
            r = self.sh('fs_kind "$1"', self.image(name, at, data))
            self.assertEqual(r.stdout, kind + "\n", name)

    def test_data_ready(self):
        bindir = os.path.join(self.dir, "bin")
        os.makedirs(bindir)
        made = os.path.join(self.dir, "made")
        with open(os.path.join(bindir, "mkfs.ext4"), "w") as f:
            f.write(f'#!/bin/sh\necho "$*" >> {made}\n')
        os.chmod(os.path.join(bindir, "mkfs.ext4"), 0o755)
        blank = self.image("blank")
        r = self.sh('data_ready "$1" userdata', blank, path=bindir)
        self.assertEqual(r.returncode, 0)
        self.assertIn("log: userdata: no file system on", r.stdout)
        with open(made) as f:
            self.assertEqual(f.read(), f"-F -q -L userdata {blank}\n")
        os.remove(made)
        r = self.sh('data_ready "$1" userdata', self.image("ext4", 1080, b"\x53\xef"), path=bindir)
        self.assertEqual((r.returncode, os.path.exists(made)), (0, False))
        r = self.sh('data_ready "$1" userdata', self.image("f2fs", 1024, b"\x10\x20\xf5\xf2"), path=bindir)
        self.assertEqual((r.returncode, os.path.exists(made)), (1, False))
        self.assertIn("another file system", r.stdout)


class UserdataLayout(unittest.TestCase):
    """phone-initramfs in the userdata layout (slot-abl): the root file
    system is the board's data partition, found by its name in sysfs and
    mounted read-write, whatever root= the bootloader put on the command
    line (the OnePlus 6T booted nothing with its own root= appended,
    39-oneplus-6t.md §1)."""

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)
        self.sys = os.path.join(self.dir, "sys")
        self.dev = os.path.join(self.dir, "dev")
        self.bin = os.path.join(self.dir, "bin")
        self.log = os.path.join(self.dir, "mounts")
        for d in (os.path.join(self.sys, "class", "block"), self.dev, self.bin):
            os.makedirs(d)
        # mount copies <device>.tree, the file system's contents; sleep
        # passes no time.
        self.stub("mount", f'echo "mount $*" >> {self.log}\neval "dev=\\${{$(($#-1))}} dir=\\${{$#}}"\n'
                           '[ -d "$dev.tree" ] || exit 32\ncp -R "$dev.tree/." "$dir/"\n')
        self.stub("umount", f'echo "umount $*" >> {self.log}\n')
        self.stub("sleep", "")

    def stub(self, name, body):
        path = os.path.join(self.bin, name)
        with open(path, "w") as f:
            f.write("#!/bin/sh\n" + body)
        os.chmod(path, 0o755)

    def disk(self, devname, partname=None, fs=None, init=False):
        """A block device the kernel names devname, a GPT partition named
        partname, with an ext4 or f2fs superblock and /sbin/init."""
        d = os.path.join(self.sys, "class", "block", devname)
        os.makedirs(d)
        with open(os.path.join(d, "uevent"), "w") as f:
            f.write(f"MAJOR=8\nMINOR=1\nDEVNAME={devname}\nDEVTYPE={'partition' if partname else 'disk'}\n"
                    + (f"PARTN=1\nPARTNAME={partname}\n" if partname else ""))
        img = bytearray(8192)
        if fs == "ext4":
            # Unmounted cleanly: valid, no errors, no journal to recover.
            img[1080:1083] = b"\x53\xef\x01"
        elif fs == "f2fs":
            img[1024:1028] = b"\x10\x20\xf5\xf2"
        with open(os.path.join(self.dev, devname), "wb") as f:
            f.write(img)
        os.makedirs(os.path.join(self.dev, devname + ".tree", "etc"))
        if init:
            os.makedirs(os.path.join(self.dev, devname + ".tree", "sbin"))
            os.symlink("/lib/systemd/systemd", os.path.join(self.dev, devname + ".tree", "sbin", "init"))

    def sh(self, script, *args):
        env = {"PATH": self.bin + os.pathsep + os.environ["PATH"], "PHONE_SYSFS": self.sys, "PHONE_DEV": self.dev}
        return subprocess.run(["sh", "-c", f'. "{FILES}/slot-abl"; log() {{ echo "log: $*"; }}; data_part=userdata; {script}',
                               "sh", *args], capture_output=True, text=True, env=env)

    def mounts(self):
        if not os.path.exists(self.log):
            return []
        with open(self.log) as f:
            return f.read().splitlines()

    def test_boot_layout(self):
        path = os.path.join(self.dir, "layout")
        for text, want in (("layout=userdata\n", "userdata"), ("layout=ab\n", ""), ("layout=userdata; reboot\n", ""), ("", "")):
            with open(path, "w") as f:
                f.write(text)
            self.assertEqual(self.sh('boot_layout "$1"', path).stdout, want + ("\n" if want else ""), text)
        self.assertEqual(self.sh('boot_layout "$1"', os.path.join(self.dir, "none")).stdout, "")

    def test_part_by_name(self):
        self.disk("sda")
        self.disk("sda16", "userdata2")
        self.disk("sda17", "userdata", "ext4")
        self.disk("sde11", "boot_a")
        self.assertEqual(self.sh("part userdata").stdout, os.path.join(self.dev, "sda17") + "\n")
        self.assertEqual(self.sh("part boot_a").stdout, os.path.join(self.dev, "sde11") + "\n")
        self.assertEqual(self.sh("part system_a").stdout, "")
        self.assertEqual(self.sh('part ""').stdout, "")

    def test_wait_part(self):
        self.disk("sda17", "userdata", "ext4")
        r = self.sh('wait_part userdata 30 && echo "found after $waited"')
        self.assertEqual(r.stdout, "found after 0\n")
        # The partition shows up while it waits (the UFS's units come up
        # one after the other).
        self.stub("sleep", f'n=$(cat {self.dir}/slept 2>/dev/null || echo 0); echo $((n + 1)) > {self.dir}/slept\n'
                           f'[ "$n" != 2 ] || {{ mkdir -p {self.sys}/class/block/sdf1; printf "DEVNAME=sdf1\\nPARTNAME=late\\n" > {self.sys}/class/block/sdf1/uevent; }}\n')
        r = self.sh('wait_part late 30 && echo "found after $waited"')
        self.assertEqual(r.stdout, "found after 3\n")
        r = self.sh('wait_part never 5 || echo "gave up after $waited"')
        self.assertEqual(r.stdout, "gave up after 5\n")

    def test_userdata_root(self):
        root = os.path.join(self.dir, "root")
        os.makedirs(root)
        # A root file system on system_a too, as a bootloader's root= names it.
        self.disk("sda17", "userdata", "ext4", init=True)
        self.disk("sde16", "system_a", "ext4", init=True)
        r = self.sh('userdata_root "$1"', root)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertEqual(self.mounts(), [f"mount -t ext4 -o rw {self.dev}/sda17 {root}"])
        self.assertIn(f"log: the root file system: {self.dev}/sda17, the partition userdata (found after 0 s)", r.stdout)

    def test_userdata_root_refuses_what_is_not_kario(self):
        root = os.path.join(self.dir, "root")
        os.makedirs(root)
        # Android's data (f2fs), never made anew.
        self.disk("sda17", "userdata", "f2fs", init=True)
        r = self.sh('userdata_root "$1"', root)
        self.assertEqual((r.returncode, self.mounts()), (1, []))
        self.assertIn("no ext4 on", r.stdout)
        shutil.rmtree(self.sys)
        shutil.rmtree(self.dev)
        os.makedirs(os.path.join(self.sys, "class", "block"))
        os.makedirs(self.dev)
        # An ext4 without /sbin/init: not Kario's root file system.
        self.disk("sda17", "userdata", "ext4")
        r = self.sh('userdata_root "$1"', root)
        self.assertEqual(r.returncode, 1)
        self.assertEqual(self.mounts(), [f"mount -t ext4 -o rw {self.dev}/sda17 {root}", f"umount {root}"])
        self.assertIn("has no /sbin/init", r.stdout)
        # No partition named userdata: it waits 30 s, then names what the kernel has.
        r = self.sh('data_part=data; userdata_root "$1"', root)
        self.assertEqual(r.returncode, 1)
        self.assertIn("log: no partition data after 30 s; block devices: sda17", r.stdout)

    def test_userdata_root_checks_it_after_an_unclean_shutdown(self):
        root = os.path.join(self.dir, "root")
        os.makedirs(root)
        self.disk("sda17", "userdata", "ext4", init=True)
        dev = os.path.join(self.dev, "sda17")
        r = self.sh('userdata_root "$1" && echo "checked=$checked"', root)
        self.assertEqual(self.mounts(), [f"mount -t ext4 -o rw {dev} {root}"], "unmounted cleanly: not checked")
        os.remove(self.log)
        # The journal still to recover: a power cut. Checked before the mount
        # (its watchdog counts real seconds).
        with open(dev, "r+b") as f:
            f.seek(1120)
            f.write(b"\x04")
        self.stub("e2fsck", f'echo "e2fsck $*" >> {self.log}\nexit 1\n')
        self.stub("sleep", f'exec {shutil.which("sleep")} "$@"\n')
        r = self.sh('userdata_root "$1" && echo "checked=$checked"', root)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertEqual(self.mounts(), [f"e2fsck -f -p {dev}", f"mount -t ext4 -o rw {dev} {root}"])
        self.assertIn("log: userdata: checked and repaired", r.stdout)
        self.assertIn("checked=repaired", r.stdout)

    def test_userdata_root_mounts_read_only_when_nothing_else_does(self):
        root = os.path.join(self.dir, "root")
        os.makedirs(root)
        self.disk("sda17", "userdata", "ext4", init=True)
        dev = os.path.join(self.dev, "sda17")
        self.stub("mount", f'echo "mount $*" >> {self.log}\ncase " $* " in *" rw "*) exit 32 ;; esac\n'
                           'eval "dev=\\${$(($#-1))} dir=\\${$#}"\ncp -R "$dev.tree/." "$dir/"\n')
        r = self.sh('userdata_root "$1"', root)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertEqual(self.mounts(), [f"mount -t ext4 -o rw {dev} {root}", f"mount -t ext4 -o ro {dev} {root}"])
        self.assertIn(f"log: userdata: {dev} mounts read-only only", r.stdout)


    def test_the_command_line_in_the_log(self):
        cmdline = os.path.join(self.dir, "cmdline")
        own = "root=PARTLABEL=userdata console=ttyMSM0,115200 phone.gui=1 console=tty0"
        appended = " ".join(f"androidboot.x{i}=" + "y" * 40 for i in range(30)) + " skip_initramfs rootwait ro init=/init root=/dev/dm-0"
        with open(cmdline, "w") as f:
            f.write(own + " " + appended + " *\n")
        r = self.sh('log_cmdline "$1"', cmdline)
        lines = r.stdout.splitlines()
        self.assertGreater(len(lines), 1)
        self.assertTrue(all(len(("phone-initramfs: " + l[len("log: "):]).encode()) < 1024 for l in lines))
        self.assertTrue(lines[0].startswith("log: command line: root=PARTLABEL=userdata "))
        self.assertTrue(all(l.startswith("log: command line, continued: ") for l in lines[1:]))
        words = " ".join(l.split(": ", 2)[2] for l in lines)
        self.assertEqual(words, own + " " + appended + " *")
        r = self.sh('root_words "$1"', cmdline)
        self.assertEqual(r.stdout, "root=PARTLABEL=userdata skip_initramfs rootwait ro init=/init root=/dev/dm-0 ")


@unittest.skipUnless(all(shutil.which(t) for t in ("e2fsck", "mkfs.ext4", "debugfs", "dumpe2fs", "tune2fs")), "no e2fsprogs")
class DataCheck(unittest.TestCase):
    """The data partition's check after an unclean shutdown (slot-abl's
    data_check), by e2fsprogs on a small ext4 damaged as the QEMU test
    damages the userdata partition (yocto/qemu-userdata.sh): a preen
    first, a repair where a preen is not enough, each pass bounded."""

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)
        self.bin = os.path.join(self.dir, "bin")
        os.makedirs(self.bin)
        self.img = os.path.join(self.dir, "data.img")
        with open(self.img, "wb") as f:
            f.truncate(16 << 20)
        subprocess.run(["mkfs.ext4", "-q", "-F", self.img], check=True, capture_output=True)
        src = os.path.join(self.dir, "note")
        with open(src, "w") as f:
            f.write("a note\n" * 100)
        self.debugfs("mkdir d", "cd d", f"write {src} f1", f"write {src} f2", f"write {src} f3")

    def debugfs(self, *cmds):
        r = subprocess.run(["debugfs", "-w", "-f", "-", self.img], input="\n".join(cmds) + "\n", text=True,
                           capture_output=True, check=True)
        return r.stdout

    def check(self, seconds=None, lang=None):
        env = {"PATH": self.bin + os.pathsep + os.environ["PATH"], "TMPDIR": self.dir}
        if seconds:
            env["FSCK_SECONDS"] = str(seconds)
        if lang:
            env["data_lang"] = lang
        return subprocess.run(["sh", "-c", f'. "{FILES}/slot-abl"; log() {{ echo "log: $*"; }}; data_check "$1" userdata; '
                               'echo "checked=$checked"', "sh", self.img], capture_output=True, text=True, env=env)

    def marked(self):
        """Whether the superblock asks for a check at the next start (the
        error state tune2fs -E force_fsck sets)."""
        with open(self.img, "rb") as f:
            f.seek(1082)
            return bool(f.read(1)[0] & 2)

    def whole(self):
        return subprocess.run(["e2fsck", "-fn", self.img], capture_output=True).returncode == 0

    def stub(self, body):
        path = os.path.join(self.bin, "e2fsck")
        with open(path, "w") as f:
            f.write(f'#!/bin/sh\necho "$*" >> {self.dir}/passes\n' + body)
        os.chmod(path, 0o755)

    def passes(self):
        with open(os.path.join(self.dir, "passes")) as f:
            return f.read().splitlines()

    def test_a_clean_shutdown_is_not_checked(self):
        r = self.check()
        self.assertEqual(r.stdout, "checked=\n")

    def test_a_power_cut_that_damaged_nothing_repairs_nothing(self):
        self.debugfs("feature needs_recovery")
        r = self.check()
        self.assertIn("log: userdata: not unmounted cleanly", r.stdout)
        self.assertIn("log: userdata: checked, nothing to repair", r.stdout)
        self.assertTrue(r.stdout.endswith("checked=\n"), r.stdout)
        self.assertTrue(self.whole())

    def test_a_preen_mends_the_inode_bitmap(self):
        self.debugfs("freei /d/f2", "feature needs_recovery")
        r = self.check()
        self.assertNotIn("more than a preen", r.stdout)
        self.assertIn("checked=repaired", r.stdout)
        self.assertTrue(self.whole())

    def test_a_lost_directory_entry_needs_more_than_a_preen(self):
        ino = self.debugfs("stat /d/f1").split("Inode: ")[1].split()[0]
        self.debugfs("unlink /d/f1", "feature needs_recovery")
        self.assertFalse(self.whole())
        r = self.check()
        self.assertIn("log: userdata: more than a preen can fix: repairing", r.stdout)
        self.assertIn("log: userdata: e2fsck -y: ", r.stdout)
        self.assertIn("checked=repaired", r.stdout)
        self.assertTrue(self.whole())
        self.assertIn(f"#{ino}", self.debugfs("ls /lost+found"))
        # The next start finds it clean.
        self.assertEqual(self.check().stdout, "checked=\n")

    def test_the_record_counts_what_went_into_lost_and_found(self):
        self.debugfs("unlink /d/f1", "unlink /d/f2", "feature needs_recovery")
        keep = os.path.join(self.dir, "keep")
        os.makedirs(keep)
        with open(os.path.join(self.dir, "boot_id"), "w") as f:
            f.write("b1\n")
        env = {"PATH": os.environ["PATH"], "TMPDIR": self.dir, "PHONE_BOOT_ID": os.path.join(self.dir, "boot_id")}
        subprocess.run(["sh", "-c", f'. "{FILES}/slot-abl"; log() {{ :; }}; data_check "$1" userdata; data_told "$2"',
                        "sh", self.img, keep], check=True, env=env)
        with open(os.path.join(keep, "data-check")) as f:
            self.assertEqual(f.read(), "result=repaired\nboot=b1\nlost=2\n")

    def test_nothing_of_the_check_outlives_it(self):
        # What is left of it would run on into the system started.
        self.debugfs("feature needs_recovery")
        env = {"PATH": os.environ["PATH"], "TMPDIR": self.dir}
        p = subprocess.Popen(["sh", "-c", f'. "{FILES}/slot-abl"; log() {{ :; }}; data_check "$1" userdata',
                              "sh", self.img], env=env, start_new_session=True)
        # os.killpg, not /usr/bin/kill: procps-ng 4.0's `kill -KILL -<pgid>` of a group already gone sent SIGKILL to
        # -1, every process of the user (Ubuntu 24.04, 2026-12-11: it took the build host's user manager down twice)
        self.addCleanup(self.killpg, p.pid)
        self.assertEqual(p.wait(timeout=60), 0)
        time.sleep(2)
        with self.assertRaises(ProcessLookupError):
            os.killpg(p.pid, 0)

    @staticmethod
    def killpg(pgid):
        try:
            os.killpg(pgid, signal.SIGKILL)
        except ProcessLookupError:
            pass

    def test_errors_the_kernel_marked_are_checked(self):
        self.debugfs("ssv state 3")
        self.assertIn("checked, nothing to repair", self.check().stdout)

    def test_errors_left_are_told(self):
        self.debugfs("feature needs_recovery")
        self.stub("exit 4\n")
        r = self.check()
        self.assertEqual(self.passes(), [f"-f -p {self.img}", f"-f -y {self.img}"])
        self.assertIn("log: userdata: not repaired (e2fsck's exit code 4): mounted as it is", r.stdout)
        self.assertIn("checked=unrepaired", r.stdout)

    def test_a_check_that_takes_too_long_is_cut_short(self):
        # Cancelled with errors found and left (32 | 4): no second pass after it.
        self.debugfs("feature needs_recovery")
        self.stub("trap 'echo canceled; exit 36' TERM\nwhile :; do sleep 0.2; done\n")
        start = time.monotonic()
        r = self.check(seconds=1)
        self.assertLess(time.monotonic() - start, 8)
        self.assertEqual(self.passes(), [f"-f -p {self.img}"])
        self.assertIn("log: userdata: e2fsck -p: canceled", r.stdout)
        self.assertIn("log: userdata: not repaired (e2fsck's exit code 36)", r.stdout)
        self.assertIn("checked=unrepaired", r.stdout)

    def cut_short(self, preen):
        """An e2fsck that, as the real one does when SIGTERM cuts its pass
        (measured with e2fsprogs 1.45.6), has replayed the journal and left
        the superblock marked clean; the preen's exit code given, the
        repair cut too."""
        real = shutil.which("e2fsck")
        cut = f'{real} -E journal_only -p "$3" > /dev/null 2>&1\ntrap \'echo canceled; exit 32\' TERM\nwhile :; do sleep 0.2; done\n'
        self.stub(cut if preen is None else f'case $2 in -p) exit {preen} ;; esac\n{cut}')

    def checked_again(self):
        self.debugfs("feature needs_recovery")
        r = self.check(seconds=1)
        self.assertIn("checked=unrepaired", r.stdout)
        self.assertIn("log: userdata: the check was cut short: the next start checks again", r.stdout)
        self.assertNotIn("needs_recovery", subprocess.run(["dumpe2fs", "-h", self.img], capture_output=True, text=True).stdout)
        self.assertTrue(self.marked())
        # The next start, after a clean shutdown: checked whole, the mark taken away.
        os.remove(os.path.join(self.bin, "e2fsck"))
        r = self.check()
        self.assertIn("log: userdata: not unmounted cleanly", r.stdout)
        self.assertIn("log: userdata: checked, nothing to repair", r.stdout)
        self.assertFalse(self.marked())
        self.assertEqual(self.check().stdout, "checked=\n")

    def test_a_preen_cut_short_is_checked_again_at_the_next_start(self):
        self.cut_short(None)
        self.checked_again()

    def test_a_repair_cut_short_is_checked_again_at_the_next_start(self):
        self.cut_short(4)
        self.checked_again()

    def test_a_whole_check_leaves_no_mark(self):
        self.debugfs("freei /d/f2", "feature needs_recovery")
        r = self.check()
        self.assertIn("checked=repaired", r.stdout)
        self.assertNotIn("cut short", r.stdout)
        self.assertFalse(self.marked())

    def test_the_screen_says_the_storage_is_checked(self):
        # phone-rescue's busy screen before the first pass, in the language
        # slot-init read where it has one; a screen that fails stops nothing.
        path = os.path.join(self.bin, "phone-rescue")
        with open(path, "w") as f:
            f.write(f'#!/bin/sh\necho "phone-rescue $*" >> {self.dir}/passes\nexit 2\n')
        os.chmod(path, 0o755)
        self.stub("exit 0\n")
        self.assertEqual(self.check().stdout, "checked=\n")
        self.assertFalse(os.path.exists(os.path.join(self.dir, "passes")))
        self.debugfs("feature needs_recovery")
        self.assertIn("log: userdata: checked, nothing to repair", self.check(lang="es").stdout)
        self.assertIn("log: userdata: checked, nothing to repair", self.check().stdout)
        self.assertEqual(self.passes(), ["phone-rescue ui -lang es busy checking", f"-f -p {self.img}",
                                         "phone-rescue ui busy checking", f"-f -p {self.img}"])

    def test_not_ext4_is_left_alone(self):
        with open(self.img, "r+b") as f:
            f.seek(1080)
            f.write(b"\0\0")
        self.stub("exit 8\n")
        self.assertEqual(self.check().stdout, "checked=\n")
        self.assertFalse(os.path.exists(os.path.join(self.dir, "passes")))


# Where U-Boot keeps the slot (slots = "bootctl", 43-phone-partitions.md §5):
# AOSP's bootloader_control in misc, encoded as yocto/qemu-uboot.py writes
# and reads it for kario_boot (make yocto-uboot-test).
_spec = importlib.util.spec_from_file_location("qemu_uboot", os.path.join(FW, "yocto", "qemu-uboot.py"))
qemu_uboot = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(qemu_uboot)
BOOTCTL = os.path.join(FW, "yocto", "meta-phone", "recipes-phone", "phone-bootctl", "files")
# The emulator's U-Boot disk's misc (qemu-uboot.py's board).
MISC_SIZE = 1 << 20


def control(slots, suffix="_a"):
    """bootloader_control (qemu-uboot.py's abc) with slots (priority, tries,
    successful[, dm-verity's mark]) of a and b."""
    b = bytearray(qemu_uboot.abc([s[:3] for s in slots], suffix))
    for i, s in enumerate(slots):
        if s[3:] and s[3]:
            b[13 + 2 * i] |= 1
    struct.pack_into("<I", b, 28, zlib.crc32(b[:28]))
    return bytes(b)


def misc_image(path, ctrl):
    """A misc partition: random bytes but for bootloader_control at 2 KiB
    and Kario's record at 4 KiB (qemu-uboot.py's Disk.misc)."""
    data = bytearray(random.Random(5).randbytes(MISC_SIZE))
    data[qemu_uboot.ABC_AT:qemu_uboot.ABC_AT + 32] = ctrl
    data[qemu_uboot.RECORD_AT:qemu_uboot.RECORD_AT + 16] = qemu_uboot.shipped_record()
    with open(path, "wb") as f:
        f.write(data)


def misc_slots(path):
    with open(path, "rb") as f:
        f.seek(qemu_uboot.ABC_AT)
        return qemu_uboot.abc_read(f.read(32))


def uboot(misc):
    """U-Boot's ab_select_slot (boot/android_ab.c) as kario_boot calls it at
    each start: a bootloader_control that does not check out is made anew
    (both slots priority 15 with 7 tries); of the bootable slots (tries
    left, no dm-verity mark) the higher priority, then the successful,
    then the more tries, a tie keeping a; one not successful spends a try;
    the slot's suffix written as U-Boot writes it ("a"). The slot started,
    or None (kario_boot powers off)."""
    slots = misc_slots(misc) or [(15, 7, 0, 0)] * 2
    best = None
    for i, (prio, tries, ok, bad) in enumerate(slots):
        if tries and not bad and (best is None or (prio, ok, tries) > (slots[best][0], slots[best][2], slots[best][1])):
            best = i
    if best is None:
        return None
    prio, tries, ok, bad = slots[best]
    if not ok:
        slots[best] = (prio, tries - 1, ok, bad)
    with open(misc, "r+b") as f:
        f.seek(qemu_uboot.ABC_AT)
        f.write(control(slots, "ab"[best]))
    return "ab"[best]


def build_bootctl(tmp):
    exe = os.path.join(tmp, "phone-bootctl")
    subprocess.run([os.environ.get("CC", "cc"), "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror", "-o", exe,
                    os.path.join(BOOTCTL, "bootctl.c")], check=True)
    return exe


# What kario_boot asks the bootloader rules of misc's bootloader message:
# 1 when it starts rescue mode (kario.rescue=1).
RESCUE_C = r"""
#include "kario_bootpolicy.h"
#include <stdio.h>
int main(int argc, char **argv)
{
	char bcb[32];
	FILE *f = argc == 2 ? fopen(argv[1], "rb") : NULL;
	if (!f || fread(bcb, 1, sizeof bcb, f) != sizeof bcb)
		return 2;
	printf("%d\n", kbp_rescue(KBP_REASON_NONE, bcb, 0));
	return 0;
}
"""


def build_rescue(tmp):
    src, exe = os.path.join(tmp, "rescue.c"), os.path.join(tmp, "rescue")
    with open(src, "w") as f:
        f.write(RESCUE_C)
    policy = os.path.join(FW, "boot", "policy")
    subprocess.run([os.environ.get("CC", "cc"), "-std=c99", "-I", policy, "-o", exe, src,
                    os.path.join(policy, "kario_bootpolicy.c")], check=True)
    return exe


@unittest.skipUnless(shutil.which(os.environ.get("CC", "cc")), "no C compiler")
class Bootctl(unittest.TestCase):
    """phone-bootctl on a misc image: the changes of AOSP's boot control
    (libboot_control.cpp), the slot U-Boot starts next, the slot started,
    what kario_boot's test driver reads of what it writes and the other
    way round, the bootloader message for the next start (next-boot), and
    nothing of misc but bootloader_control and that message ever written."""

    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.mkdtemp()
        cls.exe = build_bootctl(cls.tmp)
        cls.rescue = build_rescue(cls.tmp)

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.tmp)

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)
        self.misc, self.cmdline = os.path.join(self.dir, "misc"), os.path.join(self.dir, "cmdline")
        self.started("a")

    def asks_rescue(self):
        r = subprocess.run([self.rescue, self.misc], capture_output=True, text=True, check=True)
        return r.stdout == "1\n"

    def started(self, slot, line=None):
        with open(self.cmdline, "w") as f:
            f.write(line if line is not None else f"console=ttyAMA0 androidboot.slot_suffix=_{slot} androidboot.verifiedbootstate=green\n")

    def run_tool(self, *args, env=None):
        return subprocess.run([self.exe, "--misc", self.misc, "--cmdline", self.cmdline, *args], capture_output=True,
                              text=True, env=env)

    def bootctl(self, *args):
        r = self.run_tool(*args)
        self.assertEqual(r.returncode, 0, r.stderr)
        return r.stdout.strip()

    def image(self):
        with open(self.misc, "rb") as f:
            return f.read()

    def test_the_changes_are_aosps(self):
        misc_image(self.misc, control([(15, 7, 1), (14, 7, 1)]))
        # SetActiveBootSlot: priority 15 with 6 tries, the other below 15,
        # the successful bit kept.
        self.bootctl("set-active", "b")
        self.assertEqual(misc_slots(self.misc), [(14, 7, 1, 0), (15, 6, 1, 0)])
        # SetSlotAsUnbootable: no tries, not successful.
        self.bootctl("mark-unbootable", "b")
        self.assertEqual(misc_slots(self.misc)[1], (15, 0, 0, 0))
        self.bootctl("set-active", "b")
        self.assertEqual(misc_slots(self.misc), [(14, 7, 1, 0), (15, 6, 0, 0)])
        self.assertEqual((self.bootctl("get-state", "a"), self.bootctl("get-state", "b")), ("good", "bad"))
        # MarkBootSuccessful of the slot started: successful, one try.
        self.started("b")
        self.assertEqual(self.bootctl("mark-good"), "marked slot b successful")
        self.assertEqual(misc_slots(self.misc), [(14, 7, 1, 0), (15, 1, 1, 0)])
        self.assertEqual(self.bootctl("get-state", "b"), "good")
        # A slot below 15 keeps its priority when the other is made active.
        misc_image(self.misc, control([(9, 7, 1), (3, 0, 0)]))
        self.bootctl("set-active", "b")
        self.assertEqual(misc_slots(self.misc), [(9, 7, 1, 0), (15, 6, 0, 0)])

    def test_dm_veritys_mark(self):
        """A slot dm-verity marked is not bootable, so not good, marked
        successful or not; set-active clears the mark of a slot other than
        the one started only, and mark-good leaves it (AOSP)."""
        misc_image(self.misc, control([(15, 7, 1, 1), (14, 7, 1, 1)]))
        self.assertEqual((self.bootctl("get-state", "a"), self.bootctl("get-state", "b")), ("bad", "bad"))
        self.bootctl("mark-good", "a")
        self.assertEqual(misc_slots(self.misc)[0], (15, 1, 1, 1))
        self.bootctl("set-active", "b")
        self.assertEqual(misc_slots(self.misc), [(14, 1, 1, 1), (15, 6, 1, 0)])
        self.bootctl("set-active", "a")
        self.assertEqual(misc_slots(self.misc), [(15, 6, 1, 1), (14, 6, 1, 0)])

    def test_only_bootloader_control_is_written(self):
        misc_image(self.misc, control([(15, 7, 1), (14, 7, 1)]))
        before = self.image()
        self.assertEqual(self.bootctl("mark-good", "a"), "slot a is marked successful already")
        self.assertEqual(self.bootctl("set-active", "b", "--dry-run"), "would set-active slot b (dry run)")
        self.assertEqual(self.image(), before)
        self.assertEqual(self.bootctl("mark-unbootable", "b"), "marked unbootable slot b")
        self.assertEqual(self.bootctl("mark-unbootable", "b"), "slot a and slot b are as asked already")
        self.bootctl("set-active", "b")
        after = self.image()
        at = qemu_uboot.ABC_AT
        self.assertEqual(after[:at] + after[at + 32:], before[:at] + before[at + 32:])
        self.assertEqual(after[qemu_uboot.RECORD_AT:qemu_uboot.RECORD_AT + 16], qemu_uboot.shipped_record())

    def test_the_slot_started(self):
        misc_image(self.misc, control([(15, 7, 1), (14, 7, 1)], suffix="a"))
        for line, want in (("androidboot.slot_suffix=_b quiet\n", "b"),
                           ("androidboot.slot_suffix=_a androidboot.slot_suffix=_b\n", "b"),
                           # Else the suffix U-Boot wrote when it chose ("a").
                           ("console=ttyAMA0\n", "a"), ("androidboot.slot_suffix=b\n", "a"),
                           ("xandroidboot.slot_suffix=_b\n", "a"), ("androidboot.slot_suffix=_bb\n", "a")):
            self.started(None, line)
            self.assertEqual(self.bootctl("booted"), want, line)
        # AOSP writes "_b".
        misc_image(self.misc, control([(15, 7, 1), (14, 7, 1)], suffix="_b"))
        self.assertEqual(self.bootctl("booted"), "b")
        misc_image(self.misc, control([(15, 7, 1), (14, 7, 1)], suffix=""))
        r = self.run_tool("booted")
        self.assertEqual((r.returncode, r.stderr), (1, "phone-bootctl: cannot tell which slot booted\n"))

    def test_the_slots_as_the_boot_state(self):
        """slots: the slot U-Boot starts next, the good one, its tries, the
        one started; as phone-abslot's lines for ABL."""
        for slots, started, want in (
                ([(15, 7, 1), (14, 7, 1)], "a", "slot=a\ngood=a\ntries=0\nbooted=a\n"),
                # An update installed in b, then started; marked good.
                ([(14, 7, 1), (15, 6, 0)], "a", "slot=b\ngood=a\ntries=6\nbooted=a\n"),
                ([(14, 7, 1), (15, 5, 0)], "b", "slot=b\ngood=a\ntries=5\nbooted=b\n"),
                ([(14, 7, 1), (15, 1, 1)], "b", "slot=b\ngood=b\ntries=0\nbooted=b\n"),
                # b started on its last try, never marked good: a next.
                ([(14, 7, 1), (15, 0, 0)], "b", "slot=a\ngood=a\ntries=0\nbooted=b\n"),
                # The same priority: the successful, then the more tries.
                ([(15, 3, 0), (15, 1, 1)], "a", "slot=b\ngood=b\ntries=0\nbooted=a\n"),
                ([(15, 3, 0), (15, 5, 0)], "a", "slot=b\ngood=a\ntries=5\nbooted=a\n"),
                # Neither bootable.
                ([(15, 0, 0), (14, 0, 0)], "a", "slot=a\ngood=a\ntries=0\nbooted=a\n")):
            misc_image(self.misc, control(slots))
            self.started(started)
            self.assertEqual(self.bootctl("slots") + "\n", want, slots)
            next_slot = uboot(self.misc)
            self.assertEqual(next_slot or "a", want[5], slots)
        misc_image(self.misc, control([(14, 7, 1), (15, 1, 1)]))
        self.assertEqual(self.bootctl("slots", "--booted", "b"), "slot=b\ngood=b\ntries=0\nbooted=b")

    def test_kario_boot_reads_what_is_written(self):
        """qemu-uboot.py writes misc for kario_boot and reads back what
        U-Boot wrote: phone-bootctl reads the one and writes the other."""
        misc_image(self.misc, qemu_uboot.abc([(15, 7, 1), (14, 2, 0)]))
        self.assertEqual(self.bootctl("status"), "slot a: priority 15, tries left 7, successful\n"
                                                 "slot b: priority 14, tries left 2\nbooted: a")
        self.bootctl("set-active", "b")
        with open(self.misc, "rb") as f:
            f.seek(qemu_uboot.ABC_AT)
            raw = f.read(32)
        self.assertEqual(qemu_uboot.abc_read(raw), [(14, 7, 1, 0), (15, 6, 0, 0)])
        self.assertEqual(raw, qemu_uboot.abc([(14, 7, 1), (15, 6, 0)]))

    def test_one_that_does_not_check_out_reads_as_aosps_default(self):
        """Its CRC, its magic, a newer version, fewer than two slots: read as
        AOSP's boot control makes it anew (both slots priority 7 with 7
        tries, the one started successful), written so by a change only."""
        good = bytearray(control([(15, 7, 1), (14, 7, 1)]))
        bad = [bytes(32), bytes(good[:28]) + b"\0\0\0\0"]
        for at, v in ((4, 0x43), (8, 2), (9, 1)):
            b = bytearray(good)
            b[at] = v
            struct.pack_into("<I", b, 28, zlib.crc32(b[:28]))
            bad.append(bytes(b))
        self.started("b")
        for ctrl in bad:
            misc_image(self.misc, ctrl)
            before = self.image()
            r = self.run_tool("get-state", "b")
            self.assertEqual(r.stdout, "good\n", ctrl.hex())
            self.assertIn("no valid bootloader_control", r.stderr)
            self.assertEqual(self.bootctl("get-state", "a"), "bad")
            self.assertEqual(self.bootctl("slots"), "slot=b\ngood=b\ntries=0\nbooted=b")
            self.assertEqual(self.image(), before)
            self.bootctl("set-active", "a")
            self.assertEqual(misc_slots(self.misc), [(15, 6, 0, 0), (7, 7, 1, 0)])
            self.assertEqual(self.image()[qemu_uboot.ABC_AT:qemu_uboot.ABC_AT + 4], b"_b\0\0")
            self.assertEqual(uboot(self.misc), "a")

    def test_misc_found_by_its_name(self):
        sysfs, dev = os.path.join(self.dir, "sys"), os.path.join(self.dir, "dev")
        os.makedirs(dev)
        for n, (devname, part) in enumerate((("vda1", "boot_a"), ("vda5", "misc"), ("vda6", "frp"))):
            d = os.path.join(sysfs, "class", "block", devname)
            os.makedirs(d)
            with open(os.path.join(d, "uevent"), "w") as f:
                f.write(f"MAJOR=252\nMINOR={n}\nDEVNAME={devname}\nDEVTYPE=partition\nPARTN={n}\nPARTNAME={part}\n")
        misc_image(os.path.join(dev, "vda5"), control([(15, 7, 1), (14, 7, 0)]))
        env = {"PATH": os.environ["PATH"], "PHONE_SYSFS": sysfs, "PHONE_DEV": dev}
        r = subprocess.run([self.exe, "--cmdline", self.cmdline, "status"], capture_output=True, text=True, env=env)
        self.assertEqual(r.stdout, "slot a: priority 15, tries left 7, successful\nslot b: priority 14, tries left 7\nbooted: a\n", r.stderr)
        shutil.rmtree(os.path.join(sysfs, "class", "block", "vda5"))
        r = subprocess.run([self.exe, "--cmdline", self.cmdline, "status"], capture_output=True, text=True, env=env)
        self.assertEqual((r.returncode, r.stderr), (1, "phone-bootctl: no partition named misc\n"))

    def test_the_next_boot_is_the_bootloader_message(self):
        """next-boot writes the command of misc's bootloader_message, its
        first 32 bytes, and nothing else of misc: boot-recovery, which the
        bootloader rules kario_boot asks take for rescue mode,
        bootonce-bootloader (kario_boot's fastboot, as qemu-uboot.py writes
        it), or none; a longer command before it leaves nothing behind."""
        misc_image(self.misc, control([(15, 7, 1), (14, 7, 1)]))
        before = self.image()
        for target, command, rescue in (("recovery", b"boot-recovery", True),
                                        ("bootloader", qemu_uboot.BOOTLOADER, False),
                                        ("recovery", b"boot-recovery", True),
                                        ("normal", b"", False)):
            self.assertEqual(self.bootctl("next-boot", target), f"next boot: {target}")
            after = self.image()
            self.assertEqual(after[:32], command.ljust(32, b"\0"), target)
            self.assertEqual(after[32:], before[32:], target)
            self.assertEqual(self.asks_rescue(), rescue, target)
            self.assertEqual(self.bootctl("next-boot", target), f"next boot: {target} already")
            other = "normal" if target != "normal" else "recovery"
            self.assertEqual(self.bootctl("next-boot", other, "--dry-run"), f"would next-boot {other} (dry run)")
            self.assertEqual(self.image(), after, target)
        self.assertEqual(misc_slots(self.misc), [(15, 7, 1, 0), (14, 7, 1, 0)])

    def test_the_next_boot_on_a_board_without_misc(self):
        """Refused where no partition is named misc, nothing written; found
        by its name where one is, as for the slots."""
        sysfs, dev = os.path.join(self.dir, "sys"), os.path.join(self.dir, "dev")
        os.makedirs(dev)

        def part(n, devname, name):
            d = os.path.join(sysfs, "class", "block", devname)
            os.makedirs(d)
            with open(os.path.join(d, "uevent"), "w") as f:
                f.write(f"MAJOR=252\nMINOR={n}\nDEVNAME={devname}\nDEVTYPE=partition\nPARTN={n}\nPARTNAME={name}\n")
            misc_image(os.path.join(dev, devname), control([(15, 7, 1), (14, 7, 1)]))

        def disk():
            out = {}
            for name in sorted(os.listdir(dev)):
                with open(os.path.join(dev, name), "rb") as f:
                    out[name] = f.read()
            return out

        part(1, "vda1", "boot_a")
        part(6, "vda6", "frp")
        before = disk()
        env = {"PATH": os.environ["PATH"], "PHONE_SYSFS": sysfs, "PHONE_DEV": dev}
        r = subprocess.run([self.exe, "next-boot", "recovery"], capture_output=True, text=True, env=env)
        self.assertEqual((r.returncode, r.stdout, r.stderr), (1, "", "phone-bootctl: no partition named misc\n"))
        self.assertEqual(disk(), before)
        part(5, "vda5", "misc")
        misc = disk()["vda5"]
        r = subprocess.run([self.exe, "next-boot", "recovery"], capture_output=True, text=True, env=env)
        self.assertEqual((r.returncode, r.stdout), (0, "next boot: recovery\n"), r.stderr)
        self.assertEqual(disk(), dict(before, vda5=b"boot-recovery".ljust(32, b"\0") + misc[32:]))

    def test_refused_arguments(self):
        misc_image(self.misc, control([(15, 7, 1), (14, 7, 1)]))
        before = self.image()
        for args in ([], ["get-state"], ["get-state", "c"], ["booted", "a"], ["slots", "a"], ["set-active"],
                     ["--booted", "a", "get-state", "a"], ["mark-good", "a", "b"], ["mark-good", "--misc"], ["reboot"],
                     ["next-boot"], ["next-boot", "a"], ["next-boot", "fastboot"], ["next-boot", "boot-recovery"],
                     ["next-boot", "recovery", "b"], ["next-boot", "recovery", "normal"],
                     ["--booted", "a", "next-boot", "recovery"], ["recovery"]):
            self.assertEqual(self.run_tool(*args).returncode, 2, args)
        self.assertEqual(self.image(), before)


@unittest.skipUnless(shutil.which(os.environ.get("CC", "cc")), "no C compiler")
class BootctlRauc(unittest.TestCase):
    """RAUC over rauc-bootctl and phone-bootctl on a misc image, U-Boot's
    ab_select_slot choosing the slot at each start (uboot) and
    phone-initramfs writing the slots as the boot state at each (as
    keep_booted does): an update healthy or never, as kario-bsp's
    tests/rauc-abl-test.py runs rauc-abl over a model of ABL."""

    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.mkdtemp()
        cls.exe = build_bootctl(cls.tmp)

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.tmp)

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)
        self.devs = os.path.join(self.dir, "mapper")
        os.makedirs(self.devs)
        self.misc, self.cmdline = os.path.join(self.dir, "misc"), os.path.join(self.dir, "cmdline")
        # Slot a good, slot b written and never started.
        misc_image(self.misc, control([(15, 7, 1), (14, 7, 0)]))
        self.bootctl = f"{self.exe} --misc {self.misc} --cmdline {self.cmdline}"

    def boot(self):
        slot = uboot(self.misc)
        with open(self.cmdline, "w") as f:
            f.write(f"console=ttyAMA0 androidboot.slot_suffix=_{slot}\n")
        out = subprocess.run(self.bootctl.split() + ["slots"], capture_output=True, text=True, check=True).stdout
        with open(os.path.join(self.dir, "boot"), "w") as f:
            f.write(out)
        return slot

    def env(self, path=None):
        return {"PHONE_SLOTS": self.dir, "PHONE_BOOTCTL": self.bootctl, "PHONE_SLOT_DEVICES": self.devs,
                "PHONE_SLOT_CHOOSE": os.path.join(FILES, "slot-choose"),
                "PATH": (path + os.pathsep if path else "") + os.environ["PATH"]}

    def try_rauc(self, *args, env=None):
        return subprocess.run(["sh", os.path.join(BOOTCTL, "rauc-bootctl"), *args], capture_output=True, text=True,
                              env=env or self.env())

    def rauc(self, *args):
        r = self.try_rauc(*args)
        self.assertEqual(r.returncode, 0, r.stderr)
        return r.stdout.strip()

    def state(self):
        """The boot state's four lines; once a change here wrote it, with
        its md5= line and its copy the same."""
        with open(os.path.join(self.dir, "boot")) as f:
            text = f.read()
        lines, md5, _ = text.partition("md5=")
        if md5:
            self.assertEqual(text, whole(lines))
            with open(os.path.join(self.dir, "boot.bak")) as f:
                self.assertEqual(f.read(), text)
        return lines

    def install(self, slot):
        self.rauc("set-state", slot, "bad")
        self.rauc("set-primary", slot)

    def test_update_then_healthy(self):
        self.assertEqual(self.boot(), "a")
        self.assertEqual(self.rauc("get-current"), "a")
        self.rauc("set-state", "a", "good")  # phone-ota-good: rauc status mark-good
        self.assertEqual((self.rauc("get-state", "a"), self.rauc("get-state", "b")), ("good", "bad"))
        self.install("b")
        self.assertEqual(self.rauc("get-primary"), "b")
        # b's priority is raised; the slot running is still a.
        self.assertEqual(self.rauc("get-current"), "a")
        self.assertEqual(self.state(), "slot=b\ngood=a\ntries=6\nbooted=a\n")
        self.assertEqual(self.boot(), "b")
        self.assertEqual(self.state(), "slot=b\ngood=a\ntries=5\nbooted=b\n")
        self.rauc("set-state", self.rauc("get-current"), "good")
        self.assertEqual(self.state(), "slot=b\ngood=b\ntries=0\nbooted=b\n")
        for _ in range(9):
            self.assertEqual(self.boot(), "b")
        self.assertEqual(misc_slots(self.misc), [(14, 7, 1, 0), (15, 1, 1, 0)])

    def test_update_that_never_comes_up_rolls_back(self):
        self.boot()
        self.rauc("set-state", "a", "good")
        self.install("b")
        self.assertEqual([self.boot() for _ in range(6)], ["b"] * 6)  # never marked good
        self.assertEqual(self.boot(), "a")
        self.assertEqual(self.rauc("get-state", "b"), "bad")
        self.assertEqual(self.rauc("get-primary"), "a")
        self.assertEqual(self.state(), "slot=a\ngood=a\ntries=0\nbooted=a\n")
        self.assertEqual(self.boot(), "a")

    def test_a_slot_marked_bad_before_it_is_written(self):
        self.boot()
        self.rauc("set-state", "b", "bad")
        self.assertEqual(misc_slots(self.misc)[1], (14, 0, 0, 0))
        self.assertEqual(self.rauc("get-primary"), "a")
        self.assertEqual(self.boot(), "a")  # an install cut short: b is never started

    def test_the_slot_to_go_back_to_is_not_written_on_trial(self):
        """Running a new slot not yet marked successful, an install would
        write the slot U-Boot falls back to. RAUC marks it bad before
        writing anything: that fails and misc stays as it was.
        install-on-trial, made by hand, lets the next one through, once; a
        slot marked good removes one left behind."""
        self.boot()
        self.install("b")
        self.assertEqual(self.boot(), "b")
        before = (misc_slots(self.misc), self.state())
        r = self.try_rauc("set-state", "a", "bad")
        self.assertEqual(r.returncode, 1, r.stderr)
        self.assertIn("slot b is on trial and slot a is the one to go back to: not marked bad", r.stderr)
        self.assertEqual((misc_slots(self.misc), self.state()), before)
        open(os.path.join(self.dir, "install-on-trial"), "w").close()
        self.rauc("set-state", "a", "bad")
        self.assertFalse(os.path.exists(os.path.join(self.dir, "install-on-trial")))
        self.assertEqual(misc_slots(self.misc)[0][1:3], (0, 0))
        open(os.path.join(self.dir, "install-on-trial"), "w").close()
        self.rauc("set-state", "b", "good")
        self.assertFalse(os.path.exists(os.path.join(self.dir, "install-on-trial")))

    def test_each_change_is_written_whole_with_its_copy(self):
        self.boot()
        for args in (("set-state", "a", "good"), ("set-state", "b", "bad"), ("set-primary", "b")):
            self.rauc(*args)
            with open(os.path.join(self.dir, "boot")) as f:
                self.assertIn("\nmd5=", f.read())
        self.assertEqual(self.state(), "slot=b\ngood=a\ntries=6\nbooted=a\n")

    def test_a_damaged_state_reads_its_copy(self):
        """After set-primary raised b, bootloader_control no longer tells the
        slot running: with boot empty it comes from the copy, with both
        damaged from the dm-verity device open."""
        self.boot()
        self.rauc("set-primary", "b")
        with open(os.path.join(self.dir, "boot"), "w"):
            pass
        self.assertEqual((self.rauc("get-current"), self.rauc("get-primary")), ("a", "b"))
        with open(os.path.join(self.dir, "boot"), "w") as f:
            f.write("slot=b\ngood=a\ntries=6\nbooted=b\nmd5=0\n")
        with open(os.path.join(self.dir, "boot.bak"), "w") as f:
            f.write("slot=b\ngo")
        open(os.path.join(self.devs, "root_a"), "w").close()
        self.assertEqual(self.rauc("get-current"), "a")
        self.rauc("set-state", "a", "good")
        self.assertEqual(self.state(), "slot=b\ngood=a\ntries=6\nbooted=a\n")


@unittest.skipUnless(shutil.which(os.environ.get("CC", "cc")), "no C compiler")
class BootctlInit(unittest.TestCase):
    """phone-initramfs where U-Boot keeps the slot: the board's
    partitions.conf names phone-bootctl (slot-abl's parts_conf), and
    slot-init's code for the bootloader's slots (AblGivesUp's) runs over
    it: the slot started is androidboot.slot_suffix's; the good slot that
    fails verification is given up for the other, which U-Boot starts next
    and whose start records the fallback; with nowhere to turn, rescue mode;
    the slot kario_boot refused (marked unbootable) is recorded so too."""

    ROOT = AblGivesUp.ROOT
    BOOT_IDS = AblGivesUp.BOOT_IDS
    TOOL = "phone-bootctl"
    start = AblGivesUp.start
    started = AblGivesUp.started

    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.mkdtemp()
        cls.exe = build_bootctl(cls.tmp)

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.tmp)

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)
        self.sys, self.dev, self.bin, self.etc, self.keep = (os.path.join(self.dir, d) for d in ("sys", "dev", "bin", "etc", "keep"))
        for d in (self.dev, self.bin, self.etc, self.keep):
            os.makedirs(d)
        self.ops, self.kmsg = os.path.join(self.dir, "ops"), os.path.join(self.dir, "kmsg")
        self.cmdline = os.path.join(self.dir, "cmdline")
        with open(os.path.join(self.etc, "rootfs.verity"), "wb") as f:
            f.write(descriptor(self.ROOT))
        with open(os.path.join(self.etc, "rootfs.verity.sig"), "wb") as f:
            f.write(random.Random(1).randbytes(1200))
        with open(os.path.join(self.etc, "partitions.conf"), "w") as f:
            f.write(sku.partitions_conf(self.board()))
        for devname, partname in (("vda1", "boot_a"), ("vda2", "boot_b"), ("vda5", "misc"), ("dm-0", None),
                                  ("dm-1", None), ("vda9", "userdata")):
            d = os.path.join(self.sys, "class", "block", devname)
            os.makedirs(d)
            with open(os.path.join(d, "uevent"), "w") as f:
                f.write(f"MAJOR=252\nMINOR=1\nDEVNAME={devname}\n" + (f"DEVTYPE=partition\nPARTNAME={partname}\n" if partname else ""))
            open(os.path.join(self.dev, devname), "wb").close()
        # The root slots: logical partitions of super, as slot-super maps them.
        for n, s in enumerate("ab"):
            os.makedirs(os.path.join(self.sys, "class", "block", f"dm-{n}", "dm"))
            with open(os.path.join(self.sys, "class", "block", f"dm-{n}", "dm", "name"), "w") as f:
                f.write(f"system_{s}\n")
        self.misc = os.path.join(self.dev, "vda5")
        for s in "ab":
            with open(os.path.join(self.dev, {"a": "vda1", "b": "vda2"}[s]), "wb") as f:
                f.write(boot_image(descriptor(self.ROOT)))
        for name, body in {"sleep": "", "sync": "", "reboot": f'echo "reboot $*" >> {self.ops}\n',
                           "poweroff": f'echo "poweroff $*" >> {self.ops}\n', "sh": f'echo "a shell" >> {self.ops}\n',
                           "phone-rescue": f'echo "phone-rescue $*" >> {self.ops}\ncase " $* " in *" main "*) echo poweroff ;; esac\n',
                           "phone-bootctl": f'echo "phone-bootctl $*" >> {self.ops}\n'
                                            f'exec {self.exe} --misc {self.misc} --cmdline {self.cmdline} "$@"\n'}.items():
            with open(os.path.join(self.bin, name), "w") as f:
                f.write("#!/bin/sh\n" + body)
            os.chmod(os.path.join(self.bin, name), 0o755)

    @staticmethod
    def board():
        """The emulator's U-Boot disk (qemu-uboot.py) with U-Boot keeping the slot."""
        b = qemu_uboot.board()
        return dict(b, partitions={**b["partitions"], "slots": "bootctl"})

    def boot(self, digest="5d" * 32):
        """U-Boot starting the slot misc names, with the words kario_boot
        gives: the vbmeta digest it verified (digest), none for fastboot
        boot."""
        slot = uboot(self.misc)
        with open(self.cmdline, "w") as f:
            f.write(f"console=ttyAMA0 androidboot.slot_suffix=_{slot} androidboot.verifiedbootstate=green"
                    + (f" androidboot.vbmeta.digest={digest}" if digest else "") + "\n")
        return slot

    def test_parts_conf(self):
        sh = (f'. "{FILES}/slot-abl"; parts_conf "$1"; echo "$slots|$slotctl|$root_part|$data_part|$state_part"')
        for board, want in ((self.board(), "bootctl|phone-bootctl|system|userdata|state\n"),
                            (sku.load("boards", "oneplus-fajita"), "abl|phone-abslot|system|userdata|\n"),
                            (sku.load("boards", "qemuarm64"), "state||rootfs|data|state\n")):
            conf = os.path.join(self.dir, "partitions.conf")
            with open(conf, "w") as f:
                f.write(sku.partitions_conf(board))
            self.assertEqual(subprocess.run(["sh", "-c", sh, "sh", conf], capture_output=True, text=True).stdout, want)
        self.assertEqual(subprocess.run(["sh", "-c", sh, "sh", os.path.join(self.dir, "none")], capture_output=True,
                                        text=True).stdout, "state||rootfs|data|state\n")

    def test_the_good_slot_failing_is_given_up_for_the_other(self):
        for bad, other in (("a", "b"), ("b", "a")):
            # The good slot, made active after the other; the other good too.
            misc_image(self.misc, control([(15, 1, 1), (14, 1, 1)] if bad == "a" else [(14, 1, 1), (15, 1, 1)]))
            self.assertEqual(self.boot(), bad)
            ops, log = self.start()
            self.assertIn(f"slot {bad}, marked successful, failed verification: marked unbootable, slot {other} made active "
                          "for the bootloader to start", log)
            self.assertEqual(ops, [f"open_slot {bad} {self.dev}/dm-{'ab'.index(bad)}", f"phone-bootctl set-active {other}",
                                   f"phone-bootctl mark-unbootable {bad}", "reboot -f", "a shell"])
            # U-Boot starts the other, still successful (AOSP's set-active), at every start.
            self.assertEqual([self.boot() for _ in range(3)], [other] * 3)
            want = {bad: (14, 0, 0, 0), other: (15, 6, 1, 0)}
            self.assertEqual(misc_slots(self.misc), [want["a"], want["b"]])

    def test_started_with_fastboot_boot_writes_nothing(self):
        """This very boot image started with fastboot boot (unlocked): U-Boot
        verified no vbmeta and gives no digest, so the refusal says nothing
        of the slot, and misc is left as it is."""
        self.assertIn("avb=bootloader\n", sku.partitions_conf(self.board()))
        misc_image(self.misc, control([(15, 7, 1), (14, 7, 1)]))
        self.assertEqual(self.boot(digest=None), "a")
        with open(self.misc, "rb") as f:
            before = f.read()
        ops, log = self.start()
        self.assertEqual(ops, [f"open_slot a {self.dev}/dm-0", "reboot -f", "a shell"], log)
        self.assertIn("slot a, marked successful: the bootloader verified no vbmeta (started with fastboot boot?), "
                      "the slots left as they are", log)
        with open(self.misc, "rb") as f:
            self.assertEqual(f.read(), before)
        self.assertEqual([self.boot() for _ in range(3)], ["a"] * 3)

    def test_nowhere_to_turn(self):
        """The other slot is not good (an install cut short, or on trial):
        U-Boot would start this one at every start: rescue mode instead of
        the reboot, misc left as it is."""
        for b in ((14, 0, 0), (14, 5, 0)):
            misc_image(self.misc, control([(15, 1, 1), b]))
            self.assertEqual(self.boot(), "a")
            with open(self.misc, "rb") as f:
                before = f.read()
            ops, log = self.start()
            self.assertEqual(ops[1:], ["phone-rescue ui -idle 10m main nowhere ", "phone-rescue ui busy poweroff", "poweroff -f"], log)
            self.assertIn("slot a, marked successful, failed verification; slot b is not marked successful: nowhere to turn", log)
            with open(self.misc, "rb") as f:
                self.assertEqual(f.read(), before)

    def test_the_slot_given_up_is_told_at_the_others_start(self):
        """Given up by the initramfs, or refused by kario_boot (which marks it
        unbootable and resets into the other): the other's start records the
        fallback for the Shell, and writes the boot state from
        phone-bootctl."""
        for refused_by in ("initramfs", "kario_boot"):
            shutil.rmtree(self.keep)
            os.makedirs(self.keep)
            misc_image(self.misc, control([(15, 1, 1), (14, 1, 1)]))
            self.assertEqual(self.boot(), "a")
            self.started(self.BOOT_IDS[0])
            self.assertEqual(self.keep_file("boot"), whole("slot=a\ngood=a\ntries=0\nbooted=a\n"))
            if refused_by == "initramfs":
                self.start()
            else:
                slots = misc_slots(self.misc)
                misc_image(self.misc, control([(15, 0, 0), slots[1]]))
            self.assertEqual(self.boot(), "b")
            log = self.started(self.BOOT_IDS[1])
            self.assertIn("slot a, the good one, was given up when it failed verification: slot b started instead", log)
            self.assertEqual(self.keep_file("fallback"), f"from=a\nto=b\nboot={self.BOOT_IDS[1]}\n")
            self.assertEqual(self.keep_file("boot"), whole("slot=b\ngood=b\ntries=0\nbooted=b\n"))
            self.assertEqual(self.keep_file("rootfs_b.verity"), descriptor(self.ROOT).decode())

    def keep_file(self, name):
        with open(os.path.join(self.keep, name)) as f:
            return f.read()


if __name__ == "__main__":
    unittest.main()
