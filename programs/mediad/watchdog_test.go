package mediad

import (
	"testing"
	"time"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/sdwatch/sdwatchtest"
)

// A request held up (s.mu held: a camera that does not answer) stops the
// pets, and systemd ends phone-mediad a minute later.
func TestAHeldUpRequestStopsThePets(t *testing.T) {
	s := &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}
	sdwatchtest.HeldUp(t, s.probe, s.mu.Lock, s.mu.Unlock)
}

func TestMainPetsSystemdsWatchdog(t *testing.T) {
	sdwatchtest.MainPets(t, "--run-dir", t.TempDir(), "--camera-helper", "none")
}
