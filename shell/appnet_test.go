package shell

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/netfw"
	"github.com/kario-os/kario/netfw/netfwtest"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// fakeNets stands in for package appnet: the namespaces there are, and
// what the Shell asked of it.
type fakeNets struct {
	there map[uint32]bool
	asked []string
	fail  error
	// serviceFail fails serviceOn; onService runs as it is asked.
	serviceFail error
	onService   func()
}

func (f *fakeNets) networkdOff() error {
	f.asked = append(f.asked, "networkd off")
	return nil
}

func (f *fakeNets) serviceOn() error {
	f.asked = append(f.asked, "service on")
	if f.onService != nil {
		f.onService()
	}
	return f.serviceFail
}

func (f *fakeNets) Make(uid uint32) error {
	f.asked = append(f.asked, fmt.Sprint("make ", uid))
	if f.fail != nil {
		return f.fail
	}
	f.there[uid] = true
	return nil
}

func (f *fakeNets) Remove(uid uint32) error {
	f.asked = append(f.asked, fmt.Sprint("remove ", uid))
	delete(f.there, uid)
	return nil
}

func (f *fakeNets) List() ([]uint32, error) {
	f.asked = append(f.asked, "list")
	return slices.Sorted(maps.Keys(f.there)), nil
}

// withNets has the Shell keep its namespaces with a stand-in, the switch
// on or off; there are the namespaces a Shell before made.
func withNets(t *testing.T, on bool, there ...uint32) *fakeNets {
	t.Helper()
	f := &fakeNets{there: map[uint32]bool{}}
	for _, uid := range there {
		f.there[uid] = true
	}
	old := appNetKeeper
	appNetKeeper = f
	t.Cleanup(func() { appNetKeeper = old })
	v := ""
	if on {
		v = "1"
	}
	t.Setenv(appNetEnv, v)
	return f
}

// sysNetDir holds the tests' forwarding switches (TestMain has every
// firewall's owner of them there): never the machine's.
var sysNetDir string

// forwardingOver is an owner of forwarding switches of its own under
// sysNetDir (a Wi-Fi link's among them), guarding through k.
func forwardingOver(k *netfwtest.Kernel) *netfw.Forwarding {
	dir, err := os.MkdirTemp(sysNetDir, "sysnet-")
	if err != nil {
		panic(err)
	}
	for _, p := range []string{"ipv4/conf/default", "ipv4/conf/wlan0", "ipv6/conf/all", "ipv6/conf/wlan0"} {
		_ = os.MkdirAll(filepath.Join(dir, p), 0o755)
		_ = os.WriteFile(filepath.Join(dir, p, "forwarding"), []byte("0\n"), 0o644)
	}
	return netfw.NewForwarding(netfw.New(k.Conn()), dir)
}

// forwards: IPv4 on the Wi-Fi link and links made later, IPv6, and the
// apps' claim, all as want.
func forwards(f *netfw.Forwarding, want bool) bool {
	v := map[bool]string{false: "0", true: "1"}[want]
	return f.IPv4("default") == v && f.IPv4("wlan0") == v && f.IPv6() == v && f.Claimed("wlan0") == want
}

// netnsRules counts, in the last transaction that had them, the
// masquerades of the namespaces' NAT chain (-1: no transaction had the
// chain) and the rules that hold apps by their veths in the per-app
// forward chain.
func netnsRules(k *netfwtest.Kernel) (masq, veth int) {
	masq = -1
	for _, b := range k.Batches() {
		has := func(chain string) bool {
			return slices.ContainsFunc(b.Msgs, func(m netfwtest.Msg) bool { return m.Type == unix.NFT_MSG_NEWCHAIN && m.Chain == chain })
		}
		rules := func(chain string) (out []netfwtest.Msg) {
			for _, m := range b.Msgs {
				if m.Type == unix.NFT_MSG_NEWRULE && m.Chain == chain {
					out = append(out, m)
				}
			}
			return out
		}
		if has(netfw.NetNSNATChain) {
			masq = 0
			for _, m := range rules(netfw.NetNSNATChain) {
				if slices.Contains(m.Exprs, "masq") {
					masq++
				}
			}
		}
		if has("fwd") {
			veth = len(rules("fwd"))
		}
	}
	return masq, veth
}

// serviceGuard counts the rules of the service address's chain in the
// last transaction that had it (the phone's own, one per namespace, the
// drop); -1: no transaction had it.
func serviceGuard(k *netfwtest.Kernel) int {
	rules := -1
	for _, b := range k.Batches() {
		if !slices.ContainsFunc(b.Msgs, func(m netfwtest.Msg) bool {
			return m.Type == unix.NFT_MSG_NEWCHAIN && m.Chain == netfw.ServiceChain
		}) {
			continue
		}
		rules = 0
		for _, m := range b.Msgs {
			if m.Type == unix.NFT_MSG_NEWRULE && m.Chain == netfw.ServiceChain {
				rules++
			}
		}
	}
	return rules
}

// vpnFor gives the VPN a tunnel up, always on with the kill switch, that
// leaves the chosen apps out, so that it names the namespaces.
func vpnFor(c *Core) {
	c.vpn.st = vpnStore{Profiles: []*vpnProfile{{ID: "p"}}, Active: "p", AlwaysOn: "p", KillSwitch: true, Apps: ui.VPNAppsExcept}
}

// The switch off, as on every phone: the Shell makes, finds and removes no
// namespace, not even one a Shell before made, puts up no service address
// and names no resolver of the app's own, and the firewall gets none of
// the namespaces' rules (no chain of ApplyNetNS or ApplyService, no app
// held by its veth, no namespace in the kill switch or per-app routing),
// nor does the phone forward for them: what it got before there were
// namespaces.
func TestAppNetsOff(t *testing.T) {
	f := withNets(t, false, 10001)
	k := &netfwtest.Kernel{}
	c, _ := probedCore(t, k)
	store, _ := c.appUID("com.phone.store")
	browser, _ := c.appUID("com.phone.browser")
	for _, uid := range []uint32{store, browser} {
		if ns, err := c.startNet(uid, true); ns != "" || err != nil || netnsDNS(ns) != "" {
			t.Fatalf("uid %d starts in %q, resolver %q: %v", uid, ns, netnsDNS(ns), err)
		}
	}
	c.appNetForget("com.phone.store")
	if len(f.asked) != 0 || c.netnsUIDs() != nil {
		t.Errorf("the Shell asked %v and has the namespaces %v", f.asked, c.netnsUIDs())
	}
	for _, b := range k.Batches() {
		for _, m := range b.Msgs {
			if m.Chain == netfw.NetNSChain || m.Chain == netfw.NetNSNATChain || m.Chain == netfw.ServiceChain {
				t.Fatalf("the firewall got %+v", m)
			}
		}
	}
	if _, veth := netnsRules(k); veth != 0 {
		t.Errorf("%d rules hold apps by their veths", veth)
	}
	if !forwards(c.traffic.fwd, false) {
		t.Error("the phone forwards for the apps")
	}
	vpnFor(c)
	if l := c.vpnLock(); l.NetNS != nil {
		t.Errorf("the kill switch: %+v", l)
	}
	if a, ok := c.vpnAppsRule(); !ok || a.NetNS != nil {
		t.Errorf("per-app routing: %+v %v", a, ok)
	}
}

// The switch on: at the firewall's start the Shell keeps networkd off the
// veths and the service address's link, finds the namespace a Shell
// before made (the browser's), and once the firewall guards the service
// address for it puts the address up. An app's start makes its namespace
// once per Shell, the browser's too (made again, what is missing of it
// put back), and its web view's; the firewall joins them (a masquerade
// each), holds each app by its veth, lets each reach the service address
// and names them to the kill switch and per-app routing, the phone
// forwards for them, and each starts in its own, with the service
// address its resolver. The address goes up once. Forgetting the store
// removes its namespace and its web view's. One that cannot be made is
// left out, and its app does not start.
func TestAppNets(t *testing.T) {
	f := withNets(t, true, 10001)
	k := &netfwtest.Kernel{}
	guarded := -1
	f.onService = func() { guarded = serviceGuard(k) }
	c, logged := probedCore(t, k)
	store, _ := c.appUID("com.phone.store")
	browser, _ := c.appUID("com.phone.browser")
	web, _ := c.appUID("com.phone.store/web")
	if got := strings.Join(f.asked, ", "); got != "networkd off, list, service on" || browser != 10001 {
		t.Fatalf("at start the Shell asked %q (the browser's uid %d)", got, browser)
	}
	if guarded != 1+1+1 {
		t.Errorf("the service address put up with %d rules guarding it, want the phone's, the browser's and the drop", guarded)
	}
	if masq, _ := netnsRules(k); !slices.Equal(c.netnsUIDs(), []uint32{browser}) || masq != 1 {
		t.Errorf("at start: namespaces %v, %d masquerades", c.netnsUIDs(), masq)
	}
	f.asked = nil
	start := func(uid uint32) {
		t.Helper()
		if ns, err := c.startNet(uid, true); ns != fmt.Sprint("/run/phone/netns/", uid) || err != nil || netnsDNS(ns) != svc.ServiceAddr {
			t.Fatalf("uid %d starts in %q, resolver %q: %v", uid, ns, netnsDNS(ns), err)
		}
	}
	for _, uid := range []uint32{store, store, browser, browser, web} {
		start(uid)
	}
	want := fmt.Sprintf("make %d, make %d, make %d", store, browser, web)
	if got := strings.Join(f.asked, ", "); got != want {
		t.Errorf("the starts asked %q, want %q", got, want)
	}
	all := []uint32{store, browser, web}
	// Each app held by its veth both ways, on Wi-Fi and elsewhere.
	if masq, veth := netnsRules(k); !slices.Equal(c.netnsUIDs(), all) || masq != 3 || veth != 4*3 {
		t.Errorf("started: namespaces %v, %d masquerades, %d rules by the veths", c.netnsUIDs(), masq, veth)
	}
	if n := serviceGuard(k); n != 1+3+1 {
		t.Errorf("started: %d rules guard the service address, want the phone's, the 3 namespaces' and the drop", n)
	}
	if fwd := c.traffic.fwd; !forwards(fwd, true) {
		t.Errorf("started: forwarding on links made later %q, Wi-Fi %q, IPv6 %q", fwd.IPv4("default"), fwd.IPv4("wlan0"), fwd.IPv6())
	}
	vpnFor(c)
	if l := c.vpnLock(); !slices.Equal(l.NetNS, all) {
		t.Errorf("the kill switch's namespaces: %v", l.NetNS)
	}
	if a, ok := c.vpnAppsRule(); !ok || !slices.Equal(a.NetNS, all) {
		t.Errorf("per-app routing's namespaces: %v %v", a.NetNS, ok)
	}

	f.asked = nil
	c.appNetForget("com.phone.store")
	slices.Sort(f.asked)
	if want := []string{fmt.Sprint("remove ", store), fmt.Sprint("remove ", web)}; !slices.Equal(f.asked, want) {
		t.Errorf("forgetting the store asked %v, want %v", f.asked, want)
	}
	if masq, _ := netnsRules(k); !slices.Equal(c.netnsUIDs(), []uint32{browser}) || masq != 1 {
		t.Errorf("the store forgotten: namespaces %v, %d masquerades", c.netnsUIDs(), masq)
	}

	f.fail = errors.New("no veth")
	if ns, err := c.startNet(10003, true); ns != "" || err == nil || !strings.Contains(err.Error(), "no veth") || slices.Contains(c.netnsUIDs(), 10003) {
		t.Errorf("a namespace not made: starts in %q (%v), namespaces %v\n%s", ns, err, c.netnsUIDs(), logged.String())
	}
}

// The switch on, a process that may use the network never starts in the
// Shell's namespace: where the firewall refuses the namespaces' rules (a
// kernel without NAT: no masquerade) a new namespace is made but not
// joined to the phone's links, and its app does not start, saying why in
// the log and to the user; one the firewall took before still starts.
// Without the firewall at all no app that may use the network starts, nor
// where the firewall refuses the forwarding guard, and then nothing
// forwards. A process without the network starts in its empty namespace
// as before.
func TestAppNetStartRefused(t *testing.T) {
	withNets(t, true)
	k := &netfwtest.Kernel{}
	c, logged := probedCore(t, k)
	store, _ := c.appUID("com.phone.store")
	browser, _ := c.appUID("com.phone.browser")
	if ns, err := c.startNet(store, true); ns == "" || err != nil {
		t.Fatalf("the store starts in %q: %v", ns, err)
	}
	k.Lacks = []string{"masq"}
	const apart = "its network namespace is not joined to the phone's links: "
	ns, err := c.startNet(browser, true)
	if ns != "" || err == nil || !strings.HasPrefix(err.Error(), apart) {
		t.Fatalf("without NAT the browser starts in %q: %v", ns, err)
	}
	if !slices.Contains(c.netnsUIDs(), browser) || slices.Contains(c.traffic.linked, browser) {
		t.Errorf("without NAT: namespaces %v, joined %v", c.netnsUIDs(), c.traffic.linked)
	}
	if why := strings.TrimPrefix(err.Error(), apart); !strings.Contains(logged.String(), "app network namespaces: "+why) {
		t.Errorf("the refusal (%s) is not logged:\n%s", why, logged.String())
	}
	if ns, err := c.startNet(store, true); ns == "" || err != nil {
		t.Errorf("without NAT the store, taken before, starts in %q: %v", ns, err)
	}
	if ns, err := c.startNet(browser, false); ns != "" || err != nil {
		t.Errorf("without the network the browser starts in %q: %v", ns, err)
	}

	bare, _, _ := netCore(t, "2026-11-20")
	if ns, err := bare.startNet(store, true); ns != "" || err == nil {
		t.Errorf("without the firewall the store starts in %q: %v", ns, err)
	}
	if ns, err := bare.startNet(store, false); ns != "" || err != nil {
		t.Errorf("without the firewall and the network the store starts in %q: %v", ns, err)
	}

	withNets(t, true)
	old := newForwarding
	newForwarding = func() *netfw.Forwarding { return forwardingOver(&netfwtest.Kernel{Refuse: unix.EPERM}) }
	unguarded, _ := probedCore(t, &netfwtest.Kernel{})
	newForwarding = old
	store, _ = unguarded.appUID("com.phone.store")
	if ns, err := unguarded.startNet(store, true); ns != "" || err == nil || !strings.Contains(err.Error(), "forwarding") {
		t.Errorf("without the forwarding guard the store starts in %q: %v", ns, err)
	}
	if !forwards(unguarded.traffic.fwd, false) {
		t.Error("without the forwarding guard the phone forwards")
	}
}

// The switch on, an app that may use the network does not start in its
// namespace while the service address cannot go up (its resolver would
// answer nowhere, and what it asks of the phone's services would leave
// for whatever network has the address), saying why in the log; each
// start tries again, and once the address is up the app starts and it is
// not tried again.
func TestAppNetServiceDown(t *testing.T) {
	f := withNets(t, true)
	f.serviceFail = errors.New("no dummy link")
	c, logged := probedCore(t, &netfwtest.Kernel{})
	store, _ := c.appUID("com.phone.store")
	ns, err := c.startNet(store, true)
	if ns != "" || err == nil || !strings.Contains(err.Error(), "no dummy link") {
		t.Fatalf("without the service address the store starts in %q: %v", ns, err)
	}
	if !strings.Contains(logged.String(), "app network namespaces: the service address "+svc.ServiceAddr+": no dummy link") {
		t.Errorf("the refusal is not logged:\n%s", logged.String())
	}
	if strings.Count(strings.Join(f.asked, ", "), "service on") != 2 {
		t.Errorf("asked %v, want the service address tried at the firewall's start and at the store's", f.asked)
	}
	f.serviceFail = nil
	if ns, err := c.startNet(store, true); ns == "" || err != nil {
		t.Fatalf("the service address up, the store starts in %q: %v", ns, err)
	}
	f.asked = nil
	if _, err := c.startNet(store, true); err != nil || slices.Contains(f.asked, "service on") {
		t.Errorf("started again: asked %v, %v", f.asked, err)
	}
}

// networkd keeps off the phone's ends of the pairs and the service
// address's link, and off no other: not the VPN's tunnel, Wi-Fi, the
// wired link, the cable's.
func TestAppNetNetworkdNames(t *testing.T) {
	match := func(name string) bool {
		for _, g := range strings.Fields(appNetNetworkdNames) {
			if ok, _ := path.Match(g, name); ok {
				return true
			}
		}
		return false
	}
	for _, name := range []string{netfw.Veth(10000), netfw.Veth(75535), svc.ServiceLink} {
		if !match(name) {
			t.Errorf("networkd manages %s", name)
		}
	}
	for _, name := range []string{"kario-vpn", "wlan0", "eth0", "dbg0", "usb0", "ka"} {
		if match(name) {
			t.Errorf("networkd keeps off %s", name)
		}
	}
	if conf := unmanagedConf("Name", appNetNetworkdNames); !strings.Contains(conf, "\nName=ka[0-9]* "+svc.ServiceLink+"\n") {
		t.Errorf("the file:\n%s", conf)
	}
}

// An uninstall removes the app's namespace as it forgets the rest of it;
// the last one gone, the phone lets go of forwarding.
func TestUninstallRemovesTheAppNet(t *testing.T) {
	ph := newCutPhone(t)
	ph.install(ph.pkg("1.0"), 0)
	f := withNets(t, true)
	c, _ := ph.start(false)
	c.startTraffic(netfw.New((&netfwtest.Kernel{}).Conn()))
	uid, err := c.appUID(cutID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.startNet(uid, true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.netnsUIDs(), []uint32{uid}) || !forwards(c.traffic.fwd, true) {
		t.Fatalf("started: namespaces %v, forwarding IPv6 %q", c.netnsUIDs(), c.traffic.fwd.IPv6())
	}
	c.removeHere(c.appByID(cutID))
	if c.appByID(cutID) != nil || !slices.Contains(f.asked, fmt.Sprint("remove ", uid)) || len(c.netnsUIDs()) != 0 {
		t.Errorf("uninstalled: the Shell asked %v and has the namespaces %v", f.asked, c.netnsUIDs())
	}
	if !forwards(c.traffic.fwd, false) {
		t.Errorf("the last namespace gone, the phone still forwards: IPv6 %q", c.traffic.fwd.IPv6())
	}
}
