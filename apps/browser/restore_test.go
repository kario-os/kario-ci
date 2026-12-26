package main

import (
	"io/fs"
	"os"
	"slices"
	"testing"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/statefile/statefiletest"
	"github.com/kario-os/kario/ui"
)

// A page let go of opens again where it was scrolled to (14 §5): its node's
// Scroll is where the page last said it rested, kept while it opens again
// and has not loaded (or did not), the page's own once it has, so a page
// read at its top opens at its top. A scroll alone does not redraw the page
// screen.
func TestPageLetGoOpensWhereItWas(t *testing.T) {
	b, _, msgs := running(t)
	on(b, func() { b.start("open:https://a.example/") })
	if n := pageWith(t, msgs, "the page not pushed", shows("p1")).Body[0]; n.Scroll != 0 {
		t.Fatalf("a new page opens %d px down", n.Scroll)
	}
	const u = "https://a.example/long"
	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: u, Title: "A"})
	pageWith(t, msgs, "the page loaded not shown", func(s ui.Screen) bool { return s.Title == "A" })
	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: u, Title: "A", Scroll: 1200})
	b.app.Post(func() { b.app.Toast("mark") })
	sent(t, msgs, "no mark", func(m ui.Msg) bool {
		if (m.T == ui.MsgUpdate || m.T == ui.MsgPush) && m.Screen != nil && m.Screen.ID == "page" {
			t.Fatalf("a scroll alone redrew the page screen: %+v", m.Screen)
		}
		return m.T == ui.MsgToast && m.Text == "mark"
	})

	// again lets go of every page (the page screen gone) and opens p1 again
	// from the list: its node.
	again := func(why string) ui.Node {
		t.Helper()
		on(b, func() { b.popped("page") })
		act(b, "home", "url", "pages", nil)
		listed(t, msgs, "no list of pages")
		act(b, "pages", "p1", ui.ActionOpen, nil)
		return sent(t, msgs, why, func(m ui.Msg) bool { return m.T == ui.MsgPush && m.Screen.ID == "page" }).Screen.Body[0]
	}
	if n := again("the page let go of not opened again"); n.Src != u || n.Scroll != 1200 {
		t.Fatalf("the page let go of opened at %q %d px down, want %q where it was, 1200", n.Src, n.Scroll, u)
	}
	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: u, Title: "A", Loading: true})
	if n := again("not opened again while loading"); n.Scroll != 1200 {
		t.Fatalf("let go of while it opened again, it opened %d px down, want 1200", n.Scroll)
	}
	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: u, Title: "A", Error: "no network"})
	if n := again("not opened again after it did not open"); n.Scroll != 1200 {
		t.Fatalf("not opened, it opened again %d px down, want 1200", n.Scroll)
	}
	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: u, Title: "A"})
	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: u, Title: "A", Scroll: 1500})
	if n := again("not opened again once read on"); n.Scroll != 1500 {
		t.Fatalf("read on to 1500, it opened again %d px down", n.Scroll)
	}
	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: u, Title: "A"})
	if n := again("not opened again once read at its top"); n.Scroll != 0 {
		t.Fatalf("loaded at its top, it opened again %d px down", n.Scroll)
	}
}

// The open pages outlive the browser (14 §5): browser.json keeps each one's
// address, title, opener and where it was scrolled to; the browser started
// again lists them let go of, nothing loading until one is chosen, which
// opens where it was. A page that is not the web's is not read back.
func TestPagesKept(t *testing.T) {
	b, _, msgs := running(t)
	was := &browser{app: &sdk.App{DataDir: b.app.DataDir}}
	was.pages = []*page{
		{id: 2, src: "https://a.example/", state: ui.WebState{URL: "https://a.example/x", Title: "A", Scroll: 900}, live: true},
		{id: 3, src: "file:///etc/passwd", state: ui.WebState{URL: "file:///etc/passwd"}},
		{id: 5, src: "https://b.example/", state: ui.WebState{URL: "https://b.example/", Title: "B", Loading: true, Scroll: 40}, opener: 2, live: true},
	}
	was.cur, was.nextID = was.pages[2], 5
	was.save()

	on(b, func() {
		b.load()
		b.start("")
	})
	home := until(t, msgs, "the start page not shown", func(m ui.Msg) bool { return m.T == ui.MsgReset }).Screen
	if a := actionOf(*home, "pages"); home.ID != "home" || a == nil || a.Label != "Pages (2)" {
		t.Fatalf("started again, the start page's menu is %+v", home.Actions)
	}
	b.app.Post(func() { b.app.Toast("mark") })
	until(t, msgs, "no mark", func(m ui.Msg) bool { return m.T == ui.MsgToast && m.Text == "mark" })

	act(b, "home", "url", "pages", nil)
	l := listed(t, msgs, "no list of pages")
	if len(l.Body) != 2 || l.Body[0].ID != "p2" || l.Body[0].Title != "A" || l.Body[1].ID != "p5" || l.Body[1].Title != "B" || l.Focus != "" {
		t.Fatalf("the pages read back: %+v", l)
	}
	act(b, "pages", "p5", ui.ActionOpen, nil)
	s := pageWith(t, msgs, "the page chosen not shown", shows("p5"))
	if n := s.Body[0]; n.Src != "https://b.example/" || n.Scroll != 40 || len(n.Keep) != 0 {
		t.Fatalf("the page chosen: %+v", n)
	}
	act(b, "page", "p5", "pages", nil)
	listed(t, msgs, "no list of pages")
	act(b, "pages", "p2", ui.ActionOpen, nil)
	s = pageWith(t, msgs, "the other page not shown", shows("p2"))
	if n := s.Body[0]; n.Src != "https://a.example/x" || n.Scroll != 900 || !slices.Equal(n.Keep, []string{"p5"}) {
		t.Fatalf("the other page: %+v, want it where it was, the first kept", n)
	}
	act(b, "page", "p2", "pages", nil)
	listed(t, msgs, "no list of pages")
	act(b, "pages", "p5", ui.ActionOpen, nil)
	pageWith(t, msgs, "the first page not shown again", shows("p5"))
	act(b, "page", "p5", ui.ActionLeave, nil)
	pageWith(t, msgs, "closing the page did not show its opener", shows("p2"))
	act(b, "page", "p2", "newpage", nil)
	act(b, "address", "url", "go", map[string]string{"url": "c.example"})
	pageWith(t, msgs, "a new page took a number read back", shows("p6"))
}

// Where the pages are scrolled to is written as the browser leaves the
// screen or the system ends it (leaving), only when it changed since the
// last write: a scroll alone writes nothing at once.
func TestPagesWrittenAsTheBrowserLeaves(t *testing.T) {
	var writes int
	defer func(w func(string, []byte, fs.FileMode) error) { writeKeep = w }(writeKeep)
	write := writeKeep
	writeKeep = func(p string, data []byte, perm fs.FileMode) error {
		writes++
		return write(p, data, perm)
	}
	b := &browser{app: &sdk.App{DataDir: t.TempDir()}}
	onPage(b, "https://a.example/")
	b.pageEvent(ui.WebState{Screen: "page", Node: "p1", URL: "https://a.example/", Title: "A"})
	b.leaving()
	if writes != 1 {
		t.Fatalf("%d writes for a page loaded and the browser leaving, want 1 (the visit's)", writes)
	}
	b.pageEvent(ui.WebState{Screen: "page", Node: "p1", URL: "https://a.example/", Title: "A", Scroll: 640})
	if writes != 1 {
		t.Fatalf("a scroll wrote at once")
	}
	b.leaving()
	b.leaving()
	if writes != 2 {
		t.Fatalf("%d writes, want the scroll written once as the browser left", writes)
	}
	got := &browser{app: b.app}
	if got.load(); len(got.pages) != 1 || got.pages[0].state.Scroll != 640 {
		t.Fatalf("read back: %+v", got.pages)
	}
}

// Clear browsing data closes the open pages with the history (14 §5), from
// the start page and from the address bar over a page, the page screen
// going before the web view's data does; none is kept.
func TestPagesClearedWithBrowsingData(t *testing.T) {
	b, _, msgs := running(t)
	on(b, func() { b.start("open:https://a.example/") })
	pageWith(t, msgs, "the page not pushed", shows("p1"))
	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: "https://a.example/", Title: "A", Scroll: 300})
	on(b, func() { b.popped("page") })
	act(b, "home", "url", "clear", nil)
	home := sent(t, msgs, "the start page not updated", func(m ui.Msg) bool {
		return m.T == ui.MsgUpdate && m.Screen != nil && m.Screen.ID == "home" && actionOf(*m.Screen, "pages") == nil
	}).Screen
	if len(home.Body) != 2 {
		t.Fatalf("the start page after clearing: %+v", home.Body)
	}
	sent(t, msgs, "the web view's data not cleared", func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapWebControl })

	act(b, "home", "url", "go", map[string]string{"url": "b.example"})
	s := pageWith(t, msgs, "the address typed not opened", func(s ui.Screen) bool { return s.Body[0].Kind == ui.KindWeb })
	webEvent(b, ui.WebState{Screen: "page", Node: s.Body[0].ID, URL: "https://b.example/", Title: "B"})
	act(b, "page", s.Body[0].ID, "address", nil)
	sent(t, msgs, "no address bar", func(m ui.Msg) bool { return m.T == ui.MsgPush && m.Screen.ID == "address" })
	act(b, "address", "url", "clear", nil)
	reset := sent(t, msgs, "the page screen not taken away", func(m ui.Msg) bool {
		if m.T == ui.MsgReq && m.Cap == ui.CapWebControl {
			t.Fatal("the web view's data cleared before the page screen went")
		}
		return m.T == ui.MsgReset
	}).Screen
	if reset.ID != "home" || actionOf(*reset, "pages") != nil {
		t.Fatalf("after clearing from the address bar: %+v", reset)
	}
	sent(t, msgs, "the web view's data not cleared", func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapWebControl })
	got := &browser{app: &sdk.App{DataDir: b.app.DataDir}}
	got.load()
	if len(got.pages) != 0 || len(got.History) != 0 {
		t.Fatalf("kept after clearing: pages %+v, history %+v", got.pages, got.History)
	}
}

// The open pages outlive a write that fails midway, and a file cut short
// (the power going) is read from its copy, as the bookmarks are.
func TestPagesKeptWhole(t *testing.T) {
	b := &browser{app: &sdk.App{DataDir: t.TempDir()}}
	onPage(b, "https://a.example/")
	b.pages[0].state = ui.WebState{URL: "https://a.example/x", Title: "A", Scroll: 700}
	b.save()
	b.pages = append(b.pages, &page{id: 2, src: "https://b.example/", state: ui.WebState{URL: "https://b.example/", Title: "B"}, opener: 1})
	statefiletest.FailPast(t, 16, b.save)
	got := &browser{app: b.app}
	if got.load(); len(got.pages) != 1 || got.pages[0].state.Scroll != 700 {
		t.Fatalf("after a failed write: %+v", got.pages)
	}
	b.save()
	if err := os.Truncate(b.path(), 20); err != nil {
		t.Fatal(err)
	}
	got = &browser{app: b.app}
	got.load()
	if len(got.pages) != 2 || got.pages[1].opener != 1 || got.pages[1].live || got.nextID != 2 {
		t.Fatalf("cut short: %+v, want both pages from the copy, let go of", got.pages)
	}
}
