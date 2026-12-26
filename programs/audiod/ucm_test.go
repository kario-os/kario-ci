package audiod

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/audio/ucm"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// The OnePlus 6T's drop-in (phone-audiod-ucm.conf.in with
// oneplus-fajita.conf's values).
var fajitaArgs = []string{"--ucm-card", "hw:0", "--ucm-verb", "HiFi", "--ucm-device", "Speaker",
	"--ucm-call-verb", "Voice Call", "--ucm-earpiece", "Earpiece", "--ucm-earpiece-pcm", "plughw:0,0",
	"--ucm-speaker", "Speaker1", "--ucm-speaker-pcm", "plughw:0,2", "--ucm-mic", "Mic"}

func parseUCM(t *testing.T, args ...string) (*ucm.Router, error) {
	t.Helper()
	old := flag.CommandLine
	defer func() { flag.CommandLine = old }()
	flag.CommandLine = flag.NewFlagSet("phone-audiod", flag.ContinueOnError)
	var uc ucmConfig
	uc.flags()
	if err := flag.CommandLine.Parse(args); err != nil {
		t.Fatal(err)
	}
	return uc.router("/run/phone")
}

func TestUCMFlags(t *testing.T) {
	if r, err := parseUCM(t); r != nil || err != nil {
		t.Fatalf("no flags: %v %v", r, err)
	}
	r, err := parseUCM(t, fajitaArgs...)
	if err != nil {
		t.Fatal(err)
	}
	want := ucm.Router{Tool: ucm.Alsaucm{Card: "hw:0"}, Media: ucm.Setup{Verb: "HiFi", Devices: []string{"Speaker"}},
		Earpiece: ucm.Setup{Verb: "Voice Call", Devices: []string{"Earpiece", "Mic"}, PCM: "plughw:0,0"},
		Speaker:  ucm.Setup{Verb: "Voice Call", Devices: []string{"Speaker1", "Mic"}, PCM: "plughw:0,2"},
		Mic:      "Mic", State: "/run/phone/audiod-ucm.json"}
	if r.Tool != want.Tool || !reflect.DeepEqual(r.Media, want.Media) || !reflect.DeepEqual(r.Earpiece, want.Earpiece) ||
		!reflect.DeepEqual(r.Speaker, want.Speaker) || r.Mic != want.Mic || r.State != want.State {
		t.Fatalf("router %+v", r)
	}
	r, err = parseUCM(t, "--ucm-card", "hw:0", "--ucm-verb", "HiFi", "--ucm-device", "Speaker", "--ucm-call-verb", "")
	if err != nil || r.Earpiece.Verb != "" {
		t.Fatalf("media only: %+v %v", r, err)
	}
	if _, err := parseUCM(t, "--ucm-card", "hw:0"); err == nil {
		t.Fatal("a card without a media verb accepted")
	}
	if _, err := parseUCM(t, "--ucm-card", "hw:0", "--ucm-verb", "HiFi", "--ucm-call-verb", "Voice Call"); err == nil {
		t.Fatal("a call verb without the earpiece accepted")
	}
}

// The image's audiod runs as a user of its own (docs/17 §5.8), which
// cannot write /run/phone: it keeps the card's set-up in the runtime
// directory systemd makes for it and names in RUNTIME_DIRECTORY.
func TestUCMStateInRuntimeDirectory(t *testing.T) {
	t.Setenv("RUNTIME_DIRECTORY", "/run/phone/audiod")
	r, err := parseUCM(t, fajitaArgs...)
	if err != nil {
		t.Fatal(err)
	}
	if want := "/run/phone/audiod/audiod-ucm.json"; r.State != want {
		t.Errorf("the set-up kept in %s, want %s", r.State, want)
	}
	t.Setenv("RUNTIME_DIRECTORY", "")
	if r, _ = parseUCM(t, fajitaArgs...); r.State != "/run/phone/audiod-ucm.json" {
		t.Errorf("without a runtime directory the set-up kept in %s, want the run directory's", r.State)
	}
}

type recTool struct {
	mu   sync.Mutex
	runs []string
}

func (f *recTool) Run(cmds []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, strings.Join(cmds, "|"))
	return nil
}

func (f *recTool) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.runs
	f.runs = nil
	return r
}

// audiod restarted mid-call follows telephonyd: its list of calls (the
// call goes on: the card is left as it is), then the call's end (media
// again).
func TestFollowCalls(t *testing.T) {
	dir := t.TempDir()
	r, err := parseUCM(t, fajitaArgs...)
	if err != nil {
		t.Fatal(err)
	}
	tool := &recTool{}
	r.Tool, r.State = tool, filepath.Join(dir, "audiod-ucm.json")
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	if err := r.SetCalls([]ui.TelCall{{ID: "c1", State: "active"}}); err != nil {
		t.Fatal(err)
	}
	tool.take()
	r, _ = parseUCM(t, fajitaArgs...)
	r.Tool, r.State = tool, filepath.Join(dir, "audiod-ucm.json")
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}

	listed := make(chan struct{}, 1)
	hub, err := wire.ServeHub(filepath.Join(dir, svc.TelephonydSock), func(method string, params json.RawMessage) (any, error) {
		if method == svc.TelCalls {
			listed <- struct{}{}
			return []ui.TelCall{{ID: "c1", State: "active"}}, nil
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	nc, err := net.Dial("unix", filepath.Join(dir, svc.TelephonydSock))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { followSession(nc, r); close(done) }()
	<-listed
	deadline := time.Now().Add(5 * time.Second)
	for r.Setup().Verb != "HiFi" && time.Now().Before(deadline) {
		hub.Broadcast(map[string]any{"event": svc.TelEventCall, "call": ui.TelCall{ID: "c1", State: "ended"}})
		time.Sleep(20 * time.Millisecond)
	}
	nc.Close()
	<-done
	want := []string{"set|_verb|Voice Call|set|_enadev|Earpiece|set|_enadev|Mic|set|_verb|HiFi|set|_enadev|Speaker"}
	if got := tool.take(); !reflect.DeepEqual(got, want) {
		t.Fatalf("alsaucm ran %q, want %q", got, want)
	}
}

// The ALSA sink plays to the PCM of the card's set-up and back to its
// own; in auto mode it keeps picking its card.
func TestRouteSink(t *testing.T) {
	s, _ := openSink("alsa:plughw:0,2")
	routeSink(s, "plughw:0,0")
	if s.Name() != "alsa:plughw:0,0" {
		t.Fatal(s.Name())
	}
	routeSink(s, "")
	if s.Name() != "alsa:plughw:0,2" {
		t.Fatal(s.Name())
	}
	auto := &alsaSink{auto: true, device: "plughw:0,0"}
	routeSink(auto, "plughw:1,0")
	if auto.Name() != "alsa:plughw:0,0" {
		t.Fatal(auto.Name())
	}
	routeSink(&nullSink{}, "plughw:0,0")
}

// profileTool is recTool with values of the profile (alsaucm's get).
type profileTool struct {
	recTool
	values map[string]string
}

func (p *profileTool) Get(id string) (string, error) {
	if v, ok := p.values[id]; ok {
		return v, nil
	}
	return "", errors.New("alsaucm: error failed to get " + id + ": No such file or directory")
}

// fakeMixer holds the card's controls (ucm.Mixer); sets is what was set.
type fakeMixer struct {
	mu   sync.Mutex
	ctl  map[string]ucm.Control
	sets []string
}

func (f *fakeMixer) Get(ctl string) (ucm.Control, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.ctl[ctl]
	if !ok {
		return ucm.Control{}, errors.New("amixer: Cannot find the given element from control hw:0")
	}
	return c, nil
}

func (f *fakeMixer) Set(ctl, values string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets = append(f.sets, ctl+" "+values)
	c := f.ctl[ctl]
	c.Values = values
	f.ctl[ctl] = c
	return nil
}

func (f *fakeMixer) Value(ctl string) (string, error) {
	c, err := f.Get(ctl)
	return c.Values, err
}

func (f *fakeMixer) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.sets
	f.sets = nil
	return r
}

// fileTool is profileTool writing each run as a line of the file the
// test's arecord writes in: the order of the two.
type fileTool struct {
	profileTool
	path string
}

func (f *fileTool) Run(cmds []string) error {
	out, err := os.OpenFile(f.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = fmt.Fprintln(out, "alsaucm "+strings.Join(cmds, "|"))
	return err
}

// On the 6T the far end of a modem call heard nothing (report 018 §4.3):
// the WCD934x connects its SLIMbus capture channel only for a capture
// stream that runs, q6voiced only prepares the call's voice PCM, and
// nothing recorded from the card. In a modem call audiod records from
// the capture PCM the 6T's Voice Call profile names for its Mic
// (CapturePCM "hw:${CardId},1": MultiMedia2, on the voice's SLIMBUS_0_TX)
// from after the move into the call set-up to before the move out, muted
// and on the speaker too. Before, it recorded nothing.
func TestModemCallRecordsTheMic(t *testing.T) {
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	arecord := "#!/bin/sh\ntrap 'echo arecord stop >> " + runs + "; exit 0' TERM\necho \"arecord $*\" >> " + runs + "\nwhile :; do sleep 0.05; done\n"
	if err := os.WriteFile(filepath.Join(dir, "arecord"), []byte(arecord), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	r, err := parseUCM(t, fajitaArgs...)
	if err != nil {
		t.Fatal(err)
	}
	r.Tool = &fileTool{profileTool: profileTool{values: map[string]string{"CapturePCM/Mic/Voice Call": "hw:O6T,1"}}, path: runs}
	r.State = filepath.Join(dir, "audiod-ucm.json")
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	if err := r.SetCalls(nil); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(runs)

	in := ui.TelCall{ID: "c1", Dir: "in", State: "incoming"}
	call := func() {
		t.Helper()
		if err := r.Call(in); err != nil {
			t.Fatal(err)
		}
	}
	call()
	in.State = "active"
	call()
	if got := runsOf(t, runs, 2); len(got) != 2 {
		t.Fatalf("answered: ran\n  %s\nwant the call set-up, then arecord", strings.Join(got, "\n  "))
	}
	in.Muted = true
	call()
	in.Muted = false
	call()
	if err := r.SetRoute(ui.RouteSpeaker); err != nil {
		t.Fatal(err)
	}
	in.State = "ended"
	call()
	want := []string{
		"alsaucm set|_verb|HiFi|set|_enadev|Speaker|set|_verb|Voice Call|set|_enadev|Earpiece|set|_enadev|Mic",
		"arecord -q -D plughw:O6T,1 -t raw -f S16_LE -c 1 -r 16000 /dev/null",
		"alsaucm set|_verb|Voice Call|set|_enadev|Earpiece|set|_enadev|Mic|set|_disdev|Mic",
		"alsaucm set|_verb|Voice Call|set|_enadev|Earpiece|set|_enadev|Mic",
		"alsaucm set|_verb|Voice Call|set|_enadev|Earpiece|set|_enadev|Mic|set|_enadev|Speaker1|set|_disdev|Earpiece",
		"arecord stop",
		"alsaucm set|_verb|Voice Call|set|_enadev|Speaker1|set|_enadev|Mic|set|_verb|HiFi|set|_enadev|Speaker",
	}
	if got := runsOf(t, runs, len(want)); !slices.Equal(got, want) {
		t.Fatalf("ran\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// What a modem call on the 6T logs: at audiod's start the PCM it records
// from in calls; at the call's start the set-up, that PCM and the values
// of the controls the board's sku.json names (audio.call_controls); at
// its end the set-up it leaves and those values read before the move.
// A board without the file logs no controls.
func TestModemCallLog(t *testing.T) {
	dir := t.TempDir()
	sku := filepath.Join(dir, "sku.json")
	if err := os.WriteFile(sku, []byte(`{"id": "oneplus-fajita", "audio": {"card": "hw:0", "call_controls": ["CDC_IF TX7 MUX", "ADC4 Volume"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := skuAudio(filepath.Join(dir, "none.json")); got.CallControls != nil || got.CallMute != "" {
		t.Fatalf("no sku.json: %+v", got)
	}
	said := logged(t)
	r, err := parseUCM(t, append(slices.Clone(fajitaArgs), "--sku", sku)...)
	if err != nil {
		t.Fatal(err)
	}
	r.Tool = &profileTool{values: map[string]string{"CapturePCM/Mic/Voice Call": "hw:O6T,1"}}
	r.Mixer = &fakeMixer{ctl: map[string]ucm.Control{"CDC_IF TX7 MUX": {Values: "DEC7"}, "ADC4 Volume": {Values: "16"}}}
	r.Rec, r.State = nil, filepath.Join(dir, "audiod-ucm.json")
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	if got, want := callMics(r), "call microphone: Mic on plughw:O6T,1"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
	if err := r.SetCalls(nil); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"active", "ended"} {
		if err := r.Call(ui.TelCall{ID: "c1", State: s}); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"phone-audiod: call start: Voice Call [Earpiece Mic], microphone plughw:O6T,1; 'CDC_IF TX7 MUX'=DEC7, 'ADC4 Volume'=16",
		"phone-audiod: call end: Voice Call [Earpiece Mic], then HiFi [Speaker]; 'CDC_IF TX7 MUX'=DEC7, 'ADC4 Volume'=16",
	}
	got := lines(said)
	for i := range got {
		if _, l, ok := strings.Cut(got[i], " phone-audiod: "); ok {
			got[i] = "phone-audiod: " + l
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("logged\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}

	r, _ = parseUCM(t, fajitaArgs...)
	r.Tool, r.State = &profileTool{}, ""
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	if got, want := callMics(r), "call microphone: Mic not held (no CapturePCM in the profile)"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}

// micTool is profileTool running the 6T's Voice Call Mic sequences on
// the card's mixer as alsa-lib does: 'ADC MUX7' ZERO, which is no item of
// that control, sets its item 0, DMIC (report 019b's mixer).
type micTool struct {
	profileTool
	mixer *fakeMixer
}

func (f *micTool) Run(cmds []string) error {
	put := func(ctl, v string) {
		f.mixer.mu.Lock()
		defer f.mixer.mu.Unlock()
		f.mixer.ctl[ctl] = ucm.Control{Values: v}
	}
	for i := 0; i+2 < len(cmds); i += 3 {
		switch cmds[i+1] + " " + cmds[i+2] {
		case "_enadev Mic":
			put("ADC MUX7", "AMIC")
			put("AMIC MUX7", "ADC4")
		case "_disdev Mic":
			put("ADC MUX7", "DMIC")
			put("AMIC MUX7", "ZERO")
		}
	}
	return f.profileTool.Run(cmds)
}

// Mute in a modem call on the 6T, on the earpiece and on the speaker:
// with the board's audio.call_mute (DEC7's gain) the microphone stays in
// the set-up and its way through the codec as the call started ('ADC
// MUX7'=AMIC, 'AMIC MUX7'=ADC4), the gain at its floor while muted and
// back after; the log says each, and the call's end names the set-up
// the call was in. Before, mute left Mic out, whose sequence switched the
// muxes to DMIC and ZERO under the running call: the far end heard a
// tone, then nothing, and nothing after unmuting (report 019b §4.1).
func TestModemCallMuteKeepsTheMic(t *testing.T) {
	dir := t.TempDir()
	sku := filepath.Join(dir, "sku.json")
	if err := os.WriteFile(sku, []byte(`{"id": "oneplus-fajita", "audio": {"card": "hw:0", "call_controls": ["ADC MUX7", "AMIC MUX7", "DEC7 Volume"], "call_mute": "DEC7 Volume"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	said := logged(t)
	r, err := parseUCM(t, append(slices.Clone(fajitaArgs), "--sku", sku)...)
	if err != nil {
		t.Fatal(err)
	}
	const dec = "DEC7 Volume"
	mixer := &fakeMixer{ctl: map[string]ucm.Control{
		"ADC MUX7": {Values: "DMIC"}, "AMIC MUX7": {Values: "ZERO"},
		dec: {Min: 0, Max: 124, Count: 1, Values: "75", DB: true, MinDB: -8400, MaxDB: 4000, Mute: true},
	}}
	tool := &micTool{profileTool: profileTool{values: map[string]string{"CapturePCM/Mic/Voice Call": "hw:O6T,1"}}, mixer: mixer}
	r.Tool, r.Mixer, r.Rec, r.State = tool, mixer, nil, filepath.Join(dir, "audiod-ucm.json")
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	if err := r.SetCalls(nil); err != nil {
		t.Fatal(err)
	}
	tool.take()
	mixer.take()

	// is checks what alsaucm ran and the mixer was set to since the last
	// step, the set-up's devices and the microphone's way and gain.
	is := func(step string, runs, devices, sets []string, gain string) {
		t.Helper()
		v := func(ctl string) string {
			s, _ := mixer.Value(ctl)
			return s
		}
		got, set, s := tool.take(), mixer.take(), r.Setup()
		if !slices.Equal(got, runs) || !slices.Equal(s.Devices, devices) || !slices.Equal(set, sets) ||
			v("ADC MUX7") != "AMIC" || v("AMIC MUX7") != "ADC4" || v(dec) != gain {
			t.Fatalf("%s: alsaucm ran %q (want %q), the card in %s %q (want %q), the mixer set %q (want %q); "+
				"'ADC MUX7'=%s, 'AMIC MUX7'=%s (want AMIC, ADC4), '%s'=%s (want %s)",
				step, got, runs, s.Verb, s.Devices, devices, set, sets, v("ADC MUX7"), v("AMIC MUX7"), dec, v(dec), gain)
		}
	}
	in := ui.TelCall{ID: "c1", Dir: "in", State: "active"}
	call := func(muted bool) {
		t.Helper()
		in.Muted = muted
		if err := r.Call(in); err != nil {
			t.Fatal(err)
		}
	}
	const (
		hifi = "set|_verb|HiFi|set|_enadev|Speaker"
		ear  = "set|_verb|Voice Call|set|_enadev|Earpiece|set|_enadev|Mic"
		spk  = "set|_verb|Voice Call|set|_enadev|Speaker1|set|_enadev|Mic"
	)
	earpiece, speaker := []string{"Earpiece", "Mic"}, []string{"Speaker1", "Mic"}

	call(false)
	is("answered", []string{hifi + "|" + ear}, earpiece, nil, "75")
	call(true)
	is("muted", nil, earpiece, []string{dec + " 0"}, "0")
	call(false)
	is("unmuted", nil, earpiece, []string{dec + " 75"}, "75")
	if err := r.SetRoute(ui.RouteSpeaker); err != nil {
		t.Fatal(err)
	}
	is("the speaker", []string{ear + "|set|_enadev|Speaker1|set|_disdev|Earpiece"}, speaker, nil, "75")
	call(true)
	is("the speaker, muted", nil, speaker, []string{dec + " 0"}, "0")
	call(false)
	is("the speaker, unmuted", nil, speaker, []string{dec + " 75"}, "75")
	in.State = "ended"
	call(false)
	is("ended", []string{spk + "|" + hifi}, []string{"Speaker"}, nil, "75")

	const uplink = "; 'ADC MUX7'=AMIC, 'AMIC MUX7'=ADC4, 'DEC7 Volume'=75"
	want := []string{
		"phone-audiod: call start: Voice Call [Earpiece Mic], microphone plughw:O6T,1" + uplink,
		"phone-audiod: call mute: 'DEC7 Volume' at its floor 0 (75 before)",
		"phone-audiod: call mute off: 'DEC7 Volume' back to 75",
		"phone-audiod: call mute: 'DEC7 Volume' at its floor 0 (75 before)",
		"phone-audiod: call mute off: 'DEC7 Volume' back to 75",
		"phone-audiod: call end: Voice Call [Speaker1 Mic], then HiFi [Speaker]" + uplink,
	}
	got := lines(said)
	for i := range got {
		if _, l, ok := strings.Cut(got[i], " phone-audiod: "); ok {
			got[i] = "phone-audiod: " + l
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("logged\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if got, want := callMics(r), "call microphone: Mic on plughw:O6T,1; muted by 'DEC7 Volume' at its floor"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}

// On the 6T, whose Voice Call profile names the earpiece's volume control
// (PlaybackVolume "RX0 Digital Volume") and none for the speaker, the
// Shell's call volume reaches the control during a call on the earpiece
// only: not before the call, not on the speaker (the control gets its
// value back), not after; the outputs say so, and the speakerphone tells
// the Shell where the call went. Before, audiod put the call category's
// volume in the mixer, which a cellular call's voice does not go through.
func TestCallVolumeOnTheCard(t *testing.T) {
	r, err := parseUCM(t, fajitaArgs...)
	if err != nil {
		t.Fatal(err)
	}
	const rx0 = "RX0 Digital Volume"
	mixer := &fakeMixer{ctl: map[string]ucm.Control{
		rx0: {Min: -84, Max: 40, Count: 1, Values: "0", DB: true, MinDB: -8400, MaxDB: 4000, Mute: true},
	}}
	r.Tool = &profileTool{values: map[string]string{"PlaybackVolume/Earpiece/Voice Call": rx0}}
	r.Mixer, r.State = mixer, filepath.Join(t.TempDir(), "audiod-ucm.json")
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	if err := r.SetCalls(nil); err != nil {
		t.Fatal(err)
	}
	if got, want := callVolumes(r), `call volume: earpiece on "RX0 Digital Volume"; no PlaybackVolume in the profile for speaker (calls there keep its volume)`; got != want {
		t.Fatalf("log %q, want %q", got, want)
	}
	o, m, _ := newTestOutputs(&nullSink{}, r)
	var seen views
	o.changed = seen.add
	d := &daemon{m: m, out: &nullSink{}, router: r, modemVoice: true, rec: &recordings{}, outs: o}
	if v := o.View(); !slices.Equal(v.CallVolume, []string{route.Earpiece}) {
		t.Fatalf("call volume on %q", v.CallVolume)
	}
	call := func(method, params string) {
		t.Helper()
		if _, err := d.handle(method, json.RawMessage(params)); err != nil {
			t.Fatal(err)
		}
	}
	mixVol := m.Volume(audio.Call)

	call(svc.AudioVolume, `{"category":"call","level":0.5,"output":"earpiece"}`)
	call(svc.AudioVolume, `{"category":"call","level":0.3,"output":"speaker"}`)
	if got := mixer.take(); got != nil {
		t.Fatalf("set before the call: %q", got)
	}
	if err := r.Call(ui.TelCall{ID: "c1", State: "active"}); err != nil {
		t.Fatal(err)
	}
	if got, want := mixer.take(), []string{rx0 + " -12"}; !slices.Equal(got, want) {
		t.Fatalf("the call: %q, want %q", got, want)
	}
	call(svc.AudioVolume, `{"category":"call","level":0.8,"output":"earpiece"}`)
	if got, want := mixer.take(), []string{rx0 + " -5"}; !slices.Equal(got, want) {
		t.Fatalf("a volume key: %q, want %q", got, want)
	}
	call(svc.AudioRoute, `{"route":"speaker"}`)
	if got, want := mixer.take(), []string{rx0 + " 0"}; !slices.Equal(got, want) {
		t.Fatalf("the speaker: %q, want %q", got, want)
	}
	if v := seen.got[len(seen.got)-1]; v.ModemCall != route.Speaker {
		t.Fatalf("the Shell was told the call is on %q", v.ModemCall)
	}
	call(svc.AudioRoute, `{"route":"earpiece"}`)
	if got, want := mixer.take(), []string{rx0 + " -5"}; !slices.Equal(got, want) {
		t.Fatalf("the earpiece again: %q, want %q", got, want)
	}
	if v := seen.got[len(seen.got)-1]; v.ModemCall != route.Earpiece {
		t.Fatalf("the Shell was told the call is on %q", v.ModemCall)
	}
	if err := r.Call(ui.TelCall{ID: "c1", State: "ended"}); err != nil {
		t.Fatal(err)
	}
	call(svc.AudioVolume, `{"category":"call","level":0.2,"output":"earpiece"}`)
	if got, want := mixer.take(), []string{rx0 + " 0"}; !slices.Equal(got, want) {
		t.Fatalf("after the call: %q, want %q", got, want)
	}
	if v := m.Volume(audio.Call); v != mixVol {
		t.Fatalf("the mixer's call volume %v, was %v", v, mixVol)
	}
}

// A board whose profile names no call volume control: the outputs name
// none (the Shell's keys set the ring volume) and nothing is set.
func TestNoCallVolume(t *testing.T) {
	r, err := parseUCM(t, fajitaArgs...)
	if err != nil {
		t.Fatal(err)
	}
	mixer := &fakeMixer{ctl: map[string]ucm.Control{}}
	r.Tool, r.Mixer, r.State = &profileTool{}, mixer, ""
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	if err := r.SetCalls([]ui.TelCall{{ID: "c1", State: "active"}}); err != nil {
		t.Fatal(err)
	}
	o, m, _ := newTestOutputs(&nullSink{}, r)
	d := &daemon{m: m, out: &nullSink{}, router: r, modemVoice: true, rec: &recordings{}, outs: o}
	if _, err := d.handle(svc.AudioVolume, json.RawMessage(`{"category":"call","level":0.5,"output":"earpiece"}`)); err != nil {
		t.Fatal(err)
	}
	if v := o.View(); v.CallVolume != nil || mixer.take() != nil {
		t.Fatalf("call volume on %q, set %q", v.CallVolume, mixer.sets)
	}
	if got, want := callVolumes(r), "call volume: none; no PlaybackVolume in the profile for earpiece, speaker (calls there keep its volume)"; got != want {
		t.Fatalf("log %q, want %q", got, want)
	}
}

// A VoIP call's volume (the chat sample's call: its sound goes through
// the mixer) is the mixer's call category, kept for each output as the
// Shell sets it: the earpiece's while the app's call sounds there, the
// speaker's with the speakerphone, a USB device's once media, and so the
// call, goes to it. The outputs name the call's output in call_volume
// only while the call sounds, and tell the Shell when that starts and
// stops. Without an app's call (the Shell's own call sounds) and while a
// cellular call holds the card the mixer keeps the default. Before, the
// mixer's call volume stayed the default and call_volume never named
// the VoIP call's output.
func TestVoIPCallVolume(t *testing.T) {
	r, err := parseUCM(t, fajitaArgs...)
	if err != nil {
		t.Fatal(err)
	}
	r.Tool, r.Mixer, r.State = &profileTool{}, &fakeMixer{ctl: map[string]ucm.Control{}}, ""
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	if err := r.SetCalls(nil); err != nil {
		t.Fatal(err)
	}
	o, m, _ := newTestOutputs(&nullSink{}, r)
	o.sim = true
	var seen views
	o.changed = seen.add
	d := &daemon{m: m, out: &nullSink{}, router: r, modemVoice: true, rec: &recordings{}, outs: o}
	call := func(method, params string) any {
		t.Helper()
		res, err := d.handle(method, json.RawMessage(params))
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	// is ticks, then checks the mixer's call volume, call_volume and what
	// the Shell was told last.
	is := func(step string, modem bool, vol float64, want ...string) {
		t.Helper()
		o.targets(m.Top(), modem)
		var told []string
		seen.mu.Lock()
		if n := len(seen.got); n > 0 {
			told = seen.got[n-1].CallVolume
		}
		seen.mu.Unlock()
		if got, v := m.Volume(audio.Call), o.View(); got != vol || !slices.Equal(v.CallVolume, want) || !slices.Equal(told, want) {
			t.Fatalf("%s: the mixer's call volume %v (want %v), call_volume %q (want %q), the Shell told %q", step, got, vol, v.CallVolume, want, told)
		}
	}
	def := audio.DefaultVolume(audio.Call)

	call(svc.AudioVolume, `{"category":"call","level":0.5,"output":"earpiece"}`)
	call(svc.AudioVolume, `{"category":"call","level":0.3,"output":"speaker"}`)
	call(svc.AudioVolume, `{"category":"call","level":0.6,"output":"usb:dac"}`)
	is("no call", false, def)
	voice, _ := m.Play("system", "voice", audio.Call, audio.SystemTones["voice"]())
	is("the Shell's own call sound", false, def)
	_, _ = m.Control(voice.ID, "stop")

	res := call(svc.AudioOpen, `{"app":"com.example.chat","name":"Call: the other party","category":"call","dir":"play"}`).(wire.Files)
	defer res.Files[0].Close()
	is("the chat sample's call", false, 0.5, route.Earpiece)
	call(svc.AudioVolume, `{"category":"call","level":0.7,"output":"earpiece"}`)
	if v := m.Volume(audio.Call); v != 0.7 {
		t.Fatalf("a volume key in the call: the mixer's call volume %v", v)
	}
	call(svc.AudioRoute, `{"route":"speaker"}`)
	is("the speakerphone", false, 0.3, route.Speaker)
	call(svc.AudioRoute, `{"route":"earpiece"}`)
	is("the earpiece again", false, 0.7, route.Earpiece)
	call(svc.AudioOutputSim, `{"op":"plug","id":"usb:dac","kind":"usb","name":"DAC"}`)
	is("a USB DAC", false, 0.6, "usb:dac")
	call(svc.AudioOutputSim, `{"op":"unplug","id":"usb:dac"}`)
	is("the DAC gone", false, 0.7, route.Earpiece)
	is("a cellular call holds the card", true, def)
	is("the cellular call over", false, 0.7, route.Earpiece)
	call(svc.AudioControl, `{"id":"`+res.Result.(audio.Stream).ID+`","op":"stop"}`)
	is("the call over", false, def)
}

// On the 6T a VoIP call (the chat sample's: its sound in the mixer) plays
// where the call policy says, as a cellular call does: the profile's HiFi
// has no earpiece, so while the app's call stream is in the mixer the card
// is in the call set-up of the call's output and the mixer plays to its
// PCM: Voice Call's Earpiece with the Mic, Speaker1 with the speakerphone;
// a USB headset takes the call and the card goes back to media's; a
// cellular call holds the card (its mute and its volume on the card's
// control count) and gives it back; the end of the call's stream is media
// again. The card's control never takes a VoIP call's volume, which is the
// mixer's. The Shell's own call sound moves nothing. Before, the card
// stayed in HiFi + Speaker: the earpiece's call on the speaker.
func TestVoIPRoute(t *testing.T) {
	r, err := parseUCM(t, fajitaArgs...)
	if err != nil {
		t.Fatal(err)
	}
	const rx0 = "RX0 Digital Volume"
	mixer := &fakeMixer{ctl: map[string]ucm.Control{
		rx0: {Min: -84, Max: 40, Count: 1, Values: "0", DB: true, MinDB: -8400, MaxDB: 4000, Mute: true},
	}}
	tool := &profileTool{values: map[string]string{"PlaybackVolume/Earpiece/Voice Call": rx0}}
	r.Tool, r.Mixer, r.State = tool, mixer, filepath.Join(t.TempDir(), "audiod-ucm.json")
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	if err := r.SetCalls(nil); err != nil {
		t.Fatal(err)
	}
	tool.take()
	o, m, _ := newTestOutputs(&nullSink{}, r)
	o.sim = true
	d := &daemon{m: m, out: &nullSink{}, router: r, modemVoice: true, rec: &recordings{}, outs: o}
	call := func(method, params string) any {
		t.Helper()
		res, err := d.handle(method, json.RawMessage(params))
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	// is ticks, then checks what alsaucm ran since the last step, the
	// card's set-up and the PCM the mixer plays to.
	is := func(step string, runs []string, verb string, devices []string, pcm string) {
		t.Helper()
		o.targets(m.Top(), r.InCall())
		got, s := tool.take(), r.Setup()
		if !slices.Equal(got, runs) || s.Verb != verb || !slices.Equal(s.Devices, devices) || r.PCM() != pcm {
			t.Fatalf("%s: alsaucm ran %q (want %q), the card in %s %q (want %s %q), the mixer on %q (want %q)",
				step, got, runs, s.Verb, s.Devices, verb, devices, r.PCM(), pcm)
		}
	}
	const (
		hifi = "set|_verb|HiFi|set|_enadev|Speaker"
		ear  = "set|_verb|Voice Call|set|_enadev|Earpiece|set|_enadev|Mic"
		spk  = "set|_verb|Voice Call|set|_enadev|Speaker1|set|_enadev|Mic"
	)
	media, earpiece := []string{"Speaker"}, []string{"Earpiece", "Mic"}

	call(svc.AudioVolume, `{"category":"call","level":0.5,"output":"earpiece"}`)
	is("no call", nil, "HiFi", media, "")
	voice, _ := m.Play("system", "voice", audio.Call, audio.SystemTones["voice"]())
	is("the Shell's own call sound", nil, "HiFi", media, "")
	_, _ = m.Control(voice.ID, "stop")

	res := call(svc.AudioOpen, `{"app":"com.example.chat","name":"Call: the other party","category":"call","dir":"play"}`).(wire.Files)
	defer res.Files[0].Close()
	is("the chat sample's call", []string{hifi + "|" + ear}, "Voice Call", earpiece, "plughw:0,0")
	is("the next tick", nil, "Voice Call", earpiece, "plughw:0,0")
	if got, v := mixer.take(), m.Volume(audio.Call); got != nil || v != 0.5 {
		t.Fatalf("the VoIP call on the earpiece: the card's control set %q (want none), the mixer's call volume %v (want 0.5)", got, v)
	}

	call(svc.AudioRoute, `{"route":"speaker"}`)
	is("the speakerphone", []string{ear + "|set|_enadev|Speaker1|set|_disdev|Earpiece"}, "Voice Call", []string{"Speaker1", "Mic"}, "plughw:0,2")
	call(svc.AudioRoute, `{"route":"earpiece"}`)
	is("the earpiece again", []string{spk + "|set|_enadev|Earpiece|set|_disdev|Speaker1"}, "Voice Call", earpiece, "plughw:0,0")

	call(svc.AudioOutputSim, `{"op":"plug","id":"usb:1","kind":"usb","name":"Jabra Evolve2","mic":true}`)
	is("a USB headset", []string{ear + "|" + hifi}, "HiFi", media, "")
	if v := o.View(); v.Call != "usb:1" || v.CallMic != "usb:1" {
		t.Fatalf("the VoIP call on %q with the microphone %q, want the USB headset's", v.Call, v.CallMic)
	}
	call(svc.AudioOutputSim, `{"op":"unplug","id":"usb:1"}`)
	is("the headset gone", []string{hifi + "|" + ear}, "Voice Call", earpiece, "plughw:0,0")

	if err := r.Call(ui.TelCall{ID: "c1", State: "active", Muted: true}); err != nil {
		t.Fatal(err)
	}
	is("a cellular call holds the card, muted", []string{ear + "|set|_disdev|Mic"}, "Voice Call", []string{"Earpiece"}, "plughw:0,0")
	if got, want := mixer.take(), []string{rx0 + " -12"}; !slices.Equal(got, want) {
		t.Fatalf("the cellular call: the card's control set %q, want %q", got, want)
	}
	if err := r.Call(ui.TelCall{ID: "c1", State: "ended"}); err != nil {
		t.Fatal(err)
	}
	is("the cellular call over", []string{"set|_verb|Voice Call|set|_enadev|Earpiece|set|_enadev|Mic"}, "Voice Call", earpiece, "plughw:0,0")
	if got, want := mixer.take(), []string{rx0 + " 0"}; !slices.Equal(got, want) || m.Volume(audio.Call) != 0.5 {
		t.Fatalf("after the cellular call: the card's control set %q (want %q), the mixer's call volume %v (want 0.5)", got, want, m.Volume(audio.Call))
	}

	call(svc.AudioControl, `{"id":"`+res.Result.(audio.Stream).ID+`","op":"stop"}`)
	is("the VoIP call over", []string{ear + "|" + hifi}, "HiFi", media, "")
	if got := mixer.take(); got != nil {
		t.Fatalf("after the VoIP call: the card's control set %q", got)
	}
}

func TestSilence(t *testing.T) {
	s := &silence{}
	buf := []float64{1, 2, 3}
	if !s.Fill(buf) || buf[0] != 0 || buf[2] != 0 || s.Pos() != 3 || s.Len() != 0 {
		t.Fatalf("%v %d", buf, s.Pos())
	}
}
