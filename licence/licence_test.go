package licence

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/keyset"
)

var t0 = time.Unix(1_800_000_000, 0)

func seedKey(b byte) ed25519.PrivateKey { return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{b}, 32)) }

// testSigner is a store "kario" with root key 1 certifying licence key 2
// from t0 for 90 days.
func testSigner(t testing.TB) (*Signer, Verifier) {
	t.Helper()
	root, key := seedKey(1), seedKey(2)
	cert, err := Certify(root, "kario", key.Public().(ed25519.PublicKey), t0, t0.Add(MaxKeyWindow))
	if err != nil {
		t.Fatal(err)
	}
	return &Signer{Key: key, Cert: cert}, Verifier{Roots: map[string]keyset.Set{"kario": {root.Public().(ed25519.PublicKey)}}}
}

func testLicence() Licence {
	return Licence{ID: "l1", Account: "a1", App: "com.example.paid", Kind: KindApp, Transaction: "t1", Issued: t0.Add(time.Hour).Unix()}
}

func testReceipt() Receipt {
	return Receipt{Transaction: "t2", Original: "t2", App: "com.example.paid", Product: "gems_100", Kind: KindConsumable, Quantity: 3,
		User: "u1", Ref: "order 42", Purchased: t0.Add(time.Hour).Unix(), Price: 1800, Currency: Currency, Environment: Sandbox}
}

func mustSign(t testing.TB, s *Signer, format string, body any) []byte {
	t.Helper()
	raw, err := s.Sign(format, body, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestLicenceRoundTrip(t *testing.T) {
	s, v := testSigner(t)
	l, err := v.Licence(mustSign(t, s, FormatLicence, testLicence()))
	if err != nil {
		t.Fatal(err)
	}
	want := testLicence()
	want.Store = "kario"
	if *l != want {
		t.Fatalf("got %+v, want %+v", *l, want)
	}
}

func TestReceiptRoundTrip(t *testing.T) {
	s, v := testSigner(t)
	raw := mustSign(t, s, FormatReceipt, testReceipt())
	rc, err := v.Receipt(raw)
	if err != nil {
		t.Fatal(err)
	}
	if rc.Quantity != 3 || rc.Ref != "order 42" || rc.Store != "kario" {
		t.Fatalf("got %+v", rc)
	}
	// Through other JSON tools: re-indented, the body string kept.
	var anyv map[string]any
	if err := json.Unmarshal(raw, &anyv); err != nil {
		t.Fatal(err)
	}
	again, _ := json.MarshalIndent(anyv, "", "    ")
	if _, err := v.Receipt(again); err != nil {
		t.Fatalf("re-encoded: %v", err)
	}
}

func TestOtherRecords(t *testing.T) {
	s, v := testSigner(t)
	at := t0.Add(time.Hour).Unix()
	d := Device{Account: "a1", Device: "dev1", DeviceKey: "AAAA", Issued: at, Until: at + GrantDays*86400}
	if got, err := v.Device(mustSign(t, s, FormatDevice, d)); err != nil || got.Device != "dev1" {
		t.Fatalf("device: %+v, %v", got, err)
	}
	sy := Sync{Account: "a1", Device: "dev1", Issued: at, Revoked: []string{"l1"}, Nonce: DeviceNonce(t0, "r1")}
	if got, err := v.Sync(mustSign(t, s, FormatSync, sy)); err != nil || len(got.Revoked) != 1 || got.Nonce != sy.Nonce {
		t.Fatalf("sync: %+v, %v", got, err)
	}
	sy.Nonce = strings.Repeat("n", MaxDeviceNonce+1)
	if _, err := v.Sync(mustSign(t, s, FormatSync, sy)); err == nil {
		t.Fatal("a sync echoing a nonce longer than the store takes verified")
	}
	n := Notice{ID: "n1", Type: NoticeRefunded, App: "com.example.paid", Kind: KindApp, Transaction: "t1", User: "u1", Time: at, Environment: Production}
	if got, err := v.Notice(mustSign(t, s, FormatNotice, n)); err != nil || got.Type != NoticeRefunded || got.Kind != KindApp || got.Store != "kario" {
		t.Fatalf("notice: %+v, %v", got, err)
	}
	d.Until = at + (GrantDays+2)*86400
	if _, err := v.Device(mustSign(t, s, FormatDevice, d)); err == nil {
		t.Fatal("a grant longer than GrantDays verified")
	}
}

// A notice says what was bought: an app's has no product, an in-app
// product's has one; a notice of the old kario-iap-notice/1, or another
// record, is no notice.
func TestNoticeRules(t *testing.T) {
	s, v := testSigner(t)
	at := t0.Add(time.Hour).Unix()
	good := Notice{ID: "n7", Type: NoticeExpired, App: "com.example.paid", Product: "pro", Kind: KindSubscription, Transaction: "t2",
		Original: "t1", User: "u1", Expires: at, Time: at, Environment: Sandbox}
	if got, err := v.Notice(mustSign(t, s, FormatNotice, good)); err != nil || got.Expires != at || got.Original != "t1" {
		t.Fatalf("notice: %+v, %v", got, err)
	}
	edit := func(f func(n *Notice)) []byte {
		n := good
		f(&n)
		return mustSign(t, s, FormatNotice, n)
	}
	var old Record
	if err := json.Unmarshal(mustSign(t, s, FormatNotice, good), &old); err != nil {
		t.Fatal(err)
	}
	old.Format = "kario-iap-notice/1"
	oldRaw, _ := json.Marshal(old)
	for name, raw := range map[string][]byte{
		"no kind":              edit(func(n *Notice) { n.Kind = "" }),
		"an app with product":  edit(func(n *Notice) { n.Kind = KindApp }),
		"a product without ID": edit(func(n *Notice) { n.Product = "" }),
		"no user":              edit(func(n *Notice) { n.User = "" }),
		"unknown type":         edit(func(n *Notice) { n.Type = "paused" }),
		"the old format":       oldRaw,
		"a receipt":            mustSign(t, s, FormatReceipt, testReceipt()),
	} {
		if _, err := v.Notice(raw); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
}

func TestCheckNoticeURL(t *testing.T) {
	for _, u := range []string{"https://dev.example.com/kario/notices", "https://dev.example.com:8443/n?app=x", "https://[2001:db8::1]/n"} {
		if err := CheckNoticeURL(u); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	for _, u := range []string{"", "http://dev.example.com/n", "https:///n", "https://user:pw@dev.example.com/n", "https://dev.example.com/n#x",
		"https://dev.example.com/a b", "ftp://dev.example.com/", "https:dev.example.com", "https://dev.example.com/\n",
		"https://dev.example.com/" + strings.Repeat("a", MaxNoticeURL)} {
		if err := CheckNoticeURL(u); err == nil {
			t.Errorf("%q taken", u)
		}
	}
}

func TestVerifyRefuses(t *testing.T) {
	s, v := testSigner(t)
	good := mustSign(t, s, FormatLicence, testLicence())
	edit := func(f func(r *Record)) []byte {
		var r Record
		if err := json.Unmarshal(good, &r); err != nil {
			t.Fatal(err)
		}
		f(&r)
		raw, _ := json.Marshal(r)
		return raw
	}
	other, _ := Certify(seedKey(3), "kario", seedKey(2).Public().(ed25519.PublicKey), t0, t0.Add(time.Hour*24))
	long, _ := sign(seedKey(1), FormatKey, []byte(`{"store":"kario","pub":"`+b64.EncodeToString(seedKey(2).Public().(ed25519.PublicKey))+`","not_before":1,"not_after":99999999999}`), nil)
	late := testLicence()
	late.Issued = t0.Add(MaxKeyWindow + time.Hour).Unix()
	lateRaw, _ := json.Marshal(late)
	outside, _ := sign(seedKey(2), FormatLicence, lateRaw, s.Cert)
	outsideRaw, _ := json.Marshal(outside)
	appWithProduct := testLicence()
	appWithProduct.Product = "x"
	for _, c := range []struct {
		name string
		raw  []byte
	}{
		{"receipt as licence", mustSign(t, s, FormatReceipt, testReceipt())},
		{"body changed", edit(func(r *Record) { r.Body = strings.Replace(r.Body, `"a1"`, `"a2"`, 1) })},
		{"other key ID", edit(func(r *Record) { r.Key = "0123456789abcdef" })},
		{"cert by another root", edit(func(r *Record) { r.Cert = other })},
		{"cert over 90 days", edit(func(r *Record) { r.Cert = long })},
		{"no cert", edit(func(r *Record) { r.Cert = nil })},
		{"cert with a cert", edit(func(r *Record) { c := *r.Cert; c.Cert = r.Cert; r.Cert = &c })},
		{"unknown format", edit(func(r *Record) { r.Format = "kario-licence/9" })},
		{"body not an object", edit(func(r *Record) { r.Body = `[1]` })},
		{"bad signature", edit(func(r *Record) { r.Sig = "AAAA" })},
		{"signed outside window", outsideRaw},
		{"app with product", mustSign(t, s, FormatLicence, appWithProduct)},
		{"data after", append(append([]byte{}, good...), []byte(" {}")...)},
		{"too long", bytes.Repeat([]byte(" "), MaxRecord+1)},
	} {
		if _, err := v.Licence(c.raw); err == nil {
			t.Errorf("%s: verified", c.name)
		}
	}
	if _, err := (Verifier{Roots: map[string]keyset.Set{"other": v.Roots["kario"]}}).Licence(good); !errors.Is(err, ErrUntrusted) {
		t.Errorf("untrusted store: %v", err)
	}
}

// A record Parse reads, of any format, is one it reads again as Go writes
// it (json.Marshal): one that is not UTF-8 is refused, as is one within
// MaxRecord as it comes that json.Marshal writes longer (<, > and & as
// \u003c...). A Signer's records read again as they are, up to MaxRecord.
func TestParseReadsAgain(t *testing.T) {
	sig := b64.EncodeToString(make([]byte, ed25519.SignatureSize))
	// record is a record of format as no Go code writes it, name in its
	// body and store in its certificate's as they are.
	record := func(format, name, store string) []byte {
		field := func(format, body string) string {
			return `"format":"` + format + `","body":"` + body + `","key":"0123456789abcdef","sig":"` + sig + `"`
		}
		return []byte("{" + field(format, `{\"name\":\"`+name+`\"}`) + `,"cert":{` + field(keyFormat(format), `{\"store\":\"`+store+`\"}`) + "}}")
	}
	written := func(raw []byte) int {
		r, err := Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		again, _ := json.Marshal(r)
		return len(again)
	}
	store, _ := testSigner(t)
	account, _ := testIssuer(t)
	near := strings.Repeat("<>&", (MaxRecord-1024)/3)
	for _, format := range []string{FormatLicence, FormatDevice, FormatReceipt, FormatSync, FormatNotice, FormatPush, FormatAssertion} {
		room := MaxRecord - written(record(format, "", "kario"))
		full := strings.Repeat("<", room/6) + strings.Repeat("a", room%6)
		for _, c := range []struct {
			name string
			raw  []byte
			ok   bool
		}{
			{"<>& in it", record(format, "a<b>&c", "kario"), true},
			{"not UTF-8", record(format, "alice@kar\xc4io.test", "kario"), false},
			{"a certificate not UTF-8", record(format, "alice", "kar\xa0io"), false},
			{"MaxRecord written again", record(format, full, "kario"), true},
			{"a byte over MaxRecord written again", record(format, full+"a", "kario"), false},
			{"<>& near MaxRecord", record(format, near, "kario"), false},
			{"a certificate of <>& near MaxRecord", record(format, "alice", near), false},
		} {
			if len(c.raw) > MaxRecord {
				t.Fatalf("%s, %s: %d bytes as it comes, over MaxRecord", format, c.name, len(c.raw))
			}
			r, err := Parse(c.raw)
			if (err == nil) != c.ok {
				t.Errorf("%s, %s: %v", format, c.name, err)
				continue
			}
			if err != nil {
				continue
			}
			again, _ := json.Marshal(r)
			if r2, err := Parse(again); err != nil || r2.Body != r.Body || r2.Cert.Body != r.Cert.Body {
				t.Errorf("%s, %s: does not read the same again: %v", format, c.name, err)
			}
		}
		s := store
		if format == FormatAssertion {
			s = account
		}
		base := len(mustSign(t, s, format, map[string]string{"name": ""}))
		signed := mustSign(t, s, format, map[string]string{"name": strings.Repeat("<", (MaxRecord-base)/7)})
		r, err := Parse(signed)
		if err != nil {
			t.Errorf("%s: a Signer's record of %d bytes: %v", format, len(signed), err)
			continue
		}
		if again, _ := json.Marshal(r); !bytes.Equal(again, signed) {
			t.Errorf("%s: a Signer's record written again differs from it", format)
		}
	}
}

// A retired licence key's records signed from its retirement on count no
// more; those signed before still do. A push, which has no time, counts
// no more at all.
func TestRetiredKey(t *testing.T) {
	s, v := testSigner(t)
	id := keyset.ID(seedKey(2).Public().(ed25519.PublicKey))
	at := t0.Add(time.Hour).Unix()
	before, after := testLicence(), testLicence()
	before.Issued, after.Issued = at-1, at
	beforeRaw, afterRaw := mustSign(t, s, FormatLicence, before), mustSign(t, s, FormatLicence, after)
	push := mustSign(t, s, FormatPush, Push{T: PushSync, Seq: 3})
	if _, err := v.Licence(afterRaw); err != nil {
		t.Fatalf("before the key was retired: %v", err)
	}
	v.Retired = map[string]int64{id: at}
	if _, err := v.Licence(beforeRaw); err != nil {
		t.Errorf("signed before the retirement: %v", err)
	}
	if _, err := v.Licence(afterRaw); !errors.Is(err, ErrRetired) {
		t.Errorf("signed at the retirement: %v", err)
	}
	if _, err := v.Push(push); !errors.Is(err, ErrRetired) {
		t.Errorf("a push of a retired key: %v", err)
	}
	v.Retired = map[string]int64{"0123456789abcdef": at}
	if _, err := v.Licence(afterRaw); err != nil {
		t.Errorf("another key retired: %v", err)
	}
}

// A push says sync and its sequence number, nothing else, and is the
// store's.
func TestPush(t *testing.T) {
	s, v := testSigner(t)
	p, err := v.Push(mustSign(t, s, FormatPush, Push{T: PushSync, Seq: 7}))
	if err != nil || p.Seq != 7 || p.Store != "kario" {
		t.Fatalf("push: %+v, %v", p, err)
	}
	for name, body := range map[string]any{
		"no sequence number": Push{T: PushSync},
		"not a sync":         Push{T: "refund", Seq: 1},
	} {
		if _, err := v.Push(mustSign(t, s, FormatPush, body)); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
	if _, err := v.Push(mustSign(t, s, FormatSync, Sync{Account: "a1", Device: "d1", Issued: t0.Add(time.Hour).Unix(), Seq: 7})); err == nil {
		t.Error("a sync as a push")
	}
	if _, err := (Verifier{Roots: map[string]keyset.Set{"other": v.Roots["kario"]}}).Push(mustSign(t, s, FormatPush, Push{T: PushSync, Seq: 1})); !errors.Is(err, ErrUntrusted) {
		t.Errorf("another store's push: %v", err)
	}
}

func TestReceiptRules(t *testing.T) {
	s, v := testSigner(t)
	for name, f := range map[string]func(r *Receipt){
		"kept bought twice":        func(r *Receipt) { r.Kind = KindNonConsumable },
		"subscription without end": func(r *Receipt) { r.Kind, r.Quantity = KindSubscription, 1 },
		"too many":                 func(r *Receipt) { r.Quantity = MaxQuantity + 1 },
		"other currency":           func(r *Receipt) { r.Currency = "USD" },
		"no environment":           func(r *Receipt) { r.Environment = "" },
		"control in ref":           func(r *Receipt) { r.Ref = "a\nb" },
		"long ref":                 func(r *Receipt) { r.Ref = strings.Repeat("x", MaxRef+1) },
		"app kind":                 func(r *Receipt) { r.Kind = KindApp },
		"consumable with grace":    func(r *Receipt) { r.Grace = r.Purchased + 86400 },
		"grace before the end": func(r *Receipt) {
			r.Kind, r.Quantity, r.Expires, r.Grace = KindSubscription, 1, r.Purchased+86400, r.Purchased+86400
		},
	} {
		rc := testReceipt()
		f(&rc)
		if _, err := v.Receipt(mustSign(t, s, FormatReceipt, rc)); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
}

// A subscription the store renews stays in force until its grace's end,
// which its licence and receipt say; a sync says where the account's
// subscriptions stand, a grace only for one that renews.
func TestSubscriptionGrace(t *testing.T) {
	s, v := testSigner(t)
	rc := testReceipt()
	rc.Kind, rc.Quantity, rc.Expires = KindSubscription, 1, rc.Purchased+30*86400
	if got, err := v.Receipt(mustSign(t, s, FormatReceipt, rc)); err != nil || got.Until() != rc.Expires {
		t.Fatalf("without a grace: %+v, %v", got, err)
	}
	rc.Grace = rc.Expires + int64(Grace(30)/time.Second)
	if got, err := v.Receipt(mustSign(t, s, FormatReceipt, rc)); err != nil || got.Until() != rc.Expires+3*86400 {
		t.Fatalf("with a grace: %+v, %v", got, err)
	}
	l := testLicence()
	l.Kind, l.Product, l.Expires, l.Grace = KindSubscription, "pro", l.Issued+86400, l.Issued+2*86400
	if got, err := v.Licence(mustSign(t, s, FormatLicence, l)); err != nil || got.Grace != l.Grace {
		t.Fatalf("licence: %+v, %v", got, err)
	}
	l.Kind, l.Product, l.Expires = KindApp, "", 0
	if _, err := v.Licence(mustSign(t, s, FormatLicence, l)); err == nil {
		t.Error("an app's licence with a grace verified")
	}
	if Grace(1) != 24*time.Hour || Grace(366) != RenewGrace {
		t.Errorf("grace of a day's period %v, of a year's %v", Grace(1), Grace(366))
	}

	at := t0.Add(time.Hour).Unix()
	sub := Subscription{Original: "t1", Transaction: "t2", App: "com.example.paid", Product: "pro", Title: "Pro", Price: 1500, Period: 30,
		Expires: at + 86400, Renews: true, Grace: at + 4*86400}
	sy := Sync{Account: "a1", Device: "dev1", Issued: at, Subscriptions: []Subscription{sub}}
	if got, err := v.Sync(mustSign(t, s, FormatSync, sy)); err != nil || len(got.Subscriptions) != 1 || got.Subscriptions[0] != sub {
		t.Fatalf("sync: %+v, %v", got, err)
	}
	for name, f := range map[string]func(s *Subscription){
		"renews without a grace": func(s *Subscription) { s.Grace = 0 },
		"a grace not renewing":   func(s *Subscription) { s.Renews = false },
		"grace before the end":   func(s *Subscription) { s.Grace = s.Expires },
		"ended and renews":       func(s *Subscription) { s.Ended = at },
		"no period":              func(s *Subscription) { s.Period = 0 },
		"title of two lines":     func(s *Subscription) { s.Title = "a\nb" },
		"bad app":                func(s *Subscription) { s.App = "" },
	} {
		bad := sub
		f(&bad)
		sy.Subscriptions = []Subscription{bad}
		if _, err := v.Sync(mustSign(t, s, FormatSync, sy)); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
	sy.Subscriptions = make([]Subscription, MaxSubscriptions+1)
	for i := range sy.Subscriptions {
		sy.Subscriptions[i] = sub
	}
	if _, err := v.Sync(mustSign(t, s, FormatSync, sy)); err == nil {
		t.Error("too many subscriptions verified")
	}
	sy.Subscriptions = sy.Subscriptions[:MaxSubscriptions]
	if raw := mustSign(t, s, FormatSync, sy); len(raw) > MaxRecord {
		t.Errorf("a sync of %d subscriptions is %d bytes, over %d", MaxSubscriptions, len(raw), MaxRecord)
	}
}

// A sync brings the rises of the account's subscriptions' prices it was
// told of, each checked; with the most subscriptions it stays a record.
// A phone acknowledges the notices it showed in a header its statement's
// nonce signs: a header the nonce does not sign acknowledges nothing.
func TestPriceNotice(t *testing.T) {
	s, v := testSigner(t)
	at := t0.Add(time.Hour).Unix()
	n := PriceNotice{ID: "pn0123456789abcdef", Original: "t1", App: "com.example.paid", Product: "pro", Title: "Pro", Old: 1500, New: 1800,
		OldPeriod: 30, NewPeriod: 30, From: at + 30*86400, At: at}
	sy := Sync{Account: "a1", Device: "dev1", Issued: at, Prices: []PriceNotice{n}}
	if got, err := v.Sync(mustSign(t, s, FormatSync, sy)); err != nil || len(got.Prices) != 1 || got.Prices[0] != n {
		t.Fatalf("sync: %+v, %v", got, err)
	}
	for name, f := range map[string]func(n *PriceNotice){
		"no ID":              func(n *PriceNotice) { n.ID = "" },
		"a bad subscription": func(n *PriceNotice) { n.Original = "t 1" },
		"a bad product":      func(n *PriceNotice) { n.Product = "../pro" },
		"title of two lines": func(n *PriceNotice) { n.Title = "a\nb" },
		"no period":          func(n *PriceNotice) { n.NewPeriod = 0 },
		"a price below 0":    func(n *PriceNotice) { n.New = -1 },
		"no date":            func(n *PriceNotice) { n.From = 0 },
	} {
		bad := n
		f(&bad)
		sy.Prices = []PriceNotice{bad}
		if _, err := v.Sync(mustSign(t, s, FormatSync, sy)); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
	sy.Prices = make([]PriceNotice, MaxPriceNotices+1)
	for i := range sy.Prices {
		sy.Prices[i] = n
	}
	if _, err := v.Sync(mustSign(t, s, FormatSync, sy)); err == nil {
		t.Error("too many price notices verified")
	}
	sy.Prices = sy.Prices[:MaxPriceNotices]
	sub := Subscription{Original: "t1", Transaction: "t2", App: "com.example.paid", Product: "pro", Title: "Pro", Price: 1500, Period: 30,
		Expires: at + 86400, Renews: true, Grace: at + 4*86400}
	for range MaxSubscriptions {
		sy.Subscriptions = append(sy.Subscriptions, sub)
	}
	if raw := mustSign(t, s, FormatSync, sy); len(raw) > MaxRecord {
		t.Errorf("a sync of %d subscriptions and %d price notices is %d bytes, over %d", MaxSubscriptions, MaxPriceNotices, len(raw), MaxRecord)
	}

	seen := []string{"pn1", "pn2"}
	nonce := SeenNonce(t0, "0123456789abcdef", seen)
	if got := Seen(nonce, "pn1,pn2"); len(got) != 2 || got[0] != "pn1" || got[1] != "pn2" || NonceTime(nonce) != t0.Unix() || len(nonce) > MaxDeviceNonce {
		t.Fatalf("seen: %v in %q", got, nonce)
	}
	if SeenNonce(t0, "r", nil) != DeviceNonce(t0, "r") {
		t.Error("a nonce acknowledging nothing differs from a plain one")
	}
	many := make([]string, MaxPriceNotices+1)
	for i := range many {
		many[i] = "pn" + strings.Repeat("x", i+1)
	}
	for name, c := range map[string][2]string{
		"another header":      {nonce, "pn1,pn3"},
		"a plain nonce":       {DeviceNonce(t0, "r"), "pn1,pn2"},
		"a request's nonce":   {RequestNonce(t0, "GET", "/v1/store/licences", "r.x"), "pn1,pn2"},
		"no header":           {nonce, ""},
		"a bad ID":            {SeenNonce(t0, "r", []string{"pn 1"}), "pn 1"},
		"too many":            {SeenNonce(t0, "r", many), strings.Join(many, ",")},
		"a nonce of no store": {"other:" + nonce, "pn1,pn2"},
	} {
		if got := Seen(c[0], c[1]); got != nil {
			t.Errorf("%s: acknowledged %v", name, got)
		}
	}
}

func TestSignerWindow(t *testing.T) {
	s, _ := testSigner(t)
	if _, err := s.Sign(FormatLicence, testLicence(), t0.Add(-time.Minute)); err == nil {
		t.Error("signed before the certificate")
	}
	if _, err := s.Sign(FormatLicence, testLicence(), t0.Add(MaxKeyWindow+time.Minute)); err == nil {
		t.Error("signed after the certificate")
	}
	if _, err := Certify(seedKey(1), "kario", seedKey(2).Public().(ed25519.PublicKey), t0, t0.Add(MaxKeyWindow+time.Second)); err == nil {
		t.Error("certified for more than 90 days")
	}
}

// longSync is a sync's answer of subs subscriptions in force and price
// notices of the first notices, with IDs of idLen bytes, apps of appLen
// and titles title, every number as wide as its rules let it be.
func longSync(subs, notices, idLen, appLen int, title string) Sync {
	at := t0.Add(time.Hour).Unix()
	id := func(prefix string, n, i int) string { return fmt.Sprintf("%s%0*d", prefix, n-len(prefix), i) }
	sy := Sync{Account: id("a", 64, 0), Device: id("d", 128, 0), Issued: at, Seq: math.MaxInt64, Nonce: DeviceNonce(t0, id("r", 64, 0))}
	for i := range subs {
		app, product, original := id("com.example.", appLen, i), id("p", idLen, i), id("o", idLen, i)
		sy.Subscriptions = append(sy.Subscriptions, Subscription{Original: original, Transaction: id("t", idLen, i), App: app, Product: product,
			Title: title, Price: MaxPrice, Period: 366, Expires: at + 86400, Renews: true, Grace: at + 4*86400, Failed: at, Cancelled: at})
		if i < notices {
			sy.Prices = append(sy.Prices, PriceNotice{ID: id("n", idLen, i), Original: original, App: app, Product: product, Title: title,
				Old: MaxPrice - 1, New: MaxPrice, OldPeriod: 366, NewPeriod: 366, From: at + 86400, At: at, Seen: at})
		}
	}
	return sy
}

// Sign signs no record longer than MaxRecord, the most Parse reads: one of
// MaxRecord bytes is signed and parses, one a byte longer is refused,
// saying so, as is the answer to a sync of the most subscriptions and
// price notices with long IDs and titles of & or CJK, which every phone
// would refuse as too long.
func TestSignWithinMaxRecord(t *testing.T) {
	s, _ := testSigner(t)
	at := t0.Add(time.Hour)
	base := len(mustSign(t, s, FormatNotice, map[string]string{"name": ""}))
	raw, err := s.Sign(FormatNotice, map[string]string{"name": strings.Repeat("a", MaxRecord-base)}, at)
	if err != nil || len(raw) != MaxRecord {
		t.Fatalf("a record of MaxRecord: %d bytes, %v", len(raw), err)
	}
	if _, err := Parse(raw); err != nil {
		t.Errorf("a record of MaxRecord: %v", err)
	}
	raw, err = s.Sign(FormatNotice, map[string]string{"name": strings.Repeat("a", MaxRecord-base+1)}, at)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprint(MaxRecord)) {
		t.Errorf("a record a byte over MaxRecord: %d bytes, %v", len(raw), err)
	}
	for name, sy := range map[string]Sync{
		"IDs of 19 bytes, titles of 64 &":       longSync(MaxSubscriptions, MaxPriceNotices, 19, 19, strings.Repeat("&", 64)),
		"the longest IDs, titles of 21 CJK":     longSync(MaxSubscriptions, MaxPriceNotices, 64, 128, strings.Repeat("\u8ba2", 21)),
		"the longest IDs, titles of 64 &":       longSync(MaxSubscriptions, MaxPriceNotices, 64, 128, strings.Repeat("&", 64)),
		"the longest IDs, titles of 64 & alone": longSync(MaxSubscriptions, 0, 64, 128, strings.Repeat("&", 64)),
	} {
		if raw, err := s.Sign(FormatSync, sy, at); err == nil {
			_, perr := Parse(raw)
			t.Errorf("%s: signed, %d bytes (Parse: %v)", name, len(raw), perr)
		}
	}
}

// Of the records a store or an account service signs, only a sync's
// answer has lists: the others hold fields their rules bound, so the
// longest they allow, text all &, is an eighth of MaxRecord at most.
func TestLongestRecordsFit(t *testing.T) {
	s, v := testSigner(t)
	as, av := testIssuer(t)
	at := t0.Add(time.Hour).Unix()
	x, amp := func(n int) string { return strings.Repeat("x", n) }, func(n int) string { return strings.Repeat("&", n) }
	for _, c := range []struct {
		format string
		body   any
		check  func([]byte) error
	}{
		{FormatLicence, Licence{ID: x(64), Account: x(64), App: x(128), Product: x(64), Kind: KindSubscription, Transaction: x(64), Family: true,
			Issued: at, Expires: math.MaxInt64 - 1, Grace: math.MaxInt64}, func(raw []byte) error { _, err := v.Licence(raw); return err }},
		{FormatDevice, Device{Account: x(64), Device: x(128), DeviceKey: amp(200), Issued: at, Until: at + GrantDays*86400},
			func(raw []byte) error { _, err := v.Device(raw); return err }},
		{FormatReceipt, Receipt{Transaction: x(64), Original: x(64), App: x(128), Product: x(64), Kind: KindSubscription, Quantity: 1, User: x(64),
			Ref: amp(MaxRef), Purchased: at, Expires: math.MaxInt64 - 1, Grace: math.MaxInt64, Price: math.MaxInt64, Currency: Currency, Environment: Production},
			func(raw []byte) error { _, err := v.Receipt(raw); return err }},
		{FormatNotice, Notice{ID: x(64), Type: NoticeRenewFailed, App: x(128), Product: x(64), Kind: KindNonConsumable, Transaction: x(64),
			Original: x(64), User: x(64), Expires: math.MaxInt64, Time: at, Environment: Production},
			func(raw []byte) error { _, err := v.Notice(raw); return err }},
		{FormatPush, Push{T: PushSync, Seq: math.MaxInt64}, func(raw []byte) error { _, err := v.Push(raw); return err }},
		{FormatAssertion, Assertion{Account: x(64), Name: amp(254), Device: x(128), Audience: longestAudience,
			Issued: at, Expires: at + 600, Nonce: x(64)}, func(raw []byte) error { _, err := av.Assertion(raw); return err }},
	} {
		signer := s
		if c.format == FormatAssertion {
			signer = as
		}
		raw := mustSign(t, signer, c.format, c.body)
		if err := c.check(raw); err != nil || len(raw) > MaxRecord/8 {
			t.Errorf("%s: %d bytes, %v", c.format, len(raw), err)
		}
	}
}

func TestStatement(t *testing.T) {
	st := Statement{Account: "alice@kario.test", App: "com.example.paid", Quantity: 1, Price: 600, Nonce: "n1", Time: t0.Unix()}
	got, err := ParseStatement(st.Payload())
	if err != nil || *got != st {
		t.Fatalf("got %+v, %v", got, err)
	}
	for name, p := range map[string]string{
		"no prefix":     strings.TrimPrefix(st.Payload(), StatementPrefix),
		"unknown field": StatementPrefix + `{"account":"a","app":"x.y","quantity":1,"price":1,"nonce":"n","time":1,"extra":1}`,
		"data after":    st.Payload() + "{}",
		"no quantity":   StatementPrefix + `{"account":"a","app":"x.y","price":1,"nonce":"n","time":1}`,
		"app renews":    StatementPrefix + `{"account":"a","app":"x.y","quantity":1,"price":1,"nonce":"n","time":1,"renew":true}`,
	} {
		if _, err := ParseStatement(p); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
	st.Product, st.Renew = "pro", true
	if got, err := ParseStatement(st.Payload()); err != nil || !got.Renew || !strings.Contains(st.Payload(), `"renew":true`) {
		t.Errorf("a subscription renewing: %+v, %v", got, err)
	}
	st.Renew = false
	if strings.Contains(st.Payload(), "renew") {
		t.Errorf("a statement from before renewals says renew: %s", st.Payload())
	}
}

func TestProductCheck(t *testing.T) {
	good := []Product{
		{App: "com.example.paid", Kind: KindApp, Price: 600},
		{App: "com.example.paid", ID: "gems", Kind: KindConsumable, Title: "100 gems", Price: 600},
		{App: "com.example.paid", ID: "pro", Kind: KindSubscription, Title: "Pro", Price: 1200, Period: 30},
		{App: "com.example.paid", ID: "gems", Kind: KindConsumable, Title: "100 gems", Description: "For the shop", Price: 600,
			Locales: map[string]ProductText{"es": {Title: "100 gemas"}, "zh-Hant": {Description: "x"}}},
	}
	for _, p := range good {
		if err := p.Check(); err != nil {
			t.Errorf("%+v: %v", p, err)
		}
	}
	gems := func(l map[string]ProductText, desc string) Product {
		return Product{App: "com.example.paid", ID: "gems", Kind: KindConsumable, Title: "Gems", Description: desc, Price: 600, Locales: l}
	}
	bad := []Product{
		gems(nil, strings.Repeat("d", MaxProductDescription+1)),
		gems(nil, "two\nlines"),
		gems(map[string]ProductText{"fr": {Title: "Gemmes"}}, ""),
		gems(map[string]ProductText{"en": {}}, ""),
		gems(map[string]ProductText{"en": {Title: strings.Repeat("g", MaxProductTitle+1)}}, ""),
		gems(map[string]ProductText{"en": {Title: "Gems \u202e"}}, ""),
		{App: "com.example.paid", Kind: KindApp, Price: 600, Description: "the app"},
		{App: "com.example.paid", Kind: KindApp, Price: 600, Locales: map[string]ProductText{"en": {Title: "App"}}},
		{App: "com.example.paid", ID: "gems", Kind: KindConsumable, Title: "  ", Price: 600},
		{App: "com.example.paid", ID: "x", Kind: KindApp, Price: 600},
		{App: "com.example.paid", ID: "gems", Kind: KindConsumable, Price: 600},
		{App: "com.example.paid", ID: "pro", Kind: KindSubscription, Title: "Pro", Price: 1200},
		{App: "com.example.paid", Kind: KindApp, Price: -1},
		{App: "com.example.paid", ID: "a b", Kind: KindNonConsumable, Title: "x", Price: 1},
		{App: "com.example.paid", ID: "gems", Kind: KindConsumable, Title: "Gems\nPrice: ¥0.06", Price: 64800},
		{App: "com.example.paid", ID: "gems", Kind: KindConsumable, Title: "Gems\u2028Price: ¥0.06", Price: 64800},
		{App: "com.example.paid", ID: "gems", Kind: KindConsumable, Title: "Gems \u202e60.0¥", Price: 64800},
	}
	for _, p := range bad {
		if err := p.Check(); err == nil {
			t.Errorf("%+v: accepted", p)
		}
	}
}

// A product's text in the phone's language: its own where the language's
// chain reaches the app's, a translation on the way first, and its own
// when none has one.
func TestProductIn(t *testing.T) {
	p := Product{App: "com.example.paid", ID: "gems", Kind: KindConsumable, Title: "Gems", Description: "Shiny", Price: 600,
		Locales: map[string]ProductText{"zh-Hans": {Title: "zh-Hans gems"}, "es": {Title: "Gemas", Description: "Brillan"}}}
	for _, c := range []struct{ lang, base, title, desc string }{
		{"en", "en", "Gems", "Shiny"},
		{"es", "en", "Gemas", "Brillan"},
		{"zh-Hant", "en", "zh-Hans gems", "Shiny"},
		{"zh-Hans", "zh-Hans", "Gems", "Shiny"},
		{"es", "", "Gemas", "Brillan"},
	} {
		got := p.In(c.lang, c.base)
		if got.Title != c.title || got.Description != c.desc || got.Locales != nil || got.Price != 600 {
			t.Errorf("%s (app in %q): %+v, want %q %q", c.lang, c.base, got, c.title, c.desc)
		}
	}
	if !p.Same(p) || p.Same(p.In("es", "en")) || !(Product{}).Same(Product{Locales: map[string]ProductText{}}) {
		t.Error("Same")
	}
}

// testIssuer is an account service "kario-account" with root key 4
// certifying assertion key 5 from t0 for 90 days.
func testIssuer(t testing.TB) (*Signer, Verifier) {
	t.Helper()
	root, key := seedKey(4), seedKey(5)
	cert, err := CertifyAccount(root, "kario-account", key.Public().(ed25519.PublicKey), t0, t0.Add(MaxKeyWindow))
	if err != nil {
		t.Fatal(err)
	}
	return &Signer{Key: key, Cert: cert}, Verifier{Accounts: map[string]keyset.Set{"kario-account": {root.Public().(ed25519.PublicKey)}}}
}

func testAssertion() Assertion {
	at := t0.Add(time.Hour).Unix()
	return Assertion{Account: "acct-1", Name: "alice@kario.test", Device: "PH-0123456789ab", Audience: "https://store.kario.test",
		Issued: at, Expires: at + 600, Nonce: "0123456789abcdef"}
}

func TestAssertion(t *testing.T) {
	s, v := testIssuer(t)
	a, err := v.Assertion(mustSign(t, s, FormatAssertion, testAssertion()))
	if err != nil {
		t.Fatal(err)
	}
	want := testAssertion()
	want.Service = "kario-account"
	if *a != want {
		t.Fatalf("got %+v, want %+v", *a, want)
	}
	issued := time.Unix(a.Issued, 0)
	for name, at := range map[string]time.Time{"issued": issued, "within the skew before": issued.Add(-AssertSkew),
		"expires": time.Unix(a.Expires, 0), "within the skew after": time.Unix(a.Expires, 0).Add(AssertSkew)} {
		if err := a.Current(at); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, at := range map[string]time.Time{"before the skew": issued.Add(-AssertSkew - time.Second),
		"after the skew": time.Unix(a.Expires, 0).Add(AssertSkew + time.Second)} {
		if err := a.Current(at); err == nil {
			t.Errorf("%s: holds", name)
		}
	}
}

// An assertion holds under its account service's root alone: a store's
// root, a licence key's certificate, a store's record are no assertion's,
// nor is an assertion a store's record.
func TestAssertionRefused(t *testing.T) {
	s, v := testIssuer(t)
	ls, lv := testSigner(t)
	good := mustSign(t, s, FormatAssertion, testAssertion())
	byLicenceKey, _ := sign(seedKey(2), FormatAssertion, []byte(mustBody(t, testAssertion())), ls.Cert)
	byLicenceKeyRaw, _ := json.Marshal(byLicenceKey)
	storeNamed, _ := sign(seedKey(4), FormatAccountKey, []byte(`{"store":"kario-account","pub":"`+b64.EncodeToString(seedKey(5).Public().(ed25519.PublicKey))+`","not_before":1,"not_after":2}`), nil)
	storeNamedRaw := strings.Replace(string(good), string(mustJSON(t, s.Cert)), string(mustJSON(t, storeNamed)), 1)
	cases := map[string][]byte{
		"signed by a licence key": byLicenceKeyRaw,
		"cert naming a store":     []byte(storeNamedRaw),
		"licence as assertion":    mustSign(t, ls, FormatLicence, testLicence()),
		"body changed":            []byte(strings.Replace(string(good), `acct-1`, `acct-2`, 1)),
	}
	for name, f := range map[string]func(a *Assertion){
		"ten minutes and more":  func(a *Assertion) { a.Expires = a.Issued + int64(MaxAssertion/time.Second) + 1 },
		"ends before it starts": func(a *Assertion) { a.Expires = a.Issued },
		"short nonce":           func(a *Assertion) { a.Nonce = "n1" },
		"audience with a path":  func(a *Assertion) { a.Audience = "https://store.kario.test/v1" },
		"audience upper case":   func(a *Assertion) { a.Audience = "https://Store.kario.test" },
		"audience no scheme":    func(a *Assertion) { a.Audience = "store.kario.test" },
		"audience in Unicode":   func(a *Assertion) { a.Audience = "https://b\u00fccher.example" },
		"audience without host": func(a *Assertion) { a.Audience = "http://:8793" },
		"no name":               func(a *Assertion) { a.Name = "" },
		"control in name":       func(a *Assertion) { a.Name = "a\nb" },
		"bad device":            func(a *Assertion) { a.Device = "a b" },
	} {
		a := testAssertion()
		f(&a)
		cases[name] = mustSign(t, s, FormatAssertion, a)
	}
	for name, raw := range cases {
		if _, err := v.Assertion(raw); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
	if _, err := (Verifier{Accounts: map[string]keyset.Set{"other": v.Accounts["kario-account"]}}).Assertion(good); !errors.Is(err, ErrUntrustedService) {
		t.Errorf("untrusted account service: %v", err)
	}
	if _, err := (Verifier{Roots: v.Accounts}).Assertion(good); !errors.Is(err, ErrUntrustedService) {
		t.Errorf("the service's root as a store's: %v", err)
	}
	if _, err := (Verifier{Roots: v.Accounts, Accounts: lv.Roots}).Licence(mustSign(t, ls, FormatLicence, testLicence())); !errors.Is(err, ErrUntrusted) {
		t.Errorf("a store's root as an account service's: %v", err)
	}
	if _, err := Parse(mustJSON(t, s.Cert)); err == nil {
		t.Error("an assertion key's certificate parsed as a record")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func mustBody(t *testing.T, a Assertion) string { return string(mustJSON(t, a)) }

// longestAudience is the longest origin, MaxAudience bytes: a host name as
// long as DNS has one, the dot after it, and a port; overAudience is a
// byte longer.
var (
	longestAudience = "https://" + strings.Repeat("a.", 127) + ":65535"
	overAudience    = "https://a" + strings.TrimPrefix(longestAudience, "https://")
)

func TestOrigin(t *testing.T) {
	for base, want := range map[string]string{
		"https://store.kario.test":          "https://store.kario.test",
		"https://Store.Kario.Test:443/v1/":  "https://store.kario.test",
		"HTTP://127.0.0.1:8793":             "http://127.0.0.1:8793",
		"http://127.0.0.1:80":               "http://127.0.0.1",
		"http://[::1]:8793/store":           "http://[::1]:8793",
		"https://store.kario.test:8443?x=1": "https://store.kario.test:8443",
		"http://store_1:8793":               "http://store_1:8793",
		longestAudience + "/v1":             longestAudience,
	} {
		if got, err := Origin(base); err != nil || got != want {
			t.Errorf("Origin(%q) = %q, %v; want %q", base, got, err, want)
		}
	}
	for _, base := range []string{"", "store.kario.test", "ftp://store.kario.test", "https://user@store.kario.test", "mailto:a@b", "https://",
		"http://:8793", "https://b\u00fccher.example", "http://[fe80::1%25eth0]:8793", overAudience, "http://a:" + strings.Repeat("0", MaxAudience)} {
		if got, err := Origin(base); err == nil {
			t.Errorf("Origin(%q) = %q", base, got)
		}
	}
}

// An assertion's audience is at most MaxAudience bytes, the longest
// origin Origin gives; one longer is refused without being quoted.
func TestAudienceLength(t *testing.T) {
	s, v := testIssuer(t)
	if len(longestAudience) != MaxAudience || len(overAudience) != MaxAudience+1 {
		t.Fatalf("the longest audience is %d bytes, the one over it %d", len(longestAudience), len(overAudience))
	}
	a := testAssertion()
	a.Audience = longestAudience
	if _, err := v.Assertion(mustSign(t, s, FormatAssertion, a)); err != nil {
		t.Errorf("the longest audience: %v", err)
	}
	for _, audience := range []string{overAudience, "https://" + strings.Repeat("a", 60<<10)} {
		a.Audience = audience
		if _, err := v.Assertion(mustSign(t, s, FormatAssertion, a)); err == nil || len(err.Error()) > 100 {
			t.Errorf("an audience of %d bytes: %.100v", len(audience), err)
		}
	}
}

func TestNonce(t *testing.T) {
	n := DeviceNonce(t0, "abc")
	if strings.Contains(n, "|") || NonceTime(n) != t0.Unix() || NonceTime("x:1") != 0 {
		t.Fatalf("nonce %q: %d", n, NonceTime(n))
	}
}

// A request's nonce names its method and path: it is no other request's,
// nor a phone's statement, and holds no "|" (keystore.CheckAttest).
func TestRequestNonce(t *testing.T) {
	n := RequestNonce(t0, "GET", "/v1/packages/com.example.paid/1.0", "r1")
	if strings.Contains(n, "|") || NonceTime(n) != 0 {
		t.Fatalf("nonce %q", n)
	}
	if at, err := RequestTime(n, "GET", "/v1/packages/com.example.paid/1.0"); err != nil || at != t0.Unix() {
		t.Fatalf("%d, %v", at, err)
	}
	for _, c := range []struct{ nonce, method, path string }{
		{n, "GET", "/v1/packages/com.example.other/1.0"},
		{n, "POST", "/v1/packages/com.example.paid/1.0"},
		{DeviceNonce(t0, "r1"), "GET", "/v1/packages/com.example.paid/1.0"},
		{n + ":x", "GET", "/v1/packages/com.example.paid/1.0"},
	} {
		if _, err := RequestTime(c.nonce, c.method, c.path); err == nil {
			t.Errorf("%q for %s %s: taken", c.nonce, c.method, c.path)
		}
	}
}

func TestDeviceChange(t *testing.T) {
	d := DeviceChange{Account: "alice@kario.test", Device: "PH-1", Action: DeviceRemove, Nonce: "n1", Time: t0.Unix()}
	got, err := ParseDeviceChange(d.Payload())
	if err != nil || *got != d {
		t.Fatalf("got %+v, %v", got, err)
	}
	for name, p := range map[string]string{
		"a statement":   Statement{Account: "a", App: "x.y", Quantity: 1, Nonce: "n", Time: 1}.Payload(),
		"other action":  DeviceChangePrefix + `{"account":"a","device":"d","action":"wipe","nonce":"n","time":1}`,
		"unknown field": DeviceChangePrefix + `{"account":"a","device":"d","action":"add","nonce":"n","time":1,"x":1}`,
		"data after":    d.Payload() + "{}",
		"no device":     DeviceChangePrefix + `{"account":"a","action":"add","nonce":"n","time":1}`,
	} {
		if _, err := ParseDeviceChange(p); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

func TestYuan(t *testing.T) {
	for fen, want := range map[int64]string{0: "¥0.00", 5: "¥0.05", 600: "¥6.00", 123456: "¥1234.56"} {
		if got := Yuan(fen); got != want {
			t.Errorf("Yuan(%d) = %q, want %q", fen, got, want)
		}
	}
}
