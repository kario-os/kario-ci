package mediad

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/media/codecs"
	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/subproc"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// Video playback. The shell hands over the file (mediad never opens the
// media library) and, when the video has sound, the audiod ring it opened
// for the app (category media). ffmpeg decodes, as a child of mediad in
// the decoders' sandbox (run): pictures as RGB at the stream rate into a
// short queue, sound as 48 kHz mono into the ring. The clock is the
// sound's, what audiod has played, so the picture follows the sound
// through pauses, gaps and audio focus; a silent video runs on the wall
// clock.

const (
	playerFPS   = 15 // the frame loop's rate (serveFrames)
	playerQueue = 8  // decoded pictures ahead of the clock
	maxPlayers  = 4
	runEndWait  = 5 * time.Second // for a killed decoder to be gone
)

// The decoders' threads: a playback's decoding threads (-threads before
// its input) and its filter graphs' and scaler's (-filter_threads), its
// picture's encoder one; a probe's and a still's one each. By default
// FFmpeg starts about one a core in each codec, encoder, filter graph and
// scaler, and every decoder's count against the 256 tasks of their uid
// (RLIMIT_NPROC, sandbox.Apply).
const playThreads, playFilterThreads = 4, 2

// probing bounds the probes' decoders running at once, first come first
// served: the Shell sends two probes at a time (shell/video.go's
// probeSlots) and keeps the others of the videos it has not read (the
// samples at first start, a library imported). With maxPlayers playbacks
// they are all the decoders.
var probing = make(chan struct{}, 2)

var errNoDecoder = errors.New(svc.MediaErrNoDecoder)

// probeLimit: how long ffprobe, and the ffmpeg that takes a video's still,
// may read a video before mediad kills them, times timeoutScale
// (--timeout-scale). Half the Shell's deadline for a probe (a minute: the
// probe's ffprobe and its still's ffmpeg), below how long it awaits an
// open (a minute). Without it a file they never finished held the request
// and the child until mediad ended, one more of each for every try the
// Shell makes.
var probeLimit = 30 * time.Second

var timeoutScale = 1

// decoders is how ffprobe and ffmpeg run, the probe's, the still's and the
// playback's: in phone-sandbox, which Main finds (package media/decoder).
var decoders decoder.Config

var errTooLong = errors.New("the video took too long to read")

// playCPU is the CPU time a playback's decoder may use: what one keeping
// pace with a video of dur seconds may use on every core, and probeLimit,
// times timeoutScale. A video of unknown length (or over a day) gets no
// bound: its decoder lives while its player does, which the Shell closes
// with the last screen that names it and pauses off screen (a decoder then
// blocks once its queue is full), and mediad kills it at a seek and at the
// player's close.
func playCPU(dur float64) time.Duration {
	if !(dur > 0 && dur < (24*time.Hour).Seconds()) {
		return 0
	}
	pace := time.Duration(dur*float64(time.Second)) * time.Duration(runtime.NumCPU())
	return (pace + probeLimit) * time.Duration(max(1, timeoutScale))
}

// confinement is how a playback's decoder runs, for the log.
func confinement(cpu time.Duration) string {
	switch {
	case decoders.Launcher == "" && decoders.Socket == "":
		return "ffmpeg unconfined"
	case cpu == 0:
		return "ffmpeg in phone-sandbox, CPU time unbounded (length unknown)"
	}
	return fmt.Sprintf("ffmpeg in phone-sandbox, CPU time %v", decoder.CPULimit(cpu))
}

type vframe struct {
	pts float64
	pix []byte
}

type player struct {
	ID, App, Title string
	W, H           int
	Dur            float64
	file           *os.File

	mu       sync.Mutex
	cmd      *exec.Cmd
	ended    chan struct{} // closed once cmd is gone
	frames   chan vframe
	spare    chan []byte // pictures the clock has passed, for the decoder to fill again
	cur      *vframe
	next     *vframe
	eof      bool // no more pictures in this run
	ring     *audio.RingBuf
	written  int64 // samples put in the ring this run
	soundEnd bool  // the sound of this run has all been written
	base     float64
	wall     time.Time // the wall clock's start, for silent runs
	paused   bool
	pausedAt time.Time
	held     time.Duration
	pos      float64
	state    string // playing | paused | ended | failed
	failure  string // why the decoder stopped before showing anything

	// The app's own video (appsrc.go): its source and container (nil
	// for the library's), the run its pipe feeds, why the app's file
	// failed, and the hold while it waits for a byte (stalled: shown as
	// buffering, a silent video's clock stopped since stallAt).
	src     *appSource
	lay     *layout
	feeding *feedRun
	srcErr  string
	stalled bool
	stallAt time.Time
	// player.wait: version counts the changes it reports; closed ends it.
	cond    *sync.Cond
	version int64
	closed  bool
}

type probeInfo struct {
	W     int     `json:"w"`
	H     int     `json:"h"`
	Dur   float64 `json:"duration"`
	Sound bool    `json:"sound"`
}

// probe reads a video's size, length and whether it has sound: sound in
// a format the device does not decode (media/codecs) plays as none, a
// picture in one is refused (svc.MediaErrNoCodec).
func probe(f *os.File) (probeInfo, error) {
	var out struct {
		Streams []struct {
			Type  string `json:"codec_type"`
			Codec string `json:"codec_name"`
			W     int    `json:"width"`
			H     int    `json:"height"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	raw, err := readVideo(f, probeOutput, "ffprobe", "-v", "error", "-threads", "1", "-show_entries", "stream=codec_type,codec_name,width,height:format=duration", "-of", "json",
		"-fd", "3", "fd:")
	if errors.Is(err, exec.ErrNotFound) {
		return probeInfo{}, errNoDecoder
	}
	if errors.Is(err, errTooLong) || errors.Is(err, decoder.ErrUnconfined) || errors.Is(err, decoder.ErrCPU) || errors.Is(err, subproc.ErrTooMuch) {
		return probeInfo{}, err
	}
	if err != nil || json.Unmarshal(raw, &out) != nil {
		return probeInfo{}, fmt.Errorf("not a video this device plays: %v", err)
	}
	var p probeInfo
	video, sound := false, false // the first of each is played
	for _, s := range out.Streams {
		switch {
		case s.Type == "video" && !video:
			if !codecs.Decodes(s.Codec) {
				return probeInfo{}, fmt.Errorf("%s: %s", svc.MediaErrNoCodec, s.Codec)
			}
			p.W, p.H, video = s.W, s.H, true
		case s.Type == "audio" && !sound:
			p.Sound, sound = codecs.Decodes(s.Codec), true
		}
	}
	p.Dur, _ = strconv.ParseFloat(out.Format.Duration, 64)
	if p.W <= 0 || p.H <= 0 {
		return probeInfo{}, errors.New("no picture in the file")
	}
	return p, nil
}

// poster is a still from a third into the video (at most 1 s), as PNG in
// a memfd; its first picture where nothing decodes from there (MPEG-TS
// seeks without an index, and a stream may have its one key frame first).
func poster(f *os.File, p probeInfo) (*os.File, error) {
	at := min(1.0, p.Dur/3)
	raw, err := posterAt(f, at)
	if err == nil && len(raw) == 0 && at > 0 {
		raw, err = posterAt(f, 0)
	}
	if err == nil && len(raw) == 0 {
		err = errors.New("no picture decoded")
	}
	if err != nil {
		return nil, fmt.Errorf("no still from the video: %w", err)
	}
	fd, err := unix.MemfdCreate("poster", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	out := os.NewFile(uintptr(fd), "poster")
	if _, err := out.Write(raw); err != nil {
		out.Close()
		return nil, err
	}
	_, _ = out.Seek(0, 0)
	return out, nil
}

// posterAt is the PNG of the first picture at or after at seconds; none
// where nothing decodes from there.
func posterAt(f *os.File, at float64) ([]byte, error) {
	return readVideo(f, stillOutput, "ffmpeg", "-nostdin", "-v", "error", "-threads", "1", "-filter_threads", "1",
		"-ss", strconv.FormatFloat(at, 'f', 2, 64), "-fd", "3", "-i", "fd:",
		"-frames:v", "1", "-threads", "1", "-f", "image2pipe", "-vcodec", "png", "pipe:1")
}

// The most the probe's ffprobe and the still's ffmpeg may write: the
// probe's few lines of JSON, a PNG of a 4K picture at 16 bits a channel
// barely compressed. One that a file set writing on is killed.
const probeOutput, stillOutput = 1 << 20, 64 << 20

// readVideo runs a decoder that reads the video f (fd 3, through FFmpeg's
// fd protocol) and ends, ffprobe or the still's ffmpeg, in the decoders'
// sandbox once one of probing is free, and returns what it wrote, most
// bytes at most (subproc.ErrTooMuch); one still reading after the limit is
// killed (errTooLong), and the kernel kills one that used the limit's CPU
// time (decoder.ErrCPU). Its last error line comes with its failure.
func readVideo(f *os.File, most int, name string, arg ...string) ([]byte, error) {
	limit := probeLimit * time.Duration(max(1, timeoutScale))
	wait := time.NewTimer(limit)
	defer wait.Stop()
	select {
	case probing <- struct{}{}:
		defer func() { <-probing }()
	case <-wait.C:
		return nil, fmt.Errorf("%w (%s waited %v for one of %d decoders)", errTooLong, name, limit, cap(probing))
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	// The decoders end with mediad: where no systemd ends its cgroup
	// (phone-shell --services spawn, the end-to-end tests) they were left
	// running.
	cmd, err := decoders.Command(ctx, limit, name, arg...)
	if err != nil {
		return nil, err
	}
	in, err := decoder.Input(f)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	cmd.ExtraFiles = []*os.File{in}
	errs := &tail{prefix: "probe: " + name + ": "}
	cmd.Stderr = errs
	raw, err := subproc.OutputMax(cmd, most)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("%w (%s killed after %v)", errTooLong, name, limit)
	}
	if errors.Is(err, subproc.ErrTooMuch) {
		return nil, fmt.Errorf("%s %w", name, err)
	}
	if err = decoders.Ended(cmd, limit, err); errors.Is(err, decoder.ErrCPU) {
		return nil, fmt.Errorf("%s %w", name, err)
	}
	if err != nil && errs.last != "" {
		err = fmt.Errorf("%w: %s", err, errs.last)
	}
	return raw, err
}

// fit is the decoded size: the video's within maxW × maxH, even sides.
func fit(w, h, maxW, maxH int) (int, int) {
	s := min(1, float64(maxW)/float64(w), float64(maxH)/float64(h))
	return max(2, int(float64(w)*s)/2*2), max(2, int(float64(h)*s)/2*2)
}

// run starts decoding at the player's base position, in the decoders'
// sandbox: the video is fd 3, the library's or an app's whole file through
// FFmpeg's fd protocol (decoder.Input), an app's file still arriving a pipe
// the player feeds; the pictures come on fd 1, the sound on fd 4.
func (p *player) run() error {
	at := strconv.FormatFloat(p.base, 'f', 3, 64)
	input, seek := []string{"-fd", "3", "-i", "fd:"}, []string{"-ss", at}
	vf, af := fmt.Sprintf("scale=%d:%d", p.W, p.H), ""
	piped := p.piped()
	if piped {
		input = []string{"-i", "pipe:3"}
		switch {
		case p.base <= 0:
			// A seek in a pipe reads ahead for where to resync, to bytes
			// that have not arrived.
			seek = nil
		case p.lay.webm:
			// The cluster the run starts at comes from the Cues, which
			// may arrive after the decoder starts: it keeps the file's
			// times and drops what comes before the position.
			seek = []string{"-copyts"}
			vf = "trim=start=" + at + ",setpts=PTS-STARTPTS," + vf
			af = "atrim=start=" + at + ",asetpts=PTS-STARTPTS"
		}
	}
	args := slices.Concat([]string{"-nostdin", "-v", "error", "-threads", strconv.Itoa(playThreads), "-filter_threads", strconv.Itoa(playFilterThreads)},
		seek, input, []string{"-map", "0:v:0", "-vf", vf, "-r", strconv.Itoa(playerFPS), "-threads", "1", "-f", "rawvideo", "-pix_fmt", "rgb24", "pipe:1"})
	if p.ring != nil {
		args = append(args, "-map", "0:a:0")
		if af != "" {
			args = append(args, "-af", af)
		}
		args = append(args, "-ac", "1", "-ar", strconv.Itoa(audio.Rate), "-f", "s16le", "pipe:4")
	}
	dec, cpu := decoders, playCPU(p.Dur)
	cmd, err := dec.Command(context.Background(), cpu, "ffmpeg", args...)
	if errors.Is(err, exec.ErrNotFound) {
		return errNoDecoder
	}
	if err != nil {
		return err
	}
	var in, feed *os.File
	if piped {
		in, feed, err = os.Pipe()
	} else {
		// The run before (stopRun killed it) is gone first: a mediad that
		// may not open the file again gives both one description.
		if p.ended != nil {
			select {
			case <-p.ended:
			case <-time.After(runEndWait):
			}
		}
		in, err = decoder.Input(p.file)
	}
	if err != nil {
		return err
	}
	defer in.Close()
	var sound *os.File
	files := []*os.File{in}
	if p.ring != nil {
		r, w, err := os.Pipe()
		if err != nil {
			if feed != nil {
				feed.Close()
			}
			return err
		}
		sound = r
		files = append(files, w)
		defer w.Close()
	}
	cmd.ExtraFiles = files
	errs := &tail{prefix: "player " + p.Title + ": ffmpeg: "}
	cmd.Stderr = errs
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = subproc.Start(cmd)
	}
	if err != nil {
		if sound != nil {
			sound.Close()
		}
		if feed != nil {
			feed.Close()
		}
		return err
	}
	var run *feedRun
	if feed != nil {
		run = &feedRun{}
		go p.feed(feed, run, p.base)
	}
	frames, spare, ended := make(chan vframe, playerQueue), make(chan []byte, playerQueue), make(chan struct{})
	p.cmd, p.ended, p.frames, p.spare, p.cur, p.next, p.eof, p.failure, p.feeding = cmd, ended, frames, spare, nil, nil, false, "", run
	p.written, p.soundEnd, p.wall, p.held, p.stalled = 0, p.ring == nil, time.Now(), 0, false
	if p.paused {
		p.pausedAt = p.wall
	}
	go func(base float64) {
		size := p.W * p.H * 3
		r := bufio.NewReaderSize(out, size)
		n := 0
		for ; ; n++ {
			var pix []byte
			select {
			case pix = <-spare:
			default:
				pix = make([]byte, size)
			}
			if _, err := io.ReadFull(r, pix); err != nil {
				break
			}
			frames <- vframe{pts: base + float64(n)/playerFPS, pix: pix}
		}
		err := dec.Ended(cmd, cpu, cmd.Wait())
		close(ended)
		if run != nil {
			p.src.cancel(run)
		}
		// Killed at its CPU-time limit it may have shown pictures: it
		// still did not reach the end.
		if err != nil && (n == 0 || errors.Is(err, decoder.ErrCPU)) {
			why := strings.TrimSpace(errs.last + " (" + err.Error() + ")")
			if errors.Is(err, decoder.ErrCPU) {
				why = "ffmpeg " + err.Error()
			}
			p.mu.Lock()
			if p.cmd == cmd {
				p.failure = why
			}
			p.mu.Unlock()
		}
		close(frames)
	}(p.base)
	if sound != nil {
		go p.pump(sound, p.ring)
	}
	return nil
}

// pump moves the decoded sound into the ring as fast as audiod takes it.
func (p *player) pump(r *os.File, ring *audio.RingBuf) {
	defer r.Close()
	br := bufio.NewReaderSize(r, 8192)
	buf := make([]byte, 4096)
	pcm := make([]int16, len(buf)/2)
	for {
		n, err := io.ReadFull(br, buf)
		n -= n % 2
		for i := 0; i < n/2; i++ {
			pcm[i] = int16(binary.LittleEndian.Uint16(buf[2*i:]))
		}
		for rest := pcm[:n/2]; len(rest) > 0; {
			p.mu.Lock()
			if p.ring != ring {
				p.mu.Unlock()
				return
			}
			k := ring.Write(rest)
			p.written += int64(k)
			p.mu.Unlock()
			rest = rest[k:]
			if len(rest) > 0 {
				time.Sleep(20 * time.Millisecond)
			}
		}
		if err != nil {
			p.mu.Lock()
			if p.ring == ring {
				ring.Finish()
				p.soundEnd = true
			}
			p.mu.Unlock()
			return
		}
	}
}

// clock is the position in seconds (mu held): what audiod has played of
// this run, or the wall clock without sound or once it has all played.
func (p *player) clock() float64 {
	if p.ring != nil {
		played := p.written - int64(p.ring.Buffered())
		if !p.soundEnd || p.ring.Buffered() > 0 {
			return p.base + float64(played)/audio.Rate
		}
		// The sound is over (a shorter track): the picture goes on alone.
		p.base += float64(played) / audio.Rate
		p.ring.Close()
		p.ring, p.wall, p.held = nil, time.Now(), 0
		if p.paused {
			p.pausedAt = p.wall
		}
	}
	at := time.Now()
	if p.paused {
		at = p.pausedAt
	} else if p.stalled {
		at = p.stallAt
	}
	return p.base + (at.Sub(p.wall) - p.held).Seconds()
}

// settle fails a player whose app's file stopped giving its bytes, at
// once: the decoder may still show what it had.
func (p *player) settle() {
	if p.srcErr != "" && p.state != ui.PlayFailed {
		p.unstall()
		p.state, p.failure = ui.PlayFailed, p.srcErr
	}
}

// stallIf holds a player of the app's own video that would play but has
// no picture or sound left while its decoder waits for a byte: it is
// buffering, a silent video's clock stops, until a picture or sound comes.
func (p *player) stallIf(starved bool) {
	playing := p.state == ui.PlayPlaying && !p.paused
	switch {
	case !p.stalled && starved && playing && p.src.needing() >= 0:
		p.stalled, p.stallAt = true, time.Now()
	case p.stalled && (!starved || !playing):
		p.unstall()
	}
}

func (p *player) unstall() {
	if p.stalled {
		p.held += time.Since(p.stallAt)
		p.stalled = false
	}
}

// source draws the picture for the clock into f, letterboxed.
func (p *player) source(_ float64, f *media.Frame) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock()
	for !p.eof {
		if p.next == nil {
			select {
			case fr, ok := <-p.frames:
				if !ok {
					p.eof = true
					continue
				}
				p.next = &fr
			default:
			}
		}
		if p.next == nil || p.next.pts > now {
			break
		}
		if p.cur != nil {
			select {
			case p.spare <- p.cur.pix:
			default:
			}
		}
		p.cur, p.next = p.next, nil
	}
	p.pos = min(now, p.Dur)
	state, stalled := p.state, p.stalled
	p.settle()
	switch {
	case p.eof && p.failure != "" && p.state != ui.PlayFailed:
		p.state = ui.PlayFailed
		log.Printf("player %s: %s", p.ID, p.failure)
	case p.eof && p.next == nil && (p.ring == nil || p.ring.Buffered() == 0) && p.state == ui.PlayPlaying:
		p.state, p.pos = ui.PlayEnded, p.Dur
	}
	if p.src != nil {
		p.stallIf(!p.eof && p.next == nil || p.ring != nil && !p.soundEnd && p.ring.Buffered() == 0)
	}
	if p.state != state || p.stalled != stalled {
		p.newsLocked()
	}
	for i := range f.Pix {
		f.Pix[i] = 0
	}
	if p.cur != nil {
		blitFit(f, p.cur.pix, p.W, p.H)
	}
}

// blitFit scales a w × h RGB picture into f keeping its shape (nearest).
func blitFit(f *media.Frame, pix []byte, w, h int) {
	s := math.Min(float64(f.W)/float64(w), float64(f.H)/float64(h))
	dw, dh := min(f.W, max(1, int(float64(w)*s))), min(f.H, max(1, int(float64(h)*s)))
	ox, oy := (f.W-dw)/2, (f.H-dh)/2
	for y := 0; y < dh; y++ {
		sy := y * h / dh
		row := f.Pix[3*((oy+y)*f.W+ox):]
		for x := 0; x < dw; x++ {
			sx := x * w / dw
			copy(row[3*x:3*x+3], pix[3*(sy*w+sx):])
		}
	}
}

// tail logs a child's error output line by line, tailLines at most, and
// keeps the last line.
type tail struct {
	prefix string
	buf    []byte
	last   string
	lines  int
}

// tailLines is how many of a decoder's error lines go to the log: one a
// file set off writes one for every frame.
const tailLines = 20

func (t *tail) Write(b []byte) (int, error) {
	t.buf = append(t.buf, b...)
	for {
		i := bytes.IndexByte(t.buf, '\n')
		if i < 0 {
			break
		}
		if line := strings.TrimSpace(string(t.buf[:i])); line != "" {
			t.last = line
			switch t.lines++; {
			case t.lines <= tailLines:
				log.Print(t.prefix + line)
			case t.lines == tailLines+1:
				log.Print(t.prefix + "(its further lines are not logged)")
			}
		}
		t.buf = t.buf[i+1:]
	}
	if len(t.buf) > 4096 {
		t.buf = t.buf[:0]
	}
	return len(b), nil
}

func (p *player) stopRun() {
	if p.feeding != nil {
		p.src.cancel(p.feeding)
		p.feeding = nil
	}
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	if p.frames != nil {
		go func(ch chan vframe) {
			for range ch {
			}
		}(p.frames)
	}
	if p.ring != nil {
		p.ring.Close()
		p.ring = nil
	}
}

type playerState struct {
	ID     string `json:"player"`
	Stream string `json:"stream"`
	State  string `json:"state"`
	PosMS  int64  `json:"pos_ms"`
	DurMS  int64  `json:"duration_ms"`
	W      int    `json:"w"`
	H      int    `json:"h"`
	Sound  bool   `json:"sound"`
	FPS    int    `json:"fps"`
	Error  string `json:"error,omitempty"`
	// The app's own video: the byte it waits for; player.wait's version.
	Need    *int64 `json:"need,omitempty"`
	Version int64  `json:"version,omitempty"`
}

func (p *player) stateLocked() playerState {
	p.settle()
	if p.state != ui.PlayEnded && p.state != ui.PlayFailed {
		p.pos = min(p.clock(), p.Dur)
	}
	st := playerState{ID: p.ID, Stream: p.ID, State: p.state, PosMS: int64(p.pos * 1000), DurMS: int64(p.Dur * 1000), W: p.W, H: p.H, FPS: playerFPS}
	if p.state == ui.PlayFailed {
		st.Error = p.failure
	}
	if p.stalled && p.state == ui.PlayPlaying {
		st.State = ui.PlayBuffering
	}
	if p.src != nil {
		if n := p.src.needing(); n >= 0 && p.state != ui.PlayFailed && p.state != ui.PlayEnded {
			st.Need = &n
		}
	}
	return st
}

type playerArgs struct {
	App    string     `json:"app"`
	Title  string     `json:"title"`
	Player string     `json:"player"`
	Op     string     `json:"op"`
	At     float64    `json:"at"`
	MaxW   int        `json:"max_w"`
	MaxH   int        `json:"max_h"`
	Size   int64      `json:"size"`   // the app's own video: its length, with Ranges what has arrived
	Ranges [][2]int64 `json:"ranges"` // and op ranges
	Seen   int64      `json:"seen"`   // player.wait: the version the caller has
}

// handlePlayer serves player.*; files: the video, then the ring if any.
func (s *server) handlePlayer(method string, params json.RawMessage, files []*os.File) (any, error) {
	var a playerArgs
	_ = json.Unmarshal(params, &a)
	take := func(i int) *os.File {
		if i < len(files) {
			f := files[i]
			files[i] = nil
			return f
		}
		return nil
	}
	defer func() {
		for _, f := range files {
			if f != nil {
				f.Close()
			}
		}
	}()
	switch method {
	case svc.MediaPlayerProbe:
		f := take(0)
		if f == nil {
			return nil, errors.New("no video")
		}
		defer f.Close()
		info, err := probe(f)
		if err != nil {
			return nil, err
		}
		still, err := poster(f, info)
		if err != nil {
			log.Printf("probe: %v", err)
			return info, nil
		}
		return wire.Files{Result: info, Files: []*os.File{still}}, nil
	case svc.MediaPlayerOpen:
		log.Printf("player for %s: opening", a.App)
		st, err := s.openPlayer(a, take)
		if err != nil {
			// Not the title: it is the user's name for the video.
			log.Printf("player for %s not opened: %v", a.App, err)
			return nil, err
		}
		return st, nil
	case svc.MediaPlayerControl:
		s.mu.Lock()
		p := s.players[a.Player]
		s.mu.Unlock()
		if p == nil {
			return nil, errors.New("no such player")
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		state, stalled := p.state, p.stalled
		defer func() {
			if p.state != state || p.stalled != stalled {
				p.newsLocked()
			}
		}()
		switch a.Op {
		case ui.OpPause:
			if !p.paused {
				p.unstall()
				p.clock()
				p.paused, p.pausedAt = true, time.Now()
			}
			if p.state == ui.PlayPlaying {
				p.state = ui.PlayPaused
			}
		case ui.OpResume:
			if p.paused {
				p.held += time.Since(p.pausedAt)
				p.paused = false
			}
			if p.state == ui.PlayPaused {
				p.state = ui.PlayPlaying
			}
		case ui.OpSeek:
			// The old ring cannot be emptied from this side: the shell
			// passes a new one (or none).
			p.stopRun()
			p.base = max(0, a.At)
			if p.Dur > 0 {
				p.base = min(p.base, p.Dur)
			}
			if rf := take(0); rf != nil {
				if ring, err := audio.MapRing(rf); err == nil {
					p.ring = ring
				}
				rf.Close()
			}
			if p.state == ui.PlayEnded {
				p.state = ui.PlayPlaying
				p.paused = false
			}
			if err := p.run(); err != nil {
				log.Printf("player %s: seek for %s refused: %v", p.ID, p.App, err)
				return nil, err
			}
		case ui.OpRanges:
			if p.src == nil {
				return nil, errors.New("not the app's own video")
			}
			if err := p.src.set(a.Ranges); err != nil {
				return nil, err
			}
		case ui.OpState:
		default:
			return nil, fmt.Errorf("unknown op %q", a.Op)
		}
		return p.stateLocked(), nil
	case svc.MediaPlayerWait:
		s.mu.Lock()
		p := s.players[a.Player]
		s.mu.Unlock()
		if p == nil || p.src == nil || p.cond == nil {
			return nil, errors.New("no such player")
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		for p.version == a.Seen && !p.closed {
			p.cond.Wait()
		}
		if p.closed {
			return nil, errors.New("no such player")
		}
		st := p.stateLocked()
		st.Version = p.version
		return st, nil
	case svc.MediaPlayerClose:
		s.mu.Lock()
		p := s.players[a.Player]
		delete(s.players, a.Player)
		delete(s.streams, a.Player)
		s.mu.Unlock()
		if p == nil {
			return nil, errors.New("no such player")
		}
		p.mu.Lock()
		p.stopRun()
		if p.src != nil {
			p.src.close()
		}
		p.file.Close()
		p.closed = true
		p.newsLocked()
		p.mu.Unlock()
		return map[string]bool{"closed": true}, nil
	}
	return nil, fmt.Errorf("unknown method %q", method)
}

// openPlayer is player.open; take hands over the request's files.
func (s *server) openPlayer(a playerArgs, take func(int) *os.File) (playerState, error) {
	f := take(0)
	if f == nil {
		return playerState{}, errors.New("no video")
	}
	t0 := time.Now()
	var info probeInfo
	var src *appSource
	var lay *layout
	var err error
	if a.Size != 0 {
		src, lay, info, err = openSource(f, a.Size, a.Ranges)
	} else {
		info, err = probe(f)
	}
	if err != nil {
		f.Close()
		return playerState{}, err
	}
	probed := time.Since(t0)
	s.mu.Lock()
	n := len(s.players)
	s.mu.Unlock()
	if n >= maxPlayers {
		f.Close()
		return playerState{}, fmt.Errorf("%d videos open", maxPlayers)
	}
	w, h := fit(info.W, info.H, max(16, a.MaxW), max(16, a.MaxH))
	p := &player{App: a.App, Title: a.Title, W: w, H: h, Dur: info.Dur, file: f, base: max(0, a.At), state: ui.PlayPlaying, src: src, lay: lay}
	if info.Dur > 0 {
		p.base = min(p.base, info.Dur)
	}
	p.cond = sync.NewCond(&p.mu)
	if rf := take(1); rf != nil && info.Sound {
		if ring, err := audio.MapRing(rf); err == nil {
			p.ring = ring
		}
		rf.Close()
	}
	p.mu.Lock()
	err = p.run()
	p.mu.Unlock()
	if err != nil {
		if p.ring != nil {
			p.ring.Close()
		}
		f.Close()
		return playerState{}, err
	}
	s.mu.Lock()
	s.seq++
	p.ID = fmt.Sprintf("play%d", s.seq)
	s.players[p.ID] = p
	s.streams[p.ID] = p.source
	s.mu.Unlock()
	log.Printf("player %s: %s for %s, %dx%d, %.1f s, sound %v, %s; opened in %v (probe %v)", p.ID, a.Title, a.App, w, h, info.Dur, p.ring != nil,
		confinement(playCPU(info.Dur)), time.Since(t0).Round(time.Millisecond), probed.Round(time.Millisecond))
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.stateLocked()
	st.Sound = p.ring != nil
	return st, nil
}
