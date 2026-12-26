"""Tests of tools/cratelicenses.py: crates' SPDX licences in bitbake's
syntax; the crates a program is built from (not the dev-dependencies, the
other platforms' or the tree's own); the licence files of a crate's root;
the .inc written from a crate list (a stand-in cargo answers metadata as
the real one would) and read back; and its digest: what changes the crates
makes it stale, Cargo.toml's comments and profiles do not.

    python3 -m unittest tools/cratelicenses_test.py
"""
import hashlib
import importlib.util
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("cratelicenses", os.path.join(HERE, "cratelicenses.py"))
cl = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(cl)

REGISTRY = "registry+https://github.com/rust-lang/crates.io-index"
ARM, X86 = cl.TARGETS

FAKE_CARGO = r'''#!/usr/bin/env python3
import os, sys
args = sys.argv[1:]
with open(os.environ["FAKE_CARGO_LOG"], "a") as f:
    f.write(" ".join(args) + "\n")
if os.environ.get("FAKE_CARGO_OFFLINE"):
    sys.exit("error: failed to download from `https://static.crates.io/api/v1/crates/a/1.0.0/download`")
triple = args[args.index("--filter-platform") + 1]
with open(os.path.join(os.environ["FAKE_CARGO_META"], triple + ".json")) as f:
    sys.stdout.write(f.read())
'''

CARGO_TOML = """[package]
name = "phone-paint"
version = "0.1.0"
license = "Apache-2.0"

[dependencies]
a = "1"
local-helper = { path = "helper" }

[target.'cfg(target_arch = "aarch64")'.dependencies]
e = "1"

[target.'cfg(target_arch = "x86_64")'.dependencies]
f = "1"

[target.'cfg(windows)'.dependencies]
w = "1"

[dev-dependencies]
c = "1"

[profile.release]
opt-level = 3
"""

# What a comment, a description and a profile make of the same manifest.
CARGO_TOML_EDITED = CARGO_TOML.replace('license = "Apache-2.0"', 'license = "Apache-2.0"\ndescription = "The renderer"') \
    .replace("opt-level = 3", "opt-level = 2\n# Smaller.\nlto = true")


def lock_entry(name, ver, deps=(), registry=True):
    out = f'[[package]]\nname = "{name}"\nversion = "{ver}"\n'
    if registry:
        out += f'source = "{REGISTRY}"\nchecksum = "{hashlib.sha256(name.encode()).hexdigest()}"\n'
    if deps:
        out += "dependencies = [\n" + "".join(f' "{d}",\n' for d in deps) + "]\n"
    return out + "\n"


CARGO_LOCK = "version = 4\n\n" + "".join([
    lock_entry("a", "1.0.0", ["b"]),
    lock_entry("b", "1.0.0"),
    lock_entry("c", "1.0.0", ["d"]),
    lock_entry("d", "1.0.0"),
    lock_entry("e", "1.0.0"),
    lock_entry("f", "1.0.0"),
    lock_entry("g", "2.1.0"),
    lock_entry("local-helper", "0.1.0", ["g"], registry=False),
    lock_entry("phone-paint", "0.1.0", ["a", "c", "e", "f", "local-helper", "w"], registry=False),
    lock_entry("w", "1.0.0"),
])

# Each crate's licence and files: a has two texts (and a source file
# whose name starts as one's would, and a NOTICE, which phone-licenses
# finds on its own); b REUSE's LICENSES/; e a COPYING and an UNLICENSE;
# f none; g its Cargo.toml's license-file only.
CRATES = {
    "a": ("MIT OR Apache-2.0", {"LICENSE-MIT": "MIT text a\n", "LICENSE-APACHE": "Apache text\n", "license.rs": "fn x() {}\n",
                                "NOTICE": "a notice\n", "src/LICENSE": "not at the root\n"}),
    "b": ("Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT", {"LICENSES/MIT.txt": "MIT text b\n",
                                                                  "LICENSES/Apache-2.0.txt": "Apache text\n"}),
    "c": ("MIT", {"LICENSE": "c\n"}),
    "d": ("MIT", {"LICENSE": "d\n"}),
    "e": ("Unlicense OR MIT", {"COPYING": "e copying\n", "UNLICENSE": "e unlicense\n"}),
    "f": ("Zlib", {}),
    "g": ("(MIT OR Apache-2.0) AND Unicode-3.0", {"legal/TERMS.txt": "g terms\n"}),
    "w": ("MIT", {"LICENSE": "w\n"}),
}
VERSION = {"g": "2.1.0"}


class Expressions(unittest.TestCase):
    def test_spdx_in_bitbake_syntax(self):
        for spdx, want in [
            ("MIT", "MIT"),
            ("MIT OR Apache-2.0", "Apache-2.0 | MIT"),
            ("MIT/Apache-2.0", "Apache-2.0 | MIT"),
            ("MIT or Apache-2.0", "Apache-2.0 | MIT"),
            ("Apache-2.0 OR MIT OR Apache-2.0", "Apache-2.0 | MIT"),
            ("Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT", "Apache-2.0 | Apache-2.0-with-LLVM-exception | MIT"),
            ("(MIT OR Apache-2.0) AND Unicode-3.0", "(Apache-2.0 | MIT) & Unicode-3.0"),
            ("MIT OR (Apache-2.0 OR Zlib)", "Apache-2.0 | MIT | Zlib"),
            ("MIT AND (BSD-3-Clause AND MIT)", "BSD-3-Clause & MIT"),
            ("Zlib OR Apache-2.0 AND MIT", "(Apache-2.0 & MIT) | Zlib"),
            ("GPL-3.0-only OR LicenseRef-Slint-Royalty-free-2.0 OR LicenseRef-Slint-Software-3.0", "GPL-3.0-only"),
            ("(LicenseRef-X AND MIT) OR ISC", "ISC"),
        ]:
            with self.subTest(spdx=spdx):
                self.assertEqual(cl.yocto(spdx), want)

    def test_what_bitbake_has_no_name_for(self):
        for spdx in ["LicenseRef-Proprietary", "MIT AND LicenseRef-X", "LicenseRef-A OR LicenseRef-B"]:
            with self.subTest(spdx=spdx), self.assertRaisesRegex(ValueError, "bitbake has no name for"):
                cl.yocto(spdx)

    def test_malformed(self):
        for spdx in ["MIT OR", "(MIT", "MIT Apache-2.0", "AND MIT", "MIT)", ""]:
            with self.subTest(spdx=spdx), self.assertRaises(ValueError):
                cl.yocto(spdx)

    def test_all_crates_each_term_once(self):
        self.assertEqual(cl.combined(["MIT OR Apache-2.0", "Apache-2.0 OR MIT", "MIT", "(MIT OR Apache-2.0) AND Unicode-3.0"]),
                         ["(Apache-2.0 | MIT)", "MIT", "Unicode-3.0"])
        self.assertEqual(cl.names("(Apache-2.0 | MIT) & Unicode-3.0"), ["Apache-2.0", "MIT", "Unicode-3.0"])


class Fixture(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="cratelicenses-test-")
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.tree = os.path.join(self.tmp, "tree")
        self.crate = os.path.join(self.tree, "paint")
        self.recipe = os.path.join(self.tree, "recipe")
        for d in ("tools", "paint/helper", "recipe"):
            os.makedirs(os.path.join(self.tree, d))
        shutil.copy(os.path.join(HERE, "cratelicenses.py"), os.path.join(self.tree, "tools"))
        self.write("paint/Cargo.toml", CARGO_TOML)
        self.write("paint/Cargo.lock", CARGO_LOCK)
        self.registry = os.path.join(self.tmp, "registry")
        for name, (_, files) in CRATES.items():
            root = self.crate_dir(name)
            os.makedirs(root)
            with open(os.path.join(root, "Cargo.toml"), "w") as f:
                f.write(f'[package]\nname = "{name}"\n')
            for rel, text in files.items():
                os.makedirs(os.path.dirname(os.path.join(root, rel)), exist_ok=True)
                with open(os.path.join(root, rel), "w") as f:
                    f.write(text)
        self.meta = os.path.join(self.tmp, "meta")
        os.makedirs(self.meta)
        for triple in cl.TARGETS:
            with open(os.path.join(self.meta, triple + ".json"), "w") as f:
                json.dump(self.metadata(triple), f)
        bindir = os.path.join(self.tmp, "bin")
        os.makedirs(bindir)
        with open(os.path.join(bindir, "cargo"), "w") as f:
            f.write(FAKE_CARGO)
        os.chmod(os.path.join(bindir, "cargo"), 0o755)
        self.log = os.path.join(self.tmp, "cargo.log")
        self.env = dict(os.environ, PATH=bindir + os.pathsep + os.environ["PATH"], FAKE_CARGO_LOG=self.log,
                        FAKE_CARGO_META=self.meta)

    def write(self, rel, text):
        with open(os.path.join(self.tree, rel), "w") as f:
            f.write(text)

    def crate_dir(self, name):
        return os.path.join(self.registry, f"{name}-{VERSION.get(name, '1.0.0')}")

    def metadata(self, triple):
        """cargo metadata --filter-platform triple of the fixture: e only
        on arm64, f only on x86-64, w (Windows) on neither; c a
        dev-dependency, b a's build dependency."""
        def pid(name):
            if name in ("phone-paint", "local-helper"):
                return f"path+file://{self.crate}#{name}@0.1.0"
            return f"{REGISTRY}#{name}@{VERSION.get(name, '1.0.0')}"

        def dep(name, kind=None):
            return {"name": name, "pkg": pid(name), "dep_kinds": [{"kind": kind, "target": None}]}

        deps = {
            "phone-paint": [dep("a"), dep("c", "dev"), dep("local-helper")] + [dep("e" if triple == ARM else "f")],
            "local-helper": [dep("g")],
            "a": [dep("b", "build")],
            "c": [dep("d")],
        }
        names = ["phone-paint", "local-helper", "a", "b", "c", "d", "g", "e" if triple == ARM else "f"]
        packages = []
        for n in names:
            p = {"id": pid(n), "name": n, "version": VERSION.get(n, "1.0.0"), "source": None, "license": "Apache-2.0",
                 "license_file": None, "manifest_path": os.path.join(self.crate, "Cargo.toml")}
            if n not in ("phone-paint", "local-helper"):
                p.update(source=REGISTRY, license=CRATES[n][0], manifest_path=os.path.join(self.crate_dir(n), "Cargo.toml"))
            if n == "g":
                p["license_file"] = "legal/TERMS.txt"
            packages.append(p)
        return {"packages": packages, "workspace_members": [pid("phone-paint")],
                "resolve": {"root": pid("phone-paint"), "nodes": [{"id": pid(n), "deps": deps.get(n, [])} for n in names]}}

    def run_tool(self, *args, **env):
        return subprocess.run([sys.executable, os.path.join(self.tree, "tools", "cratelicenses.py"), *args],
                              cwd=self.tree, env=dict(self.env, **env), capture_output=True, text=True)

    def generate(self, *features, **env):
        return self.run_tool(*features, "paint", "recipe", "phone-paint", **env)

    def checks(self, *features):
        return self.run_tool("--check", *features, "paint", "recipe", "phone-paint").returncode == 0

    def inc(self):
        try:
            with open(os.path.join(self.recipe, "phone-paint-licenses.inc")) as f:
                return f.read()
        except FileNotFoundError:
            return None

    def calls(self):
        try:
            with open(self.log) as f:
                return f.read()
        except FileNotFoundError:
            return ""


def md5(text):
    return hashlib.md5(text.encode()).hexdigest()


class Crates(Fixture):
    def test_the_crates_built_on_either_platform(self):
        built = cl.crates([self.metadata(t) for t in cl.TARGETS])
        self.assertEqual([(c[0], c[1]) for c in built], [("a", "1.0.0"), ("b", "1.0.0"), ("e", "1.0.0"), ("f", "1.0.0"),
                                                          ("g", "2.1.0")],
                         "not the dev-dependency c nor d under it, not w, not the tree's phone-paint and local-helper")

    def test_the_licence_files_of_a_crate(self):
        got = {c[0]: [f for f, _ in c[3]] for c in cl.crates([self.metadata(t) for t in cl.TARGETS])}
        self.assertEqual(got, {"a": ["LICENSE-APACHE", "LICENSE-MIT"], "b": ["LICENSES/Apache-2.0.txt", "LICENSES/MIT.txt"],
                               "e": ["COPYING", "UNLICENSE"], "f": [], "g": ["legal/TERMS.txt"]})

    def test_a_crate_without_a_licence(self):
        meta = [self.metadata(t) for t in cl.TARGETS]
        for m in meta:
            for p in m["packages"]:
                if p["name"] == "b":
                    p["license"] = None
        with self.assertRaises(SystemExit) as e:
            cl.crates(meta)
        self.assertIn("b 1.0.0 names no licence", str(e.exception))


class Generate(Fixture):
    def test_the_crate_list_as_an_inc(self):
        r = self.generate()
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("5 crates, 7 licence files, 3 not built", r.stdout)
        for c in self.calls().splitlines():
            self.assertIn("--locked", c)
        self.assertEqual(sorted(c.split("--filter-platform ")[1].split()[0] for c in self.calls().splitlines()),
                         sorted(cl.TARGETS))
        dig = cl.digest(self.crate, [])
        v = "${CARGO_VENDORING_DIRECTORY}"
        mit_apache = "MIT+OR+Apache-2.0"
        llvm = "Apache-2.0+WITH+LLVM-exception+OR+Apache-2.0+OR+MIT"
        self.assertEqual(self.inc(), f"""# Generated by tools/cratelicenses.py from paint/Cargo.lock; do not edit.
# Cargo.lock + Cargo.toml: {dig}
#
# The crates cargo links in on Linux and their licences (Cargo.toml's, SPDX):
# crate a 1.0.0: MIT OR Apache-2.0
# crate b 1.0.0: Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT
# crate e 1.0.0: Unlicense OR MIT
# crate f 1.0.0: Zlib (no licence file)
# crate g 2.1.0: (MIT OR Apache-2.0) AND Unicode-3.0
# Cargo.lock's crates for other platforms or for tests only:
# not built: c 1.0.0
# not built: d 1.0.0
# not built: w 1.0.0

LICENSE += "& (Apache-2.0 | Apache-2.0-with-LLVM-exception | MIT) & (Apache-2.0 | MIT) & (MIT | Unlicense) & Unicode-3.0 & Zlib"

LIC_FILES_CHKSUM += "\\
    file://{v}/a-1.0.0/LICENSE-APACHE;md5={md5('Apache text\n')};spdx={mit_apache} \\
    file://{v}/a-1.0.0/LICENSE-MIT;md5={md5('MIT text a\n')};spdx={mit_apache} \\
    file://{v}/b-1.0.0/LICENSES/Apache-2.0.txt;md5={md5('Apache text\n')};spdx={llvm} \\
    file://{v}/b-1.0.0/LICENSES/MIT.txt;md5={md5('MIT text b\n')};spdx={llvm} \\
    file://{v}/e-1.0.0/COPYING;md5={md5('e copying\n')};spdx=Unlicense+OR+MIT \\
    file://{v}/e-1.0.0/UNLICENSE;md5={md5('e unlicense\n')};spdx=Unlicense+OR+MIT \\
    file://{v}/g-2.1.0/legal/TERMS.txt;md5={md5('g terms\n')};spdx=%28MIT+OR+Apache-2.0%29+AND+Unicode-3.0 \\
"
""")
        self.assertTrue(self.checks())

    def test_read_back(self):
        self.assertEqual(self.generate().returncode, 0)
        built, not_built = cl.read_inc(self.inc())
        self.assertEqual(built, {("a", "1.0.0"): ("MIT OR Apache-2.0", True),
                                 ("b", "1.0.0"): ("Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT", True),
                                 ("e", "1.0.0"): ("Unlicense OR MIT", True), ("f", "1.0.0"): ("Zlib", False),
                                 ("g", "2.1.0"): ("(MIT OR Apache-2.0) AND Unicode-3.0", True)})
        self.assertEqual(not_built, {("c", "1.0.0"), ("d", "1.0.0"), ("w", "1.0.0")})
        self.assertEqual(set(built) | not_built, cl.lock_crates(os.path.join(self.crate, "Cargo.lock")))

    def test_features(self):
        self.assertEqual(self.generate("--features", "kms").returncode, 0)
        self.assertIn("--features kms", self.calls())
        self.assertTrue(self.checks("--features", "kms"))
        self.assertFalse(self.checks(), "built without the feature, other crates may be")

    def test_a_licence_bitbake_has_no_name_for(self):
        for triple in cl.TARGETS:
            meta = self.metadata(triple)
            for p in meta["packages"]:
                if p["name"] == "a":
                    p["license"] = "LicenseRef-a-1.0"
            with open(os.path.join(self.meta, triple + ".json"), "w") as f:
                json.dump(meta, f)
        r = self.generate()
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("a 1.0.0", r.stderr)
        self.assertIn("LicenseRef-a-1.0", r.stderr)
        self.assertIsNone(self.inc())

    def test_without_cargo_or_the_crates(self):
        r = self.generate(FAKE_CARGO_OFFLINE="1")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("cargo fetch in paint", r.stderr)
        self.assertIsNone(self.inc())
        empty = os.path.join(self.tmp, "empty")
        os.makedirs(empty)
        r = self.generate(PATH=empty)
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("no cargo on PATH", r.stderr)


class Digest(Fixture):
    def test_what_does_not_choose_crates_keeps_the_file(self):
        self.assertEqual(self.generate().returncode, 0)
        self.write("paint/Cargo.toml", CARGO_TOML_EDITED)
        self.write("paint/Cargo.lock", CARGO_LOCK.replace("version = 4", "# This file is automatically @generated by Cargo.\nversion = 4"))
        self.assertTrue(self.checks(), "comments, the description, the profiles and the lock file's format")

    def test_what_chooses_crates_makes_it_stale(self):
        self.assertEqual(self.generate().returncode, 0)
        for name, text in [
            ("paint/Cargo.lock", CARGO_LOCK.replace('name = "b"\nversion = "1.0.0"', 'name = "b"\nversion = "1.0.1"')),
            ("paint/Cargo.lock", CARGO_LOCK + lock_entry("h", "1.0.0")),
            ("paint/Cargo.toml", CARGO_TOML.replace('a = "1"', 'a = { version = "1", features = ["x"] }')),
            ("paint/Cargo.toml", CARGO_TOML + '\n[features]\ngpu = ["dep:a"]\n'),
        ]:
            with self.subTest(name=name, text=text):
                self.write(name, text)
                r = self.run_tool("--check", "paint", "recipe", "phone-paint")
                self.assertEqual(r.returncode, 1)
                self.assertIn("run make crate-licenses", r.stderr)
                self.write("paint/Cargo.toml", CARGO_TOML)
                self.write("paint/Cargo.lock", CARGO_LOCK)
                self.assertTrue(self.checks())

    def test_no_file_yet(self):
        self.assertFalse(self.checks())


class Ensure(Fixture):
    def ensure(self, **env):
        return self.run_tool("--ensure", "paint", "recipe", "phone-paint", **env)

    def test_a_current_file_is_left_alone(self):
        self.assertEqual(self.generate().returncode, 0)
        before = self.calls()
        r = self.ensure(FAKE_CARGO_OFFLINE="1")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.calls(), before, "no cargo run")

    def test_a_stale_file_is_written_again(self):
        self.assertEqual(self.generate().returncode, 0)
        self.write("paint/Cargo.lock", CARGO_LOCK + lock_entry("h", "1.0.0"))
        r = self.ensure()
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("writing it again", r.stderr)
        self.assertIn("# not built: h 1.0.0", self.inc())
        self.assertTrue(self.checks())


if __name__ == "__main__":
    unittest.main()
