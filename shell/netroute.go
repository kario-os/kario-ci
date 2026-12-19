package shell

import (
	"encoding/binary"
	"net"
	"slices"
	"syscall"

	"golang.org/x/sys/unix"
)

// Whether a phone with neither Wi-Fi nor a mobile data connection as the
// radios report them, or on mobile data with the app's blocked, still has
// a way out for the app (netOffline): traffic may go another way (USB
// networking to a computer on a developer phone, a USB Ethernet adapter,
// a VPN with a default route of its own) or mobile data may work before
// telephonyd says connected. The kernel's routing tables say which: a
// usable default route, in any table, on a link but loopback. A wrong
// "online" costs the app its request's timeout, a wrong "offline" a
// network that works, so what cannot be read or told counts as a way out.

// netRoutes is where the kernel's usable default routes leave by: a link
// of the modem's (telephonyd's data interfaces), any other.
type netRoutes struct {
	Mobile, Other bool
}

// routeLook is the look at the kernel's default routes, made off the loop
// (lookNetwork, netAppsCheck); nil where the radios are simulated, whose
// machine's routes say nothing of them.
func (c *Core) routeLook() func() netRoutes {
	if c.simulatedPhone() {
		return nil
	}
	read := c.radios.netApps.readRoutes
	if read == nil {
		read = kernelDefaultRoutes
	}
	var mobile []string
	if c.tel != nil {
		mobile = slices.Clone(c.tel.DataIfaces)
	}
	return func() netRoutes {
		links, err := read()
		if err != nil {
			c.log.Printf("net: the kernel's routes not read, taken to have a way out: %v", err)
			return netRoutes{Other: true}
		}
		var r netRoutes
		for _, l := range links {
			if l != "" && slices.Contains(mobile, l) {
				r.Mobile = true
			} else {
				r.Other = true
			}
		}
		return r
	}
}

// kernelDefaultRoutes asks the kernel (rtnetlink) for its routes, every
// table's, and gives the links its usable default routes leave by.
func kernelDefaultRoutes() ([]string, error) {
	rib, err := syscall.NetlinkRIB(syscall.RTM_GETROUTE, syscall.AF_UNSPEC)
	if err != nil {
		return nil, err
	}
	msgs, err := syscall.ParseNetlinkMessage(rib)
	if err != nil {
		return nil, err
	}
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	links := map[int]net.Interface{}
	for _, i := range ifs {
		links[i.Index] = i
	}
	return defaultRouteLinks(msgs, links), nil
}

// defaultRouteLinks are the links of msgs' usable default routes: unicast
// to any address, the next hop not dead and its link with carrier, the
// link not loopback; "" for a link not in links or not said (a nexthop
// object's route).
func defaultRouteLinks(msgs []syscall.NetlinkMessage, links map[int]net.Interface) []string {
	var out []string
	const down = unix.RTNH_F_DEAD | unix.RTNH_F_LINKDOWN
	hop := func(index uint32, flags uint32) {
		if flags&down != 0 {
			return
		}
		switch l, ok := links[int(index)]; {
		case !ok:
			out = append(out, "")
		case l.Flags&net.FlagLoopback == 0:
			out = append(out, l.Name)
		}
	}
	for i := range msgs {
		m := &msgs[i]
		if m.Header.Type != syscall.RTM_NEWROUTE || len(m.Data) < syscall.SizeofRtMsg {
			continue
		}
		dstLen, kind, flags := m.Data[1], m.Data[7], binary.NativeEndian.Uint32(m.Data[8:12])
		if dstLen != 0 || kind != syscall.RTN_UNICAST {
			continue
		}
		attrs, err := syscall.ParseNetlinkRouteAttr(m)
		if err != nil {
			out = append(out, "")
			continue
		}
		var oif, multipath []byte
		for _, a := range attrs {
			switch a.Attr.Type {
			case syscall.RTA_OIF:
				oif = a.Value
			case unix.RTA_MULTIPATH:
				multipath = a.Value
			}
		}
		switch {
		case len(oif) >= 4:
			hop(binary.NativeEndian.Uint32(oif), flags)
		case multipath != nil:
			// rtnexthop: length (2), flags (1), hops (1), ifindex (4), its
			// attributes; each aligned to 4.
			for b := multipath; len(b) >= unix.SizeofRtNexthop; {
				n := int(binary.NativeEndian.Uint16(b))
				if n < unix.SizeofRtNexthop || n > len(b) {
					break
				}
				hop(binary.NativeEndian.Uint32(b[4:8]), uint32(b[2]))
				b = b[min((n+3)&^3, len(b)):]
			}
		case flags&down == 0:
			out = append(out, "")
		}
	}
	return out
}
