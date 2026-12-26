package shell

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/hal/backlight"
	"github.com/kario-os/kario/hal/sensor"
	"github.com/kario-os/kario/ui"
)

// fakeProx is a proximity sensor whose readings the test gives.
type fakeProx struct {
	ch   chan sensor.ProximityReading
	once sync.Once

	mu            sync.Mutex
	on            bool
	starts, stops int
}

func newFakeProx() *fakeProx { return &fakeProx{ch: make(chan sensor.ProximityReading, 8)} }

func (f *fakeProx) Start() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.on, f.starts = true, f.starts+1
}

func (f *fakeProx) Stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.on, f.stops = false, f.stops+1
}

func (f *fakeProx) Changes() <-chan sensor.ProximityReading { return f.ch }
func (f *fakeProx) Name() string                            { return "fake" }
func (f *fakeProx) Close()                                  { f.once.Do(func() { close(f.ch) }) }

func (f *fakeProx) read(near bool) { f.ch <- sensor.ProximityReading{Near: near} }

// newProxRig is a touch rig whose Shell reads a fake proximity sensor.
func newProxRig(t *testing.T) (*touchRig, *fakeProx) {
	t.Helper()
	r := newTouchRig(t, "touch")
	p := newFakeProx()
	t.Cleanup(p.Close)
	_ = r.c.onLoop(func() error { r.c.useProximity(p); return nil })
	return r, p
}

func (r *touchRig) do(f func()) { _ = r.c.onLoop(func() error { f(); return nil }) }

// sensing: p runs or not, started and stopped so often so far.
func (r *touchRig) sensing(p *fakeProx, on bool, starts, stops int) {
	r.t.Helper()
	r.do(func() {})
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.on != on || p.starts != starts || p.stops != stops {
		r.t.Fatalf("the sensor on %v, started %d and stopped %d times; want %v, %d, %d", p.on, p.starts, p.stops, on, starts, stops)
	}
}

// proxIs waits until the Shell's word from the sensor is want.
func (r *touchRig) proxIs(want proximity) {
	r.t.Helper()
	end := time.Now().Add(5 * time.Second)
	for {
		var got proximity
		r.do(func() { got = r.c.callTouch.prox })
		if got == want {
			return
		}
		if time.Now().After(end) {
			r.t.Fatalf("proximity %v, want %v", got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// In a call at the ear the proximity sensor runs. Before its first reading
// touch is off as on a phone without one; away from the face a tap counts,
// near it only Hang up would and a volume key wakes nothing; after the
// call the sensor is stopped and its word forgotten, and a reading still
// on its way then is old.
func TestProximityAtTheEar(t *testing.T) {
	if !alone(t) {
		return
	}
	r, p := newProxRig(t)
	r.sensing(p, false, 0, 0)
	out := ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "dialing"}
	r.do(func() { r.c.cellCall(out) })
	r.sensing(p, true, 1, 0)
	r.tap(230, 310, softHit)
	r.noAction()
	p.read(false)
	r.proxIs(proxFar)
	r.tap(230, 310, softHit)
	r.action("a new")
	p.read(true)
	r.proxIs(proxNear)
	r.tap(230, 310, softHit)
	r.noAction()
	var woke bool
	r.do(func() { r.c.Press(Named(KeyVolUp)); woke = r.c.callTouchWoken() })
	if woke {
		t.Fatal("near the face a volume key woke touch")
	}
	r.tap(230, 310, softHit)
	r.noAction()
	out.State = "active"
	r.do(func() { r.c.cellCall(out) })
	r.sensing(p, true, 1, 0)
	p.read(false)
	r.proxIs(proxFar)
	r.tap(230, 310, softHit)
	r.action("a new")
	out.State, out.Reason = "ended", "remote"
	r.do(func() { r.c.cellCall(out) })
	r.sensing(p, false, 1, 1)
	r.proxIs(proxUnknown)
	p.read(true)
	time.Sleep(100 * time.Millisecond)
	r.proxIs(proxUnknown)
}

// The sensor runs only for a call at the ear: not while a call only rings
// in, nor with the call's sound on the speaker; an app's call (through
// phone-mediad) as a cellular one; stopped as the last call at the ear
// ends, a call still ringing in or not.
func TestProximityFollowsTheCall(t *testing.T) {
	if !alone(t) {
		return
	}
	r, p := newProxRig(t)
	ring := ui.TelCall{ID: "2", Dir: "in", Number: "13800000002", State: "incoming"}
	r.do(func() { r.c.cellCall(ring) })
	r.sensing(p, false, 0, 0)
	ring.State = "active"
	r.do(func() { r.c.cellCall(ring) })
	r.sensing(p, true, 1, 0)
	p.read(true)
	r.proxIs(proxNear)
	r.do(func() { r.c.callRouted(ui.RouteSpeaker) })
	r.sensing(p, false, 1, 1)
	r.proxIs(proxUnknown)
	r.do(func() { r.c.callRouted(ui.RouteEarpiece) })
	r.sensing(p, true, 2, 1)
	waiting := ui.TelCall{ID: "3", Dir: "in", Number: "13800000003", State: "incoming"}
	r.do(func() { r.c.cellCall(waiting) })
	r.sensing(p, true, 2, 1)
	ring.State, ring.Reason = "ended", "remote"
	r.do(func() { r.c.cellCall(ring) })
	r.sensing(p, false, 2, 2)
	waiting.State, waiting.Reason = "ended", "missed"
	r.do(func() { r.c.cellCall(waiting) })
	r.sensing(p, false, 2, 2)
	gone := make(chan struct{})
	r.do(func() {
		r.c.addCall(&callInfo{id: "v1", peer: "peer", app: r.a, started: time.Now(), ended: make(chan struct{})}, gone)
	})
	r.sensing(p, true, 3, 2)
	r.do(func() { r.c.dropCall("v1") })
	r.sensing(p, false, 3, 3)
}

// A sensor that fails or goes away is forgotten: at the ear touch is off
// again until woken, as before its first reading; its next good reading
// counts again, without the Shell starting it again.
func TestProximityFails(t *testing.T) {
	if !alone(t) {
		return
	}
	r, p := newProxRig(t)
	r.do(func() { r.c.cellCall(ui.TelCall{ID: "4", Dir: "out", Number: "10086", State: "active"}) })
	p.read(false)
	r.proxIs(proxFar)
	r.tap(230, 310, softHit)
	r.action("a new")
	p.ch <- sensor.ProximityReading{Err: errors.New("sensor program: EOF")}
	r.proxIs(proxUnknown)
	r.tap(230, 310, softHit)
	r.noAction()
	var woke bool
	r.do(func() { r.c.Press(Named(KeyVolUp)); woke = r.c.callTouchWoken() })
	if !woke {
		t.Fatal("the sensor gone, a volume key did not wake touch")
	}
	r.tap(230, 310, softHit)
	r.action("a new")
	p.read(true)
	r.proxIs(proxNear)
	r.tap(230, 310, softHit)
	r.noAction()
	r.sensing(p, true, 1, 0)
}

// hasSensor waits until the Shell takes the phone as having a proximity
// sensor or not.
func (r *touchRig) hasSensor(want bool) {
	r.t.Helper()
	until(r.t, r.c, fmt.Sprintf("proximity sensor on the phone %v", want), func() bool { return r.c.screen.hasProx == want })
}

// A sensor program whose list has no proximity sensor says the phone has
// none (sensor.ErrNoSensor): in the call touch works as outside one, a
// volume key wakes nothing, the call screen says nothing of touch; a
// reading after makes it one again, and near nothing counts. Before, such
// a phone was at the ear for the whole call.
func TestProximityNoneInTheList(t *testing.T) {
	if !alone(t) {
		return
	}
	r, p := newProxRig(t)
	r.do(func() { r.c.cellCall(ui.TelCall{ID: "5", Dir: "out", Number: "10086", State: "active"}) })
	r.sensing(p, true, 1, 0)
	r.tap(230, 310, softHit)
	r.noAction()
	p.ch <- sensor.ProximityReading{Err: fmt.Errorf("sensor program: no proximity sensor among [bmi160 (accelerometer)]: %w", sensor.ErrNoSensor)}
	r.hasSensor(false)
	r.tap(230, 310, softHit)
	r.action("a new")
	var woke bool
	var hint string
	r.do(func() { r.c.Press(Named(KeyVolUp)); woke, hint = r.c.callTouchWoken(), r.c.callHint() })
	if woke || hint != "" {
		t.Fatalf("no proximity sensor: a volume key woke touch %v, the call screen says %q", woke, hint)
	}
	p.read(true)
	r.hasSensor(true)
	r.proxIs(proxNear)
	r.tap(230, 310, softHit)
	r.noAction()
}

// Whether the phone has a proximity sensor is what its board says: none
// listed (the 6T's is behind its DSP) is none, and in a call touch works
// as outside one; one listed but not found (no IIO device: a driver
// missing), or a board whose sensors a sensor program serves, has one, and
// before a reading touch at the ear is off until woken.
func TestProximityOnTheBoard(t *testing.T) {
	if !alone(t) {
		return
	}
	hal.SysRoot = t.TempDir()
	t.Cleanup(func() { hal.SysRoot = "/sys" })
	for _, c := range []struct {
		sku SKU
		has bool
	}{{fajitaSKU, false}, {SKU{Proximity: true, ProximityNear: 800}, true}, {SKU{Sensors: sensor.BackendHub}, true}} {
		r := newTouchRig(t, "touch")
		var has bool
		r.do(func() {
			r.c.openProximity(c.sku)
			has = r.c.screen.hasProx
			if p := r.c.screen.prox; p != nil {
				t.Cleanup(p.Close)
			}
		})
		if has != c.has {
			t.Errorf("proximity %v, sensors %q: a sensor %v, want %v", c.sku.Proximity, c.sku.Sensors, has, c.has)
		}
		r.inCall()
		r.tap(230, 310, softHit)
		if c.has {
			r.noAction()
		} else {
			r.action("a new")
		}
	}
}

// The selftest's no-prox stands in for a phone without a proximity sensor
// (the 6T) on one that has one (the emulator's sensors HAL): in a call at
// the ear the sensor stops, the phone has none and its readings count for
// nothing; given back, it runs again for the call and its readings count.
func TestNoProxTakesTheSensorAway(t *testing.T) {
	if !alone(t) {
		return
	}
	r, p := newProxRig(t)
	r.do(func() { r.c.cellCall(ui.TelCall{ID: "6", Dir: "out", Number: "10086", State: "active"}) })
	r.sensing(p, true, 1, 0)
	p.read(false)
	r.proxIs(proxFar)
	r.do(func() { r.c.SetProximityPresent(false) })
	r.sensing(p, false, 1, 1)
	r.hasSensor(false)
	r.proxIs(proxUnknown)
	p.read(true)
	time.Sleep(100 * time.Millisecond)
	r.proxIs(proxUnknown)
	r.tap(230, 310, softHit)
	r.action("a new")
	r.do(func() { r.c.SetProximityPresent(true) })
	r.sensing(p, true, 2, 1)
	r.hasSensor(true)
	p.read(true)
	r.proxIs(proxNear)
	r.tap(230, 310, softHit)
	r.noAction()
}

// callRowsScreen is the call screen of callRigScreen with a row besides
// Hang up whose long press opens its Options (Mute, and Speaker).
var callRowsScreen = ui.Screen{ID: "call", Title: "Call", Focus: "hangup", Right: "new",
	Actions: []ui.Action{{ID: ui.ActionHangup, Label: "Hang up"}, {ID: "new", Label: "New"}},
	Body: []ui.Node{
		{Kind: ui.KindItem, ID: "hangup", Title: "Hang up", Actions: []ui.Action{{ID: ui.ActionHangup, Label: "Hang up", Primary: true}}},
		{Kind: ui.KindItem, ID: "mute", Title: "Mute", Actions: []ui.Action{{ID: "mute", Label: "Mute", Primary: true}, {ID: "speaker", Label: "Speaker"}}},
	}}

// heldStill: a finger came down on hit, stayed still for d and was lifted,
// the Shell taking both at once.
func (r *touchRig) heldStill(hit TouchHit, d time.Duration) {
	t0 := time.Now()
	r.do(func() {
		r.c.Touch("down", 120, 60, &hit, t0)
		r.c.Touch("up", 120, 60, nil, t0.Add(d))
	})
}

// menuShown: a menu (Options) is open.
func (r *touchRig) menuShown() bool {
	var shown bool
	r.do(func() { _, shown = overlayOf[*menuOverlay](r.c) })
	return shown
}

// Hang up held still past the long press and lifted within callHoldMax
// hangs up wherever a touch counts in a call, and opens no Options; a long
// press on another row still opens that row's. On a phone with a proximity
// sensor reading far (the QCM6490 products' VCNL4040, the emulator's fake
// sensors HAL) the hold was a long press and opened Hang up's Options, the
// call going on (night pass 476: r129 on the emulator); so it was with
// touch woken before the sensor's first reading and on the speaker. As
// before: near the face the panel is dark and nothing counts; before the
// first reading Hang up hangs up as at the ear and the other row opens
// nothing; held as long as a cheek rests, Hang up does nothing.
func TestProximityHangUpHeld(t *testing.T) {
	if !alone(t) {
		return
	}
	mid := TouchHit{Area: "soft", Soft: 1}
	long := 2 * time.Second
	for _, c := range []struct {
		sensor       string
		hangup, menu bool
	}{{"far", true, true}, {"woken", true, true}, {"speaker", true, true}, {"near", false, false}, {"unread", true, false}} {
		t.Run(c.sensor, func(t *testing.T) {
			r, p := newProxRig(t)
			r.push(callRowsScreen)
			r.do(func() { r.c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "active"}) })
			switch c.sensor {
			case "far":
				p.read(false)
				r.proxIs(proxFar)
			case "near":
				p.read(true)
				r.proxIs(proxNear)
			case "woken":
				r.do(func() { r.c.Press(Named(KeyVolUp)) })
			case "speaker":
				r.do(func() { r.c.callRouted(ui.RouteSpeaker) })
			}
			for _, hit := range []TouchHit{r.row(0), mid} {
				r.heldStill(hit, long)
				if c.hangup {
					r.action("hangup hangup")
				} else {
					r.noAction()
				}
				if r.menuShown() {
					t.Errorf("Hang up held (%s) opened a menu", hit.Area)
				}
			}
			r.heldStill(r.row(0), callHoldMax+time.Second)
			r.noAction()
			r.heldStill(r.row(1), long)
			r.noAction()
			if got := r.menuShown(); got != c.menu {
				t.Errorf("a long press on another row opened Options %v, want %v", got, c.menu)
			}
		})
	}

	// Away from the face, in every state of a call, and held for real: no
	// Options while the finger is down.
	t.Run("far in every state", func(t *testing.T) {
		r, p := newProxRig(t)
		r.push(callRowsScreen)
		r.do(func() { r.c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "dialing"}) })
		p.read(false)
		r.proxIs(proxFar)
		for _, state := range []string{"dialing", "alerting", "active", "held", "active+held"} {
			r.do(func() {
				r.c.cells = map[string]ui.TelCall{}
				for i, s := range strings.Split(state, "+") {
					id := fmt.Sprint(i + 1)
					r.c.cells[id] = ui.TelCall{ID: id, State: s}
				}
			})
			for _, hit := range []TouchHit{r.row(0), mid} {
				r.heldStill(hit, long)
				r.action("hangup hangup")
			}
		}
		var press time.Duration
		r.do(func() { press = r.c.touchLong() })
		hangup, mute := r.row(0), r.row(1)
		r.say("down", 120, 60, &hangup)
		time.Sleep(press + 300*time.Millisecond)
		if r.menuShown() {
			t.Fatal("a menu opened over Hang up held")
		}
		r.say("up", 120, 60, nil)
		r.action("hangup hangup")
		r.say("down", 120, 90, &mute)
		until(t, r.c, "Options while held on another row", func() bool { m, ok := overlayOf[*menuOverlay](r.c); return ok && m.title == tr.T("Options") })
		r.say("up", 120, 90, nil)
		r.noAction()
	})
}

// newFaceRig is newProxRig on a renderer that turns the panel on and off
// (panelRenderer, with a touchscreen) over a backlight in memory, the call
// screen in front and a call connected on the earpiece: the sensor runs,
// the panel is on.
func newFaceRig(t *testing.T) (*touchRig, *fakeProx, *fakePanel, *backlight.Sim) {
	t.Helper()
	r, p := newProxRig(t)
	sim := backlight.NewSim()
	r.do(func() { r.c.screen.bl, r.c.screen.auto = backlight.NewFader(sim), true })
	panel := panelRenderer(t, r.c, 20*time.Millisecond, "touch")
	r.push(callRigScreen)
	r.do(func() { r.c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "active"}) })
	r.sensing(p, true, 1, 0)
	r.panelIs(panel, sim, true)
	return r, p, panel, sim
}

// panelIs waits until the panel and the backlight are on or off as want,
// nothing on its way to the renderer, the Shell's screen on all along.
func (r *touchRig) panelIs(panel *fakePanel, sim *backlight.Sim, want bool) {
	r.t.Helper()
	var why string
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		var off, shellPanel bool
		r.do(func() { off, shellPanel = r.c.ScreenOff(), r.c.screen.panel })
		if off {
			r.t.Fatal("the screen went off")
		}
		on, queued, _ := panel.state()
		_, lit := sim.Level()
		if queued == 0 && on == want && shellPanel == want && lit == want {
			return
		}
		why = fmt.Sprintf("the Shell's panel %v, the panel %v (%d requests waiting), backlight lit %v", shellPanel, on, queued, lit)
	}
	r.t.Fatalf("the panel not %s in 5 s: %s; requests %+v", onOff(want), why, panel.requests())
}

// stillDark: the panel stays off, the renderer asked for nothing more.
func (r *touchRig) stillDark(panel *fakePanel, sim *backlight.Sim) {
	r.t.Helper()
	n := len(panel.requests())
	time.Sleep(300 * time.Millisecond)
	r.panelIs(panel, sim, false)
	if reqs := panel.requests(); len(reqs) != n {
		r.t.Fatalf("the renderer was asked to turn the panel %s", onOff(reqs[n].on))
	}
}

// At the face in a call at the ear the panel and the backlight go off and
// the screen stays on: no timeout, no lock, no suspend; no frame goes out
// and a touch presses nothing, Hang up neither, one already down as the
// phone reached the face included. Away from the face the panel comes on
// again, frames with it, and the timeout starts over; at the face again
// it goes off again, and the call ending lights it. Before, the panel
// stayed on at the face.
func TestPanelOffAtTheFace(t *testing.T) {
	if !alone(t) {
		return
	}
	r, p, panel, sim := newFaceRig(t)
	hangup := r.row(0)
	t0 := time.Now()
	r.do(func() { r.c.Touch("down", 120, 60, &hangup, t0) })
	p.read(true)
	r.proxIs(proxNear)
	r.do(func() { r.c.Touch("up", 120, 60, nil, t0.Add(100*time.Millisecond)) })
	r.noAction()
	r.panelIs(panel, sim, false)
	var off, locked bool
	var why string
	var sent, more int
	r.do(func() {
		r.c.lock.pin, r.c.lock.prefs.Grace = true, 0
		r.c.lastKey = r.c.now().Add(-time.Hour)
		r.c.screen.active = r.c.lastKey
		r.c.checkScreen()
		r.c.lockTick()
		off, locked = r.c.ScreenOff(), r.c.locked()
		_, why = r.c.nextSleep()
		r.c.lock.pin = false
		sent = r.c.gui.Stats().Frames
		r.c.Layout(nil)
		_ = r.c.gui.Push()
		more = r.c.gui.Stats().Frames - sent
	})
	if off || locked || why != "screen on" || more != 0 {
		t.Fatalf("at the face an hour without a key: screen off %v, locked %v, no suspend for %q, %d frames sent", off, locked, why, more)
	}
	t0 = time.Now()
	r.do(func() {
		r.c.Touch("down", 120, 60, &hangup, t0)
		r.c.Touch("up", 120, 60, nil, t0.Add(100*time.Millisecond))
	})
	r.noAction()
	p.read(false)
	r.proxIs(proxFar)
	r.panelIs(panel, sim, true)
	r.do(func() {
		r.c.checkScreen()
		off = r.c.ScreenOff()
		r.c.Layout(nil)
		_ = r.c.gui.Push()
		more = r.c.gui.Stats().Frames - sent
	})
	if off || more != 1 {
		t.Fatalf("away from the face: screen off %v, %d frames sent, want on and 1", off, more)
	}
	p.read(true)
	r.panelIs(panel, sim, false)
	r.do(func() {
		r.c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "ended", Reason: "remote"})
	})
	r.sensing(p, false, 1, 1)
	r.panelIs(panel, sim, true)
}

// The sensor failing or stopped lights the panel at the face: an error
// reading, the call's sound going to the speaker. Its next reading near,
// or its first on the earpiece again, darkens it again. Before, the panel
// never went off.
func TestPanelAtTheFaceOnWithoutTheSensor(t *testing.T) {
	if !alone(t) {
		return
	}
	r, p, panel, sim := newFaceRig(t)
	p.read(true)
	r.panelIs(panel, sim, false)
	p.ch <- sensor.ProximityReading{Err: errors.New("sensor program: EOF")}
	r.proxIs(proxUnknown)
	r.panelIs(panel, sim, true)
	p.read(true)
	r.proxIs(proxNear)
	r.panelIs(panel, sim, false)
	r.do(func() { r.c.callRouted(ui.RouteSpeaker) })
	r.sensing(p, false, 1, 1)
	r.panelIs(panel, sim, true)
	r.do(func() { r.c.callRouted(ui.RouteEarpiece) })
	r.sensing(p, true, 2, 1)
	p.read(true)
	r.panelIs(panel, sim, false)
}

// At the face the power key lights the panel and the call goes on, the
// sensor's near ignored until it reads again (as Android's); where Power
// key ends call is on it hangs up, the panel staying dark; held, it opens
// the power menu on a lit panel. Before, the panel never went off.
func TestPowerKeyAtTheFace(t *testing.T) {
	if !alone(t) {
		return
	}
	r, p, panel, sim := newFaceRig(t)
	r.do(func() { r.c.cfg.SKU, r.c.powerKey = fajitaSKU, true })
	p.read(true)
	r.panelIs(panel, sim, false)
	r.do(func() { r.c.PowerKey(false) })
	r.noAction()
	r.proxIs(proxUnknown)
	r.panelIs(panel, sim, true)
	r.sensing(p, true, 1, 0)
	p.read(false)
	r.proxIs(proxFar)
	p.read(true)
	r.panelIs(panel, sim, false)
	r.do(func() {
		if err := r.c.settingsSet(ui.SettingPowerEndsCall, 1); err != nil {
			t.Error(err)
		}
		r.c.PowerKey(false)
	})
	r.action("hangup hangup")
	r.stillDark(panel, sim)
	var menu bool
	r.do(func() { r.c.PowerKey(true); _, menu = powerMenu(r.c) })
	if !menu {
		t.Fatal("held at the face, the power key opened no power menu")
	}
	r.panelIs(panel, sim, true)
}

// At the face a volume key sets the volume and leaves the panel dark, and
// touch is not woken. Before, the panel stayed on at the face.
func TestVolumeKeyAtTheFace(t *testing.T) {
	if !alone(t) {
		return
	}
	r, p, panel, sim := newFaceRig(t)
	p.read(true)
	r.panelIs(panel, sim, false)
	var vol float64
	var woke bool
	r.do(func() {
		r.c.settings.RingVolume = 0.5
		r.c.Press(Named(KeyVolUp))
		vol, woke = r.c.settings.RingVolume, r.c.callTouchWoken()
	})
	if vol != 0.6 || woke {
		t.Fatalf("a volume key at the face: volume %v (want 0.6), touch woken %v", vol, woke)
	}
	r.stillDark(panel, sim)
}

// A screen gone off in a call at the ear (the power key) and woken at the
// face comes on with its panel dark, and the key that woke it does what
// it does on a lit screen: a volume key sets the volume. The power key
// lights it. Before, the key only lit the panel at the face.
func TestWokenAtTheFace(t *testing.T) {
	if !alone(t) {
		return
	}
	r, p, panel, sim := newFaceRig(t)
	r.do(func() { r.c.PowerKey(false) })
	if off := settled(t, r.c, panel, sim, 3*time.Second); !off {
		t.Fatal("the power key did not turn the screen off")
	}
	p.read(true)
	r.proxIs(proxNear)
	var vol float64
	var off bool
	r.do(func() {
		r.c.settings.RingVolume = 0.5
		r.c.Press(Named(KeyVolDown))
		vol, off = r.c.settings.RingVolume, r.c.ScreenOff()
	})
	if vol != 0.4 || off {
		t.Fatalf("a volume key at the face with the screen off: volume %v (want 0.4), screen off %v", vol, off)
	}
	r.stillDark(panel, sim)
	r.do(func() { r.c.PowerKey(false) })
	r.proxIs(proxUnknown)
	r.panelIs(panel, sim, true)
}
