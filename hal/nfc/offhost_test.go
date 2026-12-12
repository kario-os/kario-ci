package nfc

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// offHost is a secure element whose applet answers as card does; it
// counts the commands and the resets it got.
type offHost struct {
	mu     sync.Mutex
	card   func([]byte) []byte
	cmds   int
	resets int
}

func (o *offHost) Contactless(cmd []byte) []byte {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.cmds++
	return o.card(cmd)
}

func (o *offHost) Reset() {
	o.mu.Lock()
	o.resets++
	o.mu.Unlock()
}

func (o *offHost) seen() (int, int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.cmds, o.resets
}

func TestRoutesToTheSE(t *testing.T) {
	purse, hce := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}, []byte{0xF0, 0x01, 0x02, 0x03, 0x04, 0x05}
	balance := 500
	se := &offHost{card: func(apdu []byte) []byte {
		switch {
		case bytes.Equal(SelectAID(apdu), purse):
			return SWOK
		case bytes.Equal(apdu, GetBalance):
		case len(apdu) == 14 && apdu[1] == 0x54:
			balance -= int(binary.BigEndian.Uint32(apdu[5:9]))
		default:
			return SWNotFound
		}
		return append(binary.BigEndian.AppendUint32(nil, uint32(balance)), SWOK...)
	}}
	gate := func(aid []byte) TransitGate { return TransitGate{Name: "line 1", AID: aid, Fare: 200} }
	var host atomic.Int32
	toHost := func([]byte) []byte {
		host.Add(1)
		return SWNotFound
	}

	s := NewSim()
	if err := s.Present(&Identity{HCE: true, SE: everywhere(purse)}); err != ErrNoSE {
		t.Fatalf("AIDs routed to a secure element the controller does not have: %v", err)
	}
	s.SetSE(se)
	h := runHost(s, &Identity{HCE: true, AIDs: [][]byte{hce}, SE: everywhere(purse)}, toHost)
	if r := s.Tap(gate(purse), 300*time.Millisecond); !r.OK || r.Note != "balance 300" || !r.ISODep {
		t.Fatalf("the gate and the purse in the secure element: %+v", r)
	}
	if cmds, resets := se.seen(); host.Load() != 0 || cmds != 3 || resets != 1 {
		t.Fatalf("the host heard %d commands, the element %d (want 0 and 3), its field reset %d times", host.Load(), cmds, resets)
	}
	var told []string
	for end := time.Now().Add(time.Second); len(told) == 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		h.mu.Lock()
		told = slices.Clone(h.offHost)
		h.mu.Unlock()
	}
	if len(told) != 1 || told[0] != "f04651545241" {
		t.Fatalf("the host was told of the SELECTs the element answered: %v, want the purse's once", told)
	}
	if r := s.Tap(gate(hce), 300*time.Millisecond); r.OK || !strings.Contains(r.Note, "6A82") || host.Load() != 1 {
		t.Fatalf("an AID routed to the host reaches the host: %+v, the host heard %d", r, host.Load())
	}
	if cmds, _ := se.seen(); cmds != 3 {
		t.Fatalf("the element heard the host's AID: %d commands", cmds)
	}
	h.done()

	// Routed to the host from the next presentation on, the purse's AID no
	// longer reaches the element.
	s = NewSim()
	s.SetSE(se)
	h = runHost(s, &Identity{HCE: true}, toHost)
	if r := s.Tap(gate(purse), 300*time.Millisecond); r.OK || host.Load() != 2 {
		t.Fatalf("the purse's AID no longer routed to the element: %+v, the host heard %d", r, host.Load())
	}
	if cmds, _ := se.seen(); cmds != 3 {
		t.Fatalf("the element heard an AID routed to the host: %d commands", cmds)
	}
	h.done()

	// Only the element, no HCE: it answers with the host silent, and an AID
	// routed nowhere is not found.
	s = NewSim()
	s.SetSE(se)
	h = runHost(s, &Identity{SE: everywhere(purse)}, toHost)
	if r := s.Tap(gate(purse), 300*time.Millisecond); !r.OK || r.Note != "balance 100" {
		t.Fatalf("the element alone: %+v", r)
	}
	if r := s.Tap(gate(hce), 300*time.Millisecond); r.OK || !strings.Contains(r.Note, "6A82") || host.Load() != 2 {
		t.Fatalf("an AID routed nowhere without HCE: %+v, the host heard %d", r, host.Load())
	}
	h.done()
}

func everywhere(aid []byte) []OffHostAID { return []OffHostAID{{AID: aid, Powers: PowersAll}} }

func TestPowers(t *testing.T) {
	want := map[PowerState]Powers{ScreenOnUnlocked: 0x01, ScreenOffUnlocked: 0x08, ScreenOnLocked: 0x10, ScreenOffLocked: 0x20}
	all := Powers(0)
	for _, s := range PowerStates {
		if PowersOf(s) != want[s] || StateOf(s.ScreenOn(), s.Locked()) != s {
			t.Errorf("state %d: bit %02X, want %02X; screen on %v, locked %v", s, PowersOf(s), want[s], s.ScreenOn(), s.Locked())
		}
		all |= PowersOf(s)
	}
	if all != PowersAll || PowersOf(ScreenOnUnlocked, ScreenOnLocked).Has(ScreenOffLocked) {
		t.Fatalf("every state: %02X, want %02X", all, PowersAll)
	}
}

// The controller applies the element's routes in their power states by
// itself: with the screen off and the phone locked, the gate is paid
// from the element only when the route names that state; else it is
// refused with neither the element nor (without HCE) the host hearing a
// command, and with HCE the SELECT goes to the host, which refuses it.
func TestSERoutesFollowThePowerState(t *testing.T) {
	purse := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}
	balance := 500
	se := &offHost{card: func(apdu []byte) []byte {
		switch {
		case bytes.Equal(SelectAID(apdu), purse):
			return SWOK
		case bytes.Equal(apdu, GetBalance):
		case len(apdu) == 14 && apdu[1] == 0x54:
			balance -= int(binary.BigEndian.Uint32(apdu[5:9]))
		default:
			return SWNotFound
		}
		return append(binary.BigEndian.AppendUint32(nil, uint32(balance)), SWOK...)
	}}
	gate := TransitGate{Name: "line 1", AID: purse, Fare: 200}
	var host atomic.Int32
	toHost := func([]byte) []byte {
		host.Add(1)
		return SWNotFound
	}
	screenOn := []OffHostAID{{AID: purse, Powers: PowersOf(ScreenOnUnlocked, ScreenOnLocked)}}

	s := NewSim()
	s.SetSE(se)
	h := runHost(s, &Identity{SE: screenOn}, toHost)
	_ = s.SetPowerState(ScreenOffLocked)
	if r := s.Tap(gate, 300*time.Millisecond); r.OK || !strings.Contains(r.Note, "6A82") {
		t.Fatalf("screen off, the route only with the screen on: %+v", r)
	}
	if cmds, _ := se.seen(); cmds != 0 || host.Load() != 0 {
		t.Fatalf("a route left out of the state reached the element (%d commands) or the host (%d)", cmds, host.Load())
	}
	_ = s.SetPowerState(ScreenOnLocked)
	if r := s.Tap(gate, 300*time.Millisecond); !r.OK || r.Note != "balance 300" {
		t.Fatalf("screen on and locked, a state of the route: %+v", r)
	}
	h.done()

	s = NewSim()
	s.SetSE(se)
	_ = s.SetPowerState(ScreenOffUnlocked)
	h = runHost(s, &Identity{HCE: true, SE: screenOn}, toHost)
	if r := s.Tap(gate, 300*time.Millisecond); r.OK || host.Load() != 1 {
		t.Fatalf("with HCE, the SELECT of a route left out of the state: %+v, the host heard %d", r, host.Load())
	}
	if cmds, _ := se.seen(); cmds != 3 {
		t.Fatalf("the element heard %d commands, want the 3 of the paid tap", cmds)
	}
	h.done()

	s = NewSim()
	s.SetSE(se)
	balance = 1000
	h = runHost(s, &Identity{SE: everywhere(purse)}, toHost)
	for _, p := range PowerStates {
		_ = s.SetPowerState(p)
		if r := s.Tap(gate, 300*time.Millisecond); !r.OK {
			t.Fatalf("a route in every state, state %d: %+v", p, r)
		}
	}
	h.done()
}

// NFCEE_DISCOVER_NTF (NCI 2.0 §10.2): an HCI network's NFCEE, enabled and
// speaking HCI access (0x01), then an embedded SE: ID C0, disabled,
// speaking APDUs, one TLV (ATR bytes 3B 00), 2.0's power supply octet.
var (
	hciNtf = []byte{0x80, EEEnabled, 0x01, 0x01, 0x00, 0x01}
	eseNtf = []byte{0xC0, EEDisabled, 0x01, EEProtoAPDU, 0x01, 0x01, 0x02, 0x3B, 0x00, 0x01}
)

// A controller that lists one eSE: the host discovers it, enables it
// (NFCEE_MODE_SET, §10.3; on 2.0 waiting for its notification) and takes
// it as the element.
func TestNCIDiscoversTheSE(t *testing.T) {
	for _, v2 := range []bool{true, false} {
		f, n := newFakeEE(t, v2, hciNtf, eseNtf)
		if got, want := f.sent(MTCmd, GIDEE, OIDEEDiscover), map[bool]string{true: "", false: "01"}[v2]; len(got) != 1 || got[0] != want {
			t.Fatalf("v2=%v: NFCEE_DISCOVER_CMD payloads %v, want %q", v2, got, want)
		}
		if got := f.sent(MTCmd, GIDEE, OIDEEModeSet); len(got) != 1 || got[0] != "C001" {
			t.Fatalf("v2=%v: NFCEE_MODE_SET_CMD payloads %v, want C001 (enable the eSE only)", v2, got)
		}
		if info := n.Info(); !info.SE || !strings.Contains(info.Name, "NFCEE C0") {
			t.Fatalf("v2=%v: %+v", v2, info)
		}
	}
	if p := NFCEEModeSet(0xC0).Bytes(); hex.EncodeToString(p) != "220102c001" {
		t.Fatalf("NFCEE_MODE_SET_CMD is % X", p)
	}
}

// The routing entries, byte by byte against RF_SET_LISTEN_MODE_ROUTING_CMD
// (NCI 2.0 §6.3.2): More 00 (the last command), 3 entries, AID entries
// before the protocol's. An AID entry: type 02 (no qualifier bits), its
// length, the route, the power state, the AID. The purse's goes to the
// eSE (C0) with the screen on, unlocked or locked (bits 0 and 4: 11); the
// host's AID and ISO-DEP (protocol entry 01, 04) go to the host (00) in
// every switched-on state (39). The phone's state reaches the controller
// as CORE_SET_POWER_SUB_STATE_CMD (20 09 01, then 00 to 03).
func TestNCISERouting(t *testing.T) {
	purse, hce := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}, []byte{0xF0, 0x01, 0x02, 0x03, 0x04}
	id := &Identity{HCE: true, AIDs: [][]byte{hce}, SE: []OffHostAID{{AID: purse, Powers: PowersOf(ScreenOnUnlocked, ScreenOnLocked)}}}
	f, n := newFakeEE(t, true, eseNtf)
	if err := n.Present(id); err != nil {
		t.Fatal(err)
	}
	f.waitSent(t, MTCmd, GIDRF, OIDRFListenRouting, "0003"+"0208C011F04651545241"+"02070039F001020304"+"0103003904")
	if err := n.SetPowerState(ScreenOffLocked); err != nil {
		t.Fatal(err)
	}
	f.waitSent(t, MTCmd, GIDCore, OIDCorePowerSubState, "03")
	if p := CoreSetPowerSubState(ScreenOnLocked).Bytes(); hex.EncodeToString(p) != "20090102" {
		t.Fatalf("CORE_SET_POWER_SUB_STATE_CMD is % X", p)
	}
	if got := f.sent(MTCmd, GIDRF, OIDRFListenRouting); len(got) != 1 {
		t.Fatalf("NCI 2.0: the state changed the routing table: %v", got)
	}

	// NCI 1.0 has no sub-states: "switched on" (01) only, the element's
	// entries those of the state now, written again when it changes.
	f, n = newFakeEE(t, false, eseNtf)
	if err := n.Present(id); err != nil {
		t.Fatal(err)
	}
	f.waitSent(t, MTCmd, GIDRF, OIDRFListenRouting, "0003"+"0208C001F04651545241"+"02070001F001020304"+"0103000104")
	last := func() string {
		got := f.sent(MTCmd, GIDRF, OIDRFListenRouting)
		return got[len(got)-1]
	}
	if err := n.SetPowerState(ScreenOffLocked); err != nil {
		t.Fatal(err)
	}
	if got := last(); got != "0002"+"02070001F001020304"+"0103000104" {
		t.Fatalf("NCI 1.0, screen off: routing %s", got)
	}
	if err := n.SetPowerState(ScreenOnLocked); err != nil {
		t.Fatal(err)
	}
	if got := last(); got != "0003"+"0208C001F04651545241"+"02070001F001020304"+"0103000104" {
		t.Fatalf("NCI 1.0, screen on and locked: routing %s", got)
	}
	if got := f.sent(MTCmd, GIDCore, OIDCorePowerSubState); len(got) != 0 {
		t.Fatalf("NCI 1.0 got CORE_SET_POWER_SUB_STATE %v", got)
	}
}

// RF_NFCEE_ACTION_NTF with the trigger "SELECT with an AID" is all the
// host learns of a tap the element answers.
func TestNCIOffHostAction(t *testing.T) {
	f, n := newFakeEE(t, true, eseNtf)
	purse := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}
	f.ntf(GIDRF, OIDRFEEAction, append([]byte{0xC0, EETriggerSelect, byte(len(purse))}, purse...)...)
	if e := nextEvent(t, n); e.Type != EventOffHost || !bytes.Equal(e.AID, purse) {
		t.Fatalf("want the element's SELECT, got %+v", e)
	}
}

func TestNCIRefusesSERoutes(t *testing.T) {
	var n NCI
	if err := n.Present(&Identity{HCE: true, SE: everywhere([]byte{0xF0, 0x01})}); err != ErrNoSE {
		t.Fatalf("an NCI controller with no NFCEE enabled took AIDs for a secure element: %v", err)
	}
	f, c := newFake(t, true)
	if err := c.Present(&Identity{HCE: true, SE: everywhere([]byte{0xF0, 0x01})}); err != ErrNoSE || c.Info().SE {
		t.Fatalf("a controller that lists no NFCEE: %v, %+v", err, c.Info())
	}
	if err := c.SetPowerState(ScreenOffLocked); err != nil || len(f.sent(MTCmd, GIDCore, OIDCorePowerSubState)) != 0 {
		t.Fatalf("a controller without an element was told the power state: %v", err)
	}
}
