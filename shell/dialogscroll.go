package shell

import (
	cv "github.com/kario-os/kario/canvas"
)

// A system dialog whose body does not show whole (Large text on a short
// screen: the anti-theft lock still locked, a payment on a phone without
// a TEE, a Bluetooth code's instructions) scrolls it with ↑ and ↓, a line
// a press, its title, PIN, note and soft keys staying where they are and
// a bar beside the body saying there is more, as a list page's does. The
// text renderer knows its own rows; a pixel renderer with "scrolled" says
// in its layouts how many lines the body has and how many show, and draws
// the frame's "scrolled" (23-renderer-protocol.md §3, §4). ↑ and ↓ are the
// dialog's own where the body shows whole or has no more that way; OK,
// Back, the digits and the soft keys are the dialog's wherever it is
// scrolled.

// dialogScroll is how far the top dialog's body is scrolled, and how many
// lines it has and shows on each renderer.
type dialogScroll struct {
	o  overlay
	at int
	// since: the number of o's first frame to the pixel renderer, by its
	// count (GUI.frames); its word on frames before is of something else.
	since int
	// laid: the pixel renderer's word, on frame laidOf (0: none yet); text:
	// the text renderer's.
	laid   LayoutDialog
	laidOf int
	text   LayoutDialog
}

// dialogScrolled is the scroll of o, the top overlay: from the top when
// o has just come up.
func (c *Core) dialogScrolled(o overlay) *dialogScroll {
	s := &c.dialogScroll
	if s.o != o {
		*s = dialogScroll{o: o}
		if c.gui != nil {
			s.since = c.gui.frames + 1
		}
	}
	return s
}

// dialogScrolls: the renderer the person sees draws "scrolled", and so
// its word on the body counts, not the text renderer's.
func (c *Core) dialogScrolls() bool { return c.gui != nil && c.gui.info.Has("scrolled") }

// dialogMost is how many lines s's body scrolls by at most on the
// renderer the person sees; 0 with a pixel renderer that does not scroll
// a dialog, or has not said of this one yet.
func (c *Core) dialogMost(s *dialogScroll) int {
	d := s.text
	switch {
	case c.dialogScrolls():
		d = s.laid
	case c.gui != nil:
		return 0
	}
	return max(0, d.Lines-d.Shown)
}

// dialogScrollKey scrolls the body of o, the top overlay, a line for ↑ or
// ↓ while it has more that way, and says whether it did; else the key is
// the dialog's.
func (c *Core) dialogScrollKey(o overlay, k Key) bool {
	s := &c.dialogScroll
	if s.o != o || k.Name != KeyUp && k.Name != KeyDown {
		return false
	}
	most := c.dialogMost(s)
	switch {
	case k.Name == KeyUp && min(s.at, most) > 0:
		s.at = min(s.at, most) - 1
	case k.Name == KeyDown && s.at < most:
		s.at++
	default:
		return false
	}
	return true
}

// dialogLaid takes the pixel renderer's word on the body of the dialog
// frame n shows, where n is a frame of the top dialog's.
func (c *Core) dialogLaid(n int, d LayoutDialog) {
	s := &c.dialogScroll
	if s.o == nil || s.since == 0 || n < s.since || n < s.laidOf {
		return
	}
	s.laid, s.laidOf = d, n
	s.at = min(s.at, max(0, d.Lines-d.Shown))
}

// dialogFrame puts how far the body of o, the top overlay, is scrolled
// into its frame f, for a renderer with "scrolled" where f is a dialog.
func (c *Core) dialogFrame(o overlay, f *FrameOverlay) {
	if f == nil || !dialogKind(f.Kind) || !c.dialogScrolls() {
		return
	}
	at := c.dialogScrolled(o).at
	f.Scrolled = &at
}

// dialogKind: a pixel renderer draws an overlay of this kind as a dialog
// (phone-paint's dialog_kind), its body scrolling where it does not show
// whole.
func dialogKind(kind string) bool {
	switch kind {
	case "menu", "symbols", "scan", "capture", "picker", "incoming", "alarm":
		return false
	}
	return true
}

// bodyRow is a row of a dialog's body in the text renderer: its text,
// from column x, at most w wide, in sty ("" a blank row).
type bodyRow struct {
	x, w int
	text string
	sty  cv.Style
}

// dialogBody draws dialog o's body rows from row top, room of them at
// most (at least one): where they do not all fit, those from where ↑ and
// ↓ scrolled it, a bar in the column inside the box's right edge. It
// returns the row under the last it drew.
func (c *Core) dialogBody(can *cv.Canvas, o overlay, rows []bodyRow, top, room int) int {
	shown := min(len(rows), max(1, room))
	at := 0
	if c.topOverlay() == o {
		s := c.dialogScrolled(o)
		s.text = LayoutDialog{Lines: len(rows), Shown: shown}
		at = min(s.at, len(rows)-shown)
	}
	for i, r := range rows[at : at+shown] {
		if r.text != "" {
			can.Text(r.x, top+i, r.text, r.sty, r.w)
		}
	}
	if shown < len(rows) {
		scrollBarOn(can, c.cfg.W-2, top, shown, at, len(rows)-shown, colTrustBG)
	}
	return top + shown
}
