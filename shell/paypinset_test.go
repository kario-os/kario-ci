package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// payCore is the Shell with phone-keystored over its socket, answering
// confirm, pay.status and pay.set_pin as it does from a real store in dir
// (a new one when ""), and an app that asks for payments.
func payCore(t *testing.T, dir string) (*locTest, *App, *keystore.Store) {
	shop := locApp("com.example.shop")
	shop.M.Permissions = []string{ui.PermKeystore}
	lt := newLocTest(t, shop)
	c := lt.c
	c.cfg.RunDir = t.TempDir()
	c.broker.clients = map[string]*wire.Client{}
	if dir == "" {
		dir = t.TempDir()
	}
	ks, err := keystore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.KeystoredSock), func(method string, params json.RawMessage) (any, error) {
		var p struct{ App, Key, Alg, Prompt, Payload, PIN, Old string }
		_ = json.Unmarshal(params, &p)
		switch method {
		case keystore.MethodPayStatus:
			return ks.PayStatus(), nil
		case keystore.MethodPaySetPIN:
			return ks.SetPayPIN(p.Old, p.PIN)
		case svc.KeyConfirm:
			proof, r, err := ks.Confirm(p.App, p.Key, p.Alg, p.Prompt, p.Payload, p.PIN)
			switch {
			case errors.Is(err, keystore.ErrWrongPIN):
				return nil, fmt.Errorf("wrong_pin:%d", r.Left)
			case errors.Is(err, keystore.ErrPINWait):
				return nil, fmt.Errorf("pin_wait:%d", r.WaitMS)
			}
			return proof, err
		}
		return nil, errors.New("unknown method " + method)
	})
	heard := false
	c.payRefresh(func() { heard = true })
	lt.pump("pay.status", func() bool { return heard })
	return lt, shop, ks
}

// typePay types digits on the payment PIN screen, one key each, and waits
// for the key service's answer.
func typePay(lt *locTest, digits string) *payPinOverlay {
	lt.t.Helper()
	o, ok := overlayOf[*payPinOverlay](lt.c)
	if !ok {
		lt.t.Fatal("no payment PIN screen")
	}
	for _, r := range digits {
		o.key(lt.c, Runes(string(r)))
	}
	lt.pump("the key service", func() bool { return !o.busy })
	return o
}

// paySetting is settings.set pay_pin as Settings sends it; the answer comes
// once the screen is done.
func paySetting(c *Core) *[]error {
	var got []error
	c.securitySetting(ui.SettingArgs{Key: ui.SettingPayPIN, Value: 1}, func(err error) { got = append(got, err) })
	return &got
}

// Settings › Security changes the payment PIN on the system's screen: the
// one in force, then the new one twice. A wrong one in force is counted
// and said as the payment confirmation says it, the factory PIN is no new
// PIN, two new ones must match; then the payment confirmation takes the
// new PIN and no longer the old. Settings hears only how it went and reads
// that it is no longer the factory PIN; no digit reaches it or a file in
// clear.
func TestPayPINChangeFromSettings(t *testing.T) {
	ksDir := t.TempDir()
	lt, shop, ks := payCore(t, ksDir)
	c := lt.c
	if pay := c.securityInfo()["pay"].(keystore.PayStatus); !pay.Default || pay.Failures != 0 || pay.WaitMS != 0 {
		t.Fatalf("a new phone's payment PIN: %+v", pay)
	}
	got := paySetting(c)
	o, ok := overlayOf[*payPinOverlay](c)
	if !ok {
		t.Fatal("pay_pin raised no screen")
	}
	if lines, _, _ := o.lines(); lines[len(lines)-1] != tr.T("The payment PIN in force") {
		t.Fatalf("first step: %q", lines)
	}

	typePay(lt, "000000")
	typePay(lt, "135790")
	typePay(lt, "135790")
	if want := tr.T("Wrong password, %s tries left", "4"); o.step != 0 || o.note != want || !c.showing(o) || len(*got) != 0 {
		t.Fatalf("a wrong PIN in force: step %d, note %q, showing %v, answers %v; want %q", o.step, o.note, c.showing(o), *got, want)
	}
	if st := ks.PayStatus(); st.Failures != 1 || !st.Default {
		t.Fatalf("the wrong PIN was not counted: %+v", st)
	}

	typePay(lt, keystore.DefaultPIN)
	typePay(lt, keystore.DefaultPIN)
	if want := tr.T("The new payment PIN cannot be the factory one, %s; choose another", keystore.DefaultPIN); o.step != 1 || o.note != want {
		t.Fatalf("the factory PIN as the new one: step %d, note %q", o.step, o.note)
	}
	typePay(lt, "135790")
	typePay(lt, "246802")
	if want := tr.T("The two new payment PINs differ; enter the new one again"); o.step != 1 || o.note != want || o.new != "" {
		t.Fatalf("two new PINs that differ: step %d, note %q", o.step, o.note)
	}
	typePay(lt, "135790")
	if lines, _, _ := o.lines(); o.step != 2 || lines[len(lines)-1] != tr.T("The new payment PIN once more") {
		t.Fatalf("the new PIN again: step %d, %q", o.step, lines)
	}
	typePay(lt, "135790")
	lt.pump("the answer to Settings", func() bool { return len(*got) > 0 })
	if (*got)[0] != nil || c.showing(o) || o.old != "" || o.new != "" || o.digits != "" {
		t.Fatalf("the change: %v, showing %v, kept %q %q %q", (*got)[0], c.showing(o), o.old, o.new, o.digits)
	}
	if c.toast == nil || c.toast.body != tr.T("Payment PIN changed") {
		t.Fatalf("toast %+v", c.toast)
	}
	if st := ks.PayStatus(); st.Default || st.Failures != 0 {
		t.Fatalf("keystored after the change: %+v", st)
	}
	shown, _ := json.Marshal(c.securityInfo())
	if pay := c.securityInfo()["pay"].(keystore.PayStatus); pay.Default {
		t.Fatalf("Settings still reads the factory PIN: %s", shown)
	}
	for _, pin := range []string{"135790", "000000", "246802"} {
		if holdsPIN(shown, pin) {
			t.Errorf("Settings reads %s: %s", pin, shown)
		}
		for _, dir := range []string{c.cfg.StateDir, ksDir} {
			_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
				if raw, _ := os.ReadFile(path); err == nil && !d.IsDir() && holdsPIN(raw, pin) {
					t.Errorf("%s holds %s", path, pin)
				}
				return nil
			})
		}
	}

	lt.req(shop, ui.CapAuthConfirm, ui.AuthConfirmArgs{Key: "pay", Prompt: "Pay ¥18.00", Payload: "{}"})
	confirm, ok := overlayOf[*authOverlay](c)
	if !ok {
		t.Fatal("no confirmation")
	}
	confirm.submit(keystore.DefaultPIN)
	lt.pump("the old PIN's answer", func() bool { return confirm.err != "" })
	if want := tr.T("Wrong password, %s tries left", "4"); confirm.err != want || !c.showing(confirm) {
		t.Fatalf("the factory PIN after the change: %q, showing %v", confirm.err, c.showing(confirm))
	}
	confirm.submit("135790")
	if m := lt.reply(shop); m.Err != "" || c.showing(confirm) {
		t.Fatalf("paying with the new PIN: %q, showing %v", m.Err, c.showing(confirm))
	}
	lt.pump("pay.status after the payment", func() bool { return c.lock.pay.Failures == 0 && !c.lock.pay.Default })

	c.lock.prefs.FingerPay, c.lock.pin, c.lock.st.Fingers = true, true, []keystore.Finger{{ID: 1, Name: "Thumb"}}
	got = paySetting(c)
	typePay(lt, "135790")
	typePay(lt, "246802")
	typePay(lt, "246802")
	lt.pump("the second change", func() bool { return len(*got) > 0 })
	if want := tr.T("Payment PIN changed: confirm the next payment with it once to pay with a fingerprint again"); (*got)[0] != nil || c.toast == nil || c.toast.body != want {
		t.Fatalf("with fingerprint payment on: %v, toast %+v", (*got)[0], c.toast)
	}
}

// Wrong payment PINs in a row make the next change wait as a payment
// would: the screen says how long, as the confirmation does, takes no
// digits meanwhile, and Settings' line reads the wait; the screen opened
// again during it says so at once.
func TestPayPINChangeWaits(t *testing.T) {
	lt, _, ks := payCore(t, "")
	c := lt.c
	for range 4 {
		if r, err := ks.SetPayPIN("000000", "135790"); err != nil || r.OK {
			t.Fatalf("a wrong PIN in force: %+v %v", r, err)
		}
	}
	got := paySetting(c)
	typePay(lt, "000000")
	typePay(lt, "135790")
	o := typePay(lt, "135790")
	wait := time.Until(o.waitUntil)
	if wait < 25*time.Second || wait > 30*time.Second || o.step != 0 || !c.showing(o) || len(*got) != 0 {
		t.Fatalf("the fifth wrong PIN: wait %v, step %d, showing %v, answers %v", wait, o.step, c.showing(o), *got)
	}
	if _, note, bad := o.lines(); note != payWait(time.Until(o.waitUntil)) || !bad {
		t.Fatalf("note %q", note)
	}
	if _, note, _ := o.lines(); note != tr.T("Too many wrong payment PINs: try again in %d s", 30) && note != tr.T("Too many wrong payment PINs: try again in %d s", 29) {
		t.Fatalf("note %q, want the confirmation's", note)
	}
	o.key(c, Runes("1"))
	if o.digits != "" {
		t.Fatalf("digits taken during the wait: %q", o.digits)
	}
	o.key(c, Named(KeyEsc))
	lt.pump("the answer to Settings", func() bool { return len(*got) > 0 })
	if !ui.Cancelled((*got)[0]) {
		t.Fatalf("cancelled: %v", (*got)[0])
	}
	if pay := c.securityInfo()["pay"].(keystore.PayStatus); pay.Failures != 5 || pay.WaitMS <= 20_000 || !pay.Default {
		t.Fatalf("Settings reads %+v", pay)
	}
	paySetting(c)
	again, ok := overlayOf[*payPinOverlay](c)
	if !ok {
		t.Fatal("no screen during the wait")
	}
	if _, note, bad := again.lines(); note != payWait(time.Until(again.waitUntil)) || !bad || !again.waiting() {
		t.Fatalf("opened during the wait: %q", note)
	}
}

// With the payment PIN's record damaged, Settings' change is refused with
// the reason before any screen; a screen opened on an older word of
// phone-keystored's says it when the answer comes.
func TestPayPINChangeDamaged(t *testing.T) {
	dir := t.TempDir()
	ks, err := keystore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := ks.SetPayPIN(keystore.DefaultPIN, "135790"); err != nil || !r.OK {
		t.Fatalf("change: %+v %v", r, err)
	}
	for _, p := range []string{keystore.PayPath(dir), keystore.PayPath(dir) + statefile.Bak} {
		if err := os.WriteFile(p, []byte(`{"ha`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	lt, _, _ := payCore(t, dir)
	c := lt.c
	if !c.securityInfo()["pay"].(keystore.PayStatus).Damaged {
		t.Fatal("Settings does not read the damage")
	}
	got := paySetting(c)
	if _, ok := overlayOf[*payPinOverlay](c); ok || len(*got) != 1 || (*got)[0] == nil || (*got)[0].Error() != payDamagedText() {
		t.Fatalf("a change of a damaged record: screen %v, answers %v", ok, *got)
	}
	c.lock.pay = keystore.PayStatus{}
	got = paySetting(c)
	typePay(lt, "135790")
	typePay(lt, "246802")
	o := typePay(lt, "246802")
	if o.note != payDamagedText() || !o.bad || o.step != 0 || !c.showing(o) || len(*got) != 0 {
		t.Fatalf("the damage answered: note %q, step %d, showing %v, answers %v", o.note, o.step, c.showing(o), *got)
	}
}
