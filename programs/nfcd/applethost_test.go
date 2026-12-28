package nfcd

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/hal/se/testhost"
	"github.com/kario-os/kario/hal/se/tsm"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// counterKind is kario's own test applet, which nfcd has no code for.
const counterKind = testhost.Kind

// hanging is the counter whose reader's DEBIT gets no answer while the
// file NFCD_TEST_HANG names is there: the host prints "debit" and waits.
type hanging struct{ *testhost.Counter }

func (h hanging) Process(cmd []byte, contactless bool) []byte {
	if f := os.Getenv("NFCD_TEST_HANG"); f != "" && testhost.IsDebit(cmd, contactless) {
		if _, err := os.Stat(f); err == nil {
			fmt.Println("debit")
			select {}
		}
	}
	return h.Counter.Process(cmd, contactless)
}

// TestAppletHostProcess is the counter's host, a process of its own as an
// image's is: it serves on the socket handed to it as fd 3, as a socket
// unit hands it.
func TestAppletHostProcess(t *testing.T) {
	if os.Getenv("NFCD_TEST_APPLET_HOST") == "" {
		t.Skip("the applet host's process")
	}
	t.Setenv("LISTEN_PID", strconv.Itoa(os.Getpid()))
	t.Setenv("LISTEN_FDS", "1")
	load := func(state json.RawMessage) (se.Applet, error) {
		a, err := testhost.Load(state)
		if err != nil {
			return nil, err
		}
		return hanging{a.(*testhost.Counter)}, nil
	}
	t.Fatal(wire.Serve("applets", se.ServeApplets(map[string]se.HostedKind{
		counterKind: {New: func() se.Applet { return hanging{&testhost.Counter{}} }, Load: load},
	})))
}

// hostSocket is a listening socket at path the test keeps open, as systemd
// keeps a socket unit's while its service comes and goes.
func hostSocket(t *testing.T, path string) *os.File {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ul := ln.(*net.UnixListener)
	ul.SetUnlinkOnClose(false)
	f, err := ul.File()
	ln.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// hostProcess is the counter's host serving on a socket of hostSocket;
// lines is what it prints.
type hostProcess struct {
	cmd   *exec.Cmd
	lines chan string
}

func startHostProcess(t *testing.T, ln *os.File, hangFile string) *hostProcess {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestAppletHostProcess$")
	cmd.Env = append(os.Environ(), "NFCD_TEST_APPLET_HOST=1", "NFCD_TEST_HANG="+hangFile)
	cmd.ExtraFiles = []*os.File{ln}
	cmd.Stdout = w
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w.Close()
	p := &hostProcess{cmd: cmd, lines: make(chan string, 64)}
	go func() {
		defer r.Close()
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			p.lines <- sc.Text()
		}
		close(p.lines)
	}()
	t.Cleanup(p.kill)
	return p
}

// kill ends the host as a crash does.
func (p *hostProcess) kill() {
	_ = p.cmd.Process.Kill()
	_ = p.cmd.Wait()
}

func (p *hostProcess) waitFor(t *testing.T, line string) {
	t.Helper()
	timeout := time.After(30 * time.Second)
	for {
		select {
		case l, ok := <-p.lines:
			if !ok {
				t.Fatalf("the host ended before printing %q", line)
			}
			if l == line {
				return
			}
		case <-timeout:
			t.Fatalf("the host never printed %q", line)
		}
	}
}

func writeDropIn(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// waitLonger makes the element wait d for a host's answer in this test.
func waitLonger(t *testing.T, d time.Duration) {
	prev := appletHostWait
	appletHostWait = d
	t.Cleanup(func() { appletHostWait = prev })
}

var counterService = testhost.Service

// counterDropIn is the image's drop-in for the host (testhost.DropIn).
const counterDropIn = `{"kinds": ["kario-test-counter"], "socket": "applet-testhost.sock"}`

// allowCounter gives the wallet the ISD, as the issuer's rule does for
// the app its TSM installs through; the TSM writes the rules for the
// counter's domain and applet (counterTSM).
func (w *world) allowCounter() {
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: hex.EncodeToString(se.ISDAID), Rules: true, Allow: []string{walletKey}})
}

// counterTSM is the TSM stand-in installing the counter for the wallet.
func counterTSM() *tsm.Server {
	return &tsm.Server{ISD: se.TestISDKeys, App: appHash(walletKey), Service: counterService}
}

var counterAID = strings.ToUpper(hex.EncodeToString(counterService.Applet))

var counterCard = svc.NFCAppCard{App: walletID, AppName: "Wallet", Card: "counter", Name: "Counter card", Category: ui.NFCOther,
	AIDs: []string{counterAID}, SE: true}

// readCounter is the counter's balance and debits as the wallet reads
// them through se.*.
func (w *world) readCounter(t *testing.T) (balance, debits int) {
	t.Helper()
	me := svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: "eSE1", AID: counterAID}
	me.Session = w.seCall(t, svc.NFCSEOpen, me, "").(ui.SESession).Session
	defer w.call(svc.NFCSEClose, me)
	me.Channel = w.seCall(t, svc.NFCSEChannel, me, "").(ui.SEChannel).Channel
	read := func(cmd string) int {
		t.Helper()
		a := me
		a.APDU = cmd
		r, _ := hex.DecodeString(w.seCall(t, svc.NFCSETransmit, a, "").(ui.SETransmitRes).APDU)
		if nfc.SW(r) != 0x9000 || len(r) != 6 {
			t.Fatalf("%s: % X", cmd, r)
		}
		return int(binary.BigEndian.Uint32(r))
	}
	return read("805C000204"), read("805E000004")
}

// An applet kind nfcd has no code for, run by a host process a drop-in
// names: the TSM stand-in installs it through the wallet's se.* session
// (LOAD and INSTALL [for install] of the kind), a gate debits it through
// the simulated controller, the wallet reads its balance and its count of
// debits through se.*. The host killed in the middle of a debit, the gate
// is not paid and nothing changed; started again, the next gate is. Its
// state is nfcd's and survives nfcd's restart, and the TSM takes it out.
func TestAppletHostEndToEnd(t *testing.T) {
	waitLonger(t, 20*time.Second)
	dir, run, dropIns := t.TempDir(), t.TempDir(), t.TempDir()
	hangFile := filepath.Join(t.TempDir(), "hang")
	ln := hostSocket(t, filepath.Join(run, testhost.Socket))
	host := startHostProcess(t, ln, hangFile)
	writeDropIn(t, dropIns, testhost.DropIn, counterDropIn)
	sim := nfc.NewSim()
	w := newHostingWorld(t, dir, sim, sim, appletHosts(sim, dropIns, run))
	w.allowCounter()
	srv := httptest.NewServer(counterTSM())
	defer srv.Close()
	if err := w.relay(t, srv.URL, walletID, walletKey, tsm.JobInstall); err != nil {
		t.Fatalf("the TSM installing the hosted kind: %v", err)
	}
	w.policy(false, true, counterCard)
	gate := svc.NFCTapArgs{Kind: "gate", Name: "metro", AID: counterAID, Fare: 200}
	w.tap(t, gate, true, "Counter card")
	if b, n := w.readCounter(t); b != 300 || n != 1 {
		t.Fatalf("after a gate: balance %d, %d debits", b, n)
	}

	if err := os.WriteFile(hangFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tapped := make(chan svc.NFCTapRes, 1)
	go func() {
		a := gate
		a.PatienceMS = 500
		out, err := w.call(svc.NFCSimTap, a)
		r, _ := out.(svc.NFCTapRes)
		if err != nil {
			r.Note = err.Error()
		}
		tapped <- r
	}()
	host.waitFor(t, "debit")
	host.kill()
	if r := <-tapped; r.OK || r.Note != nfc.ErrLost.Error() {
		t.Fatalf("the host killed in the middle of the debit: %+v, want the reader's %q", r, nfc.ErrLost)
	}
	os.Remove(hangFile)
	startHostProcess(t, ln, hangFile)
	if b, n := w.readCounter(t); b != 300 || n != 1 {
		t.Fatalf("after the debit the host was killed in: balance %d, %d debits", b, n)
	}
	w.tap(t, gate, true, "Counter card")
	if b, n := w.readCounter(t); b != 100 || n != 2 {
		t.Fatalf("the host started again, after a gate: balance %d, %d debits", b, n)
	}

	sim = nfc.NewSim()
	again := newHostingWorld(t, dir, sim, sim, appletHosts(sim, dropIns, run))
	if b, n := again.readCounter(t); b != 100 || n != 2 {
		t.Fatalf("after nfcd's restart: balance %d, %d debits", b, n)
	}
	if err := again.relay(t, srv.URL, walletID, walletKey, tsm.JobRemove); err != nil {
		t.Fatal(err)
	}
	if a := again.e.se.el.Applet(counterService.Applet); a != nil {
		t.Fatalf("the TSM took the service out, the applet is there: %T", a)
	}
}

// nfcd started without the drop-in of a host whose applet eSE1 holds (the
// package that has it taken out, the image's drop-in gone) keeps the
// applet, dormant: the gate gets no answer, the wallet's channel is
// closed, and its state, registry entry and load file stay through the
// next write of se.json. Started with the drop-in back, it answers with
// the state it had, and the TSM takes it out.
func TestAppletHostDropInGone(t *testing.T) {
	waitLonger(t, 20*time.Second)
	dir, run, dropIns := t.TempDir(), t.TempDir(), t.TempDir()
	startHostProcess(t, hostSocket(t, filepath.Join(run, testhost.Socket)), "")
	writeDropIn(t, dropIns, testhost.DropIn, counterDropIn)
	sim := nfc.NewSim()
	w := newHostingWorld(t, dir, sim, sim, appletHosts(sim, dropIns, run))
	w.allowCounter()
	srv := httptest.NewServer(counterTSM())
	defer srv.Close()
	if err := w.relay(t, srv.URL, walletID, walletKey, tsm.JobInstall); err != nil {
		t.Fatal(err)
	}
	w.policy(false, true, counterCard)
	gate := svc.NFCTapArgs{Kind: "gate", Name: "metro", AID: counterAID, Fare: 200}
	w.tap(t, gate, true, "Counter card")
	before := w.e.se.el.Image()

	logged := &logs{}
	prev := log.Writer()
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(prev) })
	sim = nfc.NewSim()
	gone := newHostingWorld(t, dir, sim, sim, appletHosts(sim, t.TempDir(), run))
	log.SetOutput(prev)
	gone.policy(false, true, counterCard)
	mute := gate
	mute.PatienceMS = 500
	if r := gone.must(svc.NFCSimTap, mute).(svc.NFCTapRes); r.OK || r.Note != nfc.ErrLost.Error() {
		t.Fatalf("a gate at the dormant applet: %+v, want a mute card's %q", r, nfc.ErrLost)
	}
	me := svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: "eSE1", AID: counterAID}
	me.Session = gone.seCall(t, svc.NFCSEOpen, me, "").(ui.SESession).Session
	gone.seCall(t, svc.NFCSEChannel, me, ui.ErrSEClosed)
	gone.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500})
	var saved se.Image
	if _, err := statefile.ReadJSON(filepath.Join(dir, "nfc", "se.json"), &saved); err != nil {
		t.Fatal(err)
	}
	kept := func(im se.Image) string {
		var applets []se.AppletImage
		for _, a := range im.Applets {
			if a.Kind == counterKind {
				applets = append(applets, a)
			}
		}
		raw, _ := json.Marshal([]any{applets, im.GP.LoadFiles, im.GP.Apps})
		return string(raw)
	}
	if got, want := kept(saved), kept(before); got != want || !strings.Contains(got, `"debits":1`) {
		t.Fatalf("se.json written without the host:\n%s\nwant\n%s", got, want)
	}
	if l := logged.String(); !strings.Contains(l, `applet kind "kario-test-counter": no drop-in names its host`) {
		t.Fatalf("log: %s", l)
	}

	sim = nfc.NewSim()
	back := newHostingWorld(t, dir, sim, sim, appletHosts(sim, dropIns, run))
	if b, n := back.readCounter(t); b != 300 || n != 1 {
		t.Fatalf("the host back: balance %d, %d debits", b, n)
	}
	back.policy(false, true, counterCard)
	back.tap(t, gate, true, "Counter card")
	if b, n := back.readCounter(t); b != 100 || n != 2 {
		t.Fatalf("the host back, after a gate: balance %d, %d debits", b, n)
	}
	if err := back.relay(t, srv.URL, walletID, walletKey, tsm.JobRemove); err != nil {
		t.Fatal(err)
	}
	if im := back.e.se.el.Image(); len(im.GP.LoadFiles) != 0 || back.e.se.el.Applet(counterService.Applet) != nil {
		t.Fatalf("the TSM took the service out: %+v", im.GP)
	}
	back.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: hex.EncodeToString(se.ISDAID), Rules: true, Remove: true})
	if back.e.se.el.Applet(se.ISDAID) == nil {
		t.Fatal("the ISD went with its rules")
	}
	me.Session = back.seCall(t, svc.NFCSEOpen, me, "").(ui.SESession).Session
	me.AID = hex.EncodeToString(se.ISDAID)
	back.seCall(t, svc.NFCSEChannel, me, ui.ErrSEDenied)
}

// A host that takes no command and answers none: each command waits
// appletHostWait, no longer, and the applet is mute: the gate gets
// nothing, the wallet's channel is closed. The purse compiled in pays
// meanwhile.
func TestAppletHostStuck(t *testing.T) {
	waitLonger(t, 300*time.Millisecond)
	run, dropIns := t.TempDir(), t.TempDir()
	ln, err := net.Listen("unix", filepath.Join(run, "stuck.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	writeDropIn(t, dropIns, "stuck.json", `{"kinds": ["kario-test-counter"], "socket": "stuck.sock"}`)
	sim := nfc.NewSim()
	hosts := appletHosts(sim, dropIns, run)
	w := newHostingWorld(t, t.TempDir(), sim, sim, hosts)
	w.e.se.el.Install(counterService.Applet, hosts[counterKind].Code(counterKind)())
	issue(t, w.e.se.el, se.StoreRule(se.SEACRule{Hash: appHash(walletKey), APDU: se.AccessAlways}))
	w.must(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500})
	w.policy(false, true, seCard, counterCard)
	start := time.Now()
	w.tap(t, svc.NFCTapArgs{Kind: "gate", Name: "metro", AID: counterAID, Fare: 200}, false, "Counter card")
	me := svc.NFCSEArgs{App: walletID, Identity: walletKey, Reader: "eSE1", AID: counterAID}
	me.Session = w.seCall(t, svc.NFCSEOpen, me, "").(ui.SESession).Session
	w.seCall(t, svc.NFCSEChannel, me, ui.ErrSEClosed)
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("two commands to a stuck host took %v", d)
	}
	w.tap(t, svc.NFCTapArgs{Kind: "gate", Name: "metro", AID: transitAID, Fare: 200}, true, "Feiqian transit card")
	if b := w.purse(t); b != 300 {
		t.Fatalf("the purse compiled in: %d", b)
	}
}

// The drop-ins name the hosts and their kinds, in the order of their
// names; a kind compiled in or named before, a socket not a file name in
// the run directory, a kind name out of bounds, no kinds and a file that
// does not read are left out and logged. Other files are not drop-ins.
func TestAppletHostDropIns(t *testing.T) {
	dir, run := t.TempDir(), "/run/phone"
	for name, body := range map[string]string{
		"a.json": `{"kinds": ["kario-test-counter", "purse"], "socket": "a.sock"}`,
		"b.json": `{"kinds": ["kario-test-counter", "other"], "socket": "b.sock"}`,
		"c.json": `{"kinds": ["third"], "socket": "../c.sock"}`,
		"d.json": `{"kinds": ["Third"], "socket": "d.sock"}`,
		"e.json": `{"kinds": [], "socket": "e.sock"}`,
		"f.json": `not json`,
		"g.txt":  `{"kinds": ["fourth"], "socket": "g.sock"}`,
	} {
		writeDropIn(t, dir, name, body)
	}
	logged := &logs{}
	prev := log.Writer()
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(prev) })
	hosts := appletHosts(nfc.NewSim(), dir, run)
	got := map[string]string{}
	for k, h := range hosts {
		got[k] = h.Path
	}
	if want := map[string]string{counterKind: "/run/phone/a.sock", "other": "/run/phone/b.sock"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("hosts %v, want %v", got, want)
	}
	if h := hosts["other"]; h.Wait != appletHostWait || h.Logf == nil {
		t.Fatalf("a host's wait %v", h.Wait)
	}
	l := logged.String()
	for _, want := range []string{`a.json: kind "purse" is taken`, `b.json: kind "kario-test-counter" is taken`, `c.json: socket "../c.sock"`,
		`d.json: kind "Third"`, `e.json: no kinds`, `f.json: invalid character`} {
		if !strings.Contains(l, want) {
			t.Errorf("the log has no %q: %s", want, l)
		}
	}
	if strings.Contains(l, "g.txt") {
		t.Errorf("a file not a drop-in was read: %s", l)
	}
}

// Behind any controller but the simulated one (NCI's, the kernel's)
// nothing reaches a host: the drop-ins are left alone, which is logged,
// and the engine has no simulated element to run their kinds in.
func TestAppletHostsOnlySimulated(t *testing.T) {
	dir := t.TempDir()
	writeDropIn(t, dir, testhost.DropIn, counterDropIn)
	logged := &logs{}
	prev := log.Writer()
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(prev) })
	ctl := &own{Sim: nfc.NewSim()}
	if hosts := appletHosts(ctl, dir, t.TempDir()); hosts != nil {
		t.Fatalf("hosts behind a real controller: %v", hosts)
	}
	if l := logged.String(); !strings.Contains(l, "only the simulated element has them") {
		t.Fatalf("log: %s", l)
	}
	e := newEngineHosting(ctl, t.TempDir(), map[string]*se.AppletHost{counterKind: {Path: filepath.Join(dir, "x.sock")}}, func(svc.NFCEvent) {})
	if e.se.el != nil {
		t.Fatal("a simulated element behind a real controller")
	}
}
