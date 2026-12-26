package appstore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
)

// stopped is the store as a stop now would leave it, with the institution
// answering at once.
func (f *buyFixture) stopped(t *testing.T) *Server {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	f.srv.mu.Lock()
	err := os.CopyFS(dir, os.DirFS(f.srv.dir))
	f.srv.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	store, err := pkg.DevStore(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	store.Name = "store"
	s := New(dir, store, token)
	s.Payments, s.Clock = f.pay, f.srv.Clock
	return s
}

// A stop between asking the payment institution and recording its answer
// leaves orders creating and a transaction refunding in purchases.json.
// The next start (Reconcile) closes such an order with the institution, so
// that its code pays no more, fulfils one the institution says is paid,
// and makes the refund, once, however often it runs.
func TestReconcileAfterAStop(t *testing.T) {
	f := newBuyFixture(t)
	g := gatePayments(t, f)
	alice := f.phone("alice@kario.test")
	ch := make(chan answer, 2)
	orders := func() []licence.Order {
		t.Helper()
		var out []licence.Order
		for _, a := range answers(t, ch, 2, 30*time.Second) {
			var o licence.Order
			if err := json.Unmarshal(a.body, &o); err != nil || a.code != 200 || o.Status != licence.OrderPending {
				t.Fatalf("order: %d %s", a.code, a.body)
			}
			out = append(out, o)
		}
		if len(out) != 2 {
			t.Fatalf("%d orders answered", len(out))
		}
		return out
	}

	g.hold()
	alice.send(ch, "POST", "/v1/store/orders", "", alice.orderRequest("gold", 1, 1200, ""))
	alice.send(ch, "POST", "/v1/store/orders", "", alice.orderRequest("gems", 1, 100, ""))
	g.started(t, "create")
	g.started(t, "create")
	s := f.stopped(t)
	s.mu.Lock()
	creating := 0
	for _, o := range s.buy.Orders {
		if o.Status == orderCreating {
			creating++
		}
	}
	s.mu.Unlock()
	if creating != 2 {
		t.Fatalf("%d orders creating at the stop", creating)
	}
	g.release()
	open := orders()
	left, paid := open[0], open[1]
	if paid.Product != "gems" {
		left, paid = paid, left
	}
	if err := f.pay.Pay(paid.ID); err != nil {
		t.Fatal(err)
	}
	s.Reconcile()
	s.mu.Lock()
	lo, po := *s.buy.Orders[left.ID], *s.buy.Orders[paid.ID]
	s.mu.Unlock()
	if lo.Status != licence.OrderClosed || po.Status != licence.OrderPaid || po.Txn == "" {
		t.Fatalf("after the stop: %+v, %+v", lo, po)
	}
	if err := f.pay.Pay(left.ID); err == nil {
		t.Error("the code of an order left creating still pays")
	}

	bought := alice.buy(t, "gold", 1, 1200, "")
	rc, err := f.verifier().Receipt([]byte(bought.Receipt))
	if err != nil {
		t.Fatal(err)
	}
	g.hold()
	alice.send(ch, "POST", "/v1/store/refunds", "", licence.RefundRequest{Transaction: rc.Transaction})
	g.started(t, "refund")
	s = f.stopped(t)
	s.mu.Lock()
	refunding := s.buy.Txns[rc.Transaction].Refunding
	s.mu.Unlock()
	if refunding == 0 {
		t.Fatal("the transaction is not refunding at the stop")
	}
	s.Reconcile()
	s.Reconcile()
	s.mu.Lock()
	tx := *s.buy.Txns[rc.Transaction]
	refunds := 0
	for _, nt := range s.buy.Notices {
		if v, err := f.verifier().Notice([]byte(nt.Record)); err == nil && v.Type == licence.NoticeRefunded && v.Transaction == rc.Transaction {
			refunds++
		}
	}
	s.mu.Unlock()
	if tx.Refunded == 0 || tx.Refunding != 0 || !tx.ByRule || f.pay.Refunded(bought.ID) != 1200 || refunds != 1 {
		t.Fatalf("after the stop: %+v, %d fen back, %d refund notices", tx, f.pay.Refunded(bought.ID), refunds)
	}
	g.release()
	got := answers(t, ch, 1, 30*time.Second)
	if len(got) != 1 || got[0].code != 200 || f.pay.Refunded(bought.ID) != 1200 {
		t.Fatalf("the refund the stopped store asked for: %v, %d fen back", codes(got), f.pay.Refunded(bought.ID))
	}
}
