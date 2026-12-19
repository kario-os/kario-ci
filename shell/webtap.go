package shell

import (
	"math"

	"github.com/kario-os/kario/ui"
)

// A finger's tap on a web page is the page's own, as in a phone's browser
// (10-keyboard-interaction-model.md §2.1): phone-webview clicks where the
// finger came down (its message tap), so that a link there is followed, a
// button pressed, a text field focused with its caret where WebKit puts
// it, and nav.js moves the keys' focus ring there. A long press is still
// Options; a drag up or down scrolls the page (webscroll.go), and one the
// page takes is its own (webtouch.go). A word being composed in the page's
// text field goes to the page before the tap, as before a tap elsewhere in
// the Shell (commitIME): the tap may move the page's focus, and the word
// would go with it; so too before a drag the page takes (webtouch.go). A
// drag that only scrolls moves no focus (nav.js), and the word stays
// composing.

// webSpot is where a finger came down on a web page: x, y of its surface's
// pixels (the page's CSS pixels times its scale), from fx, fy of the frame,
// where a pixel of the surface is drawn k logical pixels wide.
type webSpot struct {
	x, y      int
	fx, fy, k float64
}

// webSpotAt is the spot of the page of web node n, body node i of the
// frame for page v, under a finger at x, y of the frame: the renderer
// draws the page's picture fitted into the node's width and the body's
// area, centred across, at the node's top (paint.rs's picture), the body
// as last laid out and scrolled. Nil where that layout is not of this
// frame, the page shows no frame of its own yet, or x, y is off its
// picture.
func (c *Core) webSpotAt(v *View, i int, n *ui.Node, x, y float64) *webSpot {
	wv, l := c.webviews[webKey(c.current(), v, n)], c.layout
	if wv == nil || wv.file == nil || wv.frames == 0 || wv.crashed || wv.w <= 0 || wv.h <= 0 || l == nil || l.Screen != v.frameScreen ||
		len(l.Nodes) != v.frameNodes || i < 0 || i >= len(l.Nodes) || l.Width <= 0 || l.Area <= 0 {
		return nil
	}
	off := l.Offset
	if v.dragged {
		off = v.dragOff
	}
	w, h := float64(wv.w), float64(wv.h)
	k := math.Min(l.Width/w, l.Area/h)
	px := math.Floor((x - l.Left - (l.Width-w*k)/2) / k)
	py := math.Floor((y - (l.Top + l.Nodes[i].Y - off)) / k)
	if px < 0 || py < 0 || px >= w || py >= h {
		return nil
	}
	return &webSpot{x: int(px), y: int(py), fx: x, fy: y, k: k}
}

// on is where on wv's surface a finger at x, y of the frame is that came
// down on s: s moved as far, within the surface.
func (s webSpot) on(wv *webView, x, y float64) (int, int) {
	px := s.x + int(math.Round((x-s.fx)/s.k))
	py := s.y + int(math.Round((y-s.fy)/s.k))
	return max(0, min(wv.w-1, px)), max(0, min(wv.h-1, py))
}

// webTap has the page of wv clicked at s, a tap of the user's (a press,
// as OK is, for the links its page offers, links.go).
func (c *Core) webTap(wv *webView, s webSpot) {
	wv.presses++
	wv.send(map[string]any{"t": "tap", "x": s.x, "y": s.y})
	c.log.Printf("touch: tap at %.0f,%.0f on the web page %s: %d,%d of its %dx%d", s.fx, s.fy, wv.key, s.x, s.y, wv.w, wv.h)
}
