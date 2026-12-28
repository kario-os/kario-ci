#!/usr/bin/env python3
"""Test qemu-wiperepair.py without QEMU: the Ed25519 public halves of RFC
8032's test vectors (section 7.1), the device ID package keystore names a
key by (DeviceIDFor), the command on a device.key as keystore writes it
(the seed in base64 and a newline), and the files it refuses."""
import base64
import hashlib
import importlib.util
import os
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("qemu_wiperepair", os.path.join(HERE, "qemu-wiperepair.py"))
wr = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wr)

# RFC 8032, 7.1: TEST 1, 2 and 3's secret keys (the seeds) and public keys.
VECTORS = [
    ("9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60",
     "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a"),
    ("4ccd089b28ff96da9db6c346ec114e0f5b8a319f35aba624da8cf6ed4fb8a6fb",
     "3d4017c3e843895a92b70aa74d1b7ebc9c982ccf2ec4968cc0cd55f12af4660c"),
    ("c5aa8df43f9f837bedb7442f31dcb7b166d38535076f094b85ce3a2e0b4458f7",
     "fc51cd8e6218a1a38da47ed00230f0580816ed13ba3303ac5deb911548908025"),
]


def run(*args):
    return subprocess.run([sys.executable, os.path.join(HERE, "qemu-wiperepair.py"), *args],
                          capture_output=True, text=True, timeout=60)


class Pub(unittest.TestCase):
    def test_rfc8032_vectors(self):
        for seed, pub in VECTORS:
            self.assertEqual(wr.public(bytes.fromhex(seed)).hex(), pub, seed)

    def test_device_id_is_keystores(self):
        pub = bytes.fromhex(VECTORS[0][1])
        self.assertEqual(wr.device_id(pub), "PH-" + hashlib.sha256(pub).digest()[:6].hex())

    def test_a_device_key_as_keystore_writes_it(self):
        d = tempfile.mkdtemp()
        key = os.path.join(d, "device.key")
        for seed, pub in VECTORS:
            with open(key, "w") as f:
                f.write(base64.b64encode(bytes.fromhex(seed)).decode() + "\n")
            r = run("pub", key)
            self.assertEqual(r.returncode, 0, r.stderr)
            want = base64.b64encode(bytes.fromhex(pub)).decode()
            self.assertEqual(r.stdout, f"{want} {wr.device_id(bytes.fromhex(pub))}\n")

    def test_refused(self):
        d = tempfile.mkdtemp()
        for name, body, said in [("short", base64.b64encode(b"x" * 31) + b"\n", "a seed of 31 bytes, not 32"),
                                 ("text", b"not base64!\n", "device.key"),
                                 ("empty", b"", "a seed of 0 bytes, not 32")]:
            key = os.path.join(d, name, "device.key")
            os.makedirs(os.path.dirname(key))
            with open(key, "wb") as f:
                f.write(body)
            r = run("pub", key)
            self.assertEqual(r.returncode, 1, name)
            self.assertEqual(r.stdout, "", name)
            self.assertIn(said, r.stderr, name)
        r = run("pub", os.path.join(d, "none"))
        self.assertEqual(r.returncode, 1)
        self.assertIn("No such file", r.stderr)
        self.assertEqual(run("pub").returncode, 2)


if __name__ == "__main__":
    unittest.main()
