package powerlog

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Energy is a CPU performance domain's energy model as the kernel gives
// it to the scheduler (debugfs energy_model, CONFIG_ENERGY_MODEL): the
// domain's CPUs and, for each performance state, its frequency (kHz) and
// the power of one of its CPUs running flat out at it, in Unit. It is the
// vendor's table (the device tree's dynamic-power-coefficient or the
// firmware's numbers), not a measurement, and leaves out the idle states,
// the cluster's shared parts and the memory.
type Energy struct {
	CPUs  []int   `json:"cpus"`
	KHz   []int64 `json:"khz"`
	Power []int64 `json:"power"`
	Unit  string  `json:"unit"`
	From  string  `json:"from,omitempty"` // how Unit was decided
}

// The units of Energy.Power; nothing is estimated from an abstract one (a
// kernel's bogoWatts, an artificial model).
const (
	UnitMicro    = "uW"
	UnitMilli    = "mW"
	UnitAbstract = "abstract"
)

// The energy model's flags (since 5.19): bit 0 milliwatts on 5.19,
// microwatts since 6.0; bit 2 an artificial model.
const (
	emWatts      = 1 << 0
	emArtificial = 1 << 2
)

// energyModel: each CPU domain's energy model by the policy its CPUs are
// in (a device's, a GPU's, has no cpus and is left out). The directories
// are cpu0, cpu4 (pd0, pd4 before 5.10), the states ps:<kHz> (cs:<kHz>).
func energyModel() map[string]Energy {
	out := map[string]Energy{}
	dirs, _ := filepath.Glob(sys("kernel", "debug", "energy_model", "*"))
	for _, d := range dirs {
		cpus := cpuList(attr(filepath.Join(d, "cpus")))
		if len(cpus) == 0 {
			continue
		}
		states, _ := filepath.Glob(filepath.Join(d, "[pc]s:*"))
		type state struct{ khz, power int64 }
		var ss []state
		for _, st := range states {
			k, ok1 := num(filepath.Join(st, "frequency"))
			p, ok2 := num(filepath.Join(st, "power"))
			if ok1 && ok2 && k > 0 && p >= 0 {
				ss = append(ss, state{k, p})
			}
		}
		if len(ss) == 0 {
			continue
		}
		slices.SortFunc(ss, func(a, b state) int { return cmp.Compare(a.khz, b.khz) })
		e := Energy{CPUs: cpus}
		for _, s := range ss {
			e.KHz, e.Power = append(e.KHz, s.khz), append(e.Power, s.power)
		}
		e.Unit, e.From = emUnit(d, e.Power)
		out[policyOf(cpus)] = e
	}
	return out
}

// emUnit: the unit of a domain's power. Kernels 5.10 to 5.18 say it in
// units (milliWatts or bogoWatts), later ones in flags (emWatts,
// emArtificial), whose bit 0 needs the kernel's version; 5.4's model had
// neither and was in milliwatts. Without the version, the numbers: no CPU
// draws 20 W, so a top state at 20000 or more is in microwatts.
func emUnit(dir string, power []int64) (unit, from string) {
	if u := attr(filepath.Join(dir, "units")); u != "" {
		if u == "milliWatts" {
			return UnitMilli, "units " + u
		}
		return UnitAbstract, "units " + u
	}
	raw := attr(filepath.Join(dir, "flags"))
	if raw == "" {
		return UnitMilli, "no flags or units: a kernel before 5.10"
	}
	f, err := strconv.ParseUint(raw, 0, 64)
	switch {
	case err != nil:
		return UnitAbstract, "flags " + raw + " not understood"
	case f&emArtificial != 0:
		return UnitAbstract, "flags " + raw + ": artificial"
	case f&emWatts == 0:
		return UnitAbstract, "flags " + raw
	}
	if major, minor, ok := kernelVersion(); ok {
		from = fmt.Sprintf("flags %s, kernel %d.%d", raw, major, minor)
		if major >= 6 {
			return UnitMicro, from
		}
		return UnitMilli, from
	}
	from = "flags " + raw + ", no kernel version: by the numbers"
	if slices.Max(power) >= 20000 {
		return UnitMicro, from
	}
	return UnitMilli, from
}

// kernelVersion is the running kernel's major and minor version.
func kernelVersion() (major, minor int, ok bool) {
	a, b, _ := strings.Cut(attr(filepath.Join(ProcRoot, "sys", "kernel", "osrelease")), ".")
	if i := strings.IndexFunc(b, func(r rune) bool { return r < '0' || r > '9' }); i >= 0 {
		b = b[:i]
	}
	major, err1 := strconv.Atoi(a)
	minor, err2 := strconv.Atoi(b)
	return major, minor, err1 == nil && err2 == nil
}

// cpuList parses a CPU list (0-3, 0,2-3); nil if it is not one.
func cpuList(s string) []int {
	var out []int
	for _, part := range strings.Split(strings.TrimSpace(s), ",") {
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		if err != nil || a < 0 {
			return nil
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a || b-a >= 4096 {
				return nil
			}
		}
		for c := a; c <= b; c++ {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// policyOf names the cpufreq policy of a domain's CPUs: the one whose
// related_cpus has the first of them, else policy<first> (cpufreq names a
// policy after the CPU it was made for, at boot the first).
func policyOf(cpus []int) string {
	files, _ := filepath.Glob(sys("devices", "system", "cpu", "cpufreq", "policy[0-9]*", "related_cpus"))
	for _, f := range files {
		if slices.Contains(cpuList(attr(f)), cpus[0]) {
			return filepath.Base(filepath.Dir(f))
		}
	}
	return "policy" + strconv.Itoa(cpus[0])
}

// emCPUs is the CPUs of the domains in em, whose busy time the lines hold.
func emCPUs(em map[string]Energy) map[int]bool {
	out := map[int]bool{}
	for _, e := range em {
		for _, c := range e.CPUs {
			out[c] = true
		}
	}
	return out
}

// busyKey is the line's counter of a CPU's busy time (ms, /proc/stat).
func busyKey(cpu int) string { return "stat.cpu" + strconv.Itoa(cpu) + ".busy_ms" }

// spanEnergy: a policy's energy over a span, estimated (nJ: uW x ms), and
// its bounds. The model gives a CPU's power at each frequency; the span
// gives the policy's time at each and its CPUs' busy time, not the busy
// time at each frequency, so the busy time is spread over the frequencies
// as the policy's time is: low and high are all of it at the lowest or the
// highest power the policy was at in the span. Not ok when it cannot be
// told: no model for the policy or one in no unit, the policy not read, a
// frequency above the model's, a CPU's busy time in one line only or more
// than the span was awake. A CPU in neither line was offline: 0.
func spanEnergy(s span, name string) (est, low, high float64, ok bool) {
	e, has := s.em[name]
	t, read := s.fq[name]
	scale := map[string]float64{UnitMicro: 1, UnitMilli: 1000}[e.Unit]
	if !has || !read || scale == 0 {
		return 0, 0, 0, false
	}
	var busy int64
	for _, c := range e.CPUs {
		was, ok1 := s.upBefore[busyKey(c)]
		now, ok2 := s.upNow[busyKey(c)]
		switch d := now - was; {
		case !ok1 && !ok2:
		case ok1 != ok2 || d < 0 || d > freqSlack(s.awake).Milliseconds():
			return 0, 0, 0, false
		default:
			busy += d
		}
	}
	var total int64
	var mean float64
	for i, k := range t.khz {
		if t.ms[i] == 0 {
			continue
		}
		// A frequency between the model's states costs the next one up,
		// as the scheduler counts it.
		j, _ := slices.BinarySearch(e.KHz, k)
		if j == len(e.KHz) {
			return 0, 0, 0, false
		}
		p := float64(e.Power[j]) * scale
		if total == 0 {
			low, high = p, p
		}
		low, high = min(low, p), max(high, p)
		total += t.ms[i]
		mean += p * float64(t.ms[i])
	}
	if total == 0 {
		return 0, 0, 0, busy == 0
	}
	b := float64(busy)
	return b * mean / float64(total), b * low, b * high, true
}

// energyUse is a policy's estimate in a state: its sum and bounds (nJ)
// over the spans it could be told in, and their time counted (ms).
type energyUse struct {
	est, low, high float64
	ms             int64
}

// energyCells: the energy columns of a policy's row in a state, estimated
// over the time counted it could be told in ("in" that time when it is
// less than the row's), and the mean power over that time.
func energyCells(u *energyUse, counted int64) string {
	if u == nil || u.ms <= 0 {
		return "unknown\t-"
	}
	v := u.est / 3.6e9
	prec := 2
	switch {
	case v >= 100:
		prec = 0
	case v >= 1:
		prec = 1
	}
	cell := fmt.Sprintf("%.*f mWh (%.*f-%.*f)", prec, v, prec, u.low/3.6e9, prec, u.high/3.6e9)
	if u.ms < counted {
		cell += " in " + dur(time.Duration(u.ms)*time.Millisecond)
	}
	mw := u.est / float64(u.ms) / 1000
	if mw >= 100 {
		return fmt.Sprintf("%s\t%.0f mW", cell, mw)
	}
	return fmt.Sprintf("%s\t%.1f mW", cell, mw)
}

// energyNote says where the energy columns come from, each policy's model
// and its unit.
func energyNote(p func(string, ...any), em map[string]Energy) {
	var models []string
	for _, name := range slices.Sorted(maps.Keys(em)) {
		e := em[name]
		switch e.Unit {
		case UnitMicro, UnitMilli:
			models = append(models, fmt.Sprintf("%s in %s (%s)", name, e.Unit, e.From))
		default:
			models = append(models, fmt.Sprintf("%s in no unit, so unknown (%s)", name, e.From))
		}
	}
	p("  energy (est.): an estimate from the kernel's energy model, not a measurement: a CPU's power at each frequency (the vendor's table: no idle states, no cluster or memory) times the policy's CPUs' busy time (/proc/stat), spread over the frequencies as the policy's time in each span; in brackets all of it at the lowest or the highest power it was at; mean: over the time counted. Models: %s",
		strings.Join(models, "; "))
}
