package mediad

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"sync"
	"sync/atomic"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/ui"
)

// An app's own video, handed over while it downloads: the app's file
// (mediad reads it, never a path), its whole length and the byte ranges
// that have arrived, which the app says again as more come. mediad never
// fetches anything: a decoder that reaches a byte that has not arrived
// waits, and the player says which byte (need) until the app has it.
//
// While bytes are missing, ffmpeg reads the video through a pipe the
// player feeds (feed): from the start for a run from 0; for a seek, what
// a decoder reads first, then the file from where the position starts
// (container.go), so that it never waits for bytes it would skip. Once
// all of it has arrived, ffmpeg reads the file itself, as the library's.

type appSource struct {
	f    *os.File
	size int64

	mu     sync.Mutex
	cond   *sync.Cond
	have   [][2]int64 // sorted, apart
	need   int64      // the byte a run waits for, -1: none
	needBy *feedRun
	closed bool
}

// feedRun is a decoder's run that reads through a pipe; done once it
// stops.
type feedRun struct{ done atomic.Bool }

// openSource takes an app's own video: a regular file, of which what has
// arrived holds the container's header, or all of it.
func openSource(f *os.File, size int64, ranges [][2]int64) (*appSource, *layout, probeInfo, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, nil, probeInfo{}, errors.New("the video is not a file")
	}
	if size <= 0 || size > ui.VideoMaxSize {
		return nil, nil, probeInfo{}, fmt.Errorf("a video's size is 1 to %d bytes", int64(ui.VideoMaxSize))
	}
	s := &appSource{f: f, size: size, need: -1}
	s.cond = sync.NewCond(&s.mu)
	if err := s.set(ranges); err != nil {
		return nil, nil, probeInfo{}, err
	}
	l, err := parseLayout(s.at, size)
	var nh notHere
	switch {
	case err == nil:
		return s, l, l.info, nil
	case s.complete():
		// A container the parsers do not read plays from the whole file.
		info, err := probe(f)
		return s, nil, info, err
	case errors.As(err, &nh):
		return nil, nil, probeInfo{}, fmt.Errorf("the video's header has not arrived: open it once bytes 0-%d are here", nh.end)
	}
	return nil, nil, probeInfo{}, err
}

// normRanges sorts ranges, which lie in [0, size), and joins those that
// touch.
func normRanges(ranges [][2]int64, size int64) ([][2]int64, error) {
	if len(ranges) > ui.VideoMaxRanges {
		return nil, fmt.Errorf("more than %d ranges", ui.VideoMaxRanges)
	}
	rs := slices.Clone(ranges)
	for _, r := range rs {
		if r[0] < 0 || r[0] > r[1] || r[1] > size {
			return nil, fmt.Errorf("the range %d-%d is not within the video's %d bytes", r[0], r[1], size)
		}
	}
	slices.SortFunc(rs, func(a, b [2]int64) int { return cmp.Compare(a[0], b[0]) })
	var out [][2]int64
	for _, r := range rs {
		switch {
		case r[0] == r[1]:
		case len(out) > 0 && r[0] <= out[len(out)-1][1]:
			out[len(out)-1][1] = max(out[len(out)-1][1], r[1])
		default:
			out = append(out, r)
		}
	}
	return out, nil
}

// set: the ranges that have arrived now; a run waiting for one goes on.
func (s *appSource) set(ranges [][2]int64) error {
	rs, err := normRanges(ranges, s.size)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.have = rs
	s.cond.Broadcast()
	s.mu.Unlock()
	return nil
}

// spanLocked is the end of the arrived range that holds off, or off.
func (s *appSource) spanLocked(off int64) int64 {
	for _, r := range s.have {
		if r[0] <= off && off < r[1] {
			return r[1]
		}
	}
	return off
}

func (s *appSource) span(off int64) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spanLocked(off)
}

func (s *appSource) complete() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.have) == 1 && s.have[0] == [2]int64{0, s.size}
}

// needing is the byte a run waits for, -1 for none.
func (s *appSource) needing() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.need
}

// at reads n bytes at off for the header's parsers, if they have arrived.
func (s *appSource) at(off, n int64) ([]byte, error) {
	if off < 0 || n < 0 || off+n > s.size {
		return nil, errors.New("past the end of the video")
	}
	if e := s.span(off); e < off+n {
		return nil, notHere{off: e, end: off + n}
	}
	buf := make([]byte, n)
	if k, err := s.f.ReadAt(buf, off); int64(k) < n {
		return nil, unread(off+int64(k), err)
	}
	return buf, nil
}

var errUnread = errors.New("the app's video")

// unread is why the app's file did not give the byte at off, which the
// app said has arrived.
func unread(off int64, err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return fmt.Errorf("%w ends at byte %d, before what it said has arrived", errUnread, off)
	}
	return fmt.Errorf("%w cannot be read at byte %d: %v", errUnread, off, err)
}

// wait blocks until byte off has arrived: false once the run is over or
// the source closed. While it waits the source needs off; news hears of
// it, then of the wait's end.
func (s *appSource) wait(off int64, r *feedRun, news func()) bool {
	s.mu.Lock()
	if s.spanLocked(off) > off {
		s.mu.Unlock()
		return true
	}
	s.need, s.needBy = off, r
	s.mu.Unlock()
	news()
	s.mu.Lock()
	for s.spanLocked(off) == off && !r.done.Load() && !s.closed {
		s.cond.Wait()
	}
	ok := s.spanLocked(off) > off && !r.done.Load() && !s.closed
	if s.needBy == r {
		s.need, s.needBy = -1, nil
	}
	s.mu.Unlock()
	news()
	return ok
}

// cancel ends run r: its feeder stops waiting.
func (s *appSource) cancel(r *feedRun) {
	r.done.Store(true)
	s.mu.Lock()
	if s.needBy == r {
		s.need, s.needBy = -1, nil
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *appSource) close() {
	s.mu.Lock()
	s.closed = true
	s.need, s.needBy = -1, nil
	s.cond.Broadcast()
	s.mu.Unlock()
}

// piped: this run reads through a pipe the player feeds (part of the
// video has not arrived and the container is one the player can feed).
func (p *player) piped() bool {
	return p.src != nil && p.lay != nil && !p.lay.moovLast && !p.src.complete()
}

// news: the player changed for player.wait (mu held).
func (p *player) newsLocked() {
	p.version++
	if p.cond != nil {
		p.cond.Broadcast()
	}
}

func (p *player) news() {
	p.mu.Lock()
	p.newsLocked()
	p.mu.Unlock()
}

// srcFailed stops the player: the app's file did not give a byte it said
// had arrived (closed, cut short, unreadable).
func (p *player) srcFailed(err error) {
	log.Printf("player %s: %v", p.ID, err)
	p.mu.Lock()
	if p.srcErr == "" {
		p.srcErr = err.Error()
	}
	p.newsLocked()
	p.mu.Unlock()
}

var zeros = make([]byte, 64<<10)

// feed writes run r from base into w, the decoder's input, and closes it
// at the end of the file or of the run.
func (p *player) feed(w *os.File, r *feedRun, base float64) {
	defer w.Close()
	s, l := p.src, p.lay
	buf := make([]byte, 64<<10)
	copyOut := func(from, to int64) bool {
		for off := from; off < to; {
			if !s.wait(off, r, p.news) {
				return false
			}
			n := min(s.span(off), to, off+int64(len(buf))) - off
			k, err := s.f.ReadAt(buf[:n], off)
			if int64(k) < n {
				if !r.done.Load() {
					p.srcFailed(unread(off+int64(k), err))
				}
				return false
			}
			if _, err := w.Write(buf[:n]); err != nil {
				return false
			}
			off += n
		}
		return true
	}
	// An MP4 decoder sets up on the first picture, then reads the samples
	// from where the position starts: what lies between it skips.
	fill := func(from, to int64) bool {
		for off := from; off < to; {
			n := min(to-off, int64(len(zeros)))
			if _, err := w.Write(zeros[:n]); err != nil || r.done.Load() {
				return false
			}
			off += n
		}
		return true
	}
	switch {
	case base <= 0:
		copyOut(0, s.size)
	case l.webm:
		if copyOut(0, l.headerEnd) {
			if from, ok := p.webmFrom(base, r); ok {
				copyOut(from, s.size)
			}
		}
	default:
		if from := l.mp4From(base); from <= l.first {
			copyOut(0, s.size)
		} else if copyOut(0, l.first) && fill(l.first, from) {
			copyOut(from, s.size)
		}
	}
}

// webmFrom is the cluster a WebM run from base starts at, once the Cues
// that say it have arrived; false if the run ended first.
func (p *player) webmFrom(base float64, r *feedRun) (int64, bool) {
	s, l := p.src, p.lay
	for {
		err := l.loadCues(s.at, s.size)
		var nh notHere
		if errors.As(err, &nh) {
			if !s.wait(nh.off, r, p.news) {
				return 0, false
			}
			continue
		}
		if errors.Is(err, errUnread) {
			if !r.done.Load() {
				p.srcFailed(err)
			}
			return 0, false
		}
		if err != nil {
			log.Printf("player %s: %v: seeking from the start", p.ID, err)
		}
		return l.webmFrom(base), true
	}
}
