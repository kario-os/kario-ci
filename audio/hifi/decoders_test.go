package hifi

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/audio/dsd"
	"github.com/kario-os/kario/audio/dsd/dsdtest"
	"github.com/kario-os/kario/audio/musicfile"
	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/media/decoder/decodertest"
)

// burnEnv makes the test binary, called as ffmpeg, a decoder that burns
// CPU until it is killed: the decoders' Landlock runs no shell script.
const burnEnv = "HIFI_TEST_BURN"

// dstEnv makes the test binary, called as ffmpeg, the decoder of
// numberedDST's batches (dstStandIn): "<start time in ns> <frame>".
const dstEnv = "HIFI_TEST_DST"

func TestMain(m *testing.M) {
	decodertest.Run()
	if os.Getenv(burnEnv) != "" && filepath.Base(os.Args[0]) == "ffmpeg" {
		for range 4 {
			go func() {
				for {
				}
			}()
		}
		select {}
	}
	if os.Getenv(dstEnv) != "" && filepath.Base(os.Args[0]) == "ffmpeg" {
		os.Exit(dstStandIn())
	}
	os.Exit(m.Run())
}

// dstStandIn decodes a batch of numberedDST's frames once it has taken
// its start time: frame i is dstPer PCM frames, numbered from i*dstPer
// (dstSample). A batch holding the frame named in dstEnv fails, as
// ffmpeg does on a frame it cannot decode.
func dstStandIn() int {
	var start time.Duration
	var failAt int64
	if _, err := fmt.Sscan(os.Getenv(dstEnv), &start, &failAt); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	time.Sleep(start)
	raw, err := io.ReadAll(os.NewFile(3, "batch"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	info, err := dsd.ReadDFF(bytes.NewReader(raw))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var frames []int64
	for at := info.Data; at+12 <= info.Data+info.DataBytes; {
		size := int64(binary.BigEndian.Uint64(raw[at+4:]))
		if string(raw[at:at+4]) == "DSTF" && size == 5 {
			frames = append(frames, int64(binary.BigEndian.Uint32(raw[at+13:])))
		}
		at += 12 + size + size&1
	}
	if slices.Contains(frames, failAt) {
		fmt.Fprintln(os.Stderr, "Invalid data found when processing input")
		return 1
	}
	ch := info.Channels
	b := make([]byte, dstPer*ch*4)
	for _, i := range frames {
		for k := range int64(dstPer) {
			for c := range ch {
				binary.LittleEndian.PutUint32(b[(int(k)*ch+c)*4:], uint32(dstSample(i*dstPer+k, c, ch)))
			}
		}
		if _, err := os.Stdout.Write(b); err != nil {
			return 1
		}
	}
	return 0
}

// dstSample is sample c of PCM frame k of numberedDST's sound as
// dstStandIn decodes it: each of the track's its own, in the 24 bits a
// card keeps.
func dstSample(k int64, c, ch int) int32 {
	return int32(uint32(k*int64(ch)+int64(c)) << 8)
}

// numberedDST is a DST DSDIFF file of n frames (DSD64, stereo), each
// marked as coded and holding its number, for dstStandIn.
func numberedDST(t *testing.T, n int64) string {
	t.Helper()
	frames := make([][]byte, n)
	for i := range frames {
		frames[i] = binary.BigEndian.AppendUint32([]byte{0x80}, uint32(i))
	}
	p := filepath.Join(t.TempDir(), "numbered.dff")
	if err := os.WriteFile(p, dsd.DSTFile(dsd.Base, 2, frames), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// useDecoders runs ffmpeg as c says, program being ffmpeg ("" leaves it).
func useDecoders(t *testing.T, c decoder.Config, program string) {
	t.Helper()
	oldC, oldF := Decoders, FFmpeg
	Decoders = c
	if program != "" {
		FFmpeg = program
	}
	t.Cleanup(func() { Decoders, FFmpeg = oldC, oldF })
}

// standIn is a shell script for ffmpeg.
func standIn(t *testing.T, script string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// launched waits until the recording launcher has noted n runs.
func launched(t *testing.T, file string, n int) []decodertest.Launch {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if got := decodertest.Launches(t, file); len(got) >= n || time.Now().After(deadline) {
			return got
		}
	}
}

// follows says whether args holds want side by side, in order.
func follows(args []string, want ...string) bool {
	for i := range args {
		if slices.Equal(args[i:min(len(args), i+len(want))], want) {
			return true
		}
	}
	return false
}

// dstFile is half a second of DST frames, as TestDSTFramesThroughFFmpeg's.
func dstFile(t *testing.T) dsd.Frames {
	t.Helper()
	frames := dsdtest.Tone(dsd.Base, 2, 0.5, []float64{1000}, 0.5)
	p := filepath.Join(t.TempDir(), "a.dff")
	if err := os.WriteFile(p, dsdtest.DFF(dsd.Base, 2, frames, true, true, "", ""), 0o644); err != nil {
		t.Fatal(err)
	}
	x, err := dsd.OpenDFFDST(p)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// DST's batches go to ffmpeg through the launcher with the decoders'
// policy and the CPU time of a batch's length, each read from its memfd
// through the fd protocol; as root without phone-sandbox DST does not
// open. ffmpeg ran unconfined, as root on the phone.
func TestDSTThroughTheLauncher(t *testing.T) {
	launcher, launches := decodertest.Recorder(t)
	useDecoders(t, decoder.Config{Launcher: launcher}, standIn(t, "#!/bin/sh\nexit 0\n"))
	x := dstFile(t)
	d, err := openDST(x)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	launched(t, launches, 1)
	if err := d.SeekFrame(2352*3 + 100); err != nil {
		t.Fatal(err)
	}
	got := launched(t, launches, 2)
	if len(got) != 2 {
		t.Fatalf("%d decoders ran through the launcher, want ffmpeg for the first batch and after the seek: %+v", len(got), got)
	}
	n := runtime.NumCPU()
	for i, r := range got {
		if len(r.Args) == 0 || r.Args[0] != FFmpeg {
			t.Errorf("run %d: %q, want %s", i, r.Args, FFmpeg)
			continue
		}
		want := decoder.Config{Root: os.Geteuid() == 0}.Policy(r.Args[0], decodeCPU(float64(dstBatch+1)/dsd.FramesPerSecond))
		if !reflect.DeepEqual(r.Policy, want) || r.Policy.CPU < uint64(10*n+30) || r.Policy.CPU > uint64(11*n+31) {
			t.Errorf("run %d's policy %+v, want %+v: 10 s of sound on %d cores", i, r.Policy, want, n)
		}
		if !follows(r.Args, "-fd", "3", "-i", "fd:") || slices.Contains(r.Args, "/dev/fd/3") || !follows(r.Args, "-ar", "176400") {
			t.Errorf("run %d: %q, want the memfd it was handed", i, r.Args)
		}
	}

	useDecoders(t, decoder.Config{Root: true}, "")
	if p, err := openDST(dstFile(t)); !errors.Is(err, decoder.ErrUnconfined) {
		if p != nil {
			p.Close()
		}
		t.Errorf("as root without phone-sandbox: %v, want %v", err, decoder.ErrUnconfined)
	}
}

// statusField is the value of name in /proc/pid/status, "" if none.
func statusField(pid int, name string) string {
	raw, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	for _, l := range strings.Split(string(raw), "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok && k == name {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// child waits for a child of the test running name and returns its pid.
func child(t *testing.T, name string) int {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if pids := children(name); len(pids) > 0 {
			return pids[0]
		}
	}
	t.Fatalf("no %s ran", name)
	return 0
}

// children are the pids of the test's children running name.
func children(name string) []int {
	self := strconv.Itoa(os.Getpid())
	var pids []int
	procs, _ := os.ReadDir("/proc")
	for _, e := range procs {
		pid, err := strconv.Atoi(e.Name())
		if err == nil && statusField(pid, "PPid") == self && statusField(pid, "Name") == name {
			pids = append(pids, pid)
		}
	}
	return pids
}

// cpuTime is the "Max cpu time" of process pid (soft limit, seconds;
// "unlimited").
func cpuTime(t *testing.T, pid int) string {
	t.Helper()
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/limits", pid))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(raw), "\n") {
		if f := strings.Fields(l); len(f) >= 4 && strings.HasPrefix(l, "Max cpu time") {
			return f[3]
		}
	}
	return ""
}

// The system's ffmpeg in the decoders' sandbox (without root: the layers
// that need none, Landlock where the kernel has it) decodes every format
// audiod leaves to it as before, sample for sample and after seeks, DST
// from its batches' memfds; and it runs under the apps' seccomp filter
// with the CPU time of the file's length, as root as the decoders' uid in
// a network namespace of its own.
func TestFFmpegConfined(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	useDecoders(t, decoder.Config{Launcher: decodertest.Launcher(t)}, "")
	t.Run("ALAC and WavPack", TestFFmpegCodecsAreLossless)
	t.Run("APE", TestAPEDecode)
	t.Run("DST", TestDSTFramesThroughFFmpeg)

	// Ten seconds of sound: ffmpeg waits a few seconds ahead of the reader.
	dir := t.TempDir()
	src, wv := filepath.Join(dir, "src.wav"), filepath.Join(dir, "a.wv")
	wav24(t, src, 96000, 10*96000)
	ffmpeg(t, "-i", src, "-c:a", "wavpack", "-sample_fmt", "s32p", wv)
	s, err := Open(Spec{Path: wv}, Options{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pid := child(t, "ffmpeg")
	if statusField(pid, "Seccomp") != "2" || statusField(pid, "NoNewPrivs") != "1" {
		t.Errorf("ffmpeg has no seccomp filter: Seccomp %q, NoNewPrivs %q", statusField(pid, "Seccomp"), statusField(pid, "NoNewPrivs"))
	}
	if got, want := cpuTime(t, pid), strconv.Itoa(int(decoder.CPULimit(decodeCPU(10))/time.Second)); got != want {
		t.Errorf("ffmpeg's CPU time is %s s, want %s", got, want)
	}
	if os.Geteuid() == 0 {
		uid := strings.Fields(statusField(pid, "Uid"))
		mine, _ := os.Readlink("/proc/self/ns/net")
		its, err := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", pid))
		if len(uid) == 0 || uid[0] != strconv.Itoa(decoder.UID) || err != nil || its == mine {
			t.Errorf("as root ffmpeg runs as uid %v in network namespace %s (%v), want %d in its own", uid, its, err, decoder.UID)
		}
	}
	tasks, _ := os.ReadDir(fmt.Sprintf("/proc/%d/task", pid))
	t.Logf("ffmpeg decoding WavPack 24/96 runs %d threads on %d cores", len(tasks), runtime.NumCPU())
}

// An ffmpeg the kernel killed at its CPU-time limit fails the track with
// that reason, not as its end.
func TestFFmpegKilledAtItsCPULimit(t *testing.T) {
	exe, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	// As root it runs as the decoders' uid, which must reach it.
	dir, err := os.MkdirTemp("", "hifi-burn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	burner := filepath.Join(dir, "ffmpeg")
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(burner, exe, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(burnEnv, "1")
	useDecoders(t, decoder.Config{Launcher: decodertest.Launcher(t)}, burner)
	margin := cpuMargin
	cpuMargin = time.Second
	t.Cleanup(func() { cpuMargin = margin })
	path := filepath.Join("testdata", "tone16.ape")
	i, err := musicfile.Probe(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := openFFmpeg(path, i)
	if err != nil {
		t.Fatal(err)
	}
	read := make(chan error, 1)
	go func() {
		_, err := p.Read(make([]int32, 4096))
		read <- err
	}()
	select {
	case err = <-read:
	case <-time.After(30 * time.Second):
		_ = syscall.Kill(child(t, "ffmpeg"), syscall.SIGKILL)
		<-read
		p.Close()
		t.Fatal("ffmpeg was not killed at its CPU-time limit")
	}
	p.Close()
	want := fmt.Sprintf("ffmpeg killed at its CPU-time limit (%v)", decoder.CPULimit(decodeCPU(0.3)))
	if !errors.Is(err, decoder.ErrCPU) || err.Error() != want {
		t.Fatalf("read: %v, want %s", err, want)
	}
}

// A seek and a close do not wait for an ffmpeg that sends nothing (one
// spinning on a crafted file): it is killed. They waited for its next
// output or its end, holding audiod's mixer meanwhile.
func TestFFmpegStopped(t *testing.T) {
	launcher, _ := decodertest.Recorder(t)
	useDecoders(t, decoder.Config{Launcher: launcher}, standIn(t, "#!/bin/sh\nexec sleep 600\n"))
	path := filepath.Join("testdata", "tone16.ape")
	i, err := musicfile.Probe(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := openFFmpeg(path, i)
	if err != nil {
		t.Fatal(err)
	}
	within := func(what string, f func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- f() }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s waited for ffmpeg", what)
		}
	}
	child(t, "sleep")
	within("a seek", func() error { return p.SeekFrame(100) })
	child(t, "sleep")
	within("a close", p.Close)
}

// A stream that keeps time (Live: audiod's) does not wait for an ffmpeg
// with nothing decoded, through the mixer as straight to the card: one
// starting in its sandbox on a loaded phone, or behind mid-track. It
// plays silence (to the card: nothing), its position stays and Buffering
// says so; then ffmpeg's sound plays, none of it lost, to the track's
// end. The stand-in holds back its first sound and, after one chunk, the
// rest. The stream waited, holding audiod's mixer and every request for a
// stream's position: the music app's clock stood still, then jumped.
func TestLiveStreamDoesNotWaitForFFmpeg(t *testing.T) {
	path := filepath.Join("testdata", "tone16.ape")
	i, err := musicfile.Probe(path)
	if err != nil {
		t.Fatal(err)
	}
	samples := make([]int32, i.Frames*int64(i.Channels))
	for k := range samples {
		samples[k] = int32(int16(k*331+1)) << 16
	}
	part := func(name string, s []int32) string {
		b := make([]byte, 4*len(s))
		for k, v := range s {
			binary.LittleEndian.PutUint32(b[4*k:], uint32(v))
		}
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cut := chunkFrames * i.Channels
	first, rest := part("first", samples[:cut]), part("rest", samples[cut:])
	const hold = time.Second
	launcher, _ := decodertest.Recorder(t)
	useDecoders(t, decoder.Config{Launcher: launcher},
		standIn(t, fmt.Sprintf("#!/bin/sh\nsleep %g\ncat %s\nsleep %g\nexec cat %s\n", hold.Seconds(), first, hold.Seconds(), rest)))
	for _, direct := range []bool{false, true} {
		t.Run(map[bool]string{false: "mixer", true: "straight to the card"}[direct], func(t *testing.T) {
			s, err := Open(Spec{Path: path, Media: "music:tone16.ape"}, Options{}, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			s.Live = true
			plan := Negotiate(s.Native(), Caps{Any: true}, 1, DSDAuto)
			l, r := make([]float64, MixRate/50), make([]float64, MixRate/50)
			buf := make([]byte, plan.Rate/50*plan.BytesPerFrame())
			var out []byte
			// play is one tick: false at the stream's end; heard says
			// whether it played sound.
			play := func() (more, heard bool) {
				t0 := time.Now()
				defer func() {
					if d := time.Since(t0); d > hold/2 {
						t.Fatalf("a tick took %v: it waited for ffmpeg", d)
					}
				}()
				if direct {
					n, more, err := s.Out(plan, 1, plan.Rate/50, buf)
					if err != nil {
						t.Fatal(err)
					}
					out = append(out, buf[:n]...)
					return more, n > 0
				}
				more = s.FillStereo(l, r)
				return more, slices.ContainsFunc(l, func(v float64) bool { return v != 0 })
			}
			if more, heard := play(); !more || heard || s.Pos() != 0 || !s.Buffering() {
				t.Fatalf("before ffmpeg's sound: more %v, sound %v, at %d, buffering %v; want silence at 0, buffering", more, heard, s.Pos(), s.Buffering())
			}
			behind := false
			for end := time.Now().Add(10 * hold); ; time.Sleep(5 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("the track does not end")
				}
				more, _ := play()
				if !more {
					break
				}
				if s.Pos() == s.at48(chunkFrames) && s.Buffering() {
					behind = true
				}
			}
			if !behind {
				t.Error("held back mid-track, the stream was not seen buffering at the end of ffmpeg's first chunk")
			}
			if s.Pos() != s.Len() || s.Buffering() {
				t.Errorf("at the end: at %d of %d, buffering %v", s.Pos(), s.Len(), s.Buffering())
			}
			if direct {
				want := make([]byte, len(samples)*plan.BytesPerFrame()/plan.Channels)
				want = want[:pack(plan.Format, samples, want)]
				if !slices.Equal(out, want) {
					t.Errorf("the card got %d bytes, want ffmpeg's %d as they were (%s)", len(out), len(want), plan)
				}
			}
		})
	}
}

// dstStart is how long the DST stand-in takes to start each batch, as a
// sandboxed ffmpeg may on a busy phone: more than the read-ahead lasts
// at dstPCMRate. dstTestBatch is the tests' batch, of which half is
// more than that.
const (
	dstStart     = 2 * time.Second
	dstTestBatch = 6 * dsd.FramesPerSecond
)

// useDSTStandIn runs dstStandIn as ffmpeg through the recording
// launcher, failing the batch that holds frame failAt (-1: none), with
// the tests' batches; it returns the launcher's file.
func useDSTStandIn(t *testing.T, failAt int64) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ff := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.Symlink(exe, ff); err != nil {
		t.Fatal(err)
	}
	t.Setenv(dstEnv, fmt.Sprintf("%d %d", dstStart, failAt))
	launcher, launches := decodertest.Recorder(t)
	useDecoders(t, decoder.Config{Launcher: launcher}, ff)
	batch := dstBatch
	dstBatch = dstTestBatch
	t.Cleanup(func() { dstBatch = batch })
	return launches
}

// liveDST opens a numbered DST track of n frames as audiod plays it.
func liveDST(t *testing.T, n int64) *Stream {
	t.Helper()
	s, err := Open(Spec{Path: numberedDST(t, n), Media: "music:numbered.dff"}, Options{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	s.Live = true
	return s
}

// numberedPCM is what a card plays of numberedDST's PCM frames from
// first to end.
func numberedPCM(plan Plan, first, end int64) []byte {
	samples := make([]int32, 0, (end-first)*int64(plan.Channels))
	for k := first; k < end; k++ {
		for c := range plan.Channels {
			samples = append(samples, dstSample(k, c, plan.Channels))
		}
	}
	b := make([]byte, len(samples)*plan.BytesPerFrame()/plan.Channels)
	return b[:pack(plan.Format, samples, b)]
}

// livePlayer plays a stream in real time, 20 ms a tick, through the
// mixer or straight to the card, as audiod does.
type livePlayer struct {
	t      *testing.T
	s      *Stream
	direct bool
	plan   Plan
	l, r   []float64
	buf    []byte
	out    []byte // what the card got
	start  time.Time
	ticks  int
	max    int
}

func playLive(t *testing.T, s *Stream, direct bool) *livePlayer {
	p := &livePlayer{t: t, s: s, direct: direct, start: time.Now()}
	p.plan = Negotiate(s.Native(), Caps{Any: true}, 1, DSDAuto)
	p.l, p.r = make([]float64, MixRate/50), make([]float64, MixRate/50)
	p.buf = make([]byte, p.plan.Rate/50*p.plan.BytesPerFrame())
	p.max = (s.Len()/MixRate + 20) * 50
	return p
}

// tick plays the next 20 ms once they are due; false at the stream's end.
// The stream must not buffer once its sound has started.
func (p *livePlayer) tick() bool {
	p.t.Helper()
	time.Sleep(time.Until(p.start.Add(time.Duration(p.ticks) * 20 * time.Millisecond)))
	if p.ticks++; p.ticks > p.max {
		p.t.Fatalf("the stream does not end: at %.2f s of %.2f s", float64(p.s.Pos())/MixRate, float64(p.s.Len())/MixRate)
	}
	if pos := p.s.Pos(); pos > 0 && p.s.Buffering() {
		p.t.Fatalf("buffering at %.2f s of the track, its sound started", float64(pos)/MixRate)
	}
	if !p.direct {
		return p.s.FillStereo(p.l, p.r)
	}
	n, more, err := p.s.Out(p.plan, 1, p.plan.Rate/50, p.buf)
	if err != nil {
		p.t.Fatal(err)
	}
	p.out = append(p.out, p.buf[:n]...)
	return more
}

// sameSound fails the test where the card's bytes differ from want.
func (p *livePlayer) sameSound(want []byte) {
	p.t.Helper()
	if bytes.Equal(p.out, want) {
		return
	}
	i := 0
	for i < min(len(p.out), len(want)) && p.out[i] == want[i] {
		i++
	}
	frame := i / p.plan.BytesPerFrame()
	p.t.Errorf("the card got %d bytes, want %d: they differ from PCM frame %d on (%.3f s; batches of %d frames)",
		len(p.out), len(want), frame, float64(frame)/dstPCMRate, dstTestBatch*dstPer)
}

// A DST track plays across its batches' seams without buffering although
// each batch's ffmpeg takes 2 s to start and the read-ahead lasts about
// 1.1 s: the next batch's ffmpeg starts while the current batch plays.
// Straight to the card the sound is every PCM frame once, in order,
// across both seams; one ffmpeg ran for each batch. The next batch's
// ffmpeg started once the current batch was all decoded, and the stream
// buffered at each seam.
func TestDSTBatchesWithoutGap(t *testing.T) {
	n := int64(2*dstTestBatch + dsd.FramesPerSecond)
	for _, direct := range []bool{false, true} {
		t.Run(map[bool]string{false: "mixer", true: "straight to the card"}[direct], func(t *testing.T) {
			launches := useDSTStandIn(t, -1)
			s := liveDST(t, n)
			p := playLive(t, s, direct)
			for p.tick() {
			}
			if s.Pos() != s.Len() || s.Err() != nil {
				t.Errorf("ended at %d of %d: %v", s.Pos(), s.Len(), s.Err())
			}
			if got := decodertest.Launches(t, launches); len(got) != 3 {
				t.Errorf("ffmpeg ran %d times, want once for each of the 3 batches", len(got))
			}
			if direct {
				p.sameSound(numberedPCM(p.plan, 0, n*dstPer))
			}
		})
	}
}

// The next batch's ffmpeg starts while the current batch has more left
// to play than that ffmpeg takes to start, beside the current one only,
// and a seek or a stop meanwhile ends it with the current one: no
// process is left. It started with about a second of the batch left, the
// read-ahead's.
func TestDSTNextBatchStartsEarly(t *testing.T) {
	for _, how := range []string{"seek", "stop"} {
		t.Run(how, func(t *testing.T) {
			launches := useDSTStandIn(t, -1)
			s := liveDST(t, 3*dstTestBatch)
			p := playLive(t, s, false)
			for len(decodertest.Launches(t, launches)) < 2 {
				if !p.tick() {
					t.Fatal("the stream ended")
				}
			}
			left := time.Duration(int64(dstTestBatch*dstPer*MixRate/dstPCMRate-s.Pos()) * int64(time.Second) / MixRate)
			if left < dstStart {
				t.Fatalf("the next batch's ffmpeg started with %v of the batch left to play, less than the %v it takes to start", left.Round(time.Millisecond), dstStart)
			}
			var pids []int
			for deadline := time.Now().Add(2 * time.Second); len(pids) < 2 && time.Now().Before(deadline); p.tick() {
				pids = children("ffmpeg")
			}
			if len(pids) != 2 {
				t.Fatalf("ffmpeg runs %d times (%v), want the current batch's and the next's", len(pids), pids)
			}
			if how == "seek" {
				if err := s.SeekMS(1000); err != nil {
					t.Fatal(err)
				}
			} else {
				s.Close()
			}
			for _, pid := range pids {
				if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
					t.Errorf("after the %s ffmpeg %d is still there (%v)", how, pid, err)
				}
			}
			if how == "stop" {
				if still := children("ffmpeg"); len(still) > 0 {
					t.Errorf("after the stop ffmpeg runs: %v", still)
				}
				return
			}
			if got := launched(t, launches, 3); len(got) != 3 {
				t.Errorf("after the seek ffmpeg ran %d times in all, want 3: the batch from there", len(got))
			}
		})
	}
}

// A batch whose ffmpeg fails ends the track where that batch starts, as
// before, though its ffmpeg started early: the batch before it plays to
// its last sample without buffering, then the stream stops with ffmpeg's
// error. The stream buffered at the seam first, waiting for the failing
// ffmpeg to start.
func TestDSTNextBatchFails(t *testing.T) {
	useDSTStandIn(t, dstTestBatch)
	s := liveDST(t, 2*dstTestBatch)
	var told []string
	s.OnFail = func(err error, next bool) { told = append(told, fmt.Sprint(err, " ", next)) }
	p := playLive(t, s, true)
	for p.tick() {
	}
	const want = "ffmpeg: Invalid data found when processing input"
	if !reflect.DeepEqual(told, []string{want + " false"}) {
		t.Errorf("told %q, want %q once with the stream stopping", told, want)
	}
	if err := s.Err(); err == nil || err.Error() != want {
		t.Errorf("Err %v, want %s", err, want)
	}
	p.sameSound(numberedPCM(p.plan, 0, dstTestBatch*dstPer))
}

// A track whose decoder fails is told through OnFail whichever way it
// plays. Through the mixer the queue goes on to the next track, which
// plays, and Err stays nil; with no next track, or straight to the card,
// the stream stops there and Err is the failure. The mixer's queue
// dropped the error when it went on.
func TestTrackFailureTold(t *testing.T) {
	launcher, _ := decodertest.Recorder(t)
	useDecoders(t, decoder.Config{Launcher: launcher}, standIn(t, "#!/bin/sh\necho 'Invalid data found when processing input' >&2\nexit 1\n"))
	const want = "ffmpeg: Invalid data found when processing input"
	next := filepath.Join(t.TempDir(), "next.wav")
	wav24(t, next, 44100, 44100/2)
	type told struct {
		err  string
		next bool
	}
	open := func(t *testing.T, queue bool) (*Stream, *[]told) {
		t.Helper()
		s, err := Open(Spec{Path: filepath.Join("testdata", "tone16.ape"), Media: "music:tone16.ape"}, Options{}, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		got := &[]told{}
		s.OnFail = func(err error, next bool) { *got = append(*got, told{err.Error(), next}) }
		if queue {
			s.Queue(&Spec{Path: next, Media: "music:next.wav"})
		}
		return s, got
	}
	mix := func(s *Stream) []float64 {
		l, r := make([]float64, 960), make([]float64, 960)
		var left []float64
		for i := 0; s.FillStereo(l, r); i++ {
			if i > 1000 {
				t.Fatal("the stream does not end")
			}
			left = append(left, l...)
		}
		return left
	}
	t.Run("mixer, next queued", func(t *testing.T) {
		s, got := open(t, true)
		left := mix(s)
		if !reflect.DeepEqual(*got, []told{{want, true}}) {
			t.Fatalf("told %+v, want %q once with the next track playing", *got, want)
		}
		if err := s.Err(); err != nil {
			t.Errorf("Err %v: the queue went on", err)
		}
		if media, _, _ := s.Now(); media != "music:next.wav" {
			t.Errorf("plays %s, want the next track", media)
		}
		if len(left) < 20000 {
			t.Fatalf("%d samples at 48 kHz, want the next track's half second", len(left))
		}
		if f := dominant(left[2000:20000], 48000); math.Abs(f-1000) > 5 {
			t.Errorf("the next track's 1 kHz plays at %.1f Hz", f)
		}
	})
	t.Run("mixer, last track", func(t *testing.T) {
		s, got := open(t, false)
		mix(s)
		if !reflect.DeepEqual(*got, []told{{want, false}}) {
			t.Fatalf("told %+v, want %q once with the stream stopping", *got, want)
		}
		if err := s.Err(); err == nil || err.Error() != want {
			t.Errorf("Err %v, want %s", err, want)
		}
	})
	t.Run("straight to the card", func(t *testing.T) {
		s, got := open(t, true)
		p := Negotiate(s.Native(), virtio, 1, DSDAuto)
		if p.Mode == ModeMixer {
			t.Fatalf("plan %v", p)
		}
		drain(t, s, p, 1)
		if !reflect.DeepEqual(*got, []told{{want, false}}) {
			t.Fatalf("told %+v, want %q once with the stream stopping", *got, want)
		}
		if err := s.Err(); err == nil || err.Error() != want {
			t.Errorf("Err %v, want %s", err, want)
		}
	})
}

// A queued track that does not open (its file is not there; as root
// without phone-sandbox its ffmpeg is refused) is told through OnOpenFail
// with its spec when the stream comes to it, through the mixer as straight
// to the card: the track before it plays to its end, the stream ends there
// and Err stays nil. One whose ffmpeg fails as it starts does open, and is
// told once as a track that failed (OnFail). The queue dropped the first
// two without a word.
func TestQueuedTrackNotOpenedTold(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first.wav")
	ref := wav24(t, first, 44100, 4410)
	ape := filepath.Join("testdata", "tone16.ape")
	const invalid = "ffmpeg: Invalid data found when processing input"
	for _, c := range []struct {
		name   string
		root   bool
		script string
		path   string
		open   error  // what OnOpenFail hears (errors.Is), nil: nothing
		fail   string // what OnFail hears, "": nothing
	}{
		{"no file", false, "#!/bin/sh\nexit 0\n", filepath.Join(dir, "gone.wav"), os.ErrNotExist, ""},
		{"ffmpeg refused", true, "#!/bin/sh\nexit 0\n", ape, decoder.ErrUnconfined, ""},
		{"ffmpeg fails", false, "#!/bin/sh\necho 'Invalid data found when processing input' >&2\nexit 1\n", ape, nil, invalid},
	} {
		for _, direct := range []bool{false, true} {
			name := c.name + ", through the mixer"
			if direct {
				name = c.name + ", straight to the card"
			}
			t.Run(name, func(t *testing.T) {
				dec := decoder.Config{Root: true}
				if !c.root {
					launcher, _ := decodertest.Recorder(t)
					dec = decoder.Config{Launcher: launcher}
				}
				useDecoders(t, dec, standIn(t, c.script))
				s, err := Open(Spec{Path: first, Media: "music:first.wav"}, Options{}, 0)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { s.Close() })
				queued := Spec{Path: c.path, Media: "music:queued"}
				var opens []error
				var fails []string
				s.OnOpenFail = func(next Spec, err error) {
					if next != queued {
						t.Errorf("told of %+v, want the queued %+v", next, queued)
					}
					opens = append(opens, err)
				}
				s.OnFail = func(err error, next bool) { fails = append(fails, fmt.Sprint(err, " ", next)) }
				if direct {
					outs, _ := play(t, s, virtio, []Spec{{Path: first}, queued})
					if got := unpackS32(outs[0]); len(got) != len(ref) {
						t.Errorf("%d samples of the first track, want its %d", len(got), len(ref))
					}
				} else {
					s.Queue(&queued)
					l, r := make([]float64, 960), make([]float64, 960)
					for i := 0; s.FillStereo(l, r); i++ {
						if i > 1000 {
							t.Fatal("the stream does not end")
						}
					}
				}
				media, _, _ := s.Now()
				if c.open != nil {
					if len(opens) != 1 || !errors.Is(opens[0], c.open) || len(fails) != 0 {
						t.Fatalf("told %v as not opened and %q as failed, want %v once as not opened", opens, fails, c.open)
					}
					if err := s.Err(); err != nil {
						t.Errorf("Err %v: the first track played to its end", err)
					}
					if media != "music:first.wav" {
						t.Errorf("ends on %s, want the first track", media)
					}
					return
				}
				if len(opens) != 0 || !reflect.DeepEqual(fails, []string{invalid + " false"}) {
					t.Fatalf("told %v as not opened and %q as failed, want %q once as failed", opens, fails, invalid)
				}
				if err := s.Err(); err == nil || err.Error() != invalid {
					t.Errorf("Err %v, want %s", err, invalid)
				}
				if media != "music:queued" {
					t.Errorf("ends on %s, want the queued track", media)
				}
			})
		}
	}
}
