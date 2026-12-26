package datacrypt_test

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/datacrypt/datacrypttest"
)

const moveList = `
keystore  none  phone-keystored.service
shell     de    phone-display.service
media     ce    phone-media.service
../iwd    de    iwd.service
`

// oldPhone is a data partition made before its board encrypted the user
// data, its file system since given the features: the listed directories
// there unencrypted with the user's files in them.
type oldPhone struct {
	t       *testing.T
	k       *datacrypttest.Kernel
	root    string
	state   string
	persist string
	dirs    []datacrypt.Dir
	keys    map[string]datacrypt.Key
	xattr   bool
	// trims are the paths trimmed (FakeTrim), each answered trimErr or
	// 3 MiB discarded.
	trims   []string
	trimErr error
}

func newOldPhone(t *testing.T) *oldPhone {
	t.Helper()
	root := t.TempDir()
	p := &oldPhone{t: t, k: datacrypttest.New(), root: filepath.Join(root, "lib"),
		state: filepath.Join(root, "lib", "phone"), persist: filepath.Join(root, "slots")}
	dirs, err := datacrypt.ParseClasses(moveList)
	if err != nil {
		t.Fatal(err)
	}
	p.dirs = dirs
	datacrypt.FakeBootID("b1")
	datacrypt.FakeRoom(func(string) (int64, error) { return 1 << 40, nil })
	datacrypt.FakeTrim(func(path string) (int64, error) {
		p.trims = append(p.trims, path)
		return 3 << 20, p.trimErr
	})
	t.Cleanup(func() {
		datacrypt.FakeBootID("")
		datacrypt.FakeRoom(nil)
		datacrypt.FakeTrim(nil)
		datacrypt.SetMoveCut(nil)
	})
	p.fill()
	p.addKeys()
	return p
}

func (p *oldPhone) addKeys() {
	p.t.Helper()
	p.keys = map[string]datacrypt.Key{}
	for _, c := range []string{datacrypt.DE, datacrypt.CE} {
		id, err := p.k.AddKey(p.state, bytes.Repeat([]byte(c), 32))
		if err != nil {
			p.t.Fatal(err)
		}
		p.keys[c] = datacrypt.Key{ID: id}
	}
}

func (p *oldPhone) write(rel string, size int, mode os.FileMode) string {
	p.t.Helper()
	path := filepath.Join(p.state, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		p.t.Fatal(err)
	}
	data := make([]byte, size)
	rand.New(rand.NewSource(int64(len(rel)))).Read(data)
	if err := os.WriteFile(path, data, mode); err != nil {
		p.t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		p.t.Fatal(err)
	}
	return path
}

// fill writes what the phone held: files of each kind, links, modes,
// times and (where the file system takes them) extended attributes.
func (p *oldPhone) fill() {
	t := p.t
	t.Helper()
	p.write("keystore/keys.db", 300, 0o600)
	settings := p.write("shell/settings.json", 700, 0o600)
	p.write("shell/cache/thumb.png", 100<<10, 0o644)
	p.write("shell/bin/run.sh", 40, 0o755)
	p.write("media/photos/1.jpg", 300<<10, 0o640)
	p.write("../iwd/home.psk", 90, 0o600)
	for _, err := range []error{
		os.Symlink("settings.json", filepath.Join(p.state, "shell/link")),
		os.Symlink("/nowhere", filepath.Join(p.state, "shell/dangling")),
		os.Link(settings, filepath.Join(p.state, "shell/hard")),
		os.Link(settings, filepath.Join(p.state, "shell/cache/hard")),
		unix.Mkfifo(filepath.Join(p.state, "shell/fifo"), 0o620),
		os.MkdirAll(filepath.Join(p.state, "media/empty"), 0o700),
		os.MkdirAll(filepath.Join(p.state, "shell/shared"), 0o755),
		os.Chmod(filepath.Join(p.state, "shell/shared"), 0o770|fs.ModeSticky),
		os.Chmod(filepath.Join(p.state, "shell"), 0o750),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	err = unix.Bind(fd, &unix.SockaddrUnix{Name: filepath.Join(p.state, "shell/s.sock")})
	unix.Close(fd)
	if err != nil {
		t.Fatal(err)
	}
	p.xattr = unix.Setxattr(settings, "user.kario", []byte("shell"), 0) == nil &&
		unix.Setxattr(filepath.Join(p.state, "shell/cache"), "user.kario", []byte("cache"), 0) == nil
	var paths []string
	err = filepath.WalkDir(p.root, func(path string, _ fs.DirEntry, err error) error {
		paths = append(paths, path)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	when := time.Date(2025, 3, 1, 8, 0, 0, 0, time.UTC)
	for i, path := range slices.Backward(paths) {
		at := unix.NsecToTimespec(when.Add(time.Duration(i)*time.Minute + 123456789).UnixNano())
		if err := unix.UtimesNanoAt(unix.AT_FDCWD, path, []unix.Timespec{at, at}, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			t.Fatal(err)
		}
	}
}

func (p *oldPhone) move() (datacrypt.MoveResult, error) {
	return datacrypt.Move(p.k, p.state, p.persist, p.dirs, crypt, p.keys)
}

// entry is what a move keeps of a file.
type entry struct {
	Type     fs.FileMode
	Perm     uint32
	UID, GID uint32
	Mtime    unix.Timespec
	Data     string
	Xattrs   map[string]string
	SameAs   string
}

// snapshot is every file in the listed directories but sockets (a move
// leaves them out), by path.
func (p *oldPhone) snapshot() map[string]entry {
	t := p.t
	t.Helper()
	out := map[string]entry{}
	first := map[uint64]string{}
	for _, dir := range p.dirs {
		p.walk(filepath.Join(p.state, dir.Path), dir.Path, out, first)
	}
	return out
}

func (p *oldPhone) walk(root, name string, out map[string]entry, first map[uint64]string) {
	t := p.t
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSocket != 0 {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.Join(name, rel)
		var st unix.Stat_t
		if err := unix.Lstat(path, &st); err != nil {
			return err
		}
		e := entry{Type: d.Type(), Perm: st.Mode & 0o7777, UID: st.Uid, GID: st.Gid, Mtime: st.Mtim, Xattrs: map[string]string{}}
		switch {
		case d.Type().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			e.Data = string(data)
			if f, ok := first[st.Ino]; ok && st.Nlink > 1 {
				e.SameAs = f
			}
			first[st.Ino] = rel
		case d.Type()&fs.ModeSymlink != 0:
			e.Perm = 0
			if e.Data, err = os.Readlink(path); err != nil {
				return err
			}
		}
		buf := make([]byte, 4096)
		if n, err := unix.Llistxattr(path, buf); err == nil {
			for _, name := range strings.Split(string(buf[:n]), "\x00") {
				if name == "" {
					continue
				}
				val := make([]byte, 4096)
				m, err := unix.Lgetxattr(path, name, val)
				if err != nil {
					return err
				}
				e.Xattrs[name] = string(val[:m])
			}
		}
		out[rel] = e
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func sameTree(t *testing.T, want, got map[string]entry) {
	t.Helper()
	for path, w := range want {
		g, ok := got[path]
		switch {
		case !ok:
			t.Errorf("%s: gone", path)
		case !reflect.DeepEqual(w, g):
			w.Data, g.Data = fmt.Sprint(len(w.Data)), fmt.Sprint(len(g.Data))
			t.Errorf("%s:\n got %+v\nwant %+v", path, g, w)
		}
	}
	for path := range got {
		if _, ok := want[path]; !ok {
			t.Errorf("%s: left or made", path)
		}
	}
}

// doneNote is the done note's name=value lines.
func (p *oldPhone) doneNote() map[string]string {
	raw, _ := os.ReadFile(filepath.Join(p.persist, "datacrypt", "done"))
	n := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		k, v, _ := strings.Cut(line, "=")
		n[k] = v
	}
	return n
}

// moved checks each listed directory has its class's policy, the one not
// encrypted none, the data file system trimmed once, and nothing of the
// move is left in the persistent area but the done note, naming the
// device class's key and the trim.
func (p *oldPhone) moved() {
	t := p.t
	t.Helper()
	for _, d := range p.dirs {
		got, err := p.k.Policy(filepath.Join(p.state, d.Path))
		if d.Class == datacrypt.None {
			if !errors.Is(err, datacrypt.ErrNotEncrypted) {
				t.Errorf("%s: %v %v, want not encrypted", d.Path, got, err)
			}
			continue
		}
		want, _ := datacrypt.PolicyFor(crypt, p.keys[d.Class].ID)
		if err != nil || got != want {
			t.Errorf("%s: %v %v, want %v", d.Path, got, err, want)
		}
	}
	if left, err := os.ReadDir(filepath.Join(p.persist, "datacrypt")); err != nil || len(left) != 1 || left[0].Name() != "done" {
		t.Errorf("the persistent area's datacrypt/: %v %v, want the done note alone", left, err)
	}
	n := p.doneNote()
	if n["at"] == "" || n["de"] != p.keys[datacrypt.DE].ID.String() || (n["trimmed"] == "") == (n["untrimmed"] == "") || len(n) != 3 {
		t.Errorf("the done note: %q", n)
	}
	if !slices.Equal(p.trims, []string{p.state}) {
		t.Errorf("trimmed %q, want the data file system once", p.trims)
	}
	for _, dir := range []string{p.root, p.state} {
		for _, suffix := range []string{".crypt-new", ".crypt-old"} {
			if left, _ := filepath.Glob(filepath.Join(dir, "*"+suffix)); len(left) > 0 {
				t.Errorf("left: %q", left)
			}
		}
	}
	if r := datacrypt.Apply(p.k, p.state, p.dirs, crypt, p.keys); !r.OK() || len(r.Held) > 0 {
		t.Errorf("after the move: %+v", r)
	}
}

func TestMoveIntoTheirClasses(t *testing.T) {
	p := newOldPhone(t)
	before := p.snapshot()
	if !p.xattr {
		t.Log("the file system takes no user extended attributes: those not checked")
	}
	if err := datacrypt.RequestMove(p.persist); err != nil {
		t.Fatal(err)
	}
	r, err := p.move()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"shell", "media", "../iwd"}; !slices.Equal(r.Moved, want) || len(r.Waiting) > 0 || r.Refused != "" || !r.Done {
		t.Fatalf("%+v, want %v moved and done", r, want)
	}
	sameTree(t, before, p.snapshot())
	if _, err := os.Lstat(filepath.Join(p.state, "shell/s.sock")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the socket: %v, want left out", err)
	}
	p.moved()
	r, err = p.move()
	if err != nil || len(r.Moved) > 0 || !r.Done || r.Trim != "" || len(p.trims) != 1 {
		t.Errorf("again: %+v %v %q, want nothing moved nor trimmed", r, err, p.trims)
	}
}

// The data file system is trimmed once the last directory is moved, not
// while one waits for its key nor at a Move after; the done note and
// ReadMove say so. Where the storage takes no discard the note says why
// and the move is done all the same.
func TestMoveTrimsAfterTheLast(t *testing.T) {
	p := newOldPhone(t)
	if err := datacrypt.RequestMove(p.persist); err != nil {
		t.Fatal(err)
	}
	if err := p.k.RemoveKey(p.state, p.keys[datacrypt.CE].ID); err != nil {
		t.Fatal(err)
	}
	r, err := p.move()
	if err != nil || r.Done || r.Trim != "" || len(p.trims) > 0 {
		t.Fatalf("media waiting: %+v %v, trimmed %q", r, err, p.trims)
	}
	p.addKeys()
	r, err = p.move()
	if err != nil || !r.Done || !slices.Equal(r.Moved, []string{"media"}) {
		t.Fatalf("with the key: %+v %v", r, err)
	}
	if want := "the data file system trimmed: 3072 KiB of free blocks discarded"; r.Trim != want {
		t.Errorf("trim: %q, want %q", r.Trim, want)
	}
	if got := p.doneNote()["trimmed"]; got != "3145728" {
		t.Errorf("the done note's trimmed: %q", got)
	}
	p.moved()
	for range 2 {
		if r, err := p.move(); err != nil || !r.Done || r.Trim != "" {
			t.Errorf("again: %+v %v", r, err)
		}
	}
	if !slices.Equal(p.trims, []string{p.state}) {
		t.Errorf("trimmed %q, want once", p.trims)
	}
	s, err := datacrypt.ReadMove(p.k, p.state, p.persist, p.dirs)
	if err != nil || s.Done.IsZero() || !s.Trimmed {
		t.Errorf("ReadMove: %+v %v, want done and trimmed", s, err)
	}

	q := newOldPhone(t)
	q.trimErr = fmt.Errorf("trimming %s: %w", q.state, datacrypt.ErrNoDiscard)
	if err := datacrypt.RequestMove(q.persist); err != nil {
		t.Fatal(err)
	}
	r, err = q.move()
	if err != nil || !r.Done || !strings.Contains(r.Trim, "not trimmed: its storage takes no discard") || !strings.Contains(r.Trim, "until a factory reset") {
		t.Fatalf("no discard: %+v %v", r, err)
	}
	if got := q.doneNote()["untrimmed"]; got != "no discard" {
		t.Errorf("the done note's untrimmed: %q", got)
	}
	q.moved()
	s, err = datacrypt.ReadMove(q.k, q.state, q.persist, q.dirs)
	if err != nil || s.Done.IsZero() || s.Trimmed {
		t.Errorf("ReadMove: %+v %v, want done, not trimmed", s, err)
	}
}

// unlockList is a phone's list in short: a device class's directory the
// boot moves, two of the credential class's the first unlock does.
const unlockList = `
keystore  none  phone-keystored.service
shell     de    phone-display.service
apps      ce    phone-display.service phone-chatsrv.service
media     ce    phone-display.service phone-media.service
`

// unlockPhone is an oldPhone with unlockList whose credential class's key
// is under the lock-screen PIN: its boot's move leaves the credential
// class's directories for the first unlock, as phone-datakeys says in
// the run directory.
func unlockPhone(t *testing.T) (*oldPhone, string) {
	t.Helper()
	p := newOldPhone(t)
	dirs, err := datacrypt.ParseClasses(unlockList)
	if err != nil {
		t.Fatal(err)
	}
	p.dirs = dirs
	p.write("apps/com.example.notes/notes.json", 2<<10, 0o600)
	p.write("media/photos/2.jpg", 40<<10, 0o640)
	if err := datacrypt.RequestMove(p.persist); err != nil {
		t.Fatal(err)
	}
	if err := p.k.RemoveKey(p.state, p.keys[datacrypt.CE].ID); err != nil {
		t.Fatal(err)
	}
	r, err := p.move()
	if err != nil || !slices.Equal(r.Moved, []string{"shell"}) || !slices.Equal(r.AtUnlock, []string{"apps", "media"}) || r.Done {
		t.Fatalf("the boot's move: %+v %v, want apps and media left for the first unlock", r, err)
	}
	run := filepath.Join(p.root, "run")
	if err := datacrypt.SetAtUnlock(run, crypt); err != nil {
		t.Fatal(err)
	}
	return p, run
}

func (p *oldPhone) unlock() {
	p.t.Helper()
	if _, err := p.k.AddKey(p.state, bytes.Repeat([]byte(datacrypt.CE), 32)); err != nil {
		p.t.Fatal(err)
	}
}

// What the boot left waiting for the credential class's key moves once the
// first unlock adds it, with the board's crypt the boot left: then the
// data file system is trimmed, once; nothing before the key is there.
func TestMoveAtUnlock(t *testing.T) {
	p, run := unlockPhone(t)
	before := p.snapshot()
	if !datacrypt.AtUnlock(run, p.persist) {
		t.Fatal("AtUnlock: false after the boot's move")
	}
	r, err := datacrypt.MoveAtUnlock(p.k, p.state, p.persist, run, p.dirs, p.keys)
	if err != nil || len(r.Moved) > 0 || r.Done || len(p.trims) > 0 {
		t.Fatalf("before the key: %+v %v", r, err)
	}
	p.unlock()
	r, err = datacrypt.MoveAtUnlock(p.k, p.state, p.persist, run, p.dirs, p.keys)
	if err != nil || !slices.Equal(r.Moved, []string{"apps", "media"}) || !r.Done || r.Trim == "" {
		t.Fatalf("after the unlock: %+v %v", r, err)
	}
	sameTree(t, before, p.snapshot())
	p.moved()
	if datacrypt.AtUnlock(run, p.persist) {
		t.Error("AtUnlock: true with the request gone")
	}
	if r, err := datacrypt.MoveAtUnlock(p.k, p.state, p.persist, run, p.dirs, p.keys); err != nil || len(r.Moved) > 0 || r.Done {
		t.Errorf("again: %+v %v, want nothing", r, err)
	}

	q, run := unlockPhone(t)
	if err := datacrypt.SetAtUnlock(run, ""); err != nil {
		t.Fatal(err)
	}
	q.unlock()
	if datacrypt.AtUnlock(run, q.persist) {
		t.Error("AtUnlock: true without the boot's note")
	}
	if r, err := datacrypt.MoveAtUnlock(q.k, q.state, q.persist, run, q.dirs, q.keys); err != nil || len(r.Moved) > 0 {
		t.Errorf("without the boot's note: %+v %v, want nothing moved", r, err)
	}
}

// The first unlock moves only the credential class's directories: one of
// another class still to move is the next boot's, and nothing moves.
func TestMoveAtUnlockLeavesTheDeviceClass(t *testing.T) {
	p, run := unlockPhone(t)
	if err := os.Rename(filepath.Join(p.state, "shell"), filepath.Join(p.state, "shell.crypt-old")); err != nil {
		t.Fatal(err)
	}
	p.unlock()
	r, err := datacrypt.MoveAtUnlock(p.k, p.state, p.persist, run, p.dirs, p.keys)
	if err == nil || !strings.Contains(err.Error(), "shell, of the de class, is still to move") || len(r.Moved) > 0 {
		t.Errorf("%+v %v, want refused", r, err)
	}
	for _, d := range []string{"apps", "media"} {
		if _, err := p.k.Policy(filepath.Join(p.state, d)); !errors.Is(err, datacrypt.ErrNotEncrypted) {
			t.Errorf("%s: %v, want not moved", d, err)
		}
	}
}

// Cut at each step of the move the first unlock makes, the next boot
// leaves the credential class's directories for the next first unlock
// again (a copy dropped, the key not in the kernel; a rename or removal
// gone on with), which goes on: all moved, holding what they held,
// trimmed once.
func TestMoveAtUnlockGoesOnAfterAPowerCut(t *testing.T) {
	var steps []string
	p, run := unlockPhone(t)
	p.unlock()
	datacrypt.SetMoveCut(func(step string) error {
		steps = append(steps, step)
		return nil
	})
	if r, err := datacrypt.MoveAtUnlock(p.k, p.state, p.persist, run, p.dirs, p.keys); err != nil || !r.Done {
		t.Fatalf("%+v %v", r, err)
	}
	datacrypt.SetMoveCut(nil)
	power := errors.New("power cut")
	for i, step := range steps {
		f := strings.Fields(step)
		t.Run(fmt.Sprintf("%02d %s %s", i, strings.Join(f[:len(f)-1], " "), filepath.Base(f[len(f)-1])), func(t *testing.T) {
			p, run := unlockPhone(t)
			before := p.snapshot()
			p.unlock()
			n := 0
			datacrypt.SetMoveCut(func(string) error {
				if n == i {
					return power
				}
				n++
				return nil
			})
			if _, err := datacrypt.MoveAtUnlock(p.k, p.state, p.persist, run, p.dirs, p.keys); !errors.Is(err, power) {
				t.Fatalf("%v, want the cut", err)
			}
			datacrypt.SetMoveCut(nil)
			p.k.Boot()
			p.addKeys()
			if err := p.k.RemoveKey(p.state, p.keys[datacrypt.CE].ID); err != nil {
				t.Fatal(err)
			}
			r, err := p.move()
			if err != nil || !r.Done && len(r.AtUnlock) == 0 {
				t.Fatalf("the next boot: %+v %v", r, err)
			}
			if !r.Done {
				if err := datacrypt.SetAtUnlock(run, crypt); err != nil {
					t.Fatal(err)
				}
				if a := datacrypt.ApplyWhileMoving(p.k, p.state, p.dirs, crypt, p.keys); !a.OK() {
					t.Errorf("the next boot: %+v", a)
				}
				p.unlock()
				r, err = datacrypt.MoveAtUnlock(p.k, p.state, p.persist, run, p.dirs, p.keys)
				if err != nil || !r.Done {
					t.Fatalf("its first unlock: %+v %v", r, err)
				}
			}
			sameTree(t, before, p.snapshot())
			p.moved()
		})
	}
}

// Cut at each step of a move (before each record, file copied, rename and
// removal), the next boot (the keys added again) goes on: the directories
// in their classes holding what they held, nothing left under the names
// of the move's new and old directories.
func TestMoveGoesOnAfterAPowerCut(t *testing.T) {
	var steps []string
	p := newOldPhone(t)
	if err := datacrypt.RequestMove(p.persist); err != nil {
		t.Fatal(err)
	}
	datacrypt.SetMoveCut(func(step string) error {
		steps = append(steps, step)
		return nil
	})
	if _, err := p.move(); err != nil {
		t.Fatal(err)
	}
	datacrypt.SetMoveCut(nil)
	for _, kind := range []string{"record copy", "copy", "link", "record swap", "rename", "record remove", "remove"} {
		if !slices.ContainsFunc(steps, func(s string) bool { return strings.HasPrefix(s, kind+" ") }) {
			t.Errorf("no step %q in %q", kind, steps)
		}
	}
	power := errors.New("power cut")
	for i, step := range steps {
		f := strings.Fields(step)
		t.Run(fmt.Sprintf("%02d %s %s", i, strings.Join(f[:len(f)-1], " "), filepath.Base(f[len(f)-1])), func(t *testing.T) {
			p := newOldPhone(t)
			before := p.snapshot()
			if err := datacrypt.RequestMove(p.persist); err != nil {
				t.Fatal(err)
			}
			n := 0
			datacrypt.SetMoveCut(func(string) error {
				if n == i {
					return power
				}
				n++
				return nil
			})
			if _, err := p.move(); !errors.Is(err, power) {
				t.Fatalf("%v, want the cut", err)
			}
			datacrypt.SetMoveCut(nil)
			r := datacrypt.ApplyWhileMoving(p.k, p.state, p.dirs, crypt, p.keys)
			for _, d := range r.Dirs {
				if d.Made {
					t.Errorf("%s made while its move stopped", d.Path)
				}
			}
			p.k.Boot()
			p.addKeys()
			res, err := p.move()
			if err != nil || !res.Done {
				t.Fatalf("going on: %+v %v", res, err)
			}
			sameTree(t, before, p.snapshot())
			p.moved()
		})
	}
}

func TestMoveRefusesWithoutRoomForTheLargestDirectory(t *testing.T) {
	p := newOldPhone(t)
	before := p.snapshot()
	if err := datacrypt.RequestMove(p.persist); err != nil {
		t.Fatal(err)
	}
	datacrypt.FakeRoom(func(string) (int64, error) { return 200 << 10, nil })
	r, err := p.move()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(r.Refused, "no room: media, the largest directory to move, takes ") || !strings.HasSuffix(r.Refused, " KiB and the data partition has 200 KiB free") {
		t.Errorf("refused: %q", r.Refused)
	}
	want := map[string]string{"shell": "no room", "media": "no room", "../iwd": "no room"}
	if len(r.Moved) > 0 || !reflect.DeepEqual(r.Waiting, want) || r.Done {
		t.Errorf("%+v, want nothing moved", r)
	}
	sameTree(t, before, p.snapshot())
	if got := datacrypt.MoveRefused(p.persist, "b1"); got != "room" {
		t.Errorf("refused note: %q, want room", got)
	}
	note, _ := os.ReadFile(filepath.Join(p.persist, "datacrypt", "refused"))
	if !strings.HasPrefix(string(note), "why=room\nneed=") || !strings.Contains(string(note), "\nfree=204800\nboot=b1\n") {
		t.Errorf("refused note:\n%s", note)
	}
	if !datacrypt.MoveRequested(p.persist) {
		t.Error("the request gone")
	}
	if r := datacrypt.ApplyWhileMoving(p.k, p.state, p.dirs, crypt, p.keys); len(r.Held) > 0 || !r.OK() {
		t.Errorf("while refused: %+v, want waiting, nothing held", r)
	}
	datacrypt.FakeRoom(func(string) (int64, error) { return 1 << 40, nil })
	if r, err := p.move(); err != nil || !r.Done {
		t.Fatalf("with room: %+v %v", r, err)
	}
	sameTree(t, before, p.snapshot())
	p.moved()
}

// A credential class's key under the lock-screen PIN is not in the kernel
// at boot: its directories wait, unencrypted and holding back nothing, the
// request kept; with the key there they move.
func TestMoveWaitsForAKeyNotInTheKernel(t *testing.T) {
	p := newOldPhone(t)
	before := p.snapshot()
	if err := datacrypt.RequestMove(p.persist); err != nil {
		t.Fatal(err)
	}
	if err := p.k.RemoveKey(p.state, p.keys[datacrypt.CE].ID); err != nil {
		t.Fatal(err)
	}
	r, err := p.move()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"media": "the ce key is not in the kernel"}
	if !slices.Equal(r.Moved, []string{"shell", "../iwd"}) || !reflect.DeepEqual(r.Waiting, want) || r.Done {
		t.Errorf("%+v, want media waiting", r)
	}
	if !datacrypt.MoveRequested(p.persist) {
		t.Error("the request gone")
	}
	if _, err := p.k.Policy(filepath.Join(p.state, "media")); !errors.Is(err, datacrypt.ErrNotEncrypted) {
		t.Errorf("media: %v, want not encrypted", err)
	}
	a := datacrypt.ApplyWhileMoving(p.k, p.state, p.dirs, crypt, p.keys)
	if len(a.Held) > 0 || !a.OK() || !a.Dirs[2].Waiting {
		t.Errorf("while waiting: %+v, want media waiting, nothing held", a)
	}
	if a := datacrypt.Apply(p.k, p.state, p.dirs, crypt, p.keys); a.Held["phone-media.service"] == "" {
		t.Errorf("Apply: %+v, want media's unit held", a)
	}
	p.addKeys()
	r, err = p.move()
	if err != nil || !slices.Equal(r.Moved, []string{"media"}) || !r.Done {
		t.Fatalf("with the key: %+v %v", r, err)
	}
	sameTree(t, before, p.snapshot())
	p.moved()
}

// A copy a power cut stopped whose key is not in the kernel at the next
// boot is dropped, its directory waiting as any other.
func TestMoveDropsACopyWhoseKeyIsGone(t *testing.T) {
	p := newOldPhone(t)
	before := p.snapshot()
	if err := datacrypt.RequestMove(p.persist); err != nil {
		t.Fatal(err)
	}
	power := errors.New("power cut")
	datacrypt.SetMoveCut(func(step string) error {
		if strings.HasPrefix(step, "copy ") && strings.HasSuffix(step, "1.jpg") {
			return power
		}
		return nil
	})
	if _, err := p.move(); !errors.Is(err, power) {
		t.Fatalf("%v, want the cut", err)
	}
	datacrypt.SetMoveCut(nil)
	p.k.Boot()
	p.addKeys()
	if err := p.k.RemoveKey(p.state, p.keys[datacrypt.CE].ID); err != nil {
		t.Fatal(err)
	}
	r, err := p.move()
	if err != nil || !slices.Equal(r.Moved, []string{"../iwd"}) || r.Waiting["media"] == "" || r.Done {
		t.Fatalf("%+v %v, want media waiting", r, err)
	}
	for _, left := range []string{"media.crypt-new", "datacrypt/move"} {
		dir := p.state
		if left == "datacrypt/move" {
			dir = p.persist
		}
		if _, err := os.Lstat(filepath.Join(dir, left)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v, want gone", left, err)
		}
	}
	p.addKeys()
	if r, err := p.move(); err != nil || !r.Done {
		t.Fatalf("with the key: %+v %v", r, err)
	}
	sameTree(t, before, p.snapshot())
	p.moved()
}

// A directory missing beside its move's new or old one is not made anew
// (that would stop the move): its units are held until the next boot goes
// on with the move.
func TestApplyWhileMovingLeavesAHalfMovedDirectory(t *testing.T) {
	p := newOldPhone(t)
	if err := os.Rename(filepath.Join(p.state, "shell"), filepath.Join(p.state, "shell.crypt-new")); err != nil {
		t.Fatal(err)
	}
	r := datacrypt.ApplyWhileMoving(p.k, p.state, p.dirs, crypt, p.keys)
	if r.Held["phone-display.service"] == "" || !strings.Contains(r.Dirs[1].Problem, "between its two renames") {
		t.Errorf("%+v, want shell's unit held", r)
	}
	if _, err := os.Lstat(filepath.Join(p.state, "shell")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("shell: %v, want not made", err)
	}
	if r.Held["phone-media.service"] != "" || !r.Dirs[2].Waiting {
		t.Errorf("%+v, want media waiting", r)
	}
}

func TestMoveRecordNamingAnUnlistedDirectory(t *testing.T) {
	p := newOldPhone(t)
	before := p.snapshot()
	if err := datacrypt.RequestMove(p.persist); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.persist, "datacrypt", "move"), []byte("swap keystore\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.move(); err == nil || !strings.Contains(err.Error(), "left as it is") {
		t.Errorf("%v, want the record refused", err)
	}
	sameTree(t, before, p.snapshot())
}

func TestMoveNotes(t *testing.T) {
	persist := t.TempDir()
	if datacrypt.MoveRequested(persist) || datacrypt.MoveRequested("") {
		t.Error("requested before any request")
	}
	if err := datacrypt.RequestMove(persist); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(persist, "datacrypt", "request"))
	if !datacrypt.MoveRequested(persist) || !strings.HasPrefix(string(raw), "kario-datacrypt/1 ") {
		t.Errorf("request: %q", raw)
	}
	notes := map[string]string{"allowed": "boot=b1\n", "refused": "why=trial\nboot=b1\n"}
	for name, text := range notes {
		if err := os.WriteFile(filepath.Join(persist, "datacrypt", name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if !datacrypt.MoveAllowed(persist, "b1") || datacrypt.MoveAllowed(persist, "b2") || datacrypt.MoveAllowed(persist, "") {
		t.Error("allowed: only b1")
	}
	if datacrypt.MoveRefused(persist, "b1") != "trial" || datacrypt.MoveRefused(persist, "b2") != "" {
		t.Error("refused: trial at b1 only")
	}
}

// ReadMove says where the move stands at each step: a file system not
// given the features yet, the request, this boot's refusal (another
// boot's not), the directories left, a move a record says stopped, and
// the move done until a factory reset's keys take over.
func TestReadMove(t *testing.T) {
	p := newOldPhone(t)
	read := func() datacrypt.MoveState {
		t.Helper()
		s, err := datacrypt.ReadMove(p.k, p.state, p.persist, p.dirs)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	note := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(p.persist, "datacrypt", name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p.k.Unsupported = true
	if s := read(); !reflect.DeepEqual(s, datacrypt.MoveState{Plain: true}) {
		t.Errorf("before the request: %+v, want plain", s)
	}
	asked := time.Now().Truncate(time.Second)
	if err := datacrypt.RequestMove(p.persist); err != nil {
		t.Fatal(err)
	}
	if s := read(); !s.Plain || !s.Requested || s.At.Before(asked) || s.Refused != "" || s.Allowed || len(s.Left) > 0 {
		t.Errorf("requested: %+v", s)
	}
	note("refused", "why=other\nboot=b0\n")
	if s := read(); s.Refused != "" {
		t.Errorf("another boot's refusal: %+v", s)
	}
	for _, why := range []string{"trial", "other", "tune2fs"} {
		note("refused", "why="+why+"\nboot=b1\n")
		if s := read(); s.Refused != why || !s.Plain {
			t.Errorf("refused, %s: %+v", why, s)
		}
	}
	p.k.Unsupported = false
	note("refused", "why=room\nneed=1048576\nfree=204800\nboot=b1\n")
	if s := read(); s.Plain || s.Refused != "room" || s.Need != 1<<20 || s.Free != 200<<10 || !slices.Equal(s.Left, []string{"shell", "media", "../iwd"}) {
		t.Errorf("refused, room: %+v", s)
	}
	os.Remove(filepath.Join(p.persist, "datacrypt", "refused"))
	note("allowed", "boot=b1\n")
	if err := p.k.RemoveKey(p.state, p.keys[datacrypt.CE].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := p.move(); err != nil {
		t.Fatal(err)
	}
	note("move", "copy media\n")
	if s := read(); !s.Requested || !s.Allowed || s.Refused != "" || !slices.Equal(s.Left, []string{"media"}) || s.Stopped != "media" || !s.Done.IsZero() {
		t.Errorf("moving: %+v", s)
	}
	os.Remove(filepath.Join(p.persist, "datacrypt", "move"))
	p.addKeys()
	if r, err := p.move(); err != nil || !r.Done {
		t.Fatalf("%+v %v", r, err)
	}
	if s := read(); s.Requested || s.Allowed || len(s.Left) > 0 || s.Done.Before(asked) {
		t.Errorf("done: %+v", s)
	}
	for _, d := range p.dirs {
		if err := os.RemoveAll(filepath.Join(p.state, d.Path)); err != nil {
			t.Fatal(err)
		}
	}
	p.k.Boot()
	keys := map[string]datacrypt.Key{}
	for _, c := range []string{datacrypt.DE, datacrypt.CE} {
		id, err := p.k.AddKey(p.state, []byte("after the reset: "+c))
		if err != nil {
			t.Fatal(err)
		}
		keys[c] = datacrypt.Key{ID: id}
	}
	if r := datacrypt.Apply(p.k, p.state, p.dirs, crypt, keys); !r.OK() {
		t.Fatalf("after the reset: %+v", r)
	}
	if s := read(); !reflect.DeepEqual(s, datacrypt.MoveState{}) {
		t.Errorf("after a factory reset: %+v, want nothing", s)
	}
}
