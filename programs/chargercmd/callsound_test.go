package chargercmd

import (
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/ui"
)

// The far end's voice (tone:voice) plays while the call is active, as
// the Shell's cellSound plays it: never before the answer, off while the
// call is held and on again, still on while the hang-up is under way,
// off once the call ends or is gone from telephonyd. phone-audiod plays it
// only for the emulator's simulated modem. The status file says it.
func TestDataLockedVoiceFollowsTheCall(t *testing.T) {
	r, _ := newSOSRig(t, &gbStatus)
	s := r.d.sound.(*fakeSound)
	call := func(id, state string) {
		r.d.telCall(r.at(3*time.Second), ui.TelCall{ID: id, Number: "112", State: state})
	}
	r.d.key(r.at(2*time.Second), "enter")
	r.d.dialed(r.at(2*time.Second), "112", "c1", nil)
	call("c1", "dialing")
	call("c1", "alerting")
	if len(s.voices) != 0 {
		t.Errorf("before the answer: %v", s.voices)
	}
	call("c1", "active")
	call("c1", "active")
	if st := callStatus(t, r.d); strings.Join(s.voices, ",") != "on" || strings.Join(s.rings, ",") != "on,off" || st["voice"] != true || st["ringback"] != false {
		t.Errorf("answered: voice %v, ringback %v, status %v", s.voices, s.rings, st)
	}
	call("c1", "held")
	call("c1", "active")
	r.d.key(r.at(4*time.Second), "f4")
	if strings.Join(s.voices, ",") != "on,off,on" {
		t.Errorf("held, active again, hanging up: %v", s.voices)
	}
	call("c1", "ended")
	if st := callStatus(t, r.d); strings.Join(s.voices, ",") != "on,off,on,off" || st != nil {
		t.Errorf("ended: %v, status %v", s.voices, st)
	}

	r.d.key(r.at(5*time.Second), "enter")
	r.d.dialed(r.at(5*time.Second), "112", "c2", nil)
	call("c2", "active")
	r.d.telLost(r.at(6 * time.Second))
	r.d.telUp(r.at(6*time.Second), gbStatus)
	r.d.telCalls(r.at(6*time.Second), nil)
	if strings.Join(s.voices, ",") != "on,off,on,off,on,off" || strings.Join(s.rings, ",") != "on,off" || r.d.call != nil {
		t.Errorf("gone from telephonyd: voice %v, ringback %v", s.voices, s.rings)
	}
	if count(r.logs, "voice tone: on") != 3 || count(r.logs, "voice tone: off") != 3 {
		t.Errorf("log %q", r.logs)
	}
}

// The call volumes the Shell's settings keep (call_volumes, which main
// reads through shell.Standby) are where the volume keys start from on
// each output, an output without one from the call category's default;
// phone-audiod gets them each time it comes up, those set since too, as
// the Shell's applyVolumes hands its own over.
func TestDataLockedCallVolumesFromTheShell(t *testing.T) {
	r, _ := newSOSRig(t, &gbStatus)
	s := r.d.sound.(*fakeSound)
	r.d.vols = map[string]float64{route.Earpiece: 0.4, route.Speaker: 0.6}
	r.d.audioUp("r1")
	if strings.Join(s.volumes, ",") != "earpiece 0.4,speaker 0.6" || strings.Join(s.backs, ",") != "r1" || len(s.rings)+len(s.voices) != 0 {
		t.Errorf("phone-audiod up: volumes %v, runs %v, tones %v %v", s.volumes, s.backs, s.rings, s.voices)
	}
	r.d.audioOutputs(outputsView{Decision: route.Decision{Outputs: []route.Output{speakerOut, earpieceOut, headsetOut}, ModemCall: route.Earpiece},
		CallVolume: []string{route.Earpiece, route.Speaker, route.Wired}})
	r.d.key(r.at(2*time.Second), "enter")
	r.d.dialed(r.at(2*time.Second), "112", "c1", nil)
	r.d.key(r.at(3*time.Second), "volup")
	if got := page(r.scr.last(t)); got != "112|Calling…|Call volume 50%|[Hang up]|Speaker" {
		t.Errorf("the earpiece's: %q", got)
	}
	for _, k := range []string{"down", "enter", "voldown"} {
		r.d.key(r.at(4*time.Second), k)
	}
	if got := page(r.scr.last(t)); got != "112|Calling…|Speaker|Call volume 50% · Phone speaker|Hang up|[Speaker off]" {
		t.Errorf("the speaker's: %q", got)
	}
	r.d.key(r.at(5*time.Second), "enter")
	r.d.audioOutputs(outputsView{Decision: route.Decision{Outputs: []route.Output{speakerOut, earpieceOut, headsetOut}, ModemCall: route.Wired},
		CallVolume: []string{route.Earpiece, route.Speaker, route.Wired}})
	r.d.key(r.at(5*time.Second), "volup")
	if got := page(r.scr.last(t)); got != "112|Calling…|Call volume 90% · Wired headset|Hang up|[Speaker]" {
		t.Errorf("a headset, none kept: %q", got)
	}
	r.d.audioUp("r2")
	if got := strings.Join(s.volumes, ","); got != "earpiece 0.4,speaker 0.6,earpiece 0.5,speaker 0.5,wired 0.9,earpiece 0.5,speaker 0.5,wired 0.9" {
		t.Errorf("volumes %v", got)
	}
}

// A phone-audiod coming up (at the start, or the next after one went
// away) is asked again for the call's tone still wanted, as the Shell's
// audioBack asks: the ringback while the far end rings, the voice while
// the call is active, none before or after the call. The screen's own
// tones do not change, nor does its log say them again.
func TestDataLockedSoundsAgainWhenPhoneAudiodComesBack(t *testing.T) {
	r, _ := newSOSRig(t, &gbStatus)
	s := r.d.sound.(*fakeSound)
	call := func(state string) {
		r.d.telCall(r.at(3*time.Second), ui.TelCall{ID: "c1", Number: "112", State: state})
	}
	r.d.audioUp("r1")
	if len(s.rings)+len(s.voices) != 0 || strings.Join(s.backs, ",") != "r1" {
		t.Errorf("up before the call: tones %v %v, runs %v", s.rings, s.voices, s.backs)
	}
	r.d.key(r.at(2*time.Second), "enter")
	r.d.dialed(r.at(2*time.Second), "112", "c1", nil)
	call("alerting")
	r.d.audioLost()
	r.d.audioUp("r2")
	if strings.Join(s.rings, ",") != "on,on" || len(s.voices) != 0 || !r.d.ringback {
		t.Errorf("up while it rings: ringback %v, voice %v", s.rings, s.voices)
	}
	call("active")
	r.d.audioLost()
	r.d.audioUp("r3")
	if strings.Join(s.rings, ",") != "on,on,off" || strings.Join(s.voices, ",") != "on,on" || !r.d.voice {
		t.Errorf("up while active: ringback %v, voice %v", s.rings, s.voices)
	}
	call("ended")
	r.d.audioLost()
	r.d.audioUp("r4")
	if strings.Join(s.rings, ",") != "on,on,off" || strings.Join(s.voices, ",") != "on,on,off" || strings.Join(s.backs, ",") != "r1,r2,r3,r4" {
		t.Errorf("up after the call: ringback %v, voice %v, runs %v", s.rings, s.voices, s.backs)
	}
	if count(r.logs, "ringback tone: on") != 1 || count(r.logs, "voice tone: on") != 1 {
		t.Errorf("log %q", r.logs)
	}
}
