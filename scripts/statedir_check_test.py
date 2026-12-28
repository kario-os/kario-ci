"""Tests of scripts/statedir-check.py, which refuses code keeping a name at
the state directory's top that no directory of datacrypt/classes.txt
holds, unless scripts/statedir-allow.txt lists it, and the keystore's class
files joined to its top, on temporary git repositories.

    python3 -m unittest scripts/statedir_check_test.py
"""
import importlib.util
import os
import shutil
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("statedir_check", os.path.join(HERE, "statedir-check.py"))
sc = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(sc)

GIT_ENV = dict(os.environ, GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")

CLASSES = """# the list
keystore     none  phone-keystored.service
keystore/de  de    phone-keystored.service
keystore/ce  ce    phone-keystored.service
shell        de    phone-display.service
smsd         de    phone-smsd.service
../iwd       de    iwd.service
"""

LAYOUT = """package keystore

var classFiles = map[string][]string{
	datacrypt.DE: {"lock.json", "parent.json", "counters.json"},
	datacrypt.CE: {"pin.json", "fingerprints.json", "push", "apps"},
}
"""

SHELL = """package shell

import (
	"path/filepath"

	"github.com/kario-os/kario/hal/powerlog"
	lb "github.com/kario-os/kario/hal/lastboot"
)

const (
	reportsDir = "reports"
	other      = "x"
)

const keysDir = "devkeys"

// filepath.Join(c.cfg.StateDir, "commented") in a comment is no name.
func (c *Core) paths(rel string) []string {
	/* nor filepath.Join(c.cfg.StateDir, "blocked") */
	return []string{
		filepath.Join(c.cfg.StateDir, "shell", "settings.json"),
		filepath.Join(c.cfg.StateDir, reportsDir),
		filepath.Join(c.cfg.StateDir, powerlog.Name),
		filepath.Join(r.stateDir, lb.Dir, lb.File),
		filepath.Join(c.cfg.StateDir,
			keysDir, "authorized_keys"),
		filepath.Join(c.cfg.StateDir, rel),
		filepath.Join(c.cfg.StateDir, e.Name()),
		filepath.Join(c.cfg.StateDir, "../outside"),
		filepath.Join(c.cfg.AppsDir, "apps"),
		filepath.Join(*stateDir, "smsd"),
	}
}
"""

POWERLOG = """package powerlog

const (
	// Name is the log's file.
	Name = "power.jsonl"
)
"""

LASTBOOT = """package lastboot

const (
	Dir  = "crashes"
	File = "boots.json"
)
"""


class Check(unittest.TestCase):
    def setUp(self):
        self.repo = tempfile.mkdtemp(prefix="statedir-check-")
        self.addCleanup(shutil.rmtree, self.repo)
        subprocess.run(["git", "-C", self.repo, "init", "-q"], env=GIT_ENV, check=True)
        self.write("datacrypt/classes.txt", CLASSES)
        self.write("keystore/layout.go", LAYOUT)

    def write(self, path, text):
        p = os.path.join(self.repo, path)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "w", encoding="utf-8") as f:
            f.write(text)

    def tops(self, bad):
        """The names at the top each problem is about, as the code has them."""
        return sorted(b.split(": ", 2)[1].split(" ", 1)[0] for b in bad)

    def test_a_name_at_the_top_not_listed_fails(self):
        self.write("programs/pushd/main.go", 'package main\n\nfunc f() { _ = filepath.Join(d.stateDir, "push-identity.json") }\n')
        bad = sc.check(self.repo, "")
        self.assertEqual(len(bad), 1, bad)
        self.assertIn("programs/pushd/main.go:3: push-identity.json at the state directory's top", bad[0])
        self.assertIn("'push-identity.json dir'", bad[0])
        self.assertEqual(sc.check(self.repo, "push-identity.json file  # to move\n"), [])

    def test_constants_resolve_and_computed_names_are_not_seen(self):
        self.write("shell/paths.go", SHELL)
        self.write("hal/powerlog/powerlog.go", POWERLOG)
        self.write("hal/lastboot/lastboot.go", LASTBOOT)
        bad = sc.check(self.repo, "")
        self.assertEqual(self.tops(bad), ["crashes", "devkeys", "power.jsonl", "reports"])
        self.assertIn("shell/paths.go:25: devkeys", bad[1])
        self.assertEqual(sc.check(self.repo, "crashes dir\ndevkeys dir\nreports dir\npower.jsonl file\n"), [])

    def test_a_constant_set_twice_is_not_resolved(self):
        self.write("shell/a.go", 'package shell\n\nconst name = "one.json"\n\nfunc f() { _ = filepath.Join(c.cfg.StateDir, name) }\n')
        self.write("shell/b.go", 'package shell\n\nvar name = "two.json"\n')
        self.assertEqual(sc.check(self.repo, ""), [])

    def test_cpp_and_written_out_paths_count(self):
        self.write("telephonyd/src/main.cpp", 'auto d = (std::filesystem::path(state_dir) / "telephony").string();\n')
        self.write("yocto/meta-phone/recipes-phone/phone-fw/files/phone-gw.service",
                   "[Service]\nExecStart=/usr/bin/gw --state /var/lib/phone/gw-state.json --keys /var/lib/phone/shell/gw\n")
        self.write("paint/src/main.rs", 'let spots = "/var/lib/phone/paint-spots";\n')
        self.write("tools/x.sh", "# keeps /var/lib/phone/smsd/.\n")
        bad = sc.check(self.repo, "")
        self.assertEqual(self.tops(bad), ["gw-state.json", "paint-spots", "telephony"])
        self.assertIn("telephonyd/src/main.cpp:1: telephony", bad[2])

    def test_docs_tests_and_vendor_are_not_read(self):
        for path in ("docs/43-phone-partitions.md", "README.md", "shell/x_test.go", "tools/y_test.py",
                     "vendor/z/z.go", "shell/testdata/a.txt", "telephonyd/test/b.cpp"):
            self.write(path, "/var/lib/phone/new.json\n")
        self.assertEqual(sc.check(self.repo, ""), [])

    def test_an_entry_no_code_names_or_the_list_has_fails(self):
        self.write("shell/a.go", 'package shell\n\nfunc f() { _ = filepath.Join(c.cfg.StateDir, "shell", "x") }\n')
        bad = sc.check(self.repo, "gone dir\nshell dir\n")
        self.assertEqual(len(bad), 2, bad)
        self.assertIn(":1: gone: no code names it: remove it", bad[0])
        self.assertIn(":2: shell: datacrypt/classes.txt has it: remove it", bad[1])

    def test_a_files_name_is_no_directory(self):
        self.write("x.sh", "cat /var/lib/phone/state.json\n")
        bad = sc.check(self.repo, "state.json dir\n")
        self.assertEqual(len(bad), 1, bad)
        self.assertIn("a file's name, listed as a directory", bad[0])

    def test_a_moved_file_is_named_in_its_listed_directory(self):
        top = 'package shell\n\nfunc f() { _ = filepath.Join(c.cfg.StateDir, "settings.json") }\n'
        self.write("shell/a.go", top)
        bad = sc.check(self.repo, "settings.json moved shell\n")
        self.assertEqual(len(bad), 1, bad)
        self.assertIn("moved into shell, where no code names it", bad[0])
        self.write("shell/b.go", 'package shell\n\nfunc g() { _ = filepath.Join(c.cfg.StateDir, "shell", "settings.json") }\n')
        self.assertEqual(sc.check(self.repo, "settings.json moved shell\n"), [])
        bad = sc.check(self.repo, "settings.json moved nowhere\n")
        self.assertEqual(len(bad), 1, bad)
        self.assertIn("moved into nowhere, which datacrypt/classes.txt does not list", bad[0])

    def test_a_line_the_list_cannot_read_fails(self):
        bad = sc.check(self.repo, "a b\nx moved\nx/y dir\nz dir\nz file\n")
        self.assertEqual(len(bad), 5, bad)
        self.assertEqual(sum("not 'name dir'" in b for b in bad), 4, bad)
        self.assertIn("z: no code names it", bad[4])

    def test_the_keystores_class_files_go_through_inclass(self):
        self.write("keystore/lock.go", """package keystore

func LockPath(stateDir string) string { return inClass(stateDir, datacrypt.DE, "lock.json") }
func SeedPath(stateDir string) string { return filepath.Join(stateDir, "keystore", "seed.key") }
func old(stateDir string) string      { return filepath.Join(stateDir, "keystore", "lock.json") }
func push(s *Store) string            { return filepath.Join(keystoreDir(s.dir), "push", "a.key") }
func apps(s *Store) string            { return filepath.Join(inClass(s.dir, datacrypt.CE, "apps"), app) }
""")
        self.write("programs/x/main.go", 'package main\n\nfunc f() { _ = "/var/lib/phone/keystore/pin.json" }\n')
        bad = sc.check(self.repo, "")
        self.assertEqual(len(bad), 3, bad)
        self.assertIn("keystore/lock.go:5: keystore/lock.json is one of a class's files", bad[0])
        self.assertIn("keystore/lock.go:6: keystore/push", bad[1])
        self.assertIn("programs/x/main.go:3: keystore/pin.json", bad[2])
        self.assertIn("reach it through inClass", bad[2])

    def test_the_keystores_classes_are_the_lists(self):
        self.write("datacrypt/classes.txt", CLASSES.replace("keystore/ce  ce", "keystore/xx  ce"))
        bad = sc.check(self.repo, "")
        self.assertEqual(len(bad), 2, bad)
        self.assertIn("no 'keystore/ce ce' line", bad[0])
        self.assertIn("keystore/xx, a class's directory, is not a class of keystore/layout.go's classFiles", bad[1])
        self.write("keystore/layout.go", "package keystore\n")
        self.write("datacrypt/classes.txt", CLASSES)
        bad = sc.check(self.repo, "")
        self.assertEqual(bad, ["keystore/layout.go: no classFiles (the keystore's class files by class) read"])

    def test_the_repository_passes(self):
        root = os.path.dirname(HERE)
        with open(os.path.join(root, sc.ALLOW), encoding="utf-8") as f:
            self.assertEqual(sc.check(root, f.read()), [])


if __name__ == "__main__":
    unittest.main()
