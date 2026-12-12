package voice

import (
	"fmt"
	"math"
	"testing"

	"github.com/kario-os/kario/audio"
)

// correlation of the decoded samples with the recorded ones.
func correlation(pcm, got []int16) float64 {
	var c, ea, eb float64
	for i := range pcm {
		a, b := float64(pcm[i]), float64(got[i])
		c, ea, eb = c+a*b, ea+a*a, eb+b*b
	}
	return c / math.Sqrt(ea*eb)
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

// The simulated microphone's take decodes the same however deep the
// caller's stack is. The transpiled decoder hands its locals' addresses on
// as uintptrs; where the goroutine's stack grew in the middle of a call,
// the decoded count was lost: a libopus assertion (a panic) at 12 of these
// 400 depths on the developer machine, silence when the stack moves at
// every call in opus-go (-d=maymorestack=runtime.mayMoreStackMove).
func TestDecodeWhateverTheStack(t *testing.T) {
	pcm := make([]int16, audio.Rate*3/10)
	var mic audio.Mic
	mic.Next(pcm)
	raw, err := Encode(pcm)
	if err != nil {
		t.Fatal(err)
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
				got, err := Decode(raw)
				switch {
				case err != nil:
					done <- fmt.Sprintf("%d: %v", frames, err)
				case len(got) != len(pcm):
					done <- fmt.Sprintf("%d: %d samples back", frames, len(got))
				case correlation(pcm, got) < 0.7:
					done <- fmt.Sprintf("%d: correlation %.2f", frames, correlation(pcm, got))
				default:
					done <- ""
				}
			})
		}()
		if why := <-done; why != "" {
			bad = append(bad, why)
		}
	}
	if len(bad) > 0 {
		t.Fatalf("decoded wrong below these many frames: %q", bad)
	}
}

func TestVoiceCodec(t *testing.T) {
	// Two seconds of a voiced, syllabic signal (as the simulated
	// microphone): a gliding pitch with harmonics, on and off three times
	// a second.
	pcm := make([]int16, 2*rate)
	for i := range pcm {
		x := float64(i) / rate
		f0 := 140 + 30*math.Sin(2*math.Pi*0.7*x)
		v := 0.0
		for h := 1; h <= 12; h++ {
			v += math.Sin(2*math.Pi*f0*float64(h)*x) / float64(h)
		}
		pcm[i] = int16(math.Max(0, math.Sin(2*math.Pi*3*x)) * v * 6000)
	}
	raw, err := Encode(pcm)
	if err != nil {
		t.Fatal(err)
	}
	if ratio := float64(2*len(pcm)) / float64(len(raw)); ratio < 40 {
		t.Fatalf("compressed only %.1f times (%d bytes)", ratio, len(raw))
	}
	got, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(pcm) {
		t.Fatalf("%d samples back for %d", len(got), len(pcm))
	}
	// Opus at this rate keeps the waveform well enough to correlate
	// sample by sample, which also shows the pre-skip is cut exactly (a
	// few samples off and the correlation drops).
	if r := correlation(pcm, got); r < 0.7 {
		t.Fatalf("waveform correlation %.3f", r)
	}
	if _, err := Decode([]byte("RIFF....WAVE")); err == nil {
		t.Fatal("a WAV taken for a voice message")
	}
}
