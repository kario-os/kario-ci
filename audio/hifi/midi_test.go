package hifi

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/audio/musicfile"
	"github.com/kario-os/kario/media/testmedia"
)

// useMIDI points MIDI at the phone-midi make midi builds, or at
// $PHONE_MIDI: t skips without one, unless PHONE_MIDI_REQUIRE is set (the
// proofs that built it).
func useMIDI(t *testing.T) {
	t.Helper()
	p := os.Getenv("PHONE_MIDI")
	if p == "" {
		p, _ = filepath.Abs(filepath.Join("..", "..", "build", "midi", "phone-midi"))
	}
	if _, err := os.Stat(p); err != nil {
		if os.Getenv("PHONE_MIDI_REQUIRE") != "" {
			t.Fatalf("no phone-midi at %s (make midi)", p)
		}
		t.Skipf("no phone-midi at %s (make midi)", p)
	}
	old := MIDI
	MIDI = p
	t.Cleanup(func() { MIDI = old })
}

// midiClip writes the test media's MIDI clip and probes it.
func midiClip(t *testing.T) (string, musicfile.Info) {
	t.Helper()
	return midiFile(t, "tone.mid", testmedia.MIDITone())
}

// midiFile writes b as name and probes it.
func midiFile(t *testing.T, name string, b []byte) (string, musicfile.Info) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := musicfile.Probe(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, info
}

// readAll reads p to its end.
func readAll(t *testing.T, p PCM) []int32 {
	t.Helper()
	var all []int32
	buf := make([]int32, 4096*p.Format().Channels)
	for {
		n, err := p.Read(buf)
		all = append(all, buf[:n]...)
		if errors.Is(err, io.EOF) {
			return all
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// midiLeast is how much of the MIDI clip's middle second must be its
// 440 Hz: the bank's ocarina is a sampled instrument, not a sine.
const midiLeast = 0.6

// The music player has phone-midi synthesize a MIDI file (the test
// media's clip: one held A4) through the decoders' launcher: 44.1 kHz
// stereo, its whole length, the middle second mostly its 440 Hz; a seek
// starts the synthesizer again there. Before 2026-12-21 the player
// refused MIDI.
func TestMIDI(t *testing.T) {
	useMIDI(t)
	path, info := midiClip(t)
	p, err := openPCM(path, info)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	heldA4(t, p)
	if err := p.SeekFrame(2 * 44100); err != nil {
		t.Fatal(err)
	}
	rest := len(readAll(t, p)) / 2
	if sec := float64(rest) / 44100; sec < testmedia.Seconds-2-0.2 || sec > testmedia.Seconds-2+0.05 {
		t.Fatalf("%.2f s after a seek to 2 s", sec)
	}
}

// heldA4 reads p, a held A4 Seconds long, to its end: 44.1 kHz stereo,
// 16-bit, the middle second mostly its 440 Hz.
func heldA4(t *testing.T, p PCM) {
	t.Helper()
	if f := p.Format(); f != (Format{Rate: 44100, Channels: 2, Bits: 16}) {
		t.Fatalf("format %v", f)
	}
	all := readAll(t, p)
	frames := len(all) / 2
	if sec := float64(frames) / 44100; sec < testmedia.Seconds-0.2 || sec > testmedia.Seconds+0.05 {
		t.Fatalf("%.2f s synthesized", sec)
	}
	mid := make([]float64, 44100)
	from := frames/2 - 22050
	var peak float64
	for i := range mid {
		mid[i] = float64(all[(from+i)*2]) / (1 << 31)
		peak = max(peak, mid[i], -mid[i])
		if all[(from+i)*2]&0xffff != 0 {
			t.Fatalf("a sample not 16-bit: %#x", all[(from+i)*2])
		}
	}
	s := toneShare(mid, 44100, 440)
	t.Logf("the middle second: %.3f of it 440 Hz, peak %.3f", s, peak)
	if s < midiLeast || peak < 0.05 {
		t.Fatalf("%.2f of the sound is the 440 Hz tone, peak %.3f", s, peak)
	}
}

// The music player has phone-midi synthesize the ringtone clips (RTTTL,
// iMelody and OTA, on EAS's square lead) and the Mobile XMF one packed
// with zlib, each a held A4 in its format's terms, as it does a MIDI
// file. Before 2026-12-21 it refused them.
func TestRingtones(t *testing.T) {
	useMIDI(t)
	for name, b := range map[string][]byte{
		"tone.rtttl": testmedia.RTTTLTone(), "tone.imy": testmedia.IMelodyTone(),
		"tone.ota": testmedia.OTATone(), "tone.mxmf": testmedia.PackedXMFTone(),
	} {
		t.Run(name, func(t *testing.T) {
			path, info := midiFile(t, name, b)
			p, err := openPCM(path, info)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			heldA4(t, p)
		})
	}
}

// Without phone-midi on the device a MIDI file does not open, and says
// so.
func TestMIDIWithoutSynth(t *testing.T) {
	old := MIDI
	MIDI = filepath.Join(t.TempDir(), "phone-midi")
	defer func() { MIDI = old }()
	path, info := midiClip(t)
	if p, err := openPCM(path, info); !errors.Is(err, ErrNoSynth) {
		if p != nil {
			p.Close()
		}
		t.Fatalf("opened: %v", err)
	}
}

// A looping stream (a ringtone) starts its track over at its end: the
// mixer has more than the track's length from it, the position back near
// the start. Before 2026-12-21 a stream ended with its track.
func TestStreamLoop(t *testing.T) {
	useMIDI(t)
	path, _ := midiClip(t)
	s, err := Open(Spec{Path: path}, Options{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Loop = true
	l, r := make([]float64, MixRate/10), make([]float64, MixRate/10)
	var heard float64
	for range (testmedia.Seconds*2 + 1) * 10 {
		if !s.FillStereo(l, r) {
			t.Fatalf("the stream ended at %d of %d", s.Pos(), s.Len())
		}
		for _, v := range l {
			heard = max(heard, v, -v)
		}
	}
	if pos := s.Pos(); pos <= 0 || pos >= 2*MixRate {
		t.Fatalf("at %d after %d s of a %d s track, want back near its start", pos, testmedia.Seconds*2+1, testmedia.Seconds)
	}
	if heard < 0.05 || s.Err() != nil {
		t.Fatalf("peak %.3f, %v", heard, s.Err())
	}
}
