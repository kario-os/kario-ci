package nfcd

import (
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Forgetting an uninstalled app drops the user's choices of its cards: the
// default payment app, the express card answering readers with the phone
// locked, the locked answers and the places in the order; another app's
// and the door cards' stay, on the disk too, so the app installed again
// under the id, declaring the same cards, starts with none of them.
// Forgetting again, or an app with no choices, is no error. Before, nfcd
// had no such call and the app installed again took them over.
func TestForgetDropsAnAppsChoices(t *testing.T) {
	dir := t.TempDir()
	w := newWorld(t, dir)
	bank := svc.NFCAppCard{App: "com.example.bank", AppName: "Bank", Card: "debit", Name: "Debit", Category: ui.NFCPayment, AIDs: []string{ui.PPSE, payAID}}
	w.policy(false, true, append(slices.Clone(walletCards), bank)...)
	home := w.door("Home", "04A1B2C3")
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetPayment, App: "com.example.pay"})
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetExpress, Card: "com.example.pay/transit"})
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetLocked, Card: "com.example.pay/transit", On: false})
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetLocked, Card: home.ID, On: false})
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetMove, Card: "com.example.bank/debit", By: -1})
	for _, app := range []string{"com.example.pay", "com.example.pay", "com.example.never"} {
		w.must(svc.NFCForget, map[string]string{"app": app})
	}
	check := func(e *engine, when string) {
		t.Helper()
		e.mu.Lock()
		defer e.mu.Unlock()
		st := e.st
		var mine []string
		for _, id := range append(slices.Clone(st.Order), st.Express) {
			if strings.HasPrefix(id, "com.example.pay/") {
				mine = append(mine, id)
			}
		}
		for id := range st.Locked {
			if strings.HasPrefix(id, "com.example.pay/") {
				mine = append(mine, "locked "+id)
			}
		}
		if st.DefaultPayment != "" {
			mine = append(mine, "default payment "+st.DefaultPayment)
		}
		if len(mine) != 0 {
			t.Errorf("%s: the wallet's choices kept: %v", when, mine)
		}
		if !slices.Contains(st.Order, "com.example.bank/debit") || !slices.Contains(st.Order, home.ID) || st.Locked[home.ID] {
			t.Errorf("%s: the others' choices: order %v, locked %v", when, st.Order, st.Locked)
		}
	}
	check(w.e, "forgotten")
	check(newEngine(nfc.NewSim(), dir, func(svc.NFCEvent) {}), "started again")
}
