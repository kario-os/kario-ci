package shell

import (
	"errors"
	"fmt"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/svc"
)

// lock-pin (headless.go): a case that unlocks with a lock-screen PIN has
// one whether or not the case of its part that sets it ran before it
// (--only), and leaves the phone without one if it found none, so that no
// later case, of its part or another run in the same Shell, finds it. A
// PIN an earlier case set stays: the fingerprints enrolled under it go
// with it (keystore.ClearLockPIN), and later cases of the part use them.

// lockPIN is lock-pin: a PIN set stays; none, pin is set through
// phone-keystored as the system's screen sets it and removed again at the
// case's end (lockPINEnd).
func (r *Runner) lockPIN(pin string) error {
	var st keystore.LockStatus
	if err := r.C.broker.rpc(svc.Keystored, keystore.MethodLockStatus, nil, &st); err != nil {
		return fmt.Errorf("lock-pin: %v", err)
	}
	if st.PIN {
		return nil
	}
	var res keystore.PINResult
	if err := r.C.broker.rpc(svc.Keystored, keystore.MethodLockSetPIN, map[string]any{"old": "", "pin": pin}, &res); err != nil {
		return fmt.Errorf("lock-pin: %v", err)
	}
	if !res.OK {
		return errors.New("lock-pin: phone-keystored did not set the PIN")
	}
	r.lockPINSet = pin
	return r.lockHeard(true)
}

// lockHeard has the Shell ask phone-keystored again and waits until it
// knows whether a PIN is set.
func (r *Runner) lockHeard(pin bool) error {
	r.C.lockRefresh(nil)
	if _, ok := r.waitFor(func(string) bool { return r.C.lock.heard && r.C.lock.pin == pin }, 3000); !ok {
		return fmt.Errorf("lock-pin: the Shell does not know the PIN is set %v", pin)
	}
	return nil
}

// lockPINEnd removes the PIN lock-pin set, at the case's end, failed or
// not; one the case removed itself (Settings, a factory reset) is gone.
func (r *Runner) lockPINEnd() {
	pin := r.lockPINSet
	if pin == "" {
		return
	}
	r.lockPINSet = ""
	var res keystore.PINResult
	err := r.C.broker.rpc(svc.Keystored, keystore.MethodLockClearPIN, map[string]any{"old": pin}, &res)
	switch {
	case err != nil && err.Error() == keystore.ErrNoPIN.Error():
		err = nil
	case err == nil && !res.OK:
		err = fmt.Errorf("the PIN set is not %s", pin)
	}
	if err == nil {
		err = r.lockHeard(false)
	}
	fmt.Fprintf(r.Out, "  lock-pin: removed at the end of the case: %v\n", err)
}
