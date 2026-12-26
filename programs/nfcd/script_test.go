package nfcd

import (
	"encoding/hex"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/hal/se/testhost"
	"github.com/kario-os/kario/svc"
)

func scriptStep(apdu []byte, want string) svc.NFCTapStep {
	return svc.NFCTapStep{APDU: strings.ToUpper(hex.EncodeToString(apdu)), Want: want}
}

func scriptSelect(aid, want string) svc.NFCTapStep {
	b, _ := hex.DecodeString(aid)
	return scriptStep(nfc.Select(b), want)
}

// script holds the phone to a till running steps (sim.tap's script) and
// returns what sim.tap answered and the result nfcd told.
func (w *world) script(t *testing.T, steps ...svc.NFCTapStep) (svc.NFCTapRes, svc.NFCEvent) {
	t.Helper()
	w.mu.Lock()
	n := len(w.results)
	w.mu.Unlock()
	out := w.must(svc.NFCSimTap, svc.NFCTapArgs{Kind: "script", Name: "till", Steps: steps, PatienceMS: 500}).(svc.NFCTapRes)
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		w.mu.Lock()
		if len(w.results) > n {
			r := w.results[len(w.results)-1]
			w.mu.Unlock()
			return out, r
		}
		w.mu.Unlock()
	}
	t.Fatal("no result")
	return out, svc.NFCEvent{}
}

// A till's two steps written by a test, to a card on the host: nfcd sends
// the SELECT of the payment card's AID to its app (the pay sample's; the
// world answers as it does), then the PURCHASE to the same app; the
// answers come back in order and nfcd tells the payment card served the
// till. Locked, the payment card may not answer: the SELECT gets 6A82,
// the script stops there, the app hears nothing more, and nfcd says why.
func TestScriptToAnHCECard(t *testing.T) {
	w := newWorld(t, t.TempDir())
	w.policy(false, true, walletCards...)
	purchase := scriptStep(nfc.Purchase(800, 1), "................9000")
	res, ev := w.script(t, scriptSelect(payAID, "9000"), purchase)
	if !res.OK || !slices.Equal(res.Answers, []string{"9000", "01010101010101019000"}) {
		t.Fatalf("the payment card: %+v", res)
	}
	if !ev.OK || ev.Card != "com.example.pay/pay" || w.commands() != 2 {
		t.Fatalf("the payment card: nfcd told %+v, the app got %d commands", ev, w.commands())
	}

	w.policy(true, true, walletCards...)
	res, ev = w.script(t, scriptSelect(payAID, "9000"), purchase)
	if res.OK || !slices.Equal(res.Answers, []string{"6A82"}) {
		t.Fatalf("locked: %+v", res)
	}
	if ev.OK || ev.Card != "com.example.pay/pay" || ev.Reason != "locked" || w.commands() != 2 {
		t.Fatalf("locked: nfcd told %+v, the app got %d commands", ev, w.commands()-2)
	}
}

// The same to kario's counter applet in eSE1 (in the element itself here,
// not behind its host): nfcd routes the SELECT of the counter card's AID
// to the element, which answers it and what follows by itself: GET
// BALANCE, then in a second tap a DEBIT, then the balance again. The app
// hears nothing; nfcd tells the counter card served each tap.
func TestScriptToTheCounter(t *testing.T) {
	w := newWorld(t, t.TempDir())
	counter := &testhost.Counter{Balance: 500}
	w.e.se.el.Install(counterService.Applet, counter)
	w.policy(false, true, walletCards[0], counterCard)
	balance := scriptStep(nfc.GetBalance, "000001F49000")
	for _, c := range []struct {
		steps   []svc.NFCTapStep
		answers []string
	}{
		{[]svc.NFCTapStep{scriptSelect(counterAID, "9000"), balance}, []string{"9000", "000001F49000"}},
		{[]svc.NFCTapStep{scriptSelect(counterAID, "9000"), scriptStep(nfc.Debit(200, 1), "0000012C9000")}, []string{"9000", "0000012C9000"}},
		{[]svc.NFCTapStep{scriptSelect(counterAID, ""), scriptStep(nfc.GetBalance, "*9000")}, []string{"9000", "0000012C9000"}},
	} {
		res, ev := w.script(t, c.steps...)
		if !res.OK || !slices.Equal(res.Answers, c.answers) || !ev.OK || ev.Card != walletID+"/counter" {
			t.Fatalf("%v: %+v, nfcd told %+v", c.steps, res, ev)
		}
	}
	if counter.Balance != 300 || counter.Debits != 1 || w.commands() != 0 {
		t.Fatalf("the counter: balance %d, %d debits; the app got %d commands", counter.Balance, counter.Debits, w.commands())
	}
}

// A script stops at the first answer its step does not want: a GET
// BALANCE wanting another balance, the DEBIT after it reaches neither the
// app of the transit card on the host nor the counter in eSE1, and
// nothing is debited; the tap fails, saying which step stopped it, with
// the answers so far. The same script wanting the balance there is debits.
// A script nfcd cannot run is refused before any tap.
func TestScriptStopsAtTheFirstMismatch(t *testing.T) {
	w := newWorld(t, t.TempDir())
	counter := &testhost.Counter{Balance: 500}
	w.e.se.el.Install(counterService.Applet, counter)
	w.policy(false, true, walletCards[0], counterCard)
	debit := scriptStep(nfc.Debit(200, 1), "*9000")
	res, _ := w.script(t, scriptSelect(transitAID, "9000"), scriptStep(nfc.GetBalance, "000003E89000"), debit)
	if res.OK || !slices.Equal(res.Answers, []string{"9000", "000007D09000"}) || res.Note != "step 2 answered 000007D09000, not 000003E89000" {
		t.Fatalf("the host's card: %+v", res)
	}
	if w.commands() != 2 || w.balance != 2000 {
		t.Fatalf("the host's card: the app got %d commands, its balance %d", w.commands(), w.balance)
	}
	if res, _ := w.script(t, scriptSelect(transitAID, "9000"), scriptStep(nfc.GetBalance, "000007D09000"), debit); !res.OK || w.commands() != 5 || w.balance != 1800 {
		t.Fatalf("the host's card, its balance wanted: %+v, the app got %d commands, its balance %d", res, w.commands(), w.balance)
	}

	res, _ = w.script(t, scriptSelect(counterAID, "9000"), scriptStep(nfc.GetBalance, "000003E89000"), debit)
	if res.OK || !slices.Equal(res.Answers, []string{"9000", "000001F49000"}) || counter.Balance != 500 || counter.Debits != 0 {
		t.Fatalf("the counter: %+v, its balance %d, %d debits", res, counter.Balance, counter.Debits)
	}
	if res, _ := w.script(t, scriptSelect(counterAID, "9000"), scriptStep(nfc.GetBalance, "000001F49000"), debit); !res.OK || counter.Balance != 300 || counter.Debits != 1 {
		t.Fatalf("the counter, its balance wanted: %+v, its balance %d, %d debits", res, counter.Balance, counter.Debits)
	}

	for _, steps := range [][]svc.NFCTapStep{
		nil,
		{scriptStep(nfc.GetBalance, "")},
		{scriptSelect(transitAID, "90 00")},
		{scriptSelect(transitAID, ""), {APDU: "805C00"}},
		{scriptSelect(transitAID, ""), {APDU: "805C00020X"}},
		slices.Repeat([]svc.NFCTapStep{scriptSelect(transitAID, "")}, svc.NFCTapMaxSteps+1),
	} {
		if _, err := w.call(svc.NFCSimTap, svc.NFCTapArgs{Kind: "script", Name: "till", Steps: steps}); err == nil {
			t.Errorf("%v: taken", steps)
		}
	}
	if w.commands() != 5 {
		t.Fatalf("a script refused reached the app: %d commands", w.commands())
	}
}
