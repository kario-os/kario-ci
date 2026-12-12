package factory

import (
	"strings"
	"testing"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/ui"
)

// storeUnit is a unit's keystore in this process.
type storeUnit struct{ ks *keystore.Store }

func (u storeUnit) CSR() (keystore.CSR, error) {
	id, pub, pubSM2 := u.ks.CSR()
	return keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}, nil
}

func (u storeUnit) Attest(nonce string) (*ui.Attestation, error) {
	return u.ks.Attest(keystore.ProvisionApp, nonce, "")
}

func (u storeUnit) InstallCerts(c keystore.DeviceCerts) error {
	return u.ks.InstallCert(c.Cert, c.CertSM2, c.Root)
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
