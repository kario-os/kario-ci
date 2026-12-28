package keystore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/hal/fingerprint"
	"github.com/kario-os/kario/ui"
)

// Fingerprints, matched by the backend as the TEE would (Backend.Match):
// the templates never leave this service (on disk they are sealed with a
// key derived from the device key), and a match yields the backend's
// AuthToken, never the template. The rules are
// Android's and iOS's: at most MaxFingers fingers; FingerFailLimit failed
// matches in a row and the PIN is needed before the next try; after a
// restart, and PINEvery after the PIN was last entered, the first unlock
// needs the PIN; enrolling needs a fresh PIN token; removing the PIN
// removes the fingers. Each change to the set of fingers gives it a new
// ID, and biometric-bound keys made under the old one stop working. The
// sensor is powered only while an operation waits for a finger.

const (
	MaxFingers      = 5
	FingerFailLimit = 5
	PINEvery        = 48 * time.Hour
	maxFingerName   = 32
	// A PIN token opens enrolling for enrolTokenFor (Android: 10 minutes);
	// a match allows one biometric signature within bioTokenFor, and the
	// payment PIN one signature with its key as briefly (Backend.SignApp).
	enrolTokenFor = 10 * time.Minute
	bioTokenFor   = 30 * time.Second
	// The sensor stays powered sensorLinger after an operation ended by
	// itself (a match, a miss): a prompt asks again at once after a miss.
	// Cancelling powers it down at once, and so does every end in the OK
	// key, where each press of OK touches the sensor.
	sensorLinger = 1500 * time.Millisecond
)

// Why a fingerprint needs the PIN first.
const (
	BlockedRestart = "restart"
	BlockedTimeout = "timeout"
	BlockedLockout = "lockout"
)

var (
	ErrNoSensor       = errors.New("no_sensor")
	ErrNoFingerprints = errors.New("no_fingerprints")
	ErrTooManyFingers = errors.New("too_many_fingerprints")
	ErrNoEnrolment    = errors.New("no enrolment in progress")
	ErrPINRequired    = errors.New("pin_required")
	ErrFingerName     = errors.New("a fingerprint's name is 1 to 32 characters")
	// ErrPromptOnly: a sensor in the OK key matches only for a key
	// operation the system's prompt asked for, never to unlock.
	ErrPromptOnly = errors.New("prompt_only")
	errCancelled  = errors.New(ui.ErrCancelled)
)

// Finger is an enrolled finger as others see it: no template.
type Finger struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// fingerFile is fingerprints.json, of the credential class (layout.go).
type fingerFile struct {
	Set     string      `json:"set"`
	Next    int         `json:"next,omitempty"`
	Fingers []fingerRec `json:"fingers,omitempty"`
}

type fingerRec struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Template string `json:"template"`
}

func newSetID() string { return fmt.Sprintf("%016x", random64()) }

func (s *Store) fingerPath() string { return inClass(s.dir, datacrypt.CE, "fingerprints.json") }

func (s *Store) loadFingers() error {
	raw, err := os.ReadFile(s.fingerPath())
	if errors.Is(err, os.ErrNotExist) {
		s.lk.fp = fingerFile{Set: newSetID()}
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, &s.lk.fp)
}

func (s *Store) saveFingers() error { return writeJSON(s.fingerPath(), s.lk.fp) }

func (s *Store) seal(t fingerprint.Template) (string, error) {
	sealed, err := s.be.Seal(s.derived("kario-fingerprint-templates"), t, nil)
	if err != nil {
		return "", err
	}
	return b64.EncodeToString(sealed), nil
}

// SetSensor gives the keystore its sensor (nil: none), powered down until
// an operation waits for a finger.
func (s *Store) SetSensor(sensor fingerprint.Sensor) error {
	s.lk.mu.Lock()
	defer s.lk.mu.Unlock()
	s.cancelOp()
	s.powerDown(0)
	s.lk.sensor, s.lk.powered = sensor, false
	if sensor == nil {
		return nil
	}
	return sensor.SetPower(false)
}

// SetSensorPlace says where the sensor is: "" (a sensor of its own, on the
// back, side or front) or ui.FingerprintOKKey.
func (s *Store) SetSensorPlace(place string) error {
	if place != "" && place != ui.FingerprintOKKey {
		return fmt.Errorf("no fingerprint sensor place %q", place)
	}
	s.lk.mu.Lock()
	defer s.lk.mu.Unlock()
	s.lk.place = place
	return nil
}

// powerUp powers the sensor for an operation; call with lk.mu held.
func (s *Store) powerUp() error {
	l := &s.lk
	l.powerGen++
	if l.powered {
		return nil
	}
	if err := l.sensor.SetPower(true); err != nil {
		return fmt.Errorf("powering the fingerprint sensor: %w", err)
	}
	l.powered = true
	return nil
}

// powerDown powers the sensor down after a while (0: at once), unless an
// operation started by then; call with lk.mu held.
func (s *Store) powerDown(after time.Duration) {
	l := &s.lk
	l.powerGen++
	if !l.powered || l.sensor == nil {
		return
	}
	if after > 0 {
		gen := l.powerGen
		time.AfterFunc(after, func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.powerGen == gen && l.op == nil {
				s.powerDown(0)
			}
		})
		return
	}
	l.powered = false
	_ = l.sensor.SetPower(false)
}

// blocked: why a fingerprint needs the PIN first, "" if it does not; call
// with lk.mu held.
func (l *lockState) blocked() string {
	switch {
	case l.fpLocked:
		return BlockedLockout
	case l.pinAt.IsZero():
		return BlockedRestart
	case l.now().Sub(l.pinAt) > PINEvery:
		return BlockedTimeout
	}
	return ""
}

// startOp makes ctx the sensor's operation, cancelling the one before, and
// powers the sensor; call with lk.mu held.
func (s *Store) startOp(ctx context.Context) (context.Context, int, error) {
	s.cancelOp()
	if err := s.powerUp(); err != nil {
		return nil, 0, err
	}
	ctx, cancel := context.WithCancel(ctx)
	s.lk.opSeq++
	s.lk.op = cancel
	return ctx, s.lk.opSeq, nil
}

func (s *Store) cancelOp() {
	if s.lk.op != nil {
		s.lk.op()
		s.lk.op = nil
	}
}

func (s *Store) endOp(seq int) {
	if s.lk.opSeq == seq {
		s.cancelOp()
		if s.lk.place == ui.FingerprintOKKey {
			s.powerDown(0)
		} else {
			s.powerDown(s.lk.linger)
		}
	}
}

// CancelSensor ends what the sensor is doing: a wait for a match, an
// enrolment (which is dropped); the sensor is powered down.
func (s *Store) CancelSensor() {
	s.lk.mu.Lock()
	defer s.lk.mu.Unlock()
	s.cancelOp()
	s.powerDown(0)
	s.lk.enrolling = nil
}

func validFingerName(name string) bool {
	n := utf8.RuneCountInString(name)
	return n > 0 && n <= maxFingerName && utf8.ValidString(name) && strings.TrimSpace(name) != "" &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

// EnrollChallenge starts the way to enrolling: the PIN is to be verified
// against this challenge (VerifyLockPIN), and its token handed to
// EnrollBegin or RemoveFinger within 10 minutes.
func (s *Store) EnrollChallenge() (uint64, error) {
	s.lk.mu.Lock()
	defer s.lk.mu.Unlock()
	if s.lk.file.Hash == "" {
		return 0, ErrNoPIN
	}
	s.lk.challenge, s.lk.challengeAt = random64(), s.lk.now()
	return s.lk.challenge, nil
}

// checkPINToken: a PIN token for the enrolment challenge, fresh; call with
// lk.mu held.
func (s *Store) checkPINToken(token string) error {
	t, age, err := s.be.CheckToken(token)
	switch {
	case err != nil:
		return err
	case t.Type != AuthPIN || s.lk.challenge == 0 || t.Challenge != s.lk.challenge || t.User != s.lk.file.User:
		return ErrBadToken
	case age > enrolTokenFor || s.lk.now().Sub(s.lk.challengeAt) > enrolTokenFor:
		return fmt.Errorf("%w: expired", ErrBadToken)
	}
	return nil
}

// EnrollBegin starts enrolling a finger under the name; it returns how
// many touches it takes.
func (s *Store) EnrollBegin(token, name string) (int, error) {
	s.lk.mu.Lock()
	defer s.lk.mu.Unlock()
	l := &s.lk
	switch {
	case l.sensor == nil:
		return 0, ErrNoSensor
	case l.file.Hash == "":
		return 0, ErrNoPIN
	case s.ce.locked.Load():
		return 0, ErrCredentialLocked
	case len(l.fp.Fingers) >= MaxFingers:
		return 0, ErrTooManyFingers
	case !validFingerName(name):
		return 0, ErrFingerName
	}
	if err := s.checkPINToken(token); err != nil {
		return 0, err
	}
	s.cancelOp()
	l.enrolling, l.enrolName, l.enrolDone = l.sensor.Enroll(), name, 0
	return l.enrolling.Steps(), nil
}

// EnrollStep is one touch of an enrolment; Finger is set once it is done.
type EnrollStep struct {
	Done     int     `json:"done"`
	Steps    int     `json:"steps"`
	Rejected string  `json:"rejected,omitempty"`
	Finger   *Finger `json:"finger,omitempty"`
}

// match has the backend find the enrolled finger the sample is (nil for
// none), and the token it made of the match for challenge; call with lk.mu
// held.
func (s *Store) match(sample fingerprint.Sample, challenge uint64) (*fingerRec, string, error) {
	fingers := make([]SealedFinger, 0, len(s.lk.fp.Fingers))
	for _, f := range s.lk.fp.Fingers {
		if raw, err := b64.DecodeString(f.Template); err == nil {
			fingers = append(fingers, SealedFinger{ID: uint64(f.ID), Template: raw})
		}
	}
	id, token, err := s.be.Match(s.derived("kario-fingerprint-templates"), s.lk.sensor.Match, sample, fingers, challenge, s.lk.file.User)
	if err != nil || id == 0 {
		return nil, "", err
	}
	for i := range s.lk.fp.Fingers {
		if f := &s.lk.fp.Fingers[i]; uint64(f.ID) == id {
			return f, token, nil
		}
	}
	return nil, "", fmt.Errorf("the backend matched fingerprint %d, which is not enrolled", id)
}

// EnrollNext waits for the next touch of the enrolment.
func (s *Store) EnrollNext(ctx context.Context) (EnrollStep, error) {
	s.lk.mu.Lock()
	l := &s.lk
	e, sensor := l.enrolling, l.sensor
	if e == nil || sensor == nil {
		s.lk.mu.Unlock()
		return EnrollStep{}, ErrNoEnrolment
	}
	ctx, seq, err := s.startOp(ctx)
	if err != nil {
		s.lk.mu.Unlock()
		return EnrollStep{}, err
	}
	s.lk.mu.Unlock()
	sample, err := sensor.Capture(ctx)
	s.lk.mu.Lock()
	defer s.lk.mu.Unlock()
	s.endOp(seq)
	if err != nil || l.enrolling != e {
		return EnrollStep{}, errCancelled
	}
	step := EnrollStep{Done: l.enrolDone, Steps: e.Steps()}
	if l.enrolDone == 0 {
		f, _, err := s.match(sample, 0)
		if err != nil {
			return EnrollStep{}, err
		}
		if f != nil {
			step.Rejected = fingerprint.RejectEnrolled
			return step, nil
		}
	}
	p := e.Add(sample)
	l.enrolDone = p.Done
	step.Done, step.Rejected = p.Done, p.Rejected
	if p.Done < p.Steps {
		return step, nil
	}
	sealed, err := s.seal(e.Template())
	if err != nil {
		return EnrollStep{}, err
	}
	l.fp.Next++
	f := fingerRec{ID: l.fp.Next, Name: l.enrolName, Template: sealed}
	l.fp.Fingers = append(l.fp.Fingers, f)
	l.fp.Set = newSetID()
	l.enrolling = nil
	if err := s.saveFingers(); err != nil {
		return EnrollStep{}, err
	}
	step.Finger = &Finger{ID: f.ID, Name: f.Name}
	return step, nil
}

// RenameFinger gives an enrolled finger another name.
func (s *Store) RenameFinger(id int, name string) error {
	if !validFingerName(name) {
		return ErrFingerName
	}
	s.lk.mu.Lock()
	defer s.lk.mu.Unlock()
	if s.ce.locked.Load() {
		return ErrCredentialLocked
	}
	for i := range s.lk.fp.Fingers {
		if s.lk.fp.Fingers[i].ID == id {
			s.lk.fp.Fingers[i].Name = name
			return s.saveFingers()
		}
	}
	return fmt.Errorf("no fingerprint %d", id)
}

// RemoveFinger deletes an enrolled finger, given a PIN token as for
// enrolling.
func (s *Store) RemoveFinger(token string, id int) error {
	s.lk.mu.Lock()
	defer s.lk.mu.Unlock()
	if s.ce.locked.Load() {
		return ErrCredentialLocked
	}
	if err := s.checkPINToken(token); err != nil {
		return err
	}
	for i, f := range s.lk.fp.Fingers {
		if f.ID == id {
			s.lk.fp.Fingers = append(s.lk.fp.Fingers[:i], s.lk.fp.Fingers[i+1:]...)
			s.lk.fp.Set = newSetID()
			return s.saveFingers()
		}
	}
	return fmt.Errorf("no fingerprint %d", id)
}

// AuthResult is how a touch went: a match (with a token), or not, how many
// failed in a row and whether that disabled fingerprints until the PIN.
type AuthResult struct {
	Match    bool   `json:"match"`
	Finger   int    `json:"finger,omitempty"`
	Token    string `json:"token,omitempty"`
	Failures int    `json:"failures,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

// Authenticate waits for a touch and matches it. With app and alias the
// match is for one signature with that biometric-bound key (ConfirmBio),
// which is checked first: a key the fingers changed since is invalidated.
// A sensor in the OK key matches only so.
func (s *Store) Authenticate(ctx context.Context, app, alias string) (AuthResult, error) {
	s.lk.mu.Lock()
	l := &s.lk
	switch {
	case l.sensor == nil:
		s.lk.mu.Unlock()
		return AuthResult{}, ErrNoSensor
	case s.ce.locked.Load():
		s.lk.mu.Unlock()
		return AuthResult{}, ErrCredentialLocked
	case l.file.Hash == "" || len(l.fp.Fingers) == 0:
		s.lk.mu.Unlock()
		return AuthResult{}, ErrNoFingerprints
	case app == "" && l.place == ui.FingerprintOKKey:
		s.lk.mu.Unlock()
		return AuthResult{}, ErrPromptOnly
	}
	if why := l.blocked(); why != "" {
		s.lk.mu.Unlock()
		return AuthResult{}, fmt.Errorf("%w:%s", ErrPINRequired, why)
	}
	if app != "" {
		if err := s.bioKeyUsable(app, alias, l.fp.Set); err != nil {
			s.lk.mu.Unlock()
			return AuthResult{}, err
		}
	}
	sensor := l.sensor
	ctx, seq, err := s.startOp(ctx)
	if err != nil {
		s.lk.mu.Unlock()
		return AuthResult{}, err
	}
	s.lk.mu.Unlock()
	sample, err := sensor.Capture(ctx)
	s.lk.mu.Lock()
	defer s.lk.mu.Unlock()
	s.endOp(seq)
	if err != nil {
		return AuthResult{}, errCancelled
	}
	if why := l.blocked(); why != "" {
		return AuthResult{}, fmt.Errorf("%w:%s", ErrPINRequired, why)
	}
	// An unlock's match is for no operation, as an unlock's PIN token
	// (challenge 0): the backend signs with no key on it.
	var challenge uint64
	if app != "" {
		challenge = random64()
	}
	f, token, err := s.match(sample, challenge)
	if err != nil {
		return AuthResult{}, err
	}
	if f == nil {
		l.fpFails++
		l.fpLocked = l.fpFails >= FingerFailLimit
		return AuthResult{Failures: l.fpFails, Disabled: l.fpLocked}, nil
	}
	l.fpFails = 0
	if app != "" {
		l.bioOps[app+"\x00"+alias] = bioOp{challenge: challenge, at: l.now()}
	}
	return AuthResult{Match: true, Finger: f.ID, Token: token}, nil
}
