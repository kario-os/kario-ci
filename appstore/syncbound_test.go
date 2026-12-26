package appstore

import (
	"fmt"
	"maps"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/licence"
)

// manySubs gives name's account subs subscriptions to products of their
// own apps, the last ended of them ended an hour ago, price rises of the
// first notices, and revoked licences taken back, the first the latest:
// IDs of idLen bytes, apps of appLen, the products' titles title. It
// returns what a sync of the account lists, by syncKeys' keys, with its
// rank in the answer's order: in force 0, a price notice 1, ended 2, taken
// back 3.
func (f *buyFixture) manySubs(t *testing.T, name string, subs, ended, notices, revoked, idLen, appLen int, title string) map[string]int {
	t.Helper()
	f.srv.mu.Lock()
	defer f.srv.mu.Unlock()
	req := httptest.NewRequest("GET", "/v1/store/licences", nil)
	req.Header.Set(licence.HeaderAccount, url.PathEscape(name))
	acct, err := f.srv.accountOf(req)
	if err != nil {
		t.Fatal(err)
	}
	account, now := acct.id, f.clock.Unix()
	id := func(prefix string, n, i int) string { return fmt.Sprintf("%s%0*d", prefix, n-len(prefix), i) }
	want := map[string]int{}
	for i := range subs {
		app, product, original, txnID := id("org.example.", appLen, i), id("p", idLen, i), id("o", idLen, i), id("t", idLen, i)
		price := int64(1500)
		if i < notices {
			price = 1800
			f.srv.buy.PriceNotices = append(f.srv.buy.PriceNotices, priceNotice{ID: id("n", idLen, i), Account: account, Original: original, App: app,
				Product: product, Title: title, Old: 1500, New: price, OldPeriod: 30, NewPeriod: 30, At: now})
			want["price:"+id("n", idLen, i)] = 1
		}
		f.srv.catalog[app] = Entry{ID: app}
		f.srv.buy.Products[app] = []licence.Product{{App: app, ID: product, Kind: licence.KindSubscription, Title: title, Price: price, Period: 30, Renews: true}}
		tx := &txn{ID: txnID, Original: original, Account: account, App: app, Product: product, Kind: licence.KindSubscription, Quantity: 1, Price: 1500,
			Purchased: now - 86400, Expires: now + int64(29*86400+i)}
		sub := &subscription{Original: original, Account: account, App: app, Product: product, Txn: txnID, Period: 30, Agreement: "ag-" + original}
		want["sub:"+original] = 0
		if i >= subs-ended {
			tx.Expires, sub.Ended, sub.Why = now-3600, now-3600, whyExpired
			want["sub:"+original] = 2
		}
		f.srv.buy.Txns[txnID], f.srv.buy.Subs[original] = tx, sub
	}
	for i := range revoked {
		lic, txnID := id("l", idLen, i), id("r", idLen, i)
		f.srv.buy.Txns[txnID] = &txn{ID: txnID, Original: txnID, Account: account, App: paidApp, Kind: licence.KindApp, Quantity: 1, Price: 600,
			Purchased: now - 86400, Licence: lic, Refunded: now - int64(i) - 1}
		want["revoked:"+lic] = 3
	}
	return want
}

// syncKeys are the entries of a sync's lists by key.
func syncKeys(sy *licence.Sync) []string {
	var out []string
	for _, s := range sy.Subscriptions {
		out = append(out, "sub:"+s.Original)
	}
	for _, n := range sy.Prices {
		out = append(out, "price:"+n.ID)
	}
	for _, id := range sy.Revoked {
		out = append(out, "revoked:"+id)
	}
	return out
}

// records syncs: the records of the answer to the phone's statement, the
// first first.
func (p *phone) records(t *testing.T) (nonce string, recs []string) {
	t.Helper()
	p.f.n++
	nonce = licence.DeviceNonce(p.f.clock, fmt.Sprintf("s%d", p.f.n))
	var res struct {
		Sync string   `json:"sync"`
		More []string `json:"more"`
	}
	if code := p.do(t, "GET", "/v1/store/licences", nil, map[string]string{licence.HeaderDevice: p.statement(nonce)}, &res); code != 200 {
		t.Fatalf("sync: %d", code)
	}
	return nonce, append([]string{res.Sync}, res.More...)
}

// A sync's answer is records every phone reads (licence.Parse: at most
// licence.MaxRecord each), however many subscriptions, price notices and
// licences taken back the account has and however long their IDs and
// titles: what the first record has no room for, the records after it
// bring, what counts least last (the licences taken back, then the
// subscriptions that ended), so that a phone reading the first alone has
// the subscriptions in force. Before, the store signed one record over
// MaxRecord that every phone refused.
func TestSyncAnswerFitsPhones(t *testing.T) {
	amp, cjk := strings.Repeat("&", 64), strings.Repeat("\u8ba2", 21)
	for _, c := range []struct {
		name                                         string
		subs, ended, notices, revoked, idLen, appLen int
		title                                        string
	}{
		{"IDs of 19 bytes, titles of 64 &", 100, 0, 20, 0, 19, 19, amp},
		{"the longest IDs, titles of 21 CJK", 100, 0, 20, 0, 64, 128, cjk},
		{"the longest IDs, titles of 64 &", 100, 0, 20, 0, 64, 128, amp},
		{"more subscriptions than fit, some ended, refunds", 160, 60, 20, 1500, 64, 128, amp},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newBuyFixture(t)
			alice := f.phone("alice@kario.test")
			want := f.manySubs(t, "alice@kario.test", c.subs, c.ended, c.notices, c.revoked, c.idLen, c.appLen, c.title)
			nonce, recs := alice.records(t)
			got, rank, sizes := map[string]int{}, 0, []int{}
			for i, raw := range recs {
				sizes = append(sizes, len(raw))
				if len(raw) > licence.MaxRecord {
					t.Errorf("record %d: %d bytes, over %d", i+1, len(raw), licence.MaxRecord)
				}
				if _, err := licence.Parse([]byte(raw)); err != nil {
					t.Errorf("record %d: %v", i+1, err)
				}
				sy, err := f.verifier().Sync([]byte(raw))
				if err != nil || sy.Nonce != nonce {
					t.Fatalf("record %d of the answer to %s: %+v, %v", i+1, nonce, sy, err)
				}
				keys := syncKeys(sy)
				for _, k := range keys {
					got[k]++
					if r, ok := want[k]; !ok || r < rank {
						t.Errorf("record %d: %s (rank %d) after rank %d", i+1, k, r, rank)
					}
				}
				for _, k := range keys {
					rank = max(rank, want[k])
				}
			}
			t.Logf("%d records of %v bytes", len(recs), sizes)
			if len(recs) < 2 {
				t.Errorf("all in one record of %d bytes", sizes[0])
			}
			for k := range want {
				if got[k] != 1 {
					t.Errorf("%s in %d records", k, got[k])
				}
			}
			if len(got) != len(want) {
				t.Errorf("%d entries, want %d: %v", len(got), len(want), slices.Sorted(maps.Keys(got))[:min(len(got), 5)])
			}
		})
	}
}
