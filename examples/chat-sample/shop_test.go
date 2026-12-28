package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kario-os/kario/pay"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// The shop page orders at the chat server for this app, hands the system
// the order string the server made as it is (no text of the app's own),
// and says how the payment went: paid, cancelled, failed, or not handed
// over.
func TestShopOrdersAndPays(t *testing.T) {
	t.Setenv("PHONE_APP_ID", "com.example.chat")
	var mu sync.Mutex
	var asked []map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/orders" || body["item"] == "tea" {
			http.Error(w, "no such item", http.StatusBadRequest)
			return
		}
		mu.Lock()
		asked = append(asked, body)
		n := len(asked)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"order": fmt.Sprintf("kpay1.order%d.sig", n), "out_trade_no": fmt.Sprintf("CAFE%d", n), "amount": 1800})
	}))
	t.Cleanup(srv.Close)
	c, shell, msgs := started(t)
	c.app.Post(func() {
		c.srv, c.http = srv.URL, srv.Client()
		c.action(sdk.ActionEvent{Screen: "list", Action: "shop"})
	})
	page := until(t, msgs, "no shop page", func(m ui.Msg) bool { return m.T == ui.MsgPush && m.Screen != nil && m.Screen.ID == "shop" })
	var latte *ui.Node
	for i, n := range page.Screen.Body {
		if n.ID == "buy:latte" {
			latte = &page.Screen.Body[i]
		}
	}
	if latte == nil || latte.Trailing != "¥18.00" || len(latte.Actions) != 1 || latte.Actions[0].ID != "buy" || !latte.Actions[0].Primary {
		t.Fatalf("the shop page: %+v", page.Screen.Body)
	}

	for i, step := range []struct {
		res  pay.Result
		err  string
		want string
	}{
		{res: pay.Result{Status: pay.StatusPaid, OutTradeNo: "CAFE1"}, want: tr.T("✓ Paid · order %s", "CAFE1")},
		{res: pay.Result{Status: pay.StatusCancelled, OutTradeNo: "CAFE2"}, want: tr.T("Not paid: you cancelled order %s", "CAFE2")},
		{res: pay.Result{Status: pay.StatusFailed, OutTradeNo: "CAFE3", Reason: "expired"}, want: tr.T("Not paid: order %s failed (%s)", "CAFE3", "expired")},
		{err: "no payment app", want: tr.T("Not paid: %v", "no payment app")},
	} {
		c.app.Post(func() { c.action(sdk.ActionEvent{Screen: "shop", Node: "buy:latte", Action: "buy"}) })
		req := until(t, msgs, "no intent.invoke", func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapIntentInvoke })
		var args ui.IntentArgs
		_ = json.Unmarshal(req.Args, &args)
		payload, _ := json.Marshal(pay.Request{Order: fmt.Sprintf("kpay1.order%d.sig", i+1)})
		if args.Action != pay.Action || args.Payload != string(payload) || args.What != "" {
			t.Fatalf("order %d handed over as %+v, want the payload %s alone", i+1, args, payload)
		}
		if step.err != "" {
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, Err: step.err})
		} else {
			res, _ := json.Marshal(step.res)
			data, _ := json.Marshal(ui.IntentRes{App: "com.example.pay", OK: step.res.Status == pay.StatusPaid, Result: string(res)})
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: data})
		}
		until(t, msgs, "the shop page does not say "+step.want, func(m ui.Msg) bool {
			return m.T == ui.MsgUpdate && m.Screen != nil && m.Screen.ID == "shop" && shows(m, step.want)
		})
	}
	mu.Lock()
	if len(asked) != 4 || asked[0]["app"] != "com.example.chat" || asked[0]["item"] != "latte" {
		t.Errorf("the server was asked %v", asked)
	}
	mu.Unlock()

	c.app.Post(func() { c.action(sdk.ActionEvent{Screen: "shop", Node: "buy:tea", Action: "buy"}) })
	until(t, msgs, "a refused order is not said", func(m ui.Msg) bool {
		return m.T == ui.MsgToast && strings.HasPrefix(m.Text, tr.T("The shop cannot take the order: %v", "")) && strings.Contains(m.Text, "no such item")
	})
	c.app.Post(func() {
		c.srv = ""
		c.action(sdk.ActionEvent{Screen: "shop", Node: "buy:latte", Action: "buy"})
	})
	until(t, msgs, "no server is not said", func(m ui.Msg) bool {
		return m.T == ui.MsgToast && m.Text == tr.T("The shop needs the chat server")
	})
}
