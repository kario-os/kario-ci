package keystore

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sync"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/hal/fingerprint"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/statefile"
)

// The lock-screen PIN, kept as Android's Gatekeeper keeps the device
// credential: only a salted, slow hash (PBKDF2 over an HMAC with a key
// derived from the device key, so the file is no use off the device) is
// stored, and wrong attempts cost growing waits; where Kario's TA speaks
// protocol 1.4 the hash is the TA's, which counts the attempts (teepin.go),
// and the file keeps the salt alone. The PIN itself is never stored or
// logged; a correct one yields the backend's AuthToken. It is apart from
// the payment PIN that Confirm checks.

const (
	MinPIN = 4
	MaxPIN = 16
	// PINIterations is PBKDF2's cost: about 50 ms on a laptop, a few
	// hundred on a phone, for each attempt.
	PINIterations = 100_000
)

var (
	ErrNoPIN     = errors.New("no_pin")
	ErrPINFormat = errors.New("the PIN is 4 to 16 digits")
	// ErrLockDamaged: neither lock.json nor its copy reads whole, so no
	// PIN can be checked and none unlocks; erasing the phone from the
	// lock screen is the way back (31-lock-and-biometrics.md §11.2).
	ErrLockDamaged = errors.New("lock_damaged")
)

// The labels of the PINs' secrets (Derived), which name the PINs to the
// backend.
const (
	lockPIN     = "kario-lock-pin"
	parentalPIN = "kario-parental-pin"
	paymentPIN  = "kario-payment-pin"
)

// lockFile is lock.json (LockPath), but the wrong tries the software backend
// keeps after it (lockCount).
type lockFile struct {
	Salt string `json:"salt,omitempty"`
	Hash string `json:"hash,omitempty"`
	Iter int    `json:"iter,omitempty"`
	// User is the secure user ID: made when a PIN is first set, gone with
	// it; tokens carry it.
	User uint64 `json:"user,omitempty"`
}

// lockState is the lock-screen and fingerprint state; its own mutex, taken
// before Store.mu when both are needed.
type lockState struct {
	mu   sync.Mutex
	file lockFile
	// damaged: lock.json and its copy did not read whole at the start: a
	// PIN counts as set, none is right, and neither file is written over.
	damaged bool
	fp      fingerFile
	clock   func() time.Time
	iter    int
	// pinAt: when the PIN was last entered, zero since the start (the
	// first unlock after a restart needs the PIN).
	pinAt time.Time
	// fpFails: failed matches in a row; fpLocked: too many, the PIN is
	// needed before the next.
	fpFails  int
	fpLocked bool
	sensor   fingerprint.Sensor
	// place: where the sensor is ("" or ui.FingerprintOKKey).
	place string
	// The sensor's one operation at a time: a new one cancels the last.
	op    context.CancelFunc
	opSeq int
	// powered: the sensor is powered (biometric.go's power); powerGen
	// tells a power-down due from one a later operation overtook.
	powered  bool
	powerGen int
	linger   time.Duration
	// The enrolment in progress, and the challenge its PIN token answers.
	enrolling   fingerprint.Enrollment
	enrolName   string
	enrolDone   int
	challenge   uint64
	challengeAt time.Time
	// bioOps: the challenge of each biometric signature a match allowed,
	// by app and key.
	bioOps map[string]bioOp
}

type bioOp struct {
	challenge uint64
	at        time.Time
}

func (l *lockState) now() time.Time { return l.clock() }

// LockPath is the lock-screen PIN's file under stateDir, of the device
// class (layout.go): there, with the copy kept of it (statefile.Bak),
// exactly while a PIN is set.
func LockPath(stateDir string) string { return inClass(stateDir, datacrypt.DE, "lock.json") }

// LockPINSet: stateDir holds a lock-screen PIN, as far as can be told
// without asking phone-keystored (its file or the copy is there, at the
// top or in de/, whole or not, or cannot be looked at; or de/ is locked).
func LockPINSet(stateDir string) bool { return pinSet(stateDir, "lock.json") }

func keptThere(path string) bool { return fileThere(path) || fileThere(path+statefile.Bak) }

func fileThere(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// readKept reads one of the PINs' files, from the copy kept when it is
// damaged; neither file there is no PIN, neither whole is damaged (noted).
func (s *Store) readKept(path string, v any) (damaged bool, err error) {
	bak, err := statefile.ReadJSON(path, v)
	switch {
	case errors.Is(err, statefile.ErrDamaged):
		s.damage = append(s.damage, err.Error())
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case bak:
		s.damage = append(s.damage, path+": damaged; read the copy kept of it")
	}
	return false, err
}

// Damage says what Open found damaged among the PINs' files (the log's).
func (s *Store) Damage() []string { return s.damage }

// Moved says what Open moved into the class directories (the log's).
func (s *Store) Moved() []string { return s.moved }

func (s *Store) lockPath() string { return LockPath(s.dir) }

// derived names the backend's secret of the label with this data area's
// salt.
func (s *Store) derived(label string) Derived { return Derived{Label: label, Salt: s.salt} }

// openLock loads the PIN (the fingerprints are the credential class's:
// openCredentialFiles). A count of wrong PINs past the free ones starts
// its wait again as the backend first tells it: a restart does not shorten
// it.
func (s *Store) openLock() error {
	l := &s.lk
	l.clock, l.iter, l.bioOps, l.linger = time.Now, PINIterations, map[string]bioOp{}, sensorLinger
	var err error
	if l.damaged, err = s.readKept(s.lockPath(), &l.file); err != nil {
		return err
	}
	s.be.PINTries(s.derived(lockPIN))
	return nil
}

func (s *Store) saveLock() error {
	if s.lk.file == (lockFile{}) {
		return statefile.Remove(s.lockPath())
	}
	return writeJSONKeep(s.lockPath(), s.lk.file)
}

// pinDelay is the wait after so many wrong PINs in a row: ta.PINWaits',
// the schedule Kario's TA keeps too.
func pinDelay(failures int) time.Duration { return ta.PINDelay(failures) }

func validPIN(pin string) bool {
	if len(pin) < MinPIN || len(pin) > MaxPIN {
		return false
	}
	for _, r := range pin {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// wrongTry is the answer to the failures-th wrong PIN in a row.
func wrongTry(failures int) PINResult {
	d := pinDelay(failures)
	r := PINResult{Failures: failures, WaitMS: waitMS(d)}
	if d == 0 {
		for n := failures; pinDelay(n) == 0; n++ {
			r.Left++
		}
	}
	return r
}

// PINResult is how a PIN attempt went: OK (with a token), or how many were
// wrong in a row, how many more are free before a wait (Left), and how
// long to wait before the next (WaitMS).
type PINResult struct {
	OK       bool   `json:"ok"`
	Token    string `json:"token,omitempty"`
	Failures int    `json:"failures,omitempty"`
	Left     int    `json:"left,omitempty"`
	WaitMS   int64  `json:"wait_ms,omitempty"`
}

func waitMS(d time.Duration) int64 { return int64((d + time.Millisecond - 1) / time.Millisecond) }

// checkPIN has the backend check the PIN, the try counted and kept before
// the check (as an IP-Box cuts the power the moment a wrong one shows) and
// the waits enforced there, a right one's token made there for challenge
// (Backend.CheckPIN), and a right one opens the credential class
// (credentialPIN); call with lk.mu held.
func (s *Store) checkPIN(pin string, challenge uint64) (PINResult, error) {
	l := &s.lk
	now := l.now()
	if !validPIN(pin) {
		pin = ""
	}
	r, err := s.be.CheckPIN(s.derived(lockPIN), pin, PINRecord{Salt: l.file.Salt, Hash: l.file.Hash, Iter: l.file.Iter, User: l.file.User}, challenge)
	if err == nil && r.OK {
		l.pinAt, l.fpFails, l.fpLocked = now, 0, false
		s.credentialPIN(pin)
	}
	return r, err
}

// LockStatus is what the lock screen and Settings › Security show.
type LockStatus struct {
	PIN      bool  `json:"pin"`
	Failures int   `json:"failures,omitempty"`
	WaitMS   int64 `json:"wait_ms,omitempty"`
	// Sensor names the fingerprint sensor's backend ("" without one).
	Sensor     string   `json:"sensor,omitempty"`
	Fingers    []Finger `json:"fingers"`
	MaxFingers int      `json:"max_fingers"`
	// Blocked says why a fingerprint cannot unlock until the PIN is
	// entered: BlockedRestart, BlockedTimeout, BlockedLockout.
	Blocked string `json:"blocked,omitempty"`
	// Place is where the sensor is ("" or ui.FingerprintOKKey); Powered:
	// it is powered now.
	Place   string `json:"place,omitempty"`
	Powered bool   `json:"powered,omitempty"`
	// Security is where the keys and the templates are (ui.Security*).
	Security string `json:"security"`
	// Damaged: the PIN's file and its copy are damaged; PIN is set and no
	// PIN unlocks (ErrLockDamaged).
	Damaged bool `json:"damaged,omitempty"`
	// CredentialLocked: the credential class is (ErrCredentialLocked):
	// no fingerprints are known and the apps' keys do not answer until
	// the first right PIN. CredentialErr: why the last right PIN did not
	// open it or wrap its key under itself.
	CredentialLocked bool   `json:"credential_locked,omitempty"`
	CredentialErr    string `json:"credential_err,omitempty"`
	// Remade: the device's ID, where its key was made anew where there
	// had been one (RemadePath), which the Shell tells the user once.
	Remade string `json:"remade,omitempty"`
}

func (s *Store) LockStatus() LockStatus {
	s.lk.mu.Lock()
	defer s.lk.mu.Unlock()
	l := &s.lk
	tries := s.be.PINTries(s.derived(lockPIN))
	st := LockStatus{PIN: l.file.Hash != "" || l.damaged, Failures: tries.Failures, WaitMS: tries.WaitMS, MaxFingers: MaxFingers, Fingers: []Finger{},
		Blocked: l.blocked(), Security: s.be.Level(), Damaged: l.damaged}
	if locked, err := s.Credential(); locked || err != nil {
		st.CredentialLocked = locked
		if err != nil {
			st.CredentialErr = err.Error()
		}
	}
	if l.sensor != nil {
		st.Sensor, st.Place, st.Powered = l.sensor.Name(), l.place, l.powered
	}
	for _, f := range l.fp.Fingers {
		st.Fingers = append(st.Fingers, Finger{ID: f.ID, Name: f.Name})
	}
	if s.remade != nil {
		st.Remade = s.remade.DeviceID
	}
	return st
}

// VerifyLockPIN checks the PIN; a right one gives a token for the
// challenge (0 when the caller only unlocks).
func (s *Store) VerifyLockPIN(pin string, challenge uint64) (PINResult, error) {
	s.lk.mu.Lock()
	defer s.lk.mu.Unlock()
	switch {
	case s.lk.damaged:
		return PINResult{}, ErrLockDamaged
	case s.lk.file.Hash == "":
		return PINResult{}, ErrNoPIN
	}
	r, err := s.checkPIN(pin, challenge)
	if err != nil {
		return PINResult{}, err
	}
	return r, nil
}

// SetLockPIN sets the PIN, or changes it given the one in force (old). The
// credential class's key follows it (rewrap); that class still locked, it
// refuses (ErrCredentialLocked).
func (s *Store) SetLockPIN(old, pin string) (PINResult, error) {
	if !validPIN(pin) {
		return PINResult{}, ErrPINFormat
	}
	s.lk.mu.Lock()
	defer s.lk.mu.Unlock()
	l := &s.lk
	file := l.file
	switch {
	case l.damaged:
		return PINResult{}, ErrLockDamaged
	case l.file.Hash != "":
		if r, err := s.checkPIN(old, 0); err != nil || !r.OK {
			return r, err
		}
	default:
		old, file.User = "", random64()
	}
	if s.ce.locked.Load() {
		return PINResult{}, ErrCredentialLocked
	}
	rec, err := s.be.EnrollPIN(s.derived(lockPIN), pin, l.iter)
	if err != nil {
		return PINResult{}, err
	}
	file.Salt, file.Hash, file.Iter = rec.Salt, rec.Hash, rec.Iter
	if err := s.rewrap(old, pin, func() error { return s.putLock(file) }); err != nil {
		return PINResult{}, err
	}
	l.pinAt, l.fpFails, l.fpLocked = l.now(), 0, false
	return PINResult{OK: true}, nil
}

// putLock writes f as the PIN's file, and has it in force once written.
func (s *Store) putLock(f lockFile) error {
	prev := s.lk.file
	s.lk.file = f
	if err := s.saveLock(); err != nil {
		s.lk.file = prev
		return err
	}
	return nil
}

// ClearLockPIN removes the PIN given it, and every fingerprint with it (as
// Android and iOS do: a fingerprint only stands in for the PIN). The
// credential class's key goes under no PIN (rewrap), and the TA, where it
// checked the PIN, drops its verifier once the PIN's file has none.
func (s *Store) ClearLockPIN(old string) (PINResult, error) {
	s.lk.mu.Lock()
	defer s.lk.mu.Unlock()
	l := &s.lk
	switch {
	case l.damaged:
		return PINResult{}, ErrLockDamaged
	case l.file.Hash == "":
		return PINResult{}, ErrNoPIN
	}
	if r, err := s.checkPIN(old, 0); err != nil || !r.OK {
		return r, err
	}
	if s.ce.locked.Load() {
		return PINResult{}, ErrCredentialLocked
	}
	inTA := l.file.Hash == TEEPINHash
	if err := s.rewrap(old, "", func() error { return s.putLock(lockFile{}) }); err != nil {
		return PINResult{}, err
	}
	s.cancelOp()
	s.powerDown(0)
	l.enrolling, l.challenge = nil, 0
	l.fp = fingerFile{Set: newSetID(), Next: l.fp.Next}
	var forgot error
	if f, ok := s.be.(pinForgetter); ok && inTA {
		forgot = f.ForgetPIN(s.derived(lockPIN))
	}
	return PINResult{OK: true}, errors.Join(s.saveFingers(), forgot)
}
