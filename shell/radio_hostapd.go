package shell

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/kario-os/kario/subproc"
	"golang.org/x/sys/unix"
)

// The emulator's enterprise Wi-Fi access point for the selftest: hostapd
// (BSD-3-Clause, a test package of the image) with its own EAP server,
// PEAP and TTLS, on a simulated radio iwd leaves alone (the third
// mac80211_hwsim radio; the image's iwd ignores it). Its CA and the
// server's certificate are made here, at test time, so no key is in git;
// while it is up iwd checks enterprise servers against that CA. The same
// radio has the selftest's WPA2 and WPA3 personal access points on 2.4
// and 5 GHz (startPSK), one access point at a time.

const hostapdBin = "/usr/sbin/hostapd"

// eapTestDir holds the access point's files. iwd reads the CA from it and
// has a /tmp of its own (PrivateTmp), where the selftest's run directory is.
const eapTestDir = "/run/phone-eap-test"

// testNetConf ends the access point's network file: the phone's address on
// it, which runs no DHCP server (iwd reports a network connected once IPv4
// is configured), and no autoconnect: iwd's other radio on the emulator
// would join with the same address, and the address conflict makes the
// selftest's own connect fail.
const testNetConf = "[IPv4]\nAddress=192.168.250.2\nNetmask=255.255.255.0\n[Settings]\nAutoConnect=false\n"

// freeRadio is a Wi-Fi interface iwd does not manage.
func (r *iwdRadio) freeRadio() (string, error) {
	o, err := r.load()
	if err != nil {
		return "", err
	}
	managed := map[string]bool{}
	for _, d := range o.devices() {
		if n, _ := o.prop(d, iwdDevice, "Name").(string); n != "" {
			managed[n] = true
		}
	}
	ents, _ := os.ReadDir("/sys/class/net")
	for _, e := range ents {
		if _, err := os.Stat(filepath.Join("/sys/class/net", e.Name(), "wireless")); err == nil && !managed[e.Name()] {
			return e.Name(), nil
		}
	}
	return "", errors.New("no Wi-Fi radio outside iwd")
}

// canEAP: hostapd is installed and has a radio.
func (r *iwdRadio) canEAP() bool {
	if _, err := os.Stat(hostapdBin); err != nil {
		return false
	}
	_, err := r.freeRadio()
	return err == nil
}

// startEAP puts the access point up in dir; the server takes user with
// pass inside PEAP (MSCHAPv2) or TTLS (MSCHAPv2 or PAP) and has a
// certificate for domain. One of the selftest's access points up on the
// radio already goes down first.
func (r *iwdRadio) startEAP(dir, ssid, user, pass, domain string) error {
	r.stopEAP().wait(time.Now().Add(5 * time.Second))
	iface, err := r.freeRadio()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	caPEM, certPEM, keyPEM, err := testCerts(domain)
	if err != nil {
		return err
	}
	path := func(name string) string { return filepath.Join(dir, name) }
	conf := fmt.Sprintf("interface=%s\ndriver=nl80211\nssid=%s\nhw_mode=g\nchannel=6\nauth_algs=1\n"+
		"wpa=2\nwpa_key_mgmt=WPA-EAP\nrsn_pairwise=CCMP\nieee8021x=1\neap_server=1\n"+
		"eap_user_file=%s\nca_cert=%s\nserver_cert=%s\nprivate_key=%s\n",
		iface, ssid, path("eap_user"), path("ca.pem"), path("server.pem"), path("server.key"))
	users := fmt.Sprintf("* PEAP,TTLS\n%q MSCHAPV2,TTLS-MSCHAPV2,TTLS-PAP %q [2]\n", user, pass)
	for name, data := range map[string][]byte{"ca.pem": caPEM, "server.pem": certPEM, "server.key": keyPEM, "eap_user": []byte(users), "hostapd.conf": []byte(conf)} {
		mode := os.FileMode(0o600)
		if name == "ca.pem" {
			mode = 0o644
		}
		if err := os.WriteFile(path(name), data, mode); err != nil {
			return err
		}
	}
	if err := r.upAP(dir, iface, ssid); err != nil {
		return err
	}
	r.mu.Lock()
	r.testCA, r.testNet = path("ca.pem"), ssid
	r.mu.Unlock()
	return nil
}

// upAP runs hostapd with dir's hostapd.conf on iface, for the network
// ssid, until the access point is up.
func (r *iwdRadio) upAP(dir, iface, ssid string) error {
	log := filepath.Join(dir, "hostapd.log")
	logf, err := os.Create(log)
	if err != nil {
		return err
	}
	exited, err := r.runEAP(logf, hostapdBin, filepath.Join(dir, "hostapd.conf"))
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.eap.ssid = ssid
	r.mu.Unlock()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		raw, _ := os.ReadFile(log)
		if strings.Contains(string(raw), "AP-ENABLED") {
			return nil
		}
		select {
		case <-exited:
			return fmt.Errorf("hostapd on %s exited: %s", iface, strings.TrimSpace(string(raw)))
		default:
		}
		if time.Now().After(end) {
			return fmt.Errorf("hostapd on %s did not come up: %s", iface, strings.TrimSpace(string(raw)))
		}
	}
}

// startPSK puts a WPA2- or WPA3-Personal access point up in dir (pskConf),
// on 5 GHz under country, else the US (5 GHz's first channels are not an
// access point's in the world domain), whose domain the access point's
// end gives back. Like the enterprise one it hands out no addresses
// (testNetConf). One of the selftest's access points up on the radio
// already goes down first.
func (r *iwdRadio) startPSK(dir, ssid, pass string, wpa3, ghz5 bool, country string) error {
	r.stopEAP().wait(time.Now().Add(5 * time.Second))
	iface, err := r.freeRadio()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	world := ghz5 && country == ""
	if world {
		country = "US"
	}
	if err := os.WriteFile(filepath.Join(dir, "hostapd.conf"), []byte(pskConf(iface, ssid, pass, wpa3, ghz5, country)), 0o600); err != nil {
		return err
	}
	if err := r.upAP(dir, iface, ssid); err != nil {
		r.stopEAP().wait(time.Now().Add(5 * time.Second))
		if world {
			_ = setRegCountry("00")
		}
		return err
	}
	r.mu.Lock()
	if r.eap != nil {
		r.eap.world = world
	}
	r.testNet = ssid
	r.mu.Unlock()
	return nil
}

// pskConf is hostapd's configuration of a personal access point on iface:
// WPA2 (PSK) or WPA3 (SAE only, with the management frame protection WPA3
// requires); 2.4 GHz (channel 6) or 5 GHz (channel 36) with the country
// set, which the access point advertises (802.11d). The SSID goes in hex
// (ssid2): spaces and UTF-8 as they are.
func pskConf(iface, ssid, pass string, wpa3, ghz5 bool, country string) string {
	band := "hw_mode=g\nchannel=6\n"
	if ghz5 {
		band = "hw_mode=a\nchannel=36\ncountry_code=" + country + "\nieee80211d=1\n"
	}
	akm := "wpa_key_mgmt=WPA-PSK\n"
	if wpa3 {
		akm = "wpa_key_mgmt=SAE\nieee80211w=2\n"
	}
	return fmt.Sprintf("interface=%s\ndriver=nl80211\nssid2=%s\nutf8_ssid=1\n%sauth_algs=1\nwpa=2\n%srsn_pairwise=CCMP\nwpa_passphrase=%s\n",
		iface, hex.EncodeToString([]byte(ssid)), band, akm, pass)
}

// stopPSK takes the access point of the network ssid down, and gives the
// radios the world domain back where startPSK set the US's.
func (r *iwdRadio) stopPSK(ssid string) error {
	r.mu.Lock()
	ap := r.eap
	r.mu.Unlock()
	if ap == nil || ap.ssid != ssid {
		return fmt.Errorf("no access point of %q up", ssid)
	}
	r.stopEAP().wait(time.Now().Add(5 * time.Second))
	if ap.world {
		return setRegCountry("00")
	}
	return nil
}

// apNet names the network of the hostapd access point ("": none is up).
func (r *iwdRadio) apNet() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.eap == nil {
		return ""
	}
	return r.eap.ssid
}

// holdAP stops the access point's hostapd (SIGSTOP), or has it go on: held,
// the access point still beacons (the kernel sends the beacons) but
// answers no station's authentication.
func (r *iwdRadio) holdAP(hold bool) error {
	r.mu.Lock()
	ap := r.eap
	r.mu.Unlock()
	if ap == nil {
		return errors.New("no hostapd access point up")
	}
	sig := syscall.SIGCONT
	if hold {
		sig = syscall.SIGSTOP
	}
	return ap.cmd.Process.Signal(sig)
}

// listed: iwd lists networks of these names (the ones its last scan saw).
func (r *iwdRadio) listed(ssids ...string) bool {
	o, err := r.load()
	if err != nil {
		return false
	}
	for _, s := range ssids {
		if o.network(o.device(), s) == "" {
			return false
		}
	}
	return true
}

// setOutHeld has the station set out for the network held, the hostapd
// access point's, with hostapd held, as iwd's autoconnect sets out for a
// saved network; first gets iwd's answer to that Connect. Disconnect turns
// autoconnect off before (the station idle, that is all it does:
// station.c, station_dbus_disconnect), so iwd goes for neither of the
// networks provisioned then, both with the passphrase pass: held, with
// testNetConf, and ssid, whose join is then no more than its Connect.
func (r *iwdRadio) setOutHeld(held, ssid, pass string) (first <-chan error, err error) {
	o, err := r.load()
	if err != nil {
		return nil, err
	}
	dev := o.device()
	p, q := o.network(dev, held), o.network(dev, ssid)
	if p == "" || q == "" {
		return nil, fmt.Errorf("iwd lists no %q or %q", held, ssid)
	}
	if err := busCall(r.bus.Object(iwdName, dev), iwdSta+".Disconnect").Err; err != nil {
		return nil, err
	}
	if err := r.provision(p, r.file(held, "psk"), "[Security]\nPassphrase="+pass+"\n"+testNetConf); err != nil {
		return nil, err
	}
	if err := r.provision(q, r.file(ssid, "psk"), "[Security]\nPassphrase="+pass+"\n"); err != nil {
		return nil, err
	}
	if err := r.holdAP(true); err != nil {
		return nil, err
	}
	c := make(chan error, 1)
	go func() { c <- busCall(r.bus.Object(iwdName, p), iwdNet+".Connect").Err }()
	return c, nil
}

// settingOut: the station is on its way to the network ssid.
func (r *iwdRadio) settingOut(ssid string) bool {
	o, err := r.load()
	if err != nil {
		return false
	}
	dev := o.device()
	n, _ := o.prop(dev, iwdSta, "ConnectedNetwork").(dbus.ObjectPath)
	return o.prop(dev, iwdSta, "State") == "connecting" && o.prop(n, iwdNet, "Name") == ssid
}

// kernelTail is the kernel's log from where it was opened on: next gives
// the lines logged since its last call.
type kernelTail interface {
	next() []string
	Close() error
}

// kmsgTail reads /dev/kmsg without waiting: each read is one record,
// "prio,seq,usec,flags;text" and the text's key=value lines.
type kmsgTail struct{ fd int }

func openKmsg() (kernelTail, error) {
	fd, err := unix.Open("/dev/kmsg", unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if _, err := unix.Seek(fd, 0, unix.SEEK_END); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return &kmsgTail{fd: fd}, nil
}

func (k *kmsgTail) next() []string {
	var lines []string
	buf := make([]byte, 8192)
	for {
		n, err := unix.Read(k.fd, buf)
		if err == unix.EPIPE {
			// Records went before they were read; the next read is the
			// oldest left.
			continue
		}
		if err != nil || n <= 0 {
			return lines
		}
		if _, text, ok := strings.Cut(string(buf[:n]), ";"); ok {
			text, _, _ = strings.Cut(text, "\n")
			lines = append(lines, text)
		}
	}
}

func (k *kmsgTail) Close() error { return unix.Close(k.fd) }

// kernelAuthing: after these lines of mac80211's the station is
// authenticating, it was before them (was): an authentication set out on
// and not yet timed out, given up, turned down or done.
func kernelAuthing(was bool, lines []string) bool {
	for _, l := range lines {
		switch {
		case wifiAuthStart.MatchString(l):
			was = true
		case wifiAuthTimeout.MatchString(l), wifiAuthCut.MatchString(l), wifiDenied.MatchString(l), wifiAuthDone.MatchString(l):
			was = false
		}
	}
	return was
}

// apHolds: iwd's access point (startAP, the last device) has the phone's
// station among its own (the kernel's stations of the access point, as
// its diagnostics list them).
func (r *iwdRadio) apHolds() (bool, error) {
	o, err := r.load()
	if err != nil {
		return false, err
	}
	devs := o.devices()
	if len(devs) < 2 {
		return false, fmt.Errorf("%d Wi-Fi devices, need two", len(devs))
	}
	phone, _ := o.prop(o.phone(), iwdDevice, "Address").(string)
	var stas []map[string]dbus.Variant
	if err := busCall(r.bus.Object(iwdName, devs[len(devs)-1]), iwdAPDiag+".GetDiagnostics").Store(&stas); err != nil {
		return false, err
	}
	for _, s := range stas {
		if a, _ := s["Address"].Value().(string); phone != "" && strings.EqualFold(a, phone) {
			return true, nil
		}
	}
	return false, nil
}

// leaveAP has the station leave the network ssid of iwd's access point
// (startAP), with the passphrase pass, and waits until end for the access
// point to let it go, as the station's next association there needs: iwd's
// access point keeps a station whose Deauthentication it missed (ap.c
// has no inactivity timeout), and turns that station's next association
// to no 4-way handshake (ap_associate_sta_cb: NEW_STATION/SET_STATION
// failed), which iwd takes for a wrong passphrase. One that has not let go
// by end goes down and up again, which drops its stations (restarted).
func (r *iwdRadio) leaveAP(ssid, pass string, end time.Time) (restarted bool, err error) {
	o, err := r.load()
	if err != nil {
		return false, err
	}
	if err := busCall(r.bus.Object(iwdName, o.device()), iwdSta+".Disconnect").Err; err != nil {
		return false, err
	}
	for {
		holds, err := r.apHolds()
		if err != nil || !holds {
			return false, err
		}
		if time.Now().After(end) {
			break
		}
		time.Sleep(iwdHoldPoll)
	}
	devs := o.devices()
	if err := busCall(r.bus.Object(iwdName, devs[len(devs)-1]), iwdAP+".Stop").Err; err != nil {
		return true, err
	}
	return true, r.startAP(ssid, pass)
}

// eapAP is the access point's hostapd: gone is closed once it is. ssid
// is its network's; world: it set the US's domain for 5 GHz over the
// world's (startPSK).
type eapAP struct {
	cmd   *exec.Cmd
	gone  chan struct{}
	ssid  string
	world bool
}

// runEAP starts hostapd (prog) with its output to log, which it closes
// once hostapd is gone.
func (r *iwdRadio) runEAP(log *os.File, prog string, args ...string) (gone <-chan struct{}, err error) {
	cmd := exec.Command(prog, args...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	if err := subproc.Start(cmd); err != nil {
		log.Close()
		return nil, err
	}
	ap := &eapAP{cmd: cmd, gone: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		log.Close()
		close(ap.gone)
	}()
	r.mu.Lock()
	r.eap = ap
	r.mu.Unlock()
	return ap.gone, nil
}

// stopEAP takes the access point down with the signal its parent's death
// sends it.
func (r *iwdRadio) stopEAP() helperProc {
	r.mu.Lock()
	defer r.mu.Unlock()
	ap := r.eap
	r.eap, r.testCA, r.testNet = nil, "", ""
	if ap == nil {
		return helperProc{}
	}
	_ = ap.cmd.Process.Signal(syscall.SIGTERM)
	return helperProc{done: ap.gone, kill: ap.cmd.Process.Kill}
}

// testCerts makes a CA and a server certificate for domain (RSA, which
// every TLS stack takes), valid for a day. The server's names its issuer's
// key (the authority key ID, from the parsed CA: Go fills the CA's subject
// key ID in only there): Linux before 5.17 finds a certificate's issuer by
// nothing else, and iwd checks the chain in the kernel's keyrings.
func testCerts(domain string) (caPEM, certPEM, keyPEM []byte, err error) {
	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, nil, err
	}
	now := time.Now()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Kario selftest CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, nil, nil, err
	}
	if ca, err = x509.ParseCertificate(caDER); err != nil {
		return nil, nil, nil, err
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, nil, err
	}
	srv := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: domain}, DNSNames: []string{domain},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	srvDER, err := x509.CreateCertificate(rand.Reader, srv, ca, &key.PublicKey, caKey)
	if err != nil {
		return nil, nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER}),
		pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), nil
}
