package powerlog

import (
	"cmp"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/hal"
)

// Freq is a clock's time at each frequency in a line: a CPU policy's
// (policy0, policy4: cpufreq's stats/time_in_state), the GPU's (gpu) or
// another devfreq device's (UFS's 1d84000.ufshc; devfreq's trans_stat,
// which counts only while its device is in use, the GPU powered). In a
// full line, and when the clock was not in the line before or its
// frequencies changed, the frequencies (kHz) and the time at each (ms);
// otherwise only how much each rose since the line before, the trailing
// zeros left out ({} when none rose). A clock not in a line could not be
// read then (a policy whose CPUs are all offline answers EBUSY).
type Freq struct {
	KHz []int64 `json:"khz,omitempty"`
	Ms  []int64 `json:"ms,omitempty"`
	Up  []int64 `json:"up,omitempty"`
}

// freqTable is a clock's frequencies (kHz) and the time at each (ms).
type freqTable struct{ khz, ms []int64 }

// at is t's time at each of khz, 0 at a frequency t does not have.
func (t freqTable) at(khz []int64) []int64 {
	out := make([]int64, len(khz))
	for i, k := range khz {
		if j := slices.Index(t.khz, k); j >= 0 {
			out[i] = t.ms[j]
		}
	}
	return out
}

// freqs: the CPU policies', the GPU's and the other devfreq devices' time
// at each frequency; cpu or gpu in ListNoFreq when none was there to read
// (no cpufreq, a kernel without CONFIG_CPU_FREQ_STAT, no GPU devfreq),
// which the report calls unknown rather than zero.
func freqs(s snapshot) {
	var none []string
	if !cpuFreq(s.freq) {
		none = append(none, "cpu")
	}
	if !devFreq(s.freq) {
		none = append(none, "gpu")
	}
	s.lists[ListNoFreq] = nonNil(none)
}

// cpuFreq: each policy's time_in_state, "<kHz> <USER_HZ ticks>" a line
// (10 ms on arm64 and x86).
func cpuFreq(out map[string]freqTable) bool {
	files, _ := filepath.Glob(sys("devices", "system", "cpu", "cpufreq", "policy[0-9]*", "stats", "time_in_state"))
	found := false
	for _, p := range files {
		raw, err := hal.ReadAttr(p)
		if err != nil {
			continue
		}
		var t freqTable
		for _, line := range strings.Split(string(raw), "\n") {
			f := strings.Fields(line)
			if len(f) != 2 {
				continue
			}
			k, err1 := strconv.ParseInt(f[0], 10, 64)
			n, err2 := strconv.ParseInt(f[1], 10, 64)
			if err1 == nil && err2 == nil && k > 0 && n >= 0 {
				t.khz, t.ms = append(t.khz, k), append(t.ms, n*10)
			}
		}
		if len(t.khz) > 0 {
			out[filepath.Base(filepath.Dir(filepath.Dir(p)))] = t
			found = true
		}
	}
	return found
}

// devfreqN is an older kernel's name for a devfreq device (devfreq0, ...);
// newer ones name it after the device it scales (5000000.gpu).
var devfreqN = regexp.MustCompile(`^devfreq[0-9]+$`)

// devFreq: each devfreq device's trans_stat, a row "[*]<Hz>: <transitions
// to each> <ms>" a frequency: the GPU's (5000000.gpu on the sdm845) as gpu,
// the others (UFS's 1d84000.ufshc, a bus's) by the name of the device they
// scale. A device whose table is not in Hz (a vendor kernel's bandwidth
// voter counts MB/s: rows under 1 MHz) is left out. It says whether the
// GPU's was there.
func devFreq(out map[string]freqTable) bool {
	dirs, _ := filepath.Glob(sys("class", "devfreq", "*"))
	gpu := false
	for _, d := range dirs {
		name := filepath.Base(d)
		parent, _ := os.Readlink(filepath.Join(d, "device"))
		isGPU := strings.Contains(name, "gpu") || strings.Contains(filepath.Base(parent), "gpu")
		if devfreqN.MatchString(name) && parent != "" {
			name = filepath.Base(parent)
		}
		raw, err := hal.ReadAttr(filepath.Join(d, "trans_stat"))
		if err != nil {
			continue
		}
		var t freqTable
		hzOnly := true
		for _, line := range strings.Split(string(raw), "\n") {
			f := strings.Fields(strings.TrimLeft(line, " *"))
			if len(f) < 2 {
				continue
			}
			hz, ok := strings.CutSuffix(f[0], ":")
			k, err1 := strconv.ParseInt(hz, 10, 64)
			ms, err2 := strconv.ParseInt(f[len(f)-1], 10, 64)
			if ok && err1 == nil && err2 == nil && k > 0 && ms >= 0 {
				t.khz, t.ms = append(t.khz, k/1000), append(t.ms, ms)
				hzOnly = hzOnly && k >= 1_000_000
			}
		}
		switch {
		case len(t.khz) == 0:
		case isGPU && !gpu:
			out["gpu"], gpu = t, true
		case hzOnly:
			out[name] = t
		}
	}
	return gpu
}

// rises is how much each of cur's counters rose since prev (the same
// clock's, at cur's frequencies). The kernel starts its statistics over
// when it makes a policy again (a CPU's hotplug) and on a write to
// stats/reset or trans_stat, and a counter may wrap (trans_stat's ms are
// 32 bits on older kernels): a counter that went back counts from zero
// again, all of them if their sum did. Never less than nothing.
func rises(prev, cur []int64) []int64 {
	var was, now int64
	for i := range cur {
		was, now = was+prev[i], now+cur[i]
	}
	out := make([]int64, len(cur))
	for i, v := range cur {
		if now < was || v < prev[i] {
			out[i] = max(0, v)
		} else {
			out[i] = v - prev[i]
		}
	}
	return out
}

// encodeFreq puts the clocks read into r as Freq says.
func (l *Log) encodeFreq(r *Record, cur map[string]freqTable, full bool) {
	for name, t := range cur {
		if r.Freq == nil {
			r.Freq = map[string]Freq{}
		}
		old, ok := l.freq[name]
		if full || !ok || !slices.Equal(old.khz, t.khz) {
			r.Freq[name] = Freq{KHz: t.khz, Ms: t.ms}
			continue
		}
		up := rises(old.ms, t.ms)
		for len(up) > 0 && up[len(up)-1] == 0 {
			up = up[:len(up)-1]
		}
		r.Freq[name] = Freq{Up: up}
	}
	l.freq = cur
}

// advanceFreq is the clocks' totals after r from those after the line
// before (had), and how much each rose between the two: only a clock both
// lines read.
func advanceFreq(had map[string]freqTable, r *Record) (now, rose map[string]freqTable) {
	now, rose = map[string]freqTable{}, map[string]freqTable{}
	for name, f := range r.Freq {
		old, ok := had[name]
		switch {
		case len(f.KHz) > 0:
			if len(f.Ms) != len(f.KHz) {
				continue
			}
			now[name] = freqTable{f.KHz, f.Ms}
			if ok {
				rose[name] = freqTable{f.KHz, rises(old.at(f.KHz), f.Ms)}
			}
		case ok && len(f.Up) <= len(old.khz):
			up, ms := make([]int64, len(old.khz)), slices.Clone(old.ms)
			for i, v := range f.Up {
				up[i] = max(0, v)
				ms[i] += up[i]
			}
			now[name], rose[name] = freqTable{old.khz, ms}, freqTable{old.khz, up}
		}
	}
	return now, rose
}

// freqSlack: a clock counts no more than the time awake (the CPUs and the
// GPU do not count while suspended) but for the counters' ticks and the
// moments between reading the clocks and the files; more than this is a
// counter gone wrong, and the span's time for that clock is unknown.
func freqSlack(awake time.Duration) time.Duration { return awake + awake/4 + 2*time.Second }

func plausible(t freqTable, awake time.Duration) bool {
	var sum int64
	for _, v := range t.ms {
		sum += v
	}
	return time.Duration(sum)*time.Millisecond <= freqSlack(awake)
}

// The frequency bands: a clock's range, from its lowest to its highest
// frequency in the log, in four equal parts.
const freqBands = 4

func bandOf(k, lo, hi int64) int {
	if hi <= lo {
		return 0
	}
	return min(freqBands-1, int((k-lo)*freqBands/(hi-lo)))
}

func mhz(khz int64) string { return strconv.FormatInt((khz+500)/1000, 10) }

// freqState is the span's state in the frequency table: the Time table's,
// with a suspend's span awake with the screen off.
func freqState(s span) string {
	switch {
	case s.ext:
		return "on external power"
	case s.suspend:
		return "awake, screen off"
	case s.screen:
		return "screen on"
	}
	return "awake, screen off"
}

// freqLines: by state, each clock's share of the time counted in each
// band and its mean frequency (the time-weighted average: the cycles over
// the time); a clock not read is unknown, never 0. With an energy model
// in the log, each policy's estimated energy and mean power too (unknown
// without one for it). Nothing for a log from before the frequencies were
// in it.
func freqLines(p func(string, ...any), rp replay) {
	if len(rp.clocks) == 0 && len(rp.noFreq) == 0 {
		return
	}
	withEnergy := len(rp.em) > 0
	p("Time at each frequency while awake (each clock's range in four bands, MHz; avg: the mean frequency over the time counted; the GPU counts only while powered, the other devfreq devices only while in use)")
	rank := func(n string) int {
		switch {
		case strings.HasPrefix(n, "policy"):
			return 0
		case n == "gpu":
			return 1
		}
		return 2
	}
	names := slices.SortedFunc(maps.Keys(rp.clocks), func(a, b string) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
	})
	type use struct {
		ms           map[int64]int64
		read, unread time.Duration
		energy       *energyUse
	}
	for _, name := range names {
		var khz []int64
		uses := map[string]*use{}
		policy := withEnergy && strings.HasPrefix(name, "policy")
		for _, s := range rp.spans {
			st := freqState(s)
			u := uses[st]
			if u == nil {
				u = &use{ms: map[int64]int64{}}
				uses[st] = u
			}
			t, ok := s.fq[name]
			if !ok {
				u.unread += s.awake
				continue
			}
			u.read += s.awake
			var counted int64
			for i, k := range t.khz {
				u.ms[k] += t.ms[i]
				counted += t.ms[i]
				khz = append(khz, k)
			}
			if !policy {
				continue
			}
			if est, low, high, ok := spanEnergy(s, name); ok {
				if u.energy == nil {
					u.energy = &energyUse{}
				}
				u.energy.est, u.energy.low, u.energy.high = u.energy.est+est, u.energy.low+low, u.energy.high+high
				u.energy.ms += counted
			}
		}
		slices.Sort(khz)
		khz = slices.Compact(khz)
		labels := make([]string, freqBands)
		for b := range labels {
			labels[b] = "-"
		}
		if len(khz) > 0 {
			lo, hi := khz[0], khz[len(khz)-1]
			for b := range freqBands {
				var in []int64
				for _, k := range khz {
					if bandOf(k, lo, hi) == b {
						in = append(in, k)
					}
				}
				switch {
				case len(in) == 1:
					labels[b] = mhz(in[0])
				case len(in) > 1:
					labels[b] = mhz(in[0]) + "-" + mhz(in[len(in)-1])
				}
			}
		}
		head, unknown := "", ""
		if policy {
			head, unknown = "\tenergy (est.)\tmean (est.)", "\tunknown\t-"
		}
		p("  %s (MHz)\tcounted\tof awake\tnot read\t%s\tavg%s", name, strings.Join(labels, "\t"), head)
		for _, st := range []string{"screen on", "awake, screen off", "on external power"} {
			u := uses[st]
			if u == nil || u.read+u.unread <= 0 {
				continue
			}
			notRead := "-"
			if u.unread > 0 {
				notRead = dur(u.unread)
			}
			if u.read <= 0 {
				p("  %s\tunknown\t-\t%s\t%s-%s", st, notRead, strings.Repeat("-\t", freqBands), unknown)
				continue
			}
			var total, cycles int64
			band := make([]int64, freqBands)
			for k, ms := range u.ms {
				total += ms
				cycles += k * ms
				band[bandOf(k, khz[0], khz[len(khz)-1])] += ms
			}
			counted := time.Duration(total) * time.Millisecond
			cells := []string{dur(counted), share(counted, u.read), notRead}
			for b, ms := range band {
				if labels[b] == "-" {
					cells = append(cells, "-")
				} else {
					cells = append(cells, share(time.Duration(ms), time.Duration(total)))
				}
			}
			avg := "-"
			if total > 0 {
				avg = mhz(cycles/total) + " MHz"
			}
			if policy {
				avg += "\t" + energyCells(u.energy, total)
			}
			p("  %s\t%s\t%s", st, strings.Join(cells, "\t"), avg)
		}
	}
	if withEnergy {
		energyNote(p, rp.em)
	}
	if rp.noFreq["cpu"] && !slices.ContainsFunc(names, func(n string) bool { return strings.HasPrefix(n, "policy") }) {
		p("  CPU: unknown (no cpufreq policy with stats/time_in_state: no cpufreq, or a kernel without CONFIG_CPU_FREQ_STAT)")
	}
	if rp.noFreq["gpu"] && !rp.clocks["gpu"] {
		p("  GPU: unknown (no GPU devfreq with trans_stat)")
	}
	p("")
}
