package keystore_test

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/gm"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// hsmKey is a CA key held elsewhere (an HSM): only a crypto.Signer.
type hsmKey struct{ k ed25519.PrivateKey }

func (h hsmKey) Public() crypto.PublicKey { return h.k.Public() }
func (h hsmKey) Sign(r io.Reader, msg []byte, o crypto.SignerOpts) ([]byte, error) {
	return h.k.Sign(r, msg, o)
}

// A CA whose Ed25519 key is only a crypto.Signer certifies a device whose
// attestation then chains to the CA's roots; a key that is not Ed25519 is
// refused.
func TestCASigner(t *testing.T) {
	file, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ca := &keystore.CA{Key: hsmKey{file.Key.(ed25519.PrivateKey)}, SM2: file.SM2, Root: file.Root}
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := ks.CSR()
	certs, err := ca.Certify(keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: ks.DevicePubP256()})
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.InstallDeviceCerts(certs); err != nil {
		t.Fatal(err)
	}
	roots, _ := keystore.ParseRoots(ca.Root)
	for _, alg := range []string{"", keystore.AlgP256} {
		att, _ := ks.Attest("com.example.pay", "n1", alg)
		if err := keystore.VerifyAttestation(roots, att, "com.example.pay", "n1"); err != nil {
			t.Fatalf("the device does not chain to the CA (%q): %v", alg, err)
		}
	}
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if _, err := keystore.SignDeviceCert(ec, id, pub); err == nil {
		t.Fatal("an ECDSA CA key signed a device certificate")
	}
	if _, err := keystore.SignDeviceCertP256(ec, id, ks.DevicePubP256()); err == nil {
		t.Fatal("an ECDSA CA key signed a P-256 device certificate")
	}
}

// A device certificate joins the device ID and the key with "|", and the
// attestation a station checks proves the Ed25519 key only, so Certify used
// to sign an SM2 key "Y|<key>" of device <id> into a certificate of key
// <key> for device "<id>|Y", whose attestations then chained to the CA.
// Certify and VerifyPossession refuse a CSR with a "|" in any field
// (CheckCSR); a keystore's own CSR is certified as before.
func TestCertifyRefusesCSRWithBar(t *testing.T) {
	ca, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	roots, _ := keystore.ParseRoots(ca.Root)
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := ks.CSR()
	att, err := ks.Attest(keystore.ProvisionApp, "s", "")
	if err != nil {
		t.Fatal(err)
	}
	k, _ := gm.GenerateKey(rand.Reader)
	key := base64.StdEncoding.EncodeToString(k.PublicKey.Bytes())
	split := keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: "Y|" + key}
	if certs, err := ca.Certify(split); err == nil {
		a := &ui.Attestation{Alg: keystore.AlgSM2, DeviceID: id + "|Y", DevicePub: key, DeviceCert: certs.CertSM2,
			AppID: "com.example.pay", Nonce: "n", Boot: att.Boot}
		sig, _ := gm.Sign(rand.Reader, k, gm.DefaultUID, keystore.AttestMsg(a.DeviceID, a.AppID, a.Nonce, a.Boot))
		a.Sig = base64.StdEncoding.EncodeToString(sig)
		if keystore.VerifyAttestation(roots, a, "com.example.pay", "n") == nil {
			t.Errorf("%s's SM2 key %q was certified as key %s of device %q", id, split.DevicePubSM2, key, a.DeviceID)
		}
	}
	for _, bad := range []keystore.CSR{
		split,
		{DeviceID: id + "|Y", DevicePub: pub, DevicePubSM2: pubSM2},
		{DeviceID: id, DevicePub: pub + "|", DevicePubSM2: pubSM2},
		{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: "Y|" + ks.DevicePubP256()},
	} {
		if _, err := ca.Certify(bad); err == nil {
			t.Errorf("certified %+v", bad)
		}
	}
	if keystore.VerifyPossession(split, att, "s") == nil {
		t.Errorf("the possession check passed a CSR with the SM2 key %q", split.DevicePubSM2)
	}
	own := keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	if err := keystore.VerifyPossession(own, att, "s"); err != nil {
		t.Fatalf("the keystore's own CSR: %v", err)
	}
	if _, err := ca.Certify(own); err != nil {
		t.Fatalf("the keystore's own CSR: %v", err)
	}
}

// Relying parties trust the device ID a certificate names (pushgw's
// takeover rule, antitheft's binding), and nothing tied it to the key: a
// unit with its own key k could have k certified under another unit's ID,
// and k's attestations then chained to the CA as that unit's. Certify and
// VerifyPossession refuse a CSR whose device ID is not DeviceIDFor its
// Ed25519 key, given as the keystore gives it (CheckCSR).
func TestCertifyOnlyItsOwnDeviceID(t *testing.T) {
	ca, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	roots, _ := keystore.ParseRoots(ca.Root)
	victim, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	victimID, _, _ := victim.CSR()
	boot, err := victim.Attest(keystore.ProvisionApp, "s", "")
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding
	pub, k, _ := ed25519.GenerateKey(rand.Reader)
	key := b64.EncodeToString(pub)
	sm2, _ := gm.GenerateKey(rand.Reader)
	keySM2 := b64.EncodeToString(sm2.PublicKey.Bytes())
	attest := func(id, app, nonce string) *ui.Attestation {
		a := &ui.Attestation{DeviceID: id, DevicePub: key, AppID: app, Nonce: nonce, Boot: boot.Boot}
		msg := keystore.AttestMsg(a.DeviceID, a.AppID, a.Nonce, a.Boot)
		if app == keystore.ProvisionApp {
			msg = keystore.ProvisionMsg(a.DeviceID, a.Nonce, a.Boot, key, keySM2)
		}
		a.Sig = b64.EncodeToString(ed25519.Sign(k, msg))
		return a
	}
	taken := keystore.CSR{DeviceID: victimID, DevicePub: key, DevicePubSM2: keySM2}
	if err := keystore.VerifyPossession(taken, attest(victimID, keystore.ProvisionApp, "s"), "s"); !errors.Is(err, keystore.ErrCSRDeviceID) {
		t.Errorf("the possession check passed key %s under %s's ID: %v", key, victimID, err)
	}
	if certs, err := ca.Certify(taken); !errors.Is(err, keystore.ErrCSRDeviceID) {
		t.Errorf("key %s was certified under %s's ID: %v", key, victimID, err)
		a := attest(victimID, "com.example.pay", "n")
		a.DeviceCert = certs.Cert
		if err == nil && keystore.VerifyAttestation(roots, a, "com.example.pay", "n") == nil {
			t.Errorf("an attestation by key %s chained to the CA as %s's", key, victimID)
		}
	}
	id := keystore.DeviceIDFor(pub)
	for name, bad := range map[string]keystore.CSR{
		"its key not in standard base64": {DeviceID: id, DevicePub: key[:20] + "\n" + key[20:], DevicePubSM2: keySM2},
		"an SM2 key as its Ed25519 one":  {DeviceID: id, DevicePub: keySM2, DevicePubSM2: keySM2},
		"no key":                         {DeviceID: id, DevicePubSM2: keySM2},
	} {
		if _, err := ca.Certify(bad); !errors.Is(err, keystore.ErrCSRDeviceID) {
			t.Errorf("certified %s: %v", name, err)
		}
	}
	own := keystore.CSR{DeviceID: id, DevicePub: key, DevicePubSM2: keySM2}
	if err := keystore.VerifyPossession(own, attest(id, keystore.ProvisionApp, "s"), "s"); err != nil {
		t.Fatalf("key %s under its own ID: %v", key, err)
	}
	if _, err := ca.Certify(own); err != nil {
		t.Fatalf("key %s under its own ID: %v", key, err)
	}
}

// A unit's SM2 attestation passed the possession check of a CSR giving
// its SM2 key as the Ed25519 one, which the CA then certified as an
// Ed25519 key. VerifyPossession takes an attestation on the Ed25519 chain
// only, VerifyPossessionSM2 one on the SM2 chain only.
func TestVerifyPossessionChain(t *testing.T) {
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := ks.CSR()
	ed, err := ks.Attest(keystore.ProvisionApp, "s", "")
	if err != nil {
		t.Fatal(err)
	}
	sm2, err := ks.Attest(keystore.ProvisionApp, "s", keystore.AlgSM2)
	if err != nil {
		t.Fatal(err)
	}
	swapped := keystore.CSR{DeviceID: id, DevicePub: pubSM2, DevicePubSM2: pubSM2}
	if keystore.VerifyPossession(swapped, sm2, "s") == nil {
		t.Errorf("%s's SM2 attestation passed for its SM2 key given as the Ed25519 one", id)
	}
	own := keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	if err := keystore.VerifyPossession(own, sm2, "s"); err == nil || !strings.Contains(err.Error(), "chain") {
		t.Errorf("an SM2 attestation for the Ed25519 key: %v", err)
	}
	if err := keystore.VerifyPossessionSM2(own, ed, "s"); err == nil || !strings.Contains(err.Error(), "chain") {
		t.Errorf("an Ed25519 attestation for the SM2 key: %v", err)
	}
	if err := keystore.VerifyPossession(own, ed, "s"); err != nil {
		t.Fatalf("the keystore's own Ed25519 attestation: %v", err)
	}
}

// The SM2 root certified whatever SM2 key a unit's CSR named: only the
// Ed25519 key signed anything. VerifyPossessionSM2 wants the unit's
// attestation on the SM2 chain, which an unprovisioned keystore makes
// under its development certificate, signed by the SM2 key the CSR names
// for the station's nonce from a boot that may be certified.
func TestVerifyPossessionSM2(t *testing.T) {
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := ks.CSR()
	own := keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	a, err := ks.Attest(keystore.ProvisionApp, "s", keystore.AlgSM2)
	if err != nil || ks.Provisioned() {
		t.Fatalf("an unprovisioned keystore's SM2 attestation: %v", err)
	}
	if err := keystore.VerifyPossessionSM2(own, a, "s"); err != nil {
		t.Fatalf("the keystore's own SM2 key: %v", err)
	}
	other, _ := gm.GenerateKey(rand.Reader)
	claimed := own
	claimed.DevicePubSM2 = base64.StdEncoding.EncodeToString(other.PublicKey.Bytes())
	if keystore.VerifyPossessionSM2(claimed, a, "s") == nil {
		t.Error("passed an SM2 key the unit does not hold")
	}
	if keystore.VerifyPossessionSM2(own, a, "t") == nil {
		t.Error("passed an attestation of another nonce")
	}
	forged := *a
	forged.Boot = keystore.BootGreen
	if keystore.VerifyPossessionSM2(own, &forged, "s") == nil {
		t.Error("passed an attestation whose boot state the key did not sign")
	}
	if err := ks.SetUnlocked(true); err != nil {
		t.Fatal(err)
	}
	unlocked, err := ks.Attest(keystore.ProvisionApp, "s", keystore.AlgSM2)
	if err != nil {
		t.Fatal(err)
	}
	if err := keystore.VerifyPossessionSM2(own, unlocked, "s"); err == nil || !strings.Contains(err.Error(), "not green") {
		t.Errorf("an unlocked unit's SM2 attestation: %v", err)
	}
}

// A station holding an SM2 key of its own took a real unit's Ed25519
// attestation (keystored attests any nonce), signed the SM2 one itself for
// the unit's ID, nonce and boot state, and both checks passed a CSR naming
// its key under the unit's ID: neither attestation named the other key.
// Both sign ProvisionMsg now: the unit's Ed25519 attestation vouches for
// its own SM2 key only, and one of the old form is refused on either chain.
func TestVerifyPossessionBindsBothKeys(t *testing.T) {
	const nonce = "station-1:n"
	unit, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := unit.CSR()
	own := keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	ed, err := unit.Attest(keystore.ProvisionApp, nonce, "")
	if err != nil {
		t.Fatal(err)
	}
	sm2, err := unit.Attest(keystore.ProvisionApp, nonce, keystore.AlgSM2)
	if err != nil {
		t.Fatal(err)
	}
	possession := func(csr keystore.CSR, ed, sm2 *ui.Attestation) error {
		if err := keystore.VerifyPossession(csr, ed, nonce); err != nil {
			return err
		}
		return keystore.VerifyPossessionSM2(csr, sm2, nonce)
	}
	if err := possession(own, ed, sm2); err != nil {
		t.Fatalf("the unit's own attestations: %v", err)
	}

	b64 := base64.StdEncoding
	station, _ := gm.GenerateKey(rand.Reader)
	stationPub := b64.EncodeToString(station.PublicKey.Bytes())
	taken := keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: stationPub}
	signed := func(msg []byte) *ui.Attestation {
		sig, err := gm.Sign(rand.Reader, station, gm.DefaultUID, msg)
		if err != nil {
			t.Fatal(err)
		}
		return &ui.Attestation{Alg: keystore.AlgSM2, DeviceID: id, DevicePub: stationPub, AppID: keystore.ProvisionApp,
			Nonce: nonce, Boot: ed.Boot, Sig: b64.EncodeToString(sig)}
	}
	old := signed(keystore.AttestMsg(id, keystore.ProvisionApp, nonce, ed.Boot))
	if err := keystore.VerifyPossessionSM2(taken, old, nonce); !errors.Is(err, keystore.ErrProvisionForm) {
		t.Errorf("the station's SM2 key passed under %s's ID on an attestation of the old form: %v", id, err)
	}
	if err := keystore.VerifyPossession(taken, ed, nonce); err == nil || !strings.Contains(err.Error(), "the SM2 key") {
		t.Errorf("%s's Ed25519 attestation vouched for the station's SM2 key %s: %v", id, stationPub, err)
	}
	for name, a := range map[string]*ui.Attestation{
		"the old form":             old,
		"the provisioning message": signed(keystore.ProvisionMsg(id, nonce, ed.Boot, pub, stationPub)),
	} {
		if possession(taken, ed, a) == nil {
			t.Errorf("the station's SM2 key passed under %s's ID on %s", id, name)
		}
	}

	k, _ := gm.GenerateKey(rand.Reader)
	edKey, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	mine := keystore.CSR{DeviceID: keystore.DeviceIDFor(edKey), DevicePub: b64.EncodeToString(edKey), DevicePubSM2: b64.EncodeToString(k.PublicKey.Bytes())}
	oldEd := &ui.Attestation{DeviceID: mine.DeviceID, DevicePub: mine.DevicePub, AppID: keystore.ProvisionApp, Nonce: nonce, Boot: ed.Boot}
	oldEd.Sig = b64.EncodeToString(ed25519.Sign(edPriv, keystore.AttestMsg(mine.DeviceID, keystore.ProvisionApp, nonce, ed.Boot)))
	if err := keystore.VerifyPossession(mine, oldEd, nonce); !errors.Is(err, keystore.ErrProvisionForm) {
		t.Errorf("an Ed25519 attestation of the old form: %v", err)
	}
}

// p256Possession is the possession checks a CA that a station only relays
// to makes before it certifies csr's keys: each chain's attestation, the
// P-256 one where csr names a P-256 key.
func p256Possession(csr keystore.CSR, ed, sm2, p256 *ui.Attestation, nonce string) error {
	if err := keystore.VerifyPossession(csr, ed, nonce); err != nil {
		return err
	}
	if err := keystore.VerifyPossessionSM2(csr, sm2, nonce); err != nil {
		return err
	}
	if csr.DevicePubP256 == "" {
		return nil
	}
	return keystore.VerifyPossessionP256(csr, p256, nonce)
}

// The provisioning message named only the Ed25519 and SM2 keys, so a CA
// that a station only relays to could not tell the CSR's P-256 key was
// the unit's: a station put a P-256 key of its own beside a real unit's
// Ed25519 and SM2 attestations, signed the P-256 one itself, and every
// check passed. keystored signs ProvisionMsgV1 for a station now, which
// names the unit's own P-256 key: the station's key no longer passes
// beside them, whatever its own attestation signs, and the unit's
// attestations do not pass for its CSR with the P-256 key left out.
func TestVerifyPossessionBindsP256Key(t *testing.T) {
	const nonce = "station-1:n"
	unit, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := unit.CSR()
	own := keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: unit.DevicePubP256()}
	attest := func(alg string) *ui.Attestation {
		t.Helper()
		a, err := unit.AttestProvision(nonce, alg)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	ed, sm2, p256 := attest(""), attest(keystore.AlgSM2), attest(keystore.AlgP256)
	if err := p256Possession(own, ed, sm2, p256, nonce); err != nil {
		t.Fatalf("the unit's own attestations: %v", err)
	}

	b64 := base64.StdEncoding
	station, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	raw, _ := station.PublicKey.Bytes()
	stationPub := b64.EncodeToString(raw)
	taken := own
	taken.DevicePubP256 = stationPub
	signed := func(msg []byte) *ui.Attestation {
		h := sha256.Sum256(msg)
		r, s, err := ecdsa.Sign(rand.Reader, station, h[:])
		if err != nil {
			t.Fatal(err)
		}
		sig := make([]byte, 64)
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
		return &ui.Attestation{Alg: keystore.AlgP256, DeviceID: id, DevicePub: stationPub, AppID: keystore.ProvisionApp,
			Nonce: nonce, Boot: ed.Boot, Sig: b64.EncodeToString(sig)}
	}
	for name, a := range map[string]*ui.Attestation{
		"the provisioning message v0": signed(keystore.ProvisionMsg(id, nonce, ed.Boot, pub, pubSM2)),
		"the provisioning message v1": signed(keystore.ProvisionMsgV1(id, nonce, ed.Boot, pub, pubSM2, stationPub)),
		"the old form":                signed(keystore.AttestMsg(id, keystore.ProvisionApp, nonce, ed.Boot)),
	} {
		if p256Possession(taken, ed, sm2, a, nonce) == nil {
			t.Errorf("the station's P-256 key passed under %s's ID on %s", id, name)
		}
	}
	if err := keystore.VerifyPossession(taken, ed, nonce); err == nil || !strings.Contains(err.Error(), "the P-256 key") {
		t.Errorf("%s's Ed25519 attestation vouched for the station's P-256 key %s: %v", id, stationPub, err)
	}
	if keystore.VerifyPossessionSM2(taken, sm2, nonce) == nil {
		t.Errorf("%s's SM2 attestation vouched for the station's P-256 key %s", id, stationPub)
	}

	dropped := own
	dropped.DevicePubP256 = ""
	if err := keystore.VerifyPossession(dropped, ed, nonce); err == nil || !strings.Contains(err.Error(), "leaves out") {
		t.Errorf("%s's Ed25519 attestation passed for its CSR without its P-256 key: %v", id, err)
	}
	if keystore.VerifyPossessionSM2(dropped, sm2, nonce) == nil {
		t.Errorf("%s's SM2 attestation passed for its CSR without its P-256 key", id)
	}
}

// v0 names no P-256 key, so a CSR naming one is refused beside it on every
// chain (ErrProvisionP256): a keystore older than ProvisionMsgV1 signed
// it, and the P-256 key would be no device key's word. A CSR without a
// P-256 key, a unit's older than its P-256 key, still passes on v0.
func TestVerifyPossessionV0(t *testing.T) {
	const nonce = "station-1:n"
	unit, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := unit.CSR()
	older := keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	named := older
	named.DevicePubP256 = unit.DevicePubP256()
	v0 := map[string]*ui.Attestation{}
	for _, alg := range []string{"", keystore.AlgSM2, keystore.AlgP256} {
		if v0[alg], err = unit.Attest(keystore.ProvisionApp, nonce, alg); err != nil {
			t.Fatal(err)
		}
	}
	for alg, check := range map[string]func(keystore.CSR, *ui.Attestation, string) error{
		"":               keystore.VerifyPossession,
		keystore.AlgSM2:  keystore.VerifyPossessionSM2,
		keystore.AlgP256: keystore.VerifyPossessionP256,
	} {
		if err := check(named, v0[alg], nonce); !errors.Is(err, keystore.ErrProvisionP256) {
			t.Errorf("%q: an attestation of v0 beside a CSR naming a P-256 key: %v", alg, err)
		}
	}
	if err := p256Possession(older, v0[""], v0[keystore.AlgSM2], nil, nonce); err != nil {
		t.Errorf("a CSR without a P-256 key on v0: %v", err)
	}
	if err := p256Possession(named, v0[""], v0[keystore.AlgSM2], v0[keystore.AlgP256], nonce); err == nil {
		t.Error("a CSR naming a P-256 key passed on v0")
	}
}

// The provisioning attestation signs ProvisionMsg on both chains, and
// ProvisionMsgV1, naming the P-256 key too, on all three where a station
// asks keystored for it; stations and the certifier's service rebuild
// both byte for byte (ProvisionMsgFor, v1 for a CSR naming a P-256 key)
// and the TA's SIGN signs them (neither begins with the statements' tag);
// every other app's attestation still signs AttestMsg.
func TestProvisionMsgGolden(t *testing.T) {
	const (
		id      = "PH-34750f98bd59"
		pub     = "iojj3XQJ8ZX9UtstPLpdcspnCb8dlBIb83SIAbQPb1w="
		pubSM2  = "BPe08iHGLEX7Fz+6cs8XF+VZNelkcS5gT5JxJq1NAPa+rSPy3+++U42BH/5RXATwMPQFirXd0o89H1X2mT6B6lc="
		pubP256 = "BFkat3HrvP1tnLkJTRBlKK3Rpp1EwsH2J/CJ7Fi5xhrfn05qvw0EXAxpOjxorXyXynK+ZN70om/s0mPdmKkngPA="
		nonce   = "station-1:n"
		msg     = "phone-provision-v0|PH-34750f98bd59|station-1:n|verified-boot:simulated|iojj3XQJ8ZX9UtstPLpdcspnCb8dlBIb83SIAbQPb1w=|BPe08iHGLEX7Fz+6cs8XF+VZNelkcS5gT5JxJq1NAPa+rSPy3+++U42BH/5RXATwMPQFirXd0o89H1X2mT6B6lc="
		msgV1   = "phone-provision-v1|PH-34750f98bd59|station-1:n|verified-boot:simulated|iojj3XQJ8ZX9UtstPLpdcspnCb8dlBIb83SIAbQPb1w=|BPe08iHGLEX7Fz+6cs8XF+VZNelkcS5gT5JxJq1NAPa+rSPy3+++U42BH/5RXATwMPQFirXd0o89H1X2mT6B6lc=|BFkat3HrvP1tnLkJTRBlKK3Rpp1EwsH2J/CJ7Fi5xhrfn05qvw0EXAxpOjxorXyXynK+ZN70om/s0mPdmKkngPA="
		appMsg  = "phone-attest-v0|PH-34750f98bd59|com.example.pay|station-1:n|verified-boot:simulated"
	)
	csr := keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	csrV1 := csr
	csrV1.DevicePubP256 = pubP256
	for want, got := range map[string][]byte{
		msg:   keystore.ProvisionMsg(id, nonce, keystore.BootState, pub, pubSM2),
		msgV1: keystore.ProvisionMsgV1(id, nonce, keystore.BootState, pub, pubSM2, pubP256),
	} {
		if string(got) != want {
			t.Fatalf("the provisioning message is %q, want %q", got, want)
		}
		if strings.HasPrefix(string(got), ta.StatementTag) {
			t.Fatalf("the TA's SIGN refuses %q", got)
		}
	}
	if got := string(keystore.ProvisionMsgFor(csr, nonce, keystore.BootState)); got != msg {
		t.Errorf("the message of a CSR without a P-256 key is %q", got)
	}
	if got := string(keystore.ProvisionMsgFor(csrV1, nonce, keystore.BootState)); got != msgV1 {
		t.Errorf("the message of a CSR with a P-256 key is %q", got)
	}
	b64 := base64.StdEncoding
	state := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(keystore.DeviceKeyPath(state)), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, raw := range map[string][]byte{
		keystore.DeviceKeyPath(state):     bytes.Repeat([]byte{0x01}, ed25519.SeedSize),
		keystore.DeviceSM2KeyPath(state):  bytes.Repeat([]byte{0x02}, 32),
		keystore.DeviceP256KeyPath(state): bytes.Repeat([]byte{0x03}, 32),
	} {
		if err := os.WriteFile(path, []byte(b64.EncodeToString(raw)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ks, err := keystore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	if gotID, gotPub, gotSM2 := ks.CSR(); gotID != id || gotPub != pub || gotSM2 != pubSM2 || ks.DevicePubP256() != pubP256 {
		t.Fatalf("the keystore's keys are %s %s %s %s", gotID, gotPub, gotSM2, ks.DevicePubP256())
	}
	devPub, _ := b64.DecodeString(pub)
	rawSM2, _ := b64.DecodeString(pubSM2)
	devSM2, err := gm.ParsePublicKey(rawSM2)
	if err != nil {
		t.Fatal(err)
	}
	rawP256, _ := b64.DecodeString(pubP256)
	devP256, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), rawP256)
	if err != nil {
		t.Fatal(err)
	}
	signs := func(alg string, a *ui.Attestation, m string) bool {
		sig, _ := b64.DecodeString(a.Sig)
		switch alg {
		case keystore.AlgSM2:
			return gm.Verify(devSM2, gm.DefaultUID, []byte(m), sig)
		case keystore.AlgP256:
			h := sha256.Sum256([]byte(m))
			return len(sig) == 64 && ecdsa.Verify(devP256, h[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
		}
		return ed25519.Verify(devPub, []byte(m), sig)
	}
	for _, alg := range []string{"", keystore.AlgSM2} {
		a, err := ks.Attest(keystore.ProvisionApp, nonce, alg)
		if err != nil || a.Boot != keystore.BootState || !signs(alg, a, msg) {
			t.Errorf("%q: the provisioning attestation %+v does not sign %q: %v", alg, a, msg, err)
		}
		a, err = ks.Attest("com.example.pay", nonce, alg)
		if err != nil || !signs(alg, a, appMsg) {
			t.Errorf("%q: an app's attestation %+v does not sign %q: %v", alg, a, appMsg, err)
		}
	}
	for _, alg := range []string{"", keystore.AlgSM2, keystore.AlgP256} {
		a, err := ks.AttestProvision(nonce, alg)
		if err != nil || a.Boot != keystore.BootState || a.AppID != keystore.ProvisionApp || !signs(alg, a, msgV1) {
			t.Errorf("%q: the station's provisioning attestation %+v does not sign %q: %v", alg, a, msgV1, err)
		}
	}
}

// The device certificate states where the station had the device keys
// made, and verifiers answer that level whatever the statement says: a
// tee certificate from the certifier's root is tee on both chains, a
// certificate whose level was changed or taken off verifies on neither,
// and a certificate of the old form (Certify, SignDeviceCert) is software
// and reads as before for a verifier that knows no level.
func TestCertifiedSecurity(t *testing.T) {
	const app = "com.example.pay"
	ca, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	roots, _ := keystore.ParseRoots(ca.Root)
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := ks.CSR()
	csr := keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	tee, err := ca.CertifySecurity(csr, ui.SecurityTEE)
	if err != nil {
		t.Fatal(err)
	}
	software, err := ca.Certify(csr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ca.CertifySecurity(csr, "strongbox"); err == nil {
		t.Error("certified a level no verifier knows")
	}
	b64 := base64.StdEncoding
	if sig, err := b64.DecodeString(software.Cert); err != nil || !ed25519.Verify(roots.Ed25519, keystore.DeviceCertMsg(id, pub), sig) {
		t.Errorf("a software certificate %q is not of the old form", software.Cert)
	}
	if sig, err := b64.DecodeString(software.CertSM2); err != nil || !gm.Verify(roots.SM2, gm.DefaultUID, keystore.DeviceCertMsgSM2(id, pubSM2), sig) {
		t.Errorf("a software SM2 certificate %q is not of the old form", software.CertSM2)
	}
	old, err := keystore.SignDeviceCert(ca.Key, id, pub)
	if err != nil {
		t.Fatal(err)
	}
	oldSM2, err := keystore.SignDeviceCertSM2(ca.SM2, id, pubSM2)
	if err != nil {
		t.Fatal(err)
	}
	for _, alg := range []string{"", keystore.AlgSM2} {
		teeCert, softwareCert, oldCert := tee.Cert, software.Cert, old
		if alg == keystore.AlgSM2 {
			teeCert, softwareCert, oldCert = tee.CertSM2, software.CertSM2, oldSM2
		}
		judge := func(cert, claim string) keystore.Verdict {
			t.Helper()
			a, err := ks.AttestEnv(app, "n", alg, false, false)
			if err != nil {
				t.Fatal(err)
			}
			a.DeviceCert, a.Security = cert, claim
			return keystore.Judge(roots, a, app, "n")
		}
		for _, claim := range []string{ui.SecuritySoftware, "", ui.SecurityTEE} {
			if v := judge(teeCert, claim); v.Integrity != keystore.IntegrityDevice || v.Security != ui.SecurityTEE {
				t.Errorf("%q: a tee certificate under the claim %q: %+v", alg, claim, v)
			}
			for name, cert := range map[string]string{"software": softwareCert, "old": oldCert} {
				if v := judge(cert, claim); v.Integrity != keystore.IntegrityDevice || v.Security != ui.SecuritySoftware {
					t.Errorf("%q: a %s certificate under the claim %q: %+v", alg, name, claim, v)
				}
			}
		}
		sig, ok := strings.CutPrefix(teeCert, ui.SecurityTEE+":")
		if !ok {
			t.Fatalf("%q: a tee certificate %q does not say so", alg, teeCert)
		}
		for name, cert := range map[string]string{
			"made software": ui.SecuritySoftware + ":" + sig,
			"taken off":     sig,
			"made another":  "strongbox:" + sig,
			"given twice":   ui.SecurityTEE + ":" + teeCert,
		} {
			if v := judge(cert, ui.SecurityTEE); v.Integrity != keystore.IntegrityNone {
				t.Errorf("%q: a tee certificate whose level was %s: %+v", alg, name, v)
			}
		}
		alias := "k" + alg
		p, err := ks.Sign(app, alias, alg, "x")
		if err != nil {
			t.Fatal(err)
		}
		p.DeviceCert = teeCert
		if err := keystore.VerifySign(roots, p, app, alias, "x"); err != nil {
			t.Errorf("%q: a proof on a tee certificate: %v", alg, err)
		}
		p.DeviceCert = sig
		if keystore.VerifySign(roots, p, app, alias, "x") == nil {
			t.Errorf("%q: a proof whose certificate's level was taken off verified", alg)
		}
	}
}

// A keystore that keeps its keys in software installs no certificate that
// says they are in a TEE, on either chain, and goes on saying software.
func TestInstallCertSecurity(t *testing.T) {
	const app = "com.example.pay"
	state := t.TempDir()
	ks, err := keystore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := ks.CSR()
	csr := keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	tee, _ := ca.CertifySecurity(csr, ui.SecurityTEE)
	software, _ := ca.Certify(csr)
	if err := ks.InstallCert(tee.Cert, tee.CertSM2, tee.Root); err == nil {
		t.Fatal("a software keystore installed a tee certificate")
	}
	if err := ks.InstallCert(tee.Cert, software.CertSM2, software.Root); err == nil {
		t.Fatal("a software keystore installed a tee certificate beside a software SM2 one")
	}
	if err := ks.InstallCert(software.Cert, tee.CertSM2, software.Root); err == nil {
		t.Fatal("a software keystore installed a tee SM2 certificate")
	}
	if ks.Provisioned() {
		t.Fatal("a refused certificate provisioned the keystore")
	}
	if err := ks.InstallCert(software.Cert, software.CertSM2, software.Root); err != nil {
		t.Fatal(err)
	}
	roots, _ := keystore.ParseRoots(ca.Root)
	for _, alg := range []string{"", keystore.AlgSM2} {
		a, err := ks.AttestEnv(app, "n", alg, false, false)
		if err != nil || a.Security != ui.SecuritySoftware {
			t.Fatalf("%q: attestation %+v: %v", alg, a, err)
		}
		if v := keystore.Judge(roots, a, app, "n"); v.Integrity != keystore.IntegrityDevice || v.Security != ui.SecuritySoftware {
			t.Errorf("%q: %+v", alg, v)
		}
		alias := "k" + alg
		p, err := ks.Sign(app, alias, alg, "x")
		if err != nil || p.Security != ui.SecuritySoftware || keystore.VerifySign(roots, p, app, alias, "x") != nil {
			t.Errorf("%q: proof %+v: %v", alg, p, err)
		}
	}
}

// A CA that states one level for both chains (Certify, CertifySecurity)
// makes the certificates it always made: relying servers rebuild their
// messages, and units already certified hold them. Ed25519 signatures are
// deterministic, so those certificates are pinned byte for byte; SM2 ones
// are not, so their form and the message they sign are.
func TestDeviceCertGolden(t *testing.T) {
	const (
		id     = "PH-34750f98bd59"
		pub    = "iojj3XQJ8ZX9UtstPLpdcspnCb8dlBIb83SIAbQPb1w="
		pubSM2 = "BPe08iHGLEX7Fz+6cs8XF+VZNelkcS5gT5JxJq1NAPa+rSPy3+++U42BH/5RXATwMPQFirXd0o89H1X2mT6B6lc="
		root   = "GX9rI+FshTLGq8g4+s1ep4m+DHaykgM0A5v6iz02jWE=\nsm2:BN5c6R94Fb9rkt/I/WViHdtLzUDqTyrVhqP7lw7Prq2qQVP7NmNAUumWLUeprQmWVQxnAO5AUQXyUmM3h448C+c=\n"
	)
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x2a}, ed25519.SeedSize))
	keySM2, err := gm.NewPrivateKey(bytes.Repeat([]byte{0x17}, 32))
	if err != nil {
		t.Fatal(err)
	}
	ca := &keystore.CA{Key: key, SM2: keySM2, Root: (&keystore.Roots{Ed25519: key.Public().(ed25519.PublicKey), SM2: &keySM2.PublicKey}).String()}
	dev := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x01}, ed25519.SeedSize)).Public().(ed25519.PublicKey)
	devSM2, err := gm.NewPrivateKey(bytes.Repeat([]byte{0x02}, 32))
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding
	if got := [4]string{keystore.DeviceIDFor(dev), b64.EncodeToString(dev), b64.EncodeToString(devSM2.PublicKey.Bytes()), ca.Root}; got != [4]string{id, pub, pubSM2, root} {
		t.Fatalf("the inputs are %q", got)
	}
	csr := keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
	for _, c := range []struct {
		name    string
		certify func() (keystore.DeviceCerts, error)
		cert    string
		prefix  string
		msgSM2  string
	}{
		{"Certify", func() (keystore.DeviceCerts, error) { return ca.Certify(csr) },
			"DH3KqRX+ySeZB48rIN2pMjyXddtr5E56xh5JxN/0cW9hagxc+08gswir32IGUnvly9bshrwkcmNoSUNQIRt8Bw==",
			"", "phone-cert-v0|device-sm2|" + id + "|" + pubSM2},
		{"CertifySecurity software", func() (keystore.DeviceCerts, error) { return ca.CertifySecurity(csr, ui.SecuritySoftware) },
			"DH3KqRX+ySeZB48rIN2pMjyXddtr5E56xh5JxN/0cW9hagxc+08gswir32IGUnvly9bshrwkcmNoSUNQIRt8Bw==",
			"", "phone-cert-v0|device-sm2|" + id + "|" + pubSM2},
		{"CertifySecurity tee", func() (keystore.DeviceCerts, error) { return ca.CertifySecurity(csr, ui.SecurityTEE) },
			"tee:Ee35pQK7KOesQKK1+cLsQjXRf9mMgqyL2onmo0Ouy23YJdJh7VpEbFX9wWrRLR40+OKfmohKwxrkMYfAEy8jAw==",
			"tee:", "phone-cert-v1|device-sm2|" + id + "|" + pubSM2 + "|tee"},
	} {
		got, err := c.certify()
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got.Cert != c.cert || got.Root != root {
			t.Errorf("%s: the certificate %q under %q", c.name, got.Cert, got.Root)
		}
		sig, ok := strings.CutPrefix(got.CertSM2, c.prefix)
		raw, err := b64.DecodeString(sig)
		if !ok || err != nil || !gm.Verify(&keySM2.PublicKey, gm.DefaultUID, []byte(c.msgSM2), raw) {
			t.Errorf("%s: the SM2 certificate %q does not sign %q", c.name, got.CertSM2, c.msgSM2)
		}
	}
}

func TestProvision(t *testing.T) {
	state := t.TempDir()
	ks, err := keystore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	devRoot, _ := keystore.LoadRootPub(keystore.RootPubPath(state))
	sock := filepath.Join(t.TempDir(), "keystored.sock")
	go func() {
		_ = wire.Serve(sock, func(method string, params json.RawMessage) (any, error) {
			var p struct {
				Cert, Root string
				CertSM2    string `json:"cert_sm2"`
				CertP256   string `json:"cert_p256"`
			}
			_ = json.Unmarshal(params, &p)
			switch method {
			case "csr":
				id, pub, pubSM2 := ks.CSR()
				return map[string]string{"device_id": id, "device_pub": pub, "device_pub_sm2": pubSM2, "device_pub_p256": ks.DevicePubP256()}, nil
			case "install_cert":
				return map[string]bool{"ok": true}, ks.InstallDeviceCerts(keystore.DeviceCerts{Cert: p.Cert, CertSM2: p.CertSM2, CertP256: p.CertP256, Root: p.Root})
			}
			return nil, nil
		})
	}()
	time.Sleep(100 * time.Millisecond)
	ca, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key, _ := ks.Sign("com.example.a", "k", "", "x")
	gmKey, err := ks.Sign("com.example.a", "g", keystore.AlgSM2, "x")
	if err != nil || keystore.VerifySign(devRoot, gmKey, "com.example.a", "g", "x") != nil {
		t.Fatalf("SM2 chain before provisioning: %v", err)
	}
	pKey, err := ks.Sign("com.example.a", "p", keystore.AlgP256, "x")
	if err != nil || keystore.VerifySign(devRoot, pKey, "com.example.a", "p", "x") != nil {
		t.Fatalf("P-256 chain before provisioning: %v", err)
	}
	id, err := keystore.Provision(ca, sock)
	if err != nil {
		t.Fatal(err)
	}
	if !ks.Provisioned() {
		t.Fatal("not provisioned")
	}
	root, _ := keystore.LoadRootPub(keystore.RootPubPath(state))
	if again, _ := ks.Sign("com.example.a", "p", keystore.AlgP256, "x"); again.AppPub != pKey.AppPub || keystore.VerifySign(root, again, "com.example.a", "p", "x") != nil {
		t.Fatal("P-256 app key lost or not chained after provisioning")
	}
	for _, alg := range []string{"", keystore.AlgSM2, keystore.AlgP256} {
		att, err := ks.Attest("com.example.a", "n", alg)
		if err != nil || att.DeviceID != id || keystore.VerifyAttestation(root, att, "com.example.a", "n") != nil {
			t.Fatalf("the %q attestation does not chain to the CA: %v", alg, err)
		}
		if keystore.VerifyAttestation(devRoot, att, "com.example.a", "n") == nil {
			t.Fatalf("the development root still certifies the device (%q)", alg)
		}
	}
	if again, _ := ks.Sign("com.example.a", "g", keystore.AlgSM2, "x"); again.AppPub != gmKey.AppPub || keystore.VerifySign(root, again, "com.example.a", "g", "x") != nil {
		t.Fatal("SM2 app key lost or not chained after provisioning")
	}
	if root.SM2 == nil || ca.Root != root.String() {
		t.Fatal("root.pub does not carry the CA's SM2 root")
	}
	if again, _ := ks.Sign("com.example.a", "k", "", "x"); again.AppPub != key.AppPub || keystore.VerifySign(root, again, "com.example.a", "k", "x") != nil {
		t.Fatal("app keys lost or not chained after provisioning")
	}
	reopened, err := keystore.Open(state)
	if err != nil || !reopened.Provisioned() {
		t.Fatal("provisioning not kept")
	}
	other, _ := keystore.LoadCA(t.TempDir())
	cid, cpub, cpubSM2 := ks.CSR()
	goodSM2, _ := keystore.SignDeviceCertSM2(ca.SM2, cid, cpubSM2)
	cert := func(k crypto.Signer, id string) string {
		c, err := keystore.SignDeviceCert(k, id, cpub)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if ks.InstallCert(cert(other.Key, cid), goodSM2, ca.Root) == nil {
		t.Fatal("a certificate from another CA was installed")
	}
	if ks.InstallCert(cert(ca.Key, "PH-someoneelse"), goodSM2, ca.Root) == nil {
		t.Fatal("a certificate for another device was installed")
	}
	otherSM2, _ := keystore.SignDeviceCertSM2(other.SM2, cid, cpubSM2)
	if ks.InstallCert(cert(ca.Key, cid), otherSM2, ca.Root) == nil {
		t.Fatal("an SM2 certificate from another CA was installed")
	}
	if ks.InstallCert(cert(ca.Key, cid), "", ca.Root) == nil {
		t.Fatal("installed without the SM2 certificate the root calls for")
	}
	cpubP256 := ks.DevicePubP256()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	kRaw, _ := k.PublicKey.Bytes()
	for name, certP256 := range map[string]string{
		"from another CA":          must(keystore.SignDeviceCertP256(other.Key, cid, cpubP256)),
		"for another device":       must(keystore.SignDeviceCertP256(ca.Key, "PH-someoneelse", cpubP256)),
		"of another P-256 key":     must(keystore.SignDeviceCertP256(ca.Key, cid, base64.StdEncoding.EncodeToString(kRaw))),
		"the Ed25519 key's for it": cert(ca.Key, cid),
		"the SM2 key's for it":     goodSM2,
		"not base64":               "?",
	} {
		if ks.InstallDeviceCerts(keystore.DeviceCerts{Cert: cert(ca.Key, cid), CertSM2: goodSM2, CertP256: certP256, Root: ca.Root}) == nil {
			t.Fatalf("installed a P-256 certificate %s", name)
		}
	}
	// A station that issues no P-256 certificate leaves the device without
	// the P-256 chain, the one it had included.
	if err := ks.InstallCert(cert(ca.Key, cid), goodSM2, ca.Root); err != nil {
		t.Fatal(err)
	}
	for _, store := range []*keystore.Store{ks, must(keystore.Open(state))} {
		if _, err := store.Attest("com.example.a", "n", keystore.AlgP256); err == nil {
			t.Fatal("attested on a P-256 chain the station did not certify")
		}
		if _, err := store.Sign("com.example.a", "p", keystore.AlgP256, "x"); err == nil {
			t.Fatal("signed on a P-256 chain the station did not certify")
		}
		if _, err := store.Attest("com.example.a", "n", ""); err != nil {
			t.Fatal(err)
		}
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
