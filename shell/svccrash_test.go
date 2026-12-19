package shell

import (
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakeProc is one process of a stand-in system service: it serves path and
// pushes events to its subscribers until it dies as a killed service does
// (crash): its connections break at once, with nothing said.
type fakeProc struct {
	ln    net.Listener
	mu    sync.Mutex
	conns []*wire.Conn
	subs  []*wire.Conn
	asked []string
}

func startFakeProc(t *testing.T, path string, h wire.Handler) *fakeProc {
	t.Helper()
	return startFakeHub(t, path, nil, h)
}

// startFakeHub is startFakeProc whose subscriptions are registered only
// once register returns. A real hub handles each request in its own
// goroutine, so under load it may answer a client's later requests, and
// tell its subscribers of what they changed, before it has the
// client's subscription.
func startFakeHub(t *testing.T, path string, register func(), h wire.Handler) *fakeProc {
	t.Helper()
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeProc{ln: ln}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			c := wire.New(nc)
			p.mu.Lock()
			p.conns = append(p.conns, c)
			p.mu.Unlock()
			go wire.ServeConn(c, func(method string, params json.RawMessage) (any, error) {
				if method == wire.Subscribe && register != nil {
					register()
				}
				p.mu.Lock()
				p.asked = append(p.asked, method)
				if method == wire.Subscribe {
					p.subs = append(p.subs, c)
				}
				p.mu.Unlock()
				if method == wire.Subscribe {
					return map[string]bool{"ok": true}, nil
				}
				return h(method, params)
			})
		}
	}()
	t.Cleanup(p.crash)
	return p
}

func (p *fakeProc) event(v any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.subs {
		_ = c.Send(v)
	}
}

func (p *fakeProc) was(method string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Contains(p.asked, method)
}

func (p *fakeProc) crash() {
	p.ln.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		c.Close()
	}
}

// fakeTelephonyd answers as a telephonyd process that has these calls.
func fakeTelephonyd(t *testing.T, c *Core, calls ...ui.TelCall) *fakeProc {
	return startFakeProc(t, c.telSock(), func(method string, _ json.RawMessage) (any, error) {
		switch method {
		case svc.TelStatus:
			return telStatus{Registered: true, Operator: "Kario Mobile", Sim: "ready", Radio: true}, nil
		case svc.TelCalls:
			return append([]ui.TelCall{}, calls...), nil
		}
		return map[string]bool{"ok": true}, nil
	})
}

// telRig is a Shell with a stand-in dialer and a first telephonyd process
// that told it of these calls.
func telRig(t *testing.T, calls ...ui.TelCall) (*callRig, *fakeProc) {
	r := &callRig{t: t, c: loopCore(t, t.TempDir())}
	r.dialer = &App{M: &Manifest{ID: appDialer, Name: "Phone", Icon: "P", Permissions: []string{ui.PermPhone}}, running: true, ready: true,
		out: make(chan outbound, appOutQueue)}
	r.loop(func() {
		r.c.apps = append(r.c.apps, r.dialer)
		r.dialer.stack = []*View{newView(ui.Screen{ID: "main"})}
	})
	p := fakeTelephonyd(t, r.c)
	until(t, r.c, "the telephony subscription", func() bool { return r.c.tel != nil && p.was(wire.Subscribe) })
	for _, call := range calls {
		p.event(map[string]any{"event": svc.TelEventCall, "call": call})
	}
	until(t, r.c, "the calls", func() bool { return len(r.c.cells) == len(calls) })
	r.sent()
	return r, p
}

func (r *callRig) incomingUp() bool {
	return slices.ContainsFunc(r.c.overlays, func(o overlay) bool { _, ok := o.(*cellIncomingOverlay); return ok })
}

// telephonyd killed mid-call and while a call rang (selftest part svccrash):
// the process that comes back has neither. The Shell used to keep both
// forever: the call screen, the status bar's mark, the incoming screen, the
// ringtone. The connected call now ends as failed, saying why; the one
// that rang is a missed call.
func TestTelephonydRestartEndsTheCallsItLost(t *testing.T) {
	active := ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "active", Connected: time.Now().Unix() - 30}
	ringing := ui.TelCall{ID: "c2", Number: "13800000002", Dir: "in", State: "incoming"}
	r, p := telRig(t, active, ringing)
	r.loop(func() {
		if r.c.cellStatus() == "" || !r.incomingUp() {
			t.Fatalf("before: status %q, incoming screen %v", r.c.cellStatus(), r.incomingUp())
		}
	})
	p.crash()
	fakeTelephonyd(t, r.c)
	until(t, r.c, "the lost calls ended", func() bool { return len(r.c.cells) == 0 })
	r.loop(func() {
		if r.c.cellStatus() != "" || r.incomingUp() || r.c.ringing() || len(r.c.sysWant) > 0 {
			t.Errorf("after: status %q, incoming screen %v, ringing %v, sounds wanted %v", r.c.cellStatus(), r.incomingUp(), r.c.ringing(), r.c.sysWant)
		}
		if !slices.ContainsFunc(r.c.notifs, func(n *notif) bool { return n.n.ID == "missed:13800000002" }) {
			t.Error("the call that rang is not a missed call")
		}
	})
	var ended ui.TelCall
	for _, ev := range r.sent() {
		if v, ok := strings.CutPrefix(ev, ui.EventTelCall+" "); ok && json.Unmarshal([]byte(v), &ended) == nil && ended.ID == "c1" {
			break
		}
	}
	if ended.State != "ended" || ended.Reason != "failed" || ended.Error == "" {
		t.Errorf("the dialer was told %+v of the connected call, want it ended as failed with a reason", ended)
	}
}

// A telephonyd that comes back with the call still up (a modem that kept
// it) keeps it on screen; one that does not come back at all ends it after
// telLostGrace.
func TestTelephonydRestartKeepsTheCallsItHas(t *testing.T) {
	active := ui.TelCall{ID: "c1", Number: "152", Dir: "out", State: "active", Connected: time.Now().Unix() - 30}
	r, p := telRig(t, active)
	p.crash()
	p = fakeTelephonyd(t, r.c, active)
	until(t, r.c, "the new process's calls", func() bool { return r.c.tel != nil && p.was(svc.TelCalls) })
	// Its answers come in any order; the one to calls is in by now.
	time.Sleep(300 * time.Millisecond)
	r.loop(func() {
		if r.c.cells["c1"].State != "active" {
			t.Fatalf("the call the new process has: %+v", r.c.cells)
		}
	})
	p.crash()
	lost := time.Now()
	until(t, r.c, "the call ended without telephonyd", func() bool { return len(r.c.cells) == 0 })
	if d := time.Since(lost); d < telLostGrace-time.Second {
		t.Errorf("the call ended %v after telephonyd went, before its grace of %v", d, telLostGrace)
	}
}

// A dialer opened while telephonyd restarted could not read the call log
// and said "No calls yet" until something made it read again. Once the
// new process answers, the Shell now tells it to read the log again.
func TestDialerHearsTelephonydBack(t *testing.T) {
	r, p := telRig(t)
	p.crash()
	until(t, r.c, "telephonyd gone", func() bool { return r.c.tel == nil })
	if slices.Contains(r.sent(), ui.EventTelLog+" ") {
		t.Fatal("the dialer was told to read the call log while telephonyd was away")
	}
	fakeTelephonyd(t, r.c)
	until(t, r.c, "the new process's status", func() bool { return r.c.tel != nil })
	if sent := r.sent(); !slices.Contains(sent, ui.EventTelLog+" ") {
		t.Fatalf("after the restart the dialer was sent %q, no %s", sent, ui.EventTelLog)
	}
}

// The card pack, back in front while phone-nfcd restarted, could not read
// the cards and said the phone had no NFC until something made it read
// again. Once the new process is there, the Shell now tells it to.
func TestCardPackHearsNfcdBack(t *testing.T) {
	c := loopCore(t, t.TempDir())
	cards := &App{M: &Manifest{ID: appCards, Name: "Cards", Permissions: []string{ui.PermSystem}}, running: true, ready: true, out: make(chan outbound, appOutQueue)}
	_ = c.onLoop(func() error { c.apps = append(c.apps, cards); return nil })
	nfcd := func(string, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil }
	p := startFakeProc(t, c.nfcSock(), nfcd)
	until(t, c, "the NFC subscription", func() bool { return c.nfc.up && p.was(wire.Subscribe) })
	heard := func() bool {
		told := false
		for len(cards.out) > 0 {
			if o := <-cards.out; o.m.T == ui.MsgEvent && o.m.Event == ui.EventNFCState {
				told = true
			}
		}
		return told
	}
	heard()
	p.crash()
	until(t, c, "phone-nfcd gone", func() bool { return !c.nfc.up })
	if heard() {
		t.Fatal("the card pack was told to read the cards while phone-nfcd was away")
	}
	startFakeProc(t, c.nfcSock(), nfcd)
	until(t, c, "the new process", func() bool { return c.nfc.up })
	if !heard() {
		t.Fatalf("after the restart the card pack was not sent %s", ui.EventNFCState)
	}
}

// phone-audiod killed while music played and a call's voice sounded
// (selftest part svccrash): the music app used to show playing forever and
// the call stayed silent once a new audiod ran. The app now learns its
// stream stopped, and the voice, still wanted, plays on the new process.
func TestAudiodRestartStopsAppStreamsAndStartsSystemSoundsAgain(t *testing.T) {
	c := loopCore(t, t.TempDir())
	sock := filepath.Join(c.cfg.RunDir, svc.AudiodSock)
	var mu sync.Mutex
	n := 0
	audiod := func(method string, _ json.RawMessage) (any, error) {
		if method == "play" {
			mu.Lock()
			defer mu.Unlock()
			n++
			return audio.Stream{ID: fmt.Sprintf("s%d", n), App: "system", Category: audio.Call, State: ui.PlayPlaying}, nil
		}
		return map[string]bool{"ok": true}, nil
	}
	p := startFakeProc(t, sock, audiod)
	music := &App{M: &Manifest{ID: "com.phone.music", Name: "Music"}, running: true, ready: true, out: make(chan outbound, appOutQueue)}
	_ = c.onLoop(func() error { c.apps = append(c.apps, music); return nil })
	until(t, c, "the audio subscription", func() bool { return c.audioUp && p.was(wire.Subscribe) })
	p.event(map[string]any{"event": svc.AudioEventStream, "stream": audio.Stream{ID: "m1", App: "com.phone.music", Category: audio.Media, State: ui.PlayPlaying}})
	until(t, c, "the music stream", func() bool { _, ok := c.streams["m1"]; return ok })
	_ = c.onLoop(func() error { c.sound("voice:c1", "voice", audio.Call); return nil })
	first := ""
	until(t, c, "the call's voice", func() bool { first = c.sysStream["voice:c1"]; return first != "" })
	for len(music.out) > 0 {
		<-music.out
	}

	p.crash()
	p = startFakeProc(t, sock, audiod)
	until(t, c, "the call's voice on the new process", func() bool { id := c.sysStream["voice:c1"]; return id != "" && id != first })
	_ = c.onLoop(func() error {
		if len(c.streams) != 0 || c.nowPlaying() != nil {
			t.Errorf("the old process's streams are still playing: %+v", c.streams)
		}
		return nil
	})
	var told audio.Stream
	for len(music.out) > 0 {
		if o := <-music.out; o.m.Event == ui.EventAudio {
			_ = json.Unmarshal([]byte(o.m.Value), &told)
		}
	}
	if told.ID != "m1" || told.State != ui.PlayStopped {
		t.Errorf("the music app was told %+v, want m1 stopped", told)
	}
}

// A new phone-audiod process may take the Shell's subscription only after
// it answered the Shell's requests on other connections, and told its
// subscribers then of the streams they started (selftest part svccrash
// failed so about one run in eight under load). The call's voice played
// again, but the Shell's copy of the streams never had it, nor a sound
// started meanwhile; the outputs it read were older than audiod's.
func TestAudiodRestartSubscribedLate(t *testing.T) {
	c := loopCore(t, t.TempDir())
	sock := filepath.Join(c.cfg.RunDir, svc.AudiodSock)
	var proc atomic.Pointer[fakeProc]
	var mu sync.Mutex
	n, volume := 0, 0.5
	audiod := func(method string, params json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case svc.AudioPlay:
			var a struct{ Category string }
			_ = json.Unmarshal(params, &a)
			n++
			s := audio.Stream{ID: fmt.Sprintf("a%d", n), App: "system", Category: a.Category, State: ui.PlayPlaying}
			// As audiod's mixer: its subscribers hear of it before the answer goes.
			proc.Load().event(map[string]any{"event": svc.AudioEventStream, "stream": s})
			return s, nil
		case svc.AudioOutputs:
			return outputsView{Volume: volume}, nil
		}
		return map[string]bool{"ok": true}, nil
	}
	proc.Store(startFakeProc(t, sock, audiod))
	until(t, c, "the audio subscription", func() bool { return c.audioUp && proc.Load().was(wire.Subscribe) })
	_ = c.onLoop(func() error { c.sound("voice:c1", "voice", audio.Call); return nil })
	first := ""
	until(t, c, "the call's voice", func() bool { first = c.sysStream["voice:c1"]; _, ok := c.streams[first]; return ok })
	until(t, c, "the outputs", func() bool { return c.outputs.Volume == 0.5 })

	subscribing, register := make(chan struct{}, 1), make(chan struct{})
	late := func() {
		select {
		case subscribing <- struct{}{}:
		default:
		}
		<-register
	}
	proc.Load().crash()
	p := startFakeHub(t, sock, late, audiod)
	proc.Store(p)
	select {
	case <-subscribing:
	case <-time.After(raceScale * 10 * time.Second):
		t.Fatal("the Shell did not subscribe to the new process")
	}
	// Meanwhile an alarm goes off and the outputs change. The Shell that
	// does not wait asks for the outputs and plays the voice and the
	// alarm at once; give it the time.
	_ = c.onLoop(func() error { c.sound("alarm:a1", "alarm", audio.Alarm); return nil })
	asked := func() (plays int, outputs bool) {
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, m := range p.asked {
			if m == svc.AudioPlay {
				plays++
			}
			outputs = outputs || m == svc.AudioOutputs
		}
		return plays, outputs
	}
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if plays, outputs := asked(); plays == 2 && outputs {
			break
		}
	}
	mu.Lock()
	volume = 0.9
	mu.Unlock()
	p.event(map[string]any{"event": svc.AudioEventOutputs, "outputs": outputsView{Volume: 0.9}})
	close(register)

	ok, got := false, ""
	for end := time.Now().Add(raceScale * 10 * time.Second); !ok && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		_ = c.onLoop(func() error {
			voice, alarm := c.sysStream["voice:c1"], c.sysStream["alarm:a1"]
			_, v := c.streams[voice]
			_, a := c.streams[alarm]
			ok = voice != first && v && a && c.outputs.Volume == 0.9
			got = fmt.Sprintf("voice %q, alarm %q, streams %v, outputs' volume %v", voice, alarm, slices.Sorted(maps.Keys(c.streams)), c.outputs.Volume)
			return nil
		})
	}
	if !ok {
		t.Errorf("after the restart: %s; want the new voice and the alarm among the streams, volume 0.9", got)
	}
}

// registerAfter is a register hook of startFakeHub: the subscription is
// registered once the service sent its answer on answered (at most a
// second later, for a Shell that waits for the subscription first) and
// arrive has run, which tells the service's subscribers of nothing: it
// has none yet.
func registerAfter(answered <-chan struct{}, arrive func()) func() {
	return func() {
		select {
		case <-answered:
		case <-time.After(time.Second):
		}
		arrive()
	}
}

func poke(ch chan<- struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// A new phone-smsd process (a restart, or the first at boot) keeps what
// came while no Shell listened and gives it in its answer to unnotified.
// A message that came after that answer, but before smsd had the Shell's
// subscription, was told to no one, and the Shell, which asked once on
// connecting, did not show it until its next connection.
func TestSmsdSubscribedLate(t *testing.T) {
	c := loopCore(t, t.TempDir())
	msgs := &App{M: &Manifest{ID: appMessages, Name: "Messages", Permissions: []string{ui.PermSMS}}, running: true, ready: true,
		out: make(chan outbound, appOutQueue)}
	_ = c.onLoop(func() error { c.apps = append(c.apps, msgs); return nil })
	m := ui.SMS{ID: "in1", Thread: "13800000021", Peer: "13800000021", Dir: "in", Text: "came as smsd started"}
	var mu sync.Mutex
	var waiting []ui.SMS
	answered, notified := make(chan struct{}, 1), make(chan string, 4)
	smsd := func(method string, params json.RawMessage) (any, error) {
		switch method {
		case svc.SMSUnnotified:
			mu.Lock()
			defer mu.Unlock()
			res := svc.SMSUnnotifiedRes{Messages: slices.Clone(waiting)}
			poke(answered)
			return res, nil
		case svc.SMSNotified:
			var a struct{ IDs []string }
			_ = json.Unmarshal(params, &a)
			for _, id := range a.IDs {
				notified <- id
			}
		}
		return map[string]bool{"ok": true}, nil
	}
	startFakeHub(t, c.smsSock(), registerAfter(answered, func() {
		mu.Lock()
		defer mu.Unlock()
		waiting = append(waiting, m)
	}), smsd)
	select {
	case id := <-notified:
		if id != m.ID {
			t.Fatalf("smsd was told %s was shown, want %s", id, m.ID)
		}
	case <-time.After(raceScale * 10 * time.Second):
		t.Fatal("the message that came before smsd had the subscription was never shown")
	}
}

// phone-pushd the same: a push that came after its answer to pending, but
// before it had the Shell's subscription, waited in pushd until the
// Shell's next connection.
func TestPushdSubscribedLate(t *testing.T) {
	c := loopCore(t, t.TempDir())
	m := push.Message{ID: "p1", App: "com.test.chat", Title: "Hello"}
	var mu sync.Mutex
	var pending []push.Message
	answered, acked := make(chan struct{}, 1), make(chan string, 4)
	pushd := func(method string, params json.RawMessage) (any, error) {
		switch method {
		case svc.PushPending:
			mu.Lock()
			defer mu.Unlock()
			res := append([]push.Message{}, pending...)
			poke(answered)
			return res, nil
		case svc.PushAck:
			var a struct{ ID string }
			_ = json.Unmarshal(params, &a)
			acked <- a.ID
		}
		return map[string]bool{"ok": true}, nil
	}
	startFakeHub(t, c.pushSock(), registerAfter(answered, func() {
		mu.Lock()
		defer mu.Unlock()
		pending = append(pending, m)
	}), pushd)
	select {
	case id := <-acked:
		if id != m.ID {
			t.Fatalf("pushd was acknowledged %s, want %s", id, m.ID)
		}
	case <-time.After(raceScale * 10 * time.Second):
		t.Fatal("the push that came before pushd had the subscription never reached the Shell")
	}
}

// phone-mediad killed during a chat sample call (selftest part svccrash): the
// Shell used to keep counting the call (the status bar's mark, the media
// keys, no notification sound) and the app never learned, its call screen up on a call nobody
// carried. The call now ends with the process and the app is told why; a
// call the app ended itself is not ended again.
func TestMediadRestartEndsTheAppsCalls(t *testing.T) {
	c := loopCore(t, t.TempDir())
	sock := filepath.Join(c.cfg.RunDir, svc.MediadSock)
	var mu sync.Mutex
	n := 0
	mediad := func(method string, _ json.RawMessage) (any, error) {
		if method == svc.MediaCallStart {
			mu.Lock()
			defer mu.Unlock()
			n++
			id := fmt.Sprintf("call%d", n)
			return ui.CallStartResult{CallID: id, Local: id + ".local", Remote: id + ".remote"}, nil
		}
		return map[string]int{"seconds": 1}, nil
	}
	p := startFakeProc(t, sock, mediad)
	chat := &App{M: &Manifest{ID: "com.example.chat", Name: "Chat sample"}, running: true, ready: true, out: make(chan outbound, appOutQueue)}
	_ = c.onLoop(func() error { c.apps = append(c.apps, chat); return nil })
	ask := func(cp string, args any) {
		t.Helper()
		raw, _ := json.Marshal(args)
		var err error
		answered := false
		_ = c.onLoop(func() error {
			c.broker.dispatch(chat, ui.Msg{Cap: cp, Args: raw}, func(_ any, e error) { err, answered = e, true })
			return nil
		})
		until(t, c, "the answer to "+cp, func() bool { return answered })
		if err != nil {
			t.Fatalf("%s: %v", cp, err)
		}
	}
	told := func() []string {
		var ev []string
		for len(chat.out) > 0 {
			if o := <-chat.out; o.m.Event == ui.EventCallEnded {
				ev = append(ev, o.m.Value+" "+o.m.Text)
			}
		}
		return ev
	}

	ask(ui.CapCallStart, ui.CallStartArgs{Peer: "zhangsan", Video: true})
	ask(ui.CapCallEnd, ui.CallControlArgs{CallID: "call1"})
	ask(ui.CapCallStart, ui.CallStartArgs{Peer: "zhangsan", Video: true})
	if err := c.onLoop(func() error {
		if _, kind := c.statusMid(); len(c.calls) != 1 || kind != "call" {
			return fmt.Errorf("before: calls %v, status bar %q", c.calls, kind)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p.crash()
	startFakeProc(t, sock, mediad)
	until(t, c, "the lost call ended", func() bool { return len(c.calls) == 0 })
	_ = c.onLoop(func() error {
		if mid, kind := c.statusMid(); kind == "call" {
			t.Errorf("after: the status bar still shows %q", mid)
		}
		return nil
	})
	if ev := told(); len(ev) != 1 || ev[0] != "call2 "+tr.T("the media service stopped") {
		t.Errorf("the app was told %q, want call2 ended once, saying why", ev)
	}
}

// phone-nfcd killed while an app read a card held to the phone: the sheet
// "Keep the card on the phone" used to stay up over a session no process
// had, until the user pressed Back (it waited for nfcd's reader.end). It
// now goes with the process, and the app's next exchange is refused.
func TestNfcdRestartEndsTheReaderSheet(t *testing.T) {
	c := loopCore(t, t.TempDir())
	nfcd := func(method string, _ json.RawMessage) (any, error) {
		switch method {
		case svc.NFCReaderOpen:
			return map[string]string{"session": "r1"}, nil
		case svc.NFCReaderWait:
			return ui.NFCTag{UID: "04C0FFEE", ISODep: true, Session: "r1"}, nil
		}
		return map[string]bool{"ok": true}, nil
	}
	p := startFakeProc(t, c.nfcSock(), nfcd)
	until(t, c, "the NFC subscription", func() bool { return c.nfc.up && p.was(wire.Subscribe) })
	wallet := &App{M: &Manifest{ID: "com.example.pay", Name: "Wallet", Permissions: []string{ui.PermNFC}}, running: true, ready: true,
		out: make(chan outbound, appOutQueue)}
	var tag ui.NFCTag
	var err error
	answered := false
	_ = c.onLoop(func() error {
		c.apps, c.fg = append(c.apps, wallet), wallet
		c.nfcRead(wallet, ui.NFCReadArgs{}, func(v any, e error) { tag, _ = v.(ui.NFCTag); err, answered = e, true })
		return nil
	})
	until(t, c, "the card read", func() bool { return answered })
	if failed := c.onLoop(func() error {
		if err != nil || tag.Session != "r1" || c.nfc.reader == nil || !c.nfc.reader.kept {
			return fmt.Errorf("before: %+v, %v; sheet %+v", tag, err, c.nfc.reader)
		}
		return nil
	}); failed != nil {
		t.Fatal(failed)
	}
	p.crash()
	startFakeProc(t, c.nfcSock(), nfcd)
	until(t, c, "the reader sheet gone", func() bool {
		return c.nfc.reader == nil && !slices.ContainsFunc(c.overlays, func(o overlay) bool { _, ok := o.(*readerOverlay); return ok })
	})
	refused := false
	_ = c.onLoop(func() error {
		c.nfcTransceive(wallet, ui.NFCTransceiveArgs{Session: "r1", APDU: "00B0950000"}, func(_ any, e error) { refused = e != nil })
		return nil
	})
	if !refused {
		t.Error("an exchange on the lost session was not refused")
	}
}

// TestImedLostMidWordKeepsTheKey: imed dies half-way through a word the
// built-in engine cannot take on (imed committed a part of it, which the
// built-in engine does not); the next key was for that word and must not
// reach the field (Backspace deleting committed text, Enter sending the
// message). The key after it goes to the built-in engine.
// TestImedLostMidWordKeepsTheWord (imeclient_test.go) is the word taken on.
func TestImedLostMidWordKeepsTheKey(t *testing.T) {
	for _, name := range []string{"backspace", "enter"} {
		sock := filepath.Join(t.TempDir(), svc.ImedSock)
		p := startFakeProc(t, sock, func(method string, _ json.RawMessage) (any, error) {
			if method == svc.IMEKey {
				return imeKeyReply{Handled: true, Text: "x", State: ime.State{Keypad: ime.QWERTY, Mode: ime.Zh, Composing: true, Active: true,
					Preedit: "bei", Rows: []ime.Row{{Items: []string{"x", "y"}, Active: true, Numbered: true}}}}, nil
			}
			return ime.State{Keypad: ime.QWERTY, Mode: ime.Zh}, nil
		})
		c := newIMEClient(sock, "", ime.QWERTY, t.Logf)
		if ok, _ := c.Handle(ime.Key{Name: "rune", Rune: 'b'}); !ok || !c.Remote() || !c.Composing() {
			t.Fatalf("handled=%v remote=%v composing=%v, want a composition in imed", ok, c.Remote(), c.Composing())
		}
		p.crash()
		ok, text := c.Handle(ime.Key{Name: name, Before: "ok"})
		if !ok || text != "" {
			t.Errorf("%s after imed died mid-word: handled=%v text=%q, want it kept from the field", name, ok, text)
		}
		if c.Composing() || len(c.Rows()) != 0 || c.Remote() {
			t.Errorf("%s: composing=%v rows=%v remote=%v, want the lost word's bar gone", name, c.Composing(), c.Rows(), c.Remote())
		}
		if ok, _ := c.Handle(ime.Key{Name: "enter", Before: "ok"}); ok {
			t.Errorf("enter after %s: handled by the built-in engine, want it for the field", name)
		}
	}
}
