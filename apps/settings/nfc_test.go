package main

import (
	"testing"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/ui"
)

// A controller that only reads (the OnePlus 6T's) does not promise
// paying and doors.
func TestNFCScreenReadOnly(t *testing.T) {
	i18ntest.SetLang(t, "en")
	old := nfcState
	t.Cleanup(func() { nfcState = old })
	var p app
	for _, ro := range []bool{false, true} {
		nfcState.NFCState, nfcState.loaded = ui.NFCState{Controller: "kernel NFC device nfc0 (nxp-nci_i2c)", Enabled: true, ReadOnly: ro}, true
		s := p.nfcScreen()
		want := "Pay, ride and open doors by holding the phone to a reader"
		if ro {
			want = "Shows the links and text of tags held to the phone; this phone cannot be used at a reader"
		}
		if s.Body[0].Subtitle != want {
			t.Errorf("read-only %v: %q", ro, s.Body[0].Subtitle)
		}
	}
}
