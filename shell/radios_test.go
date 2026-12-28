package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/metered"
	"github.com/kario-os/kario/obex"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// A protected network asks for its passphrase once, a wrong one fails, and
// forgetting it asks again; a device with a screen is paired only when the
// user confirms its code, a headset without one.
func TestSimulatedRadios(t *testing.T) {
	t.Parallel()
	w := newSimWifi()
	if err := w.connect("Kario-Office", ui.WifiArgs{}); err == nil || err.Error() != ui.ErrNeedPassphrase {
		t.Fatalf("no passphrase: %v", err)
	}
	if err := w.connect("Kario-Office", ui.WifiArgs{Passphrase: "wrong-pass"}); err == nil {
		t.Fatal("a wrong passphrase connected")
	}
	if err := w.connect("Kario-Office", ui.WifiArgs{Passphrase: "kario1234"}); err != nil {
		t.Fatal(err)
	}
	st, _ := w.state()
	if st.State != "connected" || st.Address == "" || !st.Networks[0].Connected || !st.Networks[0].Known {
		t.Fatalf("after connecting: %+v", st)
	}
	_ = w.forget("Kario-Office")
	if err := w.connect("Kario-Office", ui.WifiArgs{}); err == nil || err.Error() != ui.ErrNeedPassphrase {
		t.Fatalf("forgotten network: %v", err)
	}

	var asked []uint32
	answer := false
	b := &simBT{enabled: true, confirm: func(_ string, code uint32, _ <-chan struct{}) (bool, bool) {
		asked = append(asked, code)
		return answer, !answer
	}}
	b.addPeer("Kario earbuds", false)
	b.addPeer("Car kit", true)
	_ = b.discover(true)
	st2, _ := b.state()
	if len(st2.Devices) != 2 {
		t.Fatalf("found %+v", st2.Devices)
	}
	if err := b.pair(st2.Devices[0].Address); err != nil || len(asked) != 0 {
		t.Fatalf("headset: %v, asked %v", err, asked)
	}
	if err := b.pair(st2.Devices[1].Address); !ui.Cancelled(err) || len(asked) != 1 {
		t.Fatalf("refused code: %v, asked %v", err, asked)
	}
	answer = true
	if err := b.pair(st2.Devices[1].Address); err != nil {
		t.Fatal(err)
	}
	_ = b.discover(false)
	if st3, _ := b.state(); len(st3.Devices) != 2 || !st3.Devices[1].Paired {
		t.Fatalf("paired devices: %+v", st3.Devices)
	}
}

// The case comparing the Wi-Fi list with its baseline sees the simulated
// radio's own three networks whatever earlier cases put in range (in a
// serial run it saw Kario-Corp and Kario-Test); they come back at its end,
// where they were.
func TestWifiSimOwn(t *testing.T) {
	t.Parallel()
	w := newSimWifi()
	w.addNetwork("Kario-Test", "kario-5678", "")
	w.addEnterprise("Kario-Corp", "alice@corp.kario.test", "corp-pass", "radius.kario.test")
	ssids := func() []string {
		var s []string
		for _, n := range w.nets {
			s = append(s, n.SSID)
		}
		return s
	}
	before := ssids()
	r := &Runner{C: &Core{wifi: w}, Out: &strings.Builder{}}
	if err := r.step("wifi-sim-own", ""); err != nil {
		t.Fatal(err)
	}
	if got, want := ssids(), []string{"Kario-Office", "Kario-Guest", "CMCC-8F2A"}; !slices.Equal(got, want) {
		t.Fatalf("in range %q, want %q", got, want)
	}
	if err := r.step("wifi-sim-own", ""); err == nil {
		t.Fatal("taken twice")
	}
	r.wifiSimBack()
	if got := ssids(); !slices.Equal(got, before) {
		t.Fatalf("after the case %q, want %q", got, before)
	}
	r.wifiSimBack()
	if got := ssids(); !slices.Equal(got, before) {
		t.Fatalf("put back twice: %q", got)
	}

	// The phone on a network a case put in range: nothing is taken.
	if err := w.connect("Kario-Test", ui.WifiArgs{Passphrase: "kario-5678"}); err != nil {
		t.Fatal(err)
	}
	if err := r.step("wifi-sim-own", ""); err == nil || !strings.Contains(err.Error(), "Kario-Test") {
		t.Fatalf("on Kario-Test: %v", err)
	}
	if got := ssids(); !slices.Equal(got, before) || r.wifiBack != nil {
		t.Fatalf("refused, yet in range %q", got)
	}
	if err := (&Runner{C: &Core{}, Out: io.Discard}).step("wifi-sim-own", ""); err == nil {
		t.Fatal("taken without the simulated Wi-Fi")
	}
}

func TestEnterpriseWifi(t *testing.T) {
	t.Parallel()
	w := newSimWifi()
	w.addEnterprise("Kario-Corp", "alice@corp.kario.test", "corp-pass", "radius.kario.test")
	ok := ui.WifiArgs{Identity: "alice@corp.kario.test", Passphrase: "corp-pass", Domain: "radius.kario.test"}
	for _, c := range []struct {
		cred ui.WifiArgs
		why  string
	}{
		{ui.WifiArgs{}, ui.ErrNeedCredentials},
		{ui.WifiArgs{Identity: ok.Identity, Passphrase: ok.Passphrase}, ui.ErrNeedCredentials},
		{ui.WifiArgs{Identity: ok.Identity, Passphrase: ok.Passphrase, Domain: "not a domain"}, tr.T("“%s” is not a domain name", "not a domain")},
		{ui.WifiArgs{Identity: ok.Identity, Passphrase: "x\nEAP-Method=MD5", Domain: ok.Domain}, tr.T("Line breaks are not allowed")},
		{ui.WifiArgs{Identity: ok.Identity, Passphrase: ok.Passphrase, Domain: ok.Domain, EAP: "md5"}, tr.T("Unknown EAP method %s", "md5")},
		{ui.WifiArgs{Identity: ok.Identity, Passphrase: ok.Passphrase, Domain: "evil.example"}, tr.T("Connection failed: the server's certificate is not for %s", "evil.example")},
		{ui.WifiArgs{Identity: ok.Identity, Passphrase: "wrong", Domain: ok.Domain}, tr.T("Connection failed: wrong user name or password")},
	} {
		if err := w.connect("Kario-Corp", c.cred); err == nil || err.Error() != c.why {
			t.Errorf("%+v: %v, want %q", c.cred, err, c.why)
		}
	}
	if err := w.connect("Kario-Corp", ok); err != nil {
		t.Fatal(err)
	}
	if err := w.connect("Kario-Corp", ui.WifiArgs{}); err != nil {
		t.Errorf("a known enterprise network asks again: %v", err)
	}
}

func TestEAPConfig(t *testing.T) {
	peap := eapConfig(ui.WifiArgs{Identity: "alice@corp.kario.test", Passphrase: "corp-pass", Domain: "radius.kario.test"}, systemCAs)
	for _, want := range []string{"EAP-Method=PEAP\n", "EAP-Identity=anonymous@corp.kario.test\n", "EAP-PEAP-CACert=" + systemCAs + "\n",
		"EAP-PEAP-ServerDomainMask=radius.kario.test\n", "EAP-PEAP-Phase2-Method=MSCHAPV2\n", "EAP-PEAP-Phase2-Identity=alice@corp.kario.test\n",
		"EAP-PEAP-Phase2-Password=corp-pass\n"} {
		if !strings.Contains(peap, want) {
			t.Errorf("PEAP file lacks %q:\n%s", want, peap)
		}
	}
	ttls := eapConfig(ui.WifiArgs{Identity: "bob", Passphrase: "p", Domain: "radius.kario.test", EAP: "ttls"}, systemCAs)
	for _, want := range []string{"EAP-Method=TTLS\n", "EAP-Identity=anonymous\n", "EAP-TTLS-Phase2-Method=Tunneled-MSCHAPv2\n"} {
		if !strings.Contains(ttls, want) {
			t.Errorf("TTLS file lacks %q:\n%s", want, ttls)
		}
	}
	pap := eapConfig(ui.WifiArgs{Identity: "bob", Passphrase: "p", Domain: "radius.kario.test", EAP: "ttls-pap"}, "/run/phone/eap-test/ca.pem")
	for _, want := range []string{"EAP-Method=TTLS\n", "EAP-TTLS-Phase2-Method=Tunneled-PAP\n", "EAP-TTLS-CACert=/run/phone/eap-test/ca.pem\n"} {
		if !strings.Contains(pap, want) {
			t.Errorf("TTLS/PAP file lacks %q:\n%s", want, pap)
		}
	}
	for _, want := range []string{"[IPv4]\nAddress=192.168.250.2\n", "[Settings]\nAutoConnect=false\n"} {
		if !strings.Contains(testNetConf, want) {
			t.Errorf("the test access point's file lacks %q:\n%s", want, testNetConf)
		}
	}
}

// Airplane mode turns the radios off but those the user turned on in it
// before, and its end restores the user's switches.
func TestAirplaneRadios(t *testing.T) {
	w, b := newSimWifi(), &simBT{enabled: true}
	wasW, wasB := airplaneRadios(w, b, true, sysSettings{KeepBT: true})
	if ws, _ := w.state(); !wasW || !wasB || ws.Enabled || !b.enabled {
		t.Fatalf("airplane on: was %v %v, wifi %v, bt %v", wasW, wasB, ws.Enabled, b.enabled)
	}
	airplaneRadios(w, b, false, sysSettings{AirplaneWifi: true, AirplaneBT: false})
	if ws, _ := w.state(); !ws.Enabled || b.enabled {
		t.Fatalf("airplane off: wifi %v, bt %v", ws.Enabled, b.enabled)
	}
}

// Airplane mode switched off before its radios have followed it on (the
// power menu twice in a second, as the selftest's call case does) brings
// Wi-Fi and Bluetooth back: the end waits for them and for the switches
// they recorded.
func TestAirplaneOnAndOffAtOnce(t *testing.T) {
	w, b := newSimWifi(), &simBT{enabled: true}
	ht := newHotspotTest(t, w)
	ht.c.bt = b
	var on, off bool
	ht.c.setAirplane(true, func(err error) { on = err == nil })
	ht.c.setAirplane(false, func(err error) { off = err == nil })
	ht.pump("airplane mode on and off", func() bool { return on && off })
	ws, _ := w.state()
	bs, _ := b.state()
	if !ws.Enabled || !bs.Enabled || ht.c.settings.Airplane {
		t.Fatalf("after airplane mode on and off: wifi %v, bluetooth %v, airplane %v", ws.Enabled, bs.Enabled, ht.c.settings.Airplane)
	}
}

// telephonyd refusing airplane mode (an emergency call) while its end is
// already asked for leaves Wi-Fi and Bluetooth be: the end brought back
// the switches an earlier airplane mode had recorded. Asked for once more
// behind them, airplane mode comes on as the last switch says.
func TestAirplaneRefusedWithItsEndQueued(t *testing.T) {
	w, b := newSimWifi(), &simBT{enabled: true}
	ht := newHotspotTest(t, w)
	ht.c.bt = b
	run, err := os.MkdirTemp("", "airplane-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	ht.c.cfg.RunDir = run
	var mu sync.Mutex
	var asked []string
	refuse := 0
	if _, err := wire.ServeHub(filepath.Join(run, svc.TelephonydSock), func(method string, params json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, method+" "+string(params))
		if method == svc.TelRadioSet && string(params) == `{"on":false}` && refuse > 0 {
			refuse--
			return nil, errors.New("an emergency call is in progress")
		}
		return map[string]bool{"ok": true}, nil
	}); err != nil {
		t.Fatal(err)
	}
	ht.c.tel = &telStatus{Radio: true}
	switches := func(ons ...bool) []error {
		errs, n := make([]error, len(ons)), 0
		mu.Lock()
		asked, refuse = nil, 1
		mu.Unlock()
		for i, on := range ons {
			ht.c.setAirplane(on, func(err error) { errs[i], n = err, n+1 })
		}
		ht.pump("airplane mode's switches", func() bool { return n == len(ons) })
		return errs
	}
	radios := func() (bool, bool) {
		ws, _ := w.state()
		bs, _ := b.state()
		return ws.Enabled, bs.Enabled
	}

	errs := switches(true, false)
	wifi, bt := radios()
	if errs[0] == nil || errs[0].Error() != tr.T("Not during an emergency call") || errs[1] != nil || !wifi || !bt || ht.c.settings.Airplane {
		t.Fatalf("refused, then off: %v, wifi %v, bluetooth %v, airplane %v", errs, wifi, bt, ht.c.settings.Airplane)
	}
	mu.Lock()
	if !slices.Equal(asked, []string{`radio.set {"on":false}`}) {
		t.Errorf("telephonyd was asked %q", asked)
	}
	mu.Unlock()

	errs = switches(true, false, true)
	wifi, bt = radios()
	s := ht.c.settings
	if errs[0] == nil || errs[1] != nil || errs[2] != nil || wifi || bt || !s.Airplane || !s.AirplaneWifi || !s.AirplaneBT {
		t.Fatalf("refused, off, on: %v, wifi %v, bluetooth %v, airplane %v, recorded %v %v", errs, wifi, bt, s.Airplane, s.AirplaneWifi, s.AirplaneBT)
	}
	if errs = switches(false); errs[0] != nil {
		t.Fatal(errs[0])
	}
	if wifi, bt = radios(); !wifi || !bt {
		t.Fatalf("after airplane mode: wifi %v, bluetooth %v", wifi, bt)
	}
}

// telephonyd refusing airplane mode reaches Settings in the user's
// language, never in telephonyd's words, which go to the log: an
// emergency call the Shell did not know of yet, no answer, telephonyd
// away. Before, Settings showed telephonyd's or the socket's English.
func TestAirplaneRefusalInTheUsersWords(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	i18n.SetLang(i18n.SimplifiedChinese)
	ht := newHotspotTest(t, newSimWifi())
	run, err := os.MkdirTemp("", "airplane-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	ht.c.cfg.RunDir = run
	sock := filepath.Join(run, svc.TelephonydSock)
	var mu sync.Mutex
	refusal := ""
	if _, err := wire.ServeHub(sock, func(method string, params json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if method == svc.TelRadioSet {
			return nil, errors.New(refusal)
		}
		return map[string]bool{"ok": true}, nil
	}); err != nil {
		t.Fatal(err)
	}
	ht.c.tel = &telStatus{Radio: true}
	noAnswer := "The phone service did not answer, so airplane mode did not change. Try again."
	for _, c := range []struct {
		words, want string
		away        bool
	}{
		{svc.TelErrEmergencyCall, "Not during an emergency call", false},
		{wire.ErrTimeout.Error(), noAnswer, false},
		{"no telephony service", noAnswer, true},
	} {
		mu.Lock()
		refusal = c.words
		mu.Unlock()
		if c.away {
			os.Remove(sock)
		}
		ht.log.Reset()
		ht.req(ht.app, ui.CapRadioSet, ui.RadioArgs{Airplane: on(true)})
		r := ht.reply(ht.app)
		if r.OK || r.Err != tr.T(c.want) || notChinese(r.Err) != "" {
			t.Errorf("telephonyd's %q reached Settings as %q, want %q", c.words, r.Err, tr.T(c.want))
		}
		if ht.c.settings.Airplane || !strings.Contains(ht.log.String(), "airplane mode: telephonyd: "+c.words) {
			t.Errorf("refused with %q: airplane mode %v, the log %q", c.words, ht.c.settings.Airplane, ht.log.String())
		}
	}
}

// gatedWifi holds the first setEnabled(to) until release, closing reached
// as it gets there; the first setEnabled(!to) closes other once done.
type gatedWifi struct {
	wifiRadio
	to                      bool
	gate, flip              sync.Once
	reached, release, other chan struct{}
}

func newGatedWifi(w wifiRadio, to bool) *gatedWifi {
	return &gatedWifi{wifiRadio: w, to: to, reached: make(chan struct{}), release: make(chan struct{}), other: make(chan struct{})}
}

func (g *gatedWifi) setEnabled(on bool) error {
	if on == g.to {
		g.gate.Do(func() {
			close(g.reached)
			<-g.release
		})
	}
	err := g.wifiRadio.setEnabled(on)
	if on != g.to {
		g.flip.Do(func() { close(g.other) })
	}
	return err
}

// A Wi-Fi switch the user makes while airplane mode turns Wi-Fi off is the
// last word: it reaches the radio after airplane mode's change, and
// airplane mode does not record over it how Wi-Fi was. So is one made as
// airplane mode's end is asked for, which then leaves Wi-Fi be.
func TestAirplaneWifiSwitchedMeanwhile(t *testing.T) {
	setWifi := func(ht *hotspotTest, on bool) {
		ht.req(ht.app, ui.CapWifiSet, ui.WifiArgs{Enabled: &on})
	}
	answered := func(ht *hotspotTest) {
		if r := ht.reply(ht.app); !r.OK {
			t.Fatalf("wifi.set: %s", r.Err)
		}
	}
	airplane := func(ht *hotspotTest, on bool) {
		done := false
		ht.c.setAirplane(on, func(err error) {
			if err != nil {
				t.Errorf("airplane mode %v: %v", on, err)
			}
			done = true
		})
		ht.pump(fmt.Sprintf("airplane mode %v", on), func() bool { return done })
	}
	enabled := func(w wifiRadio) bool {
		st, _ := w.state()
		return st.Enabled
	}

	t.Run("on again", func(t *testing.T) {
		g := newGatedWifi(newSimWifi(), false)
		ht := newHotspotTest(t, g)
		done := false
		ht.c.setAirplane(true, func(error) { done = true })
		ht.pump("airplane mode at Wi-Fi", func() bool { return closed(g.reached) })
		setWifi(ht, true)
		select {
		case <-g.other:
		case <-time.After(300 * time.Millisecond):
		}
		close(g.release)
		ht.pump("airplane mode on", func() bool { return done })
		answered(ht)
		if s := ht.c.settings; !enabled(g) || !s.AirplaneWifi || !s.KeepWifi {
			t.Fatalf("Wi-Fi on as airplane mode turned it off: wifi %v, recorded %v, kept %v", enabled(g), s.AirplaneWifi, s.KeepWifi)
		}
	})

	t.Run("off", func(t *testing.T) {
		g := newGatedWifi(newSimWifi(), false)
		ht := newHotspotTest(t, g)
		done := false
		ht.c.setAirplane(true, func(error) { done = true })
		ht.pump("airplane mode at Wi-Fi", func() bool { return closed(g.reached) })
		setWifi(ht, false)
		close(g.release)
		ht.pump("airplane mode on", func() bool { return done })
		answered(ht)
		airplane(ht, false)
		if enabled(g) || ht.c.settings.AirplaneWifi {
			t.Fatalf("Wi-Fi turned off in airplane mode came back at its end: wifi %v, recorded %v", enabled(g), ht.c.settings.AirplaneWifi)
		}
	})

	t.Run("on as it ends", func(t *testing.T) {
		w := newSimWifi()
		_ = w.setEnabled(false)
		g := newGatedWifi(w, false)
		ht := newHotspotTest(t, g)
		airplane(ht, true)
		done := false
		ht.c.setAirplane(false, func(error) { done = true })
		setWifi(ht, true)
		answered(ht)
		close(g.release)
		ht.pump("airplane mode off", func() bool { return done })
		if !enabled(g) {
			t.Fatal("Wi-Fi turned on as airplane mode ended went off again")
		}
	})
}

// wifi-join out of time says what the phone's Wi-Fi shows: Wi-Fi off and
// a network not in the list were both only "out of range".
func TestWifiJoinSaysWhatWifiShows(t *testing.T) {
	r := &Runner{C: snapCore(t), Out: io.Discard}
	w := newSimWifi()
	r.C.wifi = w
	_ = w.setEnabled(false)
	if err := r.step("wifi-join", "Kario-Test kario-5678 300"); err == nil || !strings.HasSuffix(err.Error(), "; Wi-Fi off)") {
		t.Fatalf("Wi-Fi off: %v", err)
	}
	_ = w.setEnabled(true)
	want := `; Wi-Fi on, disconnected, networks ["Kario-Office" "Kario-Guest" "CMCC-8F2A"])`
	if err := r.step("wifi-join", "Kario-Test kario-5678 300"); err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("not in range: %v", err)
	}
}

// The simulated devices: a paired one takes the files sent to it and can
// send one and read the phone book, which the phone answers.
func TestSimulatedOBEX(t *testing.T) {
	box := &obexState{}
	var served []string
	b := &simBT{enabled: true, peerBox: box, serve: func(uuid, addr, name string, link io.ReadWriteCloser, mtu int) {
		served = append(served, uuid+" "+name)
		link.Close()
	}}
	b.addPeer("Car kit", false)
	addr := b.devices[0].Address
	if _, _, err := b.obexDial(addr, uuidOPP); err == nil {
		t.Fatal("an unpaired device took a connection")
	}
	if _, _, err := b.peerLink(uuidOPP); err == nil {
		t.Fatal("an unpaired device connected")
	}
	if err := b.pair(addr); err != nil {
		t.Fatal(err)
	}
	if err := obexPut(b, addr, nil, "note.txt", "text/plain", []byte("hello")); err != nil {
		t.Fatal(err)
	}
	box.mu.Lock()
	got := string(box.got["note.txt"])
	box.mu.Unlock()
	if got != "hello" {
		t.Errorf("the device got %q", got)
	}
	link, _, err := b.peerLink(uuidPBAP)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = link.Read(make([]byte, 1))
	if len(served) != 1 || served[0] != uuidPBAP+" Car kit" {
		t.Errorf("served %v", served)
	}
	if _, _, err := b.peerLink(uuidPBAP); err == nil {
		t.Error("a second connection to the phone book while the first is open")
	}
	link.Close()
	if _, _, err := b.peerLink(uuidPBAP); err != nil {
		t.Errorf("after the first closed: %v", err)
	}
}

// The selftest's other device closes each session before it reports, so
// its next push may follow at once.
func TestPeerSessionsBackToBack(t *testing.T) {
	box := &obexState{}
	b := &simBT{enabled: true, peerBox: &obexState{}, serve: func(_, _, _ string, link io.ReadWriteCloser, mtu int) {
		defer link.Close()
		_ = (&obex.Server{Inbox: peerInbox{box}}).Serve(link, mtu)
	}}
	b.addPeer("Kario headset", false)
	if err := b.pair(b.devices[0].Address); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"notes.txt", "spam.txt"} {
		if _, err := peerSession(b, false, name, "hello"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	box.mu.Lock()
	defer box.mu.Unlock()
	if box.got["notes.txt"] == nil || box.got["spam.txt"] == nil {
		t.Errorf("the phone got %v", box.got)
	}
}

// A developer's machine running a bluetoothd that found no controller keeps
// the simulated Bluetooth; one with an adapter, and a phone, take BlueZ.
func TestBluezWithoutAnAdapter(t *testing.T) {
	n := func(k int) func() int { return func() int { return k } }
	for _, c := range []struct {
		owned    bool
		adapters int
		sim, use bool
	}{
		{true, 0, true, false},
		{true, 1, true, true},
		{true, 0, false, true},
		{false, 1, true, false},
	} {
		if got := useBluez(c.owned, n(c.adapters), c.sim); got != c.use {
			t.Errorf("BlueZ running %v, %d adapters, simulation allowed %v: use BlueZ %v, want %v", c.owned, c.adapters, c.sim, got, c.use)
		}
	}
}

// The selftest's iwd access point has a fixed address that no rule counts
// as a phone's hotspot (iwd's own pick from 192.168.0.0/16 landed on
// Android's 192.168.43.0/24 now and then, and the network looked metered),
// and gives its clients no router, so their traffic stays where it was.
func TestTestAPIsNotMetered(t *testing.T) {
	p := testAPProfile([]byte{1, 2, 3})
	ip, ipnet, err := net.ParseCIDR(testAPNet)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p, "\nAddress="+ip.String()+"\n") || !strings.Contains(p, "\nNetmask="+net.IP(ipnet.Mask).String()+"\n") {
		t.Errorf("the profile has no fixed address:\n%s", p)
	}
	if strings.Contains(p, "Gateway=") {
		t.Errorf("the profile gives its clients a router:\n%s", p)
	}
	for _, a := range []net.IP{ip, net.IPv4(ip[12], ip[13], ip[14], 100)} {
		if metered.HotspotAddress(a) {
			t.Errorf("%s counts as a phone hotspot's address", a)
		}
	}
	if hs := apAddress(nil); ipnet.Contains(hs.IP) {
		t.Errorf("the hotspot's first address %s is on the test access point's network", hs.IP)
	}
}

// slowBT takes its time coming on and refuses a search until it has.
type slowBT struct {
	mu    sync.Mutex
	on    bool
	calls []string
	ready chan struct{}
}

func (b *slowBT) state() (ui.BTState, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return ui.BTState{Backend: "test", Enabled: b.on, Devices: []ui.BTDevice{}}, nil
}

func (b *slowBT) setEnabled(on bool) error {
	<-b.ready
	b.mu.Lock()
	defer b.mu.Unlock()
	b.on = on
	b.calls = append(b.calls, fmt.Sprint("power ", on))
	return nil
}

func (b *slowBT) discover(on bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.on {
		return errors.New("not ready")
	}
	b.calls = append(b.calls, fmt.Sprint("discover ", on))
	return nil
}

func (b *slowBT) pair(string) error   { return nil }
func (b *slowBT) forget(string) error { return nil }
func (b *slowBT) obexDial(string, string) (io.ReadWriteCloser, int, error) {
	return nil, 0, errors.New("no OBEX")
}

// Settings' Bluetooth on and the search pressed right after reach BlueZ in
// that order; the state still answers while they wait.
func TestRadioChangesInOrder(t *testing.T) {
	bt := &slowBT{ready: make(chan struct{})}
	ht := newHotspotTest(t, newSimWifi())
	ht.c.bt, ht.c.fg = bt, ht.app
	ht.req(ht.app, ui.CapBTSet, ui.BTArgs{Enabled: on(true)})
	ht.req(ht.app, ui.CapBTSet, ui.BTArgs{Discover: on(true)})
	ht.req(ht.app, ui.CapBTState, nil)
	var st ui.BTState
	if r := ht.reply(ht.app); !r.OK || json.Unmarshal(r.Data, &st) != nil || st.Backend != "test" || st.Enabled {
		t.Fatalf("the state before Bluetooth came on: %+v", r)
	}
	close(bt.ready)
	for range 2 {
		if r := ht.reply(ht.app); !r.OK {
			t.Fatalf("a change failed: %s", r.Err)
		}
	}
	bt.mu.Lock()
	defer bt.mu.Unlock()
	if !slices.Equal(bt.calls, []string{"power true", "discover true"}) {
		t.Fatalf("calls: %q", bt.calls)
	}
}

// settings.get says which radios the device has, which their states take
// seconds to: Settings opens the pages of those it has with the switch, and
// says at once that it has no other.
func TestSettingsSayRadios(t *testing.T) {
	for _, bt := range []btRadio{nil, &simBT{enabled: true}} {
		c := menuCore(t)
		c.wifi, c.bt = newSimWifi(), bt
		raw, _ := json.Marshal(c.settingsGet())
		var got struct{ Radios map[string]bool }
		if json.Unmarshal(raw, &got) != nil || !got.Radios["wifi"] || got.Radios["bluetooth"] != (bt != nil) {
			t.Fatalf("with Bluetooth %v: settings.get says %v", bt != nil, got.Radios)
		}
	}
}

// searchBT only searches; stops counts the times it was told to stop.
type searchBT struct {
	mu          sync.Mutex
	discovering bool
	stops       int
}

func (b *searchBT) state() (ui.BTState, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return ui.BTState{Backend: "test", Enabled: true, Discovering: b.discovering, Devices: []ui.BTDevice{}}, nil
}

func (b *searchBT) discover(on bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.discovering = on
	if !on {
		b.stops++
	}
	return nil
}

func (b *searchBT) searching() (bool, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.discovering, b.stops
}

func (b *searchBT) setEnabled(bool) error { return nil }
func (b *searchBT) pair(string) error     { return nil }
func (b *searchBT) forget(string) error   { return nil }
func (b *searchBT) obexDial(string, string) (io.ReadWriteCloser, int, error) {
	return nil, 0, errors.New("no OBEX")
}

// A search for devices is the app's in front: asked for from behind or
// with the screen off it is refused, and it stops when the app leaves
// the foreground, is frozen or ends, and when the screen goes off,
// without the app asking.
func TestBTSearchEndsWithTheApp(t *testing.T) {
	if !alone(t) {
		return
	}
	c := loopCore(t, t.TempDir())
	bt := &searchBT{}
	a := &App{M: &Manifest{ID: "com.phone.settings", Name: "Settings"}, running: true, ready: true}
	_ = c.onLoop(func() error {
		c.bt, c.cg, c.cfg.FreezeAfter = bt, nil, time.Millisecond
		c.apps = append(c.apps, a)
		return nil
	})
	search := func(on bool) error {
		got := make(chan error, 1)
		raw, _ := json.Marshal(ui.BTArgs{Discover: &on})
		c.Post(func() {
			c.broker.dispatchRadios(a, ui.Msg{T: ui.MsgReq, Cap: ui.CapBTSet, Args: raw}, func(_ any, err error) { got <- err })
		})
		return <-got
	}
	wait := func(what string, want bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if on, _ := bt.searching(); on == want {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("%s: searching, want %v", what, want)
			}
		}
	}
	start := func() {
		t.Helper()
		_ = c.onLoop(func() error { c.setForeground(a); return nil })
		if err := search(true); err != nil {
			t.Fatalf("the app in front: %v", err)
		}
		wait("the app in front asked", true)
	}

	if err := search(true); err == nil {
		t.Fatal("a search asked for from behind was taken")
	}
	start()
	_ = c.onLoop(func() error { c.setForeground(nil); return nil })
	wait("the app left the foreground", false)

	start()
	_ = c.onLoop(func() error { c.screenOff("test"); return nil })
	wait("the screen went off", false)
	if err := search(true); err == nil {
		t.Fatal("a search asked for with the screen off was taken")
	}
	_ = c.onLoop(func() error { c.Wake("test"); return nil })

	start()
	_ = c.onLoop(func() error { a.killed = true; c.appExited(a, nil); return nil })
	wait("the app ended", false)

	sleep := exec.Command("sleep", "30")
	sleep.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-sleep.Process.Pid, syscall.SIGKILL); _ = sleep.Wait() })
	_ = c.onLoop(func() error { a.running, a.ready = true, true; return nil })
	start()
	// A search the app kept in the background (none the API lets start)
	// ends when the app is frozen.
	_ = c.onLoop(func() error {
		c.fg, a.proc, a.bgSince = nil, sleep.Process, time.Now().Add(-time.Minute)
		return nil
	})
	wait("the app was frozen", false)

	_ = c.onLoop(func() error { c.thaw(a); return nil })
	start()
	if err := search(false); err != nil {
		t.Fatal(err)
	}
	wait("the app stopped it", false)
	_, stops := bt.searching()
	_ = c.onLoop(func() error { c.setForeground(nil); return nil })
	time.Sleep(200 * time.Millisecond)
	if _, now := bt.searching(); now != stops {
		t.Errorf("a search the app stopped was stopped again when it left (%d stops, then %d)", stops, now)
	}
}

// A case leaves the phone as it found it: wifi-forget takes back a network
// the case joined (the enterprise Wi-Fi case's: on the emulator iwd's other
// radio kept joining it, and failing, every 5 s for the rest of the part).
func TestWifiForgetStep(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	w, ok := c.wifi.(*simWifi)
	if !ok {
		t.Fatalf("the headless Shell's Wi-Fi is %T", c.wifi)
	}
	if err := w.connect("Kario-Office", ui.WifiArgs{Passphrase: "kario1234"}); err != nil {
		t.Fatal(err)
	}
	if err := (&Runner{C: c, Out: io.Discard}).step("wifi-forget", "Kario-Office"); err != nil {
		t.Fatal(err)
	}
	if n := w.find("Kario-Office"); n == nil || n.Known || n.Connected {
		t.Errorf("after wifi-forget the network is %+v", n)
	}
}

// e2eWifiRelistEnv tells the child of TestEnterpriseWifiCaseListedAgain to
// run.
const e2eWifiRelistEnv = "KARIO_E2E_WIFI_RELIST"

// The enterprise Wi-Fi case forgets the network it joined and joins it
// again. On the emulator a refresh of Settings' Wi-Fi page after the forget
// listed no network: the row went, the Shell moved the focus to the switch
// above it (View.replace), and the OK the case sent once the row was back
// turned Wi-Fi off (release chain r124-6, eight machines at once). Here the
// simulated radio lists no network once after each forget.
func TestEnterpriseWifiCaseListedAgain(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end stack skipped in -short mode")
	}
	if os.Getenv(e2eWifiRelistEnv) != "" {
		enterpriseCaseListedAgain(t)
		return
	}
	go stagedPrefix()
	t.Parallel()
	prefix, err := stagedPrefix()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(prefix), "run-"+t.Name())
	r := runChild(t, nil, e2eWifiRelistEnv+"=1", e2ePrefixEnv+"="+prefix, e2eRunFileEnv+"="+file)
	reapChild(file)
	r.report(t)
}

// enterpriseCaseListedAgain is TestEnterpriseWifiCaseListedAgain in its
// child: the boot, then the case.
func enterpriseCaseListedAgain(t *testing.T) {
	c, _ := e2eStack(t)
	w, ok := c.wifi.(*simWifi)
	if !ok {
		t.Fatalf("the headless Shell's Wi-Fi is %T", c.wifi)
	}
	w.mu.Lock()
	w.relist = 1
	w.mu.Unlock()
	boot, _, _ := strings.Cut(SelftestScript, "\n"+partMark)
	name, steps := caseWithStep(t, SelftestScript, "wifi-eap-ap ")
	script := boot + "\nat sys.idle 5000\n" + name + "\n" + strings.Join(steps, "\n") + "\n"
	var out strings.Builder
	if !(&Runner{C: c, Out: &out, Scale: raceScale}).Run(script) {
		t.Fatalf("no network listed once after the forget:\n%s", out.String())
	}
	w.mu.Lock()
	blanked := w.blanked
	w.mu.Unlock()
	if blanked == 0 {
		t.Fatalf("the case passed without a look that listed no network:\n%s", out.String())
	}
}

// caseWithStep is the one case of script with a line starting with step:
// its title line and its steps.
func caseWithStep(t *testing.T, script, step string) (string, []string) {
	t.Helper()
	lines := strings.Split(script, "\n")
	title, found := -1, []int{}
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "== "):
			title = i
		case strings.HasPrefix(l, partMark):
			title = -1
		case strings.HasPrefix(l, step) && title >= 0 && !slices.Contains(found, title):
			found = append(found, title)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d cases have a step %q (lines %v), not 1", len(found), step, found)
	}
	end := found[0] + 1
	for end < len(lines) && !strings.HasPrefix(lines[end], "== ") && !strings.HasPrefix(lines[end], partMark) {
		end++
	}
	return lines[found[0]], lines[found[0]+1 : end]
}

// fakeSystemd is systemd's manager on a test bus: the units whose restarts
// were counted from naught again, and when. It refuses refuse's, as
// systemd refuses a caller other than root where there is no polkit.
type fakeSystemd struct {
	mu     sync.Mutex
	resets []unitReset
	refuse string
}

type unitReset struct {
	unit string
	at   time.Time
}

func (f *fakeSystemd) ResetFailedUnit(unit string) *dbus.Error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resets = append(f.resets, unitReset{unit, time.Now()})
	if unit == f.refuse {
		return dbus.NewError("org.freedesktop.DBus.Error.AccessDenied", []any{"Access denied"})
	}
	return nil
}

// of is when unit was reset.
func (f *fakeSystemd) of(unit string) []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	var at []time.Time
	for _, r := range f.resets {
		if r.unit == unit {
			at = append(at, r.at)
		}
	}
	return at
}

func startSystemd(t *testing.T, addr, refuse string) *fakeSystemd {
	t.Helper()
	f := &fakeSystemd{refuse: refuse}
	conn := busConn(t, addr)
	if err := conn.Export(f, "/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager"); err != nil {
		t.Fatal(err)
	}
	if reply, err := conn.RequestName("org.freedesktop.systemd1", dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("systemd's name: %v %v", reply, err)
	}
	return f
}

// wt-radiosrestartreset: systemd counts a unit's automatic restarts over
// the whole boot, and iwd's and bluetoothd's step up to a minute apart
// (phone-restart.conf), so after five crashes in a boot each later one
// left the phone without Wi-Fi or Bluetooth for a minute, however far
// apart they came; neither daemon can send RESTART_RESET=1. Each owner of
// their bus names that keeps it for ownerSteady has the Shell reset the
// unit, once; one replaced within that time is not, and the next waits the
// whole time again. A refusal is logged once.
func TestRadiosHaveTheirRestartsCountedAgain(t *testing.T) {
	saved := ownerSteady
	ownerSteady = 2 * time.Second
	t.Cleanup(func() { ownerSteady = saved })
	steady, patience := ownerSteady, ownerSteady+raceScale*10*time.Second
	addr := testBus(t)
	sd := startSystemd(t, addr, "bluetooth.service")
	blueFrom := time.Now()
	blue := startBluez(t, addr)
	wifiFrom := time.Now()
	wifi := startIwdBus(t, addr)
	c := localeCore(t)
	said := &syncBuffer{}
	c.log, c.ev = log.New(said, "", 0), make(chan func(), 64)
	conn := busConn(t, addr)
	c.takeIwd(&iwdRadio{bus: conn, logf: c.log.Printf}, conn)
	c.takeBluez(&bluezRadio{bus: busConn(t, addr), logf: c.log.Printf})

	// iwd started again halfway: its first owner is not reset, the second
	// only once it has kept the name the whole time.
	pumpFor(c, steady/2, func() bool { return false })
	first := wifiFrom
	wifiFrom = time.Now()
	wifi.conn.Close()
	startIwdBus(t, addr)
	if held := time.Since(first); held >= steady {
		t.Fatalf("iwd's first owner kept its name %v, not less than ownerSteady (%v): the test cannot tell", held, steady)
	}

	// bluetoothd has kept its name from the start: reset, which systemd
	// refuses here.
	if !pumpFor(c, patience, func() bool { return len(sd.of("bluetooth.service")) > 0 }) {
		t.Fatalf("bluetooth.service not reset %v after bluetoothd took its name\n%s", time.Since(blueFrom).Round(time.Millisecond), said.String())
	}
	// bluetoothd started again: its new owner gets the whole time too.
	blue2From := time.Now()
	blue.conn.Close()
	startBluez(t, addr)
	if !pumpFor(c, patience, func() bool { return len(sd.of("bluetooth.service")) > 1 && len(sd.of("iwd.service")) > 0 }) {
		t.Fatalf("resets: iwd.service at %v, bluetooth.service at %v\n%s", sd.of("iwd.service"), sd.of("bluetooth.service"), said.String())
	}
	pumpFor(c, steady, func() bool { return false })

	wifiAt, blueAt := sd.of("iwd.service"), sd.of("bluetooth.service")
	if len(wifiAt) != 1 || len(blueAt) != 2 {
		t.Fatalf("resets: iwd.service %d, bluetooth.service %d; want 1 and 2, one for each owner that kept its name\n%s", len(wifiAt), len(blueAt), said.String())
	}
	for _, r := range []struct {
		unit     string
		at, from time.Time
	}{{"iwd.service", wifiAt[0], wifiFrom}, {"bluetooth.service", blueAt[0], blueFrom}, {"bluetooth.service", blueAt[1], blue2From}} {
		if d := r.at.Sub(r.from); d < steady {
			t.Errorf("%s reset %v after its owner took the name, before ownerSteady (%v)", r.unit, d.Round(time.Millisecond), steady)
		}
	}
	logged := strings.Count(said.String(), "radios: cannot have systemd count bluetooth.service's restarts from naught again: ")
	if logged != 1 || strings.Contains(said.String(), "iwd.service") {
		t.Errorf("refusals logged %d times, want once, bluetooth.service's\n%s", logged, said.String())
	}
}

// wt-svcusertelephonyd: telephonyd had systemd count ModemManager's
// restarts from naught again; a user of its own now, it cannot (without
// polkit systemd takes ResetFailedUnit from root alone), and the Shell does
// it as for iwd and bluetoothd: once for the ModemManager that keeps its
// bus name for ownerSteady, not for one replaced within that time.
func TestModemManagerHasItsRestartsCountedAgain(t *testing.T) {
	saved := ownerSteady
	ownerSteady = 2 * time.Second
	t.Cleanup(func() { ownerSteady = saved })
	steady, patience := ownerSteady, ownerSteady+raceScale*10*time.Second
	addr := testBus(t)
	sd := startSystemd(t, addr, "")
	modemManager := func() *dbus.Conn {
		conn := busConn(t, addr)
		if reply, err := conn.RequestName(modemManagerName, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
			t.Fatalf("ModemManager's name: %v %v", reply, err)
		}
		return conn
	}
	firstFrom := time.Now()
	first := modemManager()
	c := localeCore(t)
	said := &syncBuffer{}
	c.log = log.New(said, "", 0)
	c.followModemManager(busConn(t, addr))

	time.Sleep(steady / 2)
	first.Close()
	secondFrom := time.Now()
	modemManager()
	if held := time.Since(firstFrom); held >= steady {
		t.Fatalf("the first ModemManager kept its name %v, not less than ownerSteady (%v): the test cannot tell", held, steady)
	}
	for end := time.Now().Add(patience); len(sd.of("ModemManager.service")) == 0 && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(steady)
	at := sd.of("ModemManager.service")
	if len(at) != 1 {
		t.Fatalf("ModemManager.service reset %d times, want once, for the ModemManager that kept its name\n%s", len(at), said.String())
	}
	if d := at[0].Sub(secondFrom); d < steady {
		t.Errorf("ModemManager.service reset %v after its owner took the name, before ownerSteady (%v)", d.Round(time.Millisecond), steady)
	}
	if said.String() != "" {
		t.Errorf("logged:\n%s", said.String())
	}
}
