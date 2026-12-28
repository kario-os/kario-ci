package audiod

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/hifi"
	"github.com/kario-os/kario/audio/tts"
	"github.com/kario-os/kario/svc"
)

// deadSink is a sound device that cannot be opened.
type deadSink struct {
	err    error
	writes int
}

func (d *deadSink) Write([]int16) error { d.writes++; return d.err }
func (d *deadSink) Name() string        { return "alsa:plughw:0,0" }

func logged(t *testing.T) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	log.SetOutput(&b)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &b
}

func lines(b *bytes.Buffer) []string {
	return strings.FieldsFunc(b.String(), func(r rune) bool { return r == '\n' })
}

func ring(t *testing.T) *audio.RingBuf {
	t.Helper()
	f, err := audio.NewRingFile("test", audio.Rate*2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	r, err := audio.MapRing(f)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Without a sound device the clock goes on: recordings and playback move
// 20 ms a tick, as fast as the ticks come. audiod used to wait a second
// after each failed write, so on the 6T in the chroot (audiod on the
// unrouted earpiece PCM) music, voice messages, recordings and video ran
// 50 times too slow.
func TestFailingSinkKeepsTime(t *testing.T) {
	logged(t)
	m := audio.NewMixer()
	synth, err := audio.NewSynth(audio.DemoTracks()[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Play("com.phone.music", "demo", audio.Media, synth); err != nil {
		t.Fatal(err)
	}
	out := &deadSink{err: errors.New("aplay plughw:0,0 S16_LE 48000 2: audio open error: Invalid argument")}
	rec := &recordings{}
	rec.start("com.phone.recorder", "memo", ring(t))
	p := newPlayer(m, out, nil, rec)
	ticks, done := make(chan time.Time), make(chan struct{})
	go func() { p.run(ticks); close(done) }()
	deadline := time.After(5 * time.Second)
	for i := range 50 {
		select {
		case ticks <- time.Now():
		case <-deadline:
			t.Fatalf("tick %d: the loop waits for the sink that failed", i)
		}
	}
	close(ticks)
	<-done
	if got := rec.streams()[0].PosMS; got != 1000 {
		t.Errorf("the recording is at %d ms after 50 ticks, want 1000", got)
	}
	if got := m.State()[0].PosMS; got < 990 || got > 1000 {
		t.Errorf("the music is at %d ms after 50 ticks, want 1000", got)
	}
	if out.writes != 50 {
		t.Errorf("%d writes, want one a tick", out.writes)
	}
}

// standing is a card that says when it is closed; as with alsaSink,
// closing it when closed does nothing.
type standing struct {
	nullSink
	writes atomic.Int64
	open   bool
	closed chan struct{}
}

func (s *standing) Write([]int16) error { s.writes.Add(1); s.open = true; return nil }

func (s *standing) standBy() {
	if s.open {
		s.open = false
		s.closed <- struct{}{}
	}
}

// With nothing to play or record for 3 s of ticks the player closes the
// card and takes no more ticks: with the screen off audiod woke 50 times
// a second and aplay played silence. A request (a ringtone) wakes it.
func TestPlayerStandsBy(t *testing.T) {
	logged(t)
	m := audio.NewMixer()
	out := &standing{closed: make(chan struct{}, 1)}
	p := newPlayer(m, out, nil, &recordings{})
	d := &daemon{m: m, out: out, rec: p.rec, play: p}
	ticks, done := make(chan time.Time), make(chan struct{})
	go func() { p.run(ticks); close(done) }()
	defer func() { p.poke(); close(ticks); <-done }()
	deadline := time.After(10 * time.Second)
	take := func(n int) {
		t.Helper()
		for i := range n {
			select {
			case ticks <- time.Now():
			case <-deadline:
				t.Fatalf("tick %d of %d not taken", i, n)
			}
		}
	}
	take(standbyTicks)
	select {
	case <-out.closed:
	case <-deadline:
		t.Fatalf("the card is still open after %d ticks with nothing to play", standbyTicks)
	}
	select {
	case ticks <- time.Now():
		t.Fatal("standing by, the player took a tick")
	case <-time.After(50 * time.Millisecond):
	}
	ring, err := json.Marshal(playArgs{App: "system", Name: "ring", Category: audio.Ring, Source: "tone:ringtone"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.handle(svc.AudioPlay, ring); err != nil {
		t.Fatal(err)
	}
	before := out.writes.Load()
	take(standbyTicks + 1)
	if got := out.writes.Load() - before; got < int64(standbyTicks) {
		t.Errorf("%d writes in %d ticks of a ringtone", got, standbyTicks)
	}
	select {
	case <-out.closed:
		t.Error("the card was closed with a ringtone playing")
	default:
	}
}

// stalled is a card that takes nothing: its first write fails after
// holding the loop for a while, the others at once.
type stalled struct {
	deadSink
	now  *time.Time
	hold time.Duration
}

func (s *stalled) Write(pcm []int16) error {
	if s.writes == 0 {
		*s.now = s.now.Add(s.hold)
	}
	return s.deadSink.Write(pcm)
}

// The time a failing write held the loop is made up: recordings and
// playback are where the wall clock says.
func TestStalledSinkMadeUp(t *testing.T) {
	logged(t)
	m := audio.NewMixer()
	synth, err := audio.NewSynth(audio.DemoTracks()[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Play("com.phone.music", "demo", audio.Media, synth); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1e9, 0)
	out := &stalled{deadSink: deadSink{err: errors.New("aplay plughw:0,2 S16_LE 48000 2: the card took nothing for 2s")}, now: &now, hold: 300 * time.Millisecond}
	rec := &recordings{}
	rec.start("com.phone.recorder", "memo", ring(t))
	p := newPlayer(m, out, nil, rec)
	p.now = func() time.Time { return now }
	for range 50 {
		p.step()
	}
	if got := rec.streams()[0].PosMS; got != 1300 {
		t.Errorf("the recording is at %d ms after 50 ticks and a 300 ms stall, want 1300", got)
	}
	if got := m.State()[0].PosMS; got < 1290 || got > 1300 {
		t.Errorf("the music is at %d ms after 50 ticks and a 300 ms stall, want 1300", got)
	}
}

// A take (mic.take, the selftest's --sim-mic) is in the ring as the
// recording opens, the simulated microphone's first ms, and the ticks after
// add nothing: the recording is that long however long the case takes to
// stop it. The next recording runs on the clock again; a take is refused
// without --sim-mic and when the ring cannot hold it.
func TestMicTake(t *testing.T) {
	d := &daemon{m: audio.NewMixer(), rec: &recordings{}}
	take := func(ms int) error {
		_, err := d.handle(svc.AudioMicTake, json.RawMessage(fmt.Sprintf(`{"ms":%d}`, ms)))
		return err
	}
	if err := take(1500); err == nil {
		t.Fatal("a take without --sim-mic")
	}
	d.simMic = true
	if err := take(2500); err == nil {
		t.Fatal("a take of 2.5 s in a ring of 2 s")
	}
	if err := take(1500); err != nil {
		t.Fatal(err)
	}
	took := d.rec.start("com.example.chat", "voice", ring(t))
	r := ring(t)
	clocked := d.rec.start("com.example.chat", "call", r)
	if took.PosMS != 1500 || clocked.PosMS != 0 {
		t.Fatalf("as they open the take is at %d ms, the next recording at %d", took.PosMS, clocked.PosMS)
	}
	p := newPlayer(d.m, &nullSink{}, nil, d.rec)
	for range 50 {
		p.step()
	}
	got := map[string]int{}
	for _, s := range d.rec.streams() {
		got[s.ID] = s.PosMS
	}
	if got[took.ID] != 1500 || got[clocked.ID] != 1000 {
		t.Fatalf("after 50 ticks the take is at %d ms (want 1500), the next recording at %d (want 1000)", got[took.ID], got[clocked.ID])
	}
	if s, ok := d.rec.stop(took.ID); !ok || s.PosMS != 1500 {
		t.Fatalf("stopped: %+v %v", s, ok)
	}
	if n := r.Buffered(); n != audio.Rate {
		t.Fatalf("the next recording's ring holds %d frames, want %d", n, audio.Rate)
	}
}

// speech.sim (the selftest's --sim-speech) makes the simulated engine
// fail each line or hold it, and takes it away again; it is refused
// without --sim-speech, for a fault there is none of, and for Pico where
// there is none.
func TestSpeechSim(t *testing.T) {
	d := &daemon{m: audio.NewMixer(), rec: &recordings{}, speech: newSpeech(nil, false)}
	call := func(method, params string) error {
		_, err := d.handle(method, json.RawMessage(params))
		return err
	}
	if err := call(svc.SpeechSim, `{"fault":"fail"}`); err == nil {
		t.Fatal("speech.sim without --sim-speech")
	}
	d.speech = newSpeech(nil, true)
	if err := call(svc.SpeechSim, `{"fault":"hoarse"}`); err == nil {
		t.Fatal("a fault there is none of")
	}
	if err := call(svc.SpeechSim, `{"engine":"pico"}`); err == nil {
		t.Fatal("speech.sim switched to Pico with none")
	}
	if err := call(svc.SpeechSim, `{"engine":"espeak"}`); err == nil {
		t.Fatal("an engine there is none of")
	}
	if err := call(svc.SpeechSim, `{"fault":"fail"}`); err != nil {
		t.Fatal(err)
	}
	if err := call(svc.SpeechSay, `{"text":"Bluetooth","lang":"en","interrupt":true}`); err == nil || err.Error() != tts.ErrSimulated.Error() {
		t.Fatalf("speech.say with the engine failing: %v", err)
	}
	if err := call(svc.SpeechSim, `{"fault":""}`); err != nil {
		t.Fatal(err)
	}
	if err := call(svc.SpeechSay, `{"text":"Wi-Fi","lang":"en","interrupt":true}`); err != nil {
		t.Fatalf("speech.say with the fault taken away: %v", err)
	}
	if st := d.speech.service().State(); len(st.Failed) != 1 || st.Failed[0].Text != "Bluetooth" || len(st.Said) != 1 || st.Said[0].Text != "Wi-Fi" {
		t.Fatalf("%+v", st)
	}
}

// A take is the simulated microphone's first ms, sample for sample: the
// recording is the same in every run.
func TestMicTakeSamples(t *testing.T) {
	rec := &recordings{}
	if err := rec.setTake(1500); err != nil {
		t.Fatal(err)
	}
	r := ring(t)
	rec.start("com.example.chat", "voice", r)
	got := make([]int16, r.Cap())
	got = got[:r.Read(got)]
	want := make([]int16, audio.Rate*3/2)
	var mic audio.Mic
	mic.Next(want)
	if !slices.Equal(got, want) {
		t.Fatalf("the take is %d frames, want the microphone's first %d", len(got), len(want))
	}
}

// A failing sink is told once, again only when its reason changes, and
// its return once writes have gone through for a second: not when a new
// aplay takes a write before it fails. audio.state carries the reason.
func TestSinkFailureToldOnce(t *testing.T) {
	said := logged(t)
	out := &deadSink{err: errors.New("aplay plughw:0,0 S16_LE 48000 2: audio open error: Invalid argument")}
	p := newPlayer(audio.NewMixer(), out, nil, &recordings{})
	now := time.Unix(1e9, 0)
	p.now = func() time.Time { return now }
	tick := func(n int) {
		for range n {
			p.step()
			now = now.Add(20 * time.Millisecond)
		}
	}
	tick(250)
	if got := lines(said); len(got) != 1 || !strings.Contains(got[0], "phone-audiod: sink alsa:plughw:0,0: aplay plughw:0,0 S16_LE 48000 2: audio open error: Invalid argument: no sound") {
		t.Fatalf("5 s of a failing sink logged %q", got)
	}
	if got := p.sink.failure(); got != out.err.Error() {
		t.Fatalf("failure %q", got)
	}
	out.err = errors.New("aplay plughw:0,0 S16_LE 48000 2: Device or resource busy")
	tick(10)
	out.err = nil
	tick(1)
	out.err = errors.New("aplay plughw:0,0 S16_LE 48000 2: Device or resource busy")
	tick(1)
	if got := lines(said); len(got) != 2 || !strings.Contains(got[1], "busy") {
		t.Fatalf("a new reason and one write between failures logged %q", got)
	}
	out.err = nil
	tick(50)
	if p.sink.failure() == "" {
		t.Fatal("back after less than a second of writes")
	}
	tick(1)
	if got := lines(said); len(got) != 3 || !strings.HasSuffix(got[2], "phone-audiod: sink alsa:plughw:0,0 plays") || p.sink.failure() != "" {
		t.Fatalf("a second of writes: logged %q, failure %q", got, p.sink.failure())
	}
	tick(100)
	if got := lines(said); len(got) != 3 {
		t.Fatalf("a sink that plays logged %q", got)
	}
}

// fakeAplay puts an aplay that runs script on PATH; each run is a line
// of its arguments in the file it returns.
func fakeAplay(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	body := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> '%s'\n%s", runs, script)
	if err := os.WriteFile(filepath.Join(dir, "aplay"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return runs
}

func runsOf(t *testing.T, path string, want int) []string {
	t.Helper()
	var got []string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		raw, _ := os.ReadFile(path)
		if got = lines(bytes.NewBuffer(raw)); len(got) >= want {
			break
		}
	}
	return got
}

// A card aplay cannot open: the write fails with aplay's reason, and
// for retryAfter every write fails the same way at once, without
// another aplay; then one more.
func TestAlsaSinkRetries(t *testing.T) {
	runs := fakeAplay(t, "echo 'aplay: main:850: audio open error: Invalid argument' >&2\nexit 1\n")
	now := time.Unix(1e9, 0)
	s := &alsaSink{device: "plughw:0,2", base: "plughw:0,2", now: func() time.Time { return now }}
	pcm := make([]int16, audio.Channels*audio.Frame)
	var err error
	for deadline := time.Now().Add(5 * time.Second); err == nil && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		err = s.Write(pcm)
	}
	const want = "aplay plughw:0,2 S16_LE 48000 2: audio open error: Invalid argument"
	if err == nil || err.Error() != want {
		t.Fatalf("write: %v, want %s", err, want)
	}
	for range int(retryAfter/(20*time.Millisecond)) - 1 {
		now = now.Add(20 * time.Millisecond)
		if err := s.Write(pcm); err == nil || err.Error() != want {
			t.Fatalf("within %v: %v", retryAfter, err)
		}
	}
	if got := runsOf(t, runs, 1); len(got) != 1 || got[0] != "-q -t raw -f S16_LE -r 48000 -c 2 -D plughw:0,2 --buffer-time=200000" {
		t.Fatalf("aplay ran %q", got)
	}
	now = now.Add(20 * time.Millisecond)
	_ = s.Write(pcm)
	if got := runsOf(t, runs, 2); len(got) != 2 {
		t.Fatalf("after %v aplay ran %q, want once more", retryAfter, got)
	}
	s.stop()
}

// An aplay that takes nothing (waiting for a card another program
// holds) fails the write after stallAfter instead of holding the loop.
func TestAlsaSinkStall(t *testing.T) {
	fakeAplay(t, "exec sleep 30\n")
	s := &alsaSink{device: "plughw:0,2", base: "plughw:0,2"}
	pcm := make([]int16, audio.Channels*audio.Frame)
	start := time.Now()
	var err error
	for i := 0; i < 100 && err == nil; i++ {
		err = s.Write(pcm)
	}
	if err == nil || !strings.HasSuffix(err.Error(), "the card took nothing for 2s") {
		t.Fatalf("write: %v", err)
	}
	if d := time.Since(start); d > stallAfter+3*time.Second {
		t.Fatalf("the stalled card held the writes for %v", d)
	}
	if s.w != nil {
		t.Fatal("the stalled aplay is still there")
	}
}

// fussy is a card that takes the mixer's output, not a track's own
// set-up: Open refuses it from the start, or after a write that failed.
type fussy struct {
	nullSink
	err     error
	rawFail bool
}

func (f *fussy) Open(hifi.Plan) error { return f.err }

func (f *fussy) WriteRaw(hifi.Plan, []byte) error {
	if f.rawFail {
		f.err = fmt.Errorf("%w: aplay plughw:0,2 S16_LE 44100 2: Invalid argument", errNotTaken)
		return f.err
	}
	return nil
}

// Music alone on a card that does not take its format goes through the
// mixer at its own pace: the samples taken for the card are not lost to
// the mixer as well (the track used to run ahead), and the refusal is
// told once.
func TestSoloRefused(t *testing.T) {
	for _, out := range []*fussy{
		{err: fmt.Errorf("%w: aplay plughw:0,2 S16_LE 44100 2: Invalid argument", errNotTaken)},
		{rawFail: true},
	} {
		said := logged(t)
		m := audio.NewMixer()
		m.SetVolume(audio.Media, 1)
		s, err := hifi.Open(hifi.Spec{Path: wav(t, 44100, 44100*3), Media: "music:a.wav", Label: "WAV 16/44.1"}, hifi.Options{}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.Play("com.phone.music", "a", audio.Media, s); err != nil {
			t.Fatal(err)
		}
		p := newPlayer(m, out, nil, &recordings{})
		for range 50 {
			p.step()
		}
		// The mixer's resampler reads a little ahead of the 44.1 kHz track.
		if got := m.State()[0].PosMS; got < 980 || got > 1050 {
			t.Errorf("raw writes fail %v: the track is at %d ms after 50 ticks, want about 1000", out.rawFail, got)
		}
		if got := lines(said); len(got) != 1 || !strings.Contains(got[0], "not taken") {
			t.Errorf("raw writes fail %v: logged %q", out.rawFail, got)
		}
	}
}
