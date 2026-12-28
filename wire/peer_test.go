//go:build linux

package wire

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// PeerOf names the process at the other end of a connection by what the
// kernel recorded at its connect: here this test's own pid, effective user
// and group and supplementary groups, all of them also when the first
// buffer for the groups is too short.
func TestPeerOf(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cl, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	nc, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	p, err := PeerOf(nc)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	var groups []uint32
	for _, g := range ids {
		groups = append(groups, uint32(g))
	}
	slices.Sort(groups)
	got := slices.Sorted(slices.Values(p.Groups))
	if p.PID != int32(os.Getpid()) || p.UID != uint32(os.Geteuid()) || p.GID != uint32(os.Getegid()) || !slices.Equal(got, groups) {
		t.Fatalf("peer %+v, want pid %d uid %d gid %d groups %v", p, os.Getpid(), os.Geteuid(), os.Getegid(), groups)
	}
	for _, g := range append(groups, p.GID) {
		if !p.In(g) {
			t.Errorf("not in %d: %+v", g, p)
		}
	}
	raw, err := nc.(*net.UnixConn).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var short []uint32
	var serr error
	if err := raw.Control(func(fd uintptr) { short, serr = peerGroups(int(fd), 1) }); err != nil || serr != nil {
		t.Fatal(err, serr)
	}
	if short = slices.Sorted(slices.Values(short)); !slices.Equal(short, groups) {
		t.Fatalf("groups read into a buffer of one: %v, want %v", short, groups)
	}
	t.Logf("%d supplementary groups (a buffer of one grown: %v)", len(groups), len(groups) > 1)
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if p, err := PeerOf(a); err == nil {
		t.Fatalf("a pipe's peer: %+v", p)
	}
}

// PeerOfFile reads the same from a connection handed over as a file (a
// socket unit's with Accept=yes, fd 3), and leaves it blocking, as the
// child it is handed on to got it.
func TestPeerOfFile(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	conn, other := os.NewFile(uintptr(fds[0]), "connection"), os.NewFile(uintptr(fds[1]), "other")
	defer conn.Close()
	defer other.Close()
	p, err := PeerOfFile(conn)
	if err != nil {
		t.Fatal(err)
	}
	if p.PID != int32(os.Getpid()) || p.UID != uint32(os.Geteuid()) || p.GID != uint32(os.Getegid()) {
		t.Fatalf("peer %+v, want pid %d uid %d gid %d", p, os.Getpid(), os.Geteuid(), os.Getegid())
	}
	flags, err := unix.FcntlInt(uintptr(fds[0]), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_NONBLOCK != 0 {
		t.Errorf("flags %#x, %v: not blocking", flags, err)
	}
	f, err := os.CreateTemp(t.TempDir(), "f")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if p, err := PeerOfFile(f); err == nil {
		t.Fatalf("a file's peer: %+v", p)
	}
}

func TestPeerIn(t *testing.T) {
	p := &Peer{UID: 9806, GID: 9806, Groups: []uint32{29, 9802}}
	for gid, want := range map[uint32]bool{9806: true, 29: true, 9802: true, 0: false, 9800: false} {
		if p.In(gid) != want {
			t.Errorf("In(%d) = %v", gid, !want)
		}
	}
	var none *Peer
	if s := none.String(); !strings.Contains(s, "could not be read") {
		t.Errorf("a nil peer: %q", s)
	}
}

// ServeGated reads who opened a connection once, as it accepts it: every
// request on one connection reaches the gate with that one peer, another
// connection with its own. What the gate refuses, GoRuntime too, is
// answered by its refusal and never reaches the handler.
func TestServeGated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gated.sock")
	var mu sync.Mutex
	seen := map[*Peer]int{}
	var handled []string
	gate := func(peer *Peer, method string, _ json.RawMessage) error {
		mu.Lock()
		seen[peer]++
		mu.Unlock()
		if peer == nil || peer.PID != int32(os.Getpid()) || peer.UID != uint32(os.Geteuid()) {
			return fmt.Errorf("%s: not this process: %v", method, peer)
		}
		if method == "secret" || method == GoRuntime {
			return errors.New(method + ": refused")
		}
		return nil
	}
	go func() {
		_ = ServeGated(path, gate, func(method string, _ json.RawMessage) (any, error) {
			mu.Lock()
			handled = append(handled, method)
			mu.Unlock()
			return map[string]string{"method": method}, nil
		})
	}()
	a := dialWait(t, path)
	defer a.Close()
	var got map[string]string
	if err := a.CallTimeout("open", nil, &got, 5*time.Second); err != nil || got["method"] != "open" {
		t.Fatalf("open: %v, %v", got, err)
	}
	if err := a.CallTimeout("secret", nil, nil, 5*time.Second); err == nil || err.Error() != "secret: refused" {
		t.Fatalf("secret: %v", err)
	}
	var st GoStats
	if err := a.CallTimeout(GoRuntime, nil, &st, 5*time.Second); err == nil || err.Error() != "go.runtime: refused" {
		t.Fatalf("go.runtime: %+v, %v", st, err)
	}
	b := dialWait(t, path)
	defer b.Close()
	if err := b.CallTimeout("open", nil, &got, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(handled, " ") != "open open" {
		t.Errorf("the handler saw %v", handled)
	}
	var counts []int
	for p, n := range seen {
		if p == nil {
			t.Fatal("a connection without its peer")
		}
		counts = append(counts, n)
	}
	if slices.Sort(counts); !slices.Equal(counts, []int{1, 3}) {
		t.Errorf("requests by peer: %v, want one peer for each connection (3 requests and 1)", counts)
	}
}
