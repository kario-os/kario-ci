package musicfile

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"unicode/utf8"
)

// MIDI (11-platform-architecture.md §18.1): Standard MIDI Files of types 0
// and 1, as such (.mid, .midi, .smf, .kar), in RIFF (.rmi) or in Mobile
// XMF, packed with zlib or not (.xmf, .mxmf, xmf.go); and the ringtones
// EAS plays (ringtone.go): RTTTL and RTX (.rtttl, .rtx), iMelody (.imy),
// Nokia's OTA (.ota). audio/hifi has them synthesized by phone-midi
// (Sonivox EAS), at its 44.1 kHz in stereo. What a file is goes by its
// content, in the order EAS tries its parsers, not by its name. The
// length is EAS's: an SMF's last event by its tempo map, a ringtone's
// end with its repeats played; the title the first track's name, or the
// ringtone's.

// midiRate is phone-midi's rate.
const midiRate = 44100

// maxMIDI bounds what is read of a MIDI file (phone-midi's bound): the
// whole file is, it has no index.
const maxMIDI = 16 << 20

// maxMIDIMS: a longer file is a broken one (a tempo of hours a beat).
const maxMIDIMS = 24 * 3600 * 1000

var errNoSMF = errors.New("no MIDI file or ringtone EAS plays in it")

func probeMIDI(f *os.File) (Info, error) {
	b, err := io.ReadAll(io.LimitReader(f, maxMIDI+1))
	if err != nil {
		return Info{}, err
	}
	if len(b) > maxMIDI {
		return Info{}, fmt.Errorf("a MIDI file over %d MiB", maxMIDI>>20)
	}
	i := Info{Codec: MIDI, Rate: midiRate, Bits: 16, Channels: 2}
	var s smf
	if i.Container, s, err = readMIDI(b); err != nil {
		return Info{}, err
	}
	i.Frames = s.ms * midiRate / 1000
	i.Tags.Title = s.title
	return i, nil
}

// readMIDI is what EAS plays b as, its container's name: EAS_OpenFile's
// parsers in their order, one that stops at b stopping it.
func readMIDI(b []byte) (string, smf, error) {
	if len(b) < 4 {
		return "", smf{}, errNoSMF
	}
	if string(b[:4]) == "MThd" {
		s, err := readSMF(b)
		return "MIDI", s, err
	}
	for _, p := range []struct {
		name string
		read func([]byte) (smf, bool, error)
	}{
		{"XMF", readXMF}, {"OTA", readOTA}, {"iMelody", readIMelody}, {"RTTTL", readRTTTL},
	} {
		if s, ok, err := p.read(b); ok || err != nil {
			return p.name, s, err
		}
	}
	if len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "RMID" {
		s, err := readSMF(riffData(b[12:]))
		return "RMID", s, err
	}
	return "", smf{}, errNoSMF
}

// riffData is the data chunk of RIFF chunks b.
func riffData(b []byte) []byte {
	for len(b) >= 8 {
		n := int(binary.LittleEndian.Uint32(b[4:]))
		if n < 0 || n > len(b)-8 {
			n = len(b) - 8
		}
		if string(b[:4]) == "data" {
			return b[8 : 8+n]
		}
		b = b[min(len(b), 8+n+n%2):]
	}
	return nil
}

// smf is what the probe takes of a Standard MIDI File.
type smf struct {
	ms    int64
	title string
}

type tempo struct {
	tick int64
	usPQ int64 // microseconds a quarter note
}

// readSMF reads an SMF's header and walks its tracks' events.
func readSMF(b []byte) (smf, error) {
	if len(b) < 14 || string(b[:4]) != "MThd" {
		return smf{}, errNoSMF
	}
	hlen := int(binary.BigEndian.Uint32(b[4:]))
	format, ntrks, div := binary.BigEndian.Uint16(b[8:]), int(binary.BigEndian.Uint16(b[10:])), binary.BigEndian.Uint16(b[12:])
	if hlen < 6 || hlen > len(b)-8 {
		return smf{}, errors.New("an SMF header cut short")
	}
	if format > 1 {
		return smf{}, fmt.Errorf("SMF type %d: %w", format, ErrUnsupported)
	}
	if div == 0 || ntrks == 0 {
		return smf{}, errors.New("an SMF without tracks or time division")
	}
	var out smf
	var tempos []tempo
	var end int64
	rest, found := b[8+hlen:], 0
	for found < ntrks && len(rest) >= 8 {
		n := int(binary.BigEndian.Uint32(rest[4:]))
		if n < 0 || n > len(rest)-8 {
			// Files whose last chunk says more than they hold are
			// common; EAS plays what is there.
			n = len(rest) - 8
		}
		chunk := rest[8 : 8+n]
		id := string(rest[:4])
		rest = rest[8+n:]
		if id != "MTrk" {
			continue
		}
		last, err := walkTrack(chunk, found == 0, &out, &tempos)
		if err != nil {
			return smf{}, fmt.Errorf("track %d: %w", found+1, err)
		}
		end = max(end, last)
		found++
	}
	if found == 0 {
		return smf{}, errors.New("an SMF without tracks")
	}
	slices.SortStableFunc(tempos, func(a, b tempo) int { return cmp.Compare(a.tick, b.tick) })
	us := ticksToUS(end, div, tempos)
	if us < 0 || us/1000 > maxMIDIMS {
		return smf{}, errors.New("an SMF longer than a day")
	}
	out.ms = us / 1000
	return out, nil
}

// walkTrack reads a track's events: the tempo changes, the name of the
// first, and the tick of its last event.
func walkTrack(b []byte, first bool, out *smf, tempos *[]tempo) (int64, error) {
	var tick int64
	var running byte
	for i := 0; i < len(b); {
		d, err := vlq(b, &i)
		if err != nil {
			return 0, err
		}
		tick += int64(d)
		if i >= len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		status := b[i]
		if status < 0x80 {
			if running == 0 {
				return 0, errors.New("data with no status")
			}
			status = running
		} else {
			i++
		}
		switch {
		case status == 0xff:
			if i >= len(b) {
				return 0, io.ErrUnexpectedEOF
			}
			typ := b[i]
			i++
			n, err := vlq(b, &i)
			if err != nil {
				return 0, err
			}
			if n > len(b)-i {
				return 0, io.ErrUnexpectedEOF
			}
			data := b[i : i+n]
			i += n
			running = 0
			switch {
			case typ == 0x51 && n == 3:
				us := int64(data[0])<<16 | int64(data[1])<<8 | int64(data[2])
				if us > 0 {
					*tempos = append(*tempos, tempo{tick, us})
				}
			case typ == 0x03 && first && out.title == "" && utf8.Valid(data):
				out.title = string(bytes.TrimSpace(data))
			case typ == 0x2f:
				return tick, nil
			}
		case status == 0xf0 || status == 0xf7:
			n, err := vlq(b, &i)
			if err != nil {
				return 0, err
			}
			if n > len(b)-i {
				return 0, io.ErrUnexpectedEOF
			}
			i += n
			running = 0
		case status >= 0xf1:
			return 0, fmt.Errorf("system message %#x in a track", status)
		default:
			running = status
			n := 2
			if status&0xf0 == 0xc0 || status&0xf0 == 0xd0 {
				n = 1
			}
			if n > len(b)-i {
				return 0, io.ErrUnexpectedEOF
			}
			i += n
		}
	}
	return tick, nil
}

// vlq reads a variable-length quantity (at most four bytes) at *i.
func vlq(b []byte, i *int) (int, error) {
	v := 0
	for k := 0; k < 4; k++ {
		if *i >= len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		c := b[*i]
		*i++
		v = v<<7 | int(c&0x7f)
		if c < 0x80 {
			return v, nil
		}
	}
	return 0, errors.New("a variable-length number over four bytes")
}

// ticksToUS is tick's time in microseconds: by the tempo map in
// quarter-note divisions (500,000 µs a quarter until the first tempo
// change), or by SMPTE frames.
func ticksToUS(tick int64, div uint16, tempos []tempo) int64 {
	if div&0x8000 != 0 {
		fps := float64(-int8(div >> 8))
		if fps == 29 {
			fps = 29.97
		}
		tpf := float64(div & 0xff)
		if fps <= 0 || tpf == 0 {
			return -1
		}
		return int64(float64(tick) * 1e6 / (fps * tpf))
	}
	tpq := float64(div)
	var us float64
	at, usPQ := int64(0), int64(500000)
	for _, t := range tempos {
		if t.tick >= tick {
			break
		}
		us += float64(t.tick-at) * float64(usPQ) / tpq
		at, usPQ = t.tick, t.usPQ
	}
	return int64(us + float64(tick-at)*float64(usPQ)/tpq)
}
