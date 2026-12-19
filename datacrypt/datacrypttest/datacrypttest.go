// Package datacrypttest is a fake datacrypt.Kernel for tests: real
// directories, their policies and the keys in memory.
package datacrypttest

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/kario-os/kario/datacrypt"
)

// Kernel is the fake. A policy belongs to the directory it was set on, not
// its path: one moved away takes it along, one put in its place has none,
// and one removed takes it out (each is kept open, so its inode number
// goes to no other directory while the Kernel lives). Directories under an
// encrypted one have its policy.
type Kernel struct {
	mu       sync.Mutex
	policies []policy
	keys     map[datacrypt.Identifier][]byte
	// Unsupported: the file system takes no encryption.
	Unsupported bool
	// Added counts the keys added.
	Added int
}

type policy struct {
	fi   fs.FileInfo
	p    datacrypt.Policy
	open *os.File
}

var _ datacrypt.Kernel = (*Kernel)(nil)

func New() *Kernel { return &Kernel{keys: map[datacrypt.Identifier][]byte{}} }

func (k *Kernel) AddKey(mnt string, raw []byte) (datacrypt.Identifier, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.supported(mnt); err != nil {
		return datacrypt.Identifier{}, err
	}
	if len(raw) == 0 || len(raw) > datacrypt.MaxKeySize {
		return datacrypt.Identifier{}, syscall.EINVAL
	}
	id := datacrypt.KeyIdentifier(raw)
	k.keys[id] = bytes.Clone(raw)
	k.Added++
	return id, nil
}

func (k *Kernel) RemoveKey(mnt string, id datacrypt.Identifier) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.supported(mnt); err != nil {
		return err
	}
	if _, ok := k.keys[id]; !ok {
		return fmt.Errorf("key %s: %w", id, fs.ErrNotExist)
	}
	delete(k.keys, id)
	return nil
}

func (k *Kernel) KeyStatus(mnt string, id datacrypt.Identifier) (datacrypt.KeyStatus, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.supported(mnt); err != nil {
		return 0, err
	}
	if _, ok := k.keys[id]; ok {
		return datacrypt.KeyPresent, nil
	}
	return datacrypt.KeyAbsent, nil
}

func (k *Kernel) SetPolicy(dir string, p datacrypt.Policy) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	fi, err := k.dir(dir)
	if err != nil {
		return err
	}
	if got, ok := k.lookup(dir); ok {
		if got == p {
			return nil
		}
		return &fs.PathError{Op: "set policy", Path: dir, Err: syscall.EEXIST}
	}
	if p.Version != 2 {
		return &fs.PathError{Op: "set policy", Path: dir, Err: syscall.EINVAL}
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	if _, err := f.Readdirnames(1); err != io.EOF {
		f.Close()
		return &fs.PathError{Op: "set policy", Path: dir, Err: syscall.ENOTEMPTY}
	}
	k.policies = append(k.policies, policy{fi, p, f})
	return nil
}

func (k *Kernel) Policy(dir string) (datacrypt.Policy, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, err := k.dir(dir); err != nil {
		return datacrypt.Policy{}, err
	}
	if p, ok := k.lookup(dir); ok {
		return p, nil
	}
	return datacrypt.Policy{}, fmt.Errorf("%s: %w", dir, datacrypt.ErrNotEncrypted)
}

// Encrypt gives dir p whatever is in it: someone with the storage, offline.
func (k *Kernel) Encrypt(dir string, p datacrypt.Policy) {
	k.mu.Lock()
	defer k.mu.Unlock()
	fi, err := os.Lstat(dir)
	if err != nil {
		panic(err)
	}
	f, err := os.Open(dir)
	if err != nil {
		panic(err)
	}
	k.policies = append(k.policies, policy{fi, p, f})
}

// Boot is the next boot: the keys gone, the policies kept.
func (k *Kernel) Boot() {
	k.mu.Lock()
	defer k.mu.Unlock()
	clear(k.keys)
	k.Added = 0
}

// Key is the raw key added under id, nil if none.
func (k *Kernel) Key(id datacrypt.Identifier) []byte {
	k.mu.Lock()
	defer k.mu.Unlock()
	return bytes.Clone(k.keys[id])
}

func (k *Kernel) supported(path string) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	if k.Unsupported {
		return fmt.Errorf("%s: %w", path, datacrypt.ErrUnsupported)
	}
	return nil
}

// dir is the policy ioctls' open: a directory, not followed if a link.
func (k *Kernel) dir(path string) (fs.FileInfo, error) {
	fi, err := os.Lstat(path)
	switch {
	case err != nil:
		return nil, err
	case fi.Mode()&fs.ModeSymlink != 0:
		return nil, &fs.PathError{Op: "open", Path: path, Err: syscall.ELOOP}
	case !fi.IsDir():
		return nil, &fs.PathError{Op: "open", Path: path, Err: syscall.ENOTDIR}
	case k.Unsupported:
		return nil, fmt.Errorf("%s: %w", path, datacrypt.ErrUnsupported)
	}
	return fi, nil
}

// lookup is path's policy: its own, or that of the nearest encrypted
// directory above it.
func (k *Kernel) lookup(path string) (datacrypt.Policy, bool) {
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		if fi, err := os.Lstat(p); err == nil {
			for _, e := range k.policies {
				if os.SameFile(e.fi, fi) {
					return e.p, true
				}
			}
		}
		if filepath.Dir(p) == p {
			return datacrypt.Policy{}, false
		}
	}
}
