// Package ucm keeps a phone's sound card in the set-up its ALSA UCM
// profile describes for what sounds now: media, or a call on the
// earpiece or the speaker. phone-audiod uses it on phones whose card is
// routed by a UCM profile (the OnePlus 6T, 39-oneplus-6t.md); elsewhere
// the card needs no set-up and audiod has no Router.
package ucm

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/ui"
)

// Setup is a use case verb, the devices enabled in it and the PCM that
// plays to them ("" for the sink's own).
type Setup struct {
	Verb    string   `json:"verb"`
	Devices []string `json:"devices"`
	PCM     string   `json:"pcm,omitempty"`
}

func (s Setup) same(o Setup) bool {
	return s.Verb == o.Verb && s.PCM == o.PCM && slices.Equal(s.Devices, o.Devices)
}

// Tool runs alsaucm on the card with the commands given ("set", "_verb",
// "HiFi", ...), all in one process.
type Tool interface {
	Run(cmds []string) error
}

// Alsaucm is alsa-utils' alsaucm.
type Alsaucm struct {
	Card string // hw:0
	Path string // "alsaucm", looked up in PATH, when empty
}

func (a Alsaucm) Run(cmds []string) error {
	_, err := tool(cmp.Or(a.Path, "alsaucm"), 10*time.Second, append([]string{"-c", a.Card}, cmds...))
	return err
}

// Moves are the commands that take the card from one set-up to another.
// alsaucm keeps nothing between runs and UCM reads nothing back from the
// card, so a run first sets up from again (its controls to the values
// they already have) to tell UCM what to tear down. New devices are
// enabled before old ones are disabled: a device the profile lacks then
// leaves the old one sounding.
func Moves(from, to Setup) []string {
	var c []string
	if from.Verb != "" {
		c = append(c, "set", "_verb", from.Verb)
		for _, d := range from.Devices {
			c = append(c, "set", "_enadev", d)
		}
	}
	if from.Verb != to.Verb {
		c = append(c, "set", "_verb", to.Verb)
		for _, d := range to.Devices {
			c = append(c, "set", "_enadev", d)
		}
		return c
	}
	for _, d := range to.Devices {
		if !slices.Contains(from.Devices, d) {
			c = append(c, "set", "_enadev", d)
		}
	}
	for _, d := range from.Devices {
		if !slices.Contains(to.Devices, d) {
			c = append(c, "set", "_disdev", d)
		}
	}
	return c
}

// Router keeps the card in the set-up for what sounds. Without a call
// that is Media. While telephonyd has a call being set up, connected or
// held it is Earpiece, or Speaker once the call screen asks for it, and
// without the Mic device while the call is muted. When the last call
// ends the card goes back to Media, and the next call starts on the
// earpiece.
//
// The set-up and the speaker choice outlive audiod in State, a file in
// the run directory (gone at boot): a restarted Router takes the card as
// it is and changes it only once telephonyd has said what calls there
// are.
//
// With a headset in the 3.5 mm jack (SetJack) media can play on
// Headphones, ringtones on Media's and Headphones' devices together
// (when both are in the same verb), and calls on Headset, with
// HeadsetMic in place of Mic when the headset has a microphone.
//
// With a Mixer, a call's volume (SetCallVolume) goes on the volume
// control the profile names for its set-up (volume.go).
type Router struct {
	Tool     Tool
	Media    Setup
	Earpiece Setup  // Verb "": calls do not change the set-up
	Speaker  Setup  // Verb "": calls stay on the earpiece
	Mic      string // the device left out while the call is muted
	State    string
	// Headphones: media on the jack; Verb "": the profile has no jack.
	Headphones Setup
	// Headset: a call on the jack, with Mic; Verb "": calls stay off it.
	Headset    Setup
	HeadsetMic string
	// Mixer sets the call volume; nil: calls keep the profile's.
	Mixer Mixer

	mu      sync.Mutex
	cur     Setup  // Verb "": not set up since boot
	curOut  string // the output whose call set-up cur is (route's IDs), "" none
	calls   map[string]ui.TelCall
	known   bool
	inCall  bool
	speaker bool
	jack    Jack
	pcm     atomic.Value
	// The call volume: each call set-up's control and each output's
	// level, by output; saved, what a control the call set held before;
	// written, the control and level last set ("" after alsaucm ran).
	callCtl map[string]string
	callVol map[string]float64
	saved   map[string]string
	written string
}

// Jack is what the policy wants of the jack (audio/route): where media
// plays and whether a call goes to the headset, with its microphone.
type Jack struct {
	// Media: JackOff (the speaker), JackMedia (the headphones) or
	// JackRing (the speaker and the headphones, a ringtone sounding).
	Media   string
	Call    bool
	CallMic bool
}

const (
	JackOff   = ""
	JackMedia = "media"
	JackRing  = "ring"
)

type state struct {
	Setup   Setup  `json:"setup"`
	Out     string `json:"out,omitempty"`
	InCall  bool   `json:"in_call"`
	Speaker bool   `json:"speaker"`
	// Saved: what the controls the call volume set held before.
	Saved map[string]string `json:"saved,omitempty"`
}

// Start takes the card over: as the last run left it, or, the first
// time since boot, through the profile's boot sequence (its volumes;
// nothing else on the image runs it) and the call verb into Media.
func (r *Router) Start() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.known = r.Earpiece.Verb == ""
	r.callControls()
	if raw, err := os.ReadFile(r.State); err == nil {
		var st state
		if json.Unmarshal(raw, &st) == nil && st.Setup.Verb != "" {
			r.cur, r.curOut, r.inCall, r.speaker, r.saved = st.Setup, st.Out, st.InCall, st.Speaker, st.Saved
			r.pcm.Store(st.Setup.PCM)
			return r.apply()
		}
	}
	var errs []error
	if err := r.Tool.Run([]string{"set", "_boot", ""}); err != nil {
		errs = append(errs, fmt.Errorf("boot sequence: %w", err))
	}
	// What the call verb sets and no sequence of the profile undoes (the
	// 6T's earpiece SLIMbus channel) has to be there before the first
	// call: q6voiced opens the call's voice PCM on ModemManager's word,
	// before telephonyd's reaches this router, and the PCM fails to start
	// without it.
	if r.Earpiece.Verb != "" {
		r.cur = Setup{Verb: r.Earpiece.Verb}
		if err := r.move(r.Media, ""); err != nil {
			r.cur = Setup{}
			errs = append(errs, fmt.Errorf("call verb: %w", err))
		}
	}
	errs = append(errs, r.move(r.Media, ""))
	r.save()
	return errors.Join(errs...)
}

// SetCalls is telephonyd's list of calls, on each connection to it.
func (r *Router) SetCalls(calls []ui.TelCall) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = map[string]ui.TelCall{}
	for _, c := range calls {
		if c.State != "ended" {
			r.calls[c.ID] = c
		}
	}
	r.known = true
	return r.apply()
}

// Call is a change of one call.
func (r *Router) Call(c ui.TelCall) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.calls == nil {
		r.calls = map[string]ui.TelCall{}
	}
	if c.State == "ended" {
		delete(r.calls, c.ID)
	} else {
		r.calls[c.ID] = c
	}
	return r.apply()
}

// SetRoute is audio.route: ui.RouteEarpiece or ui.RouteSpeaker.
func (r *Router) SetRoute(route string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.speaker = route == ui.RouteSpeaker
	return r.apply()
}

// SetJack is the policy's wish for the jack; the same again runs nothing.
func (r *Router) SetJack(j Jack) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j == r.jack {
		return nil
	}
	r.jack = j
	return r.apply()
}

// PCM is what the mixer plays to in the card's set-up ("" the sink's
// own); safe to call from the output loop.
func (r *Router) PCM() string {
	s, _ := r.pcm.Load().(string)
	return s
}

// InCall: a call holds the card's call set-up.
func (r *Router) InCall() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inCall && r.Earpiece.Verb != ""
}

// Setup is the set-up the card is in.
func (r *Router) Setup() Setup {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cur
}

// talking: a call in these states carries sound (q6voiced opens the
// voice path for them); a held call keeps the call set-up without.
func talking(state string) bool {
	return state == "dialing" || state == "alerting" || state == "active"
}

// muted: every call that carries sound is muted.
func (r *Router) muted() bool {
	some := false
	for _, c := range r.calls {
		if talking(c.State) {
			if !c.Muted {
				return false
			}
			some = true
		}
	}
	return some
}

// want is the set-up for what sounds, and the output whose call set-up
// it is ("" for media's).
func (r *Router) want() (Setup, string) {
	if !r.inCall || r.Earpiece.Verb == "" {
		switch {
		case r.Headphones.Verb == "":
		case r.jack.Media == JackMedia:
			return r.Headphones, ""
		case r.jack.Media == JackRing && r.Headphones.Verb == r.Media.Verb:
			s := r.Media
			s.Devices = slices.Clone(s.Devices)
			for _, d := range r.Headphones.Devices {
				if !slices.Contains(s.Devices, d) {
					s.Devices = append(s.Devices, d)
				}
			}
			return s, ""
		}
		return r.Media, ""
	}
	s, mic, out := r.Earpiece, r.Mic, route.Earpiece
	switch {
	case r.speaker && r.Speaker.Verb != "":
		s, out = r.Speaker, route.Speaker
	case r.jack.Call && r.Headset.Verb != "":
		s, out = r.Headset, route.Wired
		if r.jack.CallMic && r.HeadsetMic != "" && r.Mic != "" {
			s.Devices = slices.Clone(s.Devices)
			for i, d := range s.Devices {
				if d == r.Mic {
					s.Devices[i] = r.HeadsetMic
				}
			}
			mic = r.HeadsetMic
		}
	}
	if mic != "" && r.muted() {
		s.Devices = slices.DeleteFunc(slices.Clone(s.Devices), func(d string) bool { return d == mic })
	}
	return s, out
}

// apply moves the card to the set-up for the calls as they are, and the
// call volume with it; mu held.
func (r *Router) apply() error {
	defer r.save()
	if !r.known {
		return nil
	}
	in := false
	for _, c := range r.calls {
		in = in || talking(c.State) || c.State == "held"
	}
	if r.inCall && !in {
		r.speaker = false
	}
	r.inCall = in
	err := r.move(r.want())
	if err != nil && r.inCall && r.speaker {
		r.speaker = false
		err = errors.Join(err, r.move(r.want()))
	}
	return errors.Join(err, r.callVolume())
}

func (r *Router) move(to Setup, out string) error {
	if to.same(r.cur) {
		r.curOut = out
		return nil
	}
	if err := r.Tool.Run(Moves(r.cur, to)); err != nil {
		return err
	}
	r.cur, r.curOut, r.written = to, out, ""
	r.pcm.Store(to.PCM)
	return nil
}

func (r *Router) save() {
	if r.State == "" {
		return
	}
	raw, _ := json.Marshal(state{Setup: r.cur, Out: r.curOut, InCall: r.inCall, Speaker: r.speaker, Saved: r.saved})
	tmp := r.State + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, r.State)
	}
}
