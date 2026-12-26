package sandbox

import (
	"encoding/binary"
	"testing"

	"golang.org/x/sys/unix"
)

// runFilter runs a filter as the kernel runs it on a call: its number, its
// architecture and its arguments; it returns the filter's answer.
func runFilter(t *testing.T, f []unix.SockFilter, arch, nr uint32, args ...uint64) uint32 {
	t.Helper()
	var data [64]byte
	binary.LittleEndian.PutUint32(data[0:], nr)
	binary.LittleEndian.PutUint32(data[4:], arch)
	for i, a := range args {
		binary.LittleEndian.PutUint64(data[16+8*i:], a)
	}
	var a uint32
	for pc := 0; pc < len(f); pc++ {
		ins := f[pc]
		taken := false
		switch ins.Code {
		case unix.BPF_LD | unix.BPF_W | unix.BPF_ABS:
			if ins.K%4 != 0 || ins.K >= uint32(len(data)) {
				t.Fatalf("instruction %d loads at %d", pc, ins.K)
			}
			a = binary.LittleEndian.Uint32(data[ins.K:])
			continue
		case unix.BPF_RET | unix.BPF_K:
			return ins.K
		case unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K:
			taken = a == ins.K
		case unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K:
			taken = a >= ins.K
		case unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K:
			taken = a&ins.K != 0
		default:
			t.Fatalf("instruction %d: code %#x", pc, ins.Code)
		}
		if taken {
			pc += int(ins.Jt)
		} else {
			pc += int(ins.Jf)
		}
	}
	t.Fatalf("the filter ran past its end on %#x", nr)
	return 0
}

var helperFilter = denyFilter(append(append(append([]uintptr{}, denied...), archDenied...), helperDenied...))

// vidiocQueryctrl is V4L2's VIDIOC_QUERYCTRL, _IOWR('V', 36, struct
// v4l2_queryctrl): phone-camerad asks the lens's range with it.
const vidiocQueryctrl = 0xc0445624

// A call of another ABI kills the process in both filters, whatever its
// number: another architecture's, and on x86_64 the x32 ABI's, which comes
// with x86_64's audit arch and would pass every check by number (keyctl is
// 250|0x40000000 there). -1, a call a debugger skipped, is no such call.
func TestFiltersKillOtherABIs(t *testing.T) {
	const kill = unix.SECCOMP_RET_KILL_PROCESS
	for name, f := range map[string][]unix.SockFilter{"app": filter(Policy{}), "helper": helperFilter, "socketless": filter(Policy{NoSockets: true}),
		"generic netlink": genericNetlinkFilter()} {
		for _, arch := range []uint32{unix.AUDIT_ARCH_I386, unix.AUDIT_ARCH_ARM} {
			if got := runFilter(t, f, arch, unix.SYS_GETPID); got != kill {
				t.Errorf("%s filter: arch %#x answered %#x, want the process killed", name, arch, got)
			}
		}
		if got := runFilter(t, f, auditArch, 0xffffffff); got != unix.SECCOMP_RET_ALLOW {
			t.Errorf("%s filter: -1 answered %#x, want it allowed", name, got)
		}
		if x32Bit == 0 {
			continue
		}
		for _, nr := range []uint32{unix.SYS_KEYCTL, unix.SYS_UNSHARE, unix.SYS_PTRACE, unix.SYS_GETPID, 520} {
			if got := runFilter(t, f, auditArch, x32Bit|nr); got != kill {
				t.Errorf("%s filter: x32 call %d answered %#x, want the process killed", name, nr, got)
			}
		}
	}
}

// The app filter's answers by call: the denied list, clone's flags, the
// MAC ioctls and the socket families (TestApply tries a few on the kernel
// running the tests). A device helper also gets the kernel's device
// events, the web process with its video decoder's node not; a policy
// without sockets (the decoders') makes none of any family. The kernel
// takes an ioctl's request as 32 bits: one with an upper half is the same
// request.
func TestFilterAnswers(t *testing.T) {
	app, device := filter(Policy{}), filter(Policy{Helper: true, Devices: []string{"/dev/video*"}})
	web := filter(Policy{Devices: []string{"/dev/video0"}, Groups: []uint32{9820}, GPU: true})
	none := filter(Policy{Helper: true, NoSockets: true})
	eperm, family, proto := retErrno(unix.EPERM), retErrno(unix.EAFNOSUPPORT), retErrno(unix.EPROTONOSUPPORT)
	const allow = unix.SECCOMP_RET_ALLOW
	for _, c := range []struct {
		name string
		f    []unix.SockFilter
		nr   uint32
		args []uint64
		want uint32
	}{
		{"getpid", app, unix.SYS_GETPID, nil, allow},
		{"keyctl", app, unix.SYS_KEYCTL, nil, eperm},
		{"bpf", app, unix.SYS_BPF, nil, eperm},
		{"clone3", app, unix.SYS_CLONE3, nil, retErrno(unix.ENOSYS)},
		{"clone: a thread", app, unix.SYS_CLONE, []uint64{unix.CLONE_VM | unix.CLONE_THREAD}, allow},
		{"clone: a user namespace", app, unix.SYS_CLONE, []uint64{unix.CLONE_NEWUSER}, eperm},
		{"ioctl: an interface's MAC", app, unix.SYS_IOCTL, []uint64{3, unix.SIOCGIFHWADDR, 0}, eperm},
		{"ioctl: ethtool (the permanent MAC)", app, unix.SYS_IOCTL, []uint64{3, unix.SIOCETHTOOL, 0}, eperm},
		{"ioctl: the request's upper half", app, unix.SYS_IOCTL, []uint64{3, 1<<32 | unix.SIOCGIFHWADDR, 0}, eperm},
		{"ioctl: an interface's address", app, unix.SYS_IOCTL, []uint64{3, unix.SIOCGIFADDR, 0}, allow},
		{"ioctl: an interface's index", app, unix.SYS_IOCTL, []uint64{3, unix.SIOCGIFINDEX, 0}, allow},
		{"ioctl: a terminal's size", app, unix.SYS_IOCTL, []uint64{1, unix.TIOCGWINSZ, 0}, allow},
		{"a local socket", app, unix.SYS_SOCKET, []uint64{unix.AF_UNIX, unix.SOCK_STREAM, 0}, allow},
		{"IPv4", app, unix.SYS_SOCKET, []uint64{unix.AF_INET, unix.SOCK_STREAM, 0}, allow},
		{"IPv6", app, unix.SYS_SOCKET, []uint64{unix.AF_INET6, unix.SOCK_DGRAM, 0}, allow},
		{"netlink's routes", app, unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_ROUTE}, allow},
		{"a local socket pair", app, unix.SYS_SOCKETPAIR, []uint64{unix.AF_UNIX, unix.SOCK_SEQPACKET, 0}, allow},
		{"the family's upper half", app, unix.SYS_SOCKET, []uint64{1<<32 | unix.AF_UNIX, unix.SOCK_STREAM, 0}, allow},
		{"nl80211 (netlink's generic family)", app, unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_GENERIC}, proto},
		{"socket diagnostics", app, unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_SOCK_DIAG}, proto},
		{"device events", app, unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_DGRAM, unix.NETLINK_KOBJECT_UEVENT}, proto},
		{"the modem's QMI services (QRTR)", app, unix.SYS_SOCKET, []uint64{unix.AF_QIPCRTR, unix.SOCK_DGRAM, 0}, family},
		{"Bluetooth", app, unix.SYS_SOCKET, []uint64{unix.AF_BLUETOOTH, unix.SOCK_RAW, unix.BTPROTO_HCI}, family},
		{"the kernel's crypto API", app, unix.SYS_SOCKET, []uint64{unix.AF_ALG, unix.SOCK_SEQPACKET, 0}, family},
		{"vsock", app, unix.SYS_SOCKET, []uint64{unix.AF_VSOCK, unix.SOCK_STREAM, 0}, family},
		{"packets", app, unix.SYS_SOCKET, []uint64{unix.AF_PACKET, unix.SOCK_RAW, 0}, family},
		{"a socket pair of another family", app, unix.SYS_SOCKETPAIR, []uint64{unix.AF_TIPC, unix.SOCK_SEQPACKET, 0}, family},
		{"a device helper: device events", device, unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_DGRAM, unix.NETLINK_KOBJECT_UEVENT}, allow},
		{"a device helper: nl80211", device, unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_GENERIC}, proto},
		{"a device helper: QRTR", device, unix.SYS_SOCKET, []uint64{unix.AF_QIPCRTR, unix.SOCK_DGRAM, 0}, family},
		{"a device helper: an interface's MAC", device, unix.SYS_IOCTL, []uint64{3, unix.SIOCGIFHWADDR, 0}, eperm},
		{"a device helper: ethtool", device, unix.SYS_IOCTL, []uint64{3, unix.SIOCETHTOOL, 0}, eperm},
		{"a device helper: a V4L2 control", device, unix.SYS_IOCTL, []uint64{3, vidiocQueryctrl, 0}, allow},
		{"the web view's decoder: device events", web, unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_DGRAM, unix.NETLINK_KOBJECT_UEVENT}, proto},
		{"the web view's decoder: a V4L2 control", web, unix.SYS_IOCTL, []uint64{3, vidiocQueryctrl, 0}, allow},
		{"no sockets: a local socket", none, unix.SYS_SOCKET, []uint64{unix.AF_UNIX, unix.SOCK_STREAM, 0}, eperm},
		{"no sockets: IPv4", none, unix.SYS_SOCKET, []uint64{unix.AF_INET, unix.SOCK_STREAM, 0}, eperm},
		{"no sockets: IPv6", none, unix.SYS_SOCKET, []uint64{unix.AF_INET6, unix.SOCK_DGRAM, 0}, eperm},
		{"no sockets: netlink's routes", none, unix.SYS_SOCKET, []uint64{unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_ROUTE}, eperm},
		{"no sockets: QRTR", none, unix.SYS_SOCKET, []uint64{unix.AF_QIPCRTR, unix.SOCK_DGRAM, 0}, eperm},
		{"no sockets: a local socket pair", none, unix.SYS_SOCKETPAIR, []uint64{unix.AF_UNIX, unix.SOCK_SEQPACKET, 0}, eperm},
		{"no sockets: getpid", none, unix.SYS_GETPID, nil, allow},
		{"no sockets: keyctl", none, unix.SYS_KEYCTL, nil, eperm},
		{"no sockets: a thread", none, unix.SYS_CLONE, []uint64{unix.CLONE_VM | unix.CLONE_THREAD}, allow},
		{"no sockets: a user namespace", none, unix.SYS_CLONE, []uint64{unix.CLONE_NEWUSER}, eperm},
		{"no sockets: an interface's MAC", none, unix.SYS_IOCTL, []uint64{3, unix.SIOCGIFHWADDR, 0}, eperm},
		{"no sockets: a terminal's size", none, unix.SYS_IOCTL, []uint64{1, unix.TIOCGWINSZ, 0}, allow},
	} {
		if got := runFilter(t, c.f, auditArch, c.nr, c.args...); got != c.want {
			t.Errorf("%s: %#x, want %#x", c.name, got, c.want)
		}
	}
}

// Every profile the app filter has refuses the wireless extensions'
// requests, 0x8b00 to 0x8bff, on the kernels without them too; the
// requests on either side pass. The kernel takes the request as 32 bits:
// an upper half changes nothing, either way.
func TestFilterWirelessExtensions(t *testing.T) {
	eperm := retErrno(unix.EPERM)
	const allow = unix.SECCOMP_RET_ALLOW
	for name, f := range map[string][]unix.SockFilter{
		"app":                    filter(Policy{}),
		"a device helper":        filter(Policy{Helper: true, Devices: []string{"/dev/video*"}}),
		"the web view's decoder": filter(Policy{Devices: []string{"/dev/video0"}, Groups: []uint32{9820}, GPU: true}),
		"no sockets":             filter(Policy{Helper: true, NoSockets: true}),
	} {
		for _, c := range []struct {
			name string
			req  uint64
			want uint32
		}{
			{"the first", 0x8b00, eperm},
			{"SIOCGIWAP (the access point's MAC)", 0x8b15, eperm},
			{"SIOCGIWSCAN (the last scan)", 0x8b19, eperm},
			{"the drivers' first private one", 0x8be1, eperm},
			{"the last", 0x8bff, eperm},
			{"one below", 0x8aff, allow},
			{"one above", 0x8c00, allow},
			{"the first, the request's upper half", 1<<32 | 0x8b00, eperm},
			{"SIOCGIWAP, the request's upper half all ones", 0xffffffff<<32 | 0x8b15, eperm},
			{"one above, the request's upper half", 1<<32 | 0x8c00, allow},
			{"an interface's address, SIOCGIWAP in the upper half", 0x8b15<<32 | unix.SIOCGIFADDR, allow},
		} {
			if got := runFilter(t, f, auditArch, unix.SYS_IOCTL, 3, c.req, 0); got != c.want {
				t.Errorf("%s filter: ioctl %s (%#x): %#x, want %#x", name, c.name, c.req, got, c.want)
			}
		}
	}
}
