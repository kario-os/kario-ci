// Package codecs says which formats the device decodes
// (11-platform-architecture.md §18.1). FFmpeg decodes them for
// phone-mediad, phone-audiod and the web view alike: every format phones
// play, less the patented ones an image leaves out
// (yocto/kas/no-patented-codecs.yml). The image lists the patented ones
// it has in File (phone-codecs).
package codecs

import (
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// File is phone-codecs': "patented:" and the patented codecs the image
// decodes.
const File = "/usr/share/phone/codecs"

// Patented are the codecs behind the switch, as ffprobe names them:
// H.264, HEVC, MPEG-4 Part 2, H.263, AAC, AC-3, E-AC-3, AMR-NB and AMR-WB.
var Patented = []string{"h264", "hevc", "mpeg4", "h263", "aac", "ac3", "eac3", "amrnb", "amrwb"}

// Free are the royalty-free codecs every image decodes (the phone section
// of yocto/kas/phone-qemuarm64.yml): VP8, VP9, AV1, Opus, Vorbis, FLAC,
// MP3, ALAC, Monkey's Audio, WavPack, DST and PCM.
var Free = []string{"vp8", "vp9", "av1", "opus", "vorbis", "flac", "mp3", "alac", "ape", "wavpack", "dst",
	"pcm_s16le", "pcm_s16be", "pcm_s24le", "pcm_s24be", "pcm_s32le", "pcm_f32le", "pcm_u8", "pcm_alaw", "pcm_mulaw"}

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
func Parse(text string) (patented []string, ok bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(text), "patented:")
	if !ok {
		return nil, false
	}
	return strings.Fields(rest), true
}

var image = sync.OnceValues(func() ([]string, bool) {
	b, err := os.ReadFile(File)
	if err != nil {
		return nil, false
	}
	return Parse(string(b))
})

var pretend atomic.Pointer[[]string]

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

// Decodes says whether the device decodes codec: one of Free, or of
// Patented where the image lists it. Where the image says nothing (a
// computer's FFmpeg) it decodes them all.
func Decodes(codec string) bool {
	list, ok := Image()
	return decodes(codec, list, ok)
}

func decodes(codec string, list []string, ok bool) bool {
	c := Name(codec)
	return !ok || slices.Contains(Free, c) || slices.Contains(list, c) && IsPatented(c)
}
