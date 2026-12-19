package sandbox

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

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

func TestLandlockABIApplied(t *testing.T) {
	for s, want := range map[string]int{"": 0, "ns,landlock,landlock-v6,seccomp": 6, "landlock,landlock-v3": 3, "landlock-vx": 0} {
		if got := ParseApplied(s).LandlockABI(); got != want {
			t.Errorf("%q: ABI %d, want %d", s, got, want)
		}
	}
}
