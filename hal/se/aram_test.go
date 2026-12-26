package se

import (
	"bytes"
	"encoding/binary"
	"slices"
	"testing"

	"github.com/kario-os/kario/hal/nfc"
)

// EncodeRules is ParseRules' inverse: every shape of rule ParseRules
// gives (an applet or every applet, by an AID of 5 to 16 bytes; every
// app, a SHA-1 or a SHA-256; no APDU-AR-DO, never, always, one filter or
// several; no NFC-AR-DO, never, always) reads back as it was, in its
// order, and lays out again byte for byte, with one-, two- and
// three-byte lengths; what ParseRules combined or left out reads back
// combined, without what it left out.
func TestRulesRoundTrip(t *testing.T) {
	filters := func(n int) []Filter {
		var out []Filter
		for i := range n {
			out = append(out, Filter{Header: [4]byte{0x80, byte(0x50 + i), 0x00, 0x00}, Mask: [4]byte{0xFF, 0xFF, 0x00, 0x00}})
		}
		return out
	}
	apdus := []struct {
		a Access
		f []Filter
	}{{AccessNone, nil}, {AccessNever, nil}, {AccessAlways, nil}, {AccessFiltered, filters(1)}, {AccessFiltered, filters(3)}}
	var rules []SEACRule
	for _, h := range [][]byte{nil, bytes.Repeat([]byte{0x33}, 20), walletHash} {
		for i, ap := range apdus {
			for _, n := range []*bool{nil, &yes, &no} {
				aid := append([]byte{0xF0, byte(len(rules))}, bytes.Repeat([]byte{0xAA}, 3+len(rules)%12)...)
				if i == 0 && n == nil {
					aid = nil
				}
				rules = append(rules, SEACRule{AID: aid, Hash: h, APDU: ap.a, Filters: ap.f, NFC: n})
			}
		}
	}
	lengths := map[byte]bool{}
	for n := 1; n <= len(rules); n++ {
		all := EncodeRules(rules[:n])
		got, err := ParseRules(all)
		if err != nil || !slices.EqualFunc(got, rules[:n], ruleEqual) {
			t.Fatalf("%d rules read back as %+v, %v; want %+v", n, got, err, rules[:n])
		}
		if !bytes.Equal(EncodeRules(got), all) {
			t.Fatalf("%d rules laid out again otherwise", n)
		}
		form := all[2]
		if form < 0x80 {
			form = 0
		}
		lengths[form] = true
	}
	if !lengths[0] || !lengths[0x81] || !lengths[0x82] || len(lengths) != 3 {
		t.Fatalf("the lengths of the rules: %v, want one byte, 81 and 82", lengths)
	}
	if got, err := ParseRules(EncodeRules(nil)); err != nil || len(got) != 0 || !bytes.Equal(EncodeRules(nil), []byte{0xFF, 0x40, 0x00}) {
		t.Fatalf("no rules: %+v, %v", got, err)
	}

	f := filters(2)
	combined := allRules(
		refARDO(simPurseAID, walletHash, apduDO(append(f[0].Header[:], f[0].Mask[:]...)), nfcDO(always)),
		refARDO(simPurseAID, walletHash, apduDO(always), nfcDO(never)),
		refARDO(simPurseAID, walletHash, apduDO(append(f[1].Header[:], f[1].Mask[:]...))),
		refARDO(ARAM, nil, apduDO(always), apduDO(never)),
		der([]byte{0xE2}, der([]byte{0xE1}, der([]byte{0xC1}, walletHash)), der([]byte{0xE3}, der([]byte{0xDB}, make([]byte, 8)))),
		der([]byte{0xE2}, der([]byte{0xE1}, der([]byte{0xC0}), der([]byte{0xC1}, nil)), der([]byte{0xE3}, apduDO(always))),
	)
	want, err := ParseRules(combined)
	if err != nil || len(want) != 2 {
		t.Fatalf("the rules to combine: %+v, %v", want, err)
	}
	if got, err := ParseRules(EncodeRules(want)); err != nil || !slices.EqualFunc(got, want, ruleEqual) {
		t.Fatalf("combined rules read back as %+v, %v; want %+v", got, err, want)
	}
}

// getData is the ARA-M's answer to cmd on a channel of its own (Card).
func getData(t *testing.T, s *Sim, cmds ...[]byte) [][]byte {
	t.Helper()
	ch, _, err := s.OpenChannel(ARAM)
	if err != nil {
		t.Fatal(err)
	}
	defer s.CloseChannel(ch)
	var out [][]byte
	for _, c := range cmds {
		r, err := s.Transmit(ch, c)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func refreshTag(t *testing.T, s *Sim) uint64 {
	t.Helper()
	r := getData(t, s, GetDataRefresh)[0]
	if len(r) != 13 || r[0] != 0xDF || r[1] != 0x20 || r[2] != 8 || nfc.SW(r) != 0x9000 {
		t.Fatalf("GET DATA [Refresh]: % X", r)
	}
	return binary.BigEndian.Uint64(r[3:11])
}

// The element's ARA-M answers as SEAC v1.1 has it: GET DATA [All] the
// Response-ALL-AR-DO's first piece (256 bytes at most), [Next] each
// next, then 6A88; [Refresh] a tag that moves with each change of the
// rules, and only then. The enforcer reads every piece (UICC.Rules).
// A reader reaches nothing.
func TestARAMAnswers(t *testing.T) {
	s := NewSim("eSE1")
	if r := getData(t, s, GetDataAll)[0]; !bytes.Equal(r, []byte{0xFF, 0x40, 0x00, 0x90, 0x00}) {
		t.Fatalf("no rules: % X", r)
	}
	if refreshTag(t, s) != 0 {
		t.Fatal("a blank ARA-M's tag")
	}
	var rules []SEACRule
	for i := range 8 {
		r := SEACRule{AID: append([]byte{0xF0, byte(i)}, bytes.Repeat([]byte{0xAA}, 14)...), Hash: walletHash, APDU: AccessFiltered, NFC: &no}
		for j := range 6 {
			r.Filters = append(r.Filters, Filter{Header: [4]byte{0x80, byte(j)}, Mask: [4]byte{0xFF, 0xFF}})
		}
		rules = append(rules, r)
	}
	setRules(t, s, rules...)
	all := EncodeRules(rules)
	if len(all) <= 3*aramChunk || len(all) > 4*aramChunk {
		t.Fatalf("%d bytes of rules, not four pieces", len(all))
	}
	r := getData(t, s, GetDataAll, GetDataNext, GetDataNext, GetDataNext, GetDataNext)
	var got []byte
	for i, piece := range r[:4] {
		if nfc.SW(piece) != 0x9000 || i < 3 && len(piece) != aramChunk+2 {
			t.Fatalf("piece %d: %d bytes, % X", i, len(piece), piece[len(piece)-2:])
		}
		got = append(got, piece[:len(piece)-2]...)
	}
	if !bytes.Equal(got, all) || nfc.SW(r[4]) != 0x6A88 {
		t.Fatalf("the pieces make %d bytes of %d; after the last % X", len(got), len(all), r[4])
	}
	if read, err := s.Rules(); err != nil || !slices.EqualFunc(read, rules, ruleEqual) {
		t.Fatalf("the enforcer read %+v, %v", read, err)
	}
	if r := getData(t, s, GetDataNext)[0]; nfc.SW(r) != 0x6A88 {
		t.Fatalf("GET DATA [Next] on a channel just opened: % X", r)
	}

	tag := refreshTag(t, s)
	if tag == 0 {
		t.Fatal("the tag did not move when rules came")
	}
	if err := IssueRules(s, TestISDKeys, StoreRule(rules[0]), DeleteRules([]byte{0xF0, 0x01, 0x02, 0x03, 0x04})); err != nil {
		t.Fatal(err)
	}
	if refreshTag(t, s) != tag {
		t.Fatal("the tag moved with the rules as they were")
	}
	if err := IssueRules(s, TestISDKeys, DeleteRules(rules[0].AID)); err != nil {
		t.Fatal(err)
	}
	if refreshTag(t, s) != tag+1 {
		t.Fatal("the tag did not move when a rule went")
	}

	for _, c := range [][]byte{GetDataAll, nfc.Select(ARAM)} {
		if r := s.Contactless(c); !bytes.Equal(r, nfc.SWConditions) && !bytes.Equal(r, nfc.SWNotFound) {
			t.Fatalf("a reader's % X: % X", c, r)
		}
	}
	for _, c := range []struct {
		cmd  []byte
		want uint16
	}{
		{[]byte{0x00, 0xCA, 0xFF, 0x40, 0x00}, 0x6E00},
		{[]byte{0x80, 0xCB, 0xFF, 0x40, 0x00}, 0x6D00},
		{[]byte{0x80, 0xCA, 0xFF, 0x41, 0x00}, 0x6A86},
	} {
		if r := getData(t, s, c.cmd)[0]; nfc.SW(r) != c.want || len(r) != 2 {
			t.Errorf("% X: % X, want %04X", c.cmd, r, c.want)
		}
	}
}

// Only the issuer changes the rules: an app's STORE DATA on a channel to
// the ARA-M, which its rules let it open, is refused, and so is one sent
// on a channel the system opened; a supplementary security domain may
// not personalize the ARA-M, a session under other keys does not open;
// the rules stay as they were. Through the issuer security domain:
// a rule for the same applet and app with another AR-DO is a conflict
// (6A89) and stores nothing, the same one again changes nothing; a rule
// that names no applet (the one selected by default, or none) is refused;
// Command-Delete takes every rule, an applet's, one by its REF-DO, or
// one by its REF-AR-DO, only with that AR-DO.
func TestARAMOnlyThroughTheIssuer(t *testing.T) {
	s := gpElement(t)
	setRules(t, s, rule(nil, wallet, AccessAlways))
	before := s.Image().ARAM
	store := cmd(0xE2, 0x90, 0x00, StoreRule(rule(nil, game, AccessAlways)))
	c, _, err := s.OpenSession(wallet).OpenLogicalChannel(ARAM)
	if err != nil {
		t.Fatalf("the app's channel to the ARA-M: %v", err)
	}
	if r, err := c.Transmit(store); err != nil || !bytes.Equal(r, SWSecurity) {
		t.Fatalf("the app's STORE DATA: % X, %v", r, err)
	}
	if r := getData(t, s, store, cmd(0xE2, 0x90, 0x00, []byte{0xF1, 0x00}))[0]; !bytes.Equal(r, SWSecurity) {
		t.Fatalf("a STORE DATA on a channel of the system's own: % X", r)
	}
	installSSD(t, s, PrivAuthorizedManage)
	sd := openSCP(t, s, ssdAID, ssdKeys, LevelCMAC|LevelCDEC|LevelRMAC)
	if sw := sd.send(cmd(0xE6, 0x20, 0x00, lvTest(nil, nil, ARAM, nil, nil, nil))); sw != 0x6A88 {
		t.Fatalf("a supplementary domain personalizing the ARA-M: %04X", sw)
	}
	if sw := sd.send(store); sw != 0x6985 {
		t.Fatalf("its STORE DATA: %04X", sw)
	}
	if err := IssueRules(s, ssdKeys, StoreRule(rule(nil, game, AccessAlways))); err == nil {
		t.Fatal("rules written under other keys than the issuer's")
	}
	if after := s.Image().ARAM; !slices.Equal(after.Rules, before.Rules) || after.Refresh != before.Refresh || reaches(t, s, game, ssdAID) {
		t.Fatalf("the rules after the refusals: %+v, want %+v", after, before)
	}

	purse, other := rule(ssdAID, wallet, AccessAlways), rule(ssdAID, wallet, AccessNever)
	if err := IssueRules(s, TestISDKeys, StoreRule(purse), StoreRule(purse)); err != nil {
		t.Fatalf("a rule and the same again: %v", err)
	}
	if err := IssueRules(s, TestISDKeys, StoreRule(other)); err == nil {
		t.Fatal("a rule for the same applet and app with another AR-DO stored")
	}
	if rules, _ := s.Rules(); len(rules) != 2 || !ruleEqual(rules[1], purse) {
		t.Fatalf("the rules after a conflict: %+v", rules)
	}
	byDefault := berTLV(0xF0, der([]byte{0xE2}, der([]byte{0xE1}, der([]byte{0xC0}), der([]byte{0xC1}, walletHash)), der([]byte{0xE3}, apduDO(always))))
	carrier := berTLV(0xF0, der([]byte{0xE2}, der([]byte{0xE1}, der([]byte{0xC1}, walletHash)), der([]byte{0xE3}, apduDO(always))))
	for name, bad := range map[string][]byte{"the default applet's": byDefault, "a carrier's": carrier, "not a store": {0xF2, 0x00}, "cut": StoreRule(purse)[:9]} {
		if err := IssueRules(s, TestISDKeys, bad); err == nil {
			t.Errorf("%s rule stored", name)
		}
	}

	setRules(t, s, rule(nil, wallet, AccessAlways), rule(nil, game, AccessAlways), purse, rule(ssdAID, game, AccessAlways), rule(ISDAID, "", AccessAlways))
	for _, c := range []struct {
		del  []byte
		left int
	}{
		{berTLV(0xF1, encodeRule(other)), 5},
		{berTLV(0xF1, encodeRule(purse)), 4},
		{DeleteRule(ssdAID, walletHash), 4},
		{DeleteRule(nil, walletHash), 3},
		{DeleteRules(ssdAID), 2},
		{DeleteRules(nil), 1},
		{[]byte{0xF1, 0x00}, 0},
	} {
		if err := IssueRules(s, TestISDKeys, c.del); err != nil {
			t.Fatalf("% X: %v", c.del, err)
		}
		if rules, _ := s.Rules(); len(rules) != c.left {
			t.Fatalf("after % X: %+v, want %d left", c.del, rules, c.left)
		}
	}
}
