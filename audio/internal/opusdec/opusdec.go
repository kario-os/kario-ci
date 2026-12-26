// Package opusdec runs the Opus decoder where its stack does not move. The
// decoder is libopus transpiled to Go (github.com/kazzmir/opus-go's
// opuscc), which hands the addresses of its own locals on as uintptrs; the
// runtime does not fix those up when it moves a goroutine's stack, so a
// decode during which the stack grows, or the GC shrinks it, loses the
// samples (silence) or trips a libopus assertion (a panic). Every user of
// the decoder (audio/voice, audio/opusfile, audio/hifi) goes through here.
package opusdec

import (
	"errors"

	"github.com/kazzmir/opus-go/opus"
)

// Room is the stack frame reserved above the decoder. A decode takes at
// most about 5 KB of stack on amd64 in every Opus mode (TestStackUsePerMode
// logs them); arm64's frames are larger.
const Room = 64 << 10

// A Decoder is one long-lived goroutine below a frame of Room bytes that
// owns an opus.Decoder: its stack grows once, before the decoder is made,
// and stays more than a quarter used, so the GC leaves it alone too.
// Packets go in and PCM comes out one call at a time, without a goroutine
// per packet on a player's path.
type Decoder struct {
	dec    *opus.Decoder
	todo   chan func()
	done   chan any
	decode func()
	packet []byte
	pcm    []int16
	frames int
	n      int
	err    error
}

// New makes a decoder of 16-bit PCM at rate for channels (1 or 2).
func New(rate, channels int) (*Decoder, error) {
	d := &Decoder{todo: make(chan func()), done: make(chan any)}
	d.decode = d.step
	go roomFor(d.serve)
	var err error
	d.run(func() { d.dec, err = opus.NewDecoder(rate, channels) })
	if err != nil {
		close(d.todo)
		return nil, err
	}
	return d, nil
}

var errClosed = errors.New("opus: decoder closed")

// Decode decodes one packet into pcm (interleaved, at most frames per
// channel) and returns the frames it wrote. A panic of the decoder comes
// out here, in the caller's goroutine.
func (d *Decoder) Decode(packet []byte, pcm []int16, frames int) (int, error) {
	if d.todo == nil {
		return 0, errClosed
	}
	d.packet, d.pcm, d.frames = packet, pcm, frames
	d.run(d.decode)
	n, err := d.n, d.err
	d.packet, d.pcm = nil, nil
	return n, err
}

// Close frees the decoder and ends its goroutine; closing again (or a nil
// Decoder) does nothing, as with opus.Decoder.
func (d *Decoder) Close() {
	if d == nil || d.todo == nil {
		return
	}
	d.run(func() { d.dec.Close() })
	close(d.todo)
	d.todo = nil
}

func (d *Decoder) step() {
	d.n, d.err = d.dec.Decode(d.packet, d.pcm, d.frames, false)
}

func (d *Decoder) run(f func()) {
	d.todo <- f
	if p := <-d.done; p != nil {
		panic(p)
	}
}

func (d *Decoder) serve() {
	for f := range d.todo {
		d.done <- try(f)
	}
}

func try(f func()) (p any) {
	defer func() { p = recover() }()
	f()
	return nil
}

//go:noinline
func roomFor(f func()) {
	var room [Room]byte
	f()
	keep(&room)
}

//go:noinline
func keep(*[Room]byte) {}
