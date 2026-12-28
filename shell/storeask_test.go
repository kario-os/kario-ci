package shell

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/family"
	"github.com/kario-os/kario/family/familytest"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/ui"
)

// In minor mode a purchase is asked of a parent: the system's page asks
// the child whether to ask, no PIN screen comes first, nothing is ordered
// and store.buy answers pending. Before, the parental PIN came first and
// the purchase was paid on the spot.
func TestMinorBuyAnswersPendingWithoutAPIN(t *testing.T) {
	r := newPushRig(t)
	c := r.c
	var orders atomic.Int32
	r.routes = map[string]http.HandlerFunc{
		"GET /v1/store/products": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode([]licence.Product{{App: pushRigApp, ID: "gems", Kind: licence.KindConsumable, Title: "100 gems", Price: 600}})
		},
		"POST /v1/store/orders": func(w http.ResponseWriter, _ *http.Request) {
			orders.Add(1)
			w.WriteHeader(http.StatusTeapot)
		},
	}
	c.parental.p = &minorPolicy{On: true, Apps: []string{pushRigApp}}
	var got any
	var gerr error
	answered := false
	c.storeCap(r.app, ui.Msg{Cap: ui.CapStoreBuy, Args: json.RawMessage(`{"product":"gems"}`)}, func(v any, err error) { got, gerr, answered = v, err, true })
	r.pump("the page asking a parent", func() bool {
		_, asking := overlayOf[*confirmOverlay](c)
		_, pin := overlayOf[*parentPadOverlay](c)
		return asking || pin || answered
	})
	if _, ok := overlayOf[*parentPadOverlay](c); ok {
		t.Fatal("the parental PIN before the child asked")
	}
	o, ok := overlayOf[*confirmOverlay](c)
	if !ok {
		t.Fatalf("no page asking a parent: %+v %v", got, gerr)
	}
	o.key(c, Named(KeyEnter))
	r.pump("store.buy's answer", func() bool { return answered })
	p, _ := got.(ui.StorePurchase)
	if gerr != nil || p.Status != ui.StorePending || p.Order == "" || p.Product != "gems" || p.Receipt != "" || orders.Load() != 0 {
		t.Fatalf("answered %+v %v, %d orders", got, gerr, orders.Load())
	}
	if _, ok := overlayOf[*authOverlay](c); ok {
		t.Fatal("the purchase page before a parent approved")
	}
}

// askRig is a pushRig in minor mode with the parental PIN 1357, the app
// licensed at a sync, whose store sells the app 100 gems at ¥6 and
// answers each order paid at once (order oN, transaction tN); orders
// counts them.
type askRig struct {
	*pushRig
	orders atomic.Int32
}

func newAskRig(t *testing.T) *askRig {
	t.Helper()
	r := &askRig{pushRig: newPushRig(t)}
	if res, err := r.ks.SetParentPIN("", "1357"); err != nil || !res.OK {
		t.Fatalf("the parental PIN: %+v %v", res, err)
	}
	r.c.parental.p = &minorPolicy{On: true, Apps: []string{pushRigApp}}
	r.lics = []string{r.licence("l1", r.now)}
	r.routes = map[string]http.HandlerFunc{
		"GET /v1/store/products": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode([]licence.Product{{App: pushRigApp, ID: "gems", Kind: licence.KindConsumable, Title: "100 gems", Price: 600}})
		},
		"POST /v1/store/orders": func(w http.ResponseWriter, _ *http.Request) {
			n := r.orders.Add(1)
			_ = json.NewEncoder(w).Encode(r.paidOrder(fmt.Sprintf("o%d", n), fmt.Sprintf("t%d", n)))
		},
		"POST /v1/store/finish": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) },
	}
	return r
}

func (r *askRig) paidOrder(id, txn string) licence.Order {
	at := r.now
	return licence.Order{ID: id, Status: licence.OrderPaid, App: pushRigApp, Product: "gems", Price: 600,
		Grant: r.signAt(licence.FormatDevice, licence.Device{Account: "a1", Device: r.device, DeviceKey: "k", Issued: at.Unix(),
			Until: at.Unix() + licence.GrantDays*86400}, at),
		Receipt: r.signAt(licence.FormatReceipt, licence.Receipt{Transaction: txn, Original: txn, App: pushRigApp, Product: "gems",
			Kind: licence.KindConsumable, Quantity: 1, User: "u1", Purchased: at.Unix(), Price: 600, Currency: licence.Currency,
			Environment: licence.Sandbox}, at)}
}

// buy has the app buy gems: ask, the child asks a parent on the page
// that comes; else the purchase page comes and the payment PIN is typed.
func (r *askRig) buy(ask bool) (ui.StorePurchase, error) {
	r.t.Helper()
	c := r.c
	var got any
	var gerr error
	answered := false
	c.storeCap(r.app, ui.Msg{Cap: ui.CapStoreBuy, Args: json.RawMessage(`{"product":"gems"}`)}, func(v any, err error) { got, gerr, answered = v, err, true })
	r.pump("the purchase", func() bool {
		_, asking := overlayOf[*confirmOverlay](c)
		_, paying := overlayOf[*authOverlay](c)
		return asking || paying || answered
	})
	if o, ok := overlayOf[*confirmOverlay](c); ok {
		if !ask {
			r.t.Fatal("a parent asked, within the monthly limit")
		}
		o.key(c, Named(KeyEnter))
	} else if o, ok := overlayOf[*authOverlay](c); ok {
		if ask {
			r.t.Fatal("the purchase page, not the page asking a parent")
		}
		o.submit(keystore.DefaultPIN)
	}
	r.pump("store.buy's answer", func() bool { return answered })
	p, _ := got.(ui.StorePurchase)
	return p, gerr
}

// answer is a parent's answer from Settings to the request id: the
// parental PIN, and for an approval the payment PIN on the purchase page.
func (r *askRig) answer(id string, approve bool) error {
	r.t.Helper()
	c := r.c
	v := 0.0
	if approve {
		v = 1
	}
	done := false
	var err error
	c.minorSetting(ui.SettingArgs{Key: ui.SettingPurchaseAsk, Value: v, Text: id}, func(e error) { err, done = e, true })
	r.pump("the parental PIN screen", func() bool { _, ok := overlayOf[*parentPadOverlay](c); return ok || done })
	if done {
		return err
	}
	enterPIN(r.locTest, "1357")
	if approve {
		r.pump("the purchase page", func() bool { _, ok := overlayOf[*authOverlay](c); return ok || done })
		if o, ok := overlayOf[*authOverlay](c); ok {
			o.submit(keystore.DefaultPIN)
		}
	}
	r.pump("the answer", func() bool { return done })
	return err
}

func askNotified(c *Core, id string) bool {
	return slices.ContainsFunc(c.notifs, func(n *notif) bool {
		return n.app != nil && n.app.M.ID == healthApp && n.n.ID == askNotifID(id) && n.arg == "minor"
	})
}

// A minor's purchase waits for a parent: pending at once, kept across a
// restart, in the store app's open orders, with a notice in Settings'
// name; asked again, the same request. Approving takes the parental PIN
// (a wrong one does nothing), then the purchase page: Back there buys
// nothing and the request waits; the payment PIN pays it as any purchase
// is paid, and the app hears of it as store.update with the request's
// order; the request and its notice go, and the day's spending counts it.
func TestMinorPurchasePaysOnlyAfterTheParentsPIN(t *testing.T) {
	r := newAskRig(t)
	c := r.c
	p, err := r.buy(true)
	id := p.Order
	if err != nil || p.Status != ui.StorePending || p.Reason != ui.StoreReasonParent || !strings.HasPrefix(id, askPrefix) || r.orders.Load() != 0 {
		t.Fatalf("asked: %+v %v, %d orders", p, err, r.orders.Load())
	}
	if !askNotified(c, id) {
		t.Error("no notice for the parent")
	}
	if v := c.storeStateView(nil); len(v.Open) != 1 || v.Open[0].Order != id || v.Open[0].Reason != ui.StoreReasonParent ||
		v.Open[0].Title != "Paid · 100 gems" || v.Open[0].Price != 600 {
		t.Errorf("the store app's open orders: %+v", v.Open)
	}
	again := &Core{cfg: c.cfg, log: c.log}
	if asks := again.minor().Asks; len(asks) != 1 || asks[0].ID != id || asks[0].Product.Price != 600 || asks[0].Account != "lei@kario.test" {
		t.Errorf("not kept: %+v", asks)
	}
	if p, err := r.buy(true); err != nil || p.Order != id || len(c.minor().Asks) != 1 {
		t.Errorf("asked twice: %+v %v", p, err)
	}

	done := false
	var aerr error
	c.minorSetting(ui.SettingArgs{Key: ui.SettingPurchaseAsk, Value: 1, Text: id}, func(e error) { aerr, done = e, true })
	r.pump("the parental PIN screen", func() bool { _, ok := overlayOf[*parentPadOverlay](c); return ok })
	if o := enterPIN(r.locTest, "2468"); !o.bad {
		t.Fatal("a wrong PIN taken")
	}
	if _, ok := overlayOf[*authOverlay](c); ok || r.orders.Load() != 0 {
		t.Fatal("the purchase page after a wrong PIN")
	}
	enterPIN(r.locTest, "1357")
	r.pump("the purchase page", func() bool { _, ok := overlayOf[*authOverlay](c); return ok })
	o, _ := overlayOf[*authOverlay](c)
	o.key(c, Named(KeyEsc))
	r.pump("the answer", func() bool { return done })
	if !ui.Cancelled(aerr) || len(c.minor().Asks) != 1 || r.orders.Load() != 0 || !askNotified(c, id) {
		t.Fatalf("Back on the purchase page: %v, %d asks, %d orders", aerr, len(c.minor().Asks), r.orders.Load())
	}

	if err := r.answer(id, true); err != nil {
		t.Fatalf("approved: %v", err)
	}
	got := updates(t, r.app)
	if len(got) != 1 || got[0].Transaction != "t1" || got[0].Order != id || got[0].Receipt == "" || got[0].Status != "" || got[0].Product != "gems" {
		t.Fatalf("the app heard %+v", got)
	}
	if len(c.minor().Asks) != 0 || askNotified(c, id) || r.orders.Load() != 1 || c.buyState().Spent[c.buyDay()] != 600 {
		t.Fatalf("paid: %d asks, notice %v, %d orders, spent %v", len(c.minor().Asks), askNotified(c, id), r.orders.Load(), c.buyState().Spent)
	}
	if v := c.storeStateView(nil); len(v.Open) != 0 {
		t.Errorf("still open: %+v", v.Open)
	}
	finished := false
	var ferr error
	c.storeFinish(r.app, "t1", func(_ any, e error) { ferr, finished = e, true })
	r.pump("the finish", func() bool { return finished })
	if ferr != nil || len(c.buyState().Updates) != 0 {
		t.Errorf("finished: %v, %d updates", ferr, len(c.buyState().Updates))
	}
}

// A parent's decline ends the request unpaid: the app hears store.update
// declined with the request's order and no transaction, kept across a
// sync until the app finishes it by that order; the store app shows it
// lapsed, the notice goes, nothing was ordered, and the request answers
// no more. Turning minor mode off declines the requests waiting.
func TestMinorPurchaseDeclined(t *testing.T) {
	r := newAskRig(t)
	c := r.c
	p, _ := r.buy(true)
	id := p.Order
	if err := r.answer(id, false); err != nil {
		t.Fatalf("declined: %v", err)
	}
	want := ui.StorePurchase{Product: "gems", Kind: licence.KindConsumable, Quantity: 1, Status: ui.StoreDeclined, Order: id, Reason: ui.StoreReasonParent}
	if got := updates(t, r.app); len(got) != 1 || got[0] != want {
		t.Fatalf("the app heard %+v, want %+v", got, want)
	}
	if len(c.minor().Asks) != 0 || askNotified(c, id) || r.orders.Load() != 0 {
		t.Fatalf("declined: %d asks, notice %v, %d orders", len(c.minor().Asks), askNotified(c, id), r.orders.Load())
	}
	v := c.storeStateView(nil)
	if len(v.Open) != 0 || len(v.Lapsed) != 1 || v.Lapsed[0].Order != id || v.Lapsed[0].Status != ui.StoreDeclined || v.Lapsed[0].Reason != ui.StoreReasonParent {
		t.Fatalf("the store app: open %+v, lapsed %+v", v.Open, v.Lapsed)
	}
	r.sync()
	if n := len(c.buyState().Updates); n != 1 {
		t.Fatalf("%d updates after a sync", n)
	}
	var ferr error
	c.storeFinish(r.app, id, func(_ any, e error) { ferr = e })
	if ferr != nil || len(c.buyState().Updates) != 0 {
		t.Fatalf("finished by the order: %v, %d updates", ferr, len(c.buyState().Updates))
	}
	if err := r.answer(id, true); err == nil || err.Error() != tr.T("This purchase request has ended") {
		t.Fatalf("approving it after: %v", err)
	}

	p, _ = r.buy(true)
	c.setMinor(false)
	if got := updates(t, r.app); len(got) != 1 || got[0].Status != ui.StoreDeclined || got[0].Order != p.Order {
		t.Fatalf("minor mode off: the app heard %+v", got)
	}
	if askNotified(c, p.Order) {
		t.Error("the notice stayed after minor mode went off")
	}
}

// 72 hours without an answer end the request: not a minute before; the
// core's tick ends it, the notice goes, the store app shows it lapsed,
// and the app, not running then, hears store.update expired as it starts.
func TestMinorPurchaseExpires(t *testing.T) {
	r := newAskRig(t)
	c := r.c
	p, _ := r.buy(true)
	id := p.Order
	r.app.running = false
	c.clockSkew += askFor - time.Minute
	c.screenTimeTick()
	if len(c.minor().Asks) != 1 || !askNotified(c, id) {
		t.Fatal("ended before its time")
	}
	c.clockSkew += 2 * time.Minute
	c.screenTimeTick()
	if len(c.minor().Asks) != 0 || askNotified(c, id) {
		t.Fatalf("not ended after %v: %+v", askFor, c.minor().Asks)
	}
	if v := c.storeStateView(nil); len(v.Open) != 0 || len(v.Lapsed) != 1 || v.Lapsed[0].Status != ui.StoreExpired || v.Lapsed[0].Reason != ui.StoreReasonParent {
		t.Fatalf("the store app: open %+v, lapsed %+v", v.Open, v.Lapsed)
	}
	if got := updates(t, r.app); len(got) != 0 {
		t.Fatalf("an app not running heard %+v", got)
	}
	r.app.M.Permissions = []string{ui.PermPurchase}
	startBuyer(c, r.app)
	want := ui.StorePurchase{Product: "gems", Kind: licence.KindConsumable, Quantity: 1, Status: ui.StoreExpired, Order: id, Reason: ui.StoreReasonParent}
	if got := updates(t, r.app); len(got) != 1 || got[0] != want {
		t.Fatalf("at its start: %+v, want %+v", got, want)
	}
}

// A parent's monthly limit (with the PIN, one of the limits offered, kept
// in minor.json) lets purchases that keep the month within it go to the
// purchase page without asking; past it they ask. Spending of another
// month does not count; no limit, every purchase asks.
func TestMinorMonthLimit(t *testing.T) {
	r := newAskRig(t)
	c := r.c
	set := func(fen float64) error {
		t.Helper()
		done := false
		var err error
		c.minorSetting(ui.SettingArgs{Key: ui.SettingMinorMonthLimit, Value: fen}, func(e error) { err, done = e, true })
		if !done {
			enterPIN(r.locTest, "1357")
		}
		r.pump("the limit", func() bool { return done })
		return err
	}
	if err := set(1234); err == nil || c.minor().MonthLimit != 0 {
		t.Fatalf("a limit not offered: %v", err)
	}
	if c.monthFree(600) {
		t.Fatal("no limit, a purchase free")
	}
	if err := set(1000); err != nil || c.minor().MonthLimit != 1000 {
		t.Fatalf("set: %v, %d", err, c.minor().MonthLimit)
	}
	if again := (&Core{cfg: c.cfg, log: c.log}); again.minor().MonthLimit != 1000 {
		t.Error("the limit not kept")
	}
	p, err := r.buy(false)
	if err != nil || p.Transaction != "t1" || p.Status != "" || len(c.minor().Asks) != 0 || c.monthSpent() != 600 {
		t.Fatalf("within the limit: %+v %v, %d asks, %d spent", p, err, len(c.minor().Asks), c.monthSpent())
	}
	p, err = r.buy(true)
	if err != nil || p.Status != ui.StorePending || p.Reason != ui.StoreReasonParent || r.orders.Load() != 1 {
		t.Fatalf("past the limit: %+v %v, %d orders", p, err, r.orders.Load())
	}
	c.buyState().Spent = map[string]int64{"1999-01-01": 900}
	if !c.monthFree(600) || c.monthFree(1001) {
		t.Error("another month's spending counted")
	}
	if err := set(0); err != nil || c.monthFree(600) {
		t.Fatalf("no limit again: %v", err)
	}
}

const remoteParent = "mum@kario.test"

// remoteAskRig is an askRig linked to remoteParent's account on an
// account server in memory (srv; id the phone there), as Settings ›
// Minor mode › Remote management links it. forged, when set, is the
// answer the phone gets for each answered purchase request in place of
// the server's; fetches counts its fetches of the answers.
type remoteAskRig struct {
	*askRig
	srv     *familytest.Server
	id      string
	forged  atomic.Pointer[family.SignedPurchase]
	fetches atomic.Int32
}

func newRemoteAskRig(t *testing.T) *remoteAskRig {
	t.Helper()
	r := &remoteAskRig{askRig: newAskRig(t), srv: familytest.New()}
	c := r.c
	jobsWritten(t, c)
	off := c.clockSkew
	r.srv.Now = func() time.Time { return time.Now().Add(off) }
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/family/device/purchases" {
			r.srv.ServeHTTP(w, req)
			return
		}
		r.fetches.Add(1)
		rec := httptest.NewRecorder()
		r.srv.ServeHTTP(rec, req)
		var list []family.PurchaseState
		_ = json.Unmarshal(rec.Body.Bytes(), &list)
		if f := r.forged.Load(); f != nil {
			for i := range list {
				if list[i].Answer != nil {
					list[i].Answer = f
				}
			}
		}
		w.Header().Set("Date", rec.Header().Get("Date"))
		w.WriteHeader(rec.Code)
		_ = json.NewEncoder(w).Encode(list)
	}))
	t.Cleanup(ts.Close)
	key := filepath.Join(t.TempDir(), "family.pub")
	if err := os.WriteFile(key, []byte(base64.StdEncoding.EncodeToString(r.srv.Pub)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.cfg.AccountURL, c.cfg.FamilyKey = ts.URL, key
	ctx := context.Background()
	cl := &family.Client{Server: ts.URL}
	p, err := cl.Pair(ctx, family.Pair{})
	if err != nil {
		t.Fatal(err)
	}
	if r.id, err = r.srv.Claim(p.Code, remoteParent); err != nil {
		t.Fatal(err)
	}
	if err := cl.Confirm(ctx, true); err != nil {
		t.Fatal(err)
	}
	sealed, err := r.ks.SealSecret("family:"+p.Device, []byte(p.Token))
	if err != nil {
		t.Fatal(err)
	}
	c.family().file.Bound = &familyRecord{Server: ts.URL, Device: p.Device, Sealed: sealed, Parent: remoteParent, Since: c.now().Unix()}
	c.saveFamily()
	return r
}

// check has the phone look at the account server now, as a push or its
// job make it, and waits for the answer.
func (r *remoteAskRig) check() {
	r.t.Helper()
	f := r.c.family()
	f.due = r.c.now()
	r.c.familyTick()
	r.pump("the account server", func() bool { return !f.busy })
}

// purchase is the request id as the parent's page has it.
func (r *remoteAskRig) purchase(id string) familytest.PurchaseRequest {
	r.t.Helper()
	qs, err := r.srv.Purchases(r.id)
	if i := slices.IndexFunc(qs, func(q familytest.PurchaseRequest) bool { return q.ID == id }); err == nil && i >= 0 {
		return qs[i]
	}
	r.t.Fatalf("not on the parent's page: %s (%+v %v)", id, qs, err)
	return familytest.PurchaseRequest{}
}

func noticeOf(c *Core, id string) (ui.Notification, bool) {
	i := slices.IndexFunc(c.notifs, func(n *notif) bool {
		return n.app != nil && n.app.M.ID == healthApp && n.n.ID == id && n.arg == "minor"
	})
	if i < 0 {
		return ui.Notification{}, false
	}
	return c.notifs[i].n, true
}

// With a parent's account linked, a minor's purchase request goes to the
// parent's page as well: the page asking says the parent can answer from
// their phone, asking makes a check due, and the check sends the
// purchase, its price and the account masked. The parent approves it
// there; the push only says an answer exists, and the phone fetches and
// checks it: the request's notice says so and Settings offers to pay.
// A decline on the phone is then refused, saying the parent approved.
// Paying takes no parental PIN: the purchase page and the payment PIN, as
// after an approval on the phone; the app hears of the purchase and the
// page hears it bought, taking no other answer. Before, the request never
// left the phone, and paying took the parental PIN.
func TestRemotePurchaseApprovalPaysWithoutTheParentalPIN(t *testing.T) {
	r := newRemoteAskRig(t)
	c := r.c
	f := c.family()
	f.due = c.now().Add(time.Hour)
	var got any
	var gerr error
	answered := false
	c.storeCap(r.app, ui.Msg{Cap: ui.CapStoreBuy, Args: json.RawMessage(`{"product":"gems"}`)}, func(v any, err error) { got, gerr, answered = v, err, true })
	r.pump("the page asking a parent", func() bool { _, ok := overlayOf[*confirmOverlay](c); return ok || answered })
	o, ok := overlayOf[*confirmOverlay](c)
	if !ok {
		t.Fatalf("no page asking a parent: %+v %v", got, gerr)
	}
	if want := tr.T("%s approves or declines it from their phone, or a parent on this phone with the parental PIN, from the notice or in Settings › Minor mode › Purchase requests. Unanswered, it ends after %d hours.",
		remoteParent, int(askFor/time.Hour)); !strings.Contains(o.text, want) {
		t.Errorf("the page asking: %q", o.text)
	}
	o.key(c, Named(KeyEnter))
	r.pump("store.buy's answer", func() bool { return answered })
	p, _ := got.(ui.StorePurchase)
	id := p.Order
	if gerr != nil || p.Status != ui.StorePending || !strings.HasPrefix(id, askPrefix) {
		t.Fatalf("asked: %+v %v", got, gerr)
	}
	if f.due.After(c.now()) {
		t.Error("asking made no check due")
	}
	r.check()
	if q := r.purchase(id); q.App != pushRigApp || q.Name != "Paid" || q.Product != "gems" || q.Title != "100 gems" || q.Quantity != 1 ||
		q.Price != 600 || q.Account != "le***@kario.test" || q.State != family.PurchasePending {
		t.Fatalf("the parent's page: %+v", q)
	}
	if v := c.asksView(); len(v) != 1 || v[0]["remote"] != remoteParent {
		t.Errorf("Settings: %+v", v)
	}

	if err := r.srv.AnswerPurchase(r.id, id, true); err != nil {
		t.Fatal(err)
	}
	f.due = c.now().Add(time.Hour)
	c.familyPush(push.Message{App: family.PushApp, Data: `{"t":"` + family.PushPurchase + `","id":"` + id + `"}`})
	if f.due.After(c.now()) {
		t.Fatal("the push made no check due")
	}
	r.check()
	if v := c.asksView(); len(v) != 1 || v[0]["approved"] != remoteParent {
		t.Fatalf("approved from the parent's phone: %+v (%s)", v, c.familyView().Error)
	}
	if n, ok := noticeOf(c, askNotifID(id)); !ok || n.Title != tr.T("A parent approved a purchase") || !strings.Contains(n.Body, remoteParent) {
		t.Errorf("the request's notice: %+v", n)
	}

	declined := false
	var derr error
	c.minorSetting(ui.SettingArgs{Key: ui.SettingPurchaseAsk, Value: 0, Text: id}, func(e error) { derr, declined = e, true })
	if _, pin := overlayOf[*parentPadOverlay](c); pin || !declined || derr == nil ||
		derr.Error() != tr.T("%s approved it from their phone already; only paying for it is left", remoteParent) {
		t.Fatalf("declined on the phone after the parent approved: %v (the PIN screen: %v)", derr, pin)
	}

	done := false
	var aerr error
	c.minorSetting(ui.SettingArgs{Key: ui.SettingPurchaseAsk, Value: 1, Text: id}, func(e error) { aerr, done = e, true })
	r.pump("the purchase page", func() bool {
		_, pin := overlayOf[*parentPadOverlay](c)
		_, page := overlayOf[*authOverlay](c)
		return pin || page || done
	})
	if _, pin := overlayOf[*parentPadOverlay](c); pin {
		t.Fatal("the parental PIN after the parent approved from their phone")
	}
	page, ok := overlayOf[*authOverlay](c)
	if !ok {
		t.Fatalf("no purchase page: %v", aerr)
	}
	page.submit(keystore.DefaultPIN)
	r.pump("the answer", func() bool { return done })
	ups := updates(t, r.app)
	if aerr != nil || r.orders.Load() != 1 || len(ups) != 1 || ups[0].Transaction != "t1" || ups[0].Order != id {
		t.Fatalf("paid: %v, %d orders, the app heard %+v", aerr, r.orders.Load(), ups)
	}
	if len(c.minor().Asks) != 0 || askNotified(c, id) || c.buyState().Spent[c.buyDay()] != 600 {
		t.Fatalf("after paying: %+v, notice %v", c.minor().Asks, askNotified(c, id))
	}
	r.check()
	if q := r.purchase(id); q.Done != family.PurchaseBought {
		t.Fatalf("the parent's page after paying: %+v", q)
	}
	if err := r.srv.AnswerPurchase(r.id, id, false); err == nil {
		t.Error("answered again from the page")
	}
}

// Declined from the parent's phone, a request ends as a decline on the
// phone does: the app hears declined with the request's order, the store
// app shows it lapsed, and a notice says who declined. Answered on the
// phone then, it says the parent declined it already; the page hears it
// ended. Before, the request went on waiting for a parent on the phone.
func TestRemotePurchaseDeclined(t *testing.T) {
	r := newRemoteAskRig(t)
	c := r.c
	p, _ := r.buy(true)
	id := p.Order
	r.check()
	if err := r.srv.AnswerPurchase(r.id, id, false); err != nil {
		t.Fatal(err)
	}
	r.check()
	want := ui.StorePurchase{Product: "gems", Kind: licence.KindConsumable, Quantity: 1, Status: ui.StoreDeclined, Order: id, Reason: ui.StoreReasonParent}
	if got := updates(t, r.app); len(got) != 1 || got[0] != want {
		t.Fatalf("the app heard %+v, want %+v (%s)", got, want, c.familyView().Error)
	}
	if len(c.minor().Asks) != 0 || askNotified(c, id) || r.orders.Load() != 0 {
		t.Fatalf("declined: %+v, notice %v, %d orders", c.minor().Asks, askNotified(c, id), r.orders.Load())
	}
	if v := c.storeStateView(nil); len(v.Open) != 0 || len(v.Lapsed) != 1 || v.Lapsed[0].Order != id || v.Lapsed[0].Status != ui.StoreDeclined ||
		v.Lapsed[0].Reason != ui.StoreReasonParent {
		t.Fatalf("the store app: open %+v, lapsed %+v", v.Open, v.Lapsed)
	}
	if n, ok := noticeOf(c, "family-purchase"); !ok || !strings.Contains(n.Body, remoteParent) {
		t.Errorf("no notice of the decline: %+v", n)
	}
	if err := r.answer(id, true); err == nil || err.Error() != tr.T("%s declined it from their phone already", remoteParent) {
		t.Fatalf("approved on the phone after the parent declined: %v", err)
	}
	r.check()
	if q := r.purchase(id); q.Done != family.PurchaseDeclined {
		t.Fatalf("the parent's page: %+v", q)
	}
}

// Answered on the phone first, a request ends on the parent's page too:
// the phone tells the server how it ended, and the parent's answer from
// the page is refused, saying it ended on the phone. A decline and a
// purchase alike; a request made before the phone was linked goes to the
// page once it is.
func TestPurchaseAnsweredOnThePhoneFirst(t *testing.T) {
	r := newRemoteAskRig(t)
	bound := r.c.family().file.Bound
	r.c.family().file.Bound = nil
	p, _ := r.buy(true)
	r.c.family().file.Bound = bound
	for _, approve := range []bool{false, true} {
		id := p.Order
		r.check()
		if q := r.purchase(id); q.State != family.PurchasePending {
			t.Fatalf("on the parent's page: %+v", q)
		}
		if err := r.answer(id, approve); err != nil {
			t.Fatalf("answered on the phone: %v", err)
		}
		r.check()
		want := map[bool]string{false: family.PurchaseDeclined, true: family.PurchaseBought}[approve]
		if q := r.purchase(id); q.Done != want {
			t.Fatalf("the parent's page: %+v, want %s", q, want)
		}
		if err := r.srv.AnswerPurchase(r.id, id, !approve); !errors.Is(err, familytest.ErrEnded) || !strings.Contains(err.Error(), want) {
			t.Fatalf("answered from the page after the phone: %v", err)
		}
		updates(t, r.app)
		p, _ = r.buy(true)
	}
}

// An answer from the parent's page counts only as the server signed it,
// for this phone and the request as sent: one under another key, for
// another phone, price or request, or expired is refused, said in Remote
// management, and not fetched again; the request waits for a parent on
// the phone, who declines it there with the PIN.
func TestRemotePurchaseBadAnswersRefused(t *testing.T) {
	r := newRemoteAskRig(t)
	c := r.c
	_, another, _ := ed25519.GenerateKey(rand.Reader)
	for name, x := range map[string]struct {
		key    ed25519.PrivateKey
		change func(*family.PurchaseAnswer)
	}{
		"another key":     {another, func(*family.PurchaseAnswer) {}},
		"another phone":   {r.srv.Key, func(a *family.PurchaseAnswer) { a.Device = "fd-another" }},
		"another price":   {r.srv.Key, func(a *family.PurchaseAnswer) { a.Price = 6 }},
		"another request": {r.srv.Key, func(a *family.PurchaseAnswer) { a.Request = "ask-0000000000000000" }},
		"expired":         {r.srv.Key, func(a *family.PurchaseAnswer) { a.Issued, a.Expires = a.Issued-7200, a.Issued-3600 }},
	} {
		p, _ := r.buy(true)
		id := p.Order
		r.check()
		if err := r.srv.AnswerPurchase(r.id, id, true); err != nil {
			t.Fatal(err)
		}
		now := r.srv.Now()
		a := family.PurchaseAnswer{Device: c.family().file.Bound.Device, Request: id, App: pushRigApp, Product: "gems", Price: 600, Approved: true,
			Issued: now.Unix(), Expires: now.Add(time.Hour).Unix()}
		x.change(&a)
		s, err := family.SignPurchase(x.key, a)
		if err != nil {
			t.Fatal(err)
		}
		r.forged.Store(&s)
		fetches := r.fetches.Load()
		r.check()
		refused := tr.T("A purchase answer from the account server was refused: %v", "")
		if v := c.asksView(); len(v) != 1 || v[0]["approved"] != nil || r.fetches.Load() != fetches+1 || !strings.HasPrefix(c.familyView().Error, refused) {
			t.Fatalf("%s: %+v, %d fetches, %q", name, v, r.fetches.Load()-fetches, c.familyView().Error)
		}
		r.check()
		if r.fetches.Load() != fetches+1 || len(c.minor().Asks) != 1 {
			t.Fatalf("%s: fetched again", name)
		}
		if err := r.answer(id, false); err != nil || len(c.minor().Asks) != 0 {
			t.Fatalf("%s: declined on the phone: %v", name, err)
		}
		updates(t, r.app)
		r.forged.Store(nil)
	}
}

// The phone fetches the parent's answers once as it starts, without a
// push: an answer that came while it was off counts.
func TestRemotePurchaseAnswerFetchedAtStart(t *testing.T) {
	r := newRemoteAskRig(t)
	c := r.c
	p, _ := r.buy(true)
	r.check()
	if err := r.srv.AnswerPurchase(r.id, p.Order, true); err != nil {
		t.Fatal(err)
	}
	c.parental.remote = familyShell{}
	f := c.family()
	c.familyTick()
	r.pump("the account server", func() bool { return !f.busy })
	if v := c.asksView(); len(v) != 1 || v[0]["approved"] != remoteParent {
		t.Fatalf("at the start: %+v (%s)", v, c.familyView().Error)
	}
}

// Without a parent's account linked nothing changes: the page asking, the
// toast and the notice say a parent answers on this phone, and the phone
// asks no account server anything.
func TestPurchaseUnlinkedAsksOnThePhoneOnly(t *testing.T) {
	r := newAskRig(t)
	c := r.c
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		t.Errorf("asked the account server: %s %s", req.Method, req.URL.Path)
	}))
	defer srv.Close()
	c.cfg.AccountURL = srv.URL
	var toasts []string
	c.onToast = func(s string) { toasts = append(toasts, s) }
	answered := false
	var got any
	c.storeCap(r.app, ui.Msg{Cap: ui.CapStoreBuy, Args: json.RawMessage(`{"product":"gems"}`)}, func(v any, _ error) { got, answered = v, true })
	r.pump("the page asking a parent", func() bool { _, ok := overlayOf[*confirmOverlay](c); return ok || answered })
	o, ok := overlayOf[*confirmOverlay](c)
	if !ok {
		t.Fatal("no page asking a parent")
	}
	if want := tr.T("A parent approves or declines it on this phone with the parental PIN, from the notice or in Settings › Minor mode › Purchase requests. Unanswered, it ends after %d hours.",
		int(askFor/time.Hour)); !strings.Contains(o.text, want) {
		t.Errorf("the page asking: %q", o.text)
	}
	o.key(c, Named(KeyEnter))
	r.pump("store.buy's answer", func() bool { return answered })
	p, _ := got.(ui.StorePurchase)
	a := c.askByID(p.Order)
	if a == nil || !slices.Contains(toasts, tr.T("Asked: a parent answers on this phone")) {
		t.Fatalf("asked: %+v, toasts %q", got, toasts)
	}
	want := tr.T("“%s” asks to buy “%s” for %s. A parent approves or declines it with the parental PIN by %s.", "Paid", a.title(), licence.Yuan(600), c.askWhen(a.until()))
	if n, ok := noticeOf(c, askNotifID(a.ID)); !ok || n.Body != want {
		t.Errorf("the notice: %+v", n)
	}
	c.familyTick()
	if v := c.asksView(); c.family().busy || fileExists(c.familyPath()) || len(v) != 1 || v[0]["remote"] != nil || v[0]["approved"] != nil {
		t.Fatalf("unlinked: busy %v, %+v", c.family().busy, v)
	}
}
