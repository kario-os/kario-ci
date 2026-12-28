// Package appnet makes and keeps the apps' network namespaces
// (17-app-sandbox.md §4.1): one per app, kept as a file in Dir across the
// Shell's restarts until the app is uninstalled or the phone restarts,
// joined to the phone by a veth pair (netfw.Veth(uid) on the phone's side,
// Iface in the app's) with addresses computed from the uid and the routes
// back to the phone. The phone's firewall (netfw.ApplyNetNS) takes what
// comes out of them out to the networks, forwarded (netfw.Forwarding);
// the phone's services for them are at Service (ServiceUp).
package appnet

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/netfw"
	"github.com/kario-os/kario/rtnl"
	"github.com/kario-os/kario/sandbox"
	"github.com/kario-os/kario/svc"
)

// Dir keeps the namespaces, a file per app named by its uid, as
// ip-netns(8) keeps its own in /run/netns: a namespace lives while its
// file is mounted, and /run goes at the next boot.
const Dir = "/run/phone/netns"

// dir is Dir, or a test's own.
var dir = Dir

// Iface is the app's end of its veth pair, in its namespace.
const Iface = sandbox.NetNSLink

// VethGlob matches the phone's ends of the pairs (netfw.Veth) as a
// shell-style glob (systemd.network's Name=): "ka" and the uid, not the
// VPN's kario-vpn.
const VethGlob = "ka[0-9]*"

// FirstUID and LastUID bound the uids that get a namespace: the apps' from
// the first on, as many as the address plan has room for (an IPv6 subnet
// of 16 bits each).
const (
	FirstUID = 10000
	LastUID  = FirstUID + 0xffff
)

// The address plan: the uid FirstUID+k has the IPv4 /31 at 100.115.92.0
// plus 2k, the phone's end even and the app's odd, in the shared address
// space of RFC 6598 (100.115.92.0 to 100.117.91.255 for all of them), and
// the IPv6 /64 fd6b:6172:696f:k::/64, ::1 the phone's and ::2 the app's: a
// unique local prefix ("kario" in its global ID), the same on every phone,
// which never leaves the phone.
var (
	base4 = netip.MustParseAddr("100.115.92.0")
	base6 = netip.MustParseAddr("fd6b:6172:696f::")
)

// Addrs are an app's addresses and its phone's on their veth pair, each
// with its prefix.
type Addrs struct {
	Phone4, App4 netip.Prefix
	Phone6, App6 netip.Prefix
}

// AddrsOf computes uid's addresses; an error outside FirstUID to LastUID.
func AddrsOf(uid uint32) (Addrs, error) {
	if uid < FirstUID || uid > LastUID {
		return Addrs{}, fmt.Errorf("uid %d gets no network namespace (the apps' are %d to %d)", uid, FirstUID, LastUID)
	}
	k := uid - FirstUID
	v4 := base4.As4()
	binary.BigEndian.PutUint32(v4[:], binary.BigEndian.Uint32(v4[:])+2*k)
	v6 := base6.As16()
	binary.BigEndian.PutUint16(v6[6:], uint16(k))
	v6[15] = 1
	phone4, phone6 := netip.AddrFrom4(v4), netip.AddrFrom16(v6)
	return Addrs{
		Phone4: netip.PrefixFrom(phone4, 31), App4: netip.PrefixFrom(phone4.Next(), 31),
		Phone6: netip.PrefixFrom(phone6, 64), App6: netip.PrefixFrom(phone6.Next(), 64),
	}, nil
}

// Path is uid's namespace file.
func Path(uid uint32) string { return filepath.Join(dir, strconv.FormatUint(uint64(uid), 10)) }

// Make makes uid's namespace, or takes the one it has had since the boot
// (a Shell's before this one), and puts back whatever of it is missing:
// the veth pair, the addresses, the routes, lo up. A namespace taken again
// keeps its pair; one without its pair gets a new one, in place of a
// leftover of the same name (a namespace removed while something still
// held it, or one the kernel has not torn down yet). It returns with the
// pair ready for traffic.
func Make(uid uint32) error {
	a, err := AddrsOf(uid)
	if err != nil {
		return err
	}
	ns, fresh, err := open(uid)
	if err != nil {
		return err
	}
	defer ns.Close()
	veth := netfw.Veth(uid)
	if fresh || !rtnl.LinkExists(veth, nil) || !rtnl.LinkExists(Iface, ns) {
		if err := errors.Join(rtnl.DeleteLink(veth, nil), rtnl.DeleteLink(Iface, ns)); err != nil {
			return fmt.Errorf("%s: %w", veth, err)
		}
		if err := rtnl.Veth(veth, Iface, ns); err != nil {
			return fmt.Errorf("%s: veth pair: %w", veth, err)
		}
	}
	any4, any6 := netip.PrefixFrom(netip.IPv4Unspecified(), 0), netip.PrefixFrom(netip.IPv6Unspecified(), 0)
	steps := []struct {
		what string
		do   func() error
	}{
		{"lo up", func() error { return rtnl.LinkUp("lo", ns) }},
		{"no router advertisement taken", func() error { return noRA(veth) }},
		{"the phone's IPv4 address", func() error { return rtnl.ReplaceAddr(veth, a.Phone4, 0, nil) }},
		// Without duplicate address detection an IPv6 address is usable
		// as soon as it is ready, not a second or more later; no other
		// address is on the link.
		{"the phone's IPv6 address", func() error { return rtnl.ReplaceAddr(veth, a.Phone6, unix.IFA_F_NODAD, nil) }},
		{"the phone's end up", func() error { return rtnl.LinkUp(veth, nil) }},
		{"the app's IPv4 address", func() error { return rtnl.ReplaceAddr(Iface, a.App4, 0, ns) }},
		{"the app's IPv6 address", func() error { return rtnl.ReplaceAddr(Iface, a.App6, unix.IFA_F_NODAD, ns) }},
		{"the app's end up", func() error { return rtnl.LinkUp(Iface, ns) }},
		{"the IPv4 route", func() error { return rtnl.ReplaceRoute(any4, a.Phone4.Addr(), Iface, ns) }},
		{"the IPv6 route", func() error { return rtnl.ReplaceRoute(any6, a.Phone6.Addr(), Iface, ns) }},
		{"the pair ready", func() error { return ready(veth, a, ns) }},
	}
	for _, s := range steps {
		if err := s.do(); err != nil {
			return fmt.Errorf("%s: %s: %w", veth, s.what, err)
		}
	}
	return nil
}

// Service is the phone's address for the apps in their namespaces
// (svc.ServiceAddr): its services for them listen there.
var Service = netip.MustParseAddr(svc.ServiceAddr)

// ServiceUp puts Service on a link of its own, svc.ServiceLink, a dummy
// (no network lies beyond it), made if it is missing, and takes it up; a
// Shell before this one's is taken as it is. Before it is up only the
// phone's firewall must guard it (netfw.ApplyService): the kernel takes
// a packet for a local address in through any link.
func ServiceUp() error {
	if !rtnl.LinkExists(svc.ServiceLink, nil) {
		if err := rtnl.NewLink(svc.ServiceLink, "dummy", nil); err != nil {
			return fmt.Errorf("%s: %w", svc.ServiceLink, err)
		}
	}
	if err := rtnl.ReplaceAddr(svc.ServiceLink, netip.PrefixFrom(Service, 32), 0, nil); err != nil {
		return fmt.Errorf("%s: %s: %w", svc.ServiceLink, Service, err)
	}
	if err := rtnl.LinkUp(svc.ServiceLink, nil); err != nil {
		return fmt.Errorf("%s up: %w", svc.ServiceLink, err)
	}
	return nil
}

// noRA has the phone take no router advertisement in through its end of
// a pair, whatever links made later start with while it forwards
// (netfw.Forwarding): an app's namespace is no router of the phone's.
func noRA(veth string) error {
	return os.WriteFile(filepath.Join("/proc/sys/net/ipv6/conf", veth, "accept_ra"), []byte("0"), 0o644)
}

// ready waits until the kernel is done taking the pair up, so that what
// the app sends at once gets through. Until both ends are running
// (rtnl.LinkRunning) the phone's end sends nothing, not even the answer to
// the app's first ARP request; until each end has joined its IPv6
// address's solicited-node group (the kernel joins a moment after the
// address comes, nodad or not) it takes in no neighbour solicitation for
// the address. Either way the app's packets wait a second for its next try.
func ready(veth string, a Addrs, ns *os.File) error {
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		phone, err := linkReady(veth, a.Phone6.Addr(), nil)
		if err != nil {
			return err
		}
		app, err := linkReady(Iface, a.App6.Addr(), ns)
		if err != nil {
			return err
		}
		if phone && app {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("the kernel has not taken it up")
		}
	}
}

// linkReady: the interface name in ns is running and takes in neighbour
// solicitations for addr.
func linkReady(name string, addr netip.Addr, ns *os.File) (bool, error) {
	if up, err := rtnl.LinkRunning(name, ns); err != nil || !up {
		return false, err
	}
	groups, err := rtnl.Groups6(name, ns)
	return slices.Contains(groups, solicitedNode(addr)), err
}

// solicitedNode is addr's solicited-node multicast group (RFC 4291
// §2.7.1): ff02::1:ff00:0/104 with addr's last 24 bits.
func solicitedNode(addr netip.Addr) netip.Addr {
	b := addr.As16()
	return netip.AddrFrom16([16]byte{0: 0xff, 1: 0x02, 11: 0x01, 12: 0xff, 13: b[13], 14: b[14], 15: b[15]})
}

// open opens uid's namespace; fresh: made now, its file holding none.
func open(uid uint32) (ns *os.File, fresh bool, err error) {
	path := Path(uid)
	ns, err = openNS(path)
	switch {
	case err == nil:
		return ns, false, nil
	case !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errNotNS):
		return nil, false, err
	}
	if ns, err = rtnl.Netns(); err != nil {
		return nil, false, err
	}
	if err := bind(ns, path); err != nil {
		ns.Close()
		return nil, false, err
	}
	return ns, true, nil
}

var errNotNS = errors.New("no namespace mounted")

// openNS opens the namespace mounted at path.
func openNS(path string) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	var st unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &st); err != nil || st.Type != unix.NSFS_MAGIC {
		f.Close()
		return nil, fmt.Errorf("%s: %w", path, errNotNS)
	}
	return f, nil
}

// bind mounts the namespace on its file at path, which keeps it when no
// process is in it; a file a bind cut short left is taken again.
func bind(ns *os.File, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o400)
	if err != nil {
		return err
	}
	f.Close()
	if err := unix.Mount(fmt.Sprintf("/proc/self/fd/%d", ns.Fd()), path, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("mounting the namespace on %s: %w", path, err)
	}
	return nil
}

// List gives the uids whose namespaces Dir keeps, in order.
func List() ([]uint32, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []uint32
	for _, e := range ents {
		uid, err := strconv.ParseUint(e.Name(), 10, 32)
		if err != nil {
			continue
		}
		if f, err := openNS(filepath.Join(dir, e.Name())); err == nil {
			f.Close()
			out = append(out, uint32(uid))
		}
	}
	slices.Sort(out)
	return out, nil
}

// Remove removes uid's namespace: its veth pair, then its file. What else
// holds the namespace (a process still in it, an open file) keeps it, and
// would keep the pair with it, until it lets go: the pair goes now.
func Remove(uid uint32) error {
	err := rtnl.DeleteLink(netfw.Veth(uid), nil)
	path := Path(uid)
	if uerr := unix.Unmount(path, unix.MNT_DETACH); uerr != nil && !errors.Is(uerr, unix.EINVAL) && !errors.Is(uerr, unix.ENOENT) {
		err = errors.Join(err, fmt.Errorf("unmounting %s: %w", path, uerr))
	}
	if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
		err = errors.Join(err, rerr)
	}
	return err
}
