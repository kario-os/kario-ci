package musicfile

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"

	"github.com/kario-os/kario/audio/flac"
	"github.com/kario-os/kario/audio/tags"
)

func readFLAC(f *os.File) (flac.Metadata, error) { return flac.ReadMetadata(f) }

const maxAtom = 32 << 20

type atom struct {
	typ        string
	body, size int64 // body offset and size
}

// atoms lists the boxes in [from, to).
func atoms(f *os.File, from, to int64) []atom {
	be := binary.BigEndian
	var out []atom
	for from+8 <= to && len(out) < 4096 {
		var h [16]byte
		if _, err := f.ReadAt(h[:8], from); err != nil {
			break
		}
		size, hdr := int64(be.Uint32(h[:])), int64(8)
		switch size {
		case 1:
			if _, err := f.ReadAt(h[8:16], from+8); err != nil {
				return out
			}
			size, hdr = int64(be.Uint64(h[8:])), 16
		case 0:
			size = to - from
		}
		if size < hdr || from+size > to {
			break
		}
		out = append(out, atom{typ: string(h[4:8]), body: from + hdr, size: size - hdr})
		from += size
	}
	return out
}

func find(f *os.File, in atom, path ...string) (atom, bool) {
	cur := in
	for _, p := range path {
		from := cur.body
		if cur.typ == "meta" {
			from += 4 // a full box
		}
		found := false
		for _, a := range atoms(f, from, cur.body+cur.size) {
			if a.typ == p {
				cur, found = a, true
				break
			}
		}
		if !found {
			return atom{}, false
		}
	}
	return cur, true
}

// probeMP4 reads an MP4 / M4A / 3GP: the sound track's codec (ALAC, AAC,
// MP3, AC-3, E-AC-3, AMR, Opus, FLAC), rate, depth and length, and the
// iTunes-style tags.
func probeMP4(f *os.File) (Info, error) {
	be := binary.BigEndian
	st, err := f.Stat()
	if err != nil {
		return Info{}, err
	}
	root := atom{body: 0, size: st.Size()}
	top := atoms(f, 0, st.Size())
	if len(top) == 0 || top[0].typ != "ftyp" {
		return Info{}, errors.New("not an MP4 file")
	}
	moov, ok := find(f, root, "moov")
	if !ok {
		return Info{}, errors.New("MP4 without moov")
	}
	i := Info{Container: "M4A"}
	var brand [4]byte
	f.ReadAt(brand[:], top[0].body)
	if b := string(brand[:3]); b == "3gp" || b == "3g2" {
		i.Container = "3GP"
	}
	for _, trak := range atoms(f, moov.body, moov.body+moov.size) {
		if trak.typ != "trak" {
			continue
		}
		hdlr, ok := find(f, trak, "mdia", "hdlr")
		var ht [12]byte
		if !ok || hdlr.size < 12 {
			continue
		}
		if _, err := f.ReadAt(ht[:], hdlr.body); err != nil || string(ht[8:12]) != "soun" {
			continue
		}
		mdhd, ok := find(f, trak, "mdia", "mdhd")
		if !ok {
			continue
		}
		var m [32]byte
		f.ReadAt(m[:], mdhd.body)
		var scale, dur int64
		if m[0] == 1 {
			scale, dur = int64(be.Uint32(m[20:])), int64(be.Uint64(m[24:]))
		} else {
			scale, dur = int64(be.Uint32(m[12:])), int64(be.Uint32(m[16:]))
		}
		stsd, ok := find(f, trak, "mdia", "minf", "stbl", "stsd")
		if !ok {
			continue
		}
		entries := atoms(f, stsd.body+8, stsd.body+stsd.size)
		if len(entries) == 0 {
			continue
		}
		e := entries[0]
		// The sound sample entry (ISO 14496-12 §12.2.3), then its boxes;
		// QuickTime's versions 1 and 2 have more fields between, and 2
		// its rate and channels there.
		var b [28 + 36]byte
		f.ReadAt(b[:], e.body)
		i.Channels, i.Bits, i.Rate = int(be.Uint16(b[16:])), int(be.Uint16(b[18:])), int(be.Uint32(b[24:])>>16)
		boxes := e.body + 28
		switch be.Uint16(b[8:]) {
		case 1:
			boxes += 16
		case 2:
			boxes += 36
			i.Rate, i.Channels = int(math.Float64frombits(be.Uint64(b[32:]))), int(be.Uint32(b[40:]))
		}
		switch e.typ {
		case "alac":
			i.Codec = ALAC
			for _, c := range atoms(f, boxes, e.body+e.size) {
				if c.typ == "alac" && c.size >= 28 {
					var cfg [28]byte
					f.ReadAt(cfg[:], c.body)
					i.Bits, i.Channels, i.Rate = int(cfg[9]), int(cfg[13]), int(be.Uint32(cfg[24:]))
				}
			}
		case "mp4a":
			i.Codec = AAC
			if mp4aMP3(f, boxes, e.body+e.size) {
				i.Codec = MP3
			}
		case ".mp3":
			i.Codec = MP3
		case "ac-3":
			i.Codec = AC3
		case "ec-3":
			i.Codec = EAC3
		case "samr":
			i.Codec, i.Rate, i.Channels = AMRNB, 8000, 1
		case "sawb":
			i.Codec, i.Rate, i.Channels = AMRWB, 16000, 1
		case "Opus":
			i.Codec, i.Rate = Opus, 48000
		case "fLaC":
			i.Codec = FLAC
		default:
			return i, fmt.Errorf("MP4 audio %q: %w", e.typ, ErrUnsupported)
		}
		if scale > 0 && i.Rate > 0 {
			i.Frames = dur * int64(i.Rate) / scale
		}
		break
	}
	if i.Codec == "" {
		return i, errors.New("MP4 without a sound track")
	}
	if ilst, ok := find(f, moov, "udta", "meta", "ilst"); ok {
		mp4Tags(f, ilst, &i.Tags)
	}
	return i, nil
}

// mp4aMP3: the decoder config in the esds box among an mp4a entry's
// boxes in [from, to) names MPEG-1 or MPEG-2 audio (MP3), not AAC
// (ISO 14496-1 §7.2.6.5-6, §7.2.2.1).
func mp4aMP3(f *os.File, from, to int64) bool {
	for _, c := range atoms(f, from, to) {
		if c.typ != "esds" || c.size < 6 || c.size > 4096 {
			continue
		}
		b := make([]byte, c.size)
		f.ReadAt(b, c.body)
		tag, es := descriptor(b[4:])
		if tag != 3 || len(es) < 3 {
			return false
		}
		flags := es[2]
		es = es[3:]
		if flags&0x80 != 0 {
			es = es[min(2, len(es)):]
		}
		if flags&0x40 != 0 && len(es) > 0 {
			es = es[min(1+int(es[0]), len(es)):]
		}
		if flags&0x20 != 0 {
			es = es[min(2, len(es)):]
		}
		tag, cfg := descriptor(es)
		return tag == 4 && len(cfg) > 0 && (cfg[0] == 0x69 || cfg[0] == 0x6b)
	}
	return false
}

// descriptor is the tag and body of the MPEG-4 descriptor at b's start.
func descriptor(b []byte) (int, []byte) {
	if len(b) < 2 {
		return 0, nil
	}
	n, i := 0, 1
	for i < len(b) && i <= 4 {
		c := b[i]
		i++
		n = n<<7 | int(c&0x7f)
		if c&0x80 == 0 {
			break
		}
	}
	return int(b[0]), b[i:min(i+n, len(b))]
}

var mp4Keys = map[string]string{"\xa9nam": "TITLE", "\xa9ART": "ARTIST", "\xa9alb": "ALBUM", "aART": "ALBUMARTIST",
	"\xa9gen": "GENRE", "\xa9day": "DATE", "\xa9wrt": "COMPOSER"}

func mp4Tags(f *os.File, ilst atom, t *tags.Tags) {
	be := binary.BigEndian
	read := func(a atom) []byte {
		if a.size > maxAtom || a.size < 0 {
			return nil
		}
		b := make([]byte, a.size)
		if _, err := f.ReadAt(b, a.body); err != nil && err != io.EOF {
			return nil
		}
		return b
	}
	for _, it := range atoms(f, ilst.body, ilst.body+ilst.size) {
		var name string
		var data []byte
		var typ uint32
		for _, c := range atoms(f, it.body, it.body+it.size) {
			switch c.typ {
			case "name":
				if b := read(c); len(b) > 4 {
					name = string(b[4:])
				}
			case "data":
				if c.typ == "data" && it.typ == "covr" && t.Cover == nil && c.size > 8 {
					var h [4]byte
					f.ReadAt(h[:], c.body)
					mime := "image/jpeg"
					if be.Uint32(h[:]) == 14 {
						mime = "image/png"
					}
					t.Cover = &tags.Cover{MIME: mime, Offset: c.body + 8, Size: c.size - 8}
					continue
				}
				if b := read(c); len(b) >= 8 {
					typ, data = be.Uint32(b), b[8:]
				}
			}
		}
		switch {
		case it.typ == "trkn" || it.typ == "disk":
			if len(data) >= 6 {
				n, total := int(be.Uint16(data[2:])), int(be.Uint16(data[4:]))
				if it.typ == "trkn" {
					t.Track, t.TrackTotal = n, total
				} else {
					t.Disc, t.DiscTotal = n, total
				}
			}
		case it.typ == "----":
			t.Set(strings.ToUpper(name), string(data))
		case typ == 1:
			if k, ok := mp4Keys[it.typ]; ok {
				t.Set(k, string(data))
			}
		}
	}
}
