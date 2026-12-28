package sdwatch_test

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/sdwatch"
	"github.com/kario-os/kario/sdwatch/sdwatchtest"
)

// A lock the service's requests take: held, the pets stop; let go, they
// come again.
func TestPetsOnlyWhileTheProbePasses(t *testing.T) {
	var mu sync.Mutex
	sdwatchtest.HeldUp(t, func() { mu.Lock(); mu.Unlock() }, mu.Lock, mu.Unlock)
}

func TestOffWithoutSystemdsWatchdog(t *testing.T) {
	sdwatchtest.Systemd(t)
	for _, env := range []struct{ usec, pid string }{
		{"", ""}, {"0", ""}, {"x", ""},
		{"60000000", strconv.Itoa(1)}, // the process the environment came from
	} {
		t.Setenv("WATCHDOG_USEC", env.usec)
		t.Setenv("WATCHDOG_PID", env.pid)
		if d := sdwatch.Timeout(); d != 0 {
			t.Errorf("%+v: timeout %v", env, d)
		}
		var probes atomic.Int32
		stop := sdwatch.Watch(func() { probes.Add(1) })
		time.Sleep(10 * sdwatchtest.Beat)
		stop()
		if n := probes.Load(); n != 0 {
			t.Errorf("%+v: probed %d times", env, n)
		}
	}
	t.Setenv("WATCHDOG_USEC", "60000000")
	t.Setenv("WATCHDOG_PID", "")
	if d := sdwatch.Timeout(); d != time.Minute {
		t.Errorf("timeout %v without WATCHDOG_PID, not a minute", d)
	}
}

func TestStopEndsThePets(t *testing.T) {
	pets := sdwatchtest.Systemd(t)
	stop := sdwatch.Watch(func() {})
	if !pets.Next(t, 10*time.Second) {
		t.Fatal("no pet as the watch started")
	}
	stop()
	stop()
	for i := 0; i < 3 && pets.Next(t, 5*sdwatchtest.Beat); i++ {
	}
	if pets.Next(t, 15*sdwatchtest.Beat) {
		t.Fatal("petted after stop")
	}
}

// A service whose unit lengthens its restarts (phone-nfcd's RestartSteps=)
// has them counted from naught again with the first pet at or past steady:
// never before, once, never again. Watch never sends it.
func TestASteadyServiceHasItsRestartsCountedAgain(t *testing.T) {
	const steady = 20 * sdwatchtest.Beat
	for _, w := range []struct {
		name   string
		start  func(probe func()) (stop func())
		resets int
	}{
		{"Watch", sdwatch.Watch, 0},
		{"WatchSteady", func(probe func()) func() { return sdwatch.WatchSteady(probe, steady) }, 1},
	} {
		t.Run(w.name, func(t *testing.T) {
			pets := sdwatchtest.Systemd(t)
			begun := time.Now()
			stop := w.start(func() {})
			defer stop()
			var resets []time.Duration
			before, after := 0, 0
			for end := begun.Add(steady + 30*sdwatchtest.Beat); time.Now().Before(end); {
				switch m := pets.Message(t, 10*sdwatchtest.Beat); m {
				case "WATCHDOG=1":
					if len(resets) == 0 {
						before++
					} else {
						after++
					}
				case "RESTART_RESET=1":
					resets = append(resets, time.Since(begun))
				case "":
				default:
					t.Fatalf("systemd got %q", m)
				}
			}
			if len(resets) != w.resets {
				t.Fatalf("RESTART_RESET=1 sent %d times (at %v), not %d", len(resets), resets, w.resets)
			}
			if before == 0 {
				t.Fatal("no pet before the reset")
			}
			if len(resets) > 0 {
				if resets[0] < steady {
					t.Errorf("reset at %v, before %v", resets[0], steady)
				}
				if after < 3 {
					t.Errorf("%d pets after the reset", after)
				}
			}
		})
	}
}

func TestNotify(t *testing.T) {
	pets := sdwatchtest.Systemd(t)
	if err := sdwatch.Notify("WATCHDOG=1"); err != nil {
		t.Fatal(err)
	}
	if !pets.Next(t, time.Second) {
		t.Fatal("no pet")
	}
	t.Setenv("NOTIFY_SOCKET", "")
	if sdwatch.Notify("WATCHDOG=1") == nil {
		t.Fatal("sent without NOTIFY_SOCKET")
	}
}
