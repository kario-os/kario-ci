package shell

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kario-os/kario/hal/fingerprint"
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
// case's end (lockPINEnd). Either way the step ends once the Shell knows:
// a PIN an earlier case set from Settings a moment before can still be on
// its way to it.
func (r *Runner) lockPIN(pin string) error {
	var st keystore.LockStatus
	if err := r.C.broker.rpc(svc.Keystored, keystore.MethodLockStatus, nil, &st); err != nil {
		return fmt.Errorf("lock-pin: %v", err)
	}
	if st.PIN {
		return r.lockHeard(true)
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

// lock-finger (headless.go): the lock screen offers a finger ("or touch
// the fingerprint sensor") only with one enrolled, which the part's
// fingerprint case does through Settings. Run without it (--only), the
// lock-screen notifications case's snapshot had the PIN alone. A finger an
// earlier case enrolled stays: the part's later cases touch it.

// lockFinger is lock-finger <pin> <finger>: a finger enrolled stays; none,
// on the simulated sensor, this one is enrolled through phone-keystored as
// Settings enrols it (the PIN confirmed, then touch after touch) and
// removed again at the case's end (lockFingerEnd). A board's own sensor,
// or none, takes no touch from a script: there the step does nothing.
func (r *Runner) lockFinger(arg string) error {
	pin, finger, _ := strings.Cut(strings.TrimSpace(arg), " ")
	if finger = strings.TrimSpace(finger); pin == "" || finger == "" {
		return errors.New("usage: lock-finger <pin> <finger>")
	}
	var st keystore.LockStatus
	if err := r.C.broker.rpc(svc.Keystored, keystore.MethodLockStatus, nil, &st); err != nil {
		return fmt.Errorf("lock-finger: %v", err)
	}
	switch {
	case len(st.Fingers) > 0:
		return nil
	case st.Sensor != fingerprint.SimName:
		fmt.Fprintf(r.Out, "  lock-finger: none enrolled, and no simulated sensor to enrol one on (the sensor: %q)\n", st.Sensor)
		return nil
	case !st.PIN:
		return errors.New("lock-finger: no lock-screen PIN to confirm (lock-pin first)")
	}
	token, err := r.fingerToken(pin)
	if err != nil {
		return fmt.Errorf("lock-finger: %v", err)
	}
	var begun struct {
		Steps int `json:"steps"`
	}
	if err := r.C.broker.rpc(svc.Keystored, keystore.MethodFPEnroll, map[string]string{"token": token, "name": finger}, &begun); err != nil {
		return fmt.Errorf("lock-finger: %v", err)
	}
	for touch := 1; ; touch++ {
		if touch > 2*begun.Steps {
			return fmt.Errorf("lock-finger: %q not enrolled after %d touches", finger, touch-1)
		}
		var step keystore.EnrollStep
		next := make(chan error, 1)
		go func() { next <- r.C.broker.rpc(svc.Keystored, keystore.MethodFPEnrollNext, nil, &step) }()
		read := false
		var touchErr error
		if _, ok := r.waitFor(func(string) bool {
			select {
			case err = <-next:
				return true
			default:
			}
			if !read {
				read, touchErr = r.C.simTouch(finger, true)
			}
			return touchErr != nil
		}, 5000); !ok || touchErr != nil {
			_ = r.C.broker.rpc(svc.Keystored, keystore.MethodFPCancel, nil, nil)
			return fmt.Errorf("lock-finger: touch %d of %q not taken (read %v): %v", touch, finger, read, touchErr)
		}
		if err != nil {
			return fmt.Errorf("lock-finger: touch %d: %v", touch, err)
		}
		if step.Finger != nil {
			r.fingerSet, r.fingerPIN = step.Finger.ID, pin
			break
		}
	}
	r.C.lockRefresh(nil)
	if _, ok := r.waitFor(func(string) bool { return len(r.C.lock.st.Fingers) > 0 }, 3000); !ok {
		return fmt.Errorf("lock-finger: the Shell does not know %q is enrolled", finger)
	}
	fmt.Fprintf(r.Out, "  lock-finger: enrolled %q for the case\n", finger)
	return nil
}

// fingerToken is phone-keystored's leave to enrol or remove a finger: the
// PIN confirmed against its challenge, as Settings asks for it.
func (r *Runner) fingerToken(pin string) (string, error) {
	var ch struct {
		Challenge uint64 `json:"challenge"`
	}
	if err := r.C.broker.rpc(svc.Keystored, keystore.MethodFPChallenge, nil, &ch); err != nil {
		return "", err
	}
	var res keystore.PINResult
	if err := r.C.broker.rpc(svc.Keystored, keystore.MethodLockVerify, map[string]any{"pin": pin, "challenge": ch.Challenge}, &res); err != nil {
		return "", err
	}
	if !res.OK {
		return "", fmt.Errorf("the PIN set is not %s", pin)
	}
	return res.Token, nil
}

// lockFingerEnd removes the finger lock-finger enrolled, at the case's end,
// failed or not, while the PIN that confirms it is still there
// (lockPINEnd comes after); one the case removed, or that went with the
// PIN, is gone.
func (r *Runner) lockFingerEnd() {
	id, pin := r.fingerSet, r.fingerPIN
	if id == 0 {
		return
	}
	r.fingerSet, r.fingerPIN = 0, ""
	enrolled := func(fingers []keystore.Finger) bool {
		return slices.ContainsFunc(fingers, func(f keystore.Finger) bool { return f.ID == id })
	}
	var st keystore.LockStatus
	err := r.C.broker.rpc(svc.Keystored, keystore.MethodLockStatus, nil, &st)
	if err == nil && enrolled(st.Fingers) {
		var token string
		if token, err = r.fingerToken(pin); err == nil {
			err = r.C.broker.rpc(svc.Keystored, keystore.MethodFPRemove, map[string]any{"token": token, "id": id}, nil)
		}
	}
	if err == nil {
		r.C.lockRefresh(nil)
		if _, ok := r.waitFor(func(string) bool { return !enrolled(r.C.lock.st.Fingers) }, 3000); !ok {
			err = errors.New("the Shell still lists it")
		}
	}
	fmt.Fprintf(r.Out, "  lock-finger: removed at the end of the case: %v\n", err)
}
