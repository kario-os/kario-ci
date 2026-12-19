package shell

import (
	"errors"
	"strings"
)

// The browser needs a phone of the 4 GB class
// (14-tui-route-and-app-framework.md §5): below it the open web (a video
// site's pages) does not stay smooth in what the rest of the phone leaves,
// and a browser that stutters is worse than none. It stays installed, off
// the menu and the palette; opening it says why. A web link handed to it
// (shared, an NFC tag's) opens in its reading mode (browserRead), which
// shows the page's text (web/reader, in its sandbox) and starts no web
// view; its web nodes get no web process either.

// browserMinMB is the least phone memory (webPhoneMB) the browser takes:
// a 4 GB phone's MemTotal is 3.4 GB or more after the firmware's
// carve-outs, a 3 GB phone's under 2.8 GB.
const browserMinMB = 3500

// browserRead is the browser's deep link to a page in reading mode.
const browserRead = "read:"

// browserMemMB is the memory the browser is judged by: the phone's own, as
// its pages' limit (webMemory), the SKU's tier where that cannot be read;
// 0 unknown.
func (c *Core) browserMemMB() int {
	if c.phoneMB > 0 {
		return c.phoneMB
	}
	if mb := webPhoneMB(); mb > 0 {
		return mb
	}
	return c.cfg.SKU.MemoryMB
}

// SetPhoneMemory makes the browser go by mb as the phone's memory, 0 by its
// own again (selftest).
func (c *Core) SetPhoneMemory(mb int) {
	c.phoneMB = max(0, mb)
	c.refreshSystemScreens()
}

// browserHeld: a is the browser on a phone with too little memory for it.
func (c *Core) browserHeld(a *App) bool {
	if a == nil || a.M.ID != appBrowser {
		return false
	}
	mb := c.browserMemMB()
	return mb > 0 && mb < browserMinMB
}

// appHidden: the app is on neither the menu nor the palette.
func (c *Core) appHidden(a *App) bool { return c.minorHidden(a) || c.browserHeld(a) }

// browserLink is the web link a deep link hands the browser: a shared
// link's (its title on the next line), an NFC tag's, a reading one's; ""
// for none.
func browserLink(arg string) string {
	for _, p := range []string{"share:link:", "open:", browserRead} {
		if u, ok := strings.CutPrefix(arg, p); ok {
			u, _, _ = strings.Cut(u, "\n")
			return strings.TrimSpace(u)
		}
	}
	return ""
}

// browserLaunchHeld opens the browser on a phone without the memory for it
// in its reading mode: a link reads there, the reading page in the
// background comes back, anything else shows why there is no browser.
// True when the launch is done.
func (c *Core) browserLaunchHeld(a *App, arg string) bool {
	if !c.browserHeld(a) || strings.HasPrefix(arg, browserRead) {
		return false
	}
	if u := browserLink(arg); u != "" {
		c.Launch(a, browserRead+u)
		return true
	}
	if arg == "" && a.running {
		return false
	}
	c.showHeld(a, heldMemory)
	return true
}

// browserHeldText says why this phone has no browser.
func (c *Core) browserHeldText() string {
	return tr.T("The browser needs a phone with 4 GB of memory or more; this one has %d GB.", max(1, (c.browserMemMB()+512)>>10))
}

// browserNoWeb keeps a web process from the browser on a phone without the
// memory for it; nil for any other app.
func (c *Core) browserNoWeb(a *App) error {
	if !c.browserHeld(a) {
		return nil
	}
	return c.webFailure(a, c.browserHeldText(), errors.New("the phone has too little memory for the browser"))
}
