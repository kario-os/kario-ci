package hifi

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/kario-os/kario/audio/dsd"
	"github.com/kario-os/kario/audio/dsd/dsdtest"
	"github.com/kario-os/kario/audio/musicfile"
)

// The sample music in audio/testdata (scripts/stage.sh installs it for the
// selftest, named by titles.tsv): a hi-res FLAC, an album as one FLAC with
// a GBK cue sheet, and a DSD64 DSF kept as its header and one period of
// its tone (stage.sh repeats the period: 1-bit samples do not compress).
// Then the codecs audiod hands to ffmpeg (codecSamples) and a DFF of
// coded DST frames, kept as its header and one frame.
// KARIO_UPDATE_TESTDATA=1 makes them again with the host's ffmpeg; the
// APE sample also needs MAC=<Monkey's Audio's mac> (testdata/README.md).

const testdata = "../testdata"

// codecSample is a few seconds of a format audiod decodes through ffmpeg:
// a beep, then digital silence (source), no tags (the staged file's name
// is its title). Each has a length of its own: the selftest tells by the
// time on the screen which one plays.
type codecSample struct {
	file, label             string
	bits, rate, channels, s int
	enc                     []string // ffmpeg's codec arguments; nil: mac
}

var codecSamples = []codecSample{
	{"beep.m4a", "ALAC 16/44.1", 16, 44100, 2, 5, []string{"-c:a", "alac"}},
	{"beep.ape", "APE 16/44.1", 16, 44100, 1, 6, nil},
	// ffmpeg's encoder stores 24-bit samples as 32-bit ones.
	{"beep.wv", "WavPack 16/48", 16, 48000, 2, 7, []string{"-c:a", "wavpack"}},
}

// source is the sample's signal, interleaved, in integers only (as
// apeSample's): a tenth of a second of a 1 kHz parabola wave at -12 dBFS
// fading in and out over 10 ms, the same on every channel.
func (c codecSample) source() []int32 {
	const turn = 1 << 16
	full := int64(1) << (c.bits - 1)
	beep, fade := c.rate/10, int64(c.rate/100)
	out := make([]int32, c.rate*c.s*c.channels)
	for i := 0; i < beep; i++ {
		ph := int64(i) * 1000 * turn / int64(c.rate) % turn
		p := ph % (turn / 2)
		v := full * p * (turn/2 - p) / (turn / 2 * turn / 2) * min(int64(i), int64(beep-i), fade) / fade
		if ph >= turn/2 {
			v = -v
		}
		for ch := 0; ch < c.channels; ch++ {
			out[i*c.channels+ch] = int32(v)
		}
	}
	return out
}

// dstPeriods is the DST sample's length in frames (stage.sh doubles its
// period 11 times): 27.3 s.
const dstPeriods = 2048

// s32Any takes S32_LE only, mono or stereo (s32Card's is stereo).
var s32Any = Caps{Alts: []Alt{{Formats: []string{"S32_LE"}, MinCh: 1, MaxCh: 2, MinRate: 8000, MaxRate: 384000}}}

// pcmWAV is a WAV file of interleaved samples of bits (16 or 24).
func pcmWAV(bits, rate, channels int, s []int32) []byte {
	var b bytes.Buffer
	le := binary.LittleEndian
	bps := bits / 8
	data := len(s) * bps
	b.WriteString("RIFF")
	binary.Write(&b, le, uint32(36+data))
	b.WriteString("WAVEfmt ")
	binary.Write(&b, le, uint32(16))
	binary.Write(&b, le, uint16(1))
	binary.Write(&b, le, uint16(channels))
	binary.Write(&b, le, uint32(rate))
	binary.Write(&b, le, uint32(rate*channels*bps))
	binary.Write(&b, le, uint16(channels*bps))
	binary.Write(&b, le, uint16(bits))
	b.WriteString("data")
	binary.Write(&b, le, uint32(data))
	for _, v := range s {
		for k := 0; k < bps; k++ {
			b.WriteByte(byte(v >> (8 * k)))
		}
	}
	return b.Bytes()
}

// The cue sheet, its text in GBK as Chinese rippers write it.
const albumCue = "REM GENRE \"\u793a\u4f8b\"\r\nREM DATE 2026\r\nPERFORMER \"Kario\"\r\nTITLE \"\u793a\u4f8b\u4e13\u8f91\"\r\n" +
	"FILE \"\u793a\u4f8b\u4e13\u8f91.flac\" WAVE\r\n" +
	"  TRACK 01 AUDIO\r\n    TITLE \"C \u97f3\"\r\n    INDEX 01 00:00:00\r\n" +
	"  TRACK 02 AUDIO\r\n    TITLE \"E \u97f3\"\r\n    INDEX 01 00:01:45\r\n" +
	"  TRACK 03 AUDIO\r\n    TITLE \"G \u97f3\"\r\n    INDEX 01 00:03:15\r\n"

const (
	dsfPeriods = 2048 // stage.sh doubles the period 11 times
	dsfTone    = 441  // a whole number of DSD64 bytes a period (800)
)

func TestUpdateTestdata(t *testing.T) {
	if os.Getenv("KARIO_UPDATE_TESTDATA") == "" {
		t.Skip("KARIO_UPDATE_TESTDATA=1 makes the sample music again")
	}
	run := func(args ...string) {
		if out, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v %s", err, out)
		}
	}
	// A beep, then digital silence (FLAC stores that in a few bytes).
	run("-f", "lavfi", "-i", "aevalsrc=0.45*sin(2*PI*1000*t)*max(0\\,min(1\\,min(t\\,0.6-t)*40)):s=96000:d=2.5", "-ac", "2",
		"-sample_fmt", "s32", "-bits_per_raw_sample", "24", "-compression_level", "12",
		"-metadata", "title=\u793a\u4f8b\u97f3 \u9ad8\u89e3\u6790", "-metadata", "artist=Kario", filepath.Join(testdata, "hires.flac"))
	tones := "0.4*sin(2*PI*if(lt(t\\,1.6)\\,523.25\\,if(lt(t\\,3.2)\\,659.25\\,783.99))*t)*min(1\\,min(mod(t\\,1.6)\\,1.6-mod(t\\,1.6))*50)"
	run("-f", "lavfi", "-i", "aevalsrc="+tones+":s=44100:d=4.8", "-ac", "2", "-sample_fmt", "s16", "-compression_level", "12",
		"-metadata", "album=\u793a\u4f8b\u4e13\u8f91", "-metadata", "artist=Kario", filepath.Join(testdata, "album.flac"))
	cue, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(albumCue))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(testdata, "album.cue"), cue, 0o644)
	per := dsd.Base / 8 / dsfTone
	warm := dsdtest.Tone(dsd.Base, 1, 5*float64(per*8)/dsd.Base, []float64{dsfTone}, 0.5)
	period := warm[4*per : 5*per]
	file := dsdtest.DSF(dsd.Base, 1, bytes.Repeat(period, dsfPeriods), nil)
	os.WriteFile(filepath.Join(testdata, "tone441.dsf.head"), file[:92], 0o644)
	os.WriteFile(filepath.Join(testdata, "tone441.dsf.period"), file[92:92+per], 0o644)
	mac := os.Getenv("MAC")
	for _, c := range codecSamples {
		src, out := filepath.Join(t.TempDir(), "src.wav"), filepath.Join(testdata, c.file)
		os.WriteFile(src, pcmWAV(c.bits, c.rate, c.channels, c.source()), 0o644)
		os.Remove(out)
		switch {
		case c.enc != nil:
			run(append(append([]string{"-i", src}, c.enc...), "-map_metadata", "-1", "-fflags", "+bitexact", out)...)
		case mac == "":
			t.Errorf("MAC=<Monkey's Audio's mac> makes %s", c.file)
		default:
			if b, err := exec.Command(mac, src, out, "-c2000").CombinedOutput(); err != nil {
				t.Fatalf("mac: %v %s", err, b)
			}
		}
	}
	silence := bytes.Repeat([]byte{dsd.Silence}, dsd.FrameBytes*2)
	dff := dsdtest.DFFCoded(dsd.Base, 2, bytes.Repeat(silence, dstPeriods))
	at := bytes.Index(dff, []byte("DSTF"))
	n := int(binary.BigEndian.Uint64(dff[at+4:]))
	frame := dff[at : at+12+n+n%2]
	if !bytes.Equal(dff[at:], bytes.Repeat(frame, dstPeriods)) {
		t.Fatal("the DST sample is not its header and the same frame repeated")
	}
	os.WriteFile(filepath.Join(testdata, "dst.dff.head"), dff[:at], 0o644)
	os.WriteFile(filepath.Join(testdata, "dst.dff.period"), frame, 0o644)
}

// The decoders' samples are what they say they are, and ffmpeg makes of
// each its signal exactly (silence, for the DST frames).
func TestCodecSamples(t *testing.T) {
	if _, err := exec.LookPath(FFmpeg); err != nil {
		t.Skip("no ffmpeg")
	}
	for _, c := range codecSamples {
		p := filepath.Join(testdata, c.file)
		i, err := musicfile.Probe(p)
		if err != nil || i.Label() != c.label || i.LenMS() != int64(c.s)*1000 || i.Tags.Title != "" || i.Tags.Album != "" {
			t.Fatalf("%s: %s %d ms %+v %v", c.file, i.Label(), i.LenMS(), i.Tags, err)
		}
		if c.enc == nil {
			needAPE(t)
		}
		s, err := Open(Spec{Path: p}, Options{}, 0)
		if err != nil {
			t.Fatal(err)
		}
		plan := Negotiate(s.Native(), s32Any, 1, "")
		got := unpackS32(drain(t, s, plan, 1))
		s.Close()
		want := c.source()
		if !plan.BitPerfect || len(got) != len(want) {
			t.Fatalf("%s: %v, %d samples of %d", c.file, plan, len(got), len(want))
		}
		for k := range want {
			if got[k] != want[k]<<(32-c.bits) {
				t.Fatalf("%s: sample %d %#x, want %#x", c.file, k, got[k], want[k]<<(32-c.bits))
			}
		}
	}
	dir := t.TempDir()
	head, err1 := os.ReadFile(filepath.Join(testdata, "dst.dff.head"))
	period, err2 := os.ReadFile(filepath.Join(testdata, "dst.dff.period"))
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	dff := filepath.Join(dir, "dst.dff")
	os.WriteFile(dff, append(head, bytes.Repeat(period, dstPeriods)...), 0o644)
	i, err := musicfile.Probe(dff)
	if err != nil || i.Label() != "DFF DST DSD64" || i.LenMS() != dstPeriods*1000/dsd.FramesPerSecond || i.Tags.Title != "" {
		t.Fatalf("the DFF stage.sh builds: %s %d ms %+v %v", i.Label(), i.LenMS(), i.Tags, err)
	}
	if len(period) > 100 || period[12]&0x80 == 0 {
		t.Fatalf("the DST sample's frame: %d bytes, %#x first", len(period), period[12])
	}
	s, err := Open(Spec{Path: dff}, Options{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	plan := Negotiate(s.Native(), virtio, 1, DSDPCM)
	pcm := unpackS32(drain(t, s, plan, 1))
	if want := dstPeriods * plan.Rate / dsd.FramesPerSecond * 2; len(pcm) != want {
		t.Fatalf("the DST sample plays %d samples at %d Hz, want %d", len(pcm), plan.Rate, want)
	}
	// What ffmpeg makes of DSD silence starts at about -52 dBFS and settles
	// lower.
	lo, hi := slices.Min(pcm), slices.Max(pcm)
	if hi > 1<<23 || lo < -1<<23 {
		t.Fatalf("the DST sample's silence goes from %#x to %#x", lo, hi)
	}
}

func TestSampleMusic(t *testing.T) {
	dir := t.TempDir()
	head, err1 := os.ReadFile(filepath.Join(testdata, "tone441.dsf.head"))
	period, err2 := os.ReadFile(filepath.Join(testdata, "tone441.dsf.period"))
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	dsf := filepath.Join(dir, "tone.dsf")
	os.WriteFile(dsf, append(head, bytes.Repeat(period, dsfPeriods)...), 0o644)
	i, err := musicfile.Probe(dsf)
	if err != nil || i.Label() != "DSF DSD64" || i.LenMS() != 4643 {
		t.Fatalf("the DSF stage.sh builds: %+v %v", i, err)
	}
	s, err := Open(Spec{Path: dsf}, Options{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	pcm := unpackS32(drain(t, s, Negotiate(s.Native(), virtio, 1, DSDPCM), 1))
	s.Close()
	x := make([]float64, 0, 88200)
	for k := len(pcm) / 2; k < len(pcm) && len(x) < cap(x); k++ {
		x = append(x, float64(pcm[k])/(1<<31))
	}
	if f := dominant(x, 176400); math.Abs(f-dsfTone) > 3 {
		t.Fatalf("the DSD sample plays %.1f Hz", f)
	}
	h, err := musicfile.Probe(filepath.Join(testdata, "hires.flac"))
	if err != nil || h.Label() != "FLAC 24/96" || h.Tags.Title != "\u793a\u4f8b\u97f3 \u9ad8\u89e3\u6790" {
		t.Fatalf("hires.flac: %+v %v", h, err)
	}
	ts, err := musicfile.Tracks(filepath.Join(testdata, "album.cue"))
	if err != nil || len(ts) != 3 || ts[1].Title != "E \u97f3" || ts[0].Album != "\u793a\u4f8b\u4e13\u8f91" || ts[0].Frames != 70560 {
		t.Fatalf("album.cue: %+v %v", ts, err)
	}
}
