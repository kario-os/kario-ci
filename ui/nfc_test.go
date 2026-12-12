package ui

import (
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
