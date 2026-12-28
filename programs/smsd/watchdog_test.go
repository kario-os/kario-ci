package smsd

import (
	"os"
	"testing"

	"github.com/kario-os/kario/sdwatch/sdwatchtest"
	"github.com/kario-os/kario/svc"
)

func TestMain(m *testing.M) {
	sdwatchtest.AsMain(Main)
	os.Exit(m.Run())
}

// A request held up (s.mu held: a synced write of the store that does not
// end) stops the pets, and systemd ends phone-smsd a minute later.
func TestAHeldUpRequestStopsThePets(t *testing.T) {
	st, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := newService(st, func(svc.SMSEvent) {})
	sdwatchtest.HeldUp(t, s.probe, s.mu.Lock, s.mu.Unlock)
}

func TestMainPetsSystemdsWatchdog(t *testing.T) {
	sdwatchtest.MainPets(t, "--run-dir", t.TempDir(), "--state-dir", t.TempDir())
}
