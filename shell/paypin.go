package shell

import (
	"errors"
	"fmt"
	"strconv"
	"time"
	"unicode"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Settings › Security's change of the payment PIN (pay_pin,
// 31-lock-and-biometrics.md §3.1): the digits are typed on this system
// screen and go to phone-keystored's pay.set_pin; Settings hears only how
// it went, and reads pay.status's answer kept here.

// payRefresh asks phone-keystored how the payment PIN stands.
func (c *Core) payRefresh(done func()) {
	var st keystore.PayStatus
	c.broker.call(svc.Keystored, keystore.MethodPayStatus, nil, &st, func(err error) {
		if err != nil {
			c.log.Printf("payment PIN: %v", err)
		} else {
			c.lock.pay, c.lock.payUntil = st, time.Now().Add(time.Duration(st.WaitMS)*time.Millisecond)
		}
		if done != nil {
			done()
		}
	})
}

// payInfo is settings.get's "security" "pay": the wait as it stands now.
func (c *Core) payInfo() keystore.PayStatus {
	st := c.lock.pay
	st.WaitMS = max(0, time.Until(c.lock.payUntil).Milliseconds())
	return st
}

func payDamagedText() string {
	return tr.T("The payment PIN's record is damaged: no payment PIN is right and it cannot be changed; a factory reset brings back the factory payment PIN")
}

// SetPayPIN changes the payment PIN through phone-keystored as the screen
// does, without the screen (selftest: back to the factory PIN, which the
// screen refuses).
func (c *Core) SetPayPIN(old, pin string) error {
	var r keystore.PINResult
	err := c.broker.rpc(svc.Keystored, keystore.MethodPaySetPIN, map[string]any{"old": old, "pin": pin}, &r)
	if err == nil && !r.OK {
		err = fmt.Errorf("wrong payment PIN (%d in a row, wait %d ms)", r.Failures, r.WaitMS)
	}
	c.payRefresh(nil)
	return err
}

// payPinOverlay is the system's screen to change the payment PIN: the one
// in force, then the new one twice. Six digits move on to the next step.
type payPinOverlay struct {
	step      int // 0 the payment PIN in force, 1 the new one, 2 the new one again
	old, new  string
	digits    string
	busy      bool
	note      string
	bad       bool
	waitUntil time.Time
	done      func(error)
}

func (c *Core) askPayPIN(done func(error)) {
	c.pushOverlay(&payPinOverlay{waitUntil: c.lock.payUntil, done: done})
}

func (o *payPinOverlay) waiting() bool { return time.Until(o.waitUntil) > 0 }

func (o *payPinOverlay) key(c *Core, k Key) {
	if o.busy {
		return
	}
	switch k.Name {
	case KeyEsc:
		o.digits, o.old, o.new = "", "", ""
		c.popOverlay(o)
		o.done(errors.New(ui.ErrCancelled))
	case KeyBackspace:
		if o.digits != "" {
			o.digits = o.digits[:len(o.digits)-1]
		}
	case KeyEnter:
		if !o.waiting() {
			o.note, o.bad = tr.T("Enter all %d digits of the payment PIN", keystore.PayPINLen), true
		}
	case KeyRunes:
		if o.waiting() {
			return
		}
		for _, r := range c.fnRunes(k.Runes) {
			if unicode.IsDigit(r) && len(o.digits) < keystore.PayPINLen {
				o.digits += string(r)
			}
		}
		if len(o.digits) == keystore.PayPINLen {
			o.submit(c)
		}
	}
}

func (o *payPinOverlay) submit(c *Core) {
	d := o.digits
	o.digits, o.note, o.bad = "", "", false
	switch {
	case o.step == 0:
		o.old, o.step = d, 1
		return
	case o.step == 1 && d == keystore.DefaultPIN:
		o.note, o.bad = tr.T("The new payment PIN cannot be the factory one, %s; choose another", keystore.DefaultPIN), true
		return
	case o.step == 1:
		o.new, o.step = d, 2
		return
	case d != o.new:
		o.new, o.step = "", 1
		o.note, o.bad = tr.T("The two new payment PINs differ; enter the new one again"), true
		return
	}
	args := map[string]any{"old": o.old, "pin": o.new}
	o.old, o.new, o.busy = "", "", true
	var r keystore.PINResult
	c.broker.call(svc.Keystored, keystore.MethodPaySetPIN, args, &r, func(err error) {
		o.busy = false
		switch {
		case err != nil && err.Error() == keystore.ErrPayDamaged.Error():
			o.step = 0
			o.note, o.bad = payDamagedText(), true
		case err != nil:
			o.step = 0
			o.note, o.bad = tr.T("Could not change the payment PIN: %v", err), true
		case r.OK:
			c.popOverlay(o)
			if c.lock.prefs.FingerPay && c.lock.pin && len(c.lock.st.Fingers) > 0 {
				c.showToast(tr.T("Payment PIN changed: confirm the next payment with it once to pay with a fingerprint again"))
			} else {
				c.showToast(tr.T("Payment PIN changed"))
			}
			o.done(nil)
		default:
			o.step = 0
			o.note, o.bad = tr.T("Wrong password, %s tries left", strconv.Itoa(r.Left)), true
			if r.WaitMS > 0 {
				o.note, o.waitUntil = "", time.Now().Add(time.Duration(r.WaitMS)*time.Millisecond)
			}
		}
	})
}

func (o *payPinOverlay) lines() (lines []string, note string, bad bool) {
	lines = append(lines, tr.T("The payment PIN confirms payments in apps; it is not the lock-screen PIN."))
	switch o.step {
	case 1:
		lines = append(lines, tr.T("New payment PIN (%d digits)", keystore.PayPINLen))
	case 2:
		lines = append(lines, tr.T("The new payment PIN once more"))
	default:
		lines = append(lines, tr.T("The payment PIN in force"))
	}
	note, bad = o.note, o.bad
	if w := time.Until(o.waitUntil); w > 0 {
		note, bad = payWait(w), true
	}
	if o.busy {
		note, bad = tr.T("Verifying…"), false
	}
	return
}

func (o *payPinOverlay) frame(c *Core) *FrameOverlay {
	lines, note, bad := o.lines()
	return &FrameOverlay{Kind: "auth", Title: tr.T("Change the payment PIN"), Lines: lines, PIN: [2]int{len(o.digits), keystore.PayPINLen},
		Note: note, NoteBad: bad,
		Footer: []string{tr.T("Digit keys to enter · OK confirm · Back cancel"), tr.T("The system draws this screen; the PIN goes only to the key service.")}}
}

func (o *payPinOverlay) render(c *Core, can *cv.Canvas) {
	lines, note, bad := o.lines()
	drawLockPin(c, can, tr.T("Change the payment PIN"), lines, len(o.digits), keystore.PayPINLen, note, bad,
		[]string{tr.T("Digit keys to enter · Enter confirm · Esc cancel"), tr.T("The system draws this screen; the PIN goes only to the key service.")})
}
