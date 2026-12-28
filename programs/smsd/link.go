package smsd

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// telLink is smsd's side of telephonyd. It subscribes to telephonyd's
// events and asks for what is pending (what came while smsd was down, or
// before either side restarted). Each received message, cell broadcast and
// outgoing message's outcome is stored and synced before smsd acknowledges
// it; until then telephonyd (with ModemManager, the modem's own storage)
// keeps it and offers it again. A class 0 message is acknowledged once the
// shell showed it (flash.go). What smsd could not store (the storage
// full) it asks for again every heldRetry, so it comes in once space is
// freed, without a restart; the shell is told how many received messages
// wait (SMSEventHeld). On each connection smsd also takes over the
// store telephonyd kept before smsd existed, and reads its status: this
// phone's number (group messages), the backend and the SIM's operator
// (the MMS access point, apn.go).
type telLink struct {
	s      *service
	mu     sync.Mutex
	cl     *wire.Client
	up     atomic.Bool
	status telStatus
	stop   chan struct{} // closed: run returns (tests)
	// held: the keys of what could not be stored, true for a received
	// message or alert; heldNow: hold's to retryHeld; retries: the times
	// retryHeld's timer fired; dials: the times run dialled telephonyd.
	held    map[string]bool
	heldNow chan struct{}
	retries atomic.Int64
	dials   atomic.Int64
}

var heldRetry = 30 * time.Second

// redialFirst, redialMax: run dials telephonyd again redialFirst after a
// session ends, then twice as long each time it is not there, up to
// redialMax: a telephonyd restarting is back within the first, and one
// that is not there (a phone without a modem, a crash loop) wakes smsd
// once a redialMax, not twice a second.
var redialFirst, redialMax = 500 * time.Millisecond, 30 * time.Second

type telEvent struct {
	ID     int             `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Event  string          `json:"event"`
	Key    string          `json:"key"`
	SMS    *telSMS         `json:"sms"`
	CB     *telCB          `json:"cb"`
	Status *telStatus      `json:"status"`
}

// telSMS is a message as telephonyd reports it: an 8-bit one's user data
// in hex (Data: a WAP push), and the message class when the network gave
// one (0: flash).
type telSMS struct {
	ui.SMS
	Data  string `json:"data,omitempty"`
	Class *int   `json:"class,omitempty"`
}

type telCB struct {
	ID      string `json:"id"`
	Channel int    `json:"channel"`
	Serial  int    `json:"serial"`
	Text    string `json:"text"`
	At      int64  `json:"at"`
	WAC     string `json:"wac,omitempty"` // warning area coordinates, hex
}

// telStatus is what smsd reads of telephonyd's status. SimMNC comes with
// telephonyd's APN database; without it the operator's name has to do.
type telStatus struct {
	Own      string `json:"own"`
	Backend  string `json:"backend"`
	Operator string `json:"operator"`
	SimMCC   string `json:"sim_mcc"`
	SimMNC   string `json:"sim_mnc"`
}

const (
	pendingReq = 2
	statusReq  = 3
)

func (t *telLink) run(sock string) {
	var wait time.Duration
	for {
		if t.session(sock) {
			wait = 0
		}
		wait = min(max(2*wait, redialFirst), redialMax)
		select {
		case <-t.stop:
			return
		case <-time.After(wait):
		}
	}
}

// session is one connection to telephonyd; false when it did not connect.
func (t *telLink) session(sock string) bool {
	t.dials.Add(1)
	nc, err := net.Dial("unix", sock)
	if err != nil {
		return false
	}
	defer nc.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-t.stop:
			nc.Close()
		case <-done:
		}
	}()
	cl, err := wire.Dial(sock)
	if err != nil {
		return false
	}
	t.mu.Lock()
	t.cl = cl
	t.mu.Unlock()
	t.up.Store(true)
	defer func() {
		t.up.Store(false)
		t.mu.Lock()
		t.cl = nil
		t.mu.Unlock()
		cl.Close()
	}()
	conn := wire.New(nc)
	if conn.Send(wire.RPC{ID: 1, Method: wire.Subscribe}) != nil || conn.Send(wire.RPC{ID: pendingReq, Method: svc.TelSMSPending}) != nil ||
		conn.Send(wire.RPC{ID: statusReq, Method: svc.TelStatus}) != nil {
		return true
	}
	log.Print("connected to telephonyd")
	go t.takeOver(cl)
	go t.retryHeld(conn, done)
	first := true
	for {
		var ev telEvent
		if err := conn.Recv(&ev); err != nil {
			log.Printf("telephonyd went away: %v", err)
			return true
		}
		switch {
		case ev.ID == statusReq:
			var st telStatus
			if ev.OK && json.Unmarshal(ev.Result, &st) == nil {
				t.setStatus(st)
			}
			continue
		case ev.Event == svc.TelEventStatus && ev.Status != nil:
			t.setStatus(*ev.Status)
			continue
		case ev.ID != pendingReq:
			t.take(cl, ev)
			t.s.tellHeld()
			continue
		}
		var pending []telEvent
		if ev.OK {
			_ = json.Unmarshal(ev.Result, &pending)
		}
		if len(pending) > 0 && first {
			log.Printf("%d pending in telephonyd", len(pending))
		}
		first = false
		keys := map[string]bool{}
		for _, p := range pending {
			keys[p.Key] = true
			t.take(cl, p)
		}
		t.mu.Lock()
		maps.DeleteFunc(t.held, func(k string, _ bool) bool { return !keys[k] })
		t.mu.Unlock()
		t.s.tellHeld()
	}
}

// retryHeld asks telephonyd for what is pending again every heldRetry
// while something could not be stored. With nothing held it has no timer:
// hold wakes it.
func (t *telLink) retryHeld(conn *wire.Conn, done <-chan struct{}) {
	every := heldRetry
	for {
		if t.heldCount() == 0 {
			select {
			case <-done:
				return
			case <-t.heldNow:
			}
			continue
		}
		select {
		case <-done:
			return
		case <-time.After(every):
		}
		t.retries.Add(1)
		if t.heldCount() > 0 && conn.Send(wire.RPC{ID: pendingReq, Method: svc.TelSMSPending}) != nil {
			return
		}
	}
}

func (t *telLink) heldCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.held)
}

// heldIn counts the received messages and alerts held.
func (t *telLink) heldIn() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, in := range t.held {
		if in {
			n++
		}
	}
	return n
}

// hold records whether what key names is held (in: a received message or
// alert); true when it was not before.
func (t *telLink) hold(key string, in, held bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, was := t.held[key]
	if !held {
		delete(t.held, key)
		return false
	}
	if t.held == nil {
		t.held = map[string]bool{}
	}
	t.held[key] = in
	select {
	case t.heldNow <- struct{}{}:
	default:
	}
	return !was
}

func (t *telLink) setStatus(st telStatus) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.status = st
}

func (t *telLink) statusNow() telStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status
}

// take stores what an event carries and acknowledges it; what could not
// be stored stays with telephonyd. Events without a key are not smsd's.
func (t *telLink) take(cl *wire.Client, ev telEvent) {
	if ev.Key == "" {
		return
	}
	var err error
	in := true
	switch {
	case ev.Event == svc.TelEventSMS && ev.SMS != nil && ev.SMS.Dir == "in":
		var hold bool
		hold, err = t.s.receivedTel(*ev.SMS, ev.Key)
		if hold && err == nil {
			return
		}
	case ev.Event == svc.TelEventSMS && ev.SMS != nil:
		in = false
		err = t.s.settle(ev.SMS.ID, ev.SMS.State)
	case ev.Event == svc.TelEventCB && ev.CB != nil:
		err = t.s.broadcast(*ev.CB)
	default:
		return
	}
	if t.hold(ev.Key, in, err != nil) {
		log.Printf("%s not stored: %v; asking telephonyd again every %v", ev.Key, err, heldRetry)
	}
	if err == nil {
		go t.ackWith(cl, ev.Key)
	}
}

func (t *telLink) ackWith(cl *wire.Client, keys ...string) {
	if err := cl.Call(svc.TelSMSAck, map[string][]string{"keys": keys}, nil); err != nil {
		log.Printf("acknowledging %v: %v", keys, err)
	}
}

// ack lets telephonyd forget events smsd took later (class 0 messages the
// shell showed); without telephonyd it offers them again when it is back.
func (t *telLink) ack(keys ...string) {
	t.mu.Lock()
	cl := t.cl
	t.mu.Unlock()
	if cl != nil && len(keys) > 0 {
		go t.ackWith(cl, keys...)
	}
}

func (t *telLink) takeOver(cl *wire.Client) {
	var old []ui.SMS
	if err := cl.Call(svc.TelSMSLegacy, nil, &old); err != nil || len(old) == 0 {
		return
	}
	t.s.mu.Lock()
	n, err := t.s.st.importOld(old)
	seq := t.s.st.seq
	t.s.mu.Unlock()
	if err != nil {
		log.Printf("taking over telephonyd's messages: %v", err)
		return
	}
	log.Printf("took over %d of telephonyd's %d stored messages", n, len(old))
	if n > 0 {
		t.s.emit(svc.SMSEvent{Event: svc.SMSEventChanged, Version: seq})
	}
	if err := cl.Call(svc.TelSMSLegacyDrop, nil, nil); err != nil {
		log.Printf("telephonyd keeps its old messages: %v", err)
	}
}

var errNoTel = errors.New("no telephony service")

func (t *telLink) call(method string, params, out any) error {
	return t.callTimeout(method, params, out, 0)
}

// callTimeout fails with wire.ErrTimeout after d (0: no deadline).
func (t *telLink) callTimeout(method string, params, out any, d time.Duration) error {
	t.mu.Lock()
	cl := t.cl
	t.mu.Unlock()
	if cl == nil {
		return errNoTel
	}
	return cl.CallTimeout(method, params, out, d)
}

// receivedTel takes a received message: an 8-bit one is a WAP push (an
// MMS notification or delivery report, a service indication), a class 0
// one is shown, not stored (hold: acknowledged later), any other one is
// stored.
func (s *service) receivedTel(m telSMS, key string) (hold bool, err error) {
	if m.Data != "" {
		raw, err := hex.DecodeString(m.Data)
		if err != nil || len(raw) > maxDataSMS {
			log.Printf("%s: unreadable data message: dropped", m.ID)
			return false, nil
		}
		return false, s.receivedData(m.SMS, raw)
	}
	if m.Class != nil && *m.Class == 0 {
		return s.flashIn(m.SMS, key)
	}
	return false, s.received(m.SMS)
}

func (s *service) received(m ui.SMS) error {
	s.mu.Lock()
	stored, err := s.st.receive(m)
	var out ui.SMS
	if stored != nil {
		out = *stored
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if stored != nil {
		s.emit(svc.SMSEvent{Event: svc.SMSEventMessage, SMS: &out, New: out.Folder == ""})
	}
	return nil
}

func (s *service) broadcast(cb telCB) error {
	a := ui.SMSAlert{ID: cb.ID, Level: alertLevel(cb.Channel), Channel: cb.Channel, Text: cb.Text, At: cb.At}
	if cb.WAC != "" {
		raw, err := hex.DecodeString(cb.WAC)
		if err == nil {
			a.Area, _, err = ui.ParseWAC(raw)
		}
		if err != nil {
			// Shown everywhere rather than nowhere.
			log.Printf("alert %s: warning area unreadable (%v); shown wherever the phone is", cb.ID, err)
			a.Area = nil
		}
	}
	// An alert that cannot be stored (the storage full) is shown all the
	// same, once for its channel and serial number; stored later, it is
	// not shown again.
	key := fmt.Sprintf("cb:%d:%d", cb.Channel, cb.Serial)
	s.mu.Lock()
	shown := s.alertShown[key]
	stored, err := s.st.addAlert(a, cb.Serial)
	out, show := a, false
	switch {
	case err != nil && !shown:
		out.ID, show = alertID(cb.Channel, cb.Serial, cb.ID), true
		if s.alertShown == nil {
			s.alertShown = map[string]bool{}
		}
		s.alertShown[key] = true
	case err == nil && stored != nil:
		out, show = *stored, !shown
		if shown {
			if nerr := s.st.notified([]string{stored.ID}); nerr != nil {
				log.Printf("alert %s: %v", stored.ID, nerr)
			}
		}
		delete(s.alertShown, key)
	}
	s.mu.Unlock()
	if show {
		s.emit(svc.SMSEvent{Event: svc.SMSEventAlert, Alert: &out})
	}
	return err
}
