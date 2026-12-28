// Package statefiletest makes file writes fail midway, as a full disk or
// the power going does, for tests that a writer leaves its file as it was,
// and leaves what a killed writer left, for tests that a start removes it.
package statefiletest

import (
	"bytes"
	"errors"
	"flag"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
)

// Encrypt has statefile take each of dirs, and what is under it, as an
// encrypted directory, open or locked as given (statefile.DirCrypt), until
// t ends: for tests on a disk without encryption. Files in a "locked" one
// still read here; a test leaves none there to show what the kernel
// shows (no name found by its plain text).
func Encrypt(t testing.TB, dirs map[string]statefile.Crypt) {
	t.Helper()
	clean := map[string]statefile.Crypt{}
	for d, c := range dirs {
		clean[filepath.Clean(d)] = c
	}
	statefile.FakeCrypt(func(dir string) statefile.Crypt {
		best, c := "", statefile.Plain
		for d, dc := range clean {
			if (dir == d || strings.HasPrefix(dir, d+string(filepath.Separator))) && len(d) > len(best) {
				best, c = d, dc
			}
		}
		return c
	})
	t.Cleanup(func() { statefile.FakeCrypt(nil) })
}

// LeaveOld puts at path, an hour old, what a writer killed between writing
// its temporary file and renaming it left, for a test that the program's
// start removes it (statefile.SweepOld); Gone then says whether it did.
func LeaveOld(t testing.TB, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, before, before); err != nil {
		t.Fatal(err)
	}
}

// Gone fails t unless nothing is at path.
func Gone(t testing.TB, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s, left by a writer killed in mid-write, still there: %v", path, err)
	}
}

// failPastTest names, in the environment of the test binary FailPast
// starts, the test that runs under the limit there.
const failPastTest = "KARIO_FAILPAST_TEST"

// FailPast runs f with every write into a regular file past n bytes failing
// (EFBIG: Go ignores SIGXFSZ). The limit is a whole process's, and go test
// has the testing package write its own log (-test.testlogfile) through a
// buffer that may go to disk at any moment, so the test runs again in a
// child process without that log, from its start, and f under the limit
// there; here FailPast reports how the child ended and ends the test (a
// skip when it passed). A test using it must reach FailPast the same way
// in the child and must not run in parallel with others writing files.
func FailPast(t testing.TB, n uint64, f func()) {
	t.Helper()
	if os.Getenv(failPastTest) == t.Name() {
		failPast(t, n, f)
		return
	}
	var run []string
	for _, p := range strings.Split(t.Name(), "/") {
		run = append(run, "^"+regexp.QuoteMeta(p)+"$")
	}
	args := []string{"-test.run=" + strings.Join(run, "/"), "-test.v=true", "-test.count=1"}
	if fl := flag.Lookup("test.timeout"); fl != nil {
		args = append(args, "-test.timeout="+fl.Value.String())
	}
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), failPastTest+"="+t.Name())
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("--- PASS: "+t.Name()+" (")) {
		t.Fatalf("%s in a child process under the size limit: %v\n%s", t.Name(), err, out)
	}
	t.Skipf("passed in a child process, where the size limit leaves go test's own log alone")
}

func failPast(t testing.TB, n uint64, f func()) {
	t.Helper()
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &lim); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: n, Max: lim.Max}); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &lim); err != nil {
			t.Fatal(err)
		}
	}()
	f()
}
