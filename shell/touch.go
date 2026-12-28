package shell

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// Touch is a second way to the keys, on a phone with a touchscreen (the
// renderer's feature "touch", 23-renderer-protocol.md §3;
// 10-keyboard-interaction-model.md §2.1). The renderer follows one finger
// and says where it is, in logical pixels of the frame, and what it came
// down on as drawn there; every gesture does what keys do, as the keys
// would do it:
//
//   - a tap on a body node (a list's row, a grid's tile) puts the focus
//     there and presses OK (an input field takes the focus only; a web
//     page takes the tap where it came down, webtap.go);
//   - a tap on the soft keys' bar presses the soft key under it: Options,
//     OK, the page's own key;
//   - a tap on the title bar, or a swipe in from a side edge (backEdge),
//     is Back (over a full-screen overlay too: the viewfinder);
//   - a finger dragged up or down on the body scrolls it, the content
//     following the finger, where it is taller than its area (dragScroll),
//     and moves nothing where all of it shows; on a web page it scrolls
//     the page, flung on if let go still moving (webscroll.go), and never
//     the body, but where the page takes the finger itself (a map, a
//     canvas: its touch-action or touch listeners there) a drag the way it
//     takes it is the page's own, as a touchscreen's, sideways too
//     (webtouch.go); on the standby screen and
//     over a menu or dialog it moves the focus a step each touchStep it
//     goes (up: the focus goes down);
//   - a finger dragged down from the status bar pulls the notification
//     centre down, and one dragged up on it from the end of its list is
//     Back, which pushes it back up (pullPanel);
//   - on a phone whose SKU has a touchscreen, a swipe up from the bottom
//     edge goes home, the app in front kept in the background as the end
//     key leaves it, and one held there opens the task switcher
//     (homeSwipe): no page takes it, a web page or a full-screen overlay
//     neither;
//   - on such a phone a swipe to the right along the bottom edge brings
//     the app before in the recent apps forward, and one to the left the
//     one after it again, as the task switcher switches (switchApp);
//   - a swipe to the left or the right is → or ← (the next or previous
//     photo, a setting's value; ← goes back on a plain list);
//   - with the focus on a text field, a finger dragged sideways takes its
//     caret with it, over the characters as the renderer drew them, and
//     past the ends of those shown scrolls them (caretdrag.go); from a
//     renderer that does not say where, a character each touchCaret it
//     goes (to the left: the caret goes left), as the keys' ← → do;
//   - a tap on a progress bar, or a swipe along it, is the digit for the
//     tenth of it where the finger is, where the page binds the digits (a
//     player's 0–9, docs/10 §2): it goes there;
//   - a long press on a body node puts the focus there and opens Options
//     (the node's actions first: the menu key, docs/10 §1);
//   - over a menu or a dialog a tap on an entry, a choice or a tile picks
//     it, with the arrows and OK as the keys would (overlayTouch), and a
//     tap around it is Back, which closes it.
//
// A touch never lights the screen, and the locked keypad takes none but
// over a dialog (an incoming call): in a pocket nothing happens; one from
// a touchscreen plugged in while locked is taken nowhere (touchFrom). In a
// call one counts only where it cannot be a cheek's (calltouch.go): on
// a call ringing in, with the sound off the earpiece, or once a volume
// key or a finger held on the screen woke touch; a tap on Hang up counts
// at the ear too. The keys a touch presses
// carry the time it came down (Key.At), so a dialog that rose under the
// finger takes no answer from it (overlayTakes). Each gesture goes into
// the log with what it did.

// touchState is the finger followed, from its coming down.
type touchState struct {
	// n numbers the touches: a long press's timer is for one of them.
	n    int
	down bool
	// dev: the touchscreen it is on, as the renderer numbers its input
	// devices (0: one that numbers none).
	dev int
	// at: when it came down, where, and on what; top: the overlay on top
	// then (nil: none).
	at     time.Time
	x0, y0 float64
	hit    TouchHit
	top    overlay
	// moved: past touchSlop, no tap; vertical: a drag up or down; caret:
	// a drag sideways in a text field; steps: the focus's or the caret's
	// steps it took (down and right positive).
	moved, vertical, caret bool
	steps                  int
	// field: the caret drag over the characters as drawn (nil: by
	// touchCaret).
	field *caretDrag
	// scroll: the body under a drag, as laid out at the coming down (nil:
	// the renderer said no layout of it; the drag steps the focus).
	scroll *touchScroll
	// web: a drag up or down on a page that shows a web page, which
	// scrolls the web page and not the body (webscroll.go); nil for none.
	web *webDrag
	// page: it came down on a web page's picture whose page was asked what
	// it takes of the drag, which may be the page's own (webtouch.go); nil
	// for none.
	page *webFinger
	// held: the long press went; what the finger does after it is nothing.
	held bool
	// stamped: the renderer says each report's time after the down, by
	// its touchscreen's clock (touchFrom's since); ask: the renderer's
	// ask its long press waits for (touchHeld; 0: none).
	stamped bool
	ask     int64
	// pulled: what the drag did to a page that comes from the top
	// (pullPanel), after which it does nothing; "": none.
	pulled string
	// caught: it came down on the body the renderer was flinging and
	// stopped it (drag.go), or while the Shell flung a web page
	// (webscroll.go): it is no tap and no long press.
	caught bool
	// ear: in a call it came down where a cheek may (touchAtEar): it
	// presses nothing, held still it may wake touch (callHeldUp); but
	// hangup: it came down in a call on Hang up (hangupAt), which it
	// presses lifted still, at the ear or not, past the long press too
	// (callHangupTap).
	ear, hangup bool
	// edge: it came down at a side edge, the way a swipe from there that
	// is Back goes (backEdge: 1 to the right, -1 to the left); 0 at none.
	edge float64
	// erase: it came down on the on-screen keypad's Backspace, which it
	// pressed then and repeats while held there (keypadDown): no tap, no
	// long press.
	erase bool
	// bar: the input method's candidate rows it came down on (area ime).
	bar []ime.Row
	// home: it came down at the bottom edge (homeEdge), where a drag up
	// goes home, one sideways switches apps (sideUp) and no page has the
	// finger; track: its reports, for how fast it is let go; rest: where
	// it last came to rest touchHome up or more (nil: it has not), held
	// there homeHold opening the task switcher.
	home  bool
	track touchTrack
	rest  *touchPoint
	// before: the last key or touch before it came down (Core.lastKey),
	// which tells a swipe along the bottom edge right after the one before
	// (appSwitch).
	before time.Time
}

// touchScroll is a body a drag scrolls: from the offset it showed at the
// finger's coming down, by as much as the finger goes, to at most max
// (0: all of it shows, the drag moves nothing).
type touchScroll struct {
	v         *View
	l         *Layout
	from, max float64
}

// TouchHit is what a touch came down on, as the renderer drew it: Area is
// soft (Soft: 0, 1, 2 from the left), status, title, ime (Row, and the
// candidate there: Item of the row's items, or none), body (the
// frame for Screen; Node and in a grid Tile, or between nodes), overlay
// (Kind; what it picks: Item, Choice or Tile, or elsewhere on it), outside
// (the screen around a menu or dialog of Kind), idle or boot.
type TouchHit struct {
	Area   string `json:"area"`
	Screen string `json:"screen,omitempty"`
	Node   *int   `json:"node,omitempty"`
	Tile   *int   `json:"tile,omitempty"`
	Soft   int    `json:"soft,omitempty"`
	Row    int    `json:"row,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Item   *int   `json:"item,omitempty"`
	Choice *int   `json:"choice,omitempty"`
	// Key: the on-screen keypad's key (area "keypad"); "" between keys.
	Key string `json:"key,omitempty"`
	// Inset: it came down on a whole phone's dark rows below or above the
	// frame (the 6T's rounded corners and notch), which the renderer
	// puts on the frame's edge there, on what is drawn at it: a swipe from
	// there is the edge's (home, the notification centre), and it is no
	// tap or long press of what it is on, which the finger never touched.
	Inset bool `json:"inset,omitempty"`
}

// The gestures' distances, in logical pixels (0.28 mm on the OnePlus 6T,
// 0.18 mm on the 2.8" target).
const (
	// touchSlop: a finger that moves no further is still a tap.
	touchSlop = 8.0
	// touchStep: how far a finger is dragged for each step of the focus,
	// about a list's row.
	touchStep = 24.0
	// touchEdge: a swipe inwards starting this close to a side edge is
	// Back (backEdge). A finger coming in from the side is first felt with
	// the middle of its tip a few millimetres in (5.6 mm here on the 6T).
	touchEdge = 20.0
	// touchSwipe: how far a finger goes sideways for a swipe, further than
	// up or down; the drag was sideways from the start (past touchSlop).
	// A thumb's swipe is an arc: no straighter than that is asked.
	touchSwipe = 24.0
	// touchCaret: how far a finger is dragged sideways in a text field for
	// each character the caret moves, where the renderer does not say
	// where it drew them: about a character of the body's text.
	touchCaret = 12.0
	// touchPull: how far a finger is dragged down from the status bar to
	// pull the notification centre down, or up on it to push it back.
	touchPull = 24.0
	// touchHome: how far a finger goes up from the bottom edge to go home
	// (homeSwipe), or along it to switch apps (sideUp), about two soft
	// keys' bars (13 mm on the 6T); let go touchFling fast that way
	// (logical pixels a second), as paint/src/gesture.rs's FLING lets a
	// page dragged go through, touchSwipe is enough.
	touchHome  = 48.0
	touchFling = 250.0
)

// homeHold: a finger dragged up touchHome from the bottom edge and held
// there, within touchSlop, this long opens the task switcher (Android's
// recent apps).
const homeHold = 300 * time.Millisecond

// appSwitchHold: the recent apps keep the order the first swipe along the
// bottom edge found them in this long after the last one, unless a key or
// a touch comes first, as Android's quick switch freezes its task list.
const appSwitchHold = 5 * time.Second

// softKeys are the soft keys' bar, left to right.
var softKeys = [3]string{KeyTab, KeyEnter, KeyF2}

// Touch takes what the renderer says the finger it follows did: "down",
// "move", "up" or "cancel", at (x, y); hit is what it came down on.
func (c *Core) Touch(phase string, x, y float64, hit *TouchHit, at time.Time) {
	c.touchFrom(0, phase, x, y, hit, at, -1, -1)
}

// touchFrom is Touch for a finger on touchscreen dev. A touchscreen
// plugged in while locked touches nothing until the unlock
// (inputlock.go); with two touchscreens a finger coming down on either is
// followed, and the other's meanwhile is left alone. since is the
// report's time after the finger's down by the touchscreen's clock, as
// the renderer says it (negative: it says none, and at, when the Shell
// read it, is all there is): where the down said one too, the phase is
// at the down's time and that much after, however late the renderer
// read it, so a tap lifted then is no long press. age is how long before
// the renderer said the down the finger came down, by that clock
// (negative: it says none): the down is that much before at, so a
// renderer late with it makes the long press no later, and a dialog that
// rose meanwhile takes no answer from the finger (Key.At).
func (c *Core) touchFrom(dev int, phase string, x, y float64, hit *TouchHit, at time.Time, since, age time.Duration) {
	if c.factory != nil {
		c.factoryTouch(phase, x, y)
		return
	}
	if c.touchLockedOut(dev, phase) {
		return
	}
	t := &c.touch
	if phase != "down" && t.down && dev != t.dev {
		return
	}
	if phase != "down" && t.stamped && since >= 0 {
		at = t.at.Add(since)
	}
	switch phase {
	case "down":
		if age > 0 {
			at = at.Add(-age)
		}
		c.touchDown(x, y, hit, at)
		c.touch.dev, c.touch.stamped = dev, since >= 0
	case "move":
		if t.down {
			c.touchMove(x, y, at)
		}
	case "up":
		if t.down {
			c.touchMove(x, y, at)
			c.userSaves(func() { c.touchUp(x, y, at) })
		}
	default:
		c.webDragCancel(*t)
		c.webFingerCancel(*t)
		*t = touchState{n: t.n}
	}
}

func (c *Core) topOverlay() overlay {
	if n := len(c.overlays); n > 0 {
		return c.overlays[n-1]
	}
	return nil
}

// touchLong is how long a finger is held for a long press: the long press
// set in Settings › Accessibility, as the keys'.
func (c *Core) touchLong() time.Duration {
	if ms := c.settings.A11y.LongPress; ms > 0 {
		return time.Duration(ms) * time.Millisecond
	}
	return time.Duration(ui.DefaultLongPress) * time.Millisecond
}

func (c *Core) touchDown(x, y float64, hit *TouchHit, at time.Time) {
	if f := c.touch.page; f != nil && f.lift != nil {
		c.webFingerGo(&c.touch)
	}
	n := c.touch.n + 1
	c.touch = touchState{n: n}
	caught := c.webFlingStop()
	if hit == nil || c.screen.dark() {
		return
	}
	top := c.topOverlay()
	_, ringing := top.(*incomingOverlay)
	if _, cell := top.(*cellIncomingOverlay); cell {
		ringing = true
	}
	if !ringing && c.touchAtEar() {
		c.touch = touchState{n: n, down: true, at: at, x0: x, y0: y, hit: *hit, top: top, ear: true, hangup: c.hangupAt(*hit)}
		return
	}
	c.Wake("touch")
	before := c.lastKey
	c.lastKey = c.now()
	c.displayInput()
	if top == nil && c.keylock && !c.anyCall() {
		return
	}
	c.callTouched()
	c.touch = touchState{n: n, down: true, at: at, x0: x, y0: y, hit: *hit, top: top, edge: c.backEdge(x, hit),
		hangup: !ringing && c.anyCall() && c.hangupAt(*hit), caught: caught, home: c.homeEdge(y), before: before}
	if c.touch.home {
		c.touch.track.add(at, x, y)
	}
	if top == nil && hit.Area == "keypad" && c.keypadDown(c.touch) {
		c.touch.erase = true
		return
	}
	if top == nil && hit.Area == "body" {
		c.touch.scroll = c.dragScroll(hit.Screen)
		if c.touch.edge == 0 && !c.touch.home && !hit.Inset {
			c.webFingerDown(&c.touch)
		}
	}
	if top == nil && hit.Area == "ime" {
		c.touch.bar = c.ime.Rows()
	}
	time.AfterFunc(c.touchLong()-time.Since(at), func() { c.Post(func() { c.touchHeld(n) }) })
}

// backEdge is the way a swipe from a finger coming down at x on hit is
// Back: 1 (to the right) within touchEdge of the left edge; -1 (to the
// left) within touchEdge of the right edge on a phone whose SKU has a
// touchscreen, as on Android, but not on the on-screen keypad or its
// candidate rows, whose keys there (P, L, Backspace, OK) a finger slides
// off to the left (Android's keyboards delete words so); 0 elsewhere.
func (c *Core) backEdge(x float64, hit *TouchHit) float64 {
	w := c.touchWidth()
	switch {
	case x < touchEdge:
		return 1
	case w > 0 && x >= w-touchEdge && c.touchSKU() && hit.Area != "keypad" && hit.Area != "ime":
		return -1
	}
	return 0
}

// homeEdge: a finger coming down at y is within touchEdge of the bottom
// edge (on the soft keys' bar, which is as tall, or on a full-screen
// overlay over it) of a phone whose SKU has a touchscreen: a swipe up
// from there goes home (homeSwipe), one along it switches apps (sideUp).
// A keypad-only phone has the end key and the task switcher's.
func (c *Core) homeEdge(y float64) bool {
	h := c.touchHeight()
	return h > 0 && y >= h-touchEdge && c.touchSKU()
}

// touchWidth is the frame's width in the logical pixels touches are said
// in: the renderer's display over its scale, and Large text's zoom; 0
// while no width is known.
func (c *Core) touchWidth() float64 {
	return c.touchLogical(c.screenDev.Width)
}

// touchHeight is the frame's height as touchWidth is its width.
func (c *Core) touchHeight() float64 {
	return c.touchLogical(c.screenDev.Height)
}

func (c *Core) touchLogical(px int) float64 {
	if px <= 0 {
		return 0
	}
	s := c.screenDev.Scale
	if s <= 0 {
		s = 1
	}
	if z := c.largeTextZoom(); z > 0 {
		s *= z
	}
	return float64(px) / s
}

// dragScroll is the body of screen, the page on top, as the renderer last
// laid it out; nil when it said nothing of that frame.
func (c *Core) dragScroll(screen string) *touchScroll {
	v, l := c.current().top(), c.layout
	if v == nil || l == nil || l.Screen != screen || v.frameScreen != screen || len(l.Nodes) != v.frameNodes || l.Content <= 0 {
		return nil
	}
	from := l.Offset
	if v.dragged {
		from = v.dragOff
	}
	return &touchScroll{v: v, l: l, from: from, max: math.Max(0, l.Content-l.Area)}
}

// drags: a finger dragged from there scrolls or moves the focus (on the
// body, the standby screen, a menu or dialog and around it), not from the
// bars.
func (t *touchState) drags() bool {
	switch t.hit.Area {
	case "body", "idle", "overlay", "outside":
		return true
	}
	return false
}

func (c *Core) touchMove(x, y float64, at time.Time) {
	t := &c.touch
	if t.erase {
		c.keypadSlid(x, y)
		return
	}
	if t.held {
		return
	}
	dx, dy := x-t.x0, y-t.y0
	if !t.moved {
		if math.Hypot(dx, dy) < touchSlop {
			return
		}
		t.moved, t.vertical = true, math.Abs(dy) > math.Abs(dx)
		if !c.webFingerPast(t) {
			c.touchPast(t)
		}
	}
	if t.home && t.vertical {
		c.homeMove(t, x, y, at)
		return
	}
	if t.home && t.edge == 0 {
		t.track.add(at, x, y)
		return
	}
	if f := t.page; f != nil && (f.touching || f.waiting) {
		c.webFingerTo(t, x, y, at)
		return
	}
	if t.field != nil {
		c.caretFollow(t, x)
		return
	}
	if t.caret {
		c.touchSteps(t, int(dx/touchCaret), KeyRight, KeyLeft)
		return
	}
	if c.pullPanel(t, dy) {
		return
	}
	if t.ear || !t.vertical || !t.drags() {
		return
	}
	if t.web != nil {
		c.webDragTo(t, x, y, at)
		return
	}
	if s := t.scroll; s != nil {
		c.dragTo(s, s.from-dy)
		return
	}
	c.touchSteps(t, int(-dy/touchStep), KeyDown, KeyUp)
}

// touchPast: t, past the slop, drags a text field's caret, or a web page.
func (c *Core) touchPast(t *touchState) {
	t.caret = !t.vertical && t.top == nil && t.hit.Area == "body" && t.edge == 0 && !t.home && c.caretField()
	if t.caret {
		t.field = c.caretDrag(t)
	}
	if t.vertical && !t.ear && !t.home && t.top == nil && t.hit.Area == "body" {
		t.web = c.webDragFrom(t)
	}
}

// pullPanel: a finger dragged down touchPull from the status bar opens
// the notification centre, which comes down as the keys bring it; one
// dragged up as far on its body is Back, which pushes it back up, where
// the body showed its end as the finger came down (all of it, or
// scrolled to within touchSlop of its end, where the keys leave a gap
// under the last row: before that the drag scrolls it). Once a touch,
// not under a menu or dialog, nor on the locked keypad (a call lets
// touches through it). The page does not follow the finger.
func (c *Core) pullPanel(t *touchState, dy float64) bool {
	if t.pulled != "" {
		return true
	}
	if t.ear || !t.vertical || t.top != nil || c.topOverlay() != nil || c.keylock || c.BootProgress() >= 0 {
		return false
	}
	a := c.current()
	v := a.top()
	shown := v != nil && fromTop(a, v)
	switch s := t.scroll; {
	case t.hit.Area == "status" && !shown && dy >= touchPull:
		t.pulled = "the notification centre pulled down"
		c.openSystem("sys.notifs")
	case t.hit.Area == "body" && shown && dy <= -touchPull && s != nil && s.v == v && s.from >= s.max-touchSlop:
		t.pulled = "Back, the notification centre pushed up"
		c.touchKey(KeyEsc, *t)
	}
	return t.pulled != ""
}

// homeMove follows a finger dragged up from the bottom edge: come to rest
// touchHome up or more, it is held there once it stays within touchSlop
// homeHold (homeHeld).
func (c *Core) homeMove(t *touchState, x, y float64, at time.Time) {
	t.track.add(at, x, y)
	switch {
	case t.pulled != "":
	case t.y0-y < touchHome:
		t.rest, t.ask = nil, 0
	case t.rest == nil || math.Hypot(x-t.rest.x, y-t.rest.y) >= touchSlop:
		p, n := &touchPoint{at, x, y}, t.n
		t.rest, t.ask = p, 0
		time.AfterFunc(homeHold-time.Since(at), func() { c.Post(func() { c.homeHeld(n, p) }) })
	}
}

// homeHeld: the hold's time has come for touch n come to rest at p. As
// for a long press (touchHeld), a finger whose reports say their time
// may have gone on in reports the renderer has not got round to: it is
// held once the renderer has answered an ask.
func (c *Core) homeHeld(n int, p *touchPoint) {
	t := &c.touch
	if t.n != n || !t.down || t.rest != p || t.pulled != "" {
		return
	}
	if t.stamped && t.ask == 0 && c.gui != nil {
		if t.ask = c.gui.askHeld(); t.ask > 0 {
			return
		}
	}
	t.pulled = c.homeSwipe(true) + ", held"
}

// homeUp is a finger let go that came up from the bottom edge: home where
// it went touchHome up, or touchSwipe flung up touchFling fast.
func (c *Core) homeUp(t touchState, dy float64, at time.Time) string {
	switch up := -t.track.speed(at); {
	case -dy >= touchHome, -dy >= touchSwipe && up >= touchFling:
		return c.homeSwipe(false)
	case dy >= 0:
		return "nothing (not up)"
	default:
		return fmt.Sprintf("nothing (%.0f px up at %.0f px/s: too short or too slow)", -dy, up)
	}
}

// homeSwipe is what the swipe up from the bottom edge t made does, as
// Android's: the standby screen, the app in front kept in the background
// as the end key leaves it (GoHome: not ended, frozen by the usual rules,
// a call going on), or held (tasks) the task switcher as F3 opens it. The
// menus and dialogs over it close first as the end key closes them; a
// call ringing in, an alarm or an alert (endKeyOwn) keep the screen, as
// the locked keypad and the start do. No key is pressed: no page holds it
// back (holdKey), and the end key's own doings (hanging up, the card
// view's double press) are not done. What it did, for the log.
func (c *Core) homeSwipe(tasks bool) string {
	gone, stop := c.edgeClear()
	switch {
	case stop != "":
		return stop
	case tasks:
		c.keyFeedback()
		c.openSystem("sys.tasks")
		return "the task switcher" + gone
	case c.onStandby():
		return "nothing (on the standby screen)" + gone
	}
	what := "the page shown"
	if c.fg != nil {
		what = c.fg.M.ID
	}
	c.keyFeedback()
	c.GoHome()
	c.homes++
	return "home, " + what + " in the background" + gone
}

// edgeClear readies the page for a swipe from the bottom edge to leave
// it: the menus and dialogs over it close as the end key closes them,
// what closed said in gone for the log. stop says why the swipe does
// nothing: on the locked keypad and at the start, and where a call
// ringing in, an alarm or an alert (endKeyOwn) keeps the screen.
func (c *Core) edgeClear() (gone, stop string) {
	switch {
	case c.keylock:
		return "", "nothing (the keypad is locked)"
	case c.BootProgress() >= 0:
		return "", "nothing (starting)"
	}
	closed := 0
	for n := len(c.overlays); n > 0; n = len(c.overlays) {
		o := c.overlays[n-1]
		if c.endKeyOwn(o) {
			return "", "nothing (a call ringing in, an alarm or an alert)"
		}
		o.key(c, Named(KeyEsc))
		if len(c.overlays) == n {
			return "", "nothing (a dialog that stays)"
		}
		closed++
	}
	if closed > 0 {
		gone = fmt.Sprintf(", %d menus or dialogs closed", closed)
	}
	return gone, ""
}

// sideUp is a finger let go that went sideways along the bottom edge:
// the app before in the recent apps (to the right) or the one after it
// again (to the left) where it went touchHome, or touchSwipe flung
// touchFling fast that way, further sideways than up or down. Done or
// not, it is no touch on the page: the order of the recent apps holds
// past it (appSwitch).
func (c *Core) sideUp(t touchState, dx, dy float64, at time.Time) string {
	q := &c.switching
	if !q.holds(c, t, at) {
		q.found(c, at)
	}
	q.input = c.lastKey
	way := 1
	if dx < 0 {
		way = -1
	}
	switch fast := float64(way) * t.track.sideSpeed(at); {
	case math.Abs(dx) <= math.Abs(dy):
		return "nothing (not sideways)"
	case math.Abs(dx) >= touchHome, math.Abs(dx) >= touchSwipe && fast >= touchFling:
		return c.switchApp(way, at)
	default:
		return fmt.Sprintf("nothing (%.0f px sideways at %.0f px/s: too short or too slow)", math.Abs(dx), fast)
	}
}

// appSwitch is the recent apps as the swipes along the bottom edge go
// through them: order is Core.mru as the first swipe found it, the page
// shown then first (nil: a system page), and at the one the last swipe
// brought forward; mru is Core.mru after it and input Core.lastKey (the
// last swipe's own finger), until when the order holds. n counts the
// switches and dir is the last one's way (1: to the app before), which
// the next frame slides by (switchTransition).
type appSwitch struct {
	order []*App
	at    int
	mru   []*App
	input time.Time
	until time.Time
	n     uint64
	dir   int
}

// holds: the swipe t, let go at at, goes on from the order the last one
// left: within appSwitchHold of it, with no key or touch between them,
// and the page it brought forward still in front, no app opened or ended
// since.
func (q *appSwitch) holds(c *Core, t touchState, at time.Time) bool {
	return q.order != nil && at.Before(q.until) && t.before.Equal(q.input) && c.fg == q.order[q.at] && slices.Equal(c.mru, q.mru)
}

// found takes the order afresh from the recent apps as they are at at.
func (q *appSwitch) found(c *Core, at time.Time) {
	q.order, q.at = []*App{c.fg}, 0
	for _, a := range c.mru {
		if a != c.fg {
			q.order = append(q.order, a)
		}
	}
	q.mru, q.until = slices.Clone(c.mru), at.Add(appSwitchHold)
}

// switchApp brings forward the app before (way 1) or after (-1) the page
// shown in the recent apps, as the task switcher's "Switch to" does
// (Launch): the app in front goes to the background as the end key
// leaves it, the one brought forward shows the page it was on. From a
// system page the most recent app is the one before, and the page the
// one after it, which shows again as it was. While the order holds
// (appSwitch) the swipes go on through it, further back to the right and
// back again to the left, as Android's quick switch does. The menus and
// dialogs over the page close first, as for the swipe home (edgeClear).
// What it did, for the log.
func (c *Core) switchApp(way int, at time.Time) string {
	q := &c.switching
	to := q.at + way
	switch {
	case to >= len(q.order):
		return "nothing (no app before it)"
	case to < 0:
		return "nothing (no app after it)"
	}
	gone, stop := c.edgeClear()
	if stop != "" {
		return stop
	}
	a, what := q.order[to], "the system's page"
	c.keyFeedback()
	if a != nil {
		what = a.M.ID
		c.Launch(a, "")
	} else {
		c.setForeground(nil)
	}
	q.at, q.n, q.dir = to, q.n+1, way
	q.mru, q.until = slices.Clone(c.mru), at.Add(appSwitchHold)
	side := "the one before"
	if way < 0 {
		side = "the one after"
	}
	return side + ", " + what + " in front" + gone
}

// touchSteps presses fwd or back until t has taken want steps.
func (c *Core) touchSteps(t *touchState, want int, fwd, back string) {
	k := Key{At: t.at}
	for t.steps != want {
		k.Name = fwd
		if t.steps > want {
			k.Name = back
			t.steps--
		} else {
			t.steps++
		}
		c.Key(k)
	}
}

// caretField: the page on top has the focus on a text field, whose caret
// ← → move.
func (c *Core) caretField() bool {
	v := c.current().top()
	if v == nil {
		return false
	}
	n := v.focused()
	return n != nil && n.Kind == ui.KindInput
}

func (c *Core) touchUp(x, y float64, at time.Time) {
	if f := c.touch.page; f != nil && f.waiting {
		f.lift = &touchPoint{at, x, y}
		return
	}
	t := c.touch
	c.touch = touchState{n: t.n}
	dx, dy := x-t.x0, y-t.y0
	from := t.hit.Area
	if t.hit.Inset {
		from = "dark rows at the " + from
	}
	gesture := fmt.Sprintf("%+.0f × %+.0f px in %d ms from the %s", dx, dy, at.Sub(t.at).Milliseconds(), from)
	switch {
	case t.ear && t.hangup:
		c.callHangupTap(t, at, gesture)
	case t.ear:
		c.callHeldUp(t, at, gesture)
	case t.erase:
		c.keypadEraseStop("then lifted")
	case t.held:
	case t.caught && !t.moved:
		c.log.Printf("touch: %s: stopped the list scrolling on", gesture)
	case t.hit.Inset && !t.moved:
		c.log.Printf("touch: tap %s: nothing (off the frame)", gesture)
	case t.hangup && !t.moved:
		c.callHangupTap(t, at, gesture)
	case !t.moved && at.Sub(t.at) >= c.touchLong():
		c.touchLongPress(t)
	case !t.moved:
		c.touchTap(t)
	case t.page != nil && t.page.touching:
		c.webFingerUp(t, x, y, gesture)
	case t.field != nil:
		c.log.Printf("touch: drag %s: the caret %+d characters, to %d of %d as drawn", gesture, t.steps, t.field.start+t.steps, len([]rune(t.field.v.inputs[t.field.id])))
	case t.caret:
		c.log.Printf("touch: drag %s: the caret %+d characters", gesture, t.steps)
	case t.pulled != "":
		c.log.Printf("touch: drag %s: %s", gesture, t.pulled)
	case t.home && t.vertical:
		c.log.Printf("touch: swipe %s: %s", gesture, c.homeUp(t, dy, at))
	case t.home && t.edge == 0:
		c.log.Printf("touch: swipe %s: %s", gesture, c.sideUp(t, dx, dy, at))
	case t.vertical:
		switch s := t.scroll; {
		case !t.drags():
			c.log.Printf("touch: drag %s: nothing (not from the body)", gesture)
		case t.web != nil:
			c.webDragUp(t, x, y, at, gesture)
		case s == nil:
			c.log.Printf("touch: drag %s: %d steps of the focus", gesture, t.steps)
		case s.max <= 0:
			c.log.Printf("touch: drag %s: nothing (all of the page shows)", gesture)
		default:
			c.log.Printf("touch: drag %s: scrolled from %.0f to %.0f of %.0f", gesture, s.from, s.v.dragOff, s.max)
		}
	default:
		what := ""
		switch {
		case t.edge != 0 && dx*t.edge >= touchSwipe && math.Abs(dx) > math.Abs(dy):
			what = "Back"
			c.Press(Key{Name: KeyEsc, At: t.at, edge: true})
		case c.touchSeek(t, x):
			what = "a seek along the bar"
		case math.Abs(dx) < touchSwipe || math.Abs(dx) <= math.Abs(dy):
			what = "nothing (too short or not sideways)"
		case !t.drags():
			what = "nothing (not from the body)"
		case dx > 0:
			what = "←"
			c.touchKey(KeyLeft, t)
		default:
			what = "→"
			c.touchKey(KeyRight, t)
		}
		c.log.Printf("touch: swipe %s: %s", gesture, what)
	}
}

// dragTo shows the body s scrolled to off (clamped to it), the focus
// kept on what shows.
func (c *Core) dragTo(s *touchScroll, off float64) {
	v := s.v
	if s.max <= 0 || c.current().top() != v {
		return
	}
	off = math.Max(0, math.Min(off, s.max))
	if v.dragged && v.dragOff == off {
		return
	}
	// Until the renderer lays out the frame with an anchor, the finger
	// moves the anchor, and the layout is of the page before the update.
	if a := v.anchors.drag; a != nil {
		a.y -= off - v.dragOff
		v.dragged, v.dragOff = true, off
		return
	}
	v.dragged, v.dragOff = true, off
	dragFocus(v, s.l, off)
}

// dragFocus keeps the focus on the body as it shows scrolled to off: once
// its node, or its tile's row in a grid, has gone out of the area, the
// nearest one wholly in it takes the focus, on the side it went out by
// (a tile of its column first). A node taller than the area keeps it while
// some of it shows, its own scroll following (scroll.frac), so the keys go
// on from what shows.
func dragFocus(v *View, l *Layout, off float64) {
	type spot struct {
		id        string
		y, h      float64
		grid, col int
	}
	var spots []spot
	cur := -1
	for i, ids := range v.frameIDs {
		if i >= len(l.Nodes) || i >= len(v.frameBody) || len(ids) == 0 {
			break
		}
		n := l.Nodes[i]
		k := v.frameBody[i]
		if k < 0 || k >= len(v.S.Body) {
			continue
		}
		cols, grid := 1, -1
		if v.S.Columns > 1 && isTile(&v.S.Body[k]) {
			cols, grid = v.S.Columns, i
		}
		rows := (len(ids) + cols - 1) / cols
		for j, id := range ids {
			if b := v.indexOf(id); b < 0 || !v.S.Body[b].Focusable() {
				continue
			}
			if id == v.focus {
				cur = len(spots)
			}
			th := n.H / float64(rows)
			spots = append(spots, spot{id: id, y: n.Y + float64(j/cols)*th, h: th, grid: grid, col: j % cols})
		}
	}
	if cur < 0 {
		return
	}
	s := spots[cur]
	if s.h > l.Area && s.y < off+l.Area && s.y+s.h > off {
		v.pixel, v.pfrac = true, math.Max(0, math.Min(1, (off-s.y)/(s.h-l.Area)))
		return
	}
	shows := func(p spot) bool { return p.y >= off-0.5 && p.y+p.h <= off+l.Area+0.5 }
	if shows(s) {
		return
	}
	step := 1
	if s.y+s.h > off+l.Area {
		step = -1
	}
	pick := -1
	for j := cur + step; j >= 0 && j < len(spots); j += step {
		p := spots[j]
		if !shows(p) {
			if pick >= 0 {
				break
			}
			continue
		}
		if pick < 0 || p.grid == s.grid && p.col == s.col {
			pick = j
		}
		if s.grid < 0 || p.grid != s.grid || p.col == s.col {
			break
		}
	}
	if pick < 0 {
		return
	}
	id := spots[pick].id
	v.focus, v.focusIdx, v.ensure, v.stick, v.pixel = id, v.indexOf(id), true, false, false
}

// undrag: a key goes to the page on top, which shows from then on as the
// keys have it, from where the drag left it (the focus is on what shows).
func (c *Core) undrag() {
	if v := c.current().top(); v != nil {
		v.dragged = false
	}
}

// touchSeek: t came down on a progress bar of the page on top whose page
// binds the digits; at x it is the digit of that tenth of the bar, pressed.
func (c *Core) touchSeek(t touchState, x float64) bool {
	h, v, l := t.hit, c.current().top(), c.layout
	if t.top != nil || c.topOverlay() != nil || h.Area != "body" || h.Node == nil || v == nil || h.Screen != v.frameScreen ||
		l == nil || l.Screen != h.Screen || l.Width <= 0 || *h.Node < 0 || *h.Node >= len(v.frameBody) {
		return false
	}
	if k := v.frameBody[*h.Node]; k < 0 || k >= len(v.S.Body) || v.S.Body[k].Kind != ui.KindProgress {
		return false
	}
	d := int(math.Floor((x - l.Left) / l.Width * 10))
	d = max(0, min(9, d))
	digit := string(rune('0' + d))
	if act, _ := shortcut(v, v.focused(), digit); act == nil {
		return false
	}
	c.Press(Key{Name: KeyRunes, Runes: []rune(digit), At: t.at})
	return true
}

// touchHeld: the long press's time has come for touch n. A finger whose
// reports say their time may have lifted by then in a report the
// renderer has not got round to (a long frame, a loaded machine): it is
// long-pressed once the renderer has answered an ask, which comes after
// all it read before (askHeld), as much after the time as the renderer
// is late.
func (c *Core) touchHeld(n int) {
	t := &c.touch
	if t.n != n || !t.down || t.moved || t.held || t.caught || t.hangup || t.erase || t.home || t.hit.Inset {
		return
	}
	if t.stamped && t.ask == 0 && c.gui != nil {
		if t.ask = c.gui.askHeld(); t.ask > 0 {
			return
		}
	}
	t.held = true
	c.touchLongPress(*t)
}

// touchAnswered: the renderer answered ask n, having sent all it read
// before it.
func (c *Core) touchAnswered(n int64) {
	switch t := &c.touch; {
	case t.ask != n:
	case t.rest != nil:
		c.homeHeld(t.n, t.rest)
	default:
		c.touchHeld(t.n)
	}
}

// touchKey presses a key for touch t, as from the keypad (its feedback
// too), at the time the finger came down.
func (c *Core) touchKey(name string, t touchState) {
	c.Press(Key{Name: name, At: t.at})
}

func (c *Core) touchLongPress(t touchState) {
	if t.top != nil || c.topOverlay() != nil {
		return
	}
	switch t.hit.Area {
	case "body":
		c.touchNode(t, KeyTab)
	case "keypad":
		c.keypadPress(t.hit.Key, true, t)
	}
}

func (c *Core) touchTap(t touchState) {
	if top := c.topOverlay(); t.top != nil || top != nil {
		// One that rose or went under the finger is not what it touched.
		if top == t.top {
			c.overlayTouch(top, t)
		}
		return
	}
	switch t.hit.Area {
	case "soft":
		if t.hit.Soft >= 0 && t.hit.Soft < len(softKeys) {
			c.touchKey(softKeys[t.hit.Soft], t)
		}
	case "title":
		c.touchKey(KeyEsc, t)
	case "body":
		if !c.touchSeek(t, t.x0) {
			c.touchNode(t, KeyEnter)
		}
	case "keypad":
		c.keypadPress(t.hit.Key, false, t)
	case "ime":
		c.imeTouch(t)
	}
}

// imeTouch is a tap on the input method's candidate rows: the candidate
// it came down on, the rows as they are still, the input method takes as
// its digit would (imeKey); between the candidates it is nothing.
func (c *Core) imeTouch(t touchState) {
	if _, n := c.imeTarget(); n == nil || t.hit.Item == nil || len(t.bar) == 0 || !slices.EqualFunc(t.bar, c.ime.Rows(), sameRow) {
		return
	}
	c.Press(Key{Name: keyPick, At: t.at, pick: &imeCell{t.hit.Row, *t.hit.Item}})
}

// touchNode puts the focus on the body node t came down on, as the frame
// it was drawn from has it, and presses key; OK on an input field only
// focuses it (OK there would move on or send it). OK on a web page is a tap
// where the finger came down on it (webtap.go), worked out before the key
// undoes a drag of the body; off its picture, or before it shows one, it
// only focuses the page (OK would press the ring's link or send its field).
// Options there (a long press) is for what is under the finger on the
// picture (webPoint), for the page as it is off it.
// A touch on either brings back the on-screen keypad that Back put away.
func (c *Core) touchNode(t touchState, key string) {
	h := t.hit
	if h.Node == nil {
		return
	}
	tile := 0
	if h.Tile != nil {
		tile = *h.Tile
	}
	at, n := c.tapAt(h.Screen, *h.Node, tile)
	if n == nil {
		return
	}
	switch {
	case n.Kind == ui.KindInput:
		c.keypad.hidden = ""
		if key == KeyEnter {
			c.tapFocus(at)
			return
		}
	case n.Kind == ui.KindWeb:
		c.keypad.hidden = ""
		if at.spot = c.webSpotAt(at.v, *h.Node, n, t.x0, t.y0); at.spot == nil && key == KeyEnter {
			c.tapFocus(at)
			return
		}
	}
	c.Press(Key{Name: key, At: t.at, tap: at})
}

// overlayTouch is a tap on the overlay on top, which was on top when it
// came down: on the soft keys' bar the soft key; around a menu or dialog
// Back; on what it picks, that, by the overlay's own keys (any overlay
// whose frame lists items, choices or tiles: no overlay knows of touch).
func (c *Core) overlayTouch(o overlay, t touchState) {
	h := t.hit
	switch h.Area {
	case "soft":
		if h.Soft >= 0 && h.Soft < len(softKeys) {
			c.touchKey(softKeys[h.Soft], t)
		}
	case "outside":
		c.touchKey(KeyEsc, t)
	case "overlay":
		f := o.frame(c)
		if f == nil || f.Kind != h.Kind {
			return
		}
		switch {
		case h.Item != nil:
			sel := func(f *FrameOverlay) int {
				return slices.IndexFunc(f.Items, func(it FrameMenuItem) bool { return it.Sel })
			}
			// A menu's arrows go from entry to entry (its headers left out),
			// the symbols' ← → from one to the next.
			next, prev := KeyDown, KeyUp
			if f.Kind == "symbols" {
				next, prev = KeyRight, KeyLeft
			}
			if i := *h.Item; i >= 0 && i < len(f.Items) && !f.Items[i].Header {
				if m, ok := o.(*menuOverlay); ok {
					m.tapped = true
				}
				c.overlayPick(o, t, i, sel, next, prev)
			}
		case h.Tile != nil:
			if i := *h.Tile; i >= 0 && i < len(f.Tiles) {
				c.overlayPick(o, t, i, func(f *FrameOverlay) int { return f.Choice }, KeyRight, KeyLeft)
			}
		case h.Choice != nil:
			c.overlayChoice(o, t, *h.Choice)
		}
	}
}

// overlayPick moves the overlay's selection (sel of its frame) to i a key
// at a time, next or prev, and chooses it with OK. A key that does not
// move it, or that ends the overlay, stops it: what it lists is not chosen
// that way (the permission dialog's permissions).
func (c *Core) overlayPick(o overlay, t touchState, i int, sel func(*FrameOverlay) int, next, prev string) {
	at := sel(o.frame(c))
	for steps := 0; at >= 0 && at != i && steps < 256; steps++ {
		k := next
		if i < at {
			k = prev
		}
		c.Key(Key{Name: k, At: t.at})
		if c.topOverlay() != o {
			return
		}
		now := sel(o.frame(c))
		if now == at {
			return
		}
		at = now
	}
	if at == i {
		c.touchKey(KeyEnter, t)
	}
}

// overlayChoice is a tap on choice i of a dialog: the one selected is OK's
// and, in Kario's dialogs, the last is Back's (Cancel, Deny, Decline,
// Snooze); another is selected first with ← →, as the permission
// dialog's middle one (Approximate).
func (c *Core) overlayChoice(o overlay, t touchState, i int) {
	f := o.frame(c)
	n := len(f.Choices)
	switch {
	case i < 0 || i >= n:
	case i == f.Choice:
		c.touchKey(KeyEnter, t)
	case i == n-1:
		c.touchKey(KeyEsc, t)
	default:
		c.overlayPick(o, t, i, func(f *FrameOverlay) int { return f.Choice }, KeyRight, KeyLeft)
	}
}
