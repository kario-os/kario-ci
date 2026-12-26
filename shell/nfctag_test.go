package shell

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

func noApps(string) []*App { return nil }

// What a tag holds, as the sheet shows it: links (a smart poster's title
// first) and text, one line each, control characters gone; OK opens the
// first web link, not a phone number.
func TestTagOverlayLines(t *testing.T) {
	o := newTagOverlay(ui.NFCTag{UID: "04A1B2C3D4E5F6", NDEF: []ui.NFCRecord{
		{Kind: ui.NFCRecordURI, URI: "tel:+8610123"},
		{Kind: ui.NFCRecordURI, URI: "https://kario.example/demo", Text: "Kario demo"},
		{Kind: ui.NFCRecordText, Text: "line one\r\nline\ttwo\x1b[2J", Lang: "en"},
		{Kind: ui.NFCRecordMIME, Type: "text/plain", Text: "plain"},
		{Kind: ui.NFCRecordMIME, Type: "application/vnd.wfa.wsc"},
		{Kind: ui.NFCRecordOther, Type: "android.com:pkg"},
		{Kind: ui.NFCRecordURI, URI: "http://second.example"},
	}}, noApps)
	want := []string{"tel:+8610123", "Kario demo", "https://kario.example/demo", "line one", "line two [2J", "plain", "http://second.example"}
	if !slices.Equal(o.lines, want) || o.link != "https://kario.example/demo" {
		t.Errorf("lines %q, link %q", o.lines, o.link)
	}
	if f := o.frame(nil); f.Title != tr.T("NFC tag") || f.Footer[0] != tr.T("OK open · Back cancel") {
		t.Errorf("frame %+v", f)
	}
	long := newTagOverlay(ui.NFCTag{NDEF: []ui.NFCRecord{{Kind: ui.NFCRecordText, Text: strings.Repeat("x\n", 20)}}}, noApps)
	if len(long.lines) != tagLines || long.link != "" || long.footer(true) != tr.T("OK or Back dismisses") {
		t.Errorf("%d lines, link %q", len(long.lines), long.link)
	}
	for _, uri := range []string{"javascript:alert(1)", "https:///nohost", "file:///etc/passwd"} {
		if o := newTagOverlay(ui.NFCTag{NDEF: []ui.NFCRecord{{Kind: ui.NFCRecordURI, URI: uri}}}, noApps); o.link != "" {
			t.Errorf("%s opens", uri)
		}
	}
}

func tagEvent(records ...ui.NFCRecord) svc.NFCEvent {
	return svc.NFCEvent{Event: svc.NFCEventTag, Tag: &ui.NFCTag{UID: "04A1B2C3D4E5F6", NDEF: records}}
}

func (c *Core) tagSheets() int {
	n := 0
	for _, o := range c.overlays {
		if _, ok := o.(*tagOverlay); ok {
			n++
		}
	}
	return n
}

// tagOK presses OK on the sheet after its first moment.
func tagOK(c *Core) {
	if c.nfc.tag != nil {
		c.overlayShown[c.nfc.tag] = time.Now().Add(-overlayArmDelay)
	}
	c.Key(Named(KeyEnter))
}

// The sheet comes up only on a phone in use, for a tag with something to
// show; a newer tag replaces it; OK opens the link in the browser.
func TestNFCTagSheet(t *testing.T) {
	c := snapCore(t)
	link := ui.NFCRecord{Kind: ui.NFCRecordURI, URI: "https://kario.example/demo"}
	c.nfcTag(tagEvent())
	c.keylock = true
	c.nfcTag(tagEvent(link))
	c.keylock, c.screen.off = false, true
	c.nfcTag(tagEvent(link))
	c.screen.off = false
	if n := c.tagSheets(); n != 0 || c.NFCTagged() != 3 {
		t.Fatalf("%d sheets after a blank tag, a locked phone and a dark one (%d told)", n, c.NFCTagged())
	}
	c.nfcTag(tagEvent(ui.NFCRecord{Kind: ui.NFCRecordText, Text: "first"}))
	c.nfcTag(tagEvent(link))
	if n := c.tagSheets(); n != 1 || c.nfc.tag == nil || c.nfc.tag.link != link.URI {
		t.Fatalf("%d sheets, the last %+v", n, c.nfc.tag)
	}
	tagOK(c)
	if c.tagSheets() != 0 || c.nfc.tag != nil || c.toast == nil || c.toast.body != tr.T("No app opens this link") {
		t.Fatalf("no browser: %d sheets, toast %+v", c.tagSheets(), c.toast)
	}

	browser := &App{M: &Manifest{ID: appBrowser, Name: "Browser"}, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = append(c.apps, browser)
	opened := func() []string {
		var got []string
		for {
			select {
			case m := <-browser.out:
				if m.m.Event == ui.EventOpen {
					got = append(got, m.m.Value)
				}
			default:
				return got
			}
		}
	}
	c.nfcTag(tagEvent(link))
	tagOK(c)
	if got := opened(); c.fg != browser || !slices.Equal(got, []string{"open:" + link.URI}) {
		t.Fatalf("foreground %v, the browser opened %q", c.fg, got)
	}
	c.nfcTag(tagEvent(link))
	c.Key(Named(KeyEsc))
	if got := opened(); c.tagSheets() != 0 || len(got) != 0 {
		t.Errorf("Back: %d sheets, the browser opened %q", c.tagSheets(), got)
	}
}

// opens drains a's queue: the deep links it was opened with.
func opens(a *App) []string {
	var got []string
	for {
		m, ok := next(a)
		if !ok {
			return got
		}
		if m.T == ui.MsgEvent && m.Event == ui.EventOpen {
			got = append(got, m.Value)
		}
	}
}

// A tag's link that an app declared (a payment app's on a merchant's tag:
// tap to pay on a phone whose NFC only reads) goes to that app in the
// browser's place. The sheet names the app; OK, once the sheet has been up
// its first moment, opens it with the link and the tag as where it came
// from; Back opens nothing; several apps are a choice. A locked phone shows
// nothing: the sheet comes when nfcd tells of the tag again, unlocked. Any
// other web link still goes to the browser.
func TestNFCTagOpensDeclaredApp(t *testing.T) {
	c := snapCore(t)
	app := func(id, name string, links ...string) *App {
		a := &App{M: &Manifest{ID: id, Name: name, Links: links}, running: true, ready: true, out: make(chan outbound, 64)}
		c.apps = append(c.apps, a)
		return a
	}
	browser := app(appBrowser, "Browser")
	wallet := app("com.phone.wallet", "Feiqian", "feiqian:", "https://pay.feiqian.example/kpay")
	order := ui.NFCRecord{Kind: ui.NFCRecordURI, URI: "feiqian://pay?prepay_id=wx2026121300001"}
	fromTag := ui.Link{URL: order.URI, From: ui.LinkFromTag, FromName: tr.T("NFC tag")}

	c.keylock = true
	c.nfcTag(tagEvent(order))
	if _, ok := linkOpened(t, wallet); ok || c.tagSheets() != 0 {
		t.Fatalf("locked: %d sheets, opened %v", c.tagSheets(), ok)
	}
	c.keylock = false
	c.nfcTag(tagEvent(order))
	o := c.nfc.tag
	if o == nil || o.link != order.URI || !slices.Equal(o.apps, []*App{wallet}) || o.footer(true) != tr.T("OK open with “%s” · Back cancel", "Feiqian") {
		t.Fatalf("unlocked: the sheet %+v", o)
	}
	c.Key(Named(KeyEnter))
	if _, ok := linkOpened(t, wallet); ok || c.tagSheets() != 1 {
		t.Fatalf("OK in the sheet's first moment: %d sheets, opened %v", c.tagSheets(), ok)
	}
	tagOK(c)
	if l, ok := linkOpened(t, wallet); !ok || l != fromTag || c.fg != wallet || c.tagSheets() != 0 || len(opens(browser)) != 0 {
		t.Fatalf("opened with %+v (%v), want %+v; in front %v", l, ok, fromTag, c.fg)
	}

	declared := ui.NFCRecord{Kind: ui.NFCRecordURI, URI: "https://pay.feiqian.example/kpay/c?code=1"}
	c.nfcTag(tagEvent(declared))
	tagOK(c)
	if l, ok := linkOpened(t, wallet); !ok || l.URL != declared.URI || len(opens(browser)) != 0 {
		t.Fatalf("a declared https link: opened with %+v (%v)", l, ok)
	}
	for _, uri := range []string{"https://pay.feiqian.example/kpayx", "https://kario.example/demo"} {
		c.nfcTag(tagEvent(ui.NFCRecord{Kind: ui.NFCRecordURI, URI: uri}))
		tagOK(c)
		if got := opens(browser); !slices.Equal(got, []string{"open:" + uri}) || len(opens(wallet)) != 0 {
			t.Fatalf("%s: the browser opened %q", uri, got)
		}
	}
	c.nfcTag(tagEvent(order))
	c.Key(Named(KeyEsc))
	if c.tagSheets() != 0 || len(opens(wallet)) != 0 || len(opens(browser)) != 0 {
		t.Fatalf("Back: %d sheets", c.tagSheets())
	}

	sample := app("com.example.pay", "Pay sample", "feiqian:")
	c.nfcTag(tagEvent(order))
	if f := c.nfc.tag.footer(true); f != tr.T("OK choose an app · Back cancel") {
		t.Fatalf("two apps: %q", f)
	}
	tagOK(c)
	picker, ok := overlayOf[*shareOverlay](c)
	if !ok || !slices.Equal(picker.targets, []*App{wallet, sample}) || len(opens(wallet))+len(opens(sample)) != 0 {
		t.Fatalf("two apps: no choice, %T", c.overlays)
	}
	c.overlayShown[picker] = time.Now().Add(-overlayArmDelay)
	c.Key(Runes("2"))
	if l, ok := linkOpened(t, sample); !ok || l != fromTag || len(opens(wallet)) != 0 {
		t.Fatalf("the second app: %+v (%v)", l, ok)
	}
}
