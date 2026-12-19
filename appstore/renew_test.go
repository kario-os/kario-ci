package appstore

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/licence"
)

// subscribe has the phone buy pro, its user agreeing to its renewals.
func (p *phone) subscribe(t *testing.T) *licence.Receipt {
	t.Helper()
	p.renew = true
	rc, err := p.f.verifier().Receipt([]byte(p.buy(t, "pro", 1, 1500, "").Receipt))
	if err != nil {
		t.Fatal(err)
	}
	return rc
}

// subs syncs: the account's subscriptions and the receipts in force.
func (p *phone) subs(t *testing.T) ([]licence.Subscription, []*licence.Receipt) {
	t.Helper()
	res := p.sync(t)
	sy, err := p.f.verifier().Sync([]byte(res.Sync))
	if err != nil {
		t.Fatal(err)
	}
	var rcs []*licence.Receipt
	for _, raw := range res.Receipts {
		rc, err := p.f.verifier().Receipt([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		rcs = append(rcs, rc)
	}
	return sy.Subscriptions, rcs
}

// renewal turns the subscription's renewal off or on.
func (p *phone) renewal(t *testing.T, original string, renew bool) (int, licence.Subscription) {
	t.Helper()
	var v licence.Subscription
	code := p.do(t, "POST", "/v1/store/subscriptions", licence.RenewalRequest{Original: original, Renew: renew}, nil, &v)
	return code, v
}

// noticeTypes are the types of the developer's notices about the
// subscription whose first transaction is original, in order.
func (f *buyFixture) noticeTypes(t *testing.T, original string) []string {
	t.Helper()
	var res struct {
		Notices []struct {
			Seq    int64
			Notice string
		}
	}
	if code := f.devGet(t, "/v1/iap/notices?since=0", licence.NoticesMsg, &res); code != 200 {
		t.Fatalf("notices: %d", code)
	}
	var out []string
	for _, n := range res.Notices {
		v, err := f.verifier().Notice([]byte(n.Notice))
		if err != nil {
			t.Fatal(err)
		}
		if v.Original == original {
			out = append(out, v.Type)
		}
	}
	return out
}

// lookup is the transaction as the developer's server looks it up.
func (f *buyFixture) lookup(t *testing.T, txn string) (string, licence.Subscription) {
	t.Helper()
	var res struct {
		Status       string
		Subscription licence.Subscription
	}
	if code := f.devGet(t, "/v1/iap/transactions/"+txn, func(n string, tm int64) string { return licence.TransactionMsg(n, tm, txn) }, &res); code != 200 {
		t.Fatalf("lookup %s: %d", txn, code)
	}
	return res.Status, res.Subscription
}

func (f *buyFixture) pushes() (n int64) {
	for _, v := range f.srv.buy.PushSeq {
		n += v
	}
	return n
}

func (f *buyFixture) renewalOrders() (n int) {
	for _, o := range f.srv.buy.Orders {
		if o.Renewal != "" {
			n++
		}
	}
	return n
}

// A subscription the buyer agreed to have renewed is charged again at the
// end of its period, once however often the store looks: a new
// transaction of the same subscription, running from where the last
// ended, with its grace signed in; the developer is told, the account's
// phones pushed to sync, and a phone's sync renews it too. Bought again
// by hand meanwhile, it would be paid twice: refused.
func TestSubscriptionRenewsAtPeriodEnd(t *testing.T) {
	f := newBuyFixture(t)
	var ps []licence.Product
	if code := call(t, "GET", f.ts.URL+"/v1/store/products?app="+paidApp+"&ids=pro", "", nil, &ps); code != 200 || len(ps) != 1 || !ps[0].Renews {
		t.Fatalf("products: %d %+v", code, ps)
	}
	alice := f.phone("alice@kario.test")
	first := alice.subscribe(t)
	if first.Grace != first.Expires+3*86400 {
		t.Fatalf("the grace signed in: %+v", first)
	}
	if code, _ := alice.order(t, "pro", 1, 1500, ""); code != 409 {
		t.Fatalf("bought again while it renews: %d", code)
	}
	f.srv.Renew()
	if len(f.srv.buy.Txns) != 1 {
		t.Fatal("renewed before the end of its period")
	}
	pushed := f.pushes()
	f.clock = time.Unix(first.Expires, 0)
	f.srv.Renew()
	f.srv.Renew()
	subs, rcs := alice.subs(t)
	if len(rcs) != 1 {
		t.Fatalf("receipts after the renewal: %d", len(rcs))
	}
	second := rcs[0]
	if second.Original != first.Transaction || second.Transaction == first.Transaction || second.Expires != first.Expires+30*86400 ||
		second.Grace != second.Expires+3*86400 || second.Price != 1500 {
		t.Fatalf("renewed: %+v", second)
	}
	if len(subs) != 1 || !subs[0].Renews || subs[0].Transaction != second.Transaction || subs[0].Expires != second.Expires || subs[0].Grace != second.Grace {
		t.Fatalf("the subscription at the sync: %+v", subs)
	}
	if len(f.srv.buy.Txns) != 2 || f.renewalOrders() != 1 || f.pushes() != pushed+1 {
		t.Fatalf("%d transactions, %d renewal orders, %d pushes", len(f.srv.buy.Txns), f.renewalOrders(), f.pushes()-pushed)
	}
	if got := f.noticeTypes(t, first.Original); !slices.Equal(got, []string{licence.NoticePurchased, licence.NoticeRenewed}) {
		t.Fatalf("notices: %v", got)
	}
	if st, sub := f.lookup(t, first.Transaction); st != "expired" || sub.Transaction != second.Transaction || !sub.Renews {
		t.Fatalf("the first period looked up: %s %+v", st, sub)
	}

	f.clock = time.Unix(second.Expires, 0)
	if _, rcs := alice.subs(t); len(rcs) != 1 || rcs[0].Expires != second.Expires+30*86400 {
		t.Fatalf("renewed at the sync: %+v", rcs)
	}
}

// A renewal the payment institution refuses is tried again every day
// while the subscription stays in force for its grace: paid then, the
// period runs from the end of the last; still refused at the grace's end,
// the subscription expires, and its agreement ends. The developer is told
// both, the phones see where it stands.
func TestRenewalFailsThenExpires(t *testing.T) {
	f := newBuyFixture(t)
	alice, bob := f.phone("alice@kario.test"), f.phone("bob@kario.test")
	a, b := alice.subscribe(t), bob.subscribe(t)
	bobs := f.srv.buy.Subs[b.Original].Agreement
	f.pay.FailRenewals(true)
	f.clock = time.Unix(a.Expires, 0)
	f.srv.Renew()
	subs, rcs := alice.subs(t)
	if len(rcs) != 1 || rcs[0].Transaction != a.Transaction {
		t.Fatalf("in its grace the receipt still counts: %+v", rcs)
	}
	if len(subs) != 1 || subs[0].Failed != a.Expires || !subs[0].Renews || subs[0].Grace != a.Grace {
		t.Fatalf("in its grace: %+v", subs)
	}
	if st, _ := f.lookup(t, a.Transaction); st != "grace" {
		t.Fatalf("looked up in its grace: %s", st)
	}
	if code, _ := alice.order(t, "pro", 1, 1500, ""); code != 200 {
		t.Fatalf("one whose renewal failed is bought by hand: %d", code)
	}
	f.clock = f.clock.Add(time.Hour)
	f.srv.Renew()
	if f.renewalOrders() != 2 {
		t.Fatalf("tried again within the hour: %d renewal orders", f.renewalOrders())
	}

	f.pay.FailRenewals(false)
	_ = f.pay.EndAgreement(bobs)
	f.clock = time.Unix(a.Expires, 0).Add(licence.RenewRetry)
	f.srv.Renew()
	if _, rcs := alice.subs(t); len(rcs) != 1 || rcs[0].Original != a.Transaction || rcs[0].Expires != a.Expires+30*86400 {
		t.Fatalf("paid on the next day: %+v", rcs)
	}
	if got := f.noticeTypes(t, a.Original); !slices.Equal(got, []string{licence.NoticePurchased, licence.NoticeRenewFailed, licence.NoticeRenewed}) {
		t.Fatalf("alice's notices: %v", got)
	}

	f.clock = time.Unix(b.Grace, 0).Add(-time.Second)
	if _, rcs := bob.subs(t); len(rcs) != 1 {
		t.Fatalf("bob before the grace's end: %d receipts", len(rcs))
	}
	f.clock = time.Unix(b.Grace, 0)
	f.srv.Renew()
	subs, rcs = bob.subs(t)
	if len(rcs) != 0 || len(subs) != 1 || subs[0].Ended != b.Grace || subs[0].Renews {
		t.Fatalf("bob after the grace: %d receipts, %+v", len(rcs), subs)
	}
	if got := f.noticeTypes(t, b.Original); !slices.Equal(got, []string{licence.NoticePurchased, licence.NoticeRenewFailed, licence.NoticeExpired}) {
		t.Fatalf("bob's notices: %v", got)
	}
	if st, _ := f.lookup(t, b.Transaction); st != "expired" {
		t.Fatalf("bob's looked up: %s", st)
	}
	if sub := f.srv.buy.Subs[b.Original]; sub.Tries != 3 || sub.Agreement != "" || !slices.Contains(f.srv.buy.EndAgreements, bobs) && !f.pay.AgreementEnded(bobs) {
		t.Fatalf("bob's subscription: %+v", sub)
	}
}

// Cancelled, a subscription is not renewed: it stays in force for the
// period paid (not its grace) and ends with it, its agreement ended; it
// may be resumed until then. Only the account cancels its own.
func TestCancelStopsRenewal(t *testing.T) {
	f := newBuyFixture(t)
	alice := f.phone("alice@kario.test")
	rc := alice.subscribe(t)
	agreement := f.srv.buy.Subs[rc.Original].Agreement
	if agreement == "" {
		t.Fatal("no agreement kept")
	}
	if code, _ := f.phone("bob@kario.test").renewal(t, rc.Original, false); code != 404 {
		t.Fatalf("another account cancelled it: %d", code)
	}
	code, v := alice.renewal(t, rc.Original, false)
	if code != 200 || v.Cancelled != f.clock.Unix() || v.Renews || v.Grace != 0 || v.Expires != rc.Expires {
		t.Fatalf("cancelled: %d %+v", code, v)
	}
	if code, v = alice.renewal(t, rc.Original, true); code != 200 || v.Cancelled != 0 || !v.Renews {
		t.Fatalf("resumed: %d %+v", code, v)
	}
	if code, _ = alice.renewal(t, rc.Original, false); code != 200 {
		t.Fatalf("cancelled again: %d", code)
	}
	f.clock = time.Unix(rc.Expires, 0).Add(-time.Second)
	if subs, rcs := alice.subs(t); len(rcs) != 1 || len(subs) != 1 || subs[0].Cancelled == 0 || subs[0].Renews {
		t.Fatalf("the period paid stays: %d receipts, %+v", len(rcs), subs)
	}
	f.clock = time.Unix(rc.Expires, 0)
	f.srv.Renew()
	subs, rcs := alice.subs(t)
	if len(rcs) != 0 || len(subs) != 1 || subs[0].Ended != rc.Expires {
		t.Fatalf("at the period's end: %d receipts, %+v", len(rcs), subs)
	}
	if f.renewalOrders() != 0 || !f.pay.AgreementEnded(agreement) {
		t.Fatalf("charged once cancelled (%d), or its agreement left (%v)", f.renewalOrders(), f.pay.AgreementEnded(agreement))
	}
	want := []string{licence.NoticePurchased, licence.NoticeCancelled, licence.NoticeResumed, licence.NoticeCancelled, licence.NoticeExpired}
	if got := f.noticeTypes(t, rc.Original); !slices.Equal(got, want) {
		t.Fatalf("notices: %v", got)
	}
	if code, _ := alice.renewal(t, rc.Original, true); code != 409 {
		t.Fatalf("resumed once ended: %d", code)
	}
	if code, _ := alice.order(t, "pro", 1, 1500, ""); code != 200 {
		t.Fatalf("bought again once ended: %d", code)
	}
}

// plainPayments is a payment institution that does not renew.
type plainPayments struct{ Payments }

// With an institution that does not renew, a subscription is not said to
// renew and expires with its period: a transaction, and the developer is
// told. A minor's subscription does not renew either.
func TestSubscriptionExpiresWithoutRenewals(t *testing.T) {
	f := newBuyFixture(t)
	minor := f.phone("kid@kario.test")
	minor.minor, minor.renew = true, true
	if code, _ := minor.order(t, "pro", 1, 1500, ""); code != 403 {
		t.Fatalf("a minor's renewing subscription: %d", code)
	}
	f.srv.Payments = plainPayments{f.pay}
	var ps []licence.Product
	if code := call(t, "GET", f.ts.URL+"/v1/store/products?app="+paidApp+"&ids=pro", "", nil, &ps); code != 200 || len(ps) != 1 || ps[0].Renews {
		t.Fatalf("products: %d %+v", code, ps)
	}
	alice := f.phone("alice@kario.test")
	rc := alice.subscribe(t)
	if rc.Grace != 0 || f.srv.buy.Subs[rc.Original].Agreement != "" {
		t.Fatalf("a grace or an agreement without renewals: %+v", rc)
	}
	pushed := f.pushes()
	f.clock = time.Unix(rc.Expires, 0)
	f.srv.Renew()
	subs, rcs := alice.subs(t)
	if len(rcs) != 0 || len(subs) != 1 || subs[0].Ended != rc.Expires || f.srv.buy.Subs[rc.Original].Why != whyExpired || f.pushes() != pushed+1 {
		t.Fatalf("at the period's end: %d receipts, %+v", len(rcs), subs)
	}
	if got := f.noticeTypes(t, rc.Original); !slices.Equal(got, []string{licence.NoticePurchased, licence.NoticeExpired}) {
		t.Fatalf("notices: %v", got)
	}
}

// lostAnswer loses the institution's answer to a renewal's charge.
type lostAnswer struct {
	*SimPayments
	lose int
}

func (l *lostAnswer) Charge(agreement, order string, amount int64, subject string) (string, error) {
	st, err := l.SimPayments.Charge(agreement, order, amount, subject)
	if l.lose > 0 {
		l.lose--
		return "", errors.New("timed out")
	}
	return st, err
}

// A charge whose answer was lost is asked again under the same order, so
// that the institution takes the money once; meanwhile the subscription
// is not bought by hand.
func TestRenewalAskedAgain(t *testing.T) {
	f := newBuyFixture(t)
	f.srv.Payments = &lostAnswer{SimPayments: f.pay, lose: 1}
	alice := f.phone("alice@kario.test")
	rc := alice.subscribe(t)
	f.clock = time.Unix(rc.Expires, 0)
	f.srv.Renew()
	sub := f.srv.buy.Subs[rc.Original]
	if len(f.srv.buy.Txns) != 1 || sub.Renewal == "" || f.srv.buy.Orders[sub.Renewal].Status != orderRenewing {
		t.Fatalf("a lost answer: %d transactions, %+v", len(f.srv.buy.Txns), sub)
	}
	charged := sub.Renewal
	alice.renew = false
	if code, _ := alice.order(t, "pro", 1, 1500, ""); code != 409 {
		t.Fatalf("bought by hand while the renewal is charged: %d", code)
	}
	f.srv.Renew()
	if len(f.srv.buy.Txns) != 2 || f.renewalOrders() != 1 || f.srv.buy.Orders[charged].Status != licence.OrderPaid {
		t.Fatalf("asked again: %d transactions, %d renewal orders", len(f.srv.buy.Txns), f.renewalOrders())
	}
}
