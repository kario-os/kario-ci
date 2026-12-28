package shell

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakeNfcd stands in for phone-nfcd: the state it answers names the cards
// of the last policy it took.
type fakeNfcd struct {
	mu    sync.Mutex
	cards []ui.NFCCardInfo
}

func (f *fakeNfcd) handle(method string, params json.RawMessage) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case svc.NFCPolicy:
		var p svc.NFCPolicyArgs
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		f.cards = nil
		for _, cd := range p.Cards {
			f.cards = append(f.cards, ui.NFCCardInfo{ID: cd.App + "/" + cd.Card, Name: cd.Name, App: cd.App, AppName: cd.AppName})
		}
	case svc.NFCState:
		return ui.NFCState{Cards: f.cards}, nil
	}
	return map[string]bool{"ok": true}, nil
}

// The card pack opened right after the language changed lists the cards in
// the new language: what it asks nfcd waits for the policy in force.
func TestNFCStateFollowsTheLanguage(t *testing.T) {
	i18ntest.SetLang(t, i18n.SimplifiedChinese)
	wallet := &App{M: &Manifest{ID: "com.example.wallet", Name: "Wallet", Lang: i18n.English, Permissions: []string{ui.PermNFC},
		NFC: []ui.NFCCard{{ID: "transit", Category: ui.NFCOther, Description: "Transit card", AIDs: []string{"F0465154524E53"},
			Locales: map[string]string{i18n.Spanish: "Tarjeta de transporte"}}}}}
	lt := newLocTest(t, wallet)
	c := lt.c
	c.cfg.RunDir = t.TempDir()
	c.ev = make(chan func(), 512)
	c.broker.clients = map[string]*wire.Client{}
	f := &fakeNfcd{}
	if _, err := wire.ServeHub(filepath.Join(c.cfg.RunDir, svc.NfcdSock), f.handle); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.stopping.Store(true) })
	c.startNFC()
	lt.pump("the policy to reach nfcd", func() bool { return c.nfc.up && c.nfc.applied != "" && c.nfc.applied == c.nfc.sent })

	i18ntest.SetLang(t, i18n.Spanish)
	var st ui.NFCState
	done := false
	c.broker.dispatchNFC(wallet, ui.Msg{Cap: ui.CapNFCState}, func(v any, err error) {
		if err != nil {
			t.Error(err)
		}
		st, done = v.(ui.NFCState), true
	})
	lt.pump("the state", func() bool { return done })
	if len(st.Cards) != 1 || st.Cards[0].Name != "Tarjeta de transporte" {
		t.Fatalf("cards %+v, want the transit card named in Spanish", st.Cards)
	}
}

// nfcdVersions is a phone-nfcd with two door cards whose state answers
// carry versions as phone-nfcd's do; it takes every nfc.set as moving the
// second card up. The next answer of the method hold names is worked out
// when the call comes and sent only when the test lets it go, after the
// answers to calls that came later.
type nfcdVersions struct {
	mu        sync.Mutex
	version   int64
	cards     []ui.NFCCardInfo
	doorFirst string
	hold      string
	held      chan func()
}

func newNfcdVersions() *nfcdVersions {
	return &nfcdVersions{cards: []ui.NFCCardInfo{{ID: "door:1", Name: "Home", Kind: ui.NFCDoor}, {ID: "door:2", Name: "Office", Kind: ui.NFCDoor}},
		doorFirst: "door:2", held: make(chan func(), 1)}
}

func (f *nfcdVersions) handle(method string, _ json.RawMessage) (any, error) {
	if method != svc.NFCState && method != svc.NFCSet {
		return map[string]bool{"ok": true}, nil
	}
	f.mu.Lock()
	if method == svc.NFCSet {
		f.cards = []ui.NFCCardInfo{f.cards[1], f.cards[0]}
	}
	f.version++
	st := svc.NFCStateRes{NFCState: ui.NFCState{Enabled: true, Cards: f.cards, DoorFirst: f.doorFirst}, Version: f.version}
	held := method == f.hold
	if held {
		f.hold = ""
	}
	f.mu.Unlock()
	if held {
		let := make(chan struct{})
		f.held <- func() { close(let) }
		<-let
	}
	return st, nil
}

func (f *nfcdVersions) holdNext(method string) {
	f.mu.Lock()
	f.hold = method
	f.mu.Unlock()
}

// release waits for the answer held and gives what lets it go.
func (f *nfcdVersions) release(t *testing.T) func() {
	t.Helper()
	select {
	case let := <-f.held:
		return let
	case <-time.After(raceScale * 10 * time.Second):
		t.Fatal("no answer held")
		return nil
	}
}

// tapped: a door took card id, which doors get first from now on.
func (f *nfcdVersions) tapped(id string) {
	f.mu.Lock()
	f.doorFirst = id
	f.mu.Unlock()
}

func (f *nfcdVersions) now() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return nfcCardsOf(ui.NFCState{Cards: f.cards, DoorFirst: f.doorFirst})
}

// nfcCardsOf is what the quick view shows of st: the cards in order, the
// one marked "auto".
func nfcCardsOf(st ui.NFCState) string {
	var ids []string
	for _, cd := range st.Cards {
		ids = append(ids, cd.ID)
	}
	return strings.Join(ids, " ") + ", auto " + st.DoorFirst
}

// The quick view's copy of nfcd's state is written by four answers, each
// back on a goroutine of its own: the fetch on connecting, the quick
// view's, presenting a card's and the card pack's nfc.set. One that nfcd
// worked out first but that came back last (held here) put the older
// cards' order or "auto" mark back until the next fetch; the Shell now
// ends with nfcd's state as it is.
func TestNFCStateKeepsTheNewer(t *testing.T) {
	for _, w := range []struct {
		name string
		read func(c *Core)
	}{
		{"connect", func(c *Core) { c.startNFC() }},
		{"pick", func(c *Core) { c.openCardPick() }},
		{"present", func(c *Core) { c.presentCard("door:1", nil) }},
	} {
		for _, setHeld := range []bool{false, true} {
			name := w.name + " held, then set"
			if setHeld {
				name = "set held, then " + w.name
			}
			t.Run(name, func(t *testing.T) {
				cards := &App{M: &Manifest{ID: appCards, Name: "Cards", Permissions: []string{ui.PermSystem}}}
				c := newLocTest(t, cards).c
				dir, err := os.MkdirTemp("", "nfcd-")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.RemoveAll(dir) })
				c.cfg.RunDir = dir
				c.ev = make(chan func(), 512)
				c.broker.clients = map[string]*wire.Client{}
				f := newNfcdVersions()
				startFakeProc(t, c.nfcSock(), f.handle)
				t.Cleanup(func() { c.stopping.Store(true) })
				settled := func() bool { return c.nfc.up && c.nfc.applied != "" && c.nfc.applied == c.nfc.sent }
				if w.name != "connect" {
					c.startNFC()
					smsPumpUntil(t, c, "the cards fetched on connecting", func() bool { return settled() && len(c.nfc.state.Cards) == 2 })
				}
				var got answer
				set := func() {
					c.broker.dispatchNFC(cards, req(ui.CapNFCSet, ui.NFCSetArgs{Key: ui.NFCSetMove, Card: "door:2", By: -1}), got.reply)
				}
				var late func()
				if setHeld {
					f.holdNext(svc.NFCSet)
					set()
					late = f.release(t)
					f.tapped("door:1")
					w.read(c)
					smsPumpUntil(t, c, w.name+"'s answer", func() bool { return settled() && nfcCardsOf(c.nfc.state) == f.now() })
				} else {
					f.holdNext(svc.NFCState)
					w.read(c)
					smsPumpUntil(t, c, "the connection", settled)
					late = f.release(t)
					set()
					smsPumpUntil(t, c, "nfc.set's answer", func() bool { return got.n > 0 })
				}
				late()
				select {
				case posted := <-c.ev:
					posted()
				case <-time.After(raceScale * 10 * time.Second):
					t.Fatal("the answer held was not posted")
				}
				if _, ok := got.data.(ui.NFCState); got.n != 1 || got.err != nil || !ok {
					t.Fatalf("the card pack's nfc.set answered %T (%v)", got.data, got.err)
				}
				if have, want := nfcCardsOf(c.nfc.state), f.now(); have != want {
					t.Fatalf("the Shell holds the cards as %q, nfcd as %q", have, want)
				}
			})
		}
	}
}

// nfcd gets an se card's se_routes as its manifest declares them: it
// gives each route to a card by the card order (30-nfc.md §6.4).
func TestNFCPolicyCarriesRoutes(t *testing.T) {
	wallet := &App{M: &Manifest{ID: "com.example.wallet", Name: "Wallet", Lang: i18n.English, Permissions: []string{ui.PermNFC},
		NFC: []ui.NFCCard{{ID: "office", Category: ui.NFCOther, Description: "Office card", AIDs: []string{"F04F4646494345"}, SE: true,
			SERoutes: []string{ui.NFCRouteNFCA, "felica:88B4"}}}}}
	p := newLocTest(t, wallet).c.nfcPolicy()
	if len(p.Cards) != 1 || !slices.Equal(p.Cards[0].SERoutes, []string{"nfc-a", "felica:88B4"}) {
		t.Fatalf("cards %+v, want the office card with its se_routes", p.Cards)
	}
}

// A policy nfcd did not take goes again with the next syncNFC; what waited
// for it goes on, while one sent after it is still on its way.
func TestNFCPolicyNotTaken(t *testing.T) {
	c := &Core{}
	c.nfc.up, c.nfc.applied, c.nfc.sent = true, "a", "c"
	ran := 0
	c.nfc.fresh = []func(){func() { ran++ }}
	c.nfcApplied("b", errors.New("timeout"))
	if ran != 0 || c.nfc.sent != "c" {
		t.Fatalf("an older policy failed: ran %d, sent %q", ran, c.nfc.sent)
	}
	c.nfcApplied("c", errors.New("timeout"))
	if ran != 1 || c.nfc.sent != "" || c.nfc.fresh != nil {
		t.Fatalf("the last policy failed: ran %d, sent %q", ran, c.nfc.sent)
	}
	c.nfc.sent = "d"
	c.nfc.fresh = []func(){func() { ran++ }}
	c.nfcApplied("d", nil)
	if ran != 2 || c.nfc.applied != "d" {
		t.Fatalf("taken: ran %d, applied %q", ran, c.nfc.applied)
	}
}
