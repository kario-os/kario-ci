package powerlog

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/hal/pm"
)

// The standby report (28-battery.md §5.1; phone-dev standby-report,
// phone-powerlog standby): where a standby night's battery went, hour by
// hour: the gauge's level and charge, the time suspended, the wakes by
// what ended them, the modem's and Wi-Fi's interrupts, the Shell's
// timers, pushd's heartbeats and pushes, each app's network wakes and the
// minutes the screen was on; then the kernel's counters since boot and
// the devices still waiting for their sync_state (Now).

// The Shell's own counters in a line, counted from its start (its line at
// a start, EvStart, counts them from zero): its timers due and its loop's
// events with the screen off (the wake audit, shell/wakes.go), the lines
// (heartbeats) and pushes on pushd's gateway connection, and each app's
// network wakes (NetKey).
const (
	ShellTimers = "sh.timers"
	ShellEvents = "sh.events"
	ShellBeats  = "sh.push.beats"
	ShellPushes = "sh.push.msgs"
	shellPrefix = "sh."
	netPrefix   = "sh.net."
)

// ShellWakeAt is the wake the Shell set for a suspend, by the system's
// clock (the lines' times) in seconds since 1970, in the suspend's line:
// a gauge, not a count. An RTC wake long after it is an alarm the kernel
// heard late (rtcWakes). Logs from before 2026-12-15 have none.
const ShellWakeAt = "sh.wake_at"

// An app's network wakes: pushes for it, data on its own connection that
// woke it, and the wakes the system made for its own connection's
// heartbeat (21-push.md §8).
const (
	NetPush = "push"
	NetData = "data"
	NetBeat = "beat"
)

// NetKey is the counter of an app's network wakes of a kind (NetPush...).
func NetKey(app, kind string) string { return netPrefix + app + "." + kind }

// What held suspends up, as the Shell counts it: each wake lock held and
// kernel wake-up source active when a suspend was called off (HeldAbort)
// or the wake-up count waited past the Shell's bound (HeldWait), from
// hal/pm's Holders. Logs from before 2026-12-17 have none.
const (
	HeldAbort  = "abort"
	HeldWait   = "wait"
	heldPrefix = "sh.held."
)

// HeldKey is the counter of a holder's suspends held up of a kind
// (HeldAbort, HeldWait): a wake lock's (lock) or a kernel wake-up
// source's. The name comes last: sources' names have dots.
func HeldKey(name string, lock bool, kind string) string {
	what := "ws."
	if lock {
		what = "lock."
	}
	return heldPrefix + kind + "." + what + name
}

// heldBy is one holder's counts in a report.
type heldBy struct {
	name          string
	lock          bool
	aborts, waits int64
}

// heldCounts are the holders' counts in d (HeldKey's), most first.
func heldCounts(d map[string]int64) []heldBy {
	by := map[string]*heldBy{}
	for k, v := range d {
		rest, ok := strings.CutPrefix(k, heldPrefix)
		kind, rest, ok2 := strings.Cut(rest, ".")
		what, name, ok3 := strings.Cut(rest, ".")
		if !ok || !ok2 || !ok3 || name == "" || v <= 0 || what != "lock" && what != "ws" {
			continue
		}
		h := by[what+"."+name]
		if h == nil {
			h = &heldBy{name: name, lock: what == "lock"}
			by[what+"."+name] = h
		}
		switch kind {
		case HeldAbort:
			h.aborts += v
		case HeldWait:
			h.waits += v
		}
	}
	out := make([]heldBy, 0, len(by))
	for _, h := range by {
		out = append(out, *h)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.aborts+a.waits != b.aborts+b.waits {
			return a.aborts+a.waits > b.aborts+b.waits
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.lock
	})
	return out
}

// label names a holder as hal/pm does, a foreign wake lock called out.
func (h heldBy) label() string {
	return pm.Holder{Name: h.name, WakeLock: h.lock, Foreign: h.lock && pm.Foreign(h.name)}.Label()
}

// Now is the counters as they are, as a full line (not logged), with the
// devices whose sync_state has not come.
func Now() Record {
	s := take("now", nil)
	s.lists[ListUnsynced] = unsynced()
	r := Record{T: s.t, Ev: "now", Mono: s.mono.Milliseconds(), Boot: s.boot.Milliseconds(), Full: true, BootID: bootID(), V: s.v, L: map[string][]string{}}
	for k, l := range s.lists {
		if len(l) > 0 {
			r.L[k] = l
		}
	}
	return r
}

// hourStats is one hour of the standby report: the time logged in it, of
// that suspended, with the screen on and in deep standby, and on battery
// the time, the time suspended, the charge and level used and the time
// the charge covers (charged: not the gauge's jumps), split by the share
// of each span in the hour; the gauge's level, current samples, wakes and
// counters' rises at the lines in it.
type hourStats struct {
	start, end             time.Time
	logged, asleep, screen time.Duration
	deep                   time.Duration
	battery, batAsleep     time.Duration
	charged                time.Duration
	uah, pct               float64
	ua                     float64
	uaN                    int
	level                  int64
	hasLevel, ext          bool
	wakes, aborted, failed int
	kinds                  map[string]int
	d                      map[string]int64
}

func (h *hourStats) addUp(o hourStats) {
	h.logged += o.logged
	h.asleep += o.asleep
	h.screen += o.screen
	h.deep += o.deep
	h.battery += o.battery
	h.batAsleep += o.batAsleep
	h.charged += o.charged
	h.uah += o.uah
	h.pct += o.pct
	h.ua += o.ua
	h.uaN += o.uaN
	h.wakes += o.wakes
	h.aborted += o.aborted
	h.failed += o.failed
	for k, v := range o.kinds {
		h.kinds[k] += v
	}
	for k, v := range o.d {
		h.d[k] += v
	}
}

func scale(d time.Duration, f float64) time.Duration { return time.Duration(float64(d) * f) }

func hourStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, t.Location())
}

// wakeKinds: the kinds of what ended a suspend (wokenBy's sources, else
// the wake interrupt), each once; "unnamed" when neither says.
func wakeKinds(s span) []string {
	var kinds []string
	for k, v := range s.d {
		if name, ok := strings.CutPrefix(k, "ws."); ok && v > 0 {
			if src, ok := strings.CutSuffix(name, ".wake"); ok {
				kinds = append(kinds, kindOr(src))
			}
		}
	}
	if len(kinds) == 0 && s.endIRQ != "" {
		kinds = append(kinds, kindOr(s.endIRQ))
	}
	if len(kinds) == 0 {
		kinds = append(kinds, "unnamed")
	}
	slices.Sort(kinds)
	return slices.Compact(kinds)
}

func kindOr(name string) string {
	if k := kind(name); k != "" {
		return k
	}
	return "other"
}

// wakeKindOrder: the kinds' columns, in this order; the first three always.
var wakeKindOrder = []string{"RTC", "modem", "Wi-Fi", "keys", "charger", "DSP", "Bluetooth", "other", "unnamed"}

// hoursOf splits the spans into the wall clock's hours from..to.
func hoursOf(rp replay, from, to time.Time) []hourStats {
	var hs []hourStats
	for t := hourStart(from); t.Before(to) || len(hs) == 0; {
		hs = append(hs, hourStats{start: t, kinds: map[string]int{}, d: map[string]int64{}})
		next := hourStart(t.Add(time.Hour + time.Minute))
		if !next.After(t) {
			next = t.Add(time.Hour)
		}
		t = next
	}
	for i := range hs {
		hs[i].end = to
		if i+1 < len(hs) {
			hs[i].end = hs[i+1].start
		}
	}
	at := func(t time.Time) int {
		i := sort.Search(len(hs), func(i int) bool { return hs[i].start.After(t) }) - 1
		return max(0, min(i, len(hs)-1))
	}
	for _, s := range rp.spans {
		// The hour gets the span's share from f0 to f1 of its length:
		// each duration's piece is its scale at f1 less its scale at f0, so
		// the pieces of one span add up to the span to the nanosecond (a
		// piece scaled on its own truncates, and the totals are the sums).
		add := func(h *hourStats, f0, f1 float64) {
			part := func(d time.Duration) time.Duration { return scale(d, f1) - scale(d, f0) }
			h.logged += part(s.total())
			h.asleep += part(s.asleep)
			if s.screen {
				h.screen += part(s.total())
			}
			if s.prev.Standby == deepStandby {
				h.deep += part(s.total())
			}
			if s.ext {
				h.ext = true
				return
			}
			h.battery += part(s.total())
			h.batAsleep += part(s.asleep)
			if s.hasUAh {
				h.uah += (f1 - f0) * float64(s.uah)
				h.charged += part(s.total())
			}
			if s.hasPct {
				h.pct += (f1 - f0) * float64(s.pct)
			}
		}
		t0, t1 := s.prev.T, s.cur.T
		end := &hs[at(t1)]
		if !t1.After(t0) {
			add(end, 0, 1)
		} else {
			share := func(t time.Time) float64 { return float64(t.Sub(t0)) / float64(t1.Sub(t0)) }
			for i := at(t0); i <= at(t1); i++ {
				lo, hi := t0, t1
				if hs[i].start.After(lo) {
					lo = hs[i].start
				}
				if hs[i].end.Before(hi) {
					hi = hs[i].end
				}
				if hi.After(lo) {
					add(&hs[i], share(lo), share(hi))
				}
			}
		}
		for k, v := range s.d {
			end.d[k] += v
		}
		if v, ok := s.upNow["bat.pct"]; ok {
			end.level, end.hasLevel = v, true
		}
		if v, ok := s.upNow["bat.ua"]; ok && !s.ext {
			end.ua += float64(max(v, -v))
			end.uaN++
		}
		if s.suspend {
			switch s.end {
			case EvResume:
				end.wakes++
				for _, k := range wakeKinds(s) {
					end.kinds[k]++
				}
			case EvAborted:
				end.aborted++
			case EvFailed:
				end.failed++
			}
		}
	}
	return hs
}

// Standby writes the standby report of the records from..to, and the
// kernel's counters since boot from now (nil: none).
func Standby(w io.Writer, recs []Record, from, to time.Time, now *Record) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	p := func(format string, a ...any) { fmt.Fprintf(tw, format+"\n", a...) }
	p("Standby report: %s to %s (%.1f h)", from.Format("2006-01-02 15:04"), to.Format("2006-01-02 15:04"), to.Sub(from).Hours())
	rp := replayOf(recs, from, to)
	if rp.first == nil || len(rp.spans) == 0 {
		p("No power log lines in this time (two lines of one boot at least): the Shell writes them on a phone that sleeps (28-battery.md §5.1)")
	} else {
		standbyLog(p, rp, hoursOf(rp, from, to))
	}
	if now != nil {
		p("")
		sinceBoot(p, *now)
	}
	return tw.Flush()
}

func standbyLog(p func(string, ...any), rp replay, hs []hourStats) {
	tot := hourStats{kinds: map[string]int{}, d: map[string]int64{}}
	charge := false
	for _, s := range rp.spans {
		charge = charge || (s.hasUAh || s.jump != 0) && !s.ext
	}
	for _, h := range hs {
		tot.addUp(h)
	}
	// mA on battery: from charge_now where the gauge gives it, over the
	// time it covers (gaugeMin at least), else the mean of current_now,
	// read at the lines (the phone awake).
	ma := func(h hourStats) (float64, bool) {
		switch {
		case h.battery <= 0:
			return 0, false
		case charge:
			if h.charged < gaugeMin {
				return 0, false
			}
			return h.uah / 1000 / h.charged.Hours(), true
		case h.uaN > 0:
			return h.ua / float64(h.uaN) / 1000, true
		}
		return 0, false
	}
	perHour := func(n int64) string {
		if tot.logged <= 0 {
			return "-"
		}
		return fmt.Sprintf("%.1f", float64(n)/tot.logged.Hours())
	}
	source := "charge_now"
	if !charge {
		source = "current_now, read awake"
	}

	p("Logged %s, %s of it on battery; the screen on %s", dur(tot.logged), dur(tot.battery), dur(tot.screen))
	p("Suspended %s (%s of the time logged): %d wakes, %d suspends called off by a wake-up event, %d failed; suspend_stats: %d suspends, %d failed",
		dur(tot.asleep), share(tot.asleep, tot.logged), tot.wakes, tot.aborted, tot.failed, tot.d["susp.success"], tot.d["susp.fail"])
	suspends := tot.d["susp.success"]
	if _, ok := rp.lastV["susp.success"]; !ok {
		suspends = int64(tot.wakes)
	}
	if line := s2idleLine(strip(tot.d, "idle."), rp.lastV, suspends); line != "" {
		p("  s2idle\t%s", line)
	}
	if line := socLine(strip(tot.d, "soc."), rp.lastV, tot.asleep, tot.logged); line != "" {
		p("  SoC\t%s", line)
	}
	if tot.wakes > 0 {
		var parts []string
		for _, k := range wakeKindOrder {
			if n := tot.kinds[k]; n > 0 {
				parts = append(parts, fmt.Sprintf("%s %s", k, perHour(int64(n))))
			}
		}
		p("Wakes: %s an hour (%s)", perHour(int64(tot.wakes)), strings.Join(parts, ", "))
	}
	switch n, late, worst := rtcWakes(rp.spans); {
	case n > 0 && late == 0:
		when := dur(worst) + " after it"
		if worst < 0 {
			when = dur(-worst) + " before it"
		}
		p("  RTC\t%d of these wakes at the time the Shell set, the latest %s", n, when)
	case n > 0:
		p("  RTC\t%d of %d of these wakes %s or more after the time the Shell set (the latest %s): alarms ring late. "+
			"On the 6T: a kernel whose SoC reaches AOSS sleep or CX collapse while the PMIC's interrupt is not wired through the PDC (39-oneplus-6t.md §16.16); "+
			"the QCM6490's device tree wires it through the PDC (28-battery.md §13.2)",
			late, n, dur(rtcLate), dur(worst))
	}
	if tot.battery > 0 {
		used := tot.pct
		line := fmt.Sprintf("%d %% to %d %%: %.1f %% used", rp.firstV["bat.pct"], rp.lastV["bat.pct"], used)
		if tot.battery >= time.Minute {
			line += fmt.Sprintf(", %.2f %% an hour, %.0f %% a day at this rate", used/tot.battery.Hours(), 24*used/tot.battery.Hours())
		}
		p("On battery")
		p("  level\t%s", line)
		if m, ok := ma(tot); ok {
			full := ""
			if rp.full > 0 {
				full = fmt.Sprintf("; full charge %d mAh", rp.full/1000)
			}
			p("  charge\t%.0f mAh used, %.1f mA on average (%s)%s", m*tot.battery.Hours(), m, source, full)
		} else if charge {
			p("  charge\ttoo short to measure (%s on battery)", dur(tot.battery))
		}
		if line := jumpLine(rp.spans); line != "" {
			p("  left out\t%s", line)
		}
		p("  suspended\t%s (%s of the time on battery)", dur(tot.batAsleep), share(tot.batAsleep, tot.battery))
		if line := byState(rp.spans); line != "" {
			p("  by state\t%s", line)
		}
	} else {
		p("On battery: never (on external power all the time)")
	}
	p("")
	socTable(p, rp, strip(tot.d, "soc."), tot.asleep, tot.logged)
	lastSuspend(p, rp)

	// Logs from before 2026-12-07 say no standby phase: no column for it.
	phases := slices.ContainsFunc(rp.spans, func(s span) bool { return s.prev.Standby != "" })
	deepCol := func(h hourStats) string {
		if !phases {
			return ""
		}
		return fmt.Sprintf("\t%.0f", h.deep.Minutes())
	}
	p("Hour by hour: battery and time (mA from %s, on battery; suspended: share of the time logged)", source)
	p("  hour\tlogged (min)\tpower\tlevel\tused %%\tmAh\tmA\tsuspended\tscreen on (min)%s", map[bool]string{true: "\tdeep standby (min)"}[phases])
	for _, h := range hs {
		power := "-"
		switch {
		case h.ext && h.battery > 0:
			power = "both"
		case h.ext:
			power = "external"
		case h.logged > 0:
			power = "battery"
		}
		level, used, mah, mA := "-", "-", "-", "-"
		if h.hasLevel {
			level = fmt.Sprintf("%d %%", h.level)
		}
		if h.battery > 0 {
			used = fmt.Sprintf("%.1f", h.pct)
			if m, ok := ma(h); ok {
				mah, mA = fmt.Sprintf("%.0f", m*h.battery.Hours()), fmt.Sprintf("%.1f", m)
			}
		}
		p("  %s\t%.0f\t%s\t%s\t%s\t%s\t%s\t%s\t%.1f%s", h.start.Format("15:04"), h.logged.Minutes(), power, level, used, mah, mA, share(h.asleep, h.logged), h.screen.Minutes(), deepCol(h))
	}
	p("")

	kinds := slices.Clone(wakeKindOrder[:3])
	for _, k := range wakeKindOrder[3:] {
		if tot.kinds[k] > 0 {
			kinds = append(kinds, k)
		}
	}
	irqs := func(d map[string]int64, k string) (int64, map[string]int64) {
		by := map[string]int64{}
		var n int64
		for label, v := range strip(d, "irq.") {
			if kind(label) == k && v > 0 {
				by[label] += v
				n += v
			}
		}
		return n, by
	}
	netSum := func(d map[string]int64) int64 {
		var n int64
		for k, v := range d {
			if strings.HasPrefix(k, netPrefix) {
				n += v
			}
		}
		return n
	}
	p("Hour by hour: wake-ups (wakes: suspends a wake-up ended, under each kind of what ended it; called off: by a wake-up event; the rest counted over the hour)")
	p("  hour\twakes\tcalled off\t%s\tmodem irqs\tWi-Fi irqs\tShell timers\tpush beats\tpushes\tapp net wakes", strings.Join(kinds, "\t"))
	for _, h := range hs {
		row := []string{h.start.Format("15:04"), fmt.Sprint(h.wakes), fmt.Sprint(h.aborted)}
		for _, k := range kinds {
			row = append(row, fmt.Sprint(h.kinds[k]))
		}
		modem, _ := irqs(h.d, "modem")
		wifi, _ := irqs(h.d, "Wi-Fi")
		row = append(row, fmt.Sprint(modem), fmt.Sprint(wifi), fmt.Sprint(h.d[ShellTimers]), fmt.Sprint(h.d[ShellBeats]), fmt.Sprint(h.d[ShellPushes]), fmt.Sprint(netSum(h.d)))
		p("  %s", strings.Join(row, "\t"))
	}
	p("")

	ws := strip(tot.d, "ws.")
	if names := sources(ws); len(names) > 0 {
		p("Kernel wake-up sources (wakeups: ended or called off a suspend; per hour: of the time logged)")
		p("  wakeups\tper hour\tevents\tactive\tkind\tsource")
		for _, name := range names[:min(len(names), 15)] {
			p("  %d\t%s\t%d\t%s\t%s\t%s", ws[name+".wake"], perHour(ws[name+".wake"]), ws[name+".ev"], dur(time.Duration(ws[name+".ms"])*time.Millisecond), kind(name), name)
		}
		p("")
	}

	if held := heldCounts(tot.d); len(held) > 0 {
		p("What held suspends up (called off: suspends called off while it was held or active; count waits: the Shell's waits for the wake-up count past its bound; foreign: a wake lock Kario's programs do not take, a vendor daemon's)")
		p("  called off\tcount waits\tper hour\tkind\tholder")
		for _, h := range held[:min(len(held), 15)] {
			p("  %d\t%d\t%s\t%s\t%s", h.aborts, h.waits, perHour(h.aborts+h.waits), cmp.Or(kind(h.name), "-"), h.label())
		}
		p("")
	}

	p("Other wake-ups (per hour: of the time logged)")
	p("  count\tper hour\twhat")
	p("  %d\t%s\tthe Shell's timers due with the screen off (its wake audit)", tot.d[ShellTimers], perHour(tot.d[ShellTimers]))
	p("  %d\t%s\tthe Shell's loop events with the screen off", tot.d[ShellEvents], perHour(tot.d[ShellEvents]))
	p("  %d\t%s\tpush heartbeats (lines on pushd's gateway connection)", tot.d[ShellBeats], perHour(tot.d[ShellBeats]))
	p("  %d\t%s\tpushes", tot.d[ShellPushes], perHour(tot.d[ShellPushes]))
	for _, k := range []string{"modem", "Wi-Fi"} {
		n, by := irqs(tot.d, k)
		var top3 []string
		for _, label := range top(by, 3) {
			top3 = append(top3, fmt.Sprintf("%s: %d", label, by[label]))
		}
		what := k + " interrupts"
		if len(top3) > 0 {
			what += " (" + strings.Join(top3, ", ") + ")"
		}
		p("  %d\t%s\t%s", n, perHour(n), what)
	}
	p("")

	type appWakes struct{ push, data, beat int64 }
	apps := map[string]*appWakes{}
	for k, v := range tot.d {
		rest, ok := strings.CutPrefix(k, netPrefix)
		i := strings.LastIndex(rest, ".")
		if !ok || i <= 0 || v <= 0 {
			continue
		}
		a := apps[rest[:i]]
		if a == nil {
			a = &appWakes{}
			apps[rest[:i]] = a
		}
		switch rest[i+1:] {
		case NetPush:
			a.push += v
		case NetData:
			a.data += v
		case NetBeat:
			a.beat += v
		}
	}
	if len(apps) == 0 {
		p("Network wakes by app: none")
		return
	}
	total := map[string]int64{}
	for id, a := range apps {
		total[id] = a.push + a.data + a.beat
	}
	p("Network wakes by app (pushes for it; data on its own connection that woke it; the system's wakes for its own heartbeat)")
	p("  pushes\tdata\theartbeats\tper hour\tapp")
	for _, id := range top(total, 0) {
		a := apps[id]
		p("  %d\t%d\t%d\t%s\t%s", a.push, a.data, a.beat, perHour(total[id]), id)
	}
}

// byState is the mean current on battery suspended, awake with the screen
// off and with it on (from charge_now over the time it covers, Report's
// states: a suspend's span is suspended; a state charge_now covers less
// than gaugeMin of is too short), "" without charge_now: what the phone
// draws suspended is its floor, which the wakes do not explain.
func byState(spans []span) string {
	names := []string{"suspended", "awake, screen off", "screen on"}
	var t, all [3]time.Duration
	var uah [3]int64
	for _, s := range spans {
		if s.ext || !s.hasUAh && s.jump == 0 {
			continue
		}
		i := slices.Index(names, s.state())
		all[i] += s.total()
		if s.hasUAh {
			t[i] += s.total()
			uah[i] += s.uah
		}
	}
	var parts []string
	for i, name := range names {
		switch {
		case t[i] >= gaugeMin:
			parts = append(parts, fmt.Sprintf("%s %.1f mA (%.0f mAh in %s)", name, float64(uah[i])/1000/t[i].Hours(), float64(uah[i])/1000, dur(t[i])))
		case all[i] > 0:
			parts = append(parts, fmt.Sprintf("%s too short to measure (%s)", name, dur(t[i])))
		}
	}
	return strings.Join(parts, "; ")
}

// socTable: qcom_stats' entries at the first and the last line of the
// hours, how often each was entered and how long in between; then whether
// the SoC reached its sleep modes at all in the suspends and which
// subsystems never slept, whose votes keep the SoC's rails and crystal on
// (39-oneplus-6t.md §16.16).
func socTable(p func(string, ...any), rp replay, soc map[string]int64, asleep, logged time.Duration) {
	names := socNames(soc, rp.lastV)
	if len(names) == 0 {
		return
	}
	p("SoC sleep (qcom_stats) at the first and the last line of these hours (aosd, cxsd, ddr: share of the time suspended; the subsystems: of the time logged)")
	p("  mode\tfirst\tlast\tentered\ttime\tshare")
	modes, reached := 0, 0
	var awake []string
	for _, n := range names {
		d := ticks(soc[n+".ticks"])
		whole := logged
		if socMode(n) {
			whole = asleep
		}
		first, last := "-", "-"
		if v, ok := rp.firstV["soc."+n+".n"]; ok {
			first = fmt.Sprint(v)
		}
		if v, ok := rp.lastV["soc."+n+".n"]; ok {
			last = fmt.Sprint(v)
		}
		p("  %s\t%s\t%s\t%d\t%s\t%s", n, first, last, soc[n+".n"], dur(d), share(d, whole))
		switch {
		case socMode(n) && n != "ddr":
			modes++
			if soc[n+".n"] > 0 || d > 0 {
				reached++
			}
		case !socMode(n) && soc[n+".n"] == 0 && d == 0:
			awake = append(awake, n)
		}
	}
	if modes > 0 && reached == 0 && asleep > 0 {
		p("The SoC reached neither AOSS sleep (aosd) nor CX collapse (cxsd) in these suspends: what the phone drew suspended is the SoC's floor, not the wakes'")
	}
	if len(awake) > 0 && logged > 0 {
		p("Never asleep in these hours (their votes keep the SoC's rails and crystal on): %s", strings.Join(awake, ", "))
	}
	p("")
}

// lastSuspend: what was on at the last suspend's line, read with the
// screen off just before the devices suspend (those that suspend let go
// of theirs then; what stays held is among these).
func lastSuspend(p func(string, ...any), rp replay) {
	xo, leak, lpass := xoLine(rp), xoLeakLine(rp), lpassLine(rp)
	if len(rp.regs) == 0 && len(rp.devs) == 0 && xo == "" && leak == "" && lpass == "" {
		return
	}
	p("At the last suspend (read just before the devices suspend)")
	if len(rp.regs) > 0 {
		p("  regulators on (%d)\t%s", len(rp.regs), strings.Join(rp.regs, " "))
	}
	if len(rp.devs) > 0 {
		p("  runtime-active (%d)\t%s", len(rp.devs), strings.Join(rp.devs, " "))
	}
	if xo != "" {
		p("  %s", xo)
	}
	if leak != "" {
		p("%s", leak)
	}
	if lpass != "" {
		p("  %s", lpass)
	}
	p("")
}

// rtcLate: an RTC wake this long after the wake the Shell set is late
// (report 018: 0.6 to 2.5 s after it, the time to resume and log).
const rtcLate = time.Minute

// rtcWakes: of the suspends the RTC ended whose line has the wake the
// Shell set (ShellWakeAt), how many, how many rtcLate or more after it,
// and the latest's delay. A wake set before its line is one an older
// Shell's line kept: not counted.
func rtcWakes(spans []span) (n, late int, worst time.Duration) {
	for _, s := range spans {
		at, ok := s.upBefore[ShellWakeAt]
		if !s.suspend || s.end != EvResume || !ok || !slices.Contains(wakeKinds(s), "RTC") {
			continue
		}
		set := time.Unix(at, 0)
		if set.Before(s.prev.T.Add(-time.Minute)) {
			continue
		}
		d := s.cur.T.Sub(set)
		if n == 0 || d > worst {
			worst = d
		}
		n++
		if d >= rtcLate {
			late++
		}
	}
	return n, late, worst
}

// strip is v's keys with prefix, without it.
func strip(v map[string]int64, prefix string) map[string]int64 {
	out := map[string]int64{}
	for k, n := range v {
		if rest, ok := strings.CutPrefix(k, prefix); ok {
			out[rest] = n
		}
	}
	return out
}

// sources are the wake-up sources in ws (<name>.wake, .ev, .ms) that woke
// the phone or reported events, by wakeups, then events.
func sources(ws map[string]int64) []string {
	var out []string
	for k := range ws {
		if name, ok := strings.CutSuffix(k, ".ev"); ok && (ws[k] > 0 || ws[name+".wake"] > 0) {
			out = append(out, name)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if ws[a+".wake"] != ws[b+".wake"] {
			return ws[a+".wake"] > ws[b+".wake"]
		}
		if ws[a+".ev"] != ws[b+".ev"] {
			return ws[a+".ev"] > ws[b+".ev"]
		}
		return a < b
	})
	return out
}

// s2idleEntries is how often a CPU entered idle state st while suspended
// to idle, a CPU and a suspend (idle's <st>.s2n over the gauge <st>.cpus,
// the CPUs that have it), "" without the counts. Once a suspend is 1;
// more is a CPU woken inside a suspend by an interrupt that did not wake
// the phone. The time is not counted: s2idle/time runs on sched_clock,
// which the kernel stops while every CPU is suspended to idle.
func s2idleEntries(idle, gauges map[string]int64, st string, suspends int64) string {
	n, ok := idle[st+".s2n"]
	if !ok || suspends <= 0 {
		return ""
	}
	if cpus := gauges["idle."+st+".cpus"]; cpus > 0 {
		return fmt.Sprintf("%.2f", float64(n)/float64(cpus*suspends))
	}
	return fmt.Sprintf("%d in %d", n, suspends)
}

// s2idleLine: each CPU idle state's entries while suspended to idle (a CPU
// and a suspend: s2idleEntries), "" without any.
func s2idleLine(idle, gauges map[string]int64, suspends int64) string {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(idle)) {
		if st, ok := strings.CutSuffix(k, ".s2n"); ok {
			if e := s2idleEntries(idle, gauges, st, suspends); e != "" {
				parts = append(parts, st+" "+e)
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "entries of each idle state a CPU and a suspend (1: once each suspend; more: a CPU woke inside one; " +
		"the kernel does not count its time): " + strings.Join(parts, ", ")
}

// socNames are qcom_stats' entries in the counters' deltas soc or in a
// line's values (an entry that never moved has no delta).
func socNames(soc, values map[string]int64) []string {
	names := map[string]bool{}
	for k := range soc {
		if i := strings.LastIndex(k, "."); i > 0 {
			names[k[:i]] = true
		}
	}
	for k := range values {
		if rest, ok := strings.CutPrefix(k, "soc."); ok {
			if i := strings.LastIndex(rest, "."); i > 0 {
				names[rest[:i]] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(names))
}

// socMode: aosd, cxsd and ddr are the SoC's sleep modes, counted against
// the time suspended; the rest are subsystems, against the whole time.
func socMode(name string) bool { return name == "aosd" || name == "cxsd" || name == "ddr" }

// socLine: qcom_stats' SoC sleep modes (aosd, cxsd, ddr) as a share of
// the time suspended, the subsystems' sleep as one of the whole time, the
// entries in values that never moved at 0 %; "" without any.
func socLine(soc, values map[string]int64, asleep, whole time.Duration) string {
	var sleep, subs []string
	for _, n := range socNames(soc, values) {
		if socMode(n) {
			sleep = append(sleep, n+" "+share(ticks(soc[n+".ticks"]), asleep))
		} else {
			subs = append(subs, n+" "+share(ticks(soc[n+".ticks"]), whole))
		}
	}
	var parts []string
	if len(sleep) > 0 {
		parts = append(parts, "sleep modes' share of the time suspended: "+strings.Join(sleep, ", "))
	}
	if len(subs) > 0 {
		parts = append(parts, "subsystems asleep: "+strings.Join(subs, ", "))
	}
	return strings.Join(parts, "; ")
}

func long(d time.Duration) string {
	if d >= 48*time.Hour {
		return fmt.Sprintf("%.1f days", d.Hours()/24)
	}
	return dur(d)
}

// sinceBoot: the kernel's counters in now, which count from the boot.
func sinceBoot(p func(string, ...any), now Record) {
	v := now.V
	up := time.Duration(now.Boot) * time.Millisecond
	asleep := time.Duration(now.Boot-now.Mono) * time.Millisecond
	p("Since boot (the kernel's counters at %s): up %s, suspended %s (%s)", now.T.Format("2006-01-02 15:04:05"), long(up), long(asleep), share(asleep, up))
	if _, ok := v["susp.success"]; ok {
		line := fmt.Sprintf("%d suspends, %d failed", v["susp.success"], v["susp.fail"])
		if f := now.L[ListFail]; len(f) > 0 {
			line += "; last failure: " + strings.Join(f, ", ")
		}
		p("  suspend_stats\t%s", line)
	}
	if pct, ok := v["bat.pct"]; ok {
		parts := []string{fmt.Sprintf("%d %%", pct)}
		if n, ok := v["bat.uv"]; ok {
			parts = append(parts, fmt.Sprintf("%.3f V", float64(n)/1e6))
		}
		if n, ok := v["bat.ua"]; ok {
			parts = append(parts, fmt.Sprintf("current_now %.1f mA", float64(n)/1000))
		}
		if n, ok := v["bat.uah"]; ok {
			parts = append(parts, fmt.Sprintf("charge_now %d mAh%s", n/1000, fullOf(v["bat.full_uah"])))
		}
		if n, ok := v["bat.temp"]; ok {
			parts = append(parts, fmt.Sprintf("%.1f C", float64(n)/10))
		}
		parts = append(parts, map[bool]string{false: "on battery", true: "on external power"}[v["bat.ext"] == 1])
		p("  battery\t%s", strings.Join(parts, ", "))
	}
	if line := s2idleLine(strip(v, "idle."), v, v["susp.success"]); line != "" {
		p("  s2idle\t%s", line)
	}
	if line := socLine(strip(v, "soc."), v, asleep, up); line != "" {
		p("  SoC\t%s", line)
	}
	active := "none"
	if l := now.L[ListActive]; len(l) > 0 {
		active = strings.Join(l, ", ")
	}
	p("  active now\t%s", active)
	if l := now.L[ListUnsynced]; len(l) > 0 {
		p("  sync_state\t%d devices still wait for theirs (state_synced 0): %s", len(l), strings.Join(l, " "))
		if slices.ContainsFunc(l, holdsSleepVotes) {
			p("An interconnect or the RPMh power domains among them hold the boot's highest votes in every suspend: the SoC reaches neither AOSS sleep nor CX collapse (28-battery.md §13.2)")
		}
	}
	ws := strip(v, "ws.")
	if names := sources(ws); len(names) > 0 {
		p("Wake-up sources since boot (per hour: of the time up)")
		p("  wakeups\tper hour\tevents\tactive\tkind\tsource")
		for _, name := range names[:min(len(names), 15)] {
			per := "-"
			if up > 0 {
				per = fmt.Sprintf("%.1f", float64(ws[name+".wake"])/up.Hours())
			}
			p("  %d\t%s\t%d\t%s\t%s\t%s", ws[name+".wake"], per, ws[name+".ev"], dur(time.Duration(ws[name+".ms"])*time.Millisecond), kind(name), name)
		}
	}
}

// RawFile is a file of the standby report's pack.
type RawFile struct {
	Name string
	Body []byte
}

// rawMax: a raw file longer than this goes in by its beginning.
const rawMax = 1 << 20

// RawFiles are the kernel's files the counters come from, and the ones
// that say what holds the SoC up suspended (39-oneplus-6t.md §16.16), as
// they are now: whole where the kernel writes a table (/proc/interrupts,
// the command line, debugfs' wakeup_sources, suspend_stats,
// pm_genpd_summary, regulator_summary, interconnect_summary,
// devices_deferred and cmd-db), and the attribute directories as grep -H
// would print them (the wake-up sources, /sys/power and its
// suspend_stats, the power supplies' uevent, the CPU idle states with
// their s2idle counts, qcom_stats, the power domains' idle states, the
// regulators, the remote processors, each interrupt's handlers and wake
// setting, the crystal's clocks (XOClocks), the audio block's clocks
// (lpassVotes), the sound cards' streams, the radios' rfkill switches,
// ASoC's bias levels (the card's and each component's: off unless a
// sound path holds them), and under
// /sys/devices each device's runtime PM status but "unsupported" and
// each state_synced). clk_summary comes last: reading it resumes
// every clock controller. /sys/power/wakeup_count is left out: reading it
// waits while a wake-up event is being handled.
func RawFiles() []RawFile {
	var out []RawFile
	add := func(name string, body []byte) {
		if len(body) > rawMax {
			body = append(body[:rawMax:rawMax], "\n(cut at 1 MB)\n"...)
		}
		out = append(out, RawFile{name, body})
	}
	whole := func(name, path string) {
		if raw, err := hal.ReadAttr(path); err == nil {
			add(name, raw)
		}
	}
	whole("interrupts", filepath.Join(ProcRoot, "interrupts"))
	whole("cmdline", filepath.Join(ProcRoot, "cmdline"))
	for _, f := range []struct{ name, path string }{
		{"wakeup_sources", "wakeup_sources"},
		{"suspend_stats", "suspend_stats"},
		{"pm_genpd_summary", "pm_genpd/pm_genpd_summary"},
		{"regulator_summary", "regulator/regulator_summary"},
		{"interconnect_summary", "interconnect/interconnect_summary"},
		{"devices_deferred", "devices_deferred"},
		{"cmd-db", "cmd-db"},
	} {
		whole(f.name, sys("kernel", "debug", filepath.FromSlash(f.path)))
	}
	for _, g := range []struct {
		name, root, as string
		pats           []string
	}{
		{"wakeup.txt", hal.SysRoot, "/sys", []string{"class/wakeup/wakeup*/*"}},
		{"power.txt", hal.SysRoot, "/sys", []string{"power/state", "power/mem_sleep", "power/pm_wakeup_irq", "power/wake_lock", "power/suspend_stats/*"}},
		{"power_supply.txt", hal.SysRoot, "/sys", []string{"class/power_supply/*/uevent"}},
		{"cpuidle.txt", hal.SysRoot, "/sys", []string{"devices/system/cpu/cpu[0-9]*/cpuidle/state*/*", "devices/system/cpu/cpu[0-9]*/cpuidle/state*/s2idle/*"}},
		{"qcom_stats.txt", hal.SysRoot, "/sys", []string{"kernel/debug/qcom_stats/*"}},
		{"pm_genpd.txt", hal.SysRoot, "/sys", []string{"kernel/debug/pm_genpd/*/idle_states"}},
		{"regulators.txt", hal.SysRoot, "/sys", []string{"class/regulator/regulator.*/*"}},
		{"remoteproc.txt", hal.SysRoot, "/sys", []string{"class/remoteproc/remoteproc*/name", "class/remoteproc/remoteproc*/state", "class/remoteproc/remoteproc*/firmware"}},
		{"irq_wakeup.txt", hal.SysRoot, "/sys", []string{"kernel/irq/*/actions", "kernel/irq/*/wakeup"}},
		{"xo_clocks.txt", hal.SysRoot, "/sys", xoClockFiles()},
		{"lpass_clocks.txt", hal.SysRoot, "/sys", lpassClockFiles},
		{"asound.txt", ProcRoot, "/proc", []string{"asound/cards", "asound/card*/pcm*/sub*/status"}},
		{"rfkill.txt", hal.SysRoot, "/sys", []string{"class/rfkill/rfkill*/*"}},
		{"asoc.txt", hal.SysRoot, "/sys", []string{"kernel/debug/asoc/components", "kernel/debug/asoc/*/dapm/bias_level", "kernel/debug/asoc/*/*/dapm/bias_level"}},
	} {
		var buf bytes.Buffer
		for _, pat := range g.pats {
			paths, _ := filepath.Glob(filepath.Join(g.root, pat))
			for _, p := range paths {
				grepH(&buf, g.root, g.as, p)
			}
		}
		if buf.Len() > 0 {
			add(g.name, buf.Bytes())
		}
	}
	var rpm, synced bytes.Buffer
	filepath.WalkDir(sys("devices"), func(p string, d os.DirEntry, err error) error {
		switch {
		case err != nil || d.IsDir():
		case d.Name() == "runtime_status" && filepath.Base(filepath.Dir(p)) == "power":
			if attr(p) != "unsupported" {
				grepH(&rpm, hal.SysRoot, "/sys", p)
			}
		case d.Name() == "state_synced":
			grepH(&synced, hal.SysRoot, "/sys", p)
		}
		return nil
	})
	for _, f := range []struct {
		name string
		buf  *bytes.Buffer
	}{{"runtime_pm.txt", &rpm}, {"state_synced.txt", &synced}} {
		if f.buf.Len() > 0 {
			add(f.name, f.buf.Bytes())
		}
	}
	whole("clk_summary", sys("kernel", "debug", "clk", "clk_summary"))
	return out
}

// grepH writes the regular file p (under root, named as under as) as
// grep -H prints it; not what is not a file (a link).
func grepH(buf *bytes.Buffer, root, as, p string) {
	if st, err := os.Lstat(p); err != nil || !st.Mode().IsRegular() {
		return
	}
	rel, _ := filepath.Rel(root, p)
	name := as + "/" + filepath.ToSlash(rel)
	raw, err := hal.ReadAttr(p)
	if err != nil {
		fmt.Fprintf(buf, "%s: (%v)\n", name, err)
		return
	}
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		fmt.Fprintf(buf, "%s:%s\n", name, line)
	}
}
