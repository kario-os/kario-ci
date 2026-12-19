package testmedia_test

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/media/codecs"
	"github.com/kario-os/kario/media/testmedia"
	"github.com/kario-os/kario/media/testmedia/testmediatest"
)

// TestClips: the list has each format the inventory names
// (11-platform-architecture.md §18.1) once, the patented flag is the
// switch's, and every codec is one of the image's.
func TestClips(t *testing.T) {
	seen := map[string]bool{}
	var video, audio []string
	for _, c := range testmedia.Clips() {
		if seen[c.Name] {
			t.Errorf("%s twice", c.Name)
		}
		seen[c.Name] = true
		for _, codec := range []string{c.Video, c.Audio} {
			if codec != "" && !slices.Contains(codecs.Free, codecs.Name(codec)) && !codecs.IsPatented(codec) {
				t.Errorf("%s: %s is no codec of the image's", c.Name, codec)
			}
		}
		if want := codecs.IsPatented(c.Video) || codecs.IsPatented(c.Audio); c.Patented != want {
			t.Errorf("%s: patented %v", c.Name, c.Patented)
		}
		if c.IsVideo() {
			video = append(video, c.Video)
		}
		audio = append(audio, codecs.Name(c.Audio))
	}
	for _, v := range []string{"h264", "hevc", "mpeg4", "h263", "vp8", "vp9", "av1"} {
		if !slices.Contains(video, v) {
			t.Errorf("no clip of %s video", v)
		}
	}
	for _, a := range []string{"aac", "amrnb", "amrwb", "ac3", "eac3", "mp3", "flac", "alac", "opus", "vorbis", "pcm_s16le", "pcm_u8"} {
		if !slices.Contains(audio, a) {
			t.Errorf("no clip of %s sound", a)
		}
	}
}

// TestWant: a phone whose image decodes every codec plays every clip; one
// without the patented ones refuses a clip whose picture (or, without
// one, whose sound) is patented and plays a royalty-free picture without
// its patented sound.
func TestWant(t *testing.T) {
	for _, c := range testmedia.Clips() {
		if w := c.Want(); w != testmedia.Play {
			t.Errorf("all codecs: %s: %s", c.Name, w)
		}
	}
	defer codecs.Pretend(nil)()
	want := map[string]testmedia.Want{"h264-aac.mp4": testmedia.Refuse, "vp9-aac.mp4": testmedia.Silent, "vp9-opus.webm": testmedia.Play,
		"aac-lc.m4a": testmedia.Refuse, "amr-nb.3gp": testmedia.Refuse, "mp3.mp3": testmedia.Play, "pcm-u8.wav": testmedia.Play}
	for _, c := range testmedia.Clips() {
		w := c.Want()
		if exp, ok := want[c.Name]; ok && w != exp {
			t.Errorf("royalty-free: %s: %s, want %s", c.Name, w, exp)
		}
		if (w == testmedia.Play) == c.Patented {
			t.Errorf("royalty-free: %s (patented %v): %s", c.Name, c.Patented, w)
		}
	}
}

// TestMake: each clip made is what the list says it is, as ffprobe reads
// it, and the tar holds them all.
func TestMake(t *testing.T) {
	dir, clips := testmediatest.For(t)
	probe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("no ffprobe")
	}
	if len(clips) < len(testmedia.Clips())/2 {
		t.Fatalf("%d clips made of %d", len(clips), len(testmedia.Clips()))
	}
	got, err := testmedia.Read(dir)
	if err != nil || len(got) != len(clips) {
		t.Fatalf("manifest: %d clips, %v", len(got), err)
	}
	for _, c := range clips {
		out, err := exec.Command(probe, "-v", "error", "-show_entries", "stream=codec_type,codec_name,width,height,sample_rate,channels:format=duration",
			"-of", "json", filepath.Join(dir, c.Name)).Output()
		if err != nil {
			t.Errorf("%s: ffprobe: %v", c.Name, err)
			continue
		}
		var p struct {
			Streams []struct {
				Type     string `json:"codec_type"`
				Codec    string `json:"codec_name"`
				W        int    `json:"width"`
				H        int    `json:"height"`
				Rate     string `json:"sample_rate"`
				Channels int    `json:"channels"`
			} `json:"streams"`
			Format struct {
				Duration string `json:"duration"`
			} `json:"format"`
		}
		if err := json.Unmarshal(out, &p); err != nil {
			t.Fatal(err)
		}
		var v, a string
		for _, s := range p.Streams {
			switch s.Type {
			case "video":
				v = s.Codec
				if s.W != c.Width || s.H != c.Height {
					t.Errorf("%s: %dx%d", c.Name, s.W, s.H)
				}
			case "audio":
				a = s.Codec
			}
		}
		if v != c.Video || a != c.Audio {
			t.Errorf("%s: ffprobe reads %q + %q, want %q + %q", c.Name, v, a, c.Video, c.Audio)
		}
		if !strings.HasPrefix(p.Format.Duration, "2.") && !strings.HasPrefix(p.Format.Duration, "3.") && p.Format.Duration != "N/A" {
			t.Errorf("%s: %s s long", c.Name, p.Format.Duration)
		}
	}
	var buf bytes.Buffer
	if err := testmedia.WriteTar(&buf, dir, clips); err != nil {
		t.Fatal(err)
	}
	if buf.Len()%512 != 0 {
		t.Errorf("tar of %d bytes, not whole blocks of a disk", buf.Len())
	}
	tr := tar.NewReader(&buf)
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		if want, _ := os.ReadFile(filepath.Join(dir, h.Name)); !bytes.Equal(b, want) {
			t.Errorf("%s differs in the tar", h.Name)
		}
		names = append(names, h.Name)
	}
	if len(names) != len(clips)+1 || names[0] != testmedia.Manifest {
		t.Errorf("tar holds %q", names)
	}
}
