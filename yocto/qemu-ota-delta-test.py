#!/usr/bin/env python3
"""Test the label yocto/qemu-ota-delta.sh gives this tree in what it
reports (its function tree_rev, taken out of the script and run on its own,
no QEMU) on a temporary repository with tree-note.sh where the function
finds it, git's global and system configuration off; and where its lost
network and can-apply lanes have the network go (ota-delta.py outage and
canapply, ota-www.py's .outage at a byte, once asked).

Checked: the commit as git describe --always names it; "-dirty" after it
when the tree has changes, a new file too; a file .gitignore names is no
change; "unknown" outside git; version() labels a build with tree_rev.
On bundles mksquashfs makes as rauc bundle does (verity-pad-test.py's), the
payload's run of blocks is where its bytes are, and the byte the network
goes at lies in it: past the applier's first read where the run goes on,
past what can-apply reads where it does not, none for a payload in a
fragment; never in a device block that can-apply reads for the header
(at most gzip's first 32 KiB). The can-apply lane's byte is the run's
first, whose device block holds the header, and the read to reach it the
second where can-apply first reads that block for the image's superblock.
The server cuts the range that reaches that byte there, whatever went out
before, and answers nothing for the outage's seconds; asked to wait for
the phone (/.outage<path>), it cuts the n-th range to reach the byte from
then on, and only for an outage at a byte.

    qemu-ota-delta-test.py
"""
import contextlib
import http.client
import importlib.util
import io
import json
import os
import random
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPT = os.path.join(HERE, "qemu-ota-delta.sh")
NOTE = os.path.join(HERE, "..", "tools", "phone-chroot", "tree-note.sh")
OTA_DELTA = os.path.join(HERE, "ota-delta.py")


def load(name, file):
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, file))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


DELTA = load("ota_delta", "ota-delta.py")
BUNDLES = load("verity_pad_test", "verity-pad-test.py")
WWW = load("ota_www", "ota-www.py")


def function(name):
    """The script's definition of the shell function name."""
    with open(SCRIPT, encoding="utf-8") as f:
        m = re.search(rf"^{name}\(\) {{\n.*?^}}\n", f.read(), re.M | re.S)
    if not m:
        raise AssertionError(f"no function {name} in {SCRIPT}")
    return m.group(0)


class TreeRev(unittest.TestCase):
    def setUp(self):
        self.repo = tempfile.mkdtemp(prefix="qemu-ota-delta-test-")
        self.addCleanup(shutil.rmtree, self.repo)
        self.env = dict(os.environ, GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1",
                        GIT_CEILING_DIRECTORIES=os.path.dirname(self.repo))
        os.makedirs(os.path.join(self.repo, "yocto"))
        os.makedirs(os.path.join(self.repo, "tools", "phone-chroot"))
        shutil.copy(NOTE, os.path.join(self.repo, "tools", "phone-chroot"))
        self.write(".gitignore", "/build/\n")
        self.git("init", "-q")
        self.git("add", ".")
        self.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "start")
        self.rev = self.git("describe", "--always").strip()

    def git(self, *args):
        return subprocess.run(["git", "-C", self.repo, *args], env=self.env, capture_output=True, text=True,
                              check=True).stdout

    def write(self, path, text="x\n"):
        p = os.path.join(self.repo, path)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "w", encoding="utf-8") as f:
            f.write(text)

    def tree_rev(self):
        """tree_rev's output, its $here the repository's yocto/ as the
        script's is."""
        r = subprocess.run(["sh", "-c", "set -u\n" + function("tree_rev") + "tree_rev\n"],
                           env=dict(self.env, here=os.path.join(self.repo, "yocto")),
                           capture_output=True, text=True, timeout=30)
        self.assertEqual((r.returncode, r.stderr), (0, ""))
        return r.stdout

    def test_a_tree_without_changes(self):
        self.write("build/out.txt")
        self.assertEqual(self.tree_rev(), self.rev + "\n")

    def test_a_new_file_is_a_change(self):
        self.write("notes.txt")
        self.assertEqual(self.tree_rev(), self.rev + "-dirty\n")

    def test_a_changed_file_is_a_change(self):
        self.write(".gitignore", "/build/\n/out/\n")
        self.assertEqual(self.tree_rev(), self.rev + "-dirty\n")

    def test_outside_git(self):
        shutil.rmtree(os.path.join(self.repo, ".git"))
        self.assertEqual(self.tree_rev(), "unknown\n")

    def test_a_build_is_labelled_with_it(self):
        self.assertIn("$(tree_rev)", function("version"))


def payload(size, ops=600, seed=1):
    """A payload laid out as the generator's: its header, a manifest that
    compresses, then operations' data that does not."""
    js = json.dumps({"block_size": 4096, "operations": [
        {"type": "SOURCE_BSDIFF", "data_offset": i * 1000, "data_length": 1000,
         "src_extents": [[i, 1]], "dst_extents": [[i, 1]]} for i in range(ops)]}).encode()
    head = b"KDLT" + struct.pack(">IQ", 2, len(js)) + js
    return head + random.Random(seed).randbytes(size - len(head))


class Bundles(unittest.TestCase):
    """Bundles as rauc bundle makes them, and where ota-delta.py has the
    network go in them."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="qemu-ota-delta-test-")
        self.addCleanup(shutil.rmtree, self.tmp)

    def bundle(self, data, applier=None):
        d = os.path.join(self.tmp, f"b{len(os.listdir(self.tmp))}")
        BUNDLES.content(d, data, applier)
        BUNDLES.rauc_bundle(d, d + ".raucb")
        with open(d + ".raucb", "rb") as f:
            image = f.read()
        if struct.unpack_from("<H", image, 20)[0] != 1:
            self.skipTest("this mksquashfs does not compress with gzip by default, as RAUC's does")
        return d + ".raucb", image

    def run_of(self, image, data):
        """The payload's run of blocks, checked against its bytes: the
        first block compressed, the others stored."""
        start, end, block = DELTA.squashfs_file(image, "rootfs.kdelta")
        self.assertEqual(block, 128 << 10)
        z = zlib.decompressobj()
        self.assertEqual(z.decompress(image[start:end]), data[:block])
        self.assertEqual(z.unused_data, data[block:])
        return start, end, block

    def outage(self, path):
        r = subprocess.run([sys.executable, OTA_DELTA, "outage", path], capture_output=True, text=True, timeout=60)
        self.assertEqual((r.returncode, r.stderr), (0, ""))
        mode, _, at = r.stdout.strip().partition(" ")
        return mode, int(at or -1)

    def canapply(self, path):
        r = subprocess.run([sys.executable, OTA_DELTA, "canapply", path], capture_output=True, text=True, timeout=60)
        self.assertEqual((r.returncode, r.stderr), (0, ""))
        return r.stdout.split()


@unittest.skipUnless(shutil.which("mksquashfs"), "no mksquashfs")
class OutagePoint(Bundles):
    def test_a_payload_read_more_than_once(self):
        for size in (300_000, 3_000_000):
            with self.subTest(size=size):
                data = payload(size)
                path, image = self.bundle(data)
                start, end, block = self.run_of(image, data)
                mode, at = self.outage(path)
                self.assertEqual(mode, "checkpoint")
                self.assertGreaterEqual(at, (start & ~4095) + block)
                self.assertGreaterEqual(at, start + (end - start) * 6 // 10)
                self.assertLess(at, end)

    def test_a_payload_read_at_once(self):
        data = payload(140_000)
        path, image = self.bundle(data)
        start, end, block = self.run_of(image, data)
        self.assertLessEqual(end, (start & ~4095) + block)
        mode, at = self.outage(path)
        self.assertEqual(mode, "header")
        self.assertGreaterEqual(at, start + (32 << 10))
        self.assertLess(at, end)

    def test_a_payload_in_a_fragment(self):
        path, image = self.bundle(payload(100_000))
        self.assertEqual(self.outage(path), ("none", -1))

    def test_beside_the_applier(self):
        """A bundle with its own applier, whose blocks come first."""
        data = payload(500_000)
        applier = b"".join(b"\x7fELF kario applier %d\n" % i for i in range(120000))
        path, image = self.bundle(data, applier)
        self.run_of(image, data)
        self.assertEqual(self.outage(path)[0], "checkpoint")

    def test_not_a_bundle(self):
        r = subprocess.run([sys.executable, OTA_DELTA, "outage", OTA_DELTA], capture_output=True, text=True, timeout=60)
        self.assertEqual(r.returncode, 1)
        self.assertIn("ota-delta.py outage: ", r.stderr)
        self.assertIn("no rootfs.kdelta", r.stderr)

    def test_never_in_can_apply_read(self):
        """The lost network lane's byte lies past every device block that
        can-apply reads for the header: gzip gives its first 32 KiB at
        most (Go's flate fills its window) from the run's first device
        block on."""
        for size, applier in ((140_000, None), (300_000, None), (3_000_000, None), (500_000, b"\x7fELF" * 300_000)):
            with self.subTest(size=size, applier=applier is not None):
                data = payload(size)
                path, image = self.bundle(data, applier)
                start, end, _ = self.run_of(image, data)
                z = zlib.decompressobj()
                z.decompress(image[start:end], 32 << 10)
                last = start + (end - start) - len(z.unconsumed_tail) - 1
                self.assertEqual(int(self.canapply(path)[0]), start)
                self.assertGreater(self.outage(path)[1], last | 4095)


@unittest.skipUnless(shutil.which("mksquashfs"), "no mksquashfs")
class CanApplyPoint(Bundles):
    def test_beside_the_superblock(self):
        """No applier in the bundle: the run starts in the image's first
        device block, which can-apply reads first for the superblock."""
        data = payload(300_000)
        path, image = self.bundle(data)
        start, _, _ = self.run_of(image, data)
        self.assertLess(start, 4096)
        self.assertEqual(self.canapply(path), [str(start), "2"])
        self.assertEqual(zlib.decompressobj().decompress(image[start:start + 4096])[:8], data[:8])

    def test_beside_the_applier(self):
        data = payload(500_000)
        path, image = self.bundle(data, b"".join(b"\x7fELF kario applier %d\n" % i for i in range(120000)))
        start, _, _ = self.run_of(image, data)
        self.assertGreaterEqual(start, 4096)
        self.assertEqual(self.canapply(path), [str(start), "1"])
        self.assertEqual(zlib.decompressobj().decompress(image[start:start + 4096])[:8], data[:8])

    def test_a_payload_in_a_fragment(self):
        path, _ = self.bundle(payload(100_000))
        self.assertEqual(self.canapply(path), ["none"])

    def test_not_a_bundle(self):
        r = subprocess.run([sys.executable, OTA_DELTA, "canapply", OTA_DELTA], capture_output=True, text=True, timeout=60)
        self.assertEqual(r.returncode, 1)
        self.assertIn("ota-delta.py canapply: ", r.stderr)
        self.assertIn("no rootfs.kdelta", r.stderr)


class OffsetOutage(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp(prefix="qemu-ota-delta-test-")
        self.addCleanup(shutil.rmtree, self.dir)
        self.data = bytes(range(256)) * 4096
        with open(os.path.join(self.dir, "b.raucb"), "wb") as f:
            f.write(self.data)
        self.said = io.StringIO()
        quiet = contextlib.ExitStack()
        quiet.enter_context(contextlib.redirect_stdout(self.said))
        quiet.enter_context(contextlib.redirect_stderr(io.StringIO()))
        self.addCleanup(quiet.close)
        self.server = WWW.Server(("127.0.0.1", 0), lambda *a: WWW.ReportHandler(*a, directory=self.dir))
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(self.server.shutdown)

    def outage(self, spec):
        f = os.path.join(self.dir, ".outage")
        with open(f, "w") as out:
            out.write(spec + "\n")
        t = time.time_ns()
        os.utime(f, ns=(t, t))

    def get(self, first, last):
        """The bytes of the range that came; None for no answer."""
        c = http.client.HTTPConnection("127.0.0.1", self.server.server_address[1], timeout=10)
        try:
            c.request("GET", "/b.raucb", headers={"Range": f"bytes={first}-{last}"})
            r = c.getresponse()
            self.assertEqual(r.status, 206)
            return r.read()
        except http.client.IncompleteRead as e:
            return e.partial
        except (http.client.RemoteDisconnected, ConnectionResetError):
            return None
        finally:
            c.close()

    def test_at_a_byte(self):
        self.outage("/b.raucb @300000 1")
        # More than 300000 bytes go out first, none of them that byte.
        self.assertEqual(self.get(500_000, 999_999), self.data[500_000:1_000_000])
        self.assertEqual(self.get(0, 65535), self.data[:65536])
        self.assertNotIn("OUTAGE", self.said.getvalue())
        self.assertEqual(self.get(262_144, 393_215), self.data[262_144:300_000])
        self.assertIn("OUTAGE /b.raucb", self.said.getvalue())
        self.assertIsNone(self.get(0, 4095))
        time.sleep(1.2)
        self.assertEqual(self.get(262_144, 393_215), self.data[262_144:393_216])

    def test_after_bytes_sent(self):
        self.outage("/b.raucb 100000 1")
        self.assertEqual(self.get(500_000, 565_535), self.data[500_000:565_536])
        self.assertEqual(self.get(0, 131_071), self.data[:100_000 - 65_536])
        self.assertIsNone(self.get(0, 4095))

    def ask(self, path):
        c = http.client.HTTPConnection("127.0.0.1", self.server.server_address[1], timeout=10)
        try:
            c.request("GET", "/.outage" + path)
            self.assertEqual(c.getresponse().status, 204)
        finally:
            c.close()

    def test_once_asked(self):
        self.outage("/b.raucb @300000 1 asked 2")
        self.assertEqual(self.get(262_144, 393_215), self.data[262_144:393_216])
        self.ask("/other.raucb")
        self.assertEqual(self.get(262_144, 393_215), self.data[262_144:393_216])
        self.assertNotIn("ASKED", self.said.getvalue())
        self.ask("/b.raucb")
        self.assertIn("ASKED /b.raucb", self.said.getvalue())
        # The second response from then on to reach the byte, not one that
        # does not reach it.
        self.assertEqual(self.get(0, 65535), self.data[:65536])
        self.assertEqual(self.get(299_999, 300_000), self.data[299_999:300_001])
        self.assertNotIn("OUTAGE", self.said.getvalue())
        self.assertEqual(self.get(262_144, 393_215), self.data[262_144:300_000])
        self.assertIn("OUTAGE /b.raucb", self.said.getvalue())
        self.assertIsNone(self.get(0, 4095))
        time.sleep(1.2)
        self.assertEqual(self.get(262_144, 393_215), self.data[262_144:393_216])

    def test_asked_only_at_a_byte(self):
        self.outage("/b.raucb 100000 1 asked 1")
        self.ask("/b.raucb")
        self.assertNotIn("ASKED", self.said.getvalue())
        self.assertEqual(self.get(0, 131_071), self.data[:131_072])


if __name__ == "__main__":
    sys.exit(unittest.main())
