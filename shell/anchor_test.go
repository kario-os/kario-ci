package shell

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

// anchorRows are n items with IDs prefix0, prefix1, …
func anchorRows(prefix string, n int) []ui.Node {
	var body []ui.Node
	for i := range n {
		id := fmt.Sprintf("%s%d", prefix, i)
		body = append(body, ui.Node{Kind: ui.KindItem, ID: id, Title: "Item " + id, Actions: pick})
	}
	return body
}

// textFirst is the first node of page v with an ID the text layout shows,
// and the row of the body it begins on.
func textFirst(v *View) (string, int) {
	for i := range v.S.Body {
		if g, ok := v.geom[i]; ok && v.S.Body[i].ID != "" && g[0]+g[1] > v.scroll && g[0] < v.scroll+v.bodyH {
			return v.S.Body[i].ID, g[0] - v.scroll
		}
	}
	return "", 0
}

// putAbove updates page v with n nodes put above its own.
func putAbove(v *View, n int) {
	s := v.S
	s.Body = append(anchorRows("e", n), s.Body...)
	v.replace(s)
}

// Scrolled down a page by keys, the focus back up inside what shows, an
// update that puts 50 nodes above those that show leaves the first that
// showed on its row, and the focus where it was: the keys go on from
// there. (Keeping the focus in view only, it went to the bottom row.)
func TestViewAnchorWithKeys(t *testing.T) {
	r := newViewRig(t, 60, false)
	for range 30 {
		r.keys(KeyDown)
	}
	for range 8 {
		r.keys(KeyUp)
	}
	var first, focus string
	var row int
	_ = r.c.onLoop(func() error { first, row = textFirst(r.v); focus = r.v.focus; return nil })
	if first == "" || first == "n0" {
		t.Fatalf("30 ↓ down 60 items: %q shows first", first)
	}
	r.step(func() { putAbove(r.v, 50) })
	_ = r.c.onLoop(func() error {
		if got, at := textFirst(r.v); got != first || at != row {
			t.Errorf("after 50 nodes put above: %s first on row %d, not %s on row %d", got, at, first, row)
		}
		if r.v.focus != focus {
			t.Errorf("the focus went from %s to %s", focus, r.v.focus)
		}
		return nil
	})
	r.keys(KeyUp)
	_ = r.c.onLoop(func() error {
		if got, at := textFirst(r.v); got != first || at != row {
			t.Errorf("↑ within what shows: %s first on row %d, not %s on row %d", got, at, first, row)
		}
		return nil
	})
}

// At the top of a page what is put above shows, as before (the focus
// kept in view), unless the page asks what shows (ui.Screen.View): it
// loads what comes above as it is scrolled there, and the top that
// showed stays. A line above the rest that the update gives a new ID
// (the chat sample's "Earlier messages: N") is not what stays: the first
// node under it is.
func TestViewAnchorAtTheTop(t *testing.T) {
	for _, view := range []bool{false, true} {
		r := newViewRig(t, 60, view)
		r.step(func() { putAbove(r.v, 50) })
		_ = r.c.onLoop(func() error {
			got, at := textFirst(r.v)
			if view && (got != "n0" || at != 0) {
				t.Errorf("a page with View: %s first on row %d, not n0 on row 0", got, at)
			}
			if !view && (got == "n0" || got == "") {
				t.Errorf("a page without View: %s first on row %d, not one put above", got, at)
			}
			return nil
		})
	}
	line := func(id string) ui.Node { return ui.Node{Kind: ui.KindItem, ID: id, Title: "Earlier", Actions: pick} }
	r := newViewRig(t, 0, true)
	r.step(func() {
		r.v.replace(ui.Screen{ID: "list", Title: "List", View: true, Body: append([]ui.Node{line("earlier:100")}, anchorRows("n", 60)...)})
		r.v.focus, r.v.ensure = "n5", true
	})
	var row int
	_ = r.c.onLoop(func() error { row = r.v.geom[1][0] - r.v.scroll; return nil })
	r.step(func() {
		r.v.replace(ui.Screen{ID: "list", Title: "List", View: true, Body: append(append([]ui.Node{line("earlier:50")}, anchorRows("e", 50)...), anchorRows("n", 60)...)})
	})
	_ = r.c.onLoop(func() error {
		if at := r.v.geom[51][0] - r.v.scroll; at != row {
			t.Errorf("50 put under the line: n0 on row %d, not %d", at, row)
		}
		return nil
	})
}

// On phone-paint, a page the keys moved down (the renderer's own offset,
// the focus inside what shows) that an update puts 50 nodes above keeps
// the first node that showed where it showed (the frame's scroll.anchor),
// the focus on the screen, and ↑ then moves the focus, not the body. At
// its top a page shows what was put above, unless it asks what shows
// (ui.Screen.View): its top stays. (Keeping the focus in view only, the
// focus went to the bottom of the screen.)
func TestViewAnchorByKeysOnPhonePaint(t *testing.T) {
	if !alone(t) {
		return
	}
	for _, tc := range []struct {
		name       string
		keys, view bool
	}{{"moved by keys", true, false}, {"at its top", false, false}, {"at its top with View", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			page := func(above int) ui.Screen {
				return ui.Screen{ID: "chat", Title: "Chat", View: tc.view, Body: append(anchorRows("e", above), anchorRows("m", 60)...)}
			}
			r, step, show := appSteps(t, page(0), prebuilt.Paint(t), "--headless", "--snap-dir", t.TempDir())
			c := r.C
			where := func(want int) (l *Layout) {
				t.Helper()
				if _, ok := r.waitFor(func(string) bool {
					l = c.layout
					return l != nil && len(l.Nodes) == want && !r.layoutBehind(l)
				}, 3000); !ok {
					t.Fatalf("no layout of the frame on screen with %d nodes", want)
				}
				return l
			}
			shows := func(l *Layout, i int) bool {
				n := l.Nodes[i]
				return n.Y >= l.Offset-0.5 && n.Y+n.H <= l.Offset+l.Area+0.5
			}
			first := func(l *Layout) int {
				k := 0
				for k < len(l.Nodes) && l.Nodes[k].Y+l.Nodes[k].H <= l.Offset {
					k++
				}
				return k
			}
			if tc.keys {
				step("key", "down 30")
				r.drawNow()
				where(60)
				step("key", "up 5")
				r.drawNow()
			}
			l := where(60)
			v := c.current().top()
			k, focus, fi := first(l), v.focus, v.frameFocus
			y0 := l.Nodes[k].Y - l.Offset
			if !shows(l, fi) || (l.Offset > 0) != tc.keys || tc.keys && (fi == k || l.Nodes[fi].Y+l.Nodes[fi].H > l.Offset+l.Area-1) {
				t.Fatalf("before the update: %s (node %d) does not show inside the body at %v, m%d first", focus, fi, l.Offset, k)
			}
			show(page(50))
			r.pump(100 * time.Millisecond)
			l = where(110)
			if v = c.current().top(); v.focus != focus || !shows(l, v.frameFocus) {
				t.Fatalf("the focus went from %s to %s, at %v below the top of a body %v high", focus, v.focus, l.Nodes[v.frameFocus].Y-l.Offset, l.Area)
			}
			if !tc.keys && !tc.view {
				if got := first(l); got >= 50 {
					t.Fatalf("at the top, nothing put above shows: m%d first", got-50)
				}
				return
			}
			if y := l.Nodes[50+k].Y - l.Offset; math.Abs(y-y0) > 1 {
				t.Fatalf("m%d at %v below the top went to %v as 50 came above (offset %v)", k, y0, y, l.Offset)
			}
			if !tc.keys {
				return
			}
			step("key", "up")
			r.drawNow()
			l = where(110)
			if y := l.Nodes[50+k].Y - l.Offset; math.Abs(y-y0) > 1 || !shows(l, v.frameFocus) || v.frameFocus != 50+fi-1 {
				t.Fatalf("↑: m%d at %v below the top, not %v; the focus on node %d, not %d", k, y, y0, v.frameFocus, 50+fi-1)
			}
		})
	}
}

// By keys, the frames after an update carry its anchor until the renderer
// has laid out one of them (by the layout's n), so frames it draws
// together keep it; those after carry none. (A renderer whose layouts
// come late; a page that asks what shows, anchored at its top.)
func TestViewAnchorByKeysUntilLaidOut(t *testing.T) {
	if !alone(t) {
		return
	}
	page := func(above int) ui.Screen {
		return ui.Screen{ID: "chat", Title: "Chat", View: true, Body: append(anchorRows("e", above), anchorRows("m", 30)...)}
	}
	r, step, show := fakeTouchSteps(t, "numbered", 400, page(0))
	c := r.C
	comesTo(t, r, "laid out", func() bool { return c.layout != nil && !r.layoutBehind(c.layout) })
	sent := func() (f Frame) {
		t.Helper()
		if err := json.Unmarshal(r.GUI.last, &f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	key := func() Frame {
		t.Helper()
		step("key", "down")
		r.drawNow()
		return sent()
	}
	show(page(5))
	comesTo(t, r, "the update sent", func() bool { return len(sent().Body) == 35 })
	want := FrameAnchor{Node: 5, Y: 0}
	if a := sent().Scroll.Anchor; a == nil || *a != want {
		t.Fatalf("the update's frame: anchor %+v, not %+v", a, want)
	}
	if f := key(); f.Focus != 6 || f.Scroll.Anchor == nil || *f.Scroll.Anchor != want {
		t.Fatalf("↓ before the update is laid out: focus %d, anchor %+v, not %+v", f.Focus, f.Scroll.Anchor, want)
	}
	comesTo(t, r, "the update laid out", func() bool { return c.layout != nil && len(c.layout.Nodes) == 35 })
	if f := key(); f.Focus != 7 || f.Scroll.Anchor != nil {
		t.Fatalf("↓ after: focus %d, anchor %+v", f.Focus, f.Scroll.Anchor)
	}
}

// On phone-paint, while a finger drags a page's body, an update puts 50
// nodes above those that show: the first that showed stays where it was
// (the frame's scroll.anchor), and the drag goes on from there; let go,
// the body stays. The finger is the Shell's (a phone without touch in its
// SKU: the renderer says each move) or the renderer's, which follows it
// itself (drag.go).
func TestViewAnchorUnderAFingerOnPhonePaint(t *testing.T) {
	if !alone(t) {
		return
	}
	for _, sku := range []string{"off", "on"} {
		t.Run("sku-touch "+sku, func(t *testing.T) {
			page := ui.Screen{ID: "chat", Title: "Chat", Body: anchorRows("m", 60)}
			r, step, show := appSteps(t, page, prebuilt.Paint(t), "--headless", "--snap-dir", t.TempDir())
			c := r.C
			step("sku-touch", sku)
			if err := r.touchReady("touch"); err != nil {
				t.Fatal(err)
			}
			// where is the renderer's layout of the frame on screen, of
			// want nodes.
			where := func(want int) (l *Layout) {
				t.Helper()
				if _, ok := r.waitFor(func(string) bool {
					l = c.layout
					return l != nil && len(l.Nodes) == want && !r.layoutBehind(l)
				}, 3000); !ok {
					t.Fatalf("no layout of the frame on screen with %d nodes", want)
				}
				return l
			}
			at := time.Duration(0)
			finger := func(phase string, y float64) {
				t.Helper()
				// The renderer tells the Shell where it drags the body
				// once every 50 ms at most.
				time.Sleep(60 * time.Millisecond)
				at += 80 * time.Millisecond
				if err := r.play(phase, 120, y, at); err != nil {
					t.Fatal(err)
				}
			}
			if err := r.play("down", 120, 250, 0); err != nil {
				t.Fatal(err)
			}
			for y := 230.0; y >= 90; y -= 20 {
				finger("move", y)
			}
			l := where(60)
			k := 0
			for k < len(l.Nodes) && l.Nodes[k].Y+l.Nodes[k].H <= 160 {
				k++
			}
			y0 := l.Nodes[k].Y - 160
			show(ui.Screen{ID: "chat", Title: "Chat", Body: append(anchorRows("e", 50), anchorRows("m", 60)...)})
			r.pump(100 * time.Millisecond)
			l = where(110)
			if y := l.Nodes[50+k].Y - l.Offset; math.Abs(y-y0) > 1 {
				t.Fatalf("m%d dragged to %v below the top went to %v as 50 came above (offset %v)", k, y0, y, l.Offset)
			}
			v := c.current().top()
			if !v.dragged || math.Abs(v.dragOff-l.Offset) > 0.5 {
				t.Fatalf("the Shell has the body at %v (dragged %v), the renderer at %v", v.dragOff, v.dragged, l.Offset)
			}
			finger("move", 70)
			r.pump(100 * time.Millisecond)
			if l = where(110); math.Abs(l.Nodes[50+k].Y-l.Offset-(y0-20)) > 1 {
				t.Fatalf("20 px more: m%d at %v below the top, not %v", k, l.Nodes[50+k].Y-l.Offset, y0-20)
			}
			finger("up", 70)
			if err := r.touchTaken(); err != nil {
				t.Fatal(err)
			}
			r.pump(100 * time.Millisecond)
			if l = where(110); math.Abs(l.Nodes[50+k].Y-l.Offset-(y0-20)) > 1 || math.Abs(v.dragOff-l.Offset) > 0.5 {
				t.Fatalf("let go: m%d at %v below the top, not %v; the Shell has the body at %v, the renderer at %v", k, l.Nodes[50+k].Y-l.Offset, y0-20, v.dragOff, l.Offset)
			}
		})
	}
}
