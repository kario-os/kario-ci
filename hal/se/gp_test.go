package se

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/kario-os/kario/hal/nfc"
)

var (
	ssdAID  = []byte{0xF0, 0x53, 0x53, 0x44, 0x01}
	fileAID = []byte{0xF0, 0x50, 0x4B, 0x47, 0x01}
	appAID  = []byte{0xF0, 0x41, 0x50, 0x50, 0x01}
)

func gpElement(t *testing.T) *Sim {
	t.Helper()
	s := NewSim("eSE1")
	if err := s.InstallISD(TestISDKeys, Code{PurseKind: func() Applet { return NewPurse(0) }}); err != nil {
		t.Fatal(err)
	}
	setRules(t, s, rule(nil, wallet, AccessAlways))
	return s
}

func lvTest(fields ...[]byte) []byte {
	var out []byte
	for _, f := range fields {
		out = append(append(out, byte(len(f))), f...)
	}
	return out
}

func cmd(ins, p1, p2 byte, data []byte) []byte {
	return append(append([]byte{0x80, ins, p1, p2, byte(len(data))}, data...), 0x00)
}

// scp is a host's session with a domain through an app's channel.
type scp struct {
	t *testing.T
	h *Host
	c *UICCChannel
}

func openSCP(t *testing.T, s *Sim, aid []byte, k Keys, level byte) *scp {
	t.Helper()
	c, _, err := s.OpenSession(wallet).OpenLogicalChannel(aid)
	if err != nil {
		t.Fatal(err)
	}
	return openOn(t, c, aid, k, level)
}

func openOn(t *testing.T, c *UICCChannel, aid []byte, k Keys, level byte) *scp {
	t.Helper()
	h, init, _ := NewHost(k, []byte{1, 2, 3, 4, 5, 6, 7, 8})
	r, _ := c.Transmit(init)
	ext, err := h.Authenticate(r, aid, level)
	if err != nil {
		t.Fatalf("INITIALIZE UPDATE: % X, %v", r, err)
	}
	if r, _ := c.Transmit(ext); !bytes.Equal(r, nfc.SWOK) {
		t.Fatalf("EXTERNAL AUTHENTICATE: % X", r)
	}
	return &scp{t: t, h: h, c: c}
}

// send is cmd through the session; it returns the answer's status word.
func (p *scp) send(cmd []byte) uint16 {
	p.t.Helper()
	w, err := p.h.Wrap(cmd)
	if err != nil {
		p.t.Fatal(err)
	}
	r, _ := p.c.Transmit(w)
	out, err := p.h.Unwrap(r)
	if err != nil {
		p.t.Fatalf("% X: %v", r, err)
	}
	return nfc.SW(out)
}

func (p *scp) must(cmd []byte) {
	p.t.Helper()
	if sw := p.send(cmd); sw != 0x9000 {
		p.t.Fatalf("% X: %04X", cmd, sw)
	}
}

var ssdKeys = Keys{Version: 0x30, ENC: bytes.Repeat([]byte{0x11}, 16), MAC: bytes.Repeat([]byte{0x22}, 16), DEK: bytes.Repeat([]byte{0x33}, 16)}

// installSSD has the ISD install a supplementary domain with privileges
// priv and give it ssdKeys.
func installSSD(t *testing.T, s *Sim, priv byte) {
	t.Helper()
	isd := openSCP(t, s, ISDAID, TestISDKeys, LevelCMAC|LevelCDEC|LevelRMAC)
	isd.must(cmd(0xE6, 0x0C, 0x00, lvTest(SDPackageAID, SDModuleAID, ssdAID, []byte{PrivSecurityDomain, priv, 0}, []byte{0xC9, 0x00}, nil)))
	isd.must(cmd(0xE6, 0x20, 0x00, lvTest(nil, nil, ssdAID, nil, nil, nil)))
	isd.must(cmd(0xE2, 0x80, 0x00, KeySetData(ssdKeys, TestISDKeys.DEK)))
}

func loadPurse(p *scp) {
	p.must(cmd(0xE6, 0x02, 0x00, lvTest(fileAID, nil, nil, nil, nil)))
	p.must(cmd(0xE8, 0x80, 0x00, LoadFileData(PurseKind)))
	p.must(cmd(0xE6, 0x0C, 0x00, lvTest(fileAID, appAID, appAID, []byte{0}, []byte{0xC9, 0x00}, nil)))
}

func TestDomainSessions(t *testing.T) {
	s := gpElement(t)
	c, _, _ := s.OpenSession(wallet).OpenLogicalChannel(ISDAID)
	install := cmd(0xE6, 0x0C, 0x00, lvTest(SDPackageAID, SDModuleAID, ssdAID, []byte{PrivSecurityDomain}, nil, nil))
	if r, _ := c.Transmit(install); !bytes.Equal(r, SWSecurity) {
		t.Fatalf("INSTALL with no session: % X", r)
	}
	if r := s.Contactless(nfc.Select(ISDAID)); !bytes.Equal(r, nfc.SWConditions) {
		t.Fatalf("a reader selecting the ISD: % X", r)
	}
	h, init, _ := NewHost(Keys{Version: 0x30, ENC: ssdKeys.ENC, MAC: ssdKeys.MAC, DEK: ssdKeys.DEK}, make([]byte, 8))
	r, _ := c.Transmit(init)
	if _, err := h.Authenticate(r, ISDAID, LevelCMAC); err == nil {
		t.Fatal("a host with other keys authenticated the card")
	}

	// A command whose MAC fails ends the session: the next, MACed right,
	// is refused too.
	p := openOn(t, c, ISDAID, TestISDKeys, LevelCMAC|LevelCDEC)
	w, _ := p.h.Wrap(install)
	w[len(w)-2] ^= 0x01
	if r, _ := c.Transmit(w); !bytes.Equal(r, SWSecurity) {
		t.Fatalf("a wrong C-MAC: % X", r)
	}
	w, _ = p.h.Wrap(install)
	if r, _ := c.Transmit(w); !bytes.Equal(r, SWSecurity) {
		t.Fatalf("after a wrong C-MAC: % X", r)
	}

	// A session on a channel of the further form (4 to 19): the secure
	// messaging bit moves with it.
	for range 4 {
		s.OpenSession(wallet).OpenLogicalChannel(ISDAID)
	}
	c5, _, _ := s.OpenSession(wallet).OpenLogicalChannel(ISDAID)
	if number(c5) < 4 {
		t.Fatalf("channel %d", number(c5))
	}
	openOn(t, c5, ISDAID, TestISDKeys, LevelCMAC|LevelCDEC|LevelRMAC|LevelRENC).must(install)
	if s.Applet(ssdAID) == nil {
		t.Fatal("the domain was not installed")
	}
}

func TestDomainRules(t *testing.T) {
	s := gpElement(t)
	installSSD(t, s, 0)
	sd := openSCP(t, s, ssdAID, ssdKeys, LevelCMAC|LevelCDEC|LevelRMAC)
	if sw := sd.send(cmd(0xE6, 0x02, 0x00, lvTest(fileAID, nil, nil, nil, nil))); sw != 0x6985 {
		t.Fatalf("a domain without Authorized Management loading: %04X", sw)
	}
	isd := openSCP(t, s, ISDAID, TestISDKeys, LevelCMAC|LevelCDEC|LevelRMAC)
	isd.must(cmd(0xE4, 0x00, 0x80, append([]byte{0x4F, byte(len(ssdAID))}, ssdAID...)))

	installSSD(t, s, PrivAuthorizedManage)
	sd = openSCP(t, s, ssdAID, ssdKeys, LevelCMAC|LevelCDEC|LevelRMAC)
	if sw := sd.send(cmd(0xE6, 0x0C, 0x00, lvTest(SDPackageAID, SDModuleAID, []byte{0xF0, 1, 2, 3, 4}, []byte{PrivSecurityDomain}, nil, nil))); sw != 0x6A80 {
		t.Fatalf("a supplementary domain installing a domain: %04X", sw)
	}
	if sw := sd.send(cmd(0xE6, 0x02, 0x00, lvTest(ISDAID, nil, nil, nil, nil))); sw != 0x6A80 {
		t.Fatalf("a load file named as the ISD: %04X", sw)
	}
	sd.must(cmd(0xE6, 0x02, 0x00, lvTest(fileAID, nil, nil, nil, nil)))
	if sw := sd.send(cmd(0xE8, 0x80, 0x00, LoadFileData("bank card"))); sw != 0x6A80 {
		t.Fatalf("a load file of code the element has not: %04X", sw)
	}
	loadPurse(sd)
	sd.must(cmd(0xE6, 0x20, 0x00, lvTest(nil, nil, appAID, nil, nil, nil)))
	sd.must(cmd(0xE2, 0x80, 0x00, PurseData(1234)))
	if sw := sd.send(cmd(0xE6, 0x20, 0x00, lvTest(nil, nil, appAID, nil, nil, nil))); sw != 0x6985 {
		t.Fatalf("personalising a personalised purse again: %04X", sw)
	}
	if p := s.Applet(appAID).(*Purse); p.Balance() != 1234 {
		t.Fatalf("the purse: %d", p.Balance())
	}

	del := func(aid []byte, p2 byte) []byte {
		return cmd(0xE4, 0x00, p2, append([]byte{0x4F, byte(len(aid))}, aid...))
	}
	for _, c := range []struct {
		p    *scp
		cmd  []byte
		want uint16
		what string
	}{
		{isd, del(appAID, 0x00), 0x6A88, "the ISD deleting the domain's applet"},
		{sd, del(ISDAID, 0x00), 0x6A88, "the domain deleting the ISD"},
		{isd, del(ISDAID, 0x80), 0x6985, "the ISD deleting itself"},
		{sd, del(fileAID, 0x00), 0x6985, "a load file with an applet, without related objects"},
		{isd, del(ssdAID, 0x00), 0x6985, "a domain with content, without related objects"},
	} {
		if sw := c.p.send(c.cmd); sw != c.want {
			t.Errorf("%s: %04X, want %04X", c.what, sw, c.want)
		}
	}
	sd.must(del(appAID, 0x00))
	sd.must(del(fileAID, 0x00))
	if s.Applet(appAID) != nil || len(s.Image().GP.LoadFiles) != 0 {
		t.Fatal("the applet or its load file stayed")
	}

	// An applet deleted between INSTALL [for personalization] and STORE
	// DATA takes no personalisation.
	loadPurse(sd)
	sd.must(cmd(0xE6, 0x20, 0x00, lvTest(nil, nil, appAID, nil, nil, nil)))
	sd.must(del(appAID, 0x00))
	if sw := sd.send(cmd(0xE2, 0x80, 0x00, PurseData(1))); sw != 0x6985 {
		t.Fatalf("STORE DATA to a deleted applet: %04X", sw)
	}
}

// The registry, the domains' keys and counters and the personalised
// purse come back from the element's image: a session with the domain
// opens after it, its challenge counted on.
func TestDomainImage(t *testing.T) {
	s := gpElement(t)
	installSSD(t, s, PrivAuthorizedManage)
	sd := openSCP(t, s, ssdAID, ssdKeys, LevelCMAC|LevelCDEC|LevelRMAC)
	loadPurse(sd)
	sd.must(cmd(0xE6, 0x20, 0x00, lvTest(nil, nil, appAID, nil, nil, nil)))
	sd.must(cmd(0xE2, 0x80, 0x00, PurseData(700)))
	raw, err := json.Marshal(s.Image())
	if err != nil {
		t.Fatal(err)
	}
	var im Image
	if err := json.Unmarshal(raw, &im); err != nil {
		t.Fatal(err)
	}
	again := gpElement(t)
	if err := again.Restore(im, map[string]func(json.RawMessage) (Applet, error){PurseKind: LoadPurse}); err != nil {
		t.Fatal(err)
	}
	if p, ok := again.Applet(appAID).(*Purse); !ok || p.Balance() != 700 {
		t.Fatalf("the purse after a restore: %v", again.Applet(appAID))
	}
	if g := again.Image().GP; len(g.Domains) != 2 || g.Domains[0].Seq != 2 || g.Domains[1].Seq != 1 || len(g.LoadFiles) != 1 || len(g.Apps) != 1 || g.Apps[0].State != lcPersonalized {
		t.Fatalf("the registry after a restore: %+v", g)
	}
	sd = openSCP(t, again, ssdAID, ssdKeys, LevelCMAC|LevelCDEC|LevelRMAC)
	if sw := sd.send(cmd(0xE6, 0x20, 0x00, lvTest(nil, nil, appAID, nil, nil, nil))); sw != 0x6985 {
		t.Fatalf("the restored purse personalised again: %04X", sw)
	}
	if g := again.Image().GP; g.Domains[1].Seq != 2 {
		t.Fatalf("the counter: %d", g.Domains[1].Seq)
	}

	// An image whose purse does not restore keeps no registry entry for it.
	im.Applets = nil
	third := gpElement(t)
	third.Restore(im, nil)
	if g := third.Image().GP; len(g.Apps) != 0 || len(g.Domains) != 2 {
		t.Fatalf("the registry without the purse: %+v", g)
	}
	if err := NewSim("eSE1").Restore(im, nil); err == nil {
		t.Fatal("security domains restored into an element without an ISD")
	}
}
