package netfw

import (
	"bytes"
	"errors"
	"math"
	"net/netip"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/netfw/netfwtest"
)

// A tunnel over Wi-Fi counts as Wi-Fi (an app limited to Wi-Fi may use
// it); over the mobile network it is matched by nothing of Wi-Fi's.
func TestWifiLinks(t *testing.T) {
	names := func(ts ...Tunnel) []string {
		var out []string
		for _, m := range wifiLinks(expr.MetaKeyOIFNAME, ts) {
			out = append(out, string(bytes.TrimRight(m[1].(*expr.Cmp).Data, "\x00")))
		}
		return out
	}
	if got := names(); len(got) != 1 || got[0] != WifiPrefix {
		t.Errorf("no tunnel: %q", got)
	}
	if got := names(Tunnel{Name: "kario-vpn", Wifi: true}); len(got) != 2 || got[1] != "kario-vpn" {
		t.Errorf("over Wi-Fi: %q", got)
	}
	if got := names(Tunnel{Name: "kario-vpn"}); len(got) != 1 {
		t.Errorf("over mobile: %q", got)
	}
	// The whole name: "kario-vpn" must not match "kario-vpn2".
	if m := wifiLinks(expr.MetaKeyIIFNAME, []Tunnel{{Name: "kario-vpn", Wifi: true}})[1]; len(m[1].(*expr.Cmp).Data) != 16 {
		t.Errorf("the tunnel is matched by prefix: %v", m[1])
	}
}

// cmps are the values a rule compares with, in order.
func cmps(r []expr.Any) []string {
	var out []string
	for _, e := range r {
		if c, ok := e.(*expr.Cmp); ok {
			out = append(out, string(c.Data))
		}
	}
	return out
}

// pad is an interface's name as a rule compares it (IFNAMSIZ).
func pad(name string) string { return name + strings.Repeat("\x00", 16-len(name)) }

func last(r []expr.Any) expr.Any { return r[len(r)-1] }

// The kill switch lets out loopback, the tunnel, the nearby links, the
// tunnel's mark, the servers, DHCP and neighbour discovery, and drops the
// rest; uid 0's DNS only while a server's name needs resolving.
func TestLockRules(t *testing.T) {
	rs := lockRules(Lock{Tunnel: "kario-vpn", Mark: 51820, Links: []string{"wlan0"},
		Servers: []netip.AddrPort{netip.MustParseAddrPort("192.0.2.7:51820"), netip.MustParseAddrPort("[2001:db8::7]:443")}})
	if v, ok := last(rs[len(rs)-1]).(*expr.Verdict); !ok || v.Kind != expr.VerdictDrop || len(rs[len(rs)-1]) != 1 {
		t.Fatalf("the last rule: %#v", rs[len(rs)-1])
	}
	for _, r := range rs[:len(rs)-1] {
		if v, ok := last(r).(*expr.Verdict); !ok || v.Kind != expr.VerdictAccept {
			t.Fatalf("an exception that does not accept: %#v", r)
		}
	}
	want := [][]string{
		{pad("lo")}, {pad("kario-vpn")}, {pad("wlan0")}, {string(native32(51820))},
		{string([]byte{unix.NFPROTO_IPV4}), string([]byte{192, 0, 2, 7}), string([]byte{unix.IPPROTO_UDP}), "\xca\x6c"},
		{string([]byte{unix.NFPROTO_IPV6}), string(netip.MustParseAddr("2001:db8::7").AsSlice()), string([]byte{unix.IPPROTO_UDP}), "\x01\xbb"},
		{string([]byte{unix.IPPROTO_UDP}), "\x00\x44", string([]byte{unix.IPPROTO_UDP}), "\x00\x43"},
		{string([]byte{unix.IPPROTO_UDP}), "\x02\x22", string([]byte{unix.IPPROTO_UDP}), "\x02\x23"},
		{string([]byte{unix.IPPROTO_ICMPV6}), "\x85"}, {string([]byte{unix.IPPROTO_ICMPV6}), "\x87"}, {string([]byte{unix.IPPROTO_ICMPV6}), "\x88"},
	}
	if len(rs) != len(want)+1 {
		t.Fatalf("%d rules, want %d", len(rs), len(want)+1)
	}
	for i, w := range want {
		if got := cmps(rs[i]); !slices.Equal(got, w) {
			t.Errorf("rule %d compares %q, want %q", i, got, w)
		}
	}
	// The IPv6 address is read 24 bytes into the header, the IPv4 one 16.
	if p := rs[5][2].(*expr.Payload); p.Offset != 24 || p.Len != 16 {
		t.Errorf("IPv6 destination: %+v", p)
	}
	if p := rs[4][2].(*expr.Payload); p.Offset != 16 || p.Len != 4 {
		t.Errorf("IPv4 destination: %+v", p)
	}
	resolve := lockRules(Lock{Tunnel: "kario-vpn", Resolve: true})
	if n := len(resolve); n != 10 || cmps(resolve[7])[0] != string(native32(0)) || cmps(resolve[8])[1] != string([]byte{unix.IPPROTO_TCP}) || cmps(resolve[8])[2] != "\x00\x35" {
		t.Errorf("resolving: %d rules, %q %q", n, cmps(resolve[7]), cmps(resolve[8]))
	}
	for _, r := range lockRules(Lock{Tunnel: "kario-vpn"}) {
		if slices.Contains(cmps(r), string(native32(0))) {
			t.Error("uid 0's DNS let out without a name to resolve")
		}
	}
	// What the phone sends down the veths of the apps' namespaces (its
	// services' answers: ApplyService) goes, after the nearby links.
	ns := lockRules(Lock{Tunnel: "kario-vpn", Links: []string{"wlan0"}, NetNS: []uint32{10003, 10004}})
	for i, name := range []string{"ka10003", "ka10004"} {
		r := ns[3+i]
		if v, ok := last(r).(*expr.Verdict); !ok || v.Kind != expr.VerdictAccept || !slices.Equal(cmps(r), []string{pad(name)}) ||
			!slices.Equal(metas(r), []expr.MetaKey{expr.MetaKeyOIFNAME}) {
			t.Errorf("down %s: %#v", name, r)
		}
	}
	if len(ns) != 11 {
		t.Errorf("with two namespaces: %d rules, want 11", len(ns))
	}
}

// The service address is reached from the phone itself and from the
// veths of the apps named, and from nowhere else: the same address in
// each rule, then the drop. Its chain uses no counter and holds without
// apps; an invalid address lifts it, a transaction only if it is there.
func TestServiceRules(t *testing.T) {
	addr := netip.MustParseAddr("100.115.91.1")
	to := []string{string([]byte{unix.NFPROTO_IPV4}), string(addr.AsSlice())}
	rs := serviceRules(addr, []uint32{10003, 10004})
	want := [][]string{append(slices.Clone(to), pad("lo")), append(slices.Clone(to), pad("ka10003")), append(slices.Clone(to), pad("ka10004")), to}
	if len(rs) != len(want) {
		t.Fatalf("%d rules, want %d", len(rs), len(want))
	}
	for i, w := range want {
		kind := expr.VerdictAccept
		if i == len(want)-1 {
			kind = expr.VerdictDrop
		}
		if v, ok := last(rs[i]).(*expr.Verdict); !ok || v.Kind != kind || !slices.Equal(cmps(rs[i]), w) {
			t.Errorf("rule %d compares %q (%#v), want %q and %v", i, cmps(rs[i]), last(rs[i]), w, kind)
		}
		if i < len(want)-1 && !slices.Contains(metas(rs[i]), expr.MetaKeyIIFNAME) {
			t.Errorf("rule %d does not look at the input interface: %v", i, metas(rs[i]))
		}
	}
	if p := rs[0][2].(*expr.Payload); p.Offset != 16 || p.Len != 4 {
		t.Errorf("the destination: %+v", p)
	}

	k := &netfwtest.Kernel{Lacks: []string{"counter", "objref"}}
	fw := New(k.Conn())
	if err := fw.ApplyService(addr, nil); err != nil {
		t.Fatalf("a kernel without counters: %v", err)
	}
	b := k.Batches()
	var chains []string
	rules := 0
	for _, m := range b[0].Msgs {
		switch m.Type {
		case unix.NFT_MSG_NEWCHAIN:
			chains = append(chains, m.Chain)
		case unix.NFT_MSG_NEWRULE:
			rules++
		}
	}
	if len(b) != 1 || !slices.Equal(chains, []string{ServiceChain}) || rules != 2 {
		t.Errorf("without apps: %d transactions, chains %q, %d rules (want the phone's and the drop)", len(b), chains, rules)
	}
	if err := fw.ApplyService(netip.Addr{}, nil); err != nil || len(k.Batches()) != 1 {
		t.Errorf("lifted with no chain there: %v, %d transactions, want the first alone", err, len(k.Batches()))
	}
}

// Only: the chosen uids pass unmarked and everything else gets the mark;
// except: just the chosen uids get it.
func TestAppRules(t *testing.T) {
	only := appRules(Apps{Mark: 51820, Only: true, UIDs: []uint32{10003, 10007}})
	if len(only) != 3 || cmps(only[0])[0] != string(native32(10003)) || last(only[0]).(*expr.Verdict).Kind != expr.VerdictAccept {
		t.Fatalf("only: %#v", only)
	}
	if m, ok := last(only[2]).(*expr.Meta); !ok || m.Key != expr.MetaKeyMARK || !m.SourceRegister || len(only[2]) != 2 {
		t.Fatalf("only, the rest: %#v", only[2])
	}
	except := appRules(Apps{Mark: 51820, UIDs: []uint32{10003}})
	if len(except) != 1 || cmps(except[0])[0] != string(native32(10003)) {
		t.Fatalf("except: %#v", except)
	}
	if imm := except[0][2].(*expr.Immediate); !bytes.Equal(imm.Data, native32(51820)) {
		t.Fatalf("except marks %v", imm.Data)
	}
	if len(appRules(Apps{Mark: 51820})) != 0 {
		t.Error("nobody chosen to keep out, yet a rule")
	}
	nat := appNATRules(Apps{Mark: 51820, Tunnel: "kario-vpn", Addrs: []netip.Addr{netip.MustParseAddr("10.77.7.2"), netip.MustParseAddr("fd00::2")}})
	if len(nat) != 2 {
		t.Fatalf("nat: %d rules", len(nat))
	}
	if got := cmps(nat[0]); !slices.Equal(got, []string{string(native32(51820)), pad("kario-vpn"), string([]byte{unix.NFPROTO_IPV4}), string([]byte{10, 77, 7, 2})}) {
		t.Errorf("nat v4 compares %q", got)
	}
	if c := nat[0][3].(*expr.Cmp); c.Op != expr.CmpOpNeq {
		t.Error("the tunnel's own packets masqueraded")
	}
	if p := nat[1][6].(*expr.Payload); p.Offset != 8 || p.Len != 16 {
		t.Errorf("IPv6 source: %+v", p)
	}
	if _, ok := last(nat[1]).(*expr.Masq); !ok {
		t.Error("not masqueraded")
	}
}

// The cable's link: its services accept anything, a draining port only
// what belongs to connections conntrack has seen both ways, counted; the
// rest is dropped. Without a port draining no rule asks conntrack.
func TestLinkRules(t *testing.T) {
	rs := linkRules(Link{Name: "usb0", UDP: []uint16{67}, TCP: []uint16{80}, Drain: []uint16{22}})
	want := [][]string{
		{pad("usb0"), string([]byte{unix.IPPROTO_UDP}), "\x00\x43"},
		{pad("usb0"), string([]byte{unix.IPPROTO_TCP}), "\x00\x50"},
		{pad("usb0"), string([]byte{unix.IPPROTO_TCP}), "\x00\x16", string(native32(0))},
		{pad("usb0")},
	}
	if len(rs) != len(want) {
		t.Fatalf("%d rules, want %d", len(rs), len(want))
	}
	for i, w := range want {
		if got := cmps(rs[i]); !slices.Equal(got, w) {
			t.Errorf("rule %d compares %q, want %q", i, got, w)
		}
	}
	for i, r := range rs[:3] {
		if v, ok := last(r).(*expr.Verdict); !ok || v.Kind != expr.VerdictAccept {
			t.Errorf("rule %d does not accept: %#v", i, r)
		}
	}
	if v, ok := last(rs[3]).(*expr.Verdict); !ok || v.Kind != expr.VerdictDrop {
		t.Errorf("the last rule does not drop: %#v", rs[3])
	}
	var state *expr.Bitwise
	counted := false
	for _, e := range rs[2] {
		switch x := e.(type) {
		case *expr.Ct:
			if x.Key != expr.CtKeySTATE {
				t.Errorf("the drain reads ct key %d", x.Key)
			}
		case *expr.Bitwise:
			state = x
		case *expr.Counter:
			counted = true
		}
	}
	if state == nil || !bytes.Equal(state.Mask, native32(expr.CtStateBitESTABLISHED|expr.CtStateBitRELATED)) {
		t.Errorf("the drain lets in more than open connections: %#v", state)
	}
	if !counted {
		t.Error("the drain rule counts nothing")
	}
	if c, ok := rs[2][len(rs[2])-3].(*expr.Cmp); !ok || c.Op != expr.CmpOpNeq {
		t.Errorf("the state test: %#v", rs[2][len(rs[2])-3])
	}
	for _, r := range linkRules(Link{Name: "usb0", UDP: []uint16{67}, TCP: []uint16{80, 22}}) {
		for _, e := range r {
			if _, ok := e.(*expr.Ct); ok {
				t.Fatalf("a rule asks conntrack without a port draining: %#v", r)
			}
		}
	}
}

// The start's probe is one transaction: a named counter and a rule
// counting into it, in a table of its own that the same transaction
// deletes. A kernel lacking either refuses it whole (ErrNoCounters), told
// apart from nf_tables refusing anything. The rules for no app (a new
// phone's first boot) use neither, so a first Apply passes where every
// later one fails: only the probe can tell.
func TestProbe(t *testing.T) {
	k := &netfwtest.Kernel{}
	if err := New(k.Conn()).Probe(); err != nil {
		t.Fatalf("a kernel with counters: %v", err)
	}
	b := k.Batches()
	if len(b) != 1 || b[0].Refused {
		t.Fatalf("%d transactions, want 1 taken: %+v", len(b), b)
	}
	var obj, ref bool
	for _, m := range b[0].Msgs {
		if m.Table != probeTable {
			t.Errorf("the probe touches table %q", m.Table)
		}
		obj = obj || m.Type == unix.NFT_MSG_NEWOBJ && m.Obj == unix.NFT_OBJECT_COUNTER
		ref = ref || slices.Contains(m.Exprs, "objref")
	}
	if last := b[0].Msgs[len(b[0].Msgs)-1]; !obj || !ref || last.Type != unix.NFT_MSG_DELTABLE {
		t.Errorf("a counter object %v, a rule counting into it %v, the table deleted last %v", obj, ref, last.Type == unix.NFT_MSG_DELTABLE)
	}

	for _, lacks := range [][]string{{"counter"}, {"objref"}, {"counter", "objref"}} {
		k := &netfwtest.Kernel{Lacks: lacks}
		fw := New(k.Conn())
		if err := fw.Probe(); !errors.Is(err, ErrNoCounters) || !errors.Is(err, unix.ENOENT) {
			t.Errorf("without %v: %v, want ErrNoCounters", lacks, err)
		}
		if err := fw.Apply(nil); err != nil {
			t.Errorf("without %v, the rules for no app: %v", lacks, err)
		}
		if err := fw.Apply([]Policy{{UID: 10003}}); !errors.Is(err, unix.ENOENT) {
			t.Errorf("without %v, the rules for an app: %v, want ENOENT", lacks, err)
		}
		if n, took := len(k.Batches()), k.Took(); n != 3 || took != 1 {
			t.Errorf("without %v: %d transactions, %d taken, want 3 and 1", lacks, n, took)
		}
	}

	for _, errno := range []syscall.Errno{unix.EOPNOTSUPP, unix.EPERM} {
		k := &netfwtest.Kernel{Refuse: errno}
		if err := New(k.Conn()).Probe(); err == nil || errors.Is(err, ErrNoCounters) {
			t.Errorf("nf_tables refusing with %v: %v, want its own error", errno, err)
		}
	}
}

// On a real kernel as root (the phone's case; by hand under sudo in a
// network namespace of its own): the probe passes where nf_tables has its
// counters, and leaves no table.
func TestProbeOnThisKernel(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	fw, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := fw.Probe(); errors.Is(err, os.ErrPermission) {
		t.Skipf("no CAP_NET_ADMIN: %v", err)
	} else if err != nil {
		t.Fatal(err)
	}
	tables, err := fw.conn.ListTablesOfFamily(nftables.TableFamilyINet)
	if err != nil {
		t.Fatal(err)
	}
	for _, tb := range tables {
		if tb.Name == probeTable {
			t.Errorf("the probe left table inet %s", probeTable)
		}
	}
}

func TestCounterNames(t *testing.T) {
	for _, n := range CounterNames(10003) {
		id, kind, ok := parseCounter(n)
		if !ok || id != 10003 || (kind != "wifi-rx" && kind != "wifi-tx" && kind != "mobile-rx" && kind != "mobile-tx") {
			t.Errorf("%s: %d %q %v", n, id, kind, ok)
		}
	}
	for _, bad := range []string{"x10003-wifi-rx", "u-wifi-rx", "u99999999999-wifi-rx", "u10003"} {
		if _, _, ok := parseCounter(bad); ok {
			t.Errorf("%s accepted", bad)
		}
	}
}

// metas are the keys a rule's meta expressions load, in order.
func metas(r []expr.Any) []expr.MetaKey {
	var out []expr.MetaKey
	for _, e := range r {
		if m, ok := e.(*expr.Meta); ok && !m.SourceRegister {
			out = append(out, m.Key)
		}
	}
	return out
}

// An app in a network namespace of its own is counted and held by its
// veth, by the whole name, in the forward chain: up by what comes in
// through it, down by what leaves through it, as by its uid on output and
// by the connection's mark on input; neither is asked here.
func TestVethRules(t *testing.T) {
	if v := Veth(math.MaxUint32); v != "ka4294967295" || len(v) >= 16 {
		t.Errorf("the largest uid's veth: %q", v)
	}
	rs := vethRules(Policy{UID: 10003, NetNS: true}, []Tunnel{{Name: "kario-vpn", Wifi: true}})
	in, out := expr.MetaKeyIIFNAME, expr.MetaKeyOIFNAME
	want := []struct {
		cmps    []string
		keys    []expr.MetaKey
		counter string
	}{
		{[]string{pad("ka10003"), WifiPrefix}, []expr.MetaKey{in, out}, "u10003-wifi-tx"},
		{[]string{pad("ka10003"), pad("kario-vpn")}, []expr.MetaKey{in, out}, "u10003-wifi-tx"},
		{[]string{pad("ka10003")}, []expr.MetaKey{in}, "u10003-mobile-tx"},
		{[]string{pad("ka10003"), WifiPrefix}, []expr.MetaKey{out, in}, "u10003-wifi-rx"},
		{[]string{pad("ka10003"), pad("kario-vpn")}, []expr.MetaKey{out, in}, "u10003-wifi-rx"},
		{[]string{pad("ka10003")}, []expr.MetaKey{out}, "u10003-mobile-rx"},
	}
	if len(rs) != len(want) {
		t.Fatalf("%d rules, want %d", len(rs), len(want))
	}
	for i, w := range want {
		r := rs[i]
		if got := cmps(r); !slices.Equal(got, w.cmps) {
			t.Errorf("rule %d compares %q, want %q", i, got, w.cmps)
		}
		if got := metas(r); !slices.Equal(got, w.keys) {
			t.Errorf("rule %d loads %v, want %v", i, got, w.keys)
		}
		if o, ok := r[len(r)-2].(*expr.Objref); !ok || o.Name != w.counter {
			t.Errorf("rule %d counts into %#v, want %s", i, r[len(r)-2], w.counter)
		}
		if v, ok := last(r).(*expr.Verdict); !ok || v.Kind != expr.VerdictAccept {
			t.Errorf("rule %d does not accept: %#v", i, last(r))
		}
		for _, e := range r {
			if _, ok := e.(*expr.Ct); ok {
				t.Errorf("rule %d asks conntrack: %#v", i, r)
			}
		}
	}
	only := vethRules(Policy{UID: 10003, NetNS: true, WifiOnly: true}, nil)
	if len(only) != 4 || len(only[1]) != 3 || cmps(only[1])[0] != pad("ka10003") || last(only[1]).(*expr.Verdict).Kind != expr.VerdictDrop {
		t.Fatalf("Wi-Fi only: %#v", only)
	}
}

// Apply puts an app with NetNS in the forward chain too; its uid's rules
// on output and input stay, for the sockets made for it in the phone's
// namespace. The forward chain is flushed with the others whether or not
// an app is in a namespace, so one leaving it leaves no rule behind.
func TestApplyByVeth(t *testing.T) {
	k := &netfwtest.Kernel{}
	fw := New(k.Conn())
	if err := fw.Apply([]Policy{{UID: 10003}, {UID: 10004, NetNS: true}}); err != nil {
		t.Fatal(err)
	}
	if err := fw.Apply([]Policy{{UID: 10003}}); err != nil {
		t.Fatal(err)
	}
	b := k.Batches()
	if len(b) != 2 {
		t.Fatalf("%d transactions, want 2", len(b))
	}
	rules := func(batch netfwtest.Batch) map[string]int {
		n := map[string]int{}
		for _, m := range batch.Msgs {
			if m.Type == unix.NFT_MSG_NEWRULE {
				n[m.Chain]++
			}
		}
		return n
	}
	if got := rules(b[0]); got["out"] != 5 || got["in"] != 5 || got["fwd"] != 4 {
		t.Errorf("rules by chain %v, want out 5 and in 5 (loopback, uid 10003's and uid 10004's), fwd 4 (ka10004's)", got)
	}
	for _, m := range b[0].Msgs {
		if m.Type == unix.NFT_MSG_NEWRULE && m.Chain == "fwd" && slices.Contains(m.Exprs, "ct") {
			t.Errorf("a connection mark in the forward chain: %v", m.Exprs)
		}
	}
	flushed := slices.ContainsFunc(b[1].Msgs, func(m netfwtest.Msg) bool { return m.Type == unix.NFT_MSG_DELRULE && m.Chain == "fwd" })
	if got := rules(b[1]); !flushed || got["fwd"] != 0 {
		t.Errorf("without an app in a namespace: forward chain flushed %v, %d rules in it", flushed, got["fwd"])
	}
}

// The chains that join the namespaces to the phone: per veth, a SYN's MSS
// either way is lowered to what the routes carry, replies go down it and
// nothing else does; what comes up is masqueraded. They count nothing, so
// a kernel without counters takes them, and without apps they go.
func TestNetNSRules(t *testing.T) {
	rs := netnsRules([]uint32{10003, 10004})
	if len(rs) != 8 {
		t.Fatalf("%d rules, want 8", len(rs))
	}
	in, out := expr.MetaKeyIIFNAME, expr.MetaKeyOIFNAME
	for i, name := range []string{"ka10003", "ka10004"} {
		r := rs[4*i : 4*i+4]
		for j, key := range []expr.MetaKey{in, out, out, out} {
			if m, c := metas(r[j]), cmps(r[j]); len(m) == 0 || m[0] != key || len(c) == 0 || c[0] != pad(name) {
				t.Errorf("%s rule %d: %v %q", name, j, m, c)
			}
		}
		for j, c := range r[:2] {
			n := len(c)
			if n < 10 {
				t.Errorf("%s rule %d: %d expressions, want the MSS's 10: %#v", name, j, n, c)
				continue
			}
			if got := cmps(c)[1:]; !slices.Equal(got, []string{string([]byte{unix.IPPROTO_TCP}), "\x02"}) {
				t.Errorf("%s rule %d compares %q, want TCP and SYN", name, j, got)
			}
			mask := slices.IndexFunc(c, func(e expr.Any) bool { b, ok := e.(*expr.Bitwise); return ok && bytes.Equal(b.Mask, []byte{0x06}) })
			if mask < 0 {
				t.Errorf("%s rule %d: SYN and RST not both looked at: %#v", name, j, c)
			}
			rt, _ := c[n-3].(*expr.Rt)
			bo, _ := c[n-2].(*expr.Byteorder)
			x, _ := c[n-1].(*expr.Exthdr)
			if rt == nil || rt.Key != expr.RtTCPMSS || bo == nil || bo.Op != expr.ByteorderHton || bo.Size != 2 ||
				x == nil || x.Op != expr.ExthdrOpTcpopt || x.Type != 2 || x.Offset != 2 || x.Len != 2 || x.SourceRegister != 1 {
				t.Errorf("%s rule %d does not write the route's MSS into the option: %#v %#v %#v", name, j, c[n-3], c[n-2], c[n-1])
			}
		}
		state := slices.IndexFunc(r[2], func(e expr.Any) bool { c, ok := e.(*expr.Ct); return ok && c.Key == expr.CtKeySTATE })
		if v, ok := last(r[2]).(*expr.Verdict); state < 0 || !ok || v.Kind != expr.VerdictAccept {
			t.Errorf("down %s: replies not let in: %#v", name, r[2])
		}
		if v, ok := last(r[3]).(*expr.Verdict); len(r[3]) != 3 || !ok || v.Kind != expr.VerdictDrop {
			t.Errorf("down %s: the rest not dropped: %#v", name, r[3])
		}
	}
	nat := netnsNATRules([]uint32{10003})
	if len(nat) != 1 {
		t.Errorf("nat: %d rules, want 1", len(nat))
	} else if _, ok := last(nat[0]).(*expr.Masq); !ok || !slices.Equal(metas(nat[0]), []expr.MetaKey{in}) || !slices.Equal(cmps(nat[0]), []string{pad("ka10003")}) {
		t.Errorf("nat: %#v", nat[0])
	}

	k := &netfwtest.Kernel{Lacks: []string{"counter", "objref"}}
	fw := New(k.Conn())
	if err := fw.ApplyNetNS([]uint32{10003}); err != nil {
		t.Fatalf("a kernel without counters: %v", err)
	}
	b := k.Batches()
	var chains, used []string
	for _, m := range b[0].Msgs {
		if m.Type == unix.NFT_MSG_NEWCHAIN {
			chains = append(chains, m.Chain)
		}
		used = append(used, m.Exprs...)
	}
	if !slices.Equal(chains, []string{NetNSChain, NetNSNATChain}) || !slices.Contains(used, "exthdr") || !slices.Contains(used, "masq") {
		t.Errorf("one transaction, chains %q, expressions %q", chains, used)
	}
	if err := fw.ApplyNetNS(nil); err != nil || len(k.Batches()) != 1 {
		t.Errorf("lifted with no chain there: %v, %d transactions, want the first alone", err, len(k.Batches()))
	}
}

// The kill switch on the forward hook: what comes up an app's veth leaves
// by the tunnel, to a nearby link or carrying the mark, or not at all;
// nothing else forwarded (the hotspot's devices) is dropped. Both chains
// are put in one transaction.
func TestLockFwdRules(t *testing.T) {
	rs := lockFwdRules(Lock{Tunnel: "kario-vpn", Mark: 51820, Links: []string{"usb0"}, NetNS: []uint32{10003, 10004}})
	in, out := expr.MetaKeyIIFNAME, expr.MetaKeyOIFNAME
	want := []struct {
		cmp  string
		key  expr.MetaKey
		kind expr.VerdictKind
	}{
		{pad("kario-vpn"), out, expr.VerdictAccept},
		{pad("usb0"), out, expr.VerdictAccept},
		{string(native32(51820)), expr.MetaKeyMARK, expr.VerdictAccept},
		{pad("ka10003"), in, expr.VerdictDrop},
		{pad("ka10004"), in, expr.VerdictDrop},
	}
	if len(rs) != len(want) {
		t.Fatalf("%d rules, want %d", len(rs), len(want))
	}
	for i, w := range want {
		if c, m := cmps(rs[i]), metas(rs[i]); !slices.Equal(c, []string{w.cmp}) || !slices.Equal(m, []expr.MetaKey{w.key}) {
			t.Errorf("rule %d: %v %q, want %v %q", i, m, c, w.key, w.cmp)
		}
		if v, ok := last(rs[i]).(*expr.Verdict); !ok || v.Kind != w.kind {
			t.Errorf("rule %d: %#v, want verdict %v", i, last(rs[i]), w.kind)
		}
	}
	for _, r := range lockFwdRules(Lock{Tunnel: "kario-vpn", Mark: 51820, Links: []string{"usb0"}}) {
		if v, ok := last(r).(*expr.Verdict); !ok || v.Kind != expr.VerdictAccept {
			t.Errorf("no app in a namespace, yet %#v", r)
		}
	}

	k := &netfwtest.Kernel{}
	if err := New(k.Conn()).ApplyLock(&Lock{Tunnel: "kario-vpn", NetNS: []uint32{10003}}); err != nil {
		t.Fatal(err)
	}
	var chains []string
	fwd := 0
	for _, m := range k.Batches()[0].Msgs {
		switch {
		case m.Type == unix.NFT_MSG_NEWCHAIN:
			chains = append(chains, m.Chain)
		case m.Type == unix.NFT_MSG_NEWRULE && m.Chain == LockFwdChain:
			fwd++
		}
	}
	if len(k.Batches()) != 1 || !slices.Equal(chains, []string{LockChain, LockFwdChain}) || fwd != 2 {
		t.Errorf("%d transactions, chains %q, %d rules on forward (want 1, both, 2)", len(k.Batches()), chains, fwd)
	}
}

// Per-app routing for the apps in their namespaces: the packets of those
// kept out of the tunnel get the mark as they come up their veth, before
// the kernel routes them; in Only mode those not chosen, else the chosen.
// Nothing else forwarded is marked.
func TestAppPreRules(t *testing.T) {
	except := appPreRules(Apps{Mark: 51820, UIDs: []uint32{10003}, NetNS: []uint32{10003, 10004}})
	if len(except) != 1 || cmps(except[0])[0] != pad("ka10003") || !slices.Equal(metas(except[0]), []expr.MetaKey{expr.MetaKeyIIFNAME}) {
		t.Fatalf("except: %#v", except)
	}
	if m, ok := last(except[0]).(*expr.Meta); !ok || m.Key != expr.MetaKeyMARK || !m.SourceRegister {
		t.Errorf("except sets %#v", last(except[0]))
	}
	if imm := except[0][2].(*expr.Immediate); !bytes.Equal(imm.Data, native32(51820)) {
		t.Errorf("except marks %v", imm.Data)
	}
	only := appPreRules(Apps{Mark: 51820, Only: true, UIDs: []uint32{10003}, NetNS: []uint32{10003, 10004}})
	if len(only) != 1 || cmps(only[0])[0] != pad("ka10004") {
		t.Errorf("only: %#v", only)
	}
	if n := len(appPreRules(Apps{Mark: 51820, Only: true, UIDs: []uint32{10003}})); n != 0 {
		t.Errorf("no app in a namespace, yet %d rules", n)
	}

	k := &netfwtest.Kernel{}
	if err := New(k.Conn()).ApplyApps(&Apps{Mark: 51820, Only: true, NetNS: []uint32{10003}}); err != nil {
		t.Fatal(err)
	}
	pre := 0
	for _, m := range k.Batches()[0].Msgs {
		if m.Type == unix.NFT_MSG_NEWRULE && m.Chain == AppsPreChain {
			pre++
		}
	}
	if len(k.Batches()) != 1 || pre != 1 {
		t.Errorf("%d transactions, %d rules on prerouting, want 1 and 1", len(k.Batches()), pre)
	}
}
