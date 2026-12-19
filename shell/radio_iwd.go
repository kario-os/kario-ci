package shell

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/kario-os/kario/ui"
)

// iwd (net.connman.iwd): the station device's networks, strongest first; a
// new protected network's passphrase goes into iwd's own store as the
// provisioning file it reads (/var/lib/iwd/<name>.psk) before the
// connection, and the Shell's agent gives iwd no secret (iwdAgent);
// forgetting removes it there too.

const (
	iwdName   = "net.connman.iwd"
	iwdDevice = iwdName + ".Device"
	iwdSta    = iwdName + ".Station"
	iwdNet    = iwdName + ".Network"
	iwdKnown  = iwdName + ".KnownNetwork"
	iwdAP     = iwdName + ".AccessPoint"
	iwdDir    = "/var/lib/iwd"
	// iwdAgents is iwd's AgentManager; iwdAgentPath the Shell's agent.
	iwdAgents    = dbus.ObjectPath("/net/connman/iwd")
	iwdAgentPath = dbus.ObjectPath("/org/kario/wifi/agent")
)

// iwdBus is the system bus as iwdRadio uses it (a fake iwd in tests).
type iwdBus interface {
	Object(dest string, path dbus.ObjectPath) dbus.BusObject
	Export(v any, path dbus.ObjectPath, iface string) error
}

type iwdRadio struct {
	bus     iwdBus
	mu      sync.Mutex
	scanned time.Time
	// dir is where iwd keeps the networks it knows, iwdDir unless set;
	// joinTime bounds joining one, iwdJoinTime unless set.
	dir      string
	joinTime time.Duration
	// testCA: the CA an enterprise network's server must chain to instead
	// of the system's, while the selftest's access point is up
	// (radio_hostapd.go); testNet: that access point's SSID, which hands
	// out no addresses; eap: its hostapd.
	testCA, testNet string
	eap             *eapAP
	logf            func(string, ...any)
	// apw watches the personal hotspot while it is up (hotspot.go).
	apw *iwdAPWatch
	// agent is on the bus once a join put it there (agentUp).
	agent *iwdAgent
	// journal is iwd's and the kernel's log lines since a time
	// (iwdJournal); nil: none. klog opens the kernel's log at its end,
	// for a selftest step that waits for a line as it comes (openKmsg).
	journal func(since time.Time) []string
	klog    func() (kernelTail, error)
	// dark: the screen is off (wifiidle.go); locAt: the access point the
	// station was on at the last scan for network location.
	dark  atomic.Bool
	locAt dbus.ObjectPath
	// sae tells whether an access point seen on an interface offers
	// WPA3-Personal (bssSAE); nil: none does.
	sae func(ifname, bssid string) bool
}

// screenOff: the screen went off or on; while it is off the Shell asks
// iwd for no scan of its own but for network location after a move.
func (r *iwdRadio) screenOff(off bool) { r.dark.Store(off) }

// iwdObjs is one look at iwd's objects; each call takes its own.
type iwdObjs map[dbus.ObjectPath]map[string]map[string]dbus.Variant

func (r *iwdRadio) load() (iwdObjs, error) {
	var o iwdObjs
	if err := busCall(r.bus.Object(iwdName, "/"), "org.freedesktop.DBus.ObjectManager.GetManagedObjects").Store(&o); err != nil {
		return nil, fmt.Errorf("iwd: %w", err)
	}
	return o, nil
}

func (o iwdObjs) prop(path dbus.ObjectPath, iface, name string) any {
	if v, ok := o[path][iface][name]; ok {
		return v.Value()
	}
	return nil
}

// devices are the Wi-Fi devices by name.
func (o iwdObjs) devices() []dbus.ObjectPath {
	var devs []dbus.ObjectPath
	for p, ifs := range o {
		if _, ok := ifs[iwdDevice]; ok {
			devs = append(devs, p)
		}
	}
	sort.Slice(devs, func(i, j int) bool {
		return fmt.Sprint(o.prop(devs[i], iwdDevice, "Name")) < fmt.Sprint(o.prop(devs[j], iwdDevice, "Name"))
	})
	return devs
}

// phone is the phone's Wi-Fi device: the first (the emulator's others are
// the selftest's access points).
func (o iwdObjs) phone() dbus.ObjectPath {
	if d := o.devices(); len(d) > 0 {
		return d[0]
	}
	return ""
}

// device is the phone's device as a station; none while it is the
// personal hotspot.
func (o iwdObjs) device() dbus.ObjectPath {
	if d := o.phone(); d != "" && o.prop(d, iwdDevice, "Mode") != "ap" {
		return d
	}
	return ""
}

// at is the access point the station on dev is connected to, its network
// where iwd does not name the access point; "" while it is on none.
func (o iwdObjs) at(dev dbus.ObjectPath) dbus.ObjectPath {
	if o.prop(dev, iwdSta, "State") != "connected" {
		return ""
	}
	if ap, _ := o.prop(dev, iwdSta, "ConnectedAccessPoint").(dbus.ObjectPath); ap != "" {
		return ap
	}
	n, _ := o.prop(dev, iwdSta, "ConnectedNetwork").(dbus.ObjectPath)
	return n
}

func (o iwdObjs) network(dev dbus.ObjectPath, ssid string) dbus.ObjectPath {
	for p, ifs := range o {
		if _, ok := ifs[iwdNet]; ok && o.prop(p, iwdNet, "Name") == ssid && o.prop(p, iwdNet, "Device") == dev {
			return p
		}
	}
	return ""
}

func (r *iwdRadio) state() (ui.WifiState, error) {
	st := ui.WifiState{Backend: "iwd", State: "off", Networks: []ui.WifiNet{}}
	o, err := r.load()
	if err != nil {
		return st, err
	}
	dev := o.device()
	if dev == "" {
		return st, nil
	}
	st.Enabled = o.prop(dev, iwdDevice, "Powered") == true
	if _, ok := o[dev][iwdSta]; !st.Enabled || !ok {
		return st, nil
	}
	st.State, _ = o.prop(dev, iwdSta, "State").(string)
	if st.State == "roaming" {
		st.State = "connected"
	}
	sta := r.bus.Object(iwdName, dev)
	r.mu.Lock()
	scan := !r.dark.Load() && time.Since(r.scanned) > 10*time.Second
	if scan {
		r.scanned = time.Now()
	}
	r.mu.Unlock()
	if scanning, _ := o.prop(dev, iwdSta, "Scanning").(bool); scan && !scanning {
		_ = busCall(sta, iwdSta+".Scan").Err
	}
	var ordered []struct {
		Path   dbus.ObjectPath
		Signal int16
	}
	if err := busCall(sta, iwdSta+".GetOrderedNetworks").Store(&ordered); err != nil {
		return st, err
	}
	for _, n := range ordered {
		name, _ := o.prop(n.Path, iwdNet, "Name").(string)
		sec, _ := o.prop(n.Path, iwdNet, "Type").(string)
		_, known := o.prop(n.Path, iwdNet, "KnownNetwork").(dbus.ObjectPath)
		on, _ := o.prop(n.Path, iwdNet, "Connected").(bool)
		st.Networks = append(st.Networks, ui.WifiNet{SSID: name, Security: sec, Signal: barsOf(int(n.Signal) / 100), Known: known, Connected: on})
	}
	if st.State == "connected" {
		if name, _ := o.prop(dev, iwdDevice, "Name").(string); name != "" {
			st.Address = ipv4Of(name)
		}
	}
	return st, nil
}

func (r *iwdRadio) link() (wifiLink, error) {
	o, err := r.load()
	if err != nil {
		return wifiLink{}, err
	}
	dev := o.device()
	if st, _ := o.prop(dev, iwdSta, "State").(string); dev == "" || o.prop(dev, iwdDevice, "Powered") != true || st != "connected" && st != "roaming" {
		return wifiLink{}, nil
	}
	n, _ := o.prop(dev, iwdSta, "ConnectedNetwork").(dbus.ObjectPath)
	ssid, _ := o.prop(n, iwdNet, "Name").(string)
	name, _ := o.prop(dev, iwdDevice, "Name").(string)
	return wifiLink{ssid: ssid, addr: ipv4Of(name), ifname: name}, nil
}

func ipv4Of(ifname string) string {
	ifc, err := net.InterfaceByName(ifname)
	if err != nil {
		return ""
	}
	addrs, _ := ifc.Addrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
			return n.IP.String()
		}
	}
	return ""
}

// hasDevice: iwd has the phone's station, which it powers up as it comes.
func (r *iwdRadio) hasDevice() bool {
	o, err := r.load()
	return err == nil && o.device() != ""
}

func (r *iwdRadio) setEnabled(on bool) error {
	o, err := r.load()
	if err != nil {
		return err
	}
	dev := o.device()
	if dev == "" {
		return errors.New(tr.T("No Wi-Fi device"))
	}
	return busCall(r.bus.Object(iwdName, dev), "org.freedesktop.DBus.Properties.Set", iwdDevice, "Powered", dbus.MakeVariant(on)).Err
}

// file is the name iwd keeps a network under: the SSID itself when it is
// plain, else "=" and its bytes in hex.
var plainSSID = regexp.MustCompile(`^[A-Za-z0-9_ -]+$`)

func (r *iwdRadio) file(ssid, kind string) string {
	name := ssid
	if !plainSSID.MatchString(ssid) {
		name = "=" + hex.EncodeToString([]byte(ssid))
	}
	return filepath.Join(cmp.Or(r.dir, iwdDir), name+"."+kind)
}

// systemCAs: the certificates an enterprise network's server must chain to.
const systemCAs = "/etc/ssl/certs/ca-certificates.crt"

// eapConfig is iwd's provisioning file for an 802.1X network
// (iwd.network(5)): the server's certificate checked against the system's
// CAs and the domain, the user's name and password only inside the tunnel
// (outside it, anonymous at the user's realm).
func eapConfig(c ui.WifiArgs, ca string) string {
	m, inner := "PEAP", "MSCHAPV2"
	switch c.EAP {
	case "ttls":
		m, inner = "TTLS", "Tunneled-MSCHAPv2"
	case "ttls-pap":
		m, inner = "TTLS", "Tunneled-PAP"
	}
	outer := "anonymous"
	if _, realm, ok := strings.Cut(c.Identity, "@"); ok {
		outer += "@" + realm
	}
	return fmt.Sprintf("[Security]\nEAP-Method=%[1]s\nEAP-Identity=%[2]s\nEAP-%[1]s-CACert=%[3]s\nEAP-%[1]s-ServerDomainMask=%[4]s\n"+
		"EAP-%[1]s-Phase2-Method=%[5]s\nEAP-%[1]s-Phase2-Identity=%[6]s\nEAP-%[1]s-Phase2-Password=%[7]s\n",
		m, outer, ca, c.Domain, inner, c.Identity, c.Passphrase)
}

// provision writes a network's file for iwd and waits until iwd knows it
// (it reads the directory through inotify).
func (r *iwdRadio) provision(p dbus.ObjectPath, file, content string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		return err
	}
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if o, err := r.load(); err == nil {
			if _, ok := o.prop(p, iwdNet, "KnownNetwork").(dbus.ObjectPath); ok {
				break
			}
		}
	}
	return nil
}

// iwdBackTime bounds the wait for iwd to be back after it left the bus
// under one of the user's calls: systemd starts it again 2 s after it
// failed (iwd.service.d/phone-restart.conf; longer after several), and
// its station lists the networks after its first scan.
const iwdBackTime = 15 * time.Second

// owner is iwd's unique name on the bus, "" while it has none; ok: the
// bus said which.
func (r *iwdRadio) owner() (name string, ok bool) {
	err := busCall(r.bus.Object("org.freedesktop.DBus", "/org/freedesktop/DBus"), "org.freedesktop.DBus.GetNameOwner", iwdName).Store(&name)
	var de dbus.Error
	if errors.As(err, &de) && de.Name == "org.freedesktop.DBus.Error.NameHasNoOwner" {
		return "", true
	}
	return name, err == nil
}

// askAgain runs call, a join or a forget the user asked for (what names
// it), and once more where iwd left the bus under it: an iwd that ended
// answers nothing, and the one systemd starts after it knows nothing of
// the call. The second call goes to that one once it answers and has
// what ready looks for (nil: nothing more), or once it answers at all by
// iwdBackTime; an iwd not back by then leaves the first call's error. A
// failure the same iwd answered is not asked again, nor one where the
// bus cannot say which iwd it has.
func (r *iwdRadio) askAgain(what string, ready func(iwdObjs) bool, call func() error) error {
	was, known := r.owner()
	err := call()
	if err == nil || !known {
		return err
	}
	if now, ok := r.owner(); !ok || now != "" && now == was {
		return err
	}
	for end := time.Now().Add(iwdBackTime); ; time.Sleep(iwdPoll) {
		o, lerr := r.load()
		if lerr == nil && (ready == nil || ready(o)) {
			break
		}
		if !time.Now().Before(end) {
			if lerr != nil {
				if r.logf != nil {
					r.logf("wifi: %s: iwd left the bus under it (%v) and is not back after %v", what, err, iwdBackTime)
				}
				return err
			}
			break
		}
	}
	if r.logf != nil {
		r.logf("wifi: %s: iwd left the bus under it (%v); asked again of the iwd started after it", what, err)
	}
	return call()
}

// connect joins the network ssid as the user asked (connectOnce), again
// where iwd left the bus under it, once the iwd after it lists the
// network.
func (r *iwdRadio) connect(ssid string, cred ui.WifiArgs) error {
	listed := func(o iwdObjs) bool { return o.network(o.device(), ssid) != "" }
	return r.askAgain(fmt.Sprintf("joining %q", ssid), listed, func() error { return r.connectOnce(ssid, cred) })
}

func (r *iwdRadio) connectOnce(ssid string, cred ui.WifiArgs) error {
	pass := cred.Passphrase
	o, err := r.load()
	if err != nil {
		return err
	}
	p := o.network(o.device(), ssid)
	if p == "" {
		return errors.New(tr.T("Out of range"))
	}
	sec, _ := o.prop(p, iwdNet, "Type").(string)
	_, known := o.prop(p, iwdNet, "KnownNetwork").(dbus.ObjectPath)
	provisioned := ""
	r.mu.Lock()
	ca, conf := firstNonEmpty(r.testCA, systemCAs), ""
	if ssid == r.testNet {
		conf = testNetConf
	}
	r.mu.Unlock()
	switch {
	case sec == "8021x" && (!known || cred.Identity != ""):
		if err := checkEnterprise(cred); err != nil {
			return err
		}
		provisioned = r.file(ssid, "8021x")
		if err := r.provision(p, provisioned, eapConfig(cred, ca)+conf); err != nil {
			return err
		}
	case sec == "psk" && !known && pass == "":
		return errors.New(ui.ErrNeedPassphrase)
	case sec == "psk" && pass != "":
		if err := checkPassphrase(pass); err != nil {
			return err
		}
		provisioned = r.file(ssid, "psk")
		if err := r.provision(p, provisioned, "[Security]\nPassphrase="+pass+"\n"+conf); err != nil {
			return err
		}
	}
	refused, underway, err := r.join(ssid, p, sec, cred)
	if err != nil && provisioned != "" && (refused || !known && !underway) {
		// iwd leaves a network whose file goes.
		_ = os.Remove(provisioned)
	}
	return err
}

// iwdJoinTime: iwd answers Connect once DHCP is done too, up to 30 s for
// each access point it tries.
const (
	iwdJoinTime = 45 * time.Second
	iwdPoll     = 200 * time.Millisecond
)

// join has iwd connect to the network at p and judges by the station: on
// the network is joined, whatever iwd answered (an attempt that failed
// before one that did not, the Shell's time running out). iwd answers
// every failed attempt with Failed, the cause unsaid (station.c,
// station_connect_cb); but after a PSK network's 4-way handshake failed
// the next Connect wants the passphrase from an agent, which the Shell's
// refuses (iwdAgent; without one iwd answers NoAgent: network.c,
// network_connect_failed and network_connect_psk). So a PSK network's
// Failed is asked about once more, and the passphrase called wrong only
// when iwd wanted it then, or when the access point turned down the
// WPA3 (SAE) authentication, which is before any handshake (joinCause).
// A Failed after which the kernel's connection outlived an attempt iwd
// gave up while authenticating (joinCause) is the kernel's: Wi-Fi goes
// off and on once (clearCut), and the join starts over within its time.
// refused: the network turned the credentials down; underway: the
// station is still on its way to it.
func (r *iwdRadio) join(ssid string, p dbus.ObjectPath, sec string, cred ui.WifiArgs) (refused, underway bool, err error) {
	start := time.Now()
	end := start.Add(cmp.Or(r.joinTime, iwdJoinTime))
	agent := r.agentUp()
	var asked, stale, again, cleared bool
	for {
		asks := agent.asks(p)
		ctx, cancel := context.WithDeadline(context.Background(), end)
		err = r.bus.Object(iwdName, p).CallWithContext(ctx, iwdNet+".Connect", 0).Err
		cancel()
		if agent.asks(p) != asks && iwdSaid(err) == "Aborted" {
			err = iwdRefused{err}
		}
		on, state := r.settle(p, end)
		said := iwdSaid(err)
		wants := said == "NoAgent" || said == iwdAsked
		if on {
			if err != nil && r.logf != nil {
				r.logf("wifi: joined %q, though iwd answered %s", ssid, said)
			}
			return false, false, nil
		}
		if r.logf != nil {
			r.logf("wifi: joining %q: iwd answered %s, the station is %s", ssid, said, state)
		}
		more := time.Now().Before(end)
		switch {
		case wants && asked:
			return true, false, wrongPassphrase(cred)
		case said == "ok" && !again && more:
			// Connect came back at once, the station being on its way
			// already, and that attempt failed; this one is the user's.
			again = true
			continue
		case wants && sec == "psk" && cred.Passphrase != "" && !stale && more:
			// The wish for the passphrase is from an earlier Connect.
			stale = true
			continue
		case (said == "Failed" || said == "ok") && sec == "psk" && !asked && more:
			asked = true
			continue
		}
		e := errors.New(tr.T("Connection failed; try again"))
		if err != nil {
			e = iwdConnectErr(err, sec, cred)
		}
		refused := err != nil && said == "Failed" && sec == "8021x"
		if said == "Failed" || said == "ok" {
			cause, sae, cut := r.joinCause(ssid, start)
			if sae && sec == "psk" {
				return true, false, wrongPassphrase(cred)
			}
			if cut && !cleared && more {
				cleared, asked, again = true, false, false
				e := r.clearCut(p, end)
				if r.logf != nil {
					r.logf("wifi: joining %q: the kernel kept an attempt iwd gave up while it was authenticating and turns every connection down; Wi-Fi turned off and on (%v)", ssid, cmp.Or[error](e, errors.New("ok")))
				}
				continue
			}
			if cause != nil {
				e = cause
			}
		}
		return refused, err != nil && state == "connecting", e
	}
}

// wrongPassphrase is what the user is told of a passphrase the network
// turned down: the one typed is wrong, or the network's changed.
func wrongPassphrase(cred ui.WifiArgs) error {
	if cred.Passphrase == "" {
		return errors.New(ui.ErrNeedPassphrase)
	}
	return errors.New(tr.T("Connection failed: wrong passphrase"))
}

// The kernel's (mac80211's mlme.c) lines of a connection attempt that
// say which 802.11 step failed, and iwd's events.
var (
	wifiAuthTimeout  = regexp.MustCompile(`: authentication with \S+ timed out`)
	wifiAssocTimeout = regexp.MustCompile(`: association with \S+ timed out`)
	wifiDenied       = regexp.MustCompile(`denied authentication \(status (\d+)\)|denied association \(code=(\d+)\)|RX (?:Re)?AssocResp from \S+ \(capab=\S+ status=([1-9]\d*)`)
	wifiAuthDenied   = regexp.MustCompile(`(\S+): (\S+) denied authentication \(status (\d+)\)`)
	wifiAttempt      = regexp.MustCompile(`wlan\d+: |ath10k|event: connect-|event: state, |Error loading`)
	macAddr          = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{2}:){5}[0-9a-f]{2}\b`)
	wifiAuthCut      = regexp.MustCompile(`: aborting authentication with \S+ by local choice`)
	wifiTry          = regexp.MustCompile(`: (?:authenticate|associate) with \S+`)
	wifiAuthStart    = regexp.MustCompile(`: authenticate with \S+`)
	wifiAuthDone     = regexp.MustCompile(`: authenticated$`)
)

// joinCause is what the log since start says of a failed join: the last
// 802.11 step that failed, nil when it names none; sae: that step was the
// access point turning down the WPA3 (SAE) authentication's Confirm, which
// only a passphrase other than its own makes it do. hostapd answers that
// Confirm with status 15 from 2.11 on, 1 before (ieee802_11.c,
// handle_auth_sae; iwd: "most likely the password is wrong", sae.c); iwd
// authenticates by SAE or Open System, so 15 is SAE's alone, and 1 is
// taken as the Confirm's only from an access point that offers SAE (an
// Open System authentication gets 1 for other reasons, hostapd's MAC
// list among them). cut: the kernel's last step was an authentication
// given up at iwd's word, no try on the air after it: iwd interrupted an
// attempt (its autoconnect's, for another network) that had sent
// Connect, and gave it up with a Deauthenticate (netdev.c,
// netdev_disconnect), which the kernel's own connection outlives
// (cfg80211's SME: cfg80211_process_deauth frees it only once connected),
// turning every Connect after it down until the interface goes down
// (cfg80211_connect, cfg80211_sme_connect); iwd answers each Failed. The
// attempt's lines go into the Shell's log, addresses masked.
func (r *iwdRadio) joinCause(ssid string, start time.Time) (cause error, sae, cut bool) {
	if r.journal == nil {
		return nil, false, false
	}
	var seen []string
	for _, l := range r.journal(start.Add(-time.Second)) {
		if !wifiAttempt.MatchString(l) {
			continue
		}
		seen = append(seen, macAddr.ReplaceAllString(l, "<mac>"))
		switch {
		case wifiAuthCut.MatchString(l):
			cut = true
		case wifiTry.MatchString(l):
			cut = false
		}
		switch m := wifiDenied.FindStringSubmatch(l); {
		case wifiAuthTimeout.MatchString(l):
			cause, sae = errors.New(tr.T("Connection failed: the access point did not answer the phone (802.11 authentication timed out)")), false
		case wifiAssocTimeout.MatchString(l):
			cause, sae = errors.New(tr.T("Connection failed: the access point did not answer the phone (802.11 association timed out)")), false
		case m != nil:
			cause = errors.New(tr.T("Connection failed: the access point turned the phone away (802.11 status %s)", m[1]+m[2]+m[3]))
			a := wifiAuthDenied.FindStringSubmatch(l)
			sae = a != nil && (a[3] == "15" || a[3] == "1" && r.sae != nil && r.sae(a[1], a[2]))
		}
	}
	if r.logf != nil && len(seen) > 0 {
		if len(seen) > 24 {
			seen = seen[len(seen)-24:]
		}
		r.logf("wifi: joining %q: iwd's and the kernel's lines of the attempt:\n  %s", ssid, strings.Join(seen, "\n  "))
	}
	return cause, sae, cut
}

// iwdJournal is the journal's lines of iwd and the kernel since a time
// (the zero time: this boot's).
func iwdJournal(since time.Time) []string {
	// The join's error waits for this.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	when := []string{"--since", fmt.Sprintf("@%d", since.Unix())}
	if since.IsZero() {
		when = []string{"-b"}
	}
	args := append(append([]string{"--no-pager", "-o", "cat"}, when...), "_SYSTEMD_UNIT=iwd.service", "+", "_TRANSPORT=kernel")
	out, _ := exec.CommandContext(ctx, "journalctl", args...).Output()
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

// iwdHoldPoll: how often clearCut looks at the station, the scan iwd
// starts on power-up being the time it has to turn autoconnect off.
const iwdHoldPoll = 20 * time.Millisecond

// clearCut has the kernel drop the connection it kept of an attempt iwd
// gave up while authenticating (joinCause): Wi-Fi off and on. Until end it
// waits for iwd to see the network at p again, with autoconnect off
// before the scan iwd starts ends, so the Connect that follows interrupts
// no attempt of iwd's own: a Disconnect while the station is on its way
// nowhere only turns autoconnect off (station.c, station_dbus_disconnect),
// and the Connect that starts turns it on again. The station on its way
// already, it gives that attempt iwdAuthTime to be past its
// authentication.
func (r *iwdRadio) clearCut(p dbus.ObjectPath, end time.Time) error {
	if err := r.setEnabled(false); err != nil {
		return err
	}
	if err := r.setEnabled(true); err != nil {
		return err
	}
	var held bool
	var going time.Time
	for ; time.Now().Before(end); time.Sleep(iwdHoldPoll) {
		o, err := r.load()
		if err != nil {
			return err
		}
		dev := o.device()
		state, _ := o.prop(dev, iwdSta, "State").(string)
		at, _ := o.prop(dev, iwdSta, "ConnectedNetwork").(dbus.ObjectPath)
		switch {
		case state == "disconnected" && !held:
			sta := r.bus.Object(iwdName, dev)
			if held = busCall(sta, iwdSta+".Disconnect").Err == nil; held {
				_ = busCall(sta, iwdSta+".Scan").Err
			}
		case state == "connecting" && at != p && going.IsZero():
			going = time.Now()
		}
		if o.prop(p, iwdNet, "Name") != nil && (held || at == p || !going.IsZero() && time.Since(going) > iwdAuthTime) {
			return nil
		}
	}
	return errors.New("the network did not come back in time")
}

// iwdAuthTime bounds the Open System authentication of an attempt that
// sent Connect: mac80211 tries three times, waiting half a second at most
// for each answer (mlme.c, IEEE80211_AUTH_TIMEOUT_LONG).
const iwdAuthTime = 3 * time.Second

// settle waits, until end, while the station is on its way to p, and
// tells whether it got there and its state.
func (r *iwdRadio) settle(p dbus.ObjectPath, end time.Time) (bool, string) {
	for {
		o, err := r.load()
		if err != nil {
			return false, "unknown"
		}
		dev := o.device()
		state, _ := o.prop(dev, iwdSta, "State").(string)
		if at, _ := o.prop(dev, iwdSta, "ConnectedNetwork").(dbus.ObjectPath); at != p {
			if at != "" {
				state += " to another network"
			}
			return false, state
		}
		if state == "connected" || state == "roaming" {
			return true, state
		}
		if state != "connecting" || !time.Now().Before(end) {
			return false, state
		}
		time.Sleep(iwdPoll)
	}
}

// reconnect has the station leave the network it is on and join it
// again, which in iwd 3.12 is the only way to have it ask for a DHCP lease
// (wifilease.go); it names the network. Disconnect turns iwd's autoconnect
// off and only a Connect that starts turns it on again (station.c,
// station_dbus_disconnect, station_connect_network), so a station that did
// not get back is powered off and on, which turns it on.
func (r *iwdRadio) reconnect() (string, error) {
	o, err := r.load()
	if err != nil {
		return "", err
	}
	dev := o.device()
	p, _ := o.prop(dev, iwdSta, "ConnectedNetwork").(dbus.ObjectPath)
	ssid, _ := o.prop(p, iwdNet, "Name").(string)
	if dev == "" || p == "" {
		return "", errors.New("on no network")
	}
	if err := busCall(r.bus.Object(iwdName, dev), iwdSta+".Disconnect").Err; err != nil {
		return ssid, err
	}
	end := time.Now().Add(cmp.Or(r.joinTime, iwdJoinTime))
	ctx, cancel := context.WithDeadline(context.Background(), end)
	err = r.bus.Object(iwdName, p).CallWithContext(ctx, iwdNet+".Connect", 0).Err
	cancel()
	on, state := r.settle(p, end)
	if on {
		return ssid, nil
	}
	err = fmt.Errorf("iwd answered %s, the station is %s", iwdSaid(err), state)
	if e := r.setEnabled(false); e != nil {
		return ssid, fmt.Errorf("%w; Wi-Fi not turned off and on (%v)", err, e)
	}
	if e := r.setEnabled(true); e != nil {
		return ssid, fmt.Errorf("%w; Wi-Fi turned off, not on again (%v)", err, e)
	}
	return ssid, fmt.Errorf("%w; Wi-Fi turned off and on", err)
}

// iwdSaid is iwd's answer by its error's name, "ok" for none.
func iwdSaid(err error) string {
	var de dbus.Error
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, new(iwdRefused)):
		return iwdAsked
	case errors.As(err, &de):
		return strings.TrimPrefix(de.Name, iwdName+".")
	}
	return err.Error()
}

// iwdConnectErr is what the user is told of a Connect that left the
// station off the network, by iwd's error: those of Network.Connect in
// iwd 3.12 (dbus.c, network.c, station.c; network-api.txt names Busy and
// Timeout too, which that code does not send), those of
// Station.ConnectHiddenNetwork, and iwdRefused.
func iwdConnectErr(err error, sec string, cred ui.WifiArgs) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New(tr.T("Connection failed: the network did not answer in time"))
	}
	switch iwdSaid(err) {
	case "Failed":
		if sec == "8021x" && cred.Identity != "" {
			// EAP turned down is Failed like every other failure.
			return errors.New(tr.T("Connection failed: wrong user name or password, or the server's certificate is not for %s", cred.Domain))
		}
		return errors.New(tr.T("Connection failed; try again"))
	case "Aborted":
		return errors.New(tr.T("The connection was interrupted"))
	case "InProgress", "Busy":
		return errors.New(tr.T("Wi-Fi is busy with another connection; try again shortly"))
	case "NotSupported", "NotAvailable":
		return errors.New(tr.T("This phone cannot join this network: its security is not supported"))
	case "Timeout":
		return errors.New(tr.T("Connection failed: the network did not answer in time"))
	case "InvalidFormat":
		return errors.New(tr.T("The password takes letters, digits and symbols only"))
	case "NoAgent", "NotConfigured", iwdAsked:
		if sec == "psk" && cred.Passphrase == "" {
			return errors.New(ui.ErrNeedPassphrase)
		}
		if sec == "8021x" && cred.Identity == "" {
			return errors.New(ui.ErrNeedCredentials)
		}
	case "NotFound":
		return errors.New(tr.T("Out of range"))
	case "ServiceSetOverlap":
		return errors.New(tr.T("Two networks nearby have this name, one open and one protected"))
	case "NotHidden":
		return errors.New(tr.T("The network is not hidden: pick it in the list"))
	case "AlreadyProvisioned":
		return errors.New(tr.T("The network is saved already: pick it in the list"))
	}
	return fmt.Errorf(tr.T("Connection failed: %w"), err)
}

// iwdAgent is the Shell's agent for iwd (net.connman.iwd.Agent): the
// network files have the secrets, and it refuses every request iwd sends
// it, counting them by network. The refusal is what it is for: iwd keeps
// a network's settings as a Connect read them, until an attempt ends or a
// request to the agent fails (network.c: network_settings_load,
// network_disconnected, passphrase_callback). Without an agent the
// Connect asked about after a wrong passphrase keeps the wrong one, and
// the file with the right one written next is not read.
type iwdAgent struct {
	mu sync.Mutex
	n  map[dbus.ObjectPath]int
}

var errIwdCanceled = dbus.NewError(iwdName+".Agent.Error.Canceled", nil)

// iwdRefused is iwd's Aborted after the Shell's agent refused it a secret
// of the network, which without an agent it answers NoAgent.
type iwdRefused struct{ error }

const iwdAsked = "Aborted (it asked the agent for a secret)"

// asks counts iwd's requests for the network at p so far.
func (a *iwdAgent) asks(p dbus.ObjectPath) int {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.n[p]
}

func (a *iwdAgent) refuse(p dbus.ObjectPath) *dbus.Error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.n[p]++
	return errIwdCanceled
}

func (a *iwdAgent) Release() *dbus.Error      { return nil }
func (a *iwdAgent) Cancel(string) *dbus.Error { return nil }

func (a *iwdAgent) RequestPassphrase(p dbus.ObjectPath) (string, *dbus.Error) {
	return "", a.refuse(p)
}

func (a *iwdAgent) RequestPrivateKeyPassphrase(p dbus.ObjectPath) (string, *dbus.Error) {
	return "", a.refuse(p)
}

func (a *iwdAgent) RequestUserNameAndPassword(p dbus.ObjectPath) (string, string, *dbus.Error) {
	return "", "", a.refuse(p)
}

func (a *iwdAgent) RequestUserPassword(p dbus.ObjectPath, _ string) (string, *dbus.Error) {
	return "", a.refuse(p)
}

// agentUp registers the Shell's agent with iwd before each join: an iwd
// that restarted has none, and iwd takes one agent from each client
// (AlreadyExists for another). nil: none, iwd answering NoAgent instead.
func (r *iwdRadio) agentUp() *iwdAgent {
	var err error
	r.mu.Lock()
	if r.agent == nil {
		a := &iwdAgent{n: map[dbus.ObjectPath]int{}}
		if err = r.bus.Export(a, iwdAgentPath, iwdName+".Agent"); err == nil {
			r.agent = a
		}
	}
	a := r.agent
	r.mu.Unlock()
	if err == nil {
		err = busCall(r.bus.Object(iwdName, iwdAgents), iwdName+".AgentManager.RegisterAgent", iwdAgentPath).Err
	}
	if err == nil || iwdSaid(err) == "AlreadyExists" {
		return a
	}
	if r.logf != nil {
		r.logf("wifi: no agent with iwd: %v", err)
	}
	return nil
}

// forget has iwd forget the network ssid (forgetOnce), again where iwd
// left the bus under it.
func (r *iwdRadio) forget(ssid string) error {
	return r.askAgain(fmt.Sprintf("forgetting %q", ssid), nil, func() error { return r.forgetOnce(ssid) })
}

func (r *iwdRadio) forgetOnce(ssid string) error {
	o, err := r.load()
	if err != nil {
		return err
	}
	for p, ifs := range o {
		if _, ok := ifs[iwdKnown]; ok && o.prop(p, iwdKnown, "Name") == ssid {
			return busCall(r.bus.Object(iwdName, p), iwdKnown+".Forget").Err
		}
	}
	return nil
}

// startAP makes the last Wi-Fi device an access point (the selftest on the
// emulator's simulated radios); one already up under that name stays. With
// iwd's network configuration on (the image's main.conf) the access point
// takes an address from iwd's pool and hands out others by DHCP.
func (r *iwdRadio) startAP(ssid, pass string) error {
	var devs []dbus.ObjectPath
	var o iwdObjs
	for end := time.Now().Add(10 * time.Second); len(devs) < 2; time.Sleep(200 * time.Millisecond) {
		var err error
		if o, err = r.load(); err != nil {
			return err
		}
		if devs = o.devices(); len(devs) < 2 && time.Now().After(end) {
			return fmt.Errorf("%d Wi-Fi devices, need two", len(devs))
		}
	}
	last := devs[len(devs)-1]
	if o.prop(last, iwdAP, "Started") == true && o.prop(last, iwdAP, "Name") == ssid {
		return nil
	}
	ap := r.bus.Object(iwdName, last)
	if err := busCall(ap, "org.freedesktop.DBus.Properties.Set", iwdDevice, "Mode", dbus.MakeVariant("ap")).Err; err != nil {
		return err
	}
	start := func() error { return busCall(ap, iwdAP+".Start", ssid, pass).Err }
	if psk, err := wpaPSK(ssid, pass); err == nil && os.MkdirAll(iwdAPDir, 0o700) == nil {
		profile := filepath.Join(iwdAPDir, ssid+".ap")
		if os.WriteFile(profile, []byte(testAPProfile(psk)), 0o600) == nil {
			start = func() error {
				err := busCall(ap, iwdAP+".StartProfile", ssid).Err
				_ = os.Remove(profile)
				return err
			}
		}
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		err := start()
		if err == nil || time.Now().After(end) {
			return err
		}
	}
}

// wifiAPOff says why wifi-ap cannot put the selftest's access point up, ""
// when it can: the simulated Wi-Fi's, or iwd's on a second Wi-Fi device
// (startAP), never on the phone's own.
func (c *Core) wifiAPOff() string {
	switch w := c.wifi.(type) {
	case *simWifi:
		return ""
	case *iwdRadio:
		o, err := w.load()
		if err != nil {
			return "iwd: " + err.Error()
		}
		if n := len(o.devices()); n < 2 {
			return fmt.Sprintf("iwd has %d Wi-Fi devices, and the access point takes a second one (the emulator's simulated radios)", n)
		}
		return ""
	}
	return "the Shell runs no Wi-Fi here"
}

// testAPNet is the selftest access point's network: no rule counts it as a
// phone's hotspot (metered.HotspotAddress), and the phone's own hotspot
// (apAddress) starts below it.
const testAPNet = "192.168.80.1/24"

// testAPProfile fixes the selftest access point's address (iwd would pick
// one from 192.168.0.0/16, now and then Android's hotspot range) and, without
// a Gateway, gives its clients no router.
func testAPProfile(psk []byte) string {
	ip, n, _ := net.ParseCIDR(testAPNet)
	return "[Security]\nPreSharedKey=" + hex.EncodeToString(psk) + "\n\n[IPv4]\nAddress=" + ip.String() + "\nNetmask=" + net.IP(n.Mask).String() + "\n"
}
