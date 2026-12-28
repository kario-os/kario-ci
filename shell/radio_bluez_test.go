package shell

import (
	"fmt"
	"log"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/kario-os/kario/hal"
)

// btSys is a sysfs whose Bluetooth controllers are virtual (hci_vhci's,
// btvirt's) or of the phone's own (the 6T's WCN3990 on its UART). bridged
// are virtual ones that phone-btbridge made of a vendor's chip and names
// in its run directory, each with the chip's device.
func btSys(t *testing.T, virtual map[string]bool, bridged ...string) {
	t.Helper()
	root, bridges := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "class", "bluetooth"), 0o755); err != nil {
		t.Fatal(err)
	}
	virtual = maps.Clone(virtual)
	for _, hci := range bridged {
		virtual[hci] = true
	}
	for hci, v := range virtual {
		dev := filepath.Join("devices", "platform", "soc@0", "8c0000.geniqup", "898000.serial", "serial0", "serial0-0", "bluetooth", hci)
		if v {
			dev = filepath.Join("devices", "virtual", "bluetooth", hci)
		}
		if err := os.MkdirAll(filepath.Join(root, dev), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("..", "..", dev), filepath.Join(root, "class", "bluetooth", hci)); err != nil {
			t.Fatal(err)
		}
	}
	for _, hci := range bridged {
		if err := os.WriteFile(filepath.Join(bridges, hci), []byte("/dev/ttyHS1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldSys, oldBridges := hal.SysRoot, btBridgeDir
	hal.SysRoot, btBridgeDir = root, bridges
	t.Cleanup(func() { hal.SysRoot, btBridgeDir = oldSys, oldBridges })
}

func btObjs(hcis ...string) bluezObjs {
	o := bluezObjs{}
	for _, h := range hcis {
		o[dbus.ObjectPath("/org/bluez/"+h)] = map[string]map[string]dbus.Variant{bluezAdapter: {}}
	}
	return o
}

// The phone's adapter is its own controller even where virtual ones came
// first (btvirt's, started before the phone's controller was set up, as
// hci0 and hci1): Settings, airplane mode and the search work on the radio.
func TestBluezPhoneAdapterIsItsOwn(t *testing.T) {
	btSys(t, map[string]bool{"hci0": true, "hci1": true, "hci2": false})
	r := &bluezRadio{}
	if a := r.adapter(btObjs("hci0", "hci1", "hci2")); a != "/org/bluez/hci2" {
		t.Errorf("the phone's adapter is %s, not its own controller hci2", a)
	}
	btSys(t, map[string]bool{"hci0": true, "hci1": true})
	r.peer = "/org/bluez/hci1"
	if a := r.adapter(btObjs("hci0", "hci1")); a != "/org/bluez/hci0" {
		t.Errorf("virtual controllers only (the emulator): the phone's adapter is %s, not hci0", a)
	}
}

// wt-btbridgeshell: a vendor's chip that phone-btbridge offers through
// hci_vhci sits under /sys/devices/virtual like btvirt's controllers, and
// was taken for one: a phone with btvirt's controllers made first chose
// one of those for its adapter, and the selftest's virtual peer was
// offered beside the bridged chip, which it cannot reach. The controller
// the bridge names is the phone's own; once the bridge is gone it is
// hci_vhci's like any other.
func TestBluezBridgedAdapterIsThePhones(t *testing.T) {
	vhci := filepath.Join(t.TempDir(), "vhci")
	if err := os.WriteFile(vhci, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := vhciDev
	vhciDev = vhci
	t.Cleanup(func() { vhciDev = old })
	r := &bluezRadio{}

	btSys(t, map[string]bool{"hci0": true, "hci1": true}, "hci2")
	if a := r.adapter(btObjs("hci0", "hci1", "hci2")); a != "/org/bluez/hci2" {
		t.Errorf("btvirt's hci0 and hci1 before the bridged chip: the phone's adapter is %s, not the chip's hci2", a)
	}
	if off := r.peerOff(btObjs("hci0", "hci1", "hci2")); !strings.Contains(off, "hci2 (phone-btbridge's, of /dev/ttyHS1) is a controller of its own") {
		t.Errorf("btvirt's controllers beside the bridged chip: the virtual peer is offered (%q)", off)
	}

	btSys(t, map[string]bool{}, "hci0")
	if a := r.adapter(btObjs("hci0")); a != "/org/bluez/hci0" {
		t.Errorf("the bridged chip alone: the phone's adapter is %s, not hci0", a)
	}
	if off := r.peerOff(btObjs("hci0")); !strings.Contains(off, "hci0 (phone-btbridge's, of /dev/ttyHS1) is a controller of its own") {
		t.Errorf("the bridged chip alone, hci_vhci there: the virtual peer is offered (%q)", off)
	}

	btSys(t, map[string]bool{"hci0": true, "hci1": true})
	if off := r.peerOff(btObjs("hci0", "hci1")); off != "" {
		t.Errorf("the bridge gone, two virtual controllers (the emulator): %q", off)
	}
}

// The selftest's device is a virtual controller (btvirt), which reaches the
// other virtual ones only: beside the 6T's own controller, or on a kernel
// without hci_vhci, the cases that pair with it are skipped, saying why.
func TestBTPeerNeedsVirtualControllers(t *testing.T) {
	if !alone(t) {
		return
	}
	vhci := filepath.Join(t.TempDir(), "vhci")
	old := vhciDev
	vhciDev = vhci
	t.Cleanup(func() { vhciDev = old })
	r := &bluezRadio{}
	btSys(t, map[string]bool{"hci0": false, "hci1": true, "hci2": true})
	_ = os.WriteFile(vhci, nil, 0o600)
	if off := r.peerOff(btObjs("hci0", "hci1", "hci2")); !strings.Contains(off, "hci0 is a controller of its own") {
		t.Errorf("beside the phone's own controller: %q", off)
	}
	btSys(t, map[string]bool{"hci0": true, "hci1": true})
	if off := r.peerOff(btObjs("hci0", "hci1")); off != "" {
		t.Errorf("two virtual controllers (the emulator): %q", off)
	}
	os.Remove(vhci)
	btSys(t, map[string]bool{"hci0": false})
	if off := r.peerOff(btObjs()); !strings.Contains(off, "hci_vhci") {
		t.Errorf("no adapter, no hci_vhci (the 6T whose controller has no address): %q", off)
	}

	c := snapCore(t)
	bt := c.bt
	t.Cleanup(func() { c.bt = bt })
	var out strings.Builder
	r2 := &Runner{C: c, Out: &out}
	c.bt = nil
	r2.Run("== peer\nrequire-bt-peer\nbt-push notes.txt hello\n")
	if got, m := caseLine(r2.Cases), r2.Cases[0].Message; got != "peer SKIP" || m != "needs bt-peer: no Bluetooth" {
		t.Fatalf("no Bluetooth: %s %q\n%s", got, m, out.String())
	}
	c.bt = &simBT{enabled: true}
	r2.Run("== peer\nrequire-bt-peer\n")
	if got := caseLine(r2.Cases); got != "peer PASS" {
		t.Fatalf("the simulated radio: %s\n%s", got, out.String())
	}
}

// testBus is a message bus of the test's own (dbus-daemon), its address.
// dbus-daemon looks up the groups of each peer before it answers its AUTH;
// nss-systemd makes that a call to PID 1 over the host's system bus, and a
// system bus or PID 1 that stands still for 30 s has the daemon close the
// connection unanswered (r122's host step: TestBluezStartedAgain and
// TestIwdStartedAgain at once). systemd starts the phone's bus with
// SYSTEMD_NSS_DYNAMIC_BYPASS=1 for the same reason
// (yocto/meta-phone/files/phone-svcusers-check.py).
func testBus(t *testing.T) string {
	t.Helper()
	daemon, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("no dbus-daemon")
	}
	dir := t.TempDir()
	conf, sock := filepath.Join(dir, "bus.conf"), filepath.Join(dir, "bus")
	if err := os.WriteFile(conf, []byte(`<busconfig>
  <type>session</type>
  <listen>unix:path=`+sock+`</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(daemon, "--config-file="+conf, "--nofork", "--nopidfile")
	cmd.Env = append(os.Environ(), "SYSTEMD_NSS_DYNAMIC_BYPASS=1")
	b := &testBusDaemon{cmd: cmd}
	cmd.Stderr = &b.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	b.started = time.Now()
	addr := "unix:path=" + sock
	testBuses.Store(addr, b)
	t.Cleanup(func() { testBuses.Delete(addr); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return addr
}

// testBuses are the test buses' daemons by address, so that a failed
// connection says what its daemon was doing.
var testBuses sync.Map

type testBusDaemon struct {
	cmd     *exec.Cmd
	started time.Time
	stderr  syncBuffer
}

// state is what the kernel says the daemon is doing: its state, where it
// sleeps (wchan) and in which system call.
func (b *testBusDaemon) state() string {
	pid := b.cmd.Process.Pid
	dir := fmt.Sprintf("/proc/%d/", pid)
	var of []string
	if st, err := os.ReadFile(dir + "status"); err == nil {
		for l := range strings.SplitSeq(string(st), "\n") {
			if strings.HasPrefix(l, "State:") {
				of = append(of, strings.Join(strings.Fields(l), " "))
			}
		}
	}
	for _, f := range []string{"wchan", "syscall"} {
		v, err := os.ReadFile(dir + f)
		if err != nil {
			of = append(of, f+": "+err.Error())
			continue
		}
		of = append(of, f+": "+strings.TrimSpace(string(v)))
	}
	return fmt.Sprintf("dbus-daemon %d up %.1fs: %s", pid, time.Since(b.started).Seconds(), strings.Join(of, ", "))
}

// busConnect is dbus.Connect, and what the test bus's daemon was doing
// at each 5 s it waited for the answer.
func busConnect(addr string) (*dbus.Conn, []string, error) {
	var (
		mu   sync.Mutex
		seen []string
	)
	stop := make(chan struct{})
	if b, ok := testBuses.Load(addr); ok {
		go func() {
			tick := time.NewTicker(5 * time.Second)
			defer tick.Stop()
			for {
				select {
				case <-stop:
					return
				case <-tick.C:
					s := b.(*testBusDaemon).state()
					mu.Lock()
					seen = append(seen, s)
					mu.Unlock()
				}
			}
		}()
	}
	c, err := dbus.Connect(addr)
	close(stop)
	mu.Lock()
	defer mu.Unlock()
	return c, slices.Clone(seen), err
}

// busSays is what a failed connection to a test bus adds to its error.
func busSays(addr string, seen []string) string {
	v, ok := testBuses.Load(addr)
	if !ok {
		return ""
	}
	b := v.(*testBusDaemon)
	var s strings.Builder
	for _, l := range seen {
		fmt.Fprintf(&s, "\n  while it waited: %s", l)
	}
	fmt.Fprintf(&s, "\n  now: %s", b.state())
	if e := strings.TrimSpace(b.stderr.String()); e != "" {
		fmt.Fprintf(&s, "\n  its stderr: %s", e)
	}
	return s.String()
}

func busConn(t *testing.T, addr string) *dbus.Conn {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		c, seen, err := busConnect(addr)
		if err == nil {
			t.Cleanup(func() { c.Close() })
			return c
		}
		if time.Now().After(end) {
			t.Fatalf("%v%s", err, busSays(addr, seen))
		}
	}
}

// r122's host step lost the first connections of TestBluezStartedAgain and
// TestIwdStartedAgain to their test buses at 30 s, both at once: each
// daemon waited in its NSS lookup of the peer's groups on the host's system
// bus. Here that system bus takes connections and never answers.
func TestTestBusAnswersWhileTheSystemBusStandsStill(t *testing.T) {
	sys := filepath.Join(t.TempDir(), "system_bus_socket")
	l, err := net.Listen("unix", sys)
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu   sync.Mutex
		held []net.Conn
	)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, c)
			mu.Unlock()
		}
	}()
	calls := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(held)
	}
	t.Cleanup(func() {
		l.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range held {
			c.Close()
		}
	})
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+sys)
	addr := testBus(t)

	type connected struct {
		c    *dbus.Conn
		seen []string
		err  error
	}
	got := make(chan connected, 1)
	go func() {
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			c, seen, err := busConnect(addr)
			if err == nil || time.Now().After(end) {
				got <- connected{c, seen, err}
				return
			}
		}
	}()
	select {
	case r := <-got:
		if r.err != nil {
			t.Fatalf("%v%s", r.err, busSays(addr, r.seen))
		}
		r.c.Close()
	case <-time.After(15 * time.Second):
		t.Fatalf("no answer from the test bus in 15 s; its daemon called the system bus %d times%s", calls(), busSays(addr, nil))
	}
	if n := calls(); n != 0 {
		t.Errorf("the test bus's daemon called the system bus %d times", n)
	}
}

// fakeBluez is a bluetoothd on a test bus: BlueZ's name, one adapter
// (powered up as it starts, as AutoEnable leaves it), and what was asked
// of it: agents, profiles (UUID and role) and the adapter's Powered.
type fakeBluez struct {
	conn    *dbus.Conn
	mu      sync.Mutex
	powered bool
	asked   []string
}

func (f *fakeBluez) did(format string, v ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, fmt.Sprintf(format, v...))
}

func (f *fakeBluez) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

type fakeAgentManager struct{ f *fakeBluez }

func (m fakeAgentManager) RegisterAgent(agent dbus.ObjectPath, capability string) *dbus.Error {
	m.f.did("agent %s %s", agent, capability)
	return nil
}

func (m fakeAgentManager) RequestDefaultAgent(agent dbus.ObjectPath) *dbus.Error {
	m.f.did("default agent %s", agent)
	return nil
}

type fakeProfileManager struct{ f *fakeBluez }

func (m fakeProfileManager) RegisterProfile(_ dbus.ObjectPath, uuid string, opts map[string]dbus.Variant) *dbus.Error {
	role, _ := opts["Role"].Value().(string)
	m.f.did("profile %s %q", uuid[4:8], role)
	return nil
}

type fakeBluezObjects struct{ f *fakeBluez }

func (o fakeBluezObjects) GetManagedObjects() (bluezObjs, *dbus.Error) {
	o.f.mu.Lock()
	defer o.f.mu.Unlock()
	return bluezObjs{"/org/bluez/hci0": {bluezAdapter: {"Powered": dbus.MakeVariant(o.f.powered),
		"PowerState": dbus.MakeVariant(map[bool]string{true: "on", false: "off"}[o.f.powered])}}}, nil
}

type fakeAdapterProps struct{ f *fakeBluez }

func (p fakeAdapterProps) Set(iface, name string, v dbus.Variant) *dbus.Error {
	if iface == bluezAdapter && name == "Powered" {
		on, _ := v.Value().(bool)
		p.f.mu.Lock()
		p.f.powered = on
		p.f.mu.Unlock()
		p.f.did("powered %v", on)
	}
	return nil
}

// startBluez starts a fakeBluez on the bus once BlueZ's name is free.
func startBluez(t *testing.T, addr string) *fakeBluez {
	t.Helper()
	f := &fakeBluez{conn: busConn(t, addr), powered: true}
	for _, e := range []struct {
		v    any
		path dbus.ObjectPath
		name string
	}{{fakeAgentManager{f}, "/org/bluez", bluezName + ".AgentManager1"}, {fakeProfileManager{f}, "/org/bluez", bluezName + ".ProfileManager1"},
		{fakeBluezObjects{f}, "/", "org.freedesktop.DBus.ObjectManager"}, {fakeAdapterProps{f}, "/org/bluez/hci0", "org.freedesktop.DBus.Properties"}} {
		if err := f.conn.Export(e.v, e.path, e.name); err != nil {
			t.Fatal(err)
		}
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		reply, err := f.conn.RequestName(bluezName, dbus.NameFlagDoNotQueue)
		if err == nil && reply == dbus.RequestNameReplyPrimaryOwner {
			return f
		}
		if time.Now().After(end) {
			t.Fatalf("BlueZ's name: %v %v", reply, err)
		}
	}
}

// wt-btrestart: bluetoothd started again (systemd restarts it since
// phone-restart.conf) knew nothing of the Shell's agent and profiles,
// so pairing and file transfer were gone, and it powered the adapter up
// (AutoEnable) though the user had turned Bluetooth off. Each new
// bluetoothd gets them, and the user's switch, again.
func TestBluezStartedAgain(t *testing.T) {
	btSys(t, map[string]bool{"hci0": false})
	oldWait, oldPoll := radioBootWait, radioBootPoll
	radioBootWait, radioBootPoll = 10*time.Second, 10*time.Millisecond
	t.Cleanup(func() { radioBootWait, radioBootPoll = oldWait, oldPoll })
	addr := testBus(t)
	first := startBluez(t, addr)
	c := localeCore(t)
	said := &syncBuffer{}
	c.log, c.ev = log.New(said, "", 0), make(chan func(), 64)
	c.settings.BTOff = true
	r := &bluezRadio{bus: busConn(t, addr), logf: c.log.Printf}
	c.takeBluez(r)
	registered := []string{"agent /org/kario/bluetooth/agent DisplayYesNo", "default agent /org/kario/bluetooth/agent",
		`profile 1105 ""`, `profile 112f ""`, `profile 112e "server"`, `profile 1132 "client"`}
	if got := first.got(); !slices.Equal(got, registered) {
		t.Fatalf("at the start: %q, want %q", got, registered)
	}

	restart := func(old *fakeBluez, want []string, line string) *fakeBluez {
		t.Helper()
		old.conn.Close()
		next := startBluez(t, addr)
		pumpFor(c, 10*time.Second, func() bool { return len(next.got()) >= len(want) && strings.Contains(said.String(), line) })
		if got := next.got(); !slices.Equal(got, want) {
			t.Errorf("bluetoothd started again was asked %q, want %q\n%s", got, want, said.String())
		}
		return next
	}
	second := restart(first, append(slices.Clone(registered), "powered false"),
		"radios: after bluetoothd started again: Bluetooth off (the user turned it off)\n")
	hasAll(t, said.String(), "bluetooth: bluetoothd started again (:", "); agent and profiles registered with it\n")
	if st, err := r.state(); err != nil || st.Enabled {
		t.Errorf("Bluetooth the user turned off: on %v (%v)", st.Enabled, err)
	}

	// Left on, it stays as bluetoothd powers it; the selftest's old phone's
	// message server is published for both sides again.
	c.settings.BTOff = false
	r.mu.Lock()
	r.masServer = true
	r.mu.Unlock()
	said.mu.Lock()
	said.b.Reset()
	said.mu.Unlock()
	third := restart(second, append(slices.Clone(registered[:5]), `profile 1132 ""`), "agent and profiles registered with it\n")
	pumpFor(c, 200*time.Millisecond, func() bool { return false })
	if got := third.got(); len(got) != 6 || strings.Contains(said.String(), "radios:") {
		t.Errorf("Bluetooth left on: asked %q\n%s", got, said.String())
	}
}
