package vpn

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/rtnl"
)

// A WG_CMD_GET_DEVICE answer split over two messages, as the kernel sends
// a device with many peers: the latest handshake of any peer, the bytes
// of all of them.
func TestParseDevice(t *testing.T) {
	peer := func(sec int64, rx, tx uint64) func(*netlink.AttributeEncoder) error {
		return func(p *netlink.AttributeEncoder) error {
			ts := make([]byte, 16)
			binary.NativeEndian.PutUint64(ts, uint64(sec))
			p.Bytes(unix.WGPEER_A_PUBLIC_KEY, make([]byte, 32))
			p.Bytes(unix.WGPEER_A_LAST_HANDSHAKE_TIME, ts)
			p.Uint64(unix.WGPEER_A_RX_BYTES, rx)
			p.Uint64(unix.WGPEER_A_TX_BYTES, tx)
			return nil
		}
	}
	msg := func(peers ...func(*netlink.AttributeEncoder) error) []byte {
		ae := netlink.NewAttributeEncoder()
		ae.String(unix.WGDEVICE_A_IFNAME, Iface)
		ae.Nested(unix.WGDEVICE_A_PEERS, func(list *netlink.AttributeEncoder) error {
			for i, p := range peers {
				list.Nested(uint16(i), p)
			}
			return nil
		})
		b, _ := ae.Encode()
		return append([]byte{unix.WG_CMD_GET_DEVICE, 1, 0, 0}, b...)
	}
	st, err := parseDevice([][]byte{msg(peer(1700000000, 100, 50)), msg(peer(1700000300, 7, 3), peer(0, 1, 1))})
	if err != nil {
		t.Fatal(err)
	}
	if st.Peers != 3 || st.Rx != 108 || st.Tx != 54 || !st.Handshake.Equal(time.Unix(1700000300, 0)) {
		t.Errorf("%+v", st)
	}
	if st, _ := parseDevice([][]byte{msg(peer(0, 0, 0))}); !st.Handshake.IsZero() {
		t.Errorf("no handshake yet reads %v", st.Handshake)
	}
	if _, err := parseDevice([][]byte{{1, 2}}); err == nil {
		t.Error("a short message parsed")
	}
}

// netAdmin: the test may change the network (CAP_NET_ADMIN in its
// namespace): run as root, or as `unshare -rn go test ./vpn`.
func netAdmin(t *testing.T) {
	t.Helper()
	if err := rtnl.DeleteLink("kvpn-none", nil); err != nil {
		t.Skipf("no CAP_NET_ADMIN here (%v): run under unshare -rn", err)
	}
	if rtnl.LinkExists("eth0", nil) || rtnl.LinkExists("wlan0", nil) {
		t.Skip("not in a namespace of the test's own: it changes links and rules")
	}
}

// The peer comes up as far as the kernel lets it, and a peer that cannot
// come up leaves nothing behind.
func TestStartTestPeer(t *testing.T) {
	netAdmin(t)
	k, _ := GenerateKey()
	p, err := StartTestPeer(k.Public())
	if HasWireGuard() {
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Close(); err != nil || rtnl.LinkExists(TestHostVeth, nil) {
			t.Fatalf("close: %v", err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), "WireGuard interface") {
		t.Fatalf("without WireGuard: %v", err)
	}
	if rtnl.LinkExists(TestHostVeth, nil) {
		t.Error("the veth pair outlived the failed peer")
	}
}

// The 6T's selftest (39-oneplus-6t.md §16, report 006): a full tunnel up,
// the packets of an app it leaves out carry its mark, skip its table and
// look the main table up, which had no default route (the selftest's
// Shell had taken the mobile data link down): network unreachable. With
// the cellular link's default route (cellnet.go) they leave by it. A veth
// stands for each of the tunnel and the cellular link.
func TestMarkedPacketsNeedTheMainTablesRoute(t *testing.T) {
	netAdmin(t)
	ipCmd, err := exec.LookPath("ip")
	if err != nil {
		t.Skip("no ip(8)")
	}
	ip := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(ipCmd, args...).CombinedOutput(); err != nil {
			t.Fatalf("ip %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	ns, err := rtnl.Netns()
	if err != nil {
		t.Fatal(err)
	}
	defer ns.Close()
	for _, l := range []struct{ host, peer, addr string }{{"kvpntun0", "kvpntun1", "10.77.7.2/32"}, {"kvpncell0", "kvpncell1", "100.80.12.34/30"}} {
		if err := rtnl.Veth(l.host, l.peer, ns); err != nil {
			t.Fatal(err)
		}
		defer rtnl.DeleteLink(l.host, nil)
		if err := rtnl.AddAddr(l.host, netip.MustParsePrefix(l.addr), nil); err != nil {
			t.Fatal(err)
		}
		if err := rtnl.LinkUp(l.host, nil); err != nil {
			t.Fatal(err)
		}
	}
	ip("route", "add", "default", "dev", "kvpntun0", "table", fmt.Sprint(Table))
	ip("rule", "add", "table", "main", "suppress_prefixlength", "0", "priority", fmt.Sprint(PrioritySuppress))
	ip("rule", "add", "not", "fwmark", fmt.Sprint(FwMark), "table", fmt.Sprint(Table), "priority", fmt.Sprint(PriorityTunnel))
	defer rtnl.DeleteRules(PrioritySuppress, PriorityTunnel)
	dst := netip.MustParseAddr("192.0.2.1")
	if dev, err := rtnl.RouteDev(dst, 0); err != nil || dev != "kvpntun0" {
		t.Fatalf("unmarked: %q %v, want the tunnel", dev, err)
	}
	if dev, err := rtnl.RouteDev(dst, FwMark); err == nil || !strings.Contains(err.Error(), "network is unreachable") {
		t.Fatalf("marked, no default route in the main table: %q %v, want network unreachable", dev, err)
	}
	ip("route", "add", "default", "via", "100.80.12.33", "dev", "kvpncell0", "metric", "2048")
	if dev, err := rtnl.RouteDev(dst, FwMark); err != nil || dev != "kvpncell0" {
		t.Fatalf("marked, with the cellular link's default route: %q %v", dev, err)
	}
	if dev, err := rtnl.RouteDev(dst, 0); err != nil || dev != "kvpntun0" {
		t.Fatalf("unmarked, with the cellular link's default route: %q %v, want the tunnel", dev, err)
	}
}
