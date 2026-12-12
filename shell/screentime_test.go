package shell

import (
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// stCore is the Shell with Settings, the phone, Messages and two other
// apps, all running, and the system's standby screen.
func stCore(t *testing.T) (*locTest, map[string]*App) { return stCoreFrom(t, 0) }

// stCoreFrom is stCore on a machine whose clock is machine ahead of this
// one's (atMachineTimes).
func stCoreFrom(t *testing.T, machine time.Duration) (*locTest, map[string]*App) {
	apps := map[string]*App{}
	var list []*App
	for _, id := range []string{appSettings, appDialer, appMessages, "com.phone.calc", "com.phone.snake"} {
		a := &App{M: &Manifest{ID: id, Name: id[len("com.phone."):], Permissions: []string{ui.PermSystem}}, running: true, ready: true, out: make(chan outbound, 64)}
		apps[id] = a
		list = append(list, a)
	}
	lt := newLocTest(t, list...)
	// Before the state directory goes: the file is written off the loop.
	t.Cleanup(func() { lt.c.stime.w.flush(time.Minute) })
	lt.c.sys = &App{M: &Manifest{ID: "system"}, system: true, running: true, ready: true}
	lt.c.sys.stack = []*View{newView(ui.Screen{ID: "sys.idle"})}
	lt.c.settings = defaultSettings()
	lt.c.ime = &imeClient{}
	lt.c.parental.asked = true
	// At noon of the machine's day, as a script's clock-at 12:00: the
	// minutes a test moves the clock would cross midnight late in the
	// evening and be split over two days.
	lt.c.clockSkew = machine
	noon, _ := clockAt(lt.c.now(), "12:00")
	lt.c.clockSkew += noon
	return lt, apps
}

// atMachineTimes runs test as if the machine's clock read 23:55, and
// 12:00: the night chains run around the clock, and a test whose days
// follow the machine's clock fails late in the evening. machine is how far
// that clock is ahead of this one's.
func atMachineTimes(t *testing.T, test func(t *testing.T, machine time.Duration)) {
	for _, at := range []string{"23:55", "12:00"} {
		t.Run(at, func(t *testing.T) {
			machine, err := clockAt(time.Now(), at)
			if err != nil {
				t.Fatal(err)
			}
			test(t, machine)
		})
	}
}

func (c *Core) sysTop() string {
	if top := c.sys.top(); top != nil {
		return top.S.ID
	}
	return ""
}

// The time on the screen goes to the app in front while the screen is on
// and the phone unlocked, by day, split at midnight.
func TestScreenTimeCountsTheAppOnScreen(t *testing.T) {
	atMachineTimes(t, screenTimeCountsTheAppOnScreen)
}

func screenTimeCountsTheAppOnScreen(t *testing.T, machine time.Duration) {
	lt, apps := stCoreFrom(t, machine)
	c, calc := lt.c, apps["com.phone.calc"]
	c.setForeground(calc)
	c.clockSkew += 10 * time.Minute
	c.stCount()
	if got := c.stUsed(calc.M.ID); got < 10*time.Minute || got > 11*time.Minute {
		t.Fatalf("10 minutes in front: %v", got)
	}
	c.screen.off = true
	c.stCount()
	c.clockSkew += 5 * time.Minute
	c.stCount()
	c.screen.off = false
	c.keylock = true
	c.clockSkew += 5 * time.Minute
	c.stCount()
	c.keylock = false
	if got := c.stUsed(calc.M.ID); got > 11*time.Minute {
		t.Fatalf("counted with the screen off or locked: %v", got)
	}
	c.setForeground(nil)
	c.clockSkew += time.Hour
	c.stCount()
	if got := c.stUsed(calc.M.ID); got > 11*time.Minute {
		t.Fatalf("counted from the standby screen: %v", got)
	}

	midnight := time.Date(2026, 3, 2, 0, 0, 0, 0, time.Local)
	c.stCredit("com.phone.snake", midnight.Add(-20*time.Minute), midnight.Add(10*time.Minute))
	days := c.screenTime().Days
	if days["2026-03-01"]["com.phone.snake"] != 20*60000 || days["2026-03-02"]["com.phone.snake"] != 10*60000 {
		t.Fatalf("across midnight: %v", days)
	}
	c.saveScreenTime()
	c.stime.w.flush(time.Minute)
	raw, _ := os.ReadFile(c.stPath())
	if !strings.Contains(string(raw), `"com.phone.calc"`) {
		t.Fatalf("not kept: %s", raw)
	}
}

// The tick that saves the time of the app in front does not wait for the
// flash: the file is written off the loop, the saves in their order, and
// Shutdown waits for it. Before, the loop wrote it (four fsyncs), and on
// a busy disk every app and the screen stood still for up to a second.
func TestScreenTimeIsSavedOffTheLoop(t *testing.T) {
	lt, apps := stCore(t)
	c, calc := lt.c, apps["com.phone.calc"]
	held, wrote := make(chan struct{}), make(chan string, 4)
	release := sync.OnceFunc(func() { close(held) })
	saved := writeScreenTime
	writeScreenTime = func(path string, raw []byte, perm fs.FileMode) error {
		<-held
		wrote <- string(raw)
		return saved(path, raw, perm)
	}
	t.Cleanup(func() {
		release()
		c.stime.w.flush(time.Minute)
		writeScreenTime = saved
	})
	c.setForeground(calc)
	c.stCount()
	c.clockSkew += 10 * time.Minute
	ticked := make(chan struct{})
	go func() {
		c.screenTimeTick()
		close(ticked)
	}()
	select {
	case <-ticked:
	case <-time.After(10 * time.Second):
		release()
		<-ticked
		t.Fatal("the tick waited for the screen time's write")
	}
	if c.stime.dirty {
		t.Fatal("the tick did not save the time counted")
	}
	c.screenTime().Limits[calc.M.ID] = 30
	c.saveScreenTime()
	if c.stime.w.flush(0) {
		t.Fatal("nothing is being written")
	}
	release()
	if !c.stime.w.flush(time.Minute) {
		t.Fatal("the writes did not end")
	}
	if first, second := <-wrote, <-wrote; strings.Contains(first, `"limits"`) || !strings.Contains(second, `"limits"`) {
		t.Fatalf("written out of order:\n%s\n%s", first, second)
	}
	var st screenTime
	if _, err := statefile.ReadJSON(c.stPath(), &st); err != nil || st.Limits[calc.M.ID] != 30 || st.Days[day(c.now())][calc.M.ID] < (10*time.Minute).Milliseconds() {
		t.Fatalf("on disk %+v, %v", st, err)
	}
	if !slices.ContainsFunc(c.stopWriters(), func(w stateWriter) bool { return w.name == "screen time" }) {
		t.Fatal("Shutdown does not wait for the screen time's writes")
	}
}

// An app on the screen across midnight keeps every minute: those before it
// go to the day that ended, those after to the new day, whose limit counts
// only these.
func TestScreenTimeAcrossMidnight(t *testing.T) {
	lt, apps := stCore(t)
	c, calc := lt.c, apps["com.phone.calc"]
	late, _ := clockAt(c.now(), "23:55")
	c.clockSkew += late
	before, after := day(c.now()), day(c.now().Add(10*time.Minute))
	c.screenTime().Limits[calc.M.ID] = 15
	c.ChargeScreenTime(calc.M.ID, 12*time.Minute)
	c.setForeground(calc)
	c.clockSkew += 10 * time.Minute
	c.screenTimeTick()
	near := func(ms int64, want time.Duration) bool {
		d := time.Duration(ms) * time.Millisecond
		return d > want-time.Second && d < want+time.Second
	}
	if days := c.screenTime().Days; !near(days[before][calc.M.ID], 17*time.Minute) || !near(days[after][calc.M.ID], 5*time.Minute) {
		t.Fatalf("10 minutes from 23:55: %s %v, %s %v", before, days[before], after, days[after])
	}
	if c.fg != calc || c.held(calc) != "" {
		t.Fatalf("held back on the new day: fg %v, held %q", c.fg, c.held(calc))
	}
}

// The selftest's "screen-use clear" forgets what was counted, every day's,
// and the time the app in front had before it is not counted after.
func TestClearScreenTime(t *testing.T) {
	lt, apps := stCore(t)
	c, calc := lt.c, apps["com.phone.calc"]
	c.setForeground(calc)
	c.clockSkew += 10 * time.Minute
	c.stCount()
	c.stCredit("com.phone.snake", c.now().AddDate(0, 0, -2), c.now().AddDate(0, 0, -2).Add(time.Hour))
	c.clockSkew += 5 * time.Minute
	r := &Runner{C: c, Out: io.Discard}
	if err := r.step("screen-use", "clear"); err != nil {
		t.Fatal(err)
	}
	if err := r.step("screen-use", "com.phone.snake 3"); err != nil {
		t.Fatal(err)
	}
	c.clockSkew += time.Minute
	c.stCount()
	if got := c.stUsed(calc.M.ID); got < time.Minute || got > 2*time.Minute {
		t.Errorf("in front a minute after the clear, counted %v", got)
	}
	if got := c.stUsed("com.phone.snake"); got != 3*time.Minute {
		t.Errorf("charged after the clear %v", got)
	}
	if days := c.screenTime().Days; len(days) != 1 {
		t.Errorf("days kept: %v", days)
	}
}

// Past its limit an app does not open: the system's screen says why and
// gives 15 more minutes (no PIN without minor mode). One in front is moved
// away when its time is up, after a warning five minutes before; the phone
// and Settings have no limit.
func TestLimitHoldsTheAppBack(t *testing.T) { atMachineTimes(t, limitHoldsTheAppBack) }

func limitHoldsTheAppBack(t *testing.T, machine time.Duration) {
	lt, apps := stCoreFrom(t, machine)
	c, calc := lt.c, apps["com.phone.calc"]
	done := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	if c.screenTimeSetting(ui.SettingArgs{Key: ui.SettingScreenLimit, Text: appDialer, Value: 15}, func(err error) {
		if err == nil {
			t.Fatal("a limit for the phone")
		}
	}) != true {
		t.Fatal("not a screen time setting")
	}
	c.screenTimeSetting(ui.SettingArgs{Key: ui.SettingScreenLimit, Text: calc.M.ID, Value: 15}, done)
	c.Launch(calc, "")
	if c.fg != calc {
		t.Fatal("held back before its limit")
	}
	c.clockSkew += 11 * time.Minute
	c.screenTimeTick()
	if c.fg != calc || c.toast == nil || !strings.Contains(c.toast.body, "calc") {
		t.Fatalf("no warning before the limit: %+v", c.toast)
	}
	c.clockSkew += 5 * time.Minute
	c.screenTimeTick()
	if c.fg != nil || c.sysTop() != "sys.held" || c.stime.heldWhy != heldLimit {
		t.Fatalf("still in front past the limit: fg %v, top %q", c.fg, c.sysTop())
	}
	c.sys.stack = c.sys.stack[:1]
	c.Launch(calc, "")
	if c.fg != nil || c.sysTop() != "sys.held" {
		t.Fatal("opened past its limit")
	}
	v := c.sys.top()
	more := v.S.Body[v.indexOf("held-more")]
	c.systemAction(v, &more, more.Actions[0])
	if c.fg != calc || c.held(calc) != "" {
		t.Fatalf("15 more minutes: fg %v, held %q", c.fg, c.held(calc))
	}
	c.clockSkew += 16 * time.Minute
	if c.stCount(); c.held(calc) != heldLimit {
		t.Fatal("the 15 minutes do not end")
	}
	c.Launch(apps[appSettings], "")
	if c.fg != apps[appSettings] {
		t.Fatal("Settings held back")
	}
	c.screenTimeSetting(ui.SettingArgs{Key: ui.SettingScreenLimit, Text: calc.M.ID, Value: 0}, done)
	if c.held(calc) != "" {
		t.Fatal("held back without a limit")
	}
}

// Downtime holds back every app but those allowed then, the phone,
// Settings and an app in a call; started by hand it lasts until its end,
// and it can be put off.
func TestDowntimeHoldsAllButTheAllowed(t *testing.T) {
	lt, apps := stCore(t)
	c := lt.c
	done := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	c.screenTimeSetting(ui.SettingArgs{Key: ui.SettingDowntimeNow, Value: 1}, done)
	for id, want := range map[string]string{"com.phone.calc": heldDowntime, appMessages: "", appDialer: "", appSettings: ""} {
		if got := c.held(apps[id]); got != want {
			t.Errorf("%s: held %q, want %q", id, got, want)
		}
	}
	c.calls = map[string]*callInfo{"v1": {id: "v1", app: apps["com.phone.snake"]}}
	if c.held(apps["com.phone.snake"]) != "" {
		t.Error("an app in a call is held back")
	}
	c.calls = map[string]*callInfo{}
	c.screenTimeSetting(ui.SettingArgs{Key: ui.SettingDowntimeApp, Text: "com.phone.calc", Value: 1}, done)
	if c.held(apps["com.phone.calc"]) != "" {
		t.Error("an app allowed in downtime is held back")
	}
	c.Launch(apps["com.phone.snake"], "")
	v := c.sys.top()
	if c.fg != nil || v.S.ID != "sys.held" {
		t.Fatal("opened in downtime")
	}
	day := v.S.Body[v.indexOf("held-day")]
	c.systemAction(v, &day, day.Actions[0])
	if c.fg != apps["com.phone.snake"] || c.screenTime().Downtime.active(c.now()) {
		t.Fatal("downtime not ended")
	}

	at := func(h, m int) time.Time { return time.Date(2026, 3, 2, h, m, 0, 0, time.Local) }
	d := downtime{On: true, Start: 22 * 60, End: 7 * 60}
	for _, tc := range []struct {
		t    time.Time
		want bool
	}{{at(23, 0), true}, {at(6, 59), true}, {at(7, 0), false}, {at(12, 0), false}, {at(22, 0), true}} {
		if got := d.active(tc.t); got != tc.want {
			t.Errorf("%s: %v", tc.t.Format(time.Kitchen), got)
		}
	}
	if end := d.endsAt(at(23, 0)); !end.Equal(at(31, 0)) {
		t.Errorf("ends at %v", end)
	}
	d.Skip = at(23, 15).UnixMilli()
	if d.active(at(23, 10)) || !d.active(at(23, 20)) {
		t.Error("put off")
	}
}
