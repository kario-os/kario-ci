package smsd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakeTel answers what smsd asks telephonyd: the pending queue, its
// acknowledgements, sending (it reports the message sent at once), the
// old store, its status, the MMS access point (apn: nil for a telephonyd
// without the method), its link (mms.connect's answer; nil: no such
// method, a string: that error) with the mms.* calls and what else the
// test notes, in order, and the simulated network's sim.sms. hang:
// sms.send is taken and never answered (a hung telephonyd).
type fakeTel struct {
	mu      sync.Mutex
	ln      net.Listener
	conns   []*wire.Conn
	subs    []*wire.Conn
	pending []map[string]any
	legacy  []ui.SMS
	acked   []string
	sent    []string
	again   []string // sent with again (sent again for the user)
	status  telStatus
	apn     map[string]any
	link    any
	calls   []string
	simSMS  int
	hang    bool
}

func (f *fakeTel) note(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func newFakeTel(t *testing.T, sock string) *fakeTel {
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeTel{ln: ln}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			c := wire.New(nc)
			f.mu.Lock()
			f.conns = append(f.conns, c)
			f.mu.Unlock()
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeTel) close() {
	f.ln.Close()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.conns {
		c.Close()
	}
	f.conns, f.subs = nil, nil
}

func (f *fakeTel) serve(c *wire.Conn) {
	for {
		var req wire.RPC
		if c.Recv(&req) != nil {
			return
		}
		var p struct {
			To, Text, ID, From, Data string
			Keys                     []string
			Again                    bool
		}
		_ = json.Unmarshal(req.Params, &p)
		var res any = map[string]bool{"ok": true}
		var fail string
		var simEv map[string]any
		f.mu.Lock()
		switch req.Method {
		case svc.TelStatus:
			res = f.status
		case svc.TelAPNMMS:
			if res = f.apn; f.apn == nil {
				fail = "unknown method"
			}
		case svc.TelMMSConnect:
			f.calls = append(f.calls, req.Method)
			switch l := f.link.(type) {
			case nil:
				fail = "unknown method '" + req.Method + "'"
			case string:
				fail = l
			default:
				res = l
			}
		case svc.TelMMSDisconnect:
			f.calls = append(f.calls, req.Method)
		case svc.TelSimSMS:
			f.simSMS++
			key := fmt.Sprintf("sim%d", f.simSMS)
			simEv = map[string]any{"event": "sms", "key": key, "sms": telSMS{SMS: ui.SMS{ID: key, Peer: p.From, Dir: "in", Text: p.Text}, Data: p.Data}}
		case wire.Subscribe:
			f.subs = append(f.subs, c)
		case svc.TelSMSPending:
			res = append([]map[string]any{}, f.pending...)
		case svc.TelSMSAck:
			f.acked = append(f.acked, p.Keys...)
			f.pending = slices.DeleteFunc(f.pending, func(e map[string]any) bool { return slices.Contains(p.Keys, e["key"].(string)) })
		case svc.TelSMSLegacy:
			res = f.legacy
		case svc.TelSMSLegacyDrop:
			f.legacy = nil
		case svc.TelSMSSend:
			if f.hang {
				f.mu.Unlock()
				continue
			}
			f.sent = append(f.sent, p.ID)
			if p.Again {
				f.again = append(f.again, p.ID)
			}
		}
		f.mu.Unlock()
		if fail != "" {
			_ = c.Send(wire.RPC{ID: req.ID, Err: fail})
		} else {
			_ = c.Send(wire.RPC{ID: req.ID, OK: true, Result: mustJSON(res)})
		}
		if simEv != nil {
			f.deliver(simEv)
		}
		if req.Method == svc.TelSMSSend {
			f.deliver(map[string]any{"event": "sms", "key": p.ID + "@sent", "sms": ui.SMS{ID: p.ID, Peer: p.To, Dir: "out", Text: p.Text, State: ui.SMSSent}})
		}
	}
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func (f *fakeTel) set(pending []map[string]any, legacy []ui.SMS) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending, f.legacy = pending, legacy
}

func (f *fakeTel) setAPN(st telStatus, apn map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.apn = st, apn
}

func (f *fakeTel) deliver(ev map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending = append(f.pending, ev)
	for _, c := range f.subs {
		_ = c.Send(ev)
	}
}

func (f *fakeTel) state() (pending int, acked []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.pending), append([]string(nil), f.acked...)
}

type runningSMSD struct {
	s      *service
	events chan svc.SMSEvent
	stop   chan struct{}
	done   chan struct{}
}

func startSMSD(t *testing.T, dir, sock string) *runningSMSD {
	st, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := &runningSMSD{events: make(chan svc.SMSEvent, 64), stop: make(chan struct{}), done: make(chan struct{})}
	r.s = newService(st, func(ev svc.SMSEvent) { r.events <- ev })
	r.s.tel.stop = r.stop
	go func() {
		defer close(r.done)
		r.s.tel.run(sock)
	}()
	return r
}

func (r *runningSMSD) halt() {
	close(r.stop)
	<-r.done
	_ = r.s.st.close()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no %s", what)
		}
	}
}

func (r *runningSMSD) event(t *testing.T, want string) svc.SMSEvent {
	t.Helper()
	for {
		select {
		case ev := <-r.events:
			if ev.Event == want {
				return ev
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("no %s event", want)
		}
	}
}

// fullDisk makes the store's log writes fail as a full disk does while
// the flag it returns is set, until the test ends.
func fullDisk(t *testing.T) *atomic.Bool {
	var full atomic.Bool
	logWrite = func(f *os.File, b []byte) (int, error) {
		if full.Load() {
			return 0, syscall.ENOSPC
		}
		return f.Write(b)
	}
	t.Cleanup(func() { logWrite = (*os.File).Write })
	return &full
}

// A message smsd cannot store (the storage full) stays with telephonyd,
// and the shell is told it waits; once space is freed smsd takes it
// without a restart or a new connection. Before, it came only when smsd
// connected to telephonyd again. Space freed while a retry's answer is
// taken (midway) leaves m1 refused and m2 stored by that retry: the shell
// is told 1 waits, then none.
func TestHeldMessageComesOnceSpaceIsFreed(t *testing.T) {
	for _, midway := range []bool{false, true} {
		t.Run(map[bool]string{false: "between retries", true: "midway"}[midway], func(t *testing.T) {
			heldComesOnceFreed(t, midway)
		})
	}
}

func heldComesOnceFreed(t *testing.T, midway bool) {
	heldRetry = 50 * time.Millisecond
	t.Cleanup(func() { heldRetry = 30 * time.Second })
	full := fullDisk(t)
	full.Store(true)
	var freeAfterM1 atomic.Bool
	refuse := logWrite
	logWrite = func(f *os.File, b []byte) (int, error) {
		n, err := refuse(f, b)
		if err != nil && freeAfterM1.Load() && bytes.Contains(b, []byte(`"m1"`)) {
			full.Store(false)
		}
		return n, err
	}
	tmp := t.TempDir()
	sock, dir := filepath.Join(tmp, "telephonyd.sock"), filepath.Join(tmp, "smsd")
	tel := newFakeTel(t, sock)
	defer tel.close()
	tel.set([]map[string]any{{"event": "sms", "key": "m1", "sms": ui.SMS{ID: "m1", Peer: "10086", Dir: "in", Text: "first", At: 5}}}, nil)
	d := startSMSD(t, dir, sock)
	defer d.halt()
	if ev := d.event(t, svc.SMSEventHeld); ev.Held != 1 {
		t.Fatalf("held: %+v", ev)
	}
	tel.deliver(map[string]any{"event": "sms", "key": "m2", "sms": ui.SMS{ID: "m2", Peer: "10086", Dir: "in", Text: "second", At: 6}})
	if ev := d.event(t, svc.SMSEventHeld); ev.Held != 2 {
		t.Fatalf("held: %+v", ev)
	}
	time.Sleep(3 * heldRetry)
	tel.mu.Lock()
	conns := len(tel.conns)
	tel.mu.Unlock()
	if n, acked := tel.state(); n != 2 || len(acked) != 0 {
		t.Fatalf("on a full disk: %d pending, acknowledged %v", n, acked)
	}

	if midway {
		freeAfterM1.Store(true)
	} else {
		full.Store(false)
	}
	// The count is told once a whole answer is taken, so space freed while
	// a retry's is taken may bring 1 before 0; it never goes up.
	var told []int
	for held, end := 2, time.After(3*time.Second); held != 0; {
		select {
		case ev := <-d.events:
			if ev.Event != svc.SMSEventHeld {
				continue
			}
			if ev.Held >= held {
				t.Fatalf("after space was freed: %+v, told %v", ev, told)
			}
			held = ev.Held
			told = append(told, held)
		case <-end:
			t.Fatalf("after space was freed: told %v", told)
		}
	}
	if midway && !slices.Equal(told, []int{1, 0}) {
		t.Fatalf("space freed midway: told %v", told)
	}
	waitFor(t, "acknowledgements", func() bool { n, _ := tel.state(); return n == 0 })
	tel.mu.Lock()
	again := len(tel.conns) - conns
	tel.mu.Unlock()
	d.s.mu.Lock()
	defer d.s.mu.Unlock()
	if len(d.s.st.msgs) != 2 || again != 0 {
		t.Fatalf("%d messages, %d new connections", len(d.s.st.msgs), again)
	}
	if msgs, _ := d.s.st.unnotified(); len(msgs) != 2 {
		t.Fatalf("unnotified %d", len(msgs))
	}
}

// With nothing held there is no timer: smsd woke every 30 s with the
// screen off to find nothing to ask for.
func TestNothingHeldNoRetry(t *testing.T) {
	heldRetry = time.Millisecond
	t.Cleanup(func() { heldRetry = 30 * time.Second })
	tmp := t.TempDir()
	sock, dir := filepath.Join(tmp, "telephonyd.sock"), filepath.Join(tmp, "smsd")
	tel := newFakeTel(t, sock)
	defer tel.close()
	d := startSMSD(t, dir, sock)
	defer d.halt()
	waitFor(t, "a connection", d.s.tel.up.Load)
	time.Sleep(100 * heldRetry)
	if n := d.s.tel.retries.Load(); n != 0 {
		t.Fatalf("the retry timer fired %d times with nothing held", n)
	}
}

// With no telephonyd smsd dials it again redialFirst later, then twice as
// long each time, up to redialMax, and connects once it is there. Before,
// it dialled every 500 ms for as long as telephonyd was away: about 13
// wake-ups a second (a phone without a modem, a crash loop).
func TestRedialBacksOff(t *testing.T) {
	redialFirst, redialMax = 2*time.Millisecond, 32*time.Millisecond
	t.Cleanup(func() { redialFirst, redialMax = 500*time.Millisecond, 30*time.Second })
	tmp := t.TempDir()
	sock, dir := filepath.Join(tmp, "telephonyd.sock"), filepath.Join(tmp, "smsd")
	d := startSMSD(t, dir, sock)
	defer d.halt()
	time.Sleep(250 * redialFirst)
	// 2, 4, 8, 16 ms, then a dial each 32 ms: 20 in 500 ms; 250 every 2 ms.
	if n := d.s.tel.dials.Load(); n > 30 {
		t.Fatalf("%d dials in %s with no telephonyd", n, 250*redialFirst)
	}
	tel := newFakeTel(t, sock)
	defer tel.close()
	waitFor(t, "a connection", d.s.tel.up.Load)
}

// An emergency alert smsd cannot store is shown all the same, once; when
// it is stored later it is not shown again. Before, it was not shown
// until space was freed.
func TestAlertShownOnAFullDisk(t *testing.T) {
	e := newMMSEnv(t)
	s := e.s
	full := fullDisk(t)
	full.Store(true)
	cb := telCB{ID: "b1", Channel: 4370, Serial: 3, Text: "Drill", At: time.Now().Unix()}
	if err := s.broadcast(cb); err == nil {
		t.Fatal("stored on a full disk")
	}
	alerts := func() (out []ui.SMSAlert) {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, ev := range e.events {
			if ev.Event == svc.SMSEventAlert {
				out = append(out, *ev.Alert)
			}
		}
		return out
	}
	if a := alerts(); len(a) != 1 || a[0].ID != "cb:4370:3:b1" || a[0].Text != "Drill" || a[0].Level != ui.AlertPresidential {
		t.Fatalf("shown: %+v", a)
	}
	_ = s.broadcast(cb)
	_ = s.broadcast(telCB{ID: "b2", Channel: 4370, Serial: 3, Text: "Drill", At: cb.At + 60})
	if a := alerts(); len(a) != 1 {
		t.Fatalf("shown again: %+v", a)
	}
	full.Store(false)
	if err := s.broadcast(cb); err != nil {
		t.Fatal(err)
	}
	if err := s.broadcast(telCB{ID: "b2", Channel: 4370, Serial: 3, Text: "Drill", At: cb.At + 60}); err != nil {
		t.Fatal(err)
	}
	if _, un := s.st.unnotified(); len(alerts()) != 1 || len(s.st.alerts) != 1 || len(un) != 0 {
		t.Fatalf("once stored: shown %d, %d stored, %d to show", len(alerts()), len(s.st.alerts), len(un))
	}
}

// A message telephonyd holds reaches smsd whenever smsd comes up, and goes
// from telephonyd once stored; after smsd restarts it is not stored twice.
func TestNothingIsLostBetweenTelephonydAndSMSD(t *testing.T) {
	tmp := t.TempDir()
	sock, dir := filepath.Join(tmp, "telephonyd.sock"), filepath.Join(tmp, "smsd")
	tel := newFakeTel(t, sock)
	defer tel.close()
	tel.set([]map[string]any{{"event": "sms", "key": "m1", "sms": ui.SMS{ID: "m1", Peer: "10690000", Dir: "in", Text: "Your code is 4321", At: 5}}},
		[]ui.SMS{{ID: "s1", Peer: "10086", Dir: "in", Text: "from before", At: 1, Read: true}})

	d := startSMSD(t, dir, sock)
	ev := d.event(t, svc.SMSEventMessage)
	if !ev.New || ev.SMS.ID != "m1" || ev.SMS.Code != "4321" {
		t.Fatalf("first event: %+v", ev)
	}
	waitFor(t, "acknowledgement", func() bool { n, acked := tel.state(); return n == 0 && slices.Equal(acked, []string{"m1"}) })
	waitFor(t, "the old store taken over", func() bool { tel.mu.Lock(); defer tel.mu.Unlock(); return tel.legacy == nil })

	sent, err := d.s.send(svc.SMSSendReq{To: "10010", Text: "balance?"})
	if err != nil || sent.State != ui.SMSSending {
		t.Fatalf("send: %+v %v", sent, err)
	}
	waitFor(t, "the sent report", func() bool {
		d.s.mu.Lock()
		defer d.s.mu.Unlock()
		return d.s.st.byID[sent.ID].State == ui.SMSSent
	})
	d.halt()

	// While smsd is down: a new message, and the first one again (the
	// modem reported it once more).
	tel.close()
	tel = newFakeTel(t, sock)
	defer tel.close()
	tel.set([]map[string]any{
		{"event": "sms", "key": "m1", "sms": ui.SMS{ID: "m1", Peer: "10690000", Dir: "in", Text: "Your code is 4321", At: 5}},
		{"event": "sms", "key": "m2", "sms": ui.SMS{ID: "m2", Peer: "+86 10690000", Dir: "in", Text: "second", At: 6}},
		{"event": "cb", "key": "b1", "cb": map[string]any{"id": "b1", "channel": 4370, "serial": 3, "text": "Drill", "at": time.Now().Unix()}},
	}, nil)
	d = startSMSD(t, dir, sock)
	defer d.halt()
	if ev := d.event(t, svc.SMSEventMessage); ev.SMS.ID != "m2" {
		t.Fatalf("after the restart: %+v", ev)
	}
	if ev := d.event(t, svc.SMSEventAlert); ev.Alert.Level != ui.AlertPresidential || ev.Alert.Text != "Drill" {
		t.Fatalf("alert: %+v", ev.Alert)
	}
	waitFor(t, "acknowledgements", func() bool { n, _ := tel.state(); return n == 0 })
	d.s.mu.Lock()
	defer d.s.mu.Unlock()
	threads := d.s.st.threads("")
	if len(d.s.st.msgs) != 4 || len(threads) != 3 || threads[1].Thread != "10690000" || threads[1].Count != 2 || threads[1].Unread != 2 {
		t.Fatalf("%d messages, threads %+v", len(d.s.st.msgs), threads)
	}
}

// The shell sends a request again when smsd's restart broke the connection
// before the answer, and the old process may have stored the message and
// handed it to telephonyd by then: the new one answers with that message
// and asks telephonyd for nothing new (r94's selftest: the peer got the
// text twice, and its second reply came after the conversation was
// deleted).
func TestSendRepeatedAfterRestart(t *testing.T) {
	tmp := t.TempDir()
	sock, dir := filepath.Join(tmp, "telephonyd.sock"), filepath.Join(tmp, "smsd")
	tel := newFakeTel(t, sock)
	defer tel.close()
	d := startSMSD(t, dir, sock)
	waitFor(t, "telephonyd", d.s.tel.up.Load)
	req := json.RawMessage(`{"to":"13800000021","text":"sent as smsd restarts","req":"k1"}`)
	res, err := d.s.handle(svc.SMSSend, req)
	if err != nil {
		t.Fatal(err)
	}
	first := res.(ui.SMS)
	d.halt()

	d = startSMSD(t, dir, sock)
	defer d.halt()
	waitFor(t, "telephonyd", d.s.tel.up.Load)
	res, err = d.s.handle(svc.SMSSend, req)
	if err != nil {
		t.Fatal(err)
	}
	if again := res.(ui.SMS); again.ID != first.ID {
		t.Fatalf("the repeat stored %s beside %s", again.ID, first.ID)
	}
	d.s.mu.Lock()
	n := len(d.s.st.msgs)
	d.s.mu.Unlock()
	tel.mu.Lock()
	sent := append([]string(nil), tel.sent...)
	tel.mu.Unlock()
	if n != 1 || slices.ContainsFunc(sent, func(id string) bool { return id != first.ID }) {
		t.Fatalf("%d messages; telephonyd was asked to send %v", n, sent)
	}

	// The shell takes the notifications of what went.
	res, err = d.s.handle(svc.SMSDelete, json.RawMessage(`{"peer":"13800000021"}`))
	if del, _ := res.(svc.SMSDeleteRes); err != nil || del.Deleted != 1 || !slices.Equal(del.IDs, []string{first.ID}) {
		t.Fatalf("delete answered %+v, %v", res, err)
	}
}

// A message the old process stored for a request but died before handing
// to telephonyd is handed on by the repeat; one it settled is only
// answered, a multimedia one not posted again. The keys outlive a
// compaction. Sent again by the user, a message goes to telephonyd with
// again.
func TestSendRepeatedHandsOnWhatWasNotSent(t *testing.T) {
	tmp := t.TempDir()
	sock, dir := filepath.Join(tmp, "telephonyd.sock"), filepath.Join(tmp, "smsd")
	tel := newFakeTel(t, sock)
	defer tel.close()
	st, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := st.addOutgoing("10086", "stored, not handed on", 0, "", "k2")
	if err != nil {
		t.Fatal(err)
	}
	failed, err := st.addOutgoing("10010", "not sent", 0, "", "k3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.setState(failed.ID, ui.SMSFailed, false, ""); err != nil {
		t.Fatal(err)
	}
	pdu := func(string) ([]byte, error) { return []byte("m-send.req"), nil }
	posted, err := st.addOutgoingMMS([]string{"10086", "10010"}, "maybe posted", "", nil, 0, "", "k4", pdu)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.compact(); err != nil {
		t.Fatal(err)
	}
	if err := st.close(); err != nil {
		t.Fatal(err)
	}

	d := startSMSD(t, dir, sock)
	defer d.halt()
	waitFor(t, "telephonyd", d.s.tel.up.Load)
	res, err := d.s.handle(svc.SMSSend, json.RawMessage(`{"to":"10086","text":"stored, not handed on","req":"k2"}`))
	if err != nil || res.(ui.SMS).ID != kept.ID {
		t.Fatalf("repeat: %+v %v", res, err)
	}
	res, err = d.s.handle(svc.SMSSend, json.RawMessage(`{"to":"10010","text":"not sent","req":"k3"}`))
	if err != nil || res.(ui.SMS).ID != failed.ID || res.(ui.SMS).State != ui.SMSFailed {
		t.Fatalf("repeat of a settled one: %+v %v", res, err)
	}
	// The old process may have posted it: not posted again (without an
	// MMS access point here, a post would fail it at once).
	res, err = d.s.handle(svc.SMSSend, json.RawMessage(`{"to":"10086, 10010","text":"maybe posted","req":"k4"}`))
	if err != nil || res.(ui.SMS).ID != posted.ID {
		t.Fatalf("repeat of a multimedia one: %+v %v", res, err)
	}
	// The user sends the failed one again: telephonyd sends it though it
	// may remember the id (smsd may have failed it as stale).
	if _, err := d.s.handle(svc.SMSSend, json.RawMessage(`{"id":"`+failed.ID+`","req":"k5"}`)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	tel.mu.Lock()
	defer tel.mu.Unlock()
	if !slices.Equal(tel.sent, []string{kept.ID, failed.ID}) || !slices.Equal(tel.again, []string{failed.ID}) {
		t.Fatalf("telephonyd was asked to send %v, again %v", tel.sent, tel.again)
	}
	d.s.mu.Lock()
	defer d.s.mu.Unlock()
	if len(d.s.st.msgs) != 3 || d.s.st.byID[posted.ID].State != ui.SMSSending {
		t.Fatalf("%d messages, the multimedia one %s", len(d.s.st.msgs), d.s.st.byID[posted.ID].State)
	}
}

// A telephonyd that takes sms.send and never answers (hung) no longer
// holds the app sending: after telSendWait the message fails, as on any
// send error, and the Shell is told. Before, handOn waited for ever.
func TestSendToAHungTelephonydFails(t *testing.T) {
	telSendWait = 200 * time.Millisecond
	t.Cleanup(func() { telSendWait = 20 * time.Second })
	tmp := t.TempDir()
	sock, dir := filepath.Join(tmp, "telephonyd.sock"), filepath.Join(tmp, "smsd")
	tel := newFakeTel(t, sock)
	defer tel.close()
	tel.mu.Lock()
	tel.hang = true
	tel.mu.Unlock()
	d := startSMSD(t, dir, sock)
	defer d.halt()
	waitFor(t, "telephonyd", d.s.tel.up.Load)
	type result struct {
		m   ui.SMS
		err error
	}
	done := make(chan result, 1)
	go func() {
		m, err := d.s.send(svc.SMSSendReq{To: "10010", Text: "balance?"})
		done <- result{m, err}
	}()
	var r result
	select {
	case r = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("sms.send still waits for a telephonyd that does not answer")
	}
	if !errors.Is(r.err, wire.ErrTimeout) || r.m.State != ui.SMSFailed {
		t.Fatalf("send: %+v %v", r.m, r.err)
	}
	for {
		if ev := d.event(t, svc.SMSEventMessage); ev.SMS.ID == r.m.ID && ev.SMS.State == ui.SMSFailed {
			break
		}
	}
	d.s.mu.Lock()
	defer d.s.mu.Unlock()
	if m := d.s.st.byID[r.m.ID]; m == nil || m.State != ui.SMSFailed {
		t.Fatalf("stored: %+v", m)
	}
}
