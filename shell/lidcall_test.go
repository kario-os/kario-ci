package shell

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// askedSoon: telephonyd was asked something starting so within a moment;
// what was asked.
func (r *callRig) askedSoon(prefix string) (bool, []string) {
	time.Sleep(300 * time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.ContainsFunc(r.asked, func(a string) bool { return strings.HasPrefix(a, prefix) }), slices.Clone(r.asked)
}

// Closing the lid ends the call held to the ear (Close to end call): on the
// earpiece or, on a board without one, on the speaker the user did not
// choose. A call on the speaker the user chose, on Bluetooth or a headset
// goes on, as does any once the setting is off, and the outer display
// shows it. Before, closing the lid left every call going.
func TestLidHangsUpTheCallAtTheEar(t *testing.T) {
	speaker := route.Output{ID: route.Speaker, Kind: route.Speaker, Key: route.Speaker, Modem: true}
	for _, tc := range []struct {
		name   string
		setup  func(c *Core)
		hangup bool
	}{
		{"on the earpiece", func(c *Core) {
			c.outputs.Outputs = []route.Output{speaker, {ID: route.Earpiece, Kind: route.Earpiece, Key: route.Earpiece, Modem: true}}
			c.outputs.ModemCall = route.Earpiece
		}, true},
		{"no earpiece, the speaker not chosen", func(c *Core) {
			c.outputs.Outputs = []route.Output{speaker}
			c.outputs.ModemCall = route.Speaker
		}, true},
		{"on the speaker", func(c *Core) { c.callTouch.route = ui.RouteSpeaker }, false},
		{"on Bluetooth", func(c *Core) {
			c.outputs.Outputs = []route.Output{speaker, {ID: "bt", Kind: route.Bluetooth, Key: "bt", Modem: true}}
			c.outputs.ModemCall = "bt"
		}, false},
		{"on a headset", func(c *Core) {
			c.outputs.Outputs = []route.Output{speaker, {ID: "jack", Kind: route.Wired, Key: route.Wired, Modem: true}}
			c.outputs.ModemCall = "jack"
		}, false},
		{"Close to end call off", func(c *Core) { c.settings.LidHangupOff = true }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCallRig(t)
			c := r.c
			r.loop(func() {
				c.cfg.SKU.Lid = "Lid"
				c.SetOuterSKU(true)
				c.cells = map[string]ui.TelCall{"c1": {ID: "c1", Number: "13800000002", Name: "Li Si", Dir: "in", State: "active", Connected: time.Now().Unix()}}
				tc.setup(c)
				c.GoHome()
				c.lidSwitched(true)
			})
			if tc.hangup {
				r.waitAsked(svc.TelHangup + ` {"call_id":"c1"}`)
				return
			}
			if hung, asked := r.askedSoon(svc.TelHangup); hung {
				t.Fatalf("hung up: %q", asked)
			}
			r.loop(func() {
				if f := c.outer.shown; f == nil || f.Mode != outerCall || f.Title != "Li Si" {
					t.Errorf("the outer display shows %+v", f)
				}
			})
		})
	}
}

// Opening the lid answers the call that began ringing with it shut (Open
// to answer); not one whose ring closing the lid silenced, which the user
// turned down, nor any once the setting is off: the phone only lights up
// with the call ringing. Before, opening the lid answered nothing.
func TestLidOpenAnswers(t *testing.T) {
	for _, tc := range []struct {
		name        string
		before, off bool
		answer      bool
	}{
		{"rang with the lid shut", false, false, true},
		{"silenced by closing the lid", true, false, false},
		{"Open to answer off", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCallRig(t)
			c := r.c
			ring := ui.TelCall{ID: "c3", Number: "13800000002", Dir: "in", State: "incoming"}
			r.loop(func() {
				c.cfg.SKU.Lid = "Lid"
				c.settings.LidAnswerOff = tc.off
				if tc.before {
					c.cellCall(ring)
				}
				c.lidSwitched(true)
				if !tc.before {
					c.cellCall(ring)
				}
				c.lidSwitched(false)
			})
			if tc.answer {
				r.waitAsked(svc.TelAnswer + ` {"call_id":"c3"}`)
				return
			}
			if answered, asked := r.askedSoon(svc.TelAnswer); answered {
				t.Fatalf("answered: %q", asked)
			}
			r.loop(func() {
				if _, ok := overlayOf[*cellIncomingOverlay](c); !ok || c.ScreenOff() {
					t.Errorf("the call does not ring on the lit screen: ringing %v, screen off %v", ok, c.ScreenOff())
				}
			})
		})
	}
}

// A flip's settings.get has Open to answer and Close to end call, both on
// until turned off; settings.set turns each off and on again. A phone
// without a lid has neither and refuses them.
func TestLidSettings(t *testing.T) {
	c := loopCore(t, t.TempDir())
	if err := c.onLoop(func() error {
		keys := []string{ui.SettingLidAnswer, ui.SettingLidHangup}
		got := c.settingsGet()
		for _, key := range keys {
			if v, ok := got[key]; ok {
				t.Errorf("a phone without a lid has %s %v", key, v)
			}
			if err := c.settingsSet(key, 0); err == nil {
				t.Errorf("a phone without a lid took %s", key)
			}
		}
		c.cfg.SKU.Lid = "Lid"
		got = c.settingsGet()
		for _, key := range keys {
			if got[key] != true {
				t.Errorf("a flip's %s: %v, want on", key, got[key])
			}
			if err := c.settingsSet(key, 0); err != nil {
				return fmt.Errorf("%s 0: %v", key, err)
			}
		}
		got = c.settingsGet()
		if got[ui.SettingLidAnswer] != false || got[ui.SettingLidHangup] != false || c.lidAnswers() || c.lidHangsUp() ||
			!c.settings.LidAnswerOff || !c.settings.LidHangupOff {
			t.Errorf("turned off: %v %v, settings %+v", got[ui.SettingLidAnswer], got[ui.SettingLidHangup], c.settings)
		}
		for _, key := range keys {
			if err := c.settingsSet(key, 1); err != nil {
				return fmt.Errorf("%s 1: %v", key, err)
			}
		}
		if !c.lidAnswers() || !c.lidHangsUp() || c.settings.LidAnswerOff || c.settings.LidHangupOff {
			t.Errorf("turned on again: settings %+v", c.settings)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Settings' flip page and its switches are in the command palette of a
// phone with a lid only.
func TestLidCommandsInThePalette(t *testing.T) {
	for _, lid := range []string{"Lid", ""} {
		c := loopCore(t, t.TempDir())
		var labels []string
		_ = c.onLoop(func() error {
			c.cfg.SKU.Lid = lid
			c.apps = append(c.apps, &App{M: &Manifest{ID: appSettings, Name: "Settings", Commands: []AppCommand{
				{ID: "silent", Label: "Silent mode", Arg: "silent"}, {ID: "g.flip", Label: "Flip", Arg: "g.flip"},
				{ID: ui.SettingLidAnswer, Label: "Open to answer", Arg: ui.SettingLidAnswer},
				{ID: ui.SettingLidHangup, Label: "Close to end call", Arg: ui.SettingLidHangup}}}})
			c.openMenu(c.sys, c.sys.top(), true)
			if m, ok := overlayOf[*menuOverlay](c); ok {
				for _, e := range m.entries {
					labels = append(labels, e.label)
				}
			}
			return nil
		})
		if !slices.Contains(labels, "Settings · Silent mode") {
			t.Fatalf("lid %q: the palette %q", lid, labels)
		}
		for _, l := range []string{"Settings · Flip", "Settings · Open to answer", "Settings · Close to end call"} {
			if slices.Contains(labels, l) != (lid != "") {
				t.Errorf("lid %q: %q in the palette %v", lid, l, slices.Contains(labels, l))
			}
		}
	}
}
