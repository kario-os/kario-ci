package svc

import "github.com/kario-os/kario/ui"

// nfcd: the NFC controller, the cards and which one a reader sees
// (30-nfc.md).
const (
	Nfcd     = "nfcd"
	NfcdSock = Nfcd + ".sock"
	// NfcNetlinkSock is phone-nfcnetlink's (phone-nfcnetlink.socket,
	// phone-nfcd's group's), phone-nfcd's way to the kernel's NFC
	// subsystem (hal/nfc's relay).
	NfcNetlinkSock = "nfcnetlink.sock"
)

const (
	// NFCState: the controller, the cards in order and the user's choices
	// (NFCStateRes).
	NFCState = "state"
	// NFCPolicy is the shell's side of the decision: locked, screen on,
	// the foreground app, the cards apps declare, the shell's clock.
	NFCPolicy = "policy"
	// NFCSet takes ui.NFCSetArgs: the card pack's and Settings' changes,
	// reading a door card ("read", reader mode) and adding it; it answers
	// NFCStateRes too.
	NFCSet = "set"
	// NFCPresent presents one card for a while (the quick card view), ""
	// stops.
	NFCPresent = "present"
	// NFCReply answers the reader's command an app got.
	NFCReply = "apdu.reply"
	// NFCForget {app}: the app was uninstalled; the user's choices of its
	// cards (default payment app, express card, locked answers, order)
	// go, so an app installed later under the same id does not take them
	// over. An app with none is no error; a write that failed is, the
	// choices kept until asked again.
	NFCForget = "forget"
	// An app's reader session (ui.CapNFCRead), one at a time: opened for
	// the app, it waits for a card held to the phone, exchanges commands
	// with an ISO-DEP one until it ends, and is closed (all NFCReaderArgs).
	NFCReaderOpen     = "reader.open"
	NFCReaderWait     = "reader.wait"
	NFCReaderExchange = "reader.exchange"
	NFCReaderClose    = "reader.close"
	// The secure element behind the controller, for the shell's se.*
	// capabilities (all NFCSEArgs): its readers, a session of App, a
	// channel in it to AID, an APDU through one, closing a channel or a
	// session, and NFCSEEnd: App ended, its sessions with it.
	// NFCSEEvents asks whether the element Reader's access rules let App
	// (Identity) have what the applet AID tells of a reader's
	// transactions (NFCEventTransaction; SEAC's NFC event access): no
	// error is yes, ui.ErrSEDenied no.
	NFCSEReaders  = "se.readers"
	NFCSEOpen     = "se.open"
	NFCSEChannel  = "se.channel"
	NFCSETransmit = "se.transmit"
	NFCSEClose    = "se.close"
	NFCSEEnd      = "se.end"
	NFCSEEvents   = "se.events"
	// The simulated controller's world: a reader the phone is held to, a
	// card held to the phone, looking for tags (On) or not, and what the
	// simulated element holds (NFCSimSEArgs; the card issuer's doing).
	NFCSimTap  = "sim.tap"
	NFCSimCard = "sim.card"
	NFCSimTags = "sim.tags"
	NFCSimSE   = "sim.se"

	// Events: a reader's field coming or going, a reader's command for an
	// app's card, how a tap went, the reader done with an app's card
	// (Session, App, Card, Reason: ui.NFCDeactivated*), a reader session
	// ending (Session, App, Reason: "closed", "done", "timeout", "lost"),
	// a tag held to the phone in use (Tag; nfc.Info's Tags), and what an
	// applet of an app's card in a secure element told it did for a
	// reader (App, Card, Reader, AID, Data in hex: ETSI TS 102 622's
	// EVT_TRANSACTION; At, when nfcd heard of it in Unix milliseconds of
	// the shell's clock, ClockSet the policy's ClockKnown then; every
	// card's, the shell hands the app those the element's rules let it
	// have, NFCSEEvents, 30-nfc.md §6.4).
	NFCEventField       = "field"
	NFCEventAPDU        = "apdu"
	NFCEventResult      = "result"
	NFCEventDeactivated = "deactivated"
	NFCEventReaderEnd   = "reader.end"
	NFCEventTag         = "tag"
	NFCEventTransaction = "transaction"
)

// NFCStateRes is the state with its Version, higher in each answer than
// in every one before it, of this nfcd and of those before it since the
// boot (the monotonic clock is its floor): each request has a goroutine
// of its own, so two answers can reach the shell in another order than
// nfcd worked them out. 0 from an nfcd before versions.
type NFCStateRes struct {
	ui.NFCState
	Version int64 `json:"version,omitempty"`
}

// NFCReaderArgs: a reader session (Session, from NFCReaderOpen) of App;
// Seconds, how long NFCReaderWait waits for a card; APDU, a command in
// hex for NFCReaderExchange (answered with ui.NFCTransceiveRes).
type NFCReaderArgs struct {
	Session string `json:"session,omitempty"`
	App     string `json:"app"`
	Seconds int    `json:"seconds,omitempty"`
	APDU    string `json:"apdu,omitempty"`
}

// NFCSEArgs: App is the app as the shell knows it (its ID: its sessions
// are its own and end with it), Identity the app as the element's access
// rules name it (ui.SEImageApp, or its developer key's hash); the rest as
// in the ui.SE* arguments.
type NFCSEArgs struct {
	App      string `json:"app"`
	Identity string `json:"identity,omitempty"`
	Reader   string `json:"reader,omitempty"`
	Session  string `json:"session,omitempty"`
	Channel  string `json:"channel,omitempty"`
	AID      string `json:"aid,omitempty"`
	APDU     string `json:"apdu,omitempty"`
}

// NFCSimSEArgs puts a purse applet with Balance cents into the simulated
// element as AID with a rule for each identity in Allow (no other app
// reaches it), or takes the applet and its rules out (Remove); Read only
// answers its balance (NFCSimSERes), with Rules AID's rules too. Rules
// writes AID's rules alone, whatever is at AID staying. The rules are the
// element's ARA-M's, which nfcd writes as the element's issuer does
// (STORE DATA through its issuer security domain), AID's old ones out
// first, and reads as the enforcer does (GET DATA); an identity in
// Allow is an app's hash in hex (an app of the system image has one only
// where its build recorded its developer key).
// Reader is the element: "" or eSE1 the embedded one, SIM1 the SIM's
// applets a reader reaches over SWP.
type NFCSimSEArgs struct {
	AID     string   `json:"aid"`
	Balance int      `json:"balance,omitempty"`
	Allow   []string `json:"allow,omitempty"`
	Remove  bool     `json:"remove,omitempty"`
	Read    bool     `json:"read,omitempty"`
	Rules   bool     `json:"rules,omitempty"`
	Reader  string   `json:"reader,omitempty"`
}

// NFCSimSERes: the purse's balance, -1 with none at the AID. Allow (Read
// with Rules) is the apps AID's rules let through, as NFCSimSEArgs' Allow
// names them, so that writing them back leaves the rules as they were: a
// rule for AID such a write does not make (every app's, not always, with
// an NFC-AR-DO) makes the read an error.
type NFCSimSERes struct {
	Balance int      `json:"balance"`
	Allow   []string `json:"allow,omitempty"`
}

// NFCPolicyArgs is what the shell tells nfcd whenever it changes.
type NFCPolicyArgs struct {
	Locked     bool         `json:"locked"`
	ScreenOn   bool         `json:"screen_on"`
	Foreground string       `json:"foreground"`
	Cards      []NFCAppCard `json:"cards"`
	// The shell's clock, which door cards are chosen by the time of day
	// of: its skew from the system clock (a selftest's timeshift) and its
	// time zone's offset east of UTC now, in seconds. ClockKnown: it is
	// set, not a guess since boot (28-battery.md §6.3), which each
	// transaction says (NFCEvent's ClockSet).
	ClockSkewMS int64 `json:"clock_skew_ms,omitempty"`
	ZoneOffset  int   `json:"zone_offset"`
	ClockKnown  bool  `json:"clock_known,omitempty"`
	// The region's holiday calendar (ota.Holidays), dates as YYYY-MM-DD:
	// public holidays, and weekend days that are workdays (China's
	// make-up workdays). Without one, Monday to Friday are workdays.
	DaysOff  []string `json:"days_off,omitempty"`
	Workdays []string `json:"workdays,omitempty"`
}

// NFCAppCard is a card an app's manifest declares, its description in
// the device's language; SEReader is the element an SE card's applets
// are in, SERoutes what else it asks to go there (ui.NFCCard's).
type NFCAppCard struct {
	App            string   `json:"app"`
	AppName        string   `json:"app_name"`
	Card           string   `json:"card"`
	Name           string   `json:"name"`
	Category       string   `json:"category"`
	AIDs           []string `json:"aids"`
	RequiresUnlock bool     `json:"requires_unlock,omitempty"`
	Express        bool     `json:"express,omitempty"`
	SE             bool     `json:"se,omitempty"`
	SEReader       string   `json:"se_reader,omitempty"`
	SERoutes       []string `json:"se_routes,omitempty"`
}

// NFCEvent is an nfcd event. field: On, a reader's field came (the
// controller's interrupt wakes a suspended phone for it) or went. apdu:
// Session, App, Card (the manifest id), AID, APDU (hex). result, when a
// reader is done (or the lock kept the card it wanted silent): OK, Card
// and Name; on a failure the card the next tap presents (Next, NextName)
// and Reason: "locked" or "screen" (the card was not allowed to answer),
// "timeout" (its app did not answer in time), "no room" (the card is in a
// secure element the controller's routing table had no room for), or
// what went wrong.
type NFCEvent struct {
	Event    string     `json:"event"`
	On       bool       `json:"on,omitempty"`
	Session  string     `json:"session,omitempty"`
	App      string     `json:"app,omitempty"`
	Card     string     `json:"card,omitempty"`
	AID      string     `json:"aid,omitempty"`
	APDU     string     `json:"apdu,omitempty"`
	OK       bool       `json:"ok,omitempty"`
	Name     string     `json:"name,omitempty"`
	Kind     string     `json:"kind,omitempty"`
	Next     string     `json:"next,omitempty"`
	NextName string     `json:"next_name,omitempty"`
	Reason   string     `json:"reason,omitempty"`
	Tag      *ui.NFCTag `json:"tag,omitempty"`
	Reader   string     `json:"reader,omitempty"`
	Data     string     `json:"data,omitempty"`
	At       int64      `json:"at,omitempty"`
	ClockSet bool       `json:"clock_set,omitempty"`
}

// NFCTapArgs is a simulated reader the phone is held to: a door that
// accepts UIDs (hex), a transit gate charging Fare from the card with
// AID, a payment terminal charging Amount to it, a reader selecting no
// AID (ui.NFCRouteNFCA: an NFC-A frame, ui.NFCRouteISODep: an ISO-DEP
// command) that opens for the UIDs in Accept, else for a card answering
// Command with Answer (hex; nfc.NativeReader), a FeliCa reader
// (felica) polling NFC-F for SystemCode (four hex digits) that opens for
// a card answering Command (its code and what follows the IDm) with
// Answer (nfc.FeliCaReader), or a till running a test's exchange
// (script): Steps, at most NFCTapMaxSteps, the first a SELECT by AID,
// each sent once the card answered the one before, stopping at the first
// answer its step does not want (nfc.ScriptReader).
type NFCTapArgs struct {
	Kind       string       `json:"kind"` // door | gate | pay | nfc-a | iso-dep | felica | script
	Name       string       `json:"name"`
	Accept     []string     `json:"accept,omitempty"`
	AID        string       `json:"aid,omitempty"`
	Fare       int          `json:"fare,omitempty"`
	Amount     int          `json:"amount,omitempty"`
	Command    string       `json:"command,omitempty"`
	Answer     string       `json:"answer,omitempty"`
	SystemCode string       `json:"system_code,omitempty"`
	Steps      []NFCTapStep `json:"steps,omitempty"`
	PatienceMS int          `json:"patience_ms,omitempty"`
}

// NFCTapStep is a command of a script (hex, 4 to 4096 bytes) and the
// answer it wants (nfc.CheckWant: four hex digits the status word, else a
// pattern of the whole answer; "" any).
type NFCTapStep struct {
	APDU string `json:"apdu"`
	Want string `json:"want,omitempty"`
}

// NFCTapMaxSteps is how many commands a script sends at most.
const NFCTapMaxSteps = 16

// NFCTapRes: what the reader made of the tap and which card the phone
// presented; Answers, a script's: the card's answer to each command it
// sent, in hex, the last one the answer that stopped it.
type NFCTapRes struct {
	OK      bool     `json:"ok"`
	Note    string   `json:"note"`
	Card    string   `json:"card"`
	Name    string   `json:"name"`
	Answers []string `json:"answers,omitempty"`
}
