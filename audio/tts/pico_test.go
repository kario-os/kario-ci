package tts

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
)

// listener plays what an engine gives it as the mixer would, a frame at a
// time, but four times as fast: got is all it read, stops how often the
// engine took a line away, ended is closed when the last line's voice has.
type listener struct {
	mu    sync.Mutex
	got   []float64
	srcs  []audio.Source
	stops int
	ended chan struct{}
}

func (l *listener) play(src audio.Source) (func(), error) {
	ended := make(chan struct{})
	l.mu.Lock()
	l.srcs, l.ended = append(l.srcs, src), ended
	l.mu.Unlock()
	var gone atomic.Bool
	go func() {
		defer close(ended)
		defer src.(io.Closer).Close()
		buf := make([]float64, audio.Frame)
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for ; !gone.Load(); <-tick.C {
			more := src.Fill(buf)
			l.mu.Lock()
			l.got = append(l.got, buf...)
			l.mu.Unlock()
			if !more {
				return
			}
		}
	}()
	return func() {
		gone.Store(true)
		l.mu.Lock()
		l.stops++
		l.mu.Unlock()
	}, nil
}

func (l *listener) last() (audio.Source, chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.srcs) == 0 {
		return nil, nil
	}
	return l.srcs[len(l.srcs)-1], l.ended
}

// fakePico is the engine of a helper that is the shell script body, with
// empty files for American English's and Spanish voices.
func fakePico(t *testing.T, body string, play func(audio.Source) (func(), error)) *Pico {
	t.Helper()
	dir := t.TempDir()
	helper := filepath.Join(dir, PicoHelper)
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"en-US", "es-ES"} {
		for _, f := range picoVoices[v] {
			if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	p, err := NewPico(helper, dir, play)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// speaks is a helper that writes 2 s of its 16 kHz voice at once: "y\n"
// over and over, a level far above silence.
const speaks = "cat >/dev/null; yes | head -c 64000"

// NewPico wants the helper and at least one voice; each language has its
// voice, British English and other Englishes the American one where there
// is no other, and Chinese none.
func TestPicoVoices(t *testing.T) {
	p := fakePico(t, speaks, (&listener{}).play)
	if got := strings.Join(p.Voices(), " "); got != "en-US es-ES" {
		t.Fatalf("voices %s", got)
	}
	// speech.state names them: Settings says which languages have none.
	if st := New(p).State(); strings.Join(st.Voices, " ") != "en-US es-ES" || st.Simulated {
		t.Errorf("the service's state %+v", st)
	}
	for lang, want := range map[string]string{"en": "en-US", "en-GB": "en-US", "EN-au": "en-US", "es": "es-ES", "es-MX": "es-ES",
		"zh-Hans": "", "zh-Hant": "", "fr": "", "": ""} {
		if got, _ := p.voice(lang); got != want {
			t.Errorf("voice of %q: %q, want %q", lang, got, want)
		}
	}
	p.voices = append(p.voices, "en-GB")
	if got, _ := p.voice("en-GB"); got != "en-GB" {
		t.Errorf("voice of en-GB with a British voice: %q", got)
	}
	dir := filepath.Dir(p.helper)
	if _, err := NewPico(filepath.Join(dir, "none"), dir, nil); err == nil {
		t.Error("a helper that is not there")
	}
	if _, err := NewPico(filepath.Join(dir, picoVoices["en-US"][0]), dir, nil); err == nil {
		t.Error("a helper that is not a program")
	}
	if _, err := NewPico(p.helper, t.TempDir(), nil); err == nil {
		t.Error("no voices")
	}
}

// A line in a language with no voice fails at once, before any helper
// starts.
func TestPicoNoVoice(t *testing.T) {
	l := &listener{}
	p := fakePico(t, speaks, l.play)
	for _, lang := range []string{"zh-Hans", "zh-Hant"} {
		if _, err := p.Say("Wi-Fi", lang); !errors.Is(err, ErrNoVoice) || !strings.Contains(err.Error(), lang) {
			t.Fatalf("%s: %v, want %v", lang, err, ErrNoVoice)
		}
	}
	if src, _ := l.last(); src != nil || p.cur != nil {
		t.Fatal("a line with no voice played")
	}
}

// The voice is brought up from the helper's 16 kHz to the mixer's 48 kHz:
// a 1 kHz tone stays the same tone at the same level, three samples for
// each of the helper's, and its length is known once the helper is done.
func TestPicoVoiceRate(t *testing.T) {
	const n = 1600
	b := make([]byte, 2*n)
	for i := range n {
		s := int16(16384 * math.Sin(2*math.Pi*1000*float64(i)/picoRate))
		b[2*i], b[2*i+1] = byte(s), byte(uint16(s)>>8)
	}
	v := &picoVoice{}
	v.add(b)
	if v.Len() != 0 {
		t.Fatalf("length %d before the helper is done", v.Len())
	}
	v.finish()
	var got []float64
	buf := make([]float64, audio.Frame)
	for v.Fill(buf) {
		got = append(got, buf...)
	}
	got = append(got, buf...)
	if v.Len() != picoUp*n || v.Pos() < picoUp*n || v.Heard() < picoUp*n*9/10 {
		t.Fatalf("length %d, read %d, heard %d; want %d", v.Len(), v.Pos(), v.Heard(), picoUp*n)
	}
	var worst float64
	for i := 100; i < picoUp*n-100; i++ {
		want := 0.5 * math.Sin(2*math.Pi*1000*float64(i)/audio.Rate)
		worst = max(worst, math.Abs(got[i]-want))
	}
	if worst > 0.01 {
		t.Fatalf("the tone is off by up to %.4f", worst)
	}
	for _, x := range got[picoUp*n:] {
		if x != 0 {
			t.Fatal("sound after the end")
		}
	}
}

// While the helper is behind the voice is silence, not an end: it goes on
// when more comes, and the silence counts in its length.
func TestPicoVoiceWaits(t *testing.T) {
	v := &picoVoice{}
	v.add(make([]byte, 2*100))
	buf := make([]float64, audio.Frame)
	if !v.Fill(buf) || v.stall == 0 {
		t.Fatalf("the voice ended or did not wait for more: stall %d", v.stall)
	}
	stall := v.stall
	v.add([]byte{0x00, 0x40})
	v.finish()
	for v.Fill(buf) {
	}
	if want := picoUp*101 + stall; v.Len() != want {
		t.Fatalf("length %d, want %d", v.Len(), want)
	}
}

// Say returns once the voice plays, with about how long it takes; Stop
// ends it within 100 ms: the mixer is told, the voice ends, the helper is
// killed.
func TestPicoStop(t *testing.T) {
	l := &listener{}
	p := fakePico(t, "cat >/dev/null; yes | head -c 6400; exec sleep 30", l.play)
	d, err := p.Say("Wi-Fi", "en")
	if err != nil {
		t.Fatal(err)
	}
	if d < 200*time.Millisecond {
		t.Fatalf("length %s", d)
	}
	line := p.cur
	_, ended := l.last()
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	p.Stop()
	for what, c := range map[string]chan struct{}{"the voice": ended, "the helper": line.done} {
		select {
		case <-c:
		case <-time.After(100*time.Millisecond - time.Since(start)):
			t.Fatalf("%s did not end within 100 ms of Stop", what)
		}
	}
	if l.stops != 1 || line.err != nil {
		t.Fatalf("stops %d, error %v", l.stops, line.err)
	}
}

// A helper that fails before its voice fails the line with its last
// words; one that fails after it is logged.
func TestPicoHelperFails(t *testing.T) {
	p := fakePico(t, "echo 'phone-tts-pico: cannot load the voice (-40)' >&2; exit 2", (&listener{}).play)
	if _, err := p.Say("Wi-Fi", "en"); err == nil || !strings.Contains(err.Error(), "cannot load the voice (-40)") {
		t.Fatalf("%v", err)
	}
	var mu sync.Mutex
	var logged string
	l := &listener{}
	p = fakePico(t, "cat >/dev/null; yes | head -c 3200; echo 'phone-tts-pico: out of memory' >&2; exit 1", l.play)
	p.Log = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		logged = fmt.Sprintf(format, args...)
	}
	if _, err := p.Say("Wi-Fi", "en"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the log of the helper's failure", 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(logged, "out of memory")
	})
}

// A helper that makes no sound holds its line for the engine's start at
// most: the service answers ErrStuck after its wait and reports stuck,
// then the line fails, the helper is killed, and the next line is said.
func TestPicoStuck(t *testing.T) {
	l := &listener{}
	ok := filepath.Join(t.TempDir(), "speak")
	p := fakePico(t, "if [ -e '"+ok+"' ]; then "+speaks+"; else exec sleep 30; fi", l.play)
	p.start = 600 * time.Millisecond
	s := New(p)
	s.wait = 200 * time.Millisecond
	start := time.Now()
	if err := s.Say("Wi-Fi", "en", true); !errors.Is(err, ErrStuck) {
		t.Fatalf("a line the helper holds: %v, want %v", err, ErrStuck)
	}
	if took := time.Since(start); took > s.wait+300*time.Millisecond {
		t.Fatalf("ErrStuck after %s", took)
	}
	if st := s.State(); !st.Stuck || st.Speaking {
		t.Fatalf("state while stuck: %+v", st)
	}
	p.mu.Lock()
	line := p.cur
	p.mu.Unlock()
	waitFor(t, "the held line failed", 2*time.Second, func() bool {
		st := s.State()
		return !st.Stuck && len(st.Failed) == 1 && strings.Contains(st.Failed[0].Error, "no voice within")
	})
	select {
	case <-line.done:
	case <-time.After(time.Second):
		t.Fatal("the helper of the failed line is still running")
	}
	if err := os.WriteFile(ok, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Say("Bluetooth", "en", true); err != nil {
		t.Fatal(err)
	}
	if st := s.State(); texts(st) != "Bluetooth" || !st.Speaking || st.Engine != "pico" || st.Simulated {
		t.Fatalf("after the stuck line: %+v", st)
	}
}

// Until the helper is done a line's length is a guess; once it is, the
// service gets the real one: how long it took to start plus the voice.
func TestPicoLength(t *testing.T) {
	var mu sync.Mutex
	var told []time.Duration
	p := fakePico(t, "cat >/dev/null; yes | head -c 16000; sleep 0.3; yes | head -c 16000", func(audio.Source) (func(), error) { return func() {}, nil })
	start := time.Now()
	d, err := p.SayLength("Wi-Fi", "en", func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		told = append(told, d)
	})
	given := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if d < Duration("Wi-Fi") {
		t.Fatalf("the guess %s is shorter than the usual length %s", d, Duration("Wi-Fi"))
	}
	waitFor(t, "the real length", 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(told) == 1
	})
	if want := given + time.Second; told[0] < want-100*time.Millisecond || told[0] > want+100*time.Millisecond {
		t.Fatalf("told %s, want about %s", told[0], want)
	}
}

// realPico is the engine of a built helper (make tts-pico) and installed
// voices (libttspico's): PHONE_TTS_PICO_HELPER and PHONE_TTS_PICO_VOICES
// name others. Without them the test is skipped, or fails where
// PHONE_TTS_PICO_REQUIRE is set.
func realPico(t *testing.T, play func(audio.Source) (func(), error)) *Pico {
	t.Helper()
	helper := cmp.Or(os.Getenv("PHONE_TTS_PICO_HELPER"), filepath.Join("..", "..", "build", "tts-pico", PicoHelper))
	voices := cmp.Or(os.Getenv("PHONE_TTS_PICO_VOICES"), "/usr/share/pico/lang")
	p, err := NewPico(helper, voices, play)
	if err != nil {
		if os.Getenv("PHONE_TTS_PICO_REQUIRE") != "" {
			t.Fatal(err)
		}
		t.Skipf("no Pico (make tts-pico; libttspico-data): %v", err)
	}
	return p
}

// Pico says a short English and a short Spanish line: sound, not silence,
// about as long as a person takes to say it, started well within the
// service's wait.
func TestPicoSpeaks(t *testing.T) {
	for _, c := range []struct{ lang, text string }{
		{"en", "Hello, this is Kario. The battery is at eighty percent."},
		{"es", "Hola, esto es Kario. La batería está al ochenta por ciento."},
	} {
		l := &listener{}
		p := realPico(t, l.play)
		start := time.Now()
		d, err := p.Say(c.text, c.lang)
		took := time.Since(start)
		if err != nil {
			t.Fatalf("%s: %v", c.lang, err)
		}
		src, ended := l.last()
		<-ended
		v := src.(*picoVoice)
		secs := float64(v.Len()-v.stall) / audio.Rate
		var sum float64
		for _, x := range l.got {
			sum += x * x
		}
		rms := math.Sqrt(sum / float64(len(l.got)))
		t.Logf("%s: started in %s, said in %.2f s (guessed %s, length %s), rms %.3f, %d%% sound", c.lang, took.Round(time.Millisecond), secs, Duration(c.text), d.Round(time.Millisecond), rms, 100*v.Heard()/max(1, v.Pos()))
		if took > EngineWait/2 {
			t.Errorf("%s: the voice took %s to start", c.lang, took)
		}
		if guess := Duration(c.text).Seconds(); secs < guess/3 || secs > 2*guess {
			t.Errorf("%s: %.2f s of voice for a line a person says in about %.1f s", c.lang, secs, guess)
		}
		if rms < 0.02 || v.Heard() < v.Pos()/3 {
			t.Errorf("%s: rms %.3f, %d of %d samples sound: silence", c.lang, rms, v.Heard(), v.Pos())
		}
	}
}

// Stop in the middle of a long line ends the voice and the helper within
// 100 ms; Say returned long before the helper had made the whole line.
func TestPicoStopsMidLine(t *testing.T) {
	l := &listener{}
	p := realPico(t, l.play)
	text := strings.Repeat("This sentence keeps the voice busy for a few seconds more. ", 60)
	if _, err := p.Say(text, "en"); err != nil {
		t.Fatal(err)
	}
	line := p.cur
	src, ended := l.last()
	v := src.(*picoVoice)
	v.mu.Lock()
	made := time.Duration(v.total) * time.Second / picoRate
	v.mu.Unlock()
	if guess := Duration(text); made >= guess/4 {
		t.Fatalf("the voice started once the helper had made %s of a line of about %s", made, guess)
	}
	time.Sleep(300 * time.Millisecond)
	start := time.Now()
	p.Stop()
	for what, c := range map[string]chan struct{}{"the voice": ended, "the helper": line.done} {
		select {
		case <-c:
		case <-time.After(100*time.Millisecond - time.Since(start)):
			t.Fatalf("%s did not end within 100 ms of Stop", what)
		}
	}
	if heard := v.Heard() * 1000 / audio.Rate; heard < 100 || l.stops != 1 {
		t.Fatalf("%d ms heard before Stop, stops %d", heard, l.stops)
	}
}

// The service with Pico: a Chinese line fails (the Shell then tells the
// user speech is not available), the next English line is said; a line
// that waits is said when the voice before it ends, not when the guess
// of its length would.
func TestPicoService(t *testing.T) {
	l := &listener{}
	s := New(realPico(t, l.play))
	if err := s.Say("Wi-Fi", "zh-Hans", true); !errors.Is(err, ErrNoVoice) {
		t.Fatalf("a Chinese line: %v, want %v", err, ErrNoVoice)
	}
	if err := s.Say("Wi-Fi is on.", "en", true); err != nil {
		t.Fatal(err)
	}
	if err := s.Say("Bluetooth está activado.", "es", false); err != nil {
		t.Fatal(err)
	}
	st := s.State()
	if st.Engine != "pico" || st.Simulated || !st.Speaking || texts(st) != "Wi-Fi is on." || len(st.Failed) != 1 || st.Failed[0].Lang != "zh-Hans" {
		t.Fatalf("%+v", st)
	}
	first, _ := l.last()
	waitFor(t, "the line that waited", 10*time.Second, func() bool { return texts(s.State()) == "Wi-Fi is on. | Bluetooth está activado." })
	said := s.State().Said
	voice := time.Duration(first.Len()) * time.Second / audio.Rate
	if gap := said[1].At.Sub(said[0].At); gap < voice-20*time.Millisecond || gap > voice+400*time.Millisecond {
		t.Fatalf("the second line started %s after the first, whose voice took %s (guessed %s)", gap, voice, Duration("Wi-Fi is on."))
	}
	waitFor(t, "the end of the second line", 10*time.Second, func() bool { return !s.State().Speaking })
}
