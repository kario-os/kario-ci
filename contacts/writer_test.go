package contacts

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// behindRig is a store of thousands whose file is written off the test's
// goroutine, which owns the store: it runs what the writer posts.
type behindRig struct {
	t      *testing.T
	s      *Store
	posted chan func()
	backs  []error
	// began brings each write's data as it begins; it goes on with the
	// error sent on next (nil: written).
	began chan string
	next  chan error
}

func newBehindRig(t *testing.T) *behindRig {
	r := &behindRig{t: t, posted: make(chan func(), 64), began: make(chan string, 16), next: make(chan error)}
	r.s = Open(filepath.Join(t.TempDir(), "contacts.json"), func(name string) string { return name })
	if err := r.s.Seed(thousands(3000)); err != nil {
		t.Fatal(err)
	}
	saved := writeFile
	writeFile = func(path string, data []byte, perm fs.FileMode) error {
		r.began <- string(data)
		if err := <-r.next; err != nil {
			return err
		}
		return saved(path, data, perm)
	}
	t.Cleanup(func() {
		if !r.s.Flush(10 * time.Second) {
			t.Error("still writing at the end")
		}
		writeFile = saved
	})
	r.s.WriteBehind(func(f func()) { r.posted <- f }, func(err error) { r.backs = append(r.backs, err) })
	return r
}

// write waits for the next write to begin, has it end with err, and gives
// its data.
func (r *behindRig) write(err error) string {
	r.t.Helper()
	select {
	case data := <-r.began:
		r.next <- err
		return data
	case <-time.After(10 * time.Second):
		r.t.Fatal("no write began")
		return ""
	}
}

// until runs what the writer posts until cond holds.
func (r *behindRig) until(what string, cond func() bool) {
	r.t.Helper()
	end := time.After(10 * time.Second)
	for !cond() {
		select {
		case f := <-r.posted:
			f()
		case <-end:
			r.t.Fatalf("%s: not in 10 s", what)
		}
	}
}

func (r *behindRig) has(name string) bool {
	for _, c := range r.s.List() {
		if c.Name == name {
			return true
		}
	}
	return false
}

func onDisk(t *testing.T, s *Store, name string) bool {
	t.Helper()
	raw, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(string(raw), `"`+name+`"`)
}

// A save returns before its write, with the change made; it is answered
// once the file holds it.
func TestSaveLaterAnswersOnceWritten(t *testing.T) {
	r := newBehindRig(t)
	gen := r.s.Gen()
	var got ui.Contact
	var gotErr error
	answered := false
	r.s.SaveLater(ui.Contact{Name: "Zed", Number: "13811112222"}, func(c ui.Contact, err error) { got, gotErr, answered = c, err, true })
	if answered || !r.has("Zed") || r.s.Gen() == gen {
		t.Fatalf("before its write: answered %v, listed %v, gen %d then %d", answered, r.has("Zed"), gen, r.s.Gen())
	}
	if x, ok := r.s.ByNumber("13811112222"); !ok || x.Name != "Zed" {
		t.Fatalf("its number before the write: %+v %v", x, ok)
	}
	if data := r.write(nil); !strings.Contains(data, `"Zed"`) {
		t.Fatal("the write does not hold the save")
	}
	r.until("the answer", func() bool { return answered })
	if gotErr != nil || got.ID == "" || got.Name != "Zed" || !onDisk(t, r.s, "Zed") {
		t.Fatalf("answered %+v %v; on disk %v", got, gotErr, onDisk(t, r.s, "Zed"))
	}
}

// Changes made while a write is under way go in one write after it, of
// the newest list; each is answered once that one is written.
func TestWritesKeepTheNewest(t *testing.T) {
	r := newBehindRig(t)
	victim := r.s.List()[0]
	var errs []error
	done := func(_ ui.Contact, err error) { errs = append(errs, err) }
	r.s.SaveLater(ui.Contact{Name: "Ann", Number: "1"}, done)
	first := <-r.began
	r.s.SaveLater(ui.Contact{Name: "Bo", Number: "2"}, done)
	r.s.SaveLater(ui.Contact{Name: "Cy", Number: "3"}, done)
	r.s.DeleteLater(victim.ID, func(err error) { errs = append(errs, err) })
	r.next <- nil
	second := r.write(nil)
	r.until("the answers", func() bool { return len(errs) == 4 })
	select {
	case data := <-r.began:
		t.Fatalf("a third write: %d bytes", len(data))
	case <-time.After(100 * time.Millisecond):
	}
	if strings.Contains(first, `"Bo"`) || !strings.Contains(second, `"Bo"`) || !strings.Contains(second, `"Cy"`) || strings.Contains(second, `"`+victim.ID+`"`) {
		t.Fatalf("the second write is not the newest list")
	}
	for i, err := range errs {
		if err != nil {
			t.Errorf("change %d: %v", i, err)
		}
	}
}

// A write that fails with no newer list after it puts back the contacts
// last written: every change since answers its error and is gone, and the
// owner is told. A failed write a newer one follows is left to that one.
func TestFailedWriteGoesBack(t *testing.T) {
	r := newBehindRig(t)
	full := errors.New("no space left on device")
	var errs []error
	done := func(_ ui.Contact, err error) { errs = append(errs, err) }
	r.s.SaveLater(ui.Contact{Name: "Ann", Number: "1"}, done)
	<-r.began
	r.s.SaveLater(ui.Contact{Name: "Bo", Number: "2"}, done)
	r.next <- full
	r.write(nil)
	r.until("the answers", func() bool { return len(errs) == 2 })
	if errs[0] != nil || errs[1] != nil || !r.has("Ann") || !onDisk(t, r.s, "Ann") || len(r.backs) != 0 {
		t.Fatalf("a failed write a good one followed: %v, backs %v", errs, r.backs)
	}

	errs = nil
	r.s.SaveLater(ui.Contact{Name: "Cy", Number: "3"}, done)
	<-r.began
	r.s.SaveLater(ui.Contact{Name: "Di", Number: "4"}, done)
	gen := r.s.Gen()
	r.next <- full
	r.write(full)
	r.until("the answers", func() bool { return len(errs) == 2 })
	if !errors.Is(errs[0], full) || !errors.Is(errs[1], full) || r.has("Cy") || r.has("Di") || !r.has("Ann") {
		t.Fatalf("two failed writes: %v, Cy %v, Di %v, Ann %v", errs, r.has("Cy"), r.has("Di"), r.has("Ann"))
	}
	if len(r.backs) != 1 || !errors.Is(r.backs[0], full) || r.s.Gen() == gen {
		t.Fatalf("the owner told %v, gen %d then %d", r.backs, gen, r.s.Gen())
	}
	if _, ok := r.s.ByNumber("3"); ok {
		t.Fatal("the number of a contact gone back is still known")
	}

	errs = nil
	r.s.SaveLater(ui.Contact{Name: "Ed", Number: "5"}, done)
	r.write(nil)
	r.until("the answer", func() bool { return len(errs) == 1 })
	if errs[0] != nil || !onDisk(t, r.s, "Ed") || onDisk(t, r.s, "Cy") || onDisk(t, r.s, "Di") {
		t.Fatalf("a save after: %v", errs)
	}
}

// Every other change waits for its write, as before WriteBehind, and
// fails with it, the contact as it was.
func TestOtherChangesWaitForTheWriter(t *testing.T) {
	r := newBehindRig(t)
	victim := r.s.List()[0]
	broken := errors.New("input/output error")
	end := func(err error) {
		<-r.began
		r.next <- err
	}
	go end(broken)
	if err := r.s.Delete(victim.ID); !errors.Is(err, broken) {
		t.Fatalf("the delete: %v", err)
	}
	if _, ok := r.s.Get(victim.ID); !ok {
		t.Fatal("deleted when the write failed")
	}
	go end(nil)
	if err := r.s.Delete(victim.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.s.Get(victim.ID); ok || onDisk(t, r.s, victim.ID) {
		t.Fatal("not deleted")
	}
}

// Flush says whether what the writer was handed is written.
func TestFlushWaitsForTheWriter(t *testing.T) {
	r := newBehindRig(t)
	var err error
	answered := false
	r.s.SaveLater(ui.Contact{Name: "Zed", Number: "1"}, func(_ ui.Contact, e error) { err, answered = e, true })
	if r.s.Flush(20 * time.Millisecond) {
		t.Fatal("flushed with a write held")
	}
	r.write(nil)
	if !r.s.Flush(10 * time.Second) {
		t.Fatal("not flushed once written")
	}
	r.until("the answer", func() bool { return answered })
	if err != nil {
		t.Fatal(err)
	}
}
