package powerlog

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// budgetNight: two hours of standby on battery with the screen off, woken
// once by the RTC and once by the modem, a push heartbeat in between:
// 7260 s logged (2.0167 h), 7200 s of it suspended, 16 150 µAh used =
// 8.01 mA, 30 s awake per wake. With charge (false) only the level falls,
// by 1 %.
func budgetNight(charge bool) *night {
	n := &night{t0: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)}
	uah := func(v int64, m map[string]int64) map[string]int64 {
		if charge {
			m["bat.uah"] = v
		}
		return m
	}
	n.add(EvStart, 0, 0, "", uah(2000000, map[string]int64{"screen": 0, "bat.pct": 80, "bat.ext": 0,
		"ws.alarmtimer.wake": 0, "ws." + ipcrtr + ".wake": 0, ShellBeats: 0}))
	n.add(EvSuspend, 30*time.Second, 0, "", uah(1999950, map[string]int64{}))
	n.add(EvResume, 0, time.Hour, "", uah(1991950, map[string]int64{"ws.alarmtimer.wake": 1}))
	n.add(EvSuspend, 15*time.Second, 0, "", uah(1991900, map[string]int64{ShellBeats: 1}))
	n.add(EvResume, 0, time.Hour, "", uah(1983900, map[string]int64{"ws." + ipcrtr + ".wake": 1, "bat.pct": 79}))
	n.add(EvSuspend, 15*time.Second, 0, "", uah(1983850, map[string]int64{}))
	return n
}

func budgetOf(t *testing.T, n *night, sku string, b Battery) string {
	t.Helper()
	var out bytes.Buffer
	if err := Budget(&out, n.recs, n.t0, n.t0.Add(3*time.Hour), sku, b); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// The bar phone's week of light use on 2500 mAh leaves (0.9 x 2500 / 7 -
// 155) / 24 = 6.93 mA for standby; 8.01 mA lasts 2250 / 192.2 = 11.7
// days with only standby and 2250 / 347.2 = 6.5 days of light use.
func TestBudgetNight(t *testing.T) {
	out := budgetOf(t, budgetNight(true), "ref-t9-qcm6490-4g", Battery{CapacityMAh: 2500, UseDays: 7})
	wantLines(t, out,
		"Budget: ref-t9-qcm6490-4g, 2500 mAh, light use 7 days (28-battery.md §13.1 and §13.4, estimates: 90 % of the capacity counted on, light use 155 mAh a day)",
		"measured: 2.0 h on battery with the screen off",
		"what measured budget within",
		"standby current 8.01 mA (charge_now) 6.93 mA or less (light use 7 days) no",
		"suspended 99.2 % 99 % or more yes",
		"wakes 1.0 an hour 8 or fewer in light standby (4 in deep standby) yes",
		"awake per wake 30.0 s 12.0 s or less no",
		"modem wakes 0.5 an hour the push heartbeats (0.5 an hour) and 1 more yes",
		"At this rate: 11.7 days with only standby, 6.5 days of light use (light use 7 days)",
	)
}

// Both targets: the smaller current is the budget (the flip: 1800 mAh,
// three days of light use leave 16.0 mA, seven days of standby 9.64 mA).
// Without a target only the measurements and the days are shown.
func TestBudgetTargets(t *testing.T) {
	out := budgetOf(t, budgetNight(true), "ref-flip-qcm6490-4g", Battery{CapacityMAh: 1800, UseDays: 3, StandbyDays: 7})
	wantLines(t, out,
		"Budget: ref-flip-qcm6490-4g, 1800 mAh, light use 3 days, standby 7 days",
		"standby current 8.01 mA (charge_now) 9.64 mA or less (standby 7 days) yes",
		"At this rate: 8.4 days with only standby, 4.7 days of light use (light use 3 days, standby 7 days)",
	)
	out = budgetOf(t, budgetNight(true), "oneplus-fajita-t9", Battery{CapacityMAh: 3700})
	wantLines(t, out,
		"Budget: oneplus-fajita-t9, 3700 mAh, no target",
		"standby current 8.01 mA (charge_now) - -",
		"At this rate: 17.3 days with only standby, 9.6 days of light use (no target)",
	)
	if strings.Contains(out, "full charge,") {
		t.Errorf("days on a full charge the gauge did not give:\n%s", out)
	}
	// Report 018's 6T: the gauge's full charge 2766 mAh of the cell's
	// 3700, 2489 mAh counted on: 2489 / 192.2 = 13.0 days with only
	// standby, 2489 / 347.2 = 7.2 of light use. Its report said 3.6 and
	// 3.1 days at 38.2 mA where the battery lasts 2.7 and 2.3.
	aged := budgetNight(true)
	aged.recs[0].V["bat.full_uah"] = 2766000
	wantLines(t, budgetOf(t, aged, "oneplus-fajita-t9", Battery{CapacityMAh: 3700}),
		"At this rate: 17.3 days with only standby, 9.6 days of light use (no target)",
		"On this battery's full charge, 2766 mAh (75 % of 3700): 13.0 days with only standby, 7.2 days of light use",
	)
	// A full charge within the gauge's error of the capacity adds nothing.
	aged.recs[0].V["bat.full_uah"] = 3600000
	if out := budgetOf(t, aged, "oneplus-fajita-t9", Battery{CapacityMAh: 3700}); strings.Contains(out, "full charge,") {
		t.Errorf("a full charge at 97 %% of the capacity:\n%s", out)
	}
	out = budgetOf(t, budgetNight(true), "x", Battery{CapacityMAh: 1000, UseDays: 7})
	wantLines(t, out, "standby current 8.01 mA (charge_now) none: light use alone takes the battery (light use 7 days) -")
}

// Without charge_now the current is the level's fall as a share of the
// capacity: 1 % of 2500 mAh in 2.0167 h = 12.40 mA. A level that did not
// fall gives no current and no days; time on the charger or with the
// screen on is not standby.
func TestBudgetWithoutCharge(t *testing.T) {
	out := budgetOf(t, budgetNight(false), "ref-t9-qcm6490-4g", Battery{CapacityMAh: 2500, UseDays: 7})
	wantLines(t, out, "standby current 12.40 mA (the level's fall, of 2500 mAh) 6.93 mA or less (light use 7 days) no")

	n := budgetNight(false)
	n.recs[4].V["bat.pct"] = 80
	out = budgetOf(t, n, "ref-t9-qcm6490-4g", Battery{CapacityMAh: 2500, UseDays: 7})
	wantLines(t, out, "standby current unknown (no charge_now, the level did not fall) 6.93 mA or less (light use 7 days) -")
	if strings.Contains(out, "At this rate") {
		t.Errorf("days without a current:\n%s", out)
	}

	for name, key := range map[string]string{"charger": "bat.ext", "screen on": "screen"} {
		n := budgetNight(true)
		n.recs[0].V[key] = 1
		out := budgetOf(t, n, "x", Battery{CapacityMAh: 2500, UseDays: 7})
		if !strings.Contains(out, "nothing to measure: no time on battery with the screen off") {
			t.Errorf("%s all the time:\n%s", name, out)
		}
	}
}

// Measure is what Budget prints (TestBudgetNight's numbers); under a
// minute nothing is measured.
func TestMeasure(t *testing.T) {
	n := budgetNight(true)
	m := Measure(n.recs, n.t0, n.t0.Add(3*time.Hour), Battery{CapacityMAh: 2500, UseDays: 7})
	got := fmt.Sprintf("%s %.2f %v %v %.2f %v %q %.3f %.1f %.1f %.1f %s %.1f %.1f", m.Logged, m.MA, m.Known, m.FromLevel, m.BudgetMA, m.HasBudget,
		m.Why, m.Asleep, m.Wakes, m.Modem, m.Beats, m.AwakePerWake, m.StandbyDays, m.UseDays)
	if want := `2h1m0s 8.01 true false 6.93 true "light use 7 days" 0.992 1.0 0.5 0.5 30s 11.7 6.5`; got != want {
		t.Errorf("Measure: %s, want %s", got, want)
	}
	if m := Measure(budgetNight(false).recs, n.t0, n.t0.Add(3*time.Hour), Battery{CapacityMAh: 2500}); !m.Known || !m.FromLevel || m.HasBudget || fmt.Sprintf("%.2f", m.MA) != "12.40" {
		t.Errorf("from the level, no target: %+v", m)
	}
	if m := Measure(n.recs, n.t0, n.t0.Add(30*time.Second), Battery{CapacityMAh: 2500, UseDays: 7}); m.Logged >= time.Minute || m.Known || m.HasBudget || m.UseDays != 0 {
		t.Errorf("half a minute: %+v", m)
	}
}

// phaseNight: three hours on battery with the screen off, a wake every 10
// minutes (9 min 50 s suspended, 10 s awake), the first hour in light
// standby and the next two in deep standby, each line with the phase as
// the Shell writes it (a wake's is its suspend's): 6 wakes an hour in
// each, 10 s awake per wake.
func phaseNight() *night {
	n := &night{t0: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)}
	line := func(ev string, awake, asleep time.Duration, phase string, v map[string]int64) {
		n.add(ev, awake, asleep, "", v)
		n.recs[len(n.recs)-1].Standby = phase
	}
	for i := range 18 {
		phase, awake, v := "light", 10*time.Second, map[string]int64(nil)
		if i >= 6 {
			phase = "deep"
		}
		if i == 0 {
			awake, v = 0, map[string]int64{"screen": 0, "bat.pct": 80, "bat.ext": 0, "ws.alarmtimer.wake": 0}
		}
		line(EvSuspend, awake, 0, phase, v)
		line(EvResume, 0, 10*time.Minute-10*time.Second, phase, map[string]int64{"ws.alarmtimer.wake": int64(i + 1)})
	}
	line(EvSuspend, 10*time.Second, 0, "deep", nil)
	return n
}

// Lines that say the standby phase get a row of wakes for each: the
// hour of light standby within its 8, the two of deep standby over its 4
// at the same 6 an hour. The old code judged the night as a whole
// against 8: within. A log with phases and no deep standby has no rate
// for it; one without phases (a Shell before 2026-12-07) keeps the one
// row against 8.
func TestBudgetWakesByPhase(t *testing.T) {
	b := Battery{CapacityMAh: 2500, UseDays: 7}
	out := budgetOf(t, phaseNight(), "ref-t9-qcm6490-4g", b)
	wantLines(t, out,
		"measured: 3.0 h on battery with the screen off",
		"wakes in light standby 6.0 an hour in 1.0 h 8 or fewer yes",
		"wakes in deep standby 6.0 an hour in 2.0 h 4 or fewer no",
		"awake per wake 10.0 s 12.0 s or less yes",
	)
	if strings.Contains(out, "in light standby (") {
		t.Errorf("the whole night's row beside the phases':\n%s", out)
	}

	light := phaseNight()
	for i := range light.recs {
		light.recs[i].Standby = "light"
	}
	wantLines(t, budgetOf(t, light, "ref-t9-qcm6490-4g", b),
		"wakes in light standby 6.0 an hour in 3.0 h 8 or fewer yes",
		"wakes in deep standby - (0.0 s in it) 4 or fewer -",
	)

	old := phaseNight()
	for i := range old.recs {
		old.recs[i].Standby = ""
	}
	out = budgetOf(t, old, "ref-t9-qcm6490-4g", b)
	wantLines(t, out, "wakes 6.0 an hour 8 or fewer in light standby (4 in deep standby) yes")
	if strings.Contains(out, "wakes in") {
		t.Errorf("rows by phase from a log without phases:\n%s", out)
	}
}

// Measure's time and wakes by phase: a line without a phase in a log
// with them (an older Shell's before the update) counts as light.
func TestMeasurePhases(t *testing.T) {
	n := phaseNight()
	b := Battery{CapacityMAh: 2500, UseDays: 7}
	got := func(m Measured) string {
		return fmt.Sprintf("%v %s %s %.1f %.1f %.1f", m.Phases, m.Light, m.Deep, m.LightWakes, m.DeepWakes, m.Wakes)
	}
	if m, want := Measure(n.recs, n.t0, n.t0.Add(3*time.Hour), b), "true 1h0m0s 2h0m0s 6.0 6.0 6.0"; got(m) != want {
		t.Errorf("Measure: %s, want %s", got(m), want)
	}
	for i := range 12 {
		n.recs[i].Standby = ""
	}
	if m, want := Measure(n.recs, n.t0, n.t0.Add(3*time.Hour), b), "true 1h0m0s 2h0m0s 6.0 6.0 6.0"; got(m) != want {
		t.Errorf("the light hour's lines without a phase: %s, want %s", got(m), want)
	}
	// From 01:30: 1.5 h, all of it deep.
	if m, want := Measure(n.recs, n.t0.Add(90*time.Minute), n.t0.Add(3*time.Hour), b), "true 0s 1h30m0s 0.0 6.0 6.0"; got(m) != want {
		t.Errorf("from 01:30: %s, want %s", got(m), want)
	}
	old := budgetNight(true)
	if m := Measure(old.recs, old.t0, old.t0.Add(3*time.Hour), b); m.Phases || m.Light != m.Logged || m.LightWakes != m.Wakes {
		t.Errorf("a log without phases: %+v", m)
	}
}

// The last night is the last stretch on battery with the screen off of at
// least least, though one before it was longer: a look at the screen
// splits the night, a shorter stretch is a nap, the charger ends a
// stretch, and one that ended before since does not count. Three
// stretches of 2 h, 3 h and 1.5 h (and 35 s each); the old code took the
// longest, the second, however long least.
func TestLastNight(t *testing.T) {
	n := &night{t0: time.Date(2026, 12, 6, 23, 0, 0, 0, time.UTC)}
	n.add(EvScreenOff, 0, 0, "", map[string]int64{"screen": 0, "bat.ext": 0, "bat.pct": 80})
	for i, asleep := range []time.Duration{2 * time.Hour, 3 * time.Hour, 90 * time.Minute} {
		if i > 0 {
			n.add(EvScreenOff, 5*time.Minute, 0, "", map[string]int64{"screen": 0})
		}
		n.add(EvSuspend, 30*time.Second, 0, "", map[string]int64{})
		n.add(EvResume, 0, asleep, "", map[string]int64{})
		n.add(EvScreenOn, 5*time.Second, 0, "", map[string]int64{"screen": 1})
	}
	stretch := func(i int) [2]time.Time { return [2]time.Time{n.recs[4*i].T, n.recs[4*i+3].T} }
	for _, c := range []struct {
		name  string
		since time.Time
		least time.Duration
		want  [2]time.Time
	}{
		{"the last, shorter than the one before", n.t0, time.Hour, stretch(2)},
		{"a nap after the night", n.t0, 2 * time.Hour, stretch(1)},
		{"none long enough", n.t0, 4 * time.Hour, [2]time.Time{}},
		{"all ended before since", stretch(2)[1].Add(time.Second), time.Hour, [2]time.Time{}},
	} {
		if from, to := LastNight(n.recs, c.since, c.least); [2]time.Time{from, to} != c.want {
			t.Errorf("%s: %s..%s, want %s..%s", c.name, from, to, c.want[0], c.want[1])
		}
	}
	n.recs[10].V["bat.ext"] = 1
	if from, to := LastNight(n.recs, n.t0, time.Hour); [2]time.Time{from, to} != stretch(1) {
		t.Errorf("the charger in the last stretch: %s..%s, want the one before %s..%s", from, to, stretch(1)[0], stretch(1)[1])
	}
	if from, to := LastNight(nil, n.t0, time.Hour); !from.IsZero() || !to.IsZero() {
		t.Errorf("no records: %s..%s", from, to)
	}
}

// Report 019-power's three nights on the 6T, each as the Shell measures it
// when the screen comes on (a day back, 3 hours or more, as
// shell/standbybudget.go asks), and Measure's numbers as the Standby page
// shows them. The logs are the phone's, trimmed to each line's time,
// event, clocks, boot and standby phase and the screen's and the
// battery's values. The photos of the page: night 1's at 23:06 (12 h 53
// min, 97.5 %, 5.8 wakes, 42.8 mAh an hour) and night 2's (16 h 21 min,
// 97.8 %, 5.2, 41.0); night 3's showed night 2's again, which the old code
// still took as the longest within a day, as it still took night 1's
// 12 h 53 min at 07:26.
func TestLastNight019(t *testing.T) {
	const at = "2006-01-02 15:04:05"
	for _, c := range []struct {
		file, now, from, to, page string
	}{
		{"019-night1.jsonl", "2026-12-23T23:06:14Z", "2026-12-23 10:13:01", "2026-12-23 23:06:13", "12 h 53 min 97.5 % 5.8 42.8"},
		{"019-night1.jsonl", "2026-12-24T07:26:49Z", "2026-12-23 23:09:04", "2026-12-24 04:59:21", "5 h 50 min 97.7 % 5.3 43.3"},
		{"019-nights2-3.jsonl", "2026-12-25T03:08:49Z", "2026-12-24 10:46:41", "2026-12-25 03:08:08", "16 h 21 min 97.8 % 5.2 36.5"},
		{"019-nights2-3.jsonl", "2026-12-25T11:03:29Z", "2026-12-25 03:59:33", "2026-12-25 10:57:21", "6 h 57 min 97.2 % 6.7 36.4"},
	} {
		recs, bad, err := ReadFile(filepath.Join("testdata", c.file))
		if err != nil || bad != 0 {
			t.Fatalf("%s: %d bad lines, %v", c.file, bad, err)
		}
		now, err := time.Parse(time.RFC3339, c.now)
		if err != nil {
			t.Fatal(err)
		}
		recs = slices.DeleteFunc(recs, func(r Record) bool { return r.T.After(now) })
		from, to := LastNight(recs, now.Add(-24*time.Hour), 3*time.Hour)
		if f, e := from.UTC().Format(at), to.UTC().Format(at); f != c.from || e != c.to {
			t.Errorf("%s at %s: %s..%s, want %s..%s", c.file, c.now, f, e, c.from, c.to)
			continue
		}
		m := Measure(recs, from, to, Battery{CapacityMAh: 3700})
		s := int(m.Logged.Seconds())
		if got := fmt.Sprintf("%d h %d min %.1f %% %.1f %.1f", s/3600, s%3600/60, 100*m.Asleep, m.Wakes, m.MA); got != c.page {
			t.Errorf("%s at %s: %s, want %s", c.file, c.now, got, c.page)
		}
	}
}

// Flush returns once the lines asked for before it are in the file.
func TestFlush(t *testing.T) {
	mono, boot := time.Minute, time.Minute
	fakeBoard(t, &mono, &boot)
	path := filepath.Join(t.TempDir(), Name)
	l := Open(path)
	l.Add(EvStart, "", "", nil)
	l.Add(EvScreenOn, "key", "", nil)
	l.Flush()
	if got := lines(t, path); len(got) != 2 || got[1].Ev != EvScreenOn {
		t.Fatalf("after Flush: %+v", got)
	}
}

func TestLoadBattery(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	id, b, err := LoadBattery(write("t9.json", `{"id": "ref-t9-qcm6490-4g", "board": "qcm6490-ref", "battery": {"capacity_mah": 2500, "use_target_days": 7}}`))
	if err != nil || id != "ref-t9-qcm6490-4g" || b == nil || *b != (Battery{CapacityMAh: 2500, UseDays: 7}) {
		t.Errorf("LoadBattery: %q %+v %v", id, b, err)
	}
	if _, b, err := LoadBattery(write("qemu.json", `{"id": "qemu-t9"}`)); b != nil || err != nil {
		t.Errorf("no battery: %+v %v", b, err)
	}
	if _, b, err := LoadBattery(filepath.Join(dir, "none.json")); b != nil || err != nil {
		t.Errorf("no file: %+v %v", b, err)
	}
	for name, body := range map[string]string{"broken.json": `{"id": `, "nocap.json": `{"id": "x", "battery": {"use_target_days": 7}}`} {
		if _, _, err := LoadBattery(write(name, body)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
