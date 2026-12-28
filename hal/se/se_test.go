package se

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/nfc"
)

var (
	purseAID = []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x41}
	otherAID = []byte{0xF0, 0x4B, 0x41, 0x52, 0x49, 0x4F}
)

// wallet and game are apps as the system names them to the element: the
// SHA-256 of their developer keys in hex (uicc.go's hashOf); a rule names
// them by the hash (walletHash, otherHash).
var (
	wallet = strings.Repeat("11", 32)
	game   = strings.Repeat("22", 32)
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

// rule is the rule letting app (hex, "" every app) reach the applet aid
// (nil every applet) with its APDUs as access says.
func rule(aid []byte, app string, access Access) SEACRule {
	return SEACRule{AID: aid, Hash: hashOf(app), APDU: access}
}

// setRules makes the ARA-M of s hold rules alone, written as its issuer
// writes them (IssueRules, through the issuer security domain, which s
// is given if it has none).
func setRules(t *testing.T, s *Sim, rules ...SEACRule) {
	t.Helper()
	if s.gp == nil {
		if err := s.InstallISD(TestISDKeys, nil); err != nil {
			t.Fatal(err)
		}
	}
	cmds := [][]byte{{0xF1, 0x00}}
	for _, r := range rules {
		cmds = append(cmds, StoreRule(r))
	}
	if err := IssueRules(s, TestISDKeys, cmds...); err != nil {
		t.Fatal(err)
	}
}

// reaches: app opens a channel to the applet aid (closed after); a
// refusal other than the rules' fails the test.
func reaches(t *testing.T, s *Sim, app string, aid []byte) bool {
	t.Helper()
	ss := s.OpenSession(app)
	defer ss.Close()
	_, _, err := ss.OpenLogicalChannel(aid)
	if err != nil && !errors.Is(err, ErrDenied) {
		t.Fatalf("%s to %X: %v", app, aid, err)
	}
	return err == nil
}

// hears: the rules give app the applet aid's transactions.
func hears(t *testing.T, s *Sim, app string, aid []byte) bool {
	t.Helper()
	ok, err := s.EventsAllowed(app, aid)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// number is the element's number of channel c (its handle, "n.serial").
func number(c *UICCChannel) int {
	n, _, _ := strings.Cut(c.ch, ".")
	i, _ := strconv.Atoi(n)
	return i
}

// The element's rules are its ARA-M's, decided as SEAC has it (TestDecide
// has every case): none, nobody reaches anything; a rule for the applet
// naming another app keeps the app out of it.
func TestAccessRules(t *testing.T) {
	s := NewSim("eSE1")
	s.Install(purseAID, NewPurse(0))
	s.Install(otherAID, &echo{})
	if reaches(t, s, wallet, purseAID) {
		t.Fatal("with no rules an app reaches an applet")
	}
	setRules(t, s, rule(purseAID, wallet, AccessAlways), rule(purseAID, "", AccessNever), rule(nil, game, AccessAlways))
	for _, c := range []struct {
		app  string
		aid  []byte
		want bool
	}{
		{wallet, purseAID, true},  // the applet and the app
		{game, purseAID, false},   // the applet and every app, before every applet and the app
		{game, otherAID, true},    // every applet and the app
		{wallet, otherAID, false}, // every applet naming another app
	} {
		if got := reaches(t, s, c.app, c.aid); got != c.want {
			t.Errorf("%s to %X: %v, want %v", c.app, c.aid, got, c.want)
		}
	}
	if _, _, err := s.OpenSession(game).OpenLogicalChannel(purseAID); !errors.Is(err, ErrDenied) {
		t.Fatalf("another app opened a channel to the wallet's purse: %v", err)
	}
	setRules(t, s, rule(nil, "", AccessAlways))
	if !reaches(t, s, game, purseAID) || !reaches(t, s, "image:com.example.game", purseAID) {
		t.Fatal("a rule for every app and every applet let nobody through")
	}
}

// What an applet tells of a reader's transactions goes to the apps the
// rules give it to: a rule's NFC-AR-DO, else what the rule gives of the
// applet, the most specific rules deciding as for channels. Two
// REF-AR-DOs for one applet and app in one store are combined, a refusal
// winning.
func TestEventRules(t *testing.T) {
	never, always := false, true
	s := NewSim("eSE1")
	if hears(t, s, wallet, purseAID) {
		t.Fatal("with no rules an app has an applet's transactions")
	}
	s.Install(purseAID, &echo{})
	s.Install(otherAID, &echo{})
	nfcRule := func(aid []byte, app string, access Access, nfc *bool) SEACRule {
		r := rule(aid, app, access)
		r.NFC = nfc
		return r
	}
	setRules(t, s, rule(purseAID, wallet, AccessAlways), nfcRule(purseAID, game, AccessAlways, &never),
		nfcRule(otherAID, game, AccessNever, &always), rule(otherAID, "", AccessAlways))
	third := strings.Repeat("33", 32)
	for _, c := range []struct {
		app             string
		aid             []byte
		channel, events bool
	}{
		{wallet, purseAID, true, true},   // no NFC-AR-DO: as the channels
		{game, purseAID, true, false},    // NFC-AR-DO never
		{game, otherAID, false, true},    // NFC-AR-DO always, APDUs never
		{wallet, otherAID, false, false}, // the applet's rule naming another app
		{third, purseAID, false, false},  // no rule
	} {
		if ch, ev := reaches(t, s, c.app, c.aid), hears(t, s, c.app, c.aid); ch != c.channel || ev != c.events {
			t.Errorf("%s and %X: channels %v, events %v; want %v, %v", c.app, c.aid, ch, ev, c.channel, c.events)
		}
	}
	both := func(a, b SEACRule) []byte { return berTLV(0xF0, append(encodeRule(a), encodeRule(b)...)) }
	if err := IssueRules(s, TestISDKeys, []byte{0xF1, 0x00}, both(nfcRule(purseAID, wallet, AccessAlways, &always), nfcRule(purseAID, wallet, AccessAlways, &never))); err != nil {
		t.Fatal(err)
	}
	if hears(t, s, wallet, purseAID) {
		t.Fatal("of two rules as specific that disagree on the events, the one giving them won")
	}
	if err := IssueRules(s, TestISDKeys, []byte{0xF1, 0x00}, both(nfcRule(purseAID, wallet, AccessNone, &always), rule(purseAID, wallet, AccessNever))); err != nil {
		t.Fatal(err)
	}
	if reaches(t, s, wallet, purseAID) || !hears(t, s, wallet, purseAID) {
		t.Fatal("a rule without NFC-AR-DO decided the events over one as specific that has it")
	}
}

// Each app opens channels on the element's numbers, the lowest free, the
// enforcer's own channel to the ARA-M taken and given back before each.
func TestChannelsPerSession(t *testing.T) {
	s := NewSim("eSE1")
	a, b := &echo{}, &echo{}
	s.Install(purseAID, a)
	s.Install(otherAID, b)
	setRules(t, s, rule(nil, "", AccessAlways))
	one, two := s.OpenSession(wallet), s.OpenSession(game)
	c1, sel, err := one.OpenLogicalChannel(purseAID)
	if err != nil || number(c1) != 1 || ChannelOf(sel[0]) != 1 {
		t.Fatalf("the first channel: %v, number %d, its SELECT's class %X", err, number(c1), sel)
	}
	c2, _, err := two.OpenLogicalChannel(otherAID)
	if err != nil || number(c2) != 2 {
		t.Fatalf("the second session's channel: %v, number %d (the element's numbers are shared)", err, number(c2))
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
	if _, _, err := two.OpenLogicalChannel([]byte{0xA0, 0x00, 0x00, 0x00, 0x01}); !errors.Is(err, ErrNoApplet) {
		t.Fatalf("an applet not installed: %v", err)
	}
	three := s.OpenSession(wallet)
	if c, _, err := three.OpenLogicalChannel(purseAID); err != nil || number(c) != 1 {
		t.Fatalf("the number a closed session freed: %v", err)
	}
	for n := 3; n <= MaxChannels; n++ {
		if c, _, err := three.OpenLogicalChannel(purseAID); err != nil || number(c) != n {
			t.Fatalf("channel %d: %v", n, err)
		}
	}
	if _, _, err := three.OpenLogicalChannel(purseAID); !errors.Is(err, ErrNoChannel) {
		t.Fatalf("a %dth logical channel: %v", MaxChannels+1, err)
	}
	s.Install(otherAID, nil)
	if _, err := c2.Transmit([]byte{0x80, 0x01, 0x00, 0x00}); !errors.Is(err, ErrClosed) {
		t.Fatalf("a channel to an applet taken out: %v", err)
	}
	if s.channels() != MaxChannels-1 {
		t.Fatalf("%d channels open after the one to the applet taken out", s.channels())
	}
}

func TestTransmit(t *testing.T) {
	s := NewSim("eSE1")
	e := &echo{}
	s.Install(purseAID, e)
	setRules(t, s, rule(nil, "", AccessAlways))
	ss := s.OpenSession(wallet)
	var chans []*UICCChannel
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
	setRules(t, s, rule(purseAID, wallet, AccessAlways))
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
// ARA-M's rules; applets that keep no state, and ones whose kind or state
// does not read, are left out.
func TestImage(t *testing.T) {
	s := NewSim("eSE1")
	s.Install(purseAID, NewPurse(300))
	s.Install(otherAID, &echo{})
	never := false
	quiet := rule(otherAID, wallet, AccessAlways)
	quiet.NFC = &never
	setRules(t, s, rule(purseAID, wallet, AccessAlways), rule(nil, game, AccessNever), quiet)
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
	if im.ARAM == nil || len(im.ARAM.Rules) != 3 || im.ARAM.Refresh == 0 {
		t.Fatalf("image %s: want the ARA-M's three rules", raw)
	}
	im.Applets = append(im.Applets, AppletImage{AID: "F0010203040506", Kind: "ticket", State: json.RawMessage(`{}`)},
		AppletImage{AID: "F0010203040507", Kind: PurseKind, State: json.RawMessage(`{"balance":-1}`)})
	again := NewSim("eSE1")
	if err := again.InstallISD(TestISDKeys, nil); err != nil {
		t.Fatal(err)
	}
	again.Install(otherAID, &echo{})
	err = again.Restore(im, map[string]func(json.RawMessage) (Applet, error){PurseKind: LoadPurse})
	if err == nil || !strings.Contains(err.Error(), "ticket") || !strings.Contains(err.Error(), "0 or more") {
		t.Fatalf("an unknown kind and a bad state: %v", err)
	}
	p, ok := again.Applet(purseAID).(*Purse)
	if !ok || p.Balance() != 180 || again.Applet([]byte{0xF0, 0x01, 0x02, 0x03, 0x04, 0x05, 0x07}) != nil {
		t.Fatalf("restored: %#v", again.Applet(purseAID))
	}
	if !reaches(t, again, wallet, purseAID) || reaches(t, again, game, otherAID) || reaches(t, again, game, purseAID) {
		t.Fatal("the rules were not restored")
	}
	if !hears(t, again, wallet, purseAID) || !reaches(t, again, wallet, otherAID) || hears(t, again, wallet, otherAID) {
		t.Fatal("a rule's NFC-AR-DO was not restored")
	}
	if r := again.Image().ARAM; r.Refresh != im.ARAM.Refresh || !slices.Equal(r.Rules, im.ARAM.Rules) {
		t.Fatalf("the ARA-M after a restore: %+v, want %+v", r, im.ARAM)
	}

	// An image of before the element had an ARA-M: its rules were Go
	// values, which it holds no more; the element starts with none.
	old := []byte(`{"applets":[],"rules":[{"aid":"8EZRVFJB","app":"` + wallet + `","allow":true},{"allow":true}]}`)
	var before Image
	if err := json.Unmarshal(old, &before); err != nil {
		t.Fatal(err)
	}
	if err := again.Restore(before, nil); err != nil {
		t.Fatal(err)
	}
	if reaches(t, again, wallet, purseAID) || reaches(t, again, game, otherAID) || len(again.Image().ARAM.Rules) != 0 {
		t.Fatal("an image without an ARA-M left rules")
	}
	bad := *im.ARAM
	bad.Rules = []string{"E203"}
	if err := again.Restore(Image{ARAM: &bad}, nil); err == nil {
		t.Fatal("rules that do not read restored")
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
	}, ARAM: &ARAMImage{Rules: []string{key(encodeRule(rule(purseAID, wallet, AccessAlways)))}, Refresh: 4}}
	if err := s.Refresh(im, kinds); err != nil {
		t.Fatal(err)
	}
	if r := s.Contactless(nfc.Debit(200, 7)); nfc.SW(r) != 0x9000 || binary.BigEndian.Uint32(r) != 600 {
		t.Fatalf("the reader's debit after the refresh: % X, want 600 left", r)
	}
	if s.Applet(otherAID) != nil || s.Applet(third) != e || !reaches(t, s, wallet, purseAID) {
		t.Fatalf("after the refresh: %+v, the echo there %v", s.Image(), s.Applet(third) == e)
	}
	if p, ok := s.Applet([]byte{0xF0, 0xAA, 0xBB, 0xCC, 0xDD}).(*Purse); !ok || p.Balance() != 50 {
		t.Fatalf("the new purse: %#v", s.Applet([]byte{0xF0, 0xAA, 0xBB, 0xCC, 0xDD}))
	}
	im.Applets[0].State = json.RawMessage(`{"balance":-5}`)
	if err := s.Refresh(im, kinds); err == nil || s.Applet(purseAID).(*Purse).Balance() != 600 {
		t.Fatalf("a state that does not read: %v, balance %d", err, s.Applet(purseAID).(*Purse).Balance())
	}
	im.Applets[0].State, im.ARAM = json.RawMessage(`{"balance":600}`), nil
	if err := s.Refresh(im, kinds); err != nil || reaches(t, s, wallet, purseAID) {
		t.Fatalf("an image without an ARA-M (as telephonyd writes the card first): %v; the rule stayed", err)
	}
}

// getDatas counts the GET DATA commands its applet had, by P1-P2.
type getDatas struct {
	Applet
	mu sync.Mutex
	n  map[uint16]int
}

func (g *getDatas) Process(cmd []byte, contactless bool) []byte {
	if len(cmd) >= 4 && cmd[1] == 0xCA {
		g.mu.Lock()
		g.n[uint16(cmd[2])<<8|uint16(cmd[3])]++
		g.mu.Unlock()
	}
	return g.Applet.Process(cmd, contactless)
}

func (g *getDatas) of(p1p2 uint16) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.n[p1p2]
}

// The element's ARA-M, read by its enforcer while a session is open: its
// rules once while its refresh tag stays, again after the issuer added a
// rule (which moves the tag), kept through a refresh that changed only a
// balance, and read again after one that brought other rules under the
// tag kept (the card's file begun again counts its tag from 0 once
// more). Before, each channel read every rule.
func TestARAMReadUnderItsTag(t *testing.T) {
	kinds := map[string]func(json.RawMessage) (Applet, error){PurseKind: LoadPurse}
	s := NewSim("SIM1")
	s.Install(purseAID, NewPurse(500))
	setRules(t, s, rule(purseAID, wallet, AccessAlways))
	counted := &getDatas{Applet: s.aram, n: map[uint16]int{}}
	s.mu.Lock()
	s.applets[key(ARAM)] = counted
	s.mu.Unlock()
	hold := s.OpenSession(wallet)
	defer hold.Close()
	reads := func(want int) {
		t.Helper()
		if n := counted.of(0xFF40); n != want {
			t.Fatalf("the rules read %d times; want %d", n, want)
		}
	}
	for range 3 {
		if !reaches(t, s, wallet, purseAID) {
			t.Fatal("the wallet's rule")
		}
	}
	if reaches(t, s, game, purseAID) {
		t.Fatal("the game reaches the purse with no rule for it")
	}
	reads(1)
	if n := counted.of(0xDF20); n != 4 {
		t.Fatalf("the tag asked %d times; want 4", n)
	}

	tag := s.Image().ARAM.Refresh
	if err := IssueRules(s, TestISDKeys, StoreRule(rule(purseAID, game, AccessAlways))); err != nil {
		t.Fatal(err)
	}
	if s.Image().ARAM.Refresh == tag {
		t.Fatal("a rule added did not move the tag")
	}
	if !reaches(t, s, game, purseAID) || !reaches(t, s, wallet, purseAID) {
		t.Fatal("the rule added does not hold")
	}
	reads(2)

	im := s.Image()
	im.Applets[0].State = json.RawMessage(`{"balance":400}`)
	if err := s.Refresh(im, kinds); err != nil {
		t.Fatal(err)
	}
	if !reaches(t, s, game, purseAID) {
		t.Fatal("the game after a refresh of a balance")
	}
	reads(2)
	im.ARAM.Rules = []string{key(encodeRule(rule(purseAID, wallet, AccessAlways)))}
	if err := s.Refresh(im, kinds); err != nil {
		t.Fatal(err)
	}
	if reaches(t, s, game, purseAID) || !reaches(t, s, wallet, purseAID) {
		t.Fatal("other rules under the same tag: the game still reaches the purse")
	}
	reads(3)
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
