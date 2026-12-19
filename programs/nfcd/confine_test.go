package nfcd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// confine is tried in a child process, started before TestMain runs (init
// sees the variable first): a filter cannot be lifted again.
func init() {
	if spec, ok := os.LookupEnv("PHONE_NFCD_CONFINE"); ok {
		confineChild(spec)
		os.Exit(0)
	}
}

func errName(err error) string {
	var e unix.Errno
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &e):
		return unix.ErrnoName(e)
	}
	return err.Error()
}

func socketErr(family, typ, proto int) error {
	fd, err := unix.Socket(family, typ, proto)
	if err == nil {
		unix.Close(fd)
	}
	return err
}

// ioctlErr asks a local socket for an interface request with no argument:
// the kernel copies the request in before it looks at the capability, so
// EFAULT means it reached the interfaces and EPERM that the filter
// refused it.
func ioctlErr(req uintptr) error {
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, 0); e != 0 {
		return e
	}
	return nil
}

// seccompFilters is how many seccomp filters this process runs under, -1
// on a kernel that does not say (before Linux 5.9).
func seccompFilters() int {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return -1
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "Seccomp_filters:"); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				return n
			}
		}
	}
	return -1
}

// confineChild confines itself as phone-nfcd does with --controller spec
// and reports what it may open then, from its own thread and from one that
// ran before the filter (seccomp must have given it the filter too).
func confineChild(spec string) {
	before := seccompFilters()
	ready, try, elsewhere := make(chan struct{}), make(chan struct{}), make(chan error)
	go func() {
		runtime.LockOSThread()
		close(ready)
		<-try
		elsewhere <- socketErr(unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_ROUTE)
	}()
	<-ready
	if err := confine(spec); err != nil {
		fmt.Println("confine:", err)
		os.Exit(1)
	}
	if after := seccompFilters(); before >= 0 && after >= 0 {
		fmt.Printf("filters=%d\n", after-before)
	}
	close(try)
	fmt.Println("route-elsewhere=" + errName(<-elsewhere))
	fmt.Println("route=" + errName(socketErr(unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_ROUTE)))
	fmt.Println("netfilter=" + errName(socketErr(unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_NETFILTER)))
	fmt.Println("generic=" + errName(socketErr(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_GENERIC)))
	fmt.Println("unix=" + errName(socketErr(unix.AF_UNIX, unix.SOCK_STREAM, 0)))
	var uring error
	if _, _, e := unix.Syscall(unix.SYS_IO_URING_SETUP, 1, 0, 0); e != 0 {
		uring = e
	}
	fmt.Println("io_uring=" + errName(uring))
	fmt.Println("ifdown=" + errName(ioctlErr(unix.SIOCSIFFLAGS)))
	fmt.Println("ifname=" + errName(ioctlErr(unix.SIOCSIFNAME)))
	fmt.Println("ifread=" + errName(ioctlErr(unix.SIOCGIFFLAGS)))
}

func runConfineChild(t *testing.T, spec string) map[string]string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "PHONE_NFCD_CONFINE="+spec)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("--controller %s: %v\n%s", spec, err, out)
	}
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	return got
}

// On the kernel's NFC subsystem (the 6T) phone-nfcd, confined, opens no
// netlink socket but a generic one, on any of its threads, no io_uring,
// and asks for no request that changes an interface; local sockets still
// open and interfaces still read. A raw NCI controller's (the QCM6490
// candybars') and the simulated one's (QEMU) get no filter: the routes
// open and the requests reach the interfaces as before. Needs no root.
func TestConfine(t *testing.T) {
	kernel := map[string]string{"filters": "1", "route": "EPERM", "route-elsewhere": "EPERM", "netfilter": "EPERM",
		"generic": "ok", "unix": "ok", "io_uring": "EPERM", "ifdown": "EPERM", "ifname": "EPERM", "ifread": "EFAULT"}
	other := map[string]string{"filters": "0", "route": "ok", "route-elsewhere": "ok", "generic": "ok", "unix": "ok",
		"ifdown": "EFAULT", "ifname": "EFAULT", "ifread": "EFAULT"}
	for _, c := range []struct {
		spec string
		want map[string]string
	}{
		{"netlink", kernel},
		{"netlink:nfc0", kernel},
		{"nci:/dev/nxp-nci", other},
		{"sim", other},
	} {
		got := runConfineChild(t, c.spec)
		t.Logf("--controller %s: %v", c.spec, got)
		for k, v := range c.want {
			if k == "filters" && got[k] == "" {
				continue
			}
			if got[k] != v {
				t.Errorf("--controller %s: %s = %q, want %q", c.spec, k, got[k], v)
			}
		}
	}
}

func TestKernelDevice(t *testing.T) {
	for _, c := range []struct {
		spec, name string
		kernel     bool
	}{
		{"netlink", "", true},
		{"netlink:nfc1", "nfc1", true},
		{"netlinks", "", false},
		{"nci:/dev/nxp-nci", "", false},
		{"sim", "", false},
		{"", "", false},
	} {
		if name, kernel := kernelDevice(c.spec); name != c.name || kernel != c.kernel {
			t.Errorf("%q: %q, %v, want %q, %v", c.spec, name, kernel, c.name, c.kernel)
		}
	}
}
