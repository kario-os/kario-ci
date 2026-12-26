package chargercmd

import (
	"cmp"
	"slices"
	"time"

	"github.com/kario-os/kario/shell"
	"github.com/kario-os/kario/ui"
)

// Calls ringing in on the data locked screen (43-phone-partitions.md
// §11.6): the emergency service calling back, or anyone, since nothing
// else on the phone answers while the screen runs. The call is shown as
// the Shell's incoming-call screen shows it, without a name (the contacts
// are in the locked data): the number as telephonyd gives it, and Answer
// and Decline. The call key or OK on Answer answers, the end key, Back or
// OK on Decline declines; the power key is OK, as everywhere on this
// screen (the 6T has no other), and the volume keys move between the two
// as on the data locked page. An answered call is the call page's
// (callctl.go); once it is over, or the caller gave up, the page the call
// rang over is shown again. A call that rings in beside one of the
// screen's (placed, ringing or answered) is declined: telephonyd's
// answer would hold the call in progress, an emergency call too, and
// the call page has one call.
//
// It rings as the Shell rings (shell/soundmode.go): in its sound mode,
// the sound switch's position as the renderer reports it, else the
// silent mode setting the Shell's settings.json has where the screen
// can read it (shell.Standby; ring where it cannot). In ring mode
// phone-audiod plays its ringtone (the Shell's, built in; Kario has no
// other) at the Shell's ring volume; in vibrate mode the motor pulses
// as the Shell's vibrateRinging does, where the board has one; in
// silent mode neither, the screen saying so.

// The ringing call's choices, by their node IDs: Answer first and
// focused, so that OK and the power key answer.
const (
	rowAnswer  = "answer"
	rowDecline = "decline"
)

var ringRows = []string{rowAnswer, rowDecline}

// ringPulse, ringPulseEvery: the motor's pulse while a call rings in
// vibrate mode, and how long after one the next may come (the Shell's
// vibrateRinging).
const (
	ringPulse      = 800 * time.Millisecond
	ringPulseEvery = 1500 * time.Millisecond
)

// ringIn: a call rings in. With no call of the screen's it is shown and
// rings, the screen lit; beside one it is declined. The progress screen
// of a move into encryption shows none, nor a screen restarting or
// powering off.
func (d *dataLocked) ringIn(now time.Time, call ui.TelCall) {
	switch {
	case d.moving != "" || d.leaving != "":
		d.log("incoming call %s: not shown on this screen", call.ID)
		return
	case d.call != nil:
		d.log("incoming call %s: declined beside call %s", call.ID, cmp.Or(d.call.ID, d.call.Number))
		d.phone.hangup(call.ID)
		return
	}
	d.log("incoming call %s", call.ID)
	d.call, d.ending, d.answering = &call, false, false
	d.rangOver, d.overFocus = d.page, d.focus
	d.page, d.focus, d.note = pageRing, 0, ""
	d.setRinging(true)
	d.pulse(now)
	d.light(now)
}

// ringKey: ↑ ↓ (the volume keys too) move between Answer and Decline, OK
// (the power key) does the one focused, the call key answers, the end key
// and Back decline.
func (d *dataLocked) ringKey(name string) {
	d.focus = min(max(d.focus, 0), len(ringRows)-1)
	switch name {
	case "up", "volup":
		d.focus = max(d.focus-1, 0)
	case "down", "voldown":
		d.focus = min(d.focus+1, len(ringRows)-1)
	case "call":
		d.answer()
	case "f4", "esc":
		d.hangUp()
	case "enter", "power":
		if ringRows[d.focus] == rowDecline {
			d.hangUp()
		} else {
			d.answer()
		}
	}
}

// answer asks telephonyd to answer the call ringing; the ring stops, and
// the call page follows once telephonyd says the call is active.
func (d *dataLocked) answer() {
	if d.call == nil || d.call.State != "incoming" || d.answering || d.ending {
		return
	}
	d.answering = true
	d.log("incoming call %s: answering", d.call.ID)
	d.setRinging(false)
	d.phone.answer(d.call.ID)
}

// answered: telephonyd did not answer the call; it rings on, and may be
// answered again.
func (d *dataLocked) answered(now time.Time, id string, err error) {
	if err == nil || d.call == nil || d.call.ID != id || !d.answering {
		return
	}
	d.log("incoming call %s: answering failed: %v", id, err)
	d.answering = false
	d.note = tr.T("Answering failed: %v", err)
	d.setRinging(d.ringWanted())
	d.redraw(now)
}

// ringWanted: the screen's call rings in, neither answered nor declined.
func (d *dataLocked) ringWanted() bool {
	return d.call != nil && d.call.Dir == "in" && d.call.State == "incoming" && !d.answering && !d.ending
}

// setRinging starts or stops the ring.
func (d *dataLocked) setRinging(on bool) {
	if on != d.ringing {
		d.ringing = on
		if on {
			d.log("ringing: on (%s)", d.soundMode())
		} else {
			d.log("ringing: off")
		}
	}
	d.ringSound()
}

// ringSound: the ringtone plays while the call rings in ring mode.
func (d *dataLocked) ringSound() {
	tone := d.ringing && d.soundMode() == ui.SoundRing
	if tone == d.ringTone {
		return
	}
	d.ringTone = tone
	if tone {
		d.sound.ringVolume(d.ringVol)
	}
	d.sound.tone(toneRing, tone)
}

// pulse: the motor's pulse, while the call rings in vibrate mode.
func (d *dataLocked) pulse(now time.Time) {
	if !d.ringing || d.soundMode() != ui.SoundVibrate || d.motor == nil || now.Sub(d.pulsed) < ringPulseEvery {
		return
	}
	d.pulsed = now
	if err := d.motor.Vibrate(ringPulse); err != nil && !d.motorFailed {
		d.motorFailed = true
		d.log("vibration motor %s: %v", d.motor.Name(), err)
	}
}

// soundMode is the Shell's sound mode as the screen knows it.
func (d *dataLocked) soundMode() string {
	switch {
	case d.switchPos != "":
		return d.switchPos
	case d.silent:
		return ui.SoundVibrate
	}
	return ui.SoundRing
}

// soundSwitched: the renderer reports where the sound switch is (when it
// starts, then at each move); a call ringing follows it.
func (d *dataLocked) soundSwitched(now time.Time, pos string) {
	switch {
	case !slices.Contains([]string{ui.SoundRing, ui.SoundVibrate, ui.SoundSilent}, pos):
		d.log("sound switch: unknown position %q", pos)
		return
	case pos == d.switchPos:
		return
	}
	d.switchPos = pos
	d.log("sound switch: %s", pos)
	d.ringSound()
	d.pulse(now)
	d.redraw(now)
}

// ringNote says why the call does not ring aloud, in the Shell's words.
func (d *dataLocked) ringNote() string {
	switch {
	case !d.ringing:
		return ""
	case d.soundMode() == ui.SoundVibrate:
		return tr.T("Silent mode · vibrate")
	case d.soundMode() == ui.SoundSilent:
		return tr.T("Silent mode · no vibration")
	}
	return ""
}

// backFromRing: the call that rang in is over; the page it rang over
// again, as it was.
func (d *dataLocked) backFromRing() {
	d.callOver()
	d.page, d.focus = d.rangOver, d.overFocus
}

// callTitle heads the call page by the call's direction.
func callTitle(c *ui.TelCall) string {
	if c.Dir == "in" {
		return tr.T("Incoming call")
	}
	return tr.T("Emergency call")
}

// ringPage is the call ringing in: its number (big), what is being done
// with it, why it does not ring aloud, any note, Answer and Decline.
func (d *dataLocked) ringPage(f *shell.Frame, text func(s, style string)) {
	text(cmp.Or(d.call.Number, tr.T("Unknown number")), ui.StyleBig)
	switch {
	case d.ending:
		text(tr.T("Ending call…"), ui.StyleAccent)
	case d.answering:
		text(tr.T("Answering…"), ui.StyleAccent)
	}
	if n := d.ringNote(); n != "" {
		text(n, ui.StyleDim)
	}
	if d.note != "" {
		text(d.note, ui.StyleAccent)
	}
	for i, row := range ringRows {
		title := tr.T("Answer")
		if row == rowDecline {
			title = tr.T("Decline")
		}
		node := shell.FrameNode{ID: row, Kind: ui.KindItem, Title: title, Sel: -1, Focused: i == min(max(d.focus, 0), len(ringRows)-1)}
		if node.Focused {
			f.Focus, f.Soft[1] = len(f.Body), title
		}
		f.Body = append(f.Body, node)
	}
	f.Soft[2] = tr.T("Decline")
}
