package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/ui"
)

// Unlocking the device erases every app key and leaves attestation's
// ever_unlocked on for good, and locking it again erases them once more:
// with a lock-screen PIN set, both take the PIN on the system's screen
// before the system's confirmation, as allowing OEM unlocking does.
// Backing out of the PIN, or a wrong one, asks nothing more.
func TestDeviceUnlockTakesThePIN(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	if r, err := rt.ks.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatal(r, err)
	}
	c.lock.pin = true
	if err := c.settingsSet(ui.SettingDeviceUnlocked, 1); err != nil {
		t.Fatal(err)
	}
	pad, ok := overlayOf[*lockSetOverlay](c)
	if !ok || pad.op != "unlock" {
		t.Fatalf("no PIN screen before unlocking: %T", c.overlays)
	}
	pad.key(c, Named(KeyEsc))
	if len(c.overlays) != 0 {
		t.Fatalf("backing out of the PIN: %T", c.overlays)
	}
	if err := c.settingsSet(ui.SettingDeviceUnlocked, 1); err != nil {
		t.Fatal(err)
	}
	pad, _ = overlayOf[*lockSetOverlay](c)
	rt.pin(pad, "1111")
	rt.pump("the key service", func() bool { return !pad.busy })
	if _, ok := overlayOf[*lockSetOverlay](c); !ok {
		t.Fatalf("a wrong PIN went on: %T", c.overlays)
	}
	rt.pin(pad, "2468")
	rt.pump("the key service", func() bool { return !pad.busy })
	rt.confirmShown().key(c, Named(KeyEsc))

	flag := keystore.UnlockedPath(c.cfg.StateDir)
	if err := os.MkdirAll(filepath.Dir(flag), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flag, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.settingsSet(ui.SettingDeviceUnlocked, 0); err != nil {
		t.Fatal(err)
	}
	if pad, ok := overlayOf[*lockSetOverlay](c); !ok || pad.op != "relock" {
		t.Fatalf("no PIN screen before locking again: %T", c.overlays)
	}
}

// Developer mode gives a computer trusted on the cable the developer link:
// with a lock-screen PIN set, Settings turning it on takes the PIN on the
// system's screen first, and
// settings.set answers once the PIN is right, its settings showing the
// switch on. Backing out, or the phone locking over the screen (a flip's
// lid shutting: keys under the lid count for nothing, so the PIN is never
// typed on the outer display), answers cancelled with the switch still
// off; a wrong PIN leaves it off and the screen up. Turning it off takes
// nothing; in minor mode the parent's PIN comes first. Before, the switch
// alone turned it on.
func TestDeveloperModeTakesThePIN(t *testing.T) {
	rt := newResetTest(t)
	c := rt.c
	settings := &App{M: &Manifest{ID: appSettings, Name: "Settings", Permissions: []string{ui.PermSystem}}, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = append(c.apps, settings)
	if r, err := rt.ks.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatal(r, err)
	}
	c.lock.pin = true
	var answers []ui.Msg
	set := func(v float64) {
		raw, _ := json.Marshal(ui.SettingArgs{Key: ui.SettingDeveloperMode, Value: v})
		c.broker.handleFor(settings, ui.Msg{T: ui.MsgReq, Req: 1, Cap: ui.CapSettingsSet, Args: raw}, func(m ui.Msg, _ []*os.File) { answers = append(answers, m) })
	}
	answer := func(what string) (ui.Msg, bool) {
		t.Helper()
		rt.pump(what, func() bool { return len(answers) > 0 })
		m := answers[0]
		answers = answers[1:]
		var v struct {
			Settings struct {
				DeveloperMode bool `json:"developer_mode"`
			} `json:"settings"`
		}
		_ = json.Unmarshal(m.Data, &v)
		return m, v.Settings.DeveloperMode
	}
	pad := func(what string) *lockSetOverlay {
		t.Helper()
		o, ok := overlayOf[*lockSetOverlay](c)
		if !ok || o.op != "devmode" || len(answers) != 0 || c.settings.DeveloperMode {
			t.Fatalf("%s: no PIN screen before developer mode: %T, answers %+v, on %v", what, c.overlays, answers, c.settings.DeveloperMode)
		}
		return o
	}
	cancelled := func(what string) {
		t.Helper()
		if m, on := answer(what); m.OK || !strings.HasSuffix(m.Err, ui.ErrCancelled) || on || c.settings.DeveloperMode || len(c.overlays) != 0 {
			t.Fatalf("%s: answered %+v, shown on %v, on %v, %T", what, m, on, c.settings.DeveloperMode, c.overlays)
		}
	}
	turned := func(what string, want bool) {
		t.Helper()
		if m, on := answer(what); !m.OK || on != want || c.settings.DeveloperMode != want || len(c.overlays) != 0 {
			t.Fatalf("%s: answered %+v, shown on %v, on %v, %T", what, m, on, c.settings.DeveloperMode, c.overlays)
		}
	}

	set(1)
	pad("on").key(c, Named(KeyEsc))
	cancelled("backing out")
	set(1)
	o := pad("on again")
	rt.pin(o, "1111")
	rt.pump("the key service", func() bool { return !o.busy })
	pad("a wrong PIN")
	rt.pin(o, "2468")
	turned("the right PIN", true)
	set(0)
	turned("off", false)

	if r, err := rt.ks.SetParentPIN("", "1357"); err != nil || !r.OK {
		t.Fatal(r, err)
	}
	c.setMinor(true)
	set(1)
	parent, ok := overlayOf[*parentPadOverlay](c)
	if !ok || c.settings.DeveloperMode {
		t.Fatalf("minor mode: no parent's PIN screen: %T", c.overlays)
	}
	rt.pin(parent, "1357")
	rt.pump("the key service", func() bool { return !parent.busy })
	o = pad("minor mode, the parent's PIN entered")
	rt.pin(o, "2468")
	turned("minor mode", true)
	c.setMinor(false)
	set(0)
	turned("off after minor mode", false)

	c.cfg.SKU.Lid, c.lock.prefs.Grace = "Lid", 0
	set(1)
	pad("on a flip")
	c.lidSwitched(true)
	cancelled("the lid shut")
	if !c.keylock {
		t.Fatal("the lid shut did not lock the phone")
	}
}

func TestRendererOverride(t *testing.T) {
	dir := t.TempDir()
	own := filepath.Join(dir, "renderer")
	if err := os.WriteFile(own, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if RendererOverride(dir) != "" {
		t.Fatal("the owner's renderer is used on a locked device")
	}
	ks, err := keystore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.SetUnlocked(true); err != nil {
		t.Fatal(err)
	}
	if RendererOverride(dir) != own {
		t.Fatal("the owner's renderer is not used on an unlocked device")
	}
	_ = os.Chmod(own, 0o644)
	if RendererOverride(dir) != "" {
		t.Fatal("a file that cannot run is used as the renderer")
	}
}
