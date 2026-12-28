package musicfile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/media/codecs"
	"github.com/kario-os/kario/media/testmedia"
	"github.com/kario-os/kario/media/testmedia/testmediatest"
)

var clipCodec = map[string]string{"aac": AAC, "amr_nb": AMRNB, "amr_wb": AMRWB, "ac3": AC3, "eac3": EAC3, "mp3": MP3,
	"flac": FLAC, "alac": ALAC, "opus": Opus, "vorbis": Vorbis, "pcm_s16le": PCM, "pcm_u8": PCM, "midi": MIDI}

var extContainer = map[string]string{".m4a": "M4A", ".3gp": "3GP", ".aac": "ADTS", ".amr": "AMR", ".awb": "AMR", ".ac3": "AC-3",
	".eac3": "E-AC-3", ".mp3": "MP3", ".flac": "FLAC", ".opus": "Opus", ".ogg": "Ogg", ".wav": "WAV", ".mid": "MIDI",
	".mxmf": "XMF", ".rtttl": "RTTTL", ".imy": "iMelody", ".ota": "OTA"}

var midiLabel = map[string]string{"MIDI": MIDI, "XMF": "MIDI (XMF)", "RTTTL": "RTTTL", "iMelody": "iMelody", "OTA": "OTA"}

// TestPhoneFormats: the music library reads each sound format phones play
// (media/testmedia's clips): AAC (LC, HE-AAC v1 and v2) in M4A and ADTS,
// AMR-NB and AMR-WB alone and in 3GP, AC-3, E-AC-3, MP3, FLAC, ALAC, Opus,
// Vorbis, PCM, MIDI (also in packed Mobile XMF) and the ringtones RTTTL,
// iMelody and OTA. Before 2026-12-19 it refused AAC and had no AMR, AC-3
// or E-AC-3 at all; before 2026-12-21 no MIDI, ringtones or packed XMF.
func TestPhoneFormats(t *testing.T) {
	dir, clips := testmediatest.For(t)
	for _, c := range clips {
		if c.IsVideo() {
			continue
		}
		t.Run(c.Name, func(t *testing.T) {
			if !IsMusic(c.Name) {
				t.Fatal("not a music file by its name")
			}
			i, err := Probe(filepath.Join(dir, c.Name))
			if err != nil {
				t.Fatal(err)
			}
			he := strings.HasPrefix(c.Name, "he-aac")
			if i.Codec != clipCodec[c.Audio] || i.Container != extContainer[filepath.Ext(c.Name)] {
				t.Fatalf("%s in %s, want %s in %s", i.Codec, i.Container, clipCodec[c.Audio], extContainer[filepath.Ext(c.Name)])
			}
			// HE-AAC's headers may say its core's half rate, and mono (v2's
			// core) or stereo (FFmpeg's muxer writes what its decoder gives
			// for mono HE-AAC, which allows for parametric stereo).
			if i.Rate != c.Rate && !(he && 2*i.Rate == c.Rate) || i.Channels != c.Channels && !(he && (i.Channels == 1 || i.Channels == 2)) {
				t.Fatalf("%d Hz, %d channels, want %d, %d", i.Rate, i.Channels, c.Rate, c.Channels)
			}
			if ms := i.LenMS(); ms < testmedia.Seconds*1000-150 || ms > testmedia.Seconds*1000+150 {
				t.Fatalf("%d ms long", ms)
			}
			if !strings.HasPrefix(i.Label(), i.Codec+" ") && i.Codec != PCM && i.Label() != midiLabel[i.Container] {
				t.Fatalf("label %q", i.Label())
			}
		})
	}
}

// TestNoPatented: where the image leaves the patented codecs out, their
// files are not music it plays; the royalty-free ones still are.
func TestNoPatented(t *testing.T) {
	dir, clips := testmediatest.For(t)
	defer codecs.Pretend(nil)()
	for _, c := range clips {
		if c.IsVideo() {
			continue
		}
		_, err := Probe(filepath.Join(dir, c.Name))
		if c.Patented != errors.Is(err, ErrUnsupported) || !c.Patented && err != nil {
			t.Errorf("%s (patented %v): %v", c.Name, c.Patented, err)
		}
	}
}

// ac3Header is an AC-3 frame's first 8 bytes: 48 kHz at 192 kb/s (768
// bytes), audio coding mode acmod, with or without the LFE channel.
func ac3Header(acmod int, lfe bool) []byte {
	h := []byte{0x0b, 0x77, 0, 0, 20, 8 << 3, 0, 0}
	bits := uint16(acmod) << 13
	at := 13
	if acmod&1 != 0 && acmod != 1 {
		at -= 2
	}
	if acmod&4 != 0 {
		at -= 2
	}
	if acmod == 2 {
		at -= 2
	}
	if lfe {
		bits |= 1 << (at - 1)
	}
	h[6], h[7] = byte(bits>>8), byte(bits)
	return h
}

// eac3Header: an E-AC-3 frame of size bytes, 48 kHz, six blocks, 5.1;
// strmtyp 1 a dependent one.
func eac3Header(size, strmtyp int) []byte {
	words := size/2 - 1
	return []byte{0x0b, 0x77, byte(strmtyp<<6 | words>>8), byte(words), 3<<4 | 7<<1 | 1, 16 << 3, 0, 0}
}

func TestAC3Frames(t *testing.T) {
	for _, c := range []struct {
		acmod    int
		lfe      bool
		channels int
	}{{1, false, 1}, {2, false, 2}, {2, true, 3}, {3, true, 4}, {6, false, 4}, {7, true, 6}, {0, false, 2}} {
		size, samples, rate, ch, enhanced := ac3Frame(ac3Header(c.acmod, c.lfe))
		if size != 768 || samples != 1536 || rate != 48000 || ch != c.channels || enhanced {
			t.Errorf("acmod %d lfe %v: %d bytes, %d samples, %d Hz, %d channels, %v", c.acmod, c.lfe, size, samples, rate, ch, enhanced)
		}
	}
	// 44.1 kHz: the odd frame size code is a word longer (A/52 table 5.18).
	h := ac3Header(2, false)
	h[4] = 1<<6 | 37
	if size, _, rate, _, _ := ac3Frame(h); size != 2*1394 || rate != 44100 {
		t.Errorf("640 kb/s at 44.1 kHz: %d bytes, %d Hz", size, rate)
	}
	// An E-AC-3 stream of an independent and a dependent frame each
	// time: the dependent one's samples are the same time's.
	var b []byte
	for range 10 {
		b = append(b, append(eac3Header(512, 0), make([]byte, 504)...)...)
		b = append(b, append(eac3Header(256, 1), make([]byte, 248)...)...)
	}
	p := filepath.Join(t.TempDir(), "x.eac3")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	i, err := Probe(p)
	if err != nil || i.Codec != EAC3 || i.Rate != 48000 || i.Channels != 6 || i.Frames != 10*1536 {
		t.Fatalf("%+v %v", i, err)
	}
}
