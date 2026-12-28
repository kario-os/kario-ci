package displayd

import (
	"os"
	"testing"

	"github.com/kario-os/kario/sdwatch/sdwatchtest"
)

func TestMain(m *testing.M) {
	sdwatchtest.AsMain(Main)
	os.Exit(m.Run())
}

// The daemon held up (d.mu held: a panel or a thermal zone that does not
// answer, a Shell that reads no more of its broadcasts) stops the pets,
// and systemd ends phone-displayd a minute later.
func TestAHeldUpDaemonStopsThePets(t *testing.T) {
	d := newDaemon(newSimPanel([]int{60, 120}), newThermal(t.TempDir(), "", 45), false)
	sdwatchtest.HeldUp(t, d.probe, d.mu.Lock, d.mu.Unlock)
}

func TestMainPetsSystemdsWatchdog(t *testing.T) {
	sdwatchtest.MainPets(t, "--run-dir", t.TempDir(), "--panel", "sim")
}
