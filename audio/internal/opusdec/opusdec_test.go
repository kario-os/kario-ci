package opusdec

import (
	"fmt"
	"math"
	"runtime"
	"slices"
	"testing"
	"unsafe"

	"github.com/kazzmir/opus-go/opus"
)

const rate = 48000

// A stream is what the encoder made of a second of sound in one setting.
type stream struct {
	name    string
	ch      int
	frame   int
	packets [][]byte
}

// mode is the coding mode of a packet, by its TOC byte (RFC 6716 §3.1).
func mode(p []byte) string {
	switch c := p[0] >> 3; {
	case c < 12:
		return "SILK"
	case c < 16:
		return "hybrid"
	}
	return "CELT"
}

// streams encodes speech-like and music-like sound in the settings that
// give every Opus mode, mono and stereo, short and long frames.
func streams(t *testing.T) []stream {
	const voip, music, lowDelay = 2048, 2049, 2051
	settings := []struct {
		app, ch, bitrate, frame int
	}{
		{voip, 1, 12000, 960}, {voip, 1, 12000, 2880}, {voip, 1, 24000, 960},
		{music, 1, 32000, 960}, {music, 2, 128000, 960}, {music, 2, 64000, 480},
		{lowDelay, 2, 96000, 120}, {voip, 2, 20000, 1920},
	}
	var out []stream
	for _, s := range settings {
		enc, err := opus.NewEncoder(rate, s.ch, s.app)
		if err != nil {
			t.Fatal(err)
		}
		if err := enc.SetBitrate(s.bitrate); err != nil {
			t.Fatal(err)
		}
		pcm := make([]int16, s.frame*s.ch)
		pkt := make([]byte, 1275)
		var got [][]byte
		for i := 0; i < rate; i += s.frame {
			for j := range s.frame {
				x := float64(i+j) / rate
				f0 := 140 + 30*math.Sin(2*math.Pi*0.7*x)
				v := 0.0
				for h := 1; h <= 12; h++ {
					v += math.Sin(2*math.Pi*f0*float64(h)*x) / float64(h)
				}
				for c := range s.ch {
					pcm[j*s.ch+c] = int16(v*6000 + 3000*math.Sin(2*math.Pi*float64(440+220*c)*x))
				}
			}
			n, err := enc.Encode(pcm, s.frame, pkt)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, slices.Clone(pkt[:n]))
		}
		enc.Close()
		name := fmt.Sprintf("%s %s %.1f ms", mode(got[len(got)/2]), map[int]string{1: "mono", 2: "stereo"}[s.ch], float64(s.frame)*1000/rate)
		out = append(out, stream{name: name, ch: s.ch, frame: s.frame, packets: got})
	}
	modes := map[string]bool{}
	for _, s := range out {
		for _, p := range s.packets {
			modes[mode(p)] = true
		}
	}
	if len(modes) != 3 {
		t.Fatalf("the encoder made only %v", modes)
	}
	return out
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

// stayed runs f and says whether its goroutine's stack stayed where it was.
//
//go:noinline
func stayed(f func()) bool {
	var x byte
	at := uintptr(unsafe.Pointer(&x))
	f()
	return at == uintptr(unsafe.Pointer(&x))
}

// decodeWatched is Decode, and whether the decoder's stack stayed put.
func (d *Decoder) decodeWatched(packet []byte, pcm []int16, frames int) (n int, err error, ok bool) {
	d.packet, d.pcm, d.frames = packet, pcm, frames
	d.run(func() { ok = stayed(d.step) })
	return d.n, d.err, ok
}

// The decoder's stack never moves under a decode, however deep the
// caller's stack is and though the GC runs between the packets; decoding
// on the caller's goroutine, as audio/opusfile and audio/hifi did, it
// moves: the GC shrinks the stack between two packets and the next decode
// grows it again.
func TestDecodeStackStaysPut(t *testing.T) {
	all := streams(t)
	want := make([][]int16, len(all))
	for k, s := range all {
		d, err := New(rate, s.ch)
		if err != nil {
			t.Fatal(err)
		}
		pcm := make([]int16, 5760*s.ch)
		for _, p := range s.packets {
			n, err := d.Decode(p, pcm, 5760)
			if err != nil {
				t.Fatal(err)
			}
			want[k] = append(want[k], pcm[:n*s.ch]...)
		}
		d.Close()
	}
	moved, broke := 0, 0
	s := all[0]
	for frames := range 50 {
		done := make(chan [2]int)
		go below(frames, func() {
			n := 0
			defer func() {
				if recover() != nil {
					done <- [2]int{n, 1}
				}
			}()
			dec, err := opus.NewDecoder(rate, s.ch)
			if err != nil {
				panic(err)
			}
			pcm := make([]int16, 5760*s.ch)
			for _, p := range s.packets[:4] {
				runtime.GC()
				if !stayed(func() { _, _ = dec.Decode(p, pcm, 5760, false) }) {
					n++
				}
			}
			dec.Close()
			done <- [2]int{n, 0}
		})
		r := <-done
		if moved, broke = moved+r[0], broke+r[1]; moved+broke > 0 {
			t.Logf("on the caller's goroutine below %d frames: %d decodes moved the stack, libopus tripped %d times", frames, moved, broke)
			break
		}
	}
	if moved+broke == 0 {
		t.Fatal("decoding on the caller's goroutine, the check saw no stack move")
	}
	var bad []string
	for k, s := range all {
		for frames := range 20 {
			done := make(chan string)
			go below(frames, func() {
				d, err := New(rate, s.ch)
				if err != nil {
					done <- err.Error()
					return
				}
				defer d.Close()
				pcm := make([]int16, 5760*s.ch)
				var got []int16
				for i, p := range s.packets {
					if i < 8 || i%16 == 0 {
						runtime.GC()
					}
					n, err, ok := d.decodeWatched(p, pcm, 5760)
					if err != nil || !ok {
						done <- fmt.Sprintf("%s, %d frames: packet %d: %v, stack stayed %v", s.name, frames, i, err, ok)
						return
					}
					got = append(got, pcm[:n*s.ch]...)
				}
				if !slices.Equal(got, want[k]) {
					done <- fmt.Sprintf("%s, %d frames: other samples", s.name, frames)
					return
				}
				done <- ""
			})
			if why := <-done; why != "" {
				bad = append(bad, why)
			}
		}
	}
	if len(bad) > 0 {
		t.Fatalf("%d decodes went wrong: %q", len(bad), bad[:min(len(bad), 10)])
	}
}

const paintSize = 48 << 10

//go:noinline
func paint() {
	var b [paintSize]byte
	for i := range b {
		b[i] = 0xa5
	}
	keepPaint(&b)
}

//go:noinline
func keepPaint(*[paintSize]byte) {}

// stackUse runs f and returns how far below the caller's frame f's calls
// wrote, on a stack painted first.
//
//go:noinline
func stackUse(f func()) int {
	var top byte
	paint()
	f()
	base := unsafe.Pointer(&top)
	for k := paintSize - 256; k > 0; k-- {
		if *(*byte)(unsafe.Add(base, -k)) != 0xa5 {
			return k
		}
	}
	return 0
}

// A decode takes well under the room reserved for it in every mode; the
// numbers are in the log (go test -v).
func TestStackUsePerMode(t *testing.T) {
	for _, s := range streams(t) {
		d, err := New(rate, s.ch)
		if err != nil {
			t.Fatal(err)
		}
		pcm := make([]int16, 5760*s.ch)
		most := 0
		for _, p := range s.packets {
			d.packet, d.pcm, d.frames = p, pcm, 5760
			var use int
			var ok bool
			d.run(func() { ok = stayed(func() { use = stackUse(d.step) }) })
			if !ok || d.err != nil {
				t.Fatalf("%s: stack stayed %v, %v", s.name, ok, d.err)
			}
			most = max(most, use)
		}
		d.Close()
		t.Logf("%s: %.1f KB", s.name, float64(most)/1024)
		if most == 0 || most > Room/2 {
			t.Errorf("%s: a decode took %d bytes of stack, the room is %d", s.name, most, Room)
		}
	}
}
