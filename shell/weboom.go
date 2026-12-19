package shell

import (
	"time"

	"github.com/kario-os/kario/ui"
)

// webOOMWindow: a page whose web process was killed for memory is loaded
// again once; killed again within this time, it waits for the user's
// Reload (47-6t-checklist-part1.md §14.29: a page that outgrows its limit would
// otherwise load, fill the limit and be killed for as long as it is shown).
const webOOMWindow = 10 * time.Minute

// webOOMState is the pages killed for memory (Core.webOOM): ended, by app
// and page address, when last; held, by view key, those waiting for Reload.
type webOOMState struct {
	ended map[string]time.Time
	held  map[string]webHold
}

// webHold is a page waiting for Reload: src its node's, url the page's;
// reload once the user asked.
type webHold struct {
	src, url string
	reload   bool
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
	if c.webOOM.ended == nil {
		c.webOOM.ended, c.webOOM.held = map[string]time.Time{}, map[string]webHold{}
	}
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
	c.webOOM.held[wv.key] = webHold{src: wv.src, url: url}
	c.webEvent(wv.proc.app, wv.key, ui.WebState{URL: url, Title: wv.title, Error: webOOMWhy()})
	return true
}

// webOOMOpen is what a web node with no view opens: its src, or for a held
// page nothing (held) until Reload, then the page that was killed.
func (c *Core) webOOMOpen(key, src string) (open string, held bool) {
	h, ok := c.webOOM.held[key]
	switch {
	case !ok:
		return src, false
	case h.src != src:
		delete(c.webOOM.held, key)
		return src, false
	case !h.reload:
		return "", true
	}
	delete(c.webOOM.held, key)
	return h.url, false
}

// webOOMHeld says whether the web node key with src waits for Reload.
func (c *Core) webOOMHeld(key, src string) bool {
	h, ok := c.webOOM.held[key]
	return ok && h.src == src && !h.reload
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
