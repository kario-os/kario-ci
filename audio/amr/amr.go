// Package amr records AMR-NB, the speech codec MMS voice notes are in
// (11-platform-architecture.md §18.1): mono sound, phone-audiod's
// microphone's at audio.Rate or a file's, brought down to 8 kHz and coded
// by phone-amrenc (amrenc/phone-amrenc.c, opencore-amr's encoder) into an
// AMR file (RFC 4867 §5, Type), which a multimedia message carries as it
// is. phone-amrenc is a program of its own because FFmpeg built with
// opencore-amr is LGPL-3.0, which the image refuses; it runs as the
// decoders do (package media/decoder: their sandbox, and their socket on
// the image), reading the sound and writing the file through pipes,
// opening nothing. It is one of the image's patented formats: an image
// built without them has no phone-amrenc, and Check says so
// (media/codecs).
package amr

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/media/codecs"
	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/subproc"
)

// Program is the encoder: phone-amrenc on PATH, where the image installs
// it and the decoders' socket starts it by that name; tests point it
// elsewhere.
var Program = name

const name = "phone-amrenc"

const (
	// Rate is AMR-NB's: phone-amrenc takes 8 kHz mono.
	Rate = 8000
	// FrameMS is a frame's sound.
	FrameMS = 20
	// Magic begins an AMR-NB file.
	Magic = "#!AMR\n"
	// Type is the file's media type, MMS's for speech (OMA MMS CONF).
	Type = "audio/amr"
	// Bitrate is the one it records at: AMR-NB's best, 12.2 kbit/s, a
	// frame of FrameBytes each 20 ms (1.6 KB a second).
	Bitrate    = 12200
	FrameBytes = 32
)

// ErrNoEncoder: this device records no AMR-NB.
var ErrNoEncoder = errors.New("no AMR-NB encoder on this device")

// ErrTooLong: more sound than the recording's limit; what fitted is kept.
var ErrTooLong = errors.New("longer than the recording may be")

// cpuMargin is the CPU time phone-amrenc may use beyond the recording's
// length, which it never comes near: coding a second takes it a few
// milliseconds.
const cpuMargin = 10 * time.Second

// Check is why this device records no AMR-NB as dec runs its decoders,
// or nil: ErrNoEncoder where the image leaves the patented formats out or
// has no Program, decoder.ErrUnconfined as root without phone-sandbox.
func Check(dec decoder.Config) error {
	if !codecs.Encodes(codecs.AMRNB) {
		return fmt.Errorf("%w: the image is built without the patented formats", ErrNoEncoder)
	}
	if err := dec.Check(Program); errors.Is(err, decoder.ErrUnconfined) {
		return err
	} else if err != nil {
		return fmt.Errorf("%w: %v", ErrNoEncoder, err)
	}
	return nil
}

// Writer codes the sound written to it into an AMR file, through one run
// of Program.
type Writer struct {
	dec    decoder.Config
	cpu    time.Duration
	cmd    *exec.Cmd
	in     io.WriteCloser
	down   *decimator
	left   int // samples at Rate it may still take
	raw    []byte
	stderr strings.Builder
	copied chan error
	err    error
	closed bool
}

// NewWriter starts Program for a recording of mono sound at rate (Rate, or
// a multiple of it such as phone-audiod's audio.Rate, which it brings down
// to Rate) of at most limit; the file goes to out as it is made. ctx ends
// the run.
func NewWriter(ctx context.Context, dec decoder.Config, out io.Writer, rate int, limit time.Duration) (*Writer, error) {
	if rate < Rate || rate%Rate != 0 {
		return nil, fmt.Errorf("amr: sound at %d Hz, not a multiple of %d Hz", rate, Rate)
	}
	if limit <= 0 {
		return nil, fmt.Errorf("amr: a recording of %v", limit)
	}
	if err := Check(dec); err != nil {
		return nil, err
	}
	w := &Writer{dec: dec, cpu: limit + cpuMargin, down: newDecimator(rate / Rate),
		left: int(math.Ceil(limit.Seconds() * Rate)), copied: make(chan error, 1)}
	cmd, err := dec.Command(ctx, w.cpu, Program, strconv.Itoa(Bitrate))
	if errors.Is(err, exec.ErrNotFound) {
		return nil, fmt.Errorf("%w: %v", ErrNoEncoder, err)
	} else if err != nil {
		return nil, err
	}
	cmd.Stderr = &limited{w: &w.stderr, n: 1024}
	if w.in, err = cmd.StdinPipe(); err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := subproc.Start(cmd); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	w.cmd = cmd
	go func() {
		_, err := io.Copy(out, stdout)
		w.copied <- err
	}()
	return w, nil
}

// Write codes pcm, mono samples at the writer's rate. Past the
// recording's limit it keeps what fits and returns ErrTooLong; after any
// error it takes nothing more, and Close still ends the file.
func (w *Writer) Write(pcm []int16) error {
	if w.err != nil {
		return w.err
	}
	s := w.down.next(pcm)
	if len(s) > w.left {
		s, w.err = s[:w.left], ErrTooLong
	}
	w.left -= len(s)
	if err := w.put(s); err != nil {
		w.err = err
	}
	return w.err
}

func (w *Writer) put(s []int16) error {
	if len(s) == 0 {
		return nil
	}
	w.raw = w.raw[:0]
	for _, v := range s {
		w.raw = binary.LittleEndian.AppendUint16(w.raw, uint16(v))
	}
	if _, err := w.in.Write(w.raw); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// Close ends the sound: phone-amrenc codes what it has (a last part of a
// frame filled up with silence) and exits, and Close returns once out has
// the whole file.
func (w *Writer) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	if w.err == nil || errors.Is(w.err, ErrTooLong) {
		tail := w.down.flush()
		_ = w.put(tail[:min(len(tail), w.left)])
	}
	w.in.Close()
	cerr := <-w.copied
	err := w.dec.Ended(w.cmd, w.cpu, w.cmd.Wait())
	switch {
	case errors.Is(err, decoder.ErrCPU):
		return fmt.Errorf("%s %w", name, err)
	case err != nil:
		msg := strings.TrimSpace(w.stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		if !strings.HasPrefix(msg, name+":") {
			msg = name + ": " + msg
		}
		return errors.New(msg)
	case cerr != nil:
		return fmt.Errorf("amr: the file: %w", cerr)
	}
	if w.err != nil && !errors.Is(w.err, ErrTooLong) {
		return w.err
	}
	return nil
}

// Encode is pcm, mono sound at rate, as an AMR file.
func Encode(ctx context.Context, dec decoder.Config, pcm []int16, rate int) ([]byte, error) {
	if rate <= 0 {
		return nil, fmt.Errorf("amr: sound at %d Hz", rate)
	}
	var b bytes.Buffer
	w, err := NewWriter(ctx, dec, &b, rate, time.Duration(len(pcm)+rate)*time.Second/time.Duration(rate))
	if err != nil {
		return nil, err
	}
	werr := w.Write(pcm)
	if err := w.Close(); err != nil {
		return nil, err
	}
	if werr != nil {
		return nil, werr
	}
	return b.Bytes(), nil
}

// decimator brings mono sound at k times Rate down to Rate: a windowed
// sinc (Blackman) cut at cutoff, above AMR-NB's band (to 3.4 kHz) and
// below the 4 kHz Rate holds, then every k-th sample.
type decimator struct {
	k     int
	taps  []float64
	hist  []float64 // the samples before those to come, len(taps)-1
	phase int       // where the next sample kept lies past them
}

const cutoff = 3700.0

func newDecimator(k int) *decimator {
	d := &decimator{k: k}
	if k == 1 {
		return d
	}
	n := 32*k + 1
	d.taps, d.hist = make([]float64, n), make([]float64, n-1)
	fc, mid := cutoff/float64(k*Rate), float64(n-1)/2
	var sum float64
	for i := range d.taps {
		x, s := float64(i)-mid, 2*fc
		if x != 0 {
			s = math.Sin(2*math.Pi*fc*x) / (math.Pi * x)
		}
		a := 2 * math.Pi * float64(i) / float64(n-1)
		d.taps[i] = s * (0.42 - 0.5*math.Cos(a) + 0.08*math.Cos(2*a))
		sum += d.taps[i]
	}
	for i := range d.taps {
		d.taps[i] /= sum
	}
	return d
}

// next is in's sound at Rate, as far as in reaches.
func (d *decimator) next(in []int16) []int16 {
	if d.k == 1 {
		return append([]int16(nil), in...)
	}
	n := len(d.taps)
	x := make([]float64, 0, len(d.hist)+len(in))
	x = append(x, d.hist...)
	for _, v := range in {
		x = append(x, float64(v))
	}
	var out []int16
	j := n - 1 + d.phase
	for ; j < len(x); j += d.k {
		var acc float64
		for i, t := range d.taps {
			acc += t * x[j-n+1+i]
		}
		out = append(out, int16(max(-32768, min(32767, math.Round(acc)))))
	}
	d.phase = j - len(x)
	d.hist = append(d.hist[:0], x[len(x)-(n-1):]...)
	return out
}

// flush is the sound the filter still holds: its last half-window, which
// silence after it brings out.
func (d *decimator) flush() []int16 {
	if d.k == 1 {
		return nil
	}
	return d.next(make([]int16, (len(d.taps)-1)/2))
}

type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(b []byte) (int, error) {
	if l.n > 0 {
		k := min(len(b), l.n)
		l.w.Write(b[:k])
		l.n -= k
	}
	return len(b), nil
}
