package sandbox

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/unix"
)

// GenericNetlinkOnly is the filter a service that holds CAP_NET_ADMIN for
// generic netlink alone puts on itself once its sockets are open
// (phone-nfcd on the kernel's NFC subsystem): systemd narrows sockets by
// family, not by netlink protocol. From then on no thread makes a netlink
// socket of another protocol (the routes and addresses, netfilter, xfrm,
// ...) or an io_uring, whose socket operation (Linux 5.19) makes sockets
// without the call this filter sees, or asks for one of interfaceIoctls;
// each fails with EPERM. Every other call passes, but another ABI's, which
// kill the process as in the other filters. It needs neither root nor
// Landlock.
func GenericNetlinkOnly() error {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	f := genericNetlinkFilter()
	prog := unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]}
	tid, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC,
		uintptr(unsafe.Pointer(&prog)))
	switch {
	case errno != 0:
		return fmt.Errorf("seccomp: %w", errno)
	case tid != 0:
		return fmt.Errorf("seccomp: thread %d could not take the filter", tid)
	}
	return nil
}

// interfaceIoctls are the ioctl(2) requests that change a network
// interface, a bridge, a bond or a VLAN. On a local, netlink or NFC socket
// the kernel hands a request the family does not know to the interfaces'
// (dev_ioctl), where CAP_NET_ADMIN is all they ask; the bridge's and the
// VLANs' get requests reach the same handlers as their set ones, which
// read the command from the argument. The address and route requests need
// an IPv4 socket, which the unit refuses already; they are here so that
// the filter holds without it.
var interfaceIoctls = []uint32{
	unix.SIOCSIFFLAGS, unix.SIOCSIFMETRIC, unix.SIOCSIFMTU, unix.SIOCSIFHWADDR, unix.SIOCSIFNAME,
	unix.SIOCSIFMAP, unix.SIOCSIFTXQLEN, unix.SIOCSIFSLAVE, unix.SIOCADDMULTI, unix.SIOCDELMULTI,
	unix.SIOCSIFHWBROADCAST, unix.SIOCETHTOOL, unix.SIOCSMIIREG, unix.SIOCSHWTSTAMP, unix.SIOCWANDEV,
	unix.SIOCBONDENSLAVE, unix.SIOCBONDRELEASE, unix.SIOCBONDSETHWADDR, unix.SIOCBONDCHANGEACTIVE,
	unix.SIOCBRADDBR, unix.SIOCBRDELBR, unix.SIOCBRADDIF, unix.SIOCBRDELIF, unix.SIOCGIFBR, unix.SIOCSIFBR,
	unix.SIOCGIFVLAN, unix.SIOCSIFVLAN,
	unix.SIOCSIFADDR, unix.SIOCDIFADDR, unix.SIOCADDRT, unix.SIOCDELRT,
}

// interfaceIoctlRanges are the requests refused as ranges, [first, end),
// in order: the drivers' own (SIOCDEVPRIVATE and the fifteen after it) and
// the wireless extensions' (SIOCIWFIRST to SIOCIWLAST), whose set requests
// ask for CAP_NET_ADMIN alone.
var interfaceIoctlRanges = [][2]uint32{{unix.SIOCDEVPRIVATE, unix.SIOCDEVPRIVATE + 16}, {0x8b00, 0x8c00}}

func genericNetlinkFilter() []unix.SockFilter {
	p := prologue()
	for _, nr := range []uintptr{unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER} {
		p = append(p, unix.SockFilter{Code: bpfJeq, Jf: 1, K: uint32(nr)}, unix.SockFilter{Code: bpfRet, K: retErrno(unix.EPERM)})
	}
	p = append(p, interfaceIoctlCheck()...)
	return append(p,
		unix.SockFilter{Code: bpfJeq, Jf: 5, K: unix.SYS_SOCKET},
		unix.SockFilter{Code: bpfLd, K: dataArg0},
		unix.SockFilter{Code: bpfJeq, Jf: 3, K: unix.AF_NETLINK},
		unix.SockFilter{Code: bpfLd, K: dataArg2},
		unix.SockFilter{Code: bpfJeq, Jt: 1, K: unix.NETLINK_GENERIC},
		unix.SockFilter{Code: bpfRet, K: retErrno(unix.EPERM)},
		unix.SockFilter{Code: bpfRet, K: unix.SECCOMP_RET_ALLOW})
}

// interfaceIoctlCheck is the filter's part for ioctl(2): interfaceIoctls
// and interfaceIoctlRanges fail with EPERM, any other request passes. The
// kernel takes the request as 32 bits, the low half the filter compares.
// Other calls pass over it with their number still loaded.
func interfaceIoctlCheck() []unix.SockFilter {
	n, m := len(interfaceIoctls), len(interfaceIoctlRanges)
	p := []unix.SockFilter{{Code: bpfJeq, Jf: uint8(n + 2*m + 3), K: unix.SYS_IOCTL}, {Code: bpfLd, K: dataArg1}}
	for i, req := range interfaceIoctls {
		p = append(p, unix.SockFilter{Code: bpfJeq, Jt: uint8(n + 2*m - i), K: req})
	}
	for j, r := range interfaceIoctlRanges {
		// below the range: allowed; in it: refused; above: the next range.
		out := uint8(2*(m-j) - 1)
		p = append(p, unix.SockFilter{Code: bpfJge, Jf: out, K: r[0]}, unix.SockFilter{Code: bpfJge, Jf: out, K: r[1]})
	}
	return append(p,
		unix.SockFilter{Code: bpfRet, K: unix.SECCOMP_RET_ALLOW},
		unix.SockFilter{Code: bpfRet, K: retErrno(unix.EPERM)})
}
