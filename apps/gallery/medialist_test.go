package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk/sdktest"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// libShell runs the app's main against a socket the test plays the Shell
// on: it starts the app as the Shell does (start, then foreground) and
// answers media.list (version 1: a kind's whole library in one answer)
// and media.list@2 (a page of it, as shell/audio.go's mediaPage) from
// libs.
type libShell struct {
	t     *testing.T
	shell *wire.Conn
	// ended closes when main returns: the process would exit.
	ended chan struct{}
	logs  syncBuffer
	// before runs before the answer to each media.list@2 request, n of
	// its kind before it; it may change libs or wait for a page.
	before func(n int, args ui.MediaListArgs)
	// gap is the time start lets pass between start and foreground.
	gap time.Duration
	// sent closes once start has sent both. The Shell queues its answers
	// behind them (shell/core.go appStart), so none goes before.
	sent chan struct{}

	mu      sync.Mutex
	libs    map[string][]ui.MediaItem
	v1      int
	calls   map[string][]int
	screens map[string]ui.Screen
	// history: each page as the app sent it, in order.
	history map[string][]ui.Screen
	firstAs map[string]string
	// sentAs: the message of each page's history; stack: the pages the
	// system holds, by ID; focus, focusAt: the node with the focus on each
	// page and its index, as the system keeps it (focusAfter).
	sentAs  map[string][]string
	stack   []string
	focus   map[string]string
	focusAt map[string]int
	gone    error
	pong    bool
	// declined: media.delete's error, as the user saying no to the
	// system's confirmation ("" deletes); deletes: the media.delete
	// requests answered.
	declined string
	deletes  int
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

func newLibShell(t *testing.T, photos, videos []ui.MediaItem) *libShell {
	return &libShell{t: t, libs: map[string][]ui.MediaItem{ui.MediaImage: photos, ui.MediaVideo: videos}, calls: map[string][]int{},
		ended: make(chan struct{}), sent: make(chan struct{}), screens: map[string]ui.Screen{}, history: map[string][]ui.Screen{}, firstAs: map[string]string{},
		sentAs: map[string][]string{}, focus: map[string]string{}, focusAt: map[string]int{}}
}

func (s *libShell) start() {
	t := s.t
	t.Helper()
	s.shell = wire.New(sdktest.Conn(t))
	t.Cleanup(func() { s.shell.Close() })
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
				s.history[m.Screen.ID] = append(s.history[m.Screen.ID], *m.Screen)
				if s.firstAs[m.Screen.ID] == "" {
					s.firstAs[m.Screen.ID] = m.T
				}
				s.paged(m.T, *m.Screen)
				s.mu.Unlock()
			}
		case ui.MsgPop:
			if top := s.pop(); top != "" {
				_ = s.shell.Send(ui.Msg{T: ui.MsgPopped, ScreenID: top})
			}
		}
	}
}

// paged keeps what page message t of sc does to the system's stack and
// focus (s.mu held).
func (s *libShell) paged(t string, sc ui.Screen) {
	switch n := len(s.stack); {
	case t == ui.MsgReset || t == ui.MsgReplace && n == 0:
		s.stack = []string{sc.ID}
	case t == ui.MsgPush:
		s.stack = append(s.stack, sc.ID)
	case t == ui.MsgReplace:
		s.stack[n-1] = sc.ID
	}
	s.sentAs[sc.ID] = append(s.sentAs[sc.ID], t)
	s.focus[sc.ID], s.focusAt[sc.ID] = focusAfter(t, sc, s.focus[sc.ID], s.focusAt[sc.ID])
}

// focusAfter is the focus of page sc as message t sent it, was (at index
// at) the focus before, as shell/core.go has it: a new page's (newView) is
// its Focus, else its first focusable node; an update's (View.replace)
// stays on its node, else goes to the one that came to its place.
func focusAfter(t string, sc ui.Screen, was string, at int) (string, int) {
	var fs []int
	for i, n := range sc.Body {
		if n.Focusable() && n.ID != "" {
			fs = append(fs, i)
		}
	}
	index := func(id string) int { return slices.IndexFunc(sc.Body, func(n ui.Node) bool { return n.ID == id }) }
	if t != ui.MsgUpdate && sc.Focus != "" {
		return sc.Focus, index(sc.Focus)
	}
	if len(fs) == 0 {
		return "", -1
	}
	if t != ui.MsgUpdate {
		return sc.Body[fs[0]].ID, fs[0]
	}
	if i := index(was); i >= 0 && slices.Contains(fs, i) {
		return was, i
	}
	for _, i := range fs {
		if i >= at {
			return sc.Body[i].ID, i
		}
	}
	return sc.Body[fs[len(fs)-1]].ID, fs[len(fs)-1]
}

// pop takes the top page off the system's stack, as Back does, and
// returns its ID ("" on the first page).
func (s *libShell) pop() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.stack)
	if n < 2 {
		return ""
	}
	top := s.stack[n-1]
	s.stack = s.stack[:n-1]
	return top
}

func (s *libShell) serve(m ui.Msg) {
	var out any
	err := ""
	switch m.Cap {
	case ui.CapMediaList:
		var args ui.MediaArgs
		_ = json.Unmarshal(m.Args, &args)
		s.mu.Lock()
		s.v1++
		out = append([]ui.MediaItem{}, s.libs[args.Kind]...)
		s.mu.Unlock()
	case ui.CapMediaList2:
		var args ui.MediaListArgs
		_ = json.Unmarshal(m.Args, &args)
		s.mu.Lock()
		n := len(s.calls[args.Kind])
		s.calls[args.Kind] = append(s.calls[args.Kind], args.Offset)
		s.mu.Unlock()
		if args.Limit != ui.MediaPageMax {
			s.t.Errorf("a page of %d asked for, want %d", args.Limit, ui.MediaPageMax)
		}
		if s.before != nil {
			s.before(n, args)
		}
		s.mu.Lock()
		lib, ok := s.libs[args.Kind]
		out = mediaPage(lib, args)
		s.mu.Unlock()
		if !ok || args.Offset < 0 || args.Limit < 0 || args.Limit > ui.MediaPageMax {
			out, err = nil, fmt.Sprintf("bad arguments %s", m.Args)
		}
	case ui.CapMediaDelete:
		var args ui.MediaArgs
		_ = json.Unmarshal(m.Args, &args)
		s.mu.Lock()
		if err = s.declined; err == "" {
			for kind, lib := range s.libs {
				s.libs[kind] = slices.DeleteFunc(slices.Clone(lib), func(it ui.MediaItem) bool { return it.ID == args.ID })
			}
		}
		s.mu.Unlock()
	default:
		err = "not in this test"
	}
	data, _ := json.Marshal(out)
	<-s.sent
	_ = s.shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: err == "", Err: err, Data: data})
	if m.Cap == ui.CapMediaDelete {
		s.mu.Lock()
		s.deletes++
		s.mu.Unlock()
	}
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
	return fmt.Sprintf("The app: %s; its pages: %v; media.list calls %d, media.list@2 calls %v; its connection: %v; its log: %q",
		ended, pages, s.v1, s.calls, s.gone, s.logs.String())
}

const base = int64(1764000000)

// bigAlbum is n photos with long names, newest first as the system lists
// them.
func bigAlbum(n int) []ui.MediaItem {
	lib := make([]ui.MediaItem, n)
	for i := range lib {
		lib[i] = ui.MediaItem{ID: fmt.Sprintf("media:p%d", n-i), Kind: ui.MediaImage, W: 4000, H: 3000, Size: 3500000, Mime: "image/jpeg",
			Title: fmt.Sprintf("IMG_%05d by the lake with the whole family, the second week, in the evening light", n-i), At: base - int64(i)*60}
	}
	return lib
}

func clips(n int) []ui.MediaItem {
	lib := make([]ui.MediaItem, n)
	for i := range lib {
		lib[i] = ui.MediaItem{ID: fmt.Sprintf("media:v%d", n-i), Kind: ui.MediaVideo, Title: fmt.Sprintf("Clip %d", n-i), LenMS: 15000,
			Mime: "video/webm", At: base + int64(n-i)*90 - 30*60}
	}
	return lib
}

// gridInOrder checks the grid opens on the newest photos and videos,
// newest first, its first page of them (gridPage) and a line for the rest,
// with nothing twice.
func gridInOrder(t *testing.T, grid ui.Screen, photos, videos []ui.MediaItem) {
	t.Helper()
	all := append(append([]ui.MediaItem{}, photos...), videos...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].At > all[j].At })
	if grid.Title != tr.T("Pictures (%d)", len(all)) {
		t.Fatalf("title %q, want %q", grid.Title, tr.T("Pictures (%d)", len(all)))
	}
	want := len(all)
	if want > gridPage {
		want = gridPage
		if n := len(grid.Body); n != want+1 || grid.Body[n-1].ID != afterID(len(all)-want) {
			t.Fatalf("%d nodes, the last %+v", n, grid.Body[n-1])
		}
	} else if len(grid.Body) != want {
		t.Fatalf("%d tiles, want %d", len(grid.Body), want)
	}
	for i := range want {
		if grid.Body[i].ID != all[i].ID {
			t.Fatalf("tile %d is %s, want %s", i, grid.Body[i].ID, all[i].ID)
		}
	}
}

func (s *libShell) offsets(kind string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprint(s.calls[kind])
}

func pages(n int) string {
	out := []int{0}
	for o := ui.MediaPageMax; o < n; o += ui.MediaPageMax {
		out = append(out, o)
	}
	return fmt.Sprint(out)
}

// An album whose media.list answer is past the longest message an app
// reads (wire.MaxLine). Version 1 answered it in one message, which the
// SDK cannot read: its reader stopped there, Run returned and the gallery
// quit without a page. Page by page, the grid shows once the first page of
// photos and of videos are in, as the two answers were, and the rest
// follows in order, each page asked for once.
func TestLargeAlbum(t *testing.T) {
	photos, videos := bigAlbum(24000), clips(3)
	raw, _ := json.Marshal(photos)
	if len(raw) <= wire.MaxLine {
		t.Fatalf("the photos' media.list answer is %d bytes, within wire.MaxLine", len(raw))
	}
	t.Logf("%d photos, %d bytes in one media.list answer (wire.MaxLine %d)", len(photos), len(raw), wire.MaxLine)
	s := newLibShell(t, photos, videos)
	s.before = func(n int, args ui.MediaListArgs) {
		if n == 1 && args.Kind == ui.MediaImage {
			s.waited("the grid on screen before the photos' second page is answered", func() bool { _, ok := s.screen("list"); return ok })
		}
	}
	s.start()
	s.until("the whole album in the grid", func() bool {
		grid, ok := s.screen("list")
		return ok && strings.Contains(grid.Title, strconv.Itoa(len(photos)+len(videos)))
	})
	grid, _ := s.screen("list")
	gridInOrder(t, grid, photos, videos)
	time.Sleep(100 * time.Millisecond)
	if got := s.offsets(ui.MediaImage); got != pages(len(photos)) {
		t.Errorf("photo pages asked for at %v, want %v", got, pages(len(photos)))
	}
	if got := s.offsets(ui.MediaVideo); got != "[0]" {
		t.Errorf("video pages asked for at %v, want [0]", got)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.firstAs["list"] != ui.MsgReset || s.v1 != 0 {
		t.Errorf("the grid came as %s, and %d version 1 calls", s.firstAs["list"], s.v1)
	}
}

// Albums of one page, less than one, and a whole number of pages: each
// page asked for once, no empty page after the last.
func TestAlbumPages(t *testing.T) { albumPages(t, 0) }

// Foreground can reach the app a while after start. The test's Shell
// answered meanwhile, the start's load ended before foreground came and
// foreground read the album again ([0 0]); the Shell's answers come
// behind both, so the start's load stays the only one.
func TestAlbumPagesForegroundLate(t *testing.T) { albumPages(t, 200*time.Millisecond) }

func albumPages(t *testing.T, gap time.Duration) {
	for _, n := range []int{0, 3, ui.MediaPageMax, 2 * ui.MediaPageMax} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			photos, videos := bigAlbum(n), clips(1)
			s := newLibShell(t, photos, videos)
			s.gap = gap
			s.start()
			s.until("the album in the grid", func() bool {
				grid, ok := s.screen("list")
				return ok && grid.Title == tr.T("Pictures (%d)", n+1)
			})
			time.Sleep(100 * time.Millisecond)
			grid, _ := s.screen("list")
			gridInOrder(t, grid, photos, videos)
			if got := s.offsets(ui.MediaImage); got != pages(n) {
				t.Errorf("photo pages asked for at %v, want %v", got, pages(n))
			}
		})
	}
}

// A photo added or deleted while the pages are read moves what the next
// offset holds: the read starts again from the first page, once, and ends
// with the album as it is, nothing twice. Changed again, it reads on
// without starting over, skipping what it has: it still ends, with
// nothing twice.
func TestAlbumChangesWhileRead(t *testing.T) {
	photos := bigAlbum(700)
	added := ui.MediaItem{ID: "media:added", Kind: ui.MediaImage, Title: "Added", At: base + 60}
	again := ui.MediaItem{ID: "media:again", Kind: ui.MediaImage, Title: "Again", At: base + 120}
	for _, c := range []struct {
		name   string
		change map[int]func([]ui.MediaItem) []ui.MediaItem
		want   []ui.MediaItem
	}{
		{"added", map[int]func([]ui.MediaItem) []ui.MediaItem{
			1: func(l []ui.MediaItem) []ui.MediaItem { return append([]ui.MediaItem{added}, l...) },
		}, append([]ui.MediaItem{added}, photos...)},
		{"deleted", map[int]func([]ui.MediaItem) []ui.MediaItem{
			1: func(l []ui.MediaItem) []ui.MediaItem { return l[1:] },
		}, photos[1:]},
		{"twice", map[int]func([]ui.MediaItem) []ui.MediaItem{
			1: func(l []ui.MediaItem) []ui.MediaItem { return append([]ui.MediaItem{added}, l...) },
			3: func(l []ui.MediaItem) []ui.MediaItem { return append([]ui.MediaItem{again}, l...) },
		}, append([]ui.MediaItem{added}, photos...)},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newLibShell(t, photos, nil)
			s.before = func(n int, args ui.MediaListArgs) {
				if f := c.change[n]; f != nil && args.Kind == ui.MediaImage {
					s.mu.Lock()
					s.libs[ui.MediaImage] = f(s.libs[ui.MediaImage])
					s.mu.Unlock()
				}
			}
			s.start()
			s.until("the changed album in the grid", func() bool {
				grid, ok := s.screen("list")
				return ok && grid.Title == tr.T("Pictures (%d)", len(c.want))
			})
			time.Sleep(100 * time.Millisecond)
			grid, _ := s.screen("list")
			gridInOrder(t, grid, c.want, nil)
			if got := s.offsets(ui.MediaImage); got != "[0 500 0 500]" {
				t.Errorf("photo pages asked for at %v, want [0 500 0 500]", got)
			}
		})
	}
}
