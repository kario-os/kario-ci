package ucm

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/subproc"
)

// A call's volume (Android's STREAM_VOICE_CALL). The modem's voice goes
// from the DSP to the codec past the mixer, so it is set on the control
// the profile names for the call set-up's playback device (its
// PlaybackVolume value), one level for each output, and only while a
// call holds that set-up: the control gets back the value it had when
// the call leaves it. A profile that names none leaves calls at its own
// volume.

// callRangeDB is the call volume's span: 0 dB at full, 2.4 dB less a
// step of 10% down, so that the lowest step is quiet but never silent
// (Android's voice call curves span 24 dB as well).
const callRangeDB = 24

// Values reads the profile's values: alsaucm's get, with an id like
// "PlaybackVolume/Earpiece/Voice Call" (a device's in a verb, the verb's
// own if the device has none), for which no verb need be set.
type Values interface {
	Get(id string) (string, error)
}

// Get: alsaucm prints " <id>=<value>".
func (a Alsaucm) Get(id string) (string, error) {
	args := []string{"-c", a.Card, "get", id}
	out, err := tool(cmp.Or(a.Path, "alsaucm"), 10*time.Second, args)
	if err != nil {
		return "", err
	}
	for _, l := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), id+"="); ok {
			return v, nil
		}
	}
	return "", fmt.Errorf("alsaucm %q: no value in %q", args, strings.TrimSpace(out))
}

func tool(name string, timeout time.Duration, args []string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	// It ends with audiod: a restarted audiod sets the card up again.
	out, err := subproc.CombinedOutput(subproc.CommandContext(ctx, name, args...))
	if err != nil {
		return "", fmt.Errorf("%s %q: %v: %s", name, args, err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// Mixer reads and sets the card's controls; ctl is a control's id as
// the profile gives it: name='RX0 Digital Volume', or the bare name.
type Mixer interface {
	Get(ctl string) (Control, error)
	// Set gives the control values as Control's Values are written.
	Set(ctl, values string) error
	// Value is any control's value as the log shows it (parseValue).
	Value(ctl string) (string, error)
}

// Control is an integer control, as amixer's cget shows it.
type Control struct {
	Min, Max int
	Count    int
	// Values is its value on each channel: "-6" or "-6,-6".
	Values string
	// DB: it has a dB scale, MinDB at Min and MaxDB at Max (hundredths
	// of a dB). Mute: its Min is silence.
	DB           bool
	MinDB, MaxDB int
	Mute         bool
}

// Level is what the control is set to for the call volume v (0 to 1):
// with a dB scale, the step at or below (v-1) x callRangeDB dB; without,
// v's share of its range. Never its Min, which may be silence.
func (c Control) Level(v float64) string {
	v = max(0, min(1, v))
	raw := c.Min + int(math.Round(v*float64(c.Max-c.Min)))
	if c.DB && c.MaxDB > c.MinDB {
		want := (v - 1) * callRangeDB * 100
		raw = c.Min + int(math.Floor((want-float64(c.MinDB))*float64(c.Max-c.Min)/float64(c.MaxDB-c.MinDB)+1e-9))
	}
	raw = max(c.Min+1, min(c.Max, raw))
	vals := make([]string, max(c.Count, 1))
	for i := range vals {
		vals[i] = strconv.Itoa(raw)
	}
	return strings.Join(vals, ",")
}

// parseControl reads amixer's cget:
//
//	numid=37,iface=MIXER,name='RX0 Digital Volume'
//	  ; type=INTEGER,access=rw---R--,values=1,min=-84,max=40,step=0
//	  : values=-6
//	  | dBscale-min=-84.00dB,step=1.00dB,mute=1
func parseControl(out string) (Control, error) {
	var c Control
	typ := ""
	fields := func(s string) map[string]string {
		f := map[string]string{}
		for _, kv := range strings.Split(s, ",") {
			k, v, _ := strings.Cut(kv, "=")
			f[k] = v
		}
		return f
	}
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "; "):
			f := fields(l[2:])
			typ = f["type"]
			c.Count, _ = strconv.Atoi(f["values"])
			c.Min, _ = strconv.Atoi(f["min"])
			c.Max, _ = strconv.Atoi(f["max"])
		case strings.HasPrefix(l, ": values="):
			c.Values = strings.TrimPrefix(l, ": values=")
		case strings.HasPrefix(l, "| dB"):
			kind, rest, _ := strings.Cut(strings.TrimPrefix(l, "| dB"), "-")
			f := fields(rest)
			lo, ok := centiDB(f["min"])
			switch kind {
			case "scale":
				step, ok2 := centiDB(f["step"])
				c.DB, c.MinDB, c.MaxDB, c.Mute = ok && ok2, lo, lo+step*(c.Max-c.Min), f["mute"] == "1"
			case "minmax", "minmaxmute":
				hi, ok2 := centiDB(f["max"])
				c.DB, c.MinDB, c.MaxDB, c.Mute = ok && ok2, lo, hi, kind == "minmaxmute"
			}
		}
	}
	if typ != "INTEGER" || c.Count < 1 || c.Values == "" || c.Max <= c.Min {
		return Control{}, fmt.Errorf("not an integer volume control: %q", strings.TrimSpace(out))
	}
	return c, nil
}

func centiDB(s string) (int, bool) {
	f, err := strconv.ParseFloat(strings.TrimSuffix(s, "dB"), 64)
	return int(math.Round(f * 100)), err == nil
}

// Amixer is alsa-utils' amixer on the card's controls.
type Amixer struct {
	Card string // hw:0
	Path string // "amixer", looked up in PATH, when empty
}

// ctlID is the control as amixer names it.
func ctlID(ctl string) string {
	switch {
	case strings.Contains(ctl, "="):
		return ctl
	case strings.Contains(ctl, "'"):
		return `name="` + ctl + `"`
	}
	return "name='" + ctl + "'"
}

func (a Amixer) Get(ctl string) (Control, error) {
	out, err := tool(cmp.Or(a.Path, "amixer"), 3*time.Second, []string{"-D", a.Card, "cget", ctlID(ctl)})
	if err != nil {
		return Control{}, err
	}
	return parseControl(out)
}

// Set: a value below 0 would be an option without the "--".
func (a Amixer) Set(ctl, values string) error {
	_, err := tool(cmp.Or(a.Path, "amixer"), 3*time.Second, []string{"-q", "-D", a.Card, "--", "cset", ctlID(ctl), values})
	return err
}

func (a Amixer) Value(ctl string) (string, error) {
	out, err := tool(cmp.Or(a.Path, "amixer"), 3*time.Second, []string{"-D", a.Card, "cget", ctlID(ctl)})
	if err != nil {
		return "", err
	}
	return parseValue(out)
}

// parseValue reads amixer's cget of a control of any type: an
// enumeration's items by name, a switch's on or off, numbers as they
// are, one for each channel ("75,75").
//
//	numid=1201,iface=MIXER,name='CDC_IF TX7 MUX'
//	  ; type=ENUMERATED,access=rw------,values=1,items=4
//	  ; Item #0 'ZERO'
//	  ; Item #2 'DEC7'
//	  : values=2
func parseValue(out string) (string, error) {
	items := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if rest, ok := strings.CutPrefix(l, "; Item #"); ok {
			n, name, _ := strings.Cut(rest, " ")
			items[n] = strings.Trim(name, "'")
			continue
		}
		if v, ok := strings.CutPrefix(l, ": values="); ok {
			vals := strings.Split(v, ",")
			for i, x := range vals {
				if name, ok := items[x]; ok {
					vals[i] = name
				}
			}
			return strings.Join(vals, ","), nil
		}
	}
	return "", fmt.Errorf("no value in %q", strings.TrimSpace(out))
}

// callControls asks the profile for the volume control of each call
// set-up's playback device (its first); mu held.
func (r *Router) callControls() {
	r.callCtl = map[string]string{}
	g, ok := r.Tool.(Values)
	if !ok || r.Mixer == nil {
		return
	}
	for out, s := range map[string]Setup{route.Earpiece: r.Earpiece, route.Speaker: r.Speaker, route.Wired: r.Headset} {
		if s.Verb == "" || len(s.Devices) == 0 {
			continue
		}
		if v, err := g.Get("PlaybackVolume/" + s.Devices[0] + "/" + s.Verb); err == nil && v != "" {
			r.callCtl[out] = v
		}
	}
}

// CallVolumes are the call set-ups that have a volume control, by their
// output (route's IDs), with the control; with a HAL, its call outputs.
func (r *Router) CallVolumes() map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.HAL != nil {
		return map[string]string{route.Earpiece: halVolume, route.Speaker: halVolume, route.Wired: halVolume}
	}
	return maps.Clone(r.callCtl)
}

// SetCallVolume is the call volume (0 to 1) on an output, by its key
// (route's: the earpiece, the speaker, the jack's headset); the card
// takes it while a call is in that output's set-up.
func (r *Router) SetCallVolume(out string, v float64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.save()
	if r.callVol == nil {
		r.callVol = map[string]float64{}
	}
	r.callVol[out] = max(0, min(1, v))
	if !r.known {
		return nil
	}
	return errors.Join(r.callVolume(), r.halCall())
}

// callVolume sets the control of the call set-up the card is in to the
// call volume of its output, once there is one, and gives each control
// a call set before and does not use now the value it had; mu held.
func (r *Router) callVolume() error {
	if r.Mixer == nil {
		return nil
	}
	ctl := ""
	v, ok := r.callVol[r.curOut]
	if r.inCall && ok {
		ctl = r.callCtl[r.curOut]
	}
	var errs []error
	for _, c := range slices.Sorted(maps.Keys(r.saved)) {
		if c == ctl {
			continue
		}
		if err := r.Mixer.Set(c, r.saved[c]); err != nil {
			errs = append(errs, fmt.Errorf("call volume: %s back to %s: %w", c, r.saved[c], err))
			continue
		}
		delete(r.saved, c)
		r.written = ""
	}
	key := ctl + "\x00" + strconv.FormatFloat(v, 'f', -1, 64)
	if ctl == "" || r.written == key {
		return errors.Join(errs...)
	}
	cur, err := r.Mixer.Get(ctl)
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("call volume: %w", err))...)
	}
	if r.saved == nil {
		r.saved = map[string]string{}
	}
	if _, ok := r.saved[ctl]; !ok {
		r.saved[ctl] = cur.Values
	}
	if want := cur.Level(v); want != cur.Values {
		if err := r.Mixer.Set(ctl, want); err != nil {
			return errors.Join(append(errs, fmt.Errorf("call volume: %w", err))...)
		}
	}
	r.written = key
	return errors.Join(errs...)
}
