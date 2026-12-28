package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// Wi-Fi in deep standby (28-battery.md §13.3). While its station is on no
// network iwd scans by itself to join a saved network: a quick scan of the
// saved networks' channels, then full scans 10 s, 20 s and so on up to
// every 300 s apart (station.c's autoconnect states, scan.c's periodic
// scan). Its timers run on the monotonic clock, which stops while the
// phone sleeps, so those scans fall in the wakes. In deep standby the
// Shell holds them: with the station on no network it calls iwd's
// Station.Disconnect, which on such a station turns its autoconnect off,
// ending the periodic scan, and does nothing else (station_dbus_disconnect,
// station_set_autoconnect; nothing is written to disk). iwd 3.12 has no
// other way: a known network's AutoConnect is written into its file and
// leaves the periodic scan on, and the station's own AutoConnect property
// is there only in iwd's developer mode. Out of deep standby (the screen
// on, motion, external power) only a Connect that starts or a new station
// turns autoconnect on again, so the Shell powers the device off and on,
// as at boot (station_create). With no saved network iwd joins by itself
// there is nothing to join: autoconnect stays off until the user's next
// join, the network list and the network location scanning as before.
//
// Once in each maintenance window (standbywindow.go) iwd looks for a saved
// network the same way: the device powered off and on, the new station
// quick-scans the channels of the saved networks it was on last and, with
// none of them there, scans every channel at once (station_quick_scan_
// trigger, autoconnect_full's first periodic scan). Nothing lighter works
// without developer mode: a scan of given channels is StationDebug's, and
// Station.Scan scans every channel and joins nothing while autoconnect is
// off (station_dbus_scan_done). The window's batch waits for the look, at
// most windowLook, so it finds the network iwd joined. When the window
// closes a station on no network is held again, one on a network or
// joining one is left as it is. A new station while they are held (iwd
// started again, the device added again as its driver reloads)
// autoconnects: it is held again.

// windowLook bounds the window's look for a saved network; iwdLookPoll is
// how often the station is looked at meanwhile.
const (
	windowLook  = 10 * time.Second
	iwdLookPoll = 250 * time.Millisecond
)

// wifiHolder is a Wi-Fi radio whose own scans the Shell holds in deep
// standby.
type wifiHolder interface {
	// holdScans stops them while the station is on no network: "" if it
	// did, else why not.
	holdScans() (string, error)
	// resumeScans lets them go on again: what it did, and whether they
	// are still held (no saved network is joined by itself).
	resumeScans() (string, bool, error)
	// joining follows the station resumeScans let go on until it is on a
	// network, has scanned and is on none, or d has passed: what it came
	// to, and whether it is on a network.
	joining(d time.Duration) (string, bool)
}

// wifiHold is the hold on the radio's own scans: held by the Shell; busy,
// a change under way off the loop; looked, when the station was last
// looked at in deep standby without being held (it is looked at again at
// the next wake, should it have left its network); window, the
// maintenance window whose look let them go on (0: none).
type wifiHold struct {
	held, busy bool
	looked     time.Time
	window     int
}

// wifiStandby holds the radio's own scans in deep standby while the
// station is on no network but in a maintenance window, and lets them go
// on out of it, on the loop; the radio is asked off it, after the changes
// the apps asked for.
func (c *Core) wifiStandby() {
	q, ok := c.wifi.(wifiHolder)
	h := &c.radios.wifiHold
	if !ok || h.busy {
		return
	}
	deep := c.standbyPhase() == standbyDeep
	switch {
	case !deep && h.held:
		h.busy = true
		why := c.standby.phase + " (" + c.standby.why + ")"
		c.wifiOrder.run(func() {
			said, _, err := q.resumeScans()
			c.Post(func() {
				h.busy, h.held, h.window = false, false, 0
				if err != nil {
					c.screenLog("wifi: standby %s: iwd's own scans not let go on again: %v", why, err)
				} else {
					c.screenLog("wifi: standby %s: iwd's own scans go on again: %s", why, said)
				}
				c.trySleep()
			})
		})
	case !deep:
		h.looked, h.window = time.Time{}, 0
	case h.held || !h.looked.IsZero() && !h.looked.Before(c.sleep.woke):
	case c.inWindow(c.now()) || c.windowOpening():
	default:
		h.busy, h.looked = true, c.now()
		after := ""
		if h.window > 0 {
			after = fmt.Sprintf("maintenance window %d over, ", h.window)
		}
		c.wifiOrder.run(func() {
			not, err := q.holdScans()
			c.Post(func() {
				h.busy, h.held = false, err == nil && not == ""
				switch {
				case err != nil:
					c.screenLog("wifi: deep standby: iwd's own scans not held: %v", err)
				case h.held:
					c.screenLog("wifi: deep standby: iwd's own scans held (%sthe station is on no network)", after)
				case after != "":
					c.screenLog("wifi: deep standby: %s%s: left as it is", after, not)
				}
				h.window = 0
				c.trySleep()
			})
		})
	}
}

// wifiWindowLook lets iwd look for a saved network as maintenance window
// n opens, its own scans held, then runs then, the window's batch: once
// the station is on a network (after a look at the network the jobs
// read) or iwd found none. With nothing held, then runs at once.
func (c *Core) wifiWindowLook(n int, then func()) {
	q, ok := c.wifi.(wifiHolder)
	h := &c.radios.wifiHold
	if !ok || h.busy || !h.held {
		then()
		return
	}
	h.busy = true
	c.wifiOrder.run(func() {
		said, held, err := q.resumeScans()
		on := false
		if err == nil && !held {
			var what string
			what, on = q.joining(windowLook)
			said += "; " + what
		}
		c.Post(func() {
			h.busy = false
			if err != nil {
				c.screenLog("wifi: maintenance window %d: iwd did not look for a saved network: %v", n, err)
			} else {
				h.held, h.looked = held, time.Time{}
				if !held {
					h.window = n
				}
				c.screenLog("wifi: maintenance window %d: iwd looks for a saved network: %s", n, said)
			}
			c.trySleep()
			if on {
				c.netMoved()
				c.lookNetwork(func(netNow) { then() })
				return
			}
			then()
		})
	})
}

// wifiNewStation: iwd made a new station (iwd's InterfacesAdded), which
// autoconnects: one whose scans were held is held again.
func (c *Core) wifiNewStation() {
	h := &c.radios.wifiHold
	if !h.held || h.busy {
		return
	}
	h.held, h.looked = false, time.Time{}
	c.screenLog("wifi: deep standby: iwd made a new station, which scans by itself; holding it again")
	c.wifiStandby()
}

// watchStations calls back, on a goroutine of its own, with each station
// iwd adds on bus: iwd started again, or the device added again.
func watchStations(bus *dbus.Conn, added func(dbus.ObjectPath)) error {
	const objects = "org.freedesktop.DBus.ObjectManager"
	if err := bus.AddMatchSignal(dbus.WithMatchSender(iwdName), dbus.WithMatchInterface(objects), dbus.WithMatchMember("InterfacesAdded")); err != nil {
		return err
	}
	ch := make(chan *dbus.Signal, 8)
	bus.Signal(ch)
	go func() {
		for s := range ch {
			if s.Name != objects+".InterfacesAdded" || len(s.Body) != 2 {
				continue
			}
			p, _ := s.Body[0].(dbus.ObjectPath)
			ifs, _ := s.Body[1].(map[string]map[string]dbus.Variant)
			if _, ok := ifs[iwdSta]; ok && strings.HasPrefix(string(p), "/net/connman/iwd/") {
				added(p)
			}
		}
	}()
	return nil
}

// holdScans has iwd's station, on no network and not joining one, give
// up its autoconnect.
func (r *iwdRadio) holdScans() (string, error) {
	o, err := r.load()
	if err != nil {
		return "", err
	}
	dev := o.device()
	if _, ok := o[dev][iwdSta]; !ok || o.prop(dev, iwdDevice, "Powered") != true {
		return "no station", nil
	}
	if st, _ := o.prop(dev, iwdSta, "State").(string); st != "disconnected" {
		return "the station is " + st, nil
	}
	// iwd's State is "disconnected" while it autoconnects too: a join it
	// begins after this look is given up, as if it had found nothing.
	if err := busCall(r.bus.Object(iwdName, dev), iwdSta+".Disconnect").Err; err != nil {
		return "", err
	}
	return "", nil
}

// resumeScans gives iwd's station its autoconnect back after holdScans.
// A station on a network or joining one has it from that Connect, a
// station powered off gets it when it is powered on.
func (r *iwdRadio) resumeScans() (string, bool, error) {
	o, err := r.load()
	if err != nil {
		return "", true, err
	}
	dev := o.device()
	if _, ok := o[dev][iwdSta]; !ok || o.prop(dev, iwdDevice, "Powered") != true {
		return "no station", false, nil
	}
	if st, _ := o.prop(dev, iwdSta, "State").(string); st != "disconnected" {
		return "the station is " + st, false, nil
	}
	auto := false
	for p := range o {
		if _, ok := o.prop(p, iwdKnown, "Name").(string); ok {
			a, set := o.prop(p, iwdKnown, "AutoConnect").(bool)
			auto = auto || a || !set
		}
	}
	if !auto {
		return "no saved network is joined automatically; autoconnect stays off until the next join", true, nil
	}
	if err := r.setEnabled(false); err != nil {
		return "", true, err
	}
	if err := r.setEnabled(true); err != nil {
		return "", true, fmt.Errorf("Wi-Fi turned off, not on again: %w", err)
	}
	return "Wi-Fi turned off and on", false, nil
}

// joining: the new station's Scanning is false until its first scan is
// under way, so "on no network" counts only once one was seen.
func (r *iwdRadio) joining(d time.Duration) (string, bool) {
	start := time.Now()
	scanned := false
	for {
		o, err := r.load()
		if err != nil {
			return err.Error(), false
		}
		dev := o.device()
		st, _ := o.prop(dev, iwdSta, "State").(string)
		scanning, _ := o.prop(dev, iwdSta, "Scanning").(bool)
		took := time.Since(start).Round(100 * time.Millisecond)
		switch {
		case dev == "" || o.prop(dev, iwdDevice, "Powered") != true:
			return "no station", false
		case st == "connected" || st == "roaming":
			n, _ := o.prop(dev, iwdSta, "ConnectedNetwork").(dbus.ObjectPath)
			name, _ := o.prop(n, iwdNet, "Name").(string)
			return fmt.Sprintf("joined %q (%s)", name, took), true
		case st == "disconnected" && scanned && !scanning:
			return fmt.Sprintf("iwd scanned and is on no network (%s)", took), false
		case took >= d:
			return fmt.Sprintf("the station is still %s after %s", st, d), false
		}
		scanned = scanned || scanning
		time.Sleep(iwdLookPoll)
	}
}
