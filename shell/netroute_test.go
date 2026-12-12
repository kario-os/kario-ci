package shell

import (
	"encoding/binary"
	"errors"
	"net"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"golang.org/x/sys/unix"
)

// rtAttr is a route attribute, padded to 4 bytes.
func rtAttr(kind uint16, v []byte) []byte {
	b := binary.NativeEndian.AppendUint16(nil, uint16(4+len(v)))
	b = binary.NativeEndian.AppendUint16(b, kind)
	b = append(b, v...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

func u32(v uint32) []byte { return binary.NativeEndian.AppendUint32(nil, v) }

// settleLooks runs what the Shell's looks off the loop post, until none
// is out.
func settleLooks(c *Core) {
	for quiet := 0; quiet < 3; {
		time.Sleep(10 * time.Millisecond)
		if len(c.ev) == 0 {
			quiet++
			continue
		}
		quiet = 0
		for len(c.ev) > 0 {
			(<-c.ev)()
		}
	}
}

// rtNexthop is one next hop of a multipath route.
func rtNexthop(flags byte, index uint32, attrs ...[]byte) []byte {
	b := append([]byte{0, 0, flags, 0}, u32(index)...)
	for _, a := range attrs {
		b = append(b, a...)
	}
	binary.NativeEndian.PutUint16(b, uint16(len(b)))
	return b
}

// rtRoute is an RTM_NEWROUTE message: a route to a prefix of dstLen bits,
// of kind, with flags and attributes.
func rtRoute(dstLen, kind byte, flags uint32, attrs ...[]byte) syscall.NetlinkMessage {
	data := make([]byte, syscall.SizeofRtMsg)
	data[0], data[1], data[4], data[7] = syscall.AF_INET, dstLen, syscall.RT_TABLE_MAIN, kind
	binary.NativeEndian.PutUint32(data[8:], flags)
	for _, a := range attrs {
		data = append(data, a...)
	}
	return syscall.NetlinkMessage{Header: syscall.NlMsghdr{Type: syscall.RTM_NEWROUTE, Len: uint32(syscall.NLMSG_HDRLEN + len(data))}, Data: data}
}

// The default routes that count are unicast ones to any address whose
// next hop is alive and has carrier, by any link but loopback, every table
// alike; one whose link is not known or not said counts as a link.
func TestDefaultRouteLinks(t *testing.T) {
	links := map[int]net.Interface{1: {Index: 1, Name: "lo", Flags: net.FlagUp | net.FlagLoopback}, 2: {Index: 2, Name: "wlan0", Flags: net.FlagUp},
		3: {Index: 3, Name: "usb0", Flags: net.FlagUp}, 4: {Index: 4, Name: "rmnet_data0", Flags: net.FlagUp}}
	oif := func(i uint32) []byte { return rtAttr(syscall.RTA_OIF, u32(i)) }
	gw := rtAttr(syscall.RTA_GATEWAY, []byte{10, 0, 0, 1})
	vpnTable := rtRoute(0, syscall.RTN_UNICAST, 0, rtAttr(unix.RTA_TABLE, u32(51820)), oif(3))
	vpnTable.Data[4] = unix.RT_TABLE_COMPAT
	msgs := []syscall.NetlinkMessage{
		rtRoute(0, syscall.RTN_UNICAST, 0, gw, oif(2)),
		rtRoute(8, syscall.RTN_UNICAST, 0, oif(3)),
		rtRoute(0, syscall.RTN_UNREACHABLE, 0),
		rtRoute(0, syscall.RTN_UNICAST, 0, oif(1)),
		rtRoute(0, syscall.RTN_UNICAST, unix.RTNH_F_LINKDOWN, oif(3)),
		rtRoute(0, syscall.RTN_UNICAST, unix.RTNH_F_DEAD, oif(3)),
		rtRoute(0, syscall.RTN_UNICAST, 0, rtAttr(unix.RTA_MULTIPATH, append(rtNexthop(unix.RTNH_F_DEAD, 2), rtNexthop(0, 4, gw)...))),
		rtRoute(0, syscall.RTN_UNICAST, 0, rtAttr(30, u32(7))), // RTA_NH_ID: a nexthop object's
		rtRoute(0, syscall.RTN_UNICAST, 0, oif(9)),
		vpnTable,
		{Header: syscall.NlMsghdr{Type: syscall.RTM_NEWLINK}, Data: make([]byte, 32)},
		{Header: syscall.NlMsghdr{Type: syscall.NLMSG_DONE}},
	}
	want := []string{"wlan0", "rmnet_data0", "", "", "usb0"}
	if got := defaultRouteLinks(msgs, links); !slices.Equal(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
}

// This machine's routes read: never loopback's.
func TestKernelDefaultRoutes(t *testing.T) {
	links, err := kernelDefaultRoutes()
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(links, "lo") {
		t.Fatalf("loopback counted: %q", links)
	}
	t.Logf("default routes by %q", links)
}

// On a phone, offline for no network holds only while the kernel has no
// usable default route but by loopback: one over USB networking keeps the
// apps online; one over the modem's link with telephonyd not yet saying
// connected keeps them online but those whose mobile data is blocked.
// Blocked mobile data is offline only while every default route is the
// modem's (one over wlan0 the radio has not reported keeps the app
// online). Routes that cannot be read count as a way out. The apps hear
// when the routes alone change.
func TestNetOfflineRoutes(t *testing.T) {
	c, store, browser := netCore(t, "2026-11-20")
	c.cfg.SKU = SKU{ID: "test-phone", Modem: "modemmanager"}
	c.tel = &telStatus{DataState: "connecting", DataIfaces: []string{"rmnet_data0"}}
	// The routes are read off the loop, also by looks the test does not
	// wait for (setApp's netPolicyCheck), while it changes them.
	var mu sync.Mutex
	var routes []string
	var routesErr error
	c.radios.netApps.readRoutes = func() ([]string, error) {
		mu.Lock()
		defer mu.Unlock()
		return routes, routesErr
	}
	setRoutes := func(links []string, err error) {
		mu.Lock()
		routes, routesErr = links, err
		mu.Unlock()
	}
	setApp(t, c, ui.SettingAppBackgroundData, "com.phone.store", 0)
	state := func(a *App) ui.NetState {
		t.Helper()
		var st *ui.NetState
		c.netStateCap(a, func(v any, err error) {
			s := v.(ui.NetState)
			st = &s
		})
		pumpUntil(t, c, func() bool { return st != nil })
		return *st
	}
	check := func(what string, wantStore, wantBrowser bool) {
		t.Helper()
		if st, br := state(store), state(browser); st.Offline != wantStore || br.Offline != wantBrowser {
			t.Errorf("%s: the store (blocked) offline %v, the browser %v; want %v, %v (%+v %+v)", what, st.Offline, br.Offline, wantStore, wantBrowser, st, br)
		}
	}

	check("no default route", true, true)
	setRoutes([]string{"usb0"}, nil)
	check("a default route by USB networking", false, false)
	setRoutes([]string{"rmnet_data0"}, nil)
	check("by the modem's link, telephonyd not saying connected", true, false)
	setRoutes([]string{"rmnet_data0", "usb0"}, nil)
	check("by the modem's and USB networking", false, false)
	setRoutes([]string{""}, nil)
	check("by a link not told", false, false)

	c.tel = &telStatus{DataState: "connected", DataIfaces: []string{"rmnet_data0"}}
	setRoutes([]string{"rmnet_data0"}, nil)
	check("on mobile data, by the modem's link", true, false)
	setRoutes([]string{"wlan0"}, nil)
	check("on mobile data, by Wi-Fi the radio has not reported", false, false)
	setRoutes(nil, nil)
	check("on mobile data, no default route", true, false)
	setRoutes([]string{"rmnet_data0"}, errors.New("netlink broke"))
	check("on mobile data, the routes not read", false, false)
	c.tel = &telStatus{DataState: "off", DataIfaces: []string{"rmnet_data0"}}
	check("none, the routes not read", false, false)

	// The apps are told when only the routes change.
	setRoutes(nil, nil)
	netEvents(store)
	told := func(what string, want bool) {
		t.Helper()
		c.pushNetCheck(false)
		settleLooks(c)
		if br := netEvents(browser); len(br) != 1 || br[0].Offline != want || br[0].Moved {
			t.Errorf("%s: the browser told %+v, want offline %v", what, br, want)
		}
	}
	told("no default route", true)
	setRoutes([]string{"usb0"}, nil)
	told("USB networking came", false)
	setRoutes(nil, nil)
	told("USB networking went", true)
}
