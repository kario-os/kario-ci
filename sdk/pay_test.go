package sdk

import (
	"encoding/json"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/pay"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// RequestPayment asks intent.invoke "pay" with the order and nothing
// else, as the app or as its mini-program; done gets the payment's
// Result, a cancel included, or the system's refusal as an error.
func TestRequestPayment(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	defer shell.Close()
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	type answer struct {
		r   pay.Result
		err error
	}
	got := make(chan answer, 3)
	a.OnStart = func(string) {
		for _, origin := range []string{"", "Cafe", ""} {
			a.RequestPaymentAs(origin, "kpay1.order.sig", func(r pay.Result, err error) { got <- answer{r, err} })
		}
	}
	go func() { _ = a.Run() }()
	var m ui.Msg
	for m.T != ui.MsgHello {
		if err := shell.Recv(&m); err != nil {
			t.Fatal(err)
		}
	}
	_ = shell.Send(ui.Msg{T: ui.MsgStart})
	paid, _ := json.Marshal(pay.Result{Status: pay.StatusPaid, OutTradeNo: "CAFE-0001", PrepayID: "pp_1", App: "com.example.pay", Trust: pay.TrustNotify})
	cancelled, _ := json.Marshal(pay.Result{Status: pay.StatusCancelled, OutTradeNo: "CAFE-0001", PrepayID: "pp_1", Trust: pay.TrustNotify})
	answers := []ui.Msg{
		{T: ui.MsgRes, OK: true, Data: mustJSON(ui.IntentRes{App: "com.example.pay", OK: true, Result: string(paid)})},
		{T: ui.MsgRes, Err: "the order is for com.example.cafe, not for com.phone.miniapp/Cafe"},
		{T: ui.MsgRes, OK: true, Data: mustJSON(ui.IntentRes{Result: string(cancelled)})},
	}
	for i, origin := range []string{"", "Cafe", ""} {
		m = ui.Msg{}
		if err := shell.Recv(&m); err != nil || m.T != ui.MsgReq || m.Cap != ui.CapIntentInvoke || m.Origin != origin {
			t.Fatalf("request %d: %+v %v", i, m, err)
		}
		var args ui.IntentArgs
		if err := json.Unmarshal(m.Args, &args); err != nil || args != (ui.IntentArgs{Action: "pay", Payload: `{"order":"kpay1.order.sig"}`}) {
			t.Fatalf("request %d: %s %v", i, m.Args, err)
		}
		res := answers[i]
		res.Req = m.Req
		_ = shell.Send(res)
	}
	var ans [3]answer
	for i := range ans {
		select {
		case ans[i] = <-got:
		case <-time.After(10 * time.Second):
			t.Fatal("no answer")
		}
	}
	if ans[0].err != nil || ans[0].r.Status != pay.StatusPaid || ans[0].r.OutTradeNo != "CAFE-0001" || ans[0].r.Trust != pay.TrustNotify {
		t.Errorf("paid: %+v", ans[0])
	}
	if ans[1].err == nil || Reason(ans[1].err) != "the order is for com.example.cafe, not for com.phone.miniapp/Cafe" {
		t.Errorf("refused: %+v", ans[1])
	}
	if ans[2].err != nil || ans[2].r.Status != pay.StatusCancelled {
		t.Errorf("cancelled: %+v", ans[2])
	}
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}
