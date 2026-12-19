package main

import (
	"encoding/json"
	"testing"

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
