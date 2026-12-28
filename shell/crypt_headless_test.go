package shell

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// cryptRig is a Runner whose phone-keystored is a keystore.Store behind a
// hub that answers as one with the credential class locked while locked
// is set.
type cryptRig struct {
	t      *testing.T
	r      *Runner
	out    *strings.Builder
	ks     *keystore.Store
	state  string
	locked atomic.Bool
}

func newCryptRig(t *testing.T) *cryptRig {
	t.Helper()
	k := &cryptRig{t: t, out: &strings.Builder{}}
	k.r = &Runner{C: snapCore(t), Out: k.out}
	k.state = k.r.C.cfg.StateDir
	for _, d := range append([]string{filepath.Join("keystore", datacrypt.CE)}, credTestDirs...) {
		if err := os.RemoveAll(filepath.Join(k.state, d)); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(k.state, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	k.ks = ks
	if _, err := wire.ServeHub(filepath.Join(k.r.C.cfg.RunDir, svc.KeystoredSock), func(method string, params json.RawMessage) (any, error) {
		var p struct{ App, Purpose, Data, Sealed string }
		_ = json.Unmarshal(params, &p)
		locked := k.locked.Load()
		switch method {
		case keystore.MethodLockStatus:
			return keystore.LockStatus{PIN: true, Fingers: []keystore.Finger{}, CredentialLocked: locked}, nil
		case keystore.MethodPayStatus:
			return keystore.PayStatus{Locked: locked}, nil
		}
		if locked {
			return nil, keystore.ErrCredentialLocked
		}
		switch method {
		case svc.KeySeal:
			plain, _ := base64.StdEncoding.DecodeString(p.Data)
			sealed, err := ks.Seal(p.App, p.Purpose, plain)
			return map[string]string{"sealed": sealed}, err
		case svc.KeyUnseal:
			plain, err := ks.Unseal(p.App, p.Purpose, p.Sealed)
			return map[string]string{"data": base64.StdEncoding.EncodeToString(plain)}, err
		case svc.KeyForget:
			return map[string]bool{"ok": true}, ks.Forget(p.App)
		}
		return nil, errors.New("unexpected " + method)
	}); err != nil {
		t.Fatal(err)
	}
	return k
}

// encrypt has keystore/ce and the Shell's directories of the class
// encrypted, open or locked.
func (k *cryptRig) encrypt(c statefile.Crypt) {
	dirs := map[string]statefile.Crypt{filepath.Join(k.state, "keystore", datacrypt.CE): c}
	for _, d := range credTestDirs {
		dirs[filepath.Join(k.state, d)] = c
	}
	statefiletest.Encrypt(k.t, dirs)
}

// run runs the case of steps and returns its status and message.
func (k *cryptRig) run(steps string) (string, string) {
	k.t.Helper()
	k.out.Reset()
	k.r.Run("== crypt\nrequire-crypt\n" + steps)
	if len(k.r.Cases) != 1 {
		k.t.Fatalf("cases %s\n%s", caseLine(k.r.Cases), k.out.String())
	}
	return k.r.Cases[0].Status, k.r.Cases[0].Message
}

// Without the run's state directory encrypted (a developer machine,
// QEMU's own image) a require-crypt case is skipped.
func TestRequireCrypt(t *testing.T) {
	k := newCryptRig(t)
	if st, msg := k.run("credential open\n"); st != "SKIP" {
		t.Errorf("not encrypted: %s %s", st, msg)
	}
	k.encrypt(statefile.Open)
	if err := os.WriteFile(keystore.PayPath(k.state), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st, msg := k.run("credential open\n"); st != "PASS" || !regexp.MustCompile("PHONE-CRYPT: the credential class is open: lock.status and pay.status say so, "+
		"the Shell's apps start; keystore/ce and 7 directories of the Shell open, [1-9][0-9]* names listed there; keystore/ce/pin.json reads\n").MatchString(k.out.String()) {
		t.Errorf("open: %s %s\n%s", st, msg, k.out.String())
	}
}

// credential locked holds out for every place the class shows: a name in
// plain text, a file that reads, a status that says open each fail it, as
// a directory still locked fails credential open. (The fake encryption
// reads every file: the kernel's refusals are the emulator's case.)
func TestCredentialStepFailures(t *testing.T) {
	k := newCryptRig(t)
	k.encrypt(statefile.Locked)
	pin := keystore.PayPath(k.state)
	if err := os.WriteFile(pin, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, msg := k.run("credential locked 300\n"); !strings.Contains(msg, "lock.status: credential_locked false") {
		t.Errorf("phone-keystored says open: %s", msg)
	}
	k.locked.Store(true)
	if _, msg := k.run("credential locked 300\n"); !strings.Contains(msg, "the Shell's apps wait for the first unlock: false") {
		t.Errorf("the Shell's apps start: %s", msg)
	}
	k.r.C.cred.locked = true
	if _, msg := k.run("credential locked 300\n"); !strings.Contains(msg, `keystore/ce shows "pin.json", not a no-key name`) {
		t.Errorf("a name in plain text: %s", msg)
	}
	noKey := filepath.Join(filepath.Dir(pin), "OAt0hqWnXTC6g9dmyJ3PbvYc4Rk")
	if err := os.Rename(pin, noKey); err != nil {
		t.Fatal(err)
	}
	if _, msg := k.run("credential locked 300\n"); !strings.Contains(msg, "keystore/ce's listed file OAt0hqWnXTC6g9dmyJ3PbvYc4Rk: <nil>") {
		t.Errorf("a listed file that reads: %s", msg)
	}

	k.locked.Store(false)
	k.r.C.cred.locked = false
	os.Rename(noKey, pin)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{filepath.Join(k.state, "keystore", datacrypt.CE): statefile.Open, filepath.Join(k.state, "apps"): statefile.Locked})
	if _, msg := k.run("credential open 300\n"); !strings.Contains(msg, "apps: locked") {
		t.Errorf("a directory still locked: %s", msg)
	}
}

// sealed save keeps across the steps what it sealed; same unseals it and
// forgets the app's keys; locked wants both unsealing and sealing refused
// with credential_locked.
func TestSealedStep(t *testing.T) {
	k := newCryptRig(t)
	k.encrypt(statefile.Open)
	if st, msg := k.run("sealed save\nsealed same\n"); st != "PASS" || !strings.Contains(k.out.String(), "PHONE-CRYPT: what was sealed before the restart unseals to the same\n") {
		t.Fatalf("save, same: %s %s\n%s", st, msg, k.out.String())
	}
	if _, err := os.Stat(filepath.Join(k.r.C.cfg.RunDir, sealedFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("what sealed save kept is still there: %v", err)
	}
	if st, msg := k.run("sealed save\n"); st != "PASS" {
		t.Fatalf("save: %s", msg)
	}
	k.locked.Store(true)
	if st, msg := k.run("sealed locked\n"); st != "PASS" || !strings.Contains(k.out.String(), "PHONE-CRYPT: the app's sealed storage refuses: unsealing: ") ||
		strings.Count(k.out.String(), "credential_locked") != 2 {
		t.Errorf("locked: %s %s\n%s", st, msg, k.out.String())
	}
	k.locked.Store(false)
	if st, msg := k.run("sealed locked\n"); st != "FAIL" || !strings.Contains(msg, "sealed locked: unsealing: <nil>") {
		t.Errorf("open: %s %s", st, msg)
	}
	if _, msg := k.run("sealed forget\n"); !strings.Contains(msg, "sealed save|same|locked") {
		t.Errorf("a wrong argument: %s", msg)
	}
	if err := k.ks.Forget(sealedApp); err != nil {
		t.Fatal(err)
	}
	if st, msg := k.run("sealed same\n"); st != "FAIL" {
		t.Errorf("unsealed after its app's keys were forgotten: %s %s", st, msg)
	}
}
