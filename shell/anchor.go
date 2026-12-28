package shell

import (
	"math"
	"slices"

	"github.com/kario-os/kario/ui"
)

// Scroll anchoring, as CSS's overflow-anchor and RecyclerView's: a page
// updated keeps the first node that showed where it showed, whatever the
// update put above it or took away there (a chat's earlier messages come
// in above those being read). The text layout keeps it in its rows
// (keepText). On the renderer that is the screen, the body is kept in the
// renderer's logical pixels, which only it knows: the frame names the node
// and where it is to stay (scroll.anchor, 23-renderer-protocol.md §4).
// Dragged by a finger, the offset the renderer laid that frame out at is
// the dragged one from then on (dragLaid); moved by keys, the renderer
// keeps the focus in view after (keysAnchor, keysLaid). A page that showed
// its top keeps its top, as a browser's does (what was put above shows),
// unless it asks what shows (ui.Screen.View): that one loads what comes
// above as it is scrolled there.

// anchor is a node of a page by its ID, y below the top of the body as it
// showed (negative: above it); a grid's tile by its row, th high.
type anchor struct {
	id string
	y  float64
	th float64
}

// anchors is what of a page stays in place as it is updated: text, in the
// text layout's rows, until it lays the update out (stale: its geometry
// is of the body before the update); updated: replaced since its last
// frame; drag: of a body a finger dragged, in the renderer's logical
// pixels, until the renderer lays out a frame with it; keys: the same of a
// body the keys move, sent first in the frame after the keysAt frames
// sent.
type anchors struct {
	text    *anchor
	stale   bool
	updated bool
	drag    *anchor
	keys    *anchor
	keysAt  int
}

// anchorUpdate, as page v is replaced by s: the first node with an ID the
// text layout showed that s still has stays where it is. One not laid out
// yet is kept while s has its node.
func (v *View) anchorUpdate(s *ui.Screen) {
	k := &v.anchors
	k.updated = true
	if k.text != nil && !hasNode(s, k.text.id) {
		k.text = nil
	}
	if k.text == nil && !k.stale && v.bodyH > 0 && (v.scroll > 0 || s.View) {
		for i := range v.S.Body {
			g, ok := v.geom[i]
			if id := v.S.Body[i].ID; ok && id != "" && g[0]+g[1] > v.scroll && g[0] < v.scroll+v.bodyH && hasNode(s, id) {
				k.text = &anchor{id: id, y: float64(g[0] - v.scroll)}
				break
			}
		}
	}
	k.stale = true
}

// keepText: the text layout has laid the body out (geom); an update's
// anchor stays where it showed.
func (v *View) keepText() {
	k := &v.anchors
	if a := k.text; a != nil {
		if g, ok := v.geom[v.indexOf(a.id)]; ok {
			v.scroll = g[0] - int(a.y)
		}
		k.text = nil
	}
	k.stale = false
}

func hasNode(s *ui.Screen, id string) bool {
	for i := range s.Body {
		if s.Body[i].ID == id {
			return true
		}
	}
	return false
}

// laidShown is what of page v showed as the renderer last laid out its
// frame (the one before an update): each node of its own with an ID, and
// each tile of a grid's rows (a node of the frame with more than one ID;
// v is already the update), in order, and where it showed, the body where
// a finger dragged it, else where the renderer had it. None where that
// layout is not of the frame, or v showed its top and does not ask what
// shows.
func (c *Core) laidShown(v *View) []anchor {
	l := c.layout
	if l == nil || l.Screen != v.frameScreen || len(l.Nodes) != v.frameNodes {
		return nil
	}
	off := l.Offset
	if v.dragged {
		off = v.dragOff
	}
	if off < 0.5 && !v.S.View {
		return nil
	}
	var shown []anchor
	for i, ids := range v.frameIDs {
		if i >= len(l.Nodes) || l.Nodes[i].Y >= off+l.Area {
			break
		}
		n := l.Nodes[i]
		if cols := v.S.Columns; len(ids) > 1 && cols > 1 {
			th := n.H / float64((len(ids)+cols-1)/cols)
			for j, id := range ids {
				if y := n.Y + float64(j/cols)*th; id != "" && y+th > off && y < off+l.Area {
					shown = append(shown, anchor{id: id, y: y - off, th: th})
				}
			}
		} else if len(ids) == 1 && ids[0] != "" && n.Y+n.H > off {
			shown = append(shown, anchor{id: ids[0], y: n.Y - off})
		}
	}
	return shown
}

// frameGrid: the frame's node i of page v is a grid.
func frameGrid(v *View, i int) bool {
	return v.S.Columns > 1 && i < len(v.frameBody) && v.frameBody[i] < len(v.S.Body) && isTile(&v.S.Body[v.frameBody[i]])
}

// frameAnchor is the anchor of the frame just made of page v, and which it
// is (to send until laid out): sent, the one not laid out yet, else the
// first of shown (laidShown) that is in the frame, a node of its own or a
// grid's tile it showed as; nil for none.
func frameAnchor(v *View, sent *anchor, shown []anchor) (*FrameAnchor, *anchor) {
	if sent != nil {
		shown = append([]anchor{*sent}, shown...)
	}
	for _, a := range shown {
		for i, ids := range v.frameIDs {
			grid := frameGrid(v, i)
			if j := slices.Index(ids, a.id); j >= 0 && grid && a.th > 0 {
				return &FrameAnchor{Node: i, Y: a.y - float64(j/v.S.Columns)*a.th, Tile: &j}, &a
			} else if len(ids) == 1 && ids[0] == a.id && i < len(v.frameBody) && !grid {
				return &FrameAnchor{Node: i, Y: a.y}, &a
			}
		}
	}
	return nil, nil
}

// keysAnchor is the anchor of frame f just made of page v, the keys moving
// its body: as frameAnchor, while the renderer's layout is of the page.
// Only with a focus, which the renderer keeps in view after (a page with
// none it scrolls by pos, which the text layout keeps).
func (c *Core) keysAnchor(v *View, f *Frame, shown []anchor) *FrameAnchor {
	k := &v.anchors
	if l := c.layout; f.Focus < 0 || l == nil || l.Screen != f.Screen {
		k.keys = nil
		return nil
	}
	was := k.keys
	fa, a := frameAnchor(v, was, shown)
	if k.keys = a; a != nil && (was == nil || *a != *was) && c.gui != nil {
		k.keysAt = c.gui.frames
	}
	return fa
}

// keysLaid: the renderer has laid out a frame of the page on top; one
// after the keysAt frames carried the keys' anchor (by the layout's n; a
// renderer that does not number them, any; one that counts anew, any), so
// the frames after need none.
func (c *Core) keysLaid() {
	v, l := c.current().top(), c.layout
	if v == nil || v.anchors.keys == nil || l == nil || l.Screen != v.frameScreen || len(l.Nodes) != v.frameNodes {
		return
	}
	if !l.numbered() || c.gui == nil || l.Frame > v.anchors.keysAt || c.gui.frames < v.anchors.keysAt {
		v.anchors.keys = nil
	}
}

// dragLaid: the renderer has laid out the frame last sent of the page on
// top, which a finger dragged. The offset it laid the body out at is the
// dragged one (a frame with an anchor moved it by what came above), and
// a drag under way goes on from there.
func (c *Core) dragLaid() {
	v, l := c.current().top(), c.layout
	if v == nil || !v.dragged || l == nil || l.Screen != v.frameScreen || len(l.Nodes) != v.frameNodes {
		return
	}
	if l.numbered() && c.gui != nil && l.Frame != c.gui.frames || !l.numbered() && v.anchors.drag == nil {
		return
	}
	v.anchors.drag = nil
	by := l.Offset - v.dragOff
	for _, s := range []*touchScroll{c.touch.scroll, c.drag.scroll} {
		if s != nil && s.v == v {
			s.l, s.max = l, math.Max(0, l.Content-l.Area)
			if math.Abs(by) >= 0.5 {
				s.from += by
			}
		}
	}
	if math.Abs(by) >= 0.5 {
		v.dragOff = l.Offset
		dragFocus(v, l, l.Offset)
	}
}
