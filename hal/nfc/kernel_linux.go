package nfc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"
)

// genlConn is where genlNFC sends its requests: the subsystem's generic
// netlink socket (phone-nfcnetlink's), or the relay to it (nfcd's).
type genlConn interface {
	Execute(netlink.Message) ([]netlink.Message, error)
	Close() error
}

// genlEvents is where the family's events group's messages come from.
type genlEvents interface {
	Receive() ([]netlink.Message, error)
	Close() error
}

// genlNFC is the subsystem over its generic netlink family, with the
// family's events multicast group on a second socket.
type genlNFC struct {
	c     genlConn
	mcast genlEvents
	// link opens a raw socket to a target.
	link   func(dev, target, protocol uint32) (kernelLink, error)
	family uint16
	group  uint32
	ev     chan kernelEvent
	sysfs  string
}

// dialGenl opens the subsystem's two generic netlink sockets. It takes
// the initial network namespace, where alone the family and AF_NFC are;
// the commands that change the device ask CAP_NET_ADMIN of the task that
// sends them (phone-nfcnetlink).
func dialGenl() (*genlNFC, error) {
	c, err := netlink.Dial(unix.NETLINK_GENERIC, nil)
	if err != nil {
		return nil, err
	}
	family, group, err := nfcFamily(c)
	if err != nil {
		c.Close()
		return nil, err
	}
	m, err := netlink.Dial(unix.NETLINK_GENERIC, nil)
	if err == nil {
		if err = m.JoinGroup(group); err != nil {
			m.Close()
		}
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	g := newGenlNFC(c, m, family, "/sys/class/nfc", func(dev, target, protocol uint32) (kernelLink, error) {
		f, err := openRaw(dev, target, protocol)
		if err != nil {
			return nil, err
		}
		return newRawLink(f), nil
	})
	g.group = group
	return g, nil
}

func newGenlNFC(c genlConn, mcast genlEvents, family uint16, sysfs string, link func(dev, target, protocol uint32) (kernelLink, error)) *genlNFC {
	g := &genlNFC{c: c, mcast: mcast, link: link, family: family, ev: make(chan kernelEvent, 16), sysfs: sysfs}
	go g.listen()
	return g
}

// nfcFamily is the id of the "nfc" family and of its "events" group; an
// error before the subsystem's module is loaded.
func nfcFamily(c genlConn) (uint16, uint32, error) {
	ae := netlink.NewAttributeEncoder()
	ae.String(unix.CTRL_ATTR_FAMILY_NAME, unix.NFC_GENL_NAME)
	attrs, err := ae.Encode()
	if err != nil {
		return 0, 0, err
	}
	msgs, err := c.Execute(netlink.Message{Header: netlink.Header{Type: unix.GENL_ID_CTRL, Flags: netlink.Request},
		Data: append([]byte{unix.CTRL_CMD_GETFAMILY, 1, 0, 0}, attrs...)})
	if err != nil {
		return 0, 0, fmt.Errorf("the kernel has no NFC subsystem: %w", err)
	}
	var family uint16
	var group uint32
	for _, m := range msgs {
		if len(m.Data) < 4 {
			continue
		}
		ad, err := netlink.NewAttributeDecoder(m.Data[4:])
		if err != nil {
			return 0, 0, err
		}
		for ad.Next() {
			switch ad.Type() {
			case unix.CTRL_ATTR_FAMILY_ID:
				family = ad.Uint16()
			case unix.CTRL_ATTR_MCAST_GROUPS:
				ad.Nested(func(groups *netlink.AttributeDecoder) error {
					for groups.Next() {
						groups.Nested(func(g *netlink.AttributeDecoder) error {
							var name string
							var id uint32
							for g.Next() {
								switch g.Type() {
								case unix.CTRL_ATTR_MCAST_GRP_NAME:
									name = g.String()
								case unix.CTRL_ATTR_MCAST_GRP_ID:
									id = g.Uint32()
								}
							}
							if name == unix.NFC_GENL_MCAST_EVENT_NAME {
								group = id
							}
							return nil
						})
					}
					return nil
				})
			}
		}
		if err := ad.Err(); err != nil {
			return 0, 0, err
		}
	}
	if family == 0 || group == 0 {
		return 0, 0, errors.New("the kernel's nfc family has no events group")
	}
	return family, group, nil
}

func (g *genlNFC) request(cmd uint8, flags netlink.HeaderFlags, attrs func(*netlink.AttributeEncoder)) ([]netlink.Message, error) {
	ae := netlink.NewAttributeEncoder()
	if attrs != nil {
		attrs(ae)
	}
	b, err := ae.Encode()
	if err != nil {
		return nil, err
	}
	return g.c.Execute(netlink.Message{Header: netlink.Header{Type: netlink.HeaderType(g.family), Flags: netlink.Request | flags},
		Data: append([]byte{cmd, unix.NFC_GENL_VERSION, 0, 0}, b...)})
}

func devAttr(dev uint32) func(*netlink.AttributeEncoder) {
	return func(ae *netlink.AttributeEncoder) { ae.Uint32(unix.NFC_ATTR_DEVICE_INDEX, dev) }
}

// decode runs fn on each attribute of each message.
func decode(msgs []netlink.Message, fn func(*netlink.AttributeDecoder)) error {
	for _, m := range msgs {
		if len(m.Data) < 4 {
			continue
		}
		ad, err := netlink.NewAttributeDecoder(m.Data[4:])
		if err != nil {
			return err
		}
		fn(ad)
		if err := ad.Err(); err != nil {
			return err
		}
	}
	return nil
}

func (g *genlNFC) devices() ([]kernelDevice, error) {
	msgs, err := g.request(unix.NFC_CMD_GET_DEVICE, netlink.Dump, nil)
	if err != nil {
		return nil, err
	}
	var out []kernelDevice
	err = decode(msgs, func(ad *netlink.AttributeDecoder) {
		var d kernelDevice
		for ad.Next() {
			switch ad.Type() {
			case unix.NFC_ATTR_DEVICE_INDEX:
				d.Index = ad.Uint32()
			case unix.NFC_ATTR_DEVICE_NAME:
				d.Name = ad.String()
			case unix.NFC_ATTR_PROTOCOLS:
				d.Protocols = ad.Uint32()
			case unix.NFC_ATTR_DEVICE_POWERED:
				d.Powered = ad.Uint8() != 0
			}
		}
		if l, err := os.Readlink(filepath.Join(g.sysfs, d.Name, "device", "driver")); err == nil {
			d.Driver = filepath.Base(l)
		}
		out = append(out, d)
	})
	return out, err
}

func (g *genlNFC) up(dev uint32) error {
	_, err := g.request(unix.NFC_CMD_DEV_UP, netlink.Acknowledge, devAttr(dev))
	if errors.Is(err, unix.EALREADY) {
		return nil
	}
	return err
}

// startPoll: a poll left running (EBUSY) is stopped and started again.
func (g *genlNFC) startPoll(dev, protocols uint32) error {
	start := func() error {
		_, err := g.request(unix.NFC_CMD_START_POLL, netlink.Acknowledge, func(ae *netlink.AttributeEncoder) {
			ae.Uint32(unix.NFC_ATTR_DEVICE_INDEX, dev)
			ae.Uint32(unix.NFC_ATTR_IM_PROTOCOLS, protocols)
		})
		return err
	}
	err := start()
	if errors.Is(err, unix.EBUSY) {
		_ = g.stopPoll(dev)
		err = start()
	}
	return err
}

func (g *genlNFC) stopPoll(dev uint32) error {
	_, err := g.request(unix.NFC_CMD_STOP_POLL, netlink.Acknowledge, devAttr(dev))
	return err
}

func (g *genlNFC) targets(dev uint32) ([]kernelTarget, error) {
	msgs, err := g.request(unix.NFC_CMD_GET_TARGET, netlink.Dump, devAttr(dev))
	if err != nil {
		return nil, err
	}
	var out []kernelTarget
	err = decode(msgs, func(ad *netlink.AttributeDecoder) {
		var t kernelTarget
		for ad.Next() {
			switch ad.Type() {
			case unix.NFC_ATTR_TARGET_INDEX:
				t.Index = ad.Uint32()
			case unix.NFC_ATTR_PROTOCOLS:
				t.Protocols = ad.Uint32()
			case unix.NFC_ATTR_TARGET_SENS_RES:
				t.SensRes = ad.Uint16()
			case unix.NFC_ATTR_TARGET_SEL_RES:
				t.SelRes = ad.Uint8()
			case unix.NFC_ATTR_TARGET_NFCID1:
				t.NFCID1 = ad.Bytes()
			case unix.NFC_ATTR_TARGET_SENSB_RES:
				t.SensBRes = ad.Bytes()
			}
		}
		out = append(out, t)
	})
	return out, err
}

func (g *genlNFC) deactivate(dev, target uint32) error {
	_, err := g.request(unix.NFC_CMD_DEACTIVATE_TARGET, netlink.Acknowledge, func(ae *netlink.AttributeEncoder) {
		ae.Uint32(unix.NFC_ATTR_DEVICE_INDEX, dev)
		ae.Uint32(unix.NFC_ATTR_TARGET_INDEX, target)
	})
	return err
}

func (g *genlNFC) events() <-chan kernelEvent { return g.ev }

func (g *genlNFC) listen() {
	defer close(g.ev)
	for {
		msgs, err := g.mcast.Receive()
		if err != nil {
			return
		}
		for _, m := range msgs {
			if len(m.Data) < 4 {
				continue
			}
			var e kernelEvent
			switch m.Data[0] {
			case unix.NFC_EVENT_TARGETS_FOUND:
				e.Type = kernelTargetsFound
			case unix.NFC_EVENT_TARGET_LOST:
				e.Type = kernelTargetLost
			case unix.NFC_EVENT_DEVICE_REMOVED:
				e.Type = kernelDeviceRemoved
			default:
				continue
			}
			_ = decode([]netlink.Message{m}, func(ad *netlink.AttributeDecoder) {
				for ad.Next() {
					switch ad.Type() {
					case unix.NFC_ATTR_DEVICE_INDEX:
						e.Dev = ad.Uint32()
					case unix.NFC_ATTR_TARGET_INDEX:
						e.Target = ad.Uint32()
					}
				}
			})
			select {
			case g.ev <- e:
			default:
			}
		}
	}
}

func (g *genlNFC) close() error {
	g.mcast.Close()
	return g.c.Close()
}

func (g *genlNFC) connect(dev, target, protocol uint32) (kernelLink, error) {
	return g.link(dev, target, protocol)
}

// openRaw opens an AF_NFC raw socket (SOCK_SEQPACKET, which asks for no
// capability) to a target and connects it, which activates the target.
func openRaw(dev, target, protocol uint32) (*os.File, error) {
	fd, err := unix.Socket(unix.AF_NFC, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.NFC_SOCKPROTO_RAW)
	if err != nil {
		return nil, fmt.Errorf("AF_NFC socket: %w", err)
	}
	if err := unix.Connect(fd, &unix.SockaddrNFC{DeviceIdx: dev, TargetIdx: target, NFCProtocol: protocol}); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("AF_NFC connect to target %d: %w", target, err)
	}
	return os.NewFile(uintptr(fd), "nfc-raw"), nil
}

// rawLink is an AF_NFC raw socket (or, in tests, one end of a socket
// pair): a frame per packet each way, what comes back after a one-byte
// header.
type rawLink struct{ f *os.File }

func newRawLink(f *os.File) *rawLink { return &rawLink{f: f} }

// rawMax bounds a frame read: an ISO-DEP response of 256 bytes, its
// status word and the header.
const rawMax = 1 + 258

func (l *rawLink) transceive(frame []byte, timeout time.Duration) ([]byte, error) {
	if _, err := l.f.Write(frame); err != nil {
		return nil, err
	}
	if err := l.f.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}
	buf := make([]byte, rawMax)
	n, err := l.f.Read(buf)
	switch {
	case err != nil:
		return nil, err
	case n < 1 || buf[0] != 0:
		return nil, fmt.Errorf("nfc raw socket: a frame of %d bytes, header %X", n, buf[:min(n, 1)])
	}
	return clip(buf[1:n]), nil
}

func (l *rawLink) close() error { return l.f.Close() }
