package chargercmd

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/shell"
)

type fakeLooks struct{ contrast bool }

func (fakeLooks) Clock(t time.Time) string { return t.Format("15:04") }
func (fakeLooks) Date(t time.Time) string  { return t.Format("Jan 2") }
func (fakeLooks) Theme() string            { return "light" }
func (l fakeLooks) Contrast() bool         { return l.contrast }

// fakeScreen keeps what the charger showed, and the screen's changes in
// order ("on", "off").
type fakeScreen struct {
	frames  []shell.Frame
	changes []string
}

func (s *fakeScreen) Frame(f shell.Frame) { s.frames = append(s.frames, f) }
func (s *fakeScreen) Screen(on bool)      { s.changes = append(s.changes, onOff(on)) }

func (s *fakeScreen) last(t *testing.T) shell.Frame {
	t.Helper()
	if len(s.frames) == 0 {
		t.Fatal("no frame drawn")
	}
	return s.frames[len(s.frames)-1]
}

type rig struct {
	c    *charger
	scr  *fakeScreen
	acts []string
	fail error
	t0   time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	prev := i18n.Lang()
	i18n.SetLang(i18n.English)
	t.Cleanup(func() { i18n.SetLang(prev) })
	r := &rig{scr: &fakeScreen{}, t0: time.Date(2026, 11, 26, 7, 30, 0, 0, time.UTC)}
	r.c = &charger{looks: fakeLooks{}, screen: r.scr, log: func(string, ...any) {},
		act: func(what string) error {
			r.acts = append(r.acts, what)
			return r.fail
		}}
	return r
}

func (r *rig) at(d time.Duration) time.Time { return r.t0.Add(d) }

var plugged = power.Supply{Level: 47, Charging: true, Source: power.USB}

// plain is a gauge that says nothing besides the level.
var plain power.Gauge

func TestStartShowsTheBatteryAndGoesDark(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), plugged, true, plain)
	f := r.scr.last(t)
	if f.T != "frame" || f.Idle == nil || f.Theme != "light" {
		t.Fatalf("frame %+v", f)
	}
	if f.Status.Battery != 47 || !f.Status.Charging || !f.Status.Percent {
		t.Errorf("status %+v, want 47%% charging with the percentage", f.Status)
	}
	if got := strings.Join(f.Idle.Lines, "|"); got != "Charging, 47%" || f.Idle.Hint != "Hold the power key to start" {
		t.Errorf("lines %q hint %q", got, f.Idle.Hint)
	}
	if f.Idle.Time != "07:30" || f.Idle.Date != "Nov 26" {
		t.Errorf("time %q date %q", f.Idle.Time, f.Idle.Date)
	}
	if !r.c.on || len(r.scr.changes) != 1 || r.scr.changes[0] != "on" {
		t.Fatalf("screen %v, changes %v", r.c.on, r.scr.changes)
	}
	r.c.tick(r.at(screenTime - time.Millisecond))
	if !r.c.on {
		t.Fatal("dark before screenTime")
	}
	r.c.tick(r.at(screenTime))
	if r.c.on || strings.Join(r.scr.changes, ",") != "on,off" {
		t.Fatalf("after %s: on %v, changes %v", screenTime, r.c.on, r.scr.changes)
	}
	if len(r.acts) != 0 {
		t.Errorf("acted: %v", r.acts)
	}
}

func TestShortPressTogglesTheScreen(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), plugged, true, plain)
	r.c.tick(r.at(screenTime))
	r.c.key(r.at(10*time.Second), false)
	if !r.c.on {
		t.Fatal("a press did not light the screen")
	}
	// Lit again, it stays lit screenTime from the press.
	r.c.tick(r.at(10*time.Second + screenTime - time.Millisecond))
	if !r.c.on {
		t.Fatal("dark before screenTime after the press")
	}
	r.c.key(r.at(12*time.Second), false)
	if r.c.on || strings.Join(r.scr.changes, ",") != "on,off,on,off" {
		t.Fatalf("a press on a lit screen: on %v, changes %v", r.c.on, r.scr.changes)
	}
	if len(r.acts) != 0 {
		t.Errorf("short presses acted: %v", r.acts)
	}
}

func TestHoldStartsTheSystem(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), plugged, true, plain)
	r.c.tick(r.at(screenTime))
	r.c.key(r.at(20*time.Second), true)
	if fmt.Sprint(r.acts) != "[reboot]" {
		t.Fatalf("acts %v, want a reboot", r.acts)
	}
	if !r.c.on || r.scr.last(t).Idle.Hint != "Starting…" {
		t.Errorf("screen %v, hint %q", r.c.on, r.scr.last(t).Idle.Hint)
	}
	// Leaving, nothing else happens: no press, no timeout, no power-off.
	r.c.key(r.at(21*time.Second), false)
	r.c.supply(r.at(21*time.Second), power.Supply{Level: 47}, true, plain)
	r.c.tick(r.at(40 * time.Second))
	if fmt.Sprint(r.acts) != "[reboot]" || !r.c.on {
		t.Errorf("after the reboot began: acts %v, screen %v", r.acts, r.c.on)
	}
}

// progress is a frame's hold progress, -1 for none.
func progress(f shell.Frame) float64 {
	if f.Idle == nil || f.Idle.Progress == nil {
		return -1
	}
	return *f.Idle.Progress
}

// A press on the dark screen lights it at the key-down (the renderer's
// report of it, power_down), and the hold shows its progress from the
// kernel's key-down: the press that woke the phone, read 700 ms late, is
// at 35% at once. Held for holdToStart, the system starts. Before, the
// screen stayed dark until the release or the hold, counted from the read
// (report 009: the first hold did not start the phone).
func TestPressOnTheDarkScreenShowsTheHoldAndStarts(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), plugged, true, plain)
	r.c.tick(r.at(screenTime))
	down := 10 * time.Second
	r.c.press(r.at(down), 700*time.Millisecond)
	if f := r.scr.last(t); !r.c.on || f.Idle.Hint != "Keep holding to start" || progress(f) != 0.35 {
		t.Fatalf("at the key-down: screen %v, hint %q, progress %v", r.c.on, f.Idle.Hint, progress(f))
	}
	if strings.Join(r.scr.changes, ",") != "on,off,on" {
		t.Errorf("changes %v", r.scr.changes)
	}
	if !r.c.holding() {
		t.Error("not holding")
	}
	for _, c := range []struct {
		at   time.Duration
		want float64
	}{{550 * time.Millisecond, 0.6}, {1250 * time.Millisecond, 0.95}, {1300 * time.Millisecond, 1}} {
		r.c.tick(r.at(down + c.at))
		if got := progress(r.scr.last(t)); got != c.want {
			t.Errorf("%s after the read: progress %v, want %v", c.at, got, c.want)
		}
	}
	r.c.key(r.at(down+1300*time.Millisecond), true)
	if fmt.Sprint(r.acts) != "[reboot]" {
		t.Fatalf("acts %v, want a reboot", r.acts)
	}
	if f := r.scr.last(t); f.Idle.Hint != "Starting…" || progress(f) != -1 || r.c.holding() {
		t.Errorf("after the hold: hint %q, progress %v", f.Idle.Hint, progress(f))
	}
	r.c.press(r.at(down+2*time.Second), 0)
	if f := r.scr.last(t); f.Idle.Hint != "Starting…" || r.c.holding() {
		t.Errorf("a press while starting: hint %q", f.Idle.Hint)
	}
}

// A tap with its key-down reported: on the dark screen the press lit it
// and it stays lit screenTime from the release; on a lit screen the tap
// turns it off, as without the key-down.
func TestTapWithTheKeyDown(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), plugged, true, plain)
	r.c.tick(r.at(screenTime))
	r.c.press(r.at(10*time.Second), 0)
	r.c.key(r.at(10*time.Second+150*time.Millisecond), false)
	f := r.scr.last(t)
	if !r.c.on || f.Idle.Hint != "Hold the power key to start" || progress(f) != -1 || r.c.holding() {
		t.Fatalf("a tap on the dark screen: screen %v, hint %q, progress %v", r.c.on, f.Idle.Hint, progress(f))
	}
	r.c.tick(r.at(10*time.Second + 150*time.Millisecond + screenTime - time.Millisecond))
	if !r.c.on {
		t.Fatal("dark before screenTime after the release")
	}
	r.c.press(r.at(12*time.Second), 0)
	if r.scr.last(t).Idle.Hint != "Keep holding to start" {
		t.Errorf("a press on the lit screen: hint %q", r.scr.last(t).Idle.Hint)
	}
	r.c.key(r.at(12*time.Second+tapMax), false)
	if r.c.on || strings.Join(r.scr.changes, ",") != "on,off,on,off" {
		t.Fatalf("a tap on the lit screen: on %v, changes %v", r.c.on, r.scr.changes)
	}
	if len(r.acts) != 0 {
		t.Errorf("taps acted: %v", r.acts)
	}
}

// Let go before holdToStart: no start, the hint as before, and the screen
// stays lit (screenTime from the release) whether the press lit it or it
// was lit; the next hold starts the system.
func TestHoldLetGoEarly(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), plugged, true, plain)
	r.c.tick(r.at(screenTime))
	r.c.press(r.at(10*time.Second), 0)
	r.c.tick(r.at(11 * time.Second))
	r.c.key(r.at(11*time.Second+500*time.Millisecond), false)
	f := r.scr.last(t)
	if len(r.acts) != 0 || !r.c.on || f.Idle.Hint != "Hold the power key to start" || progress(f) != -1 || r.c.holding() {
		t.Fatalf("let go after 1.5 s from the dark: acts %v, screen %v, hint %q, progress %v", r.acts, r.c.on, f.Idle.Hint, progress(f))
	}
	r.c.press(r.at(13*time.Second), 0)
	r.c.key(r.at(13*time.Second+tapMax+time.Millisecond), false)
	if len(r.acts) != 0 || !r.c.on || r.scr.last(t).Idle.Hint != "Hold the power key to start" {
		t.Fatalf("let go after a tap's time on the lit screen: acts %v, screen %v, hint %q", r.acts, r.c.on, r.scr.last(t).Idle.Hint)
	}
	r.c.tick(r.at(13*time.Second + tapMax + time.Millisecond + screenTime))
	if r.c.on || strings.Join(r.scr.changes, ",") != "on,off,on,off" {
		t.Fatalf("after screenTime: on %v, changes %v", r.c.on, r.scr.changes)
	}
	r.c.press(r.at(30*time.Second), 0)
	r.c.key(r.at(30*time.Second+holdToStart), true)
	if fmt.Sprint(r.acts) != "[reboot]" {
		t.Errorf("the next hold: acts %v", r.acts)
	}
}

// A hold the renderer never ends (its keyboard went away) is forgotten
// when the screen times out; held too low, the start waits as before.
func TestHoldNeverEndedAndTooLow(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), plugged, true, plain)
	r.c.press(r.at(time.Second), 0)
	r.c.tick(r.at(time.Second + screenTime))
	if r.c.on || r.c.holding() {
		t.Fatalf("after screenTime: screen %v, holding %v", r.c.on, r.c.holding())
	}
	if _, why := r.c.sleepPlan(r.at(time.Second + screenTime + sleepAfter)); why != "" {
		t.Errorf("kept awake: %q", why)
	}

	r = newRig(t)
	r.c.begin(r.at(0), power.Supply{Level: 2, Charging: true}, true, plain)
	r.c.press(r.at(time.Second), 0)
	if f := r.scr.last(t); f.Idle.Hint != "Keep holding to start" || f.Idle.Lines[0] != "Charging, 2% - too low to start" {
		t.Fatalf("held at 2%%: line %q, hint %q", f.Idle.Lines[0], f.Idle.Hint)
	}
	r.c.key(r.at(time.Second+holdToStart), true)
	if f := r.scr.last(t); len(r.acts) != 0 || f.Idle.Hint != "Starting at 3%" || progress(f) != -1 {
		t.Errorf("after the hold at 2%%: acts %v, hint %q, progress %v", r.acts, f.Idle.Hint, progress(f))
	}
}

func TestFailedRebootCanBeTriedAgain(t *testing.T) {
	r := newRig(t)
	r.fail = errors.New("no systemctl")
	r.c.begin(r.at(0), plugged, true, plain)
	r.c.key(r.at(time.Second), true)
	if r.c.leaving != "" || r.scr.last(t).Idle.Hint != "Hold the power key to start" {
		t.Fatalf("a failed reboot left leaving %q, hint %q", r.c.leaving, r.scr.last(t).Idle.Hint)
	}
	r.fail = nil
	r.c.key(r.at(2*time.Second), true)
	if fmt.Sprint(r.acts) != "[reboot reboot]" || r.c.leaving != actReboot {
		t.Errorf("acts %v, leaving %q", r.acts, r.c.leaving)
	}
}

func TestUnplugPowersOff(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), plugged, true, plain)
	r.c.tick(r.at(screenTime))
	r.c.supply(r.at(10*time.Second), power.Supply{Level: 47}, true, plain)
	if !r.c.on || r.scr.last(t).Idle.Lines[0] != "Charger unplugged: powering off" || r.scr.last(t).Status.Charging {
		t.Fatalf("unplugged: screen %v, frame %+v", r.c.on, r.scr.last(t))
	}
	// The screen stays on while the phone is about to power off.
	r.c.tick(r.at(10*time.Second + unplugGrace - time.Millisecond))
	if len(r.acts) != 0 || !r.c.on {
		t.Fatalf("before the grace: acts %v, screen %v", r.acts, r.c.on)
	}
	r.c.tick(r.at(10*time.Second + unplugGrace))
	if fmt.Sprint(r.acts) != "[poweroff]" || r.scr.last(t).Idle.Hint != "Powering off…" {
		t.Errorf("acts %v, hint %q", r.acts, r.scr.last(t).Idle.Hint)
	}
}

func TestReplugKeepsCharging(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), plugged, true, plain)
	r.c.supply(r.at(time.Second), power.Supply{Level: 47}, true, plain)
	r.c.supply(r.at(2*time.Second), plugged, true, plain)
	r.c.tick(r.at(time.Second + unplugGrace))
	r.c.tick(r.at(30 * time.Second))
	if len(r.acts) != 0 {
		t.Fatalf("a charger back in time still acted: %v", r.acts)
	}
	if r.c.on || r.scr.last(t).Idle.Lines[0] != "Charging, 47%" {
		t.Errorf("screen %v, line %q", r.c.on, r.scr.last(t).Idle.Lines[0])
	}
}

func TestStartedWithoutChargerPowersOff(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), power.Supply{Level: 30}, true, plain)
	r.c.tick(r.at(unplugGrace))
	if fmt.Sprint(r.acts) != "[poweroff]" {
		t.Errorf("acts %v, want a power-off", r.acts)
	}
}

// A machine without a battery (the emulator without test_power) cannot
// tell a charger gone: it never powers off on its own.
func TestNoBatteryNeverPowersOff(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), power.Supply{}, false, plain)
	r.c.supply(r.at(time.Second), power.Supply{}, false, plain)
	r.c.tick(r.at(time.Minute))
	if len(r.acts) != 0 {
		t.Fatalf("acts %v", r.acts)
	}
	f := r.scr.last(t)
	if f.Idle.Lines[0] != "No battery found" || f.Status.Charging {
		t.Errorf("frame %+v", f)
	}
}

func TestLinesFollowTheBattery(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), plugged, true, plain)
	fast := power.Supply{Level: 60, Charging: true, Source: power.USBPD, Fast: true}
	for _, c := range []struct {
		sup   power.Supply
		gauge power.Gauge
		want  string
	}{
		{fast, plain, "Fast charging, 60%"},
		// At 100% the gauge may still be topping up: only its own Full is full.
		{power.Supply{Level: 100, Charging: true, Source: power.USBPD, Fast: true}, power.Gauge{Status: "Charging"}, "Fast charging, 100%"},
		{power.Supply{Level: 100, Charging: true, Source: power.USB}, power.Gauge{Status: "Full"}, "Full"},
		{power.Supply{Level: 61, Charging: true, Source: power.USB}, plain, "Charging, 61%"},
		{power.Supply{Charging: true, Source: power.USB}, power.Gauge{NoCapacity: true}, "Charging"},
		{fast, power.Gauge{NoCapacity: true}, "Fast charging"},
	} {
		r.c.supply(r.at(time.Second), c.sup, true, c.gauge)
		f := r.scr.last(t)
		if strings.Join(f.Idle.Lines, "|") != c.want || f.Status.Battery != c.sup.Level {
			t.Errorf("%+v %+v: lines %q, battery %d", c.sup, c.gauge, f.Idle.Lines, f.Status.Battery)
		}
	}
	// Dark, a change draws nothing until the screen lights.
	r.c.tick(r.at(time.Second + screenTime))
	n := len(r.scr.frames)
	r.c.supply(r.at(10*time.Second), power.Supply{Level: 62, Charging: true}, true, plain)
	if len(r.scr.frames) != n {
		t.Errorf("drew with the screen off")
	}
	r.c.key(r.at(11*time.Second), false)
	if r.scr.last(t).Status.Battery != 62 {
		t.Errorf("lit: battery %d, want 62", r.scr.last(t).Status.Battery)
	}
}

// The charge current, when the battery reports it, as a size (drivers
// differ in its sign); none once the charger is gone.
func TestChargeCurrentShown(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), plugged, true, power.Gauge{Status: "Charging", Current: 1520400, HasCurrent: true})
	if got := strings.Join(r.scr.last(t).Idle.Lines, "|"); got != "Charging, 47%|1520 mA" {
		t.Errorf("lines %q, want the level and 1520 mA", got)
	}
	r.c.supply(r.at(time.Second), plugged, true, power.Gauge{Current: -799600, HasCurrent: true})
	if got := strings.Join(r.scr.last(t).Idle.Lines, "|"); got != "Charging, 47%|800 mA" {
		t.Errorf("negative current: lines %q", got)
	}
	r.c.supply(r.at(2*time.Second), power.Supply{Level: 47}, true, power.Gauge{Current: -300000, HasCurrent: true})
	if got := strings.Join(r.scr.last(t).Idle.Lines, "|"); got != "Charger unplugged: powering off" {
		t.Errorf("unplugged: lines %q", got)
	}
}

// A hold on a battery below bootMinLevel does not start the system: the
// screen says why, and the system starts once the level is there.
func TestLowBatteryStartsOnceCharged(t *testing.T) {
	r := newRig(t)
	low := power.Supply{Level: 2, Charging: true, Source: power.USB}
	r.c.begin(r.at(0), low, true, plain)
	if f := r.scr.last(t); f.Idle.Lines[0] != "Charging, 2% - too low to start" || f.Idle.Hint != "Hold the power key to start" {
		t.Fatalf("line %q, hint %q", f.Idle.Lines[0], f.Idle.Hint)
	}
	r.c.tick(r.at(screenTime))
	r.c.key(r.at(10*time.Second), true)
	if len(r.acts) != 0 {
		t.Fatalf("started at 2%%: %v", r.acts)
	}
	if f := r.scr.last(t); !r.c.on || f.Idle.Hint != "Starting at 3%" || f.Idle.Lines[0] != "Charging, 2% - too low to start" {
		t.Fatalf("after the hold: screen %v, line %q, hint %q", r.c.on, f.Idle.Lines[0], f.Idle.Hint)
	}
	r.c.tick(r.at(10*time.Second + screenTime))
	r.c.supply(r.at(time.Minute), low, true, plain)
	if len(r.acts) != 0 || r.c.on {
		t.Fatalf("still 2%%: acts %v, screen %v", r.acts, r.c.on)
	}
	r.c.supply(r.at(3*time.Minute), power.Supply{Level: 3, Charging: true, Source: power.USB}, true, plain)
	if fmt.Sprint(r.acts) != "[reboot]" || !r.c.on || r.scr.last(t).Idle.Hint != "Starting…" {
		t.Errorf("at 3%%: acts %v, screen %v, hint %q", r.acts, r.c.on, r.scr.last(t).Idle.Hint)
	}
}

// The gauge's own Critical is too low whatever its percentage says; a
// battery whose level cannot be read is not held back by its 0.
func TestCriticalGaugeIsTooLowAnUnknownLevelIsNot(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), plugged, true, power.Gauge{Critical: true})
	r.c.key(r.at(time.Second), true)
	if len(r.acts) != 0 || r.scr.last(t).Idle.Lines[0] != "Charging, 47% - too low to start" {
		t.Fatalf("critical: acts %v, line %q", r.acts, r.scr.last(t).Idle.Lines[0])
	}
	r.c.supply(r.at(2*time.Second), plugged, true, plain)
	if fmt.Sprint(r.acts) != "[reboot]" {
		t.Errorf("no longer critical: acts %v", r.acts)
	}

	r = newRig(t)
	r.c.begin(r.at(0), power.Supply{Charging: true}, true, power.Gauge{NoCapacity: true, Critical: true})
	if got := r.scr.last(t).Idle.Lines[0]; got != "Charging - too low to start" {
		t.Errorf("critical without a level: line %q", got)
	}
	r = newRig(t)
	r.c.begin(r.at(0), power.Supply{Charging: true}, true, power.Gauge{NoCapacity: true})
	r.c.key(r.at(time.Second), true)
	if fmt.Sprint(r.acts) != "[reboot]" {
		t.Errorf("no level to read: acts %v, want a reboot", r.acts)
	}
}

// The 6T's bq27411 failing reads of its level while the PMI8998 answers
// (power.Supply.NoLevel; the gauge's capacity fails with it), a fast
// charger in: charger mode keeps showing and going by the last level,
// 47%, with the charger's word, and logs each change once; with no level
// read since it started, it shows no percentage and a 0 holds no start
// back; 2% read before still does. Before, the status bar showed 0%.
func TestAFailedLevelReadKeepsTheLevel(t *testing.T) {
	r := newRig(t)
	var logged []string
	r.c.log = func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
	r.c.begin(r.at(0), plugged, true, plain)
	failed := power.Supply{NoLevel: true, Charging: true, Source: power.USBPD, Fast: true}
	failedGauge := power.Gauge{NoCapacity: true}
	for i := range 3 {
		r.c.supply(r.at(time.Duration(i+1)*time.Second), failed, true, failedGauge)
	}
	if f := r.scr.last(t); f.Status.Battery != 47 || !f.Status.Percent || !f.Status.Charging || f.Idle.Lines[0] != "Fast charging, 47%" || len(r.acts) != 0 {
		t.Fatalf("level not answering: status %+v, line %q, acts %v", f.Status, f.Idle.Lines[0], r.acts)
	}
	r.c.supply(r.at(5*time.Second), power.Supply{Level: 48, Charging: true, Source: power.USB}, true, plain)
	if f := r.scr.last(t); f.Status.Battery != 48 || f.Idle.Lines[0] != "Charging, 48%" {
		t.Errorf("answering again: battery %d, line %q", f.Status.Battery, f.Idle.Lines[0])
	}
	want := "the battery's level does not answer: keeping 47% until it does|the battery's level answers: 48%"
	if got := strings.Join(logged, "|"); got != want {
		t.Errorf("logged %q, want %q", got, want)
	}

	r = newRig(t)
	r.c.begin(r.at(0), failed, true, failedGauge)
	if f := r.scr.last(t); f.Status.Percent || f.Idle.Lines[0] != "Fast charging" {
		t.Errorf("no level read yet: percent %v, line %q", f.Status.Percent, f.Idle.Lines[0])
	}
	r.c.key(r.at(time.Second), true)
	if fmt.Sprint(r.acts) != "[reboot]" {
		t.Errorf("no level read yet: acts %v, want a reboot", r.acts)
	}

	r = newRig(t)
	r.c.begin(r.at(0), power.Supply{Level: 2, Charging: true, Source: power.USB}, true, plain)
	failed.Source, failed.Fast = power.USB, false
	r.c.supply(r.at(time.Second), failed, true, failedGauge)
	r.c.key(r.at(2*time.Second), true)
	if f := r.scr.last(t); len(r.acts) != 0 || f.Idle.Lines[0] != "Charging, 2% - too low to start" {
		t.Errorf("2%% read before: acts %v, line %q", r.acts, f.Idle.Lines[0])
	}
}

// A board on a bench supply (no battery) always starts.
func TestNoBatteryIsNeverTooLow(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), power.Supply{}, false, plain)
	r.c.key(r.at(time.Second), true)
	if fmt.Sprint(r.acts) != "[reboot]" {
		t.Errorf("acts %v, want a reboot", r.acts)
	}
}

// Unplugged while a start waits for the level, the phone powers off.
func TestUnplugWhileWaitingToStartPowersOff(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), power.Supply{Level: 1, Charging: true}, true, plain)
	r.c.key(r.at(time.Second), true)
	r.c.supply(r.at(2*time.Second), power.Supply{Level: 1}, true, plain)
	r.c.tick(r.at(2*time.Second + unplugGrace))
	if fmt.Sprint(r.acts) != "[poweroff]" {
		t.Errorf("acts %v, want a power-off", r.acts)
	}
}

// silent is the QCM6490 phones' battery (qcom_battmgr) before their ADSP
// is up: every property answers EAGAIN, so no level and no charger.
var (
	silent      = power.Supply{NotReady: true}
	silentGauge = power.Gauge{NoCapacity: true}
)

// Charger mode starts before the ADSP that reports the battery: the
// battery is read, not taken for one without a charger; a hold waits for
// its level, and the system starts once it answers at bootMinLevel or
// more. Before, the phone powered off unplugGrace after the start, and a
// hold started the system on a level nobody had read.
func TestBatteryNotAnsweringYet(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), silent, true, silentGauge)
	if f := r.scr.last(t); strings.Join(f.Idle.Lines, "|") != "Reading the battery…" || f.Idle.Hint != "Hold the power key to start" || f.Status.Charging {
		t.Fatalf("lines %q, hint %q, charging %v", f.Idle.Lines, f.Idle.Hint, f.Status.Charging)
	}
	r.c.supply(r.at(unplugGrace), silent, true, silentGauge)
	r.c.tick(r.at(unplugGrace))
	if len(r.acts) != 0 || !r.c.busy() {
		t.Fatalf("not answering: acts %v, busy %v", r.acts, r.c.busy())
	}
	r.c.key(r.at(4*time.Second), true)
	if f := r.scr.last(t); len(r.acts) != 0 || f.Idle.Hint != "Starting at 3%" || f.Idle.Lines[0] != "Reading the battery…" {
		t.Fatalf("held: acts %v, line %q, hint %q", r.acts, f.Idle.Lines[0], f.Idle.Hint)
	}
	r.c.supply(r.at(6*time.Second), power.Supply{Level: 2, Charging: true, Source: power.USBPD, Fast: true}, true, plain)
	if f := r.scr.last(t); len(r.acts) != 0 || f.Idle.Lines[0] != "Charging, 2% - too low to start" {
		t.Fatalf("answered at 2%%: acts %v, line %q", r.acts, f.Idle.Lines[0])
	}
	r.c.supply(r.at(time.Minute), power.Supply{Level: 3, Charging: true, Source: power.USBPD, Fast: true}, true, plain)
	if fmt.Sprint(r.acts) != "[reboot]" || r.scr.last(t).Idle.Hint != "Starting…" {
		t.Errorf("at 3%%: acts %v, hint %q", r.acts, r.scr.last(t).Idle.Hint)
	}
}

// The battery answers with no charger in (it was pulled during the
// boot): the phone powers off as when it starts without one; it does
// even when the answer comes after batteryWait.
func TestBatteryAnswersWithoutACharger(t *testing.T) {
	for _, at := range []time.Duration{5 * time.Second, batteryWait + 10*time.Second} {
		r := newRig(t)
		r.c.begin(r.at(0), silent, true, silentGauge)
		r.c.supply(r.at(at-time.Second), silent, true, silentGauge)
		r.c.supply(r.at(at), power.Supply{Level: 50}, true, plain)
		if f := r.scr.last(t); !r.c.on || f.Idle.Lines[0] != "Charger unplugged: powering off" {
			t.Fatalf("answered at %s: screen %v, line %q", at, r.c.on, f.Idle.Lines[0])
		}
		r.c.tick(r.at(at + unplugGrace))
		if fmt.Sprint(r.acts) != "[poweroff]" {
			t.Errorf("answered at %s: acts %v, want a power-off", at, r.acts)
		}
	}
}

// The ADSP restarts while charging (its battery manager goes down and up
// again): not an unplug.
func TestBatteryStopsAnsweringWhileCharging(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), plugged, true, plain)
	r.c.supply(r.at(10*time.Second), silent, true, silentGauge)
	if f := r.scr.last(t); f.Idle.Lines[0] != "Reading the battery…" {
		t.Errorf("line %q", f.Idle.Lines[0])
	}
	r.c.tick(r.at(10*time.Second + unplugGrace))
	r.c.supply(r.at(20*time.Second), plugged, true, plain)
	r.c.tick(r.at(time.Minute))
	r.c.key(r.at(time.Minute), false)
	if len(r.acts) != 0 || r.scr.last(t).Idle.Lines[0] != "Charging, 47%" {
		t.Errorf("acts %v, line %q", r.acts, r.scr.last(t).Idle.Lines[0])
	}
}

// A battery that never answers (the ADSP's firmware missing): after
// batteryWait it is one without a level, as a gauge that has none: a hold
// waiting for it starts the system, the phone may sleep, and it never
// powers off on its own (it cannot tell a charger gone).
func TestBatteryThatNeverAnswers(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), silent, true, silentGauge)
	r.c.key(r.at(time.Second), true)
	r.c.tick(r.at(time.Second + screenTime))
	if _, why := r.c.sleepPlan(r.at(20 * time.Second)); why != "battery not answering" {
		t.Errorf("sleep plan %q, want awake for the battery", why)
	}
	r.c.supply(r.at(batteryWait-time.Millisecond), silent, true, silentGauge)
	if len(r.acts) != 0 {
		t.Fatalf("before batteryWait: acts %v", r.acts)
	}
	r.c.supply(r.at(batteryWait), silent, true, silentGauge)
	if fmt.Sprint(r.acts) != "[reboot]" {
		t.Fatalf("after batteryWait: acts %v, want the hold's reboot", r.acts)
	}

	r = newRig(t)
	r.c.begin(r.at(0), silent, true, silentGauge)
	r.c.supply(r.at(batteryWait), silent, true, silentGauge)
	r.c.tick(r.at(batteryWait))
	if _, why := r.c.sleepPlan(r.at(batteryWait + sleepAfter)); why != "" || r.c.busy() {
		t.Errorf("after batteryWait: sleep plan %q, busy %v", why, r.c.busy())
	}
	r.c.tick(r.at(10 * time.Minute))
	if len(r.acts) != 0 || r.scr.last(t).Idle.Lines[0] != "Reading the battery…" {
		t.Fatalf("acts %v, line %q", r.acts, r.scr.last(t).Idle.Lines[0])
	}
	r.c.key(r.at(11*time.Minute), true)
	if fmt.Sprint(r.acts) != "[reboot]" {
		t.Errorf("a hold: acts %v, want a reboot", r.acts)
	}
}

// The phone suspends only with the screen off, sleepAfter after the
// screen went off or a key, not while a charger is unplugged or being
// identified, nor just after a wake; the RTC wakes it every refresh, or
// every startRefresh while a start waits.
func TestSleepPlan(t *testing.T) {
	r := newRig(t)
	r.c.begin(r.at(0), plugged, true, plain)
	plan := func(d time.Duration, why string, wake time.Duration) {
		t.Helper()
		w, got := r.c.sleepPlan(r.at(d))
		var want time.Time
		if why == "" {
			want = r.at(d + wake)
		}
		if got != why || !w.Equal(want) {
			t.Errorf("at %s: %q until %v, want %q until %v", d, got, w.Sub(r.t0), why, want.Sub(r.t0))
		}
	}
	plan(time.Second, "screen on", 0)
	r.c.tick(r.at(screenTime))
	plan(screenTime+sleepAfter-time.Millisecond, "screen just off", 0)
	plan(screenTime+sleepAfter, "", refresh)

	// The power key lights it; darkened by the key, the key counts.
	r.c.key(r.at(time.Minute), false)
	plan(time.Minute, "screen on", 0)
	r.c.key(r.at(time.Minute+time.Second), false)
	plan(time.Minute+time.Second+sleepAfter-time.Millisecond, "key", 0)
	plan(time.Minute+time.Second+sleepAfter, "", refresh)

	r.c.supply(r.at(2*time.Minute), power.Supply{Level: 47, Charging: true, Detecting: true}, true, plain)
	plan(2*time.Minute, "charger being identified", 0)
	r.c.supply(r.at(2*time.Minute), plugged, true, plain)
	r.c.woken(r.at(3 * time.Minute))
	plan(3*time.Minute+awakeAfterWake-time.Millisecond, "just woke", 0)
	plan(3*time.Minute+awakeAfterWake, "", refresh)

	// Unplugged, it stays awake to power off.
	r.c.supply(r.at(4*time.Minute), power.Supply{Level: 47}, true, plain)
	r.c.dark(r.at(4 * time.Minute))
	plan(5*time.Minute, "charger unplugged", 0)

	r = newRig(t)
	r.c.begin(r.at(0), power.Supply{Level: 2, Charging: true}, true, plain)
	r.c.key(r.at(time.Second), true)
	r.c.tick(r.at(time.Second + screenTime))
	plan(time.Minute, "", startRefresh)
	r.c.supply(r.at(2*time.Minute), plugged, true, plain)
	plan(2*time.Minute, actReboot, 0)
}

// ownRig is a rig whose renderer draws charger mode's own screen.
func ownRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.c.own = true
	return r
}

// own is the last frame's charger screen; the frame must have nothing of
// the standby or the boot screen: no clock, no status bar, no logo.
func (s *fakeScreen) own(t *testing.T) shell.FrameCharger {
	t.Helper()
	f := s.last(t)
	if f.Charger == nil || f.Idle != nil || f.Boot != nil || f.Status != (shell.FrameStatus{}) {
		t.Fatalf("frame %+v, want charger mode's own screen and nothing else", f)
	}
	return *f.Charger
}

// ownText is a charger screen's words, "|" between them, the warning in
// brackets.
func ownText(c shell.FrameCharger) string {
	s := c.Head
	if c.Warn != "" {
		s += "|[" + c.Warn + "]"
	}
	for _, l := range c.Lines {
		s += "|" + l
	}
	return s + "|" + c.Hint
}

// Charger mode's own screen says at a glance that the phone is off and
// charging, with the battery's level, the charger and its current, and
// what is wrong, in every state the standby screen's lines had; it has no
// clock, no network and no boot logo (the owner, 2026-12-15: it looked
// like the boot and standby screens).
func TestOwnScreenSaysThePhoneIsOff(t *testing.T) {
	fast := power.Supply{Level: 60, Charging: true, Source: power.USBPD, Fast: true}
	current := power.Gauge{Status: "Charging", Current: 1520400, HasCurrent: true}
	for _, c := range []struct {
		name    string
		sup     power.Supply
		battery bool
		gauge   power.Gauge
		want    string
		look    shell.FrameCharger
	}{
		{"usb", plugged, true, plain, "Off · Charging|USB|Hold the power key to start",
			shell.FrameCharger{Level: 47, Percent: true, Charging: true}},
		{"pd", fast, true, current, "Off · Fast charging|USB PD · 1520 mA|Hold the power key to start",
			shell.FrameCharger{Level: 60, Percent: true, Charging: true}},
		{"dcp", power.Supply{Level: 30, Charging: true, Source: power.USBDCP, Fast: true}, true, plain, "Off · Fast charging|Wall charger|Hold the power key to start",
			shell.FrameCharger{Level: 30, Percent: true, Charging: true}},
		{"mains", power.Supply{Level: 30, Charging: true, Source: power.Mains}, true, plain, "Off · Charging|Power adapter|Hold the power key to start",
			shell.FrameCharger{Level: 30, Percent: true, Charging: true}},
		{"identifying", power.Supply{Level: 30, Charging: true, Detecting: true}, true, plain, "Off · Charging|Hold the power key to start",
			shell.FrameCharger{Level: 30, Percent: true, Charging: true}},
		{"full", power.Supply{Level: 100, Charging: true, Source: power.USB}, true, power.Gauge{Status: "Full"}, "Off · Charged|USB|Hold the power key to start",
			shell.FrameCharger{Level: 100, Percent: true, Charging: true, Full: true}},
		{"topping up", power.Supply{Level: 100, Charging: true, Source: power.USB}, true, power.Gauge{Status: "Charging"}, "Off · Charging|USB|Hold the power key to start",
			shell.FrameCharger{Level: 100, Percent: true, Charging: true}},
		{"too low", power.Supply{Level: 2, Charging: true, Source: power.USB}, true, plain, "Off · Charging|[Too low to start]|USB|Hold the power key to start",
			shell.FrameCharger{Level: 2, Percent: true, Charging: true, Low: true}},
		{"critical without a level", power.Supply{Charging: true}, true, power.Gauge{NoCapacity: true, Critical: true}, "Off · Charging|[Too low to start]|Hold the power key to start",
			shell.FrameCharger{Charging: true, Low: true}},
		{"no level", power.Supply{Charging: true, Source: power.USBPD, Fast: true}, true, power.Gauge{NoCapacity: true}, "Off · Fast charging|USB PD|Hold the power key to start",
			shell.FrameCharger{Charging: true}},
		{"not answering", silent, true, silentGauge, "Off · Reading the battery…|Hold the power key to start",
			shell.FrameCharger{}},
		{"no battery", power.Supply{}, false, plain, "Off · No battery found|Hold the power key to start",
			shell.FrameCharger{}},
	} {
		r := ownRig(t)
		r.c.begin(r.at(0), c.sup, c.battery, c.gauge)
		got := r.scr.own(t)
		if s := ownText(got); s != c.want {
			t.Errorf("%s: %q, want %q", c.name, s, c.want)
		}
		got.Head, got.Warn, got.Lines, got.Hint = "", "", nil, ""
		if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", c.look) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.look)
		}
		if f := r.scr.last(t); f.Theme != "light" || f.Contrast || f.Screen != "charger" {
			t.Errorf("%s: theme %q, contrast %v, screen %q", c.name, f.Theme, f.Contrast, f.Screen)
		}
	}

	// Unplugged: not charging, the warning, the level kept; no current.
	r := ownRig(t)
	r.c.begin(r.at(0), plugged, true, current)
	r.c.supply(r.at(time.Second), power.Supply{Level: 47}, true, power.Gauge{Current: -300000, HasCurrent: true})
	got := r.scr.own(t)
	if s := ownText(got); s != "Off · Not charging|[Charger unplugged: powering off]|Hold the power key to start" || got.Charging || !got.Percent || got.Level != 47 {
		t.Errorf("unplugged: %q %+v", s, got)
	}
	r.c.tick(r.at(time.Second + unplugGrace))
	if s := ownText(r.scr.own(t)); fmt.Sprint(r.acts) != "[poweroff]" || s != "Off · Not charging|[Charger unplugged: powering off]|Powering off…" {
		t.Errorf("powering off: acts %v, %q", r.acts, s)
	}

	// The level kept while the 6T's gauge fails its reads.
	r = ownRig(t)
	r.c.begin(r.at(0), plugged, true, plain)
	r.c.supply(r.at(time.Second), power.Supply{NoLevel: true, Charging: true, Source: power.USB}, true, power.Gauge{NoCapacity: true})
	if got := r.scr.own(t); got.Level != 47 || !got.Percent {
		t.Errorf("level not answering: %+v", got)
	}

	// High contrast as the user set it.
	r = ownRig(t)
	r.c.looks = fakeLooks{contrast: true}
	r.c.begin(r.at(0), plugged, true, plain)
	if f := r.scr.last(t); !f.Contrast {
		t.Error("high contrast not sent")
	}
}

// The keys on charger mode's own screen do what they did on the standby
// screen: a press shows the hold's progress from the kernel's key-down,
// the hold starts the system; too low, it waits for the level; a failed
// reboot can be tried again.
func TestOwnScreenShowsTheHold(t *testing.T) {
	r := ownRig(t)
	r.c.begin(r.at(0), plugged, true, plain)
	r.c.tick(r.at(screenTime))
	down := 10 * time.Second
	r.c.press(r.at(down), 700*time.Millisecond)
	got := r.scr.own(t)
	if !r.c.on || got.Hint != "Keep holding to start" || got.Progress == nil || *got.Progress != 0.35 {
		t.Fatalf("at the key-down: screen %v, %+v", r.c.on, got)
	}
	r.c.tick(r.at(down + 550*time.Millisecond))
	if got := r.scr.own(t); got.Progress == nil || *got.Progress != 0.6 {
		t.Errorf("550 ms later: %+v", got)
	}
	r.c.key(r.at(down+1300*time.Millisecond), true)
	if got := r.scr.own(t); fmt.Sprint(r.acts) != "[reboot]" || got.Hint != "Starting…" || got.Progress != nil {
		t.Errorf("after the hold: acts %v, %+v", r.acts, got)
	}

	r = ownRig(t)
	r.c.begin(r.at(0), power.Supply{Level: 2, Charging: true, Source: power.USB}, true, plain)
	r.c.key(r.at(time.Second), true)
	if s := ownText(r.scr.own(t)); len(r.acts) != 0 || s != "Off · Charging|[Too low to start]|USB|Starting at 3%" {
		t.Fatalf("held at 2%%: acts %v, %q", r.acts, s)
	}
	r.c.supply(r.at(time.Minute), power.Supply{Level: 3, Charging: true, Source: power.USB}, true, plain)
	if s := ownText(r.scr.own(t)); fmt.Sprint(r.acts) != "[reboot]" || s != "Off · Charging|USB|Starting…" {
		t.Errorf("at 3%%: acts %v, %q", r.acts, s)
	}

	r = ownRig(t)
	r.fail = errors.New("no systemctl")
	r.c.begin(r.at(0), plugged, true, plain)
	r.c.key(r.at(time.Second), true)
	if got := r.scr.own(t); r.c.leaving != "" || got.Hint != "Hold the power key to start" {
		t.Errorf("a failed reboot: leaving %q, %+v", r.c.leaving, got)
	}
}
