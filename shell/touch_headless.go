package shell

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/hal/input"
	"github.com/kario-os/kario/ui"
)

// TouchEnv, when set, says whoever runs the selftest touches the board's
// touchscreen when it asks (the touchscreen step): QEMU's harness, through
// QMP into its virtio multitouch device (yocto/qemu-buttons.py). The
// cases that need it skip where it is not set.
const TouchEnv = "PHONE_SELFTEST_TOUCH"

// A gesture of the touch steps: a finger down at the first point, held
// for a long press or moved to the second over ms (a swipe-hold held
// still there after), and lifted.
type gesture struct {
	kind string
	pts  [][2]float64
	ms   int
}

// swipes: g moves the finger from its first point to its second.
func (g gesture) swipes() bool { return g.kind == "swipe" || g.kind == "swipe-hold" }

// touchSize is the frame in logical pixels, as the touch steps aim.
func (r *Runner) touchSize() (w, h float64) {
	d := r.C.screenDev
	s := d.Scale
	if s <= 0 {
		s = 1
	}
	return float64(d.Width) / s, float64(d.Height) / s
}

// gestureOf reads tap <at> | long <at> | swipe|swipe-hold <x0> <y0> <x1> <y1> [ms],
// <at> being <x> <y> (logical pixels; a negative one from the right or the
// bottom edge, n% that much of the width or height) or row <text> (the
// middle of the body row whose title, or button whose label, holds text, as
// the renderer laid it out) or bar <n>% (that far along the page's progress bar) or key <id>
// (the on-screen keypad's key: 0-9 * # backspace left right up down enter).
func (r *Runner) gestureOf(arg string) (gesture, error) {
	usage := fmt.Errorf("tap <x> <y> | tap row <text> | tap bar <n>%% | tap key <id> | long <x> <y> | long row <text> | long key <id> | swipe <x0> <y0> <x1> <y1> [ms] | swipe-hold <x0> <y0> <x1> <y1> [ms]")
	kind, rest, _ := strings.Cut(strings.TrimSpace(arg), " ")
	rest = strings.TrimSpace(rest)
	w, h := r.touchSize()
	num := func(s string, edge float64) (float64, bool) {
		pct, ok := strings.CutSuffix(s, "%")
		v, err := strconv.ParseFloat(pct, 64)
		switch {
		case err != nil:
			return 0, false
		case ok:
			v = v / 100 * edge
		case v < 0:
			v += edge
		}
		return v, true
	}
	switch kind {
	case "tap", "long":
		g := gesture{kind: kind}
		if text, ok := strings.CutPrefix(rest, "row "); ok {
			at, err := r.rowAt(strings.TrimSpace(text))
			if err != nil {
				return g, err
			}
			g.pts = [][2]float64{at}
			return g, nil
		}
		if id, ok := strings.CutPrefix(rest, "key "); ok {
			at, err := r.keyAt(strings.TrimSpace(id))
			if err != nil {
				return g, err
			}
			g.pts = [][2]float64{at}
			return g, nil
		}
		if pct, ok := strings.CutPrefix(rest, "bar "); ok {
			n, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(pct), "%"), 64)
			if err != nil || n < 0 || n > 100 {
				return g, usage
			}
			at, err := r.barAt(n / 100)
			if err != nil {
				return g, err
			}
			g.pts = [][2]float64{at}
			return g, nil
		}
		f := strings.Fields(rest)
		if len(f) != 2 {
			return g, usage
		}
		x, ok1 := num(f[0], w)
		y, ok2 := num(f[1], h)
		if !ok1 || !ok2 {
			return g, usage
		}
		g.pts = [][2]float64{{x, y}}
		return g, nil
	case "swipe", "swipe-hold":
		f := strings.Fields(rest)
		if len(f) != 4 && len(f) != 5 {
			return gesture{}, usage
		}
		g := gesture{kind: kind, ms: 300}
		for i := 0; i < 4; i += 2 {
			x, ok1 := num(f[i], w)
			y, ok2 := num(f[i+1], h)
			if !ok1 || !ok2 {
				return g, usage
			}
			g.pts = append(g.pts, [2]float64{x, y})
		}
		if len(f) == 5 {
			n, err := strconv.Atoi(f[4])
			if err != nil || n < 0 {
				return g, usage
			}
			g.ms = n
		}
		return g, nil
	}
	return gesture{}, usage
}

// rowAt is the middle of what shows of the body row whose title (an input field's
// placeholder, a button's label) holds text, in the renderer's last layout
// of the frame on screen (its feature layout).
func (r *Runner) rowAt(text string) ([2]float64, error) {
	w, _ := r.touchSize()
	return r.bodyAt("row "+text, func(v *View, i int, ids []string, l *Layout) (float64, bool) {
		k := v.indexOf(ids[0])
		if len(ids) != 1 || k < 0 {
			return 0, false
		}
		n := v.S.Body[k]
		return w / 2, strings.Contains(n.Title, text) ||
			n.Kind == ui.KindInput && strings.Contains(n.Placeholder, text) ||
			n.Kind == ui.KindButton && strings.Contains(n.Text, text)
	})
}

// keyAt is the middle of the on-screen keypad's key id, a key of the
// keypad the Shell shows now, in the renderer's layout of the frame on
// screen; from a renderer that does not number its layouts, in its last
// one that has the key (the layout of the frame before may still be there).
func (r *Runner) keyAt(id string) ([2]float64, error) {
	r.drawNow()
	var at [2]float64
	var why error
	if _, ok := r.waitFor(func(string) bool {
		why = fmt.Errorf("key %s: not on the keypad on screen (soft-keypad)", id)
		layout, shown := r.C.keypadLayout(), false
		for _, row := range r.C.keypadRows(layout) {
			for _, k := range row {
				shown = shown || layout != "" && id != "" && k.ID == id
			}
		}
		l := r.C.layout
		switch {
		case l == nil || !shown:
		case r.layoutBehind(l):
			why = r.behind("key "+id, l)
		default:
			for _, k := range l.Keys {
				if k.ID == id {
					at = [2]float64{k.X + k.W/2, k.Y + k.H/2}
					return true
				}
			}
		}
		return false
	}, 3000); !ok {
		return at, why
	}
	return at, nil
}

// barAt is the point frac of the way along the page's progress bar, in its
// middle.
func (r *Runner) barAt(frac float64) ([2]float64, error) {
	return r.bodyAt("bar", func(v *View, i int, _ []string, l *Layout) (float64, bool) {
		k := -1
		if i < len(v.frameBody) {
			k = v.frameBody[i]
		}
		return l.Left + frac*l.Width, k >= 0 && k < len(v.S.Body) && v.S.Body[k].Kind == ui.KindProgress && l.Width > 0
	})
}

// bodyAt is the x find gives at the middle of the first body node that it
// takes, in the renderer's layout of the frame on screen (from a renderer
// that does not number its layouts, its last one once settled).
func (r *Runner) bodyAt(what string, find func(v *View, i int, ids []string, l *Layout) (float64, bool)) ([2]float64, error) {
	_, h := r.touchSize()
	r.drawNow()
	r.settleLayout()
	var at [2]float64
	var why error
	if _, ok := r.waitFor(func(string) bool {
		v := r.C.current().top()
		l := r.C.layout
		if why = r.laidOut(what, v, l); why != nil {
			return false
		}
		why = fmt.Errorf("%s: no such row on the screen", what)
		for i, ids := range v.frameIDs {
			if len(ids) == 0 {
				continue
			}
			x, ok := find(v, i, ids, l)
			if !ok {
				continue
			}
			// The middle of what shows of the row: one half under the
			// on-screen keypad is touched where it shows, as a person does.
			y := l.Top + l.Nodes[i].Y - l.Offset
			lo, hi := max(y, l.Top), min(y+l.Nodes[i].H, h-touchStep)
			if l.Area > 0 {
				hi = min(hi, l.Top+l.Area)
			}
			if hi-lo < 1 {
				why = fmt.Errorf("%s: not on the screen (at %.0f)", what, y+l.Nodes[i].H/2)
				return false
			}
			at = [2]float64{x, (lo + hi) / 2}
			return true
		}
		return false
	}, 3000); !ok {
		return at, why
	}
	return at, nil
}

// laidOut is why the renderer's layout l is not of page v as it is on
// screen (what: the step asking), nil when it is.
func (r *Runner) laidOut(what string, v *View, l *Layout) error {
	switch {
	case v == nil:
		return fmt.Errorf("%s: no screen", what)
	case l != nil && r.layoutBehind(l):
		return r.behind(what, l)
	case l == nil || l.Screen != v.frameScreen || len(l.Nodes) != len(v.frameIDs) || l.Top <= 0:
		return fmt.Errorf("%s: the renderer has not laid the screen out (a pixel renderer's layout: require-touch)", what)
	case !l.numbered() && (len(l.Keys) > 0) != (r.C.keypadLayout() != ""):
		// The same screen laid out before the on-screen keypad came
		// or went: its rows sit elsewhere now.
		return fmt.Errorf("%s: the renderer has not laid the screen out since the on-screen keypad came or went", what)
	}
	return nil
}

// inView (in-view <text> [ms]) waits until the body row that is text (or
// else the first holding it) shows whole in the body area, in the
// renderer's layout of the frame on screen: not under the on-screen
// keypad, the candidate rows or the soft keys, nor scrolled away.
func (r *Runner) inView(arg string) error {
	text, ms := lastNum(strings.TrimSpace(arg), 3000)
	if text = strings.TrimSpace(text); text == "" {
		return errors.New("usage: in-view <text> [ms]")
	}
	what := "in-view " + text
	r.drawNow()
	r.settleLayout()
	var why error
	if _, ok := r.waitFor(func(string) bool {
		v := r.C.current().top()
		l := r.C.layout
		if why = r.laidOut(what, v, l); why != nil {
			return false
		}
		row := func(exact bool) int {
			for i := range min(len(v.frameIDs), len(v.frameBody)) {
				if k := v.frameBody[i]; k >= 0 && k < len(v.S.Body) && showsText(&v.S.Body[k], text, exact) {
					return i
				}
			}
			return -1
		}
		i := row(true)
		if i < 0 {
			i = row(false)
		}
		if i < 0 {
			why = fmt.Errorf("%s: no such row on the screen", what)
			return false
		}
		y := l.Top + l.Nodes[i].Y - l.Offset
		if y >= l.Top-0.5 && y+l.Nodes[i].H <= l.Top+l.Area+0.5 {
			return true
		}
		why = fmt.Errorf("%s: at %.0f to %.0f, the body shows %.0f to %.0f", what, y, y+l.Nodes[i].H, l.Top, l.Top+l.Area)
		return false
	}, ms); !ok {
		return why
	}
	return nil
}

// showsText: node n shows text (exact: all of it) as its title or
// subtitle, its text, a button's label or a field's placeholder.
func showsText(n *ui.Node, text string, exact bool) bool {
	is := func(s string) bool { return s == text || !exact && strings.Contains(s, text) }
	return is(n.Title) || is(n.Subtitle) || is(n.Text) || n.Kind == ui.KindInput && is(n.Placeholder)
}

// settleLayout waits until a renderer that does not number its layouts
// has laid out the frame just pushed. Such a one reports a layout only
// when the geometry changed, and the screen's last one can match the new
// frame's node count (a line swapped for another), so: until none has
// come for a while. A numbered layout ends the wait: the frame on screen's
// is known by its number (layoutBehind).
func (r *Runner) settleLayout() {
	quiet := time.Duration(150*max(1, r.Scale)) * time.Millisecond
	last, since := r.C.layout, time.Now()
	for end := since.Add(10 * quiet); !r.C.layout.numbered() && time.Since(since) < quiet && time.Now().Before(end); {
		r.pump(20 * time.Millisecond)
		if r.C.layout != last {
			last, since = r.C.layout, time.Now()
		}
	}
}

// numbered: the renderer said which frame l is of (the layout's n).
func (l *Layout) numbered() bool { return l != nil && l.Frame > 0 }

// layoutBehind: l is numbered and of a frame before the one on screen, the
// last pushed: the renderer has not laid that one out yet, or its layout
// of it is still on the way.
func (r *Runner) layoutBehind(l *Layout) bool {
	return l.numbered() && r.GUI != nil && l.Frame < r.GUI.frames
}

// behind is why the step (what) fails: the renderer's layout l (nil:
// none yet) is not of the frame on screen.
func (r *Runner) behind(what string, l *Layout) error {
	of := "it has sent none"
	if l != nil {
		of = fmt.Sprintf("its layout is of %d", l.Frame)
	}
	return fmt.Errorf("%s: the renderer has not laid out the frame on screen (%d; %s)", what, r.GUI.frames, of)
}

// touchReady waits as a person does before touching: for the boot screen
// to go, a dialog that just rose to take answers (r.press's wait), and the
// renderer's layout of the frame on screen, whatever the gesture (touch,
// touchscreen): a drag scrolls the body as the layout the Shell has shows
// it (dragScroll), and one of an earlier frame of the page (an app just
// opened filling in its rows) has the rows elsewhere. A Shell with no
// layout at all, of a renderer just started (StartGUI: the watchdog's
// after a crash) or one that has had only the standby and boot screens,
// waits for the first. The standby and boot screens have no layout; a
// renderer that takes no touch lays out only frames whose geometry
// changed, and play names it. One that never lays out the frame on screen
// fails the step (what) here, not as a touch on another row.
func (r *Runner) touchReady(what string) error {
	for end := time.Now().Add(2 * bootDuration); r.C.BootProgress() >= 0 && time.Now().Before(end); {
		r.pump(50 * time.Millisecond)
	}
	if d := r.C.overlayArmLeft(); d > 0 {
		r.pump(d)
	}
	r.drawNow()
	var l *Layout
	if _, ok := r.waitFor(func(string) bool {
		g := r.GUI
		l = r.C.layout
		return g == nil || !g.info.Has("touch") || g.place.idle || g.place.boot || l != nil && !r.layoutBehind(l)
	}, 3000); !ok {
		return r.behind(what, l)
	}
	return nil
}

// playGap: after each phase played the Shell takes the renderer's answer
// for this long before the next.
const playGap = 20 * time.Millisecond

// play gives the renderer one of the finger's phases at its time in the
// gesture (negative: none, a touchscreen's finger in real time), and lets
// the Shell take its answer.
func (r *Runner) play(phase string, x, y float64, at time.Duration) error {
	if err := r.send(phase, x, y, at); err != nil {
		return err
	}
	r.pump(playGap)
	return nil
}

// send is play without the Shell taking anything before the next.
func (r *Runner) send(phase string, x, y float64, at time.Duration) error {
	if r.GUI == nil {
		return fmt.Errorf("touch: no pixel renderer (require-touch)")
	}
	return r.GUI.PlayTouch(phase, x, y, at)
}

// swipeSteps: a swipe's moves, evenly along it.
const swipeSteps = 8

// touchReport is a phase of the finger a touch step plays: where, and its
// time in the gesture.
type touchReport struct {
	x, y float64
	at   time.Duration
}

// swipeMoves are swipe g's moves, each at its time in the gesture
// (playGap after the one before, which the Shell takes in), and how many
// go with the down, unpaced: those up to the first past touchSlop, where
// its time comes before the long press's. The Shell times a long press by
// this machine's clock from when it read the down: played at their times
// by a machine running late, they would come after it, and a slow drag
// the finger never held still would open Options. Not a swipe: none.
func (r *Runner) swipeMoves(g gesture) (moves []touchReport, early int) {
	if !g.swipes() {
		return nil, 0
	}
	from, to := g.pts[0], g.pts[1]
	step := time.Duration(g.ms/swipeSteps) * time.Millisecond
	at := playGap
	for i := 1; i <= swipeSteps; i++ {
		f := float64(i) / swipeSteps
		at += step
		moves = append(moves, touchReport{from[0] + (to[0]-from[0])*f, from[1] + (to[1]-from[1])*f, at})
		at += playGap
	}
	for i, m := range moves {
		if math.Hypot(m.x-from[0], m.y-from[1]) >= touchSlop {
			if m.at < r.C.longPress() {
				early = i + 1
			}
			break
		}
	}
	return moves, early
}

// touchTaken waits until the Shell has taken the renderer's answers to the
// phases played (each comes after the frames sent before it), however
// late a busy machine has them come: what a touch did is done when its
// step ends.
func (r *Runner) touchTaken() error {
	g := r.GUI
	if g == nil {
		return nil
	}
	for end := time.Now().Add(time.Duration(3000*max(1, r.Scale)) * time.Millisecond); g.touched < g.played; {
		if r.GUI != g || time.Now().After(end) {
			return fmt.Errorf("touch: the renderer did not answer the finger (%d of the %d reports played to it answered)", g.touched, g.played)
		}
		r.pump(5 * time.Millisecond)
	}
	return nil
}

// tapHold is how long the touch step's tap holds the finger down, by the
// times its phases carry.
const tapHold = playGap + 50*time.Millisecond

// touch <gesture>: a finger on the screen as a person moves it, played to
// the pixel renderer, which takes it as from its touchscreen and says what
// it came down on, as phone-paint does on a phone (touch.go). Each phase
// carries its time in the gesture, as a touchscreen's report carries the
// kernel's: a busy machine that plays one late makes no other gesture of
// it (a flick held still before it lifts, a slow drag held into a long
// press: swipeMoves). A tap's lift goes with its down for the same reason:
// played after the Shell's loop ran late past the long press's time, it
// would reach the renderer behind the Shell's ask (askHeld), and the tap
// would open Options.
func (r *Runner) touch(arg string) error {
	g, err := r.gestureOf(arg)
	if err != nil {
		return err
	}
	if err := r.touchReady("touch"); err != nil {
		return err
	}
	moves, early := r.swipeMoves(g)
	p, at := g.pts[0], time.Duration(0)
	if err := r.send("down", p[0], p[1], at); err != nil {
		return err
	}
	for _, m := range moves[:early] {
		if err := r.send("move", m.x, m.y, m.at); err != nil {
			return err
		}
	}
	if g.kind == "tap" {
		if err := r.send("up", p[0], p[1], tapHold); err != nil {
			return err
		}
	}
	r.pump(playGap)
	at += playGap
	switch g.kind {
	case "long":
		// Held from when the Shell took the finger's coming down.
		if err := r.touchTaken(); err != nil {
			return err
		}
		hold := r.C.longPress() + 200*time.Millisecond
		r.pump(hold)
		at += hold
	case "swipe", "swipe-hold":
		step := time.Duration(g.ms/swipeSteps) * time.Millisecond
		for _, m := range moves[early:] {
			r.pump(step)
			if err := r.play("move", m.x, m.y, m.at); err != nil {
				return err
			}
		}
		last := moves[len(moves)-1]
		p, at = [2]float64{last.x, last.y}, last.at+playGap
		if g.kind == "swipe-hold" {
			// Held still from when the Shell took the last move, past
			// both holds it times: the long press, and the swipe up
			// from the bottom edge's (homeHold).
			if err := r.touchTaken(); err != nil {
				return err
			}
			hold := max(r.C.longPress(), homeHold) + 200*time.Millisecond
			r.pump(hold)
			at += hold
		}
	}
	if g.kind != "tap" {
		if err := r.play("up", p[0], p[1], at); err != nil {
			return err
		}
	}
	if err := r.touchTaken(); err != nil {
		return err
	}
	r.pump(40 * time.Millisecond)
	return nil
}

// touchscreen <gesture> [ms]: the same made on the board's own touchscreen
// when asked on the output (PHONE-SELFTEST-TOUCH: <n> tap|long|swipe and
// the points in ten-thousandths of the screen's width and height, a long
// press's or a swipe's milliseconds; the harness watches for it; ask), read
// from the kernel's touchscreen device, whose axes span the frame (the
// emulator's), and played to the renderer as touch plays a gesture: the
// kernel's device, its driver and the decoding of its events tested on
// the way.
func (r *Runner) touchscreen(arg string) error {
	g, err := r.gestureOf(arg)
	if err != nil {
		return err
	}
	if g.kind == "swipe-hold" {
		return errors.New("touchscreen: swipe-hold is the touch step's only (the emulator's harness, yocto/qemu-buttons.py, makes tap, long and swipe)")
	}
	nodes := touchscreens()
	if len(nodes) == 0 {
		return fmt.Errorf("touchscreen: no input device is a touchscreen")
	}
	if err := r.touchReady("touchscreen"); err != nil {
		return err
	}
	w, h := r.touchSize()
	along := func(v int32, rg input.Range, of float64) float64 {
		return (float64(v-rg.Min) + 0.5) / (float64(rg.Max-rg.Min) + 1) * of
	}
	fingers := make(chan fingerAt, 64)
	for _, node := range nodes {
		tw, err := watchTouch(node)
		if err != nil {
			return fmt.Errorf("touchscreen %s: %w", node, err)
		}
		defer tw.Close()
		go func() {
			for ct := range tw.C {
				fingers <- fingerAt{ct.Phase, along(ct.X, tw.X, w), along(ct.Y, tw.Y, h), ct.At}
			}
		}()
	}
	part := func(v, of float64) int { return int(math.Round(math.Max(0, math.Min(v/of, 1)) * 10000)) }
	var pts []string
	for _, p := range g.pts {
		pts = append(pts, strconv.Itoa(part(p[0], w)), strconv.Itoa(part(p[1], h)))
	}
	ms := g.ms
	if g.kind == "long" {
		ms = int((r.C.longPress() + 300*time.Millisecond).Milliseconds())
	}
	r.touches++
	line := fmt.Sprintf("PHONE-SELFTEST-TOUCH: %d %s %s", r.touches, g.kind, strings.Join(pts, " "))
	if g.kind != "tap" {
		line += fmt.Sprintf(" %d", ms)
	}
	again := r.ask("touch", r.touches, line)
	if err := r.follow(g, fingers, again, 20000); errors.Is(err, errUntouched) {
		return fmt.Errorf("touchscreen: not touched (%s)", strings.Join(nodes, ", "))
	} else if err != nil {
		return err
	}
	r.pump(40 * time.Millisecond)
	return nil
}

// The touchscreen step's devices: the kernel's, or a test's.
var (
	touchscreens = input.Touchscreens
	watchTouch   = input.WatchTouch
)

// fingerAt is the touchscreen's finger at a report of the device, on the
// frame (logical pixels), and the kernel's time of the report (zero: not
// known).
type fingerAt struct {
	phase input.Phase
	x, y  float64
	at    time.Duration
}

var errUntouched = errors.New("touchscreen: not touched")

// follow plays the finger of gesture g to the renderer as the device
// reports it, until it lifts; what comes after is not the step's. A finger
// that comes down further than touchSlop from where g starts is another
// touch (a request the harness answered again): it is left alone until it
// lifts. One still down when the step gives up is let go, or the Shell
// would hold it into a long press. Until g's finger comes down, again
// (the request's, ask) is called as time passes. Each report is played at
// the kernel's time of it from the down, as the renderer takes its own
// touchscreen's: the finger's speed is its own however late or bunched
// a busy machine reads the reports and plays them (playGap each).
func (r *Runner) follow(g gesture, fingers <-chan fingerAt, again func(), ms int) error {
	start := g.pts[0]
	var last, other fingerAt
	var from time.Duration
	down, lifted, elsewhere := false, false, false
	var failed error
	_, ok := r.waitFor(func(string) bool {
		for !lifted && failed == nil {
			var f fingerAt
			select {
			case f = <-fingers:
			default:
				if !down {
					again()
				}
				return false
			}
			switch {
			case f.phase == input.Down && math.Hypot(f.x-start[0], f.y-start[1]) >= touchSlop:
				r.C.Trace("touchscreen: down at %.1f, %.1f, not at %.1f, %.1f: another touch, left alone", f.x, f.y, start[0], start[1])
				other, elsewhere = f, true
				continue
			case f.phase != input.Down && !down:
				continue
			}
			if f.phase == input.Down {
				from = f.at
			}
			at, when := time.Duration(-1), ""
			if from > 0 && f.at >= from {
				at = f.at - from
				when = fmt.Sprintf(", %v after the down", at)
			}
			r.C.Trace("touchscreen: %s at %.1f, %.1f%s", f.phase, f.x, f.y, when)
			failed = r.play(f.phase.String(), f.x, f.y, at)
			last, down, lifted = f, true, f.phase == input.Up || f.phase == input.Cancel
		}
		return true
	}, ms)
	switch {
	case failed != nil:
		return failed
	case last.phase == input.Cancel:
		return fmt.Errorf("touchscreen: the device lost events with the finger down")
	case ok:
		return nil
	case down:
		if err := r.play("cancel", last.x, last.y, -1); err != nil {
			return err
		}
		return fmt.Errorf("touchscreen: touched and not let go")
	case elsewhere:
		return fmt.Errorf("touchscreen: touched at %.0f, %.0f, not at %.0f, %.0f", other.x, other.y, start[0], start[1])
	}
	return errUntouched
}
