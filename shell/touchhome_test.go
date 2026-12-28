package shell

import (
	"encoding/json"
	"io"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

// homeRig is a touchRig on a phone whose SKU has a touchscreen, the
// renderer's frame 240x320 (a 480x640 panel at scale 2), past the boot,
// the app's detail page over its list.
func homeRig(t *testing.T) *touchRig {
	r := newTouchRig(t, "touch")
	r.do(func() {
		r.c.booted = time.Now().Add(-bootDuration)
		r.c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
		r.c.SetTouchSKU(true)
	})
	r.push(homeDetail)
	return r
}

var homeDetail = ui.Screen{ID: "detail", Title: "Detail", Body: []ui.Node{{Kind: ui.KindText, Text: "Words"}}}

// homeSoft is a finger on the soft keys' bar, the bottom 20 px of the frame.
var homeSoft = TouchHit{Area: "soft", Soft: 1}

// upAt is sayAt of a finger in the middle across (x 120) at height y.
func (r *touchRig) upAt(phase string, y, ms float64, hit *TouchHit) {
	r.t.Helper()
	r.sayAt(phase, 120, y, hit, ms)
}

// sayHit is sayAt of a hit as the renderer writes it: a TouchHit, or its
// fields as JSON (homeInset).
func (r *touchRig) sayHit(phase string, x, y float64, hit any, ms float64) {
	r.t.Helper()
	m := map[string]any{"t": "touch", "phase": phase, "x": x, "y": y, "ms": ms}
	if hit != nil {
		m["hit"] = hit
	}
	b, _ := json.Marshal(m)
	if _, err := r.out.Write(append(b, '\n')); err != nil {
		r.t.Fatal(err)
	}
}

// swipeUp: a finger down on hit (sayHit's) at y0 and dragged up to y1,
// 6 px every gap ms by the touchscreen's clock, let go there.
func (r *touchRig) swipeUp(hit any, y0, y1, gap float64) {
	r.t.Helper()
	ms := 0.0
	r.sayHit("down", 120, y0, hit, ms)
	for y := y0; y > y1; {
		y, ms = math.Max(y1, y-6), ms+gap
		r.upAt("move", y, ms, nil)
	}
	r.upAt("up", y1, ms, nil)
	r.idle()
}

// atHome: the standby screen shows, no app in front and nothing over it.
func (r *touchRig) atHome() bool {
	var on bool
	r.do(func() { on = r.c.fg == nil && len(r.c.overlays) == 0 && r.c.sys.top().S.ID == "sys.idle" })
	return on
}

// inFront: the app is in front, its detail page on top, and nothing over
// it; what: the step, for the failure.
func (r *touchRig) inFront(what string) {
	r.t.Helper()
	var fg *App
	var on string
	r.do(func() { fg, on = r.c.fg, title(r.a) })
	if fg != r.a || on != "Detail" {
		r.t.Fatalf("%s: the app in front %v, on %q", what, fg != nil && fg == r.a, on)
	}
}

// reopen brings the app back to the front from the main menu, as its
// tile does.
func (r *touchRig) reopen() {
	r.t.Helper()
	r.do(func() {
		r.c.GoHome()
		r.c.openSystem("sys.menu")
		r.c.systemAction(r.c.sys.top(), &ui.Node{ID: "app:" + r.a.M.ID}, ui.Action{ID: "open"})
	})
	until(r.t, r.c, "the app in front again", func() bool { return r.c.fg == r.a })
	r.drawn()
}

// kept: the app went to the background as the end key sends it, not
// ended, its pages as they were.
func (r *touchRig) kept(what string) {
	r.t.Helper()
	var pages int
	var ending bool
	r.do(func() { pages, ending = len(r.a.stack), r.a.ending || r.a.killed || !r.a.running })
	if pages != 2 || ending {
		r.t.Fatalf("%s: the app has %d pages, ending %v: not kept in the background", what, pages, ending)
	}
}

// On a phone whose SKU has a touchscreen a swipe up from the bottom edge
// goes home, as Android's gesture navigation does (the owner's finding on
// image 019 on the 6T): from within 20 px of the bottom (the soft keys'
// bar), 48 px up however slowly, or flung up 24 px or more at 250 px/s or
// faster. The app in front goes to the background as the end key sends
// it, not ended, its pages kept, and the standby screen comes in as a pop;
// opened again it is where it was. A swipe up that starts above the bar
// is the page's (a drag of its body); one too short, or short and slow,
// does nothing, nor does the locked keypad's. Without a touchscreen in its
// SKU the phone has the end key: its swipe from the soft keys does
// nothing (as TestTouchDragMovesTheFocus).
func TestTouchSwipeUpFromTheBottomEdgeGoesHome(t *testing.T) {
	if !alone(t) {
		return
	}
	r := homeRig(t)
	r.swipeUp(homeSoft, 310, 290, 8)
	r.inFront("20 px up from the bottom edge, fast")
	r.swipeUp(homeSoft, 310, 276, 40)
	r.inFront("34 px up from the bottom edge at 150 px/s")
	r.swipeUp(TouchHit{Area: "body", Screen: r.screen()}, 290, 200, 8)
	r.inFront("90 px up from 30 px above the bottom edge, on the page")

	before := r.place()
	r.swipeUp(homeSoft, 310, 280, 8)
	if !r.atHome() {
		t.Fatal("a flick of 30 px up from the bottom edge at 750 px/s did not go home")
	}
	r.kept("flicked home")
	if tr := transitionFor(before, r.place()); tr != transPop {
		t.Errorf("the standby screen came in as %q, not a pop", tr)
	}
	r.noAction()
	r.reopen()
	r.inFront("opened again")

	r.swipeUp(homeSoft, 314, 250, 40)
	if !r.atHome() {
		t.Fatal("64 px up from the bottom edge at 150 px/s did not go home")
	}
	r.kept("dragged home slowly")
	r.swipeUp(homeSoft, 310, 250, 8)
	if !r.atHome() {
		t.Fatal("a swipe up on the standby screen left it")
	}

	r.reopen()
	r.do(func() { r.c.keylock = true })
	r.swipeUp(homeSoft, 310, 250, 8)
	r.do(func() { r.c.keylock = false })
	r.inFront("on the locked keypad")

	r.do(func() { r.c.SetTouchSKU(false) })
	r.swipeUp(homeSoft, 310, 250, 8)
	r.inFront("a keyboard phone's swipe up from the soft keys")
}

// The swipe home goes past what covers the page, as the end key does: a
// menu over it closes and the app goes to the background; the viewfinder,
// which covers the soft keys, is cancelled and so too. A call ringing in,
// an alarm and an alert keep the screen (the end key's own: it declines,
// snoozes). In a call the swipe goes home and the call goes on, where the
// end key would hang it up: no key is pressed.
func TestTouchSwipeHomeOverMenusAndInACall(t *testing.T) {
	if !alone(t) {
		return
	}
	r := homeRig(t)
	r.do(func() { r.c.pushOverlay(&menuOverlay{title: "Options", entries: []menuEntry{{label: "Copy"}}}) })
	r.swipeUp(homeSoft, 310, 250, 8)
	if !r.atHome() {
		t.Fatal("the swipe up under a menu did not close it and go home")
	}
	r.kept("home from under a menu")

	r.reopen()
	cancelled := make(chan bool, 1)
	r.do(func() {
		r.c.pushOverlay(&captureOverlay{app: r.a, shoot: func() {}, cancel: func() { cancelled <- true }})
	})
	r.swipeUp(TouchHit{Area: "overlay", Kind: "capture"}, 310, 250, 8)
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the viewfinder stayed")
	}
	if !r.atHome() {
		t.Fatal("the swipe up on the viewfinder did not go home")
	}

	r.reopen()
	r.do(func() {
		r.c.overlays = append(r.c.overlays, &incomingOverlay{app: r.a, n: ui.Notification{ID: "ring:1", Kind: "call", Title: "Zhang San"}, at: time.Now()})
	})
	r.swipeUp(TouchHit{Area: "overlay", Kind: "incoming"}, 310, 250, 8)
	var ringing bool
	r.do(func() {
		_, ringing = r.c.topOverlay().(*incomingOverlay)
		r.c.overlays = nil
	})
	if !ringing {
		t.Fatal("the swipe up took the call ringing in away")
	}
	r.inFront("a call ringing in")

	r.inCall()
	r.swipeUp(homeSoft, 310, 250, 8)
	var call ui.TelCall
	var ending int
	r.do(func() { call, ending = r.c.cells["1"], len(r.c.endingCells) })
	if !r.atHome() {
		t.Fatal("the swipe up in a call did not go home")
	}
	if call.State != "active" || ending != 0 {
		t.Fatalf("the call went home %q, %d being hung up", call.State, ending)
	}
	r.do(func() { r.c.cells = nil })
}

// Dragged up from the bottom edge and held there, the finger opens the
// task switcher, as Android's recent apps open, the app going to the
// background as F3 sends it; let go after, it does nothing more. Held
// short of 48 px up it does nothing; moving on all the while it is no
// hold, and let go it goes home.
func TestTouchSwipeUpAndHoldOpensTheTaskSwitcher(t *testing.T) {
	if !alone(t) {
		return
	}
	r := homeRig(t)
	onTasks := func() bool { return r.c.fg == nil && r.c.sys.top().S.ID == "sys.tasks" }
	tasks := func() bool {
		var on bool
		r.do(func() { on = onTasks() })
		return on
	}
	ms := func(from time.Time) float64 { return float64(time.Since(from).Milliseconds()) }

	down := time.Now()
	r.upAt("down", 310, 0, &homeSoft)
	r.upAt("move", 296, 10, nil)
	r.upAt("move", 290, 20, nil)
	r.idle()
	time.Sleep(600 * time.Millisecond)
	if tasks() {
		t.Fatal("held 20 px up from the bottom edge, the task switcher opened")
	}
	r.upAt("up", 290, ms(down), nil)
	r.idle()
	r.inFront("held short and let go")

	down = time.Now()
	r.upAt("down", 310, 0, &homeSoft)
	for i, y := range []float64{300, 286, 272, 258, 250} {
		r.upAt("move", y, float64(8*(i+1)), nil)
	}
	until(t, r.c, "the task switcher, held 60 px up", onTasks)
	r.kept("held up from the bottom edge")
	r.upAt("up", 250, ms(down), nil)
	r.idle()
	if !tasks() {
		t.Fatal("let go after the hold, the task switcher went")
	}

	r.reopen()
	down = time.Now()
	r.upAt("down", 310, 0, &homeSoft)
	r.upAt("move", 280, 10, nil)
	r.upAt("move", 250, 20, nil)
	for _, y := range []float64{235, 220, 205, 190} {
		time.Sleep(100 * time.Millisecond)
		r.upAt("move", y, ms(down), nil)
	}
	r.idle()
	if tasks() {
		t.Fatal("moving on all the while, the task switcher opened")
	}
	r.upAt("up", 190, ms(down), nil)
	r.idle()
	if !r.atHome() {
		t.Fatal("moved up 120 px and let go, it did not go home")
	}
}

// The frame after the swipe home tells the renderer so: a pop with home,
// which phone-paint draws as the page shrinking away towards the bottom
// middle (paint/src/motion.rs's home_to) over the standby screen; the end
// key's pop says nothing of it, and slides.
func TestTheFrameAfterTheSwipeHomeSaysHome(t *testing.T) {
	c := loopCore(t, t.TempDir())
	w := &sentLines{}
	dev, _ := DeviceByID("bar-t9")
	g := &GUI{c: c, dev: dev, in: w, enc: json.NewEncoder(w), info: RendererInfo{Features: []string{"touch"}},
		sent: map[string]string{}, ready: make(chan guiMsg, 1), acks: make(chan guiMsg, 4), done: make(chan struct{})}
	outR, out := io.Pipe()
	go g.read(outR, c.frameVersions())
	t.Cleanup(func() {
		_ = out.Close()
		<-g.done
	})
	a := &App{M: &Manifest{ID: "com.example.notes", Name: "Notes"}, running: true, ready: true, started: time.Now().Add(-time.Minute),
		stack: []*View{newView(ui.Screen{ID: "main", Title: "Notes", Body: []ui.Node{{ID: "n", Kind: ui.KindText, Text: "Shopping"}}})}}
	push := func(do func()) int {
		var n int
		_ = c.onLoop(func() error {
			do()
			n = w.count()
			c.Render()
			return g.Push()
		})
		return n
	}
	// popped is the transition of the frame sent from line n on that has
	// one.
	popped := func(n int) map[string]any {
		t.Helper()
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, l := range w.lines[n:] {
			var m map[string]any
			if json.Unmarshal([]byte(l), &m) == nil && m["transition"] != nil {
				tr, _ := m["transition"].(map[string]any)
				return tr
			}
		}
		t.Fatalf("no frame with a transition: %q", w.lines[n:])
		return nil
	}
	_ = c.onLoop(func() error {
		c.gui = g
		c.booted = time.Now().Add(-bootDuration)
		c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
		c.SetTouchSKU(true)
		return nil
	})
	t.Cleanup(func() { _ = c.onLoop(func() error { c.gui = nil; return nil }) })
	push(c.GoHome)
	push(func() { c.fg = a })
	n := 0
	_ = c.onLoop(func() error { n = w.count(); return nil })
	say(t, out, map[string]any{"t": "touch", "phase": "down", "x": 120, "y": 310, "ms": 0, "hit": map[string]any{"area": "soft", "soft": 1}})
	for i, y := range []float64{290, 270, 250} {
		say(t, out, map[string]any{"t": "touch", "phase": "move", "x": 120, "y": y, "ms": 10 * (i + 1)})
	}
	say(t, out, map[string]any{"t": "touch", "phase": "up", "x": 120, "y": 250, "ms": 30})
	until(t, c, "home", func() bool { return c.fg == nil })
	push(func() {})
	if tr := popped(n); tr["kind"] != transPop || tr["home"] != true {
		t.Fatalf("the frame after the swipe home: %v, want a pop with home", tr)
	}
	push(func() { c.fg = a })
	if tr := popped(push(func() { c.Key(Named(KeyF4)) })); tr["kind"] != transPop || tr["home"] != nil {
		t.Fatalf("the frame after the end key: %v, want a pop without home", tr)
	}
}

// The selftest's swipes up from the bottom edge on phone-paint, on a
// touch phone: the renderer leaves a drag up from the soft keys to the
// Shell, which takes only a long one from that edge home; the app's
// process is the same after, and its page is there when it is opened
// again from the main menu.
func TestTouchSwipeHomeStepsOnPhonePaint(t *testing.T) {
	if !alone(t) {
		return
	}
	page := ui.Screen{ID: "page", Title: "Page", Body: []ui.Node{{Kind: ui.KindItem, ID: "x", Title: "Row"}}}
	_, step, _ := appSteps(t, page, prebuilt.Paint(t), "--headless", "--snap-dir", t.TempDir())
	step("sku-touch", "on")
	step("app-pid", "test.form save")
	step("touch", "swipe 50% -6 50% -22 300")
	step("at", "test.form/page")
	step("touch", "swipe 50% -30 50% -130 300")
	step("at", "test.form/page")
	step("touch", "swipe 50% -6 50% -106 300")
	step("at", "sys.idle")
	step("app-pid", "test.form same")
	step("touch", "tap 50% -6")
	step("at", "sys.menu")
	step("key", "enter")
	step("at", "test.form/page")
}

// homeTrack is a page whose row binds ← and → (a player's previous and
// next song).
var homeTrack = ui.Screen{ID: "track", Title: "Track", Body: []ui.Node{{Kind: ui.KindItem, ID: "p", Title: "Song",
	Actions: []ui.Action{{ID: "open", Label: "Open", Primary: true}, {ID: "prev", Label: "Previous", Key: "left"}, {ID: "next", Label: "Next", Key: "right"}}}}}

// recentApp is an app running in the background on its page s, as the
// task switcher lists it.
func recentApp(id string, s ui.Screen) *App {
	return &App{M: &Manifest{ID: id, Name: s.Title}, running: true, ready: true, started: time.Now().Add(-time.Minute), stack: []*View{newView(s)}}
}

// swipeFrom: a finger down on the soft keys' bar at x0, 10 px above the
// bottom, and dragged to (x1, y1) in steps of 6 px or less, one every gap
// ms by the touchscreen's clock, let go there.
func (r *touchRig) swipeFrom(x0, x1, y1, gap float64) {
	r.t.Helper()
	n := math.Ceil(math.Hypot(x1-x0, y1-310) / 6)
	r.sayAt("down", x0, 310, &homeSoft, 0)
	for i := 1.0; i <= n; i++ {
		r.sayAt("move", x0+(x1-x0)*i/n, 310+(y1-310)*i/n, nil, i*gap)
	}
	r.sayAt("up", x1, y1, nil, n*gap)
	r.idle()
}

// inFrontOf: a is in front (nil: a system page) and the rig's app is
// kept in the background or in front as the end key leaves it, its three
// pages as they were.
func (r *touchRig) inFrontOf(a *App, what string) {
	r.t.Helper()
	var fg *App
	var on string
	var pages int
	var ending bool
	r.do(func() {
		fg, on, pages, ending = r.c.fg, title(r.a), len(r.a.stack), r.a.ending || r.a.killed || !r.a.running
	})
	name := func(a *App) string {
		if a == nil {
			return "no app"
		}
		return a.M.ID
	}
	if fg != a || on != "Track" || pages != 3 || ending {
		r.t.Fatalf("%s: %s in front, want %s; the app on %q, %d pages, ending %v", what, name(fg), name(a), on, pages, ending)
	}
}

// On a phone whose SKU has a touchscreen a swipe along the bottom edge
// switches apps, as Android's gesture navigation does: from within 20 px
// of the bottom (the soft keys' bar), 48 px sideways however slowly, or
// flung 24 px or more at 250 px/s or faster, to the right the app before
// in the recent apps comes forward as the task switcher brings it (the
// app in front going to the background as the end key sends it, not
// ended, its pages kept), sliding in from the left; to the left the one
// after it comes back, from the right. A swipe too short, or short and
// slow, does nothing, nor does one with no app that way, on the locked
// keypad or on a keypad-only SKU (which has the task switcher's key); one
// starting above the bar is the page's (←), and one mostly up from the
// bar goes home.
func TestTouchSwipeAlongTheBottomEdgeSwitchesApps(t *testing.T) {
	if !alone(t) {
		return
	}
	r := homeRig(t)
	r.push(homeTrack)
	other := recentApp("test.other", ui.Screen{ID: "notes", Title: "Notes"})
	r.do(func() { r.c.mru = append(r.c.mru, other) })

	r.swipeFrom(100, 120, 310, 8)
	r.inFrontOf(r.a, "20 px to the right along the bottom edge, fast")
	r.swipeFrom(100, 134, 310, 40)
	r.inFrontOf(r.a, "34 px to the right along the bottom edge at 150 px/s")
	r.sayAt("down", 60, 290, &TouchHit{Area: "body", Screen: r.screen(), Node: ip(0), Tile: ip(0)}, 0)
	for i, x := range []float64{72, 96, 120, 144, 160} {
		r.sayAt("move", x, 290, nil, float64(8*(i+1)))
	}
	r.sayAt("up", 160, 290, nil, 40)
	r.action("p prev")
	r.inFrontOf(r.a, "100 px to the right from 30 px above the bottom edge, on the page")
	r.swipeFrom(180, 100, 310, 8)
	r.inFrontOf(r.a, "80 px to the left with no app after it")

	before := r.place()
	r.swipeFrom(100, 130, 310, 8)
	r.inFrontOf(other, "a flick of 30 px to the right along the bottom edge at 750 px/s")
	if tr := transitionFor(before, r.place()); tr != transPop {
		t.Errorf("the app before came in as %q, not a pop", tr)
	}
	r.noAction()
	before = r.place()
	r.swipeFrom(150, 86, 310, 40)
	r.inFrontOf(r.a, "64 px to the left along the bottom edge at 150 px/s")
	if tr := transitionFor(before, r.place()); tr != transPush {
		t.Errorf("the app after came back as %q, not a push", tr)
	}
	r.swipeFrom(100, 130, 310, 8)
	r.inFrontOf(other, "to the right again")
	r.swipeFrom(130, 100, 310, 8)
	r.inFrontOf(r.a, "and back")

	r.do(func() { r.c.keylock = true })
	r.swipeFrom(100, 180, 310, 8)
	r.do(func() { r.c.keylock = false })
	r.inFrontOf(r.a, "on the locked keypad")

	r.swipeFrom(100, 130, 250, 8)
	if !r.atHome() {
		t.Fatal("30 px to the right and 60 px up from the bottom edge did not go home")
	}
	r.reopen()
	r.do(func() { r.c.SetTouchSKU(false) })
	r.swipeFrom(100, 180, 310, 8)
	r.inFrontOf(r.a, "a keyboard phone's swipe along the soft keys")
}

// Swipes along the bottom edge in a row go on through the recent apps in
// the order the first found them, as Android's quick switch does: to the
// right twice, the app before the one before; to the left back again,
// one at a time. A key between them, and the app in front is the most
// recent again. From the standby screen the most recent app is the one
// before it, and to the left after it the standby screen comes back. A
// menu over the page closes; a call ringing in keeps the screen.
func TestTouchSwipesAlongTheBottomEdgeGoThroughTheRecentApps(t *testing.T) {
	if !alone(t) {
		return
	}
	r := homeRig(t)
	r.push(homeTrack)
	other := recentApp("test.other", ui.Screen{ID: "notes", Title: "Notes"})
	third := recentApp("test.third", ui.Screen{ID: "clock", Title: "Clock"})
	r.do(func() { r.c.mru = append(r.c.mru, other, third) })

	r.swipeFrom(100, 160, 310, 8)
	r.inFrontOf(other, "to the right")
	r.swipeFrom(100, 120, 310, 8)
	r.inFrontOf(other, "20 px to the right after it")
	r.swipeFrom(100, 160, 310, 8)
	r.inFrontOf(third, "to the right again: the app before the one before")
	r.swipeFrom(100, 160, 310, 8)
	r.inFrontOf(third, "to the right with no app before it")
	r.swipeFrom(160, 100, 310, 8)
	r.inFrontOf(other, "to the left")
	r.swipeFrom(160, 100, 310, 8)
	r.inFrontOf(r.a, "to the left again")

	r.swipeFrom(100, 160, 310, 8)
	r.inFrontOf(other, "to the right once more")
	r.do(func() { r.c.Key(Named(KeyDown)) })
	r.swipeFrom(100, 160, 310, 8)
	r.inFrontOf(r.a, "to the right after a key")

	r.do(r.c.GoHome)
	r.swipeFrom(100, 160, 310, 8)
	r.inFrontOf(r.a, "to the right on the standby screen")
	r.swipeFrom(160, 100, 310, 8)
	if !r.atHome() {
		t.Fatal("to the left after it, the standby screen did not come back")
	}

	r.reopen()
	r.do(func() { r.c.pushOverlay(&menuOverlay{title: "Options", entries: []menuEntry{{label: "Copy"}}}) })
	r.swipeFrom(100, 160, 310, 8)
	var overlays int
	r.do(func() { overlays = len(r.c.overlays) })
	if overlays != 0 {
		t.Fatalf("%d overlays after the swipe from under a menu", overlays)
	}
	r.inFrontOf(other, "to the right from under a menu")

	r.do(func() {
		r.c.overlays = append(r.c.overlays, &incomingOverlay{app: r.a, n: ui.Notification{ID: "ring:1", Kind: "call", Title: "Zhang San"}, at: time.Now()})
	})
	r.swipeFrom(100, 160, 310, 8)
	var ringing bool
	r.do(func() {
		_, ringing = r.c.topOverlay().(*incomingOverlay)
		r.c.overlays = nil
	})
	if !ringing {
		t.Fatal("the swipe along the bottom edge took the call ringing in away")
	}
	r.inFrontOf(other, "a call ringing in")
}

// The order the swipes along the bottom edge go through lapses
// appSwitchHold after the last switch: a swipe to the right then brings
// the app before the one in front as the recent apps are now.
func TestTouchSwitchOrderLapses(t *testing.T) {
	if !alone(t) {
		return
	}
	r := homeRig(t)
	r.push(homeTrack)
	other := recentApp("test.other", ui.Screen{ID: "notes", Title: "Notes"})
	third := recentApp("test.third", ui.Screen{ID: "clock", Title: "Clock"})
	r.do(func() { r.c.mru = append(r.c.mru, other, third) })
	r.swipeFrom(100, 160, 310, 8)
	r.inFrontOf(other, "to the right")
	var until time.Time
	r.do(func() { until = r.c.switching.until })
	if d := time.Until(until); d <= appSwitchHold-time.Second || d > appSwitchHold+time.Second {
		t.Fatalf("the order holds %v more", d)
	}
	r.do(func() { r.c.switching.until = time.Now() })
	r.swipeFrom(100, 160, 310, 8)
	r.inFrontOf(r.a, "to the right after the order lapsed")
}

// The selftest's swipes along the bottom edge on phone-paint, on a touch
// phone: the renderer leaves a drag sideways from the soft keys to the
// Shell, which takes a short slow one for nothing, one far enough to the
// right to the app before in the recent apps and one to the left back
// again, the app's process the same.
func TestTouchSwipeAlongTheBottomEdgeStepsOnPhonePaint(t *testing.T) {
	if !alone(t) {
		return
	}
	page := ui.Screen{ID: "page", Title: "Page", Body: []ui.Node{{Kind: ui.KindItem, ID: "x", Title: "Row"}}}
	r, step, _ := appSteps(t, page, prebuilt.Paint(t), "--headless", "--snap-dir", t.TempDir())
	r.C.mru = append(r.C.mru, recentApp("test.other", ui.Screen{ID: "notes", Title: "Notes"}))
	step("sku-touch", "on")
	step("app-pid", "test.form save")
	step("touch", "swipe 40% -6 42% -6 300")
	step("at", "test.form/page")
	step("touch", "swipe 30% -6 80% -6 300")
	step("at", "test.other/notes")
	step("touch", "swipe 80% -6 30% -6 300")
	step("at", "test.form/page")
	step("app-pid", "test.form same")
}

// The touch step's swipe-hold is a swipe, its points and moves a swipe's,
// held still where it went before it lifts. The touchscreen step makes
// none: the emulator's harness (yocto/qemu-buttons.py) makes taps, long
// presses and swipes, and fails the run on a request it cannot read.
func TestTouchSwipeHoldGesture(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
	r := &Runner{C: c, Out: io.Discard}
	g, err := r.gestureOf("swipe-hold 50% -6 50% -106")
	if err != nil {
		t.Fatal(err)
	}
	swipe, _ := r.gestureOf("swipe 50% -6 50% -106")
	if g.kind != "swipe-hold" || !slices.Equal(g.pts, swipe.pts) || g.ms != swipe.ms {
		t.Fatalf("swipe-hold: %+v; the swipe: %+v", g, swipe)
	}
	moves, early := r.swipeMoves(g)
	want, wantEarly := r.swipeMoves(swipe)
	if len(moves) != swipeSteps || !slices.Equal(moves, want) || early != wantEarly {
		t.Fatalf("swipe-hold's moves %v, %d with the down; the swipe's %v, %d", moves, early, want, wantEarly)
	}
	for _, bad := range []string{"swipe-hold 1 2 3", "swipe-hold row Row", "swipe-hold 1 2 3 4 -5"} {
		if _, err := r.gestureOf(bad); err == nil {
			t.Errorf("touch %s: no error", bad)
		}
	}
	if err := r.touchscreen("swipe-hold 50% -6 50% -106 300"); err == nil || !strings.Contains(err.Error(), "the touch step's only") {
		t.Fatalf("touchscreen swipe-hold: %v", err)
	}
	if r.touches != 0 {
		t.Fatal("the touchscreen step asked the harness for a swipe-hold")
	}
}

// The selftest's swipe up and hold from the bottom edge on phone-paint, on
// a touch phone (touch swipe-hold): held 20 px up and let go it does
// nothing; held 100 px up it opens the task switcher, the app going to
// the background as F3 sends it, and the lift after leaves it there; the
// app, its process the same, is switched to on its page. The same swipe
// let go without the hold goes home (TestTouchSwipeHomeStepsOnPhonePaint).
func TestTouchSwipeHoldStepsOnPhonePaint(t *testing.T) {
	if !alone(t) {
		return
	}
	page := ui.Screen{ID: "page", Title: "Page", Body: []ui.Node{{Kind: ui.KindItem, ID: "x", Title: "Row"}}}
	r, step, _ := appSteps(t, page, prebuilt.Paint(t), "--headless", "--snap-dir", t.TempDir())
	c := r.C
	step("sku-touch", "on")
	step("app-pid", "test.form save")
	step("touch", "swipe-hold 50% -6 50% -26 300")
	step("at", "test.form/page")
	if len(c.overlays) > 0 {
		t.Fatalf("held 20 px up from the bottom edge: %T over the page", c.topOverlay())
	}
	step("touch", "swipe-hold 50% -6 50% -106 300")
	step("at", "sys.tasks")
	if v := c.current().top(); v.focus != "app:test.form" || c.fg != nil || len(c.overlays) > 0 {
		t.Fatalf("let go after the hold: the task switcher's focus on %q, an app in front %v, %d overlays", v.focus, c.fg != nil, len(c.overlays))
	}
	step("app-pid", "test.form same")
	step("key", "enter")
	step("at", "test.form/page")
}

// fajitaBottom is the bottom edge of the OnePlus 6T's frame, in logical
// pixels: the 2180 panel rows between its dark ones at scale 4.5.
const fajitaBottom = 2180 / 4.5

// fajitaRig is homeRig on the 6T's frame, 240 by 484.4 logical pixels.
func fajitaRig(t *testing.T) *touchRig {
	r := homeRig(t)
	r.do(func() { r.c.screenDev = Device{Width: 1080, Height: 2180, Scale: 4.5} })
	return r
}

// homeInset is the hit phone-paint says of a finger that came down on the
// dark rows under a whole phone's frame (the 6T's): on the frame's bottom
// edge, on soft key n drawn above it, inset.
func homeInset(n int) map[string]any { return map[string]any{"area": "soft", "soft": n, "inset": true} }

// On the OnePlus 6T a thumb's swipe up from the bottom of the glass comes
// down on the dark rows under the frame (its SKU's inset: 80 panel rows,
// 5 mm), which phone-paint puts on the frame's bottom edge, inset
// (paint/src/touch.rs); before, it left such a finger alone, and the
// owner's swipe home on image 019b did nothing. From there a swipe up goes
// home, the app kept, as from the soft keys' bar, and the log says where
// it started; too short, it does nothing; held, it opens the task
// switcher. A tap or a long press there touches nothing the finger never
// touched: no soft key, no Options, and in a call no Hang up under the
// middle one, which a tap on the bar itself still is.
func TestTouchFromThe6TsDarkRows(t *testing.T) {
	if !alone(t) {
		return
	}
	r := fajitaRig(t)
	logs := &logBuf{}
	var long time.Duration
	r.do(func() {
		r.c.log.SetOutput(io.MultiWriter(r.c.log.Writer(), logs))
		long = r.c.touchLong()
	})
	bare := func(what string) {
		t.Helper()
		var n int
		r.do(func() { n = len(r.c.overlays) })
		if n > 0 {
			t.Fatalf("%s: %d overlays over the page", what, n)
		}
		r.inFront(what)
	}
	for i, x := range []float64{20, 120, 220} {
		r.sayHit("down", x, fajitaBottom, homeInset(i), 0)
		r.sayHit("up", x, fajitaBottom, nil, 90)
		r.noAction()
		bare("a tap on the dark rows under soft key " + []string{"left", "middle", "right"}[i])
	}
	down := time.Now()
	r.sayHit("down", 20, fajitaBottom, homeInset(0), 0)
	r.idle()
	time.Sleep(long + 200*time.Millisecond)
	r.sayHit("up", 20, fajitaBottom, nil, float64(time.Since(down).Milliseconds()))
	r.noAction()
	bare("held on the dark rows under the left soft key")
	if n := logs.count("from the dark rows at the soft: nothing (off the frame)"); n != 4 {
		t.Errorf("%d of the 4 touches on the dark rows logged as such", n)
	}

	r.swipeUp(homeInset(1), fajitaBottom, fajitaBottom-20, 8)
	bare("20 px up from the dark rows, fast")
	before := r.place()
	r.swipeUp(homeInset(1), fajitaBottom, fajitaBottom-60, 8)
	if !r.atHome() {
		t.Fatal("60 px up from the dark rows did not go home")
	}
	r.kept("swiped home from the dark rows")
	if tr := transitionFor(before, r.place()); tr != transPop {
		t.Errorf("the standby screen came in as %q, not a pop", tr)
	}
	if logs.count("from the dark rows at the soft: home, ") != 1 {
		t.Error("the swipe home from the dark rows is not logged as from there")
	}

	r.reopen()
	down = time.Now()
	r.sayHit("down", 120, fajitaBottom, homeInset(1), 0)
	for i, y := range []float64{474, 460, 446, 432, 424} {
		r.upAt("move", y, float64(8*(i+1)), nil)
	}
	until(t, r.c, "the task switcher, held 60 px up from the dark rows", func() bool {
		return r.c.fg == nil && r.c.sys.top().S.ID == "sys.tasks"
	})
	r.kept("held up from the dark rows")
	r.upAt("up", 424, float64(time.Since(down).Milliseconds()), nil)
	r.idle()

	r.reopen()
	r.push(callRigScreen)
	r.inCall()
	r.sayHit("down", 120, fajitaBottom, homeInset(1), 0)
	r.sayHit("up", 120, fajitaBottom, nil, 90)
	r.noAction()
	r.tap(120, fajitaBottom-10, homeSoft)
	r.action("hangup hangup")
	r.do(func() { r.c.cells = nil })
}

// The selftest's touches below the frame on phone-paint, on the 6T's frame
// (1080x2180 at scale 4.5) as its SKU's touchscreen covers the dark rows
// under it: phone-paint puts a finger played there (the touch step's 103%)
// on the frame's bottom edge, inset. A tap or a long press there presses
// no soft key; a swipe up from there goes home, the app's process the
// same, and one held opens the task switcher.
func TestTouchFromThe6TsDarkRowsStepsOnPhonePaint(t *testing.T) {
	if !alone(t) {
		return
	}
	page := ui.Screen{ID: "page", Title: "Page", Body: []ui.Node{{Kind: ui.KindItem, ID: "x", Title: "Row"}}}
	r, step, _ := appStepsOn(t, "bar-t9:1080x2180@4.5", page, prebuilt.Paint(t), "--headless", "--snap-dir", t.TempDir())
	c := r.C
	step("sku-touch", "on")
	step("app-pid", "test.form save")
	for _, g := range []string{"tap 15% 103%", "tap 50% 103%", "tap 85% 103%", "long 15% 103%", "swipe 50% 103% 50% 99% 300"} {
		step("touch", g)
		step("at", "test.form/page")
		if len(c.overlays) > 0 {
			t.Fatalf("touch %s, on the dark rows: %T over the page", g, c.topOverlay())
		}
	}
	step("touch", "swipe 50% 103% 50% -106 300")
	step("at", "sys.idle")
	step("app-pid", "test.form same")
	step("touch", "tap 50% -6")
	step("at", "sys.menu")
	step("key", "enter")
	step("at", "test.form/page")
	step("touch", "swipe-hold 50% 103% 50% -106 300")
	step("at", "sys.tasks")
	step("app-pid", "test.form same")
	step("key", "enter")
	step("at", "test.form/page")
}
