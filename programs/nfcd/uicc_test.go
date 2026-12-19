package nfcd

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/nfc"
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
// telephonyd), whose card is the test double: an ARA-M and a purse, kept
// in memory, or with --state-dir in the file nfcd's SIM1 over SWP is
// (se.go). It answers its socket and a client to drive the simulated card
// with.
type telephonyd struct {
	sock string
	cmd  *exec.Cmd
	cl   *wire.Client
}

func startTelephonyd(t *testing.T, args ...string) *telephonyd {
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
	tel := &telephonyd{sock: filepath.Join(run, svc.TelephonydSock), cmd: exec.Command(bin, append([]string{"--run-dir", run, "--modem", "sim"}, args...)...)}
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

// swpController is a controller other than the simulated one (an NCI one)
// that reaches SIM1 over SWP.
type swpController struct{ *nfc.Sim }

func (c swpController) Info() nfc.Info {
	info := c.Sim.Info()
	info.SE, info.Elements = true, []string{nfc.SIM1}
	return info
}

// SIM1 behind a controller that reaches it over SWP: whether an app hears
// of the card's applets' transactions is the card's ARA-M's word, read
// through telephonyd at each question, so the answers follow each change
// of the rules: an NFC-AR-DO that allows (where the rule refuses a
// channel) and one that refuses (where the channel opens), a refusal for
// the applet over every applet's rule that allows, and with no NFC-AR-DO
// the APDU access (always, filters, never). Without an ARA-M nobody hears;
// with the card out, telephonyd gone, no SWP to the SIM (a netlink
// controller), and for an eSE there, there is no such element.
func TestSIMEventsFollowTheARAM(t *testing.T) {
	tel := startTelephonyd(t)
	c := swpController{nfc.NewSim()}
	w := newWorldOn(t, t.TempDir(), c.Sim, c)
	w.e.se.withSIM(tel.sock)
	me := svc.NFCSEArgs{App: walletID, Identity: simWallet, Reader: SIM1, AID: simPurse}
	other := svc.NFCSEArgs{App: "com.example.game", Identity: simOther, Reader: SIM1, AID: simPurse}
	rules := func(rs ...svc.TelSimUICCRule) { tel.card(t, svc.TelSimUICCArgs{Rules: rs}) }

	rules(svc.TelSimUICCRule{AID: simPurse, App: simWallet, APDU: "never", NFC: "always"})
	w.seCall(t, svc.NFCSEEvents, me, "")
	w.seCall(t, svc.NFCSEEvents, other, ui.ErrSEDenied)
	ch := me
	ch.Session = w.seCall(t, svc.NFCSEOpen, ch, "").(ui.SESession).Session
	w.seCall(t, svc.NFCSEChannel, ch, ui.ErrSEDenied)

	rules(svc.TelSimUICCRule{AID: simPurse, App: simWallet, APDU: "always", NFC: "never"})
	w.seCall(t, svc.NFCSEEvents, me, ui.ErrSEDenied)
	w.seCall(t, svc.NFCSEChannel, ch, "")
	w.seCall(t, svc.NFCSEClose, ch, "")

	rules(svc.TelSimUICCRule{APDU: "always", NFC: "always"}, svc.TelSimUICCRule{AID: simPurse, APDU: "always", NFC: "never"})
	w.seCall(t, svc.NFCSEEvents, me, ui.ErrSEDenied)
	elsewhere := me
	elsewhere.AID = "A0000000031010"
	w.seCall(t, svc.NFCSEEvents, elsewhere, "")

	rules(svc.TelSimUICCRule{AID: simPurse, App: simWallet, APDU: "always"})
	w.seCall(t, svc.NFCSEEvents, me, "")
	w.seCall(t, svc.NFCSEEvents, other, ui.ErrSEDenied)
	rules(svc.TelSimUICCRule{AID: simPurse, App: simWallet, APDU: "805C0002FFFFFFFF"})
	w.seCall(t, svc.NFCSEEvents, me, "")
	rules(svc.TelSimUICCRule{AID: simPurse, App: simWallet, APDU: "never"}, svc.TelSimUICCRule{APDU: "always", NFC: "always"})
	w.seCall(t, svc.NFCSEEvents, me, ui.ErrSEDenied)

	off, on := false, true
	rules(svc.TelSimUICCRule{APDU: "always", NFC: "always"})
	tel.card(t, svc.TelSimUICCArgs{ARAM: &off})
	w.seCall(t, svc.NFCSEEvents, me, ui.ErrSEDenied)
	tel.card(t, svc.TelSimUICCArgs{ARAM: &on})
	w.seCall(t, svc.NFCSEEvents, me, "")
	if n := tel.card(t, svc.TelSimUICCArgs{}).Channels; n != 0 {
		t.Fatalf("%d channels on the card after its rules were read", n)
	}
	noID := me
	noID.Identity = ""
	w.seCall(t, svc.NFCSEEvents, noID, "no identity for the access rules")
	w.seCall(t, svc.NFCSEEvents, svc.NFCSEArgs{App: walletID, Identity: simWallet, Reader: ui.SEReaderESE, AID: simPurse}, ui.ErrSENoReader)

	b := &noElement{Sim: nfc.NewSim()}
	bare := newWorldOn(t, t.TempDir(), b.Sim, b)
	bare.e.se.withSIM(tel.sock)
	bare.seCall(t, svc.NFCSEEvents, me, ui.ErrSENoReader)
	ch.Session = bare.seCall(t, svc.NFCSEOpen, me, "").(ui.SESession).Session
	bare.seCall(t, svc.NFCSEChannel, ch, "")
	bare.seCall(t, svc.NFCSEClose, ch, "")

	tel.tray(t, false)
	w.seCall(t, svc.NFCSEEvents, me, ui.ErrSENoReader)
	tel.tray(t, true)
	w.seCall(t, svc.NFCSEEvents, me, "")
	tel.stop()
	w.seCall(t, svc.NFCSEEvents, me, ui.ErrSENoReader)
}

// A telephonyd that reads no more (one killed, before nfcd's end of the
// socket hears it go; here one that shut its reading) is no card, as one
// gone is: the request that could not be written fails as se.ErrAbsent.
// Before, the write's error came back to the app, as it did now and then
// for TestSIMEventsFollowTheARAM's last call.
func TestTelephonydThatReadsNoMore(t *testing.T) {
	sock := filepath.Join(t.TempDir(), svc.TelephonydSock)
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	cl, err := wire.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	nc, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	if err := nc.(*net.UnixConn).CloseRead(); err != nil {
		t.Fatal(err)
	}
	card := &telCard{sock: sock, cl: cl}
	if _, err := card.state(); !errors.Is(err, se.ErrAbsent) {
		t.Fatalf("a telephonyd that reads no more: %v, want %v", err, se.ErrAbsent)
	}
}

// oneSIM is nfcd's engine on the simulated controller and telephonyd's
// simulated modem with one state directory, so one simulated SIM: the
// operator put a purse of balance cents in it through nfcd, the card's
// rules let the wallet reach it, the wallet's card is the SIM's, and me
// is the wallet's channel to the purse through telephonyd.
func oneSIM(t *testing.T, balance int) (*world, *telephonyd, svc.NFCSEArgs) {
	t.Helper()
	dir := t.TempDir()
	tel := startTelephonyd(t, "--state-dir", dir)
	w := newWorld(t, dir)
	w.e.se.withSIM(tel.sock)
	tel.card(t, svc.TelSimUICCArgs{Rules: []svc.TelSimUICCRule{{AID: simAID, App: simWallet, APDU: "always"}}})
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: simAID, Balance: balance, Reader: ui.SEReaderSIM})
	w.policy(false, true, simCard)
	me := svc.NFCSEArgs{App: walletID, Identity: simWallet, Reader: SIM1}
	me.Session = w.seCall(t, svc.NFCSEOpen, me, "").(ui.SESession).Session
	me.AID = simAID
	me.Channel = w.seCall(t, svc.NFCSEChannel, me, "").(ui.SEChannel).Channel
	return w, tel, me
}

// purseSays is the purse's balance in its answer to cmd on channel me.
func (w *world) purseSays(t *testing.T, me svc.NFCSEArgs, cmd []byte) int {
	t.Helper()
	me.APDU = hex.EncodeToString(cmd)
	r, _ := hex.DecodeString(w.seCall(t, svc.NFCSETransmit, me, "").(ui.SETransmitRes).APDU)
	if nfc.SW(r) != 0x9000 || len(r) != 6 {
		t.Fatalf("% X: % X", cmd, r)
	}
	return int(binary.BigEndian.Uint32(r))
}

// One simulated SIM (se.go, telephonyd/src/uicc.cpp): what a gate debits
// over SWP the wallet reads through telephonyd's channel, and what the
// wallet tops up there the next gate debits from, the app hearing none
// of the gates; the purse the card comes with too, its balance set
// through telephonyd's hook and read through nfcd's.
func TestOneSIMBothSides(t *testing.T) {
	w, tel, me := oneSIM(t, 900)
	gate := svc.NFCTapArgs{Kind: "gate", Name: "metro", AID: simAID, Fare: 200}
	w.tap(t, gate, true, "Feiqian T-Union card")
	if b := w.purseSays(t, me, nfc.GetBalance); b != 700 {
		t.Fatalf("the wallet's read after the gate's debit: %d, want 700", b)
	}
	if b := w.purseSays(t, me, se.Credit(500)); b != 1200 {
		t.Fatalf("the wallet's top-up: %d, want 1200", b)
	}
	if b := w.simPurse(t); b != 1200 {
		t.Fatalf("the purse over SWP after the wallet's top-up: %d, want 1200", b)
	}
	w.tap(t, gate, true, "Feiqian T-Union card")
	if b, n := w.purseSays(t, me, nfc.GetBalance), w.commands(); b != 1000 || n != 0 {
		t.Fatalf("after the second gate: %d, want 1000; the app got %d commands", b, n)
	}
	balance := 300
	tel.card(t, svc.TelSimUICCArgs{Balance: &balance})
	if b := w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: simPurse, Read: true, Reader: ui.SEReaderSIM}).(svc.NFCSimSERes).Balance; b != 300 {
		t.Fatalf("the card's own purse set through telephonyd: %d over SWP, want 300", b)
	}
}

// Gates over SWP and the wallet's top-ups through telephonyd at once lose
// none of either: each process changes the card under the lock of its
// file's directory, on what the other wrote.
func TestOneSIMBothAtOnce(t *testing.T) {
	w, _, me := oneSIM(t, 3000)
	const n = 20
	done := make(chan error, 1)
	go func() {
		a := me
		a.APDU = hex.EncodeToString(se.Credit(100))
		for range n {
			if _, err := w.call(svc.NFCSETransmit, a); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	gate := svc.NFCTapArgs{Kind: "gate", Name: "metro", AID: simAID, Fare: 100}
	for range n {
		w.tap(t, gate, true, "Feiqian T-Union card")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if b := w.purseSays(t, me, nfc.GetBalance); b != 3000 {
		t.Fatalf("after %d gates and %d top-ups of 1.00 each: %d, want 3000", n, n, b)
	}
}

// On the emulator nfcd and telephonyd are users of their own, nfcd of
// telephonyd's group (docs/17 §5.8): the card is sim-card/sim-card.json
// in the state directory, a directory of that group, and its file and
// copy are the group's to read whichever of the two wrote last.
func TestOneSIMFileTheGroupReads(t *testing.T) {
	w, _, me := oneSIM(t, 900)
	path := filepath.Join(filepath.Dir(filepath.Dir(w.e.path)), "sim-card", "sim-card.json")
	modes := func(who string) {
		t.Helper()
		for _, p := range []string{path, path + ".bak"} {
			st, err := os.Stat(p)
			if err != nil {
				t.Fatalf("after %s's write: %v", who, err)
			}
			if st.Mode().Perm() != 0o640 {
				t.Fatalf("%s after %s's write: mode %v, want 0640", filepath.Base(p), who, st.Mode())
			}
		}
	}
	modes("nfcd")
	if b := w.purseSays(t, me, se.Credit(100)); b != 1000 {
		t.Fatalf("the wallet's top-up through telephonyd: %d, want 1000", b)
	}
	modes("telephonyd")
}
