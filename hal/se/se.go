// Package se is the secure element: a chip beside the main processor that
// holds card applets (a transit purse, a bank card) and answers a reader
// through the NFC controller by itself, with the phone asleep or its
// system not running, and the apps' sessions to those applets in the shape
// of GlobalPlatform's Open Mobile API (a session to a reader, a logical
// channel to an applet by AID, APDUs through it), gated by the element's
// access rules as GlobalPlatform's Secure Element Access Control has them.
//
// Sim is the stand-in for the developer machine and QEMU: applets are Go
// values behind APDUs, installed by the system, or run by a process of
// the image (applethost.go); no phone Kario runs on has an element it can
// reach yet (no eSE driver, no SWP to a SIM), and a real one is loaded by
// the card issuer's TSM under keys the phone never has.
package se

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/kario-os/kario/hal/nfc"
)

// Applet is a card application in the element.
type Applet interface {
	// Process answers one command: one of a reader's routed to the element
	// by the NFC controller (contactless), else one of an app's channel.
	// The SELECT that chose the applet comes first. Nil is no answer (a
	// hosted applet's host gave none in time): the reader gets nothing,
	// as from a mute card, and the app's channel closes.
	Process(cmd []byte, contactless bool) []byte
}

// Stateful is an applet whose state the element keeps when its holder
// restarts, as a real element keeps its applets' in its own flash: Kind
// names the applet's code, State is its state (the kinds Restore takes
// make it again).
type Stateful interface {
	Applet
	Kind() string
	State() json.RawMessage
}

// Image is what an element holds: its stateful applets, its ARA-M's
// access rules and, with an issuer security domain, its GlobalPlatform
// registry. An image without an ARA-M (nil; an element's before it had
// one, whose rules were Go values under "rules") holds no rules.
type Image struct {
	Applets []AppletImage `json:"applets"`
	ARAM    *ARAMImage    `json:"aram,omitempty"`
	GP      *GPImage      `json:"gp,omitempty"`
}

type AppletImage struct {
	AID   string          `json:"aid"`
	Kind  string          `json:"kind"`
	State json.RawMessage `json:"state"`
}

// MaxChannels is the logical channels an element has besides the basic
// one (ISO 7816-4: numbers 1 to 19).
const MaxChannels = 19

var (
	ErrDenied    = errors.New("the secure element's access rules do not let this app reach the applet")
	ErrNoApplet  = errors.New("no such applet in the secure element")
	ErrNoChannel = errors.New("the secure element has no logical channel free")
	ErrForbidden = errors.New("an app may not send MANAGE CHANNEL or SELECT by name on a channel")
	ErrClosed    = errors.New("the channel is closed")
)

// Sim is a secure element in memory. It is a Card, its logical channels
// opened and used as a real card's, and its apps' sessions are a UICC's
// over it (OpenSession): the access rules are its ARA-M's, read through
// a channel as SIM1's and the eSE's over SPI are, by the same code.
type Sim struct {
	name    string
	mu      sync.Mutex
	applets map[string]Applet
	// open: the logical channels in use, by number, each the applet it
	// was opened to and its handle's serial (the element's, shared by
	// every session; a handle is the number and the serial, "1.7", as
	// ESE's); selected: the applet a reader chose last, as selectedAID.
	open        [MaxChannels + 1]simChannel
	last        uint64
	selected    Applet
	selectedAID []byte
	aram        *aram
	u           *UICC
	// gp is the GlobalPlatform registry (gp.go); nil without an issuer
	// security domain. Its lock is taken before s.mu, never inside it.
	gp *card
}

type simChannel struct {
	serial uint64
	applet Applet
}

// NewSim is an element called name, as Open Mobile API's readers are
// ("eSE1", "SIM1"), with no applets but its ARA-M, which holds no rules
// (as a blank card's: no app reaches anything).
func NewSim(name string) *Sim {
	s := &Sim{name: name, applets: map[string]Applet{}, aram: &aram{}}
	s.applets[key(ARAM)] = s.aram
	s.u = NewUICC(name, s)
	return s
}

func (s *Sim) Name() string { return s.name }

func key(aid []byte) string { return strings.ToUpper(hex.EncodeToString(aid)) }

// Install puts applet a in the element as aid (nil takes it out, and ends
// the channels to it). The ARA-M stays.
func (s *Sim) Install(aid []byte, a Applet) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(aid)
	if k == key(ARAM) {
		return
	}
	if old := s.applets[k]; old != nil && old != a {
		for n, c := range s.open {
			if c.applet == old {
				s.open[n] = simChannel{}
			}
		}
		if s.selected == old {
			s.selected = nil
		}
	}
	if a == nil {
		delete(s.applets, k)
		return
	}
	s.applets[k] = a
}

// Applet is the applet installed as aid (nil for none).
func (s *Sim) Applet(aid []byte) Applet {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applets[key(aid)]
}

// Image is the element's stateful applets, by AID, its ARA-M and its
// registry.
func (s *Sim) Image() Image {
	s.mu.Lock()
	c := s.gp
	s.mu.Unlock()
	var g *GPImage
	if c != nil {
		g = c.image()
	}
	im := Image{Applets: []AppletImage{}, ARAM: s.aram.image(), GP: g}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, a := range s.applets {
		if st, ok := a.(Stateful); ok {
			im.Applets = append(im.Applets, AppletImage{AID: k, Kind: st.Kind(), State: st.State()})
		}
	}
	sort.Slice(im.Applets, func(i, j int) bool { return im.Applets[i].AID < im.Applets[j].AID })
	return im
}

// Restore installs im's applets, each made from its state by kinds[its
// kind], takes its GlobalPlatform registry into the element's issuer
// security domain, and its rules into the ARA-M. An applet of a kind not
// in kinds, or whose state does not read, is an error and is left out;
// the rest are restored. A load file is kept when its kind is in kinds,
// though the element's Code may not make it (Dormant's).
func (s *Sim) Restore(im Image, kinds map[string]func(json.RawMessage) (Applet, error)) error {
	var errs []error
	s.mu.Lock()
	c := s.gp
	s.mu.Unlock()
	switch {
	case im.GP != nil && c == nil:
		errs = append(errs, errors.New("the image has security domains and the element no issuer security domain"))
	case im.GP != nil:
		if err := c.restore(*im.GP, kinds); err != nil {
			errs = append(errs, err)
		}
	}
	for _, ai := range im.Applets {
		aid, err := hex.DecodeString(ai.AID)
		load := kinds[ai.Kind]
		if err == nil && load == nil {
			err = fmt.Errorf("no applet of kind %q", ai.Kind)
		}
		var a Applet
		if err == nil {
			a, err = load(ai.State)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("applet %s: %w", ai.AID, err))
			continue
		}
		s.Install(aid, a)
	}
	if c != nil {
		c.prune()
	}
	if changed, err := s.aram.restore(im.ARAM); err != nil {
		errs = append(errs, err)
	} else if changed {
		s.u.forgetARAM()
	}
	return errors.Join(errs...)
}

// Reloader is a stateful applet that takes a State in place (Refresh).
type Reloader interface {
	Stateful
	Reload(state json.RawMessage) error
}

// Refresh makes the element hold im's applets and rules where another
// holder of the same card changed them (the simulated SIM, which
// phone-nfcd reaches over SWP and phone-telephonyd through its channels):
// an applet already there of im's kind takes its state in place when it
// is a Reloader, so a reader's choice of it stays; any other is made by
// kinds as Restore makes it; a stateful applet im lacks is taken out. The
// security domains stay as they are, but for their sequence counters,
// which never go back (a card challenge is never given twice). ARA-M
// rules that changed are read anew at the next channel even under the
// tag kept (a card file begun again counts its tag from 0).
func (s *Sim) Refresh(im Image, kinds map[string]func(json.RawMessage) (Applet, error)) error {
	var errs []error
	in := map[string]bool{}
	for _, ai := range im.Applets {
		aid, err := hex.DecodeString(ai.AID)
		if err != nil {
			errs = append(errs, fmt.Errorf("applet %s: %w", ai.AID, err))
			continue
		}
		in[key(aid)] = true
		if r, ok := s.Applet(aid).(Reloader); ok && r.Kind() == ai.Kind {
			if err := r.Reload(ai.State); err != nil {
				errs = append(errs, fmt.Errorf("applet %s: %w", ai.AID, err))
			}
			continue
		}
		load := kinds[ai.Kind]
		if load == nil {
			errs = append(errs, fmt.Errorf("applet %s: no applet of kind %q", ai.AID, ai.Kind))
			continue
		}
		a, err := load(ai.State)
		if err != nil {
			errs = append(errs, fmt.Errorf("applet %s: %w", ai.AID, err))
			continue
		}
		s.Install(aid, a)
	}
	for _, ai := range s.Image().Applets {
		if !in[ai.AID] {
			aid, _ := hex.DecodeString(ai.AID)
			s.Install(aid, nil)
		}
	}
	s.mu.Lock()
	c := s.gp
	s.mu.Unlock()
	if c != nil && im.GP != nil {
		c.advance(*im.GP)
	}
	if changed, err := s.aram.restore(im.ARAM); err != nil {
		errs = append(errs, err)
	} else if changed {
		s.u.forgetARAM()
	}
	return errors.Join(errs...)
}

// OpenSession opens a session for app (the identity the access rules
// name: the system passes the SHA-256 of the app's developer key in hex,
// never the app itself; uicc.go).
func (s *Sim) OpenSession(app string) *UICCSession { return s.u.OpenSession(app) }

// EventsAllowed: the ARA-M's rules, read now, let app have what the
// applet aid tells of a reader's transactions (EVT_TRANSACTION; SEAC's
// NFC event access).
func (s *Sim) EventsAllowed(app string, aid []byte) (bool, error) { return s.u.EventsAllowed(app, aid) }

// Rules are the ARA-M's rules as the enforcer reads them.
func (s *Sim) Rules() ([]SEACRule, error) { return s.u.Rules() }

// OpenChannel opens a logical channel to the applet aid on the lowest
// number free (Card): the access rules are not the element's but the
// enforcer's to apply.
func (s *Sim) OpenChannel(aid []byte) (string, []byte, error) {
	s.mu.Lock()
	a := s.applets[key(aid)]
	if a == nil {
		s.mu.Unlock()
		return "", nil, ErrNoApplet
	}
	n := 1
	for n <= MaxChannels && s.open[n].applet != nil {
		n++
	}
	if n > MaxChannels {
		s.mu.Unlock()
		return "", nil, ErrNoChannel
	}
	s.last++
	s.open[n] = simChannel{serial: s.last, applet: a}
	h := strconv.Itoa(n) + "." + strconv.FormatUint(s.last, 10)
	s.mu.Unlock()
	sel := nfc.Select(aid)
	sel[0] = withChannel(sel[0], n)
	r := a.Process(sel, false)
	if r == nil {
		s.CloseChannel(h)
		return "", nil, ErrClosed
	}
	if sw := nfc.SW(r); !nfc.SWDone(sw) {
		s.CloseChannel(h)
		return "", r, ErrNoApplet
	}
	return h, r, nil
}

// channel is the number of the open channel handle h names, and its
// applet.
func (s *Sim) channel(h string) (int, Applet) {
	num, serial, ok := strings.Cut(h, ".")
	n, err := strconv.Atoi(num)
	sn, err2 := strconv.ParseUint(serial, 10, 64)
	if !ok || err != nil || err2 != nil || n < 1 || n > MaxChannels || sn == 0 || s.open[n].serial != sn {
		return 0, nil
	}
	return n, s.open[n].applet
}

// Transmit sends cmd to the channel's applet with the channel's number in
// its class byte (Card). An applet that gives no answer closes it.
func (s *Sim) Transmit(ch string, cmd []byte) ([]byte, error) {
	s.mu.Lock()
	n, a := s.channel(ch)
	s.mu.Unlock()
	if a == nil {
		return nil, ErrClosed
	}
	if len(cmd) < 4 {
		return nil, errors.New("an APDU has at least 4 bytes")
	}
	out := append([]byte(nil), cmd...)
	out[0] = withChannel(out[0], n)
	r := a.Process(out, false)
	if r == nil {
		s.CloseChannel(ch)
		return nil, ErrClosed
	}
	return r, nil
}

// CloseChannel frees the channel's number.
func (s *Sim) CloseChannel(ch string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n, a := s.channel(ch); a != nil {
		s.open[n] = simChannel{}
	}
}

// channels is how many logical channels are open (tests).
func (s *Sim) channels() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.open {
		if c.applet != nil {
			n++
		}
	}
	return n
}

// Contactless answers a reader's command routed to the element (the
// access rules are for apps; a reader reaches every applet): a SELECT by
// name chooses the applet, the commands after it go to that one until the
// next SELECT or Reset. Nil when the applet gives no answer.
func (s *Sim) Contactless(cmd []byte) []byte {
	s.mu.Lock()
	if aid := nfc.SelectAID(cmd); aid != nil {
		s.selected, s.selectedAID = s.applets[key(aid)], append([]byte(nil), aid...)
		if s.selected == nil {
			s.mu.Unlock()
			return append([]byte(nil), nfc.SWNotFound...)
		}
	}
	a := s.selected
	s.mu.Unlock()
	if a == nil {
		return append([]byte(nil), nfc.SWConditions...)
	}
	return a.Process(cmd, true)
}

// Notifier is an applet that tells the phone what a reader did with it,
// as a card application sends ETSI TS 102 622's EVT_TRANSACTION: Notice
// is what it tells after the reader's last command, nil for nothing.
type Notifier interface {
	Notice() []byte
}

// Transaction is what the applet the reader chose told after its last
// command (hal/nfc's Transactor): its AID and data, nil for nothing.
func (s *Sim) Transaction() (aid, data []byte) {
	s.mu.Lock()
	a, aid := s.selected, s.selectedAID
	s.mu.Unlock()
	if n, ok := a.(Notifier); ok {
		if d := n.Notice(); d != nil {
			return append([]byte(nil), aid...), d
		}
	}
	return nil, nil
}

// Reset: the reader's field is gone, no applet stays chosen, and what it
// did not tell yet goes untold.
func (s *Sim) Reset() {
	s.mu.Lock()
	a := s.selected
	s.selected, s.selectedAID = nil, nil
	s.mu.Unlock()
	if n, ok := a.(Notifier); ok {
		n.Notice()
	}
}

// withChannel is class byte cla carrying logical channel n (ISO 7816-4
// §5.4.1): channels 0 to 3 in the first interindustry form's low two
// bits, 4 to 19 in the further form's low four, bit 7 set. The
// proprietary bit and command chaining stay; secure messaging becomes
// the further form's bit 6 (GlobalPlatform's 'E0' to 'EF', GPCS Table
// 11-12).
func withChannel(cla byte, n int) byte {
	if n < 4 {
		return cla&0x9C | byte(n)
	}
	sm := byte(0)
	if cla&0x0C != 0 {
		sm = 0x20
	}
	return cla&0x90 | 0x40 | sm | byte(n-4)
}

// ChannelOf is the logical channel class byte cla names.
func ChannelOf(cla byte) int {
	if cla&0x40 != 0 {
		return 4 + int(cla&0x0F)
	}
	return int(cla & 0x03)
}
