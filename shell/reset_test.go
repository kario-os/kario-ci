package shell

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/antitheft/antitheftest"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wipe"
	"github.com/kario-os/kario/wire"
)

// resetTest is stCore with phone-keystored (a real store, over its socket),
// a persistent area, a restart that is counted, and the account server's
// anti-theft API.
type resetTest struct {
	*locTest
	ks       *keystore.Store
	srv      *antitheftest.Server
	restarts int
}

func newResetTest(t *testing.T) *resetTest {
	lt, _ := stCore(t)
	c := lt.c
	c.cfg.RunDir, c.cfg.PersistDir = t.TempDir(), t.TempDir()
	_ = os.MkdirAll(filepath.Join(c.cfg.StateDir, "shell"), 0o700)
	c.broker.clients = map[string]*wire.Client{}
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.KeystoredSock), func(method string, params json.RawMessage) (any, error) {
		var p struct{ App, Nonce, Old, PIN, Purpose, Data, Sealed string }
		_ = json.Unmarshal(params, &p)
		switch method {
		case keystore.MethodLockVerify:
			return ks.VerifyLockPIN(p.PIN, 0)
		case keystore.MethodLockStatus:
			return ks.LockStatus(), nil
		case keystore.MethodParentStatus:
			return ks.ParentStatus(), nil
		case keystore.MethodParentVerify:
			return ks.VerifyParentPIN(p.PIN)
		case svc.KeyAttest:
			return ks.Attest(p.App, p.Nonce, "")
		case keystore.MethodSecretOpen:
			plain, err := ks.OpenSecret(p.Purpose, p.Sealed)
			return map[string]string{"data": base64.StdEncoding.EncodeToString(plain)}, err
		}
		return nil, errors.New("unknown method " + method)
	})
	rt := &resetTest{locTest: lt, ks: ks, srv: antitheftest.New()}
	c.cfg.Reboot = func() { rt.restarts++ }
	ts := httptest.NewServer(rt.srv)
	t.Cleanup(ts.Close)
	key := filepath.Join(t.TempDir(), "account.pub")
	if err := os.WriteFile(key, []byte(base64.StdEncoding.EncodeToString(rt.srv.Pub)), 0o644); err != nil {
		t.Fatal(err)
	}
	c.cfg.AccountURL, c.cfg.FamilyKey = ts.URL, key
	c.accounts.loaded = true
	return rt
}

// signIn is a Kario account signed in on the phone, its password sealed.
func (rt *resetTest) signIn() {
	rt.t.Helper()
	rt.srv.AddAccount("lei@kario.test", "app-pass")
	sealed, err := rt.ks.SealSecret("carddav:a1", []byte("app-pass"))
	if err != nil {
		rt.t.Fatal(err)
	}
	rt.c.accounts.file.Accounts = []*accountRecord{{ID: "a1", Kind: ui.AccountKario, User: "Lei@kario.test", Sealed: sealed}}
}

// arm signs in and waits until the lock is armed.
func (rt *resetTest) arm() {
	rt.t.Helper()
	rt.signIn()
	rt.c.theftCheck()
	rt.pump("the binding", func() bool { return rt.c.theft.armed })
	if _, err := os.Stat(rt.c.theftPath()); err != nil {
		rt.t.Fatalf("no record in the persistent area: %v", err)
	}
	if rt.c.theftMark() != rt.c.theft.rec.Token {
		rt.t.Fatal("the data area does not have the record's token")
	}
	if len(rt.srv.Devices()) != 1 {
		rt.t.Fatalf("the server's bound phones: %v", rt.srv.Devices())
	}
}

// boot is the phone after the restart: the wipe the request asked for
// (package wipe), and the Shell's start reading what is left.
func (rt *resetTest) boot() {
	rt.t.Helper()
	c := rt.c
	if _, err := wipe.Boot(c.cfg.StateDir, c.cfg.PersistDir); err != nil {
		rt.t.Fatal(err)
	}
	c.theft, c.reset, c.overlays = theftShell{}, resetShell{}, nil
	c.startTheft()
}

func (rt *resetTest) pin(o interface{ key(*Core, Key) }, digits string) {
	for _, r := range digits {
		o.key(rt.c, Runes(string(r)))
	}
	o.key(rt.c, Named(KeyEnter))
}

func (rt *resetTest) confirmShown() *confirmOverlay {
	rt.t.Helper()
	o, ok := overlayOf[*confirmOverlay](rt.c)
	if !ok || !o.trust {
		rt.t.Fatalf("no last confirmation of the system's own: %T", rt.c.overlays)
	}
	return o
}

// From Settings: the lock-screen PIN on the system's screen, then a last
// confirmation that keys from a computer cannot answer; backing out there
// erases nothing. Confirmed, the request waits in the persistent area and
// the phone restarts.
func TestFactoryResetFromSettings(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	if r, err := rt.ks.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatal(r, err)
	}
	c.lock.pin = true
	var got []error
	done := func(err error) { got = append(got, err) }
	if !c.resetSetting(ui.SettingArgs{Key: ui.SettingFactoryReset, Value: 1}, done) {
		t.Fatal("factory_reset is not the reset's")
	}
	pad, ok := overlayOf[*lockSetOverlay](c)
	if !ok || pad.op != "erase" {
		t.Fatalf("no PIN screen to erase: %T", c.overlays)
	}
	rt.pin(pad, "1111")
	rt.pump("the key service", func() bool { return !pad.busy })
	if _, ok := overlayOf[*lockSetOverlay](c); !ok || len(got) != 0 {
		t.Fatal("a wrong PIN went on")
	}
	rt.pin(pad, "2468")
	rt.pump("the key service", func() bool { return !pad.busy })
	o := rt.confirmShown()
	if !strings.Contains(o.text, tr.T("Erase everything on this phone?")) {
		t.Fatalf("confirmation %q", o.text)
	}
	if c.overlayTakes(o, Key{Name: KeyEnter, Injected: true}) {
		t.Fatal("a computer's key answered the last confirmation")
	}
	o.key(c, Named(KeyEsc))
	if len(got) != 1 || !ui.Cancelled(got[0]) || wipe.Requested(c.cfg.PersistDir) {
		t.Fatalf("backing out: %v, requested %v", got, wipe.Requested(c.cfg.PersistDir))
	}

	c.resetSetting(ui.SettingArgs{Key: ui.SettingFactoryReset, Value: 1}, done)
	pad, _ = overlayOf[*lockSetOverlay](c)
	rt.pin(pad, "2468")
	rt.pump("the key service", func() bool { return !pad.busy })
	rt.confirmShown().key(c, Named(KeyEnter))
	if len(got) != 2 || got[1] != nil {
		t.Fatalf("confirmed: %v", got)
	}
	if _, ok := overlayOf[*wipingOverlay](c); !ok {
		t.Fatal("nothing says the phone is being erased")
	}
	rt.pump("the restart", func() bool { return rt.restarts == 1 })
	if wipe.Why(c.cfg.PersistDir) != wipe.FromSettings {
		t.Fatalf("request %q", wipe.Why(c.cfg.PersistDir))
	}
}

// In minor mode a reset takes the parental PIN, every time: not the
// lock-screen PIN (the child's), and not the minutes a parent's PIN entered
// in Settings counts for otherwise; a computer's keys neither type nor
// confirm it.
func TestFactoryResetInMinorMode(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	if r, err := rt.ks.SetParentPIN("", "1357"); err != nil || !r.OK {
		t.Fatal(r, err)
	}
	c.setMinor(true)
	c.lock.pin = true
	c.fg, c.parental.openUntil = c.appByID(appSettings), time.Now().Add(parentOpenFor)
	if !c.parentOpen() {
		t.Fatal("the parent's PIN does not count in Settings")
	}
	var got []error
	c.resetSetting(ui.SettingArgs{Key: ui.SettingFactoryReset, Value: 1}, func(err error) { got = append(got, err) })
	o, ok := overlayOf[*parentPadOverlay](c)
	if !ok || o.op != "verify" {
		t.Fatalf("no parental PIN screen: %T", c.overlays)
	}
	if c.overlayTakes(o, Key{Name: KeyRunes, Runes: []rune("1"), Injected: true}) || c.overlayTakes(o, Key{Name: KeyEnter, Injected: true}) {
		t.Fatal("a computer's key reached the parental PIN screen")
	}
	enterPIN(rt.locTest, "1357")
	rt.confirmShown()
	if len(got) != 0 {
		t.Fatalf("answered before the last confirmation: %v", got)
	}
}

// Without a lock-screen PIN only the last confirmation stands in the way;
// a device without a persistent area refuses.
func TestFactoryResetWithoutAPIN(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	c.resetSetting(ui.SettingArgs{Key: ui.SettingFactoryReset, Value: 1}, func(error) {})
	rt.confirmShown()
	c.overlays = nil
	c.cfg.PersistDir = ""
	var got error
	c.resetSetting(ui.SettingArgs{Key: ui.SettingFactoryReset, Value: 1}, func(err error) { got = err })
	if got == nil || len(c.overlays) != 0 {
		t.Fatalf("no persistent area: %v %T", got, c.overlays)
	}
}

// The lock screen offers to erase a phone whose PIN is forgotten only after
// forgotAfter wrong PINs in a row; the anti-theft lock then holds: after
// the restart the phone is locked until the account's code releases it.
// The locked phone's data area keeps a mark of its own (not the record's
// token), so a persistent area lost later still locks it, until the
// release takes the mark away. Before, the locked phone had no mark.
func TestForgottenPINAndTheLock(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	rt.arm()
	token := c.theft.rec.Token
	c.lock.pin, c.keylock = true, true
	c.openLockPad("", false)
	pad, _ := overlayOf[*lockPadOverlay](c)
	c.lock.st.Failures = forgotAfter - 1
	pad.key(c, Runes("#"))
	if _, ok := overlayOf[*lockPadOverlay](c); !ok {
		t.Fatal("# erased the phone before enough wrong PINs")
	}
	c.lock.st.Failures = forgotAfter
	if lines, _, _ := pad.lines(c); !strings.Contains(strings.Join(lines, " "), "#") {
		t.Fatalf("the pad does not offer it: %q", lines)
	}
	pad.key(c, Runes("#"))
	o := rt.confirmShown()
	if !strings.Contains(o.text, tr.T("Erase this phone without its PIN?")) || !strings.Contains(o.text, "l***i@kario.test") {
		t.Fatalf("confirmation %q", o.text)
	}
	o.key(c, Named(KeyEnter))
	rt.pump("the restart", func() bool { return rt.restarts == 1 })
	if wipe.Why(c.cfg.PersistDir) != wipe.FromLockScreen || c.theft.rec.Locked != wipe.FromLockScreen {
		t.Fatalf("request %q, record %+v", wipe.Why(c.cfg.PersistDir), c.theft.rec)
	}

	rt.boot()
	th, ok := overlayOf[*theftOverlay](c)
	if !c.TheftLocked() || !ok {
		t.Fatal("the phone started unlocked after a reset without the PIN")
	}
	if mark := c.theftMark(); mark == token || mark == "" {
		t.Fatalf("the data area's mark after the wipe: %q (the record's token %q)", mark, token)
	}
	th.key(c, Named(KeyEnter))
	rt.pump("the server", func() bool { return !th.busy })
	if !c.TheftLocked() || !th.bad {
		t.Fatalf("checking released it: %q", th.note)
	}
	th.key(c, Named(KeyTab))
	rt.pump("the code", func() bool { return !th.busy })
	if th.sent != "l***i@kario.test" || rt.srv.LastCode("lei@kario.test") == "" {
		t.Fatalf("code sent to %q: %q", th.sent, th.note)
	}
	rt.pin(th, "000000")
	rt.pump("the server", func() bool { return !th.busy })
	if !c.TheftLocked() {
		t.Fatal("a wrong code released it")
	}
	rt.pin(th, rt.srv.LastCode("lei@kario.test"))
	rt.pump("the release", func() bool { return !c.TheftLocked() })
	if _, err := os.Stat(c.theftPath()); err == nil || len(rt.srv.Devices()) != 0 {
		t.Fatalf("after the release: record %v, bound %v", err, rt.srv.Devices())
	}
	if _, err := os.Stat(c.theftMarkPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the mark outlived the release: %v", err)
	}
	if _, ok := overlayOf[*theftOverlay](c); ok {
		t.Fatal("the lock's screen stayed")
	}
}

// A release must be signed by the product's account server: one under
// another key leaves the phone locked.
func TestAntiTheftReleaseUnderAnotherKey(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	rt.arm()
	c.theft.rec.Locked = wipe.FromLockScreen
	_ = c.saveTheft()
	rt.boot()
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	other := filepath.Join(t.TempDir(), "other.pub")
	_ = os.WriteFile(other, []byte(base64.StdEncoding.EncodeToString(pub)), 0o644)
	c.cfg.FamilyKey = other
	th, _ := overlayOf[*theftOverlay](c)
	th.key(c, Named(KeyTab))
	rt.pump("the code", func() bool { return !th.busy })
	rt.pin(th, rt.srv.LastCode("lei@kario.test"))
	rt.pump("the release", func() bool { return !th.busy })
	if !c.TheftLocked() || !th.bad {
		t.Fatalf("a release under another key unlocked it: %q", th.note)
	}
}

// The owner removing the phone on the account's page releases it without a
// code, at the next check.
func TestAntiTheftRemovedOnThePage(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	rt.arm()
	_ = statefile.Remove(c.theftMarkPath())
	rt.boot()
	if c.theft.rec.Locked != lockedByData {
		t.Fatalf("a data area without the token: %+v", c.theft.rec)
	}
	if err := rt.srv.Remove(rt.srv.Devices()[0]); err != nil {
		t.Fatal(err)
	}
	c.key(Named(KeyF4))
	c.key(Named(KeyEsc))
	c.closeForLock()
	th, ok := overlayOf[*theftOverlay](c)
	if !ok {
		t.Fatal("the end key, Back or locking took the anti-theft screen away")
	}
	th.key(c, Named(KeyEnter))
	rt.pump("the release", func() bool { return !c.TheftLocked() })
}

// From Settings with the PIN the lock comes off (the server hears the
// binding ended) unless the owner keeps it; kept, the phone starts locked.
// Off, the data area's mark goes with the record, before the wipe; kept,
// the locked phone has a mark again after it. Before, the mark waited for
// the wipe, and a phone locked this way had none.
func TestFactoryResetAndTheLock(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	rt.arm()
	for _, f := range c.theftForReset(wipe.FromSettings, false) {
		f(context.Background())
	}
	if _, err := os.Stat(c.theftPath()); err == nil {
		t.Fatal("the record outlived a reset with the PIN")
	}
	if _, err := os.Stat(c.theftMarkPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the mark outlived a reset with the PIN: %v", err)
	}
	rt.pump("the unbinding", func() bool { return len(rt.srv.Devices()) == 0 })
	rt.boot()
	if c.TheftLocked() {
		t.Fatal("locked after a reset with the PIN")
	}

	rt.arm()
	c.factoryReset(wipe.FromSettings, true)
	rt.pump("the restart", func() bool { return rt.restarts == 1 })
	rt.boot()
	if !c.TheftLocked() || len(rt.srv.Devices()) != 1 {
		t.Fatalf("kept on: locked %v, bound %v", c.TheftLocked(), rt.srv.Devices())
	}
	if mark := c.theftMark(); mark == "" || mark == c.theft.rec.Token {
		t.Fatalf("kept on: the data area's mark %q (the record's token %q)", mark, c.theft.rec.Token)
	}
}

// The data area's mark goes only once the record has: where the record
// cannot be removed (its copy's name taken by a directory), signing out,
// the Kario account gone or a reset with the PIN leave the mark, and the
// next start finds the phone armed as before. Before, signing out and the
// account gone took the mark all the same, and the owner's phone started
// locked.
func TestTheftMarkStaysWithTheRecord(t *testing.T) {
	for _, how := range []string{"signed out", "no account", "reset"} {
		t.Run(how, func(t *testing.T) {
			rt := newResetTest(t)
			c := rt.c
			rt.arm()
			token := c.theft.rec.Token
			bak := c.theftPath() + statefile.Bak
			if err := os.Remove(bak); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(bak, "taken"), 0o700); err != nil {
				t.Fatal(err)
			}
			switch how {
			case "signed out":
				c.theftSignOut(c.karioAccount(), func(func(context.Context) error, error) {})
			case "no account":
				c.accounts.file.Accounts = nil
				c.theftCheck()
			case "reset":
				c.theftForReset(wipe.FromSettings, false)
			}
			if _, err := os.Stat(c.theftPath()); err != nil {
				t.Fatalf("the record: %v", err)
			}
			if mark := c.theftMark(); mark != token {
				t.Fatalf("the mark %q with the record still there (its token %q)", mark, token)
			}
			c.theft, c.overlays = theftShell{}, nil
			c.startTheft()
			if c.TheftLocked() || !c.theft.armed {
				t.Fatalf("the next start: locked %v, armed %v", c.TheftLocked(), c.theft.armed)
			}
		})
	}
}

// Signing out of the Kario account takes the lock off, after the
// lock-screen PIN; backing out keeps both.
func TestSignOutTakesTheLockOff(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	rt.arm()
	if r, err := rt.ks.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatal(r, err)
	}
	c.lock.pin = true
	var got []error
	var unbind func(context.Context) error
	done := func(u func(context.Context) error, err error) { got, unbind = append(got, err), u }
	c.theftSignOut(c.karioAccount(), done)
	pad, ok := overlayOf[*lockSetOverlay](c)
	if !ok || pad.op != "signout" {
		t.Fatalf("no PIN screen: %T", c.overlays)
	}
	pad.key(c, Named(KeyEsc))
	if len(got) != 1 || got[0] == nil || c.theft.rec == nil || unbind != nil {
		t.Fatalf("backing out: %v, record %v", got, c.theft.rec)
	}
	c.theftSignOut(c.karioAccount(), done)
	pad, _ = overlayOf[*lockSetOverlay](c)
	rt.pin(pad, "2468")
	rt.pump("the key service", func() bool { return len(got) == 2 })
	if got[1] != nil || c.theft.rec != nil || unbind == nil {
		t.Fatalf("signed out: %v, record %v", got[1], c.theft.rec)
	}
	c.theftUnbindLater(unbind)
	rt.pump("the unbinding", func() bool { return len(rt.srv.Devices()) == 0 })
}

// A password the server refuses to the binding (the phone signed out on
// the account's page before the lock was armed) is the account's sign-in
// refused: Settings shows it, and the binding is not tried again however
// long the phone waits, until the account signs in again (a sync the
// server takes clears the refusal). A server without the anti-theft
// lock's API, whose challenge asks for a password, refuses none: the
// binding is tried again later.
func TestBindingRefused(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	rt.signIn()
	server := c.cfg.AccountURL
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	t.Cleanup(plain.Close)
	c.cfg.AccountURL = plain.URL
	c.theftCheck()
	rt.pump("the challenge's answer", func() bool { return !c.theft.arming })
	if c.karioAccount().Problem != "" || c.theft.armAt.IsZero() {
		t.Fatalf("a challenge's 401: problem %q, next try %v", c.karioAccount().Problem, c.theft.armAt)
	}
	c.cfg.AccountURL, c.theft.armAt, c.theft.fails = server, time.Time{}, 0
	rt.srv.AddAccount("lei@kario.test", "another-pass")
	c.theftCheck()
	rt.pump("the binding's answer", func() bool { return !c.theft.arming })
	st := c.accountState()
	if c.theft.armed || st.Accounts[0].State != ui.AccountAuth {
		t.Fatalf("a refused binding: armed %v, %+v", c.theft.armed, st.Accounts[0])
	}
	if raw, _ := os.ReadFile(c.accountsPath()); !strings.Contains(string(raw), `"problem": "auth"`) {
		t.Fatalf("accounts.json: %s", raw)
	}
	c.clockSkew += theftRetryMax + time.Minute
	c.theftCheck()
	if c.theft.arming {
		t.Fatal("the binding was tried again with the refused password")
	}
	rt.srv.AddAccount("lei@kario.test", "app-pass")
	c.karioAccount().Problem = ""
	c.theftCheck()
	rt.pump("the binding", func() bool { return c.theft.armed })
}

// A binding that failed for an account signed out since does not hold back
// the next sign-in: it is armed at once, not after the retry's wait.
func TestSignInAfterAFailedBinding(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	c.theft.fails, c.theft.armAt = 3, c.now().Add(theftRetryMin<<2)
	c.theftCheck()
	rt.arm()
}

// askTest is the reset test with the account server behind switches (fail:
// its answer to a status, down: to everything), the status requests
// counted, and the Shell's log kept. The data area is in use (its settings
// written).
type askTest struct {
	*resetTest
	logs     *syncBuffer
	mu       sync.Mutex
	statuses int
	fail     int
	down     bool
}

func newAskTest(t *testing.T) *askTest {
	at := &askTest{resetTest: newResetTest(t), logs: &syncBuffer{}}
	at.c.log = log.New(at.logs, "", 0)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status := r.URL.Path == "/v1/antitheft/status"
		at.mu.Lock()
		fail := 0
		if status {
			at.statuses++
			fail = at.fail
		}
		if at.down {
			fail = http.StatusServiceUnavailable
		}
		at.mu.Unlock()
		if fail != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(fail)
			_, _ = w.Write([]byte(`{"error":"not now"}`))
			return
		}
		at.srv.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	at.c.cfg.AccountURL = ts.URL
	at.used()
	return at
}

func (at *askTest) set(f func()) {
	at.mu.Lock()
	defer at.mu.Unlock()
	f()
}

func (at *askTest) asked() int {
	at.mu.Lock()
	defer at.mu.Unlock()
	return at.statuses
}

func (at *askTest) said(line string) int { return strings.Count(at.logs.String(), line) }

// used: the Shell wrote its settings (a data area new only once).
func (at *askTest) used() {
	at.t.Helper()
	path := at.c.settingsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		at.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		at.t.Fatal(err)
	}
}

// restart is the phone's start: the wipe a request asked for (package
// wipe), the accounts going with the data, then the Shell's.
func (at *askTest) restart() {
	at.t.Helper()
	c := at.c
	wiped := wipe.Requested(c.cfg.PersistDir)
	at.boot()
	if wiped {
		c.accounts.file = accountFile{}
	}
	c.startTheftAsk(c.freshData())
	at.used()
}

// flash is a flashing tool writing the persistent area without the record
// (and the data area anew), then the phone's start.
func (at *askTest) flash() {
	at.t.Helper()
	c := at.c
	if err := statefile.Remove(c.theftPath()); err != nil {
		at.t.Fatal(err)
	}
	if err := wipe.Request(c.cfg.PersistDir, wipe.FromLockScreen); err != nil {
		at.t.Fatal(err)
	}
	at.restart()
	if c.TheftLocked() || c.theft.rec != nil {
		at.t.Fatalf("locked by the start: %+v", c.theft.rec)
	}
}

// A phone whose persistent area was flashed with the data (no record, a
// new data area) asks the account server whether it is still bound, with
// the device's attestation: bound, it writes the record and locks as after
// a wipe without the owner's PIN, the account named. Restarted, its record
// keeps it locked; that record flashed away too, it asks and locks again.
// The account's code releases it, and that data area does not ask again.
func TestTheftAskAfterTheRecordWasFlashed(t *testing.T) {
	at := newAskTest(t)
	c := at.c
	at.arm()
	acct := c.theft.rec.Account
	at.flash()
	c.theftCheck()
	at.pump("the server's answer", func() bool { return c.TheftLocked() })
	th, ok := overlayOf[*theftOverlay](c)
	if rec := c.theft.rec; !ok || th.lost || rec.Account != acct || rec.Email != "l***i@kario.test" || rec.Locked != "server" {
		t.Fatalf("locked: the lock's screen %v, record %+v", ok, rec)
	}
	if lines, _, _ := th.lines(c); !strings.Contains(strings.Join(lines, " "), "l***i@kario.test") {
		t.Fatalf("the lock does not name the account: %q", lines)
	}
	var kept theftRecord
	if ok, _ := readState(t.Logf, c.theftPath(), &kept); !ok || kept.Account != acct || kept.Locked != "server" {
		t.Fatalf("the record in the persistent area: %+v", kept)
	}
	if c.theftMark() == "" {
		t.Fatal("no mark in the data area")
	}

	at.restart()
	c.theftCheck()
	if _, ok := overlayOf[*theftOverlay](c); !ok || !c.TheftLocked() || at.asked() != 1 {
		t.Fatalf("restarted: locked %v, asked %d times", c.TheftLocked(), at.asked())
	}
	if err := statefile.Remove(c.theftPath()); err != nil {
		t.Fatal(err)
	}
	at.restart()
	c.theftCheck()
	at.pump("the lock after the record went again", func() bool { return c.TheftLocked() })
	if at.asked() != 2 {
		t.Fatalf("asked %d times", at.asked())
	}

	th, _ = overlayOf[*theftOverlay](c)
	th.key(c, Named(KeyTab))
	at.pump("the code", func() bool { return !th.busy })
	at.pin(th, at.srv.LastCode("lei@kario.test"))
	at.pump("the release", func() bool { return !c.TheftLocked() })
	at.restart()
	c.theftCheck()
	c.accountsNetChanged()
	if c.TheftLocked() || at.asked() != 2 {
		t.Fatalf("released: locked %v, asked %d times", c.TheftLocked(), at.asked())
	}
}

// A new data area on a phone the server has bound to no account asks once
// and does not lock; nor again, however long the phone waits, at a network
// event, or after a restart. A data area in use before the question came
// (an update) asks nothing, though the server keeps a binding of the phone
// (one left when its account was signed out offline).
func TestTheftAskNotBound(t *testing.T) {
	at := newAskTest(t)
	c := at.c
	at.flash()
	c.theftCheck()
	at.pump("the server's answer", func() bool { return at.said("has no binding of this phone") == 1 })
	c.clockSkew += theftRetryMax + time.Minute
	c.accountsNetChanged()
	c.theftCheck()
	at.restart()
	c.theftCheck()
	c.accountsNetChanged()
	if c.TheftLocked() || at.asked() != 1 {
		t.Fatalf("not bound: locked %v, asked %d times", c.TheftLocked(), at.asked())
	}

	id, pub, _ := at.ks.CSR()
	if err := at.srv.BindTo(id, pub, "lei@kario.test"); err != nil {
		t.Fatal(err)
	}
	if err := statefile.Remove(filepath.Join(c.cfg.StateDir, "shell", "antitheft-ask.json")); err != nil {
		t.Fatal(err)
	}
	at.restart()
	c.theftCheck()
	c.accountsNetChanged()
	if c.TheftLocked() || at.asked() != 1 {
		t.Fatalf("in use before: locked %v, asked %d times", c.TheftLocked(), at.asked())
	}
}

// Offline, setup goes on: the phone starts unlocked and asks nothing at a
// tick or a network event without a network; the first network asks, and
// the lock comes then.
func TestTheftAskAtTheFirstNetwork(t *testing.T) {
	at := newAskTest(t)
	c := at.c
	at.arm()
	online := false
	c.accounts.net = func(then func(online, metered bool)) { then(online, false) }
	at.flash()
	for range 3 {
		c.theftCheck()
		c.accountsNetChanged()
		c.clockSkew += theftRetryMax
	}
	if c.TheftLocked() || at.asked() != 0 {
		t.Fatalf("offline: locked %v, asked %d times", c.TheftLocked(), at.asked())
	}
	online = true
	c.accountsNetChanged()
	at.pump("the lock at the first network", func() bool { return c.TheftLocked() })
	if at.asked() != 1 || c.theft.rec.Email != "l***i@kario.test" {
		t.Fatalf("asked %d times, record %+v", at.asked(), c.theft.rec)
	}
}

// An error never locks: a 5xx, or the 400 of an older server that does not
// answer a status naming no account (kario-accountsrv before 2026-12-24).
// The phone asks again past a backoff that doubles, or at a network event a
// minute after the last try; once the server answers, it locks.
func TestTheftAskServerErrors(t *testing.T) {
	at := newAskTest(t)
	c := at.c
	at.arm()
	at.set(func() { at.fail = http.StatusServiceUnavailable })
	at.flash()
	errs := func() int { return at.said("cannot ask whether this phone is still bound") }
	c.theftCheck()
	at.pump("the 503", func() bool { return errs() == 1 })
	c.theftCheck()
	c.accountsNetChanged()
	if c.TheftLocked() || at.asked() != 1 {
		t.Fatalf("a 503: locked %v, asked %d times", c.TheftLocked(), at.asked())
	}
	c.clockSkew += theftRetryMin
	c.theftCheck()
	at.pump("the second try", func() bool { return errs() == 2 })
	c.clockSkew += theftRetryMin
	c.theftCheck()
	if at.asked() != 2 {
		t.Fatalf("asked %d times within the backoff", at.asked())
	}
	c.accountsNetChanged()
	at.pump("the try at the network event", func() bool { return errs() == 3 })
	at.set(func() { at.fail = http.StatusBadRequest })
	c.clockSkew += theftRetryMax
	c.theftCheck()
	at.pump("the 400", func() bool { return errs() == 4 })
	if c.TheftLocked() || c.theft.rec != nil {
		t.Fatalf("errors: locked %v, record %+v", c.TheftLocked(), c.theft.rec)
	}
	at.set(func() { at.fail = 0 })
	c.clockSkew += theftRetryMax
	c.theftCheck()
	at.pump("the lock once the server answers", func() bool { return c.TheftLocked() })
}

// An image without an account server asks nothing and says so once; the
// question stays the data area's, for a start with one.
func TestTheftAskWithoutAnAccountServer(t *testing.T) {
	at := newAskTest(t)
	c := at.c
	at.arm()
	server := c.cfg.AccountURL
	at.flash()
	c.cfg.AccountURL = ""
	c.theftCheck()
	c.accountsNetChanged()
	c.theftCheck()
	if c.TheftLocked() || at.asked() != 0 || at.said("no account server in this image") != 1 {
		t.Fatalf("no server: locked %v, asked %d times, log:\n%s", c.TheftLocked(), at.asked(), at.logs)
	}
	c.cfg.AccountURL = server
	at.restart()
	c.theftCheck()
	at.pump("the lock at a start with the server", func() bool { return c.TheftLocked() })
}

// A reset with the owner's PIN whose unbinding the server did not hear
// leaves the binding there: the phone after it asks, and that binding does
// not lock it. Bound again, the phone forgets the account it was released
// from.
func TestTheftAskAfterAResetWithThePIN(t *testing.T) {
	at := newAskTest(t)
	c := at.c
	at.arm()
	at.set(func() { at.down = true })
	c.factoryReset(wipe.FromSettings, false)
	at.pump("the restart", func() bool { return at.restarts == 1 })
	if len(at.srv.Devices()) != 1 {
		t.Fatalf("the server heard of the reset: %v", at.srv.Devices())
	}
	at.set(func() { at.down = false })
	at.restart()
	c.theftCheck()
	at.pump("the server's answer", func() bool { return at.said("which a reset with the owner's PIN released: not locked") == 1 })
	if c.TheftLocked() || c.theft.rec != nil {
		t.Fatalf("locked %v, record %+v", c.TheftLocked(), c.theft.rec)
	}
	released := filepath.Join(c.cfg.PersistDir, "antitheft-released.json")
	if _, err := os.Stat(released); err != nil {
		t.Fatal(err)
	}
	at.arm()
	if _, err := os.Stat(released); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the note of the released account after binding again: %v", err)
	}
}
