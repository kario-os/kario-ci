package testhost

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/hal/se"
)

// The counter as its host runs it: personalised by the service's data, a
// reader's debits counted, the count an app's to read, a debit past the
// balance refused and nothing changed.
func TestCounter(t *testing.T) {
	serve := se.ServeApplets(Kinds)
	state := json.RawMessage("null")
	run := func(cmd []byte, contactless, store bool) string {
		t.Helper()
		raw, _ := json.Marshal(se.AppletCommand{Kind: Kind, State: state, APDU: fmt.Sprintf("%X", cmd), Contactless: contactless, Store: store, Last: store})
		out, err := serve(se.AppletMethod, raw)
		if err != nil {
			t.Fatalf("% X: %v", cmd, err)
		}
		a := out.(se.AppletAnswer)
		state = a.State
		return a.APDU
	}
	if r := run(Service.Data, false, true); r != "9000" {
		t.Fatalf("STORE DATA: %s", r)
	}
	if r := run(nfc.Debit(200, 7), true, false); r != "0000012c9000" {
		t.Fatalf("a reader's debit: %s", r)
	}
	if r := run([]byte{0x80, 0x5E, 0x00, 0x00, 0x04}, false, false); r != "000000019000" {
		t.Fatalf("an app's GET COUNT: %s", r)
	}
	if r := run([]byte{0x80, 0x5E, 0x00, 0x00, 0x04}, true, false); r != "6d00" {
		t.Fatalf("a reader's GET COUNT: %s", r)
	}
	if r := run(nfc.Debit(301, 7), true, false); r != fmt.Sprintf("%x", nfc.SWInsufficient) {
		t.Fatalf("a debit past the balance: %s", r)
	}
	if r := run(nfc.Debit(1, 7), false, false); r != "6d00" {
		t.Fatalf("an app's debit: %s", r)
	}
	if string(state) != `{"balance":300,"debits":1}` {
		t.Fatalf("the state: %s", state)
	}
}
