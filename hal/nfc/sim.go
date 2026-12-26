package nfc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
)

// Sim is a controller in memory, an observe-mode one: it reports the
// polling loop and answers as the identity the host presented last, from
// the loop after the host presents one; a field that comes while one is
// presented is answered at once, as a controller answers on its own. Tap
// holds the phone to a simulated reader, Hold puts a card on the phone for
// reader mode.
type Sim struct {
	ev   chan Event
	mu   sync.Mutex
	id   *Identity
	held *Tag
	// applet answers the held card's commands; read is the card Read
	// returned last, while it is activated for Exchange.
	applet  Applet
	read    *Tag
	waiting chan []byte
	busy    bool
	tags    bool
	// elements are the secure elements behind the controller, in order
	// (Info().Elements).
	elements []simElement
	power    PowerState
	// maxRouting, powerOff, batteryOff: SetMaxRouting, SetPowerOff.
	maxRouting           int
	powerOff, batteryOff bool
}

type simElement struct {
	name string
	e    OffHost
}

// element is the element called name ("" the first), nil without one.
func element(els []simElement, name string) *simElement {
	for i := range els {
		if name == "" || els[i].name == name {
			return &els[i]
		}
	}
	return nil
}

// Applet is a simulated card's application: what it answers each command
// of a reader-mode session (APDUs for ISO-DEP, raw frames for a Type 2
// tag).
type Applet interface {
	Answer(cmd []byte) []byte
}

func NewSim() *Sim { return &Sim{ev: make(chan Event, 256)} }

func (s *Sim) Events() <-chan Event { return s.ev }

func (s *Sim) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	info := Info{Name: "simulated controller", Observe: true, Simulated: true, Tags: s.tags, SE: len(s.elements) > 0,
		MaxRouting: s.maxRouting, PowerOff: s.powerOff, BatteryOff: s.batteryOff}
	for _, el := range s.elements {
		info.Elements = append(info.Elements, el.name)
	}
	return info
}

// SetTags turns phone-nfcd's looking for tags on (Info().Tags), off by
// default: the simulated cards held for the cards app's reader would show
// as tags.
func (s *Sim) SetTags(on bool) {
	s.mu.Lock()
	s.tags = on
	s.mu.Unlock()
}

func (s *Sim) Close() error { return nil }

// SetSE puts a secure element behind the controller as ESE1 (nil takes
// it away).
func (s *Sim) SetSE(e OffHost) { s.SetElement(ESE1, e) }

// SetElement puts the secure element e behind the controller as name: in
// place of the one called so, else after the others (nil takes it away).
func (s *Sim) SetElement(name string, e OffHost) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.elements, func(el simElement) bool { return el.name == name })
	switch {
	case e == nil && i >= 0:
		s.elements = slices.Delete(slices.Clone(s.elements), i, i+1)
	case e == nil:
	case i >= 0:
		s.elements = slices.Clone(s.elements)
		s.elements[i].e = e
	default:
		s.elements = append(slices.Clone(s.elements), simElement{name, e})
	}
}

// SetPowerState: the routes to the secure element apply in this state
// from the next SELECT on, as on NCI 2.0.
func (s *Sim) SetPowerState(p PowerState) error {
	s.mu.Lock()
	s.power = p
	s.mu.Unlock()
	return nil
}

// SetMaxRouting: the controller holds n bytes of routing table, as a
// real one says in CORE_INIT_RSP (Info().MaxRouting); 0, the default,
// keeps no limit.
func (s *Sim) SetMaxRouting(n int) {
	s.mu.Lock()
	s.maxRouting = n
	s.mu.Unlock()
}

// SetPowerOff: the controller routes readers to its elements with the
// phone switched off, with its battery flat (Info().PowerOff,
// BatteryOff), as a real one says in CORE_INIT_RSP; neither by default.
// The simulated phone is never off: those states of a route change no tap.
func (s *Sim) SetPowerOff(off, battery bool) {
	s.mu.Lock()
	s.powerOff, s.batteryOff = off, battery
	s.mu.Unlock()
}

// Present refuses AIDs and routes to an element the controller does not
// have, and a routing table bigger than SetMaxRouting's.
func (s *Sim) Present(id *Identity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != nil {
		for _, a := range id.SE {
			if element(s.elements, a.SE) == nil {
				return ErrNoSE
			}
		}
		for _, r := range id.Routes {
			if element(s.elements, r.SE) == nil {
				return ErrNoSE
			}
		}
		if s.maxRouting > 0 && RoutingSize(id) > s.maxRouting {
			return ErrRoutingFull
		}
	}
	s.id = clone(id)
	return nil
}

func clone(id *Identity) *Identity {
	if id == nil {
		return nil
	}
	c := &Identity{UID: append([]byte(nil), id.UID...), HCE: id.HCE}
	for _, a := range id.AIDs {
		c.AIDs = append(c.AIDs, append([]byte(nil), a...))
	}
	for _, a := range id.SE {
		c.SE = append(c.SE, OffHostAID{AID: append([]byte(nil), a.AID...), Powers: a.Powers, SE: a.SE})
	}
	c.Routes = slices.Clone(id.Routes)
	return c
}

func (s *Sim) Respond(apdu []byte) error {
	s.mu.Lock()
	ch := s.waiting
	s.waiting = nil
	s.mu.Unlock()
	if ch == nil {
		return errors.New("no command is waiting for an answer")
	}
	ch <- append([]byte(nil), apdu...)
	return nil
}

// Hold puts a card on the back of the phone (nil takes it away).
func (s *Sim) Hold(t *Tag) { s.HoldApplet(t, nil) }

// HoldApplet puts a smart card on the phone whose commands a answers.
func (s *Sim) HoldApplet(t *Tag, a Applet) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.read = nil
	if t == nil {
		s.held, s.applet = nil, nil
		return
	}
	c := *t
	c.UID = append([]byte(nil), t.UID...)
	s.held, s.applet = &c, a
}

func (s *Sim) Read(ctx context.Context) (Tag, error) {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		s.mu.Lock()
		t := s.held
		if t != nil {
			s.read = t
		}
		s.mu.Unlock()
		if t != nil {
			return *t, nil
		}
		select {
		case <-ctx.Done():
			return Tag{}, ErrNoCard
		case <-tick.C:
		}
	}
}

func (s *Sim) Exchange(cmd []byte) ([]byte, error) {
	s.mu.Lock()
	t, a := s.read, s.applet
	ok := t != nil && t == s.held
	s.mu.Unlock()
	switch {
	case !ok:
		return nil, ErrLost
	case !t.ISODep && a == nil:
		return nil, ErrNotISODep
	case a == nil:
		return append([]byte(nil), SWUnknown...), nil
	}
	return a.Answer(append([]byte(nil), cmd...)), nil
}

// Type2Tag is a simulated NFC Forum Type 2 tag (an NTAG213: 4-byte
// pages, 144 bytes of data area) holding an NDEF message; it answers
// READ, a NAK (0x0) to anything else. Held with SAK 0x00.
type Type2Tag struct{ mem []byte }

// NewType2Tag is the tag with uid (7 bytes) that holds msg, at most 140
// bytes.
func NewType2Tag(uid, msg []byte) Type2Tag {
	mem := make([]byte, 45*4)
	copy(mem, uid[:min(3, len(uid))])
	if len(uid) > 3 {
		copy(mem[4:8], uid[3:])
	}
	copy(mem[12:16], []byte{0xE1, 0x10, 0x12, 0x00})
	tlv := append(append([]byte{0x03, byte(len(msg))}, msg...), 0xFE)
	copy(mem[16:160], tlv)
	return Type2Tag{mem: mem}
}

func (t Type2Tag) Answer(cmd []byte) []byte {
	pages := len(t.mem) / 4
	if len(cmd) != 2 || cmd[0] != 0x30 || int(cmd[1]) >= pages {
		return []byte{0x00}
	}
	out := make([]byte, 0, 16)
	for p := int(cmd[1]); len(out) < 16; p = (p + 1) % pages {
		out = append(out, t.mem[p*4:p*4+4]...)
	}
	return out
}

// Type4Tag is a simulated Type 4 tag: an ISO-DEP card with the NDEF
// application, its capability container (E103) and its NDEF file (E104).
type Type4Tag struct {
	NDEF []byte
	mu   sync.Mutex
	app  bool
	file []byte
}

func (t *Type4Tag) Answer(cmd []byte) []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	if aid := SelectAID(cmd); aid != nil {
		t.app, t.file = bytes.Equal(aid, ndefAID), nil
		if t.app {
			return clip(SWOK)
		}
		return clip(SWNotFound)
	}
	switch {
	case len(cmd) == 7 && bytes.Equal(cmd[:5], []byte{0x00, 0xA4, 0x00, 0x0C, 0x02}) && t.app:
		switch fid := binary.BigEndian.Uint16(cmd[5:]); fid {
		case 0xE103:
			t.file = []byte{0x00, 0x0F, 0x20, 0x00, 0x3B, 0x00, 0x34, 0x04, 0x06, 0xE1, 0x04, 0x08, 0x00, 0x00, 0xFF}
		case 0xE104:
			t.file = binary.BigEndian.AppendUint16(nil, uint16(len(t.NDEF)))
			t.file = append(t.file, t.NDEF...)
		default:
			t.file = nil
			return clip(SWNotFound)
		}
		return clip(SWOK)
	case len(cmd) == 5 && cmd[0] == 0x00 && cmd[1] == 0xB0 && t.file != nil:
		off, n := int(binary.BigEndian.Uint16(cmd[2:])), int(cmd[4])
		if off > len(t.file) {
			return []byte{0x6B, 0x00}
		}
		return append(clip(t.file[off:min(off+n, len(t.file))]), SWOK...)
	}
	return []byte{0x6D, 0x00}
}

func (s *Sim) Release() {
	s.mu.Lock()
	s.read = nil
	s.mu.Unlock()
}

// TransitApplet is a transit card of the simplified flow below (AID,
// SELECT, GET BALANCE), a physical card to read the balance of.
type TransitApplet struct {
	AID     []byte
	Balance int
}

func (t TransitApplet) Answer(cmd []byte) []byte {
	if aid := SelectAID(cmd); aid != nil {
		if bytes.Equal(aid, t.AID) {
			return append([]byte(nil), SWOK...)
		}
		return append([]byte(nil), SWNotFound...)
	}
	if bytes.Equal(cmd, GetBalance) {
		return append(binary.BigEndian.AppendUint32(nil, uint32(t.Balance)), SWOK...)
	}
	return []byte{0x6D, 0x00}
}

func (s *Sim) emit(e Event) { s.ev <- e }

// TapResult is how a tap went, as the reader saw it.
type TapResult struct {
	OK     bool   `json:"ok"`
	Note   string `json:"note"`
	UID    []byte `json:"uid,omitempty"`
	ISODep bool   `json:"iso_dep"`
	Loops  int    `json:"loops"`
}

// Polling loops a reader runs before it gives up, and the gap between two.
const (
	simLoops   = 10
	simLoopGap = 60 * time.Millisecond
)

// Tap holds the phone to r until the reader is done: every command waits
// at most patience for the host's answer, as a reader's frame waiting
// time (with the controller's waiting time extensions) would.
func (s *Sim) Tap(r Reader, patience time.Duration) TapResult {
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return TapResult{Note: "another reader is in the field"}
	}
	s.busy = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy = false
		s.mu.Unlock()
	}()
	s.emit(Event{Type: EventField, On: true})
	defer s.emit(Event{Type: EventField, On: false})
	var id *Identity
	loops := 0
	for ; loops < simLoops && id == nil; loops++ {
		for _, f := range r.Loop() {
			s.emit(Event{Type: EventFrame, Frame: f})
		}
		end := time.Now().Add(simLoopGap)
		for id == nil && time.Now().Before(end) {
			time.Sleep(5 * time.Millisecond)
			s.mu.Lock()
			id = clone(s.id)
			s.mu.Unlock()
		}
	}
	if id == nil {
		return TapResult{Note: "no card answered", Loops: loops}
	}
	s.mu.Lock()
	els := s.elements
	s.mu.Unlock()
	for _, el := range els {
		defer el.e.Reset()
	}
	l := &simLink{s: s, id: id, uid: id.UID, patience: patience, els: els}
	if len(l.uid) == 0 {
		l.uid = RandomUID()
	}
	if slices.ContainsFunc(r.Loop(), func(f PollingFrame) bool { return f.Type == FrameA }) {
		l.activate()
	}
	ok, note := r.Talk(l)
	return TapResult{OK: ok, Note: note, UID: l.uid, ISODep: l.ISODep(), Loops: loops}
}

// simLink is a tap's card side, els the elements behind the controller;
// the reader's commands go to the element offHost, else to the host
// (host) or nowhere, as the AID selected last or, before any, the routes
// sent its first command (routed). A FeliCa reader's go to the element
// that answered its poll (felica).
type simLink struct {
	s        *Sim
	id       *Identity
	uid      []byte
	patience time.Duration
	els      []simElement
	offHost  *simElement
	host     bool
	routed   bool
	felica   *simElement
}

func (l *simLink) activate() {
	l.s.emit(Event{Type: EventActivated, ISODep: l.ISODep(), UID: append([]byte(nil), l.uid...)})
}

func (l *simLink) UID() []byte { return l.uid }
func (l *simLink) ISODep() bool {
	return l.id.HCE || len(l.els) > 0 && (len(l.id.SE) > 0 || l.id.route(MatchISODep) != nil)
}
func (l *simLink) Halt()   { l.s.emit(Event{Type: EventDeactivated, Sleep: true}) }
func (l *simLink) Repoll() { l.activate() }

// route is where a command goes in the power state p, as a controller
// matches its routing table (the simulated readers but FeliCaReader
// activate the card on NFC-A): the SELECT of aid by the AID entries (an
// element's in a state of its route; then the host's), anything else (and
// an AID with no entry) by the protocol entries (ISO-DEP: an element's
// route, else with HCE the host's), then the technology entries (NFC-A's
// route); neither an element nor the host: nowhere. by is the route that
// sent it to an element, 0 for an AID's.
func (l *simLink) route(aid []byte, p PowerState) (el *simElement, host bool, by Match) {
	if aid != nil {
		if i := slices.IndexFunc(l.id.SE, func(a OffHostAID) bool { return bytes.Equal(a.AID, aid) && a.Powers.Has(p) }); i >= 0 {
			if el = element(l.els, l.id.SE[i].SE); el != nil {
				return el, false, 0
			}
		}
		if l.id.HCE && slices.ContainsFunc(l.id.AIDs, func(a []byte) bool { return bytes.Equal(a, aid) }) {
			return nil, true, 0
		}
	}
	switch r := l.id.route(MatchISODep); {
	case !l.ISODep():
	case r != nil && r.Powers.Has(p):
		return element(l.els, r.SE), false, MatchISODep
	case r == nil && l.id.HCE:
		return nil, true, 0
	}
	if r := l.id.route(MatchNFCA); r != nil && r.Powers.Has(p) {
		return element(l.els, r.SE), false, MatchNFCA
	}
	return nil, false, 0
}

func (s *Sim) powerNow() PowerState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.power
}

// Transceive routes as a controller does (route), in the power state now:
// the SELECT of an AID, and every command until the next SELECT, to where
// it is routed; a reader that selects none, by its first command. An
// element answers by itself (what its applet tells, Transactor, goes on to
// the host; no answer is a mute card); the host is told of each SELECT an
// element got, and of a reader a route sent there before any
// (EventOffHost). The host answers AIDs it has no card for. Nowhere: an
// ISO-DEP reader's command is not found, a reader's NFC-A frame gets no
// answer.
func (l *simLink) Transceive(cmd []byte) ([]byte, error) {
	aid := SelectAID(cmd)
	if !l.ISODep() {
		aid = nil
	}
	if aid != nil || !l.routed {
		var by Match
		l.offHost, l.host, by = l.route(aid, l.s.powerNow())
		l.routed = true
		switch {
		case l.offHost != nil && aid != nil:
			l.s.emit(Event{Type: EventOffHost, AID: append([]byte(nil), aid...), SE: l.offHost.name})
		case l.offHost != nil:
			l.s.emit(Event{Type: EventOffHost, Match: by, SE: l.offHost.name})
		}
	}
	switch {
	case l.offHost != nil:
		r := l.offHost.e.Contactless(cmd)
		if t, ok := l.offHost.e.(Transactor); ok {
			if aid, data := t.Transaction(); aid != nil {
				l.s.emit(Event{Type: EventTransaction, SE: l.offHost.name, AID: aid, Data: data})
			}
		}
		return answered(r)
	case !l.host && l.ISODep():
		return append([]byte(nil), SWNotFound...), nil
	case !l.host:
		return nil, ErrNotISODep
	}
	ch := make(chan []byte, 1)
	l.s.mu.Lock()
	l.s.waiting = ch
	l.s.mu.Unlock()
	l.s.emit(Event{Type: EventAPDU, APDU: append([]byte(nil), cmd...)})
	select {
	case r := <-ch:
		return r, nil
	case <-time.After(l.patience):
		l.s.mu.Lock()
		if l.s.waiting == ch {
			l.s.waiting = nil
		}
		l.s.mu.Unlock()
		return nil, ErrLost
	}
}

// Frame is an NFC-A frame of a reader that never asks for ISO-DEP (a
// MIFARE Classic reader's commands): only the technology entries route
// it, NFC-A's route in the power state now, from the first frame on (told
// as EventOffHost); the host answers none.
func (l *simLink) Frame(cmd []byte) ([]byte, error) {
	if !l.routed {
		l.routed = true
		if r := l.id.route(MatchNFCA); r != nil && r.Powers.Has(l.s.powerNow()) {
			if l.offHost = element(l.els, r.SE); l.offHost != nil {
				l.s.emit(Event{Type: EventOffHost, Match: MatchNFCA, SE: l.offHost.name})
			}
		}
	}
	if l.offHost == nil {
		return nil, ErrNotISODep
	}
	return answered(l.offHost.e.Contactless(cmd))
}

// answered is an element's answer; none is a mute card, whose reader
// gives up when its frame wait runs out.
func answered(r []byte) ([]byte, error) {
	if r == nil {
		return nil, ErrLost
	}
	return r, nil
}

// PollF answers a FeliCa reader's poll for sc by the system code entries
// alone: the element sc's route sends it to, in the power state now,
// answers with its IDm (told as EventOffHost) and takes the commands that
// follow. The host emulates no FeliCa card: without that route nothing
// answers, and the host hears of no activation either way.
func (l *simLink) PollF(sc uint16) []byte {
	r := l.id.systemCode(sc)
	if r == nil || !r.Powers.Has(l.s.powerNow()) {
		return nil
	}
	if l.felica = element(l.els, r.SE); l.felica == nil {
		return nil
	}
	l.s.emit(Event{Type: EventOffHost, Match: MatchFeliCa, SE: l.felica.name})
	return l.felica.idm()
}

func (l *simLink) FrameF(cmd []byte) ([]byte, error) {
	if l.felica == nil {
		return nil, ErrNoCard
	}
	return answered(l.felica.e.Contactless(cmd))
}

// idm is the element's FeliCa IDm, the same at every tap, as a chip's.
func (el *simElement) idm() []byte {
	sum := sha256.Sum256([]byte("IDm " + el.name))
	return sum[:8]
}

// Link is the reader's side of a card in its field.
type Link interface {
	UID() []byte
	ISODep() bool
	Transceive(cmd []byte) ([]byte, error)
	// Frame sends an NFC-A frame without asking for ISO-DEP.
	Frame(cmd []byte) ([]byte, error)
	// PollF polls NFC-F for the FeliCa system code sc (SENSF_REQ): the
	// IDm of the card that answers, nil when none does.
	PollF(sc uint16) []byte
	// FrameF sends a FeliCa command to the card PollF found.
	FrameF(cmd []byte) ([]byte, error)
	// Halt puts the card to sleep (HLTA, or DESELECT for ISO-DEP): done.
	Halt()
	// Repoll polls again, and the card answers again: what a reader does
	// with a card it refused.
	Repoll()
}

// Reader is a simulated reader: the polling loop it sends (the same at
// every tap: its signature) and what it does with a card.
type Reader interface {
	Loop() []PollingFrame
	Talk(c Link) (ok bool, note string)
}

// What a reader says it is in its vendor frame. The simulated readers put
// "KP", one of these and an id of their own in their loop, the way
// Apple's ECP frames tell an iPhone (in Apple's format) whether a reader
// is a transit gate, a door or a payment terminal.
const (
	HintTransit byte = 1
	HintAccess  byte = 2
	HintPayment byte = 3
)

// ReaderFrame is the vendor frame of a simulated reader called name.
func ReaderFrame(hint byte, name string) PollingFrame {
	sum := sha256.Sum256([]byte(name))
	return PollingFrame{Type: FrameCustom, Data: append([]byte{'K', 'P', hint}, sum[:4]...)}
}

// ReaderHint is what kind of reader a frame names (0 when it is not a
// simulated reader's).
func ReaderHint(f PollingFrame) byte {
	if f.Type != FrameCustom || len(f.Data) < 3 || f.Data[0] != 'K' || f.Data[1] != 'P' {
		return 0
	}
	return f.Data[2]
}

func loop(hint byte, name string, techs ...FrameType) []PollingFrame {
	out := []PollingFrame{{Type: FrameOn}}
	for _, t := range techs {
		out = append(out, PollingFrame{Type: t})
	}
	return append(out, ReaderFrame(hint, name), PollingFrame{Type: FrameOff})
}

// DoorReader opens for the UIDs it accepts (a UID card system: the
// reader checks the card's UID and nothing else). It halts a card it
// accepts and polls a refused one again.
type DoorReader struct {
	Name   string
	Accept [][]byte
}

func (d DoorReader) Loop() []PollingFrame { return loop(HintAccess, d.Name, FrameA) }

func (d DoorReader) Talk(c Link) (bool, string) {
	for _, u := range d.Accept {
		if bytes.Equal(u, c.UID()) {
			c.Halt()
			return true, "door open"
		}
	}
	c.Repoll()
	return false, fmt.Sprintf("access denied (UID %X)", c.UID())
}

// NativeReader reads a card by a command of its own, selecting no AID:
// an NFC-A frame, never asking for ISO-DEP (a MIFARE Classic reader;
// Frame), or with ISO an ISO-DEP command (a DESFire reader). It opens
// for the UIDs it accepts, as a door does, else for a card answering Cmd
// with Want, and halts that card; its polling loop tells nothing of it.
type NativeReader struct {
	ISO       bool
	Cmd, Want []byte
	Accept    [][]byte
}

func (r NativeReader) Loop() []PollingFrame {
	return []PollingFrame{{Type: FrameOn}, {Type: FrameA}, {Type: FrameOff}}
}

func (r NativeReader) Talk(c Link) (bool, string) {
	for _, u := range r.Accept {
		if bytes.Equal(u, c.UID()) {
			c.Halt()
			return true, "open"
		}
	}
	send := c.Frame
	if r.ISO {
		if !c.ISODep() {
			c.Repoll()
			return false, "not an ISO-DEP card"
		}
		send = c.Transceive
	}
	got, err := send(r.Cmd)
	if err != nil || !bytes.Equal(got, r.Want) {
		return false, fmt.Sprintf("answered % X (%v)", got, err)
	}
	c.Halt()
	return true, "read"
}

// FeliCaReader polls NFC-F for SystemCode, never NFC-A (a FeliCa transit
// gate's or campus reader's), and sends the card that answers one
// command: Cmd is its code and what follows the IDm (Read Without
// Encryption: 06, the services, the blocks), framed with the length and
// the IDm the card answered with. It opens for a card answering Want;
// its polling loop tells nothing of it.
type FeliCaReader struct {
	SystemCode uint16
	Cmd, Want  []byte
}

func (r FeliCaReader) Loop() []PollingFrame {
	return []PollingFrame{{Type: FrameOn}, {Type: FrameF}, {Type: FrameOff}}
}

func (r FeliCaReader) Talk(c Link) (bool, string) {
	idm := c.PollF(r.SystemCode)
	if idm == nil {
		return false, fmt.Sprintf("no card for system code %04X", r.SystemCode)
	}
	frame := append([]byte{byte(1 + len(idm) + len(r.Cmd))}, r.Cmd...)
	got, err := c.FrameF(slices.Insert(frame, min(2, len(frame)), idm...))
	if err != nil || !bytes.Equal(got, r.Want) {
		return false, fmt.Sprintf("answered % X (%v)", got, err)
	}
	return true, "read"
}

// ScriptStep is a command of a ScriptReader and the answer it wants
// (Wanted; "" any).
type ScriptStep struct {
	Cmd  []byte
	Want string
}

// ScriptReader is a till running an exchange a test wrote: it sends Steps
// in order, the first a SELECT by AID, each once the card answered the one
// before, and stops at the first answer its step does not want; a card
// that answered every step as wanted it halts. Answers are the card's
// answers as they came. Its polling loop, NFC-A and NFC-B, tells nothing
// of it, so the phone answers it as a reader of no known kind.
type ScriptReader struct {
	Steps   []ScriptStep
	Answers [][]byte
}

func (r *ScriptReader) Loop() []PollingFrame {
	return []PollingFrame{{Type: FrameOn}, {Type: FrameA}, {Type: FrameB}, {Type: FrameOff}}
}

func (r *ScriptReader) Talk(c Link) (bool, string) {
	r.Answers = nil
	if !c.ISODep() {
		c.Repoll()
		return false, "not an ISO-DEP card"
	}
	for i, s := range r.Steps {
		got, err := c.Transceive(s.Cmd)
		if err != nil {
			return false, err.Error()
		}
		r.Answers = append(r.Answers, got)
		if !Wanted(s.Want, got) {
			return false, fmt.Sprintf("step %d answered %X, not %s", i+1, got, s.Want)
		}
	}
	c.Halt()
	return true, fmt.Sprintf("%d commands answered as wanted", len(r.Steps))
}

// CheckWant: want is an answer a ScriptStep may want: four hex digits, the
// answer's status word (whatever data comes before it), or a pattern of
// the whole answer in hex digits, . any one digit and * any run of them.
func CheckWant(want string) error {
	if strings.ContainsFunc(want, func(r rune) bool { return !strings.ContainsRune("0123456789ABCDEFabcdef.*", r) }) {
		return fmt.Errorf("want %q: hex digits, . and *", want)
	}
	return nil
}

// Wanted: answer is what want (CheckWant) asks for; "" asks for nothing.
func Wanted(want string, answer []byte) bool {
	got, want := hex.EncodeToString(answer), strings.ToLower(want)
	if want == "" {
		return true
	}
	if _, err := hex.DecodeString(want); err == nil && len(want) == 4 {
		return len(answer) >= 2 && strings.HasSuffix(got, want)
	}
	ok, err := path.Match(strings.ReplaceAll(want, ".", "?"), got)
	return ok && err == nil
}

// The transit gate's commands, a simplified flow of our own (no keys, no
// MACs, not an operator's): SELECT the card's AID, GET BALANCE, DEBIT.
// Amounts are 4-byte big-endian cents.
var GetBalance = []byte{0x80, 0x5C, 0x00, 0x02, 0x04}

func Debit(fare int, terminal uint32) []byte {
	cmd := []byte{0x80, 0x54, 0x01, 0x00, 0x08}
	cmd = binary.BigEndian.AppendUint32(cmd, uint32(fare))
	cmd = binary.BigEndian.AppendUint32(cmd, terminal)
	return append(cmd, 0x04)
}

// Purchase is the payment terminal's one command after the selects (ours,
// not EMV's): the amount and the terminal; the card answers with an
// 8-byte cryptogram.
func Purchase(amount int, terminal uint32) []byte {
	cmd := []byte{0x80, 0x70, 0x00, 0x00, 0x08}
	cmd = binary.BigEndian.AppendUint32(cmd, uint32(amount))
	cmd = binary.BigEndian.AppendUint32(cmd, terminal)
	return append(cmd, 0x08)
}

func terminalID(name string) uint32 {
	sum := sha256.Sum256([]byte(name))
	return binary.BigEndian.Uint32(sum[:4])
}

// TransitGate debits Fare from the card with AID.
type TransitGate struct {
	Name string
	AID  []byte
	Fare int
}

func (g TransitGate) Loop() []PollingFrame { return loop(HintTransit, g.Name, FrameA, FrameB) }

func (g TransitGate) Talk(c Link) (bool, string) {
	if !c.ISODep() {
		c.Repoll()
		return false, "not a transit card"
	}
	r, err := c.Transceive(Select(g.AID))
	switch {
	case err != nil:
		return false, err.Error()
	case SW(r) != 0x9000:
		return false, fmt.Sprintf("card not supported (%04X)", SW(r))
	}
	r, err = c.Transceive(GetBalance)
	switch {
	case err != nil:
		return false, err.Error()
	case SW(r) != 0x9000 || len(r) != 6:
		return false, fmt.Sprintf("no balance (%04X)", SW(r))
	}
	r, err = c.Transceive(Debit(g.Fare, terminalID(g.Name)))
	switch {
	case err != nil:
		return false, err.Error()
	case SW(r) == 0x9401:
		return false, "insufficient balance"
	case SW(r) != 0x9000 || len(r) != 6:
		return false, fmt.Sprintf("debit refused (%04X)", SW(r))
	}
	c.Halt()
	return true, fmt.Sprintf("balance %d", binary.BigEndian.Uint32(r))
}

// PaymentTerminal charges Amount to a card that lists AID in its PPSE.
type PaymentTerminal struct {
	Name   string
	AID    []byte
	Amount int
}

func (p PaymentTerminal) Loop() []PollingFrame { return loop(HintPayment, p.Name, FrameA, FrameB) }

func (p PaymentTerminal) Talk(c Link) (bool, string) {
	if !c.ISODep() {
		c.Repoll()
		return false, "not a payment card"
	}
	ppse, _ := hex.DecodeString(ppseHex)
	r, err := c.Transceive(Select(ppse))
	switch {
	case err != nil:
		return false, err.Error()
	case SW(r) != 0x9000:
		return false, fmt.Sprintf("no payment application (%04X)", SW(r))
	}
	listed := false
	for _, aid := range TLVFind(r[:len(r)-2], 0x4F) {
		listed = listed || bytes.Equal(aid, p.AID)
	}
	if !listed {
		return false, "card not supported"
	}
	r, err = c.Transceive(Select(p.AID))
	switch {
	case err != nil:
		return false, err.Error()
	case SW(r) != 0x9000:
		return false, fmt.Sprintf("card not supported (%04X)", SW(r))
	}
	r, err = c.Transceive(Purchase(p.Amount, terminalID(p.Name)))
	switch {
	case err != nil:
		return false, err.Error()
	case SW(r) != 0x9000 || len(r) != 10:
		return false, fmt.Sprintf("declined (%04X)", SW(r))
	}
	c.Halt()
	return true, fmt.Sprintf("approved %d", p.Amount)
}

const ppseHex = "325041592E5359532E4444463031"

// TLVFind is every value of a BER-TLV tag (one or two bytes) inside data,
// constructed tags searched too.
func TLVFind(data []byte, tag uint16) [][]byte {
	var out [][]byte
	for len(data) > 0 {
		t := uint16(data[0])
		constructed := data[0]&0x20 != 0
		i := 1
		if data[0]&0x1F == 0x1F {
			if len(data) < 2 {
				return out
			}
			t, i = t<<8|uint16(data[1]), 2
		}
		if i >= len(data) {
			return out
		}
		n := int(data[i])
		i++
		if n == 0x81 && i < len(data) {
			n, i = int(data[i]), i+1
		}
		if i+n > len(data) {
			return out
		}
		v := data[i : i+n]
		if t == tag {
			out = append(out, v)
		}
		if constructed {
			out = append(out, TLVFind(v, tag)...)
		}
		data = data[i+n:]
	}
	return out
}
