// Package keystore is the prototype of the hardware-backed keystore. Private
// keys never leave this service; apps receive signatures and certificate
// chains that a relying server can verify against the manufacturer root.
//
// Prototype simplifications (production in parentheses): files under the
// state dir in the software backend (a TEE's trusted application behind
// the same Backend), a root key generated on first boot (offline
// manufacturer HSM, device cert provisioned at the factory), PIN checked
// here (checked inside the TEE with the PIN entered through the trusted UI
// path).
package keystore

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/gm"
	"github.com/kario-os/kario/keyset"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

const (
	// DefaultPIN is the payment PIN of a new phone (paypin.go).
	DefaultPIN = "123456"
	// BootState is what a device attests when no bootloader said how it
	// booted (bootstate.go).
	BootState = "verified-boot:simulated"
	// BootUnlocked is what an unlocked device attests: the owner may have
	// replaced system components, so relying parties (payments) can refuse.
	BootUnlocked = "unlocked"
)

// Security is where the software backend keeps keys and matches
// fingerprints: this process, with no TEE behind it. The lock
// status says where the backend keeps them (Backend.Level), and so do
// proofs (proofSecurity); attestations say what the device certificate
// states (certSecurity), which InstallCert keeps from claiming more than
// the backend keeps the device key at (Backend.DeviceLevel).
const Security = ui.SecuritySoftware

// UnlockedPath is the flag of an unlocked device (in production a fuse or
// the TEE's rollback-protected storage).
func UnlockedPath(stateDir string) string { return filepath.Join(stateDir, "keystore", "unlocked") }

// EverUnlockedPath records that the device was unlocked once: locking it
// again leaves it and a factory reset keeps it (package wipe's Keep), so
// attestations say so from then on (in production a fuse, as Samsung's
// Knox warranty bit).
func EverUnlockedPath(stateDir string) string {
	return filepath.Join(stateDir, "keystore", "ever-unlocked")
}

// Unlocked: the owner unlocked the device (SetUnlocked).
func (s *Store) Unlocked() bool {
	_, err := os.Stat(UnlockedPath(s.dir))
	return err == nil
}

// EverUnlocked: the device was unlocked since the factory, or is now (a
// store unlocked before there was a record).
func (s *Store) EverUnlocked() bool {
	_, err := os.Stat(EverUnlockedPath(s.dir))
	return err == nil || s.Unlocked()
}

// ErrBootloaderUnlocked: the device cannot be locked again while the
// bootloader says it is unlocked (SetBoot).
var ErrBootloaderUnlocked = errors.New("the bootloader is unlocked: only locking the bootloader (fastboot flashing lock) locks the device")

// SetUnlocked unlocks or locks the device again. Either way every app key
// (apps', mini-programs', push keys) is erased first, as Android does when
// the bootloader is unlocked: what was protected under one state is never
// usable under the other.
func (s *Store) SetUnlocked(on bool) error {
	switch {
	case s.ce.locked.Load():
		return ErrCredentialLocked
	case !on && s.bootUnlocked():
		return ErrBootloaderUnlocked
	}
	return s.setUnlocked(on, "by the owner")
}

func (s *Store) setUnlocked(on bool, by string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putUnlocked(on, by)
}

// putUnlocked is setUnlocked's work; call with s.mu held.
func (s *Store) putUnlocked(on bool, by string) error {
	for _, d := range []string{"apps", "push"} {
		if err := os.RemoveAll(inClass(s.dir, datacrypt.CE, d)); err != nil {
			return err
		}
	}
	if on || s.Unlocked() {
		if err := s.recordEverUnlocked(by); err != nil {
			return err
		}
	}
	if on {
		return statefile.Write(UnlockedPath(s.dir), []byte("unlocked "+by+"\n"), 0o600)
	}
	if err := os.Remove(UnlockedPath(s.dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) recordEverUnlocked(by string) error {
	return statefile.Write(EverUnlockedPath(s.dir), []byte("unlocked "+by+" once\n"), 0o600)
}

var b64 = base64.StdEncoding

type Store struct {
	dir string
	mu  sync.Mutex
	// be keeps the device's keys and does what needs them (backend.go);
	// the store has their public halves, base64.
	be       Backend
	devPub   string
	deviceID string
	devCert  string
	// The SM2 chain: the device's SM2 key and its certificate from the
	// certifier's SM2 root (empty if the factory issued none).
	devPubSM2  string
	devCertSM2 string
	// The P-256 chain: the device's P-256 key and its certificate from the
	// certifier's Ed25519 root (empty if the factory issued none). The key
	// changes where a station moves it into the TA (InstallDeviceCerts),
	// under mu.
	devPubP256  string
	devCertP256 string
	// lk: the lock-screen PIN and the fingerprints (lock.go, biometric.go);
	// pa: minor mode's parental PIN (parent.go); py: the payment PIN
	// (paypin.go), under mu.
	lk lockState
	pa parentState
	py payState
	// salt: the data area's (DataSaltPath), nil on a store made before
	// there was one.
	salt []byte
	dk   *DataKeys
	// ce: the credential class (credential.go).
	ce credState
	// damage: what Open found damaged (Damage).
	damage []string
	// moved: what Open moved into the class directories (Moved).
	moved []string
	// logf says what the store does later on its own (SetLog).
	logf func(string, ...any)
	// boot: what the bootloader said of this boot (SetBoot), under mu.
	boot Bootloader
	// remade: the record of the device key made anew (Remade), nil
	// without one; remadeNow: this Open made it.
	remade    *Remade
	remadeNow bool
}

// DataSaltPath is the data area's random salt, which every key derived from
// the device key mixes in (derive): the PINs' peppers, the fingerprint
// templates' key, the sealed secrets' key. A factory reset deletes it with
// the rest of the data and leaves a new one (package wipe), so a copy of
// what was hashed or sealed before the reset opens no more, while the
// device key, which the factory's certificate names, stays.
func DataSaltPath(stateDir string) string { return filepath.Join(stateDir, "keystore", "data.salt") }

const saltLen = 32

// NewDataSalt writes a new data salt: a new store, and the data area a
// factory reset left.
func NewDataSalt(stateDir string) error {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(DataSaltPath(stateDir)), 0o700); err != nil {
		return err
	}
	return statefile.Write(DataSaltPath(stateDir), salt, 0o600)
}

// DeviceIDFor is the ID of the device with this Ed25519 key.
func DeviceIDFor(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "PH-" + hex.EncodeToString(sum[:6])
}

type appKey struct {
	Alg      string `json:"alg,omitempty"`
	Priv     string `json:"priv"`
	Pub      string `json:"pub"`
	Cert     string `json:"cert"`
	UserAuth bool   `json:"user_auth"`
	// Bio: the key signs only after a fingerprint match, and only while
	// the set of fingers is BioSet (biokey.go).
	Bio    bool   `json:"bio,omitempty"`
	BioSet string `json:"bio_set,omitempty"`
}

func RootPubPath(stateDir string) string { return filepath.Join(stateDir, "factory", "root.pub") }

// Open opens the keystore of the state dir with the software backend.
func Open(stateDir string) (*Store, error) { return OpenWith(stateDir, NewSoftware(stateDir)) }

// OpenWith is Open with the device's keys in be. ce/ locked, the store
// opens with the credential class locked (credential.go); de/ locked, it
// does not open.
func OpenWith(stateDir string, be Backend) (*Store, error) {
	s := &Store{dir: stateDir, be: be}
	start := time.Now()
	// factory/ is world-traversable so sandboxed apps can read root.pub; the
	// private key inside stays 0600. On a phone it is root's and keystored
	// is not (PrepareFactory): its mode is changed only where it differs.
	factory := filepath.Join(stateDir, "factory")
	if err := os.MkdirAll(factory, 0o755); err != nil {
		return nil, err
	}
	if st, err := os.Stat(factory); err != nil {
		return nil, err
	} else if st.Mode().Perm() != 0o755 {
		if err := os.Chmod(factory, 0o755); err != nil {
			return nil, err
		}
	}
	moved, err := moveIn(stateDir, start, datacrypt.DE)
	if err != nil {
		return nil, err
	}
	locked, err := classLocked(stateDir, datacrypt.CE)
	if err != nil {
		return nil, err
	}
	s.ce.locked.Store(locked)
	if !locked {
		more, err := moveIn(stateDir, start, datacrypt.CE)
		if moved = append(moved, more...); err != nil {
			return nil, err
		}
	}
	s.moved = moved
	pub, salt, remade, err := openDevice(stateDir, be)
	if err != nil {
		return nil, err
	}
	s.devPub, s.deviceID, s.salt = b64.EncodeToString(pub), DeviceIDFor(pub), salt
	if s.remade, s.remadeNow = remade, remade != nil; remade == nil {
		s.remade = readRemade(stateDir, s.deviceID)
	}
	s.dk = &DataKeys{dir: stateDir, be: be, salt: salt}
	pubSM2, _, err := be.DeviceKey(AlgSM2)
	if err != nil {
		return nil, err
	}
	s.devPubSM2 = b64.EncodeToString(pubSM2)
	pubP256, _, err := be.DeviceKey(AlgP256)
	if err != nil {
		return nil, err
	}
	s.devPubP256 = b64.EncodeToString(pubP256)
	if raw, err := os.ReadFile(deviceCertPath(stateDir)); err == nil {
		// Provisioned at the factory: the certifier's roots signed this
		// device's certificates (InstallCert).
		s.devCert = string(trim(raw))
		if raw, err := os.ReadFile(deviceCertSM2Path(stateDir)); err == nil {
			s.devCertSM2 = string(trim(raw))
		}
		if raw, err := os.ReadFile(deviceCertP256Path(stateDir)); err == nil {
			s.devCertP256 = string(trim(raw))
		}
	} else if err := s.certifyHere(); err != nil {
		return nil, err
	}
	if err := s.openLock(); err != nil {
		return nil, err
	}
	if !locked {
		if err := s.openCredentialFiles(); err != nil {
			return nil, err
		}
	}
	if err := s.openParent(); err != nil {
		return nil, err
	}
	return s, nil
}

// openDevice opens be's Ed25519 device key, made where there is none, a
// new data salt with it: its public half and the data salt, nil on a
// store made before there was one. A key made where the state dir shows
// there had been one is recorded first (RemadePath) and returned. The
// TEE's key kept past the loss of its record is the same device's, and
// keeps the data salt there is: the PINs, the seals and the data keys are
// derived with it, and a new one would lock them out for good.
func openDevice(stateDir string, be Backend) (pub, salt []byte, remade *Remade, err error) {
	pub, fresh, err := be.DeviceKey("")
	if err != nil {
		return nil, nil, nil, err
	}
	if fresh {
		if traces := earlier(stateDir); len(traces) > 0 && generated(be) {
			remade = &Remade{DeviceID: DeviceIDFor(pub), At: time.Now().UTC(), Traces: traces}
			if err := writeJSON(RemadePath(stateDir), remade); err != nil {
				return nil, nil, nil, err
			}
		}
		if _, err := os.Stat(DataSaltPath(stateDir)); generated(be) || errors.Is(err, os.ErrNotExist) {
			if err := NewDataSalt(stateDir); err != nil {
				return nil, nil, nil, err
			}
		}
	}
	if raw, err := os.ReadFile(DataSaltPath(stateDir)); err == nil {
		if len(raw) < saltLen/2 {
			return nil, nil, nil, fmt.Errorf("corrupt data salt %s", DataSaltPath(stateDir))
		}
		salt = raw
	}
	return pub, salt, remade, nil
}

// RemadePath records a device key made anew where the state dir showed
// there had been one: a repair of the data partition that cleared the
// keystore's files (slot-abl's data_check at a boot, data_repair before a
// factory reset in rescue mode), a factory reset that found no key to
// keep. The device's ID and its certificates are new; the user is told
// once (LockStatus' Remade). A factory reset removes it with the rest.
func RemadePath(stateDir string) string {
	return filepath.Join(stateDir, "keystore", "device-remade.json")
}

// Remade is RemadePath's record.
type Remade struct {
	DeviceID string    `json:"device_id"`
	At       time.Time `json:"at"`
	// Traces: what showed there had been a key.
	Traces []string `json:"traces"`
}

// Said is what the log says of it, once, where the key is made.
func (r *Remade) Said() string {
	return fmt.Sprintf("device key: made anew where there had been one (%s): the device's ID is now %s, its keys and certificates new; "+
		"what a repair of the data partition moved into lost+found is not looked into, the old keys among it or not", strings.Join(r.Traces, ", "), r.DeviceID)
}

// earlier is what under stateDir shows a device key before the one made
// now: the data salt (written after the key at a phone's first start, by
// a factory reset in its place), the factory's files, and a lost+found
// beside stateDir holding what a repair reconnected. None on a phone's
// first start.
func earlier(stateDir string) []string {
	var traces []string
	for _, p := range []string{DataSaltPath(stateDir), RootPubPath(stateDir), filepath.Join(stateDir, "factory", "root.key"), deviceCertPath(stateDir)} {
		if _, err := os.Lstat(p); err == nil {
			traces = append(traces, p)
		}
	}
	lost := filepath.Join(filepath.Dir(stateDir), "lost+found")
	if ents, err := os.ReadDir(lost); err == nil && len(ents) > 0 {
		traces = append(traces, lost)
	}
	return traces
}

// generated: the fresh device key was made now, not one the TEE kept
// past the loss of its record (the same key, the same device).
func generated(be Backend) bool {
	t, ok := be.(*teeBackend)
	return !ok || t.made
}

// readRemade is RemadePath's record of the device key deviceID, nil
// without one.
func readRemade(stateDir, deviceID string) *Remade {
	var r Remade
	raw, err := os.ReadFile(RemadePath(stateDir))
	if err != nil || json.Unmarshal(raw, &r) != nil || r.DeviceID != deviceID {
		return nil
	}
	return &r
}

// Remade is the record of this device key made anew where there had been
// one (RemadePath), nil without one; now: this Open made it.
func (s *Store) Remade() (r *Remade, now bool) { return s.remade, s.remadeNow }

// certifyHere is development's certifier: roots made on this device
// certify it, so the chains verify but prove nothing about the device
// (phone-provision replaces them). Their keys are the certifier's
// stand-ins, not the device's, so they are not the backend's.
func (s *Store) certifyHere() error {
	root, rootSM2, err := devRoots(s.dir)
	if err != nil {
		return err
	}
	if s.devCert, err = SignDeviceCert(root, s.deviceID, s.devPub); err != nil {
		return err
	}
	if s.devCertSM2, err = SignDeviceCertSM2(rootSM2, s.deviceID, s.devPubSM2); err != nil {
		return err
	}
	s.devCertP256, err = SignDeviceCertP256(root, s.deviceID, s.devPubP256)
	return err
}

// devRoots is certifyHere's roots in stateDir's factory/, made where they
// are not, root.pub written where it differs: the store opens at every
// start of phone-keystored, on a full data partition too.
func devRoots(stateDir string) (ed25519.PrivateKey, *gm.PrivateKey, error) {
	factory := filepath.Join(stateDir, "factory")
	root, err := loadOrCreateKey(filepath.Join(factory, "root.key"))
	if err != nil {
		return nil, nil, err
	}
	rootSM2, err := loadOrCreateSM2(filepath.Join(factory, "root-sm2.key"))
	if err != nil {
		return nil, nil, err
	}
	roots := &Roots{Ed25519: root.Public().(ed25519.PublicKey), SM2: &rootSM2.PublicKey}
	if err := writeChanged(RootPubPath(stateDir), []byte(roots.String()), 0o644); err != nil {
		return nil, nil, err
	}
	return root, rootSM2, nil
}

// devRootKeys are the private keys of devRoots, in factory/.
var devRootKeys = []string{"root.key", "root-sm2.key"}

// PrepareFactory is the part of a phone's keystore that is root's, run as
// root before each start of phone-keystored, which runs as a user of its
// own in the group gid (docs/17 §5.8): factory/ is root's, and keystored
// only reads it. Where the factory has not certified the device (no
// device certificate), the development roots certifyHere signs with are
// made if missing, root.pub written where it differs, and their private
// keys given to gid to read (root's, 0640); a certified device has none,
// and nothing is done.
func PrepareFactory(stateDir string, gid int) error {
	if _, err := os.Lstat(deviceCertPath(stateDir)); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, _, err := devRoots(stateDir); err != nil {
		return err
	}
	for _, k := range devRootKeys {
		p := filepath.Join(stateDir, "factory", k)
		if err := os.Lchown(p, -1, gid); err != nil {
			return err
		}
		if err := os.Chmod(p, 0o640); err != nil {
			return err
		}
	}
	return nil
}

// writeChanged is statefile.Write where the file does not hold b already:
// it writes nothing, and needs no room, where it does, and where the
// directory is not this process's to write (factory/, root's on a phone)
// that is what lets keystored take up what root wrote there.
func writeChanged(path string, b []byte, mode os.FileMode) error {
	if cur, err := os.ReadFile(path); err == nil && bytes.Equal(cur, b) {
		return nil
	}
	return statefile.Write(path, b, mode)
}

func deviceCertPath(stateDir string) string { return filepath.Join(stateDir, "factory", "device.cert") }

func deviceCertSM2Path(stateDir string) string {
	return filepath.Join(stateDir, "factory", "device-sm2.cert")
}

func deviceCertP256Path(stateDir string) string {
	return filepath.Join(stateDir, "factory", "device-p256.cert")
}

// SignDeviceCertP256 is SignDeviceCert for the device's P-256 key: the same
// Ed25519 CA signs it (DeviceCertMsgP256).
func SignDeviceCertP256(ca crypto.Signer, deviceID, devicePub string) (string, error) {
	return SignDeviceCertP256Security(ca, deviceID, devicePub, ui.SecuritySoftware)
}

// SignDeviceCertP256Security is SignDeviceCertSecurity for the device's
// P-256 key, signed by the same Ed25519 CA.
func SignDeviceCertP256Security(ca crypto.Signer, deviceID, devicePub, security string) (string, error) {
	prefix, err := deviceCertPrefix(security)
	if err != nil {
		return "", err
	}
	sig, _, err := keyset.Sign(ca, deviceCertMsg(AlgP256, deviceID, devicePub, security))
	if err != nil {
		return "", fmt.Errorf("the certifier's CA: %w", err)
	}
	return prefix + b64.EncodeToString(sig), nil
}

// SignDeviceCertSM2 is SignDeviceCert for the device's SM2 key.
func SignDeviceCertSM2(ca *gm.PrivateKey, deviceID, devicePub string) (string, error) {
	return SignDeviceCertSM2Security(ca, deviceID, devicePub, ui.SecuritySoftware)
}

// SignDeviceCertSM2Security is SignDeviceCertSecurity for the device's SM2
// key.
func SignDeviceCertSM2Security(ca *gm.PrivateKey, deviceID, devicePub, security string) (string, error) {
	prefix, err := deviceCertPrefix(security)
	if err != nil {
		return "", err
	}
	sig, err := gm.Sign(rand.Reader, ca, gm.DefaultUID, deviceCertMsg(AlgSM2, deviceID, devicePub, security))
	return prefix + b64.EncodeToString(sig), err
}

// SignDeviceCert is what the certifier's CA does for a device (factory
// provisioning, phone-provision): it certifies the device's public key under
// its ID. ca is an ed25519.PrivateKey or a crypto.Signer holding one (an
// HSM's).
func SignDeviceCert(ca crypto.Signer, deviceID, devicePub string) (string, error) {
	return SignDeviceCertSecurity(ca, deviceID, devicePub, ui.SecuritySoftware)
}

// SignDeviceCertSecurity is SignDeviceCert stating where the device key
// lives (ui.Security*); a software key's certificate is SignDeviceCert's.
func SignDeviceCertSecurity(ca crypto.Signer, deviceID, devicePub, security string) (string, error) {
	prefix, err := deviceCertPrefix(security)
	if err != nil {
		return "", err
	}
	sig, _, err := keyset.Sign(ca, deviceCertMsg("", deviceID, devicePub, security))
	if err != nil {
		return "", fmt.Errorf("the certifier's CA: %w", err)
	}
	return prefix + b64.EncodeToString(sig), nil
}

// Provisioned: the device certificate came from the factory, not from a
// root made on the device.
func (s *Store) Provisioned() bool {
	_, err := os.Stat(deviceCertPath(s.dir))
	return err == nil
}

// CSR is what the device hands the factory station: its ID and public key
// (the private key never leaves the keystore).
func (s *Store) CSR() (deviceID, devicePub, devicePubSM2 string) {
	return s.deviceID, s.devPub, s.devPubSM2
}

// DevicePubP256 is the device's P-256 public key, the one that signs on
// that chain, which the CSR carries beside CSR's; a station's may name
// another (StationCSR).
func (s *Store) DevicePubP256() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.devPubP256
}

// StationCSR is the certificate request keystored answers (csr): CSR's
// keys and a P-256 one. A station that is to certify the device asks
// with p256TEE: on a TEE phone whose P-256 device key is in software (set
// up before the TA kept it) and whose TA offers P-256, the request then
// names the TA's P-256 key instead (key ID 0: the one there, else made
// there), recorded nowhere. The station's provisioning attestations and
// the TA's statement name that key too, and so does the request, whoever
// asks, until a certificate of it is installed (InstallDeviceCerts, which
// makes it the device key) or keystored restarts; meanwhile the software
// key and its certificate are the device's as before, so a station that
// stops leaves the phone as it was. Elsewhere, and on a request without
// p256TEE, the P-256 key is DevicePubP256 (31-lock-and-biometrics.md
// §12.7).
func (s *Store) StationCSR(p256TEE bool) (CSR, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.be.(*teeBackend); ok && p256TEE && t.newP256 == nil {
		pub, err := t.taP256(true)
		if err != nil {
			return CSR{}, err
		}
		t.newP256 = pub
	}
	return s.stationCSR(), nil
}

// stationCSR is StationCSR's request as it stands. Call with mu held.
func (s *Store) stationCSR() CSR {
	csr := CSR{DeviceID: s.deviceID, DevicePub: s.devPub, DevicePubSM2: s.devPubSM2, DevicePubP256: s.devPubP256}
	if pub := s.newP256(); pub != nil {
		csr.DevicePubP256 = b64.EncodeToString(pub)
	}
	return csr
}

// newP256 is the TA's P-256 key a station is to certify (StationCSR), nil
// for none. Call with mu held.
func (s *Store) newP256() []byte {
	if t, ok := s.be.(*teeBackend); ok {
		return t.newP256
	}
	return nil
}

// InstallCert installs the certificates the certifier's CA issued for this
// device, with that CA's roots (root.pub text), after checking that they
// certify this very device, and with its keys no safer than this keystore
// keeps them (Backend.DeviceLevel). With an SM2 root the SM2 certificate is
// required. The development roots, if any, are deleted. App keys stay
// valid: they are certified by the device keys, which do not change.
func (s *Store) InstallCert(cert, certSM2, rootsText string) error {
	return s.InstallDeviceCerts(DeviceCerts{Cert: cert, CertSM2: certSM2, Root: rootsText})
}

// InstallDeviceCerts is InstallCert with the P-256 certificate too, checked
// as the others when there is one. Without one the device has no P-256
// chain: it signs and attests with P-256 no more, until a station
// certifies the key. A file of factory/ that holds what it would write
// already is left as it is: on a phone factory/ is root's, the factory
// runner writes the certificates there as root once CheckDeviceCerts
// passed (WriteDeviceCerts), and this takes them up.
//
// A P-256 certificate of the TA's key a station asked for in place of
// the software one (StationCSR) moves the device key into the TA, in this
// order: the certificates written (on a phone by the runner, before this),
// the TA's key recorded in DeviceTEEPath and signing from then on, the
// software key (DeviceP256KeyPath) erased. Before the record the phone
// still signs with the software key; a cut between the certificate and
// the record is taken up at the next start, whose P-256 certificate names
// the TA's key, and a cut before the erasing is finished there too (the
// TEE backend's deviceKeyP256). App keys of the P-256 chain made before
// were certified by the software key, and sign no more (ErrForeignKey).
func (s *Store) InstallDeviceCerts(c DeviceCerts) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	roots, moved, err := s.checkDeviceCerts(c)
	if err != nil {
		return err
	}
	if err := writeDeviceCerts(s.dir, roots, c); err != nil {
		return err
	}
	t, tee := s.be.(*teeBackend)
	if moved != nil {
		if err := t.moveP256(moved); err != nil {
			return err
		}
		s.devPubP256 = b64.EncodeToString(moved)
	} else if tee {
		t.newP256 = nil
	}
	s.devCert, s.devCertSM2, s.devCertP256 = c.Cert, c.CertSM2, c.CertP256
	if moved != nil {
		if err := t.eraseP256(); err != nil {
			s.log("the P-256 device key in software, which the TA's replaced: not erased (%v); the next start erases it", err)
		}
	}
	return nil
}

// CheckDeviceCerts is InstallDeviceCerts' check alone, writing nothing:
// whether c certifies this very device, its keys no safer than this
// keystore keeps them.
func (s *Store) CheckDeviceCerts(c DeviceCerts) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _, err := s.checkDeviceCerts(c)
	return err
}

// checkDeviceCerts is CheckDeviceCerts', and the TA's P-256 key c's P-256
// certificate names where it names that and not the device's software
// one (moved: StationCSR's key, or one a station asked for before
// keystored restarted). Call with mu held.
func (s *Store) checkDeviceCerts(c DeviceCerts) (roots *Roots, moved []byte, err error) {
	roots, err = ParseRoots(c.Root)
	if err != nil {
		return nil, nil, err
	}
	id, pub, pubSM2 := s.CSR()
	if err := s.checkCertSecurity(roots, "", id, pub, c.Cert); err != nil {
		return nil, nil, err
	}
	if roots.SM2 != nil || c.CertSM2 != "" {
		if err := s.checkCertSecurity(roots, AlgSM2, id, pubSM2, c.CertSM2); err != nil {
			return nil, nil, err
		}
	}
	if c.CertP256 == "" {
		return roots, nil, nil
	}
	err = s.checkCertSecurity(roots, AlgP256, id, s.devPubP256, c.CertP256)
	t, ok := s.be.(*teeBackend)
	if err == nil || !ok {
		return roots, nil, err
	}
	if moved = t.newP256; moved == nil {
		var terr error
		if moved, terr = t.taP256(false); terr != nil {
			return nil, nil, terr
		}
	}
	if moved == nil {
		return nil, nil, err
	}
	security, verr := verifyDevice(roots, AlgP256, id, b64.EncodeToString(moved), c.CertP256)
	if verr != nil || security != ui.SecuritySoftware && security != ui.SecurityTEE {
		return nil, nil, err
	}
	return roots, moved, nil
}

// WriteDeviceCerts writes c into stateDir's factory/ as InstallDeviceCerts
// does, the development roots' keys removed, unchecked: the factory
// runner's part on a phone, as root, between the keystore's
// CheckDeviceCerts and its InstallDeviceCerts.
func WriteDeviceCerts(stateDir string, c DeviceCerts) error {
	roots, err := ParseRoots(c.Root)
	if err != nil {
		return err
	}
	return writeDeviceCerts(stateDir, roots, c)
}

func writeDeviceCerts(stateDir string, roots *Roots, c DeviceCerts) error {
	if err := writeChanged(RootPubPath(stateDir), []byte(roots.String()), 0o644); err != nil {
		return err
	}
	if err := writeChanged(deviceCertPath(stateDir), []byte(c.Cert+"\n"), 0o644); err != nil {
		return err
	}
	if c.CertSM2 != "" {
		if err := writeChanged(deviceCertSM2Path(stateDir), []byte(c.CertSM2+"\n"), 0o644); err != nil {
			return err
		}
	}
	if c.CertP256 != "" {
		if err := writeChanged(deviceCertP256Path(stateDir), []byte(c.CertP256+"\n"), 0o644); err != nil {
			return err
		}
	} else if err := removeThere(deviceCertP256Path(stateDir)); err != nil {
		return err
	}
	for _, k := range devRootKeys {
		if err := removeThere(filepath.Join(stateDir, "factory", k)); err != nil {
			return err
		}
	}
	return nil
}

// remove is os.Remove; a test makes factory/ a read-only mount with it.
var remove = os.Remove

// removeThere removes path where it is there: unlink asks for a writable
// mount before it looks the name up, and factory/ is a read-only one in
// keystored's sandbox on a phone (docs/17 §5.8).
func removeThere(path string) error {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err := remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// checkCertSecurity is verifyDevice's check of alg's device certificate,
// refusing one that says the device key of that chain lives somewhere
// safer than this keystore's backend keeps it.
func (s *Store) checkCertSecurity(roots *Roots, alg, deviceID, devicePub, deviceCert string) error {
	security, err := verifyDevice(roots, alg, deviceID, devicePub, deviceCert)
	if level := s.be.DeviceLevel(alg); err == nil && security != ui.SecuritySoftware && security != level {
		return fmt.Errorf("the certificate says the device key is kept in %s, but this keystore keeps it in %s", security, level)
	}
	return err
}

// certSecurity is where a device certificate of this store says the device
// key lives: InstallCert checked the certificate, and a development root's
// says software.
func certSecurity(cert string) string {
	if security, _, err := splitDeviceCert(cert); err == nil {
		return security
	}
	return ui.SecuritySoftware
}

func loadOrCreateKey(path string) (ed25519.PrivateKey, error) {
	if b, err := os.ReadFile(path); err == nil {
		seed, err := b64.DecodeString(string(trim(b)))
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, fmt.Errorf("corrupt key %s", path)
		}
		return ed25519.NewKeyFromSeed(seed), nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return priv, statefile.Write(path, []byte(b64.EncodeToString(priv.Seed())+"\n"), 0o600)
}

func loadOrCreateSM2(path string) (*gm.PrivateKey, error) {
	if b, err := os.ReadFile(path); err == nil {
		raw, err := b64.DecodeString(string(trim(b)))
		if err != nil {
			return nil, fmt.Errorf("corrupt key %s", path)
		}
		return gm.NewPrivateKey(raw)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	k, err := gm.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return k, statefile.Write(path, []byte(b64.EncodeToString(k.Bytes())+"\n"), 0o600)
}

func trim(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}

func writeJSON(path string, v any) error {
	b, _ := json.MarshalIndent(v, "", "  ")
	return statefile.Write(path, b, 0o600)
}

// writeJSONKeep is writeJSON keeping a copy (statefile.WriteKeep): the
// PINs' files, whose loss would leave the phone locked for good.
func writeJSONKeep(path string, v any) error {
	b, _ := json.MarshalIndent(v, "", "  ")
	return statefile.WriteKeep(path, b, 0o600)
}

// safeName is an app ID or key alias: one path element, never "." or "..".
var safeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// MaxOrigin bounds a mini-program's name inside an identity.
const MaxOrigin = 64

// CheckIdentity is the rule for an identity: an app ID, or "app/origin" for
// a mini-program hosted by the app.
func CheckIdentity(identity string) error {
	app, origin, hosted := strings.Cut(identity, "/")
	if !safeName.MatchString(app) {
		return errors.New("invalid app id")
	}
	if hosted && (origin == "" || utf8.RuneCountInString(origin) > MaxOrigin || !utf8.ValidString(origin) ||
		strings.ContainsFunc(origin, func(r rune) bool { return r == '/' || unicode.IsControl(r) })) {
		return errors.New("invalid mini-program origin")
	}
	return nil
}

// keyDir is where an identity's keys live. A mini-program's keys are its own
// (a host cannot sign as its mini-programs, nor they as the host or each
// other) and sit under the host's directory, so they go with the host.
func (s *Store) keyDir(identity string) (string, error) {
	if err := CheckIdentity(identity); err != nil {
		return "", err
	}
	if s.ce.locked.Load() {
		return "", ErrCredentialLocked
	}
	app, origin, hosted := strings.Cut(identity, "/")
	dir := filepath.Join(inClass(s.dir, datacrypt.CE, "apps"), app)
	if !hosted {
		return dir, nil
	}
	sum := sha256.Sum256([]byte(origin))
	return filepath.Join(dir, "origin-"+hex.EncodeToString(sum[:8])), nil
}

// Forget deletes every key of an identity. An app's are its own, its
// mini-programs' and its push key: called on uninstall, so an app later
// installed under the same ID (possibly from another developer) starts
// without them. A mini-program's ("app/origin") are its own alone: called
// when its host deletes it, so one installed later under its name starts
// without them.
func (s *Store) Forget(identity string) error {
	if err := CheckIdentity(identity); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ce.locked.Load() {
		return ErrCredentialLocked
	}
	apps, pushes := inClass(s.dir, datacrypt.CE, "apps"), inClass(s.dir, datacrypt.CE, "push")
	if host, _, hosted := strings.Cut(identity, "/"); hosted {
		dir, err := s.keyDir(identity)
		if err != nil {
			return err
		}
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		statefile.SyncDir(filepath.Join(apps, host))
		return nil
	}
	app := identity
	if err := os.RemoveAll(filepath.Join(apps, app)); err != nil {
		return err
	}
	for _, name := range []string{app + ".key", app + ".prev.key"} {
		p := filepath.Join(pushes, name)
		if err := statefile.Remove(p); err != nil {
			return err
		}
		for _, aside := range []string{p + ".damaged", p + statefile.Bak + ".damaged"} {
			if err := os.Remove(aside); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	statefile.SyncDir(apps)
	statefile.SyncDir(pushes)
	return nil
}

// Counter is the value of the backend's monotonic counter name, one more
// first when inc (Backend.Counter).
func (s *Store) Counter(name string, inc bool) (uint64, error) {
	if !safeName.MatchString(name) {
		return 0, errors.New("invalid counter name")
	}
	return s.be.Counter(name, inc)
}

// checkAlg refuses an algorithm the keystore has no chain of.
func checkAlg(alg string) error {
	if alg != "" && alg != AlgSM2 && alg != AlgP256 {
		return fmt.Errorf("unknown key algorithm %q", alg)
	}
	return nil
}

func (s *Store) key(app, alias string, userAuth bool, alg string) (*appKey, error) {
	if err := checkAlg(alg); err != nil {
		return nil, err
	}
	dir, err := s.keyDir(app)
	if err != nil {
		return nil, err
	}
	if !safeName.MatchString(alias) {
		return nil, errors.New("invalid key alias")
	}
	path := filepath.Join(dir, alias+".json")
	var k appKey
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &k); err != nil {
			return nil, err
		}
		if k.Bio {
			return nil, fmt.Errorf("key %q is bound to the fingerprints", alias)
		}
		if k.UserAuth != userAuth {
			return nil, fmt.Errorf("key %q exists with user_auth=%v", alias, k.UserAuth)
		}
		if k.Alg != alg {
			return nil, fmt.Errorf("key %q exists with algorithm %q", alias, algName(k.Alg))
		}
	} else {
		k, err = s.newKey(alg, KeyCert{App: app, Alias: alias, UserAuth: userAuth})
		if err != nil {
			return nil, err
		}
		k.UserAuth = userAuth
		if err := writeJSON(path, k); err != nil {
			return nil, err
		}
	}
	return &k, nil
}

// newKey has the backend make an app key of the algorithm, certified by
// the device key of that algorithm's chain; Priv is the backend's blob.
func (s *Store) newKey(alg string, c KeyCert) (appKey, error) {
	k := appKey{Alg: alg}
	if _, cert := s.deviceChain(alg); alg != "" && cert == "" {
		return k, noChainCert(alg)
	}
	made, err := s.be.NewAppKey(alg, c)
	if err != nil {
		return k, err
	}
	k.Priv, k.Pub, k.Cert = made.Blob, made.Pub, made.Cert
	return k, nil
}

func algName(alg string) string {
	if alg == "" {
		return "ed25519"
	}
	return alg
}

// PushKey is the public half of the app's end-to-end push key (X25519),
// created on first use; the private half never leaves the keystore (in
// production the TEE), which opens sealed push data for the app instead.
func (s *Store) PushKey(app string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.pushPath(app)
	if err != nil {
		return "", err
	}
	return s.be.PushKey(p)
}

// RotatePush replaces the app's push key (an app rotates it when its server
// asks, or after a suspected leak) and returns the new public half. The
// previous key still opens what was sealed before the server learnt the new
// one; the one before it is gone, and so is whatever was sealed to it. The
// current key is written whole as the previous one before it is replaced:
// a power cut in between leaves the key the server knows able to open.
func (s *Store) RotatePush(app string) (string, error) {
	cur, err := s.pushPath(app)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.be.RotatePush(cur, prevKey(cur))
}

// OpenPush decrypts push data sealed to the app's key, or to the key it
// replaced.
func (s *Store) OpenPush(app, sealed string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := s.pushPath(app)
	if err != nil {
		return nil, err
	}
	return s.be.OpenPush(cur, prevKey(cur), sealed)
}

func prevKey(cur string) string { return strings.TrimSuffix(cur, ".key") + ".prev.key" }

// pushPath is where the app's push key is kept. The backend makes it on
// first use, under s.mu: two first uses at once would each make one and
// hand it out, and the one the other's write replaced, which the app's
// server may have, opens nothing.
func (s *Store) pushPath(app string) (string, error) {
	if !safeName.MatchString(app) {
		return "", errors.New("invalid app id")
	}
	if s.ce.locked.Load() {
		return "", ErrCredentialLocked
	}
	return filepath.Join(inClass(s.dir, datacrypt.CE, "push"), app+".key"), nil
}

// proof has the backend sign digest with k, the app's key alias, a key that
// needs the user on token (Backend.SignApp).
func (s *Store) proof(app, alias string, k *appKey, digest, token string) (*ui.KeyProof, error) {
	devPub, devCert := s.deviceChain(k.Alg)
	if k.Alg == AlgP256 && devCert == "" {
		return nil, noChainCert(k.Alg)
	}
	sig, err := s.be.SignApp(k.Alg, AppKey{Blob: k.Priv, Pub: k.Pub, Cert: k.Cert}, KeyCert{App: app, Alias: alias, UserAuth: k.UserAuth, Bio: k.Bio}, token, []byte(digest))
	if err != nil {
		return nil, err
	}
	return &ui.KeyProof{
		Alg: k.Alg, Digest: digest, Sig: sig,
		AppID: app, KeyAlias: alias, AppPub: k.Pub, AppKeyCert: k.Cert, UserAuth: k.UserAuth, Bio: k.Bio,
		DeviceID: s.deviceID, DevicePub: devPub, DeviceCert: devCert, Security: s.proofSecurity(devCert),
	}, nil
}

// proofSecurity is where the backend keeps app keys and checks the PIN or
// finger they need (Backend.Level), software unless devCert, the
// certificate of the device key that certified the app key, states that
// level too. The certificate's level is the device key's alone: with only
// that key in a TEE, root still makes proofs with software app keys.
func (s *Store) proofSecurity(devCert string) string {
	if level := s.be.Level(); level != ui.SecuritySoftware && certSecurity(devCert) == level {
		return level
	}
	return ui.SecuritySoftware
}

// deviceChain is the device key and certificate of an algorithm's chain.
func (s *Store) deviceChain(alg string) (pub, cert string) {
	switch alg {
	case AlgSM2:
		return s.devPubSM2, s.devCertSM2
	case AlgP256:
		return s.devPubP256, s.devCertP256
	}
	return s.devPub, s.devCert
}

// noChainCert: the device has no certificate on alg's chain (the factory
// issued none).
func noChainCert(alg string) error {
	if alg == AlgP256 {
		return errors.New("this device has no P-256 certificate")
	}
	return errors.New("this device has no SM2 certificate")
}

// Sign signs with an app-scoped key that does not require user presence
// (e.g. rotating payment codes).
func (s *Store) Sign(app, alias, alg, payload string) (*ui.KeyProof, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, err := s.key(app, alias, false, alg)
	if err != nil {
		return nil, err
	}
	return s.proof(app, alias, k, SignDigestAlg(alg, app, alias, payload), "")
}

// Confirm verifies the payment PIN collected by the trusted UI and signs the
// prompt and payload with a user-auth-bound key, on the token the backend
// made of the PIN. A refused PIN is ErrWrongPIN, or ErrPINWait once wrong
// ones in a row ask for a wait; the PINResult says how many tries are left
// before one, or how long it is. A prompt with a "|" (CheckPrompt) is
// refused before the PIN counts.
func (s *Store) Confirm(app, alias, alg, prompt, payload, pin string) (*ui.KeyProof, PINResult, error) {
	if err := CheckPrompt(prompt); err != nil {
		return nil, PINResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.ce.locked.Load():
		return nil, PINResult{}, ErrCredentialLocked
	case s.py.damaged:
		return nil, PINResult{}, ErrPayDamaged
	}
	r, err := s.checkPay(pin, random64())
	switch {
	case err != nil:
		return nil, PINResult{}, err
	case !r.OK && r.WaitMS > 0:
		return nil, r, ErrPINWait
	case !r.OK:
		return nil, r, ErrWrongPIN
	}
	k, err := s.key(app, alias, true, alg)
	if err != nil {
		return nil, PINResult{}, err
	}
	p, err := s.proof(app, alias, k, ConfirmDigestAlg(alg, app, alias, prompt, payload), r.Token)
	return p, PINResult{OK: true}, err
}

// Attest vouches for the device and its boot state to the app's server, on
// the Ed25519 chain or (alg "sm2", "p256") the SM2 or P-256 one, with no
// risk signals; AttestEnv adds them. For ProvisionApp it signs
// ProvisionMsg (v0) of CSR's two keys, as a keystore older than its P-256
// key did; AttestProvision is what keystored gives a station.
func (s *Store) Attest(app, nonce, alg string) (*ui.Attestation, error) {
	return s.attest(app, nonce, alg, nil, false)
}

// AttestProvision is the factory station's attestation (ProvisionApp, on
// alg's chain, no risk signals): over ProvisionMsgV1, which names the
// request's P-256 key beside its other two, so that the CSR keystored
// answers (StationCSR) passes VerifyPossession only with that key in it,
// and the Ed25519 key vouches for it. Where that is the TA's key a station
// is to certify, it signs on the P-256 chain, under no certificate yet.
func (s *Store) AttestProvision(nonce, alg string) (*ui.Attestation, error) {
	return s.attest(ProvisionApp, nonce, alg, nil, true)
}

// AttestEnv is Attest with the risk signals signed beside the statement:
// developer mode and USB debugging are the caller's word (the Shell's, the
// only caller keystored takes them from: phone-pushd's group may ask for
// no signals), whether the device was ever unlocked and the platform level
// are the keystore's own.
func (s *Store) AttestEnv(app, nonce, alg string, developerMode, usbDebugging bool) (*ui.Attestation, error) {
	return s.AttestWith(app, nonce, alg, ui.AttestSignals{DeveloperMode: developerMode, USBDebugging: usbDebugging})
}

// AttestWith is AttestEnv with all of the caller's signals: developer
// mode, USB debugging and whether the app is a development build (with
// its developer key); EverUnlocked and Level in env are not taken.
func (s *Store) AttestWith(app, nonce, alg string, env ui.AttestSignals) (*ui.Attestation, error) {
	env.EverUnlocked, env.Level = s.EverUnlocked(), ui.PlatformLevel
	if !env.DevInstall {
		env.DevKey = ""
	}
	return s.attest(app, nonce, alg, &env, false)
}

func (s *Store) attest(app, nonce, alg string, signals *ui.AttestSignals, provisionV1 bool) (*ui.Attestation, error) {
	if err := CheckAttest(app, nonce); err != nil {
		return nil, err
	}
	if err := checkAlg(alg); err != nil {
		return nil, err
	}
	unlocked := s.Unlocked()
	s.mu.Lock()
	defer s.mu.Unlock()
	boot := s.boot.State()
	if unlocked {
		boot = BootUnlocked
	}
	pub, cert := s.deviceChain(alg)
	switch moving := s.newP256(); {
	case alg == AlgP256 && app == ProvisionApp && provisionV1 && moving != nil:
		pub, cert = b64.EncodeToString(moving), ""
	case alg != "" && cert == "":
		return nil, noChainCert(alg)
	}
	sigs, err := s.be.Attest(alg, Statement{App: app, Nonce: nonce, Boot: boot, ProvisionV1: provisionV1, Signals: signals})
	if err != nil {
		return nil, err
	}
	return &ui.Attestation{Alg: alg, DeviceID: s.deviceID, DevicePub: pub, DeviceCert: cert, AppID: app, Nonce: nonce, Boot: sigs.Boot,
		Sig: sigs.Sig, SigSignals: sigs.SigSignals, SigSignalsV2: sigs.SigSignalsV2, Signals: signals, Security: certSecurity(cert)}, nil
}
