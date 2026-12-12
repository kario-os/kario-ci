"""The factory package (tools/factorypkg.py, 43-phone-partitions.md §8.5):
the reference board's table in tools/testdata with the rows Qualcomm's
ptool.py wrote for it, a deploy directory of small stand-in images (the
super made sparse by the build's own phone-img2simg.py), then one change
at a time."""
import contextlib
import hashlib
import io
import os
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import unittest
import xml.etree.ElementTree as ET
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import factorypkg  # noqa: E402
import sku  # noqa: E402

TESTDATA = os.path.join(sku.FW, "tools", "testdata")
XML = os.path.join(TESTDATA, "qcm6490-ref-partition.xml")
RAW = os.path.join(TESTDATA, "qcm6490-ref-rawprogram0.xml")
IMG2SIMG = os.path.join(sku.LAYER, "files", "phone-img2simg.py")
PREFIX = "phone-image-kario-qcm6490.rootfs"
# The reference board's partitions with a row in Kario's rawprogram files.
KARIO = ("boot_a", "boot_b", "vbmeta_a", "vbmeta_b", "vbmeta_system_a", "vbmeta_system_b", "super", "state")


def read(path):
    with open(path) as f:
        return f.read()


def sha(path):
    with open(path, "rb") as f:
        return hashlib.sha256(f.read()).hexdigest()


class FactoryPackageTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp(prefix="factorypkg-")
        self.addCleanup(shutil.rmtree, self.dir)
        self.board = sku.load("boards", "qcm6490-ref")
        self.deploy = os.path.join(self.dir, "deploy")
        os.mkdir(self.deploy)
        self.image("abboot", 3 * 4096 + 100)
        self.image("vbmeta", 4096)
        self.image("vbmeta_system", 4096)
        raw = os.path.join(self.dir, "super.raw")
        with open(raw, "wb") as f:
            f.write(b"\0" * 4096 + os.urandom(8192) + b"\0" * 4096)
        subprocess.run([sys.executable, IMG2SIMG, raw, self.path("super.sparse")], check=True)
        self.out = os.path.join(self.dir, "out")

    def path(self, suffix):
        return os.path.join(self.deploy, f"{PREFIX}.{suffix}")

    def image(self, suffix, size):
        with open(self.path(suffix), "wb") as f:
            f.write(os.urandom(size))

    def rows(self, text):
        fd, path = tempfile.mkstemp(suffix=".xml", dir=self.dir)
        with os.fdopen(fd, "w") as f:
            f.write(text)
        return path

    def changed(self, old, new, text=None):
        text = text if text is not None else read(RAW)
        self.assertIn(old, text)
        return self.rows(text.replace(old, new, 1))

    def make(self, raw=(RAW,), board=None, xml=XML, vendor=False, out=None):
        files, rows = factorypkg.plan(board or self.board, xml, list(raw), self.deploy)
        factorypkg.write(files, rows, out or self.out, factorypkg.vendor_rows(list(raw), files, rows) if vendor else None)
        return rows

    def refused(self, *want, **kw):
        with self.assertRaises(sku.Bad) as e:
            self.make(**kw)
        for w in want:
            self.assertIn(w, str(e.exception))
        self.assertFalse(os.path.lexists(self.out))
        self.assertFalse(os.path.lexists(self.out + ".part"))
        return str(e.exception)

    def test_the_reference_boards_package(self):
        self.make()
        self.assertEqual(sorted(os.listdir(self.out)), ["SHA256SUMS", "boot.img", "kario-rawprogram0.xml", "super.img",
                                                        "vbmeta.img", "vbmeta_system.img"])
        for name, suffix in (("boot.img", "abboot"), ("vbmeta.img", "vbmeta"), ("vbmeta_system.img", "vbmeta_system"),
                             ("super.img", "super.sparse")):
            self.assertEqual(sha(os.path.join(self.out, name)), sha(self.path(suffix)))
        sums = read(os.path.join(self.out, "SHA256SUMS")).splitlines()
        self.assertEqual([s.split("  ")[1] for s in sums], ["boot.img", "kario-rawprogram0.xml", "super.img", "vbmeta.img",
                                                            "vbmeta_system.img"])
        for s in sums:
            digest, name = s.split("  ")
            self.assertEqual(digest, sha(os.path.join(self.out, name)))
        root = ET.parse(os.path.join(self.out, "kario-rawprogram0.xml")).getroot()
        self.assertEqual(root.tag, "data")
        program = {e.get("label"): e.attrib for e in root.iter("program")}
        # Kario's rows only, each where ptool put it, with Kario's file.
        self.assertEqual(sorted(program), ["boot_a", "boot_b", "super", "vbmeta_a", "vbmeta_b", "vbmeta_system_a",
                                           "vbmeta_system_b"])
        ptool = {e.get("label"): e.attrib for e in ET.parse(RAW).getroot().iter("program")}
        for label, row in program.items():
            self.assertEqual({k: v for k, v in row.items() if k not in ("filename", "sparse")},
                             {k: v for k, v in ptool[label].items() if k not in ("filename", "sparse")})
        self.assertEqual(program["boot_a"]["start_sector"], "8584")
        self.assertEqual(program["super"]["start_sector"], "41416")
        self.assertEqual({program[n]["filename"] for n in ("boot_a", "boot_b")}, {"boot.img"})
        self.assertEqual({program[n]["filename"] for n in ("vbmeta_system_a", "vbmeta_system_b")}, {"vbmeta_system.img"})
        self.assertEqual({n: r["sparse"] for n, r in program.items() if r["sparse"] == "true"}, {"super": "true"})
        # The state partition is erased (the initramfs makes its file system); nothing else is.
        erase = [e.attrib for e in root.iter("erase")]
        self.assertEqual(erase, [{"start_sector": "2138568", "physical_partition_number": "0", "num_partition_sectors": "4096",
                                  "filename": "", "SECTOR_SIZE_IN_BYTES": "4096"}])

    def test_an_image_bigger_than_its_partition(self):
        self.image("vbmeta", 64 * 1024 + 1)
        self.refused(f"vbmeta_a: {self.path('vbmeta')} writes 65537 bytes, the partition has 65536",
                     f"vbmeta_b: {self.path('vbmeta')} writes 65537 bytes")
        self.image("vbmeta", 64 * 1024)
        self.make()

    def test_the_super_is_sparse_and_judged_by_what_it_writes(self):
        with open(self.path("super.sparse"), "r+b") as f:
            head = factorypkg.SPARSE_HEADER.unpack(f.read(factorypkg.SPARSE_HEADER.size))
            f.seek(0)
            f.write(factorypkg.SPARSE_HEADER.pack(*head[:6], (8 << 30) // 4096 + 1, *head[7:]))
        self.refused(f"super: {self.path('super.sparse')} writes 8589938688 bytes, the partition has 8589934592")
        with open(self.path("super.sparse"), "wb") as f:
            f.write(b"\0" * 8192)
        self.refused(f"super: {self.path('super.sparse')} is not an Android sparse image")

    def test_nothing_on_the_never_list(self):
        parts = [dict(q, name="abl") if q["role"] == "boot" else q for q in self.board["partitions"]["part"]
                 if q["name"] != "abl"]
        never = dict(self.board, partitions=dict(self.board["partitions"], part=parts))
        self.refused("abl holds what no flash may write", board=never)
        # A board file whose check let it through is refused all the same.
        with mock.patch.object(sku, "check_partitions"):
            self.refused("abl_a: on the NEVER list: a factory package writes or erases none of them",
                         "abl_b: on the NEVER list", board=never)

    def test_each_row_as_the_partition_xml_has_it(self):
        boot_a = 'filename="boot.img" sparse="false" start_byte_hex="0x2188000" SECTOR_SIZE_IN_BYTES="4096" label="boot_a"'
        line = next(s for s in read(RAW).splitlines() if 'label="boot_a"' in s)
        self.assertIn(boot_a, line)
        self.refused(f"boot_a: on LUN 1 in {self.dir}",
                     raw=(self.changed(line, line.replace('physical_partition_number="0"', 'physical_partition_number="1"')),))
        self.refused("boot_a: 33554432 bytes in",
                     raw=(self.changed(line, line.replace('num_partition_sectors="16384"', 'num_partition_sectors="8192"')),))
        self.refused("boot_a: 134217728 bytes in",
                     raw=(self.changed(line, line.replace('SECTOR_SIZE_IN_BYTES="4096"', 'SECTOR_SIZE_IN_BYTES="8192"')),))
        self.refused("boot_a: ", "'s row has no whole physical_partition_number, start_sector",
                     raw=(self.changed(line, line.replace('start_sector="8584"', 'start_sector="NUM_DISK_SECTORS-5."')),))

    def test_every_row_once(self):
        text = read(RAW)
        line = next(s for s in text.splitlines() if 'label="super"' in s)
        self.refused("super: no row in the rawprogram files", raw=(self.changed(line + "\n", ""),))
        self.refused("super: 2 rows in the rawprogram files", raw=(RAW, self.rows(text.replace('label="boot_a"', 'label="boot_x"'))))
        # The GPT's own rows are in every LUN's file and are none of Kario's.
        other = (text.replace(line, "").replace('label="boot_a"', 'label="boot_x"').replace('label="boot_b"', 'label="boot_y"')
                 .replace('label="vbmeta', 'label="x').replace('label="state"', 'label="y"'))
        self.make(raw=(RAW, self.rows(re.sub(r'filename="(boot|vbmeta|vbmeta_system)\.img"', 'filename=""', other))))

    def test_the_partition_that_grows_is_not_written(self):
        line = next(s for s in read(RAW).splitlines() if 'label="state"' in s)
        self.refused("state: ", " gives it no size (the partition that grows to the end of its LUN)",
                     raw=(self.changed(line, line.replace('num_partition_sectors="4096"', 'num_partition_sectors="0"')),))

    def test_every_problem_at_once(self):
        os.unlink(self.path("vbmeta_system"))
        self.image("abboot", (64 << 20) + 1)
        bad = self.refused(f"vbmeta_system_a: no {self.path('vbmeta_system')}", f"vbmeta_system_b: no {self.path('vbmeta_system')}",
                           f"boot_a: {self.path('abboot')} writes 67108865 bytes",
                           "state: not in the table",
                           xml=self.rows(read(XML).replace('<partition label="state" ', '<partition label="spare" ')))
        self.assertTrue(bad.startswith("board qcm6490-ref: no factory package:\n  "), bad)

    def test_the_file_names(self):
        text = read(RAW)
        # ptool's row without a file: the package's own name.
        unnamed = self.rows(text.replace('filename="boot.img"', 'filename=""'))
        self.assertEqual({r[2]["filename"] for r in self.make(raw=(unnamed,)) if r[3].startswith("boot")}, {"boot.img"})
        shutil.rmtree(self.out)
        self.assertEqual({r[2]["filename"] for r in self.make(raw=(self.rows(text.replace('"boot.img"', '"kario-boot.img"')),))
                          if r[3].startswith("boot")}, {"kario-boot.img"})
        shutil.rmtree(self.out)
        self.refused("vbmeta_a: boot.img would be both", raw=(self.rows(text.replace('filename="vbmeta.img"', 'filename="boot.img"')),))
        self.refused("boot_a: ", "names the file '../boot.img', not a plain name of its own",
                     raw=(self.rows(text.replace('filename="boot.img"', 'filename="../boot.img"')),))
        self.refused("names the file 'SHA256SUMS'", raw=(self.rows(text.replace('filename="boot.img"', 'filename="SHA256SUMS"')),))

    def test_the_vendors_rows_without_karios_files(self):
        self.make(vendor=True)
        self.make(out=os.path.join(self.dir, "plain"))
        self.assertEqual(sorted(os.listdir(self.out)), ["SHA256SUMS", "boot.img", "kario-rawprogram0.xml",
                                                        "qcm6490-ref-rawprogram0.xml", "super.img", "vbmeta.img",
                                                        "vbmeta_system.img"])
        # Every byte as ptool wrote it but the file in each of Kario's rows (state's was empty already).
        with open(RAW, "rb") as f:
            raw = f.read().splitlines(keepends=True)
        with open(os.path.join(self.out, "qcm6490-ref-rawprogram0.xml"), "rb") as f:
            got = f.read().splitlines(keepends=True)
        ours = re.compile(rb'label="(%s)"' % b"|".join(k.encode() for k in KARIO))
        self.assertEqual(got, [re.sub(rb'filename="[^"]*"', b'filename=""', s) if ours.search(s) else s for s in raw])
        self.assertEqual(sum(a != b for a, b in zip(got, raw)), 7)
        vendor = {e.get("label"): e.attrib
                  for e in ET.parse(os.path.join(self.out, "qcm6490-ref-rawprogram0.xml")).getroot().iter("program")}
        for label, row in ((e.get("label"), e.attrib) for e in ET.parse(RAW).getroot().iter("program")):
            self.assertEqual(vendor.pop(label), dict(row, filename="") if label in KARIO else row)
        self.assertEqual(vendor, {})
        # Kario's own rows as without the option; the vendor's file in the sums.
        self.assertEqual(read(os.path.join(self.out, "kario-rawprogram0.xml")),
                         read(os.path.join(self.dir, "plain", "kario-rawprogram0.xml")))
        sums = dict(reversed(s.split("  ")) for s in read(os.path.join(self.out, "SHA256SUMS")).splitlines())
        self.assertEqual(sorted(sums), sorted(set(os.listdir(self.out)) - {"SHA256SUMS"}))
        self.assertEqual(sums["qcm6490-ref-rawprogram0.xml"],
                         sha(os.path.join(self.out, "qcm6490-ref-rawprogram0.xml")))

    def test_the_vendors_rows_keep_every_other_byte(self):
        boot_a = 'filename="boot.img" sparse="false" start_byte_hex="0x2188000"'
        text = (read(RAW).replace("\n", "\r\n")
                .replace("<!--NOTE: Sector size is 4096bytes-->", '<!--NOTE: <program label="boot_a" filename="boot.img"/>-->')
                .replace(boot_a, boot_a.replace('"boot.img"', "'boot.img'"))
                .replace('filename="vbmeta.img"', 'filename = "vbmeta.img"', 1)
                .replace('<program start_sector="24968"', '''<program note=" filename='old.img'" start_sector="24968"''')
                .replace('filename="" sparse="false" start_byte_hex="0x8000"',
                         'filename="persist.bin" sparse="false" start_byte_hex="0x8000"'))
        path = self.rows(text)
        self.make(raw=(path,), vendor=True)
        want = (text.replace("filename='boot.img'", "filename=''").replace('filename = "vbmeta.img"', 'filename = ""', 1)
                .splitlines(keepends=True))
        want = "".join(re.sub('filename="[^"]*"', 'filename=""', s) if s.lstrip().startswith("<program") and
                       re.search('label="(%s)"' % "|".join(KARIO), s) else s for s in want)
        with open(os.path.join(self.out, os.path.basename(path)), "rb") as f:
            got = f.read()
        self.assertEqual(got, want.encode())
        self.assertIn(b'<!--NOTE: <program label="boot_a" filename="boot.img"/>-->\r\n', got)
        self.assertIn(b'filename="persist.bin"', got)
        self.assertIn(b'''<program note=" filename='old.img'" start_sector="24968"''', got)
        self.assertIn(b'filename="" sparse="false" start_byte_hex="0x6188000"', got)
        self.assertEqual(got.count(b"\r\n"), text.count("\r\n"))

    def test_a_file_name_the_vendor_uses_too(self):
        misc = next(s for s in read(RAW).splitlines() if 'label="misc"' in s)
        self.refused("boot_a: ", "names 'boot.img' for it, and for the vendor's misc too: the line would find one file under "
                     "that name for both", "boot_b: ",
                     raw=(self.changed(misc, misc.replace('filename=""', 'filename="boot.img"')),))
        self.refused("super: ", "names 'gpt_main0.bin' for it, and for the vendor's PrimaryGPT too",
                     raw=(self.changed('filename="super.img"', 'filename="gpt_main0.bin"'),))
        # A file of the vendor's own for its own partition.
        path = self.changed(misc, misc.replace('filename=""', 'filename="misc.img"'))
        self.make(raw=(path,), vendor=True)
        self.assertIn('filename="misc.img"', read(os.path.join(self.out, os.path.basename(path))))

    def test_no_file_for_the_partition_kario_erases(self):
        state = next(s for s in read(RAW).splitlines() if 'label="state"' in s)
        self.refused("state: ", "names the file 'state.img' for it, but Kario only erases it",
                     raw=(self.changed(state, state.replace('filename=""', 'filename="state.img"')),))

    def test_the_vendors_file_names(self):
        def named(sub, name, text):
            os.makedirs(os.path.join(self.dir, sub), exist_ok=True)
            path = os.path.join(self.dir, sub, name)
            with open(path, "w") as f:
                f.write(text)
            return path
        empty = '<?xml version="1.0" ?>\n<data>\n</data>\n'
        for name in ("rawprogram0.xml", "boot.img", "kario-rawprogram1.xml", "SHA256SUMS"):
            bad = self.refused(f"the package has a file {name} already",
                               raw=(named("a", "rawprogram0.xml", read(RAW)), named("b", name, empty)), vendor=True)
            self.assertNotIn("a/rawprogram0.xml", bad)
        self.make(raw=(named("a", "rawprogram0.xml", read(RAW)), named("b", "rawprogram1.xml", empty)), vendor=True)
        self.assertEqual(read(os.path.join(self.out, "rawprogram1.xml")), empty)

    def test_a_new_directory_each_time(self):
        self.make()
        before = sorted(os.listdir(self.out))
        with self.assertRaisesRegex(sku.Bad, "out exists: every package goes into a new directory"):
            self.make()
        self.assertEqual(sorted(os.listdir(self.out)), before)

    def test_files_that_are_not_ptools(self):
        for text, want in (("<data>", "no element found"), ("<configuration/>", "<configuration>, ptool's rawprogram is a <data>")):
            with self.assertRaisesRegex(sku.Bad, want):
                self.make(raw=(self.rows(text),))
        p = self.board["partitions"]
        userdata = dict(p, layout="userdata", part=[q for q in p["part"] if q["role"] not in ("root", "super")])
        with self.assertRaisesRegex(sku.Bad, "board qcm6490-ref: a factory package is for the A/B layout"):
            self.make(board=dict(self.board, partitions=userdata))

    def test_the_command(self):
        args = ["--board", "qcm6490-ref", "--partition-xml", XML, "--rawprogram", RAW, "--deploy", self.deploy, self.out]
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(factorypkg.main(args), 0)
        self.assertIn("boot_a             LUN 0 sector      8584 program boot.img\n", out.getvalue())
        self.assertIn("state              LUN 0 sector   2138568 erase   \n", out.getvalue())
        self.assertIn(f"factorypkg: {self.out}: 4 images, 8 rows, SHA256SUMS\n", out.getvalue())
        err = io.StringIO()
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(err):
            self.assertEqual(factorypkg.main(args), 1)
            with self.assertRaises(SystemExit) as e:
                factorypkg.main(args[2:])
        self.assertEqual(e.exception.code, 2)
        self.assertIn(f"factorypkg: {self.out} exists", err.getvalue())
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(factorypkg.main(args[:-1] + ["--vendor-rows", self.out + "2"]), 0)
        self.assertIn("\nqcm6490-ref-rawprogram0.xml the vendor's rows, without a file for Kario's partitions\n", out.getvalue())
        self.assertIn(f"factorypkg: {self.out}2: 4 images, 8 rows, 1 of the vendor's rawprogram files, SHA256SUMS\n",
                      out.getvalue())


if __name__ == "__main__":
    unittest.main()
