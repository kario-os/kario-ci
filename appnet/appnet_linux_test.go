package appnet

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/netfw"
	"github.com/kario-os/kario/rtnl"
	"github.com/kario-os/kario/svc"
)

// The plan for every uid it has room for: each app's IPv4 /31 and IPv6
// /64 its own and in the pool, the phone's end the first of the two; the
// same addresses as before, as the uids below say. Outside the range, no
// addresses. The glob systemd-networkd keeps off takes the phone's ends
// alone.
func TestAddrs(t *testing.T) {
	for uid, want := range map[uint32][4]string{
		FirstUID: {"100.115.92.0/31", "100.115.92.1/31", "fd6b:6172:696f::1/64", "fd6b:6172:696f::2/64"},
		10003:    {"100.115.92.6/31", "100.115.92.7/31", "fd6b:6172:696f:3::1/64", "fd6b:6172:696f:3::2/64"},
		10128:    {"100.115.93.0/31", "100.115.93.1/31", "fd6b:6172:696f:80::1/64", "fd6b:6172:696f:80::2/64"},
		19999:    {"100.115.170.30/31", "100.115.170.31/31", "fd6b:6172:696f:270f::1/64", "fd6b:6172:696f:270f::2/64"},
		LastUID:  {"100.117.91.254/31", "100.117.91.255/31", "fd6b:6172:696f:ffff::1/64", "fd6b:6172:696f:ffff::2/64"},
	} {
		a, err := AddrsOf(uid)
		if got := [4]string{a.Phone4.String(), a.App4.String(), a.Phone6.String(), a.App6.String()}; err != nil || got != want {
			t.Errorf("uid %d: %v %v, want %v", uid, got, err, want)
		}
	}
	pool4, pool6 := netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd6b:6172:696f::/48")
	nets := map[netip.Prefix]uint32{}
	for uid := uint32(FirstUID); uid <= LastUID; uid++ {
		a, err := AddrsOf(uid)
		if err != nil {
			t.Fatalf("uid %d: %v", uid, err)
		}
		if a.Phone4.Bits() != 31 || a.App4.Masked() != a.Phone4.Masked() || a.Phone4.Masked().Addr() != a.Phone4.Addr() ||
			a.App4.Addr() == a.Phone4.Addr() || !pool4.Contains(a.App4.Addr()) || !pool4.Contains(a.Phone4.Addr()) {
			t.Fatalf("uid %d: IPv4 %v and %v", uid, a.Phone4, a.App4)
		}
		if a.Phone6.Bits() != 64 || a.App6.Masked() != a.Phone6.Masked() || a.App6.Addr() == a.Phone6.Addr() || !pool6.Contains(a.Phone6.Addr()) {
			t.Fatalf("uid %d: IPv6 %v and %v", uid, a.Phone6, a.App6)
		}
		for _, p := range []netip.Prefix{a.Phone4.Masked(), a.Phone6.Masked()} {
			if other, ok := nets[p]; ok {
				t.Fatalf("uids %d and %d both have %v", other, uid, p)
			}
			nets[p] = uid
		}
	}
	for _, uid := range []uint32{0, FirstUID - 1, LastUID + 1} {
		if a, err := AddrsOf(uid); err == nil {
			t.Errorf("uid %d: %+v", uid, a)
		}
	}
	for _, uid := range []uint32{FirstUID, 10003, LastUID} {
		if ok, _ := path.Match(VethGlob, netfw.Veth(uid)); !ok {
			t.Errorf("%s does not match %s", VethGlob, netfw.Veth(uid))
		}
	}
	for _, name := range []string{"kario-vpn", "kvpntun0", "wlan0", "eth0", "ka"} {
		if ok, _ := path.Match(VethGlob, name); ok {
			t.Errorf("%s matches %s", VethGlob, name)
		}
	}
}

// childEnv marks the test's run as root of a user namespace of its own,
// in mount and network namespaces of its own (the phone's); restartEnv a
// run in the same namespaces that stands for the Shell started again,
// with what it should find (kept).
const (
	childEnv   = "APPNET_CHILD"
	restartEnv = "APPNET_RESTART"
)

// kept is what the namespaces were before the restart: Dir, and by uid
// the namespace's inode and the index of the phone's end of its pair.
type kept struct {
	Dir   string
	Inode map[uint32]uint64
	Index map[uint32]int
}

// A Wi-Fi network in a namespace of its own: the phone's wlan0 and the
// server's address on it.
var (
	wifiPhone4, wifiPhone6 = netip.MustParsePrefix("192.0.2.1/24"), netip.MustParsePrefix("2001:db8:1::1/64")
	server4                = netip.MustParseAddrPort("192.0.2.2:9")
	server6                = netip.MustParseAddrPort("[2001:db8:1::2]:9")
)

// Two apps' namespaces on a real kernel, inside a user namespace of the
// test's own: made with their addresses, routes and lo, their pairs ready
// as Make returns, the phone's ends taking no router advertisement, they
// reach a Wi-Fi network masqueraded as the phone through netfw.ApplyNetNS,
// forwarded as netfw.Forwarding has it for them, over IPv4 and IPv6 at
// once (no duplicate address detection to wait out); a pair made again
// later is forwarded too. The Shell started again (a
// new process) finds them and takes them as they are, the same namespaces
// and pairs; one whose pair went gets a new one in the same namespace.
// Removed (an uninstall), a namespace's file and pair are gone, also while
// something still holds the namespace; made again, it takes the place of a
// leftover pair of its name. A host that lets no one make a user
// namespace, or use nf_tables in one, skips.
func TestNamespacesOnThisKernel(t *testing.T) {
	if os.Getenv(restartEnv) != "" {
		restarted(t)
		return
	}
	if os.Getenv(childEnv) == "" {
		inNamespaces(t)
		return
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	fw, err := netfw.Open()
	must(err)
	if err := fw.Probe(); err != nil && !errors.Is(err, netfw.ErrNoCounters) {
		t.Skipf("nf_tables in a user namespace: %v", err)
	}
	tmp := t.TempDir()
	must(unix.Mount("tmpfs", tmp, "tmpfs", 0, ""))
	t.Cleanup(func() { _ = unix.Unmount(tmp, unix.MNT_DETACH) })
	dir = filepath.Join(tmp, "netns")
	if _, err := os.Stat(filepath.Join(netfw.SysNet, "ipv6")); errors.Is(err, fs.ErrNotExist) {
		t.Skip("no IPv6 on this kernel")
	}
	fwdFW, err := netfw.Open()
	must(err)
	fwd := netfw.NewForwarding(fwdFW, netfw.SysNet)
	wifi, err := rtnl.Netns()
	must(err)
	defer wifi.Close()
	must(rtnl.Veth("wlan0", "eth0", wifi))
	must(rtnl.ReplaceAddr("wlan0", wifiPhone4, 0, nil))
	must(rtnl.ReplaceAddr("wlan0", wifiPhone6, unix.IFA_F_NODAD, nil))
	must(rtnl.LinkUp("wlan0", nil))
	must(rtnl.ReplaceAddr("eth0", netip.PrefixFrom(server4.Addr(), 24), 0, wifi))
	must(rtnl.ReplaceAddr("eth0", netip.PrefixFrom(server6.Addr(), 64), unix.IFA_F_NODAD, wifi))
	must(rtnl.LinkUp("eth0", wifi))
	ipv6Up(t, nil, "wlan0")
	ipv6Up(t, wifi, "eth0")

	const a, b = FirstUID, 19999
	apps := map[uint32]*os.File{}
	for _, uid := range []uint32{a, b} {
		must(Make(uid))
		apps[uid] = appNS(t, uid)
		pairReady(t, "made", uid, apps[uid])
	}
	must(fw.ApplyNetNS([]uint32{a, b}))
	_, err = fwd.Claim("apps", netfw.Claim{From: []string{netfw.Veth(a), netfw.Veth(b)}, All: true})
	must(err)
	reach := func(when string, uid uint32) {
		t.Helper()
		for _, to := range []netip.AddrPort{server4, server6} {
			want := wifiPhone4.Addr()
			if to.Addr().Is6() {
				want = wifiPhone6.Addr()
			}
			if seen, back := exchange(t, apps[uid], wifi, to); seen != want || !back {
				t.Errorf("%s: uid %d to %v: seen as %v, the reply back %v; want seen as %v", when, uid, to, seen, back, want)
			}
		}
	}
	for _, uid := range []uint32{a, b} {
		ad, _ := AddrsOf(uid)
		if got, err := rtnl.Addrs(netfw.Veth(uid), nil); err != nil || !slices.Contains(got, ad.Phone4) || !slices.Contains(got, ad.Phone6) {
			t.Errorf("uid %d: the phone's end has %v %v, want %v and %v", uid, got, err, ad.Phone4, ad.Phone6)
		}
		if raw, err := os.ReadFile(filepath.Join(netfw.SysNet, "ipv6/conf", netfw.Veth(uid), "accept_ra")); err != nil || string(bytes.TrimSpace(raw)) != "0" {
			t.Errorf("uid %d: the phone's end takes router advertisements: accept_ra %q %v", uid, raw, err)
		}
		if got, err := rtnl.Addrs(Iface, apps[uid]); err != nil || !slices.Contains(got, ad.App4) || !slices.Contains(got, ad.App6) {
			t.Errorf("uid %d: the app's end has %v %v, want %v and %v", uid, got, err, ad.App4, ad.App6)
		}
		routes, err := rtnl.Routes(apps[uid])
		for _, r := range []rtnl.Route{{Dst: netip.MustParsePrefix("0.0.0.0/0"), Gateway: ad.Phone4.Addr(), Dev: Iface},
			{Dst: netip.MustParsePrefix("::/0"), Gateway: ad.Phone6.Addr(), Dev: Iface}} {
			if err != nil || !slices.Contains(routes, r) {
				t.Errorf("uid %d: routes %v %v, want %+v among them", uid, routes, err, r)
			}
		}
		if !loUp(apps[uid]) {
			t.Errorf("uid %d: lo is not up", uid)
		}
		reach("made", uid)
	}
	serviceReached(t, fw, apps[a], apps[b], wifi)

	k := kept{Dir: dir, Inode: map[uint32]uint64{}, Index: map[uint32]int{}}
	for _, uid := range []uint32{a, b} {
		k.Inode[uid], k.Index[uid] = inode(t, uid), index(t, uid)
	}
	raw, _ := json.Marshal(k)
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), restartEnv+"="+string(raw))
	if out, err := cmd.CombinedOutput(); err != nil || !bytes.Contains(out, []byte("--- PASS")) {
		t.Errorf("the Shell started again: %v\n%s", err, out)
	}
	reach("after the restart", a)

	must(rtnl.DeleteLink(netfw.Veth(b), nil))
	must(Make(b))
	pairReady(t, "its pair made again", b, apps[b])
	if got := inode(t, b); got != k.Inode[b] {
		t.Errorf("uid %d without its pair: made again as namespace %d, want the same, %d", b, got, k.Inode[b])
	}
	reach("its pair made again", b)

	must(Remove(a))
	if _, err := os.Stat(Path(a)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("removed, its file: %v", err)
	}
	if rtnl.LinkExists(netfw.Veth(a), nil) || rtnl.LinkExists(Iface, apps[a]) {
		t.Errorf("removed while held (the test has it open): the pair %s is still there", netfw.Veth(a))
	}
	if got, err := List(); err != nil || !slices.Equal(got, []uint32{b}) {
		t.Errorf("after removing uid %d: %v %v", a, got, err)
	}
	must(Remove(a))

	stray, err := rtnl.Netns()
	must(err)
	defer stray.Close()
	must(rtnl.Veth(netfw.Veth(a), Iface, stray))
	must(Make(a))
	apps[a] = appNS(t, a)
	pairReady(t, "made again over a leftover pair", a, apps[a])
	if rtnl.LinkExists(Iface, stray) {
		t.Errorf("made again over a leftover pair %s: the leftover's other end is still there", netfw.Veth(a))
	}
	reach("made again over a leftover pair", a)

	for _, uid := range []uint32{a, b} {
		must(Remove(uid))
		if rtnl.LinkExists(netfw.Veth(uid), nil) {
			t.Errorf("uid %d removed: %s is still there", uid, netfw.Veth(uid))
		}
	}
	if got, err := List(); err != nil || len(got) != 0 {
		t.Errorf("all removed: %v %v", got, err)
	}
	if ents, err := os.ReadDir(dir); err != nil || len(ents) != 0 {
		t.Errorf("all removed: %s has %v %v", dir, ents, err)
	}
	for _, uid := range []uint32{FirstUID - 1, LastUID + 1} {
		if err := Make(uid); err == nil {
			t.Errorf("uid %d got a namespace", uid)
		}
		if _, err := os.Stat(Path(uid)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("uid %d: its file %v", uid, err)
		}
	}
}

// serviceReached: the service address on its link (made again: taken as
// it is), guarded for app a alone, is reached from a's namespace, which
// it sees come from a's address; not from app b's, nor from the Wi-Fi
// network routing to it through the phone. Guarded for both, b reaches
// it too.
func serviceReached(t *testing.T, fw *netfw.Firewall, a, b, wifi *os.File) {
	t.Helper()
	for range 2 {
		if err := ServiceUp(); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := rtnl.Addrs(svc.ServiceLink, nil); err != nil || !slices.Contains(got, netip.PrefixFrom(Service, 32)) {
		t.Fatalf("%s has %v %v", svc.ServiceLink, got, err)
	}
	if err := rtnl.ReplaceRoute(netip.PrefixFrom(Service, 32), wifiPhone4.Addr(), "eth0", wifi); err != nil {
		t.Fatal(err)
	}
	to := netip.AddrPortFrom(Service, 53)
	if err := fw.ApplyService(Service, []uint32{FirstUID}); err != nil {
		t.Fatal(err)
	}
	ad, _ := AddrsOf(FirstUID)
	if seen, back := exchange(t, a, nil, to); seen != ad.App4.Addr() || !back {
		t.Errorf("app %d to %v: seen as %v, the reply back %v", FirstUID, to, seen, back)
	}
	for name, from := range map[string]*os.File{"another app": b, "the Wi-Fi network": wifi} {
		if seen, _ := exchange(t, from, nil, to); seen.IsValid() {
			t.Errorf("%s reached %v as %v", name, to, seen)
		}
	}
	if err := fw.ApplyService(Service, []uint32{FirstUID, 19999}); err != nil {
		t.Fatal(err)
	}
	if seen, back := exchange(t, b, nil, to); !seen.IsValid() || !back {
		t.Errorf("app 19999, guarded for too, to %v: seen as %v, the reply back %v", to, seen, back)
	}
}

// inNamespaces runs the test again as root of a user namespace of its
// own, in mount and network namespaces of its own.
func inNamespaces(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), childEnv+"=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS | syscall.CLONE_NEWNET,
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
}

// restarted is the Shell started again: it finds the namespaces the one
// before made, and takes them as they are.
func restarted(t *testing.T) {
	var k kept
	if err := json.Unmarshal([]byte(os.Getenv(restartEnv)), &k); err != nil {
		t.Fatal(err)
	}
	dir = k.Dir
	want := slices.Sorted(maps.Keys(k.Inode))
	got, err := List()
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("found %v %v, want %v", got, err, want)
	}
	for _, uid := range got {
		if err := Make(uid); err != nil {
			t.Fatal(err)
		}
		if ino := inode(t, uid); ino != k.Inode[uid] {
			t.Errorf("uid %d: namespace %d, want the one before, %d", uid, ino, k.Inode[uid])
		}
		if i := index(t, uid); i != k.Index[uid] {
			t.Errorf("uid %d: a new pair (%s's index %d, %d before)", uid, netfw.Veth(uid), i, k.Index[uid])
		}
	}
}

// ipv6Up waits until IPv6 has taken up the link name in ns (nil: the
// test's own), as it has the phone's Wi-Fi before apps use it; the
// link-local address it gives the link is the sign. It does when the
// kernel takes the link's carrier in: a second or two late for a veth
// whose two ends have the same index (the first link in each of two new
// namespaces). Until then the link takes in no IPv6 multicast, neighbour
// solicitations included.
func ipv6Up(t *testing.T, ns *os.File, name string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		addrs, err := rtnl.Addrs(name, ns)
		if slices.ContainsFunc(addrs, func(p netip.Prefix) bool { return p.Addr().IsLinkLocalUnicast() }) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("IPv6 has not taken up %s: %v %v", name, addrs, err)
		}
	}
}

// pairReady: as Make returns, both ends of uid's pair (ns: its namespace)
// are running and have joined the solicited-node groups of their IPv6
// addresses (::1 and ::2 of the uid's /64), so that what the app sends at
// once gets through.
func pairReady(t *testing.T, when string, uid uint32, ns *os.File) {
	t.Helper()
	for _, end := range []struct {
		name  string
		ns    *os.File
		group netip.Addr
	}{{netfw.Veth(uid), nil, netip.MustParseAddr("ff02::1:ff00:1")}, {Iface, ns, netip.MustParseAddr("ff02::1:ff00:2")}} {
		running, err := rtnl.LinkRunning(end.name, end.ns)
		groups, gerr := rtnl.Groups6(end.name, end.ns)
		if !running || !slices.Contains(groups, end.group) {
			t.Errorf("%s: uid %d's %s: running %v, IPv6 groups %v %v; want running, in %v", when, uid, end.name, running, groups, errors.Join(err, gerr), end.group)
		}
	}
}

// appNS opens uid's namespace for the rest of the test.
func appNS(t *testing.T, uid uint32) *os.File {
	t.Helper()
	f, err := openNS(Path(uid))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// inode is the inode of uid's namespace, which names it.
func inode(t *testing.T, uid uint32) uint64 {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Stat(Path(uid), &st); err != nil {
		t.Fatal(err)
	}
	return st.Ino
}

// index is the interface index of the phone's end of uid's pair.
func index(t *testing.T, uid uint32) int {
	t.Helper()
	ifi, err := net.InterfaceByName(netfw.Veth(uid))
	if err != nil {
		t.Fatal(err)
	}
	return ifi.Index
}

// loUp: in the namespace ns, what listens on 127.0.0.1 is reached.
func loUp(ns *os.File) bool {
	return rtnl.InNetns(ns, func() error {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return err
		}
		defer ln.Close()
		c, err := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
		if err != nil {
			return err
		}
		return c.Close()
	}) == nil
}

// exchange sends 100 bytes over UDP from the namespace from to to, served
// in the namespace at (nil: the test's own, the phone's), and the server's
// reply back: the address the server saw them come from (none when they
// did not get there) and whether the reply got back.
func exchange(t *testing.T, from, at *os.File, to netip.AddrPort) (netip.Addr, bool) {
	t.Helper()
	var srv net.PacketConn
	listen := func() (err error) { srv, err = net.ListenPacket("udp", to.String()); return err }
	var err error
	if at == nil {
		err = listen()
	} else {
		err = rtnl.InNetns(at, listen)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	var c *net.UDPConn
	if err := rtnl.InNetns(from, func() (err error) { c, err = net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(to)); return err }); err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write(make([]byte, 100)); err != nil {
		return netip.Addr{}, false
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
