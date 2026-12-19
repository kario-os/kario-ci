package shell

import (
	"encoding/json"
	"fmt"
	"image"
	"io"
	"io/fs"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	halpower "github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

// saverCore is a Shell on a test's battery, half full, its log in the
// returned buffer.
func saverCore(t *testing.T) (*Core, *syncBuffer) {
	t.Helper()
	c := snapCore(t)
	logged := &syncBuffer{}
	c.log = log.New(logged, "", 0)
	c.SetPower(Power{Level: 50, Plug: true})
	return c, logged
}

// savedSaver is the battery saver's switch as the settings file has it.
func savedSaver(t *testing.T, c *Core) bool {
	t.Helper()
	var s struct {
		On bool `json:"battery_saver"`
	}
	raw, err := os.ReadFile(c.settingsPath())
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	if err != nil {
		t.Fatalf("the settings file: %v", err)
	}
	return s.On
}

// saverParts are the parts of the battery saver that do not show it in
// force as want says.
func saverParts(c *Core, want bool) []string {
	var wrong []string
	check := func(name string, on bool) {
		if on != want {
			wrong = append(wrong, name)
		}
	}
	check("saverOn", c.saverOn())
	check("motion", c.motion() == motionReduced)
	check("screen timeout", c.screenTimeout() == saverScreenOff*time.Second)
	check("settings.get", c.settingsGet()["saver"].(map[string]any)["in_force"] == true)
	return wrong
}

// saverMarks are the status bars that do not mark the battery saver as
// want says.
func saverMarks(c *Core, want bool) []string {
	var wrong []string
	if c.frameStatus().Saver != want {
		wrong = append(wrong, "status bar")
	}
	if strings.Contains(c.statusMarks(0), saverMark) != want {
		wrong = append(wrong, "text status bar")
	}
	return wrong
}

// Manual: on, every part follows it, none of the user's settings is
// written; on external power it is on but not in force, and the status
// bars still mark it (they did not: report 016, a 6T on its USB cable);
// charging from below 90% to 90% turns it off. Before, there was no
// battery saver.
func TestBatterySaverManual(t *testing.T) {
	c, logged := saverCore(t)
	mustSet(t, c, ui.SettingScreenOff, 60)
	before := c.settings
	if wrong := append(saverParts(c, false), saverMarks(c, false)...); len(wrong) > 0 {
		t.Fatalf("in force before it was turned on: %v", wrong)
	}
	mustSet(t, c, ui.SettingBatterySaver, 1)
	if wrong := append(saverParts(c, true), saverMarks(c, true)...); len(wrong) > 0 {
		t.Fatalf("on, these do not follow it: %v", wrong)
	}
	c.SetPower(Power{Level: 50, Charging: true, Plug: true})
	if wrong := saverParts(c, false); len(wrong) > 0 || !c.settings.BatterySaver {
		t.Fatalf("on external power, in force: %v (on: %v)", wrong, c.settings.BatterySaver)
	}
	if wrong := saverMarks(c, true); len(wrong) > 0 {
		t.Fatalf("on external power, waiting, these do not mark it: %v", wrong)
	}
	c.SetPower(Power{Level: 50, Plug: true})
	if wrong := append(saverParts(c, true), saverMarks(c, true)...); len(wrong) > 0 {
		t.Fatalf("unplugged, not back: %v", wrong)
	}
	_ = c.settingsSet(ui.SettingMotion, 2)
	if m := c.motion(); m != motionOff {
		t.Errorf("motion off is reduced: %q", m)
	}
	_ = c.settingsSet(ui.SettingMotion, 0)
	mustSet(t, c, ui.SettingScreenOff, 15)
	if d := c.screenTimeout(); d != 15*time.Second {
		t.Errorf("a timeout under the saver's: %v", d)
	}
	mustSet(t, c, ui.SettingScreenOff, 60)

	c.SetPower(Power{Level: 89, Charging: true, Plug: true})
	c.SetPower(Power{Level: 90, Charging: true, Plug: true})
	if c.settings.BatterySaver {
		t.Fatal("still on, charged to 90%")
	}
	if wrong := saverMarks(c, false); len(wrong) > 0 {
		t.Fatalf("off at 90%%, these still mark it: %v", wrong)
	}
	c.SetPower(Power{Level: 90, Plug: true})
	if wrong := append(saverParts(c, false), saverMarks(c, false)...); len(wrong) > 0 {
		t.Fatalf("off, these did not come back: %v", wrong)
	}
	if after := c.settings; after.ScreenOff != before.ScreenOff || after.Motion != before.Motion || after.RefreshRate != before.RefreshRate {
		t.Errorf("the user's settings changed: %+v, before %+v", after, before)
	}
	// Turned on while charging at 95%, it stays on: the level did not
	// rise to 90% while it was.
	c.SetPower(Power{Level: 95, Charging: true, Plug: true})
	mustSet(t, c, ui.SettingBatterySaver, 1)
	c.SetPower(Power{Level: 96, Charging: true, Plug: true})
	if !c.settings.BatterySaver {
		t.Error("turned on at 95% while charging, it went off")
	}
	c.SetPower(Power{Level: 96, Plug: true})
	mustSet(t, c, ui.SettingBatterySaver, 0)
	for _, line := range []string{"battery saver: on (the user)", "battery saver: in force", "battery saver: not in force (external power)",
		"battery saver: off (charged to 90%)", "battery saver: not in force (off)"} {
		if !strings.Contains(logged.String(), line+"\n") {
			t.Errorf("no %q in the log:\n%s", line, logged.String())
		}
	}
}

// A source weaker than the phone's draw (a computer's USB port: a 6T on a
// laptop's cable drains with the screen on): once the battery has been
// discharging on it for a minute the saver is in force; a charge shorter
// than a minute does not pause it, one of a minute does, and out and into
// a charger it pauses at once. Below the level set it turns on by itself
// there. Before, it stayed paused on any external power.
func TestBatterySaverWeakSource(t *testing.T) {
	c, logged := saverCore(t)
	mustSet(t, c, ui.SettingBatterySaver, 1)
	weak := Power{Level: 50, Charging: true, Plug: true, Draining: true}
	charger := Power{Level: 50, Charging: true, Plug: true}
	after := func(d time.Duration, p Power) {
		t.Helper()
		c.SetPower(p)
		c.SetClockSkew(d)
		c.checkSaver()
	}
	after(saverWeakAfter-time.Second, weak)
	if wrong := saverParts(c, false); len(wrong) > 0 {
		t.Fatalf("discharging on external power for less than a minute, in force: %v", wrong)
	}
	after(time.Second, weak)
	if wrong := append(saverParts(c, true), saverMarks(c, true)...); len(wrong) > 0 {
		t.Fatalf("discharging on external power for a minute, these do not follow it: %v", wrong)
	}
	if !strings.Contains(logged.String(), "battery saver: in force (external power, but the battery discharging)\n") {
		t.Errorf("the log:\n%s", logged.String())
	}
	after(saverWeakAfter-time.Second, charger)
	after(time.Second, weak)
	if !c.saverOn() {
		t.Fatal("paused by a charge of less than a minute")
	}
	after(0, charger)
	after(saverWeakAfter, charger)
	if wrong := saverParts(c, false); len(wrong) > 0 {
		t.Fatalf("charging for a minute, in force: %v", wrong)
	}
	after(0, weak)
	after(saverWeakAfter, weak)
	after(0, Power{Level: 50, Plug: true})
	after(0, charger)
	if c.saverOn() {
		t.Fatal("out of the weak source and into a charger, in force")
	}

	mustSet(t, c, ui.SettingBatterySaver, 0)
	low := Power{Level: 15, Charging: true, Plug: true, Draining: true}
	after(0, low)
	if c.settings.BatterySaver {
		t.Fatal("on by itself at 15%, just plugged in")
	}
	after(saverWeakAfter, low)
	if !c.settings.BatterySaver || !c.saverOn() {
		t.Fatalf("at 15%%, discharging on external power for a minute: on %v, in force %v", c.settings.BatterySaver, c.saverOn())
	}
	mustSet(t, c, ui.SettingBatterySaver, 0)
	after(saverWeakAfter, Power{Level: 14, Charging: true, Plug: true, Draining: true})
	if c.settings.BatterySaver {
		t.Fatal("turned off at 15% on the weak source, on again at 14%")
	}
}

// The battery saver's mark in pixel snapshots of phone-paint (built here:
// make paint; skipped without it), through the frames and their patches:
// on, the status bar's battery turns the warning colour (warm in every
// theme) and nothing else changes, off external power and on it alike. On
// external power nothing changed before.
func TestBatterySaverMarkOnPhonePaint(t *testing.T) {
	dev, _ := DeviceByID("bar-t9")
	c, g, snaps := paintCore(t, prebuilt.Paint(t), dev)
	status, _ := paintBars(t)
	bar := int(math.Ceil(status * dev.Scale))
	shot := func(name string) image.Image {
		t.Helper()
		c.Render()
		if err := g.Snap(name); err != nil {
			t.Fatal(err)
		}
		img, err := readPNG(filepath.Join(snaps, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	for _, plugged := range []bool{false, true} {
		what := fmt.Sprintf("battery-saver-plugged-%v", plugged)
		c.SetPower(Power{Level: 50, Charging: plugged, Plug: true})
		mustSet(t, c, ui.SettingBatterySaver, 0)
		off := shot(what + "-off")
		mustSet(t, c, ui.SettingBatterySaver, 1)
		on := shot(what + "-on")
		solid := 0
		r := off.Bounds()
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				r0, g0, b0, _ := off.At(x, y).RGBA()
				r1, g1, b1, _ := on.At(x, y).RGBA()
				if r0 == r1 && g0 == g1 && b0 == b1 {
					continue
				}
				if y >= bar || x < r.Dx()/2 || r1 <= b1 {
					t.Fatalf("%s: (%d, %d) is %v, not the warning colour of the status bar's battery", what, x, y, on.At(x, y))
				}
				if (r1>>8)-(b1>>8) >= 0x80 {
					solid++
				}
			}
		}
		if solid < 100 {
			t.Errorf("%s: %d pixels of the battery in the warning colour", what, solid)
		}
	}
	mustSet(t, c, ui.SettingBatterySaver, 0)
}

// Automatic: on at the level set (15% by default), once a discharge:
// turned off below it, it stays off until the phone is charged, a Shell
// started again included; 0 never.
func TestBatterySaverTurnsOnByItself(t *testing.T) {
	c, logged := saverCore(t)
	if c.settings.BatterySaverAt != 15 {
		t.Fatalf("the default level: %d", c.settings.BatterySaverAt)
	}
	c.SetPower(Power{Level: 16})
	if c.saverOn() {
		t.Fatal("on at 16%")
	}
	c.SetPower(Power{Level: 15})
	if !c.saverOn() || !c.settings.BatterySaver {
		t.Fatal("not on at 15%")
	}
	if c.toast == nil || c.toast.body != tr.T("Battery saver on: battery at %d%%", 15) {
		t.Errorf("the toast: %+v", c.toast)
	}
	if !strings.Contains(logged.String(), "battery saver: on by itself (battery at 15%, set to turn on at 15%)\n") {
		t.Errorf("the log:\n%s", logged.String())
	}
	mustSet(t, c, ui.SettingBatterySaver, 0)
	c.SetPower(Power{Level: 14})
	if c.saverOn() {
		t.Fatal("turned off at 15%, on again at 14%")
	}
	c.settings = defaultSettings()
	c.loadSettings()
	c.SetPower(Power{Level: 13})
	if c.saverOn() {
		t.Fatal("on again after a restart")
	}
	c.SetPower(Power{Level: 13, Charging: true})
	c.SetPower(Power{Level: 13})
	if !c.saverOn() {
		t.Fatal("charged, unplugged at 13%, not on")
	}

	if err := c.settingsSet(ui.SettingBatterySaverAt, 7); err == nil {
		t.Error("7% taken")
	}
	if err := c.settingsSet(ui.SettingBatterySaverAt, 10.5); err == nil {
		t.Error("10.5% taken")
	}
	mustSet(t, c, ui.SettingBatterySaverAt, 0)
	mustSet(t, c, ui.SettingBatterySaver, 0)
	c.SetPower(Power{Level: 5, Charging: true})
	c.SetPower(Power{Level: 5})
	if c.saverOn() {
		t.Fatal("on by itself, set to never")
	}
	mustSet(t, c, ui.SettingBatterySaverAt, 30)
	if !c.saverOn() {
		t.Fatal("set to 30% at 5%, not on")
	}
	if v := c.settingsGet()["saver"].(map[string]any); v["at"] != 30 || v["on"] != true {
		t.Errorf("settings.get: %v", v)
	}
}

// Right after the boot a QCM6490 phone's battery does not answer for a
// few seconds (hal/power's Supply.NotReady): the battery saver does not
// turn on by itself on such a read, one at 10% whose charger's online did
// not answer included (whether the phone charges is not known); once the
// battery answers, 10% on the charger keeps it off and 10% off the charger
// turns it on as before. The log says once that the battery does not
// answer yet and once that it answers. Before, the read at 10% turned it
// on at the boot, with its toast and notice, on a phone on its charger.
func TestTheBatterySaverWaitsForTheBatteryToAnswer(t *testing.T) {
	c := snapCore(t)
	logged := &syncBuffer{}
	c.log = log.New(logged, "", 0)
	set := battmgrStandIn(t)
	c.toast = nil
	for _, s := range []halpower.Supply{{NotReady: true}, {Level: 10, NotReady: true}} {
		set(s)
		c.checkSaver()
		c.checkCharger()
		if c.settings.BatterySaver || c.settings.BatterySaverFired || c.toast != nil {
			t.Fatalf("%+v: on %v, turned on by itself %v, toast %+v", s, c.settings.BatterySaver, c.settings.BatterySaverFired, c.toast)
		}
	}
	set(halpower.Supply{Level: 10, Charging: true, Plug: true, Source: halpower.USB})
	c.checkCharger()
	c.checkSaver()
	if c.settings.BatterySaver {
		t.Fatal("on at 10% on the charger")
	}
	set(halpower.Supply{Level: 10, Plug: true})
	c.checkCharger()
	if !c.settings.BatterySaver || !c.saverOn() {
		t.Fatal("off the charger at 10%, not on by itself")
	}
	for _, line := range []string{"power: the battery does not answer yet: nothing turns on its level until it does\n",
		"power: the battery answers: 10%, on external power\n"} {
		if n := strings.Count(logged.String(), line); n != 1 {
			t.Errorf("%q %d times in the log:\n%s", line, n, logged.String())
		}
	}
}

// The user turning the battery saver off before the battery has answered
// does not turn it off below its level (there is no level yet): once the
// battery answers at 50% off the charger and falls to 15%, it turns on by
// itself. Before, the read's 0% counted as below 15%, so it did not turn
// on by itself again until the phone had been charged.
func TestTurningTheSaverOffBeforeTheBatteryAnswers(t *testing.T) {
	c := snapCore(t)
	set := battmgrStandIn(t)
	mustSet(t, c, ui.SettingBatterySaver, 1)
	mustSet(t, c, ui.SettingBatterySaver, 0)
	if c.settings.BatterySaverFired {
		t.Fatal("turned off before the battery answered: taken for turned off below its level")
	}
	for _, level := range []int{50, 15} {
		set(halpower.Supply{Level: level, Plug: true})
		c.checkSaver()
	}
	if !c.settings.BatterySaver {
		t.Fatal("at 15% off the charger, not on by itself")
	}
}

// The battery saver turning on by itself at its level, and the charger
// taking it back (that turn forgotten as it comes in, the saver off at
// 90%), go on without waiting for the flash: those writes go off the
// loop, and a setting the user changes meanwhile is written after them,
// never overtaken by the older settings. Before, each wrote the settings
// on the loop, for nobody (TestTheLoopWaitsForTheFlashOnlyForTheUser).
func TestTheBatterySaverTurnsWithoutWaitingForTheFlash(t *testing.T) {
	c, _ := saverCore(t)
	held, wrote := make(chan struct{}), make(chan string, 8)
	release := sync.OnceFunc(func() { close(held) })
	saved := writeSettings
	writeSettings = func(path string, raw []byte, perm fs.FileMode) error {
		<-held
		wrote <- string(raw)
		return saved(path, raw, perm)
	}
	t.Cleanup(func() {
		release()
		writeSettings = saved
	})
	turns := []struct {
		name      string
		p         Power
		on, fired bool
	}{
		{"on by itself at its level", Power{Level: saverAtDefault}, true, true},
		{"its turn forgotten on the charger", Power{Level: saverAtDefault, Charging: true}, true, false},
		{"off, charged to 90%", Power{Level: saverOffAt, Charging: true}, false, false},
	}
	for _, turn := range turns {
		turned := make(chan struct{})
		go func() {
			c.SetPower(turn.p)
			close(turned)
		}()
		select {
		case <-turned:
		case <-time.After(10 * time.Second):
			release()
			<-turned
			t.Fatalf("%s: the saver waited for the settings' write", turn.name)
		}
		if s := c.settings; s.BatterySaver != turn.on || s.BatterySaverFired != turn.fired {
			t.Fatalf("%s: the saver on %v, turned on by itself since the last charge %v", turn.name, s.BatterySaver, s.BatterySaverFired)
		}
	}
	time.AfterFunc(100*time.Millisecond, release)
	mustSet(t, c, ui.SettingBatterySaverAt, 10)
	if !c.settingsW.flush(raceScale * time.Minute) {
		t.Fatal("the settings' writes did not end")
	}
	close(wrote)
	var writes []string
	for w := range wrote {
		writes = append(writes, w)
	}
	user := `"battery_saver_at": 10`
	inOrder := len(writes) == len(turns)+1 && strings.Contains(writes[len(turns)], user)
	for i, turn := range turns {
		inOrder = inOrder && !strings.Contains(writes[i], user) &&
			strings.Contains(writes[i], `"battery_saver": true`) == turn.on && strings.Contains(writes[i], `"battery_saver_fired": true`) == turn.fired
	}
	if !inOrder {
		t.Fatalf("written out of order:\n%s", strings.Join(writes, "\n"))
	}
	var s sysSettings
	if _, err := statefile.ReadJSON(c.settingsPath(), &s); err != nil || s.BatterySaver || s.BatterySaverFired || s.BatterySaverAt != 10 {
		t.Fatalf("on the disk %+v, %v", s, err)
	}
}

// Jobs: an app's job out of the front and the contacts sync wait, and
// their deadlines wake nothing; the family check runs; the app in front
// gets its own. Leaving the saver runs what waited.
func TestBatterySaverDefersJobs(t *testing.T) {
	c, _ := saverCore(t)
	now := c.now()
	c.jobs = []*job{
		{App: "com.example.mail", ID: "sync", Every: 15, Next: now.Add(-time.Hour)},
		{App: "com.example.news", ID: "fetch", Every: 15, Next: now.Add(-time.Hour)},
		{App: systemJob, ID: accountJob, Every: 60, Next: now.Add(-2 * time.Hour)},
		{App: systemJob, ID: familyJob, Every: 60, Next: now.Add(-2 * time.Hour)},
	}
	mustSet(t, c, ui.SettingBatterySaver, 1)
	c.fg = &App{M: &Manifest{ID: "com.example.news"}}
	c.runJobs()
	c.fg = nil
	for _, j := range []struct {
		app, id string
		runs    int
	}{{"com.example.mail", "sync", 0}, {"com.example.news", "fetch", 1}, {systemJob, accountJob, 0}, {systemJob, familyJob, 1}} {
		if runs, _ := c.JobRuns(j.app, j.id); runs != j.runs {
			t.Errorf("%s %s: %d runs, want %d", j.app, j.id, runs, j.runs)
		}
	}
	if why := c.JobHeld("com.example.mail", "sync"); why != "battery saver" {
		t.Errorf("held for %q", why)
	}
	if wake := c.nextWake(now); !wake.After(now.Add(time.Minute)) {
		t.Fatalf("the phone wakes at %v for jobs the saver holds", wake)
	}
	mustSet(t, c, ui.SettingBatterySaver, 0)
	c.runJobs()
	for _, j := range [][2]string{{"com.example.mail", "sync"}, {systemJob, accountJob}} {
		if runs, _ := c.JobRuns(j[0], j[1]); runs != 1 {
			t.Errorf("%s %s after the saver: %d runs", j[0], j[1], runs)
		}
	}
}

// An app's own connection: the system wakes for its heartbeat at twice
// its interval, half as many times an hour; the app in front keeps its
// own.
func TestBatterySaverKeepalive(t *testing.T) {
	c, _ := saverCore(t)
	chat := &App{M: &Manifest{ID: "com.example.chat"}, running: true, ready: true, out: make(chan outbound, 8)}
	c.apps = append(c.apps, chat)
	now := c.now()
	k := &keepConn{beat: push.Beat{Every: 10 * time.Minute, Last: now}}
	c.keep.conns = map[string]*keepConn{chat.M.ID: k}
	if got := c.keepaliveNextWake(); !got.Equal(now.Add(10 * time.Minute)) {
		t.Fatalf("without the saver: %v", got.Sub(now))
	}
	mustSet(t, c, ui.SettingBatterySaver, 1)
	if got := c.keepaliveNextWake(); !got.Equal(now.Add(20 * time.Minute)) {
		t.Fatalf("with the saver: %v", got.Sub(now))
	}
	if left := c.ownBudget(chat.M.ID).Left(now); left != 3 {
		t.Fatalf("with the saver: %d wakes an hour", left)
	}
	k.beat.Last = now.Add(-15 * time.Minute)
	c.keepaliveTick()
	if !k.beat.Last.Equal(now.Add(-15 * time.Minute)) {
		t.Fatal("woke for a heartbeat 15 minutes on, every 10 minutes, with the saver")
	}
	c.fg = chat
	c.keepaliveTick()
	c.fg = nil
	if k.beat.Last.Before(now) {
		t.Fatal("the app in front did not get its heartbeat")
	}
	mustSet(t, c, ui.SettingBatterySaver, 0)
	if left := c.ownBudget(chat.M.ID).Left(now); left != 6 {
		t.Fatalf("after the saver: %d wakes an hour", left)
	}
}

// Location: an app allowed it all the time gets none out of the
// foreground, and says why; its watch pauses and it may freeze. Leaving
// the saver wakes it, and the watch goes on. The app in front still has
// it; one never allowed it all the time hears the usual reason.
func TestBatterySaverLocation(t *testing.T) {
	maps, fg, other := locApp("com.example.maps"), locApp("com.example.fg"), locApp("com.example.other")
	maps.M.Permissions = append(maps.M.Permissions, ui.PermLocationBackground)
	maps.M.Background = []string{"location"}
	lt := newLocTest(t, maps, fg, other)
	c := lt.c
	lt.grant(maps, "granted")
	c.broker.perms[maps.M.ID][ui.PermLocationBackground] = "granted"
	lt.grant(other, "granted")
	c.setForeground(maps)
	lt.req(maps, ui.CapLocationWatch, nil)
	lt.reply(maps)
	lt.pump("the receiver on", lt.gnss.on.Load)
	c.setForeground(fg)
	w := c.loc.watches[maps]
	if !c.locActive(w) || !c.runsInBackground(maps) {
		t.Fatal("not watching in the background before the saver")
	}
	if err := c.setSaver(ui.SettingBatterySaver, 1); err != nil || !c.saverOn() {
		t.Fatalf("on: %v", err)
	}
	if c.locActive(w) || c.runsInBackground(maps) {
		t.Fatal("watching in the background with the saver")
	}
	lt.req(maps, ui.CapLocationGet, nil)
	if r := lt.reply(maps); r.Err != ui.ErrLocationSaver {
		t.Fatalf("a get in the background: %+v", r)
	}
	if err := c.locRefused(other, ui.CapLocationGet, other.M.ID); err == nil || err.Error() != ui.ErrLocationBackground {
		t.Fatalf("never allowed all the time: %v", err)
	}
	maps.frozen = true
	if err := c.setSaver(ui.SettingBatterySaver, 0); err != nil {
		t.Fatal(err)
	}
	if maps.frozen || !c.locActive(w) || !c.runsInBackground(maps) {
		t.Fatalf("after the saver: frozen %v, watching %v", maps.frozen, c.locActive(w))
	}
	_ = c.setSaver(ui.SettingBatterySaver, 1)
	c.setForeground(maps)
	if err := c.locCheck(maps, maps.M.ID); err != nil {
		t.Fatalf("in front, with the saver: %v", err)
	}
}

// The automatic system update, an update offered: with the saver in force
// it neither checks nor downloads, an hour later neither; it checks and
// installs in the tick after the saver goes off or the phone is plugged
// in, not autoUpdateRetry after it last looked.
func TestBatterySaverHoldsAutoUpdate(t *testing.T) {
	for _, end := range []struct {
		name string
		do   func(c *Core)
	}{
		{"off", func(c *Core) { _ = c.setSaver(ui.SettingBatterySaver, 0) }},
		{"charging", func(c *Core) { c.SetPower(Power{Level: 82, Charging: true}) }},
	} {
		t.Run(end.name, func(t *testing.T) {
			var checks, downloads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/phone.raucb" {
					downloads.Add(1)
					fmt.Fprint(w, "the bundle")
					return
				}
				checks.Add(1)
				fmt.Fprint(w, `{"version":"9.0.0","url":"phone.raucb"}`)
			}))
			defer srv.Close()
			c := updateCore(t, "true")
			c.cfg.UpdateURL, c.settings.AutoSystemUpdate = srv.URL, true
			c.update.unmetered = func(then func(bool)) { then(true) }
			c.update.install = func(url string, _ func(string)) (string, error) {
				if resp, err := http.Get(url); err == nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				}
				return "", os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=b\ngood=a\ntries=3\nbooted=a\n"), 0o644)
			}
			if err := c.setSaver(ui.SettingBatterySaver, 1); err != nil || !c.saverOn() {
				t.Fatalf("on: %v", err)
			}
			for _, skew := range []time.Duration{0, autoUpdateRetry} {
				c.SetClockSkew(skew)
				c.updateTick()
				pumpUntil(t, c, func() bool { return !c.update.auto.busy })
			}
			if checks.Load() != 0 || downloads.Load() != 0 || c.update.state != "idle" || c.update.auto.last != "not now: "+saverWhy {
				t.Fatalf("with the saver: %d checks, %d downloads, %s, %q", checks.Load(), downloads.Load(), c.update.state, c.update.auto.last)
			}
			end.do(c)
			c.updateTick()
			pumpUntil(t, c, func() bool { return c.update.state == "installed" })
			if checks.Load() != 1 || downloads.Load() != 1 || !c.updateStatus().Automatic {
				t.Fatalf("after the saver: %d checks, %d downloads", checks.Load(), downloads.Load())
			}
		})
	}
}

// An automatic install the saver comes on during stops where it goes on
// from, paused, and says why; it stays paused while the saver is in force
// and goes on in the tick after it ends, the incremental bundle resuming.
func TestBatterySaverPausesAutoInstall(t *testing.T) {
	c := updateCore(t, filepath.Join(t.TempDir(), "rauc"))
	c.settings.AutoSystemUpdate, c.cfg.UpdateURL = true, "http://x"
	c.update.unmetered = func(then func(bool)) { then(true) }
	calls, _ := stoppableRauc(t, c, false)
	c.update.offer = &updateOffer{Version: "0.8.0", URL: "http://x/full.raucb", Delta: &updateDelta{From: "0.7.0", URL: "http://x/delta.raucb"}}
	c.startInstall(nil)
	c.updateTick()
	if c.update.stopping != "" {
		t.Fatal("stopped without the saver")
	}
	if err := c.setSaver(ui.SettingBatterySaver, 1); err != nil {
		t.Fatal(err)
	}
	c.updateTick()
	pumpUntil(t, c, func() bool { return c.update.state != "installing" })
	st := c.updateStatus()
	if c.update.paused != saverWhy || st.Paused != pauseText(saverWhy) || st.PausedByUser || st.Available == nil {
		t.Fatalf("with the saver: %+v (paused %q)", st, c.update.paused)
	}
	c.SetClockSkew(autoPauseCheck)
	c.updateTick()
	pumpUntil(t, c, func() bool { return !c.update.auto.busy })
	if c.update.state != "idle" || c.update.paused != saverWhy {
		t.Fatalf("went on with the saver in force: %s, %q", c.update.state, c.update.paused)
	}
	if err := c.setSaver(ui.SettingBatterySaver, 0); err != nil {
		t.Fatal(err)
	}
	c.updateTick()
	pumpUntil(t, c, func() bool { return c.update.state == "installed" })
	raw, _ := os.ReadFile(calls)
	if ran := strings.Fields(string(raw)); len(ran) != 2 || path.Base(ran[0]) != "delta.raucb" || path.Base(ran[1]) != "delta.raucb" {
		t.Fatalf("rauc ran for %q", raw)
	}
}

// What the user installs (Settings' "Install") goes on with the saver in
// force: the saver is one of automatic updates' conditions.
func TestBatterySaverLetsTheUserInstall(t *testing.T) {
	c := updateCore(t, filepath.Join(t.TempDir(), "rauc"))
	c.settings.AutoSystemUpdate, c.cfg.UpdateURL = true, "http://x"
	c.update.unmetered = func(then func(bool)) { then(true) }
	stoppableRauc(t, c, false)
	if err := c.setSaver(ui.SettingBatterySaver, 1); err != nil || !c.saverOn() {
		t.Fatalf("on: %v", err)
	}
	c.update.offer = &updateOffer{Version: "0.8.0", URL: "http://x/full.raucb", Delta: &updateDelta{From: "0.7.0", URL: "http://x/delta.raucb"}}
	c.startInstall(func(any, error) {})
	for range 3 {
		c.SetClockSkew(autoWatchNetwork + updateStopGrace)
		c.updateTick()
	}
	if c.update.stopping != "" || c.update.state != "installing" {
		t.Fatalf("the user's install with the saver: %s, stopping %q", c.update.state, c.update.stopping)
	}
	if _, err := os.Stat(c.update.stopFile); err == nil {
		t.Fatal("asked the user's install to stop")
	}
	_ = c.update.cutStream()
	pumpUntil(t, c, func() bool { return c.update.state != "installing" || !c.update.retryAt.IsZero() })
}

// Photo grids: with the saver in force the loader makes the thumbnails the
// frame shows (the user opened the grid), none ahead of the focus; once it
// ends, the next frame has those ahead made too.
func TestBatterySaverHoldsThumbnailsAhead(t *testing.T) {
	c := loopCore(t, t.TempDir())
	grid := photoGrid(t, c, 3*30)
	kept := func() int {
		c.thumbs.mu.Lock()
		defer c.thumbs.mu.Unlock()
		return len(c.thumbs.kept)
	}
	if err := c.onLoop(func() error {
		c.SetPower(Power{Level: 50})
		return c.setSaver(ui.SettingBatterySaver, 1)
	}); err != nil {
		t.Fatal(err)
	}
	frameNow(c, func() { c.sys.stack = append(c.sys.stack, grid) })
	have, shown := gridPixels(settledFrame(t, c))
	if have != shown || kept() != shown {
		t.Fatalf("with the saver: %d of %d shown tiles with pixels, %d made", have, shown, kept())
	}
	if err := c.onLoop(func() error { return c.setSaver(ui.SettingBatterySaver, 0) }); err != nil {
		t.Fatal(err)
	}
	settledFrame(t, c)
	if n := kept(); n != shown+3*aheadRows {
		t.Fatalf("after the saver: %d made, want %d shown and %d ahead", n, shown, 3*aheadRows)
	}
}

// The store's update check and its takedown list are two of its jobs
// (apps/store): with the saver in force and the store not in front,
// neither runs nor wakes the phone; the store in front gets its own;
// plugged in, the saver is not in force and the update check runs.
func TestBatterySaverHoldsTheStore(t *testing.T) {
	c, _ := saverCore(t)
	now := c.now()
	c.jobs = []*job{
		{App: "com.phone.store", ID: "revocations", Every: 6 * 60, Next: now.Add(-time.Hour)},
		{App: "com.phone.store", ID: "updates", Every: 6 * 60, Charging: true, Unmetered: true, Next: now.Add(-time.Hour)},
	}
	c.radios.meter.now, c.radios.meter.at = netNow{Kind: netWifi, SSID: "Home-Fibre"}, now
	mustSet(t, c, ui.SettingBatterySaver, 1)
	c.runJobs()
	for _, id := range []string{"revocations", "updates"} {
		if runs, _ := c.JobRuns("com.phone.store", id); runs != 0 {
			t.Errorf("%s ran with the saver", id)
		}
	}
	if why := c.JobHeld("com.phone.store", "revocations"); why != saverWhy {
		t.Errorf("revocations held for %q", why)
	}
	if wake := c.nextWake(now); !wake.After(now.Add(time.Minute)) {
		t.Fatalf("the phone wakes at %v for the store's jobs", wake)
	}
	c.fg = &App{M: &Manifest{ID: "com.phone.store"}}
	c.runJobs()
	c.fg = nil
	if runs, _ := c.JobRuns("com.phone.store", "revocations"); runs != 1 {
		t.Errorf("the store in front: revocations ran %d times", runs)
	}
	c.radios.meter.at = c.now()
	c.SetPower(Power{Level: 50, Charging: true, Plug: true})
	if c.saverOn() {
		t.Fatal("in force on the charger")
	}
	if runs, _ := c.JobRuns("com.phone.store", "updates"); runs != 1 {
		t.Errorf("on the charger: updates ran %d times (held: %q)", runs, c.JobHeld("com.phone.store", "updates"))
	}
}

// Turned on by itself it leaves a notice in Settings' name besides the
// toast: what waits, Turn off, opening Settings › Battery. A state, not
// news: no banner, the screen left off, nothing unread (the light). It
// stays while the switch is on, on external power too, and goes with
// it, charged to 90% or switched off; Turn off is the user's switch (not
// on again by itself at 14%). The user's own switch leaves none. Before,
// only the toast.
func TestBatterySaverNotice(t *testing.T) {
	c, _ := saverCore(t)
	settings := &App{M: &Manifest{ID: healthApp, Name: "Settings"}}
	c.apps = append(c.apps, settings)
	notice := func() *notif {
		for _, n := range c.notifs {
			if n.app == settings && n.n.ID == ui.NotifBatterySaver {
				return n
			}
		}
		return nil
	}
	mustSet(t, c, ui.SettingBatterySaver, 1)
	if notice() != nil {
		t.Fatal("a notice for the user's own switch")
	}
	mustSet(t, c, ui.SettingBatterySaver, 0)

	c.screenOff("test")
	c.SetPower(Power{Level: 15})
	n := notice()
	if n == nil {
		t.Fatal("on by itself at 15%: no notice")
	}
	if !n.ongoing || !n.seen || c.banner != nil || c.unseen() != 0 || c.unread(settings) != 0 || !c.ScreenOff() {
		t.Errorf("the notice alerts: ongoing %v, seen %v, banner %+v, unseen %d, unread %d, screen off %v",
			n.ongoing, n.seen, c.banner, c.unseen(), c.unread(settings), c.ScreenOff())
	}
	body := tr.T("The battery was at %d%%. Until it ends, apps' background jobs and location, automatic updates and thumbnails made ahead wait, and the screen goes off sooner. It turns off once charging reaches %d%%.", 15, saverOffAt)
	if n.n.Title != tr.T("Battery saver on") || n.n.Body != body ||
		len(n.n.Actions) != 1 || n.n.Actions[0].ID != "off" || n.n.Actions[0].Label != tr.T("Turn off") {
		t.Errorf("the notice: %+v", n.n)
	}
	if lines := c.idleNotifLines(); len(lines) != 1 || lines[0] != tr.T("%s: %s", "Settings", tr.T("Battery saver on")) {
		t.Errorf("the standby screen: %q", lines)
	}

	c.SetPower(Power{Level: 89, Charging: true})
	if notice() == nil {
		t.Fatal("gone on external power, the switch still on")
	}
	c.SetPower(Power{Level: 90, Charging: true})
	if notice() != nil {
		t.Fatal("still up, the saver off at 90%")
	}

	c.SetPower(Power{Level: 15})
	if notice() == nil {
		t.Fatal("on by itself again after charging: no notice")
	}
	mustSet(t, c, ui.SettingBatterySaver, 0)
	if notice() != nil {
		t.Fatal("still up, switched off in Settings")
	}

	c.SetPower(Power{Level: 15, Charging: true})
	c.SetPower(Power{Level: 15})
	if n = notice(); n == nil {
		t.Fatal("on by itself a third time: no notice")
	}
	c.sendNotifAction(n, "off", "")
	if c.settings.BatterySaver || c.saverOn() || notice() != nil {
		t.Fatalf("Turn off: on %v, in force %v, the notice up %v", c.settings.BatterySaver, c.saverOn(), notice() != nil)
	}
	if savedSaver(t, c) {
		t.Fatal("Turn off: the settings file still has the saver on (back at the next start of the Shell)")
	}
	if c.toast == nil || c.toast.body != tr.T("Battery saver off") {
		t.Errorf("Turn off: the toast %+v", c.toast)
	}
	c.SetPower(Power{Level: 14})
	if c.settings.BatterySaver || notice() != nil {
		t.Error("turned off from its notice at 15%, on again at 14%")
	}
}
