package shell

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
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
	"github.com/kario-os/kario/ui"
	"golang.org/x/sys/unix"
)

// fakeIwd is iwd 3.12 on the bus as the Shell sees it: one station and the
// networks in range, the networks it knows being the files in dir.
// Network.Connect answers as network.c and station.c do: success at once
// while the station is on its way to the network already; a request to
// the agent where iwd wants a secret (it knows no passphrase, or wants it
// again after a 4-way handshake that failed; an 802.1X file without the
// password), which is NoAgent without one and Aborted when the agent
// refuses; Failed for an attempt that failed, whatever failed (a WPA3
// network's wrong passphrase is turned down in its SAE authentication,
// which the kernel logs, and iwd does not want it again: station.c,
// station_connect_cb; mac80211's mlme.c). A network's
// settings are read from its file once and kept, from a Connect (or
// autoconnect) that loads them until an attempt ends or a request to the
// agent fails; a PSK network's NoAgent keeps them, and its file coming or
// going does not touch them (network.c: network_settings_load,
// network_connect_psk, network_disconnected, passphrase_callback,
// network_set_info). iwd drops the station off a network whose file is
// gone.
type fakeIwd struct {
	mu    sync.Mutex
	dir   string
	state string          // the station's State
	on    dbus.ObjectPath // and its ConnectedNetwork
	nets  map[dbus.ObjectPath]*fakeNet
	log   []string // the Shell's
	// exported is what the Shell put on the bus, exports how often; agent
	// is the agent registered ("" none), registered how often one was;
	// noAgents: iwd takes none.
	exported   map[dbus.ObjectPath]any
	exports    int
	agent      dbus.ObjectPath
	registered int
	noAgents   bool
	// disconnects: Station.Disconnect calls; powered: the Device's Powered
	// as the Shell set it, in order.
	disconnects int
	powered     []bool
	// scans: Station.Scan calls; ap: the station's ConnectedAccessPoint
	// while it is on a network ("" iwd names none).
	scans int
	ap    dbus.ObjectPath
	// kernel is the kernel's lines, as the journal has them.
	kernel []string
	// authing: the network whose attempt is still authenticating ("" none),
	// which iwd gives up for a Connect or a Disconnect with a
	// Deauthenticate; stale: the kernel kept the connection of an attempt
	// given up so (cfg80211's SME) and turns every connection down until
	// the device is powered off. home: the network iwd's autoconnect goes
	// to once the scan after power-up ends (scanning: it runs, no network
	// seen), unless a Disconnect turned autoconnect off first; nil, the
	// networks are there at once after power-up.
	authing  dbus.ObjectPath
	stale    bool
	home     *fakeNet
	scanning bool
	// rssi: the station diagnostics' RSSI on a network (dBm); 0, iwd
	// has no diagnostics.
	rssi int16
	// auto: the station's autoconnect (station_set_autoconnect), on for
	// a new station (iwd started, the device powered on) and from a
	// Connect that starts, off from Disconnect; own: the scans iwd made
	// by itself (periodic).
	auto bool
	own  int
	// joins: iwd's autoconnect joins a saved network in range by itself,
	// at a new station's quick scan and at its periodic scans (off, it
	// joins none: the tests before it). starts: the scans new stations
	// made as they came (newStation); gen: the station's, one more for
	// each new one. scanning (above) is also a new station's scan under
	// way, which hides no network.
	joins  bool
	starts int
	gen    int
	// ifname: the station's interface, wlan0 unless set ("lo" has an
	// address on any host). held: the network whose access point answers
	// no authentication (wifi-join-cut-in's hostapd, stopped): a Connect
	// sets out, and the kernel authenticates authAfter later (never when
	// negative), timing out after fakeAuthTime, when iwd answers Failed.
	ifname    string
	held      string
	authAfter time.Duration
	// apNet: the network of iwd's access point on a second device ("" no
	// such device), up when started; apHas: it has the phone's station;
	// misses: how many of the phone's leaves it misses (the
	// Deauthentication lost), keeping the station, whose next association
	// gets no 4-way handshake; apStarts: the starts after the first.
	apNet    string
	apUp     bool
	apHas    bool
	misses   int
	apStarts int
	// ends: the method on whose next call iwd ends before it answers
	// (Forget's handler removes the file first, as known_network_forget
	// does); off the bus, the call gets NoReply and every call after it
	// ServiceUnknown until systemd starts iwd again fakeBack later
	// (restart), under a unique name of its own (lives counts them).
	ends  string
	gone  bool
	lives int
}

// fakeBack: systemd starting iwd again after it ended.
const fakeBack = 300 * time.Millisecond

// fakeHeldBSS is the held network's access point's address; fakePhone the
// station's.
const (
	fakeHeldBSS = "02:00:00:00:02:00"
	fakePhone   = "02:00:00:00:00:00"
)

const fakeAPDev = dbus.ObjectPath("/net/connman/iwd/0/6")

// fakeAuthTime: mac80211's three tries at authentication, unanswered.
const fakeAuthTime = 300 * time.Millisecond

// fakeNet is a network in range: its type, its access point's passphrase
// (an 802.1X one's user password), what its next attempts come to and
// whether iwd wants the passphrase again. A try is "" (the passphrase
// decides), "assoc" (the access point turns the association down),
// "late" (Failed, though iwd's own next attempt, at once, gets there),
// "slow" (DHCP takes fakeSlow) or the name of an error iwd answers at
// once. settings is what iwd keeps of its file, while loaded. sae: the
// access point is WPA3's, and the status it answers a wrong passphrase's
// SAE Confirm with ("15" hostapd 2.11's, "1" older ones'); "" WPA2.
// manual: saved, iwd does not join it by itself (AutoConnect=false).
// away: out of range, iwd sees it not (saved, it stays known).
type fakeNet struct {
	name, typ, pass string
	tries           []string
	ask             bool
	settings        string
	loaded          bool
	sae             string
	manual          bool
	away            bool
}

// fakeBSS is the access points' address.
const fakeBSS = "64:64:4a:9c:30:8e"

// fakeAgent is an agent as iwd calls it.
type fakeAgent interface {
	RequestPassphrase(dbus.ObjectPath) (string, *dbus.Error)
	RequestPrivateKeyPassphrase(dbus.ObjectPath) (string, *dbus.Error)
	RequestUserNameAndPassword(dbus.ObjectPath) (string, string, *dbus.Error)
	RequestUserPassword(dbus.ObjectPath, string) (string, *dbus.Error)
}

const fakeDev = dbus.ObjectPath("/net/connman/iwd/0/5")

const (
	fakeStep = 20 * time.Millisecond
	fakeLate = 300 * time.Millisecond
	fakeSlow = 600 * time.Millisecond
	fakeScan = 100 * time.Millisecond
	// fakeFullScan is long enough for the Shell's first look at a new
	// station to see its scan under way on a loaded host.
	fakeFullScan = 300 * time.Millisecond
)

func newFakeIwd(t *testing.T, nets ...*fakeNet) (*fakeIwd, *iwdRadio) {
	t.Helper()
	f := &fakeIwd{dir: t.TempDir(), state: "disconnected", nets: map[dbus.ObjectPath]*fakeNet{}, auto: true}
	for _, n := range nets {
		f.nets[fakePath(n.name, n.typ)] = n
	}
	r := &iwdRadio{bus: f, dir: f.dir, joinTime: 2 * time.Second, logf: func(format string, v ...any) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.log = append(f.log, fmt.Sprintf(format, v...))
	}, journal: f.journal, klog: f.klog, sae: f.offersSAE}
	return f, r
}

func (f *fakeIwd) journal(time.Time) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.kernel)
}

// klog is openKmsg: the kernel's lines from now on.
func (f *fakeIwd) klog() (kernelTail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &fakeTail{f: f, at: len(f.kernel)}, nil
}

type fakeTail struct {
	f  *fakeIwd
	at int
}

func (t *fakeTail) next() []string {
	t.f.mu.Lock()
	defer t.f.mu.Unlock()
	lines := slices.Clone(t.f.kernel[t.at:])
	t.at = len(t.f.kernel)
	return lines
}

func (t *fakeTail) Close() error { return nil }

// offersSAE is bssSAE: the access point at fakeBSS is a WPA3 network's.
func (f *fakeIwd) offersSAE(ifname, bssid string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range f.nets {
		if n.sae != "" && ifname == "wlan0" && bssid == fakeBSS {
			return true
		}
	}
	return false
}

func fakePath(name, typ string) dbus.ObjectPath {
	return fakeDev + dbus.ObjectPath("/"+hex.EncodeToString([]byte(name))+"_"+typ)
}

// fakeKnown is n's KnownNetwork.
func fakeKnown(n *fakeNet) dbus.ObjectPath {
	return dbus.ObjectPath("/net/connman/iwd/" + hex.EncodeToString([]byte(n.name)) + "_" + n.typ)
}

// save has iwd know n with the passphrase pass.
func (f *fakeIwd) save(t *testing.T, n *fakeNet, pass string) {
	t.Helper()
	r := &iwdRadio{dir: f.dir}
	if err := os.WriteFile(r.file(n.name, n.typ), []byte("[Security]\nPassphrase="+pass+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeIwd) file(n *fakeNet) (string, bool) {
	b, err := os.ReadFile((&iwdRadio{dir: f.dir}).file(n.name, n.typ))
	return string(b), err == nil
}

// takes: whether n's access point takes what file says.
func (n *fakeNet) takes(file string) bool {
	switch n.typ {
	case "psk":
		return strings.HasPrefix(file, "[Security]\nPassphrase="+n.pass+"\n")
	case "8021x":
		return strings.Contains(file, "Phase2-Password="+n.pass+"\n")
	}
	return true
}

func (f *fakeIwd) station() (string, dbus.ObjectPath) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watch()
	return f.state, f.on
}

func (f *fakeIwd) watch() {
	if n := f.nets[f.on]; n != nil && n.typ != "open" {
		if _, ok := f.file(n); !ok {
			f.state, f.on = "disconnected", ""
			n.close()
		}
	}
}

// load is network_settings_load: what iwd keeps of n, else its file
// read now and kept.
func (f *fakeIwd) load(n *fakeNet) bool {
	if !n.loaded {
		n.settings, n.loaded = f.file(n)
	}
	return n.loaded
}

// close is network_settings_close.
func (n *fakeNet) close() { n.settings, n.loaded = "", false }

// request is iwd's request to the agent for a secret of the network at
// p, answered at once: NoAgent without an agent, Aborted with what iwd
// kept of n dropped when the agent refuses.
func (f *fakeIwd) request(p dbus.ObjectPath, n *fakeNet) error {
	if f.agent == "" {
		return fakeIwdErr("NoAgent")
	}
	var err *dbus.Error
	switch a, ok := f.exported[f.agent].(fakeAgent); {
	case !ok:
		err = dbus.NewError("org.freedesktop.DBus.Error.UnknownObject", nil)
	case n.typ == "psk":
		_, err = a.RequestPassphrase(p)
	default:
		_, err = a.RequestUserPassword(p, "")
	}
	if err == nil {
		return errors.New("fake iwd: the agent gave iwd a secret")
	}
	n.close()
	return fakeIwdErr("Aborted")
}

// register is AgentManager.RegisterAgent.
func (f *fakeIwd) register(at dbus.ObjectPath, args []any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var path dbus.ObjectPath
	if len(args) == 1 {
		path, _ = args[0].(dbus.ObjectPath)
	}
	switch {
	case at != "/net/connman/iwd" || path == "":
		return fmt.Errorf("fake iwd: RegisterAgent%v on %s", args, at)
	case f.noAgents:
		return dbus.NewError("org.freedesktop.DBus.Error.AccessDenied", []any{"Rejected send message"})
	case f.agent != "":
		return fakeIwdErr("AlreadyExists")
	}
	f.agent = path
	f.registered++
	return nil
}

// forget is KnownNetwork.Forget at k: the file goes.
func (f *fakeIwd) forget(k dbus.ObjectPath) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range f.nets {
		if fakeKnown(n) == k {
			if err := os.Remove((&iwdRadio{dir: f.dir}).file(n.name, n.typ)); err != nil {
				return fakeIwdErr("NotFound")
			}
			f.watch()
			return nil
		}
	}
	return fakeIwdErr("NotFound")
}

// disconnect is Station.Disconnect on the device at dev: the station
// leaves its network, whose settings iwd drops.
func (f *fakeIwd) disconnect(dev dbus.ObjectPath) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if dev != fakeDev {
		return fakeIwdErr("NotFound")
	}
	f.disconnects++
	f.auto = false
	f.cut()
	f.leave()
	return nil
}

// cut is iwd giving up an attempt still authenticating, which the
// kernel keeps (mac80211 logs it).
func (f *fakeIwd) cut() {
	if f.authing != "" && f.on == f.authing {
		f.kernel = append(f.kernel, "wlan0: aborting authentication with "+fakeBSS+" by local choice (Reason: 3=DEAUTH_LEAVING)")
		f.stale = true
		f.leave()
	}
	f.authing = ""
}

// power is the device at dev's Powered set to on; off, it leaves the
// network and the kernel drops what it kept; on, the station is a new
// one, which with a home scans and then autoconnects to it.
func (f *fakeIwd) power(dev dbus.ObjectPath, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if dev != fakeDev {
		return fakeIwdErr("NotFound")
	}
	f.powered = append(f.powered, on)
	if !on {
		f.authing, f.stale = "", false
		f.leave()
		f.gen++
		f.scanning = false
		return nil
	}
	f.auto = true
	if f.home == nil {
		f.newStation()
		return nil
	}
	f.gen++
	f.scanning = true
	time.AfterFunc(fakeScan, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.scanning = false
		if f.auto && f.state == "disconnected" {
			f.authenticating(f.home)
		}
	})
	return nil
}

// newStation is the new station's start (station_create): a quick scan
// of the saved networks' channels, which joins one in range where iwd
// joins by itself, else a full scan at once (autoconnect_full's first
// periodic scan); Scanning while they run.
func (f *fakeIwd) newStation() {
	f.gen++
	g := f.gen
	f.starts++
	f.scanning = true
	time.AfterFunc(fakeStep, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.gen != g {
			return
		}
		if n := f.inRange(); n != nil && f.auto && f.state == "disconnected" {
			f.scanning = false
			f.goTo(n, fakeStep)
			return
		}
		f.starts++
		time.AfterFunc(fakeFullScan, func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.gen == g {
				f.scanning = false
			}
		})
	})
}

// inRange is the saved network in range iwd joins by itself, if it does.
func (f *fakeIwd) inRange() *fakeNet {
	for _, n := range f.nets {
		if _, saved := f.file(n); f.joins && saved && !n.manual && !n.away {
			return n
		}
	}
	return nil
}

// autoconnectAuth has the station on its way to n on its own, still
// authenticating when the Shell's Connect comes.
func (f *fakeIwd) autoconnectAuth(n *fakeNet) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authenticating(n)
}

func (f *fakeIwd) authenticating(n *fakeNet) {
	p := fakePath(n.name, n.typ)
	f.load(n)
	f.state, f.on, f.authing = "connecting", p, p
}

// periodic is iwd's periodic scan timer running out in a wake: a scan of
// its own while it autoconnects on no network.
func (f *fakeIwd) periodic() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.auto && f.state == "disconnected" {
		f.own++
		if n := f.inRange(); n != nil {
			f.goTo(n, fakeStep)
		}
	}
}

func (f *fakeIwd) leave() {
	if n := f.nets[f.on]; n != nil {
		n.close()
		if n.name == f.apNet && f.state == "connected" {
			if f.misses > 0 {
				f.misses--
			} else {
				f.apHas = false
			}
		}
	}
	f.state, f.on = "disconnected", ""
}

// restart is iwd started again: no agent, nothing kept of the networks,
// a new station.
func (f *fakeIwd) restart() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.agent, f.state, f.on, f.auto = "", "disconnected", "", true
	for _, n := range f.nets {
		n.close()
		n.ask = false
	}
	f.newStation()
}

func (f *fakeIwd) Export(v any, path dbus.ObjectPath, iface string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if iface != iwdName+".Agent" {
		return fmt.Errorf("fake iwd: the Shell exports %s", iface)
	}
	if f.exported == nil {
		f.exported = map[dbus.ObjectPath]any{}
	}
	f.exported[path] = v
	f.exports++
	return nil
}

func (f *fakeIwd) objects() map[dbus.ObjectPath]map[string]map[string]dbus.Variant {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watch()
	sta := map[string]dbus.Variant{"State": dbus.MakeVariant(f.state), "Scanning": dbus.MakeVariant(f.scanning)}
	if f.on != "" {
		sta["ConnectedNetwork"] = dbus.MakeVariant(f.on)
		if f.ap != "" {
			sta["ConnectedAccessPoint"] = dbus.MakeVariant(f.ap)
		}
	}
	o := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{fakeDev: {
		iwdDevice: {"Name": dbus.MakeVariant(cmp.Or(f.ifname, "wlan0")), "Powered": dbus.MakeVariant(true), "Mode": dbus.MakeVariant("station"),
			"Address": dbus.MakeVariant(fakePhone)},
		iwdSta: sta,
	}}
	if f.apNet != "" {
		o[fakeAPDev] = map[string]map[string]dbus.Variant{
			iwdDevice: {"Name": dbus.MakeVariant("wlan1"), "Powered": dbus.MakeVariant(true), "Mode": dbus.MakeVariant("ap")},
			iwdAP:     {"Started": dbus.MakeVariant(f.apUp), "Name": dbus.MakeVariant(f.apNet)},
		}
	}
	for p, n := range f.nets {
		props := map[string]dbus.Variant{
			"Name": dbus.MakeVariant(n.name), "Type": dbus.MakeVariant(n.typ), "Device": dbus.MakeVariant(fakeDev),
			"Connected": dbus.MakeVariant(f.on == p && f.state == "connected"),
		}
		if _, ok := f.file(n); ok {
			k := fakeKnown(n)
			props["KnownNetwork"] = dbus.MakeVariant(k)
			o[k] = map[string]map[string]dbus.Variant{iwdKnown: {"Name": dbus.MakeVariant(n.name), "Type": dbus.MakeVariant(n.typ),
				"AutoConnect": dbus.MakeVariant(!n.manual)}}
		}
		if !n.away && !(f.scanning && f.home != nil) {
			o[p] = map[string]map[string]dbus.Variant{iwdNet: props}
		}
	}
	return o
}

// fakeIwdErr is iwd's error reply, with its text (src/dbus.c).
func fakeIwdErr(name string) error {
	text, ok := map[string]string{
		"Failed": "Operation failed", "Aborted": "Operation aborted", "NoAgent": "No Agent registered",
		"InProgress": "Operation already in progress", "NotSupported": "Operation not supported",
		"NotAvailable": "Operation not available", "NotConfigured": "Not configured",
		"InvalidFormat": "Argument format is invalid", "NotFound": "Object not found",
		"ServiceSetOverlap": "Service set overlap", "AlreadyProvisioned": "Already provisioned",
		"NotHidden": "Not hidden", "Busy": "Operation already in progress", "Timeout": "Operation timeout",
		"AlreadyExists": "Object already exists",
	}[name]
	if !ok {
		panic("fake iwd: no error " + name)
	}
	return dbus.Error{Name: iwdName + "." + name, Body: []any{text}}
}

// connect is Network.Connect on p. An attempt that starts gives up one
// still authenticating (cut); the kernel turns it down at once while it
// keeps one given up so, which iwd answers Failed (netdev.c,
// netdev_cmd_connect_cb; station.c, station_connect_cb).
func (f *fakeIwd) connect(ctx context.Context, p dbus.ObjectPath) error {
	f.mu.Lock()
	f.watch()
	n := f.nets[p]
	if f.scanning && f.home != nil {
		f.mu.Unlock()
		return dbus.Error{Name: "org.freedesktop.DBus.Error.UnknownObject", Body: []any{"no object " + string(p)}}
	}
	if f.on == p && f.state != "disconnected" {
		f.mu.Unlock()
		return nil
	}
	switch n.typ {
	case "psk":
		if !f.load(n) {
			n.loaded, n.ask = true, true
		} else if !n.ask {
			n.ask = !strings.HasPrefix(n.settings, "[Security]\nPassphrase=")
		}
		if n.ask {
			n.ask = false
			err := f.request(p, n)
			f.mu.Unlock()
			return err
		}
	case "8021x":
		if !f.load(n) {
			f.mu.Unlock()
			return fakeIwdErr("NotConfigured")
		}
		if !strings.Contains(n.settings, "Phase2-Password=") {
			err := f.request(p, n)
			n.close()
			f.mu.Unlock()
			return err
		}
	}
	file := n.settings
	f.cut()
	if f.stale {
		n.close()
		f.mu.Unlock()
		return fakeIwdErr("Failed")
	}
	if n.name == f.held {
		return f.setOut(ctx, p)
	}
	try := ""
	if len(n.tries) > 0 {
		try, n.tries = n.tries[0], n.tries[1:]
	}
	took := fakeStep
	switch try {
	case "", "assoc", "late":
	case "slow":
		took = fakeSlow
	default:
		f.mu.Unlock()
		return fakeIwdErr(try)
	}
	f.state, f.on, f.auto = "connecting", p, true
	f.mu.Unlock()
	done := make(chan error, 1)
	time.AfterFunc(took, func() { done <- f.end(p, n, try, file) })
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// end ends a Connect's attempt on p with the settings file iwd had.
func (f *fakeIwd) end(p dbus.ObjectPath, n *fakeNet, try, file string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case try == "late":
		time.AfterFunc(fakeLate, func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.on == p {
				f.state = "connected"
			}
		})
		return fakeIwdErr("Failed")
	case try == "assoc":
	case !n.takes(file) && n.sae != "":
		f.kernel = append(f.kernel, "wlan0: "+fakeBSS+" denied authentication (status "+n.sae+")")
	case !n.takes(file):
		n.ask = n.typ == "psk"
	case n.name == f.apNet && f.apHas:
		f.apHas, n.ask = false, true
	default:
		f.state = "connected"
		f.apHas = f.apHas || n.name == f.apNet
		return nil
	}
	f.state, f.on = "disconnected", ""
	n.close()
	return fakeIwdErr("Failed")
}

// setOut is a Connect to the held network, with f.mu held: iwd says
// connecting at once, the kernel authenticating authAfter later; Failed
// once that times out (or, never authenticating, after fakeAuthTime),
// Aborted when another attempt or a Disconnect took the station first.
func (f *fakeIwd) setOut(ctx context.Context, p dbus.ObjectPath) error {
	f.state, f.on, f.auto = "connecting", p, true
	failed := false
	after := func(d time.Duration, do func()) {
		time.AfterFunc(d, func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.on == p && f.state == "connecting" {
				do()
			}
		})
	}
	fail := func() {
		failed, f.authing = true, ""
		f.leave()
	}
	if f.authAfter < 0 {
		after(fakeAuthTime, fail)
	} else {
		after(f.authAfter, func() {
			f.authing = p
			f.kernel = append(f.kernel, "wlan0: authenticate with "+fakeHeldBSS+" (local address="+fakePhone+")",
				"wlan0: send auth to "+fakeHeldBSS+" (try 1/3)")
			after(fakeAuthTime, func() {
				if f.authing == p {
					f.kernel = append(f.kernel, "wlan0: authentication with "+fakeHeldBSS+" timed out")
					fail()
				}
			})
		})
	}
	f.mu.Unlock()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(fakeStep):
		}
		f.mu.Lock()
		on, gave := f.on == p && f.state == "connecting", failed
		f.mu.Unlock()
		switch {
		case gave:
			return fakeIwdErr("Failed")
		case !on:
			return fakeIwdErr("Aborted")
		}
	}
}

// autoconnect has the station on its way to n on its own, as iwd goes to
// the networks it knows; it gets there after d if the passphrase is
// right. Its failure, unlike a Connect's, leaves no wish for the
// passphrase.
func (f *fakeIwd) autoconnect(n *fakeNet, d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.goTo(n, d)
}

// goTo is autoconnect with f.mu held.
func (f *fakeIwd) goTo(n *fakeNet, d time.Duration) {
	p := fakePath(n.name, n.typ)
	f.load(n)
	file := n.settings
	f.state, f.on = "connecting", p
	time.AfterFunc(d, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.on != p {
			return
		}
		if n.takes(file) {
			f.state = "connected"
		} else {
			f.state, f.on = "disconnected", ""
			n.close()
		}
	})
}

func (f *fakeIwd) Object(dest string, path dbus.ObjectPath) dbus.BusObject {
	return &fakeIwdObj{f: f, dest: dest, path: path}
}

type fakeIwdObj struct {
	f    *fakeIwd
	dest string
	path dbus.ObjectPath
}

func (o *fakeIwdObj) CallWithContext(ctx context.Context, method string, flags dbus.Flags, args ...any) *dbus.Call {
	if o.dest == "org.freedesktop.DBus" {
		if method == "org.freedesktop.DBus.GetNameOwner" && len(args) == 1 && args[0] == iwdName {
			return o.f.owner()
		}
		return &dbus.Call{Err: fmt.Errorf("fake bus: no %s", method)}
	}
	if err := o.f.ending(method, o.path); err != nil {
		return &dbus.Call{Err: err}
	}
	switch method {
	case "org.freedesktop.DBus.ObjectManager.GetManagedObjects":
		return &dbus.Call{Body: []any{o.f.objects()}}
	case iwdNet + ".Connect":
		return &dbus.Call{Err: o.f.connect(ctx, o.path)}
	case iwdName + ".AgentManager.RegisterAgent":
		return &dbus.Call{Err: o.f.register(o.path, args)}
	case iwdKnown + ".Forget":
		return &dbus.Call{Err: o.f.forget(o.path)}
	case iwdSta + ".Disconnect":
		return &dbus.Call{Err: o.f.disconnect(o.path)}
	case iwdSta + ".Scan":
		o.f.mu.Lock()
		defer o.f.mu.Unlock()
		o.f.scans++
		return &dbus.Call{}
	case iwdStaDiag + ".GetDiagnostics":
		o.f.mu.Lock()
		defer o.f.mu.Unlock()
		if o.f.rssi == 0 || o.f.state != "connected" {
			return &dbus.Call{Err: fmt.Errorf("fake iwd: no %s", method)}
		}
		return &dbus.Call{Body: []any{map[string]dbus.Variant{"RSSI": dbus.MakeVariant(o.f.rssi), "Frequency": dbus.MakeVariant(uint32(5200))}}}
	case iwdSta + ".GetOrderedNetworks":
		var ordered []struct {
			Path   dbus.ObjectPath
			Signal int16
		}
		for p := range o.f.objects() {
			if strings.HasPrefix(string(p), string(fakeDev)+"/") {
				ordered = append(ordered, struct {
					Path   dbus.ObjectPath
					Signal int16
				}{p, -5500})
			}
		}
		return &dbus.Call{Body: []any{ordered}}
	case "org.freedesktop.DBus.Properties.Set":
		if len(args) == 3 && args[0] == iwdDevice && args[1] == "Powered" {
			if v, ok := args[2].(dbus.Variant); ok {
				if on, ok := v.Value().(bool); ok {
					return &dbus.Call{Err: o.f.power(o.path, on)}
				}
			}
		}
		if len(args) == 3 && args[0] == iwdDevice && args[1] == "Mode" && o.path == fakeAPDev {
			return &dbus.Call{}
		}
	case iwdAPDiag + ".GetDiagnostics", iwdAP + ".Stop", iwdAP + ".Start", iwdAP + ".StartProfile":
		return o.f.accessPoint(o.path, method, args)
	}
	return &dbus.Call{Err: fmt.Errorf("fake iwd: no %s", method)}
}

// owner is the bus's GetNameOwner of iwd's name.
func (f *fakeIwd) owner() *dbus.Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gone {
		return &dbus.Call{Err: dbus.Error{Name: "org.freedesktop.DBus.Error.NameHasNoOwner",
			Body: []any{"Could not get owner of name '" + iwdName + "': no such name"}}}
	}
	return &dbus.Call{Body: []any{fmt.Sprintf(":1.%d", 40+f.lives)}}
}

// ending is a call of method on path as the bus delivers it: none while
// iwd is off the bus; iwd ending on it, the bus's NoReply.
func (f *fakeIwd) ending(method string, path dbus.ObjectPath) error {
	f.mu.Lock()
	gone, ends := f.gone, f.ends != "" && strings.HasSuffix(method, "."+f.ends)
	if ends {
		f.ends, f.gone = "", true
	}
	f.mu.Unlock()
	switch {
	case gone:
		return dbus.Error{Name: "org.freedesktop.DBus.Error.ServiceUnknown",
			Body: []any{"The name " + iwdName + " was not provided by any .service files"}}
	case !ends:
		return nil
	}
	if method == iwdKnown+".Forget" {
		_ = f.forget(path)
	}
	time.AfterFunc(fakeBack, func() {
		f.restart()
		f.mu.Lock()
		f.gone = false
		f.lives++
		f.mu.Unlock()
	})
	return dbus.Error{Name: "org.freedesktop.DBus.Error.NoReply", Body: []any{"Message recipient disconnected from message bus without replying"}}
}

// accessPoint is a call on iwd's access point: the stations it has
// (GetDiagnostics, only while started); Stop drops them all.
func (f *fakeIwd) accessPoint(dev dbus.ObjectPath, method string, args []any) *dbus.Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	if dev != fakeAPDev || f.apNet == "" {
		return &dbus.Call{Err: fakeIwdErr("NotFound")}
	}
	switch method {
	case iwdAP + ".Stop":
		f.apUp, f.apHas = false, false
	case iwdAP + ".Start", iwdAP + ".StartProfile":
		if len(args) > 0 && args[0] == f.apNet && !f.apUp {
			f.apUp = true
			f.apStarts++
		}
	case iwdAPDiag + ".GetDiagnostics":
		if !f.apUp {
			return &dbus.Call{Err: fmt.Errorf("fake iwd: no %s on a stopped access point", method)}
		}
		stas := []map[string]dbus.Variant{}
		if f.apHas {
			stas = append(stas, map[string]dbus.Variant{"Address": dbus.MakeVariant(fakePhone)})
		}
		return &dbus.Call{Body: []any{stas}}
	}
	return &dbus.Call{}
}

func (o *fakeIwdObj) Call(method string, flags dbus.Flags, args ...any) *dbus.Call {
	return o.CallWithContext(context.Background(), method, flags, args...)
}
func (o *fakeIwdObj) Go(method string, flags dbus.Flags, ch chan *dbus.Call, args ...any) *dbus.Call {
	return o.Call(method, flags, args...)
}
func (o *fakeIwdObj) GoWithContext(ctx context.Context, method string, flags dbus.Flags, ch chan *dbus.Call, args ...any) *dbus.Call {
	return o.CallWithContext(ctx, method, flags, args...)
}
func (o *fakeIwdObj) AddMatchSignal(string, string, ...dbus.MatchOption) *dbus.Call {
	return &dbus.Call{}
}
func (o *fakeIwdObj) RemoveMatchSignal(string, string, ...dbus.MatchOption) *dbus.Call {
	return &dbus.Call{}
}
func (o *fakeIwdObj) GetProperty(string) (dbus.Variant, error) {
	return dbus.Variant{}, fmt.Errorf("fake iwd: no properties")
}
func (o *fakeIwdObj) StoreProperty(string, any) error { return fmt.Errorf("fake iwd: no properties") }
func (o *fakeIwdObj) SetProperty(string, any) error   { return fmt.Errorf("fake iwd: no properties") }
func (o *fakeIwdObj) Destination() string             { return o.dest }
func (o *fakeIwdObj) Path() dbus.ObjectPath           { return o.path }

const fakePass = "kario-5678"

// wrong: what is off about err, wanted to say want (English; "" nil).
func wrong(err error, want string, a ...any) string {
	got := ""
	if err != nil {
		got = err.Error()
	}
	if want != "" {
		want = tr.T(want, a...)
	}
	if got == want {
		return ""
	}
	return fmt.Sprintf("%q, want %q", got, want)
}

// TestIwdConnect: the user joins Kario-Test (WPA2, fakePass) from the
// Settings list, with the passphrase typed or the one iwd has; what iwd
// does is in the tries.
func TestIwdConnect(t *testing.T) {
	for _, c := range []struct {
		name  string
		tries []string
		known string // the passphrase iwd has already
		ask   bool   // iwd wants the passphrase again from an earlier Connect
		give  string // the passphrase typed
		short bool   // the Shell waits less than DHCP takes
		none  bool   // iwd takes no agent from the Shell
		sae   string // a WPA3 network's (fakeNet.sae)
		want  string // the error, "" none
		on    bool   // the station on Kario-Test
		kept  bool   // iwd knows Kario-Test afterwards
		log   string // a line of the Shell's log
	}{
		{name: "right passphrase", give: fakePass, on: true, kept: true},
		{name: "wrong passphrase", give: "kario-0000", want: "Connection failed: wrong passphrase",
			log: `wifi: joining "Kario-Test": iwd answered Aborted (it asked the agent for a secret), the station is disconnected`},
		{name: "wrong passphrase, iwd taking no agent", none: true, give: "kario-0000", want: "Connection failed: wrong passphrase",
			log: `wifi: joining "Kario-Test": iwd answered NoAgent, the station is disconnected`},
		{name: "Failed, the station getting there anyway (report 009 5.3)", tries: []string{"late"}, give: fakePass, on: true, kept: true,
			log: `wifi: joined "Kario-Test", though iwd answered Failed`},
		{name: "one association turned down", tries: []string{"assoc"}, give: fakePass, on: true, kept: true},
		{name: "every association turned down", tries: []string{"assoc", "assoc"}, give: fakePass, want: "Connection failed; try again"},
		{name: "iwd wants the passphrase from before", ask: true, give: fakePass, on: true, kept: true},
		{name: "known", known: fakePass, on: true, kept: true},
		{name: "known, the router's passphrase changed", known: "kario-1111", want: ui.ErrNeedPassphrase, kept: true},
		{name: "known, iwd wants the passphrase again", known: fakePass, ask: true, want: ui.ErrNeedPassphrase, kept: true},
		{name: "known, a new passphrase", known: "kario-1111", give: fakePass, on: true, kept: true},
		{name: "known, a new wrong passphrase", known: "kario-1111", give: "kario-0000", want: "Connection failed: wrong passphrase"},
		{name: "DHCP slower than the Shell waits", tries: []string{"slow"}, give: fakePass, short: true,
			want: "Connection failed: the network did not answer in time", on: true, kept: true,
			log: `wifi: joining "Kario-Test": iwd answered context deadline exceeded, the station is connecting`},
		{name: "Aborted", tries: []string{"Aborted"}, give: fakePass, want: "The connection was interrupted"},
		{name: "known, Aborted", tries: []string{"Aborted"}, known: fakePass, want: "The connection was interrupted", kept: true},
		{name: "busy", tries: []string{"InProgress"}, give: fakePass, want: "Wi-Fi is busy with another connection; try again shortly"},
		{name: "not supported", tries: []string{"NotSupported"}, give: fakePass, want: "This phone cannot join this network: its security is not supported"},
		{name: "unknown, no passphrase", want: ui.ErrNeedPassphrase},
		{name: "passphrase too short", give: "kario", want: "The passphrase is 8 to 63 characters"},
		{name: "passphrase with a control character", give: "kario\x015678", want: "The password takes letters, digits and symbols only"},
		{name: "WPA3, right passphrase", sae: "15", give: fakePass, on: true, kept: true},
		{name: "WPA3, wrong passphrase (hostapd 2.11)", sae: "15", give: "kario-0000", want: "Connection failed: wrong passphrase",
			log: "wifi: joining \"Kario-Test\": iwd's and the kernel's lines of the attempt:\n  wlan0: <mac> denied authentication (status 15)\n  wlan0: <mac> denied authentication (status 15)"},
		{name: "WPA3, wrong passphrase (hostapd 2.10)", sae: "1", give: "kario-0000", want: "Connection failed: wrong passphrase"},
		{name: "WPA3 known, the router's passphrase changed", sae: "15", known: "kario-1111", want: ui.ErrNeedPassphrase, kept: true},
		{name: "WPA3 known, a new wrong passphrase", sae: "1", known: "kario-1111", give: "kario-0000", want: "Connection failed: wrong passphrase"},
		{name: "WPA3, every association turned down", sae: "15", tries: []string{"assoc", "assoc"}, give: fakePass, want: "Connection failed; try again"},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := &fakeNet{name: "Kario-Test", typ: "psk", pass: fakePass, tries: c.tries, ask: c.ask, sae: c.sae}
			f, r := newFakeIwd(t, n)
			f.noAgents = c.none
			if c.known != "" {
				f.save(t, n, c.known)
			}
			if c.short {
				r.joinTime = fakeSlow / 2
			}
			if w := wrong(r.connect("Kario-Test", ui.WifiArgs{SSID: "Kario-Test", Passphrase: c.give}), c.want); w != "" {
				t.Errorf("connect: %s", w)
			}
			if c.short {
				time.Sleep(fakeSlow)
			}
			if state, at := f.station(); (state == "connected" && at == fakePath("Kario-Test", "psk")) != c.on {
				t.Errorf("station %s on %q, want on Kario-Test %v", state, at, c.on)
			}
			if _, kept := f.file(n); kept != c.kept {
				t.Errorf("iwd knows Kario-Test %v, want %v", kept, c.kept)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if c.log != "" && !slices.Contains(f.log, c.log) {
				t.Errorf("log %q, want %q", f.log, c.log)
			}
		})
	}
}

// report011Auth is the journal of a join of report 011's 5 GHz network:
// the access point never answered the Auth frames.
var report011Auth = []string{
	"connect-info, ssid: Kario-Test, bss: 64:64:4a:9c:30:8e, signal: -34, load: 0/255",
	"event: connect-info, ssid: Kario-Test, bss: 64:64:4a:9c:30:8e, signal: -34, load: 0/255",
	"event: state, old: autoconnect_full, new: connecting",
	"wlan0: authenticate with 64:64:4a:9c:30:8e (local address=02:11:22:33:44:55)",
	"wlan0: send auth to 64:64:4a:9c:30:8e (try 1/3)",
	"wlan0: send auth to 64:64:4a:9c:30:8e (try 2/3)",
	"wlan0: send auth to 64:64:4a:9c:30:8e (try 3/3)",
	"wlan0: authentication with 64:64:4a:9c:30:8e timed out",
	"event: connect-timeout, reason: 2",
	"event: connect-failed, status: 1",
	"nci: nci_start_poll: unable to start poll, since poll is already active",
}

// TestIwdJoinCause: a join that failed before the passphrase was checked
// says which 802.11 step failed, from iwd's and the kernel's log of the
// attempt (report 011: 5 GHz, "Connection failed; try again" before).
func TestIwdJoinCause(t *testing.T) {
	for _, c := range []struct {
		name    string
		journal []string
		sae     bool // the access point offers WPA3
		want    string
		status  string // the 802.11 status in want
		log     string
	}{
		{name: "authentication timed out (report 011)", journal: report011Auth,
			want: "Connection failed: the access point did not answer the phone (802.11 authentication timed out)",
			log:  "  wlan0: authentication with <mac> timed out"},
		{name: "association timed out", journal: []string{"wlan0: associate with 64:64:4a:9c:30:8e (try 3/3)", "wlan0: association with 64:64:4a:9c:30:8e timed out"},
			want: "Connection failed: the access point did not answer the phone (802.11 association timed out)"},
		{name: "association turned down", journal: []string{"wlan0: RX AssocResp from 64:64:4a:9c:30:8e (capab=0x1431 status=17 aid=0)", "wlan0: 64:64:4a:9c:30:8e denied association (code=17)"},
			want: "Connection failed: the access point turned the phone away (802.11 status %s)", status: "17", log: "  wlan0: <mac> denied association (code=17)"},
		{name: "authentication turned down", journal: []string{"wlan0: 64:64:4a:9c:30:8e denied authentication (status 77)"},
			want: "Connection failed: the access point turned the phone away (802.11 status %s)", status: "77"},
		{name: "a timeout, then an association that answered", journal: append(slices.Clone(report011Auth), "wlan0: RX AssocResp from 64:64:4a:9c:30:8e (capab=0x1431 status=0 aid=3)", "wlan0: associated"),
			want: "Connection failed: the access point did not answer the phone (802.11 authentication timed out)"},
		{name: "nothing said", journal: []string{"event: connect-failed, status: 1"}, want: "Connection failed; try again"},
		{name: "WPA3 Confirm turned down (hostapd 2.11)", journal: []string{"wlan0: authenticate with 64:64:4a:9c:30:8e (local address=02:11:22:33:44:55)",
			"wlan0: send auth to 64:64:4a:9c:30:8e (try 1/3)", "wlan0: 64:64:4a:9c:30:8e denied authentication (status 15)", "event: connect-failed, status: 15"},
			sae: true, want: "Connection failed: wrong passphrase"},
		{name: "WPA3 Confirm turned down (hostapd 2.10)", journal: []string{"wlan0: 64:64:4a:9c:30:8e denied authentication (status 1)"},
			sae: true, want: "Connection failed: wrong passphrase"},
		{name: "status 1 from an access point without WPA3", journal: []string{"wlan0: 64:64:4a:9c:30:8e denied authentication (status 1)"},
			want: "Connection failed: the access point turned the phone away (802.11 status %s)", status: "1"},
		{name: "status 1 from another access point", journal: []string{"wlan0: 02:00:00:00:01:00 denied authentication (status 1)"},
			sae: true, want: "Connection failed: the access point turned the phone away (802.11 status %s)", status: "1"},
		{name: "WPA3 turned down, then a timeout", journal: append([]string{"wlan0: 64:64:4a:9c:30:8e denied authentication (status 15)"}, report011Auth...),
			sae: true, want: "Connection failed: the access point did not answer the phone (802.11 authentication timed out)"},
		{name: "a timeout, then WPA3 turned down", journal: append(slices.Clone(report011Auth), "wlan0: 64:64:4a:9c:30:8e denied authentication (status 15)"),
			want: "Connection failed: wrong passphrase"},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := &fakeNet{name: "Kario-Test", typ: "psk", pass: fakePass, tries: []string{"assoc", "assoc"}}
			if c.sae {
				n.sae = "1"
			}
			f, r := newFakeIwd(t, n)
			var since time.Time
			r.journal = func(s time.Time) []string { since = s; return c.journal }
			start := time.Now()
			var a []any
			if c.status != "" {
				a = []any{c.status}
			}
			if w := wrong(r.connect("Kario-Test", ui.WifiArgs{SSID: "Kario-Test", Passphrase: fakePass}), c.want, a...); w != "" {
				t.Errorf("connect: %s", w)
			}
			if since.IsZero() || since.After(start) {
				t.Errorf("journal since %v, want before the join (%v)", since, start)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			all := strings.Join(f.log, "\n")
			if c.log != "" && !strings.Contains(all, c.log) {
				t.Errorf("log %q, want a line %q", f.log, c.log)
			}
			if macAddr.MatchString(all) {
				t.Errorf("log %q has an address", f.log)
			}
			if strings.Contains(all, "nci_start_poll") {
				t.Errorf("log %q has a line not of the attempt", f.log)
			}
		})
	}
}

// TestIwdConnectAgain: a passphrase turned down, then the right one, as
// the passphrase screen goes: iwd reads the right one's file, not what it
// kept of the wrong one (report 009 item 024, real iwd on the emulator).
// A step is the passphrase typed ("" none), "forget" (Settings forgets
// the network) or "restart" (iwd starts again, without the agent).
func TestIwdConnectAgain(t *testing.T) {
	type step struct{ give, want string }
	for _, c := range []struct {
		name       string
		known      string // the passphrase iwd has already
		sae        string // a WPA3 network's (fakeNet.sae)
		steps      []step
		registered int // the agent's registrations with iwd
	}{
		{name: "a new network", registered: 1, steps: []step{
			{"kario-0000", "Connection failed: wrong passphrase"}, {fakePass, ""}}},
		{name: "a new network, wrong twice", registered: 1, steps: []step{
			{"kario-0000", "Connection failed: wrong passphrase"}, {"kario-1111", "Connection failed: wrong passphrase"}, {fakePass, ""}}},
		{name: "the router's passphrase changed", known: "kario-1111", registered: 1, steps: []step{
			{"", ui.ErrNeedPassphrase}, {fakePass, ""}}},
		{name: "the router's passphrase changed, the network forgotten", known: "kario-1111", registered: 1, steps: []step{
			{"", ui.ErrNeedPassphrase}, {"forget", ""}, {fakePass, ""}}},
		{name: "iwd restarted", registered: 2, steps: []step{
			{"kario-0000", "Connection failed: wrong passphrase"}, {"restart", ""},
			{"kario-0000", "Connection failed: wrong passphrase"}, {fakePass, ""}}},
		{name: "WPA3, a new network", sae: "15", registered: 1, steps: []step{
			{"kario-0000", "Connection failed: wrong passphrase"}, {"kario-1111", "Connection failed: wrong passphrase"}, {fakePass, ""}}},
		{name: "WPA3, the router's passphrase changed", sae: "1", known: "kario-1111", registered: 1, steps: []step{
			{"", ui.ErrNeedPassphrase}, {fakePass, ""}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := &fakeNet{name: "Kario-Test", typ: "psk", pass: fakePass, sae: c.sae}
			f, r := newFakeIwd(t, n)
			if c.known != "" {
				f.save(t, n, c.known)
			}
			for _, s := range c.steps {
				var err error
				switch s.give {
				case "forget":
					err = r.forget("Kario-Test")
				case "restart":
					f.restart()
				default:
					err = r.connect("Kario-Test", ui.WifiArgs{SSID: "Kario-Test", Passphrase: s.give})
				}
				if w := wrong(err, s.want); w != "" {
					t.Fatalf("%s: %s", s.give, w)
				}
			}
			if state, _ := f.station(); state != "connected" {
				t.Errorf("station %s", state)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, l := range f.log {
				if strings.Contains(l, "kario-0000") || strings.Contains(l, "kario-1111") || strings.Contains(l, fakePass) {
					t.Errorf("a passphrase in the log: %s", l)
				}
			}
			if want := `wifi: joining "Kario-Test": iwd answered Failed, the station is disconnected`; len(f.log) == 0 || f.log[0] != want {
				t.Errorf("log %q, want first %q", f.log, want)
			}
			if f.exports != 1 || f.registered != c.registered {
				t.Errorf("the agent exported %d times, registered %d, want once and %d", f.exports, f.registered, c.registered)
			}
		})
	}
}

// TestIwdAgent: the Shell's agent gives iwd no secret, whatever it asks.
func TestIwdAgent(t *testing.T) {
	n := &fakeNet{name: "Kario-Test", typ: "psk", pass: fakePass}
	f, r := newFakeIwd(t, n)
	if err := r.connect("Kario-Test", ui.WifiArgs{SSID: "Kario-Test", Passphrase: fakePass}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	at := f.agent
	a, ok := f.exported[at].(fakeAgent)
	f.mu.Unlock()
	if !ok {
		t.Fatalf("no agent registered with iwd (%q)", at)
	}
	p := fakePath(n.name, n.typ)
	canceled := func(what string, secret string, err *dbus.Error) {
		if secret != "" || err == nil || err.Name != iwdName+".Agent.Error.Canceled" {
			t.Errorf("%s: %q, %v; want none, Canceled", what, secret, err)
		}
	}
	s, err := a.RequestPassphrase(p)
	canceled("RequestPassphrase", s, err)
	s, err = a.RequestPrivateKeyPassphrase(p)
	canceled("RequestPrivateKeyPassphrase", s, err)
	u, s, err := a.RequestUserNameAndPassword(p)
	canceled("RequestUserNameAndPassword", u+s, err)
	s, err = a.RequestUserPassword(p, "ada@example.org")
	canceled("RequestUserPassword", s, err)
}

// TestIwdConnectAutoconnect: the user joins a known network iwd is on its
// way to already; Connect comes back at once, before the station got
// there or not.
func TestIwdConnectAutoconnect(t *testing.T) {
	for _, c := range []struct {
		name, known, want string
	}{
		{name: "it gets there", known: fakePass},
		{name: "it does not: the router's passphrase changed", known: "kario-1111", want: ui.ErrNeedPassphrase},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := &fakeNet{name: "Kario-Test", typ: "psk", pass: fakePass}
			f, r := newFakeIwd(t, n)
			f.save(t, n, c.known)
			f.autoconnect(n, fakeLate)
			if w := wrong(r.connect("Kario-Test", ui.WifiArgs{SSID: "Kario-Test"}), c.want); w != "" {
				t.Errorf("connect: %s", w)
			}
			if state, _ := f.station(); (state == "connected") != (c.want == "") {
				t.Errorf("station %s", state)
			}
		})
	}
}

// TestIwdConnectCutIn: the right passphrase typed after a wrong one while
// iwd's autoconnect to another known network is still authenticating
// (night pass 197's 5 GHz case): iwd gives that attempt up, which the
// kernel keeps, turning every connection after it down. The Shell turns
// Wi-Fi off and on, autoconnect off before the scan after it ends (else
// iwd would be authenticating to Kario-Home again when the Connect comes),
// and joins within the same time.
func TestIwdConnectCutIn(t *testing.T) {
	home := &fakeNet{name: "Kario-Home", typ: "psk", pass: "kario-1111"}
	n := &fakeNet{name: "Kario_5G", typ: "psk", pass: fakePass}
	f, r := newFakeIwd(t, home, n)
	f.save(t, home, home.pass)
	f.home = home
	if w := wrong(r.connect(n.name, ui.WifiArgs{SSID: n.name, Passphrase: "kario-0000"}), "Connection failed: wrong passphrase"); w != "" {
		t.Fatalf("wrong passphrase: %s", w)
	}
	f.autoconnectAuth(home)
	if err := r.connect(n.name, ui.WifiArgs{SSID: n.name, Passphrase: fakePass}); err != nil {
		t.Errorf("right passphrase: %v", err)
	}
	if state, at := f.station(); state != "connected" || at != fakePath(n.name, n.typ) {
		t.Errorf("station %s on %q, want connected on Kario_5G", state, at)
	}
	if _, kept := f.file(n); !kept {
		t.Error("iwd does not know Kario_5G")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Equal(f.powered, []bool{false, true}) || f.disconnects != 1 {
		t.Errorf("Wi-Fi powered %v, %d disconnects; want off and on, autoconnect turned off once", f.powered, f.disconnects)
	}
	want := `wifi: joining "Kario_5G": the kernel kept an attempt iwd gave up while it was authenticating and turns every connection down; Wi-Fi turned off and on (ok)`
	if !slices.Contains(f.log, want) {
		t.Errorf("log %q, want %q", f.log, want)
	}
}

// TestIwdJoinCut: the logs that say the kernel kept an attempt iwd gave
// up while authenticating: mac80211's last step an authentication given up
// by local choice, no try on the air after it.
func TestIwdJoinCut(t *testing.T) {
	cut := "wlan0: aborting authentication with 02:00:00:00:01:00 by local choice (Reason: 3=DEAUTH_LEAVING)"
	for _, c := range []struct {
		name    string
		journal []string
		want    bool
	}{
		{"night pass 197", []string{"wlan0: deauthenticated from 02:00:00:00:02:00 (Reason: 15=4WAY_HANDSHAKE_TIMEOUT)",
			"wlan0: authenticate with 02:00:00:00:01:00 (local address=02:00:00:00:00:00)", "wlan0: send auth to 02:00:00:00:01:00 (try 1/3)", cut}, true},
		{"a try after it", []string{cut, "wlan0: authenticate with 02:00:00:00:02:00 (local address=02:00:00:00:00:00)"}, false},
		{"an association given up, which cfg80211 drops", []string{"wlan0: aborting association with 02:00:00:00:01:00 by local choice (Reason: 3=DEAUTH_LEAVING)"}, false},
		{"associated, then left (the 2.4 GHz case)", []string{"wlan0: associated", "wlan0: deauthenticating from 02:00:00:00:01:00 by local choice (Reason: 3=DEAUTH_LEAVING)",
			"wlan0: authenticate with 02:00:00:00:02:00 (local address=02:00:00:00:00:00)"}, false},
		{"nothing", nil, false},
	} {
		r := &iwdRadio{journal: func(time.Time) []string { return c.journal }}
		if _, _, got := r.joinCause("Kario_5G", time.Now()); got != c.want {
			t.Errorf("%s: cut %v, want %v", c.name, got, c.want)
		}
	}
}

// TestIwdJoinCutIn: the selftest step wifi-join-cut-in as it failed on
// the emulator on 2026-12-12 (release chain r124, the wizard's full run).
// Its first try joined Kario-Test as iwd said the station set out for the
// held network, before the kernel authenticated, so nothing was given up;
// leaving Kario-Test for the second, iwd's access point there missed the
// phone's Deauthentication and kept its station, whose association then
// got no 4-way handshake, iwd wanting the passphrase again ("wrong
// passphrase"). The step joins once the kernel logs the authentication,
// and before each try waits for the access point to let the phone go,
// down and up again where it does not.
func TestIwdJoinCutIn(t *testing.T) {
	for _, c := range []struct {
		name      string
		authAfter time.Duration
		given     string
	}{
		{"the kernel authenticates after iwd says it set out", 150 * time.Millisecond, "true"},
		{"the kernel never authenticates", -1, "false"},
	} {
		t.Run(c.name, func(t *testing.T) {
			held := &fakeNet{name: "Kario-Held", typ: "psk", pass: "kario-5678"}
			test := &fakeNet{name: "Kario-Test", typ: "psk", pass: "kario-5678"}
			f, w := newFakeIwd(t, held, test)
			f.ifname, f.held, f.authAfter = "lo", held.name, c.authAfter
			f.apNet, f.apUp, f.misses = test.name, true, 1
			hostapd := exec.Command("sleep", "60")
			if err := hostapd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = hostapd.Process.Kill(); _ = hostapd.Wait() })
			w.eap = &eapAP{cmd: hostapd, gone: make(chan struct{}), ssid: held.name}
			var out bytes.Buffer
			r := &Runner{C: snapCore(t), Out: &out}
			r.C.wifi = w
			if err := r.step("wifi-join-cut-in", "Kario-Test kario-5678 3000"); err != nil {
				t.Fatal(err)
			}
			if want := `PHONE-WIFI: on "Kario-Test" at 127.0.0.1 (an authentication given up: ` + c.given + ")"; !strings.Contains(out.String(), want) {
				t.Errorf("said %q, want %q", out.String(), want)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if restarts := strings.Count(out.String(), "kept the phone after it left"); restarts != f.apStarts || !f.apUp {
				t.Errorf("said the access point went down and up %d times, it did %d (up: %v)", restarts, f.apStarts, f.apUp)
			}
			if c.given == "false" && f.apStarts != 1 {
				t.Errorf("the access point went down and up %d times over three tries, want once (it kept the phone once)", f.apStarts)
			}
		})
	}
}

// TestIwdEndedUnderCall: iwd ending under a forget or a join the user
// asked for is no error, the call going again to the iwd systemd starts
// after it; the first case is iwd ending as it drops the network just
// forgotten, the next forget's GetManagedObjects getting the bus's
// NoReply.
func TestIwdEndedUnderCall(t *testing.T) {
	for _, c := range []struct{ name, ends, call string }{
		{"forgetting, iwd ends before it answers what it knows", "GetManagedObjects", "forget"},
		{"forgetting, iwd ends as it forgets", "Forget", "forget"},
		{"joining, iwd ends as it joins", "Connect", "join"},
		{"joining, iwd ends before it answers what it sees", "GetManagedObjects", "join"},
	} {
		t.Run(c.name, func(t *testing.T) {
			held := &fakeNet{name: "Kario-Held", typ: "psk", pass: "kario-5678"}
			f, w := newFakeIwd(t, held)
			f.save(t, held, held.pass)
			f.mu.Lock()
			f.ends = c.ends
			f.mu.Unlock()
			var err error
			what := "forgetting"
			if c.call == "join" {
				what = "joining"
				err = w.connect(held.name, ui.WifiArgs{SSID: held.name})
			} else {
				var out bytes.Buffer
				r := &Runner{C: snapCore(t), Out: &out}
				r.C.wifi = w
				err = r.step("wifi-forget", held.name)
			}
			if err != nil {
				t.Fatal(err)
			}
			_, kept := f.file(held)
			state, _ := f.station()
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.lives != 1 || f.gone {
				t.Fatalf("iwd started %d times after it ended, gone %v; want once", f.lives, f.gone)
			}
			if c.call == "join" && (state != "connected" || !kept) {
				t.Errorf("station %s, iwd knows %s %v; want connected to it", state, held.name, kept)
			}
			if c.call == "forget" && kept {
				t.Errorf("iwd knows %s still", held.name)
			}
			head, tail := fmt.Sprintf("wifi: %s %q: iwd left the bus under it (", what, held.name), "); asked again of the iwd started after it"
			if !slices.ContainsFunc(f.log, func(l string) bool { return strings.HasPrefix(l, head) && strings.HasSuffix(l, tail) }) {
				t.Errorf("log %q, want %q…%q", f.log, head, tail)
			}
		})
	}
}

// TestIwdConnectEnterprise: an 802.1X network's Failed is the hedged
// "wrong user name or password" (EAP turned down being the likely
// failure), not asked about again; the credentials are not kept. One
// known without its password, picked in the list, wants them typed.
func TestIwdConnectEnterprise(t *testing.T) {
	for _, c := range []struct {
		name, give, want string
		tries            []string
		known            bool // iwd has a file for it without the password
		kept             bool
	}{
		{name: "right", give: "secret-1", kept: true},
		{name: "wrong", give: "secret-2", want: "Connection failed: wrong user name or password, or the server's certificate is not for %s"},
		{name: "one association turned down", give: "secret-1", tries: []string{"assoc"},
			want: "Connection failed: wrong user name or password, or the server's certificate is not for %s"},
		{name: "known without the password", known: true, want: ui.ErrNeedCredentials, kept: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := &fakeNet{name: "Kario-Corp", typ: "8021x", pass: "secret-1", tries: c.tries}
			f, r := newFakeIwd(t, n)
			cred := ui.WifiArgs{SSID: "Kario-Corp", Identity: "ada@example.org", Passphrase: c.give, Domain: "example.org"}
			if c.known {
				cred = ui.WifiArgs{SSID: "Kario-Corp"}
				if err := os.WriteFile(r.file("Kario-Corp", "8021x"), []byte("[Security]\nEAP-Method=PEAP\nEAP-Identity=anonymous\nEAP-PEAP-Phase2-Method=MSCHAPV2\nEAP-PEAP-Phase2-Identity=ada@example.org\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err := r.connect("Kario-Corp", cred)
			w := wrong(err, c.want, "example.org")
			if c.known {
				w = wrong(err, c.want)
			}
			if w != "" {
				t.Errorf("connect: %s", w)
			}
			if _, kept := f.file(n); kept != c.kept {
				t.Errorf("iwd knows Kario-Corp %v, want %v", kept, c.kept)
			}
		})
	}
}

// TestIwdConnectOpen: an open network's Failed is not a passphrase.
func TestIwdConnectOpen(t *testing.T) {
	n := &fakeNet{name: "Kario-Cafe", typ: "open", tries: []string{"assoc"}}
	_, r := newFakeIwd(t, n)
	if w := wrong(r.connect("Kario-Cafe", ui.WifiArgs{SSID: "Kario-Cafe"}), "Connection failed; try again"); w != "" {
		t.Errorf("connect: %s", w)
	}
}

// TestIwdConnectErr: each of iwd's errors as the user reads it.
func TestIwdConnectErr(t *testing.T) {
	typed := ui.WifiArgs{SSID: "Kario-Test", Passphrase: fakePass}
	eap := ui.WifiArgs{SSID: "Kario-Corp", Identity: "ada@example.org", Passphrase: "secret-1", Domain: "example.org"}
	failed := func(why string) string { return strings.Replace(tr.T("Connection failed: %w"), "%w", why, 1) }
	for _, c := range []struct {
		err  error
		sec  string
		cred ui.WifiArgs
		want string
	}{
		{fakeIwdErr("Failed"), "psk", typed, tr.T("Connection failed; try again")},
		{fakeIwdErr("Failed"), "open", ui.WifiArgs{}, tr.T("Connection failed; try again")},
		{fakeIwdErr("Failed"), "8021x", eap, tr.T("Connection failed: wrong user name or password, or the server's certificate is not for %s", "example.org")},
		{fakeIwdErr("Failed"), "8021x", ui.WifiArgs{}, tr.T("Connection failed; try again")},
		{fakeIwdErr("Aborted"), "psk", typed, tr.T("The connection was interrupted")},
		{fakeIwdErr("InProgress"), "psk", typed, tr.T("Wi-Fi is busy with another connection; try again shortly")},
		{fakeIwdErr("Busy"), "psk", typed, tr.T("Wi-Fi is busy with another connection; try again shortly")},
		{fakeIwdErr("NotSupported"), "psk", typed, tr.T("This phone cannot join this network: its security is not supported")},
		{fakeIwdErr("NotAvailable"), "8021x", eap, tr.T("This phone cannot join this network: its security is not supported")},
		{fakeIwdErr("Timeout"), "psk", typed, tr.T("Connection failed: the network did not answer in time")},
		{context.DeadlineExceeded, "psk", typed, tr.T("Connection failed: the network did not answer in time")},
		{fakeIwdErr("InvalidFormat"), "psk", typed, tr.T("The password takes letters, digits and symbols only")},
		{fakeIwdErr("NoAgent"), "psk", ui.WifiArgs{}, ui.ErrNeedPassphrase},
		{fakeIwdErr("NoAgent"), "8021x", ui.WifiArgs{}, ui.ErrNeedCredentials},
		{fakeIwdErr("NotConfigured"), "8021x", ui.WifiArgs{}, ui.ErrNeedCredentials},
		{fakeIwdErr("NoAgent"), "psk", typed, failed("No Agent registered")},
		{iwdRefused{fakeIwdErr("Aborted")}, "psk", ui.WifiArgs{}, ui.ErrNeedPassphrase},
		{iwdRefused{fakeIwdErr("Aborted")}, "8021x", ui.WifiArgs{}, ui.ErrNeedCredentials},
		{fakeIwdErr("NotFound"), "psk", typed, tr.T("Out of range")},
		{fakeIwdErr("ServiceSetOverlap"), "psk", typed, tr.T("Two networks nearby have this name, one open and one protected")},
		{fakeIwdErr("NotHidden"), "psk", typed, tr.T("The network is not hidden: pick it in the list")},
		{fakeIwdErr("AlreadyProvisioned"), "psk", typed, tr.T("The network is saved already: pick it in the list")},
		{errors.New("the bus is gone"), "psk", typed, failed("the bus is gone")},
	} {
		if got := iwdConnectErr(c.err, c.sec, c.cred).Error(); got != c.want {
			t.Errorf("%s on %s: %q, want %q", iwdSaid(c.err), c.sec, got, c.want)
		}
	}
}

// TestRSNSAE: which access points offer WPA3-Personal, by their RSN
// element (as hostapd builds it) in the kernel's scan results.
func TestRSNSAE(t *testing.T) {
	rsn := func(akms ...byte) []byte {
		b := []byte{48, 0, 1, 0, 0x00, 0x0f, 0xac, 4, 1, 0, 0x00, 0x0f, 0xac, 4, byte(len(akms)), 0}
		for _, a := range akms {
			b = append(b, 0x00, 0x0f, 0xac, a)
		}
		b = append(b, 0xcc, 0)
		b[1] = byte(len(b) - 2)
		return b
	}
	ssid := []byte{0, 10, 'K', 'a', 'r', 'i', 'o', '-', 'T', 'e', 's', 't'}
	for _, c := range []struct {
		name string
		ies  []byte
		want bool
	}{
		{"WPA2-Personal", append(slices.Clone(ssid), rsn(2)...), false},
		{"WPA3-Personal", append(slices.Clone(ssid), rsn(8)...), true},
		{"WPA2/WPA3 transition", rsn(2, 8), true},
		{"WPA3 with FT", rsn(9), true},
		{"WPA3 SAE-EXT-KEY", rsn(24), true},
		{"WPA2-Enterprise", rsn(1), false},
		{"SAE's suite in a vendor element", []byte{221, 4, 0x00, 0x0f, 0xac, 8}, false},
		{"no elements", nil, false},
		{"an RSN element without AKM suites", []byte{48, 6, 1, 0, 0x00, 0x0f, 0xac, 4}, false},
	} {
		if got := rsnSAE(c.ies); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	// Cut anywhere, the elements say no more than they have.
	whole := rsn(2, 8)
	for i := range whole {
		if rsnSAE(whole[:i]) {
			t.Errorf("%d bytes of %x offer SAE", i, whole)
		}
	}
	bss, _ := net.ParseMAC(fakeBSS)
	other, _ := net.ParseMAC("02:00:00:00:01:00")
	msg := func(mac net.HardwareAddr, attr uint16, ies []byte) map[uint16][]byte {
		return map[uint16][]byte{unix.NL80211_ATTR_BSS: append(nlAttr(unix.NL80211_BSS_BSSID, mac), nlAttr(attr, ies)...)}
	}
	for _, c := range []struct {
		name string
		a    map[uint16][]byte
		want bool
	}{
		{"its probe response", msg(bss, unix.NL80211_BSS_INFORMATION_ELEMENTS, rsn(8)), true},
		{"its beacon", msg(bss, unix.NL80211_BSS_BEACON_IES, rsn(8)), true},
		{"another access point", msg(other, unix.NL80211_BSS_INFORMATION_ELEMENTS, rsn(8)), false},
		{"WPA2", msg(bss, unix.NL80211_BSS_INFORMATION_ELEMENTS, rsn(2)), false},
		{"no BSS", map[uint16][]byte{}, false},
	} {
		if got := scanSAE(c.a, bss); got != c.want {
			t.Errorf("scan message, %s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestIwdConnectTestNet: the selftest's hostapd access point hands out no
// addresses, so the file of its network has the phone's own (testNetConf).
func TestIwdConnectTestNet(t *testing.T) {
	n := &fakeNet{name: "Kario Test_2G", typ: "psk", pass: fakePass, sae: "15"}
	f, r := newFakeIwd(t, n)
	r.testNet = "Kario Test_2G"
	if err := r.connect(n.name, ui.WifiArgs{SSID: n.name, Passphrase: fakePass}); err != nil {
		t.Fatal(err)
	}
	if file, _ := f.file(n); file != "[Security]\nPassphrase="+fakePass+"\n"+testNetConf {
		t.Errorf("file %q", file)
	}
}

// TestPSKConf: hostapd's configuration of the selftest's personal access
// points.
func TestPSKConf(t *testing.T) {
	for _, c := range []struct {
		name        string
		wpa3, ghz5  bool
		country     string
		want, never []string
	}{
		{"WPA2 2.4 GHz", false, false, "", []string{"hw_mode=g\nchannel=6\n", "wpa_key_mgmt=WPA-PSK\n"}, []string{"country_code", "ieee80211w", "SAE"}},
		{"WPA2 5 GHz", false, true, "CN", []string{"hw_mode=a\nchannel=36\ncountry_code=CN\nieee80211d=1\n", "wpa_key_mgmt=WPA-PSK\n"}, []string{"ieee80211w"}},
		{"WPA3 2.4 GHz", true, false, "", []string{"hw_mode=g\n", "wpa_key_mgmt=SAE\nieee80211w=2\n"}, []string{"WPA-PSK"}},
	} {
		got := pskConf("wlan2", "Kario \u5496\u5561", fakePass, c.wpa3, c.ghz5, c.country)
		for _, w := range append([]string{"interface=wlan2\ndriver=nl80211\n", "\nssid2=4b6172696f20e59296e595a1\n", "\nwpa=2\n", "\nrsn_pairwise=CCMP\n", "\nwpa_passphrase=" + fakePass + "\n"}, c.want...) {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q has no %q", c.name, got, w)
			}
		}
		for _, w := range c.never {
			if strings.Contains(got, w) {
				t.Errorf("%s: %q has %q", c.name, got, w)
			}
		}
	}
}

// iwdSSIDOf is iwd 3.12's storage_network_ssid_from_path (storage.c): the
// SSID a file in its directory is of, "" for a file it does not read.
// isalnum is the C locale's (iwd sets none).
func iwdSSIDOf(name string) string {
	stem, ext, ok := strings.Cut(name, ".")
	if !ok || !slices.Contains([]string{"open", "psk", "8021x"}, ext) {
		return ""
	}
	if !strings.HasPrefix(stem, "=") {
		if stem == "" || len(stem) > 32 {
			return ""
		}
		for i := 0; i < len(stem); i++ {
			if c := stem[i]; !('0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || strings.IndexByte("-_ ", c) >= 0) {
				return ""
			}
		}
		return stem
	}
	b, err := hex.DecodeString(stem[1:])
	if err != nil || len(b) == 0 || len(b) > 32 {
		return ""
	}
	return string(b)
}

// TestIwdFile: the file the Shell gives iwd a network's passphrase in is
// the one iwd reads for that network (report 011: iwd's "Error loading
// /var/lib/iwd//AX6000_5G.psk" was of the right name, its own "/" doubled
// by storage_get_path, after the Shell took away the file of a join that
// had failed).
func TestIwdFile(t *testing.T) {
	r := &iwdRadio{dir: "/var/lib/iwd"}
	for ssid, want := range map[string]string{
		"AX6000_5G":            "AX6000_5G.psk",
		"Kario Test_2G":        "Kario Test_2G.psk",
		" Kario-Test ":         " Kario-Test .psk",
		"Kario-Caf\u00e9":      "=4b6172696f2d436166c3a9.psk",
		"\u5496\u5561 5G":      "=e59296e595a1203547.psk",
		"Kario.Test":           "=4b6172696f2e54657374.psk",
		"../Kario":             "=2e2e2f4b6172696f.psk",
		"=Kario":               "=3d4b6172696f.psk",
		"Kario\u00a0Test":      "=4b6172696fc2a054657374.psk",
		"0123456789abcdefABCD": "0123456789abcdefABCD.psk",
	} {
		got := r.file(ssid, "psk")
		if filepath.Dir(got) != "/var/lib/iwd" || filepath.Base(got) != want {
			t.Errorf("%q: %s, want /var/lib/iwd/%s", ssid, got, want)
		}
		if back := iwdSSIDOf(filepath.Base(got)); back != ssid {
			t.Errorf("%q: iwd reads %s as %q's", ssid, filepath.Base(got), back)
		}
	}
	for b := 1; b < 256; b++ {
		ssid := "Kario" + string([]byte{byte(b)})
		if back := iwdSSIDOf(filepath.Base(r.file(ssid, "psk"))); back != ssid {
			t.Errorf("%q: iwd reads %s as %q's", ssid, r.file(ssid, "psk"), back)
		}
	}
}

// fakeIwdBus is an iwd on a test bus: iwd's name, the phone's device (a
// station, powered up as it starts) and the Powered the Shell set on it.
type fakeIwdBus struct {
	conn    *dbus.Conn
	mu      sync.Mutex
	powered bool
	asked   []string
}

func (f *fakeIwdBus) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

type fakeIwdBusObjects struct{ f *fakeIwdBus }

func (o fakeIwdBusObjects) GetManagedObjects() (iwdObjs, *dbus.Error) {
	o.f.mu.Lock()
	defer o.f.mu.Unlock()
	return iwdObjs{fakeDev: {
		iwdDevice: {"Name": dbus.MakeVariant("wlan0"), "Powered": dbus.MakeVariant(o.f.powered), "Mode": dbus.MakeVariant("station")},
		iwdSta:    {"State": dbus.MakeVariant("disconnected"), "Scanning": dbus.MakeVariant(false)},
	}}, nil
}

type fakeIwdBusProps struct{ f *fakeIwdBus }

func (p fakeIwdBusProps) Set(iface, name string, v dbus.Variant) *dbus.Error {
	if iface == iwdDevice && name == "Powered" {
		on, _ := v.Value().(bool)
		p.f.mu.Lock()
		p.f.powered = on
		p.f.asked = append(p.f.asked, fmt.Sprintf("powered %v", on))
		p.f.mu.Unlock()
	}
	return nil
}

// startIwdBus starts a fakeIwdBus on the bus once iwd's name is free.
func startIwdBus(t *testing.T, addr string) *fakeIwdBus {
	t.Helper()
	f := &fakeIwdBus{conn: busConn(t, addr), powered: true}
	if err := f.conn.Export(fakeIwdBusObjects{f}, "/", "org.freedesktop.DBus.ObjectManager"); err != nil {
		t.Fatal(err)
	}
	if err := f.conn.Export(fakeIwdBusProps{f}, fakeDev, "org.freedesktop.DBus.Properties"); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		reply, err := f.conn.RequestName(iwdName, dbus.NameFlagDoNotQueue)
		if err == nil && reply == dbus.RequestNameReplyPrimaryOwner {
			return f
		}
		if time.Now().After(end) {
			t.Fatalf("iwd's name: %v %v", reply, err)
		}
	}
}

// wt-iwdrestart: iwd started again (systemd restarts it after a crash, and
// since phone-restart.conf never gives up) powered its radio up as it found
// it, so Wi-Fi the user turned off, or airplane mode turned off, came back
// on. Each new iwd gets the user's switch again.
func TestIwdStartedAgain(t *testing.T) {
	oldWait, oldPoll := radioBootWait, radioBootPoll
	radioBootWait, radioBootPoll = 10*time.Second, 10*time.Millisecond
	t.Cleanup(func() { radioBootWait, radioBootPoll = oldWait, oldPoll })
	addr := testBus(t)
	first := startIwdBus(t, addr)
	c := localeCore(t)
	said := &syncBuffer{}
	c.log, c.ev = log.New(said, "", 0), make(chan func(), 64)
	c.settings.WifiOff = true
	conn := busConn(t, addr)
	r := &iwdRadio{bus: conn, logf: c.log.Printf}
	c.takeIwd(r, conn)
	if c.wifi != r {
		t.Fatalf("the Shell's Wi-Fi is %T", c.wifi)
	}

	restart := func(old *fakeIwdBus, want []string, line string) *fakeIwdBus {
		t.Helper()
		said.mu.Lock()
		said.b.Reset()
		said.mu.Unlock()
		old.conn.Close()
		next := startIwdBus(t, addr)
		pumpFor(c, 10*time.Second, func() bool { return len(next.got()) >= len(want) && strings.Contains(said.String(), line) })
		if got := next.got(); !slices.Equal(got, want) {
			t.Errorf("iwd started again was asked %q, want %q\n%s", got, want, said.String())
		}
		hasAll(t, said.String(), "wifi: iwd started again (:")
		return next
	}
	second := restart(first, []string{"powered false"}, "radios: after iwd started again: Wi-Fi off (the user turned it off)\n")
	if st, err := r.state(); err != nil || st.Enabled {
		t.Errorf("Wi-Fi the user turned off: on %v (%v)", st.Enabled, err)
	}

	// In airplane mode, Wi-Fi not turned on in it: off again.
	c.settings.WifiOff, c.settings.Airplane = false, true
	third := restart(second, []string{"powered false"}, "radios: after iwd started again: Wi-Fi off (airplane mode)\n")

	// Left on, it stays as iwd powers it.
	c.settings.Airplane = false
	fourth := restart(third, nil, "wifi: iwd started again (")
	pumpFor(c, 200*time.Millisecond, func() bool { return false })
	if got := fourth.got(); len(got) != 0 || strings.Contains(said.String(), "radios:") {
		t.Errorf("Wi-Fi left on: asked %q\n%s", got, said.String())
	}
}
