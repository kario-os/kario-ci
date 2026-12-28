// Package decodertest is the decoders' launcher in tests: a test binary
// that calls Run first in its TestMain becomes phone-sandbox when Launcher
// names it so (programs/sandboxcmd, the policy applied as far as a user
// who is not root can), or a launcher that notes what it was asked to run
// and runs it unconfined when Recorder names it so.
package decodertest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/kario-os/kario/programs/sandboxcmd"
	"github.com/kario-os/kario/sandbox"
)

const (
	launcher = "phone-sandbox"
	recorder = "phone-sandbox-recorder"
	logEnv   = "KARIO_DECODERTEST_RUNS"
)

// Run is the launcher when the test binary was called as one (it does not
// return then), and nothing otherwise.
func Run() {
	switch filepath.Base(os.Args[0]) {
	case launcher:
		sandboxcmd.Main()
	case recorder:
		record()
	}
}

// Launcher is phone-sandbox: the test binary by that name. Under the race
// detector the test skips, and without root on a kernel without Landlock,
// which the launcher does not start a decoder without then.
func Launcher(t testing.TB) string {
	if race {
		t.Skip("under the race detector the launcher maps more than the decoders may")
	}
	if os.Geteuid() != 0 && sandbox.ProbeKernel().Landlock == 0 {
		t.Skip("no Landlock in this kernel: the launcher starts no decoder for a user who is not root without it")
	}
	return link(t, launcher)
}

// Recorder is a launcher that appends what it is asked to run to a file
// (Launches) and runs it unconfined; it returns the launcher and the file.
func Recorder(t testing.TB) (string, string) {
	runs := filepath.Join(t.TempDir(), "runs")
	t.Setenv(logEnv, runs)
	return link(t, recorder), runs
}

func link(t testing.TB, name string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	l := filepath.Join(t.TempDir(), name)
	if err := os.Symlink(exe, l); err != nil {
		t.Fatal(err)
	}
	return l
}

// A Launch is what a Recorder was asked to run: the policy, the program
// and its arguments.
type Launch struct {
	Policy sandbox.Policy
	Args   []string
}

// Launches are what the Recorder noted in the file, in order.
func Launches(t testing.TB, file string) []Launch {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var launches []Launch
	for _, l := range strings.Split(string(raw), "\n") {
		if l == "" {
			continue
		}
		var r Launch
		if err := json.Unmarshal([]byte(l), &r); err != nil {
			t.Fatalf("launch %q: %v", l, err)
		}
		launches = append(launches, r)
	}
	return launches
}

func record() {
	if len(os.Args) < 3 {
		fail(fmt.Errorf("usage: %s <policy-json> <program> [args...]", recorder))
	}
	r := Launch{Args: os.Args[2:]}
	if err := json.Unmarshal([]byte(os.Args[1]), &r.Policy); err != nil {
		fail(err)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		fail(err)
	}
	f, err := os.OpenFile(os.Getenv(logEnv), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		fail(err)
	}
	_, err = f.Write(append(raw, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		fail(err)
	}
	fail(syscall.Exec(os.Args[2], os.Args[2:], os.Environ()))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, recorder+":", err)
	os.Exit(126)
}
