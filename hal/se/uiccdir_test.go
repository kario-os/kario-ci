package se

import (
	"bytes"
	"encoding/hex"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/kario-os/kario/hal/nfc"
)

// usimApp is a USIM's AID (RID A000000087, application 1002); ciaApp an
// ISO/IEC 7816-15 application's ('E8 28 BD 08 0F', then what its
// provider chose), which neither of the AIDs Android's enforcer selects
// reaches.
var (
	usimApp = []byte{0xA0, 0x00, 0x00, 0x00, 0x87, 0x10, 0x02, 0xFF, 0x86, 0xFF, 0xFF, 0x89, 0xFF, 0xFF, 0xFF, 0xFF}
	ciaApp  = []byte{0xE8, 0x28, 0xBD, 0x08, 0x0F, 'K', 'A', 'R', 'I', 'O'}
)

// dirTemplate is EF_DIR's application template for aid, with its label
// when there is one.
func dirTemplate(aid []byte, label string) []byte {
	v := [][]byte{der([]byte{0x4F}, aid)}
	if label != "" {
		v = append(v, der([]byte{0x50}, []byte(label)))
	}
	return der([]byte{0x61}, v...)
}

// dirTemplateAt is dirTemplate with the path of the application's DF.
func dirTemplateAt(aid []byte, label string, path []byte) []byte {
	return der([]byte{0x61}, dirTemplate(aid, label)[2:], der([]byte{0x51}, path))
}

// dirCard is an arfCard that reads its EF_DIR as a modem reads the card's
// own files: its records (none given: the card has no EF_DIR), or dirErr
// when the reading fails. It counts the readings and the channels asked
// for by AID.
type dirCard struct {
	*arfCard
	dmu     sync.Mutex
	records [][]byte
	dirErr  error
	reads   int
	opens   map[string]int
}

func newDirCard(app []byte, files map[string][]byte, records ...[]byte) *dirCard {
	return &dirCard{arfCard: newARFCard(app, files), records: records, opens: map[string]int{}}
}

func (c *dirCard) OpenChannel(aid []byte) (string, []byte, error) {
	c.dmu.Lock()
	c.opens[key(aid)]++
	c.dmu.Unlock()
	return c.arfCard.OpenChannel(aid)
}

func (c *dirCard) ReadDir() ([][]byte, error) {
	c.dmu.Lock()
	defer c.dmu.Unlock()
	c.reads++
	switch {
	case c.dirErr != nil:
		return nil, c.dirErr
	case c.records == nil:
		return nil, ErrNoFile
	}
	return slices.Clone(c.records), nil
}

func (c *dirCard) dirReads() int {
	c.dmu.Lock()
	defer c.dmu.Unlock()
	return c.reads
}

func (c *dirCard) opened(aid []byte) int {
	c.dmu.Lock()
	defer c.dmu.Unlock()
	return c.opens[key(aid)]
}

// at makes the PKCS#15 application the DF at mf (hex, from the MF; ""
// none), and app (nil: none) its AID.
func (c *arfCard) at(mf string, app []byte) {
	c.fmu.Lock()
	defer c.fmu.Unlock()
	c.mf, c.app = mf, app
}

// A SIM with no ARA-M whose PKCS#15 application neither of the two AIDs
// reaches but its EF_DIR names (an ISO/IEC 7816-15 application's AID, or
// PKCS#15's with a byte more), beside the USIM, the PKCS#15 AID itself
// and a record not used: its ARF gives the rules as one found by its AID
// does. The purse is the wallet's and refused to another app, the wallet
// hears of its transactions, the channel the rules are read through is
// closed after, and EF_DIR is read once while a session is open. A card
// whose application has the PKCS#15 AID, and an eSE, never read EF_DIR.
func TestARFThroughEFDir(t *testing.T) {
	wallet, other := hex.EncodeToString(walletHash), hex.EncodeToString(otherHash)
	files := arfFiles(1, [][]byte{acRule(simPurseAID, "4310"), acRule(nil, "4311")},
		map[string][]byte{"4310": acCond(walletHash), "4311": acCond(nil)})
	for _, tc := range []struct {
		name string
		app  []byte
	}{{"ISO/IEC 7816-15", ciaApp}, {"PKCS#15's AID and a byte", append(bytes.Clone(pkcs15App), 0x01)}} {
		t.Run(tc.name, func(t *testing.T) {
			card := newDirCard(tc.app, files, append(dirTemplate(usimApp, "USIM"), 0xFF, 0xFF, 0xFF), dirTemplate(pkcs15App, "PKCS#15"),
				bytes.Repeat([]byte{0xFF}, 24), dirTemplate(tc.app, "Kario"))
			u := NewUICC("SIM1", card)
			c, _, err := u.OpenSession(wallet).OpenLogicalChannel(simPurseAID)
			if err != nil {
				t.Fatalf("the wallet's channel to the purse: %v", err)
			}
			if r, err := c.Transmit(nfc.GetBalance); err != nil || nfc.SW(r) != 0x9000 {
				t.Fatalf("balance %X %v", r, err)
			}
			if _, _, err := u.OpenSession(other).OpenLogicalChannel(simPurseAID); !errors.Is(err, ErrDenied) {
				t.Fatalf("another app's channel to the purse: %v", err)
			}
			if err := arfReach(u.OpenSession(other), ticketAID); err != nil {
				t.Fatalf("another app's channel to another applet: %v", err)
			}
			for app, want := range map[string]bool{wallet: true, other: false} {
				if got, err := u.EventsAllowed(app, simPurseAID); err != nil || got != want {
					t.Fatalf("%s hears of the purse's transactions: %v, %v", app, got, err)
				}
			}
			if card.dirReads() != 1 || card.opened(usimApp) != 0 || card.appChannels() != 0 || card.channels() != 1 {
				t.Fatalf("EF_DIR read %d times, the USIM selected %d times, %d channels to the PKCS#15 application and %d others left",
					card.dirReads(), card.opened(usimApp), card.appChannels(), card.channels())
			}
		})
	}
	byAID := newDirCard(pkcs15App, files, dirTemplate(ciaApp, ""))
	if err := arfReach(NewUICC("SIM1", byAID).OpenSession(wallet), simPurseAID); err != nil || byAID.dirReads() != 0 {
		t.Fatalf("an application with the PKCS#15 AID: %v, EF_DIR read %d times", err, byAID.dirReads())
	}
	ese := newDirCard(ciaApp, files, dirTemplate(ciaApp, ""))
	if err := arfReach(NewUICC("eSE1", ese).OpenSession(wallet), simPurseAID); !errors.Is(err, ErrDenied) || ese.dirReads() != 0 {
		t.Fatalf("an eSE: %v, EF_DIR read %d times", err, ese.dirReads())
	}
}

// A SIM with no ARA-M whose PKCS#15 application no AID selects, a DF
// whose path its EF_DIR gives in the application's template (Android's
// enforcer's other way, in PKCS#15's AID's template; from the MF or
// below it), the GPAC-15 AID's and an ISO/IEC 7816-15 application's
// too: its ARF, read through a channel opened with no AID and closed
// after, gives the rules as one found by its AID does. While a session
// is open the DF is kept with the reading: a channel after opens no
// channel by AID to look for it and EF_DIR is not read again.
func TestARFThroughEFDirPath(t *testing.T) {
	wallet, other := hex.EncodeToString(walletHash), hex.EncodeToString(otherHash)
	files := arfFiles(1, [][]byte{acRule(simPurseAID, "4310"), acRule(nil, "4311")},
		map[string][]byte{"4310": acCond(walletHash), "4311": acCond(nil)})
	for _, tc := range []struct {
		name, mf string
		app      []byte
		path     []byte
	}{
		{"PKCS#15, from the MF", "3F005015", pkcs15App, []byte{0x3F, 0x00, 0x50, 0x15}},
		{"PKCS#15, below the MF", "3F007F105015", pkcs15App, []byte{0x7F, 0x10, 0x50, 0x15}},
		{"GPAC-15", "3F005015", gpacApp, []byte{0x50, 0x15}},
		{"ISO/IEC 7816-15", "3F005015", ciaApp, []byte{0x3F, 0x00, 0x50, 0x15}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			card := newDirCard(nil, files, dirTemplate(usimApp, "USIM"), dirTemplateAt(tc.app, "PKCS#15", tc.path))
			card.at(tc.mf, nil)
			u := NewUICC("SIM1", card)
			c, _, err := u.OpenSession(wallet).OpenLogicalChannel(simPurseAID)
			if err != nil {
				t.Fatalf("the wallet's channel to the purse: %v", err)
			}
			if r, err := c.Transmit(nfc.GetBalance); err != nil || nfc.SW(r) != 0x9000 {
				t.Fatalf("balance %X %v", r, err)
			}
			if _, _, err := u.OpenSession(other).OpenLogicalChannel(simPurseAID); !errors.Is(err, ErrDenied) {
				t.Fatalf("another app's channel to the purse: %v", err)
			}
			if err := arfReach(u.OpenSession(other), ticketAID); err != nil {
				t.Fatalf("another app's channel to another applet: %v", err)
			}
			for app, want := range map[string]bool{wallet: true, other: false} {
				if got, err := u.EventsAllowed(app, simPurseAID); err != nil || got != want {
					t.Fatalf("%s hears of the purse's transactions: %v, %v", app, got, err)
				}
			}
			byAID := 0
			if bytes.Equal(tc.app, ciaApp) {
				byAID = 1
			}
			if card.dirReads() != 1 || card.opened(pkcs15App) != 1 || card.opened(gpacApp) != 1 || card.opened(ciaApp) != byAID ||
				card.opened(usimApp) != 0 || card.opensToMF() != 5 || card.appChannels() != 0 || card.channels() != 1 {
				t.Fatalf("EF_DIR read %d times; PKCS#15's, GPAC-15's, 7816-15's and the USIM's AIDs selected %d, %d, %d and %d times; "+
					"%d channels with no AID; %d to the application and %d others left",
					card.dirReads(), card.opened(pkcs15App), card.opened(gpacApp), card.opened(ciaApp), card.opened(usimApp),
					card.opensToMF(), card.appChannels(), card.channels())
			}
		})
	}
}

// An AID EF_DIR names that selects the PKCS#15 application is read
// through, before any path, an earlier template's or its own: no
// channel is opened with no AID (here the DF's ARF would be the same).
// Once no AID selects it, on the card that came back, its path is taken.
func TestEFDirAIDBeforePath(t *testing.T) {
	wallet, other := hex.EncodeToString(walletHash), hex.EncodeToString(otherHash)
	card := newDirCard(ciaApp, arfFiles(1, [][]byte{acRule(simPurseAID, "4310")}, map[string][]byte{"4310": acCond(walletHash)}),
		dirTemplateAt(pkcs15App, "PKCS#15", []byte{0x50, 0x15}), dirTemplateAt(ciaApp, "", []byte{0x50, 0x16}))
	card.at("3F005015", ciaApp)
	u := NewUICC("SIM1", card)
	reaches := func(app string, want bool) {
		t.Helper()
		if err := arfReach(u.OpenSession(app), simPurseAID); want && err != nil || !want && !errors.Is(err, ErrDenied) {
			t.Fatalf("%s's channel to the purse: %v; want it %v", app, err, want)
		}
	}
	reaches(wallet, true)
	reaches(other, false)
	if card.opened(ciaApp) != 2 || card.opensToMF() != 0 {
		t.Fatalf("the application selected by its AID %d times, %d channels with no AID", card.opened(ciaApp), card.opensToMF())
	}
	u.Gone()
	card.at("3F005015", nil)
	reaches(wallet, true)
	reaches(other, false)
	if card.opened(ciaApp) != 3 || card.opensToMF() != 2 || card.appChannels() != 0 {
		t.Fatalf("the AID selected %d times, %d channels with no AID, %d left", card.opened(ciaApp), card.opensToMF(), card.appChannels())
	}
}

// A path in EF_DIR that leads to no PKCS#15 application, or does not
// read, gives no app anything: channels and events are refused with an
// error of the card's, not as rules would refuse them (the ARF had let
// every app through), and no channel is left open. A card, or a way to
// it, that opens no channel without an AID has no ARF there: no rule.
func TestEFDirPathBroken(t *testing.T) {
	wallet := hex.EncodeToString(walletHash)
	files := arfFiles(1, [][]byte{acRule(nil, "4311")}, map[string][]byte{"4311": acCond(nil)})
	for name, template := range map[string][]byte{
		"no such DF":            dirTemplateAt(pkcs15App, "", []byte{0x3F, 0x00, 0x50, 0x16}),
		"a DF above it":         dirTemplateAt(pkcs15App, "", []byte{0x3F, 0x00, 0x7F, 0x10}),
		"the MF":                dirTemplateAt(pkcs15App, "", []byte{0x3F, 0x00}),
		"a path of 3 bytes":     dirTemplateAt(pkcs15App, "", []byte{0x3F, 0x00, 0x50}),
		"an empty path":         dirTemplateAt(pkcs15App, "", nil),
		"a path of 10 bytes":    dirTemplateAt(ciaApp, "", []byte{0x3F, 0x00, 0x7F, 0x10, 0x50, 0x15, 1, 2, 3, 4}),
		"two paths in a record": der([]byte{0x61}, der([]byte{0x4F}, pkcs15App), der([]byte{0x51}, []byte{0x50, 0x15}), der([]byte{0x51}, []byte{0x50, 0x15})),
	} {
		t.Run(name, func(t *testing.T) {
			card := newDirCard(nil, files, dirTemplate(usimApp, "USIM"), template)
			card.at("3F007F105015", nil)
			u := NewUICC("SIM1", card)
			for _, aid := range [][]byte{simPurseAID, ticketAID} {
				if _, _, err := u.OpenSession(wallet).OpenLogicalChannel(aid); err == nil || errors.Is(err, ErrDenied) {
					t.Fatalf("a channel to %X: %v", aid, err)
				}
			}
			if ok, err := u.EventsAllowed(wallet, simPurseAID); ok || err == nil {
				t.Fatalf("the purse's transactions: %v, %v", ok, err)
			}
			if card.appChannels() != 0 || card.channels() != 0 {
				t.Fatalf("%d channels to the application and %d others left", card.appChannels(), card.channels())
			}
		})
	}
	card := newDirCard(nil, files, dirTemplateAt(pkcs15App, "", []byte{0x3F, 0x00, 0x50, 0x15}))
	if err := arfReach(NewUICC("SIM1", card).OpenSession(wallet), simPurseAID); !errors.Is(err, ErrDenied) || card.opened(nil) != 1 {
		t.Fatalf("no channel without an AID: %v, asked for %d", err, card.opened(nil))
	}
}

// An app's channel is to an applet: one with no AID, or one too short or
// too long, is refused before the card is asked.
func TestNoAppChannelWithoutAnAID(t *testing.T) {
	card := newDirCard(nil, arfFiles(1, [][]byte{acRule(nil, "4311")}, map[string][]byte{"4311": acCond(nil)}),
		dirTemplateAt(pkcs15App, "", []byte{0x50, 0x15}))
	card.at("3F005015", nil)
	ss := NewUICC("SIM1", card).OpenSession(hex.EncodeToString(walletHash))
	if err := arfReach(ss, simPurseAID); err != nil {
		t.Fatalf("the purse: %v", err)
	}
	for _, aid := range [][]byte{nil, {}, simPurseAID[:4], make([]byte, 17)} {
		if _, _, err := ss.OpenLogicalChannel(aid); err == nil {
			t.Fatalf("a channel to %X opened", aid)
		}
	}
	if card.opensToMF() != 1 || card.opened(nil) != 1 {
		t.Fatalf("%d channels with no AID", card.opensToMF())
	}
}

// While a session is open the application EF_DIR named is kept with the
// reading: a channel after selects it at once, neither the two AIDs nor
// EF_DIR again, and the refresh tag still says when the rules are read
// again. The card leaving and the last session closing forget it.
func TestEFDirCached(t *testing.T) {
	wallet, other := hex.EncodeToString(walletHash), hex.EncodeToString(otherHash)
	card := newDirCard(ciaApp, arfFiles(1, [][]byte{acRule(simPurseAID, "4310")}, map[string][]byte{"4310": acCond(walletHash)}),
		dirTemplate(usimApp, "USIM"), dirTemplate(ciaApp, ""))
	u := NewUICC("SIM1", card)
	reaches := func(ss *UICCSession, want bool) {
		t.Helper()
		if err := arfReach(ss, simPurseAID); want && err != nil || !want && !errors.Is(err, ErrDenied) {
			t.Fatalf("%s's channel to the purse: %v; want it %v", ss.app, err, want)
		}
	}
	asked := func(reads, fixed, cia int) {
		t.Helper()
		if card.dirReads() != reads || card.opened(pkcs15App) != fixed || card.opened(gpacApp) != fixed || card.opened(ciaApp) != cia {
			t.Fatalf("EF_DIR read %d times, the two AIDs selected %d and %d times, the application EF_DIR names %d times; want %d, %d, %d",
				card.dirReads(), card.opened(pkcs15App), card.opened(gpacApp), card.opened(ciaApp), reads, fixed, cia)
		}
	}
	ws, ot := u.OpenSession(wallet), u.OpenSession(other)
	reaches(ws, true)
	reaches(ws, true)
	reaches(ot, false)
	asked(1, 1, 3)
	card.set("4310", acCond(otherHash))
	reaches(ws, true)
	card.set("4200", arfMain(2))
	reaches(ot, true)
	reaches(ws, false)
	asked(1, 1, 6)

	u.Gone()
	os := u.OpenSession(other)
	reaches(os, true)
	asked(2, 2, 7)
	os.Close()
	reaches(u.OpenSession(wallet), false)
	asked(3, 3, 8)
}

// An EF_DIR that names no PKCS#15 application but by the two AIDs (the
// label of a template not looked at), a card without EF_DIR, and a way
// to the card that reads none give no rule, as a card with neither an
// ARA-M nor an ARF: no app reaches an applet (where the ARF, had it been
// found, lets every app reach every one), no other application is
// selected, and EF_DIR is read once while a session is open.
func TestEFDirNamesNone(t *testing.T) {
	wallet := hex.EncodeToString(walletHash)
	files := arfFiles(1, [][]byte{acRule(nil, "4311")}, map[string][]byte{"4311": acCond(nil)})
	labelled := []byte("\xF0KARIO-15")
	for _, tc := range []struct {
		name string
		card Card
		app  []byte
	}{
		{"the USIM and the PKCS#15 AID", newDirCard(ciaApp, files, dirTemplate(usimApp, "USIM"), dirTemplate(pkcs15App, "PKCS#15")), ciaApp},
		{"an AID labelled PKCS#15", newDirCard(labelled, files, dirTemplate(usimApp, "USIM"), dirTemplate(labelled, "PKCS#15")), labelled},
		{"no EF_DIR", newDirCard(ciaApp, files), ciaApp},
		{"no way to EF_DIR", newARFCard(ciaApp, files), ciaApp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ss := NewUICC("SIM1", tc.card).OpenSession(wallet)
			for range 2 {
				if err := arfReach(ss, simPurseAID); !errors.Is(err, ErrDenied) {
					t.Fatalf("the wallet's channel to the purse: %v", err)
				}
			}
			if d, ok := tc.card.(*dirCard); ok && (d.dirReads() != 1 || d.opened(usimApp) != 0 || d.opened(tc.app) != 0) {
				t.Fatalf("EF_DIR read %d times, the USIM selected %d times, the application %d times", d.dirReads(), d.opened(usimApp), d.opened(tc.app))
			}
		})
	}
}

// An EF_DIR that does not read gives no app anything, nor does a reading
// of it that fails: channels and events are refused with an error of the
// card's, not as rules would refuse them, and the application named in a
// record that did read is not used.
func TestEFDirNotRead(t *testing.T) {
	wallet := hex.EncodeToString(walletHash)
	files := arfFiles(1, [][]byte{acRule(nil, "4311")}, map[string][]byte{"4311": acCond(nil)})
	good := dirTemplate(ciaApp, "")
	for name, tc := range map[string]struct {
		records [][]byte
		err     error
	}{
		"a template without an AID": {records: [][]byte{der([]byte{0x61}, der([]byte{0x50}, []byte("USIM"))), good}},
		"two AIDs in a template":    {records: [][]byte{good, der([]byte{0x61}, der([]byte{0x4F}, usimApp), der([]byte{0x4F}, ciaApp))}},
		"an AID of 17 bytes":        {records: [][]byte{dirTemplate(make([]byte, 17), "USIM"), good}},
		"a record cut short":        {records: [][]byte{good, dirTemplate(usimApp, "USIM")[:12]}},
		"not a template":            {records: [][]byte{der([]byte{0x70}, der([]byte{0x4F}, usimApp)), good}},
		"a byte 80 after it":        {records: [][]byte{append(bytes.Clone(good), 0xFF, 0x80)}},
		"the reading fails":         {records: [][]byte{good}, err: errors.New("the modem could not read the file")},
	} {
		t.Run(name, func(t *testing.T) {
			card := newDirCard(ciaApp, files, tc.records...)
			card.dirErr = tc.err
			u := NewUICC("SIM1", card)
			for _, aid := range [][]byte{simPurseAID, ticketAID} {
				if _, _, err := u.OpenSession(wallet).OpenLogicalChannel(aid); err == nil || errors.Is(err, ErrDenied) {
					t.Fatalf("a channel to %X: %v", aid, err)
				}
			}
			if ok, err := u.EventsAllowed(wallet, simPurseAID); ok || err == nil {
				t.Fatalf("the purse's transactions: %v, %v", ok, err)
			}
			if card.opened(ciaApp) != 0 {
				t.Fatalf("the application EF_DIR names selected %d times", card.opened(ciaApp))
			}
		})
	}
}
