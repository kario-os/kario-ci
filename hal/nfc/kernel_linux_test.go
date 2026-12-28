package nfc

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mdlayher/netlink"
	"github.com/mdlayher/netlink/nltest"
	"golang.org/x/sys/unix"
)

func genlMsg(t *testing.T, cmd uint8, attrs func(*netlink.AttributeEncoder)) []byte {
	t.Helper()
	ae := netlink.NewAttributeEncoder()
	attrs(ae)
	b, err := ae.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return append([]byte{cmd, 1, 0, 0}, b...)
}

// replies answers req with one message per data, a multi-part one when
// it was a dump.
func replies(req []netlink.Message, data ...[]byte) ([]netlink.Message, error) {
	h := req[0].Header
	var out []netlink.Message
	for _, d := range data {
		out = append(out, netlink.Message{Header: netlink.Header{Type: h.Type, Sequence: h.Sequence, PID: nltest.PID}, Data: d})
	}
	if h.Flags&netlink.Dump == 0 {
		if len(out) == 0 {
			return nltest.Error(0, req)
		}
		return out, nil
	}
	return nltest.Multipart(append(out, netlink.Message{Header: netlink.Header{Sequence: h.Sequence, PID: nltest.PID}}))
}

func TestNFCFamily(t *testing.T) {
	c := nltest.Dial(func(req []netlink.Message) ([]netlink.Message, error) {
		if req[0].Header.Type != unix.GENL_ID_CTRL || req[0].Data[0] != unix.CTRL_CMD_GETFAMILY {
			t.Errorf("asked %+v", req[0])
		}
		return replies(req, genlMsg(t, unix.CTRL_CMD_NEWFAMILY, func(ae *netlink.AttributeEncoder) {
			ae.String(unix.CTRL_ATTR_FAMILY_NAME, "nfc")
			ae.Uint16(unix.CTRL_ATTR_FAMILY_ID, 0x1F)
			ae.Nested(unix.CTRL_ATTR_MCAST_GROUPS, func(gs *netlink.AttributeEncoder) error {
				gs.Nested(1, func(g *netlink.AttributeEncoder) error {
					g.Uint32(unix.CTRL_ATTR_MCAST_GRP_ID, 7)
					g.String(unix.CTRL_ATTR_MCAST_GRP_NAME, "other")
					return nil
				})
				gs.Nested(2, func(g *netlink.AttributeEncoder) error {
					g.Uint32(unix.CTRL_ATTR_MCAST_GRP_ID, 9)
					g.String(unix.CTRL_ATTR_MCAST_GRP_NAME, "events")
					return nil
				})
				return nil
			})
		}))
	})
	defer c.Close()
	family, group, err := nfcFamily(c)
	if err != nil || family != 0x1F || group != 9 {
		t.Fatalf("family %#x group %d: %v", family, group, err)
	}
	none := nltest.Dial(func(req []netlink.Message) ([]netlink.Message, error) { return nltest.Error(int(unix.ENOENT), req) })
	defer none.Close()
	if _, _, err := nfcFamily(none); err == nil {
		t.Error("a kernel without the family")
	}
}

// fakeGenl is the subsystem's family as the kernel answers it: nfc0
// (index 2), powered, with an NTAG in the field.
type fakeGenl struct {
	t     *testing.T
	mu    sync.Mutex
	cmds  []uint8
	attrs []map[uint16][]byte
	busy  bool
}

func (f *fakeGenl) handle(req []netlink.Message) ([]netlink.Message, error) {
	if req[0].Header.Type != 0x1F {
		f.t.Errorf("not the nfc family: %+v", req[0].Header)
	}
	cmd := req[0].Data[0]
	got := map[uint16][]byte{}
	ad, err := netlink.NewAttributeDecoder(req[0].Data[4:])
	if err != nil {
		return nil, err
	}
	for ad.Next() {
		got[ad.Type()] = ad.Bytes()
	}
	f.mu.Lock()
	f.cmds, f.attrs = append(f.cmds, cmd), append(f.attrs, got)
	busy := f.busy
	f.busy = false
	f.mu.Unlock()
	switch cmd {
	case unix.NFC_CMD_GET_DEVICE:
		return replies(req, genlMsg(f.t, cmd, func(ae *netlink.AttributeEncoder) {
			ae.Uint32(unix.NFC_ATTR_DEVICE_INDEX, 2)
			ae.String(unix.NFC_ATTR_DEVICE_NAME, "nfc0")
			ae.Uint32(unix.NFC_ATTR_PROTOCOLS, 0x7E)
			ae.Uint8(unix.NFC_ATTR_DEVICE_POWERED, 1)
		}))
	case unix.NFC_CMD_GET_TARGET:
		return replies(req, genlMsg(f.t, cmd, func(ae *netlink.AttributeEncoder) {
			ae.Uint32(unix.NFC_ATTR_TARGET_INDEX, 5)
			ae.Uint32(unix.NFC_ATTR_PROTOCOLS, 1<<unix.NFC_PROTO_MIFARE)
			ae.Uint16(unix.NFC_ATTR_TARGET_SENS_RES, 0x0044)
			ae.Uint8(unix.NFC_ATTR_TARGET_SEL_RES, 0)
			ae.Bytes(unix.NFC_ATTR_TARGET_NFCID1, ntagUID)
		}))
	case unix.NFC_CMD_DEV_UP:
		return nltest.Error(int(unix.EALREADY), req)
	case unix.NFC_CMD_START_POLL:
		if busy {
			return nltest.Error(int(unix.EBUSY), req)
		}
	}
	return replies(req)
}

func (f *fakeGenl) sent() ([]uint8, []map[uint16][]byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.cmds), slices.Clone(f.attrs)
}

func TestGenlNFC(t *testing.T) {
	sysfs := t.TempDir()
	if err := os.MkdirAll(filepath.Join(sysfs, "nfc0", "device"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../bus/i2c/drivers/nxp-nci_i2c", filepath.Join(sysfs, "nfc0", "device", "driver")); err != nil {
		t.Fatal(err)
	}
	f := &fakeGenl{t: t}
	events := make(chan []byte, 4)
	mcast := nltest.Dial(func(req []netlink.Message) ([]netlink.Message, error) {
		d, ok := <-events
		if !ok {
			return nil, errors.New("closed")
		}
		return []netlink.Message{{Header: netlink.Header{Type: 0x1F}, Data: d}}, nil
	})
	g := newGenlNFC(nltest.Dial(f.handle), mcast, 0x1F, sysfs, nil)
	defer g.close()

	devs, err := g.devices()
	if err != nil || len(devs) != 1 || devs[0] != (kernelDevice{Index: 2, Name: "nfc0", Driver: "nxp-nci_i2c", Protocols: 0x7E, Powered: true}) {
		t.Fatalf("%+v %v", devs, err)
	}
	if err := g.up(2); err != nil {
		t.Errorf("up, already up: %v", err)
	}
	f.busy = true
	if err := g.startPoll(2, kernelPoll); err != nil {
		t.Errorf("poll, one left running: %v", err)
	}
	ts, err := g.targets(2)
	if err != nil || len(ts) != 1 || ts[0].Index != 5 || ts[0].SensRes != 0x0044 || !bytes.Equal(ts[0].NFCID1, ntagUID) ||
		ts[0].Protocols != 1<<kernelProtoMIFARE {
		t.Fatalf("%+v %v", ts, err)
	}
	if err := g.deactivate(2, 5); err != nil {
		t.Error(err)
	}
	cmds, attrs := f.sent()
	if want := []uint8{unix.NFC_CMD_GET_DEVICE, unix.NFC_CMD_DEV_UP, unix.NFC_CMD_START_POLL, unix.NFC_CMD_STOP_POLL,
		unix.NFC_CMD_START_POLL, unix.NFC_CMD_GET_TARGET, unix.NFC_CMD_DEACTIVATE_TARGET}; !slices.Equal(cmds, want) {
		t.Errorf("sent %v, want %v", cmds, want)
	}
	if a := attrs[4]; len(a) != 2 || !bytes.Equal(a[unix.NFC_ATTR_DEVICE_INDEX], []byte{2, 0, 0, 0}) ||
		len(a[unix.NFC_ATTR_IM_PROTOCOLS]) != 4 {
		t.Errorf("poll attributes %v", a)
	}
	if a := attrs[6]; !bytes.Equal(a[unix.NFC_ATTR_TARGET_INDEX], []byte{5, 0, 0, 0}) {
		t.Errorf("deactivate attributes %v", a)
	}

	events <- genlMsg(t, unix.NFC_EVENT_TM_ACTIVATED, func(ae *netlink.AttributeEncoder) { ae.Uint32(unix.NFC_ATTR_DEVICE_INDEX, 2) })
	events <- genlMsg(t, unix.NFC_EVENT_TARGETS_FOUND, func(ae *netlink.AttributeEncoder) { ae.Uint32(unix.NFC_ATTR_DEVICE_INDEX, 2) })
	events <- genlMsg(t, unix.NFC_EVENT_TARGET_LOST, func(ae *netlink.AttributeEncoder) {
		ae.Uint32(unix.NFC_ATTR_DEVICE_INDEX, 2)
		ae.Uint32(unix.NFC_ATTR_TARGET_INDEX, 5)
	})
	close(events)
	var got []kernelEvent
	for e := range g.events() {
		got = append(got, e)
	}
	if want := []kernelEvent{{Type: kernelTargetsFound, Dev: 2}, {Type: kernelTargetLost, Dev: 2, Target: 5}}; !slices.Equal(got, want) {
		t.Errorf("events %+v, want %+v", got, want)
	}
}

// The raw socket's frames: a one-byte header before each one received.
func TestRawLink(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	l := newRawLink(os.NewFile(uintptr(fds[0]), "raw"))
	peer := os.NewFile(uintptr(fds[1]), "kernel")
	defer l.close()
	defer peer.Close()
	go func() {
		buf := make([]byte, 64)
		for i := 0; ; i++ {
			n, err := peer.Read(buf)
			if err != nil {
				return
			}
			switch i {
			case 0:
				peer.Write(append([]byte{0}, NewType2Tag(ntagUID, nil).Answer(buf[:n])...))
			case 1:
				peer.Write([]byte{1, 0x90, 0x00})
			}
		}
	}()
	r, err := l.transceive([]byte{0x30, 0}, time.Second)
	if err != nil || len(r) != 16 || !bytes.Equal(r[:3], ntagUID[:3]) {
		t.Fatalf("READ 0: %X %v", r, err)
	}
	if _, err := l.transceive([]byte{0x30, 4}, time.Second); err == nil {
		t.Error("a frame with an error header")
	}
	t0 := time.Now()
	if _, err := l.transceive([]byte{0x30, 8}, 50*time.Millisecond); err == nil || time.Since(t0) > time.Second {
		t.Errorf("no answer: %v after %v", err, time.Since(t0))
	}
}
