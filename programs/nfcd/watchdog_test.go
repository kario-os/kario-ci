package nfcd

import (
	"os"
	"testing"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/sdwatch/sdwatchtest"
	"github.com/kario-os/kario/svc"
)

// TestMain runs this test binary as phone-nfcd for
// TestMainPetsSystemdsWatchdog and TestSIGTERMEndsNfcd.
func TestMain(m *testing.M) {
	sdwatchtest.AsMain(Main)
	if os.Getenv("PHONE_NFCD_AS_MAIN") == "1" {
		Main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// The engine held up (e.mu held: a controller that does not answer, a
// synced write that does not end) stops the pets, and systemd ends
// phone-nfcd a minute later.
func TestAHeldUpEngineStopsThePets(t *testing.T) {
	e := newEngine(nfc.NewSim(), t.TempDir(), func(svc.NFCEvent) {})
	sdwatchtest.HeldUp(t, e.probe, e.mu.Lock, e.mu.Unlock)
}

func TestMainPetsSystemdsWatchdog(t *testing.T) {
	sdwatchtest.MainPets(t, "--run-dir", t.TempDir(), "--state-dir", t.TempDir(), "--controller", "sim")
}
