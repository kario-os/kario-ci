package shell

import (
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/kario-os/kario/carddav"
)

// With the screen off the Shell asks iwd for no scan of its own while the
// station is connected: the network list waits for the screen, and
// network location scans only once the station is on another access
// point (or on none). At screen on the scans come back.
func TestWifiScreenOffScans(t *testing.T) {
	n := &fakeNet{name: "Kario-Test", typ: "open"}
	f, r := newFakeIwd(t, n)
	ap1, ap2 := fakeDev+"/ap1", fakeDev+"/ap2"
	set := func(state string, on, ap dbus.ObjectPath) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.state, f.on, f.ap = state, on, ap
	}
	step := 0
	look := func(what string, want int, do func() error) {
		t.Helper()
		step++
		r.mu.Lock()
		r.scanned = time.Time{}
		r.mu.Unlock()
		if err := do(); err != nil {
			t.Fatalf("%d (%s): %v", step, what, err)
		}
		f.mu.Lock()
		got := f.scans
		f.mu.Unlock()
		if got != want {
			t.Errorf("%d (%s): %d scans, want %d", step, what, got, want)
		}
	}
	list := func() error { _, err := r.state(); return err }
	locate := func() error { _, err := r.accessPoints(true); return err }
	set("connected", fakePath(n.name, n.typ), ap1)
	look("the list, screen on", 1, list)
	r.screenOff(true)
	look("the list, screen off", 1, list)
	look("location, screen off, first look on ap1", 2, locate)
	look("location, screen off, still on ap1", 2, locate)
	set("connected", fakePath(n.name, n.typ), ap2)
	look("location, screen off, roamed to ap2", 3, locate)
	look("location, screen off, still on ap2", 3, locate)
	set("connected", fakePath(n.name, n.typ), "")
	look("location, screen off, iwd naming the network only", 4, locate)
	look("location, screen off, still on the network", 4, locate)
	set("disconnected", "", "")
	look("location, screen off, on no network", 5, locate)
	look("location, screen off, still on none", 6, locate)
	look("the list, screen off, on no network", 6, list)
	set("connected", fakePath(n.name, n.typ), ap2)
	r.screenOff(false)
	look("the list, screen on again", 7, list)
	look("location, screen on, on ap2", 8, locate)
	look("location, screen on, still on ap2", 9, locate)
}

// A contacts or calendar sync asks whether Wi-Fi is up, with the screen
// off as often as not. It asked for the network list, which had iwd scan
// every time (the old code: one scan here); the link is enough.
func TestAccountSyncAsksWifiForNoScan(t *testing.T) {
	c := snapCore(t)
	n := &fakeNet{name: "Kario-Test", typ: "open"}
	f, r := newFakeIwd(t, n)
	f.state, f.on = "connected", fakePath(n.name, n.typ)
	c.wifi = r
	c.cfg.SKU.ID = "fajita"
	rec := &accountRecord{Books: []*bookRecord{{Book: carddav.Book{URL: "https://dav.example.org/kario/"}}}}
	ask := func() []bool {
		var got []bool
		c.accountNet(rec, func(online, metered bool) { got = []bool{online, metered} })
		pumpUntil(t, c, func() bool { return got != nil })
		return got
	}
	if got := ask(); !slices.Equal(got, []bool{true, false}) {
		t.Errorf("online, metered: %v, want on Wi-Fi", got)
	}
	f.mu.Lock()
	scans := f.scans
	f.state, f.on = "disconnected", ""
	f.mu.Unlock()
	if scans != 0 {
		t.Errorf("iwd asked for %d scans", scans)
	}
	if got := ask(); !slices.Equal(got, []bool{false, true}) {
		t.Errorf("off Wi-Fi without mobile data: %v", got)
	}
}

// At screen off the Shell turns Wi-Fi power save on where it is off; at
// screen on it leaves it on. Found off again, the line says whether it is
// the same interface (the 6T had it off before every suspend, report
// 011); a failure is logged once.
func TestWifiScreenOffPowerSave(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	log := screenLogTo(t)
	_, r := newFakeIwd(t, &fakeNet{name: "Kario-Test", typ: "open"})
	c.wifi = r
	radio := ath10kRadio()
	radio.ifaces[0].ps = false
	nl := &fakeWifi{rs: []wiphy{radio}}
	start := time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC)
	clock := start
	w := &wifiSleep{nl: nl, now: func() time.Time { return clock }}
	c.sleep.wifi = w
	count := func(n *int) int {
		nl.mu.Lock()
		defer nl.mu.Unlock()
		return *n
	}
	sets := func() int {
		nl.mu.Lock()
		defer nl.mu.Unlock()
		return len(nl.psSets)
	}
	psOff := func(i wiphyIface, err error) {
		nl.mu.Lock()
		defer nl.mu.Unlock()
		nl.rs[0].ifaces[0], nl.psErr = i, err
	}
	pump := func(what string, done func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !done(); {
			select {
			case f := <-c.ev:
				f()
			case <-time.After(5 * time.Millisecond):
			}
			if time.Now().After(end) {
				t.Fatalf("no %s:\n%s", what, log.String())
			}
		}
	}
	off := func(want string) {
		t.Helper()
		n := count(&nl.reads)
		c.screenOff("key")
		if !r.dark.Load() {
			t.Error("the Shell's scans go on with the screen off")
		}
		pump("look at the radios", func() bool { return count(&nl.reads) > n })
		// powerSave holds it until it is done.
		w.mu.Lock()
		w.mu.Unlock()
		if want != "" {
			line := "phone-shell: wifi: screen off: " + want + "\n"
			pump(line, func() bool { return strings.Contains(log.String(), line) })
		}
		c.Wake("key")
		if r.dark.Load() {
			t.Error("the Shell's scans wait with the screen on")
		}
	}
	off("Wi-Fi power save was off on wlan0; turned on")
	off("")
	if n := sets(); n != 1 {
		t.Errorf("power save set %d times, want once (on at the second screen off already)", n)
	}
	clock = start.Add(12 * time.Minute)
	psOff(wiphyIface{index: 3, name: "wlan0", station: true}, nil)
	off("Wi-Fi power save was off on wlan0 again, 12m0s after the Shell turned it on (the same interface); turned on")
	psOff(wiphyIface{index: 5, name: "wlan0", station: true}, nil)
	off("Wi-Fi power save was off on wlan0 again: a new interface (index 5, was 3); turned on")
	psOff(wiphyIface{index: 5, name: "wlan0", station: true}, syscall.EOPNOTSUPP)
	off("Wi-Fi power save off (wlan0: operation not supported)")
	off("")
	if got := strings.Count(log.String(), "power save off (wlan0"); got != 1 {
		t.Errorf("the failure logged %d times, want once:\n%s", got, log.String())
	}
	if got := strings.Count(log.String(), "wifi: screen off:"); got != 4 {
		t.Errorf("%d screen-off lines, want 4:\n%s", got, log.String())
	}
}
