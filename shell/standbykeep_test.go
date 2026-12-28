package shell

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/ui"
)

// exempt makes the app "Not held back in standby" through settings.set.
func exempt(t *testing.T, c *Core, id string, on bool) {
	t.Helper()
	v := 0.0
	if on {
		v = 1
	}
	if ok, err := c.standbySetting(ui.SettingArgs{Key: ui.SettingAppStandbyExempt, Value: v, Text: id}); !ok || err != nil {
		t.Fatalf("%s %s %v: %v %v", ui.SettingAppStandbyExempt, id, on, ok, err)
	}
}

// An app exempted from deep standby keeps today's rule there: the system
// wakes for its 10-minute heartbeat at each deadline, at most 6 times an
// hour, pushd's keep-alive riding those wakes; with the hour's wakes used
// up, the heartbeat waits for the push heartbeat. It gets about as many
// heartbeats as in light standby (Developer options' "No deep standby").
// Settings › Battery › Standby's estimate of the wakes this costs is on
// the high side of the day's: held back it wakes for the push heartbeats
// alone (TestDeepStandbyOwnHeartbeats).
func TestDeepStandbyExemptHeartbeats(t *testing.T) {
	light := runBeatDay(t, func(k *keepTest) {
		k.c.settings.DeveloperMode, k.c.settings.NoDeepStandby = true, true
	})
	deep := runBeatDay(t, func(k *keepTest) { exempt(t, k.c, k.a.M.ID, true) })
	if light.phase != standbyLight || deep.phase != standbyDeep {
		t.Fatalf("the days ended in %s and %s standby", light.phase, deep.phase)
	}
	for _, d := range []*beatDay{light, deep} {
		t.Logf("%s standby: %d wakes in a day (%d the push heartbeat's, %d the RTC's); the app's heartbeats: %d (%d of its own, %d riding), at most %s apart",
			d.phase, len(d.wakes), d.count("heartbeat"), d.count("rtc"), len(d.beats), d.use.Own, d.use.Shared, d.longestGap().Round(time.Second))
	}
	if own := deep.use.Own; own < 18*keepaliveOwnPerHour || own > 24*keepaliveOwnPerHour || deep.count("rtc") != own {
		t.Errorf("exempt: %d wakes of its own in a day and %d RTC wakes, want as many, %d to %d", own, deep.count("rtc"), 18*keepaliveOwnPerHour, 24*keepaliveOwnPerHour)
	}
	if len(deep.beats) < len(light.beats)*9/10 || deep.longestGap() > dayBeat+push.KeepaliveSlack {
		t.Errorf("exempt: %d heartbeats, at most %s apart; in light standby %d", len(deep.beats), deep.longestGap().Round(time.Second), len(light.beats))
	}
	if extra, est := float64(len(deep.wakes))-push.WakesPerDay(dayBeat), standbyWakes(10*time.Minute, dayBeat, nil); est < extra || est > 1.25*extra {
		t.Errorf("exempt: %.1f wakes a day more than held back, Settings' estimate %.1f", extra, est)
	}
}

// docs/21 §8.2: in deep standby a connection the server closed is let go
// at once, but its frozen app hears `closed` only at the next maintenance
// window (it would connect again at once, at every close of a server that
// drops idle connections), or when deep standby ends; not at all if it
// connected again first. An exempt app hears it at once, as before.
func TestDeepStandbyClosedAtTheWindow(t *testing.T) {
	k := newKeepTest(t)
	c, id := k.c, k.a.M.ID
	closeIt := func() {
		t.Helper()
		k.a.frozen = true
		c.keepaliveFrozen(k.a)
		k.peer.Close()
		k.pump("the connection let go", func() bool { return !c.KeepaliveOpen(id) })
	}
	saved := func() map[string]int {
		t.Helper()
		var st keepSaved
		raw, _ := os.ReadFile(c.keepalivePath())
		if err := json.Unmarshal(raw, &st); err != nil {
			t.Fatalf("keepalive.json: %v", err)
		}
		return st.Closed
	}
	k.connect(600)
	deepStandby(t, c)
	c.periodicWake(c.now(), "the push heartbeat")
	if !c.inWindow(c.now()) {
		t.Fatal("no window at the first periodic wake")
	}
	k.later(windowAwake)
	closeIt()
	if ev := k.events(); len(ev) != 0 {
		t.Fatalf("between windows: %q", ev)
	}
	if got := saved(); got[id] != 0 || len(got) != 1 {
		t.Fatalf("keepalive.json's closed: %v", got)
	}
	c.periodicWake(c.now(), "the push heartbeat")
	if ev := k.events(); len(ev) != 1 || ev[0] != ui.KeepaliveClosed {
		t.Fatalf("at the window: %q", ev)
	}
	if got := saved(); len(got) != 0 {
		t.Fatalf("told, keepalive.json's closed still: %v", got)
	}

	// Connected again before the window: not told.
	k.later(windowAwake)
	k.connect(600)
	closeIt()
	k.connect(600)
	c.periodicWake(c.now(), "the push heartbeat")
	c.periodicWake(c.now(), "the push heartbeat")
	if ev := k.events(); len(ev) != 0 || !c.inWindow(c.now()) {
		t.Fatalf("connected again, at the window (open %v): %q", c.inWindow(c.now()), ev)
	}

	// Deep standby ends before the window: told then.
	k.later(windowAwake)
	closeIt()
	if ev := k.events(); len(ev) != 0 {
		t.Fatalf("between windows: %q", ev)
	}
	c.screen.off = false
	c.standbyCheck()
	if ev := k.events(); len(ev) != 1 || ev[0] != ui.KeepaliveClosed {
		t.Fatalf("screen on: %q", ev)
	}

	// Exempt: at once.
	k.later(deepAfterByTime)
	deepStandby(t, c)
	exempt(t, c, id, true)
	k.connect(600)
	closeIt()
	if ev := k.events(); len(ev) != 1 || ev[0] != ui.KeepaliveClosed {
		t.Fatalf("exempt: %q", ev)
	}
}

// The app yet to hear its server closed the connection is in
// keepalive.json: a Shell restarted in place tells it as its own phase
// lets it, at once (a restart lights the screen) or, still in deep
// standby, at its first maintenance window; the counts carry over.
func TestKeepaliveClosedAcrossRestart(t *testing.T) {
	for _, deep := range []bool{false, true} {
		t.Run(map[bool]string{false: "awake", true: "deep standby"}[deep], func(t *testing.T) {
			r := newRestartRig(t)
			c, id := r.c, r.a.M.ID
			r.connect(600)
			c.pushUp = true
			deepStandby(t, c)
			r.later(400 * time.Second)
			c.pushWindow(28 * time.Minute)
			before := r.use()
			if ev := r.events(); before.Shared != 1 || len(ev) != 1 {
				t.Fatalf("before the restart: %+v, %q", before, ev)
			}
			r.later(windowAwake)
			r.a.frozen = true
			c.keepaliveFrozen(r.a)
			r.peer.Close()
			r.pump("the connection let go", func() bool { return !c.KeepaliveOpen(id) })
			if ev := r.events(); len(ev) != 0 {
				t.Fatalf("before the restart: %q", ev)
			}
			next := nextShellAfter(t, c, []*App{r.a}, r.handOver(), func(n *Core) {
				if deep {
					n.powerOverride = &Power{Level: 82}
					n.screen.off, n.screen.offAt = true, n.now().Add(-deepAfterByTime)
					n.standbyCheck()
				}
			})
			want := 1
			if deep {
				want = 0
			}
			if ev := r.appEvents(want+1, time.Second); len(ev) != want || want == 1 && ev[0] != ui.KeepaliveClosed {
				t.Fatalf("after the restart: %q", ev)
			}
			_ = next.onLoop(func() error {
				if u := next.KeepaliveUse(id); u == nil || *u != before {
					t.Errorf("Settings › Battery after the restart %+v, before %+v", u, before)
				}
				if deep && (next.standbyPhase() != standbyDeep || next.keep.closed[id] != r.a.proc.Pid) {
					t.Errorf("the next Shell in %s standby, waiting to tell %v", next.standbyPhase(), next.keep.closed)
				}
				if deep {
					next.periodicWake(next.now(), "the push heartbeat")
				}
				return nil
			})
			if deep {
				if ev := r.appEvents(2, time.Second); len(ev) != 1 || ev[0] != ui.KeepaliveClosed {
					t.Fatalf("at the next Shell's window: %q", ev)
				}
			}
			_ = next.onLoop(func() error {
				if len(next.keep.closed) != 0 {
					t.Errorf("still to tell: %v", next.keep.closed)
				}
				return nil
			})
		})
	}
}

// "Not held back in standby" is settings.set app_standby_exempt with the
// app's ID: settings.get lists it, it is kept, the dump names it, an app
// that is not installed is refused, and uninstalling forgets it.
func TestStandbyExemptSetting(t *testing.T) {
	c, id := snapCore(t), "test.still"
	settings := &App{M: &Manifest{ID: appSettings, Permissions: []string{ui.PermSystem}}, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = append(c.apps, settings)
	set := func(text string, v float64) ui.Msg {
		t.Helper()
		raw, _ := json.Marshal(ui.SettingArgs{Key: ui.SettingAppStandbyExempt, Value: v, Text: text})
		var got *ui.Msg
		c.broker.handleFor(settings, ui.Msg{T: ui.MsgReq, Req: 1, Cap: ui.CapSettingsSet, Args: raw}, func(m ui.Msg, _ []*os.File) { got = &m })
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
	listed := func(m ui.Msg) map[string]bool {
		t.Helper()
		var v struct {
			Settings struct {
				Exempt map[string]bool `json:"standby_exempt"`
			} `json:"settings"`
		}
		if err := json.Unmarshal(m.Data, &v); err != nil {
			t.Fatalf("settings.get: %v", err)
		}
		return v.Settings.Exempt
	}
	if m := set(id, 1); !m.OK || !listed(m)[id] {
		t.Fatalf("exempted: %+v", m)
	}
	if m := set("com.example.gone", 1); m.OK || !strings.Contains(m.Err, "no app") {
		t.Fatalf("an app not installed: %+v", m)
	}
	if got := c.standbyReport()["exempt"]; !slices.Equal(got.([]string), []string{id}) {
		t.Fatalf("the dump's exempt: %v", got)
	}
	raw, _ := os.ReadFile(c.settingsPath())
	var saved sysSettings
	if json.Unmarshal(raw, &saved) != nil || !saved.StandbyExempt[id] {
		t.Fatalf("not kept: %s", raw)
	}
	if m := set(id, 0); !m.OK || len(listed(m)) != 0 {
		t.Fatalf("held back again: %+v", m)
	}
	set(id, 1)
	c.standbyForget(id)
	if c.standbyExempt(id) || c.settings.StandbyExempt != nil {
		t.Fatalf("uninstalled, still exempt: %v", c.settings.StandbyExempt)
	}
}

// An exempt app allowed the location all the time keeps it in deep
// standby: woken if it froze for want of it, its watch goes on and the
// receiver stays needed. The battery saver still holds it back, and
// held back again it gets ErrLocationStandby.
func TestStandbyExemptLocation(t *testing.T) {
	maps := locApp("com.example.maps")
	maps.M.Permissions = append(maps.M.Permissions, ui.PermLocationBackground)
	maps.M.Background = []string{"location"}
	lt := newLocTest(t, maps)
	c := lt.c
	lt.grant(maps, "granted")
	c.broker.perms[maps.M.ID][ui.PermLocationBackground] = "granted"
	c.setForeground(maps)
	lt.req(maps, ui.CapLocationWatch, nil)
	lt.reply(maps)
	lt.pump("the receiver on", lt.gnss.on.Load)
	c.setForeground(nil)
	w := c.loc.watches[maps]
	deepStandby(t, c)
	if c.locActive(w) || c.runsInBackground(maps) {
		t.Fatal("held back in deep standby: still watching")
	}
	maps.frozen = true
	exempt(t, c, maps.M.ID, true)
	if maps.frozen || !c.locActive(w) || !c.runsInBackground(maps) || !c.locNeeded() {
		t.Fatalf("exempt: frozen %v, watching %v, kept running %v, receiver needed %v", maps.frozen, c.locActive(w), c.runsInBackground(maps), c.locNeeded())
	}
	if err := c.locCheck(maps, maps.M.ID); err != nil {
		t.Fatalf("exempt, in the background: %v", err)
	}
	c.saver.on = true
	if err := c.locCheck(maps, maps.M.ID); err == nil || err.Error() != ui.ErrLocationSaver {
		t.Fatalf("exempt, with the battery saver: %v", err)
	}
	c.saver.on = false
	exempt(t, c, maps.M.ID, false)
	if err := c.locCheck(maps, maps.M.ID); err == nil || err.Error() != ui.ErrLocationStandby {
		t.Fatalf("held back again: %v", err)
	}
}

// An exempt app's jobs keep their deadlines in deep standby, as in light
// standby: the sleep wakes for them and they run then; the others' wait
// for the window.
func TestDeepStandbyExemptJobs(t *testing.T) {
	c, _ := deepCore(t)
	mail := &App{M: &Manifest{ID: "org.example.mail"}, running: true, ready: true, out: make(chan outbound, 64)}
	news := &App{M: &Manifest{ID: "org.example.news"}, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = []*App{mail, news}
	now := c.now()
	mailJob := &job{App: mail.M.ID, ID: "sync", Every: 15, Next: now.Add(time.Minute)}
	newsJob := &job{App: news.M.ID, ID: "sync", Every: 15, Next: now.Add(2 * time.Minute)}
	c.jobs = []*job{mailJob, newsJob}
	exempt(t, c, mail.M.ID, true)
	if got := c.nextWake(now); !got.Equal(mailJob.deadline()) {
		t.Fatalf("the wake at %s, want the exempt app's deadline %s", got.Format("15:04:05"), mailJob.deadline().Format("15:04:05"))
	}
	moveTo(c, newsJob.deadline())
	c.runJobs()
	if mailJob.Runs != 1 || newsJob.Runs != 0 || newsJob.held != standbyWhy {
		t.Fatalf("at the deadlines: the exempt app's job ran %d times, the other's %d (held for %q)", mailJob.Runs, newsJob.Runs, newsJob.held)
	}
}
