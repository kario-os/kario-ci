package imed

import (
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/sdwatch/sdwatchtest"
)

// A key held up in the engine (under s.mu, as every request) stops the
// pets, and systemd ends phone-imed a minute later.
func TestAHeldUpRequestStopsThePets(t *testing.T) {
	s := &server{}
	sdwatchtest.HeldUp(t, s.probe, s.mu.Lock, s.mu.Unlock)
}

func TestMainPetsSystemdsWatchdog(t *testing.T) {
	run := t.TempDir()
	sdwatchtest.MainPets(t, "--run-dir", run, "--state-dir", t.TempDir(), "--dict", filepath.Join(run, "none.dict"))
}
