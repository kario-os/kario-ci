package main

import (
	"slices"
	"strings"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// The links in a message, each an "Open link" in its Options: written
// with http:// or https://, or without, starting www. or a host under a
// common top-level domain ("t.cn/x"); a link starts where a word does and
// the punctuation ending a sentence after it is not its. The system opens
// one (link.open) once the user said yes to it, naming the sender, with
// the app that declared it or the browser (22-developer-api.md §1.1).

// linksMax bounds the links of one message its Options offer.
const linksMax = 5

// linkLabelMax bounds the link an "Open link" shows, in characters.
const linkLabelMax = 32

// linkTLDs are the top-level domains a link written without its scheme or
// www. ends its host in.
var linkTLDs = []string{"cn", "com", "net", "org", "gov", "edu", "info", "biz", "top", "xyz", "vip", "shop", "site", "online",
	"io", "co", "cc", "me", "tv", "app", "dev", "hk", "mo", "tw", "sg", "jp", "kr", "uk", "us", "de", "fr", "eu", "es", "ru"}

// msgLink is a link in a message: url with its scheme, text as written.
type msgLink struct {
	url, text string
}

// messageLinks are the links in text, in order, each once, at most
// linksMax.
func messageLinks(text string) []msgLink {
	var out []msgLink
	for i := 0; i < len(text) && len(out) < linksMax; i++ {
		if !alnum(text[i]) || i > 0 && midLink(text[i-1]) {
			continue
		}
		n := 0
		for i+n < len(text) && linkByte(text[i+n]) {
			n++
		}
		s := trimLinkEnd(text[i : i+n])
		u := linkURL(s)
		if u == "" {
			continue
		}
		if !slices.ContainsFunc(out, func(l msgLink) bool { return l.url == u }) {
			out = append(out, msgLink{url: u, text: s})
		}
		i += len(s) - 1
	}
	return out
}

// linkURL is s with its scheme if s is a link, else "".
func linkURL(s string) string {
	low := strings.ToLower(s)
	for _, p := range []string{"https://", "http://"} {
		if rest, ok := strings.CutPrefix(low, p); ok {
			if rest != "" && alnum(rest[0]) {
				return s
			}
			return ""
		}
	}
	host := low
	if k := strings.IndexAny(host, "/?#:"); k >= 0 {
		host = host[:k]
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 || strings.ContainsAny(host, "@!$&'()*+,;=%[]~_") || slices.Contains(labels, "") {
		return ""
	}
	if labels[0] == "www" || slices.Contains(linkTLDs, labels[len(labels)-1]) {
		return "https://" + s
	}
	return ""
}

// trimLinkEnd drops what ends a sentence after a link, and a bracket it
// does not open.
func trimLinkEnd(s string) string {
	for s != "" {
		last := s[len(s)-1]
		switch {
		case strings.IndexByte(".,;:!?'\"*", last) >= 0:
		case last == ')' && strings.Count(s, ")") > strings.Count(s, "("):
		case last == ']' && strings.Count(s, "]") > strings.Count(s, "["):
		default:
			return s
		}
		s = s[:len(s)-1]
	}
	return s
}

func alnum(b byte) bool {
	return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9'
}

// linkByte: b may be in a link.
func linkByte(b byte) bool {
	return alnum(b) || strings.IndexByte("-._~:/?#[]@!$&'()*+,;=%", b) >= 0
}

// midLink: a link goes on through b, so none starts after it (the
// system's rule for a message's link, shell/links.go).
func midLink(b byte) bool {
	return alnum(b) || strings.IndexByte("-._~/?#@$&*+=%", b) >= 0
}

// linkLabel is a link as its "Open link" shows it.
func linkLabel(text string) string {
	if r := []rune(text); len(r) > linkLabelMax {
		return string(r[:linkLabelMax-1]) + "…"
	}
	return text
}

// linkActions are the "Open link" actions of a message's links, the
// first on o.
func linkActions(x ui.SMS) []ui.Action {
	var out []ui.Action
	for i, l := range messageLinks(x.Text) {
		a := ui.Action{ID: linkAction + string(rune('0'+i)), Label: tr.T("Open link %s", linkLabel(l.text))}
		if i == 0 {
			a.Key = "o"
		}
		out = append(out, a)
	}
	return out
}

// linkAction starts the ID of an "Open link", the link's place following.
const linkAction = "link-"

// openLink asks the system to open the n-th link of message x.
func (m *messages) openLink(x ui.SMS, n int) {
	links := messageLinks(x.Text)
	if n < 0 || n >= len(links) {
		return
	}
	m.app.Go(ui.CapLinkOpen, ui.LinkOpenArgs{URL: links[n].url, SMS: x.ID}, nil, func(err error) {
		switch {
		case err == nil || ui.Cancelled(err):
		case strings.HasSuffix(err.Error(), ui.ErrNoHandler):
			m.app.Toast(tr.T("No app opens this link"))
		default:
			m.app.Toast(tr.T("Failed: %v", sdk.Reason(err)))
		}
	})
}
