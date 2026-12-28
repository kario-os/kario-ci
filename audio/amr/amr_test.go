package amr_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/amr"
	"github.com/kario-os/kario/audio/amr/amrtest"
	"github.com/kario-os/kario/media/codecs"
	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/media/decoder/decodertest"
	"github.com/kario-os/kario/mms"
)

func TestMain(m *testing.M) {
	decodertest.Run()
	os.Exit(m.Run())
}

// plain runs phone-amrenc unconfined, as a user who is not root does
// without phone-sandbox; as root, through the launcher.
func plain(t *testing.T) decoder.Config {
	if os.Geteuid() == 0 {
		return decoder.Config{Launcher: decodertest.Launcher(t)}
	}
	return decoder.Config{}
}

// frames is how many 12.2 kbit/s frames the AMR file b holds, failing t
// where it is not such a file.
func frames(t *testing.T, b []byte) int {
	t.Helper()
	d, ok := mms.AMRLength(b)
	if !ok || !bytes.HasPrefix(b, []byte(amr.Magic)) || (len(b)-len(amr.Magic))%amr.FrameBytes != 0 {
		t.Fatalf("not an AMR-NB file: % x", b[:min(len(b), 16)])
	}
	for i := len(amr.Magic); i < len(b); i += amr.FrameBytes {
		if b[i] != 0x3c {
			t.Fatalf("frame %d's header %#x, not 12.2 kbit/s", (i-len(amr.Magic))/amr.FrameBytes, b[i])
		}
	}
	return int(d / (amr.FrameMS * time.Millisecond))
}

// phone-audiod's microphone's sound, 48 kHz mono, comes out an AMR-NB file
// at 12.2 kbit/s as long as it, brought down to 8 kHz (the filter's
// 2 ms of delay at its end); 8 kHz sound goes as it is.
func TestEncode(t *testing.T) {
	amrtest.Use(t)
	for _, c := range []struct {
		rate int
		want int
	}{
		{audio.Rate, 76},
		{amr.Rate, 75},
	} {
		b, err := amr.Encode(context.Background(), plain(t), amrtest.Tone(c.rate, 700, 1500*time.Millisecond), c.rate)
		if err != nil {
			t.Fatal(err)
		}
		if n := frames(t, b); n != c.want {
			t.Errorf("at %d Hz: %d frames, want %d", c.rate, n, c.want)
		}
	}
}

// The writer takes the recording's limit and no more: what fitted is the
// file.
func TestWriterLimit(t *testing.T) {
	amrtest.Use(t)
	var b bytes.Buffer
	w, err := amr.NewWriter(context.Background(), plain(t), &b, amr.Rate, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	tone := amrtest.Tone(amr.Rate, 700, 2*time.Second)
	var werr error
	for i := 0; i < len(tone) && werr == nil; i += 1000 {
		werr = w.Write(tone[i : i+1000])
	}
	if !errors.Is(werr, amr.ErrTooLong) {
		t.Errorf("2 s in a writer of 1 s: %v", werr)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if n := frames(t, b.Bytes()); n != 50 {
		t.Errorf("%d frames, want 50", n)
	}
}

// An image built without the patented formats has no encoder, and the API
// says so without starting anything; nor does a device without the
// program, and a service running as root runs none unconfined.
func TestNoEncoder(t *testing.T) {
	launcher, runs := decodertest.Recorder(t)
	dec := decoder.Config{Launcher: launcher}
	undo := codecs.PretendEncoders(nil)
	err := amr.Check(dec)
	if !errors.Is(err, amr.ErrNoEncoder) || !strings.Contains(err.Error(), "without the patented formats") {
		t.Errorf("Check on an image without the patented formats: %v", err)
	}
	if _, err := amr.NewWriter(context.Background(), dec, &bytes.Buffer{}, audio.Rate, time.Minute); !errors.Is(err, amr.ErrNoEncoder) {
		t.Errorf("NewWriter there: %v", err)
	}
	if _, err := amr.Encode(context.Background(), dec, make([]int16, 800), amr.Rate); !errors.Is(err, amr.ErrNoEncoder) {
		t.Errorf("Encode there: %v", err)
	}
	undo()
	defer codecs.PretendEncoders(codecs.PatentedEncoders)()
	old := amr.Program
	amr.Program = filepath.Join(t.TempDir(), "phone-amrenc")
	if err := amr.Check(dec); !errors.Is(err, amr.ErrNoEncoder) {
		t.Errorf("Check without the program: %v", err)
	}
	amr.Program = old
	if got := decodertest.Launches(t, runs); len(got) != 0 {
		t.Errorf("started %+v", got)
	}
	amrtest.Use(t)
	if err := amr.Check(decoder.Config{Root: true}); !errors.Is(err, decoder.ErrUnconfined) {
		t.Errorf("Check as root without phone-sandbox: %v", err)
	}
}

func TestBadInput(t *testing.T) {
	for _, rate := range []int{0, 44100, 4000} {
		if _, err := amr.Encode(context.Background(), decoder.Config{}, make([]int16, 100), rate); err == nil {
			t.Errorf("sound at %d Hz coded", rate)
		}
	}
	if _, err := amr.NewWriter(context.Background(), decoder.Config{}, &bytes.Buffer{}, amr.Rate, 0); err == nil {
		t.Error("a writer of no length")
	}
}

// phone-amrenc runs as the decoders do: through their launcher, with
// their policy, its CPU time bounded by the recording's length; in the
// real one (Landlock, the apps' seccomp filter without sockets) it still
// codes, its own filter on top.
func TestSandboxed(t *testing.T) {
	program := amrtest.Use(t)
	launcher, runs := decodertest.Recorder(t)
	if _, err := amr.Encode(context.Background(), decoder.Config{Launcher: launcher}, make([]int16, 4000), amr.Rate); err != nil {
		t.Fatal(err)
	}
	got := decodertest.Launches(t, runs)
	want := decoder.Config{Root: os.Geteuid() == 0}.Policy(program, 11500*time.Millisecond)
	if len(got) != 1 || !reflect.DeepEqual(got[0].Policy, want) || !reflect.DeepEqual(got[0].Args, []string{program, "12200"}) {
		t.Fatalf("launched %+v, want %+v", got, want)
	}
	b, err := amr.Encode(context.Background(), decoder.Config{Launcher: decodertest.Launcher(t)}, amrtest.Tone(audio.Rate, 700, time.Second), audio.Rate)
	if err != nil {
		t.Fatal(err)
	}
	if n := frames(t, b); n != 51 {
		t.Errorf("%d frames in the sandbox, want 51", n)
	}
}

// A failing phone-amrenc's own words are the error.
func TestEncoderFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("as root a stand-in runs only through the launcher")
	}
	stand := filepath.Join(t.TempDir(), "phone-amrenc")
	if err := os.WriteFile(stand, []byte("#!/bin/sh\ncat > /dev/null\necho 'phone-amrenc: encoder: no frame' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := amr.Program
	amr.Program = stand
	defer func() { amr.Program = old }()
	if _, err := amr.Encode(context.Background(), decoder.Config{}, make([]int16, 800), amr.Rate); err == nil || err.Error() != "phone-amrenc: encoder: no frame" {
		t.Fatalf("err %v", err)
	}
}

// The program itself: a bit rate by its argument, a last part of a frame
// filled up, no sound no frame, and a rate it does not know refused.
func TestProgram(t *testing.T) {
	program := amrtest.Use(t)
	run := func(stdin []byte, args ...string) ([]byte, string, error) {
		cmd := exec.Command(program, args...)
		cmd.Stdin = bytes.NewReader(stdin)
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		return out.Bytes(), errb.String(), err
	}
	out, _, err := run(make([]byte, 320), "4750")
	if err != nil || len(out) != 6+13 || out[6] != 0x04 {
		t.Errorf("4.75 kbit/s: % x %v", out, err)
	}
	out, _, err = run(make([]byte, 330))
	if err != nil || len(out) != 6+2*32 || out[6] != 0x3c || out[6+32] != 0x3c {
		t.Errorf("a frame and a part: % x %v", out, err)
	}
	if out, _, err = run(nil); err != nil || string(out) != amr.Magic {
		t.Errorf("no sound: %q %v", out, err)
	}
	if _, msg, err := run(nil, "64000"); err == nil || !strings.Contains(msg, "not an AMR-NB bit rate") {
		t.Errorf("64000: %q %v", msg, err)
	}
}
