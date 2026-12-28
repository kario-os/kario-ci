// Package nfc is the NFC controller under phone-nfcd: card emulation (the
// phone answers a reader as a card), reader mode (the phone reads a card
// held to it) and Android 15's observe mode (the controller reports the
// reader's polling loop and stays silent until the host says what to
// answer as, so the phone can pick the card for that reader).
//
// The phone answers as one identity at a time: a UID card (ISO 14443-3A
// with a fixed UID, how Chinese phone wallets copy an unencrypted door
// card) or host card emulation (ISO-DEP, ISO 14443-4, with a random UID:
// the reader's SELECT AID and every command after it reach the host).
//
// Backends: Sim, for the developer machine and QEMU, with simulated
// readers and cards; NCI, the shape of a real controller (NXP SN220 /
// PN7160 / PN553 class) on a raw NCI device; Kernel, a controller of the
// kernel's NFC subsystem (mainline's drivers, the OnePlus 6T's PN553),
// reader mode only. Neither of the last two has run on hardware yet.
package nfc

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
)

// Controller is an NFC controller.
type Controller interface {
	// Events are what happens in the field, in order.
	Events() <-chan Event
	// Present is what the phone answers a reader as from now on; nil
	// answers nothing (with observe mode the polling loop is still
	// reported). An identity whose routing table is bigger than
	// Info.MaxRouting is refused (ErrRoutingFull) before the controller
	// hears of it; the one before goes on answering.
	Present(id *Identity) error
	// Respond answers the reader's last command (EventAPDU).
	Respond(apdu []byte) error
	// Read polls for a card held to the phone (reader mode) until one
	// answers or ctx ends (ErrNoCard).
	Read(ctx context.Context) (Tag, error)
	Info() Info
	Close() error
}

// Exchanger is a controller that keeps a card it read activated for
// commands, as Android's IsoDep and Core NFC's NFCISO7816Tag do: an app's
// reader session, and reading a tag's NDEF message. A command is an APDU
// to an ISO-DEP card, a raw frame (a Type 2 tag's READ) to another, whose
// 4-bit ACK or NACK is one octet. Sim, Kernel and NCI are ones; NCI keeps
// ISO-DEP cards and Type 2 tags only (a command to another card is
// ErrNotISODep).
type Exchanger interface {
	// Exchange sends a command to the card read last and returns its
	// response; ErrLost once that card is gone.
	Exchange(cmd []byte) ([]byte, error)
	// Release deactivates the card.
	Release()
}

// TagWatcher is a controller that looks for tags without stopping card
// emulation, as Android does while the phone is in use (NCI): from
// WatchTags(true) to WatchTags(false) one discovery polls for cards and
// listens as Present said, Read waits for a card it finds, and a card
// let go (by Read, or by Release) goes back to that discovery. Without
// it Read is reader mode: the phone may answer no reader until Read is
// done, or until Release for a card it kept.
type TagWatcher interface {
	WatchTags(on bool) error
}

type Info struct {
	Name string
	// Observe: the controller reports polling loops before answering.
	Observe   bool
	Simulated bool
	// ReadOnly: the controller only reads cards, Present of an identity
	// fails (the kernel's NFC subsystem has no card emulation).
	ReadOnly bool
	// Tags: phone-nfcd looks for tags while the phone is in use and shows
	// what they hold, as Android's tag dispatch does (through TagWatcher
	// where the controller is one); on Sim, SetTags.
	Tags bool
	// SE: secure elements are behind the controller, Identity.SE reaches
	// them. Elements names them as Open Mobile API names its readers
	// (ESE1; SIM1, a SIM the controller reaches over SWP), the first the
	// one an OffHostAID that names none goes to (Sim: SetSE, SetElement;
	// NCI: the NFCEEs it discovered and enabled).
	SE       bool
	Elements []string
	// MaxRouting: the most bytes of routing table the controller holds
	// (NCI's Max Routing Table Size, in CORE_INIT_RSP; RoutingSize is an
	// identity's), 0 where it said none and no limit is kept (Sim:
	// SetMaxRouting).
	MaxRouting int
	// PowerOff, BatteryOff: the controller routes readers to its secure
	// elements by itself with the phone switched off, and with its battery
	// too flat to run the phone (NCI's NFCC Features, in CORE_INIT_RSP;
	// Sim: SetPowerOff), so a route may carry those states (OffPowers).
	// SubStates: it says it knows NCI 2.0's switched-on sub-states.
	PowerOff, BatteryOff, SubStates bool
}

// OffPowers is what of the phone switched off and its battery off a route
// to a secure element may carry on this controller.
func (i Info) OffPowers() Powers {
	var ps Powers
	if i.PowerOff {
		ps |= PowerSwitchedOff
	}
	if i.BatteryOff {
		ps |= PowerBatteryOff
	}
	return ps
}

// The secure elements' names, as Open Mobile API names its readers: the
// embedded one, and the SIMs the controller reaches over SWP.
const (
	ESE1 = "eSE1"
	SIM1 = "SIM1"
	SIM2 = "SIM2"
)

// Identity is what the phone answers as: a UID card (UID set: SAK 0x08,
// no ISO-DEP) or, with HCE, ISO-DEP with a random UID; both at once, a
// fixed UID with ISO-DEP, is a dual-interface card (a reader that reads
// UIDs reads it, one that speaks ISO-DEP reaches the host). AIDs is the
// routing table a real controller gets for HCE; whatever the reader
// selects reaches the host, which answers unknown AIDs itself. SE are
// AIDs the controller routes to a secure element instead (Android's
// off-host services): the SELECT of one and every command after it go to
// the element, which answers by itself; the host hears nothing of them.
// Routes send a reader that selects no AID to an element.
type Identity struct {
	UID    []byte
	HCE    bool
	AIDs   [][]byte
	SE     []OffHostAID
	Routes []OffHostRoute
}

// OffHostRoute sends what a reader does without the SELECT of a routed
// AID to the secure element SE (one of Info.Elements, "" the first) in
// the power states Powers, by what it speaks (Match): NFC-A frames (a
// MIFARE Classic-like card), ISO-DEP commands (a DESFire-like card
// selected by its own commands; the host then gets only its own AIDs) or
// a FeliCa reader's SystemCode (NCI 2.0 only). One technology, protocol
// or system code goes to one place: the first route for it. The
// controller matches AIDs first, then system codes, protocols and
// technologies.
type OffHostRoute struct {
	Match      Match
	SystemCode uint16
	Powers     Powers
	SE         string
}

// Match is what an OffHostRoute takes.
type Match byte

const (
	MatchNFCA Match = iota + 1
	MatchISODep
	MatchFeliCa
)

// route is id's route taking m (not MatchFeliCa), nil for none.
func (id *Identity) route(m Match) *OffHostRoute {
	for i := range id.Routes {
		if id.Routes[i].Match == m {
			return &id.Routes[i]
		}
	}
	return nil
}

// systemCode is id's route for the FeliCa system code sc, nil for none.
func (id *Identity) systemCode(sc uint16) *OffHostRoute {
	i := slices.IndexFunc(id.Routes, func(r OffHostRoute) bool { return r.Match == MatchFeliCa && r.SystemCode == sc })
	if i < 0 {
		return nil
	}
	return &id.Routes[i]
}

// firstRoutes are id's routes but those a route before takes.
func (id *Identity) firstRoutes() []OffHostRoute {
	var out []OffHostRoute
	for _, r := range id.Routes {
		if !slices.ContainsFunc(out, func(o OffHostRoute) bool {
			return o.Match == r.Match && (r.Match != MatchFeliCa || o.SystemCode == r.SystemCode)
		}) {
			out = append(out, r)
		}
	}
	return out
}

// OffHostAID is an AID routed to the secure element SE (one of
// Info.Elements, "" the first) in the power states Powers. The controller
// applies them by itself, the host never hears of a tap the element
// answers: in a state Powers leaves out, the SELECT goes where an AID
// without a route goes (the host with HCE, else nowhere).
type OffHostAID struct {
	AID    []byte
	Powers Powers
	SE     string
}

// PowerState is the state of the phone that decides which routes to the
// secure element apply: NCI 2.0's switched-on state and its three
// sub-states, valued as CORE_SET_POWER_SUB_STATE_CMD codes them.
type PowerState byte

const (
	ScreenOnUnlocked PowerState = iota
	ScreenOffUnlocked
	ScreenOnLocked
	ScreenOffLocked
)

// StateOf is the power state of a phone with the screen on or off,
// locked or not.
func StateOf(screenOn, locked bool) PowerState {
	switch {
	case screenOn && locked:
		return ScreenOnLocked
	case screenOn:
		return ScreenOnUnlocked
	case locked:
		return ScreenOffLocked
	}
	return ScreenOffUnlocked
}

func (p PowerState) ScreenOn() bool { return p == ScreenOnUnlocked || p == ScreenOnLocked }
func (p PowerState) Locked() bool   { return p == ScreenOnLocked || p == ScreenOffLocked }

// Powers is a set of power states coded as a routing entry's power state
// field (NCI 2.0 §6.3.2): bit 0 switched on, bits 3 to 5 its sub-states
// 1 to 3; bit 1 the phone switched off and bit 2 its battery off, states
// of no running phone (no PowerState) that the controller applies by
// itself, where it supports them (Info.OffPowers).
type Powers byte

// PowerStates is every power state, in the order of their codes.
var PowerStates = []PowerState{ScreenOnUnlocked, ScreenOffUnlocked, ScreenOnLocked, ScreenOffLocked}

// PowersAll: every switched-on state.
const PowersAll Powers = 0x39

// PowerSwitchedOff, PowerBatteryOff: the phone switched off, its battery
// off.
const (
	PowerSwitchedOff Powers = 0x02
	PowerBatteryOff  Powers = 0x04
)

// PowersOf is the set of states.
func PowersOf(states ...PowerState) Powers {
	var ps Powers
	for _, s := range states {
		if s == ScreenOnUnlocked {
			ps |= 0x01
		} else {
			ps |= 0x04 << s
		}
	}
	return ps
}

func (ps Powers) Has(s PowerState) bool { return ps&PowersOf(s) != 0 }

// PowerStater is a controller told the phone's power state, in which it
// applies the routes to the secure element by itself.
type PowerStater interface {
	SetPowerState(PowerState) error
}

// OffHost is a secure element behind the controller (an embedded one, or
// a SIM over SWP): it answers a reader's commands routed to it by itself.
type OffHost interface {
	// Contactless answers one command of the reader; nil is no answer, a
	// mute card.
	Contactless(cmd []byte) []byte
	// Reset: the reader's field is gone.
	Reset()
}

// Transactor is a secure element whose applets tell the host what they
// did for a reader (a purse's debit, for its wallet to show), as an
// applet sends ETSI TS 102 622's EVT_TRANSACTION: Transaction is the AID
// of the applet the reader chose and what it told after the reader's last
// command, nil when it told nothing; each is told once.
type Transactor interface {
	Transaction() (aid, data []byte)
}

type EventType string

const (
	EventField       EventType = "field"       // On: a reader's field came or went
	EventFrame       EventType = "frame"       // Frame: one of the reader's polling loop
	EventActivated   EventType = "activated"   // the reader selected the card (ISODep: as HCE)
	EventDeactivated EventType = "deactivated" // Sleep: the reader halted (HLTA) or deselected it
	EventAPDU        EventType = "apdu"        // APDU: a command for the host
	// EventOffHost: AID, SE: the reader's SELECT of AID went to the
	// secure element SE (by the AID's route, or one with no entry by
	// ISO-DEP's), which answers that and what follows by itself; all the
	// host learns of it (NCI's RF_NFCEE_ACTION_NTF, trigger "SELECT with
	// an AID"). AID nil, Match: a route by what the reader speaks
	// (MatchISODep, MatchNFCA) sent it there before any SELECT (triggers
	// "RF protocol", "RF technology"), or a system code entry sent a
	// FeliCa reader's poll there (MatchFeliCa: Sim only, the NCI backend
	// drops NFC-F's trigger).
	EventOffHost EventType = "offhost"
	// EventTransaction: SE, AID, Data: an applet in a secure element told
	// the host what it did (Transactor; NCI's RF_NFCEE_ACTION_NTF, trigger
	// "application initiation").
	EventTransaction EventType = "transaction"
)

type Event struct {
	Type   EventType
	On     bool
	Frame  PollingFrame
	ISODep bool
	UID    []byte
	Sleep  bool
	APDU   []byte
	AID    []byte
	SE     string
	Data   []byte
	Match  Match
}

// FrameType is what a polling frame is, as Android's PollingFrame names
// them: the field switching on or off within the loop, a poll of a
// technology, or a frame the controller does not know (a reader's vendor
// frame, like Apple's ECP).
type FrameType string

const (
	FrameOn     FrameType = "on"
	FrameOff    FrameType = "off"
	FrameA      FrameType = "A"
	FrameB      FrameType = "B"
	FrameF      FrameType = "F"
	FrameCustom FrameType = "custom"
)

type PollingFrame struct {
	Type FrameType `json:"type"`
	Data []byte    `json:"data,omitempty"`
}

// Tag is a card read in reader mode. Encrypted: a MIFARE Classic card
// whose sectors do not open with the transport keys, known to be one; a
// door card like that cannot be copied by its UID alone.
type Tag struct {
	UID       []byte  `json:"uid"`
	ATQA      [2]byte `json:"atqa"`
	SAK       byte    `json:"sak"`
	ISODep    bool    `json:"iso_dep"`
	Encrypted bool    `json:"encrypted"`
}

var (
	ErrNoCard      = errors.New("no card")
	ErrNotISODep   = errors.New("the card does not speak ISO-DEP")
	ErrLost        = errors.New("the reader went away")
	ErrNoSE        = errors.New("no secure element behind this controller")
	ErrRoutingFull = errors.New("the routing table does not fit the controller")
)

// RandomUID is the 4-byte random NFCID1 (first byte 0x08) a card without
// a fixed identity answers with, new for every field.
func RandomUID() []byte {
	b := make([]byte, 4)
	_, _ = rand.Read(b[1:])
	b[0] = 0x08
	return b
}

// Status words.
var (
	SWOK           = []byte{0x90, 0x00}
	SWNotFound     = []byte{0x6A, 0x82}
	SWUnknown      = []byte{0x6F, 0x00}
	SWConditions   = []byte{0x69, 0x85}
	SWInsufficient = []byte{0x94, 0x01}
)

// SW is a response's status word (0 for one too short).
func SW(resp []byte) uint16 {
	if len(resp) < 2 {
		return 0
	}
	return uint16(resp[len(resp)-2])<<8 | uint16(resp[len(resp)-1])
}

// SWDone: success, or a warning (61xx more data, 62xx and 63xx), not an
// error.
func SWDone(sw uint16) bool {
	return sw == 0x9000 || sw>>8 == 0x61 || sw>>8 == 0x62 || sw>>8 == 0x63
}

// SelectAID is the AID of a SELECT by name (00 A4 04 xx), or nil.
func SelectAID(apdu []byte) []byte {
	if len(apdu) < 5 || apdu[1] != 0xA4 || apdu[2] != 0x04 || apdu[0]&0x80 != 0 {
		return nil
	}
	n := int(apdu[4])
	if n == 0 || len(apdu) < 5+n {
		return nil
	}
	return apdu[5 : 5+n]
}

// Select is the SELECT by name of aid, first or only occurrence.
func Select(aid []byte) []byte {
	return append(append([]byte{0x00, 0xA4, 0x04, 0x00, byte(len(aid))}, aid...), 0x00)
}
