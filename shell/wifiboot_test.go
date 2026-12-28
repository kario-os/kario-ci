package shell

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

var bootFast = wifiBootTimes{device: 150 * time.Millisecond, power: 100 * time.Millisecond, join: 300 * time.Millisecond,
	settle: 200 * time.Millisecond, poll: 5 * time.Millisecond}

// bootCore is a Shell on the fake iwd whose boot watch has short bounds.
func bootCore(t *testing.T, nets ...*fakeNet) (*Core, *fakeIwd, *syncBuffer) {
	t.Helper()
	c := localeCore(t)
	buf := &syncBuffer{}
	c.log = log.New(buf, "", 0)
	c.ev = make(chan func(), 64)
	f, r := newFakeIwd(t, nets...)
	c.wifi = r
	c.radios.wifiBoot.times = &bootFast
	return c, f, buf
}

// bootDone runs the loop until the boot's watch is over.
func bootDone(t *testing.T, c *Core) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for c.radios.wifiBoot.on {
		select {
		case f := <-c.ev:
			f()
		case <-deadline:
			t.Fatal("the boot's watch did not end")
		}
	}
}

func hasAll(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("no %q in the log:\n%s", w, got)
		}
	}
}

// Owner, image 016: after a reboot the phone stayed off the saved 5 GHz
// network until the user joined it again. iwd on no network a while after
// the radio came up, the saved network in range: the Shell joins it and
// says why.
func TestWifiBootJoinsTheSavedNetwork(t *testing.T) {
	n := &fakeNet{name: "AX6000_5G", typ: "psk", pass: fakePass}
	c, f, buf := bootCore(t, n, &fakeNet{name: "Cafe", typ: "open"})
	f.save(t, n, fakePass)
	f.kernel = []string{"wlan0: send auth to " + fakeBSS + " (try 3/3)", "wlan0: authentication with " + fakeBSS + " timed out", "systemd[1]: Started"}
	c.wifiAtBoot()
	bootDone(t, c)
	if st, on := f.station(); st != "connected" || on != fakePath(n.name, n.typ) {
		t.Fatalf("after the boot the station is %s on %q, want on AX6000_5G", st, on)
	}
	got := buf.String()
	hasAll(t, got, "wifi: at boot: wlan0 up ", `saved: "AX6000_5G"`,
		"wifi: at boot: iwd is on no network ", `(station disconnected); "AX6000_5G" (saved, -55 dBm) is in range: joining it`,
		"wifi: at boot: iwd's and the kernel's lines of the join:\n  wlan0: send auth to <mac> (try 3/3)\n  wlan0: authentication with <mac> timed out\n",
		`wifi: at boot: joined "AX6000_5G" at the Shell's request `)
	if strings.Contains(got, fakeBSS) || strings.Contains(got, "systemd[1]") {
		t.Errorf("an address or another line in the log:\n%s", got)
	}
}

func TestWifiBootIwdJoinsByItself(t *testing.T) {
	n := &fakeNet{name: "AX6000_5G", typ: "psk", pass: fakePass}
	c, f, buf := bootCore(t, n)
	f.save(t, n, fakePass)
	f.autoconnect(n, 100*time.Millisecond)
	c.wifiAtBoot()
	bootDone(t, c)
	hasAll(t, buf.String(), `station connecting "AX6000_5G"`, `wifi: at boot: iwd joined "AX6000_5G" by itself `)
	if f.registered != 0 {
		t.Errorf("the Shell joined too (%d agents)", f.registered)
	}
	if st, _ := f.station(); st != "connected" {
		t.Errorf("station %s", st)
	}
}

// bootRegIwd is iwd's radio whose countries are recorded with the
// station's state at the time.
type bootRegIwd struct {
	*iwdRadio
	f   *fakeIwd
	set []string
}

func (w *bootRegIwd) setCountry(alpha2 string) error {
	st, _ := w.f.station()
	w.set = append(w.set, alpha2+" "+st)
	return nil
}

// The Shell set the country (wifireg.go, new in image 016) as it started,
// while iwd was joining: a new country has ath10k reload its channels. It
// waits for the join now.
func TestWifiBootCountryWaitsForTheJoin(t *testing.T) {
	n := &fakeNet{name: "AX6000_5G", typ: "psk", pass: fakePass}
	c, f, buf := bootCore(t, n)
	w := &bootRegIwd{iwdRadio: c.wifi.(*iwdRadio), f: f}
	c.wifi = w
	c.settings.SimRegion = "CN"
	f.save(t, n, fakePass)
	f.autoconnect(n, 150*time.Millisecond)
	// As New does: the radios, then the country.
	c.wifiAtBoot()
	c.applyWifiCountry()
	if len(w.set) != 0 {
		t.Fatalf("the country set while iwd joins: %v", w.set)
	}
	c.applyWifiCountry()
	bootDone(t, c)
	if len(w.set) != 1 || w.set[0] != "CN connected" || c.locale.wifiCountry != "CN" {
		t.Fatalf("after the join: %v (%q), want CN set once, on the network", w.set, c.locale.wifiCountry)
	}
	got := buf.String()
	if strings.Count(got, "wifi: country CN (sim) waits for the boot's Wi-Fi join\n") != 1 || !strings.Contains(got, "wifi: country CN (sim)\n") {
		t.Errorf("the log:\n%s", got)
	}
	if i, j := strings.Index(got, "wifi: at boot: iwd joined"), strings.Index(got, "wifi: country CN (sim)\n"); i < 0 || j < i {
		t.Errorf("the country before the join's end:\n%s", got)
	}
}

func TestWifiBootKeepsThePhoneAwake(t *testing.T) {
	c := snapCore(t)
	screenOffAWhile(c)
	s := newSimWifi()
	s.nets[0].Known = true
	c.wifi = s
	c.radios.wifiBoot.times = &wifiBootTimes{device: time.Second, power: time.Second, join: 200 * time.Millisecond,
		settle: 100 * time.Millisecond, poll: 5 * time.Millisecond}
	c.wifiAtBoot()
	if _, why := c.nextSleep(); why != "Wi-Fi joining at boot" {
		t.Fatalf("during the boot's join: %q", why)
	}
	c.radios.wifiBoot.until = c.now().Add(-time.Second)
	if _, why := c.nextSleep(); why == "Wi-Fi joining at boot" {
		t.Fatal("held past its bound")
	}
	c.radios.wifiBoot.until = c.now().Add(wifiBootHold)
	bootDone(t, c)
	if _, why := c.nextSleep(); why == "Wi-Fi joining at boot" {
		t.Fatal("held after the join")
	}
	if l, _ := s.link(); l.ssid != "Kario-Office" {
		t.Errorf("on %q", l.ssid)
	}
}

func TestWifiBootSavedNetworkNotJoinedAutomatically(t *testing.T) {
	n := &fakeNet{name: "Kario Test_2G", typ: "psk", pass: fakePass, manual: true}
	c, f, buf := bootCore(t, n)
	f.save(t, n, fakePass)
	c.wifiAtBoot()
	bootDone(t, c)
	hasAll(t, buf.String(), `saved: "Kario Test_2G" (AutoConnect off)`, "no saved network is joined automatically (AutoConnect off); not joining")
	if f.registered != 0 {
		t.Error("the Shell joined it")
	}
}

func TestWifiBootInAirplaneMode(t *testing.T) {
	n := &fakeNet{name: "AX6000_5G", typ: "psk", pass: fakePass}
	c, f, buf := bootCore(t, n)
	f.save(t, n, fakePass)
	c.settings.Airplane = true
	c.wifiAtBoot()
	bootDone(t, c)
	hasAll(t, buf.String(), "wifi: at boot: not joining: airplane mode is on\n")
	if f.registered != 0 {
		t.Error("the Shell joined in airplane mode")
	}
	c.settings.AirplaneWifi, c.settings.KeepWifi = true, true
	c.wifiAtBoot()
	bootDone(t, c)
	hasAll(t, buf.String(), `joined "AX6000_5G" at the Shell's request`)
}

// With Wi-Fi off (the user's switch, airplane mode) the watch says why and
// holds nothing: the country is set at once and the phone may sleep.
func TestWifiBootWhenWifiIsOff(t *testing.T) {
	for _, tc := range []struct {
		name string
		s    func(*sysSettings)
		said string
	}{
		{"the user's switch", func(s *sysSettings) { s.WifiOff = true }, "wifi: at boot: not joining: Wi-Fi is off\n"},
		{"airplane mode", func(s *sysSettings) { s.Airplane = true }, "wifi: at boot: not joining: airplane mode is on\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := &fakeNet{name: "AX6000_5G", typ: "psk", pass: fakePass}
			c, f, buf := bootCore(t, n)
			w := &bootRegIwd{iwdRadio: c.wifi.(*iwdRadio), f: f}
			c.wifi = w
			c.settings.SimRegion = "CN"
			tc.s(&c.settings)
			f.save(t, n, fakePass)
			c.wifiAtBoot()
			if b := &c.radios.wifiBoot; b.on || b.holding(c.now()) {
				t.Fatal("the watch holds the country and the phone's sleep")
			}
			c.applyWifiCountry()
			if len(w.set) != 1 || c.locale.wifiCountry != "CN" {
				t.Errorf("country %v (%q), want CN set at once", w.set, c.locale.wifiCountry)
			}
			hasAll(t, buf.String(), tc.said)
			if strings.Contains(buf.String(), "waits for the boot's Wi-Fi join") || f.registered != 0 {
				t.Errorf("waited or joined (%d agents):\n%s", f.registered, buf.String())
			}
		})
	}
}

// bootScript is a radio whose look at a time after the first, with the
// scans asked for so far, is look's.
type bootScript struct {
	mu     sync.Mutex
	first  time.Time
	look   func(at time.Duration, scans int) wifiBootLook
	scans  int
	joined []string
}

func (b *bootScript) bootLook() (wifiBootLook, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.first.IsZero() {
		b.first = time.Now()
	}
	return b.look(time.Since(b.first), b.scans), nil
}

func (b *bootScript) bootScan() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.scans++
	return nil
}

func (b *bootScript) connect(ssid string, _ ui.WifiArgs) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.joined = append(b.joined, ssid)
	return nil
}

func TestWifiBootWatch(t *testing.T) {
	home := []bootSaved{{ssid: "Home", auto: true}}
	cafe := []bootNet{{ssid: "Cafe", dbm: -60}}
	both := []bootNet{{ssid: "Home", dbm: -48, saved: true}, {ssid: "Cafe", dbm: -60}}
	look := func(state, on string, saved []bootSaved, seen []bootNet) wifiBootLook {
		return wifiBootLook{ifname: "wlan0", powered: true, state: state, on: on, saved: saved, seen: seen}
	}
	for _, tc := range []struct {
		name   string
		off    string
		user   bool
		look   func(at time.Duration, scans int) wifiBootLook
		said   string
		joined string
		scans  int
	}{
		{name: "hotspot", off: "the personal hotspot is on", said: "not joining: the personal hotspot is on"},
		{name: "no device", look: func(time.Duration, int) wifiBootLook { return wifiBootLook{} },
			said: "after the Shell started (iwd lists none); nothing to join"},
		{name: "off", look: func(time.Duration, int) wifiBootLook { return wifiBootLook{ifname: "wlan0"} },
			said: "wlan0 is off (turned off, or blocked by rfkill); not joining"},
		{name: "late device", joined: "Home", said: `joined "Home" at the Shell's request`,
			look: func(at time.Duration, _ int) wifiBootLook {
				if at < 50*time.Millisecond {
					return wifiBootLook{}
				}
				return look("disconnected", "", home, both)
			}},
		{name: "already on", look: func(time.Duration, int) wifiBootLook { return look("connected", "Home", home, both) },
			said: `iwd was on "Home" already`},
		{name: "nothing saved", look: func(time.Duration, int) wifiBootLook { return look("disconnected", "", nil, cafe) },
			said: "no saved network; nothing to join"},
		{name: "out of range", scans: 1, look: func(time.Duration, int) wifiBootLook { return look("disconnected", "", home, cafe) },
			said: `(station disconnected); no saved network it joins by itself is in range (saved: "Home"; in range: "Cafe" (-60 dBm))`},
		{name: "found by the Shell's scan", scans: 1, joined: "Home", said: `"Home" (saved, -48 dBm) is in range: joining it`,
			look: func(at time.Duration, scans int) wifiBootLook {
				switch {
				case scans == 0:
					return look("disconnected", "", home, cafe)
				case at < 380*time.Millisecond:
					l := look("disconnected", "", home, cafe)
					l.scanning = true
					return l
				}
				return look("disconnected", "", home, both)
			}},
		{name: "iwd joins after the Shell's scan", scans: 1, said: `iwd joined "Home" by itself after the Shell's scan`,
			look: func(_ time.Duration, scans int) wifiBootLook {
				if scans == 0 {
					return look("disconnected", "", home, cafe)
				}
				return look("connected", "Home", home, both)
			}},
		{name: "a slow join under way", said: `iwd joined "Home" by itself `,
			look: func(at time.Duration, _ int) wifiBootLook {
				switch {
				case at < 100*time.Millisecond:
					return look("disconnected", "", home, both)
				case at < 400*time.Millisecond:
					return look("connecting", "Home", home, both)
				}
				return look("connected", "Home", home, both)
			}},
		{name: "a join that does not end", joined: "Home",
			said: `(station disconnected, then connecting "Home"); "Home" (saved, -48 dBm) is in range: joining it`,
			look: func(at time.Duration, _ int) wifiBootLook {
				if at < 100*time.Millisecond {
					return look("disconnected", "", home, both)
				}
				return look("connecting", "Home", home, both)
			}},
		{name: "the user", user: true, look: func(time.Duration, int) wifiBootLook { return look("disconnected", "", home, both) },
			said: bootUserActed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &bootScript{look: tc.look}
			var lines []string
			var mu sync.Mutex
			w := &bootWatch{b: b, off: tc.off, t: bootFast, user: func() bool { return tc.user },
				logf: func(format string, v ...any) {
					mu.Lock()
					defer mu.Unlock()
					lines = append(lines, strings.TrimSpace(strings.ReplaceAll(fmt.Sprintf(format, v...), "\n", " | ")))
				},
				join: func(ssid string) error { return b.connect(ssid, ui.WifiArgs{}) }}
			joined := w.run()
			got := strings.Join(lines, "\n")
			if !strings.Contains(got, tc.said) || !strings.HasSuffix(got, "wifi: at boot: "+w.said) {
				t.Errorf("said %q, want %q in the log:\n%s", w.said, tc.said, got)
			}
			if joined != (tc.joined != "") || strings.Join(b.joined, ",") != tc.joined {
				t.Errorf("joined %v %v, want %q", joined, b.joined, tc.joined)
			}
			if b.scans != tc.scans {
				t.Errorf("%d scans, want %d", b.scans, tc.scans)
			}
		})
	}
}
