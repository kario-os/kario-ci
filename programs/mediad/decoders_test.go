package mediad

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/media/decoder/decodertest"
	"github.com/kario-os/kario/sandbox"
	"github.com/kario-os/kario/subproc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// useDecoders runs the test's decoders as c says.
func useDecoders(t *testing.T, c decoder.Config) {
	old := decoders
	decoders = c
	t.Cleanup(func() { decoders = old })
}

// burnEnv makes the test binary, called by the decoder's name it holds, a
// decoder that burns CPU until it is killed: the decoders' Landlock runs
// no shell script.
const burnEnv = "MEDIAD_TEST_BURN"

func burnIfAsked() {
	if name := os.Getenv(burnEnv); name == "" || filepath.Base(os.Args[0]) != name {
		return
	}
	for range 4 {
		go func() {
			for {
			}
		}()
	}
	select {}
}

// burner puts the test binary first on PATH as the decoder name, burning
// CPU, and sets probeLimit × timeoutScale to limit.
func burner(t *testing.T, name string, limit time.Duration) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(exe, filepath.Join(bin, name)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(burnEnv, name)
	oldLimit, oldScale := probeLimit, timeoutScale
	probeLimit, timeoutScale = limit, 1
	t.Cleanup(func() { probeLimit, timeoutScale = oldLimit, oldScale })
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

// devNull is a video for stand-in decoders.
func devNull(t *testing.T) *os.File {
	t.Helper()
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// ring is a sound ring for player.open (mediad maps and closes it) and the
// mixer's side of it.
func ring(t *testing.T) (*os.File, *audio.RingBuf) {
	t.Helper()
	f, err := audio.NewRingFile("test", audio.Rate*2)
	if err != nil {
		t.Fatal(err)
	}
	mixer, err := audio.MapRing(f)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mixer.Close() })
	return f, mixer
}

// openPlayer opens a player of video, with a sound ring if one is given,
// and closes it at the test's end.
func openPlayer(t *testing.T, s *server, d time.Duration, video, sound *os.File) (playerState, *player) {
	t.Helper()
	files := []*os.File{video}
	if sound != nil {
		files = append(files, sound)
	}
	args, _ := json.Marshal(playerArgs{App: "t", Title: "Wetland", MaxW: 240, MaxH: 240})
	res, err := within(t, d, s, "player.open", args, files)
	if err != nil {
		t.Fatal(err)
	}
	st := res.(playerState)
	t.Cleanup(func() {
		cl, _ := json.Marshal(playerArgs{Player: st.ID})
		_, _ = s.handlePlayer("player.close", cl, nil)
	})
	return st, s.players[st.ID]
}

// unopenable is a copy of the file at path, open, that may no longer be
// opened by name: as the Shell's library is to mediad as phone-mediad,
// handed its files as descriptors alone. Root opens it all the same.
func unopenable(t *testing.T, path string) *os.File {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cp := filepath.Join(t.TempDir(), filepath.Base(path))
	if err := os.WriteFile(cp, b, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(cp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if err := os.Chmod(cp, 0); err != nil {
		t.Fatal(err)
	}
	return f
}

// The probe's ffprobe and the still's ffmpeg go through the launcher with
// the decoders' policy, the probe's limit as their CPU time, and read the
// video handed to them through FFmpeg's fd protocol: they ran unconfined,
// as root on the phone, on files from anywhere.
func TestDecodersThroughTheLauncher(t *testing.T) {
	launcher, launches := decodertest.Recorder(t)
	useDecoders(t, decoder.Config{Launcher: launcher})
	probed := "#!/bin/sh\necho '{\"streams\":[{\"codec_type\":\"video\",\"width\":32,\"height\":18}],\"format\":{\"duration\":\"3.0\"}}'\n"
	standIns(t, 30*time.Second, 2, "ffprobe", probed, "ffmpeg", "#!/bin/sh\nprintf PNG\n")
	s := &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	res, err := within(t, 10*time.Second, s, "player.probe", nil, []*os.File{f})
	fr, ok := res.(wire.Files)
	if err != nil || !ok || len(fr.Files) != 1 {
		t.Fatalf("probe: %#v %v", res, err)
	}
	fr.Files[0].Close()
	got := decodertest.Launches(t, launches)
	if len(got) != 2 {
		t.Fatalf("%d decoders ran through the launcher, want ffprobe and ffmpeg: %+v", len(got), got)
	}
	for i, name := range []string{"ffprobe", "ffmpeg"} {
		r := got[i]
		if len(r.Args) == 0 || filepath.Base(r.Args[0]) != name || !filepath.IsAbs(r.Args[0]) {
			t.Errorf("launch %d: %q, want %s", i, r.Args, name)
			continue
		}
		want := decoder.Config{Root: os.Geteuid() == 0}.Policy(r.Args[0], time.Minute)
		if !reflect.DeepEqual(r.Policy, want) || r.Policy.CPU != 60 || !r.Policy.NoSockets {
			t.Errorf("%s's policy %+v, want %+v", name, r.Policy, want)
		}
		if !slices.Contains(r.Args, "fd:") || slices.Contains(r.Args, "/dev/fd/3") {
			t.Errorf("%s reads %q, want the fd it was handed", name, r.Args)
		}
		if !follows(r.Args, "-threads", "1") || name == "ffmpeg" && (!follows(r.Args, "-filter_threads", "1") || !follows(r.Args, "-frames:v", "1", "-threads", "1")) {
			t.Errorf("%s runs on FFmpeg's threads a core: %q", name, r.Args)
		}
	}
}

// As root without phone-sandbox the probe is refused with why, and no
// decoder starts.
func TestDecodersNotUnconfinedAsRoot(t *testing.T) {
	useDecoders(t, decoder.Config{Root: true})
	started := filepath.Join(t.TempDir(), "started")
	t.Setenv("MEDIAD_TEST_STARTED", started)
	standIns(t, 30*time.Second, 1, "ffprobe", "#!/bin/sh\n: > \"$MEDIAD_TEST_STARTED\"\n")
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := probe(f); !errors.Is(err, decoder.ErrUnconfined) {
		t.Errorf("probe: %v, want %v", err, decoder.ErrUnconfined)
	}
	if _, err := os.Stat(started); err == nil {
		t.Error("ffprobe ran unconfined as root")
	}
}

// accepted says whether a connection waits on ln.
func accepted(t *testing.T, ln net.Listener) bool {
	t.Helper()
	type deadliner interface{ SetDeadline(time.Time) error }
	_ = ln.(deadliner).SetDeadline(time.Now().Add(200 * time.Millisecond))
	c, err := ln.Accept()
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// The system's ffprobe and ffmpeg in the decoders' sandbox (without root:
// the layers that need none, Landlock where the kernel has it) still probe
// the video handed to them and take its still, but open no file by its
// name, write none and reach no socket, local or on the network: they did
// all of it.
func TestDecodersConfined(t *testing.T) {
	for _, name := range []string{"ffprobe", "ffmpeg"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip("no " + name)
		}
	}
	useDecoders(t, decoder.Config{Launcher: decodertest.Launcher(t)})
	sample := sampleVideo(t)
	open := func() *os.File {
		f, err := os.Open(sample)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	s := &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}
	res, err := within(t, 30*time.Second, s, "player.probe", nil, []*os.File{open()})
	fr, ok := res.(wire.Files)
	if err != nil || !ok || len(fr.Files) != 1 {
		t.Fatalf("probe: %#v %v", res, err)
	}
	head := make([]byte, 4)
	_, _ = fr.Files[0].Read(head)
	fr.Files[0].Close()
	if info := fr.Result.(probeInfo); info.W != 480 || !info.Sound || info.Dur < 14 || !bytes.Equal(head, []byte("\x89PNG")) {
		t.Fatalf("probe %+v, still %q", info, head)
	}
	res, err = within(t, 30*time.Second, s, "player.probe", nil, []*os.File{unopenable(t, sample)})
	fr, ok = res.(wire.Files)
	if err != nil || !ok || len(fr.Files) != 1 {
		t.Fatalf("probe of a file mediad may not open by name: %#v %v", res, err)
	}
	fr.Files[0].Close()
	if info := fr.Result.(probeInfo); info.W != 480 {
		t.Fatalf("probe of a file mediad may not open by name: %+v", info)
	}

	landlock := sandbox.ProbeKernel().Landlock > 0
	f := open()
	_, err = readVideo(f, probeOutput, "ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "json", sample)
	if err == nil && landlock {
		t.Error("ffprobe read the video by its name")
	}
	t.Logf("by its name: %v", err)
	out := filepath.Join(t.TempDir(), "still.png")
	_, err = readVideo(f, stillOutput, "ffmpeg", "-nostdin", "-v", "error", "-fd", "3", "-i", "fd:", "-frames:v", "1", "-y", out)
	if _, serr := os.Stat(out); serr == nil && landlock {
		t.Errorf("ffmpeg wrote %s", out)
	}
	t.Logf("a file written: %v", err)
	if !landlock {
		t.Log("no Landlock: files are guarded by the decoders' uid alone")
	}

	limit := probeLimit
	probeLimit = 2 * time.Second
	t.Cleanup(func() { probeLimit = limit })
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	local, err := net.Listen("unix", filepath.Join(t.TempDir(), "service.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	for _, c := range []struct {
		url string
		ln  net.Listener
	}{{"tcp://" + tcp.Addr().String(), tcp}, {"unix:" + local.Addr().String(), local}} {
		_, err := readVideo(f, probeOutput, "ffprobe", "-v", "error", c.url)
		if err == nil || accepted(t, c.ln) {
			t.Errorf("ffprobe reached %s (%v)", c.url, err)
		}
		t.Logf("%s: %v", c.url, err)
	}
}

// probed is a stand-in ffprobe of a 32 × 18 video with sound, dur seconds
// long ("N/A": not known).
func probed(dur string) string {
	return "#!/bin/sh\necho '{\"streams\":[{\"codec_type\":\"video\",\"width\":32,\"height\":18},{\"codec_type\":\"audio\"}]," +
		"\"format\":{\"duration\":\"" + dur + "\"}}'\n"
}

// A playback's ffmpeg goes through the launcher with the decoders' policy
// and a CPU time from the video's length (what it may use on every core
// for as long as the video lasts, and the probe's limit, times the scale),
// reads the video handed to it through the fd protocol, sends the pictures
// on fd 1 and the sound on fd 4, and decodes on few threads, at the start
// and after a seek; one of a video of unknown length has no CPU-time bound.
// It ran unconfined, as root on the phone, on files from anywhere.
func TestPlaybackThroughTheLauncher(t *testing.T) {
	launcher, launches := decodertest.Recorder(t)
	useDecoders(t, decoder.Config{Launcher: launcher})
	standIns(t, 30*time.Second, 2, "ffprobe", probed("3.0"), "ffmpeg", "#!/bin/sh\nexit 0\n")
	s := &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}
	sound, _ := ring(t)
	st, _ := openPlayer(t, s, 10*time.Second, devNull(t), sound)
	// A seek kills the run before, maybe the launcher before it noted it.
	launched(t, launches, 2)
	sound, _ = ring(t)
	ctl, _ := json.Marshal(playerArgs{Player: st.ID, Op: ui.OpSeek, At: 1})
	if _, err := within(t, 10*time.Second, s, "player.control", ctl, []*os.File{sound}); err != nil {
		t.Fatal(err)
	}
	got := launched(t, launches, 3)
	if len(got) != 3 {
		t.Fatalf("%d decoders ran through the launcher, want ffprobe and two of ffmpeg: %+v", len(got), got)
	}
	cpu := (3*time.Second*time.Duration(runtime.NumCPU()) + 30*time.Second) * 2
	for i, r := range got[1:] {
		if len(r.Args) == 0 || filepath.Base(r.Args[0]) != "ffmpeg" || !filepath.IsAbs(r.Args[0]) {
			t.Errorf("playback %d: %q, want ffmpeg", i, r.Args)
			continue
		}
		if want := (decoder.Config{Root: os.Geteuid() == 0}).Policy(r.Args[0], cpu); !reflect.DeepEqual(r.Policy, want) || r.Policy.CPU != uint64(cpu/time.Second) {
			t.Errorf("playback %d's policy %+v, want %+v", i, r.Policy, want)
		}
		if !follows(r.Args, "-fd", "3", "-i", "fd:") || slices.Contains(r.Args, "/dev/fd/3") {
			t.Errorf("playback %d reads %q, want the fd it was handed", i, r.Args)
		}
		if !follows(r.Args, "-threads", "4") || !follows(r.Args, "-filter_threads", "2") || slices.Index(r.Args, "-threads") > slices.Index(r.Args, "-i") ||
			!follows(r.Args, "-threads", "1", "-f", "rawvideo") {
			t.Errorf("playback %d runs on FFmpeg's threads a core: %q", i, r.Args)
		}
		if !follows(r.Args, "rgb24", "pipe:1") || !follows(r.Args, "s16le", "pipe:4") {
			t.Errorf("playback %d's outputs: %q", i, r.Args)
		}
	}
	if !follows(got[2].Args, "-ss", "1.000", "-fd", "3") {
		t.Errorf("the seek's playback: %q", got[2].Args)
	}

	standIns(t, 30*time.Second, 2, "ffprobe", probed("N/A"))
	openPlayer(t, s, 10*time.Second, devNull(t), nil)
	got = launched(t, launches, 5)
	if len(got) != 5 || !reflect.DeepEqual(got[4].Policy, (decoder.Config{Root: os.Geteuid() == 0}).Policy(got[4].Args[0], 0)) {
		t.Fatalf("a video of unknown length: %+v, want its playback's policy without a CPU-time bound", got)
	}
}

// As root without phone-sandbox a playback does not start, with why.
func TestPlaybackNotUnconfinedAsRoot(t *testing.T) {
	useDecoders(t, decoder.Config{Root: true})
	started := filepath.Join(t.TempDir(), "started")
	t.Setenv("MEDIAD_TEST_STARTED", started)
	standIns(t, 30*time.Second, 1, "ffmpeg", "#!/bin/sh\n: > \"$MEDIAD_TEST_STARTED\"\n")
	p := &player{Title: "t", W: 16, H: 16, Dur: 3, file: devNull(t), state: ui.PlayPlaying}
	p.mu.Lock()
	err := p.run()
	p.mu.Unlock()
	if p.cmd != nil {
		_ = p.cmd.Process.Kill()
		for range p.frames {
		}
		t.Error("ffmpeg ran unconfined as root")
	}
	if !errors.Is(err, decoder.ErrUnconfined) {
		t.Errorf("run: %v, want %v", err, decoder.ErrUnconfined)
	}
}

// An app's own video goes through the launcher too: while bytes are still
// to arrive the decoder reads the pipe the player feeds, then the file
// itself through the fd protocol, from the start of a description of its
// own.
func TestOwnVideoThroughTheLauncher(t *testing.T) {
	launcher, launches := decodertest.Recorder(t)
	useDecoders(t, decoder.Config{Launcher: launcher})
	data := sampleWebM(t)
	part := int64(len(data)) * 2 / 5
	ot := newOwnTest(t, data, [2]int64{0, part})
	ot.fed(data[:part])
	ot.arrive(part, int64(len(data)))
	ot.control(ui.OpSeek, 5)
	ot.fed(data)
	got := launched(t, launches, 2)
	if len(got) != 2 {
		t.Fatalf("%d decoders ran through the launcher, want 2: %+v", len(got), got)
	}
	cpu := playCPU(ot.p.Dur)
	for i, r := range got {
		if want := (decoder.Config{Root: os.Geteuid() == 0}).Policy(r.Args[0], cpu); !reflect.DeepEqual(r.Policy, want) || r.Policy.CPU == 0 {
			t.Errorf("run %d's policy %+v, want %+v", i, r.Policy, want)
		}
	}
	if !follows(got[0].Args, "-i", "pipe:3") || slices.Contains(got[0].Args, "-fd") {
		t.Errorf("the run while bytes were to arrive: %q", got[0].Args)
	}
	if !follows(got[1].Args, "-ss", "5.000", "-fd", "3", "-i", "fd:") {
		t.Errorf("the run of the whole file: %q", got[1].Args)
	}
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

// The system's ffmpeg plays the sample in the decoders' sandbox (without
// root: the layers that need none), handed as a file mediad may not open
// by name: pictures and sound come, a seek works through the fd protocol,
// and the decoder runs under the apps' seccomp filter with its CPU-time
// limit.
func TestPlaybackConfined(t *testing.T) {
	for _, name := range []string{"ffprobe", "ffmpeg"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip("no " + name)
		}
	}
	useDecoders(t, decoder.Config{Launcher: decodertest.Launcher(t)})
	video := unopenable(t, sampleVideo(t))
	sound, mixer := ring(t)
	s := &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}
	st, p := openPlayer(t, s, 30*time.Second, video, sound)
	if !st.Sound || st.DurMS < 14000 {
		t.Fatalf("open: %+v", st)
	}
	frame := media.NewFrame(st.W, st.H)
	buf := make([]int16, audio.Rate/10)
	heard, shown := 0, false
	for deadline := time.Now().Add(10 * time.Second); (heard < len(buf) || !shown) && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		heard += mixer.Read(buf[heard:])
		s.streams[st.ID](0, frame)
		p.mu.Lock()
		shown = p.cur != nil
		p.mu.Unlock()
	}
	if heard < len(buf) || !shown {
		t.Fatalf("in the sandbox: %d samples of sound, a picture %v", heard, shown)
	}
	p.mu.Lock()
	pid := p.cmd.Process.Pid
	p.mu.Unlock()
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(status), "\nSeccomp:\t2\n") || !strings.Contains(string(status), "\nNoNewPrivs:\t1\n") {
		t.Errorf("the decoder has no seccomp filter:\n%s", status)
	}
	if got, want := cpuTime(t, pid), strconv.Itoa(int(decoder.CPULimit(playCPU(p.Dur))/time.Second)); got != want {
		t.Errorf("the decoder's CPU time is %s s, want %s", got, want)
	}
	ctl, _ := json.Marshal(playerArgs{Player: st.ID, Op: ui.OpSeek, At: 10})
	if _, err := within(t, 10*time.Second, s, "player.control", ctl, nil); err != nil {
		t.Fatal(err)
	}
	var at float64
	for deadline := time.Now().Add(10 * time.Second); at < 10 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		s.streams[st.ID](0, frame)
		p.mu.Lock()
		if p.cur != nil {
			at = p.cur.pts
		}
		p.mu.Unlock()
	}
	if at < 10 {
		t.Fatalf("after a seek to 10 s the picture is at %.2f s", at)
	}
}

// A playback's decoder the kernel killed at its CPU-time limit fails the
// player with that reason: it burnt CPU for as long as it ran.
func TestPlaybackKilledAtItsCPULimit(t *testing.T) {
	logs := logged(t)
	useDecoders(t, decoder.Config{Launcher: decodertest.Launcher(t)})
	burner(t, "ffmpeg", time.Second)
	p := &player{ID: "play1", Title: "t", W: 16, H: 16, Dur: 0.01, file: devNull(t), state: ui.PlayPlaying}
	p.mu.Lock()
	err := p.run()
	frames := p.frames
	p.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		for range frames {
		}
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(20 * time.Second):
		_ = p.cmd.Process.Kill()
		t.Fatal("the decoder was not killed at its CPU-time limit")
	}
	want := fmt.Sprintf("ffmpeg killed at its CPU-time limit (%v)", decoder.CPULimit(playCPU(p.Dur)))
	p.source(0, media.NewFrame(16, 16))
	p.mu.Lock()
	st := p.stateLocked()
	p.mu.Unlock()
	if st.State != ui.PlayFailed || st.Error != want {
		t.Fatalf("the player is %+v, want failed: %s", st, want)
	}
	if line := "player play1: " + want + "\n"; !strings.Contains(logs.String(), line) {
		t.Fatalf("no line %q in the log:\n%s", line, logs.String())
	}
}

// A probe's decoder that writes on and on is killed once it wrote its
// most, and its error lines stop going to the log: a file set them off,
// and mediad's memory and the journal took it all.
func TestProbeOutputBounded(t *testing.T) {
	logs := logged(t)
	launcher, _ := decodertest.Recorder(t)
	useDecoders(t, decoder.Config{Launcher: launcher})
	standIns(t, 30*time.Second, 1, "ffprobe", "#!/bin/sh\nwhile :; do echo '{\"streams\":[]}'; echo 'bad frame' >&2; done\n")
	start := time.Now()
	_, err := probe(devNull(t))
	if !errors.Is(err, subproc.ErrTooMuch) || !strings.HasPrefix(err.Error(), "ffprobe ") {
		t.Fatalf("probe: %v, want ffprobe %v", err, subproc.ErrTooMuch)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("killed after %v", d)
	}
	if n := strings.Count(logs.String(), "probe: ffprobe: "); n > tailLines+1 {
		t.Errorf("%d of its lines logged, want %d at most and a line saying so", n, tailLines+1)
	}
}

// A probe the kernel killed at its CPU-time limit fails with that reason,
// not as a file that is no video.
func TestProbeKilledAtItsCPULimit(t *testing.T) {
	useDecoders(t, decoder.Config{Launcher: decodertest.Launcher(t)})
	burner(t, "ffprobe", 2*time.Second)
	_, err := probe(devNull(t))
	if !errors.Is(err, decoder.ErrCPU) || errors.Is(err, errTooLong) || err.Error() != "ffprobe killed at its CPU-time limit (2s)" {
		t.Fatalf("probe: %v, want ffprobe %v (2s)", err, decoder.ErrCPU)
	}
}

// The probes' decoders run a few at a time: the Shell asks for every video
// at once, and the decoders share their uid's 256 tasks. One that waited
// its limit for its turn fails without starting.
func TestProbesTakeTurns(t *testing.T) {
	running, seen := t.TempDir(), filepath.Join(t.TempDir(), "seen")
	t.Setenv("MEDIAD_TEST_RUNNING", running)
	t.Setenv("MEDIAD_TEST_SEEN", seen)
	turn := "#!/bin/sh\n: > \"$MEDIAD_TEST_RUNNING/$$\"\nls \"$MEDIAD_TEST_RUNNING\" | wc -l >> \"$MEDIAD_TEST_SEEN\"\nsleep 0.3\n" +
		"rm \"$MEDIAD_TEST_RUNNING/$$\"\n" + strings.TrimPrefix(probed("3.0"), "#!/bin/sh\n")
	standIns(t, 30*time.Second, 1, "ffprobe", turn)
	const n = 6
	errs := make(chan error, n)
	for range n {
		f := devNull(t)
		go func() {
			_, err := probe(f)
			errs <- err
		}()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	raw, _ := os.ReadFile(seen)
	most := 0
	for _, l := range strings.Fields(string(raw)) {
		k, _ := strconv.Atoi(l)
		most = max(most, k)
	}
	if most == 0 || most > cap(probing) {
		t.Fatalf("%d probes ran at once, want at most %d", most, cap(probing))
	}
	t.Logf("%d probes at once", most)

	for range cap(probing) {
		probing <- struct{}{}
	}
	defer func() {
		for range cap(probing) {
			<-probing
		}
	}()
	started := filepath.Join(t.TempDir(), "started")
	t.Setenv("MEDIAD_TEST_STARTED", started)
	standIns(t, 200*time.Millisecond, 1, "ffprobe", "#!/bin/sh\n: > \"$MEDIAD_TEST_STARTED\"\n")
	_, err := probe(devNull(t))
	if want := fmt.Sprintf("ffprobe waited 200ms for one of %d decoders", cap(probing)); !errors.Is(err, errTooLong) || !strings.Contains(err.Error(), want) {
		t.Errorf("probe while the others ran: %v, want %q", err, want)
	}
	if _, err := os.Stat(started); err == nil {
		t.Error("ffprobe started out of turn")
	}
}

// nproc is the tasks a uid of its own may have (sandbox.Apply's
// RLIMIT_NPROC), which the decoders share.
const nproc = 256

// A playback's ffmpeg keeps to its share of the decoders' tasks, with
// maxPlayers of them and the probes'. FFmpeg's defaults start about one a
// core in each codec, filter graph and scaler: 99 for the sample on the
// build host's 32.
func TestPlaybackThreadsWithinTheirShare(t *testing.T) {
	for _, name := range []string{"ffprobe", "ffmpeg"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip("no " + name)
		}
	}
	video, err := os.Open(sampleVideo(t))
	if err != nil {
		t.Fatal(err)
	}
	sound, _ := ring(t)
	s := &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}
	_, p := openPlayer(t, s, 30*time.Second, video, sound)
	p.mu.Lock()
	pid := p.cmd.Process.Pid
	p.mu.Unlock()
	most := 0
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		tasks, _ := os.ReadDir(fmt.Sprintf("/proc/%d/task", pid))
		most = max(most, len(tasks))
	}
	share := nproc / (maxPlayers + cap(probing))
	if most == 0 || most > share {
		t.Fatalf("ffmpeg ran %d threads on %d cores, its share is %d", most, runtime.NumCPU(), share)
	}
	t.Logf("ffmpeg ran %d threads on %d cores, its share is %d", most, runtime.NumCPU(), share)
}
