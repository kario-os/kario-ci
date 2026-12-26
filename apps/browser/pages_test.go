package main

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// on runs f on the browser's loop and waits for it.
func on(b *browser, f func()) {
	done := make(chan struct{})
	b.app.Post(func() { f(); close(done) })
	<-done
}

// pageWith is the first page screen pushed or updated that ok takes.
func pageWith(t *testing.T, msgs <-chan ui.Msg, why string, ok func(ui.Screen) bool) ui.Screen {
	t.Helper()
	return *sent(t, msgs, why, func(m ui.Msg) bool {
		return (m.T == ui.MsgPush || m.T == ui.MsgUpdate) && m.Screen != nil && m.Screen.ID == "page" && ok(*m.Screen)
	}).Screen
}

// shows: s shows page id.
func shows(id string) func(ui.Screen) bool {
	return func(s ui.Screen) bool { return len(s.Body) == 1 && s.Body[0].ID == id }
}

func actionOf(s ui.Screen, id string) *ui.Action {
	for i := range s.Actions {
		if s.Actions[i].ID == id {
			return &s.Actions[i]
		}
	}
	return nil
}

// webEvent is the Shell's "web" event with page state s.
func webEvent(b *browser, s ui.WebState) {
	raw, _ := json.Marshal(s)
	on(b, func() { b.event(ui.EventWeb, string(raw)) })
}

func act(b *browser, screen, node, action string, fields map[string]string) {
	on(b, func() { b.action(sdk.ActionEvent{Screen: screen, Node: node, Action: action, Fields: fields}) })
}

// listed is the list of pages pushed or updated next.
func listed(t *testing.T, msgs <-chan ui.Msg, why string) ui.Screen {
	t.Helper()
	return *sent(t, msgs, why, func(m ui.Msg) bool {
		return (m.T == ui.MsgPush || m.T == ui.MsgUpdate) && m.Screen != nil && m.Screen.ID == "pages"
	}).Screen
}

// The browser has more than one page (14 §5): the link the focus is on
// opens in a new page from the menu, OK held (ui.KeyLongOK, the menu's key)
// or o (a full keyboard's, hidden), the page it was opened from kept open
// under it (Keep); a new page opens from an address typed; the list of
// pages (Pages (N)) shows each one's title and site, OK shows one as it
// was, d closes one; Back at a page's first entry (ui.ActionLeave, hidden)
// closes it and shows the page it was opened from, not the one shown last;
// closing the last page shows the start page.
func TestPages(t *testing.T) {
	b, _, msgs := running(t)
	on(b, func() { b.start("open:https://a.example/") })
	s := pageWith(t, msgs, "the page not pushed", shows("p1"))
	if n := s.Body[0]; n.Kind != ui.KindWeb || n.Src != "https://a.example/" || len(n.Keep) != 0 {
		t.Fatalf("the first page: %+v", n)
	}
	if a := actionOf(s, ui.ActionLeave); a == nil || !a.Hidden {
		t.Fatalf("Back at the page's first entry is not the browser's: %+v", s.Actions)
	}
	if a := actionOf(s, "pages"); a == nil || a.Label != "Pages (1)" {
		t.Fatalf("the list of pages in the menu: %+v", a)
	}
	if actionOf(s, "linkpage") != nil {
		t.Fatal("Open in a new page offered with the focus on no link")
	}

	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: "https://a.example/", Title: "A", Link: "https://b.example/x"})
	s = pageWith(t, msgs, "the link the focus is on not offered", func(s ui.Screen) bool { return actionOf(s, "linkpage") != nil })
	if a := s.Actions[0]; a.ID != "linkpage" || a.Label != "Open in a new page" || a.Key != ui.KeyLongOK || a.Hidden {
		t.Fatalf("the menu's first entry on a link, OK held: %+v", a)
	}
	if a := s.Actions[1]; a.ID != "linkpage" || a.Key != "o" || !a.Hidden {
		t.Fatalf("o on a link, a full keyboard's, out of the menu: %+v", a)
	}
	act(b, "page", "p1", "linkpage", nil)
	s = pageWith(t, msgs, "the link not opened in a new page", shows("p2"))
	if n := s.Body[0]; n.Src != "https://b.example/x" || !slices.Equal(n.Keep, []string{"p1"}) {
		t.Fatalf("the new page: %+v, want the page it was opened from kept", n)
	}
	if a := actionOf(s, "pages"); a == nil || a.Label != "Pages (2)" {
		t.Fatalf("with two pages the menu says %+v", a)
	}
	webEvent(b, ui.WebState{Screen: "page", Node: "p2", URL: "https://b.example/x", Title: "B"})

	act(b, "page", "p2", "newpage", nil)
	addr := sent(t, msgs, "no address screen for a new page", func(m ui.Msg) bool { return m.T == ui.MsgPush && m.Screen.ID == "address" }).Screen
	if addr.Title != "New page" {
		t.Fatalf("the new page's address screen: %+v", addr)
	}
	act(b, "address", "url", "go", map[string]string{"url": "c.example"})
	sent(t, msgs, "the address screen not taken away", func(m ui.Msg) bool { return m.T == ui.MsgPop })
	s = pageWith(t, msgs, "the address typed not opened in a new page", shows("p3"))
	if n := s.Body[0]; n.Src != "https://c.example" || slices.Contains(n.Keep, "p3") || !slices.Contains(n.Keep, "p2") {
		t.Fatalf("the page typed: %+v", n)
	}
	webEvent(b, ui.WebState{Screen: "page", Node: "p3", URL: "https://c.example/", Title: "C"})

	act(b, "page", "p3", "pages", nil)
	l := listed(t, msgs, "no list of pages")
	if l.Title != "Pages (3)" || len(l.Body) != 3 || l.Focus != "p3" || l.Body[2].Trailing != "On screen" {
		t.Fatalf("the list: %+v", l)
	}
	if n := l.Body[0]; n.ID != "p1" || n.Title != "A" || n.Subtitle != "a.example" || n.Trailing != "" {
		t.Fatalf("the first page listed: %+v", n)
	}
	act(b, "pages", "p1", ui.ActionOpen, nil)
	sent(t, msgs, "the list not taken away", func(m ui.Msg) bool { return m.T == ui.MsgPop })
	s = pageWith(t, msgs, "the page chosen not shown", shows("p1"))
	if n := s.Body[0]; n.Src != "https://a.example/" || slices.Contains(n.Keep, "p1") || !slices.Contains(n.Keep, "p3") {
		t.Fatalf("the page chosen: %+v, want it as it was, the one left kept", n)
	}
	act(b, "page", "p1", "pages", nil)
	listed(t, msgs, "no list of pages")
	act(b, "pages", "p3", ui.ActionOpen, nil)
	pageWith(t, msgs, "the page chosen not shown", shows("p3"))

	act(b, "page", "p3", ui.ActionLeave, nil)
	s = pageWith(t, msgs, "Back did not close the page", func(s ui.Screen) bool { return s.Body[0].ID != "p3" })
	if n := s.Body[0]; n.ID != "p2" || slices.Contains(n.Keep, "p3") {
		t.Fatalf("after Back on a page opened from another: %+v, want the one it was opened from (p2)", n)
	}

	act(b, "page", "p2", "pages", nil)
	listed(t, msgs, "no list of pages")
	act(b, "pages", "p1", "closepage", nil)
	s = pageWith(t, msgs, "the page screen not told the page closed", func(s ui.Screen) bool { return !slices.Contains(s.Body[0].Keep, "p1") })
	if n := s.Body[0]; n.ID != "p2" || len(n.Keep) != 0 {
		t.Fatalf("after closing the other page: %+v", n)
	}
	if l := listed(t, msgs, "the list not updated"); len(l.Body) != 1 || l.Body[0].ID != "p2" || l.Title != "Pages (1)" {
		t.Fatalf("the list after closing a page: %+v", l)
	}
	on(b, func() { b.popped("pages") })

	act(b, "page", "p2", ui.ActionLeave, nil)
	home := sent(t, msgs, "closing the last page did not show the start page", func(m ui.Msg) bool { return m.T == ui.MsgReset }).Screen
	if home.ID != "home" || actionOf(*home, "pages") != nil {
		t.Fatalf("the start page with no page open: %+v", home)
	}
}

// Past livePages the page shown longest ago is let go of (out of Keep, its
// late events dropped); listed by its title, it opens again at the address
// it was last at, its title shown while it loads, and the page now shown
// longest ago goes in its place. The page screen gone (the Shell took it),
// every page opens again when chosen.
func TestPagesLetGoAndOpenedAgain(t *testing.T) {
	b, _, msgs := running(t)
	on(b, func() { b.start("open:https://s1.example/") })
	pageWith(t, msgs, "the page not pushed", shows("p1"))
	var s ui.Screen
	for i := 1; i <= livePages; i++ {
		id, next := nodeID(i), nodeID(i+1)
		webEvent(b, ui.WebState{Screen: "page", Node: id, URL: "https://s" + itoa(i) + ".example/moved", Title: "S" + itoa(i),
			Link: "https://s" + itoa(i+1) + ".example/"})
		pageWith(t, msgs, "the link not offered", func(s ui.Screen) bool { return actionOf(s, "linkpage") != nil && s.Body[0].ID == id })
		act(b, "page", id, "linkpage", nil)
		s = pageWith(t, msgs, "the link not opened in a new page", shows(next))
	}
	if keep := s.Body[0].Keep; len(keep) != livePages-1 || slices.Contains(keep, "p1") {
		t.Fatalf("with %d pages open Keep is %q, want the %d shown last but p1", livePages+1, keep, livePages-1)
	}

	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: "https://elsewhere.example/", Title: "Elsewhere"})
	act(b, "page", s.Body[0].ID, "pages", nil)
	l := listed(t, msgs, "no list of pages")
	if n := l.Body[0]; n.ID != "p1" || n.Title != "S1" || n.Subtitle != "s1.example" {
		t.Fatalf("the page let go of is listed as %+v", n)
	}
	act(b, "pages", "p1", ui.ActionOpen, nil)
	s = pageWith(t, msgs, "the page let go of not shown again", shows("p1"))
	if n := s.Body[0]; n.Src != "https://s1.example/moved" {
		t.Fatalf("the page let go of opened %q, want the address it was last at", n.Src)
	}
	if s.Title != "Loading · S1" {
		t.Fatalf("the page opening again is titled %q", s.Title)
	}
	if keep := s.Body[0].Keep; len(keep) != livePages-1 || slices.Contains(keep, "p1") || slices.Contains(keep, "p2") {
		t.Fatalf("Keep %q, want the page shown longest ago (p2) let go of in turn", keep)
	}

	on(b, func() { b.popped("page") })
	home := sent(t, msgs, "the start page not told the pages", func(m ui.Msg) bool {
		return m.T == ui.MsgUpdate && m.Screen != nil && m.Screen.ID == "home"
	}).Screen
	if a := actionOf(*home, "pages"); a == nil || a.Label != "Pages ("+itoa(livePages+1)+")" {
		t.Fatalf("the start page's menu with pages open: %+v", home.Actions)
	}
	act(b, "home", "url", "pages", nil)
	listed(t, msgs, "no list of pages over the start page")
	act(b, "pages", "p2", ui.ActionOpen, nil)
	sent(t, msgs, "the list not taken away", func(m ui.Msg) bool { return m.T == ui.MsgPop })
	s = *sent(t, msgs, "the page screen not pushed again", func(m ui.Msg) bool { return m.T == ui.MsgPush && m.Screen.ID == "page" }).Screen
	if n := s.Body[0]; n.ID != "p2" || n.Src != "https://s2.example/moved" || len(n.Keep) != 0 {
		t.Fatalf("a page after the page screen went: %+v", n)
	}
}

// A page's own new window (a target=_blank link, window.open: the "web"
// event's Window, which the page node asks for with Windows) opens in a new
// page, opened from that page, which stays open under it (Keep); Back at
// the new page's first entry shows that page again as it was, not loaded
// anew. At maxPages none opens, and the toast says why. Before, the window
// opened in the page itself and the page (a form half filled in) was gone.
func TestPagesNewWindow(t *testing.T) {
	b, _, msgs := running(t)
	on(b, func() { b.start("open:https://a.example/") })
	s := pageWith(t, msgs, "the page not pushed", shows("p1"))
	if !s.Body[0].Windows {
		t.Fatalf("the page does not ask for its new windows: %+v", s.Body[0])
	}
	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: "https://a.example/form", Title: "Form", Window: "https://b.example/x"})
	s = pageWith(t, msgs, "the new window not opened in a new page", shows("p2"))
	if n := s.Body[0]; n.Src != "https://b.example/x" || !n.Windows || !slices.Equal(n.Keep, []string{"p1"}) {
		t.Fatalf("the new window's page: %+v, want the page it came from kept", n)
	}
	webEvent(b, ui.WebState{Screen: "page", Node: "p2", URL: "https://b.example/x", Title: "B"})
	act(b, "page", "p2", ui.ActionLeave, nil)
	s = pageWith(t, msgs, "Back did not close the new window's page", shows("p1"))
	if n := s.Body[0]; n.Src != "https://a.example/" || len(n.Keep) != 0 || s.Title != "Form" {
		t.Fatalf("after Back on the new window's page: %+v titled %q, want the page it came from as it was", n, s.Title)
	}

	on(b, func() {
		for len(b.pages) < maxPages {
			b.openNew("https://example.com/"+itoa(len(b.pages)), b.cur)
		}
	})
	webEvent(b, ui.WebState{Screen: "page", Node: nodeID(maxPages), URL: "https://example.com/", Window: "https://c.example/"})
	toast := sent(t, msgs, "no toast for a new window past the pages' limit", func(m ui.Msg) bool { return m.T == ui.MsgToast })
	if want := tr.T("%d pages are open: close one in Pages first", maxPages); toast.Text != want {
		t.Fatalf("toast %q, want %q", toast.Text, want)
	}
	var n int
	on(b, func() { n = len(b.pages) })
	if n != maxPages {
		t.Fatalf("%d pages open, want %d", n, maxPages)
	}
}

// A page's window with no web address of its own (one it writes into, a
// blob's: the "web" event's Window is the Shell's address of the window)
// opens in a new page as any window does, its node at that address
// unchanged, for the Shell to give it the window. The page is shown by the
// site of the page that opened it, never by that address, about:blank or
// blob:: in its title until it has one of its own, its node's label, the
// list of pages, a bookmark and the address bar. Back at its first entry
// shows the page that opened it. Before, it was "Loading · kario-window:1",
// then "about:blank".
func TestPagesBlankWindow(t *testing.T) {
	b, _, msgs := running(t)
	on(b, func() { b.start("open:https://shop.example/") })
	pageWith(t, msgs, "the page not pushed", shows("p1"))
	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: "https://shop.example/cart", Title: "Cart", Window: "kario-window:1"})
	s := pageWith(t, msgs, "the blank window not opened in a new page", shows("p2"))
	if n := s.Body[0]; n.Src != "kario-window:1" || !n.Windows || !slices.Equal(n.Keep, []string{"p1"}) || n.A11yLabel != "shop.example" ||
		s.Title != tr.T("Loading · %s", "shop.example") {
		t.Fatalf("the blank window's page: %+v titled %q, want it at the window's address, shown by the opener's site", n, s.Title)
	}
	webEvent(b, ui.WebState{Screen: "page", Node: "p2", URL: "about:blank"})
	pageWith(t, msgs, "the blank window's page not titled by the opener's site", func(s ui.Screen) bool { return s.Title == "shop.example" })
	webEvent(b, ui.WebState{Screen: "page", Node: "p2", URL: "about:blank", Title: "Receipt 42"})
	pageWith(t, msgs, "the window's own title not shown", func(s ui.Screen) bool { return s.Title == "Receipt 42" && s.Body[0].Src == "kario-window:1" })
	act(b, "page", "p2", "pages", nil)
	if l := listed(t, msgs, "no list of pages"); len(l.Body) != 2 || l.Body[1].ID != "p2" || l.Body[1].Title != "Receipt 42" || l.Body[1].Subtitle != "shop.example" {
		t.Fatalf("the list of pages: %+v, want the window's page by its title and the opener's site", l.Body)
	}
	act(b, "pages", "p2", ui.ActionOpen, nil)
	pageWith(t, msgs, "the window's page not shown again", shows("p2"))
	webEvent(b, ui.WebState{Screen: "page", Node: "p2", URL: "blob:https://shop.example/0b6c4d"})
	pageWith(t, msgs, "a blob's page not titled by the opener's site", func(s ui.Screen) bool { return s.Title == "shop.example" })
	act(b, "page", "p2", "bookmark", nil)
	var marks []entry
	on(b, func() { marks = slices.Clone(b.Bookmarks) })
	if len(marks) != 1 || marks[0].URL != "https://shop.example" {
		t.Fatalf("the window's page bookmarked as %+v, want the opener's site", marks)
	}
	act(b, "page", "p2", "address", nil)
	bar := sent(t, msgs, "no address bar", func(m ui.Msg) bool { return m.T == ui.MsgPush && m.Screen != nil && m.Screen.ID == "address" })
	if v := bar.Screen.Body[0].Value; v != "https://shop.example" {
		t.Fatalf("the address bar of the window's page says %q, want the opener's site", v)
	}
	act(b, "page", "p2", ui.ActionLeave, nil)
	s = pageWith(t, msgs, "Back did not close the window's page", shows("p1"))
	if n := s.Body[0]; n.Src != "https://shop.example/" || len(n.Keep) != 0 || s.Title != "Cart" {
		t.Fatalf("after Back on the window's page: %+v titled %q, want the page that opened it as it was", n, s.Title)
	}
}

// A new window's page that closes itself (a sign-in window done: the "web"
// event's Closed) is closed, and the page it was opened from is shown
// again as it was, its node's address unchanged so the Shell keeps its web
// page (not loaded anew, the focus where it was), as Back at the new
// page's first entry does; a page shown under another is closed in place.
// Before, the window's page stayed on screen and Back was needed.
func TestPagesWindowClosesItself(t *testing.T) {
	b, _, msgs := running(t)
	on(b, func() { b.start("open:https://a.example/") })
	pageWith(t, msgs, "the page not pushed", shows("p1"))
	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: "https://a.example/form", Title: "Form", Window: "https://b.example/sign-in"})
	pageWith(t, msgs, "the new window not opened in a new page", shows("p2"))
	webEvent(b, ui.WebState{Screen: "page", Node: "p2", URL: "https://b.example/done", Title: "Signed in"})
	pageWith(t, msgs, "the window's page not shown", func(s ui.Screen) bool { return s.Title == "Signed in" })

	webEvent(b, ui.WebState{Screen: "page", Node: "p2", URL: "https://b.example/done", Title: "Signed in", Closed: true})
	s := pageWith(t, msgs, "the page that closed itself not closed", func(s ui.Screen) bool { return s.Body[0].ID != "p2" })
	if n := s.Body[0]; n.ID != "p1" || n.Src != "https://a.example/" || n.Scroll != 0 || len(n.Keep) != 0 || s.Title != "Form" {
		t.Fatalf("after the window's page closed itself: %+v titled %q, want the page it was opened from as it was", n, s.Title)
	}
	if a := actionOf(s, "pages"); a == nil || a.Label != "Pages (1)" {
		t.Fatalf("the menu after the page closed: %+v", a)
	}

	webEvent(b, ui.WebState{Screen: "page", Node: "p1", URL: "https://a.example/form", Title: "Form", Window: "https://c.example/"})
	pageWith(t, msgs, "the second window not opened in a new page", shows("p3"))
	act(b, "page", "p3", "pages", nil)
	listed(t, msgs, "no list of pages")
	act(b, "pages", "p1", ui.ActionOpen, nil)
	pageWith(t, msgs, "the page chosen not shown", shows("p1"))
	webEvent(b, ui.WebState{Screen: "page", Node: "p3", URL: "https://c.example/", Closed: true})
	s = pageWith(t, msgs, "the page screen not told the page under it closed", func(s ui.Screen) bool { return !slices.Contains(s.Body[0].Keep, "p3") })
	if n := s.Body[0]; n.ID != "p1" || n.Src != "https://a.example/" {
		t.Fatalf("after a page under the one shown closed itself: %+v", n)
	}
	var open []int
	on(b, func() {
		for _, p := range b.pages {
			open = append(open, p.id)
		}
	})
	if !slices.Equal(open, []int{1}) {
		t.Fatalf("pages open %v, want only the first", open)
	}
}

// A link hint that only brings the focus (L: the "web" event's hinted, as
// the Shell says it) opens the link it brought the focus to in a new page,
// opened from the page shown, which stays open under it (Keep) as it was:
// Back at the new page's first entry shows it again, not loaded anew. The
// focus come to a link otherwise (no hinted), a hint's on no link, and one
// of a page not shown open nothing. Before, the link waited for the menu
// or OK held.
func TestPagesLinkHinted(t *testing.T) {
	b, _, msgs := running(t)
	said := func(raw string) { on(b, func() { b.event(ui.EventWeb, raw) }) }
	on(b, func() { b.start("open:https://a.example/") })
	pageWith(t, msgs, "the page not pushed", shows("p1"))
	said(`{"screen":"page","node":"p1","url":"https://a.example/","title":"A","link":"https://b.example/x"}`)
	pageWith(t, msgs, "the link the focus is on not offered", func(s ui.Screen) bool { return actionOf(s, "linkpage") != nil })
	said(`{"screen":"page","node":"p1","url":"https://a.example/","title":"A","hinted":true}`)
	pageWith(t, msgs, "the focus a hint brought to no link not shown", func(s ui.Screen) bool { return actionOf(s, "linkpage") == nil })
	said(`{"screen":"page","node":"p1","url":"https://a.example/","title":"A","link":"https://c.example/y","hinted":true}`)
	s := pageWith(t, msgs, "the link a hint brought the focus to not opened in a new page", shows("p2"))
	if n := s.Body[0]; n.Src != "https://c.example/y" || !slices.Equal(n.Keep, []string{"p1"}) {
		t.Fatalf("the hinted link's page: %+v, want the page it was opened from kept", n)
	}
	said(`{"screen":"page","node":"p2","url":"https://c.example/y","title":"C"}`)
	pageWith(t, msgs, "the hinted link's page not shown", func(s ui.Screen) bool { return s.Title == "C" })
	said(`{"screen":"page","node":"p1","url":"https://a.example/","title":"A","link":"https://d.example/","hinted":true}`)
	var open []int
	on(b, func() {
		for _, p := range b.pages {
			open = append(open, p.id)
		}
	})
	if !slices.Equal(open, []int{1, 2}) {
		t.Fatalf("pages open %v after a hint on the page under the one shown, want the two", open)
	}
	act(b, "page", "p2", ui.ActionLeave, nil)
	s = pageWith(t, msgs, "Back did not close the hinted link's page", shows("p1"))
	if n := s.Body[0]; n.Src != "https://a.example/" || len(n.Keep) != 0 || s.Title != "A" {
		t.Fatalf("after Back on the hinted link's page: %+v titled %q, want the page it was opened from as it was", n, s.Title)
	}
}

// At maxPages a new page is not opened, and the toast says why.
func TestPagesAtMost(t *testing.T) {
	b, _, msgs := running(t)
	on(b, func() {
		b.start("")
		for i := 0; i <= maxPages; i++ {
			b.openNew("https://example.com/"+itoa(i), b.cur)
		}
	})
	toast := sent(t, msgs, "no toast past the pages' limit", func(m ui.Msg) bool { return m.T == ui.MsgToast })
	if want := tr.T("%d pages are open: close one in Pages first", maxPages); toast.Text != want {
		t.Fatalf("toast %q, want %q", toast.Text, want)
	}
	var n int
	on(b, func() { n = len(b.pages) })
	if n != maxPages {
		t.Fatalf("%d pages open, want %d", n, maxPages)
	}
}
