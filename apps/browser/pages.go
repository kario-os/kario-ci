package main

import (
	"net/url"
	"slices"
	"strings"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// The browser's pages (14-tui-route-and-app-framework.md §5): each one a web
// node of the "page" screen, the one on screen in its body and the others
// open in the web view, hidden (ui.Node's Keep), or let go of. Back on a
// page goes back in it, and at its first entry closes it (ui.ActionLeave)
// and shows the page it was opened from.

// livePages is how many pages stay open in the web view, the one on screen
// with them: past it the page shown longest ago is let go of, its address
// and title kept, and loads again when chosen. Three heavy mobile pages
// (m.bilibili.com: about 300 MB each in the web view's container at the
// reference phone's size) and the web view's own 113 MB stay within the
// browser's 1280 MB on 4 GB phones (shell/browsermem.go); a fourth would
// not. Eight pages (the five of make web-smooth, m.bilibili.com, Bing and
// Baidu) took 1118 MB there, and 1635 MB at the 6T's size, past its 1536.
const livePages = 3

// maxPages is how many pages the browser has open at most.
const maxPages = 16

// page is one of the browser's pages: its number (its node's ID, nodeID),
// the address its node opened (src: a node whose Src changes is sent
// there), what it shows (state, its Scroll where it is scrolled to), the
// page it was opened from (opener, 0 for none) and that page's site then
// (site), whether its web page is open (live) and when it was last shown
// (used). at: opened again after it was let go of, how far down its node
// opens it (ui.Node's Scroll), until it has loaded.
type page struct {
	id     int
	src    string
	state  ui.WebState
	opener int
	site   string
	live   bool
	used   int
	at     int
}

func nodeID(id int) string { return "p" + itoa(id) }

// address is the page's address now: the one it shows, else the one it
// opened.
func (p *page) address() string { return firstOf(p.state.URL, p.src) }

// shown is the address the page is shown, bookmarked and shared by: its
// own, or for one with no web address (a window its opener wrote into, a
// blob's, the Shell's address of such a window) its opener's site, as
// desktop browsers show it.
func (p *page) shown() string {
	if u := p.address(); webAddress(u) || p.site == "" {
		return u
	}
	return p.site
}

func webAddress(u string) bool {
	return strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")
}

// siteOf is the scheme and host of web address u, "" for another.
func siteOf(u string) string {
	if v, err := url.Parse(u); err == nil && webAddress(u) && v.Host != "" {
		return v.Scheme + "://" + v.Host
	}
	return ""
}

// pageOf is the page whose node is id, nil if none.
func (b *browser) pageOf(id string) *page {
	for _, p := range b.pages {
		if nodeID(p.id) == id {
			return p
		}
	}
	return nil
}

// openNew opens u in a new page, opened from opener (nil: none).
func (b *browser) openNew(u string, opener *page) {
	if u == "" {
		return
	}
	if len(b.pages) >= maxPages {
		b.app.Toast(tr.T("%d pages are open: close one in Pages first", len(b.pages)))
		return
	}
	b.nextID++
	p := &page{id: b.nextID, src: u, state: ui.WebState{URL: u, Loading: true}}
	if opener != nil {
		p.opener, p.site = opener.id, siteOf(opener.shown())
	}
	b.pages = append(b.pages, p)
	b.show(p)
}

// openHere opens u in the page shown, or in a new one when none is.
func (b *browser) openHere(u string) {
	if u == "" {
		return
	}
	p := b.cur
	if p == nil {
		b.openNew(u, nil)
		return
	}
	p.src, p.state, b.finding = u, ui.WebState{URL: u, Loading: true}, ""
	p.at = 0
	b.show(p)
}

// show puts page p on screen (choose).
func (b *browser) show(p *page) {
	b.choose(p)
	b.toPage()
	if b.onPage {
		b.app.Update(b.pageScreen())
		return
	}
	b.onPage = true
	b.app.Push(b.pageScreen())
}

// choose makes p the page shown, open again if it was let go of (where
// it was scrolled to), and lets go of the pages shown longest ago past
// livePages.
func (b *browser) choose(p *page) {
	if b.cur != p {
		b.finding = ""
	}
	b.used++
	p.used, b.cur = b.used, p
	if !p.live {
		p.live = true
		p.src, p.at = p.address(), p.state.Scroll
		p.state = ui.WebState{URL: p.src, Title: p.state.Title, Loading: true, Scroll: p.at}
	}
	live := slices.DeleteFunc(slices.Clone(b.pages), func(q *page) bool { return !q.live })
	slices.SortFunc(live, func(x, y *page) int { return y.used - x.used })
	for i, q := range live {
		q.live = i < livePages
	}
}

// toPage takes away the screen pushed over the page screen, if any, and the
// pages read over it (readOver) each on a screen of its own.
func (b *browser) toPage() {
	if b.over == "" {
		return
	}
	n := 1
	if strings.HasPrefix(b.over, readPrefix) {
		n = max(len(b.reads), 1)
	}
	b.over = ""
	for range n {
		b.app.Pop()
	}
}

// push shows s over the page screen, or over the start page, in place of
// what was pushed there.
func (b *browser) push(s ui.Screen) {
	if b.over != "" {
		b.app.Replace(s)
	} else {
		b.app.Push(s)
	}
	b.over = s.ID
}

// closePage closes page p. The page shown, it gives its place to the page
// it was opened from, else to the one shown last, else to the start page;
// the list of pages stays on screen while pages are left.
func (b *browser) closePage(p *page) {
	i := slices.Index(b.pages, p)
	if i < 0 {
		return
	}
	b.pages = slices.Delete(b.pages, i, i+1)
	if b.cur == p {
		b.cur = nil
		var next *page
		for _, q := range b.pages {
			if q.id == p.opener {
				next = q
				break
			}
			if next == nil || q.used > next.used {
				next = q
			}
		}
		switch {
		case next == nil:
			b.onPage, b.over, b.finding = false, "", ""
			b.app.Reset(b.home("home", ""))
			return
		case b.over != "pages":
			b.show(next)
			return
		}
		b.choose(next)
	}
	if b.onPage {
		b.app.Update(b.pageScreen())
	} else {
		b.app.Update(b.home("home", ""))
	}
	b.listed()
}

// kept are the node IDs of the pages open in the web view but not shown.
func (b *browser) kept() []string {
	var ids []string
	for _, p := range b.pages {
		if p.live && p != b.cur {
			ids = append(ids, nodeID(p.id))
		}
	}
	return ids
}

// pagesEntry is the menu's entry for the list of pages.
func (b *browser) pagesEntry() ui.Action {
	return ui.Action{ID: "pages", Label: tr.T("Pages (%d)", len(b.pages)), Key: "w"}
}

// pagesScreen lists the open pages, each by its title and site: OK shows
// one, d closes it.
func (b *browser) pagesScreen() ui.Screen {
	s := ui.Screen{ID: "pages", Title: tr.T("Pages (%d)", len(b.pages)),
		Actions: []ui.Action{{ID: "newpage", Label: tr.T("New page"), Key: "t"}}}
	for _, p := range b.pages {
		n := ui.Node{Kind: ui.KindItem, ID: nodeID(p.id), Title: firstOf(p.state.Title, host(p.shown())), Subtitle: host(p.shown()),
			Actions: []ui.Action{sdk.Open(tr.T("Open")), {ID: "closepage", Label: tr.T("Close page"), Key: "d"}}}
		if p == b.cur {
			n.Trailing, s.Focus = tr.T("On screen"), n.ID
		}
		s.Body = append(s.Body, n)
	}
	return s
}

// listed updates the list of pages if it is on screen.
func (b *browser) listed() {
	if b.over == "pages" {
		b.app.Update(b.pagesScreen())
	}
}

// pagesAction runs an action of the list of pages; false for another
// screen's.
func (b *browser) pagesAction(e sdk.ActionEvent) bool {
	if e.Screen != "pages" {
		return false
	}
	p := b.pageOf(e.Node)
	switch {
	case e.Action == ui.ActionOpen && p != nil:
		b.show(p)
	case e.Action == "closepage" && p != nil:
		b.closePage(p)
	case e.Action == "newpage":
		b.newPage()
	}
	return true
}

// newPage asks for a new page's address, over the page shown.
func (b *browser) newPage() {
	b.target = targetNew
	b.push(b.home("address", ""))
}

// pageEvent takes a page's state from its "web" event; false for none of
// the pages'.
func (b *browser) pageEvent(s ui.WebState) bool {
	p := b.pageOf(s.Node)
	if s.Screen != "page" || p == nil || !p.live {
		return false
	}
	was := p.state
	p.state = s
	if b.scrolled(p, was) {
		return true
	}
	if was.Loading && !s.Loading || was.URL != s.URL && !s.Loading || was.Title != s.Title && !s.Loading {
		b.visited(s)
	}
	if p == b.cur && b.onPage {
		b.app.Update(b.pageScreen())
	}
	if was.Title != s.Title || was.URL != s.URL {
		b.listed()
	}
	return true
}

// pageWindow opens a new window a page opened (its "web" event's Window:
// a link to a new window, window.open) in a new page, opened from that
// page, which stays as it was under it.
func (b *browser) pageWindow(s ui.WebState) {
	if s.Window != "" {
		b.openNew(s.Window, b.pageOf(s.Node))
	}
}

// pageClosed closes the page whose web page closed itself (its "web"
// event's Closed: a window.open's window, window.close()) as Back at its
// first entry does, the page it was opened from shown as it was: true
// then.
func (b *browser) pageClosed(s ui.WebState) bool {
	p := b.pageOf(s.Node)
	if !s.Closed || s.Screen != "page" || p == nil || !p.live {
		return false
	}
	b.closePage(p)
	return true
}

// pageHinted opens the link a link hint that only brings the focus (L)
// brought it to on the page shown (its "web" event's Hinted) in a new page,
// opened from that page, which stays as it was under it, as OK held on the
// link does.
func (b *browser) pageHinted(s ui.WebState) {
	if p := b.pageOf(s.Node); s.Hinted && s.Link != "" && p != nil && p == b.cur && b.onPage {
		b.openNew(s.Link, p)
	}
}

// scrolled keeps where page p, its state was before, is scrolled to: opened
// again and not loaded yet (or not at all), where it opens. True when that
// is all that changed: nothing on screen says it.
func (b *browser) scrolled(p *page, was ui.WebState) bool {
	s := &p.state
	if p.at > 0 && s.Scroll == 0 && (s.Loading || s.Error != "") {
		s.Scroll = p.at
	} else if !s.Loading {
		p.at = 0
	}
	if s.Scroll == was.Scroll {
		return false
	}
	was.Scroll = s.Scroll
	return was == *s
}

// keptPage is an open page as browser.json keeps it (keep), read back let
// go of (pagesRead).
type keptPage struct {
	ID     int    `json:"id"`
	URL    string `json:"url"`
	Title  string `json:"title,omitempty"`
	Opener int    `json:"opener,omitempty"`
	Scroll int    `json:"scroll,omitempty"`
}

// pagesKept are the open pages, to keep.
func (b *browser) pagesKept() []keptPage {
	var kept []keptPage
	for _, p := range b.pages {
		kept = append(kept, keptPage{ID: p.id, URL: p.address(), Title: p.state.Title, Opener: p.opener, Scroll: p.state.Scroll})
	}
	return kept
}

// pagesRead takes the pages browser.json kept as the open pages, all let go
// of: none loads until chosen.
func (b *browser) pagesRead(kept []keptPage) {
	b.pages, b.cur, b.nextID = nil, nil, 0
	for _, k := range kept {
		if !webAddress(k.URL) || k.ID <= 0 || b.pageOf(nodeID(k.ID)) != nil || len(b.pages) == maxPages {
			continue
		}
		b.pages = append(b.pages, &page{id: k.ID, src: k.URL, opener: k.Opener,
			state: ui.WebState{URL: k.URL, Title: k.Title, Scroll: max(k.Scroll, 0)}})
		b.nextID = max(b.nextID, k.ID)
	}
}

// clearPages closes every page with the browsing data, from screen: the
// page screen goes before the web view's data, not to open the page again.
func (b *browser) clearPages(screen string) {
	b.pages, b.cur = nil, nil
	if b.onPage {
		b.onPage, b.over, b.finding = false, "", ""
		b.app.Reset(b.home("home", ""))
	} else {
		b.app.Update(b.home(screen, ""))
	}
}

// letGo lets go of every page, the screens that showed them gone.
func (b *browser) letGo() {
	for _, p := range b.pages {
		p.live = false
	}
	b.cur, b.onPage, b.over, b.finding = nil, false, "", ""
}

// pagePopped: the Shell took screen away. The page screen took its pages'
// web pages with it: they open again when chosen.
func (b *browser) pagePopped(screen string) {
	switch screen {
	case "page":
		for _, p := range b.pages {
			p.live = false
		}
		b.onPage, b.cur, b.over, b.finding = false, nil, "", ""
		b.app.Update(b.home("home", ""))
	case b.over:
		b.over = ""
	}
}
