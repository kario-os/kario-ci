package shell

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/kario-os/kario/ui"
)

// Wi-Fi at boot (47-6t-checklist-part1.md §14.25). iwd joins a saved network by
// itself once its radio is up (autoconnect); the Shell watches that first
// join of a boot and says in its log how it went and why ("wifi: at boot:").
// Until it is over the Wi-Fi country waits (wifireg.go): a new country has
// ath10k hand its firmware a new channel list, which can end a scan or a
// join under way, and the 6T's radio comes up about when the Shell starts.
// The phone stays awake meanwhile: iwd keeps off an access point it failed
// to join for a minute (blacklist.c) and scans again on timers that stop
// while the phone sleeps. When iwd is on no network a while after the radio
// came up, though a saved network it would join is in range, the Shell
// joins that one as the user would; an explicit Connect also takes an
// access point iwd keeps off (network_bss_select).

// wifiBootLook is one look at the phone's Wi-Fi: its interface ("" none
// yet), the station's state and the network it is on or joining, whether
// it scans, the networks saved, and those in range in the order iwd would
// join them.
type wifiBootLook struct {
	ifname   string
	powered  bool
	state    string
	on       string
	scanning bool
	saved    []bootSaved
	seen     []bootNet
}

// bootSaved is a saved network; auto: iwd joins it by itself (its
// AutoConnect).
type bootSaved struct {
	ssid string
	auto bool
}

// bootNet is a network in range; dbm 0: not known.
type bootNet struct {
	ssid  string
	dbm   int
	saved bool
}

// wifiBooter is a Wi-Fi radio whose boot join the Shell watches.
type wifiBooter interface {
	bootLook() (wifiBootLook, error)
	// bootScan asks for a scan; the look says when it is over.
	bootScan() error
	connect(ssid string, cred ui.WifiArgs) error
}

// wifiBootJournal: the radio's daemon's and the kernel's lines of its
// joins since a time (the zero time: this boot), addresses masked.
type wifiBootJournal interface {
	bootLines(since time.Time) []string
}

// wifiBootTimes bounds the watch: the radio coming up after the Shell
// started (the 6T's firmware loads some 20 s into the boot), its being
// powered after that, iwd's own join from then, as long again for a join
// still under way at that point (DHCP) and for a scan the Shell asked for,
// and the time between looks.
type wifiBootTimes struct{ device, power, join, settle, poll time.Duration }

var wifiBootBounds = wifiBootTimes{device: 90 * time.Second, power: 10 * time.Second, join: 40 * time.Second,
	settle: 15 * time.Second, poll: 500 * time.Millisecond}

// wifiBootHold bounds how long the watch holds the country and the
// phone's sleep (the bounds above and the Shell's own join).
const wifiBootHold = 4 * time.Minute

// wifiBoot is the boot's watch, on the loop: on while it runs, until when
// it holds the country and the phone's sleep at most; held: the country
// that waits for it (said once); since: where the radio's lines of the
// join start (zero: the boot); times: its bounds where not wifiBootBounds
// (selftest); said: its last line. user: the user changed Wi-Fi meanwhile
// (read off the loop).
type wifiBoot struct {
	on    bool
	until time.Time
	held  string
	since time.Time
	times *wifiBootTimes
	said  string
	user  atomic.Bool
}

func (w *wifiBoot) holding(now time.Time) bool { return w.on && now.Before(w.until) }

// wifiAtBoot starts the boot's watch on the Wi-Fi radio, off the loop.
func (c *Core) wifiAtBoot() {
	b, ok := c.wifi.(wifiBooter)
	w := &c.radios.wifiBoot
	if !ok || w.on {
		return
	}
	s := &c.settings
	off := ""
	switch {
	case s.Airplane && !(s.AirplaneWifi && s.KeepWifi):
		off = "airplane mode is on"
	case s.Hotspot:
		off = "the personal hotspot is on"
	case !s.Airplane && s.WifiOff:
		off = "Wi-Fi is off"
	}
	if off != "" {
		// It says why and ends at once, holding nothing.
		watch := &bootWatch{off: off, logf: c.log.Printf}
		watch.run()
		w.said = watch.said
		return
	}
	w.on, w.until, w.held, w.said = true, c.now().Add(wifiBootHold), "", ""
	w.user.Store(false)
	watch := &bootWatch{b: b, t: wifiBootBounds, since: w.since, logf: c.log.Printf, user: w.user.Load,
		join: func(ssid string) error {
			done := make(chan error, 1)
			c.Post(func() { c.wifiOrder.run(func() { done <- b.connect(ssid, ui.WifiArgs{SSID: ssid}) }) })
			return <-done
		}}
	if w.times != nil {
		watch.t = *w.times
	}
	go func() {
		joined := watch.run()
		c.Post(func() {
			w.on, w.said = false, watch.said
			if joined {
				c.netMoved()
			}
			c.applyWifiCountry()
		})
	}()
}

// bootWatch is one boot's watch, off the loop; join joins a network the
// way the user's requests do, in their order.
type bootWatch struct {
	b     wifiBooter
	off   string
	t     wifiBootTimes
	since time.Time
	logf  func(string, ...any)
	join  func(ssid string) error
	user  func() bool
	said  string
}

func (w *bootWatch) log(format string, v ...any) {
	w.said = fmt.Sprintf(format, v...)
	w.logf("wifi: at boot: %s", w.said)
}

const bootUserActed = "the user changed Wi-Fi meanwhile; it is theirs"

// run watches until the join is over; joined: the Shell joined a network.
func (w *bootWatch) run() (joined bool) {
	if w.off != "" {
		w.log("not joining: %s", w.off)
		return false
	}
	start := time.Now()
	var up time.Time
	var l wifiBootLook
	for {
		var err error
		l, err = w.b.bootLook()
		if l.ifname != "" && up.IsZero() {
			up = time.Now()
		}
		switch {
		case l.ifname != "" && l.powered:
		case w.user():
			w.log(bootUserActed)
			return false
		case up.IsZero() && time.Since(start) >= w.t.device:
			w.log("no Wi-Fi device %s after the Shell started (%v); nothing to join", took(start), cmp.Or(err, errors.New("iwd lists none")))
			return false
		case !up.IsZero() && time.Since(up) >= w.t.power:
			w.log("%s is off (turned off, or blocked by rfkill); not joining", l.ifname)
			return false
		default:
			time.Sleep(w.t.poll)
			continue
		}
		break
	}
	w.logf("wifi: at boot: %s up %s after the Shell started: %s", l.ifname, took(start), l)
	switch {
	case l.connected():
		w.log("iwd was on %q already", l.on)
		return false
	case len(l.saved) == 0:
		w.log("no saved network; nothing to join")
		return false
	case !slices.ContainsFunc(l.saved, func(s bootSaved) bool { return s.auto }):
		w.log("no saved network is joined automatically (AutoConnect off); not joining")
		return false
	}
	states := []string{l.stateSaid()}
	follow := func() {
		if s := l.stateSaid(); s != states[len(states)-1] {
			states = append(states, s)
		}
	}
	end, settled := up.Add(w.t.join), false
	for {
		if w.wait(&l, time.Until(end), func(l wifiBootLook) bool { return l.connected() || !l.powered }, follow) {
			break
		}
		if l.state == "connecting" && !settled {
			end, settled = end.Add(w.t.settle), true
			continue
		}
		break
	}
	switch {
	case w.user():
		w.log(bootUserActed)
		return false
	case l.connected():
		w.log("iwd joined %q by itself %s after %s came up", l.on, took(up), l.ifname)
		return false
	case !l.powered:
		w.log("%s was turned off; not joining", l.ifname)
		return false
	}
	if len(states) > 10 {
		states = states[len(states)-10:]
	}
	why := fmt.Sprintf("iwd is on no network %s after %s came up (station %s)", took(up), l.ifname, strings.Join(states, ", then "))
	pick, ok := l.pick()
	if !ok {
		// What iwd lists may be from before the access point was up; a
		// scan also has iwd join by itself where it would.
		_ = w.b.bootScan()
		began := false
		w.wait(&l, w.t.settle, func(l wifiBootLook) bool {
			began = began || l.scanning
			return l.connected() || began && !l.scanning && l.state != "connecting"
		}, follow)
		if l.connected() {
			w.log("iwd joined %q by itself after the Shell's scan, %s after %s came up", l.on, took(up), l.ifname)
			return false
		}
		pick, ok = l.pick()
	}
	if j, isJ := w.b.(wifiBootJournal); isJ {
		if lines := j.bootLines(w.since); len(lines) > 0 {
			w.logf("wifi: at boot: iwd's and the kernel's lines of the join:\n  %s", strings.Join(lines, "\n  "))
		}
	}
	if !ok {
		w.log("%s; no saved network it joins by itself is in range (saved: %s; in range: %s)", why, l.savedSaid(), l.seenSaid())
		return false
	}
	w.log("%s; %s is in range: joining it", why, pick)
	if err := w.join(pick.ssid); err != nil {
		w.log("joining %q: %v", pick.ssid, err)
		return false
	}
	w.log("joined %q at the Shell's request %s after %s came up", pick.ssid, took(up), l.ifname)
	return true
}

// wait looks again until done or d is over, following each look; it
// tells whether done.
func (w *bootWatch) wait(l *wifiBootLook, d time.Duration, done func(wifiBootLook) bool, follow func()) bool {
	for end := time.Now().Add(d); ; {
		if done(*l) {
			return true
		}
		if w.user() || !time.Now().Before(end) {
			return false
		}
		time.Sleep(w.t.poll)
		if n, _ := w.b.bootLook(); n.ifname != "" {
			*l = n
			follow()
		}
	}
}

func took(since time.Time) time.Duration { return time.Since(since).Round(100 * time.Millisecond) }

func (l wifiBootLook) connected() bool {
	return l.on != "" && (l.state == "connected" || l.state == "roaming")
}

func (l wifiBootLook) stateSaid() string {
	if l.on != "" {
		return fmt.Sprintf("%s %q", cmp.Or(l.state, "unknown"), l.on)
	}
	return cmp.Or(l.state, "unknown")
}

// pick is the network iwd would join: the first in range that is saved
// and joined automatically.
func (l wifiBootLook) pick() (bootNet, bool) {
	for _, n := range l.seen {
		if n.saved && slices.Contains(l.saved, bootSaved{ssid: n.ssid, auto: true}) {
			return n, true
		}
	}
	return bootNet{}, false
}

func (l wifiBootLook) String() string {
	return fmt.Sprintf("station %s; saved: %s; in range: %s", l.stateSaid(), l.savedSaid(), l.seenSaid())
}

func (l wifiBootLook) savedSaid() string {
	if len(l.saved) == 0 {
		return "none"
	}
	var s []string
	for _, n := range l.saved {
		if n.auto {
			s = append(s, fmt.Sprintf("%q", n.ssid))
		} else {
			s = append(s, fmt.Sprintf("%q (AutoConnect off)", n.ssid))
		}
	}
	return strings.Join(s, ", ")
}

// seenSaid names the strongest few in range.
func (l wifiBootLook) seenSaid() string {
	if len(l.seen) == 0 {
		return "none"
	}
	var s []string
	for _, n := range l.seen[:min(len(l.seen), 8)] {
		s = append(s, n.String())
	}
	if more := len(l.seen) - len(s); more > 0 {
		s = append(s, fmt.Sprintf("%d more", more))
	}
	return strings.Join(s, ", ")
}

func (n bootNet) String() string {
	var about []string
	if n.saved {
		about = append(about, "saved")
	}
	if n.dbm != 0 {
		about = append(about, fmt.Sprintf("%d dBm", n.dbm))
	}
	if len(about) == 0 {
		return fmt.Sprintf("%q", n.ssid)
	}
	return fmt.Sprintf("%q (%s)", n.ssid, strings.Join(about, ", "))
}

// bootLook: the phone's device, its station, the networks iwd knows and
// those it has in range.
func (r *iwdRadio) bootLook() (wifiBootLook, error) {
	var l wifiBootLook
	o, err := r.load()
	if err != nil {
		return l, err
	}
	dev := o.phone()
	if dev == "" {
		return l, nil
	}
	l.ifname, _ = o.prop(dev, iwdDevice, "Name").(string)
	l.powered = o.prop(dev, iwdDevice, "Powered") == true
	l.state, _ = o.prop(dev, iwdSta, "State").(string)
	l.scanning, _ = o.prop(dev, iwdSta, "Scanning").(bool)
	if n, _ := o.prop(dev, iwdSta, "ConnectedNetwork").(dbus.ObjectPath); n != "" {
		l.on, _ = o.prop(n, iwdNet, "Name").(string)
	}
	for p := range o {
		if name, ok := o.prop(p, iwdKnown, "Name").(string); ok {
			auto, set := o.prop(p, iwdKnown, "AutoConnect").(bool)
			l.saved = append(l.saved, bootSaved{ssid: name, auto: auto || !set})
		}
	}
	sort.Slice(l.saved, func(i, j int) bool { return l.saved[i].ssid < l.saved[j].ssid })
	if _, ok := o[dev][iwdSta]; !ok || !l.powered {
		return l, nil
	}
	var ordered []struct {
		Path   dbus.ObjectPath
		Signal int16
	}
	if err := busCall(r.bus.Object(iwdName, dev), iwdSta+".GetOrderedNetworks").Store(&ordered); err != nil {
		return l, err
	}
	for _, n := range ordered {
		name, _ := o.prop(n.Path, iwdNet, "Name").(string)
		_, saved := o.prop(n.Path, iwdNet, "KnownNetwork").(dbus.ObjectPath)
		l.seen = append(l.seen, bootNet{ssid: name, dbm: int(n.Signal) / 100, saved: saved})
	}
	return l, nil
}

func (r *iwdRadio) bootScan() error {
	o, err := r.load()
	if err != nil {
		return err
	}
	dev := o.device()
	if dev == "" {
		return errors.New("no station")
	}
	r.mu.Lock()
	r.scanned = time.Now()
	r.mu.Unlock()
	return busCall(r.bus.Object(iwdName, dev), iwdSta+".Scan").Err
}

// bootLines: the last of iwd's and the kernel's lines of joins.
func (r *iwdRadio) bootLines(since time.Time) []string {
	if r.journal == nil {
		return nil
	}
	var seen []string
	for _, l := range r.journal(since) {
		if wifiAttempt.MatchString(l) {
			seen = append(seen, macAddr.ReplaceAllString(l, "<mac>"))
		}
	}
	return seen[max(0, len(seen)-16):]
}

// The simulated radio is wlan0, up as long as it is on.
func (s *simWifi) bootLook() (wifiBootLook, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := wifiBootLook{ifname: "wlan0", powered: s.enabled, state: "disconnected"}
	nets := slices.Clone(s.nets)
	sort.SliceStable(nets, func(i, j int) bool { return nets[i].Signal > nets[j].Signal })
	for _, n := range nets {
		if n.Connected && s.enabled {
			l.state, l.on = "connected", n.SSID
		}
		if n.Known {
			l.saved = append(l.saved, bootSaved{ssid: n.SSID, auto: true})
		}
		l.seen = append(l.seen, bootNet{ssid: n.SSID, saved: n.Known})
	}
	return l, nil
}

func (s *simWifi) bootScan() error { return nil }

// reboot is the simulated radio after a reboot: on, on no network, the
// saved ones kept; it does not join one by itself (selftest).
func (s *simWifi) reboot() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enabled = true
	for _, n := range s.nets {
		n.Connected = false
	}
}
