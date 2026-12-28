package nfc

import (
	"bytes"
	"encoding/hex"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeNFCC answers the host the way an NCI controller would, records what
// the host sent, and lets a test send notifications and data. ee are the
// NFCEE_DISCOVER_NTFs it answers NFCEE_DISCOVER with; maker is the
// manufacturer CORE_RESET_NTF (2.0) or CORE_INIT_RSP (1.0) gives; lmrt is
// the routing table's size CORE_INIT_RSP gives, and a bigger table is
// refused (0: no size given, every table taken); ctrl is its Max Control
// Packet Payload Size, and a longer command is refused (0: 255); init, if
// set, is CORE_INIT_RSP's payload instead of the one these make.
type fakeNFCC struct {
	v2       bool
	ee       [][]byte
	maker    byte
	lmrt     int
	ctrl     int
	init     []byte
	fromHost *io.PipeReader
	toHost   *io.PipeWriter
	mu       sync.Mutex
	got      []Packet
	// table: the bytes of entries of a routing table still coming (More).
	table int
	// card, if set, gets each data packet the host sends (onData).
	card func(Packet)
}

// onData plays the card read: for each data packet the host sends the
// controller gives the credit back, then card gets the packet's payload
// (and answers, or goes).
func (f *fakeNFCC) onData(card func(cmd []byte)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.card = func(p Packet) {
		f.ntf(GIDCore, OIDCoreConnCredits, 0x01, 0x00, 0x01)
		card(p.Payload)
	}
}

type pipeRW struct {
	io.Reader
	io.Writer
	closers []io.Closer
}

func (p pipeRW) Close() error {
	for _, c := range p.closers {
		c.Close()
	}
	return nil
}

func newFake(t *testing.T, v2 bool) (*fakeNFCC, *NCI) { return newFakeEE(t, v2) }

func newFakeEE(t *testing.T, v2 bool, ee ...[]byte) (*fakeNFCC, *NCI) {
	return newFakeOf(t, v2, 0x04, ee...)
}

func newFakeOf(t *testing.T, v2 bool, maker byte, ee ...[]byte) (*fakeNFCC, *NCI) {
	return startFake(t, &fakeNFCC{v2: v2, ee: ee, maker: maker, lmrt: 512})
}

// startFake runs f and an NCI host on it.
func startFake(t *testing.T, f *fakeNFCC) (*fakeNFCC, *NCI) {
	hr, fw := io.Pipe()
	fr, hw := io.Pipe()
	f.fromHost, f.toHost = fr, fw
	go f.run()
	n, err := NewNCI(pipeRW{Reader: hr, Writer: hw, closers: []io.Closer{hr, hw, fr, fw}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	return f, n
}

func (f *fakeNFCC) send(p Packet) { _, _ = f.toHost.Write(p.Bytes()) }

func (f *fakeNFCC) rsp(gid, oid byte, pl ...byte) {
	f.send(Packet{MT: MTRsp, GID: gid, OID: oid, Payload: pl})
}

func (f *fakeNFCC) ntf(gid, oid byte, pl ...byte) {
	f.send(Packet{MT: MTNtf, GID: gid, OID: oid, Payload: pl})
}

func (f *fakeNFCC) run() {
	for {
		p, err := ReadPacket(f.fromHost)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.got = append(f.got, p)
		card := f.card
		f.mu.Unlock()
		if p.MT == MTData && card != nil {
			card(p)
		}
		if p.MT != MTCmd {
			continue
		}
		switch {
		case f.ctrl > 0 && len(p.Payload) > f.ctrl:
			// STATUS_SYNTAX_ERROR for a command longer than CORE_INIT_RSP said.
			f.rsp(p.GID, p.OID, 0x05)
		case p.GID == GIDCore && p.OID == OIDCoreReset && f.v2:
			f.rsp(GIDCore, OIDCoreReset, 0x00)
			f.ntf(GIDCore, OIDCoreReset, 0x02, 0x00, 0x20, f.maker, 0x00)
		case p.GID == GIDCore && p.OID == OIDCoreReset:
			f.rsp(GIDCore, OIDCoreReset, 0x00, 0x10, 0x00)
		case p.GID == GIDCore && p.OID == OIDCoreInit:
			f.rsp(GIDCore, OIDCoreInit, f.initRsp()...)
		case p.GID == GIDRF && p.OID == OIDRFListenRouting && len(p.Payload) >= 2:
			// STATUS_REJECTED for a table bigger than CORE_INIT_RSP said.
			f.table += len(p.Payload) - 2
			status := byte(0x00)
			if p.Payload[0] == 0x00 {
				if f.lmrt > 0 && f.table > f.lmrt {
					status = 0x01
				}
				f.table = 0
			}
			f.rsp(GIDRF, OIDRFListenRouting, status)
		case p.GID == GIDCore && p.OID == OIDCoreSetConfig:
			f.rsp(GIDCore, OIDCoreSetConfig, 0x00, 0x00)
		case p.GID == GIDRF && p.OID == OIDRFDeactivate:
			f.rsp(GIDRF, OIDRFDeactivate, 0x00)
			f.ntf(GIDRF, OIDRFDeactivate, p.Payload[0], 0x00)
		case p.GID == GIDEE && p.OID == OIDEEDiscover:
			f.rsp(GIDEE, OIDEEDiscover, 0x00, byte(len(f.ee)))
			for _, ee := range f.ee {
				f.ntf(GIDEE, OIDEEDiscover, ee...)
			}
		case p.GID == GIDEE && p.OID == OIDEEModeSet:
			f.rsp(GIDEE, OIDEEModeSet, 0x00)
			if f.v2 {
				f.ntf(GIDEE, OIDEEModeSet, 0x00)
			}
		default:
			f.rsp(p.GID, p.OID, 0x00)
		}
	}
}

// initRsp is CORE_INIT_RSP's payload: no features, one logical connection,
// a routing table of lmrt bytes, control packets of ctrl bytes (255 for 0)
// and the ISO-DEP interface, in each version's order (2.0 then gives the
// static HCI connection's payload and credits and the largest NFC-V frame,
// 1.0 the largest large parameter, the manufacturer and its four octets).
func (f *fakeNFCC) initRsp() []byte {
	if f.init != nil {
		return f.init
	}
	size, ctrl := []byte{byte(f.lmrt), byte(f.lmrt >> 8)}, byte(0xFF)
	if f.ctrl > 0 {
		ctrl = byte(f.ctrl)
	}
	if f.v2 {
		return append(append([]byte{0x00, 0, 0, 0, 0, 1}, size...), ctrl, 0xFF, 1, 0, 0, 1, IntfISODep, 0)
	}
	return append(append([]byte{0x00, 0, 0, 0, 0, 1, IntfISODep, 1}, size...), ctrl, 0x00, 0x01, f.maker, 0, 0, 0, 0)
}

// sent is what the host sent of this kind, as hex payloads.
func (f *fakeNFCC) sent(mt, gid, oid byte) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, p := range f.got {
		if p.MT == mt && (mt == MTData || p.GID == gid && p.OID == oid) {
			out = append(out, strings.ToUpper(hex.EncodeToString(p.Payload)))
		}
	}
	return out
}

func (f *fakeNFCC) waitSent(t *testing.T, mt, gid, oid byte, payload string) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		for _, s := range f.sent(mt, gid, oid) {
			if s == payload {
				return
			}
		}
	}
	t.Fatalf("the host never sent %X/%X %s; it sent %v", gid, oid, payload, f.sent(mt, gid, oid))
}

func nextEvent(t *testing.T, n *NCI) Event {
	t.Helper()
	select {
	case e := <-n.Events():
		return e
	case <-time.After(2 * time.Second):
		t.Fatal("no event")
	}
	return Event{}
}

func TestPacketBytes(t *testing.T) {
	if got := hex.EncodeToString(CoreReset(true).Bytes()); got != "20000100" {
		t.Fatalf("CORE_RESET_CMD is %s", got)
	}
	if got := hex.EncodeToString(RFDiscover(ListenA, ListenB).Bytes()); got != "2103050280018101" {
		t.Fatalf("RF_DISCOVER_CMD is %s", got)
	}
	d := Packet{MT: MTData, PBF: true, Conn: 0, Payload: []byte{0x90, 0x00}}
	p, err := ParsePacket(d.Bytes())
	if err != nil || p.MT != MTData || !p.PBF || p.Conn != 0 || !bytes.Equal(p.Payload, d.Payload) {
		t.Fatalf("data packet round trip: %+v %v", p, err)
	}
	if d.Bytes()[0] != 0x10 {
		t.Fatalf("a segmented data packet's first byte is %02X", d.Bytes()[0])
	}
	if _, err := ParsePacket([]byte{0x40, 0x00, 0x05, 0x00}); err == nil {
		t.Fatal("a packet shorter than its length parsed")
	}
}

func TestInit(t *testing.T) {
	for _, v2 := range []bool{true, false} {
		f, n := newFake(t, v2)
		f.waitSent(t, MTCmd, GIDCore, OIDCoreSetConfig, "01800101")
		init := f.sent(MTCmd, GIDCore, OIDCoreInit)
		want := map[bool]string{true: "0000", false: ""}[v2]
		if len(init) != 1 || init[0] != want {
			t.Fatalf("v2=%v: CORE_INIT_CMD payloads %v, want %q", v2, init, want)
		}
		if name := n.Info().Name; !strings.Contains(name, map[bool]string{true: "NCI 2.0", false: "NCI 1.0"}[v2]) {
			t.Fatalf("v2=%v: controller %q", v2, name)
		}
	}
}

func TestHCEExchange(t *testing.T) {
	f, n := newFake(t, true)
	aid := []byte{0xF0, 0x01, 0x02, 0x03, 0x04}
	if err := n.Present(&Identity{HCE: true, AIDs: [][]byte{aid}}); err != nil {
		t.Fatal(err)
	}
	f.waitSent(t, MTCmd, GIDCore, OIDCoreSetConfig, "023300320120")
	// NCI 2.0 §6.3.2: AID entries before the protocol's; the host's in
	// every switched-on state (39).
	f.waitSent(t, MTCmd, GIDRF, OIDRFListenRouting, "000202070039F0010203040103003904")
	f.waitSent(t, MTCmd, GIDRF, OIDRFDiscover, "0280018101")
	f.ntf(GIDRF, OIDRFFieldInfo, 0x01)
	if e := nextEvent(t, n); e.Type != EventField || !e.On {
		t.Fatalf("want the field on, got %+v", e)
	}
	f.ntf(GIDRF, OIDRFIntfActivated, 0x01, IntfISODep, ProtoISODep, ListenA, 16, 1, 0, ListenA, 0, 0, 0)
	if e := nextEvent(t, n); e.Type != EventActivated || !e.ISODep {
		t.Fatalf("want an ISO-DEP activation, got %+v", e)
	}
	sel := Select(aid)
	f.send(Packet{MT: MTData, PBF: true, Payload: sel[:4]})
	f.send(Packet{MT: MTData, Payload: sel[4:]})
	if e := nextEvent(t, n); e.Type != EventAPDU || !bytes.Equal(e.APDU, sel) {
		t.Fatalf("want the reassembled SELECT, got %+v", e)
	}
	resp := append(bytes.Repeat([]byte{0xAB}, 20), 0x90, 0x00)
	done := make(chan error, 1)
	go func() { done <- n.Respond(resp) }()
	f.waitSent(t, MTData, 0, 0, strings.ToUpper(hex.EncodeToString(resp[:16])))
	select {
	case err := <-done:
		t.Fatalf("the second segment went without a credit: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	f.ntf(GIDCore, OIDCoreConnCredits, 0x01, 0x00, 0x01)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// The fake notes a packet after reading it: Respond can return first.
	f.waitSent(t, MTData, 0, 0, strings.ToUpper(hex.EncodeToString(resp[16:])))
	data := f.sent(MTData, 0, 0)
	if len(data) != 2 || data[0]+data[1] != strings.ToUpper(hex.EncodeToString(resp)) {
		t.Fatalf("data sent: %v", data)
	}
	f.ntf(GIDRF, OIDRFDeactivate, DeactSleep, 0x01)
	if e := nextEvent(t, n); e.Type != EventDeactivated || !e.Sleep {
		t.Fatalf("want the reader's deselect, got %+v", e)
	}
}

func TestUIDCard(t *testing.T) {
	f, n := newFake(t, true)
	if err := n.Present(&Identity{UID: []byte{0x04, 0xD5, 0xE6, 0xF7}}); err != nil {
		t.Fatal(err)
	}
	f.waitSent(t, MTCmd, GIDCore, OIDCoreSetConfig, "02330404D5E6F7320108")
	f.waitSent(t, MTCmd, GIDRF, OIDRFDiscover, "018001")
	if err := n.Present(nil); err != nil {
		t.Fatal(err)
	}
	f.waitSent(t, MTCmd, GIDRF, OIDRFDeactivate, "00")
}

// A door card's UID with ISO-DEP besides it: the UID fixed, SAK 0x20, the
// AIDs routed to the host.
func TestDualIdentity(t *testing.T) {
	f, n := newFake(t, true)
	if err := n.Present(&Identity{UID: []byte{0x04, 0xD5, 0xE6, 0xF7}, HCE: true, AIDs: [][]byte{{0xF0, 1, 2, 3, 4}}}); err != nil {
		t.Fatal(err)
	}
	f.waitSent(t, MTCmd, GIDCore, OIDCoreSetConfig, "02330404D5E6F7320120")
	f.waitSent(t, MTCmd, GIDRF, OIDRFListenRouting, "000202070039F0010203040103003904")
	f.waitSent(t, MTCmd, GIDRF, OIDRFDiscover, "0280018101")
}

func TestReaderMode(t *testing.T) {
	f, n := newFake(t, true)
	if err := n.Present(&Identity{HCE: true}); err != nil {
		t.Fatal(err)
	}
	type res struct {
		tag Tag
		err error
	}
	done := make(chan res, 1)
	go func() {
		tag, err := n.Read(within(t, 2*time.Second))
		done <- res{tag, err}
	}()
	f.waitSent(t, MTCmd, GIDRF, OIDRFDiscover, "0200010101")
	tech := []byte{0x04, 0x00, 0x04, 0x04, 0xA1, 0xB2, 0xC3, 0x01, 0x08}
	f.ntf(GIDRF, OIDRFIntfActivated, append(append([]byte{0x01, IntfFrame, 0x80, PollA, 0xFF, 0x00, byte(len(tech))}, tech...), PollA, 0, 0, 0)...)
	r := <-done
	if r.err != nil || hex.EncodeToString(r.tag.UID) != "04a1b2c3" || r.tag.SAK != 0x08 || r.tag.ATQA != [2]byte{0x04, 0x00} {
		t.Fatalf("read %+v, %v", r.tag, r.err)
	}
	if got := f.sent(MTCmd, GIDRF, OIDRFDiscover); len(got) != 3 || got[2] != "0280018101" {
		t.Fatalf("after reading, the phone listens again as before: discovers %v", got)
	}
}

// The routing table in commands carrying at most the controller's control
// packet payload (255 where it gives none): 20 entries of 20 bytes go 12,
// 3 or 1 to a command, every entry whole and in order, More on all but
// the last. An entry longer than the payload goes alone rather than being
// lost; an empty table is one command.
func TestListenRoutingSplits(t *testing.T) {
	var rs []Route
	var entries []byte
	for i := 0; i < 20; i++ {
		r := AIDRoute(RouteDH, PowerSwitchedOn, bytes.Repeat([]byte{byte(i)}, 16))
		rs = append(rs, r)
		entries = append(append(entries, r.Type, byte(len(r.Value))), r.Value...)
	}
	for _, c := range []struct{ max, limit, cmds int }{{0, 255, 2}, {255, 255, 2}, {64, 64, 7}, {32, 32, 20}, {10, 22, 20}} {
		ps := ListenRouting(rs, c.max)
		if len(ps) != c.cmds {
			t.Fatalf("max %d: %d commands, want %d", c.max, len(ps), c.cmds)
		}
		var got []byte
		for i, p := range ps {
			if len(p.Payload) > c.limit {
				t.Fatalf("max %d: command %d carries %d bytes", c.max, i, len(p.Payload))
			}
			if more := p.Payload[0] == 0x01; more != (i < len(ps)-1) {
				t.Fatalf("max %d: command %d of %d: more=%v", c.max, i, len(ps), more)
			}
			got = append(got, p.Payload[2:]...)
		}
		if !bytes.Equal(got, entries) {
			t.Fatalf("max %d: entries sent % X, want % X", c.max, got, entries)
		}
	}
	if ps := ListenRouting(nil, 32); len(ps) != 1 || hex.EncodeToString(ps[0].Payload) != "0000" {
		t.Fatalf("an empty table: %v", ps)
	}
}

// A controller whose control packets carry at most 32 bytes of payload
// (CORE_INIT_RSP's Max Control Packet Payload Size, the least NCI allows)
// gets the routing table in commands that fit; the fake refuses a longer
// one. Five 7-byte AIDs (entries of 11 bytes) and ISO-DEP (5) go two
// entries to a command, in three, More on the first two; together they
// are the table a controller with 255-byte packets gets in one.
func TestNCIControlPacketSize(t *testing.T) {
	id := &Identity{HCE: true}
	for i := range 5 {
		id.AIDs = append(id.AIDs, []byte{0xF0, byte(i), 0x01, 0x02, 0x03, 0x04, 0x05})
	}
	for _, v2 := range []bool{true, false} {
		f, n := startFake(t, &fakeNFCC{v2: v2, ctrl: 32})
		if err := n.Present(id); err != nil {
			t.Fatalf("v2=%v: control packets of 32 bytes: %v, routing sent %v", v2, err, f.sent(MTCmd, GIDRF, OIDRFListenRouting))
		}
		small := f.sent(MTCmd, GIDRF, OIDRFListenRouting)
		f, n = startFake(t, &fakeNFCC{v2: v2})
		if err := n.Present(id); err != nil {
			t.Fatal(err)
		}
		whole := f.sent(MTCmd, GIDRF, OIDRFListenRouting)
		if len(small) != 3 || len(whole) != 1 {
			t.Fatalf("v2=%v: %d commands in 32 bytes, %d in 255; want 3 and 1", v2, len(small), len(whole))
		}
		entries := ""
		for i, p := range small {
			if want := []string{"0102", "0102", "0002"}[i]; len(p) > 64 || p[:4] != want {
				t.Fatalf("v2=%v: command %d is %s, want 32 bytes at most starting %s", v2, i, p, want)
			}
			entries += p[4:]
		}
		if whole[0] != "0006"+entries {
			t.Fatalf("v2=%v: entries %s, in one command %s", v2, entries, whole[0])
		}
	}
}

// The routing table against the room CORE_INIT_RSP gives it (Max Routing
// Table Size, each entry counted whole: type, length, route, power state,
// value): the eSE's AID (10 bytes), the host's (9) and ISO-DEP (5) take
// 24. A controller with room for 24 gets them byte by byte as before; one
// with room for 23 gets nothing: the host refuses the identity without
// stopping discovery or sending a command (the controller would refuse
// the table, and readers would get no answer at all), and the identity
// before goes on answering.
func TestNCIRoutingTableFits(t *testing.T) {
	purse, hce := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}, []byte{0xF0, 0x01, 0x02, 0x03, 0x04}
	host := &Identity{HCE: true, AIDs: [][]byte{hce}}
	both := &Identity{HCE: true, AIDs: [][]byte{hce}, SE: []OffHostAID{{AID: purse, Powers: PowersOf(ScreenOnUnlocked, ScreenOnLocked)}}}
	want := map[bool][2]string{
		true:  {"0003" + "0208C011F04651545241" + "02070039F001020304" + "0103003904", "0002" + "02070039F001020304" + "0103003904"},
		false: {"0003" + "0208C001F04651545241" + "02070001F001020304" + "0103000104", "0002" + "02070001F001020304" + "0103000104"},
	}
	for _, v2 := range []bool{true, false} {
		f, n := startFake(t, &fakeNFCC{v2: v2, maker: 0x04, ee: [][]byte{eseNtf}, lmrt: 24})
		if err := n.Present(both); err != nil {
			t.Fatalf("v2=%v: 24 bytes of routing in 24: %v", v2, err)
		}
		f.waitSent(t, MTCmd, GIDRF, OIDRFListenRouting, want[v2][0])

		f, n = startFake(t, &fakeNFCC{v2: v2, maker: 0x04, ee: [][]byte{eseNtf}, lmrt: 23})
		if err := n.Present(host); err != nil {
			t.Fatalf("v2=%v: 14 bytes of routing in 23: %v", v2, err)
		}
		f.waitSent(t, MTCmd, GIDRF, OIDRFDiscover, "0280018101")
		if err := n.Present(both); err == nil {
			t.Fatalf("v2=%v: 24 bytes of routing taken in 23", v2)
		}
		if got := f.sent(MTCmd, GIDRF, OIDRFListenRouting); len(got) != 1 || got[0] != want[v2][1] {
			t.Fatalf("v2=%v: routing sent %v, want the first identity's only", v2, got)
		}
		if got := f.sent(MTCmd, GIDRF, OIDRFDeactivate); len(got) != 0 {
			t.Fatalf("v2=%v: discovery stopped for a table that does not fit: %v", v2, got)
		}
		if err := n.SetPowerState(ScreenOffLocked); err != nil || len(f.sent(MTCmd, GIDRF, OIDRFListenRouting)) != 1 {
			t.Fatalf("v2=%v: the power state wrote a routing table (%v): %v", v2, err, f.sent(MTCmd, GIDRF, OIDRFListenRouting))
		}
	}
}
