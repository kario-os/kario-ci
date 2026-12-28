package keystore

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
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
	// Required: where the TA's file is there, a phone with no device key
	// yet gets the TEE backend or an error ending in NoSoftwareKey, never
	// the software backend: phone-datakeys, which chooses first on a
	// board whose data is encrypted and wraps the data keys under its
	// choice for good.
	Required bool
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

// deviceTEE is DeviceTEEPath's record: the TA, the device key's public
// half (base64) once the TA has made it, the P-256 device key's (base64,
// the uncompressed point) once the TA has made that one, and the domains
// of the data classes whose keys the TA may keep for this state directory
// (ta.DataDomain, hex; teeBackend.dataDomains). Renewed: the PINs a reset
// moved to a new domain (ReplacePIN), by label, the nonce of their class
// since (pinClass), hex.
type deviceTEE struct {
	TA      string            `json:"ta"`
	Pub     string            `json:"pub,omitempty"`
	P256    string            `json:"p256,omitempty"`
	Data    []string          `json:"data,omitempty"`
	Renewed map[string]string `json:"renewed,omitempty"`
}

// SelectBackend is the backend phone-keystored opens the state dir with,
// and why (31-lock-and-biometrics.md §12.7). A phone whose device key is
// in the TA (DeviceTEEPath) gets the TEE backend, or an error when the TA
// does not answer: never a software key in its place, which would be
// another device than the one certified. A phone with a software device
// key keeps the software backend. A phone with no device key yet gets the
// TEE backend when the TA's file and the TEE's driver are there and the TA
// answers (protocol 1.x, Ed25519), the software backend otherwise; with
// t.Required, an error where the TA's file is there and the rest is not.
func SelectBackend(stateDir string, t TEE) (Backend, string, error) {
	rec := DeviceTEEPath(stateDir)
	if _, err := os.Stat(rec); err == nil {
		c, proto, algs, err := t.open()
		if err != nil {
			return nil, "", fmt.Errorf("the device key is in the TEE (%s), which does not answer: %w; %s", rec, err, NoSoftwareKey)
		}
		return newTEE(stateDir, c, proto, algs), TEEReason + ", as " + rec + " records", nil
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
		return t.fallBack(stateDir, "no TEE driver: "+err.Error())
	}
	c, proto, algs, err := t.open()
	if err != nil {
		return t.fallBack(stateDir, "the TEE's TA does not answer: "+err.Error())
	}
	return newTEE(stateDir, c, proto, algs), TEEReason + ", a new phone", nil
}

// fallBack is the software backend for a new phone whose TEE does not
// serve it, and why, or with t.Required the error.
func (t TEE) fallBack(stateDir, why string) (Backend, string, error) {
	if t.Required {
		return nil, "", fmt.Errorf("a new phone, and Kario's TA (%s) is there: %s; %s", t.TAFile, why, NoSoftwareKey)
	}
	return NewSoftware(stateDir), "software: " + why, nil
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
func (s *Store) DeviceLevel(alg string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.be.DeviceLevel(alg)
}

// open is a session with a TA that speaks protocol 1.x and keeps Ed25519
// keys, the Ed25519 chain's, the protocol it speaks and the algorithms
// this TEE offers it (CmdVersion's).
func (t TEE) open() (TA, uint32, uint32, error) {
	if t.Dial == nil {
		return nil, 0, 0, errors.New("no TEE")
	}
	c, err := t.Dial(t.Device)
	if err != nil {
		return nil, 0, 0, err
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
		return nil, 0, 0, err
	}
	return c, proto, algs, nil
}

// teeBackend is the backend of a phone whose Ed25519 device key is in
// Kario's TA: generated there, signing there (attestations, app keys'
// certificates; the messages, ProvisionMsg among them, composed here as
// in software, so none may begin with ta.StatementTag, which the TA's SIGN
// refuses), its public half recorded in DeviceTEEPath. So is the P-256
// device key on a phone set up since the TA has kept it (deviceKeyP256),
// and on one set up before once a station provisioned it again
// (Store.StationCSR, moveP256). The
// user data's keys are the TA's too (teedata.go), and the PINs (the lock
// screen's, the payment and the parental PIN), which a TA of protocol 1.4
// checks and counts the wrong tries of (teepin.go). The rest (the SM2
// device key, the P-256 one of a phone set up before, app keys, push
// keys, sealing, the payment PIN's factory default) is the software
// backend's, its derived secrets from SeedPath's seed: its level is
// software, and only the device keys in the TA are tee.
type teeBackend struct {
	*software
	ta  TA
	pub ed25519.PublicKey
	// pubP256 is the TA's P-256 device key, nil where it is software's.
	pubP256 []byte
	// newP256 is the TA's P-256 key a station is to certify in place of
	// software's (Store.StationCSR), recorded nowhere: nil for none.
	newP256 []byte
	// made: DeviceKey had the TA generate the key.
	made bool
	// proto is the protocol the TA speaks, algs the algorithms this TEE
	// offers it.
	proto, algs uint32
}

func newTEE(stateDir string, c TA, proto, algs uint32) *teeBackend {
	return &teeBackend{software: &software{dir: stateDir}, ta: c, proto: proto, algs: algs}
}

func (t *teeBackend) DeviceLevel(alg string) string {
	if alg == "" || alg == AlgP256 && t.pubP256 != nil {
		return ui.SecurityTEE
	}
	return t.software.DeviceLevel(alg)
}

// DeviceKey is the TA's Ed25519 device key: made there when the record
// has none, the record written first, so a power cut in between leaves a
// phone that comes back to the TA. The TA's key must be the one recorded:
// a key lost or replaced in the TEE is an error, never a new identity.
// The P-256 one is deviceKeyP256's.
func (t *teeBackend) DeviceKey(alg string) ([]byte, bool, error) {
	if alg == AlgP256 {
		return t.deviceKeyP256()
	}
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
		return nil, false, fmt.Errorf("the TEE has lost the device key %s records (%s): a new one would be another device"+
			" (Kario's TA keeps it in the TEE's RPMB storage since protocol 1.3: one made by an older TA, in OP-TEE's REE FS, is not read)", path, rec.Pub)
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

// deviceKeyP256 is the P-256 device key. The TA's where the record names
// it, which the TA must hold, as DeviceKey's Ed25519 one; and where the
// record names none, the state dir has no software one and the TA offers
// P-256: the TA's key taken (a power cut before it was recorded, or a
// state dir lost) or made there, then recorded. A phone whose TEE backend
// was set up before kept its P-256 device key in software
// (DeviceP256KeyPath), which a station may have certified: that one stays,
// at software, as long as its file does, unless the device's P-256
// certificate names the TA's key instead (p256Certified): then that one is
// taken and recorded. So does a new one on a TA that does not offer P-256.
// Once the TA's is recorded and certified, a software key left beside it
// is erased (the record written first: a cut while erasing leaves the TA's
// key the device's).
func (t *teeBackend) deviceKeyP256() ([]byte, bool, error) {
	path := DeviceTEEPath(t.dir)
	rec, err := loadDeviceTEE(path)
	if err != nil {
		return nil, false, err
	}
	soft := DeviceP256KeyPath(t.dir)
	if rec.P256 == "" {
		_, err := os.Stat(soft)
		switch {
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return nil, false, err
		case err == nil && !t.p256Certified(), err != nil && !ta.Offers(t.algs, ta.P256):
			return t.software.DeviceKey(AlgP256)
		}
	}
	pub, err := t.ta.PublicKey(ta.P256, ta.KeyDevice)
	if ta.IsResult(err, ta.ResultItemNotFound) && rec.P256 == "" {
		pub, err = t.ta.Generate(ta.P256, ta.KeyDevice)
	}
	switch {
	case ta.IsResult(err, ta.ResultItemNotFound):
		return nil, false, fmt.Errorf("the TEE has lost the P-256 device key %s records (%s): a new one would not be the key the device's P-256 certificate names", path, rec.P256)
	case err != nil:
		return nil, false, fmt.Errorf("the TEE's P-256 device key: %w", err)
	case rec.P256 != "" && rec.P256 != b64.EncodeToString(pub):
		return nil, false, fmt.Errorf("the TEE holds another P-256 device key (%s) than the one %s records (%s)", b64.EncodeToString(pub), path, rec.P256)
	}
	if _, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), pub); err != nil {
		return nil, false, fmt.Errorf("the TEE's P-256 device key: %w", err)
	}
	fresh := rec.P256 == ""
	if fresh {
		rec.P256 = b64.EncodeToString(pub)
		if err := writeJSON(path, rec); err != nil {
			return nil, false, err
		}
	}
	t.useP256(pub)
	if _, err := os.Stat(soft); err == nil && t.p256CertNames(pub) {
		// A key the TA keeps does not hang on erasing the one it
		// replaced: what is left is erased at the next start.
		_ = eraseThere(soft)
	}
	return pub, fresh, nil
}

// useP256 has the TA's key pub, recorded, sign as the P-256 device key.
func (t *teeBackend) useP256(pub []byte) {
	t.pubP256, t.newP256, t.deviceP256 = pub, nil, nil
	t.externalP256(pub, func(msg []byte) ([]byte, error) { return t.taSignP256(pub, msg) })
}

// taSignP256 is the TA's signature with its P-256 key, checked against
// pub, the key's public half: the recorded device key, or the one a
// station is to certify (newP256).
func (t *teeBackend) taSignP256(pub, msg []byte) ([]byte, error) {
	sig, err := t.ta.Sign(ta.P256, ta.KeyDevice, msg)
	if err != nil {
		return nil, fmt.Errorf("the TEE's P-256 device key: %w", err)
	}
	if err := ta.Verify(ta.P256, pub, msg, sig); err != nil {
		return nil, fmt.Errorf("the TEE's signature does not verify with its P-256 device key: %w", err)
	}
	return sig, nil
}

// taP256 is the TA's P-256 key (key ID 0) for a P-256 device key that is
// software's: the one the TA holds, or with gen one made there; nil where
// the TA keeps the device key already, offers no P-256, or without gen
// holds none. It is recorded nowhere: nothing signs with it as the device
// key before moveP256.
func (t *teeBackend) taP256(gen bool) ([]byte, error) {
	if t.pubP256 != nil || !ta.Offers(t.algs, ta.P256) {
		return nil, nil
	}
	pub, err := t.ta.PublicKey(ta.P256, ta.KeyDevice)
	if ta.IsResult(err, ta.ResultItemNotFound) {
		if !gen {
			return nil, nil
		}
		pub, err = t.ta.Generate(ta.P256, ta.KeyDevice)
	}
	if err != nil {
		return nil, fmt.Errorf("the TEE's P-256 device key: %w", err)
	}
	if _, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), pub); err != nil {
		return nil, fmt.Errorf("the TEE's P-256 device key: %w", err)
	}
	return pub, nil
}

// p256Certified: the device's P-256 certificate in factory/ names the TA's
// unrecorded P-256 key, not the software one: a move a station asked for
// (Store.StationCSR), cut after its certificate was written and before
// the key was recorded (moveP256), or the TA's key a release from before
// the TA kept it left unrecorded (an A/B rollback).
func (t *teeBackend) p256Certified() bool {
	pub, err := t.taP256(false)
	return err == nil && pub != nil && t.p256CertNames(pub)
}

// p256CertNames: the device's P-256 certificate in factory/ certifies pub.
func (t *teeBackend) p256CertNames(pub []byte) bool {
	cert, err := os.ReadFile(deviceCertP256Path(t.dir))
	if err != nil || t.deviceID == "" {
		return false
	}
	roots, err := LoadRootPub(RootPubPath(t.dir))
	if err != nil {
		return false
	}
	_, err = verifyDevice(roots, AlgP256, t.deviceID, b64.EncodeToString(pub), string(trim(cert)))
	return err == nil
}

// moveP256 makes pub, the TA's key a station certified in place of the
// software one (Store.InstallDeviceCerts, its certificate written first),
// the P-256 device key: recorded, then signing in the TA. The software
// key is erased after (eraseP256). A cut before the record leaves the
// certificate naming the TA's key beside the software one, which the next
// start takes up (deviceKeyP256, p256Certified); a cut after it, the
// software key, which the next start erases.
func (t *teeBackend) moveP256(pub []byte) error {
	path := DeviceTEEPath(t.dir)
	rec, err := loadDeviceTEE(path)
	if err != nil {
		return err
	}
	rec.P256 = b64.EncodeToString(pub)
	if err := writeJSON(path, rec); err != nil {
		return err
	}
	t.useP256(pub)
	return nil
}

// eraseP256 erases the software P-256 device key a move replaced.
func (t *teeBackend) eraseP256() error { return eraseThere(DeviceP256KeyPath(t.dir)) }

// Attest is software's, but where a station is to certify the TA's P-256
// key (newP256) its provisioning message v1 names that key, which signs
// it on the P-256 chain: the other attestations, an app's, are the device
// keys' as before.
func (t *teeBackend) Attest(alg string, st Statement) (AttestSigs, error) {
	if t.newP256 == nil || st.App != ProvisionApp || !st.ProvisionV1 {
		return t.software.Attest(alg, st)
	}
	msg := statementMsg(t.deviceID, st, t.chainPub(""), t.chainPub(AlgSM2), b64.EncodeToString(t.newP256))
	var sig string
	var err error
	if alg == AlgP256 {
		var raw []byte
		raw, err = t.taSignP256(t.newP256, msg)
		sig = b64.EncodeToString(raw)
	} else {
		sig, err = t.sign(alg, msg)
	}
	if err != nil {
		return AttestSigs{}, err
	}
	return AttestSigs{Sig: sig, Boot: st.Boot}, nil
}

// StatementV1TA is protocol 1.7's statement, naming the P-256 device key
// too (ta.Client).
type StatementV1TA interface {
	StatementV1(nonce, deviceID, pubSM2 string) (statement, sig []byte, err error)
}

// teeStatement is the TA's statement of csr's keys for nonce, checked: the
// statement the TA composed is TEEStatement with this device key and the
// TA's UUID, and it verifies. Where the TA speaks 1.7 and keeps the P-256
// device key or one a station is to certify (csr's, newP256), it is
// TEEStatementV1 naming that key too; a TA before 1.7 or a P-256 key in
// software gives v0, which names none.
func (t *teeBackend) teeStatement(nonce string, csr CSR) (*TEEEvidence, error) {
	state, format, rebuild := t.ta.Statement, TEEFormat, TEEStatement
	inTA := t.DeviceLevel(AlgP256) == ui.SecurityTEE || t.newP256 != nil
	if v1, ok := t.ta.(StatementV1TA); ok && t.proto >= ta.StatementV1Protocol && inTA {
		state, format, rebuild = v1.StatementV1, TEEFormatV1, TEEStatementV1
	}
	st, sig, err := state(nonce, csr.DeviceID, csr.DevicePubSM2)
	if err != nil {
		return nil, fmt.Errorf("the TEE's statement: %w", err)
	}
	if want := rebuild(nonce, csr, ta.UUID); !bytes.Equal(st, want) {
		return nil, fmt.Errorf("the TA stated %q, not %q", st, want)
	}
	ev := &TEEEvidence{Format: format, TA: ta.UUID, Sig: b64.EncodeToString(sig)}
	if _, err := VerifyTEEStatement(nonce, csr, ev); err != nil {
		return nil, err
	}
	return ev, nil
}

// TEEEvidence is the TA's statement of the keys of the device's request
// (StationCSR's) for nonce, where the Ed25519 device key is in the TEE
// (teeStatement: v1 where the P-256 one is too and the TA states it); nil
// where it is in software, which has no such evidence.
func (s *Store) TEEEvidence(nonce string) (*TEEEvidence, error) {
	t, ok := s.be.(*teeBackend)
	if !ok {
		return nil, nil
	}
	if strings.Contains(nonce, "|") {
		return nil, errors.New(`a TEE statement's nonce cannot hold "|"`)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return t.teeStatement(nonce, s.stationCSR())
}

// Close ends the session with the TA.
func (t *teeBackend) Close() error { return t.ta.Close() }
