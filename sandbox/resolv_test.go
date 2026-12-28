package sandbox

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The resolver's configuration links, as on the image, into
// systemd-resolved's directory: that directory is what the network
// permission adds, whether or not the file is there yet.
func TestNetReadOnly(t *testing.T) {
	root := t.TempDir()
	etc, run := filepath.Join(root, "etc"), filepath.Join(root, "run", "systemd", "resolve")
	for _, d := range []string{etc, run} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	conf := filepath.Join(etc, "resolv.conf")
	if err := os.Symlink("resolv-conf.systemd", conf); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../run/systemd/resolve/resolv.conf", filepath.Join(etc, "resolv-conf.systemd")); err != nil {
		t.Fatal(err)
	}
	if got := NetReadOnly(conf); !slices.Equal(got, []string{run}) {
		t.Fatalf("a link not yet resolved: %v, want %s", got, run)
	}
	if err := os.WriteFile(filepath.Join(run, "resolv.conf"), []byte("nameserver 10.0.2.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := NetReadOnly(conf); !slices.Equal(got, []string{run}) {
		t.Fatalf("%v, want %s", got, run)
	}
	plain := filepath.Join(root, "plain.conf")
	if err := os.WriteFile(plain, []byte("nameserver 10.0.2.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := NetReadOnly(plain); got != nil {
		t.Fatalf("a plain file needs nothing more: %v", got)
	}
	if got := NetReadOnly("/etc/no-such-resolv.conf"); got != nil {
		t.Fatalf("no file: %v", got)
	}
}

// With a resolver of its own (dns) a process keeps nothing of the
// system's directory its resolver's configuration lies in, and gets a
// file of its own there naming that address alone; without, its /run is
// what its policy reads there. This machine's /etc/resolv.conf decides
// where: one that does not lead under /run is refused with a resolver.
func TestRunFiles(t *testing.T) {
	ro := []string{"/etc", "/run/phone/x"}
	keep, files, err := runFiles(Policy{ReadOnly: ro})
	if err != nil || !slices.Equal(keep, ro[1:]) || files != nil {
		t.Errorf("without a resolver: keeps %v, writes %v, %v", keep, files, err)
	}
	target := resolvTarget(ResolvConf)
	keep, files, err = runFiles(Policy{ReadOnly: append(ro, NetReadOnly(ResolvConf)...), DNS: "100.115.91.1"})
	if len(under(runDir, []string{target})) == 0 {
		if err == nil {
			t.Errorf("%s is %s, outside /run, and a resolver is taken", ResolvConf, target)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(keep, filepath.Dir(target)) || !slices.Contains(keep, "/run/phone/x") || len(files) != 1 ||
		string(files[target]) != "nameserver 100.115.91.1\noptions edns0 trust-ad\nsearch .\n" {
		t.Errorf("with a resolver (%s is %s): keeps %v, writes %q", ResolvConf, target, keep, files)
	}
}
