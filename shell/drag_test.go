package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// dragRig is a touchRig on a touch phone whose renderer follows drags,
// booted.
func dragRig(t *testing.T) *touchRig {
	r := bootedRig(t)
	_ = r.c.onLoop(func() error { r.c.SetTouchSKU(true); return nil })
	return r
}

func bootedRig(t *testing.T) *touchRig {
	r := newTouchRig(t, "touch", "drag")
	_ = r.c.onLoop(func() error { r.c.booted = time.Now().Add(-bootDuration); return nil })
	return r
}

// drag is a drag line from the renderer: drag n of kind on screen, in
// phase, with more members.
func (r *touchRig) drag(kind, phase string, n int, screen string, more map[string]any) {
	r.t.Helper()
	m := map[string]any{"t": "drag", "kind": kind, "phase": phase, "n": n, "screen": screen}
	for k, v := range more {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	if _, err := r.out.Write(append(b, '\n')); err != nil {
		r.t.Fatal(err)
	}
	r.idle()
}

func dragPhoto(n int) ui.Screen {
	return ui.Screen{ID: fmt.Sprint("view:", n), Title: fmt.Sprint("Photo ", n),
		Actions: []ui.Action{{ID: "prev", Label: "Previous", Key: "left"}, {ID: "next", Label: "Next", Key: "right"}},
		Body: []ui.Node{{Kind: ui.KindText, Text: "Words"},
			{Kind: ui.KindImage, Src: fmt.Sprint("gen:", n), Prev: fmt.Sprint("gen:", n-1), Next: fmt.Sprint("gen:", n+1), Rows: 4}}}
}

var dragDetail = ui.Screen{ID: "detail", Title: "Detail", Body: []ui.Node{{Kind: ui.KindText, Text: "Words"},
	{Kind: ui.KindItem, ID: "x", Title: "Row", Actions: []ui.Action{{ID: "open", Label: "Open", Primary: true}}},
	{Kind: ui.KindInput, ID: "note", Placeholder: "Note"}}}

// Only a touch phone's frames offer drags, and only to a renderer that
// follows them: a keyboard phone's frames stay as they were.
func TestDragIsOnlyOnATouchPhone(t *testing.T) {
	if !alone(t) {
		return
	}
	r := bootedRig(t)
	r.push(dragPhoto(2))
	named := mustJSON(t, unclocked(r.frame()))
	r.push(dragDetail)
	if d := r.frame().Drag; d != nil {
		t.Fatalf("a keyboard phone's frame offers drags: %+v", d)
	}
	bare := dragPhoto(2)
	bare.Body[1].Prev, bare.Body[1].Next = "", ""
	r.push(bare)
	if plain := mustJSON(t, unclocked(r.frame())); named != plain {
		t.Fatalf("a keyboard phone's frame of a photo naming those beside\n%s\nof one naming none\n%s", named, plain)
	}
	r.push(dragDetail)
	_ = r.c.onLoop(func() error { r.c.SetTouchSKU(true); return nil })
	if d := r.frame().Drag; d == nil || !d.Scroll || d.Back == nil {
		t.Fatalf("a touch phone's frame: %+v", d)
	}
	_ = r.c.onLoop(func() error { r.c.gui.info.Features = []string{"touch"}; return nil })
	if d := r.frame().Drag; d != nil {
		t.Fatalf("a renderer without drag is offered %+v", d)
	}
}

// A frame offers the page Back would show, as a frame shows it when Back
// went there; not while Back does something else first (a field's keys),
// nor under a menu.
func TestDragOffersWhatBackShows(t *testing.T) {
	if !alone(t) {
		return
	}
	r := dragRig(t)
	r.push(dragDetail)
	d := r.frame().Drag
	if d == nil || d.Back == nil || d.Side != nil {
		t.Fatalf("on a page over the list: %+v", d)
	}
	b := d.Back
	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyEsc)); return nil })
	f := r.frame()
	shown := FramePage{Screen: f.Screen, Title: f.Title, Busy: f.Busy, Layout: f.Layout, Body: f.Body, Focus: f.Focus, Scroll: f.Scroll, Soft: f.Soft}
	if want, got := mustJSON(t, shown), mustJSON(t, b); got != want {
		t.Fatalf("back offered\n%s\nBack shows\n%s", got, want)
	}
	if d := f.Drag; d == nil || d.Back != nil || !d.Scroll {
		t.Fatalf("on the app's first page, opened from standby: %+v", d)
	}

	r.push(dragDetail)
	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyDown)); return nil })
	if r.focus() != "note" {
		t.Fatalf("focus on %q", r.focus())
	}
	if d := r.frame().Drag; d == nil || d.Back != nil {
		t.Fatalf("in a field (Back deletes there): %+v", d)
	}
	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyUp)); return nil })
	r.tap(10, 310, TouchHit{Area: "soft", Soft: 0})
	until(t, r.c, "the Options menu", func() bool { return len(r.c.overlays) == 1 })
	if d := r.frame().Drag; d != nil {
		t.Fatalf("under a menu: %+v", d)
	}
	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyEsc)); return nil })

	r.send(ui.Msg{T: ui.MsgReset, Screen: &touchList})
	until(t, r.c, "the list alone", func() bool { return title(r.a) == "List" && len(r.a.stack) == 1 })
	opened := false
	_ = r.c.onLoop(func() error {
		r.c.GoHome()
		r.c.openSystem("sys.menu")
		r.c.systemAction(r.c.sys.top(), &ui.Node{ID: "app:" + r.a.M.ID}, ui.Action{ID: "open"})
		opened = r.c.fg == r.a
		return nil
	})
	if !opened {
		t.Fatal("the menu did not open the app")
	}
	d = r.frame().Drag
	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyEsc)); return nil })
	if f := r.frame(); d == nil || d.Back == nil || d.Back.Screen != f.Screen || d.Back.Title != f.Title || len(d.Back.Body) != len(f.Body) {
		t.Fatalf("on the app's first page, opened from the menu: %+v; Back went to %s", d, f.Screen)
	}
	_ = r.c.onLoop(func() error { r.c.GoHome(); r.c.openSystem("sys.notifs"); return nil })
	if d := r.frame().Drag; d != nil && (d.Back != nil || d.Scroll) {
		t.Fatalf("in the notification centre (Back lifts it, a finger up on it is the Shell's): %+v", d)
	}
}

// unclocked is f without the status bar's clock, which may turn to the
// next minute between two frames a test compares.
func unclocked(f *Frame) *Frame {
	f.Status.Time = ""
	return f
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A picture whose page puts others in its place at ← and → offers them
// beside it; a way the page binds to nothing brings none.
func TestDragOffersThePicturesBeside(t *testing.T) {
	if !alone(t) {
		return
	}
	r := dragRig(t)
	r.push(dragPhoto(2))
	d := r.frame().Drag
	if d == nil || d.Side == nil || d.Side.Node != 1 || d.Side.Prev == nil || d.Side.Next == nil {
		t.Fatalf("a photo between two: %+v", d)
	}
	if got, want := mustJSON(t, d.Side.Next), mustJSON(t, r.c.frameImage("gen:3", nil, 4, false)); got != want {
		t.Error("next is not the picture → shows")
	}
	s := dragPhoto(5)
	s.ID, s.Actions = "view:last", s.Actions[:1]
	r.push(s)
	if d := r.frame().Drag; d == nil || d.Side == nil || d.Side.Prev == nil || d.Side.Next != nil {
		t.Fatalf("a photo with nothing at →: %+v", d)
	}
	s.ID, s.Actions = "view:alone", nil
	r.push(s)
	if d := r.frame().Drag; d == nil || d.Side != nil {
		t.Fatalf("a photo with nothing either way: %+v", d)
	}
}

// The Shell changes once a drag went through, by the key the renderer's
// picture stands for: Back for back, → or ← for side, at the time the
// finger came down. Frames say it done once they show where it went; one
// gone through on a page no longer on top changes nothing.
func TestADragGoesThroughOnce(t *testing.T) {
	if !alone(t) {
		return
	}
	r := dragRig(t)
	r.push(dragDetail)
	detail := r.screen()
	r.drag("back", "start", 1, detail, nil)
	if d := r.frame().Drag; d.Done != 0 {
		t.Fatalf("done %d before it went through", d.Done)
	}
	r.drag("back", "commit", 1, detail, nil)
	until(t, r.c, "back on the list", func() bool { return title(r.a) == "List" })
	if d := r.frame().Drag; d == nil || d.Done != 1 {
		t.Fatalf("on the list: %+v", d)
	}
	r.drag("back", "commit", 1, detail, nil)
	r.drag("back", "commit", 2, detail, nil)
	if got := title(r.a); got != "List" {
		t.Fatalf("a drag gone through on a page gone moved the list to %q", got)
	}
	if d := r.frame().Drag; d.Done != 2 {
		t.Fatalf("done %d after the one on a page gone", d.Done)
	}

	r.push(dragPhoto(1))
	photo := r.screen()
	r.drag("side", "start", 3, photo, nil)
	r.drag("side", "commit", 3, photo, map[string]any{"dir": 1})
	r.action(" next")
	if d := r.frame().Drag; d.Done != 2 {
		t.Fatalf("done %d before the app put the next photo in", d.Done)
	}
	s := dragPhoto(2)
	r.send(ui.Msg{T: ui.MsgReplace, Screen: &s})
	until(t, r.c, s.Title, func() bool { return title(r.a) == s.Title })
	if d := r.frame().Drag; d.Done != 3 {
		t.Fatalf("done %d with the next photo in", d.Done)
	}
	r.drag("side", "start", 4, r.screen(), nil)
	r.drag("side", "commit", 4, r.screen(), map[string]any{"dir": -1})
	r.action(" prev")
	r.drag("side", "start", 5, r.screen(), nil)
	r.drag("side", "cancel", 5, r.screen(), nil)
	r.noAction()
}

// A drag that went through as the screen went off (the power key pressed
// while the page settled) changes nothing: its key would light the screen
// again, which a touch never does.
func TestADragGoneThroughWithTheScreenOffDoesNothing(t *testing.T) {
	if !alone(t) {
		return
	}
	r := dragRig(t)
	r.push(dragDetail)
	detail := r.screen()
	r.drag("back", "start", 1, detail, nil)
	_ = r.c.onLoop(func() error { r.c.screenOff("power key"); return nil })
	r.drag("back", "commit", 1, detail, nil)
	var off bool
	_ = r.c.onLoop(func() error { off = r.c.ScreenOff(); return nil })
	if !off {
		t.Fatal("a drag gone through lit the screen")
	}
	if got := title(r.a); got != "Detail" {
		t.Fatalf("a drag gone through with the screen off went to %q", got)
	}
	_ = r.c.onLoop(func() error { r.c.Wake("key"); return nil })
	if d := r.frame().Drag; d == nil || d.Done != 1 {
		t.Fatalf("lit again: %+v", d)
	}
}

// A finger the renderer took is no tap or long press of the Shell's; one
// that came down on a list flinging and stopped it is neither either.
func TestADraggedFingerIsNoTap(t *testing.T) {
	if !alone(t) {
		return
	}
	r := dragRig(t)
	r.say("down", 120, 60, func() *TouchHit { h := r.row(1); return &h }())
	r.drag("side", "start", 1, r.screen(), nil)
	time.Sleep(600 * time.Millisecond)
	r.say("up", 200, 60, nil)
	r.noAction()
	if n := len(r.c.overlays); n != 0 {
		t.Fatalf("%d overlays: a long press", n)
	}

	caught := func() {
		b, _ := json.Marshal(map[string]any{"t": "touch", "phase": "down", "x": 120, "y": 90, "hit": r.row(2), "caught": true})
		if _, err := r.out.Write(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	caught()
	r.say("up", 121, 90, nil)
	r.noAction()
	caught()
	time.Sleep(600 * time.Millisecond)
	if n := len(r.c.overlays); n != 0 {
		t.Fatalf("%d overlays: a long press after a fling caught", n)
	}
	r.say("up", 121, 90, nil)
	r.noAction()
	r.tap(120, 90, r.row(2))
	r.action("c open")
}

// A body the renderer scrolls under the finger moves the Shell's focus as
// its own drag does, to stay on what shows; where it stopped is the
// frames' offset until a key.
func TestADraggedBodyMovesTheFocus(t *testing.T) {
	if !alone(t) {
		return
	}
	r := dragRig(t)
	long := ui.Screen{ID: "long", Title: "Long"}
	var ys []float64
	for i := range 20 {
		long.Body = append(long.Body, ui.Node{Kind: ui.KindItem, ID: fmt.Sprint("r", i), Title: fmt.Sprint("Row ", i), Actions: []ui.Action{{ID: "open", Label: "Open", Primary: true}}})
		ys = append(ys, float64(i*30))
	}
	r.push(long)
	r.laidOut(100, ys, 27)
	s := r.screen()
	r.drag("scroll", "start", 1, s, nil)
	r.drag("scroll", "move", 1, s, map[string]any{"offset": 30})
	if f := r.focus(); f != "r1" {
		t.Fatalf("30 px up: focus on %q, want r1", f)
	}
	r.drag("scroll", "end", 1, s, map[string]any{"offset": 90.5})
	if f := r.focus(); f != "r3" {
		t.Fatalf("flung on to 90.5: focus on %q, want r3", f)
	}
	if f := r.frame(); f.Scroll.Offset == nil || *f.Scroll.Offset != 90.5 {
		t.Fatalf("the frame's offset %v", f.Scroll.Offset)
	}
	r.drag("scroll", "move", 1, s, map[string]any{"offset": 0})
	if f := r.focus(); f != "r3" {
		t.Fatalf("a move after the end moved the focus to %q", f)
	}
	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyDown)); return nil })
	if f := r.frame(); f.Scroll.Offset != nil || r.focus() != "r4" {
		t.Fatalf("a key after the drag: offset %v, focus %q", f.Scroll.Offset, r.focus())
	}
}

// The renderer tells a drag from a tap, and a swipe to Back from the left
// edge, as the Shell does.
func TestRendererDragsAsTheShellTouches(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "paint", "src", "gesture.rs"))
	if err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]float64{"SLOP": touchSlop, "EDGE": touchEdge, "SWIPE": touchSwipe} {
		if want := fmt.Sprintf("pub const %s: f32 = %.1f;", name, v); !slices.Contains(strings.Split(string(raw), "\n"), want) {
			t.Errorf("paint/src/gesture.rs has no %q", want)
		}
	}
}
