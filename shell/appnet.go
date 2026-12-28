package shell

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/kario-os/kario/appnet"
	"github.com/kario-os/kario/netfw"
	"github.com/kario-os/kario/svc"
)

// Each app's own network namespace (17-app-sandbox.md §4.1): with
// PHONE_APP_NETNS=1 in the Shell's environment, which no image sets, an
// app that may use the network gets its namespace at its first start
// after boot (its web view one of its own, under its own uid), kept in
// /run/phone/netns across the Shell's restarts and removed at uninstall
// (package appnet); the firewall joins the namespaces to the phone's
// links (netfw.ApplyNetNS) and holds them by their veths, the phone
// forwards what they send out of every link and the replies back
// (netfw.Forwarding, shared with the hotspot), and the app's process
// starts in its namespace (phone-sandbox joins it: the policy's netns).
// The phone's services for apps are at the service address there
// (svc.ServiceAddr), which the Shell puts on a link of its own once the
// firewall guards it (netfw.ApplyService): systemd-resolved answers on
// it, and the process's resolver configuration names it (the policy's
// dns); the stand-ins for app servers listen on it (svc.Listen) and the
// apps get their URLs with it (svc.AppURL, shellcmd's appEnv). With the
// switch on such a process never starts in the Shell's namespace:
// without its namespace joined to the phone's links (no firewall, no NAT
// in the kernel, no forwarding) or without the service address it does
// not start. With the switch off the Shell neither makes nor removes
// any, and the apps start in its namespace as before.
const appNetEnv = svc.AppNetEnv

// appNetsOn: the switch is on.
func appNetsOn() bool { return os.Getenv(appNetEnv) == "1" }

// netnsKeeper makes and keeps the namespaces: package appnet, a stand-in
// in tests.
type netnsKeeper interface {
	networkdOff() error
	serviceOn() error
	Make(uid uint32) error
	Remove(uid uint32) error
	List() ([]uint32, error)
}

var appNetKeeper netnsKeeper = appnetKeeper{}

type appnetKeeper struct{}

func (appnetKeeper) Make(uid uint32) error   { return appnet.Make(uid) }
func (appnetKeeper) Remove(uid uint32) error { return appnet.Remove(uid) }
func (appnetKeeper) List() ([]uint32, error) { return appnet.List() }

// appNetNetworkdFile keeps systemd-networkd off the phone's ends of the
// pairs and the service address's link (a runtime file, gone at the next
// boot): whatever .network matches any Ethernet-like link (the image's
// 80-wired.network) would run DHCP on them and drop their addresses as
// foreign.
const appNetNetworkdFile = "05-kario-appnet.network"

// appNetNetworkdNames are the links appNetNetworkdFile names.
const appNetNetworkdNames = appnet.VethGlob + " " + svc.ServiceLink

func (appnetKeeper) networkdOff() error {
	if err := os.MkdirAll(networkdDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(networkdDir, appNetNetworkdFile), []byte(unmanagedConf("Name", appNetNetworkdNames)), 0o644); err != nil {
		return err
	}
	if out, err := exec.Command("networkctl", "reload").CombinedOutput(); err != nil {
		return fmt.Errorf("networkctl reload: %v: %s", err, out)
	}
	return nil
}

// appNetResolved has systemd-resolved answer on the service address too
// (a runtime drop-in, gone at the next boot; resolved binds it whether or
// not the address is there yet).
var (
	appNetResolvedFile = "/run/systemd/resolved.conf.d/05-kario-appnet.conf"
	appNetResolved     = "[Resolve]\nDNSStubListenerExtra=" + svc.ServiceAddr + "\n"
)

// serviceOn puts the service address on its link and has resolved answer
// there, reloading it only when its drop-in changes (a Shell before this
// one's is kept).
func (appnetKeeper) serviceOn() error {
	if err := appnet.ServiceUp(); err != nil {
		return err
	}
	if old, err := os.ReadFile(appNetResolvedFile); err == nil && string(old) == appNetResolved {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(appNetResolvedFile), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(appNetResolvedFile, []byte(appNetResolved), 0o644); err != nil {
		return err
	}
	if out, err := exec.Command("systemctl", "try-reload-or-restart", "systemd-resolved.service").CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl try-reload-or-restart systemd-resolved: %v: %s", err, out)
	}
	return nil
}

// findAppNets, at the firewall's start with the switch on, keeps networkd
// off the veths and finds the namespaces a Shell before this one made
// (false: this one has not made them again yet); nil with the switch off.
func (c *Core) findAppNets() map[uint32]bool {
	if !appNetsOn() {
		return nil
	}
	if err := appNetKeeper.networkdOff(); err != nil {
		c.log.Printf("app network namespaces: %v", err)
	}
	uids, err := appNetKeeper.List()
	if err != nil {
		c.log.Printf("app network namespaces: %v", err)
	}
	nets := map[uint32]bool{}
	for _, uid := range uids {
		nets[uid] = false
	}
	c.log.Printf("app network namespaces: on (%s=1), %d from before; apps that may use the network start in theirs", appNetEnv, len(uids))
	return nets
}

// startNet brings the firewall up to date as a process of uid starts (an
// app's, a web view's) and gives the network namespace it joins: with the
// switch on and the network (net), its own, made and joined to the phone's
// links first; "" otherwise, the namespace it starts in. An error keeps
// the process from starting.
func (c *Core) startNet(uid uint32, net bool) (string, error) {
	own := net && appNetsOn()
	if own {
		if err := c.appNet(uid); err != nil {
			return "", fmt.Errorf("its network namespace: %w", err)
		}
	}
	apart, err := c.applyNets()
	if err != nil {
		c.log.Printf("traffic: %v", err)
	}
	if !own {
		return "", nil
	}
	if !slices.Contains(c.traffic.linked, uid) {
		return "", fmt.Errorf("its network namespace is not joined to the phone's links: %w", cmp.Or(apart, err))
	}
	return appnet.Path(uid), nil
}

// netnsDNS is the resolver of a process in the namespace ns (startNet's):
// the service address in its own, the system's ("") in the Shell's.
func netnsDNS(ns string) string {
	if ns == "" {
		return ""
	}
	return svc.ServiceAddr
}

// appNet makes uid's namespace, once per Shell: one found from before is
// made again, which puts back whatever of it is missing.
func (c *Core) appNet(uid uint32) error {
	if c.traffic == nil || c.traffic.nets == nil {
		return errors.New("no per-app firewall to join it to the phone's links")
	}
	if c.traffic.nets[uid] {
		return nil
	}
	if err := appNetKeeper.Make(uid); err != nil {
		return err
	}
	c.traffic.nets[uid] = true
	return nil
}

// appNetForget removes the namespaces of the app id and its web views (at
// uninstall).
func (c *Core) appNetForget(id string) {
	if c.traffic == nil || c.traffic.nets == nil {
		return
	}
	gone := false
	for key, uid := range c.appUIDs() {
		if key != id && key != id+"/web" {
			continue
		}
		if _, ok := c.traffic.nets[uid]; !ok {
			continue
		}
		if err := appNetKeeper.Remove(uid); err != nil {
			c.log.Printf("app network namespace of %s: %v", key, err)
		}
		delete(c.traffic.nets, uid)
		gone = true
	}
	if gone {
		c.applyAppNets()
	}
}

// applyAppNets guards the service address for the namespaces there are
// (the first time, with none, puts it on its link once guarded) and joins
// them to the phone's links. A kernel that refuses (no NAT) leaves them
// apart, those it took before as they were, and the rest of the firewall
// as it is: no app starts in one it has not taken. Nor while the service
// address is not up; the next start tries again.
func (c *Core) applyAppNets() error {
	if c.traffic == nil || c.traffic.nets == nil {
		return nil
	}
	uids := c.netnsUIDs()
	if err := c.traffic.fw.ApplyService(appnet.Service, uids); err != nil {
		err = fmt.Errorf("the guard of the service address %s: %w", appnet.Service, err)
		c.log.Printf("app network namespaces: %v", err)
		return err
	}
	if !c.traffic.serviceUp {
		if err := appNetKeeper.serviceOn(); err != nil {
			err = fmt.Errorf("the service address %s: %w", appnet.Service, err)
			c.log.Printf("app network namespaces: %v", err)
			return err
		}
		c.traffic.serviceUp = true
	}
	if err := c.traffic.fw.ApplyNetNS(uids); err != nil {
		c.log.Printf("app network namespaces: %v", err)
		return err
	}
	if err := c.forwardAppNets(uids); err != nil {
		err = fmt.Errorf("forwarding: %w", err)
		c.log.Printf("app network namespaces: %v", err)
		return err
	}
	c.traffic.linked = uids
	return nil
}

// appNetsClaim names the namespaces' claim on forwarding.
const appNetsClaim = "apps"

// forwardAppNets has the phone forward for the namespaces of uids: IPv4
// and IPv6 on every link, so that the replies come back through whichever
// link a connection left by (links made later too: mobile data's, the
// VPN's tunnel), and what starts a connection only through their veths
// (and the hotspot's access point). Without uids it lets go.
func (c *Core) forwardAppNets(uids []uint32) error {
	switch {
	case c.traffic.fwd == nil && len(uids) > 0:
		return errors.New("no owner of the forwarding switches")
	case c.traffic.fwd == nil:
		return nil
	case len(uids) == 0:
		return c.traffic.fwd.Release(appNetsClaim)
	}
	from := make([]string, len(uids))
	for i, uid := range uids {
		from[i] = netfw.Veth(uid)
	}
	_, err := c.traffic.fwd.Claim(appNetsClaim, netfw.Claim{From: from, All: true})
	return err
}

// netnsUIDs are the uids with a namespace, in order; none with the switch
// off.
func (c *Core) netnsUIDs() []uint32 {
	if c.traffic == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(c.traffic.nets))
}

// hasAppNet: uid has a namespace.
func (c *Core) hasAppNet(uid uint32) bool {
	if c.traffic == nil {
		return false
	}
	_, ok := c.traffic.nets[uid]
	return ok
}
