package shell

import (
	"slices"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/ui"
)

// A Mermaid diagram wider than the document, even the other way round, or
// a table wider than it even at two cells a column, is drawn whole and
// shown through a window of the document's width, which ← and → move
// (docs/22 §3.2): the sideways counterpart of a block taller than the
// screen, which ↑ ↓ scroll before the focus moves on (moveFocus). Like a
// text field's caret, the window stops at either end instead of ← going
// back, while such a block is in view.

// docWide is a diagram or table wider than its document: n lines from
// first, each pre runes of prefix and then the block, width columns of it
// avail at a time.
type docWide struct {
	first, n, pre, width, avail int
}

// panStep is how far ← or → moves a window avail columns wide.
func panStep(avail int) int { return max(1, avail/2) }

// docPans: ← → reach doc n of page v and are not the app's: n takes the
// focus, or nothing on the page does, and neither binds ← or →. Elsewhere
// a diagram too wide shows its source, a table its first columns.
func docPans(v *View, n *ui.Node) bool {
	if a, _ := shortcut(v, n, "left"); a != nil {
		return false
	}
	if a, _ := shortcut(v, n, "right"); a != nil {
		return false
	}
	return n.Focusable() && n.ID != "" || len(v.focusables()) == 0
}

// shown is line y as the window shows it, the diagrams moved left by pan
// columns, each no further than its own width allows.
func (res *docResult) shown(y, pan int) []srune {
	line := res.lines[y]
	for _, w := range res.wide {
		if y < w.first || y >= w.first+w.n {
			continue
		}
		off, pre := max(0, min(pan, w.width-w.avail)), min(w.pre, len(line))
		out := append(make([]srune, 0, pre+w.avail), line[:pre]...)
		col := 0
		for _, x := range line[pre:] {
			rw := cv.RuneWidth(x.r)
			lo, hi := max(col, off), min(col+rw, off+w.avail)
			switch {
			case rw == 0 && col > off && col <= off+w.avail:
				out = append(out, x)
			case lo >= hi:
			case hi-lo == rw:
				out = append(out, x)
			default:
				for range hi - lo {
					out = append(out, srune{' ', x.st})
				}
			}
			col += rw
		}
		return out
	}
	return line
}

// panKey is ← (dir -1) or → (1) with a diagram or table too wide in view
// that the keys reach: the window moves half its width that way, or stays
// at the end it is at (a bump). false: no such block shows; the key does
// what it otherwise would.
func (c *Core) panKey(v *View, node *ui.Node, dir int) bool {
	if node != nil && node.Kind != ui.KindDoc {
		return false
	}
	room, step := c.panRoom(v, node)
	if room <= 0 {
		return false
	}
	cur := min(v.pan, room)
	next := max(0, min(room, cur+dir*step))
	if next == cur {
		c.bump(dir, 0)
		return true
	}
	v.pan = next
	return true
}

// panRoom is how far the widest block in view can move, and the step to
// move it by, in the geometry of the screen: the pixel renderer's when it
// is the screen, else the text layout's.
func (c *Core) panRoom(v *View, node *ui.Node) (room, step int) {
	l := c.layout
	pixel := c.renderer != nil && c.renderer.Has("kms") && c.renderer.Has("layout")
	if pixel && (l == nil || l.Screen != v.frameScreen || len(l.Nodes) != v.frameNodes || v.docCols <= 0) {
		return 0, 0
	}
	for i := range v.S.Body {
		n := &v.S.Body[i]
		if n.Kind != ui.KindDoc || node != nil && n != node || !docPans(v, n) {
			continue
		}
		var res *docResult
		var top, bottom float64
		if pixel {
			j := slices.Index(v.frameBody, i)
			if j < 0 || j >= len(l.Nodes) {
				continue
			}
			res = c.laidDoc(n.Text, v.docCols, true)
			if len(res.lines) == 0 {
				continue
			}
			off := l.Offset
			if v.dragged {
				off = v.dragOff
			}
			line := l.Nodes[j].H / float64(len(res.lines))
			top, bottom = (off-l.Nodes[j].Y)/line, (off+l.Area-l.Nodes[j].Y)/line
		} else {
			g, ok := v.geom[i]
			if !ok || v.bodyH <= 0 {
				continue
			}
			res = c.laidDoc(n.Text, c.cfg.W-3, true)
			top = float64(v.shownScroll(v.scroll) - g[0])
			bottom = top + float64(v.bodyH)
		}
		for _, w := range res.wide {
			if float64(w.first+w.n) > top && float64(w.first) < bottom && w.width-w.avail > room {
				room, step = w.width-w.avail, panStep(w.avail)
			}
		}
	}
	return room, step
}
