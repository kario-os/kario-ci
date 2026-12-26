package testmedia_test

import (
	"archive/tar"
	"bytes"
	"compress/zlib"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kario-os/kario/audio/musicfile"
	"github.com/kario-os/kario/media/codecs"
	"github.com/kario-os/kario/media/testmedia"
	"github.com/kario-os/kario/media/testmedia/testmediatest"
	"github.com/kario-os/kario/web/formatpage"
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
			if codec != "" && !slices.Contains(codecs.Free, codecs.Name(codec)) && !slices.Contains(codecs.Synthesized, codec) && !codecs.IsPatented(codec) {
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
	for _, a := range []string{"aac", "amrnb", "amrwb", "ac3", "eac3", "mp3", "flac", "alac", "opus", "vorbis", "pcm_s16le", "pcm_u8", "midi"} {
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

// aacProfiles are the profiles ffprobe may read in a clip's AAC: AAC-LC
// from FFmpeg's encoder, and the vectors' HE-AAC with its SBR. FFmpeg's
// decoder takes a mono HE-AAC without an explicit signal (ADTS, and the
// M4A muxed from it) for v2, as it may carry parametric stereo, so v1's
// reads as either.
var aacProfiles = map[string][]string{"he-aac.m4a": {"HE-AAC", "HE-AACv2"}, "he-aac-v2.aac": {"HE-AACv2"}}

// TestMake: each clip made is what the list says it is, as ffprobe reads
// it (the clips phone-midi synthesizes, which FFmpeg does not read, as
// the music library does), and the tar holds them all.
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
		if c.Audio == "midi" {
			i, err := musicfile.Probe(filepath.Join(dir, c.Name))
			if err != nil || i.Codec != musicfile.MIDI || i.Frames != int64(testmedia.Seconds*i.Rate) || i.Rate != c.Rate {
				t.Errorf("%s: %+v, %v", c.Name, i, err)
			}
			continue
		}
		out, err := exec.Command(probe, "-v", "error", "-show_entries", "stream=codec_type,codec_name,profile,width,height,sample_rate,channels:format=duration",
			"-of", "json", filepath.Join(dir, c.Name)).Output()
		if err != nil {
			t.Errorf("%s: ffprobe: %v", c.Name, err)
			continue
		}
		var p struct {
			Streams []struct {
				Type     string `json:"codec_type"`
				Codec    string `json:"codec_name"`
				Profile  string `json:"profile"`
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
				want, ok := aacProfiles[c.Name]
				if !ok {
					want = []string{"LC"}
				}
				if s.Codec == "aac" && !slices.Contains(want, s.Profile) {
					t.Errorf("%s: AAC profile %q, want one of %q", c.Name, s.Profile, want)
				}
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

// TestChecklists: the 6T's and QCM6490's checklists (docs/45 §14.138,
// docs/46 §13.3, Chinese and English) give what the phone prints of the
// test media as this list makes it: testmedia's last line, the files the
// tar unpacks into (the clips and the manifest), the selftest's
// PHONE-FORMATS lines on an image with the patented codecs and on one
// without, and the web formats page's count. A clip added or taken away
// fails here until they say so: until 2026-12-22 docs/45 said 31 files
// while the tar had 36 (phone-midi's five clips came on 2026-12-21).
func TestChecklists(t *testing.T) {
	clips := testmedia.Clips()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, testmedia.Manifest), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range clips {
		if err := os.WriteFile(filepath.Join(dir, c.Name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if err := testmedia.WriteTar(&buf, dir, clips); err != nil {
		t.Fatal(err)
	}
	files := 0
	for tr := tar.NewReader(&buf); ; files++ {
		if _, err := tr.Next(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	formats := func(patented []string) []string {
		defer codecs.Pretend(patented)()
		video, music := map[testmedia.Want]int{}, map[testmedia.Want]int{}
		for _, c := range clips {
			if c.IsVideo() {
				video[c.Want()]++
			} else {
				music[c.Want()]++
			}
		}
		return []string{fmt.Sprintf("videos: %d to play, %d without their sound, %d refused", video[testmedia.Play], video[testmedia.Silent], video[testmedia.Refuse]),
			fmt.Sprintf("music: %d to play, %d left out", music[testmedia.Play], music[testmedia.Refuse])}
	}
	lines := append(formats(codecs.Patented), formats(nil)...)
	list := regexp.MustCompile(`const clips = (\[.*?\]), LIMIT`).FindStringSubmatch(formatpage.Page(clips, testmedia.Pictures))
	var page []json.RawMessage
	if list == nil || json.Unmarshal([]byte(list[1]), &page) != nil {
		t.Fatal("the formats page has no list of clips")
	}
	tool := fmt.Sprintf("testmedia: %d of %d clips", len(clips), len(clips))
	heading := regexp.MustCompile(`(?m)^##+ `)
	for _, d := range []struct{ path, section string }{
		{"../../docs/45-6t-checklist.md", "14.138"}, {"../../docs/en/45-6t-checklist.md", "14.138"},
		{"../../docs/46-qcm6490-checklist.md", "13.3"}, {"../../docs/en/46-qcm6490-checklist.md", "13.3"},
	} {
		raw, err := os.ReadFile(d.path)
		if err != nil {
			t.Fatal(err)
		}
		at := strings.TrimPrefix(d.path, "../../") + " §" + d.section
		s := string(raw)
		i := strings.Index(s, "\n### "+d.section+" ")
		if i < 0 {
			t.Fatalf("%s: no such section", at)
		}
		s = s[i+1:]
		if j := heading.FindStringIndex(s[4:]); j != nil {
			s = s[:4+j[0]]
		}
		titles := regexp.MustCompile(`Formats(?: 1/|: all )(\d+)`).FindAllStringSubmatch(s, -1)
		if len(titles) == 0 {
			t.Errorf("%s gives no count of the formats page", at)
		}
		for _, m := range titles {
			if m[1] != strconv.Itoa(len(page)) {
				t.Errorf("%s: %q, the formats page has %d clips and photos", at, m[0], len(page))
			}
		}
		if d.section != "14.138" {
			continue
		}
		if got := regexp.MustCompile(`testmedia: \d+ of \d+ clips`).FindAllString(s, -1); len(got) == 0 || slices.ContainsFunc(got, func(g string) bool { return g != tool }) {
			t.Errorf("%s: %q, want %q", at, got, tool)
		}
		if m := regexp.MustCompile("(?m)^  - (?:\u7b2c 1 \u6b65\uff1a|Step 1: )(\\d+)").FindStringSubmatch(s); m == nil || m[1] != strconv.Itoa(files) {
			t.Errorf("%s step 1: %q, the tar has %d files (the clips and %s)", at, m, files, testmedia.Manifest)
		}
		if got := regexp.MustCompile("(?:videos|music): \\d+ to play[^`]*").FindAllString(s, -1); !slices.Equal(got, lines) {
			t.Errorf("%s step 2: %q, want %q", at, got, lines)
		}
	}
}

// TestMIDITone: the MIDI clip is a type 1 file of a tempo track and one
// held A4 on MIDIProgram, Seconds long. Before 2026-12-21 there was none.
func TestMIDITone(t *testing.T) {
	b := testmedia.MIDITone()
	if !bytes.HasPrefix(b, []byte("MThd\x00\x00\x00\x06\x00\x01\x00\x02\x01\xe0")) {
		t.Fatalf("header % x", b[:min(len(b), 14)])
	}
	if bytes.Count(b, []byte("MTrk")) != 2 {
		t.Errorf("%d tracks", bytes.Count(b, []byte("MTrk")))
	}
	if !bytes.Contains(b, []byte{0xc0, testmedia.MIDIProgram, 0x00, 0x90, 69}) || !bytes.Contains(b, []byte{0x96, 0x40, 0x80, 69}) {
		t.Errorf("no A4 held 2880 ticks: % x", b)
	}
	c := clipNamed(t, "midi.mid")
	if c.Audio != "midi" || !c.NoWeb || c.Patented || c.Hz != 440 || c.Rate != 44100 || c.Want() != testmedia.Play {
		t.Errorf("the MIDI clip %+v", c)
	}
}

func clipNamed(t *testing.T, name string) testmedia.Clip {
	t.Helper()
	for _, k := range testmedia.Clips() {
		if k.Name == name {
			return k
		}
	}
	t.Fatalf("no clip %s", name)
	return testmedia.Clip{}
}

// TestRingtoneClips: the ringtone clips (RTTTL, iMelody, OTA) and the
// packed Mobile XMF one are each a held A4 that phone-midi synthesizes,
// in the format's own terms: a whole A in octave 4 at 80 beats a minute,
// the OTA one in the scale whose A is 440 Hz, the iMelody and OTA ones
// at full volume (RTTTL has no volume, EAS plays it at full); the XMF one
// MIDITone packed with zlib. Before 2026-12-21 there were none.
func TestRingtoneClips(t *testing.T) {
	if got := string(testmedia.RTTTLTone()); got != "Test tone 440 Hz:d=1,o=4,b=80:a\n" {
		t.Errorf("RTTTL %q", got)
	}
	imy := "BEGIN:IMELODY\r\nVERSION:1.2\r\nFORMAT:CLASS1.0\r\nNAME:Test tone 440 Hz\r\nBEAT:80\r\nSTYLE:S1\r\nVOLUME:V15\r\nMELODY:a0\r\nEND:IMELODY\r\n"
	if got := string(testmedia.IMelodyTone()); got != imy {
		t.Errorf("iMelody %q", got)
	}
	// Two commands (ringing tone, sound), a basic song of OTATitle, one
	// pattern of five instructions: tempo 80, legato, scale 1, volume 15,
	// a whole A.
	ota := testmedia.OTATone()
	bits := 8 + 8 + 7 + 3 + 4 + 8*len(testmedia.OTATitle) + 8 + 17 + 8 + 5 + 5 + 7 + 12
	if !bytes.HasPrefix(ota, []byte{0x02, 0x4a, 0x3a}) || len(ota) != (bits+7)/8 {
		t.Errorf("OTA % x", ota)
	}
	x := testmedia.PackedXMFTone()
	z := bytes.Index(x, []byte{0x78, 0x9c})
	if !bytes.HasPrefix(x, []byte("XMF_2.00\x00\x00\x00\x02\x00\x00\x00\x01")) || z < 0 {
		t.Fatalf("XMF % x", x)
	}
	r, err := zlib.NewReader(bytes.NewReader(x[z:]))
	if err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(r); err != nil || !bytes.Equal(b, testmedia.MIDITone()) {
		t.Errorf("XMF: % x, %v", b, err)
	}
	for _, name := range []string{"xmf-zlib.mxmf", "rtttl.rtttl", "imelody.imy", "ota.ota"} {
		c := clipNamed(t, name)
		if c.Audio != "midi" || !c.NoWeb || c.Patented || c.Hz != 440 || c.Rate != 44100 || c.Want() != testmedia.Play {
			t.Errorf("%+v", c)
		}
	}
}
