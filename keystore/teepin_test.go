package keystore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/statefile"
)

// teeLock is a lock store of dir ("": a new one) over the TEE backend of
// cfg.
func teeLock(t *testing.T, dir string, cfg TEE) *lockStore {
	t.Helper()
	ls := lockWith(t, dir, func(ls *lockStore) Backend {
		be, why, err := SelectBackend(ls.dir, cfg)
		if _, ok := be.(*teeBackend); err != nil || !ok {
			t.Fatalf("%T (%s), not the TEE backend: %v", be, why, err)
		}
		return be
	})
	t.Cleanup(ls.CancelSensor)
	return ls
}

// holding names the files under dir that hold b, or its hex.
func holding(t *testing.T, dir string, b []byte) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(raw, b) || bytes.Contains(raw, []byte(hex.EncodeToString(b))) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// On a TEE phone whose TA speaks protocol 1.4 the lock screen's PIN is
// checked in the TA (43-phone-partitions.md §11.5): no file of the state
// directory, the seed beside it, holds what the PIN stretches to, so a
// copy of the data partition checks no guess; the TA counts each wrong
// one, gives ta.PINWaits' waits and refuses even the right PIN during
// one; the count is the TA's, which neither a state directory copied
// back from before the tries, a restart of phone-keystored nor a
// restart of the phone (the TEE's time starting again, the whole wait
// again) takes back; the right PIN after the wait unlocks, and a new PIN
// follows into the TA, its domain recorded.
func TestTEELockPIN(t *testing.T) {
	f := newFakeTA()
	dials := 0
	cfg := teeOf(t, f, &dials, nil)
	ls := teeLock(t, "", cfg)
	if r, err := ls.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatalf("lock PIN: %+v %v", r, err)
	}
	raw, err := os.ReadFile(ls.lockPath())
	if err != nil {
		t.Fatal(err)
	}
	var file lockFile
	if err := json.Unmarshal(raw, &file); err != nil || file.Hash != TEEPINHash || file.Salt == "" || file.Iter != 1000 {
		t.Fatalf("lock.json: %s %v", raw, err)
	}
	tb := ls.be.(*teeBackend)
	k := ls.derived(lockPIN)
	salt, _ := hex.DecodeString(file.Salt)
	if found := holding(t, ls.dir, hashPIN(tb.secret(k), "2468", salt, file.Iter)); len(found) > 0 {
		t.Errorf("what the right PIN stretches to, in %v", found)
	}
	class := teeClass(k)
	if rec := readDeviceTEE(t, ls.dir); !slices.Contains(rec.Data, hex.EncodeToString(ta.DataDomain(class))) {
		t.Errorf("the lock PIN's domain is not recorded: %+v", rec)
	}
	if f.data.PINRecords() != 1 {
		t.Errorf("%d PIN records in the TA", f.data.PINRecords())
	}

	before := t.TempDir()
	copyTree(t, ls.dir, before)
	f.data.Advance(time.Hour)
	for i := 1; i <= 5; i++ {
		want := PINResult{Failures: i, Left: 5 - i}
		if i == 5 {
			want = PINResult{Failures: 5, WaitMS: 30000}
		}
		if r, err := ls.VerifyLockPIN("1357", 0); err != nil || r != want {
			t.Fatalf("wrong PIN %d: %+v %v, want %+v", i, r, err, want)
		}
	}
	if r, err := ls.VerifyLockPIN("2468", 0); err != nil || r.OK || r.Failures != 5 || r.WaitMS != 30000 {
		t.Errorf("the right PIN during the wait: %+v %v", r, err)
	}
	if n, wait, _ := f.data.PINTries(class); n != 5 || wait != 30*time.Second {
		t.Errorf("the TA counted %d, a wait of %v", n, wait)
	}

	ls.CancelSensor()
	if err := os.RemoveAll(ls.dir); err != nil {
		t.Fatal(err)
	}
	copyTree(t, before, ls.dir)
	again := teeLock(t, ls.dir, cfg)
	if st := again.LockStatus(); !st.PIN || st.Failures != 5 || st.WaitMS != 30000 {
		t.Errorf("the state directory copied back from before the tries, phone-keystored restarted: %+v", st)
	}
	f.data.Advance(20 * time.Second)
	f.data.Reboot(time.Second)
	again = teeLock(t, ls.dir, cfg)
	if st := again.LockStatus(); st.Failures != 5 || st.WaitMS != 30000 {
		t.Errorf("after the phone restarted: %+v, want the whole wait again", st)
	}
	f.data.Advance(30 * time.Second)
	if r, err := again.VerifyLockPIN("2468", 0); err != nil || !r.OK {
		t.Fatalf("the right PIN after the wait: %+v %v", r, err)
	}
	if st := again.LockStatus(); st.Failures != 0 || st.WaitMS != 0 {
		t.Errorf("after the right PIN: %+v", st)
	}
	if r, err := again.SetLockPIN("2468", "1357"); err != nil || !r.OK {
		t.Fatalf("a new PIN: %+v %v", r, err)
	}
	if r, err := again.VerifyLockPIN("2468", 0); err != nil || r.OK || r.Failures != 1 {
		t.Errorf("the PIN before: %+v %v", r, err)
	}
	if r, err := again.VerifyLockPIN("1357", 0); err != nil || !r.OK {
		t.Errorf("the new PIN: %+v %v", r, err)
	}

	t.Run("a TA before 1.4", func(t *testing.T) {
		old := newFakeTA()
		old.proto = 0x00010003
		ls := teeLock(t, "", teeOf(t, old, &dials, nil))
		if r, err := ls.SetLockPIN("", "2468"); err != nil || !r.OK {
			t.Fatalf("lock PIN: %+v %v", r, err)
		}
		if ls.lk.file.Hash == TEEPINHash || old.data.PINRecords() != 0 {
			t.Errorf("enrolled in a TA that checks no PIN: %+v", ls.lk.file)
		}
		if r, err := ls.VerifyLockPIN("2468", 0); err != nil || !r.OK {
			t.Errorf("checked in software: %+v %v", r, err)
		}
		ls.lk.file.Hash = TEEPINHash
		if _, err := ls.VerifyLockPIN("2468", 0); err == nil || !strings.Contains(err.Error(), "checks no PIN") {
			t.Errorf("the TA's PIN on a TA that checks none: %v", err)
		}
	})
}

// The credential class's blob under the lock PIN counts its tries in the
// TA too: during the wait after five wrong ones even the right PIN does
// not open it, and phone-keystored says why; after the wait it does.
func TestTEECredentialPINWait(t *testing.T) {
	f := newFakeTA()
	dk, _ := teeDataKeys(t, f)
	if _, err := dk.Ensure(datacrypt.CE); err != nil {
		t.Fatal(err)
	}
	if err := dk.ChangePIN("", "2468", nil); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		if _, err := added(t, dk, datacrypt.CE, "1357"); !errors.Is(err, ErrDataKeyPIN) {
			t.Fatalf("wrong PIN %d: %v", i, err)
		}
	}
	_, err := added(t, dk, datacrypt.CE, "2468")
	if !ta.IsResult(err, ta.ResultAccessDenied) || !strings.Contains(err.Error(), "until the wait after its last wrong one is over") {
		t.Errorf("the right PIN during the wait: %v", err)
	}
	f.data.Advance(30 * time.Second)
	mustAdd(t, dk, datacrypt.CE, "2468")
	if n, wait, _ := f.data.PINTries(teeClass(dk.derived(dataLabels[datacrypt.CE]))); n != 0 || wait != 0 {
		t.Errorf("after the right PIN: %d, a wait of %v", n, wait)
	}
}

// phone-keystored's user, in a TA session of its own, cannot take back
// the count of wrong PINs at the credential class's key (protocol 1.6):
// after four it enrolls a verifier it knows into that class's domain and
// checks it right, which before set the count to 0 and so gave it guesses
// at the lock PIN without end; the TA refuses the enrolment, the check
// finds no verifier, PIN_FORGET keeps the record, and the fifth wrong PIN
// brings the wait, which refuses the right one. A verifier enrolled first
// keeps the class's key from going under the lock PIN, which the TEE
// backend says, until it is dropped.
func TestTEECredentialPINEnroll(t *testing.T) {
	f := newFakeTA()
	dk, _ := teeDataKeys(t, f)
	if _, err := dk.Ensure(datacrypt.CE); err != nil {
		t.Fatal(err)
	}
	if err := dk.ChangePIN("", "2468", nil); err != nil {
		t.Fatal(err)
	}
	class := teeClass(dk.derived(dataLabels[datacrypt.CE]))
	known := bytes.Repeat([]byte{0x5a}, ta.DataPINLen)
	for i := 1; i <= 4; i++ {
		if _, err := added(t, dk, datacrypt.CE, "1357"); !errors.Is(err, ErrDataKeyPIN) {
			t.Fatalf("wrong PIN %d: %v", i, err)
		}
	}
	if err := f.PINEnroll(class, known); !ta.IsResult(err, ta.ResultAccessConflict) {
		t.Errorf("a verifier enrolled into the credential class's domain: %v", err)
	}
	if n, wait, err := f.PINCheck(class, known); !ta.IsResult(err, ta.ResultItemNotFound) {
		t.Errorf("a check of it: %d wrong tries, a wait of %v, %v", n, wait, err)
	}
	if err := f.PINForget(class); !ta.IsResult(err, ta.ResultAccessConflict) {
		t.Errorf("the class's record forgotten: %v", err)
	}
	if n, wait, err := f.PINTries(class); err != nil || n != 4 || wait != 0 {
		t.Fatalf("after the enrolment and the check: %d wrong tries, a wait of %v, %v; want the 4 counted", n, wait, err)
	}
	if _, err := added(t, dk, datacrypt.CE, "1357"); !errors.Is(err, ErrDataKeyPIN) {
		t.Fatalf("wrong PIN 5: %v", err)
	}
	if _, err := added(t, dk, datacrypt.CE, "2468"); !ta.IsResult(err, ta.ResultAccessDenied) {
		t.Errorf("the right PIN during the wait after the fifth: %v", err)
	}
	f.data.Advance(30 * time.Second)
	mustAdd(t, dk, datacrypt.CE, "2468")

	t.Run("a verifier first", func(t *testing.T) {
		f := newFakeTA()
		dk, _ := teeDataKeys(t, f)
		if _, err := dk.Ensure(datacrypt.CE); err != nil {
			t.Fatal(err)
		}
		class := teeClass(dk.derived(dataLabels[datacrypt.CE]))
		if err := f.PINEnroll(class, known); err != nil {
			t.Fatal(err)
		}
		err := dk.ChangePIN("", "2468", nil)
		if !ta.IsResult(err, ta.ResultAccessConflict) || !strings.Contains(err.Error(), "puts none of its keys under a PIN") {
			t.Fatalf("the credential class's key put under the lock PIN beside a verifier: %v", err)
		}
		mustAdd(t, dk, datacrypt.CE, "")
		if err := f.PINForget(class); err != nil {
			t.Fatal(err)
		}
		if err := dk.ChangePIN("", "2468", nil); err != nil {
			t.Fatalf("the verifier dropped: %v", err)
		}
		mustAdd(t, dk, datacrypt.CE, "2468")
	})
}

// teeReset empties dir as a factory reset does on a TEE phone (package
// wipe): the factory's files, the seed and the TA's record stay, and a new
// data salt is written; the TA keeps what it kept.
func teeReset(t *testing.T, dir string) {
	t.Helper()
	keep := t.TempDir()
	for _, rel := range []string{"factory", "keystore/device-tee.json", "keystore/seed.key"} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(keep, rel)), 0o700); err != nil {
			t.Fatal(err)
		}
		copyTree(t, filepath.Join(dir, rel), filepath.Join(keep, rel))
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	copyTree(t, keep, dir)
	if err := NewDataSalt(dir); err != nil {
		t.Fatal(err)
	}
}

// A factory reset of a TEE phone without phone-datakeys (an image without
// the user data's encryption) ends the lock screen PIN's record of the
// installation it wiped at phone-keystored's next start: EndInstallations,
// as root, has the TA destroy its domain, so its count, waits and verifier
// go, PIN_TRIES finds no record, and the TA's record of the state
// directory names it no more. A TA failing the destroy keeps the domain
// recorded, destroyed at the next start; a start with nothing ended dials
// no TA, nor does one where the state directory has no record or no data
// salt yet. The new installation's PIN is then the TA's only record.
// Before, only phone-datakeys' first data key ended an installation.
func TestTEELockPINReset(t *testing.T) {
	f := newFakeTA()
	dials := 0
	cfg := teeOf(t, f, &dials, nil)
	ls := teeLock(t, "", cfg)
	if r, err := ls.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatalf("lock PIN: %+v %v", r, err)
	}
	f.data.Advance(time.Hour)
	for range 3 {
		if r, err := ls.VerifyLockPIN("1357", 0); err != nil || r.OK {
			t.Fatalf("a wrong PIN: %+v %v", r, err)
		}
	}
	oldClass := teeClass(ls.derived(lockPIN))
	oldDom := hex.EncodeToString(ta.DataDomain(oldClass))
	dir := ls.dir
	ls.CancelSensor()
	before := dials
	if ended, err := EndInstallations(dir, cfg); err != nil || len(ended) != 0 || dials != before {
		t.Errorf("before a reset: %v %v, %d dials", ended, err, dials-before)
	}

	teeReset(t, dir)
	if n, _, err := f.data.PINTries(oldClass); err != nil || n != 3 {
		t.Fatalf("the wiped installation's record before keystored's start: %d %v", n, err)
	}
	f.destroyFail = taErr(ta.ResultBusy)
	if _, err := EndInstallations(dir, cfg); !ta.IsResult(err, ta.ResultBusy) || !slices.Contains(readDeviceTEE(t, dir).Data, oldDom) || !f.data.PINKept(oldClass) {
		t.Errorf("the TA failing the destroy: %v, recorded %v", err, readDeviceTEE(t, dir).Data)
	}
	f.destroyFail = nil
	ended, err := EndInstallations(dir, cfg)
	if err != nil || !slices.Equal(ended, []string{oldDom}) {
		t.Fatalf("ended %v: %v", ended, err)
	}
	if _, _, err := f.data.PINTries(oldClass); !ta.IsResult(err, ta.ResultItemNotFound) || f.data.PINKept(oldClass) {
		t.Errorf("the wiped installation's PIN record after keystored's start: %v", err)
	}
	if rec := readDeviceTEE(t, dir); slices.Contains(rec.Data, oldDom) {
		t.Errorf("the ended domain still recorded: %v", rec.Data)
	}
	before = dials
	if ended, err := EndInstallations(dir, cfg); err != nil || len(ended) != 0 || dials != before {
		t.Errorf("the next start: %v %v, %d dials", ended, err, dials-before)
	}

	again := teeLock(t, dir, cfg)
	if st := again.LockStatus(); st.PIN || st.Failures != 0 {
		t.Errorf("the new installation: %+v", st)
	}
	if r, err := again.SetLockPIN("", "1357"); err != nil || !r.OK {
		t.Fatalf("the new installation's PIN: %+v %v", r, err)
	}
	newDom := hex.EncodeToString(ta.DataDomain(teeClass(again.derived(lockPIN))))
	if f.data.PINRecords() != 1 || !slices.Equal(readDeviceTEE(t, dir).Data, []string{newDom}) {
		t.Errorf("%d PIN records in the TA, recorded %v, want %s alone", f.data.PINRecords(), readDeviceTEE(t, dir).Data, newDom)
	}

	before = dials
	for name, setup := range map[string]func(dir string){
		"no record": func(string) {},
		"no data salt": func(dir string) {
			copyTree(t, DeviceTEEPath(ls.dir), filepath.Join(dir, "keystore", "device-tee.json"))
		},
	} {
		state := t.TempDir()
		if err := os.MkdirAll(filepath.Join(state, "keystore"), 0o700); err != nil {
			t.Fatal(err)
		}
		setup(state)
		if ended, err := EndInstallations(state, cfg); err != nil || len(ended) != 0 || dials != before {
			t.Errorf("%s: %v %v, %d dials", name, ended, err, dials-before)
		}
	}
}

// Removing the lock screen PIN the TA checks has the TA drop its verifier
// (PIN_FORGET, protocol 1.5): its record goes with the PIN's file's hash,
// after a wrong try too (the right PIN that removes it clears the count),
// and the TA checks the old PIN no more. A TA before 1.5 keeps it. Before,
// the verifier stayed in the TA after the PIN was removed.
func TestTEEClearLockPIN(t *testing.T) {
	for _, c := range []struct {
		name  string
		proto uint32
		kept  bool
	}{{"protocol 1.5 and later", ta.Protocol, false}, {"a TA of 1.4", ta.PINProtocol, true}} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeTA()
			f.proto = c.proto
			dials := 0
			ls := teeLock(t, "", teeOf(t, f, &dials, nil))
			if r, err := ls.SetLockPIN("", "2468"); err != nil || !r.OK {
				t.Fatalf("lock PIN: %+v %v", r, err)
			}
			class := teeClass(ls.derived(lockPIN))
			f.data.Advance(time.Hour)
			if r, err := ls.VerifyLockPIN("1357", 0); err != nil || r.OK || r.Failures != 1 {
				t.Fatalf("a wrong PIN: %+v %v", r, err)
			}
			if r, err := ls.ClearLockPIN("2468"); err != nil || !r.OK {
				t.Fatalf("clear: %+v %v", r, err)
			}
			if st := ls.LockStatus(); st.PIN || st.Failures != 0 {
				t.Errorf("after the PIN was removed: %+v", st)
			}
			if kept := f.data.PINKept(class); kept != c.kept {
				t.Errorf("the TA keeps the removed PIN's record: %v, want %v", kept, c.kept)
			}
		})
	}
}

// renewedClass is the class of label's PIN as the TA takes it, in the
// domain a reset gave it where the state directory's record names one.
func renewedClass(t *testing.T, ls *lockStore, label string) []byte {
	t.Helper()
	var rec struct {
		Renewed map[string]string `json:"renewed"`
	}
	raw, err := os.ReadFile(DeviceTEEPath(ls.dir))
	if err != nil || json.Unmarshal(raw, &rec) != nil {
		t.Fatalf("%s: %s %v", DeviceTEEPath(ls.dir), raw, err)
	}
	k := ls.derived(label)
	if n := rec.Renewed[label]; n != "" {
		k.Label += "/" + n
	}
	return teeClass(k)
}

// On a TEE phone whose TA checks PINs the payment PIN is checked there as
// the lock screen's is. The factory default stays the REE's, recorded as
// such: its wrong tries counted in the software backend's files, no record
// in the TA. A PIN set has its verifier in the TA, in a domain of its own,
// recorded; pin.json keeps the salt, the rounds and TEEPINHash, and no file
// what the PIN stretches to; the TA counts the wrong tries and gives the
// waits, which neither a state directory copied back from before the tries
// nor phone-keystored's restart takes back; the right PIN after the wait
// confirms; back to the factory default, the TA drops the verifier. Before,
// the payment PIN's hash and its count were in pin.json.
func TestTEEPayPIN(t *testing.T) {
	f := newFakeTA()
	dials := 0
	cfg := teeOf(t, f, &dials, nil)
	ls := teeLock(t, "", cfg)
	class := teeClass(ls.derived(paymentPIN))
	if r, err := confirmPay(ls, "000000"); !errors.Is(err, ErrWrongPIN) || r.Failures != 1 {
		t.Fatalf("a wrong PIN beside the factory default: %+v %v", r, err)
	}
	if st := ls.PayStatus(); !st.Default || st.Failures != 1 || f.data.PINKept(class) {
		t.Fatalf("the factory default: %+v, a record in the TA: %v", st, f.data.PINKept(class))
	}
	if n, _ := readTries(triesPath(PayPath(ls.dir))); n != 1 {
		t.Errorf("the factory default's wrong try in its files: %d", n)
	}
	if r, err := ls.SetPayPIN(DefaultPIN, "135790"); err != nil || !r.OK {
		t.Fatalf("set: %+v %v", r, err)
	}
	var file payFile
	raw, err := os.ReadFile(PayPath(ls.dir))
	if err != nil || json.Unmarshal(raw, &file) != nil || file.Hash != TEEPINHash || file.Salt == "" || file.Iter != 1000 || file.Default {
		t.Fatalf("pin.json: %s %v", raw, err)
	}
	tb := ls.be.(*teeBackend)
	salt, _ := hex.DecodeString(file.Salt)
	if found := holding(t, ls.dir, hashPIN(tb.secret(ls.derived(paymentPIN)), "135790", salt, file.Iter)); len(found) > 0 {
		t.Errorf("what the right PIN stretches to, in %v", found)
	}
	if rec := readDeviceTEE(t, ls.dir); !slices.Contains(rec.Data, hex.EncodeToString(ta.DataDomain(class))) {
		t.Errorf("the payment PIN's domain is not recorded: %+v", rec)
	}
	if st := ls.PayStatus(); st.Default || st.Failures != 0 || !f.data.PINKept(class) {
		t.Fatalf("set: %+v, a record in the TA: %v", st, f.data.PINKept(class))
	}

	before := t.TempDir()
	copyTree(t, ls.dir, before)
	f.data.Advance(time.Hour)
	for i := 1; i <= 4; i++ {
		if r, err := confirmPay(ls, "000000"); !errors.Is(err, ErrWrongPIN) || r.Failures != i || r.Left != 5-i {
			t.Fatalf("wrong PIN %d: %+v %v", i, r, err)
		}
	}
	if r, err := confirmPay(ls, "000000"); !errors.Is(err, ErrPINWait) || r.Failures != 5 || r.WaitMS != 30000 {
		t.Fatalf("wrong PIN 5: %+v %v", r, err)
	}
	if r, err := confirmPay(ls, "135790"); !errors.Is(err, ErrPINWait) || r.WaitMS != 30000 {
		t.Errorf("the right PIN during the wait: %+v %v", r, err)
	}
	if n, wait, _ := f.data.PINTries(class); n != 5 || wait != 30*time.Second {
		t.Errorf("the TA counted %d, a wait of %v", n, wait)
	}
	ls.CancelSensor()
	if err := os.RemoveAll(ls.dir); err != nil {
		t.Fatal(err)
	}
	copyTree(t, before, ls.dir)
	again := teeLock(t, ls.dir, cfg)
	if st := again.PayStatus(); st.Failures != 5 || st.WaitMS != 30000 {
		t.Errorf("the state directory copied back from before the tries, phone-keystored restarted: %+v", st)
	}
	f.data.Advance(30 * time.Second)
	if r, err := confirmPay(again, "135790"); err != nil || !r.OK {
		t.Fatalf("the right PIN after the wait: %+v %v", r, err)
	}
	if r, err := again.SetPayPIN("135790", DefaultPIN); err != nil || !r.OK || !again.PayStatus().Default {
		t.Fatalf("back to the factory default: %+v %v", r, err)
	}
	if f.data.PINKept(class) {
		t.Error("the TA keeps the verifier of the PIN the factory default replaced")
	}
	if r, err := confirmPay(again, DefaultPIN); err != nil || !r.OK {
		t.Errorf("the factory default: %+v %v", r, err)
	}
}

// The parental PIN is checked in the TA as the lock screen's is, in a
// domain of its own. A reset through the parent's account, after five
// wrong ones and during the wait, puts the new PIN in a new domain (the TA
// keeps a domain's count when a verifier is enrolled there again): the new
// PIN is right at once, the old one opens nothing (its verifier dropped)
// and its count stays behind in the old domain, which root's sweep at
// phone-keystored's next start destroys, the new one left and recorded; a
// restart finds the new domain in the record; removing the PIN drops its
// verifier. A damaged parent.json is replaced the same way. Before, the
// parental PIN's hash and count were in parent.json.
func TestTEEParentPIN(t *testing.T) {
	f := newFakeTA()
	dials := 0
	cfg := teeOf(t, f, &dials, nil)
	ls := teeLock(t, "", cfg)
	if r, err := ls.SetParentPIN("", "1357"); err != nil || !r.OK {
		t.Fatalf("set: %+v %v", r, err)
	}
	var file parentFile
	raw, err := os.ReadFile(ls.parentPath())
	if err != nil || json.Unmarshal(raw, &file) != nil || file.Hash != TEEPINHash || file.Salt == "" || file.Iter != 1000 {
		t.Fatalf("parent.json: %s %v", raw, err)
	}
	tb := ls.be.(*teeBackend)
	salt, _ := hex.DecodeString(file.Salt)
	stretched := hashPIN(tb.secret(ls.derived(parentalPIN)), "1357", salt, file.Iter)
	if found := holding(t, ls.dir, stretched); len(found) > 0 {
		t.Errorf("what the right PIN stretches to, in %v", found)
	}
	old := renewedClass(t, ls, parentalPIN)
	oldDom := hex.EncodeToString(ta.DataDomain(old))
	if !f.data.PINKept(old) || !slices.Contains(readDeviceTEE(t, ls.dir).Data, oldDom) {
		t.Fatalf("the parental PIN's domain: in the TA %v, recorded %v", f.data.PINKept(old), readDeviceTEE(t, ls.dir).Data)
	}
	f.data.Advance(time.Hour)
	for i := 1; i <= 5; i++ {
		if r, err := ls.VerifyParentPIN("0000"); err != nil || r.OK || r.Failures != i {
			t.Fatalf("wrong PIN %d: %+v %v", i, r, err)
		}
	}
	if r, err := ls.VerifyParentPIN("1357"); err != nil || r.OK || r.WaitMS != 30000 {
		t.Fatalf("the right PIN during the wait: %+v %v", r, err)
	}
	if n, wait, _ := f.data.PINTries(old); n != 5 || wait != 30*time.Second {
		t.Fatalf("the TA counted %d, a wait of %v", n, wait)
	}

	if r, err := ls.ResetParentPIN("2468"); err != nil || !r.OK {
		t.Fatalf("reset: %+v %v", r, err)
	}
	now := renewedClass(t, ls, parentalPIN)
	nowDom := hex.EncodeToString(ta.DataDomain(now))
	if bytes.Equal(now, old) {
		t.Fatal("the reset kept the domain, and with it the count of the wrong tries before")
	}
	if st := ls.ParentStatus(); !st.PIN || st.Failures != 0 || st.WaitMS != 0 {
		t.Errorf("after the reset: %+v", st)
	}
	if r, err := ls.VerifyParentPIN("1357"); err != nil || r.OK || r.Failures != 1 {
		t.Errorf("the PIN before: %+v %v", r, err)
	}
	if r, err := ls.VerifyParentPIN("2468"); err != nil || !r.OK {
		t.Fatalf("the new PIN: %+v %v", r, err)
	}
	if _, _, err := f.data.PINCheck(old, stretched); !ta.IsResult(err, ta.ResultItemNotFound) {
		t.Errorf("the PIN before in its domain: %v, want its verifier dropped", err)
	}
	if n, _, err := f.data.PINTries(old); err != nil || n != 5 {
		t.Errorf("the domain before: %d %v, want its count until root ends it", n, err)
	}
	if rec := readDeviceTEE(t, ls.dir); !slices.Contains(rec.Data, oldDom) || !slices.Contains(rec.Data, nowDom) {
		t.Errorf("recorded %v, want %s and %s", rec.Data, oldDom, nowDom)
	}
	ls.CancelSensor()
	ended, err := EndInstallations(ls.dir, cfg)
	if err != nil || !slices.Equal(ended, []string{oldDom}) {
		t.Fatalf("phone-keystored's next start ended %v, %v; want %s", ended, err, oldDom)
	}
	if rec := readDeviceTEE(t, ls.dir); f.data.PINKept(old) || !f.data.PINKept(now) || slices.Contains(rec.Data, oldDom) || !slices.Contains(rec.Data, nowDom) {
		t.Errorf("after the sweep: the domain before in the TA %v, the new one %v; recorded %v", f.data.PINKept(old), f.data.PINKept(now), rec.Data)
	}
	again := teeLock(t, ls.dir, cfg)
	if r, err := again.VerifyParentPIN("2468"); err != nil || !r.OK {
		t.Fatalf("the new PIN after a restart: %+v %v", r, err)
	}
	if r, err := again.ClearParentPIN("2468"); err != nil || !r.OK {
		t.Fatalf("clear: %+v %v", r, err)
	}
	if f.data.PINRecords() != 0 {
		t.Errorf("%d PIN records in the TA after the PIN was removed", f.data.PINRecords())
	}

	t.Run("a damaged parent.json", func(t *testing.T) {
		f := newFakeTA()
		cfg := teeOf(t, f, &dials, nil)
		ls := teeLock(t, "", cfg)
		if r, err := ls.SetParentPIN("", "1357"); err != nil || !r.OK {
			t.Fatalf("set: %+v %v", r, err)
		}
		old := renewedClass(t, ls, parentalPIN)
		f.data.Advance(time.Hour)
		for range 5 {
			ls.VerifyParentPIN("0000")
		}
		ls.CancelSensor()
		cut(t, ls.parentPath(), ls.parentPath()+statefile.Bak)
		broken := teeLock(t, ls.dir, cfg)
		if st := broken.ParentStatus(); !st.PIN || !st.Damaged {
			t.Fatalf("damaged: %+v", st)
		}
		if r, err := broken.ResetParentPIN("2468"); err != nil || !r.OK {
			t.Fatalf("reset: %+v %v", r, err)
		}
		if st := broken.ParentStatus(); !st.PIN || st.Damaged || st.Failures != 0 || st.WaitMS != 0 {
			t.Errorf("after the reset: %+v", st)
		}
		if r, err := broken.VerifyParentPIN("2468"); err != nil || !r.OK {
			t.Errorf("the new PIN: %+v %v", r, err)
		}
		if now := renewedClass(t, broken, parentalPIN); bytes.Equal(now, old) || !f.data.PINKept(now) {
			t.Errorf("the reset's domain: the one before %v, in the TA %v", bytes.Equal(now, old), f.data.PINKept(now))
		}
		if _, _, err := f.data.PINCheck(old, make([]byte, ta.DataPINLen)); !ta.IsResult(err, ta.ResultItemNotFound) {
			t.Errorf("the domain before: %v, want its verifier dropped", err)
		}
	})
}

// A payment or parental PIN set before the TA checked them (a hash in its
// file, the software backend's on a TEE phone) stays the software
// backend's: checked there, its wrong tries counted in its files and none
// in the TA, a right one leaving it so, until it is set again, which puts
// it in the TA. The payment PIN's oldest form (one SHA-256) is rewritten at
// its first right entry, as it always was: set again, so in the TA.
func TestTEEOtherPINsSetBefore(t *testing.T) {
	f := newFakeTA()
	dials := 0
	cfg := teeOf(t, f, &dials, nil)
	ls := teeLock(t, "", cfg)
	sw := ls.be.(*teeBackend).software
	rec, err := sw.EnrollPIN(ls.derived(parentalPIN), "1357", 1000)
	if err != nil {
		t.Fatal(err)
	}
	ls.pa.file = parentFile{Salt: rec.Salt, Hash: rec.Hash, Iter: rec.Iter}
	if err := ls.saveParent(); err != nil {
		t.Fatal(err)
	}
	if rec, err = sw.EnrollPIN(ls.derived(paymentPIN), "135790", 1000); err != nil {
		t.Fatal(err)
	}
	ls.py.file = payFile{Salt: rec.Salt, Hash: rec.Hash, Iter: rec.Iter}
	if err := ls.savePay(); err != nil {
		t.Fatal(err)
	}
	ls.CancelSensor()

	again := teeLock(t, ls.dir, cfg)
	if r, err := again.VerifyParentPIN("0000"); err != nil || r.OK || r.Failures != 1 {
		t.Errorf("a wrong parental PIN: %+v %v", r, err)
	}
	if r, err := confirmPay(again, "000000"); !errors.Is(err, ErrWrongPIN) || r.Failures != 1 {
		t.Errorf("a wrong payment PIN: %+v %v", r, err)
	}
	for _, p := range []string{ParentPath(ls.dir), PayPath(ls.dir)} {
		if n, _ := readTries(triesPath(p)); n != 1 {
			t.Errorf("%s's count in its files: %d", p, n)
		}
	}
	if r, err := again.VerifyParentPIN("1357"); err != nil || !r.OK {
		t.Errorf("the parental PIN set before: %+v %v", r, err)
	}
	if r, err := confirmPay(again, "135790"); err != nil || !r.OK {
		t.Errorf("the payment PIN set before: %+v %v", r, err)
	}
	if again.pa.file.Hash == TEEPINHash || again.py.file.Hash == TEEPINHash || f.data.PINRecords() != 0 {
		t.Fatalf("a right PIN set before moved: parental %q, payment %q, %d records in the TA", again.pa.file.Hash, again.py.file.Hash, f.data.PINRecords())
	}
	if r, err := again.SetParentPIN("1357", "2468"); err != nil || !r.OK {
		t.Fatalf("the parental PIN set again: %+v %v", r, err)
	}
	if r, err := again.SetPayPIN("135790", "246802"); err != nil || !r.OK {
		t.Fatalf("the payment PIN set again: %+v %v", r, err)
	}
	if again.pa.file.Hash != TEEPINHash || again.py.file.Hash != TEEPINHash || !f.data.PINKept(renewedClass(t, again, parentalPIN)) || !f.data.PINKept(teeClass(again.derived(paymentPIN))) {
		t.Errorf("set again, not in the TA: parental %q, payment %q, %d records", again.pa.file.Hash, again.py.file.Hash, f.data.PINRecords())
	}
	if r, err := again.VerifyParentPIN("2468"); err != nil || !r.OK {
		t.Errorf("the parental PIN in the TA: %+v %v", r, err)
	}
	if r, err := confirmPay(again, "246802"); err != nil || !r.OK {
		t.Errorf("the payment PIN in the TA: %+v %v", r, err)
	}

	t.Run("the payment PIN's oldest form", func(t *testing.T) {
		f := newFakeTA()
		cfg := teeOf(t, f, &dials, nil)
		ls := teeLock(t, "", cfg)
		salt := []byte("0123456789abcdef")
		sum := sha256.Sum256(append(append([]byte{}, salt...), "246813"...))
		ls.py.file = payFile{Salt: hex.EncodeToString(salt), Hash: hex.EncodeToString(sum[:])}
		if err := ls.savePay(); err != nil {
			t.Fatal(err)
		}
		ls.CancelSensor()
		again := teeLock(t, ls.dir, cfg)
		if r, err := confirmPay(again, "246813"); err != nil || !r.OK {
			t.Fatalf("the PIN of the old form: %+v %v", r, err)
		}
		if again.py.file.Hash != TEEPINHash || !f.data.PINKept(teeClass(again.derived(paymentPIN))) {
			t.Errorf("rewritten, not in the TA: %+v", again.py.file)
		}
		if r, err := confirmPay(again, "246813"); err != nil || !r.OK {
			t.Errorf("the PIN after the rewrite: %+v %v", r, err)
		}
	})
}

// A factory reset ends the domains of the three PINs of the installation
// it wiped, the parental PIN's before and after a reset among them:
// EndInstallations at phone-keystored's next start has the TA destroy them,
// their counts and verifiers, and the record names none; the new
// installation has the factory default payment PIN, no parental PIN, and
// the TA no record. Before, only the lock screen PIN's domain was in the
// TA.
func TestTEEPINsFactoryReset(t *testing.T) {
	f := newFakeTA()
	dials := 0
	cfg := teeOf(t, f, &dials, nil)
	ls := teeLock(t, "", cfg)
	for _, set := range []func() (PINResult, error){
		func() (PINResult, error) { return ls.SetLockPIN("", "2468") },
		func() (PINResult, error) { return ls.SetPayPIN(DefaultPIN, "135790") },
		func() (PINResult, error) { return ls.SetParentPIN("", "1357") },
	} {
		if r, err := set(); err != nil || !r.OK {
			t.Fatalf("a PIN set: %+v %v", r, err)
		}
	}
	f.data.Advance(time.Hour)
	if r, err := ls.VerifyParentPIN("0000"); err != nil || r.OK {
		t.Fatalf("a wrong parental PIN: %+v %v", r, err)
	}
	before := renewedClass(t, ls, parentalPIN)
	if r, err := ls.ResetParentPIN("9753"); err != nil || !r.OK {
		t.Fatalf("the parental PIN's reset: %+v %v", r, err)
	}
	if r, err := ls.VerifyLockPIN("1357", 0); err != nil || r.OK {
		t.Fatalf("a wrong lock PIN: %+v %v", r, err)
	}
	if _, err := confirmPay(ls, "000000"); !errors.Is(err, ErrWrongPIN) {
		t.Fatalf("a wrong payment PIN: %v", err)
	}
	if r, err := ls.VerifyParentPIN("0000"); err != nil || r.OK {
		t.Fatalf("a wrong parental PIN after the reset: %+v %v", r, err)
	}
	classes := map[string][]byte{
		"lock":                      teeClass(ls.derived(lockPIN)),
		"payment":                   teeClass(ls.derived(paymentPIN)),
		"parental before its reset": before,
		"parental":                  renewedClass(t, ls, parentalPIN),
	}
	var want []string
	for name, c := range classes {
		if n, _, err := f.data.PINTries(c); err != nil || n != 1 {
			t.Errorf("%s before the factory reset: %d wrong tries in the TA, %v", name, n, err)
		}
		want = append(want, hex.EncodeToString(ta.DataDomain(c)))
	}
	dir := ls.dir
	ls.CancelSensor()
	teeReset(t, dir)
	ended, err := EndInstallations(dir, cfg)
	slices.Sort(ended)
	slices.Sort(want)
	if err != nil || !slices.Equal(ended, want) {
		t.Fatalf("ended %v, %v; want %v", ended, err, want)
	}
	for name, c := range classes {
		if f.data.PINKept(c) {
			t.Errorf("%s: the TA keeps its record after the factory reset", name)
		}
	}
	if rec := readDeviceTEE(t, dir); len(rec.Data) != 0 {
		t.Errorf("the record names %v after the factory reset", rec.Data)
	}
	again := teeLock(t, dir, cfg)
	if st := again.PayStatus(); !st.Default || st.Failures != 0 {
		t.Errorf("the new installation's payment PIN: %+v", st)
	}
	if st := again.ParentStatus(); st.PIN || st.Failures != 0 {
		t.Errorf("the new installation's parental PIN: %+v", st)
	}
	if st := again.LockStatus(); st.PIN || st.Failures != 0 {
		t.Errorf("the new installation's lock PIN: %+v", st)
	}
	if f.data.PINRecords() != 0 {
		t.Errorf("%d PIN records in the TA", f.data.PINRecords())
	}
}

// Without a TA that checks PINs the payment and the parental PIN are what
// they were: the software backend's, a hash in their files and the count
// beside them, on a phone without a TEE and on one whose TA is older than
// protocol 1.4; the parental PIN's reset stays in its file too.
func TestOtherPINsWithoutTheTA(t *testing.T) {
	for _, c := range []struct {
		name string
		open func(t *testing.T) (*lockStore, *fakeTA)
	}{
		{"no TEE", func(t *testing.T) (*lockStore, *fakeTA) { return openLock(t, ""), nil }},
		{"a TA before 1.4", func(t *testing.T) (*lockStore, *fakeTA) {
			f := newFakeTA()
			f.proto = 0x00010003
			dials := 0
			return teeLock(t, "", teeOf(t, f, &dials, nil)), f
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ls, f := c.open(t)
			if r, err := ls.SetPayPIN(DefaultPIN, "135790"); err != nil || !r.OK {
				t.Fatalf("payment PIN: %+v %v", r, err)
			}
			if r, err := ls.SetParentPIN("", "1357"); err != nil || !r.OK {
				t.Fatalf("parental PIN: %+v %v", r, err)
			}
			if r, err := ls.VerifyParentPIN("0000"); err != nil || r.OK || r.Failures != 1 {
				t.Errorf("a wrong parental PIN: %+v %v", r, err)
			}
			if n, _ := readTries(triesPath(ParentPath(ls.dir))); n != 1 {
				t.Errorf("the parental PIN's count in its files: %d", n)
			}
			if r, err := ls.ResetParentPIN("2468"); err != nil || !r.OK {
				t.Fatalf("reset: %+v %v", r, err)
			}
			if r, err := ls.VerifyParentPIN("2468"); err != nil || !r.OK {
				t.Errorf("the parental PIN after the reset: %+v %v", r, err)
			}
			if r, err := confirmPay(ls, "135790"); err != nil || !r.OK {
				t.Errorf("the payment PIN: %+v %v", r, err)
			}
			for name, h := range map[string]string{"parent.json": ls.pa.file.Hash, "pin.json": ls.py.file.Hash} {
				if raw, err := hex.DecodeString(h); err != nil || len(raw) != sha256.Size {
					t.Errorf("%s's hash: %q, not the software backend's", name, h)
				}
			}
			if f == nil {
				noFile(t, DeviceTEEPath(ls.dir))
			} else if f.data.PINRecords() != 0 {
				t.Errorf("%d PIN records in a TA that checks none", f.data.PINRecords())
			}
		})
	}
}
