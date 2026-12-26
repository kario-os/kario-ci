package nfcd

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

func TestKernelDevice(t *testing.T) {
	for _, c := range []struct {
		spec, name string
		kernel     bool
	}{
		{"netlink", "", true},
		{"netlink:nfc1", "nfc1", true},
		{"netlinks", "", false},
		{"nci:/dev/nxp-nci", "", false},
		{"sim", "", false},
		{"", "", false},
	} {
		if name, kernel := kernelDevice(c.spec); name != c.name || kernel != c.kernel {
			t.Errorf("%q: %q, %v, want %q, %v", c.spec, name, kernel, c.name, c.kernel)
		}
	}
}

// On the kernel's NFC subsystem (the 6T) phone-nfcd opens no netlink
// socket of its own: it connects to phone-nfcnetlink's socket in its run
// directory, and fails at once, saying so, where nothing listens there
// (a board whose phone-nfcnetlink.socket is not enabled), not after
// waiting the device's half a minute.
func TestOpenControllerNetlink(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Now()
	if _, _, err := openController("netlink", dir); err == nil || !strings.Contains(err.Error(), "phone-nfcnetlink") ||
		time.Since(t0) > 5*time.Second {
		t.Fatalf("no helper: %v after %v", err, time.Since(t0))
	}
	l, err := net.ListenUnix("unixpacket", &net.UnixAddr{Name: filepath.Join(dir, svc.NfcNetlinkSock), Net: "unixpacket"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := openController("netlink:nfc1", dir)
		done <- err
	}()
	c, err := l.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	if p, err := wire.PeerOf(c); err != nil || p.UID != uint32(os.Getuid()) {
		t.Errorf("the helper's peer: %v %v", p, err)
	}
	c.Close()
	l.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a helper that hung up gave a controller")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting for a helper whose socket is gone")
	}
}
