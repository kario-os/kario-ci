package audiod

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/tts"
)

// Speech engines by the names speech.sim takes.
const (
	engineSimulated = "simulated"
	enginePico      = "pico"
)

// speech is the speech service the screen reader talks to. With
// --sim-speech it is the simulated engine's at first, whose faults
// speech.sim sets, and speech.sim switches it to Pico's and back: the
// selftest's cases expect the simulated voice, which says every language.
type speech struct {
	mu  sync.Mutex
	cur *tts.Service
	// fault and services take speech.sim (--sim-speech).
	fault    *tts.Fault
	services map[string]*tts.Service
}

// newSpeech has Pico say the lines where there is one, else the simulated
// engine; sim is --sim-speech.
func newSpeech(pico *tts.Pico, sim bool) *speech {
	e := tts.Simulated{Log: log.Printf}
	if sim {
		e.Fault = &tts.Fault{}
	}
	s := &speech{fault: e.Fault, services: map[string]*tts.Service{engineSimulated: tts.New(e)}}
	s.cur = s.services[engineSimulated]
	if pico != nil {
		s.services[enginePico] = tts.New(pico)
		if !sim {
			s.cur = s.services[enginePico]
		}
	}
	return s
}

func (s *speech) service() *tts.Service {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur
}

// sim is speech.sim: the engine (simulated, the default, or pico) and the
// simulated engine's fault. The line the engine left says no more.
func (s *speech) sim(fault, engine string) (*tts.Service, error) {
	if s.fault == nil {
		return nil, errors.New("speech.sim: audiod runs without --sim-speech")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	to := s.services[cmp.Or(engine, engineSimulated)]
	switch {
	case to == nil && engine == enginePico:
		return nil, errors.New("speech.sim: phone-audiod has no Pico voice")
	case to == nil:
		return nil, fmt.Errorf("speech.sim: no engine %q (%s or %s)", engine, engineSimulated, enginePico)
	}
	if err := s.fault.Set(fault); err != nil {
		return nil, err
	}
	if to != s.cur {
		_ = s.cur.Stop()
		s.cur = to
	}
	return to, nil
}

// findPico is the Pico engine of the install prefix (lib/phone/bin's
// helper, the voices libttspico's packages install), its lines played in
// m; nil and why where there is none.
func findPico(m *audio.Mixer) (*tts.Pico, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	prefix := filepath.Dir(filepath.Dir(exe))
	return newPico(filepath.Join(prefix, "lib", "phone", "bin", tts.PicoHelper), filepath.Join(prefix, tts.PicoVoiceDir), m)
}

func newPico(helper, voices string, m *audio.Mixer) (*tts.Pico, error) {
	p, err := tts.NewPico(helper, voices, func(src audio.Source) (func(), error) { return playSpeech(m, src) })
	if err != nil {
		return nil, err
	}
	p.Log = log.Printf
	return p, nil
}

// playSpeech mixes a line's voice in the speech category: it ducks music as
// a notification sound does, at a volume of its own, on the outputs and
// channels every sound has.
func playSpeech(m *audio.Mixer, src audio.Source) (func(), error) {
	s, err := m.Play("system", "speech", audio.Speech, src)
	if err != nil {
		return nil, err
	}
	return func() { _, _ = m.Control(s.ID, "stop") }, nil
}

// speechSays is the log's line on the voice speech has.
func speechSays(pico *tts.Pico, why error, sim bool) string {
	switch {
	case pico != nil && sim:
		return fmt.Sprintf("speech: simulated (--sim-speech; speech.sim switches to SVOX Pico, voices %s)", strings.Join(pico.Voices(), " "))
	case pico != nil:
		return fmt.Sprintf("speech: SVOX Pico, voices %s", strings.Join(pico.Voices(), " "))
	case sim:
		return fmt.Sprintf("speech: simulated, no voice (--sim-speech; no Pico: %v)", why)
	}
	return fmt.Sprintf("speech: simulated, no voice (no Pico: %v)", why)
}
