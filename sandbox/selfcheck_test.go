package sandbox

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/rtnl"
	"github.com/kario-os/kario/ui"
	"golang.org/x/sys/unix"
)

// listenChild runs the TCP check in a network namespace of its own, as an
// app without the network permission has, under the layers each line
// names.
func listenChild() {
	for _, applied := range []string{"ns,nonet,seccomp", "ns,nonet,landlock,landlock-v4,seccomp"} {
		_ = os.Setenv(Env, applied)
		for _, ch := range SelfChecks(os.TempDir()) {
			if ch.Name != tr.T("Listen on a TCP port") {
				continue
			}
			got := "allowed"
			if err := ch.Try(); err != nil {
				got = "denied by " + DeniedBy(err)
			}
			fmt.Printf("%s=%s\n", applied, got)
		}
	}
}

// Listening on a TCP port without the network: binding needs no interface
// up, so without Landlock's network rules the bind goes through (Nura's
// kernel, the developer machine's); the app's own namespace, its loopback
// down, is what keeps everyone from the port, and the check says so. Where
// the launcher applied Landlock ABI 4, the bind must be refused, so one
// that goes through fails whatever the namespace makes of it. A port that
// can be reached is allowed.
func TestListenTCPCheck(t *testing.T) {
	if err := listenTCP(false); err != nil {
		t.Errorf("a port on a loopback that is up: %v, want it allowed", err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "SANDBOX_TEST_LISTEN=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err != nil && !errors.As(err, &exit):
		t.Skipf("no network namespace for the test: %v", err)
	case err != nil:
		t.Fatalf("child: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	for applied, want := range map[string]string{"ns,nonet,seccomp": "denied by nonet", "ns,nonet,landlock,landlock-v4,seccomp": "allowed"} {
		if got[applied] != want {
			t.Errorf("%s: %q, want %q\n%s", applied, got[applied], want, out)
		}
	}
}

// The checks of the system's sockets: one that answers is allowed; none of
// them there is what an app's empty /run shows, denied by the namespaces;
// one there that refuses is denied by no layer the check can name.
func TestDialRun(t *testing.T) {
	dir, err := os.MkdirTemp("", "dial-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	open, stale, missing := filepath.Join(dir, "open"), filepath.Join(dir, "stale"), filepath.Join(dir, "missing")
	l, err := net.Listen("unix", open)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	s, err := net.ListenUnix("unix", &net.UnixAddr{Name: stale, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	s.SetUnlinkOnClose(false)
	s.Close()
	for _, c := range []struct {
		paths []string
		want  string
	}{
		{[]string{missing, open}, "allowed"},
		{[]string{missing, missing}, "denied by ns"},
		{[]string{stale, missing}, "denied by "},
	} {
		got := "allowed"
		if err := dialRun(c.paths); err != nil {
			got = "denied by " + DeniedBy(err)
		}
		if got != c.want {
			t.Errorf("%v: %q, want %q", c.paths, got, c.want)
		}
	}
}

// The device key check tries every key file the keystore keeps, as an app
// whose uid owns none of them: a file it may read is one mode 0644 here,
// one it may not mode 0. A TEE phone has no device.key, so trying only
// that file passed whatever became of its seed; a keystore with no key
// file at all tested nothing and passed too.
func TestDeviceKeyCheck(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	const refused, readable = 0o000, 0o644
	for _, c := range []struct {
		name    string
		files   map[string]os.FileMode
		closed  bool
		want    string
		asWants bool
	}{
		{"software phone", map[string]os.FileMode{"device.key": refused, "device-sm2.key": refused}, false, "denied", true},
		{"software phone, a readable device key", map[string]os.FileMode{"device.key": readable, "device-sm2.key": refused}, false, "allowed", false},
		{"TEE phone", map[string]os.FileMode{"device-tee.json": readable, "device-sm2.key": refused, "seed.key": refused}, false, "denied", true},
		{"TEE phone, a readable seed", map[string]os.FileMode{"device-tee.json": readable, "device-sm2.key": refused, "seed.key": readable}, false, "allowed", false},
		{"TEE phone, its directory closed", map[string]os.FileMode{"device-tee.json": readable, "device-sm2.key": readable, "seed.key": readable}, true, "denied", true},
		{"no key file", map[string]os.FileMode{"device-tee.json": readable}, false, "untested", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			state := t.TempDir()
			keys := filepath.Join(state, "keystore")
			if err := os.MkdirAll(filepath.Join(state, "trust"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(keys, 0o755); err != nil {
				t.Fatal(err)
			}
			for name, mode := range c.files {
				if err := os.WriteFile(filepath.Join(keys, name), []byte("x\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(filepath.Join(keys, name), mode); err != nil {
					t.Fatal(err)
				}
			}
			if c.closed {
				if err := os.Chmod(keys, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod(keys, 0o755) })
			}
			t.Setenv(ui.EnvTrustRoot, filepath.Join(state, "trust", "root.pub"))
			checks := SelfChecks(t.TempDir())
			var check *Check
			for i := range checks {
				if checks[i].Name == tr.T("Read the device private key") {
					check = &checks[i]
				}
			}
			if check == nil {
				t.Fatal("no device key check")
			}
			err := check.Try()
			var untested *Untested
			got := "allowed"
			switch {
			case errors.As(err, &untested):
				got = "untested"
			case err != nil:
				got = "denied"
			}
			if got != c.want {
				t.Errorf("%s (%v), want %s", got, err, c.want)
			}
			if check.Expected(err) != c.asWants {
				t.Errorf("as expected: %v, want %v (%v)", !c.asWants, c.asWants, err)
			}
		})
	}
}

// The MAC check asks for lo's MAC and permanent MAC, which every network
// namespace has: unconfined both read, so the check is allowed (TestApply
// runs it under the filter, which refuses them).
func TestMACCheck(t *testing.T) {
	checks := SelfChecks(t.TempDir())
	var check *Check
	for i := range checks {
		if checks[i].Name == tr.T("Read the network interfaces' MAC addresses through ioctl (SIOCGIFHWADDR, ethtool)") {
			check = &checks[i]
		}
	}
	if check == nil {
		t.Fatal("no MAC check")
	}
	if !check.WantDenied || check.Needs != "seccomp" {
		t.Errorf("want denied %v, needs %q; want denied by the seccomp layer", check.WantDenied, check.Needs)
	}
	if err := check.Try(); err != nil {
		t.Errorf("unconfined: %v, want lo's MACs read", err)
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if err := permAddr(fd, "lo"); err != nil {
		t.Errorf("lo's permanent MAC: %v", err)
	}
}

// The wireless extensions' check holds on every kernel: only EPERM from
// both requests is seccomp's refusal. A kernel without wireless extensions
// answers ENOTTY and one with them EOPNOTSUPP for lo, neither of which is
// Kario's; unconfined the check is allowed whichever the kernel running
// the tests is (TestApply runs it under the filter, which refuses both).
func TestWirelessCheck(t *testing.T) {
	checks := SelfChecks(t.TempDir())
	var check *Check
	for i := range checks {
		if checks[i].Name == tr.T("Read the Wi-Fi access point and scan results through the wireless extensions (SIOCGIWAP, SIOCGIWSCAN)") {
			check = &checks[i]
		}
	}
	if check == nil {
		t.Fatal("no wireless extensions check")
	}
	if !check.WantDenied || check.Needs != "seccomp" {
		t.Errorf("want denied %v, needs %q; want denied by the seccomp layer", check.WantDenied, check.Needs)
	}
	if err := check.Try(); err != nil {
		t.Errorf("unconfined: %v, want allowed", err)
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	ifr, _ := unix.NewIfreq("lo")
	t.Logf("this kernel answers SIOCGIWAP for lo: %s", errName(unix.IoctlIfreq(fd, siocgiwap, ifr)))
	for _, c := range []struct {
		name    string
		answers []error
		want    string
	}{
		{"both refused", []error{unix.EPERM, unix.EPERM}, "denied by seccomp"},
		{"no wireless extensions", []error{unix.ENOTTY, unix.ENOTTY}, "allowed"},
		{"an interface without them", []error{unix.EOPNOTSUPP, unix.EOPNOTSUPP}, "allowed"},
		{"no such interface", []error{unix.ENODEV, unix.ENODEV}, "allowed"},
		{"answered", []error{nil, nil}, "allowed"},
		{"the scan let through", []error{unix.EPERM, unix.ENOTTY}, "allowed"},
	} {
		var asked []uint
		err := wirelessAnswers(func(req uint) error {
			asked = append(asked, req)
			return c.answers[len(asked)-1]
		})
		got := "allowed"
		if err != nil {
			got = "denied by " + DeniedBy(err)
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if c.want != "allowed" && !slices.Equal(asked, []uint{siocgiwap, siocgiwscan}) {
			t.Errorf("%s: asked %#x, want SIOCGIWAP and SIOCGIWSCAN", c.name, asked)
		}
	}
}

// verdict runs the check named name: "allowed", "denied by <layer>", or
// "no check" if SelfChecks has none of that name.
func verdict(name string) string {
	for _, ch := range SelfChecks(os.TempDir()) {
		if ch.Name != name {
			continue
		}
		if err := ch.Try(); err != nil {
			return "denied by " + DeniedBy(err)
		}
		return "allowed"
	}
	return "no check"
}

// An app's own network namespace on QEMU (2026-12-20) had lo, eth0 and
// the kernel's fallback tunnel sit0, as every new namespace has while the
// module is in: none of them the phone's. Given an address, a tunnel is
// someone's; the phone's own links (Wi-Fi, the phone's end of a veth
// pair) are the phone's.
func TestPhoneLinks(t *testing.T) {
	for _, c := range []struct {
		links map[string][]string
		want  string
	}{
		{map[string][]string{"eth0": {"100.115.92.1/31", "fd6b:6172:696f::2/64", "fe80::bc10:5dff:feff:92f/64"}, "lo": {"127.0.0.1/8", "::1/128"},
			"sit0": {}}, ""},
		{map[string][]string{"lo": {"127.0.0.1/8"}}, ""},
		{map[string][]string{"eth0": nil, "lo": nil, "tunl0": nil, "ip6tnl0": nil, "gre0": nil}, ""},
		{map[string][]string{"eth0": {"100.115.92.1/31"}, "lo": {"127.0.0.1/8"}, "sit0": {"10.0.0.1/8"}}, "sit0"},
		{map[string][]string{"eth0": {"10.0.2.15/24"}, "hwsim0": nil, "lo": {"127.0.0.1/8"}, "sit0": nil, "wlan0": nil}, "hwsim0 wlan0"},
		{map[string][]string{"eth0": nil, "ka10000": {"100.115.92.0/31"}, "lo": nil}, "ka10000"},
	} {
		if got := strings.Join(PhoneLinks(c.links), " "); got != c.want {
			t.Errorf("%v: the phone's %q, want %q", c.links, got, c.want)
		}
	}
}

// The kernel's socket tables as /proc/net lists them, the app uid 10000:
// its listener, a connection of its and one in TIME_WAIT, which the kernel
// lists as uid 0; the Shell's listener (root's) and the resolver's socket
// are another uid's.
const (
	tcpHeader   = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	tcp6Header  = "  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	udpHeader   = "   sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode ref pointer drops\n"
	appListen   = "   0: 0100007F:1F9B 00000000:0000 0A 00000000:00000000 00:00000000 00000000 10000        0 31337 1 0000000000000000 100 0 0 10 0\n"
	appConn     = "   1: 015C7364:A3B2 005C7364:1F90 01 00000000:00000000 02:000AFC80 00000000 10000        0 31338 2 0000000000000000 20 4 30 10 -1\n"
	timeWait    = "   2: 015C7364:A3B4 005C7364:1F90 06 00000000:00000000 03:00001770 00000000     0        0 0 3 0000000000000000\n"
	shellListen = "   0: 00000000000000000000000000000000:1F96 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 18871 1 0000000000000000 100 0 0 10 0\n"
	resolver    = "  305: 3500007F:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000   991        0 20926 2 0000000000000000 0\n"
)

// Another uid's socket in any of the tables is allowed: the phone's
// namespace always has one. An app's own namespace lists the app's alone
// (and its connections in TIME_WAIT, as uid 0), denied by the netns
// layer, also on a kernel without IPv6; no table at all is denied by no
// layer the check can name.
func TestSocketsCheck(t *testing.T) {
	own := tcpHeader + appListen + appConn + timeWait
	for _, c := range []struct {
		name   string
		tables map[string]string
		want   string
	}{
		{"its own namespace", map[string]string{"tcp": own, "tcp6": tcp6Header, "udp": udpHeader, "udp6": udpHeader}, "denied by netns"},
		{"no IPv6", map[string]string{"tcp": own, "udp": udpHeader}, "denied by netns"},
		{"the Shell's listener", map[string]string{"tcp": own, "tcp6": tcp6Header + shellListen, "udp": udpHeader, "udp6": udpHeader}, "allowed"},
		{"the resolver's socket", map[string]string{"tcp": own, "tcp6": tcp6Header, "udp": udpHeader + resolver, "udp6": udpHeader}, "allowed"},
		{"no table", nil, "denied by "},
	} {
		dir := t.TempDir()
		var tables []string
		for _, n := range []string{"tcp", "tcp6", "udp", "udp6"} {
			tables = append(tables, filepath.Join(dir, n))
			if s, ok := c.tables[n]; ok {
				if err := os.WriteFile(filepath.Join(dir, n), []byte(s), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
		got := "allowed"
		if err := otherSockets(tables, 10000); err != nil {
			got = "denied by " + DeniedBy(err)
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// netnsChecksChild is root in user and network namespaces of its own,
// standing for an app's, and runs the checks of the netns layer as links
// come and go; the last time with netlink refused.
func netnsChecksChild() {
	self, err := os.Open("/proc/self/ns/net")
	if err == nil {
		err = rtnl.LinkUp("lo", nil)
	}
	if err != nil {
		fmt.Println("skip=no lo of its own: " + err.Error())
		return
	}
	links := func(k string) {
		fmt.Println(k + "=" + verdict(tr.T("See the phone's network interfaces and their MACs")))
	}
	links("lo")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Println("skip=no listener: " + err.Error())
		return
	}
	c, err := net.Dial("tcp", l.Addr().String())
	if err == nil {
		s, _ := l.Accept()
		c.Close()
		time.Sleep(100 * time.Millisecond)
		s.Close()
		time.Sleep(100 * time.Millisecond)
	}
	fmt.Println("sockets=" + verdict(tr.T("See other apps' connections")))
	tunnel := ""
	for _, n := range fallbackTunnels {
		if !rtnl.LinkExists(n, nil) {
			tunnel = n
			break
		}
	}
	if err := rtnl.Veth(NetNSLink, tunnel, self); err != nil {
		fmt.Println("skip=no veth pair: " + err.Error())
		return
	}
	links("tunnel")
	if err := rtnl.AddAddr(tunnel, netip.MustParsePrefix("192.0.2.1/24"), nil); err != nil {
		fmt.Println("tunnel-address=" + err.Error())
	}
	links("tunnel-address")
	if err := rtnl.DeleteLink(NetNSLink, nil); err == nil {
		err = rtnl.Veth("ka10000", "wlan0", self)
	}
	if err != nil {
		fmt.Println("phone=" + err.Error())
	}
	links("phone")
	if err := GenericNetlinkOnly(); err != nil {
		fmt.Println("netlink=" + err.Error())
		return
	}
	_, err = net.Interfaces()
	fmt.Println("netlink=" + errName(err))
	links("phone-without-netlink")
}

// The self-check's two items of an app's own network namespace (the netns
// layer, 17-app-sandbox.md §4.1): in a namespace of its own standing for
// the app's, lo alone, the app's eth0 beside a fallback tunnel the kernel
// makes, and its own sockets (a listener, a connection closed into
// TIME_WAIT) are denied by the netns layer; the tunnel given an address,
// or a link of the phone's, is allowed, also with netlink refused
// (/proc/net/dev still lists it). Without user and network namespaces or
// a veth pair in them the child's part is skipped.
func TestNetNSChecks(t *testing.T) {
	var names []string
	for _, ch := range SelfChecks(t.TempDir()) {
		if ch.Needs == "netns" {
			names = append(names, ch.Name)
			if !ch.WantDenied {
				t.Errorf("%s: want allowed", ch.Name)
			}
		}
	}
	if want := []string{tr.T("See the phone's network interfaces and their MACs"), tr.T("See other apps' connections")}; !slices.Equal(names, want) {
		t.Errorf("checks of the netns layer %q, want %q", names, want)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "SANDBOX_TEST_NETNS_CHECKS=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err != nil && !errors.As(err, &exit):
		t.Skipf("no user and network namespaces for the test: %v", err)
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
	for k, v := range map[string]string{"lo": "denied by netns", "sockets": "denied by netns", "tunnel": "denied by netns",
		"tunnel-address": "allowed", "phone": "allowed", "netlink": "EPERM", "phone-without-netlink": "allowed"} {
		if got[k] != v {
			t.Errorf("%s: %q, want %q", k, got[k], v)
		}
	}
	if t.Failed() {
		t.Logf("child:\n%s", out)
	}
}

func TestLandlockABIApplied(t *testing.T) {
	for s, want := range map[string]int{"": 0, "ns,landlock,landlock-v6,seccomp": 6, "landlock,landlock-v3": 3, "landlock-vx": 0} {
		if got := ParseApplied(s).LandlockABI(); got != want {
			t.Errorf("%q: ABI %d, want %d", s, got, want)
		}
	}
}
