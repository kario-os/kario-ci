package decoderstart

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/kario-os/kario/wire"
)

// Root and the group's processes may ask, the group by the peer's own gid
// or a supplementary one; nobody by group when the group is unknown, gid
// 0 (root's group) included.
func TestAllowed(t *testing.T) {
	for _, c := range []struct {
		peer  wire.Peer
		gid   uint32
		known bool
		want  bool
	}{
		{wire.Peer{UID: 0, GID: 0}, 9812, true, true},
		{wire.Peer{UID: 0, GID: 0}, 0, false, true},
		{wire.Peer{UID: 9804, GID: 9804, Groups: []uint32{29, 9812}}, 9812, true, true},
		{wire.Peer{UID: 9807, GID: 9807, Groups: []uint32{44}}, 9812, true, false},
		{wire.Peer{UID: 9901, GID: 9901}, 9812, true, false},
		{wire.Peer{UID: 1000, GID: 0}, 0, false, false},
	} {
		if got := allowed(&c.peer, c.gid, c.known); got != c.want {
			t.Errorf("%+v, group %d (known %v): %v", c.peer, c.gid, c.known, got)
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

// A caller neither root nor in the group gets no decoder, but why, once
// its request is read.
func TestRefused(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may always ask")
	}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	conn := os.NewFile(uintptr(fds[0]), "connection")
	defer conn.Close()
	defer syscall.Close(fds[1])
	req, _ := json.Marshal(map[string]any{"program": "ffprobe", "args": []string{"-v", "error", "fd:"}, "cpu": 5})
	if err := syscall.Sendmsg(fds[1], req, syscall.UnixRights(0, 1, 2), nil, 0); err != nil {
		t.Fatal(err)
	}
	err = serve(conn, "phone-decoders-test-no-such-group")
	if err == nil || !strings.Contains(err.Error(), "neither root nor in the group") {
		t.Fatalf("an outsider: %v", err)
	}
	b := make([]byte, 4096)
	n, err := syscall.Read(fds[1], b)
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(b[:n], &r) != nil || !strings.Contains(r.Error, "refused") {
		t.Errorf("the relay read %q", b[:n])
	}
}
