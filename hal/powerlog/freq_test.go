package powerlog

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal"
)

// transStat is the sdm845 GPU's trans_stat (257, 414 and 710 MHz) with ms
// at each, as the kernel prints it.
func transStat(ms ...int64) string {
	return fmt.Sprintf("     From  :   To\n"+
		"           : 257000000 414000000 710000000   time(ms)\n"+
		"* 257000000:         0         3         1%10d\n"+
		"  414000000:         2         0         1%10d\n"+
		"  710000000:         2         0         0%10d\n"+
		"Total transition : 9", ms[0], ms[1], ms[2])
}

// freqSection is the report's table of the time at each frequency, each
// line's cells one space apart.
func freqSection(t *testing.T, report string) []string {
	t.Helper()
	i := strings.Index(report, "Time at each frequency")
	if i < 0 {
		t.Fatalf("no frequency table:\n%s", report)
	}
	var out []string
	for _, line := range strings.Split(report[i:], "\n") {
		if line == "" {
			break
		}
		out = append(out, strings.Join(strings.Fields(line), " "))
	}
	return out
}

// withoutFreq is the report less its frequency table.
func withoutFreq(report string) string {
	i := strings.Index(report, "Time at each frequency")
	if i < 0 {
		return report
	}
	j := strings.Index(report[i:], "\n\n")
	return report[:i] + report[i+j+2:]
}

var negative = regexp.MustCompile(`(^|\s)-[0-9]`)

// Each line holds the policies' and the GPU's time at each frequency: the
// tables in a full line and when a clock comes back or its frequencies
// change, else how much each rose; a counter started over (a policy made
// again at a hotplug) or wrapped is never less than nothing. A clock not
// there leaves the line; none at all is said in ListNoFreq.
func TestFreqLines(t *testing.T) {
	mono, boot := time.Minute, time.Minute
	set := fakeBoard(t, &mono, &boot)
	p4 := "sys/devices/system/cpu/cpufreq/policy4/stats/time_in_state"
	path := filepath.Join(t.TempDir(), Name)
	l := Open(path)
	step := func(ev string, change func()) {
		mono, boot = mono+time.Minute, boot+time.Minute
		if change != nil {
			change()
		}
		l.Sync(ev, "", "", nil)
	}
	l.Sync(EvStart, "", "", nil)
	step(EvTick, func() {
		set("sys/devices/system/cpu/cpufreq/policy0/stats/time_in_state", "300000 150\n1228800 50\n1766400 0")
		set("sys/class/devfreq/5000000.gpu/trans_stat", transStat(5000, 2000, 1250))
	})
	step(EvTick, func() { set(p4, "825600 3\n1996800 0\n2803200 0") })
	step(EvTick, func() { os.Remove(filepath.Join(filepath.Dir(hal.SysRoot), p4)) })
	step(EvTick, func() { set(p4, "825600 5\n1996800 1\n2803200 0\n2900000 0") })
	step(EvTick, func() { set("sys/class/devfreq/5000000.gpu/trans_stat", transStat(10, 9000, 1250)) })
	step(EvTick, func() {
		os.RemoveAll(filepath.Join(hal.SysRoot, "devices", "system", "cpu", "cpufreq"))
		os.RemoveAll(filepath.Join(hal.SysRoot, "class", "devfreq"))
	})
	l2 := Open(path)
	l2.Sync(EvStart, "", "", nil)

	recs := lines(t, path)
	if len(recs) != 8 {
		t.Fatalf("%d lines", len(recs))
	}
	tables := map[string]Freq{
		"policy0":       {KHz: []int64{300000, 1228800, 1766400}, Ms: []int64{1000, 500, 0}},
		"policy4":       {KHz: []int64{825600, 1996800, 2803200}, Ms: []int64{2000, 0, 100}},
		"gpu":           {KHz: []int64{257000, 414000, 710000}, Ms: []int64{5000, 2000, 1000}},
		"1d84000.ufshc": {KHz: []int64{50000, 200000}, Ms: []int64{90000, 3000}},
	}
	for i, want := range []map[string]Freq{
		tables,
		{"policy0": {Up: []int64{500}}, "policy4": {}, "gpu": {Up: []int64{0, 0, 250}}, "1d84000.ufshc": {}},
		{"policy0": {}, "policy4": {Up: []int64{30}}, "gpu": {}, "1d84000.ufshc": {}},
		{"policy0": {}, "gpu": {}, "1d84000.ufshc": {}},
		{"policy0": {}, "policy4": {KHz: []int64{825600, 1996800, 2803200, 2900000}, Ms: []int64{50, 10, 0, 0}}, "gpu": {}, "1d84000.ufshc": {}},
		{"policy0": {}, "policy4": {}, "gpu": {Up: []int64{10, 7000}}, "1d84000.ufshc": {}},
		nil,
		nil,
	} {
		if !reflect.DeepEqual(recs[i].Freq, want) {
			t.Errorf("line %d: freq %+v, want %+v", i, recs[i].Freq, want)
		}
	}
	for i, r := range recs {
		got, ok := r.L[ListNoFreq]
		if want := i >= 6; ok != want || (ok && !slices.Equal(got, []string{"cpu", "gpu"})) {
			t.Errorf("line %d: %s %q (%v)", i, ListNoFreq, got, ok)
		}
	}
	raw, _ := os.ReadFile(path)
	second := strings.Split(string(raw), "\n")[1]
	if strings.Contains(second, "khz") || !strings.Contains(second, `"policy4":{}`) {
		t.Errorf("a line after the first holds more than the rises: %s", second)
	}

	var out bytes.Buffer
	if err := Report(&out, recs, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	sec := freqSection(t, out.String())
	for _, line := range sec {
		if negative.MatchString(line) {
			t.Errorf("a negative number: %q", line)
		}
	}
	// 30 ms at 825.6 MHz over 3 minutes read; not read from the line it was
	// gone in to the one it came back in, nor at the end.
	if want := "awake, screen off 0.0 s 0 % 3.0 min 100 % - 0 % 0 % 826 MHz"; !slices.Contains(sec, want) {
		t.Errorf("policy4's row is not %q:\n%s", want, strings.Join(sec, "\n"))
	}
}

// Every devfreq device with a table in Hz is a clock: on an older kernel
// (devfreq0, devfreq1) by the device it scales, the GPU as gpu; a vendor
// kernel's bandwidth voter (MB/s) is not.
func TestFreqDevfreqDevices(t *testing.T) {
	mono, boot := time.Minute, time.Minute
	set := fakeBoard(t, &mono, &boot)
	devfreq := filepath.Join(hal.SysRoot, "class", "devfreq")
	os.RemoveAll(devfreq)
	set("sys/class/devfreq/devfreq0/trans_stat", transStat(5000, 2000, 1000))
	set("sys/class/devfreq/devfreq1/trans_stat", "     From  :   To\n           :  37500000 300000000   time(ms)\n*  37500000:         0         1      4000\n  300000000:         1         0       250\nTotal transition : 2")
	set("sys/class/devfreq/soc:qcom,cpubw/trans_stat", "     From  :   To\n           :       762      1144   time(ms)\n*      762:         0         2      5000\n      1144:         2         0       700\nTotal transition : 4")
	for dev, parent := range map[string]string{"devfreq0": "5000000.gpu", "devfreq1": "1d84000.ufshc"} {
		if err := os.Symlink("../../../devices/platform/soc@0/"+parent, filepath.Join(devfreq, dev, "device")); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), Name)
	l := Open(path)
	l.Sync(EvStart, "", "", nil)
	recs := lines(t, path)
	want := map[string]Freq{
		"policy0":       {KHz: []int64{300000, 1228800, 1766400}, Ms: []int64{1000, 500, 0}},
		"policy4":       {KHz: []int64{825600, 1996800, 2803200}, Ms: []int64{2000, 0, 100}},
		"gpu":           {KHz: []int64{257000, 414000, 710000}, Ms: []int64{5000, 2000, 1000}},
		"1d84000.ufshc": {KHz: []int64{37500, 300000}, Ms: []int64{4000, 250}},
	}
	if len(recs) != 1 || !reflect.DeepEqual(recs[0].Freq, want) {
		t.Fatalf("freq %+v, want %+v", recs[0].Freq, want)
	}
	if got, ok := recs[0].L[ListNoFreq]; ok {
		t.Errorf("%s %q", ListNoFreq, got)
	}
}

// The policies come first, then the GPU, then the other devfreq devices;
// UFS's row worked out by hand: 60 s at 50 MHz and 30 s at 200 MHz in 10
// minutes, 9000000 MHz ms / 90000 ms.
func TestReportFreqDevfreq(t *testing.T) {
	ufsKHz := []int64{50000, 200000}
	n := &night{t0: time.Date(2026, 12, 6, 7, 0, 0, 0, time.UTC)}
	n.add(EvStart, 0, 0, "", map[string]int64{"screen": 1, "bat.pct": 80})
	n.fq(map[string]Freq{
		"1d84000.ufshc": {KHz: ufsKHz, Ms: []int64{0, 0}},
		"gpu":           {KHz: gpuKHz, Ms: []int64{0, 0, 0}},
		"policy0":       {KHz: p0KHz, Ms: []int64{0, 0, 0, 0, 0}},
	})
	n.add(EvScreenOff, 10*time.Minute, 0, "", map[string]int64{"screen": 0})
	n.fq(map[string]Freq{"1d84000.ufshc": {Up: []int64{60000, 30000}}, "gpu": {Up: []int64{60000}}, "policy0": {Up: []int64{600000}}})
	var out bytes.Buffer
	if err := Report(&out, n.recs, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Time at each frequency while awake (each clock's range in four bands, MHz; avg: the mean frequency over the time counted; the GPU counts only while powered, the other devfreq devices only while in use)",
		"policy0 (MHz) counted of awake not read 300 600 900 1200-1500 avg",
		"screen on 10.0 min 100 % - 100 % 0 % 0 % 0 % 300 MHz",
		"gpu (MHz) counted of awake not read 257 414 - 710 avg",
		"screen on 1.0 min 10 % - 100 % 0 % - 0 % 257 MHz",
		"1d84000.ufshc (MHz) counted of awake not read 50 - - 200 avg",
		"screen on 1.5 min 15 % - 67 % - - 33 % 100 MHz",
	}
	if got := freqSection(t, out.String()); !slices.Equal(got, want) {
		t.Errorf("frequency table:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestRises(t *testing.T) {
	for _, tc := range []struct {
		name            string
		prev, cur, want []int64
	}{
		{"rose", []int64{10, 20, 30}, []int64{15, 20, 90}, []int64{5, 0, 60}},
		{"started over", []int64{1000, 500, 70}, []int64{3, 40, 0}, []int64{3, 40, 0}},
		{"one wrapped", []int64{4294967000, 10, 0}, []int64{200, 4294968000, 0}, []int64{200, 4294967990, 0}},
		{"garbage", []int64{10, 10}, []int64{-5, 30}, []int64{0, 20}},
	} {
		if got := rises(tc.prev, tc.cur); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// fq sets the clocks of the night's last line.
func (n *night) fq(f map[string]Freq) { n.recs[len(n.recs)-1].Freq = f }

var (
	p0KHz  = []int64{300000, 600000, 900000, 1200000, 1500000}
	gpuKHz = []int64{257000, 414000, 710000}
)

// freqNight: 10 minutes with the screen on, 70 s awake with it off around
// two suspends (the GPU not read at the second resume), then on external
// power with the Shell started again (policy0's counters started over) and
// a line whose counters went wrong.
func freqNight() *night {
	n := &night{t0: time.Date(2026, 11, 29, 23, 0, 0, 0, time.UTC)}
	n.add(EvStart, 0, 0, "", map[string]int64{"screen": 1, "bat.ext": 0, "bat.pct": 100, "irq.11 arch_timer": 0})
	n.fq(map[string]Freq{"policy0": {KHz: p0KHz, Ms: []int64{1000, 0, 0, 0, 0}}, "gpu": {KHz: gpuKHz, Ms: []int64{500, 0, 0}}})
	n.add(EvScreenOff, 10*time.Minute, 0, "timeout", map[string]int64{"screen": 0, "irq.11 arch_timer": 400})
	n.fq(map[string]Freq{"policy0": {Up: []int64{300000, 120000, 60000, 60000, 60000}}, "gpu": {Up: []int64{60000, 40000, 20000}}})
	n.add(EvTick, 30*time.Second, 0, "app chat awake", nil)
	n.fq(map[string]Freq{"policy0": {Up: []int64{30000}}, "gpu": {}})
	n.add(EvSuspend, 15*time.Second, 0, "", nil)
	n.fq(map[string]Freq{"policy0": {Up: []int64{15000}}, "gpu": {}})
	n.add(EvResume, time.Second, time.Hour, "", map[string]int64{"ws.alarmtimer.wake": 1})
	n.fq(map[string]Freq{"policy0": {Up: []int64{1000}}, "gpu": {}})
	n.add(EvSuspend, 12*time.Second, 0, "", nil)
	n.fq(map[string]Freq{"policy0": {Up: []int64{6000, 6000}}, "gpu": {}})
	n.add(EvResume, time.Second, time.Hour, "", map[string]int64{"ws.alarmtimer.wake": 2})
	n.fq(map[string]Freq{"policy0": {Up: []int64{1000}}})
	n.recs[len(n.recs)-1].L = map[string][]string{ListNoFreq: {"gpu"}}
	n.add(EvAborted, 11*time.Second, 0, "", nil)
	n.fq(map[string]Freq{"policy0": {Up: []int64{11000}}, "gpu": {KHz: gpuKHz, Ms: []int64{60500, 40000, 20000}}})
	n.recs[len(n.recs)-1].L = map[string][]string{ListNoFreq: {}}
	n.add(EvTick, 5*time.Minute, 0, "", map[string]int64{"bat.ext": 1})
	n.fq(map[string]Freq{"policy0": {Up: []int64{0, 0, 0, 0, 300000}}, "gpu": {Up: []int64{0, 0, 30000}}})
	n.add(EvStart, time.Minute, 0, "", nil)
	r := &n.recs[len(n.recs)-1]
	r.Full, r.BootID, r.V = true, "b1", map[string]int64{"screen": 0, "bat.ext": 1, "bat.pct": 99, "irq.11 arch_timer": 900}
	n.fq(map[string]Freq{"policy0": {KHz: p0KHz, Ms: []int64{10000, 0, 0, 0, 50000}}, "gpu": {KHz: gpuKHz, Ms: []int64{60500, 40000, 50000}}})
	n.add(EvTick, time.Minute, 0, "", nil)
	n.fq(map[string]Freq{"policy0": {Up: []int64{0, 0, 0, 0, 99_999_999_999}}, "gpu": {Up: []int64{-5000}}})
	return n
}

// By state, each clock's share of the time counted in each band and its
// mean frequency, every number worked out by hand: policy0 300 MHz to
// 1500 MHz in bands 300, 600, 900 and 1200-1500; the GPU's 257, 414 and
// 710 MHz leave its third band empty. A counter started over counts from
// zero, a span whose counters do not add up is not read.
func TestReportFreq(t *testing.T) {
	n := freqNight()
	var out bytes.Buffer
	if err := Report(&out, n.recs, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Time at each frequency while awake (each clock's range in four bands, MHz; avg: the mean frequency over the time counted; the GPU counts only while powered, the other devfreq devices only while in use)",
		"policy0 (MHz) counted of awake not read 300 600 900 1200-1500 avg",
		// 300 s at 300, 120 at 600, 60 at 900, 1200 and 1500 MHz:
		// 378000 MHz s / 600 s.
		"screen on 10.0 min 100 % - 50 % 20 % 10 % 20 % 630 MHz",
		// 64 s at 300 MHz, 6 s at 600 MHz.
		"awake, screen off 1.2 min 100 % - 91 % 9 % 0 % 0 % 326 MHz",
		// 300 s at 1500 MHz; then the Shell's start, counters from zero:
		// 10 s at 300 MHz, 50 s at 1500 MHz; the last minute's 99999999999 ms
		// are not believed.
		"on external power 6.0 min 100 % 1.0 min 3 % 0 % 0 % 97 % 1467 MHz",
		"gpu (MHz) counted of awake not read 257 414 - 710 avg",
		// 60 s at 257, 40 s at 414, 20 s at 710 MHz in the 10 minutes.
		"screen on 2.0 min 20 % - 50 % 33 % - 17 % 385 MHz",
		// Off with the screen; not read over the second resume's 1 s and
		// the 11 s after it.
		"awake, screen off 0.0 s 0 % 12.0 s - - - - -",
		// 30 s at 710 MHz in 7 minutes; a counter that went back is 0.
		"on external power 30.0 s 7 % - 0 % 0 % - 100 % 710 MHz",
	}
	if got := freqSection(t, out.String()); !slices.Equal(got, want) {
		t.Errorf("frequency table:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// From the second suspend to the aborted one: the GPU not read.
	out.Reset()
	Report(&out, n.recs, n.t0.Add(70*time.Minute+58*time.Second), n.t0.Add(2*time.Hour+11*time.Minute+10*time.Second))
	want = []string{
		want[0],
		"policy0 (MHz) counted of awake not read 300 600 900 1200-1500 avg",
		"awake, screen off 12.0 s 100 % - 100 % 0 % 0 % 0 % 300 MHz",
		"gpu (MHz) counted of awake not read - - - - avg",
		"awake, screen off unknown - 12.0 s - - - - -",
	}
	if got := freqSection(t, out.String()); !slices.Equal(got, want) {
		t.Errorf("from the second suspend:\n%s", strings.Join(got, "\n"))
	}
}

// A clock with nothing to read is unknown, never 0: QEMU (no cpufreq, no
// devfreq), a policy not read over a state.
func TestReportFreqUnknown(t *testing.T) {
	n := &night{t0: time.Date(2026, 11, 29, 23, 0, 0, 0, time.UTC)}
	n.add(EvStart, 0, 0, "", map[string]int64{"screen": 1, "bat.pct": 80})
	n.recs[0].L = map[string][]string{ListNoFreq: {"cpu", "gpu"}}
	n.add(EvScreenOff, time.Minute, 0, "", map[string]int64{"screen": 0})
	n.add(EvTick, 5*time.Minute, 0, "", nil)
	var out bytes.Buffer
	Report(&out, n.recs, time.Time{}, time.Time{})
	want := []string{
		"Time at each frequency while awake (each clock's range in four bands, MHz; avg: the mean frequency over the time counted; the GPU counts only while powered, the other devfreq devices only while in use)",
		"CPU: unknown (no cpufreq policy with stats/time_in_state: no cpufreq, or a kernel without CONFIG_CPU_FREQ_STAT)",
		"GPU: unknown (no GPU devfreq with trans_stat)",
	}
	if got := freqSection(t, out.String()); !slices.Equal(got, want) {
		t.Errorf("QEMU:\n%s", strings.Join(got, "\n"))
	}

	n = &night{t0: n.t0}
	n.add(EvStart, 0, 0, "", map[string]int64{"screen": 1})
	n.recs[0].L = map[string][]string{ListNoFreq: {"gpu"}}
	n.fq(map[string]Freq{"policy0": {KHz: p0KHz, Ms: []int64{0, 0, 0, 0, 0}}})
	n.add(EvScreenOff, time.Minute, 0, "", map[string]int64{"screen": 0})
	n.fq(map[string]Freq{"policy0": {Up: []int64{0, 60000}}})
	n.add(EvTick, 5*time.Minute, 0, "", nil)
	n.add(EvTick, 5*time.Minute, 0, "", nil)
	n.fq(map[string]Freq{"policy0": {KHz: p0KHz, Ms: []int64{0, 60000, 0, 0, 600000}}})
	out.Reset()
	Report(&out, n.recs, time.Time{}, time.Time{})
	want = []string{
		want[0],
		"policy0 (MHz) counted of awake not read 300 600 900 1200-1500 avg",
		"screen on 1.0 min 100 % - 0 % 100 % 0 % 0 % 600 MHz",
		"awake, screen off unknown - 10.0 min - - - - -",
		"GPU: unknown (no GPU devfreq with trans_stat)",
	}
	if got := freqSection(t, out.String()); !slices.Equal(got, want) {
		t.Errorf("policy0 not read with the screen off:\n%s", strings.Join(got, "\n"))
	}
}

// A log from a Shell before the frequencies were logged reads as before:
// the report is the old code's, to the byte (testdata/old-night.txt, made
// by e3beba3's Report from testdata/old-night.jsonl), but for the idle
// states' suspended column, entries since 2026-12-08 (s2idleEntries),
// which that log has none of.
func TestReportOldLog(t *testing.T) {
	recs, bad, err := ReadFile(filepath.Join("testdata", "old-night.jsonl"))
	if err != nil || bad != 1 {
		t.Fatalf("%v, %d bad lines", err, bad)
	}
	var out bytes.Buffer
	t0 := time.Date(2026, 11, 28, 23, 0, 0, 0, time.UTC)
	Report(&out, recs, time.Time{}, time.Time{})
	out.WriteString("--- from 00:10:50\n")
	Report(&out, recs, t0.Add(70*time.Minute+50*time.Second), time.Time{})
	want, err := os.ReadFile(filepath.Join("testdata", "old-night.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != string(want) {
		t.Errorf("an old log's report changed:\n%s\nwant:\n%s", got, want)
	}
}

// What a reader without Freq (the old one: encoding/json passes over the
// field) makes of a new log is the new report less the frequency table.
func TestOldReaderIgnoresFreq(t *testing.T) {
	n := freqNight()
	var full, old bytes.Buffer
	Report(&full, n.recs, time.Time{}, time.Time{})
	stripped := slices.Clone(n.recs)
	for i := range stripped {
		stripped[i].Freq = nil
	}
	Report(&old, stripped, time.Time{}, time.Time{})
	if a, b := withoutFreq(full.String()), withoutFreq(old.String()); a != b || a == full.String() {
		t.Errorf("the other tables differ with the frequencies:\n%s\nwithout:\n%s", a, b)
	}
}
