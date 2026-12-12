package shell

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/hal/powerlog"
	"github.com/kario-os/kario/ui"
)

// fakeMotion is an accelerometer's activity engine: moved once when set.
type fakeMotion struct {
	moved bool
	err   error
}

func (m *fakeMotion) Moved() (bool, error) {
	moved := m.moved
	m.moved = false
	return moved, m.err
}
func (m *fakeMotion) Name() string { return "bma400" }

// phaseAt is the standby phase the housekeeping finds off after the screen
// went off.
func phaseAt(c *Core, off time.Duration) string {
	moveTo(c, c.screen.offAt.Add(off))
	c.standbyCheck()
	return c.standbyPhase()
}

// standbyCore is a bar phone with nothing to do, its screen just gone off,
// with the activity engine m (nil: none).
func standbyCore(t *testing.T, m *fakeMotion) *Core {
	t.Helper()
	c, _ := nightCore(t, SKU{ID: "test-bar"})
	if m != nil {
		c.standby.motion = m
	}
	c.screen.offAt = c.now()
	c.standbyCheck()
	return c
}

// docs/28 §13.3: light standby once the screen has been off sleepAfter with
// nothing keeping the phone awake; deep after 30 minutes still (an
// accelerometer's activity engine) or, without one, 60 minutes; motion
// seen at a wake brings it back to light and the 30 minutes start over; an
// engine that does not read leaves the phases to time.
func TestStandbyDeepWhenQuiet(t *testing.T) {
	t.Run("no accelerometer", func(t *testing.T) {
		c := standbyCore(t, nil)
		log := screenLogTo(t)
		for _, step := range []struct {
			off  time.Duration
			want string
		}{{10 * time.Second, standbyAwake}, {sleepAfter, standbyLight}, {deepAfter, standbyLight}, {deepAfterByTime - time.Second, standbyLight}, {deepAfterByTime, standbyDeep}} {
			if got := phaseAt(c, step.off); got != step.want {
				t.Fatalf("%s after the screen went off: %s, want %s", step.off, got, step.want)
			}
		}
		out := log.String()
		for _, l := range []string{"phone-shell: standby: light (screen off, nothing keeps the phone awake)\n",
			"phone-shell: standby: deep (quiet for 1h0m0s with the screen off, no accelerometer)\n"} {
			if strings.Count(out, l) != 1 {
				t.Errorf("%q logged %d times, want once:\n%s", l, strings.Count(out, l), out)
			}
		}
		if r := c.standbyReport(); r["phase"] != standbyDeep || r["motion"] != "none: by time" {
			t.Errorf("dump %v", r)
		}
	})
	t.Run("still", func(t *testing.T) {
		m := &fakeMotion{}
		c := standbyCore(t, m)
		log := screenLogTo(t)
		if got := phaseAt(c, deepAfter-time.Second); got != standbyLight {
			t.Fatalf("still for under %s: %s", deepAfter, got)
		}
		if got := phaseAt(c, deepAfter); got != standbyDeep {
			t.Fatalf("still for %s: %s", deepAfter, got)
		}
		moveTo(c, c.screen.offAt.Add(40*time.Minute))
		m.moved = true
		c.standbyMoved(readMotion(m))
		if got := c.standbyPhase(); got != standbyLight || !strings.Contains(log.String(), "phone-shell: standby: light (moved)\n") {
			t.Fatalf("moved in deep standby: %s\n%s", got, log.String())
		}
		// the Shell's clock ran on between the move to 40 minutes and the
		// motion seen: the quiet starts a little after that mark
		if got := phaseAt(c, 40*time.Minute+deepAfter-time.Second); got != standbyLight {
			t.Errorf("deep again before %s still: %s", deepAfter, got)
		}
		if got := phaseAt(c, 40*time.Minute+deepAfter+time.Second); got != standbyDeep {
			t.Errorf("not deep after %s still again: %s", deepAfter, got)
		}
		if r := c.standbyReport(); r["motion"] != "accelerometer bma400" {
			t.Errorf("dump %v", r)
		}
	})
	t.Run("accelerometer fails", func(t *testing.T) {
		m := &fakeMotion{err: errors.New("bma400: neither the step count nor the activity reads")}
		c := standbyCore(t, m)
		log := screenLogTo(t)
		c.standbyMoved(readMotion(m))
		c.standbyMoved(readMotion(m))
		if l := "phone-shell: standby: the accelerometer does not read (bma400: neither the step count nor the activity reads): deep after 1h0m0s by time\n"; strings.Count(log.String(), l) != 1 {
			t.Errorf("the failure logged %d times, want once:\n%s", strings.Count(log.String(), l), log.String())
		}
		if got := phaseAt(c, deepAfter); got != standbyLight {
			t.Errorf("deep after %s with an accelerometer that does not read: %s", deepAfter, got)
		}
		if got := phaseAt(c, deepAfterByTime); got != standbyDeep {
			t.Errorf("not deep after %s by time: %s", deepAfterByTime, got)
		}
	})
}

// Each way out of deep standby (docs/28 §13.3): the screen on, a call, an
// alarm ringing, sound (to awake); external power and the developer
// option "No deep standby" (to light); each starts the quiet over. A
// source too weak to charge the phone is no external power.
func TestStandbyExits(t *testing.T) {
	for _, tc := range []struct {
		name, phase, why string
		set, unset       func(c *Core)
	}{
		{"screen on", standbyAwake, "screen on",
			func(c *Core) { c.screen.off = false },
			func(c *Core) { c.screen.off, c.screen.offAt = true, c.now() }},
		{"call coming in", standbyAwake, "call",
			func(c *Core) { c.sysWant = map[string]bool{"ring:c1": true} },
			func(c *Core) { c.sysWant = nil }},
		{"call", standbyAwake, "call",
			func(c *Core) { c.cells = map[string]ui.TelCall{"c1": {State: "active"}} },
			func(c *Core) { c.cells = nil }},
		{"alarm ringing", standbyAwake, "alarm ringing",
			func(c *Core) { c.sysWant = map[string]bool{"alarm:a1": true} },
			func(c *Core) { c.sysWant = nil }},
		{"sound", standbyAwake, "sound",
			func(c *Core) { c.streams = map[string]audio.Stream{"s": {State: ui.PlayPlaying}} },
			func(c *Core) { c.streams = nil }},
		{"external power", standbyLight, "external power",
			func(c *Core) { c.powerOverride = &Power{Level: 82, Charging: true} },
			func(c *Core) { c.powerOverride = &Power{Level: 82} }},
		{"developer option", standbyLight, "developer option",
			func(c *Core) {
				c.settings.DeveloperMode = true
				if err := c.setDevOption(ui.SettingNoDeepStandby, true); err != nil {
					panic(err)
				}
			},
			func(c *Core) { c.settings.DeveloperMode = false; c.devOptionsOff() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := standbyCore(t, nil)
			log := screenLogTo(t)
			if got := phaseAt(c, deepAfterByTime); got != standbyDeep {
				t.Fatalf("not deep after %s: %s", deepAfterByTime, got)
			}
			moveTo(c, c.now().Add(time.Minute))
			tc.set(c)
			c.standbyCheck()
			if got := c.standbyPhase(); got != tc.phase || c.standby.why != tc.why {
				t.Fatalf("%s: phase %s (%s), want %s (%s)", tc.name, got, c.standby.why, tc.phase, tc.why)
			}
			if l := "phone-shell: standby: " + tc.phase + " (" + tc.why + ")\n"; !strings.Contains(log.String(), l) {
				t.Errorf("no %q in the log:\n%s", l, log.String())
			}
			moveTo(c, c.now().Add(10*time.Minute))
			c.standbyCheck()
			ended := c.now()
			tc.unset(c)
			moveTo(c, c.now().Add(sleepAfter))
			if c.standbyCheck(); c.standbyPhase() != standbyLight {
				t.Fatalf("after the %s: %s", tc.name, c.standbyPhase())
			}
			moveTo(c, ended.Add(deepAfterByTime-time.Second))
			if c.standbyCheck(); c.standbyPhase() != standbyLight {
				t.Errorf("deep again %s after the %s: the quiet did not start over", deepAfterByTime-time.Second, tc.name)
			}
			// the screen's way out goes off again a little after ended
			moveTo(c, ended.Add(deepAfterByTime+time.Second))
			if c.standbyCheck(); c.standbyPhase() != standbyDeep {
				t.Errorf("not deep %s after the %s", deepAfterByTime, tc.name)
			}
		})
	}
	t.Run("weak source", func(t *testing.T) {
		c := standbyCore(t, nil)
		c.powerOverride = &Power{Level: 82, Charging: true, Draining: true}
		c.saver.weak = true
		if got := phaseAt(c, deepAfterByTime); got != standbyDeep {
			t.Errorf("on a source too weak to charge the phone: %s", got)
		}
	})
	t.Run("option needs developer mode", func(t *testing.T) {
		c := standbyCore(t, nil)
		c.settings.NoDeepStandby = true
		if got := phaseAt(c, deepAfterByTime); got != standbyDeep {
			t.Errorf("the option held without developer mode: %s", got)
		}
		if err := c.setDevOption(ui.SettingNoDeepStandby, true); err == nil {
			t.Error("the option set without developer mode")
		}
	})
}

// The phase goes into the power log's lines: the suspend's and the
// resume's in deep standby, and settings.get's "developer" says it.
func TestStandbyInThePowerLog(t *testing.T) {
	c, _ := nightCore(t, SKU{ID: "test-bar"})
	path := filepath.Join(t.TempDir(), powerlog.Name)
	c.sleep.plog = powerlog.Open(path)
	moveTo(c, c.screen.offAt.Add(deepAfterByTime))
	sleepNight(t, c)
	c.sleep.plog.Flush()
	recs, _, err := powerlog.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range recs {
		got[r.Ev] = r.Standby
	}
	if got[powerlog.EvSuspend] != standbyDeep || got[powerlog.EvResume] != standbyDeep {
		t.Errorf("phases in the power log %v, want deep at the suspend and the resume", got)
	}
	if d := c.developerView(); d["standby"] != standbyDeep || d[ui.SettingNoDeepStandby] != false {
		t.Errorf("settings.get's developer: %v", d)
	}
}

// The screen going off and on changes the phase as it happens, so that
// the power log's screen-off and screen-on lines carry it.
func TestStandbyFollowsTheScreen(t *testing.T) {
	c := snapCore(t)
	c.screenOff("timeout")
	if got, why := c.standbyPhase(), c.standby.why; got != standbyAwake || why != "screen on" {
		t.Errorf("just off: %s (%s)", got, why)
	}
	c.SetClockSkew(sleepAfter)
	c.checkSleep()
	if got := c.standbyPhase(); got != standbyLight {
		t.Fatalf("off for %s: %s (awake for %q)", sleepAfter, got, c.sleep.why)
	}
	c.Press(Key{Name: KeyPower})
	if got, why := c.standbyPhase(), c.standby.why; got != standbyAwake || why != "screen on" {
		t.Errorf("after the power key: %s (%s)", got, why)
	}
}
