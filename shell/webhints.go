package shell

import (
	"time"

	"github.com/kario-os/kario/ui"
)

// Link hints (14 §5), as a keyboard's browser gives them: on a web page,
// l with no shortcut of the host app's on it labels every link, button
// and field on the screen, its frames' too, with letters of the home row,
// which the page's nav.js draws over it as big as the Shell's text (Large
// text); typing a label opens what it is on as OK does (a field takes the
// focus for typing), Back or a character no label goes on with ends them.
// L (Shift and l) labels them the same way, and typing a label only
// brings the focus there, as the arrows would; on a link the host app is
// told so (the "web" event's Hinted), and the browser opens it in a new
// page, as on OK held. l is free on the
// browser's page, says "link" (and lianjie), and its keycap's Fn character
// on ref-qwerty is no digit, so it takes no digit's shortcut from the Fn
// layer (Key tries that first). nav.js's labels leave it out
// (HINT_KEYS), so typed again it ends them. A 9-key pad types no letter
// outside a text field and has its digits for the browser's own keys: it
// is offered no hints, whose labels it could not type.

const (
	webHintRune      = "l"
	webHintFocusRune = "L"
)

// webHintView is the live web view of the focused web node n, nil if
// there is none or a text field of its page has the keys.
func (c *Core) webHintView(a *App, v *View, n *ui.Node) *webView {
	if n == nil || n.Kind != ui.KindWeb {
		return nil
	}
	wv := c.webviews[webKey(a, v, n)]
	if wv == nil || wv.proc.ended || wv.edit != "" {
		return nil
	}
	return wv
}

// webHintKey starts the hints on a hint key, which no shortcut of the
// app's took.
func (c *Core) webHintKey(a *App, v *View, n *ui.Node, k Key) bool {
	r := string(k.Runes)
	if r != webHintRune && r != webHintFocusRune || k.Long || k.Retype || k.Chr > 0 {
		return false
	}
	wv := c.webHintView(a, v, n)
	if wv == nil {
		return false
	}
	c.webHints(wv, r == webHintFocusRune)
	return true
}

// webHints asks the page for its hints, those that only bring the focus
// with focus. The characters typed and Back go to it from now, before it
// says it shows them: a character it labels nothing with comes back
// (webUnused), Back with no hints to end is its Back.
func (c *Core) webHints(wv *webView, focus bool) {
	wv.hints, wv.hintFocus = true, focus
	wv.hintFrom, wv.hintTyped = [2]string{wv.focus, wv.link}, time.Time{}
	m := map[string]any{"t": "key", "key": "hints"}
	if focus {
		m["focus"] = true
	}
	if z := c.largeTextZoom(); z > 0 {
		m["zoom"] = z
	}
	wv.send(m)
	c.postFrame()
}

// webHinted: the page labelled n controls; 0 when it had none on the
// screen, -1 when it took no hints (a text field has the keys, no page).
func (c *Core) webHinted(wv *webView, n int) {
	if n > 0 {
		return
	}
	wv.hints = false
	c.postFrame()
	if n == 0 {
		c.showToast(tr.T("No links, buttons or fields on the screen"))
	}
}

// webHintWait: how long after a character typed into the hints that only
// bring the focus a phone-webview whose states say no Picked may say the
// ring came to a link, for the host app to be told: a frame's link comes
// in a later state than the one that ends the hints, once phone-webview
// took the page's focus into the frame (webview/view.c's hint_on).
var webHintWait = 3 * time.Second

// webHintPicked: since a character typed into the hints that only bring
// the focus, the last thing the page was given, the page's state just
// taken is the first to say a label brought the ring (picked: the
// state's Picked), and it is on a link: that link's label was typed, the
// ring there already or not. For a frame's label it is the state that
// says the frame's link, however late. From a phone-webview that says no
// Picked (its ready no picks), it is the first state to have them ended
// and the ring on a link where it was not when they were asked for,
// within webHintWait; there a character no label goes on with ends them
// too, the ring left where it was, so a label of the link the ring was
// already on tells nothing.
func (c *Core) webHintPicked(wv *webView, picked bool) bool {
	if wv.hintTyped.IsZero() {
		return false
	}
	if wv.proc.picks {
		if !picked {
			return false
		}
		wv.hintTyped = time.Time{}
		return wv.link != ""
	}
	if wv.hints || wv.link == "" || [2]string{wv.focus, wv.link} == wv.hintFrom {
		return false
	}
	typed := wv.hintTyped
	wv.hintTyped = time.Time{}
	return time.Since(typed) <= webHintWait
}

// webHintedEvent is the host app's "web" event of the page's state whose
// link a hint brought the ring to (Hinted).
func (c *Core) webHintedEvent(wv *webView) {
	c.webEvent(wv.proc.app, wv.key, ui.WebState{URL: wv.url, Title: wv.title, Loading: wv.loading, CanBack: wv.canBack,
		CanForward: wv.canForward, Zoom: wv.zoom, Error: wv.err, Link: wv.link, Scroll: wv.scroll, Hinted: true})
}

// webHintEntries are the Options menu's entries that start the hints on
// the focused web node, each with its hint key where a shortcut of the
// app's does not take it first; none on a 9-key pad.
func (c *Core) webHintEntries(a *App, v *View, n *ui.Node) []menuEntry {
	if c.nineKeys() || c.webHintView(a, v, n) == nil {
		return nil
	}
	at := webKey(a, v, n)
	entry := func(label, key string, focus bool) menuEntry {
		fn := string(c.fnRunes([]rune(key)))
		if act, _ := shortcut(v, n, key); act != nil {
			key = ""
		} else if act, _ := shortcut(v, n, fn); fn != key && act != nil {
			key = ""
		}
		return menuEntry{group: tr.T("System"), label: label, key: key, run: func() {
			if wv := c.webviews[at]; wv != nil && !wv.proc.ended && wv.edit == "" {
				c.webHints(wv, focus)
			}
		}}
	}
	return []menuEntry{entry(tr.T("Label the links"), webHintRune, false),
		entry(tr.T("Label the links to move the focus"), webHintFocusRune, true)}
}
