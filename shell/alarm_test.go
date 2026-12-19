package shell

import (
	"encoding/json"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ota"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// alarmCore is menuCore with the clock app's alarms; ring makes its alarm
// ring now, as the housekeeping does when it is due.
func alarmCore(t *testing.T) (*Core, func() *alarmEntry) {
	c := menuCore(t)
	c.alarms = loadAlarms(filepath.Join(c.cfg.StateDir, "alarms.json"), t.Logf)
	// Before the state directory goes: a ringing's change is written off
	// the loop.
	t.Cleanup(func() {
		if !c.alarms.w.flush(raceScale * time.Minute) {
			t.Error("the alarms still being written")
		}
	})
	ring := func() *alarmEntry {
		t.Helper()
		if len(c.alarms.list) == 0 {
			if _, err := c.alarms.set("com.phone.clock", ui.Alarm{Time: c.now().Add(time.Minute).Format("15:04"), Label: "Up", On: true}, c.now()); err != nil {
				t.Fatal(err)
			}
		}
		e := c.alarms.list[0]
		c.SetClockSkew(e.Next.Sub(c.now()) + time.Second)
		c.fireAlarms()
		if c.alarmOnTop() == nil || !c.alarmRinging() {
			t.Fatal("the alarm does not ring")
		}
		return e
	}
	return c, ring
}

// moveClockTo sets the shell's clock to t.
func moveClockTo(c *Core, t time.Time) { c.setClockSkew(c.clockSkew + t.Sub(c.now())) }

// setByClock is alarm.set of the clock app with args as it sends them: the
// answer, as the app reads it.
func setByClock(t *testing.T, c *Core, args string) map[string]any {
	t.Helper()
	var out map[string]any
	clock := &App{M: &Manifest{ID: "com.phone.clock", Name: "Clock"}}
	(&broker{c: c}).dispatchPhone(clock, req(ui.CapAlarmSet, json.RawMessage(args)), func(v any, err error) {
		if err != nil {
			t.Fatalf("alarm.set %s: %v", args, err)
		}
		raw, _ := json.Marshal(v)
		_ = json.Unmarshal(raw, &out)
	})
	return out
}

// ringsNext checks the clock app's alarm id rings next at want.
func ringsNext(t *testing.T, c *Core, id string, want time.Time) *alarmEntry {
	t.Helper()
	const day = "Mon 2006-01-02 15:04"
	for _, e := range c.alarms.list {
		if e.ID == id {
			if !e.Next.Equal(want) {
				t.Fatalf("alarm %s rings next %s, not %s", id, e.Next.Format(day), want.Format(day))
			}
			return e
		}
	}
	t.Fatalf("no alarm %s in %+v", id, c.alarms.list)
	return nil
}

// ringAt moves the clock to a second past at and has the alarm due then
// ring, then stops it.
func ringAt(t *testing.T, c *Core, at time.Time) {
	t.Helper()
	moveClockTo(c, at.Add(time.Second))
	c.fireAlarms()
	if c.alarmOnTop() == nil {
		t.Fatalf("nothing rang at %s", at.Format("Mon 15:04"))
	}
	c.Key(Named(KeyEnter))
}

// Clock's alarm.set with an alarm's ID moves that alarm: the one alarm
// rings next at the new time, and the answer says when.
func TestAnEditedAlarmKeepsItsID(t *testing.T) {
	c, _ := alarmCore(t)
	day := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, c.zone()) }
	moveClockTo(c, day(18, 8, 0))
	a := setByClock(t, c, `{"time":"07:30","label":"Up","on":true}`)
	id, _ := a["id"].(string)
	ringsNext(t, c, id, day(19, 7, 30))
	a = setByClock(t, c, `{"id":"`+id+`","time":"09:15","label":"Work","on":true}`)
	if e := ringsNext(t, c, id, day(18, 9, 15)); a["id"] != id || len(c.alarms.list) != 1 || e.Label != "Work" {
		t.Fatalf("edited: answered %v, the alarms %+v", a, c.alarms.list)
	}
	if a["next"] != float64(day(18, 9, 15).UnixMilli()) {
		t.Fatalf("the answer does not say when it rings: %v", a)
	}
	setByClock(t, c, `{"id":"`+id+`","time":"09:15","label":"Work"}`)
	if ringsNext(t, c, id, time.Time{}).On {
		t.Fatal("switched off, it is still on")
	}
}

// An alarm of workdays rings Monday to Friday: set on a Friday morning it
// rings on Monday, and Friday's ringing is followed by Monday's. One of
// chosen days rings on those. Before, the system knew only once and
// every day: workdays rang on Saturday, and once.
func TestWorkdayAlarmsSkipTheWeekend(t *testing.T) {
	c, _ := alarmCore(t)
	day := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, c.zone()) }
	moveClockTo(c, day(18, 8, 0)) // a Friday
	a := setByClock(t, c, `{"time":"07:30","workdays":true,"on":true}`)
	work, _ := a["id"].(string)
	ringsNext(t, c, work, day(21, 7, 30))
	if a["workdays"] != true || a["next"] != float64(day(21, 7, 30).UnixMilli()) {
		t.Fatalf("answered %v", a)
	}
	a = setByClock(t, c, `{"time":"09:00","days":[6],"on":true}`)
	sat, _ := a["id"].(string)
	ringsNext(t, c, sat, day(19, 9, 0))

	ringAt(t, c, day(19, 9, 0))
	ringsNext(t, c, sat, day(26, 9, 0))
	ringsNext(t, c, work, day(21, 7, 30))
	ringAt(t, c, day(21, 7, 30))
	ringsNext(t, c, work, day(22, 7, 30))
	ringAt(t, c, day(25, 7, 30))
	if e := ringsNext(t, c, work, day(28, 7, 30)); !e.On {
		t.Fatal("the alarm of workdays went off after ringing")
	}
}

// Workdays go by the region's holiday calendar, as the door cards do: not
// on a public holiday, and on the weekend day it makes a workday. The
// calendar arriving after the alarm was set moves it.
func TestWorkdayAlarmsGoByTheHolidayCalendar(t *testing.T) {
	c, _ := alarmCore(t)
	day := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, c.zone()) }
	moveClockTo(c, day(18, 8, 0)) // a Friday
	a := setByClock(t, c, `{"time":"07:30","workdays":true,"on":true}`)
	id, _ := a["id"].(string)
	ringsNext(t, c, id, day(21, 7, 30))
	c.nfc.holidays = &holidayCache{Issued: 1, Fetched: c.now(), Calendar: ota.Holidays{Format: ota.HolidaysFormat,
		Regions: map[string]ota.RegionHolidays{c.region(): {DaysOff: []string{"2026-12-21"}, Workdays: []string{"2026-12-19"}}}}}
	c.fireAlarms()
	ringsNext(t, c, id, day(19, 7, 30))
	ringAt(t, c, day(19, 7, 30))
	ringsNext(t, c, id, day(22, 7, 30))
}

// A new alarm after a restart takes an ID none has: before, the IDs
// counted the alarms kept, and with the first deleted the next new one
// took the second's ID and replaced it.
func TestAlarmIDsAfterARestart(t *testing.T) {
	c, _ := alarmCore(t)
	first, _ := setByClock(t, c, `{"time":"07:30","on":true}`)["id"].(string)
	second, _ := setByClock(t, c, `{"time":"08:30","on":true}`)["id"].(string)
	c.alarms.cancel("com.phone.clock", first)
	c.alarms = loadAlarms(c.alarms.path, t.Logf)
	third, _ := setByClock(t, c, `{"time":"09:30","on":true}`)["id"].(string)
	if third == second || third == first || len(c.alarms.list) != 2 {
		t.Fatalf("IDs %s %s, then %s: %+v", first, second, third, c.alarms.list)
	}
}

// A change of Clock's the flash did not take (the disk full) is refused
// with the write's error, which the app reads as storage full, and not
// kept: a new alarm is not listed, one switched off stays on and one
// deleted stays, in alarm.list as on the disk. With room again each goes
// through. Before, alarm.set and alarm.cancel answered OK, the alarms
// listed what the user asked for and the next restart took it back.
func TestAlarmNotKeptOnAFullDisk(t *testing.T) {
	c, _ := alarmCore(t)
	id, _ := setByClock(t, c, `{"time":"07:30","label":"Up","on":true}`)["id"].(string)
	saved := writeAlarms
	t.Cleanup(func() { writeAlarms = saved })
	writeAlarms = func(path string, _ []byte, _ fs.FileMode) error {
		return &fs.PathError{Op: "write", Path: filepath.Join(filepath.Dir(path), ".alarms.json.1.tmp"), Err: syscall.ENOSPC}
	}
	clock := &App{M: &Manifest{ID: "com.phone.clock", Name: "Clock"}}
	call := func(capability, args string) error {
		var got error
		(&broker{c: c}).dispatchPhone(clock, req(capability, json.RawMessage(args)), func(_ any, err error) { got = err })
		return got
	}
	kept := func(when string) {
		t.Helper()
		listed := c.alarms.of("com.phone.clock")
		var onDisk []*alarmEntry
		if _, err := statefile.ReadJSON(c.alarms.path, &onDisk); err != nil {
			t.Fatal(err)
		}
		if len(listed) != 1 || listed[0].ID != id || !listed[0].On || listed[0].Label != "Up" ||
			len(onDisk) != 1 || onDisk[0].ID != id || !onDisk[0].On || onDisk[0].Next.IsZero() {
			t.Fatalf("%s: listed %+v, on the disk %+v", when, listed, onDisk)
		}
	}
	for _, tc := range []struct{ what, capability, args string }{
		{"a new alarm", ui.CapAlarmSet, `{"time":"08:00","on":true}`},
		{"switched off", ui.CapAlarmSet, `{"id":"` + id + `","time":"07:30","label":"Up"}`},
		{"deleted", ui.CapAlarmCancel, `{"id":"` + id + `"}`},
	} {
		if err := call(tc.capability, tc.args); err == nil || !strings.HasSuffix(err.Error(), ": no space left on device") {
			t.Errorf("%s on a full disk: %v", tc.what, err)
		}
		kept(tc.what)
	}
	writeAlarms = saved
	if err := call(ui.CapAlarmSet, `{"id":"`+id+`","time":"07:30","label":"Up"}`); err != nil || c.alarms.of("com.phone.clock")[0].On {
		t.Fatalf("switched off with room: %v, %+v", err, c.alarms.list)
	}
	if err := call(ui.CapAlarmCancel, `{"id":"`+id+`"}`); err != nil || len(c.alarms.list) != 0 {
		t.Fatalf("deleted with room: %v, %+v", err, c.alarms.list)
	}
	if err := call(ui.CapAlarmCancel, `{"id":"`+id+`"}`); err == nil || err.Error() != "no such alarm" {
		t.Fatalf("deleted again: %v", err)
	}
}

// An alarm rings without waiting for the flash to take when it rings next:
// that write goes off the loop, and a snooze while it is held lands after
// it, never overtaken by the older list; Shutdown waits for it. Before,
// the ringing wrote on the loop before the alarm's screen came up and its
// sound started (TestTheLoopWaitsForTheFlashOnlyForTheUser).
func TestAnAlarmRingsWithoutWaitingForTheFlash(t *testing.T) {
	c, _ := alarmCore(t)
	if _, err := c.alarms.set("com.phone.clock", ui.Alarm{Time: c.now().Add(time.Minute).Format("15:04"), Label: "Up", On: true}, c.now()); err != nil {
		t.Fatal(err)
	}
	e := c.alarms.list[0]
	c.SetClockSkew(e.Next.Sub(c.now()) + time.Second)
	held, wrote := make(chan struct{}), make(chan string, 4)
	release := sync.OnceFunc(func() { close(held) })
	saved := writeAlarms
	writeAlarms = func(path string, raw []byte, perm fs.FileMode) error {
		<-held
		wrote <- string(raw)
		return saved(path, raw, perm)
	}
	t.Cleanup(func() {
		release()
		writeAlarms = saved
	})
	rang := make(chan struct{})
	go func() {
		c.fireAlarms()
		close(rang)
	}()
	select {
	case <-rang:
	case <-time.After(10 * time.Second):
		release()
		<-rang
		t.Fatal("the alarm waited for its write to ring")
	}
	if c.alarmOnTop() == nil || !c.alarmRinging() {
		t.Fatal("the alarm does not ring")
	}
	c.Key(Named(KeyEsc))
	if !e.Snoozed {
		t.Fatal("Back did not snooze the alarm")
	}
	release()
	if !c.alarms.w.flush(raceScale * time.Minute) {
		t.Fatal("the alarms' writes did not end")
	}
	if first, second := <-wrote, <-wrote; strings.Contains(first, `"snoozed": true`) || !strings.Contains(second, `"snoozed": true`) {
		t.Fatalf("written out of order:\n%s\n%s", first, second)
	}
	var list []*alarmEntry
	if _, err := statefile.ReadJSON(c.alarms.path, &list); err != nil || len(list) != 1 || !list[0].Snoozed {
		t.Fatalf("on the disk %+v, %v", list, err)
	}
	if !slices.ContainsFunc(c.stopWriters(), func(w stateWriter) bool { return w.name == "alarms" }) {
		t.Fatal("Shutdown does not wait for the alarms' writes")
	}
}

// A short press of the power key snoozes a ringing alarm, as on Android:
// before, it took the generic path and turned the screen off with the
// alarm still ringing. Held, the key still opens the power menu over the
// alarm, which keeps ringing; OK then stops it.
func TestPowerKeySnoozesTheAlarm(t *testing.T) {
	c, ring := alarmCore(t)
	e := ring()
	c.PowerKey(false)
	if c.ScreenOff() || c.alarmOnTop() != nil || c.alarmRinging() {
		t.Fatalf("a press while the alarm rang: screen off %v, alarm on screen %v, sounding %v", c.ScreenOff(), c.alarmOnTop() != nil, c.alarmRinging())
	}
	if c.toast == nil || c.toast.body != tr.T("Rings again in 5 minutes") {
		t.Fatalf("toast %+v", c.toast)
	}
	if d := e.Next.Sub(c.now()); !e.On || !e.Snoozed || d <= snooze-time.Minute || d > snooze {
		t.Fatalf("snoozed: on %v, snoozed %v, rings again in %s", e.On, e.Snoozed, d)
	}
	want := tr.T("Alarm %s (snoozed)", e.Next.Format("15:04")) + " Up"
	if lines := c.idleInfo().Lines; !slices.Contains(lines, want) {
		t.Fatalf("standby shows %q, not %q", lines, want)
	}
	// The press starts no double press: the next one turns the screen off.
	c.PowerKey(false)
	if !c.ScreenOff() {
		t.Fatal("the press after the snooze left the screen on")
	}
	c.PowerKey(false)

	ring()
	c.PowerKey(true)
	if _, ok := powerMenu(c); !ok || !c.alarmRinging() {
		t.Fatalf("a long press while the alarm rang: power menu %v, sounding %v", ok, c.alarmRinging())
	}
	c.PowerKey(false)
	if c.alarmOnTop() == nil || !c.alarmRinging() {
		t.Fatal("the press closing the power menu did something to the alarm")
	}
	c.Key(Named(KeyEnter))
	if c.alarmOnTop() != nil || c.alarmRinging() || e.On || e.Snoozed {
		t.Fatalf("OK: alarm on screen %v, sounding %v, on %v, snoozed %v", c.alarmOnTop() != nil, c.alarmRinging(), e.On, e.Snoozed)
	}
	if lines := c.idleInfo().Lines; slices.ContainsFunc(lines, func(l string) bool { return l == want || l == tr.T("Alarm %s", e.Time)+" Up" }) {
		t.Fatalf("a stopped alarm on standby: %q", lines)
	}
}

// Where the board has no power key the end key is the power key: over a
// ringing alarm its short press snoozes it (with the toast, never a
// silent stop) and its long press opens the power menu; before, both did
// nothing. Where the board has a power key the end key still leaves the
// alarm alone, and the volume keys set the volume the alarm rings at.
func TestEndKeyAsPowerKeySnoozesTheAlarm(t *testing.T) {
	c, ring := alarmCore(t)
	e := ring()
	c.Key(Named(KeyF4))
	if c.alarmOnTop() != nil || c.alarmRinging() || !e.On || !e.Snoozed {
		t.Fatalf("the end key: alarm on screen %v, sounding %v, on %v, snoozed %v", c.alarmOnTop() != nil, c.alarmRinging(), e.On, e.Snoozed)
	}
	if c.toast == nil || c.toast.body != tr.T("Rings again in 5 minutes") {
		t.Fatalf("toast %+v", c.toast)
	}

	ring()
	c.Key(Key{Name: KeyF4, Long: true})
	if _, ok := powerMenu(c); !ok || !c.alarmRinging() {
		t.Fatalf("holding the end key while the alarm rang: power menu %v, sounding %v", ok, c.alarmRinging())
	}
	c.Key(Named(KeyF4))
	if c.alarmOnTop() == nil || !c.alarmRinging() {
		t.Fatal("the end key closing the power menu did something to the alarm")
	}

	c.SetPowerKey(true)
	c.Key(Named(KeyF4))
	c.Key(Key{Name: KeyF4, Long: true})
	if c.alarmOnTop() == nil || !c.alarmRinging() {
		t.Fatal("with a power key of the board's own the end key did something to the alarm")
	}
	before := c.settings.RingVolume
	c.Key(Named(KeyVolDown))
	if c.alarmOnTop() == nil || !c.alarmRinging() || c.settings.RingVolume >= before {
		t.Fatalf("volume down: alarm on screen %v, sounding %v, ring volume %v from %v", c.alarmOnTop() != nil, c.alarmRinging(), c.settings.RingVolume, before)
	}
	c.Key(Named(KeyEsc))
	if c.alarmOnTop() != nil || !e.Snoozed {
		t.Fatal("Back did not snooze the alarm")
	}
}
