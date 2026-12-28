package shell

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// viewRig is an app in front with a page of n items, the page asking what
// shows (ui.Screen.View) or not; the screen is drawn after each step, as
// the device mode's loop draws it after each event.
type viewRig struct {
	c *Core
	a *App
	v *View
}

func newViewRig(t *testing.T, n int, view bool) *viewRig {
	t.Helper()
	r := &viewRig{c: loopCore(t, t.TempDir())}
	var body []ui.Node
	for i := range n {
		body = append(body, ui.Node{Kind: ui.KindItem, ID: fmt.Sprintf("n%d", i), Title: fmt.Sprintf("Item %d", i), Actions: pick})
	}
	r.a = &App{M: &Manifest{ID: "com.test.view", Name: "View"}, running: true, ready: true, out: make(chan outbound, 1024)}
	r.v = newView(ui.Screen{ID: "list", Title: "List", Body: body, View: view})
	r.a.stack = []*View{r.v}
	r.step(func() {
		r.c.booted = time.Now().Add(-bootDuration)
		r.c.fg = r.a
	})
	t.Cleanup(func() { r.step(func() { r.c.fg = nil }) })
	return r
}

func (r *viewRig) step(f func()) {
	_ = r.c.onLoop(func() error {
		f()
		r.c.Render()
		return nil
	})
}

func (r *viewRig) keys(names ...string) {
	for _, k := range names {
		r.step(func() { r.c.Key(Named(k)) })
	}
}

// views are the view events the app gets, and when each came: want of
// them (5 s at most), then any more within viewSettle; want -1: until
// none comes for viewSettle.
func (r *viewRig) views(t *testing.T, want int) ([]ui.ViewState, []time.Time) {
	t.Helper()
	var got []ui.ViewState
	var at []time.Time
	limit := time.After(5 * time.Second)
	settle := func() <-chan time.Time {
		if len(got) >= want {
			return time.After(viewSettle)
		}
		return nil
	}
	quiet := settle()
	for {
		select {
		case o := <-r.a.out:
			if o.m.T != ui.MsgEvent || o.m.Event != ui.EventView {
				continue
			}
			var s ui.ViewState
			if err := json.Unmarshal([]byte(o.m.Value), &s); err != nil {
				t.Fatalf("view event %q: %v", o.m.Value, err)
			}
			got, at = append(got, s), append(at, time.Now())
			if want < 0 || len(got) == want {
				quiet = settle()
			}
		case <-quiet:
			return got, at
		case <-limit:
			return got, at
		}
	}
}

// shows is what the page shows now, by the Shell's reckoning.
func (r *viewRig) shows() ui.ViewState {
	var s ui.ViewState
	_ = r.c.onLoop(func() error { s, _ = r.c.viewShows(r.v); return nil })
	return s
}

// settle waits out a wait for a view event under way.
const viewSettle = 3 * viewEvery

// A page that asks is told what shows when it opens, and again when
// scrolling moves its first or last node on the screen; a key that moves
// the focus within what shows tells it nothing.
func TestViewEventWhenScrolled(t *testing.T) {
	r := newViewRig(t, 40, true)
	got, _ := r.views(t, 1)
	if len(got) != 1 || got[0] != r.shows() || got[0].Screen != "list" || got[0].First != "n0" || got[0].Last == "" || got[0].Last == "n39" {
		t.Fatalf("on opening: %+v, want one with n0 first (it shows %+v)", got, r.shows())
	}
	first := got[0]
	r.keys(KeyLast)
	got, _ = r.views(t, 1)
	if len(got) != 1 || got[0] != r.shows() || got[0].Last != "n39" || got[0].First == "n0" {
		t.Fatalf("scrolled to the end: %+v, want one with n39 last (it shows %+v)", got, r.shows())
	}
	r.keys(KeyUp)
	if got, _ = r.views(t, 0); len(got) != 0 {
		t.Fatalf("↑ within what shows: %+v, want nothing", got)
	}
	r.keys(KeyFirst)
	if got, _ = r.views(t, 1); len(got) != 1 || got[0] != first {
		t.Fatalf("back at the top: %+v, want %+v", got, first)
	}
}

// A page that does not ask is never told, however it scrolls; nor is a
// page that asks while another app is in front.
func TestNoViewEventWithoutView(t *testing.T) {
	r := newViewRig(t, 40, false)
	r.keys(KeyLast, KeyFirst, KeyPageDown)
	if got, _ := r.views(t, 0); len(got) != 0 {
		t.Fatalf("a page without View: %+v", got)
	}
	r.step(func() {
		r.v.S.View = true
		r.c.fg = nil
	})
	r.keys(KeyLast)
	if got, _ := r.views(t, 0); len(got) != 0 {
		t.Fatalf("an app not in front: %+v", got)
	}
}

// A page with ViewFocus is told where the focus is when it asks and each
// time a key moves it; with ViewFocus alone, nothing of what shows. With
// View too, both.
func TestViewEventFollowsTheFocus(t *testing.T) {
	r := newViewRig(t, 40, false)
	r.step(func() { r.v.S.ViewFocus = true })
	got, _ := r.views(t, 1)
	if len(got) != 1 || got[0] != (ui.ViewState{Screen: "list", Focus: "n0"}) {
		t.Fatalf("on asking: %+v, want the focus on n0 alone", got)
	}
	r.keys(KeyDown)
	if got, _ = r.views(t, 1); len(got) != 1 || got[0] != (ui.ViewState{Screen: "list", Focus: "n1"}) {
		t.Fatalf("↓: %+v, want the focus on n1", got)
	}
	r.keys(KeyDown, KeyDown)
	if got, _ = r.views(t, -1); len(got) == 0 || got[len(got)-1].Focus != "n3" {
		t.Fatalf("↓ ↓: %+v, want the focus on n3 at last", got)
	}
	r.step(func() { r.v.S.View = true })
	if got, _ = r.views(t, 1); len(got) != 1 || got[0].Focus != "n3" || got[0].First != "n0" {
		t.Fatalf("asking for View too: %+v, want what shows with the focus on n3", got)
	}
	r.keys(KeyLast)
	if got, _ = r.views(t, 1); len(got) != 1 || got[0] != r.shows() || got[0].Focus != "n39" || got[0].Last != "n39" {
		t.Fatalf("with View too, at the end: %+v (it shows %+v)", got, r.shows())
	}
}

// A held key scrolls a long page: the app is told once every viewEvery at
// most, and in the end what shows.
func TestViewEventsUnderKeyRepeat(t *testing.T) {
	r := newViewRig(t, 300, true)
	r.views(t, 1)
	start := time.Now()
	for range 60 {
		r.keys(KeyDown)
		time.Sleep(10 * time.Millisecond)
	}
	got, at := r.views(t, -1)
	if len(got) < 2 {
		t.Fatalf("%d view events while the page scrolled for %s", len(got), time.Since(start))
	}
	if most := int(at[len(at)-1].Sub(start)/viewEvery) + 1; len(got) > most {
		t.Errorf("%d view events in %s: more than one every %s", len(got), at[len(at)-1].Sub(start), viewEvery)
	}
	if last := got[len(got)-1]; last != r.shows() {
		t.Errorf("the last view event: %+v, the page shows %+v", last, r.shows())
	}
}

// The page opened again (a new page of the same screen) is told what
// shows, even what its last one was told; an update of it is not.
func TestViewEventForANewPage(t *testing.T) {
	r := newViewRig(t, 40, true)
	r.views(t, 1)
	r.step(func() { r.v.replace(r.v.S) })
	if got, _ := r.views(t, 0); len(got) != 0 {
		t.Fatalf("after an update that moved nothing: %+v", got)
	}
	r.step(func() {
		r.v = newView(r.v.S)
		r.a.stack = []*View{r.v}
	})
	if got, _ := r.views(t, 1); len(got) != 1 || got[0] != r.shows() {
		t.Fatalf("the page opened again: %+v, want %+v", got, r.shows())
	}
}

// While the app is frozen it is told nothing; thawed, the latest of what
// changed meanwhile, once.
func TestViewEventWhileFrozen(t *testing.T) {
	r := newViewRig(t, 200, true)
	r.views(t, 1)
	r.step(func() { r.a.frozen = true })
	r.keys(KeyLast)
	r.views(t, 0)
	r.keys(KeyPageUp)
	if got, _ := r.views(t, 0); len(got) != 0 {
		t.Fatalf("frozen: %+v", got)
	}
	r.step(func() { r.c.thaw(r.a) })
	if got, _ := r.views(t, 1); len(got) != 1 || got[0] != r.shows() {
		t.Fatalf("thawed: %+v, want only the latest, %+v", got, r.shows())
	}
}

// On the panel the pixel renderer is, what shows is what it laid out:
// its nodes' geometry and offset, a grid's rows, and the offset a finger
// dragged the body to; nothing is known of a frame it has not laid out.
func TestViewFromTheRenderersLayout(t *testing.T) {
	r := newViewRig(t, 10, true)
	dev, _ := DeviceByID("bar-t9")
	var nodes []LayoutNode
	for i := range 10 {
		nodes = append(nodes, LayoutNode{Y: float64(i) * 30, H: 30})
	}
	at := func(off float64) (s ui.ViewState, ok bool) {
		_ = r.c.onLoop(func() error {
			r.c.Frame(dev)
			r.c.renderer = &RendererInfo{Features: []string{"kms", "layout"}}
			r.c.layout = &Layout{Screen: r.v.frameScreen, Area: 100, Offset: off, Nodes: nodes}
			s, ok = r.c.viewShows(r.v)
			return nil
		})
		return s, ok
	}
	for _, c := range []struct {
		off         float64
		first, last string
	}{{0, "n0", "n3"}, {45, "n1", "n4"}, {200, "n6", "n9"}} {
		if s, ok := at(c.off); !ok || s.First != c.first || s.Last != c.last {
			t.Errorf("offset %v: %+v (%v), want %s to %s", c.off, s, ok, c.first, c.last)
		}
	}
	r.step(func() { r.v.dragged, r.v.dragOff = true, 200 })
	if s, _ := at(0); s.First != "n6" {
		t.Errorf("dragged to 200: %+v", s)
	}
	_ = r.c.onLoop(func() error {
		r.c.layout.Screen = "com.test.view/other"
		if _, ok := r.c.viewShows(r.v); ok {
			t.Error("known from the layout of another frame")
		}
		r.c.renderer, r.c.layout = nil, nil
		return nil
	})

	grid := newViewRig(t, 0, true)
	_ = grid.c.onLoop(func() error {
		var tiles []ui.Node
		for i := range 9 {
			tiles = append(tiles, ui.Node{Kind: ui.KindItem, Style: ui.StyleTile, ID: fmt.Sprintf("t%d", i), Title: "T", Actions: pick})
		}
		grid.v = newView(ui.Screen{ID: "grid", Columns: 3, Body: tiles, View: true})
		grid.a.stack = []*View{grid.v}
		grid.c.Frame(dev)
		grid.c.renderer = &RendererInfo{Features: []string{"kms", "layout"}}
		grid.c.layout = &Layout{Screen: grid.v.frameScreen, Area: 50, Offset: 35, Nodes: []LayoutNode{{Y: 0, H: 90}}}
		if s, ok := grid.c.viewShows(grid.v); !ok || s.First != "t3" || s.Last != "t8" {
			t.Errorf("a grid's rows 2 and 3 show: %+v (%v)", s, ok)
		}
		grid.c.renderer, grid.c.layout = nil, nil
		return nil
	})
}

// The calculator's page, laid out at the bottom with "=" focused, on a text
// screen 12 rows high: its sum and result show above the keys, each row of
// keys one line high (it was scrolled off above them, as on bar-qwerty's
// and the communicator's panels). 24 rows high, as the selftest's screen,
// where it fits, each row of keys keeps the blank line under it.
func TestRendererTextBottomPageKeepsWhatIsAboveItsKeys(t *testing.T) {
	body := []ui.Node{{Kind: ui.KindText, ID: "_0", Text: "12+30", Style: ui.StyleDisplay}, {Kind: ui.KindText, ID: "_1", Text: "= 42", Style: ui.StyleAccent}}
	for _, k := range []string{"7", "8", "9", "÷", "4", "5", "6", "×", "1", "2", "3", "−", "C", "0", ".", "+", "(", ")", "←", "="} {
		body = append(body, ui.Node{Kind: ui.KindItem, Style: ui.StyleTile, ID: "k:" + k, Title: k, Actions: pick})
	}
	for _, c := range []struct{ h, row int }{{12, 1}, {24, 2}} {
		r := newViewRig(t, 0, false)
		var screen string
		var row [2]int
		r.step(func() {
			r.v = newView(ui.Screen{ID: "calc", Title: "Calculator", Body: body, Columns: 4, Layout: ui.LayoutBottom, Focus: "k:="})
			r.a.stack = []*View{r.v}
			r.c.cfg.H = c.h
		})
		_ = r.c.onLoop(func() error {
			screen, row = r.c.Render().Plain(), r.v.geom[2]
			return nil
		})
		for _, want := range []string{"12+30", "= 42", "←"} {
			if !strings.Contains(screen, want) {
				t.Errorf("%d rows: no %q on the screen:\n%s", c.h, want, screen)
			}
		}
		if row[1] != c.row {
			t.Errorf("%d rows: a row of keys %d high, want %d", c.h, row[1], c.row)
		}
	}
}
