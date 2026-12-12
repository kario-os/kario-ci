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
