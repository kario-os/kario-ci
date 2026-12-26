package main

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/pay"
	"github.com/kario-os/kario/ui"
)

// A mini-program's payment by order reaches the Shell as the host's
// intent.invoke "pay" with the program's name as origin (its identity,
// which the order must name) and the order and nothing else; the result
// reaches its callbacks with wx's errMsg: success for paid, fail with
// "cancel", the reason, or the system's refusal.
func TestPayOrder(t *testing.T) {
	s := startHost(t, jsProgram(t, "cafe", payJS, "payment"))
	index := s.open("cafe")
	ask := func(order string, data any, err string) {
		t.Helper()
		s.act(index.ID, "", "pay", order)
		m := s.req(ui.CapIntentInvoke)
		var args ui.IntentArgs
		_ = json.Unmarshal(m.Args, &args)
		if m.Origin != "cafe" || args != (ui.IntentArgs{Action: pay.Action, Payload: `{"order":"` + order + `"}`}) {
			t.Fatalf("the request: origin %q, %+v", m.Origin, args)
		}
		s.reply(m.Req, data, err)
	}
	result := func(status, reason string) ui.IntentRes {
		raw, _ := json.Marshal(pay.Result{Status: status, OutTradeNo: "CAFE-0001", PrepayID: "pp_1", App: "com.example.pay", Reason: reason, Trust: pay.TrustNotify})
		return ui.IntentRes{App: "com.example.pay", OK: status == pay.StatusPaid, Result: string(raw)}
	}
	ask("kpay1.a.b", result(pay.StatusPaid, ""), "")
	s.toast("paid pay:ok CAFE-0001 notify")
	ask("kpay1.c.d", result(pay.StatusCancelled, ""), "")
	s.toast("not paid pay:fail cancel")
	ask("kpay1.e.f", result(pay.StatusFailed, pay.ReasonTimeout), "")
	s.toast("not paid pay:fail timeout")
	ask("kpay1.g.h", nil, "the order is for com.phone.miniapp/tea, not for com.phone.miniapp/cafe")
	s.toast("not paid pay:fail the order is for com.phone.miniapp/tea")
}

// Without the "payment" permission a payment by order stops at the host.
func TestPayOrderNeedsPermission(t *testing.T) {
	s := startHost(t, jsProgram(t, "nopay", payJS))
	s.act(s.open("nopay").ID, "", "pay", "kpay1.a.b")
	s.toast("not paid pay:fail permission not declared by mini-program: payment")
	if n := s.count(ui.MsgReq); n != 0 {
		t.Fatalf("%d requests reached the Shell", n)
	}
}

// A payment whose mini-program's or merchant's name holds a "|" (an origin
// may, keystore.CheckIdentity; the merchant is the program's own text)
// pays. The system signs no prompt with one (keystore.CheckPrompt), so the
// host has it confirm, and its dialog shows, both names with the
// full-width bar (U+FF5C); the program's identity and the payload keep the
// names as they are, and the host's server check verifies. Before, the
// payment failed with the system's refusal.
func TestPayNamesWithBar(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	dir := t.TempDir()
	ks, err := keystore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	root, err := keystore.LoadRootPub(keystore.RootPubPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	app, _ := json.Marshal(map[string]any{"name": "Tea|House", "permissions": []string{"payment"}})
	s := startHost(t, testProgram(t, "tea", fstest.MapFS{"app.json": {Data: app}, "app.js": {Data: []byte(requestPayJS)}}))
	s.on(func(h *host) { h.root = root })
	s.act(s.open("tea").ID, "", "pay", "A|B")
	m := s.req(ui.CapAuthConfirm)
	var args ui.AuthConfirmArgs
	_ = json.Unmarshal(m.Args, &args)
	identity := testHostID + "/" + m.Origin
	p, _, err := ks.Confirm(identity, args.Key, args.Alg, args.Prompt, args.Payload, keystore.DefaultPIN)
	if err != nil {
		s.reply(m.Req, nil, err.Error())
		t.Fatalf("the system refused to confirm %q: %v", args.Prompt, err)
	}
	if want := "Mini-program \"Tea\uff5cHouse\" pays \"A\uff5cB\" ¥1.00"; m.Origin != "Tea|House" || args.Prompt != want {
		t.Errorf("origin %q, prompt %q; want the program's own name, and %q", m.Origin, args.Prompt, want)
	}
	var payload struct{ Merchant string }
	if err := json.Unmarshal([]byte(args.Payload), &payload); err != nil || payload.Merchant != "A|B" {
		t.Errorf("the payload %s: want the merchant as the program gave it", args.Payload)
	}
	if err := keystore.VerifyConfirm(root, p, identity, "mp-pay", args.Prompt, args.Payload); err != nil {
		t.Errorf("the confirmation does not verify: %v", err)
	}
	s.reply(m.Req, p, "")
	if got := s.toast("paid: "); !strings.HasSuffix(got, " verified true") {
		t.Errorf("the program heard %q", got)
	}
}

const requestPayJS = `
Page("index", {
  render: function () { return [ui.text("tea")]; },
  onAction: function (e) {
    phone.requestPayment({
      merchant: e.value,
      amount: 100,
      success: function (r) { phone.toast("paid: " + r.orderId + " verified " + r.verified); },
      fail: function (r) { phone.toast("failed: " + r.errMsg); },
    });
  },
});`

const payJS = `
Page("index", {
  render: function () { return [ui.text("cafe")]; },
  onAction: function (e) {
    phone.pay({
      orderStr: e.value,
      success: function (r) { phone.toast("paid " + r.errMsg + " " + r.out_trade_no + " " + r.trust); },
      fail: function (r) { phone.toast("not paid " + r.errMsg); },
    });
  },
});`
