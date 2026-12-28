// Package wipe is a factory reset's erasing of the data area
// (docs/31-lock-and-biometrics.md §11). The Shell leaves a request in the
// persistent area, which the wipe does not reach (on a phone the state
// partition, /var/lib/slots, outside the data partition), and restarts the
// phone; the wipe happens on the next boot before the phone's services
// start. On a phone the early boot does it with yocto's data-wipe: the
// initramfs makes the data partition anew, and phone-wipe.service empties
// the data directories where there is no such partition. On a developer
// machine phone-shell does it to its state dir with Boot before it starts
// its services. Both take the same steps, destroy the same paths first
// (Destroy) and keep the same paths (Keep).
package wipe

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/keystore"
)

// Destroy are the paths under the state dir that a wipe destroys before
// anything else (docs/43-phone-partitions.md §11.6): the data classes'
// wrapped keys with the secdiscardables their wraps mix in
// (keystore.DataKeysDir), whose files are overwritten in place before they
// go, and the data salt, which is only removed: without the
// secdiscardables it unwraps no data key. Keep never names one of them, or
// a path above or under one.
// yocto's data-wipe destroys the same (WIPE_DESTROY, under /var/lib/phone).
var Destroy = []string{"keystore/data-keys", "keystore/data.salt"}

// Keep are the paths under the state dir that a wipe keeps: the device keys,
// which the factory's certificate names (in the TEE, the record of the one
// there, keystore.DeviceTEEPath, and the seed of the secrets the device
// key's would be, keystore.SeedPath), the factory's files (the device
// certificates, the roots, the store roots the factory provisioned) and
// the record that the device was ever unlocked (keystore.EverUnlockedPath),
// which attestations report.
// yocto's data-wipe keeps the same (WIPE_KEEP, under /var/lib/phone).
var Keep = []string{"factory", "keystore/device.key", "keystore/device-sm2.key", "keystore/device-p256.key", "keystore/device-tee.json", "keystore/seed.key", "keystore/ever-unlocked"}

// What a wipe leaves in the persistent area until it is done: the request,
// the kept paths and the mark that they are all there.
const (
	dirName  = "wipe"
	request  = "request"
	keepName = "keep"
	keptMark = "kept"
)

// Why a reset was asked for (Request).
const (
	FromSettings   = "settings"   // Settings, with the lock-screen or the parental PIN
	FromLockScreen = "lockscreen" // the lock screen, without the PIN (forgotten)
)

// Request asks for a wipe on the next boot.
func Request(persist, why string) error {
	if persist == "" {
		return errors.New("wipe: no persistent area")
	}
	dir := filepath.Join(persist, dirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(dir, request+".tmp")
	line := fmt.Sprintf("kario-wipe/1 %s %d\n", why, time.Now().Unix())
	if err := writeSync(tmp, []byte(line), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, request)); err != nil {
		return err
	}
	return syncDir(dir)
}

// Requested: a wipe waits for the next boot.
func Requested(persist string) bool {
	_, err := os.Stat(filepath.Join(persist, dirName, request))
	return persist != "" && err == nil
}

// Boot does a requested wipe of the state dir and reports whether there was
// one: Destroy's paths destroyed, the kept paths copied into the persistent
// area (once: a wipe cut short starts over from the copies), the state dir
// emptied and the lost+found beside it too (emptyLost), the kept paths put
// back with a new data salt (keystore.NewDataSalt), the notes of the move
// into encryption removed from the persistent area (datacrypt.MoveNotes:
// a request or a move of the data wiped), the copies and their mark
// removed, the request last (a mark left without a request would hand
// these copies to the next reset).
func Boot(state, persist string) (bool, error) {
	if !Requested(persist) {
		return false, nil
	}
	if err := destroy(state); err != nil {
		return true, err
	}
	dir := filepath.Join(persist, dirName)
	keep := filepath.Join(dir, keepName)
	if _, err := os.Stat(filepath.Join(dir, keptMark)); err != nil {
		if err := os.RemoveAll(keep); err != nil {
			return true, err
		}
		for _, rel := range Keep {
			if err := copyTree(filepath.Join(state, rel), filepath.Join(keep, rel)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return true, fmt.Errorf("wipe: keeping %s: %w", rel, err)
			}
		}
		if err := writeSync(filepath.Join(dir, keptMark), nil, 0o600); err != nil {
			return true, err
		}
	}
	ents, err := os.ReadDir(state)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return true, err
	}
	for _, e := range ents {
		if err := os.RemoveAll(filepath.Join(state, e.Name())); err != nil {
			return true, err
		}
	}
	if err := emptyLost(state); err != nil {
		return true, err
	}
	for _, rel := range Keep {
		if err := copyTree(filepath.Join(keep, rel), filepath.Join(state, rel)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return true, fmt.Errorf("wipe: putting back %s: %w", rel, err)
		}
	}
	if err := keystore.NewDataSalt(state); err != nil {
		return true, err
	}
	if err := os.RemoveAll(datacrypt.MoveNotes(persist)); err != nil {
		return true, err
	}
	if err := syncDir(persist); err != nil {
		return true, err
	}
	for _, p := range []string{keptMark, keepName} {
		if err := os.RemoveAll(filepath.Join(dir, p)); err != nil {
			return true, err
		}
	}
	if err := syncDir(dir); err != nil {
		return true, err
	}
	if err := os.RemoveAll(dir); err != nil {
		return true, err
	}
	return true, syncDir(persist)
}

// Why is the reason the pending request gives, "" for none.
func Why(persist string) string {
	raw, err := os.ReadFile(filepath.Join(persist, dirName, request))
	if err != nil {
		return ""
	}
	f := strings.Fields(string(raw))
	if len(f) < 2 || f[0] != "kario-wipe/1" {
		return ""
	}
	return f[1]
}

// destroy removes Destroy's paths under state, the files directly in a
// directory among them first overwritten with zeros in place and synced:
// a removed file's blocks read back from the partition until they are
// reused or discarded, an overwritten one's no longer (the flash may keep
// copies of its own). Links are removed, never followed.
func destroy(state string) error {
	for _, rel := range Destroy {
		p := filepath.Join(state, rel)
		st, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if st.IsDir() {
			ents, err := os.ReadDir(p)
			if err != nil {
				return err
			}
			for _, e := range ents {
				if !e.Type().IsRegular() {
					continue
				}
				if err := zero(filepath.Join(p, e.Name())); err != nil {
					return fmt.Errorf("wipe: destroying %s: %w", rel, err)
				}
			}
		}
		if err := os.RemoveAll(p); err != nil {
			return err
		}
		if err := syncDir(filepath.Dir(p)); err != nil {
			return err
		}
	}
	return nil
}

// emptyLost empties the lost+found beside state, which is the data
// partition's where state's parent is its top (data-wipe's wipe_empty):
// what a repair moved there is the user's, and may be a directory of data
// keys the repair named nowhere, out of Destroy's reach. Every regular
// file under it is overwritten with zeros in place and synced (zero)
// before anything is removed; links are removed, never followed. The
// directory stays, for e2fsck to reconnect into without allocating. One
// the wipe may not read is not the phone's: on a phone the wipe runs as
// root.
func emptyLost(state string) error {
	lost := filepath.Join(filepath.Dir(state), "lost+found")
	if st, err := os.Lstat(lost); err != nil || !st.IsDir() {
		return nil
	}
	ents, err := os.ReadDir(lost)
	if errors.Is(err, fs.ErrPermission) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range ents {
		err := filepath.WalkDir(filepath.Join(lost, e.Name()), func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				err = zero(p)
			}
			return err
		})
		if err != nil {
			return fmt.Errorf("wipe: emptying lost+found: %w", err)
		}
	}
	for _, e := range ents {
		if err := os.RemoveAll(filepath.Join(lost, e.Name())); err != nil {
			return err
		}
	}
	return syncDir(lost)
}

// zero overwrites the file at path with as many zeros as it holds, in
// place, 64 KiB at a time whatever its size, and syncs it.
func zero(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err == nil {
		buf := make([]byte, min(st.Size(), 64<<10))
		for left := st.Size(); left > 0 && err == nil; left -= int64(len(buf)) {
			_, err = f.Write(buf[:min(left, int64(len(buf)))])
		}
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// copyTree copies a file or a directory with what is in it, modes kept.
func copyTree(src, dst string) error {
	st, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	switch {
	case st.IsDir():
		if err := os.MkdirAll(dst, st.Mode().Perm()); err != nil {
			return err
		}
		if err := os.Chmod(dst, st.Mode().Perm()); err != nil {
			return err
		}
		ents, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range ents {
			if err := copyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return nil
	case st.Mode().IsRegular():
		raw, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		if err := writeSync(dst, raw, st.Mode().Perm()); err != nil {
			return err
		}
		return os.Chmod(dst, st.Mode().Perm())
	}
	return fmt.Errorf("%s is neither a file nor a directory", src)
}

func writeSync(path string, raw []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
