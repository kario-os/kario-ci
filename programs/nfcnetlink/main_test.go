package nfcnetlink

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/kario-os/kario/wire"
	"golang.org/x/sys/unix"
)

// confine is tried in a child process, started before TestMain runs (init
// sees the variable first): a filter cannot be lifted again.
func init() {
	if _, ok := os.LookupEnv("PHONE_NFCNETLINK_CONFINE"); ok {
		confineChild()
		os.Exit(0)
	}
}

// Root and the client's user may use it, by the peer's uid alone: not by
// its group, and nobody but root when the user is unknown, uid 0 included.
func TestAllowed(t *testing.T) {
	for _, c := range []struct {
		peer  wire.Peer
		uid   uint32
		known bool
		want  bool
	}{
		{wire.Peer{UID: 0, GID: 0}, 9807, true, true},
		{wire.Peer{UID: 0, GID: 0}, 0, false, true},
		{wire.Peer{UID: 9807, GID: 9807}, 9807, true, true},
		{wire.Peer{UID: 9901, GID: 9807, Groups: []uint32{9807}}, 9807, true, false},
		{wire.Peer{UID: 9807, GID: 9807}, 0, false, false},
		{wire.Peer{UID: 1000, GID: 0}, 0, false, false},
	} {
		if got := allowed(&c.peer, c.uid, c.known); got != c.want {
			t.Errorf("%+v, user %d (known %v): %v", c.peer, c.uid, c.known, got)
		}
	}
}

// It runs only as systemd's instance of an Accept=yes socket: one
// connection, for this process.
func TestConnection(t *testing.T) {
	for _, env := range [][2]string{{"", ""}, {"1", "1"}, {strconv.Itoa(os.Getpid()), "2"}, {strconv.Itoa(os.Getpid()), ""}} {
		t.Setenv("LISTEN_PID", env[0])
		t.Setenv("LISTEN_FDS", env[1])
		if f, err := connection(); err == nil {
			t.Errorf("LISTEN_PID=%q LISTEN_FDS=%q: %v", env[0], env[1], f.Name())
		}
	}
}

// A caller neither root nor the client's user is hung up on before the
// subsystem is opened.
func TestRefused(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may always use it")
	}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fds[1])
	err = serve(os.NewFile(uintptr(fds[0]), "connection"), "phone-nfcd-test-no-such-user")
	if err == nil || !strings.Contains(err.Error(), "neither root nor") {
		t.Fatalf("an outsider: %v", err)
	}
	if n, err := syscall.Read(fds[1], make([]byte, 16)); n != 0 || err != nil {
		t.Errorf("the connection: %d bytes, %v", n, err)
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

// confineChild confines itself as phone-nfcnetlink does and reports what
// it may open then, from its own thread and from one that ran before the
// filter (seccomp must have given it the filter too).
func confineChild() {
	before := seccompFilters()
	ready, try, elsewhere := make(chan struct{}), make(chan struct{}), make(chan error)
	go func() {
		runtime.LockOSThread()
		close(ready)
		<-try
		elsewhere <- socketErr(unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_ROUTE)
	}()
	<-ready
	if err := confine(); err != nil {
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

// Confined, phone-nfcnetlink opens no netlink socket but a generic one,
// on any of its threads, no io_uring, and asks for no request that
// changes an interface; local sockets still open and interfaces still
// read. Needs no root.
func TestConfine(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "PHONE_NFCNETLINK_CONFINE=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	t.Logf("%v", got)
	for k, v := range map[string]string{"filters": "1", "route": "EPERM", "route-elsewhere": "EPERM", "netfilter": "EPERM",
		"generic": "ok", "unix": "ok", "io_uring": "EPERM", "ifdown": "EPERM", "ifname": "EPERM", "ifread": "EFAULT"} {
		if k == "filters" && got[k] == "" {
			continue
		}
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}
