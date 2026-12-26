package shell

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/netfw"
	"github.com/kario-os/kario/rtnl"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// Per-app traffic and "Wi-Fi only" (Settings › Data usage, Settings › App
// permissions › Network), and the same rule for an app whose mobile data
// is blocked (background data, its own limit; netpolicy.go). The kernel
// counters are harvested (read and zeroed) into the days data usage keeps
// (datausage.go), so a shell restart loses nothing and a reboot loses at
// most what came after the last harvest.

type traffic struct {
	fw *netfw.Firewall
	// appsOff: the kernel refused the per-app counters (startTraffic's
	// probe), so the per-app rules are never asked for; the table's other
	// chains (the cable's link, mobile data's cut, the hotspot, the VPN's)
	// use no counter and hold.
	appsOff bool
	// nets: the apps' network namespaces by uid, true once this Shell made
	// (or made again) it; nil with PHONE_APP_NETNS off (appnet.go).
	// linked: the uids whose namespaces the firewall last took
	// (ApplyNetNS): only those start in theirs.
	nets   map[uint32]bool
	linked []uint32
	// serviceUp: the service address is on its link, guarded
	// (applyAppNets).
	serviceUp bool
	// fwd owns the kernel's forwarding switches, the hotspot's and the
	// apps' namespaces' (hotspot.go has it too).
	fwd *netfw.Forwarding
}

// newForwarding is the owner of the forwarding switches the firewall
// starts with, guarding through a connection of its own.
var newForwarding = func() *netfw.Forwarding {
	fw, err := netfw.Open()
	if err != nil {
		fw = nil
	}
	return netfw.NewForwarding(fw, netfw.SysNet)
}

func (c *Core) setupTraffic() {
	c.dataLedger()
	if !c.Sandboxed() {
		return
	}
	fw, err := netfw.Open()
	if err != nil {
		c.noTraffic(err)
		return
	}
	c.startTraffic(fw)
}

// startTraffic puts the firewall to use as far as the kernel takes it:
// the probe asks once, at start, for what the per-app rules need beyond
// nf_tables. Without nf_tables there is no firewall (noTraffic); without
// its counters, no per-app part (noAppRules).
func (c *Core) startTraffic(fw *netfw.Firewall) {
	probe := fw.Probe()
	if probe != nil && !errors.Is(probe, netfw.ErrNoCounters) {
		c.noTraffic(probe)
		return
	}
	c.traffic = &traffic{fw: fw, appsOff: probe != nil, fwd: newForwarding()}
	if probe != nil {
		c.noAppRules(probe)
	}
	c.traffic.nets = c.findAppNets()
	c.harvestTraffic()
	if err := c.applyNetPolicy(); err != nil {
		c.traffic = nil
		c.noTraffic(err)
		return
	}
	if probe == nil {
		c.log.Printf("traffic: per-app counters, Wi-Fi only and the apps' mobile data blocks in nftables table inet %s", netfw.Table)
	}
}

// appRulesGone is what a phone without the firewall's per-app part goes
// without; trafficOff, one without the firewall.
const (
	appRulesGone = "data usage by network only; Wi-Fi only, background data and the apps' own limits are not enforced on their connections"
	trafficOff   = appRulesGone + ", and the VPN's kill switch (block connections without VPN) cannot hold"
)

// noTraffic says so in the log and among the protections the kernel
// report (the dump, the compatibility report) has missing.
func (c *Core) noTraffic(err error) {
	c.log.Printf("traffic: off (%v); %s", err, trafficOff)
	c.missTraffic(fmt.Sprintf("no per-app firewall (%v): %s", err, trafficOff))
}

// noAppRules says the same of the per-app part alone.
func (c *Core) noAppRules(err error) {
	c.log.Printf("traffic: off for the apps (%v); %s; the cable's link, mobile data's cut, the hotspot and the VPN's kill switch use no counter and hold", err, appRulesGone)
	c.missTraffic(fmt.Sprintf("no per-app counters (%v): %s", err, appRulesGone))
}

func (c *Core) missTraffic(why string) {
	if c.kernel.Missing == nil {
		c.kernel.Missing = map[string]string{}
	}
	c.kernel.Missing["traffic"] = why
}

// perAppFirewall: the firewall counts the apps and holds their rules.
func (c *Core) perAppFirewall() bool { return c.traffic != nil && !c.traffic.appsOff }

func (c *Core) appUIDs() map[string]uint32 {
	uids := map[string]uint32{}
	if _, err := statefile.ReadJSON(filepath.Join(c.cfg.StateDir, "shell", "uids.json"), &uids); err != nil || uids == nil {
		return map[string]uint32{}
	}
	return uids
}

// netState is the network permission: granted, wifi (Wi-Fi only) or denied.
func (c *Core) netState(id string) string {
	return firstNonEmpty(c.broker.perms[id][ui.PermNet], "granted")
}

func (c *Core) applyNetPolicy() error {
	_, err := c.applyNets()
	return err
}

// applyNets is applyNetPolicy, with why the firewall left the apps'
// network namespaces apart (applyAppNets), which the rest goes on without.
func (c *Core) applyNets() (apart, err error) {
	if c.traffic == nil {
		return nil, nil
	}
	if err := c.applyAppRules(); err != nil {
		return nil, err
	}
	apart = c.applyAppNets()
	return apart, c.applyVPNRules()
}

// applyAppRules replaces the per-app rules alone; the VPN's chains stay.
func (c *Core) applyAppRules() error {
	if !c.perAppFirewall() {
		return nil
	}
	return c.traffic.fw.Apply(c.netPolicies(), c.vpnTunnels()...)
}

// netPolicies are the firewall's rules for the apps' uids, by uid.
func (c *Core) netPolicies() []netfw.Policy {
	var ps []netfw.Policy
	for id, uid := range c.appUIDs() {
		// A host app's web views ("<app>/web") follow its network setting
		// and its blocks, and count with it.
		a := c.appByID(strings.TrimSuffix(id, "/web"))
		if a == nil {
			continue
		}
		ps = append(ps, netfw.Policy{UID: uid, WifiOnly: c.mobileBlock(a) != "", NetNS: c.hasAppNet(uid)})
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].UID < ps[j].UID })
	return ps
}

// harvestApps reads and zeroes the per-app counters: what each app (its web
// views with it) used since the last harvest; nil without the firewall's
// per-app part.
func (c *Core) harvestApps() map[string]netfw.Usage {
	if !c.perAppFirewall() {
		return nil
	}
	got, err := c.traffic.fw.Harvest()
	if err != nil {
		c.log.Printf("traffic: %v", err)
		return nil
	}
	byUID := map[uint32]string{}
	for id, uid := range c.appUIDs() {
		byUID[uid] = id
	}
	out := map[string]netfw.Usage{}
	for uid, u := range got {
		id, ok := byUID[uid]
		if !ok || u.Total() == 0 {
			continue
		}
		id = strings.TrimSuffix(id, "/web")
		sum := out[id]
		sum.Add(u)
		out[id] = sum
	}
	return out
}

// harvestTraffic counts what the counters hold now and writes it down
// (before an app is removed, at shutdown), once setupTraffic read the days.
func (c *Core) harvestTraffic() {
	if !c.radios.data.loaded {
		return
	}
	c.countData()
	c.saveData(true)
}

// probeDst is where sendAs sends: TEST-NET-1's discard port (RFC 5737).
const probeDst = "192.0.2.1:9"

// probeRoute is the interface the kernel sends sendAs's packets over.
var probeRoute = func() (string, error) {
	return rtnl.RouteDev(netip.MustParseAddrPort(probeDst).Addr(), 0)
}

// mobileRouteOff says why sendAs's packets cannot show a mobile data block,
// "" when they can: the firewall holds the blocks on the links that count
// as mobile, and the packets leave by Wi-Fi (or a tunnel riding it), or
// have no route at all. Without its per-app part sendAs is not used.
func (c *Core) mobileRouteOff() string {
	if !c.perAppFirewall() {
		return ""
	}
	dev, err := probeRoute()
	if err != nil {
		return fmt.Sprintf("no route for the packets to %s: %v", probeDst, err)
	}
	wifi := strings.HasPrefix(dev, netfw.WifiPrefix)
	for _, t := range c.vpnTunnels() {
		wifi = wifi || t.Name == dev && t.Wifi
	}
	if wifi {
		return fmt.Sprintf("the packets to %s leave by %s, which counts as Wi-Fi", probeDst, dev)
	}
	return ""
}

// sendAs sends three 100-byte datagrams to TEST-NET-1 (RFC 5737) the way
// the app would: a socket is stamped with the creating thread's fsuid,
// which is what the firewall matches. Selftest only.
func (c *Core) sendAs(id string) error {
	uid, err := c.appUID(id)
	if err != nil {
		return err
	}
	if err := c.applyNetPolicy(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		// The thread is not unlocked if fsuid cannot be put back: it then
		// ends with this goroutine instead of running other code.
		runtime.LockOSThread()
		prev, _ := unix.SetfsuidRetUid(int(uid))
		conn, err := net.Dial("udp4", probeDst)
		if back, _ := unix.SetfsuidRetUid(prev); back != int(uid) {
			done <- os.ErrPermission
			return
		}
		runtime.UnlockOSThread()
		if err == nil {
			defer conn.Close()
			for i := 0; i < 3 && err == nil; i++ {
				_, err = conn.Write(make([]byte, 100))
			}
		}
		done <- err
	}()
	return <-done
}
