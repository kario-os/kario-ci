// Package codecs says which formats the device decodes and which of the
// patented ones it records (11-platform-architecture.md §18.1). FFmpeg
// decodes them for phone-mediad, phone-audiod and the web view alike:
// every format phones play, less the patented ones an image leaves out
// (yocto/kas/no-patented-codecs.yml), and with them their encoders. The
// image lists the patented ones it has in File (phone-codecs).
package codecs

import (
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// File is phone-codecs': a line "patented:" and the patented codecs the
// image decodes, a line "patented-encoders:" and those it records.
const File = "/usr/share/phone/codecs"

// Patented are the codecs behind the switch, as ffprobe names them:
// H.264, HEVC, MPEG-4 Part 2, H.263, AAC, AC-3, E-AC-3, AMR-NB and AMR-WB.
var Patented = []string{"h264", "hevc", "mpeg4", "h263", "aac", "ac3", "eac3", "amrnb", "amrwb"}

// AMRNB is AMR-NB as Patented names it.
const AMRNB = "amrnb"

// PatentedEncoders are the encoders behind the switch: AMR-NB, MMS's
// voice notes (phone-amrenc, package audio/amr).
var PatentedEncoders = []string{AMRNB}

// Free are the royalty-free codecs every image decodes (the phone section
// of yocto/kas/phone-qemuarm64.yml): VP8, VP9, AV1, Opus, Vorbis, FLAC,
// MP3, ALAC, Monkey's Audio, WavPack, DST and PCM.
var Free = []string{"vp8", "vp9", "av1", "opus", "vorbis", "flac", "mp3", "alac", "ape", "wavpack", "dst",
	"pcm_s16le", "pcm_s16be", "pcm_s24le", "pcm_s24be", "pcm_s32le", "pcm_f32le", "pcm_u8", "pcm_alaw", "pcm_mulaw"}

// Synthesized are the royalty-free formats a synthesizer plays, not
// FFmpeg, on every image: MIDI, by phone-midi (Sonivox EAS; the phone
// section too). The web view plays none of them.
var Synthesized = []string{"midi"}

// aliases are ffprobe's names of what a decoder of Patented decodes,
// where they are not its own.
var aliases = map[string]string{"amr_nb": "amrnb", "amr_wb": "amrwb", "h263p": "h263", "h263i": "h263", "aac_latm": "aac"}

// Name is codec (ffprobe's name or an FFmpeg decoder's) as Patented
// names it.
func Name(codec string) string {
	if a, ok := aliases[codec]; ok {
		return a
	}
	return codec
}

// IsPatented: codec is one of Patented.
func IsPatented(codec string) bool { return slices.Contains(Patented, Name(codec)) }

// Parse reads File's text: the patented codecs it lists, false where it
// is not phone-codecs' text.
func Parse(text string) (patented []string, ok bool) { return line(text, "patented") }

// ParseEncoders reads File's text: the patented encoders it lists (none in
// an image's from before the list), false where it is not phone-codecs'
// text.
func ParseEncoders(text string) (encoders []string, ok bool) {
	if _, ok := Parse(text); !ok {
		return nil, false
	}
	encoders, _ = line(text, "patented-encoders")
	return encoders, true
}

// line is the words after key's line's "key:" in text.
func line(text, key string) ([]string, bool) {
	for l := range strings.Lines(text) {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(l), key+":"); ok {
			return strings.Fields(rest), true
		}
	}
	return nil, false
}

var imageText = sync.OnceValues(func() (string, error) {
	b, err := os.ReadFile(File)
	return string(b), err
})

func image() ([]string, bool) {
	text, err := imageText()
	if err != nil {
		return nil, false
	}
	return Parse(text)
}

var pretend, pretendEncoders atomic.Pointer[[]string]

// Image is what the image says: the patented codecs it decodes, false
// where it says nothing (a computer, an image older than phone-codecs).
func Image() ([]string, bool) {
	if p := pretend.Load(); p != nil {
		return *p, true
	}
	return image()
}

// Pretend makes Image say patented, for a test of what an image without
// some of them does; undo ends it.
func Pretend(patented []string) (undo func()) {
	pretend.Store(&patented)
	return func() { pretend.Store(nil) }
}

// Decodes says whether the device decodes codec: one of Free or
// Synthesized, or of Patented where the image lists it. Where the image says nothing (a
// computer's FFmpeg) it decodes them all.
func Decodes(codec string) bool {
	list, ok := Image()
	return decodes(codec, list, ok)
}

func decodes(codec string, list []string, ok bool) bool {
	c := Name(codec)
	return !ok || slices.Contains(Free, c) || slices.Contains(Synthesized, c) || slices.Contains(list, c) && IsPatented(c)
}

// ImageEncoders is what the image says: the patented encoders it has,
// false where it says nothing.
func ImageEncoders() ([]string, bool) {
	if p := pretendEncoders.Load(); p != nil {
		return *p, true
	}
	text, err := imageText()
	if err != nil {
		return nil, false
	}
	return ParseEncoders(text)
}

// PretendEncoders makes ImageEncoders say encoders, for a test of what an
// image without them does; undo ends it.
func PretendEncoders(encoders []string) (undo func()) {
	pretendEncoders.Store(&encoders)
	return func() { pretendEncoders.Store(nil) }
}

// Encodes says whether the device records codec, one of
// PatentedEncoders: where the image lists it, or says nothing (a
// computer, where the encoder's program may still be missing).
func Encodes(codec string) bool {
	list, ok := ImageEncoders()
	return encodes(codec, list, ok)
}

func encodes(codec string, list []string, ok bool) bool {
	c := Name(codec)
	return slices.Contains(PatentedEncoders, c) && (!ok || slices.Contains(list, c))
}
