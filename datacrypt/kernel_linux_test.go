package datacrypt

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

func TestTheValuesAreLinuxs(t *testing.T) {
	for _, c := range []struct {
		name      string
		ours, its uint64
	}{
		{"FSCRYPT_POLICY_V2", policyV2, unix.FSCRYPT_POLICY_V2},
		{"FSCRYPT_MODE_AES_256_XTS", modeAES256XTS, unix.FSCRYPT_MODE_AES_256_XTS},
		{"FSCRYPT_MODE_AES_256_CTS", modeAES256CTS, unix.FSCRYPT_MODE_AES_256_CTS},
		{"FSCRYPT_POLICY_FLAGS_PAD_32", flagsPad32, unix.FSCRYPT_POLICY_FLAGS_PAD_32},
		{"FSCRYPT_POLICY_FLAG_IV_INO_LBLK_64", flagIVInoLblk64, unix.FSCRYPT_POLICY_FLAG_IV_INO_LBLK_64},
		{"FSCRYPT_POLICY_FLAG_IV_INO_LBLK_32", flagIVInoLblk32, unix.FSCRYPT_POLICY_FLAG_IV_INO_LBLK_32},
		{"FSCRYPT_MAX_KEY_SIZE", MaxKeySize, unix.FSCRYPT_MAX_KEY_SIZE},
		{"FSCRYPT_KEY_IDENTIFIER_SIZE", uint64(len(Identifier{})), unix.FSCRYPT_KEY_IDENTIFIER_SIZE},
		{"struct fscrypt_policy_v2", policySize, uint64(unsafe.Sizeof(unix.FscryptPolicyV2{}))},
		{"FSCRYPT_KEY_STATUS_ABSENT", uint64(KeyAbsent), unix.FSCRYPT_KEY_STATUS_ABSENT},
		{"FSCRYPT_KEY_STATUS_PRESENT", uint64(KeyPresent), unix.FSCRYPT_KEY_STATUS_PRESENT},
		{"FSCRYPT_KEY_STATUS_INCOMPLETELY_REMOVED", uint64(KeyIncompletelyRemoved), unix.FSCRYPT_KEY_STATUS_INCOMPLETELY_REMOVED},
	} {
		if c.ours != c.its {
			t.Errorf("%s: ours %#x, linux's %#x", c.name, c.ours, c.its)
		}
	}
	p, _ := PolicyFor("iv_ino_lblk_32", KeyIdentifier([]byte("x")))
	b := p.bytes()
	v2 := (*unix.FscryptPolicyV2)(unsafe.Pointer(&b))
	if v2.Version != p.Version || v2.Contents_encryption_mode != p.Contents || v2.Filenames_encryption_mode != p.Filenames ||
		v2.Flags != p.Flags || v2.Log2_data_unit_size != p.Log2DataUnitSize || v2.Master_key_identifier != p.Key {
		t.Errorf("struct fscrypt_policy_v2 %+v, policy %+v", *v2, p)
	}
}

// TestLinux runs the ioctls where the temporary directory's file system
// takes encryption (ext4 made with -O encrypt): on the build host's disks
// it is skipped, on QEMU's scratch disk it runs (docs/43 §11.10).
func TestLinux(t *testing.T) {
	var k Linux
	dir := t.TempDir()
	if _, err := k.Policy(dir); errors.Is(err, ErrUnsupported) {
		t.Skipf("%s: %v", dir, err)
	} else if !errors.Is(err, ErrNotEncrypted) {
		t.Fatal(err)
	}
	raw := make([]byte, MaxKeySize)
	rand.Read(raw)
	id, err := k.AddKey(dir, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.RemoveKey(dir, id) })
	if id != KeyIdentifier(raw) {
		t.Fatalf("the kernel's identifier %s, KeyIdentifier's %s", id, KeyIdentifier(raw))
	}
	if s, err := k.KeyStatus(dir, id); s != KeyPresent || err != nil {
		t.Fatalf("status %v, %v", s, err)
	}
	p, _ := PolicyFor("iv_ino_lblk_64", id)
	enc := filepath.Join(dir, "enc")
	os.Mkdir(enc, 0o700)
	if err := k.SetPolicy(enc, p); err != nil {
		t.Fatal(err)
	}
	if err := k.SetPolicy(enc, p); err != nil {
		t.Errorf("the same policy again: %v", err)
	}
	if got, err := k.Policy(enc); got != p || err != nil {
		t.Fatalf("policy %v, %v; want %v", got, err, p)
	}
	if err := os.WriteFile(filepath.Join(enc, "f"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	other, _ := PolicyFor("iv_ino_lblk_32", id)
	if err := k.SetPolicy(enc, other); !errors.Is(err, unix.EEXIST) {
		t.Errorf("another policy over a set one: %v", err)
	}
	plain := filepath.Join(dir, "plain")
	os.Mkdir(plain, 0o700)
	os.WriteFile(filepath.Join(plain, "f"), nil, 0o600)
	if err := k.SetPolicy(plain, p); !errors.Is(err, unix.ENOTEMPTY) {
		t.Errorf("a policy on a directory with files: %v", err)
	}
	if err := os.Symlink(enc, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Policy(filepath.Join(dir, "link")); err == nil {
		t.Error("a link's policy was read through it")
	}
	if err := k.RemoveKey(dir, id); err != nil && !errors.Is(err, ErrKeyBusy) {
		t.Fatal(err)
	}
	if s, err := k.KeyStatus(dir, id); s == KeyPresent || err != nil {
		t.Errorf("status after removing %v, %v", s, err)
	}
}
