package nfc

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mdlayher/netlink"
	"github.com/mdlayher/netlink/nlenc"
	"github.com/mdlayher/netlink/nltest"
	"golang.org/x/sys/unix"
)

// recordGenl keeps each request genlNFC makes as the relay's packet.
type recordGenl struct{ pkts [][]byte }

func (r *recordGenl) Execute(m netlink.Message) ([]netlink.Message, error) {
	r.pkts = append(r.pkts, relayPacket(m.Header.Type, m.Header.Flags, uint32(len(r.pkts)+1), m.Data))
	return nil, nil
}

func (r *recordGenl) Close() error { return nil }

func nfcPacket(flags netlink.HeaderFlags, cmd uint8, attrs func(*netlink.AttributeEncoder)) []byte {
	return relayPacket(0x1F, netlink.Request|flags, 1, relayGenl(cmd, unix.NFC_GENL_VERSION, attrs))
}

func dev2(ae *netlink.AttributeEncoder) { ae.Uint32(unix.NFC_ATTR_DEVICE_INDEX, 2) }

func noAttrs(*netlink.AttributeEncoder) {}

// rawAttr is an attribute as is, padded with pad.
func rawAttr(typ uint16, v []byte, pad byte) []byte {
	b := make([]byte, 4, 4+len(v)+3)
	nlenc.PutUint16(b[:2], uint16(4+len(v)))
	nlenc.PutUint16(b[2:], typ)
	b = append(b, v...)
	for len(b)%4 != 0 {
		b = append(b, pad)
	}
	return b
}

func rawPacket(cmd uint8, attrs ...[]byte) []byte {
	return relayPacket(0x1F, netlink.Request|netlink.Acknowledge, 1, append([]byte{cmd, unix.NFC_GENL_VERSION, 0, 0}, slices.Concat(attrs...)...))
}

// Every request phone-nfcd's side makes passes the helper's check, and
// nothing else: another family's, nlctrl's but GETFAMILY for "nfc", the
// nfc family's commands nfcd does not send (the device's power down, its
// firmware, peer to peer, the secure elements, the vendor's), other flags
// or attributes, a poll for peer to peer or as a target, and what is not
// one well-formed message.
func TestCheckRequest(t *testing.T) {
	rec := &recordGenl{}
	nfcFamily(rec)
	g := &genlNFC{c: rec, family: 0x1F}
	g.devices()
	g.up(2)
	g.startPoll(2, kernelPoll)
	g.stopPoll(2)
	g.targets(2)
	g.deactivate(2, 5)
	for _, p := range []uint32{kernelProtoJewel, kernelProtoMIFARE, kernelProtoFeliCa, kernelProtoISO14443,
		kernelProtoISO14443B, kernelProtoISO15693} {
		m := activateRequest(0x1F, 2, 5, p)
		rec.pkts = append(rec.pkts, relayPacket(m.Header.Type, m.Header.Flags, 9, m.Data))
	}
	if len(rec.pkts) != 13 {
		t.Fatalf("%d requests", len(rec.pkts))
	}
	for i, p := range rec.pkts {
		if _, err := checkRequest(p, 0x1F); err != nil {
			t.Errorf("genlNFC's request %d (%X): %v", i, p, err)
		}
	}
	req, err := checkRequest(rec.pkts[3], 0x1F)
	if err != nil || req.cmd != unix.NFC_CMD_START_POLL || !slices.Equal(req.args, []uint32{2, kernelPoll}) || req.seq != 4 {
		t.Errorf("the poll: %+v %v", req, err)
	}

	good := nfcPacket(netlink.Acknowledge, unix.NFC_CMD_STOP_POLL, dev2)
	lying := slices.Clone(good)
	nlenc.PutUint32(lying[:4], uint32(len(good)+4))
	seq0 := slices.Clone(good)
	nlenc.PutUint32(seq0[8:12], 0)
	reserved := slices.Clone(good)
	reserved[18] = 1
	version := slices.Clone(good)
	version[17] = 2
	getfamily := func(name string, flags netlink.HeaderFlags) []byte {
		return relayPacket(unix.GENL_ID_CTRL, flags, 1, relayGenl(unix.CTRL_CMD_GETFAMILY, 1, func(ae *netlink.AttributeEncoder) {
			ae.String(unix.CTRL_ATTR_FAMILY_NAME, name)
		}))
	}
	u32 := func(v uint32) []byte { return nlenc.Uint32Bytes(v) }
	for _, c := range []struct {
		name, want string
		pkt        []byte
	}{
		{"three bytes", "not one netlink message", []byte{1, 2, 3}},
		{"a length that lies", "not one netlink message", lying},
		{"unaligned", "not one netlink message", append(slices.Clone(good), 0)},
		{"two messages", "not one netlink message", append(slices.Clone(good), good...)},
		{"sequence 0", "sequence 0", seq0},
		{"no generic netlink header", "no generic netlink header", relayPacket(0x1F, netlink.Request|netlink.Acknowledge, 1, nil)},
		{"reserved not zero", "no generic netlink header", reserved},
		{"nl80211's family", "not nfc's", relayPacket(0x20, netlink.Request|netlink.Acknowledge, 1, good[16:])},
		{"a control message type", "not nfc's", relayPacket(netlink.Noop, netlink.Request, 1, good[16:])},
		{"GETFAMILY for nl80211", "GETFAMILY", getfamily("nl80211", netlink.Request)},
		{"GETFAMILY for nfc, a dump", "GETFAMILY", getfamily("nfc", netlink.Request|netlink.Dump)},
		{"GETFAMILY by id", "GETFAMILY", relayPacket(unix.GENL_ID_CTRL, netlink.Request, 1, relayGenl(unix.CTRL_CMD_GETFAMILY, 1, func(ae *netlink.AttributeEncoder) {
			ae.Uint16(unix.CTRL_ATTR_FAMILY_ID, 0x1F)
		}))},
		{"GETFAMILY, two attributes", "GETFAMILY", relayPacket(unix.GENL_ID_CTRL, netlink.Request, 1, relayGenl(unix.CTRL_CMD_GETFAMILY, 1, func(ae *netlink.AttributeEncoder) {
			ae.String(unix.CTRL_ATTR_FAMILY_NAME, "nfc")
			ae.Uint16(unix.CTRL_ATTR_FAMILY_ID, 0x1F)
		}))},
		{"GETPOLICY", "GETFAMILY", relayPacket(unix.GENL_ID_CTRL, netlink.Request|netlink.Dump, 1, relayGenl(unix.CTRL_CMD_GETPOLICY, 1, func(ae *netlink.AttributeEncoder) {
			ae.String(unix.CTRL_ATTR_FAMILY_NAME, "nfc")
		}))},
		{"DEV_DOWN", "not one nfcd sends", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_DEV_DOWN, dev2)},
		{"DEP_LINK_UP", "not one nfcd sends", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_DEP_LINK_UP, dev2)},
		{"LLC_SET_PARAMS", "not one nfcd sends", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_LLC_SET_PARAMS, dev2)},
		{"LLC_GET_PARAMS", "not one nfcd sends", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_LLC_GET_PARAMS, dev2)},
		{"FW_DOWNLOAD", "not one nfcd sends", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_FW_DOWNLOAD, dev2)},
		{"ENABLE_SE", "not one nfcd sends", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_ENABLE_SE, dev2)},
		{"DISABLE_SE", "not one nfcd sends", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_DISABLE_SE, dev2)},
		{"GET_SE", "not one nfcd sends", nfcPacket(netlink.Dump, unix.NFC_CMD_GET_SE, noAttrs)},
		{"SE_IO", "not one nfcd sends", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_SE_IO, dev2)},
		{"VENDOR", "not one nfcd sends", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_VENDOR, dev2)},
		{"another version", "version 2", version},
		{"GET_DEVICE, not a dump", "flags", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_GET_DEVICE, noAttrs)},
		{"DEV_UP, a dump", "flags", nfcPacket(netlink.Dump, unix.NFC_CMD_DEV_UP, dev2)},
		{"DEV_UP, no acknowledgement", "flags", nfcPacket(0, unix.NFC_CMD_DEV_UP, dev2)},
		{"DEV_UP, an echo", "flags", nfcPacket(netlink.Acknowledge|netlink.Echo, unix.NFC_CMD_DEV_UP, dev2)},
		{"DEV_UP, no device", "attributes", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_DEV_UP, noAttrs)},
		{"DEV_UP, a target too", "attributes", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_DEV_UP, func(ae *netlink.AttributeEncoder) {
			dev2(ae)
			ae.Uint32(unix.NFC_ATTR_TARGET_INDEX, 5)
		})},
		{"DEV_UP, another attribute", "missing", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_DEV_UP, func(ae *netlink.AttributeEncoder) {
			ae.Uint32(unix.NFC_ATTR_TARGET_INDEX, 2)
		})},
		{"DEV_UP, the device a u8", "not a u32", rawPacket(unix.NFC_CMD_DEV_UP, rawAttr(unix.NFC_ATTR_DEVICE_INDEX, []byte{2}, 0))},
		{"DEV_UP, the device twice", "twice", rawPacket(unix.NFC_CMD_DEV_UP, rawAttr(unix.NFC_ATTR_DEVICE_INDEX, u32(2), 0), rawAttr(unix.NFC_ATTR_DEVICE_INDEX, u32(3), 0))},
		{"DEV_UP, nested", "nested", rawPacket(unix.NFC_CMD_DEV_UP, rawAttr(unix.NFC_ATTR_DEVICE_INDEX|unix.NLA_F_NESTED, u32(2), 0))},
		{"DEV_UP, network byte order", "network byte order", rawPacket(unix.NFC_CMD_DEV_UP, rawAttr(unix.NFC_ATTR_DEVICE_INDEX|unix.NLA_F_NET_BYTEORDER, u32(2), 0))},
		{"DEV_UP, padding not zero", "padding", rawPacket(unix.NFC_CMD_DEV_UP, rawAttr(unix.NFC_ATTR_DEVICE_INDEX, []byte{2}, 0xFF))},
		{"DEV_UP, an attribute cut", "length", rawPacket(unix.NFC_CMD_DEV_UP, []byte{0x10, 0, 1, 0})},
		{"DEV_UP, an attribute of length 2", "length", rawPacket(unix.NFC_CMD_DEV_UP, []byte{2, 0, 1, 0})},
		{"a poll for peer to peer", "not the tags'", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_START_POLL, func(ae *netlink.AttributeEncoder) {
			dev2(ae)
			ae.Uint32(unix.NFC_ATTR_IM_PROTOCOLS, kernelPoll|1<<unix.NFC_PROTO_NFC_DEP)
		})},
		{"a poll for nothing", "not the tags'", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_START_POLL, func(ae *netlink.AttributeEncoder) {
			dev2(ae)
			ae.Uint32(unix.NFC_ATTR_IM_PROTOCOLS, 0)
		})},
		{"a poll as a target", "attributes", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_START_POLL, func(ae *netlink.AttributeEncoder) {
			dev2(ae)
			ae.Uint32(unix.NFC_ATTR_IM_PROTOCOLS, kernelPoll)
			ae.Uint32(unix.NFC_ATTR_TM_PROTOCOLS, 1<<unix.NFC_PROTO_NFC_DEP)
		})},
		{"a raw socket for peer to peer", "not a tag's", func() []byte {
			m := activateRequest(0x1F, 2, 5, unix.NFC_PROTO_NFC_DEP)
			return relayPacket(m.Header.Type, m.Header.Flags, 1, m.Data)
		}()},
		{"a raw socket for protocol 40", "not a tag's", func() []byte {
			m := activateRequest(0x1F, 2, 5, 40)
			return relayPacket(m.Header.Type, m.Header.Flags, 1, m.Data)
		}()},
	} {
		if _, err := checkRequest(c.pkt, 0x1F); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// relayFixture is phone-nfcnetlink's side on fakeGenl's family: a poll
// finds the NTAG at once (the events group says so), and target 5's raw
// socket answers as it.
type relayFixture struct {
	f      *fakeGenl
	events chan []byte
	once   sync.Once
	relay  *NetlinkRelay
	// raws: the raw sockets asked for (device, target, protocol).
	raws chan [3]uint32
}

func newRelayFixture(t *testing.T) *relayFixture {
	x := &relayFixture{f: &fakeGenl{t: t}, events: make(chan []byte, 8), raws: make(chan [3]uint32, 8)}
	mcast := nltest.Dial(func([]netlink.Message) ([]netlink.Message, error) {
		d, ok := <-x.events
		if !ok {
			return nil, errors.New("closed")
		}
		return []netlink.Message{{Header: netlink.Header{Type: 0x1F}, Data: d}}, nil
	})
	handle := func(req []netlink.Message) ([]netlink.Message, error) {
		out, err := x.f.handle(req)
		if req[0].Data[0] == unix.NFC_CMD_START_POLL && err == nil {
			x.events <- genlMsg(t, unix.NFC_EVENT_TARGETS_FOUND, dev2)
		}
		return out, err
	}
	g := newGenlNFC(nltest.Dial(handle), mcast, 0x1F, t.TempDir(), nil)
	g.group = 9
	x.relay = &NetlinkRelay{g: g, raw: x.raw}
	t.Cleanup(func() {
		x.endEvents()
		x.relay.Close()
	})
	return x
}

func (x *relayFixture) endEvents() { x.once.Do(func() { close(x.events) }) }

func (x *relayFixture) raw(dev, target, protocol uint32) (*os.File, error) {
	x.raws <- [3]uint32{dev, target, protocol}
	if target != 5 {
		return nil, unix.ENODEV
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	peer := os.NewFile(uintptr(fds[1]), "tag")
	go func() {
		defer peer.Close()
		tag := NewType2Tag(ntagUID, nil)
		buf := make([]byte, 64)
		for {
			n, err := peer.Read(buf)
			if err != nil || n == 0 {
				return
			}
			peer.Write(append([]byte{0}, tag.Answer(buf[:n])...))
		}
	}()
	return os.NewFile(uintptr(fds[0]), "raw"), nil
}

// listen serves the relay on a socket as systemd's instances do, a
// connection at a time, each handed over as a file.
func (x *relayFixture) listen(t *testing.T) (string, chan error) {
	sock := filepath.Join(t.TempDir(), "nfcnetlink.sock")
	l, err := net.ListenUnix("unixpacket", &net.UnixAddr{Name: sock, Net: "unixpacket"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	served := make(chan error, 8)
	go func() {
		for {
			c, err := l.AcceptUnix()
			if err != nil {
				return
			}
			f, err := c.File()
			c.Close()
			if err != nil {
				served <- err
				continue
			}
			served <- x.relay.Serve(f)
			f.Close()
		}
	}()
	return sock, served
}

func waitSent(t *testing.T, f *fakeGenl, cmd uint8) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if cmds, _ := f.sent(); slices.Contains(cmds, cmd) {
			return
		}
	}
	t.Fatalf("the kernel never got command %d", cmd)
}

// phone-nfcd's Kernel over the relay, the helper's side on the fake
// family: it finds the device, polls, reads the tag the events group
// announced, talks to it over the raw socket the helper opened and
// passed, lets it go when the kernel loses it, and ends when the device
// is removed; the helper's instance ends when nfcd hangs up.
func TestRelay(t *testing.T) {
	x := newRelayFixture(t)
	sock, served := x.listen(t)
	k, err := OpenKernelRelay(sock, "nfc0")
	if err != nil {
		t.Fatal(err)
	}
	if k.dev.Index != 2 || k.dev.Name != "nfc0" || !k.dev.Powered || k.dev.Protocols != 0x7E {
		t.Errorf("device %+v", k.dev)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tag, err := k.Read(ctx)
	if err != nil || !bytes.Equal(tag.UID, ntagUID) || tag.ATQA != [2]byte{0x44, 0} {
		t.Fatalf("%+v %v", tag, err)
	}
	if got := <-x.raws; got != [3]uint32{2, 5, kernelProtoMIFARE} {
		t.Errorf("raw socket for %v", got)
	}
	r, err := k.Exchange([]byte{0x30, 0})
	if err != nil || len(r) != 16 || !bytes.Equal(r[:3], ntagUID[:3]) {
		t.Fatalf("READ 0: %X %v", r, err)
	}
	x.events <- genlMsg(t, unix.NFC_EVENT_TARGET_LOST, func(ae *netlink.AttributeEncoder) {
		dev2(ae)
		ae.Uint32(unix.NFC_ATTR_TARGET_INDEX, 5)
	})
	waitSent(t, x.f, unix.NFC_CMD_DEACTIVATE_TARGET)
	if _, err := k.Exchange([]byte{0x30, 0}); !errors.Is(err, ErrLost) {
		t.Errorf("a tag lost: %v", err)
	}
	cmds, attrs := x.f.sent()
	if want := []uint8{unix.NFC_CMD_GET_DEVICE, unix.NFC_CMD_START_POLL, unix.NFC_CMD_GET_TARGET,
		unix.NFC_CMD_DEACTIVATE_TARGET}; !slices.Equal(cmds, want) {
		t.Errorf("the kernel got %v, want %v", cmds, want)
	}
	if a := attrs[1]; len(a) != 2 || !bytes.Equal(a[unix.NFC_ATTR_IM_PROTOCOLS], nlenc.Uint32Bytes(kernelPoll&0x7E)) {
		t.Errorf("poll attributes %v", a)
	}
	if a := attrs[3]; len(a) != 2 || !bytes.Equal(a[unix.NFC_ATTR_TARGET_INDEX], nlenc.Uint32Bytes(5)) {
		t.Errorf("deactivate attributes %v", a)
	}

	x.events <- genlMsg(t, unix.NFC_EVENT_DEVICE_REMOVED, dev2)
	select {
	case _, ok := <-k.Events():
		if ok {
			t.Error("an event")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the device's removal did not end the controller")
	}
	k.Close()
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("the helper: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the helper did not see nfcd hang up")
	}
}

// The kernel's error numbers come back as they are (a device already up,
// a poll left running, no such target); what the helper would refuse
// nfcd's side does not send, and the connection goes on.
func TestRelayErrnos(t *testing.T) {
	x := newRelayFixture(t)
	sock, _ := x.listen(t)
	g, err := dialRelay(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer g.close()
	if g.family != 0x1F {
		t.Errorf("family %#x", g.family)
	}
	if err := g.up(2); err != nil {
		t.Errorf("up, already up: %v", err)
	}
	x.f.mu.Lock()
	x.f.busy = true
	x.f.mu.Unlock()
	if err := g.startPoll(2, kernelPoll); err != nil {
		t.Errorf("poll, one left running: %v", err)
	}
	if _, err := g.connect(2, 6, kernelProtoMIFARE); !errors.Is(err, unix.ENODEV) {
		t.Errorf("no target 6: %v", err)
	}
	if got := <-x.raws; got != [3]uint32{2, 6, kernelProtoMIFARE} {
		t.Errorf("raw socket for %v", got)
	}
	if _, err := g.connect(2, 5, unix.NFC_PROTO_NFC_DEP); err == nil || !strings.Contains(err.Error(), "would refuse") {
		t.Errorf("a raw socket for peer to peer: %v", err)
	}
	if _, err := g.c.Execute(netlink.Message{Header: netlink.Header{Type: 0x1F, Flags: netlink.Request | netlink.Acknowledge},
		Data: relayGenl(unix.NFC_CMD_DEV_DOWN, unix.NFC_GENL_VERSION, dev2)}); err == nil || !strings.Contains(err.Error(), "would refuse") {
		t.Errorf("DEV_DOWN: %v", err)
	}
	if ts, err := g.targets(2); err != nil || len(ts) != 1 || ts[0].Index != 5 {
		t.Errorf("targets after: %+v %v", ts, err)
	}
	cmds, _ := x.f.sent()
	if want := []uint8{unix.NFC_CMD_DEV_UP, unix.NFC_CMD_START_POLL, unix.NFC_CMD_STOP_POLL, unix.NFC_CMD_START_POLL,
		unix.NFC_CMD_GET_TARGET}; !slices.Equal(cmds, want) {
		t.Errorf("the kernel got %v, want %v", cmds, want)
	}
}

// What the allow-list refuses the helper does not send on: it hangs up
// (its instance ends with the reason), after answering what came before.
func TestRelayRefuses(t *testing.T) {
	x := newRelayFixture(t)
	sock, served := x.listen(t)
	stop := nfcPacket(netlink.Acknowledge, unix.NFC_CMD_STOP_POLL, dev2)
	pipe, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.Close()
	defer w.Close()
	cases := []struct {
		name string
		pkt  []byte
		oob  []byte
	}{
		{"DEV_DOWN", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_DEV_DOWN, dev2), nil},
		{"FW_DOWNLOAD", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_FW_DOWNLOAD, dev2), nil},
		{"nl80211's family", relayPacket(0x20, netlink.Request|netlink.Acknowledge, 1, stop[16:]), nil},
		{"two messages", append(slices.Clone(stop), stop...), nil},
		{"a descriptor", stop, unix.UnixRights(int(pipe.Fd()))},
		{"over 256 bytes", nfcPacket(netlink.Acknowledge, unix.NFC_CMD_STOP_POLL, func(ae *netlink.AttributeEncoder) {
			dev2(ae)
			ae.Bytes(unix.NFC_ATTR_SE, make([]byte, 280))
		}), nil},
	}
	for _, c := range cases {
		conn, err := net.DialUnix("unixpacket", nil, &net.UnixAddr{Name: sock, Net: "unixpacket"})
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 256)
		if _, err := conn.Write(stop); err != nil {
			t.Fatal(err)
		}
		n, err := conn.Read(buf)
		var m netlink.Message
		if err != nil || m.UnmarshalBinary(buf[:n]) != nil || m.Header.Type != netlink.Error || nlenc.Int32(m.Data[:4]) != 0 {
			t.Fatalf("%s: STOP_POLL first: %X %v", c.name, buf[:n], err)
		}
		if _, _, err := conn.WriteMsgUnix(c.pkt, c.oob, nil); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if n, err := conn.Read(buf); n != 0 {
			t.Errorf("%s: answered %X %v", c.name, buf[:n], err)
		}
		conn.Close()
		select {
		case err := <-served:
			if err == nil || !strings.Contains(err.Error(), "refused") {
				t.Errorf("%s: the helper ended with %v", c.name, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the helper did not hang up", c.name)
		}
	}
	cmds, _ := x.f.sent()
	if want := slices.Repeat([]uint8{unix.NFC_CMD_STOP_POLL}, len(cases)); !slices.Equal(cmds, want) {
		t.Errorf("the kernel got %v, want %v", cmds, want)
	}
}

// When the helper's side ends (the kernel's events socket failed), nfcd's
// requests fail and its events end, so that phone-nfcd exits and is
// started again; with nothing listening it fails at once.
func TestRelayGone(t *testing.T) {
	x := newRelayFixture(t)
	sock, served := x.listen(t)
	g, err := dialRelay(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer g.close()
	x.endEvents()
	select {
	case err := <-served:
		if err == nil || !strings.Contains(err.Error(), "events ended") {
			t.Errorf("the helper ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the helper went on")
	}
	select {
	case _, ok := <-g.events():
		if ok {
			t.Error("an event")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nfcd's events went on")
	}
	if err := g.stopPoll(2); !errors.Is(err, errHelperGone) {
		t.Errorf("a request after: %v", err)
	}

	t0 := time.Now()
	if _, err := OpenKernelRelay(filepath.Join(t.TempDir(), "none.sock"), ""); !errors.Is(err, errNoHelper) || time.Since(t0) > 2*time.Second {
		t.Errorf("no helper: %v after %v", err, time.Since(t0))
	}
}
