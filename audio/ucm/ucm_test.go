package ucm

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/subproc/subproctest"
	"github.com/kario-os/kario/ui"
)

// line is a run's commands as a shell would show them.
func line(cmds []string) string {
	out := make([]string, len(cmds))
	for i, c := range cmds {
		if c == "" || strings.Contains(c, " ") {
			c = strconv.Quote(c)
		}
		out[i] = c
	}
	return strings.Join(out, " ")
}

// fakeTool records each alsaucm run; a run naming fail fails, as
// alsaucm does on a device the profile lacks.
type fakeTool struct {
	runs []string
	fail string
}

func (f *fakeTool) Run(cmds []string) error {
	l := line(cmds)
	f.runs = append(f.runs, l)
	if f.fail != "" && strings.Contains(l, f.fail) {
		return errors.New("alsaucm: error failed to set _enadev=" + f.fail + ": No such file or directory")
	}
	return nil
}

func (f *fakeTool) expect(t *testing.T, step string, want ...string) {
	t.Helper()
	if !slices.Equal(f.runs, want) {
		t.Fatalf("%s: alsaucm ran\n  %s\nwant\n  %s", step, strings.Join(f.runs, "\n  "), strings.Join(want, "\n  "))
	}
	f.runs = nil
}

// The OnePlus 6T's set-ups (oneplus-fajita.conf).
func phone(tool Tool, state string) *Router {
	return &Router{
		Tool:     tool,
		Media:    Setup{Verb: "HiFi", Devices: []string{"Speaker"}},
		Earpiece: Setup{Verb: "Voice Call", Devices: []string{"Earpiece", "Mic"}, PCM: "plughw:0,0"},
		Speaker:  Setup{Verb: "Voice Call", Devices: []string{"Speaker1", "Mic"}, PCM: "plughw:0,2"},
		Mic:      "Mic",
		State:    state,
	}
}

const (
	hifi     = `set _verb HiFi set _enadev Speaker`
	call     = `set _verb "Voice Call" set _enadev Earpiece set _enadev Mic`
	callSpk  = `set _verb "Voice Call" set _enadev Speaker1 set _enadev Mic`
	toCall   = hifi + ` ` + call
	fromCall = call + ` ` + hifi
	// The first start's way to media, through the call verb.
	primed = `set _verb "Voice Call" ` + hifi
)

func tel(id, state string, muted bool) ui.TelCall {
	return ui.TelCall{ID: id, Number: "10086", Dir: "out", State: state, Muted: muted}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestMoves(t *testing.T) {
	for _, c := range []struct {
		from, to Setup
		want     string
	}{
		{Setup{}, Setup{Verb: "HiFi", Devices: []string{"Speaker"}}, hifi},
		{Setup{Verb: "HiFi", Devices: []string{"Speaker"}}, Setup{Verb: "Voice Call", Devices: []string{"Earpiece", "Mic"}}, toCall},
		{Setup{Verb: "Voice Call", Devices: []string{"Earpiece", "Mic"}}, Setup{Verb: "Voice Call", Devices: []string{"Speaker1", "Mic"}},
			call + ` set _enadev Speaker1 set _disdev Earpiece`},
		{Setup{Verb: "Voice Call", Devices: []string{"Earpiece", "Mic"}}, Setup{Verb: "Voice Call", Devices: []string{"Earpiece"}},
			call + ` set _disdev Mic`},
	} {
		if got := line(Moves(c.from, c.to)); got != c.want {
			t.Errorf("%v -> %v:\n  %s\nwant\n  %s", c.from, c.to, got, c.want)
		}
	}
}

// The first start since boot runs the profile's boot sequence and sets
// media up, as the drop-in's ExecStartPre did, by way of the call verb:
// the 6T's Voice Call alone sets the earpiece's SLIMbus channel and
// nothing resets it, so the first call after boot, whose voice PCM
// q6voiced opens before the card is in the call set-up, had no sound
// (report 008) and the later ones had. A restart without a call changes
// nothing.
func TestFirstStart(t *testing.T) {
	f := &fakeTool{}
	state := filepath.Join(t.TempDir(), "audiod-ucm.json")
	r := phone(f, state)
	must(t, r.Start())
	f.expect(t, "start", `set _boot ""`, primed)
	must(t, r.SetCalls(nil))
	f.expect(t, "no calls")
	if r.PCM() != "" || r.Setup().Verb != "HiFi" {
		t.Fatalf("pcm %q setup %v", r.PCM(), r.Setup())
	}
	r = phone(f, state)
	must(t, r.Start())
	must(t, r.SetCalls(nil))
	f.expect(t, "restart")
}

// A profile whose call verb alsaucm cannot set: media is set up from
// scratch and the error says why.
func TestFirstStartCallVerbFails(t *testing.T) {
	f := &fakeTool{fail: "Voice Call"}
	r := phone(f, "")
	if err := r.Start(); err == nil || !strings.Contains(err.Error(), "call verb") {
		t.Fatalf("start: %v", err)
	}
	f.expect(t, "start", `set _boot ""`, primed, hifi)
	if r.PCM() != "" || r.Setup().Verb != "HiFi" {
		t.Fatalf("pcm %q setup %v", r.PCM(), r.Setup())
	}
}

// A call: the earpiece from dialing on, the speaker and back, mute
// keeping the microphone out whatever the output, media again at the
// end; the next call starts on the earpiece though nobody said so.
func TestCall(t *testing.T) {
	f := &fakeTool{}
	r := phone(f, filepath.Join(t.TempDir(), "audiod-ucm.json"))
	must(t, r.Start())
	must(t, r.SetCalls(nil))
	f.runs = nil

	must(t, r.Call(tel("c1", "dialing", false)))
	f.expect(t, "dialing", toCall)
	if r.PCM() != "plughw:0,0" {
		t.Fatalf("pcm %q", r.PCM())
	}
	must(t, r.Call(tel("c1", "alerting", false)))
	must(t, r.Call(tel("c1", "active", false)))
	f.expect(t, "connected")

	must(t, r.SetRoute(ui.RouteSpeaker))
	f.expect(t, "speaker", call+` set _enadev Speaker1 set _disdev Earpiece`)
	if r.PCM() != "plughw:0,2" {
		t.Fatalf("pcm %q", r.PCM())
	}
	must(t, r.Call(tel("c1", "active", true)))
	f.expect(t, "mute", callSpk+` set _disdev Mic`)
	must(t, r.SetRoute(ui.RouteEarpiece))
	f.expect(t, "earpiece, muted", `set _verb "Voice Call" set _enadev Speaker1 set _enadev Earpiece set _disdev Speaker1`)
	must(t, r.Call(tel("c1", "active", false)))
	f.expect(t, "unmute", `set _verb "Voice Call" set _enadev Earpiece set _enadev Mic`)
	must(t, r.SetRoute(ui.RouteSpeaker))
	f.runs = nil

	must(t, r.Call(tel("c1", "ended", false)))
	f.expect(t, "ended", callSpk+` `+hifi)
	if r.PCM() != "" {
		t.Fatalf("pcm %q", r.PCM())
	}
	must(t, r.SetRoute(ui.RouteEarpiece))
	f.expect(t, "the shell's reset")
	must(t, r.Call(tel("c2", "dialing", false)))
	f.expect(t, "next call", toCall)
}

// Two calls: a second one ringing in and answered (the first held)
// changes nothing; the mute of the call that talks counts; a held call
// alone keeps the call set-up.
func TestTwoCalls(t *testing.T) {
	f := &fakeTool{}
	r := phone(f, "")
	must(t, r.Start())
	must(t, r.SetCalls([]ui.TelCall{tel("c1", "active", true)}))
	f.expect(t, "first call, muted", `set _boot ""`, primed, hifi+` set _verb "Voice Call" set _enadev Earpiece`)

	in := tel("c2", "incoming", false)
	in.Dir = "in"
	must(t, r.Call(in))
	f.expect(t, "waiting")
	must(t, r.Call(tel("c1", "held", true)))
	in.State = "active"
	must(t, r.Call(in))
	f.expect(t, "answered", `set _verb "Voice Call" set _enadev Earpiece set _enadev Mic`)
	must(t, r.Call(tel("c2", "ended", false)))
	f.expect(t, "held alone")
	must(t, r.Call(tel("c1", "active", true)))
	f.expect(t, "resumed, muted", call+` set _disdev Mic`)
	must(t, r.Call(tel("c1", "ended", false)))
	f.expect(t, "last call ended", `set _verb "Voice Call" set _enadev Earpiece `+hifi)
}

// audiod restarting mid-call: the new run takes the card as it is (the
// speaker, its PCM) and touches it only once telephonyd has said what
// calls there are; a call that ended meanwhile then takes it back to
// media.
func TestRestartMidCall(t *testing.T) {
	state := filepath.Join(t.TempDir(), "audiod-ucm.json")
	f := &fakeTool{}
	r := phone(f, state)
	must(t, r.Start())
	must(t, r.SetCalls([]ui.TelCall{tel("c1", "active", false)}))
	must(t, r.SetRoute(ui.RouteSpeaker))
	f.runs = nil

	r = phone(f, state)
	must(t, r.Start())
	if r.PCM() != "plughw:0,2" {
		t.Fatalf("pcm %q before telephonyd", r.PCM())
	}
	must(t, r.Call(tel("c1", "active", true)))
	f.expect(t, "before telephonyd's list")
	must(t, r.SetCalls([]ui.TelCall{tel("c1", "active", false)}))
	f.expect(t, "the call goes on")
	must(t, r.Call(tel("c1", "ended", false)))
	f.expect(t, "ended", callSpk+` `+hifi)

	must(t, r.SetCalls([]ui.TelCall{tel("c2", "active", false)}))
	must(t, r.SetRoute(ui.RouteSpeaker))
	f.runs = nil
	r = phone(f, state)
	must(t, r.Start())
	must(t, r.SetCalls(nil))
	f.expect(t, "ended while audiod was down", callSpk+` `+hifi)
	must(t, r.Call(tel("c3", "dialing", false)))
	f.expect(t, "next call", toCall)
}

// A profile without the speaker device: the call stays on the earpiece,
// and mute still works.
func TestSpeakerMissing(t *testing.T) {
	f := &fakeTool{fail: "Speaker1"}
	r := phone(f, "")
	must(t, r.Start())
	must(t, r.SetCalls([]ui.TelCall{tel("c1", "active", false)}))
	f.runs = nil
	if err := r.SetRoute(ui.RouteSpeaker); err == nil || !strings.Contains(err.Error(), "Speaker1") {
		t.Fatalf("speaker: %v", err)
	}
	f.expect(t, "speaker", call+` set _enadev Speaker1 set _disdev Earpiece`)
	if r.PCM() != "plughw:0,0" || r.Setup().Devices[0] != "Earpiece" {
		t.Fatalf("pcm %q setup %v", r.PCM(), r.Setup())
	}
	must(t, r.Call(tel("c1", "active", true)))
	f.expect(t, "mute", call+` set _disdev Mic`)
}

// Without a call verb the router only sets media up: calls change
// nothing.
func TestMediaOnly(t *testing.T) {
	f := &fakeTool{}
	r := &Router{Tool: f, Media: Setup{Verb: "HiFi", Devices: []string{"Speaker"}}}
	must(t, r.Start())
	must(t, r.Call(tel("c1", "active", false)))
	must(t, r.SetRoute(ui.RouteSpeaker))
	must(t, r.SetVoIP(route.Earpiece))
	f.expect(t, "media only", `set _boot ""`, hifi)
}

// A VoIP call (SetVoIP, the output audiod's policy plays it on) takes
// that output's call set-up while no cellular call holds the card: the
// earpiece's, the speaker's, the jack's with the headset's microphone;
// on a USB device media's. Like the rest, only once telephonyd has said
// what calls there are (a restarted audiod). A cellular call comes first,
// its mute with it, and gives the card back to the VoIP call; the end of
// the VoIP call is media again. The same again runs nothing.
func TestVoIP(t *testing.T) {
	f := &fakeTool{}
	r := phone(f, filepath.Join(t.TempDir(), "audiod-ucm.json"))
	r.Headset = Setup{Verb: "Voice Call", Devices: []string{"Headphones", "Mic"}}
	r.HeadsetMic = "Headset Mic"
	must(t, r.Start())
	must(t, r.SetVoIP(route.Earpiece))
	f.expect(t, "before telephonyd's list", `set _boot ""`, primed)
	must(t, r.SetCalls(nil))
	f.expect(t, "the earpiece", toCall)
	if r.PCM() != "plughw:0,0" || r.InCall() {
		t.Fatalf("pcm %q, in a cellular call %v", r.PCM(), r.InCall())
	}
	must(t, r.SetVoIP(route.Earpiece))
	f.expect(t, "the same again")
	must(t, r.SetVoIP(route.Speaker))
	f.expect(t, "the speaker", call+` set _enadev Speaker1 set _disdev Earpiece`)
	if r.PCM() != "plughw:0,2" {
		t.Fatalf("pcm %q", r.PCM())
	}
	must(t, r.SetVoIP("usb:1"))
	f.expect(t, "a USB headset", callSpk+` `+hifi)
	if r.PCM() != "" {
		t.Fatalf("pcm %q", r.PCM())
	}
	must(t, r.SetJack(Jack{Media: JackMedia, Call: true, CallMic: true}))
	must(t, r.SetVoIP(route.Wired))
	f.expect(t, "the jack's headset", hifi+` set _verb "Voice Call" set _enadev Headphones set _enadev "Headset Mic"`)
	must(t, r.SetJack(Jack{}))
	must(t, r.SetVoIP(route.Earpiece))
	f.runs = nil

	must(t, r.Call(tel("c1", "active", true)))
	f.expect(t, "a cellular call, muted", call+` set _disdev Mic`)
	must(t, r.SetVoIP(route.Speaker))
	f.expect(t, "the VoIP call's speakerphone in the cellular call")
	must(t, r.Call(tel("c1", "ended", false)))
	f.expect(t, "the cellular call over", `set _verb "Voice Call" set _enadev Earpiece set _enadev Speaker1 set _enadev Mic set _disdev Earpiece`)
	must(t, r.SetVoIP(""))
	f.expect(t, "the VoIP call over", callSpk+` `+hifi)
	if r.PCM() != "" || r.Setup().Verb != "HiFi" {
		t.Fatalf("pcm %q setup %v", r.PCM(), r.Setup())
	}
}

// The real Alsaucm passes each command as its own argument (a verb with
// a space, the boot sequence's empty value) and reports alsaucm's error.
func TestAlsaucm(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '[%s]\\n' \"$a\"; done >>" + log + "\n" +
		"case \"$*\" in *Broken*) echo 'alsaucm: error failed to set _enadev=Broken: No such file or directory' >&2; exit 1;; esac\n"
	bin := filepath.Join(dir, "alsaucm")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	a := Alsaucm{Card: "hw:0", Path: bin}
	must(t, a.Run([]string{"set", "_boot", ""}))
	must(t, a.Run(Moves(Setup{Verb: "HiFi", Devices: []string{"Speaker"}}, Setup{Verb: "Voice Call", Devices: []string{"Earpiece"}})))
	raw, _ := os.ReadFile(log)
	want := "[-c]\n[hw:0]\n[set]\n[_boot]\n[]\n" +
		"[-c]\n[hw:0]\n[set]\n[_verb]\n[HiFi]\n[set]\n[_enadev]\n[Speaker]\n[set]\n[_verb]\n[Voice Call]\n[set]\n[_enadev]\n[Earpiece]\n"
	if string(raw) != want {
		t.Fatalf("args:\n%s\nwant:\n%s", raw, want)
	}
	err := a.Run([]string{"set", "_enadev", "Broken"})
	if err == nil || !strings.Contains(err.Error(), "No such file or directory") || !strings.Contains(err.Error(), `"_enadev" "Broken"`) {
		t.Fatalf("error %v", err)
	}
}

// alsaucm ends with audiod however audiod ends: one left over by an audiod
// a supervisor other than systemd restarted would go on setting the card
// up for the old audiod while the new one sets it up again.
func TestAlsaucmDiesWithAudiod(t *testing.T) {
	if subproctest.Child(t) {
		_ = Alsaucm{Card: "hw:0"}.Run([]string{"set", "_verb", "HiFi"})
		t.Fatal("alsaucm ended")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "alsaucm"), []byte(subproctest.StandIn), 0o755); err != nil {
		t.Fatal(err)
	}
	if pid := subproctest.Survivor(t, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH")); pid != 0 {
		t.Fatalf("alsaucm (pid %d) outlived audiod", pid)
	}
}

// A board with a 3.5 mm jack (the QCM6490 reference phone's kind of
// profile): media on the headphones, a ringtone on both, a call on the
// headset with its microphone, muted without it.
func TestJack(t *testing.T) {
	f := &fakeTool{}
	r := phone(f, filepath.Join(t.TempDir(), "audiod-ucm.json"))
	r.Headphones = Setup{Verb: "HiFi", Devices: []string{"Headphones"}}
	r.Headset = Setup{Verb: "Voice Call", Devices: []string{"Headphones", "Mic"}}
	r.HeadsetMic = "Headset Mic"
	must(t, r.Start())
	must(t, r.SetCalls(nil))
	f.runs = nil
	must(t, r.SetJack(Jack{Media: JackMedia, Call: true, CallMic: true}))
	f.expect(t, "headphones", hifi+` set _enadev Headphones set _disdev Speaker`)
	must(t, r.SetJack(Jack{Media: JackMedia, Call: true, CallMic: true}))
	f.expect(t, "the same again")
	must(t, r.SetJack(Jack{Media: JackRing, Call: true, CallMic: true}))
	f.expect(t, "ringtone", `set _verb HiFi set _enadev Headphones set _enadev Speaker`)
	must(t, r.SetJack(Jack{Media: JackMedia, Call: true, CallMic: true}))
	f.runs = nil
	must(t, r.Call(tel("c1", "active", false)))
	headset := `set _verb "Voice Call" set _enadev Headphones set _enadev "Headset Mic"`
	f.expect(t, "call", `set _verb HiFi set _enadev Headphones `+headset)
	must(t, r.Call(tel("c1", "active", true)))
	f.expect(t, "muted", headset+` set _disdev "Headset Mic"`)
	must(t, r.Call(tel("c1", "active", false)))
	f.runs = nil
	// Headphones without a microphone: the phone's listens.
	must(t, r.SetJack(Jack{Media: JackMedia, Call: true}))
	f.expect(t, "no headset mic", headset+` set _enadev Mic set _disdev "Headset Mic"`)
	// Unplugged during the call: back to the earpiece.
	must(t, r.SetJack(Jack{}))
	f.expect(t, "unplugged", `set _verb "Voice Call" set _enadev Headphones set _enadev Mic set _enadev Earpiece set _disdev Headphones`)
	must(t, r.Call(tel("c1", "ended", false)))
	f.expect(t, "ended", call+` `+hifi)
}

// holdRec puts each Hold among the alsaucm runs.
type holdRec struct{ f *fakeTool }

func (h holdRec) Hold(pcm string) { h.f.runs = append(h.f.runs, "hold "+pcm) }

// runsMixer puts each value the log reads among the alsaucm runs.
type runsMixer struct {
	*fakeMixer
	f *fakeTool
}

func (m runsMixer) Value(ctl string) (string, error) {
	m.f.runs = append(m.f.runs, "value "+ctl)
	return m.fakeMixer.Value(ctl)
}

// The 6T's call microphones as its profile names their capture PCMs.
var micValues = map[string]string{"CapturePCM/Mic/Voice Call": "hw:O6T,1", "CapturePCM/Headset Mic/Voice Call": "hw:O6T,5"}

// A cellular call holds the capture PCM of its microphone (the 6T's
// CapturePCM "hw:${CardId},1", through the plug layer) from after the
// move into its set-up to before the move out: muted (the set-up
// without the Mic) and on the speaker too; the headset's microphone has
// its own. A VoIP call holds none. Log has a line at the call's start,
// after the hold, and one at its end with the controls read before the
// move out. Before, nothing ran the microphone's stream, and on the 6T
// the far end heard nothing (report 018 §4.3).
func TestCallHoldsTheMic(t *testing.T) {
	p := &profileTool{values: micValues}
	r := phone(p, filepath.Join(t.TempDir(), "audiod-ucm.json"))
	r.Headset = Setup{Verb: "Voice Call", Devices: []string{"Headphones", "Mic"}}
	r.HeadsetMic = "Headset Mic"
	r.Rec = holdRec{&p.fakeTool}
	r.Mixer = runsMixer{&fakeMixer{ctl: map[string]Control{"CDC_IF TX7 MUX": {Values: "DEC7"}, "ADC4 Volume": {Values: "16"}}}, &p.fakeTool}
	r.CallControls = []string{"CDC_IF TX7 MUX", "ADC4 Volume"}
	var said []string
	r.Log = func(l string) { said = append(said, l) }
	must(t, r.Start())
	must(t, r.SetCalls(nil))
	p.runs = nil
	if got := r.CallMics(); len(got) != 2 || got["Mic"] != "plughw:O6T,1" || got["Headset Mic"] != "plughw:O6T,5" {
		t.Fatalf("call microphones %q", got)
	}

	must(t, r.SetVoIP(route.Earpiece))
	must(t, r.SetVoIP(""))
	p.expect(t, "a VoIP call", toCall, fromCall)

	values := []string{"value CDC_IF TX7 MUX", "value ADC4 Volume"}
	must(t, r.Call(tel("c1", "dialing", false)))
	p.expect(t, "dialing", append([]string{toCall, "hold plughw:O6T,1"}, values...)...)
	must(t, r.Call(tel("c1", "active", true)))
	p.expect(t, "muted", call+` set _disdev Mic`)
	must(t, r.SetRoute(ui.RouteSpeaker))
	p.expect(t, "the speaker, muted", `set _verb "Voice Call" set _enadev Earpiece set _enadev Speaker1 set _disdev Earpiece`)
	must(t, r.Call(tel("c1", "active", false)))
	must(t, r.SetRoute(ui.RouteEarpiece))
	p.runs = nil
	must(t, r.SetJack(Jack{Call: true, CallMic: true}))
	p.expect(t, "a headset", "hold ", call+` set _enadev Headphones set _enadev "Headset Mic" set _disdev Earpiece set _disdev Mic`, "hold plughw:O6T,5")
	must(t, r.SetJack(Jack{}))
	p.runs = nil

	must(t, r.Call(tel("c1", "ended", false)))
	p.expect(t, "ended", append(values, "hold ", fromCall)...)
	want := []string{
		"call start: Voice Call [Earpiece Mic], microphone plughw:O6T,1; 'CDC_IF TX7 MUX'=DEC7, 'ADC4 Volume'=16",
		"call end: Voice Call [Earpiece Mic], then HiFi [Speaker]; 'CDC_IF TX7 MUX'=DEC7, 'ADC4 Volume'=16",
	}
	if !slices.Equal(said, want) {
		t.Fatalf("logged\n  %s\nwant\n  %s", strings.Join(said, "\n  "), strings.Join(want, "\n  "))
	}
	must(t, r.Call(tel("c2", "dialing", false)))
	p.expect(t, "the next call", append([]string{toCall, "hold plughw:O6T,1"}, values...)...)
}

// audiod restarted mid-call holds the microphone again once telephonyd
// has said the call goes on, and logs the call's start then; a profile
// without a CapturePCM holds nothing, and the log says so.
func TestRestartMidCallHoldsTheMic(t *testing.T) {
	state := filepath.Join(t.TempDir(), "audiod-ucm.json")
	p := &profileTool{values: micValues}
	r := phone(p, state)
	must(t, r.Start())
	must(t, r.SetCalls([]ui.TelCall{tel("c1", "active", false)}))

	p = &profileTool{values: micValues}
	r = phone(p, state)
	r.Rec = holdRec{&p.fakeTool}
	var said []string
	r.Log = func(l string) { said = append(said, l) }
	must(t, r.Start())
	p.expect(t, "before telephonyd's list")
	must(t, r.SetCalls([]ui.TelCall{tel("c1", "active", false)}))
	p.expect(t, "the call goes on", "hold plughw:O6T,1")
	must(t, r.Call(tel("c1", "ended", false)))
	p.expect(t, "ended", "hold ", fromCall)

	p = &profileTool{}
	r = phone(p, state)
	r.Rec = holdRec{&p.fakeTool}
	r.Log = func(l string) { said = append(said, l) }
	must(t, r.Start())
	must(t, r.SetCalls([]ui.TelCall{tel("c2", "active", false)}))
	p.expect(t, "no CapturePCM", toCall)
	want := []string{
		"call start: Voice Call [Earpiece Mic], microphone plughw:O6T,1",
		"call end: Voice Call [Earpiece Mic], then HiFi [Speaker]",
		"call start: Voice Call [Earpiece Mic], no microphone held",
	}
	if !slices.Equal(said, want) {
		t.Fatalf("logged\n  %s\nwant\n  %s", strings.Join(said, "\n  "), strings.Join(want, "\n  "))
	}
}

// The 6T's profile has an alsa-lib configuration of its own, so alsaucm
// names the call's microphone "_ucm0001.hw:O6T,1", which arecord cannot
// open ("No such device"): the call holds "plughw:O6T,1". Before, it
// held the name as it came, and the far end heard nothing (report 019
// §4.2).
func TestCallHoldsTheMicUCMPrefix(t *testing.T) {
	p := &profileTool{values: map[string]string{"CapturePCM/Mic/Voice Call": "_ucm0001.hw:O6T,1"}}
	r := phone(p, filepath.Join(t.TempDir(), "audiod-ucm.json"))
	r.Rec = holdRec{&p.fakeTool}
	var said []string
	r.Log = func(l string) { said = append(said, l) }
	must(t, r.Start())
	must(t, r.SetCalls(nil))
	p.runs = nil
	if got := r.CallMics(); got["Mic"] != "plughw:O6T,1" {
		t.Fatalf("call microphones %q", got)
	}
	must(t, r.Call(tel("c1", "active", false)))
	p.expect(t, "a call", toCall, "hold plughw:O6T,1")
	if want := "call start: Voice Call [Earpiece Mic], microphone plughw:O6T,1"; len(said) != 1 || said[0] != want {
		t.Fatalf("logged %q, want %q", said, want)
	}
}

func TestPlugPCM(t *testing.T) {
	for _, c := range []struct{ v, want string }{
		{"_ucm0001.hw:O6T,1", "plughw:O6T,1"},
		{"_ucm001A.hw:0,1", "plughw:0,1"},
		{"_ucm0002.plughw:O6T,1", "plughw:O6T,1"},
		{"_ucm0003.sysdefault:CARD=O6T", "sysdefault:CARD=O6T"},
		{"hw:O6T,1", "plughw:O6T,1"},
		{"plughw:0,1", "plughw:0,1"},
		{"default", "default"},
		{"_ucm.hw:0,1", "_ucm.hw:0,1"},
		{"_ucmX1.hw:0,1", "_ucmX1.hw:0,1"},
		{"_ucm0001", "_ucm0001"},
	} {
		if got := PlugPCM(c.v); got != c.want {
			t.Errorf("PlugPCM(%q) = %q, want %q", c.v, got, c.want)
		}
	}
}

// A profile without the jack's devices ignores it.
func TestNoJackInProfile(t *testing.T) {
	f := &fakeTool{}
	r := phone(f, filepath.Join(t.TempDir(), "audiod-ucm.json"))
	must(t, r.Start())
	must(t, r.SetCalls(nil))
	f.runs = nil
	must(t, r.SetJack(Jack{Media: JackRing, Call: true, CallMic: true}))
	must(t, r.Call(tel("c1", "active", false)))
	f.expect(t, "call on the earpiece", toCall)
}
