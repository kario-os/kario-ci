package shell

import (
	"time"

	"github.com/kario-os/kario/hal/powerlog"
)

// Settings › Battery's "At this rate: about N days" (28-battery.md
// §13.4): the standby report's budget (hal/powerlog's Measure) of the
// last night, the last stretch on battery with the screen off of
// nightShown or more that ended within a day, measured off the loop (a
// replay of up to two full logs) when the power log starts and when the
// screen comes on after nightShown or more off (a shorter dark time is
// no night); and, when the rate is far above the budget, what the Shell
// can tell of why (Settings adds the apps whose own connections woke the
// phone, from the same page's list).

const (
	// nightShown: a shorter stretch is no night (a nap, a film, a
	// meeting); apps/settings/standby.go says it to the user.
	// nightWithin: how recently the night must have ended.
	nightShown  = 3 * time.Hour
	nightWithin = 24 * time.Hour
	// farAbove: a mean current this many times the budget's is far above
	// it: one of 28-battery.md §13.1's causes alone gets there on the bar
	// phone's 6.93 mA (paging at PF=32 +2.2 mA, an app's own 10-minute
	// heartbeat +2.73 mA, a 5-minute NAT +4.5 mA).
	farAbove = 1.25
	// shortHeartbeat: a push heartbeat learned this short is the network's
	// NAT dropping idle connections (24-sku-framework.md §9.10.10 item 5).
	shortHeartbeat = 8 * time.Minute
)

// standbyNight is settings.get's "standby_budget": absent where the SKU
// names no battery or no night was measured; From and Until are the
// night's stretch.
type standbyNight struct {
	Hours       float64   `json:"hours"`
	From        time.Time `json:"from"`
	Until       time.Time `json:"until"`
	MA          float64   `json:"ma"`
	BudgetMA    float64   `json:"budget_ma,omitempty"`
	UseDays     float64   `json:"use_days"`
	StandbyDays float64   `json:"standby_days"`
	AsleepPct   float64   `json:"asleep_pct"`
	WakesHour   float64   `json:"wakes_hour"`
	// Over: far above the budget; Causes then what the Shell can tell of
	// why: "heartbeat" (a push heartbeat learned under shortHeartbeat,
	// HeartbeatMin), "awake" (suspended under the target share).
	Over         bool     `json:"over,omitempty"`
	Causes       []string `json:"causes,omitempty"`
	HeartbeatMin int      `json:"heartbeat_min,omitempty"`
}

// nightOf is the last night in recs before now against b, nil without
// one of nightShown or with its current unknown; every is the push
// heartbeat learned (0: none).
func nightOf(recs []powerlog.Record, now time.Time, b powerlog.Battery, every time.Duration) *standbyNight {
	from, to := powerlog.LastNight(recs, now.Add(-nightWithin), nightShown)
	if to.IsZero() {
		return nil
	}
	m := powerlog.Measure(recs, from, to, b)
	if m.Logged < nightShown || m.UseDays <= 0 {
		return nil
	}
	n := &standbyNight{Hours: m.Logged.Hours(), From: from, Until: to, MA: m.MA, UseDays: m.UseDays, StandbyDays: m.StandbyDays, AsleepPct: 100 * m.Asleep, WakesHour: m.Wakes}
	if m.HasBudget && m.BudgetMA > 0 {
		n.BudgetMA, n.Over = m.BudgetMA, m.MA > farAbove*m.BudgetMA
	}
	if !n.Over {
		return n
	}
	if every > 0 && every < shortHeartbeat {
		n.Causes, n.HeartbeatMin = append(n.Causes, "heartbeat"), max(1, int(every.Round(time.Minute)/time.Minute))
	}
	if m.Asleep < powerlog.AsleepTarget {
		n.Causes = append(n.Causes, "awake")
	}
	return n
}

// measureNight measures the last night off the loop once the power log's
// lines asked for so far are written; on a phone whose SKU names a
// battery. On the loop.
func (c *Core) measureNight() {
	s := &c.sleep
	b := c.cfg.SKU.Battery
	if s.plog == nil || b == nil {
		return
	}
	s.nightSeq++
	seq, plog, state, every := s.nightSeq, s.plog, c.cfg.StateDir, c.keep.pushEvery
	go func() {
		plog.Flush()
		recs, _, _ := powerlog.ReadFiles(powerlog.Files(state)...)
		n := nightOf(recs, time.Now(), *b, every)
		c.Post(func() {
			if seq == c.sleep.nightSeq {
				c.sleep.night = n
			}
		})
	}()
}
