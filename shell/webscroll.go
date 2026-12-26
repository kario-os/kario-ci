package shell

import (
	"math"
	"slices"
	"time"

	"github.com/kario-os/kario/ui"
)

// A finger dragged up or down on a web page scrolls the page, as in a
// phone's browser (10-keyboard-interaction-model.md §2.1; report 018 §7.1:
// without a keyboard the 6T had no way to scroll one). The Shell follows
// such a drag, not the renderer: the frame offers it no scroll of the body
// on a page that shows a web page (frameDrag), and the body does not move
// under the finger either. From where the finger came down on the page's
// picture (webSpotAt) phone-webview hears how far the page goes at every
// move, in its surface's pixels (message scroll), and WebKit takes that as
// a touchpad's scroll at the finger: what a wheel there scrolls scrolls, a
// nested scroller first, then the page. Let go still moving, the page
// goes on as phone-paint flings the body (paint/src/gesture.rs), from the
// finger's speed measured as phone-paint measures it, until it slows down,
// a finger comes down anywhere or the page no longer shows. A drag beside
// the page's picture, or before the page shows a frame, does nothing.

// The fling, gesture.rs's: let go faster than webFlingMin (logical pixels
// a second), the page goes on, slowing down by a factor e every
// webFriction, until slower than webFlingStop; never faster than
// webFlingMax. The finger's speed is taken over its reports of the last
// touchHorizon; held still longer than touchStill before it lifts, it let
// go at rest. webFlingStep: how often a flung page is sent on, a panel's
// period.
const (
	webFlingMin  = 50.0
	webFlingStop = 20.0
	webFlingMax  = 6000.0
	webFriction  = 325 * time.Millisecond
	touchHorizon = 80 * time.Millisecond
	touchStill   = 50 * time.Millisecond
	webFlingStep = 16 * time.Millisecond
)

// touchTrack is a finger's last reports: when and where.
type touchTrack struct {
	pts []touchPoint
}

type touchPoint struct {
	at   time.Time
	x, y float64
}

// add is a report at x, y, at; one where the last was makes none (a
// touchscreen's lifting names no new place, and the same place later
// would slow it down).
func (k *touchTrack) add(at time.Time, x, y float64) {
	if n := len(k.pts); n > 0 {
		last := k.pts[n-1]
		if last.x == x && last.y == y {
			return
		}
		if at.Before(last.at) {
			at = last.at
		}
	}
	k.pts = append(k.pts, touchPoint{at, x, y})
	for len(k.pts) > 2 && at.Sub(k.pts[0].at) > touchHorizon {
		k.pts = k.pts[1:]
	}
}

// speed is how fast the finger went down (logical pixels a second) when it
// lifted at up: the slope of its reports over the last touchHorizon (least
// squares), none if it was held still before.
func (k *touchTrack) speed(up time.Time) float64 {
	return k.slope(up, func(p touchPoint) float64 { return p.y })
}

// sideSpeed is speed to the right.
func (k *touchTrack) sideSpeed(up time.Time) float64 {
	return k.slope(up, func(p touchPoint) float64 { return p.x })
}

func (k *touchTrack) slope(up time.Time, of func(touchPoint) float64) float64 {
	n := len(k.pts)
	if n == 0 || up.Sub(k.pts[n-1].at) > touchStill {
		return 0
	}
	last := k.pts[n-1].at
	var ts, ys []float64
	for _, p := range k.pts {
		if last.Sub(p.at) <= touchHorizon {
			ts, ys = append(ts, p.at.Sub(last).Seconds()), append(ys, of(p))
		}
	}
	if len(ts) < 2 {
		return 0
	}
	mean := func(v []float64) float64 {
		s := 0.0
		for _, x := range v {
			s += x
		}
		return s / float64(len(v))
	}
	tm, ym := mean(ts), mean(ys)
	var num, den float64
	for i := range ts {
		num += (ts[i] - tm) * (ys[i] - ym)
		den += (ts[i] - tm) * (ts[i] - tm)
	}
	if den <= 1e-9 {
		return 0
	}
	return math.Max(-webFlingMax, math.Min(webFlingMax, num/den))
}

// webDrag is a drag up or down from the body of a page that shows a web
// page: it scrolls the page of wv (nil: it came down off its picture, and
// does nothing) from spot, sent so far (the surface's pixels down the
// page), the finger's reports tracked for its speed.
type webDrag struct {
	wv    *webView
	spot  webSpot
	sent  int
	track touchTrack
}

// webFling is a page let go still moving, at v (logical pixels a second
// down the page) from start, the wheel at x, y of its surface: flung so
// far, after dragged by the finger (the surface's pixels).
type webFling struct {
	wv             *webView
	x, y           int
	k, v           float64
	start          time.Time
	flung, dragged int
	gesture        string
}

// showsWeb: page v shows a web page.
func showsWeb(v *View) bool {
	return slices.ContainsFunc(v.S.Body, func(n ui.Node) bool { return n.Kind == ui.KindWeb })
}

// webDragFrom is what touch t, dragged up or down past the slop on the body
// of the page on top, does to a web page: nil on a page that shows none.
func (c *Core) webDragFrom(t *touchState) *webDrag {
	a := c.current()
	if a == nil || a.top() == nil || !showsWeb(a.top()) {
		return nil
	}
	d := &webDrag{}
	if wv, s := c.webUnder(t); wv != nil {
		d.wv, d.spot = wv, *s
		d.track.add(t.at, t.x0, t.y0)
	}
	return d
}

// webUnder is the web view of the page whose picture touch t came down on,
// on the page on top, and the spot there; nil off a web page's picture,
// before it shows a frame of its own, or with its web process gone.
func (c *Core) webUnder(t *touchState) (*webView, *webSpot) {
	a := c.current()
	if a == nil || a.top() == nil || t.hit.Node == nil {
		return nil, nil
	}
	at, n := c.tapAt(t.hit.Screen, *t.hit.Node, 0)
	if n == nil || n.Kind != ui.KindWeb {
		return nil, nil
	}
	wv := c.webviews[webKey(a, at.v, n)]
	s := c.webSpotAt(at.v, *t.hit.Node, n, t.x0, t.y0)
	if wv == nil || wv.proc.ended || s == nil {
		return nil, nil
	}
	return wv, s
}

// wheel is where on the page's surface the finger at x, y is: the spot it
// came down on moved as far, which shows the same place of the page as
// long as the page follows it.
func (d *webDrag) wheel(x, y float64) (int, int) {
	return d.spot.on(d.wv, x, y)
}

// webDragTo: the finger dragging t's page is at x, y at at; the page goes
// as far down as the finger went up since it came down.
func (c *Core) webDragTo(t *touchState, x, y float64, at time.Time) {
	d := t.web
	if d.wv == nil {
		return
	}
	d.track.add(at, x, y)
	to := int(math.Round((t.y0 - y) / d.spot.k))
	px, py := d.wheel(x, y)
	webScroll(d.wv, px, py, to-d.sent, false)
	d.sent = to
}

// webDragUp: the finger dragging t's page lifted at x, y at at, after the
// gesture: still moving, the page is flung on, else the drag ends there.
func (c *Core) webDragUp(t touchState, x, y float64, at time.Time, gesture string) {
	d := t.web
	if d.wv == nil {
		c.log.Printf("touch: drag %s: nothing (not on a web page's picture)", gesture)
		return
	}
	px, py := d.wheel(x, y)
	gesture += " on the web page " + d.wv.key
	v := -d.track.speed(at)
	if math.Abs(v) < webFlingMin || !c.webShown(d.wv) {
		webScroll(d.wv, px, py, 0, true)
		c.log.Printf("touch: drag %s: scrolled the page by %d px", gesture, d.sent)
		return
	}
	f := &webFling{wv: d.wv, x: px, y: py, k: d.spot.k, v: v, start: time.Now(), dragged: d.sent, gesture: gesture}
	c.webFlingStop()
	d.wv.fling = f
	c.webFlingOn(f)
}

// webDragCancel: the touchscreen cancelled the finger dragging t's page.
func (c *Core) webDragCancel(t touchState) {
	if d := t.web; d != nil && d.wv != nil {
		px, py := d.wheel(t.x0, t.y0)
		webScroll(d.wv, px, py, 0, true)
		c.log.Printf("touch: drag on the web page %s cancelled: scrolled the page by %d px", d.wv.key, d.sent)
	}
}

// webFlingOn sends f's page on to where the fling has it now, and again a
// step later, until it slows down below webFlingStop or its page no longer
// shows.
func (c *Core) webFlingOn(f *webFling) {
	if f.wv.fling != f {
		return
	}
	if !c.webShown(f.wv) {
		c.webFlingEnd(f, 0, "; stopped: the page no longer shows")
		return
	}
	tau := webFriction.Seconds()
	e := math.Exp(-time.Since(f.start).Seconds() / tau)
	to := int(math.Round(f.v * tau * (1 - e) / f.k))
	if math.Abs(f.v*e) < webFlingStop {
		c.webFlingEnd(f, to-f.flung, "")
		return
	}
	webScroll(f.wv, f.x, f.y, to-f.flung, false)
	f.flung = to
	time.AfterFunc(webFlingStep, func() { c.Post(func() { c.webFlingOn(f) }) })
}

// webFlingEnd ends f, its page sent dy more; why is said after the rest.
func (c *Core) webFlingEnd(f *webFling, dy int, why string) {
	f.wv.fling = nil
	f.flung += dy
	webScroll(f.wv, f.x, f.y, dy, true)
	c.log.Printf("touch: drag %s: scrolled the page by %d px, flung at %.0f px/s%s", f.gesture, f.dragged+f.flung, f.v, why)
}

// webFlingStop: a finger came down, which stops a page flung where it is,
// as phone-paint's body flung (true: it stopped one).
func (c *Core) webFlingStop() bool {
	stopped := false
	for _, wv := range c.webviews {
		if f := wv.fling; f != nil {
			c.webFlingEnd(f, 0, "; stopped by a finger")
			stopped = true
		}
	}
	return stopped
}

// webShown: wv's page shows, on a lit screen, its web process alive.
func (c *Core) webShown(wv *webView) bool {
	return c.webviews[wv.key] == wv && wv.visible && !wv.proc.ended && !wv.crashed && !c.screen.dark()
}

// webScroll has wv's page scrolled dy of its surface's pixels down (the
// page's content going up), the wheel at x, y; end: the drag's last, its
// fling's included.
func webScroll(wv *webView, x, y, dy int, end bool) {
	if dy == 0 && !end {
		return
	}
	m := map[string]any{"t": "scroll", "x": x, "y": y, "dx": 0, "dy": dy}
	if end {
		m["end"] = true
	}
	wv.send(m)
}
