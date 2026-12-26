// Package rtnl is what the system asks the kernel's routing netlink
// (rtnetlink) itself, in its own network namespace or in another: links,
// addresses, routes and policy rules, and the network namespaces to make
// them in. The VPN (the links and rules a tunnel leaves, the selftest's
// peer), the apps' network namespaces (package appnet) and the Shell's
// test networks use it.
package rtnl

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"runtime"
	"time"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"
)

const vethInfoPeer = 1 // VETH_INFO_PEER (linux/veth.h)

// Dial opens a netlink socket of family in the network namespace ns (nil:
// the caller's).
func Dial(family int, ns *os.File) (*netlink.Conn, error) {
	cfg := &netlink.Config{}
	if ns != nil {
		cfg.NetNS = int(ns.Fd())
	}
	return netlink.Dial(family, cfg)
}

// ifinfomsg is struct ifinfomsg with the index and the flags to change.
func ifinfomsg(index int32, flags, change uint32) []byte {
	b := make([]byte, unix.SizeofIfInfomsg)
	binary.NativeEndian.PutUint32(b[4:], uint32(index))
	binary.NativeEndian.PutUint32(b[8:], flags)
	binary.NativeEndian.PutUint32(b[12:], change)
	return b
}

func rtExec(ns *os.File, typ uint16, flags netlink.HeaderFlags, data []byte) ([]netlink.Message, error) {
	c, err := Dial(unix.NETLINK_ROUTE, ns)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.Execute(netlink.Message{Header: netlink.Header{Type: netlink.HeaderType(typ), Flags: netlink.Request | flags}, Data: data})
}

func encode(f func(ae *netlink.AttributeEncoder)) []byte {
	ae := netlink.NewAttributeEncoder()
	f(ae)
	b, _ := ae.Encode()
	return b
}

// DeleteLink removes the interface; one that is not there is no error.
func DeleteLink(name string, ns *os.File) error {
	_, err := rtExec(ns, unix.RTM_DELLINK, netlink.Acknowledge,
		append(ifinfomsg(0, 0, 0), encode(func(ae *netlink.AttributeEncoder) { ae.String(unix.IFLA_IFNAME, name) })...))
	if errors.Is(err, unix.ENODEV) {
		return nil
	}
	return err
}

// LinkExists: the interface is there in ns.
func LinkExists(name string, ns *os.File) bool {
	_, err := linkIndex(name, ns)
	return err == nil
}

// LinkRunning: the kernel has taken the interface up with its carrier
// (operational state up). An interface set up gets there a moment after
// (up to a second, for some); until then a veth's end set up before its
// peer sends nothing, and IPv6 has not taken either end up.
func LinkRunning(name string, ns *os.File) (bool, error) {
	msgs, err := rtExec(ns, unix.RTM_GETLINK, 0,
		append(ifinfomsg(0, 0, 0), encode(func(ae *netlink.AttributeEncoder) { ae.String(unix.IFLA_IFNAME, name) })...))
	if err != nil {
		return false, err
	}
	for _, m := range msgs {
		if len(m.Data) < unix.SizeofIfInfomsg {
			continue
		}
		ad, err := netlink.NewAttributeDecoder(m.Data[unix.SizeofIfInfomsg:])
		if err != nil {
			return false, err
		}
		for ad.Next() {
			if ad.Type() == unix.IFLA_OPERSTATE {
				return ad.Uint8() == ifOperUp, nil
			}
		}
		return false, ad.Err()
	}
	return false, fmt.Errorf("no link %s", name)
}

// ifOperUp is linux/if.h's IF_OPER_UP. IFF_RUNNING will not do: it also
// counts IF_OPER_UNKNOWN, what a new link has until the kernel first takes
// its carrier in.
const ifOperUp = 6

func linkIndex(name string, ns *os.File) (int32, error) {
	msgs, err := rtExec(ns, unix.RTM_GETLINK, 0,
		append(ifinfomsg(0, 0, 0), encode(func(ae *netlink.AttributeEncoder) { ae.String(unix.IFLA_IFNAME, name) })...))
	if err != nil {
		return 0, err
	}
	for _, m := range msgs {
		if len(m.Data) >= unix.SizeofIfInfomsg {
			return int32(binary.NativeEndian.Uint32(m.Data[4:])), nil
		}
	}
	return 0, fmt.Errorf("no link %s", name)
}

// RouteDev is the interface the kernel sends a packet to dst over, the
// packet carrying mark (0: none).
func RouteDev(dst netip.Addr, mark uint32) (string, error) {
	fam := byte(unix.AF_INET)
	if dst.Is6() {
		fam = unix.AF_INET6
	}
	rt := []byte{fam, byte(dst.BitLen()), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	msgs, err := rtExec(nil, unix.RTM_GETROUTE, 0, append(rt, encode(func(ae *netlink.AttributeEncoder) {
		ae.Bytes(unix.RTA_DST, dst.AsSlice())
		if mark != 0 {
			ae.Uint32(unix.RTA_MARK, mark)
		}
	})...))
	if err != nil {
		return "", err
	}
	for _, m := range msgs {
		if len(m.Data) < len(rt) {
			continue
		}
		ad, err := netlink.NewAttributeDecoder(m.Data[len(rt):])
		if err != nil {
			return "", err
		}
		for ad.Next() {
			if ad.Type() == unix.RTA_OIF {
				ifi, err := net.InterfaceByIndex(int(ad.Uint32()))
				if err != nil {
					return "", err
				}
				return ifi.Name, nil
			}
		}
	}
	return "", fmt.Errorf("no route to %s", dst)
}

// Rule is a routing policy rule as the kernel lists it.
type Rule struct {
	Family   byte
	Priority uint32
	Table    uint32
}

// Rules lists the policy rules of both families.
func Rules() ([]Rule, error) {
	msgs, err := rtExec(nil, unix.RTM_GETRULE, netlink.Dump, make([]byte, 12))
	if err != nil {
		return nil, err
	}
	var out []Rule
	for _, m := range msgs {
		if len(m.Data) < 12 {
			continue
		}
		r := Rule{Family: m.Data[0], Table: uint32(m.Data[4])}
		ad, err := netlink.NewAttributeDecoder(m.Data[12:])
		if err != nil {
			return nil, err
		}
		for ad.Next() {
			switch ad.Type() {
			case unix.FRA_PRIORITY:
				r.Priority = ad.Uint32()
			case unix.FRA_TABLE:
				r.Table = ad.Uint32()
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// DeleteRules removes the policy rules with these priorities and reports
// how many there were.
func DeleteRules(prios ...uint32) (int, error) {
	rules, err := Rules()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rules {
		for _, p := range prios {
			if r.Priority != p {
				continue
			}
			// The kernel deletes the first rule matching what is given.
			hdr := []byte{r.Family, 0, 0, 0, unix.RT_TABLE_COMPAT, 0, 0, 0, 0, 0, 0, 0}
			if r.Table < 256 {
				hdr[4] = byte(r.Table)
			}
			_, err := rtExec(nil, unix.RTM_DELRULE, netlink.Acknowledge, append(hdr, encode(func(ae *netlink.AttributeEncoder) {
				ae.Uint32(unix.FRA_PRIORITY, r.Priority)
				ae.Uint32(unix.FRA_TABLE, r.Table)
			})...))
			if err != nil && !errors.Is(err, unix.ENOENT) {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

// Netns makes a network namespace; it lives while the file is open.
func Netns() (*os.File, error) {
	var ns *os.File
	err := onThread(func(self *os.File) error {
		if err := unix.Unshare(unix.CLONE_NEWNET); err != nil {
			return err
		}
		f, err := os.Open("/proc/thread-self/ns/net")
		ns = f
		return err
	})
	return ns, err
}

// InNetns runs f on a thread in the namespace ns: what it opens (sockets,
// listeners) stays in ns.
func InNetns(ns *os.File, f func() error) error {
	return onThread(func(*os.File) error {
		if err := unix.Setns(int(ns.Fd()), unix.CLONE_NEWNET); err != nil {
			return err
		}
		return f()
	})
}

// onThread runs f on a thread of its own and puts the thread back into the
// caller's namespace; a thread that cannot go back ends with its goroutine
// instead of running other code.
func onThread(f func(self *os.File) error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		self, err := os.Open("/proc/thread-self/ns/net")
		if err != nil {
			runtime.UnlockOSThread()
			done <- err
			return
		}
		defer self.Close()
		ferr := f(self)
		if err := unix.Setns(int(self.Fd()), unix.CLONE_NEWNET); err != nil {
			done <- err
			return
		}
		runtime.UnlockOSThread()
		done <- ferr
	}()
	return <-done
}

// Veth makes a pair of linked Ethernet interfaces, host here and peer in
// the namespace ns.
func Veth(host, peer string, ns *os.File) error {
	info := encode(func(ae *netlink.AttributeEncoder) {
		ae.String(unix.IFLA_IFNAME, peer)
		ae.Uint32(unix.IFLA_NET_NS_FD, uint32(ns.Fd()))
	})
	_, err := rtExec(nil, unix.RTM_NEWLINK, netlink.Acknowledge|netlink.Create|netlink.Excl, append(ifinfomsg(0, 0, 0), encode(func(ae *netlink.AttributeEncoder) {
		ae.String(unix.IFLA_IFNAME, host)
		ae.Nested(unix.IFLA_LINKINFO, func(li *netlink.AttributeEncoder) error {
			li.String(unix.IFLA_INFO_KIND, "veth")
			li.Nested(unix.IFLA_INFO_DATA, func(d *netlink.AttributeEncoder) error {
				d.Bytes(vethInfoPeer, append(ifinfomsg(0, 0, 0), info...))
				return nil
			})
			return nil
		})
	})...))
	return err
}

// NewLink makes an interface of the kind ("wireguard", "dummy") that needs
// nothing more, in ns (nil: here).
func NewLink(name, kind string, ns *os.File) error {
	_, err := rtExec(ns, unix.RTM_NEWLINK, netlink.Acknowledge|netlink.Create|netlink.Excl, append(ifinfomsg(0, 0, 0), encode(func(ae *netlink.AttributeEncoder) {
		ae.String(unix.IFLA_IFNAME, name)
		ae.Nested(unix.IFLA_LINKINFO, func(li *netlink.AttributeEncoder) error {
			li.String(unix.IFLA_INFO_KIND, kind)
			return nil
		})
	})...))
	return err
}

// LinkUp sets the interface up.
func LinkUp(name string, ns *os.File) error {
	_, err := rtExec(ns, unix.RTM_NEWLINK, netlink.Acknowledge,
		append(ifinfomsg(0, unix.IFF_UP, unix.IFF_UP), encode(func(ae *netlink.AttributeEncoder) { ae.String(unix.IFLA_IFNAME, name) })...))
	return err
}

// AddAddr gives the interface an address with its prefix.
func AddAddr(name string, p netip.Prefix, ns *os.File) error {
	return newAddr(name, p, 0, netlink.Excl, ns)
}

// ReplaceAddr gives the interface an address with its prefix, or keeps
// the one it has, with the flags (unix.IFA_F_NODAD: an IPv6 address
// usable at once, without duplicate address detection).
func ReplaceAddr(name string, p netip.Prefix, flags uint8, ns *os.File) error {
	return newAddr(name, p, flags, netlink.Replace, ns)
}

func newAddr(name string, p netip.Prefix, flags uint8, how netlink.HeaderFlags, ns *os.File) error {
	idx, err := linkIndex(name, ns)
	if err != nil {
		return err
	}
	fam := byte(unix.AF_INET)
	if p.Addr().Is6() {
		fam = unix.AF_INET6
	}
	msg := make([]byte, unix.SizeofIfAddrmsg)
	msg[0], msg[1], msg[2] = fam, byte(p.Bits()), flags
	binary.NativeEndian.PutUint32(msg[4:], uint32(idx))
	_, err = rtExec(ns, unix.RTM_NEWADDR, netlink.Acknowledge|netlink.Create|how, append(msg, encode(func(ae *netlink.AttributeEncoder) {
		ae.Bytes(unix.IFA_LOCAL, p.Addr().AsSlice())
		ae.Bytes(unix.IFA_ADDRESS, p.Addr().AsSlice())
	})...))
	return err
}

// Addrs are the interface's addresses, with their prefixes.
func Addrs(name string, ns *os.File) ([]netip.Prefix, error) {
	idx, err := linkIndex(name, ns)
	if err != nil {
		return nil, err
	}
	msgs, err := rtExec(ns, unix.RTM_GETADDR, netlink.Dump, make([]byte, unix.SizeofIfAddrmsg))
	if err != nil {
		return nil, err
	}
	var out []netip.Prefix
	for _, m := range msgs {
		if len(m.Data) < unix.SizeofIfAddrmsg || int32(binary.NativeEndian.Uint32(m.Data[4:])) != idx {
			continue
		}
		ad, err := netlink.NewAttributeDecoder(m.Data[unix.SizeofIfAddrmsg:])
		if err != nil {
			return nil, err
		}
		// IFA_LOCAL is the interface's own where a point-to-point
		// link's IFA_ADDRESS is the far end's.
		var local, addr netip.Addr
		for ad.Next() {
			a, _ := netip.AddrFromSlice(ad.Bytes())
			switch ad.Type() {
			case unix.IFA_LOCAL:
				local = a
			case unix.IFA_ADDRESS:
				addr = a
			}
		}
		if local.IsValid() {
			addr = local
		}
		if addr.IsValid() {
			out = append(out, netip.PrefixFrom(addr, int(m.Data[1])))
		}
	}
	return out, nil
}

// Groups6 are the IPv6 multicast groups the interface has joined.
func Groups6(name string, ns *os.File) ([]netip.Addr, error) {
	idx, err := linkIndex(name, ns)
	if err != nil {
		return nil, err
	}
	msgs, err := rtExec(ns, unix.RTM_GETMULTICAST, netlink.Dump, []byte{unix.AF_INET6, 0, 0, 0, 0, 0, 0, 0})
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, m := range msgs {
		if len(m.Data) < unix.SizeofIfAddrmsg || int32(binary.NativeEndian.Uint32(m.Data[4:])) != idx {
			continue
		}
		ad, err := netlink.NewAttributeDecoder(m.Data[unix.SizeofIfAddrmsg:])
		if err != nil {
			return nil, err
		}
		for ad.Next() {
			if a, ok := netip.AddrFromSlice(ad.Bytes()); ok && ad.Type() == unix.IFA_MULTICAST {
				out = append(out, a)
			}
		}
	}
	return out, nil
}

// ReplaceRoute routes dst through the gateway via on the interface dev in
// the main table, in place of the route to dst there is.
func ReplaceRoute(dst netip.Prefix, via netip.Addr, dev string, ns *os.File) error {
	idx, err := linkIndex(dev, ns)
	if err != nil {
		return err
	}
	fam := byte(unix.AF_INET)
	if via.Is6() {
		fam = unix.AF_INET6
	}
	// struct rtmsg: family, destination and source lengths, tos, table,
	// protocol, scope, type, flags.
	rt := []byte{fam, byte(dst.Bits()), 0, 0, unix.RT_TABLE_MAIN, unix.RTPROT_BOOT, unix.RT_SCOPE_UNIVERSE, unix.RTN_UNICAST, 0, 0, 0, 0}
	_, err = rtExec(ns, unix.RTM_NEWROUTE, netlink.Acknowledge|netlink.Create|netlink.Replace, append(rt, encode(func(ae *netlink.AttributeEncoder) {
		if dst.Bits() > 0 {
			ae.Bytes(unix.RTA_DST, dst.Addr().AsSlice())
		}
		ae.Bytes(unix.RTA_GATEWAY, via.AsSlice())
		ae.Uint32(unix.RTA_OIF, uint32(idx))
	})...))
	return err
}

// Route is a route of the main table as the kernel lists it: Gateway
// none for a route to a link's own network; Expires how long it has left,
// 0 for one that does not expire (a router advertisement's has its
// lifetime).
type Route struct {
	Dst     netip.Prefix
	Gateway netip.Addr
	Dev     string
	Expires time.Duration
}

// Routes lists the main table's unicast routes of both families in ns.
func Routes(ns *os.File) ([]Route, error) {
	links, err := rtExec(ns, unix.RTM_GETLINK, netlink.Dump, ifinfomsg(0, 0, 0))
	if err != nil {
		return nil, err
	}
	names := map[uint32]string{}
	for _, m := range links {
		if len(m.Data) < unix.SizeofIfInfomsg {
			continue
		}
		ad, err := netlink.NewAttributeDecoder(m.Data[unix.SizeofIfInfomsg:])
		if err != nil {
			return nil, err
		}
		for ad.Next() {
			if ad.Type() == unix.IFLA_IFNAME {
				names[binary.NativeEndian.Uint32(m.Data[4:])] = ad.String()
			}
		}
	}
	msgs, err := rtExec(ns, unix.RTM_GETROUTE, netlink.Dump, make([]byte, 12))
	if err != nil {
		return nil, err
	}
	var out []Route
	for _, m := range msgs {
		if len(m.Data) < 12 || m.Data[7] != unix.RTN_UNICAST {
			continue
		}
		table := uint32(m.Data[4])
		var r Route
		dst := netip.IPv4Unspecified()
		if m.Data[0] == unix.AF_INET6 {
			dst = netip.IPv6Unspecified()
		}
		ad, err := netlink.NewAttributeDecoder(m.Data[12:])
		if err != nil {
			return nil, err
		}
		for ad.Next() {
			switch ad.Type() {
			case unix.RTA_TABLE:
				table = ad.Uint32()
			case unix.RTA_DST:
				dst, _ = netip.AddrFromSlice(ad.Bytes())
			case unix.RTA_GATEWAY:
				r.Gateway, _ = netip.AddrFromSlice(ad.Bytes())
			case unix.RTA_OIF:
				r.Dev = names[ad.Uint32()]
			case unix.RTA_CACHEINFO:
				r.Expires = cacheExpires(ad.Bytes())
			}
		}
		if table != unix.RT_TABLE_MAIN {
			continue
		}
		r.Dst = netip.PrefixFrom(dst, int(m.Data[1]))
		out = append(out, r)
	}
	return out, nil
}

// cacheExpires is struct rta_cacheinfo's rta_expires, in clock ticks of
// USER_HZ (100 a second, whatever the kernel's HZ).
func cacheExpires(b []byte) time.Duration {
	if len(b) < 12 {
		return 0
	}
	return time.Duration(max(0, int32(binary.NativeEndian.Uint32(b[8:12])))) * 10 * time.Millisecond
}
