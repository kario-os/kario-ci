package powerlog

import (
	"bytes"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// emDomain writes a domain of the energy model under debugfs: its files
// (cpus, flags, units) and a state per kHz with its power.
func emDomain(set func(string, string), dir string, files map[string]string, states []string, khz, power []int64) {
	base := "sys/kernel/debug/energy_model/" + dir + "/"
	for f, body := range files {
		set(base+f, body)
	}
	for i, k := range khz {
		st := base + states[i] + "/"
		set(st+"frequency", strconv.FormatInt(k, 10))
		set(st+"power", strconv.FormatInt(power[i], 10))
		set(st+"cost", "1")
	}
}

func psNames(khz []int64, prefix string) []string {
	var out []string
	for _, k := range khz {
		out = append(out, prefix+strconv.FormatInt(k, 10))
	}
	return out
}

// The full line holds each CPU domain's energy model by its policy, its
// states in order (debugfs lists ps:1228800 before ps:300000), with the
// unit decided from its flags and the kernel's version; a device's model
// (the GPU's: no cpus) is left out. The lines hold the busy time of the
// CPUs in a model that are online; the next line only what rose, and no
// model; a log opened again (a Shell's start) writes it again. A board
// without a model has neither.
func TestEnergyModelInTheLines(t *testing.T) {
	mono, boot := time.Minute, time.Minute
	set := fakeBoard(t, &mono, &boot)
	path := filepath.Join(t.TempDir(), Name)
	l := Open(path)
	l.Sync(EvStart, "", "", nil)
	if recs := lines(t, path); recs[0].EM != nil || slices.ContainsFunc(slices.Collect(maps.Keys(recs[0].V)), isBusyKey) {
		t.Fatalf("a board without a model: em %v, line %v", recs[0].EM, recs[0].V)
	}

	set("proc/sys/kernel/osrelease", "7.1.0-rc1-g5d2a3c")
	set("sys/devices/system/cpu/cpufreq/policy4/related_cpus", "4-7")
	set("proc/stat", "cpu  100 0 50 1000 10 5 5 0 0 0\ncpu0 50 0 25 500 5 2 2 0 0 0\ncpu4 30 0 10 400 0 1 1 0 0 0\nintr 12345 0 0\n")
	little, big := []int64{300000, 1228800, 1766400}, []int64{825600, 1996800, 2803200}
	emDomain(set, "cpu0", map[string]string{"cpus": "0-3", "flags": "0x1"}, psNames(little, "ps:"), little, []int64{50000, 260000, 520000})
	emDomain(set, "cpu4", map[string]string{"cpus": "5-7,4", "flags": "0x1"}, psNames(big, "ps:"), big, []int64{180000, 700000, 1500000})
	emDomain(set, "5000000.gpu", map[string]string{"flags": "0x1"}, []string{"ps:257000"}, []int64{257000}, []int64{900000})
	path = filepath.Join(t.TempDir(), Name)
	l = Open(path)
	l.Sync(EvStart, "", "", nil)
	set("proc/stat", "cpu  110 0 50 1000 10 5 5 0 0 0\ncpu0 50 0 25 500 5 2 2 0 0 0\ncpu4 40 0 10 400 0 1 1 0 0 0\nintr 12345 0 0\n")
	l.Sync(EvTick, "", "", nil)
	Open(path).Sync(EvStart, "", "", nil)

	recs := lines(t, path)
	if len(recs) != 3 {
		t.Fatalf("%d lines", len(recs))
	}
	from := "flags 0x1, kernel 7.1"
	want := map[string]Energy{
		"policy0": {CPUs: []int{0, 1, 2, 3}, KHz: little, Power: []int64{50000, 260000, 520000}, Unit: UnitMicro, From: from},
		"policy4": {CPUs: []int{4, 5, 6, 7}, KHz: big, Power: []int64{180000, 700000, 1500000}, Unit: UnitMicro, From: from},
	}
	if !reflect.DeepEqual(recs[0].EM, want) || !reflect.DeepEqual(recs[2].EM, want) {
		t.Errorf("energy models %+v and %+v, want %+v", recs[0].EM, recs[2].EM, want)
	}
	if recs[1].EM != nil {
		t.Errorf("a line after the first holds the model: %+v", recs[1].EM)
	}
	// cpu0: 50+25+2+2 ticks, cpu4: 30+10+1+1, then 40+10+1+1; the others
	// are offline (not in /proc/stat).
	for i, want := range []map[string]int64{
		{busyKey(0): 790, busyKey(4): 420, "stat.busy_ms": 1600},
		{busyKey(4): 520, "stat.busy_ms": 1700},
		{busyKey(0): 790, busyKey(4): 520, "stat.busy_ms": 1700},
	} {
		got := map[string]int64{}
		for k, v := range recs[i].V {
			if isBusyKey(k) || k == "stat.busy_ms" {
				got[k] = v
			}
		}
		if !maps.Equal(got, want) {
			t.Errorf("line %d: busy %v, want %v", i, got, want)
		}
	}
}

func isBusyKey(k string) bool { return strings.HasPrefix(k, "stat.cpu") }

// The unit of a model's power, by the kernel's layout: units on 5.10 to
// 5.18, flags since 5.19 (bit 0 milliwatts on 5.19, microwatts since 6.0;
// bit 2 artificial), neither on 5.4 (pd0, cs:<kHz>, milliwatts); without
// the kernel's version, by the numbers.
func TestEnergyModelUnits(t *testing.T) {
	khz := []int64{300000, 1766400}
	for _, tc := range []struct {
		name, release string
		files         map[string]string
		dir, prefix   string
		power         []int64
		unit, from    string
	}{
		{"7.1", "7.1.0-rc1", map[string]string{"flags": "0x1"}, "cpu0", "ps:", []int64{50000, 520000}, UnitMicro, "flags 0x1, kernel 7.1"},
		{"6.0", "6.0.19", map[string]string{"flags": "0x3"}, "cpu0", "ps:", []int64{50000, 520000}, UnitMicro, "flags 0x3, kernel 6.0"},
		{"5.19", "5.19.17-android", map[string]string{"flags": "0x1"}, "cpu0", "ps:", []int64{50, 520}, UnitMilli, "flags 0x1, kernel 5.19"},
		{"5.19 bogoWatts", "5.19.17", map[string]string{"flags": "0"}, "cpu0", "ps:", []int64{50, 520}, UnitAbstract, "flags 0"},
		{"artificial", "6.6.30", map[string]string{"flags": "0x5"}, "cpu0", "ps:", []int64{1, 2}, UnitAbstract, "flags 0x5: artificial"},
		{"5.15", "5.15.104", map[string]string{"units": "milliWatts"}, "cpu0", "ps:", []int64{50, 520}, UnitMilli, "units milliWatts"},
		{"5.15 bogoWatts", "5.15.104", map[string]string{"units": "bogoWatts"}, "cpu0", "ps:", []int64{3, 40}, UnitAbstract, "units bogoWatts"},
		{"5.4", "5.4.289", map[string]string{}, "pd0", "cs:", []int64{50, 520}, UnitMilli, "no flags or units: a kernel before 5.10"},
		{"no version, uW", "", map[string]string{"flags": "0x1"}, "cpu0", "ps:", []int64{50000, 520000}, UnitMicro, "flags 0x1, no kernel version: by the numbers"},
		{"no version, mW", "", map[string]string{"flags": "0x1"}, "cpu0", "ps:", []int64{50, 520}, UnitMilli, "flags 0x1, no kernel version: by the numbers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mono, boot := time.Minute, time.Minute
			set := fakeBoard(t, &mono, &boot)
			if tc.release != "" {
				set("proc/sys/kernel/osrelease", tc.release)
			}
			tc.files["cpus"] = "0-3"
			emDomain(set, tc.dir, tc.files, psNames(khz, tc.prefix), khz, tc.power)
			em := energyModel()
			want := map[string]Energy{"policy0": {CPUs: []int{0, 1, 2, 3}, KHz: khz, Power: tc.power, Unit: tc.unit, From: tc.from}}
			if !reflect.DeepEqual(em, want) {
				t.Errorf("%+v, want %+v", em, want)
			}
		})
	}
}

func TestCPUList(t *testing.T) {
	for in, want := range map[string][]int{"0-3": {0, 1, 2, 3}, "4-7\n": {4, 5, 6, 7}, "0,2-3": {0, 2, 3}, "6,4-5": {4, 5, 6}, "": nil, "x": nil, "3-1": nil} {
		if got := cpuList(in); !slices.Equal(got, want) {
			t.Errorf("cpuList(%q) = %v, want %v", in, got, want)
		}
	}
}

var p4KHz = []int64{825600, 1996800, 2803200}

// energyNight: 10 minutes with the screen on, 91 s awake with it off
// around a suspend (the last 30 s with a CPU's busy time gone wrong), then
// 5 minutes on external power; policy0 has a model in uW, policy4 an
// artificial one.
func energyNight() *night {
	n := &night{t0: time.Date(2026, 12, 6, 23, 0, 0, 0, time.UTC)}
	busy := map[string]int64{"screen": 1, "bat.ext": 0, "bat.pct": 100}
	for c := range 8 {
		busy[busyKey(c)] = 0
	}
	n.add(EvStart, 0, 0, "", busy)
	n.fq(map[string]Freq{"policy0": {KHz: p0KHz, Ms: make([]int64, 5)}, "policy4": {KHz: p4KHz, Ms: make([]int64, 3)}})
	n.recs[0].EM = map[string]Energy{
		"policy0": {CPUs: []int{0, 1, 2, 3}, KHz: p0KHz, Power: []int64{50000, 120000, 220000, 400000, 650000}, Unit: UnitMicro, From: "flags 0x1, kernel 7.1"},
		"policy4": {CPUs: []int{4, 5, 6, 7}, KHz: p4KHz, Power: []int64{1, 2, 3}, Unit: UnitAbstract, From: "flags 0x5: artificial"},
	}
	n.add(EvScreenOff, 10*time.Minute, 0, "", map[string]int64{"screen": 0, busyKey(0): 200000, busyKey(1): 100000, busyKey(2): 100000, busyKey(4): 50000})
	n.fq(map[string]Freq{"policy0": {Up: []int64{300000, 0, 0, 300000}}, "policy4": {Up: []int64{600000}}})
	n.add(EvSuspend, time.Minute, 0, "", map[string]int64{busyKey(0): 206000})
	n.fq(map[string]Freq{"policy0": {Up: []int64{60000}}, "policy4": {Up: []int64{60000}}})
	n.add(EvResume, time.Second, time.Hour, "", map[string]int64{busyKey(1): 100500})
	n.fq(map[string]Freq{"policy0": {Up: []int64{1000}}, "policy4": {Up: []int64{1000}}})
	n.add(EvTick, 30*time.Second, 0, "", map[string]int64{busyKey(2): 99_999_999})
	n.fq(map[string]Freq{"policy0": {Up: []int64{30000}}, "policy4": {Up: []int64{30000}}})
	n.add(EvTick, 5*time.Minute, 0, "", map[string]int64{"bat.ext": 1, busyKey(0): 356000})
	n.fq(map[string]Freq{"policy0": {Up: []int64{0, 0, 0, 0, 300000}}, "policy4": {Up: []int64{300000}}})
	return n
}

// Each policy's energy and mean power by state, every number worked out
// by hand; a policy whose model has no unit, or has no model, is unknown,
// never 0; the same model in mW gives the same numbers; and without a
// model the table has no energy at all and the CPUs' busy time changes
// nothing else.
func TestReportEnergy(t *testing.T) {
	report := func(recs []Record) string {
		var out bytes.Buffer
		if err := Report(&out, recs, time.Time{}, time.Time{}); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	n := energyNight()
	policy4 := []string{
		"policy4 (MHz) counted of awake not read 826 - 1997 2803 avg energy (est.) mean (est.)",
		"screen on 10.0 min 100 % - 100 % - 0 % 0 % 826 MHz unknown -",
		"awake, screen off 1.5 min 100 % - 100 % - 0 % 0 % 826 MHz unknown -",
		"on external power 5.0 min 100 % - 100 % - 0 % 0 % 826 MHz unknown -",
	}
	want := append([]string{
		"Time at each frequency while awake (each clock's range in four bands, MHz; avg: the mean frequency over the time counted; the GPU counts only while powered, the other devfreq devices only while in use)",
		"policy0 (MHz) counted of awake not read 300 600 900 1200-1500 avg energy (est.) mean (est.)",
		// Busy 400 s (cpu0 200 s, cpu1 and cpu2 100 s each), half the time
		// at 300 MHz (50 mW), half at 1200 MHz (400 mW): 400 s x 225 mW =
		// 90 J = 25.0 mWh, 5.6 at 50 mW, 44.4 at 400 mW; 90 J / 600 s.
		"screen on 10.0 min 100 % - 50 % 0 % 0 % 50 % 750 MHz 25.0 mWh (5.6-44.4) 150 mW",
		// 6 s + 0.5 s busy at 300 MHz in the 61 s that can be told (the
		// last 30 s have a CPU busy longer than awake): 325 mJ = 0.09 mWh,
		// 325 mJ / 61 s = 5.3 mW.
		"awake, screen off 1.5 min 100 % - 100 % 0 % 0 % 0 % 300 MHz 0.09 mWh (0.09-0.09) in 1.0 min 5.3 mW",
		// 150 s busy at 1500 MHz (650 mW): 97.5 J = 27.1 mWh; / 300 s.
		"on external power 5.0 min 100 % - 0 % 0 % 0 % 100 % 1500 MHz 27.1 mWh (27.1-27.1) 325 mW",
	}, policy4...)
	got := report(n.recs)
	if sec := freqSection(t, got); !slices.Equal(sec[:len(sec)-1], want) ||
		!strings.HasPrefix(sec[len(sec)-1], "energy (est.): an estimate from the kernel's energy model, not a measurement") ||
		!strings.HasSuffix(sec[len(sec)-1], "Models: policy0 in uW (flags 0x1, kernel 7.1); policy4 in no unit, so unknown (flags 0x5: artificial)") {
		t.Errorf("frequency table:\n%s\nwant:\n%s", strings.Join(sec, "\n"), strings.Join(want, "\n"))
	}
	for _, line := range freqSection(t, got) {
		if negative.MatchString(line) {
			t.Errorf("a negative number: %q", line)
		}
	}

	milli := energyNight()
	e := milli.recs[0].EM["policy0"]
	e.Power, e.Unit, e.From = []int64{50, 120, 220, 400, 650}, UnitMilli, "units milliWatts"
	milli.recs[0].EM["policy0"] = e
	delete(milli.recs[0].EM, "policy4")
	sec := freqSection(t, report(milli.recs))
	if !slices.Equal(sec[:len(sec)-1], want) || !strings.HasSuffix(sec[len(sec)-1], "Models: policy0 in mW (units milliWatts)") {
		t.Errorf("in mW, policy4 without a model:\n%s", strings.Join(sec, "\n"))
	}

	none := energyNight()
	none.recs[0].EM = nil
	plain := energyNight()
	plain.recs[0].EM = nil
	for i := range plain.recs {
		maps.DeleteFunc(plain.recs[i].V, func(k string, _ int64) bool { return isBusyKey(k) })
	}
	if a, b := report(none.recs), report(plain.recs); a != b || strings.Contains(a, "energy") || strings.Contains(a, "mWh") {
		t.Errorf("without a model:\n%s\nwithout the busy times:\n%s", a, b)
	}
}
