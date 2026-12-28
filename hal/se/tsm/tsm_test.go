package tsm

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/hal/se"
)

// walletHash is the wallet app as the element's rules name it (the
// SHA-256 of its developer key), wallet as the system names it to the
// element (in hex).
var (
	walletHash = bytes.Repeat([]byte{0xC0}, 32)
	wallet     = hex.EncodeToString(walletHash)
)

// commands is how many an install sends: the ISD's session (INITIALIZE
// UPDATE, EXTERNAL AUTHENTICATE, the ARA-M's personalisation and the
// domain's rule, the domain's INSTALL, its personalisation and keys),
// the domain's (INITIALIZE UPDATE, EXTERNAL AUTHENTICATE, INSTALL
// [for load], two LOADs, INSTALL, the purse's personalisation and data),
// the ISD's again (INITIALIZE UPDATE, EXTERNAL AUTHENTICATE, the ARA-M's
// personalisation and the purse's rule); applet is the first after the
// purse is personalised, inits the INITIALIZE UPDATEs.
const (
	commands = 19
	applet   = 15
)

var inits = []int{0, 7, 15}

// relay is the wallet app's side: a session to the element, a channel per
// applet; it keeps every command and answer it passed, and may change
// one byte of the nth command (in its data) or answer (byte badByte),
// counted from 0. The element leaves after the leaveAfter-th command
// (0: never): its session goes, and nothing after reaches it.
type relay struct {
	ss                         *se.UICCSession
	chans                      map[string]*se.UICCChannel
	cmds, answers              [][]byte
	badCmd, badAnswer, badByte int
	leaveAfter                 int
}

func newRelay(s *se.Sim, app string) *relay {
	return &relay{ss: s.OpenSession(app), chans: map[string]*se.UICCChannel{}, badCmd: -1, badAnswer: -1}
}

func (r *relay) Transmit(aid, cmd []byte) ([]byte, error) {
	if r.leaveAfter > 0 && len(r.cmds) == r.leaveAfter {
		r.ss.Close()
		return nil, se.ErrAbsent
	}
	k := hex.EncodeToString(aid)
	c := r.chans[k]
	if c == nil {
		var err error
		if c, _, err = r.ss.OpenLogicalChannel(aid); err != nil {
			return nil, err
		}
		r.chans[k] = c
	}
	cmd = append([]byte(nil), cmd...)
	if len(r.cmds) == r.badCmd {
		cmd[5+(len(cmd)-6)/2] ^= 0x01
	}
	r.cmds = append(r.cmds, cmd)
	a, err := c.Transmit(cmd)
	if err == nil && len(r.answers) == r.badAnswer && r.badByte < len(a)-2 {
		a[r.badByte] ^= 0x01
	}
	r.answers = append(r.answers, a)
	return a, err
}

// issuerRule is the one rule the element has before a job: the issuer's
// wallet reaches its security domain (the rules for what the TSM installs
// the TSM writes).
var issuerRule = se.SEACRule{AID: se.ISDAID, Hash: walletHash, APDU: se.AccessAlways}

func element(t *testing.T) *se.Sim {
	t.Helper()
	s := se.NewSim("eSE1")
	if err := s.InstallISD(se.TestISDKeys, se.Code{se.PurseKind: func() se.Applet { return se.NewPurse(0) }}); err != nil {
		t.Fatal(err)
	}
	if err := se.IssueRules(s, se.TestISDKeys, se.StoreRule(issuerRule)); err != nil {
		t.Fatal(err)
	}
	return s
}

func run(t *testing.T, job string, r *relay) error {
	t.Helper()
	srv := httptest.NewServer(&Server{ISD: se.TestISDKeys, App: walletHash, Service: Transit})
	defer srv.Close()
	return Relay(context.Background(), srv.Client(), srv.URL, job, r)
}

// aramSays is the element's ARA-M's answer to GET DATA [All] and [Next]
// on a channel of the system's own, read.
func aramSays(t *testing.T, s *se.Sim) []se.SEACRule {
	t.Helper()
	ch, _, err := s.OpenChannel(se.ARAM)
	if err != nil {
		t.Fatal(err)
	}
	defer s.CloseChannel(ch)
	var all []byte
	for cmd := se.GetDataAll; ; cmd = se.GetDataNext {
		r, err := s.Transmit(ch, cmd)
		if err != nil {
			t.Fatal(err)
		}
		if nfc.SW(r) != 0x9000 {
			break
		}
		all = append(all, r[:len(r)-2]...)
	}
	rules, err := se.ParseRules(all)
	if err != nil {
		t.Fatalf("the ARA-M's answer % X: %v", all, err)
	}
	return rules
}

func sameRules(a, b []se.SEACRule) bool {
	return bytes.Equal(se.EncodeRules(a), se.EncodeRules(b))
}

func domainKeys(t *testing.T, s *se.Sim, aid []byte) []string {
	t.Helper()
	for _, d := range s.Image().GP.Domains {
		if d.AID == strings.ToUpper(hex.EncodeToString(aid)) {
			return []string{d.ENC, d.MAC, d.DEK}
		}
	}
	return nil
}

// The TSM installs its domain, loads and installs the purse into it and
// personalises it, through an app that relays; the app sees no key and
// no personalisation, then reaches the purse the TSM wrote it a rule
// for in the ARA-M. Removing the domain takes everything in it, and the
// rules.
func TestInstallThroughTheApp(t *testing.T) {
	s := element(t)
	r := newRelay(s, wallet)
	if err := run(t, JobInstall, r); err != nil {
		t.Fatal(err)
	}
	p, ok := s.Applet(Transit.Applet).(*se.Purse)
	if !ok || p.Balance() != 500 {
		t.Fatalf("the purse: %v", s.Applet(Transit.Applet))
	}
	keys := domainKeys(t, s, Transit.SSD)
	if len(keys) != 3 || keys[0] == "" || keys[0] == strings.ToUpper(hex.EncodeToString(se.TestISDKeys.ENC)) {
		t.Fatalf("the service provider's domain's keys: %v", keys)
	}
	if len(r.cmds) != commands {
		t.Fatalf("%d commands relayed", len(r.cmds))
	}
	want := []se.SEACRule{issuerRule, {AID: Transit.SSD, Hash: walletHash, APDU: se.AccessAlways},
		{AID: Transit.Applet, Hash: walletHash, APDU: se.AccessAlways}}
	if got := aramSays(t, s); !sameRules(got, want) {
		t.Fatalf("the ARA-M after the install: %+v, want %+v", got, want)
	}
	var secrets [][]byte
	for _, k := range keys {
		b, _ := hex.DecodeString(k)
		secrets = append(secrets, b, b[:8], b[8:])
	}
	secrets = append(secrets, Transit.Data, Transit.Applet, []byte(Transit.Kind))
	for i, c := range append(r.cmds, r.answers...) {
		for _, x := range secrets {
			if bytes.Contains(c, x) {
				t.Errorf("relayed % X holds % X", c, x)
			}
		}
		if i < len(r.cmds) && i > 0 && c[0]&0x04 == 0 && c[1] != 0x50 {
			t.Errorf("command %d without secure messaging: % X", i, c)
		}
	}

	ch, _, err := s.OpenSession(wallet).OpenLogicalChannel(Transit.Applet)
	if err != nil {
		t.Fatal(err)
	}
	if a, _ := ch.Transmit(nfc.GetBalance); !bytes.Equal(a, []byte{0, 0, 0x01, 0xF4, 0x90, 0x00}) {
		t.Fatalf("the wallet's balance: % X", a)
	}

	if err := run(t, JobRemove, newRelay(s, wallet)); err != nil {
		t.Fatal(err)
	}
	if s.Applet(Transit.Applet) != nil || s.Applet(Transit.SSD) != nil {
		t.Fatal("the domain's purse or the domain stayed")
	}
	if g := s.Image().GP; len(g.Domains) != 1 || len(g.LoadFiles) != 0 || len(g.Apps) != 0 {
		t.Fatalf("the registry after removal: %+v", g)
	}
	if _, err := ch.Transmit(nfc.GetBalance); !errors.Is(err, se.ErrClosed) {
		t.Fatalf("the wallet's channel to the removed purse: %v", err)
	}
	if got := aramSays(t, s); !sameRules(got, []se.SEACRule{issuerRule}) {
		t.Fatalf("the ARA-M after the removal: %+v, want the issuer's rule alone", got)
	}
}

// The rules the TSM writes are for its app alone: another app, which a
// rule lets reach every applet but those the issuer named for other apps,
// reaches neither the domain nor the purse, nor does an app of the
// system image; the ARA-M's refresh tag moved with each job. A TSM that
// knows no app to name writes nothing, and installs nothing.
func TestRulesTheTSMWrites(t *testing.T) {
	s := element(t)
	game := strings.Repeat("22", 32)
	if err := se.IssueRules(s, se.TestISDKeys, se.StoreRule(se.SEACRule{Hash: bytes.Repeat([]byte{0x22}, 32), APDU: se.AccessAlways})); err != nil {
		t.Fatal(err)
	}
	tag := func() []byte {
		ch, _, err := s.OpenChannel(se.ARAM)
		if err != nil {
			t.Fatal(err)
		}
		defer s.CloseChannel(ch)
		r, _ := s.Transmit(ch, se.GetDataRefresh)
		return r
	}
	before := tag()
	if err := run(t, JobInstall, newRelay(s, wallet)); err != nil {
		t.Fatal(err)
	}
	installed := tag()
	if bytes.Equal(before, installed) {
		t.Fatal("the refresh tag stayed through an install")
	}
	for _, app := range []string{game, "image:com.example.game"} {
		for _, aid := range [][]byte{Transit.SSD, Transit.Applet} {
			if _, _, err := s.OpenSession(app).OpenLogicalChannel(aid); !errors.Is(err, se.ErrDenied) {
				t.Errorf("%s to %X: %v", app, aid, err)
			}
		}
	}
	if err := run(t, JobRemove, newRelay(s, wallet)); err != nil {
		t.Fatal(err)
	}
	if got := aramSays(t, s); len(got) != 2 || bytes.Equal(tag(), installed) {
		t.Fatalf("the ARA-M after the removal: %+v", got)
	}

	srv := httptest.NewServer(&Server{ISD: se.TestISDKeys, Service: Transit})
	defer srv.Close()
	r := newRelay(s, wallet)
	if err := Relay(context.Background(), srv.Client(), srv.URL, JobInstall, r); err == nil || len(r.cmds) != 0 {
		t.Fatalf("a TSM without its app: %v, %d commands", err, len(r.cmds))
	}
}

// A relay changing one byte of any command, or any byte of an answer
// that has data (the answers to INITIALIZE UPDATE, every byte of them;
// the others' first), fails the job; a changed command never gets the
// purse installed and personalised, or once it is, never its rule
// written.
func TestRelayChangesOneByte(t *testing.T) {
	for i := range commands {
		s := element(t)
		r := newRelay(s, wallet)
		r.badCmd = i
		err := run(t, JobInstall, r)
		if err == nil {
			t.Errorf("command %d changed: the job went through", i)
		}
		if p, ok := s.Applet(Transit.Applet).(*se.Purse); ok && p.Balance() == 500 && i < applet {
			t.Errorf("command %d changed: the purse is there, personalised", i)
		}
		if _, _, err := s.OpenSession(wallet).OpenLogicalChannel(Transit.Applet); !errors.Is(err, se.ErrDenied) {
			t.Errorf("command %d changed: the wallet's channel to the purse: %v", i, err)
		}
	}
	for i := range commands {
		for b := range 32 {
			if b > 0 && !slices.Contains(inits, i) {
				break
			}
			s := element(t)
			r := newRelay(s, wallet)
			r.badAnswer, r.badByte = i, b
			err := run(t, JobInstall, r)
			if i < len(r.answers) && len(r.answers[i]) > 2 && err == nil {
				t.Errorf("answer %d, byte %d changed (% X): the job went through", i, b, r.answers[i])
			}
		}
	}
}

// The element leaving after any command of an install keeps nothing its
// app cannot reach: where the domain stayed, the app's channel to it
// opens, so the app has it removed (as a wallet takes out what an
// unfinished install left), and the next install goes through with the
// rules of a whole one.
func TestTheElementLeftPartWay(t *testing.T) {
	want := []se.SEACRule{issuerRule, {AID: Transit.SSD, Hash: walletHash, APDU: se.AccessAlways},
		{AID: Transit.Applet, Hash: walletHash, APDU: se.AccessAlways}}
	for n := 1; n < commands; n++ {
		s := element(t)
		r := newRelay(s, wallet)
		r.leaveAfter = n
		if err := run(t, JobInstall, r); !errors.Is(err, se.ErrAbsent) {
			t.Fatalf("the element left after command %d: %v", n, err)
		}
		last := r.cmds[n-1][:4]
		probe := s.OpenSession(wallet)
		_, _, err := probe.OpenLogicalChannel(Transit.SSD)
		probe.Close()
		switch {
		case s.Applet(Transit.SSD) == nil:
			if !errors.Is(err, se.ErrNoApplet) && !errors.Is(err, se.ErrDenied) {
				t.Errorf("the element left after command %d (% X), no domain: the app's channel to it: %v", n, last, err)
				continue
			}
		case err != nil:
			t.Errorf("the element left after command %d (% X), the domain kept: the app's channel to it: %v", n, last, err)
			continue
		default:
			if err := run(t, JobRemove, newRelay(s, wallet)); err != nil {
				t.Errorf("the element left after command %d (% X): removing what it kept: %v", n, last, err)
				continue
			}
		}
		if err := run(t, JobInstall, newRelay(s, wallet)); err != nil {
			t.Errorf("the element left after command %d (% X): the next install: %v", n, last, err)
			continue
		}
		if p, ok := s.Applet(Transit.Applet).(*se.Purse); !ok || p.Balance() != 500 {
			t.Errorf("the element left after command %d (% X): the purse after the next install: %v", n, last, s.Applet(Transit.Applet))
		}
		if got := aramSays(t, s); !sameRules(got, want) {
			t.Errorf("the element left after command %d (% X): the ARA-M after the next install: %+v, want %+v", n, last, got, want)
		}
	}
}

// An app the element's rules do not name reaches no security domain.
func TestNoRuleNoISD(t *testing.T) {
	s := element(t)
	r := newRelay(s, strings.Repeat("22", 32))
	if err := run(t, JobInstall, r); !errors.Is(err, se.ErrDenied) {
		t.Fatalf("an app without a rule: %v", err)
	}
	if len(r.cmds) != 0 || s.Applet(Transit.SSD) != nil {
		t.Fatalf("it got %d commands through", len(r.cmds))
	}
}
