package factory

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/kario-os/kario/gm"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/ui"
)

// storeUnit is a unit's keystore in this process.
type storeUnit struct{ ks *keystore.Store }

func (u storeUnit) CSR() (keystore.CSR, error) {
	id, pub, pubSM2 := u.ks.CSR()
	return keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: u.ks.DevicePubP256()}, nil
}

func (u storeUnit) Attest(nonce string) (*ui.Attestation, error) {
	return u.ks.Attest(keystore.ProvisionApp, nonce, "")
}

func (u storeUnit) AttestSM2(nonce string) (*ui.Attestation, error) {
	return u.ks.Attest(keystore.ProvisionApp, nonce, keystore.AlgSM2)
}

func (u storeUnit) AttestP256(nonce string) (*ui.Attestation, error) {
	return u.ks.Attest(keystore.ProvisionApp, nonce, keystore.AlgP256)
}

func (u storeUnit) TEEEvidence(nonce string) (*keystore.TEEEvidence, error) {
	return u.ks.TEEEvidence(nonce)
}

func (u storeUnit) InstallCerts(c keystore.DeviceCerts) error {
	return u.ks.InstallDeviceCerts(c)
}

// The station certifies a unit that booted green, or whose boot state is
// simulated (the emulator, a developer machine); not one unlocked (in
// Settings or in the bootloader), on the owner's key or not verified
// (22-developer-api.md §11, 43-phone-partitions.md §8.6).
func TestProvisionOnlyGreen(t *testing.T) {
	ca, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	unit := func(t *testing.T) *keystore.Store {
		ks, err := keystore.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return ks
	}
	unlocked := unit(t)
	if err := unlocked.SetUnlocked(true); err != nil {
		t.Fatal(err)
	}
	if _, err := Provision(storeUnit{unlocked}, ca, "station-1:n"); err == nil || !strings.Contains(err.Error(), "not green") || unlocked.Provisioned() {
		t.Fatalf("a unit unlocked in Settings: %v, provisioned %v", err, unlocked.Provisioned())
	}
	for _, c := range []struct {
		cmdline string
		ok      bool
	}{
		{"androidboot.verifiedbootstate=green androidboot.vbmeta.digest=" + strings.Repeat("3c", 32), true},
		{"", true},
		{"androidboot.verifiedbootstate=yellow", false},
		{"androidboot.verifiedbootstate=orange", false},
		{"androidboot.verifiedbootstate=red", false},
		{"androidboot.verifiedbootstate=green androidboot.verifiedbootstate=orange", false},
	} {
		ks := unit(t)
		if _, err := ks.SetBoot(keystore.ParseCmdline(c.cmdline)); err != nil {
			t.Fatal(err)
		}
		_, err := Provision(storeUnit{ks}, ca, "station-1:n")
		if (err == nil) != c.ok || ks.Provisioned() != c.ok {
			t.Errorf("%q: %v, provisioned %v", c.cmdline, err, ks.Provisioned())
		}
	}
}

// claimsSM2 is a unit whose CSR names an SM2 key its keystore does not
// hold, and which keeps the certificates it is handed.
type claimsSM2 struct {
	storeUnit
	key    string
	issued *keystore.DeviceCerts
}

func (u *claimsSM2) CSR() (keystore.CSR, error) {
	csr, err := u.storeUnit.CSR()
	csr.DevicePubSM2 = u.key
	return csr, err
}

func (u *claimsSM2) InstallCerts(c keystore.DeviceCerts) error {
	u.issued = &c
	return nil
}

// Only the unit's Ed25519 key signed anything, so the station had the SM2
// root certify whatever SM2 key the unit's CSR named, under its ID. It has
// the unit attest on the SM2 chain too, and certifies nothing unless the
// SM2 key the CSR names signed (22-developer-api.md §11).
func TestProvisionProvesSM2Key(t *testing.T) {
	ca, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, _ := gm.GenerateKey(rand.Reader)
	u := &claimsSM2{storeUnit: storeUnit{ks}, key: base64.StdEncoding.EncodeToString(other.PublicKey.Bytes())}
	if _, err := Provision(u, ca, "station-1:n"); err == nil || u.issued != nil {
		t.Errorf("the CA certified SM2 key %s, which the unit never used, under its ID: %v", u.key, err)
	}
	if _, err := Provision(storeUnit{ks}, ca, "station-1:n"); err != nil || !ks.Provisioned() {
		t.Fatalf("the unit's own keys: %v", err)
	}
}

// claimsP256 is a unit whose CSR names a P-256 key its keystore does not
// hold, and which keeps the certificates it is handed.
type claimsP256 struct {
	storeUnit
	key    string
	issued *keystore.DeviceCerts
}

func (u *claimsP256) CSR() (keystore.CSR, error) {
	csr, err := u.storeUnit.CSR()
	csr.DevicePubP256 = u.key
	return csr, err
}

func (u *claimsP256) InstallCerts(c keystore.DeviceCerts) error {
	u.issued = &c
	return nil
}

// The station has a unit whose CSR names a P-256 key attest on the P-256
// chain too, and certifies nothing unless that key signed; the unit's own
// P-256 key gets a certificate stating software, under the Ed25519 root,
// and the unit attests with it after.
func TestProvisionProvesP256Key(t *testing.T) {
	ca, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, _ := keystore.Open(t.TempDir())
	u := &claimsP256{storeUnit: storeUnit{ks}, key: other.DevicePubP256()}
	if _, err := Provision(u, ca, "station-1:n"); err == nil || u.issued != nil {
		t.Errorf("the CA certified P-256 key %s, which the unit never used, under its ID: %v", u.key, err)
	}
	id, lv, err := ProvisionLevels(storeUnit{ks}, ca, "station-1:n", false)
	if err != nil || !ks.Provisioned() || lv.P256 != ui.SecuritySoftware {
		t.Fatalf("the unit's own keys: %v %+v", err, lv)
	}
	roots, err := keystore.ParseRoots(ca.Root)
	if err != nil {
		t.Fatal(err)
	}
	a, err := ks.Attest("com.example.pay", "n", keystore.AlgP256)
	if err != nil || a.DeviceID != id || keystore.VerifyAttestation(roots, a, "com.example.pay", "n") != nil || a.Security != ui.SecuritySoftware {
		t.Fatalf("a P-256 attestation after the station: %v %+v", err, a)
	}
}

// stationSM2 is a real unit behind a station that holds an SM2 key of its
// own: the CSR names that key beside the unit's ID and Ed25519 key, the
// Ed25519 attestation is the unit's, the SM2 one the station signs over
// msg for the unit's ID, nonce and boot state, and the station keeps the
// certificates it is handed.
type stationSM2 struct {
	storeUnit
	key    *gm.PrivateKey
	msg    func(csr keystore.CSR, nonce, boot string) []byte
	issued *keystore.DeviceCerts
}

func (u *stationSM2) CSR() (keystore.CSR, error) {
	csr, err := u.storeUnit.CSR()
	csr.DevicePubSM2 = base64.StdEncoding.EncodeToString(u.key.PublicKey.Bytes())
	return csr, err
}

func (u *stationSM2) AttestSM2(nonce string) (*ui.Attestation, error) {
	ed, err := u.Attest(nonce)
	if err != nil {
		return nil, err
	}
	csr, _ := u.CSR()
	sig, err := gm.Sign(rand.Reader, u.key, gm.DefaultUID, u.msg(csr, nonce, ed.Boot))
	return &ui.Attestation{Alg: keystore.AlgSM2, DeviceID: csr.DeviceID, DevicePub: csr.DevicePubSM2, AppID: keystore.ProvisionApp,
		Nonce: nonce, Boot: ed.Boot, Sig: base64.StdEncoding.EncodeToString(sig)}, err
}

func (u *stationSM2) InstallCerts(c keystore.DeviceCerts) error {
	u.issued = &c
	return nil
}

// A station holding an SM2 key of its own had it certified under a real
// unit's ID: the unit's Ed25519 attestation beside an SM2 one the station
// signed itself, as neither named the other key, and it could then
// provision the unit again honestly and keep both. Both attestations sign
// ProvisionMsg now: the unit's Ed25519 key vouches for its own SM2 key
// only, so the station gets nothing whatever form its SM2 attestation
// takes, and the unit is provisioned with its own keys (22-developer-api.md
// §11).
func TestProvisionBindsSM2KeyToUnit(t *testing.T) {
	const nonce = "station-1:n"
	ca, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key, _ := gm.GenerateKey(rand.Reader)
	for name, msg := range map[string]func(keystore.CSR, string, string) []byte{
		"the old form": func(c keystore.CSR, nonce, boot string) []byte {
			return keystore.AttestMsg(c.DeviceID, keystore.ProvisionApp, nonce, boot)
		},
		"the provisioning message": func(c keystore.CSR, nonce, boot string) []byte {
			return keystore.ProvisionMsg(c.DeviceID, nonce, boot, c.DevicePub, c.DevicePubSM2)
		},
	} {
		u := &stationSM2{storeUnit: storeUnit{ks}, key: key, msg: msg}
		if _, err := Provision(u, ca, nonce); err == nil || u.issued != nil {
			t.Errorf("%s: the CA certified the station's SM2 key under the unit's ID: %v", name, err)
		}
	}
	if _, err := Provision(storeUnit{ks}, ca, nonce); err != nil || !ks.Provisioned() {
		t.Fatalf("the unit's own keys: %v", err)
	}
}
