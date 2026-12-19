package appstore

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/licence"
)

// priceSync syncs, the phone saying it showed the price notices seen, which
// its statement signs unless forged: the sync's record.
func (p *phone) priceSync(t *testing.T, seen []string, forged bool) *licence.Sync {
	t.Helper()
	p.f.n++
	random := fmt.Sprintf("s%d", p.f.n)
	nonce := licence.SeenNonce(p.f.clock, random, seen)
	if forged {
		nonce = licence.DeviceNonce(p.f.clock, random)
	}
	headers := map[string]string{licence.HeaderDevice: p.statement(nonce)}
	if len(seen) > 0 {
		headers[licence.HeaderSeen] = strings.Join(seen, ",")
	}
	var res licence.SyncResponse
	if code := p.do(t, "GET", "/v1/store/licences", nil, headers, &res); code != 200 {
		t.Fatalf("sync: %d", code)
	}
	sy, err := p.f.verifier().Sync([]byte(res.Sync))
	if err != nil || sy.Nonce != nonce {
		t.Fatalf("the answer to the statement over %s: %+v, %v", nonce, sy, err)
	}
	return sy
}

// price sets pro's price.
func (f *buyFixture) price(t *testing.T, fen int64) licence.ProductsAnswer {
	t.Helper()
	ps := theProducts()
	ps[3].Price = fen
	return f.setAnswer(t, ps...)
}

// receiptPrices are the prices of the receipts in force at the phone's
// sync.
func (p *phone) receiptPrices(t *testing.T) []int64 {
	t.Helper()
	_, rcs := p.subs(t)
	var out []int64
	for _, rc := range rcs {
		out = append(out, rc.Price)
	}
	return out
}

// A subscription's price going up reaches the subscriber's phones at
// their next sync, which they are pushed to: a notice of the old and new
// price per period and from when. A phone that showed it says so in a
// header its statement signs, and from then on the account's phones get
// it as seen (not to show again); a header unsigned, or from another
// account, marks nothing.
func TestPriceRiseReachesPhonesOnce(t *testing.T) {
	f := newBuyFixture(t)
	alice, other, bob := f.phone("alice@kario.test"), f.phone("alice@kario.test"), f.phone("bob@kario.test")
	rc := alice.subscribe(t)
	other.sync(t)
	bob.subscribe(t)
	f.clock = f.clock.Add(24 * time.Hour)
	pushed := f.pushes()
	if a := f.price(t, 1800); len(a.Raised) != 1 || a.Raised[0].Subscribers != 2 {
		t.Fatalf("raised: %+v", a.Raised)
	}
	if f.pushes() != pushed+2 {
		t.Fatalf("%d pushes for 2 accounts", f.pushes()-pushed)
	}

	sy := alice.priceSync(t, nil, false)
	if len(sy.Prices) != 1 {
		t.Fatalf("notices: %+v", sy.Prices)
	}
	n := sy.Prices[0]
	want := licence.PriceNotice{ID: n.ID, Original: rc.Original, App: paidApp, Product: "pro", Title: "Pro", Old: 1500, New: 1800,
		OldPeriod: 30, NewPeriod: 30, From: rc.Expires, At: f.clock.Unix()}
	if n != want || n.ID == "" {
		t.Fatalf("the notice: %+v", n)
	}
	if len(sy.Subscriptions) != 1 || sy.Subscriptions[0].Price != 1500 || !sy.Subscriptions[0].Renews {
		t.Fatalf("the subscription renews at the old price: %+v", sy.Subscriptions)
	}

	bob.priceSync(t, []string{n.ID}, false)
	alice.priceSync(t, []string{n.ID}, true)
	if sy := other.priceSync(t, nil, false); len(sy.Prices) != 1 || sy.Prices[0].Seen != 0 {
		t.Fatalf("seen by another account or unsigned: %+v", sy.Prices)
	}
	f.clock = f.clock.Add(time.Minute)
	if sy := alice.priceSync(t, []string{n.ID}, false); len(sy.Prices) != 1 || sy.Prices[0].Seen != f.clock.Unix() || sy.Prices[0].From != rc.Expires {
		t.Fatalf("seen: %+v", sy.Prices)
	}
	f.clock = f.clock.Add(time.Minute)
	if sy := other.priceSync(t, []string{n.ID}, false); len(sy.Prices) != 1 || sy.Prices[0].Seen != f.clock.Unix()-60 {
		t.Fatalf("seen again: %+v", sy.Prices)
	}
	if sy := bob.priceSync(t, nil, false); len(sy.Prices) != 1 || sy.Prices[0].ID == n.ID || sy.Prices[0].Seen != 0 {
		t.Fatalf("the other subscriber's: %+v", sy.Prices)
	}
}

// A subscription whose price went up renews at the old price until its
// first renewal licence.PriceNoticeDelay after a phone of the account
// showed the notice, then at the new; one whose phones never showed it
// stays at the old. Its user cancelling meanwhile, it ends with what it
// paid, not charged.
func TestPriceRiseRenewsAfterDelay(t *testing.T) {
	f := newBuyFixture(t)
	alice, bob, carol := f.phone("alice@kario.test"), f.phone("bob@kario.test"), f.phone("carol@kario.test")
	rc := alice.subscribe(t)
	bob.subscribe(t)
	cr := carol.subscribe(t)
	first, second := rc.Expires, rc.Expires+30*86400
	f.clock = time.Unix(first, 0).Add(-3 * 24 * time.Hour)
	f.price(t, 1800)
	n := alice.priceSync(t, nil, false).Prices[0]
	sy := alice.priceSync(t, []string{n.ID}, false)
	if sy.Prices[0].Seen != f.clock.Unix() || sy.Prices[0].From != second || sy.Subscriptions[0].Price != 1500 {
		t.Fatalf("seen 3 days before the renewal: %+v %+v", sy.Prices, sy.Subscriptions)
	}
	cn := carol.priceSync(t, nil, false).Prices[0]
	carol.priceSync(t, []string{cn.ID}, false)
	if code, v := carol.renewal(t, cr.Original, false); code != 200 || v.Renews {
		t.Fatalf("cancel: %d %+v", code, v)
	}

	f.clock = time.Unix(first, 0)
	f.srv.Renew()
	if got := alice.receiptPrices(t); len(got) != 1 || got[0] != 1500 {
		t.Fatalf("renewed within the delay: %v", got)
	}
	sy = alice.priceSync(t, nil, false)
	if len(sy.Prices) != 1 || sy.Prices[0].From != second || sy.Prices[0].Old != 1500 || sy.Subscriptions[0].Price != 1800 {
		t.Fatalf("after the renewal at the old price: %+v %+v", sy.Prices, sy.Subscriptions)
	}
	if subs, rcs := carol.subs(t); len(rcs) != 0 || len(subs) != 1 || subs[0].Ended != first || f.renewalOrders() != 2 {
		t.Fatalf("cancelled: %+v, %d receipts, %d renewal orders", subs, len(rcs), f.renewalOrders())
	}
	if sy := carol.priceSync(t, nil, false); len(sy.Prices) != 0 {
		t.Fatalf("a notice of one that ended: %+v", sy.Prices)
	}

	f.clock = time.Unix(second, 0)
	f.srv.Renew()
	if got := alice.receiptPrices(t); len(got) != 1 || got[0] != 1800 {
		t.Fatalf("renewed after the delay: %v", got)
	}
	if sy := alice.priceSync(t, nil, false); len(sy.Prices) != 0 || sy.Subscriptions[0].Price != 1800 {
		t.Fatalf("after the renewal at the new price: %+v %+v", sy.Prices, sy.Subscriptions)
	}
	if got := bob.receiptPrices(t); len(got) != 1 || got[0] != 1500 {
		t.Fatalf("its phones never showed the notice: %v", got)
	}
	if sy := bob.priceSync(t, nil, false); len(sy.Prices) != 1 || sy.Prices[0].Seen != 0 || sy.Prices[0].From <= f.clock.Unix() {
		t.Fatalf("still to show: %+v", sy.Prices)
	}
}

// A subscription's price going down is no notice: its phones are not
// pushed, and its next renewal is at the lower price.
func TestPriceDecreaseNoNotice(t *testing.T) {
	f := newBuyFixture(t)
	alice := f.phone("alice@kario.test")
	rc := alice.subscribe(t)
	pushed := f.pushes()
	if a := f.price(t, 1200); len(a.Raised) != 0 || len(f.srv.buy.PriceNotices) != 0 || f.pushes() != pushed {
		t.Fatalf("a price down: %+v, %d notices, %d pushes", a, len(f.srv.buy.PriceNotices), f.pushes()-pushed)
	}
	if sy := alice.priceSync(t, nil, false); len(sy.Prices) != 0 || sy.Subscriptions[0].Price != 1200 {
		t.Fatalf("the sync: %+v %+v", sy.Prices, sy.Subscriptions)
	}
	f.clock = time.Unix(rc.Expires, 0)
	f.srv.Renew()
	if got := alice.receiptPrices(t); len(got) != 1 || got[0] != 1200 {
		t.Fatalf("renewed: %v", got)
	}
}
