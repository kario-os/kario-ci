package se

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kario-os/kario/hal/nfc"
)

// The AIDs a SIM's PKCS#15 application may have: PKCS#15's (SEAC v1.1
// §7.1.3), and the one Android's enforcer selects next.
var (
	pkcs15App = []byte{0xA0, 0x00, 0x00, 0x00, 0x63, 0x50, 0x4B, 0x43, 0x53, 0x2D, 0x31, 0x35}
	gpacApp   = []byte{0xA0, 0x00, 0x00, 0x00, 0x18, 0x47, 0x50, 0x41, 0x43, 0x2D, 0x31, 0x35}
	arfOID    = []byte{0x2A, 0x86, 0x48, 0x86, 0xFC, 0x6B, 0x81, 0x48, 0x01, 0x01}
	ticketAID = []byte("\xF0KARIOTICKET")
)

// arfCard is a fakeCard with a PKCS#15 application (AID app, none when
// nil) whose files are by their path from it, in hex, answering SELECT by
// file ID (P2 '04': the file's FCP) and READ BINARY as a SIM does; t0, as
// a card over T=0: a SELECT answers '61xx' for a GET RESPONSE, a READ
// BINARY of more than 128 bytes '6C80'. With mf (the path of a DF from
// the MF, in hex) the application is that DF too, on a channel opened
// with no AID (mfOpens counts them); without, such a channel is refused
// as the fakeCard refuses it.
type arfCard struct {
	*fakeCard
	app      []byte
	mf       string
	fmu      sync.Mutex
	files    map[string][]byte
	dirs     map[string]bool
	t0       bool
	apps     map[string]*arfChannel
	seq      int
	commands int
	mfOpens  int
}

// arfChannel is where a channel to the application is: its DF and EF, by
// their paths from the application, or from the MF on a channel opened
// with no AID (mf).
type arfChannel struct {
	dir, ef string
	fcp     []byte
	mf      bool
}

// newARFCard has no ARA-M, the purse and a second purse as ticketAID.
func newARFCard(app []byte, files map[string][]byte) *arfCard {
	c := &arfCard{fakeCard: newFakeCard(allRules()), app: app, files: files, dirs: map[string]bool{}, apps: map[string]*arfChannel{}}
	c.aram = false
	c.applets[key(ticketAID)] = NewPurse(100)
	return c
}

func (c *arfCard) OpenChannel(aid []byte) (string, []byte, error) {
	c.fmu.Lock()
	mf := aid == nil && c.mf != ""
	app := c.app != nil && bytes.Equal(aid, c.app)
	c.fmu.Unlock()
	if !mf && !app {
		return c.fakeCard.OpenChannel(aid)
	}
	c.fakeCard.mu.Lock()
	gone := c.gone
	c.fakeCard.mu.Unlock()
	if gone {
		return "", nil, ErrAbsent
	}
	c.fmu.Lock()
	defer c.fmu.Unlock()
	c.seq++
	ch := fmt.Sprintf("p%d", c.seq)
	c.apps[ch] = &arfChannel{mf: mf}
	if mf {
		c.apps[ch].dir = "3F00"
		c.mfOpens++
	}
	return ch, []byte{0x90, 0x00}, nil
}

// node is what the path p (hex) names on the channel s: a file (its key
// in files) or a DF; on a channel opened with no AID p is from the MF,
// whose DFs down to the application's are there.
func (c *arfCard) node(s *arfChannel, p string) (ef string, df bool) {
	if s.mf {
		switch {
		case strings.HasPrefix(p, "3F00") && strings.HasPrefix(c.mf, p) && len(p)%4 == 0:
			return "", true
		case !strings.HasPrefix(p, c.mf):
			return "", false
		}
		p = p[len(c.mf):]
	}
	if _, ok := c.files[p]; ok {
		return p, false
	}
	return "", c.dirs[p]
}

func (c *arfCard) Transmit(ch string, cmd []byte) ([]byte, error) {
	c.fmu.Lock()
	s := c.apps[ch]
	if s == nil {
		c.fmu.Unlock()
		return c.fakeCard.Transmit(ch, cmd)
	}
	defer c.fmu.Unlock()
	c.commands++
	return c.answer(s, cmd), nil
}

func (c *arfCard) answer(s *arfChannel, cmd []byte) []byte {
	switch {
	case len(cmd) >= 7 && bytes.Equal(cmd[:5], []byte{0x00, 0xA4, 0x00, 0x04, 0x02}):
		fid := fmt.Sprintf("%X", cmd[5:7])
		for _, p := range []string{s.dir + fid, fid} {
			var fcp []byte
			if ef, df := c.node(s, p); ef != "" {
				s.ef = ef
				b := c.files[ef]
				fcp = der([]byte{0x62}, der([]byte{0x82}, []byte{0x41, 0x21}), der([]byte{0x83}, cmd[5:7]), der([]byte{0x80}, []byte{byte(len(b) >> 8), byte(len(b))}))
			} else if df {
				s.dir, s.ef = p, ""
				fcp = der([]byte{0x62}, der([]byte{0x82}, []byte{0x78, 0x21}), der([]byte{0x83}, cmd[5:7]))
			} else {
				continue
			}
			if c.t0 {
				s.fcp = fcp
				return []byte{0x61, byte(len(fcp))}
			}
			return append(fcp, 0x90, 0x00)
		}
		return []byte{0x6A, 0x82}
	case c.t0 && s.fcp != nil && bytes.Equal(cmd, []byte{0x00, 0xC0, 0x00, 0x00, byte(len(s.fcp))}):
		r := append(bytes.Clone(s.fcp), 0x90, 0x00)
		s.fcp = nil
		return r
	case len(cmd) == 5 && cmd[0] == 0x00 && cmd[1] == 0xB0:
		b, ok := c.files[s.ef]
		off, le := int(cmd[2])<<8|int(cmd[3]), int(cmd[4])
		switch {
		case !ok:
			return []byte{0x69, 0x86}
		case c.t0 && le > 128:
			return []byte{0x6C, 0x80}
		case off >= len(b):
			return []byte{0x6B, 0x00}
		}
		return append(bytes.Clone(b[off:min(off+le, len(b))]), 0x90, 0x00)
	}
	return []byte{0x6D, 0x00}
}

func (c *arfCard) CloseChannel(ch string) {
	c.fmu.Lock()
	_, ok := c.apps[ch]
	delete(c.apps, ch)
	c.fmu.Unlock()
	if !ok {
		c.fakeCard.CloseChannel(ch)
	}
}

func (c *arfCard) set(path string, b []byte) {
	c.fmu.Lock()
	defer c.fmu.Unlock()
	c.files[path] = b
}

// sentToApp is how many commands the PKCS#15 application had.
func (c *arfCard) sentToApp() int {
	c.fmu.Lock()
	defer c.fmu.Unlock()
	return c.commands
}

// opensToMF is how many channels were opened with no AID.
func (c *arfCard) opensToMF() int {
	c.fmu.Lock()
	defer c.fmu.Unlock()
	return c.mfOpens
}

func (c *arfCard) appChannels() int {
	c.fmu.Lock()
	defer c.fmu.Unlock()
	return len(c.apps)
}

// arfPath is the PKCS#15 Path of the file IDs p, in hex.
func arfPath(p string) []byte {
	b, _ := hex.DecodeString(p)
	return der([]byte{0x30}, der([]byte{0x04}, b))
}

// arfFiles is an ARF laid out as SEAC v1.1 Annex C's: the ODF (5031)
// names the DODF 5207, whose GlobalPlatform oidDO names the main file
// 4200 (arfMain), which names the rules file 4300 holding rules;
// conditions are the conditions files, by path.
func arfFiles(tag byte, rules [][]byte, conditions map[string][]byte) map[string][]byte {
	files := map[string][]byte{
		"5031": append(der([]byte{0xA7}, arfPath("5207")), 0xFF, 0xFF, 0xFF),
		"5207": der([]byte{0xA1}, der([]byte{0x30}), der([]byte{0x30}, der([]byte{0x0C}, []byte("GP SE Acc Ctl"))),
			der([]byte{0xA1}, der([]byte{0x30}, der([]byte{0x06}, arfOID), arfPath("4200")))),
		"4200": arfMain(tag),
		"4300": bytes.Join(rules, nil),
	}
	maps.Copy(files, conditions)
	return files
}

// arfMain is the main file whose refresh tag ends with tag.
func arfMain(tag byte) []byte {
	return der([]byte{0x30}, der([]byte{0x04}, []byte{1, 2, 3, 4, 5, 6, 7, tag}), arfPath("4300"))
}

// acRule is a Rule of the rules file for the applet aid (nil: the
// others), its conditions in the file at path.
func acRule(aid []byte, path string) []byte {
	target := der([]byte{0x82})
	if aid != nil {
		target = der([]byte{0xA0}, der([]byte{0x04}, aid))
	}
	return der([]byte{0x30}, target, arfPath(path))
}

// acCond is a Condition for the app hash (nil: every app) whose
// AccessRules hold access (no AccessRules when there is none).
func acCond(hash []byte, access ...[]byte) []byte {
	var v [][]byte
	if hash != nil {
		v = append(v, der([]byte{0x04}, hash))
	}
	if access != nil {
		v = append(v, der([]byte{0xA0}, access...))
	}
	return der([]byte{0x30}, v...)
}

// acAPDU is an APDUAccessRule's apduPermission, acNFC an NFCAccessRule.
func acAPDU(permission []byte) []byte { return der([]byte{0xA0}, der([]byte{0x80}, permission)) }
func acNFC(permission []byte) []byte  { return der([]byte{0xA1}, der([]byte{0x80}, permission)) }

// arfReach opens a channel to aid in the session ss, closed again.
func arfReach(ss *UICCSession, aid []byte) error {
	c, _, err := ss.OpenLogicalChannel(aid)
	if err == nil {
		c.Close()
	}
	return err
}

// A SIM with no ARA-M gives the rules of its PKCS#15 access rule files
// (SEAC v1.1 §7), whichever of the two AIDs its application has, over
// T=0 too, read through a channel of their own closed after: here the
// purse is the wallet's (and eight other apps', a file longer than one
// READ BINARY), refused to other apps, the wallet hears of its
// transactions and they do not, and every other applet is every app's.
func TestUICCReadsTheARF(t *testing.T) {
	wallet, other, image := hex.EncodeToString(walletHash), hex.EncodeToString(otherHash), "image:com.example.wallet"
	purse := acCond(walletHash)
	for i := range 8 {
		purse = append(purse, acCond(bytes.Repeat([]byte{0x40 + byte(i)}, 32))...)
	}
	for _, tc := range []struct {
		name string
		app  []byte
		t0   bool
	}{{"PKCS#15", pkcs15App, false}, {"GPAC-15", gpacApp, false}, {"T=0", pkcs15App, true}} {
		t.Run(tc.name, func(t *testing.T) {
			card := newARFCard(tc.app, arfFiles(1, [][]byte{acRule(simPurseAID, "4310"), acRule(nil, "4311")},
				map[string][]byte{"4310": purse, "4311": acCond(nil)}))
			card.t0 = tc.t0
			u := NewUICC("SIM1", card)
			c, _, err := u.OpenSession(wallet).OpenLogicalChannel(simPurseAID)
			if err != nil {
				t.Fatalf("the wallet's channel to the purse: %v", err)
			}
			if r, err := c.Transmit(nfc.GetBalance); err != nil || nfc.SW(r) != 0x9000 {
				t.Fatalf("balance %X %v", r, err)
			}
			for _, app := range []string{other, image} {
				if _, _, err := u.OpenSession(app).OpenLogicalChannel(simPurseAID); !errors.Is(err, ErrDenied) {
					t.Fatalf("%s's channel to the purse: %v", app, err)
				}
			}
			for _, app := range []string{wallet, other, image} {
				if err := arfReach(u.OpenSession(app), ticketAID); err != nil {
					t.Fatalf("%s's channel to another applet: %v", app, err)
				}
			}
			for app, want := range map[string]bool{wallet: true, other: false, image: false} {
				if got, err := u.EventsAllowed(app, simPurseAID); err != nil || got != want {
					t.Fatalf("%s hears of the purse's transactions: %v, %v", app, got, err)
				}
			}
			if card.appChannels() != 0 || card.channels() != 1 {
				t.Fatalf("%d channels to the PKCS#15 application and %d others left", card.appChannels(), card.channels())
			}
		})
	}
}

// SEAC's order: a card's ARA-M gives the rules and the ARF beside it is
// not read, even when the ARA-M has no rule; with neither, or a PKCS#15
// application without GlobalPlatform's main file, no app reaches an
// applet; and only a SIM's reader looks for an ARF (as Android's does).
func TestARFAfterTheARAM(t *testing.T) {
	wallet, other := hex.EncodeToString(walletHash), hex.EncodeToString(otherHash)
	files := arfFiles(1, [][]byte{acRule(simPurseAID, "4310")}, map[string][]byte{"4310": acCond(walletHash)})
	reaches := func(u *UICC, app string, want bool) {
		t.Helper()
		if err := arfReach(u.OpenSession(app), simPurseAID); want && err != nil || !want && !errors.Is(err, ErrDenied) {
			t.Fatalf("%s's channel to the purse: %v; want it %v", app, err, want)
		}
	}
	both := newARFCard(pkcs15App, files)
	both.aram, both.rules = true, allRules(refAR(simPurseAID, otherHash, always))
	u := NewUICC("SIM1", both)
	reaches(u, wallet, false)
	reaches(u, other, true)
	both.mu.Lock()
	both.rules = allRules()
	both.mu.Unlock()
	reaches(u, wallet, false)
	reaches(u, other, false)
	if n := both.sentToApp(); n != 0 {
		t.Fatalf("%d commands to the PKCS#15 application beside an ARA-M", n)
	}
	both.mu.Lock()
	both.aram = false
	both.mu.Unlock()
	reaches(u, wallet, true)
	reaches(u, other, false)

	reaches(NewUICC("SIM1", newARFCard(nil, nil)), wallet, false)
	rsa := []byte{0x2A, 0x86, 0x48, 0x86, 0xF7, 0x0D, 0x01, 0x01}
	noMain := arfFiles(1, nil, nil)
	noMain["5207"] = der([]byte{0xA1}, der([]byte{0x30}), der([]byte{0x30}), der([]byte{0xA1}, der([]byte{0x30}, der([]byte{0x06}, rsa), arfPath("4200"))))
	reaches(NewUICC("SIM1", newARFCard(pkcs15App, noMain)), wallet, false)
	reaches(NewUICC("eSE1", newARFCard(pkcs15App, files)), wallet, false)
}

// While a session to the SIM is open, its ARF is read again in full only
// when the main file's refresh tag changed (SEAC v1.1 §7.1.5): a rules
// file changed under the same tag is not seen, a new tag is. The card
// leaving (Gone) and the last session closed forget the reading.
func TestARFRefreshTag(t *testing.T) {
	wallet, other := hex.EncodeToString(walletHash), hex.EncodeToString(otherHash)
	card := newARFCard(pkcs15App, arfFiles(1, [][]byte{acRule(simPurseAID, "4310")}, map[string][]byte{"4310": acCond(walletHash)}))
	u := NewUICC("SIM1", card)
	reaches := func(ss *UICCSession, want bool) {
		t.Helper()
		if err := arfReach(ss, simPurseAID); want && err != nil || !want && !errors.Is(err, ErrDenied) {
			t.Fatalf("%s's channel to the purse: %v; want it %v", ss.app, err, want)
		}
	}
	ws, ot := u.OpenSession(wallet), u.OpenSession(other)
	reaches(ws, true)
	full := card.sentToApp()
	reaches(ws, true)
	if again := card.sentToApp() - full; again >= full {
		t.Fatalf("a reading under the same refresh tag took %d commands, the first %d", again, full)
	}
	card.set("4310", acCond(otherHash))
	reaches(ot, false)
	reaches(ws, true)
	card.set("4200", arfMain(2))
	reaches(ot, true)
	reaches(ws, false)

	card.set("4310", acCond(walletHash))
	u.Gone()
	ws = u.OpenSession(wallet)
	reaches(ws, true)
	ws.Close()
	card.set("4310", acCond(otherHash))
	reaches(u.OpenSession(other), true)
}

// An ARF that does not read in full gives no app anything, not the part
// that read (here a rule for every other applet beside the broken one):
// channels and events are refused with an error of the card's, not as
// its rules would refuse them.
func TestARFNotHalfRead(t *testing.T) {
	wallet := hex.EncodeToString(walletHash)
	good := map[string][]byte{"4310": acCond(walletHash), "4311": acCond(nil)}
	rules := [][]byte{acRule(simPurseAID, "4310"), acRule(nil, "4311")}
	for name, broken := range map[string]func(f map[string][]byte){
		"a conditions file cut short": func(f map[string][]byte) { f["4310"] = f["4310"][:10] },
		"a conditions file missing":   func(f map[string][]byte) { delete(f, "4310") },
		"data after the padding":      func(f map[string][]byte) { f["4311"] = append(f["4311"], 0xFF, 0xFF, 0x30, 0x00) },
		"a hash of 31 bytes":          func(f map[string][]byte) { f["4310"] = acCond(walletHash[:31]) },
		"a permission of 02":          func(f map[string][]byte) { f["4310"] = acCond(walletHash, acAPDU([]byte{0x02})) },
		"two APDU rules":              func(f map[string][]byte) { f["4310"] = acCond(walletHash, acAPDU(always), acAPDU(never)) },
		"an unknown access rule": func(f map[string][]byte) {
			f["4310"] = acCond(walletHash, der([]byte{0xA2}, der([]byte{0x80}, always)))
		},
		"a 4-byte AID": func(f map[string][]byte) { f["4300"] = append(f["4300"], acRule([]byte{1, 2, 3, 4}, "4311")...) },
		"a refresh tag of 7 bytes": func(f map[string][]byte) {
			f["4200"] = der([]byte{0x30}, der([]byte{0x04}, make([]byte, 7)), arfPath("4300"))
		},
		"two main files": func(f map[string][]byte) { f["5207"] = append(bytes.Clone(f["5207"]), f["5207"]...) },
		"a path of 3 bytes": func(f map[string][]byte) {
			f["4300"] = append(f["4300"], der([]byte{0x30}, der([]byte{0x82}), der([]byte{0x30}, der([]byte{0x04}, []byte{0x43, 0x11, 0x00})))...)
		},
	} {
		t.Run(name, func(t *testing.T) {
			files := arfFiles(1, rules, maps.Clone(good))
			broken(files)
			card := newARFCard(pkcs15App, files)
			u := NewUICC("SIM1", card)
			for _, aid := range [][]byte{simPurseAID, ticketAID} {
				if _, _, err := u.OpenSession(wallet).OpenLogicalChannel(aid); err == nil || errors.Is(err, ErrDenied) {
					t.Fatalf("a channel to %X: %v", aid, err)
				}
			}
			if ok, err := u.EventsAllowed(wallet, simPurseAID); ok || err == nil {
				t.Fatalf("the purse's transactions: %v, %v", ok, err)
			}
			if card.appChannels() != 0 {
				t.Fatalf("%d channels to the PKCS#15 application left", card.appChannels())
			}
		})
	}
}

// SEAC v1.1 Annex C's first and third examples byte for byte, the first
// padded as a card's files are (its empty file all 'FF'). Their hashes
// are 20-byte SHA-1s, as Android's enforcer matches them; the system
// names an app by a SHA-256 only, so no app here is one of them.
func TestARFAnnexC(t *testing.T) {
	h := func(s string) []byte {
		t.Helper()
		b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	pad := func(b []byte) []byte { return append(b, bytes.Repeat([]byte{0xFF}, 8)...) }
	aid := func(n byte) []byte { return []byte{0xA0, 0x00, 0x00, 0x01, 0x51, n} }
	hash := func(b byte) []byte { return bytes.Repeat([]byte{b}, 20) }
	head := map[string][]byte{
		"5031": h("A7 06 30 04 04 02 52 07"),
		"5207": h("A1 29 30 00 30 0F 0C 0D 47 50 20 53 45 20 41 63 63 20 43 74 6C A1 14 30 12 06 0A 2A 86 48 86 FC 6B 81 48 01 01 30 04 04 02 42 00"),
		"4200": h("30 10 04 08 01 02 03 04 05 06 07 08 30 04 04 02 43 00"),
	}
	first := maps.Clone(head)
	maps.Copy(first, map[string][]byte{
		"4300": pad(h("30 10 A0 08 04 06 A0 00 00 01 51 01 30 04 04 02 43 10" + "30 10 A0 08 04 06 A0 00 00 01 51 02 30 04 04 02 43 11" +
			"30 10 A0 08 04 06 A0 00 00 01 51 03 30 04 04 02 43 11" + "30 08 82 00 30 04 04 02 43 12")),
		"4310": pad(nil),
		"4311": pad(h("30 16 04 14" + strings.Repeat("11", 20))),
		"4312": pad(h("30 00")),
	})
	third := maps.Clone(head)
	maps.Copy(third, map[string][]byte{
		"4300": h("30 08 81 00 30 04 04 02 43 80" + "30 10 A0 08 04 06 A0 00 00 01 51 01 30 04 04 02 43 81" +
			"30 10 A0 08 04 06 A0 00 00 01 51 02 30 04 04 02 43 82" + "30 10 A0 08 04 06 A0 00 00 01 51 03 30 04 04 02 43 83"),
		"4380": h("30 16 04 14" + strings.Repeat("00", 20)),
		"4381": h("30 16 04 14" + strings.Repeat("11", 20)),
		"4382": h("30 35 04 14" + strings.Repeat("22", 20) + "A0 1D A0 16 A1 14 04 08 80 F2 00 00 FF FF FF FF 04 08 80 CA 00 00 FF FF 00 00 A1 03 80 01 00"),
		"4383": h("30 00"),
	})
	for _, tc := range []struct {
		name  string
		files map[string][]byte
		want  []SEACRule
	}{
		{"first", first, []SEACRule{
			{AID: aid(1), APDU: AccessNever, NFC: &no},
			{AID: aid(2), Hash: hash(0x11), APDU: AccessAlways},
			{AID: aid(3), Hash: hash(0x11), APDU: AccessAlways},
			{APDU: AccessAlways},
		}},
		{"third", third, []SEACRule{
			{AID: aid(1), Hash: hash(0x11), APDU: AccessAlways},
			{AID: aid(2), Hash: hash(0x22), APDU: AccessFiltered, Filters: []Filter{
				{[4]byte{0x80, 0xF2, 0x00, 0x00}, [4]byte{0xFF, 0xFF, 0xFF, 0xFF}}, {[4]byte{0x80, 0xCA, 0x00, 0x00}, [4]byte{0xFF, 0xFF, 0x00, 0x00}}}, NFC: &no},
			{AID: aid(3), APDU: AccessAlways},
		}},
	} {
		rules, err := NewUICC("SIM1", newARFCard(pkcs15App, tc.files)).Rules()
		if err != nil || !slices.EqualFunc(rules, tc.want, ruleEqual) {
			t.Fatalf("Annex C's %s example: %+v, %v; want %+v", tc.name, rules, err, tc.want)
		}
	}
	wallet := hex.EncodeToString(walletHash)
	u := NewUICC("SIM1", newARFCard(pkcs15App, first))
	if err := arfReach(u.OpenSession(wallet), aid(1)); !errors.Is(err, ErrDenied) {
		t.Fatalf("AID1, denied for all apps: %v", err)
	}
	rules, err := u.Rules()
	if access, _ := Decide(rules, walletHash, aid(9)); err != nil || access != AccessAlways {
		t.Fatalf("an applet no rule names: %v, %v", access, err)
	}
}
