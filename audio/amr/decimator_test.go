package amr

import (
	"math"
	"slices"
	"testing"
)

func sine(rate, hz, n int, amp float64) []int16 {
	pcm := make([]int16, n)
	for i := range pcm {
		pcm[i] = int16(math.Round(amp * math.Sin(2*math.Pi*float64(hz)*float64(i)/float64(rate))))
	}
	return pcm
}

func peak(s []int16) float64 {
	var p float64
	for _, v := range s {
		p = max(p, math.Abs(float64(v)))
	}
	return p
}

// 48 kHz down to 8: speech's band passes as it was, what 8 kHz cannot hold
// is gone rather than folded into it, and the sound is the same however
// it comes in pieces.
func TestDecimator(t *testing.T) {
	const in = 48000
	pass := newDecimator(in / Rate)
	out := append(pass.next(sine(in, 1000, in, 10000)), pass.flush()...)
	if want := (in + 96 + 5) / 6; len(out) != want {
		t.Fatalf("%d samples at 8 kHz, want %d", len(out), want)
	}
	if p := peak(out[100 : len(out)-100]); p < 9900 || p > 10100 {
		t.Errorf("1 kHz at 10000 came out at %.0f", p)
	}
	if p := peak(out[:4]); p > 100 {
		t.Errorf("the filter's delay is not silence: %.0f", p)
	}
	stop := newDecimator(in / Rate)
	if p := peak(stop.next(sine(in, 5000, in, 10000))[100:]); p > 100 {
		t.Errorf("5 kHz at 10000 folded in at %.0f", p)
	}
	whole := newDecimator(in / Rate)
	tone := sine(in, 700, 5000, 8000)
	want := append(whole.next(tone), whole.flush()...)
	pieces := newDecimator(in / Rate)
	var got []int16
	for _, n := range []int{7, 1000, 13, 1, 2979, 1000} {
		got = append(got, pieces.next(tone[:n])...)
		tone = tone[n:]
	}
	got = append(got, pieces.flush()...)
	if !slices.Equal(got, want) {
		t.Errorf("in pieces: %d samples, whole: %d, or they differ", len(got), len(want))
	}
	same := newDecimator(1)
	if s := sine(Rate, 700, 100, 8000); !slices.Equal(same.next(s), s) || same.flush() != nil {
		t.Error("8 kHz did not go as it was")
	}
}
