package netfw

import (
	"bytes"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/vpn"
)

// netnsChild marks the test's second run: as root of a user namespace of
// its own, in a network namespace of its own that stands for the phone's.
const netnsChild = "NETFW_NETNS_CHILD"

// The rules for apps in network namespaces of their own on a real kernel,
// in network namespaces inside a user namespace: two apps (10003, and
// 10004 limited to Wi-Fi) behind their veths, a Wi-Fi network (wlan0, its
// MTU 1280) and a mobile one (rmnet0) behind theirs. An app reaches both
// networks masqueraded as the phone's address there and gets the replies,
// counted by network; the one limited to Wi-Fi reaches Wi-Fi alone;
// neither the other app nor a network reaches an app; the kill switch
// holds the apps but those per-app routing keeps out of the tunnel; a TCP
// SYN either way offers no more than Wi-Fi's MTU carries. With the
// namespaces' chains lifted, the network gets in and the SYNs through as
// they were, so the test tells. A host that lets no one make a user
// namespace, or use nf_tables in one, skips.
func TestNetNSOnThisKernel(t *testing.T) {
	if os.Getenv(netnsChild) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestNetNSOnThisKernel$", "-test.v")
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
		f, err := vpn.Netns()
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
	}{
		{Veth(a), "eth0", ns["a"], p("198.18.0.0/31"), p("198.18.0.1/31")},
		{Veth(b), "eth0", ns["b"], p("198.18.0.2/31"), p("198.18.0.3/31")},
		{"wlan0", "eth0", ns["wifi"], p("192.0.2.1/24"), p("192.0.2.2/24")},
		{"rmnet0", "eth0", ns["mobile"], p("203.0.113.1/24"), p("203.0.113.2/24")},
	} {
		must(vpn.Veth(l.phone, l.peer, l.at))
		must(vpn.AddAddr(l.phone, l.mine, nil))
		must(vpn.AddAddr(l.peer, l.its, l.at))
		must(vpn.LinkUp(l.phone, nil))
		must(vpn.LinkUp(l.peer, l.at))
		must(vpn.LinkUp("lo", l.at))
	}
	must(addRoute(ns["a"], p("0.0.0.0/0"), ip("198.18.0.0")))
	must(addRoute(ns["b"], p("0.0.0.0/0"), ip("198.18.0.2")))
	// The Wi-Fi network would reach the apps' addresses if the phone let it.
	must(addRoute(ns["wifi"], p("198.18.0.0/16"), ip("192.0.2.1")))
	must(setMTU("wlan0", 1280))
	must(os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0o644))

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
		must(vpn.InNetns(ns["wifi"], func() (err error) {
			ln, err = net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.MustParseAddrPort("192.0.2.2:80")))
			return err
		}))
		defer ln.Close()
		var c net.Conn
		must(vpn.InNetns(ns["a"], func() (err error) {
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
}

// exchange sends 100 bytes over UDP from the namespace from to to, served
// in the namespace at, and the server's reply back: the address the server
// saw them come from (none when they did not get there) and whether the
// reply got back.
func exchange(t *testing.T, from, at *os.File, to netip.AddrPort) (netip.Addr, bool) {
	t.Helper()
	var srv net.PacketConn
	if err := vpn.InNetns(at, func() (err error) { srv, err = net.ListenPacket("udp4", to.String()); return err }); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	var c *net.UDPConn
	if err := vpn.InNetns(from, func() (err error) { c, err = net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(to)); return err }); err != nil {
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

// addRoute adds a route to dst by the gateway via in the namespace ns.
func addRoute(ns *os.File, dst netip.Prefix, via netip.Addr) error {
	c, err := netlink.Dial(unix.NETLINK_ROUTE, &netlink.Config{NetNS: int(ns.Fd())})
	if err != nil {
		return err
	}
	defer c.Close()
	ae := netlink.NewAttributeEncoder()
	ae.Bytes(unix.RTA_DST, dst.Addr().AsSlice())
	ae.Bytes(unix.RTA_GATEWAY, via.AsSlice())
	attrs, err := ae.Encode()
	if err != nil {
		return err
	}
	// struct rtmsg: family, destination and source lengths, tos, table,
	// protocol, scope, type, flags.
	rt := []byte{unix.AF_INET, byte(dst.Bits()), 0, 0, unix.RT_TABLE_MAIN, unix.RTPROT_BOOT, unix.RT_SCOPE_UNIVERSE, unix.RTN_UNICAST, 0, 0, 0, 0}
	_, err = c.Execute(netlink.Message{Header: netlink.Header{Type: unix.RTM_NEWROUTE,
		Flags: netlink.Request | netlink.Acknowledge | netlink.Create | netlink.Excl}, Data: append(rt, attrs...)})
	return err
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
