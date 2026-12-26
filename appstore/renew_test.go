package appstore

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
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

// lostAnswer loses the institution's answer to a renewal's charge: an
// error, or the status pending when pending.
type lostAnswer struct {
	*SimPayments
	lose    int
	pending bool
}

func (l *lostAnswer) Charge(agreement, order string, amount int64, subject string) (string, error) {
	st, err := l.SimPayments.Charge(agreement, order, amount, subject)
	if l.lose > 0 {
		l.lose--
		if l.pending {
			return licence.OrderPending, nil
		}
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

// A charge the institution answers neither paid nor closed (pending) is
// no refusal: asked again under the same order, it is taken once, and
// the developer hears of no failure.
func TestRenewalPendingAskedAgain(t *testing.T) {
	f := newBuyFixture(t)
	f.srv.Payments = &lostAnswer{SimPayments: f.pay, lose: 2, pending: true}
	alice := f.phone("alice@kario.test")
	rc := alice.subscribe(t)
	f.clock = time.Unix(rc.Expires, 0)
	f.srv.Renew()
	f.clock = f.clock.Add(time.Minute)
	f.srv.Renew()
	sub := f.srv.buy.Subs[rc.Original]
	if sub.Renewal == "" || sub.Failed != 0 || f.srv.buy.Orders[sub.Renewal].Status != orderRenewing || f.renewalOrders() != 1 {
		t.Fatalf("answered pending: %+v, %d renewal orders", sub, f.renewalOrders())
	}
	f.clock = f.clock.Add(time.Minute)
	f.srv.Renew()
	if len(f.srv.buy.Txns) != 2 || f.renewalOrders() != 1 {
		t.Fatalf("asked again: %d transactions, %d renewal orders", len(f.srv.buy.Txns), f.renewalOrders())
	}
	if got := f.noticeTypes(t, rc.Original); !slices.Equal(got, []string{licence.NoticePurchased, licence.NoticeRenewed}) {
		t.Fatalf("notices: %v", got)
	}
}

// A store stopped until NoticeRetry past a renewing subscription's grace
// ends it when it starts again (at the grace's end, as a failed renewal,
// its agreement ended, the phones told) but does not tell the developer
// of so old an end, as the notice loop would not; one that ended a
// minute later is told.
func TestLongStopEndsUntold(t *testing.T) {
	f := newBuyFixture(t)
	alice, bob := f.phone("alice@kario.test"), f.phone("bob@kario.test")
	a := alice.subscribe(t)
	f.clock = f.clock.Add(time.Minute)
	b := bob.subscribe(t)
	agreement := f.srv.buy.Subs[a.Original].Agreement
	f.clock = time.Unix(a.Grace, 0).Add(NoticeRetry)
	f.srv.Renew()
	f.srv.Renew()
	sub := f.srv.buy.Subs[a.Original]
	if sub.Ended != a.Grace || sub.Why != whyFailed || sub.Agreement != "" || !f.pay.AgreementEnded(agreement) || f.renewalOrders() != 0 {
		t.Fatalf("alice's subscription after the stop: %+v, %d renewal orders", sub, f.renewalOrders())
	}
	if subs, rcs := alice.subs(t); len(rcs) != 0 || len(subs) != 1 || subs[0].Ended != a.Grace {
		t.Fatalf("alice's phone after the stop: %d receipts, %+v", len(rcs), subs)
	}
	f.pass(http.DefaultClient)
	if got := f.noticeTypes(t, a.Original); !slices.Equal(got, []string{licence.NoticePurchased}) {
		t.Fatalf("alice's notices, her end found %s after it: %v", NoticeRetry, got)
	}
	if got := f.noticeTypes(t, b.Original); !slices.Equal(got, []string{licence.NoticePurchased, licence.NoticeExpired}) {
		t.Fatalf("bob's notices, his end found a minute sooner: %v", got)
	}
}

// silentPayments answers no renewal's charge: those through an agreement
// in reached are taken all the same, the others never reach it; the
// closes and refunds of an order in failClose and failRefund fail that
// many times. It counts each order's charges, closes and refunds.
type silentPayments struct {
	*SimPayments
	mu         sync.Mutex
	reached    map[string]bool
	failClose  map[string]int
	failRefund map[string]int
	charges    map[string]int
	closes     map[string]int
	refunds    map[string]int
}

func newSilentPayments(p *SimPayments) *silentPayments {
	return &silentPayments{SimPayments: p, reached: map[string]bool{}, failClose: map[string]int{}, failRefund: map[string]int{},
		charges: map[string]int{}, closes: map[string]int{}, refunds: map[string]int{}}
}

func (p *silentPayments) Refund(order string, amount int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refunds[order]++
	if p.failRefund[order] > 0 {
		p.failRefund[order]--
		return errors.New("timed out")
	}
	return p.SimPayments.Refund(order, amount)
}

func (p *silentPayments) Charge(agreement, order string, amount int64, subject string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.charges[order]++
	if p.reached[agreement] {
		_, _ = p.SimPayments.Charge(agreement, order, amount, subject)
	}
	return "", errors.New("timed out")
}

func (p *silentPayments) Close(order string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closes[order]++
	if p.failClose[order] > 0 {
		p.failClose[order]--
		return "", errors.New("timed out")
	}
	return p.SimPayments.Close(order)
}

func (p *silentPayments) asked(order string) (charges, closes int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.charges[order], p.closes[order]
}

func (p *silentPayments) refundsAsked(order string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refunds[order]
}

func (p *silentPayments) reach(agreement string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reached[agreement] = true
}

func (p *silentPayments) fail(m map[string]int, order string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	m[order]++
}

// unanswered are the renewals the staff's queue lists as unanswered.
func (f *buyFixture) unanswered(t *testing.T) []unansweredRenewal {
	t.Helper()
	var q struct {
		Renewals []unansweredRenewal `json:"renewals_unanswered"`
	}
	if code := call(t, "GET", f.ts.URL+"/v1/admin/queue", token, nil, &q); code != 200 {
		t.Fatalf("the staff's queue: %d", code)
	}
	return q.Renewals
}

// A renewal's charge the institution leaves unanswered is on the staff's
// queue, with since when and from when the store closes it, until the
// institution answers.
func TestUnansweredRenewalListed(t *testing.T) {
	f := newBuyFixture(t)
	f.srv.Payments = &lostAnswer{SimPayments: f.pay, lose: 2}
	alice := f.phone("alice@kario.test")
	rc := alice.subscribe(t)
	f.clock = time.Unix(rc.Expires, 0)
	f.srv.Renew()
	f.clock = f.clock.Add(time.Hour)
	f.srv.Renew()
	want := []unansweredRenewal{{Order: f.srv.buy.Subs[rc.Original].Renewal, Original: rc.Original, App: paidApp, Product: "pro", Since: rc.Expires,
		Closes: rc.Grace + int64(chargeWait/time.Second)}}
	if got := f.unanswered(t); !slices.Equal(got, want) {
		t.Fatalf("the staff's queue: %+v, want %+v", got, want)
	}
	f.srv.Renew()
	if got := f.unanswered(t); len(got) != 0 || len(f.srv.buy.Txns) != 2 {
		t.Fatalf("the staff's queue once paid: %+v, %d transactions", got, len(f.srv.buy.Txns))
	}
}

// A renewal's charge the institution does not answer is asked again
// under the same order, neither refused nor ending the subscription;
// chargeWait past the grace's end the store closes the order with the
// institution instead, and charges it no more: a close that fails is
// asked again; closed, the subscription ends as a failed payment at its
// grace's end, its agreement ends, and it may be bought again; one the
// institution took all the same is found paid by the close and renewed
// (nothing refunded). A closed order is not asked again.
func TestUnansweredRenewalClosed(t *testing.T) {
	f := newBuyFixture(t)
	pay := newSilentPayments(f.pay)
	f.srv.Payments = pay
	alice, bob := f.phone("alice@kario.test"), f.phone("bob@kario.test")
	a, b := alice.subscribe(t), bob.subscribe(t)
	bobs := f.srv.buy.Subs[b.Original].Agreement
	pay.mu.Lock()
	pay.reached[f.srv.buy.Subs[a.Original].Agreement] = true
	pay.mu.Unlock()
	f.clock = time.Unix(b.Expires, 0)
	f.srv.Renew()
	ao, bo := f.srv.buy.Subs[a.Original].Renewal, f.srv.buy.Subs[b.Original].Renewal
	if ao == "" || bo == "" {
		t.Fatal("no renewal being charged")
	}

	closing := time.Unix(b.Grace, 0).Add(chargeWait)
	f.clock = closing.Add(-time.Second)
	f.srv.Renew()
	sub := f.srv.buy.Subs[b.Original]
	if c, cl := pay.asked(bo); c != 2 || cl != 0 || sub.Renewal != bo || sub.Failed != 0 || sub.Ended != 0 || f.renewalOrders() != 2 {
		t.Fatalf("unanswered until then: %d charges, %d closes, %+v, %d renewal orders", c, cl, sub, f.renewalOrders())
	}
	if code, _ := bob.order(t, "pro", 1, 1500, ""); code != 409 {
		t.Fatalf("bought by hand while the renewal is charged: %d", code)
	}

	pay.mu.Lock()
	pay.failClose[bo] = 1
	pay.mu.Unlock()
	f.clock = closing
	f.srv.Renew()
	if c, cl := pay.asked(bo); c != 2 || cl != 1 || f.srv.buy.Orders[bo].Status != orderRenewing || f.srv.buy.Subs[b.Original].Ended != 0 {
		t.Fatalf("a close that failed: %d charges, %d closes, %+v", c, cl, f.srv.buy.Subs[b.Original])
	}
	if c, cl := pay.asked(ao); c != 2 || cl != 1 || f.srv.buy.Orders[ao].Status != licence.OrderPaid || f.pay.Refunded(ao) != 0 {
		t.Fatalf("alice's renewal the institution took: %d charges, %d closes, %s", c, cl, f.srv.buy.Orders[ao].Status)
	}
	if _, rcs := alice.subs(t); len(rcs) != 1 || rcs[0].Original != a.Transaction || rcs[0].Expires != a.Expires+30*86400 {
		t.Fatalf("alice renewed: %+v", rcs)
	}
	if got := f.noticeTypes(t, a.Original); !slices.Equal(got, []string{licence.NoticePurchased, licence.NoticeRenewed}) {
		t.Fatalf("alice's notices: %v", got)
	}

	f.srv.Renew()
	sub = f.srv.buy.Subs[b.Original]
	if c, cl := pay.asked(bo); c != 2 || cl != 2 || f.srv.buy.Orders[bo].Status != licence.OrderClosed || sub.Ended != b.Grace || sub.Why != whyFailed ||
		sub.Agreement != "" {
		t.Fatalf("closed: %d charges, %d closes, %+v", c, cl, sub)
	}
	if got := f.noticeTypes(t, b.Original); !slices.Equal(got, []string{licence.NoticePurchased, licence.NoticeExpired}) {
		t.Fatalf("bob's notices: %v", got)
	}
	if st, _ := f.lookup(t, b.Transaction); st != "expired" {
		t.Fatalf("bob's looked up: %s", st)
	}
	f.clock = f.clock.Add(time.Hour)
	f.srv.Renew()
	f.srv.Renew()
	if c, cl := pay.asked(bo); c != 2 || cl != 2 || f.renewalOrders() != 2 || !f.pay.AgreementEnded(bobs) {
		t.Fatalf("once closed: %d charges, %d closes, %d renewal orders, agreement ended %v", c, cl, f.renewalOrders(), f.pay.AgreementEnded(bobs))
	}
	if listed := f.unanswered(t); len(listed) != 0 {
		t.Fatalf("the staff's queue once settled: %+v", listed)
	}
	if subs, rcs := bob.subs(t); len(rcs) != 0 || len(subs) != 1 || subs[0].Ended != b.Grace || subs[0].Renews {
		t.Fatalf("bob's phone: %d receipts, %+v", len(rcs), subs)
	}
	if code, _ := bob.order(t, "pro", 1, 1500, ""); code != 200 {
		t.Fatalf("bought again once ended: %d", code)
	}
}

// subscriber is a phone and the first receipt of its subscription.
type subscriber struct {
	p  *phone
	rc *licence.Receipt
}

// A subscription cancelled in its grace while its renewal's charge is
// unanswered ends at once, and the store closes that charge with the
// institution at its next sweep: found paid (the institution took it), the
// period paid for is given, in force to its end and not renewed; closed,
// the order is, and the subscription stays ended. A close that fails is
// asked again, the renewal on the staff's queue meanwhile; none is
// charged again.
func TestCancelledRenewalClosed(t *testing.T) {
	f := newBuyFixture(t)
	pay := newSilentPayments(f.pay)
	f.srv.Payments = pay
	alice, bob := f.phone("alice@kario.test"), f.phone("bob@kario.test")
	a, b := alice.subscribe(t), bob.subscribe(t)
	pay.reach(f.srv.buy.Subs[a.Original].Agreement)
	f.clock = time.Unix(a.Expires, 0)
	f.srv.Renew()
	ao, bo := f.srv.buy.Subs[a.Original].Renewal, f.srv.buy.Subs[b.Original].Renewal
	if ao == "" || bo == "" {
		t.Fatal("no renewal being charged")
	}
	f.clock = f.clock.Add(time.Hour)
	cancelled := f.clock.Unix()
	for _, s := range []subscriber{{alice, a}, {bob, b}} {
		if code, v := s.p.renewal(t, s.rc.Original, false); code != 200 || v.Ended != cancelled {
			t.Fatalf("%s cancelled in the grace: %d %+v", s.p.account, code, v)
		}
	}

	pay.fail(pay.failClose, bo)
	f.srv.Renew()
	if c, cl := pay.asked(ao); c != 1 || cl != 1 || f.srv.buy.Orders[ao].Status != licence.OrderPaid || f.pay.Refunded(ao) != 0 {
		t.Fatalf("alice's renewal the institution took: %d charges, %d closes, %s", c, cl, f.srv.buy.Orders[ao].Status)
	}
	period := a.Expires + 30*86400
	if subs, rcs := alice.subs(t); len(rcs) != 1 || rcs[0].Original != a.Original || rcs[0].Expires != period || len(subs) != 1 ||
		subs[0].Ended != 0 || subs[0].Renews {
		t.Fatalf("alice's period paid for: %+v, %+v", rcs, subs)
	}
	if c, cl := pay.asked(bo); c != 1 || cl != 1 || f.srv.buy.Orders[bo].Status != orderRenewing {
		t.Fatalf("bob's close that failed: %d charges, %d closes, %s", c, cl, f.srv.buy.Orders[bo].Status)
	}
	want := []unansweredRenewal{{Order: bo, Original: b.Original, App: paidApp, Product: "pro", Since: b.Expires, Closes: cancelled}}
	if got := f.unanswered(t); !slices.Equal(got, want) {
		t.Fatalf("the staff's queue: %+v, want %+v", got, want)
	}

	f.srv.Renew()
	sub := f.srv.buy.Subs[b.Original]
	if c, cl := pay.asked(bo); c != 1 || cl != 2 || f.srv.buy.Orders[bo].Status != licence.OrderClosed || sub.Ended != cancelled ||
		sub.Why != whyCancelled {
		t.Fatalf("bob's renewal closed: %d charges, %d closes, %+v", c, cl, sub)
	}
	if listed := f.unanswered(t); len(listed) != 0 {
		t.Fatalf("the staff's queue once settled: %+v", listed)
	}
	if code, _ := bob.order(t, "pro", 1, 1500, ""); code != 200 {
		t.Fatalf("bob buys again: %d", code)
	}

	f.clock = time.Unix(period, 0)
	f.srv.Renew()
	f.srv.Renew()
	sub = f.srv.buy.Subs[a.Original]
	if sub.Ended != period || sub.Why != whyCancelled || f.renewalOrders() != 2 {
		t.Fatalf("alice's at the end of the period paid for: %+v, %d renewal orders", sub, f.renewalOrders())
	}
	if c, cl := pay.asked(ao); c != 1 || cl != 1 {
		t.Fatalf("alice's renewal asked again: %d charges, %d closes", c, cl)
	}
	if c, cl := pay.asked(bo); c != 1 || cl != 2 {
		t.Fatalf("bob's renewal asked again: %d charges, %d closes", c, cl)
	}
	want2 := []string{licence.NoticePurchased, licence.NoticeCancelled, licence.NoticeExpired, licence.NoticeRenewed, licence.NoticeExpired}
	if got := f.noticeTypes(t, a.Original); !slices.Equal(got, want2) {
		t.Fatalf("alice's notices: %v", got)
	}
	if got := f.noticeTypes(t, b.Original); !slices.Equal(got, want2[:3]) {
		t.Fatalf("bob's notices: %v", got)
	}
}

// A subscription refunded while its renewal's charge is unanswered ends at
// once, and the store closes that charge with the institution at its next
// sweep: closed, the order is; found paid, its money goes back too (no
// period, no notice). A refund that fails is asked again, the renewal on
// the staff's queue meanwhile; none is charged again.
func TestRefundedRenewalClosed(t *testing.T) {
	f := newBuyFixture(t)
	pay := newSilentPayments(f.pay)
	f.srv.Payments = pay
	alice, bob := f.phone("alice@kario.test"), f.phone("bob@kario.test")
	a, b := alice.subscribe(t), bob.subscribe(t)
	pay.reach(f.srv.buy.Subs[a.Original].Agreement)
	f.clock = time.Unix(a.Expires, 0)
	f.srv.Renew()
	ao, bo := f.srv.buy.Subs[a.Original].Renewal, f.srv.buy.Subs[b.Original].Renewal
	if ao == "" || bo == "" {
		t.Fatal("no renewal being charged")
	}
	f.clock = f.clock.Add(time.Hour)
	refunded := f.clock.Unix()
	for _, txn := range []string{a.Transaction, b.Transaction} {
		if code := call(t, "POST", f.ts.URL+"/v1/admin/refunds/"+txn, token, map[string]string{}, nil); code != 200 {
			t.Fatalf("the staff refund %s: %d", txn, code)
		}
	}

	pay.fail(pay.failRefund, ao)
	f.srv.Renew()
	if c, cl := pay.asked(ao); c != 1 || cl != 1 || f.srv.buy.Orders[ao].Status != orderRenewing || f.pay.Refunded(ao) != 0 {
		t.Fatalf("alice's renewal found paid, its refund failed: %d charges, %d closes, %s", c, cl, f.srv.buy.Orders[ao].Status)
	}
	if c, cl := pay.asked(bo); c != 1 || cl != 1 || f.srv.buy.Orders[bo].Status != licence.OrderClosed {
		t.Fatalf("bob's renewal: %d charges, %d closes, %s", c, cl, f.srv.buy.Orders[bo].Status)
	}
	want := []unansweredRenewal{{Order: ao, Original: a.Original, App: paidApp, Product: "pro", Since: a.Expires, Closes: refunded}}
	if got := f.unanswered(t); !slices.Equal(got, want) {
		t.Fatalf("the staff's queue: %+v, want %+v", got, want)
	}

	f.srv.Renew()
	if c, cl := pay.asked(ao); c != 1 || cl != 2 || f.srv.buy.Orders[ao].Status != orderRefunded || f.pay.Refunded(ao) != 1500 ||
		f.srv.buy.Orders[ao].Txn != "" {
		t.Fatalf("alice's renewal refunded: %d charges, %d closes, %+v", c, cl, f.srv.buy.Orders[ao])
	}
	var v licence.Order
	if code := alice.do(t, "GET", "/v1/store/orders/"+ao, nil, nil, &v); code != 200 || v.Status != licence.OrderClosed || v.Receipt != "" ||
		v.Why != "" {
		t.Fatalf("alice's renewal refunded, as a phone sees it: %d %+v", code, v)
	}
	if listed := f.unanswered(t); len(listed) != 0 {
		t.Fatalf("the staff's queue once settled: %+v", listed)
	}
	f.clock = f.clock.Add(licence.RenewRetry)
	f.srv.Renew()
	if c, cl := pay.asked(ao); c != 1 || cl != 2 {
		t.Fatalf("alice's renewal asked again: %d charges, %d closes", c, cl)
	}
	if c, cl := pay.asked(bo); c != 1 || cl != 1 {
		t.Fatalf("bob's renewal asked again: %d charges, %d closes", c, cl)
	}
	if len(f.srv.buy.Txns) != 2 {
		t.Fatalf("%d transactions, want the 2 refunded", len(f.srv.buy.Txns))
	}
	for _, s := range []subscriber{{alice, a}, {bob, b}} {
		if sub := f.srv.buy.Subs[s.rc.Original]; sub.Ended != refunded || sub.Why != whyRefunded {
			t.Fatalf("%s's subscription: %+v", s.p.account, sub)
		}
		if subs, rcs := s.p.subs(t); len(rcs) != 0 || len(subs) != 1 || subs[0].Ended != refunded {
			t.Fatalf("%s's phone: %d receipts, %+v", s.p.account, len(rcs), subs)
		}
		if got := f.noticeTypes(t, s.rc.Original); !slices.Equal(got, []string{licence.NoticePurchased, licence.NoticeRefunded}) {
			t.Fatalf("%s's notices: %v", s.p.account, got)
		}
	}
}

// A renewal tried again in the grace, unanswered when the subscription is
// bought again by hand, is let go: the store closes it with the
// institution, and found paid (the institution took both) gives its money
// back; the period bought by hand stays, and nothing is charged again.
func TestRenewalBoughtAgainRefunded(t *testing.T) {
	f := newBuyFixture(t)
	bob := f.phone("bob@kario.test")
	b := bob.subscribe(t)
	f.pay.FailRenewals(true)
	f.clock = time.Unix(b.Expires, 0)
	f.srv.Renew()
	f.pay.FailRenewals(false)
	pay := newSilentPayments(f.pay)
	pay.reach(f.srv.buy.Subs[b.Original].Agreement)
	f.srv.Payments = pay
	f.clock = f.clock.Add(licence.RenewRetry - time.Minute)
	code, o := bob.order(t, "pro", 1, 1500, "")
	if code != 200 {
		t.Fatalf("bought by hand in the grace: %d", code)
	}
	f.clock = f.clock.Add(time.Minute)
	f.srv.Renew()
	r := f.srv.buy.Subs[b.Original].Renewal
	if r == "" || f.renewalOrders() != 2 {
		t.Fatalf("not tried again: %d renewal orders", f.renewalOrders())
	}
	if err := f.pay.Pay(o.ID); err != nil {
		t.Fatal(err)
	}
	if code := bob.do(t, "GET", "/v1/store/orders/"+o.ID, nil, nil, &o); code != 200 || o.Status != licence.OrderPaid {
		t.Fatalf("the order by hand: %d %+v", code, o)
	}
	bought := f.clock.Unix()

	f.srv.Renew()
	if c, cl := pay.asked(r); c != 1 || cl != 1 || f.srv.buy.Orders[r].Status != orderRefunded || f.pay.Refunded(r) != 1500 {
		t.Fatalf("the renewal let go: %d charges, %d closes, %s, %d refunded", c, cl, f.srv.buy.Orders[r].Status, f.pay.Refunded(r))
	}
	f.clock = f.clock.Add(time.Hour)
	f.srv.Renew()
	sub := f.srv.buy.Subs[b.Original]
	if c, cl := pay.asked(r); c != 1 || cl != 1 || sub.Renewal != "" || sub.Failed != 0 || sub.Ended != 0 || f.renewalOrders() != 2 {
		t.Fatalf("once settled: %d charges, %d closes, %+v, %d renewal orders", c, cl, sub, f.renewalOrders())
	}
	if _, rcs := bob.subs(t); len(rcs) != 1 || rcs[0].Expires != bought+30*86400 {
		t.Fatalf("the period bought by hand: %+v", rcs)
	}
	want := []string{licence.NoticePurchased, licence.NoticeRenewFailed, licence.NoticeRenewed}
	if got := f.noticeTypes(t, b.Original); !slices.Equal(got, want) {
		t.Fatalf("bob's notices: %v", got)
	}
}

// heldPayments takes a renewal's charge as it arrives, or refuses it
// (FailRenewals), as SimPayments does, and holds its answer until the test
// lets it go: charging names the order whose answer is held, answer lets
// it go back. The close of the order closeHeld is held likewise before it
// reaches the institution (closing). It counts each order's charges,
// closes and refunds.
type heldPayments struct {
	*silentPayments
	charging  chan string
	closing   chan string
	answer    chan struct{}
	closeHeld string
}

func newHeldPayments(p *SimPayments) *heldPayments {
	return &heldPayments{silentPayments: newSilentPayments(p), charging: make(chan string), closing: make(chan string), answer: make(chan struct{})}
}

func (p *heldPayments) Charge(agreement, order string, amount int64, subject string) (string, error) {
	p.mu.Lock()
	p.charges[order]++
	p.mu.Unlock()
	st, err := p.SimPayments.Charge(agreement, order, amount, subject)
	p.charging <- order
	<-p.answer
	return st, err
}

func (p *heldPayments) Close(order string) (string, error) {
	p.mu.Lock()
	held := order == p.closeHeld
	p.mu.Unlock()
	if held {
		p.closing <- order
		<-p.answer
	}
	return p.silentPayments.Close(order)
}

// renewHeld starts a sweep and waits until the institution holds its
// renewal's answer: it returns that order, and answered, which lets the
// answer go back and waits for the sweep to end (at the test's end at the
// latest).
func (f *buyFixture) renewHeld(t *testing.T, pay *heldPayments) (string, func()) {
	t.Helper()
	return f.sweepHeld(t, pay, pay.charging, "the sweep charged no renewal")
}

// closeHeld starts a sweep and waits until the institution holds its close
// of order, not yet done: answered lets the close reach the institution
// and waits for the sweep to end (at the test's end at the latest).
func (f *buyFixture) closeHeld(t *testing.T, pay *heldPayments, order string) func() {
	t.Helper()
	pay.mu.Lock()
	pay.closeHeld = order
	pay.mu.Unlock()
	_, answered := f.sweepHeld(t, pay, pay.closing, "the sweep did not close "+order)
	pay.mu.Lock()
	pay.closeHeld = ""
	pay.mu.Unlock()
	return answered
}

// sweepHeld starts a sweep and waits until the institution holds the call
// it names on held (else fails with none): it returns that order, and
// answered.
func (f *buyFixture) sweepHeld(t *testing.T, pay *heldPayments, held <-chan string, none string) (string, func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.srv.Renew()
	}()
	var order string
	select {
	case order = <-held:
	case <-done:
		t.Fatal(none)
	}
	var once sync.Once
	answered := func() {
		once.Do(func() {
			pay.answer <- struct{}{}
			<-done
		})
	}
	t.Cleanup(answered)
	return order, answered
}

// A retry whose charge the institution has taken but not answered when
// the subscription is bought again by hand is let go all the same: its
// answer, paid, gives no second period, and the store's next sweep closes
// it, finds it paid and gives the money back. It is asked nothing more,
// and the period bought by hand stays and renews through its own
// agreement.
func TestRenewalInFlightBoughtAgainRefunded(t *testing.T) {
	renewalInFlightBoughtAgain(t, false)
}

// The same retry refused: its answer neither fails the period bought by
// hand nor tells the developer, and the store's next sweep records it
// closed.
func TestRenewalInFlightBoughtAgainClosed(t *testing.T) {
	renewalInFlightBoughtAgain(t, true)
}

// renewalInFlightBoughtAgain: bob's renewal is refused at his period's
// end, and he opens a purchase by hand in the grace a minute before the
// retry. The institution takes the retry's charge (refuses it when refuse)
// and holds the answer while he pays by hand and his phone syncs; then the
// answer comes back.
func renewalInFlightBoughtAgain(t *testing.T, refuse bool) {
	f := newBuyFixture(t)
	bob := f.phone("bob@kario.test")
	b := bob.subscribe(t)
	old := f.srv.buy.Subs[b.Original].Agreement
	f.pay.FailRenewals(true)
	f.clock = time.Unix(b.Expires, 0)
	f.srv.Renew()
	f.pay.FailRenewals(refuse)
	pay := newHeldPayments(f.pay)
	f.srv.Payments = pay
	f.clock = f.clock.Add(licence.RenewRetry - time.Minute)
	code, o := bob.order(t, "pro", 1, 1500, "")
	if code != 200 {
		t.Fatalf("bought by hand in the grace: %d", code)
	}
	f.clock = f.clock.Add(time.Minute)
	r, answered := f.renewHeld(t, pay)
	if err := f.pay.Pay(o.ID); err != nil {
		t.Fatal(err)
	}
	if code := bob.do(t, "GET", "/v1/store/orders/"+o.ID, nil, nil, &o); code != 200 || o.Status != licence.OrderPaid {
		t.Fatalf("the order by hand while the retry is charged: %d %+v", code, o)
	}
	bought := f.clock.Unix()
	subs, rcs := bob.subs(t)
	if len(rcs) != 1 || rcs[0].Expires != bought+30*86400 || len(subs) != 1 || !subs[0].Renews || subs[0].Failed != 0 {
		t.Fatalf("bob's phone while the retry is charged: %+v, %+v", rcs, subs)
	}
	hand := rcs[0].Transaction
	f.srv.mu.Lock()
	sub, st := *f.srv.buy.Subs[b.Original], f.srv.buy.Orders[r].Status
	_, letGo := f.srv.buy.CloseRenewals[r]
	f.srv.mu.Unlock()
	if c, cl := pay.asked(r); c != 1 || cl != 0 || st != orderRenewing || !letGo || sub.Renewal != "" || sub.Txn != hand {
		t.Fatalf("the retry being charged, bought by hand: %d charges, %d closes, %s, let go %v, %+v", c, cl, st, letGo, sub)
	}

	answered()
	s := f.srv.buy.Subs[b.Original]
	if st := f.srv.buy.Orders[r].Status; st != orderRenewing || s.Renewal != "" || s.Failed != 0 || s.Txn != hand || len(f.srv.buy.Txns) != 2 {
		t.Fatalf("the retry's answer once bought by hand: %s, %+v, %d transactions", st, s, len(f.srv.buy.Txns))
	}
	want := []string{licence.NoticePurchased, licence.NoticeRenewFailed, licence.NoticeRenewed}
	if got := f.noticeTypes(t, b.Original); !slices.Equal(got, want) {
		t.Fatalf("bob's notices: %v", got)
	}

	took, status, back := licence.OrderPaid, orderRefunded, int64(1500)
	if refuse {
		took, status, back = licence.OrderClosed, licence.OrderClosed, 0
	}
	f.clock = f.clock.Add(time.Minute)
	f.srv.Renew()
	if c, cl := pay.asked(r); c != 1 || cl != 1 || f.srv.buy.Orders[r].Status != status || f.srv.buy.Orders[r].Txn != "" ||
		len(f.srv.buy.CloseRenewals) != 0 {
		t.Fatalf("the retry let go, closed: %d charges, %d closes, %+v", c, cl, f.srv.buy.Orders[r])
	}
	if st, _ := f.pay.Status(r); st != took || f.pay.Refunded(r) != back || f.pay.Refunded(o.ID) != 0 {
		t.Fatalf("the institution: the retry %s, %d of it back, %d of the purchase by hand", st, f.pay.Refunded(r), f.pay.Refunded(o.ID))
	}

	f.clock = time.Unix(b.Grace, 0).Add(chargeWait + time.Minute)
	f.srv.Renew()
	f.srv.Renew()
	s = f.srv.buy.Subs[b.Original]
	if c, cl := pay.asked(r); c != 1 || cl != 1 || f.srv.buy.Orders[r].Status != status || s.Renewal != "" || s.Failed != 0 || s.Ended != 0 ||
		f.renewalOrders() != 2 {
		t.Fatalf("once settled: %d charges, %d closes, %s, %+v, %d renewal orders", c, cl, f.srv.buy.Orders[r].Status, s, f.renewalOrders())
	}
	if listed := f.unanswered(t); len(listed) != 0 {
		t.Fatalf("the staff's queue once settled: %+v", listed)
	}
	if _, rcs := bob.subs(t); len(rcs) != 1 || rcs[0].Transaction != hand {
		t.Fatalf("bob's phone once settled: %+v", rcs)
	}

	f.pay.FailRenewals(false)
	f.clock = time.Unix(bought+30*86400, 0)
	next, answered := f.renewHeld(t, pay)
	answered()
	if n := f.srv.buy.Orders[next]; next == r || n.Status != licence.OrderPaid || n.Agreement == old || !f.pay.AgreementEnded(old) ||
		len(f.srv.buy.Txns) != 3 {
		t.Fatalf("renewed through the agreement bought by hand: %+v, %d transactions", n, len(f.srv.buy.Txns))
	}
	if c, cl := pay.asked(r); c != 1 || cl != 1 || f.srv.buy.Orders[r].Status != status {
		t.Fatalf("the retry let go, at the next renewal: %d charges, %d closes, %s", c, cl, f.srv.buy.Orders[r].Status)
	}
	if _, rcs := bob.subs(t); len(rcs) != 1 || rcs[0].Expires != bought+60*86400 {
		t.Fatalf("bob's phone renewed: %+v", rcs)
	}
}

// renewedFirst: bob's renewal is refused at his period's end, and he opens
// a purchase by hand in the grace a minute before the retry, agreeing to
// its renewals; the retry is paid and recorded while his order is still
// open. It returns bob's first receipt, his order by hand and the
// institution.
func renewedFirst(t *testing.T, f *buyFixture, bob *phone) (*licence.Receipt, licence.Order, *heldPayments) {
	t.Helper()
	b := bob.subscribe(t)
	f.pay.FailRenewals(true)
	f.clock = time.Unix(b.Expires, 0)
	f.srv.Renew()
	f.pay.FailRenewals(false)
	pay := newHeldPayments(f.pay)
	f.srv.Payments = pay
	f.clock = f.clock.Add(licence.RenewRetry - time.Minute)
	code, o := bob.order(t, "pro", 1, 1500, "")
	if code != 200 || o.Status != licence.OrderPending {
		t.Fatalf("bought by hand in the grace: %d %+v", code, o)
	}
	f.clock = f.clock.Add(time.Minute)
	r, answered := f.renewHeld(t, pay)
	answered()
	sub, ro := f.srv.buy.Subs[b.Original], f.srv.buy.Orders[r]
	if ro.Status != licence.OrderPaid || sub.Txn != ro.Txn || sub.Failed != 0 || len(f.srv.buy.Txns) != 2 ||
		f.srv.buy.Orders[o.ID].Status != licence.OrderPending {
		t.Fatalf("the retry recorded first: %+v, %+v, %d transactions, the order by hand %s", ro, sub, len(f.srv.buy.Txns),
			f.srv.buy.Orders[o.ID].Status)
	}
	return b, o, pay
}

// renewedOnce checks that bob's phone sees one period in force, the retry's
// from the end of his first, renewing, and that the developer was told of
// nothing bought by hand.
func renewedOnce(t *testing.T, f *buyFixture, bob *phone, b *licence.Receipt, what string) {
	t.Helper()
	subs, rcs := bob.subs(t)
	if len(rcs) != 1 || rcs[0].Original != b.Original || rcs[0].Expires != b.Expires+30*86400 || len(subs) != 1 || !subs[0].Renews ||
		subs[0].Failed != 0 {
		t.Fatalf("bob's phone, %s: %+v, %+v", what, rcs, subs)
	}
	want := []string{licence.NoticePurchased, licence.NoticeRenewFailed, licence.NoticeRenewed}
	if got := f.noticeTypes(t, b.Original); !slices.Equal(got, want) {
		t.Fatalf("bob's notices, %s: %v", what, got)
	}
}

// A retry recorded before the purchase by hand the user opened in the
// grace: the period is renewed, so the order by hand is let go, and paid
// all the same (its code still valid) its money goes back as soon as the
// store learns it is paid. The phone asking about it is told it is closed,
// with no receipt, and why: renewed, its money given back; no
// transaction, no second period, no notice; the agreement given with it
// ends, and the subscription renews through its own. Until 2026-12-22 the
// order by hand gave a second period after the renewed one, paid twice.
func TestRenewalFirstBoughtAgainRefunded(t *testing.T) {
	f := newBuyFixture(t)
	bob := f.phone("bob@kario.test")
	b, o, pay := renewedFirst(t, f, bob)
	old := f.srv.buy.Subs[b.Original].Agreement
	if err := f.pay.Pay(o.ID); err != nil {
		t.Fatal(err)
	}
	var v licence.Order
	if code := bob.do(t, "GET", "/v1/store/orders/"+o.ID, nil, nil, &v); code != 200 || v.Status != licence.OrderClosed || v.Receipt != "" ||
		v.Licence != "" || v.Why != licence.OrderWhyRenewedRefunded {
		t.Fatalf("the order by hand paid once renewed, as the phone sees it: %d %+v", code, v)
	}
	ho := f.srv.buy.Orders[o.ID]
	if ho.Status != orderRefunded || ho.Txn != "" || f.pay.Refunded(o.ID) != 1500 || pay.refundsAsked(o.ID) != 1 || len(f.srv.buy.Txns) != 2 {
		t.Fatalf("the order by hand paid once renewed: %+v, %d back in %d refunds, %d transactions", ho, f.pay.Refunded(o.ID),
			pay.refundsAsked(o.ID), len(f.srv.buy.Txns))
	}
	renewedOnce(t, f, bob, b, "the order by hand refunded")

	f.clock = f.clock.Add(time.Minute)
	f.srv.Renew()
	given := simAgreement + o.ID
	if _, cl := pay.asked(o.ID); cl != 0 || pay.refundsAsked(o.ID) != 1 || len(f.srv.buy.CloseRenewals) != 0 || !f.pay.AgreementEnded(given) ||
		f.pay.AgreementEnded(old) || f.srv.buy.Subs[b.Original].Agreement != old {
		t.Fatalf("once refunded: %d closes, %d refunds, %d left to close, the agreement given with it ended %v, the subscription's %v",
			cl, pay.refundsAsked(o.ID), len(f.srv.buy.CloseRenewals), f.pay.AgreementEnded(given), f.pay.AgreementEnded(old))
	}

	f.clock = time.Unix(b.Expires+30*86400, 0)
	next, answered := f.renewHeld(t, pay)
	answered()
	if n := f.srv.buy.Orders[next]; n.Status != licence.OrderPaid || n.Agreement != old || len(f.srv.buy.Txns) != 3 {
		t.Fatalf("renewed through its own agreement: %+v, %d transactions", n, len(f.srv.buy.Txns))
	}
	if _, rcs := bob.subs(t); len(rcs) != 1 || rcs[0].Expires != b.Expires+60*86400 {
		t.Fatalf("bob's phone renewed again: %+v", rcs)
	}
	if _, cl := pay.asked(o.ID); cl != 0 || pay.refundsAsked(o.ID) != 1 || f.srv.buy.Orders[o.ID].Status != orderRefunded {
		t.Fatalf("the order by hand at the next renewal: %d closes, %d refunds, %s", cl, pay.refundsAsked(o.ID), f.srv.buy.Orders[o.ID].Status)
	}
}

// The order by hand paid while the store's close of it is on its way: the
// close finds it paid and its money goes back (no transaction, no second
// period, no notice, the agreement given with it ended), which the phone
// asking about it is then told. Meanwhile the phone's question about it
// and a sync leave it to that close: they neither fulfil nor refund it.
func TestRenewalFirstBoughtAgainWhileClosing(t *testing.T) {
	f := newBuyFixture(t)
	bob := f.phone("bob@kario.test")
	b, o, pay := renewedFirst(t, f, bob)
	old := f.srv.buy.Subs[b.Original].Agreement
	answered := f.closeHeld(t, pay, o.ID)
	if err := f.pay.Pay(o.ID); err != nil {
		t.Fatal(err)
	}
	var v licence.Order
	if code := bob.do(t, "GET", "/v1/store/orders/"+o.ID, nil, nil, &v); code != 200 || v.Status != licence.OrderPending || v.Receipt != "" ||
		v.Why != "" {
		t.Fatalf("the order by hand paid while closed, as the phone sees it: %d %+v", code, v)
	}
	subs, rcs := bob.subs(t)
	if len(rcs) != 1 || rcs[0].Expires != b.Expires+30*86400 || len(subs) != 1 || !subs[0].Renews {
		t.Fatalf("bob's phone while the close is on its way: %+v, %+v", rcs, subs)
	}
	f.srv.mu.Lock()
	st, txns := f.srv.buy.Orders[o.ID].Status, len(f.srv.buy.Txns)
	f.srv.mu.Unlock()
	if _, cl := pay.asked(o.ID); cl != 0 || st != licence.OrderPending || txns != 2 || pay.refundsAsked(o.ID) != 0 || f.pay.Refunded(o.ID) != 0 {
		t.Fatalf("while the close is on its way: %d closes done, %s, %d transactions, %d refunds", cl, st, txns, pay.refundsAsked(o.ID))
	}

	answered()
	ho := f.srv.buy.Orders[o.ID]
	if _, cl := pay.asked(o.ID); cl != 1 || ho.Status != orderRefunded || ho.Txn != "" || f.pay.Refunded(o.ID) != 1500 ||
		pay.refundsAsked(o.ID) != 1 || len(f.srv.buy.Txns) != 2 || len(f.srv.buy.CloseRenewals) != 0 {
		t.Fatalf("the close found it paid: %d closes, %+v, %d back in %d refunds, %d transactions", cl, ho, f.pay.Refunded(o.ID),
			pay.refundsAsked(o.ID), len(f.srv.buy.Txns))
	}
	if code := bob.do(t, "GET", "/v1/store/orders/"+o.ID, nil, nil, &v); code != 200 || v.Status != licence.OrderClosed || v.Receipt != "" ||
		v.Why != licence.OrderWhyRenewedRefunded {
		t.Fatalf("the order by hand refunded, as the phone sees it: %d %+v", code, v)
	}
	renewedOnce(t, f, bob, b, "the order by hand refunded")
	f.clock = f.clock.Add(time.Hour)
	f.srv.Renew()
	f.srv.Renew()
	given := simAgreement + o.ID
	if _, cl := pay.asked(o.ID); cl != 1 || pay.refundsAsked(o.ID) != 1 || !f.pay.AgreementEnded(given) || f.pay.AgreementEnded(old) {
		t.Fatalf("once refunded: %d closes, %d refunds, the agreement given with it ended %v, the subscription's %v", cl,
			pay.refundsAsked(o.ID), f.pay.AgreementEnded(given), f.pay.AgreementEnded(old))
	}
}

// The order by hand closed by the store's next sweep before it is paid:
// recorded closed, its code pays no more, and the phone asking about it is
// told it is closed, and why: renewed, nothing taken; nothing is refunded
// or asked again, and the phone sees the renewal alone.
func TestRenewalFirstBoughtAgainClosed(t *testing.T) {
	f := newBuyFixture(t)
	bob := f.phone("bob@kario.test")
	b, o, pay := renewedFirst(t, f, bob)
	old := f.srv.buy.Subs[b.Original].Agreement
	f.clock = f.clock.Add(time.Minute)
	f.srv.Renew()
	ho := f.srv.buy.Orders[o.ID]
	if _, cl := pay.asked(o.ID); cl != 1 || ho.Status != licence.OrderClosed || ho.PayCode != "" || ho.Txn != "" || len(f.srv.buy.CloseRenewals) != 0 {
		t.Fatalf("the order by hand once renewed: %d closes, %+v, %d left to close", cl, ho, len(f.srv.buy.CloseRenewals))
	}
	if err := f.pay.Pay(o.ID); err == nil {
		t.Error("the code of the order by hand closed still pays")
	}
	var v licence.Order
	if code := bob.do(t, "GET", "/v1/store/orders/"+o.ID, nil, nil, &v); code != 200 || v.Status != licence.OrderClosed || v.Receipt != "" ||
		v.PayCode != "" || v.Why != licence.OrderWhyRenewed {
		t.Fatalf("the order by hand closed, as the phone sees it: %d %+v", code, v)
	}
	renewedOnce(t, f, bob, b, "the order by hand closed")
	f.clock = f.clock.Add(time.Hour)
	f.srv.Renew()
	if _, cl := pay.asked(o.ID); cl != 1 || pay.refundsAsked(o.ID) != 0 || f.pay.Refunded(o.ID) != 0 || len(f.srv.buy.Txns) != 2 ||
		f.srv.buy.Subs[b.Original].Agreement != old || f.pay.AgreementEnded(old) {
		t.Fatalf("once closed: %d closes, %d refunds, %d transactions, %+v", cl, pay.refundsAsked(o.ID), len(f.srv.buy.Txns),
			f.srv.buy.Subs[b.Original])
	}
}

// An order by hand still being opened with the institution when the retry
// is recorded is let go too, and a stop then does not undo that: started
// again, the store does not fulfil it though paid (Reconcile), and its
// next sweep closes it, finds it paid and gives the money back, keeping
// why; the store that went on gives nothing either once the phone asks
// about it, and tells it why.
func TestRenewalFirstBoughtAgainAcrossAStop(t *testing.T) {
	f := newBuyFixture(t)
	bob := f.phone("bob@kario.test")
	b := bob.subscribe(t)
	f.pay.FailRenewals(true)
	f.clock = time.Unix(b.Expires, 0)
	f.srv.Renew()
	f.pay.FailRenewals(false)
	g := gatePayments(t, f)
	bob.renew = false
	ch := make(chan answer, 1)
	g.hold()
	f.clock = f.clock.Add(licence.RenewRetry - time.Minute)
	bob.send(ch, "POST", "/v1/store/orders", "", bob.orderRequest("pro", 1, 1500, ""))
	g.started(t, "create")
	f.clock = f.clock.Add(time.Minute)
	f.srv.Renew()
	f.srv.mu.Lock()
	creating, txns := 0, len(f.srv.buy.Txns)
	for _, o := range f.srv.buy.Orders {
		if o.Status == orderCreating {
			creating++
		}
	}
	f.srv.mu.Unlock()
	if creating != 1 || txns != 2 {
		t.Fatalf("the retry recorded while the order by hand is opened: %d creating, %d transactions", creating, txns)
	}
	s := f.stopped(t)
	g.release()
	got := answers(t, ch, 1, 30*time.Second)
	var o licence.Order
	if len(got) != 1 || got[0].code != 200 || json.Unmarshal(got[0].body, &o) != nil || o.Status != licence.OrderPending {
		t.Fatalf("the order by hand opened while renewed: %v", codes(got))
	}
	if err := f.pay.Pay(o.ID); err != nil {
		t.Fatal(err)
	}

	s.Reconcile()
	s.mu.Lock()
	so, txns := *s.buy.Orders[o.ID], len(s.buy.Txns)
	s.mu.Unlock()
	if so.Status != orderCreating || so.Txn != "" || txns != 2 {
		t.Fatalf("started again: the order by hand %+v, %d transactions", so, txns)
	}
	s.Renew()
	s.mu.Lock()
	so, txns, left := *s.buy.Orders[o.ID], len(s.buy.Txns), len(s.buy.CloseRenewals)
	s.mu.Unlock()
	if so.Status != orderRefunded || so.Txn != "" || txns != 2 || left != 0 || f.pay.Refunded(o.ID) != 1500 ||
		so.Why != licence.OrderWhyRenewedRefunded {
		t.Fatalf("started again, its sweep: the order by hand %+v, %d transactions, %d left to close, %d back", so, txns, left,
			f.pay.Refunded(o.ID))
	}

	var v licence.Order
	if code := bob.do(t, "GET", "/v1/store/orders/"+o.ID, nil, nil, &v); code != 200 || v.Status != licence.OrderClosed || v.Receipt != "" ||
		v.Why != licence.OrderWhyRenewedRefunded {
		t.Fatalf("the order by hand, as the store that went on shows it: %d %+v", code, v)
	}
	renewedOnce(t, f, bob, b, "the order by hand opened while renewed")
	if ho := f.srv.buy.Orders[o.ID]; ho.Status != orderRefunded || ho.Txn != "" || len(f.srv.buy.Txns) != 2 || f.pay.Refunded(o.ID) != 1500 {
		t.Fatalf("the store that went on: the order by hand %+v, %d transactions, %d back", ho, len(f.srv.buy.Txns), f.pay.Refunded(o.ID))
	}
}

// The order by hand a renewal let go, closed by the phone before the
// store's sweep: the phone is told why, as when the sweep closes it, and
// the sweep asks nothing more of it.
func TestRenewalFirstBoughtAgainClosedByThePhone(t *testing.T) {
	f := newBuyFixture(t)
	bob := f.phone("bob@kario.test")
	b, o, pay := renewedFirst(t, f, bob)
	var v licence.Order
	if code := bob.do(t, "POST", "/v1/store/orders/"+o.ID+"/close", nil, nil, &v); code != 200 || v.Status != licence.OrderClosed ||
		v.Receipt != "" || v.Why != licence.OrderWhyRenewed {
		t.Fatalf("the order by hand closed by the phone once renewed: %d %+v", code, v)
	}
	f.clock = f.clock.Add(time.Minute)
	f.srv.Renew()
	if _, cl := pay.asked(o.ID); cl != 1 || pay.refundsAsked(o.ID) != 0 || len(f.srv.buy.CloseRenewals) != 0 || f.srv.buy.Orders[o.ID].Status != licence.OrderClosed {
		t.Fatalf("the sweep after: %d closes, %d refunds, %d left to close, %s", cl, pay.refundsAsked(o.ID), len(f.srv.buy.CloseRenewals),
			f.srv.buy.Orders[o.ID].Status)
	}
	renewedOnce(t, f, bob, b, "the order by hand closed by the phone")
}

// logLines keeps what the log says while a test runs.
type logLines struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (l *logLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logLines) count(s string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Count(l.buf.String(), s)
}

func keepLog(t *testing.T) *logLines {
	l := &logLines{}
	prev := log.Writer()
	log.SetOutput(l)
	t.Cleanup(func() { log.SetOutput(prev) })
	return l
}

// Started again with a payment institution that renews no subscriptions,
// the store leaves a renewal it was charging as it is, and one a cancel
// let go: neither charged nor closed (only the institution that charged
// it answers for it), on the staff's queue, said once in the log. With
// the institution that renews back, they are asked again.
func TestRenewalLeftWithoutRenewals(t *testing.T) {
	f := newBuyFixture(t)
	pay := newSilentPayments(f.pay)
	f.srv.Payments = pay
	alice, bob := f.phone("alice@kario.test"), f.phone("bob@kario.test")
	a, b := alice.subscribe(t), bob.subscribe(t)
	f.clock = time.Unix(a.Expires, 0)
	f.srv.Renew()
	ao, bo := f.srv.buy.Subs[a.Original].Renewal, f.srv.buy.Subs[b.Original].Renewal
	if ao == "" || bo == "" {
		t.Fatal("no renewal being charged")
	}

	logs := keepLog(t)
	f.srv.Payments = plainPayments{f.pay}
	f.clock = f.clock.Add(time.Hour)
	cancelled := f.clock.Unix()
	if code, _ := bob.renewal(t, b.Original, false); code != 200 {
		t.Fatalf("bob cancels: %d", code)
	}
	for range 3 {
		f.srv.Renew()
		f.clock = f.clock.Add(time.Minute)
	}
	alice.sync(t)
	if c, cl := pay.asked(ao); c != 1 || cl != 0 || f.srv.buy.Orders[ao].Status != orderRenewing || f.srv.buy.Subs[a.Original].Renewal != ao {
		t.Fatalf("alice's renewal without renewals: %d charges, %d closes, %+v", c, cl, f.srv.buy.Subs[a.Original])
	}
	if c, cl := pay.asked(bo); c != 1 || cl != 0 || f.srv.buy.Orders[bo].Status != orderRenewing {
		t.Fatalf("bob's renewal let go without renewals: %d charges, %d closes, %s", c, cl, f.srv.buy.Orders[bo].Status)
	}
	listed := []unansweredRenewal{
		{Order: ao, Original: a.Original, App: paidApp, Product: "pro", Since: a.Expires, Closes: a.Grace + int64(chargeWait/time.Second)},
		{Order: bo, Original: b.Original, App: paidApp, Product: "pro", Since: b.Expires, Closes: cancelled}}
	if got := f.unanswered(t); len(got) != 2 || !slices.Contains(got, listed[0]) || !slices.Contains(got, listed[1]) {
		t.Fatalf("the staff's queue: %+v, want %+v", got, listed)
	}
	if n := logs.count(" left as it is: the payment service renews no subscriptions"); n != 2 {
		t.Fatalf("the log left %d renewals as they are, want 2", n)
	}
	for _, o := range []string{ao, bo} {
		if n := logs.count("renewal " + o + " "); n != 1 {
			t.Fatalf("the log named %s %d times, want once", o, n)
		}
	}

	f.srv.Payments = pay
	f.srv.Renew()
	if c, cl := pay.asked(ao); c != 2 || cl != 0 {
		t.Fatalf("alice's renewal once the institution renews again: %d charges, %d closes", c, cl)
	}
	if c, cl := pay.asked(bo); c != 1 || cl != 1 || f.srv.buy.Orders[bo].Status != licence.OrderClosed {
		t.Fatalf("bob's renewal once the institution renews again: %d charges, %d closes, %s", c, cl, f.srv.buy.Orders[bo].Status)
	}
}
