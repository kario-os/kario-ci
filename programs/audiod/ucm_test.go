package audiod

import (
	"encoding/json"
	"errors"
	"flag"
	"net"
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

func (f *fakeMixer) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.sets
	f.sets = nil
	return r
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

func TestSilence(t *testing.T) {
	s := &silence{}
	buf := []float64{1, 2, 3}
	if !s.Fill(buf) || buf[0] != 0 || buf[2] != 0 || s.Pos() != 3 || s.Len() != 0 {
		t.Fatalf("%v %d", buf, s.Pos())
	}
}
