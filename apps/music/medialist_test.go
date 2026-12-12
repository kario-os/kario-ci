package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// libShell runs the app's main against a socket the test plays the Shell
// on: it starts the app as the Shell does (start, then foreground) and
// answers media.list (version 1: the whole library in one answer) and
// media.list@2 (a page of it, as shell/audio.go's mediaPage) from lib.
type libShell struct {
	t     *testing.T
	shell *wire.Conn
	// ended closes when main returns: the process would exit.
	ended chan struct{}
	logs  syncBuffer
	// before runs before the answer to each media.list@2 request, n of
	// them before it; it may change lib or wait for a page.
	before func(n int, args ui.MediaListArgs)
	// gap is the time start lets pass between start and foreground.
	gap time.Duration
	// sent closes once start has sent both. The Shell queues its answers
	// behind them (shell/core.go appStart), so none goes before.
	sent chan struct{}

	mu      sync.Mutex
	lib     []ui.MediaItem
	v1      int
	calls   []ui.MediaListArgs
	screens map[string]ui.Screen
	firstAs map[string]string
	gone    error
	pong    bool
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func newLibShell(t *testing.T, lib []ui.MediaItem) *libShell {
	return &libShell{t: t, lib: lib, ended: make(chan struct{}), sent: make(chan struct{}), screens: map[string]ui.Screen{}, firstAs: map[string]string{}}
}

func (s *libShell) start() {
	t := s.t
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	s.shell = wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	t.Cleanup(func() { s.shell.Close() })
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	t.Setenv("PHONE_DATA_DIR", t.TempDir())
	log.SetOutput(&s.logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	go func() {
		main()
		close(s.ended)
	}()
	go s.read()
	_ = s.shell.Send(ui.Msg{T: ui.MsgStart})
	time.Sleep(s.gap)
	_ = s.shell.Send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateForeground})
	close(s.sent)
}

func (s *libShell) read() {
	for {
		var m ui.Msg
		if err := s.shell.Recv(&m); err != nil {
			s.mu.Lock()
			s.gone = err
			s.mu.Unlock()
			return
		}
		switch m.T {
		case ui.MsgPong:
			s.mu.Lock()
			s.pong = true
			s.mu.Unlock()
		case ui.MsgReq:
			go s.serve(m)
		case ui.MsgReset, ui.MsgPush, ui.MsgReplace, ui.MsgUpdate:
			if m.Screen != nil {
				s.mu.Lock()
				s.screens[m.Screen.ID] = *m.Screen
				if s.firstAs[m.Screen.ID] == "" {
					s.firstAs[m.Screen.ID] = m.T
				}
				s.mu.Unlock()
			}
		}
	}
}

func (s *libShell) serve(m ui.Msg) {
	var out any
	err := ""
	switch m.Cap {
	case ui.CapMediaList:
		s.mu.Lock()
		s.v1++
		out = append([]ui.MediaItem{}, s.lib...)
		s.mu.Unlock()
	case ui.CapMediaList2:
		var args ui.MediaListArgs
		_ = json.Unmarshal(m.Args, &args)
		s.mu.Lock()
		n := len(s.calls)
		s.calls = append(s.calls, args)
		s.mu.Unlock()
		if s.before != nil {
			s.before(n, args)
		}
		s.mu.Lock()
		out = mediaPage(s.lib, args)
		s.mu.Unlock()
		if args.Kind != "" && args.Kind != ui.MediaAudio || args.Offset < 0 || args.Limit < 0 || args.Limit > ui.MediaPageMax {
			out, err = nil, fmt.Sprintf("bad arguments %s", m.Args)
		}
	default:
		err = "not in this test"
	}
	data, _ := json.Marshal(out)
	<-s.sent
	_ = s.shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: err == "", Err: err, Data: data})
}

// mediaPage is media.list@2's page of all.
func mediaPage(all []ui.MediaItem, args ui.MediaListArgs) ui.MediaPage {
	limit := args.Limit
	if limit == 0 {
		limit = ui.MediaPageDefault
	}
	from := min(args.Offset, len(all))
	to := min(from+limit, len(all))
	p := ui.MediaPage{Items: append([]ui.MediaItem{}, all[from:to]...), Total: len(all)}
	if to < len(all) {
		p.Next = to
	}
	return p
}

func (s *libShell) screen(id string) (ui.Screen, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc, ok := s.screens[id]
	return sc, ok
}

// until waits for ok, saying what the app did instead.
func (s *libShell) until(what string, ok func() bool) {
	s.t.Helper()
	if !s.waited(what, ok) {
		s.t.FailNow()
	}
}

// waited is until for any goroutine: false, the test has failed.
func (s *libShell) waited(what string, ok func() bool) bool {
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			s.t.Errorf("%s: not in 10 s. %s; %s", what, s.state(), s.ping())
			return false
		}
	}
	return true
}

// ping says whether the app answers a ping, as the Shell's ANR check asks.
func (s *libShell) ping() string {
	// Another send may be stuck behind an answer the app no longer reads.
	go s.shell.Send(ui.Msg{T: ui.MsgPing, Value: "probe"})
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		s.mu.Lock()
		pong := s.pong
		s.mu.Unlock()
		if pong {
			return "it answers a ping"
		}
	}
	return "it does not answer a ping in 1 s"
}

func (s *libShell) state() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ended := "running"
	select {
	case <-s.ended:
		ended = "main returned (the process would exit)"
	default:
	}
	var pages []string
	for id, sc := range s.screens {
		pages = append(pages, fmt.Sprintf("%s (%d nodes)", id, len(sc.Body)))
	}
	return fmt.Sprintf("The app: %s; its pages: %v; media.list calls %d, media.list@2 calls %d; its connection: %v; its log: %q",
		ended, pages, s.v1, len(s.calls), s.gone, s.logs.String())
}

func (s *libShell) offsets() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []int
	for _, c := range s.calls {
		if c.Limit != ui.MediaPageMax {
			s.t.Errorf("a page of %d asked for, want %d", c.Limit, ui.MediaPageMax)
		}
		out = append(out, c.Offset)
	}
	return out
}

// bigLibrary is n tracks in deep folders with long titles, as albums
// copied from a computer can be.
func bigLibrary(n int) []ui.MediaItem {
	lib := make([]ui.MediaItem, n)
	for i := range lib {
		artist := fmt.Sprintf("The Long-Named Orchestra and Choir of Somewhere %d", i/200)
		album := fmt.Sprintf("Complete Recordings, Volume %d (Remastered Deluxe Edition)", i/20)
		folder := artist + "/" + album + " [FLAC 24-96]/Disc 1"
		title := fmt.Sprintf("%02d Movement %d: Allegro ma non troppo, un poco maestoso (live, take %d)", i%20+1, i, i)
		lib[i] = ui.MediaItem{ID: "music:" + folder + "/" + title + ".flac", Kind: ui.MediaAudio, Title: title, Artist: artist,
			Album: album, AlbumArtist: artist, Folder: folder, Number: i%20 + 1, Format: "FLAC 24/96", Quality: "24/96",
			Codec: "FLAC", Rate: 96000, Bits: 24, Channels: 2, Lossless: true, LenMS: 300000}
	}
	return lib
}

func shortLibrary(n int) []ui.MediaItem {
	lib := make([]ui.MediaItem, n)
	for i := range lib {
		lib[i] = ui.MediaItem{ID: fmt.Sprintf("music:%04d.flac", i), Kind: ui.MediaAudio, Title: fmt.Sprintf("Track %d", i), LenMS: 1000}
	}
	return lib
}

// shows checks the home page lists lib in its order, cut as a page is
// (ui.MaxScreenNodes), with no track twice.
func showsInOrder(t *testing.T, home ui.Screen, lib []ui.MediaItem) {
	t.Helper()
	want := len(lib)
	if want > ui.MaxScreenNodes {
		want = ui.MaxScreenNodes - 1
		if n := len(home.Body); n != ui.MaxScreenNodes || home.Body[n-1].Text != tr.T("The first %d of %d tracks: the others are under Albums, Artists and Folders", want, len(lib)) {
			t.Fatalf("%d nodes, the last %+v", n, home.Body[n-1])
		}
	} else if len(home.Body) != want {
		t.Fatalf("%d nodes on the home page, want %d", len(home.Body), want)
	}
	for i := range want {
		if home.Body[i].ID != "t:"+lib[i].ID {
			t.Fatalf("node %d is %s, want %s", i, home.Body[i].ID, lib[i].ID)
		}
	}
}

// A library whose media.list answer is past the longest message an app
// reads (wire.MaxLine). Version 1 answered it in one message, which the
// SDK cannot read: its reader stopped there, Music never showed a page and
// handled nothing more. Page by page, the first page shows as soon as it
// comes and the others follow in order, each asked for once.
func TestLargeLibrary(t *testing.T) {
	lib := bigLibrary(6000)
	raw, _ := json.Marshal(lib)
	if len(raw) <= wire.MaxLine {
		t.Fatalf("the library's media.list answer is %d bytes, within wire.MaxLine", len(raw))
	}
	t.Logf("%d tracks, %d bytes in one media.list answer (wire.MaxLine %d)", len(lib), len(raw), wire.MaxLine)
	s := newLibShell(t, lib)
	s.before = func(n int, _ ui.MediaListArgs) {
		if n == 1 {
			s.waited("the first page on screen before the second is answered", func() bool { _, ok := s.screen("list"); return ok })
		}
	}
	s.start()
	s.until("the whole library on the home page", func() bool {
		home, ok := s.screen("list")
		return ok && len(home.Body) == ui.MaxScreenNodes && strings.Contains(home.Body[ui.MaxScreenNodes-1].Text, strconv.Itoa(len(lib)))
	})
	home, _ := s.screen("list")
	showsInOrder(t, home, lib)
	var want []int
	for o := 0; o < len(lib); o += ui.MediaPageMax {
		want = append(want, o)
	}
	time.Sleep(100 * time.Millisecond)
	got := s.offsets()
	s.mu.Lock()
	defer s.mu.Unlock()
	if as := s.firstAs["list"]; as != ui.MsgReset {
		t.Errorf("the home page came as %s, want %s", as, ui.MsgReset)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) || s.v1 != 0 {
		t.Errorf("pages asked for at %v (and %d version 1 calls), want %v", got, s.v1, want)
	}
}

// Libraries of one page, less than one, and a whole number of pages: each
// page asked for once, no empty page after the last.
func TestLibraryPages(t *testing.T) { libraryPages(t, 0) }

// Foreground can reach the app a while after start. The test's Shell
// answered meanwhile, the start's load ended before foreground came and
// foreground read the library again ([0 0]); the Shell's answers come
// behind both, so the start's load stays the only one.
func TestLibraryPagesForegroundLate(t *testing.T) { libraryPages(t, 200*time.Millisecond) }

func libraryPages(t *testing.T, gap time.Duration) {
	for _, c := range []struct {
		n     int
		pages []int
	}{
		{3, []int{0}},
		{ui.MediaPageMax, []int{0}},
		{2 * ui.MediaPageMax, []int{0, ui.MediaPageMax}},
		{0, []int{0}},
	} {
		t.Run(strconv.Itoa(c.n), func(t *testing.T) {
			lib := shortLibrary(c.n)
			s := newLibShell(t, lib)
			s.gap = gap
			s.start()
			s.until("the library on the home page", func() bool {
				home, ok := s.screen("list")
				return ok && (len(home.Body) == min(c.n, ui.MaxScreenNodes) || c.n == 0)
			})
			time.Sleep(100 * time.Millisecond)
			if c.n > 0 {
				home, _ := s.screen("list")
				showsInOrder(t, home, lib)
			}
			if got := s.offsets(); fmt.Sprint(got) != fmt.Sprint(c.pages) {
				t.Errorf("pages asked for at %v, want %v", got, c.pages)
			}
		})
	}
}

// A track added or deleted while the pages are read moves what the next
// offset holds: the read starts again from the first page, once, and ends
// with the library as it is, no track twice. Changed again, it reads on
// without starting over, skipping what it has: it still ends, with no
// track twice.
func TestLibraryChangesWhileRead(t *testing.T) {
	lib := shortLibrary(700)
	added := ui.MediaItem{ID: "music:added.flac", Kind: ui.MediaAudio, Title: "Added", LenMS: 1000}
	again := ui.MediaItem{ID: "music:again.flac", Kind: ui.MediaAudio, Title: "Again", LenMS: 1000}
	for _, c := range []struct {
		name   string
		change map[int]func([]ui.MediaItem) []ui.MediaItem
		want   []ui.MediaItem
		pages  []int
	}{
		{"added", map[int]func([]ui.MediaItem) []ui.MediaItem{
			1: func(l []ui.MediaItem) []ui.MediaItem { return append([]ui.MediaItem{added}, l...) },
		}, append([]ui.MediaItem{added}, lib...), []int{0, 500, 0, 500}},
		{"deleted", map[int]func([]ui.MediaItem) []ui.MediaItem{
			1: func(l []ui.MediaItem) []ui.MediaItem { return l[1:] },
		}, lib[1:], []int{0, 500, 0, 500}},
		{"twice", map[int]func([]ui.MediaItem) []ui.MediaItem{
			1: func(l []ui.MediaItem) []ui.MediaItem { return append([]ui.MediaItem{added}, l...) },
			3: func(l []ui.MediaItem) []ui.MediaItem { return append([]ui.MediaItem{again}, l...) },
		}, append([]ui.MediaItem{added}, lib...), []int{0, 500, 0, 500}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newLibShell(t, lib)
			s.before = func(n int, _ ui.MediaListArgs) {
				if f := c.change[n]; f != nil {
					s.mu.Lock()
					s.lib = f(s.lib)
					s.mu.Unlock()
				}
			}
			s.start()
			s.until("the changed library on the home page", func() bool {
				home, ok := s.screen("list")
				return ok && len(home.Body) == len(c.want) && home.Body[0].ID == "t:"+c.want[0].ID
			})
			time.Sleep(100 * time.Millisecond)
			home, _ := s.screen("list")
			showsInOrder(t, home, c.want)
			if got := s.offsets(); fmt.Sprint(got) != fmt.Sprint(c.pages) {
				t.Errorf("pages asked for at %v, want %v", got, c.pages)
			}
		})
	}
}
