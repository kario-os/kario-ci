package shell

import (
	"context"
	"errors"
	"net"
	"slices"
	"syscall"
	"testing"
)

// tcp-listen reads the listening sockets as ss does (sock_diag): each
// one's address on the port asked about, with the link a socket is bound
// to, and nothing once they close.
func TestTCPListeners(t *testing.T) {
	port := func(ln net.Listener) int { return ln.Addr().(*net.TCPAddr).Port }
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got, err := tcpListeners(port(ln))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"127.0.0.1"}) {
		t.Errorf("one listener on 127.0.0.1: %q", got)
	}
	wide, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer wide.Close()
	if got, err := tcpListeners(port(wide)); err != nil || len(got) != 1 || got[0] != "::" && got[0] != "0.0.0.0" {
		t.Errorf("one listener on every address: %q, %v", got, err)
	}
	lc := net.ListenConfig{Control: func(_, _ string, rc syscall.RawConn) error {
		var serr error
		if err := rc.Control(func(fd uintptr) {
			serr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, "lo")
		}); err != nil {
			return err
		}
		return serr
	}}
	bound, err := lc.Listen(context.Background(), "tcp4", "127.0.0.1:0")
	switch {
	case errors.Is(err, syscall.EPERM):
		t.Logf("no socket bound to a link without CAP_NET_RAW on this kernel: %v", err)
	case err != nil:
		t.Fatal(err)
	default:
		defer bound.Close()
		if got, err := tcpListeners(port(bound)); err != nil || !slices.Equal(got, []string{"127.0.0.1%lo"}) {
			t.Errorf("one listener bound to lo: %q, %v", got, err)
		}
	}
	p := port(ln)
	ln.Close()
	if got, err := tcpListeners(p); err != nil || len(got) != 0 {
		t.Errorf("closed: %q, %v", got, err)
	}
}
