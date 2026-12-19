package wire

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

func peerOf(fd int) (*Peer, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return nil, err
	}
	groups, err := peerGroups(fd, 16)
	if err != nil {
		return nil, err
	}
	return &Peer{PID: cred.Pid, UID: cred.Uid, GID: cred.Gid, Groups: groups}, nil
}

// peerGroups reads SO_PEERGROUPS (Linux 4.13 on) into a buffer of size
// groups first: one too short for the peer's gets ERANGE and the length it
// needs.
func peerGroups(fd, size int) ([]uint32, error) {
	groups := make([]uint32, size)
	for {
		n := uint32(4 * len(groups))
		_, _, errno := unix.Syscall6(unix.SYS_GETSOCKOPT, uintptr(fd), unix.SOL_SOCKET, unix.SO_PEERGROUPS,
			uintptr(unsafe.Pointer(&groups[0])), uintptr(unsafe.Pointer(&n)), 0)
		switch {
		case errno == 0:
			return groups[:n/4], nil
		case errno == unix.ERANGE && int(n/4) > len(groups):
			groups = make([]uint32, n/4)
		default:
			return nil, errno
		}
	}
}
