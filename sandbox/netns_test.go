package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/rtnl"
)

// The app joining its network namespace is a child process too.
func init() {
	if dir := os.Getenv("SANDBOX_NETNS_CHILD"); dir != "" {
		runtime.LockOSThread()
		netnsChild(dir)
		os.Exit(0)
	}
}

// The app's and the phone's ends of an app's veth pair, as package appnet
// gives uid 10000 its addresses, and the resolver the Shell names to apps
// in their namespaces (svc.ServiceAddr).
var (
	netnsPhone = netip.MustParsePrefix("100.115.92.0/31")
	netnsApp   = netip.MustParsePrefix("100.115.92.1/31")
)

const netnsDNS = "100.115.91.1"

// netnsChild is root in user, mount, pid and network namespaces of its
// own, as phone-sandbox is in the Shell's, its network namespace standing
// for the phone's: it makes an app's namespace as package appnet does (a
// file holding it, a veth pair with ka10000 here and eth0 there), listens
// on the phone's end, applies an app's policy naming the namespace,
// decoded from JSON as phone-sandbox reads it, and reports the links it
// sees and where its connection to the phone's end comes from.
func netnsChild(dir string) {
	// Netlink in another namespace goes by /proc/self/task/<tid>: the
	// child's own pid namespace's /proc.
	err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, "")
	if err == nil {
		err = unix.Mount("proc", "/proc", "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "")
	}
	if err != nil {
		fmt.Println("skip=no /proc of a pid namespace: " + err.Error())
		return
	}
	path := filepath.Join(dir, "netns")
	ns, err := rtnl.Netns()
	if err == nil {
		err = os.WriteFile(path, nil, 0o400)
	}
	if err == nil {
		err = unix.Mount(fmt.Sprintf("/proc/self/fd/%d", ns.Fd()), path, "", unix.MS_BIND, "")
	}
	if err != nil {
		fmt.Println("skip=no network namespace kept in a file: " + err.Error())
		return
	}
	for _, step := range []func() error{
		func() error { return rtnl.Veth("ka10000", "eth0", ns) },
		func() error { return rtnl.ReplaceAddr("ka10000", netnsPhone, 0, nil) },
		func() error { return rtnl.ReplaceAddr("eth0", netnsApp, 0, ns) },
		func() error { return rtnl.LinkUp("ka10000", nil) },
		func() error { return rtnl.LinkUp("eth0", ns) },
		func() error { return rtnl.LinkUp("lo", ns) },
	} {
		if err := step(); err != nil {
			fmt.Println("skip=no veth pair: " + err.Error())
			return
		}
	}
	ns.Close()
	l, err := net.Listen("tcp4", netip.AddrPortFrom(netnsPhone.Addr(), 0).String())
	if err != nil {
		fmt.Println("skip=no listener on the phone's end: " + err.Error())
		return
	}
	from := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			from <- errName(err)
			return
		}
		from <- c.RemoteAddr().(*net.TCPAddr).IP.String()
		c.Close()
	}()
	fmt.Println("phone-links=" + verdict(tr.T("See the phone's network interfaces and their MACs")))
	data := filepath.Join(dir, "data")
	_ = os.MkdirAll(data, 0o700)
	exe, _ := os.Executable()
	policy := map[string]any{"namespaces": true, "net": true, "netns": path, "data_dir": data,
		"code": []string{"/usr", "/lib", "/lib64", "/bin", filepath.Dir(exe)}, "read_only": append([]string{"/etc", "/proc"}, NetReadOnly(ResolvConf)...)}
	resolv := resolvTarget(ResolvConf)
	if len(under(runDir, []string{resolv})) > 0 {
		policy["dns"] = netnsDNS
	}
	raw, _ := json.Marshal(policy)
	var p Policy
	if err := json.Unmarshal(raw, &p); err != nil {
		fmt.Println("apply:", err)
		os.Exit(1)
	}
	applied, err := Apply(p)
	if err != nil {
		fmt.Println("apply:", err)
		os.Exit(1)
	}
	fmt.Println("applied=" + strings.Join(applied, ","))
	links, err := procLinks()
	fmt.Println("proc-links=" + strings.Join(links, ",") + errSuffix(err))
	var names, addrs []string
	ifs, err := net.Interfaces()
	for _, i := range ifs {
		names = append(names, i.Name)
		as, _ := i.Addrs()
		for _, a := range as {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				addrs = append(addrs, i.Name+" "+n.String())
			}
		}
	}
	slices.Sort(names)
	slices.Sort(addrs)
	fmt.Println("links=" + strings.Join(names, ",") + errSuffix(err))
	fmt.Println("addrs=" + strings.Join(addrs, ","))
	fmt.Println("own-links=" + verdict(tr.T("See the phone's network interfaces and their MACs")))
	fmt.Println("own-sockets=" + verdict(tr.T("See other apps' connections")))
	if p.DNS == "" {
		fmt.Println("resolv=skipped: " + ResolvConf + " is " + resolv)
	} else {
		conf, err := os.ReadFile(ResolvConf)
		fmt.Println("resolv=" + strings.ReplaceAll(strings.TrimSpace(string(conf)), "\n", "|") + errSuffix(err))
		ents, err := os.ReadDir(filepath.Dir(resolv))
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		fmt.Println("resolv-dir=" + strings.Join(names, ",") + errSuffix(err))
		fmt.Println("resolv-file=" + filepath.Base(resolv))
	}
	c, err := net.DialTimeout("tcp4", l.Addr().String(), 10*time.Second)
	fmt.Println("dial=" + errName(err))
	if err == nil {
		c.Close()
		fmt.Println("from=" + <-from)
	}
}

func errSuffix(err error) string {
	if err != nil {
		return " (" + errName(err) + ")"
	}
	return ""
}

// A policy's netns has the process join that network namespace, an app's
// own (17-app-sandbox.md §4.1), before /proc and the empty /run: it sees
// that namespace's links alone (lo and eth0 with the app's address, not
// the phone's end ka10000) through /proc and netlink, and reaches the
// phone through its veth, from the app's address; the self-check's items
// of the netns layer are denied there (the links' was allowed before, in
// the phone's namespace beside ka10000). With dns its resolver's
// configuration (/etc/resolv.conf, where it leads under /run, as the
// Shell has the directory read) names that address alone, and nothing
// else of the system's directory is there; a host whose resolv.conf does
// not lead under /run skips that part. The child decodes the policy from
// JSON as phone-sandbox does. Without user, mount, pid and network
// namespaces for the child, or a veth pair in them, the test is skipped.
func TestApplyJoinsTheNetNS(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "SANDBOX_NETNS_CHILD="+t.TempDir())
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS | syscall.CLONE_NEWPID | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err != nil && !errors.As(err, &exit):
		t.Skipf("no user, mount, pid and network namespaces for the test: %v", err)
	case err != nil:
		t.Fatalf("child: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	if why, ok := got["skip"]; ok {
		t.Skip(why)
	}
	t.Logf("applied: %s", got["applied"])
	want := map[string]string{"proc-links": "eth0,lo", "links": "eth0,lo", "addrs": "eth0 " + netnsApp.String() + ",lo 127.0.0.1/8",
		"dial": "ok", "from": netnsApp.Addr().String(),
		"phone-links": "allowed", "own-links": "denied by netns", "own-sockets": "denied by netns"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if !ParseApplied(got["applied"])["netns"] {
		t.Errorf("applied %q, without netns", got["applied"])
	}
	if r := got["resolv"]; strings.HasPrefix(r, "skipped") {
		t.Logf("the resolver's configuration: %s", r)
	} else if r != "nameserver "+netnsDNS+"|options edns0 trust-ad|search ." || got["resolv-dir"] != got["resolv-file"] {
		t.Errorf("the resolver's configuration: %q, its directory %q (want %s alone)", r, got["resolv-dir"], got["resolv-file"])
	}
	if t.Failed() {
		t.Logf("child:\n%s", out)
	}
}

// A process joins an app's network namespace only as the Shell starts an
// app on the device, root in namespaces of its own, and only one that may
// use the network; a file holding no namespace is refused, not taken for
// the namespace the process is in. A resolver of its own only in such a
// namespace, and only an address.
func TestApplyRefusesANetNS(t *testing.T) {
	for _, c := range []struct {
		p  Policy
		ok bool
	}{
		{Policy{Namespaces: true, Net: true}, true},
		{Policy{Namespaces: true, Net: true, NetNS: "/run/phone/netns/10000"}, true},
		{Policy{Net: true, NetNS: "/run/phone/netns/10000"}, false},
		{Policy{Namespaces: true, NetNS: "/run/phone/netns/10000"}, false},
		{Policy{Namespaces: true, Net: true, NetNS: "/run/phone/netns/10000", DNS: netnsDNS}, true},
		{Policy{Namespaces: true, Net: true, DNS: netnsDNS}, false},
		{Policy{Namespaces: true, Net: true, NetNS: "/run/phone/netns/10000", DNS: "the phone"}, false},
	} {
		if err := netnsRefusal(c.p); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c.p, err)
		}
	}
	empty := filepath.Join(t.TempDir(), "10000")
	if err := os.WriteFile(empty, nil, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := joinNetNS(empty); !errors.Is(err, unix.EINVAL) {
		t.Errorf("joining a file holding no namespace: %v, want EINVAL", err)
	}
}

// The policy's netns is optional both ways, as a protocol field
// (23-renderer-protocol.md §2): without a namespace the Shell sends the
// JSON an old phone-sandbox read, an old Shell's policy has the process
// stay in the namespace it started in, and an old phone-sandbox, which
// decodes with encoding/json, skips the field and starts the process as
// before.
func TestPolicyNetNSField(t *testing.T) {
	p := Policy{UID: 10000, Namespaces: true, Net: true, DataDir: "/var/lib/phone/apps/a", NetNS: "/run/phone/netns/10000"}
	raw, err := json.Marshal(p)
	if err != nil || !strings.Contains(string(raw), `"netns":"/run/phone/netns/10000"`) {
		t.Fatalf("%s %v", raw, err)
	}
	var back Policy
	if err := json.Unmarshal(raw, &back); err != nil || back.NetNS != p.NetNS {
		t.Errorf("decoded %+v %v", back, err)
	}
	var old struct {
		UID        uint32 `json:"uid"`
		Namespaces bool   `json:"namespaces"`
		Net        bool   `json:"net"`
		DataDir    string `json:"data_dir"`
	}
	if err := json.Unmarshal(raw, &old); err != nil || old.UID != 10000 || !old.Namespaces || !old.Net || old.DataDir != p.DataDir {
		t.Errorf("an old phone-sandbox decoded %+v %v", old, err)
	}
	p.DNS = netnsDNS
	if raw, err := json.Marshal(p); err != nil || !strings.Contains(string(raw), `"dns":"`+netnsDNS+`"`) {
		t.Errorf("with a resolver: %s %v", raw, err)
	} else if err := json.Unmarshal(raw, &back); err != nil || back.DNS != netnsDNS {
		t.Errorf("with a resolver, decoded %+v %v", back, err)
	}
	p.NetNS, p.DNS = "", ""
	if raw, _ := json.Marshal(p); strings.Contains(string(raw), "netns") || strings.Contains(string(raw), "dns") {
		t.Errorf("a policy without a namespace: %s", raw)
	}
	const oldShell = `{"uid":10000,"namespaces":true,"data_dir":"/var/lib/phone/apps/a","code":["/usr"],"read_only":["/etc","/proc"],"read_files":null,"net":true}`
	var fromOld Policy
	if err := json.Unmarshal([]byte(oldShell), &fromOld); err != nil || fromOld.NetNS != "" || netnsRefusal(fromOld) != nil {
		t.Errorf("an old Shell's policy: %+v %v", fromOld, err)
	}
}
