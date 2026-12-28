package chargercmd

import (
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// The call page's controls (43-phone-partitions.md §11.6), as the
// dialer's call screen has them, keys only: the speaker (phone-audiod's
// route), the microphone's mute (telephonyd's, which phone-audiod's
// followCalls applies to the card), the keypad's tones into the
// connected call (telephonyd's dtmf: some emergency lines answer with a
// menu), and the call volume on the volume keys (phone-audiod's, as the
// Shell's callVolumeKey sets it, from the volumes the Shell's settings
// keep). The call's tones are the Shell's cellSound's, played through
// phone-audiod: the local ringback tone while the far end rings (neither
// ModemManager nor telephonyd says whether the network sends one of its
// own, early media, so it plays at every "alerting"), and the far end's
// voice while the call is active, which phone-audiod plays only for the
// emulator's simulated modem (silence where the modem carries the
// voice). A phone-audiod that restarts gets them again, as the Shell's
// audioBack gives them.

// The call page's rows, by their node IDs.
const (
	rowHangup  = "hangup"
	rowSpeaker = "speaker"
	rowMute    = "mute"
)

// dtmfKeys are the keys whose tones go into a connected call.
const dtmfKeys = "0123456789*#"

// volumeStep is a volume key's step, the Shell's.
const volumeStep = 0.1

// The call's tones, phone-audiod's tone:<name>; toneRing, a call ringing
// in (callback.go).
const (
	toneRingback = "ringback"
	toneVoice    = "voice"
	toneRing     = "ringtone"
)

// toneCategory is the category a tone plays in: the ringtone the ring's
// (on the speaker, at the ring volume), the others the call's.
func toneCategory(name string) string {
	if name == toneRing {
		return audio.Ring
	}
	return audio.Call
}

// sounder is phone-audiod as the call page works it; a failure comes back
// as an event (dataLocked.routeFailed, the log). tone plays one of the
// call's tones or stops it; ringVolume sets the ring's; back: a
// phone-audiod of run answered, whose streams are the only ones playing.
type sounder interface {
	route(speaker bool)
	volume(output string, v float64)
	ringVolume(v float64)
	tone(name string, on bool)
	back(run string)
}

// outputsView is what of phone-audiod's outputs the call page uses: the
// outputs, the one a cellular call's sound is on (ModemCall), and those
// whose call volume audiod reaches.
type outputsView struct {
	route.Decision
	CallVolume []string `json:"call_volume"`
}

// connected: the call is up, with the ID telephonyd gave it.
func (d *dataLocked) connected() bool {
	return d.call != nil && d.call.ID != "" && (d.call.State == "active" || d.call.State == "held")
}

// callRows are the call page's choices: Hang up first and focused at the
// start, so that the power key (OK on the 6T, whose volume keys set the
// call volume here) hangs up; the speaker; the mute once the call is
// connected, as the dialer offers it.
func (d *dataLocked) callRows() []string {
	rows := []string{rowHangup, rowSpeaker}
	if d.connected() {
		rows = append(rows, rowMute)
	}
	return rows
}

func (d *dataLocked) callLabel(row string) string {
	switch {
	case row == rowSpeaker && d.speaker:
		return tr.T("Speaker off")
	case row == rowSpeaker:
		return tr.T("Speaker")
	case row == rowMute && d.call.Muted:
		return tr.T("Unmute")
	case row == rowMute:
		return tr.T("Mute")
	}
	return tr.T("Hang up")
}

// callKey: ↑ ↓ move along the rows, OK (the power key) does the one
// focused, the end key hangs up; the volume keys set the call volume, and
// the keypad's keys send their tones.
func (d *dataLocked) callKey(name string) {
	rows := d.callRows()
	d.focus = min(max(d.focus, 0), len(rows)-1)
	switch name {
	case "up":
		d.focus = max(d.focus-1, 0)
	case "down":
		d.focus = min(d.focus+1, len(rows)-1)
	case "volup", "voldown":
		d.callVolumeKey(name == "volup")
	case "f4":
		d.hangUp()
	case "enter", "power":
		switch rows[d.focus] {
		case rowSpeaker:
			d.speaker = !d.speaker
			d.log("%s: speaker %s", callWord(d.call), onOff(d.speaker))
			d.sound.route(d.speaker)
		case rowMute:
			d.log("%s %s: mute %s", callWord(d.call), d.call.ID, onOff(!d.call.Muted))
			d.phone.mute(d.call.ID, !d.call.Muted)
		default:
			d.hangUp()
		}
	default:
		d.tone(name)
	}
}

// tone sends a key's tone into the call: a digit, * or #, or a full
// keyboard's letter with one behind it (the SKU's Fn layer, which the
// Shell's call screen takes without Fn as well). Before the call is
// connected, while it is held and once it is being hung up, nothing.
func (d *dataLocked) tone(name string) {
	t := name
	if fn, ok := d.fn[strings.ToLower(name)]; ok {
		t = fn
	}
	if len(t) != 1 || !strings.Contains(dtmfKeys, t) || d.call.ID == "" || d.call.State != "active" || d.ending {
		return
	}
	d.phone.dtmf(d.call.ID, t)
}

// routeFailed: phone-audiod did not take the call's sound where the
// speaker key asked, and the page shows where it stayed.
func (d *dataLocked) routeFailed(now time.Time, speaker bool, err error) {
	d.log("%s: speaker %s: %v", callWord(d.call), onOff(speaker), err)
	if d.call != nil && d.speaker == speaker {
		d.speaker = !speaker
		d.redraw(now)
	}
}

// callVolumeKey: a volume key sets the call volume of the output the call
// is on, as the Shell's callVolumeKey does: from the one the Shell's
// settings keep for that output (read at the start), else the call
// category's default, never below one step, kept for that output until
// the screen ends (the Shell's settings are not this screen's to write). Where
// phone-audiod reaches no call volume there (the board's profile names no
// control for it; audiod not connected) the key does nothing, said in the
// log once for each output.
func (d *dataLocked) callVolumeKey(up bool) {
	o := d.callOutput()
	if d.outs == nil || !slices.Contains(d.outs.CallVolume, o.ID) {
		if !d.volLogged[o.ID] {
			if d.volLogged == nil {
				d.volLogged = map[string]bool{}
			}
			d.volLogged[o.ID] = true
			d.log("volume key in the call: no call volume on the %s", o.ID)
		}
		return
	}
	cur, ok := d.vols[o.Key]
	if !ok {
		cur = audio.DefaultVolume(audio.Call)
	}
	v := max(volumeStep, stepVolume(cur, up))
	if d.vols == nil {
		d.vols = map[string]float64{}
	}
	d.vols[o.Key] = v
	d.sound.volume(o.Key, v)
	d.note = callVolumeShown(o, v)
}

// callOutput is the output the call's sound is on: the speaker once the
// page asked for it, else phone-audiod's word, else the earpiece every
// call starts on.
func (d *dataLocked) callOutput() route.Output {
	if d.speaker {
		return route.Output{ID: route.Speaker, Kind: route.Speaker, Key: route.Speaker}
	}
	if d.outs != nil {
		for _, o := range d.outs.Outputs {
			if o.ID == d.outs.ModemCall {
				return o
			}
		}
	}
	return route.Output{ID: route.Earpiece, Kind: route.Earpiece, Key: route.Earpiece}
}

// stepVolume is a volume one step up or down, on the steps.
func stepVolume(cur float64, up bool) float64 {
	step := volumeStep
	if !up {
		step = -step
	}
	return max(0, min(1, float64(int((cur+step)*10+0.5))/10))
}

// callVolumeShown says the call volume, naming the output unless it is
// the earpiece. A cellular call's sound reaches only the earpiece, the
// speaker and the jack (route.Output.Modem).
func callVolumeShown(o route.Output, v float64) string {
	pct := int(v*100 + 0.5)
	var name string
	switch {
	case o.Kind == route.Earpiece:
		return tr.T("Call volume %d%%", pct)
	case o.Kind == route.Speaker:
		name = tr.T("Phone speaker")
	case o.Kind == route.Wired && o.Mic:
		name = tr.T("Wired headset")
	case o.Kind == route.Wired:
		name = tr.T("Wired headphones")
	default:
		name = cmp.Or(o.Name, o.ID)
	}
	return tr.T("Call volume %d%% · %s", pct, name)
}

// setRingback starts or stops the local ringback tone.
func (d *dataLocked) setRingback(on bool) {
	if on == d.ringback {
		return
	}
	d.ringback = on
	d.log("ringback tone: %s", onOff(on))
	d.sound.tone(toneRingback, on)
}

// setVoice starts or stops the far end's voice.
func (d *dataLocked) setVoice(on bool) {
	if on == d.voice {
		return
	}
	d.voice = on
	d.log("voice tone: %s", onOff(on))
	d.sound.tone(toneVoice, on)
}

func (d *dataLocked) audioOutputs(v outputsView) { d.outs = &v }

func (d *dataLocked) audioLost() { d.outs = nil }

// audioUp: a phone-audiod of run answered the subscription: at the start,
// or after the one before went away (it restarts on a failure, its socket
// kept by phone-audiod.socket) and took the call volumes it was given and
// the streams it played with it. As the Shell's applyVolumes and audioBack
// do, the screen gives it the call volumes, then the call's tone still
// wanted, or the ringtone at the ring volume.
func (d *dataLocked) audioUp(run string) {
	for _, key := range slices.Sorted(maps.Keys(d.vols)) {
		d.sound.volume(key, d.vols[key])
	}
	d.sound.back(run)
	if d.ringback {
		d.sound.tone(toneRingback, true)
	}
	if d.voice {
		d.sound.tone(toneVoice, true)
	}
	if d.ringTone {
		d.sound.ringVolume(d.ringVol)
		d.sound.tone(toneRing, true)
	}
}

// errNoAudiod: its socket is not there.
var errNoAudiod = errors.New("no audio service")

// audiod is phone-audiod as the screen reaches it: a subscription kept
// open for its outputs and its run, and its requests one after another
// (inTurn: audiod answers each on a goroutine of its own, so two sent at
// once could reach it reversed, as the Shell's controlW and volumeW keep
// them), each on a connection of its own. streams, the turn's own: the
// call's tones' streams by tone.
type audiod struct {
	sock    string
	events  chan<- func(d *dataLocked, now time.Time)
	turn    chan<- func()
	streams map[string]string
}

func newAudiod(sock string, events chan<- func(*dataLocked, time.Time)) *audiod {
	return &audiod{sock: sock, events: events, turn: inTurn(), streams: map[string]string{}}
}

// audiodSettle: how long the screen, ending, waits for its last requests
// to phone-audiod (audiod.settle): the phone's only screen, it stays dark
// meanwhile.
const audiodSettle = 2 * time.Second

// settle waits for the requests sent before it to have gone out, as the
// screen ends: phone-audiod keeps the route it was given and plays a
// call's tone until it is stopped, so the last ones (the tones stopped and
// the earpiece again as the call ends) must not go with the process. One
// that phone-audiod holds up past wait is left.
func (a *audiod) settle(wait time.Duration) bool { return settle(a.turn, wait) }

// The subscription's requests besides subscribe.
const (
	audioOutputsReq = 2
	audioStateReq   = 3
)

// follow keeps the subscription, connecting again after audiod went away
// or while it is not there yet.
func (a *audiod) follow() {
	for {
		if nc, err := net.Dial("unix", a.sock); err == nil {
			a.session(nc)
			a.events <- func(d *dataLocked, _ time.Time) { d.audioLost() }
		}
		time.Sleep(telRetry)
	}
}

func (a *audiod) session(nc net.Conn) {
	conn := wire.New(nc)
	defer conn.Close()
	if conn.Send(wire.RPC{ID: 1, Method: wire.Subscribe}) != nil {
		return
	}
	for {
		var l struct {
			ID      int             `json:"id"`
			OK      bool            `json:"ok"`
			Result  json.RawMessage `json:"result"`
			Event   string          `json:"event"`
			Outputs *outputsView    `json:"outputs"`
		}
		if conn.Recv(&l) != nil {
			return
		}
		var v outputsView
		var st struct {
			Run string `json:"run"`
		}
		switch {
		case l.ID == 1:
			// audiod tells a change only to the subscribers it has by then.
			if conn.Send(wire.RPC{ID: audioOutputsReq, Method: svc.AudioOutputs}) != nil ||
				conn.Send(wire.RPC{ID: audioStateReq, Method: svc.AudioState}) != nil {
				return
			}
		case l.ID == audioOutputsReq && l.OK && json.Unmarshal(l.Result, &v) == nil:
			a.events <- func(d *dataLocked, _ time.Time) { d.audioOutputs(v) }
		case l.ID == audioStateReq:
			// Its run, which its streams' IDs end in ("" for none).
			_ = json.Unmarshal(l.Result, &st)
			a.events <- func(d *dataLocked, _ time.Time) { d.audioUp(st.Run) }
		case l.Event == svc.AudioEventOutputs && l.Outputs != nil:
			v = *l.Outputs
			a.events <- func(d *dataLocked, _ time.Time) { d.audioOutputs(v) }
		}
	}
}

func (a *audiod) route(speaker bool) {
	r := map[bool]string{false: ui.RouteEarpiece, true: ui.RouteSpeaker}[speaker]
	a.turn <- func() {
		if err := a.rpc(svc.AudioRoute, ui.AudioRouteArgs{Route: r}, nil); err != nil {
			a.events <- func(d *dataLocked, now time.Time) { d.routeFailed(now, speaker, err) }
		}
	}
}

func (a *audiod) volume(output string, v float64) {
	a.turn <- func() {
		if err := a.rpc(svc.AudioVolume, map[string]any{"category": audio.Call, "level": v, "output": output}, nil); err != nil {
			a.said("call volume on the %s: %v", output, err)
		}
	}
}

func (a *audiod) ringVolume(v float64) {
	a.turn <- func() {
		if err := a.rpc(svc.AudioVolume, map[string]any{"category": audio.Ring, "level": v, "output": ""}, nil); err != nil {
			a.said("ring volume: %v", err)
		}
	}
}

// tone plays one of the call's tones as the Shell's sound does, and stops
// the stream it started.
func (a *audiod) tone(name string, on bool) {
	a.turn <- func() {
		id := a.streams[name]
		switch {
		case on && id == "":
			var s audio.Stream
			err := a.rpc(svc.AudioPlay, map[string]string{"app": "system", "name": name, "category": toneCategory(name), "source": "tone:" + name}, &s)
			if err != nil {
				a.said("%s tone: %v", name, err)
				return
			}
			a.streams[name] = s.ID
		case !on && id != "":
			delete(a.streams, name)
			if err := a.rpc(svc.AudioControl, map[string]string{"id": id, "op": ui.OpStop}, nil); err != nil {
				a.said("%s tone %s: %v", name, id, err)
			}
		}
	}
}

// back forgets the streams of another run than the phone-audiod that
// answered (audio.StreamID): they went with theirs, and the next refuses
// their IDs. One that run started before the subscription heard of it
// plays on.
func (a *audiod) back(run string) {
	a.turn <- func() {
		for name, id := range a.streams {
			if audio.RunOf(id) != run {
				delete(a.streams, name)
				a.said("%s tone: stream %s went with its phone-audiod", name, id)
			}
		}
	}
}

func (a *audiod) said(format string, args ...any) {
	a.events <- func(d *dataLocked, _ time.Time) { d.log(format, args...) }
}

func (a *audiod) rpc(method string, params, out any) error {
	return rpcTo(a.sock, errNoAudiod, method, params, out, svcWait)
}
