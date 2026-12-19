package shell

import (
	"os"
	"path/filepath"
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
