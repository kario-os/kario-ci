package netfw

import (
	"bytes"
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

	"github.com/kario-os/kario/rtnl"
)

// netnsChild marks the test's second run: as root of a user namespace of
// its own, in a network namespace of its own that stands for the phone's.
const netnsChild = "NETFW_NETNS_CHILD"

// The rules for apps in network namespaces of their own on a real kernel,
// in network namespaces inside a user namespace: two apps (10003, and
// 10004 limited to Wi-Fi) behind their veths, a Wi-Fi network (wlan0, its
// MTU 1280) and a mobile one (rmnet0) behind theirs, the phone forwarding
// as Forwarding has it for the apps. An app reaches both networks over
// IPv4 and IPv6 masqueraded as the phone's address there and gets the
// replies, counted by network; the one limited to Wi-Fi reaches Wi-Fi
// alone; neither the other app nor a network reaches an app, nor the
// Wi-Fi network the mobile one through the phone (the guard); the kill
// switch holds the apps but those per-app routing keeps out of the
// tunnel; a TCP SYN either way offers no more than Wi-Fi's MTU carries.
// The phone keeps and takes the networks' router advertisements while it
// forwards, and takes none from an app. With the guard and the
// namespaces' chains lifted, the network gets in and the SYNs through as
// they were, so the test tells; with forwarding let go, the apps do not
// get out. A host that lets no one make a user namespace, or use
// nf_tables in one, skips.
func TestNetNSOnThisKernel(t *testing.T) {
	if os.Getenv(netnsChild) == "" {
		args := []string{"-test.run=^TestNetNSOnThisKernel$", "-test.v"}
		// Before this test's own deadline, so that a hang in the
		// namespaces still prints where it is.
		if d, ok := t.Deadline(); ok {
			args = append(args, "-test.timeout="+(time.Until(d)*9/10).String())
		}
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = append(os.Environ(), netnsChild+"=1")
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
		return
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	fw, err := Open()
	must(err)
	if err := fw.Probe(); err != nil {
		t.Skipf("nf_tables in a user namespace: %v", err)
	}
	ns := map[string]*os.File{}
	for _, n := range []string{"a", "b", "wifi", "mobile"} {
		f, err := rtnl.Netns()
		if err != nil {
			t.Skipf("a network namespace in the user namespace: %v", err)
		}
		t.Cleanup(func() { f.Close() })
		ns[n] = f
	}
	const a, b = 10003, 10004
	p, ip := netip.MustParsePrefix, netip.MustParseAddr
	for _, l := range []struct {
		phone, peer string
		at          *os.File
		mine, its   netip.Prefix
		// mine6, its6: the apps' are unique local addresses as appnet's.
		mine6, its6 netip.Prefix
	}{
		{Veth(a), "eth0", ns["a"], p("198.18.0.0/31"), p("198.18.0.1/31"), p("fd6b:6172:696f:1::1/64"), p("fd6b:6172:696f:1::2/64")},
		{Veth(b), "eth0", ns["b"], p("198.18.0.2/31"), p("198.18.0.3/31"), p("fd6b:6172:696f:2::1/64"), p("fd6b:6172:696f:2::2/64")},
		{"wlan0", "eth0", ns["wifi"], p("192.0.2.1/24"), p("192.0.2.2/24"), p("2001:db8:1::1/64"), p("2001:db8:1::2/64")},
		{"rmnet0", "eth0", ns["mobile"], p("203.0.113.1/24"), p("203.0.113.2/24"), p("2001:db8:2::1/64"), p("2001:db8:2::2/64")},
	} {
		must(rtnl.Veth(l.phone, l.peer, l.at))
		must(rtnl.AddAddr(l.phone, l.mine, nil))
		must(rtnl.AddAddr(l.peer, l.its, l.at))
		must(rtnl.ReplaceAddr(l.phone, l.mine6, unix.IFA_F_NODAD, nil))
		must(rtnl.ReplaceAddr(l.peer, l.its6, unix.IFA_F_NODAD, l.at))
		must(rtnl.LinkUp(l.phone, nil))
		must(rtnl.LinkUp(l.peer, l.at))
		must(rtnl.LinkUp("lo", l.at))
	}
	must(rtnl.ReplaceRoute(p("0.0.0.0/0"), ip("198.18.0.0"), "eth0", ns["a"]))
	must(rtnl.ReplaceRoute(p("0.0.0.0/0"), ip("198.18.0.2"), "eth0", ns["b"]))
	must(rtnl.ReplaceRoute(p("::/0"), ip("fd6b:6172:696f:1::1"), "eth0", ns["a"]))
	must(rtnl.ReplaceRoute(p("::/0"), ip("fd6b:6172:696f:2::1"), "eth0", ns["b"]))
	// The Wi-Fi network would reach the apps' addresses, and the mobile
	// network, if the phone let it; the mobile one answers through it.
	must(rtnl.ReplaceRoute(p("198.18.0.0/16"), ip("192.0.2.1"), "eth0", ns["wifi"]))
	must(rtnl.ReplaceRoute(p("203.0.113.0/24"), ip("192.0.2.1"), "eth0", ns["wifi"]))
	must(rtnl.ReplaceRoute(p("2001:db8:2::/64"), ip("2001:db8:1::1"), "eth0", ns["wifi"]))
	must(rtnl.ReplaceRoute(p("0.0.0.0/0"), ip("203.0.113.1"), "eth0", ns["mobile"]))
	must(rtnl.ReplaceRoute(p("::/0"), ip("2001:db8:2::1"), "eth0", ns["mobile"]))
	must(setMTU("wlan0", 1280))

	// Forwarding as the Shell has it (Forwarding, through a connection of
	// its own). A router advertisement the phone took before is kept, one
	// on a network is taken with forwarding on, none from an app.
	sendRA(t, ns["mobile"])
	if !defaultVia(t, "rmnet0") {
		t.Fatal("the mobile network's router advertisement not taken with forwarding off: the test cannot tell")
	}
	fwdFW, err := Open()
	must(err)
	fwd := NewForwarding(fwdFW, SysNet)
	_, err = fwd.Claim("apps", Claim{From: []string{Veth(a), Veth(b)}, All: true})
	must(err)
	for _, l := range []string{"wlan0", "rmnet0", Veth(a), Veth(b), "default"} {
		if v := fwd.IPv4(l); v != "1" {
			t.Errorf("IPv4 forwarding on %s: %q", l, v)
		}
	}
	ra := func(link string) string { return read(fwd.conf(6, link, "accept_ra")) }
	if fwd.IPv6() != "1" || ra("rmnet0") != "2" || ra("wlan0") != "2" || ra(Veth(a)) != "1" {
		t.Errorf("IPv6 forwarding %q, accept_ra on rmnet0 %q, wlan0 %q, %s %q; want 1, 2, 2 and 1 left", fwd.IPv6(), ra("rmnet0"), ra("wlan0"), Veth(a), ra(Veth(a)))
	}
	if !defaultVia(t, "rmnet0") {
		t.Error("the default route from the mobile network's advertisement went with forwarding on")
	}
	sendRA(t, ns["wifi"])
	if !defaultVia(t, "wlan0") {
		t.Error("the Wi-Fi network's router advertisement not taken with forwarding on")
	}
	sendRA(t, ns["a"])
	if defaultVia(t, Veth(a)) {
		t.Error("the phone took a default route from app a's advertisement")
	}

	must(fw.Apply([]Policy{{UID: a, NetNS: true}, {UID: b, NetNS: true, WifiOnly: true}}))
	must(fw.ApplyNetNS([]uint32{a, b}))
	harvest := func() map[uint32]Usage {
		t.Helper()
		got, err := fw.Harvest()
		must(err)
		return got
	}
	wifi, mobile := netip.MustParseAddrPort("192.0.2.2:9"), netip.MustParseAddrPort("203.0.113.2:9")
	appA, appB := netip.MustParseAddrPort("198.18.0.1:9"), netip.MustParseAddrPort("198.18.0.3:9")
	if seen, back := exchange(t, ns["a"], ns["wifi"], wifi); seen != ip("192.0.2.1") || !back {
		t.Errorf("app a over Wi-Fi: seen as %v, the reply back %v", seen, back)
	}
	if seen, back := exchange(t, ns["a"], ns["mobile"], mobile); seen != ip("203.0.113.1") || !back {
		t.Errorf("app a over mobile data: seen as %v, the reply back %v", seen, back)
	}
	// 100 bytes over UDP are 128 at the IP layer.
	if u := harvest()[a]; u != (Usage{WifiRx: 128, WifiTx: 128, MobileRx: 128, MobileTx: 128}) {
		t.Errorf("app a counted %+v, want 128 bytes each way on each network", u)
	}
	if seen, _ := exchange(t, ns["b"], ns["mobile"], mobile); seen.IsValid() {
		t.Errorf("app b, Wi-Fi only, got to the mobile network (seen as %v)", seen)
	}
	if seen, back := exchange(t, ns["b"], ns["wifi"], wifi); seen != ip("192.0.2.1") || !back {
		t.Errorf("app b over Wi-Fi: seen as %v, the reply back %v", seen, back)
	}
	if u := harvest()[b]; u != (Usage{WifiRx: 128, WifiTx: 128}) {
		t.Errorf("app b counted %+v, want 128 bytes each way on Wi-Fi alone", u)
	}
	if seen, _ := exchange(t, ns["a"], ns["b"], appB); seen.IsValid() {
		t.Errorf("app a reached app b (seen as %v)", seen)
	}
	if seen, _ := exchange(t, ns["wifi"], ns["a"], appA); seen.IsValid() {
		t.Errorf("the Wi-Fi network reached app a (seen as %v)", seen)
	}
	if u := harvest()[a]; u.Total() != 0 {
		t.Errorf("app a counted %+v for what was dropped", u)
	}
	// IPv6, masqueraded (NAT66) as IPv4: 100 bytes over UDP are 148.
	wifi6, mobile6 := netip.MustParseAddrPort("[2001:db8:1::2]:9"), netip.MustParseAddrPort("[2001:db8:2::2]:9")
	if seen, back := exchange(t, ns["a"], ns["wifi"], wifi6); seen != ip("2001:db8:1::1") || !back {
		t.Errorf("app a over Wi-Fi, IPv6: seen as %v, the reply back %v", seen, back)
	}
	if seen, back := exchange(t, ns["a"], ns["mobile"], mobile6); seen != ip("2001:db8:2::1") || !back {
		t.Errorf("app a over mobile data, IPv6: seen as %v, the reply back %v", seen, back)
	}
	if u := harvest()[a]; u != (Usage{WifiRx: 148, WifiTx: 148, MobileRx: 148, MobileTx: 148}) {
		t.Errorf("app a counted %+v over IPv6, want 148 bytes each way on each network", u)
	}
	if seen, _ := exchange(t, ns["b"], ns["mobile"], mobile6); seen.IsValid() {
		t.Errorf("app b, Wi-Fi only, got to the mobile network over IPv6 (seen as %v)", seen)
	}

	vpnApps := func(only bool) *Apps {
		return &Apps{Mark: 51820, Only: only, UIDs: []uint32{a}, Tunnel: "kario-vpn", NetNS: []uint32{a, b}}
	}
	must(fw.ApplyLock(&Lock{Tunnel: "kario-vpn", Mark: 51820, Links: []string{"usb0"}, NetNS: []uint32{a, b}}))
	if seen, _ := exchange(t, ns["a"], ns["wifi"], wifi); seen.IsValid() {
		t.Errorf("the kill switch let app a out by Wi-Fi (seen as %v)", seen)
	}
	must(fw.ApplyApps(vpnApps(false)))
	if seen, back := exchange(t, ns["a"], ns["wifi"], wifi); seen != ip("192.0.2.1") || !back {
		t.Errorf("app a, kept out of the tunnel, under the kill switch: seen as %v, the reply back %v", seen, back)
	}
	if seen, _ := exchange(t, ns["b"], ns["wifi"], wifi); seen.IsValid() {
		t.Errorf("the kill switch let app b out by Wi-Fi (seen as %v)", seen)
	}
	must(fw.ApplyApps(vpnApps(true)))
	if seen, _ := exchange(t, ns["a"], ns["wifi"], wifi); seen.IsValid() {
		t.Errorf("app a, the one app through the tunnel, left by Wi-Fi under the kill switch (seen as %v)", seen)
	}
	if seen, back := exchange(t, ns["b"], ns["wifi"], wifi); seen != ip("192.0.2.1") || !back {
		t.Errorf("app b, not chosen for the tunnel, under the kill switch: seen as %v, the reply back %v", seen, back)
	}
	must(fw.ApplyLock(nil))
	must(fw.ApplyApps(nil))
	for _, n := range []string{LockChain, LockFwdChain, AppsChain, AppsPreChain, AppsNATChain} {
		if ch, err := fw.chain(n); ch != nil || err != nil {
			t.Errorf("chain %s after lifting: %v %v", n, ch, err)
		}
	}
	if seen, back := exchange(t, ns["a"], ns["wifi"], wifi); seen != ip("192.0.2.1") || !back {
		t.Errorf("app a after the kill switch: seen as %v, the reply back %v", seen, back)
	}

	mss := func() (app, server int) {
		t.Helper()
		var ln *net.TCPListener
		must(rtnl.InNetns(ns["wifi"], func() (err error) {
			ln, err = net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.MustParseAddrPort("192.0.2.2:80")))
			return err
		}))
		defer ln.Close()
		var c net.Conn
		must(rtnl.InNetns(ns["a"], func() (err error) {
			c, err = net.DialTimeout("tcp4", "192.0.2.2:80", 2*time.Second)
			return err
		}))
		defer c.Close()
		must(ln.SetDeadline(time.Now().Add(2 * time.Second)))
		s, err := ln.Accept()
		must(err)
		defer s.Close()
		return maxSeg(t, c), maxSeg(t, s)
	}
	// Wi-Fi's 1280 bytes less 40 of headers; the veth and the server have 1500.
	if app, server := mss(); app > 1240 || server > 1240 {
		t.Errorf("TCP over Wi-Fi's 1280 bytes: the app sends segments of %d, the server of %d; want at most 1240", app, server)
	}

	// Forwarding on every link, the guard keeps the Wi-Fi network, which
	// routes the mobile one through the phone, from getting there; without
	// it, it gets there, so the test tells.
	for _, to := range []netip.AddrPort{mobile, mobile6} {
		if seen, _ := exchange(t, ns["wifi"], ns["mobile"], to); seen.IsValid() {
			t.Errorf("the Wi-Fi network got through the phone to %v (seen as %v)", to, seen)
		}
	}
	must(fw.ApplyForward(nil))
	if seen, _ := exchange(t, ns["wifi"], ns["mobile"], mobile); seen != ip("192.0.2.2") {
		t.Errorf("without the guard the Wi-Fi network is seen as %v: the test cannot tell the guard", seen)
	}

	must(fw.ApplyNetNS(nil))
	for _, n := range []string{NetNSChain, NetNSNATChain} {
		if ch, err := fw.chain(n); ch != nil || err != nil {
			t.Errorf("chain %s after lifting: %v %v", n, ch, err)
		}
	}
	if app, server := mss(); app <= 1240 || server <= 1240 {
		t.Errorf("without the namespaces' chains, segments of %d and %d: the test cannot tell the clamp", app, server)
	}
	if seen, _ := exchange(t, ns["wifi"], ns["a"], appA); !seen.IsValid() {
		t.Error("without the namespaces' chains the Wi-Fi network does not reach app a either: the test cannot tell the drop")
	}
	if seen, _ := exchange(t, ns["a"], ns["wifi"], wifi); seen != appA.Addr() {
		t.Errorf("without the namespaces' chains app a is seen as %v, want its own address", seen)
	}

	must(fwd.Release("apps"))
	if fwd.IPv6() != "0" || fwd.IPv4("wlan0") != "0" || fwd.IPv4("default") != "0" || ra("rmnet0") != "1" {
		t.Errorf("let go: IPv6 forwarding %q, IPv4 on wlan0 %q and default %q, accept_ra on rmnet0 %q; want all off and 1 back",
			fwd.IPv6(), fwd.IPv4("wlan0"), fwd.IPv4("default"), ra("rmnet0"))
	}
	if seen, _ := exchange(t, ns["a"], ns["wifi"], wifi); seen.IsValid() {
		t.Errorf("forwarding let go, app a still got out (seen as %v)", seen)
	}
}

// sendRA sends a router advertisement from fe80::2 on eth0 in the
// namespace at: a default router for half an hour.
func sendRA(t *testing.T, at *os.File) {
	t.Helper()
	ll := netip.MustParseAddr("fe80::2")
	if err := rtnl.ReplaceAddr("eth0", netip.PrefixFrom(ll, 64), unix.IFA_F_NODAD, at); err != nil {
		t.Fatal(err)
	}
	err := rtnl.InNetns(at, func() error {
		ifi, err := net.InterfaceByName("eth0")
		if err != nil {
			return err
		}
		fd, err := unix.Socket(unix.AF_INET6, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.IPPROTO_ICMPV6)
		if err != nil {
			return err
		}
		defer unix.Close(fd)
		// Neighbour discovery's hop limit; the kernel sums ICMPv6.
		if err := unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_MULTICAST_HOPS, 255); err != nil {
			return err
		}
		if err := unix.Bind(fd, &unix.SockaddrInet6{Addr: ll.As16(), ZoneId: uint32(ifi.Index)}); err != nil {
			return err
		}
		// Type, code, checksum, hop limit, flags, router lifetime (1800 s),
		// reachable time, retransmission timer.
		ra := []byte{134, 0, 0, 0, 64, 0, 0x07, 0x08, 0, 0, 0, 0, 0, 0, 0, 0}
		return unix.Sendto(fd, ra, 0, &unix.SockaddrInet6{Addr: netip.MustParseAddr("ff02::1").As16(), ZoneId: uint32(ifi.Index)})
	})
	if err != nil {
		t.Fatalf("a router advertisement: %v", err)
	}
}

// defaultVia: within two seconds the phone has an IPv6 default route
// through dev.
func defaultVia(t *testing.T, dev string) bool {
	t.Helper()
	for range 20 {
		rs, err := rtnl.Routes(nil)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(rs, func(r rtnl.Route) bool { return r.Dst.Bits() == 0 && r.Dst.Addr().Is6() && r.Dev == dev }) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// exchange sends 100 bytes over UDP from the namespace from to to, served
// in the namespace at, and the server's reply back: the address the server
// saw them come from (none when they did not get there) and whether the
// reply got back.
func exchange(t *testing.T, from, at *os.File, to netip.AddrPort) (netip.Addr, bool) {
	t.Helper()
	var srv net.PacketConn
	if err := rtnl.InNetns(at, func() (err error) { srv, err = net.ListenPacket("udp", to.String()); return err }); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	var c *net.UDPConn
	if err := rtnl.InNetns(from, func() (err error) { c, err = net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(to)); return err }); err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write(make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 200)
	_ = srv.SetReadDeadline(time.Now().Add(time.Second))
	n, peer, err := srv.ReadFrom(buf)
	if err != nil {
		return netip.Addr{}, false
	}
	if _, err := srv.WriteTo(buf[:n], peer); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	_, err = c.Read(buf)
	return peer.(*net.UDPAddr).AddrPort().Addr().Unmap(), err == nil
}

// maxSeg is the size of the segments a connection sends (TCP_MAXSEG).
func maxSeg(t *testing.T, c net.Conn) int {
	t.Helper()
	raw, err := c.(*net.TCPConn).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var mss int
	var serr error
	if err := raw.Control(func(fd uintptr) { mss, serr = unix.GetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_MAXSEG) }); err != nil || serr != nil {
		t.Fatal(err, serr)
	}
	return mss
}

// setMTU sets the MTU of the interface name in this namespace.
func setMTU(name string, mtu uint32) error {
	c, err := netlink.Dial(unix.NETLINK_ROUTE, nil)
	if err != nil {
		return err
	}
	defer c.Close()
	ae := netlink.NewAttributeEncoder()
	ae.String(unix.IFLA_IFNAME, name)
	ae.Uint32(unix.IFLA_MTU, mtu)
	attrs, err := ae.Encode()
	if err != nil {
		return err
	}
	_, err = c.Execute(netlink.Message{Header: netlink.Header{Type: unix.RTM_NEWLINK, Flags: netlink.Request | netlink.Acknowledge},
		Data: append(make([]byte, unix.SizeofIfInfomsg), attrs...)})
	return err
}
