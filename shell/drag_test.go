package shell

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/tools/prebuilt"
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

// Back on a page with the leave action (ui.ActionLeave: a browser's page
// opened from another, 14 §5) is that action, sent to the app, the page
// left on the stack for the app to take away or replace; a touch phone's
// frame offers no page under it to drag to. Before, Back took the page
// away.
func TestBackOnAPageThatLeavesThroughTheApp(t *testing.T) {
	if !alone(t) {
		return
	}
	r := dragRig(t)
	r.push(ui.Screen{ID: "page", Title: "Page", Actions: []ui.Action{{ID: "pages", Label: "Pages (2)"}, {ID: ui.ActionLeave, Label: "Close page", Hidden: true}},
		Body: []ui.Node{{Kind: ui.KindItem, ID: "x", Title: "Row", Actions: []ui.Action{{ID: "open", Label: "Open", Primary: true}}}}})
	if d := r.frame().Drag; d == nil || d.Back != nil {
		t.Fatalf("a page Back leaves through the app offers a page to drag to: %+v", d)
	}
	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyEsc)); return nil })
	r.action("x " + ui.ActionLeave)
	var top string
	_ = r.c.onLoop(func() error { top = r.a.top().S.ID; return nil })
	if top != "page" {
		t.Fatalf("after Back the app's top page is %q, want the page, left for the app", top)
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

// Album photos beside the one shown that are not decoded yet and have no
// thumbnail stored (Clear caches took them) are offered all the same, as
// their size alone, and with their pixels in a frame after their decode:
// a finger on the photo moves it however far the decoder has got. They
// were not offered, the renderer left the finger to the Shell's swipe,
// and a short slow drag turned the page (r132's device selftest, the
// case of a photo following the finger).
func TestDragOffersPhotosBesideBeingDecoded(t *testing.T) {
	if !alone(t) {
		return
	}
	r := dragRig(t)
	var srcs []string
	_ = r.c.onLoop(func() error {
		for _, it := range r.c.media.items {
			r.c.media.grant(r.a.M.ID, it)
			srcs = append(srcs, ui.MediaPrefix+it.ID)
		}
		storageCleanCaches(r.c.cfg.StateDir, nil)
		return nil
	})
	if len(srcs) != 3 {
		t.Fatalf("%d sample photos, want 3", len(srcs))
	}
	held := holdDecodes(r.c)
	t.Cleanup(held.let)
	r.push(ui.Screen{ID: "view:2", Title: "Photo · 2/3",
		Actions: []ui.Action{{ID: "prev", Label: "Previous", Key: "left"}, {ID: "next", Label: "Next", Key: "right"}},
		Body:    []ui.Node{{Kind: ui.KindImage, Src: srcs[1], Prev: srcs[0], Next: srcs[2], Rows: 14}}})
	d := r.frame().Drag
	if d == nil || d.Side == nil || d.Side.Prev == nil || d.Side.Next == nil {
		t.Fatalf("a photo between two being decoded, no thumbnail stored: %+v", d)
	}
	for _, f := range []*FrameImage{d.Side.Prev, d.Side.Next} {
		if f.W != 240 || f.H != 180 || f.RGB != "" || f.Surface != "" || f.Blur != nil {
			t.Fatalf("a photo beside being decoded: %+v; want its 240 × 180 alone", f)
		}
	}
	held.let()
	dev, _ := DeviceByID("bar-t9")
	until(t, r.c, "the photos beside in a frame after their decode", func() bool {
		d := r.c.Frame(dev).Drag
		return d != nil && d.Side != nil && d.Side.Prev != nil && d.Side.Prev.RGB != "" && d.Side.Next != nil && d.Side.Next.RGB != ""
	})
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
// edge, as the Shell does, lets a page dragged go through at the speed
// the Shell takes a flick home at, and flings a list as the Shell flings a
// web page (webscroll.go).
func TestRendererDragsAsTheShellTouches(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "paint", "src", "gesture.rs"))
	if err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]float64{"SLOP": touchSlop, "EDGE": touchEdge, "SWIPE": touchSwipe, "FLING": touchFling,
		"FLING_MIN": webFlingMin, "FLING_STOP": webFlingStop, "FLING_MAX": webFlingMax, "FRICTION_MS": float64(webFriction.Milliseconds())} {
		if want := fmt.Sprintf("pub const %s: f32 = %.1f;", name, v); !slices.Contains(strings.Split(string(raw), "\n"), want) {
			t.Errorf("paint/src/gesture.rs has no %q", want)
		}
	}
	for name, d := range map[string]time.Duration{"HORIZON": touchHorizon, "STILL": touchStill} {
		if want := fmt.Sprintf("const %s: Duration = Duration::from_millis(%d);", name, d.Milliseconds()); !slices.Contains(strings.Split(string(raw), "\n"), want) {
			t.Errorf("paint/src/gesture.rs has no %q", want)
		}
	}
}

// photoSteps is the selftest's runner on phone-paint as built here (make
// paint), on a touch phone, with an app in front that the test plays,
// showing the album's three photos one at a time as the Gallery does: the
// ones beside named, ← and → putting them in; acts has the actions it
// got. No photo has a thumbnail stored (Clear caches took them) and the
// decodes wait for the test to end (holdDecodes): a busy phone's photos
// beside, not decoded yet when a finger comes down.
func photoSteps(t *testing.T) (step func(cmd, arg string), acts <-chan string) {
	t.Helper()
	paint := prebuilt.Paint(t)
	root := t.TempDir()
	dir := filepath.Join(root, "apps", "test.photos")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"id":"test.photos","name":"Photos","exec":"none"}`), 0o644)
	run, err := os.MkdirTemp("", "photos-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	c, err := New(Config{W: 40, H: 24, AppsDir: filepath.Join(root, "apps"), RunDir: run, StateDir: filepath.Join(root, "state"), Log: testLog(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	var ids []string
	for _, it := range c.media.items {
		c.media.grant("test.photos", it)
		ids = append(ids, it.ID)
	}
	storageCleanCaches(c.cfg.StateDir, nil)
	t.Cleanup(holdDecodes(c).let)
	sleep := exec.Command("sleep", "60")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sleep.Process.Kill(); _ = sleep.Wait() })
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	app, shell := os.NewFile(uintptr(fds[0]), "app"), os.NewFile(uintptr(fds[1]), "shell")
	t.Cleanup(func() { app.Close() })
	c.Adopt([]Inherited{{ID: "test.photos", Pid: sleep.Process.Pid, File: shell, Major: ui.ProtoMajor}})
	c.setForeground(c.appByID("test.photos"))
	page := func(i int) *ui.Screen {
		k := len(ids)
		src := func(j int) string { return ui.MediaPrefix + ids[(j+k)%k] }
		return &ui.Screen{ID: "view:" + ids[i], Title: fmt.Sprintf("Photo · %d/%d", i+1, k), Layout: ui.LayoutCenter,
			Actions: []ui.Action{{ID: "prev", Label: "Previous", Key: "left"}, {ID: "next", Label: "Next", Key: "right"}},
			Body:    []ui.Node{{Kind: ui.KindImage, Src: src(i), Prev: src(i - 1), Next: src(i + 1), Rows: 14}}}
	}
	send := func(m ui.Msg) {
		b, _ := json.Marshal(m)
		_, _ = app.Write(append(b, '\n'))
	}
	got := make(chan string, 16)
	go func() {
		rd := bufio.NewReader(app)
		at := 0
		for {
			line, err := rd.ReadBytes('\n')
			if err != nil {
				return
			}
			var m ui.Msg
			_ = json.Unmarshal(line, &m)
			switch m.T {
			case ui.MsgPing:
				send(ui.Msg{T: ui.MsgPong, Value: m.Value})
			case ui.MsgAction:
				got <- m.Action
				at = (at + map[string]int{"prev": len(ids) - 1, "next": 1}[m.Action]) % len(ids)
				send(ui.Msg{T: ui.MsgReplace, Screen: page(at)})
			}
		}
	}()
	dev, _ := DeviceByID("bar-t9")
	g, err := StartGUI(c, paint, dev, "--headless", "--snap-dir", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	r := &Runner{C: c, GUI: g, Out: io.Discard, Scale: 1}
	step = func(cmd, arg string) {
		t.Helper()
		if err := r.step(cmd, arg); err != nil {
			t.Fatalf("%s %s: %v", cmd, arg, err)
		}
	}
	c.SetTouchSKU(true)
	send(ui.Msg{T: ui.MsgPush, Screen: page(0)})
	step("at", "test.photos/view:"+ids[0])
	return step, got
}

// The selftest's case of a photo following the finger, on phone-paint, the
// photos beside not decoded yet and with no thumbnail stored, as after
// Clear caches on a busy phone: the renderer follows the finger all the same.
// A slow drag past half goes on to the next photo once, a short slow one
// springs back, a quick short one goes on and a slow one to the right
// goes back. The renderer was offered no photo beside and left the finger
// to the Shell, whose swipe turned the page for the short drag too
// (r132's device selftest).
func TestTouchPhotoDragsOnPhonePaintWhileDecoding(t *testing.T) {
	if !alone(t) {
		return
	}
	step, acts := photoSteps(t)
	took := func(want string) {
		t.Helper()
		var got []string
		for more := true; more; {
			select {
			case a := <-acts:
				got = append(got, a)
			default:
				more = false
			}
		}
		if strings.Join(got, " ") != want {
			t.Fatalf("the app got %q, want %q", got, want)
		}
	}
	step("touch", "swipe 85% 50% 10% 50% 1500")
	step("wait-re", "· 2/3")
	took("next")
	step("touch", "swipe 60% 50% 45% 50% 1500")
	step("sleep", "500")
	step("wait-re", "· 2/3")
	took("")
	step("touch", "swipe 70% 50% 35% 50% 0")
	step("wait-re", "· 3/3")
	took("next")
	step("touch", "swipe 15% 50% 90% 50% 1500")
	step("wait-re", "· 2/3")
	took("prev")
}
