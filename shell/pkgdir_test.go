package shell

import (
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// pkgDirEnv is set in the test processes the tests start (a renderer, a
// test run alone): the package directory is watched by the first only.
const pkgDirEnv = "KARIO_TEST_PACKAGE_DIR"

// pkgDirOutputFlags name the files go test writes where it runs when asked.
var pkgDirOutputFlags = []string{"test.cpuprofile", "test.memprofile", "test.blockprofile",
	"test.mutexprofile", "test.trace", "test.coverprofile"}

// watchPkgDir returns what the tests made in the working directory, the
// package directory go test runs them in: a Core whose RunDir or StateDir
// is empty writes its apps' logs and data there, and a file left in the
// tree is easily committed. Nothing is watched in the processes the tests
// start, nor in the apps the Shell starts from this binary.
func watchPkgDir() func() []string {
	dir, err := os.Getwd()
	if err != nil || os.Getenv(pkgDirEnv) != "" || os.Getenv(fakeAppEnv) != "" {
		return func() []string { return nil }
	}
	os.Setenv(pkgDirEnv, dir)
	return watchDir(dir)
}

// watchDir returns what was made in dir between the call and its result's
// call. Go sources and editors' files (a swap or backup file) may be
// written meanwhile, and go test's profiles are asked for; none of them
// counts.
func watchDir(dir string) func() []string {
	before := dirNames(dir)
	return func() []string {
		var outputs []string
		for _, name := range pkgDirOutputFlags {
			if f := flag.Lookup(name); f != nil && f.Value.String() != "" {
				outputs = append(outputs, filepath.Base(f.Value.String()))
			}
		}
		var made []string
		for _, name := range dirNames(dir) {
			edited := strings.HasSuffix(name, ".go") || strings.HasPrefix(name, ".") ||
				strings.HasPrefix(name, "#") || strings.HasSuffix(name, "~")
			if !slices.Contains(before, name) && !edited && !slices.Contains(outputs, name) {
				made = append(made, name)
			}
		}
		return made
	}
}

func dirNames(dir string) []string {
	ents, _ := os.ReadDir(dir)
	names := make([]string, len(ents))
	for i, e := range ents {
		names[i] = e.Name()
	}
	return names
}

func TestWatchDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "old.log"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	made := watchDir(dir)
	if got := made(); len(got) != 0 {
		t.Fatalf("made before anything was: %q", got)
	}
	cpu := flag.Lookup("test.cpuprofile")
	was := cpu.Value.String()
	if err := cpu.Value.Set(filepath.Join(t.TempDir(), "cpu.out")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cpu.Value.Set(was) })
	for _, name := range []string{"com.example.chat.log", "new_test.go", ".core.go.swp", "#core.go#", "core.go~", "cpu.out"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "apps", "com.example.chat"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := made(); !slices.Equal(got, []string{"apps", "com.example.chat.log"}) {
		t.Fatalf("made %q, want apps and com.example.chat.log", got)
	}
}
