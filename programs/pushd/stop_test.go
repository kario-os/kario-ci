package pushd

import (
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"

	"github.com/kario-os/kario/push"
)

// A test's daemon ends with the test, before its state directory goes.
// Left running, its session ended when the gateway closed after the test,
// a drop while idle: it halved the heartbeat, wrote push-heartbeat.json
// into the directory just removed, and pushd went on reconnecting until
// the test binary exited.
func TestTheDaemonEndsWithItsTest(t *testing.T) {
	var d *daemon
	t.Run("connected", func(t *testing.T) {
		gw := newFakeGateway(t, nil)
		d = testDaemon(t, gw.URL, gw.Client())
		d.bg.Go(d.run)
		for end := time.Now().Add(5 * time.Second); !d.isConnected(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("pushd did not connect")
			}
		}
	})
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(d.stateDir); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s is back after its test (%v): pushd wrote into it", d.stateDir, err)
		}
	}
	d.mu.Lock()
	hb := d.hb
	d.mu.Unlock()
	if hb != push.NewHeartbeat() {
		t.Errorf("heartbeat %+v after the test, want %+v: its end is no drop", hb, push.NewHeartbeat())
	}
}
