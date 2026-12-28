package statefile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Moved is where a state file that a release moved from old, at the top of
// the state directory, to path, in its class's directory
// (43-phone-partitions.md §11.3), is now: old while it or its copy is
// there; else path where it or its copy is, or where path's directory is
// encrypted; else old. So a phone whose data is not encrypted goes on
// reading and writing old, which the system in its other slot reads
// (§11.6), and reads path once a later release has written it there.
func Moved(old, path string) string {
	switch {
	case kept(old):
		return old
	case kept(path) || DirCrypt(filepath.Dir(path)) != Plain:
		return path
	}
	return old
}

func kept(path string) bool {
	_, err := os.Lstat(path)
	_, berr := os.Lstat(path + Bak)
	return err == nil || berr == nil
}

// MoveIn moves the state file at old and its copy to path where path's
// directory is encrypted, as its program starts and before it reads
// either: each is written whole at path and synced, then old's go, the
// copy first. old's replace path's, and one missing at old is removed at
// path, so a move stopped midway, which leaves both, is done again from
// old, which Moved finds first. The copies take room on the data partition:
// with none (a full partition), MoveIn fails and leaves old as it was,
// where Moved goes on finding it and its program reads and writes it, and
// the next start moves it. Where path's directory is not encrypted it does
// nothing; where it is locked, nothing either, and says ErrLocked. It
// reports whether it moved.
func MoveIn(old, path string) (bool, error) {
	if DirCrypt(filepath.Dir(path)) == Plain {
		return false, nil
	}
	return Move(old, path)
}

// Move is MoveIn whether or not path's directory is encrypted: for a file
// whose program can no longer read or write it at the top, on any phone
// (phone-pushd's, since it runs as a user of its own and the top is
// root's, 17-app-sandbox.md §5.8). The other slot's system must read path
// (43-phone-partitions.md §11.6, rule 1).
func Move(old, path string) (bool, error) {
	if DirCrypt(filepath.Dir(path)) == Locked {
		return false, fmt.Errorf("%w: %s", ErrLocked, filepath.Dir(path))
	}
	type file struct {
		data []byte
		mode fs.FileMode
	}
	var files [2]*file
	for i, sfx := range []string{"", Bak} {
		fi, err := os.Lstat(old + sfx)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return false, err
		case !fi.Mode().IsRegular():
			return false, fmt.Errorf("%s is not a file", old+sfx)
		}
		data, err := readFile(old + sfx)
		if err != nil {
			return false, err
		}
		files[i] = &file{data, fi.Mode().Perm()}
	}
	if files[0] == nil && files[1] == nil {
		return false, nil
	}
	for i, sfx := range []string{"", Bak} {
		var err error
		if f := files[i]; f != nil {
			err = Write(path+sfx, f.data, f.mode)
		} else if err = os.Remove(path + sfx); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return false, err
		}
	}
	syncDir(filepath.Dir(path))
	if err := Remove(old); err != nil {
		return false, err
	}
	syncDir(filepath.Dir(old))
	return true, nil
}

// MoveAtStart is MoveIn as a program starts, before it reads the file,
// said in logf: what moved, and what did not and why. After a move the
// temporary files of old and its copy that a writer killed in mid-write
// left at old go too (SweepOld: Write sweeps only where it writes). It
// returns where the file is now (Moved).
func MoveAtStart(start time.Time, logf func(string, ...any), old, path string) string {
	switch moved, err := MoveIn(old, path); {
	case err != nil:
		logf("state: %s not moved into %s: %v; read and written where it is", old, filepath.Dir(path), err)
	case moved:
		logf("state: moved %s into %s", old, filepath.Dir(path))
		dir, base := filepath.Dir(old), filepath.Base(old)
		SweepOld(start, logf, Old{Dir: dir, Name: "." + base + ".*.tmp"}, Old{Dir: dir, Name: "." + base + Bak + ".*.tmp"})
	}
	return Moved(old, path)
}
