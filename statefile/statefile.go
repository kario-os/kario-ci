// Package statefile writes the phone's state files whole and reads them
// back, for the Shell and the system services: a file is replaced in one
// step, so a crash, a power cut or a full disk in mid-write leaves the old
// file or the new one, never a part of either. State whose loss would
// weaken the phone's protections (a parent's limits, the store's takedowns)
// is written twice, the second time to path.bak, and read back from there
// when path is damaged.
package statefile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Bak is the suffix of the copy WriteKeep keeps.
const Bak = ".bak"

// ErrDamaged: the file is there but does not read or decode whole, and no
// copy kept of it does.
var ErrDamaged = errors.New("damaged")

// ErrLocked: the file is in an encrypted directory whose key is not in the
// kernel (43-phone-partitions.md §11.3), where it can be neither read nor
// written and may well be there: the kernel refuses to open a file there
// (ENOKEY) and finds no name looked up by its plain text (ENOENT). It is
// neither fs.ErrNotExist nor ErrDamaged, so no reader takes it for missing
// or damaged: no defaults over it, nothing moved aside or removed.
var ErrLocked = errors.New("locked: its directory's key is not in the kernel")

// Crypt is a directory's encryption (fscrypt) as the kernel has it.
type Crypt uint8

const (
	// Plain: no policy, or a file system that takes none.
	Plain Crypt = iota
	// Open: encrypted, with its key in the kernel.
	Open
	// Locked: encrypted, with its key not in the kernel, or a policy this
	// package does not know.
	Locked
)

// crypt is FakeCrypt's f.
var crypt atomic.Pointer[func(dir string) Crypt]

// DirCrypt is dir's encryption, or that of the nearest directory above it
// that is there: a name in a locked directory is not there to look up.
func DirCrypt(dir string) Crypt {
	if f := crypt.Load(); f != nil {
		return (*f)(dir)
	}
	return kernelCrypt(dir)
}

// FakeCrypt has DirCrypt answer with f from now on, for tests of encrypted
// and locked directories on a disk that has none; nil puts the kernel
// back.
func FakeCrypt(f func(dir string) Crypt) {
	if f == nil {
		crypt.Store(nil)
		return
	}
	crypt.Store(&f)
}

// locked: err, reading or removing path, means path's directory is locked.
func locked(path string, err error) bool {
	return noKey(err) || errors.Is(err, fs.ErrNotExist) && DirCrypt(filepath.Dir(path)) == Locked
}

// lockedErr is ErrLocked for path, wrapping err unless it says missing.
func lockedErr(path string, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrLocked, path)
	}
	return fmt.Errorf("%w: %w", ErrLocked, err)
}

type tempFile interface {
	io.Writer
	Name() string
	Chmod(fs.FileMode) error
	Sync() error
	Close() error
}

// createTemp makes the temporary file a write goes to (tests put a writer
// that fails or stops in mid-write in its place).
var createTemp = func(dir, pattern string) (tempFile, error) { return os.CreateTemp(dir, pattern) }

// Write replaces path with data: a temporary file beside it is written,
// given perm, synced and renamed over path, then the directory is synced.
// The directory is made (0700) if missing. Unlike os.WriteFile the mode is
// perm exactly, not reduced by the umask, and a symbolic link at path is
// replaced rather than followed. Temporary files of path that a killed
// writer left go with the next write. In a locked directory the kernel
// takes no new file: ErrLocked.
func Write(path string, data []byte, perm fs.FileMode) error {
	if err := replace(path, data, perm); err != nil {
		return err
	}
	syncDir(filepath.Dir(path))
	return nil
}

// WriteKeep is Write, then the same again to path.bak: a copy of the last
// state written whole, apart from path's blocks, for ReadJSON to fall back
// on.
func WriteKeep(path string, data []byte, perm fs.FileMode) error {
	if err := replace(path, data, perm); err != nil {
		return err
	}
	err := replace(path+Bak, data, perm)
	syncDir(filepath.Dir(path))
	return err
}

// Remove removes path and the copy WriteKeep kept, the copy first: a file
// missing beside its copy counts as damaged (ReadJSON). In a locked
// directory it removes nothing and says ErrLocked: the names there are not
// those of path.
func Remove(path string) error {
	if err := os.Remove(path + Bak); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	err := os.Remove(path)
	switch {
	case err == nil:
		return nil
	case locked(path, err):
		return lockedErr(path, err)
	case errors.Is(err, fs.ErrNotExist):
		return nil
	}
	return err
}

// inflight holds the temporary files this process is writing now, which
// sweep leaves alone.
var inflight sync.Map

// begun counts the writes this process has begun (Writes).
var begun atomic.Uint64

// Writes is the number of writes this process has begun (WriteKeep's two
// count as two), whether they then failed or not: compared before and
// after a call it says whether the call wrote, also where no write can
// succeed (a file system mounted read-only).
func Writes() uint64 { return begun.Load() }

func replace(path string, data []byte, perm fs.FileMode) (err error) {
	defer func() { err = replaceErr(path, err) }()
	begun.Add(1)
	dir, base := filepath.Dir(path), filepath.Base(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := createTemp(dir, "."+base+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	mine := filepath.Join(dir, filepath.Base(tmp))
	inflight.Store(mine, true)
	defer inflight.Delete(mine)
	err = f.Chmod(perm)
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		watched(path)
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	sweep(dir, base)
	return nil
}

// replaceErr is replace's error, ErrLocked where the kernel refused a name
// in a locked directory.
func replaceErr(path string, err error) error {
	if noKey(err) {
		return lockedErr(path, err)
	}
	return err
}

// sweep removes the temporary files of base in dir that a writer killed in
// mid-write left (a power cut, SIGKILL): regular files named exactly as
// replace names them, other than this process's own in flight.
func sweep(dir, base string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		if _, busy := inflight.Load(p); !busy && e.Type().IsRegular() && isTemp(e.Name(), base) {
			_ = os.Remove(p)
		}
	}
}

// isTemp: name is one of os.CreateTemp's names for "."+base+".*.tmp", the
// random part being decimal digits.
func isTemp(name, base string) bool {
	rest, ok := strings.CutPrefix(name, "."+base+".")
	if !ok {
		return false
	}
	digits, ok := strings.CutSuffix(rest, ".tmp")
	return ok && digits != "" && strings.Trim(digits, "0123456789") == ""
}

// Old is a name the writer a state file had before this package gave its
// temporary file, in the directory it wrote it in. In Name a "*" stands
// for one or more decimal digits (os.CreateTemp's random part), a "?" for
// one lowercase hex digit.
type Old struct {
	Dir, Name string
}

// SweepOld removes, at a program's start, the temporary files of its old
// writers (old) that one killed in mid-write left: nothing writes or
// removes those names any more, and some hold what the state file held
// (keys). Only regular files this process's user owns, last changed before
// since, go, each said in logf by its path; links, directories and other
// users' files stay.
func SweepOld(since time.Time, logf func(string, ...any), old ...Old) {
	uid := os.Getuid()
	for _, o := range old {
		ents, err := os.ReadDir(o.Dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !e.Type().IsRegular() || !oldName(o.Name, e.Name()) {
				continue
			}
			p := filepath.Join(o.Dir, e.Name())
			fi, err := os.Lstat(p)
			if err != nil || !fi.Mode().IsRegular() || !fi.ModTime().Before(since) {
				continue
			}
			if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != uid {
				continue
			}
			if err := os.Remove(p); err != nil {
				logf("state: %s, left by a writer killed in mid-write, not removed: %v", p, err)
				continue
			}
			logf("state: removed %s, left by a writer killed in mid-write", p)
		}
	}
}

func oldName(pattern, name string) bool {
	for pattern != "" {
		switch pattern[0] {
		case '*':
			rest := strings.TrimLeft(name, "0123456789")
			if rest == name {
				return false
			}
			name = rest
		case '?':
			if name == "" || !strings.ContainsRune("0123456789abcdef", rune(name[0])) {
				return false
			}
			name = name[1:]
		default:
			if name == "" || name[0] != pattern[0] {
				return false
			}
			name = name[1:]
		}
		pattern = pattern[1:]
	}
	return name == ""
}

// SyncTree syncs every file and directory under dir, dir too: a directory
// written file by file (an app's code unpacked) is whole on the disk before
// it is renamed into place.
func SyncTree(dir string) error {
	return filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case e.IsDir():
			syncDir(path)
		case e.Type().IsRegular():
			return SyncFile(path)
		}
		return nil
	})
}

// SyncDir makes the renames in dir durable, as Write does after its own.
func SyncDir(dir string) { syncDir(dir) }

// SyncFile makes the content of the file at path durable: a file copied
// or received in pieces is whole on the disk before it is renamed into
// place or an index names it.
func SyncFile(path string) error {
	watched(path)
	return syncPath(path)
}

// watch is WatchSyncs' f.
var watch atomic.Pointer[func(path string)]

// WatchSyncs has f told of every sync this package makes from now on, on
// the goroutine that makes it and before it starts: the file a write
// replaces (its temporary file is the one synced), or the file or
// directory synced. nil stops it. For tests that a goroutine that must
// not wait for the disk, the Shell's event loop, does not.
func WatchSyncs(f func(path string)) {
	if f == nil {
		watch.Store(nil)
		return
	}
	watch.Store(&f)
}

func watched(path string) {
	if f := watch.Load(); f != nil {
		(*f)(path)
	}
}

// syncPath syncs the file or directory at path (tests watch it).
var syncPath = func(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// syncDir makes the renames in dir durable; a file system that cannot sync
// a directory has them durable with its next commit.
func syncDir(dir string) { _ = SyncFile(dir) }

// readFile reads a state file (tests put the kernel's refusals in its
// place).
var readFile = os.ReadFile

// ReadJSON decodes the state file at path into v, which only a file that
// decodes whole changes. When path is damaged (it does not read or decode,
// or it is missing beside its copy) the copy WriteKeep kept is decoded
// instead, bak says so, and path is written again from it. Neither file
// there: an error wrapping fs.ErrNotExist. Neither whole: one wrapping
// ErrDamaged, with both files left as they are. In a locked directory:
// ErrLocked, with nothing read, written or decoded.
func ReadJSON(path string, v any) (bak bool, err error) {
	raw, bak, err := Read(path, func(raw []byte) error {
		return json.Unmarshal(raw, reflect.New(reflect.TypeOf(v).Elem()).Interface())
	})
	if err != nil {
		return false, err
	}
	return bak, json.Unmarshal(raw, v)
}

// Read is ReadJSON for a file that is not JSON: it returns the content of
// path, or of its copy, that check accepts (nil: any that reads). The
// error of a damaged file wraps the read's or check's errors too, so a
// file that could not be read (its mode, a mount gone) can be told from
// one that read but is not whole.
func Read(path string, check func([]byte) error) (data []byte, bak bool, err error) {
	if check == nil {
		check = func([]byte) error { return nil }
	}
	raw, err := readFile(path)
	if err == nil {
		if err = check(raw); err == nil {
			return raw, false, nil
		}
	}
	if locked(path, err) {
		return nil, false, lockedErr(path, err)
	}
	missing := errors.Is(err, fs.ErrNotExist)
	kept, kerr := readFile(path + Bak)
	switch {
	case noKey(kerr):
		return nil, false, lockedErr(path+Bak, kerr)
	case kerr == nil:
		if kerr = check(kept); kerr == nil {
			mode := fs.FileMode(0o600)
			if st, err := os.Stat(path + Bak); err == nil {
				mode = st.Mode().Perm()
			}
			_ = Write(path, kept, mode)
			return kept, true, nil
		}
	case missing && errors.Is(kerr, fs.ErrNotExist):
		return nil, false, err
	}
	if missing {
		return nil, false, fmt.Errorf("%w: %s missing, its copy: %w", ErrDamaged, path, kerr)
	}
	if errors.Is(kerr, fs.ErrNotExist) {
		return nil, false, fmt.Errorf("%w: %w", ErrDamaged, err)
	}
	return nil, false, fmt.Errorf("%w: %w; its copy: %w", ErrDamaged, err, kerr)
}
