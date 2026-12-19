package hifi

import (
	"errors"
	"fmt"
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
	os.Exit(m.Run())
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
	self := strconv.Itoa(os.Getpid())
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		procs, _ := os.ReadDir("/proc")
		for _, e := range procs {
			pid, err := strconv.Atoi(e.Name())
			if err == nil && statusField(pid, "PPid") == self && statusField(pid, "Name") == name {
				return pid
			}
		}
	}
	t.Fatalf("no %s ran", name)
	return 0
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
