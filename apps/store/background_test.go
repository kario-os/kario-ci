package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk/sdktest"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// notesPkg is notes 1.2's package as the fake backend serves it.
var notesPkg = []byte("notes 1.2")

// fakeBackend is the store's backend: each catalogue it hands out is issued
// after the one before (the real one signs it with the time it answers at),
// with notes 1.2 in it; the takedowns (none); notes 1.2's package.
type fakeBackend struct {
	mu sync.Mutex
	// issued: the last catalogue's; out: those handed out the system has
	// not checked yet, most: the most at once; seen: the newest the system
	// accepted, checked: closed (and replaced) whenever it accepts one.
	issued, seen int64
	out, most    int
	checked      chan struct{}
	// hold: the next catalogue is answered once the system accepted a
	// later one, or after holdFor (no other was asked for meanwhile).
	hold bool
	// refuse: the system refuses every catalogue with this.
	refuse string
	// pkg: notes 1.2's package (none: notesPkg); serve answers its
	// download (none: the whole package at once).
	pkg   []byte
	serve http.HandlerFunc
}

const holdFor = time.Second

func (b *fakeBackend) notes() ([]byte, http.HandlerFunc) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pkg == nil {
		return notesPkg, b.serve
	}
	return b.pkg, b.serve
}

func (b *fakeBackend) catalogue(w http.ResponseWriter, _ *http.Request) {
	b.mu.Lock()
	b.issued++
	n, hold := b.issued, b.hold
	b.hold = false
	b.out++
	b.most = max(b.most, b.out)
	b.mu.Unlock()
	for end := time.Now().Add(holdFor); hold && time.Now().Before(end); {
		b.mu.Lock()
		later, ch := b.seen > n, b.checked
		b.mu.Unlock()
		if later {
			break
		}
		select {
		case <-ch:
		case <-time.After(time.Until(end)):
		}
	}
	body, _ := b.notes()
	sum := sha256.Sum256(body)
	apps, _ := json.Marshal([]map[string]any{{"id": "com.example.notes", "name": "Notes", "version": "1.2", "developer": "Example",
		"size": len(body), "sha256": hex.EncodeToString(sum[:])}})
	_ = json.NewEncoder(w).Encode(map[string]any{"issued": n, "apps": json.RawMessage(apps)})
}

// check is the system's pkg.catalog: a catalogue issued before one it has
// accepted is refused (the Shell's checkCatalog).
func (b *fakeBackend) check(data string) (ui.CatalogRes, error) {
	var cat struct {
		Issued int64           `json:"issued"`
		Apps   json.RawMessage `json:"apps"`
	}
	if err := json.Unmarshal([]byte(data), &cat); err != nil {
		return ui.CatalogRes{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.out--
	switch {
	case b.refuse != "":
		return ui.CatalogRes{}, fmt.Errorf("%s", b.refuse)
	case cat.Issued < b.seen:
		return ui.CatalogRes{}, fmt.Errorf("the catalog is older than one already seen from store")
	}
	b.seen = cat.Issued
	close(b.checked)
	b.checked = make(chan struct{})
	return ui.CatalogRes{Store: "store", Issued: cat.Issued, Apps: cat.Apps}, nil
}

func (b *fakeBackend) stats() (seen int64, most int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.seen, b.most
}

func (b *fakeBackend) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/catalog", b.catalogue)
	mux.HandleFunc("GET /v1/revocations", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"revoked":[]}`)) })
	mux.HandleFunc("GET /v1/packages/com.example.notes/1.2", func(w http.ResponseWriter, r *http.Request) {
		body, serve := b.notes()
		if serve != nil {
			serve(w, r)
			return
		}
		_, _ = w.Write(body)
	})
	return mux
}

// fakeShell plays the system for the store app on the other end of its
// socket: notes 1.1 installed, and pkg.list answered only once every
// catalogue handed out was checked (a slower answer, as on a busy phone).
type fakeShell struct {
	t       *testing.T
	conn    *wire.Conn
	b       *fakeBackend
	msgs    chan ui.Msg
	version string
	listed  int
	held    []int
	notifs  []string
	toasts  []string
	auto    []ui.PkgArgs
	// page is the main page as last sent.
	page ui.Screen
}

func (s *fakeShell) reply(req int, data any, err error) {
	m := ui.Msg{T: ui.MsgRes, Req: req, OK: err == nil}
	if err != nil {
		m.Err = err.Error()
	} else if data != nil {
		m.Data, _ = json.Marshal(data)
	}
	if err := s.conn.Send(m); err != nil {
		s.t.Errorf("send: %v", err)
	}
}

func (s *fakeShell) listNow(req int) {
	s.listed++
	s.reply(req, []ui.PkgInfo{{ID: "com.example.notes", Name: "Notes", Version: s.version, Developer: "Example", Store: "store"}}, nil)
}

func (s *fakeShell) handle(m ui.Msg) {
	switch m.T {
	case ui.MsgHello:
		_ = s.conn.Send(ui.Msg{T: ui.MsgStart})
	case ui.MsgNotify:
		s.notifs = append(s.notifs, m.Notif.ID)
	case ui.MsgToast:
		s.toasts = append(s.toasts, m.Text)
	case ui.MsgReset, ui.MsgUpdate:
		if m.Screen != nil && m.Screen.ID == "main" {
			s.page = *m.Screen
		}
	case ui.MsgReq:
		switch m.Cap {
		case ui.CapJobSchedule, ui.CapPkgRevocations:
			s.reply(m.Req, nil, nil)
		case ui.CapAppSettings:
			s.reply(m.Req, map[string]any{}, nil)
		case ui.CapPkgList:
			s.held = append(s.held, m.Req)
		case ui.CapPkgCatalog:
			var args ui.CatalogArgs
			_ = json.Unmarshal(m.Args, &args)
			res, err := s.b.check(args.Data)
			s.reply(m.Req, res, err)
		case ui.CapPkgInstall:
			var args ui.PkgArgs
			_ = json.Unmarshal(m.Args, &args)
			s.auto = append(s.auto, args)
			s.version = "1.2"
			s.reply(m.Req, ui.PkgInfo{ID: "com.example.notes", Name: "Notes", Version: "1.2"}, nil)
		default:
			s.reply(m.Req, nil, fmt.Errorf("%s is not in this test", m.Cap))
		}
	}
	s.b.mu.Lock()
	out := s.b.out
	s.b.mu.Unlock()
	if out == 0 {
		for _, req := range s.held {
			s.listNow(req)
		}
		s.held = nil
	}
}

// until runs the system until cond holds, false after d.
func (s *fakeShell) until(d time.Duration, cond func() bool) bool {
	end := time.After(d)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !cond() {
		select {
		case m, ok := <-s.msgs:
			if !ok {
				return false
			}
			s.handle(m)
		case <-tick.C:
		case <-end:
			return false
		}
	}
	return true
}

// storeApp runs the store's main against a fake system and backend.
func storeApp(t *testing.T, b *fakeBackend) *fakeShell {
	t.Helper()
	srv := httptest.NewServer(b.handler())
	t.Cleanup(srv.Close)
	s := startStore(t, b, srv.URL)
	if !s.until(5*time.Second, func() bool { seen, _ := b.stats(); return s.listed > 0 && seen > 0 }) {
		t.Fatal("the store did not load its catalogue at start")
	}
	return s
}

// startStore runs the store's main against a fake system, with b as the
// system's checks and the store backend at url.
func startStore(t *testing.T, b *fakeBackend, url string) *fakeShell {
	t.Helper()
	b.checked = make(chan struct{})
	s := &fakeShell{t: t, conn: wire.New(sdktest.Conn(t)), b: b, msgs: make(chan ui.Msg, 64), version: "1.1"}
	t.Setenv("PHONE_APP_ID", "com.phone.store")
	t.Setenv("PHONE_DATA_DIR", t.TempDir())
	t.Setenv(ui.EnvStoreServer, url)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		main()
	}()
	go func() {
		defer close(s.msgs)
		for {
			var m ui.Msg
			if err := s.conn.Recv(&m); err != nil {
				return
			}
			s.msgs <- m
		}
	}()
	t.Cleanup(func() {
		s.conn.Close()
		<-ended
	})
	return s
}

// The store's two background jobs come due together (the system runs them in
// one wake): the takedowns' reload and the updates' must not race. When the
// catalogue issued later is checked first, the system refuses the other as
// older than one it has seen; the update must happen all the same. Before,
// each job reloaded at once, the refused catalogue emptied the page's, and
// the update found nothing to do and said nothing (r107's selftest).
func TestBackgroundUpdateAfterAnOlderCatalogue(t *testing.T) {
	b := &fakeBackend{}
	s := storeApp(t, b)
	b.mu.Lock()
	b.hold = true
	b.mu.Unlock()
	for _, id := range []string{"revocations", "updates"} {
		_ = s.conn.Send(ui.Msg{T: ui.MsgEvent, Event: ui.EventJob, Value: id})
	}
	ok := s.until(5*time.Second, func() bool { return len(s.notifs) > 0 })
	_, most := b.stats()
	if !ok {
		t.Fatalf("no background update: installs %+v, %d catalogues at once at most", s.auto, most)
	}
	sum := sha256.Sum256(notesPkg)
	if len(s.auto) != 1 || !s.auto[0].Auto || s.auto[0].SHA256 != hex.EncodeToString(sum[:]) || s.notifs[0] != "updated:com.example.notes" {
		t.Fatalf("installs %+v, notifications %q", s.auto, s.notifs)
	}
	if most != 1 {
		t.Errorf("%d catalogues were fetched at once", most)
	}
}

// syncBuffer is the log's output while the store runs.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *syncBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *syncBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// A background run that updates nothing says why in the store's log, which
// the selftest prints when a case fails.
func TestBackgroundUpdateSaysWhy(t *testing.T) {
	var logged syncBuffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	b := &fakeBackend{}
	s := storeApp(t, b)
	b.mu.Lock()
	b.refuse = "the catalog is not signed by the store"
	b.mu.Unlock()
	_ = s.conn.Send(ui.Msg{T: ui.MsgEvent, Event: ui.EventJob, Value: "updates"})
	want := "background updates: no catalogue: "
	if !s.until(5*time.Second, func() bool { return strings.Contains(logged.String(), want) }) {
		t.Fatalf("the log does not say why nothing was updated:\n%s", logged.String())
	}
	if len(s.auto) != 0 {
		t.Fatalf("installed %+v", s.auto)
	}
}
