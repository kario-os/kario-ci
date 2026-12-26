package shell

import (
	"encoding/json"
	"time"

	"github.com/kario-os/kario/ui"
)

// An app's page with ui.Screen.View is told which of its nodes show
// (ui.EventView), as RecyclerView and indexPathsForVisibleRows tell theirs:
// a chat fetches the pictures the user scrolls to. What shows is what the
// renderer that is the screen laid out ("layout"), else the text layout.
// A change waits viewEvery, then the app gets what shows by then unless it
// knows it, so a held key tells it ten times a second at most. Only the
// app in front is told, never while it is frozen (it hears the latest once
// thawed); a page without View costs no more than the check of its field.
// A page with ui.Screen.ViewFocus is told so which node has the focus as
// it moves (Settings › Appearance previews the row the focus is on).

const viewEvery = ui.ViewEveryMS * time.Millisecond

// viewAsks: the page asks to be told what shows or where the focus is.
func viewAsks(v *View) bool { return v.S.View || v.S.ViewFocus }

// viewWatch is what the app's process was told of its pages: of the page
// serial page, told. waiting: a wait is on; held: it ended while the app
// was frozen. gen tells this process's waits from those of the one before.
type viewWatch struct {
	page    uint64
	told    ui.ViewState
	waiting bool
	held    bool
	gen     int
}

// viewStart: a new process knows nothing of what shows.
func (a *App) viewStart() { a.view = viewWatch{gen: a.view.gen + 1} }

// viewSeen runs once the page in front is laid out (render, frame): a
// change starts the wait.
func (c *Core) viewSeen() {
	a := c.current()
	v := a.top()
	if a == c.sys || v == nil || !viewAsks(v) || a.view.waiting || !a.ready || a.stale {
		return
	}
	if s, ok := c.viewShows(v); ok && (a.view.page != v.serial || s != a.view.told) {
		a.view.waiting = true
		gen := a.view.gen
		time.AfterFunc(viewEvery, func() { c.Post(func() { c.viewDue(a, gen) }) })
	}
}

func (c *Core) viewDue(a *App, gen int) {
	if a.view.gen != gen {
		return
	}
	a.view.waiting = false
	c.viewTell(a)
}

// viewTell tells a what of its top page shows now, unless it knows.
func (c *Core) viewTell(a *App) {
	v := a.top()
	if c.current() != a || v == nil || !viewAsks(v) || !a.ready || a.stale {
		return
	}
	s, ok := c.viewShows(v)
	if !ok || a.view.page == v.serial && s == a.view.told {
		return
	}
	if a.frozen {
		a.view.held = true
		return
	}
	raw, _ := json.Marshal(s)
	a.view.page, a.view.told, a.view.held = v.serial, s, false
	a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventView, Value: string(raw)})
}

// viewThawed: what it missed frozen, the latest only.
func (c *Core) viewThawed(a *App) {
	if a.view.held {
		a.view.held = false
		c.viewTell(a)
	}
}

// viewShows is what of page v shows; false while that is not known: not laid
// out yet, or the renderer that is the screen has not laid out the frame
// v was last sent as. A page with only ViewFocus is told the focus alone.
func (c *Core) viewShows(v *View) (ui.ViewState, bool) {
	s := ui.ViewState{Screen: v.S.ID}
	if v.S.ViewFocus {
		s.Focus = v.focus
		if !v.S.View {
			return s, true
		}
	}
	see := func(id string) {
		if id == "" {
			return
		}
		if s.First == "" {
			s.First = id
		}
		s.Last = id
	}
	if c.renderer != nil && c.renderer.Has("kms") && c.renderer.Has("layout") {
		l := c.layout
		if l == nil || l.Screen != v.frameScreen || len(l.Nodes) != v.frameNodes {
			return s, false
		}
		off := l.Offset
		if v.dragged {
			off = v.dragOff
		}
		for i, ids := range v.frameIDs {
			if i >= len(l.Nodes) || i >= len(v.frameBody) || len(ids) == 0 {
				break
			}
			n, cols := l.Nodes[i], 1
			if k := v.frameBody[i]; v.S.Columns > 1 && k >= 0 && k < len(v.S.Body) && isTile(&v.S.Body[k]) {
				cols = v.S.Columns
			}
			th := n.H / float64((len(ids)+cols-1)/cols)
			for j, id := range ids {
				if y := n.Y + float64(j/cols)*th; y+th > off && y < off+l.Area {
					see(id)
				}
			}
		}
		return s, true
	}
	if v.bodyH <= 0 {
		return s, false
	}
	for i := range v.S.Body {
		if g, ok := v.geom[i]; ok && g[0]+g[1] > v.scroll && g[0] < v.scroll+v.bodyH {
			see(v.S.Body[i].ID)
		}
	}
	return s, true
}
