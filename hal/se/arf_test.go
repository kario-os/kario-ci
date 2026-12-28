package se

import (
	"bytes"
	"slices"
	"testing"
)

func TestARFAIDs(t *testing.T) {
	if !bytes.Equal(PKCS15AID, pkcs15App) || !bytes.Equal(GPACARFAID, gpacApp) || !bytes.Equal(acMainOID, arfOID) {
		t.Fatal("the tests' AIDs or OID are not the package's")
	}
}

// Each file as SEAC v1.1 §7.1 lays it out: entries a file does not need
// (other ODF entries, other oidDOs, a subClassAttributes, fields after
// the main file's) let be, the padding gone.
func TestParseARFFiles(t *testing.T) {
	keys := der([]byte{0xA8}, arfPath("4401"))
	dodfs, err := parseODF(append(append(keys, der([]byte{0xA7}, arfPath("5207"))...), 0xFF, 0xFF))
	if err != nil || len(dodfs) != 1 || !bytes.Equal(dodfs[0], []byte{0x52, 0x07}) {
		t.Fatalf("ODF: %X, %v", dodfs, err)
	}

	rsa := der([]byte{0xA1}, der([]byte{0x30}), der([]byte{0x30}), der([]byte{0xA1}, der([]byte{0x30}, der([]byte{0x06}, []byte{0x2A, 0x86, 0x48, 0x86, 0xF7, 0x0D}), der([]byte{0x05}))))
	gp := der([]byte{0xA1}, der([]byte{0x30}), der([]byte{0x30}), der([]byte{0xA0}, der([]byte{0x30})),
		der([]byte{0xA1}, der([]byte{0x30}, der([]byte{0x06}, arfOID), arfPath("7F504200"))))
	opaque := der([]byte{0xA0}, der([]byte{0x30}))
	main, err := parseDODF(slices.Concat(opaque, rsa, gp, []byte{0xFF}))
	if err != nil || !bytes.Equal(main, []byte{0x7F, 0x50, 0x42, 0x00}) {
		t.Fatalf("DODF: %X, %v", main, err)
	}
	if main, err := parseDODF(rsa); err != nil || main != nil {
		t.Fatalf("a DODF without GlobalPlatform's main file: %X, %v", main, err)
	}

	tag, rules, err := parseACMain(der([]byte{0x30}, der([]byte{0x04}, []byte{1, 2, 3, 4, 5, 6, 7, 8}), arfPath("4300"), der([]byte{0x02}, []byte{0x01})))
	if err != nil || tag != [8]byte{1, 2, 3, 4, 5, 6, 7, 8} || !bytes.Equal(rules, []byte{0x43, 0x00}) {
		t.Fatalf("ACMain: %X %X, %v", tag, rules, err)
	}

	targets, err := parseACRules(slices.Concat(der([]byte{0x30}, der([]byte{0x81}), arfPath("4380")), acRule(simPurseAID, "4381"), acRule(nil, "4382"), []byte{0xFF}))
	want := []arfRule{{conditions: []byte{0x43, 0x80}, byDefault: true}, {aid: simPurseAID, conditions: []byte{0x43, 0x81}}, {conditions: []byte{0x43, 0x82}}}
	if err != nil || !slices.EqualFunc(targets, want, func(a, b arfRule) bool {
		return bytes.Equal(a.aid, b.aid) && bytes.Equal(a.conditions, b.conditions) && a.byDefault == b.byDefault
	}) {
		t.Fatalf("ACRules: %+v, %v", targets, err)
	}
}

// SEAC v1.1 Table 7-4, row by row, and what the system then decides of
// an applet's transactions (EVT_TRANSACTION): with no NFCAccessRule, as
// the APDUs go (always or filtered: heard), as Android's enforcer has it.
func TestParseACConditions(t *testing.T) {
	filter := der([]byte{0xA0}, der([]byte{0xA1}, der([]byte{0x04}, []byte{0x80, 0x5C, 0x00, 0x00, 0xFF, 0xFF, 0x00, 0x00})))
	balance := []Filter{{[4]byte{0x80, 0x5C, 0x00, 0x00}, [4]byte{0xFF, 0xFF, 0x00, 0x00}}}
	for _, tc := range []struct {
		name  string
		file  []byte
		want  SEACRule
		heard bool
	}{
		{"no AccessRules", acCond(walletHash), SEACRule{Hash: walletHash, APDU: AccessAlways}, true},
		{"empty AccessRules", acCond(walletHash, []byte{}), SEACRule{Hash: walletHash, APDU: AccessAlways}, true},
		{"APDUs never", acCond(walletHash, acAPDU(never)), SEACRule{Hash: walletHash, APDU: AccessNever}, false},
		{"APDUs always ('FF')", acCond(walletHash, acAPDU([]byte{0xFF})), SEACRule{Hash: walletHash, APDU: AccessAlways}, true},
		{"filters", acCond(walletHash, filter), SEACRule{Hash: walletHash, APDU: AccessFiltered, Filters: balance}, true},
		{"NFC only", acCond(walletHash, acNFC(always)), SEACRule{Hash: walletHash, APDU: AccessNone, NFC: &yes}, true},
		{"APDUs always, NFC never", acCond(walletHash, acNFC(never), acAPDU(always)), SEACRule{Hash: walletHash, APDU: AccessAlways, NFC: &no}, false},
		{"an empty hash", acCond([]byte{}, acAPDU(always)), SEACRule{APDU: AccessAlways}, true},
	} {
		tc.want.AID = simPurseAID
		rules, err := parseACConditions(append(tc.file, 0xFF, 0xFF), simPurseAID)
		if err != nil || !slices.EqualFunc(rules, []SEACRule{tc.want}, ruleEqual) {
			t.Fatalf("%s: %+v, %v; want %+v", tc.name, rules, err, tc.want)
		}
		if got := Events(rules, walletHash, simPurseAID); got != tc.heard {
			t.Fatalf("%s: the transactions heard %v", tc.name, got)
		}
	}
	every, err := parseACConditions(slices.Concat(acCond(nil), acCond(walletHash, acAPDU(never))), nil)
	if err != nil || !slices.EqualFunc(every, []SEACRule{{APDU: AccessAlways}, {Hash: walletHash, APDU: AccessNever}}, ruleEqual) {
		t.Fatalf("two conditions: %+v, %v", every, err)
	}
	for _, empty := range [][]byte{nil, {0xFF, 0xFF, 0xFF}} {
		rules, err := parseACConditions(empty, simPurseAID)
		if err != nil || !slices.EqualFunc(rules, []SEACRule{{AID: simPurseAID, APDU: AccessNever, NFC: &no}}, ruleEqual) {
			t.Fatalf("an empty file %X: %+v, %v", empty, rules, err)
		}
	}
}

// A file that does not read is refused, not read in part.
func TestParseARFRefuses(t *testing.T) {
	odf := func(b []byte) error { _, err := parseODF(b); return err }
	dodf := func(b []byte) error { _, err := parseDODF(b); return err }
	acMain := func(b []byte) error { _, _, err := parseACMain(b); return err }
	acRules := func(b []byte) error { _, err := parseACRules(b); return err }
	acConditions := func(b []byte) error { _, err := parseACConditions(b, nil); return err }
	gpDO := func(path []byte) []byte {
		return der([]byte{0xA1}, der([]byte{0x30}), der([]byte{0x30}), der([]byte{0xA1}, der([]byte{0x30}, der([]byte{0x06}, arfOID), path)))
	}
	for _, tc := range []struct {
		name  string
		parse func([]byte) error
		file  []byte
	}{
		{"ODF cut short", odf, der([]byte{0xA7}, arfPath("5207"))[:5]},
		{"ODF, data after the padding", odf, append(der([]byte{0xA7}, arfPath("5207")), 0xFF, 0xA7, 0x00)},
		{"ODF, a byte 80 after the padding", odf, append(der([]byte{0xA7}, arfPath("5207")), 0xFF, 0xFF, 0x80)},
		{"ODF, U+FFFD after the padding", odf, append(der([]byte{0xA7}, arfPath("5207")), 0xFF, 0xEF, 0xBF, 0xBD)},
		{"ODF, a path of 3 bytes", odf, der([]byte{0xA7}, der([]byte{0x30}, der([]byte{0x04}, []byte{0x52, 0x07, 0x00})))},
		{"ODF, a path with an index", odf, der([]byte{0xA7}, der([]byte{0x30}, der([]byte{0x04}, []byte{0x52, 0x07}), der([]byte{0x02}, []byte{0x00})))},
		{"ODF, an empty path", odf, der([]byte{0xA7}, der([]byte{0x30}, der([]byte{0x04})))},
		{"DODF, two main files", dodf, slices.Concat(gpDO(arfPath("4200")), gpDO(arfPath("4201")))},
		{"DODF, no typeAttributes", dodf, der([]byte{0xA1}, der([]byte{0x30}), der([]byte{0x30}))},
		{"DODF, the path not a Path", dodf, gpDO(der([]byte{0x04}, []byte{0x42, 0x00}))},
		{"ACMain, no path", acMain, der([]byte{0x30}, der([]byte{0x04}, make([]byte, 8)))},
		{"ACMain, a tag of 9 bytes", acMain, der([]byte{0x30}, der([]byte{0x04}, make([]byte, 9)), arfPath("4300"))},
		{"ACMain, twice", acMain, bytes.Repeat(arfMain(1), 2)},
		{"ACMain, empty", acMain, []byte{0xFF, 0xFF}},
		{"ACRules, a default with a value", acRules, der([]byte{0x30}, der([]byte{0x81}, []byte{0x00}), arfPath("4310"))},
		{"ACRules, an AID of 17 bytes", acRules, acRule(make([]byte, 17), "4310")},
		{"ACRules, no path", acRules, der([]byte{0x30}, der([]byte{0x82}))},
		{"ACRules, an unknown target", acRules, der([]byte{0x30}, der([]byte{0x83}), arfPath("4310"))},
		{"ACConditions, a hash of 19 bytes", acConditions, acCond(make([]byte, 19))},
		{"ACConditions, two hashes", acConditions, der([]byte{0x30}, der([]byte{0x04}, walletHash), der([]byte{0x04}, otherHash))},
		{"ACConditions, a BOOLEAN of 2 bytes", acConditions, acCond(nil, acAPDU([]byte{0x01, 0x01}))},
		{"ACConditions, a filter of 7 bytes", acConditions, acCond(nil, der([]byte{0xA0}, der([]byte{0xA1}, der([]byte{0x04}, make([]byte, 7)))))},
		{"ACConditions, no filter", acConditions, acCond(nil, der([]byte{0xA0}, der([]byte{0xA1})))},
		{"ACConditions, two NFC rules", acConditions, acCond(nil, acNFC(always), acNFC(never))},
		{"ACConditions, an NFC rule of filters", acConditions, acCond(nil, der([]byte{0xA1}, der([]byte{0xA1})))},
		{"ACConditions, not a SEQUENCE", acConditions, der([]byte{0x31})},
	} {
		if err := tc.parse(tc.file); err == nil {
			t.Fatalf("%s: % X read", tc.name, tc.file)
		}
	}
}

// Only a transparent EF's FCP gives a size to read (TS 102 221 §11.1.1).
func TestEFSize(t *testing.T) {
	fcp := func(descriptor []byte, size []byte) []byte {
		v := der([]byte{0x82}, descriptor)
		if size != nil {
			v = append(v, der([]byte{0x80}, size)...)
		}
		return der([]byte{0x62}, v, der([]byte{0x83}, []byte{0x43, 0x10}))
	}
	if n, err := efSize(fcp([]byte{0x41, 0x21}, []byte{0x01, 0x2C})); err != nil || n != 300 {
		t.Fatalf("a transparent EF of 300 bytes: %d, %v", n, err)
	}
	for name, f := range map[string][]byte{
		"a linear fixed EF": fcp([]byte{0x42, 0x21, 0x00, 0x20, 0x04}, []byte{0x00, 0x80}),
		"a DF":              fcp([]byte{0x78, 0x21}, []byte{0x00, 0x80}),
		"no size":           fcp([]byte{0x41, 0x21}, nil),
		"too large":         fcp([]byte{0x41, 0x21}, []byte{0x01, 0x00, 0x00}),
		"no FCP":            {0x6F, 0x00},
	} {
		if _, err := efSize(f); err == nil {
			t.Fatalf("%s read", name)
		}
	}
}
