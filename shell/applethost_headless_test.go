package shell

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/hal/se/testhost"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// simElement is phone-nfcd's eSE1 as the applet host steps reach it: a
// simulated element with an issuer security domain that makes the
// counter, its se.* and sim.se as nfcd answers them (the rules written
// into its ARA-M as the issuer writes them, read back as the enforcer
// reads them), a gate's tap as the simulated controller routes it, and
// the test applet host's units, whose stop makes the counter mute. As
// nfcd, it reaches the host only through the socket's name in its run
// directory (link).
type simElement struct {
	el    *se.Sim
	link  string
	down  atomic.Bool
	mu    sync.Mutex
	n     int
	sess  map[string]*se.UICCSession
	chans map[string]*se.UICCChannel
	units []string
}

// withKey makes the app id one the store installed with a developer key
// of its own, which the element's rules name it by (the TSM's rules are
// for an app's hash; an app of the system image has one only where its
// build recorded it, imageKey).
func withKey(t *testing.T, c *Core, id string) {
	t.Helper()
	pub, _, _ := ed25519.GenerateKey(nil)
	installed(t, c.appByID(id), pub)
}

// hostedCounter is the counter, mute while its host is down or not
// where nfcd looks for it.
type hostedCounter struct {
	*testhost.Counter
	f *simElement
}

func (h hostedCounter) reached() bool {
	_, err := os.Stat(h.f.link)
	return err == nil && !h.f.down.Load()
}

func (h hostedCounter) Process(cmd []byte, contactless bool) []byte {
	if !h.reached() {
		return nil
	}
	return h.Counter.Process(cmd, contactless)
}

func (h hostedCounter) StoreData(data []byte, last bool) []byte {
	if !h.reached() {
		return append([]byte(nil), nfc.SWUnknown...)
	}
	return h.Counter.StoreData(data, last)
}

func startSimElement(t *testing.T, c *Core) *simElement {
	t.Helper()
	f := &simElement{el: se.NewSim(ui.SEReaderESE), link: filepath.Join(c.cfg.RunDir, testhost.Socket),
		sess: map[string]*se.UICCSession{}, chans: map[string]*se.UICCChannel{}}
	code := se.Code{testhost.Kind: func() se.Applet { return hostedCounter{Counter: &testhost.Counter{}, f: f} }}
	if err := f.el.InstallISD(se.TestISDKeys, code); err != nil {
		t.Fatal(err)
	}
	startFakeProc(t, c.nfcSock(), f.handle)
	dir := t.TempDir()
	dropIn, sock := filepath.Join(dir, testhost.DropIn), filepath.Join(dir, testhost.Socket)
	if err := os.WriteFile(dropIn, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	startFakeProc(t, sock, se.ServeApplets(testhost.Kinds))
	oldDropIn, oldSock, oldCtl := appletHostDropIn, appletHostSock, systemctl
	t.Cleanup(func() { appletHostDropIn, appletHostSock, systemctl = oldDropIn, oldSock, oldCtl })
	appletHostDropIn, appletHostSock, systemctl = dropIn, sock, f.systemctl
	return f
}

func (f *simElement) systemctl(args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	f.units = append(f.units, strings.Join(args, " "))
	f.mu.Unlock()
	switch args[0] {
	case "show":
		return []byte("Version=259\n"), nil, nil
	case "stop":
		f.down.Store(true)
	case "start":
		f.down.Store(false)
	}
	return nil, nil, nil
}

func seAnswer(err error) error {
	if errors.Is(err, se.ErrClosed) {
		return errors.New(ui.ErrSEClosed)
	}
	return err
}

func (f *simElement) handle(method string, params json.RawMessage) (any, error) {
	var a svc.NFCSEArgs
	_ = json.Unmarshal(params, &a)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case svc.NFCSimSE:
		var p svc.NFCSimSEArgs
		_ = json.Unmarshal(params, &p)
		aid, _ := hex.DecodeString(p.AID)
		if !p.Rules {
			return nil, errors.New("only the rules here")
		}
		if p.Read {
			res := svc.NFCSimSERes{Balance: -1}
			rules, err := f.el.Rules()
			for _, r := range rules {
				if bytes.Equal(r.AID, aid) {
					res.Allow = append(res.Allow, strings.ToUpper(hex.EncodeToString(r.Hash)))
				}
			}
			return res, err
		}
		cmds := [][]byte{se.DeleteRules(aid)}
		if !p.Remove {
			for _, id := range p.Allow {
				hash, err := hex.DecodeString(id)
				if err != nil || len(hash) != 20 && len(hash) != 32 {
					return nil, fmt.Errorf("app %q: the element's rules name an app by its hash, in hex", id)
				}
				cmds = append(cmds, se.StoreRule(se.SEACRule{AID: aid, Hash: hash, APDU: se.AccessAlways}))
			}
		}
		if err := se.IssueRules(f.el, se.TestISDKeys, cmds...); err != nil {
			return nil, err
		}
		return svc.NFCSimSERes{Balance: -1}, nil
	case svc.NFCSEOpen:
		f.n++
		id := fmt.Sprintf("s%d", f.n)
		f.sess[id] = f.el.OpenSession(a.Identity)
		return ui.SESession{Session: id}, nil
	case svc.NFCSEChannel:
		aid, _ := hex.DecodeString(a.AID)
		ch, sel, err := f.sess[a.Session].OpenLogicalChannel(aid)
		if err != nil {
			return nil, seAnswer(err)
		}
		f.n++
		id := fmt.Sprintf("c%d", f.n)
		f.chans[id] = ch
		return ui.SEChannel{Channel: id, Select: hex.EncodeToString(sel)}, nil
	case svc.NFCSETransmit:
		cmd, _ := hex.DecodeString(a.APDU)
		r, err := f.chans[a.Channel].Transmit(cmd)
		if err != nil {
			return nil, seAnswer(err)
		}
		return ui.SETransmitRes{APDU: hex.EncodeToString(r)}, nil
	case svc.NFCSimTap:
		var p svc.NFCTapArgs
		_ = json.Unmarshal(params, &p)
		aid, _ := hex.DecodeString(p.AID)
		r := f.el.Contactless(nfc.Select(aid))
		if r != nil {
			r = f.el.Contactless(nfc.Debit(p.Fare, 7))
		}
		switch {
		case r == nil:
			return svc.NFCTapRes{Note: nfc.ErrLost.Error(), Name: "Counter card"}, nil
		case nfc.SW(r) != 0x9000:
			return svc.NFCTapRes{Note: fmt.Sprintf("% X", r), Name: "Counter card"}, nil
		}
		return svc.NFCTapRes{OK: true, Note: "paid", Name: "Counter card"}, nil
	}
	return map[string]bool{"ok": true}, nil
}

// The applet host steps: the TSM stand-in installs the counter through
// the app's se.* session (the runner relaying), the host's socket linked
// into nfcd's run directory first (a selftest's nfcd has its own, the
// socket unit listens in /run/phone); a gate debits it, the app reads its
// balance and count; the host stopped, the app's channel fails as closed
// and the gate gets no answer; started again, the state is there, and
// the TSM takes the service and its rules out, the issuer its own: the
// element's ARA-M holds none after.
func TestAppletHostSteps(t *testing.T) {
	c := snapCore(t)
	withKey(t, c, "test.still")
	f := startSimElement(t, c)
	aid := transitSEAID
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	r.Run("== applet host\n" +
		"require-applet-host\n" +
		"nfc tsm install test.still " + aid + "\n" +
		"nfc se-apdu test.still " + aid + " 805C000204 000001F49000\n" +
		"nfc reader gate gate " + aid + " 200\n" +
		"nfc tap gate ok Counter card\n" +
		"nfc se-apdu test.still " + aid + " 805E000004 000000019000\n" +
		"nfc applet-host stop\n" +
		"nfc se-apdu test.still " + aid + " 805C000204 closed\n" +
		"nfc tap gate mute Counter card\n" +
		"nfc applet-host start\n" +
		"nfc se-apdu test.still " + aid + " 805C000204 0000012C9000\n" +
		"nfc tsm remove test.still " + aid + "\n")
	if got := caseLine(r.Cases); got != "applet host PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	want, _ := hex.DecodeString(aid)
	rules, err := f.el.Rules()
	if im := f.el.Image(); f.el.Applet(want) != nil || err != nil || len(rules) != 0 || len(im.GP.LoadFiles) != 0 || len(im.GP.Domains) != 1 {
		t.Fatalf("the TSM's remove left %+v, rules %+v (%v)", im, rules, err)
	}
	f.mu.Lock()
	units := strings.Join(f.units, "|")
	f.mu.Unlock()
	if units != "show -p Version|start phone-applet-testhost.socket|stop phone-applet-testhost.socket phone-applet-testhost.service|start phone-applet-testhost.socket" {
		t.Fatalf("systemctl: %s", units)
	}
	if to, err := os.Readlink(f.link); err != nil || to != appletHostSock {
		t.Fatalf("nfcd's run directory has %s → %q (%v), want the socket unit's %s", f.link, to, err, appletHostSock)
	}
}

// The TSM's rules reach an app of the system image whose build recorded
// its developer key (a wallet of the image, as Feiqian in QEMU's): the
// install's rules name its key's hash, its channel to the applet opens,
// and the remove leaves the ARA-M empty.
func TestAppletHostStepsForAnImageApp(t *testing.T) {
	c := snapCore(t)
	pub, _, _ := ed25519.GenerateKey(nil)
	imageKey(t, c.appByID("test.still"), pub)
	f := startSimElement(t, c)
	aid := transitSEAID
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	r.Run("== image app\n" +
		"nfc tsm install test.still " + aid + "\n" +
		"nfc se-apdu test.still " + aid + " 805C000204 000001F49000\n" +
		"nfc tsm remove test.still " + aid + "\n")
	if got := caseLine(r.Cases); got != "image app PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	if rules, err := f.el.Rules(); err != nil || len(rules) != 0 {
		t.Fatalf("the TSM's remove left rules %+v (%v)", rules, err)
	}
}

// The ISD's rule for another app (Feiqian's phone-paysrv writes its
// wallet's at its start) stays through the TSM steps: the install adds
// the app's beside it, the remove takes only the app's out, and the
// ARA-M holds what it held before. Before, the install replaced the
// ISD's rules and the remove deleted them.
func TestTSMStepsKeepTheISDRules(t *testing.T) {
	c := snapCore(t)
	withKey(t, c, "test.still")
	f := startSimElement(t, c)
	other := strings.Repeat("5A", 32)
	hash, _ := hex.DecodeString(other)
	if err := se.IssueRules(f.el, se.TestISDKeys, se.StoreRule(se.SEACRule{AID: se.ISDAID, Hash: hash, APDU: se.AccessAlways})); err != nil {
		t.Fatal(err)
	}
	before, err := f.el.Rules()
	if err != nil {
		t.Fatal(err)
	}
	isd := func() []string {
		t.Helper()
		rules, err := f.el.Rules()
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range rules {
			if bytes.Equal(r.AID, se.ISDAID) {
				ids = append(ids, strings.ToUpper(hex.EncodeToString(r.Hash)))
			}
		}
		slices.Sort(ids)
		return ids
	}
	aid := transitSEAID
	run := func(name, steps string) {
		t.Helper()
		var out strings.Builder
		r := &Runner{C: c, Out: &out}
		r.Run("== " + name + "\n" + steps)
		if got := caseLine(r.Cases); got != name+" PASS" {
			t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
		}
	}
	run("install", "nfc tsm install test.still "+aid+"\nnfc se-apdu test.still "+aid+" 805C000204 000001F49000\n")
	both := []string{other, c.SEIdentity("test.still")}
	slices.Sort(both)
	if got := isd(); !slices.Equal(got, both) {
		t.Fatalf("the ISD's rules after the install: %v, want %v", got, both)
	}
	run("remove", "nfc tsm remove test.still "+aid+"\n")
	if got := isd(); !slices.Equal(got, []string{other}) {
		t.Fatalf("the ISD's rules after the remove: %v, want the other app's alone", got)
	}
	if after, err := f.el.Rules(); err != nil || !bytes.Equal(se.EncodeRules(after), se.EncodeRules(before)) {
		t.Fatalf("the ARA-M after the TSM's steps: %+v (%v), before them %+v", after, err, before)
	}
}

// A mute step whose card answers, a closed one whose channel answers, an
// answer not the one wanted fail; a case that ends with the host stopped
// starts it again; a start with no host answering fails.
func TestAppletHostStepsFail(t *testing.T) {
	c := snapCore(t)
	withKey(t, c, "test.still")
	f := startSimElement(t, c)
	aid := transitSEAID
	run := func(script string) *Runner {
		var out strings.Builder
		r := &Runner{C: c, Out: &out}
		r.Run(script)
		return r
	}
	if r := run("== install\nnfc tsm install test.still " + aid + "\nnfc reader dear gate " + aid + " 100000\n"); caseLine(r.Cases) != "install PASS" {
		t.Fatalf("install: %s", r.Cases[0].Message)
	}
	refused := fmt.Sprintf("% X", nfc.SWInsufficient)
	for _, tc := range []struct{ step, want string }{
		{"nfc tap dear mute", fmt.Sprintf(`dear: %q at the card "Counter card", not a mute card's "the reader went away"`, refused)},
		{"nfc se-apdu test.still " + aid + " 805C000204 closed", `"000001f49000" (<nil>), not "the session or channel is closed"`},
		{"nfc se-apdu test.still " + aid + " 805C000204 000000009000", "000001f49000, not 000000009000"},
		{"nfc tsm move test.still " + aid, "nfc tsm install|remove"},
	} {
		r := run("== bad\n" + tc.step + "\n")
		if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "bad FAIL" || !strings.Contains(m, tc.want) {
			t.Errorf("%s: got %s: %q, want %q", tc.step, got, m, tc.want)
		}
	}
	r := run("== left down\nnfc applet-host stop\nnfc se-apdu test.still " + aid + " 805C000204 000001F49000\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "left down FAIL" || !strings.Contains(m, ui.ErrSEClosed) {
		t.Fatalf("got %s: %s", got, m)
	}
	f.mu.Lock()
	last := f.units[len(f.units)-1]
	f.mu.Unlock()
	if last != "start phone-applet-testhost.socket" || f.down.Load() {
		t.Fatalf("the case's end left the host down: %s", last)
	}
	appletHostSock = filepath.Join(t.TempDir(), "none.sock")
	r = run("== no host\nnfc applet-host start\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "no host FAIL" || !strings.Contains(m, "the test applet host did not answer a SELECT") {
		t.Fatalf("got %s: %s", got, m)
	}
}

func TestAppletHostSkipsWithoutDropIn(t *testing.T) {
	old := appletHostDropIn
	t.Cleanup(func() { appletHostDropIn = old })
	appletHostDropIn = filepath.Join(t.TempDir(), testhost.DropIn)
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run("== applet host\nrequire-applet-host\nnfc applet-host stop\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "applet host SKIP" || !strings.Contains(m, "needs applet-host: no test applet host") {
		t.Fatalf("got %s: %s\n%s", got, m, out.String())
	}
}
