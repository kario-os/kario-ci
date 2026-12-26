package vpn

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"time"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/rtnl"
)

// What the Shell asks the kernel itself: networkd says whether the tunnel
// is configured, the kernel's WireGuard (generic netlink) when the last
// handshake was and what went through; rtnetlink (package rtnl) which link
// a packet to the endpoint leaves by, and removes the links and rules a
// tunnel leaves behind (networkd does not remove a netdev whose file is
// gone).

// Stats is a tunnel as its WireGuard device reports it.
type Stats struct {
	// Handshake: the latest with any peer, zero before the first.
	Handshake time.Time
	Rx, Tx    uint64
	Peers     int
}

// wgFamily is the generic netlink family of the kernel's WireGuard; an
// error when the kernel has none.
func wgFamily(c *netlink.Conn) (uint16, error) {
	ae := netlink.NewAttributeEncoder()
	ae.String(unix.CTRL_ATTR_FAMILY_NAME, unix.WG_GENL_NAME)
	attrs, err := ae.Encode()
	if err != nil {
		return 0, err
	}
	msgs, err := c.Execute(netlink.Message{Header: netlink.Header{Type: unix.GENL_ID_CTRL, Flags: netlink.Request},
		Data: append([]byte{unix.CTRL_CMD_GETFAMILY, 1, 0, 0}, attrs...)})
	if err != nil {
		return 0, fmt.Errorf("the kernel has no WireGuard: %w", err)
	}
	for _, m := range msgs {
		if len(m.Data) < 4 {
			continue
		}
		ad, err := netlink.NewAttributeDecoder(m.Data[4:])
		if err != nil {
			return 0, err
		}
		for ad.Next() {
			if ad.Type() == unix.CTRL_ATTR_FAMILY_ID {
				return ad.Uint16(), nil
			}
		}
	}
	return 0, errors.New("the kernel has no WireGuard")
}

// HasWireGuard: the kernel has WireGuard (built in, or its module loaded).
func HasWireGuard() bool {
	c, err := rtnl.Dial(unix.NETLINK_GENERIC, nil)
	if err != nil {
		return false
	}
	defer c.Close()
	_, err = wgFamily(c)
	return err == nil
}

// DeviceStats asks the kernel's WireGuard about iface in the network
// namespace ns (nil: the Shell's).
func DeviceStats(iface string, ns *os.File) (Stats, error) {
	c, err := rtnl.Dial(unix.NETLINK_GENERIC, ns)
	if err != nil {
		return Stats{}, err
	}
	defer c.Close()
	fam, err := wgFamily(c)
	if err != nil {
		return Stats{}, err
	}
	ae := netlink.NewAttributeEncoder()
	ae.String(unix.WGDEVICE_A_IFNAME, iface)
	attrs, err := ae.Encode()
	if err != nil {
		return Stats{}, err
	}
	msgs, err := c.Execute(netlink.Message{Header: netlink.Header{Type: netlink.HeaderType(fam), Flags: netlink.Request | netlink.Dump},
		Data: append([]byte{unix.WG_CMD_GET_DEVICE, 1, 0, 0}, attrs...)})
	if err != nil {
		return Stats{}, err
	}
	var datas [][]byte
	for _, m := range msgs {
		datas = append(datas, m.Data)
	}
	return parseDevice(datas)
}

// parseDevice reads WG_CMD_GET_DEVICE's answer (one or more messages, each
// a genetlink header and attributes; the peers may be spread over them).
func parseDevice(msgs [][]byte) (Stats, error) {
	var st Stats
	for _, data := range msgs {
		if len(data) < 4 {
			return st, errors.New("short WireGuard message")
		}
		ad, err := netlink.NewAttributeDecoder(data[4:])
		if err != nil {
			return st, err
		}
		for ad.Next() {
			if ad.Type() != unix.WGDEVICE_A_PEERS {
				continue
			}
			ad.Nested(func(peers *netlink.AttributeDecoder) error {
				for peers.Next() {
					st.Peers++
					peers.Nested(func(p *netlink.AttributeDecoder) error {
						for p.Next() {
							switch p.Type() {
							case unix.WGPEER_A_LAST_HANDSHAKE_TIME:
								b := p.Bytes()
								if len(b) != 16 {
									return errors.New("bad handshake time")
								}
								sec, nsec := int64(binary.NativeEndian.Uint64(b)), int64(binary.NativeEndian.Uint64(b[8:]))
								if t := time.Unix(sec, nsec); (sec != 0 || nsec != 0) && t.After(st.Handshake) {
									st.Handshake = t
								}
							case unix.WGPEER_A_RX_BYTES:
								st.Rx += p.Uint64()
							case unix.WGPEER_A_TX_BYTES:
								st.Tx += p.Uint64()
							}
						}
						return nil
					})
				}
				return nil
			})
		}
		if err := ad.Err(); err != nil {
			return st, err
		}
	}
	return st, nil
}

// SetDevice configures a WireGuard device (the selftest's peer): its key
// and port, and the one peer it takes, with that peer's addresses.
func SetDevice(iface string, ns *os.File, private Key, port int, peer Key, allowed []netip.Prefix) error {
	c, err := rtnl.Dial(unix.NETLINK_GENERIC, ns)
	if err != nil {
		return err
	}
	defer c.Close()
	fam, err := wgFamily(c)
	if err != nil {
		return err
	}
	ae := netlink.NewAttributeEncoder()
	ae.String(unix.WGDEVICE_A_IFNAME, iface)
	ae.Bytes(unix.WGDEVICE_A_PRIVATE_KEY, private[:])
	ae.Uint16(unix.WGDEVICE_A_LISTEN_PORT, uint16(port))
	ae.Uint32(unix.WGDEVICE_A_FLAGS, unix.WGDEVICE_F_REPLACE_PEERS)
	ae.Nested(unix.WGDEVICE_A_PEERS, func(peers *netlink.AttributeEncoder) error {
		peers.Nested(0, func(p *netlink.AttributeEncoder) error {
			p.Bytes(unix.WGPEER_A_PUBLIC_KEY, peer[:])
			p.Uint32(unix.WGPEER_A_FLAGS, unix.WGPEER_F_REPLACE_ALLOWEDIPS)
			p.Nested(unix.WGPEER_A_ALLOWEDIPS, func(ips *netlink.AttributeEncoder) error {
				for i, a := range allowed {
					ips.Nested(uint16(i), func(ip *netlink.AttributeEncoder) error {
						fam := uint16(unix.AF_INET)
						if a.Addr().Is6() {
							fam = unix.AF_INET6
						}
						ip.Uint16(unix.WGALLOWEDIP_A_FAMILY, fam)
						ip.Bytes(unix.WGALLOWEDIP_A_IPADDR, a.Addr().AsSlice())
						ip.Uint8(unix.WGALLOWEDIP_A_CIDR_MASK, uint8(a.Bits()))
						return nil
					})
				}
				return nil
			})
			return nil
		})
		return nil
	})
	attrs, err := ae.Encode()
	if err != nil {
		return err
	}
	_, err = c.Execute(netlink.Message{Header: netlink.Header{Type: netlink.HeaderType(fam), Flags: netlink.Request | netlink.Acknowledge},
		Data: append([]byte{unix.WG_CMD_SET_DEVICE, 1, 0, 0}, attrs...)})
	return err
}
