package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// standbyRows is settings.get's "standby_apps", a line per app.
func standbyRows(apps []standbyApp) string {
	var out []string
	for _, x := range apps {
		out = append(out, fmt.Sprintf("%s exempt=%v own=%v every=%d jobs=%d location=%v %.1f mAh", x.App, x.Exempt, x.Own, x.EverySec, x.Jobs, x.Location, x.MAhDay))
	}
	return strings.Join(out, "\n")
}

// Settings › Battery › Standby lists the apps deep standby holds back: an
// own connection (a 10-minute heartbeat: 144 wakes a day against the
// push heartbeat's 51, 92.6 more at 0.455 mAh), background jobs (an
// hourly one runs every 90 minutes when it wakes the phone itself; one
// that waits for the charger costs no battery), the location all the
// time; and an exempt app with none of these, to be held back again. An
// app with none is not listed. A heartbeat no shorter than the push
// heartbeat learned costs nothing more.
func TestStandbyApps(t *testing.T) {
	k := newKeepTest(t)
	c := k.c
	k.connect(600)
	weather := &App{M: &Manifest{ID: "com.phone.weather", Name: "Weather", Permissions: []string{ui.PermLocation, ui.PermLocationBackground}}}
	notes := &App{M: &Manifest{ID: "org.example.notes", Name: "Notes"}}
	c.apps = append(c.apps, weather, notes, &App{M: &Manifest{ID: "com.phone.calc", Name: "Calculator"}})
	c.broker.perms[weather.M.ID] = map[string]string{ui.PermLocation: "granted", ui.PermLocationBackground: "granted"}
	c.jobs = []*job{{App: weather.M.ID, ID: "refresh", Every: 60}, {App: weather.M.ID, ID: "cleanup", Every: 24 * 60, Charging: true}}
	c.settings.StandbyExempt = map[string]bool{notes.M.ID: true}
	want := strings.Join([]string{
		"org.example.chat exempt=false own=true every=600 jobs=0 location=false 42.2 mAh",
		"com.phone.weather exempt=false own=false every=0 jobs=2 location=true 7.3 mAh",
		"org.example.notes exempt=true own=false every=0 jobs=0 location=false 0.0 mAh",
	}, "\n")
	if got := standbyRows(c.standbyApps()); got != want {
		t.Fatalf("the apps:\n%s\nwant\n%s", got, want)
	}

	c.keep.pushEvery = 10 * time.Minute
	want = strings.Join([]string{
		"com.phone.weather exempt=false own=false every=0 jobs=2 location=true 7.3 mAh",
		"org.example.chat exempt=false own=true every=600 jobs=0 location=false 0.0 mAh",
		"org.example.notes exempt=true own=false every=0 jobs=0 location=false 0.0 mAh",
	}, "\n")
	if got := standbyRows(c.standbyApps()); got != want {
		t.Fatalf("with a 10-minute push heartbeat:\n%s\nwant\n%s", got, want)
	}
}

// The wakes an app not held back makes on its own, as Settings counts
// them: within the 6 an hour of the system's own wakes, none for a
// heartbeat no shorter than the push heartbeat, a job's at each deadline
// (a period and half of it, at most 30 minutes, late). The simulated day
// of TestDeepStandbyExemptHeartbeats holds the heartbeat's to it.
func TestStandbyWakes(t *testing.T) {
	for _, c := range []struct {
		every time.Duration
		jobs  []time.Duration
		want  string
	}{
		{10 * time.Minute, nil, "92.6"},
		{5 * time.Minute, nil, "92.6"},
		{20 * time.Minute, nil, "20.6"},
		{dayBeat, nil, "0.0"},
		{time.Hour, nil, "0.0"},
		{0, []time.Duration{15 * time.Minute}, "64.0"},
		{0, []time.Duration{time.Hour, 6 * time.Hour}, "19.7"},
		{10 * time.Minute, []time.Duration{time.Hour}, "108.6"},
	} {
		if got := fmt.Sprintf("%.1f", standbyWakes(c.every, dayBeat, c.jobs)); got != c.want {
			t.Errorf("a heartbeat every %s, jobs every %v: %s wakes a day, want %s", c.every, c.jobs, got, c.want)
		}
	}
}

// The exemption's round trip as Settings makes it: settings.set
// app_standby_exempt with the app's ID, answered with the page's apps
// (the app now not held back) and, once the night is measured, its
// wakes an hour.
func TestStandbyAppsInSettings(t *testing.T) {
	c, id := snapCore(t), "test.still"
	settings := &App{M: &Manifest{ID: appSettings, Permissions: []string{ui.PermSystem}}, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = append(c.apps, settings)
	call := func(cap string, args any) ui.Msg {
		t.Helper()
		raw, _ := json.Marshal(args)
		var got *ui.Msg
		c.broker.handleFor(settings, ui.Msg{T: ui.MsgReq, Req: 1, Cap: cap, Args: raw}, func(m ui.Msg, _ []*os.File) { got = &m })
		for end := time.After(10 * time.Second); got == nil; {
			select {
			case f := <-c.Events():
				f()
			case <-end:
				t.Fatal("no answer")
			}
		}
		return *got
	}
	page := func(m ui.Msg) string {
		t.Helper()
		var v struct {
			Apps  []standbyApp `json:"standby_apps"`
			Night *struct {
				WakesHour float64 `json:"wakes_hour"`
			} `json:"standby_budget"`
		}
		if !m.OK || json.Unmarshal(m.Data, &v) != nil {
			t.Fatalf("settings: %+v", m)
		}
		if v.Night != nil {
			return fmt.Sprintf("%s; last night %.1f wakes an hour", standbyRows(v.Apps), v.Night.WakesHour)
		}
		return standbyRows(v.Apps)
	}
	if got := page(call(ui.CapSettingsGet, nil)); got != "" {
		t.Fatalf("no app to hold back: %q", got)
	}
	c.jobs = append(c.jobs, &job{App: id, ID: "sync", Every: 60})
	if got, want := page(call(ui.CapSettingsGet, nil)), "test.still exempt=false own=false every=0 jobs=1 location=false 7.3 mAh"; got != want {
		t.Fatalf("with a job: %q, want %q", got, want)
	}
	if got, want := page(call(ui.CapSettingsSet, ui.SettingArgs{Key: ui.SettingAppStandbyExempt, Value: 1, Text: id})), "test.still exempt=true own=false every=0 jobs=1 location=false 7.3 mAh"; got != want {
		t.Fatalf("exempted: %q, want %q", got, want)
	}
	c.sleep.night = &standbyNight{Hours: 8, Until: time.Now().Add(-time.Hour), MA: 6.1, UseDays: 7.4, AsleepPct: 99.4, WakesHour: 2.5}
	if got, want := page(call(ui.CapSettingsSet, ui.SettingArgs{Key: ui.SettingAppStandbyExempt, Value: 0, Text: id})), "test.still exempt=false own=false every=0 jobs=1 location=false 7.3 mAh; last night 2.5 wakes an hour"; got != want {
		t.Fatalf("held back again: %q, want %q", got, want)
	}
}
