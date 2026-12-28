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

// bt-bridge on waits for the controller the bridge names; while the bridge
// writes the name, its temporary file already holds the device and must
// not be taken for the controller.
func TestBTBridgedAsSkipsTheTempFile(t *testing.T) {
	old := btBridgeDir
	btBridgeDir = t.TempDir()
	t.Cleanup(func() { btBridgeDir = old })
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(btBridgeDir, name), []byte("/dev/pts/7\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".hci2.3568410346.tmp")
	if got := btBridgedAs("/dev/pts/7"); got != "" {
		t.Errorf("with only the temporary file: %q, want none yet", got)
	}
	write("hci2")
	if got := btBridgedAs("/dev/pts/7"); got != "hci2" {
		t.Errorf("with the temporary file and hci2: %q, want hci2", got)
	}
}

// bt-pair: the radio part's cases after its first use the headset that one
// pairs, and run without it (--only) the last of them failed at the
// headset's first push. A case that finds none paired pairs one as
// Settings does and unpairs it at its end, failed or not, with the user's
// answer about the phone book; one an earlier case paired stays, and
// nothing more comes in range for it. The code a device has the user
// compare is answered yes on the phone.
func TestBTPairStep(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	bt := c.bt
	t.Cleanup(func() { c.bt = bt })
	sim := &simBT{enabled: true, confirm: c.confirmPairing, serve: c.obexServe, peerBox: &c.radios.obex}
	c.bt = sim
	paired := func() string {
		_, p, _, _ := btLook(sim)
		return strings.Join(p, ", ")
	}
	const headset = "02:4B:41:52:49:01"
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	// The second pull is not asked about: the answer is kept while paired.
	r.Run("== alone\nbt-pair Kario headset\nbt-pull\nwait " + tr.T("Allow") + "\nkey enter\nbt-peer-result ok\n" +
		"bt-pull\nbt-peer-result ok 5000\n")
	if got := caseLine(r.Cases); got != "alone PASS" {
		t.Fatalf("alone: %s\n%s", got, out.String())
	}
	hasAll(t, out.String(), `PHONE-BT-PAIR: paired with "Kario headset" (`+headset+")\n", "  bt-pair: unpaired at the end of the case: <nil>\n")
	if p, book := paired(), c.settings.BTPhonebook; p != "" || len(book) != 0 {
		t.Errorf("after the case: paired %q, the phone book's answers %v", p, book)
	}

	out.Reset()
	r.Run("== fails\nbt-pair Kario headset\nwait not-on-this-screen 50\n")
	if got := caseLine(r.Cases); got != "fails FAIL" {
		t.Fatalf("fails: %s\n%s", got, out.String())
	}
	hasAll(t, out.String(), `PHONE-BT-PAIR: paired with "Kario headset" (`+headset+")\n", "  bt-pair: unpaired at the end of the case: <nil>\n")
	if p := paired(); p != "" {
		t.Errorf("after the failed case: paired %q", p)
	}

	if err := sim.pair(headset); err != nil {
		t.Fatal(err)
	}
	sim.mu.Lock()
	near := len(sim.devices)
	sim.mu.Unlock()
	out.Reset()
	r.Run("== an earlier case's\nbt-pair Kario headset\n")
	if got := caseLine(r.Cases); got != "an earlier case's PASS" {
		t.Fatalf("an earlier case's: %s\n%s", got, out.String())
	}
	hasAll(t, out.String(), `PHONE-BT-PAIR: "Kario headset" (`+headset+") is paired already\n")
	sim.mu.Lock()
	more := len(sim.devices) - near
	sim.mu.Unlock()
	if p := paired(); p != "Kario headset ("+headset+")" || more != 0 || strings.Contains(out.String(), "bt-pair: unpaired") {
		t.Errorf("an earlier case's pairing: paired %q after the case, %d more devices in range\n%s", p, more, out.String())
	}

	sim.mu.Lock()
	car := fmt.Sprintf("02:4B:41:52:49:%02X", sim.added+1)
	sim.withScreen, sim.giveUp = map[string]bool{car: true}, make(chan struct{})
	sim.mu.Unlock()
	out.Reset()
	r.Run("== compares\nbt-pair Kario car\n")
	if got := caseLine(r.Cases); got != "compares PASS" {
		t.Fatalf("compares: %s\n%s", got, out.String())
	}
	hasAll(t, out.String(), `PHONE-BT-PAIR: paired with "Kario car" (`+car+")\n", "  bt-pair: unpaired at the end of the case: <nil>\n")
	if p := paired(); p != "Kario headset ("+headset+")" {
		t.Errorf("after the car's case: paired %q", p)
	}
}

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
