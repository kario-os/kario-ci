package hifi

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/musicfile"
	"github.com/kario-os/kario/audio/voice"
)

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

// The hi-fi player's Opus decoder gives the same samples however deep the
// player's stack is and though the GC runs between two reads (its decoder
// runs on its own goroutine, audio/internal/opusdec), and after a seek.
func TestOpusWhateverTheStack(t *testing.T) {
	if raceEnabled {
		t.Skip("voice.Encode: opus-go's encoder stops at -race's pointer checks (checkptr)")
	}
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
	info, err := musicfile.Probe(path)
	if err != nil {
		t.Fatal(err)
	}
	read := func(seek int64) ([]int32, error) {
		p, err := openPCM(path, info)
		if err != nil {
			return nil, err
		}
		defer p.Close()
		if seek > 0 {
			if err := p.SeekFrame(seek); err != nil {
				return nil, err
			}
		}
		var all []int32
		buf := make([]int32, 960)
		for {
			runtime.GC()
			n, err := p.Read(buf)
			all = append(all, buf[:n]...)
			if errors.Is(err, io.EOF) {
				return all, nil
			}
			if err != nil {
				return nil, err
			}
		}
	}
	want, err := read(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(want) != len(pcm) {
		t.Fatalf("%d frames, the note has %d", len(want), len(pcm))
	}
	var bad []string
	for frames := range 100 {
		done := make(chan string)
		go func() {
			defer func() {
				if p := recover(); p != nil {
					done <- fmt.Sprintf("%d: %v", frames, p)
				}
			}()
			below(frames, func() {
				seek := int64(frames % 3 * 4800)
				got, err := read(seek)
				switch {
				case err != nil:
					done <- fmt.Sprintf("%d: %v", frames, err)
				case len(got) != len(want)-int(seek):
					done <- fmt.Sprintf("%d: %d frames after %d", frames, len(got), seek)
				default:
					for i, v := range got {
						if v != want[int(seek)+i] {
							done <- fmt.Sprintf("%d: frame %d differs after a seek to %d", frames, i, seek)
							return
						}
					}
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
