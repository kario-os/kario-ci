package powerlog

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// qcomHz is qcom_stats' unit: the SoC's always-on timer (19.2 MHz on
// sdm845 and sc7280).
const qcomHz = 19_200_000

func ticks(n int64) time.Duration { return time.Duration(float64(n) / qcomHz * float64(time.Second)) }

// span is the stretch between two lines of one boot.
type span struct {
	prev, cur     *Record
	awake, asleep time.Duration
	screen, ext   bool
	suspend       bool // from a suspend's line to the next line
	// end is how the suspend this span starts at ended (EvResume,
	// EvAborted, EvFailed; "" if not a suspend's or no line says) and
	// endIRQ the wake interrupt that line names: the line after the
	// suspend's, or a later one where a Shell before 2026-12-08 logged the
	// screen coming on first (lateEnds).
	end, endIRQ    string
	uah, pct       int64
	hasUAh, hasPct bool
	// jump: charge_now's step over the span when it is a jump of the
	// gauge (gaugeJump), µAh fallen (below 0: risen), left out of uah,
	// so hasUAh is false.
	jump            int64
	why             string
	d               map[string]int64
	upBefore, upNow map[string]int64
	fq              map[string]freqTable // how much each clock rose (advanceFreq)
	em              map[string]Energy    // the boot's energy models, from its last full line
}

func (s span) total() time.Duration { return s.awake + s.asleep }

// state is the span's row in the battery's tables: a suspend's span is
// suspended.
func (s span) state() string {
	switch {
	case s.suspend:
		return "suspended"
	case s.screen:
		return "screen on"
	}
	return "awake, screen off"
}

// A step of charge_now is the gauge's jump, not a draw, when it falls by
// more than the phone can draw in the span's time (jumpAwakeMA awake,
// jumpAsleepMA suspended) or rises on battery, by more than gaugeSlack
// either way. Report 019's 6T fell 74 mAh in 14 s awake and rose 20 mAh in
// 15 s, and wobbled by up to 4 mAh that the next lines took back.
// jumpAwakeMA is above either phone's draw with the screen and every core
// flat out, jumpAsleepMA six times the 6T's worst night suspended (41 mA).
const (
	jumpAwakeMA  = 4000
	jumpAsleepMA = 250
	gaugeSlack   = 8000 // µAh
)

func gaugeJump(s span) bool {
	most := jumpAwakeMA*s.awake.Hours() + jumpAsleepMA*s.asleep.Hours()
	return float64(s.uah) > 1000*most+gaugeSlack || s.uah < -gaugeSlack
}

// gaugeMin: no mA from charge_now over less time; in it one step of the
// gauge (1 mAh on the 6T's) is 60 mA or more.
const gaugeMin = time.Minute

// jumpLine names the gauge's jumps among the spans, left out of every mA:
// each one's step, time and state, the first five; "" without one.
func jumpLine(spans []span) string {
	var parts []string
	n := 0
	for _, s := range spans {
		if s.jump == 0 {
			continue
		}
		if n++; n > 5 {
			continue
		}
		step := fmt.Sprintf("a fall of %.0f mAh", float64(s.jump)/1000)
		if s.jump < 0 {
			step = fmt.Sprintf("a rise of %.0f mAh", float64(-s.jump)/1000)
		}
		parts = append(parts, fmt.Sprintf("%s in %s %s (%s to %s)", step, dur(s.total()), s.state(),
			s.prev.T.Format("2006-01-02 15:04:05"), s.cur.T.Format("15:04:05")))
	}
	if n == 0 {
		return ""
	}
	if n > 5 {
		parts = append(parts, fmt.Sprintf("%d more", n-5))
	}
	what := "1 jump"
	if n > 1 {
		what = fmt.Sprintf("%d jumps", n)
	}
	return fmt.Sprintf("%s of charge_now, out of every mA (a fall faster than the phone draws, or a rise on battery): %s", what, strings.Join(parts, "; "))
}

// gauge: a value that is not a counter.
func gauge(k string) bool {
	return strings.HasPrefix(k, "bat.") || k == "screen" || k == "cpus" || strings.HasSuffix(k, ".up") || strings.HasSuffix(k, ".cpus") ||
		strings.HasPrefix(k, xoPrefix) || k == ShellWakeAt
}

type replay struct {
	spans         []span
	boots, lines  int
	first, last   *Record
	firstV, lastV map[string]int64
	regs, devs    []string
	xo            []string // nil: no line had the list (logs before 2026-12-08)
	lpass         []string
	fails         []string
	dropped       int
	cpus          int64
	full          int64             // uAh
	clocks        map[string]bool   // with a time at each frequency in a line
	noFreq        map[string]bool   // ListNoFreq's names in a line
	em            map[string]Energy // the last energy model of each policy in a span
	// xoFirst and xoLast: the crystal's clocks' enable counts at the first
	// and the last suspend's line of the last boot in these hours with
	// them (logs from 2026-12-15), xoSuspends those lines, both counted.
	xoFirst, xoLast map[string]int64
	xoBoot          string
	xoSuspends      int
}

func ended(ev string) bool { return ev == EvResume || ev == EvAborted || ev == EvFailed }

// shellValue: a value the Shell adds to a line (its gauges and counters),
// not one read from the kernel.
func shellValue(k string) bool { return k == "screen" || strings.HasPrefix(k, shellPrefix) }

// lateEnds is, by the index of each suspend's line, the line that says how
// it ended, and the lines that came after other lines of the same wake. A
// Shell before 2026-12-08 wrote the resume's line from the goroutine that
// suspended, after the loop could log the screen a key turned on: such a
// line holds the suspend's Shell values (the screen off, the counters as
// they were), older than the lines before it.
func lateEnds(recs []Record) (map[int]*Record, map[int]bool) {
	ends, late := map[int]*Record{}, map[int]bool{}
	boot, pending := "", -1
	for i := range recs {
		r := &recs[i]
		switch {
		case r.Full && r.BootID != boot:
			boot, pending = r.BootID, -1
		case r.Ev == EvStart:
			pending = -1
		}
		switch {
		case r.Ev == EvSuspend:
			pending = i
		case ended(r.Ev) && pending >= 0:
			ends[pending] = r
			if i != pending+1 {
				late[i] = true
			}
			pending = -1
		}
	}
	return ends, late
}

func replayOf(recs []Record, from, to time.Time) replay {
	rp := replay{clocks: map[string]bool{}, noFreq: map[string]bool{}, em: map[string]Energy{}}
	in := func(t time.Time) bool { return (from.IsZero() || !t.Before(from)) && (to.IsZero() || !t.After(to)) }
	ends, late := lateEnds(recs)
	var prev *Record
	prevAt := -1
	// st: the values as the lines wrote them; was: the previous line's
	// state, which differs from st after a late line.
	st, was, lists := map[string]int64{}, map[string]int64{}, map[string][]string{}
	var fq map[string]freqTable
	var em map[string]Energy
	boot, synced, counted := "", false, ""
	for i := range recs {
		r := &recs[i]
		if r.Full && r.BootID != boot {
			boot, prev, synced = r.BootID, nil, true
			st, was, lists, fq = map[string]int64{}, map[string]int64{}, map[string][]string{}, nil
		}
		if r.Full {
			em = r.EM
		}
		if synced && in(r.T) && counted != boot {
			counted = boot
			rp.boots++
		}
		next := maps.Clone(st)
		if r.Full {
			next = maps.Clone(r.V)
			lists = map[string][]string{}
		}
		maps.Copy(next, r.V)
		// A late line's Shell values are the suspend's: the lines before it
		// hold newer ones. The next line is written against it as it is, so
		// only this line's state takes the newer ones.
		state := next
		if late[i] {
			state = maps.Clone(next)
			for k := range state {
				if shellValue(k) {
					delete(state, k)
				}
			}
			for k, v := range was {
				if shellValue(k) {
					state[k] = v
				}
			}
		}
		maps.Copy(lists, r.L)
		if !synced {
			continue
		}
		if in(r.T) {
			rp.lines++
			rp.dropped += r.Dropped
			if rp.first == nil {
				rp.first, rp.firstV = r, state
			}
			rp.last, rp.lastV = r, state
			if r.Ev == EvSuspend {
				rp.regs, rp.devs, rp.xo, rp.lpass = lists[ListRegs], lists[ListDevs], lists[ListXO], lists[ListLPASS]
				if xo := strip(state, xoPrefix); len(xo) > 0 {
					if rp.xoBoot != boot {
						rp.xoFirst, rp.xoBoot, rp.xoSuspends = xo, boot, 0
					}
					rp.xoLast = xo
					rp.xoSuspends++
				}
			}
			if f, ok := r.L[ListFail]; ok && len(f) > 0 {
				rp.fails = append(rp.fails, r.T.Format("15:04:05")+" "+strings.Join(f, ", "))
			}
			rp.cpus = max(rp.cpus, next["cpus"])
			rp.full = max(rp.full, next["bat.full_uah"])
			for name := range r.Freq {
				rp.clocks[name] = true
			}
			for _, name := range lists[ListNoFreq] {
				rp.noFreq[name] = true
			}
		}
		nextFq, rose := advanceFreq(fq, r)
		if prev != nil && in(prev.T) && in(r.T) {
			s := spanOf(prev, was, r, state)
			if e := ends[prevAt]; s.suspend && e != nil {
				s.end, s.endIRQ = e.Ev, e.WakeIRQ
			}
			s.fq, s.em = map[string]freqTable{}, em
			for name, t := range rose {
				if plausible(t, s.awake) {
					s.fq[name] = t
				}
			}
			maps.Copy(rp.em, em)
			rp.spans = append(rp.spans, s)
		}
		st, was, prev, prevAt, fq = next, state, r, i, nextFq
	}
	return rp
}

func spanOf(prev *Record, before map[string]int64, cur *Record, now map[string]int64) span {
	s := span{prev: prev, cur: cur, d: map[string]int64{}, upBefore: before, upNow: now}
	s.awake = time.Duration(max(0, cur.Mono-prev.Mono)) * time.Millisecond
	s.asleep = time.Duration(max(0, (cur.Boot-cur.Mono)-(prev.Boot-prev.Mono))) * time.Millisecond
	s.screen = before["screen"] == 1
	s.ext = before["bat.ext"] == 1 || now["bat.ext"] == 1
	s.suspend = prev.Ev == EvSuspend
	if a, ok := before["bat.uah"]; ok {
		if b, ok := now["bat.uah"]; ok {
			s.uah, s.hasUAh = a-b, true
			if !s.ext && gaugeJump(s) {
				s.jump, s.uah, s.hasUAh = s.uah, 0, false
			}
		}
	}
	if a, ok := before["bat.pct"]; ok {
		if b, ok := now["bat.pct"]; ok {
			s.pct, s.hasPct = a-b, true
		}
	}
	for k, v := range now {
		if gauge(k) {
			continue
		}
		old, ok := before[k]
		switch {
		case !ok || v < old || cur.Ev == EvStart && strings.HasPrefix(k, shellPrefix):
			// New, or counted from zero again (a service or the Shell
			// started over).
			s.d[k] = v
		case v > old:
			s.d[k] = v - old
		}
	}
	switch {
	case cur.Ev == EvTick && cur.Why != "":
		s.why = cur.Why
	case prev.Ev == EvResume || prev.Ev == EvAborted:
		s.why = "just woke"
	case prev.Ev == EvScreenOff:
		s.why = "screen just off"
	case prev.Ev == EvTick && prev.Why != "":
		s.why = prev.Why
	default:
		s.why = "?"
	}
	return s
}

// The names by kind, the 6T's (sdm845) and the QCM6490's (sc7280): on
// sc7280 the Wi-Fi is WCN6750 behind the WPSS (ath11k's copy engine
// interrupts ce0 to ce11, ce2 its wake), the charger reports through
// the ADSP's PMIC_RTR_ADSP_APPS channel and USB's PHY interrupts, and
// Bluetooth wakes the phone through its UART's wake interrupt.
var (
	modemRe = regexp.MustCompile(`(?i)ipcrtr|ipa|rmnet|mss|modem|qrtr|4080000\.remoteproc|qmi`)
	wifiRe  = regexp.MustCompile(`(?i)wlan|ath10k|ath11k|wifi|wcn|wpss|18800000|17a10040|8a00000\.remoteproc|dp_ext_irq|(^|\s)ce\d+$`)
	chgRe   = regexp.MustCompile(`(?i)charger|usb|pmi8998|battery|bq27|pmic_rtr|pmic_glink|pmic-glink|battmgr|ucsi|hs_phy|ss_phy`)
	dspRe   = regexp.MustCompile(`(?i)adsp|cdsp|slpi|lpass|3700000\.remoteproc|a300000\.remoteproc`)
	rtcRe   = regexp.MustCompile(`(?i)rtc|alarm`)
	keyRe   = regexp.MustCompile(`(?i)pwrkey|resin|gpio-keys|keypad|hall|tca8418`)
	btRe    = regexp.MustCompile(`(?i)bluetooth|hci\d|serial:wakeup|99c000\.serial`)
)

// kind says what a wake-up source or interrupt belongs to; the charger
// before the DSP, whose channel it reports on.
func kind(name string) string {
	switch {
	case wifiRe.MatchString(name):
		return "Wi-Fi"
	case modemRe.MatchString(name):
		return "modem"
	case chgRe.MatchString(name):
		return "charger"
	case dspRe.MatchString(name):
		return "DSP"
	case rtcRe.MatchString(name):
		return "RTC"
	case keyRe.MatchString(name):
		return "keys"
	case btRe.MatchString(name):
		return "Bluetooth"
	}
	return ""
}

func hours(d time.Duration) string { return fmt.Sprintf("%.2f", d.Hours()) }

func share(part, whole time.Duration) string {
	if whole <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f %%", 100*float64(part)/float64(whole))
}

func dur(d time.Duration) string {
	switch {
	case d >= time.Hour:
		return fmt.Sprintf("%.1f h", d.Hours())
	case d >= time.Minute:
		return fmt.Sprintf("%.1f min", d.Minutes())
	}
	return fmt.Sprintf("%.1f s", d.Seconds())
}

func median(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	slices.Sort(ds)
	return ds[len(ds)/2]
}

// sum is the counters' deltas over the spans that pass keep.
func sum(spans []span, prefix string, keep func(span) bool) map[string]int64 {
	out := map[string]int64{}
	for _, s := range spans {
		if keep != nil && !keep(s) {
			continue
		}
		for k, v := range s.d {
			if strings.HasPrefix(k, prefix) {
				out[strings.TrimPrefix(k, prefix)] += v
			}
		}
	}
	return out
}

// top is the keys of m by value, largest first, at most n (0: all).
func top(m map[string]int64, n int) []string {
	keys := slices.Collect(maps.Keys(m))
	sort.Slice(keys, func(i, j int) bool {
		if m[keys[i]] != m[keys[j]] {
			return m[keys[i]] > m[keys[j]]
		}
		return keys[i] < keys[j]
	})
	if n > 0 && len(keys) > n {
		keys = keys[:n]
	}
	return keys
}

// Report writes tables of the records from..to (a zero time: no bound):
// where the time went, the battery's drain in each state, what woke the
// phone, the wake-up sources, the modem's and Wi-Fi's part, what kept it
// awake with the screen off, the interrupts, the CPU time by service and
// app, the CPU's, the GPU's and UFS's time at each frequency, the idle states,
// the SoC's low-power modes and what stayed on.
func Report(w io.Writer, recs []Record, from, to time.Time) error {
	rp := replayOf(recs, from, to)
	if rp.first == nil || len(rp.spans) == 0 {
		_, err := fmt.Fprintln(w, "no power log lines in that time (two lines of one boot at least)")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	p := func(format string, a ...any) { fmt.Fprintf(tw, format+"\n", a...) }

	var elapsed, asleep, awakeOff, awakeOn, ext time.Duration
	var suspends, aborted, failed int
	var sleeps []time.Duration
	// A state's charged: its time charge_now covers; hasUAh: the gauge
	// gave it (a jump too).
	type bucket struct {
		t, charged time.Duration
		uah, pct   int64
		hasUAh     bool
	}
	b := map[string]*bucket{"suspended": {}, "awake, screen off": {}, "screen on": {}}
	for _, s := range rp.spans {
		elapsed += s.total()
		switch {
		case s.ext:
			ext += s.total()
		case s.suspend:
			asleep += s.asleep
			awakeOff += s.awake
		case s.screen:
			awakeOn += s.total()
		default:
			awakeOff += s.total()
		}
		if s.suspend {
			switch s.end {
			case EvResume:
				suspends++
				sleeps = append(sleeps, s.asleep)
			case EvAborted:
				aborted++
			case EvFailed:
				failed++
			}
		}
		if s.ext {
			continue
		}
		bk := b[s.state()]
		bk.t += s.total()
		bk.pct += s.pct
		bk.hasUAh = bk.hasUAh || s.hasUAh || s.jump != 0
		if s.hasUAh {
			bk.uah += s.uah
			bk.charged += s.total()
		}
	}
	rate := func(bk *bucket) (float64, bool) {
		if bk.charged < gaugeMin {
			return 0, false
		}
		return float64(bk.uah) / 1000 / bk.charged.Hours(), true
	}

	p("Power log %s to %s (%s), %d boot(s), %d lines", rp.first.T.Format("2006-01-02 15:04"), rp.last.T.Format("2006-01-02 15:04"),
		dur(elapsed), rp.boots, rp.lines)
	p("")
	p("Time")
	p("  suspended\t%s\t%s", dur(asleep), share(asleep, elapsed))
	p("  awake, screen off\t%s\t%s", dur(awakeOff), share(awakeOff, elapsed))
	p("  screen on\t%s\t%s", dur(awakeOn), share(awakeOn, elapsed))
	p("  on external power\t%s\t%s", dur(ext), share(ext, elapsed))
	p("Suspends: %d (%d called off by a wake-up event, %d failed); median %s asleep, longest %s",
		suspends, aborted, failed, dur(median(slices.Clone(sleeps))), dur(slices.Max(append([]time.Duration{0}, sleeps...))))
	if windows := awakeWindows(rp.spans); len(windows) > 0 {
		p("Awake after a wake with the screen off: median %s, longest %s (%d wakes)", dur(median(slices.Clone(windows))), dur(slices.Max(windows)), len(windows))
	}
	p("")

	p("Battery: %d %% to %d %%%s", rp.firstV["bat.pct"], rp.lastV["bat.pct"], fullOf(rp.full))
	p("  state\thours\tmAh\tmA\t%%/h")
	for _, name := range []string{"suspended", "awake, screen off", "screen on"} {
		bk := b[name]
		if bk.t <= 0 {
			continue
		}
		mah, ma := "-", "-"
		pctH := fmt.Sprintf("%.2f", float64(bk.pct)/bk.t.Hours())
		if m, ok := rate(bk); ok {
			mah, ma = fmt.Sprintf("%.0f", float64(bk.uah)/1000), fmt.Sprintf("%.1f", m)
			if rp.full > 0 {
				pctH = fmt.Sprintf("%.2f", 100*float64(bk.uah)/float64(rp.full)/bk.charged.Hours())
			}
		} else if bk.hasUAh {
			ma = "too short"
		}
		p("  %s\t%s\t%s\t%s\t%s", name, hours(bk.t), mah, ma, pctH)
	}
	if bk := b["suspended"]; rp.full > 0 {
		if _, ok := rate(bk); ok {
			p("  8 hours at the suspended rate: %.1f %% of the full charge", 800*float64(bk.uah)/float64(rp.full)/bk.charged.Hours())
		}
	}
	if all := b["suspended"].charged + b["awake, screen off"].charged; all >= gaugeMin && b["suspended"].charged > 0 && rp.full > 0 {
		used := b["suspended"].uah + b["awake, screen off"].uah
		p("  8 hours with the screen off as in this log: %.1f %% of the full charge", 800*float64(used)/float64(rp.full)/all.Hours())
	}
	if line := jumpLine(rp.spans); line != "" {
		p("  left out: %s", line)
	}
	p("")

	reasons := map[string]int64{}
	for _, s := range rp.spans {
		if s.end == EvResume {
			reasons[wokenBy(s)]++
		}
	}
	if len(reasons) > 0 {
		p("What woke the phone (%d wakes)", suspends)
		p("  wakes\tshare\tby")
		for _, k := range top(reasons, 12) {
			p("  %d\t%.0f %%\t%s", reasons[k], 100*float64(reasons[k])/float64(suspends), k)
		}
		p("")
	}

	ws := sum(rp.spans, "ws.", nil)
	var src []string
	for k := range ws {
		if name, ok := strings.CutSuffix(k, ".ev"); ok && (ws[k] > 0 || ws[name+".wake"] > 0) {
			src = append(src, name)
		}
	}
	sort.Slice(src, func(i, j int) bool {
		a, b := src[i], src[j]
		if ws[a+".wake"] != ws[b+".wake"] {
			return ws[a+".wake"] > ws[b+".wake"]
		}
		if ws[a+".ev"] != ws[b+".ev"] {
			return ws[a+".ev"] > ws[b+".ev"]
		}
		return a < b
	})
	if len(src) > 0 {
		p("Wake-up sources (wakeups: ended or called off a suspend; events: reported awake)")
		p("  wakeups\tevents\tactive\tkind\tsource")
		for _, name := range src[:min(len(src), 15)] {
			p("  %d\t%d\t%s\t%s\t%s", ws[name+".wake"], ws[name+".ev"], dur(time.Duration(ws[name+".ms"])*time.Millisecond), kind(name), name)
		}
		var modem, wifi int64
		for _, name := range src {
			switch kind(name) {
			case "modem":
				modem += ws[name+".wake"]
			case "Wi-Fi":
				wifi += ws[name+".wake"]
			}
		}
		p("  the modem's wakeups: %d, Wi-Fi's: %d", modem, wifi)
		p("")
	}
	networkLines(p, rp.spans)

	why := map[string]int64{}
	for _, s := range rp.spans {
		if !s.screen && !s.ext && !s.suspend {
			why[s.why] += int64(s.total())
		}
	}
	if len(why) > 0 {
		p("Awake with the screen off, by what the Shell said kept it awake")
		p("  time\tshare\treason")
		for _, k := range top(why, 10) {
			p("  %s\t%s\t%s", dur(time.Duration(why[k])), share(time.Duration(why[k]), awakeOff), k)
		}
		p("")
	}

	irq := sum(rp.spans, "irq.", nil)
	irqAsleep := sum(rp.spans, "irq.", func(s span) bool { return s.suspend })
	if len(irq) > 0 {
		p("Interrupts (suspended: over a suspend's span, which they woke the CPU in or ended)")
		p("  all\tsuspended\tkind\tinterrupt")
		shown := top(irq, 15)
		for _, k := range top(irqAsleep, 10) {
			if irqAsleep[k] > 0 && !slices.Contains(shown, k) {
				shown = append(shown, k)
			}
		}
		for _, k := range shown {
			p("  %d\t%d\t%s\t%s", irq[k], irqAsleep[k], kind(k), k)
		}
		p("")
	}

	cpuLines(p, rp, awakeOff+awakeOn)
	freqLines(p, rp)
	idleLines(p, rp, asleep, awakeOff+awakeOn)
	socLines(p, rp, asleep, elapsed)

	if len(rp.regs) > 0 {
		p("Regulators on at the last suspend (%d): %s", len(rp.regs), strings.Join(rp.regs, " "))
	}
	if len(rp.devs) > 0 {
		p("Devices runtime-active at the last suspend (%d): %s", len(rp.devs), strings.Join(rp.devs, " "))
	}
	if line := xoLine(rp); line != "" {
		p("%s", line)
	}
	if line := xoLeakLine(rp); line != "" {
		p("%s", line)
	}
	if line := lpassLine(rp); line != "" {
		p("%s", line)
	}
	for _, f := range rp.fails {
		p("Suspend failure: %s", f)
	}
	if rp.dropped > 0 {
		p("Lines the Shell dropped (the disk did not keep up): %d", rp.dropped)
	}
	return tw.Flush()
}

// xoLine names the crystal's clocks held at the last suspend, with their
// enable counts where its line has them; "" where no line listed them.
func xoLine(rp replay) string {
	switch {
	case rp.xo == nil:
		return ""
	case len(rp.xo) == 0:
		return "Crystal (XO) clocks held at the last suspend: none"
	case len(rp.xoLast) == 0:
		return fmt.Sprintf("Crystal (XO) clocks held at the last suspend (%d; _ao: only awake): %s", len(rp.xo), strings.Join(rp.xo, " "))
	}
	names := make([]string, len(rp.xo))
	for i, name := range rp.xo {
		names[i] = name
		if n, ok := rp.xoLast[name]; ok {
			names[i] = fmt.Sprintf("%s (%d)", name, n)
		}
	}
	return fmt.Sprintf("Crystal (XO) clocks held at the last suspend (%d; _ao: only awake; enable counts in brackets): %s", len(rp.xo), strings.Join(names, " "))
}

// A crystal clock's enable count that says a driver enables it more often
// than it disables it: up xoLeakRise or more from the first suspend of a
// boot in these hours to the last, or xoLeakHeld or more at the last (no
// set of drivers holds the crystal that often: about 8 on the 6T awake).
const (
	xoLeakRise = 10
	xoLeakHeld = 100
)

// xoLeakLine names the crystal's clocks so counted at the last suspend
// (not the _ao ones, which hold it only awake), with their counts; ""
// without one. Such a clock holds the crystal on in every suspend, the
// SoC out of AOSS sleep: on the 6T's 7.1 kernel, the UFS host's lane
// clocks (report 018: bi_tcxo at 1774 after 35.7 h).
func xoLeakLine(rp replay) string {
	var leaks []string
	for _, name := range slices.Sorted(maps.Keys(rp.xoLast)) {
		n := rp.xoLast[name]
		if strings.HasSuffix(name, "_ao") {
			continue
		}
		first, ok := rp.xoFirst[name]
		if !ok {
			first = n
		}
		switch {
		case n-first >= xoLeakRise:
			leaks = append(leaks, fmt.Sprintf("%s %d (up %d in %d suspends)", name, n, n-first, rp.xoSuspends-1))
		case n >= xoLeakHeld:
			leaks = append(leaks, fmt.Sprintf("%s %d", name, n))
		}
	}
	if len(leaks) == 0 {
		return ""
	}
	return "Crystal clocks enabled more often than disabled (a driver's leak: the crystal stays on in every suspend, the SoC out of AOSS sleep; " +
		"on the 6T's 7.1 kernel the UFS lane clocks, 39-oneplus-6t.md §16.16): " + strings.Join(leaks, ", ")
}

// lpassLine names q6afe's clocks held at the last suspend (lpassVotes);
// "" where none was or no line listed them.
func lpassLine(rp replay) string {
	if len(rp.lpass) == 0 {
		return ""
	}
	return fmt.Sprintf("LPASS votes held at the last suspend (%d; the ADSP keeps part of the audio block powered for each, 28-battery.md §13.2): %s",
		len(rp.lpass), strings.Join(rp.lpass, " "))
}

func fullOf(uah int64) string {
	if uah <= 0 {
		return ""
	}
	return fmt.Sprintf(" (full charge %d mAh)", uah/1000)
}

// wokenBy names what ended a suspend: the wake-up sources whose wakeups
// rose over it, else the wake interrupt.
func wokenBy(s span) string {
	var names []string
	for k, v := range s.d {
		if name, ok := strings.CutSuffix(strings.TrimPrefix(k, "ws."), ".wake"); ok && strings.HasPrefix(k, "ws.") && v > 0 {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	switch {
	case len(names) > 0:
		return strings.Join(names, " + ")
	case s.endIRQ != "":
		return "irq " + s.endIRQ
	}
	return "no wake-up source counted"
}

// awakeWindows: how long the phone stayed up after each wake with the
// screen off, from the resume's line to the next suspend's.
func awakeWindows(spans []span) []time.Duration {
	var out []time.Duration
	var start *Record
	for _, s := range spans {
		switch {
		case s.prev.Ev == EvResume || s.prev.Ev == EvAborted:
			start = s.prev
		case s.screen || s.ext:
			start = nil
		}
		if start != nil && s.cur.Ev == EvSuspend && !s.screen {
			out = append(out, time.Duration(s.cur.Mono-start.Mono)*time.Millisecond)
			start = nil
		}
	}
	return out
}

func networkLines(p func(string, ...any), spans []span) {
	all, susp := sum(spans, "net.", nil), sum(spans, "net.", func(s span) bool { return s.suspend })
	ifs := map[string]bool{}
	for k := range all {
		if i := strings.LastIndex(k, "."); i > 0 {
			ifs[k[:i]] = true
		}
	}
	if len(ifs) == 0 {
		return
	}
	p("Network (packets; while suspended: over a suspend's span)")
	p("  in\tout\tin suspended\tout suspended\tdown over a suspend\tinterface")
	for _, name := range slices.Sorted(maps.Keys(ifs)) {
		lost, over := 0, 0
		for _, s := range spans {
			if s.suspend && s.upBefore["net."+name+".up"] == 1 {
				over++
				if s.upNow["net."+name+".up"] == 0 {
					lost++
				}
			}
		}
		p("  %d\t%d\t%d\t%d\t%d of %d\t%s", all[name+".rx"], all[name+".tx"], susp[name+".rx"], susp[name+".tx"], lost, over, name)
	}
	p("")
}

func cpuLines(p func(string, ...any), rp replay, awake time.Duration) {
	shown := false
	stat := sum(rp.spans, "stat.", nil)
	if busy := stat["busy_ms"] + stat["idle_ms"]; busy > 0 {
		shown = true
		p("CPU busy %.1f %% of the CPU time awake (%s of %s)", 100*float64(stat["busy_ms"])/float64(busy),
			dur(time.Duration(stat["busy_ms"])*time.Millisecond), dur(time.Duration(busy)*time.Millisecond))
	}
	cpu := sum(rp.spans, "cpu.", nil)
	units, apps := map[string]int64{}, map[string]int64{}
	scope := regexp.MustCompile(`^phone-apps\.slice/app-(.+)-[0-9]+\.scope$`)
	for k, v := range cpu {
		switch m := scope.FindStringSubmatch(k); {
		case m != nil:
			apps["app "+m[1]] += v
		case strings.Count(k, "/") == 1:
			units[strings.TrimPrefix(k, "system.slice/")] += v
		default:
			apps[strings.TrimPrefix(k, "system.slice/")] += v
		}
	}
	for _, t := range []struct {
		title string
		m     map[string]int64
	}{{"Services", units}, {"Apps and the services' groups", apps}} {
		if len(t.m) == 0 || t.m[top(t.m, 1)[0]] == 0 {
			continue
		}
		shown = true
		p("%s by CPU time (share of the time awake)", t.title)
		p("  CPU\tshare\tgroup")
		for _, k := range top(t.m, 12) {
			if t.m[k] == 0 {
				break
			}
			d := time.Duration(t.m[k]) * time.Millisecond
			p("  %s\t%s\t%s", dur(d), share(d, awake), k)
		}
	}
	if shown {
		p("")
	}
}

func idleLines(p func(string, ...any), rp replay, asleep, awake time.Duration) {
	idle := sum(rp.spans, "idle.", nil)
	if len(idle) == 0 || rp.cpus == 0 {
		return
	}
	states := map[string]bool{}
	for k := range idle {
		states[k[:strings.LastIndex(k, ".")]] = true
	}
	p("CPU idle states (awake: share of the CPUs' time; suspended: entries a CPU and a suspend, whose time the kernel does not count)")
	p("  awake\tsuspended\tstate")
	per := func(us int64, d time.Duration) string {
		if d <= 0 {
			return "-"
		}
		return fmt.Sprintf("%.1f %%", 100*float64(us)/float64(d.Microseconds()*rp.cpus))
	}
	suspends := sum(rp.spans, "susp.", nil)["success"]
	for _, st := range slices.Sorted(maps.Keys(states)) {
		p("  %s\t%s\t%s", per(idle[st+".us"], awake), cmp.Or(s2idleEntries(idle, rp.lastV, st, suspends), "-"), st)
	}
	p("")
}

func socLines(p func(string, ...any), rp replay, asleep, elapsed time.Duration) {
	soc := sum(rp.spans, "soc.", nil)
	names := map[string]bool{}
	for k := range soc {
		names[k[:strings.LastIndex(k, ".")]] = true
	}
	for k := range rp.lastV {
		if rest, ok := strings.CutPrefix(k, "soc."); ok {
			names[rest[:strings.LastIndex(rest, ".")]] = true
		}
	}
	if len(names) > 0 {
		p("SoC low-power modes and subsystems' sleep (qcom_stats; aosd and cxsd: the share of the time suspended)")
		p("  entered\ttime\tshare\tmode")
		for _, n := range slices.Sorted(maps.Keys(names)) {
			d := ticks(soc[n+".ticks"])
			whole := elapsed
			if n == "aosd" || n == "cxsd" || n == "ddr" {
				whole = asleep
			}
			p("  %d\t%s\t%s\t%s", soc[n+".n"], dur(d), share(d, whole), n)
		}
		p("")
	}
	pd := sum(rp.spans, "pd.", nil)
	doms := map[string]bool{}
	for k := range pd {
		doms[k[:strings.LastIndex(k, ".")]] = true
	}
	if len(doms) > 0 {
		p("Power domains' idle states (share of the whole time)")
		p("  entered\ttime\tshare\tdomain state")
		for _, k := range slices.SortedFunc(maps.Keys(doms), func(a, b string) int { return cmp.Compare(pd[b+".ms"], pd[a+".ms"]) }) {
			d := time.Duration(pd[k+".ms"]) * time.Millisecond
			p("  %d\t%s\t%s\t%s", pd[k+".n"], dur(d), share(d, elapsed), k)
		}
		p("")
	}
}
