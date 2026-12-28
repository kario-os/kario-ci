package shell

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/appnet"
	"github.com/kario-os/kario/netfw"
	"github.com/kario-os/kario/rtnl"
	"github.com/kario-os/kario/sandbox"
	"github.com/kario-os/kario/svc"
)

// sandboxNet is the step sandbox-net <app-id>[/web] [beyond]: a probe
// started in the sandbox of an app that may use the network (its policy,
// uid and namespaces, as appCommand gives them; /web: its web view's, as
// webCommand gives them) lists the network links it sees and connects to
// a server the step opens. With PHONE_APP_NETNS=1 it is in the namespace
// of its own uid (appnet.go): lo and eth0 alone (but for the kernel's
// fallback tunnels), eth0 with the app's addresses of its veth pair, and
// the server, on the phone's end of the pair, sees it come from the app's
// address. With the switch off it is in the Shell's namespace, as before,
// and reaches the server on the phone's loopback. A process of the app
// (of its web view) running then is in the probe's namespace. The probe
// also runs the self-check's items of the netns layer
// (sandbox.SelfChecks): in its own namespace each is denied by it; in the
// phone's, on the device, each is allowed, which is why the self-check
// skips them without the layer. With beyond the probe also reaches a
// server on a network beyond the phone (beyondNet) over IPv4 and IPv6,
// which sees it come from the phone's address there: with the switch on
// forwarded and masqueraded (netfw.Forwarding), with it off sent from the
// Shell's namespace itself, the phone forwarding nothing. With dns it
// also asks its resolver (netDNS). The probe is this program again
// (SandboxNetProbe).
func (r *Runner) sandboxNet(arg string) error {
	f := strings.Fields(arg)
	key, mode := "", ""
	if len(f) > 0 {
		key = f[0]
	}
	if len(f) == 2 {
		mode = f[1]
	}
	beyond, dns := mode == "beyond", mode == "dns"
	id, web := strings.CutSuffix(key, "/web")
	if id == "" || len(f) > 2 || mode != "" && !beyond && !dns {
		return errors.New("usage: sandbox-net <app-id>[/web] [beyond|dns]")
	}
	c := r.C
	a := c.appByID(id)
	switch {
	case a == nil:
		return fmt.Errorf("no app %s", id)
	case !c.netAllowed(a):
		return fmt.Errorf("%s may not use the network", id)
	}
	launcher := filepath.Join(c.cfg.AppBinDir, "phone-sandbox")
	if _, err := os.Stat(launcher); err != nil {
		fmt.Fprintf(r.Out, "  sandbox-net: no phone-sandbox, skipped\n")
		return nil
	}
	exe, err := exec.LookPath(os.Args[0])
	if err == nil {
		exe, err = filepath.Abs(exe)
	}
	if err != nil {
		return err
	}
	var cmd *exec.Cmd
	if web {
		cmd, err = c.webCommand(a, exe, filepath.Join(c.cfg.StateDir, "web", a.M.ID), nil, false, webDecoder{}, webDebug{})
	} else {
		cmd, err = c.sandboxCommand(a, launcher, exe)
	}
	if err != nil {
		return err
	}
	own := appNetsOn() && c.Sandboxed()
	server, want := netip.MustParseAddr("127.0.0.1"), "127.0.0.1"
	var uid uint32
	var addrs appnet.Addrs
	if own {
		if uid, err = c.appUID(key); err != nil {
			return err
		}
		if addrs, err = appnet.AddrsOf(uid); err != nil {
			return err
		}
		server, want = addrs.Phone4.Addr(), addrs.App4.Addr().String()
	}
	l, err := net.Listen("tcp", netip.AddrPortFrom(server, 0).String())
	if err != nil {
		return err
	}
	defer l.Close()
	from := make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			from <- err.Error()
			return
		}
		from <- conn.RemoteAddr().(*net.TCPAddr).IP.String()
		conn.Close()
	}()
	to := []string{l.Addr().String()}
	var far *beyondNet
	if beyond {
		if far, err = newBeyondNet(); err != nil {
			return err
		}
		defer far.close()
		to = append(to, far.addrs()...)
	}
	cmd.Env = []string{netProbeEnv + "=" + strings.Join(to, ",")}
	if dns {
		cmd.Env = append(cmd.Env, netProbeDNSEnv+"="+netProbeName)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		return err
	}
	limit := time.AfterFunc(time.Duration(30*max(1, r.Scale))*time.Second, func() { _ = cmd.Process.Kill() })
	werr := cmd.Wait()
	limit.Stop()
	probe := parseNetProbe(out.Bytes())
	if werr != nil || probe.dial == "" {
		return fmt.Errorf("the probe in %s's sandbox: %v: %s", key, werr, strings.TrimSpace(out.String()))
	}
	got := "nothing"
	if probe.dial == "ok" {
		select {
		case got = <-from:
		case <-time.After(5 * time.Second):
		}
	}
	names := slices.Sorted(maps.Keys(probe.links))
	fmt.Fprintf(r.Out, "  PHONE-SANDBOX-NET: %s: links %s (%s: %s), %s, reached %s from %s, layers %s\n", key, strings.Join(names, " "),
		appnet.Iface, strings.Join(probe.links[appnet.Iface], " "), probe.netns, server, got, probe.layers)
	for _, ch := range probe.checks {
		fmt.Fprintf(r.Out, "  PHONE-SANDBOX-NET: %s: %s: %s\n", key, ch.name, ch.result)
	}
	if probe.dial != "ok" || got != want {
		return fmt.Errorf("%s's sandbox did not reach %s from %s: %s, the server saw %s", key, server, want, probe.dial, got)
	}
	if far != nil {
		if err := far.check(r, key, probe, own); err != nil {
			return err
		}
	}
	if dns {
		if err := r.netDNS(key, probe, own); err != nil {
			return err
		}
	}
	if own {
		var st unix.Stat_t
		err := unix.Stat(appnet.Path(uid), &st)
		switch {
		case err != nil:
			return &os.PathError{Op: "stat", Path: appnet.Path(uid), Err: err}
		case probe.netns != fmt.Sprintf("net:[%d]", st.Ino):
			return fmt.Errorf("%s's sandbox is in %s, not its own namespace %s", key, probe.netns, appnet.Path(uid))
		case !slices.Equal(probe.own(), []string{appnet.Iface, "lo"}):
			return fmt.Errorf("%s's sandbox sees the links %v, want %s and lo alone (and the kernel's fallback tunnels, without addresses)", key, names, appnet.Iface)
		case !slices.Contains(probe.links[appnet.Iface], addrs.App4.String()) || !slices.Contains(probe.links[appnet.Iface], addrs.App6.String()):
			return fmt.Errorf("%s's sandbox has %v on %s, want %s and %s", key, probe.links[appnet.Iface], appnet.Iface, addrs.App4, addrs.App6)
		case !sandbox.ParseApplied(probe.layers)["netns"]:
			return fmt.Errorf("%s's sandbox applied %q, without netns", key, probe.layers)
		}
		if err := probe.checksAre(key, "denied by netns"); err != nil {
			return err
		}
	} else {
		shell, err := os.Readlink("/proc/self/ns/net")
		if err != nil {
			return err
		}
		if probe.netns != shell {
			return fmt.Errorf("%s's sandbox is in %s, not the Shell's namespace %s", key, probe.netns, shell)
		}
		// A phone's namespace has links of its own (Wi-Fi, the modem's,
		// QEMU's hwsim0), and the step's server is root's socket.
		if c.Sandboxed() {
			if err := probe.checksAre(key, "allowed"); err != nil {
				return err
			}
		}
	}
	if pid := c.netProbePid(a, web); pid > 0 {
		ns, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/ns/net")
		if err != nil {
			return err
		}
		if ns != probe.netns {
			return fmt.Errorf("%s's running process %d is in %s, its sandbox in %s", key, pid, ns, probe.netns)
		}
		fmt.Fprintf(r.Out, "  PHONE-SANDBOX-NET: %s: its process %d is in %s too\n", key, pid, ns)
	}
	return nil
}

// ipv6Default is the step ipv6-default <link> [outlive]: the phone's IPv6
// default routes through link with how long each has left, and IPv6
// forwarding; one must be there. With outlive it waits until the longest
// has run out (and 30 s), printing them every 5 minutes, and one must be
// there again: the phone took the router's later advertisements (while
// it forwards for the apps' namespaces, 17-app-sandbox.md §4.1:
// systemd-networkd takes them on a link whose IPv6AcceptRA= is not set
// unless its own forwarding settings say otherwise).
func (r *Runner) ipv6Default(arg string) error {
	f := strings.Fields(arg)
	if len(f) == 0 || len(f) > 2 || len(f) == 2 && f[1] != "outlive" {
		return errors.New("usage: ipv6-default <link> [outlive]")
	}
	link, start := f[0], time.Now()
	show := func() (time.Duration, error) {
		routes, err := rtnl.Routes(nil)
		if err != nil {
			return 0, err
		}
		var on []string
		var longest time.Duration
		for _, rt := range routes {
			if rt.Dst.Bits() == 0 && rt.Dst.Addr().Is6() && rt.Dev == link {
				on = append(on, fmt.Sprintf("via %v, %d s left", rt.Gateway, int(rt.Expires.Seconds())))
				longest = max(longest, rt.Expires)
			}
		}
		fmt.Fprintf(r.Out, "  PHONE-IPV6-DEFAULT: after %d s: %s: %v; IPv6 forwarding %s\n", int(time.Since(start).Seconds()), link, on,
			netfw.NewForwarding(nil, netfw.SysNet).IPv6())
		if len(on) == 0 {
			return 0, fmt.Errorf("no IPv6 default route through %s", link)
		}
		return longest, nil
	}
	longest, err := show()
	if err != nil || len(f) == 1 {
		return err
	}
	if longest == 0 {
		return fmt.Errorf("the IPv6 default route through %s does not expire: nothing to outlive", link)
	}
	for end := time.Now().Add(longest + 30*time.Second); time.Now().Before(end); {
		r.pump(min(5*time.Minute, time.Until(end)))
		if time.Now().Before(end) {
			_, _ = show()
		}
	}
	if _, err := show(); err != nil {
		return fmt.Errorf("%v %d s after it had %d s left", err, int(time.Since(start).Seconds()), int(longest.Seconds()))
	}
	return nil
}

// sandboxCommand is exe in a's sandbox, as appCommand starts the app.
func (c *Core) sandboxCommand(a *App, launcher, exe string) (*exec.Cmd, error) {
	// The app's directory as its first start makes it: the case may run
	// before the app ever started.
	dataDir := filepath.Join(c.cfg.StateDir, "apps", a.M.ID)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	p, attr, err := c.appPolicy(a, dataDir, exe, nil)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(launcher, string(raw), exe)
	cmd.SysProcAttr = attr
	return cmd, nil
}

// netProbePid is the running process of a (web: of its web process), 0
// none.
func (c *Core) netProbePid(a *App, web bool) int {
	if web {
		if p := c.webprocs[a.M.ID]; p != nil && !p.ended && p.cmd.Process != nil {
			return p.cmd.Process.Pid
		}
		return 0
	}
	if a.running && a.proc != nil {
		return a.proc.Pid
	}
	return 0
}

// netProbeEnv has this program run as sandbox-net's probe, the addresses
// it connects to its value; netProbeDNSEnv has it ask its resolver for the
// name its value is, netProbeName, which systemd-resolved answers itself
// (127.0.0.1), with no network beyond the phone.
const (
	netProbeEnv    = "PHONE_SANDBOX_NET_PROBE"
	netProbeDNSEnv = "PHONE_SANDBOX_NET_DNS"
	netProbeName   = "localhost"
)

// SandboxNetProbe is sandbox-net's probe when this process was started as
// one, and then reports true: it prints the links it sees with their
// addresses, its network namespace and sandbox layers, what the
// self-check's items of the netns layer give, and whether it reached each
// address it was given (comma-separated; the first on dial=, each other
// on out= with the address); asked to, the nameservers its resolver's
// configuration names (resolv=) and what the first answered for the name
// (dns=).
func SandboxNetProbe() bool {
	addr, ok := os.LookupEnv(netProbeEnv)
	if !ok {
		return false
	}
	ifs, err := net.Interfaces()
	if err != nil {
		fmt.Println("links: " + err.Error())
	}
	for _, i := range ifs {
		as, _ := i.Addrs()
		line := "link=" + i.Name
		for _, a := range as {
			line += " " + a.String()
		}
		fmt.Println(line)
	}
	ns, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		ns = err.Error()
	}
	fmt.Println("netns=" + ns)
	fmt.Println("layers=" + os.Getenv(sandbox.Env))
	for _, ch := range sandbox.SelfChecks(os.TempDir()) {
		if ch.Needs != "netns" {
			continue
		}
		result := "allowed"
		if err := ch.Try(); err != nil {
			result = "denied by " + sandbox.DeniedBy(err)
		}
		fmt.Println("check=" + result + ": " + ch.Name)
	}
	for i, to := range strings.Split(addr, ",") {
		res := "ok"
		if conn, err := net.DialTimeout("tcp", to, 10*time.Second); err != nil {
			res = err.Error()
		} else {
			conn.Close()
		}
		if i == 0 {
			fmt.Println("dial=" + res)
		} else {
			fmt.Printf("out=%s %s\n", to, res)
		}
	}
	if name, ok := os.LookupEnv(netProbeDNSEnv); ok {
		servers, err := nameservers(sandbox.ResolvConf)
		if err != nil {
			fmt.Println("resolv=" + err.Error())
		} else {
			fmt.Println("resolv=" + strings.Join(servers, " "))
		}
		answer := "no nameserver"
		if len(servers) > 0 {
			answer = askDNS(net.JoinHostPort(servers[0], "53"), name)
		}
		fmt.Println("dns=" + answer)
	}
	return true
}

// nameservers are those a resolver's configuration names, in order.
func nameservers(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range strings.Split(string(raw), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "nameserver" {
			out = append(out, f[1])
		}
	}
	return out, nil
}

// askDNS asks the server at addr (over UDP) for name's IPv4 addresses:
// them, comma-separated, or what went wrong.
func askDNS(addr, name string) string {
	n, err := dnsmessage.NewName(name + ".")
	if err != nil {
		return err.Error()
	}
	q := dnsmessage.Message{Header: dnsmessage.Header{ID: 0x6b61, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: n, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
	b, err := q.Pack()
	if err != nil {
		return err.Error()
	}
	c, err := net.DialTimeout("udp", addr, 5*time.Second)
	if err != nil {
		return err.Error()
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write(b); err != nil {
		return err.Error()
	}
	buf := make([]byte, 1500)
	got, err := c.Read(buf)
	if err != nil {
		return err.Error()
	}
	var m dnsmessage.Message
	if err := m.Unpack(buf[:got]); err != nil {
		return err.Error()
	}
	var out []string
	for _, a := range m.Answers {
		if r, ok := a.Body.(*dnsmessage.AResource); ok {
			out = append(out, netip.AddrFrom4(r.A).String())
		}
	}
	if len(out) == 0 {
		return "no address (" + m.RCode.String() + ")"
	}
	return strings.Join(out, ",")
}

// resolved: what askDNS gave is netProbeName's answer from
// systemd-resolved.
func resolved(answer string) bool { return slices.Contains(strings.Split(answer, ","), "127.0.0.1") }

// netDNS: with the switch on (own) the probe's resolver's configuration
// names the service address alone, which answered for netProbeName; the
// phone itself is answered there too, and a network beyond the phone
// (beyondNet, routing the address through the phone) is not. With the
// switch off the probe asked the system's resolver, which answers on the
// device.
func (r *Runner) netDNS(key string, probe netProbe, own bool) error {
	fmt.Fprintf(r.Out, "  PHONE-SANDBOX-NET: %s: resolver %s, asked for %s: %s\n", key, probe.resolv, netProbeName, probe.dns)
	if !own {
		if r.C.Sandboxed() && !resolved(probe.dns) {
			return fmt.Errorf("%s's sandbox asked %s for %s: %s", key, probe.resolv, netProbeName, probe.dns)
		}
		return nil
	}
	if probe.resolv != svc.ServiceAddr {
		return fmt.Errorf("%s's resolver is %q, want %s alone", key, probe.resolv, svc.ServiceAddr)
	}
	if !resolved(probe.dns) {
		return fmt.Errorf("%s's sandbox asked %s for %s: %s", key, svc.ServiceAddr, netProbeName, probe.dns)
	}
	service := net.JoinHostPort(svc.ServiceAddr, "53")
	phone := askDNS(service, netProbeName)
	fmt.Fprintf(r.Out, "  PHONE-SANDBOX-NET: the phone asked %s for %s: %s\n", svc.ServiceAddr, netProbeName, phone)
	if !resolved(phone) {
		return fmt.Errorf("the phone asked %s for %s: %s", svc.ServiceAddr, netProbeName, phone)
	}
	far, err := newBeyondNet()
	if err != nil {
		return err
	}
	defer far.close()
	if err := rtnl.ReplaceRoute(netip.PrefixFrom(appnet.Service, 32), beyondPhone4.Addr(), beyondPeer, far.ns); err != nil {
		return fmt.Errorf("the network beyond the phone: a route to %s: %w", appnet.Service, err)
	}
	var from string
	if err := rtnl.InNetns(far.ns, func() error { from = askDNS(service, netProbeName); return nil }); err != nil {
		return err
	}
	fmt.Fprintf(r.Out, "  PHONE-SANDBOX-NET: from beyond the phone, asked %s for %s: %s\n", svc.ServiceAddr, netProbeName, from)
	if resolved(from) {
		return fmt.Errorf("a network beyond the phone reached the service address %s: %s", svc.ServiceAddr, from)
	}
	return nil
}

// netProbe is what the probe printed; out: how the dials past the first
// went, by address.
type netProbe struct {
	links               map[string][]string
	netns, layers, dial string
	checks              []netCheck
	out                 map[string]string
	resolv, dns         string
}

// netCheck is one of the self-check's items of the netns layer as the
// probe ran it: its name and "allowed" or "denied by <layer>".
type netCheck struct{ name, result string }

// own are the links the probe saw, sorted, but the kernel's fallback
// tunnels.
func (p netProbe) own() []string {
	var out []string
	for name, addrs := range p.links {
		if !sandbox.FallbackTunnel(name, len(addrs)) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// checksAre is nil if the probe ran each of the self-check's items of the
// netns layer and each gave want.
func (p netProbe) checksAre(key, want string) error {
	n := 0
	for _, ch := range sandbox.SelfChecks("") {
		if ch.Needs == "netns" {
			n++
		}
	}
	if len(p.checks) != n {
		return fmt.Errorf("%s's sandbox ran %d of the self-check's %d items of the netns layer", key, len(p.checks), n)
	}
	for _, ch := range p.checks {
		if ch.result != want {
			return fmt.Errorf("%s's sandbox: %s: %s, want %s", key, ch.name, ch.result, want)
		}
	}
	return nil
}

func parseNetProbe(out []byte) netProbe {
	p := netProbe{links: map[string][]string{}, out: map[string]string{}}
	s := bufio.NewScanner(bytes.NewReader(out))
	for s.Scan() {
		k, v, ok := strings.Cut(s.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "link":
			if f := strings.Fields(v); len(f) > 0 {
				p.links[f[0]] = f[1:]
			}
		case "netns":
			p.netns = v
		case "layers":
			p.layers = v
		case "dial":
			p.dial = v
		case "check":
			result, name, _ := strings.Cut(v, ": ")
			p.checks = append(p.checks, netCheck{name, result})
		case "out":
			if to, res, ok := strings.Cut(v, " "); ok {
				p.out[to] = res
			}
		case "resolv":
			p.resolv = v
		case "dns":
			p.dns = v
		}
	}
	return p
}

// The network beyond the phone of sandbox-net's beyond: a namespace of its
// own behind a veth pair, as the keep-server's, with the phone's addresses
// there and the server's (TEST-NET-1, RFC 5737; the documentation prefix,
// RFC 3849). The per-app firewall counts it as mobile data.
const beyondVeth, beyondPeer = "vethbeyond0", "vethbeyond1"

var (
	beyondPhone4, beyondServer4 = netip.MustParsePrefix("192.0.2.1/24"), netip.MustParsePrefix("192.0.2.2/24")
	beyondPhone6, beyondServer6 = netip.MustParsePrefix("2001:db8:6b::1/64"), netip.MustParsePrefix("2001:db8:6b::2/64")
)

// beyondNet is that network, with a TCP server for each family that says
// where its first connection came from.
type beyondNet struct {
	ns   *os.File
	lns  []net.Listener
	from []chan string
}

func newBeyondNet() (*beyondNet, error) {
	ns, err := rtnl.Netns()
	if err != nil {
		return nil, fmt.Errorf("the network beyond the phone: %w", err)
	}
	b := &beyondNet{ns: ns}
	steps := []struct {
		what string
		do   func() error
	}{
		{"veth pair", func() error { _ = rtnl.DeleteLink(beyondVeth, nil); return rtnl.Veth(beyondVeth, beyondPeer, ns) }},
		{"the phone's addresses", func() error {
			return errors.Join(rtnl.ReplaceAddr(beyondVeth, beyondPhone4, 0, nil), rtnl.ReplaceAddr(beyondVeth, beyondPhone6, unix.IFA_F_NODAD, nil))
		}},
		{beyondVeth + " up", func() error { return rtnl.LinkUp(beyondVeth, nil) }},
		{"the server's addresses", func() error {
			return errors.Join(rtnl.ReplaceAddr(beyondPeer, beyondServer4, 0, ns), rtnl.ReplaceAddr(beyondPeer, beyondServer6, unix.IFA_F_NODAD, ns))
		}},
		{beyondPeer + " up", func() error { return rtnl.LinkUp(beyondPeer, ns) }},
		{"listeners", func() error {
			return rtnl.InNetns(ns, func() error {
				for _, a := range []netip.Prefix{beyondServer4, beyondServer6} {
					ln, err := net.Listen("tcp", netip.AddrPortFrom(a.Addr(), 0).String())
					if err != nil {
						return err
					}
					b.lns = append(b.lns, ln)
				}
				return nil
			})
		}},
	}
	for _, s := range steps {
		if err := s.do(); err != nil {
			b.close()
			return nil, fmt.Errorf("the network beyond the phone: %s: %w", s.what, err)
		}
	}
	for _, ln := range b.lns {
		from := make(chan string, 1)
		b.from = append(b.from, from)
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				from <- err.Error()
				return
			}
			from <- conn.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap().String()
			conn.Close()
		}()
	}
	return b, nil
}

// addrs are the servers' addresses, IPv4's first.
func (b *beyondNet) addrs() []string {
	var out []string
	for _, ln := range b.lns {
		out = append(out, ln.Addr().String())
	}
	return out
}

// check: the probe reached both servers, which saw it come from the
// phone's addresses on this network; with the switch on (own) forwarded,
// the phone forwarding IPv4 on the app's veth and on this link (made
// after the apps claimed forwarding: as links made later start) and IPv6,
// with it off forwarding nothing.
func (b *beyondNet) check(r *Runner, key string, probe netProbe, own bool) error {
	var errs []error
	for i, want := range []netip.Addr{beyondPhone4.Addr(), beyondPhone6.Addr()} {
		to, got := b.lns[i].Addr().String(), "nothing"
		if probe.out[to] == "ok" {
			select {
			case got = <-b.from[i]:
			case <-time.After(5 * time.Second):
			}
		}
		fmt.Fprintf(r.Out, "  PHONE-SANDBOX-NET: %s: beyond the phone, reached %s from %s\n", key, to, got)
		if got != want.String() {
			errs = append(errs, fmt.Errorf("%s's sandbox did not reach %s beyond the phone as %s: %s, the server saw %s", key, to, want, probe.out[to], got))
		}
	}
	fwd := netfw.NewForwarding(nil, netfw.SysNet)
	links := []string{beyondVeth}
	if own {
		uid, err := r.C.appUID(key)
		if err != nil {
			return err
		}
		links = append(links, netfw.Veth(uid))
	}
	var on []string
	for _, l := range links {
		on = append(on, l+" "+fwd.IPv4(l))
	}
	routes, err := rtnl.Routes(nil)
	var dflt6 []string
	for _, rt := range routes {
		if rt.Dst.Bits() == 0 && rt.Dst.Addr().Is6() {
			dflt6 = append(dflt6, fmt.Sprintf("via %v dev %s", rt.Gateway, rt.Dev))
		}
	}
	fmt.Fprintf(r.Out, "  PHONE-SANDBOX-NET: forwarding: IPv4 %s, IPv6 %s; the phone's IPv6 default routes: %v %v\n", strings.Join(on, ", "), fwd.IPv6(), dflt6, err)
	want := "0"
	if own {
		want = "1"
	}
	for _, l := range links {
		if v := fwd.IPv4(l); v != want {
			errs = append(errs, fmt.Errorf("IPv4 forwarding on %s is %q, want %q", l, v, want))
		}
	}
	if v := fwd.IPv6(); v != want {
		errs = append(errs, fmt.Errorf("IPv6 forwarding is %q, want %q", v, want))
	}
	return errors.Join(errs...)
}

func (b *beyondNet) close() {
	for _, ln := range b.lns {
		ln.Close()
	}
	_ = rtnl.DeleteLink(beyondVeth, nil)
	b.ns.Close()
}
