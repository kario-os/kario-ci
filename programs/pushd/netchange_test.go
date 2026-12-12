package pushd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakeGateway answers connects with a hello and a ping and holds them
// open; it counts them, refuses them while refuse is set, and notes when
// the device's end of each one went.
type fakeGateway struct {
	*httptest.Server
	mu       sync.Mutex
	connects []time.Time
	gone     int
	refuse   bool
	done     chan struct{}
}

// newFakeGateway listens on ln (nil: an IPv4 loopback port).
func newFakeGateway(t *testing.T, ln net.Listener) *fakeGateway {
	g := &fakeGateway{done: make(chan struct{})}
	g.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/device/connect" {
			return
		}
		g.mu.Lock()
		g.connects = append(g.connects, time.Now())
		refuse := g.refuse
		g.mu.Unlock()
		if refuse {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, `{"t":"hello","heartbeat_ms":240000}`)
		fmt.Fprintln(w, `{"t":"ping"}`)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			g.mu.Lock()
			g.gone++
			g.mu.Unlock()
		case <-g.done:
		}
	}))
	if ln != nil {
		g.Listener.Close()
		g.Listener = ln
	}
	g.Start()
	t.Cleanup(func() {
		close(g.done)
		g.Close()
	})
	return g
}

func (g *fakeGateway) count() (connects, gone int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.connects), g.gone
}

// waitConnects waits for the n-th connect; false after within.
func (g *fakeGateway) waitConnects(n int, within time.Duration) bool {
	for end := time.Now().Add(within); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if got, _ := g.count(); got >= n {
			return true
		}
	}
	return false
}

// testDaemon ends with the test: its run and sessions, started with d.bg.Go,
// end before the state directory and the gateway go.
func testDaemon(t *testing.T, gw string, client *http.Client) *daemon {
	dir := t.TempDir()
	d := &daemon{gwFlag: gw, stateDir: dir, keystore: filepath.Join(dir, "none.sock"), tokens: map[string]string{},
		http: client, stream: client, hb: push.NewHeartbeat(), wake: make(chan struct{}, 1), ctx: t.Context()}
	t.Cleanup(d.bg.Wait)
	hub, err := wire.ServeHub(filepath.Join(dir, svc.PushdSock), d.handle)
	if err != nil {
		t.Fatal(err)
	}
	d.hub = hub
	return d
}

func (d *daemon) isConnected() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.connected
}

func netChange(t *testing.T, d *daemon, network, link string) {
	t.Helper()
	raw, _ := json.Marshal(netLink{Network: network, Link: link})
	if _, err := d.handle(svc.PushNetChanged, raw); err != nil {
		t.Fatal(err)
	}
}

// The phone moving to another network ends the gateway connection at once
// and a new one starts on the new network, without waiting for three
// silent heartbeats (84 minutes at the longest interval); it is no NAT
// timeout, so the interval learned stays. A connection made before pushd
// was told any network is on the first one it is told; told the network
// it is on already, pushd keeps the connection. Without a network the
// connection ends too, and pushd still tries: a gateway on the phone
// needs none.
func TestNetworkChangeReconnects(t *testing.T) {
	gw := newFakeGateway(t, nil)
	d := testDaemon(t, gw.URL, gw.Client())
	d.hb = push.Heartbeat{Cur: 4 * time.Minute, Good: 2 * time.Minute, Ceil: 16 * time.Minute}
	learned := d.hb
	d.bg.Go(d.run)
	if !gw.waitConnects(1, 5*time.Second) {
		t.Fatal("pushd did not connect")
	}
	for end := time.Now().Add(5 * time.Second); !d.isConnected(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("pushd connected at the gateway but does not say so")
		}
	}
	netChange(t, d, ui.NetWifi, "Kario-Office 192.168.50.23")
	netChange(t, d, ui.NetWifi, "Kario-Office 192.168.50.23")
	time.Sleep(300 * time.Millisecond)
	if n, gone := gw.count(); n != 1 || gone != 0 {
		t.Fatalf("told the network it is on, %d connects and %d gone, want 1 and 0", n, gone)
	}
	if st, _ := d.handle(svc.PushState, nil); st.(map[string]any)["session_network"] != ui.NetWifi {
		t.Errorf("state %v, want the session on wifi", st)
	}

	changed := time.Now()
	netChange(t, d, ui.NetMobile, "10.64.12.7")
	if !gw.waitConnects(2, 2*time.Second) {
		t.Fatal("on mobile data, pushd did not reconnect within 2 s")
	}
	gw.mu.Lock()
	took := gw.connects[1].Sub(changed)
	gw.mu.Unlock()
	if _, gone := gw.count(); gone != 1 {
		t.Errorf("%d connections gone at the gateway, want the Wi-Fi one", gone)
	}
	d.mu.Lock()
	hb := d.hb
	d.mu.Unlock()
	if hb != learned {
		t.Errorf("heartbeat %+v after the change of network, want %+v: a change is no NAT timeout", hb, learned)
	}
	t.Logf("reconnected %s after the change", took.Round(time.Millisecond))

	netChange(t, d, ui.NetNone, "")
	if !gw.waitConnects(3, 2*time.Second) {
		t.Fatal("without a network pushd stopped trying a gateway it can reach")
	}
	st, err := d.handle(svc.PushState, nil)
	if err != nil || st.(map[string]any)["network"] != ui.NetNone {
		t.Errorf("state %v (%v), want network none", st, err)
	}
	if _, err := d.handle(svc.PushNetChanged, json.RawMessage(`{}`)); err == nil {
		t.Error("net_changed without a network was taken")
	}
}

// Between failed tries pushd backs off (half the wait to all of it, the
// wait doubling up to backoffMax, offlineBackoffMax without a network);
// the network changing ends the wait at once.
func TestNetworkChangeEndsTheBackoff(t *testing.T) {
	gw := newFakeGateway(t, nil)
	gw.mu.Lock()
	gw.refuse = true
	gw.mu.Unlock()
	d := testDaemon(t, gw.URL, gw.Client())
	netChange(t, d, ui.NetNone, "")
	if got := d.backoffMax(); got != offlineBackoffMax {
		t.Errorf("without a network the backoff stops at %s, want %s", got, offlineBackoffMax)
	}
	d.bg.Go(d.run)
	// Tries at 0, 0.5–1 s, then 1.5–3 s.
	if !gw.waitConnects(2, 3*time.Second) {
		t.Fatal("pushd did not try again after a refusal")
	}
	time.Sleep(100 * time.Millisecond)
	gw.mu.Lock()
	gw.refuse = false
	gw.mu.Unlock()
	changed := time.Now()
	netChange(t, d, ui.NetWifi, "Kario-Office 192.168.50.23")
	if !gw.waitConnects(3, 500*time.Millisecond) {
		t.Fatal("the network came back and pushd still waited out its backoff")
	}
	gw.mu.Lock()
	took := gw.connects[2].Sub(changed)
	gw.mu.Unlock()
	if got := d.backoffMax(); got != backoffMax {
		t.Errorf("on Wi-Fi the backoff stops at %s, want %s", got, backoffMax)
	}
	t.Logf("tried %s after the network came back", took.Round(time.Millisecond))

	for _, b := range []time.Duration{time.Second, 30 * time.Second, offlineBackoffMax} {
		for range 100 {
			if j := jitter(b); j < b/2 || j > b {
				t.Fatalf("jitter(%s) = %s, want %s to %s", b, j, b/2, b)
			}
		}
	}
}

// A gateway address that takes the connection and never answers (a
// captive portal's, a route that went nowhere) gives up after
// connectWait: pushd used to wait there for ever, never trying again. A
// change of network ends the wait sooner.
func TestConnectGivesUp(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	url := "http://" + ln.Addr().String()
	d := testDaemon(t, url, &http.Client{Timeout: time.Second})
	d.stream = &http.Client{}
	d.connectWait = 300 * time.Millisecond
	ended := make(chan error, 1)
	d.bg.Go(func() { ended <- d.session(url) })
	select {
	case err := <-ended:
		if err == nil || !strings.Contains(err.Error(), "no answer in 300ms") {
			t.Errorf("session ended with %v, want no answer in 300ms", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the session still waits for a gateway that never answers")
	}

	d.connectWait = time.Minute
	netChange(t, d, ui.NetWifi, "Kario-Office 192.168.50.23")
	d.bg.Go(func() { ended <- d.session(url) })
	time.Sleep(200 * time.Millisecond)
	netChange(t, d, ui.NetMobile, "10.64.12.7")
	select {
	case err := <-ended:
		if !errors.Is(err, errNetChanged) {
			t.Errorf("session ended with %v, want %v", err, errNetChanged)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a change of network did not end the wait for the gateway")
	}
}

// IPv6-only mobile data: a gateway at an IPv6 address is one like any
// other.
func TestGatewayOverIPv6(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("no IPv6 loopback: %v", err)
	}
	gw := newFakeGateway(t, ln)
	d := testDaemon(t, gw.URL, gw.Client())
	if !strings.HasPrefix(gw.URL, "http://[::1]:") {
		t.Fatalf("gateway at %s", gw.URL)
	}
	d.bg.Go(d.run)
	if !gw.waitConnects(1, 5*time.Second) {
		t.Fatalf("pushd did not connect to %s", gw.URL)
	}
}
