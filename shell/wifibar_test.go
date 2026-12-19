package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/ui"
)

const (
	testRoutes4 = "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"wlan0\t00000000\t0109A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0\n" +
		"wlan0\t0009A8C0\t00000000\t0001\t0\t0\t600\t00FFFFFF\t0\t0\t0\n" +
		"rmnet0\t00000000\t00000000\t0002\t0\t0\t700\t00000000\t0\t0\t0\n"
	testRoutes6 = "fe800000000000000000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001    wlan1\n" +
		"00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe80000000000000021122fffe334455 00000400 00000002 00000000 00000003    wlan1\n" +
		"00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200       lo\n"
)

// A default route counts out of its own interface only: IPv4 while it is
// up (rmnet0's is down), IPv6 ::/0 (wlan1's, from a router's
// advertisement); a subnet's route or another interface's is none.
func TestHasDefaultRoute(t *testing.T) {
	for _, c := range []struct {
		ifname string
		want   bool
	}{{"wlan0", true}, {"wlan1", true}, {"rmnet0", false}, {"eth0", false}, {"", false}} {
		if got := hasDefaultRoute(testRoutes4, testRoutes6, c.ifname); got != c.want {
			t.Errorf("%q: %v, want %v", c.ifname, got, c.want)
		}
	}
	if hasDefaultRoute(testRoutes4, "", "wlan1") || hasDefaultRoute("", testRoutes6, "wlan0") {
		t.Error("a route of the other table")
	}
}

// withRoutes points routeOut at tables of the test's.
func withRoutes(t *testing.T, v4, v6 string) {
	t.Helper()
	dir := t.TempDir()
	old4, old6 := routesFile, routes6File
	routesFile, routes6File = filepath.Join(dir, "route"), filepath.Join(dir, "ipv6_route")
	t.Cleanup(func() { routesFile, routes6File = old4, old6 })
	for f, s := range map[string]string{routesFile: v4, routes6File: v6} {
		if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// iwd's station as the bar sees it: nothing off a network, on its way
// to one, on one with the diagnostics' live RSSI (or, where iwd has no
// diagnostics, the network's last scanned signal) and a default route
// out of wlan0 or not. The look starts no scan.
func TestIwdWifiBar(t *testing.T) {
	withRoutes(t, testRoutes4, "")
	f, r := newFakeIwd(t, &fakeNet{name: "Cafe", typ: "open"})
	on := func(state string, rssi int16) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.state, f.rssi, f.on = state, rssi, ""
		if state != "disconnected" {
			f.on = fakePath("Cafe", "open")
		}
	}
	for _, c := range []struct {
		state string
		rssi  int16
		want  wifiBar
	}{
		{"disconnected", 0, wifiBar{}},
		{"connecting", 0, wifiBar{state: wifiConnecting}},
		{"connected", -70, wifiBar{state: wifiConnected, bars: 2, route: true}},
		{"connected", -50, wifiBar{state: wifiConnected, bars: 4, route: true}},
		{"connected", -90, wifiBar{state: wifiConnected, bars: 0, route: true}},
		// The fake's networks were last scanned at -55 dBm.
		{"connected", 0, wifiBar{state: wifiConnected, bars: 4, route: true}},
		{"roaming", 0, wifiBar{state: wifiConnected, bars: 4, route: true}},
	} {
		on(c.state, c.rssi)
		if got, err := r.bar(); err != nil || got != c.want {
			t.Errorf("%s, RSSI %d: %+v (%v), want %+v", c.state, c.rssi, got, err, c.want)
		}
	}
	withRoutes(t, "", "")
	on("connected", -60)
	if got, _ := r.bar(); got != (wifiBar{state: wifiConnected, bars: 4}) {
		t.Errorf("no default route: %+v", got)
	}
	if f.scans != 0 {
		t.Errorf("%d scans", f.scans)
	}
}

// statusText is the text status bar as drawn.
func statusText(c *Core) string {
	can := cv.New(c.cfg.W, 1, stBase)
	c.drawStatus(can)
	return can.Plain()
}

// The frame's status and the text bar show the simulated station: off
// and on no network nothing, on its way to one, on one with its bars, on
// one whose DHCP server gave no router.
func TestStatusBarWifi(t *testing.T) {
	c := snapCore(t)
	w := newSimWifi()
	c.wifi = w
	look := func() (FrameStatus, string) {
		c.wifiBarNow()
		return c.frameStatus(), statusText(c)
	}
	if s, bar := look(); s.Wifi != "" || s.WifiSignal != 0 || strings.Contains(bar, "WiFi") {
		t.Fatalf("on no network: %q %d, %q", s.Wifi, s.WifiSignal, bar)
	}
	w.joining = "Kario-Office"
	if s, bar := look(); s.Wifi != wifiConnecting || s.WifiSignal != 0 || !strings.Contains(bar, "WiFi… ") {
		t.Fatalf("connecting: %q %d, %q", s.Wifi, s.WifiSignal, bar)
	}
	w.joining = ""
	if err := w.connect("Kario-Office", ui.WifiArgs{Passphrase: "kario1234"}); err != nil {
		t.Fatal(err)
	}
	if s, bar := look(); s.Wifi != wifiConnected || s.WifiSignal != 4 || !strings.Contains(bar, "WiFi█ ") {
		t.Fatalf("on Kario-Office: %q %d, %q", s.Wifi, s.WifiSignal, bar)
	}
	w.find("Kario-Office").noRoute = true
	if s, bar := look(); s.Wifi != wifiNoInternet || s.WifiSignal != 4 || !strings.Contains(bar, "WiFi! ") {
		t.Fatalf("no router: %q %d, %q", s.Wifi, s.WifiSignal, bar)
	}
	net := w.find("Kario-Office")
	net.noRoute = false
	for bars, mark := range []string{"WiFi▂ ", "WiFi▂ ", "WiFi▄ ", "WiFi▆ "} {
		net.Signal = bars
		if s, bar := look(); s.Wifi != wifiConnected || s.WifiSignal != bars || !strings.Contains(bar, mark) {
			t.Fatalf("%d bars: %q %d, %q", bars, s.Wifi, s.WifiSignal, bar)
		}
	}
	_ = w.setEnabled(false)
	if s, bar := look(); s.Wifi != "" || strings.Contains(bar, "WiFi") {
		t.Fatalf("Wi-Fi off: %q, %q", s.Wifi, bar)
	}
	// A look started before is not taken over a later one's.
	c.radios.wifiBar.bar, c.radios.wifiBar.taken = wifiBar{}, 7
	c.wifiBarTake(6, wifiBar{state: wifiConnected, bars: 3, route: true})
	if s := c.frameStatus(); s.Wifi != "" {
		t.Fatalf("an earlier look taken: %q", s.Wifi)
	}
}

// A network change looks at once, off the loop; the tick looks again
// once wifiBarEvery has passed with the screen on, never with it off.
func TestWifiBarLooks(t *testing.T) {
	c := loopCore(t, t.TempDir())
	w := newSimWifi()
	_ = c.onLoop(func() error {
		c.wifi = w
		return nil
	})
	if err := w.connect("Kario-Guest", ui.WifiArgs{}); err != nil {
		t.Fatal(err)
	}
	shown := func(want string, bars int) {
		t.Helper()
		var s FrameStatus
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if _ = c.onLoop(func() error {
				s = c.frameStatus()
				return nil
			}); s.Wifi == want && s.WifiSignal == bars {
				return
			}
		}
		t.Fatalf("the bar shows %q %d, want %q %d", s.Wifi, s.WifiSignal, want, bars)
	}
	_ = c.onLoop(func() error {
		c.pushNetCheck(false)
		return nil
	})
	shown(wifiConnected, 3)
	_ = w.setEnabled(false)
	_ = c.onLoop(func() error {
		wb := &c.radios.wifiBar
		seq := wb.seq
		wb.at = time.Now()
		c.wifiBarTick()
		if wb.seq != seq {
			t.Error("looked again before wifiBarEvery")
		}
		wb.at, c.screen.off = time.Now().Add(-wifiBarEvery), true
		c.wifiBarTick()
		if wb.seq != seq {
			t.Error("looked with the screen off")
		}
		c.screen.off = false
		c.wifiBarTick()
		if wb.seq != seq+1 {
			t.Errorf("%d looks with the screen on, want 1", wb.seq-seq)
		}
		return nil
	})
	shown("", 0)
}
