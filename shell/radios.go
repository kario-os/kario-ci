package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/kario-os/kario/obex"
	"github.com/kario-os/kario/obex/btphone"
	"github.com/kario-os/kario/ui"
)

// Wi-Fi and Bluetooth (Settings › Wi-Fi, Bluetooth): the shell drives iwd
// and BlueZ on the system bus (radio_iwd.go, radio_bluez.go). A machine
// without them that is not a phone (a developer's: not root) gets simulated
// radios with a few networks and devices, so the pages and the selftest run
// the same; a phone without them has none. Only system apps reach them; a
// network's passphrase goes from Settings to iwd's own store and nowhere
// else, and a Bluetooth pairing is confirmed by the user comparing the code
// the other device shows, in a system dialog.

type wifiRadio interface {
	state() (ui.WifiState, error)
	// link is only the network the station is on, without the scan
	// state starts: the move from an old phone looks every few seconds.
	link() (wifiLink, error)
	// bar is what the status bar shows of the station (wifibar.go),
	// without a scan: it looks every few seconds.
	bar() (wifiBar, error)
	setEnabled(on bool) error
	connect(ssid string, cred ui.WifiArgs) error
	forget(ssid string) error
}

// wifiLink is the network the Wi-Fi station is on and the phone's IPv4
// address there; no address while it is on none. ifname is the station's
// interface; hint what a simulated network's DHCP server would say of
// being metered (metered.go asks a real one).
type wifiLink struct{ ssid, addr, ifname, hint string }

type btRadio interface {
	state() (ui.BTState, error)
	setEnabled(on bool) error
	discover(on bool) error
	pair(address string) error
	forget(address string) error
	// obexDial opens a session's link to a paired device's OBEX service
	// (btobex.go) and the largest packet the link carries (0: a stream).
	obexDial(address, uuid string) (io.ReadWriteCloser, int, error)
}

// pairTimeout covers the user comparing the code and the other device.
const pairTimeout = 45 * time.Second

// pairConfirmWait is how long the code to compare waits for the answer.
var pairConfirmWait = pairTimeout

// busCall bounds a call to iwd or BlueZ: a daemon that stops answering must
// not hold Settings up (joining a network and pairing have their own, longer
// limits).
func busCall(o dbus.BusObject, method string, args ...any) *dbus.Call {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return o.CallWithContext(ctx, method, 0, args...)
}

func (c *Core) startRadios() {
	var bus *dbus.Conn
	if b, err := dbus.ConnectSystemBus(); err == nil {
		bus = b
	}
	has := func(name string) bool { return bus != nil && nameOwned(bus, name) }
	sim := os.Geteuid() != 0 || os.Getenv("PHONE_SIM_RADIOS") == "1"
	switch {
	case has(iwdName):
		c.takeIwd(&iwdRadio{bus: bus, logf: c.log.Printf, journal: iwdJournal, klog: openKmsg, sae: bssSAE}, bus)
	case sim:
		c.wifi = newSimWifi()
	}
	switch {
	case useBluez(has("org.bluez"), func() int { return bluezAdapters(bus) }, sim):
		c.takeBluez(&bluezRadio{bus: bus, confirm: c.confirmPairing, show: c.showPairCode, hide: c.hidePairCode, ask: c.askPairCode,
			serve: c.obexServe, peerBox: &c.radios.obex, logf: c.log.Printf})
	case sim:
		// On, as BlueZ powers adapters up by itself (AutoEnable).
		c.bt = &simBT{enabled: true, confirm: c.confirmPairing, show: c.showPairCode, serve: c.obexServe, peerBox: &c.radios.obex}
	}
	if bus != nil && os.Geteuid() == 0 {
		c.followModemManager(bus)
	}
	c.log.Printf("radios: wifi %s, bluetooth %s", radioName(c.wifi), radioName(c.bt))
	c.radiosAtBoot()
	c.hotspotAtBoot()
	// The simulated radio boots in the selftest's wifi-boot only.
	if _, ok := c.wifi.(*iwdRadio); ok {
		c.wifiAtBoot()
	}
}

// takeBluez makes r the Shell's Bluetooth: its agent and profiles go to
// bluetoothd, and to every one started after it (bluezBack); each that
// keeps running has its restarts counted from naught again
// (resetWhenSteady).
func (c *Core) takeBluez(r *bluezRadio) {
	if err := r.register(); err != nil {
		c.log.Printf("bluetooth: no pairing agent: %v", err)
	}
	if err := r.registerOBEX(); err != nil {
		c.log.Printf("bluetooth: no file transfer or phone book: %v", err)
	}
	if err := watchOwner(r.bus, bluezName, func(owner string) { c.bluezBack(r, owner) }); err != nil {
		c.log.Printf("bluetooth: not watching for bluetoothd to start again: %v", err)
	}
	if err := resetWhenSteady(r.bus, bluezName, "bluetooth.service", c.log.Printf); err != nil {
		c.log.Printf("bluetooth: bluetoothd's restarts stay counted over the whole boot: %v", err)
	}
	c.bt = r
}

// takeIwd makes r the Shell's Wi-Fi, following each iwd started after the
// one it has now (iwdBack) and each station it adds (wifiNewStation) on
// bus; each iwd that keeps running has its restarts counted from naught
// again (resetWhenSteady).
func (c *Core) takeIwd(r *iwdRadio, bus *dbus.Conn) {
	if err := watchOwner(bus, iwdName, func(owner string) { c.iwdBack(r, owner) }); err != nil {
		c.log.Printf("wifi: not watching for iwd to start again: %v", err)
	}
	if err := resetWhenSteady(bus, iwdName, "iwd.service", c.log.Printf); err != nil {
		c.log.Printf("wifi: iwd's restarts stay counted over the whole boot: %v", err)
	}
	if err := watchStations(bus, func(dbus.ObjectPath) { c.Post(c.wifiNewStation) }); err != nil {
		c.log.Printf("wifi: not watching for iwd's new stations: %v", err)
	}
	c.wifi = r
}

// modemManagerName is ModemManager's bus name.
const modemManagerName = "org.freedesktop.ModemManager1"

// followModemManager has each ModemManager on bus that keeps running have
// its restarts counted from naught again (resetWhenSteady;
// ModemManager.service.d/phone-restart.conf). telephonyd, which talks to
// it, is a user of its own (docs/17 §5.8), and without polkit systemd
// takes ResetFailedUnit from root alone.
func (c *Core) followModemManager(bus *dbus.Conn) {
	if err := resetWhenSteady(bus, modemManagerName, "ModemManager.service", c.log.Printf); err != nil {
		c.log.Printf("modem: ModemManager's restarts stay counted over the whole boot: %v", err)
	}
}

// iwdBack: iwd started again (iwd.service.d/phone-restart.conf), owner on
// the bus. It comes back a station and powers its radio up as it finds it:
// Wi-Fi is switched back to what the user left, as at boot, and a personal
// hotspot that was on is made again (hotspotAgain). Its agent goes to the
// new iwd before the next join (agentUp). From any goroutine.
func (c *Core) iwdBack(r *iwdRadio, owner string) {
	c.Post(func() {
		c.log.Printf("wifi: iwd started again (%s)", owner)
		if c.wifi != r {
			return
		}
		const when = "after iwd started again"
		c.radioAsLeft(when, "Wi-Fi", r, &c.wifiOrder, wifiBootSwitch)
		if c.settings.Hotspot {
			c.hotspotAgain(when, r)
		}
	})
}

// watchOwner calls back, on a goroutine of its own, with each new owner of
// name on bus: a radio's daemon started again (systemd restarts iwd and
// bluetoothd when they fail), which knows nothing of what the Shell set up
// with the one before. A daemon takes its name before it has its objects,
// but serves no call before it has them.
func watchOwner(bus *dbus.Conn, name string, back func(owner string)) error {
	if err := bus.AddMatchSignal(dbus.WithMatchSender("org.freedesktop.DBus"), dbus.WithMatchInterface("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, name)); err != nil {
		return err
	}
	ch := make(chan *dbus.Signal, 8)
	bus.Signal(ch)
	go func() {
		for s := range ch {
			if s.Name != "org.freedesktop.DBus.NameOwnerChanged" || len(s.Body) != 3 {
				continue
			}
			if n, _ := s.Body[0].(string); n != name {
				continue
			}
			if owner, _ := s.Body[2].(string); owner != "" {
				back(owner)
			}
		}
	}()
	return nil
}

// ownerSteady is how long a radio's daemon keeps its bus name before its
// restarts are counted from naught again (resetWhenSteady).
var ownerSteady = time.Minute

// resetWhenSteady has systemd count unit's automatic restarts from naught
// again (ResetFailedUnit) once an owner of name on bus has kept it for
// ownerSteady, once for each owner, the one it has now included. systemd
// counts them over the whole boot, so RestartSteps= (phone-restart.conf)
// kept every restart after the fifth in a boot a minute apart, however
// far apart the crashes, and neither iwd, bluetoothd nor ModemManager can
// send RESTART_RESET=1. An owner replaced or gone within the time is not reset;
// the next starts it again. Only the first failure is logged.
func resetWhenSteady(bus *dbus.Conn, name, unit string, logf func(string, ...any)) error {
	wait := ownerSteady
	var (
		mu     sync.Mutex
		armed  string
		failed atomic.Bool
	)
	steady := func(owner string) {
		mu.Lock()
		defer mu.Unlock()
		if owner == "" || owner == armed {
			return
		}
		armed = owner
		time.AfterFunc(wait, func() {
			var now string
			if busCall(bus.BusObject(), "org.freedesktop.DBus.GetNameOwner", name).Store(&now) != nil || now != owner {
				return
			}
			err := busCall(bus.Object("org.freedesktop.systemd1", "/org/freedesktop/systemd1"),
				"org.freedesktop.systemd1.Manager.ResetFailedUnit", unit).Err
			if err != nil && !failed.Swap(true) {
				logf("radios: cannot have systemd count %s's restarts from naught again: %v", unit, err)
			}
		})
	}
	if err := watchOwner(bus, name, steady); err != nil {
		return err
	}
	var owner string
	_ = busCall(bus.BusObject(), "org.freedesktop.DBus.GetNameOwner", name).Store(&owner)
	steady(owner)
	return nil
}

// nameOwned: name has an owner on bus, a daemon that has started.
func nameOwned(bus interface {
	Object(string, dbus.ObjectPath) dbus.BusObject
}, name string) bool {
	var ok bool
	return bus.Object("org.freedesktop.DBus", "/org/freedesktop/DBus").Call("org.freedesktop.DBus.NameHasOwner", 0, name).Store(&ok) == nil && ok
}

// bluezBack: bluetoothd started again (bluetooth.service.d/phone-restart.conf),
// owner on the bus. The agent and profiles are registered with it, and as
// it powers the adapter up when it finds it (AutoEnable), the radio is
// switched back to what the user left, as at boot. Off the loop.
func (c *Core) bluezBack(r *bluezRadio, owner string) {
	err := errors.Join(r.register(), r.registerProfiles())
	c.Post(func() {
		if err != nil {
			c.log.Printf("bluetooth: bluetoothd started again (%s); registering with it: %v", owner, err)
		} else {
			c.log.Printf("bluetooth: bluetoothd started again (%s); agent and profiles registered with it", owner)
		}
		if c.bt == r {
			c.radioAsLeft("after bluetoothd started again", "Bluetooth", r, &c.btOrder, btBootSwitch)
		}
	})
}

// radioDevice is a radio whose device may come after the Shell started
// (iwd's, BlueZ's); hasDevice: its daemon has it, settled.
type radioDevice interface{ hasDevice() bool }

// radioBootWait bounds the wait for a radio's device at boot (the 6T's
// Wi-Fi comes some 20 s into the boot, about when the Shell starts);
// radioBootPoll is the time between looks.
var radioBootWait, radioBootPoll = 90 * time.Second, 500 * time.Millisecond

// radiosAtBoot: iwd and BlueZ power their radios up whenever their device
// comes. Once it has come, a radio the user turned off is turned off
// again, and in airplane mode only those the user turned on in it stay
// on; the changes the user asked for before go first, so that one made
// meanwhile is what holds.
func (c *Core) radiosAtBoot() {
	if c.wifi != nil {
		c.radioAtBoot("Wi-Fi", c.wifi, &c.wifiOrder, wifiBootSwitch)
	}
	if c.bt != nil {
		c.radioAtBoot("Bluetooth", c.bt, &c.btOrder, btBootSwitch)
	}
}

// wifiBootSwitch is what Wi-Fi is brought to at boot and why; "": it
// stays as iwd powers it (the personal hotspot has the radio,
// hotspotAtBoot).
func wifiBootSwitch(s sysSettings) (on bool, why string) {
	switch {
	case s.Airplane:
		return s.AirplaneWifi && s.KeepWifi, "airplane mode"
	case s.Hotspot:
		return true, ""
	case s.WifiOff:
		return false, "the user turned it off"
	}
	return true, ""
}

func btBootSwitch(s sysSettings) (on bool, why string) {
	switch {
	case s.Airplane:
		return s.AirplaneBT && s.KeepBT, "airplane mode"
	case s.BTOff:
		return false, "the user turned it off"
	}
	return true, ""
}

// radioAtBoot waits for the radio's device, then switches it as want
// says of the settings by then, after the changes asked for before.
func (c *Core) radioAtBoot(name string, r interface{ setEnabled(on bool) error }, order *inOrder, want func(sysSettings) (bool, string)) {
	c.radioAsLeft("at boot", name, r, order, want)
}

// radioAsLeft is radioAtBoot for when, which the log says: at boot, or
// after the radio's daemon started again and powered it up.
func (c *Core) radioAsLeft(when, name string, r interface{ setEnabled(on bool) error }, order *inOrder, want func(sysSettings) (bool, string)) {
	if _, why := want(c.settings); why == "" {
		return
	}
	go func() {
		if d, ok := r.(radioDevice); ok {
			for start := time.Now(); !d.hasDevice(); time.Sleep(radioBootPoll) {
				if time.Since(start) >= radioBootWait {
					c.Post(func() { c.log.Printf("radios: %s: no %s device after %v; not switched", when, name, radioBootWait) })
					return
				}
			}
		}
		c.Post(func() {
			order.run(func() {
				settings := make(chan sysSettings, 1)
				c.Post(func() { settings <- c.settings })
				on, why := want(<-settings)
				if why == "" {
					return
				}
				err := r.setEnabled(on)
				c.Post(func() {
					said := fmt.Sprintf("radios: %s: %s %s (%s)", when, name, map[bool]string{true: "on", false: "off"}[on], why)
					if err != nil {
						c.log.Printf("%s: %v", said, err)
						return
					}
					c.log.Print(said)
				})
			})
		})
	}()
}

// useBluez: BlueZ when it runs, except where the simulated radios are
// allowed and it has no adapter (a developer's machine whose bluetoothd
// found no controller): that would leave Settings and the selftest without
// Bluetooth. A phone takes BlueZ regardless, its adapter may come later.
func useBluez(owned bool, adapters func() int, sim bool) bool {
	return owned && (!sim || adapters() > 0)
}

// bluezAdapters counts the adapters BlueZ has.
func bluezAdapters(bus *dbus.Conn) int {
	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := busCall(bus.Object("org.bluez", "/"), "org.freedesktop.DBus.ObjectManager.GetManagedObjects").Store(&objs); err != nil {
		return 0
	}
	n := 0
	for _, ifaces := range objs {
		if _, ok := ifaces["org.bluez.Adapter1"]; ok {
			n++
		}
	}
	return n
}

func radioName(r any) string {
	switch r.(type) {
	case *iwdRadio:
		return "iwd"
	case *bluezRadio:
		return "bluez"
	case *simWifi, *simBT:
		return "sim"
	}
	return "none"
}

// confirmPairing asks the user, from any goroutine, whether the code on the
// other device is the one shown; it blocks until they answer (yes or no),
// time is up or gone closes (nil: never), the last two taking the
// question away.
func (c *Core) confirmPairing(name string, passkey uint32, gone <-chan struct{}) (yes, no bool) {
	answer := make(chan bool, 1)
	var o *confirmOverlay
	c.Post(func() {
		o = &confirmOverlay{text: tr.T("Bluetooth pairing with “%s”\nCode %06d\nIs it the same as on the other device?", name, passkey),
			onYes: func() { answer <- true }, onNo: func() { answer <- false }, trust: true, secret: true}
		c.pushOverlay(o)
	})
	select {
	case ok := <-answer:
		return ok, !ok
	case <-gone:
	case <-time.After(pairConfirmWait):
	}
	c.Post(func() { c.popOverlay(o) })
	return false, false
}

// inOrder runs one radio's changes one after another, as they came: off
// the loop iwd and BlueZ would take Bluetooth on and the search Settings
// asks for next in either order. On the loop.
type inOrder struct{ last chan struct{} }

func (q *inOrder) run(f func()) {
	prev, done := q.last, make(chan struct{})
	q.last = done
	go func() {
		if prev != nil {
			<-prev
		}
		f()
		close(done)
	}()
}

// The search for Bluetooth devices (bt.set's discover) is the app's that
// asked for it, which has to be in front with the screen on: it stops
// when that app leaves the foreground, is frozen or ends, and when the
// screen goes off, whatever the app does. Android's Settings searches
// only while its page to pair a device is in front; a search left on has
// the radio inquiring about every 16 seconds.

// btSearch takes an app's discover, on the loop.
func (c *Core) btSearch(a *App, on bool) error {
	switch {
	case !on:
		if c.radios.search == a {
			c.radios.search = nil
		}
	case a != c.fg || c.screen.off:
		return errors.New(tr.T("Only the app in front can search for Bluetooth devices"))
	default:
		if c.radios.search != a {
			c.log.Printf("bluetooth: %s searches for devices", a.M.ID)
		}
		c.radios.search = a
	}
	return nil
}

// btSearchEnd stops the search of a, if it has one (why: what became of
// it), after the changes already asked for.
func (c *Core) btSearchEnd(a *App, why string) {
	if a == nil || c.radios.search != a {
		return
	}
	c.radios.search = nil
	blue := c.bt
	if blue == nil {
		return
	}
	c.log.Printf("bluetooth: %s's search stopped: %s", a.M.ID, why)
	c.btOrder.run(func() {
		if err := blue.discover(false); err != nil {
			c.Post(func() { c.log.Printf("bluetooth: stopping the search: %v", err) })
		}
	})
}

// dispatchRadios serves wifi.* and bt.* off the loop: iwd and BlueZ calls
// take seconds (a connection, a pairing). The states answer at once; the
// changes keep their order.
func (b *broker) dispatchRadios(a *App, m ui.Msg, reply func(any, error)) {
	c := b.c
	var w ui.WifiArgs
	var bt ui.BTArgs
	_ = json.Unmarshal(m.Args, &w)
	_ = json.Unmarshal(m.Args, &bt)
	if m.Cap == ui.CapWifiSet && w.Enabled != nil && *w.Enabled && c.settings.Hotspot {
		c.wifiOverHotspot(reply)
		return
	}
	if m.Cap == ui.CapBTSet && bt.Discover != nil {
		if err := c.btSearch(a, *bt.Discover); err != nil {
			reply(nil, err)
			return
		}
	}
	wifi, blue := c.wifi, c.bt
	if m.Cap == ui.CapWifiConnect || m.Cap == ui.CapWifiForget || m.Cap == ui.CapWifiSet && w.Enabled != nil {
		c.radios.wifiBoot.user.Store(true)
	}
	switch {
	case m.Cap == ui.CapWifiSet && w.Enabled != nil:
		c.airplaneSwitch(m.Cap, *w.Enabled)
	case m.Cap == ui.CapBTSet && bt.Enabled != nil:
		c.airplaneSwitch(m.Cap, *bt.Enabled)
	case m.Cap == ui.CapBTSet && bt.Phonebook != nil && bt.Address != "":
		was := c.settings.clone()
		if c.settings.BTPhonebook == nil {
			c.settings.BTPhonebook = map[string]bool{}
		}
		c.settings.BTPhonebook[bt.Address] = *bt.Phonebook
		if err := c.keepSettings(was); err != nil {
			reply(nil, err)
			return
		}
	case m.Cap == ui.CapBTForget && c.settings.BTPhonebook != nil:
		// Not unpaired while the access stays on the flash: paired again,
		// the device would have it without asking.
		was := c.settings.clone()
		delete(c.settings.BTPhonebook, bt.Address)
		if err := c.keepSettings(was); err != nil {
			reply(nil, err)
			return
		}
	case m.Cap == ui.CapWifiSet && w.Metered != "":
		if w.SSID == "" {
			reply(nil, errors.New("wifi.set's metered needs the network's ssid"))
			return
		}
		if err := c.setMetered(w.SSID, w.Metered); err != nil {
			reply(nil, err)
			return
		}
	case m.Cap == ui.CapWifiForget && c.settings.WifiMetered[w.SSID] != "":
		c.forgetMetered(w.SSID)
	}
	// switched: the user's switch outside airplane mode, kept once the
	// radio has followed it.
	var switched *bool
	switch {
	case c.settings.Airplane:
	case m.Cap == ui.CapWifiSet:
		switched = w.Enabled
	case m.Cap == ui.CapBTSet:
		switched = bt.Enabled
	}
	book := maps.Clone(c.settings.BTPhonebook)
	choices := c.meteredChoices()
	work := func() {
		var out any
		var err error
		switch {
		case m.Cap == ui.CapWifiState && wifi == nil:
			out = ui.WifiState{State: "off", Networks: []ui.WifiNet{}}
		case m.Cap == ui.CapBTState && blue == nil:
			out = ui.BTState{Devices: []ui.BTDevice{}}
		case wifi == nil && (m.Cap == ui.CapWifiSet || m.Cap == ui.CapWifiConnect || m.Cap == ui.CapWifiForget):
			err = errors.New(tr.T("This device has no Wi-Fi"))
		case blue == nil && (m.Cap == ui.CapBTSet || m.Cap == ui.CapBTPair || m.Cap == ui.CapBTForget):
			err = errors.New(tr.T("This device has no Bluetooth"))
		case m.Cap == ui.CapWifiState:
			var st ui.WifiState
			if st, err = wifi.state(); err == nil {
				l, _ := wifi.link()
				c.meteredNets(&st, l, choices)
			}
			out = st
		case m.Cap == ui.CapWifiSet && w.Enabled != nil:
			err = wifi.setEnabled(*w.Enabled)
		case m.Cap == ui.CapWifiConnect:
			if err = wifi.connect(w.SSID, w); err == nil {
				// What detection finds is ready by the time something asks.
				go func() {
					if l, lerr := wifi.link(); lerr == nil && l.addr != "" {
						c.meterHint(l)
					}
				}()
			}
		case m.Cap == ui.CapWifiForget:
			err = wifi.forget(w.SSID)
		case m.Cap == ui.CapBTState:
			var st ui.BTState
			st, err = blue.state()
			for i, d := range st.Devices {
				if v, ok := book[d.Address]; ok && d.Paired {
					st.Devices[i].Phonebook = map[bool]string{true: "allowed", false: "denied"}[v]
				}
			}
			out = st
		case m.Cap == ui.CapBTSet:
			if bt.Enabled != nil {
				err = blue.setEnabled(*bt.Enabled)
			}
			if err == nil && bt.Discover != nil {
				err = blue.discover(*bt.Discover)
			}
		case m.Cap == ui.CapBTPair:
			err = blue.pair(bt.Address)
		case m.Cap == ui.CapBTForget:
			err = blue.forget(bt.Address)
		}
		if err != nil && m.Cap != ui.CapWifiState && m.Cap != ui.CapBTState {
			c.log.Printf("radios: %s: %v", m.Cap, err)
		}
		if out == nil && err == nil {
			out = map[string]bool{"ok": true}
		}
		c.Post(func() {
			if switched != nil && err == nil {
				c.keepSwitch(m.Cap, *switched)
			}
			if m.Cap == ui.CapWifiSet || m.Cap == ui.CapWifiConnect || m.Cap == ui.CapWifiForget {
				c.netMoved()
			}
			reply(out, err)
		})
	}
	switch m.Cap {
	case ui.CapWifiState, ui.CapBTState:
		go work()
	case ui.CapWifiSet, ui.CapWifiConnect, ui.CapWifiForget:
		c.wifiOrder.run(work)
	default:
		c.btOrder.run(work)
	}
}

// keepSwitch saves the user's Wi-Fi or Bluetooth switch (radiosAtBoot).
func (c *Core) keepSwitch(capName string, on bool) {
	s := &c.settings
	switch {
	case capName == ui.CapWifiSet && s.WifiOff == on:
		s.WifiOff = !on
	case capName == ui.CapBTSet && s.BTOff == on:
		s.BTOff = !on
	default:
		return
	}
	c.saveSettings()
}

// barsOf turns a signal in dBm into the status bar's bars.
func barsOf(dbm int) int {
	switch {
	case dbm >= -60:
		return 4
	case dbm >= -67:
		return 3
	case dbm >= -75:
		return 2
	case dbm >= -85:
		return 1
	}
	return 0
}

// The simulated radios: what a developer machine shows.

type simNet struct {
	ui.WifiNet
	pass             string
	identity, domain string // 802.1X
	// meteredHint: what its DHCP server says of being metered (a phone's
	// hotspot sends Android's hint, metered.go).
	meteredHint string
	// noRoute: its DHCP server gives the phone no router.
	noRoute bool
}

type simWifi struct {
	mu      sync.Mutex
	enabled bool
	nets    []*simNet
	ap      *simAP // the personal hotspot while it is on (hotspot.go)
	// addr is the phone's address on the network it is on (tests change
	// it as a new DHCP lease would).
	addr string
	// joining is the network connect is on its way to.
	joining string
	// relist is how many looks after a forget find no network, as a list
	// that comes back a refresh later (tests set it); blank is those
	// left, blanked those taken.
	relist, blank, blanked int
}

func newSimWifi() *simWifi {
	return &simWifi{enabled: true, addr: "192.168.50.23", nets: []*simNet{
		{WifiNet: ui.WifiNet{SSID: "Kario-Office", Security: "psk", Signal: 4}, pass: "kario1234"},
		{WifiNet: ui.WifiNet{SSID: "Kario-Guest", Security: "open", Signal: 3}},
		{WifiNet: ui.WifiNet{SSID: "CMCC-8F2A", Security: "psk", Signal: 1}, pass: "unknown!"},
	}}
}

// addEnterprise puts an 802.1X access point in range whose server takes
// one user and has a certificate for domain (selftest).
func (s *simWifi) addEnterprise(ssid, identity, pass, domain string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nets = append([]*simNet{{WifiNet: ui.WifiNet{SSID: ssid, Security: "8021x", Signal: 4}, pass: pass, identity: identity, domain: domain}}, s.nets...)
}

// checkEnterprise: what joining a new 802.1X network needs, checked before
// anything is written or sent.
func checkEnterprise(c ui.WifiArgs) error {
	switch {
	case c.Identity == "" || c.Passphrase == "" || c.Domain == "":
		return errors.New(ui.ErrNeedCredentials)
	case strings.ContainsAny(c.Identity+c.Passphrase+c.Domain, "\n\r"):
		return errors.New(tr.T("Line breaks are not allowed"))
	case !domainName.MatchString(c.Domain):
		return errors.New(tr.T("“%s” is not a domain name", c.Domain))
	case c.EAP != "" && c.EAP != "peap" && c.EAP != "ttls" && c.EAP != "ttls-pap":
		return errors.New(tr.T("Unknown EAP method %s", c.EAP))
	}
	return nil
}

var domainName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)+$`)

// addNetwork puts an access point in range (selftest), whose DHCP server
// gives meteredHint ("" none); one already in range under that name stays
// as it is.
func (s *simWifi) addNetwork(ssid, pass, meteredHint string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.find(ssid) != nil {
		return
	}
	sec := "psk"
	if pass == "" {
		sec = "open"
	}
	s.nets = append([]*simNet{{WifiNet: ui.WifiNet{SSID: ssid, Security: sec, Signal: 4}, pass: pass, meteredHint: meteredHint}}, s.nets...)
}

// removeNetwork takes the access point of ssid out of range (selftest).
func (s *simWifi) removeNetwork(ssid string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nets = slices.DeleteFunc(s.nets, func(n *simNet) bool { return n.SSID == ssid })
}

// ownOnly takes the access points tests put in range (addNetwork,
// addEnterprise) out of it until back, which puts those still away back
// where they were (selftest: a list compared with its baseline).
func (s *simWifi) ownOnly() (back func(), err error) {
	own := map[string]bool{}
	for _, n := range newSimWifi().nets {
		own[n.SSID] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var away []*simNet
	for _, n := range s.nets {
		if own[n.SSID] {
			continue
		}
		if n.Connected || s.joining == n.SSID {
			return nil, fmt.Errorf("the phone is on %s", n.SSID)
		}
		away = append(away, n)
	}
	s.nets = slices.DeleteFunc(s.nets, func(n *simNet) bool { return !own[n.SSID] })
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i := len(away) - 1; i >= 0; i-- {
			if s.find(away[i].SSID) == nil {
				s.nets = append([]*simNet{away[i]}, s.nets...)
			}
		}
	}, nil
}

func (s *simWifi) state() (ui.WifiState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := ui.WifiState{Backend: "sim", Enabled: s.enabled, State: "off", Networks: []ui.WifiNet{}}
	if !s.enabled {
		return st, nil
	}
	st.State = "disconnected"
	if s.blank > 0 {
		s.blank--
		s.blanked++
		return st, nil
	}
	for _, n := range s.nets {
		st.Networks = append(st.Networks, n.WifiNet)
		if n.Connected {
			st.State, st.Address = "connected", s.addr
		}
	}
	sort.SliceStable(st.Networks, func(i, j int) bool { return st.Networks[i].Signal > st.Networks[j].Signal })
	return st, nil
}

func (s *simWifi) link() (wifiLink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.nets {
		if s.enabled && n.Connected {
			return wifiLink{ssid: n.SSID, addr: s.addr, hint: n.meteredHint}, nil
		}
	}
	return wifiLink{}, nil
}

func (s *simWifi) setEnabled(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enabled = on
	for _, n := range s.nets {
		n.Connected = n.Connected && on
	}
	return nil
}

func (s *simWifi) find(ssid string) *simNet {
	for _, n := range s.nets {
		if n.SSID == ssid {
			return n
		}
	}
	return nil
}

func (s *simWifi) connect(ssid string, cred ui.WifiArgs) error {
	s.mu.Lock()
	s.joining = ssid
	s.mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.joining = ""
	n := s.find(ssid)
	pass := cred.Passphrase
	switch {
	case !s.enabled:
		return errors.New(tr.T("Wi-Fi is off"))
	case n == nil:
		return errors.New(tr.T("Out of range"))
	case n.Security == "psk" && !n.Known && pass == "":
		return errors.New(ui.ErrNeedPassphrase)
	case n.Security == "psk" && !n.Known && pass != n.pass:
		return errors.New(tr.T("Connection failed: wrong passphrase"))
	case n.Security == "8021x" && !n.Known:
		if err := checkEnterprise(cred); err != nil {
			return err
		}
		// What a RADIUS server and its certificate would decide.
		switch {
		case cred.Domain != n.domain:
			return errors.New(tr.T("Connection failed: the server's certificate is not for %s", cred.Domain))
		case cred.Identity != n.identity || pass != n.pass:
			return errors.New(tr.T("Connection failed: wrong user name or password"))
		}
	}
	for _, x := range s.nets {
		x.Connected = false
	}
	n.Connected, n.Known = true, true
	return nil
}

func (s *simWifi) forget(ssid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := s.find(ssid); n != nil {
		n.Known, n.Connected = false, false
	}
	s.blank = s.relist
	return nil
}

type simBT struct {
	mu          sync.Mutex
	enabled     bool
	discovering bool
	devices     []*ui.BTDevice
	added       int // devices ever added: their addresses stay unique when one goes
	// withScreen: devices that show a code to compare (a phone, a car);
	// the others pair as a headset does, without one. giveUp: the one
	// being compared with gives up (selftest's bt-giveup).
	withScreen map[string]bool
	giveUp     chan struct{}
	confirm    func(name string, passkey uint32, gone <-chan struct{}) (yes, no bool)
	// keyboards: devices whose user types the code the phone shows
	// (bluezRadio's show), then Enter (selftest's bt-keyboard); keys is
	// what is typed on the one pairing: the digits so far, or -1 Enter.
	keyboards map[string]bool
	keys      chan int
	show      func(name, code string, entered int, gone <-chan struct{}, back func())
	// serve answers a device's OBEX session on the phone's side; peerBox
	// keeps what the devices were sent (btobex.go).
	serve   func(uuid, addr, name string, link io.ReadWriteCloser, mtu int)
	peerBox *obexState
	// open: the device-and-profile connections in use. BlueZ too has one
	// per device and profile, until the side that made it closes it.
	open map[string]bool
	// phones: the old phones to move from, by address (selftest); they
	// serve their phone book and messages.
	phones map[string]*btphone.Phone
}

// connect pairs a connection's two ends for a device's profile.
func (s *simBT) connect(addr, uuid string) (dialer io.ReadWriteCloser, answerer net.Conn, err error) {
	key := addr + " " + uuid
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open[key] {
		return nil, nil, errors.New("the device's last connection to this service is still open")
	}
	if s.open == nil {
		s.open = map[string]bool{}
	}
	s.open[key] = true
	a, b := net.Pipe()
	return &simLink{Conn: a, done: func() {
		s.mu.Lock()
		delete(s.open, key)
		s.mu.Unlock()
	}}, b, nil
}

type simLink struct {
	net.Conn
	once    sync.Once
	done    func()
	version uint16
}

func (l *simLink) peerVersion() uint16 { return l.version }

func (l *simLink) Close() error {
	err := l.Conn.Close()
	l.once.Do(l.done)
	return err
}

// obexDial reaches a paired simulated device's inbox, which takes every
// file, or an old phone's phone book and messages (PBAP 1.2).
func (s *simBT) obexDial(addr, uuid string) (io.ReadWriteCloser, int, error) {
	s.mu.Lock()
	paired := false
	for _, d := range s.devices {
		paired = paired || (d.Address == addr && d.Paired)
	}
	on, ph := s.enabled, s.phones[addr]
	s.mu.Unlock()
	switch {
	case !on:
		return nil, 0, errors.New(tr.T("Bluetooth is off"))
	case !paired:
		return nil, 0, errors.New(tr.T("Pair with the device first"))
	case uuid == uuidOPP:
	case ph != nil && (uuid == uuidPBAP || uuid == uuidMAS && ph.HasMessages()):
		phone, dev, err := s.connect(addr, uuid)
		if err != nil {
			return nil, 0, err
		}
		if uuid == uuidPBAP {
			phone.(*simLink).version = obex.PBAP12
		}
		go func() {
			defer dev.Close()
			_ = ph.Server().Serve(dev, 0)
		}()
		return phone, 0, nil
	default:
		return nil, 0, errNotOffered
	}
	phone, dev, err := s.connect(addr, uuid)
	if err != nil {
		return nil, 0, err
	}
	go s.peerBox.serve(uuid, dev, 0)
	return phone, 0, nil
}

// addOldPhone puts an old phone to move from nearby (selftest): it shows
// a pairing code and serves ph.
func (s *simBT) addOldPhone(name string, ph *btphone.Phone) {
	s.addPeer(name, true)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phones == nil {
		s.phones = map[string]*btphone.Phone{}
	}
	s.phones[s.devices[len(s.devices)-1].Address] = ph
}

// peerLink: the first paired simulated device opens a session to the
// phone's service (the selftest's push and phone book).
func (s *simBT) peerLink(uuid string) (io.ReadWriteCloser, int, error) {
	s.mu.Lock()
	var addr, name string
	for _, d := range s.devices {
		if d.Paired && addr == "" {
			addr, name = d.Address, d.Name
		}
	}
	on := s.enabled
	s.mu.Unlock()
	if !on || addr == "" {
		return nil, 0, errors.New("no paired simulated device in range")
	}
	dev, phone, err := s.connect("peer "+addr, uuid)
	if err != nil {
		return nil, 0, err
	}
	go s.serve(uuid, addr, name, phone, 0)
	return dev, 0, nil
}

// addPeer makes a device discoverable nearby (selftest); screen: it shows a
// pairing code the user compares.
func (s *simBT) addPeer(name string, screen bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.added++
	addr := fmt.Sprintf("02:4B:41:52:49:%02X", s.added)
	s.devices = append(s.devices, &ui.BTDevice{Address: addr, Name: name})
	if screen {
		if s.withScreen == nil {
			s.withScreen, s.giveUp = map[string]bool{}, make(chan struct{})
		}
		s.withScreen[addr] = true
	}
}

func (s *simBT) state() (ui.BTState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := ui.BTState{Backend: "sim", Enabled: s.enabled, Discovering: s.discovering, Name: tr.T("Kario phone"), Devices: []ui.BTDevice{}}
	if s.enabled {
		for _, d := range s.devices {
			if d.Paired || s.discovering {
				st.Devices = append(st.Devices, *d)
			}
		}
	}
	return st, nil
}

func (s *simBT) setEnabled(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enabled, s.discovering = on, s.discovering && on
	return nil
}

func (s *simBT) discover(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled {
		return errors.New(tr.T("Bluetooth is off"))
	}
	s.discovering = on
	return nil
}

func (s *simBT) pair(addr string) error {
	s.mu.Lock()
	var d *ui.BTDevice
	for _, x := range s.devices {
		if x.Address == addr {
			d = x
		}
	}
	keyboard, screen, giveUp := s.keyboards[addr], s.withScreen[addr], s.giveUp
	s.mu.Unlock()
	if d == nil {
		return errors.New(tr.T("Cannot find this device"))
	}
	var err error
	switch {
	case keyboard:
		err = s.typeCode(d.Name)
	case screen:
		err = s.compare(d.Name, giveUp)
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d.Paired, d.Connected = true, true
	return nil
}

// compare is the pairing of a device with a screen: the code to compare
// on the phone until the user answers (no: the pairing ends cancelled,
// as BlueZ's does), or until the device gives up, which takes the
// question away and ends it cancelled, as BlueZ's Cancel does. No
// answer in time is a failure.
func (s *simBT) compare(name string, giveUp <-chan struct{}) error {
	gone, answer := make(chan struct{}), make(chan error, 1)
	go func() {
		switch yes, no := s.confirm(name, 482913, gone); {
		case yes:
			answer <- nil
		case no:
			answer <- errors.New(ui.ErrCancelled)
		default:
			answer <- fmt.Errorf(tr.T("Pairing failed: %w"), context.DeadlineExceeded)
		}
	}()
	select {
	case err := <-answer:
		return err
	case <-giveUp:
		close(gone)
		<-answer
		return errors.New(ui.ErrCancelled)
	}
}

// giveUpPairing: the device the user compares the code with gives up.
func (s *simBT) giveUpPairing() error {
	s.mu.Lock()
	giveUp := s.giveUp
	s.mu.Unlock()
	select {
	case giveUp <- struct{}{}:
		return nil
	case <-time.After(5 * time.Second):
		return errors.New("no device is waiting for the code to be compared")
	}
}

// addKeyboard makes a keyboard discoverable nearby (selftest), which pairs
// by its user typing the code the phone shows.
func (s *simBT) addKeyboard(name string) {
	s.addPeer(name, false)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keyboards == nil {
		s.keyboards, s.keys = map[string]bool{}, make(chan int)
	}
	s.keyboards[s.devices[len(s.devices)-1].Address] = true
}

// typeCode is a keyboard's pairing: the code shown, its digits typed
// there as keys says, until Enter; Back on the phone cancels it.
func (s *simBT) typeCode(name string) error {
	const code = "482913"
	ended, back := make(chan struct{}), make(chan struct{}, 1)
	defer close(ended)
	cancel := func() {
		select {
		case back <- struct{}{}:
		default:
		}
	}
	s.show(name, code, 0, ended, cancel)
	for {
		select {
		case n := <-s.keys:
			if n < 0 {
				return nil
			}
			s.show(name, code, n, ended, cancel)
		case <-back:
			return errors.New(ui.ErrCancelled)
		case <-time.After(pairTimeout):
			return fmt.Errorf(tr.T("Pairing failed: %w"), context.DeadlineExceeded)
		}
	}
}

// removePeer takes the devices of that name out of range (selftest), but
// not a paired one.
func (s *simBT) removePeer(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.devices[:0]
	for _, d := range s.devices {
		if d.Name != name || d.Paired {
			kept = append(kept, d)
			continue
		}
		delete(s.withScreen, d.Address)
		delete(s.keyboards, d.Address)
		delete(s.phones, d.Address)
	}
	if len(kept) == len(s.devices) {
		return fmt.Errorf("no device %q nearby that is not paired", name)
	}
	clear(s.devices[len(kept):])
	s.devices = kept
	return nil
}

// typeOnKeyboard is what the user types on the keyboard being paired: n
// digits of the code so far, or Enter (-1).
func (s *simBT) typeOnKeyboard(n int) error {
	select {
	case s.keys <- n:
		return nil
	case <-time.After(5 * time.Second):
		return errors.New("no keyboard is pairing")
	}
}

func (s *simBT) forget(addr string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.devices {
		if d.Address == addr {
			d.Paired, d.Connected = false, false
		}
	}
	return nil
}
