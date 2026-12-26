package shell

import (
	"strings"
	"time"
)

// A finger on a web page that handles it itself (a map that pans under the
// finger, a canvas, a slider) reaches the page as a touchscreen's, as in a
// phone's browser (10-keyboard-interaction-model.md §2.1, 14 §5). As the
// finger comes down on the page's picture, not at a side edge (Back's), the
// Shell asks phone-webview what the page takes of its drag there (probe):
// the axes along which the page keeps a finger from panning it, by its
// touch-action or its touch listeners under the finger, in a frame there
// the frame's, another origin's too (webview/touch.js).
// Dragged past the slop along one of them, the finger goes to the page
// from where it came down to where it lifts (touch: down, move, up), as
// touch events and pointer events of type touch, and is none of the
// Shell's scroll or ← →; along another it does what it always did. A drag
// past the slop before the page answers waits for the answer, its lifting
// too, at most webProbeWait, and then goes on without it. A word composed
// in the page's text field goes to the page before a drag the page takes,
// not before one that scrolls it. A tap is still a click (webtap.go), a
// long press Options.

// webProbeWait: how long a drag past the slop waits for the page to say
// what it takes of it. An idle page answers within a frame or two; a page
// busy with its own scripts is that much later, as it would be with the
// finger itself (on QEMU without KVM a page's script answers in 0.1 s).
const webProbeWait = 400 * time.Millisecond

// webFinger is a finger come down at spot on the picture of wv's page,
// whose web view was asked what the page takes of its drag: takes once
// answered. waiting: it went past the slop before the answer; lift: it
// lifted then, there (nil: it has not). touching: its drag is the page's,
// moves of it sent, the last at sx, sy of the surface. x, y, at: where it
// is (the frame's logical pixels) and since when; track: its reports, for
// the fling of a drag that turns out to scroll the page.
type webFinger struct {
	wv                          *webView
	spot                        webSpot
	takes                       string
	answered, waiting, touching bool
	lift                        *touchPoint
	moves, sx, sy               int
	x, y                        float64
	at                          time.Time
	track                       touchTrack
}

// webFingerDown: touch t came down on the body of the page on top, not at a
// side edge. On the picture of a web page whose web view gives touches, the
// page is asked what it takes of its drag there.
func (c *Core) webFingerDown(t *touchState) {
	wv, s := c.webUnder(t)
	if wv == nil || !wv.proc.touch || !c.webShown(wv) {
		return
	}
	f := &webFinger{wv: wv, spot: *s, x: t.x0, y: t.y0, at: t.at}
	f.track.add(t.at, t.x0, t.y0)
	t.page = f
	wv.send(map[string]any{"t": "probe", "n": t.n, "x": s.x, "y": s.y})
}

// webProbed: wv's page takes the axes takes ("x", "y", "xy"; "": none) of
// the drag of touch n.
func (c *Core) webProbed(wv *webView, n int, takes string) {
	t := &c.touch
	f := t.page
	if !t.down || t.n != n || f == nil || f.wv != wv || f.answered {
		return
	}
	f.answered, f.takes = true, takes
	if f.waiting {
		c.webFingerGo(t)
	}
}

// webProbeLate: the page has not answered for touch n in time.
func (c *Core) webProbeLate(n int) {
	t := &c.touch
	if f := t.page; t.down && t.n == n && f != nil && f.waiting {
		c.log.Printf("touch: the web page %s did not say within %v what it takes of a drag: it takes none", f.wv.key, webProbeWait)
		c.webFingerGo(t)
	}
}

// webFingerPast: t went past the slop. True: its drag is the page's, or
// waits for the page's answer.
func (c *Core) webFingerPast(t *touchState) bool {
	f := t.page
	if f == nil {
		return false
	}
	if !f.answered {
		f.waiting = true
		n := t.n
		time.AfterFunc(webProbeWait, func() { c.Post(func() { c.webProbeLate(n) }) })
		return true
	}
	return c.webFingerTakes(t)
}

// webFingerGo decides the drag of t that waited for the page's answer (the
// page takes none without one), catches up with where the finger is, and
// lifts it if it lifted meanwhile.
func (c *Core) webFingerGo(t *touchState) {
	f := t.page
	f.waiting = false
	lift := f.lift
	f.lift = nil
	if c.webFingerTakes(t) {
		c.webFingerTo(t, f.x, f.y, f.at)
	} else {
		c.touchPast(t)
		if t.web != nil {
			t.web.track = f.track
		}
		c.touchMove(f.x, f.y, f.at)
	}
	if lift != nil {
		c.userSaves(func() { c.touchUp(lift.x, lift.y, lift.at) })
	}
}

// webFingerTakes: the page takes t's drag along its axis, and has the
// finger come down where it came down, after the word composed in its
// text field (commitIME, as before a tap): the page's script may move or
// drop its focus under the finger (a map blurring its search field), and
// the word would go with it.
func (c *Core) webFingerTakes(t *touchState) bool {
	f := t.page
	axis := "x"
	if t.vertical {
		axis = "y"
	}
	if !f.answered || !strings.Contains(f.takes, axis) || !c.webShown(f.wv) {
		return false
	}
	if v, n := c.imeTarget(); n != nil && c.webviews[webKey(c.current(), v, n)] == f.wv {
		c.commitIME()
	}
	f.touching = true
	f.touch("down", t.x0, t.y0)
	return true
}

// webFingerTo: t's finger is at x, y at at, its drag the page's or waiting
// for the page's answer.
func (c *Core) webFingerTo(t *touchState, x, y float64, at time.Time) {
	f := t.page
	f.x, f.y, f.at = x, y, at
	f.track.add(at, x, y)
	if f.touching {
		f.touch("move", x, y)
	}
}

// webFingerUp: t's finger, its drag the page's, lifted at x, y.
func (c *Core) webFingerUp(t touchState, x, y float64, gesture string) {
	f := t.page
	f.touch("up", x, y)
	c.log.Printf("touch: drag %s: the web page %s's own, as a touchscreen's (it takes %s there), moves sent: %d", gesture, f.wv.key,
		webAxes[f.takes], f.moves)
}

// webFingerCancel: the touchscreen cancelled t's finger.
func (c *Core) webFingerCancel(t touchState) {
	if f := t.page; f != nil && f.touching {
		f.touch("cancel", f.x, f.y)
		c.log.Printf("touch: drag on the web page %s as a touchscreen's cancelled, moves sent: %d", f.wv.key, f.moves)
	}
}

var webAxes = map[string]string{"x": "sideways drags", "y": "drags up and down", "xy": "drags every way"}

// touch sends a step of the finger at x, y of the frame to the page, where
// it is on the surface (a move to where the last was is none).
func (f *webFinger) touch(phase string, x, y float64) {
	px, py := f.spot.on(f.wv, x, y)
	if phase == "move" {
		if px == f.sx && py == f.sy {
			return
		}
		f.moves++
	}
	f.sx, f.sy = px, py
	f.wv.send(map[string]any{"t": "touch", "phase": phase, "x": px, "y": py})
}
