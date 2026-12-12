package keystored

import (
	"encoding/json"
	"testing"

	"github.com/kario-os/kario/hal/fingerprint"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/svc"
)

// The Shell reads a refused payment PIN from the error: wrong_pin:<tries
// left before a wait>, or pin_wait:<ms> once wrong ones asked for a wait.
func TestPaymentPINAnswers(t *testing.T) {
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := handler(ks, fingerprint.NewSim())
	call := func(method string, params any) (any, error) {
		raw, _ := json.Marshal(params)
		return h(method, raw)
	}
	confirm := map[string]string{"app": "com.phone.wallet", "key": "pay", "prompt": "Pay ¥18.00", "payload": "{}", "pin": "000000"}
	for _, want := range []string{"wrong_pin:4", "wrong_pin:3", "wrong_pin:2", "wrong_pin:1", "pin_wait:30000"} {
		if _, err := call(svc.KeyConfirm, confirm); err == nil || err.Error() != want {
			t.Fatalf("want %s, got %v", want, err)
		}
	}
	st, _ := call(keystore.MethodPayStatus, nil)
	if s := st.(keystore.PayStatus); !s.Default || s.Failures != 5 || s.WaitMS == 0 {
		t.Fatalf("status: %+v", s)
	}
	r, err := call(keystore.MethodPaySetPIN, map[string]string{"old": keystore.DefaultPIN, "pin": "13579"})
	if err == nil {
		t.Fatalf("a five-digit payment PIN: %+v", r)
	}
}
