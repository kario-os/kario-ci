package netfw

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/netfw/netfwtest"
)

// fakeSys is a /proc/sys/net with links, forwarding off everywhere and
// accept_ra as ra gives (1 for a link it does not name).
func fakeSys(t *testing.T, ra map[string]string, links ...string) string {
	t.Helper()
	dir := t.TempDir()
	set := func(v string, p ...string) {
		p = append([]string{dir}, p...)
		if err := os.MkdirAll(filepath.Join(p[:len(p)-1]...), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p...), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range append([]string{"all", "default", "lo"}, links...) {
		set("0", "ipv4", "conf", l, "forwarding")
		set("0", "ipv6", "conf", l, "forwarding")
		v, ok := ra[l]
		if !ok {
			v = "1"
		}
		set(v, "ipv6", "conf", l, "accept_ra")
	}
	return dir
}

// switches are IPv4's switches by link, IPv6's as "ipv6" and each
// link's accept_ra as "ra <link>".
func switches(f *Forwarding, links ...string) map[string]string {
	out := map[string]string{"ipv6": f.IPv6()}
	for _, l := range links {
		out[l] = f.IPv4(l)
		out["ra "+l] = read(f.conf(6, l, "accept_ra"))
	}
	return out
}

// guards counts the guards the kernel took.
func guards(k *netfwtest.Kernel) int {
	n := 0
	for _, b := range k.Batches() {
		if !b.Refused && slices.ContainsFunc(b.Msgs, func(m netfwtest.Msg) bool { return m.Type == unix.NFT_MSG_NEWCHAIN && m.Chain == ForwardChain }) {
			n++
		}
	}
	return n
}

// The hotspot and the apps' namespaces share the switches: either going
// off leaves on what the other needs. The apps' claim forwards IPv4 on
// every link and links made later (default), IPv6 too, the accept_ra
// of a link taking advertisements in the kernel going from 1 to 2 and
// back (not Wi-Fi's, which iwd takes itself, nor an app's veth), and puts
// the guard in; the hotspot's alone its two links.
func TestForwardingClaims(t *testing.T) {
	links := []string{"default", "wlan0", "rmnet_data0", "usb0", "ka10003"}
	sys := fakeSys(t, map[string]string{"wlan0": "0", "usb0": "0"}, links...)
	k := &netfwtest.Kernel{}
	f := NewForwarding(New(k.Conn()), sys)
	off := map[string]string{"ipv6": "0",
		"default": "0", "wlan0": "0", "rmnet_data0": "0", "usb0": "0", "ka10003": "0",
		"ra default": "1", "ra wlan0": "0", "ra rmnet_data0": "1", "ra usb0": "0", "ra ka10003": "1"}
	with := func(m map[string]string, kv ...string) map[string]string {
		out := maps.Clone(m)
		for i := 0; i < len(kv); i += 2 {
			out[kv[i]] = kv[i+1]
		}
		return out
	}
	hotspot := with(off, "wlan0", "1", "rmnet_data0", "1")
	apps := with(off, "ipv6", "1", "default", "1", "wlan0", "1", "rmnet_data0", "1", "usb0", "1", "ka10003", "1",
		"ra default", "2", "ra rmnet_data0", "2")
	steps := []struct {
		what  string
		do    func() error
		want  map[string]string
		guard []string
	}{
		{"the hotspot on", func() error {
			was, err := f.Claim("hotspot", Claim{Links: []string{"wlan0", "rmnet_data0"}, From: []string{"wlan0"}})
			if want := map[string]string{"wlan0": "0", "rmnet_data0": "0"}; !maps.Equal(was, want) {
				t.Errorf("before: %v, want %v", was, want)
			}
			return err
		}, hotspot, nil},
		{"an app in its namespace", func() error { _, err := f.Claim("apps", Claim{From: []string{"ka10003"}, All: true}); return err },
			apps, []string{"ka10003", "wlan0"}},
		{"the hotspot off", func() error { return f.Release("hotspot") }, apps, []string{"ka10003"}},
		{"the hotspot on again", func() error {
			_, err := f.Claim("hotspot", Claim{Links: []string{"wlan0", "rmnet_data0"}, From: []string{"wlan0"}})
			return err
		}, apps, []string{"ka10003", "wlan0"}},
		{"no app in a namespace", func() error { return f.Release("apps") }, hotspot, nil},
		{"the hotspot off again", func() error { return f.Release("hotspot") }, off, nil},
		{"nothing to let go", func() error { return f.Release("apps") }, off, nil},
	}
	for _, s := range steps {
		if err := s.do(); err != nil {
			t.Fatalf("%s: %v", s.what, err)
		}
		if got := switches(f, links...); !maps.Equal(got, s.want) {
			t.Errorf("%s: switches %v, want %v", s.what, got, s.want)
		}
		if !slices.Equal(f.guard, s.guard) {
			t.Errorf("%s: the guard lets in %q, want %q", s.what, f.guard, s.guard)
		}
	}
	// A guard per change of From, none for the hotspot alone.
	if n := guards(k); n != 3 {
		t.Errorf("%d guards sent, want 3", n)
	}
	if f.Claimed("wlan0") {
		t.Error("wlan0 claimed with no claim left")
	}
}

// Claimed: the hotspot's links, and with the apps' claim every link but
// loopback.
func TestForwardingClaimed(t *testing.T) {
	f := NewForwarding(New((&netfwtest.Kernel{}).Conn()), fakeSys(t, nil, "wlan0", "rmnet_data0"))
	if _, err := f.Claim("hotspot", Claim{Links: []string{"wlan0", "rmnet_data0"}}); err != nil {
		t.Fatal(err)
	}
	if !f.Claimed("wlan0") || f.Claimed("usb0") {
		t.Errorf("the hotspot's: wlan0 %v, usb0 %v", f.Claimed("wlan0"), f.Claimed("usb0"))
	}
	if _, err := f.Claim("apps", Claim{From: []string{"ka10003"}, All: true}); err != nil {
		t.Fatal(err)
	}
	if !f.Claimed("usb0") || f.Claimed("lo") {
		t.Errorf("the apps': usb0 %v, lo %v", f.Claimed("usb0"), f.Claimed("lo"))
	}
}

// A claim with All whose guard cannot be had turns nothing on and is not
// taken, so the hotspot's still work; a refused change keeps the claim
// and the guard before it.
func TestForwardingGuardRefused(t *testing.T) {
	links := []string{"default", "wlan0", "rmnet_data0"}
	for _, fw := range []struct {
		name string
		k    *netfwtest.Kernel
	}{{"no firewall", nil}, {"refused", &netfwtest.Kernel{Refuse: unix.EPERM}}} {
		var f *Forwarding
		if fw.k == nil {
			f = NewForwarding(nil, fakeSys(t, nil, links...))
		} else {
			f = NewForwarding(New(fw.k.Conn()), fakeSys(t, nil, links...))
		}
		if _, err := f.Claim("apps", Claim{From: []string{"ka10003"}, All: true}); err == nil {
			t.Errorf("%s: forwarding without the guard", fw.name)
		}
		if got := switches(f, links...); got["ipv6"] != "0" || got["default"] != "0" || got["wlan0"] != "0" || got["ra rmnet_data0"] != "1" {
			t.Errorf("%s: switches %v after a refusal", fw.name, got)
		}
		if _, err := f.Claim("hotspot", Claim{Links: []string{"wlan0", "rmnet_data0"}, From: []string{"wlan0"}}); err != nil {
			t.Errorf("%s: the hotspot after a refused claim: %v", fw.name, err)
		}
		if got := switches(f, links...); got["wlan0"] != "1" || got["rmnet_data0"] != "1" || got["default"] != "0" || got["ipv6"] != "0" {
			t.Errorf("%s: the hotspot's switches %v", fw.name, got)
		}
	}

	k := &netfwtest.Kernel{}
	f := NewForwarding(New(k.Conn()), fakeSys(t, nil, links...))
	if _, err := f.Claim("apps", Claim{From: []string{"ka10003"}, All: true}); err != nil {
		t.Fatal(err)
	}
	k.Refuse = unix.EPERM
	if _, err := f.Claim("apps", Claim{From: []string{"ka10003", "ka10004"}, All: true}); err == nil {
		t.Error("a second app let in without the guard")
	}
	if c := f.claims["apps"]; !slices.Equal(c.From, []string{"ka10003"}) || !slices.Equal(f.guard, []string{"ka10003"}) {
		t.Errorf("after a refused change: the claim's From %q, the guard's %q, want the first app's", c.From, f.guard)
	}
	if got := switches(f, links...); got["ipv6"] != "1" || got["wlan0"] != "1" {
		t.Errorf("after a refused change the first app lost forwarding: %v", got)
	}
}

// Switches no claim needs go off, whatever an earlier Shell left; a
// Forwarding never claimed touches nothing.
func TestForwardingLeftOn(t *testing.T) {
	links := []string{"default", "wlan0", "rmnet_data0"}
	sys := fakeSys(t, nil, links...)
	for _, p := range []string{"ipv4/conf/wlan0/forwarding", "ipv4/conf/default/forwarding", "ipv6/conf/all/forwarding"} {
		if err := os.WriteFile(filepath.Join(sys, p), []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := NewForwarding(New((&netfwtest.Kernel{}).Conn()), sys)
	if got := switches(f, links...); got["wlan0"] != "1" || got["ipv6"] != "1" {
		t.Errorf("touched before a claim: %v", got)
	}
	if _, err := f.Claim("hotspot", Claim{Links: []string{"rmnet_data0"}}); err != nil {
		t.Fatal(err)
	}
	if got := switches(f, links...); got["wlan0"] != "0" || got["default"] != "0" || got["ipv6"] != "0" || got["rmnet_data0"] != "1" {
		t.Errorf("left on by an earlier Shell: %v", got)
	}
}

// The guard: what comes in through From, replies and what they bring
// along, nothing else; in one transaction, counting nothing.
func TestGuardRules(t *testing.T) {
	rs := guardRules(Guard{From: []string{"ka10003", "wlan0"}})
	if len(rs) != 4 {
		t.Fatalf("%d rules, want 4", len(rs))
	}
	for i, name := range []string{"ka10003", "wlan0"} {
		if m, c := metas(rs[i]), cmps(rs[i]); !slices.Equal(m, []expr.MetaKey{expr.MetaKeyIIFNAME}) || !slices.Equal(c, []string{pad(name)}) {
			t.Errorf("rule %d: %v %q, want in through %s", i, m, c, name)
		}
	}
	state := slices.IndexFunc(rs[2], func(e expr.Any) bool { c, ok := e.(*expr.Ct); return ok && c.Key == expr.CtKeySTATE })
	for i, want := range []expr.VerdictKind{expr.VerdictAccept, expr.VerdictAccept, expr.VerdictAccept, expr.VerdictDrop} {
		if v, ok := last(rs[i]).(*expr.Verdict); !ok || v.Kind != want {
			t.Errorf("rule %d: %#v, want %v", i, last(rs[i]), want)
		}
	}
	if state < 0 || len(rs[3]) != 1 {
		t.Errorf("replies %#v, the rest %#v", rs[2], rs[3])
	}

	k := &netfwtest.Kernel{Lacks: []string{"counter", "objref"}}
	if err := New(k.Conn()).ApplyForward(&Guard{From: []string{"ka10003"}}); err != nil {
		t.Fatalf("a kernel without counters: %v", err)
	}
	var chains []string
	n := 0
	for _, m := range k.Batches()[0].Msgs {
		switch {
		case m.Type == unix.NFT_MSG_NEWCHAIN:
			chains = append(chains, m.Chain)
		case m.Type == unix.NFT_MSG_NEWRULE && m.Chain == ForwardChain:
			n++
		}
	}
	if len(k.Batches()) != 1 || !slices.Equal(chains, []string{ForwardChain}) || n != 3 {
		t.Errorf("%d transactions, chains %q, %d rules (want 1, the guard's, 3)", len(k.Batches()), chains, n)
	}
	if err := New(k.Conn()).ApplyForward(nil); err != nil || len(k.Batches()) != 1 {
		t.Errorf("lifted with no chain there: %v, %d transactions", err, len(k.Batches()))
	}
}

func TestIsVeth(t *testing.T) {
	for name, want := range map[string]bool{"ka10003": true, "kario-vpn": false, "ka": false, "ka1x": false, "wlan0": false} {
		if isVeth(name) != want {
			t.Errorf("isVeth(%q) = %v", name, !want)
		}
	}
}
