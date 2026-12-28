package keystore

import (
	"errors"
	"fmt"
	"io/fs"
	"sync/atomic"
	"time"

	"github.com/kario-os/kario/datacrypt"
)

// ErrCredentialLocked: what is asked is the credential class's (ce/: the
// apps' keys, the push keys, the payment PIN, the fingerprints) and its key
// is not in the kernel yet: wrapped under the lock-screen PIN, it goes
// there at the first right PIN since the start (docs/43 §11.4).
var ErrCredentialLocked = errors.New("credential_locked")

// credState: the credential class on a board whose data is encrypted.
// Elsewhere there is no ce/ and it is open from the start.
type credState struct {
	// locked: ce/ is there and its key is not in the kernel. Only the
	// first right PIN clears it (openCredential, with lk.mu held), after
	// its files are read: the methods of its class look at it alone.
	locked atomic.Bool
	// err: why the last right PIN did not open it or wrap its key under
	// itself. Guarded by Store.mu.
	err error
	// unlock: the bootloader's unlock seen while it was locked, done when
	// it opens (SetBoot). Guarded by Store.mu.
	unlock string
}

// SetLog has the store say through logf what it does later on its own:
// the credential class opening at the first right PIN.
func (s *Store) SetLog(logf func(string, ...any)) { s.logf = logf }

func (s *Store) log(format string, args ...any) {
	if s.logf != nil {
		s.logf(format, args...)
	}
}

// Credential: whether the credential class is locked, and why the last
// right lock-screen PIN did not open it or wrap its key under itself.
func (s *Store) Credential() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ce.locked.Load(), s.ce.err
}

// openCredentialFiles reads the credential class's files.
func (s *Store) openCredentialFiles() error {
	if err := s.loadFingers(); err != nil {
		return err
	}
	return s.openPay()
}

// credentialPIN is what a right lock-screen PIN does for the credential
// class: locked, it opens it; open with its key under no PIN while one is
// set (a PIN set before its board's data was encrypted), it wraps the key
// under it. Call with lk.mu held.
func (s *Store) credentialPIN(pin string) {
	var err error
	if s.ce.locked.Load() {
		if err = s.openCredential(pin); err != nil {
			s.log("credential class: not opened: %v", err)
		}
	} else if key, kerr := s.dk.Current(datacrypt.CE); kerr == nil && !key.PIN && s.lk.file.Hash != "" {
		if err = s.dk.ChangePIN("", pin, nil); err == nil {
			s.log("credential class: its key wrapped under the lock-screen PIN")
		} else {
			s.log("credential class: its key not wrapped under the lock-screen PIN: %v", err)
		}
	}
	s.mu.Lock()
	s.ce.err = err
	s.mu.Unlock()
}

// openCredential opens the locked credential class under pin, the right
// lock-screen PIN: its key to the kernel, then what the top still keeps of
// its class moved in, its files read and the bootloader's unlock that
// waited for it done, and only then is it open. Call with lk.mu held.
func (s *Store) openCredential(pin string) error {
	since := time.Now()
	// Through keystore/: the state directory is root's and does not open
	// for keystored's own user (docs/17 §5.8); any directory names the
	// file system to the kernel.
	if _, err := s.dk.Add(datacrypt.CE, pin, dataKernel, keystoreDir(s.dir)); err != nil {
		return fmt.Errorf("its key: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := len(s.damage)
	moved, err := moveIn(s.dir, since, datacrypt.CE)
	if err == nil {
		err = s.openCredentialFiles()
	}
	for _, m := range moved {
		s.log("%s", m)
	}
	for _, d := range s.damage[seen:] {
		s.log("state: %s", d)
	}
	if err != nil {
		return err
	}
	if by := s.ce.unlock; by != "" {
		if err := s.putUnlocked(true, by); err != nil {
			return err
		}
		s.ce.unlock = ""
		s.log("every app key erased: the device unlocked %s", by)
	}
	s.ce.locked.Store(false)
	s.log("credential class: opened at the first right lock-screen PIN")
	return nil
}

// rewrap has the credential class's key follow the lock-screen PIN from
// old to pin ("" for none), commit writing pin's record in between
// (DataKeys.ChangePIN). With no such key (a board whose data is not
// encrypted), commit alone. Call with lk.mu held.
func (s *Store) rewrap(old, pin string, commit func() error) error {
	key, err := s.dk.Current(datacrypt.CE)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return commit()
	case err != nil:
		return err
	case !key.PIN:
		old = ""
	}
	return s.dk.ChangePIN(old, pin, commit)
}
