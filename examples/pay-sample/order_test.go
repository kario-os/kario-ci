package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/pay"
	"github.com/kario-os/kario/pay/merchant"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

func merchantKey(seed byte) ed25519.PrivateKey {
	s := make([]byte, ed25519.SeedSize)
	s[0] = seed
	return ed25519.NewKeyFromSeed(s)
}

var cafeOrder = pay.Order{Mchid: "M10086", Merchant: "Morning Light Cafe", App: "com.example.cafe", PrepayID: "pp_1",
	OutTradeNo: "CAFE-0001", Amount: 1800, Description: "Latte", Timestamp: 1797000000, Expire: 1797000900}

// edited is order string s with its order changed by edit and the
// merchant's signature kept.
func edited(t *testing.T, s string, edit func(m map[string]any)) string {
	t.Helper()
	parts := strings.Split(s, ".")
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	raw, _ = json.Marshal(m)
	return parts[0] + "." + base64.RawURLEncoding.EncodeToString(raw) + "." + parts[2]
}

// The wallet pays an order only from a merchant its server knows, as the
// merchant signed it, for the app that handed it over: an app cannot pay
// a merchant's order with an amount of its own, nor another app's order.
func TestCheckOrder(t *testing.T) {
	saved := merchants
	t.Cleanup(func() { merchants = saved })
	key := merchantKey(1)
	merchants = map[string]ed25519.PublicKey{"M10086": key.Public().(ed25519.PublicKey)}
	sign := func(o pay.Order, k ed25519.PrivateKey) string {
		s, err := merchant.SignOrder(k, o)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	now := time.Unix(1797000100, 0)
	good := sign(cafeOrder, key)
	o, why, text := checkOrder(good, "com.example.cafe", merchants, now, 102400)
	if why != "" || text != "" || o.Amount != 1800 || o.Merchant != "Morning Light Cafe" || o.OutTradeNo != "CAFE-0001" {
		t.Fatalf("%+v %q %q", o, why, text)
	}
	stranger := cafeOrder
	stranger.Mchid = "M99999"
	dollars := cafeOrder
	dollars.Currency = "USD"
	for name, c := range map[string]struct {
		order, from string
		at          time.Time
		balance     int
		want        string
	}{
		// The thief's app hands over the cafe's order, made out to itself
		// and cheaper: the system lets it through (it names the thief),
		// the merchant's signature does not.
		"its own amount": {edited(t, good, func(m map[string]any) { m["app"], m["amount"] = "com.example.thief", 1 }),
			"com.example.thief", now, 102400, whySigned},
		"another merchant's name": {edited(t, good, func(m map[string]any) { m["merchant"] = "Thief Ltd" }), "com.example.cafe", now, 102400, whySigned},
		"another key":             {sign(cafeOrder, merchantKey(2)), "com.example.cafe", now, 102400, whySigned},
		"another app's order":     {good, "com.example.thief", now, 102400, whyInvalid},
		"an unknown merchant":     {sign(stranger, key), "com.example.cafe", now, 102400, whyMerchant},
		"not in yuan":             {sign(dollars, key), "com.example.cafe", now, 102400, whyInvalid},
		"expired":                 {good, "com.example.cafe", time.Unix(cafeOrder.Expire, 0), 102400, whyExpired},
		"over the balance":        {good, "com.example.cafe", now, 1799, whyBalance},
		"not an order":            {"kpay1.x.y", "com.example.cafe", now, 102400, whyInvalid},
	} {
		if o, why, _ := checkOrder(c.order, c.from, merchants, c.at, c.balance); why != c.want {
			t.Errorf("%s: %+v, %q; want %q", name, o, why, c.want)
		}
	}
}

// A merchant that registered with the sample's server (its key in the
// data directory's merchants file, as the demo merchant writes it) is
// known: its orders are paid; the file's other entries, one without a key
// and a merchant that is not there, are not. An order handed over by
// another app opens the request page only once its merchant registered.
func TestRegisteredMerchant(t *testing.T) {
	saved := merchants
	t.Cleanup(func() { merchants = saved })
	merchants = map[string]ed25519.PublicKey{}
	dir := t.TempDir()
	key := merchantKey(1)
	o := cafeOrder
	o.Timestamp, o.Expire = time.Now().Unix()-60, time.Now().Unix()+900
	s, err := merchant.SignOrder(key, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, why, _ := checkOrder(s, "com.example.cafe", known(dir), time.Now(), 102400); why != whyMerchant {
		t.Fatalf("before it registered: %q, want %q", why, whyMerchant)
	}
	pub := base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
	reg := `{"M10086": {"name": "Morning Light Cafe", "key": "` + pub + `"}, "M2": {"name": "No key", "key": "bm8ga2V5"}}`
	if err := os.WriteFile(filepath.Join(dir, merchantsFile), []byte(reg), 0o644); err != nil {
		t.Fatal(err)
	}
	keys := known(dir)
	if _, ok := keys["M2"]; ok || len(merchants) != 0 {
		t.Errorf("known %v, merchants %v: an entry without a key is none, and the file adds to no one else's map", keys, merchants)
	}
	if got, why, _ := checkOrder(s, "com.example.cafe", keys, time.Now(), 102400); why != "" || got.OutTradeNo != "CAFE-0001" {
		t.Fatalf("once registered: %+v, %q", got, why)
	}
	stranger := o
	stranger.Mchid = "M99999"
	s2, _ := merchant.SignOrder(key, stranger)
	if _, why, _ := checkOrder(s2, "com.example.cafe", keys, time.Now(), 102400); why != whyMerchant {
		t.Errorf("a merchant the file does not name: %q, want %q", why, whyMerchant)
	}

	t.Setenv("PHONE_DATA_DIR", dir)
	payload, _ := json.Marshal(pay.Request{Order: s})
	raw, _ := json.Marshal(ui.Intent{ID: "i1", Action: pay.Action, Payload: string(payload), From: "com.example.cafe", FromName: "Cafe"})
	did, pages := walletDid(t, func(w *wallet) { w.open(ui.IntentPrefix + string(raw)) })
	if !slices.Equal(did, []string{"asked"}) || !strings.Contains(pages[0], tr.T("Signed by merchant %s", "M10086")) {
		t.Fatalf("the wallet did %q: %v", did, pages)
	}
}

// An H5 cashier's payment link (examplepay:, which the manifest declares)
// opens the order in the wallet when the order is for the page's origin,
// as the system says it; nobody is answered when the user leaves it. A
// link without an order, or with another site's, says why and opens
// nothing.
func TestPaymentLink(t *testing.T) {
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Links []string `json:"links"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || !slices.Contains(m.Links, "examplepay:") {
		t.Fatalf("the manifest's links: %v (%v)", m.Links, err)
	}
	saved := merchants
	t.Cleanup(func() { merchants = saved })
	key := merchantKey(1)
	merchants = map[string]ed25519.PublicKey{"M10086": key.Public().(ed25519.PublicKey)}
	h5 := cafeOrder
	h5.App, h5.Timestamp, h5.Expire = "https://shop.example.com", time.Now().Unix()-60, time.Now().Unix()+900
	s, err := merchant.SignOrder(key, h5)
	if err != nil {
		t.Fatal(err)
	}
	const from = "Web page shop.example.com"
	link := func(url, origin string) string {
		raw, _ := json.Marshal(ui.Link{URL: url, From: origin, FromName: from})
		return ui.LinkPrefix + string(raw)
	}
	got, pages := walletDid(t, func(w *wallet) {
		w.open(link("examplepay:pay", "https://shop.example.com"))
		w.open(link("examplepay:pay?order="+s, "https://other.example.com"))
		w.open(link("examplepay:pay?order="+s, "https://shop.example.com"))
		w.answer(pay.StatusCancelled, "", "")
	})
	want := []string{tr.T("This link has no payment in it"), tr.T("The payment “%s” asked for is not valid; nothing was paid", from), "asked"}
	if !slices.Equal(got, want) {
		t.Fatalf("the wallet did %q, want %q", got, want)
	}
	if !strings.Contains(pages[0], "Morning Light Cafe") || !strings.Contains(pages[0], from) {
		t.Errorf("the order's page: %s", pages[0])
	}
}

// A merchant's NFC tag holds its fixed code in an examplepay: link: the
// wallet asks to confirm the payee and amount, as when the code is
// scanned. Only a link the system says is from a tag: a web page's link
// must carry an order made out to the page, and an H5 cashier's order
// copied onto a tag is not paid.
func TestTagPaymentCode(t *testing.T) {
	saved := merchants
	t.Cleanup(func() { merchants = saved })
	key := merchantKey(1)
	merchants = map[string]ed25519.PublicKey{"M10086": key.Public().(ed25519.PublicKey)}
	h5 := cafeOrder
	h5.App, h5.Timestamp, h5.Expire = "https://shop.example.com", time.Now().Unix()-60, time.Now().Unix()+900
	s, err := merchant.SignOrder(key, h5)
	if err != nil {
		t.Fatal(err)
	}
	const tag = "NFC tag"
	link := func(url, from string) string {
		raw, _ := json.Marshal(ui.Link{URL: url, From: from, FromName: tag})
		return ui.LinkPrefix + string(raw)
	}
	const code = "examplepay:pay?code=PAY|M10086|Morning Light Cafe|1500"
	got, pages := walletDid(t, func(w *wallet) {
		w.open(link(code, ui.LinkFromTag))
		w.open(link(code, "https://shop.example.com"))
		w.open(link("examplepay:pay?code=PAY|M10086", ui.LinkFromTag))
		w.open(link("examplepay:pay?order="+s, ui.LinkFromTag))
	})
	none := tr.T("This link has no payment in it")
	want := []string{"confirm", none, none, tr.T("The payment “%s” asked for is not valid; nothing was paid", tag)}
	if !slices.Equal(got, want) {
		t.Fatalf("the wallet did %q, want %q", got, want)
	}
	for _, part := range []string{"Morning Light Cafe", "M10086", yuan(1500), tr.T("Confirm payment")} {
		if !strings.Contains(pages[0], part) {
			t.Errorf("the confirmation lacks %q: %s", part, pages[0])
		}
	}
}

// walletDid runs a wallet against a stand-in Shell, calls do once it
// started, and returns what it did: each toast's text and each pushed
// page's ID, and the pages as JSON. Nobody waits for a link's payment: an
// intent reply fails the test.
func walletDid(t *testing.T, do func(w *wallet)) (did, pages []string) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	defer shell.Close()
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	a, err := sdk.New()
	if err != nil {
		t.Fatal(err)
	}
	w := &wallet{app: a, balance: 102400}
	a.OnStart = func(string) {
		do(w)
		a.Toast("end")
	}
	go func() { _ = a.Run() }()
	for {
		var msg ui.Msg
		if err := shell.Recv(&msg); err != nil {
			t.Fatal(err)
		}
		switch {
		case msg.T == ui.MsgHello:
			_ = shell.Send(ui.Msg{T: ui.MsgStart})
		case msg.T == ui.MsgToast && msg.Text == "end":
			return did, pages
		case msg.T == ui.MsgToast:
			did = append(did, msg.Text)
		case msg.T == ui.MsgPush:
			page, _ := json.Marshal(msg.Screen)
			did, pages = append(did, msg.Screen.ID), append(pages, string(page))
		case msg.T == ui.MsgReq && msg.Cap == ui.CapIntentReply:
			t.Fatalf("answered a link: %s", msg.Args)
		}
	}
}

// The request page shows the merchant, amount, description and order
// number the merchant signed, and says it was signed; what the user
// confirms carries the merchant's numbers.
func TestAskedScreenShowsTheSignedOrder(t *testing.T) {
	w := &wallet{balance: 102400, asked: &ui.Intent{FromName: "Cafe"}, askedOrder: merchantOrder("I1", cafeOrder), byOrder: true}
	raw, _ := json.Marshal(w.askedScreen())
	page := string(raw)
	for _, want := range []string{"Morning Light Cafe", yuan(1800), "Latte", "CAFE-0001", tr.T("Signed by merchant %s", "M10086")} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q: %s", want, page)
		}
	}
	confirmed, _ := json.Marshal(w.askedOrder)
	for _, want := range []string{`"mchid":"M10086"`, `"out_trade_no":"CAFE-0001"`, `"prepay_id":"pp_1"`, `"amount":1800`} {
		if !strings.Contains(string(confirmed), want) {
			t.Errorf("what the user confirms lacks %s: %s", want, confirmed)
		}
	}
}
