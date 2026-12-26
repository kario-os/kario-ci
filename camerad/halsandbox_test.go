package camerad_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/camerad"
	"github.com/kario-os/kario/sandbox"
)

const halSandboxEnv = "CAMERAD_TEST_HAL_SANDBOX"

// halVideo stands for a camera node beside the HAL host's binder.
const halVideo = "/dev/video0"

// The hal backend's helper opens the HAL host's binder inside its sandbox
// (Config.Policy) and nothing else there: phone-sandbox empties /run and
// gives a helper only the devices its policy names, so the binder is
// under /dev (it was under /run, where the helper never saw it). The child
// is root in user, mount and pid namespaces of its own, as phone-sandbox is
// in mediad's, with a file standing for the binder at camerad.HALDevice
// and one for a V4L2 node; without the namespaces the test is skipped.
func TestHALDeviceInSandbox(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), halSandboxEnv+"=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS | syscall.CLONE_NEWPID,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err != nil && !errors.As(err, &exit):
		t.Skipf("no user, mount and pid namespaces for the test: %v", err)
	case err != nil:
		t.Fatalf("child: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	if why, ok := got["skip"]; ok {
		t.Skip(why)
	}
	t.Logf("applied: %s", got["applied"])
	want := map[string]string{"before": "ok", "hal": "ok", "write-run": "EROFS"}
	if sandbox.ParseApplied(got["applied"])["landlock"] {
		want["video"] = "EACCES"
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if t.Failed() {
		t.Logf("child:\n%s", out)
	}
}

// halSandboxChild puts tmpfs on /dev and /run, the stand-ins in them
// (/dev/null bound back: phone-sandbox binds it over the boot arguments),
// and applies the helper's policy.
func halSandboxChild() {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		fmt.Println("skip=no private mounts: " + err.Error())
		return
	}
	proc, err := os.MkdirTemp("", "proc-")
	if err != nil {
		fmt.Println("skip=" + err.Error())
		return
	}
	err = unix.Mount("proc", proc, "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "")
	_ = unix.Unmount(proc, 0)
	_ = os.Remove(proc)
	if err != nil {
		fmt.Println("skip=no /proc of a pid namespace: " + err.Error())
		return
	}
	null, err := unix.Open("/dev/null", unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		fmt.Println("skip=no /dev/null: " + err.Error())
		return
	}
	for _, d := range []string{"/dev", "/run"} {
		if err := unix.Mount("tmpfs", d, "tmpfs", 0, "mode=0755"); err != nil {
			fmt.Println("skip=no tmpfs on " + d + ": " + err.Error())
			return
		}
	}
	if err := os.WriteFile("/dev/null", nil, 0o666); err != nil {
		fmt.Println("skip=" + err.Error())
		return
	}
	if err := unix.Mount("/proc/self/fd/"+strconv.Itoa(null), "/dev/null", "", unix.MS_BIND, ""); err != nil {
		fmt.Println("skip=no /dev/null bound back: " + err.Error())
		return
	}
	for _, p := range []string{camerad.HALDevice, halVideo} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			fmt.Println("stand-in:", err)
			os.Exit(1)
		}
		if err := os.WriteFile(p, nil, 0o666); err != nil {
			fmt.Println("stand-in:", err)
			os.Exit(1)
		}
	}
	open := func(path string) string {
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			return errName(err)
		}
		f.Close()
		return "ok"
	}
	fmt.Println("before=" + open(camerad.HALDevice))
	exe, _ := os.Executable()
	p := camerad.Config{Program: exe, Root: true, Backend: camerad.BackendHAL}.Policy()
	// The namespaces map root alone: the helper's uid and group stay out
	// (the device's group is HALGroup, Installed's for this backend).
	p.UID, p.GID = 0, 0
	applied, err := sandbox.Apply(p)
	if err != nil {
		fmt.Println("apply:", err)
		os.Exit(1)
	}
	fmt.Println("applied=" + strings.Join(applied, ","))
	fmt.Println("hal=" + open(camerad.HALDevice))
	fmt.Println("video=" + open(halVideo))
	fmt.Println("write-run=" + errName(os.WriteFile("/run/probe", nil, 0o600)))
}

func errName(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return unix.ErrnoName(errno)
	}
	return err.Error()
}
