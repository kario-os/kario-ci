package powerlog

import (
	"testing"
	"time"
)

// A morning: on the charger until 07:10, half an hour with the screen on,
// two hours asleep, then the charger again at 85 %. A stretch the charger
// came or went in counts as on external power.
func TestDayOf(t *testing.T) {
	n := &night{t0: time.Date(2026, 12, 14, 7, 0, 0, 0, time.UTC)}
	n.add(EvStart, 0, 0, "", map[string]int64{"screen": 0, "bat.pct": 100, "bat.ext": 1})
	n.add(EvTick, 10*time.Minute, 0, "", map[string]int64{"bat.ext": 0})
	n.add(EvScreenOn, 5*time.Minute, 0, "", map[string]int64{"screen": 1})
	n.add(EvScreenOff, 30*time.Minute, 0, "", map[string]int64{"screen": 0, "bat.pct": 90})
	n.add(EvSuspend, time.Minute, 0, "", map[string]int64{})
	n.add(EvResume, 0, 2*time.Hour, "", map[string]int64{})
	n.add(EvTick, 4*time.Minute, 0, "", map[string]int64{"bat.ext": 1, "bat.pct": 85})
	n.add(EvTick, 20*time.Minute, 0, "", map[string]int64{"bat.pct": 95})

	d := DayOf(n.recs, time.Time{}, time.Time{})
	if d.ScreenOn != 30*time.Minute || d.Awake != 6*time.Minute || d.Asleep != 2*time.Hour || d.Charging != 34*time.Minute {
		t.Fatalf("screen on %v, awake %v, asleep %v, charging %v", d.ScreenOn, d.Awake, d.Asleep, d.Charging)
	}
	want := []Plug{{n.t0.Add(10 * time.Minute), false, 100}, {n.t0.Add(170 * time.Minute), true, 85}}
	if len(d.Charger) != len(want) {
		t.Fatalf("charger %+v", d.Charger)
	}
	for i, p := range want {
		if !d.Charger[i].T.Equal(p.T) || d.Charger[i].In != p.In || d.Charger[i].Pct != p.Pct {
			t.Errorf("charger %d: %+v, want %+v", i, d.Charger[i], p)
		}
	}

	// From 08:00 the sleep begun at 07:46 counts 106 of its 120 minutes.
	d = DayOf(n.recs, n.t0.Add(time.Hour), time.Time{})
	if d.Asleep != 106*time.Minute || d.Awake != 0 || d.ScreenOn != 0 || d.Charging != 24*time.Minute || len(d.Charger) != 1 || !d.Charger[0].In {
		t.Fatalf("from 08:00: %+v", d)
	}
	if d = DayOf(n.recs, time.Time{}, n.t0.Add(45*time.Minute)); d.ScreenOn != 30*time.Minute || d.Asleep != 0 || len(d.Charger) != 1 {
		t.Fatalf("until 07:45: %+v", d)
	}
}
