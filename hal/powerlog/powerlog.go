// Package powerlog records where the phone's battery goes while it stands
// by (28-battery.md §5.1): at each suspend and resume and every few
// minutes awake, one JSON line with the battery, the kernel's suspend
// counters, each wake-up source's, the interrupts, the CPU idle states'
// residency, the SoC's low-power modes (qcom_stats), the power domains'
// idle states, each service's and app's CPU time and the network
// interfaces, the CPU's, the GPU's and the other devfreq devices' (UFS)
// time at each frequency (freq.go) and, with an energy model, the busy
// time of its CPUs (energy.go); at
// a suspend also the regulators still on, the devices runtime PM keeps
// active, the crystal's clocks held and the votes for the audio block
// (LPASS) the ADSP is asked to keep. A line holds only what changed
// since the one before it (the first of a file and of a Shell's start hold
// everything), so a night is a few hundred kilobytes. Report turns it into
// tables.
package powerlog

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/statefile"
)

const (
	// Name is the log's file in the Shell's state directory (Paths); it
	// survives a battery run flat, which /run does not.
	Name = "power.jsonl"
	// Max: past this the log starts over, the previous one kept as
	// Name+".1", so it takes 2*Max at most.
	Max = 2 << 20
	// Every is how often the Shell adds a line while the phone is awake.
	Every = 5 * time.Minute
	// SyncWait is the longest Sync waits for its line: a stuck disk or
	// attribute must not keep the phone from suspending.
	SyncWait = 2 * time.Second
)

// The events a line is taken at.
const (
	EvStart     = "start"
	EvTick      = "tick"
	EvSuspend   = "suspend"
	EvResume    = "resume"
	EvAborted   = "aborted" // a wake-up event called the suspend off
	EvFailed    = "failed"  // the kernel could not suspend
	EvScreenOn  = "screen-on"
	EvScreenOff = "screen-off"
)

// ProcRoot is where /proc is; tests point it at a tree of their own.
var ProcRoot = "/proc"

// Record is one line. V holds counters and gauges by key (bat.* and
// screen are gauges, net.<if>.up, xo.<clock> and sh.wake_at too; the rest
// count up), L lists of names; both only what changed since the line
// before unless Full. Freq
// is each clock's time at each frequency (Freq); logs from before
// 2026-11-30 have none. EM, in a full line only, is the CPU policies'
// energy models (Energy), read once by a log; logs from before 2026-12-06
// and kernels without one have none. Standby is the Shell's standby phase
// as the line was asked for (28-battery.md §13.3: awake, light, deep);
// logs from before 2026-12-07 have none, and readers before it pass over
// it.
type Record struct {
	T       time.Time           `json:"t"`
	Ev      string              `json:"ev"`
	Mono    int64               `json:"mono"` // CLOCK_MONOTONIC, ms
	Boot    int64               `json:"boot"` // CLOCK_BOOTTIME, ms: Boot-Mono grows while suspended
	Full    bool                `json:"full,omitempty"`
	BootID  string              `json:"boot_id,omitempty"`
	Why     string              `json:"why,omitempty"`
	WakeIRQ string              `json:"wirq,omitempty"`
	Dropped int                 `json:"dropped,omitempty"`
	V       map[string]int64    `json:"v,omitempty"`
	L       map[string][]string `json:"l,omitempty"`
	Freq    map[string]Freq     `json:"freq,omitempty"`
	EM      map[string]Energy   `json:"em,omitempty"`
	Standby string              `json:"standby,omitempty"`
}

// The lists: wake-up sources active at the time, regulators enabled,
// devices runtime-active, the crystal's clocks enabled (XOClocks) and the
// audio block's votes held (lpassVotes) at a suspend, suspend_stats' last
// failure, the clocks whose time at each frequency could not be read
// (freqs), and in Now the devices whose sync_state has not come
// (unsynced). Logs from before 2026-12-08 have no xo, from before
// 2026-12-18 no lpass.
const (
	ListActive   = "active"
	ListRegs     = "regs"
	ListDevs     = "devs"
	ListXO       = "xo"
	ListLPASS    = "lpass"
	ListFail     = "fail"
	ListNoFreq   = "nofreq"
	ListUnsynced = "unsynced"
)

type entry struct {
	ev, why, standby string
	gauges           map[string]int64
	done             chan struct{}
}

// Log appends records to a file from a goroutine of its own, in the order
// they were asked for.
type Log struct {
	path    string
	max     int64
	wait    time.Duration
	q       chan entry
	dropped atomic.Int32

	size  int64
	last  map[string]int64
	lists map[string][]string
	freq  map[string]freqTable
	em    map[string]Energy // read at the first line; nil before
}

// Paths are where the log was, at the top of the state directory stateDir,
// and where it moves, in the Shell's directory there, encrypted with the
// device class (43-phone-partitions.md §11.3); the Shell moves it as it
// starts.
func Paths(stateDir string) (old, path string) {
	return filepath.Join(stateDir, Name), filepath.Join(stateDir, "shell", Name)
}

// Path is where the log in stateDir is now (statefile.Moved).
func Path(stateDir string) string { return statefile.Moved(Paths(stateDir)) }

// Files are the log's files in stateDir for ReadFiles, each where it is
// now: the one kept before it started over first.
func Files(stateDir string) []string {
	old, path := Paths(stateDir)
	return []string{statefile.Moved(old+".1", path+".1"), statefile.Moved(old, path)}
}

// Open starts a log at path; its first line holds everything.
func Open(path string) *Log {
	l := &Log{path: path, max: Max, wait: SyncWait, q: make(chan entry, 16), size: -1}
	go l.run()
	return l
}

// Add asks for a line, taken at ev for why in the standby phase standby,
// with the caller's gauges and counters; with the queue full (the disk
// stuck) it is dropped and the next line says how many were.
func (l *Log) Add(ev, why, standby string, gauges map[string]int64) {
	select {
	case l.q <- entry{ev: ev, why: why, standby: standby, gauges: gauges}:
	default:
		l.dropped.Add(1)
	}
}

// Sync is Add that returns once the line is written, or after l.wait: a
// suspend's must be taken before the kernel suspends.
func (l *Log) Sync(ev, why, standby string, gauges map[string]int64) {
	done := make(chan struct{})
	t := time.NewTimer(l.wait)
	defer t.Stop()
	select {
	case l.q <- entry{ev: ev, why: why, standby: standby, gauges: gauges, done: done}:
	case <-t.C:
		l.dropped.Add(1)
		return
	}
	select {
	case <-done:
	case <-t.C:
	}
}

// Flush returns once the lines asked for before it are written, or after
// l.wait.
func (l *Log) Flush() {
	done := make(chan struct{})
	t := time.NewTimer(l.wait)
	defer t.Stop()
	select {
	case l.q <- entry{done: done}:
	case <-t.C:
		return
	}
	select {
	case <-done:
	case <-t.C:
	}
}

func (l *Log) run() {
	for e := range l.q {
		if e.ev != "" {
			l.write(e)
		}
		if e.done != nil {
			close(e.done)
		}
	}
}

// writeLine writes a line to the log's file; a variable for the tests (a
// disk filling up mid-line).
var writeLine = func(f *os.File, b []byte) (int, error) { return f.Write(b) }

func (l *Log) write(e entry) {
	// cut: the file ends in a line cut short (a power cut or a forced
	// reset mid-write, a disk full mid-line), checked whenever the size is
	// not known: without a newline first, this line would be glued to it
	// and lost with it, the next Shell's full line too.
	cut := false
	if l.size < 0 {
		l.size = 0
		if st, err := os.Stat(l.path); err == nil {
			l.size = st.Size()
			cut = l.size > 0 && !endsLine(l.path, l.size)
		}
	}
	if l.size >= l.max {
		if os.Rename(l.path, l.path+".1") == nil {
			l.size, l.last, l.lists, cut = 0, nil, nil, false
		}
	}
	if l.em == nil {
		l.em = energyModel()
	}
	s := take(e.ev, emCPUs(l.em))
	for k, v := range e.gauges {
		s.v[k] = v
	}
	r := l.encode(s)
	r.Ev, r.Why, r.Standby, r.Dropped = e.ev, e.why, e.standby, int(l.dropped.Swap(0))
	raw, err := json.Marshal(r)
	if err != nil {
		return
	}
	raw = append(raw, '\n')
	if cut {
		raw = append([]byte{'\n'}, raw...)
	}
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		l.last, l.lists = nil, nil
		return
	}
	n, err := writeLine(f, raw)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	l.size += int64(n)
	if err != nil {
		// A line cut short: start over with everything, on a line of its
		// own (the size and the file's end are read again).
		l.last, l.lists, l.size = nil, nil, -1
	}
}

// endsLine: the file at path, size bytes long, ends with a newline; one
// whose end does not read does not.
func endsLine(path string, size int64) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, 1)
	_, err = f.ReadAt(b, size-1)
	return err == nil && b[0] == '\n'
}

// encode is the record of a snapshot: the values that changed since the
// last line, or all of them in the first.
func (l *Log) encode(s snapshot) Record {
	r := Record{T: s.t, Mono: s.mono.Milliseconds(), Boot: s.boot.Milliseconds(), WakeIRQ: s.wirq}
	if l.last == nil {
		r.Full, r.BootID, r.V = true, bootID(), s.v
		for k, v := range s.lists {
			if len(v) > 0 {
				if r.L == nil {
					r.L = map[string][]string{}
				}
				r.L[k] = v
			}
		}
		l.last, l.lists = s.v, s.lists
		l.encodeFreq(&r, s.freq, true)
		if len(l.em) > 0 {
			r.EM = l.em
		}
		return r
	}
	for k, v := range s.v {
		if old, ok := l.last[k]; !ok || old != v {
			if r.V == nil {
				r.V = map[string]int64{}
			}
			r.V[k] = v
		}
	}
	l.last = s.v
	for k, v := range s.lists {
		if !slices.Equal(l.lists[k], v) {
			if r.L == nil {
				r.L = map[string][]string{}
			}
			r.L[k] = v
			l.lists[k] = v
		}
	}
	l.encodeFreq(&r, s.freq, false)
	return r
}

func bootID() string {
	raw, _ := hal.ReadAttr(filepath.Join(ProcRoot, "sys", "kernel", "random", "boot_id"))
	return strings.TrimSpace(string(raw))
}

type snapshot struct {
	t          time.Time
	mono, boot time.Duration
	v          map[string]int64
	lists      map[string][]string
	freq       map[string]freqTable
	wirq       string
}

// take reads what the record at ev holds, the busy time of each CPU in
// cpus too.
func take(ev string, cpus map[int]bool) snapshot {
	mono, boot := clocks()
	s := snapshot{t: time.Now(), mono: mono, boot: boot, v: map[string]int64{}, lists: map[string][]string{}, freq: map[string]freqTable{}}
	battery(s.v)
	suspendStats(s)
	wakeSources(s)
	names := interrupts(s.v)
	cpuIdle(s.v)
	cpuStat(s.v, cpus)
	freqs(s)
	genpd(s.v)
	qcomStats(s.v)
	xoCounts(s.v)
	cgroups(s.v)
	network(s.v)
	switch ev {
	case EvSuspend:
		s.lists[ListRegs] = regulators()
		s.lists[ListDevs] = runtimeActive()
		s.lists[ListXO] = XOClocks()
		s.lists[ListLPASS] = lpassVotes()
	case EvResume, EvAborted, EvFailed:
		if raw, err := hal.ReadAttr(filepath.Join(hal.SysRoot, "power", "pm_wakeup_irq")); err == nil {
			n := strings.TrimSpace(string(raw))
			s.wirq = strings.TrimSpace(n + " " + names[n])
		}
	}
	return s
}

func sys(parts ...string) string { return filepath.Join(append([]string{hal.SysRoot}, parts...)...) }

func attr(path string) string {
	raw, _ := hal.ReadAttr(path)
	return strings.TrimSpace(string(raw))
}

func num(path string) (int64, bool) {
	v, err := strconv.ParseInt(attr(path), 10, 64)
	return v, err == nil
}

func setNum(v map[string]int64, key, path string) {
	if n, ok := num(path); ok {
		v[key] = n
	}
}

// battery: the first battery's level (%), voltage (uV), current (uA),
// charge and full charge (uAh) and temperature (0.1 C); bat.ext is 1 on
// external power by power.Read's rule, the Shell's: the chargers' online
// where one says, not the battery's status (a bq27411 keeps saying Full
// after the cable is gone at 100%).
func battery(v map[string]int64) {
	dirs, _ := filepath.Glob(sys("class", "power_supply", "*"))
	sort.Strings(dirs)
	for _, d := range dirs {
		if attr(filepath.Join(d, "type")) != "Battery" {
			continue
		}
		for key, f := range map[string]string{"bat.pct": "capacity", "bat.uv": "voltage_now", "bat.ua": "current_now",
			"bat.uah": "charge_now", "bat.full_uah": "charge_full", "bat.temp": "temp"} {
			setNum(v, key, filepath.Join(d, f))
		}
		v["bat.ext"] = 0
		if s, _ := power.Read(); s.Charging {
			v["bat.ext"] = 1
		}
		return
	}
}

// suspendStats: suspend_stats' counters, and its last failure (device,
// errno, step) as a list.
func suspendStats(s snapshot) {
	dir := sys("power", "suspend_stats")
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), "last_") || strings.HasSuffix(e.Name(), "_sleep") {
			setNum(s.v, "susp."+e.Name(), filepath.Join(dir, e.Name()))
		}
	}
	if len(ents) == 0 {
		return
	}
	var fail []string
	for _, f := range []string{"last_failed_dev", "last_failed_errno", "last_failed_step"} {
		if a := attr(filepath.Join(dir, f)); a != "" {
			fail = append(fail, f[len("last_failed_"):]+" "+a)
		}
	}
	s.lists[ListFail] = nonNil(fail)
}

// wakeSources: each wake-up source's wakeups (ws.<name>.wake: it ended
// or called off a suspend), events, activations and time active (ms);
// those active now as a list.
func wakeSources(s snapshot) {
	dirs, _ := filepath.Glob(sys("class", "wakeup", "wakeup*"))
	var active []string
	for _, d := range dirs {
		name := attr(filepath.Join(d, "name"))
		if name == "" {
			continue
		}
		for suffix, f := range map[string]string{"wake": "wakeup_count", "ev": "event_count", "n": "active_count", "ms": "total_time_ms"} {
			if n, ok := num(filepath.Join(d, f)); ok {
				s.v["ws."+name+"."+suffix] += n
			}
		}
		if n, ok := num(filepath.Join(d, "active_time_ms")); ok && n > 0 {
			active = append(active, name)
		}
	}
	sort.Strings(active)
	s.lists[ListActive] = nonNil(slices.Compact(active))
}

// interrupts: each line of /proc/interrupts over all CPUs, as
// irq.<number> <name> (irq.IPI0 and the like for the others); the names by
// number for pm_wakeup_irq.
func interrupts(v map[string]int64) map[string]string {
	names := map[string]string{}
	raw, err := hal.ReadAttr(filepath.Join(ProcRoot, "interrupts"))
	if err != nil {
		return names
	}
	lines := strings.Split(string(raw), "\n")
	if len(lines) == 0 {
		return names
	}
	cpus := len(strings.Fields(lines[0]))
	for _, line := range lines[1:] {
		f := strings.Fields(line)
		if len(f) < 2 || !strings.HasSuffix(f[0], ":") {
			continue
		}
		label := strings.TrimSuffix(f[0], ":")
		var sum int64
		i := 1
		for ; i < len(f) && i <= cpus; i++ {
			n, err := strconv.ParseInt(f[i], 10, 64)
			if err != nil {
				break
			}
			sum += n
		}
		if label == "ERR" || label == "Err" || i == 1 {
			continue
		}
		key := label
		if _, err := strconv.Atoi(label); err == nil && i < len(f) {
			names[label] = f[len(f)-1]
			key += " " + f[len(f)-1]
		}
		v["irq."+key] += sum
	}
	return names
}

// cpuIdle: each idle state's residency (us) and entries over all CPUs,
// awake (idle.<state>.us, .n) and in suspend-to-idle (.s2us, .s2n), and
// how many CPUs have it (the gauge .cpus); cpus is how many CPUs have
// idle states.
func cpuIdle(v map[string]int64) {
	dirs, _ := filepath.Glob(sys("devices", "system", "cpu", "cpu[0-9]*", "cpuidle"))
	if len(dirs) > 0 {
		v["cpus"] = int64(len(dirs))
	}
	for _, d := range dirs {
		states, _ := filepath.Glob(filepath.Join(d, "state[0-9]*"))
		for _, st := range states {
			name := attr(filepath.Join(st, "name"))
			if name == "" {
				continue
			}
			v["idle."+name+".cpus"]++
			for suffix, f := range map[string]string{"us": "time", "n": "usage", "s2us": "s2idle/time", "s2n": "s2idle/usage"} {
				if n, ok := num(filepath.Join(st, f)); ok {
					v["idle."+name+"."+suffix] += n
				}
			}
		}
	}
}

// cpuStat: /proc/stat's busy and idle time over all CPUs (ms), and the
// busy time of each CPU in cpus that is online (busyKey).
func cpuStat(v map[string]int64, cpus map[int]bool) {
	raw, err := hal.ReadAttr(filepath.Join(ProcRoot, "stat"))
	if err != nil {
		return
	}
	lines := strings.Split(string(raw), "\n")
	f := strings.Fields(lines[0])
	if len(f) < 8 || f[0] != "cpu" {
		return
	}
	v["stat.busy_ms"], v["stat.idle_ms"] = statTimes(f)
	for _, line := range lines[1:] {
		f := strings.Fields(line)
		if len(f) < 8 || !strings.HasPrefix(f[0], "cpu") {
			break
		}
		if c, err := strconv.Atoi(f[0][len("cpu"):]); err == nil && cpus[c] {
			v[busyKey(c)], _ = statTimes(f)
		}
	}
}

// statTimes: a /proc/stat cpu line's busy and idle time (ms).
func statTimes(f []string) (busy, idle int64) {
	for i, s := range f[1:] {
		n, _ := strconv.ParseInt(s, 10, 64)
		switch i {
		case 3, 4: // idle, iowait
			idle += n
		case 8, 9: // guest time is in user's already
		default:
			busy += n
		}
	}
	// USER_HZ is 100 on arm64 and x86.
	return busy * 10, idle * 10
}

// genpd: the power domains' idle states (debugfs pm_genpd), time (ms) and
// entries: pd.<domain>.<state>.ms, .n. The cluster's power-down is there.
func genpd(v map[string]int64) {
	dirs, _ := filepath.Glob(sys("kernel", "debug", "pm_genpd", "*"))
	for _, d := range dirs {
		raw, err := hal.ReadAttr(filepath.Join(d, "idle_states"))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n") {
			f := strings.Fields(line)
			if len(f) < 3 || len(f[0]) < 2 || f[0][0] != 'S' {
				continue
			}
			if _, err := strconv.Atoi(f[0][1:]); err != nil {
				continue
			}
			ms, err1 := strconv.ParseInt(f[1], 10, 64)
			n, err2 := strconv.ParseInt(f[2], 10, 64)
			if err1 == nil && err2 == nil {
				key := "pd." + filepath.Base(d) + "." + f[0]
				v[key+".ms"], v[key+".n"] = ms, n
			}
		}
	}
}

// qcomStats: the SoC's sleep modes and the subsystems' sleep (debugfs
// qcom_stats: aosd, cxsd, ddr, modem, adsp, ...): entries and the
// accumulated time in 19.2 MHz ticks, soc.<name>.n, .ticks.
func qcomStats(v map[string]int64) {
	files, _ := filepath.Glob(sys("kernel", "debug", "qcom_stats", "*"))
	for _, p := range files {
		raw, err := hal.ReadAttr(p)
		if err != nil {
			continue
		}
		key := "soc." + filepath.Base(p)
		for _, line := range strings.Split(string(raw), "\n") {
			k, val, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			n, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64)
			if err != nil {
				continue
			}
			switch strings.TrimSpace(k) {
			case "Count":
				v[key+".n"] = n
			case "Accumulated Duration":
				v[key+".ticks"] = n
			}
		}
	}
}

// cgroups: the CPU time (ms) of each service, the groups under it (the
// Shell's apps) and each app scope: cpu.<group>.
func cgroups(v map[string]int64) {
	root := sys("fs", "cgroup")
	var dirs []string
	for _, pat := range []string{"system.slice/*", "system.slice/*/*", "phone-apps.slice/*"} {
		m, _ := filepath.Glob(filepath.Join(root, pat, "cpu.stat"))
		dirs = append(dirs, m...)
	}
	for _, p := range dirs {
		raw, err := hal.ReadAttr(p)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if us, ok := strings.CutPrefix(line, "usage_usec "); ok {
				if n, err := strconv.ParseInt(us, 10, 64); err == nil {
					rel, _ := filepath.Rel(root, filepath.Dir(p))
					v["cpu."+rel] = n / 1000
				}
				break
			}
		}
	}
}

// network: packets in and out of each interface but lo, and whether it is
// up (net.<if>.up: a Wi-Fi association lost over a suspend shows there).
func network(v map[string]int64) {
	dirs, _ := filepath.Glob(sys("class", "net", "*"))
	for _, d := range dirs {
		name := filepath.Base(d)
		if name == "lo" {
			continue
		}
		key := "net." + name
		setNum(v, key+".rx", filepath.Join(d, "statistics", "rx_packets"))
		setNum(v, key+".tx", filepath.Join(d, "statistics", "tx_packets"))
		up := int64(0)
		switch attr(filepath.Join(d, "operstate")) {
		case "up":
			up = 1
		case "unknown":
			if c, ok := num(filepath.Join(d, "carrier")); ok && c > 0 {
				up = 1
			}
		}
		v[key+".up"] = up
	}
}

// regulators: the regulators enabled.
func regulators() []string {
	dirs, _ := filepath.Glob(sys("class", "regulator", "regulator.*"))
	var on []string
	for _, d := range dirs {
		if attr(filepath.Join(d, "state")) == "enabled" {
			on = append(on, cmp.Or(attr(filepath.Join(d, "name")), filepath.Base(d)))
		}
	}
	sort.Strings(on)
	return nonNil(slices.Compact(on))
}

// xoRe: the clocks of the SoC's crystal and its buffers, which RPMh keeps
// running while a consumer holds one (clk-rpmh's names: bi_tcxo,
// ln_bb_clk2, rf_clk1 and their _ao halves, which hold it only awake).
var xoRe = regexp.MustCompile(`^(bi_tcxo|ln_bb_clk|lnbb_clk|rf_clk|rfclk)`)

// xoClockDirs are the crystal's clocks in debugfs.
func xoClockDirs() []string {
	dirs, _ := filepath.Glob(sys("kernel", "debug", "clk", "*"))
	var out []string
	for _, d := range dirs {
		if xoRe.MatchString(filepath.Base(d)) {
			out = append(out, d)
		}
	}
	return out
}

// XOClocks are the crystal's clocks enabled now (debugfs clk's
// clk_enable_count above 0): one held at a suspend, not an _ao one, keeps
// the crystal on through it, and the SoC out of AOSS sleep. A counter,
// read without resuming anything (clk_summary resumes the clock
// controllers).
func XOClocks() []string {
	var on []string
	for _, d := range xoClockDirs() {
		if n, ok := num(filepath.Join(d, "clk_enable_count")); ok && n > 0 {
			on = append(on, filepath.Base(d))
		}
	}
	sort.Strings(on)
	return nonNil(on)
}

// xoPrefix: each crystal clock's enable count in a line (xo.bi_tcxo);
// logs from before 2026-12-15 have none.
const xoPrefix = "xo."

// xoCounts: each crystal clock's enable count, at every line and 0s too
// (a count that falls to 0 is logged). One that rises from suspend to
// suspend is a driver enabling it more often than it disables it, which
// holds the crystal on through every suspend (xoLeakLine).
func xoCounts(v map[string]int64) {
	for _, d := range xoClockDirs() {
		setNum(v, xoPrefix+filepath.Base(d), filepath.Join(d, "clk_enable_count"))
	}
}

// xoClockFiles: the crystal's clocks' counts and rates, under SysRoot.
func xoClockFiles() []string {
	var out []string
	for _, d := range xoClockDirs() {
		rel, _ := filepath.Rel(hal.SysRoot, d)
		for _, f := range []string{"clk_enable_count", "clk_prepare_count", "clk_rate"} {
			out = append(out, filepath.Join(rel, f))
		}
	}
	return out
}

// lpassVotes are the ADSP's audio clocks prepared now (debugfs clk's
// clk_prepare_count above 0; q6afe's and q6prm's are named LPASS_*): each
// is a vote that keeps part of the audio block (LPASS) powered, and the
// ADSP with it. The QCM6490's 6.18 kernel has the LPI pin controller and
// the codec macros hold LPASS_HW_MACRO and LPASS_HW_DCODEC from probe to
// removal.
func lpassVotes() []string {
	dirs, _ := filepath.Glob(sys("kernel", "debug", "clk", "LPASS_*"))
	var on []string
	for _, d := range dirs {
		if n, ok := num(filepath.Join(d, "clk_prepare_count")); ok && n > 0 {
			on = append(on, filepath.Base(d))
		}
	}
	return nonNil(on)
}

// lpassClockFiles: the audio block's clocks' counts, under SysRoot.
var lpassClockFiles = []string{"kernel/debug/clk/LPASS_*/clk_prepare_count", "kernel/debug/clk/LPASS_*/clk_enable_count"}

// unsynced are the platform devices whose driver's sync_state has not
// come (state_synced 0) because a consumer has not probed: until it
// does they keep what the boot left on, an interconnect every bus at its
// highest bandwidth and the RPMh power domains each rail in use at its
// highest level, in the sleep set too.
func unsynced() []string {
	files, _ := filepath.Glob(sys("bus", "platform", "devices", "*", "state_synced"))
	var out []string
	for _, f := range files {
		if attr(f) == "0" {
			out = append(out, filepath.Base(filepath.Dir(f)))
		}
	}
	return nonNil(out)
}

// holdsSleepVotes: an unsynced device whose boot votes keep the SoC out
// of AOSS sleep and CX collapse in every suspend.
func holdsSleepVotes(dev string) bool {
	return strings.Contains(dev, "interconnect") || strings.HasSuffix(dev, "power-controller")
}

// runtimeActive: the platform, I2C and SPI devices runtime PM has active.
func runtimeActive() []string {
	var on []string
	for _, bus := range []string{"platform", "i2c", "spi"} {
		dirs, _ := filepath.Glob(sys("bus", bus, "devices", "*"))
		for _, d := range dirs {
			if attr(filepath.Join(d, "power", "runtime_status")) == "active" {
				on = append(on, filepath.Base(d))
			}
		}
	}
	sort.Strings(on)
	return nonNil(slices.Compact(on))
}

func nonNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// ReadFile is the records of a log, oldest first; lines that do not parse
// (one cut short by the power going) are skipped and counted.
func ReadFile(path string) ([]Record, int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	var out []Record
	bad := 0
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var r Record
		if json.Unmarshal(line, &r) != nil || r.Ev == "" {
			bad++
			continue
		}
		out = append(out, r)
	}
	return out, bad, nil
}

// ReadFiles is ReadFile of each that exists, in order (Name+".1" before
// Name).
func ReadFiles(paths ...string) ([]Record, int, error) {
	var out []Record
	bad, found := 0, false
	for _, p := range paths {
		recs, b, err := ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		found = true
		out, bad = append(out, recs...), bad+b
	}
	if !found {
		return nil, 0, errors.New("no power log in " + strings.Join(paths, ", "))
	}
	return out, bad, nil
}
