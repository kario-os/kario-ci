package keystore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/fingerprint"
	"github.com/kario-os/kario/ui"
)

// lockStore is a store with a cheap PIN hash, a simulated sensor and a
// clock the test moves.
type lockStore struct {
	*Store
	dir string
	sim *fingerprint.Sim
	at  time.Time
}

// openLock opens the store of dir ("": a new one) with the software
// backend, whose waits go by the test's clock.
func openLock(t *testing.T, dir string) *lockStore {
	t.Helper()
	return lockWith(t, dir, func(ls *lockStore) Backend { return &software{dir: ls.dir, clock: ls.clock} })
}

// lockWith is openLock's store over the backend newBackend makes for it.
func lockWith(t *testing.T, dir string, newBackend func(*lockStore) Backend) *lockStore {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	ls := &lockStore{dir: dir, sim: fingerprint.NewSim(), at: time.Now()}
	s, err := OpenWith(dir, newBackend(ls))
	if err != nil {
		t.Fatal(err)
	}
	ls.Store = s
	s.lk.iter = 1000
	s.lk.clock = ls.clock
	s.SetSensor(ls.sim)
	s.lk.linger = 0
	return ls
}

func (ls *lockStore) clock() time.Time { return ls.at }

func (ls *lockStore) pass(d time.Duration) { ls.at = ls.at.Add(d) }

// press puts the finger on the sensor once an operation has powered it, as
// a finger lands after the prompt asked for it: unpowered, it reads nothing.
func (ls *lockStore) press(finger string) {
	go func() {
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			if ls.sim.Powered() {
				ls.sim.Touch(finger)
				return
			}
		}
	}()
}

func (ls *lockStore) touch(t *testing.T, finger string) AuthResult {
	t.Helper()
	ls.press(finger)
	r, err := ls.Authenticate(context.Background(), "", "")
	if err != nil {
		t.Fatalf("touch %s: %v", finger, err)
	}
	return r
}

// enrol adds a finger with a fresh PIN token.
func (ls *lockStore) enrol(t *testing.T, pin, finger, name string) Finger {
	t.Helper()
	ch, err := ls.EnrollChallenge()
	if err != nil {
		t.Fatal(err)
	}
	r, err := ls.VerifyLockPIN(pin, ch)
	if err != nil || !r.OK {
		t.Fatalf("PIN: %+v %v", r, err)
	}
	steps, err := ls.EnrollBegin(r.Token, name)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= steps; i++ {
		ls.press(finger)
		st, err := ls.EnrollNext(context.Background())
		if err != nil || st.Done != i || st.Rejected != "" {
			t.Fatalf("touch %d: %+v %v", i, st, err)
		}
		if i == steps {
			if st.Finger == nil {
				t.Fatal("no finger after the last touch")
			}
			return *st.Finger
		}
	}
	return Finger{}
}

func TestLockPINSetVerifyChange(t *testing.T) {
	ls := openLock(t, "")
	if st := ls.LockStatus(); st.PIN {
		t.Fatal("a new device has a lock PIN")
	}
	for _, bad := range []string{"123", "12345678901234567", "12a4", ""} {
		if _, err := ls.SetLockPIN("", bad); !errors.Is(err, ErrPINFormat) {
			t.Errorf("PIN %q accepted: %v", bad, err)
		}
	}
	if r, err := ls.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatalf("set: %+v %v", r, err)
	}
	raw, _ := os.ReadFile(filepath.Join(ls.dir, "keystore", "lock.json"))
	// The PIN would be a JSON string of its own; its digits may well turn
	// up inside the base64 salt and hash or the random user ID.
	if strings.Contains(string(raw), `"2468"`) || !strings.Contains(string(raw), `"hash"`) {
		t.Fatalf("lock.json: %s", raw)
	}
	if r, _ := ls.VerifyLockPIN("2468", 7); !r.OK || r.Token == "" {
		t.Fatalf("right PIN: %+v", r)
	}
	if r, _ := ls.VerifyLockPIN("1357", 0); r.OK || r.Left != 4 || r.WaitMS != 0 {
		t.Fatalf("wrong PIN: %+v", r)
	}
	if r, _ := ls.SetLockPIN("0000", "135790"); r.OK {
		t.Fatal("changed with a wrong PIN")
	}
	if r, _ := ls.SetLockPIN("2468", "135790"); !r.OK {
		t.Fatalf("change: %+v", r)
	}
	if r, _ := ls.VerifyLockPIN("2468", 0); r.OK {
		t.Fatal("the old PIN still works")
	}
	if r, _ := ls.VerifyLockPIN("135790", 0); !r.OK {
		t.Fatal("the new PIN does not work")
	}
}

func TestLockPINWaitsGrowAndSurviveARestart(t *testing.T) {
	ls := openLock(t, "")
	ls.SetLockPIN("", "2468")
	var r PINResult
	for i := 1; i <= 5; i++ {
		r, _ = ls.VerifyLockPIN("0000", 0)
		if r.OK || r.Failures != i {
			t.Fatalf("attempt %d: %+v", i, r)
		}
	}
	if r.WaitMS != 30_000 || r.Left != 0 {
		t.Fatalf("after 5 wrong: %+v", r)
	}
	if r, _ := ls.VerifyLockPIN("2468", 0); r.OK || r.Failures != 5 || r.WaitMS != 30_000 {
		t.Fatalf("the right PIN during the wait: %+v", r)
	}
	ls.pass(31 * time.Second)
	if r, _ := ls.VerifyLockPIN("0000", 0); r.OK || r.Failures != 6 || r.WaitMS != 30_000 {
		t.Fatalf("6th: %+v", r)
	}
	again := openLock(t, ls.dir)
	if st := again.LockStatus(); st.Failures != 6 || st.WaitMS != 30_000 {
		t.Fatalf("after a restart: %+v", st)
	}
	if r, _ := again.VerifyLockPIN("2468", 0); r.OK {
		t.Fatal("a restart skipped the wait")
	}
	again.pass(30 * time.Second)
	for i := 7; i < 10; i++ {
		again.VerifyLockPIN("0000", 0)
		again.pass(30 * time.Second)
	}
	if r, _ := again.VerifyLockPIN("0000", 0); r.Failures != 10 || r.WaitMS != 60_000 {
		t.Fatalf("10th: %+v", r)
	}
	again.pass(time.Minute)
	if r, _ := again.VerifyLockPIN("2468", 0); !r.OK {
		t.Fatalf("right PIN after the wait: %+v", r)
	}
	if st := again.LockStatus(); st.Failures != 0 || st.WaitMS != 0 {
		t.Fatalf("not reset: %+v", st)
	}
}

func TestTokens(t *testing.T) {
	ls := openLock(t, "")
	ls.SetLockPIN("", "2468")
	r, _ := ls.VerifyLockPIN("2468", 42)
	tok, age, err := ls.be.CheckToken(r.Token)
	if err != nil || tok.Challenge != 42 || tok.Type != AuthPIN || tok.User == 0 || age != 0 {
		t.Fatalf("token: %+v %v %v", tok, age, err)
	}
	raw := []byte(r.Token)
	raw[10] ^= 1
	if _, _, err = ls.be.CheckToken(string(raw)); err == nil {
		t.Fatal("a tampered token passed")
	}
	other := openLock(t, ls.dir)
	if _, _, err = other.be.CheckToken(r.Token); !errors.Is(err, ErrBadToken) {
		t.Fatal("a token outlived a restart")
	}
	if r, _ := ls.SetParentPIN("", "1357"); !r.OK {
		t.Fatalf("parental PIN: %+v", r)
	}
	if r, _ := ls.VerifyParentPIN("1357"); !r.OK || r.Token != "" {
		t.Fatalf("the parental PIN gave a token: %+v", r)
	}
}

func TestEnrolNeedsAFreshPINToken(t *testing.T) {
	ls := openLock(t, "")
	if _, err := ls.EnrollChallenge(); !errors.Is(err, ErrNoPIN) {
		t.Fatalf("challenge without a PIN: %v", err)
	}
	ls.SetLockPIN("", "2468")
	r, _ := ls.VerifyLockPIN("2468", 0)
	if _, err := ls.EnrollBegin(r.Token, "Thumb"); !errors.Is(err, ErrBadToken) {
		t.Fatalf("a token for no challenge: %v", err)
	}
	ch, _ := ls.EnrollChallenge()
	r, _ = ls.VerifyLockPIN("2468", ch)
	ls.pass(11 * time.Minute)
	if _, err := ls.EnrollBegin(r.Token, "Thumb"); !errors.Is(err, ErrBadToken) {
		t.Fatalf("an old token: %v", err)
	}
	f := ls.enrol(t, "2468", "thumb", "Thumb")
	if f.ID != 1 || f.Name != "Thumb" {
		t.Fatalf("finger %+v", f)
	}
	raw, _ := os.ReadFile(filepath.Join(ls.dir, "keystore", "fingerprints.json"))
	if !strings.Contains(string(raw), `"Thumb"`) {
		t.Fatalf("fingerprints.json: %s", raw)
	}
}

func TestEnrolRejectsOtherAndEnrolledFingers(t *testing.T) {
	ls := openLock(t, "")
	ls.SetLockPIN("", "2468")
	ls.enrol(t, "2468", "thumb", "Thumb")
	ch, _ := ls.EnrollChallenge()
	r, _ := ls.VerifyLockPIN("2468", ch)
	if _, err := ls.EnrollBegin(r.Token, "Index"); err != nil {
		t.Fatal(err)
	}
	ls.press("thumb")
	if st, _ := ls.EnrollNext(context.Background()); st.Rejected != fingerprint.RejectEnrolled || st.Done != 0 {
		t.Fatalf("enrolled finger: %+v", st)
	}
	ls.press("index")
	ls.EnrollNext(context.Background())
	ls.press("ring")
	if st, _ := ls.EnrollNext(context.Background()); st.Rejected != fingerprint.RejectOtherFinger || st.Done != 1 {
		t.Fatalf("other finger: %+v", st)
	}
	ls.CancelSensor()
	if _, err := ls.EnrollNext(context.Background()); !errors.Is(err, ErrNoEnrolment) {
		t.Fatalf("after cancel: %v", err)
	}
}

func TestAtMostFiveFingers(t *testing.T) {
	ls := openLock(t, "")
	ls.SetLockPIN("", "2468")
	for i, f := range []string{"a", "b", "c", "d", "e"} {
		if got := ls.enrol(t, "2468", f, f); got.ID != i+1 {
			t.Fatalf("finger %d: %+v", i, got)
		}
	}
	ch, _ := ls.EnrollChallenge()
	r, _ := ls.VerifyLockPIN("2468", ch)
	if _, err := ls.EnrollBegin(r.Token, "f"); !errors.Is(err, ErrTooManyFingers) {
		t.Fatalf("sixth: %v", err)
	}
	if err := ls.RenameFinger(3, "Left thumb"); err != nil {
		t.Fatal(err)
	}
	if err := ls.RenameFinger(3, ""); !errors.Is(err, ErrFingerName) {
		t.Fatalf("empty name: %v", err)
	}
	if err := ls.RemoveFinger("x", 3); err == nil {
		t.Fatal("removed without a token")
	}
	if err := ls.RemoveFinger(r.Token, 3); err != nil {
		t.Fatal(err)
	}
	st := ls.LockStatus()
	if len(st.Fingers) != 4 || st.Fingers[2].ID != 4 {
		t.Fatalf("after removing: %+v", st.Fingers)
	}
}

func TestMatchRules(t *testing.T) {
	ls := openLock(t, "")
	ls.SetLockPIN("", "2468")
	ls.enrol(t, "2468", "thumb", "Thumb")
	if r := ls.touch(t, "thumb"); !r.Match || r.Finger != 1 || r.Token == "" {
		t.Fatalf("enrolled finger: %+v", r)
	}
	for i := 1; i <= FingerFailLimit; i++ {
		r := ls.touch(t, "stranger")
		if r.Match || r.Failures != i || r.Disabled != (i == FingerFailLimit) {
			t.Fatalf("stranger %d: %+v", i, r)
		}
	}
	if _, err := ls.Authenticate(context.Background(), "", ""); !errors.Is(err, ErrPINRequired) || !strings.HasSuffix(err.Error(), BlockedLockout) {
		t.Fatalf("after five failures: %v", err)
	}
	ls.VerifyLockPIN("2468", 0)
	if r := ls.touch(t, "thumb"); !r.Match {
		t.Fatalf("after the PIN: %+v", r)
	}
	ls.pass(PINEvery + time.Minute)
	if st := ls.LockStatus(); st.Blocked != BlockedTimeout {
		t.Fatalf("48 hours later: %+v", st)
	}
	ls.VerifyLockPIN("2468", 0)
	restarted := openLock(t, ls.dir)
	if st := restarted.LockStatus(); st.Blocked != BlockedRestart || len(st.Fingers) != 1 {
		t.Fatalf("after a restart: %+v", st)
	}
	restarted.VerifyLockPIN("2468", 0)
	if r := restarted.touch(t, "thumb"); !r.Match {
		t.Fatalf("the template did not survive the restart: %+v", r)
	}
}

func TestRemovingThePINRemovesTheFingers(t *testing.T) {
	ls := openLock(t, "")
	ls.SetLockPIN("", "2468")
	ls.enrol(t, "2468", "thumb", "Thumb")
	if r, _ := ls.ClearLockPIN("1111"); r.OK {
		t.Fatal("removed with a wrong PIN")
	}
	if r, err := ls.ClearLockPIN("2468"); err != nil || !r.OK {
		t.Fatalf("remove: %+v %v", r, err)
	}
	st := ls.LockStatus()
	if st.PIN || len(st.Fingers) != 0 {
		t.Fatalf("after removing: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(ls.dir, "keystore", "lock.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock.json left: %v", err)
	}
}

func TestCancelEndsAWait(t *testing.T) {
	ls := openLock(t, "")
	ls.SetLockPIN("", "2468")
	ls.enrol(t, "2468", "thumb", "Thumb")
	done := make(chan error, 1)
	go func() {
		_, err := ls.Authenticate(context.Background(), "", "")
		done <- err
	}()
	for {
		ls.lk.mu.Lock()
		waiting := ls.lk.op != nil
		ls.lk.mu.Unlock()
		if waiting {
			break
		}
		time.Sleep(time.Millisecond)
	}
	ls.CancelSensor()
	select {
	case err := <-done:
		if err == nil || !strings.HasSuffix(err.Error(), "cancelled") {
			t.Fatalf("cancelled wait: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the wait did not end")
	}
}

// waitPowered waits until the sensor is powered or not.
func (ls *lockStore) waitPowered(t *testing.T, on bool, why string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ls.sim.Powered() != on; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s: the sensor is not powered %v", why, on)
		}
	}
	if st := ls.LockStatus(); st.Powered != on {
		t.Fatalf("%s: lock.status says powered %v", why, st.Powered)
	}
}

func TestSensorPoweredOnlyWhileWaiting(t *testing.T) {
	ls := openLock(t, "")
	ls.SetLockPIN("", "2468")
	if ls.sim.Powered() || ls.LockStatus().Powered {
		t.Fatal("powered before anything waits for a finger")
	}
	ls.enrol(t, "2468", "thumb", "Thumb")
	ls.waitPowered(t, false, "after enrolling")
	if ls.sim.Touch("thumb") {
		t.Fatal("an unpowered sensor read a finger")
	}
	done := make(chan AuthResult, 1)
	go func() {
		r, _ := ls.Authenticate(context.Background(), "", "")
		done <- r
	}()
	ls.waitPowered(t, true, "waiting for a match")
	select {
	case r := <-done:
		t.Fatalf("the touch made while unpowered was kept: %+v", r)
	case <-time.After(50 * time.Millisecond):
	}
	if !ls.sim.Touch("thumb") {
		t.Fatal("the powered sensor did not read the finger")
	}
	if r := <-done; !r.Match {
		t.Fatalf("match: %+v", r)
	}
	ls.waitPowered(t, false, "after the match")

	// A miss leaves it powered a while, for the prompt to ask again at once.
	ls.lk.mu.Lock()
	ls.lk.linger = 300 * time.Millisecond
	ls.lk.mu.Unlock()
	if r := ls.touch(t, "stranger"); r.Match {
		t.Fatal("a stranger matched")
	}
	if !ls.sim.Powered() {
		t.Fatal("powered down at once after a miss")
	}
	if r := ls.touch(t, "thumb"); !r.Match {
		t.Fatalf("asked again: %+v", r)
	}
	ls.waitPowered(t, false, "the linger after the last match")
	go ls.Authenticate(context.Background(), "", "")
	ls.waitPowered(t, true, "waiting again")
	ls.CancelSensor()
	if ls.sim.Powered() {
		t.Fatal("still powered after cancelling")
	}
}

func TestOKKeySensorOnlyForPrompts(t *testing.T) {
	ls := openLock(t, "")
	if err := ls.SetSensorPlace("back"); err == nil {
		t.Fatal("an unknown place was taken")
	}
	if err := ls.SetSensorPlace(ui.FingerprintOKKey); err != nil {
		t.Fatal(err)
	}
	ls.SetLockPIN("", "2468")
	ls.enrol(t, "2468", "thumb", "Thumb")
	if st := ls.LockStatus(); st.Place != ui.FingerprintOKKey || st.Security != ui.SecuritySoftware {
		t.Fatalf("lock.status: %+v", st)
	}
	if _, err := ls.Authenticate(context.Background(), "", ""); !errors.Is(err, ErrPromptOnly) {
		t.Fatalf("an unlock with the OK key's sensor: %v", err)
	}
	if ls.sim.Powered() {
		t.Fatal("powered for an unlock")
	}
	const app = "com.example.pay"
	if err := ls.EnsureBioKey(app, "pay-bio", ""); err != nil {
		t.Fatal(err)
	}
	ls.press("thumb")
	r, err := ls.Authenticate(context.Background(), app, "pay-bio")
	if err != nil || !r.Match {
		t.Fatalf("a payment prompt: %+v %v", r, err)
	}
	p, err := ls.ConfirmBio(app, "pay-bio", "", "Pay ¥1.00", "{}", r.Token)
	if err != nil || !p.Bio || p.Security != ui.SecuritySoftware {
		t.Fatalf("proof %+v %v", p, err)
	}
}

// In the OK key the sensor is not left on when a wait ends: every press of
// OK touches it, so a touch after the prompt would be read, and kept for
// the next prompt.
func TestOKKeySensorOffOutsideThePrompt(t *testing.T) {
	ls := openLock(t, "")
	ls.lk.linger = 300 * time.Millisecond
	if err := ls.SetSensorPlace(ui.FingerprintOKKey); err != nil {
		t.Fatal(err)
	}
	ls.SetLockPIN("", "2468")
	ls.enrol(t, "2468", "thumb", "Thumb")
	if ls.sim.Powered() {
		t.Fatal("powered after the enrolment ended")
	}
	const app = "com.example.pay"
	if err := ls.EnsureBioKey(app, "pay-bio", ""); err != nil {
		t.Fatal(err)
	}
	ls.press("thumb")
	if r, err := ls.Authenticate(context.Background(), app, "pay-bio"); err != nil || !r.Match {
		t.Fatalf("the prompt's touch: %+v %v", r, err)
	}
	if ls.sim.Powered() || ls.sim.Touch("thumb") {
		t.Fatal("a touch after the prompt's wait was read")
	}
	done := make(chan AuthResult, 1)
	go func() {
		r, _ := ls.Authenticate(context.Background(), app, "pay-bio")
		done <- r
	}()
	ls.waitPowered(t, true, "the next prompt")
	select {
	case r := <-done:
		t.Fatalf("the next prompt took a touch made before it: %+v", r)
	case <-time.After(50 * time.Millisecond):
	}
	ls.CancelSensor()
}

func TestBiometricBoundKey(t *testing.T) {
	ls := openLock(t, "")
	root, _ := LoadRootPub(RootPubPath(ls.dir))
	const app, prompt, payload = "com.example.pay", "Pay Morning Light Cafe ¥18.00", `{"amount":1800}`
	if err := ls.EnsureBioKey(app, "pay-bio", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ls.dir, "keystore", "apps", app, "pay-bio.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a biometric key without fingerprints")
	}
	ls.SetLockPIN("", "2468")
	ls.enrol(t, "2468", "thumb", "Thumb")
	if _, err := ls.Authenticate(context.Background(), app, "pay-bio"); !errors.Is(err, ErrNoBioKey) {
		t.Fatalf("before the PIN made the key: %v", err)
	}
	if err := ls.EnsureBioKey(app, "pay-bio", ""); err != nil {
		t.Fatal(err)
	}
	ls.CancelSensor()
	ls.press("thumb")
	r, err := ls.Authenticate(context.Background(), app, "pay-bio")
	if err != nil || !r.Match {
		t.Fatalf("match: %+v %v", r, err)
	}
	p, err := ls.ConfirmBio(app, "pay-bio", "", prompt, payload, r.Token)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Bio || !p.UserAuth {
		t.Fatalf("proof %+v", p)
	}
	if err := VerifyConfirm(root, p, app, "pay-bio", prompt, payload); err != nil {
		t.Fatalf("the server rejects it: %v", err)
	}
	if _, err := ls.ConfirmBio(app, "pay-bio", "", prompt, payload, r.Token); !errors.Is(err, ErrBadToken) {
		t.Fatalf("a token used twice: %v", err)
	}
	q := *p
	q.Bio = false
	if VerifyConfirm(root, &q, app, "pay-bio", prompt, payload) == nil {
		t.Fatal("a biometric key passed for a PIN key")
	}
	if _, _, err := ls.Confirm(app, "pay-bio", "", prompt, payload, DefaultPIN); err == nil {
		t.Fatal("the payment PIN signed with the biometric key")
	}
	pin := ls.touch(t, "thumb")
	if _, err := ls.ConfirmBio(app, "pay-bio", "", prompt, payload, pin.Token); !errors.Is(err, ErrBadToken) {
		t.Fatalf("an unlock's token signed: %v", err)
	}

	ls.enrol(t, "2468", "index", "Index")
	if _, err := ls.Authenticate(context.Background(), app, "pay-bio"); !errors.Is(err, ErrKeyInvalidated) {
		t.Fatalf("after another finger was enrolled: %v", err)
	}
	ls.CancelSensor()
	if err := ls.EnsureBioKey(app, "pay-bio", ""); err != nil {
		t.Fatal(err)
	}
	ls.press("index")
	r, err = ls.Authenticate(context.Background(), app, "pay-bio")
	if err != nil || !r.Match {
		t.Fatalf("the new key: %+v %v", r, err)
	}
	p2, err := ls.ConfirmBio(app, "pay-bio", "", prompt, payload, r.Token)
	if err != nil || p2.AppPub == p.AppPub {
		t.Fatalf("not a new key: %v", err)
	}
	if err := VerifyConfirm(root, p2, app, "pay-bio", prompt, payload); err != nil {
		t.Fatal(err)
	}
}

func TestBiometricKeyExpiresWithItsToken(t *testing.T) {
	ls := openLock(t, "")
	ls.SetLockPIN("", "2468")
	ls.enrol(t, "2468", "thumb", "Thumb")
	ls.EnsureBioKey("com.example.pay", "pay-bio", "sm2")
	ls.press("thumb")
	r, err := ls.Authenticate(context.Background(), "com.example.pay", "pay-bio")
	if err != nil || !r.Match {
		t.Fatalf("%+v %v", r, err)
	}
	ls.pass(bioTokenFor + time.Second)
	if _, err := ls.ConfirmBio("com.example.pay", "pay-bio", "sm2", "x", "y", r.Token); !errors.Is(err, ErrBadToken) {
		t.Fatalf("an old token: %v", err)
	}
}

// The software backend signs with a key that needs the user only on a
// fresh token it made for the act the key's certificate names, for an
// operation, once, whatever the store above it checked or did not; and
// not with a key presented as another kind or with another key's blob.
func TestSoftwareBackendChecksTheToken(t *testing.T) {
	ls := openLock(t, "")
	ls.SetLockPIN("", "2468")
	ls.enrol(t, "2468", "thumb", "Thumb")
	const app = "com.example.pay"
	for _, alg := range []string{"", AlgSM2} {
		name := algName(alg)
		bioAlias, payAlias := "bio-"+name, "pay-"+name
		if err := ls.EnsureBioKey(app, bioAlias, alg); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ls.Confirm(app, payAlias, alg, "Pay ¥1", "x", DefaultPIN); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ls.lk.mu.Lock()
		set := ls.lk.fp.Set
		ls.lk.mu.Unlock()
		ls.mu.Lock()
		bio, err1 := ls.readBioKey(app, bioAlias, set)
		pay, err2 := ls.key(app, payAlias, true, alg)
		ls.mu.Unlock()
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		sign := func(k *appKey, alias, token string) error {
			_, err := ls.be.SignApp(alg, AppKey{Blob: k.Priv, Pub: k.Pub, Cert: k.Cert}, KeyCert{App: app, Alias: alias, UserAuth: k.UserAuth, Bio: k.Bio}, token, []byte("Pay ¥1"))
			return err
		}
		ls.CancelSensor()
		ls.press("thumb")
		m, err := ls.Authenticate(context.Background(), app, bioAlias)
		if err != nil || !m.Match {
			t.Fatalf("%s: match: %+v %v", name, m, err)
		}
		unlock := ls.touch(t, "thumb")
		lockToken, _ := ls.VerifyLockPIN("2468", random64())
		changed := []byte(m.Token)
		changed[20] ^= 4
		another := (&software{dir: ls.dir, clock: ls.clock}).mint(AuthToken{Challenge: random64(), Type: AuthFingerprint})
		for what, token := range map[string]string{"no token": "", "a changed token": string(changed), "another start's token": another,
			"an unlock's match": unlock.Token, "the lock-screen PIN's token": lockToken.Token} {
			if err := sign(bio, bioAlias, token); !errors.Is(err, ErrBadToken) {
				t.Errorf("%s: the fingerprint-bound key signed on %s: %v", name, what, err)
			}
			if err := sign(pay, payAlias, token); !errors.Is(err, ErrBadToken) {
				t.Errorf("%s: the payment PIN's key signed on %s: %v", name, what, err)
			}
		}
		if err := sign(pay, payAlias, m.Token); !errors.Is(err, ErrBadToken) {
			t.Errorf("%s: the payment PIN's key signed on a match: %v", name, err)
		}
		plain := *bio
		plain.UserAuth, plain.Bio = false, false
		if err := sign(&plain, bioAlias, ""); err == nil {
			t.Errorf("%s: the fingerprint-bound key signed as a plain one", name)
		}
		swapped := *bio
		swapped.Priv = pay.Priv
		if err := sign(&swapped, bioAlias, m.Token); err == nil {
			t.Errorf("%s: the payment PIN's key signed under the fingerprint-bound key's certificate", name)
		}
		if err := sign(bio, bioAlias, m.Token); err != nil {
			t.Fatalf("%s: the match's token: %v", name, err)
		}
		if err := sign(bio, bioAlias, m.Token); !errors.Is(err, ErrBadToken) {
			t.Errorf("%s: a match's token signed twice: %v", name, err)
		}
		pin, err := ls.be.CheckPIN(ls.derived(paymentPIN), DefaultPIN, PINRecord{Default: true}, random64())
		if err != nil || !pin.OK || pin.Token == "" {
			t.Fatalf("%s: the payment PIN: %+v %v", name, pin, err)
		}
		if err := sign(bio, bioAlias, pin.Token); !errors.Is(err, ErrBadToken) {
			t.Errorf("%s: the fingerprint-bound key signed on the payment PIN: %v", name, err)
		}
		if err := sign(pay, payAlias, pin.Token); err != nil {
			t.Fatalf("%s: the payment PIN's token: %v", name, err)
		}
		if err := sign(pay, payAlias, pin.Token); !errors.Is(err, ErrBadToken) {
			t.Errorf("%s: the payment PIN's token signed twice: %v", name, err)
		}
		ls.press("thumb")
		old, err := ls.Authenticate(context.Background(), app, bioAlias)
		if err != nil || !old.Match {
			t.Fatalf("%s: match: %+v %v", name, old, err)
		}
		ls.pass(bioTokenFor + time.Second)
		if err := sign(bio, bioAlias, old.Token); !errors.Is(err, ErrBadToken) {
			t.Errorf("%s: an old match's token signed: %v", name, err)
		}
	}
}

// A biometric-bound key signs no prompt with a "|" either (CheckPrompt),
// Ed25519, SM2 or P-256, and the refusal comes before the match's token is
// spent.
func TestBiometricKeyRefusesPromptWithBar(t *testing.T) {
	ls := openLock(t, "")
	root, _ := LoadRootPub(RootPubPath(ls.dir))
	ls.SetLockPIN("", "2468")
	ls.enrol(t, "2468", "thumb", "Thumb")
	for alg, key := range map[string]string{"": "pay-bio", AlgSM2: "pay-bio-gm", AlgP256: "pay-bio-p256"} {
		if err := ls.EnsureBioKey("com.example.pay", key, alg); err != nil {
			t.Fatal(err)
		}
		ls.CancelSensor()
		ls.press("thumb")
		r, err := ls.Authenticate(context.Background(), "com.example.pay", key)
		if err != nil || !r.Match {
			t.Fatalf("%q: %+v %v", alg, r, err)
		}
		if _, err := ls.ConfirmBio("com.example.pay", key, alg, "Pay ¥1|x", "y", r.Token); !errors.Is(err, ErrPromptBar) {
			t.Fatalf("%q: a prompt with a bar: %v", alg, err)
		}
		p, err := ls.ConfirmBio("com.example.pay", key, alg, "Pay ¥1", "x|y", r.Token)
		if err != nil {
			t.Fatalf("%q: the token after the refusal: %v", alg, err)
		}
		if err := VerifyConfirm(root, p, "com.example.pay", key, "Pay ¥1", "x|y"); err != nil || !p.Bio || p.Alg != alg {
			t.Fatalf("%q: the fingerprint's proof (bio %v, alg %q): %v", alg, p.Bio, p.Alg, err)
		}
		if err := VerifyConfirm(root, p, "com.example.pay", key, "Pay ¥1|x", "y"); !errors.Is(err, ErrPromptBar) {
			t.Fatalf("%q: verified as the prompt \"Pay ¥1|x\": %v", alg, err)
		}
	}
}
