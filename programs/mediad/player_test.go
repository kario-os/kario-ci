package mediad

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/subproc/subproctest"
	"github.com/kario-os/kario/wire"
)

// sampleVideo is one of the media library's sample videos (examples/videos:
// 15 seconds at 480 pixels wide, with sound; tools/samples.py).
func sampleVideo(t *testing.T) string {
	t.Helper()
	m, _ := filepath.Glob("../../examples/videos/*.webm")
	if len(m) == 0 {
		t.Fatal("no sample video in examples/videos")
	}
	return m[0]
}

func TestPlayerFollowsTheSound(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	sample := sampleVideo(t)
	s := &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}
	open := func(name string) *os.File {
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	res, err := s.handlePlayer("player.probe", nil, []*os.File{open(sample)})
	if err != nil {
		t.Fatal(err)
	}
	fr := res.(wire.Files)
	if info := fr.Result.(probeInfo); info.W != 480 || !info.Sound || info.Dur < 14 {
		t.Fatalf("probe: %+v", info)
	}
	fr.Files[0].Close()

	ringFile, err := audio.NewRingFile("test", audio.Rate*2)
	if err != nil {
		t.Fatal(err)
	}
	mixer, err := audio.MapRing(ringFile)
	if err != nil {
		t.Fatal(err)
	}
	fd, err := syscall.Dup(int(ringFile.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	dup := os.NewFile(uintptr(fd), "ring")
	args, _ := json.Marshal(playerArgs{App: "t", Title: "Wetland", MaxW: 240, MaxH: 240})
	res, err = s.handlePlayer("player.open", args, []*os.File{open(sample), dup})
	if err != nil {
		t.Fatal(err)
	}
	st := res.(playerState)
	if st.W != 240 || st.H != 134 || !st.Sound {
		t.Fatalf("open: %+v", st)
	}
	// The mixer's side: take half a second of sound, then stop taking.
	buf := make([]int16, audio.Rate/2)
	deadline := time.Now().Add(5 * time.Second)
	for got := 0; got < len(buf) && time.Now().Before(deadline); {
		got += mixer.Read(buf[got:])
		time.Sleep(10 * time.Millisecond)
	}
	f := media.NewFrame(240, 134)
	src := s.streams[st.ID]
	p := s.players[st.ID]
	// The picture has a decoder of its own: on a loaded machine its first
	// frame can come after the half second of sound.
	var at float64
	shown := false
	for end := time.Now().Add(5 * time.Second); !shown && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		src(0, f)
		p.mu.Lock()
		at, shown = p.clock(), p.cur != nil
		p.mu.Unlock()
	}
	if at < 0.45 || at > 0.55 || !shown {
		t.Fatalf("after half a second of sound the clock is %.2f s, picture %v", at, shown)
	}
	time.Sleep(300 * time.Millisecond)
	p.mu.Lock()
	still := p.clock()
	p.mu.Unlock()
	if still != at {
		t.Fatalf("the clock ran on (%.2f → %.2f s) while no sound was played", at, still)
	}
	ctl, _ := json.Marshal(playerArgs{Player: st.ID, Op: "seek", At: 10})
	res, err = s.handlePlayer("player.control", ctl, nil)
	if err != nil || res.(playerState).PosMS < 9900 {
		t.Fatalf("seek: %+v %v", res, err)
	}
	cl, _ := json.Marshal(playerArgs{Player: st.ID})
	if _, err := s.handlePlayer("player.close", cl, nil); err != nil {
		t.Fatal(err)
	}
	mixer.Close()
	ringFile.Close()
}

// A decoder that dies before the first picture is a failure with its
// reason, not the end of the video.
func TestPlayerReportsDecoderFailure(t *testing.T) {
	probe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("no ffprobe")
	}
	bin := t.TempDir()
	fake := "#!/bin/sh\necho \"Requested output format 's16le' is not known.\" >&2\nexit 234\n"
	if err := os.WriteFile(bin+"/ffmpeg", []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(probe, bin+"/ffprobe"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	s := &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}
	f, err := os.Open(sampleVideo(t))
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(playerArgs{App: "t", Title: "Wetland", MaxW: 160, MaxH: 120})
	res, err := s.handlePlayer("player.open", args, []*os.File{f})
	if err != nil {
		t.Fatal(err)
	}
	id := res.(playerState).ID
	frame := media.NewFrame(160, 90)
	var st playerState
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		s.streams[id](0, frame)
		p := s.players[id]
		p.mu.Lock()
		st = p.stateLocked()
		p.mu.Unlock()
		if st.State != "playing" {
			break
		}
	}
	if st.State != "failed" || !strings.Contains(st.Error, "s16le") {
		t.Fatalf("decoder failure reported as %+v", st)
	}
}

// logBuf is mediad's log, read while the decoders' goroutines write it.
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func logged(t *testing.T) *logBuf {
	t.Helper()
	b := &logBuf{}
	log.SetOutput(b)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return b
}

// An open refused before the player plays is logged with the app and
// why, without the video's title (the user's name for it): the Shell got
// the error and nothing said what mediad made of the request.
func TestPlayerOpenRefusalLogged(t *testing.T) {
	logs := logged(t)
	t.Setenv("PATH", t.TempDir())
	s := &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(playerArgs{App: "com.phone.gallery", Title: "Holiday at the lake", MaxW: 160, MaxH: 120})
	if _, err := s.handlePlayer("player.open", args, []*os.File{f}); err != errNoDecoder {
		t.Fatalf("open without a decoder: %v", err)
	}
	if _, err := s.handlePlayer("player.open", args, nil); err == nil {
		t.Fatal("open without a video")
	}
	got := logs.String()
	for _, want := range []string{"player for com.phone.gallery not opened: " + errNoDecoder.Error() + "\n", "player for com.phone.gallery not opened: no video\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("no line %q in the log:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Holiday") {
		t.Errorf("the log has the title:\n%s", got)
	}
}

// A seek whose decoder does not start again stops the player: logged.
func TestPlayerSeekRefusalLogged(t *testing.T) {
	logs := logged(t)
	t.Setenv("PATH", t.TempDir())
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	s := &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}
	s.players["play1"] = &player{ID: "play1", App: "com.phone.gallery", Title: "Holiday at the lake", W: 16, H: 16, Dur: 10, file: f, state: "playing"}
	ctl, _ := json.Marshal(playerArgs{Player: "play1", Op: "seek", At: 5})
	if _, err := s.handlePlayer("player.control", ctl, nil); err != errNoDecoder {
		t.Fatalf("seek without a decoder: %v", err)
	}
	got := logs.String()
	if want := "player play1: seek for com.phone.gallery refused: " + errNoDecoder.Error() + "\n"; !strings.Contains(got, want) || strings.Contains(got, "Holiday") {
		t.Fatalf("the log, want %q:\n%s", want, got)
	}
	cl, _ := json.Marshal(playerArgs{Player: "play1"})
	if _, err := s.handlePlayer("player.close", cl, nil); err != nil {
		t.Fatal(err)
	}
}

// decoderPidEnv makes the test binary a mediad probing with an ffprobe that
// never ends, which writes its pid to the file it names.
const decoderPidEnv = "MEDIAD_TEST_DECODER_PID"

// A decoder dies with mediad. Killed while it probed the sample video the
// Shell had just put in the library (TestScenarioPartEnds ends a stack 1–2
// seconds after its start), mediad left ffprobe running with the tests'
// environment, which that test's check that nothing outlives a stack
// counted (2026-11-27).
func TestDecodersDieWithMediad(t *testing.T) {
	if pidFile := os.Getenv(decoderPidEnv); pidFile != "" {
		f, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		_, err = probe(f)
		t.Fatalf("the probe ended: %v", err)
	}
	bin := t.TempDir()
	fake := "#!/bin/sh\necho $$ > \"$" + decoderPidEnv + "\"\nexec sleep 600\n"
	if err := os.WriteFile(filepath.Join(bin, "ffprobe"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	cmd := exec.Command(os.Args[0], "-test.run=^TestDecodersDieWithMediad$", "-test.count=1")
	cmd.Env = append(os.Environ(), decoderPidEnv+"="+pidFile, "PATH="+bin+":"+os.Getenv("PATH"))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	pid := 0
	for deadline := time.Now().Add(10 * time.Second); pid == 0 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		raw, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
	}
	if pid == 0 {
		t.Fatal("ffprobe did not start")
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	// A zombie that init is reaping shows X (dead) for a moment.
	alive := func() bool {
		raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		s := string(raw)
		i := strings.LastIndexByte(s, ')')
		return err == nil && i > 0 && i+2 < len(s) && s[i+2] != 'Z' && s[i+2] != 'X'
	}
	for deadline := time.Now().Add(5 * time.Second); alive() && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	if alive() {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatal("ffprobe outlived mediad")
	}
}

// standIns puts stand-ins for ffprobe or ffmpeg (name and program) first on
// PATH, sets probeLimit × timeoutScale for the test, and returns the file a
// subproctest.StandIn writes its pid to.
func standIns(t *testing.T, limit time.Duration, scale int, progs ...string) string {
	t.Helper()
	bin := t.TempDir()
	for i := 0; i+1 < len(progs); i += 2 {
		if err := os.WriteFile(filepath.Join(bin, progs[i]), []byte(progs[i+1]), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	pidFile := filepath.Join(bin, "pid")
	t.Setenv(subproctest.PidEnv, pidFile)
	oldLimit, oldScale := probeLimit, timeoutScale
	probeLimit, timeoutScale = limit, scale
	t.Cleanup(func() { probeLimit, timeoutScale = oldLimit, oldScale })
	return pidFile
}

// within is handlePlayer's answer, or a failure when it has not come in d.
func within(t *testing.T, d time.Duration, s *server, method string, args json.RawMessage, files []*os.File) (any, error) {
	t.Helper()
	type answer struct {
		res any
		err error
	}
	got := make(chan answer, 1)
	go func() {
		res, err := s.handlePlayer(method, args, files)
		got <- answer{res, err}
	}()
	select {
	case a := <-got:
		return a.res, a.err
	case <-time.After(d):
		t.Fatalf("%s did not answer in %v", method, d)
		return nil, nil
	}
}

// standInPid is the pid the stand-in wrote.
func standInPid(t *testing.T, pidFile string) int {
	t.Helper()
	raw, _ := os.ReadFile(pidFile)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	if pid == 0 {
		t.Fatal("the stand-in did not start")
	}
	return pid
}

// An ffprobe that never ends is killed at its limit times the timeout
// scale, and the open is refused with that reason: mediad put no limit on
// it, the request and the child stayed until mediad ended, and only the
// Shell stopped waiting (wt-videohang).
func TestProbeKilledAtItsLimit(t *testing.T) {
	logs := logged(t)
	pidFile := standIns(t, 200*time.Millisecond, 2, "ffprobe", subproctest.StandIn)
	s := &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(playerArgs{App: "com.phone.gallery", Title: "Holiday at the lake", MaxW: 160, MaxH: 120})
	t0 := time.Now()
	_, err = within(t, 10*time.Second, s, "player.open", args, []*os.File{f})
	took := time.Since(t0)
	if !errors.Is(err, errTooLong) || !strings.Contains(err.Error(), "ffprobe killed after 400ms") {
		t.Fatalf("open: %v", err)
	}
	if took < 400*time.Millisecond {
		t.Fatalf("killed after %v, before its limit times the scale", took)
	}
	if subproctest.Alive(standInPid(t, pidFile)) {
		t.Fatal("ffprobe still runs")
	}
	if want := "player for com.phone.gallery not opened: " + err.Error() + "\n"; !strings.Contains(logs.String(), want) {
		t.Fatalf("no line %q in the log:\n%s", want, logs.String())
	}
}

// A still that does not come is given up at its limit: the probe answers
// without it, and mediad says why.
func TestStillKilledAtItsLimit(t *testing.T) {
	logs := logged(t)
	probed := "#!/bin/sh\necho '{\"streams\":[{\"codec_type\":\"video\",\"width\":32,\"height\":18}],\"format\":{\"duration\":\"3.0\"}}'\n"
	pidFile := standIns(t, 200*time.Millisecond, 1, "ffprobe", probed, "ffmpeg", subproctest.StandIn)
	s := &server{started: time.Now(), streams: map[string]media.Source{}, players: map[string]*player{}}
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	res, err := within(t, 10*time.Second, s, "player.probe", nil, []*os.File{f})
	if info, ok := res.(probeInfo); err != nil || !ok || info.W != 32 || info.Dur != 3 {
		t.Fatalf("probe: %#v %v", res, err)
	}
	if subproctest.Alive(standInPid(t, pidFile)) {
		t.Fatal("ffmpeg still runs")
	}
	if want := "probe: no still from the video: the video took too long to read (ffmpeg killed after 200ms)\n"; !strings.Contains(logs.String(), want) {
		t.Fatalf("no line %q in the log:\n%s", want, logs.String())
	}
}

// picturesEnv makes the test binary an ffmpeg writing the pictures of a
// 16 × 16 video, every byte of a picture its number (mod 251).
const picturesEnv = "MEDIAD_TEST_PICTURES"

// The player hands the pictures the clock has passed back to its decoder: a
// new one for every frame (389 KB at 480 × 270, 15 a second) was nearly all
// of mediad's garbage while a video played, a GC cycle a second.
func TestPlayerReusesPictures(t *testing.T) {
	if os.Getenv(picturesEnv) != "" {
		pix := make([]byte, 16*16*3)
		for n := 0; ; n++ {
			for i := range pix {
				pix[i] = byte(n % 251)
			}
			if _, err := os.Stdout.Write(pix); err != nil {
				os.Exit(0)
			}
		}
	}
	bin := t.TempDir()
	fake := "#!/bin/sh\nexec '" + os.Args[0] + "' '-test.run=^TestPlayerReusesPictures$' -test.count=1\n"
	if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(picturesEnv, "1")
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p := &player{Title: "t", W: 16, H: 16, Dur: 60, file: f, paused: true}
	p.mu.Lock()
	err = p.run()
	p.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		p.mu.Lock()
		p.stopRun()
		p.mu.Unlock()
	}()
	frame := media.NewFrame(16, 16)
	bufs := map[*byte]bool{}
	const shown = 60
	for k := 0; k < shown; k++ {
		for deadline := time.Now().Add(5 * time.Second); len(p.frames) < playerQueue; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("picture %d: the decoder is not ahead", k)
			}
		}
		p.mu.Lock()
		p.wall = p.pausedAt.Add(-time.Duration(float64(k)/playerFPS*float64(time.Second)) - time.Millisecond)
		p.mu.Unlock()
		p.source(0, frame)
		p.mu.Lock()
		cur := p.cur
		p.mu.Unlock()
		if cur == nil || cur.pts != float64(k)/playerFPS {
			t.Fatalf("picture %d: shown %+v", k, cur)
		}
		for _, b := range cur.pix {
			if b != byte(k%251) {
				t.Fatalf("picture %d holds %d", k, b)
			}
		}
		bufs[&cur.pix[0]] = true
	}
	if len(bufs) > playerQueue+3 {
		t.Fatalf("%d pictures shown in %d buffers", shown, len(bufs))
	}
}

// The player's decoder outlives the thread that started it: Linux sends the
// parent-death signal when that thread ends, and Go ends a thread whose
// locked goroutine returns.
func TestPlayerDecoderOutlivesTheThreadThatStartedIt(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p := &player{Title: "t", W: 16, H: 16, file: f}
	subproctest.OnEndingThread(t, func() {
		if err := p.run(); err != nil {
			t.Error(err)
		}
	})
	if p.cmd == nil {
		t.FailNow()
	}
	defer func() {
		_ = p.cmd.Process.Kill()
		for range p.frames {
		}
	}()
	if subproctest.Gone(p.cmd.Process.Pid, 300*time.Millisecond) {
		t.Fatal("ffmpeg ended with the thread that started it")
	}
}
