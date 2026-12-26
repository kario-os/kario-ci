package nfcd

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"golang.org/x/sys/unix"
)

// The engine decides what the phone answers a reader as. With the screen
// on and a controller with observe mode it sees each reader's polling
// loop first, whose vendor frame may say what kind of reader it is, and
// decides for that reader. With the screen off (the phone may be
// suspended) or without observe mode the controller answers on its own as
// the engine set it between fields: the door card that goes first now by
// its UID, and ISO-DEP for the app cards, whose commands the host answers
// once the field has woken it.
//
// Door cards go by the time of use: the one tapped most around this time
// of day, on this kind of day (workday or day off, the region's holiday
// calendar deciding where the shell has one), goes first; without
// such taps the one this reader accepted last, where its polling loop
// tells it apart (observe mode only), then the user's order. A card the
// reader refuses makes the next one first at the next tap; every tap a
// door accepts is recorded with its time.
//
// What may answer: payment cards of the payment app only, unlocked and
// with the screen on; cards the user lets answer locked (door cards and
// the express transit card unless the user says otherwise) always; other
// door cards unlocked with the screen on; an app's other cards with the
// screen on, and unlocked when it asks for that. A card the user chose in
// the quick view goes first for a while.

// How long a refusal keeps a card from going first (and the next card
// after it waits for the next tap), and the longest a card chosen in the
// quick view goes first.
const (
	failMemory  = 2 * time.Minute
	maxExplicit = 2 * time.Minute
)

// The time of use: a tap counts by a quartic kernel over the time of day,
// zero beyond tapReach minutes (a standard deviation of about an hour),
// on its own kind of day only, and half as much every tapHalfLife; taps
// older than tapKeep are dropped, at most maxTaps kept. The card pack's
// usual hours show each tap as usualSpan minutes either side of it, the
// usualSpans heaviest spans per kind of day.
const (
	tapReach    = 150
	tapHalfLife = 14 * 24 * time.Hour
	tapKeep     = 60 * 24 * time.Hour
	maxTaps     = 400
	usualSpan   = 60
	usualSpans  = 3
	maxReaders  = 32
)

// readKeep: how long a card read in reader mode waits to be added.
const readKeep = 5 * time.Minute

const (
	kindDoor    = ui.NFCDoor
	kindPayment = ui.NFCPayment
	kindOther   = ui.NFCOther
)

// card: SE, its AIDs are routed to the secure element Reader (se.go,
// ui.SEReader*), which answers the reader by itself; its app never gets
// the commands. Routes are what else its se_routes ask to go there
// (Match and SystemCode only); identity gives each to one card.
type card struct {
	ID, Name, Kind, App, AppName, Card string
	AIDs                               [][]byte
	UID                                []byte
	RequiresUnlock, CanExpress, SE     bool
	Reader                             string
	Routes                             []nfc.OffHostRoute
}

type door struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	UID  string `json:"uid"`
}

// tap is a door card a reader accepted, at the shell's time in its zone
// then (the time of day the user saw).
type tap struct {
	Card string    `json:"card"`
	At   time.Time `json:"at"`
}

// reader is the door card a reader, told apart by its polling loop,
// accepted last.
type reader struct {
	Sig  string    `json:"sig"`
	Card string    `json:"card"`
	At   time.Time `json:"at"`
}

// saved is what survives a restart: the user's choices, the door cards,
// their taps and the readers that took them.
type saved struct {
	Enabled        bool     `json:"enabled"`
	Order          []string `json:"order,omitempty"`
	Express        string   `json:"express,omitempty"`
	DefaultPayment string   `json:"default_payment,omitempty"`
	Foreground     bool     `json:"foreground,omitempty"`
	// Locked is the user's word on answering with the phone locked and the
	// screen off, for the cards where it differs from the default; PowerOff
	// the cards in a secure element the user lets answer with the phone
	// switched off or its battery flat (none by default).
	Locked   map[string]bool `json:"locked,omitempty"`
	PowerOff map[string]bool `json:"power_off,omitempty"`
	Doors    []door          `json:"doors,omitempty"`
	NextDoor int             `json:"next_door"`
	Taps     []tap           `json:"taps,omitempty"`
	Readers  []reader        `json:"readers,omitempty"`
}

// field is one reader's field, from on to off.
type field struct {
	session string
	// observed: the engine decides after the first polling loop (loop);
	// else the controller answered as it was set between fields.
	observed bool
	loop     []nfc.PollingFrame
	hint     byte
	sig      string
	decided  bool
	// card is the card the reader gets first; door the door card whose
	// UID it gets (the same, or a UID beside ISO-DEP for app cards);
	// routed the card each of ident's Routes is for.
	card, door  *card
	ident       *nfc.Identity
	routed      []*card
	activations int
	halted      bool
	selected    *card
	aid         []byte
	exchanges   int
	lastSW      uint16
	waiting     bool
	blocked     *card
	told        bool
	// left: the app of selected was told the reader is done with it.
	left bool
	// offHost: the card in the secure element the reader selected last
	// (the element answered it; the host saw nothing more).
	offHost *card
}

// readCard is a door card read in reader mode, until it is added.
type readCard struct {
	uid   string
	until time.Time
}

type engine struct {
	mu   sync.Mutex
	ctl  nfc.Controller
	path string
	st   saved
	pol  svc.NFCPolicyArgs
	// zoned: the shell has said its zone (pol.ZoneOffset).
	zoned bool
	// daysOff and workdays are the policy's holiday calendar, by date.
	daysOff, workdays map[string]bool
	// reader is reader mode in use: the card pack's read or an app's
	// session (reader.go).
	reader *readerSession
	// tags looks for tags (tags.go); tagsStopped is done when the loop
	// stopped last has.
	tags        *tagLoop
	tagsStopped chan struct{}
	apps        []*card
	// explicit: the card chosen in the quick view, until explicitUntil.
	explicit      string
	explicitUntil time.Time
	// pending: the card the next tap presents after a refusal.
	pending      string
	pendingUntil time.Time
	failed       map[string]time.Time
	read         *readCard
	f            *field
	seq          int
	// What the controller answers as between fields (and on its own in a
	// field that is not observed), and the key it was last set by.
	idleCard, idleDoor *card
	idleID             *nfc.Identity
	idleRouted         []*card
	idleKey            string
	// noRoom: the cards in a secure element the identity presented last
	// had no room for in the controller's routing table (identity's
	// full), by ID; noRoomLog the ones logged last.
	noRoom    map[string]bool
	noRoomLog string
	// done counts finished fields; last is the card the last one
	// presented (the simulated reader's report).
	done int
	last *card
	emit func(svc.NFCEvent)
	// now is the system clock; clock adds the shell's skew and zone.
	now func() time.Time
	// se: the secure element and the apps' sessions to it (se.go).
	se *seApps
	// power is the state the controller was told last (it starts in
	// ScreenOnUnlocked).
	power nfc.PowerState
	// wake makes the controller's interrupt a wake-up source or no longer
	// one (nfc.WakeSource; nil: the controller has none); woke is what it
	// was told last, once wakeTold.
	wake           func(on bool) error
	wakeTold, woke bool
	// version is the last state answer's (stateRes).
	version int64
}

func newEngine(ctl nfc.Controller, stateDir string, emit func(svc.NFCEvent)) *engine {
	return newEngineHosting(ctl, stateDir, nil, emit)
}

// newEngineHosting is newEngine whose simulated eSE1 runs the applets of
// hosts' kinds in their hosts (applethost.go); behind any other
// controller there is no simulated element, and hosts go unused.
func newEngineHosting(ctl nfc.Controller, stateDir string, hosts map[string]*se.AppletHost, emit func(svc.NFCEvent)) *engine {
	e := &engine{ctl: ctl, path: filepath.Join(stateDir, "nfc", "state.json"), emit: emit, now: time.Now,
		failed: map[string]time.Time{}, st: saved{Enabled: true}}
	var el, swp *element
	if sim, ok := ctl.(*nfc.Sim); ok {
		el, swp = openHostingElement(stateDir, hosts), openSWP(stateDir)
		sim.SetSE(el)
		sim.SetElement(nfc.SIM1, swp)
	}
	e.se = newSEApps(el)
	e.se.swp = swp
	e.se.swpSIM = func() bool { return slices.Contains(ctl.Info().Elements, nfc.SIM1) }
	// state.json.tmp is the temporary file of the writer before statefile,
	// the door cards' UIDs in it.
	statefile.SweepOld(time.Now(), log.Printf, statefile.Old{Dir: filepath.Dir(e.path), Name: "state.json.tmp"})
	if raw, err := os.ReadFile(e.path); err == nil {
		_ = json.Unmarshal(raw, &e.st)
	}
	e.pol.ScreenOn = true
	return e
}

// stateWrite writes the state file (tests fail it as a full disk does).
var stateWrite = statefile.Write

// save writes the state; an error leaves the file as it was.
func (e *engine) save() error {
	raw, err := json.MarshalIndent(e.st, "", "  ")
	if err != nil {
		return err
	}
	return stateWrite(e.path, raw, 0o600)
}

// commit writes the state a request changed from old. A change holds only
// once it is on the disk: when the write fails (a full disk) the state
// goes back to old, as the file still has it, and the request is answered
// the write's error, whose text the apps tell a full disk by.
func (e *engine) commit(old saved) error {
	err := e.save()
	if err != nil {
		e.st = old
		log.Printf("nfc: a change not written, so not made: %v", err)
	}
	return err
}

// clone is s with slices and maps of its own: the requests change the
// state's in place.
func (s saved) clone() saved {
	s.Order = slices.Clone(s.Order)
	s.Locked = maps.Clone(s.Locked)
	s.PowerOff = maps.Clone(s.PowerOff)
	s.Doors = slices.Clone(s.Doors)
	s.Taps = slices.Clone(s.Taps)
	s.Readers = slices.Clone(s.Readers)
	return s
}

// clock is the shell's time, in the shell's zone once it has said it.
func (e *engine) clock() time.Time {
	t := e.now().Add(time.Duration(e.pol.ClockSkewMS) * time.Millisecond)
	if e.zoned {
		t = t.In(time.FixedZone("", e.pol.ZoneOffset))
	}
	return t
}

// probe passes where the requests and the controller's events pass, for
// systemd's watchdog.
func (e *engine) probe() {
	e.mu.Lock()
	e.mu.Unlock()
}

func (e *engine) run() {
	e.mu.Lock()
	e.applyEnabled(e.idle)
	e.mu.Unlock()
	go func() {
		// What the controller answers as on its own follows the time of use.
		for range time.Tick(time.Minute) {
			e.mu.Lock()
			if e.f == nil {
				e.idle()
			}
			e.mu.Unlock()
		}
	}()
	for ev := range e.ctl.Events() {
		e.mu.Lock()
		e.event(ev)
		e.mu.Unlock()
	}
}

// observing: the engine decides per reader. Only with the screen on: with
// it off the phone may be suspended, and the controller must answer by
// itself.
func (e *engine) observing() bool { return e.ctl.Info().Observe && e.pol.ScreenOn }

func (e *engine) event(ev nfc.Event) {
	switch ev.Type {
	case nfc.EventField:
		if ev.On {
			e.begin()
			return
		}
		if e.f != nil {
			e.leave(e.f, ui.NFCDeactivatedLinkLoss)
		}
		e.finish()
		e.f = nil
		e.done++
		e.idle()
		e.emit(svc.NFCEvent{Event: svc.NFCEventField})
	case nfc.EventFrame:
		if e.f == nil {
			e.begin()
		}
		f := e.f
		if !f.observed || f.decided {
			return
		}
		f.loop = append(f.loop, ev.Frame)
		if h := nfc.ReaderHint(ev.Frame); h != 0 {
			f.hint = h
		}
		if ev.Frame.Type == nfc.FrameOff || len(f.loop) >= 16 {
			e.decide()
		}
	case nfc.EventActivated:
		if e.f != nil {
			e.f.activations++
		}
	case nfc.EventDeactivated:
		if e.f != nil && ev.Sleep {
			e.f.halted = true
			e.leave(e.f, ui.NFCDeactivatedLinkLoss)
		}
	case nfc.EventAPDU:
		e.apdu(ev.APDU)
	case nfc.EventOffHost:
		e.offHost(ev.AID, ev.SE, ev.Match)
	case nfc.EventTransaction:
		e.transaction(ev)
	}
}

func (e *engine) begin() {
	e.seq++
	f := &field{session: fmt.Sprintf("s%d", e.seq), observed: e.observing()}
	e.f = f
	e.emit(svc.NFCEvent{Event: svc.NFCEventField, On: true})
	if !f.observed {
		f.decided = true
		f.card, f.door, f.ident, f.routed = e.idleCard, e.idleDoor, e.idleID, e.idleRouted
	}
}

// idle is what the phone answers as between fields: nothing while
// observing (the next loop decides), else what the next reader is most
// likely to want, set again only when it changes.
func (e *engine) idle() {
	var c, d *card
	var id *nfc.Identity
	var routed, full []*card
	if !e.observing() {
		cands, _ := e.choose(0, "")
		if len(cands) > 0 {
			c = cands[0]
		}
		d, id, routed, full = e.identity(c, 0, cands)
	}
	e.idleCard, e.idleDoor, e.idleID, e.idleRouted = c, d, id, routed
	e.leftOut(id, full)
	key := "none"
	if id != nil {
		key = fmt.Sprintf("%X %v %X", id.UID, id.HCE, id.AIDs)
		for _, a := range id.SE {
			key += fmt.Sprintf(" %X/%02X/%s", a.AID, a.Powers, a.SE)
		}
		for _, r := range id.Routes {
			key += fmt.Sprintf(" %d:%04X/%02X/%s", r.Match, r.SystemCode, r.Powers, r.SE)
		}
	}
	if key == e.idleKey {
		return
	}
	e.idleKey = key
	_ = e.ctl.Present(id)
}

func (e *engine) decide() {
	f := e.f
	f.decided = true
	f.sig = signature(f.loop)
	cands, blocked := e.choose(f.hint, f.sig)
	f.card, f.door, f.ident, f.routed = nil, nil, nil, nil
	e.idleKey = ""
	if len(cands) == 0 {
		f.blocked = blocked
		if blocked != nil && !f.told {
			f.told = true
			e.emit(svc.NFCEvent{Event: svc.NFCEventResult, Card: blocked.ID, Name: blocked.Name, Kind: blocked.Kind, Reason: e.usable(blocked)})
		}
		e.leftOut(nil, nil)
		_ = e.ctl.Present(nil)
		return
	}
	f.card = cands[0]
	var full []*card
	f.door, f.ident, f.routed, full = e.identity(f.card, f.hint, cands)
	e.leftOut(f.ident, full)
	_ = e.ctl.Present(f.ident)
}

// redecide: what may answer changed while a reader is polling and no card
// has answered yet (the phone was unlocked at the terminal).
func (e *engine) redecide() {
	if f := e.f; f != nil && f.observed && f.decided && f.activations == 0 {
		e.decide()
	} else if f == nil {
		e.idle()
	}
}

// signature tells a reader by its polling loop, by the frames of its own
// only (vendor frames): a plain loop is the same for every reader of its
// kind. "" when there are none.
func signature(loop []nfc.PollingFrame) string {
	h := sha256.New()
	own := false
	for _, f := range loop {
		if f.Type == nfc.FrameCustom {
			own = true
			h.Write(f.Data)
		}
	}
	if !own {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// ordered is every card in the user's order; cards the order does not
// name yet come after, door cards first.
func (e *engine) ordered() []*card {
	all := []*card{}
	for _, d := range e.st.Doors {
		uid, _ := hex.DecodeString(d.UID)
		all = append(all, &card{ID: d.ID, Name: d.Name, Kind: kindDoor, UID: uid})
	}
	all = append(all, e.apps...)
	pos := map[string]int{}
	for i, id := range e.st.Order {
		if _, dup := pos[id]; !dup {
			pos[id] = i
		}
	}
	at := func(c *card) int {
		if i, ok := pos[c.ID]; ok {
			return i
		}
		return len(e.st.Order)
	}
	sort.SliceStable(all, func(i, j int) bool { return at(all[i]) < at(all[j]) })
	return all
}

func (e *engine) find(id string) *card {
	for _, c := range e.ordered() {
		if c.ID == id {
			return c
		}
	}
	return nil
}

// paymentApp is the app whose payment cards answer: the one in the
// foreground when the user allows it, else the default.
func (e *engine) paymentApp() string {
	if e.st.Foreground && e.pol.Foreground != "" && e.hasPayment(e.pol.Foreground) {
		return e.pol.Foreground
	}
	return e.defaultPayment()
}

// defaultPayment is the user's choice, or the only payment app there is
// (as Android makes it the default).
func (e *engine) defaultPayment() string {
	if e.hasPayment(e.st.DefaultPayment) {
		return e.st.DefaultPayment
	}
	only := ""
	for _, c := range e.apps {
		if c.Kind == kindPayment {
			if only != "" && only != c.App {
				return ""
			}
			only = c.App
		}
	}
	return only
}

func (e *engine) hasPayment(app string) bool {
	for _, c := range e.apps {
		if c.Kind == kindPayment && c.App == app {
			return true
		}
	}
	return false
}

// lockedFixed: the card never answers locked, whatever the user says
// (payment cards, and cards their app keeps for an unlocked phone).
func lockedFixed(c *card) bool { return c.Kind == kindPayment || c.RequiresUnlock }

// lockedOK: the card answers with the phone locked and the screen off:
// the user's word, else door cards and the express transit card do.
func (e *engine) lockedOK(c *card) bool {
	if lockedFixed(c) {
		return false
	}
	if on, ok := e.st.Locked[c.ID]; ok {
		return on
	}
	return c.Kind == kindDoor || c.CanExpress && c.ID == e.st.Express
}

// canPowerOff: the card is in a secure element behind a controller that
// routes readers to it with the phone switched off or its battery flat,
// and may answer locked at all.
func (e *engine) canPowerOff(c *card) bool {
	info := e.ctl.Info()
	return c.SE && !lockedFixed(c) && info.OffPowers() != 0 && slices.Contains(info.Elements, c.Reader)
}

// powerOffOK: the card answers with the phone switched off or its battery
// flat: the user's word, while NFC is on and the card answers locked with
// the screen off (a phone switched off is no less locked).
func (e *engine) powerOffOK(c *card) bool {
	return e.st.Enabled && e.st.PowerOff[c.ID] && e.lockedOK(c) && e.canPowerOff(c)
}

// usable is why a card may not answer now ("" when it may): "off" (NFC
// is off), "default" (not the payment app's), "locked", "screen".
func (e *engine) usable(c *card) string {
	return e.usableIn(c, nfc.StateOf(e.pol.ScreenOn, e.pol.Locked))
}

func (e *engine) usableIn(c *card, s nfc.PowerState) string {
	switch {
	case !e.st.Enabled:
		return "off"
	case c.Kind == kindPayment && c.App != e.paymentApp():
		return "default"
	case e.lockedOK(c):
		return ""
	case s.Locked() && (c.Kind != kindOther || c.RequiresUnlock):
		return "locked"
	case !s.ScreenOn():
		return "screen"
	}
	return ""
}

// powers are the states in which a card may answer: for a card in the
// secure element, its route's power states. The controller applies them
// by itself (the host never hears of a tap the element answers), so the
// user's switches for answering locked with the screen off and with the
// phone off change the route; no single tap can be let through.
func (e *engine) powers(c *card) nfc.Powers {
	var ps nfc.Powers
	for _, s := range nfc.PowerStates {
		if e.usableIn(c, s) == "" {
			ps |= nfc.PowersOf(s)
		}
	}
	if e.powerOffOK(c) {
		ps |= e.ctl.Info().OffPowers()
	}
	return ps
}

// routePowers are the power states x's route m applies in: x's own, but
// an ISO-DEP or NFC-A route only where every card in x's element that
// never answers locked may answer (strict). In Kario's model of the
// controller an entry that does not apply in a state is passed over, as
// if it were not there (no "block" qualifier; not tried on a controller,
// 30-nfc.md §6.4): a reader's SELECT of such a card's AID goes on by the
// ISO-DEP entry and, in a state ISO-DEP has none, by NFC-A's, and must
// not reach the element so. NFC-A keeps the states in which ISO-DEP has an
// entry whether isoDep's route fits the table or not: the host's (every
// switched-on state) and isoDep's route's.
func (e *engine) routePowers(x *card, m nfc.Match, isoDep *card) nfc.Powers {
	ps := e.powers(x)
	switch m {
	case nfc.MatchISODep:
		ps &= e.strict(x.Reader)
	case nfc.MatchNFCA:
		covered := nfc.PowersAll
		if isoDep != nil {
			covered &= e.routePowers(isoDep, nfc.MatchISODep, nil)
		}
		ps &= e.strict(x.Reader) | covered
	}
	return ps
}

// strict are the power states in which every card in the element reader
// that never answers locked (lockedFixed) may answer.
func (e *engine) strict(reader string) nfc.Powers {
	ps := ^nfc.Powers(0)
	for _, c := range e.apps {
		if c.SE && c.Reader == reader && lockedFixed(c) {
			ps &= e.powers(c)
		}
	}
	return ps
}

func (e *engine) eligible() []*card {
	var out []*card
	for _, c := range e.ordered() {
		if e.usable(c) == "" {
			out = append(out, c)
		}
	}
	return out
}

func hintKind(c *card, hint byte) bool {
	switch hint {
	case nfc.HintAccess:
		return c.Kind == kindDoor
	case nfc.HintTransit:
		return c.Kind == kindOther && c.CanExpress
	case nfc.HintPayment:
		return c.Kind == kindPayment
	}
	return false
}

// ranked: the cards that may answer, the kind the reader asks for first;
// door cards keep the places the order gives them but take them by the
// time of use (byTime). Cards refused lately are out.
func (e *engine) ranked(hint byte, sig string) []*card {
	var out []*card
	var doors []int
	for _, c := range e.eligible() {
		if t, ok := e.failed[c.ID]; ok && e.now().Sub(t) < failMemory {
			continue
		}
		if c.Kind == kindDoor {
			doors = append(doors, len(out))
		}
		out = append(out, c)
	}
	byTime := make([]*card, len(doors))
	for k, i := range doors {
		byTime[k] = out[i]
	}
	e.byTime(byTime, sig)
	for k, i := range doors {
		out[i] = byTime[k]
	}
	if hint != 0 {
		sort.SliceStable(out, func(i, j int) bool { return hintKind(out[i], hint) && !hintKind(out[j], hint) })
	}
	return out
}

// byTime orders door cards by how likely each is now (doorScores); among
// cards as likely (no taps around now), the one the reader with this
// signature accepted last goes first, then the order.
func (e *engine) byTime(doors []*card, sig string) {
	if len(doors) < 2 {
		return
	}
	score := e.doorScores(e.clock())
	hinted := e.readerCard(sig)
	sort.SliceStable(doors, func(i, j int) bool {
		a, b := score[doors[i].ID], score[doors[j].ID]
		if a != b {
			return a > b
		}
		return doors[i].ID == hinted && doors[j].ID != hinted
	})
}

func weekend(t time.Time) bool { return t.Weekday() == time.Saturday || t.Weekday() == time.Sunday }

// dayOff: t's date (in its zone) is a weekend day or a public holiday of
// the calendar, and not a weekend day the calendar makes a workday.
func (e *engine) dayOff(t time.Time) bool {
	d := t.Format(time.DateOnly)
	switch {
	case e.daysOff[d]:
		return true
	case e.workdays[d]:
		return false
	}
	return weekend(t)
}

func minuteOfDay(t time.Time) float64 {
	return float64(t.Hour()*60+t.Minute()) + float64(t.Second())/60
}

// apart is how many minutes two times of day are apart, across midnight
// too.
func apart(a, b float64) float64 {
	d := math.Abs(a - b)
	return min(d, 24*60-d)
}

// kernel is how much a tap d minutes of the day away counts: 1 at the
// same time, falling smoothly to 0 at tapReach.
func kernel(d float64) float64 {
	if d >= tapReach {
		return 0
	}
	x := d / tapReach
	return (1 - x*x) * (1 - x*x)
}

func weight(age time.Duration) float64 {
	return math.Exp2(-max(age, 0).Hours() / tapHalfLife.Hours())
}

// doorScores: how likely each door card is at now, from its taps on the
// same kind of day (workday or day off), nearer times of day and newer
// taps counting more.
func (e *engine) doorScores(now time.Time) map[string]float64 {
	out := map[string]float64{}
	off := e.dayOff(now)
	for _, t := range e.st.Taps {
		age := now.Sub(t.At)
		if e.dayOff(t.At) != off || age >= tapKeep {
			continue
		}
		if k := kernel(apart(minuteOfDay(t.At), minuteOfDay(now))); k > 0 {
			out[t.Card] += k * weight(age)
		}
	}
	return out
}

// readerCard is the door card the reader with this signature accepted
// last ("" for none, or none lately).
func (e *engine) readerCard(sig string) string {
	if sig == "" {
		return ""
	}
	for _, r := range e.st.Readers {
		if r.Sig == sig && e.clock().Sub(r.At) < tapKeep {
			return r.Card
		}
	}
	return ""
}

// doorFirst is the door card a door gets first now, by the time of use
// and the order.
func (e *engine) doorFirst() string {
	var doors []*card
	for _, c := range e.ordered() {
		if c.Kind == kindDoor {
			doors = append(doors, c)
		}
	}
	if len(doors) == 0 {
		return ""
	}
	e.byTime(doors, "")
	return doors[0].ID
}

// usual is when a door card is usually tapped: per kind of day, each
// tap's span merged with those it overlaps, the heaviest usualSpans in
// the order of the day, ends rounded to the half hour.
func (e *engine) usual(id string, now time.Time) []ui.NFCHours {
	type span struct {
		from, to int
		w        float64
	}
	var out []ui.NFCHours
	for _, we := range []bool{false, true} {
		var spans []span
		for _, t := range e.st.Taps {
			age := now.Sub(t.At)
			if t.Card != id || e.dayOff(t.At) != we || age >= tapKeep {
				continue
			}
			m := t.At.Hour()*60 + t.At.Minute()
			spans = append(spans, span{max(m-usualSpan, 0), min(m+usualSpan, 24*60), weight(age)})
		}
		sort.Slice(spans, func(i, j int) bool { return spans[i].from < spans[j].from })
		var merged []span
		for _, s := range spans {
			if n := len(merged); n > 0 && s.from <= merged[n-1].to {
				merged[n-1].to = max(merged[n-1].to, s.to)
				merged[n-1].w += s.w
				continue
			}
			merged = append(merged, s)
		}
		sort.SliceStable(merged, func(i, j int) bool { return merged[i].w > merged[j].w })
		merged = merged[:min(len(merged), usualSpans)]
		sort.Slice(merged, func(i, j int) bool { return merged[i].from < merged[j].from })
		for _, s := range merged {
			out = append(out, ui.NFCHours{Weekend: we, From: (s.from + 15) / 30 * 30, To: (s.to + 15) / 30 * 30})
		}
	}
	return out
}

// record keeps a tap a door accepted, and which card the reader took.
func (e *engine) record(id, sig string) {
	now := e.clock().Truncate(time.Second)
	keep := make([]tap, 0, len(e.st.Taps)+1)
	for _, t := range e.st.Taps {
		if now.Sub(t.At) < tapKeep {
			keep = append(keep, t)
		}
	}
	keep = append(keep, tap{Card: id, At: now})
	if len(keep) > maxTaps {
		keep = keep[len(keep)-maxTaps:]
	}
	e.st.Taps = keep
	if sig != "" {
		readers := []reader{{Sig: sig, Card: id, At: now}}
		for _, r := range e.st.Readers {
			if r.Sig != sig && now.Sub(r.At) < tapKeep && len(readers) < maxReaders {
				readers = append(readers, r)
			}
		}
		e.st.Readers = readers
	}
	// The tap happened: kept in memory, the next write that goes through
	// carries it.
	if err := e.save(); err != nil {
		log.Printf("nfc: a tap not written: %v", err)
	}
}

// choose is the cards in the order a reader gets them: the user's pick,
// the one to try after a refusal, then the ranked. A reader that says what
// it wants gets nothing when only the lock or the screen keeps that kind
// of card silent (blocked: the card), rather than another kind.
func (e *engine) choose(hint byte, sig string) (cands []*card, blocked *card) {
	now := e.now()
	add := func(id string, until time.Time) {
		if id == "" || !now.Before(until) {
			return
		}
		if c := e.find(id); c != nil && e.usable(c) == "" && !listed(cands, c.ID) {
			cands = append(cands, c)
		}
	}
	add(e.explicit, e.explicitUntil)
	add(e.pending, e.pendingUntil)
	r := e.ranked(hint, sig)
	if hint != 0 && len(cands) == 0 {
		want := false
		for _, c := range r {
			want = want || hintKind(c, hint)
		}
		if !want {
			for _, c := range e.ordered() {
				if why := e.usable(c); hintKind(c, hint) && (why == "locked" || why == "screen") {
					return nil, c
				}
			}
		}
	}
	for _, c := range r {
		if !listed(cands, c.ID) {
			cands = append(cands, c)
		}
	}
	return cands, nil
}

func listed(cs []*card, id string) bool {
	for _, c := range cs {
		if c.ID == id {
			return true
		}
	}
	return false
}

// identity is what the phone answers as with c first (nil: none of the
// cards may answer): a door card's UID, or ISO-DEP with c's AIDs ahead of
// every other app card that may answer (an AID two cards share goes to
// the first, whichever elements hold them). Those of cards in a secure
// element are routed to it, never to the host (without that element they
// go nowhere), each card's in every state it may answer in (powers),
// whether it may now or not. A reader of no known kind gets both, as from
// a dual-interface card: the first door card's UID, and ISO-DEP whenever
// an app has cards, so that a reader selecting one that may not answer
// now is told so and the user why. door is the card whose UID it is.
//
// What cards in an element ask for by se_routes goes by the same order,
// each to one card (30-nfc.md §6.4; routed is the card of each of id's
// Routes), so that a card installed later never takes it from one before:
// NFC-A to the first card that may take it, the door card whose UID the
// identity has counting (a door reads one UID, the host's or the
// element's: door is then nil); ISO-DEP to an element only for the first
// app card of c and those that may answer now, and only while its route
// applies (routePowers), else it stays the host's, which tells a reader
// why an AID did not answer; a system code to the first card with it.
//
// The controller's routing table holds Info.MaxRouting bytes: the cards
// in an element get room first, in the order above (c, the cards that may
// answer now in the card order, the others), each with its AIDs and
// routes, the host's cards with what is left (an AID without an entry
// still reaches the host by the ISO-DEP entry). full are the cards left
// out: the first in an element that does not fit and every one after it;
// once ISO-DEP is an element's, every host card needs its own entries and
// they are left out alike. A route of a card left out is nobody's: NFC-A
// goes back to the door card, ISO-DEP to the host.
func (e *engine) identity(c *card, hint byte, cands []*card) (door *card, id *nfc.Identity, routed, full []*card) {
	switch {
	case c != nil && c.Kind == kindDoor:
		door = c
	case hint == 0:
		for _, x := range cands {
			if x.Kind == kindDoor {
				door = x
				break
			}
		}
	}
	hce := c != nil && c.Kind != kindDoor || hint == 0 && len(e.apps) > 0 && e.st.Enabled
	if door == nil && !hce {
		return nil, nil, nil, nil
	}
	id = &nfc.Identity{HCE: hce}
	if door != nil {
		id.UID = door.UID
	}
	if !hce {
		return door, id, nil, nil
	}
	info := e.ctl.Info()
	// order: c, the cards that may answer now (the first now of order),
	// the other cards in an element.
	var order []*card
	in := map[string]bool{}
	add := func(x *card) {
		if !in[x.ID] {
			in[x.ID] = true
			order = append(order, x)
		}
	}
	if c != nil {
		add(c)
	}
	for _, x := range e.eligible() {
		add(x)
	}
	now := len(order)
	for _, x := range e.ordered() {
		if x.SE && e.powers(x) != 0 {
			add(x)
		}
	}
	var nfcA, isoDep *card
	scs := map[uint16]*card{}
	takenA, first := false, true
	state := nfc.StateOf(e.pol.ScreenOn, e.pol.Locked)
	for i, x := range order {
		if x.Kind == kindDoor {
			takenA = takenA || door != nil
			continue
		}
		reach := x.SE && slices.Contains(info.Elements, x.Reader) && e.powers(x) != 0
		for _, r := range x.Routes {
			switch {
			case !reach:
			case r.Match == nfc.MatchNFCA && !takenA:
				nfcA, takenA = x, true
			case r.Match == nfc.MatchISODep && first && i < now && e.routePowers(x, nfc.MatchISODep, nil).Has(state):
				isoDep = x
			case r.Match == nfc.MatchFeliCa && scs[r.SystemCode] == nil:
				scs[r.SystemCode] = x
			}
		}
		first = false
	}
	if isoDep != nil {
		for _, x := range e.ordered() {
			if !x.SE && x.Kind != kindDoor {
				add(x)
			}
		}
	}
	// entries: each card's, in the order above.
	type entries struct {
		c      *card
		aids   [][]byte
		se     []nfc.OffHostAID
		routes []nfc.OffHostRoute
	}
	var cards []entries
	seen := map[string]bool{}
	for _, x := range order {
		if x.Kind == kindDoor {
			continue
		}
		r := entries{c: x}
		for _, a := range x.AIDs {
			k := hex.EncodeToString(a)
			switch {
			case seen[k]:
			case !x.SE:
				r.aids = append(r.aids, a)
			case slices.Contains(info.Elements, x.Reader):
				r.se = append(r.se, nfc.OffHostAID{AID: a, Powers: e.powers(x), SE: x.Reader})
			}
			seen[k] = true
		}
		for _, w := range x.Routes {
			if w.Match == nfc.MatchNFCA && nfcA == x || w.Match == nfc.MatchISODep && isoDep == x || w.Match == nfc.MatchFeliCa && scs[w.SystemCode] == x {
				r.routes = append(r.routes, nfc.OffHostRoute{Match: w.Match, SystemCode: w.SystemCode, Powers: e.routePowers(x, w.Match, isoDep), SE: x.Reader})
			}
		}
		cards = append(cards, r)
	}
	for _, inSE := range []bool{true, false} {
		// own: the cards answer only by their own entries.
		own := inSE || isoDep != nil && !slices.Contains(full, isoDep)
		for i, r := range cards {
			if r.c.SE != inSE {
				continue
			}
			ses, aids, rs := len(id.SE), len(id.AIDs), len(id.Routes)
			id.SE, id.AIDs, id.Routes = append(id.SE, r.se...), append(id.AIDs, r.aids...), append(id.Routes, r.routes...)
			if info.MaxRouting <= 0 || nfc.RoutingSize(id) <= info.MaxRouting {
				for range r.routes {
					routed = append(routed, r.c)
				}
				continue
			}
			id.SE, id.AIDs, id.Routes = id.SE[:ses], id.AIDs[:aids], id.Routes[:rs]
			for _, rest := range cards[i:] {
				if own && rest.c.SE == inSE && len(rest.aids)+len(rest.se)+len(rest.routes) > 0 {
					full = append(full, rest.c)
				}
			}
			break
		}
	}
	if nfcA != nil && !slices.Contains(full, nfcA) {
		door, id.UID = nil, nil
	}
	return door, id, routed, full
}

// leftOut notes the cards the identity presented now has no room for
// (identity's full), and logs them when they change.
func (e *engine) leftOut(id *nfc.Identity, full []*card) {
	e.noRoom = map[string]bool{}
	var ids, names []string
	for _, c := range full {
		e.noRoom[c.ID] = true
		ids, names = append(ids, c.ID), append(names, fmt.Sprintf("%q (%s)", c.Name, c.ID))
	}
	if key := strings.Join(ids, " "); id != nil && key != e.noRoomLog {
		e.noRoomLog = key
		if len(names) == 0 {
			log.Printf("nfc: the routing table has room for every card again")
			return
		}
		log.Printf("nfc: the controller's routing table (%d bytes) has no room for %s", e.ctl.Info().MaxRouting, strings.Join(names, ", "))
	}
}

// owner is the card a SELECT for the host reaches: the presented card's,
// else the first card that may answer with that AID. A card in the
// secure element is never one: its AIDs are not the host's to answer.
func (e *engine) owner(aid []byte) *card {
	has := func(c *card) bool { return !c.SE && shares(c, aid) }
	if c := e.f.card; c != nil && c.Kind != kindDoor && has(c) {
		return c
	}
	for _, c := range e.eligible() {
		if c.Kind != kindDoor && has(c) {
			return c
		}
	}
	if c := e.blamed(aid, func(c *card) bool { return c.Kind != kindDoor }); c != nil {
		e.f.blocked = c
	}
	return nil
}

// blamed is the card a SELECT of aid that no card may answer is told
// about: the first in the order with that AID that ok takes, the payment
// app's before another app's (every payment app's card has the payment
// directory's AID, and only the payment app's would answer unlocked).
func (e *engine) blamed(aid []byte, ok func(*card) bool) *card {
	var first *card
	for _, c := range e.ordered() {
		if !ok(c) || !shares(c, aid) {
			continue
		}
		if e.usable(c) != "default" {
			return c
		}
		if first == nil {
			first = c
		}
	}
	return first
}

// offHost: the reader selected aid in the secure element reader ("": the
// controller did not say which), or, aid nil, the identity's route m sent
// it there. The host sees none of the commands that follow nor the
// element's answers, so a tap that reached the element counts as served
// by its card, the one whose applet it selected or whose route it took
// (finish). An AID no card in that element has went there by ISO-DEP's
// route: a host card's is one left out of the routing table.
func (e *engine) offHost(aid []byte, reader string, m nfc.Match) {
	f := e.f
	if f == nil {
		return
	}
	if f.selected != nil {
		e.leave(f, ui.NFCDeactivatedDeselected)
		f.selected, f.left = nil, false
	}
	c := e.inElement(aid, reader)
	switch {
	case aid == nil && f.ident != nil:
		for i, r := range f.ident.Routes {
			if r.Match == m && (reader == "" || r.SE == reader) {
				c = f.routed[i]
				break
			}
		}
	case c == nil:
		if x := e.blamed(aid, func(x *card) bool { return !x.SE }); x != nil {
			f.blocked = x
		}
	}
	f.offHost, f.aid = c, append([]byte(nil), aid...)
}

// inElement is the card whose applet aid is in the element reader (""
// any), nil for none.
func (e *engine) inElement(aid []byte, reader string) *card {
	for _, c := range e.ordered() {
		if c.SE && (reader == "" || c.Reader == reader) && shares(c, aid) {
			return c
		}
	}
	return nil
}

// transaction: an applet in a secure element told what it did for the
// reader; the shell hands it to the app of each card with that AID in
// that element, if the element's rules let that app have it (30-nfc.md
// §6.4), with the time on the shell's clock and whether that clock is
// set. Every such card is told, as Android tells every app the rules
// allow: a card ahead in the order takes it from no other. One no card of
// an app holds is dropped.
func (e *engine) transaction(ev nfc.Event) {
	told := false
	for _, c := range e.ordered() {
		if !c.SE || ev.SE != "" && c.Reader != ev.SE || !shares(c, ev.AID) {
			continue
		}
		told = true
		e.emit(svc.NFCEvent{Event: svc.NFCEventTransaction, App: c.App, Card: c.Card, Reader: c.Reader,
			AID: strings.ToUpper(hex.EncodeToString(ev.AID)), Data: strings.ToUpper(hex.EncodeToString(ev.Data)),
			At: e.clock().UnixMilli(), ClockSet: e.pol.ClockKnown})
	}
	if !told {
		log.Printf("nfc: %s told of applet %X, no card's", ev.SE, ev.AID)
	}
}

func (e *engine) apdu(cmd []byte) {
	f := e.f
	if f == nil || f.ident == nil || !f.ident.HCE {
		_ = e.ctl.Respond(nfc.SWUnknown)
		return
	}
	if aid := nfc.SelectAID(cmd); aid != nil {
		f.offHost = nil
		owner := e.owner(aid)
		if f.selected != nil && (owner == nil || owner.ID != f.selected.ID) {
			e.leave(f, ui.NFCDeactivatedDeselected)
			f.left = false
		}
		if owner == nil {
			f.selected, f.lastSW = nil, 0x6A82
			f.exchanges++
			_ = e.ctl.Respond(nfc.SWNotFound)
			return
		}
		f.selected, f.aid = owner, append([]byte(nil), aid...)
	}
	if f.selected == nil {
		f.lastSW = 0x6F00
		f.exchanges++
		_ = e.ctl.Respond(nfc.SWUnknown)
		return
	}
	f.waiting = true
	e.emit(svc.NFCEvent{Event: svc.NFCEventAPDU, Session: f.session, App: f.selected.App, Card: f.selected.Card,
		AID: strings.ToUpper(hex.EncodeToString(f.aid)), APDU: strings.ToUpper(hex.EncodeToString(cmd))})
}

// leave tells the app whose card the reader's commands went to that the
// reader is done with it, once per selection.
func (e *engine) leave(f *field, reason string) {
	if f.selected == nil || f.left {
		return
	}
	f.left = true
	e.emit(svc.NFCEvent{Event: svc.NFCEventDeactivated, Session: f.session, App: f.selected.App, Card: f.selected.Card, Reason: reason})
}

func (e *engine) reply(session, app, apdu string) error {
	f := e.f
	if f == nil || f.session != session || !f.waiting {
		return errors.New("no command of this session is waiting (the reader may have gone)")
	}
	if f.selected == nil || f.selected.App != app {
		return errors.New("the command is not for this app")
	}
	resp, err := hex.DecodeString(apdu)
	if err != nil || len(resp) < 2 || len(resp) > 4096 {
		return errors.New("the answer is 2 to 4096 bytes in hex, ending with the status word")
	}
	f.waiting = false
	f.exchanges++
	f.lastSW = nfc.SW(resp)
	return e.ctl.Respond(resp)
}

// finish judges the field that ended. A reader that spoke no ISO-DEP read
// the door card's UID: it accepted it when it halted it and did not poll
// it again. Else an app's card was served when the last command was
// answered without an error. A reader that never activated the phone and
// sent it nothing (one polling a technology or system code no card
// answers, or a field the phone only passed through) judged no card.
func (e *engine) finish() {
	f := e.f
	e.last = nil
	if f == nil || !f.decided {
		return
	}
	e.last = f.card
	if f.offHost != nil && f.selected == nil {
		e.last = f.offHost
		e.outcome(f, f.offHost, true, "")
		return
	}
	if f.selected == nil && f.blocked != nil {
		if !f.told {
			reason := e.usable(f.blocked)
			if reason == "" && e.noRoom[f.blocked.ID] {
				reason = "no room"
			}
			e.emit(svc.NFCEvent{Event: svc.NFCEventResult, Card: f.blocked.ID, Name: f.blocked.Name, Kind: f.blocked.Kind, Reason: reason})
		}
		return
	}
	if f.exchanges == 0 && f.door != nil {
		e.last = f.door
		if f.activations == 0 {
			return
		}
		ok := f.activations == 1 && f.halted
		reason := ""
		if !ok {
			reason = "refused"
		}
		e.outcome(f, f.door, ok, reason)
		return
	}
	served := f.selected
	if served == nil {
		served = f.card
	}
	if served == nil {
		return
	}
	e.last = served
	if f.exchanges == 0 && !f.waiting && f.activations == 0 {
		return
	}
	reason := ""
	switch {
	case f.waiting:
		reason = "timeout"
	case f.exchanges == 0:
		reason = "no command"
	case !nfc.SWDone(f.lastSW):
		reason = fmt.Sprintf("status %04X", f.lastSW)
	}
	e.outcome(f, served, reason == "", reason)
}

func (e *engine) outcome(f *field, c *card, ok bool, reason string) {
	if ok {
		e.pending, e.failed, e.explicit = "", map[string]time.Time{}, ""
		if c.Kind == kindDoor {
			e.record(c.ID, f.sig)
		}
		e.emit(svc.NFCEvent{Event: svc.NFCEventResult, OK: true, Card: c.ID, Name: c.Name, Kind: c.Kind})
		return
	}
	now := e.now()
	e.failed[c.ID] = now
	if c.Kind != kindDoor && f.card != nil && f.card.Kind != kindDoor {
		e.failed[f.card.ID] = now
	}
	var next *card
	for _, x := range e.ranked(f.hint, f.sig) {
		switch {
		case c.Kind == kindDoor && x.Kind != kindDoor:
			// The app cards had their ISO-DEP already: a door wants another UID.
			continue
		case c.Kind != kindDoor && x.Kind != kindDoor && !shares(x, f.aid):
			// Every app card that may answer was there already: another
			// only helps when it shares the AID the reader selected.
			continue
		}
		next = x
		break
	}
	ev := svc.NFCEvent{Event: svc.NFCEventResult, Card: c.ID, Name: c.Name, Kind: c.Kind, Reason: reason}
	e.pending = ""
	if next != nil {
		e.pending, e.pendingUntil = next.ID, now.Add(failMemory)
		ev.Next, ev.NextName = next.ID, next.Name
		if e.explicit != "" && now.Before(e.explicitUntil) {
			e.explicit, e.explicitUntil = next.ID, now.Add(time.Minute)
		}
	}
	e.emit(ev)
}

func dates(ds []string) map[string]bool {
	out := map[string]bool{}
	for _, d := range ds {
		out[d] = true
	}
	return out
}

func shares(c *card, aid []byte) bool {
	for _, a := range c.AIDs {
		if aid != nil && bytes.Equal(a, aid) {
			return true
		}
	}
	return false
}

func (e *engine) setPolicy(p svc.NFCPolicyArgs) {
	e.pol, e.zoned = p, true
	e.tellPower()
	e.daysOff, e.workdays = dates(p.DaysOff), dates(p.Workdays)
	e.apps = nil
	for _, a := range p.Cards {
		c := &card{ID: a.App + "/" + a.Card, Name: a.Name, Kind: a.Category, App: a.App, AppName: a.AppName, Card: a.Card,
			RequiresUnlock: a.RequiresUnlock, CanExpress: a.Express && a.Category == kindOther, SE: a.SE}
		if c.SE {
			c.Reader = cmp.Or(a.SEReader, ui.SEReaderESE)
			for _, v := range a.SERoutes {
				if r, ok := seRoute(v); ok {
					c.Routes = append(c.Routes, r)
				}
			}
		}
		if c.Kind != kindPayment && c.Kind != kindOther {
			continue
		}
		for _, s := range a.AIDs {
			if b, err := ui.ParseAID(s); err == nil {
				c.AIDs = append(c.AIDs, b)
			}
		}
		e.apps = append(e.apps, c)
	}
	e.redecide()
	e.syncTags()
}

// seRoute is the route an se_routes value asks for (ui.ParseNFCRoute);
// ok false for one the shell's check would have refused.
func seRoute(v string) (r nfc.OffHostRoute, ok bool) {
	kind, sc, err := ui.ParseNFCRoute(v)
	switch {
	case err != nil:
		return r, false
	case kind == ui.NFCRouteNFCA:
		r.Match = nfc.MatchNFCA
	case kind == ui.NFCRouteISODep:
		r.Match = nfc.MatchISODep
	default:
		r.Match, r.SystemCode = nfc.MatchFeliCa, sc
	}
	return r, true
}

// tellPower tells the controller the screen and lock state when it
// changed: it applies the routes to the secure element in it (identity).
func (e *engine) tellPower() {
	s := nfc.StateOf(e.pol.ScreenOn, e.pol.Locked)
	c, ok := e.ctl.(nfc.PowerStater)
	if !ok || s == e.power {
		return
	}
	if err := c.SetPowerState(s); err != nil {
		log.Printf("nfc: telling the controller the power state: %v", err)
		return
	}
	e.power = s
}

func (e *engine) present(id string, d time.Duration) error {
	if id == "" {
		e.explicit = ""
		e.redecide()
		return nil
	}
	c := e.find(id)
	if c == nil {
		return errors.New("no such card")
	}
	if why := e.usable(c); why != "" {
		return errors.New(why)
	}
	e.explicit, e.explicitUntil = c.ID, e.now().Add(min(max(d, time.Second), maxExplicit))
	e.redecide()
	return nil
}

func (e *engine) state() ui.NFCState {
	info := e.ctl.Info()
	s := ui.NFCState{Controller: info.Name, Simulated: info.Simulated, Observe: info.Observe, ReadOnly: info.ReadOnly, Enabled: e.st.Enabled,
		DefaultPayment: e.defaultPayment(), Express: e.st.Express, Foreground: e.st.Foreground, Cards: []ui.NFCCardInfo{},
		PaymentApps: []ui.NFCApp{}, DoorFirst: e.doorFirst()}
	if c := e.find(e.st.Express); c == nil || !c.CanExpress {
		s.Express = ""
	}
	// NoRoom: left out of what the controller answers as on its own (idle).
	cands, _ := e.choose(0, "")
	var first *card
	if len(cands) > 0 {
		first = cands[0]
	}
	_, _, _, full := e.identity(first, 0, cands)
	now := e.clock()
	for _, c := range e.ordered() {
		ci := ui.NFCCardInfo{ID: c.ID, Name: c.Name, Kind: c.Kind, App: c.App, AppName: c.AppName, CanExpress: c.CanExpress,
			Locked: e.lockedOK(c), LockedFixed: lockedFixed(c), SE: c.SE, NoRoom: slices.Contains(full, c),
			PowerOff: e.powerOffOK(c), CanPowerOff: e.canPowerOff(c)}
		if c.Kind == kindDoor && len(c.UID) > 0 {
			ci.UID = fmt.Sprintf("%X", c.UID[len(c.UID)-1:])
			ci.Usual = e.usual(c.ID, now)
		}
		s.Cards = append(s.Cards, ci)
		if c.Kind == kindPayment && (len(s.PaymentApps) == 0 || s.PaymentApps[len(s.PaymentApps)-1].ID != c.App) {
			s.PaymentApps = append(s.PaymentApps, ui.NFCApp{ID: c.App, Name: c.AppName})
		}
	}
	return s
}

// stateRes is state as an answer, with its version (svc.NFCStateRes). The
// monotonic clock is the version's floor, so a restarted nfcd answers
// above every answer of the process before it, whose last one the shell
// may still take after it connected again.
func (e *engine) stateRes() svc.NFCStateRes {
	e.version = max(e.version+1, monotonicNanos())
	return svc.NFCStateRes{NFCState: e.state(), Version: e.version}
}

// monotonicNanos is the time since the boot, not counting suspends.
func monotonicNanos() int64 {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts) != nil {
		return 0
	}
	return ts.Nano()
}

// forget drops the user's choices of an uninstalled app's cards (an app's
// card is app/card), so the next app installed under its id starts with
// none: neither the default for payments nor an express card answering
// readers with the phone locked.
// Not written, it answers the error and keeps them: the Shell asks again
// until it is (svcforget.go), and a forget that found nothing to drop
// would answer yes with them still on the disk.
func (e *engine) forget(app string) error {
	if app == "" {
		return nil
	}
	old := e.st.clone()
	mine := func(id string) bool { return strings.HasPrefix(id, app+"/") }
	n := len(e.st.Order) + len(e.st.Locked) + len(e.st.PowerOff)
	e.st.Order = slices.DeleteFunc(e.st.Order, mine)
	maps.DeleteFunc(e.st.Locked, func(id string, _ bool) bool { return mine(id) })
	maps.DeleteFunc(e.st.PowerOff, func(id string, _ bool) bool { return mine(id) })
	changed := n != len(e.st.Order)+len(e.st.Locked)+len(e.st.PowerOff)
	if e.st.DefaultPayment == app {
		e.st.DefaultPayment, changed = "", true
	}
	if mine(e.st.Express) {
		e.st.Express, changed = "", true
	}
	if !changed {
		return nil
	}
	if err := e.commit(old); err != nil {
		return err
	}
	e.redecide()
	e.syncTags()
	return nil
}

func (e *engine) set(a ui.NFCSetArgs) error {
	old := e.st.clone()
	switch a.Key {
	case ui.NFCSetCancelRead:
		e.cancelRead()
		return nil
	case ui.NFCSetAddDoor:
		return e.addRead(a.Name)
	case ui.NFCSetRename:
		return e.renameDoor(a.Card, a.Name)
	case ui.NFCSetDelete:
		return e.deleteDoor(a.Card)
	case ui.NFCSetEnabled:
		e.st.Enabled = a.On
	case ui.NFCSetForeground:
		e.st.Foreground = a.On
	case ui.NFCSetPayment:
		if a.App != "" && !e.hasPayment(a.App) {
			return errors.New("that app has no payment card")
		}
		e.st.DefaultPayment = a.App
	case ui.NFCSetExpress:
		if c := e.find(a.Card); a.Card != "" && (c == nil || !c.CanExpress) {
			return errors.New("that card cannot be an express transit card")
		}
		e.st.Express = a.Card
	case ui.NFCSetLocked:
		c := e.find(a.Card)
		if c == nil || lockedFixed(c) {
			return errors.New("that card cannot answer while the phone is locked")
		}
		if e.st.Locked == nil {
			e.st.Locked = map[string]bool{}
		}
		e.st.Locked[c.ID] = a.On
	case ui.NFCSetPowerOff:
		c := e.find(a.Card)
		if c == nil || a.On && !e.canPowerOff(c) {
			return errors.New("that card cannot answer while the phone is off")
		}
		if e.st.PowerOff == nil {
			e.st.PowerOff = map[string]bool{}
		}
		if a.On {
			e.st.PowerOff[c.ID] = true
		} else {
			delete(e.st.PowerOff, c.ID)
		}
	case ui.NFCSetMove:
		all := e.ordered()
		i := -1
		for k, c := range all {
			if c.ID == a.Card {
				i = k
			}
		}
		j := i + a.By
		if i < 0 || j < 0 || j >= len(all) || (a.By != 1 && a.By != -1) {
			return errors.New("the card cannot move there")
		}
		all[i], all[j] = all[j], all[i]
		e.st.Order = e.st.Order[:0]
		for _, c := range all {
			e.st.Order = append(e.st.Order, c.ID)
		}
	default:
		return fmt.Errorf("unknown key %q", a.Key)
	}
	// Refused, the controller is not told: it stays as the old state has it.
	if err := e.commit(old); err != nil {
		return err
	}
	e.applyEnabled(func() {
		e.redecide()
		e.syncTags()
	})
	return nil
}

// applyEnabled runs apply, which makes the controller listen or stop as
// NFC is on or off, with the controller's wake-up taken before it listens
// and given back once it stopped: the I2C core arms a "wakeup-source"
// controller's interrupt from its probe on, and one holding the line up
// would call off every suspend while NFC is off.
func (e *engine) applyEnabled(apply func()) {
	if e.st.Enabled {
		e.setWake(true)
	}
	apply()
	if !e.st.Enabled {
		e.setWake(false)
	}
}

// stop gives the controller's wake-up back as nfcd ends: nothing reads
// the controller after it.
func (e *engine) stop() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.setWake(false)
	e.wake = nil
}

func (e *engine) setWake(on bool) {
	if e.wake == nil || e.wakeTold && e.woke == on {
		return
	}
	err := e.wake(on)
	switch {
	case errors.Is(err, nfc.ErrNoWakeup):
		log.Printf("a reader cannot wake the suspended phone: %v", err)
		e.wake = nil
	case err != nil:
		log.Printf("nfc: the controller's wake-up: %v", err)
	default:
		e.wakeTold, e.woke = true, on
	}
}

// readDoor is the card pack's reader mode, the controller polling outside
// the engine's lock until a card answers, d is up or cancel_read: a door
// card that can be copied waits for add_door.
func (e *engine) readDoor(d time.Duration) ui.NFCRead {
	e.mu.Lock()
	r, err := e.readerBegin("")
	e.mu.Unlock()
	if err != nil {
		return ui.NFCRead{Result: ui.NFCReadNone}
	}
	e.tagsIdle()
	ctx, cancel := context.WithTimeout(r.ctx, d)
	t, err := e.ctl.Read(ctx)
	cancel()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.readerEnd(r, "done")
	e.read = nil
	uid := strings.ToUpper(hex.EncodeToString(t.UID))
	switch {
	case err != nil || !uidSize(len(t.UID)):
		return ui.NFCRead{Result: ui.NFCReadNone}
	case t.ISODep:
		return ui.NFCRead{Result: ui.NFCReadSmart}
	case t.Encrypted:
		return ui.NFCRead{Result: ui.NFCReadEncrypted}
	}
	for _, d := range e.st.Doors {
		if d.UID == uid {
			return ui.NFCRead{Result: ui.NFCReadDuplicate, Name: d.Name}
		}
	}
	e.read = &readCard{uid: uid, until: e.now().Add(readKeep)}
	return ui.NFCRead{Result: ui.NFCReadOK, UID: uid[len(uid)-2:]}
}

// uidSize: an ISO 14443-3A UID (NFCID1) is 4, 7 or 10 bytes.
func uidSize(n int) bool { return n == 4 || n == 7 || n == 10 }

func (e *engine) addRead(name string) error {
	r := e.read
	if r == nil || e.now().After(r.until) {
		return errors.New("no card was read (read it first)")
	}
	if _, err := e.addDoor(name, r.uid); err != nil {
		return err
	}
	e.read = nil
	return nil
}

func cardName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if n := utf8.RuneCountInString(s); n == 0 || n > 24 || strings.ContainsAny(s, "\n\t") {
		return "", errors.New("a name of 1 to 24 characters")
	}
	return s, nil
}

func (e *engine) addDoor(name, uid string) (ui.NFCCardInfo, error) {
	name, err := cardName(name)
	if err != nil {
		return ui.NFCCardInfo{}, err
	}
	b, err := hex.DecodeString(uid)
	if err != nil || !uidSize(len(b)) {
		return ui.NFCCardInfo{}, errors.New("a UID of 4, 7 or 10 bytes")
	}
	for _, d := range e.st.Doors {
		if strings.EqualFold(d.UID, uid) {
			return ui.NFCCardInfo{}, fmt.Errorf("already in the card pack as %q", d.Name)
		}
	}
	old := e.st.clone()
	e.st.NextDoor++
	d := door{ID: fmt.Sprintf("door:%d", e.st.NextDoor), Name: name, UID: strings.ToUpper(uid)}
	e.st.Doors = append(e.st.Doors, d)
	if err := e.commit(old); err != nil {
		return ui.NFCCardInfo{}, err
	}
	e.redecide()
	return ui.NFCCardInfo{ID: d.ID, Name: d.Name, Kind: kindDoor, UID: d.UID[len(d.UID)-2:]}, nil
}

func (e *engine) renameDoor(id, name string) error {
	name, err := cardName(name)
	if err != nil {
		return err
	}
	for i := range e.st.Doors {
		if e.st.Doors[i].ID == id {
			old := e.st.clone()
			e.st.Doors[i].Name = name
			return e.commit(old)
		}
	}
	return errors.New("no such door card")
}

func (e *engine) deleteDoor(id string) error {
	for i, d := range e.st.Doors {
		if d.ID != id {
			continue
		}
		old := e.st.clone()
		e.st.Doors = append(e.st.Doors[:i], e.st.Doors[i+1:]...)
		taps := e.st.Taps[:0]
		for _, t := range e.st.Taps {
			if t.Card != id {
				taps = append(taps, t)
			}
		}
		e.st.Taps = taps
		readers := e.st.Readers[:0]
		for _, r := range e.st.Readers {
			if r.Card != id {
				readers = append(readers, r)
			}
		}
		e.st.Readers = readers
		delete(e.st.Locked, id)
		if err := e.commit(old); err != nil {
			return err
		}
		if e.explicit == id {
			e.explicit = ""
		}
		if e.pending == id {
			e.pending = ""
		}
		e.redecide()
		return nil
	}
	return errors.New("no such door card")
}
