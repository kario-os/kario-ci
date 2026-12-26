package musicfile

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/audio/dsd"
	"github.com/kario-os/kario/audio/dsd/dsdtest"
	"github.com/kario-os/kario/i18n/i18ntest"
)

func ffmpeg(t *testing.T, out string, args ...string) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	all := append([]string{"-v", "error", "-y"}, args...)
	if b, err := exec.Command("ffmpeg", append(all, out)...).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot make %s here: %v %s", filepath.Base(out), err, b)
	}
}

const src = "aevalsrc=0.5*sin(440*2*PI*t)|0.5*sin(660*2*PI*t):d=1.5"

func TestProbeFormats(t *testing.T) {
	dir := t.TempDir()
	meta := []string{"-metadata", "title=\u7a7a\u5c71\u65b0\u96e8", "-metadata", "artist=Kario", "-metadata", "album=Tests", "-metadata", "track=3/9"}
	cases := []struct {
		file      string
		args      []string
		container string
		codec     string
		rate      int
		bits      int
		float     bool
		tags      bool
	}{
		{"a.flac", []string{"-ar", "96000", "-sample_fmt", "s32", "-bits_per_raw_sample", "24"}, "FLAC", FLAC, 96000, 24, false, true},
		{"b.wav", []string{"-ar", "44100", "-c:a", "pcm_s16le"}, "WAV", PCM, 44100, 16, false, false},
		{"c.wav", []string{"-ar", "192000", "-c:a", "pcm_s24le"}, "WAV", PCM, 192000, 24, false, false},
		{"d.wav", []string{"-ar", "48000", "-c:a", "pcm_s32le"}, "WAV", PCM, 48000, 32, false, false},
		{"e.wav", []string{"-ar", "88200", "-c:a", "pcm_f32le"}, "WAV", PCM, 88200, 32, true, false},
		{"f.aiff", []string{"-ar", "44100", "-c:a", "pcm_s24be", "-write_id3v2", "1"}, "AIFF", PCM, 44100, 24, false, true},
		{"g.m4a", []string{"-ar", "96000", "-c:a", "alac", "-sample_fmt", "s32p"}, "M4A", ALAC, 96000, 24, false, true},
		{"h.wv", []string{"-ar", "48000", "-c:a", "wavpack", "-sample_fmt", "s16p"}, "WV", WavPack, 48000, 16, false, true},
		{"i.mp3", []string{"-ar", "44100", "-b:a", "128k"}, "MP3", MP3, 44100, 16, false, true},
		{"j.ogg", []string{"-ar", "44100", "-c:a", "libvorbis"}, "Ogg", Vorbis, 44100, 16, false, true},
		{"k.opus", []string{"-c:a", "libopus"}, "Opus", Opus, 48000, 16, false, true},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			p := filepath.Join(dir, c.file)
			ffmpeg(t, p, append(append([]string{"-f", "lavfi", "-i", src}, c.args...), meta...)...)
			i, err := Probe(p)
			if err != nil {
				t.Fatal(err)
			}
			if i.Container != c.container || i.Codec != c.codec || i.Rate != c.rate || i.Bits != c.bits || i.Float != c.float || i.Channels != 2 {
				t.Fatalf("%+v", i)
			}
			// Lossy codecs pad their last frame; lossless ones are exact.
			want := int64(1.5 * float64(c.rate))
			slack := int64(0)
			if c.codec == MP3 || c.codec == Vorbis || c.codec == Opus {
				slack = int64(c.rate / 20)
			}
			if d := i.Frames - want; d < -slack || d > slack {
				t.Fatalf("%d frames, want %d", i.Frames, want)
			}
			if c.tags && (i.Tags.Title != "\u7a7a\u5c71\u65b0\u96e8" || i.Tags.Artist != "Kario" || i.Tags.Album != "Tests" || i.Tags.Track != 3) {
				t.Fatalf("tags %+v", i.Tags)
			}
		})
	}
}

func TestLabels(t *testing.T) {
	for want, i := range map[string]Info{
		"FLAC 24/96":    {Codec: FLAC, Rate: 96000, Bits: 24},
		"FLAC 16/44.1":  {Codec: FLAC, Rate: 44100, Bits: 16},
		"WAV 32f/88.2":  {Container: "WAV", Codec: PCM, Rate: 88200, Bits: 32, Float: true},
		"DSF DSD64":     {Container: "DSF", Codec: DSD, Rate: dsd.Base, Bits: 1},
		"DFF DSD128":    {Container: "DFF", Codec: DSD, Rate: 2 * dsd.Base, Bits: 1},
		"SACD DSD64":    {Container: "SACD", Codec: DST, Rate: dsd.Base, Bits: 1},
		"MP3 44.1 kHz":  {Codec: MP3, Rate: 44100, Bits: 16},
		"ALAC 24/192":   {Codec: ALAC, Rate: 192000, Bits: 24},
		"DFF DST DSD64": {Container: "DFF", Codec: DST, Rate: dsd.Base, Bits: 1},
	} {
		if got := i.Label(); got != want {
			t.Errorf("%+v: %q, want %q", i, got, want)
		}
	}
}

func TestAPEHeader(t *testing.T) {
	le := binary.LittleEndian
	// A 3.99 descriptor and header.
	b := make([]byte, 52+24)
	copy(b, "MAC ")
	le.PutUint16(b[4:], 3990)
	le.PutUint32(b[8:], 52)
	le.PutUint32(b[12:], 24)
	h := b[52:]
	le.PutUint16(h[0:], 2000)
	le.PutUint32(h[4:], 73728)
	le.PutUint32(h[8:], 1000)
	le.PutUint32(h[12:], 11)
	le.PutUint16(h[16:], 24)
	le.PutUint16(h[18:], 2)
	le.PutUint32(h[20:], 96000)
	// The header before 3.98, with no frame length in it: that follows
	// from the version and the compression level.
	old := func(version, level, flags, ch, rate, total, final int) []byte {
		b := make([]byte, 32)
		copy(b, "MAC ")
		le.PutUint16(b[4:], uint16(version))
		le.PutUint16(b[6:], uint16(level))
		le.PutUint16(b[8:], uint16(flags))
		le.PutUint16(b[10:], uint16(ch))
		le.PutUint32(b[12:], uint32(rate))
		le.PutUint32(b[24:], uint32(total))
		le.PutUint32(b[28:], uint32(final))
		return b
	}
	for _, c := range []struct {
		name           string
		head           []byte
		rate, bits, ch int
		frames         int64
	}{
		{"3.99", b, 96000, 24, 2, 10*73728 + 1000},
		{"3.97 24-bit", old(3970, 2000, 8, 2, 96000, 3, 1000), 96000, 24, 2, 2*73728*4 + 1000},
		{"3.92", old(3920, 3000, 0, 2, 44100, 4, 500), 44100, 16, 2, 3*73728 + 500},
		{"3.80 extra high", old(3800, 4000, 0, 1, 22050, 2, 7), 22050, 16, 1, 73728 + 7},
		{"3.80 8-bit", old(3800, 2000, 1, 2, 8000, 5, 9000), 8000, 8, 2, 4*9216 + 9000},
	} {
		p := filepath.Join(t.TempDir(), "x.ape")
		os.WriteFile(p, append(c.head, make([]byte, 100)...), 0o644)
		i, err := Probe(p)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if i.Codec != APE || i.Rate != c.rate || i.Bits != c.bits || i.Channels != c.ch || i.Frames != c.frames {
			t.Fatalf("%s: %+v", c.name, i)
		}
	}
}

// Files of the reference encoder (Monkey's Audio 13.50, file version
// 3.99), which audio/hifi decodes.
func TestAPEFiles(t *testing.T) {
	for _, c := range []struct {
		file, label string
		frames      int64
		title       string
		track       int
	}{
		{"tone16.ape", "APE 16/44.1", 13230, "\u7a7a\u5c71\u65b0\u96e8", 2},
		{"tone24.ape", "APE 24/192", 76800, "APE 24/192", 3},
	} {
		i, err := Probe(filepath.Join("..", "hifi", "testdata", c.file))
		if err != nil {
			t.Fatal(err)
		}
		if i.Container != "APE" || i.Codec != APE || i.Label() != c.label || i.Channels != 2 || i.Float || i.Frames != c.frames {
			t.Fatalf("%s: %+v", c.file, i)
		}
		g := i.Tags
		if g.Title != c.title || g.Artist != "Kario" || g.Album != "APE samples" || g.Track != c.track || g.TrackTotal != 9 || g.Date != "2026" {
			t.Fatalf("%s: tags %+v", c.file, g)
		}
	}
}

func TestDSDFiles(t *testing.T) {
	dir := t.TempDir()
	frames := dsdtest.Tone(dsd.Base, 2, 0.1, []float64{1000}, 0.5)
	id3 := []byte("ID3\x03\x00\x00\x00\x00\x00\x12TIT2\x00\x00\x00\x08\x00\x00\x00DSD one")
	os.WriteFile(filepath.Join(dir, "a.dsf"), dsdtest.DSF(dsd.Base, 2, frames, id3), 0o644)
	os.WriteFile(filepath.Join(dir, "b.dff"), dsdtest.DFF(2*dsd.Base, 2, frames, false, false, "DFF title", "Who"), 0o644)
	os.WriteFile(filepath.Join(dir, "c.dff"), dsdtest.DFF(dsd.Base, 2, frames, true, true, "", ""), 0o644)
	i, err := Probe(filepath.Join(dir, "a.dsf"))
	if err != nil || i.Codec != DSD || i.Frames != int64(len(frames)/2*8) || i.Tags.Title != "DSD one" || i.Label() != "DSF DSD64" {
		t.Fatalf("DSF %+v %v", i, err)
	}
	i, err = Probe(filepath.Join(dir, "b.dff"))
	if err != nil || i.Rate != 2*dsd.Base || i.Tags.Title != "DFF title" || i.Tags.Artist != "Who" {
		t.Fatalf("DFF %+v %v", i, err)
	}
	i, err = Probe(filepath.Join(dir, "c.dff"))
	if err != nil || i.Codec != DST || i.LenMS() < 100 || i.LenMS() > 120 {
		t.Fatalf("DST DFF %+v %v", i, err)
	}
}

func TestCueAlbum(t *testing.T) {
	i18ntest.SetLang(t, "en")
	dir := t.TempDir()
	album := filepath.Join(dir, "Album.flac")
	ffmpeg(t, album, "-f", "lavfi", "-i", "sine=f=500:d=9", "-ar", "44100", "-metadata", "album=From tags")
	sheet := "\ufeffPERFORMER \"\u97e9\u7ea2\"\r\nTITLE \"\u5929\u8def\"\r\nREM DATE 2005\r\nFILE \"CDImage.wav\" WAVE\r\n" +
		"  TRACK 01 AUDIO\r\n    TITLE \"\u4e00\"\r\n    INDEX 01 00:00:00\r\n" +
		"  TRACK 02 AUDIO\r\n    TITLE \"\u4e8c\"\r\n    INDEX 00 00:02:50\r\n    INDEX 01 00:03:00\r\n" +
		"  TRACK 03 AUDIO\r\n    INDEX 01 00:07:37\r\n"
	cuePath := filepath.Join(dir, "Album.cue")
	os.WriteFile(cuePath, []byte(sheet), 0o644)
	ts, err := Tracks(cuePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 3 || ts[0].Title != "\u4e00" || ts[0].Artist != "\u97e9\u7ea2" || ts[0].Album != "\u5929\u8def" || ts[1].Number != 2 || ts[2].Title != "Track 03" {
		t.Fatalf("%+v", ts)
	}
	if ts[0].Frames != 3*44100 || ts[1].Frames != 4*44100+37*588 || ts[0].Frames+ts[1].Frames+ts[2].Frames != 9*44100 {
		t.Fatalf("lengths %d %d %d", ts[0].Frames, ts[1].Frames, ts[2].Frames)
	}
	if ts[1].Segments[0].Start != 3*44100 || ts[1].Segments[0].Path != album || len(ts[0].Uses) != 1 || ts[0].Uses[0] != album {
		t.Fatalf("segments %+v uses %v", ts[1].Segments, ts[0].Uses)
	}
	if ts[0].Info.Label() != "FLAC 16/44.1" {
		t.Fatal(ts[0].Info.Label())
	}
	os.WriteFile(filepath.Join(dir, "evil.cue"), []byte("FILE \"../../etc/passwd\" WAVE\nTRACK 01 AUDIO\nINDEX 01 00:00:00\n"), 0o644)
	if _, err := Tracks(filepath.Join(dir, "evil.cue")); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("a sheet naming a file outside its folder: %v", err)
	}
}

func TestSACDTracks(t *testing.T) {
	p := filepath.Join(t.TempDir(), "disc.iso")
	tone := dsdtest.Tone(dsd.Base, 2, 0.2, []float64{500}, 0.5)
	os.WriteFile(p, dsdtest.SACD("Disc", "Band", dsdtest.Area{Channels: 2, Tracks: []dsdtest.Track{{Title: "One", Frames: tone}, {Frames: tone}}}), 0o644)
	ts, err := Tracks(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 2 || ts[0].Title != "One" || ts[0].Album != "Disc" || ts[0].Artist != "Band" || ts[1].Index != 2 || ts[0].Area != AreaStereo ||
		ts[0].Info.Label() != "SACD DSD64" || ts[0].LenMS() != 200 {
		t.Fatalf("%+v", ts)
	}
	mc := filepath.Join(t.TempDir(), "mc.iso")
	os.WriteFile(mc, dsdtest.SACD("MC", "", dsdtest.Area{Channels: 6, Speakers: 4, DST: true, Tracks: []dsdtest.Track{{Title: "Surround", Frames: dsdtest.Tone(dsd.Base, 6, 0.1, []float64{500}, 0.4)}}}), 0o644)
	ts, err = Tracks(mc)
	if err != nil || len(ts) != 1 || ts[0].Area != AreaMulti || ts[0].Info.Codec != DST || ts[0].Info.Channels != 6 {
		t.Fatalf("multichannel only: %+v %v", ts, err)
	}
}

func TestTestdata(t *testing.T) {
	for _, name := range []string{"tone440.mp3", "tone520.opus", "tone660.ogg"} {
		i, err := Probe(filepath.Join("..", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		if i.Frames == 0 || i.Channels == 0 {
			t.Fatalf("%s: %+v", name, i)
		}
	}
	// MPEG-2 Layer III: FFmpeg's to decode (audio/hifi); refused before
	// 2026-12-19.
	if i, err := Probe(filepath.Join("..", "testdata", "mpeg2-22khz.mp3")); err != nil || i.Rate != 22050 || i.Frames == 0 {
		t.Fatalf("MPEG-2 MP3: %+v %v", i, err)
	}
}
