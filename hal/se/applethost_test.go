package se

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/wire"
)

// testPurse is the purse as a host runs it, under a kind the element has
// no code for.
var testPurse = map[string]HostedKind{"test-purse": {New: func() Applet { return NewPurse(0) }, Load: LoadPurse}}

// testHost serves h on path until stopped (at the end of the test, or as
// a killed host goes: its connections closed with it).
type testHost struct {
	ln    net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func startHost(t *testing.T, path string, h wire.Handler) *testHost {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	th := &testHost{ln: ln}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			th.mu.Lock()
			th.conns = append(th.conns, nc)
			th.mu.Unlock()
			go wire.ServeConn(wire.New(nc), h)
		}
	}()
	t.Cleanup(th.stop)
	return th
}

func (th *testHost) stop() {
	th.ln.Close()
	th.mu.Lock()
	defer th.mu.Unlock()
	for _, c := range th.conns {
		c.Close()
	}
	th.conns = nil
}

// balanceOn is what the purse on c holds.
func balanceOn(t *testing.T, c *UICCChannel) int {
	t.Helper()
	r, err := c.Transmit(nfc.GetBalance)
	if err != nil || nfc.SW(r) != 0x9000 || len(r) != 6 {
		t.Fatalf("GET BALANCE: % X, %v", r, err)
	}
	return int(binary.BigEndian.Uint32(r))
}

// An applet of a kind the element has no code for runs in its host: made
// as INSTALL [for install] makes one (Code), personalised, debited by a
// reader (what it tells of the debit reaching Transaction) and topped up
// through an app's channel. The element keeps its state, which restores
// into another element running it in the same host.
func TestHostedApplet(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "applets.sock")
	startHost(t, sock, ServeApplets(testPurse))
	h := &AppletHost{Path: sock}
	aid := []byte{0xF0, 0x01, 0x02, 0x03, 0x04, 0x05}
	s := NewSim("eSE1")
	setRules(t, s, rule(aid, wallet, AccessAlways))
	s.Install(aid, h.Code("test-purse")())
	if im := s.Image(); len(im.Applets) != 1 || string(im.Applets[0].State) != "null" {
		t.Fatalf("just installed: %+v", im.Applets)
	}
	if r := s.Applet(aid).(Personalizer).StoreData(PurseData(500), true); nfc.SW(r) != 0x9000 {
		t.Fatalf("STORE DATA: % X", r)
	}
	if r := s.Contactless(nfc.Select(aid)); nfc.SW(r) != 0x9000 {
		t.Fatalf("the reader's SELECT: % X", r)
	}
	if r := s.Contactless(nfc.Debit(200, 7)); nfc.SW(r) != 0x9000 || binary.BigEndian.Uint32(r) != 300 {
		t.Fatalf("the reader's debit: % X", r)
	}
	if got, notice := s.Transaction(); !bytes.Equal(got, aid) || !bytes.Equal(notice, PurseNotice(200, 300)) {
		t.Fatalf("the debit told: %X %X", got, notice)
	}
	c, sel, err := s.OpenSession(wallet).OpenLogicalChannel(aid)
	if err != nil || nfc.SW(sel) != 0x9000 {
		t.Fatalf("the app's channel: % X, %v", sel, err)
	}
	if r, err := c.Transmit(Credit(50)); err != nil || binary.BigEndian.Uint32(r) != 350 {
		t.Fatalf("the app's top-up: % X, %v", r, err)
	}
	if r, _ := c.Transmit(nfc.Debit(10, 7)); !bytes.Equal(r, SWSecurity) {
		t.Fatalf("an app's debit: % X", r)
	}

	im := s.Image()
	if len(im.Applets) != 1 || im.Applets[0].Kind != "test-purse" || string(im.Applets[0].State) != `{"balance":350}` {
		t.Fatalf("the image: %+v", im.Applets)
	}
	again := NewSim("eSE1")
	if err := again.InstallISD(TestISDKeys, nil); err != nil {
		t.Fatal(err)
	}
	if err := again.Restore(im, map[string]func(json.RawMessage) (Applet, error){"test-purse": h.Loader("test-purse")}); err != nil {
		t.Fatal(err)
	}
	c, _, err = again.OpenSession(wallet).OpenLogicalChannel(aid)
	if err != nil || balanceOn(t, c) != 350 {
		t.Fatalf("restored: %v", err)
	}
}

// An applet of a kind no host runs at a restore (its drop-in gone)
// restores dormant: its state, registry entry and load file stay as they
// were, in each image after, and it answers nothing. Its domain loads
// and installs no new applet of the kind meanwhile, but deletes it.
// Restored where its host runs the kind again, it answers with the
// state it had.
func TestDormantApplet(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "applets.sock")
	startHost(t, sock, ServeApplets(testPurse))
	h := &AppletHost{Path: sock}
	hosting := func() *Sim {
		s := NewSim("eSE1")
		if err := s.InstallISD(TestISDKeys, Code{"test-purse": h.Code("test-purse")}); err != nil {
			t.Fatal(err)
		}
		setRules(t, s, rule(nil, wallet, AccessAlways))
		return s
	}
	s := hosting()
	installSSD(t, s, PrivAuthorizedManage)
	sd := openSCP(t, s, ssdAID, ssdKeys, LevelCMAC|LevelCDEC|LevelRMAC)
	sd.must(cmd(0xE6, 0x02, 0x00, lvTest(fileAID, nil, nil, nil, nil)))
	sd.must(cmd(0xE8, 0x80, 0x00, LoadFileData("test-purse")))
	sd.must(cmd(0xE6, 0x0C, 0x00, lvTest(fileAID, appAID, appAID, []byte{0}, []byte{0xC9, 0x00}, nil)))
	sd.must(cmd(0xE6, 0x20, 0x00, lvTest(nil, nil, appAID, nil, nil, nil)))
	sd.must(cmd(0xE2, 0x80, 0x00, PurseData(700)))
	want, _ := json.Marshal(s.Image())

	var im Image
	json.Unmarshal(want, &im)
	gone := gpElement(t)
	if err := gone.Restore(im, map[string]func(json.RawMessage) (Applet, error){PurseKind: LoadPurse, "test-purse": Dormant("test-purse")}); err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(gone.Image()); !bytes.Equal(got, want) {
		t.Fatalf("the image restored dormant:\n%s\nwant\n%s", got, want)
	}
	if r := gone.Contactless(nfc.Select(appAID)); r != nil {
		t.Fatalf("a reader's SELECT: % X", r)
	}
	if _, _, err := gone.OpenSession(wallet).OpenLogicalChannel(appAID); err != ErrClosed {
		t.Fatalf("an app's channel: %v", err)
	}
	if r := gone.Applet(appAID).(Personalizer).StoreData(PurseData(9), true); !bytes.Equal(r, nfc.SWUnknown) {
		t.Fatalf("STORE DATA: % X", r)
	}
	sd = openSCP(t, gone, ssdAID, ssdKeys, LevelCMAC|LevelCDEC|LevelRMAC)
	other, otherApp := []byte{0xF0, 0x50, 0x4B, 0x47, 0x02}, []byte{0xF0, 0x41, 0x50, 0x50, 0x02}
	sd.must(cmd(0xE6, 0x02, 0x00, lvTest(other, nil, nil, nil, nil)))
	if sw := sd.send(cmd(0xE8, 0x80, 0x00, LoadFileData("test-purse"))); sw != 0x6A80 {
		t.Fatalf("a load file of the dormant kind: %04X", sw)
	}
	if sw := sd.send(cmd(0xE6, 0x0C, 0x00, lvTest(fileAID, otherApp, otherApp, []byte{0}, []byte{0xC9, 0x00}, nil))); sw != 0x6A80 {
		t.Fatalf("an applet from the dormant kind's load file: %04X", sw)
	}

	back := hosting()
	if err := back.Restore(gone.Image(), map[string]func(json.RawMessage) (Applet, error){"test-purse": h.Loader("test-purse")}); err != nil {
		t.Fatal(err)
	}
	c, _, err := back.OpenSession(wallet).OpenLogicalChannel(appAID)
	if err != nil || balanceOn(t, c) != 700 {
		t.Fatalf("its host back: %v", err)
	}
	if g := back.Image().GP; len(g.LoadFiles) != 1 || len(g.Apps) != 1 || g.Apps[0].State != lcPersonalized {
		t.Fatalf("the registry with its host back: %+v", g)
	}

	sd.must(cmd(0xE4, 0x00, 0x80, append([]byte{0x4F, byte(len(fileAID))}, fileAID...)))
	if g := gone.Image(); gone.Applet(appAID) != nil || len(g.Applets) != 0 || len(g.GP.LoadFiles) != 0 || len(g.GP.Apps) != 0 {
		t.Fatalf("the dormant applet deleted with its load file: %+v", g)
	}
}

// A command its host does not answer: with no host there, a stuck one
// (past Wait, no longer) and one killed while it has the command (at
// once). A reader's gets nil, an app's closes its channel, a STORE DATA
// fails with 6F00, and the applet's state stays what it was: a late
// answer is dropped. Each is logged; the host back, the next command
// reaches it.
func TestHostedAppletMute(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "applets.sock")
	var mu sync.Mutex
	var logged []string
	logf := func(f string, args ...any) {
		mu.Lock()
		logged = append(logged, fmt.Sprintf(f, args...))
		mu.Unlock()
	}
	h := &AppletHost{Path: sock, Wait: 200 * time.Millisecond, Logf: logf}
	aid := []byte{0xF0, 0x01, 0x02, 0x03, 0x04, 0x05}
	s := NewSim("eSE1")
	setRules(t, s, rule(nil, wallet, AccessAlways))
	a, err := h.Loader("test-purse")(json.RawMessage(`{"balance":500}`))
	if err != nil {
		t.Fatal(err)
	}
	s.Install(aid, a)
	ss := s.OpenSession(wallet)
	state := func(i int) string { return string(s.Image().Applets[i].State) }

	if r := s.Contactless(nfc.Select(aid)); r != nil {
		t.Fatalf("no host, the reader's SELECT: % X", r)
	}
	if _, _, err := ss.OpenLogicalChannel(aid); err != ErrClosed {
		t.Fatalf("no host, the app's channel: %v", err)
	}
	if r := a.(Personalizer).StoreData(PurseData(9), true); !bytes.Equal(r, nfc.SWUnknown) {
		t.Fatalf("no host, STORE DATA: % X", r)
	}

	purse := ServeApplets(testPurse)
	held := make(chan struct{})
	t.Cleanup(func() { close(held) })
	got := make(chan string, 4)
	stuck := startHost(t, sock, func(method string, params json.RawMessage) (any, error) {
		got <- method
		<-held
		return purse(method, params)
	})
	start := time.Now()
	if r := s.Contactless(nfc.Debit(100, 7)); r != nil {
		t.Fatalf("a stuck host, the reader's debit: % X", r)
	}
	if d := time.Since(start); d < h.Wait || d > 5*time.Second {
		t.Fatalf("a stuck host held the command %v, want its wait, %v", d, h.Wait)
	}
	<-got
	stuck.stop()
	startHost(t, sock, purse)
	c, _, err := ss.OpenLogicalChannel(aid)
	if err != nil || balanceOn(t, c) != 500 || state(0) != `{"balance":500}` {
		t.Fatalf("the host back: %v, state %s", err, state(0))
	}

	// A host killed in the middle: what it was given goes with it.
	other := []byte{0xF0, 0x01, 0x02, 0x03, 0x04, 0x06}
	h2 := &AppletHost{Path: filepath.Join(dir, "killed.sock"), Wait: time.Minute, Logf: logf}
	a2, _ := h2.Loader("test-purse")(json.RawMessage(`{"balance":500}`))
	s.Install(other, a2)
	killed := startHost(t, h2.Path, func(method string, params json.RawMessage) (any, error) {
		var c AppletCommand
		if json.Unmarshal(params, &c) == nil && strings.EqualFold(c.APDU[2:4], "52") {
			got <- method
			<-held
		}
		return purse(method, params)
	})
	c2, _, err := ss.OpenLogicalChannel(other)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		<-got
		killed.stop()
	}()
	start = time.Now()
	if _, err := c2.Transmit(Credit(50)); err != ErrClosed {
		t.Fatalf("a host killed while it has the command: %v", err)
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Fatalf("a killed host held the command %v", d)
	}
	if _, err := c2.Transmit(nfc.GetBalance); err != ErrClosed || state(1) != `{"balance":500}` {
		t.Fatalf("the channel after: %v, state %s", err, state(1))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(logged) != 5 || !strings.Contains(logged[3], `"test-purse"`) || !strings.Contains(logged[3], "no answer within 200ms") ||
		!strings.Contains(logged[4], "killed.sock") {
		t.Fatalf("logged %q", logged)
	}
}

// What a host answers that is no applet's answer, and a host's refusal,
// are no answer; the state stays.
func TestHostedAppletBadAnswers(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "applets.sock")
	big := json.RawMessage(`"` + strings.Repeat("x", MaxAppletState) + `"`)
	answers := []AppletAnswer{
		{APDU: "zz", State: json.RawMessage(`{}`)},
		{APDU: "90", State: json.RawMessage(`{}`)},
		{APDU: "9000"},
		{APDU: "9000", State: big},
		{APDU: "9000", State: json.RawMessage(`{}`), Notice: "z"},
	}
	var mu sync.Mutex
	n := 0
	startHost(t, sock, func(string, json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		n++
		if n > len(answers) {
			return nil, errors.New("no applet of this kind here")
		}
		return answers[n-1], nil
	})
	h := &AppletHost{Path: sock}
	a, _ := h.Loader("test-purse")(json.RawMessage(`{"balance":500}`))
	for i := range len(answers) + 1 {
		if r := a.Process(nfc.GetBalance, false); r != nil {
			t.Errorf("answer %d: % X", i, r)
		}
	}
	if st := string(a.(Stateful).State()); st != `{"balance":500}` {
		t.Fatalf("the state: %s", st)
	}
	if _, err := h.Loader("test-purse")(big); err == nil {
		t.Fatal("a state too big restored")
	}
}

// The host's side: a kind it does not run, a method it does not have and
// an applet that keeps no state are refused; a STORE DATA for an applet
// that takes none is 6D00; only a reader's command tells a notice.
func TestServeApplets(t *testing.T) {
	serve := ServeApplets(map[string]HostedKind{
		"test-purse": testPurse["test-purse"],
		"stateless":  {New: func() Applet { return noState{} }},
	})
	call := func(method string, c AppletCommand) (AppletAnswer, error) {
		raw, _ := json.Marshal(c)
		out, err := serve(method, raw)
		a, _ := out.(AppletAnswer)
		return a, err
	}
	if _, err := call(AppletMethod, AppletCommand{Kind: "other", State: json.RawMessage("null"), APDU: "00"}); err == nil {
		t.Fatal("a kind the host does not run")
	}
	if _, err := call("se.other", AppletCommand{Kind: "test-purse"}); err == nil {
		t.Fatal("another method")
	}
	if _, err := call(AppletMethod, AppletCommand{Kind: "stateless", APDU: "00A4040000"}); err == nil {
		t.Fatal("an applet that keeps no state")
	}
	debit := fmt.Sprintf("%X", nfc.Debit(200, 7))
	a, err := call(AppletMethod, AppletCommand{Kind: "test-purse", State: json.RawMessage(`{"balance":500}`), APDU: debit, Contactless: true})
	if err != nil || a.APDU != "0000012c9000" || string(a.State) != `{"balance":300}` || a.Notice != fmt.Sprintf("%x", PurseNotice(200, 300)) {
		t.Fatalf("a reader's debit: %+v, %v", a, err)
	}
	a, err = call(AppletMethod, AppletCommand{Kind: "test-purse", State: json.RawMessage(`{"balance":500}`), APDU: fmt.Sprintf("%X", Credit(5))})
	if err != nil || a.Notice != "" || string(a.State) != `{"balance":505}` {
		t.Fatalf("an app's top-up: %+v, %v", a, err)
	}
	a, err = call(AppletMethod, AppletCommand{Kind: "test-purse", State: json.RawMessage("null"), APDU: fmt.Sprintf("%X", PurseData(700)), Store: true, Last: true})
	if err != nil || a.APDU != "9000" || string(a.State) != `{"balance":700}` {
		t.Fatalf("STORE DATA for a new purse: %+v, %v", a, err)
	}
	plain := ServeApplets(map[string]HostedKind{"plain": {New: func() Applet { return emptyState{} }}})
	raw, _ := json.Marshal(AppletCommand{Kind: "plain", State: json.RawMessage("null"), APDU: "C10400000001", Store: true, Last: true})
	if out, err := plain(AppletMethod, raw); err != nil || out.(AppletAnswer).APDU != "6d00" {
		t.Fatalf("STORE DATA for an applet that takes none: %+v, %v", out, err)
	}
}

// noState answers 9000 and keeps no state.
type noState struct{}

func (noState) Process([]byte, bool) []byte { return []byte{0x90, 0x00} }

// emptyState keeps an empty state and takes no personalisation.
type emptyState struct{ noState }

func (emptyState) Kind() string           { return "plain" }
func (emptyState) State() json.RawMessage { return json.RawMessage(`{}`) }

// Commands for one hosted applet from a reader and from apps at once, the
// element's image read meanwhile: each reaches the host after the one
// before it was answered, so none is lost.
func TestHostedAppletConcurrent(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "applets.sock")
	startHost(t, sock, ServeApplets(testPurse))
	h := &AppletHost{Path: sock}
	aid := []byte{0xF0, 0x01, 0x02, 0x03, 0x04, 0x05}
	s := NewSim("eSE1")
	setRules(t, s, rule(aid, wallet, AccessAlways))
	a, _ := h.Loader("test-purse")(json.RawMessage(`{"balance":1000}`))
	s.Install(aid, a)
	var wg sync.WaitGroup
	for range 4 {
		c, _, err := s.OpenSession(wallet).OpenLogicalChannel(aid)
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			for range 10 {
				if r, err := c.Transmit(Credit(1)); err != nil || nfc.SW(r) != 0x9000 {
					t.Errorf("top-up: % X, %v", r, err)
				}
			}
		})
	}
	wg.Go(func() {
		s.Contactless(nfc.Select(aid))
		for range 10 {
			if r := s.Contactless(nfc.Debit(2, 7)); nfc.SW(r) != 0x9000 {
				t.Errorf("debit: % X", r)
			}
			s.Transaction()
		}
	})
	wg.Go(func() {
		for range 20 {
			s.Image()
		}
	})
	wg.Wait()
	if st := string(s.Image().Applets[0].State); st != `{"balance":1020}` {
		t.Fatalf("after 40 top-ups of 1 and 10 debits of 2 from 1000: %s", st)
	}
}
