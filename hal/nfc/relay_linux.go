package nfc

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"sync"

	"github.com/mdlayher/netlink"
	"github.com/mdlayher/netlink/nlenc"
	"golang.org/x/sys/unix"
)

// The relay between phone-nfcd and phone-nfcnetlink (17-app-sandbox.md
// §5.8). The subsystem's commands that change the device ask
// CAP_NET_ADMIN (GENL_ADMIN_PERM) of the task that sends each as well as
// of the socket's opener (net/netlink/af_netlink.c, __netlink_ns_capable),
// so a socket handed over would not do; and with that capability a
// generic netlink socket reaches every family's commands (nl80211's,
// devlink's), which seccomp cannot tell apart. So nfcd holds none: it
// sends the nfc family's requests as it would to the kernel, one message
// a packet over a Unix socket (SOCK_SEQPACKET), to the helper, which
// checks each against relayCommands and sends the kernel a message it
// makes itself from what it checked; the answers and the events group's
// messages (sequence 0) come back the same way. The raw socket to a target
// (AF_NFC, the initial network namespace's alone) is the helper's to open:
// it answers NFC_CMD_ACTIVATE_TARGET with it connected (SCM_RIGHTS), so
// nfcd needs no network at all.

// relayCommand is what a request for one of the nfc family's commands
// holds: a dump's flags or an acknowledged request's, and exactly these
// attributes, each a u32, in no order.
type relayCommand struct {
	dump  bool
	attrs []uint16
}

// relayCommands are the nfc family's commands the helper sends for nfcd:
// genlNFC's. Not the device's power down, firmware download or vendor
// commands, peer to peer (DEP_LINK_*, LLC_*) or the secure elements'
// (ENABLE_SE, SE_IO, ...); a poll for the tag protocols alone, as an
// initiator (no NFC_ATTR_TM_PROTOCOLS); ACTIVATE_TARGET is answered with
// the target's raw socket, whose connect activates it, not sent as such.
var relayCommands = map[uint8]relayCommand{
	unix.NFC_CMD_GET_DEVICE:        {dump: true},
	unix.NFC_CMD_DEV_UP:            {attrs: []uint16{unix.NFC_ATTR_DEVICE_INDEX}},
	unix.NFC_CMD_START_POLL:        {attrs: []uint16{unix.NFC_ATTR_DEVICE_INDEX, unix.NFC_ATTR_IM_PROTOCOLS}},
	unix.NFC_CMD_STOP_POLL:         {attrs: []uint16{unix.NFC_ATTR_DEVICE_INDEX}},
	unix.NFC_CMD_GET_TARGET:        {dump: true, attrs: []uint16{unix.NFC_ATTR_DEVICE_INDEX}},
	unix.NFC_CMD_ACTIVATE_TARGET:   {attrs: []uint16{unix.NFC_ATTR_DEVICE_INDEX, unix.NFC_ATTR_TARGET_INDEX, unix.NFC_ATTR_PROTOCOLS}},
	unix.NFC_CMD_DEACTIVATE_TARGET: {attrs: []uint16{unix.NFC_ATTR_DEVICE_INDEX, unix.NFC_ATTR_TARGET_INDEX}},
}

// relayRequestMax bounds a request's packet (the largest is 44 bytes); a
// longer one is cut (MSG_TRUNC) and refused.
const relayRequestMax = 256

// relayReplyMax bounds a packet the helper sends (a kernel message).
const relayReplyMax = 1 << 16

// relayRequest is a request relayCommands allows: its command and its
// attributes' values in the table's order, or nlctrl's GETFAMILY for the
// nfc family (ctrl).
type relayRequest struct {
	seq  uint32
	ctrl bool
	cmd  uint8
	args []uint32
}

// checkRequest reads a packet from nfcd: one generic netlink message,
// nlctrl's GETFAMILY for "nfc" or one of relayCommands in the nfc family
// (family), with its flags and attributes and no others.
func checkRequest(b []byte, family uint16) (relayRequest, error) {
	var m netlink.Message
	if err := m.UnmarshalBinary(b); err != nil {
		return relayRequest{}, fmt.Errorf("not one netlink message of %d bytes: %w", len(b), err)
	}
	if m.Header.Sequence == 0 {
		return relayRequest{}, errors.New("sequence 0, the events'")
	}
	if len(m.Data) < 4 || m.Data[2] != 0 || m.Data[3] != 0 {
		return relayRequest{}, errors.New("no generic netlink header")
	}
	req := relayRequest{seq: m.Header.Sequence, cmd: m.Data[0]}
	attrs, err := relayAttrs(m.Data[4:])
	if err != nil {
		return relayRequest{}, err
	}
	switch m.Header.Type {
	case unix.GENL_ID_CTRL:
		if req.cmd != unix.CTRL_CMD_GETFAMILY || m.Header.Flags != netlink.Request || len(attrs) != 1 ||
			string(attrs[unix.CTRL_ATTR_FAMILY_NAME]) != unix.NFC_GENL_NAME+"\x00" {
			return relayRequest{}, fmt.Errorf("nlctrl command %d: GETFAMILY for %q alone", req.cmd, unix.NFC_GENL_NAME)
		}
		req.ctrl = true
		return req, nil
	case netlink.HeaderType(family):
	default:
		return relayRequest{}, fmt.Errorf("family %d, not nfc's (%d)", m.Header.Type, family)
	}
	c, ok := relayCommands[req.cmd]
	switch {
	case !ok:
		return relayRequest{}, fmt.Errorf("nfc command %d, not one nfcd sends", req.cmd)
	case m.Data[1] != unix.NFC_GENL_VERSION:
		return relayRequest{}, fmt.Errorf("nfc command %d: version %d", req.cmd, m.Data[1])
	case c.dump && m.Header.Flags != netlink.Request|netlink.Dump, !c.dump && m.Header.Flags != netlink.Request|netlink.Acknowledge:
		return relayRequest{}, fmt.Errorf("nfc command %d: flags %s", req.cmd, m.Header.Flags)
	case len(attrs) != len(c.attrs):
		return relayRequest{}, fmt.Errorf("nfc command %d: %d attributes, not %d", req.cmd, len(attrs), len(c.attrs))
	}
	for _, a := range c.attrs {
		v, ok := attrs[a]
		if !ok || len(v) != 4 {
			return relayRequest{}, fmt.Errorf("nfc command %d: attribute %d missing or not a u32", req.cmd, a)
		}
		req.args = append(req.args, nlenc.Uint32(v))
	}
	switch req.cmd {
	case unix.NFC_CMD_START_POLL:
		if p := req.args[1]; p == 0 || p&^kernelPoll != 0 {
			return relayRequest{}, fmt.Errorf("a poll for protocols %#x, not the tags' (%#x)", p, kernelPoll)
		}
	case unix.NFC_CMD_ACTIVATE_TARGET:
		if p := req.args[2]; p >= 32 || kernelPoll&(1<<p) == 0 {
			return relayRequest{}, fmt.Errorf("a target's raw socket for protocol %d, not a tag's", p)
		}
	}
	return req, nil
}

// relayAttrs are a message's attributes by type; an error for one that is
// nested, in network byte order, given twice or cut, or not padded with
// zeros.
func relayAttrs(b []byte) (map[uint16][]byte, error) {
	out := map[uint16][]byte{}
	for len(b) > 0 {
		if len(b) < 4 {
			return nil, errors.New("a cut attribute")
		}
		n, typ := int(nlenc.Uint16(b[:2])), nlenc.Uint16(b[2:4])
		end := (n + 3) &^ 3
		switch _, twice := out[typ]; {
		case n < 4 || end > len(b):
			return nil, fmt.Errorf("attribute %d: length %d in %d bytes", typ&^(unix.NLA_F_NESTED|unix.NLA_F_NET_BYTEORDER), n, len(b))
		case typ&(unix.NLA_F_NESTED|unix.NLA_F_NET_BYTEORDER) != 0:
			return nil, fmt.Errorf("attribute %#x: nested or in network byte order", typ)
		case twice:
			return nil, fmt.Errorf("attribute %d twice", typ)
		case slices.ContainsFunc(b[n:end], func(c byte) bool { return c != 0 }):
			return nil, fmt.Errorf("attribute %d: padding not zero", typ)
		}
		out[typ] = b[4:n]
		b = b[end:]
	}
	return out, nil
}

// relayPacket is one generic netlink message to send on the relay.
func relayPacket(typ netlink.HeaderType, flags netlink.HeaderFlags, seq uint32, data []byte) []byte {
	b, err := netlink.Message{Header: netlink.Header{Length: uint32(16 + len(data)), Type: typ, Flags: flags, Sequence: seq},
		Data: data}.MarshalBinary()
	if err != nil {
		panic(err)
	}
	return b
}

// relayGenl is a generic netlink message's data: its header and
// attributes.
func relayGenl(cmd, version uint8, attrs func(*netlink.AttributeEncoder)) []byte {
	ae := netlink.NewAttributeEncoder()
	attrs(ae)
	b, err := ae.Encode()
	if err != nil {
		panic(err)
	}
	return append([]byte{cmd, version, 0, 0}, b...)
}

// relayErrno is an NLMSG_ERROR's data: 0 acknowledges.
func relayErrno(errno unix.Errno) []byte {
	b := make([]byte, 4)
	nlenc.PutInt32(b, -int32(errno))
	return b
}

// NetlinkRelay is phone-nfcnetlink's side of the relay: the subsystem's
// two generic netlink sockets, opened with its CAP_NET_ADMIN.
type NetlinkRelay struct {
	g   *genlNFC
	raw func(dev, target, protocol uint32) (*os.File, error)
}

// DialNetlinkRelay opens the kernel's NFC subsystem for the relay: an
// error before the subsystem's module is loaded.
func DialNetlinkRelay() (*NetlinkRelay, error) {
	g, err := dialGenl()
	if err != nil {
		return nil, err
	}
	return &NetlinkRelay{g: g, raw: openRaw}, nil
}

func (r *NetlinkRelay) Close() error { return r.g.close() }

// Serve answers nfcd on conn, a Unix socket's connection (SOCK_SEQPACKET),
// until it hangs up (nil) or sends what relayCommands does not allow, or
// the kernel's side fails (the error says which).
func (r *NetlinkRelay) Serve(conn *os.File) error {
	nc, err := net.FileConn(conn)
	if err != nil {
		return err
	}
	uc, ok := nc.(*net.UnixConn)
	if !ok {
		nc.Close()
		return errors.New("not a Unix socket's connection")
	}
	return r.serve(uc)
}

func (r *NetlinkRelay) serve(c *net.UnixConn) error {
	defer c.Close()
	var mu sync.Mutex
	send := func(b []byte, fd int) error {
		var oob []byte
		if fd >= 0 {
			oob = unix.UnixRights(fd)
		}
		mu.Lock()
		defer mu.Unlock()
		_, _, err := c.WriteMsgUnix(b, oob, nil)
		return err
	}
	done, lost := make(chan struct{}), make(chan struct{})
	defer close(done)
	go func() {
		for {
			var e kernelEvent
			var ok bool
			select {
			case <-done:
				return
			case e, ok = <-r.g.events():
			}
			if !ok {
				close(lost)
				c.Close()
				return
			}
			if send(relayPacket(netlink.HeaderType(r.g.family), 0, 0, relayEvent(e)), -1) != nil {
				return
			}
		}
	}()
	buf := make([]byte, relayRequestMax)
	for {
		n, _, flags, _, err := c.ReadMsgUnix(buf, nil)
		switch {
		case n == 0 && (err == nil || errors.Is(err, io.EOF)):
			return nil
		case err != nil:
			select {
			case <-lost:
				return errors.New("the kernel's nfc events ended")
			default:
			}
			return err
		case flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0:
			return fmt.Errorf("refused a packet over %d bytes or with descriptors", relayRequestMax)
		}
		req, err := checkRequest(buf[:n], r.g.family)
		if err != nil {
			return fmt.Errorf("refused: %w", err)
		}
		if err := r.answer(req, send); err != nil {
			return err
		}
	}
}

// relayEvent is an event's message as the events group has it.
func relayEvent(e kernelEvent) []byte {
	cmd := map[kernelEventType]uint8{kernelTargetsFound: unix.NFC_EVENT_TARGETS_FOUND,
		kernelTargetLost: unix.NFC_EVENT_TARGET_LOST, kernelDeviceRemoved: unix.NFC_EVENT_DEVICE_REMOVED}[e.Type]
	return relayGenl(cmd, unix.NFC_GENL_VERSION, func(ae *netlink.AttributeEncoder) {
		ae.Uint32(unix.NFC_ATTR_DEVICE_INDEX, e.Dev)
		if e.Type == kernelTargetLost {
			ae.Uint32(unix.NFC_ATTR_TARGET_INDEX, e.Target)
		}
	})
}

// answer sends the kernel what req asks (a message made anew) and nfcd
// the kernel's answer: the dump's messages and NLMSG_DONE, or an
// NLMSG_ERROR with the kernel's error number (0: done); GETFAMILY from
// what the helper looked up, ACTIVATE_TARGET with the raw socket.
func (r *NetlinkRelay) answer(req relayRequest, send func([]byte, int) error) error {
	family := netlink.HeaderType(r.g.family)
	reply := func(err error) error {
		var errno unix.Errno
		if err != nil && !errors.As(err, &errno) {
			return err
		}
		return send(relayPacket(netlink.Error, 0, req.seq, relayErrno(errno)), -1)
	}
	switch {
	case req.ctrl:
		return send(relayPacket(unix.GENL_ID_CTRL, 0, req.seq, relayGenl(unix.CTRL_CMD_NEWFAMILY, 2, func(ae *netlink.AttributeEncoder) {
			ae.String(unix.CTRL_ATTR_FAMILY_NAME, unix.NFC_GENL_NAME)
			ae.Uint16(unix.CTRL_ATTR_FAMILY_ID, r.g.family)
			ae.Nested(unix.CTRL_ATTR_MCAST_GROUPS, func(gs *netlink.AttributeEncoder) error {
				gs.Nested(1, func(g *netlink.AttributeEncoder) error {
					g.Uint32(unix.CTRL_ATTR_MCAST_GRP_ID, r.g.group)
					g.String(unix.CTRL_ATTR_MCAST_GRP_NAME, unix.NFC_GENL_MCAST_EVENT_NAME)
					return nil
				})
				return nil
			})
		})), -1)
	case req.cmd == unix.NFC_CMD_ACTIVATE_TARGET:
		f, err := r.raw(req.args[0], req.args[1], req.args[2])
		if err != nil {
			return reply(err)
		}
		defer f.Close()
		return send(relayPacket(netlink.Error, 0, req.seq, relayErrno(0)), int(f.Fd()))
	}
	c := relayCommands[req.cmd]
	flags := netlink.Acknowledge
	if c.dump {
		flags = netlink.Dump
	}
	msgs, err := r.g.request(req.cmd, flags, func(ae *netlink.AttributeEncoder) {
		for i, a := range c.attrs {
			ae.Uint32(a, req.args[i])
		}
	})
	if err != nil || !c.dump {
		return reply(err)
	}
	for _, m := range msgs {
		if m.Header.Type == family && len(m.Data) >= 4 {
			if err := send(relayPacket(family, netlink.Multi, req.seq, m.Data), -1); err != nil {
				return err
			}
		}
	}
	return send(relayPacket(netlink.Done, netlink.Multi, req.seq, relayErrno(0)), -1)
}

// OpenKernelRelay opens the kernel NFC device called name ("" for the
// first) through phone-nfcnetlink's socket at sock, waiting for it as
// the driver may probe late; at once an error when nothing listens there.
func OpenKernelRelay(sock, name string) (*Kernel, error) {
	return openKernelOn(func() (kernelAPI, error) {
		g, err := dialRelay(sock)
		if err != nil {
			return nil, err
		}
		return g, nil
	}, name, kernelDeviceWait, kernelDeviceGap)
}

// errHelperGone: the helper hung up, after a refusal or when the kernel's
// side failed (phone-nfcnetlink@'s log says which).
var errHelperGone = errors.New("the NFC netlink helper hung up")

// relayConn is nfcd's side of the relay: genlNFC's requests, its events
// and its targets' raw sockets over one connection to the helper.
type relayConn struct {
	c      *net.UnixConn
	family uint16
	// mu: one request at a time.
	mu      sync.Mutex
	seq     uint32
	replies chan relayReply
	events  chan netlink.Message
	// gone is closed once the helper hung up, closing once Close began.
	gone, closing chan struct{}
	once          sync.Once
}

// relayReply is a message the helper sent, with the descriptor it
// passed (-1 for none).
type relayReply struct {
	m  netlink.Message
	fd int
}

// dialRelay reaches the kernel's NFC subsystem through the helper's
// socket at sock.
func dialRelay(sock string) (*genlNFC, error) {
	c, err := net.DialUnix("unixpacket", nil, &net.UnixAddr{Name: sock, Net: "unixpacket"})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errNoHelper, err)
	}
	r := newRelayConn(c)
	family, _, err := nfcFamily(r)
	if err != nil {
		r.Close()
		return nil, err
	}
	r.family = family
	return newGenlNFC(r, relayEvents{r}, family, "/sys/class/nfc", r.activate), nil
}

func newRelayConn(c *net.UnixConn) *relayConn {
	r := &relayConn{c: c, replies: make(chan relayReply, 16), events: make(chan netlink.Message, 16),
		gone: make(chan struct{}), closing: make(chan struct{})}
	go r.read()
	return r
}

// read takes the helper's packets: events to genlNFC's listen (dropped
// when it lags, as the kernel drops them), answers to the request
// waiting.
func (r *relayConn) read() {
	defer close(r.gone)
	buf, oob := make([]byte, relayReplyMax), make([]byte, unix.CmsgSpace(4))
	for {
		n, oobn, flags, _, err := r.c.ReadMsgUnix(buf, oob)
		if err != nil || n == 0 {
			return
		}
		fd := -1
		if cmsgs, err := unix.ParseSocketControlMessage(oob[:oobn]); err == nil {
			for _, cm := range cmsgs {
				fds, _ := unix.ParseUnixRights(&cm)
				for _, f := range fds {
					if fd < 0 {
						fd = f
					} else {
						unix.Close(f)
					}
				}
			}
		}
		var m netlink.Message
		if flags&unix.MSG_TRUNC != 0 || m.UnmarshalBinary(buf[:n]) != nil {
			closeFd(fd)
			return
		}
		m.Data = slices.Clone(m.Data)
		if m.Header.Sequence == 0 {
			closeFd(fd)
			select {
			case r.events <- m:
			default:
			}
			continue
		}
		select {
		case r.replies <- relayReply{m, fd}:
		case <-r.closing:
			closeFd(fd)
			return
		}
	}
}

func closeFd(fd int) {
	if fd >= 0 {
		unix.Close(fd)
	}
}

// Execute sends m and collects the answer as a netlink socket does: a
// dump's messages, an acknowledgement, or the kernel's error number.
func (r *relayConn) Execute(m netlink.Message) ([]netlink.Message, error) {
	msgs, fd, err := r.exchange(m)
	closeFd(fd)
	return msgs, err
}

// exchange is Execute with the descriptor the answer passed (-1: none).
func (r *relayConn) exchange(m netlink.Message) ([]netlink.Message, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	if r.seq == 0 {
		r.seq = 1
	}
	pkt := relayPacket(m.Header.Type, m.Header.Flags, r.seq, m.Data)
	if _, err := checkRequest(pkt, r.family); err != nil {
		return nil, -1, fmt.Errorf("the NFC netlink helper would refuse it: %w", err)
	}
	if _, err := r.c.Write(pkt); err != nil {
		return nil, -1, fmt.Errorf("%w: %w", errHelperGone, err)
	}
	var out []netlink.Message
	for {
		var p relayReply
		select {
		case p = <-r.replies:
		case <-r.gone:
			select {
			case p = <-r.replies:
			default:
				return nil, -1, errHelperGone
			}
		}
		switch {
		case p.m.Header.Sequence != r.seq:
			closeFd(p.fd)
			continue
		case p.m.Header.Type == netlink.Error:
			if len(p.m.Data) < 4 {
				closeFd(p.fd)
				return nil, -1, errors.New("the NFC netlink helper sent a short error")
			}
			if code := nlenc.Int32(p.m.Data[:4]); code != 0 {
				closeFd(p.fd)
				return nil, -1, unix.Errno(-code)
			}
			return out, p.fd, nil
		case p.m.Header.Type == netlink.Done:
			closeFd(p.fd)
			return out, -1, nil
		}
		closeFd(p.fd)
		out = append(out, p.m)
		if m.Header.Flags&netlink.Dump == 0 {
			return out, -1, nil
		}
	}
}

func (r *relayConn) Close() error {
	var err error
	r.once.Do(func() {
		close(r.closing)
		err = r.c.Close()
	})
	return err
}

// activateRequest asks the helper for a raw socket to a target.
func activateRequest(family uint16, dev, target, protocol uint32) netlink.Message {
	return netlink.Message{
		Header: netlink.Header{Type: netlink.HeaderType(family), Flags: netlink.Request | netlink.Acknowledge},
		Data: relayGenl(unix.NFC_CMD_ACTIVATE_TARGET, unix.NFC_GENL_VERSION, func(ae *netlink.AttributeEncoder) {
			ae.Uint32(unix.NFC_ATTR_DEVICE_INDEX, dev)
			ae.Uint32(unix.NFC_ATTR_TARGET_INDEX, target)
			ae.Uint32(unix.NFC_ATTR_PROTOCOLS, protocol)
		})}
}

// activate asks the helper for a raw socket to a target, connected.
func (r *relayConn) activate(dev, target, protocol uint32) (kernelLink, error) {
	_, fd, err := r.exchange(activateRequest(r.family, dev, target, protocol))
	switch {
	case err != nil:
		return nil, fmt.Errorf("AF_NFC connect to target %d: %w", target, err)
	case fd < 0:
		return nil, fmt.Errorf("target %d: the NFC netlink helper sent no raw socket", target)
	}
	return newRawLink(os.NewFile(uintptr(fd), "nfc-raw")), nil
}

// relayEvents is the events group's side of relayConn for genlNFC's
// listen.
type relayEvents struct{ r *relayConn }

func (e relayEvents) Receive() ([]netlink.Message, error) {
	select {
	case m := <-e.r.events:
		return []netlink.Message{m}, nil
	case <-e.r.gone:
		return nil, errHelperGone
	}
}

func (e relayEvents) Close() error { return e.r.Close() }
