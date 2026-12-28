package keystore

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// On a phone factory/ is a read-only mount in keystored's sandbox
// (ProtectSystem=strict), where unlink fails with EROFS before it looks
// the name up, there or not: keystored takes up the certificates the
// factory runner wrote, the development roots' keys already removed,
// removing nothing itself.
func TestInstallFromReadOnlyFactory(t *testing.T) {
	state := t.TempDir()
	ks, err := Open(state)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, pub, pubSM2 := ks.CSR()
	for _, p256 := range []bool{true, false} {
		csr := CSR{DeviceID: id, DevicePub: pub, DevicePubSM2: pubSM2}
		if p256 {
			csr.DevicePubP256 = ks.DevicePubP256()
		}
		c, err := ca.Certify(csr)
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteDeviceCerts(state, c); err != nil {
			t.Fatal(err)
		}
		factory := filepath.Join(state, "factory") + string(filepath.Separator)
		remove = func(p string) error {
			if strings.HasPrefix(p, factory) {
				return &fs.PathError{Op: "remove", Path: p, Err: syscall.EROFS}
			}
			return os.Remove(p)
		}
		err = ks.InstallDeviceCerts(c)
		remove = os.Remove
		if err != nil {
			t.Fatalf("P-256 certificate %v: taking up the runner's certificates from a read-only factory/: %v", p256, err)
		}
		if !ks.Provisioned() {
			t.Errorf("P-256 certificate %v: not provisioned", p256)
		}
	}
}
