#!/usr/bin/env python3
"""Test files/phone-avb.py (phone-avb.bbclass's vbmeta image) without
bitbake, with the vendored avbtool (recipes-devtools/avbtool) and the
development AVB key yocto/ota-keys.sh makes.

A slot image is made as phone-verity makes one: the data, then its
dm-verity hash tree (veritysetup format 1, salted SHA-256, 4 KiB blocks,
the top level first), and its verity descriptor beside it; a boot image is
any bytes. The vbmeta image must pass avbtool verify_image against both,
carry the release's rollback index and the verity descriptor's root hash,
signed with the AVB key; a slot whose tree was changed, a descriptor of
another build or with another salt, and a missing key must fail the build.
The chained pair (a board with vbmeta_system, 43-phone-partitions.md
§8.8.1): vbmeta chains to vbmeta_system with the system key at location
1, vbmeta_system holds the root's hashtree descriptor, each passes
verify_image with its own key; a system key that is missing or not the
initramfs's must fail the build.

The key in a PKCS#11 token is played by an openssl first on PATH that
answers OpenSSL's pkcs11 provider calls with the development key from a
directory outside the build (SoftHSM2 is not on the build host): the
image must be the one the key file signs, byte for byte, a wrong PIN and
a key phone-initramfs does not trust must fail the build.

    avb-test.py
"""
import hashlib
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPT = os.path.join(HERE, "meta-phone", "files", "phone-avb.py")
AVBTOOL = os.path.join(HERE, "meta-phone", "recipes-devtools", "avbtool", "files", "avbtool.py")
BLOCK = 4096
HASHES = BLOCK // 32
PIN = "4321"
# The token: public objects read without the PIN, the private key's use
# only with it, as a token does.
FAKE_OPENSSL = r'''#!/usr/bin/env python3
import os, subprocess, sys
a, real, tok = sys.argv[1:], os.environ["FAKE_TOKEN_OPENSSL"], os.environ["FAKE_TOKEN"]
if "-provider" not in a:
    os.execv(real, [real] + a)
def opt(name):
    return a[a.index(name) + 1]
if os.environ.get("PKCS11_PROVIDER_MODULE") != os.path.join(tok, "module.so"):
    sys.exit("pkcs11-provider: no PKCS#11 module")
path, _, query = opt("-inkey" if a[0] == "pkeyutl" else "-in").partition("?")
attrs = dict(p.split("=", 1) for p in path[len("pkcs11:"):].split(";"))
pin = dict(q.split("=", 1) for q in query.split("&") if q).get("pin-source", "")
if attrs.get("token") != "kario" or attrs.get("object") not in ("avb", "avb-system"):
    sys.exit("pkcs11-provider: no such object")
key = os.path.join(tok, attrs["object"] + ".key.pem")
if a[0] == "pkey" and attrs.get("type") == "public" and "-pubout" in a:
    cmd = [real, "rsa", "-in", key, "-pubout", "-out", opt("-out")]
elif a[0] == "pkeyutl" and "-sign" in a and attrs.get("type") == "private" and opt("-pkeyopt") == "rsa_padding_mode:none":
    if not pin.startswith("file:") or open(pin[5:]).read().strip() != "''' + PIN + r'''":
        sys.exit("pkcs11-provider: C_Login: CKR_PIN_INCORRECT")
    cmd = [real, "rsautl", "-sign", "-raw", "-inkey", key, "-in", opt("-in"), "-out", opt("-out")]
else:
    sys.exit(f"pkcs11-provider: not what phone-avb asks for: {a}")
with open(os.path.join(tok, "log"), "a") as f:
    f.write(a[0] + "\n")
os.execv(real, cmd)
'''


def tree(data, salt):
    """The hash tree after the data and the root hash."""
    level = [hashlib.sha256(salt + data[i:i + BLOCK]).digest() for i in range(0, len(data), BLOCK)]
    out = []
    while True:
        blocks = [b"".join(level[i:i + HASHES]).ljust(BLOCK, b"\0") for i in range(0, len(level), HASHES)]
        out.insert(0, b"".join(blocks))
        if len(blocks) == 1:
            return b"".join(out), hashlib.sha256(salt + blocks[0]).digest()
        level = [hashlib.sha256(salt + b).digest() for b in blocks]


def flip(path, at):
    """Changes the byte at `at` of the file, whatever it was: a constant
    written over random data is already there one time in 256."""
    with open(path, "r+b") as f:
        f.seek(at)
        b = f.read(1)[0]
        f.seek(at)
        f.write(bytes([b ^ 0xFF]))


class Vbmeta(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.keys = tempfile.mkdtemp()
        subprocess.run(["sh", os.path.join(HERE, "ota-keys.sh"), cls.keys], check=True, stdout=subprocess.DEVNULL)
        other = os.path.join(cls.keys, "other.key.pem")
        subprocess.run(["openssl", "genrsa", "-out", other, "4096"], check=True, capture_output=True)
        subprocess.run(["openssl", "rsa", "-in", other, "-pubout", "-out", os.path.join(cls.keys, "other.pub.pem")],
                       check=True, capture_output=True)

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.keys)

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir)
        self.slot = self.at("phone-image.ext4.verity")
        # Past one level of the tree: 300 blocks, some of them empty.
        data = os.urandom(200 * BLOCK) + bytes(100 * BLOCK)
        self.salt = os.urandom(32)
        t, self.root = tree(data, self.salt)
        with open(self.slot, "wb") as f:
            f.write(data + t)
        self.desc(self.salt, self.root)
        self.boot = self.at("phone-image.abboot")
        with open(self.boot, "wb") as f:
            f.write(os.urandom(3 * BLOCK + 123))

    def at(self, name):
        return os.path.join(self.dir, name)

    def desc(self, salt, root):
        with open(self.slot + ".desc", "w") as f:
            f.write(f"data_blocks=300\nhash_offset={300 * BLOCK}\nsalt={salt.hex()}\nroot_hash={root.hex()}\n")

    def vbmeta(self, *extra, key=None, index=7002, token=None):
        signer = ["--key", key or os.path.join(self.keys, "avb.key.pem")]
        if token:
            signer = ["--pkcs11-uri", token["uri"], "--pkcs11-module", os.path.join(token["dir"], "module.so")]
        return subprocess.run([sys.executable, SCRIPT, "vbmeta", "--avbtool", AVBTOOL, *signer,
                               "--rollback-index", str(index), "--slot", self.slot, "--work", self.at("work"),
                               "--out", self.at("phone-image.vbmeta"), *extra], capture_output=True, text=True,
                              env=token and token["env"])

    def token(self, pin=PIN):
        """The development key in a token, outside the build's directory."""
        tok = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, tok)
        shutil.copy(os.path.join(self.keys, "avb.key.pem"), tok)
        shutil.copy(os.path.join(self.keys, "avb-system.key.pem"), tok)
        os.makedirs(os.path.join(tok, "bin"))
        with open(os.path.join(tok, "bin", "openssl"), "w") as f:
            f.write(FAKE_OPENSSL)
        os.chmod(os.path.join(tok, "bin", "openssl"), 0o755)
        with open(os.path.join(tok, "pin"), "w") as f:
            f.write(pin + "\n")
        env = dict(os.environ, PATH=os.path.join(tok, "bin") + os.pathsep + os.environ["PATH"], FAKE_TOKEN=tok,
                   FAKE_TOKEN_OPENSSL=shutil.which("openssl"))
        return {"dir": tok, "env": env, "uri": f"pkcs11:token=kario;object=avb;type=private?pin-source=file:{tok}/pin"}

    def used(self, token):
        path = os.path.join(token["dir"], "log")
        if not os.path.exists(path):
            return []
        with open(path) as f:
            return f.read().split()

    def avbtool(self, *args):
        return subprocess.run([sys.executable, AVBTOOL, *args], capture_output=True, text=True)

    def test_vbmeta(self):
        r = self.vbmeta("--boot", self.boot)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertFalse(os.path.exists(self.at("work")))
        info = self.avbtool("info_image", "--image", self.at("phone-image.vbmeta")).stdout
        self.assertIn("Algorithm:                SHA256_RSA4096", info)
        self.assertIn("Rollback Index:           7002", info)
        self.assertRegex(info, rf"Partition Name:\s+rootfs\n\s+Salt:\s+{self.salt.hex()}\n\s+Root Digest:\s+{self.root.hex()}")
        self.assertRegex(info, r"Hash descriptor:\n\s+Image Size:\s+12411 bytes\n\s+Hash Algorithm:\s+sha256\n\s+Partition Name:\s+boot")
        self.assertEqual(os.path.getsize(self.at("phone-image.vbmeta")) % BLOCK, 0)
        # avbtool verify_image, as a bootloader would: the images beside the
        # vbmeta, the key's public half.
        check = self.at("check")
        os.makedirs(check)
        shutil.copy(self.at("phone-image.vbmeta"), os.path.join(check, "vbmeta.img"))
        shutil.copy(self.slot, os.path.join(check, "rootfs.img"))
        shutil.copy(self.boot, os.path.join(check, "boot.img"))
        r = self.avbtool("verify_image", "--image", os.path.join(check, "vbmeta.img"), "--key", os.path.join(self.keys, "avb.pub.pem"))
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn("rootfs: Successfully verified sha256 hashtree", r.stdout)
        self.assertIn("boot: Successfully verified sha256 hash", r.stdout)
        flip(os.path.join(check, "boot.img"), 100)
        r = self.avbtool("verify_image", "--image", os.path.join(check, "vbmeta.img"), "--key", os.path.join(self.keys, "avb.pub.pem"))
        self.assertNotEqual(r.returncode, 0)

    def test_the_board_root_name_and_no_boot_image(self):
        r = self.vbmeta("--root-name", "system")
        self.assertEqual(r.returncode, 0, r.stderr)
        info = self.avbtool("info_image", "--image", self.at("phone-image.vbmeta")).stdout
        self.assertIn("Partition Name:        system", info)
        self.assertNotIn("Hash descriptor:", info)

    def test_a_changed_tree_fails_the_build(self):
        flip(self.slot, 300 * BLOCK + 10)
        r = self.vbmeta()
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("hashtree of", r.stderr)

    def test_a_descriptor_of_another_build_fails_the_build(self):
        self.desc(self.salt, hashlib.sha256(b"another build").digest())
        r = self.vbmeta()
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("is not the verity descriptor's", r.stderr)
        self.desc(os.urandom(32), self.root)
        r = self.vbmeta()
        self.assertNotEqual(r.returncode, 0)

    def test_no_key(self):
        r = self.vbmeta(key=self.at("none.pem"))
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("yocto/ota-keys.sh makes the development one", r.stderr)

    def test_a_token_signs_as_the_key_file_does(self):
        trusted = ("--trusted-key", os.path.join(self.keys, "avb.pub.pem"))
        r = self.vbmeta(*trusted)
        self.assertEqual(r.returncode, 0, r.stderr)
        with open(self.at("phone-image.vbmeta"), "rb") as f:
            by_file = f.read()
        os.remove(self.at("phone-image.vbmeta"))
        token = self.token()
        r = self.vbmeta(*trusted, token=token)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.used(token), ["pkey", "pkeyutl"])
        with open(self.at("phone-image.vbmeta"), "rb") as f:
            self.assertEqual(f.read(), by_file)
        self.assertFalse(os.path.exists(self.at("work")))
        for top, _, files in os.walk(self.dir):
            for name in files:
                with open(os.path.join(top, name), "rb") as f:
                    self.assertNotIn(b"PRIVATE KEY", f.read(), name)

    def test_a_wrong_pin_stops_the_build(self):
        token = self.token(pin="0000")
        r = self.vbmeta(token=token)
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("signing the vbmeta image: the token refused the PIN", r.stderr)
        self.assertEqual(self.used(token), ["pkey"])

    def test_a_key_phone_initramfs_does_not_trust_stops_the_build(self):
        other = ("--trusted-key", os.path.join(self.keys, "other.pub.pem"))
        for token in (None, self.token()):
            r = self.vbmeta(*other, token=token)
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("the AVB key is not the one phone-initramfs trusts", r.stderr)

    def test_the_tokens_public_key(self):
        token = self.token()
        out = self.at("avb.pub.pem")
        r = subprocess.run([sys.executable, SCRIPT, "pubkey", "--pkcs11-uri", token["uri"], "--pkcs11-module",
                            os.path.join(token["dir"], "module.so"), "--out", out], capture_output=True, text=True,
                           env=token["env"])
        self.assertEqual(r.returncode, 0, r.stderr)
        with open(out) as f, open(os.path.join(self.keys, "avb.pub.pem")) as want:
            self.assertEqual(f.read(), want.read())

    def test_a_uri_with_its_pin_is_refused(self):
        token = self.token()
        token["uri"] = token["uri"].split("?")[0] + "?pin-value=" + PIN
        r = self.vbmeta(token=token)
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("give it through pin-source=file:", r.stderr)
        self.assertEqual(self.used(token), [])

    def chained(self, key=None, trusted=None, token=None, boot=True):
        """The chained pair, as phone-avb.bbclass makes it where the board
        has a vbmeta_system (PHONE_AVB_SYSTEM); key the system key's file,
        token a token holding both keys."""
        system = ["--system-key", key or os.path.join(self.keys, "avb-system.key.pem")]
        if token:
            system = ["--system-pkcs11-uri", token["uri"].replace("object=avb;", "object=avb-system;")]
        # avbtool salts the boot image's hash descriptor anew each time.
        boot = ["--boot", self.boot] if boot else []
        return self.vbmeta(*boot, "--root-name", "system", "--system-out", self.at("phone-image.vbmeta_system"),
                           "--trusted-key", os.path.join(self.keys, "avb.pub.pem"),
                           "--trusted-system-key", trusted or os.path.join(self.keys, "avb-system.pub.pem"),
                           *system, token=token)

    def avbpubkey(self, name):
        out = self.at(name + ".avbpubkey")
        r = self.avbtool("extract_public_key", "--key", os.path.join(self.keys, name + ".pub.pem"), "--output", out)
        self.assertEqual(r.returncode, 0, r.stderr)
        with open(out, "rb") as f:
            return out, hashlib.sha1(f.read()).hexdigest()

    def test_the_chained_pair(self):
        r = self.chained()
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertFalse(os.path.exists(self.at("work")))
        vb, system = self.at("phone-image.vbmeta"), self.at("phone-image.vbmeta_system")
        info = self.avbtool("info_image", "--image", vb).stdout
        system_pub, system_sha1 = self.avbpubkey("avb-system")
        self.assertIn("Rollback Index:           7002", info)
        self.assertIn("Rollback Index Location:  0", info)
        self.assertRegex(info, r"Chain Partition descriptor:\n\s+Partition Name:\s+vbmeta_system\n"
                               rf"\s+Rollback Index Location:\s+1\n\s+Public key \(sha1\):\s+{system_sha1}")
        self.assertRegex(info, r"Hash descriptor:\n\s+Image Size:\s+12411 bytes\n\s+Hash Algorithm:\s+sha256\n\s+Partition Name:\s+boot")
        self.assertNotIn("Hashtree descriptor:", info)
        self.assertIn("Minimum libavb version:   1.0", info)
        info = self.avbtool("info_image", "--image", system).stdout
        self.assertIn("Rollback Index:           7002", info)
        # Location 1 is the chain descriptor's; one in the header would need
        # libavb 1.2, which U-Boot's refuses.
        self.assertIn("Rollback Index Location:  0", info)
        self.assertIn("Minimum libavb version:   1.0", info)
        self.assertIn(f"Public key (sha1):        {system_sha1}", info)
        self.assertRegex(info, rf"Partition Name:\s+system\n\s+Salt:\s+{self.salt.hex()}\n\s+Root Digest:\s+{self.root.hex()}")
        self.assertNotIn("Chain Partition descriptor:", info)
        self.assertEqual(os.path.getsize(system) % BLOCK, 0)
        # verify_image as a bootloader would, each with its own key: vbmeta
        # and its chain descriptor, vbmeta_system and the slot.
        check = self.at("check")
        os.makedirs(check)
        for src, name in ((vb, "vbmeta"), (system, "vbmeta_system"), (self.slot, "system"), (self.boot, "boot")):
            shutil.copy(src, os.path.join(check, name + ".img"))
        r = self.avbtool("verify_image", "--image", os.path.join(check, "vbmeta.img"), "--key", os.path.join(self.keys, "avb.pub.pem"),
                         "--expected_chain_partition", f"vbmeta_system:1:{system_pub}")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn("vbmeta_system: Successfully verified chain partition descriptor matches expected data", r.stdout)
        self.assertIn("boot: Successfully verified sha256 hash", r.stdout)
        r = self.avbtool("verify_image", "--image", os.path.join(check, "vbmeta_system.img"), "--key",
                         os.path.join(self.keys, "avb-system.pub.pem"))
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn("system: Successfully verified sha256 hashtree", r.stdout)
        # The digest the bootloader passes covers both.
        r = self.avbtool("calculate_vbmeta_digest", "--image", os.path.join(check, "vbmeta.img"), "--hash_algorithm", "sha256")
        self.assertEqual(r.returncode, 0, r.stderr)
        digest = r.stdout.strip()
        with open(vb, "rb") as f, open(system, "rb") as g:
            v, s = f.read(), g.read()
        size = lambda b: 256 + int.from_bytes(b[12:20], "big") + int.from_bytes(b[20:28], "big")
        self.assertEqual(digest, hashlib.sha256(v[:size(v)] + s[:size(s)]).hexdigest())
        # A tree changed in vbmeta_system's slot, a vbmeta_system signed by
        # vbmeta's key: refused.
        with open(os.path.join(check, "system.img"), "r+b") as f:
            f.seek(300 * BLOCK + 10)
            f.write(b"\xff")
        r = self.avbtool("verify_image", "--image", os.path.join(check, "vbmeta_system.img"), "--key",
                         os.path.join(self.keys, "avb-system.pub.pem"))
        self.assertNotEqual(r.returncode, 0)
        r = self.avbtool("verify_image", "--image", os.path.join(check, "vbmeta_system.img"), "--key",
                         os.path.join(self.keys, "avb.pub.pem"))
        self.assertNotEqual(r.returncode, 0)

    def test_the_system_key(self):
        r = self.chained(key=self.at("none.pem"))
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("no system AVB key", r.stderr)
        self.assertIn("yocto/ota-keys.sh makes the development one", r.stderr)
        r = self.chained(trusted=os.path.join(self.keys, "other.pub.pem"))
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("the system AVB key is not the one phone-initramfs trusts", r.stderr)
        # The chained root has to be the verity descriptor's, as the
        # included one.
        self.desc(self.salt, hashlib.sha256(b"another build").digest())
        r = self.chained()
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("the vbmeta_system image's root digest", r.stderr)
        for name in ("avb-system.key.pem", "avb-system.pub.pem"):
            self.assertTrue(os.path.exists(os.path.join(self.keys, name)), name)

    def test_an_image_needing_a_newer_libavb_stops_the_build(self):
        # vbmeta_system with a rollback index location in its header, as the
        # first version made it: U-Boot's libavb refused it.
        wrapper = self.at("avbtool")
        with open(wrapper, "w") as f:
            f.write("import os, sys\na = sys.argv[1:]\n"
                    "if a[0] == 'make_vbmeta_image' and a[a.index('--output') + 1].endswith('.vbmeta_system'):\n"
                    "    a += ['--rollback_index_location', '1']\n"
                    f"os.execv(sys.executable, [sys.executable, {AVBTOOL!r}] + a)\n")
        r = subprocess.run([sys.executable, SCRIPT, "vbmeta", "--avbtool", wrapper, "--key", os.path.join(self.keys, "avb.key.pem"),
                            "--system-key", os.path.join(self.keys, "avb-system.key.pem"), "--system-out",
                            self.at("phone-image.vbmeta_system"), "--rollback-index", "1", "--slot", self.slot,
                            "--work", self.at("work"), "--out", self.at("phone-image.vbmeta")], capture_output=True, text=True)
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("phone-image.vbmeta_system needs libavb 1.2, not 1.0", r.stderr)

    def test_a_token_signs_the_chained_pair_as_the_key_files_do(self):
        r = self.chained(boot=False)
        self.assertEqual(r.returncode, 0, r.stderr)
        by_file = {}
        for name in ("phone-image.vbmeta", "phone-image.vbmeta_system"):
            with open(self.at(name), "rb") as f:
                by_file[name] = f.read()
            os.remove(self.at(name))
        token = self.token()
        r = self.chained(token=token, boot=False)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.used(token), ["pkey", "pkey", "pkeyutl", "pkeyutl"])
        for name, want in by_file.items():
            with open(self.at(name), "rb") as f:
                self.assertEqual(f.read(), want, name)

    def test_rollback_index(self):
        def index(v):
            r = subprocess.run([sys.executable, SCRIPT, "rollback-index", v], capture_output=True, text=True)
            return int(r.stdout) if r.returncode == 0 else None

        self.assertEqual(index(""), 0)
        self.assertEqual(index("0.7.2"), 7002)
        self.assertEqual(index("0.10.0"), 10000)
        self.assertEqual(index("1"), 1000000)
        self.assertEqual(index("1.2.3-rc1"), index("1.2.3"))
        self.assertEqual(index("1.2.3.4"), 1002003)
        self.assertLess(index("0.9.999"), index("0.10"))
        for bad in ("0.6 (prototype)", "v1.2", "1.1000.0", "1..2"):
            self.assertIsNone(index(bad), bad)
        self.assertTrue(re.fullmatch(r"\d+", str(index("999.999.999"))))


if __name__ == "__main__":
    unittest.main()
