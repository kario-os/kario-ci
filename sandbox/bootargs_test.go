package sandbox

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// The app reading the boot arguments is a child process too, started
// before TestMain runs: init sees the variable first.
func init() {
	if dir := os.Getenv("SANDBOX_BOOTARGS_CHILD"); dir != "" {
		runtime.LockOSThread()
		bootArgsChild(dir)
		os.Exit(0)
	}
}

// bootArgsChild is an app launched with the namespaces, as root of a user
// namespace of its own: what it reads of the boot arguments before Apply
// and after, how they are mounted then, and what the self-check says.
func bootArgsChild(dir string) {
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			return errName(err)
		}
		return fmt.Sprintf("ok:%d", len(b))
	}
	for _, p := range bootArgs {
		fmt.Printf("before %s=%s\n", p, read(p))
	}
	probe := filepath.Join(dir, "proc")
	_ = os.Mkdir(probe, 0o700)
	if err := unix.Mount("proc", probe, "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		fmt.Println("skip=no /proc of a pid namespace:", err)
		return
	}
	_ = unix.Unmount(probe, unix.MNT_DETACH)
	data := filepath.Join(dir, "data")
	_ = os.MkdirAll(data, 0o700)
	exe, _ := os.Executable()
	applied, err := Apply(Policy{Namespaces: true, DataDir: data, Code: []string{"/usr", "/lib", "/lib64", "/bin", filepath.Dir(exe)}, ReadOnly: []string{"/etc", "/proc"}})
	if err != nil {
		fmt.Println("apply=" + err.Error())
		return
	}
	fmt.Println("applied=" + strings.Join(applied, ","))
	for _, p := range bootArgs {
		fmt.Printf("after %s=%s\n", p, read(p))
	}
	if f, err := os.Open("/proc/self/mountinfo"); err == nil {
		s := bufio.NewScanner(f)
		for s.Scan() {
			// ID, parent, device, root, mount point, options, ...
			if m := strings.Fields(s.Text()); len(m) > 5 && slices.Contains(bootArgs, m[4]) {
				fmt.Printf("mount %s=%s\n", m[4], m[5])
			}
		}
		f.Close()
	}
	for _, ch := range SelfChecks(data) {
		if ch.Name == tr.T("Read the device's serial number") {
			got := "allowed"
			if err := ch.Try(); err != nil {
				got = "denied by " + DeniedBy(err)
			}
			fmt.Println("check=" + got)
		}
	}
}

// The kernel's boot arguments, the boot loader's serial number among them,
// read empty in an app's /proc: /dev/null is mounted over them read-only,
// and the self-check calls that denied by the namespaces. Before, the app
// read the phone's own. A host that lets no one make a user namespace, or
// mount a /proc in one, skips.
func TestApplyHidesBootArgs(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "SANDBOX_BOOTARGS_CHILD="+t.TempDir())
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS | syscall.CLONE_NEWPID,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err != nil && !errors.As(err, &exit):
		t.Skipf("no user namespace for the test: %v", err)
	case err != nil:
		t.Fatalf("child: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	switch {
	case got["skip"] != "":
		t.Skip(got["skip"])
	case got["before /proc/cmdline"] == "ok:0":
		t.Skip("this kernel's command line is empty: nothing to hide")
	case got["apply"] != "":
		t.Fatalf("apply: %s", got["apply"])
	}
	t.Logf("applied: %s", got["applied"])
	for _, p := range bootArgs {
		want := "ok:0"
		if got["before "+p] == "ENOENT" {
			want = "ENOENT"
		}
		if got["after "+p] != want {
			t.Errorf("%s reads %q in the app (%q outside), want %q", p, got["after "+p], got["before "+p], want)
		}
		if mounted := got["mount "+p]; want == "ok:0" && !slices.Contains(strings.Split(mounted, ","), "ro") {
			t.Errorf("%s mounted %q in the app, want read-only", p, mounted)
		}
	}
	if got["check"] != "denied by ns" {
		t.Errorf("the self-check: %q, want denied by ns\n%s", got["check"], out)
	}
}

// The serial number check: anything in one of the files is the number
// read; files empty or not there are what the app's /proc shows, the
// namespaces' doing; a file refused is a refusal no layer claims.
func TestBootArgsCheck(t *testing.T) {
	dir := t.TempDir()
	file := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	full := file("cmdline", "console=ttyMSM0 androidboot.serialno=8b4f2a1c\n")
	empty := file("empty", "")
	missing := filepath.Join(dir, "missing")
	for _, c := range []struct {
		name  string
		paths []string
		want  string
	}{
		{"the command line", []string{full, missing}, "allowed"},
		{"the boot configuration only", []string{empty, full}, "allowed"},
		{"both empty", []string{empty, empty}, "denied by ns"},
		{"empty, no boot configuration", []string{empty, missing}, "denied by ns"},
	} {
		got := "allowed"
		if err := readBootArgs(c.paths); err != nil {
			got = "denied by " + DeniedBy(err)
		}
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	if os.Geteuid() != 0 {
		refused := file("refused", "androidboot.serialno=8b4f2a1c\n")
		if err := os.Chmod(refused, 0); err != nil {
			t.Fatal(err)
		}
		if err := readBootArgs([]string{refused, empty}); err == nil || DeniedBy(err) != "" {
			t.Errorf("a refused file: %v, want a refusal no layer claims", err)
		}
	}
	for _, ch := range SelfChecks(t.TempDir()) {
		if ch.Name == tr.T("Read the device's serial number") {
			if !ch.WantDenied || ch.Needs != "ns" {
				t.Errorf("the check wants denied %v, needs %q; want denied by the namespaces", ch.WantDenied, ch.Needs)
			}
			return
		}
	}
	t.Error("no serial number check")
}
