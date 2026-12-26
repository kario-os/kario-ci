package shell

import (
	"encoding/binary"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"golang.org/x/sys/unix"
)

// fakeLeaseKernel is the kernel's clocks and the station's address as iwd
// wrote it: the monotonic clock moves with the time awake, the boot clock
// with that and the time asleep. iwd wrote the address with lease as its
// lifetime at written; it writes it again after each Disconnect of iwd's
// (the join after it brings a new lease). none: no address with a lifetime.
type fakeLeaseKernel struct {
	mu             sync.Mutex
	mono, boot     time.Duration
	lease, written time.Duration
	none           bool
	iwd            *fakeIwd
	joins          int
}

func newFakeLeaseKernel(iwd *fakeIwd) *fakeLeaseKernel {
	return &fakeLeaseKernel{mono: time.Hour, boot: time.Hour, lease: 2 * time.Hour, written: time.Hour, iwd: iwd}
}

func (k *fakeLeaseKernel) clocks() (time.Duration, time.Duration) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.mono, k.boot
}

func (k *fakeLeaseKernel) address(ifname string) (leaseAddr, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.iwd != nil {
		k.iwd.mu.Lock()
		if n := k.iwd.disconnects; n != k.joins {
			k.joins, k.written = n, k.mono
		}
		k.iwd.mu.Unlock()
	}
	if k.none || ifname != "wlan0" {
		return leaseAddr{}, false, nil
	}
	return leaseAddr{addr: "192.168.1.23", valid: max(k.lease-(k.mono-k.written), 0), written: k.written}, true, nil
}

func (k *fakeLeaseKernel) pass(awake, asleep time.Duration) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.mono += awake
	k.boot += awake + asleep
}

// renewed is iwd renewing the lease itself, now.
func (k *fakeLeaseKernel) renewed() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.written = k.mono
}

// leaseSleeper sleeps for asleep on the fake kernel's clocks; woke, if
// set, is what the wake brought, posted as the phone resumes.
type leaseSleeper struct {
	c      *Core
	k      *fakeLeaseKernel
	asleep time.Duration
	woke   func()
}

func (s *leaseSleeper) Mode() string           { return "mem" }
func (s *leaseSleeper) Count() (string, error) { return "1", nil }
func (s *leaseSleeper) Sleep(string, time.Time) error {
	s.k.pass(0, s.asleep)
	if s.woke != nil {
		s.c.Post(s.woke)
	}
	return nil
}
func (s *leaseSleeper) WokenBy() string     { return "rtc" }
func (s *leaseSleeper) WakeLocks() []string { return nil }

// The owner's question after wt-wifisleep: Wi-Fi stays connected while
// the phone sleeps, but iwd's DHCP renewal timer (ell's T1, on the
// monotonic clock) counts only the time awake, so the router's lease runs
// out first. After a resume that took the time since the lease was granted
// past T1 the Shell has iwd join the network again, once, and logs it; a
// short sleep leaves it alone, sleeps add up; a call that woke the phone or
// the hotspot puts it off, said once, until a resume without them.
func TestLeaseRenewedAfterLongSleep(t *testing.T) {
	if !alone(t) {
		return
	}
	const renewed = `wifi: the DHCP lease on wlan0 (192.168.1.23, 2h0m0s; renewal due after 1h0m0s) was granted 1h11m0s ago, 1h10m0s of it asleep, which iwd's timer does not count; renewed by joining "Home" again`
	for _, tc := range []struct {
		name    string
		sleeps  []time.Duration
		held    int    // the first sleeps woken by a call, or with the hotspot on
		hotspot bool   // the hotspot rather than a call
		want    string // in the log; "" nothing of the lease
	}{
		{name: "a sleep past T1", sleeps: []time.Duration{70 * time.Minute}, want: renewed},
		{name: "a short sleep", sleeps: []time.Duration{30 * time.Minute}},
		{name: "short sleeps past T1", sleeps: []time.Duration{25 * time.Minute, 25 * time.Minute, 25 * time.Minute},
			want: "was granted 1h18m0s ago, 1h15m0s of it asleep, which iwd's timer does not count; renewed by joining"},
		{name: "a call", sleeps: []time.Duration{70 * time.Minute, 5 * time.Minute, 5 * time.Minute}, held: 2,
			want: "of it asleep, which iwd's timer does not count; not renewed now (call)"},
		{name: "the hotspot", sleeps: []time.Duration{70 * time.Minute, 5 * time.Minute, 5 * time.Minute}, held: 2, hotspot: true,
			want: "of it asleep, which iwd's timer does not count; not renewed now (hotspot on)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := snapCore(t)
			log := screenLogTo(t)
			home := &fakeNet{name: "Home", typ: "psk", pass: fakePass}
			f, r := newFakeIwd(t, home)
			f.save(t, home, fakePass)
			f.state, f.on = "connected", fakePath(home.name, home.typ)
			k := newFakeLeaseKernel(f)
			s := &leaseSleeper{c: c, k: k}
			c.wifi = r
			c.sleep.sys, c.sleep.allowed, c.sleep.lease = s, true, newWifiLease(k, 0)
			for i, d := range tc.sleeps {
				k.pass(time.Minute, 0)
				held := i < tc.held
				c.hotspot.on = held && tc.hotspot
				c.cells, s.woke = nil, nil
				if held && !tc.hotspot {
					s.woke = func() { c.cells = map[string]ui.TelCall{"c1": {ID: "c1", State: "incoming"}} }
				}
				s.asleep = d
				c.screenOff("timeout")
				c.screen.offAt = c.now().Add(-time.Minute)
				c.sleep.woke = time.Time{}
				c.checkSleep()
				if !c.sleep.going {
					t.Fatalf("sleep %d: no sleep: %s", i+1, c.sleep.why)
				}
				pumpUntil(t, c, func() bool { return !c.sleep.going && !c.sleep.renewing })
			}
			f.mu.Lock()
			disconnects, state := f.disconnects, f.state
			f.mu.Unlock()
			got := log.String()
			switch {
			case tc.want == "":
				if disconnects != 0 || strings.Contains(got, "wifi:") {
					t.Errorf("%d joins again; log:\n%s", disconnects, got)
				}
			case !strings.Contains(got, tc.want):
				t.Errorf("the log lacks %q:\n%s", tc.want, got)
			}
			if tc.want != "" && (disconnects != 1 || state != "connected") {
				t.Errorf("%d joins again, the station %s, want one and connected; log:\n%s", disconnects, state, got)
			}
			if tc.held > 0 && strings.Count(got, "not renewed now") != 1 {
				t.Errorf("the renewal put off logged %d times, want once:\n%s", strings.Count(got, "not renewed now"), got)
			}
		})
	}
}

// The lease's arithmetic: the time asleep counts from the resume before
// iwd last wrote the address, not from an older one; iwd's own timer, once
// the time awake reaches T1, is iwd's to act on; a static address has no
// lease.
func TestWifiLeaseDue(t *testing.T) {
	type step struct {
		awake, asleep time.Duration
		renewed       bool // iwd renews the lease as the time awake starts
	}
	for _, c := range []struct {
		name  string
		steps []step
		none  bool
		due   bool
	}{
		{name: "asleep past T1", steps: []step{{awake: time.Minute, asleep: time.Hour}}, due: true},
		{name: "asleep short of T1", steps: []step{{awake: time.Minute, asleep: 58 * time.Minute}}},
		{name: "sleeps before the renewal do not count", steps: []step{
			{awake: time.Minute, asleep: 50 * time.Minute}, {awake: time.Minute, renewed: true, asleep: 50 * time.Minute}}},
		{name: "sleeps after it do", steps: []step{
			{awake: time.Minute, renewed: true, asleep: 30 * time.Minute}, {awake: time.Minute, asleep: 30 * time.Minute}}, due: true},
		{name: "iwd's T1 reached awake", steps: []step{{awake: 61 * time.Minute, asleep: time.Hour}}},
		{name: "no lease", steps: []step{{awake: time.Minute, asleep: 5 * time.Hour}}, none: true},
	} {
		k := newFakeLeaseKernel(nil)
		k.none = c.none
		w := newWifiLease(k, 0)
		var l leaseState
		var due bool
		for _, s := range c.steps {
			if s.renewed {
				k.renewed()
			}
			k.pass(s.awake, 0)
			k.pass(0, s.asleep)
			w.resumed()
			var err error
			if l, due, err = w.check("wlan0"); err != nil {
				t.Fatal(err)
			}
		}
		if due != c.due {
			t.Errorf("%s: due %v, want %v (%+v)", c.name, due, c.due, l)
		}
	}
}

// With the screen on the renewal waits for it to go off, as long as the
// router's lease runs: the user would see Wi-Fi drop for a moment.
func TestLeaseHold(t *testing.T) {
	c := snapCore(t)
	c.screen.off = false
	l := leaseState{lease: 2 * time.Hour, t1: time.Hour, awake: time.Minute, asleep: time.Hour}
	if got := c.leaseHold(l); got != "screen on" {
		t.Errorf("screen on: %q, want screen on", got)
	}
	l.asleep = 3 * time.Hour
	if got := c.leaseHold(l); got != "" {
		t.Errorf("screen on, the lease over: %q, want none", got)
	}
	c.screen.off = true
	l.asleep = time.Hour
	if got := c.leaseHold(l); got != "" {
		t.Errorf("screen off: %q, want none", got)
	}
}

// reconnect leaves the network and joins it again; a Connect refused at
// once leaves iwd's autoconnect off after the Disconnect, so the device is
// powered off and on.
func TestIwdReconnect(t *testing.T) {
	home := &fakeNet{name: "Home", typ: "psk", pass: fakePass}
	f, r := newFakeIwd(t, home)
	f.save(t, home, fakePass)
	f.state, f.on = "connected", fakePath(home.name, home.typ)
	if ssid, err := r.reconnect(); ssid != "Home" || err != nil {
		t.Fatalf("reconnect: %q, %v", ssid, err)
	}
	if st, on := f.station(); f.disconnects != 1 || st != "connected" || on != fakePath(home.name, home.typ) || len(f.powered) != 0 {
		t.Errorf("after reconnect: %d disconnects, %s on %s, powered %v", f.disconnects, st, on, f.powered)
	}
	home.tries = []string{"NotSupported"}
	_, err := r.reconnect()
	if err == nil || !strings.Contains(err.Error(), "iwd answered NotSupported, the station is disconnected; Wi-Fi turned off and on") {
		t.Errorf("reconnect refused: %v", err)
	}
	if len(f.powered) != 2 || f.powered[0] || !f.powered[1] {
		t.Errorf("powered %v, want off then on", f.powered)
	}
	f.leave()
	if _, err := r.reconnect(); err == nil {
		t.Error("reconnect on no network: no error")
	}
}

func TestParseLeaseAddr(t *testing.T) {
	msg := func(family byte, index uint32, valid uint32) []byte {
		b := []byte{family, 24, 0, 0}
		b = binary.NativeEndian.AppendUint32(b, index)
		b = append(b, nlAttr(unix.IFA_ADDRESS, []byte{192, 168, 1, 23})...)
		b = append(b, nlAttr(unix.IFA_LOCAL, []byte{192, 168, 1, 23})...)
		var ci []byte
		for _, v := range []uint32{valid, valid, 500, 123456} {
			ci = binary.NativeEndian.AppendUint32(ci, v)
		}
		return append(b, nlAttr(unix.IFA_CACHEINFO, ci)...)
	}
	a, ok := parseLeaseAddr(msg(unix.AF_INET, 3, 7000), 3)
	if want := (leaseAddr{addr: "192.168.1.23", valid: 7000 * time.Second, written: 1234560 * time.Millisecond}); !ok || a != want {
		t.Errorf("parsed %+v %v, want %+v", a, ok, want)
	}
	for name, b := range map[string][]byte{
		"static":          msg(unix.AF_INET, 3, ^uint32(0)),
		"other interface": msg(unix.AF_INET, 4, 7000),
		"IPv6":            msg(unix.AF_INET6, 3, 7000),
		"short":           {unix.AF_INET, 24},
	} {
		if a, ok := parseLeaseAddr(b, 3); ok {
			t.Errorf("%s: parsed %+v", name, a)
		}
	}
}

// The kernel's clocks and addresses, read-only: the loopback's address
// is forever.
func TestKernelLease(t *testing.T) {
	mono, boot := kernelLease{}.clocks()
	if mono <= 0 || boot < mono {
		t.Errorf("monotonic %s, boot %s", mono, boot)
	}
	if a, ok, err := (kernelLease{}).address("lo"); ok || err != nil {
		t.Errorf("lo: %+v %v %v", a, ok, err)
	}
}
