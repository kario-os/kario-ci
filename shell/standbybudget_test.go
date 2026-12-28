package shell

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/powerlog"
)

// nightRecs: the screen off, awake before the suspend, asleep, then the
// screen on 5 s after the resume at end; uah used over it all.
func nightRecs(end time.Time, awake, asleep time.Duration, uah int64) []powerlog.Record {
	t0 := end.Add(-awake - asleep - 5*time.Second)
	ms := func(d time.Duration) int64 { return d.Milliseconds() }
	return []powerlog.Record{
		{T: t0, Ev: powerlog.EvScreenOff, Full: true, BootID: "b", V: map[string]int64{"screen": 0, "bat.ext": 0, "bat.pct": 80, "bat.uah": 2000000}},
		{T: t0.Add(awake), Ev: powerlog.EvSuspend, Mono: ms(awake), Boot: ms(awake), V: map[string]int64{"bat.uah": 2000000 - uah/100}},
		{T: t0.Add(awake + asleep), Ev: powerlog.EvResume, Mono: ms(awake), Boot: ms(awake + asleep), V: map[string]int64{"bat.uah": 2000000 - uah + uah/100}},
		{T: end, Ev: powerlog.EvScreenOn, Mono: ms(awake + 5*time.Second), Boot: ms(awake + asleep + 5*time.Second), V: map[string]int64{"screen": 1, "bat.uah": 2000000 - uah}},
	}
}

// The night against the bar phone's budget (2500 mAh, a week of light
// use: 6.93 mA for standby): shown from 3 hours on, far above it from
// 1.25 times, with the causes the Shell can tell; not shown under 3
// hours, after a day, or before anything was measured.
func TestStandbyNight(t *testing.T) {
	now := time.Now()
	bar := powerlog.Battery{CapacityMAh: 2500, UseDays: 7}
	day := func(n *standbyNight) string {
		if n == nil {
			return "none"
		}
		return fmt.Sprintf("%.1f h %.2f mA budget %.2f use %.1f standby %.1f asleep %.1f over %v %v %d", n.Hours, n.MA, n.BudgetMA, n.UseDays, n.StandbyDays, n.AsleepPct, n.Over, n.Causes, n.HeartbeatMin)
	}
	for _, c := range []struct {
		name  string
		recs  []powerlog.Record
		b     powerlog.Battery
		every time.Duration
		want  string
	}{
		// 60 000 µAh in 3 h 0 min 35 s = 19.94 mA: 2250 / (24 x 19.94 + 155) = 3.6 days.
		{"a 5-minute heartbeat", nightRecs(now.Add(-time.Hour), 30*time.Second, 3*time.Hour, 60000), bar, 5 * time.Minute,
			"3.0 h 19.94 mA budget 6.93 use 3.6 standby 4.7 asleep 99.7 over true [heartbeat] 5"},
		{"awake a tenth of the night", nightRecs(now.Add(-time.Hour), 20*time.Minute, 3*time.Hour, 60000), bar, 28 * time.Minute,
			"3.3 h 17.99 mA budget 6.93 use 3.8 standby 5.2 asleep 90.0 over true [awake] 0"},
		{"far above, no cause seen", nightRecs(now.Add(-time.Hour), 30*time.Second, 3*time.Hour, 60000), bar, 0,
			"3.0 h 19.94 mA budget 6.93 use 3.6 standby 4.7 asleep 99.7 over true [] 0"},
		{"within the budget", nightRecs(now.Add(-time.Hour), 30*time.Second, 3*time.Hour, 15000), bar, 5 * time.Minute,
			"3.0 h 4.98 mA budget 6.93 use 8.2 standby 18.8 asleep 99.7 over false [] 0"},
		{"no target", nightRecs(now.Add(-time.Hour), 30*time.Second, 3*time.Hour, 60000), powerlog.Battery{CapacityMAh: 3700}, 5 * time.Minute,
			"3.0 h 19.94 mA budget 0.00 use 5.3 standby 7.0 asleep 99.7 over false [] 0"},
		{"under 3 hours", nightRecs(now.Add(-time.Hour), 30*time.Second, 170*time.Minute, 20000), bar, 0, "none"},
		{"more than a day ago", nightRecs(now.Add(-25*time.Hour), 30*time.Second, 3*time.Hour, 60000), bar, 0, "none"},
		{"no log", nil, bar, 0, "none"},
	} {
		if got := day(nightOf(c.recs, now, c.b, c.every)); got != c.want {
			t.Errorf("%s: %s\n want %s", c.name, got, c.want)
		}
	}
}

// The last night, not the longest: 4 hours that ended 4 hours ago after
// 10 that ended 13 hours ago (report 019-power: the Standby page showed
// the night before again); a 2-hour nap since is no night. Its stretch
// is from and until.
func TestStandbyLastNight(t *testing.T) {
	now := time.Now()
	long := nightRecs(now.Add(-13*time.Hour), 30*time.Second, 10*time.Hour, 80000)
	last := nightRecs(now.Add(-4*time.Hour), 30*time.Second, 4*time.Hour, 30000)
	nap := nightRecs(now.Add(-time.Hour), 30*time.Second, 2*time.Hour, 10000)
	last[0].BootID, nap[0].BootID = "b2", "b3"
	n := nightOf(slices.Concat(long, last, nap), now, powerlog.Battery{CapacityMAh: 2500, UseDays: 7}, 0)
	if n == nil {
		t.Fatal("no night")
	}
	// 30 000 µAh in 4 h 0 min 35 s = 7.48 mA.
	if got, want := fmt.Sprintf("%.1f h %.2f mA from %s until %s", n.Hours, n.MA, n.From.Sub(now), n.Until.Sub(now)), "4.0 h 7.48 mA from -8h0m35s until -4h0m0s"; got != want {
		t.Errorf("the night: %s, want %s", got, want)
	}
}

// The Shell measures the night off the loop once the power log's lines
// are written and settings.get carries it until a day after it ended;
// without a battery in the SKU nothing is measured.
func TestStandbyNightInSettings(t *testing.T) {
	c := loopCore(t, t.TempDir())
	writePowerLog(t, c.cfg.StateDir, nightRecs(time.Now().Add(-time.Minute), 30*time.Second, 3*time.Hour, 60000)...)
	measure := func(b *powerlog.Battery) *standbyNight {
		_ = c.onLoop(func() error {
			c.cfg.SKU.Battery, c.keep.pushEvery = b, 5*time.Minute
			if c.sleep.plog == nil {
				// plogAt as in TestBatteryTodayInSettings.
				c.sleep.plog, c.sleep.plogAt = powerlog.Open(filepath.Join(c.cfg.StateDir, powerlog.Name)), time.Now()
			}
			c.sleep.night = nil
			c.measureNight()
			return nil
		})
		for range 50 {
			var n *standbyNight
			_ = c.onLoop(func() error {
				if v, ok := c.settingsGet()["standby_budget"]; ok {
					n = v.(*standbyNight)
				}
				return nil
			})
			if n != nil {
				return n
			}
			time.Sleep(20 * time.Millisecond)
		}
		return nil
	}
	if n := measure(nil); n != nil {
		t.Fatalf("a night without a battery in the SKU: %+v", n)
	}
	n := measure(&powerlog.Battery{CapacityMAh: 2500, UseDays: 7})
	if n == nil || !n.Over || !slices.Equal(n.Causes, []string{"heartbeat"}) || n.HeartbeatMin != 5 || fmt.Sprintf("%.1f", n.UseDays) != "3.6" || fmt.Sprintf("%.2f", n.WakesHour) != "0.33" {
		t.Fatalf("settings.get's standby_budget: %+v", n)
	}
	var stale bool
	_ = c.onLoop(func() error {
		c.sleep.night = &standbyNight{Hours: 8, Until: time.Now().Add(-nightWithin - time.Minute), UseDays: 7}
		_, stale = c.settingsGet()["standby_budget"]
		return nil
	})
	if stale {
		t.Error("settings.get carries a night that ended more than a day ago")
	}
}
