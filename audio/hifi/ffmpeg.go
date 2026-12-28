package hifi

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/audio/dsd"
	"github.com/kario-os/kario/audio/musicfile"
	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/subproc"
)

// The codecs that are hard to get right (ALAC, Monkey's Audio, WavPack,
// DST) are ffmpeg's, run as a child process like mediad's video decoder:
// ffmpeg is LGPL and stays a separate program. So are the patented lossy
// ones phones play (AAC, AC-3, E-AC-3, AMR; openLossy), where the image
// has them (11-platform-architecture.md §18.1). It decodes the lossless
// ones to 32-bit PCM at the file's own rate and channels; a 16- or 24-bit
// source comes out shifted left, so the samples are the file's exactly
// (bit-perfect output stays possible). A goroutine keeps a few seconds decoded ahead,
// which also starts the next track's decoder before the current one ends.
// It runs in the decoders' sandbox (package media/decoder), reading only
// what it is handed.

// ErrNoFFmpeg: the device has no ffmpeg for this codec. ErrNoSynth: it has
// no MIDI synthesizer.
var (
	ErrNoFFmpeg = errors.New("no ffmpeg on this device for this format")
	ErrNoSynth  = errors.New("no MIDI synthesizer on this device")
)

// FFmpeg and MIDI are the programs run ("ffmpeg" and "phone-midi" on PATH;
// tests point them elsewhere).
var (
	FFmpeg = "ffmpeg"
	MIDI   = "phone-midi"
)

// Decoders is how ffmpeg runs: in phone-sandbox, which audiod finds at
// its start (decoder.Find). A track keeps the one it opened with.
var Decoders decoder.Config

// cpuMargin is the CPU time ffmpeg may use beyond the sound's pace
// (decodeCPU): to start, and to find where a seek lands.
var cpuMargin = 30 * time.Second

const (
	chunkFrames = 4096
	aheadChunks = 48 // about 4 s at 44.1 kHz, 1 s at 192 kHz
)

// decodeCPU is the CPU time ffmpeg may use to decode sec seconds of
// sound, the rule of mediad's playback: what one keeping pace with the
// sound may use on every core, and cpuMargin. It is kept a few seconds
// ahead of the card (aheadChunks) and blocks while the stream is paused.
// An unknown length (or one over a day) gets no bound: the decoder lives
// while its stream does.
func decodeCPU(sec float64) time.Duration {
	if !(sec > 0 && sec < (24*time.Hour).Seconds()) {
		return 0
	}
	return time.Duration(sec*float64(time.Second))*time.Duration(runtime.NumCPU()) + cpuMargin
}

// ffDecoder is how a track's ffmpeg runs, fixed when the track opens.
type ffDecoder struct {
	name string
	dec  decoder.Config
	cpu  time.Duration
}

// newFFDecoder is the ffmpeg of a track of codec whose runs each decode
// at most sec seconds of sound: ErrNoFFmpeg without it, and as root
// without phone-sandbox decoder.ErrUnconfined.
func newFFDecoder(codec string, sec float64) (ffDecoder, error) {
	return newDecoder(FFmpeg, codec, sec, ErrNoFFmpeg)
}

// newDecoder is program run as a track's decoder, missing its error
// without it.
func newDecoder(program, codec string, sec float64, missing error) (ffDecoder, error) {
	d := ffDecoder{name: program, dec: Decoders, cpu: decodeCPU(sec)}
	if err := d.dec.Check(d.name); errors.Is(err, decoder.ErrUnconfined) {
		return d, fmt.Errorf("%s: %w", codec, err)
	} else if err != nil {
		return d, fmt.Errorf("%s: %w", codec, missing)
	}
	return d, nil
}

// producer decodes from a position into chunks until stop closes.
type producer struct {
	chunks chan []int32
	stop   chan struct{}
	done   chan struct{}
	mu     sync.Mutex
	err    error
}

func (p *producer) fail(err error) {
	p.mu.Lock()
	if p.err == nil {
		p.err = err
	}
	p.mu.Unlock()
}

// failure is what the run failed on, nil if nothing.
func (p *producer) failure() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *producer) close() {
	close(p.stop)
	for range p.chunks {
	}
	<-p.done
}

// ffPCM is a PCM decoder fed by a producer.
type ffPCM struct {
	format Format
	frames int64
	start  func(at int64, p *producer)
	p      *producer
	cur    []int32
	pos    int64
}

func newFF(format Format, frames int64, start func(at int64, p *producer)) *ffPCM {
	f := &ffPCM{format: format, frames: frames, start: start}
	f.run(0)
	return f
}

func (f *ffPCM) run(at int64) {
	if f.p != nil {
		f.p.close()
	}
	p := &producer{chunks: make(chan []int32, aheadChunks), stop: make(chan struct{}), done: make(chan struct{})}
	f.p, f.cur, f.pos = p, nil, at
	go func() {
		defer close(p.done)
		defer close(p.chunks)
		f.start(at, p)
	}()
}

func (f *ffPCM) Format() Format { return f.format }
func (f *ffPCM) Frames() int64  { return f.frames }

func (f *ffPCM) SeekFrame(n int64) error {
	if n < 0 || f.frames > 0 && n > f.frames {
		return fmt.Errorf("seek to %d of %d frames", n, f.frames)
	}
	f.run(n)
	return nil
}

// errBehind: a live read found nothing decoded yet (TryRead).
var errBehind = errors.New("the decoder has nothing decoded yet")

func (f *ffPCM) Read(dst []int32) (int, error) { return f.read(dst, true) }

// TryRead is Read without waiting for the decoder: what it has decoded,
// errBehind when that is nothing.
func (f *ffPCM) TryRead(dst []int32) (int, error) { return f.read(dst, false) }

// Behind says whether a read now would wait for the decoder: nothing is
// decoded and the run has not ended.
func (f *ffPCM) Behind() bool {
	if f.p == nil || len(f.cur) > 0 || f.frames > 0 && f.pos >= f.frames {
		return false
	}
	select {
	case c, ok := <-f.p.chunks:
		if ok {
			f.cur = c
		}
		return false
	default:
		return true
	}
}

func (f *ffPCM) read(dst []int32, wait bool) (int, error) {
	ch := f.format.Channels
	n := 0
	for n+ch <= len(dst) {
		if f.frames > 0 && f.pos >= f.frames {
			break
		}
		if len(f.cur) == 0 {
			var c []int32
			ok := true
			if wait {
				c, ok = <-f.p.chunks
			} else {
				select {
				case c, ok = <-f.p.chunks:
				default:
					if n == 0 {
						return 0, errBehind
					}
					return n, nil
				}
			}
			if !ok {
				err := f.p.failure()
				if n == 0 {
					if err == nil {
						err = io.EOF
					}
					return 0, err
				}
				return n, nil
			}
			f.cur = c
		}
		k := min(len(f.cur), (len(dst)-n)/ch*ch)
		if f.frames > 0 {
			k = min(k, int(f.frames-f.pos)*ch)
		}
		copy(dst[n:], f.cur[:k])
		f.cur = f.cur[k:]
		n += k
		f.pos += int64(k / ch)
	}
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

func (f *ffPCM) Close() error {
	if f.p != nil {
		f.p.close()
		f.p = nil
	}
	return nil
}

// runFFmpeg decodes input (a file handed to ffmpeg as fd 3, read through
// its fd protocol: decoder.Input; one run at a time, as a producer's close
// waits for its run) from second at to s32le, sending chunks; it drops
// the first drop frames and stops after limit frames (0: no limit). It
// returns the frames sent.
func runFFmpeg(p *producer, ff ffDecoder, input *os.File, at float64, ch int, extra []string, drop, limit int64) (int64, error) {
	args := []string{"-nostdin", "-v", "error"}
	if at > 0 {
		args = append(args, "-ss", strconv.FormatFloat(at, 'f', 6, 64))
	}
	args = append(args, "-fd", "3", "-i", "fd:", "-map", "0:a:0")
	args = append(args, extra...)
	args = append(args, "-f", "s32le", "-c:a", "pcm_s32le", "pipe:1")
	return runDecoder(p, ff, input, args, ErrNoFFmpeg, ch, drop, limit)
}

// runDecoder runs ff with args, a decoder that reads input as fd 3 and
// writes s32le of ch channels (missing: the error where it cannot run),
// sending chunks as runFFmpeg does.
func runDecoder(p *producer, ff ffDecoder, input *os.File, args []string, missing error, ch int, drop, limit int64) (int64, error) {
	cmd, err := ff.dec.Command(context.Background(), ff.cpu, ff.name, args...)
	if err != nil {
		if !errors.Is(err, decoder.ErrUnconfined) {
			err = missing
		}
		return 0, err
	}
	in, err := decoder.Input(input)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	cmd.ExtraFiles = []*os.File{in}
	var errs strings.Builder
	cmd.Stderr = &limited{w: &errs, n: 2048}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err := subproc.Start(cmd); err != nil {
		return 0, err
	}
	// A stopped run does not wait for ffmpeg's next output: one spinning
	// without any held a seek and the stream's close, and audiod's mixer.
	ended := make(chan struct{})
	defer func() {
		close(ended)
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	go func() {
		select {
		case <-p.stop:
			_ = cmd.Process.Kill()
		case <-ended:
		}
	}()
	r := bufio.NewReaderSize(out, 64<<10)
	raw := make([]byte, chunkFrames*ch*4)
	var sent int64
	for {
		k, rerr := io.ReadFull(r, raw)
		k -= k % (4 * ch)
		frames := int64(k / (4 * ch))
		b := raw[:k]
		if drop > 0 {
			d := min(drop, frames)
			b, frames, drop = b[d*int64(4*ch):], frames-d, drop-d
		}
		if limit > 0 {
			frames = min(frames, limit-sent)
			b = b[:frames*int64(4*ch)]
		}
		if frames > 0 {
			c := make([]int32, len(b)/4)
			for i := range c {
				c[i] = int32(binary.LittleEndian.Uint32(b[4*i:]))
			}
			select {
			case p.chunks <- c:
			case <-p.stop:
				return sent, nil
			}
			sent += frames
		}
		if limit > 0 && sent >= limit {
			return sent, nil
		}
		if rerr != nil {
			break
		}
	}
	select {
	case <-p.stop:
		return sent, nil
	default:
	}
	err = ff.dec.Ended(cmd, ff.cpu, cmd.Wait())
	// Killed at its CPU-time limit it may have sent sound: it still did
	// not reach the end.
	if errors.Is(err, decoder.ErrCPU) {
		return sent, fmt.Errorf("%s %w", ff.label(), err)
	}
	if err != nil && sent == 0 {
		msg := strings.TrimSpace(errs.String())
		if msg == "" {
			msg = err.Error()
		}
		return sent, fmt.Errorf("%s: %s", ff.label(), msg)
	}
	return sent, nil
}

// label is the decoder's name in errors: ffmpeg's, or the program's own.
func (d ffDecoder) label() string {
	if d.name == FFmpeg {
		return "ffmpeg"
	}
	return filepath.Base(d.name)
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

// openFFmpeg decodes ALAC, APE and WavPack files, and FLAC in MP4. A run
// decodes at most to the file's end (the next tracks of a cue sheet's
// image take its decoder over), so its CPU time is the file's length's.
func openFFmpeg(path string, i musicfile.Info) (PCM, error) {
	var sec float64
	if i.Rate > 0 {
		sec = float64(i.Frames) / float64(i.Rate)
	}
	dec, err := newFFDecoder(i.Codec, sec)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	bits := i.Bits
	if i.Float {
		bits = 24
	}
	format := Format{Rate: i.Rate, Channels: i.Channels, Bits: bits, Float: i.Float}
	d := newFF(format, i.Frames, func(at int64, p *producer) {
		if _, err := runFFmpeg(p, dec, f, float64(at)/float64(i.Rate), i.Channels, nil, 0, 0); err != nil {
			p.fail(err)
		}
	})
	return &fileFF{ffPCM: d, f: f}, nil
}

// lossyRate is the rate openLossy's sound comes out at, in stereo.
const lossyRate = 48000

// openLossy decodes the lossy codecs Go's decoders do not (AAC, AC-3,
// E-AC-3, AMR; MP3 and Opus in MP4, MPEG-2 MP3) to stereo at lossyRate:
// the header's rate and channels are not always what the decoder gives
// (HE-AAC's are its core's: half the rate, and mono under parametric
// stereo), and a lossy file's own rate is no quality to keep bit for bit.
func openLossy(path string, i musicfile.Info) (PCM, error) {
	var sec float64
	if i.Rate > 0 {
		sec = float64(i.Frames) / float64(i.Rate)
	}
	dec, err := newFFDecoder(i.Codec, sec)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	extra := []string{"-ar", strconv.Itoa(lossyRate), "-ac", "2"}
	d := newFF(Format{Rate: lossyRate, Channels: 2, Bits: 24}, int64(sec*lossyRate), func(at int64, p *producer) {
		if _, err := runFFmpeg(p, dec, f, float64(at)/lossyRate, 2, extra, 0, 0); err != nil {
			p.fail(err)
		}
	})
	return &fileFF{ffPCM: d, f: f}, nil
}

// openMIDI has phone-midi synthesize a MIDI file (SMF, RMID, XMF) or a
// ringtone (RTTTL, iMelody, OTA) at its 44.1 kHz in stereo, 16-bit; a
// seek starts it again from there.
func openMIDI(path string, i musicfile.Info) (PCM, error) {
	var sec float64
	if i.Rate > 0 {
		sec = float64(i.Frames) / float64(i.Rate)
	}
	dec, err := newDecoder(MIDI, i.Codec, sec, ErrNoSynth)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	d := newFF(Format{Rate: i.Rate, Channels: 2, Bits: 16}, i.Frames, func(at int64, p *producer) {
		args := []string{"-s", strconv.FormatInt(at*1000/int64(i.Rate), 10)}
		if _, err := runDecoder(p, dec, f, args, ErrNoSynth, 2, 0, 0); err != nil {
			p.fail(err)
		}
	})
	return &fileFF{ffPCM: d, f: f}, nil
}

type fileFF struct {
	*ffPCM
	f *os.File
}

func (d *fileFF) Close() error {
	d.ffPCM.Close()
	return d.f.Close()
}

// DST: ffmpeg's DSDIFF reader needs a file it can seek in, so the frames
// go to it ten seconds at a time, each batch as a DSDIFF file in memory
// (a memfd) that starts one frame early: the decoder's DSD-to-PCM filter
// and the resampler then join the batches without a seam, and the early
// frame's output is dropped. Its output: PCM at 176.4 kHz. Each run's CPU
// time is a batch's length's. The read-ahead (aheadChunks) lasts about a
// second at that rate, less than a sandboxed ffmpeg may take to start on
// a busy phone, so the next batch's ffmpeg starts once the current batch
// is half passed on: its sound is there when the current batch's ends.
const (
	dstPCMRate = 176400
	dstPer     = dstPCMRate / dsd.FramesPerSecond
)

// dstBatch is the frames of a batch (tests shorten it).
var dstBatch = int64(10 * dsd.FramesPerSecond)

type dstPCM struct {
	*ffPCM
	src dsd.Frames
	dec ffDecoder
	mu  sync.Mutex
}

// dstRun is a batch's ffmpeg, sending to a producer of its own: frames
// PCM frames, the batch ending before DST frame next.
type dstRun struct {
	*producer
	frames, next int64
}

func openDST(src dsd.Frames) (PCM, error) {
	dec, err := newFFDecoder("DST", float64(dstBatch+1)/dsd.FramesPerSecond)
	if err != nil {
		return nil, err
	}
	d := &dstPCM{src: src, dec: dec}
	// Float: the samples are ffmpeg's conversion of DSD, not a file's own.
	d.ffPCM = newFF(Format{Rate: dstPCMRate, Channels: src.Channels(), Bits: 24, Float: true}, src.Count()*dstPer, d.decode)
	return d, nil
}

// decode sends the sound from PCM frame at on: each batch's chunks in
// turn, the next batch's ffmpeg started at the current one's half. A
// stop ends both runs; a batch that fails ends the sound where it starts.
func (d *dstPCM) decode(at int64, p *producer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ch := d.src.Channels()
	frame := at / dstPer
	cur := d.batch(frame, at-frame*dstPer)
	var next *dstRun
	defer func() {
		for _, r := range []*dstRun{cur, next} {
			if r != nil {
				r.close()
			}
		}
	}()
	for cur != nil {
		started := false
		var sent int64
		for {
			var c []int32
			ok := false
			select {
			case c, ok = <-cur.chunks:
			case <-p.stop:
				return
			}
			if !ok {
				break
			}
			select {
			case p.chunks <- c:
			case <-p.stop:
				return
			}
			sent += int64(len(c) / ch)
			if !started && 2*sent >= cur.frames {
				next, started = d.batch(cur.next, 0), true
			}
		}
		if err := cur.failure(); err != nil {
			p.fail(err)
			return
		}
		if !started {
			next = d.batch(cur.next, 0)
		}
		cur.close()
		cur, next = next, nil
	}
}

// batch starts ffmpeg on the batch from DST frame frame, its first skip
// PCM frames dropped; nil past the source's end. A frame that does not
// read fails the run.
func (d *dstPCM) batch(frame, skip int64) *dstRun {
	src, ch := d.src, d.src.Channels()
	r := &dstRun{producer: &producer{chunks: make(chan []int32, 1), stop: make(chan struct{}), done: make(chan struct{})}}
	failed := func(err error) *dstRun {
		r.fail(err)
		close(r.chunks)
		close(r.done)
		return r
	}
	if frame >= src.Count() {
		return nil
	}
	lead := int64(0)
	if frame > 0 {
		lead = 1
	}
	if err := src.SeekFrame(frame - lead); err != nil {
		return failed(err)
	}
	var batch [][]byte
	for len(batch) < int(dstBatch+lead) {
		f, err := src.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return failed(err)
		}
		batch = append(batch, f)
	}
	if len(batch) <= int(lead) {
		return nil
	}
	n := int64(len(batch)) - lead
	mem, err := memFile(dsd.DSTFile(src.Rate(), ch, batch))
	if err != nil {
		return failed(err)
	}
	r.frames, r.next = n*dstPer-skip, frame+n
	go func() {
		defer close(r.done)
		defer close(r.chunks)
		defer mem.Close()
		if _, err := runFFmpeg(r.producer, d.dec, mem, 0, ch, []string{"-ar", strconv.Itoa(dstPCMRate)}, lead*dstPer+skip, n*dstPer-skip); err != nil {
			r.fail(err)
		}
	}()
	return r
}

func (d *dstPCM) Close() error {
	d.ffPCM.Close()
	return d.src.Close()
}

// memFile is a sealed in-memory file holding b.
func memFile(b []byte) (*os.File, error) {
	fd, err := unix.MemfdCreate("phone-dst", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "phone-dst")
	if _, err := f.Write(b); err != nil {
		f.Close()
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
