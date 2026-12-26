package shell

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kario-os/kario/ui"
)

// Motion (docs/37-motion.md): the pixel renderer animates the change from
// one frame to the next, but only the Shell knows which way the user went,
// so each frame that follows a move says so: a page pushed (deeper, or an
// app opened) or popped (back, or home), a menu or dialog rising or
// sinking, a page that comes from the top (the notification centre)
// dropping from under the status bar or lifting back up.
// Settings › Animations reduces (no transitions) or turns off all motion.

const (
	transPush = "push"
	transPop  = "pop"
	transRise = "rise"
	transSink = "sink"
	transDrop = "drop"
	transLift = "lift"
)

// FrameTransition is a frame's transition; N tells one from the next.
// Origin is what an app's page opened from (a push: a node of the frame
// before) or goes back to (a pop: a node of this frame), for the page to
// grow out of it and shrink back into it (docs/37-motion.md §2.11). Home
// marks a pop to the standby screen by the swipe up from the bottom edge
// (homeSwipe): the page shrinks away towards the bottom middle, the way
// the finger took it.
type FrameTransition struct {
	Kind   string       `json:"kind"`
	N      uint64       `json:"n"`
	Origin *FrameOrigin `json:"origin,omitempty"`
	Home   bool         `json:"home,omitempty"`
}

// FrameOrigin is a frame's body node, and which of its tiles if it is a
// grid.
type FrameOrigin struct {
	Node int  `json:"node"`
	Tile *int `json:"tile,omitempty"`
}

// launchOrigin is what an app was last opened from on a system page (the
// launcher's tile, a row of the recent apps or of the notifications): the
// page, the node's id and the app.
type launchOrigin struct {
	view *View
	id   string
	app  string
}

// transitionOrigin is what the transition of kind from prev to cur grows
// out of: an app opened from a system page's tile or row, that node of
// prev's frame; Back or home out of an app to a page that shows its tile
// or row, that node of cur's frame. Nil where there is none: the page
// slides.
func (c *Core) transitionOrigin(kind string, prev, cur place) *FrameOrigin {
	from := c.launched
	if kind == transPush {
		c.launched = launchOrigin{}
	}
	switch {
	case prev.app == cur.app || prev.app == "" || cur.app == "":
		return nil
	case kind == transPush && from.view != nil && from.view == prev.view && from.app == cur.app:
		return frameOrigin(prev.view, from.id)
	case kind == transPop && cur.view != nil:
		return frameOrigin(cur.view, "app:"+prev.app)
	}
	return nil
}

// frameOrigin is where node id of page v is in the frame v was last put in.
func frameOrigin(v *View, id string) *FrameOrigin {
	for i, ids := range v.frameIDs {
		k := slices.Index(ids, id)
		if k < 0 || i >= len(v.frameBody) {
			continue
		}
		o := &FrameOrigin{Node: i}
		if b := v.frameBody[i]; v.S.Columns > 1 && b < len(v.S.Body) && isTile(&v.S.Body[b]) {
			o.Tile = &k
		}
		return o
	}
	return nil
}

// FrameBump marks the frame after a key that moved neither the focus nor
// the scroll (the end of a list, a grid's last tile): which way, DX or
// DY (-1 or 1); N tells one from the next. A pixel renderer nudges the
// focus highlight that way and back, so the key is not taken as lost.
type FrameBump struct {
	DX int    `json:"dx,omitempty"`
	DY int    `json:"dy,omitempty"`
	N  uint64 `json:"n"`
}

// bumpState counts the bumps; pending is the one the next frame sent
// carries.
type bumpState struct {
	n       uint64
	pending *FrameBump
}

// bump: a key moved nothing that way. The next frame says so, and the
// screen reader, which says only what changed, says where the focus
// stopped.
func (c *Core) bump(dx, dy int) {
	c.bumps.n++
	c.bumps.pending = &FrameBump{DX: dx, DY: dy, N: c.bumps.n}
	if a := c.settings.A11y; a.Reader && !a.OnDemand {
		c.speak(bumpWords(dx, dy), true)
	}
}

func bumpWords(dx, dy int) string {
	switch {
	case dx > 0:
		return tr.T("End of row")
	case dy < 0:
		return tr.T("Top of list")
	}
	return tr.T("End of list")
}

// takeBump is the bump for the frame being sent, once.
func (c *Core) takeBump() *FrameBump {
	b := c.bumps.pending
	c.bumps.pending = nil
	return b
}

// sideTurn is a page's action of ← or → (dir -1 or 1) sent to its app: a
// page the app puts in its place before the next key is the one beside it
// (the next photo, the month before), which slides in that way as a page
// pushed (→) or popped (←) does.
type sideTurn struct {
	app  *App
	view *View
	dir  int
}

// slideIn: the app replaces its top page with v.
func (c *Core) slideIn(a *App, v *View) {
	if s := c.side; s.app == a && len(a.stack) > 0 && a.stack[len(a.stack)-1] == s.view {
		v.slide = s.dir
		c.side = sideTurn{}
	}
}

// place is where a frame is, for telling the way from one to the next.
type place struct {
	screen  string
	app     string
	depth   int
	idle    bool
	boot    bool
	overlay string // the overlay's kind, "" without
	slide   int    // the page came in for the one beside it (View.slide)
	backs   uint64 // Back's steps so far (Core.backs)
	homes   uint64 // the swipes home so far (Core.homes)
	fromTop bool   // the page comes from the top (fromTop)
	view    *View  // the page (transitionOrigin)
	// switches: the swipes along the bottom edge that switched apps so
	// far, and switchDir the last one's way (appSwitch).
	switches  uint64
	switchDir int
}

func (c *Core) placeOf(f *Frame) place {
	p := place{screen: f.Screen, idle: f.Idle != nil, boot: f.Boot != nil, backs: c.backs, homes: c.homes,
		switches: c.switching.n, switchDir: c.switching.dir}
	if a := c.current(); a != nil {
		p.app, p.depth = a.M.ID, len(a.stack)
		if v := a.top(); v != nil {
			p.slide, p.fromTop, p.view = v.slide, fromTop(a, v), v
		}
	}
	if f.Overlay != nil {
		p.overlay = f.Overlay.Kind
	}
	return p
}

// risingOverlay: menus and dialogs rise; full-screen overlays (the
// viewfinder, an incoming call, the alarm) and pickers just appear.
func risingOverlay(kind string) bool {
	switch kind {
	case "", "scan", "capture", "picker", "incoming", "alarm":
		return false
	}
	return true
}

// fromTop: system pages that come down from under the status bar and go
// back up, as a shade pulled down does, not in from the side: the
// notification centre (pullPanel opens it by touch).
func fromTop(a *App, v *View) bool {
	return a.system && v.S.ID == "sys.notifs"
}

// transitionFor is how cur follows prev: "" for none. Back is a pop
// wherever it leads, out of an app to the screen it was opened from too;
// a page's slide counts only where it took the place of the one beside
// it, not when Back comes to it again. A page that comes from the top
// drops when it is opened, not when it shows again as a page over it
// closes, and lifts when Back or the end key leaves it; what is opened
// from it is pushed over it. The swipe home pops what showed, with the
// menu or dialog over it the swipe closed (homeTransition), and so the
// swipe along the bottom edge slides it away (switchTransition).
func transitionFor(prev, cur place) string {
	shallower := cur.app == prev.app && cur.depth < prev.depth
	switch {
	case prev.screen == "" && !prev.idle, prev.boot, cur.boot:
		return ""
	case homeTransition(prev, cur):
		return transPop
	case switchTransition(prev, cur) != "":
		return switchTransition(prev, cur)
	case prev.overlay == "" && risingOverlay(cur.overlay):
		return transRise
	case cur.overlay == "" && risingOverlay(prev.overlay):
		return transSink
	case prev.overlay != "" || cur.overlay != "":
		return ""
	case prev.screen == cur.screen && prev.idle == cur.idle:
		return ""
	case cur.fromTop && !prev.fromTop && cur.backs == prev.backs && !shallower:
		return transDrop
	case prev.fromTop && !cur.fromTop && (cur.idle || cur.backs != prev.backs || shallower):
		return transLift
	case cur.idle, cur.backs != prev.backs:
		return transPop
	case prev.idle, prev.app != cur.app, cur.depth > prev.depth:
		return transPush
	case cur.depth < prev.depth:
		return transPop
	case cur.slide > 0:
		return transPush
	case cur.slide < 0:
		return transPop
	}
	return ""
}

// homeTransition: cur is the standby screen the swipe up from the bottom
// edge went to from prev, a page that did not come from the top (the
// notification centre lifts as the end key leaves it).
func homeTransition(prev, cur place) bool {
	return cur.homes != prev.homes && cur.idle && !prev.idle && !prev.fromTop && cur.overlay == ""
}

// switchTransition: cur is another app's page (or the system's) a swipe
// along the bottom edge brought forward from prev; the one before in the
// recent apps (the finger went to the right) comes in from the left as
// a pop, the one after from the right as a push. "": not so.
func switchTransition(prev, cur place) string {
	switch {
	case cur.switches == prev.switches || cur.app == prev.app || cur.overlay != "":
		return ""
	case cur.switchDir > 0:
		return transPop
	}
	return transPush
}

// An overlay's cycle: the scan line's, a ringing call's pulse, an alarm's
// (or an emergency alert's) pulse.
const (
	scanCycle  = 2400 * time.Millisecond
	ringCycle  = 1500 * time.Millisecond
	alarmCycle = time.Second
)

// overlayPhase is an overlay's phase (0…1) a cycle every period since
// start, and the period in ms for the frame. A renderer that runs the
// phase itself (feature "phase") gets its start, 0, and the period, so the
// frame stays the same while the phase runs and none is sent for it;
// others get the phase now and no period.
func (c *Core) overlayPhase(start time.Time, period time.Duration) (float64, int) {
	ms := period.Milliseconds()
	if c.snapping != nil {
		return 0, 0
	}
	if c.renderer != nil && c.renderer.Has("phase") {
		return 0, int(ms)
	}
	return float64(time.Since(start).Milliseconds()%ms) / float64(ms), 0
}

// Settings › Animations: ui.MotionLevels, the setting taking the index.
const (
	motionReduced = ui.MotionReduced
	motionOff     = ui.MotionOff
)

// motion is what the renderer is told: the setting, standard (springy
// too, its springs in the frame's appearance) reduced with the battery
// saver in force (saver.go).
func (c *Core) motion() string {
	if m := c.settings.Motion; m != "" && m != ui.MotionSpringy {
		return m
	}
	if c.saverOn() {
		return motionReduced
	}
	return ""
}

func (c *Core) setMotion(v float64) error {
	i := int(v)
	if float64(i) != v || i < 0 || i >= len(ui.MotionLevels) {
		return errBadMotion
	}
	c.settings.Motion = ui.MotionLevels[i]
	return nil
}

var errBadMotion = errors.New("motion: 0 standard, 1 reduced, 2 off, 3 springy")

// MotionStepsEnv names the file a pixel renderer (phone-paint, headless)
// times the live display's steps into: each frame it gets drawn as on a
// panel, each step of the motion it starts a period of the panel's rate
// later (the last "rate", else 60 Hz), a line a frame ({"draw": [ms...],
// "transition": [ms...]}, docs/37-motion.md §5). A frame whose motion
// never settles is drawn for a second of the clock and no more; its line
// says so ("unsettled": what still moved, "screen").
const MotionStepsEnv = "PHONE_PAINT_STEPS"

// lateStepMS: a step that takes longer comes a frame late at 60 Hz.
const lateStepMS = 25

// MotionReport sums up a selftest's MotionStepsEnv file: the 50% and 95%
// step times and the steps later than lateStepMS. It reports; it judges
// nothing, so a slow or busy machine fails no run.
func MotionReport(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var draws, trans []float64
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var l struct{ Draw, Transition []float64 }
		// A renderer killed mid-line (the watchdog's case) leaves half of one.
		if json.Unmarshal(sc.Bytes(), &l) == nil {
			draws, trans = append(draws, l.Draw...), append(trans, l.Transition...)
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	if len(draws) == 0 {
		return "", errors.New("no steps timed")
	}
	late := 0
	for _, v := range append(append([]float64(nil), draws...), trans...) {
		if v > lateStepMS {
			late++
		}
	}
	q := func(v []float64, p float64) float64 {
		if len(v) == 0 {
			return 0
		}
		s := append([]float64(nil), v...)
		sort.Float64s(s)
		return s[int(math.Round(float64(len(s)-1)*p))]
	}
	return fmt.Sprintf("%d steps drawn as on a panel (p50 %.2f ms, p95 %.2f ms, max %.2f ms), %d transition steps (p50 %.2f ms, p95 %.2f ms), %d later than %d ms; this machine's times, not checked",
		len(draws), q(draws, 0.5), q(draws, 0.95), q(draws, 1), len(trans), q(trans, 0.5), q(trans, 0.95), late, lateStepMS), nil
}

// MotionUnsettled lists the frames of a MotionStepsEnv file whose motion
// never settled, as "screen (what still moved)" in the order first met,
// with how many such frames when more than one. Unlike the times these
// fail the run: no machine is too slow for a motion to end (docs/40 §6).
func MotionUnsettled(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var order []string
	n := map[string]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var l struct {
			Screen    string
			Unsettled []string
		}
		if json.Unmarshal(sc.Bytes(), &l) != nil || len(l.Unsettled) == 0 {
			continue
		}
		k := fmt.Sprintf("%s (%s)", l.Screen, strings.Join(l.Unsettled, ", "))
		if n[k] == 0 {
			order = append(order, k)
		}
		n[k]++
	}
	for i, k := range order {
		if n[k] > 1 {
			order[i] = fmt.Sprintf("%s, %d frames", k, n[k])
		}
	}
	return order, sc.Err()
}
