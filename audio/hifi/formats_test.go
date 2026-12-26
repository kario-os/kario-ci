package hifi

import (
	"errors"
	"io"
	"math"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/audio/musicfile"
	"github.com/kario-os/kario/media/testmedia"
	"github.com/kario-os/kario/media/testmedia/testmediatest"
)

// toneShare is how much of x's power is at hz: 1 for a pure tone of it.
// It is summed over tenths of a second, whole periods of the clips'
// tones, so a codec that keeps the pitch but not the phase (AMR's CELP,
// HE-AAC v2's parametric stereo) or a clip looping a vector with a jump
// in phase still counts.
func toneShare(x []float64, rate, hz int) float64 {
	var at, total float64
	n := rate / 10
	for p := 0; p+n <= len(x); p += n {
		var re, im float64
		for i, v := range x[p : p+n] {
			a := 2 * math.Pi * float64(hz) * float64(i) / float64(rate)
			re += v * math.Cos(a)
			im += v * math.Sin(a)
			total += v * v
		}
		at += 2 * (re*re + im*im) / float64(n)
	}
	if total == 0 {
		return 0
	}
	return at / total
}

// TestPhoneFormats: the music player decodes each sound format phones play
// (media/testmedia's clips) to its tone, for its whole length: the
// patented lossy ones and MP3, Opus and FLAC in MP4 through FFmpeg
// (openLossy), at 48 kHz in stereo; MIDI through phone-midi (openMIDI).
// Before 2026-12-19 it played none of AAC, AMR, AC-3 and E-AC-3.
func TestPhoneFormats(t *testing.T) {
	dir, clips := testmediatest.For(t)
	for _, c := range clips {
		if c.IsVideo() {
			continue
		}
		t.Run(c.Name, func(t *testing.T) {
			if c.Audio == "midi" {
				useMIDI(t)
			}
			path := filepath.Join(dir, c.Name)
			info, err := musicfile.Probe(path)
			if err != nil {
				t.Fatal(err)
			}
			p, err := openPCM(path, info)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			f := p.Format()
			var all []int32
			buf := make([]int32, 4096*f.Channels)
			for {
				n, err := p.Read(buf)
				all = append(all, buf[:n]...)
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			frames := len(all) / f.Channels
			if sec := float64(frames) / float64(f.Rate); sec < testmedia.Seconds-0.2 || sec > testmedia.Seconds+0.2 {
				t.Fatalf("%.2f s decoded at %d Hz", sec, f.Rate)
			}
			mid := make([]float64, f.Rate)
			from := frames/2 - f.Rate/2
			for i := range mid {
				mid[i] = float64(all[(from+i)*f.Channels]) / (1 << 31)
			}
			least := 0.7
			switch c.Audio {
			case "amr_nb", "amr_wb":
				least = 0.5 // speech codecs: a third of a pure tone's power comes out as noise
			case "midi":
				least = midiLeast
			}
			if s := toneShare(mid, f.Rate, c.Hz); s < least {
				t.Fatalf("%.2f of the sound is the %d Hz tone", s, c.Hz)
			}
		})
	}
}
