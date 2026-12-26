package shell

import (
	"math"
	"slices"
	"time"

	"github.com/kario-os/kario/ui"
)

// A finger dragged sideways with the focus on a text field takes its caret
// with it (touch.go). Where the renderer says where it drew the field's
// characters (its layout's chars, 23-renderer-protocol.md §3), the caret
// goes to the boundary between them nearest the point as far from the
// finger as the caret was when the finger came down: the caret moves as
// far as the finger does, over glyphs wide or narrow, and a finger put
// down beside the caret never covers it (report 018: at a character each
// touchCaret, narrower than most glyphs, it lagged the finger, under it).
// Past the ends of the characters shown, where there are more, the caret
// goes on to the next one out there, which scrolls the text, and a
// character on each touchCaretScroll while the finger stays. A renderer
// that says nothing of them (an older one, the text renderer), and a word
// being composed at the caret, leave the drag to step the caret by
// touchCaret, as the keys' ← → do.

// caretDrag is a finger dragging the caret of field id of page v.
type caretDrag struct {
	v  *View
	id string
	// x0, x: where the finger came down and where it is; off: where the
	// caret was from it then.
	x0, x, off float64
	// start: the caret when the finger came down.
	start int
	// laying: the caret went out of the characters shown, the frame with
	// it sent after the sent frames; until the renderer lays out one of
	// those, the characters are elsewhere than its layout has them.
	laying bool
	sent   int
	// scrolling: the finger stays past an end, the next step timed.
	scrolling bool
}

const (
	// touchCaretEdge: a finger dragging a caret this close to an end of
	// the field's box, having gone that way, scrolls its text however far
	// the caret is from the finger.
	touchCaretEdge = 12.0
	// touchCaretScroll: how often a finger held past an end of the text
	// shown scrolls it a character on.
	touchCaretScroll = 50 * time.Millisecond
)

// caretDrag is the drag of touch t on the focused text field of the page
// on top where the renderer said where it drew its characters; nil where
// it did not.
func (c *Core) caretDrag(t *touchState) *caretDrag {
	v := c.current().top()
	if v == nil {
		return nil
	}
	n := v.focused()
	if n == nil || n.Kind != ui.KindInput || dateField(n.Keyboard) || c.imeComposing(v, n) {
		return nil
	}
	ch := c.fieldChars(v, n.ID)
	caret := v.edit(n.ID).caret
	if ch == nil || caret < ch.From || caret >= ch.From+len(ch.X) {
		return nil
	}
	return &caretDrag{v: v, id: n.ID, x0: t.x0, x: t.x0, off: ch.X[caret-ch.From] - t.x0, start: caret}
}

// fieldChars is where the renderer drew the characters of field id, the
// focus of page v, in its layout of the frame last sent of it, by rune of
// the field's text: a password's from where it drew its dots, a rune
// inside a character at the character's end (shownText); nil where it
// said nothing of them, or of another text.
func (c *Core) fieldChars(v *View, id string) *LayoutChars {
	l, i, n := c.layout, v.frameFocus, v.node(id)
	if l == nil || n == nil || l.Screen != v.frameScreen || len(l.Nodes) != v.frameNodes || i < 0 || i >= len(l.Nodes) || i >= len(v.frameIDs) || !slices.Contains(v.frameIDs[i], id) {
		return nil
	}
	ch, text := l.Nodes[i].Chars, v.inputs[id]
	shown, _ := shownText(n, text)
	if ch == nil || len(ch.X) == 0 || ch.From < 0 || ch.From+len(ch.X)-1 > len([]rune(shown)) {
		return nil
	}
	if !n.Secret {
		return ch
	}
	b := charBounds(text)
	runes := &LayoutChars{From: b[ch.From]}
	for r := runes.From; r <= b[ch.From+len(ch.X)-1]; r++ {
		runes.X = append(runes.X, ch.X[dotAt(b, r)-ch.From])
	}
	return runes
}

// caretFollow: the finger dragging the caret is at x.
func (c *Core) caretFollow(t *touchState, x float64) {
	d := t.field
	d.x = x
	if d.laying || c.current().top() != d.v {
		return
	}
	ch := c.fieldChars(d.v, d.id)
	if ch == nil {
		return
	}
	l := c.layout
	to, out := d.at(ch, charBounds(d.v.inputs[d.id]), l.Left, l.Left+l.Width)
	if out && d.scrolling {
		return
	}
	d.v.moveCaret(d.id, to, false)
	t.steps = d.v.edit(d.id).caret - d.start
	if !out {
		return
	}
	d.laying, d.scrolling = true, true
	if c.gui != nil {
		d.sent = c.gui.frames
	}
	n := t.n
	time.AfterFunc(touchCaretScroll, func() { c.Post(func() { c.caretScroll(n) }) })
}

// caretScroll: touch n's finger has stayed past an end of the text shown
// for touchCaretScroll; once the renderer has laid out the frame scrolled
// a character, it goes on another.
func (c *Core) caretScroll(n int) {
	t := &c.touch
	d := t.field
	if t.n != n || !t.down || d == nil {
		return
	}
	if d.laying {
		time.AfterFunc(touchCaretScroll, func() { c.Post(func() { c.caretScroll(n) }) })
		return
	}
	d.scrolling = false
	c.caretFollow(t, d.x)
}

// caretLaid: the renderer has laid out a frame; one after the frames sent
// when the caret went out of the text shown has the text scrolled to it
// (by the layout's n; a renderer that does not number them, any; one that
// counts anew, any).
func (c *Core) caretLaid() {
	d, l := c.touch.field, c.layout
	if d == nil || !d.laying || l == nil {
		return
	}
	if !l.numbered() || c.gui == nil || l.Frame > d.sent || c.gui.frames < d.sent {
		d.laying = false
	}
}

// at is the caret the finger puts in a text whose characters as the user
// sees them end at b (charBounds) and whose runes from ch.From on are
// drawn at ch.X, in a box from left to right (0 wide: not known): the
// boundary of b nearest the finger's point (an emoji's U+FE0F, drawn 0
// wide, is not one), or, past an end of those shown with more beyond it
// (by half a character, or the finger near the box's end), the next rune
// out there (out).
func (d *caretDrag) at(ch *LayoutChars, b []int, left, right float64) (to int, out bool) {
	p, last, n := d.x+d.off, len(ch.X)-1, b[len(b)-1]
	half := touchCaret / 2
	if last > 0 {
		half = (ch.X[last] - ch.X[0]) / float64(last) / 2
	}
	box := right > left
	switch {
	case ch.From > 0 && (p < ch.X[0]-half || box && d.x < left+touchCaretEdge && d.x < d.x0):
		return ch.From - 1, true
	case ch.From+last < n && (p > ch.X[last]+half || box && d.x > right-touchCaretEdge && d.x > d.x0):
		return ch.From + last + 1, true
	}
	to, best := ch.From, math.Inf(1)
	for _, i := range b {
		if k := i - ch.From; k >= 0 && k <= last && math.Abs(ch.X[k]-p) <= best {
			to, best = i, math.Abs(ch.X[k]-p)
		}
	}
	return to, false
}
