package chargercmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// callBack is the number an emergency service calls back from, as
// telephonyd gives it.
const callBack = "+441632960123"

var (
	earpieceOut = route.Output{ID: route.Earpiece, Kind: route.Earpiece, Key: route.Earpiece, Modem: true}
	speakerOut  = route.Output{ID: route.Speaker, Kind: route.Speaker, Key: route.Speaker, Modem: true}
	headsetOut  = route.Output{ID: route.Wired, Kind: route.Wired, Mic: true, Modem: true, Key: route.Wired}
)

// callStatus is the call in the status file the screen writes.
func callStatus(t *testing.T, d *dataLocked) map[string]any {
	t.Helper()
	path := filepath.Join(t.TempDir(), "status")
	writeLockedStatus(path, d, &output{})
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Call map[string]any `json:"call"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	return st.Call
}

// count is how many times s is in list.
func count(list []string, s string) int {
	n := 0
	for _, l := range list {
		if l == s {
			n++
		}
	}
	return n
}

// The call page's rows as the dialer's call screen has them: Hang up
// focused, the speaker, the mute once the call is connected. OK (the
// power key too) on the speaker asks phone-audiod for it and back, the
// page saying it at once; on the mute it asks telephonyd, and the page
// shows the call muted as telephonyd's event says. A speaker
// phone-audiod refused is shown off again; the call over, its sound goes
// back to the earpiece. The status file has the mute and the speaker.
func TestDataLockedCallControls(t *testing.T) {
	r, p := newSOSRig(t, &gbStatus)
	s := r.d.sound.(*fakeSound)
	r.d.key(r.at(2*time.Second), "enter")
	r.d.dialed(r.at(2*time.Second), "112", "c1", nil)
	r.d.telCall(r.at(2*time.Second), ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "alerting"})
	for _, k := range []string{"down", "down", "enter"} {
		r.d.key(r.at(3*time.Second), k)
	}
	f := r.scr.last(t)
	if got := page(f); got != "112|Ringing…|Speaker|Hang up|[Speaker off]" || f.Soft[1] != "Speaker off" || f.Body[f.Focus].ID != rowSpeaker ||
		strings.Join(s.routes, ",") != "speaker" || len(p.mutes) != 0 || r.d.focused() != rowSpeaker {
		t.Fatalf("the speaker before the answer: %q, soft %q, routes %v, mutes %v", got, f.Soft, s.routes, p.mutes)
	}
	r.d.telCall(r.at(4*time.Second), ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "active"})
	r.d.key(r.at(5*time.Second), "down")
	r.d.key(r.at(5*time.Second), "power")
	if got := page(r.scr.last(t)); strings.Join(p.mutes, ",") != "c1 on" || got != "112|In call|Speaker|Hang up|Speaker off|[Mute]" {
		t.Errorf("the mute asked: %v, %q", p.mutes, got)
	}
	r.d.telCall(r.at(5*time.Second), ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "active", Muted: true})
	if got := page(r.scr.last(t)); got != "112|In call|Muted · Speaker|Hang up|Speaker off|[Unmute]" {
		t.Errorf("muted: %q", got)
	}
	if st := callStatus(t, r.d); st["muted"] != true || st["speaker"] != true || st["ringback"] != false {
		t.Errorf("status %v", st)
	}
	for _, k := range []string{"enter", "up", "enter"} {
		r.d.key(r.at(6*time.Second), k)
	}
	if got := page(r.scr.last(t)); strings.Join(p.mutes, ",") != "c1 on,c1 off" || strings.Join(s.routes, ",") != "speaker,earpiece" ||
		got != "112|In call|Muted|Hang up|[Speaker]|Unmute" {
		t.Errorf("unmute and the speaker off: mutes %v, routes %v, %q", p.mutes, s.routes, got)
	}
	r.d.key(r.at(7*time.Second), "enter")
	r.d.routeFailed(r.at(7*time.Second), true, errors.New("no speaker on this card"))
	if got := page(r.scr.last(t)); got != "112|In call|Muted|Hang up|[Speaker]|Unmute" || r.d.speaker {
		t.Errorf("the speaker refused: %q", got)
	}
	r.d.key(r.at(8*time.Second), "enter")
	r.d.telCall(r.at(9*time.Second), ui.TelCall{ID: "c1", Number: "112", State: "ended", Reason: "remote"})
	if strings.Join(s.routes, ",") != "speaker,earpiece,speaker,speaker,earpiece" || r.d.speaker || len(p.hangups) != 0 {
		t.Errorf("the call over on the speaker: routes %v, speaker %v, hung up %v", s.routes, r.d.speaker, p.hangups)
	}
	for _, w := range []string{"emergency call: speaker on", "emergency call c1: mute on", "emergency call c1: mute off", "emergency call: speaker off",
		"emergency call: speaker on: no speaker on this card"} {
		if count(r.logs, w) == 0 {
			t.Errorf("log %q: no %q", r.logs, w)
		}
	}
	r.d.key(r.at(10*time.Second), "enter")
	if got := page(r.scr.last(t)); got != "112|Calling…|[Hang up]|Speaker" {
		t.Errorf("the next call: %q", got)
	}
}

// The keypad's keys send their tones into the call once it is connected
// (telephonyd's dtmf), a request a key: digits, * and #, and a full
// keyboard's letter by its Fn character (the SKU's layer), shifted or
// not. Before the answer, while the call is held and once it is being
// hung up, none; keys without a tone never, nor do they move the focus.
// The page shows the tones telephonyd says the call has had.
func TestDataLockedKeypadSendsTonesWhileConnected(t *testing.T) {
	r, p := newSOSRig(t, &gbStatus)
	r.d.fn = map[string]string{"w": "1", "e": "2", "r": "3", "a": "*"}
	r.d.key(r.at(2*time.Second), "enter")
	r.d.key(r.at(2*time.Second), "1")
	r.d.dialed(r.at(2*time.Second), "112", "c1", nil)
	r.d.telCall(r.at(3*time.Second), ui.TelCall{ID: "c1", Number: "112", State: "dialing"})
	r.d.key(r.at(3*time.Second), "5")
	r.d.telCall(r.at(3*time.Second), ui.TelCall{ID: "c1", Number: "112", State: "alerting"})
	r.d.key(r.at(3*time.Second), "w")
	if len(p.tones) != 0 {
		t.Fatalf("tones before the answer: %v", p.tones)
	}
	r.d.telCall(r.at(4*time.Second), ui.TelCall{ID: "c1", Number: "112", State: "active"})
	for _, k := range []string{"1", "*", "#", "0", "W", "e", "A", "x", "fn", "esc", "home", "12", ""} {
		r.d.key(r.at(5*time.Second), k)
	}
	if got := strings.Join(p.tones, ","); got != "c1 1,c1 *,c1 #,c1 0,c1 1,c1 2,c1 *" {
		t.Errorf("tones: %q", got)
	}
	r.d.telCall(r.at(5*time.Second), ui.TelCall{ID: "c1", Number: "112", State: "active", DTMF: "1*#012*"})
	if got := page(r.scr.last(t)); got != "112|In call|Keys sent: 1*#012*|[Hang up]|Speaker|Mute" {
		t.Errorf("the tones sent: %q", got)
	}
	r.d.telCall(r.at(6*time.Second), ui.TelCall{ID: "c1", Number: "112", State: "held", DTMF: "1*#012*"})
	r.d.key(r.at(6*time.Second), "3")
	r.d.telCall(r.at(7*time.Second), ui.TelCall{ID: "c1", Number: "112", State: "active", DTMF: "1*#012*"})
	r.d.key(r.at(7*time.Second), "f4")
	r.d.key(r.at(7*time.Second), "4")
	if len(p.tones) != 7 || strings.Join(p.hangups, ",") != "c1" {
		t.Errorf("held, then hanging up: tones %v, hung up %v", p.tones, p.hangups)
	}
}

// On the call page the volume keys set the call volume of the output the
// call is on, as the Shell's callVolumeKey does: from the call category's
// default a step at a time, never below a step, the page saying it; the
// speaker's own once the call is on it, the earpiece's kept. The focus
// stays (the 6T's power key still hangs up), and on the numbers' page
// they move the focus and set nothing. Where phone-audiod reaches no call
// volume (no outputs yet, or none for the output the call is on) they set
// nothing, said in the log once for each output.
func TestDataLockedVolumeKeysSetTheCallVolume(t *testing.T) {
	r, p := newSOSRig(t, &gbStatus)
	s := r.d.sound.(*fakeSound)
	r.d.key(r.at(time.Second), "voldown")
	if got := page(r.scr.last(t)); got != sosOnly+"|112|[999]|911" || len(s.volumes) != 0 {
		t.Errorf("the numbers' page: %q, volumes %v", got, s.volumes)
	}
	r.d.key(r.at(time.Second), "volup")
	r.d.key(r.at(2*time.Second), "enter")
	r.d.dialed(r.at(2*time.Second), "112", "c1", nil)
	r.d.key(r.at(3*time.Second), "volup")
	r.d.key(r.at(3*time.Second), "voldown")
	if len(s.volumes) != 0 || count(r.logs, "volume key in the call: no call volume on the earpiece") != 1 {
		t.Errorf("no outputs yet: volumes %v, log %q", s.volumes, r.logs)
	}
	r.d.audioOutputs(outputsView{Decision: route.Decision{Outputs: []route.Output{speakerOut, earpieceOut}, ModemCall: route.Earpiece},
		CallVolume: []string{route.Earpiece, route.Speaker}})
	r.d.key(r.at(4*time.Second), "volup")
	if got := page(r.scr.last(t)); got != "112|Calling…|Call volume 90%|[Hang up]|Speaker" || strings.Join(s.volumes, ",") != "earpiece 0.9" {
		t.Errorf("volume up: %q, volumes %v", got, s.volumes)
	}
	for range 10 {
		r.d.key(r.at(5*time.Second), "voldown")
	}
	if got := page(r.scr.last(t)); got != "112|Calling…|Call volume 10%|[Hang up]|Speaker" || len(s.volumes) != 11 || s.volumes[10] != "earpiece 0.1" ||
		s.volumes[9] != "earpiece 0.1" {
		t.Errorf("down to a step: %q, volumes %v", got, s.volumes)
	}
	for _, k := range []string{"down", "enter", "volup"} {
		r.d.key(r.at(6*time.Second), k)
	}
	if got := page(r.scr.last(t)); got != "112|Calling…|Speaker|Call volume 90% · Phone speaker|Hang up|[Speaker off]" || s.volumes[11] != "speaker 0.9" {
		t.Errorf("on the speaker: %q, volumes %v", got, s.volumes)
	}
	r.d.key(r.at(7*time.Second), "enter")
	r.d.key(r.at(7*time.Second), "volup")
	if got := page(r.scr.last(t)); got != "112|Calling…|Call volume 20%|Hang up|[Speaker]" || s.volumes[12] != "earpiece 0.2" {
		t.Errorf("the earpiece again: %q, volumes %v", got, s.volumes)
	}
	r.d.audioOutputs(outputsView{Decision: route.Decision{Outputs: []route.Output{speakerOut, earpieceOut, headsetOut}, ModemCall: route.Wired},
		CallVolume: []string{route.Earpiece, route.Speaker}})
	r.d.key(r.at(8*time.Second), "volup")
	r.d.key(r.at(8*time.Second), "volup")
	if len(s.volumes) != 13 || count(r.logs, "volume key in the call: no call volume on the wired") != 1 {
		t.Errorf("a headset without a call volume: volumes %v, log %q", s.volumes, r.logs)
	}
	r.d.audioLost()
	r.d.key(r.at(9*time.Second), "volup")
	if len(s.volumes) != 13 || len(p.hangups) != 0 || r.d.call == nil {
		t.Errorf("phone-audiod away: volumes %v, hung up %v", s.volumes, p.hangups)
	}
}

// A volume shown names the output, unless it is the earpiece, as the
// Shell's volume overlay does for the outputs a cellular call reaches.
func TestCallVolumeShown(t *testing.T) {
	newLockedRig(t, "")
	for _, c := range []struct {
		o    route.Output
		want string
	}{
		{earpieceOut, "Call volume 50%"},
		{speakerOut, "Call volume 50% · Phone speaker"},
		{headsetOut, "Call volume 50% · Wired headset"},
		{route.Output{ID: route.Wired, Kind: route.Wired, Key: route.Wired}, "Call volume 50% · Wired headphones"},
		{route.Output{ID: "usb:1", Kind: route.USB, Name: "KA3"}, "Call volume 50% · KA3"},
	} {
		if got := callVolumeShown(c.o, 0.5); got != c.want {
			t.Errorf("%+v: %q, want %q", c.o, got, c.want)
		}
	}
}

// The local ringback tone plays while the far end rings, as the Shell's
// cellSound plays it: on at "alerting" (a "dialing" after it keeps it),
// off once the call is connected, and when it ends, fails or is gone
// from telephonyd; once each way. The status file says it.
func TestDataLockedRingbackFollowsTheCall(t *testing.T) {
	r, _ := newSOSRig(t, &gbStatus)
	s := r.d.sound.(*fakeSound)
	call := func(id, state string) {
		r.d.telCall(r.at(3*time.Second), ui.TelCall{ID: id, Number: "112", State: state})
	}
	r.d.key(r.at(2*time.Second), "enter")
	r.d.dialed(r.at(2*time.Second), "112", "c1", nil)
	call("c1", "dialing")
	if len(s.rings) != 0 {
		t.Errorf("dialing: %v", s.rings)
	}
	call("c1", "alerting")
	call("c1", "alerting")
	call("c1", "dialing")
	if st := callStatus(t, r.d); strings.Join(s.rings, ",") != "on" || st["ringback"] != true {
		t.Errorf("alerting: %v, status %v", s.rings, st)
	}
	call("c1", "active")
	call("c1", "held")
	call("c1", "ended")
	if strings.Join(s.rings, ",") != "on,off" {
		t.Errorf("connected, then ended: %v", s.rings)
	}

	r.d.key(r.at(4*time.Second), "enter")
	r.d.dialed(r.at(4*time.Second), "112", "c2", nil)
	call("c2", "alerting")
	r.d.key(r.at(4*time.Second), "f4")
	if strings.Join(s.rings, ",") != "on,off,on" {
		t.Errorf("hanging up while it rings: %v", s.rings)
	}
	call("c2", "ended")
	if strings.Join(s.rings, ",") != "on,off,on,off" {
		t.Errorf("ended while it rang: %v", s.rings)
	}

	r.d.key(r.at(5*time.Second), "enter")
	call("c3", "alerting")
	r.d.dialed(r.at(5*time.Second), "112", "c3", nil)
	if strings.Join(s.rings, ",") != "on,off,on,off,on" {
		t.Errorf("alerting before the dial's answer: %v", s.rings)
	}
	r.d.telLost(r.at(6 * time.Second))
	r.d.telUp(r.at(6*time.Second), gbStatus)
	r.d.telCalls(r.at(6*time.Second), nil)
	if strings.Join(s.rings, ",") != "on,off,on,off,on,off" || r.d.call != nil {
		t.Errorf("gone from telephonyd: %v", s.rings)
	}
	if count(r.logs, "ringback tone: on") != 3 || count(r.logs, "ringback tone: off") != 3 {
		t.Errorf("log %q", r.logs)
	}
}

// fakeAudiod is phone-audiod behind phone-audiod.socket, which keeps the
// socket while the process restarts: die ends a run (the subscriptions to
// its events close, its streams going with it) and the next run takes the
// connections made from then on. Run n, "r<n>", tells its run (state),
// names its streams from a1 on ending in it (audio.StreamID) and refuses
// to stop one of another; it has an earpiece and a speaker with call
// volumes. heard: what each run got, in turn; onPlay, if set, runs at
// each play, mu held; stopTakes: how long a stop takes to be answered
// once heard. Both are set with mu held: the requests reach it by
// recvmsg, which the race detector does not take for an order.
type fakeAudiod struct {
	mu        sync.Mutex
	run       int
	subs      []*wire.Conn
	played    map[int]int
	heard     map[int][]string
	onPlay    func(run int, name string)
	stopTakes time.Duration
}

func startFakeAudiod(t *testing.T, sock string) *fakeAudiod {
	t.Helper()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeAudiod{run: 1, played: map[int]int{}, heard: map[int][]string{}}
	t.Cleanup(func() { ln.Close(); f.restart() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			run := f.run
			f.mu.Unlock()
			conn := wire.New(nc)
			go wire.ServeConn(conn, func(method string, params json.RawMessage) (any, error) {
				res, err := f.handle(conn, run, method, params)
				if method == svc.AudioControl {
					f.mu.Lock()
					wait := f.stopTakes
					f.mu.Unlock()
					time.Sleep(wait)
				}
				return res, err
			})
		}
	}()
	return f
}

func (f *fakeAudiod) handle(conn *wire.Conn, run int, method string, params json.RawMessage) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var a map[string]any
	_ = json.Unmarshal(params, &a)
	r := fmt.Sprintf("r%d", run)
	switch method {
	case wire.Subscribe:
		f.subs = append(f.subs, conn)
	case svc.AudioState:
		return map[string]any{"run": r, "streams": []audio.Stream{}}, nil
	case svc.AudioOutputs:
		return map[string]any{"outputs": []route.Output{speakerOut, earpieceOut}, "media": route.Speaker, "modem_call": route.Earpiece,
			"call_volume": []string{route.Earpiece, route.Speaker}}, nil
	case svc.AudioPlay:
		f.heard[run] = append(f.heard[run], fmt.Sprintf("play %v %v %v %v", a["app"], a["name"], a["category"], a["source"]))
		f.played[run]++
		name := fmt.Sprint(a["name"])
		if f.onPlay != nil {
			f.onPlay(run, name)
		}
		return audio.Stream{ID: audio.StreamID("a", f.played[run], r), App: "system", Name: name, Category: audio.Call, State: ui.PlayPlaying}, nil
	case svc.AudioControl:
		id := fmt.Sprint(a["id"])
		f.heard[run] = append(f.heard[run], fmt.Sprintf("%v %s", a["op"], id))
		if audio.RunOf(id) != r {
			return nil, errors.New("no stream " + id)
		}
	case svc.AudioRoute:
		f.heard[run] = append(f.heard[run], fmt.Sprintf("route %v", a["route"]))
	case svc.AudioVolume:
		f.heard[run] = append(f.heard[run], fmt.Sprintf("volume %v %v %v", a["category"], a["output"], a["level"]))
	default:
		return nil, errors.New("not here: " + method)
	}
	return map[string]bool{"ok": true}, nil
}

// die ends the run; mu held.
func (f *fakeAudiod) die() {
	for _, c := range f.subs {
		c.Close()
	}
	f.subs = nil
	f.run++
}

func (f *fakeAudiod) restart() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.die()
}

// got is what run n heard.
func (f *fakeAudiod) got(n int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.heard[n])
}

func (f *fakeAudiod) all() map[int][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.heard)
}

// The screen's phone-audiod client against a phone-audiod that restarts
// mid-ring: the next run plays the ringback again, as the Shell's
// audioBack plays it, the stream of the run before forgotten, never
// stopped on the next; the stop once the call is answered goes to the
// stream that plays, and the voice that starts then plays again after
// another restart. A tone the next run started before the client heard
// of that run is not played twice.
func TestAudiodPlaysTheCallsToneAgainAfterARestart(t *testing.T) {
	sock := filepath.Join(t.TempDir(), svc.AudiodSock)
	f := startFakeAudiod(t, sock)
	r, _ := newSOSRig(t, &gbStatus)
	events := make(chan func(*dataLocked, time.Time), 16)
	a := newAudiod(sock, events)
	r.d.sound = a
	go a.follow()
	// until runs the screen's events in turn until done.
	until := func(what string, done func() bool) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for !done() {
			select {
			case ev := <-events:
				ev(r.d, r.at(3*time.Second))
			case <-deadline:
				t.Fatalf("%s: phone-audiod heard %v; log %q", what, f.all(), r.logs)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	heard := func(n int, want ...string) func() bool { return func() bool { return slices.Equal(f.got(n), want) } }
	call := func(id, state string) {
		r.d.telCall(r.at(3*time.Second), ui.TelCall{ID: id, Number: "112", State: state})
	}
	const ringback, voice = "play system ringback call tone:ringback", "play system voice call tone:voice"

	until("subscribed", func() bool { return r.d.outs != nil })
	r.d.key(r.at(2*time.Second), "enter")
	r.d.dialed(r.at(2*time.Second), "112", "c1", nil)
	call("c1", "alerting")
	until("the ringback", heard(1, ringback))
	f.restart()
	until("the ringback on the next run", heard(2, ringback))
	call("c1", "active")
	until("answered", heard(2, ringback, "stop a1.r2", voice))
	f.restart()
	until("the voice on the next run", heard(3, voice))
	call("c1", "ended")
	until("ended", heard(3, voice, "stop a1.r3"))

	// The call volume, sent first as the client comes up, says it heard of
	// run 4; the ringback reached run 4 before it, on a connection of its own.
	const vol = "volume call earpiece 0.4"
	r.d.vols = map[string]float64{route.Earpiece: 0.4}
	f.restart()
	r.d.key(r.at(4*time.Second), "enter")
	r.d.dialed(r.at(4*time.Second), "112", "c2", nil)
	call("c2", "alerting")
	until("the next call", func() bool {
		h := f.got(4)
		return len(h) == 2 && slices.Contains(h, ringback) && slices.Contains(h, vol)
	})
	call("c2", "ended")
	until("the next call ended", func() bool { h := f.got(4); return len(h) == 3 && h[2] == "stop a1.r4" })
	if got := f.got(1); !slices.Equal(got, []string{ringback}) {
		t.Errorf("run 1 heard %q", got)
	}
	for _, w := range []string{"ringback tone: stream a1.r1 went with its phone-audiod", "voice tone: stream a2.r2 went with its phone-audiod"} {
		if count(r.logs, w) != 1 {
			t.Errorf("log %q: no %q", r.logs, w)
		}
	}
	if count(r.logs, "ringback tone: on") != 2 || count(r.logs, "voice tone: on") != 1 {
		t.Errorf("log %q", r.logs)
	}
}

// phone-charger --data-locked with telephonyd's and phone-audiod's
// sockets in --run-dir (fake ones) and the Shell's call volumes in its
// settings: phone-audiod gets those as it comes up; the ringback tone
// plays while 112 rings, again on the next phone-audiod after the first
// died, and stops once the call is answered, the far end's voice playing
// then; in the call the speaker, the call volume on it (a step from the
// one kept), the mute and the keypad's 5 and # go to their services as
// the Shell's call screen sends them (a character key as phone-paint
// sends it, its long press's retype not again); the call over, the voice
// stops and its sound goes back to the earpiece, both heard by the time
// phone-charger has ended, though phone-audiod is slow to answer a stop.
// The settings stay as they were. The renderer's script (sosCtlKeys)
// waits for each page.
func TestRunCallControlsOnTheDataLockedScreen(t *testing.T) {
	run := t.TempDir()
	var mu sync.Mutex
	var tel []string
	call := ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "active", Emergency: true}
	events := make(chan ui.TelCall, 8)
	telHub, err := wire.ServeHub(filepath.Join(run, svc.TelephonydSock), func(method string, params json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		var a struct {
			ui.DTMFArgs
			Number string `json:"number"`
			On     bool   `json:"on"`
		}
		_ = json.Unmarshal(params, &a)
		switch method {
		case svc.TelStatus:
			return map[string]any{"radio": true, "emergency_numbers": gbStatus.Emergency, "emergency_country": "gb"}, nil
		case svc.TelCalls:
			return []ui.TelCall{}, nil
		case svc.TelDial:
			tel = append(tel, "dial "+a.Number)
			for _, st := range []string{"dialing", "alerting"} {
				events <- ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: st, Emergency: true}
			}
			return map[string]string{"call_id": "c1"}, nil
		case svc.TelMute:
			tel = append(tel, fmt.Sprintf("mute %s %v", a.CallID, a.On))
			call.Muted = a.On
		case svc.TelDTMF:
			tel = append(tel, fmt.Sprintf("dtmf %s %s", a.CallID, a.Tones))
			call.DTMF += a.Tones
		case svc.TelHangup:
			tel = append(tel, "hangup "+a.CallID)
			call.State, call.Reason = "ended", "local"
		default:
			return nil, errors.New("not here: " + method)
		}
		events <- call
		return map[string]bool{"ok": true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for c := range events {
			time.Sleep(30 * time.Millisecond)
			telHub.Broadcast(map[string]any{"event": svc.TelEventCall, "call": c})
		}
	}()
	// The first phone-audiod dies as it starts the ringback; telephonyd
	// answers once the next has played it.
	f := startFakeAudiod(t, filepath.Join(run, svc.AudiodSock))
	f.mu.Lock()
	f.stopTakes = 300 * time.Millisecond
	f.onPlay = func(n int, name string) {
		switch {
		case name != "ringback":
		case n == 1:
			f.die()
		default:
			mu.Lock()
			c := call
			mu.Unlock()
			events <- c
		}
	}
	f.mu.Unlock()
	held := filepath.Join(t.TempDir(), "phone-display.service")
	if err := os.WriteFile(held, []byte(shellWhy+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	settings := filepath.Join(state, "shell", "settings.json")
	const kept = `{"language":"en","theme":"amber","call_volumes":{"earpiece":0.3,"speaker":0.5}}`
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(kept), 0o600); err != nil {
		t.Fatal(err)
	}
	was, err := os.Stat(settings)
	if err != nil {
		t.Fatal(err)
	}
	r := runCharger(t, "sosctl", "", charging64, "--data-locked", held, "--run-dir", run, "--state-dir", state)
	const vols = "volume call earpiece 0.3,volume call speaker 0.5"
	wantNext := vols + ",play system ringback call tone:ringback,stop a1.r2,play system voice call tone:voice," +
		"route speaker,volume call speaker 0.6,stop a2.r2,route earpiece"
	first, next := f.got(1), f.got(2)
	mu.Lock()
	defer mu.Unlock()
	if got, want := strings.Join(tel, ","), "dial 112,mute c1 true,dtmf c1 5,dtmf c1 #,hangup c1"; got != want {
		t.Errorf("telephonyd heard %q, want %q", got, want)
	}
	if got, want := strings.Join(first, ","), vols+",play system ringback call tone:ringback"; got != want {
		t.Errorf("the first phone-audiod heard %q, want %q", got, want)
	}
	if got := strings.Join(next, ","); got != wantNext {
		t.Errorf("the next phone-audiod heard %q, want %q", got, wantNext)
	}
	for _, w := range []string{"ringback tone: on", "ringback tone: stream a1.r1 went with its phone-audiod", "ringback tone: off", "voice tone: on",
		"voice tone: off", "emergency call: speaker on", "emergency call c1: mute on", "emergency call c1: ended local", "dry run: would reboot"} {
		if !strings.Contains(r.log, w) {
			t.Errorf("log: no %q:\n%s", w, r.log)
		}
	}
	now, err := os.Stat(settings)
	if raw, _ := os.ReadFile(settings); err != nil || string(raw) != kept || !now.ModTime().Equal(was.ModTime()) {
		t.Errorf("the settings: %q, %v", raw, err)
	}
	if top, _ := os.ReadDir(state); len(top) != 1 {
		t.Errorf("the state directory: %v", top)
	}
}

// phone-charger --data-locked with telephonyd's and phone-audiod's
// sockets in --run-dir (fake ones) and the Shell's ring volume in its
// settings: 112 is dialled and hung up, and the emergency service calls
// back. The screen shows the call, its number as telephonyd gives it, and
// rings, phone-audiod's ringtone at that volume; the sound switch moved
// to vibrate stops it, back to ring plays it again, and the call key
// answers: telephonyd answers the call and the call page has it, the
// speaker on and the keypad's 5 sent. A call ringing in meanwhile is
// declined; the far end hangs up, the voice stops, the sound goes back to
// the earpiece and the numbers' page is back saying the call ended. The
// log never has the caller's number. The renderer's script (ringKeys)
// waits for each page.
func TestRunAnswersTheCallBackOnTheDataLockedScreen(t *testing.T) {
	run := t.TempDir()
	var mu sync.Mutex
	var tel []string
	back := ui.TelCall{ID: "c2", Number: callBack, Dir: "in", State: "incoming"}
	events := make(chan ui.TelCall, 16)
	telHub, err := wire.ServeHub(filepath.Join(run, svc.TelephonydSock), func(method string, params json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		var a struct {
			ui.DTMFArgs
			Number string `json:"number"`
		}
		_ = json.Unmarshal(params, &a)
		switch method {
		case svc.TelStatus:
			return map[string]any{"radio": true, "emergency_numbers": gbStatus.Emergency, "emergency_country": "gb"}, nil
		case svc.TelCalls:
			return []ui.TelCall{}, nil
		case svc.TelDial:
			tel = append(tel, "dial "+a.Number)
			for _, st := range []string{"dialing", "active"} {
				events <- ui.TelCall{ID: "c1", Number: a.Number, Dir: "out", State: st, Emergency: true}
			}
			return map[string]string{"call_id": "c1"}, nil
		case svc.TelHangup:
			tel = append(tel, "hangup "+a.CallID)
			switch a.CallID {
			case "c1":
				events <- ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "ended", Reason: "local", Emergency: true}
				events <- back
			case "c3":
				events <- ui.TelCall{ID: "c3", Number: "555", Dir: "in", State: "ended", Reason: "rejected"}
				back.State, back.Reason = "ended", "remote"
				events <- back
			}
		case svc.TelAnswer:
			tel = append(tel, "answer "+a.CallID)
			back.State = "active"
			events <- back
		case svc.TelDTMF:
			tel = append(tel, fmt.Sprintf("dtmf %s %s", a.CallID, a.Tones))
			events <- ui.TelCall{ID: "c3", Number: "555", Dir: "in", State: "incoming"}
		default:
			return nil, errors.New("not here: " + method)
		}
		return map[string]bool{"ok": true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for c := range events {
			time.Sleep(30 * time.Millisecond)
			telHub.Broadcast(map[string]any{"event": svc.TelEventCall, "call": c})
		}
	}()
	f := startFakeAudiod(t, filepath.Join(run, svc.AudiodSock))
	held := filepath.Join(t.TempDir(), "phone-display.service")
	if err := os.WriteFile(held, []byte(shellWhy+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	settings := filepath.Join(state, "shell", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"language":"en","ring_volume":0.6}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := runCharger(t, "ring", "", charging64, "--data-locked", held, "--run-dir", run, "--state-dir", state)
	const voice, ring = "play system voice call tone:voice", "volume ring  0.6,play system ringtone ring tone:ringtone"
	const wantHeard = voice + ",stop a1.r1," + ring + ",stop a2.r1," + ring + ",stop a3.r1," + voice + ",route speaker,stop a4.r1,route earpiece"
	heard := f.got(1)
	mu.Lock()
	defer mu.Unlock()
	if got, want := strings.Join(tel, ","), "dial 112,hangup c1,answer c2,dtmf c2 5,hangup c3"; got != want {
		t.Errorf("telephonyd heard %q, want %q", got, want)
	}
	if got := strings.Join(heard, ","); got != wantHeard {
		t.Errorf("phone-audiod heard %q, want %q", got, wantHeard)
	}
	rang := false
	for _, fr := range r.frames {
		body, _ := fr["body"].([]any)
		rang = rang || fr["title"] == "Incoming call" && len(body) == 3 && body[0].(map[string]any)["text"] == callBack && fmt.Sprint(fr["soft"]) == "[ Answer Decline]"
	}
	if !rang {
		t.Errorf("no frame of the call ringing: %v", r.frames)
	}
	for _, w := range []string{"incoming call c2", "ringing: on (ring)", "sound switch: vibrate", "sound switch: ring", "incoming call c2: answering",
		"incoming call c2: active", "incoming call: speaker on", "incoming call c3: declined beside call c2", "incoming call c2: ended remote",
		"dry run: would reboot"} {
		if !strings.Contains(r.log, w) {
			t.Errorf("log: no %q:\n%s", w, r.log)
		}
	}
	if strings.Contains(r.log, callBack) {
		t.Errorf("the log has the caller's number:\n%s", r.log)
	}
	if r.status["page"] != "" || r.status["call"] != nil || r.status["sound"] != "ring" || r.status["leaving"] != "reboot" {
		t.Errorf("status %v", r.status)
	}
}
