package wire

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
)

// Peer is who opened a Unix socket connection, as the kernel recorded it
// at the connect (SO_PEERCRED, SO_PEERGROUPS): the process's effective
// user and group then, and its supplementary groups. Nothing the process
// sends or does afterwards changes them.
type Peer struct {
	PID    int32
	UID    uint32
	GID    uint32
	Groups []uint32
}

// In reports whether gid is the peer's group or one of its supplementary
// groups.
func (p *Peer) In(gid uint32) bool {
	if p.GID == gid {
		return true
	}
	for _, g := range p.Groups {
		if g == gid {
			return true
		}
	}
	return false
}

func (p *Peer) String() string {
	if p == nil {
		return "a peer whose credentials could not be read"
	}
	return fmt.Sprintf("uid %d gid %d pid %d", p.UID, p.GID, p.PID)
}

// PeerOf reads who opened nc, a Unix socket's connection.
func PeerOf(nc net.Conn) (*Peer, error) {
	uc, ok := nc.(*net.UnixConn)
	if !ok {
		return nil, errors.New("wire: not a Unix socket's connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return nil, err
	}
	return peerOfRaw(raw)
}

// PeerOfFile reads who opened f, a Unix socket's connection handed over as
// a file (a socket unit's with Accept=yes, fd 3), leaving it as it was
// (blocking, for a child to have).
func PeerOfFile(f *os.File) (*Peer, error) {
	raw, err := f.SyscallConn()
	if err != nil {
		return nil, err
	}
	return peerOfRaw(raw)
}

func peerOfRaw(raw syscall.RawConn) (*Peer, error) {
	var p *Peer
	var perr error
	if err := raw.Control(func(fd uintptr) { p, perr = peerOf(int(fd)) }); err != nil {
		return nil, err
	}
	return p, perr
}
