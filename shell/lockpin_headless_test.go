package shell

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/fingerprint"
)

// lock-pin: a case that finds no lock-screen PIN sets it and removes it at
// its end, failed or not, and after a restart in place; one it removed
// itself is gone. A PIN an earlier case set stays, and no wrong PIN is
// tried on the way.
func TestLockPINStep(t *testing.T) {
	if !alone(t) {
		return
	}
	p := newKeepPhone(t)
	c, _ := p.core()
	var out strings.Builder
	asks := func(title string) string {
		return "setting lock_pin 1\nwait " + title + "\nkey esc\ngone " + title + "\n"
	}
	set, change := asks(tr.T("Set a lock-screen PIN")), asks(tr.T("Change the lock-screen PIN"))
	setPIN := "setting lock_pin 1\nwait " + tr.T("Set a lock-screen PIN") + "\ntype 2468\nkey enter\nwait " + tr.T("The new PIN once more") +
		"\ntype 2468\nkey enter\nwait " + tr.T("Lock-screen PIN set: the phone locks when the screen goes off") + "\n"
	removePIN := "setting lock_pin 0\nwait " + tr.T("Remove the lock-screen PIN") + "\ntype 2468\nkey enter\nwait " +
		tr.T("Lock-screen PIN removed, and the fingerprints with it") + "\n"
	r := &Runner{C: c, Out: &out}
	r.Run("== finds none\nlock-pin 2468\n" + change +
		"== after it\n" + set +
		"== removes it itself\nlock-pin 2468\n" + removePIN +
		"== an earlier case's\n" + setPIN +
		"== finds it\nlock-pin 2468\n" + change +
		"== after that\n" + change + removePIN +
		"== fails\nlock-pin 2468\nwait not-on-the-screen 50\n")
	want := "finds none PASS, after it PASS, removes it itself PASS, an earlier case's PASS, finds it PASS, after that PASS, fails FAIL"
	if got := caseLine(r.Cases); got != want {
		t.Fatalf("cases %s, want %s\n%s", got, want, out.String())
	}
	if n := strings.Count(out.String(), "lock-pin: removed at the end of the case: <nil>"); n != 3 {
		t.Errorf("removed at the end of %d cases, not 3 (finds none, removes it itself, fails):\n%s", n, out.String())
	}
	if st := p.ks.Load().LockStatus(); st.PIN || st.Failures != 0 || c.lock.pin {
		t.Fatalf("after the cases: %+v, the Shell's PIN %v", st, c.lock.pin)
	}

	r = &Runner{C: c, Out: &out}
	if err := r.step("lock-pin", "2468"); err != nil {
		t.Fatal(err)
	}
	res := r.resume(Resume{Line: 2, Case: "restarts"})
	r = &Runner{C: c, Out: &out, Resume: &res}
	if !r.Run("== restarts\nlock-pin 2468\n" + change) {
		t.Fatalf("after the restart:\n%s", out.String())
	}
	if p.ks.Load().LockStatus().PIN {
		t.Errorf("the PIN set before a restart in place stayed:\n%s", out.String())
	}
}

// lock-pin that finds a PIN the Shell has not heard of yet (an earlier
// case set it from Settings, and the Shell's own question about it was
// still on its way) waits until the Shell knows, so Settings then offers
// to change it.
func TestLockPINStepWaitsForTheShell(t *testing.T) {
	if !alone(t) {
		return
	}
	p := newKeepPhone(t)
	c, _ := p.core()
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	if err := r.lockHeard(false); err != nil {
		t.Fatal(err)
	}
	if res, err := p.ks.Load().SetLockPIN("", "2468"); err != nil || !res.OK {
		t.Fatalf("phone-keystored set no PIN: %+v %v", res, err)
	}
	change := tr.T("Change the lock-screen PIN")
	ok := r.Run("== finds it\nlock-pin 2468\nsetting lock_pin 1\nwait " + change + "\nkey esc\ngone " + change + "\n")
	if res, err := p.ks.Load().ClearLockPIN("2468"); err != nil || !res.OK {
		t.Errorf("the PIN not removed: %+v %v", res, err)
	}
	if !ok {
		t.Fatalf("Settings did not offer to change the PIN lock-pin found:\n%s", out.String())
	}
}

// lock-finger: a case whose lock screen offers a finger has one. With none
// enrolled, one is enrolled on the simulated sensor (the PIN confirmed) and
// unlocks the phone, and goes at the case's end, failed or not, before the
// PIN lock-pin set; one that went with the PIN the case removed is gone. A
// PIN an earlier case set stays, and so does a finger an earlier case
// enrolled. With no sensor a script touches, the step does nothing.
func TestLockFingerStep(t *testing.T) {
	if !alone(t) {
		return
	}
	// The lock screen's hint the cases wait for fits a row in the default
	// language; in English and Spanish it wraps, and wait finds no text
	// broken over rows.
	t.Setenv("PHONE_LANG", "")
	p := newKeepPhone(t)
	c, _ := p.core()
	run := func(script string) (string, string) {
		var out strings.Builder
		r := &Runner{C: c, Out: &out}
		r.Run(script)
		return caseLine(r.Cases), out.String()
	}
	if cases, out := run("== no sensor\nlock-pin 2468\nlock-finger 2468 Thumb\n"); cases != "no sensor PASS" || !strings.Contains(out, "lock-finger: none enrolled") {
		t.Fatalf("without a sensor: %s\n%s", cases, out)
	}
	sim := fingerprint.NewSim()
	p.sim.Store(sim)
	ks := p.ks.Load()
	if err := ks.SetSensor(sim); err != nil {
		t.Fatal(err)
	}
	c.lockRefresh(nil)
	unlocks := func(finger string) string {
		return "key f4\nat sys.idle\nkey tab\ntype *\nlocked on\nwait " + tr.T("or touch the fingerprint sensor") + "\nfinger " + finger + "\nlocked off\n"
	}
	removePIN := "setting lock_pin 0\nwait " + tr.T("Remove the lock-screen PIN") + "\ntype 2468\nkey enter\nwait " +
		tr.T("Lock-screen PIN removed, and the fingerprints with it") + "\n"
	cases, out := run("== finds none\nlock-pin 2468\nlock-finger 2468 Thumb\n" + unlocks("Thumb") +
		"== removes the PIN\nlock-pin 2468\nlock-finger 2468 Thumb\n" + removePIN)
	failed, out2 := run("== fails\nlock-pin 2468\nlock-finger 2468 Thumb\nwait not-on-the-screen 50\n")
	if cases, out = cases+", "+failed, out+out2; cases != "finds none PASS, removes the PIN PASS, fails FAIL" {
		t.Fatalf("cases %s\n%s", cases, out)
	}
	if n := strings.Count(out, "lock-finger: removed at the end of the case: <nil>"); n != 3 {
		t.Errorf("removed at the end of %d cases, not 3:\n%s", n, out)
	}
	if st := ks.LockStatus(); st.PIN || len(st.Fingers) > 0 || st.Failures != 0 || len(c.lock.st.Fingers) > 0 {
		t.Fatalf("after the cases: %+v, the Shell's %+v", st, c.lock.st)
	}

	if _, err := ks.SetLockPIN("", "2468"); err != nil {
		t.Fatal(err)
	}
	cases, out = run("== an earlier PIN\nlock-pin 2468\nlock-finger 2468 Thumb\n" + unlocks("Thumb"))
	if st := ks.LockStatus(); cases != "an earlier PIN PASS" || !st.PIN || len(st.Fingers) > 0 {
		t.Fatalf("under an earlier case's PIN: %s, %+v\n%s", cases, st, out)
	}
	ch, err := ks.EnrollChallenge()
	if err != nil {
		t.Fatal(err)
	}
	res, err := ks.VerifyLockPIN("2468", ch)
	if err != nil {
		t.Fatal(err)
	}
	steps, err := ks.EnrollBegin(res.Token, "Index")
	for i := 0; err == nil && i < steps; i++ {
		go func() {
			for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && !sim.Touch("index"); time.Sleep(time.Millisecond) {
			}
		}()
		_, err = ks.EnrollNext(context.Background())
	}
	if err != nil {
		t.Fatal(err)
	}
	c.lockRefresh(nil)
	cases, out = run("== an earlier finger\nlock-pin 2468\nlock-finger 2468 Thumb\n" + unlocks("index"))
	if st := ks.LockStatus(); cases != "an earlier finger PASS" || len(st.Fingers) != 1 || st.Fingers[0].Name != "Index" || strings.Contains(out, "lock-finger:") {
		t.Fatalf("an earlier case's finger: %s, %+v\n%s", cases, st, out)
	}
}
