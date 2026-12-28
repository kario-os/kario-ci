// Package datacrypt is the kernel's side of the user data's encryption
// (43-phone-partitions.md §11): fscrypt's policies and keys on
// /var/lib/phone, the image's list of its directories by class, the check
// of that list at boot, and the services held back where it fails. The
// keys themselves stay in the keystore's backend (keystore.DataKeys).
package datacrypt

import (
	"crypto/hkdf"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// linux/fscrypt.h's values this package sets and reads, beside the ioctls'
// own in kernel_linux.go.
const (
	policyV2        = 2
	modeAES256XTS   = 1
	modeAES256CTS   = 4
	flagsPad32      = 0x03
	flagIVInoLblk64 = 0x08
	flagIVInoLblk32 = 0x10
	// MaxKeySize is the longest raw key the kernel takes.
	MaxKeySize = 64
	policySize = 24
)

// Identifier is a v2 key's identifier: what a policy names its key by.
type Identifier [16]byte

// KeyIdentifier is the identifier the kernel gives raw when it is added:
// HKDF-SHA512 of it with no salt and the context "fscrypt\0" 1
// (fs/crypto/keyring.c, fscrypt_init_hkdf).
func KeyIdentifier(raw []byte) Identifier {
	var id Identifier
	k, err := hkdf.Key(sha512.New, raw, nil, "fscrypt\x00\x01", len(id))
	if err != nil {
		panic(err)
	}
	copy(id[:], k)
	return id
}

func (id Identifier) String() string { return hex.EncodeToString(id[:]) }

func (id Identifier) MarshalText() ([]byte, error) { return []byte(id.String()), nil }

func (id *Identifier) UnmarshalText(b []byte) error {
	if hex.DecodedLen(len(b)) != len(id) {
		return fmt.Errorf("a key identifier of %d characters, not %d", len(b), hex.EncodedLen(len(id)))
	}
	_, err := hex.Decode(id[:], b)
	return err
}

// Policy is a directory's encryption policy (struct fscrypt_policy_v2);
// of a version other than 2 only Version is read.
type Policy struct {
	Version          uint8
	Contents         uint8
	Filenames        uint8
	Flags            uint8
	Log2DataUnitSize uint8
	Key              Identifier
}

func (p Policy) String() string {
	if p.Version != policyV2 {
		return fmt.Sprintf("a v%d policy", p.Version)
	}
	return fmt.Sprintf("v2 contents %d names %d flags %#x key %s", p.Contents, p.Filenames, p.Flags, p.Key)
}

// bytes is p as struct fscrypt_policy_v2.
func (p Policy) bytes() [policySize]byte {
	b := [policySize]byte{p.Version, p.Contents, p.Filenames, p.Flags, p.Log2DataUnitSize}
	copy(b[8:], p.Key[:])
	return b
}

// parsePolicy reads a policy as FS_IOC_GET_ENCRYPTION_POLICY_EX gives it.
func parsePolicy(b []byte) (Policy, error) {
	if len(b) == 0 {
		return Policy{}, errors.New("an empty policy")
	}
	if b[0] != policyV2 {
		return Policy{Version: b[0]}, nil
	}
	if len(b) < policySize {
		return Policy{}, fmt.Errorf("a v2 policy of %d bytes", len(b))
	}
	p := Policy{Version: b[0], Contents: b[1], Filenames: b[2], Flags: b[3], Log2DataUnitSize: b[4]}
	copy(p.Key[:], b[8:policySize])
	return p, nil
}

// crypts are the values of a board file's [storage] crypt (tools/sku.py)
// by the IV flag each sets.
var crypts = map[string]uint8{"iv_ino_lblk_64": flagIVInoLblk64, "iv_ino_lblk_32": flagIVInoLblk32}

// PolicyFor is the policy of a directory whose class key is key on a board
// whose crypt is crypt (43-phone-partitions.md §11.2): v2, AES-256-XTS for
// contents and AES-256-CTS for names padded to 32 bytes, crypt's IV flag,
// the file system's block as the data unit.
func PolicyFor(crypt string, key Identifier) (Policy, error) {
	flag, ok := crypts[crypt]
	if !ok {
		return Policy{}, fmt.Errorf("crypt %q is not one of %s", crypt, strings.Join(slices.Sorted(maps.Keys(crypts)), ", "))
	}
	return Policy{Version: policyV2, Contents: modeAES256XTS, Filenames: modeAES256CTS, Flags: flagsPad32 | flag, Key: key}, nil
}

// KeyStatus is a key's state in a file system (FSCRYPT_KEY_STATUS_*).
type KeyStatus uint32

const (
	KeyAbsent              KeyStatus = 1
	KeyPresent             KeyStatus = 2
	KeyIncompletelyRemoved KeyStatus = 3
)

func (s KeyStatus) String() string {
	switch s {
	case KeyAbsent:
		return "absent"
	case KeyPresent:
		return "present"
	case KeyIncompletelyRemoved:
		return "removed, files in use keep it"
	}
	return fmt.Sprintf("status %d", uint32(s))
}

var (
	// ErrNotEncrypted: the directory has no policy.
	ErrNotEncrypted = errors.New("not encrypted")
	// ErrUnsupported: the file system takes no encryption (ext4 made
	// without its encrypt feature, a kernel without fscrypt).
	ErrUnsupported = errors.New("the file system takes no encryption")
	// ErrKeyBusy: the key is removed, but files open under it keep it
	// until they are closed.
	ErrKeyBusy = errors.New("files in use keep the key")
)

// Kernel is fscrypt's ioctls. A key's ioctls take any path in its file
// system (mnt); policies are a directory's.
type Kernel interface {
	// AddKey adds the raw v2 key to mnt's file system and returns the
	// identifier the kernel gave it.
	AddKey(mnt string, raw []byte) (Identifier, error)
	// RemoveKey removes the key; ErrKeyBusy where open files keep it.
	RemoveKey(mnt string, id Identifier) error
	KeyStatus(mnt string, id Identifier) (KeyStatus, error)
	// SetPolicy sets dir's policy: dir must be an empty directory with
	// none, or one with p already.
	SetPolicy(dir string, p Policy) error
	// Policy is dir's policy, ErrNotEncrypted where it has none.
	Policy(dir string) (Policy, error)
}
