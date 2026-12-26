package shell

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/powerlog"
)

// beatSleeper is a night the modem ends 5 minutes before the RTC would
// have; with resumed set, pushd's heartbeat reaches the Shell after the
// kernel resumed and before the Shell hears of the wake.
type beatSleeper struct {
	*nightSleeper
	resumed func()
}

func (s *beatSleeper) WokenBy() string {
	if f := s.resumed; f != nil {
		s.resumed = nil
		done := make(chan struct{})
		s.c.Post(func() { f(); close(done) })
		<-done
	}
	return s.nightSleeper.WokenBy()
}

// beatNight is a bar phone with nothing to do whose modem has just woken it.
func beatNight(t *testing.T, rtc bool, resumed func(c *Core)) *Core {
	t.Helper()
	c, ns := nightCore(t, SKU{ID: "test-bar"})
	ns.by = func(wake time.Time) string {
		if rtc {
			moveTo(c, wake)
			return "alarmtimer"
		}
		moveTo(c, wake.Add(-5*time.Minute))
		return "modem"
	}
	s := &beatSleeper{nightSleeper: ns}
	if resumed != nil {
		s.resumed = func() { resumed(c) }
		c.sleep.plog = powerlog.Open(filepath.Join(t.TempDir(), powerlog.Name))
	}
	c.sleep.sys = s
	sleepNight(t, c)
	return c
}

// sleepsAt says whether the housekeeping at off from the wake suspends the
// phone (a suspend that went through, not one its plan called off), and
// lets that suspend end.
func sleepsAt(t *testing.T, c *Core, off time.Duration) bool {
	t.Helper()
	moveTo(c, c.sleep.woke.Add(off))
	n := c.sleep.sleeps
	c.checkSleep()
	if !c.sleep.going {
		return false
	}
	for end := time.After(10 * time.Second); c.sleep.going; {
		select {
		case f := <-c.ev:
			f()
		case <-end:
			t.Fatal("the phone did not wake")
		}
	}
	return c.sleep.sleeps > n
}

// beatState is what the heartbeat's early suspend depends on, for failures.
func beatState(c *Core) string {
	s := &c.sleep
	at, line := "none", "none"
	if !s.beatAt.IsZero() {
		at = s.beatAt.Sub(s.woke).String() + " after the wake"
	}
	if !c.keep.lastPush.IsZero() {
		line = c.keep.lastPush.Sub(s.woke).String() + " after the wake"
	}
	return fmt.Sprintf("awake for %q; heartbeat %s, brought %d (%d at the suspend), RTC's wake %v, housekeeping %s after the wake, pushd's last line %s",
		s.why, at, s.brought, s.broughtAtGo, s.rtcWoke, s.housekept.Sub(s.woke), line)
}

// docs/28 §13.2: a wake that brought only the push gateway's heartbeat
// stayed awakeAfterWake (51 a day, ~0.15 mA on a bar phone). Now it
// suspends again beatSettle after the heartbeat; a push or data on an
// app's own connection in the same wake, or a wake the RTC rang for,
// keeps the whole window.
func TestHeartbeatOnlyWakeSleepsSoon(t *testing.T) {
	const beat = 500 * time.Millisecond
	for _, tc := range []struct {
		name    string
		rtc     bool
		resumed bool
		before  func(c *Core)
		after   func(c *Core)
		soon    bool
	}{
		{name: "only the heartbeat", soon: true},
		{name: "heard before the wake", resumed: true, soon: true},
		{name: "a push after it", after: func(c *Core) { c.netWake("com.example", powerlog.NetPush) }},
		{name: "a push before it", before: func(c *Core) { c.netWake("com.example", powerlog.NetPush) }},
		{name: "data on an own connection", after: func(c *Core) { c.keepaliveUsed("com.example", keepData) }},
		{name: "the RTC's wake", rtc: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var resumed func(c *Core)
			if tc.resumed {
				resumed = func(c *Core) { c.pushWindow(28 * time.Minute); c.heartbeatCame() }
			}
			c := beatNight(t, tc.rtc, resumed)
			log := screenLogTo(t)
			if !tc.resumed {
				moveTo(c, c.sleep.woke.Add(beat))
				if tc.before != nil {
					tc.before(c)
				}
				c.pushWindow(28 * time.Minute)
				c.heartbeatCame()
			}
			if tc.after != nil {
				tc.after(c)
			}
			settled := beatSettle
			if !tc.resumed {
				settled += beat
			}
			if sleepsAt(t, c, settled-100*time.Millisecond) {
				t.Fatalf("suspended %s after the heartbeat, before beatSettle", beatSettle-100*time.Millisecond)
			}
			// The heartbeat's time is read a few microseconds after the
			// test set the clock.
			slept := sleepsAt(t, c, settled+10*time.Millisecond)
			if slept != tc.soon {
				t.Fatalf("suspended at beatSettle after the heartbeat: %v, want %v (%s)", slept, tc.soon, beatState(c))
			}
			if !tc.soon {
				if sleepsAt(t, c, awakeAfterWake-100*time.Millisecond) {
					t.Fatal("suspended before awakeAfterWake")
				}
				if !sleepsAt(t, c, awakeAfterWake) {
					t.Fatalf("awake after awakeAfterWake (%s)", beatState(c))
				}
			}
			if got := strings.Contains(log.String(), "; the wake brought only the push heartbeat\n"); got != tc.soon {
				t.Errorf("the plan says the wake brought only the heartbeat: %v, want %v\n%s", got, tc.soon, log.String())
			}
		})
	}
}

// The heartbeat's own timer suspends the phone, without waiting for the
// next housekeeping (offTick, 5 s with the screen off), once one has run
// in the wake; before that the housekeeping's periodic work comes first.
func TestHeartbeatOnlyWakeSleepsOnItsOwn(t *testing.T) {
	for _, housekept := range []bool{true, false} {
		t.Run(map[bool]string{true: "housekeeping ran", false: "no housekeeping yet"}[housekept], func(t *testing.T) {
			c := beatNight(t, false, nil)
			if housekept {
				c.checkSleep()
			}
			c.pushWindow(28 * time.Minute)
			c.heartbeatCame()
			n := c.sleep.sleeps
			for end := time.After(beatSettle + time.Second); !c.sleep.going; {
				select {
				case f := <-c.ev:
					f()
				case <-end:
					if housekept {
						t.Fatalf("no suspend %s after the heartbeat (awake for %q)", beatSettle+time.Second, c.sleep.why)
					}
					c.checkSleep()
					if !c.sleep.going {
						t.Fatalf("the housekeeping after the heartbeat did not suspend (awake for %q)", c.sleep.why)
					}
				}
			}
			if d := c.now().Sub(c.sleep.woke); housekept && (d < beatSettle || d > beatSettle+time.Second) {
				t.Errorf("suspended %s after the wake, want about %s", d.Round(10*time.Millisecond), beatSettle)
			}
			for c.sleep.going {
				(<-c.ev)()
			}
			if c.sleep.sleeps == n {
				t.Fatalf("the suspend was called off (%s)", beatState(c))
			}
		})
	}
}
