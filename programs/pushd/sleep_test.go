package pushd

import (
	"encoding/json"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

type fakeWatchdog struct{}

func (fakeWatchdog) Reset(time.Duration) {}
func (fakeWatchdog) Stop()               {}

// subscribe subscribes to d's broadcasts, which can be read for 10 s.
func subscribe(t *testing.T, d *daemon) *wire.Conn {
	t.Helper()
	nc, err := net.Dial("unix", filepath.Join(d.stateDir, svc.PushdSock))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	_ = nc.SetReadDeadline(time.Now().Add(10 * time.Second))
	c := wire.New(nc)
	if err := c.Send(wire.RPC{ID: 1, Method: wire.Subscribe}); err != nil {
		t.Fatal(err)
	}
	var ok json.RawMessage
	if err := c.Recv(&ok); err != nil {
		t.Fatal("subscribe:", err)
	}
	return c
}

// waitWindow waits for the wake window of the gateway's line.
func waitWindow(t *testing.T, c *wire.Conn, line string) {
	t.Helper()
	for {
		var ev struct {
			Event string `json:"event"`
			Line  string `json:"line"`
		}
		if err := c.Recv(&ev); err != nil {
			t.Fatalf("no window for the gateway's %s: %v", line, err)
		}
		if ev.Event == svc.PushWindowEvent && ev.Line == line {
			return
		}
	}
}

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
			events := subscribe(t, d)
			d.bg.Go(d.run)
			if !gw.waitConnects(1, 5*time.Second) {
				t.Fatal("pushd did not connect")
			}
			for end := time.Now().Add(5 * time.Second); !d.isConnected(); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("pushd connected at the gateway but does not say so")
				}
			}
			// Connected comes before the gateway's lines are read, and on
			// mobile data a silence is a NAT timeout only after a ping.
			waitWindow(t, events, "ping")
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
