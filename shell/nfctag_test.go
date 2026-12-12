package shell

import (
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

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
	}})
	want := []string{"tel:+8610123", "Kario demo", "https://kario.example/demo", "line one", "line two [2J", "plain", "http://second.example"}
	if !slices.Equal(o.lines, want) || o.link != "https://kario.example/demo" {
		t.Errorf("lines %q, link %q", o.lines, o.link)
	}
	if f := o.frame(nil); f.Title != tr.T("NFC tag") || f.Footer[0] != tr.T("OK open · Back cancel") {
		t.Errorf("frame %+v", f)
	}
	long := newTagOverlay(ui.NFCTag{NDEF: []ui.NFCRecord{{Kind: ui.NFCRecordText, Text: strings.Repeat("x\n", 20)}}})
	if len(long.lines) != tagLines || long.link != "" || long.footer(true) != tr.T("OK or Back dismisses") {
		t.Errorf("%d lines, link %q", len(long.lines), long.link)
	}
	for _, uri := range []string{"javascript:alert(1)", "https:///nohost", "file:///etc/passwd"} {
		if o := newTagOverlay(ui.NFCTag{NDEF: []ui.NFCRecord{{Kind: ui.NFCRecordURI, URI: uri}}}); o.link != "" {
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
	c.Key(Named(KeyEnter))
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
	c.Key(Named(KeyEnter))
	if got := opened(); c.fg != browser || !slices.Equal(got, []string{"open:" + link.URI}) {
		t.Fatalf("foreground %v, the browser opened %q", c.fg, got)
	}
	c.nfcTag(tagEvent(link))
	c.Key(Named(KeyEsc))
	if got := opened(); c.tagSheets() != 0 || len(got) != 0 {
		t.Errorf("Back: %d sheets, the browser opened %q", c.tagSheets(), got)
	}
}
