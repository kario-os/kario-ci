package shell

import (
	"time"

	"github.com/kario-os/kario/ui"
)

// Drags the renderer follows itself (its feature "drag",
// 23-renderer-protocol.md §3 and §4; 37-motion.md §5 item 12;
// 10-keyboard-interaction-model.md §2.1). On a touch phone a frame offers
// what a finger may drag: the page Back would show (back), the pictures ←
// and → put in the place of the one on the page (side), the body (scroll).
// Past the slop the renderer takes the finger and moves what it drags with
// it at every period of the panel, asking the Shell for no frame, and
// settles it when the finger lifts. The Shell hears that it took one
// (start: the touch is then no tap, long press or swipe), where the body
// it scrolls is (move, end: the focus stays on what shows, as under the
// Shell's own drag), and that a page went through (commit): only then does
// the Shell change, once, by Back or ← →. Its frames say the drag done
// once they show where it went (done), and until then the renderer keeps
// the picture it went through to.

// FrameDrag is what a finger may drag on a frame, and the last drag gone
// through that the frame shows.
type FrameDrag struct {
	Back   *FramePage `json:"back,omitempty"`
	Side   *FrameSide `json:"side,omitempty"`
	Scroll bool       `json:"scroll,omitempty"`
	Done   uint64     `json:"done,omitempty"`
}

// FramePage is a page as a frame has it: the frame's members that are the
// page, under its status bar.
type FramePage struct {
	Screen string      `json:"screen"`
	Title  string      `json:"title"`
	Busy   bool        `json:"busy,omitempty"`
	Layout string      `json:"layout,omitempty"`
	Body   []FrameNode `json:"body"`
	Focus  int         `json:"focus"`
	Scroll FrameScroll `json:"scroll"`
	Soft   [3]string   `json:"soft"`
}

// FrameSide: the pictures ← (Prev) and → (Next) put in the place of body
// node Node's, nil for a way that brings none.
type FrameSide struct {
	Node int         `json:"node"`
	Prev *FrameImage `json:"prev,omitempty"`
	Next *FrameImage `json:"next,omitempty"`
}

// dragState: when the finger the renderer took came down (the time of the
// keys a commit presses), the body it scrolls, the drag gone through whose
// page the frames do not show yet, and the last one they do.
type dragState struct {
	at      time.Time
	scroll  *touchScroll
	pending *dragCommit
	done    uint64
}

// dragCommit is drag n, gone through on screen of page view.
type dragCommit struct {
	n      uint64
	view   *View
	screen string
}

// frameDrag is f's drag: what the page on top lets a finger drag (none
// under a menu or a dialog, on the standby or boot screen, locked or in a
// call), on a touch phone whose renderer follows drags; nil elsewhere. A
// page that comes from the top offers neither Back nor its body: Back
// lifts it, and a finger dragged up on it is the Shell's (pullPanel). One
// that shows a web page offers no body: a finger dragged up or down on it
// scrolls the web page, the Shell's (webscroll.go).
func (c *Core) frameDrag(f *Frame, a *App, v *View, d Device) *FrameDrag {
	if !c.touchSKU() || c.gui == nil || !c.gui.info.Has("drag") {
		return nil
	}
	if p := c.drag.pending; p != nil && (v != p.view || f.Screen != p.screen) {
		c.drag.done, c.drag.pending = p.n, nil
	}
	g := FrameDrag{Done: c.drag.done}
	if v != nil && !a.stale && f.Overlay == nil && f.Boot == nil && f.Idle == nil && !c.keylock && !c.anyCall() {
		if !fromTop(a, v) {
			g.Scroll = !showsWeb(v)
			g.Back = c.backPage(f, a, v, d)
		}
		g.Side = c.sidePage(v)
	}
	if g == (FrameDrag{}) {
		return nil
	}
	return &g
}

// backPage is the page Back would show from page v of app a, the one on
// top of frame f: the page under it, or the system screen the app was
// opened from. Nil where Back first does something else (the on-screen
// keypad, the input method, a field's, a web page's or a canvas's own
// keys, a reply or prompt ended, an app hidden or told to leave, keys
// waiting for the app) or shows no page of its own (the standby screen),
// and where the page under it has a web page or a video, which drawing
// would start.
func (c *Core) backPage(f *Frame, a *App, v *View, d Device) *FramePage {
	if f.Keypad != nil || len(f.IME) > 0 || len(a.heldKeys) > 0 {
		return nil
	}
	if n := v.focused(); n != nil && (n.Kind == ui.KindInput || n.Kind == ui.KindWeb || n.Kind == ui.KindCanvas) {
		return nil
	}
	ua, under := a, (*View)(nil)
	switch {
	case a.system && (v.S.ID == "sys.reply" || v.S.ID == "sys.prompt"):
	case !a.system && (pageAction(v, ui.ActionHide) != nil || pageAction(v, ui.ActionLeave) != nil):
	case len(a.stack) > 1:
		under = a.stack[len(a.stack)-2]
	case !a.system:
		ua, under = c.sys, c.sys.top()
	}
	if under == nil || under.S.ID == "sys.idle" {
		return nil
	}
	for _, n := range under.S.Body {
		if n.Kind == ui.KindWeb || n.Kind == ui.KindMedia {
			return nil
		}
	}
	p := &Frame{Focus: -1, Scroll: FrameScroll{Frac: -1}}
	c.framePage(p, ua, under, d, []FrameNode{})
	return &FramePage{Screen: p.Screen, Title: p.Title, Busy: p.Busy, Layout: p.Layout, Body: p.Body, Focus: p.Focus, Scroll: p.Scroll,
		Soft: [3]string{tr.T("Options"), p.Soft[1], p.Soft[2]}}
}

// sidePage: the pictures the first image on page v that names them puts
// in its place for ← and → (ui.Node's Prev and Next), where those keys go
// to the page's or the focused node's actions for them (sideKey): not in
// a grid, a field, a web page or a canvas.
func (c *Core) sidePage(v *View) *FrameSide {
	node := v.focused()
	if inGrid(v) || node != nil && (node.Kind == ui.KindInput || node.Kind == ui.KindWeb || node.Kind == ui.KindCanvas) {
		return nil
	}
	for i, k := range v.frameBody {
		n := &v.S.Body[k]
		if n.Kind != ui.KindImage || n.Prev == "" && n.Next == "" {
			continue
		}
		s := &FrameSide{Node: i}
		if act, _ := shortcut(v, node, "left"); act != nil && n.Prev != "" {
			s.Prev = c.sideImage(v, n, n.Prev)
		}
		if act, _ := shortcut(v, node, "right"); act != nil && n.Next != "" {
			s.Next = c.sideImage(v, n, n.Next)
		}
		if s.Prev == nil && s.Next == nil {
			return nil
		}
		return s
	}
	return nil
}

// sideImage is picture src beside image node n of page v: from its lone
// copy where the pictures beside n get them (lonesBeside), else as any
// picture beside.
func (c *Core) sideImage(v *View, n *ui.Node, src string) *FrameImage {
	if c.lonesBeside(v, n) {
		if f, ok := c.lonePhoto(src, nil, n.Rows, n.Turn, n.Secure, true); ok {
			return f
		}
	}
	return c.frameImageTurned(src, nil, n.Rows, n.Turn, n.Secure, true)
}

// dragged takes what the renderer says of drag n (of kind back, side or
// scroll) on screen: phase start, move or end (a scroll at off), commit
// (a side's dir: 1 →, -1 ←) or cancel.
func (c *Core) dragged(kind, phase string, n uint64, screen string, dir int, off *float64) {
	switch phase {
	case "start":
		t := c.touch
		c.webDragCancel(t)
		c.touch = touchState{n: t.n + 1}
		c.drag.at = t.at
		if !t.down {
			c.drag.at = time.Now()
		}
		c.drag.scroll = nil
		if kind == "scroll" {
			c.drag.scroll = c.dragScroll(screen)
		}
		c.log.Printf("touch: the renderer follows the finger: %s drag %d on %s", kind, n, screen)
	case "move", "end":
		if s := c.drag.scroll; kind == "scroll" && s != nil && off != nil {
			// Where it says the body is, it has kept an anchor itself.
			s.v.anchors.drag = nil
			c.dragTo(s, *off)
		}
		if phase == "end" && kind == "scroll" {
			if off != nil {
				c.log.Printf("touch: scroll drag %d on %s: let go, stopped at %.0f", n, screen, *off)
			}
			c.drag.scroll = nil
		}
	case "commit":
		v := c.current().top()
		if c.screen.dark() {
			// Its key would light the screen, which a touch never does.
			c.drag.done = n
			c.log.Printf("touch: %s drag %d went through on %s with the screen dark: nothing", kind, n, screen)
			return
		}
		if v == nil || v.frameScreen != screen {
			c.drag.done = n
			c.log.Printf("touch: %s drag %d went through on %s, which is no longer on top: nothing", kind, n, screen)
			return
		}
		key := KeyEsc
		if kind == "side" {
			key = map[int]string{1: KeyRight, -1: KeyLeft}[dir]
		}
		if key == "" || kind != "back" && kind != "side" {
			c.drag.done = n
			return
		}
		c.drag.pending = &dragCommit{n: n, view: v, screen: screen}
		c.log.Printf("touch: %s drag %d went through on %s: %s", kind, n, screen, key)
		c.Press(Key{Name: key, At: c.drag.at})
	case "cancel":
		c.log.Printf("touch: %s drag %d on %s went back where it was: nothing", kind, n, screen)
	}
}
