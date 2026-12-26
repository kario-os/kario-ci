"""phone-initramfs' check of a slot's vbmeta image (slot-avb,
43-phone-partitions.md §7.1), through slot-init's own open_slot and
open_state_slot: the descriptor's CMS signature checked by openssl against
the update CA, the vbmeta image by phone-avb (built from cmd/phone-avb)
against Kario's AVB key, both from yocto/ota-keys.sh; the vbmeta images
made by the build's yocto/meta-phone/files/phone-avb.py with the vendored
avbtool. veritysetup and mount are stand-ins that log what they are asked.
The functions are slot-init's text with the initramfs' absolute paths
under a test directory, and -e for -b (the test's partitions are files).

A slot is opened only when its vbmeta checks out: signed with the AVB key,
its rollback index not below the stored minimum, its root's hashtree
descriptor the slot's verity descriptor; a slot without one only while no
minimum is stored. The good slot raises the minimum.

Where the bootloader keeps the slot and verifies it (avb=bootloader in
partitions.conf, 43-phone-partitions.md §8.8.1) the slot's vbmeta and
vbmeta_system partitions are the pair the bootloader verified: signed with
the two AVB keys, chained, their digest the command line's
androidboot.vbmeta.digest, vouching for the root's descriptor; no minimum
is kept."""
import hashlib
import os
import shutil
import subprocess
import sys
import tempfile
import unittest

FW = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
FILES = os.path.join(FW, "yocto", "meta-phone", "recipes-phone", "phone-ota", "files")
BUILD = os.path.join(FW, "yocto", "meta-phone", "files", "phone-avb.py")
AVBTOOL = os.path.join(FW, "yocto", "meta-phone", "recipes-devtools", "avbtool", "files", "avbtool.py")
BLOCK = 4096


def tree(data, salt):
    level = [hashlib.sha256(salt + data[i:i + BLOCK]).digest() for i in range(0, len(data), BLOCK)]
    out = []
    while True:
        blocks = [b"".join(level[i:i + 128]).ljust(BLOCK, b"\0") for i in range(0, len(level), 128)]
        out.insert(0, b"".join(blocks))
        if len(blocks) == 1:
            return b"".join(out), hashlib.sha256(salt + blocks[0]).digest()
        level = [hashlib.sha256(salt + b).digest() for b in blocks]


@unittest.skipUnless(shutil.which("go") and shutil.which("openssl"), "needs go and openssl")
class SlotAvb(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.top = tempfile.mkdtemp()
        cls.keys = os.path.join(cls.top, "keys")
        subprocess.run(["sh", os.path.join(FW, "yocto", "ota-keys.sh"), cls.keys], check=True, stdout=subprocess.DEVNULL)
        subprocess.run(["openssl", "genrsa", "-out", os.path.join(cls.keys, "other-avb.key.pem"), "4096"],
                       check=True, capture_output=True)
        subprocess.run(["openssl", "rsa", "-in", os.path.join(cls.keys, "other-avb.key.pem"), "-pubout",
                        "-out", os.path.join(cls.keys, "other-avb.pub.pem")], check=True, capture_output=True)
        cls.bin = os.path.join(cls.top, "bin")
        os.makedirs(cls.bin)
        subprocess.run(["go", "build", "-o", cls.bin, "./cmd/phone-avb"], cwd=FW, check=True)
        for name in ("veritysetup", "mount"):
            with open(os.path.join(cls.bin, name), "w") as f:
                f.write(f'#!/bin/sh\necho "{name} $*" >> "$CALLS"\n')
            os.chmod(os.path.join(cls.bin, name), 0o755)
        # Two builds' slot images, each with its signed verity descriptor.
        cls.slots = {}
        for build in ("this", "another"):
            d = os.path.join(cls.top, build)
            os.makedirs(d)
            data = os.urandom(150 * BLOCK)
            salt = os.urandom(32)
            t, root = tree(data, salt)
            img = os.path.join(d, "phone-image.ext4.verity")
            with open(img, "wb") as f:
                f.write(data + t)
            with open(img + ".desc", "w") as f:
                f.write(f"data_blocks=150\nhash_offset={150 * BLOCK}\nsalt={salt.hex()}\nroot_hash={root.hex()}\n")
            subprocess.run(["openssl", "cms", "-sign", "-binary", "-nosmimecap", "-md", "sha256", "-in", img + ".desc",
                            "-outform", "DER", "-out", img + ".desc.sig", "-signer", os.path.join(cls.keys, "dev.cert.pem"),
                            "-inkey", os.path.join(cls.keys, "dev.key.pem")], check=True)
            cls.slots[build] = (img, root.hex())
        cls.vbmetas = {}

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.top)

    @classmethod
    def vbmeta(cls, build="this", index=7002, key="avb"):
        """The build's vbmeta image, as phone-avb.bbclass makes it."""
        name = (build, index, key)
        if name not in cls.vbmetas:
            out = os.path.join(cls.top, f"{build}-{index}-{key}.vbmeta")
            subprocess.run([sys.executable, BUILD, "vbmeta", "--avbtool", AVBTOOL, "--key", os.path.join(cls.keys, f"{key}.key.pem"),
                            "--rollback-index", str(index), "--slot", cls.slots[build][0], "--work", out + ".work", "--out", out],
                           check=True, capture_output=True)
            cls.vbmetas[name] = out
        return cls.vbmetas[name]

    @classmethod
    def chained(cls, build="this", index=7002, system_key="avb-system"):
        """The build's chained vbmeta and vbmeta_system, as phone-avb.bbclass
        makes them on a board with a vbmeta_system, and their digest."""
        name = (build, index, system_key, "chained")
        if name not in cls.vbmetas:
            d = os.path.join(cls.top, f"{build}-{index}-{system_key}")
            os.makedirs(d)
            vb, system = os.path.join(d, "vbmeta.img"), os.path.join(d, "vbmeta_system.img")
            subprocess.run([sys.executable, BUILD, "vbmeta", "--avbtool", AVBTOOL, "--key", os.path.join(cls.keys, "avb.key.pem"),
                            "--system-key", os.path.join(cls.keys, f"{system_key}.key.pem"), "--system-out", system,
                            "--rollback-index", str(index), "--slot", cls.slots[build][0], "--work", d + ".work", "--out", vb],
                           check=True, capture_output=True)
            digest = subprocess.run([sys.executable, AVBTOOL, "calculate_vbmeta_digest", "--image", vb, "--hash_algorithm", "sha256"],
                                    check=True, capture_output=True, text=True).stdout.strip()
            cls.vbmetas[name] = (vb, system, digest)
        return cls.vbmetas[name]

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)
        for d in ("state", "etc/phone", "dev/mapper", "parts", "proc"):
            os.makedirs(os.path.join(self.dir, d))
        shutil.copy(os.path.join(self.keys, "ca.cert.pem"), os.path.join(self.dir, "etc/phone/update-ca.pem"))
        shutil.copy(os.path.join(self.keys, "avb.pub.pem"), os.path.join(self.dir, "etc/phone/avb.pub.pem"))
        shutil.copy(os.path.join(self.keys, "avb-system.pub.pem"), os.path.join(self.dir, "etc/phone/avb-system.pub.pem"))
        self.calls = os.path.join(self.dir, "calls")
        self.boot_state("a", "a")
        self.conf("slots=state\n")
        self.cmdline("")

    def at(self, path):
        return os.path.join(self.dir, path)

    def boot_state(self, slot, good):
        with open(self.at("state/boot"), "w") as f:
            f.write(f"slot={slot}\ngood={good}\ntries=0\nbooted={slot}\n")

    def install(self, slot, build="this", vbmeta=None):
        """Slot <slot> holds <build>'s image, its descriptor and vbmeta (a
        path, or None for none) in the state partition."""
        img, _ = self.slots[build]
        shutil.copy(img, self.at(f"parts/rootfs_{slot}"))
        shutil.copy(img + ".desc", self.at(f"state/rootfs_{slot}.verity"))
        shutil.copy(img + ".desc.sig", self.at(f"state/rootfs_{slot}.verity.sig"))
        target = self.at(f"state/vbmeta_{slot}.img")
        if vbmeta:
            shutil.copy(vbmeta, target)
        elif os.path.exists(target):
            os.remove(target)

    def conf(self, text):
        with open(self.at("etc/phone/partitions.conf"), "w") as f:
            f.write(text)

    def cmdline(self, words):
        with open(self.at("proc/cmdline"), "w") as f:
            f.write(f"console=ttyMSM0 {words}\n")

    def install_pair(self, slot, pair, build="this"):
        """Slot <slot> holds <build>'s root, the bootloader's descriptor
        for it, and the vbmeta pair (vbmeta, vbmeta_system; None for a
        partition the disk lacks) in its partitions."""
        img, _ = self.slots[build]
        shutil.copy(img, self.at(f"parts/rootfs_{slot}"))
        shutil.copy(img + ".desc", self.at("etc/phone/rootfs.verity"))
        shutil.copy(img + ".desc.sig", self.at("etc/phone/rootfs.verity.sig"))
        for name, src in zip(("vbmeta", "vbmeta_system"), pair):
            if src:
                # The partition goes on past the image.
                with open(src, "rb") as f, open(self.at(f"parts/{name}_{slot}"), "wb") as out:
                    out.write(f.read().ljust(64 << 10, b"\0"))

    def bootloader_slot(self, slot):
        return self.open(f'avb_conf "{self.at("etc/phone/partitions.conf")}"\n'
                         f'open_slot {slot} "{self.at("parts")}/rootfs_{slot}" "{self.at("etc/phone")}/rootfs.verity"')

    def initramfs(self, text):
        for path in ("/state/", "/etc/phone/", "/dev/mapper/", "/dev/kmsg", "/proc/cmdline"):
            text = text.replace(path, self.at(path.lstrip("/")))
        return text.replace('[ ! -b "$dev" ]', '[ ! -e "$dev" ]')

    def open(self, call):
        """call run after slot-init's open_slot and open_state_slot are
        defined; its exit status, what it logged, what it ran."""
        with open(os.path.join(FILES, "slot-init")) as f:
            init = f.read()
        funcs = init[init.index("# open_slot <slot>"):init.index(". /usr/lib/phone/slot-abl")]
        with open(os.path.join(FILES, "slot-avb")) as f:
            avb = f.read()
        with open(os.path.join(FILES, "slot-abl")) as f:
            abl = f.read()
        conf_name = abl[abl.index("conf_name() {"):]
        conf_name = conf_name[:conf_name.index("\n}\n") + 3]
        script = (f'log() {{ echo "log: $*"; }}\nroot_part=rootfs\npart() {{ [ -e "{self.at("parts")}/$1" ] && echo "{self.at("parts")}/$1"; }}\n'
                  + conf_name + self.initramfs(avb) + self.initramfs(funcs) + call + "\n")
        env = {"PATH": self.bin + os.pathsep + os.environ["PATH"], "CALLS": self.calls}
        r = subprocess.run(["sh", "-c", script], capture_output=True, text=True, env=env)
        calls = []
        if os.path.exists(self.calls):
            with open(self.calls) as f:
                calls = f.read().splitlines()
            os.remove(self.calls)
        return r.returncode, r.stdout + r.stderr, calls

    def assertOpened(self, slot, result, build="this"):
        rc, out, calls = result
        self.assertEqual(rc, 0, out)
        self.assertIn(f"log: slot {slot} ({self.at('parts')}/rootfs_{slot}, verified)", out)
        self.assertTrue(calls and calls[0].startswith("veritysetup open ") and calls[0].endswith(" " + self.slots[build][1]), calls)

    def assertRefused(self, slot, result, why):
        rc, out, calls = result
        self.assertEqual(rc, 1, out)
        self.assertRegex(out, f"log: slot {slot}: .*{why}")
        self.assertEqual(calls, [], "the slot was mapped")

    def stored(self):
        path = self.at("state/rollback_index")
        if not os.path.exists(path):
            return None
        with open(path) as f:
            return f.read()

    def test_a_good_vbmeta_opens_the_slot(self):
        self.install("a", vbmeta=self.vbmeta())
        self.boot_state("a", "b")
        r = self.open("open_state_slot a")
        self.assertOpened("a", r)
        self.assertIn("log: slot a: vbmeta signed with Kario's AVB key, rollback index 7002 (stored minimum 0), rootfs as its verity descriptor", r[1])
        self.assertIsNone(self.stored(), "a slot not yet good raised the minimum")

    def test_a_changed_vbmeta_is_refused(self):
        for at, why in ((119, "hash does not match"), (-200, "")):
            vb = self.at("changed.vbmeta")
            shutil.copy(self.vbmeta(), vb)
            with open(vb, "r+b") as f:
                n = f.seek(0, 2)
                # The rollback index in the header; a byte of the padding
                # after the image changes nothing.
                f.seek(at % n)
                b = f.read(1)
                f.seek(at % n)
                f.write(bytes([b[0] ^ 1]))
            self.install("a", vbmeta=vb)
            if why:
                self.assertRefused("a", self.open("open_state_slot a"), why)
            else:
                self.assertOpened("a", self.open("open_state_slot a"))
        # Its descriptors changed and hashed again: only the signature is left.
        vb = self.at("rehashed.vbmeta")
        with open(self.vbmeta(), "rb") as f:
            b = bytearray(f.read())
        auth = int.from_bytes(b[12:20], "big")
        b[112:120] = (9999).to_bytes(8, "big")
        b[256:256 + 32] = hashlib.sha256(bytes(b[:256]) + bytes(b[256 + auth:256 + auth + int.from_bytes(b[20:28], "big")])).digest()
        with open(vb, "wb") as f:
            f.write(b)
        self.install("a", vbmeta=vb)
        self.assertRefused("a", self.open("open_state_slot a"), "the signature does not check out")

    def test_a_vbmeta_signed_with_another_key_is_refused(self):
        self.install("a", vbmeta=self.vbmeta(key="other-avb"))
        self.assertRefused("a", self.open("open_state_slot a"), "signed with another key")

    def test_a_vbmeta_of_another_build_is_refused(self):
        # This build's slot and descriptor, another build's vbmeta: each
        # signed, not of one slot.
        self.install("a", vbmeta=self.vbmeta("another"))
        self.assertRefused("a", self.open("open_state_slot a"), "not the slot's verity descriptor")

    def test_a_rolled_back_slot_is_refused(self):
        with open(self.at("state/rollback_index"), "w") as f:
            f.write("rollback_index=7002\n")
        self.install("b", vbmeta=self.vbmeta(index=7001))
        self.assertRefused("b", self.open("open_state_slot b"), "rollback index 7001, below the stored minimum 7002")
        self.install("b", vbmeta=self.vbmeta(index=7002))
        self.assertOpened("b", self.open("open_state_slot b"))
        # Without a vbmeta image the slot could be any signed one, an old one too.
        self.install("b", vbmeta=None)
        self.assertRefused("b", self.open("open_state_slot b"), "no vbmeta image, and the stored minimum rollback index is 7002")
        with open(self.at("state/rollback_index"), "w") as f:
            f.write("rollback_index=seven\n")
        self.install("b", vbmeta=self.vbmeta())
        self.assertRefused("b", self.open("open_state_slot b"), "not one line rollback_index")

    def test_a_slot_from_before_vbmeta_images(self):
        self.install("a", vbmeta=None)
        r = self.open("open_state_slot a")
        self.assertOpened("a", r)
        self.assertIn("the verity descriptor alone", r[1])

    def test_the_good_slot_raises_the_minimum(self):
        self.install("a", vbmeta=self.vbmeta(index=7002))
        self.install("b", vbmeta=self.vbmeta(index=7003))
        self.boot_state("b", "a")
        self.assertOpened("b", self.open("open_state_slot b"))
        self.assertIsNone(self.stored(), "the slot on trial raised the minimum")
        self.boot_state("b", "b")
        r = self.open("open_state_slot b")
        self.assertOpened("b", r)
        self.assertIn("the stored minimum is now 7003", r[1])
        self.assertEqual(self.stored(), "rollback_index=7003\n")
        # The slot before it, an older release, is refused from then on.
        self.assertRefused("a", self.open("open_state_slot a"), "below the stored minimum 7003")

    def test_the_descriptor_is_checked_first(self):
        self.install("a", vbmeta=self.vbmeta())
        shutil.copy(self.slots["another"][0] + ".desc.sig", self.at("state/rootfs_a.verity.sig"))
        self.assertRefused("a", self.open("open_state_slot a"), "the verity descriptor's signature does not check out")

    def test_the_bootloaders_slot_has_no_vbmeta_here(self):
        # slots=abl: the descriptor from the boot image, no vbmeta argument;
        # what the state partition holds is not read.
        self.install("a", vbmeta=self.vbmeta(key="other-avb"))
        self.assertOpened("a", self.open(f'open_slot a "{self.at("parts")}/rootfs_a" "{self.at("state")}/rootfs_a.verity"'))
        # Nor the vbmeta partitions where the bootloader verifies none (the
        # 6T: avb=initramfs, nothing in partitions.conf).
        vb, system, _ = self.chained(system_key="other-avb")
        self.install_pair("a", (vb, system))
        self.conf("slots=abl\nroot=rootfs\nvbmeta=vbmeta\nvbmeta_system=vbmeta_system\n")
        self.assertOpened("a", self.bootloader_slot("a"))

    # A board whose bootloader verifies the slot (the reference phones).
    CHAINED = "slots=abl\nroot=rootfs\ndata=userdata\nstate=state\nsuper=super\navb=bootloader\nvbmeta=vbmeta\nvbmeta_system=vbmeta_system\n"

    def test_the_chain_the_bootloader_verified_opens_the_slot(self):
        vb, system, digest = self.chained()
        self.install_pair("b", (vb, system))
        self.conf(self.CHAINED)
        # The bootloader's words come after the boot image's own.
        self.cmdline(f"androidboot.vbmeta.digest={'0' * 64} androidboot.slot_suffix=_b androidboot.verifiedbootstate=green "
                     f"androidboot.vbmeta.digest={digest}")
        r = self.bootloader_slot("b")
        self.assertOpened("b", r)
        self.assertIn("log: slot b: vbmeta signed with Kario's AVB key, rollback index 7002, vbmeta_system with Kario's system "
                      "AVB key, rollback index 7002, rootfs as its verity descriptor, the vbmeta digest the bootloader verified", r[1])
        # No minimum of its own: an older pair the bootloader verified opens,
        # whatever the state partition holds, and nothing is written there.
        with open(self.at("state/rollback_index"), "w") as f:
            f.write("rollback_index=9999\n")
        vb, system, digest = self.chained(index=7001)
        self.install_pair("b", (vb, system))
        self.cmdline(f"androidboot.vbmeta.digest={digest}")
        self.assertOpened("b", self.bootloader_slot("b"))
        self.assertEqual(self.stored(), "rollback_index=9999\n")

    def test_a_chain_the_bootloader_did_not_verify_is_refused(self):
        vb, system, digest = self.chained()
        self.conf(self.CHAINED)
        self.cmdline(f"androidboot.vbmeta.digest={digest}")
        old_vb, old_system, old_digest = self.chained(index=7001)
        other_vb, other_system, other_digest = self.chained(system_key="other-avb")
        mine_vb, mine_system, mine_digest = self.chained("another")
        tampered = self.at("tampered.img")
        with open(system, "rb") as f:
            b = bytearray(f.read())
        b[256 + int.from_bytes(b[12:20], "big") + 100] ^= 1
        with open(tampered, "wb") as f:
            f.write(b)
        for pair, words, why in (
                ((vb, system), "", "the bootloader gave no vbmeta digest"),
                ((vb, system), f"androidboot.vbmeta.digest={old_digest}", "is not the one the bootloader verified"),
                ((old_vb, old_system), None, "is not the one the bootloader verified"),
                ((vb, old_system), None, "is not the one the bootloader verified"),
                ((vb, tampered), None, "vbmeta_system: its hash does not match"),
                ((other_vb, other_system), f"androidboot.vbmeta.digest={other_digest}", "names another key than Kario's system AVB key"),
                ((vb, None), None, "no partition vbmeta_system_a for the vbmeta_system the bootloader verified"),
                ((None, system), None, "no partition vbmeta_a for the vbmeta the bootloader verified"),
        ):
            with self.subTest(why=why, words=words):
                for name in ("vbmeta_a", "vbmeta_system_a"):
                    if os.path.exists(self.at(f"parts/{name}")):
                        os.remove(self.at(f"parts/{name}"))
                self.install_pair("a", pair)
                self.cmdline(f"androidboot.vbmeta.digest={digest}" if words is None else words)
                self.assertRefused("a", self.bootloader_slot("a"), why)
        # Another build's pair, its digest the bootloader's: it vouches for
        # another root than the one in the boot image.
        self.install_pair("a", (mine_vb, mine_system))
        self.cmdline(f"androidboot.vbmeta.digest={mine_digest}")
        self.assertRefused("a", self.bootloader_slot("a"), "vbmeta_system: the hashtree descriptor of rootfs is not the slot's verity descriptor")

    def test_the_bootloaders_disk_with_state_slots_reads_the_state(self):
        # A disk whose slots the initramfs keeps (slots=state) on a board
        # whose bootloader checks vbmeta too (avb=bootloader; the
        # emulator's U-Boot disk keeps its slots in misc now, slots=bootctl):
        # the initramfs chooses the root slot and checks the state
        # partition's vbmeta, as on the emulator's A/B disk.
        self.conf("slots=state\nroot=rootfs\navb=bootloader\nvbmeta=vbmeta\n")
        self.install("a", vbmeta=self.vbmeta())
        r = self.open(f'avb_conf "{self.at("etc/phone/partitions.conf")}"\nopen_state_slot a')
        self.assertOpened("a", r)
        self.assertIn("log: slot a: vbmeta signed with Kario's AVB key, rollback index 7002 (stored minimum 0)", r[1])


if __name__ == "__main__":
    unittest.main()
