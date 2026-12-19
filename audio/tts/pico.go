package tts

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/audio"
)

// Where an install prefix has Pico: the helper that makes the voice
// (audio/tts/pico) in lib/phone/bin, the voices where libttspico's
// packages put them.
const (
	PicoHelper   = "phone-tts-pico"
	PicoVoiceDir = "share/pico/lang"
)

// picoVoices are Pico's voices of the system's languages (Android's
// external/svox, pico/lang): each a text analysis and a speaker.
var picoVoices = map[string][2]string{
	"en-GB": {"en-GB_ta.bin", "en-GB_kh0_sg.bin"},
	"en-US": {"en-US_ta.bin", "en-US_lh0_sg.bin"},
	"es-ES": {"es-ES_ta.bin", "es-ES_zl0_sg.bin"},
}

// ErrNoVoice answers a line in a language the engine has no voice of.
var ErrNoVoice = errors.New("no voice for the language")

const (
	// picoRate is the helper's voice: 16 kHz mono signed 16-bit
	// little-endian; picoUp times as many samples are the mixer's.
	picoRate = 16000
	picoUp   = audio.Rate / picoRate
	// picoStart is how long a line waits for its first sound: past
	// EngineWait the Service counts the engine stuck, past this the line
	// fails and the engine is free again.
	picoStart = EngineWait + time.Second
	// picoSilence: samples within it of zero (-72 dBFS) are silence, as
	// audio.RingSource takes them.
	picoSilence = 8.0 / 32768
	// picoReach is how far the filter that brings the voice to the
	// mixer's rate reaches, in the helper's samples each way.
	picoReach = 8
)

// picoFilter is the windowed sinc (Blackman, cut at the voice's 8 kHz)
// that makes the samples the mixer has between each two of the voice's:
// picoFilter[ph-1][d+picoReach-1] weighs the voice's sample j+d for the
// mixer's sample picoUp*j+ph.
var picoFilter = func() (f [picoUp - 1][2 * picoReach]float64) {
	reach := float64(picoUp * picoReach)
	for ph := 1; ph < picoUp; ph++ {
		for d := 1 - picoReach; d <= picoReach; d++ {
			k := float64(ph - picoUp*d)
			x := math.Pi * k / picoUp
			w := 0.42 + 0.5*math.Cos(math.Pi*k/reach) + 0.08*math.Cos(2*math.Pi*k/reach)
			f[ph-1][d+picoReach-1] = math.Sin(x) / x * w
		}
	}
	return f
}()

// Pico is the engine with SVOX Pico's voices of English and Spanish
// (Apache-2.0). Each line is a process of the helper of its own, whose
// voice is given to the mixer as it comes: the line starts once its first
// sentence is made, and Say returns then. Stop kills the process and ends
// the voice at once.
type Pico struct {
	helper string
	dir    string
	voices []string
	play   func(audio.Source) (stop func(), err error)
	start  time.Duration
	// Log gets what goes wrong in a line that started.
	Log func(format string, args ...any)

	mu  sync.Mutex
	cur *picoLine
}

// NewPico is the engine of helper with the voices in dir, or why there is
// none. play starts a line's voice in the mixer and returns what stops it.
func NewPico(helper, dir string, play func(audio.Source) (stop func(), err error)) (*Pico, error) {
	if fi, err := os.Stat(helper); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
		return nil, fmt.Errorf("%s is not a program", helper)
	}
	p := &Pico{helper: helper, dir: dir, play: play, start: picoStart}
	for _, v := range slices.Sorted(maps.Keys(picoVoices)) {
		if regular(filepath.Join(dir, picoVoices[v][0])) && regular(filepath.Join(dir, picoVoices[v][1])) {
			p.voices = append(p.voices, v)
		}
	}
	if len(p.voices) == 0 {
		return nil, fmt.Errorf("no Pico voice in %s", dir)
	}
	return p, nil
}

func regular(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

func (*Pico) Name() string { return "pico" }

// Voices are the voices it found.
func (p *Pico) Voices() []string { return p.voices }

// voice is lang's: British English for en-GB, else American, or the other
// where one is missing; Spain's Spanish for any Spanish.
func (p *Pico) voice(lang string) (string, bool) {
	base, region, _ := strings.Cut(lang, "-")
	var want []string
	switch strings.ToLower(base) {
	case "en":
		want = []string{"en-US", "en-GB"}
		if strings.EqualFold(region, "GB") {
			want = []string{"en-GB", "en-US"}
		}
	case "es":
		want = []string{"es-ES"}
	}
	for _, v := range want {
		if slices.Contains(p.voices, v) {
			return v, true
		}
	}
	return "", false
}

func (p *Pico) Say(text, lang string) (time.Duration, error) { return p.SayLength(text, lang, nil) }

// SayLength cuts the line before and starts text. Until the helper has
// made all of it the length is a guess, at least what it has made; length
// gets the real one when it has.
func (p *Pico) SayLength(text, lang string, length func(time.Duration)) (time.Duration, error) {
	p.Stop()
	v, ok := p.voice(lang)
	if !ok {
		return 0, fmt.Errorf("%w: %q", ErrNoVoice, lang)
	}
	start := time.Now()
	cmd := exec.Command(p.helper, filepath.Join(p.dir, picoVoices[v][0]), filepath.Join(p.dir, picoVoices[v][1]))
	cmd.Stdin = strings.NewReader(text)
	l := &picoLine{cmd: cmd, voice: &picoVoice{}, sound: make(chan struct{}), done: make(chan struct{})}
	l.voice.halt = l.halt
	cmd.Stderr = &l.stderr
	pcm, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	p.mu.Lock()
	p.cur = l
	p.mu.Unlock()
	go l.read(pcm)

	t := time.NewTimer(p.start)
	defer t.Stop()
	select {
	case <-l.sound:
	case <-l.done:
	case <-t.C:
		l.halt()
		return 0, fmt.Errorf("pico: no voice within %s", p.start)
	}
	select {
	case <-l.sound:
	default:
		if l.err != nil {
			return 0, l.err
		}
		return time.Since(start), nil
	}
	given := time.Now()
	stop, err := p.play(l.voice)
	if err != nil {
		l.halt()
		return 0, err
	}
	l.mu.Lock()
	l.stop = stop
	l.mu.Unlock()
	d, all := l.voice.span(start, given)
	if all {
		<-l.done
		p.stoppedEarly(v, l)
		return d, nil
	}
	go func() {
		<-l.done
		p.stoppedEarly(v, l)
		if d, _ := l.voice.span(start, given); length != nil && !l.halted() {
			length(d)
		}
	}()
	return max(d, given.Sub(start)+Duration(text)), nil
}

// stoppedEarly logs a helper that failed once l's voice had started.
func (p *Pico) stoppedEarly(voice string, l *picoLine) {
	if l.err != nil && p.Log != nil {
		p.Log("tts: pico: %s: the voice stopped early: %v", voice, l.err)
	}
}

func (p *Pico) Stop() {
	p.mu.Lock()
	l := p.cur
	p.cur = nil
	p.mu.Unlock()
	if l != nil {
		l.end()
	}
}

// picoLine is a line being said: its helper and its voice. sound is closed
// at the first samples, done once the helper has ended, err set.
type picoLine struct {
	cmd    *exec.Cmd
	voice  *picoVoice
	sound  chan struct{}
	done   chan struct{}
	err    error
	stderr tail

	mu  sync.Mutex
	cut bool
	// stop ends the voice in the mixer, once it plays.
	stop func()
}

// read takes the voice from the helper until it ends.
func (l *picoLine) read(pcm io.Reader) {
	b := make([]byte, 4096)
	odd, heard := 0, false
	for {
		n, err := pcm.Read(b[odd:])
		n += odd
		if k := n &^ 1; k > 0 {
			l.voice.add(b[:k])
			if !heard {
				heard = true
				close(l.sound)
			}
		}
		odd = copy(b, b[n&^1:n])
		if err != nil {
			break
		}
	}
	if err := l.cmd.Wait(); err != nil && !l.halted() {
		why := l.stderr.String()
		if why == "" {
			why = err.Error()
		}
		l.err = fmt.Errorf("pico: %s", why)
	}
	l.voice.finish()
	close(l.done)
}

func (l *picoLine) halted() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cut
}

// halt ends the helper and the voice's samples, leaving the mixer alone:
// the mixer's own release calls it.
func (l *picoLine) halt() {
	l.mu.Lock()
	l.cut = true
	l.mu.Unlock()
	l.voice.cut()
	_ = l.cmd.Process.Kill()
}

// end halts the line and takes its voice out of the mixer.
func (l *picoLine) end() {
	l.halt()
	l.mu.Lock()
	stop := l.stop
	l.stop = nil
	l.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// picoVoice is a line's voice as the mixer reads it (an audio.Source):
// the helper's samples brought to the mixer's rate, silence while the
// helper is behind.
type picoVoice struct {
	mu sync.Mutex
	// in holds the helper's samples from base on, total of them so far,
	// all once ended; next is the mixer's sample to make.
	in    []int16
	base  int
	total int
	ended bool
	next  int
	// pos counts the samples read, stall the silences among them, heard
	// those that were sound; first is when the first was read.
	pos, stall, heard int
	first             time.Time
	stopped           bool
	halt              func()
}

func (v *picoVoice) add(b []byte) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for i := 0; i+1 < len(b); i += 2 {
		v.in = append(v.in, int16(binary.LittleEndian.Uint16(b[i:])))
	}
	v.total += len(b) / 2
}

func (v *picoVoice) finish() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ended = true
}

func (v *picoVoice) cut() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.stopped = true
}

// span is how long the voice takes from start: until it was first read
// (or given to the mixer, before), then all of its samples and silences;
// all says whether the helper has made all of it.
func (v *picoVoice) span(start, given time.Time) (d time.Duration, all bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	from := given
	if !v.first.IsZero() {
		from = v.first
	}
	return from.Sub(start) + time.Duration(picoUp*v.total+v.stall)*time.Second/audio.Rate, v.ended
}

func (v *picoVoice) Fill(buf []float64) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.stopped {
		clear(buf)
		return false
	}
	if v.first.IsZero() {
		v.first = time.Now()
	}
	for i := range buf {
		j, ph := v.next/picoUp, v.next%picoUp
		switch {
		case v.ended && j >= v.total:
			clear(buf[i:])
			return false
		case !v.ended && j+picoReach >= v.total:
			buf[i] = 0
			v.stall++
		default:
			buf[i] = v.sample(j, ph)
			v.next++
			if math.Abs(buf[i]) > picoSilence {
				v.heard++
			}
		}
		v.pos++
	}
	if j := v.next/picoUp - picoReach; j-v.base > picoRate {
		v.in = slices.Clone(v.in[j-v.base:])
		v.base = j
	}
	return true
}

// sample is the mixer's sample picoUp*j+ph.
func (v *picoVoice) sample(j, ph int) float64 {
	if ph == 0 {
		return v.at(j)
	}
	var y float64
	for d := 1 - picoReach; d <= picoReach; d++ {
		y += v.at(j+d) * picoFilter[ph-1][d+picoReach-1]
	}
	return y
}

// at is the helper's sample n, 0 before the first and past the last.
func (v *picoVoice) at(n int) float64 {
	if n < v.base || n >= v.total {
		return 0
	}
	return float64(v.in[n-v.base]) / 32768
}

func (v *picoVoice) Pos() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.pos
}

// Len is known once the helper has made all of it.
func (v *picoVoice) Len() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.ended {
		return 0
	}
	return picoUp*v.total + v.stall
}

// Heard is how many of the samples read were sound (audiod logs it).
func (v *picoVoice) Heard() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.heard
}

// Close is the mixer's, as it lets the voice go: the helper is ended if
// it is still at work.
func (v *picoVoice) Close() error {
	v.mu.Lock()
	v.stopped = true
	ended, halt := v.ended, v.halt
	v.mu.Unlock()
	if !ended && halt != nil {
		halt()
	}
	return nil
}

// tail keeps the end of what is written to it: a helper's last words.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if n := len(t.b) - 512; n > 0 {
		t.b = t.b[n:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.b))
}
