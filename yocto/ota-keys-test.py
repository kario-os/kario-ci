#!/usr/bin/env python3
"""Test yocto/ota-keys.sh's development keys: each set whole or not at all.

An openssl first on PATH plays a full disk at one step (the files that
step writes are begun, not finished, and it fails). The run must fail and
leave nothing of that set a later run would keep, the sets made before it
untouched; the next run must make the set whole and keep the others. A
run in a directory with every set makes nothing and changes nothing. Its
record, development-keys.txt, lists the public key of every set it made
(tools/productcheck.py --release refuses them), none it did not make.

    ota-keys-test.py
"""
import base64
import hashlib
import os
import re
import shutil
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPT = os.path.join(HERE, "ota-keys.sh")
UPDATE = ["ca.key.pem", "ca.cert.pem", "dev.key.pem", "dev.cert.pem", "other-ca.key.pem", "other-ca.cert.pem",
          "untrusted.key.pem", "untrusted.cert.pem"]
CERTS = {"ca": "ca", "dev": "ca", "other-ca": "other-ca", "untrusted": "other-ca"}
RECORD = "development-keys.txt"
RECORDED = ["kernel-modules.pem", "ca.cert.pem", "dev.cert.pem", "other-ca.cert.pem", "untrusted.cert.pem",
            "avb.pub.pem", "avb-system.pub.pem"]

# FAIL_ON: an argument of the step that finds the disk full.
FAKE = r"""#!/bin/sh
cut=""
for a in "$@"; do
	[ "$a" = "$FAIL_ON" ] && cut=1
done
[ -n "$cut" ] || exec "$REAL_OPENSSL" "$@"
while [ $# -gt 0 ]; do
	case $1 in
	-out | -keyout)
		printf '%s\n' "-----BEGIN PRIVATE"" KEY-----" "MIIJQgIBADANBgkqhkiG9w0BAQEFAASC" > "$2"
		shift
		;;
	esac
	shift
done
exit 1
"""


def openssl(*args):
    return subprocess.run(["openssl", *args], capture_output=True, text=True)


class Keys(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="ota-keys-test-")
        self.addCleanup(shutil.rmtree, self.tmp)
        self.dir = os.path.join(self.tmp, "keys")
        self.bin = os.path.join(self.tmp, "bin")
        os.mkdir(self.bin)
        fake = os.path.join(self.bin, "openssl")
        with open(fake, "w") as f:
            f.write(FAKE)
        os.chmod(fake, 0o755)

    def keys(self, fail_on=None):
        env = dict(os.environ)
        if fail_on:
            env.update(PATH=self.bin + os.pathsep + env["PATH"], REAL_OPENSSL=shutil.which("openssl"), FAIL_ON=fail_on)
        return subprocess.run(["sh", SCRIPT, self.dir], env=env, capture_output=True, text=True)

    def path(self, name):
        return os.path.join(self.dir, name)

    def files(self, names):
        out = {}
        for n in names:
            with open(self.path(n), "rb") as f:
                out[n] = f.read()
        return out

    def assert_absent(self, *names):
        for n in names:
            self.assertFalse(os.path.exists(self.path(n)), n)

    def assert_public(self, key, public):
        a = openssl("pkey", "-in", key, "-pubout")
        self.assertEqual(a.returncode, 0, a.stderr)
        self.assertEqual(a.stdout, public)

    def assert_update_set(self):
        for name, ca in CERTS.items():
            r = openssl("verify", "-CAfile", self.path(ca + ".cert.pem"), self.path(name + ".cert.pem"))
            self.assertEqual(r.returncode, 0, name + ": " + r.stdout + r.stderr)
            pub = openssl("x509", "-in", self.path(name + ".cert.pem"), "-noout", "-pubkey")
            self.assertEqual(pub.returncode, 0, pub.stderr)
            self.assert_public(self.path(name + ".key.pem"), pub.stdout)
        r = openssl("verify", "-CAfile", self.path("ca.cert.pem"), self.path("untrusted.cert.pem"))
        self.assertNotEqual(r.returncode, 0, "the untrusted certificate verifies against Kario's CA")

    def assert_avb_key(self, k):
        with open(self.path(k + ".pub.pem")) as f:
            self.assert_public(self.path(k + ".key.pem"), f.read())
        r = openssl("rsa", "-in", self.path(k + ".key.pem"), "-noout", "-text")
        self.assertIn("4096 bit", r.stdout)

    def recorded(self, name):
        """name's record line: the SHA-256 of its public key's DER, the
        PEM PUBLIC KEY's own bytes (a certificate's from openssl x509)."""
        if name.endswith(".pub.pem"):
            with open(self.path(name)) as f:
                text = f.read()
        else:
            text = openssl("x509", "-in", self.path(name), "-noout", "-pubkey").stdout
        body = re.search(r"-----BEGIN PUBLIC KEY-----(.*?)-----END PUBLIC KEY-----", text, re.S)
        self.assertIsNotNone(body, f"{name} has no public key")
        return f"{hashlib.sha256(base64.b64decode(''.join(body.group(1).split()))).hexdigest()}  {name}"

    def assert_recorded(self, names):
        with open(self.path(RECORD)) as f:
            lines = f.read().splitlines()
        self.assertEqual(sorted(lines), sorted(self.recorded(n) for n in names))

    def assert_whole(self, made, out):
        self.assertEqual(out.returncode, 0, out.stdout + out.stderr)
        self.assertEqual(out.stdout, f"{made} in {self.dir}\n")
        self.assert_update_set()
        self.assert_avb_key("avb")
        self.assert_avb_key("avb-system")
        self.assertTrue(os.path.exists(self.path("kernel-modules.pem")))
        self.assert_absent(".new")
        self.assert_recorded(RECORDED)

    def test_a_whole_run_then_one_that_makes_nothing(self):
        self.assert_whole("update keys and the kernel module key and the avb key and the avb-system key", self.keys())
        names = sorted(os.listdir(self.dir))
        before = self.files(names)
        r = self.keys()
        self.assertEqual((r.returncode, r.stdout), (0, ""), r.stderr)
        self.assertEqual(sorted(os.listdir(self.dir)), names)
        self.assertEqual(self.files(names), before)

    def test_an_update_set_cut_short_is_made_again(self):
        r = self.keys(fail_on="untrusted.cert.pem")
        self.assertNotEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assert_absent(*UPDATE, "avb.key.pem", "avb-system.key.pem")
        modules = self.files(["kernel-modules.pem"])
        self.assert_whole("update keys and the avb key and the avb-system key", self.keys())
        self.assertEqual(self.files(["kernel-modules.pem"]), modules)

    def test_an_avb_key_cut_short_is_made_again(self):
        r = self.keys(fail_on="genrsa")
        self.assertNotEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assert_absent("avb.key.pem", "avb.pub.pem", "avb-system.key.pem")
        kept = self.files(UPDATE + ["kernel-modules.pem"])
        self.assert_whole("the avb key and the avb-system key", self.keys())
        self.assertEqual(self.files(UPDATE + ["kernel-modules.pem"]), kept)

    def test_an_avb_key_without_its_public_half_is_not_kept(self):
        r = self.keys(fail_on="-pubout")
        self.assertNotEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assert_absent("avb.key.pem", "avb.pub.pem", "avb-system.key.pem")
        self.assert_whole("the avb key and the avb-system key", self.keys())

    def test_a_key_put_here_is_kept_and_not_recorded(self):
        os.makedirs(self.dir)
        key, cert = os.path.join(self.tmp, "key.pem"), os.path.join(self.tmp, "cert.pem")
        r = openssl("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-subj", "/O=Example/CN=Example kernel modules",
                    "-days", "1", "-keyout", key, "-out", cert)
        self.assertEqual(r.returncode, 0, r.stderr)
        with open(self.path("kernel-modules.pem"), "w") as f:
            for part in (key, cert):
                with open(part) as p:
                    f.write(p.read())
        product = self.files(["kernel-modules.pem"])
        r = self.keys()
        self.assertEqual((r.returncode, r.stdout), (0, f"update keys and the avb key and the avb-system key in {self.dir}\n"),
                         r.stderr)
        self.assertEqual(self.files(["kernel-modules.pem"]), product)
        self.assert_recorded([n for n in RECORDED if n != "kernel-modules.pem"])


if __name__ == "__main__":
    unittest.main()
