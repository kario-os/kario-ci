package ucm

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/kario-os/kario/audio/route"
)

// A muted cellular call keeps its microphone in the set-up and has
// MicMute, a gain on the microphone's way, at its floor: the codec's
// capture stream and routes stay as they are. Leaving Mic out instead
// switches the codec's muxes under the running stream, which the 6T's
// SLIMbus transmit port did not survive (report 019b §4.1).

// silentDB is how far down a gain's floor must be to count as silence
// (the WCD codecs' and the TX macro's digital gains: -84 dB). Their
// analog ADC gains' floor is 0 dB, though their dB scale says mute.
const silentDB = -6000

// Floor is the control at its Min on each channel.
func (c Control) Floor() string {
	vals := make([]string, max(c.Count, 1))
	for i := range vals {
		vals[i] = strconv.Itoa(c.Min)
	}
	return strings.Join(vals, ",")
}

// micOf is the microphone in out's call set-up: the headset's on the
// jack when it has one.
func (r *Router) micOf(out string) string {
	if out == route.Wired {
		_, mic := r.headset()
		return mic
	}
	return r.Mic
}

// gainMute: a muted call on mic keeps it and has MicMute at its floor,
// unless MicMute failed during this call; mu held.
func (r *Router) gainMute(mic string) bool {
	return mic != "" && mic == r.Mic && r.MicMute != "" && r.Mixer != nil && !r.muteOut
}

// micMute has MicMute at its floor while a muted cellular call holds a
// set-up with Mic, and gives it back its value after. One it cannot put
// there leaves Mic out of the set-up for the rest of the call; mu held.
func (r *Router) micMute() error {
	if r.MicMute == "" || r.Mixer == nil {
		return nil
	}
	if !r.inCall || r.curOut == "" || !r.muted() || !r.gainMute(r.micOf(r.curOut)) {
		if r.muteSaved == "" {
			return nil
		}
		if err := r.Mixer.Set(r.MicMute, r.muteSaved); err != nil {
			return fmt.Errorf("call mute: %s back to %s: %w", r.MicMute, r.muteSaved, err)
		}
		r.say(fmt.Sprintf("call mute off: '%s' back to %s", r.MicMute, r.muteSaved))
		r.muteSaved, r.muteSet = "", false
		return nil
	}
	if r.muteSet {
		return nil
	}
	err := r.floor()
	if err == nil {
		return nil
	}
	r.muteOut = true
	return errors.Join(fmt.Errorf("call mute: %w: %s left out instead", err, r.Mic), r.move(r.want()))
}

// floor puts MicMute at its floor, the value it had kept; mu held.
func (r *Router) floor() error {
	c, err := r.Mixer.Get(r.MicMute)
	if err != nil {
		return err
	}
	if !c.DB || c.MinDB > silentDB {
		return fmt.Errorf("'%s' does not silence the microphone (its floor is not %d dB down)", r.MicMute, -silentDB/100)
	}
	low := c.Floor()
	if c.Values != low {
		if err := r.Mixer.Set(r.MicMute, low); err != nil {
			return err
		}
	}
	if r.muteSaved == "" {
		r.muteSaved = c.Values
		r.say(fmt.Sprintf("call mute: '%s' at its floor %s (%s before)", r.MicMute, low, c.Values))
	}
	r.muteSet = true
	return nil
}

func (r *Router) say(line string) {
	if r.Log != nil {
		r.Log(line)
	}
}
