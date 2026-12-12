package keystore

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/statefile"
)

// The payment PIN the trusted confirmation asks for (Confirm; auth.confirm,
// 31-lock-and-biometrics.md §3): kept as the lock-screen PIN is, a salted
// slow hash under a pepper of its own derived from the device key, in a
// file of its own with its own count of wrong tries and the same growing
// waits, which a restart does not shorten. The factory default is recorded
// as such, not hashed: everyone knows it. A file written before this (one
// salted SHA-256, no iter) still verifies, and the next right PIN rewrites
// it in the slow form.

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

// payFile is keystore/pin.json.
type payFile struct {
	// Default: the factory default PIN is in force (DefaultPIN; no hash).
	Default bool   `json:"default,omitempty"`
	Salt    string `json:"salt,omitempty"`
	Hash    string `json:"hash,omitempty"`
	// Iter is PBKDF2's count; 0 with a hash is the old form, one SHA-256
	// over the salt and the PIN.
	Iter     int `json:"iter,omitempty"`
	Failures int `json:"failures,omitempty"`
}

// payState is the payment PIN, under Store.mu (Confirm signs under it).
type payState struct {
	file payFile
	// damaged: as lockState's.
	damaged bool
	pepper  []byte
	// next: no try before it.
	next time.Time
}

// PayStatus is what Settings shows of the payment PIN: still the factory
// default, wrong tries in a row and the wait before the next, damaged.
type PayStatus struct {
	Default  bool  `json:"default,omitempty"`
	Failures int   `json:"failures,omitempty"`
	WaitMS   int64 `json:"wait_ms,omitempty"`
	Damaged  bool  `json:"damaged,omitempty"`
}

// PayPath is the payment PIN's file under stateDir.
func PayPath(stateDir string) string { return filepath.Join(stateDir, "keystore", "pin.json") }

func (s *Store) payPath() string { return PayPath(s.dir) }

// openPay loads the payment PIN, the factory default on a new store.
func (s *Store) openPay() error {
	p := &s.py
	p.pepper = s.derive("kario-payment-pin")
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
	p.next = s.lk.now().Add(pinDelay(p.file.Failures))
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

// payRight compares the PIN with the one in force; call with s.mu held.
func (s *Store) payRight(pin string) bool {
	f := &s.py.file
	if !validPayPIN(pin) {
		return false
	}
	if f.Default {
		return subtle.ConstantTimeCompare([]byte(pin), []byte(DefaultPIN)) == 1
	}
	salt, _ := hex.DecodeString(f.Salt)
	want, _ := hex.DecodeString(f.Hash)
	if f.Iter == 0 {
		got := sha256.Sum256(append(append([]byte{}, salt...), pin...))
		return hmac.Equal(got[:], want)
	}
	return hmac.Equal(hashPIN(s.py.pepper, pin, salt, f.Iter), want)
}

// checkPay checks the payment PIN, counting a wrong one; call with s.mu
// held.
func (s *Store) checkPay(pin string) PINResult {
	p := &s.py
	now := s.lk.now()
	if wait := p.next.Sub(now); wait > 0 {
		return PINResult{Failures: p.file.Failures, WaitMS: waitMS(wait)}
	}
	if !s.payRight(pin) {
		p.file.Failures++
		p.next = now.Add(pinDelay(p.file.Failures))
		_ = s.savePay()
		return wrongTry(p.file.Failures)
	}
	switch {
	case !p.file.Default && p.file.Iter == 0:
		_ = s.putPay(pin)
	case p.file.Failures != 0:
		p.file.Failures = 0
		_ = s.savePay()
	}
	p.next = time.Time{}
	return PINResult{OK: true}
}

// putPay writes the payment PIN, its wrong tries forgotten; call with s.mu
// held.
func (s *Store) putPay(pin string) error {
	if pin == DefaultPIN {
		s.py.file = payFile{Default: true}
		return s.savePay()
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	f := payFile{Salt: hex.EncodeToString(salt), Iter: s.lk.iter}
	f.Hash = hex.EncodeToString(hashPIN(s.py.pepper, pin, salt, f.Iter))
	s.py.file = f
	return s.savePay()
}

// PayStatus says how the payment PIN stands.
func (s *Store) PayStatus() PayStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := PayStatus{Default: s.py.file.Default, Failures: s.py.file.Failures, Damaged: s.py.damaged}
	if wait := s.py.next.Sub(s.lk.now()); wait > 0 {
		st.WaitMS = waitMS(wait)
	}
	return st
}

// SetPayPIN changes the payment PIN given the one in force (old). The
// fingerprint-bound keys go with the old PIN, as when a finger is added or
// removed: the next payment confirms with the new PIN and makes them again
// (EnsureBioKey).
func (s *Store) SetPayPIN(old, pin string) (PINResult, error) {
	if !validPayPIN(pin) {
		return PINResult{}, ErrPayPINFormat
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.py.damaged {
		return PINResult{}, ErrPayDamaged
	}
	if r := s.checkPay(old); !r.OK {
		return r, nil
	}
	// Keys first: a stop between the two leaves the old PIN and no
	// fingerprint keys, never the new PIN beside keys made under the old.
	if err := s.voidBioKeys(); err != nil {
		return PINResult{}, err
	}
	if err := s.putPay(pin); err != nil {
		return PINResult{}, err
	}
	return PINResult{OK: true}, nil
}

// voidBioKeys deletes every app's and mini-program's fingerprint-bound
// keys; call with s.mu held.
func (s *Store) voidBioKeys() error {
	apps := filepath.Join(s.dir, "keystore", "apps")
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
