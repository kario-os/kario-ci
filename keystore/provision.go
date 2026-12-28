package keystore

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kario-os/kario/gm"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// The factory station's side of provisioning (cmd/phone-provision): the
// certifier's CA signs each device's certificate, so relying parties trust
// the CA's root instead of anything a device says about itself. In
// production the CA key sits in an HSM and the station talks to the
// device over USB.

// CA is the certifier's signing keys (Ed25519 and SM2) and their roots in
// root.pub form. Key is an ed25519.PrivateKey or a crypto.Signer holding
// one (an HSM's), and certifies the devices' P-256 keys too; SM2 is the key
// itself, as PKCS#11 has no standard SM2 mechanism to reach one in an HSM
// with.
type CA struct {
	Key  crypto.Signer
	SM2  *gm.PrivateKey
	Root string
}

// LoadCA reads the CA in dir, making the keys it lacks on first use.
func LoadCA(dir string) (*CA, error) {
	keyPath := filepath.Join(dir, "ca.key")
	var key ed25519.PrivateKey
	if raw, err := os.ReadFile(keyPath); err == nil {
		seed, err := b64.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, fmt.Errorf("corrupt %s", keyPath)
		}
		key = ed25519.NewKeyFromSeed(seed)
	} else {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		_, k, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(keyPath, []byte(b64.EncodeToString(k.Seed())+"\n"), 0o600); err != nil {
			return nil, err
		}
		key = k
	}
	sm2, err := loadOrCreateSM2(filepath.Join(dir, "ca-sm2.key"))
	if err != nil {
		return nil, err
	}
	roots := &Roots{Ed25519: key.Public().(ed25519.PublicKey), SM2: &sm2.PublicKey}
	ca := &CA{Key: key, SM2: sm2, Root: roots.String()}
	return ca, os.WriteFile(filepath.Join(dir, "root.pub"), []byte(ca.Root), 0o644)
}

// CSR is what a device's keystore hands the station to certify: its ID and
// public keys (no P-256 key from a keystore older than it).
type CSR struct {
	DeviceID      string `json:"device_id"`
	DevicePub     string `json:"device_pub"`
	DevicePubSM2  string `json:"device_pub_sm2"`
	DevicePubP256 string `json:"device_pub_p256,omitempty"`
}

// ErrCSRBar refuses a CSR with a "|" in a field (CheckCSR).
var ErrCSRBar = errors.New(`a certificate request cannot hold "|"`)

// ErrCSRDeviceID refuses a CSR whose device ID is not its Ed25519 key's
// (CheckCSR).
var ErrCSRDeviceID = errors.New("a certificate request's device ID is not its Ed25519 key's")

// CheckCSR is the rule for what a device asks the certifier to sign, kept
// by Certify, VerifyPossession, VerifyPossessionSM2 and
// VerifyPossessionP256. A device certificate joins the device ID and a
// key with "|", so an SM2 or P-256 key "Y|<key>" of device "PH-x" would be
// certified as key <key> of device "PH-x|Y": no field holds one. The
// device ID is DeviceIDFor the Ed25519 key, given in standard base64 as
// the keystore gives it: relying parties (pushgw's takeover rule,
// antitheft's binding) trust the certified ID, so a unit certified under
// another's ID would stand in for it. A keystore's ID is "PH-" and hex,
// its keys base64.
func CheckCSR(csr CSR) error {
	for _, f := range []string{csr.DeviceID, csr.DevicePub, csr.DevicePubSM2, csr.DevicePubP256} {
		if strings.Contains(f, "|") {
			return ErrCSRBar
		}
	}
	pub, err := b64.DecodeString(csr.DevicePub)
	if err != nil || len(pub) != ed25519.PublicKeySize || b64.EncodeToString(pub) != csr.DevicePub || DeviceIDFor(pub) != csr.DeviceID {
		return ErrCSRDeviceID
	}
	return nil
}

// DeviceCerts are a device's certificates and the roots they chain to.
type DeviceCerts struct {
	Cert     string `json:"cert"`
	CertSM2  string `json:"cert_sm2"`
	CertP256 string `json:"cert_p256,omitempty"`
	Root     string `json:"root"`
}

// ProvisionApp is the app the device's attestation names when a station
// asks for its certificates: it proves the device holds the key in its CSR,
// and signs ProvisionMsg (ProvisionMsgV1 from keystored on a device with a
// P-256 key), not AttestMsg.
const ProvisionApp = "system.provision"

// ReadCSR asks the keystore behind sock for the device's public keys.
func ReadCSR(sock string) (CSR, error) { return readCSR(sock, nil) }

// ReadStationCSR is ReadCSR for a station that is to certify the keys: it
// asks for the P-256 key in the TA where the device's is in software
// (Store.StationCSR), which a keystore older than that request ignores.
func ReadStationCSR(sock string) (CSR, error) {
	return readCSR(sock, map[string]bool{"p256_tee": true})
}

func readCSR(sock string, params any) (CSR, error) {
	var csr CSR
	cl, err := wire.Dial(sock)
	if err != nil {
		return csr, err
	}
	defer cl.Close()
	if err := cl.Call(svc.KeyCSR, params, &csr); err != nil {
		return csr, err
	}
	if csr.DeviceID == "" || csr.DevicePub == "" || csr.DevicePubSM2 == "" {
		return csr, errors.New("the device sent no key")
	}
	return csr, nil
}

// AttestFor has the keystore behind sock attest nonce as the device, for
// ProvisionApp, on the Ed25519 chain.
func AttestFor(sock, nonce string) (*ui.Attestation, error) { return attestFor(sock, nonce, "") }

// AttestForSM2 is AttestFor on the SM2 chain: the device's SM2 key signs.
func AttestForSM2(sock, nonce string) (*ui.Attestation, error) {
	return attestFor(sock, nonce, AlgSM2)
}

// AttestForP256 is AttestFor on the P-256 chain: the device's P-256 key
// signs.
func AttestForP256(sock, nonce string) (*ui.Attestation, error) {
	return attestFor(sock, nonce, AlgP256)
}

func attestFor(sock, nonce, alg string) (*ui.Attestation, error) {
	cl, err := wire.Dial(sock)
	if err != nil {
		return nil, err
	}
	defer cl.Close()
	var att ui.Attestation
	return &att, cl.Call(svc.KeyAttest, map[string]string{"app": ProvisionApp, "nonce": nonce, "alg": alg}, &att)
}

// TEEEvidenceFor asks the keystore behind sock for its TA's statement of
// the device's keys for nonce (Store.TEEEvidence): nil from a keystore
// whose device keys are in software.
func TEEEvidenceFor(sock, nonce string) (*TEEEvidence, error) {
	cl, err := wire.Dial(sock)
	if err != nil {
		return nil, err
	}
	defer cl.Close()
	var ev *TEEEvidence
	if err := cl.Call(svc.KeyTEEStatement, map[string]string{"nonce": nonce}, &ev); err != nil {
		return nil, err
	}
	return ev, nil
}

// ErrProvisionForm refuses a provisioning attestation over AttestMsg, as
// keystores made it before ProvisionMsg: it names neither device key, so
// the Ed25519 one vouched for no SM2 key.
var ErrProvisionForm = errors.New("the attestation names neither device key (a keystore older than the provisioning message)")

// ErrProvisionP256 refuses a provisioning attestation over ProvisionMsg
// v0 for a CSR that names a P-256 key: v0 names none, so no device key
// vouched for it, and a station could have a P-256 key of its own
// certified beside the attestation of a unit whose keystore is older than
// ProvisionMsgV1.
var ErrProvisionP256 = errors.New("the attestation names no P-256 key, and the request names one (a keystore older than the provisioning message v1)")

// VerifyPossession checks that the device in csr signed the attestation
// on the Ed25519 chain with the key the CSR names (before any certificate
// exists for it), over the provisioning message of the CSR's keys
// (ProvisionMsgFor: ProvisionMsgV1 where it names a P-256 key, refusing
// v0 then; v0 where it names none), so that the key the device ID comes
// from vouches for the SM2 and P-256 keys beside it, and that its boot
// state may be certified (CertifiableBoot). A keystore with a P-256 key
// signs v1 for a station, which therefore cannot leave the key out of
// the CSR either. As VerifyAttestation, it refuses a nonce or boot state
// with a "|" (CheckAttest), and a CSR that breaks CheckCSR.
func VerifyPossession(csr CSR, a *ui.Attestation, nonce string) error {
	return verifyPossession(csr, a, nonce, "", csr.DevicePub)
}

// VerifyPossessionSM2 is VerifyPossession for the CSR's SM2 key, with an
// attestation on the SM2 chain for the same nonce: without it the SM2
// root would certify any SM2 key a unit names. An unprovisioned keystore
// attests there under its development certificate (certifyHere), which
// this ignores as VerifyPossession ignores the Ed25519 one. It proves the
// SM2 key held; that the unit's Ed25519 key vouches for it is
// VerifyPossession's, so a station checks both.
func VerifyPossessionSM2(csr CSR, a *ui.Attestation, nonce string) error {
	return verifyPossession(csr, a, nonce, AlgSM2, csr.DevicePubSM2)
}

// VerifyPossessionP256 is VerifyPossessionSM2 for the CSR's P-256 key,
// over ProvisionMsgV1: it proves the key held, and that it vouches for
// the unit's two other keys. That the Ed25519 key vouches for it is
// VerifyPossession's: with all three passed, a CA may certify the P-256
// key of a unit that a station it does not trust relays.
func VerifyPossessionP256(csr CSR, a *ui.Attestation, nonce string) error {
	if csr.DevicePubP256 == "" {
		return errors.New("the request names no P-256 key")
	}
	return verifyPossession(csr, a, nonce, AlgP256, csr.DevicePubP256)
}

func verifyPossession(csr CSR, a *ui.Attestation, nonce, alg, pub string) error {
	if err := CheckCSR(csr); err != nil {
		return err
	}
	if err := CheckAttest(ProvisionApp, nonce); err != nil {
		return err
	}
	if a == nil {
		return errors.New("no attestation")
	}
	if a.Alg != alg {
		return fmt.Errorf("the attestation is on the %s chain, not the %s one", algName(a.Alg), algName(alg))
	}
	if a.DeviceID != csr.DeviceID || a.DevicePub != pub || a.AppID != ProvisionApp || a.Nonce != nonce {
		return errors.New("the attestation is for another device, app or nonce")
	}
	if err := checkBoot(a.Boot); err != nil {
		return err
	}
	if !verifyApp(alg, pub, ProvisionMsgFor(csr, a.Nonce, a.Boot), a.Sig) {
		if verifyApp(alg, pub, AttestMsg(a.DeviceID, a.AppID, a.Nonce, a.Boot), a.Sig) {
			return ErrProvisionForm
		}
		if csr.DevicePubP256 != "" && verifyApp(alg, pub, ProvisionMsg(a.DeviceID, a.Nonce, a.Boot, csr.DevicePub, csr.DevicePubSM2), a.Sig) {
			return ErrProvisionP256
		}
		if alg == "" {
			keys := "the SM2 key the request names is not the device's, the request leaves out the device's P-256 key"
			if csr.DevicePubP256 != "" {
				keys = "the SM2 key or the P-256 key the request names is not the device's"
			}
			return errors.New("the device did not sign the attestation of the request's keys with its key: " + keys + ", or the attestation is not as the device signed it")
		}
		return errors.New("the device did not sign the attestation of the request's keys with its key")
	}
	return CertifiableBoot(a.Boot)
}

// CertifiableBoot: a unit is certified only when it booted green (locked,
// verified with Kario's key), or with a simulated boot state (the
// emulator's runqemu path, a developer machine: Kario's bootloaders always
// say how a phone booted).
func CertifiableBoot(boot string) error {
	switch state, _ := ParseBoot(boot); state {
	case BootGreen, BootState:
		return nil
	default:
		return fmt.Errorf("the unit's boot state is %s, not green", state)
	}
}

// Certify signs the device's keys as software ones (CertifySecurity).
func (ca *CA) Certify(csr CSR) (DeviceCerts, error) {
	return ca.CertifySecurity(csr, ui.SecuritySoftware)
}

// CertifySecurity signs the device's keys, stating one level for every
// chain (CertifyLevels): the P-256 key's too where the CSR names one.
func (ca *CA) CertifySecurity(csr CSR, security string) (DeviceCerts, error) {
	lv := Levels{Ed25519: security, SM2: security}
	if csr.DevicePubP256 != "" {
		lv.P256 = security
	}
	return ca.CertifyLevels(csr, lv)
}

// Levels are where the station had a device's keys made (ui.Security*),
// each chain's own: what its Ed25519, its SM2 and its P-256 certificate
// state. A TEE that keeps only the Ed25519 key is tee on that chain and
// software on the others, as InstallCert checks each chain against
// Backend.DeviceLevel. P256 empty certifies no P-256 key: a station that
// has not checked the unit holds it (VerifyPossessionP256) and vouches
// for it (VerifyPossession over ProvisionMsgV1) leaves it so.
type Levels struct {
	Ed25519, SM2, P256 string
}

// CertifyLevels signs the device's keys, each chain's certificate stating
// its own level, refusing a CSR that breaks CheckCSR: a "|", or a device
// ID that is not its Ed25519 key's; an Ed25519 or SM2 level left empty is
// refused too. The P-256 key is certified, by the Ed25519 CA key, only
// with a P256 level and a key in the CSR. The level is the station's word
// and what verifiers answer (Judge); software keys get the certificates
// they always got.
func (ca *CA) CertifyLevels(csr CSR, lv Levels) (DeviceCerts, error) {
	if err := CheckCSR(csr); err != nil {
		return DeviceCerts{}, err
	}
	certSM2, err := SignDeviceCertSM2Security(ca.SM2, csr.DeviceID, csr.DevicePubSM2, lv.SM2)
	if err != nil {
		return DeviceCerts{}, err
	}
	cert, err := SignDeviceCertSecurity(ca.Key, csr.DeviceID, csr.DevicePub, lv.Ed25519)
	if err != nil {
		return DeviceCerts{}, err
	}
	var certP256 string
	if lv.P256 != "" && csr.DevicePubP256 != "" {
		if certP256, err = SignDeviceCertP256Security(ca.Key, csr.DeviceID, csr.DevicePubP256, lv.P256); err != nil {
			return DeviceCerts{}, err
		}
	}
	return DeviceCerts{Cert: cert, CertSM2: certSM2, CertP256: certP256, Root: ca.Root}, nil
}

// InstallCerts hands the keystore behind sock its certificates.
func InstallCerts(sock string, c DeviceCerts) error { return certsCall(sock, svc.KeyInstallCert, c) }

// CheckCerts asks the keystore behind sock whether c certifies its device,
// as InstallCerts would, writing nothing (Store.CheckDeviceCerts).
func CheckCerts(sock string, c DeviceCerts) error { return certsCall(sock, svc.KeyCheckCert, c) }

func certsCall(sock, method string, c DeviceCerts) error {
	cl, err := wire.Dial(sock)
	if err != nil {
		return err
	}
	defer cl.Close()
	return cl.Call(method, map[string]string{"cert": c.Cert, "cert_sm2": c.CertSM2, "cert_p256": c.CertP256, "root": c.Root}, nil)
}

// Provision certifies the device behind the keystore socket with a CA at
// hand (a test, or a station holding the CA itself): it asks for the
// device's public keys, signs them and installs the certificates with the
// roots. It asks for no P-256 key in the TA (ReadCSR, not
// ReadStationCSR), so it moves no P-256 device key a station did not ask
// to move (Store.StationCSR).
func Provision(ca *CA, sock string) (string, error) {
	csr, err := ReadCSR(sock)
	if err != nil {
		return "", err
	}
	certs, err := ca.Certify(csr)
	if err != nil {
		return "", err
	}
	return csr.DeviceID, InstallCerts(sock, certs)
}
