package audiod

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/hifi"
	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/media/decoder/decodertest"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// apeTrack is the Monkey's Audio sample of hifi's tests, 0.3 s at
// 44.1 kHz: a format audiod leaves to ffmpeg, its length read in Go.
const apeTrack = "../../audio/hifi/testdata/tone16.ape"

// useFFmpeg runs the hi-fi ffmpeg as c says, a stand-in with the script
// as the program.
func useFFmpeg(t *testing.T, c decoder.Config, script string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	oldC, oldF := hifi.Decoders, hifi.FFmpeg
	hifi.Decoders, hifi.FFmpeg = c, p
	t.Cleanup(func() { hifi.Decoders, hifi.FFmpeg = oldC, oldF })
}

// playMusic asks d to play the track at path for the music app, the
// Shell's ref for it being ref, and stops it at the test's end.
func playMusic(t *testing.T, d *daemon, path, ref string) (audio.Stream, error) {
	t.Helper()
	params, _ := json.Marshal(playArgs{App: "com.phone.music", Name: "tone", Category: audio.Media,
		Track: &hifi.Spec{Path: path, Media: "music:tone16.ape", Ref: ref}})
	res, err := d.handle(svc.AudioPlay, params)
	if err != nil {
		return audio.Stream{}, err
	}
	st := res.(audio.Stream)
	t.Cleanup(func() { _, _ = d.m.Control(st.ID, "stop") })
	return st, nil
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

// A track ffmpeg decodes goes to it through the launcher with the
// decoders' policy and a CPU time from the file's length (what it may use
// on every core for as long as the sound lasts, and 30 s), and ffmpeg
// reads the file handed to it through its fd protocol, at the start and
// after a seek. It ran unconfined, as root on the phone, on music from
// anywhere.
func TestHiFiThroughTheLauncher(t *testing.T) {
	launcher, launches := decodertest.Recorder(t)
	useFFmpeg(t, decoder.Config{Launcher: launcher}, "#!/bin/sh\nexit 0\n")
	d := &daemon{m: audio.NewMixer(), rec: &recordings{}}
	st, err := playMusic(t, d, apeTrack, "")
	if err != nil {
		t.Fatal(err)
	}
	// A seek ends the run before, maybe before the launcher noted it.
	launched(t, launches, 1)
	ctl, _ := json.Marshal(controlArgs{ID: st.ID, Op: ui.OpSeek, AtMS: 100})
	if _, err := d.handle(svc.AudioControl, ctl); err != nil {
		t.Fatal(err)
	}
	got := launched(t, launches, 2)
	if len(got) != 2 {
		t.Fatalf("%d decoders ran through the launcher, want ffmpeg at the start and after the seek: %+v", len(got), got)
	}
	cpu := 300*time.Millisecond*time.Duration(runtime.NumCPU()) + 30*time.Second
	for i, r := range got {
		if len(r.Args) == 0 || r.Args[0] != hifi.FFmpeg {
			t.Errorf("run %d: %q, want %s", i, r.Args, hifi.FFmpeg)
			continue
		}
		want := decoder.Config{Root: os.Geteuid() == 0}.Policy(r.Args[0], cpu)
		if !reflect.DeepEqual(r.Policy, want) || r.Policy.CPU != uint64(decoder.CPULimit(cpu)/time.Second) || !r.Policy.NoSockets {
			t.Errorf("run %d's policy %+v, want %+v", i, r.Policy, want)
		}
		if !follows(r.Args, "-fd", "3", "-i", "fd:") || slices.Contains(r.Args, "/dev/fd/3") {
			t.Errorf("run %d reads %q, want the fd it was handed", i, r.Args)
		}
		if !follows(r.Args, "-f", "s32le", "-c:a", "pcm_s32le", "pipe:1") {
			t.Errorf("run %d's output: %q", i, r.Args)
		}
	}
	if !follows(got[1].Args, "-ss", "0.100000", "-fd", "3") {
		t.Errorf("the seek's run: %q", got[1].Args)
	}
}

// As root without phone-sandbox a track ffmpeg decodes does not open, and
// says why, in the log too; no ffmpeg starts.
func TestHiFiNotUnconfinedAsRoot(t *testing.T) {
	b := logged(t)
	started := filepath.Join(t.TempDir(), "started")
	t.Setenv("AUDIOD_TEST_STARTED", started)
	useFFmpeg(t, decoder.Config{Root: true}, "#!/bin/sh\n: > \"$AUDIOD_TEST_STARTED\"\n")
	d := &daemon{m: audio.NewMixer(), rec: &recordings{}}
	if _, err := playMusic(t, d, apeTrack, "0a1b2c3d"); !errors.Is(err, decoder.ErrUnconfined) {
		t.Errorf("play: %v, want %v", err, decoder.ErrUnconfined)
	}
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			t.Fatal("ffmpeg ran unconfined as root")
		}
	}
	line := "phone-audiod: com.phone.music: music 0a1b2c3d not opened: ffmpeg does not run as root unconfined (no phone-sandbox)"
	if !strings.Contains(b.String(), line) {
		t.Errorf("no line %q in the log:\n%s", line, b)
	}
}

// A music track whose decoder fails is logged as "music stopped" with
// ffmpeg's reason through the mixer as straight to the card, and through
// the mixer with a next track queued, that it plays. Through the mixer
// audiod logged nothing of it, so the selftest's log checks caught such
// a failure only when the music went straight to the card.
func TestMusicFailureLogged(t *testing.T) {
	launcher, _ := decodertest.Recorder(t)
	useFFmpeg(t, decoder.Config{Launcher: launcher}, "#!/bin/sh\necho 'Invalid data found when processing input' >&2\nexit 1\n")
	const stopped = "phone-audiod: music stopped: ffmpeg: Invalid data found when processing input"
	for _, c := range []struct {
		name string
		out  sink
		next bool
		want string
	}{
		{"mixer, next queued", &deadSink{}, true, stopped + "; the next track plays"},
		{"mixer, last track", &deadSink{}, false, stopped},
		{"straight to the card", &nullSink{}, false, stopped},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := logged(t)
			d := &daemon{m: audio.NewMixer(), rec: &recordings{}}
			a := playArgs{App: "com.phone.music", Name: "tone", Category: audio.Media,
				Track: &hifi.Spec{Path: apeTrack, Media: "music:tone16.ape", Ref: "0a1b2c3d"}}
			if c.next {
				a.Next = &hifi.Spec{Path: wav(t, 44100, 4410), Media: "music:a.wav", Ref: "5e6f7a8b"}
			}
			params, _ := json.Marshal(a)
			if _, err := d.handle(svc.AudioPlay, params); err != nil {
				t.Fatal(err)
			}
			p := newPlayer(d.m, c.out, nil, d.rec)
			for end := time.Now().Add(10 * time.Second); len(d.m.State()) > 0; p.step() {
				if time.Now().After(end) {
					t.Fatal("the music does not end")
				}
			}
			var got []string
			for _, l := range lines(b) {
				if strings.Contains(l, "music stopped") {
					got = append(got, l)
				}
			}
			if len(got) != 1 || !strings.HasSuffix(got[0], c.want) {
				t.Errorf("logged %q, want one line %q:\n%s", got, c.want, b)
			}
		})
	}
}

// Music whose ffmpeg has decoded nothing yet (starting in its sandbox on
// a loaded phone) does not hold audiod up, through the mixer as straight
// to the card: the player's ticks and the streams' state answer at once,
// the music playing, buffering at 0:00, and then its sound plays to the
// end. audiod waited for ffmpeg there, holding its mixer, every other
// sound, and the state the music app's clock and the selftest's `audio`
// step read: the clock stood still, then jumped.
func TestMusicDoesNotWaitForFFmpeg(t *testing.T) {
	launcher, _ := decodertest.Recorder(t)
	const hold = 2 * time.Second
	useFFmpeg(t, decoder.Config{Launcher: launcher}, fmt.Sprintf("#!/bin/sh\nsleep %g\nexec head -c 1000000 /dev/zero\n", hold.Seconds()))
	for _, o := range []struct {
		name string
		out  sink
	}{{"mixer", &deadSink{}}, {"straight to the card", &nullSink{}}} {
		t.Run(o.name, func(t *testing.T) {
			d := &daemon{m: audio.NewMixer(), rec: &recordings{}}
			started := time.Now()
			st, err := playMusic(t, d, apeTrack, "")
			if err != nil {
				t.Fatal(err)
			}
			if !st.Buffering || st.PosMS != 0 {
				t.Errorf("as it starts the stream is %+v, want it buffering at 0", st)
			}
			p := newPlayer(d.m, o.out, nil, d.rec)
			heard := false
			for end := time.Now().Add(5 * hold); ; time.Sleep(5 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("the music does not end")
				}
				t0 := time.Now()
				p.step()
				all := d.m.State()
				if took := time.Since(t0); took > hold/2 {
					t.Fatalf("a tick and the state took %v: audiod waited for ffmpeg", took)
				}
				i := slices.IndexFunc(all, func(s audio.Stream) bool { return s.ID == st.ID })
				if i < 0 {
					break
				}
				s := all[i]
				switch {
				case s.State != ui.PlayPlaying:
					t.Fatalf("the music is %+v, want it playing", s)
				case time.Since(started) < hold/2 && (s.PosMS != 0 || !s.Buffering):
					t.Fatalf("before ffmpeg's sound the music is %+v, want it buffering at 0", s)
				case s.PosMS > 0 && !s.Buffering:
					heard = true
				}
			}
			if !heard {
				t.Error("ffmpeg's sound did not play")
			}
		})
	}
}

// A track that stops on a file it cannot read (a cue sheet's next file)
// is logged without the file's path: the user's names for folders and
// songs.
func TestMusicStopReasonHasNoPath(t *testing.T) {
	err := fmt.Errorf("next segment: %w", &fs.PathError{Op: "open", Path: "/home/u/Music/Secret Song/CD2.flac", Err: syscall.ENOENT})
	if got, want := stopReason(err), "cannot read the file: no such file or directory"; got != want {
		t.Errorf("stopReason %q, want %q", got, want)
	}
	if got, want := stopReason(errors.New("ffmpeg: Invalid data found when processing input")), "ffmpeg: Invalid data found when processing input"; got != want {
		t.Errorf("stopReason %q, want %q", got, want)
	}
}

// A queued track that does not open (its file is gone, its ffmpeg is
// refused as root without phone-sandbox, its header is not music) is
// logged when the stream comes to it, through the mixer as straight to
// the card, as a track that did not open: one "not opened" line naming
// it by the Shell's ref, without its folder or file name (a header's
// error has the name in it). The music app then plays it itself, which
// fails the same way, and that is not logged again. The queue dropped it
// without a line.
func TestQueuedTrackNotOpenedLogged(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Secret Album")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ape, err := os.ReadFile(apeTrack)
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"Secret Song.ape": ape, "Secret Song.flac": []byte("not a FLAC stream")} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name string
		file string
		root bool
		why  string
	}{
		{"no file", "Secret Song.wav", false, "cannot read the file: no such file or directory"},
		{"ffmpeg refused", "Secret Song.ape", true, "ffmpeg does not run as root unconfined (no phone-sandbox)"},
		{"not music", "Secret Song.flac", false, "the decoder failed"},
	} {
		for _, o := range []struct {
			name string
			out  sink
		}{{"mixer", &deadSink{}}, {"straight to the card", &nullSink{}}} {
			t.Run(c.name+", "+o.name, func(t *testing.T) {
				useFFmpeg(t, decoder.Config{Root: c.root}, "#!/bin/sh\nexit 0\n")
				b := logged(t)
				d := &daemon{m: audio.NewMixer(), rec: &recordings{}}
				queued := filepath.Join(dir, c.file)
				params, _ := json.Marshal(playArgs{App: "com.phone.music", Name: "tone", Category: audio.Media,
					Track: &hifi.Spec{Path: wav(t, 44100, 4410), Media: "music:a.wav", Ref: "0a1b2c3d"},
					Next:  &hifi.Spec{Path: queued, Media: "music:secret", Ref: "5e6f7a8b"}})
				if _, err := d.handle(svc.AudioPlay, params); err != nil {
					t.Fatal(err)
				}
				p := newPlayer(d.m, o.out, nil, d.rec)
				for i := 0; len(d.m.State()) > 0; i++ {
					if i > 500 {
						t.Fatal("the music does not end")
					}
					p.step()
				}
				told := func() []string {
					var got []string
					for _, l := range lines(b) {
						if strings.Contains(l, "not opened") || strings.Contains(l, "music stopped") {
							got = append(got, l)
						}
					}
					return got
				}
				want := "phone-audiod: com.phone.music: music 5e6f7a8b not opened: " + c.why
				if got := told(); len(got) != 1 || !strings.HasSuffix(got[0], want) {
					t.Fatalf("logged %q, want one line %q:\n%s", got, want, b)
				}
				if _, err := playMusic(t, d, queued, "5e6f7a8b"); err == nil {
					t.Fatal("the queued track opened when played itself")
				}
				if got := told(); len(got) != 1 {
					t.Errorf("logged %q, want the one line: played itself it failed for the same reason:\n%s", got, b)
				}
				if strings.Contains(b.String(), "Secret") {
					t.Errorf("the log names the folder or the file:\n%s", b)
				}
			})
		}
	}
}
