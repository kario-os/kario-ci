package rtnl

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"
)

// ownNetworkChild marks a test's second run: as root of a user namespace
// of its own, in a network namespace of its own.
const ownNetworkChild = "RTNL_OWN_NETWORK"

// ownNetwork runs t again as root of a user namespace of its own, in a
// network namespace of its own: true in that run, false in the one that
// starts it, which then passes, fails or skips as the other did. A host
// that lets no one make a user namespace, or gives its root no
// CAP_NET_ADMIN there (Ubuntu's AppArmor, as on GitHub's runners), skips.
func ownNetwork(t *testing.T) bool {
	t.Helper()
	if os.Getenv(ownNetworkChild) != "" {
		if err := DeleteLink("krtnl-none", nil); err != nil {
			t.Skipf("no CAP_NET_ADMIN in the user namespace: %v", err)
		}
		return true
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), ownNetworkChild+"=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err != nil && !errors.As(err, &exit):
		t.Skipf("no user namespace for the test: %v", err)
	case err != nil:
		t.Fatalf("in the namespaces: %v\n%s", err, out)
	case bytes.Contains(out, []byte("--- SKIP")):
		t.Skipf("in the namespaces:\n%s", out)
	}
	t.Logf("in the namespaces:\n%s", out)
	return false
}

// What the VPN's test peer and the apps' namespaces are made of: a
// namespace, a veth pair across it (running once up, not before),
// addresses and routes of both families (given again: kept), the IPv6
// addresses' solicited-node groups joined, TCP across over each (an IPv6
// address without duplicate address detection is there at once), the
// addresses and routes as the kernel lists them, policy rules made and
// deleted, and the pair deleted (again: no error).
func TestPlumbing(t *testing.T) {
	if !ownNetwork(t) {
		return
	}
	const host, peer, port = "krtnl0", "krtnl1", 7007
	p := netip.MustParsePrefix
	host4, peer4, host6, peer6 := p("192.168.251.1/24"), p("192.168.251.2/24"), p("fd00:5::1/64"), p("fd00:5::2/64")
	ns, err := Netns()
	if err != nil {
		t.Fatal(err)
	}
	defer ns.Close()
	if err := Veth(host, peer, ns); err != nil {
		t.Fatal(err)
	}
	defer DeleteLink(host, nil)
	if LinkExists(peer, nil) || !LinkExists(peer, ns) {
		t.Fatal("the veth's peer end is not in the namespace")
	}
	if up, err := LinkRunning(host, nil); up || err != nil {
		t.Errorf("down, %s running: %v %v", host, up, err)
	}
	if _, err := LinkRunning("krtnl-none", nil); err == nil {
		t.Error("a link that is not there running")
	}
	if _, err := Groups6("krtnl-none", nil); err == nil {
		t.Error("the groups of a link that is not there")
	}
	for _, s := range []func() error{
		func() error { return AddAddr(host, host4, nil) },
		func() error { return LinkUp(host, nil) },
		func() error { return LinkUp("lo", ns) },
		func() error { return AddAddr(peer, peer4, ns) },
		func() error { return LinkUp(peer, ns) },
		func() error { return ReplaceAddr(host, host6, unix.IFA_F_NODAD, nil) },
		func() error { return ReplaceAddr(peer, peer6, unix.IFA_F_NODAD, ns) },
		func() error { return ReplaceAddr(peer, peer6, unix.IFA_F_NODAD, ns) },
		func() error { return ReplaceAddr(peer, peer4, 0, ns) },
		func() error { return ReplaceRoute(p("0.0.0.0/0"), host4.Addr(), peer, ns) },
		func() error { return ReplaceRoute(p("::/0"), host6.Addr(), peer, ns) },
		func() error { return ReplaceRoute(p("::/0"), host6.Addr(), peer, ns) },
	} {
		if err := s(); err != nil {
			t.Fatal(err)
		}
	}
	// The kernel takes the pair up, and joins each IPv6 address's
	// solicited-node group, a moment after the calls.
	hostGroup, peerGroup := netip.MustParseAddr("ff02::1:ff00:1"), netip.MustParseAddr("ff02::1:ff00:2")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		hr, herr := LinkRunning(host, nil)
		pr, perr := LinkRunning(peer, ns)
		hg, hgerr := Groups6(host, nil)
		pg, pgerr := Groups6(peer, ns)
		if hr && pr && slices.Contains(hg, hostGroup) && slices.Contains(pg, peerGroup) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("both ends up: running %v %v, IPv6 groups %v %v %v", hr, pr, hg, pg, errors.Join(herr, perr, hgerr, pgerr))
		}
	}
	if err := AddAddr(peer, peer4, ns); !errors.Is(err, unix.EEXIST) {
		t.Errorf("an address added twice: %v, want EEXIST", err)
	}
	addrs, err := Addrs(peer, ns)
	if err != nil || !slices.Contains(addrs, peer4) || !slices.Contains(addrs, peer6) {
		t.Errorf("the peer's addresses: %v %v", addrs, err)
	}
	routes, err := Routes(ns)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []Route{{Dst: p("0.0.0.0/0"), Gateway: host4.Addr(), Dev: peer}, {Dst: p("::/0"), Gateway: host6.Addr(), Dev: peer},
		{Dst: peer4.Masked(), Dev: peer}, {Dst: peer6.Masked(), Dev: peer}} {
		if n := len(slices.DeleteFunc(slices.Clone(routes), func(r Route) bool { return r != want })); n != 1 {
			t.Errorf("route %+v listed %d times in %+v", want, n, routes)
		}
	}
	if dev, err := RouteDev(peer4.Addr(), 0); err != nil || dev != host {
		t.Fatalf("route to the peer: %q %v", dev, err)
	}
	for _, a := range []netip.Addr{peer4.Addr(), peer6.Addr()} {
		var ln net.Listener
		if err := InNetns(ns, func() (err error) {
			ln, err = net.Listen("tcp", netip.AddrPortFrom(a, port).String())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		go func() {
			if c, err := ln.Accept(); err == nil {
				c.Write([]byte("hi"))
				c.Close()
			}
		}()
		conn, err := net.DialTimeout("tcp", ln.Addr().String(), 5*time.Second)
		if err != nil {
			ln.Close()
			t.Fatalf("across the veth pair to %v: %v", a, err)
		}
		buf := make([]byte, 2)
		if _, err := conn.Read(buf); err != nil || string(buf) != "hi" {
			t.Errorf("read from %v: %q %v", a, buf, err)
		}
		conn.Close()
		ln.Close()
	}

	const table, prioA, prioB = 51820, 30000, 30001
	add := func(prio uint32) {
		hdr := []byte{unix.AF_INET, 0, 0, 0, unix.RT_TABLE_COMPAT, 0, 0, unix.FR_ACT_TO_TBL, 0, 0, 0, 0}
		if _, err := rtExec(nil, unix.RTM_NEWRULE, netlink.Acknowledge|netlink.Create|netlink.Excl, append(hdr, encode(func(ae *netlink.AttributeEncoder) {
			ae.Uint32(unix.FRA_PRIORITY, prio)
			ae.Uint32(unix.FRA_TABLE, table)
		})...)); err != nil {
			t.Fatal(err)
		}
	}
	add(prioA)
	add(prioB)
	if n, err := DeleteRules(prioA, prioB); err != nil || n != 2 {
		t.Fatalf("deleted %d rules: %v", n, err)
	}
	rules, _ := Rules()
	for _, r := range rules {
		if r.Priority == prioA || r.Priority == prioB {
			t.Errorf("rule %+v is still there", r)
		}
	}
	if err := DeleteLink(host, nil); err != nil || LinkExists(host, nil) || LinkExists(peer, ns) {
		t.Fatalf("delete: %v", err)
	}
	if err := DeleteLink(host, nil); err != nil {
		t.Errorf("deleting a link that is gone: %v", err)
	}
}

// How long a route has left, from its cache information (struct
// rta_cacheinfo: clntref, lastuse, expires, ...) in USER_HZ ticks: a
// router advertisement's default route with 1800 s, a route without an
// end, and what is too short to say.
func TestRouteExpires(t *testing.T) {
	info := func(expires int32) []byte {
		b := make([]byte, 32)
		binary.NativeEndian.PutUint32(b[8:], uint32(expires))
		return b
	}
	for _, c := range []struct {
		b    []byte
		want time.Duration
	}{
		{info(180000), 1800 * time.Second},
		{info(150), 1500 * time.Millisecond},
		{info(0), 0},
		{info(-1), 0},
		{make([]byte, 8), 0},
	} {
		if got := cacheExpires(c.b); got != c.want {
			t.Errorf("% x: %v, want %v", c.b, got, c.want)
		}
	}
}
