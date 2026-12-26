package shell

import (
	"net/url"
	"strings"
	"time"

	"github.com/kario-os/kario/ui"
)

// webOOMWindow: a page whose web process was killed for memory is loaded
// again once; killed again within this time, it waits for the user's
// Reload (47-6t-checklist-part1.md §14.29: a page that outgrows its limit would
// otherwise load, fill the limit and be killed for as long as it is shown).
const webOOMWindow = 10 * time.Minute

// webOOMState is the pages killed for memory (Core.webOOM): ended, by app
// and page address, when last; held, by view key, those waiting for Reload;
// at, by view key, where each page was as its web process went
// (webOOMPlace).
type webOOMState struct {
	ended map[string]time.Time
	held  map[string]webHold
	at    map[string]webPlace
}

// webPlace is where a page was: its node's src then, its address and how
// far down it was scrolled (CSS pixels, as phone-webview said).
type webPlace struct {
	src, url string
	scroll   int
}

// webHold is a page waiting for Reload: src its node's, url the page's,
// why what its place says; reload once the user asked.
type webHold struct {
	src, url, why string
	reload        bool
}

// oomCount is the OOM kills counted for a web process tree: by its group
// (memory.events) and by the kernel (/proc/vmstat, -1 unknown); read once
// they were.
type oomCount struct {
	group, kernel int64
	read          bool
}

// webMemoryKill says whether the kernel killed a process of p's tree for
// memory since it last looked. Its group counts such kills while it is
// there; systemd stops a scope one of whose processes the kernel killed,
// and with that group gone, or none, the kernel's count went up.
func (c *Core) webMemoryKill(p *webProc) bool {
	was, group := p.ooms, c.cg != nil && c.cg.value(webGroup(p.app), "memory.events") != ""
	p.ooms = oomCount{group: was.group, kernel: systemOOMKills(), read: true}
	if group {
		_, p.ooms.group = c.cg.memEvents(webGroup(p.app))
	}
	switch {
	case !was.read:
		return false
	case group:
		return p.ooms.group > was.group
	}
	return was.kernel >= 0 && p.ooms.kernel > was.kernel
}

// webOOMEnded notes that the page of wv was killed for memory and says
// whether it is held: killed already within webOOMWindow, it is not opened
// again until the user asks, and the app is told why.
func (c *Core) webOOMEnded(wv *webView) bool {
	now, url := c.now(), firstNonEmpty(wv.url, wv.src)
	c.webOOMInit()
	for k, at := range c.webOOM.ended {
		if now.Sub(at) >= webOOMWindow {
			delete(c.webOOM.ended, k)
		}
	}
	page := wv.proc.app.M.ID + "\x00" + url
	last, again := c.webOOM.ended[page]
	c.webOOM.ended[page] = now
	if !again {
		c.log.Printf("web view %s: %s ran out of memory; loaded again once (again within %v it waits for Reload)", wv.key, url, webOOMWindow)
		return false
	}
	c.log.Printf("web view %s: %s ran out of memory again, %v after the last time; not loaded again until Reload", wv.key, url, now.Sub(last).Round(time.Second))
	c.webOOMHold(wv, url, webOOMWhy())
	return true
}

func (c *Core) webOOMInit() {
	if c.webOOM.ended == nil {
		c.webOOM.ended, c.webOOM.held, c.webOOM.at = map[string]time.Time{}, map[string]webHold{}, map[string]webPlace{}
	}
}

// webOOMPlace notes where wv's page is as its web process goes (the system
// took it for memory, it ended): its node opens that page again
// (webOOMOpen), there (webOOMAt). A page opened there, or one phone-webview
// reloads after its web process ended, keeps the place until it shows
// again: till it commits it says nothing yet or the dead page's scroll,
// then its top. One still loading in place of another is at its top, the
// scroll the other's.
func (c *Core) webOOMPlace(wv *webView) {
	c.webOOMInit()
	url := firstNonEmpty(wv.url, wv.src)
	switch at, ok := c.webOOM.at[wv.key]; {
	case ok && at.src == wv.src && (wv.url == "" || at.url == url && (wv.crashed || wv.provisional || wv.scroll == 0)):
	case wv.provisional:
		c.webOOM.at[wv.key] = webPlace{src: wv.src, url: url}
	default:
		c.webOOM.at[wv.key] = webPlace{src: wv.src, url: url, scroll: wv.scroll}
	}
}

// webOOMPlaces notes where each of p's pages is as p goes.
func (c *Core) webOOMPlaces(p *webProc) {
	for _, wv := range c.webviews {
		if wv.proc == p {
			c.webOOMPlace(wv)
		}
	}
}

// webOOMSaid keeps the place of wv's page as its states come: noted as
// phone-webview says its web process ended, given up once the page,
// shown again, says where it is (scrolled, another address committed).
func (c *Core) webOOMSaid(wv *webView, ended bool) {
	if ended {
		c.webOOMPlace(wv)
	} else if at, ok := c.webOOM.at[wv.key]; ok && !wv.crashed && !wv.provisional && (wv.scroll > 0 || firstNonEmpty(wv.url, wv.src) != at.url) {
		delete(c.webOOM.at, wv.key)
	}
}

// webOOMAt adds to m, the open message of a new view of the web node key,
// how far down its page was as its web process went (webOOMPlace) if m
// opens that address, not another (the node's src in place of a page it
// may not open again: webOOMAway). The place stays until the page shows
// (webOOMSaid): ended again before, it opens there again.
func (c *Core) webOOMAt(m map[string]any, key string) map[string]any {
	at, ok := c.webOOM.at[key]
	if open, _ := m["url"].(string); ok && at.scroll > 0 && webSamePage(open, at.url) {
		m["scroll"] = at.scroll
	}
	return m
}

// webSamePage says whether a, an address as an app wrote it, is b as
// WebKit writes it: the scheme and host in small letters, a bare host its
// "/".
func webSamePage(a, b string) bool {
	if a == b {
		return true
	}
	u, err := url.Parse(a)
	if err != nil || u.Host == "" {
		return false
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String() == b
}

// webOOMHold keeps wv's page from opening again until Reload, why in its
// place, and tells the app.
func (c *Core) webOOMHold(wv *webView, url, why string) {
	c.webOOMInit()
	c.webOOM.held[wv.key] = webHold{src: wv.src, url: url, why: why}
	c.webEvent(wv.proc.app, wv.key, ui.WebState{URL: url, Title: wv.title, Error: why})
}

// webThrashHold holds p's pages on the screen as the low-memory cleanup's
// last step ends them (lowmem.go): loaded again at once, the page would
// fill the memory again.
func (c *Core) webThrashHold(p *webProc) {
	for _, wv := range c.webviews {
		if wv.proc == p && wv.visible {
			url := firstNonEmpty(wv.url, wv.src)
			c.log.Printf("web view %s: %s closed for the phone's memory; not loaded again until Reload", wv.key, url)
			c.webOOMHold(wv, url, webThrashWhy())
		}
	}
}

// webOOMOpen is what the web node key with no view, which the last frame
// showed (w), opens: the page it was at as its web process went
// (webOOMPlace), or for a held page nothing (held) until Reload, then the
// page that was killed; its src for one it may not open again
// (webOOMAway), and once the app gave it another. Its back list is gone
// with the process.
func (c *Core) webOOMOpen(w webWant, key string) (open string, held bool) {
	h, ok := c.webOOM.held[key]
	switch {
	case !ok:
		if at := c.webOOM.at[key]; at.src == w.src {
			return c.webOOMAway(w, key, at.url), false
		}
		return w.src, false
	case h.src != w.src:
		delete(c.webOOM.held, key)
		return w.src, false
	case !h.reload:
		return "", true
	}
	delete(c.webOOM.held, key)
	return c.webOOMAway(w, key, h.url), false
}

// webOOMAway is what the web node key, which the last frame showed (w),
// opens again for the page it was at, url: that page, but its src (as the
// app wrote it) for its own page, for one it has only from a page of its
// web process (not a web address: about:, data:, blob:) and on a secure
// screen (ui.Screen.Secure: a bill's or a bank card's, where a page past
// the first is a step not to be come to again without those before it).
func (c *Core) webOOMAway(w webWant, key, url string) string {
	why := ""
	switch {
	case url == "" || webSamePage(w.src, url):
		return w.src
	case pageOrigin(url) == "":
		why = "not a web address"
	case webOnSecure(w, key):
		why = "on a secure screen"
	default:
		return url
	}
	c.log.Printf("web view %s: its page was at %s, %s: its src opened again", key, linkShown(url), why)
	return w.src
}

// webOnSecure says whether the web node key, which the last frame showed
// (w), is on a secure screen.
func webOnSecure(w webWant, key string) bool {
	for _, v := range w.app.stack {
		for i := range v.S.Body {
			if n := &v.S.Body[i]; n.Kind == ui.KindWeb && webKey(w.app, v, n) == key {
				return v.S.Secure
			}
		}
	}
	return false
}

// webOOMHeld says whether the web node key with src waits for Reload.
func (c *Core) webOOMHeld(key, src string) bool {
	h, ok := c.webOOM.held[key]
	return ok && h.src == src && !h.reload
}

// webOOMHeldWhy is what the place of the web node key with src says while
// it waits for Reload, "" when it does not.
func (c *Core) webOOMHeldWhy(key, src string) string {
	if !c.webOOMHeld(key, src) {
		return ""
	}
	return c.webOOM.held[key].why
}

// webOOMReload is the user's Reload (OK on the node, the app's reload) of
// a held page: it opens with the next frame.
func (c *Core) webOOMReload(key, src string) bool {
	if !c.webOOMHeld(key, src) {
		return false
	}
	h := c.webOOM.held[key]
	h.reload = true
	c.webOOM.held[key] = h
	c.log.Printf("web view %s: Reload of %s after it ran out of memory", key, h.url)
	c.postFrame()
	return true
}

func webOOMWhy() string {
	return tr.T("This page ran out of memory again and was closed. Press OK to reload it")
}

func webThrashWhy() string {
	return tr.T("The phone ran out of memory and closed this page. Press OK to reload it")
}
