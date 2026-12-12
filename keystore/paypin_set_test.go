package keystore

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
)

func confirmPay(ls *lockStore, pin string) (PINResult, error) {
	_, r, err := ls.Confirm("com.phone.wallet", "pay", "", "p", "x", pin)
	return r, err
}

func TestPayPINTriesAndWaits(t *testing.T) {
	ls := openLock(t, "")
	for i := 1; i <= 4; i++ {
		r, err := confirmPay(ls, "000000")
		if !errors.Is(err, ErrWrongPIN) || r.Left != 5-i || r.WaitMS != 0 {
			t.Fatalf("wrong PIN %d: %+v %v", i, r, err)
		}
	}
	r, err := confirmPay(ls, "000000")
	if !errors.Is(err, ErrPINWait) || r.WaitMS != 30_000 || r.Failures != 5 {
		t.Fatalf("fifth wrong PIN: %+v %v", r, err)
	}
	ls.pass(10 * time.Second)
	if r, err := confirmPay(ls, DefaultPIN); !errors.Is(err, ErrPINWait) || r.WaitMS != 20_000 {
		t.Fatalf("the right PIN during the wait: %+v %v", r, err)
	}
	if st := ls.PayStatus(); st.Failures != 5 || st.WaitMS != 20_000 || !st.Default {
		t.Fatalf("status during the wait: %+v", st)
	}
	ls.pass(20 * time.Second)
	if r, err := confirmPay(ls, "000000"); !errors.Is(err, ErrPINWait) || r.WaitMS != 30_000 {
		t.Fatalf("sixth wrong PIN: %+v %v", r, err)
	}
	ls.pass(30 * time.Second)
	if r, err := confirmPay(ls, DefaultPIN); err != nil || !r.OK {
		t.Fatalf("the right PIN after the wait: %+v %v", r, err)
	}
	if st := ls.PayStatus(); st.Failures != 0 || st.WaitMS != 0 {
		t.Fatalf("status after the right PIN: %+v", st)
	}
}

// A restart of phone-keystored keeps the count and starts the wait again:
// it never shortens it.
func TestPayPINWaitSurvivesARestart(t *testing.T) {
	ls := openLock(t, "")
	for range 5 {
		confirmPay(ls, "000000")
	}
	ls.pass(25 * time.Second)
	again := openLock(t, ls.dir)
	if r, err := confirmPay(again, DefaultPIN); !errors.Is(err, ErrPINWait) || r.WaitMS != 30_000 || r.Failures != 5 {
		t.Fatalf("after a restart: %+v %v", r, err)
	}
	again.pass(30 * time.Second)
	if r, err := confirmPay(again, DefaultPIN); err != nil || !r.OK {
		t.Fatalf("after the wait: %+v %v", r, err)
	}
}

func TestPayPINChange(t *testing.T) {
	ls := openLock(t, "")
	for _, bad := range []string{"", "12345", "1234567", "12a456", "\uff11\uff12\uff13\uff14\uff15\uff16"} {
		if _, err := ls.SetPayPIN(DefaultPIN, bad); !errors.Is(err, ErrPayPINFormat) {
			t.Fatalf("new PIN %q: %v", bad, err)
		}
	}
	if r, err := ls.SetPayPIN("000000", "135790"); err != nil || r.OK || r.Left != 4 {
		t.Fatalf("a change with a wrong old PIN: %+v %v", r, err)
	}
	if r, err := ls.SetPayPIN(DefaultPIN, "135790"); err != nil || !r.OK {
		t.Fatalf("change: %+v %v", r, err)
	}
	if st := ls.PayStatus(); st.Default || st.Failures != 0 {
		t.Fatalf("status after the change: %+v", st)
	}
	raw, _ := os.ReadFile(PayPath(ls.dir))
	if bytes.Contains(raw, []byte("135790")) || !bytes.Contains(raw, []byte(`"iter": 1000`)) {
		t.Fatalf("pin.json: %s", raw)
	}
	if _, err := confirmPay(ls, DefaultPIN); !errors.Is(err, ErrWrongPIN) {
		t.Fatalf("the old PIN after the change: %v", err)
	}
	if r, err := confirmPay(ls, "135790"); err != nil || !r.OK {
		t.Fatalf("the new PIN: %+v %v", r, err)
	}
	again := openLock(t, ls.dir)
	if r, err := confirmPay(again, "135790"); err != nil || !r.OK {
		t.Fatalf("the new PIN after a restart: %+v %v", r, err)
	}
	if r, err := again.SetPayPIN("135790", DefaultPIN); err != nil || !r.OK || !again.PayStatus().Default {
		t.Fatalf("back to the factory default: %+v %v %+v", r, err, again.PayStatus())
	}
}

// A change during the wait waits too: the old PIN is not checked.
func TestPayPINChangeWaits(t *testing.T) {
	ls := openLock(t, "")
	for range 5 {
		confirmPay(ls, "000000")
	}
	if r, err := ls.SetPayPIN(DefaultPIN, "135790"); err != nil || r.OK || r.WaitMS != 30_000 {
		t.Fatalf("a change during the wait: %+v %v", r, err)
	}
	if !ls.PayStatus().Default {
		t.Fatal("the PIN changed during the wait")
	}
}

// A new payment PIN voids the fingerprint payment keys of every app and
// mini-program, as a finger added or removed does; the next payment by PIN
// makes them again.
func TestPayPINChangeVoidsBioKeys(t *testing.T) {
	ls := openLock(t, "")
	ls.SetLockPIN("", "2468")
	ls.enrol(t, "2468", "thumb", "Thumb")
	ids := []string{"com.phone.wallet", "com.phone.chat/shop"}
	var keys []string
	for _, id := range ids {
		if err := ls.EnsureBioKey(id, "pay-bio", ""); err != nil {
			t.Fatal(err)
		}
		dir, _ := ls.keyDir(id)
		keys = append(keys, filepath.Join(dir, "pay-bio.json"))
	}
	if _, _, err := ls.Confirm("com.phone.wallet", "pay", "", "p", "x", DefaultPIN); err != nil {
		t.Fatal(err)
	}
	plain, _ := ls.keyDir("com.phone.wallet")
	plain = filepath.Join(plain, "pay.json")
	for _, k := range append(keys, plain) {
		if _, err := os.Stat(k); err != nil {
			t.Fatalf("before the change: %v", err)
		}
	}
	if r, err := ls.SetPayPIN(DefaultPIN, "135790"); err != nil || !r.OK {
		t.Fatalf("change: %+v %v", r, err)
	}
	for _, k := range keys {
		if _, err := os.Stat(k); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s outlived the payment PIN it was made under: %v", k, err)
		}
	}
	if _, err := os.Stat(plain); err != nil {
		t.Fatalf("the PIN's own key went too: %v", err)
	}
	if _, err := ls.Authenticate(context.Background(), "com.phone.wallet", "pay-bio"); !errors.Is(err, ErrNoBioKey) {
		t.Fatalf("a fingerprint after the change: %v", err)
	}
	if _, _, err := ls.Confirm("com.phone.wallet", "pay", "", "p", "x", "135790"); err != nil {
		t.Fatal(err)
	}
	if err := ls.EnsureBioKey("com.phone.wallet", "pay-bio", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keys[0]); err != nil {
		t.Fatalf("made again after the new PIN: %v", err)
	}
}

// pin.json cut short: from the copy kept of it. Both damaged: no payment
// PIN is right (not the factory default either), and the status says so.
func TestPayPINFileDamaged(t *testing.T) {
	ls := openLock(t, "")
	if r, err := ls.SetPayPIN(DefaultPIN, "135790"); err != nil || !r.OK {
		t.Fatalf("change: %+v %v", r, err)
	}
	cut(t, PayPath(ls.dir))
	again := openLock(t, ls.dir)
	if r, err := confirmPay(again, "135790"); err != nil || !r.OK {
		t.Fatalf("from the copy: %+v %v", r, err)
	}
	cut(t, PayPath(ls.dir), PayPath(ls.dir)+statefile.Bak)
	broken := openLock(t, ls.dir)
	for _, pin := range []string{"135790", DefaultPIN} {
		if _, err := confirmPay(broken, pin); !errors.Is(err, ErrPayDamaged) {
			t.Fatalf("%s with both files damaged: %v", pin, err)
		}
	}
	if _, err := broken.SetPayPIN("135790", "246802"); !errors.Is(err, ErrPayDamaged) {
		t.Fatalf("a change with both files damaged: %v", err)
	}
	if !broken.PayStatus().Damaged || len(broken.Damage()) == 0 {
		t.Fatalf("status %+v, damage %q", broken.PayStatus(), broken.Damage())
	}
}
