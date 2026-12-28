package shell

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/powerlog"
)

// The day since midnight in the phone's zone: a night asleep across
// midnight counts from midnight, and a stretch the charger came in counts
// as on the charger; nothing logged today is no day.
func TestBatteryToday(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*3600)
	end := time.Date(2026, 12, 14, 6, 59, 0, 0, zone)
	recs := nightRecs(end, 30*time.Second, 8*time.Hour, 60000)
	last := recs[len(recs)-1]
	recs = append(recs, powerlog.Record{T: end.Add(10 * time.Minute), Ev: powerlog.EvTick, Mono: last.Mono + 600000, Boot: last.Boot + 600000,
		V: map[string]int64{"bat.ext": 1, "bat.pct": 81}})
	got := todayOf(recs, end.Add(20*time.Minute))
	// Asleep 22:58:55 to 06:58:55: 6 h 58 min 55 s of it today.
	if got == nil || got.Minutes["asleep"] != 419 || got.Minutes["charging"] != 10 || got.Minutes["screen"] != 0 || got.Minutes["awake"] != 0 {
		t.Fatalf("today: %+v", got)
	}
	if len(got.Charger) != 1 || !got.Charger[0].In || got.Charger[0].Pct != 81 || !got.Charger[0].At.Equal(end.Add(10*time.Minute)) || got.Charger[0].At.Location() != zone {
		t.Fatalf("charger: %+v", got.Charger)
	}
	if n := todayOf(recs, end.Add(24*time.Hour)); n != nil {
		t.Fatalf("tomorrow: %+v", n)
	}
}

// The Shell replays the day off the loop once the power log's lines are
// written, and settings.get carries it until midnight.
func TestBatteryTodayInSettings(t *testing.T) {
	c := loopCore(t, t.TempDir())
	now := time.Now()
	u := now.UTC()
	since := u.Sub(time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC))
	c.locale.zone.Store(time.FixedZone("noon", int((12*time.Hour-since)/time.Second)))
	writePowerLog(t, c.cfg.StateDir, nightRecs(now.Add(-time.Minute), 30*time.Second, 3*time.Hour, 60000)...)
	_ = c.onLoop(func() error {
		// plogAt as setupPowerLog sets it: a log with none takes a tick at
		// the housekeeping's next turn, written off the loop, maybe as the
		// test's directories go.
		c.sleep.plog, c.sleep.plogAt = powerlog.Open(filepath.Join(c.cfg.StateDir, powerlog.Name)), time.Now()
		c.measureToday()
		return nil
	})
	var day *batteryToday
	for range 50 {
		_ = c.onLoop(func() error {
			if v, ok := c.settingsGet()["battery_today"]; ok {
				day = v.(*batteryToday)
			}
			return nil
		})
		if day != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if day == nil || day.Minutes["asleep"] != 180 {
		t.Fatalf("settings.get's battery_today: %+v", day)
	}
	var stale bool
	_ = c.onLoop(func() error {
		c.sleep.today.Until = c.sleep.today.Until.Add(-24 * time.Hour)
		_, stale = c.settingsGet()["battery_today"]
		return nil
	})
	if stale {
		t.Error("settings.get carries yesterday")
	}
}
