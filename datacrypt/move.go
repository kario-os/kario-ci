package datacrypt

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/statefile"
)

// The move of a phone's directories into their classes
// (43-phone-partitions.md §11.9): on a data partition made before its
// board encrypted the user data, once the owner asks. What it goes by is
// in the persistent area (outside the data partition where the board has
// a state partition), under datacrypt/:
//
//	request  the owner's (RequestMove), until no listed directory is left
//	         to move
//	allowed  the early boot (slot-abl's crypt_due) let a boot move, boot=
//	         naming it (the kernel's boot_id): not a trial, the other
//	         slot's system reads encrypted directories, the file system
//	         given their features
//	refused  why a boot did not: why= (trial, other, tune2fs: the early
//	         boot's; room: Move's) and boot=
//	move     where a move is, its step and directory, for the next boot (or
//	         the first unlock) to go on from after a power cut
//	done     once none is left to move, alone: when (at=), the device
//	         class's key they moved under (de=), which the keys a factory
//	         reset makes do not match, and the trim of the data file
//	         system after the last (trimmed= the bytes it discarded, or
//	         untrimmed= why none)
//
// A factory reset removes them all (package wipe, data-wipe).
const (
	moveDir     = "datacrypt"
	requestFile = "request"
	allowedFile = "allowed"
	refusedFile = "refused"
	recordFile  = "move"
	doneFile    = "done"
	newSuffix   = ".crypt-new"
	oldSuffix   = ".crypt-old"
)

// A move's steps, each recorded before it is taken.
const (
	stepCopy   = "copy"
	stepSwap   = "swap"
	stepRemove = "remove"
)

// RequestMove leaves the owner's request in the persistent area.
func RequestMove(persist string) error {
	if persist == "" {
		return errors.New("datacrypt: no persistent area")
	}
	dir := filepath.Join(persist, moveDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return statefile.Write(filepath.Join(dir, requestFile), fmt.Appendf(nil, "kario-datacrypt/1 %d\n", time.Now().Unix()), 0o600)
}

// MoveNotes is where the move's notes are in the persistent area.
func MoveNotes(persist string) string { return filepath.Join(persist, moveDir) }

// MoveRequested: the owner's request is there.
func MoveRequested(persist string) bool {
	_, err := os.Stat(filepath.Join(persist, moveDir, requestFile))
	return persist != "" && err == nil
}

// MoveAllowed: the early boot let the boot bootID move.
func MoveAllowed(persist, bootID string) bool {
	return bootID != "" && note(persist, allowedFile)["boot"] == bootID
}

// MoveRefused is why the boot bootID did not move, "" where none says so.
func MoveRefused(persist, bootID string) string {
	n := note(persist, refusedFile)
	if bootID == "" || n["boot"] != bootID {
		return ""
	}
	return n["why"]
}

// MoveState is where the owner's request to move the directories into
// their classes stands at this boot (BootID), as Settings and
// phone-datakeys status say it.
type MoveState struct {
	// Plain: the file system of the state directory takes no policy:
	// made before its board encrypted the user data, and not given the
	// features since (the early boot's, at the request).
	Plain bool
	// Requested: the owner's request is there, made At.
	Requested bool
	At        time.Time
	// Allowed: the early boot let this boot move.
	Allowed bool
	// Refused is why this boot did not move (trial, other, tune2fs,
	// room), "" where no note naming it says; Need and Free are room's,
	// in bytes.
	Refused    string
	Need, Free int64
	// Stopped is the directory whose move a record says was stopped, ""
	// for none.
	Stopped string
	// Left are the directories listed encrypted still to move (Unmoved)
	// while the request is there and the file system takes policies.
	Left []string
	// Done is when the last of them moved, zero where none moved under
	// the device class's key of now (deKey); Trimmed: the data file
	// system was trimmed then.
	Done    time.Time
	Trimmed bool
}

// ReadMove is where the move of dirs under stateDir stands.
func ReadMove(k Kernel, stateDir, persist string, dirs []Dir) (MoveState, error) {
	var s MoveState
	if _, err := k.Policy(filepath.Dir(stateDir)); errors.Is(err, ErrUnsupported) {
		s.Plain = true
	}
	if persist == "" {
		return s, nil
	}
	switch raw, err := os.ReadFile(filepath.Join(persist, moveDir, requestFile)); {
	case err == nil:
		s.Requested = true
		var at int64
		if _, err := fmt.Sscanf(string(raw), "kario-datacrypt/1 %d", &at); err == nil {
			s.At = time.Unix(at, 0)
		}
	case !errors.Is(err, fs.ErrNotExist):
		return s, err
	}
	boot := BootID()
	s.Allowed = MoveAllowed(persist, boot)
	if n := note(persist, refusedFile); boot != "" && n["boot"] == boot {
		s.Refused = n["why"]
		s.Need, _ = strconv.ParseInt(n["need"], 10, 64)
		s.Free, _ = strconv.ParseInt(n["free"], 10, 64)
	}
	if raw, err := os.ReadFile(filepath.Join(persist, moveDir, recordFile)); err == nil {
		_, s.Stopped, _ = strings.Cut(strings.TrimSpace(string(raw)), " ")
	}
	if n := note(persist, doneFile); n["de"] != "" {
		at, err := strconv.ParseInt(n["at"], 10, 64)
		if de, ok := deKey(k, stateDir, dirs); ok && err == nil && n["de"] == de.String() {
			s.Done, s.Trimmed = time.Unix(at, 0), n["trimmed"] != ""
		}
	}
	if !s.Requested || s.Plain {
		return s, nil
	}
	for _, d := range dirs {
		if d.Class == None {
			continue
		}
		switch left, err := Unmoved(k, filepath.Join(stateDir, d.Path)); {
		case err != nil:
			return s, fmt.Errorf("%s: %w", d.Path, err)
		case left:
			s.Left = append(s.Left, d.Path)
		}
	}
	return s, nil
}

// deKey is the device class's key, as the policy of the first listed
// directory of the class whose policy can be read names it.
func deKey(k Kernel, stateDir string, dirs []Dir) (Identifier, bool) {
	for _, d := range dirs {
		if d.Class != DE {
			continue
		}
		if p, err := k.Policy(filepath.Join(stateDir, d.Path)); err == nil {
			return p.Key, true
		}
	}
	return Identifier{}, false
}

// note reads a note's name=value lines.
func note(persist, name string) map[string]string {
	raw, err := os.ReadFile(filepath.Join(persist, moveDir, name))
	if err != nil {
		return nil
	}
	n := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			n[k] = v
		}
	}
	return n
}

// MoveResult is what Move did.
type MoveResult struct {
	// Moved are the directories moved, in the order moved.
	Moved []string
	// Waiting are those left to move, by why each waits.
	Waiting map[string]string
	// AtUnlock are those of Waiting whose class's key is the credential
	// class's, not in the kernel until the first unlock adds it.
	AtUnlock []string
	// Refused is why none was moved, "" where Move did not refuse.
	Refused string
	// Done: no listed directory is left to move; the request and the
	// records are gone. Trim says how the data file system was trimmed
	// then, "" where an earlier Move had done it.
	Done bool
	Trim string
}

// moveCut, where set, is called before each step of a move, which stops
// at its error (a test's power cut).
var moveCut func(step string) error

func cut(step string) error {
	if moveCut == nil {
		return nil
	}
	return moveCut(step)
}

// room is the room left on path's file system for what a user writes
// (statfs's available blocks), FakeRoom's in its place.
var room = freeRoom

// FakeRoom has Move see f's room instead of the file system's, for tests;
// nil restores the file system's.
func FakeRoom(f func(path string) (int64, error)) {
	if f == nil {
		f = freeRoom
	}
	room = f
}

// ErrNoDiscard: the file system's storage takes no discard, or the file
// system no FITRIM (tmpfs).
var ErrNoDiscard = errors.New("datacrypt: the storage takes no discard")

// trim trims the free blocks of path's file system, giving the bytes it
// discarded; FakeTrim's in its place.
var trim = trimFS

// FakeTrim has Move call f instead of trimming the file system, for
// tests; nil restores the file system's.
func FakeTrim(f func(path string) (int64, error)) {
	if f == nil {
		f = trimFS
	}
	trim = f
}

// AtUnlockFile is where phone-datakeys leaves the board's crypt at a boot
// whose move left directories for the first unlock (MoveResult.AtUnlock),
// which the Shell then moves (MoveAtUnlock). Gone with the boot.
func AtUnlockFile(runDir string) string { return filepath.Join(runDir, "datakeys", "at-unlock") }

// SetAtUnlock leaves crypt in AtUnlockFile, or removes it where crypt is
// "".
func SetAtUnlock(runDir, crypt string) error {
	f := AtUnlockFile(runDir)
	if crypt == "" {
		return statefile.Remove(f)
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return err
	}
	return statefile.Write(f, []byte(crypt+"\n"), 0o644)
}

// AtUnlock: this boot's move left directories for the first unlock
// (AtUnlockFile), the owner's request is still there and no move of this
// boot refused since.
func AtUnlock(runDir, persist string) bool {
	_, err := os.Stat(AtUnlockFile(runDir))
	return runDir != "" && err == nil && MoveRequested(persist) && MoveRefused(persist, BootID()) == ""
}

// MoveAtUnlock moves what this boot's move left for the first unlock,
// once it has added the credential class's key: Move again, with the
// board's crypt from AtUnlockFile, nothing where AtUnlock is false. It
// moves only the credential class's directories: one of another class
// still to move, or a record naming one, is the next boot's, and an
// error.
func MoveAtUnlock(k Kernel, stateDir, persist, runDir string, dirs []Dir, keys map[string]Key) (MoveResult, error) {
	if !AtUnlock(runDir, persist) {
		return MoveResult{Waiting: map[string]string{}}, nil
	}
	raw, err := os.ReadFile(AtUnlockFile(runDir))
	if err != nil {
		return MoveResult{}, err
	}
	rec, _ := os.ReadFile(filepath.Join(persist, moveDir, recordFile))
	_, stopped, _ := strings.Cut(strings.TrimSpace(string(rec)), " ")
	for _, d := range dirs {
		if d.Class == None || d.Class == CE {
			continue
		}
		path := filepath.Join(stateDir, d.Path)
		left, err := Unmoved(k, path)
		if err != nil {
			return MoveResult{}, fmt.Errorf("%s: %w", d.Path, err)
		}
		if left || d.Path == stopped || HalfMoved(path) {
			return MoveResult{}, fmt.Errorf("%s, of the %s class, is still to move: the next boot's, not the first unlock's", d.Path, d.Class)
		}
	}
	return Move(k, stateDir, persist, dirs, strings.TrimSpace(string(raw)), keys)
}

// Move moves into its class each directory of dirs listed encrypted that
// is there under stateDir unencrypted with files in it (Unmoved): a new
// directory beside it (<name>.crypt-new) with its policy, what the old one
// holds copied into it (owner, mode, times, extended attributes; hard
// links within it kept as links; sockets left out, their programs make
// them anew), synced, the old one renamed aside (<name>.crypt-old), the
// new one into its place, the old one removed. Each step is recorded in
// the persistent area before it is taken, and a move a power cut stopped
// goes on from its record before any other. A directory whose class's key
// is not in the kernel (a credential class under the lock-screen PIN)
// waits. Nothing is moved where the file system has less room than the
// largest directory to move takes: Refused says so, as the persistent
// area's refused does. Once none is left to move, the data file system is
// trimmed (FITRIM, as fstrim does), for what the old directories held not
// to stay in its free blocks, and the request and the records go, the
// done note in their place.
func Move(k Kernel, stateDir, persist string, dirs []Dir, crypt string, keys map[string]Key) (MoveResult, error) {
	return MoveTelling(k, stateDir, persist, dirs, crypt, keys, nil)
}

// MoveTelling is Move telling tell how far it is (nil: no one): before
// each directory it moves and once it moved the last. A move a power cut
// stopped goes first, alone, the rest then counted with it.
func MoveTelling(k Kernel, stateDir, persist string, dirs []Dir, crypt string, keys map[string]Key, tell func(Progress)) (MoveResult, error) {
	r := MoveResult{Waiting: map[string]string{}}
	m := &mover{k: k, state: stateDir, persist: persist, crypt: crypt, keys: keys, tell: tell}
	if err := m.resume(dirs, &r); err != nil {
		return r, err
	}
	resumed := len(r.Moved)
	type move struct {
		d    Dir
		size int64
	}
	var todo []move
	var largest move
	for _, d := range dirs {
		if d.Class == None {
			continue
		}
		path := filepath.Join(stateDir, d.Path)
		switch left, err := Unmoved(k, path); {
		case err != nil:
			return r, fmt.Errorf("%s: %w", d.Path, err)
		case !left:
			continue
		}
		if why, unlock := m.keyMissing(d.Class); why != "" {
			r.Waiting[d.Path] = why
			if unlock {
				r.AtUnlock = append(r.AtUnlock, d.Path)
			}
			continue
		}
		size, err := treeSize(path)
		if err != nil {
			return r, err
		}
		todo = append(todo, move{d, size})
		if size > largest.size {
			largest = move{d, size}
		}
	}
	if len(todo) > 0 {
		free, err := room(stateDir)
		if err != nil {
			return r, fmt.Errorf("the room on the data partition: %w", err)
		}
		if free < largest.size {
			r.Refused = fmt.Sprintf("no room: %s, the largest directory to move, takes %d KiB and the data partition has %d KiB free",
				largest.d.Path, kib(largest.size), kib(free))
			for _, t := range todo {
				r.Waiting[t.d.Path] = "no room"
			}
			return r, m.refused("room", largest.size, free)
		}
	}
	for i, t := range todo {
		m.told(Progress{Moved: resumed + i, Of: resumed + len(todo), Now: t.d.Path})
		if err := m.record(stepCopy, t.d.Path); err != nil {
			return r, err
		}
		if err := m.from(stepCopy, t.d); err != nil {
			return r, fmt.Errorf("moving %s: %w", t.d.Path, err)
		}
		r.Moved = append(r.Moved, t.d.Path)
	}
	if n := len(r.Moved); n > 0 {
		m.told(Progress{Moved: n, Of: n})
	}
	if len(r.Waiting) > 0 {
		return r, nil
	}
	if err := m.done(&r); err != nil {
		return r, err
	}
	r.Done = true
	return r, nil
}

// done trims the data file system and leaves the done note saying so,
// then removes the rest: cut in between, the request is left for a boot
// that finds nothing to move and the note already there, which it leaves
// as it is.
func (m *mover) done(r *MoveResult) error {
	de := ""
	if key, ok := m.keys[DE]; ok && key.Err == nil {
		de = key.ID.String()
	}
	if n := note(m.persist, doneFile); n == nil || n["de"] != de {
		text := fmt.Sprintf("at=%d\n", time.Now().Unix())
		if de != "" {
			text += "de=" + de + "\n"
		}
		switch n, err := trim(m.state); {
		case err == nil:
			text += fmt.Sprintf("trimmed=%d\n", n)
			r.Trim = fmt.Sprintf("the data file system trimmed: %d KiB of free blocks discarded", kib(n))
		case errors.Is(err, ErrNoDiscard):
			text += "untrimmed=no discard\n"
			r.Trim = "the data file system not trimmed: its storage takes no discard; what the directories held before may remain in its free blocks until a factory reset"
		default:
			text += "untrimmed=" + strings.ReplaceAll(err.Error(), "\n", " ") + "\n"
			r.Trim = fmt.Sprintf("the data file system not trimmed: %v; what the directories held before may remain in its free blocks until a factory reset", err)
		}
		if err := os.MkdirAll(m.dir(), 0o700); err != nil {
			return err
		}
		if err := statefile.Write(filepath.Join(m.dir(), doneFile), []byte(text), 0o600); err != nil {
			return err
		}
	}
	left, err := os.ReadDir(m.dir())
	if err != nil {
		return err
	}
	for _, e := range left {
		if e.Name() != doneFile {
			if err := os.RemoveAll(filepath.Join(m.dir(), e.Name())); err != nil {
				return err
			}
		}
	}
	statefile.SyncDir(m.dir())
	return nil
}

func kib(n int64) int64 { return (n + 1023) / 1024 }

// Unmoved: path is a directory without a policy with files in it, which a
// requested move would move into its class.
func Unmoved(k Kernel, path string) (bool, error) {
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, err
	case !fi.IsDir():
		return false, nil
	}
	switch _, err := k.Policy(path); {
	case err == nil:
		return false, nil
	case !errors.Is(err, ErrNotEncrypted):
		return false, err
	}
	empty, err := isEmpty(path)
	return !empty, err
}

// treeSize is what copying path takes: each file's size in whole 4 KiB
// blocks (a sparse file's holes written out), a block for each directory
// and anything else.
func treeSize(path string) (int64, error) {
	var n int64
	err := filepath.WalkDir(path, func(_ string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		const block = 4096
		n += block
		if e.Type().IsRegular() {
			fi, err := e.Info()
			if err != nil {
				return err
			}
			n += (fi.Size() + block - 1) / block * block
		}
		return nil
	})
	return n, err
}

type mover struct {
	k       Kernel
	state   string
	persist string
	crypt   string
	keys    map[string]Key
	tell    func(Progress)
}

func (m *mover) told(p Progress) {
	if m.tell != nil {
		m.tell(p)
	}
}

// keyMissing is why class's key is not in the kernel, "" where it is;
// unlock: the credential class's key, which the first unlock adds.
func (m *mover) keyMissing(class string) (why string, unlock bool) {
	key, ok := m.keys[class]
	switch {
	case !ok:
		return "no " + class + " key", false
	case key.Err != nil:
		return "no " + class + " key: " + key.Err.Error(), false
	}
	switch st, err := m.k.KeyStatus(m.state, key.ID); {
	case err != nil:
		return "the " + class + " key: " + err.Error(), false
	case st != KeyPresent:
		return "the " + class + " key is not in the kernel", class == CE && st == KeyAbsent
	}
	return "", false
}

func (m *mover) dir() string { return filepath.Join(m.persist, moveDir) }

func (m *mover) record(step, path string) error {
	if err := cut("record " + step + " " + path); err != nil {
		return err
	}
	if err := os.MkdirAll(m.dir(), 0o700); err != nil {
		return err
	}
	return statefile.Write(filepath.Join(m.dir(), recordFile), []byte(step+" "+path+"\n"), 0o600)
}

func (m *mover) refused(why string, need, free int64) error {
	text := fmt.Sprintf("why=%s\nneed=%d\nfree=%d\nboot=%s\n", why, need, free, BootID())
	if err := os.MkdirAll(m.dir(), 0o700); err != nil {
		return err
	}
	return statefile.Write(filepath.Join(m.dir(), refusedFile), []byte(text), 0o600)
}

// bootID is the kernel's boot_id, which the notes name the boot by;
// FakeBootID's in its place.
var bootID = kernelBootID

func kernelBootID() string {
	id, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(id))
}

// BootID is this boot's, as the early boot writes it into the notes.
func BootID() string { return bootID() }

// FakeBootID has BootID be id instead of the kernel's, for tests; ""
// restores the kernel's.
func FakeBootID(id string) {
	if id == "" {
		bootID = kernelBootID
		return
	}
	bootID = func() string { return id }
}

// resume goes on with a move a power cut stopped: its record names a
// listed directory and the step it had reached. A copy whose class's key
// is not in the kernel is dropped (the new directory removed), for the
// directory to wait as any other.
func (m *mover) resume(dirs []Dir, r *MoveResult) error {
	raw, err := os.ReadFile(filepath.Join(m.dir(), recordFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	}
	step, path, _ := strings.Cut(strings.TrimSpace(string(raw)), " ")
	i := -1
	for j, d := range dirs {
		if d.Path == path && d.Class != None {
			i = j
		}
	}
	if i < 0 {
		return fmt.Errorf("a move's record names %q, which the list does not have encrypted: left as it is", path)
	}
	d := dirs[i]
	if why, _ := m.keyMissing(d.Class); step == stepCopy && why != "" {
		if err := os.RemoveAll(filepath.Join(m.state, d.Path) + newSuffix); err != nil {
			return err
		}
		return statefile.Remove(filepath.Join(m.dir(), recordFile))
	}
	m.told(Progress{Of: 1, Now: d.Path})
	if err := m.from(step, d); err != nil {
		return fmt.Errorf("going on with moving %s (%s): %w", d.Path, step, err)
	}
	r.Moved = append(r.Moved, d.Path)
	return nil
}

// from takes d's move from step on.
func (m *mover) from(step string, d Dir) error {
	path := filepath.Join(m.state, d.Path)
	next, old, parent := path+newSuffix, path+oldSuffix, filepath.Dir(path)
	switch step {
	case stepCopy:
		if err := os.RemoveAll(next); err != nil {
			return err
		}
		p, err := PolicyFor(m.crypt, m.keys[d.Class].ID)
		if err != nil {
			return err
		}
		if err := copyDir(m.k, path, next, p); err != nil {
			return err
		}
		if err := statefile.SyncTree(next); err != nil {
			return err
		}
		statefile.SyncDir(parent)
		if err := m.record(stepSwap, d.Path); err != nil {
			return err
		}
		fallthrough
	case stepSwap:
		if exists(next) {
			if exists(path) {
				if err := cut("rename " + path); err != nil {
					return err
				}
				if err := os.Rename(path, old); err != nil {
					return err
				}
			}
			if err := cut("rename " + next); err != nil {
				return err
			}
			if err := os.Rename(next, path); err != nil {
				return err
			}
			statefile.SyncDir(parent)
		}
		if err := m.record(stepRemove, d.Path); err != nil {
			return err
		}
		fallthrough
	case stepRemove:
		if err := cut("remove " + old); err != nil {
			return err
		}
		if err := os.RemoveAll(old); err != nil {
			return err
		}
		statefile.SyncDir(parent)
		return statefile.Remove(filepath.Join(m.dir(), recordFile))
	}
	return fmt.Errorf("a move's record with the step %q", step)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// copyDir makes dst, with the policy p, and copies src's tree into it;
// each directory's attributes are set once what it holds is copied.
func copyDir(k Kernel, src, dst string, p Policy) error {
	if err := os.Mkdir(dst, 0o700); err != nil {
		return err
	}
	if err := k.SetPolicy(dst, p); err != nil {
		return err
	}
	links := map[fileID]string{}
	type dir struct{ from, to string }
	var dirs []dir
	err := filepath.WalkDir(src, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		switch t := e.Type(); {
		case t.IsDir():
			if rel != "." {
				if err := os.Mkdir(to, 0o700); err != nil {
					return err
				}
			}
			dirs = append(dirs, dir{path, to})
			return nil
		case t&fs.ModeSocket != 0:
			return nil
		case t.IsRegular():
			id, n, err := identity(path)
			if err != nil {
				return err
			}
			if first, ok := links[id]; ok && n > 1 {
				if err := cut("link " + path); err != nil {
					return err
				}
				return os.Link(first, to)
			}
			links[id] = to
			if err := cut("copy " + path); err != nil {
				return err
			}
			if err := copyFile(path, to); err != nil {
				return err
			}
		case t&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if err := os.Symlink(target, to); err != nil {
				return err
			}
		default:
			if err := makeNode(path, to); err != nil {
				return err
			}
		}
		return copyAttrs(path, to)
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := copyAttrs(dirs[i].from, dirs[i].to); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}
