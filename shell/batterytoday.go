package shell

import (
	"time"

	"github.com/kario-os/kario/hal/powerlog"
)

// Settings › Battery › Today (28-battery.md §13.5): how the phone spent
// the day since midnight by the power log (hal/powerlog's DayOf), the
// minutes on battery with the screen on, awake with it off and asleep,
// the minutes on the charger, and when the charger went in or out;
// replayed off the loop when the power log starts and when the screen
// comes on, at most every todayEvery.

const todayEvery = 5 * time.Minute

// batteryToday is settings.get's "battery_today": absent without a power
// log (the developer machine) or before anything of the day is in it.
// Minutes' keys are "screen", "awake", "asleep" and "charging".
type batteryToday struct {
	Until   time.Time      `json:"until"`
	Minutes map[string]int `json:"minutes"`
	Charger []todayPlug    `json:"charger,omitempty"`
}

// todayPlug: the charger went in (In) or out at At, the battery at Pct
// percent (-1 unknown).
type todayPlug struct {
	At  time.Time `json:"at"`
	In  bool      `json:"in"`
	Pct int       `json:"pct"`
}

// todayOf is the day of now (in now's time zone) in recs until now, nil
// with nothing of it logged.
func todayOf(recs []powerlog.Record, now time.Time) *batteryToday {
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	d := powerlog.DayOf(recs, midnight, now)
	mins := func(x time.Duration) int { return int(x.Round(time.Minute) / time.Minute) }
	t := &batteryToday{Until: now, Minutes: map[string]int{"screen": mins(d.ScreenOn), "awake": mins(d.Awake), "asleep": mins(d.Asleep), "charging": mins(d.Charging)}}
	sum := 0
	for _, m := range t.Minutes {
		sum += m
	}
	if sum == 0 {
		return nil
	}
	for _, p := range d.Charger {
		t.Charger = append(t.Charger, todayPlug{p.T.In(now.Location()), p.In, p.Pct})
	}
	return t
}

// measureToday replays the day off the loop once the power log's lines
// asked for so far are written. On the loop.
func (c *Core) measureToday() {
	s := &c.sleep
	if s.plog == nil || s.today != nil && time.Since(s.todayAt) < todayEvery {
		return
	}
	s.todayAt = time.Now()
	s.todaySeq++
	seq, plog, state, zone := s.todaySeq, s.plog, c.cfg.StateDir, c.zone()
	go func() {
		plog.Flush()
		recs, _, _ := powerlog.ReadFiles(powerlog.Files(state)...)
		t := todayOf(recs, time.Now().In(zone))
		c.Post(func() {
			if seq == c.sleep.todaySeq {
				c.sleep.today = t
			}
		})
	}()
}

// todayView is the day measured while it is still today.
func (c *Core) todayView() *batteryToday {
	t := c.sleep.today
	if t == nil {
		return nil
	}
	now := time.Now().In(t.Until.Location())
	if y, m, d := now.Date(); t.Until.Year() != y || t.Until.Month() != m || t.Until.Day() != d {
		return nil
	}
	return t
}
