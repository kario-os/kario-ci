package sandbox

import (
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

// The generic netlink filter's answers by call: netlink sockets of any
// protocol but the generic one, io_uring and the ioctls that change an
// interface fail with EPERM; every other call passes, the ones the app
// filter refuses too (systemd's filter is the service's for those), and
// the ioctls that read an interface. The kernel takes the family, the
// protocol and the request as 32 bits: one with an upper half is the same.
// programs/nfcd's TestConfine tries it on the kernel running the tests.
func TestGenericNetlinkFilterAnswers(t *testing.T) {
	f := genericNetlinkFilter()
	eperm := retErrno(unix.EPERM)
	const allow = unix.SECCOMP_RET_ALLOW
	for _, c := range []struct {
		name string
		nr   uint32
		args []uint64
		want uint32
	}{
		{"generic netlink", unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_RAW | unix.SOCK_CLOEXEC, unix.NETLINK_GENERIC}, allow},
		{"generic netlink, datagrams", unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_DGRAM, unix.NETLINK_GENERIC}, allow},
		{"the routes", unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_ROUTE}, eperm},
		{"the routes, the family's upper half", unix.SYS_SOCKET, []uint64{1<<32 | unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_ROUTE}, eperm},
		{"the routes, the protocol's upper half", unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_RAW, 1<<32 | unix.NETLINK_ROUTE}, eperm},
		{"generic netlink, the protocol's upper half", unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_RAW, 1<<32 | unix.NETLINK_GENERIC}, allow},
		{"netfilter", unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_NETFILTER}, eperm},
		{"xfrm", unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_XFRM}, eperm},
		{"socket diagnostics", unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_SOCK_DIAG}, eperm},
		{"device events", unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_DGRAM, unix.NETLINK_KOBJECT_UEVENT}, eperm},
		{"audit", unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_AUDIT}, eperm},
		{"NFC's raw socket", unix.SYS_SOCKET, []uint64{unix.AF_NFC, unix.SOCK_SEQPACKET, unix.NFC_SOCKPROTO_RAW}, allow},
		{"a local socket", unix.SYS_SOCKET, []uint64{unix.AF_UNIX, unix.SOCK_STREAM, 0}, allow},
		{"IPv4", unix.SYS_SOCKET, []uint64{unix.AF_INET, unix.SOCK_STREAM, 0}, allow},
		{"a local socket pair", unix.SYS_SOCKETPAIR, []uint64{unix.AF_UNIX, unix.SOCK_SEQPACKET, 0}, allow},
		{"io_uring_setup", unix.SYS_IO_URING_SETUP, []uint64{8, 0}, eperm},
		{"io_uring_enter", unix.SYS_IO_URING_ENTER, nil, eperm},
		{"io_uring_register", unix.SYS_IO_URING_REGISTER, nil, eperm},
		{"getpid", unix.SYS_GETPID, nil, allow},
		{"connect", unix.SYS_CONNECT, []uint64{3, 0, 0}, allow},
		{"sendmsg", unix.SYS_SENDMSG, []uint64{3, 0, 0}, allow},
		{"keyctl", unix.SYS_KEYCTL, nil, allow},
		{"clone3", unix.SYS_CLONE3, nil, allow},
		{"clone: a user namespace", unix.SYS_CLONE, []uint64{unix.CLONE_NEWUSER}, allow},
		{"ioctl: an interface's MAC", unix.SYS_IOCTL, []uint64{3, unix.SIOCGIFHWADDR, 0}, allow},
		{"ioctl: an interface's flags", unix.SYS_IOCTL, []uint64{3, unix.SIOCGIFFLAGS, 0}, allow},
		{"ioctl: an interface's index", unix.SYS_IOCTL, []uint64{3, unix.SIOCGIFINDEX, 0}, allow},
		{"ioctl: an interface's MTU", unix.SYS_IOCTL, []uint64{3, unix.SIOCGIFMTU, 0}, allow},
		{"ioctl: bytes waiting", unix.SYS_IOCTL, []uint64{3, unix.SIOCINQ, 0}, allow},
		{"ioctl: a terminal", unix.SYS_IOCTL, []uint64{0, unix.TCGETS, 0}, allow},
		{"ioctl: an interface down", unix.SYS_IOCTL, []uint64{3, unix.SIOCSIFFLAGS, 0}, eperm},
		{"ioctl: an interface down, the request's upper half", unix.SYS_IOCTL, []uint64{3, 1<<32 | unix.SIOCSIFFLAGS, 0}, eperm},
		{"ioctl: an interface's flags, the request's upper half", unix.SYS_IOCTL, []uint64{3, 1<<32 | unix.SIOCGIFFLAGS, 0}, allow},
		{"ioctl: the drivers' first", unix.SYS_IOCTL, []uint64{3, unix.SIOCDEVPRIVATE, 0}, eperm},
		{"ioctl: the drivers' last", unix.SYS_IOCTL, []uint64{3, unix.SIOCDEVPRIVATE + 15, 0}, eperm},
		{"ioctl: below the drivers'", unix.SYS_IOCTL, []uint64{3, unix.SIOCDEVPRIVATE - 1, 0}, allow},
		{"ioctl: above the drivers'", unix.SYS_IOCTL, []uint64{3, unix.SIOCDEVPRIVATE + 16, 0}, allow},
		{"ioctl: wireless extensions' first", unix.SYS_IOCTL, []uint64{3, 0x8b00, 0}, eperm},
		{"ioctl: a Wi-Fi network's name", unix.SYS_IOCTL, []uint64{3, 0x8b1a, 0}, eperm},
		{"ioctl: wireless extensions' last", unix.SYS_IOCTL, []uint64{3, 0x8bff, 0}, eperm},
		{"ioctl: below the wireless extensions'", unix.SYS_IOCTL, []uint64{3, 0x8aff, 0}, allow},
		{"ioctl: above the wireless extensions'", unix.SYS_IOCTL, []uint64{3, 0x8c00, 0}, allow},
	} {
		if got := runFilter(t, f, auditArch, c.nr, c.args...); got != c.want {
			t.Errorf("%s: %#x, want %#x", c.name, got, c.want)
		}
	}
	for _, req := range interfaceIoctls {
		if got := runFilter(t, f, auditArch, unix.SYS_IOCTL, 3, uint64(req), 0); got != eperm {
			t.Errorf("ioctl %#x: %#x, want EPERM", req, got)
		}
	}
	for _, req := range []uint32{unix.SIOCSIFNAME, unix.SIOCSIFHWADDR, unix.SIOCSIFMTU, unix.SIOCETHTOOL,
		unix.SIOCBRADDBR, unix.SIOCGIFBR, unix.SIOCGIFVLAN, unix.SIOCSIFVLAN} {
		if !slices.Contains(interfaceIoctls, req) {
			t.Errorf("ioctl %#x is not refused", req)
		}
	}
}
