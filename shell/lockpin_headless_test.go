package shell

import (
	"strings"
	"testing"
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
