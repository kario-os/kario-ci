package shell

import (
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/kario-os/kario/location"
	"github.com/kario-os/kario/ui"
)

// deepStandby has the phone in deep standby: on its battery, the screen off
// for deepAfterByTime with nothing keeping it awake (no accelerometer).
func deepStandby(t *testing.T, c *Core) {
	t.Helper()
	c.powerOverride = &Power{Level: 82}
	c.screen.off, c.screen.offAt = true, c.now().Add(-deepAfterByTime)
	c.standbyCheck()
	if c.standbyPhase() != standbyDeep {
		t.Fatalf("not in deep standby: %s (%s)", c.standbyPhase(), c.standby.why)
	}
}

// wifiNight is a bar phone with iwd's station for its Wi-Fi, its screen
// just gone off; its housekeeping runs without suspending.
type wifiNight struct {
	t *testing.T
	c *Core
	f *fakeIwd
}

func newWifiNight(t *testing.T, nets ...*fakeNet) *wifiNight {
	t.Helper()
	c := standbyCore(t, nil)
	c.sleep.allowed = false
	f, r := newFakeIwd(t, nets...)
	c.wifi = r
	return &wifiNight{t: t, c: c, f: f}
}

// wake is a wake off after the screen went off: the housekeeping, a
// maintenance window opened in it closing at the housekeeping windowAwake
// later, then iwd's own periodic scan where its timer runs out in the
// wake. It says whether a window opened.
func (n *wifiNight) wake(off time.Duration) bool {
	n.t.Helper()
	moveTo(n.c, n.c.screen.offAt.Add(off))
	n.c.sleep.woke = n.c.now()
	n.c.checkSleep()
	n.settle()
	window := n.c.inWindow(n.c.now())
	if window {
		moveTo(n.c, n.c.windows().last.Add(windowAwake))
		n.c.checkSleep()
		n.settle()
	}
	n.f.periodic()
	return window
}

// settle runs the loop until the hold's change off it is done, and the
// window waiting for it has opened.
func (n *wifiNight) settle() {
	n.t.Helper()
	pumpUntil(n.t, n.c, func() bool { return !n.c.radios.wifiHold.busy && !n.c.windowOpening() })
}

// counts is what iwd did so far: its periodic scans, a new station's
// scans as it came, Disconnects and power cycles.
func (n *wifiNight) counts() [4]int {
	n.f.mu.Lock()
	defer n.f.mu.Unlock()
	return [4]int{n.f.own, n.f.starts, n.f.disconnects, len(n.f.powered) / 2}
}

// iwdAddressed is the fake iwd's radio with an address on the network its
// station is on (the test's host has no wlan0).
type iwdAddressed struct{ *iwdRadio }

func (r iwdAddressed) link() (wifiLink, error) {
	l, err := r.iwdRadio.link()
	if l.ssid != "" {
		l.addr = "192.0.2.10"
	}
	return l, err
}

func (n *wifiNight) iwd() (own, disconnects int, powered []bool, auto bool) {
	n.f.mu.Lock()
	defer n.f.mu.Unlock()
	return n.f.own, n.f.disconnects, slices.Clone(n.f.powered), n.f.auto
}

// docs/28 §13.3: in deep standby iwd makes no scan of its own while the
// station is on no network, but for one look for a saved network in each
// maintenance window. A night of 15-minute wakes with the saved network
// out of range: iwd scans in every wake of light standby; deep standby
// has its autoconnect off by Disconnect; each window (periodic wakes 1, 2
// and 4) powers the device off and on, the new station quick-scans and,
// finding nothing, scans every channel once, and as the window closes
// Disconnect holds it again; the wakes between windows have no scan (the
// old code looked in no window: no power cycle until the morning). The
// screen on powers the device off and on, which gives the new station
// its autoconnect back.
func TestStandbyHoldsWifiScans(t *testing.T) {
	home := &fakeNet{name: "Home", typ: "psk", pass: fakePass, away: true}
	n := newWifiNight(t, home)
	n.f.save(t, home, fakePass)
	n.f.joins = true
	log := screenLogTo(t)
	for off := 15 * time.Minute; off < deepAfterByTime; off += 15 * time.Minute {
		n.wake(off)
	}
	if own, d, _, _ := n.iwd(); n.c.standbyPhase() != standbyLight || own != 3 || d != 0 {
		t.Fatalf("light standby: %s, iwd scanned %d times by itself (want 3), %d Disconnects", n.c.standbyPhase(), own, d)
	}
	windows := 0
	for off := deepAfterByTime; off <= 3*time.Hour; off += 15 * time.Minute {
		was := n.counts()
		deep := n.c.deepStandby()
		window := n.wake(off)
		now := n.counts()
		got := [4]int{now[0] - was[0], now[1] - was[1], now[2] - was[2], now[3] - was[3]}
		want := [4]int{}
		switch {
		case window:
			windows++
			want = [4]int{0, 2, 1, 1}
		case !deep:
			want = [4]int{0, 0, 1, 0}
		}
		if got != want {
			t.Errorf("the wake at %s (window %v): iwd's periodic scans, new stations' scans, Disconnects, power cycles %v, want %v",
				off, window, got, want)
		}
	}
	own, d, powered, auto := n.iwd()
	if n.c.standbyPhase() != standbyDeep || windows != 3 || own != 3 || d != 4 || auto || len(powered) != 6 || !n.c.radios.wifiHold.held {
		t.Fatalf("deep standby: %s, %d windows (want 3), iwd scanned %d times periodically in all (want 3: none deep), %d Disconnects (want 4), autoconnect %v, powered %v",
			n.c.standbyPhase(), windows, own, d, auto, powered)
	}
	if l := "phone-shell: wifi: deep standby: iwd's own scans held (the station is on no network)\n"; strings.Count(log.String(), l) != 1 {
		t.Errorf("%q logged %d times, want once:\n%s", l, strings.Count(log.String(), l), log.String())
	}
	for w := 1; w <= 3; w++ {
		hasAll(t, log.String(), fmt.Sprintf("phone-shell: wifi: maintenance window %d: iwd looks for a saved network: Wi-Fi turned off and on; iwd scanned and is on no network (", w),
			fmt.Sprintf("phone-shell: wifi: deep standby: iwd's own scans held (maintenance window %d over, the station is on no network)\n", w))
	}
	if r := n.c.standbyReport(); r["wifi_scans"] != "held" {
		t.Errorf("dump %v", r)
	}
	n.c.screen.off = false
	n.c.standbyCheck()
	n.settle()
	n.f.periodic()
	own, d, powered, auto = n.iwd()
	if len(powered) != 8 || powered[6] || !powered[7] || !auto || own != 4 || d != 4 {
		t.Fatalf("screen on: powered %v (want off, on once more), autoconnect %v, %d scans of its own (want 4)", powered, auto, own)
	}
	if l := "phone-shell: wifi: standby awake (screen on): iwd's own scans go on again: Wi-Fi turned off and on\n"; !strings.Contains(log.String(), l) {
		t.Errorf("no %q:\n%s", l, log.String())
	}
	if r := n.c.standbyReport(); r["wifi_scans"] != nil {
		t.Errorf("dump after the screen on %v", r)
	}
}

// A station on a network in deep standby is left alone (iwd does not
// scan while connected); once it is off its network, the next wake (a
// push's, before the first maintenance window) holds iwd's scans (the
// wake it left in has looked already).
func TestStandbyHoldsWifiScansOffANetwork(t *testing.T) {
	home := &fakeNet{name: "Home", typ: "open"}
	n := newWifiNight(t, home)
	n.f.state, n.f.on = "connected", fakePath(home.name, home.typ)
	n.wake(deepAfterByTime)
	if _, d, _, _ := n.iwd(); d != 0 || n.c.radios.wifiHold.held {
		t.Fatalf("on a network in deep standby: %d Disconnects", d)
	}
	n.f.mu.Lock()
	n.f.state, n.f.on = "disconnected", ""
	n.f.mu.Unlock()
	n.c.wifiStandby()
	n.settle()
	if _, d, _, _ := n.iwd(); d != 0 {
		t.Fatalf("looked again in the same wake: %d Disconnects", d)
	}
	n.wake(deepAfterByTime + 5*time.Minute)
	if own, d, _, auto := n.iwd(); d != 1 || auto || own != 0 || !n.c.radios.wifiHold.held {
		t.Fatalf("off its network, the next wake: %d Disconnects, autoconnect %v, %d scans of its own", d, auto, own)
	}
}

// Every way out of deep standby lets iwd scan again, motion and external
// power (to light standby) too. With no saved network iwd joins by itself
// the device is not powered off and on: there is nothing to join, and the
// user's next join turns autoconnect on.
func TestStandbyWifiScansAfterDeep(t *testing.T) {
	t.Run("external power", func(t *testing.T) {
		home := &fakeNet{name: "Home", typ: "psk", pass: fakePass}
		n := newWifiNight(t, home)
		n.f.save(t, home, fakePass)
		log := screenLogTo(t)
		n.wake(deepAfterByTime)
		n.c.powerOverride = &Power{Level: 82, Charging: true}
		n.wake(deepAfterByTime + 15*time.Minute)
		if own, _, powered, auto := n.iwd(); n.c.standbyPhase() != standbyLight || !slices.Equal(powered, []bool{false, true}) || !auto || own != 1 {
			t.Fatalf("on external power: %s, powered %v, autoconnect %v, %d scans of its own", n.c.standbyPhase(), powered, auto, own)
		}
		if l := "phone-shell: wifi: standby light (external power): iwd's own scans go on again: Wi-Fi turned off and on\n"; !strings.Contains(log.String(), l) {
			t.Errorf("no %q:\n%s", l, log.String())
		}
	})
	t.Run("motion", func(t *testing.T) {
		home := &fakeNet{name: "Home", typ: "psk", pass: fakePass}
		m := &fakeMotion{}
		n := newWifiNight(t, home)
		n.c.standby.motion = m
		n.f.save(t, home, fakePass)
		n.wake(deepAfter)
		if !n.c.radios.wifiHold.held {
			t.Fatal("not held in deep standby")
		}
		m.moved = true
		n.c.standbyMoved(readMotion(m))
		n.settle()
		if _, _, powered, auto := n.iwd(); n.c.standbyPhase() != standbyLight || !slices.Equal(powered, []bool{false, true}) || !auto {
			t.Fatalf("moved: %s, powered %v, autoconnect %v", n.c.standbyPhase(), powered, auto)
		}
	})
	t.Run("no saved network joined by itself", func(t *testing.T) {
		cafe := &fakeNet{name: "Cafe", typ: "psk", pass: fakePass, manual: true}
		n := newWifiNight(t, cafe)
		n.f.save(t, cafe, fakePass)
		log := screenLogTo(t)
		n.wake(deepAfterByTime)
		n.c.screen.off = false
		n.c.standbyCheck()
		n.settle()
		if _, d, powered, auto := n.iwd(); d != 1 || len(powered) != 0 || auto {
			t.Fatalf("screen on: %d Disconnects, powered %v, autoconnect %v", d, powered, auto)
		}
		if l := "iwd's own scans go on again: no saved network is joined automatically; autoconnect stays off until the next join\n"; !strings.Contains(log.String(), l) {
			t.Errorf("no %q:\n%s", l, log.String())
		}
		if err := n.c.wifi.connect("Cafe", ui.WifiArgs{SSID: "Cafe"}); err != nil {
			t.Fatal(err)
		}
		if _, _, _, auto := n.iwd(); !auto {
			t.Fatal("the user's join left autoconnect off")
		}
	})
}

// docs/28 §13.3: the saved network back in range in the night is joined
// in the next maintenance window, before the window's batch: the mail
// app's job, which asks for a network, runs on that Wi-Fi (the old code
// held iwd's scans until the morning, and the job waited for a network
// all night). The station is left on it when the window closes, and the
// windows after look for nothing.
func TestStandbyWifiJoinedInAWindow(t *testing.T) {
	home := &fakeNet{name: "Home", typ: "psk", pass: fakePass, away: true}
	n := newWifiNight(t, home)
	n.f.save(t, home, fakePass)
	n.f.joins = true
	c := n.c
	c.wifi = iwdAddressed{c.wifi.(*iwdRadio)}
	c.radios.meter.probe = func(string, net.IP, time.Duration) ([]byte, error) { return nil, nil }
	app := &App{M: &Manifest{ID: "org.example.mail"}, running: true, ready: true, frozen: true, out: make(chan outbound, 64)}
	c.apps = []*App{app}
	jobsWritten(t, c)
	mail := &job{App: app.M.ID, ID: "sync", Every: 15, Network: true, Next: c.screen.offAt.Add(deepAfterByTime)}
	c.jobs = []*job{mail}
	log := screenLogTo(t)
	ran := func() int {
		got := 0
		for more := true; more; {
			select {
			case o := <-app.out:
				if o.m.Event == ui.EventJob {
					got++
				}
			default:
				more = false
			}
		}
		return got
	}
	for off := 15 * time.Minute; off <= deepAfterByTime+15*time.Minute; off += 15 * time.Minute {
		n.wake(off)
	}
	if w := c.windows().n; w != 1 || mail.Runs != 0 || ran() != 0 || mail.held == "" {
		t.Fatalf("window 1, Home away: %d windows, the job ran %d times (held %q)", w, mail.Runs, mail.held)
	}
	n.f.mu.Lock()
	home.away = false
	n.f.mu.Unlock()
	if !n.wake(deepAfterByTime + 30*time.Minute) {
		t.Fatal("no window at periodic wake 2")
	}
	st, on := n.f.station()
	if mail.Runs != 1 || ran() != 1 || st != "connected" || on != fakePath(home.name, home.typ) {
		t.Fatalf("window 2, Home back: the job ran %d times (held %q), the station %s on %q", mail.Runs, mail.held, st, on)
	}
	if m := c.radios.meter.now; m.Kind != netWifi || m.SSID != "Home" {
		t.Errorf("the job's network: %+v, want Home's Wi-Fi", m)
	}
	_, d, powered, _ := n.iwd()
	if d != 2 || len(powered) != 4 || c.radios.wifiHold.held {
		t.Errorf("after window 2: %d Disconnects (want 2: deep standby, window 1 over), powered %v (want two looks), held %v", d, powered, c.radios.wifiHold.held)
	}
	hasAll(t, log.String(), `phone-shell: wifi: maintenance window 2: iwd looks for a saved network: Wi-Fi turned off and on; joined "Home" (`,
		"phone-shell: wifi: deep standby: maintenance window 2 over, the station is connected: left as it is\n")
	n.wake(deepAfterByTime + 45*time.Minute)
	if !n.wake(deepAfterByTime + time.Hour) {
		t.Fatal("no window at periodic wake 4")
	}
	st, _ = n.f.station()
	if _, d, powered, _ := n.iwd(); st != "connected" || d != 2 || len(powered) != 4 || mail.Runs != 2 || ran() != 1 {
		t.Errorf("window 3, on Home: the station %s, %d Disconnects, powered %v, the job ran %d times", st, d, powered, mail.Runs)
	}
}

// iwd started again in deep standby (systemd restarts it) has a new
// station, which autoconnects. Told by iwd's InterfacesAdded, the Shell
// holds it again at once, and it scans no more in the wakes after (it
// went on scanning until the morning, which then powered the device off
// and on once more for nothing). The Shell's own power cycle in a window,
// a new station too, is not held while the window lets it look.
func TestStandbyWifiNewStation(t *testing.T) {
	home := &fakeNet{name: "Home", typ: "psk", pass: fakePass, away: true}
	n := newWifiNight(t, home)
	n.f.save(t, home, fakePass)
	log := screenLogTo(t)
	n.wake(deepAfterByTime)
	if !n.c.radios.wifiHold.held {
		t.Fatal("not held in deep standby")
	}
	n.f.restart()
	n.c.wifiNewStation()
	n.settle()
	if _, d, _, auto := n.iwd(); d != 2 || auto || !n.c.radios.wifiHold.held {
		t.Fatalf("iwd started again: %d Disconnects (want 2), autoconnect %v, held %v", d, auto, n.c.radios.wifiHold.held)
	}
	hasAll(t, log.String(), "phone-shell: wifi: deep standby: iwd made a new station, which scans by itself; holding it again\n")
	n.wake(deepAfterByTime + 5*time.Minute)
	n.wake(deepAfterByTime + 10*time.Minute)
	if own, d, _, _ := n.iwd(); own != 0 || d != 2 {
		t.Fatalf("the wakes after: %d scans of its own, %d Disconnects", own, d)
	}

	moveTo(n.c, n.c.screen.offAt.Add(deepAfterByTime+15*time.Minute))
	n.c.sleep.woke = n.c.now()
	n.c.checkSleep()
	n.c.wifiNewStation()
	n.settle()
	if !n.c.inWindow(n.c.now()) || n.c.radios.wifiHold.held {
		t.Fatalf("window 1: open %v, held %v", n.c.inWindow(n.c.now()), n.c.radios.wifiHold.held)
	}
	n.c.wifiNewStation()
	n.settle()
	if _, d, powered, auto := n.iwd(); d != 2 || len(powered) != 2 || !auto {
		t.Fatalf("window 1's own new station: %d Disconnects (want 2), powered %v, autoconnect %v", d, powered, auto)
	}
}

// iwd's InterfacesAdded for a station (iwd started again, the device
// added again) reaches the Shell; those of its other objects, and
// another sender's, do not.
func TestIwdNewStationSignal(t *testing.T) {
	addr := testBus(t)
	iwd := startIwdBus(t, addr)
	conn, other := busConn(t, addr), busConn(t, addr)
	got := make(chan dbus.ObjectPath, 4)
	if err := watchStations(conn, func(p dbus.ObjectPath) { got <- p }); err != nil {
		t.Fatal(err)
	}
	emit := func(from *dbus.Conn, p dbus.ObjectPath, iface string) {
		t.Helper()
		if err := from.Emit("/", "org.freedesktop.DBus.ObjectManager.InterfacesAdded", p, map[string]map[string]dbus.Variant{iface: {"State": dbus.MakeVariant("disconnected")}}); err != nil {
			t.Fatal(err)
		}
	}
	emit(other, "/net/connman/iwd/9/9", iwdSta)
	emit(iwd.conn, fakePath("Home", "psk"), iwdNet)
	emit(iwd.conn, fakeDev, iwdSta)
	select {
	case p := <-got:
		if p != fakeDev {
			t.Errorf("told of a station at %s, want %s", p, fakeDev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no station told")
	}
	select {
	case p := <-got:
		t.Errorf("told of %s too", p)
	case <-time.After(200 * time.Millisecond):
	}
}

// The network location's own scans: with the screen off it scans while
// the station is on no network (the old code in deep standby too); in deep
// standby it asks for none, and still places the phone by what iwd has
// and the cell; the parent's request has it scan.
func TestStandbyNetworkLocationScans(t *testing.T) {
	maps := locApp("com.example.maps")
	lt := newLocTest(t, maps)
	lt.withNet()
	f, r := newFakeIwd(t, &fakeNet{name: "Kario-Test", typ: "open"})
	r.screenOff(true)
	lt.c.wifi = r
	lt.grant(maps, "granted")
	lt.c.fg = maps
	lt.req(maps, ui.CapLocationWatch, nil)
	lt.reply(maps)
	lt.pump("the receiver on", lt.gnss.on.Load)
	look := func(what string, scans, lookups int) {
		t.Helper()
		r.mu.Lock()
		r.scanned = time.Time{}
		r.mu.Unlock()
		lt.lookup()
		f.mu.Lock()
		got := f.scans
		f.mu.Unlock()
		st := lt.c.loc.net.loc.Stats()
		if got != scans || st.Requests+st.Cached != lookups {
			t.Fatalf("%s: %d scans (want %d), %d lookups (want %d)", what, got, scans, st.Requests+st.Cached, lookups)
		}
	}
	look("screen off, on no network", 1, 1)
	deepStandby(t, lt.c)
	lt.pump("the hold", func() bool { return !lt.c.radios.wifiHold.busy })
	look("deep standby", 1, 2)
	lt.c.parental.remote.locate = "r1"
	look("deep standby, the parent asking", 2, 3)
}

// Location in deep standby (docs/28 §13.3, the battery saver's rule): an
// app allowed it all the time gets none out of the foreground, and says
// why; its watch pauses, the receiver goes off and the app may freeze.
// The screen on wakes it, and the watch goes on. The app in front still
// has it; one never allowed it all the time hears the usual reason, and
// with the battery saver on too the saver is named.
func TestStandbyLocation(t *testing.T) {
	maps, fg, other := locApp("com.example.maps"), locApp("com.example.fg"), locApp("com.example.other")
	maps.M.Permissions = append(maps.M.Permissions, ui.PermLocationBackground)
	maps.M.Background = []string{"location"}
	lt := newLocTest(t, maps, fg, other)
	c := lt.c
	lt.grant(maps, "granted")
	c.broker.perms[maps.M.ID][ui.PermLocationBackground] = "granted"
	lt.grant(other, "granted")
	c.setForeground(maps)
	lt.req(maps, ui.CapLocationWatch, nil)
	lt.reply(maps)
	lt.pump("the receiver on", lt.gnss.on.Load)
	c.setForeground(fg)
	w := c.loc.watches[maps]
	if !c.locActive(w) || !c.runsInBackground(maps) || !c.locNeeded() {
		t.Fatal("not watching in the background before deep standby")
	}
	deepStandby(t, c)
	if c.locActive(w) || c.runsInBackground(maps) || c.locNeeded() || c.loc.idleAt.IsZero() {
		t.Fatalf("deep standby: watching %v, kept running %v, receiver needed %v, idle since %v", c.locActive(w), c.runsInBackground(maps), c.locNeeded(), c.loc.idleAt)
	}
	lt.req(maps, ui.CapLocationGet, nil)
	if r := lt.reply(maps); r.Err != ui.ErrLocationStandby {
		t.Fatalf("a get in the background: %+v", r)
	}
	if err := c.locRefused(other, ui.CapLocationGet, other.M.ID); err == nil || err.Error() != ui.ErrLocationBackground {
		t.Fatalf("never allowed all the time: %v", err)
	}
	c.saver.on = true
	if err := c.locRefused(maps, ui.CapLocationGet, maps.M.ID); err == nil || err.Error() != ui.ErrLocationSaver {
		t.Fatalf("deep standby with the battery saver: %v", err)
	}
	c.saver.on = false
	if err := c.locCheck(fg, fg.M.ID); err != nil {
		t.Fatalf("in front, in deep standby: %v", err)
	}
	maps.frozen = true
	c.screen.off = false
	c.standbyCheck()
	if maps.frozen || !c.locActive(w) || !c.runsInBackground(maps) || !c.locNeeded() {
		t.Fatalf("screen on: frozen %v, watching %v", maps.frozen, c.locActive(w))
	}
}

// The parent asking where the phone is in deep standby: the receiver
// goes on and the answer goes back, as in light standby.
func TestFamilyLocateInDeepStandby(t *testing.T) {
	ft := newFamTest(t)
	c, f := ft.c, ft.c.family()
	id := ft.bind()
	ft.tick()
	deepStandby(t, c)
	req, _ := ft.srv.Locate(id)
	ft.tick()
	if f.locate != req || !c.loc.running {
		t.Fatalf("not locating in deep standby: %q, receiver %v", f.locate, c.loc.running)
	}
	ft.fix(location.Fix{Lat: 31.2304, Lon: 121.4737, AccuracyM: 8})
	ft.pump("the answer", func() bool { s, _ := ft.srv.Device(id); return s.Location != nil })
	if s, _ := ft.srv.Device(id); s.Location.Lat != 31.2304 || s.Location.Request != req {
		t.Fatalf("location: %+v", s.Location)
	}
}
