package nfc

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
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
	if len(told) != 1 || told[0] != "eSE1 f04651545241" {
		t.Fatalf("the host was told of the SELECTs the element answered: %v, want the purse's once, by eSE1", told)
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

// An element that gives a command no answer (an applet whose host process
// is stuck or gone, hal/se) is a mute card: the reader's wait runs out,
// as when the phone leaves the field, and the gate is not paid. So is one
// a MIFARE Classic reader's frame gets nothing from, and one mute from
// the SELECT on (a dormant applet) to a gate and to a payment terminal.
func TestMuteElement(t *testing.T) {
	purse := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}
	se := &offHost{card: func(apdu []byte) []byte {
		switch {
		case bytes.Equal(SelectAID(apdu), purse):
			return SWOK
		case bytes.Equal(apdu, GetBalance):
			return append(binary.BigEndian.AppendUint32(nil, 500), SWOK...)
		}
		return nil
	}}
	s := NewSim()
	s.SetSE(se)
	h := runHost(s, &Identity{SE: everywhere(purse)}, nil)
	if r := s.Tap(TransitGate{Name: "line 1", AID: purse, Fare: 200}, 300*time.Millisecond); r.OK || r.Note != ErrLost.Error() {
		t.Fatalf("a debit the element does not answer: %+v, want %q", r, ErrLost)
	}
	h.done()

	s = NewSim()
	s.SetSE(se)
	h = runHost(s, &Identity{Routes: []OffHostRoute{{Match: MatchNFCA, Powers: PowersAll, SE: ESE1}}}, nil)
	defer h.done()
	if r := s.Tap(nativeReader{Frame: true, Cmd: readBlock, Want: block}, 300*time.Millisecond); r.OK || !strings.Contains(r.Note, ErrLost.Error()) {
		t.Fatalf("a frame the element does not answer: %+v, want %q", r, ErrLost)
	}

	ppse, _ := hex.DecodeString(ppseHex)
	s = NewSim()
	s.SetSE(&offHost{card: func([]byte) []byte { return nil }})
	h2 := runHost(s, &Identity{SE: append(everywhere(purse), everywhere(ppse)...)}, nil)
	defer h2.done()
	for _, rd := range []Reader{TransitGate{Name: "line 1", AID: purse, Fare: 200}, PaymentTerminal{Name: "shop", AID: purse, Amount: 100}} {
		if r := s.Tap(rd, 300*time.Millisecond); r.OK || r.Note != ErrLost.Error() {
			t.Fatalf("%T at an element mute from the SELECT on: %+v, want %q", rd, r, ErrLost)
		}
	}
}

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

// purseSE is an element whose purse applet, selected as aid, answers the
// gate from balance and tells each debit (Transactor) with its fare.
type purseSE struct {
	*offHost
	aid  []byte
	news chan []byte
}

func newPurseSE(aid []byte, balance int) *purseSE {
	p := &purseSE{aid: aid, news: make(chan []byte, 8)}
	p.offHost = &offHost{card: func(apdu []byte) []byte {
		switch {
		case bytes.Equal(SelectAID(apdu), aid):
			return SWOK
		case bytes.Equal(apdu, GetBalance):
		case len(apdu) == 14 && apdu[1] == 0x54:
			fare := binary.BigEndian.Uint32(apdu[5:9])
			if int(fare) > balance {
				return SWInsufficient
			}
			balance -= int(fare)
			p.news <- binary.BigEndian.AppendUint32(nil, fare)
		default:
			return SWNotFound
		}
		return append(binary.BigEndian.AppendUint32(nil, uint32(balance)), SWOK...)
	}}
	return p
}

func (p *purseSE) Transaction() (aid, data []byte) {
	select {
	case d := <-p.news:
		return p.aid, d
	default:
		return nil, nil
	}
}

// heard waits for n of what the host was told elements answered.
func (h *host) heard(t *testing.T, n int) []string {
	t.Helper()
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		h.mu.Lock()
		got := slices.Clone(h.offHost)
		h.mu.Unlock()
		if len(got) >= n {
			return got
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.offHost)
}

// A phone with an eSE and a SIM over SWP: each card's AID goes to the
// element that holds it, which answers alone, and the host is told which
// one did; an AID for an element the controller does not have is
// refused, and so is one for an element taken away.
func TestRoutesToEachElement(t *testing.T) {
	transit, bank := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}, []byte{0xF0, 0x55, 0x50, 0x41, 0x59, 0x01}
	ese, sim := newPurseSE(transit, 500), newPurseSE(bank, 900)
	s := NewSim()
	s.SetSE(ese)
	s.SetElement(SIM1, sim)
	if info := s.Info(); !info.SE || !slices.Equal(info.Elements, []string{ESE1, SIM1}) {
		t.Fatalf("elements: %+v", info)
	}
	id := &Identity{SE: []OffHostAID{{AID: transit, Powers: PowersAll, SE: ESE1}, {AID: bank, Powers: PowersAll, SE: SIM1}}}
	h := runHost(s, id, nil)
	gate := func(aid []byte) TransitGate { return TransitGate{Name: "line 1", AID: aid, Fare: 200} }
	if r := s.Tap(gate(bank), 300*time.Millisecond); !r.OK || r.Note != "balance 700" {
		t.Fatalf("the card in the SIM: %+v", r)
	}
	if r := s.Tap(gate(transit), 300*time.Millisecond); !r.OK || r.Note != "balance 300" {
		t.Fatalf("the card in the eSE: %+v", r)
	}
	eseCmds, eseResets := ese.seen()
	simCmds, simResets := sim.seen()
	if eseCmds != 3 || simCmds != 3 || eseResets != 2 || simResets != 2 {
		t.Fatalf("the eSE heard %d commands, the SIM %d (want 3 each); fields reset %d and %d times (want 2)", eseCmds, simCmds, eseResets, simResets)
	}
	if got := h.heard(t, 2); !slices.Equal(got, []string{"SIM1 f05550415901", "eSE1 f04651545241"}) {
		t.Fatalf("the host was told %v", got)
	}
	h.done()
	if err := s.Present(&Identity{SE: []OffHostAID{{AID: bank, Powers: PowersAll, SE: SIM2}}}); err != ErrNoSE {
		t.Fatalf("an AID for a SIM the controller does not reach: %v", err)
	}
	s.SetElement(SIM1, nil)
	if err := s.Present(id); err != ErrNoSE || !slices.Equal(s.Info().Elements, []string{ESE1}) {
		t.Fatalf("the SIM taken away: %v, %+v", err, s.Info())
	}
}

// What an element's applet tells (EVT_TRANSACTION) reaches the host with
// the element's name, once for each debit; a refused debit tells nothing.
func TestSimTellsTransactions(t *testing.T) {
	transit := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}
	s := NewSim()
	sim := newPurseSE(transit, 300)
	s.SetElement(SIM1, sim)
	h := runHost(s, &Identity{SE: []OffHostAID{{AID: transit, Powers: PowersAll, SE: SIM1}}}, nil)
	defer h.done()
	gate := TransitGate{Name: "line 1", AID: transit, Fare: 200}
	if r := s.Tap(gate, 300*time.Millisecond); !r.OK {
		t.Fatalf("paid: %+v", r)
	}
	if r := s.Tap(gate, 300*time.Millisecond); r.OK {
		t.Fatalf("200 from 100: %+v", r)
	}
	h.heard(t, 2)
	h.mu.Lock()
	told := slices.Clone(h.told)
	h.mu.Unlock()
	if len(told) != 1 || told[0].SE != SIM1 || !bytes.Equal(told[0].AID, transit) || hex.EncodeToString(told[0].Data) != "000000c8" {
		t.Fatalf("transactions told: %+v", told)
	}
}

// NFCEE_DISCOVER_NTFs of an SN220 (NXP's IDs): the eSE (C0), the first
// SIM over SWP (80), both disabled and speaking APDUs, and a second SIM
// (81) removed.
var (
	uiccNtf  = []byte{0x80, EEDisabled, 0x01, EEProtoAPDU, 0x00, 0x01}
	uicc2Ntf = []byte{0x81, EERemoved, 0x01, EEProtoAPDU, 0x00, 0x01}
)

// The host enables every NFCEE that speaks APDUs and names it by the IDs
// of its maker's controllers: NXP's C0 eSE1, 80 SIM1; a removed one is
// left alone.
func TestNCIDiscoversEachElement(t *testing.T) {
	f, n := newFakeEE(t, true, eseNtf, uiccNtf, uicc2Ntf)
	if got := f.sent(MTCmd, GIDEE, OIDEEModeSet); !slices.Equal(got, []string{"C001", "8001"}) {
		t.Fatalf("NFCEE_MODE_SET_CMD payloads %v, want C001 and 8001", got)
	}
	info := n.Info()
	if !info.SE || !slices.Equal(info.Elements, []string{ESE1, SIM1}) || !strings.Contains(info.Name, "secure elements eSE1 (NFCEE C0), SIM1 (NFCEE 80)") {
		t.Fatalf("%+v", info)
	}
	if err := n.Present(&Identity{SE: []OffHostAID{{AID: []byte{0xF0, 1, 2, 3, 4}, Powers: PowersAll, SE: SIM2}}}); err != ErrNoSE {
		t.Fatalf("an AID for the removed SIM: %v", err)
	}
}

// The NFCEE IDs are the maker's, which NCI 2.0 gives in CORE_RESET_NTF
// and 1.0 in CORE_INIT_RSP: ST's controllers give the eSE 82 and the SIMs
// 81 and 85; another maker's first element is eSE1 and the next is named
// by its ID, which no card names.
func TestNCIElementNames(t *testing.T) {
	st := [][]byte{{0x81, EEEnabled, 0x01, EEProtoAPDU, 0x00, 0x01}, {0x82, EEEnabled, 0x01, EEProtoAPDU, 0x00, 0x01},
		{0x86, EEEnabled, 0x01, EEProtoAPDU, 0x00, 0x01}}
	for _, v2 := range []bool{true, false} {
		_, n := newFakeOf(t, v2, 0x02, st...)
		if got := n.Info().Elements; !slices.Equal(got, []string{SIM1, ESE1, "NFCEE 86"}) {
			t.Fatalf("v2=%v: ST's elements: %v", v2, got)
		}
		_, n = newFakeOf(t, v2, 0x99, uiccNtf, eseNtf)
		if got := n.Info().Elements; !slices.Equal(got, []string{ESE1, "NFCEE C0"}) {
			t.Fatalf("v2=%v: another maker's elements: %v", v2, got)
		}
		if err := n.Present(&Identity{SE: []OffHostAID{{AID: []byte{0xF0, 1, 2, 3, 4}, Powers: PowersAll, SE: SIM1}}}); err != ErrNoSE {
			t.Fatalf("v2=%v: SIM1 on a controller that names none: %v", v2, err)
		}
	}
}

// An NCI 1.0 NXP controller (its CORE_INIT_RSP, nxpInit, names the maker
// 04; no reset notification does) listing the SIM (80) before the eSE
// (C0): each is named by its ID, and the card in SIM1 is routed to the
// SIM, the eSE's to C0, both "switched on" (01). Taken for another
// maker's, the SIM would be eSE1 and the card in SIM1 refused.
func TestNCI10Maker(t *testing.T) {
	transit, bank := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}, []byte{0xF0, 0x55, 0x50, 0x41, 0x59, 0x01}
	f, n := startFake(t, &fakeNFCC{ee: [][]byte{uiccNtf, eseNtf}, init: nxpInit})
	info := n.Info()
	if !slices.Equal(info.Elements, []string{SIM1, ESE1}) || info.MaxRouting != 720 ||
		info.Name != "NCI 1.0 controller (manufacturer 04), secure elements SIM1 (NFCEE 80), eSE1 (NFCEE C0)" {
		t.Fatalf("%+v", info)
	}
	id := &Identity{SE: []OffHostAID{{AID: transit, Powers: PowersAll, SE: ESE1}, {AID: bank, Powers: PowersAll, SE: SIM1}}}
	if err := n.Present(id); err != nil {
		t.Fatalf("a card in SIM1: %v", err)
	}
	f.waitSent(t, MTCmd, GIDRF, OIDRFListenRouting, "0002"+"0208C001F04651545241"+"02088001F05550415901")
}

// Each element's AIDs go to its NFCEE, in the routing table's AID entries
// before the host's: the transit card's to the eSE (C0) with the screen
// on, the bank card's to the SIM (80) in every switched-on state (39).
func TestNCIRoutesToEachElement(t *testing.T) {
	transit, bank, hce := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}, []byte{0xF0, 0x55, 0x50, 0x41, 0x59, 0x01}, []byte{0xF0, 0x01, 0x02, 0x03, 0x04}
	id := &Identity{HCE: true, AIDs: [][]byte{hce}, SE: []OffHostAID{
		{AID: transit, Powers: PowersOf(ScreenOnUnlocked, ScreenOnLocked), SE: ESE1}, {AID: bank, Powers: PowersAll, SE: SIM1}}}
	f, n := newFakeEE(t, true, eseNtf, uiccNtf)
	if err := n.Present(id); err != nil {
		t.Fatal(err)
	}
	f.waitSent(t, MTCmd, GIDRF, OIDRFListenRouting, "0004"+"0208C011F04651545241"+"02088039F05550415901"+"02070039F001020304"+"0103003904")
}

// RF_NFCEE_ACTION_NTF names the NFCEE: the host learns which element a
// reader selected, which one a route by ISO-DEP ("RF protocol" 04) or
// NFC-A ("RF technology" 00) sent a reader to (other protocols and
// technologies, no route a card asks for, tell nothing), and what an
// applet told ("application initiation", the AID in tag 81 and its
// parameters in tag 82); a TLV cut short or no AID tells nothing.
func TestNCIElementActions(t *testing.T) {
	f, n := newFakeEE(t, true, eseNtf, uiccNtf)
	bank := []byte{0xF0, 0x55, 0x50, 0x41, 0x59, 0x01}
	f.ntf(GIDRF, OIDRFEEAction, append([]byte{0x80, EETriggerSelect, byte(len(bank))}, bank...)...)
	if e := nextEvent(t, n); e.Type != EventOffHost || e.SE != SIM1 || !bytes.Equal(e.AID, bank) {
		t.Fatalf("want the SIM's SELECT, got %+v", e)
	}
	told := append(append([]byte{EETagAID, byte(len(bank))}, bank...), EETagParameters, 0x03, 0x01, 0x02, 0x03)
	f.ntf(GIDRF, OIDRFEEAction, append([]byte{0x80, EETriggerAppInit, byte(len(told) - 1)}, told[:len(told)-1]...)...)
	f.ntf(GIDRF, OIDRFEEAction, 0xC0, EETriggerAppInit, 0x03, EETagParameters, 0x01, 0x00)
	f.ntf(GIDRF, OIDRFEEAction, append([]byte{0x80, EETriggerAppInit, byte(len(told))}, told...)...)
	if e := nextEvent(t, n); e.Type != EventTransaction || e.SE != SIM1 || !bytes.Equal(e.AID, bank) || hex.EncodeToString(e.Data) != "010203" {
		t.Fatalf("want the SIM's applet's transaction (the cut one and the one without an AID dropped), got %+v", e)
	}
	long := append(append([]byte{EETagAID, byte(len(bank))}, bank...), append([]byte{EETagParameters, 0x81, 0x80}, bytes.Repeat([]byte{0xAB}, 0x80)...)...)
	f.ntf(GIDRF, OIDRFEEAction, append([]byte{0xC0, EETriggerAppInit, byte(len(long))}, long...)...)
	if e := nextEvent(t, n); e.Type != EventTransaction || e.SE != ESE1 || len(e.Data) != 0x80 {
		t.Fatalf("want the eSE's transaction with 128 bytes of parameters, got %+v", e)
	}
	f.ntf(GIDRF, OIDRFEEAction, 0xC0, EETriggerProtocol, 0x01, 0x03)
	f.ntf(GIDRF, OIDRFEEAction, 0xC0, EETriggerProtocol, 0x01, ProtoISODep)
	if e := nextEvent(t, n); e.Type != EventOffHost || e.SE != ESE1 || e.AID != nil || e.Match != MatchISODep {
		t.Fatalf("want ISO-DEP's route to the eSE (T3T's dropped), got %+v", e)
	}
	f.ntf(GIDRF, OIDRFEEAction, 0x80, EETriggerTech, 0x01, 0x02)
	f.ntf(GIDRF, OIDRFEEAction, 0x80, EETriggerTech, 0x00)
	f.ntf(GIDRF, OIDRFEEAction, 0x80, EETriggerTech, 0x01, TechA)
	if e := nextEvent(t, n); e.Type != EventOffHost || e.SE != SIM1 || e.AID != nil || e.Match != MatchNFCA {
		t.Fatalf("want NFC-A's route to the SIM (NFC-F's and one without data dropped), got %+v", e)
	}
}

// What readers that select no AID send: a DESFire-like card's GetVersion
// (an ISO-DEP command, answered with the first part and 91 AF) and a
// MIFARE Classic-like card's READ of block 4 (an NFC-A frame, answered
// with its 16 bytes).
var (
	getVersion = []byte{0x90, 0x60, 0x00, 0x00, 0x00}
	version    = []byte{0x04, 0x01, 0x01, 0x01, 0x00, 0x1A, 0x05, 0x91, 0xAF}
	readBlock  = []byte{0x30, 0x04}
	block      = bytes.Repeat([]byte{0x4B}, 16)
)

// nativeReader sends Cmd to a card that speaks ISO-DEP (ISO) or not and
// wants Want back; Frame: as an NFC-A frame, never asking for ISO-DEP,
// whatever the card speaks.
type nativeReader struct {
	ISO, Frame bool
	Cmd, Want  []byte
}

func (r nativeReader) Loop() []PollingFrame { return loop(HintAccess, "native", FrameA) }

func (r nativeReader) Talk(c Link) (bool, string) {
	send := c.Transceive
	switch {
	case r.Frame:
		send = c.Frame
	case c.ISODep() != r.ISO:
		c.Repoll()
		return false, fmt.Sprintf("ISO-DEP %v", c.ISODep())
	}
	got, err := send(r.Cmd)
	if err != nil || !bytes.Equal(got, r.Want) {
		return false, fmt.Sprintf("answered % X (%v)", got, err)
	}
	c.Halt()
	return true, "read"
}

// routeNames name a route that sent a reader to an element in what the
// test host was told.
var routeNames = map[Match]string{MatchNFCA: "nfc-a", MatchISODep: "iso-dep", MatchFeliCa: "felica"}

// The simulated controller follows the routes as a controller its table:
// a reader that selects no AID reaches the element ISO-DEP (or, sending
// NFC-A frames, NFC-A) is routed to, in the states of the route, with the
// host hearing nothing but that a route sent it there; each SELECT an
// element gets is told. With ISO-DEP to an element the host keeps its own
// AIDs, an AID with no entry goes to the element and an element's AID to
// its element; HCE's ISO-DEP comes before NFC-A's route (protocols before
// technologies), NFC-A's takes an ISO-DEP command no protocol entry
// takes, and a reader that never asks for ISO-DEP (Frame) reaches NFC-A's
// element beside HCE, nothing without it. Without routes, as before:
// native commands reach the host, NFC-A frames nothing.
func TestSimRoutesByTechnology(t *testing.T) {
	purse, hce, unknown := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}, []byte{0xF0, 0x01, 0x02, 0x03, 0x04}, []byte{0xF0, 0xFF, 0xFF, 0xFF, 0xFF}
	card := func(apdu []byte) []byte {
		switch {
		case bytes.Equal(apdu, getVersion):
			return version
		case bytes.Equal(apdu, readBlock):
			return block
		case bytes.Equal(SelectAID(apdu), purse):
			return SWOK
		}
		return SWNotFound
	}
	ese, sim := &offHost{card: card}, &offHost{card: card}
	var host atomic.Int32
	toHost := func(apdu []byte) []byte {
		host.Add(1)
		if bytes.Equal(SelectAID(apdu), hce) {
			return SWOK
		}
		return SWNotFound
	}
	heard := func() [3]int {
		e, _ := ese.seen()
		s, _ := sim.seen()
		return [3]int{int(host.Load()), e, s}
	}
	iso, frame := nativeReader{ISO: true, Cmd: getVersion, Want: version}, nativeReader{Cmd: readBlock, Want: block}
	mifare := nativeReader{Frame: true, Cmd: readBlock, Want: block}
	sel := func(aid, want []byte) nativeReader { return nativeReader{ISO: true, Cmd: Select(aid), Want: want} }
	isoToESE, nfcAToSIM := OffHostRoute{Match: MatchISODep, Powers: PowersAll, SE: ESE1}, OffHostRoute{Match: MatchNFCA, Powers: PowersAll, SE: SIM1}
	purseInSIM := []OffHostAID{{AID: purse, Powers: PowersAll, SE: SIM1}}
	beside := &Identity{HCE: true, AIDs: [][]byte{hce}, SE: purseInSIM, Routes: []OffHostRoute{isoToESE}}
	screenOn := &Identity{HCE: true, AIDs: [][]byte{hce}, Routes: []OffHostRoute{{Match: MatchISODep, Powers: PowersOf(ScreenOnUnlocked), SE: ESE1}}}
	for _, c := range []struct {
		name  string
		id    *Identity
		power PowerState
		r     nativeReader
		ok    bool
		// the commands the host, the eSE and the SIM heard; the SELECTs
		// the host was told elements answered.
		heard [3]int
		told  []string
	}{
		{"ISO-DEP to the eSE", &Identity{Routes: []OffHostRoute{isoToESE}}, ScreenOnUnlocked, iso, true, [3]int{0, 1, 0}, []string{"eSE1 iso-dep"}},
		{"NFC-A to the SIM", &Identity{Routes: []OffHostRoute{nfcAToSIM}}, ScreenOnUnlocked, frame, true, [3]int{0, 0, 1}, []string{"SIM1 nfc-a"}},
		{"the host's AID beside ISO-DEP to the eSE", beside, ScreenOnUnlocked, sel(hce, SWOK), true, [3]int{1, 0, 0}, nil},
		{"an element's AID before ISO-DEP's route", beside, ScreenOnUnlocked, sel(purse, SWOK), true, [3]int{0, 0, 1}, []string{"SIM1 f04651545241"}},
		{"an AID with no entry to ISO-DEP's element", beside, ScreenOnUnlocked, sel(unknown, SWNotFound), true, [3]int{0, 1, 0}, []string{"eSE1 f0ffffffff"}},
		{"a native command to ISO-DEP's element beside HCE", beside, ScreenOnUnlocked, iso, true, [3]int{0, 1, 0}, []string{"eSE1 iso-dep"}},
		{"ISO-DEP's route in a state it leaves out", screenOn, ScreenOffLocked, iso, false, [3]int{0, 0, 0}, nil},
		{"the host's AID in that state", screenOn, ScreenOffLocked, sel(hce, SWOK), true, [3]int{1, 0, 0}, nil},
		{"ISO-DEP's route in its state", screenOn, ScreenOnUnlocked, iso, true, [3]int{0, 1, 0}, []string{"eSE1 iso-dep"}},
		{"HCE before NFC-A's route", &Identity{HCE: true, Routes: []OffHostRoute{nfcAToSIM}}, ScreenOnUnlocked, iso, false, [3]int{1, 0, 0}, nil},
		{"NFC-A's route takes what no protocol entry takes", &Identity{SE: purseInSIM, Routes: []OffHostRoute{{Match: MatchNFCA, Powers: PowersAll, SE: ESE1}}},
			ScreenOnUnlocked, iso, true, [3]int{0, 1, 0}, []string{"eSE1 nfc-a"}},
		{"NFC-A's route in a state it leaves out", &Identity{Routes: []OffHostRoute{{Match: MatchNFCA, Powers: PowersOf(ScreenOnUnlocked), SE: SIM1}}},
			ScreenOffLocked, frame, false, [3]int{0, 0, 0}, nil},
		{"a frame beside HCE by NFC-A's route", &Identity{HCE: true, AIDs: [][]byte{hce}, Routes: []OffHostRoute{nfcAToSIM}}, ScreenOnUnlocked, mifare, true,
			[3]int{0, 0, 1}, []string{"SIM1 nfc-a"}},
		{"a frame beside ISO-DEP to the eSE by NFC-A's route", &Identity{HCE: true, Routes: []OffHostRoute{isoToESE, nfcAToSIM}}, ScreenOnUnlocked, mifare, true,
			[3]int{0, 0, 1}, []string{"SIM1 nfc-a"}},
		{"a frame beside HCE without NFC-A's route", &Identity{HCE: true, AIDs: [][]byte{hce}, Routes: []OffHostRoute{isoToESE}}, ScreenOnUnlocked, mifare, false,
			[3]int{0, 0, 0}, nil},
		{"a UID card, no routes", &Identity{UID: []byte{0x04, 0xA1, 0xB2, 0xC3}}, ScreenOnUnlocked, frame, false, [3]int{0, 0, 0}, nil},
		{"HCE, no routes", &Identity{HCE: true}, ScreenOnUnlocked, iso, false, [3]int{1, 0, 0}, nil},
	} {
		s := NewSim()
		s.SetSE(ese)
		s.SetElement(SIM1, sim)
		_ = s.SetPowerState(c.power)
		h := runHost(s, c.id, toHost)
		before := heard()
		r := s.Tap(c.r, 300*time.Millisecond)
		after := heard()
		got := [3]int{after[0] - before[0], after[1] - before[1], after[2] - before[2]}
		told := h.caughtUp(t)
		h.done()
		if r.OK != c.ok || got != c.heard || !slices.Equal(told, c.told) {
			t.Errorf("%s: %+v; the host, the eSE and the SIM heard %v (want %v), the host was told %v (want %v)", c.name, r, got, c.heard, told, c.told)
		}
	}
}

// caughtUp is what the host was told elements answered, once it has had
// every event sent before.
func (h *host) caughtUp(t *testing.T) []string {
	t.Helper()
	h.s.emit(Event{Type: EventFrame, Frame: PollingFrame{Type: FrameCustom, Data: []byte("caught up")}})
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		h.mu.Lock()
		n, told := len(h.frames), slices.Clone(h.offHost)
		done := n > 0 && string(h.frames[n-1].Data) == "caught up"
		h.mu.Unlock()
		if done {
			return told
		}
	}
	t.Fatal("the host never caught up with the controller's events")
	return nil
}
