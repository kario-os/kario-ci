package merchant

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/pay"
)

func testKey(seed byte) ed25519.PrivateKey {
	s := make([]byte, ed25519.SeedSize)
	for i := range s {
		s[i] = seed
	}
	return ed25519.NewKeyFromSeed(s)
}

var cafe = pay.Order{Mchid: "M10086", Merchant: "Morning Light Cafe", App: "com.example.cafe", PrepayID: "pp_8a2f01",
	OutTradeNo: "CAFE-20261212-0001", Amount: 1800, Description: "Latte x1", Timestamp: 1797000000, Expire: 1797000900}

func signed(t *testing.T, key ed25519.PrivateKey, o pay.Order) string {
	t.Helper()
	s, err := SignOrder(key, o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// An order string signed by the merchant reads back as signed; the
// payment app's check takes it with the merchant's key.
func TestOrderRoundTrip(t *testing.T) {
	key := testKey(1)
	s := signed(t, key, cafe)
	if !strings.HasPrefix(s, pay.Scheme+".") || strings.Count(s, ".") != 2 || len(s) > pay.MaxOrder {
		t.Fatalf("order string %q", s)
	}
	want := cafe
	want.Currency, want.Serial = "CNY", Serial(key.Public().(ed25519.PublicKey))
	got, err := VerifyOrder(s, key.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	if got.Nonce == "" {
		t.Error("no nonce made")
	}
	want.Nonce = got.Nonce
	if got != want {
		t.Fatalf("verified %+v, want %+v", got, want)
	}
	if again := signed(t, key, cafe); again == s {
		t.Error("two orders signed alike: the nonce is not random")
	}
	if !got.Expired(time.Unix(cafe.Expire, 0)) || got.Expired(time.Unix(cafe.Expire-1, 0)) {
		t.Error("expiry")
	}
	if _, err := SignOrder(ed25519.PrivateKey("short"), cafe); err == nil {
		t.Error("signed with no key")
	}
}

// changed is s with its order JSON changed by edit, the merchant's
// signature kept.
func changed(t *testing.T, s string, edit func(m map[string]any)) string {
	t.Helper()
	parts := strings.Split(s, ".")
	raw, err := pay.B64.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	raw, _ = json.Marshal(m)
	return parts[0] + "." + pay.B64.EncodeToString(raw) + "." + parts[2]
}

// An order changed after its merchant signed it is refused, whichever
// field changed, and so is one another key signed: an app cannot pay a
// merchant's order with an amount of its own, nor make one up.
func TestChangedOrderIsRefused(t *testing.T) {
	key, other := testKey(1), testKey(2)
	pub := key.Public().(ed25519.PublicKey)
	s := signed(t, key, cafe)
	for name, edit := range map[string]func(map[string]any){
		"amount":       func(m map[string]any) { m["amount"] = 1 },
		"merchant":     func(m map[string]any) { m["merchant"] = "Evil Cafe" },
		"app":          func(m map[string]any) { m["app"] = "com.example.thief" },
		"mchid":        func(m map[string]any) { m["mchid"] = "M10087" },
		"prepay_id":    func(m map[string]any) { m["prepay_id"] = "pp_other" },
		"out_trade_no": func(m map[string]any) { m["out_trade_no"] = "CAFE-20261212-0002" },
		"expire":       func(m map[string]any) { m["expire"] = cafe.Expire + 86400 },
		"an extra key": func(m map[string]any) { m["to"] = "someone" },
	} {
		bad := changed(t, s, edit)
		if _, err := pay.ParseOrder(bad); err != nil {
			t.Fatalf("%s: the changed order does not even parse: %v", name, err)
		}
		if o, err := VerifyOrder(bad, pub); !errors.Is(err, pay.ErrSignature) {
			t.Errorf("%s changed: %+v, %v; want ErrSignature", name, o, err)
		}
	}
	if _, err := VerifyOrder(signed(t, other, cafe), pub); !errors.Is(err, pay.ErrSignature) {
		t.Errorf("another key's order: %v", err)
	}
	forged := changed(t, signed(t, other, cafe), func(m map[string]any) { m["serial"] = Serial(pub) })
	if _, err := VerifyOrder(forged, pub); !errors.Is(err, pay.ErrSignature) {
		t.Errorf("another key's order naming the merchant's key: %v", err)
	}
	parts := strings.Split(s, ".")
	sig, _ := pay.B64.DecodeString(parts[2])
	sig[0] ^= 1
	if _, err := VerifyOrder(parts[0]+"."+parts[1]+"."+pay.B64.EncodeToString(sig), pub); !errors.Is(err, pay.ErrSignature) {
		t.Errorf("a flipped bit: %v", err)
	}
	cheap := cafe
	cheap.Amount = 1
	theirs := strings.Split(signed(t, key, cheap), ".")
	if _, err := VerifyOrder(parts[0]+"."+parts[1]+"."+theirs[2], pub); !errors.Is(err, pay.ErrSignature) {
		t.Errorf("another order's signature: %v", err)
	}
	if _, err := VerifyOrder("kpay1.x.y", pub); !errors.Is(err, pay.ErrFormat) {
		t.Errorf("not an order: %v", err)
	}
}

// A notify signed by the provider's key verifies at the merchant and reads
// back; a changed body, another key, an old or future timestamp or a body
// that is not JSON do not.
func TestNotify(t *testing.T) {
	provider, other := testKey(3), testKey(4)
	pub := provider.Public().(ed25519.PublicKey)
	now := time.Unix(1797000100, 0)
	body, _ := json.Marshal(Notify{ID: "N1", Event: EventPaid, Mchid: cafe.Mchid, OutTradeNo: cafe.OutTradeNo,
		PrepayID: cafe.PrepayID, TransactionID: "T1", Amount: cafe.Amount, At: now.Unix()})
	h := http.Header{}
	SignNotify(h, provider, now, body)
	n, err := VerifyNotify(pub, h, body, now.Add(time.Minute))
	if err != nil || n.ID != "N1" || n.Event != EventPaid || n.OutTradeNo != cafe.OutTradeNo || n.Amount != 1800 {
		t.Fatalf("%+v %v", n, err)
	}
	if _, err := VerifyNotify(pub, h, []byte(strings.Replace(string(body), "1800", "18000", 1)), now); err == nil {
		t.Error("a changed body verified")
	}
	if _, err := VerifyNotify(other.Public().(ed25519.PublicKey), h, body, now); err == nil {
		t.Error("another key verified")
	}
	for _, at := range []time.Time{now.Add(NotifySkew), now.Add(-NotifySkew)} {
		if _, err := VerifyNotify(pub, h, body, at); err == nil {
			t.Errorf("verified %v away", at.Sub(now))
		}
	}
	forged := h.Clone()
	SignNotify(forged, other, now, body)
	forged.Set(HeaderSerial, Serial(pub))
	if _, err := VerifyNotify(pub, forged, body, now); err == nil {
		t.Error("another key's signature naming the provider's key verified")
	}
	plain := []byte("paid")
	SignNotify(h, provider, now, plain)
	if _, err := VerifyNotify(pub, h, plain, now); err == nil {
		t.Error("a body that is not JSON read as a notify")
	}
}
