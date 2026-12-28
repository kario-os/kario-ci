package sandbox

import (
	"errors"
	"slices"
	"unsafe"

	"golang.org/x/sys/unix"
)

// denied syscalls return EPERM. The list follows what Android's app filter
// and container runtimes block: debugging other processes, changing the
// filesystem view, kernel modules and images, eBPF and perf, keyrings,
// io_uring, clock and system state.
var denied = append([]uintptr{
	unix.SYS_PTRACE, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV, unix.SYS_PIDFD_GETFD,
	unix.SYS_MOUNT, unix.SYS_UMOUNT2, unix.SYS_PIVOT_ROOT, unix.SYS_CHROOT,
	unix.SYS_FSOPEN, unix.SYS_FSCONFIG, unix.SYS_FSMOUNT, unix.SYS_FSPICK,
	unix.SYS_MOVE_MOUNT, unix.SYS_OPEN_TREE, unix.SYS_MOUNT_SETATTR,
	unix.SYS_UNSHARE, unix.SYS_SETNS,
	unix.SYS_INIT_MODULE, unix.SYS_FINIT_MODULE, unix.SYS_DELETE_MODULE,
	unix.SYS_KEXEC_LOAD, unix.SYS_KEXEC_FILE_LOAD, unix.SYS_REBOOT,
	unix.SYS_BPF, unix.SYS_PERF_EVENT_OPEN, unix.SYS_USERFAULTFD,
	unix.SYS_KEYCTL, unix.SYS_ADD_KEY, unix.SYS_REQUEST_KEY,
	unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER,
	unix.SYS_SWAPON, unix.SYS_SWAPOFF, unix.SYS_ACCT, unix.SYS_QUOTACTL,
	unix.SYS_SETTIMEOFDAY, unix.SYS_CLOCK_SETTIME, unix.SYS_CLOCK_ADJTIME, unix.SYS_ADJTIMEX,
	unix.SYS_OPEN_BY_HANDLE_AT, unix.SYS_NAME_TO_HANDLE_AT, unix.SYS_SYSLOG,
	unix.SYS_FANOTIFY_INIT, unix.SYS_VHANGUP,
}, archDenied...)

const cloneNamespaces = unix.CLONE_NEWNS | unix.CLONE_NEWCGROUP | unix.CLONE_NEWUTS |
	unix.CLONE_NEWIPC | unix.CLONE_NEWUSER | unix.CLONE_NEWPID | unix.CLONE_NEWNET

// socketFamilies are the socket families an app may make: local sockets,
// IPv4 and IPv6, and netlink for the protocols filter names (the routing
// one, through which libc and language runtimes read addresses and
// interfaces). Any other family fails with EAFNOSUPPORT, as a family the
// kernel lacks does: from the initial network namespace an app with "net"
// shares, they reach past the system's services and the permissions the
// broker checks (Qualcomm's IPC router, AF_QIPCRTR, to the modem's QMI
// services; AF_BLUETOOTH to the radio; netlink's generic family to
// nl80211's scan results, socket diagnostics to every app's connections),
// and the rest (AF_ALG, AF_VSOCK, ...) only add kernel code to attack.
var socketFamilies = []uint32{unix.AF_UNIX, unix.AF_INET, unix.AF_INET6}

// macIoctls are the ioctl(2) requests that read a network interface's MAC
// address on any socket, without a privilege: SIOCGIFHWADDR the address in
// use, SIOCETHTOOL the permanent one (ETHTOOL_GPERMADDR, among commands in
// memory the filter cannot read), the factory MAC a random Wi-Fi address
// leaves in place. Either names the phone through a factory reset.
var macIoctls = []uint32{unix.SIOCGIFHWADDR, unix.SIOCETHTOOL}

// wirelessExtensions are Wi-Fi's wireless extensions' requests, SIOCIWFIRST
// to SIOCIWLAST as [first, end), on any socket. Those that read take no
// privilege: SIOCGIWAP the access point's MAC (a location), SIOCGIWSCAN the
// last scan's results, past the refusal of nl80211 (socketFamilies). A
// kernel with CONFIG_WEXT_CORE hands them to a driver that has handlers for
// them, as vendors' out-of-tree drivers may.
var wirelessExtensions = [2]uint32{0x8b00, 0x8c00}

// The filters' classic BPF and where struct seccomp_data keeps the call's
// number, its architecture and its arguments (args[n] at 16+8n, the low
// half on little-endian, which both supported architectures are).
const (
	bpfLd   = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
	bpfJeq  = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
	bpfJge  = unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K
	bpfJset = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
	bpfRet  = unix.BPF_RET | unix.BPF_K

	dataNR   = 0
	dataArch = 4
	dataArg0 = 16
	dataArg1 = 24
	dataArg2 = 32
)

func retErrno(e unix.Errno) uint32 { return unix.SECCOMP_RET_ERRNO | uint32(e) }

// filter is the app filter: denied, the MAC ioctls and the wireless
// extensions, the socket families, and clone's namespace flags. Device
// helpers (p.Helper with p.Devices) may also listen to the kernel's device
// events, as libcamera's device enumerator does; a process given devices
// otherwise (the web process its video decoder's) may not. With
// p.NoSockets no socket is made at all.
func filter(p Policy) []unix.SockFilter {
	f := prologue()
	nrs := denied
	if p.NoSockets {
		nrs = slices.Concat(denied, []uintptr{unix.SYS_SOCKET, unix.SYS_SOCKETPAIR})
	}
	for _, nr := range nrs {
		f = append(f, unix.SockFilter{Code: bpfJeq, Jf: 1, K: uint32(nr)}, unix.SockFilter{Code: bpfRet, K: retErrno(unix.EPERM)})
	}
	f = append(f, ioctlCheck(macIoctls, [][2]uint32{wirelessExtensions})...)
	protos := []uint32{unix.NETLINK_ROUTE}
	if p.Helper && len(p.Devices) > 0 {
		protos = append(protos, unix.NETLINK_KOBJECT_UEVENT)
	}
	f = append(f, socketCheck(unix.SYS_SOCKET, protos)...)
	f = append(f, socketCheck(unix.SYS_SOCKETPAIR, protos)...)
	return append(f, cloneCheck()...)
}

// prologue kills a process calling in another ABI, whose numbers the rest
// of a filter does not know: another architecture's (32-bit arm or x86)
// and, on x86_64, the x32 ABI's (x32Bit set; -1, a call a debugger
// skipped, passes). It leaves the call's number loaded.
func prologue() []unix.SockFilter {
	p := []unix.SockFilter{
		{Code: bpfLd, K: dataArch},
		{Code: bpfJeq, Jt: 1, K: auditArch},
		{Code: bpfRet, K: unix.SECCOMP_RET_KILL_PROCESS},
		{Code: bpfLd, K: dataNR},
	}
	if x32Bit != 0 {
		p = append(p,
			unix.SockFilter{Code: bpfJge, Jf: 2, K: x32Bit},
			unix.SockFilter{Code: bpfJeq, Jt: 1, K: 0xffffffff},
			unix.SockFilter{Code: bpfRet, K: unix.SECCOMP_RET_KILL_PROCESS})
	}
	return p
}

// ioctlCheck is a filter's part for ioctl(2): the requests in reqs and in
// ranges ([first, end), in order) fail with EPERM, any other passes. The
// kernel takes the request as 32 bits, the low half the filter compares.
// Other calls pass over it with their number still loaded.
func ioctlCheck(reqs []uint32, ranges [][2]uint32) []unix.SockFilter {
	n, m := len(reqs), len(ranges)
	p := []unix.SockFilter{{Code: bpfJeq, Jf: uint8(n + 2*m + 3), K: unix.SYS_IOCTL}, {Code: bpfLd, K: dataArg1}}
	for i, req := range reqs {
		p = append(p, unix.SockFilter{Code: bpfJeq, Jt: uint8(n + 2*m - i), K: req})
	}
	for j, r := range ranges {
		// below the range: allowed; in it: refused; above: the next range.
		out := uint8(2*(m-j) - 1)
		p = append(p, unix.SockFilter{Code: bpfJge, Jf: out, K: r[0]}, unix.SockFilter{Code: bpfJge, Jf: out, K: r[1]})
	}
	return append(p,
		unix.SockFilter{Code: bpfRet, K: unix.SECCOMP_RET_ALLOW},
		unix.SockFilter{Code: bpfRet, K: retErrno(unix.EPERM)})
}

// socketCheck is the part of the app filter for socket(2) or
// socketpair(2), nr: socketFamilies pass, netlink with one of protos
// (EPROTONOSUPPORT otherwise), any other family fails with EAFNOSUPPORT.
// Other calls pass over it with their number still loaded.
func socketCheck(nr uint32, protos []uint32) []unix.SockFilter {
	n := 2 + len(socketFamilies) + 2 + len(protos) + 3
	var p []unix.SockFilter
	// to is the jump from the instruction appended next to one of the three
	// returns closing the part: 0 refuses the protocol, 1 the family, 2
	// allows.
	to := func(ret int) uint8 { return uint8(n - 3 + ret - len(p) - 1) }
	p = append(p, unix.SockFilter{Code: bpfJeq, Jf: uint8(n - 1), K: nr}, unix.SockFilter{Code: bpfLd, K: dataArg0})
	for _, fam := range socketFamilies {
		p = append(p, unix.SockFilter{Code: bpfJeq, Jt: to(2), K: fam})
	}
	p = append(p, unix.SockFilter{Code: bpfJeq, Jf: to(1), K: unix.AF_NETLINK})
	p = append(p, unix.SockFilter{Code: bpfLd, K: dataArg2})
	for _, proto := range protos {
		p = append(p, unix.SockFilter{Code: bpfJeq, Jt: to(2), K: proto})
	}
	return append(p,
		unix.SockFilter{Code: bpfRet, K: retErrno(unix.EPROTONOSUPPORT)},
		unix.SockFilter{Code: bpfRet, K: retErrno(unix.EAFNOSUPPORT)},
		unix.SockFilter{Code: bpfRet, K: unix.SECCOMP_RET_ALLOW})
}

// cloneCheck ends a filter: clone3 passes its flags in memory the filter
// cannot read, and ENOSYS makes libc fall back to clone, whose namespace
// flags fail with EPERM; anything else is allowed.
func cloneCheck() []unix.SockFilter {
	return []unix.SockFilter{
		{Code: bpfJeq, Jf: 1, K: unix.SYS_CLONE3},
		{Code: bpfRet, K: retErrno(unix.ENOSYS)},
		{Code: bpfJeq, Jf: 3, K: unix.SYS_CLONE},
		{Code: bpfLd, K: dataArg0},
		{Code: bpfJset, Jf: 1, K: cloneNamespaces},
		{Code: bpfRet, K: retErrno(unix.EPERM)},
		{Code: bpfRet, K: unix.SECCOMP_RET_ALLOW},
	}
}

// Installing a filter; tests replace both with old kernels' answers.
var (
	seccompTSync = func(prog *unix.SockFprog) error {
		_, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC,
			uintptr(unsafe.Pointer(prog)))
		if errno != 0 {
			return errno
		}
		return nil
	}
	prctlFilter = func(prog *unix.SockFprog) error {
		return unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER, uintptr(unsafe.Pointer(prog)), 0, 0)
	}
)

// seccomp filters every thread, or before Linux 3.17 (no seccomp(2)) the
// calling thread only: Apply's caller execs from it next, and exec leaves
// no other thread, so the app runs under the filter all the same.
func seccomp(p Policy) error {
	f := filter(p)
	prog := unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]}
	err := seccompTSync(&prog)
	if errors.Is(err, unix.ENOSYS) {
		err = prctlFilter(&prog)
	}
	return err
}
