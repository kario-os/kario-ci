package nfcd

import (
	"bytes"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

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

// native is a secure element holding such cards, counting the commands
// it got.
type native struct {
	mu  sync.Mutex
	got int
}

func (n *native) Contactless(cmd []byte) []byte {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.got++
	switch {
	case bytes.Equal(cmd, getVersion):
		return version
	case bytes.Equal(cmd, readBlock):
		return block
	}
	return nfc.SWNotFound
}

func (n *native) Reset() {}

func (n *native) commands() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.got
}

// nativeReader reads such a card with ISO-DEP (ISO), or with NFC-A
// frames, never asking for ISO-DEP; its polling loop tells nothing of it.
type nativeReader struct{ ISO bool }

func (nativeReader) Loop() []nfc.PollingFrame {
	return []nfc.PollingFrame{{Type: nfc.FrameOn}, {Type: nfc.FrameA}, {Type: nfc.FrameOff}}
}

func (r nativeReader) Talk(c nfc.Link) (bool, string) {
	cmd, want, send := readBlock, block, c.Frame
	if r.ISO {
		cmd, want, send = getVersion, version, c.Transceive
	}
	got, err := send(cmd)
	if err != nil || !bytes.Equal(got, want) {
		return false, fmt.Sprintf("answered % X (%v)", got, err)
	}
	c.Halt()
	return true, "read"
}

var (
	mifare  = nativeReader{}
	desfire = nativeReader{ISO: true}
	// classic is a MIFARE Classic-like campus card in the eSE, access a
	// DESFire-like card there.
	classic = svc.NFCAppCard{App: walletID, AppName: "Feiqian", Card: "classic", Name: "Feiqian campus card", Category: ui.NFCOther,
		AIDs: []string{"F0434C4153"}, SE: true, SERoutes: []string{ui.NFCRouteNFCA}}
	access = svc.NFCAppCard{App: walletID, AppName: "Feiqian", Card: "access", Name: "Feiqian access card", Category: ui.NFCOther,
		AIDs: []string{"F0444553464952"}, SE: true, SERoutes: []string{ui.NFCRouteISODep}}
	officeUID = []byte{0x04, 0xD5, 0xE6, 0xF7}
)

// routedWorld is nfcd on the simulated controller without observe mode,
// as on NCI (every reader gets what the phone answers as between
// fields), the element el as eSE1.
func routedWorld(t *testing.T) (*world, *own, *native) {
	o := &own{Sim: nfc.NewSim()}
	w := newWorldOn(t, t.TempDir(), o.Sim, o)
	el := &native{}
	o.SetSE(el)
	return w, o, el
}

// reach holds the phone to r through the simulated controller and
// returns the result nfcd told, once it has ended the field.
func (w *world) reach(t *testing.T, r nfc.Reader, ok bool) svc.NFCEvent {
	t.Helper()
	w.mu.Lock()
	n := len(w.results)
	w.mu.Unlock()
	if res := w.sim.Tap(r, 500*time.Millisecond); res.OK != ok {
		t.Fatalf("%+v: %+v, want ok %v", r, res, ok)
	}
	w.waitIdle(t)
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		w.mu.Lock()
		if len(w.results) > n {
			ev := w.results[len(w.results)-1]
			w.mu.Unlock()
			return ev
		}
		w.mu.Unlock()
	}
	t.Fatal("no result")
	return svc.NFCEvent{}
}

// routes is what the phone answers as between fields by se_routes: each
// route, its element and the card it is for.
func (w *world) routes() []string {
	w.e.mu.Lock()
	defer w.e.mu.Unlock()
	var out []string
	if w.e.idleID == nil {
		return nil
	}
	for i, r := range w.e.idleID.Routes {
		what := map[nfc.Match]string{nfc.MatchNFCA: ui.NFCRouteNFCA, nfc.MatchISODep: ui.NFCRouteISODep}[r.Match]
		if r.Match == nfc.MatchFeliCa {
			what = fmt.Sprintf("%s%04X", ui.NFCRouteFeliCa, r.SystemCode)
		}
		out = append(out, what+" "+r.SE+" "+w.e.idleRouted[i].ID)
	}
	return out
}

// routePowers are the power states of the route m the phone answers as
// between fields (0: none).
func (w *world) routePowers(m nfc.Match) nfc.Powers {
	w.e.mu.Lock()
	defer w.e.mu.Unlock()
	if w.e.idleID == nil {
		return 0
	}
	for _, r := range w.e.idleID.Routes {
		if r.Match == m {
			return r.Powers
		}
	}
	return 0
}

func (w *world) leftOutCards() []string {
	var out []string
	for _, c := range w.must(svc.NFCState, nil).(svc.NFCStateRes).Cards {
		if c.NoRoom {
			out = append(out, c.ID)
		}
	}
	return out
}

func (w *world) move(id string, by int) {
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetMove, Card: id, By: by})
}

// A reader of NFC-A that sends no SELECT gets the first card in the order
// that may take NFC-A: the door card first, a door opens by its UID; the
// MIFARE Classic-like card in the element moved first, a reader of its
// frames reads it from the element (nfcd tells that card's result) and
// the door gets no door card's UID. A door refusing that makes the door
// card the card presented first at the next tap: it takes NFC-A back for
// that tap.
func TestNFCAByTheOrder(t *testing.T) {
	w, o, el := routedWorld(t)
	office := w.door("Office", "04D5E6F7")
	w.policy(false, true, classic)
	door := nfc.DoorReader{Name: "office", Accept: [][]byte{officeUID}}
	if r := w.reach(t, door, true); r.Card != office.ID {
		t.Fatalf("the door card first: %+v", r)
	}
	if got := w.routes(); len(got) != 0 {
		t.Fatalf("routes with the door card first: %v", got)
	}

	id := walletID + "/classic"
	w.move(id, -1)
	if got := w.routes(); !slices.Equal(got, []string{"nfc-a eSE1 " + id}) {
		t.Fatalf("routes with the element's card first: %v", got)
	}
	if r := w.reach(t, mifare, true); !r.OK || r.Card != id || el.commands() != 1 {
		t.Fatalf("the element's card first: %+v, the element got %d commands", r, el.commands())
	}
	if r := w.reach(t, door, false); r.Card != id || r.Next != office.ID {
		t.Fatalf("the door with the element's card first: %+v", r)
	}
	if r := w.reach(t, door, true); r.Card != office.ID {
		t.Fatalf("the door card presented after the refusal: %+v", r)
	}
	if r := w.reach(t, mifare, true); r.Card != id || el.commands() != 2 {
		t.Fatalf("the element's card first again: %+v, the element got %d commands", r, el.commands())
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.refused) != 0 {
		t.Fatalf("the controller refused %v", o.refused)
	}
}

// The selftest's readers that select no AID (sim.tap's nfc-a and
// iso-dep), on the controller phone-nfcd simulates (observe mode, its own
// element answering 6985 to a command for no applet): with the door card
// first, the campus reader opens for its UID; the campus card, asking for
// NFC-A and ISO-DEP, moved up to the top, its frame and the library's
// ISO-DEP command reach the element and nfcd tells that card; moved back,
// the door card again, and the library reaches the host, which knows no
// such command.
func TestNativeReadersByTheOrder(t *testing.T) {
	w := newWorld(t, t.TempDir())
	w.door("Office", "04D5E6F7")
	campus := svc.NFCAppCard{App: walletID, AppName: "Feiqian", Card: "campus", Name: "Feiqian campus card", Category: ui.NFCOther,
		AIDs: []string{"F0434D50555301"}, SE: true, SERoutes: []string{ui.NFCRouteNFCA, ui.NFCRouteISODep}}
	w.policy(false, true, append(slices.Clone(walletCards), campus)...)
	gate := svc.NFCTapArgs{Kind: ui.NFCRouteNFCA, Name: "campus gate", Command: "3004", Answer: "6985", Accept: []string{"04D5E6F7"}}
	library := svc.NFCTapArgs{Kind: ui.NFCRouteISODep, Name: "library", Command: "9060000000", Answer: "6985"}
	w.tap(t, gate, true, "Office")
	id := walletID + "/campus"
	for range 3 {
		w.move(id, -1)
	}
	if r := w.tap(t, gate, true, "Feiqian campus card"); !r.OK || r.Card != id {
		t.Fatalf("the campus card first: %+v", r)
	}
	if r := w.tap(t, library, true, "Feiqian campus card"); !r.OK || r.Card != id {
		t.Fatalf("the library with the campus card first: %+v", r)
	}
	for range 3 {
		w.move(id, 1)
	}
	w.tap(t, gate, true, "Office")
	if r := w.tap(t, library, false, "Office"); r.Reason != "status 6F00" {
		t.Fatalf("the library with the door card first: %+v", r)
	}
	if n := w.commands(); n != 0 {
		t.Fatalf("the apps got %d commands", n)
	}
}

// The selftest's FeliCa reader (sim.tap's felica) on the controller
// phone-nfcd simulates: no door card and no card on the host answers
// NFC-F, so a system code is the first card's with it wherever that card
// is in the order. The campus card's reader reaches the element (its own
// answering 6985 to a command for no applet) with the door card first,
// with the campus card moved up to the top and moved back, and nfcd tells
// the campus card. A reader polling another system code, and the campus
// reader once the card is gone, find no card while the door card is
// first: nfcd tells no result and marks nothing refused, so the door
// opens at the first tap after.
func TestFeliCaReaderByTheOrder(t *testing.T) {
	w := newWorld(t, t.TempDir())
	w.door("Office", "04D5E6F7")
	campus := svc.NFCAppCard{App: walletID, AppName: "Feiqian", Card: "campus", Name: "Feiqian campus card", Category: ui.NFCOther,
		AIDs: []string{"F0434D50555301"}, SE: true, SERoutes: []string{ui.NFCRouteNFCA, ui.NFCRouteISODep, "felica:4B41"}}
	w.policy(false, true, append(slices.Clone(walletCards), campus)...)
	gate := svc.NFCTapArgs{Kind: "felica", Name: "campus gate", SystemCode: "4B41", Command: "06010B00018000", Answer: "6985"}
	rail := svc.NFCTapArgs{Kind: "felica", Name: "rail gate", SystemCode: "0003", Command: "06010F09018000", Answer: "6985"}
	door := svc.NFCTapArgs{Kind: "door", Name: "office", Accept: []string{"04D5E6F7"}}
	id := walletID + "/campus"
	reached := func(when string) {
		t.Helper()
		if r := w.tap(t, gate, true, "Feiqian campus card"); !r.OK || r.Card != id {
			t.Fatalf("the campus gate, %s: %+v", when, r)
		}
	}
	refused := func(r svc.NFCTapArgs, when string) {
		t.Helper()
		if ev := w.tap(t, r, false, ""); ev.Event != "" {
			t.Fatalf("%s, %s: nfcd told %+v", r.Name, when, ev)
		}
		w.tap(t, door, true, "Office")
	}
	reached("the door card first")
	refused(rail, "the door card first")
	for range 3 {
		w.move(id, -1)
	}
	reached("the campus card first")
	for range 3 {
		w.move(id, 1)
	}
	reached("the campus card moved back")
	w.policy(false, true, walletCards...)
	refused(gate, "the campus card gone")
	if n := w.commands(); n != 0 {
		t.Fatalf("the apps got %d commands", n)
	}
}

// ISO-DEP stays the host's while a card on the host is first: a reader
// sending a DESFire-like card's own commands reaches the host, which
// knows none. It is the element's while the card asking for it is
// presented (the quick view) or first in the order; the host's cards then
// answer by their own AID entries.
func TestISODepByTheOrder(t *testing.T) {
	w, _, el := routedWorld(t)
	hce := walletCards[0]
	w.policy(false, true, hce, access)
	gate := func() {
		t.Helper()
		if r := w.gate(t, transitAID, true); r.Card != "com.example.pay/transit" {
			t.Fatalf("the host's card: %+v", r)
		}
	}
	id := walletID + "/access"
	if got := w.routes(); len(got) != 0 {
		t.Fatalf("routes with the host's card first: %v", got)
	}
	gate()

	w.must(svc.NFCPresent, map[string]any{"card": id, "seconds": 60})
	w.e.mu.Lock()
	aids := fmt.Sprintf("%X", w.e.idleID.AIDs)
	w.e.mu.Unlock()
	if got := w.routes(); !slices.Equal(got, []string{"iso-dep eSE1 " + id}) || aids != "["+transitAID+"]" {
		t.Fatalf("the access card presented: routes %v, the host's AIDs %s", got, aids)
	}
	gate()
	w.must(svc.NFCPresent, map[string]any{"card": id, "seconds": 60})
	if r := w.reach(t, desfire, true); r.Card != id || el.commands() != 1 {
		t.Fatalf("the access card presented: %+v, the element got %d commands", r, el.commands())
	}

	w.move(id, -1)
	if got := w.routes(); !slices.Equal(got, []string{"iso-dep eSE1 " + id}) {
		t.Fatalf("routes with the access card first: %v", got)
	}
	if r := w.reach(t, desfire, true); r.Card != id || el.commands() != 2 {
		t.Fatalf("the access card first: %+v, the element got %d commands", r, el.commands())
	}
	gate()
	if n := w.commands(); n != 9 {
		t.Fatalf("the host's app got %d commands, want the three gates' 9", n)
	}

	w.move(id, 1)
	if got := w.routes(); len(got) != 0 {
		t.Fatalf("routes with the access card moved down: %v", got)
	}
	w.reach(t, desfire, false)
	if el.commands() != 2 {
		t.Fatalf("the element got %d commands with ISO-DEP the host's", el.commands())
	}
}

// A system code goes to the first card in the order that has it, each
// route to one card; a card installed later asking for routes cards
// before it have gets none of them.
func TestSystemCodeByTheOrder(t *testing.T) {
	w, o, _ := routedWorld(t)
	o.SetElement(nfc.SIM1, &native{})
	octopus := svc.NFCAppCard{App: walletID, AppName: "Feiqian", Card: "octopus", Name: "Feiqian Octopus", Category: ui.NFCOther,
		AIDs: []string{"F04F43544F"}, SE: true, SERoutes: []string{ui.NFCRouteNFCA, "felica:88B4"}}
	suica := svc.NFCAppCard{App: "com.example.rail", AppName: "Rail", Card: "suica", Name: "Rail card", Category: ui.NFCOther,
		AIDs: []string{"F05355494341"}, SE: true, SEReader: ui.SEReaderSIM, SERoutes: []string{"felica:88B4", "felica:0003"}}
	later := svc.NFCAppCard{App: "com.example.metro", AppName: "Metro", Card: "city", Name: "City card", Category: ui.NFCOther,
		AIDs: []string{"F0434954590A"}, SE: true, SERoutes: []string{ui.NFCRouteNFCA, "felica:88B4", "felica:12FC"}}
	w.policy(false, true, octopus, suica, later)
	oc, su, ci := walletID+"/octopus", "com.example.rail/suica", "com.example.metro/city"
	want := []string{"nfc-a eSE1 " + oc, "felica:88B4 eSE1 " + oc, "felica:0003 SIM1 " + su, "felica:12FC eSE1 " + ci}
	if got := w.routes(); !slices.Equal(got, want) {
		t.Fatalf("routes:\n %v\nwant\n %v", got, want)
	}
	w.move(su, -1)
	want = []string{"felica:88B4 SIM1 " + su, "felica:0003 SIM1 " + su, "nfc-a eSE1 " + oc, "felica:12FC eSE1 " + ci}
	if got := w.routes(); !slices.Equal(got, want) {
		t.Fatalf("routes with the rail card first:\n %v\nwant\n %v", got, want)
	}
}

// The routes count in the routing table's size with their cards' AIDs: a
// card whose entries do not fit is left out whole, marked and logged, and
// its route is nobody's (NFC-A goes back to the door card, ISO-DEP to the
// host). Once ISO-DEP is an element's, a card on the host answers only by
// its own entries: one left out is marked, and a gate selecting it gets
// the element's answer, told as "no room".
func TestRoutesLeftOutForRoom(t *testing.T) {
	logged := &logs{}
	prev := log.Writer()
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(prev) })

	// The campus card: its AID (9 bytes) and NFC-A (5), beside the host's
	// ISO-DEP (5).
	w, o, el := routedWorld(t)
	o.SetMaxRouting(18)
	office := w.door("Office", "04D5E6F7")
	w.policy(false, true, classic)
	id := walletID + "/classic"
	w.move(id, -1)
	if got := w.leftOutCards(); !slices.Equal(got, []string{id}) || len(w.routes()) != 0 {
		t.Fatalf("18 bytes: left out %v, routes %v", got, w.routes())
	}
	if !strings.Contains(logged.String(), `routing table (18 bytes) has no room for "Feiqian campus card" (com.phone.wallet/classic)`) {
		t.Fatalf("nfcd's log: %s", logged.String())
	}
	if r := w.reach(t, nfc.DoorReader{Name: "office", Accept: [][]byte{officeUID}}, true); r.Card != office.ID {
		t.Fatalf("the door with the campus card left out: %+v", r)
	}
	o.SetMaxRouting(19)
	w.policy(false, true, classic)
	if got := w.leftOutCards(); len(got) != 0 || !slices.Equal(w.routes(), []string{"nfc-a eSE1 " + id}) {
		t.Fatalf("19 bytes: left out %v, routes %v", got, w.routes())
	}
	if r := w.reach(t, mifare, true); r.Card != id || el.commands() != 1 {
		t.Fatalf("the campus card with room: %+v", r)
	}

	// The access card: its AID (11 bytes) and ISO-DEP (5), then the
	// transit card on the host: its AID (10).
	w, o, el = routedWorld(t)
	o.SetMaxRouting(25)
	hce, transit := walletCards[0], "com.example.pay/transit"
	w.policy(false, true, access, hce)
	if got := w.leftOutCards(); !slices.Equal(got, []string{transit}) {
		t.Fatalf("25 bytes: left out %v", got)
	}
	if !strings.Contains(logged.String(), `routing table (25 bytes) has no room for "Pay sample transit card" (com.example.pay/transit)`) {
		t.Fatalf("nfcd's log: %s", logged.String())
	}
	if r := w.reach(t, desfire, true); r.Card != walletID+"/access" {
		t.Fatalf("the access card: %+v", r)
	}
	if r := w.gate(t, transitAID, false); r.Card != transit || r.Reason != "no room" || w.commands() != 0 || el.commands() != 2 {
		t.Fatalf("the transit card left out: %+v, its app got %d commands, the element %d", r, w.commands(), el.commands())
	}
	o.SetMaxRouting(26)
	w.policy(false, true, access, hce)
	if got := w.leftOutCards(); len(got) != 0 {
		t.Fatalf("26 bytes: left out %v", got)
	}
	w.gate(t, transitAID, true)
	o.SetMaxRouting(15)
	w.policy(false, true, access, hce)
	if got := w.leftOutCards(); !slices.Equal(got, []string{walletID + "/access"}) || len(w.routes()) != 0 {
		t.Fatalf("15 bytes: left out %v, routes %v", got, w.routes())
	}
	n := el.commands()
	w.reach(t, desfire, false)
	w.gate(t, transitAID, true)
	if el.commands() != n {
		t.Fatalf("the element got %d commands with the access card left out", el.commands()-n)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.refused) != 0 {
		t.Fatalf("the controller refused %v", o.refused)
	}
}

// An element's ISO-DEP route applies only where every card there that
// never answers locked may answer. Locked, a gate selecting the payment
// card beside the access card reaches the host, which refuses it and says
// why, and the element gets nothing: ISO-DEP stays the host's. Unlocked it
// is the element's, in that state alone. Before, the route had the access
// card's states: the locked SELECT, its AID's entry passed over, went on
// by the route to the element (Kario's model of the controller, not tried
// on one).
func TestISODepRouteKeepsToItsElementsCards(t *testing.T) {
	w, _, el := routedWorld(t)
	bank := svc.NFCAppCard{App: "com.bank", Card: "visa", Category: ui.NFCPayment, AIDs: []string{"A0000000031010"}, SE: true}
	w.policy(true, true, access, bank)
	if r := w.gate(t, "A0000000031010", false); r.Card != "com.bank/visa" || r.Reason != "locked" || el.commands() != 0 {
		t.Fatalf("the payment card locked: %+v, the element got %d commands", r, el.commands())
	}
	if got := w.routes(); len(got) != 0 {
		t.Fatalf("routes locked: %v", got)
	}
	id := walletID + "/access"
	w.policy(false, true, access, bank)
	if got, ps := w.routes(), w.routePowers(nfc.MatchISODep); !slices.Equal(got, []string{"iso-dep eSE1 " + id}) || ps != nfc.PowersOf(nfc.ScreenOnUnlocked) {
		t.Fatalf("unlocked: routes %v, ISO-DEP's power states %02X", got, ps)
	}
	if r := w.reach(t, desfire, true); r.Card != id || el.commands() != 1 {
		t.Fatalf("the access card unlocked: %+v, the element got %d commands", r, el.commands())
	}
}

// Nor does NFC-A's route, which ISO-DEP takes in a state with no ISO-DEP
// entry: beside a payment card the MIFARE Classic-like card's route
// carries no state of the phone off (the host's ISO-DEP entry has none),
// though the card answers locked and with the phone off; alone it carries
// them. With ISO-DEP the element's, unlocked, NFC-A keeps to that state.
func TestNFCARouteKeepsToItsElementsCards(t *testing.T) {
	w, o, _ := routedWorld(t)
	o.SetPowerOff(true, true)
	bank := svc.NFCAppCard{App: "com.bank", Card: "visa", Category: ui.NFCPayment, AIDs: []string{"A0000000031010"}, SE: true}
	id := walletID + "/classic"
	w.policy(true, false, classic, bank)
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetLocked, Card: id, On: true})
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetPowerOff, Card: id, On: true})
	off := nfc.PowerSwitchedOff | nfc.PowerBatteryOff
	if ps := w.routePowers(nfc.MatchNFCA); ps != nfc.PowersAll {
		t.Fatalf("beside the payment card: NFC-A's power states %02X, want %02X", ps, nfc.PowersAll)
	}
	w.policy(true, false, classic)
	if ps := w.routePowers(nfc.MatchNFCA); ps != nfc.PowersAll|off {
		t.Fatalf("alone: NFC-A's power states %02X, want %02X", ps, nfc.PowersAll|off)
	}
	w.policy(false, true, access, classic, bank)
	if got, ps := w.routes(), w.routePowers(nfc.MatchNFCA); len(got) != 2 || ps != nfc.PowersOf(nfc.ScreenOnUnlocked) {
		t.Fatalf("ISO-DEP the element's: routes %v, NFC-A's power states %02X", got, ps)
	}
}
