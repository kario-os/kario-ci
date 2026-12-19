package nfcd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBoardNFC(t *testing.T) {
	sku := filepath.Join(t.TempDir(), "sku.json")
	if ctl, ese := boardNFC(sku); ctl != "sim" || ese != "" {
		t.Errorf("no sku.json (a developer machine): %q, %q, want sim and no eSE", ctl, ese)
	}
	for _, c := range [][3]string{
		{`{"sku": "x"}`, "", ""},
		{`{"nfc": "sim"}`, "sim", ""},
		{`{"nfc": "nci:/dev/nxpnfc"}`, "nci:/dev/nxpnfc", ""},
		{`not json`, "", ""},
		{`{"nfc": "nci:/dev/nxp-nci", "nfc_ese": "spi:/dev/p73"}`, "nci:/dev/nxp-nci", "spi:/dev/p73"},
	} {
		if err := os.WriteFile(sku, []byte(c[0]), 0o644); err != nil {
			t.Fatal(err)
		}
		if ctl, ese := boardNFC(sku); ctl != c[1] || ese != c[2] {
			t.Errorf("%s: %q, %q, want %q, %q", c[0], ctl, ese, c[1], c[2])
		}
	}
}
