package pay_test

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kario-os/kario/pay"
	"github.com/kario-os/kario/pay/merchant"
)

var cafe = pay.Order{Mchid: "M10086", Merchant: "Morning Light Cafe", App: "com.example.cafe", PrepayID: "pp_8a2f01",
	OutTradeNo: "CAFE-20261212-0001", Amount: 1800, Description: "Latte x1", Timestamp: 1797000000, Expire: 1797000900}

func signed(t *testing.T, o pay.Order) (string, ed25519.PrivateKey) {
	t.Helper()
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	s, err := merchant.SignOrder(key, o)
	if err != nil {
		t.Fatal(err)
	}
	return s, key
}

// What is not an order string, or holds a field out of bounds, is refused
// before any signature is looked at; the merchant cannot sign such either.
func TestOrderFormat(t *testing.T) {
	s, key := signed(t, cafe)
	if o, err := pay.ParseOrder(s); err != nil || o.Amount != cafe.Amount || o.App != cafe.App || o.Currency != "CNY" {
		t.Fatalf("%+v %v", o, err)
	}
	mp := cafe
	mp.App = "com.phone.miniapp/\u6668\u5149\u5496\u5561"
	if s, _ := signed(t, mp); s == "" {
		t.Error("a mini-program's order")
	}
	parts := strings.Split(s, ".")
	for name, bad := range map[string]string{
		"empty":            "",
		"another scheme":   "kpay2." + parts[1] + "." + parts[2],
		"two parts":        parts[0] + "." + parts[1],
		"four parts":       s + ".x",
		"padded base64":    parts[0] + "." + parts[1] + "=." + parts[2],
		"standard base64":  parts[0] + "." + parts[1] + "+." + parts[2],
		"a short sig":      parts[0] + "." + parts[1] + "." + parts[2][:20],
		"a JSON array":     parts[0] + "." + pay.B64.EncodeToString([]byte(`[1]`)) + "." + parts[2],
		"two JSON objects": parts[0] + "." + pay.B64.EncodeToString([]byte(`{"amount":1}{}`)) + "." + parts[2],
		"too long":         parts[0] + "." + strings.Repeat("A", pay.MaxOrder) + "." + parts[2],
	} {
		if _, err := pay.ParseOrder(bad); !errors.Is(err, pay.ErrFormat) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, edit := range map[string]func(o *pay.Order){
		"no merchant":           func(o *pay.Order) { o.Merchant = "" },
		"a reversed merchant":   func(o *pay.Order) { o.Merchant = "Cafe \u202e00.81" },
		"a long merchant":       func(o *pay.Order) { o.Merchant = strings.Repeat("\u5496", 65) },
		"no amount":             func(o *pay.Order) { o.Amount = 0 },
		"a negative amount":     func(o *pay.Order) { o.Amount = -1800 },
		"too large an amount":   func(o *pay.Order) { o.Amount = pay.MaxAmount + 1 },
		"no app":                func(o *pay.Order) { o.App = "" },
		"an app path":           func(o *pay.Order) { o.App = "../com.example.cafe" },
		"a mini-program path":   func(o *pay.Order) { o.App = "com.phone.miniapp/a/b" },
		"no mini-program":       func(o *pay.Order) { o.App = "com.phone.miniapp/" },
		"a bad mchid":           func(o *pay.Order) { o.Mchid = "M 1" },
		"no prepay id":          func(o *pay.Order) { o.PrepayID = "" },
		"a bad order number":    func(o *pay.Order) { o.OutTradeNo = "CAFE 1" },
		"a lower-case currency": func(o *pay.Order) { o.Currency = "cny" },
		"a digit in currency":   func(o *pay.Order) { o.Currency = "C1Y" },
		"a control character":   func(o *pay.Order) { o.Description = "Latte\n" },
		"expired at signing":    func(o *pay.Order) { o.Expire = o.Timestamp },
		"no timestamp":          func(o *pay.Order) { o.Timestamp = 0 },
		"a bad nonce":           func(o *pay.Order) { o.Nonce = "a-b" },
	} {
		o := cafe
		edit(&o)
		if _, err := merchant.SignOrder(key, o); err == nil {
			t.Errorf("%s: signed", name)
		}
		o.Serial = merchant.Serial(key.Public().(ed25519.PublicKey))
		if o.Currency == "" {
			o.Currency = "CNY"
		}
		if o.Nonce == "" {
			o.Nonce = "n1"
		}
		raw, _ := json.Marshal(o)
		if _, err := pay.ParseOrder(parts[0] + "." + pay.B64.EncodeToString(raw) + "." + parts[2]); !errors.Is(err, pay.ErrFormat) {
			t.Errorf("%s: parsed (%v)", name, err)
		}
	}
}

// An H5 cashier's order names its page's https origin, nothing looser;
// a payment link, of a scheme or https, carries one order string in its
// query, which LinkOrder reads out.
func TestLinkOrder(t *testing.T) {
	h5 := cafe
	h5.App = "https://shop.example.com"
	s, key := signed(t, h5)
	if o, err := pay.ParseOrder(s); err != nil || o.App != "https://shop.example.com" {
		t.Fatalf("%+v %v", o, err)
	}
	h5.App = "https://shop.example.com:8443"
	if _, err := merchant.SignOrder(key, h5); err != nil {
		t.Errorf("an origin with a port: %v", err)
	}
	for _, app := range []string{"http://shop.example.com", "https://Shop.example.com", "https://shop.example.com/pay", "https://localhost",
		"https://shop..example.com", "https://shop.example.com.", "https://-shop.example.com", "https://a@shop.example.com",
		"https://shop.example.com:0443", "https://shop.example.com:+443", "https://shop.example.com:65536", "https://shop.example.com:", "https://"} {
		h5.App = app
		if _, err := merchant.SignOrder(key, h5); err == nil {
			t.Errorf("an order for %q signed", app)
		}
	}
	for _, link := range []string{"examplepay:pay?order=" + s, "https://pay.example.com/kpay?from=cart&order=" + s} {
		if got, ok := pay.LinkOrder(link); !ok || got != s {
			t.Errorf("%s: %q %v", link, got, ok)
		}
	}
	for _, link := range []string{"examplepay:pay", "examplepay:pay?order=", "examplepay:pay?order=x", "examplepay:pay?order=" + s + "&order=" + s,
		"examplepay:pay?order=%zz", "examplepay:pay?order=" + s + strings.Repeat("A", pay.MaxOrder), "examplepay:pay#order=" + s} {
		if got, ok := pay.LinkOrder(link); ok {
			t.Errorf("%.60s: read %.40q", link, got)
		}
	}
}

// The payload the payment app gets holds the order and nothing else the
// caller put beside it; a payload without an order is an app's own.
func TestRequested(t *testing.T) {
	s, _ := signed(t, cafe)
	raw, _ := json.Marshal(map[string]any{"order": s, "amount": 1, "to": "thief", "memo": "cheap"})
	o, normal, ok, err := pay.Requested(string(raw))
	if err != nil || !ok || o.Amount != 1800 || normal != `{"order":"`+s+`"}` {
		t.Fatalf("%+v %q %v %v", o, normal, ok, err)
	}
	for _, old := range []string{`{"to":"Zhang","amount":1000,"memo":"lunch"}`, ``, `not json`, `{"order":null}`} {
		if _, _, ok, err := pay.Requested(old); ok || err != nil {
			t.Errorf("%q: ok %v, %v", old, ok, err)
		}
	}
	for _, bad := range []string{`{"order":""}`, `{"order":"kpay1.x.y"}`} {
		if _, _, ok, err := pay.Requested(bad); !ok || !errors.Is(err, pay.ErrFormat) {
			t.Errorf("%q: ok %v, %v", bad, ok, err)
		}
	}
}

// The caller hears paid only when the payment app said ok, cancelled only
// when it said so, failed otherwise; the order numbers are always the
// order's, and the reason is cut to size and cleaned.
func TestAnswered(t *testing.T) {
	o := cafe
	for _, c := range []struct {
		ok                  bool
		reply, want, reason string
	}{
		{true, ``, pay.StatusPaid, ""},
		{true, `{"status":"paid"}`, pay.StatusPaid, ""},
		{true, `{"status":"cancelled"}`, pay.StatusFailed, ""},
		{false, `{"status":"cancelled"}`, pay.StatusCancelled, ""},
		{false, `{"status":"paid"}`, pay.StatusFailed, ""},
		{false, `{"status":"failed","reason":"Insufficient\u202e balance\n"}`, pay.StatusFailed, "Insufficient balance"},
		{false, `not json`, pay.StatusFailed, ""},
	} {
		r := o.Answered("com.example.pay", c.ok, c.reply)
		if r.Status != c.want || r.OutTradeNo != o.OutTradeNo || r.PrepayID != o.PrepayID || r.App != "com.example.pay" ||
			r.Trust != pay.TrustNotify || r.Reason != c.reason {
			t.Errorf("ok %v, %s: %+v", c.ok, c.reply, r)
		}
	}
	long, _ := json.Marshal(pay.Answer{Status: pay.StatusFailed, Reason: strings.Repeat("\u4f59", 300)})
	if r := o.Answered("w", false, string(long)); len([]rune(r.Reason)) != 200 {
		t.Errorf("a long reason kept %d characters", len([]rune(r.Reason)))
	}
	raw, _ := json.Marshal(o.Result("w", pay.StatusFailed, pay.ReasonTimeout))
	if r, err := pay.ParseResult(string(raw)); err != nil || r.Status != pay.StatusFailed || r.Reason != pay.ReasonTimeout || r.Trust != pay.TrustNotify {
		t.Errorf("%+v %v", r, err)
	}
	for _, bad := range []string{``, `{}`, `[]`} {
		if _, err := pay.ParseResult(bad); err == nil {
			t.Errorf("%q read as a result", bad)
		}
	}
}
