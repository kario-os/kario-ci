package main

import (
	"os"
	"testing"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/statefile/statefiletest"
	"github.com/kario-os/kario/ui"
)

// A page that did not open says so in the title instead of loading for
// ever, and is not kept as visited; the next one that loads is.
func TestPageNotOpened(t *testing.T) {
	b := &browser{app: &sdk.App{DataDir: t.TempDir()}}
	b.url, b.page = "https://bing.com", ui.WebState{URL: "https://bing.com", Loading: true}
	b.webEvent(ui.WebState{Screen: "page", Node: "page", URL: "https://bing.com", Error: "no web view"})
	if got, want := b.pageScreen().Title, tr.T("Cannot open · %s", "bing.com"); got != want {
		t.Fatalf("title %q, want %q", got, want)
	}
	if len(b.History) != 0 {
		t.Fatalf("history %+v, want the page not kept", b.History)
	}
	b.webEvent(ui.WebState{Screen: "page", Node: "page", URL: "https://bing.com/", Title: "Bing"})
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
