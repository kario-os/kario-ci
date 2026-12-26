package main

import (
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// The store.manage link names the app and maybe its product; another
// argument is no link.
func TestManageTarget(t *testing.T) {
	for _, c := range []struct{ link, app, product string }{
		{ui.StoreManageLink + "com.example.gems", "com.example.gems", ""},
		{ui.StoreManageLink + "com.example.gems/vip", "com.example.gems", "vip"},
	} {
		if app, product, ok := manageTarget(c.link); !ok || app != c.app || product != c.product {
			t.Errorf("%q: %q %q %v", c.link, app, product, ok)
		}
	}
	if _, _, ok := manageTarget("com.example.gems"); ok {
		t.Error("an argument that is no link opens the page")
	}
}

// Each subscription shows what it costs and when it renews or ends: one
// that renews may be cancelled, a cancelled one resumed until its end; one
// that ended or will not renew for another reason offers nothing. The
// purchases section leads to the page, and a link opens it at the app's
// row.
func TestSubscriptionsPage(t *testing.T) {
	const day1, day2 = 1_800_000_000, 1_802_592_000
	p := &page{downloads: t.TempDir(), loaded: true, catalog: []entry{{ID: "com.example.gems", Name: "Gems", Version: "1.0"}}}
	p.state = ui.StoreState{Account: "le***@kario.test", Subscriptions: []ui.StoreSubscription{
		{App: "com.example.gems", Product: "vip", Title: "VIP", Original: "t1", Transaction: "t3", Price: 1500, PeriodDays: 30, Expires: day2, Renews: true, Grace: day2 + 3*86400},
		{App: "com.example.gems", Product: "gold", Title: "Gold", Original: "t2", Transaction: "t2", Price: 300, PeriodDays: 30, Expires: day2, Cancelled: day1},
		{App: "com.example.gems", Product: "late", Title: "Late", Original: "t4", Transaction: "t4", Price: 300, PeriodDays: 7, Expires: day1, Renews: true, Grace: day1 + 3*86400, Failed: day1},
		{App: "com.example.gems", Product: "dear", Title: "Dear", Original: "t5", Transaction: "t5", Price: 300, PeriodDays: 30, Expires: day2},
		{App: "com.example.gems", Product: "old", Title: "Old", Original: "t6", Transaction: "t6", Price: 300, PeriodDays: 30, Expires: day1, Ended: day1},
	}}
	s := p.subsScreen("")
	row := func(original string) ui.Node {
		t.Helper()
		n, ok := nodeOf(s, "sub:"+original)
		if !ok {
			t.Fatalf("no row for %s:\n%s", original, pageText(s))
		}
		return n
	}
	action := func(n ui.Node) string {
		if len(n.Actions) == 0 {
			return ""
		}
		return n.Actions[0].ID
	}
	if n := row("t1"); n.Title != "Gems · VIP" || n.Subtitle != tr.T("%s every %d days · renews on %s", "¥15.00", 30, day(day2)) || action(n) != "cancel" {
		t.Errorf("renews: %+v", n)
	}
	if n := row("t2"); n.Subtitle != tr.T("Cancelled: ends on %s", day(day2)) || action(n) != "resume" {
		t.Errorf("cancelled: %+v", n)
	}
	if n := row("t4"); !strings.Contains(n.Subtitle, day(day1+3*86400)) || action(n) != "cancel" {
		t.Errorf("payment failed: %+v", n)
	}
	if n := row("t5"); n.Subtitle != tr.T("Ends on %s", day(day2)) || action(n) != "" {
		t.Errorf("not renewing: %+v", n)
	}
	if n := row("t6"); n.Subtitle != tr.T("Ended on %s", day(day1)) || action(n) != "" {
		t.Errorf("ended: %+v", n)
	}
	if f := p.subsFocus("com.example.gems", "gold"); f != "sub:t2" {
		t.Errorf("link to gold focuses %q", f)
	}
	if f := p.subsFocus("com.example.gems", ""); f != "sub:t1" {
		t.Errorf("link to the app focuses %q", f)
	}
	if f := p.subsFocus("com.example.other", ""); f != "" {
		t.Errorf("link to an app without one focuses %q", f)
	}
	if n, ok := nodeOf(p.screen(), "subs"); !ok || n.Subtitle != tr.T("%d in force", 4) || len(n.Actions) == 0 || n.Actions[0].ID != ui.ActionOpen {
		t.Errorf("main page: %+v\n%s", n, pageText(p.screen()))
	}
	if c := p.cancelScreen(p.state.Subscriptions[0]); c.ID != "cancel:t1" || !strings.Contains(pageText(c), day(day2)) {
		t.Errorf("cancel page:\n%s", pageText(c))
	}
	if c := p.cancelScreen(p.state.Subscriptions[2]); !strings.Contains(pageText(c), tr.T("Its period is over and its renewal failed: cancelled, it ends now.")) {
		t.Errorf("cancel in grace:\n%s", pageText(c))
	}
	p.state = ui.StoreState{}
	if _, ok := nodeOf(p.screen(), "subs"); ok {
		t.Error("a way to the page without subscriptions")
	}
	if !strings.Contains(pageText(p.subsScreen("")), tr.T("No subscriptions")) {
		t.Errorf("empty page:\n%s", pageText(p.subsScreen("")))
	}
}

// A subscription whose price goes up has a line under it: the new price
// per period from when, the old until then, and Cancel while it renews,
// which cancels that subscription; a link to it focuses the line. One
// cancelled keeps the line without Cancel; one ended has none.
func TestPriceRiseLine(t *testing.T) {
	const day1, day2, day3 = 1_800_000_000, 1_802_592_000, 1_805_184_000
	rise := &ui.StoreRise{Old: 1500, New: 1800, OldPeriodDays: 30, NewPeriodDays: 30, From: day3, At: day1}
	p := &page{downloads: t.TempDir(), loaded: true, catalog: []entry{{ID: "com.example.gems", Name: "Gems", Version: "1.0"}}}
	p.state = ui.StoreState{Subscriptions: []ui.StoreSubscription{
		{App: "com.example.gems", Product: "vip", Title: "VIP", Original: "t1", Transaction: "t3", Price: 1500, PeriodDays: 30, Expires: day2, Renews: true, Rise: rise},
		{App: "com.example.gems", Product: "gold", Title: "Gold", Original: "t2", Transaction: "t2", Price: 1500, PeriodDays: 30, Expires: day2, Cancelled: day1, Rise: rise},
		{App: "com.example.gems", Product: "old", Title: "Old", Original: "t6", Transaction: "t6", Price: 1500, PeriodDays: 30, Expires: day1, Ended: day1, Rise: rise},
		{App: "com.example.gems", Product: "plain", Title: "Plain", Original: "t7", Transaction: "t7", Price: 1500, PeriodDays: 30, Expires: day2, Renews: true},
	}}
	s := p.subsScreen("")
	ids := ""
	for _, n := range s.Body {
		if n.ID != "" {
			ids += n.ID + " "
		}
	}
	if ids != "sub:t1 price:t1 sub:t2 price:t2 sub:t6 sub:t7 " {
		t.Fatalf("rows: %s\n%s", ids, pageText(s))
	}
	n, _ := nodeOf(s, "price:t1")
	if n.Title != tr.T("Price going up: %s every %d days from %s", "\u00a518.00", 30, day(day3)) ||
		n.Subtitle != tr.T("Now %s every %d days; cancel before %s to pay no more", "\u00a515.00", 30, day(day3)) ||
		len(n.Actions) != 1 || n.Actions[0].ID != "cancel" || !n.Wrap {
		t.Errorf("the line: %+v", n)
	}
	if sub, ok := p.subscription(subOf(n.ID)); !ok || sub.Original != "t1" || p.cancelScreen(sub).ID != "cancel:t1" {
		t.Errorf("Cancel on the line: %+v %v", sub, ok)
	}
	if n, _ := nodeOf(s, "price:t2"); n.Subtitle != tr.T("Now %s every %d days", "\u00a515.00", 30) || len(n.Actions) != 0 {
		t.Errorf("cancelled: %+v", n)
	}
	if f := p.subsFocus("com.example.gems", "vip"); f != "price:t1" {
		t.Errorf("link to vip focuses %q", f)
	}
	if f := p.subsFocus("com.example.gems", "old"); f != "sub:t6" {
		t.Errorf("link to one ended focuses %q", f)
	}
}
