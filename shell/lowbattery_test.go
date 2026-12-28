package shell

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	halpower "github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/hal/powerlog"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/ui"
)

// emptyRig is a Shell on a phone (SKU "test") whose battery is the 6T's
// bq27411 on a fake sysfs, the automatic power-off on (EmptyPowerOffEnv)
// through a fake systemctl (fakeSystemctl), its log in logged.
type emptyRig struct {
	t      *testing.T
	c      *Core
	root   string
	logged *syncBuffer
	refuse func(bool)
	calls  func() int
}

func newEmptyRig(t *testing.T) *emptyRig {
	t.Helper()
	r := &emptyRig{t: t, root: sysTree(t), logged: &syncBuffer{}}
	r.battery(50, "Normal", false)
	r.c = snapCore(t)
	r.c.cfg.SKU.ID = "test"
	r.c.log = log.New(r.logged, "", 0)
	r.refuse, r.calls = fakeSystemctl(t)
	t.Setenv(EmptyPowerOffEnv, "1")
	return r
}

// battery has the bq27411 at level percent and capacity_level cl, the
// PMI8998's charger in or out.
func (r *emptyRig) battery(level int, cl string, plugged bool) {
	r.t.Helper()
	status, online := "Discharging", "0"
	if plugged {
		status, online = "Charging", "1"
	}
	supply(r.t, r.root, "bq27411-0", map[string]string{"type": "Battery", "capacity": strconv.Itoa(level), "capacity_level": cl, "status": status, "present": "1"})
	supply(r.t, r.root, "pmi8998-charger", map[string]string{"type": "USB", "online": online, "usb_type": "Unknown [SDP] DCP CDP"})
}

// read is the housekeeping's next look at the battery, batteryEvery after
// the last.
func (r *emptyRig) read() {
	r.c.SetClockSkew(batteryEvery)
	r.c.checkCharger()
}

// logs fails the test for each line missing from the log.
func (r *emptyRig) logs(lines ...string) {
	r.t.Helper()
	for _, l := range lines {
		if !strings.Contains(r.logged.String(), l+"\n") {
			r.t.Errorf("no %q in the log:\n%s", l, r.logged.String())
		}
	}
}

// askedOff: the Shell asked for a power-off (powerOff logs it before it
// runs systemctl).
func (r *emptyRig) askedOff() bool { return strings.Contains(r.logged.String(), "power: poweroff") }

// poweredOff counts the fake systemctl's poweroff calls, logged beside it
// on PATH.
func (r *emptyRig) poweredOff() int {
	raw, _ := os.ReadFile(filepath.Join(os.Getenv("PATH"), "calls"))
	return strings.Count(string(raw), "poweroff\n")
}

// The 6T's bq27411 at Critical with its charger out: one read does
// nothing; the next, batteryEvery later, lights the screen with the
// banner; the read batteryOffAfter after that powers the phone off
// (systemctl poweroff), each step in the journal's lines. Before, the
// phone ran on until the battery's protection cut it off.
func TestEmptyBatteryPowersThePhoneOff(t *testing.T) {
	r := newEmptyRig(t)
	c := r.c
	c.screenOff("test")
	r.battery(2, "Critical", false)
	r.read()
	if c.banner != nil || !c.ScreenOff() {
		t.Fatalf("after one read: banner %+v, screen off %v", c.banner, c.ScreenOff())
	}
	r.read()
	if b := c.banner; b == nil || b.title != tr.T("Battery empty") || b.body != tr.T("Powering off") || c.ScreenOff() {
		t.Fatalf("after two reads: banner %+v, screen off %v", c.banner, c.ScreenOff())
	}
	r.read()
	if r.askedOff() {
		t.Fatalf("powered off %s after the banner:\n%s", batteryEvery, r.logged.String())
	}
	r.read()
	waitSystemctl(t, r.calls, 1)
	if n := r.poweredOff(); n != 1 {
		t.Errorf("systemctl poweroff ran %d times", n)
	}
	r.logs("battery: empty (the gauge says Critical at 2%) on two reads 5s apart: powering off in 10s unless a charger comes in",
		"screen on (battery empty)",
		"battery: still empty 10s later (the gauge says Critical at 2%): powering off",
		"power: poweroff")
	r.read()
	if n := strings.Count(r.logged.String(), "power: poweroff\n"); n != 1 {
		t.Errorf("asked to power off %d times", n)
	}
}

// A charger plugged in between the banner and the power-off calls it off,
// and the reads after it power nothing off; out again, still Critical, it
// takes two reads again.
func TestEmptyBatteryPluggedInMeanwhile(t *testing.T) {
	r := newEmptyRig(t)
	c := r.c
	r.battery(2, "Critical", false)
	r.read()
	r.read()
	if c.banner == nil {
		t.Fatal("no banner after two reads")
	}
	r.battery(2, "Critical", true)
	r.read()
	if c.banner != nil {
		t.Errorf("plugged in, the banner is still up: %+v", c.banner)
	}
	r.read()
	r.read()
	r.logs("battery: external power in; not powering off")
	if r.askedOff() {
		t.Fatalf("powered off with the charger in:\n%s", r.logged.String())
	}
	r.battery(2, "Critical", false)
	r.read()
	if c.banner != nil {
		t.Fatal("unplugged again: the banner after one read")
	}
	r.read()
	if c.banner == nil {
		t.Fatal("unplugged again: no banner after two reads")
	}
}

// One read of Critical between normal ones does nothing, as one wrong
// read of a thermal zone does not count; a read no longer empty between
// the banner and the power-off calls it off.
func TestOneEmptyReadDoesNothing(t *testing.T) {
	r := newEmptyRig(t)
	c := r.c
	for _, cl := range []string{"Low", "Critical", "Low", "Critical", "Low"} {
		r.battery(3, cl, false)
		r.read()
	}
	if c.banner != nil || r.askedOff() {
		t.Fatalf("one read at a time: banner %+v\n%s", c.banner, r.logged.String())
	}
	r.logs("battery: one read said empty (the gauge says Critical at 3%), the next did not: nothing done")

	r.battery(3, "Critical", false)
	r.read()
	r.read()
	if c.banner == nil {
		t.Fatal("no banner after two reads")
	}
	r.battery(3, "Low", false)
	r.read()
	if c.banner != nil {
		t.Fatalf("a read no longer empty, the banner still up: %+v", c.banner)
	}
	r.battery(3, "Critical", false)
	r.read()
	if c.banner != nil || r.askedOff() {
		t.Fatalf("Critical again %s after the banner: banner %+v\n%s", batteryOffAfter, c.banner, r.logged.String())
	}
	r.logs("battery: no longer empty; not powering off")
}

// Critical while charging does nothing, nor does it on a source too weak
// to charge the phone (a computer's USB port) for less than saverWeakAfter;
// once the battery has discharged on it that long, it counts as no external
// power, as for the battery saver.
func TestEmptyBatteryWhileCharging(t *testing.T) {
	r := newEmptyRig(t)
	c := r.c
	r.battery(2, "Critical", true)
	for range 4 {
		r.read()
	}
	if c.banner != nil || strings.Contains(r.logged.String(), "battery:") {
		t.Fatalf("charging: banner %+v\n%s", c.banner, r.logged.String())
	}
	supply(t, r.root, "bq27411-0", map[string]string{"status": "Discharging"})
	for range 4 {
		r.read()
		c.checkSaver()
	}
	if c.banner != nil || r.askedOff() {
		t.Fatalf("on a weak source for 20s: banner %+v\n%s", c.banner, r.logged.String())
	}
	c.SetClockSkew(saverWeakAfter)
	c.checkSaver()
	r.read()
	r.read()
	if c.banner == nil {
		t.Fatalf("discharging on a weak source for %s: no banner\n%s", saverWeakAfter, r.logged.String())
	}
}

// No battery (a developer machine, QEMU: the stand-in at 82%), or one that
// says it is not there, at 0% without capacity_level, is never empty.
func TestNoBatteryIsNeverEmpty(t *testing.T) {
	r := newEmptyRig(t)
	c := r.c
	if err := os.RemoveAll(filepath.Join(r.root, "class", "power_supply", "bq27411-0")); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		r.read()
	}
	supply(t, r.root, "battery", map[string]string{"type": "Battery", "capacity": "0", "present": "0", "status": "Discharging"})
	for range 4 {
		r.read()
	}
	if c.banner != nil || c.toast != nil || strings.Contains(r.logged.String(), "battery:") {
		t.Fatalf("banner %+v, toast %+v\n%s", c.banner, c.toast, r.logged.String())
	}
}

// A gauge without capacity_level is empty at 0%, as Android has it.
func TestEmptyAtZeroWithoutCapacityLevel(t *testing.T) {
	r := newEmptyRig(t)
	c := r.c
	if err := os.Remove(filepath.Join(r.root, "class", "power_supply", "bq27411-0", "capacity_level")); err != nil {
		t.Fatal(err)
	}
	supply(t, r.root, "bq27411-0", map[string]string{"capacity": "0"})
	r.read()
	r.read()
	if c.banner == nil {
		t.Fatalf("no banner\n%s", r.logged.String())
	}
	r.logs("battery: empty (at 0%, the gauge without capacity_level) on two reads 5s apart: powering off in 10s unless a charger comes in")
}

// A power-off systemd refuses is logged with why and said on the screen
// (powerOff); the empty battery does not ask again.
func TestEmptyBatteryPowerOffRefused(t *testing.T) {
	r := newEmptyRig(t)
	c := r.c
	r.refuse(true)
	r.battery(2, "Critical", false)
	for range 4 {
		r.read()
	}
	pumpUntil(t, c, func() bool { return strings.Contains(r.logged.String(), "power: poweroff refused") })
	r.logs("battery: still empty 10s later (the gauge says Critical at 2%): powering off")
	if !strings.Contains(r.logged.String(), "Operation inhibited") {
		t.Errorf("systemctl's word not in the log:\n%s", r.logged.String())
	}
	if c.toast == nil || c.toast.body != tr.T("Could not power off just now. Try again in a moment.") {
		t.Errorf("toast %+v", c.toast)
	}
	r.read()
	if n := strings.Count(r.logged.String(), "power: poweroff\n"); n != 1 {
		t.Errorf("asked to power off %d times", n)
	}
}

// Without EmptyPowerOffEnv a real battery's empty only goes to the log,
// once: no banner, the screen left off, nothing powered off.
func TestEmptyBatteryWithoutTheSwitch(t *testing.T) {
	r := newEmptyRig(t)
	t.Setenv(EmptyPowerOffEnv, "")
	c := r.c
	c.screenOff("test")
	r.battery(2, "Critical", false)
	for range 5 {
		r.read()
	}
	if c.banner != nil || !c.ScreenOff() || r.askedOff() {
		t.Fatalf("banner %+v, screen off %v\n%s", c.banner, c.ScreenOff(), r.logged.String())
	}
	line := "battery: empty (the gauge says Critical at 2%) on two reads 5s apart; not powering off: PHONE_EMPTY_POWEROFF=1 turns that on\n"
	if n := strings.Count(r.logged.String(), line); n != 1 {
		t.Errorf("logged %d times:\n%s", n, r.logged.String())
	}
}

// A test's battery (the selftest's) at 0% goes as far as the banner and
// says it would power off, with EmptyPowerOffEnv or without, and powers
// nothing off, as simulated thermal zones do.
func TestSimulatedEmptyBatteryPowersNothingOff(t *testing.T) {
	c, logged := saverCore(t)
	c.cfg.SKU.ID = "test"
	_, calls := fakeSystemctl(t)
	t.Setenv(EmptyPowerOffEnv, "")
	c.SetPower(Power{Level: 0})
	read := func() {
		c.SetClockSkew(batteryEvery)
		c.checkCharger()
	}
	read()
	read()
	if c.banner == nil || c.banner.title != tr.T("Battery empty") {
		t.Fatalf("no banner after two reads\n%s", logged.String())
	}
	read()
	read()
	if !strings.Contains(logged.String(), "battery: still empty 10s later (at 0%); a simulated battery powers nothing off\n") ||
		strings.Contains(logged.String(), "power: poweroff") || calls() != 0 {
		t.Fatalf("systemctl ran %d times\n%s", calls(), logged.String())
	}
}

// At batteryLowAt off external power a toast asks for the charger, once a
// discharge: not again lower down, again after a charge; with the screen
// dark it waits for the screen. Before, nothing warned before the battery
// ran out.
func TestLowBatteryToast(t *testing.T) {
	c, logged := saverCore(t)
	mustSet(t, c, ui.SettingBatterySaverAt, 0)
	toastAt := func(level int, charging bool) string {
		t.Helper()
		c.toast = nil
		c.SetPower(Power{Level: level, Charging: charging, Plug: true})
		c.checkCharger()
		return chargerToast(c)
	}
	if got := toastAt(6, false); got != "" {
		t.Errorf("at 6%%: %q", got)
	}
	if got, want := toastAt(5, false), tr.T("Battery low (%d%%): connect the charger", 5); got != want {
		t.Errorf("at 5%%: %q, want %q", got, want)
	}
	if got := toastAt(4, false); got != "" {
		t.Errorf("at 4%%, again: %q", got)
	}
	toastAt(4, true)
	c.screenOff("test")
	if got := toastAt(3, false); got != "" {
		t.Errorf("with the screen off: %q", got)
	}
	c.Wake("key")
	c.checkCharger()
	if got, want := chargerToast(c), tr.T("Battery low (%d%%): connect the charger", 3); got != want {
		t.Errorf("after a charge, the screen on: %q, want %q", got, want)
	}
	if !strings.Contains(logged.String(), "battery: at 5%: asking for the charger\n") {
		t.Errorf("the log:\n%s", logged.String())
	}
}

// No low battery toast on a read the battery did not answer: one at 3%
// whose charger's online did not answer (a QCM6490 phone's while the
// ADSP's battery manager comes up, hal/power's Supply.NotReady) may be a
// phone on its charger. Once it answers, 3% on the charger asks for
// nothing and 3% off it asks for the charger as before. Before, the read
// at 3% asked for the charger whether or not it was in.
func TestNoLowBatteryToastBeforeTheBatteryAnswers(t *testing.T) {
	c := snapCore(t)
	mustSet(t, c, ui.SettingBatterySaverAt, 0)
	set := battmgrStandIn(t)
	toastAt := func(s halpower.Supply) string {
		t.Helper()
		c.toast = nil
		set(s)
		c.checkCharger()
		return chargerToast(c)
	}
	if got := toastAt(halpower.Supply{Level: 3, NotReady: true}); got != "" {
		t.Fatalf("at 3%%, the charger's online not answering: %q", got)
	}
	if got := toastAt(halpower.Supply{Level: 3, Charging: true, Plug: true, Source: halpower.USB}); got != tr.T("Charging") {
		t.Fatalf("at 3%% on the charger: %q", got)
	}
	if got, want := toastAt(halpower.Supply{Level: 3, Plug: true}), tr.T("Battery low (%d%%): connect the charger", 3); got != want {
		t.Fatalf("at 3%% off the charger: %q, want %q", got, want)
	}
}

// From a read that says the battery is empty until it is seen to, the
// phone does not suspend: the next read and the power-off would wait for
// its next wake, hours off in deep standby.
func TestEmptyBatteryKeepsThePhoneAwake(t *testing.T) {
	r := newEmptyRig(t)
	t.Setenv(EmptyPowerOffEnv, "")
	c := r.c
	screenOffAWhile(c)
	r.battery(2, "Critical", false)
	r.read()
	if _, why := c.nextSleep(); why != "battery reads empty" {
		t.Fatalf("after a read of an empty battery: %q", why)
	}
	r.read()
	if _, why := c.nextSleep(); why == "battery reads empty" {
		t.Fatal("still held once seen to")
	}
}

// sleepOnce has the housekeeping read the rig's battery and put its phone
// to sleep on the sleep tests' clock (nightSleeper): the screen off a
// minute, or in deep standby if deep, the push connection's heartbeat
// heard just now, due in 28 minutes, opening no window. The RTC wakes
// the phone when asked, after woken runs (the gauge changing while it
// slept; nil: nothing does). It returns when the housekeeping ran and the
// wake asked for, on the Shell's clock.
func (r *emptyRig) sleepOnce(deep bool, woken func()) (housekept, wake time.Time) {
	r.t.Helper()
	c := r.c
	c.checkCharger()
	screenOffAWhile(c)
	if deep {
		moveTo(c, c.screen.offAt.Add(deepAfterByTime+time.Minute))
		if c.standbyCheck(); c.standbyPhase() != standbyDeep {
			r.t.Fatalf("not in deep standby: %s (%s)", c.standbyPhase(), c.standby.why)
		}
		c.windows().periodic = 2
	}
	c.pushUp = true
	c.pushWindow(28 * time.Minute)
	s := &nightSleeper{c: c}
	s.by = func(w time.Time) string {
		wake = w
		if woken != nil {
			woken()
		}
		moveTo(c, w)
		return "alarmtimer"
	}
	c.sleep.sys, c.sleep.allowed = s, true
	c.checkCharger()
	return sleepNight(r.t, c), wake
}

// A sleeping phone read its battery only at its maintenance wake, which
// in deep standby or with the lid shut waits for the push heartbeat (up
// to 28 minutes and its slack), so between the gauge's Critical and the
// battery's cut-off it might not wake. Off external power, at 5% and
// under it now wakes within 15 minutes of the housekeeping, at 2% and
// under within 2, and the sleep's log says why; above 5%, on a charger,
// and without the automatic power-off (EmptyPowerOffEnv), which a wake
// would not bring, it wakes as before.
func TestLowBatteryWakesSooner(t *testing.T) {
	const lowWake, nearEmptyWake = 15 * time.Minute, 2 * time.Minute
	for _, tc := range []struct {
		name    string
		level   int
		plugged bool
		deep    bool
		lid     bool
		noOff   bool
		// every: the longest the phone sleeps after the housekeeping (0:
		// the wake as before), for why.
		every time.Duration
		why   string
	}{
		{name: "deep standby at 6%", level: 6, deep: true},
		{name: "deep standby at 4%", level: 4, deep: true, every: lowWake, why: "the battery at 4%"},
		{name: "deep standby at 2%", level: 2, deep: true, every: nearEmptyWake, why: "the battery at 2%"},
		{name: "lid shut at 4%", level: 4, lid: true, every: lowWake, why: "the battery at 4%"},
		{name: "lid shut at 4% on a charger", level: 4, lid: true, plugged: true},
		{name: "at 2%", level: 2, every: nearEmptyWake, why: "the battery at 2%"},
		{name: "deep standby at 2% without the power-off", level: 2, deep: true, noOff: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newEmptyRig(t)
			c := r.c
			if tc.noOff {
				t.Setenv(EmptyPowerOffEnv, "")
			}
			if tc.lid {
				c.cfg.SKU = flipSKU("", "Lid")
				c.lidSwitched(true)
			}
			r.battery(tc.level, "Low", tc.plugged)
			housekept, wake := r.sleepOnce(tc.deep, nil)
			want, line := housekept.Add(maintenance), "sleep: mem until "+wake.Format("15:04:05")
			switch {
			case tc.every > 0:
				want = housekept.Add(tc.every)
				line += fmt.Sprintf("; %s: waking at least every %s", tc.why, tc.every)
			case tc.deep || tc.lid:
				want = c.keep.lastPush.Add(28*time.Minute + push.KeepaliveSlack)
			}
			if want = want.Add(-wakeEarly); !about(wake.Sub(want)) {
				t.Errorf("asked to wake %s after the housekeeping, want %s", wake.Sub(housekept), want.Sub(housekept))
			}
			r.logs(line)
		})
	}
}

// Once a read said the battery is empty, the phone wakes within 2 minutes
// whatever its level: here at Critical at 4%, after systemd refused the
// power-off (the phone runs on).
func TestEmptyReadWakesWithinTwoMinutes(t *testing.T) {
	r := newEmptyRig(t)
	r.refuse(true)
	r.battery(4, "Critical", false)
	for range 4 {
		r.read()
	}
	pumpUntil(t, r.c, func() bool { return strings.Contains(r.logged.String(), "power: poweroff refused") })
	housekept, wake := r.sleepOnce(false, nil)
	if want := housekept.Add(2*time.Minute - wakeEarly); !about(wake.Sub(want)) {
		t.Errorf("asked to wake %s after the housekeeping, want %s", wake.Sub(housekept), want.Sub(housekept))
	}
	r.logs("sleep: mem until " + wake.Format("15:04:05") + "; the battery read empty: waking at least every 2m0s")
}

// A phone asleep in deep standby at 2% wakes within 2 minutes, the gauge
// at Critical by then, and the wake's reads go on as they do awake
// (TestEmptyBatteryPowersThePhoneOff): the first keeps the phone up past
// the wake's window, the next lights the screen with the banner, the one
// batteryOffAfter later powers it off. Before, it slept until the push
// heartbeat.
func TestNearEmptySleeperPowersOff(t *testing.T) {
	r := newEmptyRig(t)
	c := r.c
	r.battery(2, "Low", false)
	housekept, wake := r.sleepOnce(true, func() { r.battery(2, "Critical", false) })
	if want := housekept.Add(2*time.Minute - wakeEarly); !about(wake.Sub(want)) {
		t.Fatalf("asked to wake %s after the housekeeping, want %s", wake.Sub(housekept), want.Sub(housekept))
	}
	c.checkCharger()
	moveTo(c, c.sleep.woke.Add(awakeAfterWake))
	c.checkSleep()
	if _, why := c.Sleeps(); c.sleep.going || why != "battery reads empty" {
		t.Fatalf("after an empty read at the wake: going to sleep %v, awake for %q", c.sleep.going, why)
	}
	r.read()
	if c.banner == nil || c.ScreenOff() {
		t.Fatalf("after two reads: banner %+v, screen off %v\n%s", c.banner, c.ScreenOff(), r.logged.String())
	}
	r.read()
	r.read()
	waitSystemctl(t, r.calls, 1)
	r.logs("battery: empty (the gauge says Critical at 2%) on two reads 5s apart: powering off in 10s unless a charger comes in",
		"screen on (battery empty)",
		"battery: still empty 10s later (the gauge says Critical at 2%): powering off",
		"power: poweroff")
}

// housekeeping is the housekeeping at off from the wake: it reads the
// battery and says whether it suspends the phone (sleepsAt).
func (r *emptyRig) housekeeping(off time.Duration) bool {
	r.t.Helper()
	moveTo(r.c, r.c.sleep.woke.Add(off))
	r.c.checkCharger()
	return sleepsAt(r.t, r.c, off)
}

// A wake for the battery (batteryWake) stayed awakeAfterWake, as every
// wake the RTC rings for: at 2% and under one every 2 minutes, about 2 mA
// (28-battery.md §11). Once the housekeeping in it has read the battery
// not empty, it now suspends again beatSettle after the wake, as a wake
// that brought only the push heartbeat does, and the log says why; deep
// standby does not count it as a periodic wake. A key, a push or a wake
// lock in it keeps the phone up as before, and the wakes that are not the
// battery's (at 6%, on a charger) keep their awakeAfterWake. A line on
// pushd's connection from before the clock was set back (it reads after
// now) is no line in the wake: before, every battery's wake stayed
// awakeAfterWake for it, until pushd's next line, up to 28 minutes on.
func TestBatteryWakeSleepsSoon(t *testing.T) {
	const why = "; the wake was the battery's and read it not empty\n"
	for _, tc := range []struct {
		name    string
		level   int
		plugged bool
		deep    bool
		// during: what comes in the wake before the housekeeping.
		during func(r *emptyRig, s *nightSleeper)
		// soon: it suspends beatSettle after the wake; else it is awake
		// for awake then, and until awakeAfterWake if until.
		soon  bool
		awake string
		until bool
	}{
		{name: "deep standby at 2%", level: 2, deep: true, soon: true},
		{name: "at 4%", level: 4, soon: true},
		{name: "at 6%", level: 6, awake: "just woke", until: true},
		{name: "at 2% on a charger", level: 2, plugged: true, awake: "just woke", until: true},
		{name: "a key", level: 2, deep: true, awake: "screen on",
			during: func(r *emptyRig, _ *nightSleeper) { r.c.Press(Key{Name: KeyDown}) }},
		{name: "a push", level: 2, deep: true, awake: "just woke", until: true,
			during: func(r *emptyRig, _ *nightSleeper) { r.c.netWake("com.example", powerlog.NetPush) }},
		{name: "pushd's line before the clock went back", level: 2, soon: true,
			during: func(r *emptyRig, _ *nightSleeper) {
				moveTo(r.c, r.c.now().Add(29*time.Minute))
				r.c.pushWindow(28 * time.Minute)
				moveTo(r.c, r.c.now().Add(-29*time.Minute))
			}},
		{name: "a wake lock", level: 2, deep: true, awake: "wake lock someone (foreign)",
			during: func(_ *emptyRig, s *nightSleeper) { s.locks = []string{"someone"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newEmptyRig(t)
			c := r.c
			r.battery(tc.level, "Low", tc.plugged)
			r.sleepOnce(tc.deep, nil)
			periodic, windows := c.windows().periodic, strings.Count(r.logged.String(), "standby: maintenance window")
			if tc.during != nil {
				tc.during(r, c.sleep.sys.(*nightSleeper))
			}
			if r.housekeeping(beatSettle - 100*time.Millisecond) {
				t.Fatalf("suspended %s after the wake, before beatSettle", beatSettle-100*time.Millisecond)
			}
			if slept := r.housekeeping(beatSettle + 10*time.Millisecond); slept != tc.soon {
				t.Fatalf("suspended at beatSettle after the wake: %v, want %v (%s)", slept, tc.soon, beatState(c))
			}
			if got := strings.Contains(r.logged.String(), why); got != tc.soon {
				t.Errorf("the plan says the wake was the battery's: %v, want %v\n%s", got, tc.soon, r.logged.String())
			}
			if tc.soon {
				if tc.deep && (c.windows().periodic != periodic || strings.Count(r.logged.String(), "standby: maintenance window") != windows) {
					t.Errorf("deep standby counted the battery's wake: periodic wakes %d, were %d\n%s", c.windows().periodic, periodic, r.logged.String())
				}
				return
			}
			if _, awake := c.Sleeps(); awake != tc.awake {
				t.Errorf("awake for %q at beatSettle, want %q", awake, tc.awake)
			}
			if !tc.until {
				return
			}
			if r.housekeeping(awakeAfterWake - 100*time.Millisecond) {
				t.Fatal("suspended before awakeAfterWake")
			}
			if !r.housekeeping(awakeAfterWake) {
				t.Fatalf("awake after awakeAfterWake (%s)", beatState(c))
			}
		})
	}
}

// After systemd refused the power-off the battery's wakes come every 2
// minutes (TestEmptyReadWakesWithinTwoMinutes): one whose read still says
// empty keeps its awakeAfterWake as before; one that reads the battery not
// empty any more goes back to sleep beatSettle into it, the next wake now
// the 15 minutes of 4%.
func TestEmptyReadWakeSleepsSoonOnceNotEmpty(t *testing.T) {
	r := newEmptyRig(t)
	c := r.c
	r.refuse(true)
	r.battery(4, "Critical", false)
	for range 4 {
		r.read()
	}
	pumpUntil(t, c, func() bool { return strings.Contains(r.logged.String(), "power: poweroff refused") })
	wakes := 0
	r.sleepOnce(false, func() {
		if wakes++; wakes == 2 {
			r.battery(4, "Low", false)
		}
	})
	if r.housekeeping(beatSettle + 10*time.Millisecond) {
		t.Fatalf("the wake that read empty again suspended at beatSettle\n%s", r.logged.String())
	}
	if !r.housekeeping(awakeAfterWake) {
		t.Fatalf("the wake that read empty again: awake after awakeAfterWake (%s)", beatState(c))
	}
	if !r.housekeeping(beatSettle + 10*time.Millisecond) {
		t.Fatalf("the wake that read the battery not empty: awake at beatSettle (%s)", beatState(c))
	}
	r.logs("sleep: mem until " + c.sleep.planned.Format("15:04:05") + "; the battery at 4%: waking at least every 15m0s" +
		"; the wake was the battery's and read it not empty")
}

// The battery's wake suspends on its own timer beatSettle after the wake
// once the housekeeping has read the battery before that, without
// waiting for the next housekeeping (offTick with the screen off): here a
// simulated battery at 2% (the selftest's), which an empty battery powers
// off as far as the log.
func TestBatteryWakeSleepsOnItsOwn(t *testing.T) {
	c, _ := nightCore(t, SKU{ID: "test-bar"})
	c.powerOverride = &Power{Level: 2}
	c.checkCharger()
	sleepNight(t, c)
	if c.sleep.planned.Sub(c.sleep.housekept) != batteryNearEmptyWake-wakeEarly {
		t.Fatalf("asked to wake %s after the housekeeping, want the battery's", c.sleep.planned.Sub(c.sleep.housekept))
	}
	c.checkCharger()
	c.checkSleep()
	if c.sleep.going {
		t.Fatal("suspended at the wake, before beatSettle")
	}
	n := c.sleep.sleeps
	for end := time.After(beatSettle + time.Second); !c.sleep.going; {
		select {
		case f := <-c.ev:
			f()
		case <-end:
			t.Fatalf("no suspend %s after the wake (awake for %q)", beatSettle+time.Second, c.sleep.why)
		}
	}
	if d := c.now().Sub(c.sleep.woke); d < beatSettle || d > beatSettle+time.Second {
		t.Errorf("suspended %s after the wake, want about %s", d.Round(10*time.Millisecond), beatSettle)
	}
	for c.sleep.going {
		(<-c.ev)()
	}
	if c.sleep.sleeps == n {
		t.Fatalf("the suspend was called off (%s)", beatState(c))
	}
}

// A phone asleep in deep standby at 2% goes back to sleep beatSettle into
// each of its battery's wakes while the gauge says Low, the next wake
// still 2 minutes after the housekeeping; the wake that finds it Critical
// stays up and powers the phone off as TestNearEmptySleeperPowersOff has
// it. Before, each wake at Low stayed awakeAfterWake.
func TestNearEmptySleeperSleepsSoonUntilEmpty(t *testing.T) {
	r := newEmptyRig(t)
	c := r.c
	r.battery(2, "Low", false)
	wakes := 0
	r.sleepOnce(true, func() {
		if wakes++; wakes == 2 {
			r.battery(2, "Critical", false)
		}
	})
	// The test's housekeeping: the Shell's own may run at the wake
	// (sleepNight).
	housekept := c.sleep.woke.Add(beatSettle + 10*time.Millisecond)
	if !r.housekeeping(beatSettle + 10*time.Millisecond) {
		t.Fatalf("the wake at Low: awake at beatSettle (%s)", beatState(c))
	}
	r.logs("sleep: mem until " + c.sleep.planned.Format("15:04:05") + "; the battery at 2%: waking at least every 2m0s" +
		"; the wake was the battery's and read it not empty")
	if d := c.sleep.planned.Sub(housekept); !about(d - (batteryNearEmptyWake - wakeEarly)) {
		t.Errorf("after the early sleep asked to wake %s after the housekeeping, want %s", d, batteryNearEmptyWake-wakeEarly)
	}
	c.checkCharger()
	if sleepsAt(t, c, beatSettle+10*time.Millisecond) {
		t.Fatalf("the wake at Critical suspended at beatSettle\n%s", r.logged.String())
	}
	moveTo(c, c.sleep.woke.Add(awakeAfterWake))
	c.checkSleep()
	if _, why := c.Sleeps(); c.sleep.going || why != "battery reads empty" {
		t.Fatalf("after an empty read at the wake: going to sleep %v, awake for %q", c.sleep.going, why)
	}
	r.read()
	if c.banner == nil || c.ScreenOff() {
		t.Fatalf("after two reads: banner %+v, screen off %v\n%s", c.banner, c.ScreenOff(), r.logged.String())
	}
	r.read()
	r.read()
	waitSystemctl(t, r.calls, 1)
	r.logs("battery: empty (the gauge says Critical at 2%) on two reads 5s apart: powering off in 10s unless a charger comes in",
		"screen on (battery empty)",
		"battery: still empty 10s later (the gauge says Critical at 2%): powering off",
		"power: poweroff")
}
