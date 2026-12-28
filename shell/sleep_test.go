package shell

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/hal/pm"
	"github.com/kario-os/kario/hal/powerlog"
)

// wokenSleeper resumes at once, as the kernel does when the power key's
// interrupt wakes the phone.
type wokenSleeper struct{ slept chan struct{} }

func (s *wokenSleeper) Mode() string                  { return "freeze" }
func (s *wokenSleeper) Count() (string, error)        { return "1", nil }
func (s *wokenSleeper) Sleep(string, time.Time) error { s.slept <- struct{}{}; return nil }
func (s *wokenSleeper) WokenBy() string               { return "irq 90" }
func (s *wokenSleeper) WakeLocks() []string           { return nil }

// lockedSleeper is a kernel with wake locks held: reading its count would
// block until they go.
type lockedSleeper struct {
	locks   []string
	counted atomic.Bool
}

func (s *lockedSleeper) Mode() string { return "mem" }
func (s *lockedSleeper) Count() (string, error) {
	s.counted.Store(true)
	return "", errors.New("the count blocks while a wake lock is held")
}
func (s *lockedSleeper) Sleep(string, time.Time) error { return nil }
func (s *lockedSleeper) WokenBy() string               { return "" }
func (s *lockedSleeper) WakeLocks() []string           { return s.locks }

// The 6T's bring-up image holds the wake lock phone-bringup: the Shell went
// to sleep anyway, blocked reading the count, and the suspend case said
// only "slept 0 times (awake: )". The Shell names the lock as what keeps
// the phone up, and the case is skipped, saying how to let it sleep.
func TestForeignWakeLockKeepsThePhoneUp(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	log := screenLogTo(t)
	s := &lockedSleeper{locks: []string{"phone-bringup"}}
	old, allowed := c.sleep.sys, c.sleep.allowed
	t.Cleanup(func() { c.sleep.sys, c.sleep.allowed, c.sleep.going = old, allowed, false })
	c.sleep.sys, c.sleep.allowed = s, true
	c.screenOff("timeout")
	c.checkSleep()
	c.screen.offAt = c.now().Add(-time.Minute)
	c.checkSleep()
	c.checkSleep()
	if _, why := c.Sleeps(); c.sleep.going || why != "wake lock phone-bringup" {
		t.Fatalf("going to sleep: %v, awake for %q", c.sleep.going, why)
	}
	if s.counted.Load() {
		t.Error("the count was read with the wake lock held")
	}
	// Report 007: a night awake under the bring-up lock logged nothing of it.
	if got := strings.Count(log.String(), "phone-shell: sleep: awake"); got != 1 || !strings.Contains(log.String(), "phone-shell: sleep: awake (wake lock phone-bringup)\n") {
		t.Errorf("logged %d times why it stays awake, want once:\n%s", got, log.String())
	}
	c.sleep.allowed = false
	c.Wake("key")
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	r.Run("== suspend\nrequire-sleep\nsystem-sleep on\nslept 1 100\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "suspend SKIP" || !strings.Contains(m, "the wake lock phone-bringup is held") ||
		!strings.Contains(m, "systemctl stop phone-bringup-awake") {
		t.Fatalf("with the wake lock: %s %q\n%s", got, m, out.String())
	}
	s.locks = nil
	r.Run("== suspend\nrequire-sleep\n")
	if got := caseLine(r.Cases); got != "suspend PASS" {
		t.Fatalf("without it: %s\n%s", got, out.String())
	}
}

// heldSleeper is a kernel with a driver's wake-up source active: reading
// its count blocks until free is closed.
type heldSleeper struct{ free, slept chan struct{} }

func (s *heldSleeper) Mode() string                  { return "mem" }
func (s *heldSleeper) Count() (string, error)        { <-s.free; return "1", nil }
func (s *heldSleeper) Sleep(string, time.Time) error { s.slept <- struct{}{}; return nil }
func (s *heldSleeper) WokenBy() string               { return "irq 90" }
func (s *heldSleeper) WakeLocks() []string           { return nil }

// wt-evalpower: while a driver's wake-up source was active, reading
// wakeup_count blocked with the suspend already under way, so nothing said
// why the phone stayed awake and the power log had no line however long it
// lasted (28-battery.md §3 promises that the night's log says why). Past
// countWait the Shell names the source, the power log ticks with it, and
// once the count comes the phone suspends as before.
func TestKernelWakeSourceHoldsTheCount(t *testing.T) {
	if !alone(t) {
		return
	}
	root := sysTree(t)
	const haptics = "c440000.spmi:pmic@3:haptics@c000"
	for n, a := range map[string][2]string{"1": {"alarmtimer.0.auto", "0"}, "2": {haptics, "1532"}} {
		d := filepath.Join(root, "class", "wakeup", "wakeup"+n)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		for f, v := range map[string]string{"name": a[0], "active_time_ms": a[1]} {
			if err := os.WriteFile(filepath.Join(d, f), []byte(v+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	c := snapCore(t)
	log := screenLogTo(t)
	s := &heldSleeper{free: make(chan struct{}), slept: make(chan struct{}, 1)}
	c.sleep.sys, c.sleep.allowed = s, true
	c.setupPowerLog()
	c.screenOff("timeout")
	c.screen.offAt = c.now().Add(-time.Minute)
	c.checkSleep()
	want := "kernel wake-up source " + haptics + " active"
	pumpUntil(t, c, func() bool { return c.sleep.why == want })
	if _, why := c.Sleeps(); !c.sleep.going || why != want {
		t.Fatalf("going to sleep: %v, awake for %q", c.sleep.going, why)
	}
	c.sleep.plogAt = time.Now().Add(-powerlog.Every)
	c.checkSleep()
	recs := powerLines(t, c, 3)
	if r := recs[2]; r.Ev != powerlog.EvTick || r.Why != want {
		t.Errorf("the power log's line while the count waits: %s %q, want %s %q", r.Ev, r.Why, powerlog.EvTick, want)
	}
	if key := powerlog.HeldKey(haptics, false, powerlog.HeldWait); recs[2].V[key] != 1 {
		t.Errorf("the power log's line while the count waits counts %s %d, want 1", key, recs[2].V[key])
	}
	close(s.free)
	pumpUntil(t, c, func() bool { return len(s.slept) == 1 && !c.sleep.going })
	recs = powerLines(t, c, 5)
	if recs[3].Ev != powerlog.EvSuspend || recs[4].Ev != powerlog.EvResume {
		t.Errorf("after the count came: %s, %s; want %s, %s", recs[3].Ev, recs[4].Ev, powerlog.EvSuspend, powerlog.EvResume)
	}
	// The suspend's line holds the wake set by the system's clock, which
	// the standby report holds the RTC's wakes against.
	if at, ok := recs[3].V[powerlog.ShellWakeAt]; !ok || "until "+time.Unix(at, 0).Add(c.clockSkew).In(c.zone()).Format("15:04:05") != recs[3].Why {
		t.Errorf("the suspend's line: %s %d (%v), why %q", powerlog.ShellWakeAt, at, ok, recs[3].Why)
	}
	out := log.String()
	if got := strings.Count(out, "phone-shell: sleep: awake"); got != 1 || !strings.Contains(out, "phone-shell: sleep: awake ("+want+")\n") {
		t.Errorf("logged %d times why it stays awake, want once with the source:\n%s", got, out)
	}
	if !strings.Contains(out, "phone-shell: sleep: the wake-up count waits on "+haptics+" (active 1.532s)\n") {
		t.Errorf("no line with the source's counts:\n%s", out)
	}
	if !regexp.MustCompile(`phone-shell: sleep: the wake-up count came after \d+s\n`).MatchString(out) {
		t.Errorf("no line for how long the count waited:\n%s", out)
	}
	if _, why := c.Sleeps(); why == want {
		t.Errorf("still awake for %q after the suspend", why)
	}
}

// The power key that woke the phone reaches the Shell after the resume
// (through the renderer, which reads it once it is thawed), before or after
// the Shell has heard that the phone woke: either way it lights the screen,
// as nothing else lights it at a wake (the key would then turn it off
// again), and the phone stays awake.
func TestPowerKeyAroundAWake(t *testing.T) {
	for _, first := range []string{"key", "wake"} {
		t.Run(first+" first", func(t *testing.T) {
			c := snapCore(t)
			s := &wokenSleeper{slept: make(chan struct{}, 1)}
			c.sleep.sys, c.sleep.allowed = s, true
			c.screenOff("timeout")
			c.screen.offAt = c.now().Add(-time.Minute)
			c.checkSleep()
			if !c.sleep.going {
				t.Fatalf("no sleep: %s", c.sleep.why)
			}
			pumpUntil(t, c, func() bool { return len(s.slept) == 1 })
			if first == "key" {
				c.Press(Key{Name: KeyPower})
			}
			pumpUntil(t, c, func() bool { return !c.sleep.going })
			if first == "wake" {
				c.Press(Key{Name: KeyPower})
			}
			if c.ScreenOff() {
				t.Fatal("the power key that woke the phone left the screen off")
			}
			if n, _ := c.Sleeps(); n != 1 || c.WokenBy() != "irq 90" {
				t.Errorf("slept %d times, woken by %q", n, c.WokenBy())
			}
			if _, why := c.sleepPlan(); why != "screen on" {
				t.Errorf("after the wake it would sleep again (%q)", why)
			}
		})
	}
}

// failingSleeper fails its first suspends with errs, then sleeps.
type failingSleeper struct {
	errs  []error
	tries atomic.Int32
}

func (s *failingSleeper) Mode() string           { return "freeze" }
func (s *failingSleeper) Count() (string, error) { return "1", nil }
func (s *failingSleeper) Sleep(string, time.Time) error {
	if n := int(s.tries.Add(1)); n <= len(s.errs) {
		return s.errs[n-1]
	}
	return nil
}
func (s *failingSleeper) WokenBy() string     { return "irq 167" }
func (s *failingSleeper) WakeLocks() []string { return nil }

// One driver failing a suspend (ath10k's timeout, an I/O error) turned
// sleep off until the next boot: a night awake. Now the Shell tries again,
// after sleepRetry and twice as long after each failure in a row, and a
// suspend that works starts that over; only a system that does not let
// it suspend at all (no permission) turns it off.
func TestFailedSuspendTriesAgain(t *testing.T) {
	c := snapCore(t)
	log := screenLogTo(t)
	timeout := &os.PathError{Op: "write", Path: "/sys/power/state", Err: syscall.ETIMEDOUT}
	s := &failingSleeper{errs: []error{timeout, timeout}}
	c.sleep.sys, c.sleep.allowed = s, true
	c.screenOff("timeout")
	c.screen.offAt = c.now().Add(-time.Minute)
	try := func(want int32) {
		t.Helper()
		c.checkSleep()
		if !c.sleep.going {
			t.Fatalf("try %d: no suspend (%s)", want, c.sleep.why)
		}
		pumpUntil(t, c, func() bool { return !c.sleep.going })
		if got := s.tries.Load(); got != want {
			t.Fatalf("%d tries, want %d", got, want)
		}
	}
	try(1)
	if !c.sleep.allowed || !strings.Contains(log.String(), "write /sys/power/state: connection timed out; trying again in 30s\n") {
		t.Fatalf("after a failed suspend: allowed %v\n%s", c.sleep.allowed, log.String())
	}
	c.checkSleep()
	if _, why := c.Sleeps(); c.sleep.going || why != "suspend failed" {
		t.Fatalf("tried again at once (going %v, awake for %q)", c.sleep.going, why)
	}
	c.SetClockSkew(sleepRetry)
	try(2)
	if !strings.Contains(log.String(), "trying again in 1m0s\n") {
		t.Errorf("the second failure in a row does not wait twice as long:\n%s", log.String())
	}
	c.SetClockSkew(time.Minute)
	try(3)
	if n, _ := c.Sleeps(); n != 1 || c.sleep.backoff != 0 {
		t.Errorf("slept %d times, backoff %s", n, c.sleep.backoff)
	}

	s.errs = []error{&os.PathError{Op: "write", Path: "/sys/power/state", Err: syscall.EPERM}}
	s.tries.Store(0)
	c.SetClockSkew(awakeAfterWake)
	try(1)
	if c.sleep.allowed || !strings.Contains(log.String(), "operation not permitted; sleep off\n") {
		t.Errorf("not allowed to suspend: allowed %v\n%s", c.sleep.allowed, log.String())
	}
}

// Report 009: with the screen off the modem's QRTR channel called every
// suspend off for an hour, and the Shell tried again every 15 s, logging
// each abort. Now abortsQuick tries come at the usual pace, then they thin
// out to abortsRetryMax; each source is logged once, and the streak's sum
// as it ends: at a suspend that goes through, or as the screen comes on,
// which starts the tries afresh.
func TestAbortedSuspendsBackOff(t *testing.T) {
	c := snapCore(t)
	log := screenLogTo(t)
	const modem = "4080000.remoteproc:glink-edge.IPCRTR.-1.-1"
	byModem, unnamed := &pm.Aborted{Sources: []string{modem}}, &pm.Aborted{}
	s := &failingSleeper{errs: []error{byModem, unnamed, byModem, byModem, unnamed, byModem, byModem}}
	c.sleep.sys, c.sleep.allowed = s, true
	c.screenOff("timeout")
	c.screen.offAt = c.now().Add(-time.Minute)
	var at []time.Time
	tick := func(tries int32) {
		t.Helper()
		for i := 0; s.tries.Load() < tries; i++ {
			if i > 1000 {
				t.Fatalf("%d tries in %d ticks, want %d (awake for %q)", s.tries.Load(), i, tries, c.sleep.why)
			}
			c.SetClockSkew(offTick)
			c.checkSleep()
			if c.sleep.going {
				at = append(at, c.now())
				pumpUntil(t, c, func() bool { return !c.sleep.going })
			}
		}
	}
	tick(8)
	want := []time.Duration{awakeAfterWake, awakeAfterWake, sleepRetry, 2 * sleepRetry, abortsRetryMax, abortsRetryMax, abortsRetryMax}
	for i, w := range want {
		if got := at[i+1].Sub(at[i]); got < w-time.Second || got > w+offTick {
			t.Errorf("try %d came %s after the one before, want %s", i+2, got.Round(time.Second), w)
		}
	}
	out := log.String()
	if got := strings.Count(out, "phone-shell: sleep: freeze until"); got != abortsQuick {
		t.Errorf("each try's plan logged %d times, want only the %d quick ones'", got, abortsQuick)
	}
	for line, n := range map[string]int{
		"phone-shell: sleep: suspend aborted by a wake-up event (" + modem + ")\n":                                                      1,
		"phone-shell: sleep: suspend aborted by a wake-up event\n":                                                                      1,
		"phone-shell: sleep: 3 suspends in a row aborted; trying again in 30s, then less often (every 2m0s at most) while they go on\n": 1,
	} {
		if got := strings.Count(out, line); got != n {
			t.Errorf("%q logged %d times, want %d:\n%s", line, got, n, out)
		}
	}
	sum := regexp.MustCompile(`phone-shell: sleep: 7 suspends in a row aborted over \dm\d+s \(` + regexp.QuoteMeta(modem) + `: 5; no source named: 2\)\n`)
	if !sum.MatchString(out) || !strings.Contains(out, "phone-shell: sleep: woke after") {
		t.Errorf("no sum of the streak before the wake:\n%s", out)
	}

	// The screen coming on ends a streak, and its backoff with it.
	s.errs = []error{byModem, byModem, byModem, byModem}
	s.tries.Store(0)
	at = nil
	tick(4)
	if c.sleep.backoff != 2*sleepRetry {
		t.Fatalf("backoff %s after 4 aborts", c.sleep.backoff)
	}
	c.SetClockSkew(awakeAfterWake + time.Second)
	c.checkSleep()
	if c.sleep.going || c.sleep.why != "suspends called off" {
		t.Errorf("awake for %q (going %v) backing off after aborts, want %q", c.sleep.why, c.sleep.going, "suspends called off")
	}
	if strings.Contains(log.String(), "sleep: awake (") {
		t.Errorf("backing off after aborts logged as a reason to stay awake:\n%s", log.String())
	}
	c.Wake("key")
	if !regexp.MustCompile(`sleep: 4 suspends in a row aborted over (\dm)?\d+s \(` + regexp.QuoteMeta(modem) + `: 4\)\n`).MatchString(log.String()) {
		t.Errorf("no sum at the screen on:\n%s", log.String())
	}
	c.screenOff("key")
	c.screen.offAt = c.now().Add(-time.Minute)
	c.SetClockSkew(awakeAfterWake)
	c.checkSleep()
	if !c.sleep.going {
		t.Fatalf("the screen off again waits for the old backoff (awake for %q)", c.sleep.why)
	}
	pumpUntil(t, c, func() bool { return !c.sleep.going })
}

// A vendor's daemon holds a wake lock on a vendor's kernel
// (24-sku-framework.md §8.10.4). Held before the count is read, it keeps
// the phone awake called out as foreign (the bring-up image's own is
// not); taken after, the suspends it calls off name it once in the streak
// and in its sum, and a wake-up count it holds names it with its counts.
// Each is counted for the standby report.
func TestVendorWakeLockNamedAndCounted(t *testing.T) {
	c := snapCore(t)
	log := screenLogTo(t)
	c.sleep.sys, c.sleep.allowed = &lockedSleeper{locks: []string{"phone-bringup", "vendor_hold"}}, true
	c.screenOff("timeout")
	c.screen.offAt = c.now().Add(-time.Minute)
	c.checkSleep()
	want := "wake lock phone-bringup, wake lock vendor_hold (foreign)"
	if _, why := c.Sleeps(); c.sleep.going || why != want {
		t.Fatalf("going to sleep: %v, awake for %q, want %q", c.sleep.going, why, want)
	}

	vendor := pm.Holder{Name: "vendor_hold", WakeLock: true, Foreign: true, Active: 2 * time.Second, Activations: 3}
	byVendor := &pm.Aborted{Holders: []pm.Holder{vendor}}
	s := &failingSleeper{errs: []error{byVendor, byVendor}}
	c.sleep.sys = s
	for i := 0; s.tries.Load() < 3; i++ {
		if i > 1000 {
			t.Fatalf("%d tries in %d ticks (awake for %q)", s.tries.Load(), i, c.sleep.why)
		}
		c.SetClockSkew(offTick)
		c.checkSleep()
		if c.sleep.going {
			pumpUntil(t, c, func() bool { return !c.sleep.going })
		}
	}
	out := log.String()
	if line := "phone-shell: sleep: suspend aborted by a wake-up event; held by wake lock vendor_hold (foreign; active 2s, 3 activations)\n"; strings.Count(out, line) != 1 {
		t.Errorf("%q not logged once:\n%s", line, out)
	}
	if !regexp.MustCompile(`phone-shell: sleep: 2 suspends in a row aborted over \S+ \(wake lock vendor_hold \(foreign\): 2\)\n`).MatchString(out) {
		t.Errorf("no sum of the streak naming the wake lock:\n%s", out)
	}

	const haptics = "c440000.spmi:pmic@3:haptics@c000"
	c.countBlocked([]pm.Holder{{Name: "vendor_hold", WakeLock: true, Foreign: true, Active: 1200 * time.Millisecond, Activations: 4},
		{Name: haptics, Active: 300 * time.Millisecond}})
	want = "wake lock vendor_hold (foreign); kernel wake-up source " + haptics + " active"
	if _, why := c.Sleeps(); why != want {
		t.Errorf("the count held: awake for %q, want %q", why, want)
	}
	out = log.String()
	for _, line := range []string{
		"phone-shell: sleep: awake (" + want + ")\n",
		"phone-shell: sleep: the wake-up count waits on wake lock vendor_hold (foreign; active 1.2s, 4 activations), " + haptics + " (active 300ms)\n",
	} {
		if !strings.Contains(out, line) {
			t.Errorf("no %q:\n%s", line, out)
		}
	}
	c.countCame(4 * time.Second)

	g := c.powerGauges()
	for key, n := range map[string]int64{
		powerlog.HeldKey("vendor_hold", true, powerlog.HeldAbort): 2,
		powerlog.HeldKey("vendor_hold", true, powerlog.HeldWait):  1,
		powerlog.HeldKey(haptics, false, powerlog.HeldWait):       1,
	} {
		if g[key] != n {
			t.Errorf("power log counter %s = %d, want %d", key, g[key], n)
		}
	}
}

// The board says whether it can be woken, the kernel whether it sleeps,
// the keys whether one wakes it (the emulator's do not): phone-charger
// takes the Shell's decision.
func TestOpenSleep(t *testing.T) {
	root := t.TempDir()
	saved := hal.SysRoot
	hal.SysRoot = root
	t.Cleanup(func() { hal.SysRoot = saved })
	for f, v := range map[string]string{"power/state": "freeze mem\n", "class/rtc/rtc0/wakealarm": ""} {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sku := SKU{ID: "test", RTC: SKURTC{Alarm: "absolute"}}
	if _, err := OpenSleep(sku); err == nil || err.Error() != "the board cannot be woken from suspend" {
		t.Errorf("no suspend in the board file: %v", err)
	}
	sku.Suspend = true
	if _, err := OpenSleep(sku); err == nil || err.Error() != "no key can wake this board" {
		t.Errorf("no key that wakes: %v", err)
	}
	p := filepath.Join(root, "class", "input", "input0", "device", "power", "wakeup")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("enabled\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s, err := OpenSleep(sku); err != nil || s.Mode() != "mem" || !s.AbsoluteAlarm {
		t.Errorf("OpenSleep = %+v, %v", s, err)
	}
}
