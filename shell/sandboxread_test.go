package shell

import (
	"bytes"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

// A confined app's PATH keeps only the system code its policy may run: the
// developer's venv first on the Shell's PATH broke hello-py under Landlock.
func TestAppPathKeepsTheSandboxCode(t *testing.T) {
	for _, c := range []struct {
		path     string
		confined bool
		want     string
	}{
		{"/home/dev/.local/kario-py/bin:/home/dev/go/bin:/usr/local/bin:/usr/bin:/bin", true, "/usr/local/bin:/usr/bin:/bin"},
		{"/home/dev/.local/bin:/sbin:/usr/sbin", true, "/sbin:/usr/sbin"},
		{"/home/dev/.local/bin:/opt/x/bin", true, "/usr/bin:/bin"},
		{"/usrx/bin:/usr", true, "/usr"},
		{"/home/dev/.local/kario-py/bin:/usr/bin", false, "/home/dev/.local/kario-py/bin:/usr/bin"},
	} {
		if got := appPath(c.path, c.confined); got != c.want {
			t.Errorf("appPath(%q, %v) = %q, want %q", c.path, c.confined, got, c.want)
		}
	}
}

// sandbox-read on an app that never started (the case alone, as the whole
// phone's first selftest run had it) finds the app's data directory there,
// as the app's first start makes it: as root the sandbox gives the
// directory to the app's uid, which failed with "chown …: no such file or
// directory" (2026-11-24). The launcher here says whether the directory of
// the policy it is handed is there.
func TestSandboxReadBeforeTheAppStarted(t *testing.T) {
	root := t.TempDir()
	apps, bin := filepath.Join(root, "apps"), filepath.Join(root, "bin")
	for p, s := range map[string]string{
		filepath.Join(apps, "chat", "manifest.json"): `{"id":"com.example.chat","name":"Chat","exec":"none","permissions":["net"]}`,
		filepath.Join(bin, "phone-sandbox"): "#!/bin/sh\ndir=$(printf %s \"$1\" | sed -n 's/.*\"data_dir\":\"\\([^\"]*\\)\".*/\\1/p')\n" +
			"if [ -d \"$dir\" ]; then echo no-landlock; else echo \"no $dir\"; fi\n",
	} {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run, err := os.MkdirTemp("", "sandboxread-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, AppBinDir: bin, RunDir: run, StateDir: filepath.Join(root, "state"), FreezeAfter: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	var out bytes.Buffer
	r := &Runner{C: c, Out: &out}
	if err := r.sandboxRead("com.example.chat /etc/resolv.conf allowed"); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(root, "state", "apps", "com.example.chat")); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("the app's directory: %v %v", st, err)
	}
	if !bytes.Contains(out.Bytes(), []byte("no Landlock in com.example.chat's sandbox")) {
		t.Errorf("the step said %q", out.String())
	}
}

// sandbox-net without root, the switch on or off: the probe in the app's
// and its web view's sandbox (a launcher here that runs what it is handed)
// is in the Shell's network namespace, reaches the phone's loopback and
// runs the self-check's two items of the netns layer; an app without the
// network is refused.
func TestSandboxNetWithoutRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("as root the step runs a real sandbox (the QEMU selftest's case)")
	}
	root := t.TempDir()
	apps, bin := filepath.Join(root, "apps"), filepath.Join(root, "bin")
	for p, s := range map[string]string{
		filepath.Join(apps, "chat", "manifest.json"):  `{"id":"com.example.chat","name":"Chat","exec":"none","permissions":["net"]}`,
		filepath.Join(apps, "notes", "manifest.json"): `{"id":"com.example.notes","name":"Notes","exec":"none"}`,
		filepath.Join(bin, "phone-sandbox"):           "#!/bin/sh\nshift\nexec \"$@\"\n",
	} {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run, err := os.MkdirTemp("", "sandboxnet-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, AppBinDir: bin, RunDir: run, StateDir: filepath.Join(root, "state"), FreezeAfter: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	for _, on := range []bool{false, true} {
		withNets(t, on)
		for _, key := range []string{"com.example.chat", "com.example.chat/web"} {
			var out bytes.Buffer
			r := &Runner{C: c, Out: &out}
			if err := r.sandboxNet(key); err != nil {
				t.Fatalf("switch %v, %s: %v\n%s", on, key, err, out.String())
			}
			if !bytes.Contains(out.Bytes(), []byte("reached 127.0.0.1 from 127.0.0.1")) {
				t.Errorf("switch %v, %s: the step said %q", on, key, out.String())
			}
			checks := regexp.MustCompile(`(?m)^  PHONE-SANDBOX-NET: ` + regexp.QuoteMeta(key) + `: .+: (allowed|denied by \w*)$`)
			if n := len(checks.FindAll(out.Bytes(), -1)); n != 2 {
				t.Errorf("switch %v, %s: %d of the netns layer's 2 checks in %q", on, key, n, out.String())
			}
		}
	}
	var out bytes.Buffer
	if err := (&Runner{C: c, Out: &out}).sandboxNet("com.example.chat dns"); err != nil || !strings.Contains(out.String(), "PHONE-SANDBOX-NET: com.example.chat: resolver ") {
		t.Errorf("dns: %v\n%s", err, out.String())
	}
	if err := (&Runner{C: c, Out: &bytes.Buffer{}}).sandboxNet("com.example.notes"); err == nil {
		t.Error("an app without the network ran the probe")
	}
	for _, bad := range []string{"com.example.chat far", "com.example.chat beyond more", "com.example.chat dns beyond", ""} {
		if err := (&Runner{C: c, Out: &bytes.Buffer{}}).sandboxNet(bad); err == nil || !strings.HasPrefix(err.Error(), "usage:") {
			t.Errorf("sandbox-net %q: %v", bad, err)
		}
	}
}

// The probe dials each address it is given: the first is dial's, the
// others (sandbox-net's beyond) each out's by address.
func TestNetProbeDialsEach(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gone := closed.Addr().String()
	closed.Close()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), netProbeEnv+"="+strings.Join([]string{l.Addr().String(), l.Addr().String(), gone}, ","))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("the probe: %v\n%s", err, out)
	}
	p := parseNetProbe(out)
	if p.dial != "ok" || p.out[l.Addr().String()] != "ok" || p.out[gone] == "" || p.out[gone] == "ok" {
		t.Errorf("dial %q, out %v; want ok, ok for %s and an error for %s\n%s", p.dial, p.out, l.Addr(), gone, out)
	}
}

// Asked to, the probe names the nameservers its resolver's configuration
// has and what the first answered for the name; the step reads both. A
// server that answers localhost with 127.0.0.1 is systemd-resolved's
// answer; one that answers nothing, or no server, is not.
func TestNetProbeAsksItsResolver(t *testing.T) {
	conf := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(conf, []byte("# a comment\nnameserver 100.115.91.1\noptions edns0 trust-ad\nnameserver 192.0.2.53\nsearch .\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := nameservers(conf); err != nil || !slices.Equal(got, []string{"100.115.91.1", "192.0.2.53"}) {
		t.Errorf("nameservers %v %v", got, err)
	}
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var q dnsmessage.Message
			if q.Unpack(buf[:n]) != nil || len(q.Questions) != 1 {
				continue
			}
			a := dnsmessage.Message{Header: dnsmessage.Header{ID: q.ID, Response: true}, Questions: q.Questions}
			if q.Questions[0].Name.String() == "localhost." && q.Questions[0].Type == dnsmessage.TypeA {
				a.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 0},
					Body: &dnsmessage.AResource{A: [4]byte{127, 0, 0, 1}}}}
			} else {
				a.RCode = dnsmessage.RCodeNameError
			}
			b, _ := a.Pack()
			_, _ = pc.WriteTo(b, from)
		}
	}()
	if got := askDNS(pc.LocalAddr().String(), "localhost"); got != "127.0.0.1" || !resolved(got) {
		t.Errorf("localhost: %q", got)
	}
	if got := askDNS(pc.LocalAddr().String(), "phone-test-other"); resolved(got) || !strings.Contains(got, "no address") {
		t.Errorf("a name the server does not know: %q", got)
	}
	gone, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := gone.LocalAddr().String()
	gone.Close()
	if got := askDNS(addr, "localhost"); resolved(got) {
		t.Errorf("no server: %q", got)
	}
	p := parseNetProbe([]byte("link=lo 127.0.0.1/8\ndial=ok\nresolv=100.115.91.1\ndns=127.0.0.1\n"))
	if p.resolv != "100.115.91.1" || p.dns != "127.0.0.1" {
		t.Errorf("parsed resolver %q, answer %q", p.resolv, p.dns)
	}
}

// An app's own namespace on QEMU (2026-12-20) also had the kernel's
// fallback tunnel sit0, as every new namespace has while the module is in:
// it is not one of the phone's links. One with an address, or a link of
// the phone's, is.
func TestNetProbeOwnLinks(t *testing.T) {
	for _, c := range []struct {
		out, want string
	}{
		{"link=eth0 100.115.92.1/31 fd6b:6172:696f::2/64 fe80::bc10:5dff:feff:92f/64\nlink=lo 127.0.0.1/8 ::1/128\nlink=sit0\nnetns=net:[4026533462]\ndial=ok\n", "eth0 lo"},
		{"link=eth0 100.115.92.1/31\nlink=lo 127.0.0.1/8\nlink=sit0 10.0.0.1/8\n", "eth0 lo sit0"},
		{"link=eth0 10.0.2.15/24\nlink=lo 127.0.0.1/8\nlink=wlan0\nlink=sit0\n", "eth0 lo wlan0"},
	} {
		if got := strings.Join(parseNetProbe([]byte(c.out)).own(), " "); got != c.want {
			t.Errorf("%q: own links %q, want %q", c.out, got, c.want)
		}
	}
}

// The step wants each of the self-check's items of the netns layer from
// the probe, each denied by the layer in the app's own namespace (allowed
// in the phone's): one missing, or one giving anything else, fails it.
func TestNetProbeChecks(t *testing.T) {
	links := func(result string) string {
		return "check=" + result + ": See the phone's network interfaces and their MACs\n"
	}
	sockets := func(result string) string {
		return "check=" + result + ": See other apps' connections\n"
	}
	for _, c := range []struct {
		out, want string
		ok        bool
	}{
		{links("denied by netns") + sockets("denied by netns"), "denied by netns", true},
		{links("allowed") + sockets("allowed"), "allowed", true},
		{links("allowed") + sockets("denied by netns"), "denied by netns", false},
		{links("denied by ") + sockets("denied by netns"), "denied by netns", false},
		{sockets("denied by netns"), "denied by netns", false},
		{"link=lo 127.0.0.1/8\ndial=ok\n", "denied by netns", false},
	} {
		p := parseNetProbe([]byte(c.out))
		if err := p.checksAre("com.example.chat", c.want); (err == nil) != c.ok {
			t.Errorf("%q, want %s: %v", c.out, c.want, err)
		}
	}
	p := parseNetProbe([]byte(links("denied by netns")))
	if len(p.checks) != 1 || p.checks[0] != (netCheck{"See the phone's network interfaces and their MACs", "denied by netns"}) {
		t.Errorf("parsed %+v", p.checks)
	}
}
