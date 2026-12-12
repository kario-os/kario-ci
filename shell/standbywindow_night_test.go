package shell

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/ui"
)

// deepNight is what a simulated night in deep standby did: what woke the
// phone and when, the RTC wakes the Shell asked for, the maintenance
// windows opened, when the app got its job and its data pushes, and when
// the phone was awake at the alarm's and the scheduled notification's
// time.
type deepNight struct {
	start, alarm, note  time.Time
	alarmAt, noteAt     time.Time
	wakes               []nightWake
	asked, jobs, pushes []time.Time
	windows             []nightWindow
	sent                int
}

type nightWake struct {
	at time.Time
	by string // "heartbeat", "push" or "rtc"
}

type nightWindow struct {
	at       time.Time
	periodic int
}

var windowLine = regexp.MustCompile(`standby: maintenance window \d+ \([^,]+, periodic wake (\d+) of deep standby\)`)

// runDeepNight runs a bar phone through 10 hours of deep standby: an app
// with a job every 15 minutes, frozen whenever the phone suspends, gets
// three normal-priority data pushes; an alarm and a scheduled notification
// are set. With beat, pushd's heartbeat comes every beat after the last
// line or push on its connection and wakes the phone (the modem), as the
// pushes do; else there is no push connection. The RTC rings for the
// wake the Shell asked for. Each wake runs the housekeeping every offTick
// until the phone suspends again; the alarm and the notification count as
// rung at the first housekeeping at or past their time (the alarm's
// ringing, which ends deep standby, is TestStandbyExits').
func runDeepNight(t *testing.T, beat time.Duration, log *syncBuffer) *deepNight {
	t.Helper()
	c, s := nightCore(t, SKU{ID: "test-bar"})
	jobsWritten(t, c)
	app := &App{M: &Manifest{ID: "org.example.mail"}, running: true, ready: true, frozen: true, out: make(chan outbound, 64)}
	c.apps = []*App{app}
	c.screen.offAt = c.now().Add(-deepAfterByTime)
	if beat > 0 {
		c.pushUp = true
		c.pushWindow(beat)
	}
	n := &deepNight{start: c.now()}
	c.jobs = []*job{{App: app.M.ID, ID: "sync", Every: 15, Next: n.start.Add(10 * time.Minute)}}
	n.alarm = n.start.Add(3*time.Hour + 17*time.Minute).Truncate(time.Minute)
	alarm := &alarmEntry{App: "com.phone.clock", Alarm: ui.Alarm{ID: "wake", Time: n.alarm.Format("15:04"), On: true}, Next: n.alarm}
	c.alarms.list = []*alarmEntry{alarm}
	c.sched = loadSchedule(filepath.Join(t.TempDir(), "schedule.json"), n.start, c.zone)
	n.note = n.start.Add(6*time.Hour + 41*time.Minute).Truncate(time.Minute)
	c.sched.list = []*schedEntry{{App: app.M.ID, ScheduledNotif: ui.ScheduledNotif{ID: "bins", Title: "Take the bins out"},
		Due: n.note.In(c.zone()).Format(ui.ScheduledAtLayout)}}
	var sent []time.Time
	if beat > 0 {
		sent = []time.Time{n.start.Add(40 * time.Minute), n.start.Add(2*time.Hour + 5*time.Minute), n.start.Add(5*time.Hour + 50*time.Minute)}
	}
	by := ""
	s.by = func(wake time.Time) string {
		n.asked = append(n.asked, wake)
		app.frozen = true
		at := wake
		by = "rtc"
		if next := c.keep.lastPush.Add(beat); beat > 0 && next.Before(at) {
			at, by = next, "heartbeat"
		}
		if len(sent) > 0 && sent[0].Before(at) {
			at, by = sent[0], "push"
		}
		moveTo(c, at)
		if by == "rtc" {
			return "alarmtimer"
		}
		return "modem"
	}
	seen := 0
	look := func() {
		now := c.now()
		for more := true; more; {
			select {
			case o := <-app.out:
				switch o.m.Event {
				case ui.EventJob:
					n.jobs = append(n.jobs, now)
				case ui.EventPush:
					n.pushes = append(n.pushes, now)
				}
			default:
				more = false
			}
		}
		lines := windowLine.FindAllStringSubmatch(log.String(), -1)
		for _, m := range lines[seen:] {
			p, _ := strconv.Atoi(m[1])
			n.windows = append(n.windows, nightWindow{at: now, periodic: p})
		}
		seen = len(lines)
	}
	end := n.start.Add(10 * time.Hour)
	for c.now().Before(end) {
		if now := c.now(); alarm.On && !now.Before(n.alarm) {
			alarm.On, n.alarmAt = false, now
		}
		if now := c.now(); len(c.sched.list) > 0 && !now.Before(n.note) {
			c.sched.list, n.noteAt = nil, now
		}
		c.checkNormalPush()
		c.runJobs()
		look()
		c.checkSleep()
		look()
		if !c.sleep.going {
			moveTo(c, c.now().Add(offTick))
			continue
		}
		for wait := time.After(10 * time.Second); c.sleep.going; {
			select {
			case f := <-c.ev:
				f()
			case <-wait:
				t.Fatal("the phone did not wake")
			}
		}
		n.wakes = append(n.wakes, nightWake{c.now(), by})
		switch by {
		case "heartbeat":
			c.pushWindow(beat)
		case "push":
			sent = sent[1:]
			n.sent++
			c.pushMsg(push.Message{ID: fmt.Sprintf("p%d", n.sent), App: app.M.ID, Data: "new mail", Priority: "normal"})
		}
		look()
	}
	if c.standbyPhase() != standbyDeep {
		t.Fatalf("the night ended in %s standby (%s)", c.standbyPhase(), c.standby.why)
	}
	return n
}

// inWindows: each time is in one of the windows (within awakeAfterWake of
// its opening).
func inWindows(times []time.Time, windows []nightWindow) []string {
	var out []string
	for _, at := range times {
		in := false
		for _, w := range windows {
			if d := at.Sub(w.at); d >= 0 && d < awakeAfterWake {
				in = true
			}
		}
		if !in {
			out = append(out, at.Format("15:04:05"))
		}
	}
	return out
}

// docs/28 §13.3: in deep standby the push heartbeat is the only periodic
// wake on every phone (the bar phones woke every 15 minutes and at each
// job's deadline), the maintenance wake at 15 minutes only without a push
// connection to count on; maintenance windows come at the 1st, 2nd and
// 4th periodic wake, then about every 2 hours; the app's job and its
// normal-priority data pushes run only in windows (they used to run at
// the job's deadline and 15 minutes after the push); an alarm and a
// scheduled notification still ring at their minute.
func TestDeepStandbyNight(t *testing.T) {
	const beat = 28 * time.Minute
	for _, tc := range []struct {
		name   string
		beat   time.Duration
		period time.Duration
	}{
		{"push heartbeat", beat, beat},
		{"no push connection", 0, maintenance},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := screenLogTo(t)
			n := runDeepNight(t, tc.beat, log)
			// rtc: the RTC's wakes but the alarm's and the notification's
			// (with no push connection, those sooner than the maintenance
			// wake after the wake before).
			var rtc []string
			beats, last := 0, n.start
			for _, w := range n.wakes {
				switch {
				case w.by == "heartbeat":
					beats++
				case w.by == "push":
				case about(w.at.Sub(n.alarm.Add(-wakeEarly))) || about(w.at.Sub(n.note.Add(-wakeEarly))):
				case tc.beat > 0 || w.at.Sub(last) < maintenance-wakeEarly:
					rtc = append(rtc, w.at.Sub(n.start).Round(time.Second).String())
				}
				last = w.at
			}
			switch {
			case tc.beat > 0 && (len(rtc) > 0 || beats == 0):
				t.Errorf("%d wakes in 10 hours, %d of them the heartbeat's, %d the pushes': the RTC also woke the phone %d times, at %s from the start",
					len(n.wakes), beats, n.sent, len(rtc), strings.Join(rtc, ", "))
			case len(rtc) > 0:
				t.Errorf("%d wakes in 10 hours: %d less than %s after the wake before, at %s from the start",
					len(n.wakes), len(rtc), maintenance-wakeEarly, strings.Join(rtc, ", "))
			}
			for _, x := range []struct {
				what     string
				due, was time.Time
			}{{"alarm", n.alarm, n.alarmAt}, {"scheduled notification", n.note, n.noteAt}} {
				if x.was.Before(x.due) || x.was.Sub(x.due) >= offTick {
					t.Errorf("awake for the %s of %s at %s", x.what, x.due.Format("15:04"), x.was.Format("15:04:05"))
				}
			}
			var at []string
			for _, w := range n.windows {
				at = append(at, fmt.Sprintf("%s (%d)", w.at.Sub(n.start).Round(time.Second), w.periodic))
			}
			t.Logf("%d wakes in 10 hours (%d the heartbeat's, %d the pushes'); windows at %s from the start (periodic wake)",
				len(n.wakes), beats, n.sent, strings.Join(at, ", "))
			if len(n.windows) < 4 {
				t.Fatalf("%d maintenance windows in 10 hours", len(n.windows))
			}
			for i, p := range []int{1, 2, 4} {
				if n.windows[i].periodic != p {
					t.Errorf("window %d at periodic wake %d, want %d", i+1, n.windows[i].periodic, p)
				}
			}
			for i := 3; i < len(n.windows); i++ {
				if gap := n.windows[i].at.Sub(n.windows[i-1].at); gap < 2*time.Hour-tc.period/2 || gap > 2*time.Hour+tc.period {
					t.Errorf("window %d %s after the one before, want about 2h (a periodic wake %s apart)", i+1, gap.Round(time.Second), tc.period)
				}
			}
			if late := n.start.Add(10 * time.Hour).Sub(n.windows[len(n.windows)-1].at); late > 2*time.Hour+tc.period {
				t.Errorf("no window in the last %s", late.Round(time.Minute))
			}
			if out := inWindows(n.jobs, n.windows); len(out) > 0 || len(n.jobs) != len(n.windows) {
				t.Errorf("the job ran %d times in %d windows, at %v outside them", len(n.jobs), len(n.windows), out)
			}
			if out := inWindows(n.pushes, n.windows); len(out) > 0 || len(n.pushes) != n.sent {
				t.Errorf("%d of %d normal-priority pushes delivered, at %v outside the windows", len(n.pushes), n.sent, out)
			}
		})
	}
}
