package keystore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/statefile"
)

// The keystore directory's layout (43-phone-partitions.md §11.3): its top,
// never encrypted, keeps what the keys come from and the boot's state (the
// device keys, seed.key, device-tee.json, data.salt, the unlock flags,
// data-keys/); de/, of the device class, what the lock screen and minor
// mode need before the first unlock (lock.json, parent.json, the
// software backend's counters.json and its counter files lock.tries and
// parent.tries); ce/, of the credential class, the app keys with their
// seal nonces (apps/), the push keys (push/), the payment PIN (pin.json,
// pin.tries) and the fingerprints. A class's files are in its
// directory where that is a directory and at the top where it is not:
// phone-datakeys makes de/ and ce/, only on a board whose data is
// encrypted, before phone-keystored starts. Every other phone keeps the
// layout it always had, the one the system in its other slot reads
// (§11.6). ce/ locked (its key under the lock-screen PIN), the store opens
// on the rest and opens ce/ at the first right PIN (credential.go).

// classFiles are the names each class keeps in its directory: files, each
// with the copy statefile keeps of it, and directories.
var classFiles = map[string][]string{
	datacrypt.DE: {"lock.json", "lock.tries", "parent.json", "parent.tries", "counters.json"},
	datacrypt.CE: {"pin.json", "pin.tries", "fingerprints.json", "push", "apps"},
}

func keystoreDir(stateDir string) string { return filepath.Join(stateDir, "keystore") }

// classDir is the directory class's files are in under stateDir.
func classDir(stateDir, class string) string {
	top := keystoreDir(stateDir)
	if dir := filepath.Join(top, class); isDir(dir) {
		return dir
	}
	return top
}

func inClass(stateDir, class, name string) string {
	return filepath.Join(classDir(stateDir, class), name)
}

func isDir(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.IsDir()
}

// ErrLocked: a class's directory is encrypted and its key is not in the
// kernel. What it holds can be neither read nor written, which is not its
// being empty.
var ErrLocked = errors.New("locked: its key is not in the kernel")

// dataKernel is the kernel classOpen asks (a test's fake in its place).
var dataKernel datacrypt.Kernel = datacrypt.Linux{}

// classOpen: dir, a class's directory, can be read: it has no policy, its
// file system takes none, or its key is in the kernel.
func classOpen(dir string) error {
	p, err := dataKernel.Policy(dir)
	switch {
	case errors.Is(err, datacrypt.ErrNotEncrypted) || errors.Is(err, datacrypt.ErrUnsupported):
		return nil
	case err != nil:
		return fmt.Errorf("%s: %w", dir, err)
	}
	st, err := dataKernel.KeyStatus(dir, p.Key)
	switch {
	case err != nil:
		return fmt.Errorf("%s: %w", dir, err)
	case st != datacrypt.KeyPresent:
		return fmt.Errorf("%s: %w", dir, ErrLocked)
	}
	return nil
}

// classLocked: class's directory is there and its key is not in the
// kernel.
func classLocked(stateDir, class string) (bool, error) {
	dir := classDir(stateDir, class)
	if dir == keystoreDir(stateDir) {
		return false, nil
	}
	err := classOpen(dir)
	if errors.Is(err, ErrLocked) {
		return true, nil
	}
	return false, err
}

// pinSet: the device class's PIN file name is there (whole or not, or not
// to be looked at), at the top or in de/, or de/ is locked.
func pinSet(stateDir, name string) bool {
	top := keystoreDir(stateDir)
	de := filepath.Join(top, datacrypt.DE)
	return keptThere(filepath.Join(top, name)) || keptThere(filepath.Join(de, name)) ||
		isDir(de) && classOpen(de) != nil
}

// moveStep, where set, is called before each step of a move, which stops
// at its error (a test's power cut).
var moveStep func(step string) error

func step(what string) error {
	if moveStep == nil {
		return nil
	}
	return moveStep(what)
}

// moveIn moves into the directory of each of classes there is what the
// top still keeps of its class: a phone's files from before its board's
// data was encrypted, or a move a power cut stopped. Each file is copied
// and synced before it goes from the top, so a stop at any step leaves it
// whole in one place at least and the next start goes on; what the top
// keeps replaces the class directory's copy, which a stopped move may have
// left. Copied, not renamed: a rename into an encrypted directory fails
// (EXDEV). The temporary files killed writers left at the top under the
// names moved, last changed before since, go too. It returns what it did,
// as the log says it.
func moveIn(stateDir string, since time.Time, classes ...string) ([]string, error) {
	top := keystoreDir(stateDir)
	var did []string
	for _, class := range classes {
		dir := classDir(stateDir, class)
		if dir == top {
			continue
		}
		if err := classOpen(dir); err != nil {
			return did, err
		}
		var olds []statefile.Old
		for _, name := range classFiles[class] {
			src, dst := filepath.Join(top, name), filepath.Join(dir, name)
			move := moveKept
			if isDir(src) {
				move = moveTree
			}
			switch moved, err := move(src, dst); {
			case err != nil:
				return did, fmt.Errorf("moving %s into %s: %w", src, dir, err)
			case moved:
				did = append(did, fmt.Sprintf("state: moved %s into %s", src, dir))
			}
			olds = append(olds, statefile.Old{Dir: top, Name: "." + name + ".*.tmp"}, statefile.Old{Dir: top, Name: "." + name + statefile.Bak + ".*.tmp"})
		}
		statefile.SweepOld(since, func(f string, a ...any) { did = append(did, fmt.Sprintf(f, a...)) }, olds...)
	}
	return did, nil
}

// moveKept moves the file src and the copy statefile keeps of it to dst:
// the two at src replace dst's two, either missing at src removed at dst.
// It reports whether src had either.
func moveKept(src, dst string) (bool, error) {
	type file struct {
		data []byte
		mode fs.FileMode
	}
	var files [2]*file
	for i, sfx := range []string{"", statefile.Bak} {
		fi, err := os.Lstat(src + sfx)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return false, err
		case !fi.Mode().IsRegular():
			return false, fmt.Errorf("%s is not a file", src+sfx)
		}
		data, err := os.ReadFile(src + sfx)
		if err != nil {
			return false, err
		}
		files[i] = &file{data, fi.Mode().Perm()}
	}
	if files[0] == nil && files[1] == nil {
		return false, nil
	}
	for i, sfx := range []string{"", statefile.Bak} {
		if err := step("copy " + src + sfx); err != nil {
			return false, err
		}
		var err error
		if f := files[i]; f != nil {
			err = statefile.Write(dst+sfx, f.data, f.mode)
		} else if err = os.Remove(dst + sfx); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return false, err
		}
	}
	statefile.SyncDir(filepath.Dir(dst))
	if err := step("remove " + src); err != nil {
		return false, err
	}
	if err := statefile.Remove(src); err != nil {
		return false, err
	}
	statefile.SyncDir(filepath.Dir(src))
	return true, nil
}

// moveTree moves the directory src to dst file by file: each file at src
// replaces its copy at dst, then src goes. The temporary files killed
// writers left go with it uncopied. It reports whether src was there.
func moveTree(src, dst string) (bool, error) {
	err := filepath.WalkDir(src, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		switch {
		case e.IsDir():
			return os.MkdirAll(to, 0o700)
		case !e.Type().IsRegular():
			return fmt.Errorf("%s is neither a file nor a directory", path)
		case strings.HasPrefix(e.Name(), ".") && strings.HasSuffix(e.Name(), ".tmp"):
			return nil
		}
		fi, err := e.Info()
		if err != nil {
			return err
		}
		if err := step("copy " + path); err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return statefile.Write(to, data, fi.Mode().Perm())
	})
	if err != nil {
		return false, err
	}
	if err := statefile.SyncTree(dst); err != nil {
		return false, err
	}
	statefile.SyncDir(filepath.Dir(dst))
	if err := removeTree(src); err != nil {
		return false, err
	}
	statefile.SyncDir(filepath.Dir(src))
	return true, nil
}

// removeTree removes dir file by file, then its directories, deepest first.
func removeTree(dir string) error {
	var dirs []string
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case e.IsDir():
			dirs = append(dirs, path)
			return nil
		}
		if err := step("remove " + path); err != nil {
			return err
		}
		return os.Remove(path)
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Remove(dirs[i]); err != nil {
			return err
		}
	}
	return nil
}
