package shell

import (
	"net/url"
	"strings"
	"unicode"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Tags held to the phone in use (phone-nfcd's tag event, where the
// controller looks for them: the kernel's NFC subsystem on the OnePlus
// 6T, the simulated one after nfc tags on): the system sheet shows the
// links and text the tag holds, OK opens its link, Back closes. A link an
// app declared (links.go: a payment app's, a merchant's tag on a phone
// that cannot emulate a card) goes to that app, or to the one the user
// picks of several, in the browser's place; any other web link to the
// browser. A tag with nothing to show, or one that comes in while the
// phone is locked or dark, shows nothing.

const appBrowser = "com.phone.browser"

// tagLines bounds the sheet.
const tagLines = 8

type tagOverlay struct {
	lines []string
	// link is what OK opens: the first of the tag's links that apps
	// declared (apps) or that is a web page's.
	link string
	apps []*App
}

// newTagOverlay is the sheet for t; opens are the apps that declared a
// link.
func newTagOverlay(t ui.NFCTag, opens func(link string) []*App) *tagOverlay {
	o := &tagOverlay{}
	add := func(s string) {
		for _, l := range strings.Split(s, "\n") {
			if l = strings.TrimSpace(strings.Map(printable, l)); l != "" && len(o.lines) < tagLines {
				o.lines = append(o.lines, l)
			}
		}
	}
	for _, r := range t.NDEF {
		switch {
		case r.Kind == ui.NFCRecordURI:
			add(r.Text)
			add(r.URI)
			if o.link != "" {
				continue
			}
			if apps := opens(r.URI); len(apps) > 0 {
				o.link, o.apps = r.URI, apps
			} else if u, err := url.Parse(r.URI); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
				o.link = r.URI
			}
		case r.Kind == ui.NFCRecordText, r.Kind == ui.NFCRecordMIME:
			add(r.Text)
		}
	}
	return o
}

// printable: a control character from a tag shows as a space.
func printable(r rune) rune {
	if unicode.IsControl(r) {
		return ' '
	}
	return r
}

func (o *tagOverlay) footer(frame bool) string {
	switch {
	case o.link == "":
		return tr.T("OK or Back dismisses")
	case len(o.apps) > 1 && frame:
		return tr.T("OK choose an app · Back cancel")
	case len(o.apps) > 1:
		return tr.T("Enter choose an app · Esc cancel")
	case len(o.apps) == 1 && frame:
		return tr.T("OK open with “%s” · Back cancel", o.apps[0].M.Name)
	case len(o.apps) == 1:
		return tr.T("Enter open with “%s” · Esc cancel", o.apps[0].M.Name)
	case frame:
		return tr.T("OK open · Back cancel")
	}
	return tr.T("Enter open · Esc cancel")
}

func (o *tagOverlay) key(c *Core, k Key) {
	l := ui.Link{URL: o.link, From: ui.LinkFromTag, FromName: tr.T("NFC tag")}
	switch k.Name {
	case KeyEnter:
		c.closeTag(o)
		switch {
		case len(o.apps) == 1:
			c.openLinkWith(o.apps[0], l)
		case len(o.apps) > 1:
			c.offerLink(nil, l, cv.Truncate(l.URL, 120), func(func(string) string) string { return l.FromName }, o.apps, func(bool) {})
		case o.link != "":
			c.openTagLink(o.link)
		}
	case KeyEsc:
		c.closeTag(o)
		if len(o.apps) > 0 {
			c.linkRefused(l)
		}
	}
}

func (o *tagOverlay) render(c *Core, can *cv.Canvas) {
	W, H := c.cfg.W, c.cfg.H
	h := len(o.lines) + 5
	y0 := (H - h) / 2
	can.Box(2, y0, W-4, h, st(colTrusted, colMenu), true)
	can.Text(4, y0+1, tr.T("NFC tag"), bold(st(colTrusted, colMenu)), W-8)
	for i, l := range o.lines {
		can.Text(4, y0+2+i, cv.Truncate(l, W-8), st(colFG, colMenu), W-8)
	}
	can.Text(4, y0+h-2, o.footer(false), st(colDim, colMenu), W-8)
}

func (o *tagOverlay) frame(c *Core) *FrameOverlay {
	return &FrameOverlay{Kind: "confirm", Title: tr.T("NFC tag"), Lines: o.lines, Footer: []string{o.footer(true)}}
}

func (c *Core) closeTag(o *tagOverlay) {
	c.popOverlay(o)
	if c.nfc.tag == o {
		c.nfc.tag = nil
	}
}

func (c *Core) openTagLink(link string) {
	b := c.appByID(appBrowser)
	if b == nil || c.minorHidden(b) {
		c.showToast(tr.T("No app opens this link"))
		return
	}
	c.Launch(b, "open:"+link)
}

// nfcTag: a tag was held to the phone; a newer one replaces the sheet.
func (c *Core) nfcTag(ev svc.NFCEvent) {
	c.nfc.tagged++
	if ev.Tag == nil {
		return
	}
	o := newTagOverlay(*ev.Tag, func(link string) []*App { return c.linkApps(nil, link) })
	c.log.Printf("nfc tag %s: %d records, link %v", ev.Tag.UID, len(ev.Tag.NDEF), o.link != "")
	if len(o.lines) == 0 || c.locked() || c.screen.off {
		return
	}
	if c.nfc.tag != nil {
		c.closeTag(c.nfc.tag)
	}
	c.nfc.tag = o
	c.pushOverlay(o)
}

// NFCTagged is how many tags nfcd told the shell of (selftest).
func (c *Core) NFCTagged() int { return c.nfc.tagged }
