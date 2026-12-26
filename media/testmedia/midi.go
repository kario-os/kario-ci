package testmedia

import "encoding/binary"

// MIDIProgram is the MIDI clip's General MIDI instrument (from 0): the
// ocarina, of the bank's sounds the nearest to a sine.
const MIDIProgram = 79

// MIDITone is the MIDI clip: a Standard MIDI File of type 1, a tempo track
// and a track of one note, A4 (440 Hz), Seconds long at 120 beats a
// minute. A single held note is no tune anyone wrote.
func MIDITone() []byte {
	const div = 480 // ticks a quarter note
	const a4, velocity = 69, 100
	end := vlq(Seconds * 2 * div)
	tempo := []byte{0x00, 0xff, 0x03, 16}
	tempo = append(tempo, "Test tone 440 Hz"...)
	// 500,000 us a quarter note, 4/4, the track's end.
	tempo = append(tempo,
		0x00, 0xff, 0x51, 0x03, 0x07, 0xa1, 0x20,
		0x00, 0xff, 0x58, 0x04, 0x04, 0x02, 0x18, 0x08,
		0x00, 0xff, 0x2f, 0x00)
	note := []byte{0x00, 0xc0, MIDIProgram, 0x00, 0x90, a4, velocity}
	note = append(note, end...)
	note = append(note, 0x80, a4, 0x40, 0x00, 0xff, 0x2f, 0x00)
	b := []byte("MThd\x00\x00\x00\x06\x00\x01\x00\x02")
	b = binary.BigEndian.AppendUint16(b, div)
	for _, t := range [][]byte{tempo, note} {
		b = append(b, "MTrk"...)
		b = binary.BigEndian.AppendUint32(b, uint32(len(t)))
		b = append(b, t...)
	}
	return b
}

// vlq is n as a MIDI variable-length quantity.
func vlq(n int) []byte {
	b := []byte{byte(n & 0x7f)}
	for n >>= 7; n > 0; n >>= 7 {
		b = append([]byte{byte(n&0x7f) | 0x80}, b...)
	}
	return b
}
