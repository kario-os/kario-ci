package keystore

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/ui"
)

// TA is Kario's trusted application as the TEE backend uses it: ta.Client,
// a session over the TEE's driver.
type TA interface {
	Version() (protocol, algs uint32, err error)
	Generate(a ta.Alg, key uint32) ([]byte, error)
	PublicKey(a ta.Alg, key uint32) ([]byte, error)
	Sign(a ta.Alg, key uint32, msg []byte) ([]byte, error)
	Statement(nonce, deviceID, pubSM2 string) (statement, sig []byte, err error)
	Close() error
}

// TEE is how phone-keystored reaches the TEE: its driver's device, the
// TA's file, and the session with the TA through the device.
type TEE struct {
	Device, TAFile string
	Dial           func(device string) (TA, error)
}

// TEELimit is how long phone-keystored waits for the TEE's answer to a
// command (ta.ErrTimeout after it).
const TEELimit = 15 * time.Second

// OPTEE is OP-TEE's driver at device ("": none) and Kario's TA where
// tee-supplicant loads it from.
func OPTEE(device string) TEE {
	return TEE{Device: device, TAFile: filepath.Join("/lib/optee_armtz", ta.UUID+".ta"), Dial: func(device string) (TA, error) {
		c, err := ta.Dial(device, TEELimit)
		if err != nil {
			return nil, err
		}
		return c, nil
	}}
}

// NoSoftwareKey ends phone-keystored's error when the device key is in
// the TEE and the TEE does not serve it.
const NoSoftwareKey = "no software key takes its place"

// TEEReason begins SelectBackend's reason for the TEE backend.
const TEEReason = "the Ed25519 device key in the TEE (Kario's TA)"

// DeviceTEEPath records that the Ed25519 device key is in Kario's TA,
// and its public half: from then on phone-keystored opens the state dir
// with the TEE backend or not at all.
func DeviceTEEPath(stateDir string) string {
	return filepath.Join(stateDir, "keystore", "device-tee.json")
}

// deviceTEE is DeviceTEEPath's record: the TA, and the device key's public
// half (base64) once the TA has made it.
type deviceTEE struct {
	TA  string `json:"ta"`
	Pub string `json:"pub,omitempty"`
}

// SelectBackend is the backend phone-keystored opens the state dir with,
// and why (31-lock-and-biometrics.md §12.7). A phone whose device key is
// in the TA (DeviceTEEPath) gets the TEE backend, or an error when the TA
// does not answer: never a software key in its place, which would be
// another device than the one certified. A phone with a software device
// key keeps the software backend. A phone with no device key yet gets the
// TEE backend when the TA's file and the TEE's driver are there and the TA
// answers (protocol 1.x, Ed25519), the software backend otherwise.
func SelectBackend(stateDir string, t TEE) (Backend, string, error) {
	rec := DeviceTEEPath(stateDir)
	if _, err := os.Stat(rec); err == nil {
		c, err := t.open()
		if err != nil {
			return nil, "", fmt.Errorf("the device key is in the TEE (%s), which does not answer: %w; %s", rec, err, NoSoftwareKey)
		}
		return newTEE(stateDir, c), TEEReason + ", as " + rec + " records", nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, "", err
	}
	if _, err := os.Stat(DeviceKeyPath(stateDir)); err == nil {
		return NewSoftware(stateDir), "software: the device key is keystore/device.key", nil
	}
	if t.TAFile == "" || t.Device == "" {
		return NewSoftware(stateDir), "software: no TEE", nil
	}
	if _, err := os.Stat(t.TAFile); err != nil {
		return NewSoftware(stateDir), "software: no Kario TA: " + err.Error(), nil
	}
	if _, err := os.Stat(t.Device); err != nil {
		return NewSoftware(stateDir), "software: no TEE driver: " + err.Error(), nil
	}
	c, err := t.open()
	if err != nil {
		return NewSoftware(stateDir), "software: the TEE's TA does not answer: " + err.Error(), nil
	}
	return newTEE(stateDir, c), TEEReason + ", a new phone", nil
}

// OpenSelected is OpenWith SelectBackend's backend, and why that one. A
// phone whose device key is in the TEE and does not open is an error
// ending in NoSoftwareKey.
func OpenSelected(stateDir string, t TEE) (*Store, string, error) {
	be, why, err := SelectBackend(stateDir, t)
	if err != nil {
		return nil, "", err
	}
	s, err := OpenWith(stateDir, be)
	if err != nil && be.DeviceLevel("") == ui.SecurityTEE {
		if c, ok := be.(io.Closer); ok {
			c.Close()
		}
		return nil, why, fmt.Errorf("%w; %s", err, NoSoftwareKey)
	}
	return s, why, err
}

// DeviceLevel is where the backend keeps the device key of alg's chain
// (Backend.DeviceLevel).
func (s *Store) DeviceLevel(alg string) string { return s.be.DeviceLevel(alg) }

// open is a session with a TA that speaks protocol 1.x and keeps Ed25519
// keys, the Ed25519 chain's.
func (t TEE) open() (TA, error) {
	if t.Dial == nil {
		return nil, errors.New("no TEE")
	}
	c, err := t.Dial(t.Device)
	if err != nil {
		return nil, err
	}
	proto, algs, err := c.Version()
	switch {
	case err != nil:
	case proto>>16 != ta.Protocol>>16:
		err = fmt.Errorf("the TA speaks protocol %d.%d, phone-keystored %d.x", proto>>16, proto&0xffff, ta.Protocol>>16)
	case !ta.Offers(algs, ta.Ed25519):
		err = fmt.Errorf("this TEE offers the TA no Ed25519 (algorithms %#x)", algs)
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// teeBackend is the backend of a phone whose Ed25519 device key is in
// Kario's TA: generated there, signing there (attestations, app keys'
// certificates; the messages, ProvisionMsg among them, composed here as
// in software, so none may begin with ta.StatementTag, which the TA's SIGN
// refuses), its public half recorded in DeviceTEEPath. The rest (the
// SM2 and P-256 device keys, app keys, push keys, sealing, the PINs) is
// the software backend's, its derived secrets from SeedPath's seed: its
// level is software, and only the Ed25519 chain's device key is tee.
type teeBackend struct {
	*software
	ta  TA
	pub ed25519.PublicKey
	// made: DeviceKey had the TA generate the key.
	made bool
}

func newTEE(stateDir string, c TA) *teeBackend {
	return &teeBackend{software: &software{dir: stateDir}, ta: c}
}

func (t *teeBackend) DeviceLevel(alg string) string {
	if alg == "" {
		return ui.SecurityTEE
	}
	return t.software.DeviceLevel(alg)
}

// DeviceKey is the TA's Ed25519 device key: made there when the record
// has none, the record written first, so a power cut in between leaves a
// phone that comes back to the TA. The TA's key must be the one recorded:
// a key lost or replaced in the TEE is an error, never a new identity.
func (t *teeBackend) DeviceKey(alg string) ([]byte, bool, error) {
	if alg != "" {
		return t.software.DeviceKey(alg)
	}
	path := DeviceTEEPath(t.dir)
	rec := deviceTEE{TA: ta.UUID}
	if raw, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(raw, &rec); err != nil || rec.TA != ta.UUID {
			return nil, false, fmt.Errorf("corrupt %s", path)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, false, err
	} else if err := writeJSON(path, rec); err != nil {
		return nil, false, err
	}
	pub, err := t.ta.PublicKey(ta.Ed25519, ta.KeyDevice)
	if ta.IsResult(err, ta.ResultItemNotFound) && rec.Pub == "" {
		pub, err = t.ta.Generate(ta.Ed25519, ta.KeyDevice)
		t.made = err == nil
	}
	switch {
	case ta.IsResult(err, ta.ResultItemNotFound):
		return nil, false, fmt.Errorf("the TEE has lost the device key %s records (%s): a new one would be another device", path, rec.Pub)
	case err != nil:
		return nil, false, fmt.Errorf("the TEE's device key: %w", err)
	case rec.Pub != "" && rec.Pub != b64.EncodeToString(pub):
		return nil, false, fmt.Errorf("the TEE holds another device key (%s) than the one %s records (%s)", b64.EncodeToString(pub), path, rec.Pub)
	}
	fresh := rec.Pub == ""
	if fresh {
		rec.Pub = b64.EncodeToString(pub)
		if err := writeJSON(path, rec); err != nil {
			return nil, false, err
		}
	}
	t.pub = pub
	return pub, fresh, t.external(pub, t.taSign)
}

// taSign is the TA's signature with the Ed25519 device key, checked
// against its public half.
func (t *teeBackend) taSign(msg []byte) ([]byte, error) {
	sig, err := t.ta.Sign(ta.Ed25519, ta.KeyDevice, msg)
	if err != nil {
		return nil, fmt.Errorf("the TEE's device key: %w", err)
	}
	if !ed25519.Verify(t.pub, msg, sig) {
		return nil, errors.New("the TEE's signature does not verify with its device key")
	}
	return sig, nil
}

// teeStatement is the TA's statement of csr's keys for nonce, checked: the
// statement the TA composed is TEEStatement with this device key and the
// TA's UUID, and it verifies.
func (t *teeBackend) teeStatement(nonce string, csr CSR) (*TEEEvidence, error) {
	st, sig, err := t.ta.Statement(nonce, csr.DeviceID, csr.DevicePubSM2)
	if err != nil {
		return nil, fmt.Errorf("the TEE's statement: %w", err)
	}
	if want := TEEStatement(nonce, csr, ta.UUID); !bytes.Equal(st, want) {
		return nil, fmt.Errorf("the TA stated %q, not %q", st, want)
	}
	ev := &TEEEvidence{Format: TEEFormat, TA: ta.UUID, Sig: b64.EncodeToString(sig)}
	if err := VerifyTEEStatement(nonce, csr, ev); err != nil {
		return nil, err
	}
	return ev, nil
}

// TEEEvidence is the TA's statement of the device's keys for nonce, where
// the Ed25519 device key is in the TEE; nil where it is in software, which
// has no such evidence.
func (s *Store) TEEEvidence(nonce string) (*TEEEvidence, error) {
	t, ok := s.be.(*teeBackend)
	if !ok {
		return nil, nil
	}
	if strings.Contains(nonce, "|") {
		return nil, errors.New(`a TEE statement's nonce cannot hold "|"`)
	}
	id, pub, pubSM2 := s.CSR()
	s.mu.Lock()
	defer s.mu.Unlock()
	return t.teeStatement(nonce, CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2})
}

// Close ends the session with the TA.
func (t *teeBackend) Close() error { return t.ta.Close() }
