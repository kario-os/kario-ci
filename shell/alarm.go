package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/audio"
	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// Alarms are kept and fired by the system (like Android's AlarmManager):
// apps are frozen in the background and may not be running at all, but the
// alarm screen still comes up on time. Production adds an RTC wake-up so
// alarms also fire from suspend.

// appClock is the system's clock app: its alarms' labels are the user's.
const appClock = "com.phone.clock"

type alarmEntry struct {
	App string `json:"app"`
	ui.Alarm
	// Next is the one kept: the Alarm's is only answered (answer).
	Next time.Time `json:"next"`
	// Snoozed: Next is a snooze's, not the alarm's own time.
	Snoozed bool `json:"snoozed,omitempty"`
}

type alarmStore struct {
	path string
	list []*alarmEntry
	seq  int
	// w writes a ringing's changes off the loop, in order: the alarm's
	// screen and sound do not wait for the flash.
	w reportWriter
	// daysOff and workdays are the dates of the region's holiday calendar
	// the alarms of workdays go by, calendar the one they are of
	// (Core.alarmCalendar).
	daysOff, workdays []string
	calendar          string
}

func loadAlarms(path string, logf func(string, ...any)) *alarmStore {
	s := &alarmStore{path: path}
	readState(logf, path, &s.list)
	for _, e := range s.list {
		var n int
		if _, err := fmt.Sscanf(e.ID, "a%d", &n); err == nil {
			s.seq = max(s.seq, n)
		}
	}
	return s
}

// alarmQueueWait: how long a change the user made waits for a ringing's
// write still under way, as Shutdown waits for a writer.
const alarmQueueWait = 2 * time.Second

// writeAlarms writes the file (tests replace it).
var writeAlarms = statefile.Write

// save writes the alarms on the loop: a change the user made, on the
// flash before Clock is told, after a ringing's write still under way.
// One that does not end in alarmQueueWait has it queued behind instead,
// never to be overtaken by that older list. The error is the write's on
// the loop (the disk full); one queued behind is not waited for.
func (s *alarmStore) save() error {
	raw, _ := json.MarshalIndent(s.list, "", "  ")
	if s.w.flush(alarmQueueWait) {
		return writeAlarms(s.path, raw, 0o600)
	}
	path := s.path
	s.w.do(func() { _ = writeAlarms(path, raw, 0o600) })
	return nil
}

// saveLater writes the alarms off the loop: when the alarms that rang
// ring next, which nobody waits for.
func (s *alarmStore) saveLater() {
	raw, _ := json.MarshalIndent(s.list, "", "  ")
	path := s.path
	s.w.do(func() { _ = writeAlarms(path, raw, 0o600) })
}

// alarmDaysAhead is how many days on an alarm of workdays may wait for
// one: a calendar with none in a year is wrong.
const alarmDaysAhead = 366

func repeats(a ui.Alarm) bool { return a.Daily || a.Workdays || len(a.Days) > 0 }

// workday: t's date is a workday of the region: Monday to Friday, less the
// calendar's days off, with the weekend days it makes workdays (as
// phone-nfcd tells them, 30-nfc.md §4).
func (s *alarmStore) workday(t time.Time) bool {
	d := t.Format(time.DateOnly)
	switch {
	case slices.Contains(s.daysOff, d):
		return false
	case slices.Contains(s.workdays, d):
		return true
	}
	return t.Weekday() != time.Saturday && t.Weekday() != time.Sunday
}

// ringsOn: a rings on t's date (one that does not repeat, on any).
func (s *alarmStore) ringsOn(a ui.Alarm, t time.Time) bool {
	switch {
	case a.Daily:
		return true
	case a.Workdays:
		return s.workday(t)
	case len(a.Days) > 0:
		return slices.Contains(a.Days, int(t.Weekday()))
	}
	return true
}

// nextAt is when a rings next after now: at its time on the first day it
// rings on.
func (s *alarmStore) nextAt(a ui.Alarm, now time.Time) (time.Time, error) {
	var h, m int
	if _, err := fmt.Sscanf(strings.TrimSpace(a.Time), "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return time.Time{}, errors.New("time must be HH:MM")
	}
	for _, d := range a.Days {
		if d < 0 || d > 6 {
			return time.Time{}, errors.New("days are 0 (Sunday) to 6 (Saturday)")
		}
	}
	for d := range alarmDaysAhead + 1 {
		t := time.Date(now.Year(), now.Month(), now.Day()+d, h, m, 0, 0, now.Location())
		if t.After(now) && s.ringsOn(a, t) {
			return t, nil
		}
	}
	return time.Time{}, errors.New("no workday in a year: the holiday calendar is wrong")
}

// errAlarmSound: an alarm's sound is a track of the music library or none.
var errAlarmSound = errors.New("sound must be a track of the music library (music:...) or empty")

// set adds app's alarm a, or changes the one of its ID. A change the flash
// did not take (the disk full) is not kept: the alarms stay as written,
// and the error is the write's.
func (s *alarmStore) set(app string, a ui.Alarm, now time.Time) (ui.Alarm, error) {
	if a.Sound != "" && !strings.HasPrefix(a.Sound, "music:") {
		return a, errAlarmSound
	}
	next, err := s.nextAt(a, now)
	if err != nil {
		return a, err
	}
	if a.ID == "" {
		s.seq++
		a.ID = fmt.Sprintf("a%d", s.seq)
	}
	if !a.On {
		next = time.Time{}
	}
	a.Next = 0
	for _, e := range s.list {
		if e.App == app && e.ID == a.ID {
			was := *e
			e.Alarm, e.Next, e.Snoozed = a, next, false
			if err := s.save(); err != nil {
				*e = was
				return was.answer(), err
			}
			return e.answer(), nil
		}
	}
	e := &alarmEntry{App: app, Alarm: a, Next: next}
	s.list = append(s.list, e)
	if err := s.save(); err != nil {
		s.list = s.list[:len(s.list)-1]
		return a, err
	}
	return e.answer(), nil
}

// answer is the alarm as alarm.set and alarm.list give it: with when it
// rings next.
func (e *alarmEntry) answer() ui.Alarm {
	a := e.Alarm
	if !e.Next.IsZero() {
		a.Next = e.Next.UnixMilli()
	}
	return a
}

// reschedule moves the alarms of workdays to the workdays of the calendar
// given (daysOff, workdays), by which they go from now on. One due rings
// as it was; a snooze stays.
func (s *alarmStore) reschedule(calendar string, daysOff, workdays []string, now time.Time) {
	s.calendar, s.daysOff, s.workdays = calendar, daysOff, workdays
	moved := false
	for _, e := range s.list {
		if !e.Workdays || e.Daily || e.Snoozed || e.Next.IsZero() || !e.Next.After(now) {
			continue
		}
		if next, err := s.nextAt(e.Alarm, now); err == nil && !next.Equal(e.Next) {
			e.Next, moved = next, true
		}
	}
	if moved {
		s.save()
	}
}

// errNoAlarm: the app has no alarm of that ID.
var errNoAlarm = errors.New("no such alarm")

// cancel deletes app's alarm id. One the flash did not take (the disk full)
// stays, and the error is the write's.
func (s *alarmStore) cancel(app, id string) error {
	i := slices.IndexFunc(s.list, func(e *alarmEntry) bool { return e.App == app && e.ID == id })
	if i < 0 {
		return errNoAlarm
	}
	was := slices.Clone(s.list)
	s.list = slices.Delete(s.list, i, i+1)
	if err := s.save(); err != nil {
		s.list = was
		return err
	}
	return nil
}

func (s *alarmStore) of(app string) []ui.Alarm {
	out := []ui.Alarm{}
	for _, e := range s.list {
		if e.App == app {
			out = append(out, e.answer())
		}
	}
	return out
}

// due returns the alarms that should ring now and reschedules them.
func (s *alarmStore) due(now time.Time) []*alarmEntry {
	var out []*alarmEntry
	for _, e := range s.list {
		if e.Next.IsZero() || e.Next.After(now) {
			continue
		}
		out = append(out, e)
		e.Snoozed = false
		if repeats(e.Alarm) {
			e.Next, _ = s.nextAt(e.Alarm, now.Add(time.Minute))
		} else {
			e.On, e.Next = false, time.Time{}
		}
	}
	if len(out) > 0 {
		s.saveLater()
	}
	return out
}

// now is the wall clock in the zone in force: Go's monotonic reading stops
// while the system sleeps, and alarms and jobs must count the time asleep.
func (c *Core) now() time.Time { return time.Now().Round(0).Add(c.clockSkew).In(c.zone()) }

// ago is how long before now the shell's clock read then. A reading after
// now (the clock set back since: by the user, the network, a selftest's
// next part) is long ago, so a check it timed runs again instead of
// waiting until the clock is back there.
func ago(now, then time.Time) time.Duration {
	if then.After(now) {
		return math.MaxInt64
	}
	return now.Sub(then)
}

// AlarmIn sets the clock app's alarm for d from the shell's clock, to the
// minute (selftest: without the app's pages).
func (c *Core) AlarmIn(d time.Duration, label string) error {
	_, err := c.setAlarm(appClock, ui.Alarm{Time: c.now().Add(d).Format("15:04"), Label: label, On: true})
	return err
}

// SetClockSkew moves the shell's clock forward by d (selftest only).
func (c *Core) SetClockSkew(d time.Duration) { c.setClockSkew(c.clockSkew + d) }

// setClockSkew puts the shell's clock d ahead of the machine's (behind when
// negative), and the apps' with it (EventClock): an alarm, today's date or a
// scheduled message's minute must read the same in the app as in the shell.
func (c *Core) setClockSkew(d time.Duration) {
	if d == c.clockSkew {
		return
	}
	c.clockSkew = d
	for _, a := range c.apps {
		if a.running && a.ready {
			c.tellClock(a)
		}
	}
}

// tellClock tells an app the clock's offset when it knows another one; a
// frozen app hears it when it thaws.
func (c *Core) tellClock(a *App) {
	if a.clock == c.clockSkew {
		return
	}
	a.clock = c.clockSkew
	a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventClock, Value: strconv.FormatInt(c.clockSkew.Milliseconds(), 10)})
}

// clockEnv is the EnvClockOffset of an app starting now: none with the
// machine's clock.
func (c *Core) clockEnv(a *App) []string {
	a.clock = c.clockSkew
	if c.clockSkew == 0 {
		return nil
	}
	return []string{ui.EnvClockOffset + "=" + strconv.FormatInt(c.clockSkew.Milliseconds(), 10)}
}

// alarmCalendar gives the alarms the region's holiday calendar when it is
// another than the one they go by: fetched, forgotten, or the region's
// changed.
func (c *Core) alarmCalendar() {
	r := c.region()
	key := r
	if h := c.nfc.holidays; h != nil {
		key = fmt.Sprintf("%s %d %d", r, h.Issued, h.Fetched.UnixNano())
	}
	if key != c.alarms.calendar {
		off, work := c.nfc.holidays.regionDays(r)
		c.alarms.reschedule(key, off, work, c.now())
	}
}

// setAlarm is alarm.set of app.
func (c *Core) setAlarm(app string, a ui.Alarm) (ui.Alarm, error) {
	c.alarmCalendar()
	return c.alarms.set(app, a, c.now())
}

func (c *Core) fireAlarms() {
	c.alarmCalendar()
	for _, e := range c.alarms.due(c.now()) {
		c.pushOverlay(&alarmOverlay{entry: e, at: time.Now()})
		c.sound("alarm:"+e.ID, "alarm", audio.Alarm)
		if a := c.appByID(e.App); a != nil && a.running {
			a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventAlarm, Value: e.ID})
		}
	}
}

type alarmOverlay struct {
	entry *alarmEntry
	at    time.Time
}

const snooze = 5 * time.Minute

func (o *alarmOverlay) key(c *Core, k Key) {
	switch k.Name {
	case KeyEnter:
		c.quiet("alarm:" + o.entry.ID)
		c.popOverlay(o)
	case KeyEsc, KeyF2:
		o.snooze(c)
	}
}

// snooze stops the alarm and rings it again in snooze: Back, the right
// soft key, and a short press of the power key (of the end key where the
// board has no power key, cardPickKey), as the power key does on Android.
func (o *alarmOverlay) snooze(c *Core) {
	c.quiet("alarm:" + o.entry.ID)
	c.popOverlay(o)
	o.entry.On, o.entry.Next, o.entry.Snoozed = true, c.now().Add(snooze), true
	c.alarms.save()
	c.showToast(tr.T("Rings again in 5 minutes"))
}

// alarmOnTop is the alarm ringing on top of everything, if one is.
func (c *Core) alarmOnTop() *alarmOverlay {
	if n := len(c.overlays); n > 0 {
		o, _ := c.overlays[n-1].(*alarmOverlay)
		return o
	}
	return nil
}

func (o *alarmOverlay) label() string { return firstNonEmpty(o.entry.Label, tr.T("Alarm")) }

func (o *alarmOverlay) render(c *Core, can *cv.Canvas) {
	W, H := c.cfg.W, c.cfg.H
	bg := cv.RGB{R: 40, G: 30, B: 12}
	can.Fill(0, 1, W, H-1, st(colFG, bg))
	center := func(y int, s string, sty cv.Style) { can.Text((W-cv.StringWidth(s))/2, y, s, sty, W) }
	center(4, tr.T("The alarm is ringing"), st(colWarn, bg))
	center(7, o.entry.Time, bold(st(colFG, bg)))
	center(9, o.label(), st(colFG, bg))
	center(H-4, tr.T("Enter stop     Esc snooze (5 minutes)"), bold(st(colFG, bg)))
}

func (o *alarmOverlay) frame(c *Core) *FrameOverlay {
	phase, period := c.overlayPhase(o.at, alarmCycle)
	return &FrameOverlay{Kind: "alarm", Title: o.entry.Time, Lines: []string{o.label()},
		Choices: []string{tr.T("Stop"), tr.T("Snooze")}, Phase: phase, Period: period,
		Footer: []string{tr.T("OK stop · Back rings again in 5 minutes")}}
}

func (s *alarmStore) removeApp(app string) {
	keep := s.list[:0]
	for _, e := range s.list {
		if e.App != app {
			keep = append(keep, e)
		}
	}
	s.list = keep
	s.save()
}
