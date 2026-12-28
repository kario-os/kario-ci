"""Tests of scripts/statefile-check.py, which refuses code (Go, C and C++,
Rust, the phone image's shell scripts) writing files past package statefile
unless scripts/statefile-allow.txt lists the write, on temporary git
repositories.

    python3 -m unittest scripts/statefile_check_test.py
"""
import importlib.util
import os
import shutil
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("statefile_check", os.path.join(HERE, "statefile-check.py"))
sc = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(sc)

GIT_ENV = dict(os.environ, GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")

SAVE = """package shell

import "os"

func (c *Core) saveThing(raw []byte) error {
	// os.WriteFile(path) in a comment is no write.
	_ = "os.WriteFile(" + "http://x"
	f, _ := os.OpenFile(c.path, os.O_RDONLY|os.O_CLOEXEC, 0)
	f.Close()
	return os.WriteFile(c.path, raw, 0o600)
}

func other() error {
	return statefile.Write("x", nil, 0o600)
}
"""

C = """#include <fcntl.h>

/* rename(a, b) in a comment is no write,
 * nor is fopen(p, "w") here. */
static int save(const char *tmp, const char *path)
{
	int fd = open(tmp, O_WRONLY | O_CREAT | O_TRUNC, 0600);
	int rd = open(path, O_RDONLY | O_CLOEXEC);
	FILE *r = fopen(path, "rb"), *w = fopen(tmp, "wbe");
	FILE *m = fopen(tmp, mode);
	puts("cannot rename(this)");
	dev.open(path);
	return rename(tmp,
		      path);
}

void Store::keep(const std::string& p) {
	std::ifstream in(p);
	std::ofstream out(p + ".tmp");
	int fd = ::open(p.c_str(),
			O_RDWR);
	fs::rename(p + ".tmp", p, ec);
}
"""

RUST = """use std::fs::{self, File, OpenOptions};

// fs::write(path) in a comment is no write.
pub fn save<'a>(path: &'a str, data: &[u8]) -> std::io::Result<()> {
    let _ = "File::create(";
    let _ = File::open(path)?;
    let _ = OpenOptions::new().read(true).open(path)?;
    fs::write(path, data)?;
    let mut f = OpenOptions::new()
        .create(true)
        .append(true)
        .open(path)?;
    std::fs::rename(path, path)
}

fn other(c: char) -> bool {
    c == '"' || File::create("x").is_ok()
}
"""

SCRIPT = """#!/bin/sh
# mv "$a" "$b" in a comment is no write.
save() {
	printf 'slot=%s\\n' "$1" > "$f.new" && sync && mv "$f.new" "$f" && sync
	echo "said" > /dev/kmsg 2> /dev/null
	echo "a > b; mv x y" >&2
	cp "$f" /run/phone/copy
	dd if=/dev/zero of="$f.fill" bs=1M 2>/dev/null
	dd if="$f" of=/dev/null
	awk '
		NR > 1 { print $1 > "/x" }
	' "$f"
	n=$((n > 3 ? 1 : 0))
}
case "$1" in
install)
	cat "$2" | tee "$log" >> "$out"
	;;
esac
"""


class Check(unittest.TestCase):
    def setUp(self):
        self.repo = tempfile.mkdtemp(prefix="statefile-check-")
        self.addCleanup(shutil.rmtree, self.repo)
        subprocess.run(["git", "-C", self.repo, "init", "-q"], env=GIT_ENV, check=True)

    def write(self, path, text):
        p = os.path.join(self.repo, path)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "w", encoding="utf-8") as f:
            f.write(text)

    def test_a_direct_write_not_listed_fails(self):
        self.write("shell/thing.go", SAVE)
        bad = sc.check(self.repo, "")
        self.assertEqual(len(bad), 1, bad)
        self.assertIn("shell/thing.go:10: saveThing: os.WriteFile", bad[0])
        self.assertIn("'shell/thing.go:saveThing 1 <kind>'", bad[0])

    def test_a_listed_write_passes(self):
        self.write("shell/thing.go", SAVE)
        self.assertEqual(sc.check(self.repo, "shell/thing.go:saveThing 1 run  # the run directory\n"), [])

    def test_one_more_than_listed_fails(self):
        self.write("shell/thing.go", SAVE.replace("return os.WriteFile", "_ = os.Rename(a, b)\n\treturn os.WriteFile"))
        bad = sc.check(self.repo, "shell/thing.go:saveThing 1 run\n")
        self.assertEqual(len(bad), 2, bad)
        self.assertTrue(all("2 in saveThing, 1 listed" in b for b in bad), bad)
        self.assertEqual(sc.check(self.repo, "shell/thing.go:saveThing 1 run\nshell/thing.go:saveThing 1 aside\n"), [])

    def test_an_entry_the_code_no_longer_needs_fails(self):
        self.write("shell/thing.go", SAVE)
        bad = sc.check(self.repo, "shell/thing.go:saveThing 2 run\nshell/gone.go:load 1 aside\n")
        self.assertEqual(len(bad), 2, bad)
        self.assertIn("lists 1 direct writes, the code has 0: remove it", bad[0])
        self.assertIn("lists 2 direct writes, the code has 1: lower it", bad[1])

    def test_listed_directories_tests_and_vendor_are_not_read(self):
        self.write("tools/gen/main.go", SAVE)
        self.write("shell/thing_test.go", SAVE)
        self.write("vendor/x/y.go", SAVE)
        self.write("shell/testdata/z.go", SAVE)
        self.assertEqual(sc.check(self.repo, "tools/ host\n"), [])

    def test_writing_opens_count_and_reading_ones_do_not(self):
        self.write("hal/dev.go", "package hal\n\nfunc open(p string) {\n"
                   "\tos.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)\n"
                   "\tos.OpenFile(p, os.O_RDWR, 0)\n"
                   "\tos.OpenFile(p, e.flag, 0)\n"
                   "\tos.Create(p)\n\tos.CreateTemp(d, p)\n}\n")
        bad = sc.check(self.repo, "")
        self.assertEqual([b.split(": ")[2].split(" ")[0] for b in bad],
                         ["os.OpenFile", "os.OpenFile", "os.Create", "os.CreateTemp"])

    def test_an_os_roots_writes_count(self):
        self.write("shell/stick.go", "package shell\n\n"
                   "func save(dir string) {\n"
                   "\troot, err := os.OpenRoot(dir)\n"
                   "\tsub, _ := root.OpenRoot(\"a\")\n"
                   "\tsub.Create(\"x\")\n"
                   "\troot.Open(\"y\")\n"
                   "\troot.OpenFile(\"y\", os.O_RDONLY, 0)\n"
                   "\tc.db.Create(\"z\")\n"
                   "}\n\n"
                   "func (l *lib) root() (*os.Root, error) { return os.OpenRoot(l.dir) }\n\n"
                   "func keep(l *lib, f *os.Root) {\n"
                   "\tr, _ := l.root()\n"
                   "\tr.Rename(\"a\", \"b\")\n"
                   "\tf.WriteFile(\"c\", nil, 0o600)\n"
                   "\t// root.Create(\"d\") in a comment is no write.\n"
                   "}\n")
        bad = sc.check(self.repo, "")
        self.assertEqual(self.sites(bad), [(6, "save", "root.Create"), (16, "keep", "root.Rename"),
                                           (17, "keep", "root.WriteFile")])
        self.write("shell/plain.go", "package shell\n\nfunc make(c *Core) {\n\tc.db.Create(\"z\")\n}\n")
        self.assertEqual(len(sc.check(self.repo, "shell/stick.go:save 1 whole\nshell/stick.go:keep 2 whole\n")), 0)

    def sites(self, bad):
        """(line, function, call) of each write a check found."""
        out = []
        for b in bad:
            at, func, rest = b.split(": ", 2)
            out.append((int(at.rsplit(":", 1)[1]), func, rest.split(" ", 1)[0]))
        return sorted(out)

    def test_c_and_cpp_writes_count(self):
        self.write("telephonyd/src/store.cpp", C)
        bad = sc.check(self.repo, "")
        self.assertEqual(self.sites(bad), [(7, "save", "open"), (9, "save", "fopen"), (10, "save", "fopen"),
                                           (13, "save", "rename"), (19, "keep", "ofstream"), (20, "keep", "open"),
                                           (22, "keep", "rename")])
        self.assertIn("telephonyd/src/statefile.cpp", bad[0])
        self.assertEqual(sc.check(self.repo, "telephonyd/src/store.cpp:save 4 whole\n"
                                             "telephonyd/src/store.cpp:keep 3 whole\n"), [])

    def test_rust_writes_count(self):
        self.write("paint/src/save.rs", RUST)
        bad = sc.check(self.repo, "")
        self.assertEqual(self.sites(bad), [(8, "save", "fs::write"), (9, "save", "OpenOptions::new"),
                                           (13, "save", "fs::rename"), (17, "other", "File::create")])

    def test_the_phone_images_scripts_count(self):
        path = "yocto/meta-phone/recipes-phone/phone-x/files/thing"
        self.write(path, SCRIPT)
        bad = sc.check(self.repo, "")
        self.assertEqual(self.sites(bad), [(4, "save", "mv"), (4, "save", "redirect"), (8, "save", "dd"),
                                           (17, "-", "redirect"), (17, "-", "tee")])
        self.assertIn("(the file, sync, mv, sync)", bad[0])
        self.assertEqual(sc.check(self.repo, f"{path}:save 3 whole\n{path}:- 2 run\n"), [])

    def test_a_sourced_script_counts_and_others_do_not(self):
        sourced = "# helpers, sourced by another script\nkeep() {\n\techo x > \"$1\"\n}\n"
        self.write("yocto/meta-phone/recipes-phone/phone-x/files/helpers", sourced)
        self.write("yocto/meta-phone/recipes-phone/phone-x/files/phone-x.conf", "# not a script\nx() {\n")
        self.write("yocto/meta-phone/files/tool.py", "#!/usr/bin/env python3\nopen(p, 'w') > x\n")
        self.write("yocto/qemu-run.sh", SCRIPT)
        self.write("tools/x.sh", SCRIPT)
        bad = sc.check(self.repo, "")
        self.assertEqual(len(bad), 1, bad)
        self.assertIn("phone-x/files/helpers:3: keep: redirect", bad[0])

    def test_a_line_the_list_cannot_read_fails(self):
        bad = sc.check(self.repo, "shell/thing.go:saveThing one run\nshell/ state\nshell/x.go:f 1 nonsense\n")
        self.assertEqual(len(bad), 3, bad)
        self.assertTrue(all("not 'dir/ kind'" in b for b in bad), bad)

    def test_the_repository_passes(self):
        root = os.path.dirname(HERE)
        with open(os.path.join(root, sc.ALLOW), encoding="utf-8") as f:
            self.assertEqual(sc.check(root, f.read()), [])


if __name__ == "__main__":
    unittest.main()
