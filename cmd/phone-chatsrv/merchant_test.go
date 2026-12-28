package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/examples/chat-sample/bot"
	"github.com/kario-os/kario/pay/merchant"
	"github.com/kario-os/kario/ui"
)

// registered is the key the registry file at path holds for the shop.
func registered(t *testing.T, path string) ed25519.PublicKey {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]registration
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatalf("the registry %s: %v", raw, err)
	}
	e := all[bot.ShopMchid]
	key, err := base64.StdEncoding.DecodeString(e.Key)
	if err != nil || len(key) != ed25519.PublicKeySize || e.Name != bot.ShopName {
		t.Fatalf("the shop's entry %+v (%v)", e, err)
	}
	return key
}

// The demo merchant signs its orders with a key of its own, made at its
// first start and kept; before an order it registers the key where the pay
// sample reads it (beside the other merchants there, and again once the
// file is gone: the pay sample's data cleared). The order is the shop's:
// its price, its name, made out to the app that asks.
func TestTheShopSignsItsOrdersWithItsOwnKey(t *testing.T) {
	dir, payDir := t.TempDir(), filepath.Join(t.TempDir(), "com.example.pay")
	reg := filepath.Join(payDir, "merchants.json")
	if err := os.MkdirAll(payDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(reg, []byte(`{"M2":{"name":"Other","key":"b3RoZXI="}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, _ := newServer(t)
	var err error
	if s.shop, err = openShop(dir, reg); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dir, merchantKeyFile)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("the key file: %v (%v)", st, err)
	}
	before := time.Now()
	rec := call(s.orders, `{"app":"com.example.chat","item":"latte"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("order: %d %s", rec.Code, rec.Body)
	}
	var got struct {
		Order      string `json:"order"`
		OutTradeNo string `json:"out_trade_no"`
		Amount     int64  `json:"amount"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	key := registered(t, reg)
	o, err := merchant.VerifyOrder(got.Order, key)
	if err != nil {
		t.Fatalf("the order does not verify with the registered key: %v", err)
	}
	latte, _ := bot.MenuItem("latte")
	if o.Mchid != bot.ShopMchid || o.Merchant != bot.ShopName || o.App != "com.example.chat" || o.Amount != latte.Price ||
		o.Description != latte.Name || o.OutTradeNo != got.OutTradeNo || got.Amount != latte.Price || o.Expired(before.Add(orderLife-time.Minute)) {
		t.Errorf("the order %+v, answered %+v", o, got)
	}
	raw, _ := os.ReadFile(reg)
	if st, err := os.Stat(reg); err != nil || st.Mode().Perm() != 0o644 || !containsKey(raw, "M2") {
		t.Errorf("the registry %s (%v, %v): the other merchant's entry is kept, all may read it", raw, st, err)
	}

	// The next start has the same key; the registry gone, the next order
	// puts it back.
	again, err := openShop(dir, reg)
	if err != nil {
		t.Fatal(err)
	}
	if !again.key.Equal(s.shop.key) {
		t.Error("a new key at the second start")
	}
	if err := os.RemoveAll(payDir); err != nil {
		t.Fatal(err)
	}
	s.shop = again
	rec = call(s.orders, `{"app":"com.phone.miniapp/Cafe","item":"americano"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("second order: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if o2, err := merchant.VerifyOrder(got.Order, registered(t, reg)); err != nil || o2.App != "com.phone.miniapp/Cafe" || o2.OutTradeNo == o.OutTradeNo {
		t.Errorf("the second order %+v (%v)", o2, err)
	}
}

func containsKey(raw []byte, k string) bool {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	_, ok := m[k]
	return ok
}

// Orders the shop does not take: an item it does not sell, an app that is
// no app; without a merchant key it takes none.
func TestTheShopRefuses(t *testing.T) {
	s, _ := newServer(t)
	if rec := call(s.orders, `{"app":"com.example.chat","item":"latte"}`); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("without a merchant key: %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	var err error
	if s.shop, err = openShop(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		body string
		code int
	}{
		{`{"app":"com.example.chat","item":"tea"}`, http.StatusBadRequest},
		{`{"app":"not an app","item":"latte"}`, http.StatusBadRequest},
		{`{"item":"latte"}`, http.StatusBadRequest},
		{`not json`, http.StatusBadRequest},
		{`{"app":"com.example.chat","item":"latte"}`, http.StatusOK},
	} {
		if rec := call(s.orders, c.body); rec.Code != c.code {
			t.Errorf("%s: %d %s, want %d", c.body, rec.Code, rec.Body, c.code)
		}
	}
}

// A mini-program orders a cart through its host (phone.request): the order
// is made out to the identity the host names in its header, whatever the
// body says, at the shop's prices; a cart off the menu, or of a count out
// of bounds, is refused.
func TestTheShopTakesAMiniProgramsCart(t *testing.T) {
	s, _ := newServer(t)
	var err error
	if s.shop, err = openShop(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	const from = "com.phone.miniapp/\u6668\u5149\u5496\u5561\u70b9\u9910"
	hosted := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/v1/orders", strings.NewReader(body))
		r.Header.Set(ui.HeaderMiniProgram, "com.phone.miniapp/%E6%99%A8%E5%85%89%E5%92%96%E5%95%A1%E7%82%B9%E9%A4%90")
		s.orders(rec, r)
		return rec
	}
	rec := hosted(`{"items":{"latte":2,"croissant":1}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("order: %d %s", rec.Code, rec.Body)
	}
	var got struct {
		Order  string `json:"order"`
		Amount int64  `json:"amount"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	o, err := merchant.VerifyOrder(got.Order, s.shop.key.Public().(ed25519.PublicKey))
	latte, _ := bot.MenuItem("latte")
	croissant, _ := bot.MenuItem("croissant")
	if err != nil || o.App != from || o.Amount != 2*latte.Price+croissant.Price || got.Amount != o.Amount ||
		o.Description != latte.Name+"×2 + "+croissant.Name {
		t.Fatalf("the order %+v (%v)", o, err)
	}
	for _, body := range []string{
		`{"app":"com.phone.miniapp/Tea","items":{"latte":1}}`,
		`{"items":{"tea":1}}`,
		`{"items":{"latte":0}}`,
		`{"items":{"latte":100}}`,
		`{"items":{}}`,
		`{"item":"latte","items":{"latte":1}}`,
	} {
		if rec := hosted(body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want %d", body, rec.Code, rec.Body, http.StatusBadRequest)
		}
	}
	if rec := hosted(`{"app":"` + from + `","item":"latte"}`); rec.Code != http.StatusOK {
		t.Errorf("the same app in the body: %d %s", rec.Code, rec.Body)
	}
}

// A key file that holds no key is kept aside and a new key made, kept from
// then on: the chat server keeps taking orders.
func TestADamagedMerchantKeyIsKeptAside(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, merchantKeyFile)
	if err := os.WriteFile(path, []byte("half a ke"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh, err := openShop(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(path + ".damaged"); err != nil || string(raw) != "half a ke" {
		t.Errorf("the damaged file: %q (%v)", raw, err)
	}
	again, err := openShop(dir, "")
	if err != nil || !again.key.Equal(sh.key) {
		t.Errorf("the new key is not kept (%v)", err)
	}
}
