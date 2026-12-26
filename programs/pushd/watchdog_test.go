package pushd

import (
	"os"
	"testing"

	"github.com/kario-os/kario/sdwatch/sdwatchtest"
)

func TestMain(m *testing.M) {
	sdwatchtest.AsMain(Main)
	os.Exit(m.Run())
}

// The daemon held up (d.mu held) stops the pets, and systemd ends
// phone-pushd a minute later.
func TestAHeldUpDaemonStopsThePets(t *testing.T) {
	d := &daemon{tokens: map[string]string{}, wake: make(chan struct{}, 1)}
	sdwatchtest.HeldUp(t, d.probe, d.mu.Lock, d.mu.Unlock)
}

// The gateway refuses every connection: the daemon waits between tries,
// and pets.
func TestMainPetsSystemdsWatchdog(t *testing.T) {
	sdwatchtest.MainPets(t, "--run-dir", t.TempDir(), "--state-dir", t.TempDir(), "--gateway", "http://127.0.0.1:1")
}
