package keystore

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/datacrypt/datacrypttest"
)

const layoutApp = "com.example.pay"

// classOf is where 43-phone-partitions.md §11.3 keeps each of the
// keystore's files and directories of a class: de/ or ce/.
var classOf = map[string]string{
	"lock.json": "de", "lock.tries": "de", "parent.json": "de", "parent.tries": "de", "counters.json": "de",
	"pin.json": "ce", "pin.tries": "ce", "fingerprints.json": "ce", "push": "ce", "apps": "ce",
}

// classDirs makes dir's keystore/de and keystore/ce as phone-datakeys does
// on a board whose data is encrypted, with a fake kernel in the real one's
// place.
func classDirs(t *testing.T, dir string) *datacrypttest.Kernel {
	t.Helper()
	k := datacrypttest.New()
	old := dataKernel
	dataKernel = k
	t.Cleanup(func() { dataKernel = old })
	for _, c := range []string{"de", "ce"} {
		if err := os.MkdirAll(filepath.Join(dir, "keystore", c), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return k
}

// lockClass gives dir's class directory a policy whose key is not in k.
func lockClass(t *testing.T, k *datacrypttest.Kernel, dir, class string) {
	t.Helper()
	p, err := datacrypt.PolicyFor("iv_ino_lblk_64", datacrypt.KeyIdentifier([]byte("the "+class+" key")))
	if err != nil {
		t.Fatal(err)
	}
	k.Encrypt(filepath.Join(dir, "keystore", class), p)
}

// filled is what fill left in a store.
type filled struct{ appPub, pushPub, sealed string }

// fill gives the store of dir something of each class: the three PINs,
// two wrong lock-screen PINs, a finger, an app's key and sealed data, its
// push key, a counter.
func fill(t *testing.T, dir string) filled {
	t.Helper()
	ls := openLock(t, dir)
	defer ls.CancelSensor()
	for _, set := range []func() (PINResult, error){
		func() (PINResult, error) { return ls.SetLockPIN("", "2468") },
		func() (PINResult, error) { return ls.SetParentPIN("", "1357") },
		func() (PINResult, error) { return ls.SetPayPIN(DefaultPIN, "135790") },
	} {
		if r, err := set(); err != nil || !r.OK {
			t.Fatalf("%+v %v", r, err)
		}
	}
	ls.enrol(t, "2468", "thumb", "Thumb")
	ls.VerifyLockPIN("0000", 0)
	ls.VerifyLockPIN("0000", 0)
	var f filled
	p, err := ls.Sign(layoutApp, "codes", "", "payload")
	if err != nil {
		t.Fatal(err)
	}
	f.appPub = p.AppPub
	if f.pushPub, err = ls.PushKey(layoutApp); err != nil {
		t.Fatal(err)
	}
	if f.sealed, err = ls.Seal(layoutApp, "notes", []byte("kept")); err != nil {
		t.Fatal(err)
	}
	if _, err := ls.Counter("boot", true); err != nil {
		t.Fatal(err)
	}
	return f
}

// check opens the store of dir and finds in it what fill left, writing
// nothing.
func (f filled) check(t *testing.T, dir string) *lockStore {
	t.Helper()
	ls := openLock(t, dir)
	t.Cleanup(ls.CancelSensor)
	if st := ls.LockStatus(); st.Failures != 2 {
		t.Errorf("the lock: %+v", st)
	}
	f.checkIn(t, ls)
	return ls
}

// checkIn finds in ls's store what fill left, but the wrong PINs.
func (f filled) checkIn(t *testing.T, ls *lockStore) {
	t.Helper()
	if st := ls.LockStatus(); !st.PIN || len(st.Fingers) != 1 || st.Damaged || st.CredentialLocked {
		t.Errorf("the lock: %+v", st)
	}
	if st := ls.ParentStatus(); !st.PIN || st.Damaged {
		t.Errorf("the parental PIN: %+v", st)
	}
	if st := ls.PayStatus(); st.Default || st.Damaged {
		t.Errorf("the payment PIN: %+v", st)
	}
	if p, err := ls.Sign(layoutApp, "codes", "", "payload"); err != nil || p.AppPub != f.appPub {
		t.Errorf("the app key: %v", err)
	}
	if pub, err := ls.PushKey(layoutApp); err != nil || pub != f.pushPub {
		t.Errorf("the push key: %v", err)
	}
	if got, err := ls.Unseal(layoutApp, "notes", f.sealed); err != nil || string(got) != "kept" {
		t.Errorf("the sealed data: %q %v", got, err)
	}
	if n, err := ls.Counter("boot", false); err != nil || n != 1 {
		t.Errorf("the counter: %d %v", n, err)
	}
}

// tree is every file under dir by its path from dir: its mode and content.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		fi, err := e.Info()
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(path)
		files[filepath.ToSlash(rel)] = fi.Mode().String() + " " + string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// inClasses is files (tree's, of the keystore directory) where the class
// directories keep them.
func inClasses(files map[string]string) map[string]string {
	moved := map[string]string{}
	for rel, f := range files {
		first, _, _ := strings.Cut(rel, "/")
		if c, ok := classOf[strings.TrimSuffix(first, ".bak")]; ok {
			rel = c + "/" + rel
		}
		moved[rel] = f
	}
	return moved
}

func sameTree(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	if maps.Equal(got, want) {
		return
	}
	for _, rel := range slices.Sorted(maps.Keys(want)) {
		if g, ok := got[rel]; !ok {
			t.Errorf("%s: no %s", what, rel)
		} else if g != want[rel] {
			t.Errorf("%s: %s is %.40q, want %.40q", what, rel, g, want[rel])
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(got)) {
		if _, ok := want[rel]; !ok {
			t.Errorf("%s: %s, not wanted", what, rel)
		}
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		fi, err := e.Info()
		if err != nil {
			return err
		}
		if e.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), fi.Mode().Perm())
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), raw, fi.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A phone whose board does not encrypt its data has no class directories:
// the store makes none, moves nothing and keeps every file where the
// system in the other slot, of the last release, reads it.
func TestOldLayoutKept(t *testing.T) {
	dir := t.TempDir()
	f := fill(t, dir)
	ks := filepath.Join(dir, "keystore")
	before := tree(t, ks)
	for _, rel := range []string{"lock.json", "lock.json.bak", "lock.tries", "parent.json", "parent.json.bak", "parent.tries", "counters.json", "counters.json.bak",
		"pin.json", "pin.json.bak", "pin.tries", "fingerprints.json", "push/" + layoutApp + ".key", "apps/" + layoutApp + "/codes.json",
		"apps/" + layoutApp + "/" + sealKeyName, "device.key", "data.salt"} {
		if _, ok := before[rel]; !ok {
			t.Errorf("no keystore/%s", rel)
		}
	}
	ls := f.check(t, dir)
	if len(ls.Moved()) != 0 {
		t.Errorf("moved %q", ls.Moved())
	}
	sameTree(t, "reopened", tree(t, ks), before)
	for _, c := range []string{"de", "ce"} {
		if _, err := os.Lstat(filepath.Join(ks, c)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("keystore/%s made: %v", c, err)
		}
	}
	if LockPath(dir) != filepath.Join(ks, "lock.json") || PayPath(dir) != filepath.Join(ks, "pin.json") {
		t.Errorf("the PINs' files: %s, %s", LockPath(dir), PayPath(dir))
	}
}

// A store whose class directories hold its files reads them there and
// writes there, the top untouched: the layout a phone with encrypted data
// has, and the one a later release may write on every phone, which this
// one then reads after a fall back to it (§11.6 rule 1).
func TestClassDirectoriesRead(t *testing.T) {
	dir := t.TempDir()
	f := fill(t, dir)
	ks := filepath.Join(dir, "keystore")
	classDirs(t, dir)
	for name, c := range classOf {
		for _, sfx := range []string{"", ".bak"} {
			if err := os.Rename(filepath.Join(ks, name+sfx), filepath.Join(ks, c, name+sfx)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
		}
	}
	before := tree(t, ks)
	ls := f.check(t, dir)
	if len(ls.Moved()) != 0 {
		t.Errorf("moved %q", ls.Moved())
	}
	sameTree(t, "reopened", tree(t, ks), before)

	ls.pass(time.Hour)
	if r, err := ls.SetLockPIN("2468", "1111"); err != nil || !r.OK {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := ls.Sign("com.example.other", "k", "", "x"); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"de/lock.json", "de/lock.json.bak", "ce/apps/com.example.other/k.json"} {
		if _, err := os.Stat(filepath.Join(ks, rel)); err != nil {
			t.Errorf("not written into its class directory: %v", err)
		}
	}
	for _, name := range []string{"lock.json", "lock.tries", "apps"} {
		if _, err := os.Lstat(filepath.Join(ks, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("keystore/%s written at the top: %v", name, err)
		}
	}
	if LockPath(dir) != filepath.Join(ks, "de", "lock.json") || ParentPath(dir) != filepath.Join(ks, "de", "parent.json") ||
		PayPath(dir) != filepath.Join(ks, "ce", "pin.json") {
		t.Errorf("the PINs' files: %s, %s, %s", LockPath(dir), ParentPath(dir), PayPath(dir))
	}
	if !LockPINSet(dir) || !ParentPINSet(dir) {
		t.Error("the PINs in de/ not seen")
	}
}

// The first start with class directories moves into them what the top
// keeps of their classes, whole, its modes kept, and nothing else; the
// next start finds nothing to move.
func TestOldLayoutMovedIn(t *testing.T) {
	dir := t.TempDir()
	f := fill(t, dir)
	ks := filepath.Join(dir, "keystore")
	want := inClasses(tree(t, ks))
	stale := filepath.Join(ks, ".lock.json.123456.tmp")
	if err := os.WriteFile(stale, []byte("a killed writer's"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	classDirs(t, dir)

	ls := f.check(t, dir)
	sameTree(t, "moved", tree(t, ks), want)
	for _, name := range []string{"apps", "push"} {
		if _, err := os.Lstat(filepath.Join(ks, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("keystore/%s left at the top: %v", name, err)
		}
	}
	moved := strings.Join(ls.Moved(), "\n")
	for _, name := range []string{"lock.json", "lock.tries", "parent.json", "parent.tries", "counters.json", "pin.json", "pin.tries", "fingerprints.json", "push", "apps"} {
		if !strings.Contains(moved, "state: moved "+filepath.Join(ks, name)+" into "+filepath.Join(ks, classOf[name])) {
			t.Errorf("the log does not say %s moved:\n%s", name, moved)
		}
	}
	if !strings.Contains(moved, "state: removed "+stale) {
		t.Errorf("the log does not say the killed writer's file went:\n%s", moved)
	}
	if again := f.check(t, dir); len(again.Moved()) != 0 {
		t.Errorf("moved again: %q", again.Moved())
	}
	sameTree(t, "reopened", tree(t, ks), want)
}

// A move stopped at any of its steps, a power cut, goes on at the next
// start, which may be cut too, and loses nothing.
func TestMoveCutShort(t *testing.T) {
	orig := t.TempDir()
	f := fill(t, orig)
	want := inClasses(tree(t, filepath.Join(orig, "keystore")))
	classDirs(t, orig)
	errCut := errors.New("the power is cut")
	t.Cleanup(func() { moveStep = nil })
	cutAt := func(n int) *int {
		steps := 0
		moveStep = func(string) error {
			if steps++; steps == n {
				return errCut
			}
			return nil
		}
		return &steps
	}
	for n := 1; ; n++ {
		dir := t.TempDir()
		copyTree(t, orig, dir)
		steps := cutAt(n)
		_, err := OpenWith(dir, NewSoftware(dir))
		if *steps < n {
			if err != nil {
				t.Fatal(err)
			}
			if n < 10 {
				t.Fatalf("a move of %d steps", *steps)
			}
			break
		}
		if !errors.Is(err, errCut) {
			t.Fatalf("cut at step %d: %v", n, err)
		}
		cutAt(n)
		OpenWith(dir, NewSoftware(dir))
		moveStep = nil
		f.check(t, dir)
		sameTree(t, fmt.Sprintf("cut at step %d", n), tree(t, filepath.Join(dir, "keystore")), want)
	}
}

// What the top keeps replaces what a stopped move left in the class
// directory, the copy statefile keeps of a file too: a damaged file moves
// as it is and is read, and written again, from its copy.
func TestMoveKeepsWhatTheTopHas(t *testing.T) {
	dir := t.TempDir()
	ks := filepath.Join(dir, "keystore")
	classDirs(t, dir)
	write := func(rel, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(ks, rel)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ks, rel), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("counters.json", `{"boot":7}`)
	write("de/counters.json", `{"boot":5}`)
	write("de/counters.json.bak", `{"boot":5}`)
	lock := `{"salt":"00","hash":"00","iter":1000}`
	write("lock.json.bak", lock)
	write("de/lock.json", `{}`)
	write("apps/"+layoutApp+"/k.json", "top")
	write("ce/apps/"+layoutApp+"/k.json", "stale")
	write("ce/apps/"+layoutApp+"/other.json", "only here")

	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := tree(t, ks)
	for rel, want := range map[string]string{"de/counters.json": `{"boot":7}`, "de/lock.json": lock, "de/lock.json.bak": lock,
		"ce/apps/" + layoutApp + "/k.json": "top", "ce/apps/" + layoutApp + "/other.json": "only here"} {
		if got[rel] != "-rw------- "+want {
			t.Errorf("%s: %q, want %q", rel, got[rel], want)
		}
	}
	for _, rel := range []string{"de/counters.json.bak", "counters.json", "lock.json.bak", "apps/" + layoutApp + "/k.json"} {
		if _, ok := got[rel]; ok {
			t.Errorf("%s left", rel)
		}
	}
	if n, err := s.Counter("boot", false); err != nil || n != 7 {
		t.Errorf("the counter: %d %v", n, err)
	}
	if st := s.LockStatus(); !st.PIN || !strings.Contains(strings.Join(s.Damage(), "\n"), filepath.Join(ks, "de", "lock.json")) {
		t.Errorf("the damaged lock.json: %+v, damage %q", st, s.Damage())
	}
}

// A class directory whose key is not in the kernel is neither read as
// empty nor written into, and what the top keeps of that class stays there
// for a start with the key: de/ locked, the store does not open; ce/
// locked, it opens with the credential class locked (credential_test.go).
func TestLockedClass(t *testing.T) {
	for _, class := range []string{"de", "ce"} {
		t.Run(class, func(t *testing.T) {
			dir := t.TempDir()
			f := fill(t, dir)
			ks := filepath.Join(dir, "keystore")
			before := tree(t, ks)
			k := classDirs(t, dir)
			lockClass(t, k, dir, class)
			s, err := OpenWith(dir, NewSoftware(dir))
			switch {
			case class == "de" && !errors.Is(err, ErrLocked):
				t.Fatalf("opened with de/ locked: %v", err)
			case class == "ce" && err != nil:
				t.Fatalf("not opened with ce/ locked: %v", err)
			case class == "ce":
				if locked, err := s.Credential(); !locked || err != nil {
					t.Fatalf("the credential class: locked %v, %v", locked, err)
				}
			}
			want := before
			if class == "ce" {
				want = map[string]string{}
				for rel, f := range inClasses(before) {
					if strings.HasPrefix(rel, "ce/") {
						rel = strings.TrimPrefix(rel, "ce/")
					}
					want[rel] = f
				}
			}
			sameTree(t, "locked "+class, tree(t, ks), want)
			if !LockPINSet(dir) {
				t.Error("no lock-screen PIN seen")
			}
			if _, err := k.AddKey(dir, []byte("the "+class+" key")); err != nil {
				t.Fatal(err)
			}
			f.check(t, dir)
			sameTree(t, "its key added", tree(t, ks), inClasses(before))
		})
	}
}

// The shell's question whether a PIN is set, asked before phone-keystored
// is: its file or the copy at the top or in de/, or de/ locked.
func TestPINSetInEitherPlace(t *testing.T) {
	dir := t.TempDir()
	ks := filepath.Join(dir, "keystore")
	k := classDirs(t, dir)
	if LockPINSet(dir) || ParentPINSet(dir) {
		t.Fatal("a PIN set with no file")
	}
	for _, rel := range []string{"lock.json", "lock.json.bak", "de/lock.json", "de/lock.json.bak"} {
		p := filepath.Join(ks, rel)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if !LockPINSet(dir) || ParentPINSet(dir) {
			t.Errorf("%s: the lock-screen PIN %v, the parental one %v", rel, LockPINSet(dir), ParentPINSet(dir))
		}
		os.Remove(p)
	}
	if err := os.WriteFile(filepath.Join(ks, "de", "parent.json.bak"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if LockPINSet(dir) || !ParentPINSet(dir) {
		t.Errorf("de/parent.json.bak: the lock-screen PIN %v, the parental one %v", LockPINSet(dir), ParentPINSet(dir))
	}
	os.Remove(filepath.Join(ks, "de", "parent.json.bak"))
	lockClass(t, k, dir, "ce")
	if LockPINSet(dir) {
		t.Error("a locked ce/ counted as a lock-screen PIN")
	}
	lockClass(t, k, dir, "de")
	if !LockPINSet(dir) || !ParentPINSet(dir) {
		t.Errorf("a locked de/: the lock-screen PIN %v, the parental one %v", LockPINSet(dir), ParentPINSet(dir))
	}
}

// Uninstalling an app and unlocking the device erase its keys in ce/.
func TestAppKeysErasedInTheirClass(t *testing.T) {
	dir := t.TempDir()
	classDirs(t, dir)
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ce := filepath.Join(dir, "keystore", "ce")
	keys := func() {
		t.Helper()
		if _, err := s.Sign(layoutApp, "codes", "", "x"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PushKey(layoutApp); err != nil {
			t.Fatal(err)
		}
		for _, rel := range []string{"apps/" + layoutApp + "/codes.json", "push/" + layoutApp + ".key"} {
			if _, err := os.Stat(filepath.Join(ce, rel)); err != nil {
				t.Fatalf("not in ce/: %v", err)
			}
		}
	}
	keys()
	if err := s.Forget(layoutApp); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"apps/" + layoutApp, "push/" + layoutApp + ".key"} {
		if _, err := os.Lstat(filepath.Join(ce, rel)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("ce/%s after Forget: %v", rel, err)
		}
	}
	keys()
	if err := s.SetUnlocked(true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"apps", "push"} {
		if _, err := os.Lstat(filepath.Join(ce, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("ce/%s after unlocking: %v", name, err)
		}
	}
}
