package powerlog

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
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

// The last night is the longest stretch on battery with the screen off:
// a look at the screen splits the night, the charger ends a stretch, and
// one that ended before since does not count.
func TestLastNight(t *testing.T) {
	n := &night{t0: time.Date(2026, 12, 6, 23, 0, 0, 0, time.UTC)}
	n.add(EvScreenOff, 0, 0, "", map[string]int64{"screen": 0, "bat.ext": 0, "bat.pct": 80})
	n.add(EvSuspend, 30*time.Second, 0, "", map[string]int64{})
	n.add(EvResume, 0, 2*time.Hour, "", map[string]int64{})
	n.add(EvScreenOn, 5*time.Second, 0, "", map[string]int64{"screen": 1})
	n.add(EvScreenOff, 5*time.Minute, 0, "", map[string]int64{"screen": 0})
	n.add(EvSuspend, 30*time.Second, 0, "", map[string]int64{})
	n.add(EvResume, 0, 3*time.Hour, "", map[string]int64{})
	n.add(EvScreenOn, 5*time.Second, 0, "", map[string]int64{"screen": 1})
	first, second := [2]time.Time{n.recs[0].T, n.recs[3].T}, [2]time.Time{n.recs[4].T, n.recs[7].T}
	if from, to := LastNight(n.recs, n.t0); [2]time.Time{from, to} != second {
		t.Errorf("the night: %s..%s, want the second stretch %s..%s", from, to, second[0], second[1])
	}
	if from, to := LastNight(n.recs, second[1].Add(time.Second)); !from.IsZero() || !to.IsZero() {
		t.Errorf("a night that ended before since: %s..%s", from, to)
	}
	n.recs[6].V["bat.ext"] = 1
	if from, to := LastNight(n.recs, n.t0); [2]time.Time{from, to} != first {
		t.Errorf("the charger in the second stretch: %s..%s, want the first %s..%s", from, to, first[0], first[1])
	}
	if from, to := LastNight(nil, n.t0); !from.IsZero() || !to.IsZero() {
		t.Errorf("no records: %s..%s", from, to)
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
