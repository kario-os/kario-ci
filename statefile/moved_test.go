package statefile_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
)

// top is a state directory with a file at its top, old, its copy beside it
// and its place in shell/, path.
func top(t *testing.T) (dir, old, path string) {
	t.Helper()
	dir = t.TempDir()
	old, path = filepath.Join(dir, "settings.json"), filepath.Join(dir, "shell", "settings.json")
	if err := os.WriteFile(old, []byte(`{"language":"es","theme":"amber"}`), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old+statefile.Bak, []byte(`{"language":"es"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "shell"), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir, old, path
}

func content(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return "(" + err.Error() + ")"
	}
	fi, _ := os.Stat(path)
	return fi.Mode().Perm().String() + " " + string(raw)
}

func gone(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s still there: %v", p, err)
		}
	}
}

// Where the data is not encrypted (every board without crypt) nothing
// moves and the file stays where the other slot's system reads it; a
// later release's file in its class directory is read there.
func TestMovedWithoutEncryption(t *testing.T) {
	_, old, path := top(t)
	if moved, err := statefile.MoveIn(old, path); moved || err != nil {
		t.Fatalf("MoveIn: %v %v", moved, err)
	}
	if got := statefile.Moved(old, path); got != old {
		t.Errorf("Moved: %s", got)
	}
	if content(t, old) != `-rw-r----- {"language":"es","theme":"amber"}` {
		t.Errorf("old: %s", content(t, old))
	}
	gone(t, path, path+statefile.Bak)

	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	if got := statefile.Moved(old, path); got != old {
		t.Errorf("Moved with the copy alone at the top: %s", got)
	}
	if err := statefile.Remove(old); err != nil {
		t.Fatal(err)
	}
	if got := statefile.Moved(old, path); got != old {
		t.Errorf("Moved with neither: %s", got)
	}
	if err := statefile.Write(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := statefile.Moved(old, path); got != path {
		t.Errorf("Moved with a later release's: %s", got)
	}
}

// Where its directory is encrypted the file moves in with its copy,
// bytes and modes kept, and is found there; a stale copy at path, left by
// a move stopped midway, is replaced, and one the top no longer has is
// removed.
func TestMoveInMovesIntoAnEncryptedDirectory(t *testing.T) {
	dir, old, path := top(t)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{filepath.Join(dir, "shell"): statefile.Open})
	if err := os.WriteFile(path, []byte(`{"stale":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := statefile.Moved(old, path); got != old {
		t.Errorf("Moved before the move, both there: %s", got)
	}
	if moved, err := statefile.MoveIn(old, path); !moved || err != nil {
		t.Fatalf("MoveIn: %v %v", moved, err)
	}
	if content(t, path) != `-rw-r----- {"language":"es","theme":"amber"}` || content(t, path+statefile.Bak) != `-rw------- {"language":"es"}` {
		t.Errorf("moved: %s; its copy: %s", content(t, path), content(t, path+statefile.Bak))
	}
	gone(t, old, old+statefile.Bak)
	if got := statefile.Moved(old, path); got != path {
		t.Errorf("Moved after the move: %s", got)
	}
	if moved, err := statefile.MoveIn(old, path); moved || err != nil {
		t.Errorf("MoveIn again: %v %v", moved, err)
	}

	if err := os.WriteFile(old, []byte(`{"language":"zh-Hans"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if moved, err := statefile.MoveIn(old, path); !moved || err != nil {
		t.Fatalf("MoveIn without a copy at the top: %v %v", moved, err)
	}
	if content(t, path) != `-rw------- {"language":"zh-Hans"}` {
		t.Errorf("moved: %s", content(t, path))
	}
	gone(t, path+statefile.Bak, old)
}

// Move moves where MoveIn does not, into a directory that is not
// encrypted, the same way (stale copy replaced, the top emptied); into a
// locked one it moves nothing either.
func TestMoveWithoutEncryption(t *testing.T) {
	_, old, path := top(t)
	if err := os.WriteFile(path, []byte(`{"stale":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if moved, err := statefile.Move(old, path); !moved || err != nil {
		t.Fatalf("Move: %v %v", moved, err)
	}
	if content(t, path) != `-rw-r----- {"language":"es","theme":"amber"}` || content(t, path+statefile.Bak) != `-rw------- {"language":"es"}` {
		t.Errorf("moved: %s; its copy: %s", content(t, path), content(t, path+statefile.Bak))
	}
	gone(t, old, old+statefile.Bak)
	if moved, err := statefile.Move(old, path); moved || err != nil {
		t.Errorf("Move again: %v %v", moved, err)
	}

	dir, old, path := top(t)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{filepath.Join(dir, "shell"): statefile.Locked})
	if moved, err := statefile.Move(old, path); moved || !errors.Is(err, statefile.ErrLocked) {
		t.Errorf("Move into a locked directory: %v %v", moved, err)
	}
	gone(t, path)
}

// A fresh phone whose class directory is encrypted writes there from the
// start: nothing is ever made at the top.
func TestMovedOnAFreshEncryptedPhone(t *testing.T) {
	dir := t.TempDir()
	old, path := filepath.Join(dir, "crashes.json"), filepath.Join(dir, "shell", "crashes.json")
	statefiletest.Encrypt(t, map[string]statefile.Crypt{filepath.Join(dir, "shell"): statefile.Open})
	if got := statefile.Moved(old, path); got != path {
		t.Errorf("Moved: %s", got)
	}
	if moved, err := statefile.MoveIn(old, path); moved || err != nil {
		t.Errorf("MoveIn: %v %v", moved, err)
	}
}

// A locked class directory takes nothing: the file stays at the top and
// is found there; with nothing at the top, its place reads as locked, not
// missing.
func TestMoveInIntoALockedDirectory(t *testing.T) {
	dir, old, path := top(t)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{filepath.Join(dir, "shell"): statefile.Locked})
	if moved, err := statefile.MoveIn(old, path); moved || !errors.Is(err, statefile.ErrLocked) {
		t.Fatalf("MoveIn: %v %v", moved, err)
	}
	if got := statefile.Moved(old, path); got != old {
		t.Errorf("Moved: %s", got)
	}
	gone(t, path)
	if err := statefile.Remove(old); err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if _, err := statefile.ReadJSON(statefile.Moved(old, path), &v); !errors.Is(err, statefile.ErrLocked) || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("read with nothing at the top: %v", err)
	}
}

// MoveAtStart says what it moved, and what it did not and why, sweeps the
// temporary files killed writers left of the file and its copy at the top
// after a move, and says where the file is now: as before without
// encryption, in the class directory after a move, at the top where the
// class directory is locked.
func TestMoveAtStart(t *testing.T) {
	var said []string
	logf := func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) }
	dir, old, path := top(t)
	temps := []string{filepath.Join(dir, ".settings.json.123.tmp"), filepath.Join(dir, ".settings.json.bak.456.tmp")}
	for _, p := range temps {
		statefiletest.LeaveOld(t, p, []byte("{"))
	}
	if at := statefile.MoveAtStart(time.Now(), logf, old, path); at != old || len(said) != 0 {
		t.Fatalf("without encryption: at %s, said %q", at, said)
	}
	if content(t, temps[0]) != "-rw------- {" {
		t.Errorf("a temporary file went without a move: %s", content(t, temps[0]))
	}

	shell := filepath.Join(dir, "shell")
	statefiletest.Encrypt(t, map[string]statefile.Crypt{shell: statefile.Locked})
	if at := statefile.MoveAtStart(time.Now(), logf, old, path); at != old || len(said) != 1 ||
		!strings.HasPrefix(said[0], "state: "+old+" not moved into "+shell+": locked") {
		t.Fatalf("locked: at %s, said %q", at, said)
	}

	said = nil
	statefiletest.Encrypt(t, map[string]statefile.Crypt{shell: statefile.Open})
	if at := statefile.MoveAtStart(time.Now(), logf, old, path); at != path || len(said) != 3 || said[0] != "state: moved "+old+" into "+shell {
		t.Fatalf("open: at %s, said %q", at, said)
	}
	for _, p := range temps {
		statefiletest.Gone(t, p)
	}
	if content(t, path) != `-rw-r----- {"language":"es","theme":"amber"}` {
		t.Errorf("moved: %s", content(t, path))
	}
}

// With no room on the data partition for the copies (here: no file may
// grow past 16 bytes) the move fails, the file and its copy stay whole at
// the top, nothing is left half in the class directory, and the file is
// still found and read where it is: its program starts from it.
func TestMoveInOnAFullDisk(t *testing.T) {
	dir, old, path := top(t)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{filepath.Join(dir, "shell"): statefile.Open})
	var (
		moved  bool
		err    error
		at     string
		v      map[string]string
		reread error
	)
	statefiletest.FailPast(t, 16, func() {
		moved, err = statefile.MoveIn(old, path)
		at = statefile.Moved(old, path)
		_, reread = statefile.ReadJSON(at, &v)
	})
	if moved || !errors.Is(err, syscall.EFBIG) {
		t.Errorf("MoveIn: %v %v", moved, err)
	}
	if at != old || reread != nil || v["language"] != "es" || v["theme"] != "amber" {
		t.Errorf("found at %s: %v, %v", at, v, reread)
	}
	if content(t, old) != `-rw-r----- {"language":"es","theme":"amber"}` || content(t, old+statefile.Bak) != `-rw------- {"language":"es"}` {
		t.Errorf("old: %s; its copy: %s", content(t, old), content(t, old+statefile.Bak))
	}
	if ents, _ := os.ReadDir(filepath.Join(dir, "shell")); len(ents) != 0 {
		t.Errorf("left in shell/: %v", ents)
	}
	if moved, err := statefile.MoveIn(old, path); !moved || err != nil {
		t.Errorf("MoveIn with room again: %v %v", moved, err)
	}
}
