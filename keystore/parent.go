package keystore

import (
	"errors"
	"sync"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/statefile"
)

// The parental PIN of minor mode (31-lock-and-biometrics.md §10): kept as
// the lock-screen PIN is, a salted slow hash under a pepper of its own
// derived from the device key, in a file of its own with its own count of
// wrong tries and the same growing waits, which a restart does not
// shorten; where Kario's TA checks PINs the verifier and the count are
// the TA's, in a domain of their own (teepin.go), which a reset replaces.
// It unlocks nothing and yields no token: the shell, which enforces minor
// mode, only hears whether it was right. A parental PIN set is minor mode
// on.

// parentFile is parent.json (ParentPath), but the wrong tries the software
// backend keeps after it (parentCount).
type parentFile struct {
	Salt string `json:"salt,omitempty"`
	Hash string `json:"hash,omitempty"`
	Iter int    `json:"iter,omitempty"`
}

// ErrParentDamaged: neither parent.json nor its copy reads whole: minor
// mode stays on and no parental PIN is right until a parent's account
// resets it (ResetParentPIN).
var ErrParentDamaged = errors.New("parent_damaged")

type parentState struct {
	mu   sync.Mutex
	file parentFile
	// damaged: as lockState's, until a reset writes the file anew.
	damaged bool
}

// ParentStatus is whether a parental PIN is set, and any wait before the
// next try. Damaged: its file and the copy are damaged (ErrParentDamaged).
type ParentStatus struct {
	PIN      bool  `json:"pin"`
	Failures int   `json:"failures,omitempty"`
	WaitMS   int64 `json:"wait_ms,omitempty"`
	Damaged  bool  `json:"damaged,omitempty"`
}

// ParentPath is the parental PIN's file under stateDir, of the device
// class: there, with the copy kept of it, exactly while one is set.
func ParentPath(stateDir string) string { return inClass(stateDir, datacrypt.DE, "parent.json") }

// ParentPINSet is LockPINSet for the parental PIN.
func ParentPINSet(stateDir string) bool { return pinSet(stateDir, "parent.json") }

func (s *Store) parentPath() string { return ParentPath(s.dir) }

func (s *Store) openParent() error {
	p := &s.pa
	var err error
	if p.damaged, err = s.readKept(s.parentPath(), &p.file); err != nil {
		return err
	}
	s.be.PINTries(s.derived(parentalPIN))
	return nil
}

func (s *Store) saveParent() error {
	if s.pa.file == (parentFile{}) {
		return statefile.Remove(s.parentPath())
	}
	return writeJSONKeep(s.parentPath(), s.pa.file)
}

// checkParent has the backend check the parental PIN as checkPIN does the
// lock-screen PIN; call with pa.mu held.
func (s *Store) checkParent(pin string) (PINResult, error) {
	if !validPIN(pin) {
		pin = ""
	}
	f := &s.pa.file
	return s.be.CheckPIN(s.derived(parentalPIN), pin, PINRecord{Salt: f.Salt, Hash: f.Hash, Iter: f.Iter}, 0)
}

func (s *Store) ParentStatus() ParentStatus {
	s.pa.mu.Lock()
	defer s.pa.mu.Unlock()
	tries := s.be.PINTries(s.derived(parentalPIN))
	return ParentStatus{PIN: s.pa.file.Hash != "" || s.pa.damaged, Failures: tries.Failures, WaitMS: tries.WaitMS, Damaged: s.pa.damaged}
}

// VerifyParentPIN checks the parental PIN.
func (s *Store) VerifyParentPIN(pin string) (PINResult, error) {
	s.pa.mu.Lock()
	defer s.pa.mu.Unlock()
	switch {
	case s.pa.damaged:
		return PINResult{}, ErrParentDamaged
	case s.pa.file.Hash == "":
		return PINResult{}, ErrNoPIN
	}
	return s.checkParent(pin)
}

// SetParentPIN sets the parental PIN, or changes it given the one in force
// (old).
func (s *Store) SetParentPIN(old, pin string) (PINResult, error) {
	if !validPIN(pin) {
		return PINResult{}, ErrPINFormat
	}
	s.pa.mu.Lock()
	defer s.pa.mu.Unlock()
	p := &s.pa
	if p.damaged {
		return PINResult{}, ErrParentDamaged
	}
	if p.file.Hash != "" {
		if r, err := s.checkParent(old); err != nil || !r.OK {
			return r, err
		}
	}
	if err := s.putParent(pin, false); err != nil {
		return PINResult{}, err
	}
	return PINResult{OK: true}, nil
}

// putParent writes the parental PIN, its wrong tries forgotten, for a
// reset in a domain of its own where the backend's TA counts them (the one
// before may keep a count no right PIN cleared); call with pa.mu held.
func (s *Store) putParent(pin string, reset bool) error {
	enroll := s.be.EnrollPIN
	if r, ok := s.be.(pinReplacer); ok && reset {
		enroll = r.ReplacePIN
	}
	rec, err := enroll(s.derived(parentalPIN), pin, s.lk.iter)
	if err != nil {
		return err
	}
	s.pa.file = parentFile{Salt: rec.Salt, Hash: rec.Hash, Iter: rec.Iter}
	return s.saveParent()
}

// ResetParentPIN replaces the parental PIN without the one in force, its
// wrong tries forgotten. The shell asks only after the account server's
// signed reset for this phone checked out (a parent who forgot the PIN,
// family.VerifyReset); being the one that enforces minor mode, the shell
// gains nothing by it it did not have. A damaged file is replaced so too.
// In Kario's TA the PIN goes to a new domain (ReplacePIN): the old one's
// verifier is dropped, and its count stays behind.
func (s *Store) ResetParentPIN(pin string) (PINResult, error) {
	if !validPIN(pin) {
		return PINResult{}, ErrPINFormat
	}
	s.pa.mu.Lock()
	defer s.pa.mu.Unlock()
	p := &s.pa
	if p.file.Hash == "" && !p.damaged {
		return PINResult{}, ErrNoPIN
	}
	if err := s.putParent(pin, true); err != nil {
		return PINResult{}, err
	}
	p.damaged = false
	return PINResult{OK: true}, nil
}

// ClearParentPIN removes the parental PIN given it: minor mode ends. The
// TA, where it checked the PIN, drops its verifier once the file is gone.
func (s *Store) ClearParentPIN(old string) (PINResult, error) {
	s.pa.mu.Lock()
	defer s.pa.mu.Unlock()
	switch {
	case s.pa.damaged:
		return PINResult{}, ErrParentDamaged
	case s.pa.file.Hash == "":
		return PINResult{}, ErrNoPIN
	}
	if r, err := s.checkParent(old); err != nil || !r.OK {
		return r, err
	}
	inTA := s.pa.file.Hash == TEEPINHash
	s.pa.file = parentFile{}
	if err := s.saveParent(); err != nil {
		return PINResult{OK: true}, err
	}
	var forgot error
	if f, ok := s.be.(pinForgetter); ok && inTA {
		forgot = f.ForgetPIN(s.derived(parentalPIN))
	}
	return PINResult{OK: true}, forgot
}
