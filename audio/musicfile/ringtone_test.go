package musicfile

import (
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/media/testmedia"
)

// imy is an iMelody file of lines between its header and its end.
func imy(lines ...string) []byte {
	return []byte("BEGIN:IMELODY\r\nVERSION:1.2\r\nFORMAT:CLASS1.0\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:IMELODY\r\n")
}

// bitsOf packs (value, width) pairs, the highest bit first.
func bitsOf(vw ...int) []byte {
	var b []byte
	n := 0
	for i := 0; i+1 < len(vw); i += 2 {
		for j := vw[i+1] - 1; j >= 0; j-- {
			if n%8 == 0 {
				b = append(b, 0)
			}
			if vw[i]>>j&1 != 0 {
				b[len(b)-1] |= 0x80 >> (n % 8)
			}
			n++
		}
	}
	return b
}

// OTA's fields as bitsOf takes them: a pattern's header (id 0, its loops,
// its length in instructions), tempo 80, a quarter A at 440 Hz.
func otaPattern(loops, n int) []int { return []int{0, 3, 0, 2, loops, 4, n, 8} }

var otaTempo80 = []int{4, 3, 10, 5}
var otaQuarterA = []int{1, 3, 10, 4, 2, 3, 0, 2}

// otaFile is a ringing tone of fields after the sound command: a song's
// type, title, patterns.
func otaFile(fields ...[]int) []byte {
	vw := []int{2, 8, 0x25 << 1, 8, 0x1d, 7}
	for _, f := range fields {
		vw = append(vw, f...)
	}
	return bitsOf(vw...)
}

// The library reads the ringtones EAS plays, RTTTL and its RTX extension,
// iMelody and Nokia's OTA, whatever a file's name says: the title the
// file's, the length EAS_ParseMetaData's, every repeat played and one for
// ever once. Before 2026-12-21 they were no music to it.
func TestRingtones(t *testing.T) {
	ucs2 := []int{3, 8, 0x25 << 1, 8, 0x22 << 1, 8, 0x1d, 7, 1, 3, 2, 4, 0, 8, 'H', 8, 0, 8, 0xe9, 8, 1, 8}
	for _, c := range []struct {
		name, container, title string
		b                      []byte
		ms                     int64
	}{
		{"tone.rtttl", "RTTTL", "Test tone 440 Hz", testmedia.RTTTLTone(), testmedia.Seconds * 1000},
		{"ringtone.mid", "RTTTL", "Test tone 440 Hz", testmedia.RTTTLTone(), testmedia.Seconds * 1000},
		// Two loops, staccato: three times a quarter C and a quarter rest.
		{"LOOP.RTX", "RTTTL", "Loop", []byte("Loop:d=4,o=5,b=120,l=2,s=s:c,p"), 3000},
		{"forever.rtx", "RTTTL", "Forever", []byte("Forever : d=4, o=5, b=120, l=15 :\r\nc, p\r\n"), 1000},
		// A dotted quarter, an eighth an octave up, "b5" an octave (EAS
		// reads "b" and a digit so), a quarter.
		{"dotted.rtttl", "RTTTL", "", []byte(":d=4,o=5,b=120:c.,8c#6,b5,a"), 1500},
		{"tone.imy", "iMelody", "Test tone 440 Hz", testmedia.IMelodyTone(), testmedia.Seconds * 1000},
		{"repeat.imy", "iMelody", "", imy("BEAT:120", "MELODY:(c3@2)"), 750},
		{"forever.imy", "iMelody", "", imy("BEAT:120", "MELODY:(c3@0)"), 250},
		// A melody line of 40 eighths, longer than the 75 characters EAS
		// reads at a time, a note split across.
		{"long.imy", "iMelody", "Long", imy("NAME:Long", "MELODY: "+strings.Repeat("c3", 40)), 10000},
		{"tone.ota", "OTA", testmedia.OTATitle, testmedia.OTATone(), testmedia.Seconds * 1000},
		{"loop.ota", "OTA", "", otaFile([]int{2, 3, 1, 8}, otaPattern(2, 2), otaTempo80, otaQuarterA), 2250},
		// Pattern A, then A again by reference.
		{"again.ota", "OTA", "Ab", otaFile([]int{1, 3, 2, 4, 'A', 8, 'b', 8, 2, 8}, otaPattern(0, 2), otaTempo80, otaQuarterA, otaPattern(0, 0)), 1500},
		{"unicode.ota", "OTA", "H\u00e9", bitsOf(slices.Concat(ucs2, otaPattern(0, 2), otaTempo80, otaQuarterA)...), 750},
	} {
		if !IsMusic(c.name) {
			t.Errorf("%s: not music by its name", c.name)
		}
		i, err := probeBytes(t, c.name, c.b)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if i.Codec != MIDI || i.Container != c.container || i.Rate != 44100 || i.Channels != 2 || i.Tags.Title != c.title {
			t.Errorf("%s: %+v", c.name, i)
		}
		if ms := i.LenMS(); ms != c.ms {
			t.Errorf("%s: %d ms, want %d", c.name, ms, c.ms)
		}
		if i.Label() != c.container || i.Quality() != "" {
			t.Errorf("%s: label %q, quality %q", c.name, i.Label(), i.Quality())
		}
	}
}

// A ringtone EAS refuses is refused: garbage, one cut short, one EAS
// takes for its format and then cannot read; and a packed XMF whose SMF
// unpacks larger than a MIDI file may be.
func TestRingtonesRefused(t *testing.T) {
	huge := smfFile(0, 96, endOfTrack)
	huge = append(huge, make([]byte, maxMIDI)...)
	for name, b := range map[string][]byte{
		"garbage.rtttl":   []byte("This is no ringtone, nor any tune at all."),
		"cut.rtttl":       []byte("Cut:d=4,o="),
		"octave.rtttl":    []byte("Low:d=4,o=3,b=120:c"),
		"endsinb.rtttl":   []byte("B:d=4,o=5,b=120:c,b"),
		"silent.rtx":      []byte("Silent:d=4,o=5,b=120,l=2:"),
		"cut.imy":         []byte("BEGIN:IMELODY\r\nVERSION:1.2\r\n"),
		"class3.imy":      []byte("BEGIN:IMELODY\r\nFORMAT:CLASS3.0\r\nMELODY:c3\r\nEND:IMELODY\r\n"),
		"nomelody.imy":    []byte("BEGIN:IMELODY\r\nEND:IMELODY\r\n"),
		"cut.ota":         testmedia.OTATone()[:5],
		"nopatterns.ota":  otaFile([]int{2, 3, 0, 8}),
		"commands.ota":    {4, 0x25 << 1, 0x22 << 1, 0x22 << 1},
		"noreference.ota": otaFile([]int{2, 3, 1, 8}, otaPattern(0, 0)),
		"cut.mxmf":        testmedia.PackedXMFTone()[:len(testmedia.PackedXMFTone())-8],
		"nosmf.mxmf":      testmedia.XMF(testmedia.XMFNode{Items: []testmedia.XMFNode{{Data: []byte("RIFF\x04\x00\x00\x00DLS ")}}}),
		"huge.mxmf":       testmedia.XMF(testmedia.XMFNode{Packed: true, Data: huge}),
		"version.xmf":     []byte("XMF_3.00 a version EAS does not know"),
	} {
		if i, err := probeBytes(t, name, b); err == nil {
			t.Errorf("%s: %+v", name, i)
		}
	}
}
