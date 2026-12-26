package main

import (
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/web/reader"
)

// Reading mode: on a phone with too little memory for the browser the
// Shell starts it with "read:" deep links only
// (14-tui-route-and-app-framework.md §5). A link opens as its text,
// fetched and taken out here in the app's sandbox (web/reader), on a
// screen of its own over the pages read before, its links in the menu; no
// web view starts. On a page, * reads the page shown the same way, over
// the page screen (readOver).

const readPrefix = "read:"

// readAgent is who reading mode says it is to sites.
const readAgent = "Mozilla/5.0 (Linux; Mobile) Kario/0.6"

func readID(n int) string { return readPrefix + itoa(n) }

// readScreen is the n-th page read: loading, failed (why), or its text.
// Over a page (readOver: the page screen under it), a page with no text
// says why in a line: it came without its cookies and scripts.
func (b *browser) readScreen(n int, page *reader.Page, why string) ui.Screen {
	u := b.reads[n]
	s := ui.Screen{ID: readID(n), Title: tr.T("Loading · %s", host(u)), Actions: []ui.Action{
		{ID: ui.WebReload, Label: tr.T("Reload"), Key: "r"},
		{ID: "share", Label: tr.T("Share address"), Key: "h"},
	}}
	switch {
	case why != "":
		s.Title = tr.T("Cannot open · %s", host(u))
		s.Body = []ui.Node{{Kind: ui.KindText, Text: why}}
	case page != nil && page.Markdown == "" && b.onPage:
		s.Title = firstOf(page.Title, host(u))
		s.Body = []ui.Node{{Kind: ui.KindText, Text: tr.T("No text came back: this page most likely shows it only with its scripts or a sign-in.")}}
	case page != nil:
		s.Title = firstOf(page.Title, host(u))
		s.Body = []ui.Node{{Kind: ui.KindDoc, Text: firstOf(page.Markdown, tr.T("This page has no text to read."))}}
	default:
		s.Body = []ui.Node{sdk.Styled(ui.StyleDim, tr.T("Opening…"))}
	}
	if b.onPage {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Reading mode: the page's text, fetched again without its cookies or scripts; its links in the menu.")))
	} else {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Reading mode: the page's text, its links in the menu. The browser itself needs a phone with 4 GB of memory or more.")))
	}
	return s
}

// readOver reads the page shown in reading mode (* on it), on a screen over
// the page screen: its address fetched again, as a link read is. The page
// stays as it was under it, and Back shows it again.
func (b *browser) readOver() {
	if b.cur == nil {
		return
	}
	b.reads = []string{b.cur.address()}
	b.push(b.readScreen(0, nil, ""))
	b.fetch(0)
}

// read opens link u in reading mode: over the pages read when more, as the
// only one otherwise (a link handed over).
func (b *browser) read(u string, more bool) {
	if !more || len(b.reads) == 0 {
		b.reads = []string{u}
		b.letGo()
		b.app.Reset(b.readScreen(0, nil, ""))
	} else {
		b.reads = append(b.reads, u)
		b.app.Push(b.readScreen(len(b.reads)-1, nil, ""))
	}
	b.fetch(len(b.reads) - 1)
}

// fetch reads the n-th page again; what comes back for a screen gone or
// another page's is dropped.
func (b *browser) fetch(n int) {
	u := b.reads[n]
	b.app.Update(b.readScreen(n, nil, ""))
	go func() {
		page, err := readPage(b.client, u)
		b.app.Post(func() {
			if n >= len(b.reads) || b.reads[n] != u {
				return
			}
			if err != nil {
				b.app.Update(b.readScreen(n, nil, err.Error()))
				return
			}
			b.app.Update(b.readScreen(n, page, ""))
		})
	}()
}

// readAction runs an action of a page read; false for another screen's.
func (b *browser) readAction(e sdk.ActionEvent) bool {
	n := atoi(strings.TrimPrefix(e.Screen, readPrefix))
	if !strings.HasPrefix(e.Screen, readPrefix) || n < 0 || n >= len(b.reads) {
		return false
	}
	switch {
	case strings.HasPrefix(e.Action, "link:") && e.Value != "":
		b.reads = b.reads[:n+1]
		b.read(e.Value, true)
	case e.Action == ui.WebReload:
		b.fetch(n)
	case e.Action == "share":
		b.app.Go(ui.CapShareOpen, ui.ShareArgs{Kind: "link", URL: b.reads[n], Text: host(b.reads[n])}, nil, func(err error) {
			if err != nil && !ui.Cancelled(err) {
				b.app.Toast(tr.T("Cannot share: %s", sdk.Reason(err)))
			}
		})
	}
	return true
}

// readPopped: the page read on screen went.
func (b *browser) readPopped(screen string) {
	if n := atoi(strings.TrimPrefix(screen, readPrefix)); strings.HasPrefix(screen, readPrefix) && n >= 0 && n < len(b.reads) {
		b.reads = b.reads[:n]
	}
}

// readPage fetches web page u and takes its text out.
func readPage(client *http.Client, u string) (*reader.Page, error) {
	base, err := url.Parse(u)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, errors.New(tr.T("Reading mode opens web addresses (http and https) only"))
	}
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", readAgent)
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New(tr.T("The site answered %d", res.StatusCode))
	}
	if ct, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type")); ct != "" && ct != "text/html" && ct != "application/xhtml+xml" && ct != "text/plain" {
		return nil, errors.New(tr.T("Reading mode shows web pages, not %s", ct))
	}
	return reader.Extract(res.Body, res.Request.URL)
}

func newReadClient() *http.Client { return &http.Client{Timeout: 20 * time.Second} }
