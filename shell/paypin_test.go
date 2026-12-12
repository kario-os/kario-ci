package shell

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// Wrong payment PINs in a row make phone-keystored ask for a wait: the
// confirmation stays up and says how long, and the app hears nothing yet,
// as with a wrong PIN. Before, the fifth wrong PIN closed it and failed the
// app's call.
func TestPaymentPINWaitKeepsTheConfirmation(t *testing.T) {
	wallet := locApp("com.phone.wallet")
	wallet.M.Permissions = []string{ui.PermKeystore}
	lt := newLocTest(t, wallet)
	c := lt.c
	c.cfg.RunDir = t.TempDir()
	c.broker.clients = map[string]*wire.Client{}
	answers := []string{"wrong_pin:1", "pin_wait:30000", "pin_wait:90000"}
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.KeystoredSock), func(method string, params json.RawMessage) (any, error) {
		if method != svc.KeyConfirm || len(answers) == 0 {
			return nil, errors.New("unexpected " + method)
		}
		a := answers[0]
		answers = answers[1:]
		return nil, errors.New(a)
	})
	lt.req(wallet, ui.CapAuthConfirm, ui.AuthConfirmArgs{Key: "pay", Prompt: "Pay ¥18.00", Payload: "{}"})
	o, ok := overlayOf[*authOverlay](c)
	if !ok {
		t.Fatal("no confirmation")
	}
	up := func() bool { top, ok := overlayOf[*authOverlay](c); return ok && top == o }
	for _, want := range []string{
		tr.T("Wrong password, %s tries left", "1"),
		tr.T("Too many wrong payment PINs: try again in %d s", 30),
		tr.T("Too many wrong payment PINs: try again in %s", durationText(2*time.Minute)),
	} {
		o.err = ""
		o.submit("000000")
		lt.pump(want, func() bool { return o.err != "" || !up() })
		if o.err != want || !up() {
			t.Fatalf("note %q, still up %v; want %q", o.err, up(), want)
		}
	}
	if m, ok := next(wallet); ok {
		t.Fatalf("the app heard %+v while the confirmation is up", m)
	}
}
