package chargercmd

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/shell"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// Emergency calls from the data locked screen (43-phone-partitions.md
// §11.6): phone-telephonyd runs whatever phone-datakeys holds back (it is
// held back for no directory, §11.11 item 8 (b)), and phone-charger, root
// as the Shell, reaches its socket as the Shell's systemDial does. The
// emergency numbers where the phone is come from telephonyd's status, one
// is dialled on OK (the call key, the power key), the call's states come
// from its events, and OK on Hang up or the end key hangs it up, as on
// the Shell's call screen, whose controls the call page has too
// (callctl.go). Only those numbers are dialled: the keypad only sends
// tones into the connected call, and dial refuses any other. The call's
// sound is phone-audiod's, which follows telephonyd's calls itself
// (programs/audiod's followCalls) once phone-datalocked.service has
// started it. A call that rings in meanwhile (the emergency service
// calling back) is shown and answered on the call page (callback.go).

// The data locked screen's pages.
const (
	pageLocked = ""     // why the data is locked, the ways out
	pageSOS    = "sos"  // the emergency numbers
	pageCall   = "call" // the call placed from here, or answered
	pageRing   = "ring" // a call ringing in
)

// actSOS is the data locked page's row that opens the emergency numbers.
const actSOS = "sos"

// sosFallback are the numbers offered while telephonyd has said none (not
// connected yet): those it takes for emergency numbers everywhere, as the
// Shell's emergencyNumbers.
var sosFallback = []string{"112", "911"}

// telRetry: telephonyd is looked for again this long after it went away
// or was not there (the Shell's startTelephony). telDialWait,
// telHangupWait and svcWait: how long a dial, a hang-up and any other
// request may take to be answered (the Shell's svcDeadline for them).
var (
	telRetry      = 500 * time.Millisecond
	telDialWait   = time.Minute
	telHangupWait = 10 * time.Second
	svcWait       = 15 * time.Second
)

// errNoTelephonyd: its socket is not there.
var errNoTelephonyd = errors.New("no telephony service")

// telStatus is what of telephonyd's status the screen uses: the
// emergency numbers where the phone is and the country they are of ("" for
// none of its own).
type telStatus struct {
	Emergency        []string `json:"emergency_numbers"`
	EmergencyCountry string   `json:"emergency_country"`
}

// telLine is a line from telephonyd: a reply (id) or an event.
type telLine struct {
	ID     int             `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Event  string          `json:"event"`
	Call   *ui.TelCall     `json:"call"`
	Status *telStatus      `json:"status"`
}

// The subscription's requests besides subscribe.
const (
	telStatusReq = 2
	telCallsReq  = 3
)

// dialer places, answers and ends the screen's call and works its mute
// and keypad tones; the answers come back as events (dataLocked.dialed,
// dataLocked.answered, dataLocked.hungUp; the call's own for the others).
type dialer interface {
	dial(number string)
	answer(id string)
	hangup(id string)
	mute(id string, on bool)
	dtmf(id, tones string)
}

// telephony is phone-telephonyd as the screen reaches it: a subscription
// kept open, and a connection of its own for each request (the Shell's
// telRPC); mutes and tones go one after another (inTurn), so that two
// keys reach it as pressed. What it hears comes to the loop on events,
// each run in a turn of its own.
type telephony struct {
	sock   string
	events chan func(d *dataLocked, now time.Time)
	turn   chan<- func()
}

func newTelephony(sock string) *telephony {
	return &telephony{sock: sock, events: make(chan func(*dataLocked, time.Time), 16), turn: inTurn()}
}

// follow keeps the subscription, connecting again after telephonyd went
// away (a restart, a crash) or while it is not there yet.
func (t *telephony) follow() {
	for {
		if nc, err := net.Dial("unix", t.sock); err == nil {
			t.session(nc)
			t.events <- func(d *dataLocked, now time.Time) { d.telLost(now) }
		}
		time.Sleep(telRetry)
	}
}

func (t *telephony) session(nc net.Conn) {
	conn := wire.New(nc)
	defer conn.Close()
	if conn.Send(wire.RPC{ID: 1, Method: wire.Subscribe}) != nil || conn.Send(wire.RPC{ID: telStatusReq, Method: svc.TelStatus}) != nil ||
		conn.Send(wire.RPC{ID: telCallsReq, Method: svc.TelCalls}) != nil {
		return
	}
	for {
		var l telLine
		if conn.Recv(&l) != nil {
			return
		}
		var st telStatus
		var calls []ui.TelCall
		switch {
		case l.ID == telStatusReq && l.OK && json.Unmarshal(l.Result, &st) == nil:
			t.events <- func(d *dataLocked, now time.Time) { d.telUp(now, st) }
		case l.ID == telCallsReq && l.OK && json.Unmarshal(l.Result, &calls) == nil:
			t.events <- func(d *dataLocked, now time.Time) { d.telCalls(now, calls) }
		case l.Event == svc.TelEventStatus && l.Status != nil:
			st = *l.Status
			t.events <- func(d *dataLocked, now time.Time) { d.telUp(now, st) }
		case l.Event == svc.TelEventCall && l.Call != nil:
			call := *l.Call
			t.events <- func(d *dataLocked, now time.Time) { d.telCall(now, call) }
		}
	}
}

func (t *telephony) dial(number string) {
	go func() {
		var res map[string]string
		err := t.rpc(svc.TelDial, ui.DialArgs{Number: number}, &res, telDialWait)
		t.events <- func(d *dataLocked, now time.Time) { d.dialed(now, number, res["call_id"], err) }
	}()
}

func (t *telephony) answer(id string) {
	go func() {
		err := t.rpc(svc.TelAnswer, ui.CallIDArgs{CallID: id}, nil, svcWait)
		t.events <- func(d *dataLocked, now time.Time) { d.answered(now, id, err) }
	}()
}

func (t *telephony) hangup(id string) {
	go func() {
		err := t.rpc(svc.TelHangup, ui.CallIDArgs{CallID: id}, nil, telHangupWait)
		t.events <- func(d *dataLocked, now time.Time) { d.hungUp(now, id, err) }
	}()
}

func (t *telephony) mute(id string, on bool) {
	t.turn <- func() {
		if err := t.rpc(svc.TelMute, ui.CallIDArgs{CallID: id, On: on}, nil, svcWait); err != nil {
			t.events <- func(d *dataLocked, _ time.Time) { d.log("emergency call %s: mute %s: %v", id, onOff(on), err) }
		}
	}
}

func (t *telephony) dtmf(id, tones string) {
	t.turn <- func() {
		if err := t.rpc(svc.TelDTMF, ui.DTMFArgs{CallID: id, Tones: tones}, nil, svcWait); err != nil {
			t.events <- func(d *dataLocked, _ time.Time) { d.log("emergency call %s: keypad tone not sent: %v", id, err) }
		}
	}
}

func (t *telephony) rpc(method string, params, out any, wait time.Duration) error {
	return rpcTo(t.sock, errNoTelephonyd, method, params, out, wait)
}

// rpcTo is a request on a connection of its own to the service on sock,
// none where its socket is not there.
func rpcTo(sock string, none error, method string, params, out any, wait time.Duration) error {
	if _, err := os.Stat(sock); err != nil {
		return none
	}
	cl, err := wire.Dial(sock)
	if err != nil {
		return err
	}
	defer cl.Close()
	return cl.CallTimeout(method, params, out, wait)
}

// inTurn runs the functions sent to it one after another, on a goroutine
// of its own.
func inTurn() chan<- func() {
	turn := make(chan func(), 64)
	go func() {
		for f := range turn {
			f()
		}
	}()
	return turn
}

// settle waits until the functions sent to turn before it have run, for
// at most wait; false where they had not by then.
func settle(turn chan<- func(), wait time.Duration) bool {
	done := make(chan struct{})
	timeout := time.After(wait)
	select {
	case turn <- func() { close(done) }:
	case <-timeout:
		return false
	}
	select {
	case <-done:
		return true
	case <-timeout:
		return false
	}
}

// numbers are the emergency numbers offered, telephonyd's where it said
// them.
func (d *dataLocked) numbers() []string {
	if d.tel != nil && len(d.tel.Emergency) > 0 {
		return d.tel.Emergency
	}
	return sosFallback
}

func (d *dataLocked) where() string {
	switch {
	case d.tel == nil:
		return "phone-telephonyd not connected"
	case d.tel.EmergencyCountry == "":
		return "no country"
	}
	return strings.ToUpper(d.tel.EmergencyCountry)
}

func (d *dataLocked) openSOS() {
	d.page, d.focus = pageSOS, 0
	d.log("emergency numbers: %s (%s)", strings.Join(d.numbers(), " "), d.where())
}

// sosKey: up and down (the volume keys too) move along the numbers, OK,
// the call key or the power key dials the one focused, Back or the end
// key goes back to the data locked page.
func (d *dataLocked) sosKey(name string) {
	nums := d.numbers()
	switch name {
	case "up", "volup":
		d.focus = max(d.focus-1, 0)
	case "down", "voldown":
		d.focus = min(d.focus+1, len(nums)-1)
	case "enter", "power", "call":
		d.dial(nums[min(max(d.focus, 0), len(nums)-1)])
	case "esc", "f4":
		d.page, d.focus = pageLocked, slices.Index(lockedActs, actSOS)
	}
}

// dial places an emergency call to number, one of numbers(); any other is
// refused, and without telephonyd the screen says there is no service.
func (d *dataLocked) dial(number string) {
	switch {
	case !slices.Contains(d.numbers(), number):
		d.log("%s is not an emergency number here: not dialled", number)
		return
	case d.tel == nil:
		d.log("emergency call %s: no phone service (%s)", number, d.where())
		d.note = tr.T("Cannot call %s: no phone service", number)
		return
	}
	d.log("emergency call %s from the data locked screen", number)
	d.call, d.ending = &ui.TelCall{Number: number, Dir: "out", State: "dialing", Emergency: true}, false
	d.page, d.focus = pageCall, 0
	d.phone.dial(number)
}

// dialed: telephonyd answered the dial of number: the call's id, or why
// it did not go out, which the numbers' page says.
func (d *dataLocked) dialed(now time.Time, number, id string, err error) {
	if d.call == nil || d.call.ID != "" || d.call.Number != number {
		return
	}
	if err != nil {
		d.log("emergency call %s failed: %v", number, err)
		d.backToNumbers(number)
		d.note = sosRefusal(err, number)
		d.redraw(now)
		return
	}
	d.log("emergency call %s: call %s", number, id)
	d.call.ID = id
	if c, ok := d.calls[id]; ok {
		d.follow(now, c)
	}
	if d.call != nil && d.ending {
		d.phone.hangup(id)
	}
	d.redraw(now)
}

// sosBusy says telephonyd's refusals of a call beside another in the
// words the Shell has for them (its telBusyWords); "" for any other.
func sosBusy(msg string) string {
	switch msg {
	case "another call is being set up":
		return tr.T("The call is still connecting")
	case "a call is ringing":
		return tr.T("A call is ringing")
	case svc.TelErrEmergencyCall:
		return tr.T("An emergency call is in progress")
	case "two calls already":
		return tr.T("Two calls already")
	}
	return ""
}

// sosRefusal says why an emergency call did not go out as the Shell's
// systemDial does, never in telephonyd's words, which go to the log.
func sosRefusal(err error, number string) string {
	switch msg := err.Error(); {
	case errors.Is(err, errNoTelephonyd), msg == svc.TelErrNoModem, msg == svc.TelErrNoModemManager:
		return tr.T("Cannot call %s: no phone service", number)
	case sosBusy(msg) != "":
		return tr.T("Emergency call failed: %v", sosBusy(msg))
	}
	return tr.T("Emergency call failed: %v", tr.T("The modem did not place the call"))
}

// hangUp ends the screen's call, or declines it while it rings in.
func (d *dataLocked) hangUp() {
	if d.call == nil || d.ending {
		return
	}
	d.ending = true
	d.setRinging(false)
	switch {
	case d.call.ID == "":
		d.log("emergency call %s: hanging up once the dial is answered", d.call.Number)
		return
	case d.call.State == "incoming":
		d.log("incoming call %s: declining", d.call.ID)
	default:
		d.log("%s %s: hanging up", callWord(d.call), d.call.ID)
	}
	d.phone.hangup(d.call.ID)
}

func (d *dataLocked) hungUp(now time.Time, id string, err error) {
	switch {
	case err == nil:
		return
	case d.call == nil || d.call.ID != id:
		d.log("call %s: hanging up failed: %v", id, err)
		return
	}
	d.log("%s %s: hanging up failed: %v", callWord(d.call), id, err)
	d.ending = false
	d.note = tr.T("Hanging up failed: %v", err)
	d.setRinging(d.ringWanted())
	d.redraw(now)
}

// telUp: telephonyd connected, or its status changed (another country,
// another SIM): the numbers follow, the focus kept on the one it was on.
func (d *dataLocked) telUp(now time.Time, st telStatus) {
	was, focused := d.tel, d.focused()
	d.tel = &st
	if was == nil || !slices.Equal(was.Emergency, st.Emergency) {
		d.log("phone-telephonyd: emergency numbers %s (%s)", strings.Join(d.numbers(), " "), d.where())
	}
	if d.page == pageSOS {
		d.focus = max(0, slices.Index(d.numbers(), focused))
	}
	d.redraw(now)
}

func (d *dataLocked) telLost(now time.Time) {
	d.log("phone-telephonyd went away")
	d.tel = nil
	d.redraw(now)
}

// telCalls: telephonyd's calls as it (re)connected. The screen's call, if
// it no longer has it, went with the process before.
func (d *dataLocked) telCalls(now time.Time, calls []ui.TelCall) {
	has := false
	for _, c := range calls {
		d.telCall(now, c)
		has = has || d.call != nil && c.ID == d.call.ID
	}
	if d.call != nil && d.call.ID != "" && !has {
		ended := *d.call
		ended.State, ended.Reason = "ended", "failed"
		d.follow(now, ended)
	}
}

// telCall: a call's change. Only the screen's call is shown, and a call
// newly ringing in (ringIn); the others are kept by id for a dial whose
// answer comes after its first states.
func (d *dataLocked) telCall(now time.Time, call ui.TelCall) {
	if d.calls == nil {
		d.calls = map[string]ui.TelCall{}
	}
	was, had := d.calls[call.ID]
	d.calls[call.ID] = call
	switch {
	case d.call != nil && d.call.ID == call.ID:
		d.follow(now, call)
	case call.Dir == "in" && call.State == "incoming" && (!had || was.State != "incoming"):
		d.ringIn(now, call)
	}
}

func (d *dataLocked) follow(now time.Time, call ui.TelCall) {
	call.Dir = cmp.Or(call.Dir, d.call.Dir)
	if call.State != d.call.State {
		d.log("%s %s: %s", callWord(d.call), call.ID, strings.TrimSpace(call.State+" "+call.Reason))
	}
	// The Shell's cellSound: the ringback from "alerting" on, through a
	// "dialing" after it; the voice while the call is active.
	switch call.State {
	case "alerting":
		d.setRingback(true)
	case "dialing":
	default:
		d.setRingback(false)
	}
	d.setVoice(call.State == "active")
	if call.State != "ended" {
		if d.page == pageRing && call.State != "incoming" {
			d.page, d.focus, d.note = pageCall, 0, ""
		}
		*d.call = call
		d.answering = d.answering && call.State == "incoming"
		d.setRinging(d.ringWanted())
		d.redraw(now)
		return
	}
	in := call.Dir == "in"
	if in {
		d.backFromRing()
	} else {
		d.backToNumbers(call.Number)
	}
	clear(d.calls)
	switch {
	case in && call.Reason == "missed":
		d.note = tr.T("Missed call")
	case in && call.Reason == "rejected":
		d.note = tr.T("Declined")
	case !in && call.Reason == "failed":
		d.note = tr.T("Emergency call failed: %v", tr.T("The modem did not place the call"))
	default:
		d.note = tr.T("Call ended")
	}
	d.redraw(now)
}

// callOver: the call is over or never was. Its ring and tones stop, and
// the sound goes back to the earpiece the next call starts on (the
// Shell's callAudioBack).
func (d *dataLocked) callOver() {
	d.call, d.ending, d.answering = nil, false, false
	d.setRinging(false)
	d.setRingback(false)
	d.setVoice(false)
	if d.speaker {
		d.speaker = false
		d.sound.route(false)
	}
}

// backToNumbers: the call placed from here is over or never was; the
// numbers' page again, the number called focused.
func (d *dataLocked) backToNumbers(number string) {
	d.callOver()
	d.page, d.focus = pageSOS, max(0, slices.Index(d.numbers(), number))
}

// callWord names the screen's call in the log by its direction (nil:
// the call is over).
func callWord(c *ui.TelCall) string {
	if c != nil && c.Dir == "in" {
		return "incoming call"
	}
	return "emergency call"
}

// redraw: something changed that a lit screen shows.
func (d *dataLocked) redraw(now time.Time) {
	if d.on {
		d.draw(now)
	}
}

// sosPage is the emergency numbers: what the last try came to, whether
// there is a phone service, and a row for each number.
func (d *dataLocked) sosPage(f *shell.Frame, text func(s, style string)) {
	if d.note != "" {
		text(d.note, ui.StyleAccent)
	}
	if d.tel == nil {
		text(tr.T("No phone service"), ui.StyleDim)
	}
	text(tr.T("Only emergency numbers can be called from here."), "")
	for i, n := range d.numbers() {
		node := shell.FrameNode{ID: "sos:" + n, Kind: ui.KindItem, Title: n, Sel: -1, Focused: i == d.focus}
		if node.Focused {
			f.Focus, f.Soft[1] = len(f.Body), tr.T("Call")
		}
		f.Body = append(f.Body, node)
	}
	f.Soft[2] = tr.T("Back")
}

// callPage is the call placed from here or answered as the Shell's call
// screen shows it: the number, its state, whether it is muted and on the
// speaker, the keypad's tones sent, and its controls as rows (callRows).
func (d *dataLocked) callPage(f *shell.Frame, text func(s, style string), now time.Time) {
	text(cmp.Or(d.call.Number, tr.T("Unknown number")), ui.StyleBig)
	text(callState(*d.call, d.ending, now), ui.StyleAccent)
	var flags []string
	if d.call.Muted {
		flags = append(flags, tr.T("Muted"))
	}
	if d.speaker {
		flags = append(flags, tr.T("Speaker"))
	}
	if len(flags) > 0 {
		text(strings.Join(flags, " · "), ui.StyleDim)
	}
	if d.call.DTMF != "" {
		text(tr.T("Keys sent: %s", d.call.DTMF), ui.StyleDim)
	}
	if d.note != "" {
		text(d.note, ui.StyleAccent)
	}
	rows := d.callRows()
	for i, row := range rows {
		node := shell.FrameNode{ID: row, Kind: ui.KindItem, Title: d.callLabel(row), Sel: -1, Focused: i == min(d.focus, len(rows)-1)}
		if node.Focused {
			f.Focus, f.Soft[1] = len(f.Body), node.Title
		}
		f.Body = append(f.Body, node)
	}
}

// callState is a call's state as the dialer's call screen words it.
func callState(c ui.TelCall, ending bool, now time.Time) string {
	switch {
	case ending:
		return tr.T("Ending call…")
	case c.State == "dialing" && c.Waiting == ui.TelWaitRadio:
		return tr.T("Turning on the radio…")
	case c.State == "dialing" && c.Waiting == ui.TelWaitModem:
		return tr.T("Waiting for the modem…")
	case c.State == "alerting":
		return tr.T("Ringing…")
	case c.State == "active", c.State == "held":
		s := tr.T("In call")
		if c.State == "held" {
			s = tr.T("On hold")
		}
		if c.Connected > 0 {
			sec := max(0, now.Unix()-c.Connected)
			s += fmt.Sprintf(" %02d:%02d", sec/60, sec%60)
		}
		return s
	}
	return tr.T("Calling…")
}
