package shell

import (
	"fmt"
	"strings"

	"github.com/kario-os/kario/ui"
)

// Tap is a pointer's click on body node i of the frame for screen (in a
// grid, its tile): the node takes the focus and is chosen as OK would
// choose it. A click meant for a screen since replaced, under a dialog, on
// the locked keypad or on what cannot take the focus does nothing. Its OK
// carries the node (Key.tap): held behind an action the app has not
// answered (input.go), it is still that node's, not the one a later click
// put the focus on.
func (c *Core) Tap(screen string, node, tile int) {
	if c.Wake("key") {
		return
	}
	c.lastKey = c.now()
	if c.keylock || len(c.overlays) > 0 {
		return
	}
	if t, _ := c.tapAt(screen, node, tile); t != nil {
		c.Key(Key{Name: KeyEnter, tap: t})
	}
}

// tapTarget is the body node id of page v that a click or a tap was on;
// spot: where on a web node's page a finger's tap or long press came down
// (webSpotAt; nil for a pointer's click, which names no point).
type tapTarget struct {
	v    *View
	id   string
	spot *webSpot
}

// tapAt is the body node of the frame for screen (in a grid, its tile)
// on the page on top, and the node; nil for a screen since replaced or a
// node that cannot take the focus.
func (c *Core) tapAt(screen string, node, tile int) (*tapTarget, *ui.Node) {
	a := c.current()
	if a == nil {
		return nil, nil
	}
	v := a.top()
	if v == nil || screen != v.frameScreen || node < 0 || node >= len(v.frameIDs) || tile < 0 || tile >= len(v.frameIDs[node]) {
		return nil, nil
	}
	id := v.frameIDs[node][tile]
	i := v.indexOf(id)
	if i < 0 || !v.S.Body[i].Focusable() {
		return nil, nil
	}
	return &tapTarget{v: v, id: id}, &v.S.Body[i]
}

// tapFocus puts the focus on t's node and returns it; nil, the focus left
// as it was, once its page is no longer on top or the node cannot take
// the focus.
func (c *Core) tapFocus(t *tapTarget) *ui.Node {
	a := c.current()
	if a == nil || a.top() != t.v {
		return nil
	}
	v := t.v
	i := v.indexOf(t.id)
	if i < 0 || !v.S.Body[i].Focusable() {
		return nil
	}
	v.focus, v.focusIdx, v.ensure, v.stick = t.id, i, true, false
	return &v.S.Body[i]
}

// tapText clicks the body node whose title holds text, at the indices the
// renderer would report for it (the selftest's "tap").
func (c *Core) tapText(text string) error {
	a := c.current()
	if a == nil || a.top() == nil {
		return fmt.Errorf("no screen")
	}
	v := a.top()
	if len(v.frameIDs) == 0 {
		return fmt.Errorf("no frame laid out (the case needs a pixel renderer: require-gui)")
	}
	for i, ids := range v.frameIDs {
		for j, id := range ids {
			if k := v.indexOf(id); k >= 0 && strings.Contains(v.S.Body[k].Title, text) {
				c.Tap(v.frameScreen, i, j)
				return nil
			}
		}
	}
	return fmt.Errorf("no node titled %q in the frame", text)
}
