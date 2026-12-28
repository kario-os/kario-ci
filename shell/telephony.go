package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/phonenum"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// Telephony comes from phone-telephonyd (C++23, docs/04). The shell keeps one
// subscription open: network status feeds the status bar and an incoming
// call raises the system call screen whatever is in front. SMS reach the
// shell from phone-smsd, which takes them from telephonyd (messaging.go).
// Apps reach telephony only through the broker. Without telephonyd the
// shell runs on with "no service".

const (
	appDialer   = "com.phone.dialer"
	appMessages = "com.phone.messages"
)

type telStatus struct {
	// Backend is telephonyd's modem: "sim" for its simulated one.
	Backend    string `json:"backend"`
	Registered bool   `json:"registered"`
	Operator   string `json:"operator"`
	RAT        string `json:"rat"`
	Signal     int    `json:"signal"`
	Own        string `json:"own"`
	Sim        string `json:"sim"`       // ready | pin | puk | locked | absent | error
	SimTries   int    `json:"sim_tries"` // PIN / PUK attempts left
	PinLock    bool   `json:"pin_lock"`  // the SIM asks for its PIN at power-on
	IMEI       string `json:"imei"`      // "" while the baseband has not said
	// The radio (off: airplane mode), the data switch, the data link
	// (connected | idle | roaming | off) and its interfaces (airplane.go);
	// roaming (national | international), the data and national roaming
	// switches, the APN in use and the link's addressing, and the MMS
	// access point's link while it is up beside it (cellnet.go).
	Radio           bool      `json:"radio"`
	Data            bool      `json:"data"`
	DataState       string    `json:"data_state"`
	DataIfaces      []string  `json:"data_ifaces"`
	Roaming         string    `json:"roaming"`
	DataRoaming     bool      `json:"data_roaming"`
	NationalRoaming bool      `json:"national_roaming"`
	DataAPN         string    `json:"data_apn"`
	DataIP          *cellLink `json:"data_ip"`
	MMSLink         *cellLink `json:"mms_link"`
	// Emergency: the emergency numbers where the phone is (docs/04): 112,
	// 911, the SIM's, the network's and the country's own; the country
	// (ISO 3166, "" for none of its own) and what said it (network, cell,
	// last-network, located, region).
	Emergency        []string `json:"emergency_numbers,omitempty"`
	EmergencyCountry string   `json:"emergency_country,omitempty"`
	EmergencyFrom    string   `json:"emergency_from,omitempty"`
	// NetMCC, CellMCC, LastMCC: the mobile country codes of the network
	// registered on, of a cell within reach and of the last network seen;
	// Located the country of the Shell's last fix (located.go): the clues
	// EmergencyFrom names.
	NetMCC  string `json:"net_mcc,omitempty"`
	CellMCC string `json:"cell_mcc,omitempty"`
	LastMCC string `json:"last_mcc,omitempty"`
	Located string `json:"located,omitempty"`
	// IMS: the modem's IMS (VoLTE) registration (ui.IMSRegistered ...),
	// known only while registered on 4G or 5G.
	IMS string `json:"ims"`
}

type telEvent struct {
	ID     int             `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Event  string          `json:"event"`
	Call   *ui.TelCall     `json:"call"`
	Status *telStatus      `json:"status"`
	Err    string          `json:"err"`
	// A USSD event's: notify | input | done, and what the network says.
	State string `json:"state"`
	Text  string `json:"text"`
}

func (c *Core) telSock() string { return filepath.Join(c.cfg.RunDir, svc.TelephonydSock) }

// telCallsReq asks a (re)connected telephonyd for its calls (telCallsNow).
const telCallsReq = 3

// telLostGrace is how long the calls of a telephonyd that went away stay
// on screen: one that restarts says within it which of them it still has.
const telLostGrace = 5 * time.Second

// startTelephony subscribes to telephonyd, reconnecting if it restarts.
func (c *Core) startTelephony() {
	go func() {
		var conns atomic.Int64
		for !c.stopping.Load() {
			nc, err := net.Dial("unix", c.telSock())
			if err != nil {
				time.Sleep(500 * time.Millisecond)
				continue
			}
			n := conns.Add(1)
			conn := eventConn(nc)
			_ = conn.Send(wire.RPC{ID: 1, Method: wire.Subscribe})
			_ = conn.Send(wire.RPC{ID: 2, Method: "status"})
			_ = conn.Send(wire.RPC{ID: telCallsReq, Method: svc.TelCalls})
			for {
				var ev telEvent
				if err := conn.Recv(&ev); err != nil {
					break
				}
				c.Post(func() { c.telEvent(ev) })
			}
			nc.Close()
			// A telephonyd started again may give a cut dial's id to a new
			// call (the simulated modem counts from c1 again).
			c.Post(func() { c.tel, c.cutCells, c.locale.telRegion = nil, nil, "" })
			time.AfterFunc(telLostGrace, func() {
				c.Post(func() {
					if conns.Load() == n && !c.stopping.Load() {
						c.telCallsNow(nil)
					}
				})
			})
			time.Sleep(500 * time.Millisecond)
		}
	}()
}

// telCallsNow follows the calls telephonyd has as it (re)connects; nil:
// it did not come back. A call the Shell had that it does not have went
// with the process before: it ends on screen, and its sounds with it, as
// a failed call (one still ringing as a missed one), not left up forever.
func (c *Core) telCallsNow(calls []ui.TelCall) {
	has := map[string]bool{}
	for _, call := range calls {
		prev, ok := c.cells[call.ID]
		if !ok && call.State == "ended" {
			continue
		}
		has[call.ID] = true
		if !ok || prev.State != call.State {
			c.cellCall(call)
		}
	}
	for id, call := range c.cells {
		if has[id] {
			continue
		}
		c.log.Printf("call %s (%s): telephonyd no longer has it", id, call.State)
		call.State, call.Reason, call.Ended = "ended", "failed", time.Now().Unix()
		if call.Dir == "in" && call.Connected == 0 {
			call.Reason = "missed"
		} else {
			call.Error, call.Cause = tr.T("the phone service stopped"), ui.TelWhyService
		}
		c.cellCall(call)
	}
}

func (c *Core) telEvent(ev telEvent) {
	switch {
	case ev.ID == telCallsReq && ev.OK:
		var calls []ui.TelCall
		if json.Unmarshal(ev.Result, &calls) == nil {
			c.telCallsNow(calls)
		}
	case ev.ID == 2 && ev.OK:
		var st telStatus
		if json.Unmarshal(ev.Result, &st) == nil {
			link, sos := c.mobileLink(), c.emergencyNumbers()
			c.tel = &st
			c.emergencyChanged(sos)
			c.simCheck()
			c.syncRadio()
			c.telScreen()
			c.telRegion()
			c.applyCellLink()
			c.roamNotify()
			// A dialer that read the call log while telephonyd was away (a
			// restart, a slow boot) got an error: it reads it again.
			if d := c.appByID(appDialer); d != nil && d.running {
				d.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventTelLog})
			}
			if c.mobileLink() != link {
				c.pushNetCheck(false)
			}
		}
	case ev.Event == svc.TelEventStatus && ev.Status != nil:
		data := c.tel != nil && c.tel.DataState == "connected"
		link, sos := c.mobileLink(), c.emergencyNumbers()
		c.tel = ev.Status
		c.emergencyChanged(sos)
		c.simCheck()
		c.applyDataCut()
		c.applyCellLink()
		c.roamNotify()
		if data != (c.tel.DataState == "connected") {
			c.netChanged()
		}
		if c.mobileLink() != link {
			c.pushNetCheck(false)
		}
	case ev.Event == svc.TelEventUnlock:
		c.simUnlocked(ev.OK)
	case ev.Event == svc.TelEventPin:
		c.simPinSet(ev.OK, ev.Err)
	case ev.Event == svc.TelEventCall && ev.Call != nil:
		c.cellCall(*ev.Call)
	case ev.Event == svc.TelEventUSSD:
		c.networkUSSD(ui.USSDReply{State: ev.State, Text: ev.Text})
	}
}

// networkUSSD is a USSD message the network started (a notice, or a
// question waiting for a reply): the dialer shows it, in front, as phones
// pop such messages up.
func (c *Core) networkUSSD(r ui.USSDReply) {
	d := c.appByID(appDialer)
	if d == nil {
		return
	}
	raw, _ := json.Marshal(r)
	if r.State != "done" {
		c.Launch(d, "")
	}
	c.deliver(d, ui.Msg{T: ui.MsgEvent, Event: ui.EventUSSD, Value: string(raw)})
}

func (c *Core) cellCall(call ui.TelCall) {
	if c.blockCall(call) {
		return
	}
	c.emergencyRadio(call)
	call.Name = c.contactName(call.Number)
	if c.cells == nil {
		c.cells = map[string]ui.TelCall{}
	}
	c.cellSound(call)
	prev, had := c.cells[call.ID]
	onScreen := c.cellOnScreen()
	if !had && call.Dir == "out" && call.State != "ended" && c.cutDialWaits() {
		c.cutCell(call.ID)
	}
	cut := c.cutCells[call.ID]
	c.sosCell(call)
	if call.State == "ended" {
		delete(c.cells, call.ID)
		delete(c.cutCells, call.ID)
		delete(c.endingCells, call.ID)
		c.endedOnPage()
		c.callTouchEnded()
		c.cellEnds = append(c.cellEnds[max(0, len(c.cellEnds)-7):], call.ID+" "+call.Reason)
	} else {
		c.cells[call.ID] = call
	}
	c.followProximity()
	if had {
		// The dialer said that a cut dial ended when the user hung it up.
		c.cellChanged(prev, call, onScreen || cut)
	}
	c.followCallRoute()
	for _, o := range c.overlays {
		if in, ok := o.(*cellIncomingOverlay); ok && in.call.ID == call.ID && call.State != "incoming" {
			c.popOverlay(o)
			break
		}
	}
	if call.Dir == "in" && call.State == "incoming" {
		c.pushOverlay(&cellIncomingOverlay{call: call, at: time.Now()})
	}
	dialer := c.appByID(appDialer)
	if call.State == "ended" && call.Dir == "in" && call.Reason == "missed" && dialer != nil {
		c.addNotif(dialer, ui.Notification{ID: "missed:" + call.Number, Title: tr.T("Missed call"), Body: displayName(call)})
	}
	if call.Dir == "out" && !had && dialer != nil {
		c.dropMissed(dialer, call.Number)
	}
	if dialer != nil && dialer.running {
		c.sendCallHint()
		raw, _ := json.Marshal(call)
		dialer.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventTelCall, Value: string(raw)})
	}
	c.outerUpdate()
}

// dropMissed takes the dialer's missed-call notifications of number out of
// the centre: the user is calling it back.
func (c *Core) dropMissed(dialer *App, number string) {
	for _, n := range slices.Clone(c.notifs) {
		if from, ok := strings.CutPrefix(n.n.ID, "missed:"); ok && n.app == dialer && phonenum.Match(from, number, phonenum.Default()) {
			c.dropNotif(n)
		}
	}
}

func displayName(call ui.TelCall) string {
	if call.Name != "" {
		return call.Name + "  " + call.Number
	}
	return call.Number
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// telRPC is a one-off request to telephonyd (calls are rare; a fresh
// connection keeps the subscription stream free of replies).
func (c *Core) telRPC(method string, params, out any) error {
	if _, err := os.Stat(c.telSock()); err != nil {
		return errors.New("no telephony service")
	}
	cl, err := wire.Dial(c.telSock())
	if err != nil {
		return err
	}
	defer cl.Close()
	return cl.CallTimeout(method, params, out, svcDeadline(svc.Telephonyd, method))
}

// telScreen tells telephonyd whether the screen is on (TelScreenSet): at
// each change and as it connects, since it may have restarted. Each
// request says the screen as it is when its turn comes, so the last one
// sent says the last change.
func (c *Core) telScreen() {
	s := &c.screen
	s.telOn.Store(!s.off)
	if c.tel == nil {
		return
	}
	go func() {
		s.telMu.Lock()
		defer s.telMu.Unlock()
		if err := c.telRPC(svc.TelScreenSet, map[string]bool{"on": s.telOn.Load()}, nil); err != nil {
			c.log.Printf("telephony %s: %v", svc.TelScreenSet, err)
		}
	}()
}

// telRegion tells telephonyd the region in force, its last clue to which
// country's emergency numbers count where nothing better says, and the
// country of the last fix with its age, the clue before it (docs/04): as
// it connects, since it may have restarted, and at each change.
func (c *Core) telRegion() {
	r, l := c.region(), c.locatedNow()
	told := fmt.Sprintf("%s %s %d", r, l.Country, l.At)
	if c.tel == nil || told == c.locale.telRegion {
		return
	}
	c.locale.telRegion = told
	args := map[string]any{"region": r}
	if l.Country != "" {
		// A fix the clock has gone back past is long ago (ago).
		args["located"], args["located_age"] = l.Country, int64(ago(c.now(), time.Unix(l.At, 0))/time.Second)
	}
	go func() {
		if err := c.telRPC(svc.TelRegionSet, args, nil); err != nil {
			c.Post(func() {
				c.log.Printf("telephony %s %s: %v", svc.TelRegionSet, told, err)
				if c.locale.telRegion == told {
					c.locale.telRegion = ""
				}
			})
		}
	}()
}

// maxEmergencyDigits: the longest emergency number, a SIM's (EF_ECC holds
// six digits).
const maxEmergencyDigits = 6

// emergencyNumbers: the emergency numbers where the phone is, telephonyd's
// (docs/04: 120 in China, an ordinary number in the United States); 112
// and 911 without it.
func (c *Core) emergencyNumbers() []string {
	if c.tel != nil && len(c.tel.Emergency) > 0 {
		return c.tel.Emergency
	}
	return []string{"112", "911"}
}

// emergencyNumber: an emergency call, which goes out with the keypad or
// the SIM locked, without a SIM and in airplane mode.
func (c *Core) emergencyNumber(n string) bool {
	return n == "112" || n == "911" || slices.Contains(c.emergencyNumbers(), n)
}

// emergencyBegun: whether the digits typed so far may still become an
// emergency number.
func (c *Core) emergencyBegun(digits string) bool {
	begins := func(e string) bool { return strings.HasPrefix(e, digits) }
	return begins("112") || begins("911") || slices.ContainsFunc(c.emergencyNumbers(), begins)
}

// emergencyChanged: minor mode lets messages to the emergency numbers
// through, which phone-smsd is told again when they change (another
// country, another SIM).
func (c *Core) emergencyChanged(was []string) {
	if !slices.Equal(was, c.emergencyNumbers()) {
		c.smsOnly()
	}
}

// emergencyTyped: the longest emergency number the digits typed on the
// locked keypad end with, "" for none.
func (c *Core) emergencyTyped() string {
	n := ""
	for _, e := range c.emergencyNumbers() {
		if len(e) > len(n) && strings.HasSuffix(c.emergency, e) {
			n = e
		}
	}
	return n
}

// HasTelephony reports whether telephonyd is connected (loop goroutine).
func (c *Core) HasTelephony() bool { return c.tel != nil }

// TelHook drives the simulated baseband from selftest scripts.
func (c *Core) TelHook(method string, params any) error {
	return c.telRPC(method, params, nil)
}

// activeCell is the connected cellular call, if any.
func (c *Core) activeCell() *ui.TelCall {
	for _, call := range c.cells {
		if call.State == "active" || call.State == "held" {
			return &call
		}
	}
	return nil
}

func (c *Core) cellOnScreen() bool {
	d := c.appByID(appDialer)
	if d == nil || c.fg != d {
		return false
	}
	v := d.top()
	return v != nil && v.S.ID == "call"
}

// cellIncomingOverlay is the system incoming-call screen for the SIM line;
// the dialer only gets the call once the user answered.
type cellIncomingOverlay struct {
	call ui.TelCall
	at   time.Time
}

func (o *cellIncomingOverlay) key(c *Core, k Key) {
	switch k.Name {
	case KeyEnter:
		c.popOverlay(o)
		id := o.call.ID
		c.log.Printf("answering call %s", id)
		go func() {
			err := c.telRPC(svc.TelAnswer, ui.CallIDArgs{CallID: id}, nil)
			c.Post(func() {
				if err != nil {
					c.log.Printf("answering call %s failed: %v", id, err)
					c.showToast(tr.T("Answering failed: %v", err))
					return
				}
				if d := c.appByID(appDialer); d != nil {
					c.Launch(d, "call:"+id)
					d.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventTelOpen, Value: id})
				}
			})
		}()
	case KeyEsc:
		c.popOverlay(o)
		id := o.call.ID
		go func() { _ = c.telRPC(svc.TelHangup, ui.CallIDArgs{CallID: id}, nil) }()
	}
}

func (o *cellIncomingOverlay) render(c *Core, can *cv.Canvas) {
	W, H := c.cfg.W, c.cfg.H
	bg := cv.RGB{R: 16, G: 40, B: 30}
	can.Fill(0, 1, W, H-1, st(colFG, bg))
	center := func(y int, s string, sty cv.Style) {
		can.Text((W-cv.StringWidth(s))/2, y, s, sty, W)
	}
	center(4, c.incomingLine(), st(colDim, bg))
	center(7, firstNonEmpty(o.call.Name, o.call.Number), bold(st(colFG, bg)))
	if o.call.Name != "" {
		center(9, o.call.Number, st(colDim, bg))
	}
	dots := []string{"●  ○  ○", "○  ●  ○", "○  ○  ●"}
	center(12, dots[int(time.Since(o.at).Milliseconds()/500)%3], st(colOK, bg))
	if n := o.ringNote(c); n != "" {
		center(14, n, st(colDim, bg))
	}
	center(H-4, tr.T("Enter answer        Esc decline"), bold(st(colFG, bg)))
}

// ringNote says why the phone is not ringing aloud, or that answering
// holds the call in progress (call waiting).
func (o *cellIncomingOverlay) ringNote(c *Core) string {
	if call := c.liveCell(); call != nil && call.ID != o.call.ID && call.State == "active" {
		return tr.T("Answering puts %s on hold", firstNonEmpty(call.Name, call.Number))
	}
	switch {
	case c.silenced["ring:"+o.call.ID]:
		return tr.T("Ringtone silenced")
	case c.soundMode() == ui.SoundVibrate:
		return tr.T("Silent mode · vibrate")
	case c.soundMode() == ui.SoundSilent:
		return tr.T("Silent mode · no vibration")
	}
	return ""
}

// incomingLine heads the incoming-call screen with the network it came on.
func (c *Core) incomingLine() string {
	op := tr.T("SIM card")
	if c.tel != nil && c.tel.Operator != "" {
		op = c.tel.Operator
	}
	return tr.T("Incoming call · %s", op)
}

func (o *cellIncomingOverlay) frame(c *Core) *FrameOverlay {
	lines := []string{c.incomingLine()}
	if o.call.Name != "" {
		lines = append(lines, o.call.Number)
	}
	if n := o.ringNote(c); n != "" {
		lines = append(lines, n)
	}
	phase, period := c.overlayPhase(o.at, ringCycle)
	return &FrameOverlay{Kind: "incoming", Title: firstNonEmpty(o.call.Name, o.call.Number), Lines: lines,
		Choices: []string{tr.T("Answer"), tr.T("Decline")}, Phase: phase, Period: period,
		Footer: []string{tr.T("OK answer · Back decline")}}
}

// telRight is the text status bar's network: the VoLTE mark where calls
// go over it, then telBars.
func (c *Core) telRight() string {
	if c.statusVoLTE() {
		return volteMark + " " + c.telBars()
	}
	return c.telBars()
}

// statusVoLTE: the status bar marks calls going over VoLTE (the network
// is shown, not airplane mode or the SIM card's state).
func (c *Core) statusVoLTE() bool {
	return !c.settings.Airplane && c.simNet() == "" && c.volte()
}

// noteSignal puts the first frame whose status bar shows signal bars into
// the journal with the boot's monotonic time: the last of the stages to
// mobile service, after telephonyd's "to service:" lines (docs/04).
func (c *Core) noteSignal(s FrameStatus) {
	if c.telShown || s.Signal == 0 {
		return
	}
	c.telShown = true
	rat := ""
	if c.tel != nil && c.tel.RAT != "" {
		rat = ", " + c.tel.RAT
	}
	c.screenLog("to service: signal shown at %.2f s (%d of 4 bars%s)", float64(monoMicros(time.Now()))/1e6, s.Signal, rat)
}

// telBars is the network type and the signal bars, or what stands in for
// them.
func (c *Core) telBars() string {
	if c.settings.Airplane {
		return airplaneMark
	}
	if n := c.simNet(); n != "" {
		return n
	}
	if c.tel == nil || !c.tel.Registered {
		return tr.T("No service")
	}
	s := barsText(c.shownSignal())
	if net := c.netLabel(); net != "" {
		s = net + " " + s
	}
	return s
}

// emergencyCall dials from the locked keypad: no unlocking, and the call
// screen is the dialer's, as for any call an app without the phone
// permission places.
func (c *Core) emergencyCall(number string) {
	if c.HasTelephony() {
		c.log.Printf("emergency call %s from the locked keypad", number)
	}
	c.systemDial(number, nil)
}

// systemDial is a call the system places (the locked keypad's emergency
// call, the SOS's): telephonyd dials it as any (an emergency number with
// the SIM locked, without one, in airplane mode), and the dialer's call
// screen shows it. done, when set, hears the call's id or why it did not
// go out, which the user was told.
func (c *Core) systemDial(number string, done func(id string, err error)) {
	if done == nil {
		done = func(string, error) {}
	}
	if !c.HasTelephony() {
		c.showToast(tr.T("Cannot call %s: no phone service", number))
		done("", errors.New("no phone service"))
		return
	}
	var res map[string]string
	c.broker.call(svc.Telephonyd, svc.TelDial, ui.DialArgs{Number: number}, &res, func(err error) {
		if err != nil {
			sos := c.emergencyNumber(number)
			c.log.Printf("%s %s failed: %v", map[bool]string{true: "emergency call", false: "call"}[sos], number, err)
			switch {
			case noModem(err):
				c.showToast(tr.T("Cannot call %s: no phone service", number))
			case sos:
				c.showToast(tr.T("Emergency call failed: %v", c.telRefusal(err, false)))
			default:
				c.showToast(c.callRefusal(err, number).Error())
			}
			done("", err)
			return
		}
		if d := c.appByID(appDialer); d != nil {
			c.Launch(d, "call:"+res["call_id"])
		}
		done(res["call_id"], nil)
	})
}
