package audiod

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/tts"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// fakePico is a Pico engine playing in m whose helper is the shell script
// body, with empty files for American English's and Spanish voices.
func fakePico(t *testing.T, m *audio.Mixer, body string) *tts.Pico {
	t.Helper()
	dir := t.TempDir()
	helper := filepath.Join(dir, tts.PicoHelper)
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"en-US_ta.bin", "en-US_lh0_sg.bin", "es-ES_ta.bin", "es-ES_zl0_sg.bin"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := newPico(helper, dir, m)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// speaks writes 2 s of the helper's voice: "y\n" over and over, a level far
// above silence.
const speaks = "cat >/dev/null; yes | head -c 64000"

// Pico says the lines where the image has it, the simulated engine where
// not; with --sim-speech the simulated engine does until speech.sim
// switches to Pico, and back. The log says which.
func TestSpeechEngine(t *testing.T) {
	m := audio.NewMixer()
	pico := fakePico(t, m, speaks)
	for _, c := range []struct {
		pico *tts.Pico
		sim  bool
		want string
	}{{pico, false, enginePico}, {nil, false, engineSimulated}, {pico, true, engineSimulated}, {nil, true, engineSimulated}} {
		if st := newSpeech(c.pico, c.sim).service().State(); st.Engine != c.want || st.Simulated != (c.want == engineSimulated) {
			t.Errorf("Pico %v, --sim-speech %v: %+v, want %s", c.pico != nil, c.sim, st, c.want)
		}
	}
	s := newSpeech(pico, true)
	if st, err := s.sim("", enginePico); err != nil || st.State().Engine != enginePico || s.service() != st {
		t.Fatalf("speech.sim to Pico: %v", err)
	}
	if st, err := s.sim(tts.FaultFail, ""); err != nil || st.State().Engine != engineSimulated || s.service() != st {
		t.Fatalf("speech.sim back: %v", err)
	}
	if err := s.service().Say("Wi-Fi", "en", true); !errors.Is(err, tts.ErrSimulated) {
		t.Fatalf("the fault set with the switch back: %v", err)
	}
	for _, c := range []struct {
		pico *tts.Pico
		why  error
		sim  bool
		want string
	}{
		{pico, nil, false, "speech: SVOX Pico, voices en-US es-ES"},
		{pico, nil, true, "speech: simulated (--sim-speech; speech.sim switches to SVOX Pico, voices en-US es-ES)"},
		{nil, errors.New("no helper"), false, "speech: simulated, no voice (no Pico: no helper)"},
		{nil, errors.New("no helper"), true, "speech: simulated, no voice (--sim-speech; no Pico: no helper)"},
	} {
		if got := speechSays(c.pico, c.why, c.sim); got != c.want {
			t.Errorf("logged %q, want %q", got, c.want)
		}
	}
	if _, err := newPico(filepath.Join(t.TempDir(), tts.PicoHelper), t.TempDir(), m); err == nil {
		t.Error("Pico without its helper")
	}
}

// A line plays in the mixer in the speech category: it ducks music as a
// notification sound does, the balance takes it to one side, the mixer
// counts its sound; speech.stop takes it out at once.
func TestSpeechPlays(t *testing.T) {
	m := audio.NewMixer()
	d := &daemon{m: m, rec: &recordings{}, speech: newSpeech(fakePico(t, m, speaks), false)}
	music, err := source("demo:dawn")
	if err != nil {
		t.Fatal(err)
	}
	song, _ := m.Play("com.phone.music", "dawn", audio.Media, music)
	if _, err := d.handle(svc.SpeechSay, json.RawMessage(`{"text":"Wi-Fi","lang":"en","interrupt":true}`)); err != nil {
		t.Fatal(err)
	}
	stream := func(id string) (audio.Stream, bool) {
		st := m.State()
		i := slices.IndexFunc(st, func(s audio.Stream) bool { return s.ID == id || id == "" && s.Name == "speech" })
		if i < 0 {
			return audio.Stream{}, false
		}
		return st[i], true
	}
	voice, ok := stream("")
	if !ok || voice.App != "system" || voice.Category != audio.Speech || voice.State != ui.PlayPlaying {
		t.Fatalf("the voice in the mixer: %+v", m.State())
	}
	if s, _ := stream(song.ID); !s.Ducked {
		t.Fatalf("music under the voice: %+v", s)
	}
	_, _ = m.Control(song.ID, ui.OpStop)
	m.SetChannels(false, -1)
	out := make([]int16, audio.Frame*audio.Channels)
	m.Mix(out)
	var left, right int
	for i := 0; i < len(out); i += 2 {
		left, right = max(left, abs(int(out[i]))), max(right, abs(int(out[i+1])))
	}
	if left < 1000 || right != 0 {
		t.Fatalf("balance all left: left peaks at %d, right at %d", left, right)
	}
	if voice, _ = stream(voice.ID); voice.HeardMS < 10 {
		t.Fatalf("%d ms of the voice heard", voice.HeardMS)
	}
	start := time.Now()
	if _, err := d.handle(svc.SpeechStop, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := stream(voice.ID); ok || time.Since(start) > 100*time.Millisecond {
		t.Fatalf("the voice still plays %s after speech.stop: %v", time.Since(start), ok)
	}
	if st := d.speech.service().State(); st.Speaking || st.Engine != enginePico || len(st.Said) != 1 {
		t.Fatalf("%+v", st)
	}
}

// The voice has a volume of its own: notifications at 0 (a phone turned
// all the way down) leave it heard at its default, audio.volume sets it,
// never below ui.MinSpeechVolume.
func TestSpeechVolume(t *testing.T) {
	m := audio.NewMixer()
	d := &daemon{m: m, rec: &recordings{}, speech: newSpeech(fakePico(t, m, speaks), false)}
	set := func(category string, level float64) {
		t.Helper()
		if _, err := d.handle(svc.AudioVolume, json.RawMessage(fmt.Sprintf(`{"category":%q,"level":%v}`, category, level))); err != nil {
			t.Fatal(err)
		}
	}
	set(audio.Notify, 0)
	if _, err := d.handle(svc.SpeechSay, json.RawMessage(`{"text":"Wi-Fi","lang":"en","interrupt":true}`)); err != nil {
		t.Fatal(err)
	}
	out := make([]int16, audio.Frame*audio.Channels)
	peak := func() int {
		m.Mix(out)
		p := 0
		for _, x := range out {
			p = max(p, abs(int(x)))
		}
		return p
	}
	// The helper's samples are "y\n", 2681 a sample. The first frame holds
	// the voice's onset, where the resampler's filter overshoots it.
	peak()
	for _, c := range []struct {
		set, want float64
	}{{-1, 0.7}, {0.4, 0.4}, {0, ui.MinSpeechVolume}, {1, 1}} {
		if c.set >= 0 {
			set(audio.Speech, c.set)
		}
		if got := peak(); math.Abs(float64(got)/2681-c.want) > 0.02 {
			t.Errorf("speech at %v: peaks at %d, want about %.0f", c.set, got, 2681*c.want)
		}
	}
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// A helper that fails before its voice fails the line: speech.say answers
// its last words and speech.state lists the line failed; a language with
// no voice is refused the same way.
func TestSpeechFails(t *testing.T) {
	m := audio.NewMixer()
	d := &daemon{m: m, rec: &recordings{}, speech: newSpeech(fakePico(t, m, "echo 'phone-tts-pico: cannot load the voice (-40)' >&2; exit 2"), false)}
	if _, err := d.handle(svc.SpeechSay, json.RawMessage(`{"text":"Wi-Fi","lang":"en","interrupt":true}`)); err == nil || !strings.Contains(err.Error(), "cannot load the voice") {
		t.Fatalf("a line the helper fails: %v", err)
	}
	if _, err := d.handle(svc.SpeechSay, json.RawMessage(`{"text":"Wi-Fi","lang":"zh-Hans","interrupt":true}`)); err == nil || !strings.Contains(err.Error(), tts.ErrNoVoice.Error()) {
		t.Fatalf("a Chinese line: %v", err)
	}
	if st := d.speech.service().State(); len(st.Failed) != 2 || len(st.Said) != 0 || len(m.State()) != 0 {
		t.Fatalf("%+v; streams %+v", st, m.State())
	}
}
