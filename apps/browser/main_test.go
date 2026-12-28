package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
	"github.com/kario-os/kario/ui"
)

// A page that did not open says so in the title instead of loading for
// ever, and is not kept as visited; the next one that loads is.
func TestPageNotOpened(t *testing.T) {
	b := &browser{app: &sdk.App{DataDir: t.TempDir()}}
	onPage(b, "https://bing.com")
	b.pageEvent(ui.WebState{Screen: "page", Node: "p1", URL: "https://bing.com", Error: "no web view"})
	if got, want := b.pageScreen().Title, tr.T("Cannot open · %s", "bing.com"); got != want {
		t.Fatalf("title %q, want %q", got, want)
	}
	if len(b.History) != 0 {
		t.Fatalf("history %+v, want the page not kept", b.History)
	}
	b.pageEvent(ui.WebState{Screen: "page", Node: "p1", URL: "https://bing.com/", Title: "Bing"})
	if got := b.pageScreen().Title; got != "Bing" {
		t.Fatalf("title %q after the page loaded", got)
	}
	if len(b.History) != 1 || b.History[0].URL != "https://bing.com/" {
		t.Fatalf("history %+v", b.History)
	}
	if got := b.pageScreen().Body[0].A11yLabel; got != "bing.com" {
		t.Fatalf("the screen reader calls the page %q", got)
	}
}

// onPage has b show u as its one page, p1, loading.
func onPage(b *browser, u string) {
	b.pages = []*page{{id: 1, src: u, state: ui.WebState{URL: u, Loading: true}, live: true}}
	b.cur, b.nextID = b.pages[0], 1
}

// A shared link opens its address alone: the share sheet hands its title
// over on the next line, and the browser opened the whole, the address
// with the title run on (WebKit drops the newline).
func TestSharedLinkOpensItsAddress(t *testing.T) {
	b, _, _ := running(t)
	opens := func(open func(string), arg string) string {
		got := make(chan string)
		b.app.Post(func() { open(arg); got <- b.cur.src })
		return <-got
	}
	if got := opens(b.start, "share:link:https://example.com/a?b=1\nA title"); got != "https://example.com/a?b=1" {
		t.Errorf("started with a shared link, the browser opened %q", got)
	}
	if got := opens(b.opened, "share:link:https://example.com/c\nC"); got != "https://example.com/c" {
		t.Errorf("a link shared with the running browser opened %q", got)
	}
	if got := opens(b.opened, "open:https://example.com/d"); got != "https://example.com/d" {
		t.Errorf("an NFC tag's link opened %q", got)
	}
}

// The bookmarks outlive a write that fails midway, and a file cut short
// (the power going) is read from its copy.
func TestBookmarksKeptWhole(t *testing.T) {
	b := &browser{app: &sdk.App{DataDir: t.TempDir()}}
	b.Bookmarks = []entry{{URL: "https://a.example/", Title: "A"}}
	b.save()
	b.History = []entry{{URL: "https://b.example/", Title: "B"}}
	statefiletest.FailPast(t, 16, b.save)
	got := &browser{app: b.app}
	if got.load(); len(got.Bookmarks) != 1 || len(got.History) != 0 {
		t.Fatalf("after a failed write: %+v %+v", got.Bookmarks, got.History)
	}
	b.save()
	if err := os.Truncate(b.path(), 20); err != nil {
		t.Fatal(err)
	}
	got = &browser{app: b.app}
	if got.load(); len(got.Bookmarks) != 1 || len(got.History) != 1 {
		t.Fatalf("cut short: %+v %+v, want them from the copy", got.Bookmarks, got.History)
	}
}

// Bookmarks in a directory whose key is not in the kernel read as locked
// (statefile.ErrLocked): none are shown, and nothing is written over them.
// Before, they read as none and the next visit was written over them.
func TestBookmarksLocked(t *testing.T) {
	b := &browser{app: &sdk.App{DataDir: t.TempDir()}}
	statefiletest.Encrypt(t, map[string]statefile.Crypt{b.app.DataDir: statefile.Locked})
	b.load()
	b.Bookmarks = []entry{{URL: "https://a.example/", Title: "A"}}
	b.save()
	for _, p := range []string{b.path(), b.path() + statefile.Bak} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s written: %v", p, err)
		}
	}
}

// A visit or a bookmark the full disk did not let the browser write has the
// system say so (storage.full): a visit the first time since a write went
// through, a bookmark each time, and then not "Added to the bookmarks";
// what was not written goes with the next write.
func TestStorageFullTold(t *testing.T) {
	var full atomic.Bool
	defer func(w func(string, []byte, fs.FileMode) error) { writeKeep = w }(writeKeep)
	write := writeKeep
	writeKeep = func(p string, data []byte, perm fs.FileMode) error {
		if full.Load() {
			return &fs.PathError{Op: "write", Path: p, Err: syscall.ENOSPC}
		}
		return write(p, data, perm)
	}
	b, shell, msgs := running(t)
	const said = "Storage full: free some space"
	visit := func(u string) {
		onPage(b, u)
		b.pageEvent(ui.WebState{Screen: "page", Node: "p1", URL: u, Title: u})
	}
	answer := func(res ui.StorageFullRes) {
		t.Helper()
		req := until(t, msgs, "the full disk not told", func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapStorageFull })
		data, _ := json.Marshal(res)
		_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: data})
	}
	// toasts: the toasts up to the "mark" one; a storage.full asked before
	// it fails the test (why).
	toasts := func(why string) (got []string) {
		t.Helper()
		until(t, msgs, "no mark", func(m ui.Msg) bool {
			if m.T == ui.MsgReq && m.Cap == ui.CapStorageFull {
				t.Fatal(why)
			}
			if m.T == ui.MsgToast && m.Text != "mark" {
				got = append(got, m.Text)
			}
			return m.T == ui.MsgToast && m.Text == "mark"
		})
		return got
	}

	full.Store(true)
	b.app.Post(func() { visit("https://a.example/"); b.app.Toast("mark") })
	answer(ui.StorageFullRes{Text: said})
	if got := toasts("asked twice"); !slices.Equal(got, []string{said}) {
		t.Fatalf("toasts %q, want the system's sentence", got)
	}
	b.app.Post(func() { visit("https://b.example/"); b.app.Toast("mark") })
	if got := toasts("a second visit told again while still full"); len(got) != 0 {
		t.Fatalf("toasts %q", got)
	}

	told := make(chan bool, 1)
	b.app.Post(func() {
		b.Bookmarks = append(b.Bookmarks, entry{URL: "https://b.example/", Title: "B"})
		told <- b.keep(true)
		b.app.Toast("mark")
	})
	answer(ui.StorageFullRes{Shown: true})
	got := toasts("asked twice")
	if wasTold := <-told; len(got) != 0 || !wasTold {
		t.Fatalf("a bookmark not written over the system's dialog: toasts %q, told %v", got, wasTold)
	}

	full.Store(false)
	b.app.Post(func() { visit("https://c.example/"); b.app.Toast("mark") })
	toasts("asked once there was room")
	kept := &browser{app: &sdk.App{DataDir: b.app.DataDir}}
	if kept.load(); len(kept.Bookmarks) != 1 || len(kept.History) != 3 {
		t.Fatalf("written: %+v %+v", kept.Bookmarks, kept.History)
	}

	full.Store(true)
	b.app.Post(func() { visit("https://d.example/"); b.app.Toast("mark") })
	answer(ui.StorageFullRes{Text: said})
	if got := toasts("asked twice"); !slices.Equal(got, []string{said}) {
		t.Fatalf("full again after a write went through: toasts %q", got)
	}
	done := make(chan struct{})
	b.app.Post(func() { close(done) })
	<-done
}
