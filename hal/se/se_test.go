package se

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/nfc"
)

var (
	purseAID = []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}
	otherAID = []byte{0xF0, 0x4B, 0x41, 0x52, 0x49, 0x4F}
)

const (
	wallet = "com.kario.wallet"
	game   = "com.example.game"
)

// echo answers every command with its class byte, and counts what it got.
type echo struct{ cmds, reader int }

func (e *echo) Process(cmd []byte, contactless bool) []byte {
	e.cmds++
	if contactless {
		e.reader++
	}
	return []byte{cmd[0], 0x90, 0x00}
}

func TestAccessRules(t *testing.T) {
	s := NewSim("eSE1")
	s.Install(purseAID, NewPurse(0))
	s.Install(otherAID, &echo{})
	if s.Allowed(wallet, purseAID) {
		t.Fatal("with no rules an app reaches an applet")
	}
	s.SetRules([]Rule{
		{AID: purseAID, App: wallet, Allow: true},
		{AID: purseAID, Allow: false},
		{App: game, Allow: true},
	})
	for _, c := range []struct {
		app  string
		aid  []byte
		want bool
	}{
		{wallet, purseAID, true},  // the applet and the app
		{game, purseAID, false},   // the applet and every app, before every applet and the app
		{game, otherAID, true},    // every applet and the app
		{wallet, otherAID, false}, // no rule
	} {
		if got := s.Allowed(c.app, c.aid); got != c.want {
			t.Errorf("%s to %X: %v, want %v", c.app, c.aid, got, c.want)
		}
	}
	if _, _, err := s.OpenSession(game).OpenLogicalChannel(purseAID); !errors.Is(err, ErrDenied) {
		t.Fatalf("another app opened a channel to the wallet's purse: %v", err)
	}
	s.SetRules([]Rule{{AID: purseAID, App: wallet, Allow: true}, {AID: purseAID, App: wallet, Allow: false}})
	if s.Allowed(wallet, purseAID) {
		t.Fatal("of two rules as specific that disagree, the one allowing won")
	}
	s.SetRules([]Rule{{Allow: true}})
	if !s.Allowed(game, purseAID) {
		t.Fatal("a rule for every app and every applet let nobody through")
	}
}

// What an applet tells of a reader's transactions goes to the apps the
// rules give it to: a rule's NFC-AR-DO, else what the rule gives of the
// applet, the most specific rules deciding as for channels.
func TestEventRules(t *testing.T) {
	never, always := false, true
	s := NewSim("eSE1")
	if s.EventsAllowed(wallet, purseAID) {
		t.Fatal("with no rules an app has an applet's transactions")
	}
	s.SetRules([]Rule{
		{AID: purseAID, App: wallet, Allow: true},
		{AID: purseAID, App: game, Allow: true, NFC: &never},
		{AID: otherAID, App: game, NFC: &always},
		{AID: otherAID, Allow: true},
	})
	for _, c := range []struct {
		app             string
		aid             []byte
		channel, events bool
	}{
		{wallet, purseAID, true, true},                // no NFC-AR-DO: as the channels
		{game, purseAID, true, false},                 // NFC-AR-DO never
		{game, otherAID, false, true},                 // NFC-AR-DO always, APDUs never
		{wallet, otherAID, true, true},                // the applet and every app
		{"com.example.other", purseAID, false, false}, // no rule
	} {
		if ch, ev := s.Allowed(c.app, c.aid), s.EventsAllowed(c.app, c.aid); ch != c.channel || ev != c.events {
			t.Errorf("%s and %X: channels %v, events %v; want %v, %v", c.app, c.aid, ch, ev, c.channel, c.events)
		}
	}
	s.SetRules([]Rule{{AID: purseAID, App: wallet, Allow: true, NFC: &always}, {AID: purseAID, App: wallet, Allow: true, NFC: &never}})
	if s.EventsAllowed(wallet, purseAID) {
		t.Fatal("of two rules as specific that disagree on the events, the one giving them won")
	}
	s.SetRules([]Rule{{AID: purseAID, App: wallet, NFC: &always}, {AID: purseAID, App: wallet}})
	if s.Allowed(wallet, purseAID) || !s.EventsAllowed(wallet, purseAID) {
		t.Fatal("a rule without NFC-AR-DO decided the events over one as specific that has it")
	}
}

func TestChannelsPerSession(t *testing.T) {
	s := NewSim("eSE1")
	a, b := &echo{}, &echo{}
	s.Install(purseAID, a)
	s.Install(otherAID, b)
	s.SetRules([]Rule{{Allow: true}})
	one, two := s.OpenSession(wallet), s.OpenSession(game)
	c1, sel, err := one.OpenLogicalChannel(purseAID)
	if err != nil || c1.Number() != 1 || ChannelOf(sel[0]) != 1 {
		t.Fatalf("the first channel: %v, number %d, its SELECT's class %X", err, c1.Number(), sel)
	}
	c2, _, err := two.OpenLogicalChannel(otherAID)
	if err != nil || c2.Number() != 2 {
		t.Fatalf("the second session's channel: %v, number %d (the element's numbers are shared)", err, c2.Number())
	}
	c3, _, _ := one.OpenLogicalChannel(otherAID)
	if _, err := c3.Transmit([]byte{0x80, 0x01, 0x00, 0x00}); err != nil || b.cmds != 3 || a.cmds != 1 {
		t.Fatalf("each channel has its own applet: %v, purse %d, other %d commands", err, a.cmds, b.cmds)
	}
	one.Close()
	if _, err := c1.Transmit([]byte{0x80, 0x01, 0x00, 0x00}); !errors.Is(err, ErrClosed) {
		t.Fatalf("a channel of a closed session: %v", err)
	}
	if _, _, err := one.OpenLogicalChannel(purseAID); !errors.Is(err, ErrClosed) {
		t.Fatalf("a closed session opened a channel: %v", err)
	}
	if r, err := c2.Transmit([]byte{0x80, 0x01, 0x00, 0x00}); err != nil || ChannelOf(r[0]) != 2 {
		t.Fatalf("another session's channel stays: %X, %v", r, err)
	}
	three := s.OpenSession(wallet)
	if c, _, err := three.OpenLogicalChannel(purseAID); err != nil || c.Number() != 1 {
		t.Fatalf("the number a closed session freed: %v", err)
	}
	for n := 3; n <= MaxChannels; n++ {
		if c, _, err := three.OpenLogicalChannel(purseAID); err != nil || c.Number() != n {
			t.Fatalf("channel %d: %v", n, err)
		}
	}
	if _, _, err := three.OpenLogicalChannel(purseAID); !errors.Is(err, ErrNoChannel) {
		t.Fatalf("a %dth logical channel: %v", MaxChannels+1, err)
	}
	if _, _, err := two.OpenLogicalChannel([]byte{0xA0, 0x00}); !errors.Is(err, ErrNoApplet) {
		t.Fatalf("an applet not installed: %v", err)
	}
	s.Install(otherAID, nil)
	if _, err := c2.Transmit([]byte{0x80, 0x01, 0x00, 0x00}); !errors.Is(err, ErrClosed) {
		t.Fatalf("a channel to an applet taken out: %v", err)
	}
}

func TestTransmit(t *testing.T) {
	s := NewSim("eSE1")
	e := &echo{}
	s.Install(purseAID, e)
	s.SetRules([]Rule{{Allow: true}})
	ss := s.OpenSession(wallet)
	var chans []*Channel
	for range 6 {
		c, _, err := ss.OpenLogicalChannel(purseAID)
		if err != nil {
			t.Fatal(err)
		}
		chans = append(chans, c)
	}
	for _, c := range []struct {
		ch       int
		cla, out byte
	}{
		{1, 0x00, 0x01}, {1, 0x80, 0x81}, {3, 0x93, 0x93}, {4, 0x80, 0xC0}, {6, 0x10, 0x52},
	} {
		r, err := chans[c.ch-1].Transmit([]byte{c.cla, 0xCA, 0x00, 0x00})
		if err != nil || r[0] != c.out || ChannelOf(r[0]) != c.ch {
			t.Errorf("class %02X on channel %d: the applet got %02X (%v), want %02X", c.cla, c.ch, r[0], err, c.out)
		}
	}
	before := e.cmds
	for _, cmd := range [][]byte{{0x00, 0x70, 0x00, 0x00, 0x01}, {0x00, 0x70, 0x80, 0x01}, nfc.Select(otherAID)} {
		if _, err := chans[0].Transmit(cmd); !errors.Is(err, ErrForbidden) {
			t.Errorf("% X through a channel: %v", cmd, err)
		}
	}
	if e.cmds != before {
		t.Fatalf("a refused command reached the applet")
	}
}

func TestPurse(t *testing.T) {
	p := NewPurse(300)
	debit := nfc.Debit(200, 7)
	if r := p.Process(debit, false); !bytes.Equal(r, SWSecurity) {
		t.Fatalf("an app debited the purse: % X", r)
	}
	if r := p.Process(Credit(500), true); !bytes.Equal(r, SWSecurity) {
		t.Fatalf("a reader topped the purse up: % X", r)
	}
	if r := p.Process(debit, true); nfc.SW(r) != 0x9000 || binary.BigEndian.Uint32(r) != 100 {
		t.Fatalf("a reader's debit: % X", r)
	}
	if r := p.Process(debit, true); !bytes.Equal(r, nfc.SWInsufficient) || p.Balance() != 100 {
		t.Fatalf("a debit beyond the balance: % X, balance %d", r, p.Balance())
	}
	if r := p.Process(Credit(500), false); nfc.SW(r) != 0x9000 || p.Balance() != 600 {
		t.Fatalf("an app's top-up: % X, balance %d", r, p.Balance())
	}
}

// The element tells what its purse did for a reader (hal/nfc's
// Transactor, EVT_TRANSACTION): each debit once, with the purse's AID, the
// fare and the balance after it; a balance read, a refused debit, an
// app's channel and a field gone tell nothing.
func TestPurseTellsDebits(t *testing.T) {
	s := NewSim("eSE1")
	s.Install(purseAID, NewPurse(300))
	if r := s.Contactless(nfc.Select(purseAID)); nfc.SW(r) != 0x9000 {
		t.Fatalf("select: % X", r)
	}
	if aid, data := s.Transaction(); aid != nil || data != nil {
		t.Fatalf("a select told % X % X", aid, data)
	}
	s.Contactless(nfc.Debit(200, 7))
	if aid, data := s.Transaction(); !bytes.Equal(aid, purseAID) || !bytes.Equal(data, PurseNotice(200, 100)) {
		t.Fatalf("a debit told % X % X", aid, data)
	}
	if aid, _ := s.Transaction(); aid != nil {
		t.Fatal("a debit told twice")
	}
	s.Contactless(nfc.GetBalance)
	s.Contactless(nfc.Debit(200, 7))
	if aid, data := s.Transaction(); aid != nil {
		t.Fatalf("a balance read or a refused debit told % X", data)
	}
	s.SetRules([]Rule{{AID: purseAID, App: wallet, Allow: true}})
	c, _, err := s.OpenSession(wallet).OpenLogicalChannel(purseAID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Transmit(Credit(500)); err != nil {
		t.Fatal(err)
	}
	if aid, _ := s.Transaction(); aid != nil {
		t.Fatal("a top-up through a channel told")
	}
	s.Contactless(nfc.Debit(200, 7))
	s.Reset()
	s.Contactless(nfc.Select(purseAID))
	if aid, data := s.Transaction(); aid != nil {
		t.Fatalf("a debit not told before the field went told at the next tap: % X", data)
	}
	if p := PurseNotice(200, 100); hex.EncodeToString(p) != "c208000000c800000064" {
		t.Fatalf("notice % X", p)
	}
}

// An element's image gives back its purses with their balances and its
// rules; applets that keep no state, and ones whose kind or state does not
// read, are left out.
func TestImage(t *testing.T) {
	s := NewSim("eSE1")
	s.Install(purseAID, NewPurse(300))
	s.Install(otherAID, &echo{})
	never := false
	rules := []Rule{{AID: purseAID, App: wallet, Allow: true}, {App: game}, {AID: otherAID, App: wallet, Allow: true, NFC: &never}}
	s.SetRules(rules)
	if p := s.Applet(purseAID).(*Purse); p.Process(nfc.Debit(120, 1), true) == nil || p.Balance() != 180 {
		t.Fatalf("debit: balance %d", p.Balance())
	}
	raw, err := json.Marshal(s.Image())
	if err != nil {
		t.Fatal(err)
	}
	var im Image
	if err := json.Unmarshal(raw, &im); err != nil {
		t.Fatal(err)
	}
	if len(im.Applets) != 1 || im.Applets[0].AID != "F04651545241" || im.Applets[0].Kind != PurseKind {
		t.Fatalf("image %s: want the purse alone", raw)
	}
	im.Applets = append(im.Applets, AppletImage{AID: "F0010203040506", Kind: "ticket", State: json.RawMessage(`{}`)},
		AppletImage{AID: "F0010203040507", Kind: PurseKind, State: json.RawMessage(`{"balance":-1}`)})
	again := NewSim("eSE1")
	err = again.Restore(im, map[string]func(json.RawMessage) (Applet, error){PurseKind: LoadPurse})
	if err == nil || !strings.Contains(err.Error(), "ticket") || !strings.Contains(err.Error(), "0 or more") {
		t.Fatalf("an unknown kind and a bad state: %v", err)
	}
	p, ok := again.Applet(purseAID).(*Purse)
	if !ok || p.Balance() != 180 || again.Applet([]byte{0xF0, 0x01, 0x02, 0x03, 0x04, 0x05, 0x07}) != nil {
		t.Fatalf("restored: %#v", again.Applet(purseAID))
	}
	if !again.Allowed(wallet, purseAID) || again.Allowed(game, otherAID) || again.Allowed(game, purseAID) {
		t.Fatal("the rules were not restored")
	}
	if !again.EventsAllowed(wallet, purseAID) || !again.Allowed(wallet, otherAID) || again.EventsAllowed(wallet, otherAID) {
		t.Fatal("a rule's NFC-AR-DO was not restored")
	}
}

// Refresh takes in what another holder of the card wrote between a
// reader's commands: the purse the reader chose keeps its place with the
// new balance, so the next debit is taken from that; a purse the image
// lacks goes, a new one comes, an applet keeping no state stays, and one
// whose state does not read keeps the old.
func TestRefresh(t *testing.T) {
	kinds := map[string]func(json.RawMessage) (Applet, error){PurseKind: LoadPurse}
	third := []byte{0xF0, 0x01, 0x02, 0x03, 0x04, 0x05}
	s := NewSim("SIM1")
	s.Install(purseAID, NewPurse(500))
	s.Install(otherAID, NewPurse(100))
	e := &echo{}
	s.Install(third, e)
	if r := s.Contactless(nfc.Select(purseAID)); nfc.SW(r) != 0x9000 {
		t.Fatalf("select: % X", r)
	}
	im := Image{Applets: []AppletImage{
		{AID: "F04651545241", Kind: PurseKind, State: json.RawMessage(`{"balance":800}`)},
		{AID: "F0AABBCCDD", Kind: PurseKind, State: json.RawMessage(`{"balance":50}`)},
	}, Rules: []Rule{{AID: purseAID, App: wallet, Allow: true}}}
	if err := s.Refresh(im, kinds); err != nil {
		t.Fatal(err)
	}
	if r := s.Contactless(nfc.Debit(200, 7)); nfc.SW(r) != 0x9000 || binary.BigEndian.Uint32(r) != 600 {
		t.Fatalf("the reader's debit after the refresh: % X, want 600 left", r)
	}
	if s.Applet(otherAID) != nil || s.Applet(third) != e || !s.Allowed(wallet, purseAID) {
		t.Fatalf("after the refresh: %+v, the echo there %v", s.Image(), s.Applet(third) == e)
	}
	if p, ok := s.Applet([]byte{0xF0, 0xAA, 0xBB, 0xCC, 0xDD}).(*Purse); !ok || p.Balance() != 50 {
		t.Fatalf("the new purse: %#v", s.Applet([]byte{0xF0, 0xAA, 0xBB, 0xCC, 0xDD}))
	}
	im.Applets[0].State = json.RawMessage(`{"balance":-5}`)
	if err := s.Refresh(im, kinds); err == nil || s.Applet(purseAID).(*Purse).Balance() != 600 {
		t.Fatalf("a state that does not read: %v, balance %d", err, s.Applet(purseAID).(*Purse).Balance())
	}
}

func TestContactless(t *testing.T) {
	s := NewSim("eSE1")
	e := &echo{}
	s.Install(otherAID, e)
	if r := s.Contactless(nfc.Select(purseAID)); !bytes.Equal(r, nfc.SWNotFound) {
		t.Fatalf("a SELECT of an applet not installed: % X", r)
	}
	if r := s.Contactless(nfc.GetBalance); !bytes.Equal(r, nfc.SWConditions) {
		t.Fatalf("a command with no applet chosen: % X", r)
	}
	s.Contactless(nfc.Select(otherAID))
	s.Contactless(nfc.GetBalance)
	if e.reader != 2 {
		t.Fatalf("the reader's commands reach the applet it chose, with no access rule: %d", e.reader)
	}
	s.Reset()
	if r := s.Contactless(nfc.GetBalance); !bytes.Equal(r, nfc.SWConditions) || e.reader != 2 {
		t.Fatalf("a command after the field went: % X", r)
	}
}

// The purse in the element pays a gate through the controller while
// nothing on the host side runs: nobody reads the controller's events, no
// app and no phone-nfcd answers.
func TestGateWithTheHostSilent(t *testing.T) {
	e := NewSim("eSE1")
	p := NewPurse(500)
	e.Install(purseAID, p)
	c := nfc.NewSim()
	c.SetSE(e)
	if err := c.Present(&nfc.Identity{SE: []nfc.OffHostAID{{AID: purseAID, Powers: nfc.PowersAll}}}); err != nil {
		t.Fatal(err)
	}
	gate := nfc.TransitGate{Name: "line 1", AID: purseAID, Fare: 200}
	if r := c.Tap(gate, 100*time.Millisecond); !r.OK || r.Note != "balance 300" || p.Balance() != 300 {
		t.Fatalf("the gate: %+v, balance %d", r, p.Balance())
	}
	for {
		select {
		case ev := <-c.Events():
			if ev.Type == nfc.EventAPDU {
				t.Fatalf("a command of the gate reached the host: % X", ev.APDU)
			}
			continue
		default:
		}
		break
	}
	if r := c.Tap(nfc.TransitGate{Name: "line 1", AID: purseAID, Fare: 400}, 100*time.Millisecond); r.OK || r.Note != "insufficient balance" {
		t.Fatalf("a fare above the balance: %+v", r)
	}
}
