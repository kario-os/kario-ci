package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// bridgeBluez is a bluetoothd on a test bus with btvirt's hci0 and hci1,
// powered, and the bridge's hci7 while phone-btbridge names it in dir (the
// kernel made it and BlueZ saw it), not powered until asked: AutoEnable
// off. asked is what was set on hci7.
type bridgeBluez struct {
	dir     string
	mu      sync.Mutex
	powered bool
	asked   []string
}

func (f *bridgeBluez) GetManagedObjects() (bluezObjs, *dbus.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := bluezObjs{}
	adapter := func(hci string, powered bool) {
		o[dbus.ObjectPath("/org/bluez/"+hci)] = map[string]map[string]dbus.Variant{bluezAdapter: {
			"Powered": dbus.MakeVariant(powered), "Address": dbus.MakeVariant("00:AA:01:00:00:0" + hci[3:])}}
	}
	adapter("hci0", true)
	adapter("hci1", true)
	if _, err := os.Stat(filepath.Join(f.dir, "hci7")); err == nil {
		adapter("hci7", f.powered)
	} else {
		f.powered = false
	}
	return o, nil
}

func (f *bridgeBluez) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

type bridgeBluezProps struct{ f *bridgeBluez }

func (p bridgeBluezProps) Set(iface, name string, v dbus.Variant) *dbus.Error {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	p.f.asked = append(p.f.asked, fmt.Sprintf("hci7 %s %v", name, v.Value()))
	if on, ok := v.Value().(bool); ok && iface == bluezAdapter && name == "Powered" {
		p.f.powered = on
	}
	return nil
}

// bt-bridge with stand-ins for btvirt -S (it names a pseudo terminal, as a
// line its stdio holds back from a pipe) and phone-btbridge (it names its
// controller in its run directory as the bridge does, and takes the name
// away on SIGTERM), and BlueZ with the bridged adapter while it is named:
// on waits for each, powers the adapter and finds it the phone's, the
// virtual peer refused; off finds btvirt's hci0 the phone's again, the peer
// offered; a case that fails with the bridge up stops both at its end.
func TestBTBridgeStep(t *testing.T) {
	if !alone(t) {
		return
	}
	addr := testBus(t)
	btSys(t, map[string]bool{"hci0": true, "hci1": true, "hci7": true})
	tmp := t.TempDir()
	btBridgeDir = filepath.Join(tmp, "run", "btbridge")
	vhci := filepath.Join(tmp, "vhci")
	if err := os.WriteFile(vhci, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	chip, bridge, pids := filepath.Join(tmp, "btvirt"), filepath.Join(tmp, "phone-btbridge"), filepath.Join(tmp, "pids")
	oldVHCI, oldProgs := vhciDev, btBridgeProgs
	vhciDev, btBridgeProgs = vhci, func(*Core) (string, string) { return chip, bridge }
	t.Cleanup(func() { vhciDev, btBridgeProgs = oldVHCI, oldProgs })
	chipSh := "echo 'Bluetooth emulator ver 5.86'\necho 'Pseudo terminal at /dev/pts/fake7'\necho $$ >> " + pids + "\nexec sleep 600\n"
	bridgeSh := "echo \"args: $*\"\necho $$ >> " + pids + "\nwhile [ $# -gt 1 ]; do\n\t[ \"$1\" = --run-dir ] && dir=$2/btbridge\n\tshift\ndone\n" +
		"mkdir -p \"$dir\"\ntrap 'rm -f \"$dir/hci7\"; echo stopped; exit 0' TERM\necho \"$1\" > \"$dir/hci7\"\necho 'the chip is hci7'\n" +
		"while :; do sleep 0.05; done\n"
	for p, script := range map[string]string{chip: chipSh, bridge: bridgeSh} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f := &bridgeBluez{dir: btBridgeDir}
	conn := busConn(t, addr)
	if err := conn.Export(f, "/", "org.freedesktop.DBus.ObjectManager"); err != nil {
		t.Fatal(err)
	}
	if err := conn.Export(bridgeBluezProps{f}, "/org/bluez/hci7", "org.freedesktop.DBus.Properties"); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		reply, err := conn.RequestName(bluezName, dbus.NameFlagDoNotQueue)
		if err == nil && reply == dbus.RequestNameReplyPrimaryOwner {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("BlueZ's name: %v %v", reply, err)
		}
	}
	helpersGone := func() {
		t.Helper()
		raw, _ := os.ReadFile(pids)
		if n := len(strings.Fields(string(raw))); n < 2 {
			t.Errorf("%d helpers started", n)
		}
		for _, s := range strings.Fields(string(raw)) {
			if pid, _ := strconv.Atoi(s); syscall.Kill(pid, 0) == nil {
				t.Errorf("helper %d still running", pid)
			}
		}
	}

	c := snapCore(t)
	bt := c.bt
	t.Cleanup(func() { c.bt = bt })
	c.bt = &bluezRadio{bus: busConn(t, addr), logf: c.log.Printf}
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	r.Run("== bridge\nbt-bridge on\nbt-bridge off\n")
	if got := caseLine(r.Cases); got != "bridge PASS" {
		t.Fatalf("%s\n%s", got, out.String())
	}
	hasAll(t, out.String(), "PHONE-BT-BRIDGE: on: hci7 (", "/devices/virtual/bluetooth/hci7), phone-btbridge's of btvirt -S on /dev/pts/fake7, "+
		"is the phone's adapter, address 00:AA:01:00:00:07, powered by the step; needs bt-peer: the phone's adapter hci7 (phone-btbridge's, of /dev/pts/fake7) is a controller of its own",
		"PHONE-BT-BRIDGE: off: hci7 gone; the phone's adapter is hci0 again, a virtual controller, the virtual peer offered\n")
	if got := f.got(); !slices.Equal(got, []string{"hci7 Powered true"}) {
		t.Errorf("BlueZ was asked %q, want hci7 powered", got)
	}
	said, _ := os.ReadFile(filepath.Join(c.cfg.RunDir, "btbridge.log"))
	hasAll(t, string(said), "args: --setup reset --vhci "+vhci+" --run-dir "+filepath.Join(tmp, "run")+" /dev/pts/fake7\n", "stopped\n")
	helpersGone()

	out.Reset()
	r.Run("== up\nbt-bridge on\nwait not-on-this-screen 100\n")
	if got := caseLine(r.Cases); got != "up FAIL" {
		t.Fatalf("%s\n%s", got, out.String())
	}
	hasAll(t, out.String(), "PHONE-BT-BRIDGE: on: hci7 (", "  bt-bridge: stopped at the end of the case: <nil>\n")
	if dev, ok := btBridged("hci7"); ok || r.btBridge != nil {
		t.Errorf("after the case: hci7 still named (%q), the bridge kept: %v", dev, r.btBridge != nil)
	}
	helpersGone()
}
