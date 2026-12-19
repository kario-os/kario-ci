package shell

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/keystore"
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

// On a board whose data is encrypted the payment PIN is in the credential
// class, locked until the first right lock-screen PIN: phone-keystored's
// answer says only that, and once its lock status says the class is open
// the Shell asks again, so Settings shows the payment PIN as it stands.
// Before, the answer from before the unlock stayed until the next payment.
func TestPaymentPINAskedAgainOnceTheCredentialClassOpens(t *testing.T) {
	lt, _ := stCore(t)
	c := lt.c
	c.cfg.RunDir = t.TempDir()
	c.broker.clients = map[string]*wire.Client{}
	var locked atomic.Bool
	locked.Store(true)
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.KeystoredSock), func(method string, params json.RawMessage) (any, error) {
		switch method {
		case keystore.MethodLockStatus:
			return keystore.LockStatus{PIN: true, Fingers: []keystore.Finger{}, CredentialLocked: locked.Load()}, nil
		case keystore.MethodPayStatus:
			if locked.Load() {
				return keystore.PayStatus{Locked: true}, nil
			}
			return keystore.PayStatus{Default: true}, nil
		}
		return nil, errors.New("unexpected " + method)
	})
	c.lockRefresh(nil)
	c.payRefresh(nil)
	lt.pump("phone-keystored's answers", func() bool { return c.lock.heard && c.payInfo().Locked })
	locked.Store(false)
	c.lockRefresh(nil)
	lt.pump("the payment PIN as it stands", func() bool { return c.payInfo().Default })
	if st := c.payInfo(); st.Locked || c.lock.st.CredentialLocked {
		t.Fatalf("the payment PIN %+v, the lock %+v", st, c.lock.st)
	}
}

// A prompt with a "|" gets no confirmation: the app hears the key service's
// rule at once (keystore.CheckPrompt), and nobody types the payment PIN for
// a signature phone-keystored would refuse. A payload may hold any.
func TestAuthConfirmRefusesPromptWithBar(t *testing.T) {
	lt, shop, _ := payCore(t, "")
	c := lt.c
	lt.req(shop, ui.CapAuthConfirm, ui.AuthConfirmArgs{Key: "pay", Prompt: "Pay ¥1|x", Payload: "y"})
	if _, ok := overlayOf[*authOverlay](c); ok {
		t.Fatal("a confirmation of a prompt with a bar")
	}
	if m := lt.reply(shop); m.Err != keystore.ErrPromptBar.Error() {
		t.Fatalf("the app heard %+v", m)
	}
	lt.req(shop, ui.CapAuthConfirm, ui.AuthConfirmArgs{Key: "pay", Prompt: "Pay ¥1", Payload: "x|y"})
	o, ok := overlayOf[*authOverlay](c)
	if !ok {
		t.Fatal("no confirmation of a payload with a bar")
	}
	o.submit(keystore.DefaultPIN)
	if m := lt.reply(shop); m.Err != "" || c.showing(o) {
		t.Fatalf("paying: %q, showing %v", m.Err, c.showing(o))
	}
}
