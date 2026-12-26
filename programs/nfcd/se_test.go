package nfcd

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/hal/se/tsm"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

const (
	walletID = "com.phone.wallet"
	// walletKey is the wallet as the element's rules name it: the hash
	// of its developer key, in hex.
	walletKey = "C0FFEE00C0FFEE00C0FFEE00C0FFEE00C0FFEE00C0FFEE00C0FFEE00C0FFEE00"
)

var seCard = svc.NFCAppCard{App: walletID, AppName: "Feiqian", Card: "transit", Name: "Feiqian transit card", Category: ui.NFCOther,
	AIDs: []string{transitAID}, Express: true, SE: true}

// appHash is an app's hash as the element's rules hold it.
func appHash(key string) []byte {
	h, _ := hex.DecodeString(key)
	return h
}

// issue writes the element's ARA-M as its issuer does, and its file.
func issue(t *testing.T, el *element, cmds ...[]byte) {
	t.Helper()
	var err error
	el.update(func() { err = se.IssueRules(el.Sim, se.TestISDKeys, cmds...) })
	if err != nil {
		t.Fatal(err)
	}
}

func (w *world) commands() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cmds
}

func (w *world) purse(t *testing.T) int {
	t.Helper()
	return w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Read: true}).(svc.NFCSimSERes).Balance
}

// The card's se setting decides where a gate's commands go: to the app
// (host card emulation), or to the purse in the element, which the app
// never hears of.
func TestRoutingFollowsTheCard(t *testing.T) {
	w := newWorld(t, t.TempDir())
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500, Allow: []string{walletKey}})
	gate := svc.NFCTapArgs{Kind: "gate", Name: "metro", AID: transitAID, Fare: 200}
	hce := seCard
	hce.SE = false
	w.policy(false, true, hce)
	w.tap(t, gate, true, "Feiqian transit card")
	if n, b := w.commands(), w.purse(t); n != 3 || w.balance != 1800 || b != 500 {
		t.Fatalf("an HCE card: the app got %d commands, its balance %d, the element's purse %d", n, w.balance, b)
	}
	w.policy(false, true, seCard)
	if r := w.tap(t, gate, true, "Feiqian transit card"); !r.OK || r.Card != walletID+"/transit" {
		t.Fatalf("the card in the element: %+v", r)
	}
	if n, b := w.commands(), w.purse(t); n != 3 || w.balance != 1800 || b != 300 {
		t.Fatalf("the card in the element: the app got %d more commands, the element's purse %d", n-3, b)
	}
	if st := w.must(svc.NFCState, nil).(svc.NFCStateRes); len(st.Cards) != 1 || !st.Cards[0].SE {
		t.Fatalf("the card pack does not see the card is in the element: %+v", st.Cards)
	}
	w.policy(false, true, hce)
	w.tap(t, gate, true, "Feiqian transit card")
	if n, b := w.commands(), w.purse(t); n != 6 || b != 300 {
		t.Fatalf("back to HCE: the app got %d commands, the element's purse %d", n, b)
	}
}

// With the screen off and the phone locked, the express transit card in
// the element pays the gate while its app answers nothing (frozen, not
// running); the same card on the host times out.
func TestGateWithTheAppSilent(t *testing.T) {
	w := newWorld(t, t.TempDir())
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500})
	w.mu.Lock()
	w.silent = true
	w.mu.Unlock()
	w.policy(true, false, seCard)
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetExpress, Card: walletID + "/transit"})
	gate := svc.NFCTapArgs{Kind: "gate", Name: "metro", AID: transitAID, Fare: 200}
	if r := w.tap(t, gate, true, "Feiqian transit card"); !r.OK {
		t.Fatalf("the element with the app silent: %+v", r)
	}
	if n, b := w.commands(), w.purse(t); n != 0 || b != 300 {
		t.Fatalf("the app got %d commands, the purse holds %d", n, b)
	}
	hce := seCard
	hce.SE = false
	w.policy(true, false, hce)
	if r := w.tap(t, gate, false, "Feiqian transit card"); r.Reason != "timeout" {
		t.Fatalf("the HCE card with the app silent: %+v", r)
	}
}

// powerLog is the simulated controller, keeping the identity the engine
// presented last (nil aside) and every power state it told.
type powerLog struct {
	*nfc.Sim
	mu     sync.Mutex
	id     *nfc.Identity
	states []nfc.PowerState
}

func (p *powerLog) Present(id *nfc.Identity) error {
	p.mu.Lock()
	if id != nil {
		p.id = id
	}
	p.mu.Unlock()
	return p.Sim.Present(id)
}

func (p *powerLog) SetPowerState(s nfc.PowerState) error {
	p.mu.Lock()
	p.states = append(p.states, s)
	p.mu.Unlock()
	return p.Sim.SetPowerState(s)
}

func (p *powerLog) routes() ([]nfc.OffHostAID, []nfc.PowerState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.id == nil {
		return nil, slices.Clone(p.states)
	}
	return p.id.SE, slices.Clone(p.states)
}

// A card in the element answers with the screen off and the phone locked
// only when its switch in Cards says so: the switch sets its route's
// power states, which the controller applies by itself in the state the
// engine told it. Off, the gate is refused, the purse untouched and the
// user told why; on, the gate is paid from the element with the app
// hearing nothing. With the screen on and the phone unlocked it answers
// either way.
func TestScreenOffFollowsTheSwitch(t *testing.T) {
	dir := t.TempDir()
	sim := nfc.NewSim()
	pl := &powerLog{Sim: sim}
	w := newWorldOn(t, dir, sim, pl)
	w.e.mu.Lock()
	el := openElement(dir)
	w.e.se = newSEApps(el)
	sim.SetSE(el)
	w.e.mu.Unlock()
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500})
	card := seCard
	card.Express = false
	w.policy(true, false, card)
	aid, _ := hex.DecodeString(transitAID)
	tap := func(ok bool) svc.NFCEvent {
		t.Helper()
		w.mu.Lock()
		n := len(w.results)
		w.mu.Unlock()
		if r := sim.Tap(nfc.TransitGate{Name: "metro", AID: aid, Fare: 200}, 500*time.Millisecond); r.OK != ok {
			t.Fatalf("the gate: %+v, want ok %v", r, ok)
		}
		w.waitIdle(t)
		for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			w.mu.Lock()
			if len(w.results) > n {
				r := w.results[len(w.results)-1]
				w.mu.Unlock()
				return r
			}
			w.mu.Unlock()
		}
		t.Fatal("no result")
		return svc.NFCEvent{}
	}
	screenOn := nfc.PowersOf(nfc.ScreenOnUnlocked, nfc.ScreenOnLocked)
	if r := tap(false); r.Card != walletID+"/transit" || r.Reason != "screen" {
		t.Fatalf("the switch off, screen off and locked: %+v", r)
	}
	if n, b := w.commands(), w.purse(t); n != 0 || b != 500 {
		t.Fatalf("refused: the app got %d commands, the purse holds %d", n, b)
	}
	if se, told := pl.routes(); len(se) != 1 || se[0].Powers != screenOn || !slices.Equal(told, []nfc.PowerState{nfc.ScreenOffLocked}) {
		t.Fatalf("the switch off: routes %+v, states told %v", se, told)
	}

	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetLocked, Card: walletID + "/transit", On: true})
	if r := tap(true); !r.OK || r.Card != walletID+"/transit" {
		t.Fatalf("the switch on, screen off and locked: %+v", r)
	}
	if n, b := w.commands(), w.purse(t); n != 0 || b != 300 {
		t.Fatalf("paid: the app got %d commands, the purse holds %d", n, b)
	}
	if se, _ := pl.routes(); len(se) != 1 || se[0].Powers != nfc.PowersAll {
		t.Fatalf("the switch on: routes %+v", se)
	}

	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetLocked, Card: walletID + "/transit", On: false})
	w.policy(false, true, card)
	tap(true)
	if se, told := pl.routes(); w.purse(t) != 100 || len(se) != 1 || se[0].Powers != screenOn ||
		!slices.Equal(told, []nfc.PowerState{nfc.ScreenOffLocked, nfc.ScreenOnUnlocked}) {
		t.Fatalf("unlocked, screen on: purse %d, routes %+v, states told %v", w.purse(t), se, told)
	}
}

// Without an element (any controller but the simulated one today) an se
// card's AIDs go nowhere: never to the host, whose app would answer for
// the element.
func TestNoElementNoRoute(t *testing.T) {
	b := &noElement{Sim: nfc.NewSim()}
	w := newWorldOn(t, t.TempDir(), b.Sim, b)
	w.policy(false, true, seCard, walletCards[1])
	r := w.sim.Tap(nfc.TransitGate{Name: "metro", AID: []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}, Fare: 200}, 500*time.Millisecond)
	if r.OK || !strings.Contains(r.Note, "6A82") || w.commands() != 0 {
		t.Fatalf("an se card with no element: %+v, the app got %d commands", r, w.commands())
	}
	if out := w.must(svc.NFCSEReaders, svc.NFCSEArgs{App: walletID}).([]ui.SEReader); len(out) != 0 {
		t.Fatalf("readers without an element: %+v", out)
	}
	if _, err := w.call(svc.NFCSEOpen, svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: "eSE1"}); err == nil || err.Error() != ui.ErrSENoReader {
		t.Fatalf("a session without an element: %v", err)
	}
	for _, r := range []string{ui.SEReaderESE, ui.SEReaderSIM} {
		w.seCall(t, svc.NFCSEEvents, svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: r, AID: transitAID}, ui.ErrSENoReader)
	}
}

// noElement is a controller with card emulation and no secure element (an
// NCI one today).
type noElement struct{ *nfc.Sim }

const simAID = "F05550415901"

var simCard = svc.NFCAppCard{App: walletID, AppName: "Feiqian", Card: "union", Name: "Feiqian T-Union card", Category: ui.NFCOther,
	AIDs: []string{simAID}, SE: true, SEReader: ui.SEReaderSIM}

func (w *world) simPurse(t *testing.T) int {
	t.Helper()
	return w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: simAID, Read: true, Reader: ui.SEReaderSIM}).(svc.NFCSimSERes).Balance
}

// A card whose applets are in the SIM goes to the SIM, which the
// controller reaches over SWP; one in the eSE to the eSE. The gate debits
// each card's purse in its own element with the app hearing nothing, and
// each debit the purse tells reaches the shell as that card's
// transaction, for its app.
func TestEachCardToItsElement(t *testing.T) {
	w := newWorld(t, t.TempDir())
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500})
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: simAID, Balance: 900, Reader: ui.SEReaderSIM})
	if _, err := w.call(svc.NFCSimSE, svc.NFCSimSEArgs{AID: simAID, Read: true, Reader: "SIM2"}); err == nil || err.Error() != ui.ErrSENoReader {
		t.Fatalf("a simulated element nfcd does not have: %v", err)
	}
	w.policy(false, true, seCard, simCard)
	if r := w.tap(t, svc.NFCTapArgs{Kind: "gate", Name: "metro", AID: simAID, Fare: 200}, true, "Feiqian T-Union card"); !r.OK || r.Card != walletID+"/union" {
		t.Fatalf("the card in the SIM: %+v", r)
	}
	if ese, sim := w.purse(t), w.simPurse(t); ese != 500 || sim != 700 {
		t.Fatalf("after the SIM's card: the eSE's purse %d, the SIM's %d", ese, sim)
	}
	if r := w.tap(t, svc.NFCTapArgs{Kind: "gate", Name: "metro", AID: transitAID, Fare: 200}, true, "Feiqian transit card"); !r.OK {
		t.Fatalf("the card in the eSE: %+v", r)
	}
	if ese, sim, n := w.purse(t), w.simPurse(t), w.commands(); ese != 300 || sim != 700 || n != 0 {
		t.Fatalf("after the eSE's card: the eSE's purse %d, the SIM's %d, the app got %d commands", ese, sim, n)
	}
	// A field's transactions are told before its end.
	if fields := w.waitFields(t, 4); len(fields) != 4 {
		t.Fatalf("field events: %v", fields)
	}
	w.mu.Lock()
	told := slices.Clone(w.told)
	w.mu.Unlock()
	notice := func(fare, balance int) string {
		return strings.ToUpper(hex.EncodeToString(se.PurseNotice(fare, balance)))
	}
	want := []svc.NFCEvent{
		{Event: svc.NFCEventTransaction, App: walletID, Card: "union", Reader: ui.SEReaderSIM, AID: simAID, Data: notice(200, 700)},
		{Event: svc.NFCEventTransaction, App: walletID, Card: "transit", Reader: ui.SEReaderESE, AID: transitAID, Data: notice(200, 300)},
	}
	for i := range told {
		told[i].At = 0 // the time: TestATransactionSaysWhen
	}
	if !slices.Equal(told, want) {
		t.Fatalf("transactions told:\n %+v\nwant\n %+v", told, want)
	}
}

// A transaction says when nfcd heard of it, on the shell's clock (a
// selftest's skew in it), and whether the shell said that clock is set:
// an app that hears of it later shows when the fare was charged.
func TestATransactionSaysWhen(t *testing.T) {
	w := newWorld(t, t.TempDir())
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500})
	w.policy(false, true, seCard)
	told := func(n int) svc.NFCEvent {
		t.Helper()
		for end := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			w.mu.Lock()
			got := slices.Clone(w.told)
			w.mu.Unlock()
			if len(got) >= n {
				return got[n-1]
			}
			if time.Now().After(end) {
				t.Fatalf("%d transactions told, want %d", len(got), n)
			}
		}
	}
	for i, c := range []struct {
		at    time.Time
		known bool
	}{
		{time.Date(2026, 12, 16, 7, 40, 0, 0, beijing), false},
		{time.Date(2026, 12, 16, 9, 15, 0, 0, beijing), true},
	} {
		w.at(c.at)
		w.e.mu.Lock()
		p := w.e.pol
		p.ClockKnown = c.known
		w.e.setPolicy(p)
		w.e.mu.Unlock()
		w.tap(t, svc.NFCTapArgs{Kind: "gate", Name: "metro", AID: transitAID, Fare: 100}, true, "Feiqian transit card")
		ev := told(i + 1)
		if d := time.UnixMilli(ev.At).Sub(c.at); d < -time.Second || d > time.Minute || ev.ClockSet != c.known {
			t.Errorf("a gate at %s, the clock set %v: told at %s, the clock set %v",
				c.at.Format(time.TimeOnly), c.known, time.UnixMilli(ev.At).In(beijing).Format(time.DateTime), ev.ClockSet)
		}
	}
}

// A transaction is told for every card with the applet's AID in that
// element, the element's rules deciding which app has it: a rival app's
// card of the same AID ahead in the order, an app the rules do not name,
// does not keep it from the wallet's card. Before, nfcd told it for the
// first such card alone, and the shell dropped it as the rules said.
func TestATransactionForEveryCardOfTheApplet(t *testing.T) {
	w := newWorld(t, t.TempDir())
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500, Allow: []string{walletKey}})
	rival := svc.NFCAppCard{App: "aaa.rival", AppName: "Rival", Card: "transit", Name: "Rival transit card", Category: ui.NFCOther,
		AIDs: []string{transitAID}, SE: true}
	w.policy(false, true, rival, seCard)
	w.tap(t, svc.NFCTapArgs{Kind: "gate", Name: "metro", AID: transitAID, Fare: 200}, true, "")
	var told []svc.NFCEvent
	for end := time.Now().Add(2 * time.Second); len(told) < 2 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		w.mu.Lock()
		told = slices.Clone(w.told)
		w.mu.Unlock()
	}
	notice := strings.ToUpper(hex.EncodeToString(se.PurseNotice(200, 300)))
	want := []svc.NFCEvent{
		{Event: svc.NFCEventTransaction, App: "aaa.rival", Card: "transit", Reader: ui.SEReaderESE, AID: transitAID, Data: notice},
		{Event: svc.NFCEventTransaction, App: walletID, Card: "transit", Reader: ui.SEReaderESE, AID: transitAID, Data: notice},
	}
	for i := range told {
		told[i].At = 0
	}
	if !slices.Equal(told, want) {
		t.Fatalf("transactions told:\n %+v\nwant\n %+v", told, want)
	}
	w.seCall(t, svc.NFCSEEvents, svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: ui.SEReaderESE, AID: transitAID}, "")
	w.seCall(t, svc.NFCSEEvents, svc.NFCSEArgs{App: "aaa.rival", Identity: "BADBAD", Reader: ui.SEReaderESE, AID: transitAID}, ui.ErrSEDenied)
}

// Which app has an applet's transactions is the rules' of the element it
// is in to say (svc.NFCSEEvents): the app they let reach the applet,
// unless its rule's NFC-AR-DO says never, which the element's file keeps;
// no app they do not name, none of an element nfcd does not have.
func TestEventsFollowTheRules(t *testing.T) {
	dir := t.TempDir()
	w := newWorld(t, dir)
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500, Allow: []string{walletKey}})
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: simAID, Balance: 900, Allow: []string{walletKey}, Reader: ui.SEReaderSIM})
	me := svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: ui.SEReaderESE, AID: transitAID}
	w.seCall(t, svc.NFCSEEvents, me, "")
	w.seCall(t, svc.NFCSEEvents, svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: ui.SEReaderSIM, AID: simAID}, "")
	w.seCall(t, svc.NFCSEEvents, svc.NFCSEArgs{App: "com.example.game", Identity: "BADBAD", Reader: ui.SEReaderESE, AID: transitAID}, ui.ErrSEDenied)
	a := me
	a.AID = simAID
	w.seCall(t, svc.NFCSEEvents, a, ui.ErrSEDenied)
	a.Reader, a.AID = "SIM2", transitAID
	w.seCall(t, svc.NFCSEEvents, a, ui.ErrSENoReader)
	a = me
	a.Identity = ""
	w.seCall(t, svc.NFCSEEvents, a, "no identity for the access rules")
	a = me
	a.AID = "F046"
	w.seCall(t, svc.NFCSEEvents, a, `AID "F046": 5 to 16 bytes in hex`)

	never := false
	aid, _ := hex.DecodeString(transitAID)
	issue(t, w.e.se.el, se.DeleteRules(aid), se.StoreRule(se.SEACRule{AID: aid, Hash: appHash(walletKey), APDU: se.AccessAlways, NFC: &never}))
	w.seCall(t, svc.NFCSEEvents, me, ui.ErrSEDenied)
	again := newWorld(t, dir)
	again.seCall(t, svc.NFCSEEvents, me, ui.ErrSEDenied)
	again.seCall(t, svc.NFCSEEvents, svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: ui.SEReaderSIM, AID: simAID}, "")
	ch := me
	ch.Session = again.seCall(t, svc.NFCSEOpen, ch, "").(ui.SESession).Session
	again.seCall(t, svc.NFCSEChannel, ch, "")
}

// A simulated element's rules are its ARA-M's alone, as SIM1's and the
// eSE's behind a real controller are: a rule its file holds only as the
// Go value the stand-in once decided by ("rules", which older files
// have, their AIDs in base64 as encoding/json wrote a []byte) lets no
// app reach the applet nor have its transactions, in eSE1
// or SIM1; the same rule the issuer writes into the ARA-M does. Before,
// nfcd let the wallet through on the Go value.
func TestRulesOnlyFromTheARAM(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []struct{ path, aid string }{
		{filepath.Join(dir, "nfc", "se.json"), transitAID},
		{filepath.Join(dir, "sim-card", "sim-card.json"), simAID},
	} {
		aid, _ := hex.DecodeString(f.aid)
		raw := fmt.Sprintf(`{"applets":[{"aid":"%s","kind":"purse","state":{"balance":500}}],"rules":[{"aid":"%s","app":"%s","allow":true}]}`,
			f.aid, base64.StdEncoding.EncodeToString(aid), walletKey)
		if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := statefile.WriteKeep(f.path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorld(t, dir)
	if b := w.purse(t); b != 500 {
		t.Fatalf("the purse the file holds: %d", b)
	}
	me := svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: ui.SEReaderESE, AID: transitAID}
	sim := svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: ui.SEReaderSIM, AID: simAID}
	me.Session = w.seCall(t, svc.NFCSEOpen, me, "").(ui.SESession).Session
	w.seCall(t, svc.NFCSEChannel, me, ui.ErrSEDenied)
	w.seCall(t, svc.NFCSEEvents, me, ui.ErrSEDenied)
	w.seCall(t, svc.NFCSEEvents, sim, ui.ErrSEDenied)

	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Rules: true, Allow: []string{walletKey}})
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: simAID, Rules: true, Allow: []string{walletKey}, Reader: ui.SEReaderSIM})
	w.seCall(t, svc.NFCSEChannel, me, "")
	w.seCall(t, svc.NFCSEEvents, me, "")
	w.seCall(t, svc.NFCSEEvents, sim, "")
	for _, a := range []svc.NFCSimSEArgs{
		{AID: transitAID, Rules: true, Allow: []string{"image:" + walletID}},
		{AID: transitAID, Rules: true, Allow: []string{"C0FFEE"}},
		{AID: strings.ToUpper(hex.EncodeToString(se.ARAM)), Balance: 100},
		{AID: strings.ToUpper(hex.EncodeToString(se.ISDAID)), Remove: true},
	} {
		if _, err := w.call(svc.NFCSimSE, a); err == nil {
			t.Errorf("sim.se %+v: no error", a)
		}
	}
	w.seCall(t, svc.NFCSEEvents, me, "")
}

// sim.se reads an applet's rules back (Read with Rules) as its Allow
// names the apps: none before any, then those its writes gave, in eSE1
// and in SIM1, each applet's alone, a purse's balance beside them; what
// it read, written back, leaves the ARA-M's rules as they were. A rule
// for the applet that such a write does not make (for every app, never,
// with an NFC-AR-DO) makes the read an error, the rule staying. Before,
// the read answered the balance alone.
func TestSimSEReadsRules(t *testing.T) {
	w := newWorld(t, t.TempDir())
	isd := strings.ToUpper(hex.EncodeToString(se.ISDAID))
	other := strings.Repeat("5A", 32)
	read := func(aid, reader string) svc.NFCSimSERes {
		t.Helper()
		return w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: aid, Rules: true, Read: true, Reader: reader}).(svc.NFCSimSERes)
	}
	if got := read(isd, ""); len(got.Allow) != 0 || got.Balance != -1 {
		t.Fatalf("the ISD's rules before any: %+v", got)
	}
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: isd, Rules: true, Allow: []string{walletKey, strings.ToLower(other)}})
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500, Allow: []string{other}})
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: simAID, Rules: true, Allow: []string{walletKey}, Reader: ui.SEReaderSIM})
	for _, c := range []struct {
		aid, reader string
		want        svc.NFCSimSERes
	}{
		{isd, "", svc.NFCSimSERes{Balance: -1, Allow: []string{walletKey, other}}},
		{transitAID, "", svc.NFCSimSERes{Balance: 500, Allow: []string{other}}},
		{simAID, ui.SEReaderSIM, svc.NFCSimSERes{Balance: -1, Allow: []string{walletKey}}},
		{simAID, "", svc.NFCSimSERes{Balance: -1}},
	} {
		if got := read(c.aid, c.reader); got.Balance != c.want.Balance || !slices.Equal(got.Allow, c.want.Allow) {
			t.Errorf("%s %s: %+v, want %+v", c.reader, c.aid, got, c.want)
		}
	}
	rules := func() []string {
		r := slices.Clone(w.e.se.el.Image().ARAM.Rules)
		slices.Sort(r)
		return r
	}
	before := rules()
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: isd, Rules: true, Allow: read(isd, "").Allow})
	if after := rules(); !slices.Equal(after, before) {
		t.Fatalf("the ARA-M's rules written back as read: %v, before %v", after, before)
	}

	aid, _ := hex.DecodeString(transitAID)
	no := false
	for _, r := range []se.SEACRule{
		{AID: aid, APDU: se.AccessAlways},
		{AID: aid, Hash: appHash(walletKey), APDU: se.AccessNever},
		{AID: aid, Hash: appHash(walletKey), APDU: se.AccessAlways, NFC: &no},
	} {
		issue(t, w.e.se.el, se.DeleteRules(aid), se.StoreRule(r))
		if _, err := w.call(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Rules: true, Read: true}); err == nil || !strings.Contains(err.Error(), "a rule sim.se does not write") {
			t.Errorf("a rule %+v: %v", r, err)
		}
		if got, err := w.e.se.el.Rules(); err != nil || !slices.ContainsFunc(got, func(o se.SEACRule) bool { return bytes.Equal(o.AID, aid) }) {
			t.Errorf("the read of a rule %+v left %+v (%v)", r, got, err)
		}
	}
}

// A card in the SIM on a controller that reaches no SIM over SWP: its
// AIDs go nowhere, never to the host, and the eSE's card still pays.
func TestSIMCardWithoutSWP(t *testing.T) {
	w := newWorld(t, t.TempDir())
	w.sim.SetElement(nfc.SIM1, nil)
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500})
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: simAID, Balance: 900, Reader: ui.SEReaderSIM})
	w.policy(false, true, seCard, simCard)
	aid, _ := hex.DecodeString(simAID)
	if r := w.sim.Tap(nfc.TransitGate{Name: "metro", AID: aid, Fare: 200}, 500*time.Millisecond); r.OK || !strings.Contains(r.Note, "6A82") {
		t.Fatalf("the SIM's card without SWP: %+v", r)
	}
	w.waitIdle(t)
	if sim, n := w.simPurse(t), w.commands(); sim != 900 || n != 0 {
		t.Fatalf("the SIM's purse %d, the app got %d commands", sim, n)
	}
	w.tap(t, svc.NFCTapArgs{Kind: "gate", Name: "metro", AID: transitAID, Fare: 200}, true, "Feiqian transit card")
}

// SIM1's file is the card telephonyd's simulated modem holds too
// (telephonyd/src/uicc.cpp), and decides what the card holds: with no
// file the card has the purse it comes with, and nothing is written until
// something changes; a balance telephonyd wrote between a reader's SELECT
// and its DEBIT is the one debited, the reader's choice kept, and the
// file and its copy nfcd writes are telephonyd's group's to read
// (telephonyd is another user); while telephonyd holds the lock of the
// file's directory a reader's command waits.
func TestSWPReadsTheSharedCard(t *testing.T) {
	dir := t.TempDir()
	el := openSWP(dir)
	path := filepath.Join(dir, "sim-card", "sim-card.json")
	if r := el.Contactless(nfc.Select(simPurseAID)); nfc.SW(r) != 0x9000 {
		t.Fatalf("the purse the card comes with: % X", r)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the card's file with nothing changed: %v", err)
	}
	telephonyd := func(balance int) {
		raw := fmt.Sprintf(`{"applets":[{"aid":"%s","kind":"purse","state":{"balance":%d}}],"rules":[]}`, strings.ToLower(simAID), balance)
		if err := statefile.WriteKeep(path, []byte(raw), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	telephonyd(900)
	aid, _ := hex.DecodeString(simAID)
	if r := el.Contactless(nfc.Select(aid)); nfc.SW(r) != 0x9000 {
		t.Fatalf("the purse telephonyd wrote: % X", r)
	}
	telephonyd(1500)
	if r := el.Contactless(nfc.Debit(200, 1)); nfc.SW(r) != 0x9000 || binary.BigEndian.Uint32(r) != 1300 {
		t.Fatalf("the debit after telephonyd's top-up: % X, want 1300 left", r)
	}
	var im se.Image
	if _, err := statefile.ReadJSON(path, &im); err != nil || len(im.Applets) != 1 || string(im.Applets[0].State) != `{"balance":1300}` {
		t.Fatalf("the card's file after the debit: %+v, %v", im, err)
	}
	for _, p := range []string{path, path + statefile.Bak} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o640 {
			t.Fatalf("%s after nfcd's write: mode %v, want 0640", filepath.Base(p), st.Mode())
		}
	}
	if r := el.Contactless(nfc.Select(simPurseAID)); !bytes.Equal(r, nfc.SWNotFound) {
		t.Fatalf("a purse the file does not hold: % X", r)
	}

	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(d.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	done := make(chan []byte)
	go func() { done <- el.Contactless(nfc.Select(aid)) }()
	select {
	case r := <-done:
		t.Fatalf("a reader's command while telephonyd held the lock: % X", r)
	case <-time.After(100 * time.Millisecond):
	}
	d.Close()
	if r := <-done; nfc.SW(r) != 0x9000 {
		t.Fatalf("the reader's command once the lock went: % X", r)
	}
}

// own is the simulated controller without observe mode, as NCI is (every
// reader gets what the phone was set to answer as between fields),
// keeping what Present refused.
type own struct {
	*nfc.Sim
	mu      sync.Mutex
	refused []error
}

func (o *own) Info() nfc.Info {
	info := o.Sim.Info()
	info.Observe = false
	return info
}

func (o *own) Present(id *nfc.Identity) error {
	err := o.Sim.Present(id)
	if err != nil {
		o.mu.Lock()
		o.refused = append(o.refused, err)
		o.mu.Unlock()
	}
	return err
}

// logs is what the standard logger wrote while a test ran.
type logs struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// gate holds the phone to a metro gate selecting aid, through the
// simulated controller itself (svc.NFCSimTap wants it unwrapped), and
// returns the result nfcd told, once it has ended the field.
func (w *world) gate(t *testing.T, aid string, ok bool) svc.NFCEvent {
	t.Helper()
	w.mu.Lock()
	n := len(w.results)
	w.mu.Unlock()
	b, _ := hex.DecodeString(aid)
	if r := w.sim.Tap(nfc.TransitGate{Name: "metro", AID: b, Fare: 200}, 500*time.Millisecond); r.OK != ok {
		t.Fatalf("the gate selecting %s: %+v, want ok %v", aid, r, ok)
	}
	w.waitIdle(t)
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		w.mu.Lock()
		if len(w.results) > n {
			r := w.results[len(w.results)-1]
			w.mu.Unlock()
			return r
		}
		w.mu.Unlock()
	}
	t.Fatal("no result")
	return svc.NFCEvent{}
}

// A controller whose routing table has room for ISO-DEP (5 bytes) and one
// card in an element (10), as CORE_INIT_RSP may say on NCI: the card
// first in the order pays from its element; the one after it is left out,
// so a gate selecting it gets nothing, its purse untouched, the result
// says "no room", the card pack marks the card and nfcd's log names it.
// Moved up, it pays and the other is left out. A card on the host answers
// without an entry of its own (its AID reaches the host by the ISO-DEP
// entry), and the controller never gets a table it would refuse.
func TestRoutingTableFull(t *testing.T) {
	dir := t.TempDir()
	o := &own{Sim: nfc.NewSim()}
	w := newWorldOn(t, dir, o.Sim, o)
	w.e.mu.Lock()
	el, swp := openElement(dir), openSWP(dir)
	w.e.se = newSEApps(el)
	w.e.se.swp = swp
	o.SetSE(el)
	o.SetElement(nfc.SIM1, swp)
	w.e.mu.Unlock()
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500})
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: simAID, Balance: 900, Reader: ui.SEReaderSIM})
	logged := &logs{}
	prev := log.Writer()
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(prev) })
	o.SetMaxRouting(15)
	const cityAID = "F0010203040506"
	city := svc.NFCAppCard{App: "com.example.metro", AppName: "Metro", Card: "city", Name: "City card", Category: ui.NFCOther, AIDs: []string{cityAID}}
	w.policy(false, true, seCard, simCard, city)
	noRoom := func() []string {
		var out []string
		for _, c := range w.must(svc.NFCState, nil).(svc.NFCStateRes).Cards {
			if c.NoRoom {
				out = append(out, c.ID)
			}
		}
		return out
	}

	if r := w.gate(t, simAID, false); r.Card != walletID+"/union" || r.Reason != "no room" {
		t.Fatalf("the card left out: %+v", r)
	}
	if r := w.gate(t, transitAID, true); r.Card != walletID+"/transit" {
		t.Fatalf("the card first in the order: %+v", r)
	}
	if r := w.gate(t, cityAID, true); r.Card != "com.example.metro/city" {
		t.Fatalf("the card on the host: %+v", r)
	}
	if ese, sim, n := w.purse(t), w.simPurse(t), w.commands(); ese != 300 || sim != 900 || n != 3 {
		t.Fatalf("the eSE's purse %d, the SIM's %d, the apps got %d commands (want 300, 900 and the city card's 3)", ese, sim, n)
	}
	if got := noRoom(); !slices.Equal(got, []string{walletID + "/union"}) {
		t.Fatalf("marked as left out: %v", got)
	}
	if l := logged.String(); !strings.Contains(l, `routing table (15 bytes) has no room for "Feiqian T-Union card" (com.phone.wallet/union)`) {
		t.Fatalf("nfcd's log: %s", l)
	}

	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetMove, Card: walletID + "/union", By: -1})
	if r := w.gate(t, simAID, true); r.Card != walletID+"/union" {
		t.Fatalf("the card moved up: %+v", r)
	}
	if r := w.gate(t, transitAID, false); r.Card != walletID+"/transit" || r.Reason != "no room" {
		t.Fatalf("the card moved down: %+v", r)
	}
	if ese, sim := w.purse(t), w.simPurse(t); ese != 300 || sim != 700 {
		t.Fatalf("after the move: the eSE's purse %d, the SIM's %d", ese, sim)
	}
	if got := noRoom(); !slices.Equal(got, []string{walletID + "/transit"}) {
		t.Fatalf("marked as left out after the move: %v", got)
	}
	if l := logged.String(); !strings.Contains(l, `has no room for "Feiqian transit card" (com.phone.wallet/transit)`) {
		t.Fatalf("nfcd's log after the move: %s", l)
	}

	o.SetMaxRouting(0)
	w.policy(false, true, seCard, simCard, city)
	w.gate(t, transitAID, true)
	if got := noRoom(); len(got) != 0 || !strings.Contains(logged.String(), "the routing table has room for every card again") {
		t.Fatalf("without a limit: marked %v, log %s", got, logged.String())
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.refused) != 0 {
		t.Fatalf("the controller refused %v", o.refused)
	}
}

func (w *world) seCall(t *testing.T, method string, a svc.NFCSEArgs, want string) any {
	t.Helper()
	out, err := w.call(method, a)
	got := ""
	if err != nil {
		got = err.Error()
	}
	if got != want {
		t.Fatalf("%s %+v: %q, want %q", method, a, got, want)
	}
	return out
}

func TestAppSessions(t *testing.T) {
	w := newWorld(t, t.TempDir())
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500, Allow: []string{walletKey}})
	if out := w.must(svc.NFCSEReaders, svc.NFCSEArgs{App: walletID}).([]ui.SEReader); len(out) != 1 || out[0] != (ui.SEReader{Name: "eSE1", Present: true}) {
		t.Fatalf("readers: %+v", out)
	}
	me := svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: "eSE1"}
	w.seCall(t, svc.NFCSEOpen, svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: "SIM1"}, ui.ErrSENoReader)
	me.Session = w.seCall(t, svc.NFCSEOpen, me, "").(ui.SESession).Session
	me.AID = transitAID
	ch := w.seCall(t, svc.NFCSEChannel, me, "").(ui.SEChannel)
	if ch.Select != "9000" {
		t.Fatalf("the SELECT's answer: %q", ch.Select)
	}
	me.Channel = ch.Channel
	balance := func(cmd []byte) int {
		t.Helper()
		a := me
		a.APDU = hex.EncodeToString(cmd)
		r, _ := hex.DecodeString(w.seCall(t, svc.NFCSETransmit, a, "").(ui.SETransmitRes).APDU)
		if nfc.SW(r) != 0x9000 || len(r) != 6 {
			t.Fatalf("% X: % X", cmd, r)
		}
		return int(binary.BigEndian.Uint32(r))
	}
	if b := balance(nfc.GetBalance); b != 500 {
		t.Fatalf("balance %d", b)
	}
	if b := balance(se.Credit(1000)); b != 1500 || w.purse(t) != 1500 {
		t.Fatalf("after a top-up: %d", b)
	}

	// Refusals: another app (the rules name only the wallet), an applet
	// not there, MANAGE CHANNEL, a handle of another app.
	other := svc.NFCSEArgs{App: "com.example.game", Identity: "BADBAD", Reader: "eSE1"}
	other.Session = w.seCall(t, svc.NFCSEOpen, other, "").(ui.SESession).Session
	other.AID = transitAID
	w.seCall(t, svc.NFCSEChannel, other, ui.ErrSEDenied)
	gone := []byte{0xF0, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06}
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: hex.EncodeToString(gone), Allow: []string{walletKey}})
	w.e.se.el.Install(gone, nil)
	a := me
	a.AID = hex.EncodeToString(gone)
	w.seCall(t, svc.NFCSEChannel, a, ui.ErrSENoApplet)
	a = me
	a.APDU = "0070000001"
	w.seCall(t, svc.NFCSETransmit, a, ui.ErrSEForbidden)
	a.APDU = hex.EncodeToString(nfc.Select([]byte{0xF0, 0x01, 0x02, 0x03, 0x04}))
	w.seCall(t, svc.NFCSETransmit, a, ui.ErrSEForbidden)
	stolen := other
	stolen.Channel, stolen.APDU = me.Channel, hex.EncodeToString(nfc.GetBalance)
	w.seCall(t, svc.NFCSETransmit, stolen, ui.ErrSEClosed)
	stolen.Session = me.Session
	w.seCall(t, svc.NFCSEChannel, stolen, ui.ErrSEClosed)
	w.seCall(t, svc.NFCSEClose, stolen, "")
	if s, c := w.e.se.held(walletID); s != 1 || c != 1 {
		t.Fatalf("another app closed the wallet's session: %d sessions, %d channels", s, c)
	}

	// Sessions per app; channels of the whole element.
	for range ui.MaxSESessions - 1 {
		w.seCall(t, svc.NFCSEOpen, me, "")
	}
	w.seCall(t, svc.NFCSEOpen, me, ui.ErrSESessions)
	for range se.MaxChannels - 1 {
		w.seCall(t, svc.NFCSEChannel, me, "")
	}
	w.seCall(t, svc.NFCSEChannel, me, ui.ErrSENoChannel)

	// The app ended: every session and channel of it goes, the other
	// app's stays.
	w.seCall(t, svc.NFCSEEnd, svc.NFCSEArgs{App: walletID}, "")
	if s, c := w.e.se.held(walletID); s != 0 || c != 0 {
		t.Fatalf("after the app ended: %d sessions, %d channels", s, c)
	}
	a = me
	a.APDU = hex.EncodeToString(nfc.GetBalance)
	w.seCall(t, svc.NFCSETransmit, a, ui.ErrSEClosed)
	if s, _ := w.e.se.held("com.example.game"); s != 1 {
		t.Fatalf("the other app's session went too: %d", s)
	}
	me.Session = w.seCall(t, svc.NFCSEOpen, me, "").(ui.SESession).Session
	w.seCall(t, svc.NFCSEChannel, me, "")
}

// walletRelay is an app relaying the TSM's commands through se.*: a
// channel per applet the TSM names, each command transmitted as it came.
// The element leaves after the nth command (from 1) when leaves says so:
// nothing after it reaches the element.
type walletRelay struct {
	w      *world
	me     svc.NFCSEArgs
	chans  map[string]string
	leaves func(n int, cmd []byte) bool
	n      int
	gone   bool
}

func (r *walletRelay) Transmit(aid, cmd []byte) ([]byte, error) {
	if r.gone {
		return nil, errors.New(ui.ErrSENoReader)
	}
	a := r.me
	k := strings.ToUpper(hex.EncodeToString(aid))
	if r.chans[k] == "" {
		a.AID = k
		out, err := r.w.call(svc.NFCSEChannel, a)
		if err != nil {
			return nil, err
		}
		r.chans[k] = out.(ui.SEChannel).Channel
	}
	a.Channel, a.APDU = r.chans[k], hex.EncodeToString(cmd)
	out, err := r.w.call(svc.NFCSETransmit, a)
	if err != nil {
		return nil, err
	}
	r.n++
	r.gone = r.leaves != nil && r.leaves(r.n, cmd)
	return hex.DecodeString(out.(ui.SETransmitRes).APDU)
}

func (w *world) relay(t *testing.T, url, app, identity, job string) error {
	t.Helper()
	me := svc.NFCSEArgs{App: app, Identity: identity, Reader: "eSE1"}
	me.Session = w.seCall(t, svc.NFCSEOpen, me, "").(ui.SESession).Session
	defer w.call(svc.NFCSEClose, me)
	return tsm.Relay(context.Background(), http.DefaultClient, url, job, &walletRelay{w: w, me: me, chans: map[string]string{}})
}

// The TSM stand-in installs its security domain and the purse in eSE1
// and personalises it through the wallet's se.* session, the wallet only
// relaying; an app the rules do not name reaches no security domain. The
// issuer's rule names the wallet for the ISD, the TSM writes the rules
// for its domain and the purse into the element's ARA-M. The domains,
// their keys, the purse and the rules survive nfcd's restart, and the
// TSM takes the service and its rules out through the next process.
func TestTSMThroughTheWallet(t *testing.T) {
	dir := t.TempDir()
	w := newWorld(t, dir)
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: hex.EncodeToString(se.ISDAID), Rules: true, Allow: []string{walletKey}})
	srv := httptest.NewServer(&tsm.Server{ISD: se.TestISDKeys, App: appHash(walletKey), Service: tsm.Transit})
	defer srv.Close()
	applet := strings.ToUpper(hex.EncodeToString(tsm.Transit.Applet))

	if err := w.relay(t, srv.URL, "com.example.game", "BADBAD", tsm.JobInstall); err == nil || err.Error() != ui.ErrSEDenied {
		t.Fatalf("an app without a rule for the ISD: %v", err)
	}
	if err := w.relay(t, srv.URL, walletID, walletKey, tsm.JobInstall); err != nil {
		t.Fatal(err)
	}
	me := svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: "eSE1", AID: applet}
	me.Session = w.seCall(t, svc.NFCSEOpen, me, "").(ui.SESession).Session
	me.Channel = w.seCall(t, svc.NFCSEChannel, me, "").(ui.SEChannel).Channel
	me.APDU = hex.EncodeToString(nfc.GetBalance)
	if r := w.seCall(t, svc.NFCSETransmit, me, "").(ui.SETransmitRes).APDU; r != "000001F49000" {
		t.Fatalf("the installed purse's balance: %s", r)
	}

	again := newWorld(t, dir)
	if b := again.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: applet, Read: true}).(svc.NFCSimSERes).Balance; b != 500 {
		t.Fatalf("the purse after a restart: %d", b)
	}
	// The ISD's sessions: the issuer's rule, the TSM's two of an install.
	if g := again.e.se.el.Image().GP; len(g.Domains) != 2 || g.Domains[0].Seq != 3 || g.Domains[1].Seq != 1 || len(g.Apps) != 1 {
		t.Fatalf("the registry after a restart: %+v", g)
	}
	again.walletRules(t, se.ISDAID, tsm.Transit.SSD, tsm.Transit.Applet)
	if err := again.relay(t, srv.URL, walletID, walletKey, tsm.JobRemove); err != nil {
		t.Fatal(err)
	}
	if b := again.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: applet, Read: true}).(svc.NFCSimSERes).Balance; b != -1 {
		t.Fatalf("the purse after its domain was removed: %d", b)
	}
	if g := again.e.se.el.Image().GP; len(g.Domains) != 1 || g.Domains[0].Seq != 4 {
		t.Fatalf("the registry after the removal: %+v", g)
	}
	again.walletRules(t, se.ISDAID)
}

// walletRules checks that eSE1's rules are the wallet's, every APDU
// allowed, for the applets want in order.
func (w *world) walletRules(t *testing.T, want ...[]byte) {
	t.Helper()
	got, err := w.e.se.el.Rules()
	var aids [][]byte
	for _, r := range got {
		if !bytes.Equal(r.Hash, appHash(walletKey)) || r.APDU != se.AccessAlways {
			t.Fatalf("a rule not the wallet's: %+v", r)
		}
		aids = append(aids, r.AID)
	}
	if err != nil || !slices.EqualFunc(aids, want, bytes.Equal) {
		t.Fatalf("the element's rules are for % X (%v), want % X", aids, err, want)
	}
}

// The element leaving in the middle of an install, right after INSTALL
// of the TSM's domain or at the ninth command (the domain with its keys),
// keeps nothing the wallet cannot reach: with the element back (nfcd's
// next process) the wallet's channel to the domain opens, as a wallet
// looks before it takes out what an unfinished install left; the remove
// job takes the domain out with its rule, and the next install goes
// through.
func TestTSMInstallTheElementLeft(t *testing.T) {
	srv := httptest.NewServer(&tsm.Server{ISD: se.TestISDKeys, App: appHash(walletKey), Service: tsm.Transit})
	defer srv.Close()
	ssd := strings.ToUpper(hex.EncodeToString(tsm.Transit.SSD))
	applet := strings.ToUpper(hex.EncodeToString(tsm.Transit.Applet))
	for _, c := range []struct {
		name   string
		leaves func(n int, cmd []byte) bool
	}{
		{"right after INSTALL of the domain", func(_ int, cmd []byte) bool { return cmd[1] == 0xE6 && cmd[2] == 0x0C }},
		{"at the ninth command", func(n int, _ []byte) bool { return n == 9 }},
	} {
		dir := t.TempDir()
		w := newWorld(t, dir)
		w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: hex.EncodeToString(se.ISDAID), Rules: true, Allow: []string{walletKey}})
		me := svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: "eSE1"}
		me.Session = w.seCall(t, svc.NFCSEOpen, me, "").(ui.SESession).Session
		err := tsm.Relay(context.Background(), http.DefaultClient, srv.URL, tsm.JobInstall, &walletRelay{w: w, me: me, chans: map[string]string{}, leaves: c.leaves})
		if err == nil || err.Error() != ui.ErrSENoReader {
			t.Fatalf("%s: the install: %v", c.name, err)
		}

		back := newWorld(t, dir)
		if g := back.e.se.el.Image().GP; len(g.Domains) != 2 || len(g.Apps) != 0 {
			t.Fatalf("%s: what the element kept: %+v", c.name, g)
		}
		probe := svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: "eSE1", AID: ssd}
		probe.Session = back.seCall(t, svc.NFCSEOpen, probe, "").(ui.SESession).Session
		if _, err := back.call(svc.NFCSEChannel, probe); err != nil {
			t.Fatalf("%s: the wallet's channel to the domain the element kept: %v", c.name, err)
		}
		back.call(svc.NFCSEClose, probe)
		if err := back.relay(t, srv.URL, walletID, walletKey, tsm.JobRemove); err != nil {
			t.Fatalf("%s: the remove: %v", c.name, err)
		}
		if g := back.e.se.el.Image().GP; len(g.Domains) != 1 || len(g.LoadFiles) != 0 || len(g.Apps) != 0 {
			t.Fatalf("%s: the registry after the remove: %+v", c.name, g)
		}
		back.walletRules(t, se.ISDAID)
		if err := back.relay(t, srv.URL, walletID, walletKey, tsm.JobInstall); err != nil {
			t.Fatalf("%s: the next install: %v", c.name, err)
		}
		if b := back.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: applet, Read: true}).(svc.NFCSimSERes).Balance; b != 500 {
			t.Fatalf("%s: the purse after the next install: %d", c.name, b)
		}
		back.walletRules(t, se.ISDAID, tsm.Transit.SSD, tsm.Transit.Applet)
	}
}

// The purse and the rules survive phone-nfcd's restart: a gate's debit
// and an app's top-up are in the next process's element, in a file only
// nfcd reads.
func TestElementSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	w := newWorld(t, dir)
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500, Allow: []string{walletKey}})
	w.policy(false, true, seCard)
	w.tap(t, svc.NFCTapArgs{Kind: "gate", Name: "metro", AID: transitAID, Fare: 200}, true, "Feiqian transit card")
	me := svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: "eSE1", AID: transitAID}
	me.Session = w.seCall(t, svc.NFCSEOpen, me, "").(ui.SESession).Session
	me.Channel = w.seCall(t, svc.NFCSEChannel, me, "").(ui.SEChannel).Channel
	me.APDU = hex.EncodeToString(se.Credit(50))
	w.seCall(t, svc.NFCSETransmit, me, "")

	st, err := os.Stat(filepath.Join(dir, "nfc", "se.json"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("the element's file: %v, mode %v", err, st.Mode())
	}
	again := newWorld(t, dir)
	if b := again.purse(t); b != 350 {
		t.Fatalf("the purse after a restart: %d, want 350", b)
	}
	me.Session = again.seCall(t, svc.NFCSEOpen, me, "").(ui.SESession).Session
	again.seCall(t, svc.NFCSEChannel, me, "")
	other := svc.NFCSEArgs{App: "com.example.game", Identity: "BADBAD", Reader: "eSE1", AID: transitAID}
	other.Session = again.seCall(t, svc.NFCSEOpen, other, "").(ui.SESession).Session
	again.seCall(t, svc.NFCSEChannel, other, ui.ErrSEDenied)
	again.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Remove: true})
	if b := again.purse(t); b != -1 {
		t.Fatalf("the purse taken out: %d", b)
	}
}
