package contacts

import (
	"sync"
	"time"

	"github.com/kario-os/kario/ui"
)

// The file written off its owner's goroutine (WriteBehind). The Shell
// owns the store on its event loop, and a write of the whole list (all of
// it as JSON, and statefile's fsyncs) held the keys and the screen 13-15 ms
// at each contact saved among 3000 (docs/37-motion.md §9.7). The lists
// the loop hands over are never changed after: each change makes a new
// list (Save, Delete, Batch), so the writer marshals them as they are.

// WriteBehind has the file written from now on by one goroutine, which
// writes the newest list handed to it. post runs a function on the
// goroutine that owns the store (the Shell's loop); back is told there
// when a write failed and the contacts last written came back. SaveLater
// and DeleteLater return before their write; every other change waits
// for its write as before, and its error is the write's. Called once,
// after Open and Seed.
func (s *Store) WriteBehind(post func(func()), back func(error)) {
	path, unreadable := s.path, s.unreadable
	s.w = &writer{post: post, settle: s.settle, write: func(list []ui.Contact) error { return writeList(path, unreadable, list) }}
	s.w.idle.L = &s.w.mu
	s.saved, s.back = s.list, back
}

// SaveLater is Save without waiting for the disk: the change is made at
// once, and done gets the contact as kept once it is written, or the
// error. A write that fails undoes it, and every other change not
// written yet (settle). Without WriteBehind it is Save.
func (s *Store) SaveLater(c ui.Contact, done func(ui.Contact, error)) {
	s.later = true
	saved, err := s.Save(c)
	s.later = false
	if err != nil {
		done(ui.Contact{}, err)
		return
	}
	s.whenWritten(func(err error) {
		if err != nil {
			saved = ui.Contact{}
		}
		done(saved, err)
	})
}

// DeleteLater is Delete as SaveLater is Save.
func (s *Store) DeleteLater(id string, done func(error)) {
	s.later = true
	err := s.Delete(id)
	s.later = false
	if err != nil {
		done(err)
		return
	}
	s.whenWritten(done)
}

// Flush waits up to d for the writer to write what it was handed, from
// any goroutine; whether it has. Those waiting are told on the owner's
// goroutine, as ever.
func (s *Store) Flush(d time.Duration) bool {
	if s.w == nil {
		return true
	}
	return s.w.flush(d)
}

type waiter struct {
	ver  uint64
	done func(error)
}

// whenWritten has done told once the list last handed to the writer is
// written, or the write's error.
func (s *Store) whenWritten(done func(error)) {
	if s.w == nil {
		done(nil)
		return
	}
	s.waits = append(s.waits, waiter{s.ver, done})
}

// behind hands the sorted list to the writer and, unless a SaveLater or
// DeleteLater made the change, waits for it to be written.
func (s *Store) behind() error {
	s.index()
	s.ver++
	s.w.put(s.list, s.ver)
	if s.later {
		return nil
	}
	s.w.wait()
	var err error
	s.waits = append(s.waits, waiter{s.ver, func(e error) { err = e }})
	s.settle()
	return err
}

// settle takes what the writer did, on the owner's goroutine. A list
// written is the one a failed write goes back to, and those waiting for
// it or an older one are told. The newest list failing puts the last one
// written back and tells everyone waiting the error: their changes are
// all in it. A failed write with a newer list handed over since is left
// to that one, which holds the same changes and more. Those waiting are
// told last, as they may change the contacts again.
func (s *Store) settle() {
	type told struct {
		done func(error)
		err  error
	}
	var tell []told
	var wrote bool
	var failed error
	for _, r := range s.w.take() {
		switch {
		case r.err == nil:
			s.saved, wrote = r.list, true
		case r.ver == s.ver:
			s.list, failed = s.saved, r.err
			s.gen++
			s.index()
		default:
			continue
		}
		for len(s.waits) > 0 && s.waits[0].ver <= r.ver {
			tell = append(tell, told{s.waits[0].done, r.err})
			s.waits = s.waits[1:]
		}
	}
	if wrote {
		s.gcPhotos(time.Now())
	}
	if failed != nil && s.back != nil {
		s.back(failed)
	}
	for _, t := range tell {
		t.done(t.err)
	}
}

// writer writes the lists handed to it, the newest only: lists handed
// over while a write is under way replace the one still waiting.
type writer struct {
	write  func([]ui.Contact) error
	post   func(func())
	settle func()
	mu     sync.Mutex
	idle   sync.Cond
	// next is the list waiting (has), numbered ver.
	next []ui.Contact
	ver  uint64
	has  bool
	// busy: a write is under way; running: the goroutine is; posted:
	// settle is on its way to the owner.
	busy, running, posted bool
	done                  []written
}

// written is how the list numbered ver was written.
type written struct {
	ver  uint64
	list []ui.Contact
	err  error
}

func (w *writer) put(list []ui.Contact, ver uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.next, w.ver, w.has = list, ver, true
	if !w.running {
		w.running = true
		go w.run()
	}
}

// run writes until no list waits. settle goes to the owner on a goroutine
// of its own: the owner may be waiting for this writer, its queue full.
func (w *writer) run() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for w.has {
		list, ver := w.next, w.ver
		w.next, w.has, w.busy = nil, false, true
		w.mu.Unlock()
		err := w.write(list)
		w.mu.Lock()
		w.busy = false
		w.done = append(w.done, written{ver, list, err})
		if !w.posted {
			w.posted = true
			go w.post(w.settle)
		}
		w.idle.Broadcast()
	}
	w.running = false
}

// wait waits until no list waits and none is being written.
func (w *writer) wait() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for w.has || w.busy {
		w.idle.Wait()
	}
}

// take is what was written since the last take.
func (w *writer) take() []written {
	w.mu.Lock()
	defer w.mu.Unlock()
	done := w.done
	w.done, w.posted = nil, false
	return done
}

func (w *writer) flush(d time.Duration) bool {
	for end := time.Now().Add(d); ; time.Sleep(2 * time.Millisecond) {
		w.mu.Lock()
		busy := w.has || w.busy
		w.mu.Unlock()
		if !busy {
			return true
		}
		if !time.Now().Before(end) {
			return false
		}
	}
}
