package shell

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// tonightCore is a shell with an update offered and every condition of the
// night's install met but the hour: on the charger, the screen off, no
// call, no alarm, unmetered Wi-Fi (wifi), room for the slots' state. RAUC
// installs at once; installs and restarts count them.
func tonightCore(t *testing.T) (c *Core, wifi *bool, installs, restarts *int) {
	c = updateCore(t, "true")
	c.powerOverride = &Power{Level: 35, Charging: true}
	c.screen.off = true
	c.alarms = &alarmStore{path: filepath.Join(t.TempDir(), "alarms.json")}
	c.apps = []*App{{M: &Manifest{ID: healthApp, Name: "Settings"}}}
	wifi, installs, restarts = new(bool), new(int), new(int)
	*wifi = true
	c.update.unmetered = func(then func(bool)) { then(*wifi) }
	c.update.install = func(string, func(string)) (string, error) {
		*installs++
		return "", os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=b\ngood=a\ntries=3\nbooted=a\n"), 0o644)
	}
	c.update.restart = func() error { (*restarts)++; return nil }
	c.update.offer = &updateOffer{Version: "0.8.0", URL: "http://x/full.raucb"}
	return c, wifi, installs, restarts
}

// clockTo moves the shell's clock to the next hh:mm.
func clockTo(c *Core, hhmm string) {
	now := c.now()
	at, _ := time.Parse("15:04", hhmm)
	next := time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, now.Location())
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	c.SetClockSkew(next.Sub(now))
}

// nightAt moves the clock to hh:mm and runs the update's tick, and what
// it posted.
func nightAt(t *testing.T, c *Core, hhmm string) {
	t.Helper()
	clockTo(c, hhmm)
	c.updateTick()
	pumpUntil(t, c, func() bool { return !c.update.auto.nightBusy && c.update.state != "installing" })
}

func chooseTonight(t *testing.T, c *Core) UpdateStatus {
	t.Helper()
	var st UpdateStatus
	var err error
	c.updateTonight(func(v any, e error) { st, _ = v.(UpdateStatus); err = e })
	if err != nil || !st.InstallTonight || st.NightNote == "" {
		t.Fatalf("install tonight: %v, %+v", err, st)
	}
	return st
}

// weakFor puts the phone on a source the battery discharges on (a
// computer's USB port) for d, as the housekeeping's battery saver sees it.
func weakFor(c *Core, d time.Duration) {
	c.powerOverride = &Power{Level: 35, Charging: true, Plug: true, Draining: true}
	c.checkSaver()
	c.SetClockSkew(d)
	c.checkSaver()
}

// The night's install waits for each of its conditions: the night (2:00
// to 5:00), the charger (one the battery charges on, not a source it has
// discharged on for a minute), the screen off, no call, no alarm within the
// hour, unmetered Wi-Fi, room for the slots' state, a system marked good.
// With all of them it installs, then restarts into the update; never with
// an alarm due within the hour or in a call.
func TestNightInstallConditions(t *testing.T) {
	for _, tc := range []struct {
		name, at, why string
		change        func(t *testing.T, c *Core, wifi *bool)
	}{
		{"evening", "23:00", "", func(*testing.T, *Core, *bool) {}},
		{"morning", "05:00", "", func(*testing.T, *Core, *bool) {}},
		{"not charging", "03:00", nightNotCharging, func(_ *testing.T, c *Core, _ *bool) { c.powerOverride = &Power{Level: 90} }},
		{"weak source", "03:00", nightWeakSource, func(_ *testing.T, c *Core, _ *bool) { weakFor(c, saverWeakAfter) }},
		{"screen on", "03:00", nightScreenOn, func(_ *testing.T, c *Core, _ *bool) { c.screen.off = false }},
		{"call", "03:00", "in a call", func(_ *testing.T, c *Core, _ *bool) { c.calls = map[string]*callInfo{"x": {}} }},
		{"alarm", "03:00", nightAlarm, func(_ *testing.T, c *Core, _ *bool) {
			_, _ = c.alarms.set("com.phone.clock", uiAlarm(c.now().Add(40*time.Minute)), c.now())
		}},
		{"mobile data", "03:00", "not on Wi-Fi", func(_ *testing.T, _ *Core, wifi *bool) { *wifi = false }},
		{"storage", "03:00", "not enough storage", func(t *testing.T, _ *Core, _ *bool) {
			old := slotsFree
			slotsFree = func(string) (uint64, error) { return 1 << 20, nil }
			t.Cleanup(func() { slotsFree = old })
		}},
		{"on trial", "03:00", "not yet marked good", func(_ *testing.T, c *Core, _ *bool) {
			_ = os.WriteFile(filepath.Join(c.update.slots, "boot"), []byte("slot=a\ngood=b\ntries=2\nbooted=a\n"), 0o644)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, wifi, installs, _ := tonightCore(t)
			clockTo(c, "22:00")
			chooseTonight(t, c)
			clockTo(c, tc.at)
			tc.change(t, c, wifi)
			c.updateTick()
			pumpUntil(t, c, func() bool { return !c.update.auto.nightBusy })
			if *installs != 0 || c.update.state != "idle" {
				t.Fatalf("installed at %s: %d installs, %s", tc.at, *installs, c.update.state)
			}
			if p := c.update.auto.Night; p == nil || !strings.Contains(p.Why, tc.why) || tc.why == "" && p.Why != "" {
				t.Fatalf("why %+v, want %q", p, tc.why)
			}
		})
	}

	c, _, installs, restarts := tonightCore(t)
	clockTo(c, "22:00")
	chooseTonight(t, c)
	nightAt(t, c, "03:00")
	if *installs != 1 || c.update.state != "installed" || c.update.auto.Night == nil || !c.update.auto.Night.Installed {
		t.Fatalf("all met: %d installs, %s, %+v", *installs, c.update.state, c.update.auto.Night)
	}
	if st := c.updateStatus(); !st.Tonight || !st.InstallTonight || !st.Automatic {
		t.Fatalf("installed tonight: %+v", st)
	}
	if updateNotice(c) != nil || len(c.notifs) != 0 {
		t.Fatal("a notification at night")
	}
	c.calls = map[string]*callInfo{"x": {}}
	c.updateTick()
	c.calls = nil
	_, _ = c.alarms.set("com.phone.clock", uiAlarm(c.now().Add(30*time.Minute)), c.now())
	c.updateTick()
	if *restarts != 0 {
		t.Fatal("restarted in a call or with an alarm due within the hour")
	}
	c.alarms.list = nil
	c.updateTick()
	if *restarts != 1 || c.update.auto.Night != nil {
		t.Fatalf("not in use: %d restarts, %+v", *restarts, c.update.auto.Night)
	}
}

// Every condition is looked at again right before the install starts:
// one that went while the network was looked at stops it.
func TestNightConditionsLookedAtAgain(t *testing.T) {
	c, _, installs, _ := tonightCore(t)
	clockTo(c, "22:00")
	chooseTonight(t, c)
	c.update.unmetered = func(then func(bool)) {
		c.screen.off = false
		then(true)
	}
	nightAt(t, c, "02:30")
	if *installs != 0 || c.update.auto.Night.Why != nightScreenOn {
		t.Fatalf("%d installs, why %q", *installs, c.update.auto.Night.Why)
	}
}

// The choice outlasts a Shell restart and a reboot (update-auto.json,
// written whole); after the reboot the offer is gone, and the night's look
// fetches it again before installing. Once the phone restarted into it the
// plan is over.
func TestNightChoiceKept(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"version":"0.8.0","url":"full.raucb"}`)
	}))
	defer srv.Close()
	c, _, _, _ := tonightCore(t)
	c.cfg.UpdateURL = srv.URL
	clockTo(c, "22:00")
	chooseTonight(t, c)

	c2, _, installs, restarts := tonightCore(t)
	c2.cfg, c2.update.slots = c.cfg, c.update.slots
	c2.SetClockSkew(c.clockSkew)
	c2.update.offer = nil
	c2.updateTick()
	if st := c2.updateStatus(); !st.InstallTonight || c2.update.auto.Night.Version != "0.8.0" {
		t.Fatalf("after the restart: %+v", st)
	}
	nightAt(t, c2, "02:10")
	if *installs != 1 || c2.update.state != "installed" {
		t.Fatalf("after the reboot: %d installs, %s %s", *installs, c2.update.state, c2.update.err)
	}
	c2.SetClockSkew(nightLook)
	c2.updateTick()
	if *restarts != 1 {
		t.Fatalf("%d restarts", *restarts)
	}

	// Restarted into it some other way (Settings): nothing waits.
	c3, _, _, _ := tonightCore(t)
	c3.update.auto.Night = &nightPlan{Version: "0.8.0", Installed: true}
	c3.saveAutoUpdate()
	c3.update.auto = autoUpdate{}
	c3.updateTick()
	if c3.update.auto.Night != nil {
		t.Fatal("the plan kept with no slot waiting")
	}
}

// The user cancels: nothing installs that night; cancelled while the
// night's install runs, it stops as the user's pause does and does not go
// on by itself.
func TestNightCancel(t *testing.T) {
	c, _, installs, _ := tonightCore(t)
	clockTo(c, "22:00")
	chooseTonight(t, c)
	var st UpdateStatus
	c.updateCancelTonight(func(v any, _ error) { st, _ = v.(UpdateStatus) })
	if st.InstallTonight || st.NightNote != "" {
		t.Fatalf("cancelled: %+v", st)
	}
	var err error
	c.updateCancelTonight(func(_ any, e error) { err = e })
	if err == nil {
		t.Fatal("cancelled twice")
	}
	nightAt(t, c, "03:00")
	if *installs != 0 {
		t.Fatal("installed after the cancel")
	}

	c2 := updateCore(t, filepath.Join(t.TempDir(), "rauc"))
	c2.powerOverride, c2.screen.off = &Power{Level: 35, Charging: true}, true
	c2.update.unmetered = func(then func(bool)) { then(true) }
	calls, _ := stoppableRauc(t, c2, false)
	c2.update.offer = &updateOffer{Version: "0.8.0", URL: "http://x/full.raucb"}
	clockTo(c2, "22:00")
	chooseTonight(t, c2)
	clockTo(c2, "03:00")
	c2.updateTick()
	pumpUntil(t, c2, func() bool { return c2.update.state == "installing" && c2.update.night })
	c2.updateCancelTonight(func(any, error) {})
	pumpUntil(t, c2, func() bool { return c2.update.state != "installing" })
	if st := c2.updateStatus(); st.State != "idle" || !st.PausedByUser || st.InstallTonight {
		t.Fatalf("cancelled while installing: %+v", st)
	}
	for _, d := range []time.Duration{nightLook, time.Hour} {
		c2.SetClockSkew(d)
		c2.updateTick()
	}
	if raw, _ := os.ReadFile(calls); strings.Count(string(raw), "\n") != 1 || c2.update.state != "idle" {
		t.Fatalf("went on after the cancel: %s, rauc ran for %q", c2.update.state, raw)
	}
}

// A night whose conditions never hold is skipped: at its end it is judged,
// and the user is told why once, when the screen next comes on, in
// Settings' name; the next night tries again.
func TestNightSkipped(t *testing.T) {
	c, _, installs, _ := tonightCore(t)
	c.powerOverride = &Power{Level: 90}
	clockTo(c, "22:00")
	chooseTonight(t, c)
	for _, at := range []string{"02:00", "03:30", "04:50"} {
		nightAt(t, c, at)
	}
	if *installs != 0 || updateNotice(c) != nil || c.update.auto.Night.Skipped != "" {
		t.Fatal("judged before the night was over")
	}
	nightAt(t, c, "05:00")
	if p := c.update.auto.Night; p.Skipped != nightNotCharging || p.Told {
		t.Fatalf("judged %+v", p)
	}
	if updateNotice(c) != nil {
		t.Fatal("told with the screen off")
	}
	c.screen.off = false
	nightAt(t, c, "07:10")
	n := updateNotice(c)
	if n == nil || n.Title != tr.T("The update was not installed last night") || n.Body != nightText(nightNotCharging) {
		t.Fatalf("told %+v", n)
	}
	if st := c.updateStatus(); st.NightSkipped != nightText(nightNotCharging) || !st.InstallTonight {
		t.Fatalf("status %+v", st)
	}
	c.notifs = nil
	nightAt(t, c, "07:30")
	r := restarted(t, c, "")
	r.apps, r.screen.off = c.apps, false
	r.SetClockSkew(c.clockSkew + nightLook)
	r.updateTick()
	if updateNotice(c) != nil || updateNotice(r) != nil {
		t.Fatal("told twice")
	}

	c.screen.off, c.powerOverride = true, &Power{Level: 90, Charging: true}
	nightAt(t, c, "02:05")
	if *installs != 1 || c.update.state != "installed" {
		t.Fatalf("the next night: %d installs, %s", *installs, c.update.state)
	}
}

// The night's install stops when the night ends or the charger goes or
// turns too weak, keeping what it wrote; it is judged at the end of the
// night, told in the morning, and goes on the next night, from its
// checkpoint.
func TestNightInstallStops(t *testing.T) {
	for _, tc := range []struct {
		name, stopAt, why string
		change            func(c *Core)
	}{
		{"night over", "05:00", nightOver, func(*Core) {}},
		{"unplugged", "04:00", nightNotCharging, func(c *Core) { c.powerOverride = &Power{Level: 90} }},
		{"weak source", "04:00", nightWeakSource, func(c *Core) { weakFor(c, saverWeakAfter) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := updateCore(t, filepath.Join(t.TempDir(), "rauc"))
			c.powerOverride, c.screen.off = &Power{Level: 35, Charging: true}, true
			c.apps = []*App{{M: &Manifest{ID: healthApp, Name: "Settings"}}}
			c.update.unmetered = func(then func(bool)) { then(true) }
			calls, _ := stoppableRauc(t, c, false)
			c.update.offer = &updateOffer{Version: "0.8.0", URL: "http://x/full.raucb", Delta: &updateDelta{From: "0.7.0", URL: "http://x/delta.raucb"}}
			clockTo(c, "22:00")
			chooseTonight(t, c)
			clockTo(c, "03:00")
			c.updateTick()
			pumpUntil(t, c, func() bool { return c.update.state == "installing" && c.update.night })
			clockTo(c, tc.stopAt)
			tc.change(c)
			c.updateTick()
			pumpUntil(t, c, func() bool { return c.update.state != "installing" })
			if c.update.paused != "" || c.update.auto.Night == nil || c.update.auto.Night.Why != tc.why {
				t.Fatalf("stopped: paused %q, %+v", c.update.paused, c.update.auto.Night)
			}
			nightAt(t, c, "06:00")
			if p := c.update.auto.Night; p.Skipped != tc.why {
				t.Fatalf("judged %+v", p)
			}
			if st := c.updateStatus(); st.NightSkipped != nightText(tc.why) || st.NightSkipped == nightText("") {
				t.Fatalf("Settings says %q", st.NightSkipped)
			}
			c.powerOverride = &Power{Level: 35}
			c.checkSaver()
			c.powerOverride = &Power{Level: 35, Charging: true}
			nightAt(t, c, "02:00")
			pumpUntil(t, c, func() bool { return c.update.state == "installed" })
			raw, _ := os.ReadFile(calls)
			if bundleNames(string(raw)) != "delta.raucb\ndelta.raucb" {
				t.Fatalf("rauc ran for %q", raw)
			}
			if log, _ := os.ReadFile(c.update.deltaLog); !strings.Contains(string(log), "resumed at operation 40") {
				t.Fatalf("did not resume: %s", log)
			}
		})
	}
}

// A night install that fails for good is not tried again that night,
// only the next one.
func TestNightInstallFailed(t *testing.T) {
	c, _, installs, _ := tonightCore(t)
	c.update.install = func(string, func(string)) (string, error) {
		*installs++
		return "LastError: Installation error: Failed updating slot rootfs.1: Slot (1073741824 bytes) is too small for image (1258291200 bytes).\n", errors.New("exit status 1")
	}
	clockTo(c, "22:00")
	chooseTonight(t, c)
	for _, at := range []string{"02:00", "02:30", "04:00"} {
		nightAt(t, c, at)
	}
	if *installs != 1 || c.update.state != "failed" {
		t.Fatalf("%d installs, %s", *installs, c.update.state)
	}
	nightAt(t, c, "02:00")
	if *installs != 2 {
		t.Fatalf("the next night: %d installs", *installs)
	}
}

// The selftest's steps that choose and cancel the install tonight in
// Settings (its "Install tonight" and "Cancel install tonight" in zh-Hans).
const (
	tonightStep       = "type \u4eca\u665a\u5b89\u88c5"
	cancelTonightStep = "type \u53d6\u6d88\u4eca\u665a\u5b89\u88c5"
)

// The selftest's install tonight case up to the charger, started at every
// half hour of a day: its clock steps (clock-at: that time of the day; ota
// clock: the next such time), the choice of tonight and its cancel, on a
// shell off the charger with the screen on, the Shell's first look at the
// night after any of these steps (a loaded run looks late) and after every
// step from then on. Each `ota auto` of the case finds what it waits for,
// and one night is judged skipped: the night after the choice. Started
// after 03:00 the case chose within a night, ota clock 03:00 went a day on,
// and the night chosen in was judged skipped too (a whole run at 03:00
// failed on it).
func TestTonightCaseAtAnyHour(t *testing.T) {
	var steps []string
	for _, l := range strings.Split(selftestCase(t, "ota auto not installing tonight yet: not charging"), "\n") {
		if l == "power 82 charging" {
			break
		}
		if strings.HasPrefix(l, "clock-at ") || strings.HasPrefix(l, "ota clock ") || strings.HasPrefix(l, "ota auto ") || l == tonightStep || l == cancelTonightStep {
			steps = append(steps, l)
		}
	}
	first := slices.IndexFunc(steps, func(s string) bool { return strings.HasPrefix(s, "ota auto ") })
	if first < 0 || !slices.Contains(steps[:first], tonightStep) {
		t.Fatalf("the case chooses tonight before no ota auto step: %q", steps)
	}
	for start := 0; start < 24*60; start += 30 {
		at := fmt.Sprintf("%02d:%02d", start/60, start%60)
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			for late := range first + 1 {
				if why := tonightCaseRun(t, steps, at, late); why != "" {
					t.Errorf("first look after %q: %s", steps[late], why)
				}
			}
		})
	}
}

// tonightCaseRun runs the case's steps from hh:mm, the Shell looking at
// the night after the late-th step and every one after it, and says what
// the case would find wrong ("" for nothing).
func tonightCaseRun(t *testing.T, steps []string, hhmm string, late int) string {
	t.Helper()
	c, _, _, _ := tonightCore(t)
	var logged strings.Builder
	c.log = log.New(&logged, "", 0)
	c.powerOverride, c.screen.off = &Power{Level: 82}, false
	clockTo(c, hhmm)
	looking := false
	for i, s := range steps {
		want, auto := strings.CutPrefix(s, "ota auto ")
		switch {
		case strings.HasPrefix(s, "clock-at "):
			d, err := clockAt(c.now(), strings.TrimPrefix(s, "clock-at "))
			if err != nil {
				t.Fatal(err)
			}
			c.SetClockSkew(d)
		case strings.HasPrefix(s, "ota clock "):
			clockTo(c, strings.TrimPrefix(s, "ota clock "))
		case s == tonightStep:
			chooseTonight(t, c)
		case s == cancelTonightStep:
			c.updateCancelTonight(func(any, error) {})
		}
		if looking = looking || auto || i >= late; looking {
			c.updateTick()
		}
		if auto && !strings.Contains(c.update.auto.last, want) {
			return fmt.Sprintf("%q found %q", s, c.update.auto.last)
		}
	}
	c.updateTick()
	if p := c.update.auto.Night; p == nil || p.Skipped != nightNotCharging || !p.Told {
		return fmt.Sprintf("the night after the choice judged %+v", p)
	}
	if n := strings.Count(logged.String(), "the night's install was skipped"); n != 1 {
		return fmt.Sprintf("%d nights judged skipped", n)
	}
	return ""
}

// The RTC wakes the phone at the start of the night for an install or a
// restart chosen for tonight, not up to a maintenance interval later.
func TestNightWake(t *testing.T) {
	c, _, _, _ := tonightCore(t)
	clockTo(c, "01:50")
	now := c.now()
	if w := c.nextWake(now); !w.Equal(now.Add(maintenance)) {
		t.Fatalf("with nothing for tonight: %s", w)
	}
	c.update.auto.Tonight = true
	if w := c.nextWake(now); !w.Equal(c.atHour(now, nightFrom)) {
		t.Fatalf("with a restart tonight: %s", w)
	}
	c.update.auto.Tonight = false
	chooseTonight(t, c)
	if w := c.nextWake(now); !w.Equal(c.atHour(now, nightFrom)) || w.Sub(now).Round(time.Second) != 10*time.Minute {
		t.Fatalf("with an install tonight: %s", w)
	}
	clockTo(c, "02:20")
	if now := c.now(); !c.nextWake(now).Equal(now.Add(maintenance)) {
		t.Fatalf("within the night: %s", c.nextWake(now))
	}
}
