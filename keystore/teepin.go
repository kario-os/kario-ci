package keystore

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"time"

	"github.com/kario-os/kario/keystore/ta"
)

// The PINs Kario's TA checks (protocol 1.4, 43-phone-partitions.md §11.5,
// 31-lock-and-biometrics.md §12.7): the lock screen's, the payment PIN and
// the parental PIN, each in a domain of its own (pinClass), stretched here
// as the software backend stretches them (hashPIN, peppered from the
// seed), the verifier the TA's alone, in its RPMB storage, where the TA
// counts the wrong tries and refuses a try during the wait after one; the
// PIN's file keeps the salt and rounds, and TEEPINHash for the hash:
// nothing a copy of the data partition could check a guess against. The
// credential class's blob, under the lock PIN, counts its tries in the TA
// too, in its own domain, where from protocol 1.6 the TA enrolls no
// verifier: no right check of one the REE knows takes that count back. A
// PIN enrolled before (a hash in its file) stays the software backend's
// until it is set again, and so does the payment PIN's factory default,
// recorded as such. A domain keeps its count when a verifier is enrolled
// in it again, so the parental PIN's reset, which follows no right PIN,
// moves it to a new one (ReplacePIN).

// TEEPINHash is a PIN record's Hash where Kario's TA keeps its verifier.
const TEEPINHash = "tee"

// teePINs are the PINs the TA checks, by label.
var teePINs = map[string]bool{lockPIN: true, paymentPIN: true, parentalPIN: true}

// PINTA is Kario's TA's PINs: protocol 1.4's commands (ta.Client).
type PINTA interface {
	PINEnroll(class, pin []byte) error
	PINCheck(class, pin []byte) (failures int, wait time.Duration, err error)
	PINTries(class []byte) (failures int, wait time.Duration, err error)
}

// TEELockClass is the lock screen PIN's class as Kario's TA takes it for
// stateDir, under its data salt now: the selftest's, to reach its record.
// TEEPayClass and TEEParentClass are the payment PIN's and the parental
// PIN's, the latter in the domain its last reset gave it.
func TEELockClass(stateDir string) ([]byte, error) { return teePINClass(stateDir, lockPIN) }

func TEEPayClass(stateDir string) ([]byte, error) { return teePINClass(stateDir, paymentPIN) }

func TEEParentClass(stateDir string) ([]byte, error) { return teePINClass(stateDir, parentalPIN) }

func teePINClass(stateDir, label string) ([]byte, error) {
	salt, err := os.ReadFile(DataSaltPath(stateDir))
	if err != nil {
		return nil, err
	}
	rec, err := loadDeviceTEE(DeviceTEEPath(stateDir))
	if err != nil {
		return nil, err
	}
	return pinClass(Derived{Label: label, Salt: salt}, rec.Renewed), nil
}

// pinClass is the class of k's PIN as the TA takes it: teeClass's, the
// label followed by the nonce renewed has for it, of the domain its last
// reset gave it (ReplacePIN).
func pinClass(k Derived, renewed map[string]string) []byte {
	if n := renewed[k.Label]; n != "" {
		k.Label += "/" + n
	}
	return teeClass(k)
}

// classOf is k's PIN's class as DeviceTEEPath's record has it now.
func (t *teeBackend) classOf(k Derived) ([]byte, error) {
	rec, err := loadDeviceTEE(DeviceTEEPath(t.dir))
	if err != nil {
		return nil, err
	}
	return pinClass(k, rec.Renewed), nil
}

// PINForgetTA is protocol 1.5's command that drops a PIN's verifier
// (ta.Client).
type PINForgetTA interface {
	PINForget(class []byte) error
}

// pinForgetter is a backend that keeps a PIN's verifier where its file
// does not (the TEE's), to drop when the PIN goes.
type pinForgetter interface {
	ForgetPIN(k Derived) error
}

// pinReplacer is a backend whose PIN may need a new domain for a reset
// (ReplacePIN); EnrollPIN elsewhere.
type pinReplacer interface {
	ReplacePIN(k Derived, pin string, iter int) (PINRecord, error)
}

// pinTA is the TA where it checks k's PIN, nil where the software
// backend does.
func (t *teeBackend) pinTA(k Derived) PINTA {
	p, ok := t.ta.(PINTA)
	if !ok || !teePINs[k.Label] || t.proto < ta.PINProtocol {
		return nil
	}
	return p
}

// EnrollPIN has the TA keep the verifier of k's PIN, its domain recorded
// first (keepDomain). The count of the wrong tries stays the TA's as it
// is: a new PIN follows a right one, which cleared it.
func (t *teeBackend) EnrollPIN(k Derived, pin string, iter int) (PINRecord, error) {
	p := t.pinTA(k)
	if p == nil {
		return t.software.EnrollPIN(k, pin, iter)
	}
	class, err := t.classOf(k)
	if err != nil {
		return PINRecord{}, err
	}
	if err := t.keepDomain(class); err != nil {
		return PINRecord{}, err
	}
	return t.enroll(p, k, class, pin, iter)
}

// ReplacePIN is EnrollPIN in a new domain of k's PIN, for a reset that
// follows no right PIN (the parental PIN's, through the parent's
// account): the TA keeps a domain's count and the wait after it when a
// verifier is enrolled there again. The old domain's verifier is dropped
// first (ForgetPIN), so the PIN before opens nothing from then on; the new
// domain's nonce and the domain are recorded before the TA keeps anything
// of it. The old domain, current no more, ends with its count at
// phone-keystored's next start (EndInstallations, as root: DATA_DESTROY is
// root's alone).
func (t *teeBackend) ReplacePIN(k Derived, pin string, iter int) (PINRecord, error) {
	p := t.pinTA(k)
	if p == nil {
		return t.software.EnrollPIN(k, pin, iter)
	}
	if err := t.ForgetPIN(k); err != nil {
		return PINRecord{}, err
	}
	nonce := make([]byte, 8)
	if _, err := rand.Read(nonce); err != nil {
		return PINRecord{}, err
	}
	path := DeviceTEEPath(t.dir)
	rec, err := loadDeviceTEE(path)
	if err != nil {
		return PINRecord{}, err
	}
	if rec.Renewed == nil {
		rec.Renewed = map[string]string{}
	}
	rec.Renewed[k.Label] = hex.EncodeToString(nonce)
	class := pinClass(k, rec.Renewed)
	rec.Data = append(rec.Data, hex.EncodeToString(ta.DataDomain(class)))
	if err := writeJSON(path, rec); err != nil {
		return PINRecord{}, err
	}
	return t.enroll(p, k, class, pin, iter)
}

// enroll stretches pin under a new salt and has p keep its verifier in
// class, k's PIN's, the software backend's count of it forgotten.
func (t *teeBackend) enroll(p PINTA, k Derived, class []byte, pin string, iter int) (PINRecord, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return PINRecord{}, err
	}
	stretched := hashPIN(t.secret(k), pin, salt, iter)
	defer clear(stretched)
	if err := p.PINEnroll(class, stretched); err != nil {
		return PINRecord{}, fmt.Errorf("the TA's PIN: %w", err)
	}
	if err := t.software.forgetTries(k.Label); err != nil {
		return PINRecord{}, err
	}
	return PINRecord{Salt: hex.EncodeToString(salt), Hash: TEEPINHash, Iter: iter}, nil
}

// ForgetPIN has the TA drop the verifier of k's PIN, removed: its count
// stays there until a right try or the domain's end (ta.CmdPINForget). A
// TA before protocol 1.5 keeps it until the PIN is set again or a factory
// reset ends the domain.
func (t *teeBackend) ForgetPIN(k Derived) error {
	f, ok := t.ta.(PINForgetTA)
	if t.pinTA(k) == nil || !ok || t.proto < ta.ForgetProtocol {
		return nil
	}
	class, err := t.classOf(k)
	if err != nil {
		return err
	}
	if err := f.PINForget(class); err != nil {
		return fmt.Errorf("the TA's verifier of %s: %w", k.Label, err)
	}
	return nil
}

// CheckPIN has the TA check a PIN it keeps, the try counted there; the
// waits are the TA's (ta.PINWaits), started again when the phone
// restarts.
func (t *teeBackend) CheckPIN(k Derived, pin string, rec PINRecord, challenge uint64) (PINResult, error) {
	if rec.Hash != TEEPINHash {
		return t.software.CheckPIN(k, pin, rec, challenge)
	}
	p := t.pinTA(k)
	if p == nil {
		return PINResult{}, fmt.Errorf("Kario's TA keeps %s's verifier, and this one (protocol %d.%d) checks no PIN", k.Label, t.proto>>16, t.proto&0xffff)
	}
	salt, err := hex.DecodeString(rec.Salt)
	if err != nil || len(salt) == 0 {
		return PINResult{}, fmt.Errorf("corrupt PIN record of %s", k.Label)
	}
	class, err := t.classOf(k)
	if err != nil {
		return PINResult{}, err
	}
	stretched := hashPIN(t.secret(k), pin, salt, rec.Iter)
	defer clear(stretched)
	n, wait, err := p.PINCheck(class, stretched)
	if err != nil {
		return PINResult{}, fmt.Errorf("the TA's check of %s: %w", k.Label, err)
	}
	if n > 0 {
		r := PINResult{Failures: n, WaitMS: waitMS(wait)}
		if wait == 0 {
			r.Left = wrongTry(n).Left
		}
		return r, nil
	}
	r := PINResult{OK: true}
	if typ := pinAuth[k.Label]; typ != 0 {
		r.Token = t.mint(AuthToken{Challenge: challenge, User: rec.User, Type: typ})
	}
	return r, nil
}

// PINTries is the larger of the software backend's count and the TA's,
// and of their waits: a PIN enrolled in either.
func (t *teeBackend) PINTries(k Derived) PINResult {
	r := t.software.PINTries(k)
	p := t.pinTA(k)
	if p == nil {
		return r
	}
	class, err := t.classOf(k)
	if err != nil {
		return r
	}
	n, wait, err := p.PINTries(class)
	if err != nil {
		return r
	}
	r.Failures = max(r.Failures, n)
	r.WaitMS = max(r.WaitMS, waitMS(wait))
	return r
}
