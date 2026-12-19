package shell

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// Links that open apps (Android's URL schemes and App Links, iOS's
// universal links; 22-developer-api.md §1.1): a manifest declares the
// links its app opens, a URL scheme ("examplepay:") or the https links of
// a domain under a path ("https://pay.example.com/kpay"). When a web page
// goes to such a link the system offers the app over the page and opens it
// only once the user chose it, with the deep link ui.LinkPrefix + a
// ui.Link: a page never opens an app by itself. A scheme the page cannot
// show (phone-webview refuses it and says so, "blocked") is offered in its
// place; an https link loads in the page as before, with the offer over
// it. https links count only for a domain the app may speak for: one its
// store verified (pkg.Links in its signature file, checked offline against
// the store roots the phone trusts), any for an app of the system image,
// none for the developer's app.

const linkURLMax = 4 << 10

// linkPatterns are the manifest's links that parse.
func (m *Manifest) linkPatterns() []pkg.LinkPattern {
	var out []pkg.LinkPattern
	for _, s := range m.Links {
		if p, err := pkg.ParseLink(s); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// linkDomain says whether app a may open the https links of host.
func (c *Core) linkDomain(a *App, host string) bool {
	switch {
	case c.isDev(a):
		return false
	case !a.M.installed:
		return true
	}
	return slices.Contains(pkg.LinkDomains(a.M.dir, c.storeRoots()), host)
}

// linkApps are the apps that open link raw, but from (whose page or screen
// it is on), in the order of the main menu.
func (c *Core) linkApps(from *App, raw string) []*App {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || len(raw) > linkURLMax {
		return nil
	}
	var out []*App
	for _, a := range c.apps {
		if a == from || c.minorHidden(a) {
			continue
		}
		for _, p := range a.M.linkPatterns() {
			if p.Match(u) && (p.Scheme != "" || c.linkDomain(a, p.Host)) {
				out = append(out, a)
				break
			}
		}
	}
	return out
}

// linkShown is a link as the log has it: its scheme and host, not what it
// carries (an order, a token).
func linkShown(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "?"
	}
	if u.Host == "" {
		return u.Scheme + ":"
	}
	return u.Scheme + "://" + u.Host
}

// offerLink asks the user whether to open link l with one of targets:
// who(q) (the page or app it came from, as the user knows it, the texts it
// quotes passed through q) went to it. Only the user's choice opens one;
// done hears whether it did.
func (c *Core) offerLink(host *App, l ui.Link, who func(q func(string) string) string, targets []*App, done func(opened bool)) {
	open := func(t *App) {
		if t == nil {
			c.linkRefused(l)
			done(false)
			return
		}
		done(true)
		c.openLinkWith(t, l)
	}
	if len(targets) == 1 {
		t := targets[0]
		said := who(func(s string) string { return s })
		c.pushOverlay(&confirmOverlay{text: tr.T("%s wants to open a link with “%s”:", said, t.M.Name) + "\n" + cv.Truncate(l.URL, 120),
			yes: tr.T("Open with %s", t.M.Name), no: tr.T("Cancel"), onYes: func() { open(t) }, onNo: func() { open(nil) }})
		return
	}
	said := func(q func(string) string) string { return tr.T("%s wants to open a link", who(q)) }
	c.pushOverlay(&shareOverlay{from: host, title: tr.T("Open with which app?"), said: said, targets: targets, done: open})
}

// openLinkWith opens link l with t, the user's choice.
func (c *Core) openLinkWith(t *App, l ui.Link) {
	raw, _ := json.Marshal(l)
	c.log.Printf("link %s from %s: opened with %s", linkShown(l.URL), l.From, t.M.ID)
	c.Launch(t, ui.LinkPrefix+string(raw))
}

func (c *Core) linkRefused(l ui.Link) {
	c.log.Printf("link %s from %s: not opened (the user said no)", linkShown(l.URL), l.From)
}

// pageOrigin is a web page's origin as a ui.Link's From has it, "" for a
// page without one (data:, about:blank).
func pageOrigin(page string) string {
	u, err := url.Parse(page)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + strings.ToLower(u.Host)
}

// webLink: the page in wv, on page ("" when the app sent the view there
// itself, its src), went to link raw, which targets declared. The offer
// goes over the page while its app is in front, one at a time; once the
// user said no, the view offers again only after an OK (or a form sent) in
// the page, so a page cannot ask over and over.
func (c *Core) webLink(wv *webView, page, raw string, targets []*App) {
	host := wv.proc.app
	if c.fg != host || wv.linkAsking || wv.linkRefused && wv.presses <= wv.linkPresses {
		return
	}
	l := ui.Link{URL: raw, From: host.M.ID, FromName: host.M.Name}
	who := func(q func(string) string) string { return tr.T("“%s”", q(host.M.Name)) }
	if o := pageOrigin(page); o != "" {
		l.From, l.FromName = o, webPageName(page)
		who = func(q func(string) string) string {
			return tr.T("“%s” › %s", q(host.M.Name), q(promptLine(l.FromName, maxOrigin)))
		}
	}
	wv.linkAsking = true
	c.offerLink(host, l, who, targets, func(opened bool) {
		wv.linkAsking = false
		wv.linkRefused, wv.linkPresses = !opened, wv.presses
	})
}

// webBlocked: phone-webview did not let the page in wv go to uri (a scheme
// that is not the web's). The page that tried is the one committed in the
// view: url may be the coming page's while a load is on its way.
func (c *Core) webBlocked(wv *webView, uri string) {
	if targets := c.linkApps(wv.proc.app, uri); len(targets) > 0 {
		page := wv.origin
		if uri == wv.src {
			page = ""
		}
		c.webLink(wv, page, uri, targets)
		return
	}
	c.log.Printf("web view %s: not opened: %s", wv.key, uri)
}

// webMoved: the view's address went from prev to wv.url while origin was
// the page committed in it. An https link apps declared is offered as that
// page's, unless prev was a link of the same apps (a move inside a site the
// user stays on). Not prev's: before a load commits the address may be a
// redirect's or one asked for; nor wv.origin, which a move that commits a
// page the page before started has already made the new page's.
func (c *Core) webMoved(wv *webView, prev, origin string) {
	if !strings.HasPrefix(wv.url, "https://") {
		return
	}
	targets := c.linkApps(wv.proc.app, wv.url)
	if len(targets) > 0 && !slices.Equal(targets, c.linkApps(wv.proc.app, prev)) {
		page := origin
		if wv.url == wv.src {
			page = ""
		}
		c.webLink(wv, page, wv.url, targets)
	}
}
