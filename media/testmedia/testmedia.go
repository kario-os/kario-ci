// Package testmedia makes the media tests' clips (40-testing.md §16):
// three seconds of each format phones play (11-platform-architecture.md
// §18.1), a test picture and a tone, made by the computer's ffmpeg when
// the tests run and never kept in git. FFmpeg encodes neither AMR nor
// HE-AAC: those come from vectors/, made once with opencore-amr,
// vo-amrwbenc and libxaac (vectors/make.sh), and are put in their
// containers by stream copy. The MIDI and ringtone clips, which
// phone-midi synthesizes, are written here (midi.go, ringtones.go).
package testmedia

import (
	"archive/tar"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/media/codecs"
)

//go:embed vectors/*.amr vectors/*.awb vectors/*.aac
var vectors embed.FS

// Manifest is the name of the list of the clips made, beside them.
const Manifest = "manifest.json"

// Seconds is every clip's length.
const Seconds = 3

// Clip is one format's file.
type Clip struct {
	// Name is the file's; its extension is the one phones give it.
	Name string `json:"name"`
	// Format is what a test says of it: "H.264 + AAC in MP4".
	Format string `json:"format"`
	// Video and Audio are the codecs as ffprobe names them; Video is
	// empty for sound alone.
	Video string `json:"video,omitempty"`
	Audio string `json:"audio"`
	// Mime is the type a web server gives it.
	Mime string `json:"mime"`
	// Patented: one of its codecs is behind the image's switch
	// (codecs.Patented).
	Patented bool `json:"patented"`
	// Hz is the tone's pitch; Rate and Channels the sound's coded format.
	Hz       int `json:"hz"`
	Rate     int `json:"rate"`
	Channels int `json:"channels"`
	// Width and Height: the picture's.
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
	// NoWeb: the web view does not play it (MIDI: WebKit's GStreamer has
	// no synthesizer), so the web formats page leaves it out.
	NoWeb bool `json:"no_web,omitempty"`
}

// IsVideo: the clip has a picture.
func (c Clip) IsVideo() bool { return c.Video != "" }

type recipe struct {
	Clip
	vector string        // the sound's file in vectors/; a tone without
	muxer  string        // ffmpeg's -f where the extension does not say
	enc    []string      // the encoders it needs
	gen    func() []byte // the file, written as it is (no ffmpeg run)
}

// The encoders: ffmpeg's arguments and the encoder they need.
var videoEnc = map[string][]string{
	"h264":  {"-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p"},
	"hevc":  {"-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-x265-params", "log-level=error", "-tag:v", "hvc1"},
	"mpeg4": {"-c:v", "mpeg4", "-q:v", "5"},
	"h263":  {"-c:v", "h263", "-q:v", "5"},
	"vp8":   {"-c:v", "libvpx", "-b:v", "400k", "-deadline", "realtime", "-cpu-used", "8"},
	"vp9":   {"-c:v", "libvpx-vp9", "-b:v", "400k", "-deadline", "realtime", "-cpu-used", "8"},
	"av1":   {"-c:v", "libaom-av1", "-b:v", "300k", "-cpu-used", "8", "-row-mt", "1"},
}

var audioEnc = map[string][]string{
	"aac":       {"-c:a", "aac", "-b:a", "96k"},
	"ac3":       {"-c:a", "ac3", "-b:a", "192k"},
	"eac3":      {"-c:a", "eac3", "-b:a", "128k"},
	"mp3":       {"-c:a", "libmp3lame", "-b:a", "128k"},
	"flac":      {"-c:a", "flac"},
	"alac":      {"-c:a", "alac"},
	"opus":      {"-c:a", "libopus", "-b:a", "64k"},
	"vorbis":    {"-c:a", "libvorbis", "-q:a", "3"},
	"pcm_s16le": {"-c:a", "pcm_s16le"},
	"pcm_u8":    {"-c:a", "pcm_u8"},
}

func av(name, format, video, audio, mime string) recipe {
	r := recipe{Clip: Clip{Name: name, Format: format, Video: video, Audio: audio, Mime: mime, Hz: 440, Rate: 48000, Channels: 2, Width: 320, Height: 240}}
	if video == "h263" {
		r.Width, r.Height = 176, 144
	}
	return r
}

func sound(name, format, audio, mime string) recipe {
	return recipe{Clip: Clip{Name: name, Format: format, Audio: audio, Mime: mime, Hz: 440, Rate: 44100, Channels: 2}}
}

// copied is r with its sound from a vector: its pitch, rate and channels.
func copied(r recipe, vector string) recipe {
	r.vector = vector
	switch vector {
	case "tone-amrnb.amr":
		r.Hz, r.Rate, r.Channels = 440, 8000, 1
	case "tone-amrwb.awb":
		r.Hz, r.Rate, r.Channels = 1000, 16000, 1
	case "tone-heaac.aac":
		r.Hz, r.Rate, r.Channels = 1000, 44100, 1
	case "tone-heaacv2.aac":
		r.Hz, r.Rate, r.Channels = 1000, 44100, 2
	}
	return r
}

// synth is a clip phone-midi synthesizes (gen's file), at its rate.
func synth(name, format, mime string, gen func() []byte) recipe {
	r := sound(name, format, "midi", mime)
	r.gen, r.NoWeb = gen, true
	return r
}

func rated(r recipe, rate, channels int) recipe {
	r.Rate, r.Channels = rate, channels
	return r
}

func muxed(r recipe, muxer string) recipe {
	r.muxer = muxer
	return r
}

var recipes = []recipe{
	av("h264-aac.mp4", "H.264 + AAC in MP4", "h264", "aac", "video/mp4"),
	av("hevc-aac.mp4", "HEVC + AAC in MP4", "hevc", "aac", "video/mp4"),
	av("mpeg4-aac.mp4", "MPEG-4 Part 2 + AAC in MP4", "mpeg4", "aac", "video/mp4"),
	copied(av("h263-amrnb.3gp", "H.263 + AMR-NB in 3GP", "h263", "amr_nb", "video/3gpp"), "tone-amrnb.amr"),
	copied(av("mpeg4-amrwb.3gp", "MPEG-4 Part 2 + AMR-WB in 3GP", "mpeg4", "amr_wb", "video/3gpp"), "tone-amrwb.awb"),
	av("h264-aac.mts", "H.264 + AAC in MPEG-TS", "h264", "aac", "video/mp2t"),
	av("h264-ac3.mkv", "H.264 + AC-3 in Matroska", "h264", "ac3", "video/x-matroska"),
	av("hevc-eac3.mp4", "HEVC + E-AC-3 in MP4", "hevc", "eac3", "video/mp4"),
	av("vp8-vorbis.webm", "VP8 + Vorbis in WebM", "vp8", "vorbis", "video/webm"),
	av("vp9-opus.webm", "VP9 + Opus in WebM", "vp9", "opus", "video/webm"),
	av("vp9-opus.mkv", "VP9 + Opus in Matroska", "vp9", "opus", "video/x-matroska"),
	av("av1-opus.webm", "AV1 + Opus in WebM", "av1", "opus", "video/webm"),
	av("av1-opus.mp4", "AV1 + Opus in MP4", "av1", "opus", "video/mp4"),
	av("vp9-aac.mp4", "VP9 + AAC in MP4", "vp9", "aac", "video/mp4"),
	sound("aac-lc.m4a", "AAC-LC in M4A", "aac", "audio/mp4"),
	sound("aac-lc.aac", "AAC-LC in ADTS", "aac", "audio/aac"),
	copied(sound("he-aac.m4a", "HE-AAC in M4A", "aac", "audio/mp4"), "tone-heaac.aac"),
	muxed(copied(sound("he-aac-v2.aac", "HE-AAC v2 in ADTS", "aac", "audio/aac"), "tone-heaacv2.aac"), "adts"),
	copied(sound("amr-nb.amr", "AMR-NB", "amr_nb", "audio/amr"), "tone-amrnb.amr"),
	muxed(copied(sound("amr-wb.awb", "AMR-WB", "amr_wb", "audio/amr-wb"), "tone-amrwb.awb"), "amr"),
	copied(sound("amr-nb.3gp", "AMR-NB in 3GP (an MMS voice note)", "amr_nb", "audio/3gpp"), "tone-amrnb.amr"),
	rated(sound("ac3.ac3", "AC-3", "ac3", "audio/ac3"), 48000, 2),
	rated(sound("eac3.eac3", "E-AC-3", "eac3", "audio/eac3"), 48000, 2),
	sound("mp3.mp3", "MP3", "mp3", "audio/mpeg"),
	sound("flac.flac", "FLAC", "flac", "audio/flac"),
	sound("alac.m4a", "ALAC in M4A", "alac", "audio/mp4"),
	rated(sound("opus.opus", "Opus in Ogg", "opus", "audio/ogg"), 48000, 2),
	sound("vorbis.ogg", "Vorbis in Ogg", "vorbis", "audio/ogg"),
	sound("pcm.wav", "PCM 16-bit in WAV", "pcm_s16le", "audio/wav"),
	rated(sound("pcm-u8.wav", "PCM 8-bit in WAV", "pcm_u8", "audio/wav"), 22050, 1),
	synth("midi.mid", "MIDI (SMF type 1)", "audio/midi", MIDITone),
	synth("xmf-zlib.mxmf", "MIDI in Mobile XMF, packed with zlib", "audio/mobile-xmf", PackedXMFTone),
	synth("rtttl.rtttl", "RTTTL", "audio/midi", RTTTLTone),
	synth("imelody.imy", "iMelody", "audio/imelody", IMelodyTone),
	synth("ota.ota", "OTA (Nokia Smart Messaging)", "audio/midi", OTATone),
}

// Clips lists every clip Make makes.
func Clips() []Clip {
	out := make([]Clip, len(recipes))
	for i, r := range recipes {
		out[i] = r.clip()
	}
	return out
}

func (r recipe) clip() Clip {
	c := r.Clip
	c.Patented = codecs.IsPatented(c.Video) || codecs.IsPatented(c.Audio)
	return c
}

// encoders are what r's ffmpeg run needs of the computer's.
func (r recipe) encoders() []string {
	if r.gen != nil {
		return nil
	}
	var out []string
	if r.Video != "" {
		out = append(out, videoEnc[r.Video][1])
	}
	if r.vector == "" {
		out = append(out, audioEnc[r.Audio][1])
	}
	return out
}

// args are ffmpeg's to make r as out, the vectors in dir.
func (r recipe) args(dir, out string) []string {
	a := []string{"-nostdin", "-v", "error", "-y"}
	if r.Video != "" {
		a = append(a, "-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=%dx%d:rate=25:duration=%d", r.Width, r.Height, Seconds))
	}
	if r.vector != "" {
		a = append(a, "-stream_loop", "2", "-i", filepath.Join(dir, r.vector))
	} else {
		layout := "stereo"
		if r.Channels == 1 {
			layout = "mono"
		}
		a = append(a, "-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=%d:sample_rate=%d:duration=%d,aformat=channel_layouts=%s", r.Hz, r.Rate, Seconds, layout))
	}
	if r.Video != "" {
		a = append(a, "-map", "0:v", "-map", "1:a")
		a = append(a, videoEnc[r.Video]...)
	}
	if r.vector != "" {
		a = append(a, "-c:a", "copy")
	} else {
		a = append(a, audioEnc[r.Audio]...)
	}
	a = append(a, "-t", fmt.Sprint(Seconds))
	if r.muxer != "" {
		a = append(a, "-f", r.muxer)
	}
	return append(a, out)
}

// Encoders are the ffmpeg's encoders.
func Encoders(ff string) (map[string]bool, error) {
	out, err := exec.Command(ff, "-hide_banner", "-encoders").Output()
	if err != nil {
		return nil, fmt.Errorf("%s -encoders: %w", ff, err)
	}
	have := map[string]bool{}
	for _, l := range strings.Split(string(out), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && len(f[0]) == 6 {
			have[f[1]] = true
		}
	}
	return have, nil
}

// Make writes into dir every clip that the ffmpeg ff has the encoders of,
// and the manifest of those: the clips made, and why each other was not.
func Make(ctx context.Context, ff, dir string) ([]Clip, []string, error) {
	have, err := Encoders(ff)
	if err != nil {
		return nil, nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, err
	}
	for _, r := range recipes {
		if r.vector == "" {
			continue
		}
		b, err := vectors.ReadFile("vectors/" + r.vector)
		if err != nil {
			return nil, nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, r.vector), b, 0o644); err != nil {
			return nil, nil, err
		}
	}
	made := make([]bool, len(recipes))
	missing := make([]string, len(recipes))
	errs := make([]error, len(recipes))
	var wg sync.WaitGroup
	slots := make(chan struct{}, max(1, runtime.NumCPU()/2))
	for i, r := range recipes {
		if j := slices.IndexFunc(r.encoders(), func(e string) bool { return !have[e] }); j >= 0 {
			missing[i] = fmt.Sprintf("%s: this ffmpeg has no %s encoder", r.Name, r.encoders()[j])
			continue
		}
		if r.gen != nil {
			errs[i] = os.WriteFile(filepath.Join(dir, r.Name), r.gen(), 0o644)
			made[i] = errs[i] == nil
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			cmd := exec.CommandContext(ctx, ff, r.args(dir, filepath.Join(dir, r.Name))...)
			if out, err := cmd.CombinedOutput(); err != nil {
				errs[i] = fmt.Errorf("%s: ffmpeg %s: %v: %s", r.Name, strings.Join(cmd.Args[1:], " "), err, out)
				return
			}
			made[i] = true
		}()
	}
	wg.Wait()
	for _, r := range recipes {
		if r.vector != "" {
			os.Remove(filepath.Join(dir, r.vector))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, nil, err
	}
	var clips []Clip
	var skipped []string
	for i, r := range recipes {
		if made[i] {
			clips = append(clips, r.clip())
		} else if missing[i] != "" {
			skipped = append(skipped, missing[i])
		}
	}
	b, err := json.MarshalIndent(clips, "", "\t")
	if err != nil {
		return nil, nil, err
	}
	return clips, skipped, os.WriteFile(filepath.Join(dir, Manifest), append(b, '\n'), 0o644)
}

// WriteTar writes the manifest and the clips in dir as a tar, the
// selftest's disk of them (yocto/qemu-selftest.sh), which the guest
// unpacks into /run/phone-testmedia (selftest-boot.sh).
func WriteTar(w io.Writer, dir string, clips []Clip) error {
	tw := tar.NewWriter(w)
	names := []string{Manifest}
	for _, c := range clips {
		names = append(names, c.Name)
	}
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		h := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(b)), ModTime: time.Unix(0, 0), Format: tar.FormatUSTAR}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if _, err := tw.Write(b); err != nil {
			return err
		}
	}
	return tw.Close()
}

// Read is the manifest of the clips in dir.
func Read(dir string) ([]Clip, error) {
	b, err := os.ReadFile(filepath.Join(dir, Manifest))
	if err != nil {
		return nil, err
	}
	var clips []Clip
	return clips, json.Unmarshal(b, &clips)
}

// GuestDir is where a QEMU selftest machine has the clips: make testmedia
// writes them as a tar that yocto/qemu-selftest.sh gives the machine as a
// disk of its own, unpacked there by selftest-boot.sh.
const GuestDir = "/run/phone-testmedia"

// Want is what the phone must do with a clip, by the codecs its image
// decodes (codecs.Decodes).
type Want string

const (
	// Play: its picture and its sound.
	Play Want = "play"
	// Refuse: its picture is left out, or, a clip without one, its sound.
	Refuse Want = "refuse"
	// Silent: its picture without its sound, which is left out.
	Silent Want = "silent"
)

// Want is what the image must do with c.
func (c Clip) Want() Want {
	switch {
	case c.IsVideo() && !codecs.Decodes(c.Video), !c.IsVideo() && !codecs.Decodes(c.Audio):
		return Refuse
	case !codecs.Decodes(c.Audio):
		return Silent
	}
	return Play
}
