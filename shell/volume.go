package shell

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Volume keys, the sound mode and the vibration motor (R23).
//
// The volume keys work on every screen, the locked keypad included: while
// the phone rings either key silences the ringer (as on every phone); in a
// call whose touches do not count either key wakes touch (calltouch.go);
// in a call, cellular or VoIP, they set the call volume where audiod
// reaches one (callVolumeKey); while the screen reader or a reading aloud
// speaks they set the speech volume (speechVolumeKey); while media plays
// they set the media volume; otherwise the ringer's. In vibrate mode (the
// silent mode setting) the ringtone and notification sounds give way to
// vibration, in silent mode (a sound switch's) to nothing; alarms and the
// speech service's voice still sound (soundmode.go).

const volumeStep = 0.1

func (c *Core) volumeKey(up bool) {
	if c.ringing() {
		c.silenceRing("a volume key")
		c.showToast(tr.T("Silenced"))
		return
	}
	if c.powerMenuVolume(up) || c.volumeWakesTouch() || c.callVolumeKey(up) || c.speechVolumeKey(up) {
		return
	}
	next := func(cur float64) float64 { return stepVolume(cur, up) }
	if c.mediaPlaying() {
		// Media's volume is its output's (audioout.go).
		v := next(c.mediaVolume())
		c.setMediaVolume(v)
		c.showToast(c.mediaVolumeShown(v))
		return
	}
	// Not settings.set's: a key in hand turns the ringer down on a full
	// disk too, kept until the next restart.
	v := next(c.settings.RingVolume)
	c.settings.RingVolume = v
	c.applyVolumes()
	c.saveSettings()
	c.showToast(fmt.Sprintf(tr.T("Ring volume %d%%"), int(v*100+0.5)))
}

// stepVolume is a volume one step up or down, on the steps.
func stepVolume(cur float64, up bool) float64 {
	step := volumeStep
	if !up {
		step = -step
	}
	return max(0, min(1, float64(int((cur+step)*10+0.5))/10))
}

// sendVolume has audiod set a category's volume (media's and a call's
// on the output of that key) off the loop, after every volume sent
// before it: audiod answers each request on a goroutine of its own, so
// key repeat sent at once could leave it at an older level than the
// toast says.
func (c *Core) sendVolume(category string, v float64, output string) {
	c.volumeW.do(func() {
		_ = c.audioRPC(svc.AudioVolume, map[string]any{"category": category, "level": v, "output": output}, nil)
	})
}

// callVolShell: the lines a volume key in a call found no call volume
// with, logged once each.
type callVolShell struct {
	logged map[string]bool
}

// callVolumeKey: in a call a volume key sets the call volume of the
// output the call is on (Android's STREAM_VOICE_CALL), kept for that
// output and never below one step: a call is never muted by it. A
// cellular call comes first; a VoIP call's volume is audiod's mixer's,
// on the output it plays the call to. Where audiod reaches no
// call volume on that output (the board's profile names no control for
// it, 20-audio.md §10; a VoIP call whose sound has not reached the
// mixer yet) the key sets the ring volume as before, which is logged
// once for each output.
func (c *Core) callVolumeKey(up bool) bool {
	var o route.Output
	why := "the board's profile names no PlaybackVolume for it"
	switch {
	case c.liveCell() != nil:
		o = c.callOutput(c.outputs.ModemCall)
	case c.liveVoIP() != nil:
		o, why = c.callOutput(c.outputs.Call), "the call's sound is not in audiod's mixer yet"
	default:
		return false
	}
	if !slices.Contains(c.outputs.CallVolume, o.ID) {
		line := fmt.Sprintf("volume key in a call: no call volume on the %s (%s): the ring volume instead", o.ID, why)
		if l := &c.callVol.logged; !(*l)[line] {
			if *l == nil {
				*l = map[string]bool{}
			}
			(*l)[line] = true
			c.log.Print(line)
		}
		return false
	}
	v := max(volumeStep, stepVolume(c.callVolume(o), up))
	c.setCallVolume(o, v)
	c.showToast(c.callVolumeShown(o, v))
	return true
}

// speechKeyGrace: how long after the voice last played the volume keys
// still set its volume, across the pause between two of the reader's
// lines.
const speechKeyGrace = time.Second

// speechVolumeKey: while the speech service's voice plays (the screen
// reader, a reading aloud) and for speechKeyGrace after, a volume key sets
// its volume (Android's accessibility volume while TalkBack speaks), never
// below ui.MinSpeechVolume: the reader is never turned down to nothing.
func (c *Core) speechVolumeKey(up bool) bool {
	if !c.speaking() {
		return false
	}
	v := max(ui.MinSpeechVolume, stepVolume(c.settings.SpeechVolume, up))
	c.settings.SpeechVolume = v
	c.sendVolume(audio.Speech, v, "")
	c.saveSettings()
	c.showToast(fmt.Sprintf(tr.T("Speech volume %d%%"), int(v*100+0.5)))
	return true
}

func (c *Core) speaking() bool {
	for _, s := range c.streams {
		if s.Category == audio.Speech && s.State == ui.PlayPlaying {
			return true
		}
	}
	return time.Since(c.a11y.spoke) < speechKeyGrace
}

func isRing(key string) bool {
	return strings.HasPrefix(key, "ring:") || strings.HasPrefix(key, "voip-ring:")
}

// ringing: a ringtone is sounding (or would be, in silent mode).
func (c *Core) ringing() bool {
	for k := range c.sysWant {
		if isRing(k) && !c.silenced[k] {
			return true
		}
	}
	return false
}

// silenceRing stops the ringtone and the vibration of the calls ringing now;
// the calls themselves keep ringing on screen.
func (c *Core) silenceRing(by string) {
	if c.silenced == nil {
		c.silenced = map[string]bool{}
	}
	for k := range c.sysWant {
		if isRing(k) {
			c.silenced[k] = true
			if id := c.sysStream[k]; id != "" {
				delete(c.sysStream, k)
				c.controlAudio(id, ui.OpStop, nil)
			}
		}
	}
	c.log.Printf("ringer silenced by %s", by)
}

// mediaPlaying: media plays, as last asked of it until audiod has
// answered (askMedia), so a volume key just after a pause sets the ring
// volume.
func (c *Core) mediaPlaying() bool {
	for _, s := range c.streams {
		if a, ok := c.mediaAsked[s.ID]; ok {
			s.State = a.state
		}
		if s.Category == audio.Media && s.State == ui.PlayPlaying {
			return true
		}
	}
	return false
}

// nowPlaying is the media stream the idle screen and the system menu show:
// playing, or paused by the user (as last asked of it, until audiod has
// answered: askMedia).
func (c *Core) nowPlaying() *audio.Stream {
	var best *audio.Stream
	for _, s := range c.streams {
		if s.Category != audio.Media || s.App == "system" || (s.State != ui.PlayPlaying && s.State != ui.PlayPaused) {
			continue
		}
		if a, ok := c.mediaAsked[s.ID]; ok {
			s.State = a.state
		}
		if best == nil || s.State == ui.PlayPlaying {
			s := s
			best = &s
		}
	}
	return best
}

// mediaAsk is the state a pause or resume (toggleMedia's, an app's
// audio.control) last asked of a stream; n tells its answer from an
// earlier request's.
type mediaAsk struct {
	state string
	n     int
}

// askMedia keeps the state a pause or resume asks of a stream until
// audiod has answered it; answered, run on the loop with that answer,
// forgets it unless a later request asked again. The requests go on one
// queue (controlAudio), so their answers come in the order asked.
func (c *Core) askMedia(id, op string) (answered func()) {
	state, ok := map[string]string{ui.OpPause: ui.PlayPaused, ui.OpResume: ui.PlayPlaying}[op]
	if !ok {
		return func() {}
	}
	if c.mediaAsked == nil {
		c.mediaAsked = map[string]mediaAsk{}
	}
	n := c.mediaAsked[id].n + 1
	c.mediaAsked[id] = mediaAsk{state: state, n: n}
	return func() {
		if c.mediaAsked[id].n == n {
			delete(c.mediaAsked, id)
		}
	}
}

// toggleMedia pauses or resumes the media playing (the system menu's
// entry, the headset's play / pause). audiod's word on the stream comes
// only once it has done the request before, so a quick second press
// toggles what that one (a press, the app's own) asked for.
func (c *Core) toggleMedia() {
	s := c.nowPlaying()
	if s == nil {
		return
	}
	op := ui.OpPause
	if s.State == ui.PlayPaused {
		op = ui.OpResume
	}
	id, answered := s.ID, c.askMedia(s.ID, op)
	c.controlAudio(id, op, func(err error) {
		if err != nil {
			c.log.Printf("media %s %s: %v", op, id, err)
		}
		answered()
	})
}

// mediaKey: play / pause works on the stream itself; next and previous are
// the playing app's to do, so it gets a "media" event (the media session).
// During a call the headset button belongs to the call.
func (c *Core) mediaKey(op string) {
	s := c.nowPlaying()
	if s == nil || len(c.calls) > 0 {
		return
	}
	if op == "playpause" {
		c.toggleMedia()
		return
	}
	if a := c.appByID(s.App); a != nil && a.running {
		a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventMedia, Value: op})
	}
}

// silentSound reports whether a sound of category is held back: in vibrate
// mode it gives way to vibration, in silent mode to nothing (soundmode.go).
func (c *Core) silentSound(category string) bool {
	return c.soundMode() != ui.SoundRing && (category == audio.Ring || category == audio.Notify)
}

// vibrateMS drives the vibration motor (hal/vibrator). Without one (the
// emulator, a developer's machine) the request is only counted.
func (c *Core) vibrateMS(ms int) {
	c.log.Printf("vibrate %d ms", ms)
	c.buzz(ms)
}

// buzz is vibrateMS without the log line (a key press's feedback).
func (c *Core) buzz(ms int) {
	c.vibrations++
	s := &c.screen
	if s.motor == nil {
		return
	}
	if err := s.motor.Vibrate(time.Duration(ms) * time.Millisecond); err != nil && !s.motorFailed {
		s.motorFailed = true
		c.log.Printf("vibration motor %s: %v", s.motor.Name(), err)
	}
}

// alarmRinging: an alarm is sounding.
func (c *Core) alarmRinging() bool {
	for k := range c.sysWant {
		if strings.HasPrefix(k, "alarm:") {
			return true
		}
	}
	return false
}

// vibrateRinging pulses while a call rings in vibrate mode, and while an
// alarm rings (in every mode).
func (c *Core) vibrateRinging() {
	if !(c.soundMode() == ui.SoundVibrate && c.ringing()) && !c.alarmRinging() || time.Since(c.lastPulse) < 1500*time.Millisecond {
		return
	}
	c.lastPulse = time.Now()
	c.vibrateMS(800)
}

// Vibrations counts vibration requests (selftest).
func (c *Core) Vibrations() int { return c.vibrations }
