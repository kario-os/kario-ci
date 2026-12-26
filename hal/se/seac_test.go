package se

import (
	"bytes"
	"encoding/hex"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/kario-os/kario/hal/nfc"
)

func der(tag []byte, value ...[]byte) []byte {
	v := bytes.Join(value, nil)
	out := append([]byte(nil), tag...)
	switch n := len(v); {
	case n < 0x80:
		out = append(out, byte(n))
	case n <= 0xFF:
		out = append(out, 0x81, byte(n))
	default:
		out = append(out, 0x82, byte(n>>8), byte(n))
	}
	return append(out, v...)
}

// refAR is a REF-AR-DO for the applet aid and the app hash (nil: every
// one) with the APDU-AR-DO apdu.
func refAR(aid, hash, apdu []byte) []byte {
	return der([]byte{0xE2}, der([]byte{0xE1}, der([]byte{0x4F}, aid), der([]byte{0xC1}, hash)), der([]byte{0xE3}, der([]byte{0xD0}, apdu)))
}

func allRules(rs ...[]byte) []byte { return der([]byte{0xFF, 0x40}, rs...) }

var (
	walletHash  = bytes.Repeat([]byte{0x11}, 32)
	otherHash   = bytes.Repeat([]byte{0x22}, 32)
	simPurseAID = []byte("\xF0KARIOPURSE")
	always      = []byte{0x01}
	never       = []byte{0x00}
)

// The layout telephonyd's simulated card answers (its test_uicc has the
// same bytes), SEAC v1.1 Annex D's: FF40 { E2 { E1 { 4F aid, C1 hash },
// E3 { D0 access } } }.
func TestParseRules(t *testing.T) {
	raw, _ := hex.DecodeString("ff4045" + "e236" + "e12f" + "4f0b" + hex.EncodeToString(simPurseAID) + "c120" + hex.EncodeToString(walletHash) +
		"e303d00101" + "e20b" + "e104" + "4f00c100" + "e303d00100")
	rules, err := ParseRules(raw)
	want := []SEACRule{{AID: simPurseAID, Hash: walletHash, APDU: AccessAlways}, {APDU: AccessNever}}
	if err != nil || !slices.EqualFunc(rules, want, ruleEqual) {
		t.Fatalf("rules %+v, %v; want %+v", rules, err, want)
	}
	if !bytes.Equal(allRules(refAR(simPurseAID, walletHash, always), refAR(nil, nil, never)), raw) {
		t.Fatal("the test's encoder lays the rules out otherwise")
	}

	filter := []byte{0x80, 0x5C, 0x00, 0x00, 0xFF, 0xFF, 0x00, 0x00, 0x80, 0x52, 0x00, 0x00, 0xFF, 0xFF, 0x00, 0x00}
	many := [][]byte{refAR(simPurseAID, otherHash, filter[:8]), refAR(simPurseAID, otherHash, filter[8:]), refAR(simPurseAID, walletHash, always),
		refAR(simPurseAID, walletHash, never)}
	for range 6 {
		many = append(many, refAR(ARAM, nil, always))
	}
	carrier := der([]byte{0xE2}, der([]byte{0xE1}, der([]byte{0xC1}, walletHash)), der([]byte{0xE3}, der([]byte{0xDB}, make([]byte, 8))))
	byDefault := der([]byte{0xE2}, der([]byte{0xE1}, der([]byte{0xC0}), der([]byte{0xC1}, nil)), der([]byte{0xE3}, der([]byte{0xD0}, always)))
	nfcOnly := der([]byte{0xE2}, der([]byte{0xE1}, der([]byte{0x4F}, ARAM), der([]byte{0xC1}, walletHash)), der([]byte{0xE3}, der([]byte{0xD1}, always)))
	long := allRules(append(many, carrier, byDefault, nfcOnly)...)
	if long[2] != 0x82 {
		t.Fatalf("the rules take %d bytes, not enough for a two-byte length", len(long))
	}
	if n, ok := AllRulesLength(long[:7]); !ok || n != len(long) {
		t.Fatalf("AllRulesLength %d %v of %d", n, ok, len(long))
	}
	rules, err = ParseRules(long)
	want = []SEACRule{
		{AID: simPurseAID, Hash: otherHash, APDU: AccessFiltered, Filters: []Filter{{[4]byte{0x80, 0x5C}, [4]byte{0xFF, 0xFF}}, {[4]byte{0x80, 0x52}, [4]byte{0xFF, 0xFF}}}},
		{AID: simPurseAID, Hash: walletHash, APDU: AccessNever},
		{AID: ARAM, APDU: AccessAlways},
		{AID: ARAM, Hash: walletHash, APDU: AccessNone, NFC: &yes},
	}
	if err != nil || !slices.EqualFunc(rules, want, ruleEqual) {
		t.Fatalf("rules %+v, %v; want %+v (combined: filters joined, never first; carrier's and the default applet's left out)", rules, err, want)
	}

	for name, bad := range map[string][]byte{
		"not FF40":        der([]byte{0xFF, 0x41}),
		"cut":             raw[:len(raw)-1],
		"trailing":        append(append([]byte(nil), raw...), 0x00),
		"short AID":       allRules(refAR([]byte{1, 2, 3}, nil, always)),
		"odd hash":        allRules(refAR(simPurseAID, []byte{1, 2, 3}, always)),
		"odd filter":      allRules(refAR(simPurseAID, nil, []byte{1, 2, 3})),
		"no hash":         allRules(der([]byte{0xE2}, der([]byte{0xE1}, der([]byte{0x4F}, simPurseAID)), der([]byte{0xE3}, der([]byte{0xD0}, always)))),
		"not a REF-AR-DO": allRules(der([]byte{0xE3})),
	} {
		if _, err := ParseRules(bad); err == nil {
			t.Errorf("%s: read", name)
		}
	}
}

func ruleEqual(a, b SEACRule) bool {
	return bytes.Equal(a.AID, b.AID) && bytes.Equal(a.Hash, b.Hash) && a.APDU == b.APDU && slices.Equal(a.Filters, b.Filters) &&
		(a.NFC == nil) == (b.NFC == nil) && (a.NFC == nil || *a.NFC == *b.NFC)
}

var yes, no = true, false

// refARDO is a REF-AR-DO for the applet aid and the app hash (nil: every
// one) whose AR-DO holds ar, each a data object.
func refARDO(aid, hash []byte, ar ...[]byte) []byte {
	return der([]byte{0xE2}, der([]byte{0xE1}, der([]byte{0x4F}, aid), der([]byte{0xC1}, hash)), der([]byte{0xE3}, ar...))
}

func apduDO(v []byte) []byte { return der([]byte{0xD0}, v) }
func nfcDO(v []byte) []byte  { return der([]byte{0xD1}, v) }

// An NFC-AR-DO ('D1', one byte: 00 never, 01 always) is read alone in an
// AR-DO or beside an APDU-AR-DO, in either order; of the rules for one
// applet and app, a never wins and one without leaves the other's; one of
// another length or value, or whose length runs past its AR-DO, refuses
// the rules.
func TestParseNFCRules(t *testing.T) {
	raw, _ := hex.DecodeString("ff403b" + "e239" + "e12f" + "4f0b" + hex.EncodeToString(simPurseAID) + "c120" + hex.EncodeToString(walletHash) +
		"e306d00101d10100")
	rules, err := ParseRules(raw)
	want := []SEACRule{{AID: simPurseAID, Hash: walletHash, APDU: AccessAlways, NFC: &no}}
	if err != nil || !slices.EqualFunc(rules, want, ruleEqual) {
		t.Fatalf("D0 and D1, as telephonyd's simulated card lays them out: %+v, %v; want %+v", rules, err, want)
	}
	if !bytes.Equal(allRules(refARDO(simPurseAID, walletHash, apduDO(always), nfcDO(never))), raw) {
		t.Fatal("the test's encoder lays the rules out otherwise")
	}

	rules, err = ParseRules(allRules(
		refARDO(simPurseAID, walletHash, nfcDO(always)),
		refARDO(simPurseAID, otherHash, nfcDO(never), apduDO(always)),
		refARDO(ARAM, nil, nfcDO(always)), refARDO(ARAM, nil, nfcDO(never)),
		refARDO(nil, walletHash, apduDO(never)), refARDO(nil, walletHash, nfcDO(always)),
		refARDO(nil, nil, apduDO(always)), refARDO(nil, nil, nfcDO(always)), refARDO(nil, nil, apduDO(never)),
	))
	want = []SEACRule{
		{AID: simPurseAID, Hash: walletHash, APDU: AccessNone, NFC: &yes},
		{AID: simPurseAID, Hash: otherHash, APDU: AccessAlways, NFC: &no},
		{AID: ARAM, APDU: AccessNone, NFC: &no},
		{Hash: walletHash, APDU: AccessNever, NFC: &yes},
		{APDU: AccessNever, NFC: &yes},
	}
	if err != nil || !slices.EqualFunc(rules, want, ruleEqual) {
		t.Fatalf("rules %+v, %v; want %+v", rules, err, want)
	}

	for name, bad := range map[string][]byte{
		"empty D1":           allRules(refARDO(simPurseAID, walletHash, nfcDO(nil))),
		"two bytes":          allRules(refARDO(simPurseAID, walletHash, nfcDO([]byte{0x01, 0x00}))),
		"02":                 allRules(refARDO(simPurseAID, walletHash, nfcDO([]byte{0x02}))),
		"past the AR-DO":     allRules(der([]byte{0xE2}, der([]byte{0xE1}, der([]byte{0x4F}, simPurseAID), der([]byte{0xC1})), []byte{0xE3, 0x03, 0xD1, 0x02, 0x01})),
		"a bad one after D0": allRules(refARDO(simPurseAID, walletHash, apduDO(always), nfcDO([]byte{0xFF}))),
	} {
		if _, err := ParseRules(bad); err == nil {
			t.Errorf("%s: read", name)
		}
	}
}

// Events goes by the rule Decide goes by: its NFC-AR-DO, else its APDU
// access (filters allowing).
func TestEvents(t *testing.T) {
	rule := func(aid, hash []byte, a Access, nfc *bool) SEACRule {
		return SEACRule{AID: aid, Hash: hash, APDU: a, NFC: nfc}
	}
	for _, c := range []struct {
		name  string
		rules []SEACRule
		hash  []byte
		aid   []byte
		want  bool
	}{
		{"no rule", nil, walletHash, simPurseAID, false},
		{"always where no channel", []SEACRule{rule(simPurseAID, walletHash, AccessNever, &yes)}, walletHash, simPurseAID, true},
		{"NFC only", []SEACRule{rule(simPurseAID, walletHash, AccessNone, &yes)}, walletHash, simPurseAID, true},
		{"never where a channel", []SEACRule{rule(simPurseAID, walletHash, AccessAlways, &no)}, walletHash, simPurseAID, false},
		{"none, the channel always", []SEACRule{rule(simPurseAID, walletHash, AccessAlways, nil)}, walletHash, simPurseAID, true},
		{"none, filters", []SEACRule{rule(simPurseAID, walletHash, AccessFiltered, nil)}, walletHash, simPurseAID, true},
		{"none, the channel never", []SEACRule{rule(simPurseAID, walletHash, AccessNever, nil)}, walletHash, simPurseAID, false},
		{"neither", []SEACRule{rule(simPurseAID, walletHash, AccessNone, nil)}, walletHash, simPurseAID, false},
		{"refused by the applet's rule for every app", []SEACRule{rule(simPurseAID, nil, AccessAlways, &no), rule(nil, nil, AccessAlways, &yes)}, walletHash, simPurseAID, false},
		{"every app's rule for another applet", []SEACRule{rule(simPurseAID, nil, AccessAlways, &no), rule(nil, nil, AccessAlways, &yes)}, walletHash, ARAM, true},
		{"the app's rule over the applet's for every app", []SEACRule{rule(simPurseAID, walletHash, AccessNever, &yes), rule(simPurseAID, nil, AccessAlways, &no)}, walletHash, simPurseAID, true},
		{"refused by the app's rule over every applet's", []SEACRule{rule(simPurseAID, walletHash, AccessAlways, &no), rule(nil, nil, AccessAlways, &yes)}, walletHash, simPurseAID, false},
		{"the applet for another app", []SEACRule{rule(simPurseAID, otherHash, AccessAlways, &yes), rule(nil, nil, AccessAlways, &yes)}, walletHash, simPurseAID, false},
		{"every applet for another app", []SEACRule{rule(nil, otherHash, AccessAlways, &yes), rule(nil, nil, AccessAlways, &yes)}, walletHash, simPurseAID, false},
		{"an image app, every app's", []SEACRule{rule(simPurseAID, nil, AccessNever, &yes)}, nil, simPurseAID, true},
		{"an image app, an app named", []SEACRule{rule(simPurseAID, walletHash, AccessAlways, &yes), rule(simPurseAID, nil, AccessAlways, &yes)}, nil, simPurseAID, false},
	} {
		if got := Events(c.rules, c.hash, c.aid); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}

	rules, err := ParseRules(allRules(refARDO(simPurseAID, walletHash, apduDO(always), nfcDO(always)), refARDO(simPurseAID, walletHash, nfcDO(never)),
		refARDO(simPurseAID, otherHash, apduDO(never)), refARDO(simPurseAID, otherHash, nfcDO(always))))
	if err != nil {
		t.Fatal(err)
	}
	if Events(rules, walletHash, simPurseAID) || !Events(rules, otherHash, simPurseAID) {
		t.Fatal("combined: the never of two NFC-AR-DOs, and one NFC-AR-DO over a rule without")
	}
	if a, _ := Decide(rules, walletHash, simPurseAID); a != AccessAlways {
		t.Fatalf("the channel beside the events refused: %v", a)
	}
}

// SEAC v1.1 §3.2.1's precedence, case by case.
func TestDecide(t *testing.T) {
	rule := func(aid, hash []byte, a Access) SEACRule { return SEACRule{AID: aid, Hash: hash, APDU: a} }
	for _, c := range []struct {
		name  string
		rules []SEACRule
		hash  []byte
		want  Access
	}{
		{"no rule", nil, walletHash, AccessNever},
		{"applet and app", []SEACRule{rule(simPurseAID, walletHash, AccessAlways), rule(nil, nil, AccessNever)}, walletHash, AccessAlways},
		{"applet and app, never", []SEACRule{rule(simPurseAID, walletHash, AccessNever), rule(simPurseAID, nil, AccessAlways)}, walletHash, AccessNever},
		{"applet for another app", []SEACRule{rule(simPurseAID, otherHash, AccessAlways), rule(simPurseAID, nil, AccessAlways), rule(nil, nil, AccessAlways)}, walletHash, AccessNever},
		{"applet for every app", []SEACRule{rule(simPurseAID, nil, AccessAlways), rule(nil, walletHash, AccessNever)}, walletHash, AccessAlways},
		{"every applet for the app", []SEACRule{rule(ARAM, otherHash, AccessAlways), rule(nil, walletHash, AccessAlways), rule(nil, nil, AccessNever)}, walletHash, AccessAlways},
		{"every applet for another app", []SEACRule{rule(nil, otherHash, AccessAlways), rule(nil, nil, AccessAlways)}, walletHash, AccessNever},
		{"every applet for every app", []SEACRule{rule(ARAM, otherHash, AccessNever), rule(nil, nil, AccessAlways)}, walletHash, AccessAlways},
		{"NFC only", []SEACRule{rule(simPurseAID, walletHash, AccessNone), rule(nil, nil, AccessAlways)}, walletHash, AccessNever},
		{"an image app, every app's", []SEACRule{rule(simPurseAID, nil, AccessAlways)}, nil, AccessAlways},
		{"an image app, an app named", []SEACRule{rule(simPurseAID, walletHash, AccessAlways), rule(simPurseAID, nil, AccessAlways)}, nil, AccessNever},
	} {
		if got, _ := Decide(c.rules, c.hash, simPurseAID); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	f := []Filter{{[4]byte{0x80, 0x5C, 0x00, 0x02}, [4]byte{0xFC, 0xFF, 0xFF, 0xFF}}}
	if !Passes(AccessFiltered, f, nfc.GetBalance) || !Passes(AccessFiltered, f, []byte{0x83, 0x5C, 0x00, 0x02, 0x04}) ||
		Passes(AccessFiltered, f, Credit(1)) || Passes(AccessNever, nil, nfc.GetBalance) || !Passes(AccessAlways, nil, Credit(1)) {
		t.Fatal("filters")
	}
}

// fakeCard is a SIM as telephonyd's simulated card is: channels by
// handles never given twice, three of them, an ARA-M answering in pieces
// of 256 bytes, applets as Applets. t0 makes the ARA-M a T=0 card's
// behind a modem that leaves procedure bytes to the phone: 0x61 keeps
// each piece back for GET RESPONSE, which hands out 128 bytes at a time
// ('61xx' while more is left); 0x6C answers '6Cxx' to a GET DATA whose
// Le is not the piece's length. tag is the ARA-M's refresh tag, nil for
// none (GET DATA [Refresh] answers '6A88').
type fakeCard struct {
	mu      sync.Mutex
	rules   []byte
	tag     []byte
	aram    bool
	t0      byte
	applets map[string]Applet
	open    map[string]Applet
	rest    map[string][]byte
	held    map[string][]byte
	seq     int
	gone    bool
	sent    [][]byte
}

func newFakeCard(rules []byte) *fakeCard {
	return &fakeCard{rules: rules, aram: true, applets: map[string]Applet{key(simPurseAID): NewPurse(500)}, open: map[string]Applet{}, rest: map[string][]byte{},
		held: map[string][]byte{}}
}

type aramApplet struct{}

func (aramApplet) Process([]byte, bool) []byte { return nil }

func (c *fakeCard) OpenChannel(aid []byte) (string, []byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gone {
		return "", nil, ErrAbsent
	}
	a := c.applets[key(aid)]
	if bytes.Equal(aid, ARAM) && c.aram {
		a = aramApplet{}
	}
	if a == nil {
		return "", nil, ErrNoApplet
	}
	if len(c.open) == 3 {
		return "", nil, ErrNoChannel
	}
	c.seq++
	ch := "u" + string(rune('0'+c.seq))
	c.open[ch] = a
	return ch, []byte{0x90, 0x00}, nil
}

func (c *fakeCard) Transmit(ch string, cmd []byte) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.open[ch]
	if a == nil {
		return nil, ErrClosed
	}
	c.sent = append(c.sent, cmd)
	if _, ok := a.(aramApplet); !ok {
		return a.Process(cmd, false), nil
	}
	held, wasHeld := c.held[ch]
	delete(c.held, ch)
	if wasHeld && len(cmd) == 5 && bytes.Equal(cmd[:4], []byte{0x00, 0xC0, 0x00, 0x00}) {
		n := min(128, len(held))
		if cmd[4] != byte(n) {
			return []byte{0x67, 0x00}, nil
		}
		r := append(bytes.Clone(held[:n]), 0x90, 0x00)
		if left := held[n:]; len(left) > 0 {
			c.held[ch] = left
			r[n], r[n+1] = 0x61, byte(min(128, len(left)))
		}
		return r, nil
	}
	if len(cmd) != 5 {
		return []byte{0x6A, 0x88}, nil
	}
	if c.tag != nil && bytes.Equal(cmd[:4], GetDataRefresh[:4]) {
		do := berTLV(0xDF20, c.tag)
		switch {
		case c.t0 == 0x6C && cmd[4] != byte(len(do)):
			return []byte{0x6C, byte(len(do))}, nil
		case c.t0 == 0x61:
			c.held[ch] = do
			return []byte{0x61, byte(len(do))}, nil
		}
		return append(do, 0x90, 0x00), nil
	}
	rest := c.rest[ch]
	switch {
	case bytes.Equal(cmd[:4], GetDataAll[:4]):
		rest = c.rules
	case !bytes.Equal(cmd[:4], GetDataNext[:4]) || len(rest) == 0:
		return []byte{0x6A, 0x88}, nil
	}
	n := min(256, len(rest))
	if c.t0 == 0x6C && cmd[4] != byte(n) {
		return []byte{0x6C, byte(n)}, nil
	}
	c.rest[ch] = rest[n:]
	if c.t0 == 0x61 && n > 0 {
		c.held[ch] = rest[:n]
		return []byte{0x61, byte(min(128, n))}, nil
	}
	return append(bytes.Clone(rest[:n]), 0x90, 0x00), nil
}

func (c *fakeCard) CloseChannel(ch string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.open, ch)
}

func (c *fakeCard) out() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gone = true
	clear(c.open)
}

func (c *fakeCard) channels() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.open)
}

func TestUICC(t *testing.T) {
	var rules [][]byte
	for range 8 {
		rules = append(rules, refAR(ARAM, otherHash, always))
	}
	card := newFakeCard(allRules(append(rules, refAR(simPurseAID, walletHash, always))...))
	u := NewUICC("SIM1", card)
	wallet := u.OpenSession(hex.EncodeToString(walletHash))
	c, sel, err := wallet.OpenLogicalChannel(simPurseAID)
	if err != nil || !bytes.Equal(sel, nfc.SWOK) {
		t.Fatalf("the wallet's channel: %v %X (the rules take more than one answer: %d bytes)", err, sel, len(card.rules))
	}
	if card.channels() != 1 {
		t.Fatalf("%d channels on the card: the ARA-M's is closed after reading", card.channels())
	}
	if r, err := c.Transmit(nfc.GetBalance); err != nil || !bytes.Equal(r, []byte{0, 0, 1, 0xF4, 0x90, 0x00}) {
		t.Fatalf("balance %X %v", r, err)
	}
	for _, cmd := range [][]byte{{0x00, 0x70, 0x00, 0x00, 0x01}, nfc.Select(ARAM)} {
		if _, err := c.Transmit(cmd); !errors.Is(err, ErrForbidden) {
			t.Fatalf("% X on a channel: %v", cmd, err)
		}
	}

	other := u.OpenSession(hex.EncodeToString(otherHash))
	if _, _, err := other.OpenLogicalChannel(simPurseAID); !errors.Is(err, ErrDenied) {
		t.Fatalf("another app's channel to the purse: %v", err)
	}
	image := u.OpenSession("image:com.example.wallet")
	if _, _, err := image.OpenLogicalChannel(simPurseAID); !errors.Is(err, ErrDenied) {
		t.Fatalf("an image app's channel to the purse: %v", err)
	}

	card.mu.Lock()
	card.rules = allRules(refAR(simPurseAID, otherHash, []byte{0x80, 0x5C, 0x00, 0x02, 0xFF, 0xFF, 0xFF, 0xFF}), refAR(simPurseAID, walletHash, always),
		refAR(simPurseAID, nil, always))
	card.mu.Unlock()
	oc, _, err := other.OpenLogicalChannel(simPurseAID)
	if err != nil {
		t.Fatalf("the rules the card has now: %v", err)
	}
	if _, err := oc.Transmit(nfc.GetBalance); err != nil {
		t.Fatalf("a command through the filter: %v", err)
	}
	if _, err := oc.Transmit(Credit(100)); !errors.Is(err, ErrDenied) {
		t.Fatalf("a command outside the filter: %v", err)
	}
	if _, _, err := image.OpenLogicalChannel(simPurseAID); !errors.Is(err, ErrDenied) {
		t.Fatalf("an image app where a rule names other apps for the applet: %v", err)
	}
	c2, _, err := wallet.OpenLogicalChannel(simPurseAID)
	if err != nil {
		t.Fatalf("the wallet's second channel: %v", err)
	}
	if _, _, err := wallet.OpenLogicalChannel(simPurseAID); !errors.Is(err, ErrNoChannel) {
		t.Fatalf("a fourth channel: %v", err)
	}
	c2.Close()
	if card.channels() != 2 {
		t.Fatalf("%d channels after one closed", card.channels())
	}
	if _, err := c2.Transmit(nfc.GetBalance); !errors.Is(err, ErrClosed) {
		t.Fatalf("a closed channel: %v", err)
	}
	other.Close()
	if _, err := oc.Transmit(nfc.GetBalance); !errors.Is(err, ErrClosed) || card.channels() != 1 {
		t.Fatalf("a channel of a closed session: %v, %d on the card", err, card.channels())
	}

	card.out()
	u.Gone()
	if _, err := c.Transmit(nfc.GetBalance); !errors.Is(err, ErrClosed) {
		t.Fatalf("a channel after the card left: %v", err)
	}
	if _, _, err := wallet.OpenLogicalChannel(simPurseAID); !errors.Is(err, ErrClosed) || u.Sessions() != 0 {
		t.Fatalf("a session after the card left: %v, %d open", err, u.Sessions())
	}

	bare := newFakeCard(allRules())
	bare.aram = false
	if _, _, err := NewUICC("SIM1", bare).OpenSession(hex.EncodeToString(walletHash)).OpenLogicalChannel(simPurseAID); !errors.Is(err, ErrDenied) {
		t.Fatalf("a card without an ARA-M: %v", err)
	}
	empty := newFakeCard(allRules())
	if _, _, err := NewUICC("SIM1", empty).OpenSession(hex.EncodeToString(walletHash)).OpenLogicalChannel(simPurseAID); !errors.Is(err, ErrDenied) || empty.channels() != 0 {
		t.Fatalf("an ARA-M with no rule: %v, %d channels left", err, empty.channels())
	}
}

// A T=0 card behind a modem that passes its procedure bytes on answers
// the ARA-M's GET DATA with '61xx' (GET RESPONSE fetches the piece, here
// in two) or '6Cxx' (the Le it wants): the rules read are the T=1
// card's, in one answer and across GET DATA [Next], and decide alike.
func TestUICCOverT0(t *testing.T) {
	var many [][]byte
	for range 8 {
		many = append(many, refAR(ARAM, otherHash, always))
	}
	long := allRules(append(many, refAR(simPurseAID, walletHash, always))...)
	short := allRules(refAR(simPurseAID, walletHash, always))
	getResponse := func(le int) []byte { return []byte{0x00, 0xC0, 0x00, 0x00, byte(le)} }
	withLe := func(cmd []byte, le int) []byte { return append(bytes.Clone(cmd[:4]), byte(le)) }
	wallet, other := hex.EncodeToString(walletHash), hex.EncodeToString(otherHash)
	for _, tc := range []struct {
		name  string
		rules []byte
		t0    byte
		sent  [][]byte
	}{
		{"61xx", short, 0x61, [][]byte{GetDataAll, getResponse(len(short))}},
		{"61xx across GET DATA [Next]", long, 0x61, [][]byte{GetDataAll, getResponse(128), getResponse(128), GetDataNext, getResponse(128), getResponse(len(long) - 256 - 128)}},
		{"6Cxx", short, 0x6C, [][]byte{GetDataAll, withLe(GetDataAll, len(short))}},
		{"6Cxx across GET DATA [Next]", long, 0x6C, [][]byte{GetDataAll, GetDataNext, withLe(GetDataNext, len(long)-256)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want, err := NewUICC("SIM1", newFakeCard(tc.rules)).Rules()
			if err != nil {
				t.Fatalf("the T=1 card's rules: %v", err)
			}
			card := newFakeCard(tc.rules)
			card.t0 = tc.t0
			u := NewUICC("SIM1", card)
			if rules, err := u.Rules(); err != nil || !slices.EqualFunc(rules, want, ruleEqual) {
				t.Fatalf("rules %+v, %v; want the T=1 card's %+v", rules, err, want)
			}
			if !slices.EqualFunc(card.sent, tc.sent, bytes.Equal) {
				t.Fatalf("sent % X; want % X", card.sent, tc.sent)
			}
			c, _, err := u.OpenSession(wallet).OpenLogicalChannel(simPurseAID)
			if err != nil {
				t.Fatalf("the wallet's channel to the purse: %v", err)
			}
			c.Close()
			if _, _, err := u.OpenSession(other).OpenLogicalChannel(simPurseAID); !errors.Is(err, ErrDenied) {
				t.Fatalf("another app's channel to the purse: %v", err)
			}
			if ok, err := u.EventsAllowed(wallet, simPurseAID); !ok || err != nil {
				t.Fatalf("the wallet hears of the purse's transactions: %v, %v", ok, err)
			}
			if card.channels() != 0 {
				t.Fatalf("%d channels left on the card", card.channels())
			}
		})
	}
}

// stuckCard's ARA-M gives every command the same answer.
type stuckCard struct {
	*fakeCard
	answer []byte
	sent   int
}

func (c *stuckCard) Transmit(string, []byte) ([]byte, error) {
	c.sent++
	return bytes.Clone(c.answer), nil
}

// The T=0 loops end: a card whose every GET RESPONSE leaves more to
// fetch, or that asks for another Le again, gives an error after a few
// commands, its rules' channel closed.
func TestT0Bounded(t *testing.T) {
	for _, tc := range []struct {
		answer []byte
		sent   int
	}{{[]byte{0x01, 0x61, 0x01}, 5}, {[]byte{0x6C, 0x10}, 2}} {
		card := &stuckCard{fakeCard: newFakeCard(nil), answer: tc.answer}
		if _, err := NewUICC("SIM1", card).Rules(); err == nil || card.sent != tc.sent || card.channels() != 0 {
			t.Errorf("answering % X: %v after %d commands (want %d), %d channels left", tc.answer, err, card.sent, tc.sent, card.channels())
		}
	}
}

// sentOf is how many commands with cmd's header the card had.
func (c *fakeCard) sentOf(cmd []byte) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, s := range c.sent {
		if len(s) >= 4 && bytes.Equal(s[:4], cmd[:4]) {
			n++
		}
	}
	return n
}

// While a session is open the ARA-M's rules are read once under its
// refresh tag: each channel and each question of events reads the tag
// alone (rules changed under the same tag are not seen), and the rules
// again once it moved (a rule added holds from the next channel). An
// ARA-M that gives no tag has them read each time; a reading with no
// session sends what it always sent, the tag not asked. The last
// session's close, the card's leaving (another card with the same tag)
// and a reading that fails forget them. Before, each channel read every
// rule.
func TestUICCRefreshTag(t *testing.T) {
	walletOnly := refAR(simPurseAID, walletHash, always)
	both := [][]byte{walletOnly, refAR(simPurseAID, otherHash, always)}
	card := newFakeCard(allRules(walletOnly))
	card.tag = []byte{0, 0, 0, 0, 0, 0, 0, 1}
	u := NewUICC("SIM1", card)
	wallet, other := hex.EncodeToString(walletHash), hex.EncodeToString(otherHash)
	set := func(tag byte, rules ...[]byte) {
		card.mu.Lock()
		defer card.mu.Unlock()
		card.rules, card.tag = allRules(rules...), nil
		if tag != 0 {
			card.tag = []byte{0, 0, 0, 0, 0, 0, 0, tag}
		}
	}
	reads := func(want int) {
		t.Helper()
		if n := card.sentOf(GetDataAll); n != want {
			t.Fatalf("the rules read %d times; want %d", n, want)
		}
	}
	reach := func(ss *UICCSession, want bool) {
		t.Helper()
		c, _, err := ss.OpenLogicalChannel(simPurseAID)
		if want && err != nil || !want && !errors.Is(err, ErrDenied) {
			t.Fatalf("%s's channel to the purse: %v; want it to open %v", ss.app, err, want)
		}
		if err == nil {
			c.Close()
		}
	}

	if ok, err := u.EventsAllowed(wallet, simPurseAID); !ok || err != nil || card.sentOf(GetDataRefresh) != 0 {
		t.Fatalf("events with no session: %v, %v; the tag asked %d times", ok, err, card.sentOf(GetDataRefresh))
	}
	reads(1)
	me, them := u.OpenSession(wallet), u.OpenSession(other)
	for range 3 {
		reach(me, true)
	}
	if ok, err := u.EventsAllowed(wallet, simPurseAID); !ok || err != nil {
		t.Fatalf("the wallet's events: %v, %v", ok, err)
	}
	reach(them, false)
	reads(2)
	if n := card.sentOf(GetDataRefresh); n != 5 {
		t.Fatalf("the tag asked %d times; want 5", n)
	}

	set(1, both...)
	reach(them, false)
	reads(2)
	set(2, both...)
	reach(them, true)
	reach(me, true)
	reads(3)

	set(0, both...)
	reach(them, true)
	reach(me, true)
	reads(5)
	set(3, walletOnly)
	reach(them, false)
	reach(me, true)
	reads(6)

	set(4, refARDO(simPurseAID, walletHash, nfcDO([]byte{0x02})))
	if _, _, err := me.OpenLogicalChannel(simPurseAID); err == nil || errors.Is(err, ErrDenied) {
		t.Fatalf("rules that do not read: %v", err)
	}
	set(3, both...)
	reach(them, true)
	reads(8)

	them.Close()
	me.Close()
	set(3, walletOnly)
	me, them = u.OpenSession(wallet), u.OpenSession(other)
	reach(them, false)
	reads(9)
	card.out()
	u.Gone()
	card.mu.Lock()
	card.gone = false
	card.mu.Unlock()
	set(3, both...)
	me, them = u.OpenSession(wallet), u.OpenSession(other)
	reach(them, true)
	reach(me, true)
	reads(10)
	if card.channels() != 0 {
		t.Fatalf("%d channels left on the card", card.channels())
	}
}

// A T=0 card's refresh tag comes as its rules do, through GET RESPONSE
// or with the Le it asks for, and keeps them as a T=1 card's does.
func TestRefreshTagOverT0(t *testing.T) {
	rules := allRules(refAR(simPurseAID, walletHash, always))
	tag := []byte{0, 0, 0, 0, 0, 0, 0x01, 0x07}
	n := len(berTLV(0xDF20, tag))
	getResponse := func(le int) []byte { return []byte{0x00, 0xC0, 0x00, 0x00, byte(le)} }
	withLe := func(cmd []byte, le int) []byte { return append(bytes.Clone(cmd[:4]), byte(le)) }
	want, err := NewUICC("SIM1", newFakeCard(rules)).Rules()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		t0          byte
		first, next [][]byte
	}{
		{"61xx", 0x61, [][]byte{GetDataRefresh, getResponse(n), GetDataAll, getResponse(len(rules))}, [][]byte{GetDataRefresh, getResponse(n)}},
		{"6Cxx", 0x6C, [][]byte{GetDataRefresh, withLe(GetDataRefresh, n), GetDataAll, withLe(GetDataAll, len(rules))}, [][]byte{GetDataRefresh, withLe(GetDataRefresh, n)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			card := newFakeCard(rules)
			card.t0, card.tag = tc.t0, tag
			u := NewUICC("SIM1", card)
			ss := u.OpenSession(hex.EncodeToString(walletHash))
			defer ss.Close()
			for _, sent := range [][][]byte{tc.first, tc.next} {
				card.mu.Lock()
				card.sent = nil
				card.mu.Unlock()
				if got, err := u.Rules(); err != nil || !slices.EqualFunc(got, want, ruleEqual) {
					t.Fatalf("rules %+v, %v; want %+v", got, err, want)
				}
				if !slices.EqualFunc(card.sent, sent, bytes.Equal) {
					t.Fatalf("sent % X; want % X", card.sent, sent)
				}
			}
		})
	}
}

// Whether an app hears of the card's applet's transactions is read from
// the ARA-M at each question, through a channel closed after: a rule the
// card's issuer changed holds from the next; a card without an ARA-M
// gives nobody them, rules that do not read are an error, and so is a
// card gone.
func TestUICCEvents(t *testing.T) {
	card := newFakeCard(allRules(refARDO(simPurseAID, walletHash, apduDO(never), nfcDO(always))))
	u := NewUICC("SIM1", card)
	wallet, other, image := hex.EncodeToString(walletHash), hex.EncodeToString(otherHash), "image:com.example.wallet"
	events := func(app string, want bool) {
		t.Helper()
		if got, err := u.EventsAllowed(app, simPurseAID); err != nil || got != want {
			t.Fatalf("%s: %v, %v; want %v", app, got, err, want)
		}
	}
	set := func(rules []byte, aram bool) {
		card.mu.Lock()
		card.rules, card.aram = rules, aram
		card.mu.Unlock()
	}
	events(wallet, true)
	events(other, false)
	events(image, false)
	if card.channels() != 0 {
		t.Fatalf("%d channels on the card after reading its rules", card.channels())
	}
	set(allRules(refARDO(simPurseAID, walletHash, apduDO(always), nfcDO(never)), refARDO(simPurseAID, nil, apduDO(always))), true)
	events(wallet, false)
	events(image, false)
	set(allRules(refARDO(simPurseAID, nil, apduDO(always))), true)
	events(wallet, true)
	events(image, true)
	set(allRules(refARDO(simPurseAID, nil, apduDO(always))), false)
	events(wallet, false)
	set(allRules(refARDO(simPurseAID, walletHash, nfcDO([]byte{0x02}))), true)
	if _, err := u.EventsAllowed(wallet, simPurseAID); err == nil {
		t.Fatal("rules that do not read gave an answer")
	}
	card.out()
	if _, err := u.EventsAllowed(wallet, simPurseAID); !errors.Is(err, ErrAbsent) {
		t.Fatalf("the card gone: %v", err)
	}
}
