package shell

import (
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/kario-os/kario/ui"
)

// The status bar's Wi-Fi (FrameStatus.Wifi, 23-renderer-protocol.md §4):
// the station on a network with its bars, on its way to one, or on one
// with no default route out of its interface (no address from the
// network's DHCP server, or no router in its answer: no way to the
// internet); nothing while Wi-Fi is off or on no network, as on Android
// and iOS. The Shell looks off the loop (the radios answer over the bus)
// every wifiBarEvery while the screen is on, and at once when the network
// may have changed (pushNetCheck's callers). A network whose router lets
// nothing through (a captive portal before signing in) still counts as
// connected: no probe of the internet is made.

const (
	wifiConnected  = "connected"
	wifiConnecting = "connecting"
	wifiNoInternet = "no_internet"
)

// wifiBarEvery is how often the bar looks while the screen is on: the
// signal changes without a network event.
const wifiBarEvery = 5 * time.Second

// wifiBar is a look at the station for the status bar: its state
// (wifiConnected or wifiConnecting, "" off or on no network) and, on a
// network, its bars and whether its interface has a default route.
type wifiBar struct {
	state string
	bars  int
	route bool
}

// wifiBarState is the bar's last look taken, when the last one started,
// and the looks in turn: seq the last started, taken the last taken.
type wifiBarState struct {
	order      inOrder
	bar        wifiBar
	at         time.Time
	seq, taken int
}

// routes6File is the kernel's IPv6 routes (routesFile the IPv4 ones).
var routes6File = "/proc/net/ipv6_route"

// routeOut: the main routing table has a default route, IPv4 or IPv6,
// out of the interface.
func routeOut(ifname string) bool {
	v4, _ := os.ReadFile(routesFile)
	v6, _ := os.ReadFile(routes6File)
	return hasDefaultRoute(string(v4), string(v6), ifname)
}

// hasDefaultRoute reads routeOut's tables: /proc/net/route's lines (a
// destination and mask of 0, the route up) and /proc/net/ipv6_route's
// (::/0, the interface last).
func hasDefaultRoute(v4, v6, ifname string) bool {
	if ifname == "" {
		return false
	}
	for _, line := range strings.Split(v4, "\n") {
		f := strings.Fields(line)
		if len(f) < 8 || f[0] != ifname || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		if flags, err := strconv.ParseUint(f[3], 16, 16); err == nil && flags&1 != 0 {
			return true
		}
	}
	for _, line := range strings.Split(v6, "\n") {
		f := strings.Fields(line)
		if len(f) == 10 && f[9] == ifname && f[0] == strings.Repeat("0", 32) && f[1] == "00" {
			return true
		}
	}
	return false
}

// iwdStaDiag is iwd's station diagnostics: the connection's live RSSI.
const iwdStaDiag = iwdName + ".StationDiagnostic"

// bar asks iwd for the station's state and, on a network, its signal:
// the diagnostics' RSSI, or where iwd gives none the network's from its
// last scan. It starts no scan.
func (r *iwdRadio) bar() (wifiBar, error) {
	o, err := r.load()
	if err != nil {
		return wifiBar{}, err
	}
	dev := o.device()
	if dev == "" || o.prop(dev, iwdDevice, "Powered") != true {
		return wifiBar{}, nil
	}
	switch st, _ := o.prop(dev, iwdSta, "State").(string); st {
	case "connecting":
		return wifiBar{state: wifiConnecting}, nil
	case "connected", "roaming":
	default:
		return wifiBar{}, nil
	}
	b := wifiBar{state: wifiConnected}
	sta := r.bus.Object(iwdName, dev)
	var diag map[string]dbus.Variant
	if busCall(sta, iwdStaDiag+".GetDiagnostics").Store(&diag) == nil {
		if rssi, ok := diag["RSSI"].Value().(int16); ok {
			b.bars = barsOf(int(rssi))
		}
	} else {
		var ordered []struct {
			Path   dbus.ObjectPath
			Signal int16
		}
		on, _ := o.prop(dev, iwdSta, "ConnectedNetwork").(dbus.ObjectPath)
		if busCall(sta, iwdSta+".GetOrderedNetworks").Store(&ordered) == nil {
			for _, n := range ordered {
				if n.Path == on {
					b.bars = barsOf(int(n.Signal) / 100)
				}
			}
		}
	}
	name, _ := o.prop(dev, iwdDevice, "Name").(string)
	b.route = routeOut(name)
	return b, nil
}

// bar is the simulated station: on its way to a network while connect
// waits, on the network it joined with that network's bars.
func (s *simWifi) bar() (wifiBar, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled {
		return wifiBar{}, nil
	}
	for _, n := range s.nets {
		if n.Connected {
			return wifiBar{state: wifiConnected, bars: n.Signal, route: !n.noRoute}, nil
		}
	}
	if s.joining != "" {
		return wifiBar{state: wifiConnecting}, nil
	}
	return wifiBar{}, nil
}

// wifiBarTick looks again once wifiBarEvery has passed, while the screen
// is on (a screen that comes on looks at once).
func (c *Core) wifiBarTick() {
	if c.wifi != nil && !c.screen.off && time.Since(c.radios.wifiBar.at) >= wifiBarEvery {
		c.wifiBarLook()
		c.setupWifiRead()
	}
}

// wifiBarLook looks at the station for the bar off the loop, after the
// looks already under way.
func (c *Core) wifiBarLook() {
	w := &c.radios.wifiBar
	w.seq++
	w.at = time.Now()
	seq, wifi := w.seq, c.wifi
	w.order.run(func() {
		b := lookWifiBar(wifi)
		c.Post(func() { c.wifiBarTake(seq, b) })
	})
}

// wifiBarNow looks in step, on the loop: a compared snapshot shows the
// station as it is when it is taken, not as the last look found it.
func (c *Core) wifiBarNow() {
	w := &c.radios.wifiBar
	w.seq++
	w.at = time.Now()
	c.wifiBarTake(w.seq, lookWifiBar(c.wifi))
}

// wifiBarTake takes a look's answer unless a later look's was taken.
func (c *Core) wifiBarTake(seq int, b wifiBar) {
	w := &c.radios.wifiBar
	if seq > w.taken {
		w.taken, w.bar = seq, b
	}
}

func lookWifiBar(wifi wifiRadio) wifiBar {
	if wifi == nil {
		return wifiBar{}
	}
	b, err := wifi.bar()
	if err != nil {
		return wifiBar{}
	}
	return b
}

// wifiShown is the bar's Wi-Fi as the frame has it: its state and, on a
// network, its bars.
func (c *Core) wifiShown() (state string, bars int) {
	b := c.radios.wifiBar.bar
	switch {
	case b.state == wifiConnected && !b.route:
		return wifiNoInternet, b.bars
	case b.state == wifiConnected:
		return wifiConnected, b.bars
	}
	return b.state, 0
}

// wifiMark is the text status bar's Wi-Fi, five columns whatever its
// state, so a middle that fits beside the marks that stay still does:
// "WiFi" and one block as high as its bars (the lowest while on a
// network with none), "!" in its place where there is no way to the
// internet, "…" while it connects; "" none.
func (c *Core) wifiMark() string {
	state, bars := c.wifiShown()
	switch state {
	case wifiConnecting:
		return "WiFi…"
	case wifiConnected:
		return "WiFi" + barGlyphs[min(max(bars, 1), 4)-1]
	case wifiNoInternet:
		return "WiFi!"
	}
	return ""
}

// barGlyphs are the text status bar's signal bars, the first n of them
// for n bars: the mobile network's (telBars), and Wi-Fi's highest lit.
var barGlyphs = []string{"▂", "▄", "▆", "█"}

func barsText(n int) string {
	return strings.Join(barGlyphs[:min(max(n, 0), 4)], "")
}

// wifiRowBars is a network row's signal where the renderer draws no fan:
// one block as high as its bars, the lowest for none.
func wifiRowBars(w *ui.WifiIcon) string {
	return []string{"▁", "▂", "▄", "▆", "█"}[min(max(w.Bars, 0), 4)]
}

// wifiSpoken is what the screen reader says of a network row's icon.
func wifiSpoken(w *ui.WifiIcon) string {
	s := tr.T("signal %d of 4", min(max(w.Bars, 0), 4))
	if w.Secured {
		s = joinSpoken(s, tr.T("secured"))
	}
	return s
}
