package ucm

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// The WCD934x's digital gain on the 6T's bottom microphone's way, as
// amixer shows it (report 019b): -84 to 40 dB as 0 to 124, at -9 dB.
const decCtl = "DEC7 Volume"

func decControl() Control {
	return Control{Min: 0, Max: 124, Count: 1, Values: "75", DB: true, MinDB: -8400, MaxDB: 4000, Mute: true}
}

// The 6T's set-ups with MicMute on DEC7, started, no call; said gets
// what Log is given.
func mutePhone(t *testing.T, state string, ctl map[string]Control) (*Router, *profileTool, *fakeMixer, *[]string) {
	t.Helper()
	p := &profileTool{}
	m := &fakeMixer{ctl: ctl}
	r := phone(p, state)
	r.Mixer, r.MicMute = m, decCtl
	said := &[]string{}
	r.Log = func(l string) { *said = append(*said, l) }
	must(t, r.Start())
	must(t, r.SetCalls(nil))
	p.runs, m.ops = nil, nil
	return r, p, m, said
}

func withDec(c Control) map[string]Control {
	ctl := cardControls()
	ctl[decCtl] = c
	return ctl
}

func devicesAre(t *testing.T, r *Router, step string, want ...string) {
	t.Helper()
	if got := r.Setup().Devices; !slices.Equal(got, want) {
		t.Fatalf("%s: devices %q, want %q", step, got, want)
	}
}

// Mute on the 6T: the microphone stays in the set-up, on the earpiece
// and on the speaker, and its decimator's gain goes to its floor (-84
// dB) and back to what it was; a move while muted puts it there again
// if a sequence changed it; hanging up muted gives it back after the
// move out. Before, mute left Mic out (`_disdev Mic`), whose sequence
// set 'ADC MUX7' to DMIC and 'AMIC MUX7' to ZERO under the running
// call, and after unmuting the far end still heard nothing (report
// 019b §4.1).
func TestMuteByGain(t *testing.T) {
	state := filepath.Join(t.TempDir(), "audiod-ucm.json")
	r, p, m, said := mutePhone(t, state, withDec(decControl()))

	must(t, r.Call(tel("c1", "active", false)))
	p.expect(t, "connected", toCall)
	m.expect(t, "connected")

	must(t, r.Call(tel("c1", "active", true)))
	p.expect(t, "mute")
	m.expect(t, "mute", "get "+decCtl, "set "+decCtl+" 0")
	devicesAre(t, r, "mute", "Earpiece", "Mic")
	if raw, err := os.ReadFile(state); err != nil || !strings.Contains(string(raw), `"mute_saved":"75"`) {
		t.Fatalf("state %s %v: the value before the mute not kept", raw, err)
	}

	must(t, r.Call(tel("c1", "active", false)))
	p.expect(t, "unmute")
	m.expect(t, "unmute", "set "+decCtl+" 75")
	devicesAre(t, r, "unmute", "Earpiece", "Mic")

	must(t, r.SetRoute(ui.RouteSpeaker))
	p.expect(t, "speaker", call+` set _enadev Speaker1 set _disdev Earpiece`)
	m.expect(t, "speaker")
	must(t, r.Call(tel("c1", "active", true)))
	p.expect(t, "speaker, mute")
	m.expect(t, "speaker, mute", "get "+decCtl, "set "+decCtl+" 0")
	devicesAre(t, r, "speaker, mute", "Speaker1", "Mic")

	c := m.ctl[decCtl]
	c.Values = "84"
	m.ctl[decCtl] = c
	must(t, r.SetRoute(ui.RouteEarpiece))
	p.expect(t, "earpiece, muted", callSpk+` set _enadev Earpiece set _disdev Speaker1`)
	m.expect(t, "earpiece, muted: a sequence set it", "get "+decCtl, "set "+decCtl+" 0")
	must(t, r.SetRoute(ui.RouteSpeaker))
	p.runs = nil
	m.expect(t, "speaker, muted", "get "+decCtl)

	must(t, r.Call(tel("c1", "active", false)))
	m.expect(t, "speaker, unmute", "set "+decCtl+" 75")
	must(t, r.Call(tel("c1", "active", true)))
	m.ops = nil
	must(t, r.Call(tel("c1", "ended", true)))
	p.expect(t, "hung up muted", callSpk+` `+hifi)
	m.expect(t, "hung up muted", "set "+decCtl+" 75")
	if v := m.ctl[decCtl].Values; v != "75" {
		t.Fatalf("left at %s", v)
	}
	want := []string{
		"call start: Voice Call [Earpiece Mic], no microphone held",
		"call mute: 'DEC7 Volume' at its floor 0 (75 before)",
		"call mute off: 'DEC7 Volume' back to 75",
		"call mute: 'DEC7 Volume' at its floor 0 (75 before)",
		"call mute off: 'DEC7 Volume' back to 75",
		"call mute: 'DEC7 Volume' at its floor 0 (75 before)",
		"call end: Voice Call [Speaker1 Mic], then HiFi [Speaker]",
		"call mute off: 'DEC7 Volume' back to 75",
	}
	if !slices.Equal(*said, want) {
		t.Fatalf("logged\n  %s\nwant\n  %s", strings.Join(*said, "\n  "), strings.Join(want, "\n  "))
	}
}

// audiod restarting mid-call while muted keeps the gain at its floor and
// gives it back the value it had only in the state file, at the unmute
// or once the call ended while audiod was away.
func TestMuteByGainRestart(t *testing.T) {
	state := filepath.Join(t.TempDir(), "audiod-ucm.json")
	r, _, m, _ := mutePhone(t, state, withDec(decControl()))
	must(t, r.Call(tel("c1", "active", true)))
	m.expect(t, "muted", "get "+decCtl, "set "+decCtl+" 0")

	restart := func() {
		t.Helper()
		r = phone(&profileTool{}, state)
		r.Mixer, r.MicMute = m, decCtl
		must(t, r.Start())
		m.expect(t, "restart")
	}
	restart()
	must(t, r.SetCalls([]ui.TelCall{tel("c1", "active", true)}))
	m.expect(t, "still muted", "get "+decCtl)
	must(t, r.Call(tel("c1", "active", false)))
	m.expect(t, "unmute", "set "+decCtl+" 75")

	must(t, r.Call(tel("c1", "active", true)))
	m.expect(t, "muted again", "get "+decCtl, "set "+decCtl+" 0")
	restart()
	must(t, r.SetCalls(nil))
	m.expect(t, "ended while away", "set "+decCtl+" 75")
}

// A gain the card lacks, or one whose floor does not silence (an analog
// ADC gain: 0 dB at its floor), leaves Mic out instead for the rest of
// the call, and says so; the next call tries the gain again. A headset's
// microphone, which MicMute is not on the way of, is left out.
func TestMuteByGainFails(t *testing.T) {
	analog := Control{Min: 0, Max: 20, Count: 1, Values: "16", DB: true, MinDB: 0, MaxDB: 500, Mute: true}
	for _, c := range []struct {
		name string
		ctl  map[string]Control
		why  string
	}{
		{"not on the card", cardControls(), "Cannot find"},
		{"not silence", withDec(analog), "does not silence"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, p, m, _ := mutePhone(t, "", c.ctl)
			must(t, r.Call(tel("c1", "active", false)))
			p.runs = nil
			err := r.Call(tel("c1", "active", true))
			if err == nil || !strings.Contains(err.Error(), c.why) || !strings.Contains(err.Error(), "Mic left out instead") {
				t.Fatalf("mute: %v", err)
			}
			p.expect(t, "mute", call+` set _disdev Mic`)
			m.expect(t, "mute", "get "+decCtl)
			devicesAre(t, r, "mute", "Earpiece")
			must(t, r.Call(tel("c1", "active", false)))
			p.expect(t, "unmute", call)
			must(t, r.Call(tel("c1", "active", true)))
			p.expect(t, "muted again", call+` set _disdev Mic`)
			m.expect(t, "muted again")
			must(t, r.Call(tel("c1", "ended", false)))
			p.runs = nil
			if err := r.Call(tel("c2", "active", true)); err == nil {
				t.Fatal("the next call: no error")
			}
			p.expect(t, "the next call", toCall, call+` set _disdev Mic`)
			m.expect(t, "the next call", "get "+decCtl)
			if v, ok := c.ctl[decCtl]; ok && m.ctl[decCtl].Values != v.Values {
				t.Fatalf("the gain set to %s", m.ctl[decCtl].Values)
			}
		})
	}

	r, p, m, _ := mutePhone(t, "", withDec(decControl()))
	r.Headset = Setup{Verb: "Voice Call", Devices: []string{"Headphones", "Mic"}}
	r.HeadsetMic = "Headset Mic"
	must(t, r.SetJack(Jack{Call: true, CallMic: true}))
	must(t, r.Call(tel("c1", "active", false)))
	p.runs = nil
	must(t, r.Call(tel("c1", "active", true)))
	headset := `set _verb "Voice Call" set _enadev Headphones set _enadev "Headset Mic"`
	p.expect(t, "a headset, muted", headset+` set _disdev "Headset Mic"`)
	m.expect(t, "a headset, muted")
	must(t, r.SetJack(Jack{}))
	p.expect(t, "unplugged, muted", `set _verb "Voice Call" set _enadev Headphones set _enadev Earpiece set _enadev Mic set _disdev Headphones`)
	m.expect(t, "unplugged, muted", "get "+decCtl, "set "+decCtl+" 0")
}
