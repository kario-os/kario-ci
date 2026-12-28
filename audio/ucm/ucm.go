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
	"maps"
	"os"
	"slices"
	"strings"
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

// String is the set-up as the log shows it: Voice Call [Earpiece Mic].
func (s Setup) String() string {
	return s.Verb + " [" + strings.Join(s.Devices, " ") + "]"
}

// Tool runs alsaucm on the card with the commands given ("set", "_verb",
// "HiFi", ...), all in one process.
type Tool interface {
	Run(cmds []string) error
}

// Recorder keeps a capture PCM recording, what it records dropped; ""
// stops it. The same PCM again changes nothing.
type Recorder interface {
	Hold(pcm string)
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
// held it is Earpiece, or Speaker once the call screen asks for it.
// While the call is muted MicMute is at its floor (mute.go), or, without
// one, the Mic device is left out. When the last call ends the card goes
// back to Media, and the next call starts on the earpiece.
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
// A VoIP call (SetVoIP: an app's call, its sound in audiod's mixer)
// takes the call set-up of the output it is on while no cellular call
// holds the card, as Android's communication use case does: Earpiece,
// Speaker or Headset, the microphone in it and never left out (the app
// mutes its own call). On an output without one (USB, Bluetooth) the
// card stays in Media's.
//
// With a Mixer, a call's volume (SetCallVolume) goes on the volume
// control the profile names for its set-up (volume.go); a cellular
// call's only.
//
// While a cellular call holds a call set-up, Rec records from the
// capture PCM the profile names for the microphone in it (CapturePCM),
// muted or not, from after the move into the set-up to before the move
// out. The modem's voice goes from the codec to the DSP past any PCM
// audiod plays or records, but a codec on SLIMbus (the 6T's WCD934x)
// connects its channels only for a stream that runs: q6voiced only
// prepares the call's voice PCM, the mixer playing to the set-up's PCM
// all through the call runs the earpiece's, and nothing ran the
// microphone's. Log gets a line at the start and at the end of each
// cellular call: the set-up, the PCM held and CallControls' values (at
// the end, read before the move out).
type Router struct {
	// Tool: nil for no card to set up, every Setup empty, where calls go
	// through the HAL alone (the emulator's board).
	Tool     Tool
	Media    Setup
	Earpiece Setup  // Verb "": calls do not change the set-up
	Speaker  Setup  // Verb "": calls stay on the earpiece
	Mic      string // the call's microphone
	// MicMute: a control on Mic's way whose floor silences it (the codec's
	// digital capture gain), at its floor while the call is muted; ""
	// leaves Mic out of the set-up instead.
	MicMute string
	State   string
	// Headphones: media on the jack; Verb "": the profile has no jack.
	Headphones Setup
	// Headset: a call on the jack, with Mic; Verb "": calls stay off it.
	Headset    Setup
	HeadsetMic string
	// Mixer sets the call volume; nil: calls keep the profile's.
	Mixer Mixer
	// Rec holds the call's microphone; nil: nothing does.
	Rec Recorder
	// CallControls are the card's controls Log shows (with a Mixer).
	CallControls []string
	Log          func(string)
	// HAL takes cellular calls (hal.go); nil: the profile's call verb.
	HAL CallHAL

	mu      sync.Mutex
	cur     Setup  // Verb "": not set up since boot
	curOut  string // the output whose call set-up cur is (route's IDs), "" none
	calls   map[string]ui.TelCall
	known   bool
	inCall  bool
	speaker bool
	voip    string // the VoIP call's output (SetVoIP), "" none
	jack    Jack
	pcm     atomic.Value
	// The call volume: each call set-up's control and each output's
	// level, by output; saved, what a control the call set held before;
	// written, the control and level last set ("" after alsaucm ran).
	callCtl map[string]string
	callVol map[string]float64
	saved   map[string]string
	written string
	// micPCM: each call microphone's capture PCM, by device; held, the
	// one Rec records from; told, the call's start is in the log.
	micPCM map[string]string
	held   string
	told   bool
	// halSent: what the HAL has of the call, nil before or after a failure.
	halSent *HALCall
	// muteSaved: what MicMute held before the mute put it at its floor, ""
	// while it is not; muteSet: at its floor since alsaucm last ran;
	// muteOut: MicMute failed in this call, which leaves Mic out instead.
	muteSaved string
	muteSet   bool
	muteOut   bool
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
	// MuteSaved: what MicMute held before the call's mute.
	MuteSaved string `json:"mute_saved,omitempty"`
}

// Start takes the card over: as the last run left it, or, the first
// time since boot, through the profile's boot sequence (its volumes;
// nothing else on the image runs it) and the call verb into Media.
func (r *Router) Start() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.known = r.Earpiece.Verb == "" && r.HAL == nil
	r.callControls()
	r.micPCMs()
	if raw, err := os.ReadFile(r.State); err == nil {
		var st state
		if json.Unmarshal(raw, &st) == nil && st.Setup.Verb != "" {
			r.cur, r.curOut, r.inCall, r.speaker, r.saved, r.muteSaved = st.Setup, st.Out, st.InCall, st.Speaker, st.Saved, st.MuteSaved
			r.pcm.Store(st.Setup.PCM)
			return r.apply()
		}
	}
	if r.Tool == nil {
		return nil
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

// SetVoIP is the output a VoIP call plays on (route's IDs), "" while
// none sounds; the same again runs nothing.
func (r *Router) SetVoIP(out string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if out == r.voip {
		return nil
	}
	r.voip = out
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

// InCall: a call holds the card's call set-up, or the HAL's.
func (r *Router) InCall() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inCall && (r.Earpiece.Verb != "" || r.HAL != nil)
}

// Setup is the set-up the card is in.
func (r *Router) Setup() Setup {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cur
}

// CallMics are the PCMs Rec records from in a cellular call, by the
// microphone's device.
func (r *Router) CallMics() map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.micPCM)
}

// micPCMs asks the profile for the capture PCM of each call microphone,
// as another process opens it (PlugPCM); mu held.
func (r *Router) micPCMs() {
	r.micPCM = map[string]string{}
	g, ok := r.Tool.(Values)
	if !ok || r.Earpiece.Verb == "" {
		return
	}
	for _, d := range []string{r.Mic, r.HeadsetMic} {
		if d == "" {
			continue
		}
		if v, err := g.Get("CapturePCM/" + d + "/" + r.Earpiece.Verb); err == nil && v != "" {
			r.micPCM[d] = PlugPCM(v)
		}
	}
}

// PlugPCM is the PCM arecord or aplay opens for a PlaybackPCM or
// CapturePCM value of the profile. alsa-lib names it "_ucm0001.hw:O6T,1"
// when the profile has an alsa-lib configuration of its own (the
// "_ucm%04X." prefix, the number of alsa-lib's UCM manager), a name only
// the process holding that manager open can open: the prefix goes. A hw
// PCM goes through the plug layer, as a hw PCM takes its own rates only.
func PlugPCM(v string) string {
	if rest, ok := strings.CutPrefix(v, "_ucm"); ok {
		if n, pcm, ok := strings.Cut(rest, "."); ok && n != "" && strings.Trim(n, "0123456789ABCDEFabcdef") == "" {
			v = pcm
		}
	}
	if strings.HasPrefix(v, "hw:") {
		return "plug" + v
	}
	return v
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
		if s, out := r.voipSetup(); out != "" {
			return s, out
		}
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
		s, mic = r.headset()
		out = route.Wired
	}
	if mic != "" && r.muted() && !r.gainMute(mic) {
		s.Devices = slices.DeleteFunc(slices.Clone(s.Devices), func(d string) bool { return d == mic })
	}
	return s, out
}

// headset is the call set-up on the jack and the microphone in it: the
// headset's in place of Mic when it has one.
func (r *Router) headset() (Setup, string) {
	s, mic := r.Headset, r.Mic
	if r.jack.CallMic && r.HeadsetMic != "" && r.Mic != "" {
		s.Devices = slices.Clone(s.Devices)
		for i, d := range s.Devices {
			if d == r.Mic {
				s.Devices[i] = r.HeadsetMic
			}
		}
		mic = r.HeadsetMic
	}
	return s, mic
}

// voipSetup is the call set-up of the output a VoIP call is on; out ""
// when there is no VoIP call or no call set-up for its output.
func (r *Router) voipSetup() (s Setup, out string) {
	switch {
	case r.Earpiece.Verb == "":
	case r.voip == route.Earpiece:
		return r.Earpiece, route.Earpiece
	case r.voip == route.Speaker && r.Speaker.Verb != "":
		return r.Speaker, route.Speaker
	case r.voip == route.Wired && r.Headset.Verb != "":
		s, _ = r.headset()
		return s, route.Wired
	}
	return Setup{}, ""
}

// apply moves the card to the set-up for the calls as they are, the
// call's microphone and volume with it; mu held.
func (r *Router) apply() error {
	defer r.save()
	if !r.known {
		return nil
	}
	in := false
	for _, c := range r.calls {
		in = in || talking(c.State) || c.State == "held"
	}
	ended, from, uplink := r.inCall && !in, r.cur, ""
	if ended {
		r.speaker = false
		uplink = r.uplink()
	}
	r.inCall = in
	r.muteOut = r.muteOut && in
	s, out := r.want()
	if r.capture(out) != r.held {
		r.hold("")
	}
	err := r.move(s, out)
	if err != nil && r.inCall && r.speaker {
		r.speaker = false
		err = errors.Join(err, r.move(r.want()))
	}
	r.hold(r.capture(r.curOut))
	r.logCall(ended, from, uplink)
	return errors.Join(err, r.micMute(), r.callVolume(), r.halCall())
}

// capture is the capture PCM of the microphone in out's call set-up
// while a cellular call holds the card, "" otherwise.
func (r *Router) capture(out string) string {
	if !r.inCall || out == "" || r.Earpiece.Verb == "" {
		return ""
	}
	return r.micPCM[r.micOf(out)]
}

// hold has Rec record from pcm; mu held.
func (r *Router) hold(pcm string) {
	if pcm == r.held {
		return
	}
	r.held = pcm
	if r.Rec != nil {
		r.Rec.Hold(pcm)
	}
}

// logCall gives Log a cellular call's start, or its end (ended, from the
// set-up from with the uplink values read in it); mu held.
func (r *Router) logCall(ended bool, from Setup, uplink string) {
	if r.Log == nil || r.Earpiece.Verb == "" {
		return
	}
	line := ""
	switch {
	case r.inCall && !r.told:
		mic := "no microphone held"
		if r.held != "" {
			mic = "microphone " + r.held
		}
		line = fmt.Sprintf("call start: %s, %s", r.cur, mic)
		uplink = r.uplink()
	case ended:
		line = fmt.Sprintf("call end: %s, then %s", from, r.cur)
	default:
		return
	}
	r.told = r.inCall
	if uplink != "" {
		line += "; " + uplink
	}
	r.Log(line)
}

// uplink is CallControls' values ("?" for one amixer cannot read).
func (r *Router) uplink() string {
	if r.Mixer == nil || r.Log == nil || r.Earpiece.Verb == "" {
		return ""
	}
	vals := make([]string, len(r.CallControls))
	for i, c := range r.CallControls {
		v, err := r.Mixer.Value(c)
		if err != nil {
			v = "?"
		}
		vals[i] = "'" + c + "'=" + v
	}
	return strings.Join(vals, ", ")
}

func (r *Router) move(to Setup, out string) error {
	if to.same(r.cur) {
		r.curOut = out
		return nil
	}
	if err := r.Tool.Run(Moves(r.cur, to)); err != nil {
		return err
	}
	r.cur, r.curOut, r.written, r.muteSet = to, out, "", false
	r.pcm.Store(to.PCM)
	return nil
}

func (r *Router) save() {
	if r.State == "" {
		return
	}
	raw, _ := json.Marshal(state{Setup: r.cur, Out: r.curOut, InCall: r.inCall, Speaker: r.speaker, Saved: r.saved, MuteSaved: r.muteSaved})
	tmp := r.State + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, r.State)
	}
}
