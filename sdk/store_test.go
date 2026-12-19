package sdk

import (
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// The store calls ask their capability with what was given and hand back
// what the system answered.
func TestStoreCalls(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	defer shell.Close()
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 6)
	a.OnStart = func(string) {
		a.Products([]string{"gems"}, func(ps []ui.StoreProduct, err error) {
			if len(ps) > 0 {
				got <- strconv.Itoa(len(ps)) + ps[0].PriceText + Reason(err)
				return
			}
			got <- Reason(err)
		})
		a.Buy("gems", 3, "order 42", func(p ui.StorePurchase, err error) { got <- p.Transaction + Reason(err) })
		a.Purchases(func(ps []ui.StorePurchase, err error) { got <- strconv.Itoa(len(ps)) + Reason(err) })
		a.FinishPurchase("t1", func(err error) { got <- "finish " + Reason(err) })
		a.ManageSubscription("vip", func(err error) { got <- "manage " + Reason(err) })
		a.ManageSubscription("", func(err error) { got <- "manage all " + Reason(err) })
	}
	go func() { _ = a.Run() }()
	var m ui.Msg
	for m.T != ui.MsgHello {
		if err := shell.Recv(&m); err != nil {
			t.Fatal(err)
		}
	}
	_ = shell.Send(ui.Msg{T: ui.MsgStart})
	for _, want := range []struct {
		cap, args string
		res       ui.Msg
	}{
		{ui.CapStoreProducts, `{"ids":["gems"]}`, ui.Msg{OK: true, Data: mustJSON([]ui.StoreProduct{{ID: "gems", PriceText: "¥1.00"}})}},
		{ui.CapStoreBuy, `{"product":"gems","quantity":3,"ref":"order 42"}`, ui.Msg{OK: true, Data: mustJSON(ui.StorePurchase{Transaction: "t1"})}},
		{ui.CapStorePurchases, `null`, ui.Msg{OK: true, Data: mustJSON([]ui.StorePurchase{{}, {}})}},
		{ui.CapStoreFinish, `{"transaction":"t1"}`, ui.Msg{Err: "No such purchase of this app to finish"}},
		{ui.CapStoreManage, `{"product":"vip"}`, ui.Msg{OK: true}},
		{ui.CapStoreManage, `null`, ui.Msg{Err: "Only the app on the screen opens the Store"}},
	} {
		m = ui.Msg{}
		if err := shell.Recv(&m); err != nil || m.T != ui.MsgReq || m.Cap != want.cap || string(m.Args) != want.args && !(want.args == "null" && len(m.Args) == 0) {
			t.Fatalf("%s: %+v %s %v", want.cap, m, m.Args, err)
		}
		res := want.res
		res.T, res.Req = ui.MsgRes, m.Req
		_ = shell.Send(res)
	}
	for _, want := range []string{"1¥1.00", "t1", "2", "finish No such purchase of this app to finish", "manage ", "manage all Only the app on the screen opens the Store"} {
		select {
		case g := <-got:
			if g != want {
				t.Errorf("got %q, want %q", g, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no answer")
		}
	}
}

// A purchase paid after Buy answered pending reads as one from its event,
// as does a parent's decline of one (no transaction, its order), and no
// other event does.
func TestPurchaseUpdate(t *testing.T) {
	p, ok := PurchaseUpdate(ui.EventStoreUpdate, string(mustJSON(ui.StorePurchase{Product: "gems", Transaction: "t1", Quantity: 2, Receipt: "r"})))
	if !ok || p.Transaction != "t1" || p.Quantity != 2 || p.Receipt != "r" {
		t.Fatalf("%+v %v", p, ok)
	}
	declined := ui.StorePurchase{Product: "gems", Quantity: 2, Status: ui.StoreDeclined, Order: "ask-1", Reason: ui.StoreReasonParent}
	if p, ok := PurchaseUpdate(ui.EventStoreUpdate, string(mustJSON(declined))); !ok || p != declined {
		t.Fatalf("declined: %+v %v", p, ok)
	}
	for _, e := range [][2]string{{ui.EventClock, `{"transaction":"t1"}`}, {ui.EventStoreUpdate, "not json"}, {ui.EventStoreUpdate, `{}`}} {
		if _, ok := PurchaseUpdate(e[0], e[1]); ok {
			t.Errorf("%q %q read as a purchase", e[0], e[1])
		}
	}
}
