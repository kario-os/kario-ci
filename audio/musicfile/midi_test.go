package musicfile

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/media/testmedia"
)

// smfFile is a Standard MIDI File of format and division with tracks of
// raw events.
func smfFile(format, div uint16, tracks ...[]byte) []byte {
	b := []byte("MThd\x00\x00\x00\x06")
	b = binary.BigEndian.AppendUint16(b, format)
	b = binary.BigEndian.AppendUint16(b, uint16(len(tracks)))
	b = binary.BigEndian.AppendUint16(b, div)
	for _, t := range tracks {
		b = append(b, "MTrk"...)
		b = binary.BigEndian.AppendUint32(b, uint32(len(t)))
		b = append(b, t...)
	}
	return b
}

func probeBytes(t *testing.T, name string, b []byte) (Info, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return Probe(p)
}

var endOfTrack = []byte{0x00, 0xff, 0x2f, 0x00}

// The library reads MIDI files (SMF types 0 and 1, alone, in RIFF and in
// Mobile XMF, packed with zlib or not): the length by the tempo map (tempo
// changes in the first track, notes in another, running status) or by
// SMPTE frames, the title the first track's name, synthesized at 44.1 kHz
// in stereo. Before 2026-12-21 they were no music to it; until the
// ringtones came (the same day), a packed XMF was none either, and an
// "XMF" file was searched for "MThd" where EAS reads the tree.
func TestMIDI(t *testing.T) {
	// Two beats at 120 a minute, then two at 60: 3 s.
	tempo := []byte{0x00, 0xff, 0x03, 0x04, 'S', 'o', 'n', 'g', 0x00, 0xff, 0x51, 0x03, 0x07, 0xa1, 0x20,
		0x81, 0x40, 0xff, 0x51, 0x03, 0x0f, 0x42, 0x40}
	tempo = append(tempo, endOfTrack...)
	notes := []byte{0x00, 0x90, 0x3c, 0x64, 0x60, 0x3e, 0x64, 0x82, 0x20, 0x80, 0x3c, 0x40}
	notes = append(notes, endOfTrack...)
	type1 := smfFile(1, 96, tempo, notes)
	// 25 frames a second of 40 ticks; 2500 ticks.
	smpte := smfFile(0, 0xe728, append([]byte{0x00, 0xc0, 0x00, 0x93, 0x44, 0x90, 0x45, 0x40}, endOfTrack...))
	riff := []byte("RIFF")
	riff = binary.LittleEndian.AppendUint32(riff, uint32(12+len(type1)))
	riff = append(riff, "RMIDdata"...)
	riff = binary.LittleEndian.AppendUint32(riff, uint32(len(type1)))
	riff = append(riff, type1...)
	xmf := testmedia.XMF(testmedia.XMFNode{Items: []testmedia.XMFNode{
		{Meta: []byte("MThd but no header"), Data: []byte("not an SMF")},
		{Meta: []byte("MThd"), Data: type1},
	}})
	packed := testmedia.XMF(testmedia.XMFNode{Items: []testmedia.XMFNode{{Packed: true, Data: type1}}})
	for _, c := range []struct {
		name, container, title string
		b                      []byte
		ms                     int64
	}{
		{"song.mid", "MIDI", "Song", type1, 3000},
		{"SONG.MIDI", "MIDI", "Song", type1, 3000},
		{"karaoke.kar", "MIDI", "Song", type1, 3000},
		{"frames.smf", "MIDI", "", smpte, 2500},
		{"song.rmi", "RMID", "Song", riff, 3000},
		{"song.mxmf", "XMF", "Song", xmf, 3000},
		{"packed.xmf", "XMF", "Song", packed, 3000},
		{"tone.mid", "MIDI", "Test tone 440 Hz", testmedia.MIDITone(), testmedia.Seconds * 1000},
		{"tone.mxmf", "XMF", "Test tone 440 Hz", testmedia.PackedXMFTone(), testmedia.Seconds * 1000},
	} {
		if !IsMusic(c.name) {
			t.Errorf("%s: not music by its name", c.name)
		}
		i, err := probeBytes(t, c.name, c.b)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if i.Codec != MIDI || i.Container != c.container || i.Rate != 44100 || i.Channels != 2 || i.Bits != 16 || i.Tags.Title != c.title {
			t.Errorf("%s: %+v", c.name, i)
		}
		if ms := i.LenMS(); ms != c.ms {
			t.Errorf("%s: %d ms, want %d", c.name, ms, c.ms)
		}
		want := "MIDI"
		if c.container == "XMF" {
			want = "MIDI (XMF)"
		}
		if i.Label() != want || i.Quality() != "" {
			t.Errorf("%s: label %q, quality %q", c.name, i.Label(), i.Quality())
		}
	}
}

// A MIDI file that is none (type 2, an XMF file that is none, events cut
// short or without a status) is refused, and type 2 as a format the phone
// does not play.
func TestMIDIRefused(t *testing.T) {
	if _, err := probeBytes(t, "pattern.mid", smfFile(2, 96, endOfTrack)); !errors.Is(err, ErrUnsupported) {
		t.Errorf("type 2: %v", err)
	}
	for name, b := range map[string][]byte{
		"empty.mid":    nil,
		"header.mid":   []byte("MThd\x00\x00\x00\x06\x00\x01"),
		"notracks.mid": smfFile(1, 96),
		"nodiv.mid":    smfFile(1, 0, endOfTrack),
		"nostatus.mid": smfFile(0, 96, []byte{0x00, 0x3c, 0x40}),
		"cut.mid":      smfFile(0, 96, []byte{0x00, 0x90, 0x3c}),
		"longvlq.mid":  smfFile(0, 96, []byte{0xff, 0xff, 0xff, 0xff, 0x7f}),
		"fake.xmf":     []byte("XMF_2.00 zlib-packed and nothing else"),
		"riff.rmi":     []byte("RIFF\x04\x00\x00\x00RMID"),
		"wave.mid":     []byte("RIFF\x04\x00\x00\x00WAVE"),
	} {
		if i, err := probeBytes(t, name, b); err == nil {
			t.Errorf("%s: %+v", name, i)
		}
	}
}

func FuzzMIDI(f *testing.F) {
	f.Add(testmedia.MIDITone())
	f.Add(smfFile(1, 0xe728, endOfTrack, endOfTrack))
	f.Fuzz(func(t *testing.T, b []byte) {
		s, err := readSMF(b)
		if err == nil && (s.ms < 0 || s.ms > maxMIDIMS) {
			t.Fatalf("%d ms", s.ms)
		}
	})
}
