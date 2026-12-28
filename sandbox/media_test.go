package sandbox

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func init() {
	if dir := os.Getenv("SANDBOX_MEDIA_CHILD"); dir != "" {
		runtime.LockOSThread()
		mediaChild(dir)
		os.Exit(0)
	}
}

// mediaMounts are the mount points at MediaDir and under it, in the
// calling process' namespace, covered or not.
func mediaMounts() string {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return errName(err)
	}
	defer f.Close()
	var in []string
	s := bufio.NewScanner(f)
	for s.Scan() {
		// ID, parent, device, root, mount point, ...
		if m := strings.Fields(s.Text()); len(m) > 4 && (m[4] == MediaDir || strings.HasPrefix(m[4], MediaDir+"/")) {
			in = append(in, m[4])
		}
	}
	return strings.Join(in, ",")
}

// mediaChild is an app launched with the namespaces while a stick is
// mounted, as root of a user namespace of its own: a /run, MediaDir and a
// stick in it stand in for the Shell's.
func mediaChild(dir string) {
	for _, d := range []string{runDir, MediaDir, filepath.Join(MediaDir, "sda1")} {
		_ = os.MkdirAll(d, 0o700)
		if err := unix.Mount("tmpfs", d, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "size=64k"); err != nil {
			fmt.Println("skip=no tmpfs in a user namespace:", err)
			return
		}
	}
	probe := filepath.Join(dir, "proc")
	_ = os.Mkdir(probe, 0o700)
	if err := unix.Mount("proc", probe, "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		fmt.Println("skip=no /proc of a pid namespace:", err)
		return
	}
	_ = unix.Unmount(probe, unix.MNT_DETACH)
	fmt.Println("before=" + mediaMounts())
	data := filepath.Join(dir, "data")
	_ = os.MkdirAll(data, 0o700)
	exe, _ := os.Executable()
	if _, err := Apply(Policy{Namespaces: true, DataDir: data, Code: []string{"/usr", "/lib", "/lib64", "/bin", filepath.Dir(exe)}, ReadOnly: []string{"/etc", "/proc"}}); err != nil {
		fmt.Println("apply=" + err.Error())
		return
	}
	fmt.Println("after=" + mediaMounts())
}

// An app started while a stick is mounted keeps no copy of it: its mount
// namespace lets MediaDir go, the sticks in it with it, so when the Shell
// ejects the stick its file system is unmounted everywhere and the stick
// is no longer marked in use. Before, the copy stayed, under the empty
// /run. A host that lets no one make a user namespace skips.
func TestApplyLetsSticksGo(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "SANDBOX_MEDIA_CHILD="+t.TempDir())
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
	t.Logf("child:\n%s", out)
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	switch {
	case got["skip"] != "":
		t.Skip(got["skip"])
	case got["apply"] != "":
		t.Fatalf("apply: %s", got["apply"])
	case got["before"] != MediaDir+","+MediaDir+"/sda1":
		t.Fatalf("before Apply: %q\n%s", got["before"], out)
	}
	if after, ok := got["after"]; !ok {
		t.Fatalf("the child said nothing after Apply:\n%s", out)
	} else if after != "" {
		t.Errorf("the app's namespace still has %q", after)
	}
}
