package pushd

import (
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/ui"
)

type fakeWatchdog struct{}

func (fakeWatchdog) Reset(time.Duration) {}
func (fakeWatchdog) Stop()               {}

// Asleep on Wi-Fi the radio drops the gateway's pings (WoWLAN wakes the
// phone for a lost link only), and a Go timer leaves the time asleep out:
// a connection the gateway had given up on stayed until three heartbeats
// of time awake had passed, days on a phone that sleeps. The watchdog
// counts the time asleep, and a silence the phone slept through on Wi-Fi
// leaves the heartbeat as it was; on mobile data, where the modem wakes
// the phone for each ping, it is a NAT timeout as before.
func TestSilenceAsleep(t *testing.T) {
	for _, c := range []struct {
		network string
		hb      push.Heartbeat
	}{
		{ui.NetWifi, push.Heartbeat{Cur: 4 * time.Minute, Good: 2 * time.Minute, Ceil: 16 * time.Minute}},
		{ui.NetMobile, push.Heartbeat{Cur: 2 * time.Minute, Good: 2 * time.Minute, Ceil: 4 * time.Minute}},
	} {
		t.Run(c.network, func(t *testing.T) {
			gw := newFakeGateway(t, nil)
			d := testDaemon(t, gw.URL, gw.Client())
			learned := push.Heartbeat{Cur: 4 * time.Minute, Good: 2 * time.Minute, Ceil: 16 * time.Minute}
			d.hb = learned
			var mu sync.Mutex
			var slept time.Duration
			start := time.Now()
			d.clock = func() time.Duration {
				mu.Lock()
				defer mu.Unlock()
				return time.Since(start) + slept
			}
			watchdogs := make(chan func(), 4)
			d.timer = func(_ time.Duration, f func()) watchdog {
				watchdogs <- f
				return fakeWatchdog{}
			}
			d.bg.Go(d.run)
			if !gw.waitConnects(1, 5*time.Second) {
				t.Fatal("pushd did not connect")
			}
			for end := time.Now().Add(5 * time.Second); !d.isConnected(); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("pushd connected at the gateway but does not say so")
				}
			}
			netChange(t, d, c.network, "the session's network")
			fire := <-watchdogs
			// The gateway's hello says 4 minutes: the phone sleeps through
			// three heartbeats and wakes.
			mu.Lock()
			slept = 13 * time.Minute
			mu.Unlock()
			fire()
			if !gw.waitConnects(2, 3*time.Second) {
				t.Fatal("the session the phone slept through was not replaced")
			}
			d.mu.Lock()
			hb := d.hb
			d.mu.Unlock()
			if hb != c.hb {
				t.Errorf("heartbeat %+v, want %+v", hb, c.hb)
			}
		})
	}
}
