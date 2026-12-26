package ui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestCheckNFCCards(t *testing.T) {
	lang := func(l string) bool { return l == "en" || l == "es" || l == "zh-Hant" || l == "zh-Hans" }
	transit := NFCCard{ID: "transit", Category: NFCOther, Description: "Pay sample transit card", AIDs: []string{"F04B5354524E53"}, Express: true,
		Locales: map[string]string{"en": "Pay sample transit card"}}
	pay := NFCCard{ID: "pay", Category: NFCPayment, Description: "Pay sample payments", AIDs: []string{PPSE, "F04B5350415901"}}
	perms := []string{PermNFC}
	inSE := transit
	inSE.SE = true
	if err := CheckNFCCards([]NFCCard{inSE, pay}, perms, lang); err != nil {
		t.Fatal(err)
	}
	inSIM := inSE
	inSIM.SEReader = SEReaderSIM
	if err := CheckNFCCards([]NFCCard{inSIM}, perms, lang); err != nil {
		t.Fatalf("a card in the SIM: %v", err)
	}
	onHost := transit
	onHost.SEReader = SEReaderESE
	inESE2 := inSE
	inESE2.SEReader = "eSE2"
	door, desfire := inSE, inSIM
	door.SERoutes = []string{NFCRouteNFCA, "felica:88b4"}
	desfire.ID, desfire.AIDs, desfire.SERoutes = "desfire", []string{"F04B5344455346"}, []string{NFCRouteISODep, "felica:0003"}
	if err := CheckNFCCards([]NFCCard{door, desfire}, perms, lang); err != nil {
		t.Fatalf("se_routes on two se cards: %v", err)
	}
	routed := func(id string, routes ...string) NFCCard {
		c := desfire
		c.ID, c.AIDs, c.SERoutes = id, []string{fmt.Sprintf("F04B5300%X", id)}, routes
		return c
	}
	routesOnHost := transit
	routesOnHost.SERoutes = []string{NFCRouteNFCA}
	for _, c := range []struct {
		name  string
		cards []NFCCard
		perms []string
		want  string
	}{
		{"no permission", []NFCCard{transit}, nil, "permission"},
		{"bad id", []NFCCard{{ID: "Transit!", Category: NFCOther, Description: "x", AIDs: transit.AIDs}}, perms, "unique id"},
		{"same id", []NFCCard{transit, transit}, perms, "unique id"},
		{"category", []NFCCard{{ID: "a", Category: "transit", Description: "x", AIDs: transit.AIDs}}, perms, "category"},
		{"express payment", []NFCCard{{ID: "a", Category: NFCPayment, Description: "x", AIDs: pay.AIDs, Express: true}}, perms, "express"},
		{"short AID", []NFCCard{{ID: "a", Category: NFCOther, Description: "x", AIDs: []string{"F001"}}}, perms, "5 to 16 bytes"},
		{"PPSE", []NFCCard{{ID: "a", Category: NFCOther, Description: "x", AIDs: []string{PPSE}}}, perms, "PPSE"},
		{"PPSE in the element", []NFCCard{{ID: "a", Category: NFCPayment, Description: "x", AIDs: pay.AIDs, SE: true}}, perms, "host answers the PPSE"},
		{"element of a card on the host", []NFCCard{onHost}, perms, "se_reader is for an se card"},
		{"element not a reader", []NFCCard{inESE2}, perms, "se_reader is eSE1 or SIM1"},
		{"routes of a card on the host", []NFCCard{routesOnHost}, perms, "se_routes is for an se card"},
		{"unknown route", []NFCCard{routed("b", "nfc-b")}, perms, `se_routes "nfc-b": nfc-a, iso-dep or felica:<system code>`},
		{"route in capitals", []NFCCard{routed("b", "ISO-DEP")}, perms, "nfc-a, iso-dep or felica:"},
		{"system code not hex", []NFCCard{routed("b", "felica:88G4")}, perms, "four hex digits"},
		{"short system code", []NFCCard{routed("b", "felica:003")}, perms, "four hex digits"},
		{"long system code", []NFCCard{routed("b", "felica:000300")}, perms, "four hex digits"},
		{"no system code", []NFCCard{routed("b", "felica:")}, perms, "four hex digits"},
		{"wildcard system code", []NFCCard{routed("b", "felica:ffff")}, perms, "not FFFF"},
		{"route on two cards", []NFCCard{door, routed("b", NFCRouteNFCA)}, perms, "se_routes nfc-a is also in transit"},
		{"system code on two cards", []NFCCard{door, routed("b", "felica:88B4")}, perms, "se_routes felica:88B4 is also in transit"},
		{"route twice", []NFCCard{routed("b", NFCRouteISODep, NFCRouteISODep)}, perms, "se_routes iso-dep is also in b"},
		{"shared AID", []NFCCard{transit, {ID: "b", Category: NFCOther, Description: "x", AIDs: transit.AIDs}}, perms, "also in"},
		{"no description", []NFCCard{{ID: "a", Category: NFCOther, AIDs: transit.AIDs}}, perms, "description"},
		{"locale", []NFCCard{{ID: "a", Category: NFCOther, Description: "x", AIDs: transit.AIDs, Locales: map[string]string{"fr": "x"}}}, perms, "not offered"},
	} {
		err := CheckNFCCards(c.cards, c.perms, lang)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error about %q", c.name, err, c.want)
		}
	}
}

// se_routes' values, and a card without them written as before.
func TestNFCRoutes(t *testing.T) {
	for v, want := range map[string]struct {
		kind string
		sc   uint16
	}{NFCRouteNFCA: {NFCRouteNFCA, 0}, NFCRouteISODep: {NFCRouteISODep, 0}, "felica:88b4": {NFCRouteFeliCa, 0x88B4}, "felica:0003": {NFCRouteFeliCa, 0x0003}, "felica:FFFE": {NFCRouteFeliCa, 0xFFFE}} {
		if kind, sc, err := ParseNFCRoute(v); err != nil || kind != want.kind || sc != want.sc {
			t.Errorf("%s: %q %04X %v, want %q %04X", v, kind, sc, err, want.kind, want.sc)
		}
	}
	b, err := json.Marshal(NFCCard{ID: "transit", Category: NFCOther, Description: "x", AIDs: []string{"F04B5354524E53"}, SE: true})
	if err != nil || string(b) != `{"id":"transit","category":"other","description":"x","aids":["F04B5354524E53"],"se":true}` {
		t.Fatalf("a card without se_routes: %s %v", b, err)
	}
}

func TestCheckSE(t *testing.T) {
	perms := []string{PermSE}
	if err := CheckSE([]string{"F04B4152494F5345", "a000000151000000"}, perms); err != nil {
		t.Fatal(err)
	}
	if err := CheckSE(nil, nil); err != nil {
		t.Fatalf("no se_aids: %v", err)
	}
	many := make([]string, MaxSEAIDs+1)
	for i := range many {
		many[i] = fmt.Sprintf("F00102030405%02X", i)
	}
	for _, c := range []struct {
		name  string
		aids  []string
		perms []string
		want  string
	}{
		{"no permission", []string{"F04B4152494F5345"}, []string{PermNFC}, "permission"},
		{"short AID", []string{"F001"}, perms, "5 to 16 bytes"},
		{"not hex", []string{"F04B41524X4F5345"}, perms, "5 to 16 bytes"},
		{"twice", []string{"F04B4152494F5345", "f04b4152494f5345"}, perms, "twice"},
		{"too many", many, perms, "at most"},
	} {
		if err := CheckSE(c.aids, c.perms); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error about %q", c.name, err, c.want)
		}
	}
}
