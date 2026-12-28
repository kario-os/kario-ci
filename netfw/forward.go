package netfw

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
)

// SysNet is where the kernel's network switches are.
const SysNet = "/proc/sys/net"

// Forwarding owns the kernel's forwarding switches for those on the phone
// that forward (17-app-sandbox.md §4.1): the personal hotspot, IPv4
// between its access point and its upstream; the apps' network namespaces
// (package appnet), between their veths and whichever link their
// connections leave by. Each names what it needs in a Claim, and the
// switches follow the claims there are: one letting go leaves on what
// another still needs (the hotspot going off does not cut the apps, nor
// the reverse). Nothing else on the phone forwards (no image turns it
// on), so a switch no claim needs goes off, whatever an earlier Shell
// left; a Forwarding never claimed touches nothing.
//
// IPv4 forwards what comes in through a link whose own switch is on
// (conf/<link>/forwarding; conf/default/forwarding is what links made
// later start with). IPv6 has one switch for all links (conf/all; one per
// link only from Linux 6.17), and a forwarding link's kernel takes no
// router advertisement with accept_ra 1 and drops the default routes it
// took from them: every link with 1 gets 2 first, which takes them
// anyway, and 1 back after. iwd (its ell) on Wi-Fi and systemd-networkd
// on mobile data and the cable take the advertisements themselves, the
// kernel's accept_ra 0, so forwarding changes nothing for them; 2 is for
// any other link. The apps' veths are left out: the phone takes no
// advertisement from an app (appnet sets theirs to 0).
type Forwarding struct {
	fw  *Firewall
	sys string

	mu     sync.Mutex
	claims map[string]Claim
	// ra: the links whose accept_ra went from 1 to 2; v6: IPv6 forwards;
	// guard: the guard's From as last applied, nil without the guard.
	ra    []string
	v6    bool
	guard []string
}

// Claim is what one of those forwarding needs: IPv4 on Links. All is
// IPv4 on every link but loopback, links made later too, and IPv6 on all
// of them; while a claim has All, the phone forwards only what comes in
// through the From of a claim or as a reply (the guard, ApplyForward).
type Claim struct {
	Links []string
	From  []string
	All   bool
}

// NewForwarding owns the switches under sys (SysNet), guarding through fw
// (a connection of its own: claims come from more than one goroutine); a
// nil fw takes no claim with All.
func NewForwarding(fw *Firewall, sys string) *Forwarding {
	return &Forwarding{fw: fw, sys: sys, claims: map[string]Claim{}}
}

// Claim sets who's claim and brings the switches to the claims there are.
// It gives what each of c.Links had before ("" when it cannot be read). An
// error leaves what it could not do, but a claim whose guard the firewall
// refused is not taken: who's claim before it stays.
func (f *Forwarding) Claim(who string, c Claim) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	was := map[string]string{}
	for _, l := range c.Links {
		was[l] = f.ipv4(l)
	}
	prev, had := f.claims[who]
	f.claims[who] = c
	err := f.apply()
	if errors.Is(err, errGuard) {
		delete(f.claims, who)
		if had {
			f.claims[who] = prev
		}
		err = errors.Join(err, f.apply())
	}
	return was, err
}

// errGuard: the guard could not be put in, and no switch was touched.
var errGuard = errors.New("the forwarding guard")

// Release drops who's claim.
func (f *Forwarding) Release(who string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.claims[who]; !ok {
		return nil
	}
	delete(f.claims, who)
	return f.apply()
}

// Claimed: a claim has IPv4 forwarding on link.
func (f *Forwarding) Claimed(link string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.claims {
		if c.All && link != "lo" || slices.Contains(c.Links, link) {
			return true
		}
	}
	return false
}

// IPv4 is link's IPv4 switch as the kernel has it: "1", "0", "" none.
func (f *Forwarding) IPv4(link string) string { return f.ipv4(link) }

// IPv6 is IPv6's switch as the kernel has it.
func (f *Forwarding) IPv6() string { return read(f.conf(6, "all", "forwarding")) }

func (f *Forwarding) ipv4(link string) string { return read(f.conf(4, link, "forwarding")) }

func (f *Forwarding) conf(family int, link, name string) string {
	return filepath.Join(f.sys, fmt.Sprintf("ipv%d", family), "conf", link, name)
}

func (f *Forwarding) apply() error {
	on, all := map[string]bool{}, false
	var from []string
	for _, c := range f.claims {
		for _, l := range c.Links {
			on[l] = true
		}
		from = append(from, c.From...)
		all = all || c.All
	}
	slices.Sort(from)
	from = slices.Compact(from)
	links, err := f.links()
	if err != nil {
		return err
	}
	var errs []error
	if all {
		if f.fw == nil {
			return fmt.Errorf("%w: no firewall", errGuard)
		}
		if f.guard == nil || !slices.Equal(from, f.guard) {
			if err := f.fw.ApplyForward(&Guard{From: from}); err != nil {
				return fmt.Errorf("%w: %w", errGuard, err)
			}
			f.guard = append([]string{}, from...)
		}
		for _, l := range links {
			on[l] = true
		}
		errs = append(errs, f.forward6(true))
	}
	for l := range on {
		if !slices.Contains(links, l) {
			links = append(links, l)
		}
	}
	slices.Sort(links)
	for _, l := range links {
		v := "0"
		if on[l] {
			v = "1"
		}
		if f.ipv4(l) == v {
			continue
		}
		if err := write(f.conf(4, l, "forwarding"), v); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	if !all {
		errs = append(errs, f.forward6(false))
		if f.fw != nil {
			if err := f.fw.ApplyForward(nil); err != nil {
				errs = append(errs, fmt.Errorf("lifting the forwarding guard: %w", err))
			} else {
				f.guard = nil
			}
		}
	}
	return errors.Join(errs...)
}

// links are the links IPv4 has switches for, default among them, but all
// and loopback.
func (f *Forwarding) links() ([]string, error) {
	ents, err := os.ReadDir(filepath.Join(f.sys, "ipv4", "conf"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if n := e.Name(); n != "all" && n != "lo" {
			out = append(out, n)
		}
	}
	return out, nil
}

// forward6 turns IPv6 forwarding on, the links' accept_ra from 1 to 2
// first, or off, their accept_ra back after.
func (f *Forwarding) forward6(on bool) error {
	dir := filepath.Join(f.sys, "ipv6", "conf")
	all := filepath.Join(dir, "all", "forwarding")
	if !on {
		if read(all) != "1" && !f.v6 {
			return nil
		}
		err := write(all, "0")
		for _, l := range f.ra {
			if rerr := write(filepath.Join(dir, l, "accept_ra"), "1"); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
				err = errors.Join(err, rerr)
			}
		}
		f.ra, f.v6 = nil, false
		return err
	}
	if f.v6 {
		return nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("IPv6: %w", err)
	}
	var errs []error
	for _, e := range ents {
		l := e.Name()
		if l == "all" || l == "lo" || isVeth(l) {
			continue
		}
		p := filepath.Join(dir, l, "accept_ra")
		if read(p) != "1" {
			continue
		}
		if err := write(p, "2"); err != nil {
			errs = append(errs, err)
			continue
		}
		f.ra = append(f.ra, l)
	}
	if err := write(all, "1"); err != nil {
		return errors.Join(append(errs, err)...)
	}
	f.v6 = true
	return errors.Join(errs...)
}

// isVeth: name is the phone's end of an app's veth pair (Veth), which
// kario-vpn is not.
func isVeth(name string) bool {
	digits, ok := strings.CutPrefix(name, "ka")
	return ok && digits != "" && strings.Trim(digits, "0123456789") == ""
}

func read(p string) string {
	raw, _ := os.ReadFile(p)
	return strings.TrimSpace(string(raw))
}

func write(p, v string) error { return os.WriteFile(p, []byte(v), 0o644) }

// ForwardChain names the forwarding guard's chain.
const ForwardChain = "fwd-from"

// Guard has the phone forward only what comes in through one of From (the
// apps' veths, the hotspot's access point) or as a reply, and what a reply
// brings along (an ICMP error): with forwarding on for every link (the
// apps', Forwarding) a device on the Wi-Fi network, or the computer on the
// cable, could otherwise route through the phone.
type Guard struct {
	From []string
}

// ApplyForward replaces the guard's rules in one transaction, both
// families; nil lifts it. Its chain runs before the per-app rules, as a
// cut's, and only drops.
func (f *Firewall) ApplyForward(g *Guard) error {
	if g == nil {
		return f.dropChains(ForwardChain)
	}
	c := f.conn
	c.AddTable(f.table)
	ch := c.AddChain(&nftables.Chain{Name: ForwardChain, Table: f.table, Type: nftables.ChainTypeFilter,
		Hooknum: nftables.ChainHookForward, Priority: nftables.ChainPriorityRef(*nftables.ChainPriorityFilter - 10)})
	c.FlushChain(ch)
	for _, r := range guardRules(*g) {
		c.AddRule(&nftables.Rule{Table: f.table, Chain: ch, Exprs: r})
	}
	return c.Flush()
}

// guardRules: From, the replies, and a drop for the rest.
func guardRules(g Guard) [][]expr.Any {
	accept := verdict(expr.VerdictAccept)
	var out [][]expr.Any
	for _, i := range g.From {
		out = append(out, slices.Concat(ifname(expr.MetaKeyIIFNAME, i), accept))
	}
	return append(out, slices.Concat(replies(), accept), verdict(expr.VerdictDrop))
}
