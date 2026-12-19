package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

// e2eFajitaEnv set, TestHangUpOnThe6T's child runs the case.
const e2eFajitaEnv = "KARIO_E2E_FAJITA"

// hangUpStep is a step of the selftest's case of Hang up in every state of
// a call, and of no other: the one keeping a call dialling. dialInCallStep
// is one of the case of a second number typed in a call, and of no other.
const (
	hangUpStep     = "tel slow 0 900 0 6000"
	dialInCallStep = "wait › 10010▏"
)

// The selftest's cases of Hang up in every state of a call and of a
// second number typed in a call, as on the OnePlus 6T: its sku.json as
// tools/sku.py writes it into the image (oneplus-fajita-t9: its panel,
// scale 4.5, a touchscreen, no keys of its own, no proximity sensor),
// phone-paint laying the pages out on that panel and saying what each tap
// came down on, the dialer and phone-telephonyd on its simulated modem.
// Report 017 §9.1: on the 6T a call answered and one ringing out ended
// only as the other party's; report 018 §4.3: in a call nothing but Hang
// up took a touch, and the on-screen keypad never showed.
func TestHangUpOnThe6T(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end stack skipped in -short mode")
	}
	if os.Getenv(e2eFajitaEnv) != "" {
		hangUpOnThe6T(t)
		return
	}
	go stagedPrefix()
	t.Parallel()
	prefix, err := stagedPrefix()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(prefix), "run-"+t.Name())
	r := runChild(t, nil, e2eFajitaEnv+"=1", e2ePrefixEnv+"="+prefix, e2eRunFileEnv+"="+file)
	reapChild(file)
	r.report(t)
}

func hangUpOnThe6T(t *testing.T) {
	paint := prebuilt.Paint(t)
	sku := fajitaImageSKU(t)
	dev, ok := sku.SKUDevice()
	if !ok || dev.Width != 1080 || dev.Scale != 4.5 || !dev.Touch {
		t.Fatalf("the 6T's form factor: %+v", dev)
	}
	c, _ := e2eStackWith(t, func(_ string, cfg *Config) { cfg.SKU = sku })
	w, err := WatchRenderer(c, dev, paint, "", "--headless", "--snap-dir", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.G.Close() })
	boot, _, _ := strings.Cut(SelftestScript, "\n"+partMark)
	var out strings.Builder
	r := &Runner{C: c, GUI: w.G, Watch: w, Out: &out, Scale: raceScale}
	if !r.Run(boot + "\nat sys.idle 5000\n" + selftestCase(t, hangUpStep) + selftestCase(t, dialInCallStep)) {
		t.Fatalf("on the 6T:\n%s", out.String())
	}
	if len(r.Cases) != 2 || r.Cases[0].Status != "PASS" || r.Cases[1].Status != "PASS" {
		t.Fatalf("the cases did not pass on the 6T:\n%s", out.String())
	}
	if w, h := r.touchSize(); w != 240 || h < 480 {
		t.Fatalf("touched a frame of %vx%v, not the 6T's", w, h)
	}
	t.Log("\n" + out.String())
}

// e2eProxFarEnv set, TestProximityHangUpOnTheEmulator's child runs the
// case.
const e2eProxFarEnv = "KARIO_E2E_PROX_FAR"

// proxFarStep is a step of the selftest's case of Hang up held with a
// proximity sensor reading far, and of no other.
const proxFarStep = "prox far"

// farProx is a proximity sensor that reads far as it is started, as the
// emulator's fake sensors HAL does, and a phone held away from the face.
type farProx struct{ *fakeProx }

func (f farProx) Start() {
	f.fakeProx.Start()
	f.read(false)
}

// The selftest's case of Hang up held with a proximity sensor reading far,
// as on the emulator's image, where it runs (the developer machine has no
// sensors HAL and skips it): qemu-t9's sku.json as tools/sku.py writes it
// into the image (bar-t9 with a touchscreen), a sensor reading far in
// place of the fake HAL's, phone-paint, the dialer and phone-telephonyd on
// its simulated modem; each call, connected and on hold, ended by
// telephonyd as hung up on the phone (tel ended hangup). Night pass 476:
// on the emulator the hold opened Hang up's Options and the call went on.
func TestProximityHangUpOnTheEmulator(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end stack skipped in -short mode")
	}
	if os.Getenv(e2eProxFarEnv) != "" {
		proximityHangUpOnTheEmulator(t)
		return
	}
	go stagedPrefix()
	t.Parallel()
	prefix, err := stagedPrefix()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(prefix), "run-"+t.Name())
	r := runChild(t, nil, e2eProxFarEnv+"=1", e2ePrefixEnv+"="+prefix, e2eRunFileEnv+"="+file)
	reapChild(file)
	r.report(t)
}

func proximityHangUpOnTheEmulator(t *testing.T) {
	paint := prebuilt.Paint(t)
	sku := imageSKU(t, "qemu-t9")
	dev, ok := sku.SKUDevice()
	if !ok || !dev.Touch {
		t.Fatalf("the emulator's form factor: %+v", dev)
	}
	p := farProx{newFakeProx()}
	t.Cleanup(p.Close)
	c, _ := e2eStackWith(t, func(_ string, cfg *Config) { cfg.SKU = sku })
	// The Runner runs the loop (onLoop would wait for ever): until it
	// does, nothing else touches the Shell.
	c.useProximity(p)
	w, err := WatchRenderer(c, dev, paint, "", "--headless", "--snap-dir", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.G.Close() })
	sensed := selftestCase(t, proxFarStep)
	held := strings.Replace(sensed, "\nrequire-hal-sensors\n", "\n", 1)
	if held == sensed {
		t.Fatal("the case does not ask for the sensors HAL")
	}
	boot, _, _ := strings.Cut(SelftestScript, "\n"+partMark)
	var out strings.Builder
	r := &Runner{C: c, GUI: w.G, Watch: w, Out: &out, Scale: raceScale}
	if !r.Run(boot + "\nat sys.idle 5000\n" + held) {
		t.Fatalf("on the emulator's form, the sensor reading far:\n%s", out.String())
	}
	if len(r.Cases) != 1 || r.Cases[0].Status != "PASS" {
		t.Fatalf("the case did not pass:\n%s", out.String())
	}
	t.Log("\n" + out.String())
}

// fajitaImageSKU is the 6T's sku.json as tools/sku.py writes it into the
// image, as the developer machine simulates it (imageSKU).
func fajitaImageSKU(t *testing.T) SKU { return imageSKU(t, "oneplus-fajita-t9") }

// imageSKU is SKU id's sku.json as tools/sku.py writes it into the image,
// as the developer machine simulates it (SimulatedSKU): its screen and its
// input. The rest names the phone's hardware, which the stack's services
// here stand in for.
func imageSKU(t *testing.T, id string) SKU {
	t.Helper()
	gen := `import json, os, sys; sys.path.insert(0, os.path.dirname(sys.argv[1])); import sku; print(json.dumps(sku.sku_json(sku.resolve(sys.argv[2]))))`
	raw, err := exec.Command("python3", "-c", gen, "../tools/sku.py", id).Output()
	if err != nil {
		t.Fatalf("tools/sku.py: %v", err)
	}
	p := filepath.Join(t.TempDir(), "sku.json")
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := SimulatedSKU(p)
	if err != nil {
		t.Fatal(err)
	}
	return SKU{Device: s.Device, Width: s.Width, Height: s.Height, Scale: s.Scale, Keypad: s.Keypad, Touch: s.Touch, PowerKey: s.PowerKey}
}

// selftestCase is the selftest's case that has the step: its lines from
// its name up to the next case or part.
func selftestCase(t *testing.T, step string) string {
	t.Helper()
	lines := strings.Split(SelftestScript, "\n")
	at := slices.Index(lines, step)
	if at < 0 {
		t.Fatalf("the selftest has no step %q", step)
	}
	i := at
	for i > 0 && !strings.HasPrefix(lines[i], "== ") {
		i--
	}
	end := len(lines)
	if n := slices.IndexFunc(lines[at:], func(l string) bool { return strings.HasPrefix(l, "== ") || strings.HasPrefix(l, partMark) }); n >= 0 {
		end = at + n
	}
	return strings.Join(lines[i:end], "\n") + "\n"
}

// callRigScreen is a call screen as the dialer's: Hang up focused, the
// page's hangup action (the end key's).
var callRigScreen = ui.Screen{ID: "call", Title: "Call", Focus: "hangup", Right: "new",
	Actions: []ui.Action{{ID: ui.ActionHangup, Label: "Hang up"}, {ID: "new", Label: "New"}},
	Body:    []ui.Node{{Kind: ui.KindItem, ID: "hangup", Title: "Hang up", Actions: []ui.Action{{ID: ui.ActionHangup, Label: "Hang up", Primary: true}}}}}

// inCall: a call connected on the earpiece.
func (r *touchRig) inCall() {
	_ = r.c.onLoop(func() error {
		r.c.cells = map[string]ui.TelCall{"1": {ID: "1", State: "active"}}
		return nil
	})
}

var softHit = TouchHit{Area: "soft", Soft: 2}

// unreadSensor: the phone has a proximity sensor (its board lists one)
// that has not read in the call: touch at the ear is off until woken.
func (r *touchRig) unreadSensor() { r.do(func() { r.c.screen.hasProx = true }) }

// In a call at the ear, on a phone whose proximity sensor has not read, a
// touch presses nothing, but a volume key wakes touch instead of changing
// the volume, and says so; the next tap counts (report 008 §1.2: on the
// 6T, without a keyboard, three calls could only be ended by the far
// side).
func TestVolumeKeyWakesTouchInACall(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch")
	r.unreadSensor()
	r.inCall()
	r.tap(230, 310, softHit)
	r.noAction()
	var vol, after float64
	var toast string
	_ = r.c.onLoop(func() error {
		vol = r.c.settings.RingVolume
		r.c.Press(Named(KeyVolUp))
		after = r.c.settings.RingVolume
		if r.c.toast != nil {
			toast = r.c.toast.body
		}
		return nil
	})
	if toast != tr.T("Touch on for %d s", 10) || after != vol {
		t.Fatalf("the volume key: toast %q, ring volume %v then %v", toast, vol, after)
	}
	r.tap(230, 310, softHit)
	r.action("a new")
}

// At the ear a tap on Hang up hangs up in every state of the call, on the
// page's button and on the middle soft key that presses it; held still up
// to callHoldMax too. Moved, or held as long as a cheek rests, it does
// not, and the other touches still count for nothing (report 017 §9.1: on
// the 6T neither a call answered nor one ringing out could be hung up).
func TestHangUpTakesATapAtTheEar(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch")
	r.unreadSensor()
	r.push(callRigScreen)
	mid := TouchHit{Area: "soft", Soft: 1}
	t0 := time.Now()
	press := func(hit TouchHit, d time.Duration, move float64) {
		_ = r.c.onLoop(func() error {
			r.c.Touch("down", 120, 60, &hit, t0)
			r.c.Touch("up", 120+move, 60, nil, t0.Add(d))
			return nil
		})
	}
	for _, state := range []string{"dialing", "alerting", "active", "held"} {
		_ = r.c.onLoop(func() error {
			r.c.cells = map[string]ui.TelCall{"1": {ID: "1", State: state}}
			r.c.callTouch.until = time.Time{}
			return nil
		})
		r.tap(10, 310, TouchHit{Area: "soft", Soft: 0})
		r.noAction()
		r.tap(120, 60, r.row(0))
		r.action("hangup hangup")
		r.tap(120, 310, mid)
		r.action("hangup hangup")
		var woken bool
		_ = r.c.onLoop(func() error { woken = r.c.callTouchWoken(); return nil })
		if woken {
			t.Fatalf("%s: tapping Hang up woke the other touches", state)
		}
	}
	press(r.row(0), 2*time.Second, 0)
	r.action("hangup hangup")
	press(r.row(0), 200*time.Millisecond, 3*touchSlop)
	r.noAction()
	press(r.row(0), callHoldMax+time.Second, 0)
	r.noAction()
}

// The power key hangs up a call only where Power key ends call is set, as
// Android's "Power button ends call", off by default on the 6T too: a
// press turns the screen off and the call goes on. Set, a press with the
// screen on hangs up the call screen's call and leaves the screen on; with
// the screen off a press only lights it.
func TestPowerKeyEndsACallWhereSet(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch")
	r.push(callRigScreen)
	r.inCall()
	var off bool
	_ = r.c.onLoop(func() error {
		r.c.cfg.SKU = fajitaSKU
		r.c.powerKey = true
		r.c.PowerKey(false)
		off = r.c.ScreenOff()
		return nil
	})
	r.noAction()
	if !off {
		t.Fatal("unset, the power key did not turn the screen off")
	}
	_ = r.c.onLoop(func() error {
		if err := r.c.settingsSet(ui.SettingPowerEndsCall, 1); err != nil {
			t.Error(err)
		}
		r.c.PowerKey(false)
		off = r.c.ScreenOff()
		return nil
	})
	r.noAction()
	if off {
		t.Fatal("the power key did not light the screen")
	}
	_ = r.c.onLoop(func() error { r.c.PowerKey(false); off = r.c.ScreenOff(); return nil })
	r.action("hangup hangup")
	if off {
		t.Fatal("the screen went off as the call was hung up")
	}
}

// A touch at the ear keeps the screen no longer on; a finger held still
// for a second and lifted wakes touch, one held as long as a cheek rests,
// or moved, does not.
func TestHoldWakesTouchInACall(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch")
	r.unreadSensor()
	r.inCall()
	t0 := time.Now()
	held := func(d time.Duration, move float64) (woke, kept bool) {
		_ = r.c.onLoop(func() error {
			r.c.callTouch.until = time.Time{}
			before := r.c.lastKey
			r.c.Touch("down", 230, 310, &softHit, t0)
			kept = !r.c.lastKey.Equal(before)
			r.c.Touch("up", 230+move, 310, nil, t0.Add(d))
			woke = r.c.callTouchWoken()
			return nil
		})
		return woke, kept
	}
	hold := time.Duration(0)
	_ = r.c.onLoop(func() error { hold = r.c.callTouchHold(); return nil })
	if hold != callHoldMin {
		t.Fatalf("held %v to wake touch, want %v (the long press is shorter)", hold, callHoldMin)
	}
	for _, c := range []struct {
		d    time.Duration
		move float64
		want bool
	}{{300 * time.Millisecond, 0, false}, {hold + 200*time.Millisecond, 0, true}, {callHoldMax + time.Second, 0, false}, {hold + 200*time.Millisecond, 3 * touchSlop, false}} {
		woke, kept := held(c.d, c.move)
		if woke != c.want || kept {
			t.Errorf("held %v, moved %v px: woke %v (want %v), the screen kept on %v", c.d, c.move, woke, c.want, kept)
		}
	}
	r.noAction()
	held(hold+200*time.Millisecond, 0)
	r.tap(230, 310, softHit)
	r.action("a new")
}

// Woken touch stays on while touches come and goes off callTouchAwake
// after the last; then a tap presses nothing again.
func TestWokenTouchGoesOffAgain(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch")
	r.unreadSensor()
	r.inCall()
	_ = r.c.onLoop(func() error {
		r.c.Press(Named(KeyVolDown))
		r.c.callTouch.until = time.Now().Add(time.Second)
		return nil
	})
	r.tap(230, 310, softHit)
	r.action("a new")
	var left time.Duration
	_ = r.c.onLoop(func() error { left = time.Until(r.c.callTouch.until); return nil })
	if left < callTouchAwake-time.Second {
		t.Fatalf("a touch left woken touch %v, want about %v", left, callTouchAwake)
	}
	_ = r.c.onLoop(func() error {
		r.c.callTouch.until = time.Now().Add(-time.Millisecond)
		r.c.callTouchDue(r.c.callTouch.n)
		return nil
	})
	r.tap(230, 310, softHit)
	r.noAction()
}

// With the call's sound off the earpiece (the speaker) touches count; back
// on the earpiece they do not. A proximity sensor's word, where one is
// read, goes before the wake: away from the face they count, near it not
// even after a volume key. The next call starts on the earpiece again.
func TestTouchInACallOffTheEar(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch")
	r.unreadSensor()
	r.inCall()
	do := func(f func()) { _ = r.c.onLoop(func() error { f(); return nil }) }
	do(func() { r.c.callRouted(ui.RouteSpeaker) })
	r.tap(230, 310, softHit)
	r.action("a new")
	do(func() { r.c.callRouted(ui.RouteEarpiece) })
	r.tap(230, 310, softHit)
	r.noAction()
	do(func() { r.c.setProximity(false) })
	r.tap(230, 310, softHit)
	r.action("a new")
	do(func() { r.c.setProximity(true); r.c.Press(Named(KeyVolUp)) })
	r.tap(230, 310, softHit)
	r.noAction()
	do(func() {
		r.c.callTouch.prox = proxUnknown
		r.c.callRouted(ui.RouteSpeaker)
		r.c.cells = nil
		r.c.callTouchEnded()
		r.c.cells = map[string]ui.TelCall{"2": {ID: "2", State: "dialing"}}
	})
	r.tap(230, 310, softHit)
	r.noAction()
}

// callHideScreen is a call screen as the dialer's: Hang up focused, the
// right soft key Minimize (ui.ActionHide).
var callHideScreen = ui.Screen{ID: "call", Title: "Call", Focus: "hangup", Right: ui.ActionHide,
	Actions: []ui.Action{{ID: ui.ActionHangup, Label: "Hang up"}, {ID: ui.ActionHide, Label: "Minimize"}},
	Body:    []ui.Node{{Kind: ui.KindItem, ID: "hangup", Title: "Hang up", Actions: []ui.Action{{ID: ui.ActionHangup, Label: "Hang up", Primary: true}}}}}

// Report 018 §4.3: the 6T reads no proximity sensor, and the Shell took
// its every call as at the ear for good: Minimize did nothing and no
// other number could be dialled. A phone without one has no ear check: in
// a call on the earpiece a tap on the dial pad under a number field and
// on Minimize counts. With a sensor reading near nothing counts; with one
// not read yet in the call touch is off until woken, as before.
func TestTouchInACallWithoutAProximitySensor(t *testing.T) {
	if !alone(t) {
		return
	}
	for _, c := range []struct {
		sensor string
		counts bool
	}{{"none", true}, {"near", false}, {"unread", false}} {
		r := keypadRig(t)
		r.focusOn(2)
		var p *fakeProx
		switch c.sensor {
		case "near":
			p = newFakeProx()
			t.Cleanup(p.Close)
			r.do(func() { r.c.useProximity(p) })
		case "unread":
			r.unreadSensor()
		}
		r.do(func() { r.c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "active"}) })
		if p != nil {
			p.read(true)
			r.proxIs(proxNear)
		}
		r.keys("1", "5", "2")
		if got, want := r.value("tel"), map[bool]string{true: "152"}[c.counts]; got != want {
			t.Errorf("proximity sensor %s: the dial pad typed %q, want %q", c.sensor, got, want)
		}
		r.push(callHideScreen)
		var front bool
		r.do(func() { front = r.c.fg == r.a })
		if !front {
			t.Fatalf("proximity sensor %s: the call screen's app is not in front", c.sensor)
		}
		r.tap(230, 310, softHit)
		r.idle()
		r.do(func() { front = r.c.fg == r.a })
		if front == c.counts {
			t.Errorf("proximity sensor %s: a tap on Minimize left the call screen in front %v", c.sensor, front)
		}
	}
}

// On a phone without a proximity sensor Hang up hangs up a call on the
// earpiece as at the ear: a tap on it or on the middle soft key, held
// still past the long press too (no Options for it), not held as long as
// a cheek rests. The rest is as outside a call: the left soft key opens
// the options, a volume key sets the volume and wakes nothing, a long
// press is the one set. Before, nothing but Hang up counted.
func TestHangUpWithoutAProximitySensor(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch")
	r.push(callRigScreen)
	r.inCall()
	hangup, mid := r.row(0), TouchHit{Area: "soft", Soft: 1}
	t0 := time.Now()
	press := func(d time.Duration) {
		r.do(func() {
			r.c.Touch("down", 120, 60, &hangup, t0)
			r.c.Touch("up", 120, 60, nil, t0.Add(d))
		})
	}
	r.tap(120, 60, hangup)
	r.action("hangup hangup")
	r.tap(120, 310, mid)
	r.action("hangup hangup")
	press(2 * time.Second)
	r.action("hangup hangup")
	press(callHoldMax + time.Second)
	r.noAction()
	r.tap(10, 310, TouchHit{Area: "soft", Soft: 0})
	r.noAction()
	var menu, woke bool
	var toast string
	var long, set time.Duration
	r.do(func() {
		menu = r.c.topOverlay() != nil
		r.c.Press(Named(KeyEsc))
		r.c.Press(Named(KeyVolUp))
		woke, long, set = r.c.callTouchWoken(), r.c.longPress(), r.c.touchLong()
		if r.c.toast != nil {
			toast = r.c.toast.body
		}
	})
	if !menu {
		t.Error("the left soft key opened no options")
	}
	if woke || toast == tr.T("Touch on for %d s", 10) {
		t.Errorf("a volume key woke touch (toast %q)", toast)
	}
	if long != set {
		t.Errorf("a long press in the call takes %v, want the one set, %v", long, set)
	}
}

// The call screen's lines: the power key where it hangs up, and whether
// touch works (only where the renderer reads a touchscreen, and the
// phone has a proximity sensor: without one touch works as outside a
// call, and the screen says nothing of it).
func TestCallHint(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch")
	r.inCall()
	power, off := tr.T("Press the power key to hang up"), tr.T("At the ear only Hang up takes a touch: press a volume key, or hold the screen for a second, for the rest")
	on := tr.T("Touch is on until %d s after the last touch", 10)
	hint := func(f func()) string {
		var h string
		_ = r.c.onLoop(func() error { f(); h = r.c.callHint(); return nil })
		return h
	}
	if h := hint(func() { r.c.cfg.SKU, r.c.powerKey = fajitaSKU, true }); h != "" {
		t.Errorf("the 6T (no proximity sensor) at the ear: %q", h)
	}
	if h := hint(func() { _ = r.c.settingsSet(ui.SettingPowerEndsCall, 1); r.c.Press(Named(KeyVolUp)) }); h != power {
		t.Errorf("the 6T, Power key ends call on, a volume key pressed: %q", h)
	}
	if h := hint(func() { r.c.screen.hasProx = true }); h != power+"\n"+off {
		t.Errorf("a proximity sensor not read yet, at the ear: %q", h)
	}
	if h := hint(func() { r.c.Press(Named(KeyVolUp)) }); h != power+"\n"+on {
		t.Errorf("touch woken: %q", h)
	}
	if h := hint(func() { r.c.callRouted(ui.RouteSpeaker) }); h != power {
		t.Errorf("on the speaker: %q", h)
	}
	if h := hint(func() { _ = r.c.settingsSet(ui.SettingPowerEndsCall, 0); r.c.callRouted(ui.RouteEarpiece) }); strings.Contains(h, power) {
		t.Errorf("the power key set not to hang up: %q", h)
	}
	if h := hint(func() { _ = r.c.settingsSet(ui.SettingPowerEndsCall, 1); r.c.powerKey = false }); h == "" || strings.Contains(h, power) {
		t.Errorf("no power key of its own (the end key is it): %q", h)
	}
	deaf := newTouchRig(t)
	deaf.unreadSensor()
	deaf.inCall()
	var h string
	_ = deaf.c.onLoop(func() error { h = deaf.c.callHint(); return nil })
	if h != "" {
		t.Errorf("no touchscreen, no power key: %q", h)
	}
}

// Power key ends call is off until set, on every phone (the 6T, with no
// proximity sensor and no keypad of its own, too), as Android's; Settings
// sees it where the board has a power key of its own. Set off, the power
// key turns the screen off in a call as anywhere.
func TestPowerEndsCallSetting(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch")
	r.push(callRigScreen)
	r.inCall()
	for _, sku := range []SKU{{}, fajitaSKU, {Keypad: "hid", Proximity: true}, {Keypad: "t9-v1"}} {
		var got bool
		_ = r.c.onLoop(func() error { r.c.cfg.SKU = sku; got = r.c.powerEndsCall(); return nil })
		if got {
			t.Errorf("keypad %q, proximity %v: on unset", sku.Keypad, sku.Proximity)
		}
	}
	var shown, hidden bool
	var on any
	_ = r.c.onLoop(func() error {
		r.c.cfg.SKU = SKU{Keypad: "t9-v1"}
		_, hidden = r.c.settingsGet()[ui.SettingPowerEndsCall]
		r.c.powerKey = true
		if err := r.c.settingsSet(ui.SettingPowerEndsCall, 1); err != nil {
			t.Error(err)
		}
		on, shown = r.c.settingsGet()[ui.SettingPowerEndsCall]
		return nil
	})
	if hidden || !shown || on != true {
		t.Fatalf("settings.get: without a power key %v, with one %v (%v)", hidden, shown, on)
	}
	var off bool
	_ = r.c.onLoop(func() error {
		_ = r.c.settingsSet(ui.SettingPowerEndsCall, 0)
		r.c.PowerKey(false)
		off = r.c.ScreenOff()
		return nil
	})
	r.noAction()
	if !off {
		t.Fatal("set off, the power key did not turn the screen off")
	}
}
