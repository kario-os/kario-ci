package main

import (
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/ui"
)

func nodeOf(s ui.Screen, id string) (ui.Node, bool) {
	for _, n := range s.Body {
		if n.ID == id {
			return n, true
		}
	}
	return ui.Node{}, false
}

// A paid app the account holds no licence for is bought at its price; one
// it holds is installed like a free one. The purchases section shows when
// the catalogue sells something or something was bought, with a refund for
// what may still be refunded.
func TestPaidEntries(t *testing.T) {
	p := &page{downloads: t.TempDir(), loaded: true, catalog: []entry{
		{ID: "org.example.paid", Name: "Paid", Version: "1.0", Paid: true, Price: 600},
		{ID: "org.example.free", Name: "Free", Version: "1.0"},
	}}
	action := func(id string) ui.Action {
		t.Helper()
		n, ok := nodeOf(p.screen(), id)
		if !ok || len(n.Actions) == 0 {
			t.Fatalf("no %s with an action in:\n%s", id, pageText(p.screen()))
		}
		return n.Actions[0]
	}
	if a := action("s:org.example.paid"); a.ID != "buy" || !strings.Contains(a.Label, "¥6.00") {
		t.Errorf("not bought: %+v", a)
	}
	if a := action("s:org.example.free"); a.ID != "get" {
		t.Errorf("free: %+v", a)
	}
	if !strings.Contains(pageText(p.screen()), tr.T("Purchases")+"|\n") {
		t.Errorf("no purchases section:\n%s", pageText(p.screen()))
	}
	p.state = ui.StoreState{Account: "le***@kario.test", Owned: []ui.StoreOwned{
		{App: "org.example.paid", Kind: licence.KindApp, Transaction: "t1", Purchased: 1_800_000_000, Refundable: true, Licence: "{}"},
		{App: "org.example.paid", Product: "noads", Kind: licence.KindNonConsumable, Transaction: "t2", Purchased: 1_800_000_000},
	}}
	if a := action("s:org.example.paid"); a.ID != "get" {
		t.Errorf("bought: %+v", a)
	}
	if a := action("o:t1"); a.ID != "refund" {
		t.Errorf("refundable: %+v", a)
	}
	if n, _ := nodeOf(p.screen(), "o:t2"); len(n.Actions) != 0 || !strings.Contains(n.Title, "noads") {
		t.Errorf("a product past its refund: %+v", n)
	}
	if s := p.refundScreen(p.state.Owned[0]); s.ID != "refund:t1" || !strings.Contains(pageText(s), "48") {
		t.Errorf("refund page:\n%s", pageText(s))
	}
	p.catalog, p.state = p.catalog[1:], ui.StoreState{}
	if strings.Contains(pageText(p.screen()), tr.T("Purchases")) {
		t.Errorf("a purchases section with nothing sold:\n%s", pageText(p.screen()))
	}
}

// The orders left unpaid on the payment page show among the purchases:
// one open until when, and how the lapsed ones ended, though the
// catalogue sells nothing.
func TestOpenOrders(t *testing.T) {
	p := &page{downloads: t.TempDir(), loaded: true}
	p.state = ui.StoreState{Account: "le***@kario.test",
		Open: []ui.StoreOrder{{Order: "o1", App: "org.example.paid", Product: "gems", Title: "Paid · Gems", Price: 100, Expires: 1_800_000_900, Status: licence.OrderPending}},
		Lapsed: []ui.StoreOrder{
			{Order: "o2", App: "org.example.paid", Title: "Paid", Price: 600, Status: licence.OrderExpired, Ended: 1_800_000_000},
			{Order: "o3", App: "org.example.paid", Title: "Paid", Price: 600, Status: licence.OrderClosed, Ended: 1_800_000_000},
		}}
	open, _ := nodeOf(p.screen(), "w:o1")
	if open.Title != "Paid · Gems" || open.Subtitle != tr.T("%s · awaiting payment until %s", "¥1.00", time.Unix(1_800_000_900, 0).Format("15:04")) {
		t.Errorf("open: %+v", open)
	}
	expired, _ := nodeOf(p.screen(), "x:o2")
	closed, _ := nodeOf(p.screen(), "x:o3")
	if expired.Subtitle != tr.T("Not paid: the order expired on %s", day(1_800_000_000)) || closed.Subtitle != tr.T("Not paid: the order was closed on %s", day(1_800_000_000)) {
		t.Errorf("lapsed: %+v, %+v", expired, closed)
	}
}

// An order the store let go because its subscription had renewed first
// says so among the lapsed ones: that nothing was charged, or that the
// payment went back; one closed for no reason given says it was closed,
// as before.
func TestRenewedFirstOrders(t *testing.T) {
	p := &page{downloads: t.TempDir(), loaded: true}
	p.state = ui.StoreState{Account: "le***@kario.test", Lapsed: []ui.StoreOrder{
		{Order: "o1", App: "org.example.paid", Product: "pro", Title: "Paid · Pro", Price: 1500, Status: licence.OrderClosed, Ended: 1_800_000_000,
			Why: licence.OrderWhyRenewed},
		{Order: "o2", App: "org.example.paid", Product: "pro", Title: "Paid · Pro", Price: 1500, Status: licence.OrderClosed, Ended: 1_800_000_000,
			Why: licence.OrderWhyRenewedRefunded},
		{Order: "o3", App: "org.example.paid", Product: "pro", Title: "Paid · Pro", Price: 1500, Status: licence.OrderClosed, Ended: 1_800_000_000},
	}}
	when := day(1_800_000_000)
	for id, want := range map[string]string{
		"x:o1": tr.T("Not charged: the subscription had already renewed; the order was closed on %s", when),
		"x:o2": tr.T("Refunded: the subscription had already renewed; the order was closed on %s", when),
		"x:o3": tr.T("Not paid: the order was closed on %s", when),
	} {
		if n, ok := nodeOf(p.screen(), id); !ok || n.Subtitle != want {
			t.Errorf("%s: %+v, want %q", id, n, want)
		}
	}
}

// In minor mode a purchase waiting for a parent shows among the open
// orders until when it waits, and one that ended says whether a parent
// declined it or no one answered.
func TestParentRequests(t *testing.T) {
	p := &page{downloads: t.TempDir(), loaded: true}
	p.state = ui.StoreState{Account: "le***@kario.test",
		Open: []ui.StoreOrder{{Order: "ask-1", App: "org.example.paid", Product: "gems", Title: "Paid · Gems", Price: 100, Expires: 1_800_259_200,
			Status: licence.OrderPending, Reason: ui.StoreReasonParent}},
		Lapsed: []ui.StoreOrder{
			{Order: "ask-2", App: "org.example.paid", Title: "Paid", Price: 600, Status: ui.StoreDeclined, Ended: 1_800_000_000, Reason: ui.StoreReasonParent},
			{Order: "ask-3", App: "org.example.paid", Title: "Paid", Price: 600, Status: ui.StoreExpired, Ended: 1_800_000_000, Reason: ui.StoreReasonParent},
		}}
	open, _ := nodeOf(p.screen(), "w:ask-1")
	if open.Subtitle != tr.T("%s · waiting for a parent until %s", "¥1.00", time.Unix(1_800_259_200, 0).Format("2006-01-02 15:04")) {
		t.Errorf("waiting: %+v", open)
	}
	declined, _ := nodeOf(p.screen(), "x:ask-2")
	unanswered, _ := nodeOf(p.screen(), "x:ask-3")
	if declined.Subtitle != tr.T("Not bought: a parent declined it on %s", day(1_800_000_000)) ||
		unanswered.Subtitle != tr.T("Not bought: no parent answered by %s", day(1_800_000_000)) {
		t.Errorf("ended: %+v, %+v", declined, unanswered)
	}
}
