package nfc

import (
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// nxpInit is the CORE_INIT_RSP payload an NCI 1.0 NXP controller sent:
// the status, four octets of features, eight RF interfaces, two logical
// connections, a routing table of D0 02 (720 bytes), control packets of
// FF (255 bytes), large parameters of 02 00, the manufacturer 04 (NXP)
// and its four octets.
var nxpInit, _ = hex.DecodeString("00031E0300" + "08" + "0001020380818283" + "02" + "D002" + "FF" + "0200" + "04" + "881001A0")

// Max Routing Table Size where each version's CORE_INIT_RSP has it: the
// NXP controller's 1.0 response (720 bytes), a 2.0 one (one logical
// connection, then F4 01: 500), the fake's of both versions, and
// responses cut short.
func TestMaxRoutingSize(t *testing.T) {
	nxp := nxpInit
	v2, _ := hex.DecodeString("0000000000" + "01" + "F401" + "FF" + "FF" + "01" + "0000" + "01" + "0200")
	for _, c := range []struct {
		pl   []byte
		v2   bool
		want int
	}{
		{nxp, false, 720},
		{v2, true, 500},
		{(&fakeNFCC{v2: true, lmrt: 512}).initRsp(), true, 512},
		{(&fakeNFCC{lmrt: 300}).initRsp(), false, 300},
		{nil, true, 0},
		{v2[:7], true, 0},
		{nxp[:16], false, 0},
		{nxp[:5], false, 0},
	} {
		if got := MaxRoutingSize(c.pl, c.v2); got != c.want {
			t.Errorf("v2=%v % X: %d, want %d", c.v2, c.pl, got, c.want)
		}
	}
}

// Max Control Packet Payload Size right after Max Routing Table Size on
// both versions: the NXP controller's 255, the same response giving 40
// (64 bytes) after its eight RF interfaces, a 2.0 response's 20 (32) and
// the fakes'; 255 for a response giving 0 or cut short before it.
func TestMaxControlSize(t *testing.T) {
	nxp40 := slices.Clone(nxpInit)
	nxp40[17] = 0x40
	v2, _ := hex.DecodeString("0000000000" + "01" + "F401" + "20" + "FF" + "01" + "0000" + "01" + "0200")
	for _, c := range []struct {
		pl   []byte
		v2   bool
		want int
	}{
		{nxpInit, false, 255},
		{nxp40, false, 64},
		{v2, true, 32},
		{(&fakeNFCC{v2: true, ctrl: 48}).initRsp(), true, 48},
		{(&fakeNFCC{ctrl: 48}).initRsp(), false, 48},
		{(&fakeNFCC{v2: true}).initRsp(), true, 255},
		{append(slices.Clone(nxpInit[:17]), 0x00), false, 255},
		{nxpInit[:17], false, 255},
		{v2[:8], true, 255},
		{nil, true, 255},
	} {
		if got := MaxControlSize(c.pl, c.v2); got != c.want {
			t.Errorf("v2=%v % X: %d, want %d", c.v2, c.pl, got, c.want)
		}
	}
}

// The Manufacturer ID an NCI 1.0 CORE_INIT_RSP gives after Max Size for
// Large Parameters: NXP's 04, the fake's; none (0) cut short before it.
func TestInitManufacturer(t *testing.T) {
	for _, c := range []struct {
		pl   []byte
		want byte
	}{
		{nxpInit, 0x04},
		{(&fakeNFCC{maker: 0x02}).initRsp(), 0x02},
		{nxpInit[:20], 0},
		{nxpInit[:5], 0},
		{nil, 0},
	} {
		if got := InitManufacturer(c.pl); got != c.want {
			t.Errorf("% X: %02X, want %02X", c.pl, got, c.want)
		}
	}
}

// RoutingSize is what the controller gets: the bytes of entries in the
// RF_SET_LISTEN_MODE_ROUTING commands sent for the identity, on 2.0 and on
// 1.0 in a state the element's route applies in; in a state it does not,
// 1.0 writes less. The eSE's AID takes 10 bytes, the host's two 9 and 10,
// ISO-DEP 5. A UID card has no table.
func TestRoutingSize(t *testing.T) {
	transit, bank, hce := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}, []byte{0xF0, 0x55, 0x50, 0x41, 0x59, 0x01}, []byte{0xF0, 0x01, 0x02, 0x03, 0x04}
	id := &Identity{HCE: true, AIDs: [][]byte{hce, bank}, SE: []OffHostAID{{AID: transit, Powers: PowersOf(ScreenOnUnlocked, ScreenOnLocked)}}}
	if got := RoutingSize(id); got != 34 {
		t.Fatalf("RoutingSize %d, want 34", got)
	}
	for _, v2 := range []bool{true, false} {
		f, n := newFakeEE(t, v2, eseNtf)
		if err := n.Present(id); err != nil {
			t.Fatal(err)
		}
		if err := n.SetPowerState(ScreenOffLocked); err != nil {
			t.Fatal(err)
		}
		var sizes []int
		for _, p := range f.sent(MTCmd, GIDRF, OIDRFListenRouting) {
			sizes = append(sizes, len(p)/2-2)
		}
		want := map[bool][]int{true: {34}, false: {34, 24}}[v2]
		if !slices.Equal(sizes, want) {
			t.Fatalf("v2=%v: tables of %v bytes sent, want %v", v2, sizes, want)
		}
	}
	for _, x := range []*Identity{nil, {UID: []byte{0x04, 0xA1, 0xB2, 0xC3}}, {HCE: true}} {
		if got, want := RoutingSize(x), map[bool]int{false: 0, true: 5}[x != nil && x.HCE]; got != want {
			t.Errorf("%+v: %d, want %d", x, got, want)
		}
	}
}

// Info().MaxRouting is the size CORE_INIT_RSP gives on each version. A
// table bigger than it is ErrRoutingFull; one as big goes, in two commands
// here; a controller that gives no size (0) takes any table, as before.
func TestNCIMaxRouting(t *testing.T) {
	big := &Identity{HCE: true}
	for i := range 40 {
		big.AIDs = append(big.AIDs, []byte{0xF0, byte(i), 0x01, 0x02, 0x03, 0x04, 0x05, 0x06})
	}
	if RoutingSize(big) != 485 {
		t.Fatalf("RoutingSize %d, want 485", RoutingSize(big))
	}
	for _, v2 := range []bool{true, false} {
		for _, size := range []int{0, 484, 485, 720} {
			f, n := startFake(t, &fakeNFCC{v2: v2, maker: 0x04, lmrt: size})
			if got := n.Info().MaxRouting; got != size {
				t.Fatalf("v2=%v: Info().MaxRouting %d, want %d", v2, got, size)
			}
			err := n.Present(big)
			sent := f.sent(MTCmd, GIDRF, OIDRFListenRouting)
			if size == 484 {
				if !errors.Is(err, ErrRoutingFull) || len(sent) != 0 {
					t.Fatalf("v2=%v: 485 bytes in 484: %v, sent %d commands", v2, err, len(sent))
				}
				continue
			}
			if err != nil || len(sent) != 2 || !strings.HasPrefix(sent[0], "01") || !strings.HasPrefix(sent[1], "00") {
				t.Fatalf("v2=%v: 485 bytes in %d: %v, sent %v", v2, size, err, sent)
			}
		}
	}
}

// routedID has an eSE card's AID, a host AID and routes in the order an
// identity may list them, not NCI's: NFC-A to the element ese, FeliCa
// system code 88B4 to sim with the screen on and unlocked, ISO-DEP to sim
// with the screen on, 0003 to ese, then a second NFC-A and a second 88B4
// the first ones take.
func routedID(ese, sim string) *Identity {
	on := PowersOf(ScreenOnUnlocked, ScreenOnLocked)
	return &Identity{HCE: true, AIDs: [][]byte{{0xF0, 0x01, 0x02, 0x03, 0x04}},
		SE: []OffHostAID{{AID: []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}, Powers: on, SE: ese}},
		Routes: []OffHostRoute{
			{Match: MatchNFCA, Powers: PowersAll, SE: ese},
			{Match: MatchFeliCa, SystemCode: 0x88B4, Powers: PowersOf(ScreenOnUnlocked), SE: sim},
			{Match: MatchISODep, Powers: on, SE: sim},
			{Match: MatchFeliCa, SystemCode: 0x0003, Powers: PowersAll, SE: ese},
			{Match: MatchNFCA, Powers: on, SE: sim},
			{Match: MatchFeliCa, SystemCode: 0x88B4, Powers: PowersAll, SE: ese},
		}}
}

// The routes byte by byte (NCI 2.0 §6.3: technology entries 00, protocol
// 01, AID 02, system code 03), after the AIDs in NCI's order: system
// codes (route, power state, the code's most significant octet first),
// protocols (ISO-DEP 04), technologies (NFC-A 00). ISO-DEP goes to the
// SIM (80) in place of the host; the second NFC-A and 88B4 are dropped.
// On 2.0: six entries in their routes' power states (11 screen on, 01 on
// and unlocked, 39 every state) and NFC-F listened on for the system
// codes. On 1.0: no system codes, every entry "switched on" (01), the
// element's those of the state now: screen off and locked leaves the
// host's AID and NFC-A, and no ISO-DEP entry (the SIM holds it, in a
// state its route leaves out too). An identity with routes only is no
// ISO-DEP card (SAK 08) and listens on NFC-A, but writes its table, an
// empty one where 1.0's state leaves none, so that the one before stops
// routing.
func TestNCIRoutesByTechnology(t *testing.T) {
	for _, v2 := range []bool{true, false} {
		want := map[bool]struct{ table, off, discover, only string }{
			true: {"0006" + "0208C011F04651545241" + "02070039F001020304" + "0304800188B4" + "0304C0390003" + "0103801104" + "0003C03900",
				"", "03800181018201", "00010003C01100"},
			false: {"0004" + "0208C001F04651545241" + "02070001F001020304" + "0103800104" + "0003C00100",
				"0002" + "02070001F001020304" + "0003C00100", "0280018101", "0000"},
		}[v2]
		// NXP's names on 2.0; 1.0 gives no maker: eSE1 and "NFCEE 80".
		f, n := newFakeEE(t, v2, eseNtf, uiccNtf)
		els := n.Info().Elements
		if len(els) != 2 {
			t.Fatalf("v2=%v: elements %v", v2, els)
		}
		if err := n.Present(routedID(els[0], els[1])); err != nil {
			t.Fatalf("v2=%v: %v", v2, err)
		}
		last := func(oid byte) string {
			got := f.sent(MTCmd, GIDRF, oid)
			if len(got) == 0 {
				return ""
			}
			return got[len(got)-1]
		}
		f.waitSent(t, MTCmd, GIDCore, OIDCoreSetConfig, "023300320120")
		if got := last(OIDRFListenRouting); got != want.table {
			t.Fatalf("v2=%v: routing %s, want %s", v2, got, want.table)
		}
		if got := last(OIDRFDiscover); got != want.discover {
			t.Fatalf("v2=%v: discovery %s, want %s", v2, got, want.discover)
		}
		if err := n.SetPowerState(ScreenOffLocked); err != nil {
			t.Fatal(err)
		}
		if got := f.sent(MTCmd, GIDRF, OIDRFListenRouting); v2 && len(got) != 1 || !v2 && (len(got) != 2 || got[1] != want.off) {
			t.Fatalf("v2=%v: screen off and locked, routing %v, want the first then %q", v2, got, want.off)
		}
		only := &Identity{Routes: []OffHostRoute{{Match: MatchNFCA, Powers: PowersOf(ScreenOnUnlocked, ScreenOnLocked), SE: els[0]}}}
		if err := n.Present(only); err != nil {
			t.Fatalf("v2=%v: routes only: %v", v2, err)
		}
		if got := f.sent(MTCmd, GIDCore, OIDCoreSetConfig); got[len(got)-1] != "023300320108" {
			t.Fatalf("v2=%v: routes only, configured %v", v2, got)
		}
		if got, discover := last(OIDRFListenRouting), last(OIDRFDiscover); got != want.only || discover != "018001" {
			t.Fatalf("v2=%v: routes only, routing %s (want %s), discovery %s", v2, got, want.only, discover)
		}
	}
}

// The routes count in the table's size as NCI counts them: a technology
// or protocol entry 5 bytes, a system code entry 6; ISO-DEP to an element
// takes the host's place, no more; a route a route before takes counts
// nothing. routedID's table takes 41 bytes: a controller holding 41 gets
// it on each version (1.0's is smaller), one holding 40 gets nothing.
func TestRoutingSizeWithRoutes(t *testing.T) {
	for _, c := range []struct {
		name string
		id   *Identity
		want int
	}{
		{"NFC-A", &Identity{Routes: []OffHostRoute{{Match: MatchNFCA, Powers: PowersAll}}}, 5},
		{"ISO-DEP", &Identity{Routes: []OffHostRoute{{Match: MatchISODep, Powers: PowersAll}}}, 5},
		{"ISO-DEP beside HCE", &Identity{HCE: true, Routes: []OffHostRoute{{Match: MatchISODep, Powers: PowersAll}}}, 5},
		{"a system code", &Identity{Routes: []OffHostRoute{{Match: MatchFeliCa, SystemCode: 0x0003, Powers: PowersAll}}}, 6},
		{"routes taken before", &Identity{Routes: []OffHostRoute{{Match: MatchNFCA}, {Match: MatchNFCA, SE: SIM1},
			{Match: MatchFeliCa, SystemCode: 0x0003}, {Match: MatchFeliCa, SystemCode: 0x0003, SE: SIM1}, {Match: MatchFeliCa, SystemCode: 0xFE00}}}, 17},
		{"routedID", routedID(ESE1, SIM1), 41},
	} {
		if got := RoutingSize(c.id); got != c.want {
			t.Errorf("%s: %d bytes, want %d", c.name, got, c.want)
		}
	}
	for _, v2 := range []bool{true, false} {
		for _, size := range []int{40, 41} {
			f, n := startFake(t, &fakeNFCC{v2: v2, maker: 0x04, ee: [][]byte{eseNtf, uiccNtf}, lmrt: size})
			els := n.Info().Elements
			err := n.Present(routedID(els[0], els[1]))
			sent := f.sent(MTCmd, GIDRF, OIDRFListenRouting)
			if size == 40 && (!errors.Is(err, ErrRoutingFull) || len(sent) != 0) || size == 41 && (err != nil || len(sent) != 1) {
				t.Errorf("v2=%v: 41 bytes in %d: %v, sent %v", v2, size, err, sent)
			}
		}
	}
}

// A route to an element the controller does not have is refused, as an
// AID for one is, before a command is sent; so it is on the simulated
// controller.
func TestRoutesNeedTheElement(t *testing.T) {
	id := &Identity{HCE: true, Routes: []OffHostRoute{{Match: MatchISODep, Powers: PowersAll, SE: SIM1}}}
	f, n := newFakeEE(t, true, eseNtf)
	if err := n.Present(id); err != ErrNoSE || len(f.sent(MTCmd, GIDRF, OIDRFListenRouting)) != 0 {
		t.Fatalf("NCI: ISO-DEP to a SIM it does not reach: %v, routing %v", err, f.sent(MTCmd, GIDRF, OIDRFListenRouting))
	}
	s := NewSim()
	s.SetSE(&offHost{card: func([]byte) []byte { return SWOK }})
	if err := s.Present(id); err != ErrNoSE {
		t.Fatalf("Sim: ISO-DEP to a SIM it does not have: %v", err)
	}
}

// The simulated controller holds what SetMaxRouting says: Info gives it,
// an identity whose table is bigger is ErrRoutingFull, and the identity
// before goes on answering, however often the host asks again.
func TestSimMaxRouting(t *testing.T) {
	transit, bank := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}, []byte{0xF0, 0x55, 0x50, 0x41, 0x59, 0x01}
	s := NewSim()
	s.SetSE(newPurseSE(transit, 500))
	s.SetElement(SIM1, newPurseSE(bank, 900))
	s.SetMaxRouting(10)
	if got := s.Info().MaxRouting; got != 10 {
		t.Fatalf("Info().MaxRouting %d, want 10", got)
	}
	one := &Identity{SE: []OffHostAID{{AID: transit, Powers: PowersAll, SE: ESE1}}}
	both := &Identity{SE: append(slices.Clone(one.SE), OffHostAID{AID: bank, Powers: PowersAll, SE: SIM1})}
	if err := s.Present(one); err != nil {
		t.Fatalf("10 bytes of routing in 10: %v", err)
	}
	if err := s.Present(both); !errors.Is(err, ErrRoutingFull) {
		t.Fatalf("20 bytes of routing in 10: %v", err)
	}
	h := runHost(s, both, nil)
	defer h.done()
	gate := func(aid []byte) TransitGate { return TransitGate{Name: "line 1", AID: aid, Fare: 200} }
	if r := s.Tap(gate(transit), 300*time.Millisecond); !r.OK || r.Note != "balance 300" {
		t.Fatalf("the card presented before: %+v", r)
	}
	if r := s.Tap(gate(bank), 300*time.Millisecond); r.OK || !strings.Contains(r.Note, "6A82") {
		t.Fatalf("the card that does not fit: %+v", r)
	}
	s.SetMaxRouting(0)
	if err := s.Present(both); err != nil || s.Info().MaxRouting != 0 {
		t.Fatalf("no limit: %v", err)
	}
}
