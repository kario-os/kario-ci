package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// fastWaits puts the store's limits down for the test and returns them:
// the small requests' in all, the store's answer to a package's request, a
// package's stall.
func fastWaits(t *testing.T) (short, answer, stall time.Duration) {
	old := [3]time.Duration{shortWait, answerWait, stallWait}
	shortWait, answerWait, stallWait = 2*time.Second, time.Second, time.Second
	t.Cleanup(func() { shortWait, answerWait, stallWait = old[0], old[1], old[2] })
	return shortWait, answerWait, stallWait
}

const slowChunk = 256

// slowStore serves notes 1.2's package over a slow link: a chunk every
// step, the first at once. It stops sending after upTo bytes and keeps the
// connection open until the phone gives up; a mute one never answers.
type slowStore struct {
	pkg  []byte
	step time.Duration
	upTo int
	mute bool
	// sized: the answer has a Content-Length; delta: it is a delta, the
	// package's first half.
	sized, delta bool
	gone         chan struct{}
	mu           sync.Mutex
	// last: when the last chunk went.
	last time.Time
}

// newSlowStore's package takes d to send.
func newSlowStore(d, step time.Duration) *slowStore {
	pkg := make([]byte, (int(d/step)+1)*slowChunk)
	for i := range pkg {
		pkg[i] = byte(i * 7)
	}
	return &slowStore{pkg: pkg, step: step, upTo: len(pkg), gone: make(chan struct{})}
}

func (st *slowStore) serve(w http.ResponseWriter, r *http.Request) {
	wait := func(d time.Duration) bool {
		select {
		case <-time.After(d):
			return true
		case <-r.Context().Done():
		case <-st.gone:
		}
		return false
	}
	if st.mute {
		wait(time.Hour)
		return
	}
	body := st.pkg
	if st.delta {
		w.Header().Set("X-Phoneapp-Delta", "1.1")
		body = body[:len(body)/2]
	}
	if st.sized {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	upTo := min(st.upTo, len(body))
	for sent := 0; sent < upTo; sent += slowChunk {
		if sent > 0 && !wait(st.step) {
			return
		}
		st.mu.Lock()
		st.last = time.Now()
		st.mu.Unlock()
		_, _ = w.Write(body[sent:min(sent+slowChunk, upTo)])
		w.(http.Flusher).Flush()
	}
	if upTo < len(body) {
		wait(time.Hour)
	}
}

// slowApp runs the store against a backend that serves notes 1.2's package
// through st.
func slowApp(t *testing.T, st *slowStore) *fakeShell {
	t.Helper()
	s := storeApp(t, &fakeBackend{pkg: st.pkg, serve: st.serve})
	t.Cleanup(func() { close(st.gone) })
	return s
}

// get presses Update on notes 1.2 in the catalogue.
func (s *fakeShell) get() {
	s.t.Helper()
	if err := s.conn.Send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Node: "s:com.example.notes", Action: "get"}); err != nil {
		s.t.Fatal(err)
	}
}

// failed is the toast of a download that failed, "" before one.
func (s *fakeShell) failed() string {
	for _, m := range s.toasts {
		if strings.HasPrefix(m, tr.T("Could not finish: %s", "")) {
			return m
		}
	}
	return ""
}

func (s *fakeShell) ended() bool { return len(s.auto) > 0 || s.failed() != "" }

// A package on a slow link takes longer than the old client's 30 s in all
// (a 32 MiB package needs 26.8 s of an idle 10 Mbit/s link, more once
// another download shares it): while its bytes keep coming it goes on, and
// the system gets it whole.
func TestSlowDownloadGoesOn(t *testing.T) {
	short, _, stall := fastWaits(t)
	st := newSlowStore(2*short, stall/20)
	s := slowApp(t, st)
	start := time.Now()
	s.get()
	if !s.until(2*short+time.Minute, s.ended) {
		t.Fatalf("neither installed nor failed after %v", time.Since(start))
	}
	took := time.Since(start)
	sum := sha256.Sum256(st.pkg)
	if len(s.auto) != 1 || s.auto[0].SHA256 != hex.EncodeToString(sum[:]) || s.failed() != "" {
		t.Fatalf("after %v: installs %+v, toasts %q", took, s.auto, s.toasts)
	}
	if took < 2*short {
		t.Fatalf("the download took %v, not longer than the %v the small requests get", took, short)
	}
}

// A download whose bytes stop fails once none came for the stall limit,
// however long it went before, with the store's own error; Update starts it
// again.
func TestStalledDownloadFails(t *testing.T) {
	short, _, stall := fastWaits(t)
	st := newSlowStore(4*short, stall/20)
	st.upTo = len(st.pkg) / 2
	s := slowApp(t, st)
	s.get()
	if !s.until(4*short+time.Minute, s.ended) {
		t.Fatal("the stalled download neither failed nor finished")
	}
	st.mu.Lock()
	late := time.Since(st.last)
	st.mu.Unlock()
	want := tr.T("Could not finish: %s", tr.T("The download stopped: nothing came for %d s", int(stall/time.Second)))
	if got := s.failed(); got != want || len(s.auto) != 0 {
		t.Fatalf("toast %q (want %q), installs %+v", got, want, s.auto)
	}
	if late < stall || late > stall+3*time.Second {
		t.Errorf("failed %v after the last bytes; the stall limit is %v", late, stall)
	}
	s.b.mu.Lock()
	s.b.serve = nil
	s.b.mu.Unlock()
	s.toasts = nil
	s.get()
	if !s.until(time.Minute, s.ended) || len(s.auto) != 1 {
		t.Fatalf("again: installs %+v, toasts %q", s.auto, s.toasts)
	}
}

// A store that takes the request and never answers fails it once the
// answer limit is over.
func TestStoreThatNeverAnswers(t *testing.T) {
	_, answer, _ := fastWaits(t)
	st := newSlowStore(answer, answer)
	st.mute = true
	s := slowApp(t, st)
	start := time.Now()
	s.get()
	if !s.until(answer+time.Minute, s.ended) {
		t.Fatal("no answer, and no error either")
	}
	took := time.Since(start)
	want := tr.T("Could not finish: %s", tr.T("The store did not answer within %d s", int(answer/time.Second)))
	if got := s.failed(); got != want {
		t.Fatalf("toast %q, want %q", got, want)
	}
	if took < answer || took > answer+3*time.Second {
		t.Errorf("failed after %v; the answer limit is %v", took, answer)
	}
}

// row is notes' row in the catalogue as the page last showed it.
func (s *fakeShell) row() ui.Node {
	for _, n := range s.page.Body {
		if n.ID == "s:com.example.notes" {
			return n
		}
	}
	return ui.Node{}
}

// offered waits for notes' row to offer the update to 1.2 and returns it.
func (s *fakeShell) offered() ui.Node {
	s.t.Helper()
	if !s.until(5*time.Second, func() bool { return s.row().Trailing == tr.T("Update available") }) {
		s.t.Fatalf("no update offered: %+v", s.row())
	}
	return s.row()
}

// shown is a download's progress as its row says it: pct percent, got of
// total KB.
type shown struct{ pct, got, total int }

// follow runs start and the system until the download installed or
// failed: what notes' row showed of it meanwhile, each change once, and the
// row then.
func (s *fakeShell) follow(d time.Duration, start func()) (seen []shown, then ui.Node) {
	s.t.Helper()
	last := ""
	start()
	ok := s.until(d, func() bool {
		if sub := s.row().Subtitle; sub != last {
			last = sub
			var p shown
			if n, err := fmt.Sscanf(sub, tr.T("Downloading %d%% (%d / %d KB)"), &p.pct, &p.got, &p.total); err == nil && n == 3 {
				seen = append(seen, p)
			}
		}
		return s.ended()
	})
	if !ok {
		s.t.Fatalf("neither installed nor failed: installs %+v, toasts %q, progress %v", s.auto, s.toasts, seen)
	}
	return seen, s.row()
}

// midway: seen has a percentage between none and all.
func midway(seen []shown) bool {
	return slices.ContainsFunc(seen, func(p shown) bool { return p.pct > 0 && p.pct < 100 })
}

// While a package downloads, its row in the catalogue says how much came
// of the answer's length (a delta's here: half the package the catalogue
// lists), about every second or 5%, not at every read; once it came, before
// the system asks to install it, the row is as before.
func TestDownloadShowsProgress(t *testing.T) {
	short, _, stall := fastWaits(t)
	st := newSlowStore(2*short, stall/50)
	st.sized, st.delta = true, true
	s := slowApp(t, st)
	before := s.offered()
	start := time.Now()
	seen, then := s.follow(2*short+time.Minute, s.get)
	took := time.Since(start)
	if len(s.auto) != 1 || !midway(seen) {
		t.Fatalf("installs %+v, toasts %q, progress shown %v", s.auto, s.toasts, seen)
	}
	kb := (len(st.pkg)/2 + 1023) / 1024
	for _, p := range seen {
		if p.got > 0 && p.total != kb {
			t.Fatalf("progress shown %v: of %d KB, not of the answer's %d KB", seen, p.total, kb)
		}
	}
	if most := 100/5 + int(took/time.Second) + 3; len(seen) > most {
		t.Errorf("the row changed %d times in %v for %d chunks, more than every second or 5%%: %v", len(seen), took, len(st.pkg)/2/slowChunk, seen)
	}
	if !reflect.DeepEqual(then, before) {
		t.Errorf("once downloaded the row is %+v, not as before: %+v", then, before)
	}
	if !s.until(5*time.Second, func() bool { return s.row().Trailing == tr.T("Installed") }) || s.row().Subtitle != before.Subtitle {
		t.Errorf("once installed the row is %+v", s.row())
	}
}

// Without a Content-Length a download's progress is of the catalogue's
// size of the package.
func TestDownloadProgressWithoutLength(t *testing.T) {
	short, _, stall := fastWaits(t)
	st := newSlowStore(short, stall/50)
	s := slowApp(t, st)
	before := s.offered()
	seen, then := s.follow(short+time.Minute, s.get)
	if len(s.auto) != 1 || !midway(seen) {
		t.Fatalf("installs %+v, toasts %q, progress shown %v", s.auto, s.toasts, seen)
	}
	kb := (len(st.pkg) + 1023) / 1024
	for _, p := range seen {
		if p.total != kb {
			t.Fatalf("progress shown %v: of %d KB, not of the catalogue's %d KB", seen, p.total, kb)
		}
	}
	if !reflect.DeepEqual(then, before) {
		t.Errorf("once downloaded the row is %+v, not as before: %+v", then, before)
	}
}

// A download that fails shows its progress until then; after it the row is
// as before and the toast says why, as it did before there was progress.
func TestFailedDownloadProgress(t *testing.T) {
	short, _, stall := fastWaits(t)
	st := newSlowStore(short, stall/50)
	st.sized, st.upTo = true, len(st.pkg)/2
	s := slowApp(t, st)
	before := s.offered()
	seen, then := s.follow(short+stall+time.Minute, s.get)
	want := tr.T("Could not finish: %s", tr.T("The download stopped: nothing came for %d s", int(stall/time.Second)))
	if got := s.failed(); got != want || len(s.auto) != 0 || !midway(seen) {
		t.Fatalf("toast %q (want %q), installs %+v, progress shown %v", got, want, s.auto, seen)
	}
	if !reflect.DeepEqual(then, before) {
		t.Errorf("after the failure the row is %+v, not as before: %+v", then, before)
	}
}

// A background update's download shows on its row too.
func TestBackgroundDownloadShowsProgress(t *testing.T) {
	short, _, stall := fastWaits(t)
	st := newSlowStore(short, stall/50)
	st.sized = true
	s := slowApp(t, st)
	before := s.offered()
	seen, then := s.follow(short+time.Minute, func() {
		_ = s.conn.Send(ui.Msg{T: ui.MsgEvent, Event: ui.EventJob, Value: "updates"})
	})
	if len(s.auto) != 1 || !s.auto[0].Auto || !midway(seen) {
		t.Fatalf("installs %+v, progress shown %v", s.auto, seen)
	}
	if !reflect.DeepEqual(then, before) {
		t.Errorf("once downloaded the row is %+v, not as before: %+v", then, before)
	}
}
