package nfcd

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// The simulated card's purse (telephonyd/src/uicc.hpp kSimPurseAid) and
// two apps as the card's rules name them.
var (
	simPurse  = strings.ToUpper(hex.EncodeToString([]byte("\xF0KARIOPURSE")))
	simWallet = strings.Repeat("A1", 32)
	simOther  = strings.Repeat("B2", 32)
)

// telephonyd runs the simulated baseband's phone-telephonyd (make
// telephonyd), whose card is the test double: an ARA-M and a purse. It
// answers its socket and a client to drive the simulated card with.
type telephonyd struct {
	sock string
	cmd  *exec.Cmd
	cl   *wire.Client
}

func startTelephonyd(t *testing.T) *telephonyd {
	t.Helper()
	bin, _ := filepath.Abs(filepath.Join("..", "..", "build", "telephonyd", "phone-telephonyd"))
	if _, err := os.Stat(bin); err != nil {
		t.Skip("phone-telephonyd is not built (make telephonyd)")
	}
	run, err := os.MkdirTemp("", "uicc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	tel := &telephonyd{sock: filepath.Join(run, svc.TelephonydSock), cmd: exec.Command(bin, "--run-dir", run, "--modem", "sim")}
	if err := tel.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tel.stop)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if tel.cl, err = wire.Dial(tel.sock); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("telephonyd's socket: %v", err)
		}
	}
	return tel
}

func (tel *telephonyd) stop() {
	if tel.cmd.Process != nil && tel.cmd.ProcessState == nil {
		tel.cmd.Process.Kill()
		tel.cmd.Wait()
	}
}

func (tel *telephonyd) card(t *testing.T, a svc.TelSimUICCArgs) svc.TelSimUICCRes {
	t.Helper()
	var r svc.TelSimUICCRes
	if err := tel.cl.Call(svc.TelSimUICC, a, &r); err != nil {
		t.Fatalf("sim.uicc: %v", err)
	}
	return r
}

func (tel *telephonyd) tray(t *testing.T, in bool) {
	t.Helper()
	if err := tel.cl.Call(svc.TelSimTray, map[string]bool{"in": in}, nil); err != nil {
		t.Fatalf("sim.tray: %v", err)
	}
}

func seDo(t *testing.T, h *seApps, method string, a svc.NFCSEArgs, want string) any {
	t.Helper()
	out, err := h.handle(method, a)
	got := ""
	if err != nil {
		got = err.Error()
	}
	if got != want {
		t.Fatalf("%s %+v: %q, want %q", method, a, got, want)
	}
	return out
}

func waitHeld(t *testing.T, h *seApps, app string, sessions, channels int) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		s, c := h.held(app)
		if s == sessions && c == channels {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%s holds %d sessions and %d channels, want %d and %d", app, s, c, sessions, channels)
		}
	}
}

// The SIM as the reader SIM1, through telephonyd's simulated card: the
// card's ARA-M rules decide (read again for each channel), channels open
// and close with the session on the card itself, the watch on telephonyd
// lasts as long as a session, and a card taken out (and telephonyd gone)
// closes every session and channel.
func TestSIMReader(t *testing.T) {
	tel := startTelephonyd(t)
	balance := 500
	tel.card(t, svc.TelSimUICCArgs{Rules: []svc.TelSimUICCRule{{AID: simPurse, App: simWallet, APDU: "always"}}, Balance: &balance})
	h := newSEApps(nil)
	h.withSIM(tel.sock)
	if out := seDo(t, h, svc.NFCSEReaders, svc.NFCSEArgs{App: walletID}, "").([]ui.SEReader); len(out) != 1 || out[0] != (ui.SEReader{Name: SIM1, Present: true}) {
		t.Fatalf("readers: %+v", out)
	}
	if h.uicc.watch != nil {
		t.Fatal("watching telephonyd with no session open")
	}

	me := svc.NFCSEArgs{App: walletID, Identity: simWallet, Reader: SIM1}
	me.Session = seDo(t, h, svc.NFCSEOpen, me, "").(ui.SESession).Session
	me.AID = simPurse
	ch := seDo(t, h, svc.NFCSEChannel, me, "").(ui.SEChannel)
	if ch.Select != "9000" || tel.card(t, svc.TelSimUICCArgs{}).Channels != 1 || h.uicc.watch == nil {
		t.Fatalf("the channel %+v, %d on the card (the ARA-M's closed after reading), watching %v", ch, tel.card(t, svc.TelSimUICCArgs{}).Channels, h.uicc.watch != nil)
	}
	me.Channel = ch.Channel
	me.APDU = "805C000204"
	if r := seDo(t, h, svc.NFCSETransmit, me, "").(ui.SETransmitRes); r.APDU != "000001F49000" {
		t.Fatalf("balance %s", r.APDU)
	}
	me.APDU = hex.EncodeToString(se.Credit(100))
	if r := seDo(t, h, svc.NFCSETransmit, me, "").(ui.SETransmitRes); r.APDU != "000002589000" || tel.card(t, svc.TelSimUICCArgs{}).Balance != 600 {
		t.Fatalf("credit %s", r.APDU)
	}
	me.APDU = "00A4040009A00000015141434C00"
	seDo(t, h, svc.NFCSETransmit, me, ui.ErrSEForbidden)

	for _, id := range []string{simOther, ui.SEImageApp + "com.example.game"} {
		a := svc.NFCSEArgs{App: "com.example.game", Identity: id, Reader: SIM1}
		a.Session = seDo(t, h, svc.NFCSEOpen, a, "").(ui.SESession).Session
		a.AID = simPurse
		seDo(t, h, svc.NFCSEChannel, a, ui.ErrSEDenied)
		seDo(t, h, svc.NFCSEClose, a, "")
	}
	tel.card(t, svc.TelSimUICCArgs{Rules: []svc.TelSimUICCRule{{AID: simPurse, App: simWallet, APDU: "never"}, {APDU: "always"}}})
	me.Channel, me.APDU = "", ""
	seDo(t, h, svc.NFCSEChannel, me, ui.ErrSEDenied)
	tel.card(t, svc.TelSimUICCArgs{Rules: []svc.TelSimUICCRule{{AID: simPurse, App: simWallet, APDU: "805C0002FFFFFFFF"}}})
	ch2 := seDo(t, h, svc.NFCSEChannel, me, "").(ui.SEChannel)
	me.Channel, me.APDU = ch2.Channel, "805C000204"
	seDo(t, h, svc.NFCSETransmit, me, "")
	me.APDU = hex.EncodeToString(se.Credit(1))
	seDo(t, h, svc.NFCSETransmit, me, ui.ErrSEDenied)
	me.AID = strings.ToUpper(hex.EncodeToString(se.ARAM))
	seDo(t, h, svc.NFCSEChannel, me, ui.ErrSEDenied)
	me.AID = simPurse
	if tel.card(t, svc.TelSimUICCArgs{}).Channels != 2 {
		t.Fatal("two channels on the card")
	}
	seDo(t, h, svc.NFCSEClose, svc.NFCSEArgs{App: walletID, Session: me.Session}, "")
	if n := tel.card(t, svc.TelSimUICCArgs{}).Channels; n != 0 || h.uicc.watch != nil {
		t.Fatalf("after the session closed: %d channels on the card, watching %v", n, h.uicc.watch != nil)
	}

	tel.card(t, svc.TelSimUICCArgs{Rules: []svc.TelSimUICCRule{{AID: simPurse, App: simWallet, APDU: "always"}}})
	me.Session = seDo(t, h, svc.NFCSEOpen, svc.NFCSEArgs{App: walletID, Identity: simWallet, Reader: SIM1}, "").(ui.SESession).Session
	me.Channel = ""
	first := seDo(t, h, svc.NFCSEChannel, me, "").(ui.SEChannel)
	seDo(t, h, svc.NFCSEChannel, me, "")
	waitHeld(t, h, walletID, 1, 2)
	tel.tray(t, false)
	waitHeld(t, h, walletID, 0, 0)
	if n := tel.card(t, svc.TelSimUICCArgs{}).Channels; n != 0 || h.uicc.watch != nil || h.uicc.u.Sessions() != 0 {
		t.Fatalf("the card out: %d channels on it, watching %v, %d sessions", n, h.uicc.watch != nil, h.uicc.u.Sessions())
	}
	me.Channel, me.APDU = first.Channel, "805C000204"
	seDo(t, h, svc.NFCSETransmit, me, ui.ErrSEClosed)
	if out := seDo(t, h, svc.NFCSEReaders, svc.NFCSEArgs{App: walletID}, "").([]ui.SEReader); len(out) != 1 || out[0].Present {
		t.Fatalf("readers with the card out: %+v", out)
	}
	seDo(t, h, svc.NFCSEOpen, svc.NFCSEArgs{App: walletID, Identity: simWallet, Reader: SIM1}, ui.ErrSENoReader)

	tel.tray(t, true)
	me.Session = seDo(t, h, svc.NFCSEOpen, svc.NFCSEArgs{App: walletID, Identity: simWallet, Reader: SIM1}, "").(ui.SESession).Session
	me.Channel, me.APDU = "", ""
	seDo(t, h, svc.NFCSEChannel, me, "")
	tel.stop()
	waitHeld(t, h, walletID, 0, 0)
	if out := seDo(t, h, svc.NFCSEReaders, svc.NFCSEArgs{App: walletID}, "").([]ui.SEReader); len(out) != 0 {
		t.Fatalf("readers with telephonyd gone: %+v", out)
	}
}

// Without the ARA-M the card lets no app through; a card's answer to the
// rules that does not read refuses too.
func TestSIMWithoutRules(t *testing.T) {
	tel := startTelephonyd(t)
	off, on := false, true
	tel.card(t, svc.TelSimUICCArgs{Rules: []svc.TelSimUICCRule{{APDU: "always"}}, ARAM: &off})
	h := newSEApps(nil)
	h.withSIM(tel.sock)
	a := svc.NFCSEArgs{App: walletID, Identity: simWallet, Reader: SIM1}
	a.Session = seDo(t, h, svc.NFCSEOpen, a, "").(ui.SESession).Session
	a.AID = simPurse
	seDo(t, h, svc.NFCSEChannel, a, ui.ErrSEDenied)
	tel.card(t, svc.TelSimUICCArgs{ARAM: &on})
	seDo(t, h, svc.NFCSEChannel, a, "")
}

// With no telephonyd, or one whose modem has no channels, there is no
// SIM1; eSE1 stays first.
func TestNoSIMReader(t *testing.T) {
	h := newSEApps(openElement(t.TempDir()))
	h.withSIM(filepath.Join(t.TempDir(), svc.TelephonydSock))
	if out := seDo(t, h, svc.NFCSEReaders, svc.NFCSEArgs{App: walletID}, "").([]ui.SEReader); len(out) != 1 || out[0].Name != "eSE1" {
		t.Fatalf("readers: %+v", out)
	}
	seDo(t, h, svc.NFCSEOpen, svc.NFCSEArgs{App: walletID, Identity: simWallet, Reader: SIM1}, ui.ErrSENoReader)

	sock := filepath.Join(t.TempDir(), svc.TelephonydSock)
	go wire.Serve(sock, func(string, json.RawMessage) (any, error) { return nil, errors.New(svc.TelErrUICCUnavailable) })
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(sock); err == nil {
			break
		}
	}
	h.withSIM(sock)
	if out := seDo(t, h, svc.NFCSEReaders, svc.NFCSEArgs{App: walletID}, "").([]ui.SEReader); len(out) != 1 || out[0].Name != "eSE1" {
		t.Fatalf("readers with a backend without channels: %+v", out)
	}
	seDo(t, h, svc.NFCSEOpen, svc.NFCSEArgs{App: walletID, Identity: simWallet, Reader: SIM1}, ui.ErrSENoReader)
}
