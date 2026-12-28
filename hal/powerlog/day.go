package powerlog

import (
	"math"
	"time"
)

// Day is how the phone spent the records' time from..to, for Settings ›
// Battery › Today (28-battery.md §4.2): the time with the screen on, awake
// with it off, suspended and on external power (whatever the screen did
// meanwhile), and each time the charger came or went.
type Day struct {
	ScreenOn, Awake, Asleep, Charging time.Duration
	Charger                           []Plug
}

// A Plug is external power coming (In) or going at T, with the level then
// (Pct, -1 where no line said).
type Plug struct {
	T   time.Time
	In  bool
	Pct int
}

// DayOf is Day of the records from..to (a zero time: no bound). A stretch
// between two lines that began before from counts in the share of it
// after from: a night asleep across midnight is mostly the new day's.
func DayOf(recs []Record, from, to time.Time) Day {
	var d Day
	for _, s := range replayOf(recs, time.Time{}, to).spans {
		share := 1.0
		if !from.IsZero() && s.prev.T.Before(from) {
			if !s.cur.T.After(from) {
				continue
			}
			share = float64(s.cur.T.Sub(from)) / float64(s.cur.T.Sub(s.prev.T))
		}
		part := func(x time.Duration) time.Duration { return time.Duration(math.Round(float64(x) * share)) }
		switch {
		case s.ext:
			d.Charging += part(s.total())
		case s.screen:
			d.ScreenOn += part(s.total())
		default:
			d.Awake += part(s.awake)
			d.Asleep += part(s.asleep)
		}
		was, ok := s.upBefore["bat.ext"]
		now, ok2 := s.upNow["bat.ext"]
		if !ok || !ok2 || was == now {
			continue
		}
		p := Plug{T: s.cur.T, In: now == 1, Pct: -1}
		if v, ok := s.upNow["bat.pct"]; ok {
			p.Pct = int(v)
		}
		d.Charger = append(d.Charger, p)
	}
	return d
}
