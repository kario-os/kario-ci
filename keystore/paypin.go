package keystore

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/statefile"
)

// The payment PIN the trusted confirmation asks for (Confirm; auth.confirm,
// 31-lock-and-biometrics.md §3): kept as the lock-screen PIN is, a salted
// slow hash under a pepper of its own derived from the device key, in a
// file of its own with its own count of wrong tries and the same growing
// waits, which a restart does not shorten; where Kario's TA checks PINs
// the verifier and the count are the TA's, in a domain of their own
// (teepin.go). The factory default is recorded as such, not hashed:
// everyone knows it, and its wrong tries are counted as the software
// backend counts them until a PIN is set. A file written before this (one
// salted SHA-256, no iter) still verifies, and the next right PIN rewrites
// it in the slow form: as a PIN set, in the TA where there is one.

// PayPINLen is the payment PIN's length: the confirmation's keypad takes
// exactly so many digits.
const PayPINLen = 6

var (
	ErrWrongPIN     = errors.New("wrong_pin")
	ErrPayPINFormat = errors.New("the payment PIN is 6 digits")
	// ErrPINWait: wrong PINs in a row asked for a wait, and it is not over
	// (the PINResult says how long).
	ErrPINWait = errors.New("pin_wait")
	// ErrPayDamaged: neither pin.json nor its copy reads whole, so no
	// payment PIN is right until the phone is erased.
	ErrPayDamaged = errors.New("pay_damaged")
)

// payFile is pin.json (PayPath), but the wrong tries the software backend
// keeps after it (payCount).
type payFile struct {
	// Default: the factory default PIN is in force (DefaultPIN; no hash).
	Default bool   `json:"default,omitempty"`
	Salt    string `json:"salt,omitempty"`
	Hash    string `json:"hash,omitempty"`
	// Iter is PBKDF2's count; 0 with a hash is the old form, one SHA-256
	// over the salt and the PIN.
	Iter int `json:"iter,omitempty"`
}

// payState is the payment PIN, under Store.mu (Confirm signs under it).
type payState struct {
	file payFile
	// damaged: as lockState's.
	damaged bool
}

// PayStatus is what Settings shows of the payment PIN: still the factory
// default, wrong tries in a row and the wait before the next, damaged.
// Locked: the credential class is (ErrCredentialLocked), and nothing else
// is known.
type PayStatus struct {
	Default  bool  `json:"default,omitempty"`
	Failures int   `json:"failures,omitempty"`
	WaitMS   int64 `json:"wait_ms,omitempty"`
	Damaged  bool  `json:"damaged,omitempty"`
	Locked   bool  `json:"locked,omitempty"`
}

// PayPath is the payment PIN's file under stateDir, of the credential
// class (layout.go).
func PayPath(stateDir string) string { return inClass(stateDir, datacrypt.CE, "pin.json") }

func (s *Store) payPath() string { return PayPath(s.dir) }

// openPay loads the payment PIN, the factory default on a new store.
func (s *Store) openPay() error {
	p := &s.py
	if !keptThere(s.payPath()) {
		p.file = payFile{Default: true}
		return s.savePay()
	}
	var err error
	if p.damaged, err = s.readKept(s.payPath(), &p.file); err != nil {
		return err
	}
	if !p.damaged && !p.file.Default && p.file.Hash == "" {
		s.damage = append(s.damage, s.payPath()+": no payment PIN in it")
		p.damaged = true
	}
	s.be.PINTries(s.derived(paymentPIN))
	return nil
}

func (s *Store) savePay() error { return writeJSONKeep(s.payPath(), s.py.file) }

func validPayPIN(pin string) bool {
	if len(pin) != PayPINLen {
		return false
	}
	for _, r := range pin {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// checkPay has the backend check the payment PIN as checkPIN does the
// lock-screen PIN, a right one's token for challenge; a right one in the
// old form is written again in the slow one. Call with s.mu held.
func (s *Store) checkPay(pin string, challenge uint64) (PINResult, error) {
	if !validPayPIN(pin) {
		pin = ""
	}
	f := &s.py.file
	legacy := !f.Default && f.Iter == 0
	r, err := s.be.CheckPIN(s.derived(paymentPIN), pin, PINRecord{Salt: f.Salt, Hash: f.Hash, Iter: f.Iter, Default: f.Default, Legacy: legacy}, challenge)
	if err == nil && r.OK && legacy {
		_ = s.putPay(pin)
	}
	return r, err
}

// putPay writes the payment PIN, its wrong tries forgotten; call with s.mu
// held.
func (s *Store) putPay(pin string) error {
	if pin == DefaultPIN {
		s.py.file = payFile{Default: true}
		return s.savePay()
	}
	rec, err := s.be.EnrollPIN(s.derived(paymentPIN), pin, s.lk.iter)
	if err != nil {
		return err
	}
	s.py.file = payFile{Salt: rec.Salt, Hash: rec.Hash, Iter: rec.Iter}
	return s.savePay()
}

// PayStatus says how the payment PIN stands.
func (s *Store) PayStatus() PayStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ce.locked.Load() {
		return PayStatus{Locked: true}
	}
	tries := s.be.PINTries(s.derived(paymentPIN))
	return PayStatus{Default: s.py.file.Default, Failures: tries.Failures, WaitMS: tries.WaitMS, Damaged: s.py.damaged}
}

// SetPayPIN changes the payment PIN given the one in force (old). The
// fingerprint-bound keys go with the old PIN, as when a finger is added or
// removed: the next payment confirms with the new PIN and makes them again
// (EnsureBioKey). Back to the factory default, the TA, where it checked
// the old PIN, drops its verifier.
func (s *Store) SetPayPIN(old, pin string) (PINResult, error) {
	if !validPayPIN(pin) {
		return PINResult{}, ErrPayPINFormat
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.ce.locked.Load():
		return PINResult{}, ErrCredentialLocked
	case s.py.damaged:
		return PINResult{}, ErrPayDamaged
	}
	if r, err := s.checkPay(old, 0); err != nil || !r.OK {
		return r, err
	}
	// Keys first: a stop between the two leaves the old PIN and no
	// fingerprint keys, never the new PIN beside keys made under the old.
	if err := s.voidBioKeys(); err != nil {
		return PINResult{}, err
	}
	inTA := s.py.file.Hash == TEEPINHash
	if err := s.putPay(pin); err != nil {
		return PINResult{}, err
	}
	var forgot error
	if f, ok := s.be.(pinForgetter); ok && inTA && s.py.file.Default {
		forgot = f.ForgetPIN(s.derived(paymentPIN))
	}
	return PINResult{OK: true}, forgot
}

// voidBioKeys deletes every app's and mini-program's fingerprint-bound
// keys; call with s.mu held.
func (s *Store) voidBioKeys() error {
	apps := inClass(s.dir, datacrypt.CE, "apps")
	var dirs []string
	err := filepath.WalkDir(apps, func(path string, d fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist) && path == apps:
			return filepath.SkipDir
		case err != nil:
			return err
		case d.IsDir() || !strings.HasSuffix(path, ".json"):
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var k appKey
		if json.Unmarshal(raw, &k) != nil || !k.Bio {
			return nil
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		dirs = append(dirs, filepath.Dir(path))
		return nil
	})
	if err != nil {
		return err
	}
	for _, d := range dirs {
		statefile.SyncDir(d)
	}
	return nil
}
