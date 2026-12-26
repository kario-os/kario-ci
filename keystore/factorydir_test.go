package keystore_test

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/kario-os/kario/keystore"
)

func certifyStore(t *testing.T, ks *keystore.Store) keystore.DeviceCerts {
	t.Helper()
	ca, err := keystore.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := ks.CSR()
	c, err := ca.Certify(keystore.CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2, DevicePubP256: ks.DevicePubP256()})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func inode(t *testing.T, path string) uint64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Sys().(*syscall.Stat_t).Ino
}

// keystored running as a user of its own reads factory/, which is root's
// (docs/17 §5.8): the root's step before it starts makes a development
// root on a device the factory has not certified and gives its keys to
// keystored's group to read; the store opens on them and attests,
// writing nothing in factory/. On a certified device the step does
// nothing.
func TestPrepareFactory(t *testing.T) {
	state := t.TempDir()
	gid := os.Getegid()
	if err := keystore.PrepareFactory(state, gid); err != nil {
		t.Fatal(err)
	}
	factory := filepath.Join(state, "factory")
	for _, k := range []string{"root.key", "root-sm2.key"} {
		st, err := os.Stat(filepath.Join(factory, k))
		if err != nil {
			t.Fatal(err)
		}
		if g := int(st.Sys().(*syscall.Stat_t).Gid); st.Mode().Perm() != 0o640 || g != gid {
			t.Errorf("%s: mode %o group %d, want 640 and keystored's %d", k, st.Mode().Perm(), g, gid)
		}
	}
	pub := inode(t, keystore.RootPubPath(state))
	ks, err := keystore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	if inode(t, keystore.RootPubPath(state)) != pub {
		t.Error("the store wrote root.pub the root's step made")
	}
	roots, err := keystore.LoadRootPub(keystore.RootPubPath(state))
	if err != nil {
		t.Fatal(err)
	}
	a, err := ks.Attest("com.example.bank", "n", "")
	if err != nil || keystore.VerifyAttestation(roots, a, "com.example.bank", "n") != nil {
		t.Fatalf("attestation on the root's development root: %v", err)
	}
	if err := keystore.PrepareFactory(state, gid); err != nil || inode(t, keystore.RootPubPath(state)) != pub {
		t.Errorf("the step again changed root.pub: %v", err)
	}

	certified := t.TempDir()
	if err := os.MkdirAll(filepath.Join(certified, "factory"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(certified, "factory", "device.cert"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := keystore.PrepareFactory(certified, gid); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"root.key", "root-sm2.key", "root.pub"} {
		if _, err := os.Stat(filepath.Join(certified, "factory", f)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the step made %s on a certified device: %v", f, err)
		}
	}
}

// The factory runner, root, writes the station's certificates into
// factory/ after keystored checked them, the check writing nothing; then
// keystored takes them up from a factory/ it may not write, as on a
// phone where it is root's and keystored is not.
func TestCertificatesWrittenByTheRunner(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a directory of mode 0555 all the same")
	}
	state := t.TempDir()
	ks, err := keystore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	c := certifyStore(t, ks)
	other, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	theirs := certifyStore(t, other)
	factory := filepath.Join(state, "factory")
	before, err := os.ReadDir(factory)
	if err != nil {
		t.Fatal(err)
	}
	pub := inode(t, keystore.RootPubPath(state))
	if err := ks.CheckDeviceCerts(theirs); err == nil {
		t.Error("another device's certificates passed the check")
	}
	if err := ks.CheckDeviceCerts(c); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadDir(factory)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) || inode(t, keystore.RootPubPath(state)) != pub || ks.Provisioned() {
		t.Fatalf("the check wrote factory/: %v, was %v", after, before)
	}

	if err := keystore.WriteDeviceCerts(state, c); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(factory, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(factory, 0o755) })
	if err := ks.InstallDeviceCerts(c); err != nil {
		t.Fatalf("taking up the certificates the runner wrote: %v", err)
	}
	roots, err := keystore.ParseRoots(c.Root)
	if err != nil {
		t.Fatal(err)
	}
	for _, alg := range []string{"", keystore.AlgSM2, keystore.AlgP256} {
		a, err := ks.Attest("com.example.bank", "n", alg)
		if err != nil || keystore.VerifyAttestation(roots, a, "com.example.bank", "n") != nil {
			t.Errorf("%q: attestation after the take-up: %v", alg, err)
		}
	}
	for _, k := range []string{"root.key", "root-sm2.key"} {
		if _, err := os.Stat(filepath.Join(factory, k)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the development root's %s still there: %v", k, err)
		}
	}
	if err := os.Chmod(factory, 0o755); err != nil {
		t.Fatal(err)
	}
	again, err := keystore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	if a, err := again.Attest("com.example.bank", "n", ""); err != nil || keystore.VerifyAttestation(roots, a, "com.example.bank", "n") != nil {
		t.Errorf("the reopened store: %v", err)
	}
}
