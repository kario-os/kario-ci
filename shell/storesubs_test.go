package shell

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/ui"
)

// subReceipt is the store's receipt of the app's subscription vip, a period
// ending at expires (grace: until when a failed renewal leaves it in force,
// 0 for one the store does not renew).
func (r *openRig) subReceipt(t *testing.T, txn, original string, expires, grace int64) string {
	t.Helper()
	return r.sign(t, licence.FormatReceipt, licence.Receipt{Transaction: txn, Original: original, App: openApp, Product: "vip", Kind: licence.KindSubscription,
		Quantity: 1, User: "u1", Purchased: r.now.Unix(), Expires: expires, Grace: grace, Price: 300, Currency: licence.Currency, Environment: licence.Sandbox})
}

func vipStatus(txn string, expires int64) licence.Subscription {
	return licence.Subscription{Original: "t1", Transaction: txn, App: openApp, Product: "vip", Title: "VIP", Price: 300, Period: 30, Expires: expires,
		Renews: true, Grace: expires + 3*86400}
}

// The licence check (store.purchases) answers by the subscription's own
// dates without the network: in force through its period, and its grace
// when the store renews it, expired after; the phone's clock set back does
// not bring it back, the latest time the store signed counting. Where the
// last sync said it stands counts over the receipt: cancelled, it ends
// with its period; ended, then; a later period the phone holds counts on.
// Before, a subscription ended with its period whatever the store did.
func TestSubscriptionExpiresOffline(t *testing.T) {
	r := newOpenRig(t)
	st := r.c.buyState()
	st.Account = "alice@kario.test"
	end := r.now.Add(time.Hour).Unix()
	grace := end + 3*86400
	st.Receipts = []string{r.subReceipt(t, "t1", "t1", end, grace)}
	held := func(name string, at int64, want ...string) []ui.StorePurchase {
		t.Helper()
		r.c.clockSkew = time.Unix(at, 0).Sub(time.Now())
		got := r.c.purchasesOf(openApp)
		var txns []string
		for _, p := range got {
			txns = append(txns, p.Transaction)
		}
		if !slices.Equal(txns, want) {
			t.Fatalf("%s: %v, want %v", name, txns, want)
		}
		return got
	}
	if got := held("in its period", r.now.Unix(), "t1"); !got[0].Renews || got[0].Grace != grace || got[0].Expires != end {
		t.Fatalf("in its period: %+v", got[0])
	}
	held("its renewal late, offline", end+3600, "t1")
	held("past its grace, offline", grace)
	st.Floor = grace
	held("the clock set back after the store signed a later time", r.now.Unix())
	st.Floor = 0

	cancelled := vipStatus("t1", end)
	cancelled.Renews, cancelled.Grace, cancelled.Cancelled = false, 0, r.now.Unix()
	st.Subs = []licence.Subscription{cancelled}
	if got := held("cancelled, in its period", r.now.Unix(), "t1"); got[0].Renews || got[0].Grace != 0 {
		t.Fatalf("cancelled: %+v", got[0])
	}
	held("cancelled, past its period", end+3600)
	ended := vipStatus("t1", end)
	ended.Renews, ended.Grace, ended.Ended = false, 0, r.now.Unix()
	st.Subs = []licence.Subscription{ended}
	held("refunded in its period", r.now.Unix()+60)
	st.Receipts = append(st.Receipts, r.subReceipt(t, "t2", "t1", end+30*86400, grace+30*86400))
	held("a later period than the sync knew", r.now.Unix()+60, "t2")
	st.Subs = []licence.Subscription{vipStatus("t2", end+30*86400)}
	held("an earlier period ends with itself", end-60, "t1", "t2")
	held("an earlier period ends with itself", end+60, "t2")
}

// A sync that brings a subscription's renewal tells its app (store.update
// with the new transaction of the same original), as does one saying it
// ended (Status expired, no receipt), which is kept until the app takes
// note; neither twice, and none at the account's first sync.
func TestSubscriptionUpdatesAtSync(t *testing.T) {
	r := newOpenRig(t)
	startBuyer(r.c, r.app)
	end := r.now.Add(time.Hour).Unix()
	at := r.now
	sync := func(subs []licence.Subscription, rcs ...string) {
		t.Helper()
		at = at.Add(time.Minute)
		res := &licence.SyncResponse{Sync: r.sign(t, licence.FormatSync, licence.Sync{Account: "a1", Device: "dev1", Issued: at.Unix(), Subscriptions: subs}),
			Grant: r.grant(t, "a1", "dev1"), Receipts: rcs}
		if err := r.c.applySync("alice@kario.test", "dev1", "", res, nil); err != nil {
			t.Fatal(err)
		}
	}
	first := r.subReceipt(t, "t1", "t1", end, end+3*86400)
	sync([]licence.Subscription{vipStatus("t1", end)}, first)
	if got := updates(t, r.app); len(got) != 0 {
		t.Fatalf("at the first sync: %+v", got)
	}
	sync([]licence.Subscription{vipStatus("t1", end)}, first)
	second := r.subReceipt(t, "t2", "t1", end+30*86400, end+33*86400)
	sync([]licence.Subscription{vipStatus("t2", end+30*86400)}, second)
	got := updates(t, r.app)
	if len(got) != 1 || got[0].Transaction != "t2" || got[0].Original != "t1" || got[0].Receipt != second || !got[0].Renews || got[0].Status != "" {
		t.Fatalf("renewed: %+v", got)
	}
	sync([]licence.Subscription{vipStatus("t2", end+30*86400)}, second)
	if got := updates(t, r.app); len(got) != 0 {
		t.Fatalf("renewed, told twice: %+v", got)
	}
	ended := vipStatus("t2", end+30*86400)
	ended.Renews, ended.Grace, ended.Ended = false, 0, at.Unix()
	sync([]licence.Subscription{ended})
	got = updates(t, r.app)
	if len(got) != 1 || got[0].Status != ui.StoreExpired || got[0].Transaction != "t2" || got[0].Original != "t1" || got[0].Product != "vip" ||
		got[0].Expires != ended.Ended || got[0].Receipt != "" {
		t.Fatalf("ended: %+v", got)
	}
	sync([]licence.Subscription{ended})
	if got := updates(t, r.app); len(got) != 0 {
		t.Fatalf("ended, told twice in a run: %+v", got)
	}
	again := r.phone(r.c.cfg)
	startBuyer(again, again.apps[0])
	if got := updates(t, again.apps[0]); len(got) != 1 || got[0].Status != ui.StoreExpired {
		t.Fatalf("after a restart of the Shell: %+v", got)
	}
	var err error
	again.storeFinish(again.apps[0], "t2", func(_ any, e error) { err = e })
	if err != nil || len(again.buyState().Updates) != 0 {
		t.Fatalf("taken note of: %v, %+v", err, again.buyState().Updates)
	}
	if view := again.storeStateView(nil); len(view.Subscriptions) != 1 || view.Subscriptions[0].Ended != ended.Ended || view.Subscriptions[0].Title != "VIP" {
		t.Fatalf("the store app's view: %+v", view.Subscriptions)
	}
}

// store.manage opens the store app's Subscriptions page at the asking
// app's subscription, for the app on the screen only; without the store
// app it says so.
func TestStoreManageOpensSubscriptions(t *testing.T) {
	c := snapCore(t)
	running := func(id string, perms ...string) *App {
		a := &App{M: &Manifest{ID: id, Name: id, Permissions: perms}, running: true, ready: true, out: make(chan outbound, appOutQueue)}
		a.stack = []*View{newView(ui.Screen{ID: "main"})}
		c.apps = append(c.apps, a)
		return a
	}
	buyer := running(openApp, ui.PermPurchase)
	c.GoHome()
	manage := func(product string) error {
		var got error
		c.storeManage(buyer, product, func(_ any, err error) { got = err })
		return got
	}
	if err := manage("vip"); err == nil || err.Error() != tr.T("The Store app is not installed") {
		t.Fatalf("without the store app: %v", err)
	}
	store := running(appStore, ui.PermInstall)
	if err := manage("vip"); err == nil || err.Error() != tr.T("Only the app on the screen opens the Store") || c.fg == store {
		t.Fatalf("from the background: %v", err)
	}
	c.Launch(buyer, "")
	if err := manage("../vip"); err == nil {
		t.Fatal("a product that is no product")
	}
	if err := manage("vip"); err != nil || c.fg != store {
		t.Fatalf("opened: %v, in front %v", err, c.fg)
	}
	c.Launch(buyer, "")
	if err := manage(""); err != nil {
		t.Fatal(err)
	}
	if got := phoneOpened(store); !slices.Equal(got, []string{ui.StoreManageLink + openApp + "/vip", ui.StoreManageLink + openApp}) {
		t.Fatalf("the store app was opened with %q", got)
	}
}

// The purchase page says a subscription the store renews renews by
// itself until cancelled in the Store; in minor mode, or from a store that
// does not renew, it renews only when bought again.
func TestPurchasePromptRenews(t *testing.T) {
	it := buyItem{name: "Gems", developer: "Example", product: licence.Product{ID: "vip", Title: "VIP", Kind: licence.KindSubscription, Price: 300, Period: 30, Renews: true}, quantity: 1, renew: true}
	got, _ := purchasePrompt(it, "alice@kario.test")
	if !strings.Contains(got, tr.T("Every %d days, renewed by itself until you cancel it in the Store", 30)) {
		t.Errorf("renewing:\n%s", got)
	}
	it.renew = false
	if got, _ := purchasePrompt(it, "alice@kario.test"); !strings.Contains(got, tr.T("For %d days; it renews only when you buy it again", 30)) {
		t.Errorf("not renewing:\n%s", got)
	}
}

// syncSubs has c take the store's answer to a sync signed at at, saying
// where the account's subscriptions stand.
func (r *openRig) syncSubs(t *testing.T, c *Core, at time.Time, subs ...licence.Subscription) {
	t.Helper()
	res := &licence.SyncResponse{Sync: r.sign(t, licence.FormatSync, licence.Sync{Account: "a1", Device: "dev1", Issued: at.Unix(), Subscriptions: subs}),
		Grant: r.grant(t, "a1", "dev1")}
	if err := c.applySync("alice@kario.test", "dev1", "", res, nil); err != nil {
		t.Fatal(err)
	}
}

// remindingPhone gives c, a phone of openRig's (the one after a restart
// too), the Store app and the notification centre.
func remindingPhone(c *Core) *App {
	store := &App{M: &Manifest{ID: appStore, Name: "Store"}}
	c.apps = append(c.apps, store)
	c.sys = &App{system: true, M: &Manifest{ID: "system"}}
	c.sys.stack = []*View{newView(ui.Screen{ID: "sys.home"})}
	return store
}

// reminders are the Store's notices of renewals in the centre.
func reminders(c *Core) []*notif {
	var out []*notif
	for _, n := range c.notifs {
		if n.app != nil && n.app.M.ID == appStore && strings.HasPrefix(n.n.ID, renewNotif) {
			out = append(out, n)
		}
	}
	return out
}

// lookAt has the housekeeping look for renewals to remind of with c's
// clock at unix.
func lookAt(c *Core, unix int64) []*notif {
	c.clockSkew = time.Unix(unix, 0).Sub(time.Now())
	c.renewTick()
	return reminders(c)
}

// Five days before a subscription renews by itself (China's Measures for
// the Supervision of Online Transactions, article 18) the Shell reminds
// the user in the Store's name: what it is, the price, when, and how to
// stop it, from the last sync's dates without the network. Once a period:
// not again after another sync or a restart of the Shell, again for the
// next period. None for one cancelled, nor for a minor's, which the store
// does not renew; one cancelled since takes its reminder back. Before,
// nothing reminded.
func TestRenewalReminder(t *testing.T) {
	r := newOpenRig(t)
	store := remindingPhone(r.c)
	end := r.now.Add(6 * 24 * time.Hour).Unix()
	at := r.now
	sync := func(c *Core, subs ...licence.Subscription) {
		t.Helper()
		at = at.Add(time.Minute)
		r.syncSubs(t, c, at, subs...)
	}
	cancelled := licence.Subscription{Original: "t3", Transaction: "t3", App: openApp, Product: "pro", Title: "Pro", Price: 600, Period: 30, Expires: end,
		Cancelled: r.now.Unix()}
	minors := licence.Subscription{Original: "t5", Transaction: "t5", App: openApp, Product: "pass", Title: "Pass", Price: 100, Period: 30, Expires: end}
	sync(r.c, vipStatus("t1", end), cancelled, minors)
	if got := lookAt(r.c, r.now.Unix()); len(got) != 0 {
		t.Fatalf("six days before the renewal: %+v", got[0].n)
	}
	due := end - 5*86400
	got := lookAt(r.c, due)
	if len(got) != 1 || got[0].app != store || got[0].n.ID != renewNotif+"t1" || got[0].arg != ui.StoreManageLink+openApp+"/vip" {
		t.Fatalf("five days before, from the last sync: %d reminders %+v", len(got), got)
	}
	when := time.Unix(end, 0).In(r.c.zone())
	if want := tr.T("Subscription renews by itself on %s", when.Format("2006-01-02")+" "+r.c.clockText(when)); got[0].n.Title != want {
		t.Errorf("the reminder's title %q, want %q", got[0].n.Title, want)
	}
	want := tr.T("%s: %s for another %d days. To stop it, open this and cancel the renewal in the Store.", "Gems · VIP", "¥3.00", 30)
	if got[0].n.Body != want {
		t.Errorf("the reminder says %q, want %q", got[0].n.Body, want)
	}

	r.c.notifs = nil
	sync(r.c, vipStatus("t1", end), cancelled, minors)
	if got := lookAt(r.c, due+3600); len(got) != 0 {
		t.Fatalf("reminded again after another sync: %+v", got[0].n)
	}
	again := r.phone(r.c.cfg)
	remindingPhone(again)
	if got := lookAt(again, due+7200); len(got) != 0 {
		t.Fatalf("reminded again after a restart of the Shell: %+v", got[0].n)
	}

	next := end + 30*86400
	sync(again, vipStatus("t2", next))
	if got := reminders(again); len(got) != 0 {
		t.Fatalf("the next period synced, 35 days before its renewal: %+v", got[0].n)
	}
	if got := lookAt(again, next-5*86400+60); len(got) != 1 || got[0].n.ID != renewNotif+"t1" {
		t.Fatalf("five days before the next period's renewal: %d reminders", len(got))
	}
	if _, kept := again.buyState().Reminded["t1"]; kept {
		t.Error("the period that ended is still kept as reminded")
	}
	stopped := vipStatus("t2", next)
	stopped.Renews, stopped.Grace, stopped.Cancelled = false, 0, at.Unix()
	sync(again, stopped)
	if got := reminders(again); len(got) != 0 {
		t.Fatalf("cancelled on another phone, its reminder stays: %+v", got[0].n)
	}
}

// A subscription bought on this phone that renews by itself within five
// days (a 3-day period) was told so on the purchase page ("every 3 days,
// renewed by itself until you cancel it in the Store"), which is that
// renewal's reminder: the period gets no notice. The next period, which
// the store renewed by itself, does.
func TestRenewalRemindedAtPurchase(t *testing.T) {
	r := newOpenRig(t)
	remindingPhone(r.c)
	end := r.now.Add(3 * 24 * time.Hour).Unix()
	o := &licence.Order{ID: "o1", Status: licence.OrderPaid, App: openApp, Product: "vip", Price: 300, Receipt: r.subReceipt(t, "t1", "t1", end, end+3*86400),
		Grant: r.grant(t, "a1", "dev1")}
	want := buyOrder{ID: "o1", Device: "dev1", App: openApp, Product: "vip", Kind: licence.KindSubscription, Price: 300, Ordered: r.now.Unix()}
	if err := r.c.keepOrder(want, o); err != nil {
		t.Fatal(err)
	}
	short := func(txn string, expires int64) licence.Subscription {
		s := vipStatus(txn, expires)
		s.Period = 3
		return s
	}
	r.syncSubs(t, r.c, r.now.Add(time.Minute), short("t1", end))
	if got := lookAt(r.c, r.now.Unix()+120); len(got) != 0 {
		t.Fatalf("bought on this phone 3 days before its renewal: %+v", got[0].n)
	}
	r.syncSubs(t, r.c, time.Unix(end+60, 0), short("t2", end+3*86400))
	if got := lookAt(r.c, end+120); len(got) != 1 {
		t.Fatalf("its renewal's period, 3 days before the next: %d reminders", len(got))
	}
}

// The reminder opens the Store's Subscriptions page at the subscription:
// the link store.manage opens it with.
func TestRenewalReminderOpensStore(t *testing.T) {
	c := snapCore(t)
	store := &App{M: &Manifest{ID: appStore, Name: "Store", Permissions: []string{ui.PermInstall}}, running: true, ready: true, out: make(chan outbound, appOutQueue)}
	store.stack = []*View{newView(ui.Screen{ID: "main"})}
	c.apps = append(c.apps, store)
	c.accounts.loaded = true
	c.accounts.file.Accounts = []*accountRecord{{ID: "a1", Kind: ui.AccountKario, User: "alice@kario.test"}}
	st := c.buyState()
	st.Account, st.Subs = "alice@kario.test", []licence.Subscription{vipStatus("t1", c.now().Add(4*24*time.Hour).Unix())}
	c.GoHome()
	c.renewTick()
	got := reminders(c)
	if len(got) != 1 {
		t.Fatalf("%d reminders", len(got))
	}
	c.openSystem("sys.notifs")
	c.sys.top().focus = fmt.Sprintf("n:%d", slices.Index(c.notifs, got[0]))
	c.Key(Named(KeyEnter))
	if opened := phoneOpened(store); !slices.Equal(opened, []string{ui.StoreManageLink + openApp + "/vip"}) || c.fg != store {
		t.Fatalf("the Store was opened with %q, in front %v", opened, c.fg)
	}
}
