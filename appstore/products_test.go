package appstore

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/ui"
)

// setProducts is Alice setting app's products: the status and the body.
func (f *buyFixture) setProducts(t *testing.T, app string, ps ...licence.Product) (int, []byte) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"products": ps})
	now := time.Now().Unix()
	req, _ := http.NewRequest("POST", f.ts.URL+"/v1/developer/products?app="+app, bytes.NewReader(raw))
	req.Header.Set("X-Developer", "Alice")
	req.Header.Set("X-Time", strconv.FormatInt(now, 10))
	req.Header.Set("X-Signature", b64.EncodeToString(ed25519.Sign(f.dev.Key, []byte(licence.ProductsMsg("Alice", now, app, raw)))))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, body
}

func (f *buyFixture) setAnswer(t *testing.T, ps ...licence.Product) licence.ProductsAnswer {
	t.Helper()
	code, body := f.setProducts(t, paidApp, ps...)
	var a licence.ProductsAnswer
	if err := json.Unmarshal(body, &a); code != 200 || err != nil {
		t.Fatalf("products: %d %s", code, body)
	}
	return a
}

// theProducts are the fixture's.
func theProducts() []licence.Product {
	return []licence.Product{
		{App: paidApp, Kind: licence.KindApp, Price: 600},
		{App: paidApp, ID: "gems", Kind: licence.KindConsumable, Title: "100 gems", Price: 100},
		{App: paidApp, ID: "gold", Kind: licence.KindNonConsumable, Title: "Gold theme", Price: 1200},
		{App: paidApp, ID: "pro", Kind: licence.KindSubscription, Title: "Pro", Price: 1500, Period: 30},
	}
}

func TestPriceTiers(t *testing.T) {
	for _, fen := range []int64{0, 100, 600, 99900, 100000, 101000, 999000, 1000000, 1010000, 1100000, 10000000} {
		if !priceTier(fen) {
			t.Errorf("%s refused", licence.Yuan(fen))
		}
	}
	for _, fen := range []int64{-100, 1, 6, 650, 100050, 100500, 1005000, 1000100, 10000100, 10010000} {
		if priceTier(fen) {
			t.Errorf("%s taken", licence.Yuan(fen))
		}
	}
}

// The review refuses a list with all it found, product and field, and
// the products stay as they were.
func TestProductReviewRefuses(t *testing.T) {
	f := newBuyFixture(t)
	change := func(id string, fn func(*licence.Product)) []licence.Product {
		ps := theProducts()
		for i := range ps {
			if ps[i].ID == id {
				fn(&ps[i])
			}
		}
		return ps
	}
	for _, c := range []struct {
		what, product, field, says string
		ps                         []licence.Product
	}{
		{"ads sold off", "gold", "title", "sells advertising off", change("gold", func(p *licence.Product) { p.Title = "Gold theme, no ads!" })},
		{"ads sold off in Chinese", "gold", "locales.zh-Hant.title", "\u7121\u5ee3\u544a",
			change("gold", func(p *licence.Product) {
				p.Locales = map[string]licence.ProductText{"zh-Hant": {Title: "\u91d1\u8272\u7121\u5ee3\u544a"}}
			})},
		{"ads sold off in Spanish", "gems", "locales.es.description", "sin anuncios",
			change("gems", func(p *licence.Product) {
				p.Locales = map[string]licence.ProductText{"es": {Title: "100 gemas", Description: "Y sin anuncios"}}
			})},
		{"a tracker named", "gems", "description", "doubleclick.net", change("gems", func(p *licence.Product) { p.Description = "Counted by doubleclick.net" })},
		{"the word System", "gems", "title", "System", change("gems", func(p *licence.Product) { p.Title = "System gems" })},
		{"a price off the tiers", "gems", "price", "not one of the store's prices", change("gems", func(p *licence.Product) { p.Price = 650 })},
		{"a price in yuan", "gems", "price", "\u00a56 is 600", change("gems", func(p *licence.Product) { p.Price = 6 })},
		{"the app's price off the tiers", "", "price", "\u00a51,000", change("", func(p *licence.Product) { p.Price = 100050 })},
		{"a language not offered", "gems", "", "not a language the system offers",
			change("gems", func(p *licence.Product) { p.Locales = map[string]licence.ProductText{"fr": {Title: "Gemmes"}} })},
		{"the app's own language", "gems", "locales.zh-Hans", "the app's own language",
			change("gems", func(p *licence.Product) { p.Locales = map[string]licence.ProductText{"zh-Hans": {Title: "Gems"}} })},
		{"a title too long", "gems", "", "up to 64 bytes", change("gems", func(p *licence.Product) { p.Title = strings.Repeat("g", 65) })},
		{"twice", "gems", "id", "twice", append(theProducts(), licence.Product{App: paidApp, ID: "gems", Kind: licence.KindConsumable, Title: "More", Price: 200})},
		{"another app's", "", "app", "not \"" + paidApp + "\"", append(theProducts()[1:], licence.Product{App: "org.example.other", Kind: licence.KindApp, Price: 600})},
	} {
		code, body := f.setProducts(t, paidApp, c.ps...)
		var r licence.ProductsRefusal
		if err := json.Unmarshal(body, &r); code != 422 || err != nil || len(r.Problems) != 1 {
			t.Errorf("%s: %d %s", c.what, code, body)
			continue
		}
		if p := r.Problems[0]; p.Product != c.product || p.Field != c.field || !strings.Contains(p.Message, c.says) || r.Error != p.String() {
			t.Errorf("%s: %+v (%s)", c.what, p, r.Error)
		}
	}
	two := change("gold", func(p *licence.Product) { p.Title = "Ad-free gold" })
	two[1].Price = 150
	code, body := f.setProducts(t, paidApp, two...)
	var r licence.ProductsRefusal
	if err := json.Unmarshal(body, &r); code != 422 || err != nil || len(r.Problems) != 2 || !strings.HasSuffix(r.Error, "(and 1 more)") {
		t.Fatalf("two problems: %d %s", code, body)
	}
	var ps []licence.Product
	if code := call(t, "GET", f.ts.URL+"/v1/store/products?app="+paidApp, "", nil, &ps); code != 200 || len(ps) != 4 || ps[2].Title != "Gold theme" {
		t.Fatalf("after the refusals: %d %+v", code, ps)
	}
}

// What the review takes: words that only look like the refused ones, the
// highest tiers, translations, and a product off sale said so. A language
// of the app's listing a product has no title in is a warning.
func TestProductReviewTakes(t *testing.T) {
	f := newBuyFixture(t)
	ps := theProducts()
	ps[0].Price = 10000000
	ps[1].Title, ps[1].Description = "100 gems (no adsorbent)", "Shiny; nomads keep them; block ads on web pages"
	ps[1].Locales = map[string]licence.ProductText{"en": {Title: "100 gems"}, "es": {Title: "100 gemas", Description: "Brillan"}}
	ps[3].Price = 990000
	a := f.setAnswer(t, ps[0], ps[1], ps[3])
	if len(a.Products) != 3 || len(a.Removed) != 1 || a.Removed[0] != "gold" || len(a.Warnings) != 0 || len(a.Raised) != 1 {
		t.Fatalf("answer: %+v", a)
	}
	var got []licence.Product
	if code := call(t, "GET", f.ts.URL+"/v1/store/products?app="+paidApp+"&ids=gems", "", nil, &got); code != 200 || len(got) != 1 ||
		got[0].Description != ps[1].Description || got[0].Locales["es"].Description != "Brillan" {
		t.Fatalf("the products after: %d %+v", code, got)
	}

	m := map[string]any{"id": "org.example.langs", "name": "Langs", "version": "1.0", "exec": "phone-app-x", "paid": true,
		"permissions": []string{ui.PermPurchase}, "lang": "en", "locales": map[string]any{"es": map[string]string{"name": "Idiomas"},
			"zh-Hant": map[string]string{"name": "Langs"}, "zh-Hans": map[string]string{"description": "x"}}}
	if code, status := submit(t, f.ts, build(t, f.dev, m)); code != 200 || status != "pending_review" {
		t.Fatalf("submit: %d %s", code, status)
	}
	gems := licence.Product{App: "org.example.langs", ID: "gems", Kind: licence.KindConsumable, Title: "Gems", Price: 100}
	code, body := f.setProducts(t, "org.example.langs", licence.Product{App: "org.example.langs", Kind: licence.KindApp, Price: 600}, gems)
	if err := json.Unmarshal(body, &a); code != 200 || err != nil || len(a.Warnings) != 1 || a.Warnings[0].Product != "gems" ||
		a.Warnings[0].Message != "no title in es (shown in en), zh-Hant (shown in en), which the app's listing has" {
		t.Fatalf("a product in English only, the app listed in Spanish and Chinese too: %d %s", code, body)
	}
	gems.Locales = map[string]licence.ProductText{"zh-Hans": {Title: "Gems"}, "es": {Title: "Gemas"}}
	if code, body := f.setProducts(t, "org.example.langs", gems); code != 200 || !strings.Contains(string(body), `"no title in zh-Hant (shown in zh-Hans), which`) {
		t.Fatalf("translated but for one: %d %s", code, body)
	}
	gems.Locales["zh-Hant"] = licence.ProductText{Title: "Gems"}
	if code, body := f.setProducts(t, "org.example.langs", gems); code != 200 || strings.Contains(string(body), "warnings") {
		t.Fatalf("translated: %d %s", code, body)
	}
}

// The developer reads their app's products signed, with the review's
// warnings, and what it would refuse now of a list set before its rules.
func TestDeveloperListsProducts(t *testing.T) {
	f := newBuyFixture(t)
	f.srv.mu.Lock()
	f.srv.buy.Products[paidApp][2].Title = "No ads"
	f.srv.mu.Unlock()
	path := "/v1/developer/products?app=" + paidApp
	var a licence.ProductsAnswer
	if code := f.devGet(t, path, func(name string, t int64) string { return licence.ProductsListMsg(name, t, paidApp) }, &a); code != 200 ||
		len(a.Products) != 4 || len(a.Warnings) != 1 || a.Warnings[0].Product != "gold" || !strings.HasPrefix(a.Warnings[0].Message, "the review would refuse it now: sells advertising off") {
		t.Fatalf("the developer's list: %d %+v", code, a)
	}
	if code := f.devGet(t, path, func(name string, t int64) string { return licence.ProductsListMsg(name, t, "org.example.other") }, nil); code != 403 {
		t.Fatalf("signed for another app: %d", code)
	}
	bob := developer(t, f.ts, "Bob", "91310000MA1FL0000N")
	now := time.Now().Unix()
	req, _ := http.NewRequest("GET", f.ts.URL+path, nil)
	req.Header.Set("X-Developer", "Bob")
	req.Header.Set("X-Time", strconv.FormatInt(now, 10))
	req.Header.Set("X-Signature", b64.EncodeToString(ed25519.Sign(bob.Key, []byte(licence.ProductsListMsg("Bob", now, paidApp)))))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("another developer: %d", res.StatusCode)
	}
}

// A subscription's price going up keeps a notice for each account with
// one in force, until the end of what it paid; one refunded or run out
// gets none, nor does a price going down or another kind's going up.
func TestSubscriptionPriceRaiseNoticed(t *testing.T) {
	f := newBuyFixture(t)
	t0 := f.clock
	txnOf := func(o licence.Order) *txn { return f.srv.buy.Txns[f.srv.buy.Orders[o.ID].Txn] }
	ended := txnOf(f.phone("dave@kario.test").buy(t, "pro", 1, 1500, ""))
	f.clock = t0.Add(20 * 24 * time.Hour)
	alice := f.phone("alice@kario.test")
	alice.buy(t, "pro", 1, 1500, "")
	renewed := txnOf(alice.buy(t, "pro", 1, 1500, ""))
	txnOf(f.phone("bob@kario.test").buy(t, "pro", 1, 1500, "")).Refunded = f.clock.Unix()
	carol := txnOf(f.phone("carol@kario.test").buy(t, "pro", 1, 1500, ""))
	f.clock = t0.Add(35 * 24 * time.Hour)
	if ended.Expires > f.clock.Unix() || renewed.Expires != t0.Add(80*24*time.Hour).Unix() {
		t.Fatalf("the subscriptions: %+v %+v", ended, renewed)
	}

	ps := theProducts()
	ps[1].Price, ps[3].Price = 200, 1800
	a := f.setAnswer(t, ps...)
	want := licence.PriceRaise{Product: "pro", Old: 1500, New: 1800, OldPeriod: 30, NewPeriod: 30, Subscribers: 2}
	if len(a.Raised) != 1 || a.Raised[0] != want {
		t.Fatalf("raised: %+v", a.Raised)
	}
	notices := f.srv.buy.PriceNotices
	if len(notices) != 2 {
		t.Fatalf("notices: %+v", notices)
	}
	for _, n := range notices {
		if n.App != paidApp || n.Product != "pro" || n.Title != "Pro" || n.Old != 1500 || n.New != 1800 || n.At != f.clock.Unix() || n.ID == "" {
			t.Errorf("notice: %+v", n)
		}
	}
	byAccount := map[string]priceNotice{notices[0].Account: notices[0], notices[1].Account: notices[1]}
	if n := byAccount[renewed.Account]; n.Until != renewed.Expires || n.Original != renewed.Original {
		t.Errorf("the renewed subscriber's notice: %+v", n)
	}
	if n := byAccount[carol.Account]; n.Until != carol.Expires || n.Original != carol.Original {
		t.Errorf("the other subscriber's notice: %+v", n)
	}
	raw, err := os.ReadFile(f.srv.buyPath())
	var kept buyState
	if err != nil || json.Unmarshal(raw, &kept) != nil || len(kept.PriceNotices) != 2 {
		t.Fatalf("purchases.json: %v, %d notices", err, len(kept.PriceNotices))
	}

	ps[3].Price = 1200
	if a := f.setAnswer(t, ps...); len(a.Raised) != 0 || len(f.srv.buy.PriceNotices) != 2 {
		t.Fatalf("a price down: %+v", a)
	}
	ps[3].Period = 20
	if a := f.setAnswer(t, ps...); len(a.Raised) != 1 || a.Raised[0].Subscribers != 2 || len(f.srv.buy.PriceNotices) != 4 {
		t.Fatalf("the same price for fewer days: %+v", a)
	}
	ps[3].Price, ps[3].Period = 2400, 60
	if a := f.setAnswer(t, ps...); len(a.Raised) != 1 || a.Raised[0].Old != 1200 || a.Raised[0].New != 2400 {
		t.Fatalf("a period costing more: %+v", a)
	}
	ps[3].Price, ps[3].Period = 2400, 90
	ps = append(ps, licence.Product{App: paidApp, ID: "pro2", Kind: licence.KindSubscription, Title: "Pro 2", Price: 9900, Period: 30})
	if a := f.setAnswer(t, ps...); len(a.Raised) != 0 || len(f.srv.buy.PriceNotices) != 6 {
		t.Fatalf("a day cheaper, and a new subscription: %+v", a)
	}
}
