package shell

import "github.com/kario-os/kario/ui"

// The page keys every web node has (14 §5), below the host app's own: a
// keyboard's Page Up, Page Down, Home and End (Fn + the arrows on the
// QWERTY keypads) scroll the focused page a screen up or down or to its
// top or bottom, and on a 9-key pad 2 and 8 a screen where the app's screen
// has no action on them. They scroll as web.control's scroll does (the
// browser's digits), so a help page, a store page or a mini-program's
// article pages as the browser's does; the browser has its digits as
// actions, which go first, and no second scroll follows. Outside the
// page's text fields only (in one a digit types). A page that holds the
// keys, or listens for them (a map, a game, slides), has them first, as it
// has the characters: the named keys go to it as its key presses
// (webview/nav.js's pageKey), as 2 and 8 do (webNodeKey), and one it lets
// by comes back (webUnused) to scroll. While its link hints are up every
// page has the named keys first: nav.js ends the hints on one, as on an
// arrow, and it then goes on as without them. A page in full screen (a
// video) does not scroll under it.

var webPageKeys = map[string]string{KeyPageUp: ui.ScrollUp, KeyPageDown: ui.ScrollDown, KeyFirst: ui.ScrollTop, KeyLast: ui.ScrollBottom}

// webPageKeyNames: the page keys as phone-webview's key and unused
// messages name them.
var webPageKeyNames = map[string]string{KeyPageUp: "pageup", KeyPageDown: "pagedown", KeyFirst: "home", KeyLast: "end"}

var webPageDigits = map[string]string{"2": ui.ScrollUp, "8": ui.ScrollDown}

// webPageKey scrolls the focused web node n's page by k, if k is one of
// its page keys that nothing before took.
func (c *Core) webPageKey(a *App, v *View, n *ui.Node, k Key) bool {
	to := webPageKeys[k.Name]
	if k.Name == KeyRunes && c.nineKeys() {
		to = webPageDigits[string(k.Runes)]
		if act, _ := shortcut(v, n, string(k.Runes)); act != nil {
			return false
		}
	}
	if to == "" {
		return false
	}
	wv := c.webviews[webKey(a, v, n)]
	if wv == nil || wv.proc.ended || wv.edit != "" || wv.fullscreen {
		return false
	}
	if !k.passed && (wv.keys || wv.listens || wv.hints) && k.Name != KeyRunes {
		wv.offer(k, map[string]any{"t": "key", "key": webPageKeyNames[k.Name]})
		return true
	}
	if (wv.keys || wv.hints) && !k.passed {
		return false
	}
	return c.webControl(a, ui.WebControlArgs{Screen: v.S.ID, Node: n.ID, Op: ui.WebScroll, Text: to}) == nil
}
