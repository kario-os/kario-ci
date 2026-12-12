package shell

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// fakeWifi is nl80211 with radios that keep what is set on them.
type fakeWifi struct {
	mu      sync.Mutex
	rs      []wiphy
	err     error // radios fails with it
	setErr  error // setWowlan fails with it
	psErr   error
	sets    [][]uint16
	psSets  []int
	setAt   time.Time
	counted time.Time
	reads   int
}

func (f *fakeWifi) radios() ([]wiphy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	out := make([]wiphy, len(f.rs))
	for i, r := range f.rs {
		r.set, r.ifaces = slices.Clone(r.set), slices.Clone(r.ifaces)
		out[i] = r
	}
	return out, f.err
}

func (f *fakeWifi) setWowlan(phy uint32, ts []uint16) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets = append(f.sets, slices.Clone(ts))
	f.setAt = time.Now()
	if f.setErr != nil {
		return f.setErr
	}
	for i := range f.rs {
		if f.rs[i].phy == phy {
			f.rs[i].set = slices.Clone(ts)
		}
	}
	return nil
}

func (f *fakeWifi) setPowerSave(ifindex int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.psSets = append(f.psSets, ifindex)
	if f.psErr != nil {
		return f.psErr
	}
	for i := range f.rs {
		for j := range f.rs[i].ifaces {
			if f.rs[i].ifaces[j].index == ifindex {
				f.rs[i].ifaces[j].ps = true
			}
		}
	}
	return nil
}

const (
	trigDisconnect = unix.NL80211_WOWLAN_TRIG_DISCONNECT
	trigMagic      = unix.NL80211_WOWLAN_TRIG_MAGIC_PKT
)

// ath10kRadio is the 6T's WCN3990 as ath10k registers it: disconnect,
// magic packet, patterns and net detect; no GTK rekey offload.
func ath10kRadio() wiphy {
	return wiphy{phy: 0, name: "phy0", wowlan: true,
		can:    []uint16{trigDisconnect, trigMagic, unix.NL80211_WOWLAN_TRIG_PKT_PATTERN, unix.NL80211_WOWLAN_TRIG_NET_DETECT},
		set:    []uint16{},
		ifaces: []wiphyIface{{index: 3, name: "wlan0", station: true, ps: true}}}
}

// countingSleeper notes when the kernel's count was read, then resumes.
type countingSleeper struct {
	f     *fakeWifi
	slept chan struct{}
}

func (s *countingSleeper) Mode() string { return "mem" }
func (s *countingSleeper) Count() (string, error) {
	s.f.mu.Lock()
	s.f.counted = time.Now()
	s.f.mu.Unlock()
	return "1", nil
}
func (s *countingSleeper) Sleep(string, time.Time) error { s.slept <- struct{}{}; return nil }
func (s *countingSleeper) WokenBy() string               { return "irq 230 WLAN_CE_2" }
func (s *countingSleeper) WakeLocks() []string           { return nil }

// The owner's crash report (009-trial): with Wi-Fi on the 6T never slept.
// No WoWLAN trigger was set, so the kernel disconnected Wi-Fi as it
// suspended and the Wi-Fi firmware's QMI answer called the suspend off.
// Before suspending the Shell sets "disconnect" on the radio (never the
// magic packet), before it reads the count; once set, it is not set again
// and not logged again.
func TestSuspendKeepsWifiConnected(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	log := screenLogTo(t)
	f := &fakeWifi{rs: []wiphy{ath10kRadio()}}
	s := &countingSleeper{f: f, slept: make(chan struct{}, 1)}
	c.sleep.sys, c.sleep.allowed, c.sleep.wifi = s, true, &wifiSleep{nl: f}
	sleepOnce := func() {
		t.Helper()
		c.screenOff("timeout")
		c.screen.offAt = c.now().Add(-time.Minute)
		c.sleep.woke = time.Time{}
		c.checkSleep()
		if !c.sleep.going {
			t.Fatalf("no sleep: %s", c.sleep.why)
		}
		pumpUntil(t, c, func() bool { return len(s.slept) == 1 })
		<-s.slept
		pumpUntil(t, c, func() bool { return !c.sleep.going })
	}
	sleepOnce()
	f.mu.Lock()
	sets, setAt, counted := slices.Clone(f.sets), f.setAt, f.counted
	f.mu.Unlock()
	if len(sets) != 1 || !slices.Equal(sets[0], []uint16{trigDisconnect}) {
		t.Fatalf("WoWLAN set %v, want [disconnect] once", sets)
	}
	if !setAt.Before(counted) {
		t.Error("WoWLAN was set after the count was read")
	}
	want := "phone-shell: sleep: Wi-Fi phy0 stays connected while the phone sleeps (WoWLAN disconnect; no GTK rekey offload); power save on (wlan0)\n"
	waitLog(t, log, want)
	sleepOnce()
	f.mu.Lock()
	n := len(f.sets)
	f.mu.Unlock()
	if n != 1 {
		t.Errorf("WoWLAN set %d times over two suspends", n)
	}
	if got := strings.Count(log.String(), "stays connected while the phone sleeps"); got != 1 {
		t.Errorf("logged the Wi-Fi state %d times, want once:\n%s", got, log.String())
	}
}

func TestWifiSleepTriggers(t *testing.T) {
	iwlwifi := wiphy{phy: 1, name: "phy1", wowlan: true,
		can: []uint16{unix.NL80211_WOWLAN_TRIG_ANY, trigDisconnect, trigMagic, unix.NL80211_WOWLAN_TRIG_GTK_REKEY_SUPPORTED,
			unix.NL80211_WOWLAN_TRIG_GTK_REKEY_FAILURE, unix.NL80211_WOWLAN_TRIG_EAP_IDENT_REQUEST, unix.NL80211_WOWLAN_TRIG_4WAY_HANDSHAKE},
		ifaces: []wiphyIface{{index: 4, name: "wlan1", station: true, ps: true}}}
	magicSet := ath10kRadio()
	magicSet.set = []uint16{trigMagic, trigDisconnect}
	hotspot := ath10kRadio()
	hotspot.set = []uint16{trigDisconnect}
	hotspot.ifaces = []wiphyIface{{index: 3, name: "wlan0", ap: true}}
	none := wiphy{phy: 0, name: "phy0", ifaces: []wiphyIface{{index: 3, name: "wlan0", station: true, ps: true}}}
	psOff := ath10kRadio()
	psOff.ifaces[0].ps = false
	for _, tc := range []struct {
		name     string
		r        wiphy
		setErr   error
		sets     [][]uint16
		log      []string
		psSetsOn []int
	}{
		{name: "ath10k", r: ath10kRadio(), sets: [][]uint16{{trigDisconnect}},
			log: []string{"sleep: Wi-Fi phy0 stays connected while the phone sleeps (WoWLAN disconnect; no GTK rekey offload); power save on (wlan0)"}},
		{name: "magic packet set elsewhere", r: magicSet, sets: [][]uint16{{trigDisconnect}},
			log: []string{"sleep: Wi-Fi phy0 stays connected while the phone sleeps (WoWLAN disconnect; no GTK rekey offload); power save on (wlan0)"}},
		{name: "rekey offload", r: iwlwifi, sets: [][]uint16{{trigDisconnect, unix.NL80211_WOWLAN_TRIG_GTK_REKEY_FAILURE}},
			log: []string{"sleep: Wi-Fi phy1 stays connected while the phone sleeps (WoWLAN disconnect, GTK rekey failure; GTK rekey offloaded); power save on (wlan1)"}},
		{name: "hotspot", r: hotspot, sets: [][]uint16{nil},
			log: []string{"sleep: Wi-Fi phy0 is the hotspot (wlan0): no WoWLAN, the hotspot stops at each suspend"}},
		{name: "no WoWLAN", r: none,
			log: []string{"sleep: Wi-Fi phy0 has no WoWLAN: it disconnects at each suspend; power save on (wlan0)"}},
		{name: "refused", r: ath10kRadio(), setErr: syscall.EPERM, sets: [][]uint16{{trigDisconnect}, {trigDisconnect}},
			log: []string{"sleep: Wi-Fi phy0: WoWLAN not set (operation not permitted): it disconnects at each suspend; power save on (wlan0)"}},
		{name: "power save off", r: psOff, sets: [][]uint16{{trigDisconnect}}, psSetsOn: []int{3},
			log: []string{"sleep: Wi-Fi power save was off on wlan0; turned on",
				"sleep: Wi-Fi phy0 stays connected while the phone sleeps (WoWLAN disconnect; no GTK rekey offload); power save on (wlan0)"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeWifi{rs: []wiphy{tc.r}, setErr: tc.setErr}
			w := &wifiSleep{nl: f}
			if got := w.prepare(); !slices.Equal(got, tc.log) {
				t.Errorf("logged\n%q\nwant\n%q", got, tc.log)
			}
			// The next suspend: the same state, nothing logged.
			if got := w.prepare(); len(got) != 0 {
				t.Errorf("logged again: %q", got)
			}
			if !slices.EqualFunc(f.sets, tc.sets, slices.Equal) {
				t.Errorf("WoWLAN set %v, want %v", f.sets, tc.sets)
			}
			if !slices.Equal(f.psSets, tc.psSetsOn) {
				t.Errorf("power save set on %v, want %v", f.psSets, tc.psSetsOn)
			}
		})
	}
	// The file in /run/phone: the phone as before until it goes, to compare
	// on the same image.
	f := &fakeWifi{rs: []wiphy{ath10kRadio()}}
	off := filepath.Join(t.TempDir(), wowlanOff)
	w := &wifiSleep{nl: f, off: off}
	w.prepare()
	if err := os.WriteFile(off, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	wantOff := "sleep: Wi-Fi phy0: WoWLAN off (" + off + " is there): it disconnects at each suspend; power save on (wlan0)"
	if got := w.prepare(); !slices.Equal(got, []string{wantOff}) {
		t.Errorf("with %s: %q", off, got)
	}
	os.Remove(off)
	w.prepare()
	if want := [][]uint16{{trigDisconnect}, nil, {trigDisconnect}}; !slices.EqualFunc(f.sets, want, slices.Equal) {
		t.Errorf("WoWLAN set %v, want %v", f.sets, want)
	}
	f = &fakeWifi{err: errors.New("generic netlink family nl80211: permission denied")}
	if got := (&wifiSleep{nl: f}).prepare(); !slices.Equal(got, []string{"sleep: Wi-Fi radios not read (generic netlink family nl80211: permission denied)"}) {
		t.Errorf("radios not read: %q", got)
	}
	f = &fakeWifi{}
	if got := (&wifiSleep{nl: f}).prepare(); len(got) != 0 {
		t.Errorf("no radio: %q", got)
	}
}

// What iw sends for "iw phy phy0 wowlan enable disconnect": the radio, and
// the triggers nested as flags; "wowlan disable" sends the radio alone.
func TestWowlanAttrs(t *testing.T) {
	if binary.NativeEndian.Uint16([]byte{1, 0}) != 1 {
		t.Skip("the bytes below are little-endian")
	}
	want := []byte{8, 0, 1, 0, 0, 0, 0, 0, 8, 0, 0x75, 0, 4, 0, 2, 0}
	if got := wowlanAttrs(0, []uint16{trigDisconnect}); !bytes.Equal(got, want) {
		t.Errorf("enable disconnect: % x\nwant % x", got, want)
	}
	if got := wowlanAttrs(2, nil); !bytes.Equal(got, []byte{8, 0, 1, 0, 2, 0, 0, 0}) {
		t.Errorf("disable: % x", got)
	}
	if got := powerSaveAttrs(3); !bytes.Equal(got, []byte{8, 0, 3, 0, 3, 0, 0, 0, 8, 0, 0x5d, 0, 1, 0, 0, 0}) {
		t.Errorf("power save: % x", got)
	}
}

// The radio's WoWLAN support as nl80211_send_wowlan puts it, in one of
// the split dump's messages; the others leave it as it is.
func TestParseWiphyWowlan(t *testing.T) {
	u32 := func(v uint32) []byte { return binary.NativeEndian.AppendUint32(nil, v) }
	sup := slices.Concat(nlAttr(trigDisconnect, nil), nlAttr(trigMagic, nil),
		nlAttr(unix.NL80211_WOWLAN_TRIG_PKT_PATTERN, make([]byte, 16)), nlAttr(unix.NL80211_WOWLAN_TRIG_NET_DETECT, u32(16)))
	var r wiphy
	parseWiphy(&r, nlAttrs(slices.Concat(nlAttr(unix.NL80211_ATTR_WIPHY, u32(0)), nlAttr(unix.NL80211_ATTR_WIPHY_NAME, []byte("phy0\x00")))))
	parseWiphy(&r, nlAttrs(slices.Concat(nlAttr(unix.NL80211_ATTR_WIPHY, u32(0)), nlAttr(unix.NL80211_ATTR_WOWLAN_TRIGGERS_SUPPORTED, sup))))
	parseWiphy(&r, nlAttrs(nlAttr(unix.NL80211_ATTR_WIPHY, u32(0))))
	if want := []uint16{trigDisconnect, trigMagic, unix.NL80211_WOWLAN_TRIG_PKT_PATTERN, unix.NL80211_WOWLAN_TRIG_NET_DETECT}; r.name != "phy0" || !r.wowlan || !slices.Equal(r.can, want) {
		t.Errorf("radio %+v, want phy0 with WoWLAN %v", r, want)
	}
	var plain wiphy
	parseWiphy(&plain, nlAttrs(nlAttr(unix.NL80211_ATTR_WIPHY_NAME, []byte("phy1\x00"))))
	if plain.wowlan {
		t.Error("a radio without the attribute has WoWLAN")
	}
	if got := nlTypes(nil); got == nil || len(got) != 0 {
		t.Errorf("no triggers set: %#v", got)
	}
	for typ, want := range map[uint32]wiphyIface{
		unix.NL80211_IFTYPE_STATION: {index: 3, name: "wlan0", station: true},
		unix.NL80211_IFTYPE_AP:      {index: 3, name: "wlan0", ap: true},
	} {
		a := nlAttrs(slices.Concat(nlAttr(unix.NL80211_ATTR_IFINDEX, u32(3)), nlAttr(unix.NL80211_ATTR_IFNAME, []byte("wlan0\x00")), nlAttr(unix.NL80211_ATTR_IFTYPE, u32(typ))))
		if got, ok := parseIface(a); !ok || got != want {
			t.Errorf("interface type %d: %+v", typ, got)
		}
	}
}

// The kernel's nl80211, read only: whatever radios this machine has (none
// where cfg80211 is not loaded) are read without an error.
func TestKernelWifiRadios(t *testing.T) {
	rs, err := kernelWifi{}.radios()
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPROTONOSUPPORT) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("radios: %+v", rs)
}
