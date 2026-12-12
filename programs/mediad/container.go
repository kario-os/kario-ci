package mediad

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
)

// The containers of an app's own video (player.open with a size), read
// from the bytes that have arrived: what a decoder reads before the first
// picture, the video's size, length and sound, and where in the file a
// position starts, so that a seek asks the app for that byte. MP4 with its
// index (moov) before the media, and WebM.

// notHere: the bytes [off, end) are wanted and those from off have not
// arrived.
type notHere struct{ off, end int64 }

func (e notHere) Error() string { return fmt.Sprintf("bytes %d-%d have not arrived", e.off, e.end) }

var errMoovLast = errors.New("this MP4 keeps its index (moov) after the video: it plays once all of it has arrived")

// maxIndex bounds what the parsers read in one piece (an MP4's moov, a
// WebM's Cues): a file's own sizes cannot make mediad allocate more.
const maxIndex = 32 << 20

// bytesAt reads n bytes at off of what has arrived, or fails with notHere.
type bytesAt func(off, n int64) ([]byte, error)

type layout struct {
	webm      bool
	info      probeInfo
	headerEnd int64 // a decoder reads [0, headerEnd) before the first frame
	moovLast  bool  // an MP4 whose moov follows the media: it plays from the whole file only

	// MP4: first is the end of the first picture, which ffmpeg decodes to
	// set its decoder up before it seeks.
	first  int64
	tracks []*mp4Track

	// WebM: where the Segment's data starts, seconds per timecode, where
	// the Cues are (0: no SeekHead names them) and, once read, the
	// clusters they name for the video track.
	segment int64
	scale   float64
	vtrack  uint64
	cuesAt  int64
	cueMu   sync.Mutex
	cues    []cuePoint
	cuesOK  bool
}

type cuePoint struct {
	t   float64
	pos int64
}

// parseLayout reads the header of an MP4 or WebM video of size bytes.
func parseLayout(at bytesAt, size int64) (*layout, error) {
	if size < 8 {
		return nil, errors.New("not an MP4 or WebM video")
	}
	head, err := at(0, 8)
	if err != nil {
		return nil, err
	}
	switch {
	case binary.BigEndian.Uint32(head) == idEBML:
		return parseWebM(at, size)
	case slices.Contains([]string{"ftyp", "styp", "moov", "free", "skip", "wide", "mdat"}, string(head[4:8])):
		return parseMP4(at, size)
	}
	return nil, errors.New("not an MP4 or WebM video")
}

func (l *layout) check() error {
	if l.info.W <= 0 || l.info.H <= 0 {
		return errors.New("no picture in the file")
	}
	return nil
}

// MP4

type mp4Track struct {
	kind      string // vide, soun
	timescale uint32
	shift     float64 // seconds the edit list moves the samples by
	w, h      int
	stts      []uint32 // sample count, duration pairs
	sync      []uint32 // sync samples, from 1; nil: all
	stsc      []uint32 // first chunk, samples per chunk, description
	sizes     []uint32 // nil: all fixed
	fixed     uint32
	count     uint32
	chunks    []uint64
}

func be32(b []byte) uint32 { return binary.BigEndian.Uint32(b) }

// box is an MP4 box at off in the file: its payload starts at data.
type box struct {
	typ            string
	off, data, end int64
}

// fileBox reads the header of the box at off, which ends by limit.
func fileBox(at bytesAt, off, limit int64) (box, error) {
	h, err := at(off, 8)
	if err != nil {
		return box{}, err
	}
	b := box{typ: string(h[4:8]), off: off, data: off + 8}
	size := int64(be32(h))
	switch size {
	case 0:
		size = limit - off
	case 1:
		x, err := at(off+8, 8)
		if err != nil {
			return box{}, err
		}
		if size = int64(binary.BigEndian.Uint64(x)); size < 0 {
			return box{}, errors.New("an MP4 box past any file's end")
		}
		b.data = off + 16
	}
	if size < b.data-off || size > limit-off {
		return box{}, fmt.Errorf("the MP4 box %q at byte %d overruns the file", b.typ, off)
	}
	b.end = off + size
	return b, nil
}

// children calls f with each box in b, a box's payload.
func children(b []byte, f func(typ string, payload []byte) error) error {
	for len(b) >= 8 {
		size, hdr := uint64(be32(b)), uint64(8)
		typ := string(b[4:8])
		switch size {
		case 0:
			size = uint64(len(b))
		case 1:
			if len(b) < 16 {
				return errBadMP4
			}
			size, hdr = binary.BigEndian.Uint64(b[8:]), 16
		}
		if size < hdr || size > uint64(len(b)) {
			return errBadMP4
		}
		if err := f(typ, b[hdr:size]); err != nil {
			return err
		}
		b = b[size:]
	}
	return nil
}

var errBadMP4 = errors.New("a damaged MP4 index (moov)")

func parseMP4(at bytesAt, size int64) (*layout, error) {
	l := &layout{}
	moov, media := false, false
	for off := int64(0); off < size; {
		b, err := fileBox(at, off, size)
		var nh notHere
		if errors.As(err, &nh) && media {
			return nil, errMoovLast
		}
		if err != nil {
			return nil, err
		}
		switch b.typ {
		case "moov":
			if b.end-b.data > maxIndex {
				return nil, fmt.Errorf("an MP4 index (moov) over %d MB", maxIndex>>20)
			}
			raw, err := at(b.data, b.end-b.data)
			if errors.As(err, &nh) && media {
				return nil, errMoovLast
			}
			if err != nil {
				return nil, err
			}
			if err := l.parseMoov(raw); err != nil {
				return nil, err
			}
			moov = true
			if media {
				l.moovLast = true
				return l, l.check()
			}
		case "mdat":
			if moov {
				l.headerEnd = b.data
				return l, l.check()
			}
			media = true
		}
		off = b.end
	}
	return nil, errors.New("no MP4 index (moov) or media in the file")
}

func (l *layout) parseMoov(moov []byte) error {
	var movieScale uint32
	err := children(moov, func(typ string, p []byte) error {
		switch typ {
		case "mvhd":
			scale, dur, ok := timesOf(p)
			if !ok {
				return errBadMP4
			}
			movieScale = scale
			if scale > 0 {
				l.info.Dur = float64(dur) / float64(scale)
			}
		case "trak":
			t := &mp4Track{}
			var edits []byte
			if err := t.parse(p, &edits); err != nil {
				return err
			}
			if t.kind == "vide" || t.kind == "soun" {
				t.edits(edits, movieScale)
				l.tracks = append(l.tracks, t)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, t := range l.tracks {
		switch {
		case t.kind == "vide" && l.info.W == 0:
			l.info.W, l.info.H = t.w, t.h
			if t.count > 0 {
				pos, n := t.pos(0)
				l.first = pos + n
			}
		case t.kind == "soun":
			l.info.Sound = true
		}
	}
	return nil
}

// timesOf reads mvhd's or mdhd's timescale and duration.
func timesOf(p []byte) (uint32, uint64, bool) {
	if len(p) < 4 {
		return 0, 0, false
	}
	if p[0] == 1 {
		if len(p) < 32 {
			return 0, 0, false
		}
		return be32(p[20:]), binary.BigEndian.Uint64(p[24:]), true
	}
	if len(p) < 20 {
		return 0, 0, false
	}
	return be32(p[12:]), uint64(be32(p[16:])), true
}

// table reads a full box's entries of n words each after its count.
func table(p []byte, n int) ([]uint32, bool) {
	if len(p) < 8 {
		return nil, false
	}
	count := uint64(be32(p[4:]))
	if count*uint64(4*n) > uint64(len(p)-8) {
		return nil, false
	}
	out := make([]uint32, count*uint64(n))
	for i := range out {
		out[i] = be32(p[8+4*i:])
	}
	return out, true
}

func (t *mp4Track) parse(trak []byte, edits *[]byte) error {
	var walk func(typ string, p []byte) error
	walk = func(typ string, p []byte) error {
		ok := true
		switch typ {
		case "mdia", "minf", "stbl", "edts":
			return children(p, walk)
		case "elst":
			*edits = p
		case "mdhd":
			t.timescale, _, ok = timesOf(p)
		case "hdlr":
			if ok = len(p) >= 12; ok {
				t.kind = string(p[8:12])
			}
		case "stsd":
			// The first sample entry; a picture's has its size 24 bytes in.
			if len(p) >= 8+8+28 {
				t.w, t.h = int(binary.BigEndian.Uint16(p[16+24:])), int(binary.BigEndian.Uint16(p[16+26:]))
			}
		case "stts":
			t.stts, ok = table(p, 2)
		case "stss":
			t.sync, ok = table(p, 1)
		case "stsc":
			t.stsc, ok = table(p, 3)
		case "stsz":
			if ok = len(p) >= 12; ok {
				t.fixed, t.count = be32(p[4:]), be32(p[8:])
				if t.fixed == 0 {
					var sizes []uint32
					sizes, ok = table(p[4:], 1)
					t.sizes = sizes
					ok = ok && uint32(len(sizes)) == t.count
				}
			}
		case "stco":
			var offs []uint32
			if offs, ok = table(p, 1); ok {
				t.chunks = make([]uint64, len(offs))
				for i, o := range offs {
					t.chunks[i] = uint64(o)
				}
			}
		case "co64":
			var words []uint32
			if words, ok = table(p, 2); ok {
				t.chunks = make([]uint64, len(words)/2)
				for i := range t.chunks {
					t.chunks[i] = uint64(words[2*i])<<32 | uint64(words[2*i+1])
				}
			}
		}
		if !ok {
			return errBadMP4
		}
		return nil
	}
	if err := children(trak, walk); err != nil {
		return err
	}
	if t.kind == "vide" || t.kind == "soun" {
		if t.timescale == 0 || len(t.chunks) == 0 && t.count > 0 || len(t.stsc) == 0 && t.count > 0 {
			return errBadMP4
		}
	}
	return nil
}

// edits reads the edit list: empty edits first, then where the media
// starts; the presentation time of a sample is its decoding time plus
// shift.
func (t *mp4Track) edits(p []byte, movieScale uint32) {
	if len(p) < 8 || movieScale == 0 {
		return
	}
	v1 := p[0] == 1
	n := int(be32(p[4:]))
	p = p[8:]
	for i := 0; i < n; i++ {
		var dur uint64
		var media int64
		switch {
		case v1 && len(p) >= 20:
			dur, media = binary.BigEndian.Uint64(p), int64(binary.BigEndian.Uint64(p[8:]))
			p = p[20:]
		case !v1 && len(p) >= 12:
			dur, media = uint64(be32(p)), int64(int32(be32(p[4:])))
			p = p[12:]
		default:
			return
		}
		if media == -1 {
			t.shift += float64(dur) / float64(movieScale)
			continue
		}
		t.shift -= float64(media) / float64(t.timescale)
		return
	}
}

// sampleAt is the last sample whose decoding time is at most d seconds.
func (t *mp4Track) sampleAt(d float64) uint32 {
	var n uint32
	var at uint64
	target := d * float64(t.timescale)
	for i := 0; i+1 < len(t.stts); i += 2 {
		count, delta := t.stts[i], t.stts[i+1]
		if delta > 0 && float64(at)+float64(count)*float64(delta) > target {
			k := uint32(math.Max(0, (target-float64(at))/float64(delta)))
			return min(n+k, max(1, t.count)-1)
		}
		n += count
		at += uint64(count) * uint64(delta)
	}
	return max(1, t.count) - 1
}

// time is the decoding time of sample i in seconds.
func (t *mp4Track) time(i uint32) float64 {
	var at uint64
	for k := 0; k+1 < len(t.stts) && i > 0; k += 2 {
		c := min(t.stts[k], i)
		at += uint64(c) * uint64(t.stts[k+1])
		i -= c
	}
	return float64(at) / float64(t.timescale)
}

// syncBefore is the last sync sample at or before sample i (from 0).
func (t *mp4Track) syncBefore(i uint32) uint32 {
	if t.sync == nil {
		return i
	}
	k, _ := slices.BinarySearch(t.sync, i+2)
	if k == 0 {
		return 0
	}
	return t.sync[k-1] - 1
}

func (t *mp4Track) size(i uint32) int64 {
	if t.sizes == nil {
		return int64(t.fixed)
	}
	if int(i) < len(t.sizes) {
		return int64(t.sizes[i])
	}
	return 0
}

// pos is where sample i (from 0) is in the file and its size.
func (t *mp4Track) pos(i uint32) (int64, int64) {
	var first uint32 // the first sample of the chunk run
	for e := 0; e+2 < len(t.stsc); e += 3 {
		chunk, per := t.stsc[e], t.stsc[e+1]
		next := uint32(len(t.chunks)) + 1
		if e+3 < len(t.stsc) {
			next = t.stsc[e+3]
		}
		if chunk == 0 || next < chunk || per == 0 {
			break
		}
		n := (next - chunk) * per
		if i < first+n {
			q := (i - first) / per
			c := chunk - 1 + q
			if int(c) >= len(t.chunks) {
				break
			}
			off := int64(t.chunks[c])
			for k := first + q*per; k < i; k++ {
				off += t.size(k)
			}
			return off, t.size(i)
		}
		first += n
	}
	return 0, 0
}

// soundLead: how long before the picture a seek's sound may start (the
// decoder's choice of sample, a codec's pre-roll).
const soundLead = 0.25

// mp4From is the earliest byte a decoder seeking to t reads: the picture
// it starts from (the sync sample at or before t) and the sound from
// soundLead before that.
func (l *layout) mp4From(t float64) int64 {
	from := int64(math.MaxInt64)
	start := t
	for _, tr := range l.tracks {
		if tr.kind == "vide" && tr.count > 0 {
			i := tr.syncBefore(tr.sampleAt(t - tr.shift))
			start = tr.time(i) + tr.shift
			pos, _ := tr.pos(i)
			from = min(from, pos)
			break
		}
	}
	for _, tr := range l.tracks {
		if tr.kind == "soun" && tr.count > 0 {
			pos, _ := tr.pos(tr.sampleAt(start - soundLead - tr.shift))
			from = min(from, pos)
		}
	}
	if from == math.MaxInt64 {
		return l.headerEnd
	}
	return max(from, l.headerEnd)
}

// WebM

const (
	idEBML        = 0x1A45DFA3
	idSegment     = 0x18538067
	idSeekHead    = 0x114D9B74
	idSeek        = 0x4DBB
	idSeekID      = 0x53AB
	idSeekPos     = 0x53AC
	idInfo        = 0x1549A966
	idScale       = 0x2AD7B1
	idDuration    = 0x4489
	idTracks      = 0x1654AE6B
	idTrackEntry  = 0xAE
	idTrackNumber = 0xD7
	idTrackType   = 0x83
	idVideo       = 0xE0
	idPixelWidth  = 0xB0
	idPixelHeight = 0xBA
	idCluster     = 0x1F43B675
	idCues        = 0x1C53BB6B
	idCuePoint    = 0xBB
	idCueTime     = 0xB3
	idCuePos      = 0xB7
	idCueTrack    = 0xF7
	idCueCluster  = 0xF1
)

var errBadWebM = errors.New("a damaged WebM header")

// vint reads an EBML variable-length number at the start of b: its value
// (the length marker kept for IDs), its length, and whether all its value
// bits are set (an unknown size).
func vint(b []byte, id bool) (uint64, int, bool) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0, false
	}
	n := 1
	for b[0]&(0x80>>(n-1)) == 0 {
		n++
	}
	if len(b) < n {
		return 0, 0, false
	}
	v := uint64(b[0])
	if !id {
		v &= 0xFF >> n
	}
	for _, c := range b[1:n] {
		v = v<<8 | uint64(c)
	}
	ones := v == 1<<(7*n)-1
	return v, n, ones
}

// element reads the header of the EBML element at off, which ends by
// limit: its ID and where its data starts and ends (limit for an unknown
// size).
func element(at bytesAt, off, limit int64) (uint32, int64, int64, error) {
	if limit-off < 2 {
		return 0, 0, 0, errBadWebM
	}
	first, err := at(off, 1)
	if err != nil {
		return 0, 0, 0, err
	}
	idLen := 1
	for idLen <= 4 && first[0]&(0x80>>(idLen-1)) == 0 {
		idLen++
	}
	if idLen > 4 || int64(idLen) >= limit-off {
		return 0, 0, 0, errBadWebM
	}
	h, err := at(off, int64(idLen)+1)
	if err != nil {
		return 0, 0, 0, err
	}
	sizeLen := 1
	for sizeLen <= 8 && h[idLen]&(0x80>>(sizeLen-1)) == 0 {
		sizeLen++
	}
	if sizeLen > 8 || int64(idLen+sizeLen) > limit-off {
		return 0, 0, 0, errBadWebM
	}
	if h, err = at(off, int64(idLen+sizeLen)); err != nil {
		return 0, 0, 0, err
	}
	id, _, _ := vint(h, true)
	size, _, unknown := vint(h[idLen:], false)
	data := off + int64(idLen+sizeLen)
	if unknown {
		return uint32(id), data, limit, nil
	}
	if size > uint64(limit-data) {
		return 0, 0, 0, errBadWebM
	}
	return uint32(id), data, data + int64(size), nil
}

// elements calls f with each element in b, an element's data.
func elements(b []byte, f func(id uint32, data []byte) error) error {
	for len(b) > 0 {
		id, n, _ := vint(b, true)
		if n == 0 || n > 4 {
			return errBadWebM
		}
		size, m, unknown := vint(b[n:], false)
		if m == 0 || unknown || size > uint64(len(b)-n-m) {
			return errBadWebM
		}
		if err := f(uint32(id), b[n+m:n+m+int(size)]); err != nil {
			return err
		}
		b = b[n+m+int(size):]
	}
	return nil
}

func uintOf(b []byte) uint64 {
	var v uint64
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	return v
}

func floatOf(b []byte) float64 {
	switch len(b) {
	case 4:
		return float64(math.Float32frombits(be32(b)))
	case 8:
		return math.Float64frombits(binary.BigEndian.Uint64(b))
	}
	return 0
}

func parseWebM(at bytesAt, size int64) (*layout, error) {
	id, _, end, err := element(at, 0, size)
	if err != nil {
		return nil, err
	}
	if id != idEBML {
		return nil, errors.New("not an MP4 or WebM video")
	}
	id, data, end, err := element(at, end, size)
	if err != nil {
		return nil, err
	}
	if id != idSegment {
		return nil, errBadWebM
	}
	l := &layout{webm: true, segment: data, scale: 1e-3}
	var duration float64
	for off := data; off < end; {
		id, d, e, err := element(at, off, end)
		if err != nil {
			return nil, err
		}
		if id == idCluster {
			l.headerEnd = off
			l.info.Dur = duration * l.scale
			return l, l.check()
		}
		switch id {
		case idSeekHead, idInfo, idTracks, idCues:
			if e-d > maxIndex {
				return nil, errBadWebM
			}
			raw, err := at(d, e-d)
			if err != nil {
				return nil, err
			}
			switch id {
			case idSeekHead:
				err = l.seekHead(raw)
			case idInfo:
				err = elements(raw, func(id uint32, b []byte) error {
					switch id {
					case idScale:
						l.scale = float64(uintOf(b)) * 1e-9
					case idDuration:
						duration = floatOf(b)
					}
					return nil
				})
			case idTracks:
				err = l.webmTracks(raw)
			case idCues:
				l.cues, err = l.webmCues(raw), nil
				l.cuesOK = true
			}
			if err != nil {
				return nil, err
			}
		}
		off = e
	}
	return nil, errors.New("no media in the WebM file")
}

func (l *layout) seekHead(b []byte) error {
	return elements(b, func(id uint32, seek []byte) error {
		if id != idSeek {
			return nil
		}
		var what, pos uint64
		err := elements(seek, func(id uint32, b []byte) error {
			switch id {
			case idSeekID:
				what = uintOf(b)
			case idSeekPos:
				pos = uintOf(b)
			}
			return nil
		})
		if err == nil && what == idCues && pos < math.MaxInt64/2 {
			l.cuesAt = l.segment + int64(pos)
		}
		return err
	})
}

func (l *layout) webmTracks(b []byte) error {
	return elements(b, func(id uint32, entry []byte) error {
		if id != idTrackEntry {
			return nil
		}
		var num, kind uint64
		var w, h int
		err := elements(entry, func(id uint32, b []byte) error {
			switch id {
			case idTrackNumber:
				num = uintOf(b)
			case idTrackType:
				kind = uintOf(b)
			case idVideo:
				return elements(b, func(id uint32, b []byte) error {
					switch id {
					case idPixelWidth:
						w = int(uintOf(b))
					case idPixelHeight:
						h = int(uintOf(b))
					}
					return nil
				})
			}
			return nil
		})
		switch {
		case kind == 1 && l.info.W == 0:
			l.info.W, l.info.H, l.vtrack = w, h, num
		case kind == 2:
			l.info.Sound = true
		}
		return err
	})
}

// webmCues are the clusters the Cues name for the video track, by time.
func (l *layout) webmCues(b []byte) []cuePoint {
	var cues []cuePoint
	_ = elements(b, func(id uint32, point []byte) error {
		if id != idCuePoint {
			return nil
		}
		var t uint64
		_ = elements(point, func(id uint32, b []byte) error {
			switch id {
			case idCueTime:
				t = uintOf(b)
			case idCuePos:
				var track, pos uint64
				_ = elements(b, func(id uint32, b []byte) error {
					switch id {
					case idCueTrack:
						track = uintOf(b)
					case idCueCluster:
						pos = uintOf(b)
					}
					return nil
				})
				if (track == l.vtrack || l.vtrack == 0) && pos < math.MaxInt64/2 {
					cues = append(cues, cuePoint{t: float64(t) * l.scale, pos: l.segment + int64(pos)})
				}
			}
			return nil
		})
		return nil
	})
	slices.SortFunc(cues, func(a, b cuePoint) int {
		switch {
		case a.t < b.t:
			return -1
		case a.t > b.t:
			return 1
		}
		return 0
	})
	return cues
}

// loadCues reads the Cues the SeekHead names, once their bytes have
// arrived (notHere before); a file without them seeks from its start.
func (l *layout) loadCues(at bytesAt, size int64) error {
	l.cueMu.Lock()
	defer l.cueMu.Unlock()
	if l.cuesOK || l.cuesAt == 0 {
		return nil
	}
	id, d, e, err := element(at, l.cuesAt, size)
	if err != nil {
		return err
	}
	if id != idCues || e-d > maxIndex {
		l.cuesOK = true
		return errors.New("no Cues where the WebM's SeekHead says")
	}
	raw, err := at(d, e-d)
	if err != nil {
		return err
	}
	l.cues, l.cuesOK = l.webmCues(raw), true
	return nil
}

// webmFrom is the cluster a decoder seeking to t starts at: the last one
// the Cues name at or before t, else the first.
func (l *layout) webmFrom(t float64) int64 {
	l.cueMu.Lock()
	defer l.cueMu.Unlock()
	from := l.headerEnd
	for _, c := range l.cues {
		if c.t > t {
			break
		}
		from = max(c.pos, l.headerEnd)
	}
	return from
}
