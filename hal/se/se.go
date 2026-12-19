// Package se is the secure element: a chip beside the main processor that
// holds card applets (a transit purse, a bank card) and answers a reader
// through the NFC controller by itself, with the phone asleep or its
// system not running, and the apps' sessions to those applets in the shape
// of GlobalPlatform's Open Mobile API (a session to a reader, a logical
// channel to an applet by AID, APDUs through it), gated by the element's
// access rules as GlobalPlatform's Secure Element Access Control has them.
//
// Sim is the stand-in for the developer machine and QEMU: applets are Go
// values behind APDUs, installed by the system; no phone Kario runs on has
// an element it can reach yet (no eSE driver, no SWP to a SIM), and a real
// one is loaded by the card issuer's TSM under keys the phone never has.
package se

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/kario-os/kario/hal/nfc"
)

// Applet is a card application in the element.
type Applet interface {
	// Process answers one command: one of a reader's routed to the element
	// by the NFC controller (contactless), else one of an app's channel.
	// The SELECT that chose the applet comes first.
	Process(cmd []byte, contactless bool) []byte
}

// Rule is one access rule (SEAC's REF-AR-DO): app ("" every app) may or
// may not reach the applet aid (nil every applet), and may or may not
// have what the applet tells of a reader's transactions (EVT_TRANSACTION):
// NFC is the rule's NFC-AR-DO; without one (nil) the rule gives the
// events as it gives the applet, as SEAC has it. Of the rules that match,
// the most specific decides: the applet and the app, the applet and every
// app, every applet and the app, then every applet and every app; with
// none an app reaches nothing. Of rules as specific, a refusal wins; for
// the events, those with an NFC-AR-DO decide, else what they give the
// applet.
type Rule struct {
	AID   []byte `json:"aid,omitempty"`
	App   string `json:"app,omitempty"`
	Allow bool   `json:"allow"`
	NFC   *bool  `json:"nfc,omitempty"`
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

// Image is what an element holds: its stateful applets, its access rules
// and, with an issuer security domain, its GlobalPlatform registry.
type Image struct {
	Applets []AppletImage `json:"applets"`
	Rules   []Rule        `json:"rules"`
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

// Sim is a secure element in memory.
type Sim struct {
	name    string
	mu      sync.Mutex
	applets map[string]Applet
	rules   []Rule
	// open: the logical channels in use, by number (the element's, shared
	// by every session); selected: the applet a reader chose last, as
	// selectedAID.
	open        [MaxChannels + 1]*Channel
	selected    Applet
	selectedAID []byte
	// gp is the GlobalPlatform registry (gp.go); nil without an issuer
	// security domain. Its lock is taken before s.mu, never inside it.
	gp *card
}

// NewSim is an element called name, as Open Mobile API's readers are
// ("eSE1", "SIM1"), with no applets and no rules.
func NewSim(name string) *Sim {
	return &Sim{name: name, applets: map[string]Applet{}}
}

func (s *Sim) Name() string { return s.name }

func key(aid []byte) string { return strings.ToUpper(hex.EncodeToString(aid)) }

// Install puts applet a in the element as aid (nil takes it out, and ends
// the channels to it).
func (s *Sim) Install(aid []byte, a Applet) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(aid)
	if old := s.applets[k]; old != nil && old != a {
		for _, c := range s.open {
			if c != nil && c.applet == old {
				s.closeLocked(c)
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

// SetRules replaces the element's access rules; channels open stay open,
// the rules decide the next.
func (s *Sim) SetRules(rules []Rule) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rules = append([]Rule(nil), rules...)
}

// Applet is the applet installed as aid (nil for none).
func (s *Sim) Applet(aid []byte) Applet {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applets[key(aid)]
}

// Image is the element's stateful applets, by AID, and its rules.
func (s *Sim) Image() Image {
	s.mu.Lock()
	c := s.gp
	s.mu.Unlock()
	var g *GPImage
	if c != nil {
		g = c.image()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	im := Image{Applets: []AppletImage{}, Rules: append([]Rule{}, s.rules...), GP: g}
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
// security domain, and sets its rules. An applet of a kind not in kinds,
// or whose state does not read, is an error and is left out; the rest
// are restored.
func (s *Sim) Restore(im Image, kinds map[string]func(json.RawMessage) (Applet, error)) error {
	var errs []error
	s.mu.Lock()
	c := s.gp
	s.mu.Unlock()
	switch {
	case im.GP != nil && c == nil:
		errs = append(errs, errors.New("the image has security domains and the element no issuer security domain"))
	case im.GP != nil:
		if err := c.restore(*im.GP); err != nil {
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
	s.SetRules(im.Rules)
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
// security domains stay as they are.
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
	s.SetRules(im.Rules)
	return errors.Join(errs...)
}

// Allowed: the access rules let app reach the applet aid.
func (s *Sim) Allowed(app string, aid []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.allowed(app, aid)
}

// EventsAllowed: the access rules let app have what the applet aid tells
// of a reader's transactions (EVT_TRANSACTION; SEAC's NFC event access).
func (s *Sim) EventsAllowed(app string, aid []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, events := s.decide(app, aid)
	return events
}

func (s *Sim) allowed(app string, aid []byte) bool {
	allow, _ := s.decide(app, aid)
	return allow
}

// decide is what the rules give app of the applet aid: its channels
// (allow) and its transactions (events).
func (s *Sim) decide(app string, aid []byte) (allow, events bool) {
	best := -1
	var nfcAR *bool
	for _, r := range s.rules {
		if r.AID != nil && !bytes.Equal(r.AID, aid) || r.App != "" && r.App != app {
			continue
		}
		rank := 0
		if r.App != "" {
			rank = 1
		}
		if r.AID != nil {
			rank += 2
		}
		if rank < best {
			continue
		}
		if rank > best {
			best, allow, nfcAR = rank, true, nil
		}
		allow = allow && r.Allow
		nfcAR = mergeNFC(nfcAR, r.NFC)
	}
	return allow, eventsAllowed(nfcAR, allow)
}

// Contactless answers a reader's command routed to the element (the
// access rules are for apps; a reader reaches every applet): a SELECT by
// name chooses the applet, the commands after it go to that one until the
// next SELECT or Reset.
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

// Session is app's session to the element: its channels end with it.
type Session struct {
	s      *Sim
	app    string
	closed bool
}

// OpenSession opens a session for app (the identity the access rules
// name: the system passes the app's ID, never the app itself).
func (s *Sim) OpenSession(app string) *Session {
	return &Session{s: s, app: app}
}

// OpenLogicalChannel opens a logical channel to the applet aid, if the
// access rules let the session's app reach it, on the lowest number free,
// and returns it with the applet's answer to its SELECT.
func (ss *Session) OpenLogicalChannel(aid []byte) (*Channel, []byte, error) {
	s := ss.s
	s.mu.Lock()
	if ss.closed {
		s.mu.Unlock()
		return nil, nil, ErrClosed
	}
	if !s.allowed(ss.app, aid) {
		s.mu.Unlock()
		return nil, nil, ErrDenied
	}
	a := s.applets[key(aid)]
	if a == nil {
		s.mu.Unlock()
		return nil, nil, ErrNoApplet
	}
	n := 1
	for n <= MaxChannels && s.open[n] != nil {
		n++
	}
	if n > MaxChannels {
		s.mu.Unlock()
		return nil, nil, ErrNoChannel
	}
	c := &Channel{ss: ss, n: n, aid: append([]byte(nil), aid...), applet: a}
	s.open[n] = c
	s.mu.Unlock()
	sel := nfc.Select(aid)
	sel[0] = withChannel(sel[0], n)
	r := a.Process(sel, false)
	if sw := nfc.SW(r); !nfc.SWDone(sw) {
		c.Close()
		return nil, r, ErrNoApplet
	}
	return c, r, nil
}

// Close ends the session and every channel it opened.
func (ss *Session) Close() {
	s := ss.s
	s.mu.Lock()
	defer s.mu.Unlock()
	ss.closed = true
	for _, c := range s.open {
		if c != nil && c.ss == ss {
			s.closeLocked(c)
		}
	}
}

// Channel is a logical channel to one applet.
type Channel struct {
	ss     *Session
	n      int
	aid    []byte
	applet Applet
	closed bool
}

// Number is the channel's number in the element (1 to MaxChannels).
func (c *Channel) Number() int { return c.n }

// Transmit sends cmd to the channel's applet with the channel's number in
// its class byte, and returns the answer. As in Open Mobile API, an app
// cannot open or close channels nor choose another applet through it.
func (c *Channel) Transmit(cmd []byte) ([]byte, error) {
	s := c.ss.s
	s.mu.Lock()
	closed := c.closed
	s.mu.Unlock()
	switch {
	case closed:
		return nil, ErrClosed
	case len(cmd) < 4:
		return nil, errors.New("an APDU has at least 4 bytes")
	case cmd[1] == 0x70, cmd[1] == 0xA4 && cmd[2] == 0x04:
		return nil, ErrForbidden
	}
	out := append([]byte(nil), cmd...)
	out[0] = withChannel(out[0], c.n)
	return c.applet.Process(out, false), nil
}

// Close frees the channel's number.
func (c *Channel) Close() {
	s := c.ss.s
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeLocked(c)
}

func (s *Sim) closeLocked(c *Channel) {
	if !c.closed && s.open[c.n] == c {
		s.open[c.n] = nil
	}
	c.closed = true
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
