package powerlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

// Battery is an SKU's battery as its sku.json names it (tools/sku.py's
// [battery], 28-battery.md §13.1): the cell's capacity and the days the
// phone is made to last on it with only standby and in light use (0: no
// target).
type Battery struct {
	CapacityMAh int `json:"capacity_mah"`
	StandbyDays int `json:"standby_target_days,omitempty"`
	UseDays     int `json:"use_target_days,omitempty"`
}

// The budget's assumptions (28-battery.md §13.1, estimates): the share of
// the capacity counted on (the rest is for ageing, the cold and the
// gauge's error) and the mAh a day of light use takes (the screen on 30
// minutes, 10 minutes of calls, 30 messages or pushes). tools/sku.py
// checks a target against the same numbers.
const (
	UsableShare = 0.9
	LightUseMAh = 155
)

// A standby night's targets of 28-battery.md §13.4, the same on every
// phone: the share of the time with the screen off spent suspended, the
// wakes an hour (in light standby, today's, and in deep standby), the
// time awake per wake, and the modem's wakes an hour besides the push
// heartbeats.
const (
	budgetAsleep       = 0.99
	budgetWakesLight   = 8
	budgetWakesDeep    = 4
	budgetAwakePerWake = 12 * time.Second
	budgetModemExtra   = 1
)

// SKUFile is the phone's sku.json.
const SKUFile = "/usr/share/phone/sku.json"

// LoadBattery is the SKU's id and battery as a sku.json names them; no
// battery when it names none or there is no such file (a computer
// reading a log copied off a phone).
func LoadBattery(path string) (string, *Battery, error) {
	body, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	var s struct {
		ID      string   `json:"id"`
		Battery *Battery `json:"battery"`
	}
	if err := json.Unmarshal(body, &s); err != nil {
		return "", nil, fmt.Errorf("%s: %v", path, err)
	}
	if s.Battery != nil && s.Battery.CapacityMAh <= 0 {
		return "", nil, fmt.Errorf("%s: a battery without capacity_mah", path)
	}
	return s.ID, s.Battery, nil
}

// standbyMA is the mean current the targets leave for standby (the
// smaller where both are set; light use's days take LightUseMAh a day out
// first) and the target it comes from; false without a target.
func (b Battery) standbyMA() (float64, string, bool) {
	ma, why := 0.0, ""
	if b.UseDays > 0 {
		ma, why = (UsableShare*float64(b.CapacityMAh)/float64(b.UseDays)-LightUseMAh)/24, fmt.Sprintf("light use %d days", b.UseDays)
	}
	if b.StandbyDays > 0 {
		if m := UsableShare * float64(b.CapacityMAh) / float64(24*b.StandbyDays); why == "" || m < ma {
			ma, why = m, fmt.Sprintf("standby %d days", b.StandbyDays)
		}
	}
	return ma, why, why != ""
}

// daysAt is how many days the battery lasts at a standby current of ma,
// with only standby and with a day's light use on top.
func (b Battery) daysAt(ma float64) (standby, use float64) {
	usable := UsableShare * float64(b.CapacityMAh)
	return usable / (24 * ma), usable / (24*ma + LightUseMAh)
}

// deepStandby is the Shell's deep standby in a line's Standby.
const deepStandby = "deep"

// standbyTime is what the spans on battery with the screen off add up
// to: the time, of it suspended, the charge used (from charge_now, the
// time it covers and the gauge's jumps it leaves out), the level's fall,
// the wakes (those the modem ended among them) and the push heartbeats;
// phases: a line says the standby phase, and deep and deepWakes the time
// and the wakes of the spans in deep standby.
type standbyTime struct {
	logged, asleep, charged time.Duration
	uah, pct                int64
	jumps                   []span
	wakes, modem            int
	beats                   int64
	phases                  bool
	deep                    time.Duration
	deepWakes               int
}

// standbyOf adds up the spans on battery with the screen off, each in the
// phase of the line it starts at: a suspend's, whose wake it counts, or
// the wake's, which has the suspend's phase (28-battery.md §5.1).
func standbyOf(rp replay) standbyTime {
	var m standbyTime
	for _, s := range rp.spans {
		if s.ext || s.screen {
			continue
		}
		deep := s.prev.Standby == deepStandby
		m.phases = m.phases || s.prev.Standby != ""
		m.logged += s.total()
		m.asleep += s.asleep
		if deep {
			m.deep += s.total()
		}
		if s.hasUAh {
			m.uah += s.uah
			m.charged += s.total()
		}
		if s.jump != 0 {
			m.jumps = append(m.jumps, s)
		}
		if s.hasPct {
			m.pct += s.pct
		}
		if s.end == EvResume {
			m.wakes++
			if deep {
				m.deepWakes++
			}
			for _, k := range wakeKinds(s) {
				if k == "modem" {
					m.modem++
				}
			}
		}
		m.beats += s.d[ShellBeats]
	}
	return m
}

// Measured is the budget's measurement of the records' time on battery
// with the screen off (28-battery.md §13.4): Budget's text and Settings ›
// Battery (through the Shell) both read it.
type Measured struct {
	// Logged is the time on battery with the screen off; Asleep the share
	// of it suspended.
	Logged time.Duration
	Asleep float64
	// MA is the mean current, from charge_now where it covers at least
	// half the time and gaugeMin (FromLevel false), else from the level's
	// fall as a share of the capacity; Known false: neither (no
	// charge_now, the level did not fall). Jumps are the gauge's jumps
	// left out of it (gaugeJump), JumpMAh their steps' size together.
	MA        float64
	Known     bool
	FromLevel bool
	Jumps     int
	JumpMAh   float64
	// BudgetMA is the current the targets leave for standby (the smaller
	// where both are set) and Why the target it comes from; HasBudget
	// false without a target. BudgetMA <= 0: light use alone takes the
	// battery.
	BudgetMA  float64
	Why       string
	HasBudget bool
	// Wakes, Modem and Beats an hour: the resumes, those the modem ended,
	// the push heartbeats; AwakePerWake 0 without a wake.
	Wakes, Modem, Beats float64
	AwakePerWake        time.Duration
	// Phases: the lines say the standby phase (28-battery.md §13.3;
	// logs from before 2026-12-07 do not). Deep is the time in deep
	// standby and Light the rest of Logged (light standby, and the awake
	// phase with the screen off: the half minute before light standby, a
	// call or sound); LightWakes and DeepWakes their wakes an hour, 0
	// under a minute in it.
	Phases                bool
	Light, Deep           time.Duration
	LightWakes, DeepWakes float64
	// StandbyDays and UseDays: how long the battery lasts at MA with only
	// standby and with a day's light use on top; 0 unless MA is known and
	// above 0.
	StandbyDays, UseDays float64
	// FullMAh is the gauge's full charge (charge_full, the most a line
	// says; 0: none), which an aged cell has below its capacity, and
	// FullStandbyDays and FullUseDays the days at MA on it.
	FullMAh                      int
	FullStandbyDays, FullUseDays float64
}

// Measure is the budget's measurement of the records from..to against
// the SKU's battery; Logged under a minute: nothing to measure.
func Measure(recs []Record, from, to time.Time, b Battery) Measured {
	rp := replayOf(recs, from, to)
	m := standbyOf(rp)
	out := Measured{Logged: m.logged, FullMAh: int(rp.full / 1000)}
	if m.logged < time.Minute {
		return out
	}
	hours := m.logged.Hours()
	switch {
	case m.charged >= m.logged/2 && m.charged >= gaugeMin:
		out.MA, out.Known = float64(m.uah)/1000/m.charged.Hours(), true
		out.Jumps = len(m.jumps)
		for _, s := range m.jumps {
			out.JumpMAh += float64(max(s.jump, -s.jump)) / 1000
		}
	case m.pct > 0:
		out.MA, out.Known, out.FromLevel = float64(m.pct)/100*float64(b.CapacityMAh)/hours, true, true
	}
	out.BudgetMA, out.Why, out.HasBudget = b.standbyMA()
	out.Asleep = float64(m.asleep) / float64(m.logged)
	out.Wakes, out.Modem, out.Beats = float64(m.wakes)/hours, float64(m.modem)/hours, float64(m.beats)/hours
	out.Phases, out.Light, out.Deep = m.phases, m.logged-m.deep, m.deep
	perHour := func(n int, d time.Duration) float64 {
		if d < time.Minute {
			return 0
		}
		return float64(n) / d.Hours()
	}
	out.LightWakes, out.DeepWakes = perHour(m.wakes-m.deepWakes, out.Light), perHour(m.deepWakes, out.Deep)
	if m.wakes > 0 {
		out.AwakePerWake = (m.logged - m.asleep) / time.Duration(m.wakes)
	}
	if out.Known && out.MA > 0 {
		out.StandbyDays, out.UseDays = b.daysAt(out.MA)
		if out.FullMAh > 0 {
			out.FullStandbyDays, out.FullUseDays = Battery{CapacityMAh: out.FullMAh}.daysAt(out.MA)
		}
	}
	return out
}

// agedShare: a full charge below this share of the capacity gets days of
// its own in the budget (a cell aged past the gauge's error).
const agedShare = 0.95

// LastNight is the last unbroken stretch on battery with the screen off
// among the records (a line on external power, with the screen on, or a
// new boot ends one) of at least least that ended after since: the night
// just gone, though one before it was longer (a shorter one is a nap);
// zero times without one.
func LastNight(recs []Record, since time.Time, least time.Duration) (from, to time.Time) {
	rp := replayOf(recs, time.Time{}, time.Time{})
	var start, last *span
	var run time.Duration
	for i := range rp.spans {
		s := &rp.spans[i]
		if s.ext || s.screen {
			start, run = nil, 0
			continue
		}
		if start == nil || last.cur != s.prev {
			start, run = s, 0
		}
		last, run = s, run+s.cur.T.Sub(s.prev.T)
		if run >= least && !s.cur.T.Before(since) {
			from, to = start.prev.T, s.cur.T
		}
	}
	return from, to
}

// Budget writes how the records from..to on battery with the screen off
// measure against the SKU's battery (28-battery.md §13.4): the mean
// current, the share suspended, the wakes an hour (in light and in deep
// standby where the lines say the phase), the time awake per wake and
// the modem's wakes, each beside its budget, and the days the battery
// lasts at this rate.
func Budget(w io.Writer, recs []Record, from, to time.Time, sku string, b Battery) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	p := func(format string, a ...any) { fmt.Fprintf(tw, format+"\n", a...) }
	var targets []string
	if b.UseDays > 0 {
		targets = append(targets, fmt.Sprintf("light use %d days", b.UseDays))
	}
	if b.StandbyDays > 0 {
		targets = append(targets, fmt.Sprintf("standby %d days", b.StandbyDays))
	}
	if len(targets) == 0 {
		targets = append(targets, "no target")
	}
	p("Budget: %s, %d mAh, %s (28-battery.md §13.1 and §13.4, estimates: %.0f %% of the capacity counted on, light use %d mAh a day)",
		sku, b.CapacityMAh, strings.Join(targets, ", "), 100*UsableShare, LightUseMAh)
	m := Measure(recs, from, to, b)
	if m.Logged < time.Minute {
		p("  nothing to measure: no time on battery with the screen off")
		return tw.Flush()
	}
	p("  measured: %s on battery with the screen off", dur(m.Logged))
	p("  what\tmeasured\tbudget\twithin")
	within := func(ok bool) string {
		if ok {
			return "yes"
		}
		return "no"
	}
	cur, cb, cw := "unknown (no charge_now, the level did not fall)", "-", "-"
	switch {
	case m.Known && m.FromLevel:
		cur = fmt.Sprintf("%.2f mA (the level's fall, of %d mAh)", m.MA, b.CapacityMAh)
	case m.Known && m.Jumps > 0:
		cur = fmt.Sprintf("%.2f mA (charge_now, %d %s of it left out: %.0f mAh)", m.MA, m.Jumps, map[bool]string{false: "jump", true: "jumps"}[m.Jumps > 1], m.JumpMAh)
	case m.Known:
		cur = fmt.Sprintf("%.2f mA (charge_now)", m.MA)
	}
	switch {
	case m.HasBudget && m.BudgetMA <= 0:
		cb = fmt.Sprintf("none: light use alone takes the battery (%s)", m.Why)
	case m.HasBudget:
		cb = fmt.Sprintf("%.2f mA or less (%s)", m.BudgetMA, m.Why)
		if m.Known {
			cw = within(m.MA <= m.BudgetMA)
		}
	}
	p("  standby current\t%s\t%s\t%s", cur, cb, cw)
	p("  suspended\t%.1f %%\t%.0f %% or more\t%s", 100*m.Asleep, 100*budgetAsleep, within(m.Asleep >= budgetAsleep))
	wakes := func(phase string, d time.Duration, n float64, most int) {
		if d < time.Minute {
			p("  wakes in %s standby\t- (%s in it)\t%d or fewer\t-", phase, dur(d), most)
			return
		}
		p("  wakes in %s standby\t%.1f an hour in %s\t%d or fewer\t%s", phase, n, dur(d), most, within(n <= float64(most)))
	}
	if m.Phases {
		wakes("light", m.Light, m.LightWakes, budgetWakesLight)
		wakes("deep", m.Deep, m.DeepWakes, budgetWakesDeep)
	} else {
		p("  wakes\t%.1f an hour\t%d or fewer in light standby (%d in deep standby)\t%s", m.Wakes, budgetWakesLight, budgetWakesDeep, within(m.Wakes <= budgetWakesLight))
	}
	if m.Wakes > 0 {
		p("  awake per wake\t%s\t%s or less\t%s", dur(m.AwakePerWake), dur(budgetAwakePerWake), within(m.AwakePerWake <= budgetAwakePerWake))
	} else {
		p("  awake per wake\t- (no wake)\t%s or less\t-", dur(budgetAwakePerWake))
	}
	p("  modem wakes\t%.1f an hour\tthe push heartbeats (%.1f an hour) and %d more\t%s", m.Modem, m.Beats, budgetModemExtra, within(m.Modem <= m.Beats+budgetModemExtra))
	if m.StandbyDays > 0 {
		p("  At this rate: %.1f days with only standby, %.1f days of light use (%s)", m.StandbyDays, m.UseDays, strings.Join(targets, ", "))
	}
	if m.FullStandbyDays > 0 && float64(m.FullMAh) < agedShare*float64(b.CapacityMAh) {
		p("  On this battery's full charge, %d mAh (%.0f %% of %d): %.1f days with only standby, %.1f days of light use",
			m.FullMAh, 100*float64(m.FullMAh)/float64(b.CapacityMAh), b.CapacityMAh, m.FullStandbyDays, m.FullUseDays)
	}
	return tw.Flush()
}

// AsleepTarget is the share of the time with the screen off a standby
// night is meant to spend suspended (28-battery.md §13.4).
const AsleepTarget = budgetAsleep
