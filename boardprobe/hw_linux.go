//go:build linux

package boardprobe

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/hal"
)

// System is the running kernel's hardware, its files under root.
func System(root string) Hardware { return linuxHW{root} }

type linuxHW struct{ root string }

func (h linuxHW) path(p string) string { return filepath.Join(h.root, p) }

// i2cSlave is I2C_SLAVE: the address the adapter's reads go to; EBUSY
// where a driver has the client.
const i2cSlave = 0x0703

func (h linuxHW) Ask(bus, addr int) error {
	fd, err := unix.Open(h.path(fmt.Sprintf("/dev/i2c-%d", bus)), unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.IoctlSetInt(fd, i2cSlave, addr); err == unix.EBUSY {
		return nil
	} else if err != nil {
		return err
	}
	var b [1]byte
	_, err = unix.Read(fd, b[:])
	return err
}

// elemList is struct snd_ctl_elem_list.
type elemList struct {
	offset, space, used, count uint32
	pids                       unsafe.Pointer
	reserved                   [50]byte
}

// elemIDSize is struct snd_ctl_elem_id's: numid, iface, device and
// subdevice, a name of 44 bytes, index.
const elemIDSize = 64

func (h linuxHW) Controls(card int) ([]string, error) {
	fd, err := unix.Open(h.path(fmt.Sprintf("/dev/snd/controlC%d", card)), unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	const req = 0xc0000000 | unsafe.Sizeof(elemList{})<<16 | 'U'<<8 | 0x10
	l := &elemList{}
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, uintptr(unsafe.Pointer(l))); e != 0 {
		return nil, e
	}
	if l.count == 0 {
		return nil, nil
	}
	ids := make([]byte, int(l.count)*elemIDSize)
	l.space, l.pids = l.count, unsafe.Pointer(&ids[0])
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, uintptr(unsafe.Pointer(l))); e != 0 {
		return nil, e
	}
	runtime.KeepAlive(ids)
	var names []string
	for i := range int(min(l.used, l.count)) {
		name := ids[i*elemIDSize+16 : i*elemIDSize+60]
		if n := bytes.IndexByte(name, 0); n >= 0 {
			name = name[:n]
		}
		names = append(names, string(name))
	}
	return names, nil
}

// qrtrPortCtrl is the port of QRTR's name service on each node.
const qrtrPortCtrl = 0xfffffffe

// sockaddrQrtr is struct sockaddr_qrtr.
type sockaddrQrtr struct {
	family     uint16
	_          uint16
	node, port uint32
}

// qrtrSocket is a QRTR socket whose reads give up after timeout, with its
// own address (the local node's).
func qrtrSocket(timeout time.Duration) (int, *sockaddrQrtr, error) {
	fd, err := unix.Socket(unix.AF_QIPCRTR, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return -1, nil, err
	}
	tv := unix.NsecToTimeval(timeout.Nanoseconds())
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv); err != nil {
		unix.Close(fd)
		return -1, nil, err
	}
	sa := &sockaddrQrtr{}
	n := uint32(unsafe.Sizeof(*sa))
	if _, _, e := unix.Syscall(unix.SYS_GETSOCKNAME, uintptr(fd), uintptr(unsafe.Pointer(sa)), uintptr(unsafe.Pointer(&n))); e != 0 {
		unix.Close(fd)
		return -1, nil, e
	}
	return fd, sa, nil
}

func qrtrSend(fd int, b []byte, node, port uint32) error {
	to := &sockaddrQrtr{family: unix.AF_QIPCRTR, node: node, port: port}
	_, _, e := unix.Syscall6(unix.SYS_SENDTO, uintptr(fd), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0,
		uintptr(unsafe.Pointer(to)), unsafe.Sizeof(*to))
	runtime.KeepAlive(b)
	runtime.KeepAlive(to)
	if e != 0 {
		return e
	}
	return nil
}

func (h linuxHW) Services() ([]Service, error) {
	fd, local, err := qrtrSocket(2 * time.Second)
	if err != nil {
		return nil, fmt.Errorf("no QRTR socket (the kernel's qrtr): %w", err)
	}
	defer unix.Close(fd)
	if err := qrtrSend(fd, lookupPacket(), local.node, qrtrPortCtrl); err != nil {
		return nil, err
	}
	var out []Service
	buf := make([]byte, 256)
	for {
		n, err := unix.Read(fd, buf)
		if err != nil {
			return out, fmt.Errorf("the name service's list did not end: %w", err)
		}
		s, ok, end := parseServer(buf[:n])
		if end {
			return out, nil
		}
		if ok {
			out = append(out, s)
		}
	}
}

func (h linuxHW) Revision(node, port uint32) (string, error) {
	fd, _, err := qrtrSocket(3 * time.Second)
	if err != nil {
		return "", err
	}
	defer unix.Close(fd)
	const txn = 1
	if err := qrtrSend(fd, qmiMessage(qmiRequest, txn, qmiDMSGetRevision, nil), node, port); err != nil {
		return "", err
	}
	buf := make([]byte, 4096)
	for {
		n, err := unix.Read(fd, buf)
		if err != nil {
			return "", fmt.Errorf("no answer: %w", err)
		}
		if rev, mine, err := parseRevision(buf[:n], txn); mine {
			return rev, err
		}
	}
}

func (h linuxHW) Clocks() (mono, boot time.Duration) {
	var m, b unix.Timespec
	_ = unix.ClockGettime(unix.CLOCK_MONOTONIC, &m)
	_ = unix.ClockGettime(unix.CLOCK_BOOTTIME, &b)
	return time.Duration(m.Nano()), time.Duration(b.Nano())
}

func (h linuxHW) Suspend(state string) error {
	return hal.WriteAttr(h.path("/sys/power/state"), []byte(state))
}

func (h linuxHW) ReadDirect(dev string) error {
	fd, err := unix.Open(h.path(dev), unix.O_RDONLY|unix.O_DIRECT|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	buf, err := unix.Mmap(-1, 0, 4096, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_ANON|unix.MAP_PRIVATE)
	if err != nil {
		return err
	}
	defer unix.Munmap(buf)
	_, err = unix.Pread(fd, buf, 0)
	return err
}

// eviocgrab is EVIOCGRAB: the device's events for this reader alone.
const eviocgrab = 0x40044590

func grab(f *os.File) error {
	raw, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var errno unix.Errno
	if err := raw.Control(func(fd uintptr) { _, _, errno = unix.Syscall(unix.SYS_IOCTL, fd, eviocgrab, 1) }); err != nil {
		return err
	}
	if errno != 0 {
		return errno
	}
	return nil
}
