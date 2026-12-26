package sandbox

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// The app looking at /sys is a child process too (bootArgsChild), and so
// is the helper looking for Landlock (helperLandlockChild).
func init() {
	if dir := os.Getenv("SANDBOX_SYS_CHILD"); dir != "" {
		runtime.LockOSThread()
		sysChild(dir)
		os.Exit(0)
	}
	if how := os.Getenv("SANDBOX_HELPER_LANDLOCK"); how != "" {
		runtime.LockOSThread()
		helperLandlockChild(how)
		os.Exit(0)
	}
}

// sysSecrets are what /sys tells anyone of the phone: an interface's MAC
// (lo's, which every network namespace has), Qualcomm's serial number and,
// through /proc, the boot loader's arguments in the device tree.
var sysSecrets = []string{"/sys/class/net/lo/address", "/sys/devices/soc0/serial_number", "/proc/device-tree/chosen/bootargs"}

// sysKept is a directory of /sys every kernel has, for a policy to read.
const sysKept = "/sys/devices/system/cpu"

// noLandlock makes the kernel one without Landlock for this process, as
// Nura's is (not built): landlock_create_ruleset fails with ENOSYS.
func noLandlock() error {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	f := append(prologue(),
		unix.SockFilter{Code: bpfJeq, Jf: 1, K: unix.SYS_LANDLOCK_CREATE_RULESET},
		unix.SockFilter{Code: bpfRet, K: retErrno(unix.ENOSYS)},
		unix.SockFilter{Code: bpfRet, K: unix.SECCOMP_RET_ALLOW})
	return seccompTSync(&unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]})
}

// sysMount is the file system type of what is mounted on /sys and whether
// it is read-only.
func sysMount() (string, bool) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return errName(err), false
	}
	defer f.Close()
	fs, ro := "", false
	s := bufio.NewScanner(f)
	for s.Scan() {
		// ID, parent, device, root, mount point, options, ... - type, ...
		m := strings.Fields(s.Text())
		if i := slices.Index(m, "-"); len(m) > 5 && m[4] == "/sys" && i > 5 && i+1 < len(m) {
			fs, ro = m[i+1], slices.Contains(strings.Split(m[5], ","), "ro")
		}
	}
	return fs, ro
}

// sysChild is an app launched with the namespaces, as root of a user
// namespace of its own, on a kernel without Landlock unless
// SANDBOX_SYS_LANDLOCK says to keep it; its policy also reads
// SANDBOX_SYS_READ. It reports what it reads of /sys before Apply and
// after, and how /sys is mounted then.
func sysChild(dir string) {
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			return errName(err)
		}
		return fmt.Sprintf("ok:%d", len(b))
	}
	for _, p := range sysSecrets {
		fmt.Printf("before %s=%s\n", p, read(p))
	}
	before, _ := sysMount()
	fmt.Println("before sys-fs=" + before)
	probe := filepath.Join(dir, "proc")
	_ = os.Mkdir(probe, 0o700)
	if err := unix.Mount("proc", probe, "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		fmt.Println("skip=no /proc of a pid namespace:", err)
		return
	}
	_ = unix.Unmount(probe, unix.MNT_DETACH)
	if os.Getenv("SANDBOX_SYS_LANDLOCK") == "" {
		if err := noLandlock(); err != nil {
			fmt.Println("skip=no seccomp filter to take Landlock away:", err)
			return
		}
	}
	data := filepath.Join(dir, "data")
	_ = os.MkdirAll(data, 0o700)
	exe, _ := os.Executable()
	ro := []string{"/etc", "/proc"}
	if p := os.Getenv("SANDBOX_SYS_READ"); p != "" {
		ro = append(ro, p)
	}
	applied, err := Apply(Policy{Namespaces: true, DataDir: data, Code: []string{"/usr", "/lib", "/lib64", "/bin", filepath.Dir(exe)}, ReadOnly: ro})
	if err != nil {
		fmt.Println("apply=" + err.Error())
		return
	}
	fmt.Println("applied=" + strings.Join(applied, ","))
	for _, p := range sysSecrets {
		fmt.Printf("after %s=%s\n", p, read(p))
	}
	_, err = os.ReadFile(filepath.Join(sysKept, "online"))
	fmt.Println("kept=" + errName(err))
	if entries, err := os.ReadDir("/sys"); err != nil {
		fmt.Println("sys-entries=" + errName(err))
	} else {
		fmt.Println("sys-entries=" + strconv.Itoa(len(entries)))
	}
	after, rdonly := sysMount()
	fmt.Printf("sys-fs=%s\nsys-ro=%t\n", after, rdonly)
	fmt.Println("write-sys=" + errName(os.WriteFile(filepath.Join("/sys", "probe"), nil, 0o600)))
}

// helperLandlockChild applies a helper's policy on a kernel without
// Landlock; how says whether the policy has the namespaces (it is then
// root of a user namespace of its own) and whether it may go without
// Landlock ("namespaces", "optional"). It reports what Apply did.
func helperLandlockChild(how string) {
	ns := strings.Contains(how, "namespaces")
	if ns {
		probe, err := os.MkdirTemp("", "proc")
		if err != nil {
			fmt.Println("skip=no directory for a /proc:", err)
			return
		}
		defer os.Remove(probe)
		if err := unix.Mount("proc", probe, "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
			fmt.Println("skip=no /proc of a pid namespace:", err)
			return
		}
		_ = unix.Unmount(probe, unix.MNT_DETACH)
	}
	if err := noLandlock(); err != nil {
		fmt.Println("skip=no seccomp filter to take Landlock away:", err)
		return
	}
	exe, _ := os.Executable()
	applied, err := Apply(Policy{Helper: true, Code: []string{"/usr", "/lib", "/lib64", "/bin", filepath.Dir(exe)},
		NoSockets: true, Namespaces: ns, LandlockOptional: strings.Contains(how, "optional")})
	if err != nil {
		fmt.Println("apply=" + err.Error())
		return
	}
	fmt.Println("applied=" + strings.Join(applied, ","))
}

// A helper's policy (Helper: the decoders', package media/decoder) does
// not run on a kernel without Landlock (Nura's): without namespaces it
// runs as its starter's uid, in its groups, and Landlock alone kept it
// from that service's files, devices and runtime directory. A policy may
// go without Landlock (LandlockOptional) only with the namespaces, as a
// root launcher's helpers have them. Before, Apply left Landlock out
// without a word. A host that lets no one make a user namespace skips the
// cases with the namespaces.
func TestApplyHelperWithoutLandlock(t *testing.T) {
	for _, c := range []struct {
		how    string
		refuse bool
	}{
		{"", true},
		{"optional", true},
		{"namespaces", true},
		{"namespaces optional", false},
	} {
		t.Run(cmp.Or(c.how, "plain"), func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^$")
			cmd.Env = append(os.Environ(), "SANDBOX_HELPER_LANDLOCK="+cmp.Or(c.how, "plain"))
			if strings.Contains(c.how, "namespaces") {
				cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS | syscall.CLONE_NEWPID,
					UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
					GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}}
			}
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
			case ParseApplied(got["applied"])["landlock"]:
				t.Fatalf("applied %s: the filter left Landlock in", got["applied"])
			case c.refuse && !strings.HasPrefix(got["apply"], "landlock: "):
				t.Errorf("applied %q, apply error %q: want Landlock's refusal\n%s", got["applied"], got["apply"], out)
			case !c.refuse && got["apply"] != "":
				t.Errorf("apply: %s\n%s", got["apply"], out)
			}
		})
	}
}

// On a kernel without Landlock (Nura's) an app's /sys is an empty tmpfs,
// read-only, so what Landlock keeps it from elsewhere is not there: the
// interfaces' MACs, Qualcomm's serial number, the device tree's boot
// arguments. What its policy reads in /sys is bound back; a policy that
// reads all of /sys (phone-camerad's) keeps the system's. With Landlock
// nothing changes. Before, an app on such a kernel read lo's MAC. A host
// that lets no one make a user namespace, or mount a /proc in one, skips.
func TestApplyEmptySys(t *testing.T) {
	lo := sysSecrets[0]
	for _, c := range []struct {
		name     string
		landlock bool   // the kernel's, kept
		read     string // the policy's, in /sys
		secrets  string // what each of sysSecrets there was reads; "" as before
		empty    bool   // /sys an empty tmpfs, read-only
		want     map[string]string
	}{
		{"without Landlock", false, "", "ENOENT", true,
			map[string]string{"kept": "ENOENT", "sys-entries": "0", "write-sys": "EROFS"}},
		{"without Landlock, a directory of /sys read", false, sysKept, "ENOENT", true,
			map[string]string{"kept": "ok", "sys-entries": "1", "write-sys": "EROFS"}},
		{"without Landlock, all of /sys read (phone-camerad's)", false, "/sys", "", false,
			map[string]string{"kept": "ok"}},
		{"with Landlock", true, "", "EACCES", false,
			map[string]string{"kept": "EACCES", "sys-entries": "EACCES"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^$")
			cmd.Env = append(os.Environ(), "SANDBOX_SYS_CHILD="+t.TempDir(), "SANDBOX_SYS_READ="+c.read)
			if c.landlock {
				cmd.Env = append(cmd.Env, "SANDBOX_SYS_LANDLOCK=1")
			}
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
			landlocked := ParseApplied(got["applied"])["landlock"]
			switch {
			case got["skip"] != "":
				t.Skip(got["skip"])
			case !strings.HasPrefix(got["before "+lo], "ok:"):
				t.Skipf("%s: %s, nothing to hide", lo, got["before "+lo])
			case got["apply"] != "":
				t.Fatalf("apply: %s", got["apply"])
			case c.landlock && !landlocked:
				t.Skip("this kernel has no Landlock")
			case !c.landlock && landlocked:
				t.Fatalf("applied %s: the filter left Landlock in", got["applied"])
			}
			t.Logf("applied: %s", got["applied"])
			for _, p := range sysSecrets {
				want := c.secrets
				if want == "" || got["before "+p] == "ENOENT" {
					want = got["before "+p]
				}
				if got["after "+p] != want {
					t.Errorf("%s reads %q in the app (%q outside), want %q", p, got["after "+p], got["before "+p], want)
				}
			}
			fs := got["before sys-fs"]
			if c.empty {
				fs = "tmpfs"
				if got["sys-ro"] != "true" {
					t.Errorf("/sys mounted read-only: %s, want true", got["sys-ro"])
				}
			}
			if got["sys-fs"] != fs {
				t.Errorf("/sys is %q in the app (%q outside), want %q", got["sys-fs"], got["before sys-fs"], fs)
			}
			for k, v := range c.want {
				if got[k] != v {
					t.Errorf("%s = %q, want %q", k, got[k], v)
				}
			}
			if t.Failed() {
				t.Logf("child:\n%s", out)
			}
		})
	}
}
