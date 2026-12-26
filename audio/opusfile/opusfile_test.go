package opusfile

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/voice"
)

func TestStreamsStereoOpus(t *testing.T) {
	o, err := Open("../testdata/tone520.opus")
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if ms := o.Len() * 1000 / audio.Rate; ms < 1450 || ms > 1550 {
		t.Fatalf("length %d ms, want 1.5 s", ms)
	}
	var all []float64
	buf := make([]float64, 960)
	for o.Fill(buf) {
		all = append(all, buf...)
		if len(all) > 3*audio.Rate {
			t.Fatal("does not end")
		}
	}
	if d := len(all) - o.Len(); d < 0 || d > len(buf) {
		t.Fatalf("played %d samples, the file has %d", len(all), o.Len())
	}
	mid := all[len(all)/4 : len(all)*3/4]
	cross, peak := 0, 0.0
	for i := 1; i < len(mid); i++ {
		if (mid[i-1] < 0) != (mid[i] < 0) {
			cross++
		}
		peak = math.Max(peak, math.Abs(mid[i]))
	}
	hz := float64(cross) / 2 / (float64(len(mid)) / audio.Rate)
	if math.Abs(hz-520) > 10 || peak < 0.05 {
		t.Fatalf("decoded %.0f Hz, peak %.2f", hz, peak)
	}
}

func TestRejectsOtherOgg(t *testing.T) {
	if _, err := Open("../testdata/tone440.mp3"); err == nil {
		t.Fatal("an MP3 opened as Opus")
	}
}

//go:noinline
func below(frames int, f func()) byte {
	var pad [64]byte
	if frames == 0 {
		f()
		return pad[0]
	}
	pad[frames%len(pad)] = byte(frames)
	return below(frames-1, f) + pad[(frames+1)%len(pad)]
}

// A file plays the same however deep the player's stack is and though the
// GC runs between two packets: the transpiled decoder loses a decode during
// which its goroutine's stack moves (audio/internal/opusdec), and a stack
// the GC shrank between two packets grows again in the next decode. The
// simulated microphone's take as a voice note (Opus's VoIP mode) reaches
// the decoder's SILK path, which the 520 Hz music file above does not.
func TestPlaysWhateverTheStack(t *testing.T) {
	pcm := make([]int16, audio.Rate*3/10)
	var mic audio.Mic
	mic.Next(pcm)
	raw, err := voice.Encode(pcm)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "note.opus")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	play := func() string {
		o, err := Open(path)
		if err != nil {
			return err.Error()
		}
		defer o.Close()
		got := make([]float64, len(pcm)+960)
		for n := 0; n < len(got); n += 960 {
			runtime.GC()
			if !o.Fill(got[n:min(len(got), n+960)]) {
				break
			}
		}
		var c, ea, eb float64
		for i, v := range pcm {
			a, b := float64(v)/32768, got[i]
			c, ea, eb = c+a*b, ea+a*a, eb+b*b
		}
		if o.Pos() != len(pcm) || c/math.Sqrt(ea*eb) < 0.7 {
			return fmt.Sprintf("%d samples back, correlation %.2f", o.Pos(), c/math.Sqrt(ea*eb))
		}
		return ""
	}
	var bad []string
	for frames := range 400 {
		done := make(chan string)
		go func() {
			defer func() {
				if p := recover(); p != nil {
					done <- fmt.Sprintf("%d: %v", frames, p)
				}
			}()
			below(frames, func() {
				if why := play(); why != "" {
					done <- fmt.Sprintf("%d: %s", frames, why)
					return
				}
				done <- ""
			})
		}()
		if why := <-done; why != "" {
			bad = append(bad, why)
		}
	}
	if len(bad) > 0 {
		t.Fatalf("played wrong below these many frames: %q", bad)
	}
}
