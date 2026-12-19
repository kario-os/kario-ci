package tsm

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/hal/se"
)

const wallet = "com.kario.wallet"

// relay is the wallet app's side: a session to the element, a channel per
// applet; it keeps every command and answer it passed, and may change
// one byte of the nth command (in its data) or answer (byte badByte),
// counted from 0.
type relay struct {
	ss                         *se.Session
	chans                      map[string]*se.Channel
	cmds, answers              [][]byte
	badCmd, badAnswer, badByte int
}

func newRelay(s *se.Sim, app string) *relay {
	return &relay{ss: s.OpenSession(app), chans: map[string]*se.Channel{}, badCmd: -1, badAnswer: -1}
}

func (r *relay) Transmit(aid, cmd []byte) ([]byte, error) {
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

func element(t *testing.T) *se.Sim {
	t.Helper()
	s := se.NewSim("eSE1")
	if err := s.InstallISD(se.TestISDKeys, se.Code{se.PurseKind: func() se.Applet { return se.NewPurse(0) }}); err != nil {
		t.Fatal(err)
	}
	s.SetRules([]se.Rule{
		{AID: se.ISDAID, App: wallet, Allow: true},
		{AID: Transit.SSD, App: wallet, Allow: true},
		{AID: Transit.Applet, App: wallet, Allow: true},
	})
	return s
}

func run(t *testing.T, job string, r *relay) error {
	t.Helper()
	srv := httptest.NewServer(&Server{ISD: se.TestISDKeys, Service: Transit})
	defer srv.Close()
	return Relay(context.Background(), srv.Client(), srv.URL, job, r)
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
// no personalisation, then reaches the purse it was given a rule for.
// Removing the domain takes everything in it.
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
	if len(r.cmds) != 13 {
		t.Fatalf("%d commands relayed", len(r.cmds))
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
}

// A relay changing one byte of any command, or any byte of an answer
// that has data (the answers to INITIALIZE UPDATE, every byte of them;
// the others' first), fails the job; a changed command never gets the
// purse installed and personalised.
func TestRelayChangesOneByte(t *testing.T) {
	for i := range 13 {
		s := element(t)
		r := newRelay(s, wallet)
		r.badCmd = i
		err := run(t, JobInstall, r)
		if err == nil {
			t.Errorf("command %d changed: the job went through", i)
		}
		if p, ok := s.Applet(Transit.Applet).(*se.Purse); ok && p.Balance() == 500 {
			t.Errorf("command %d changed: the purse is there, personalised", i)
		}
	}
	for i := range 13 {
		for b := range 32 {
			if b > 0 && i != 0 && i != 5 {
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

// An app the element's rules do not name reaches no security domain.
func TestNoRuleNoISD(t *testing.T) {
	s := element(t)
	r := newRelay(s, "com.example.game")
	if err := run(t, JobInstall, r); !errors.Is(err, se.ErrDenied) {
		t.Fatalf("an app without a rule: %v", err)
	}
	if len(r.cmds) != 0 || s.Applet(Transit.SSD) != nil {
		t.Fatalf("it got %d commands through", len(r.cmds))
	}
}
