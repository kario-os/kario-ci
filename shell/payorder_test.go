package shell

import (
	"crypto/ed25519"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/pay"
	"github.com/kario-os/kario/pay/merchant"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// payShell is the Shell with a merchant's app, the mini-program host and
// two payment apps, the wallet first in order, and a phone-nfcd naming
// def the default payment app ("-": no nfcd).
type payShell struct {
	*locTest
	cafe, host, wallet, bank *App
	key                      ed25519.PrivateKey
}

func newPayShell(t *testing.T, def string) *payShell {
	lt, _ := stCore(t)
	app := func(id, name string, order int, pays bool) *App {
		a := &App{M: &Manifest{ID: id, Name: name, Order: order}, running: true, ready: true, out: make(chan outbound, 64)}
		if pays {
			a.M.Intents = []IntentDecl{{Action: pay.Action, Label: "Pay"}}
		}
		lt.c.apps = append(lt.c.apps, a)
		return a
	}
	s := &payShell{locTest: lt, cafe: app("com.example.cafe", "Cafe", 10, false), host: app("com.phone.miniapp", "Mini programs", 11, false),
		wallet: app("com.example.pay", "Wallet", 1, true), bank: app("com.example.bank", "Bank", 2, true),
		key: ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))}
	lt.c.cfg.RunDir = t.TempDir()
	lt.c.broker.clients = map[string]*wire.Client{}
	if def != "-" {
		if _, err := wire.ServeHub(filepath.Join(lt.c.cfg.RunDir, svc.NfcdSock), func(method string, _ json.RawMessage) (any, error) {
			return ui.NFCState{DefaultPayment: def}, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// order is the merchant's order for app, signed.
func (s *payShell) order(app string) string {
	s.t.Helper()
	o, err := merchant.SignOrder(s.key, pay.Order{Mchid: "M10086", Merchant: "Morning Light Cafe", App: app, PrepayID: "pp_1",
		OutTradeNo: "CAFE-0001", Amount: 1800, Timestamp: 1797000000, Expire: 1797000900})
	if err != nil {
		s.t.Fatal(err)
	}
	return o
}

type payAnswer struct {
	done bool
	res  ui.IntentRes
	err  error
}

// invoke is a's (or its mini-program origin's) intent.invoke "pay" with
// payload, and a description the chooser must not show for an order.
func (s *payShell) invoke(a *App, origin string, payload any) *payAnswer {
	raw, _ := json.Marshal(payload)
	ans := &payAnswer{}
	s.c.invokeIntent(a, origin, ui.IntentArgs{Action: pay.Action, Payload: string(raw), What: "pay 0.01"}, func(v any, err error) {
		ans.res, _ = v.(ui.IntentRes)
		ans.done, ans.err = true, err
	})
	return ans
}

// opened waits until a is opened with an intent.
func (s *payShell) opened(a *App) ui.Intent {
	s.t.Helper()
	var in ui.Intent
	s.pump(a.M.ID+" opened with an intent", func() bool { return openedWith(s.t, a, &in) })
	return in
}

func openedWith(t *testing.T, a *App, in *ui.Intent) bool {
	t.Helper()
	for {
		m, ok := next(a)
		if !ok {
			return false
		}
		if m.T == ui.MsgEvent && m.Event == ui.EventOpen && strings.HasPrefix(m.Value, ui.IntentPrefix) {
			if err := json.Unmarshal([]byte(m.Value[len(ui.IntentPrefix):]), in); err != nil {
				t.Fatal(err)
			}
			return true
		}
	}
}

// chooser waits for the list of payment apps.
func (s *payShell) chooser() *shareOverlay {
	s.t.Helper()
	var o *shareOverlay
	s.pump("the chooser", func() bool {
		var ok bool
		o, ok = overlayOf[*shareOverlay](s.c)
		return ok
	})
	return o
}

func (s *payShell) result(ans *payAnswer) pay.Result {
	s.t.Helper()
	if !ans.done || ans.err != nil {
		s.t.Fatalf("the caller got %+v", ans)
	}
	r, err := pay.ParseResult(ans.res.Result)
	if err != nil {
		s.t.Fatal(err)
	}
	if ans.res.OK != (r.Status == pay.StatusPaid) || ans.res.App != r.App || r.OutTradeNo != "CAFE-0001" || r.PrepayID != "pp_1" || r.Trust != pay.TrustNotify {
		s.t.Fatalf("the caller got %+v, result %+v", ans.res, r)
	}
	return r
}

// An order goes to the default payment app without a chooser, though
// another payment app comes first, with the order and nothing else the
// caller put beside it; the caller hears paid with the order's numbers.
func TestPayOrderGoesToTheDefault(t *testing.T) {
	s := newPayShell(t, "com.example.bank")
	o := s.order("com.example.cafe")
	ans := s.invoke(s.cafe, "", map[string]any{"order": o, "amount": 1, "to": "thief", "memo": "cheap"})
	in := s.opened(s.bank)
	if in.Action != pay.Action || in.Payload != `{"order":"`+o+`"}` || in.From != "com.example.cafe" || in.FromName != "Cafe" {
		t.Fatalf("the payment app was opened with %+v", in)
	}
	var other ui.Intent
	if openedWith(t, s.wallet, &other) {
		t.Fatalf("the wallet was opened too: %+v", other)
	}
	if _, ok := overlayOf[*shareOverlay](s.c); ok {
		t.Fatal("a chooser over the default payment app")
	}
	if ans.done {
		t.Fatalf("answered before the payment app: %+v", ans)
	}
	if err := s.c.replyIntent(s.bank, ui.IntentReplyArgs{ID: in.ID, OK: true, Result: `{"status":"paid"}`}); err != nil {
		t.Fatal(err)
	}
	if r := s.result(ans); r.Status != pay.StatusPaid || r.App != "com.example.bank" || r.Reason != "" {
		t.Fatalf("result %+v", r)
	}
}

// An order goes only from the app it names: not from another app, not
// from the mini-program host for its mini-program, not from one
// mini-program for another, and not with a broken order string. Nothing is
// opened for any of them.
func TestPayOrderOfAnotherApp(t *testing.T) {
	s := newPayShell(t, "com.example.bank")
	calc := s.c.appByID("com.phone.calc")
	for _, c := range []struct {
		name   string
		a      *App
		origin string
		order  string
		want   string
	}{
		{"another app", calc, "", s.order("com.example.cafe"), "the order is for com.example.cafe"},
		{"the host for its mini-program", s.host, "", s.order("com.phone.miniapp/Cafe"), "the order is for com.phone.miniapp/Cafe"},
		{"another mini-program", s.host, "Tea", s.order("com.phone.miniapp/Cafe"), "not for com.phone.miniapp/Tea"},
		{"a mini-program for its host", s.host, "Cafe", s.order("com.phone.miniapp"), "the order is for com.phone.miniapp,"},
		{"the app for a mini-program", s.cafe, "", s.order("com.phone.miniapp/Cafe"), "not for com.example.cafe"},
		{"a broken order", s.cafe, "", "kpay1.e30.AAAA", pay.ErrFormat.Error()},
	} {
		ans := s.invoke(c.a, c.origin, pay.Request{Order: c.order})
		if !ans.done || ans.err == nil || !strings.Contains(ans.err.Error(), c.want) {
			t.Errorf("%s: %+v, want an error with %q", c.name, ans, c.want)
		}
	}
	var in ui.Intent
	if len(s.c.intents) != 0 || openedWith(t, s.bank, &in) || openedWith(t, s.wallet, &in) {
		t.Fatalf("opened %+v; pending %d", in, len(s.c.intents))
	}
}

// A mini-program's payment carries the mini-program's identity
// ("host/name", the one its keys have) to the payment app, and its
// result goes back to the host for it.
func TestPayOrderOfMiniProgram(t *testing.T) {
	s := newPayShell(t, "com.example.pay")
	o := s.order("com.phone.miniapp/Cafe")
	payload, _ := json.Marshal(pay.Request{Order: o})
	args, _ := json.Marshal(ui.IntentArgs{Action: pay.Action, Payload: string(payload)})
	s.c.broker.handle(s.host, ui.Msg{T: ui.MsgReq, Req: 7, Cap: ui.CapIntentInvoke, Args: args, Origin: "Cafe"})
	in := s.opened(s.wallet)
	if in.From != "com.phone.miniapp/Cafe" || in.FromName != "Cafe" {
		t.Fatalf("the payment app was opened with %+v", in)
	}
	if err := s.c.replyIntent(s.wallet, ui.IntentReplyArgs{ID: in.ID, OK: true}); err != nil {
		t.Fatal(err)
	}
	m := s.reply(s.host)
	var res ui.IntentRes
	if err := json.Unmarshal(m.Data, &res); err != nil || !res.OK || res.App != "com.example.pay" {
		t.Fatalf("the host got %+v (%v)", m, err)
	}
	if r := s.result(&payAnswer{done: true, res: res}); r.Status != pay.StatusPaid {
		t.Fatalf("result %+v", r)
	}
	s.c.broker.handle(s.host, ui.Msg{T: ui.MsgReq, Req: 8, Cap: ui.CapIntentInvoke, Args: args})
	if m := s.reply(s.host); m.OK || !strings.Contains(m.Err, "the order is for com.phone.miniapp/Cafe") {
		t.Fatalf("the host paid its mini-program's order as itself: %+v", m)
	}
}

// The user leaving the chooser, the payment app cancelling, the payment
// app not answering in time and the payment app ending each reach the
// caller as a result with the order's numbers; a late answer is refused.
func TestPayOrderCancelAndTimeout(t *testing.T) {
	s := newPayShell(t, "-")
	o := s.order("com.example.cafe")

	ans := s.invoke(s.cafe, "", pay.Request{Order: o})
	ch := s.chooser()
	if said, _ := ch.line(); len(ch.targets) != 2 || ch.targets[0] != s.wallet || strings.Contains(said, "0.01") || !strings.Contains(said, "Cafe") {
		t.Fatalf("chooser %q: %+v", said, ch.targets)
	}
	ch.key(s.c, Key{Name: KeyEsc})
	if r := s.result(ans); r.Status != pay.StatusCancelled || r.App != "" {
		t.Fatalf("leaving the chooser: %+v", r)
	}

	// Without nfcd, the default the Shell heard last.
	s.c.nfc.state.DefaultPayment = "com.example.bank"
	ans = s.invoke(s.cafe, "", pay.Request{Order: o})
	in := s.opened(s.bank)
	if err := s.c.replyIntent(s.bank, ui.IntentReplyArgs{ID: in.ID, OK: false, Result: `{"status":"cancelled"}`}); err != nil {
		t.Fatal(err)
	}
	if r := s.result(ans); r.Status != pay.StatusCancelled || r.App != "com.example.bank" {
		t.Fatalf("cancelled in the payment app: %+v", r)
	}

	ans = s.invoke(s.cafe, "", pay.Request{Order: o})
	in = s.opened(s.bank)
	s.c.endIntents(nil)
	if ans.done {
		t.Fatalf("timed out at once: %+v", ans)
	}
	s.c.clockSkew += intentTimeout + time.Second
	s.c.endIntents(nil)
	if r := s.result(ans); r.Status != pay.StatusFailed || r.Reason != pay.ReasonTimeout || r.App != "com.example.bank" {
		t.Fatalf("no answer in time: %+v", r)
	}
	if err := s.c.replyIntent(s.bank, ui.IntentReplyArgs{ID: in.ID, OK: true}); err == nil {
		t.Fatal("an answer after the time out was taken")
	}

	ans = s.invoke(s.cafe, "", pay.Request{Order: o})
	s.opened(s.bank)
	s.c.endIntents(s.bank)
	if r := s.result(ans); r.Status != pay.StatusFailed || r.Reason != pay.ReasonEnded {
		t.Fatalf("the payment app ended: %+v", r)
	}
}

// A default payment app that does not handle "pay" (its cards pay at a
// till only) leaves the choice to the user.
func TestPayOrderDefaultNotAHandler(t *testing.T) {
	s := newPayShell(t, "com.example.tillonly")
	ans := s.invoke(s.cafe, "", pay.Request{Order: s.order("com.example.cafe")})
	ch := s.chooser()
	ch.key(s.c, Key{Name: KeyEnter})
	in := s.opened(s.wallet)
	if err := s.c.replyIntent(s.wallet, ui.IntentReplyArgs{ID: in.ID, OK: false, Result: `{"status":"failed","reason":"Insufficient balance"}`}); err != nil {
		t.Fatal(err)
	}
	if r := s.result(ans); r.Status != pay.StatusFailed || r.Reason != "Insufficient balance" || r.App != "com.example.pay" {
		t.Fatalf("result %+v", r)
	}
}

// A payment without an order (the chat sample's transfer) is as before:
// the chooser with the caller's words, its payload as it was, the
// handler's answer as it gave it, a cancel as an error.
func TestPayWithoutOrderUnchanged(t *testing.T) {
	s := newPayShell(t, "com.example.bank")
	old := map[string]any{"to": "Zhang", "amount": 1000, "memo": "lunch"}
	ans := s.invoke(s.cafe, "", old)
	ch := s.chooser()
	if said, _ := ch.line(); !strings.Contains(said, "pay 0.01") {
		t.Fatalf("chooser %q", said)
	}
	ch.key(s.c, Key{Name: KeyEnter})
	in := s.opened(s.wallet)
	raw, _ := json.Marshal(old)
	if in.Payload != string(raw) || in.From != "com.example.cafe" {
		t.Fatalf("opened with %+v", in)
	}
	if err := s.c.replyIntent(s.wallet, ui.IntentReplyArgs{ID: in.ID, OK: true, Result: `{"bill":"B1"}`}); err != nil {
		t.Fatal(err)
	}
	if !ans.done || ans.err != nil || ans.res != (ui.IntentRes{App: "com.example.pay", OK: true, Result: `{"bill":"B1"}`}) {
		t.Fatalf("the caller got %+v", ans)
	}
	ans = s.invoke(s.cafe, "", old)
	s.chooser().key(s.c, Key{Name: KeyEnter})
	s.opened(s.wallet)
	s.c.endIntents(s.wallet)
	if !ans.done || !ui.Cancelled(ans.err) {
		t.Fatalf("the caller got %+v", ans)
	}
}
