package imgfmt

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// HEIF (ISO/IEC 23008-12) and AVIF files: a meta box lists the items, the
// primary one is the picture shown, a coded image (hvc1, av01) or a grid
// of coded tiles of one size laid out in rows (iPhones store 12 MP as 48
// tiles of 512 × 512), with its properties (sides, decoder configuration,
// turn and mirror) and where its bytes are (iloc). The thumbnail items,
// the alpha and depth planes and EXIF are not read.

// Limits that bound what a file can make this package read and the
// decoder be given; a camera's file is far below each.
const (
	maxMeta  = 1 << 20 // the meta box
	maxItems = 4096    // items, locations, properties
	maxTiles = 1024    // a grid's tiles (iPhone 48 MP: 192)
	MaxSide  = 16384   // an image's or a tile's side
	maxCoded = 64 << 20
)

// Codec is the codec of a HEIF file's coded images.
type Codec string

const (
	HEVC Codec = "hevc" // HEIC
	AV1  Codec = "av1"  // AVIF
)

// Image is the primary image of a HEIF file.
type Image struct {
	Codec Codec
	// W, H: its stored size (a grid's output, cropped from its tiles);
	// Orient turns it upright.
	W, H   int
	Orient Orient
	// Cols × Rows tiles of TileW × TileH, row by row: a single coded
	// image is 1 × 1.
	Cols, Rows   int
	TileW, TileH int
	tiles        []coded
}

// coded is a coded image: its decoder configuration (an HEVC config's
// parameter sets or AV1's config OBUs), the size of its NAL units'
// lengths (HEVC) and its data's extents in the file.
type coded struct {
	config  [][]byte
	lenSize int
	extents []extent
}

type extent struct{ off, n int64 }

// ErrHEIF is a file that is no HEIF or AVIF still this package reads.
var ErrHEIF = errors.New("not a HEIF or AVIF picture")

func bad(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrHEIF, fmt.Sprintf(format, a...))
}

type box struct {
	typ  string
	data []byte
}

// boxes splits b into its boxes.
func boxes(b []byte) ([]box, error) {
	var out []box
	for len(b) > 0 {
		if len(b) < 8 {
			return nil, bad("box header cut short")
		}
		n := uint64(binary.BigEndian.Uint32(b))
		hdr := uint64(8)
		switch n {
		case 0:
			n = uint64(len(b))
		case 1:
			if len(b) < 16 {
				return nil, bad("box header cut short")
			}
			n, hdr = binary.BigEndian.Uint64(b[8:]), 16
		}
		if n < hdr || n > uint64(len(b)) {
			return nil, bad("box %q of %d bytes in %d", b[4:8], n, len(b))
		}
		out = append(out, box{typ: string(b[4:8]), data: b[hdr:n]})
		if len(out) > maxItems {
			return nil, bad("too many boxes")
		}
		b = b[n:]
	}
	return out, nil
}

// reader reads big-endian fields, failing once past the end.
type reader struct {
	b   []byte
	err bool
}

func (r *reader) take(n int) []byte {
	if r.err || n < 0 || n > len(r.b) {
		r.err = true
		return make([]byte, max(n, 0))
	}
	v := r.b[:n]
	r.b = r.b[n:]
	return v
}

func (r *reader) u8() int    { return int(r.take(1)[0]) }
func (r *reader) u16() int   { return int(binary.BigEndian.Uint16(r.take(2))) }
func (r *reader) u32() int64 { return int64(binary.BigEndian.Uint32(r.take(4))) }

// uint is a field of n bytes (0, 4 or 8, as iloc's sizes).
func (r *reader) uint(n int) int64 {
	switch n {
	case 0:
		return 0
	case 4:
		return r.u32()
	case 8:
		v := binary.BigEndian.Uint64(r.take(8))
		if v > 1<<62 {
			r.err = true
		}
		return int64(v)
	}
	r.err = true
	return 0
}

// id is an item's ID: 16 bits in version 0 boxes, 32 in later ones.
func (r *reader) id(version int) int64 {
	if version == 0 {
		return int64(r.u16())
	}
	return r.u32()
}

// full is a full box's version, its flags, and its fields' reader.
func full(b []byte) (int, int, *reader) {
	r := &reader{b: b}
	vf := r.u32()
	return int(vf >> 24), int(vf & 0xffffff), r
}

type location struct {
	method  int // 0: in the file, 1: in the meta box's idat
	extents []extent
}

type property struct {
	typ  string
	data []byte
}

// ParseHEIF reads the primary image of the HEIF or AVIF file r of size
// bytes: its meta box, at most maxMeta, and nothing of its coded data but
// a grid's few bytes.
func ParseHEIF(r io.ReaderAt, size int64) (*Image, error) {
	var meta []byte
	for off := int64(0); off+8 <= size && meta == nil; {
		var h [16]byte
		if _, err := r.ReadAt(h[:8], off); err != nil {
			return nil, bad("reading a box: %v", err)
		}
		n, hdr := int64(binary.BigEndian.Uint32(h[:])), int64(8)
		switch n {
		case 0:
			n = size - off
		case 1:
			if _, err := r.ReadAt(h[8:16], off+8); err != nil {
				return nil, bad("reading a box: %v", err)
			}
			n, hdr = int64(binary.BigEndian.Uint64(h[8:])), 16
		}
		if n < hdr || n > size-off {
			return nil, bad("box %q of %d bytes", h[4:8], n)
		}
		if string(h[4:8]) == "meta" {
			if n-hdr > maxMeta {
				return nil, bad("meta box of %d bytes", n-hdr)
			}
			meta = make([]byte, n-hdr)
			if _, err := r.ReadAt(meta, off+hdr); err != nil {
				return nil, bad("reading the meta box: %v", err)
			}
		}
		off += n
	}
	if meta == nil {
		return nil, bad("no meta box")
	}
	_, _, mr := full(meta)
	if mr.err {
		return nil, bad("meta box cut short")
	}
	kids, err := boxes(mr.b)
	if err != nil {
		return nil, err
	}
	primary := int64(-1)
	types := map[int64]string{}
	locs := map[int64]location{}
	dimg := map[int64][]int64{}
	var idat []byte
	var props []property
	assoc := map[int64][]int{}
	for _, k := range kids {
		switch k.typ {
		case "pitm":
			v, _, r := full(k.data)
			primary = r.id(v)
			if r.err {
				return nil, bad("pitm cut short")
			}
		case "iinf":
			v, _, r := full(k.data)
			if v == 0 {
				r.u16()
			} else {
				r.u32()
			}
			if r.err {
				return nil, bad("iinf cut short")
			}
			entries, err := boxes(r.b)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				if e.typ != "infe" {
					continue
				}
				ev, _, er := full(e.data)
				if ev < 2 {
					continue
				}
				id := int64(er.u16())
				if ev > 2 {
					id = er.u32()
				}
				er.u16()
				typ := string(er.take(4))
				if er.err {
					return nil, bad("infe cut short")
				}
				types[id] = typ
			}
		case "iloc":
			if err := readIloc(k.data, locs); err != nil {
				return nil, err
			}
		case "iref":
			v, _, r := full(k.data)
			if r.err {
				return nil, bad("iref cut short")
			}
			refs, err := boxes(r.b)
			if err != nil {
				return nil, err
			}
			for _, ref := range refs {
				if ref.typ != "dimg" {
					continue
				}
				rr := &reader{b: ref.data}
				from := rr.id(v)
				n := rr.u16()
				to := make([]int64, 0, min(n, maxTiles))
				for range n {
					to = append(to, rr.id(v))
					if len(to) > maxTiles {
						return nil, bad("a grid of more than %d tiles", maxTiles)
					}
				}
				if rr.err {
					return nil, bad("dimg cut short")
				}
				dimg[from] = to
			}
		case "idat":
			idat = k.data
		case "iprp":
			parts, err := boxes(k.data)
			if err != nil {
				return nil, err
			}
			for _, p := range parts {
				switch p.typ {
				case "ipco":
					list, err := boxes(p.data)
					if err != nil {
						return nil, err
					}
					for _, q := range list {
						props = append(props, property(q))
					}
				case "ipma":
					if err := readIpma(p.data, assoc); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	if primary < 0 {
		return nil, bad("no primary item")
	}
	propsOf := func(id int64) []property {
		var out []property
		for _, i := range assoc[id] {
			if i >= 1 && i <= len(props) {
				out = append(out, props[i-1])
			}
		}
		return out
	}
	img := &Image{}
	sides := func(id int64) (int, int, error) {
		for _, p := range propsOf(id) {
			if p.typ == "ispe" {
				_, _, r := full(p.data)
				w, h := r.u32(), r.u32()
				if r.err || w <= 0 || h <= 0 || w > MaxSide || h > MaxSide {
					return 0, 0, bad("item %d: sides %d × %d", id, w, h)
				}
				return int(w), int(h), nil
			}
		}
		return 0, 0, bad("item %d has no sides (ispe)", id)
	}
	codedOf := func(id int64) (coded, error) {
		var c coded
		var codec Codec
		switch types[id] {
		case "hvc1":
			codec = HEVC
		case "av01":
			codec = AV1
		default:
			return c, bad("item %d is %q, no HEVC or AV1 image", id, types[id])
		}
		if img.Codec != "" && img.Codec != codec {
			return c, bad("a grid of HEVC and AV1 tiles")
		}
		img.Codec = codec
		for _, p := range propsOf(id) {
			switch {
			case p.typ == "hvcC" && codec == HEVC:
				var err error
				if c.config, c.lenSize, err = hvcC(p.data); err != nil {
					return c, err
				}
			case p.typ == "av1C" && codec == AV1:
				if len(p.data) < 4 {
					return c, bad("av1C cut short")
				}
				c.config = [][]byte{p.data[4:]}
			}
		}
		if c.config == nil {
			return c, bad("item %d has no decoder configuration", id)
		}
		loc, ok := locs[id]
		if !ok || loc.method != 0 || len(loc.extents) == 0 {
			return c, bad("item %d's data is not in the file", id)
		}
		for _, e := range loc.extents {
			if e.off < 0 || e.n < 0 || e.off > size || e.n > size-e.off {
				return c, bad("item %d's data out of the file", id)
			}
		}
		c.extents = loc.extents
		return c, nil
	}
	switch types[primary] {
	case "grid":
		loc, ok := locs[primary]
		if !ok {
			return nil, bad("the grid has no data")
		}
		raw, err := readLoc(r, size, loc, idat, 16)
		if err != nil {
			return nil, err
		}
		g := &reader{b: raw}
		g.u8()
		flags := g.u8()
		img.Rows, img.Cols = g.u8()+1, g.u8()+1
		if flags&1 == 0 {
			img.W, img.H = g.u16(), g.u16()
		} else {
			img.W, img.H = int(g.u32()), int(g.u32())
		}
		if g.err {
			return nil, bad("grid cut short")
		}
		tiles := dimg[primary]
		if len(tiles) != img.Rows*img.Cols {
			return nil, bad("a grid of %d × %d with %d tiles", img.Cols, img.Rows, len(tiles))
		}
		for i, t := range tiles {
			c, err := codedOf(t)
			if err != nil {
				return nil, err
			}
			tw, th, err := sides(t)
			if err != nil {
				return nil, err
			}
			if i == 0 {
				img.TileW, img.TileH = tw, th
			} else if tw != img.TileW || th != img.TileH {
				return nil, bad("tiles of %d × %d and %d × %d", img.TileW, img.TileH, tw, th)
			}
			img.tiles = append(img.tiles, c)
		}
		if img.W <= 0 || img.H <= 0 || img.W > img.Cols*img.TileW || img.H > img.Rows*img.TileH || img.W > MaxSide || img.H > MaxSide {
			return nil, bad("a grid of %d × %d from %d × %d tiles of %d × %d", img.W, img.H, img.Cols, img.Rows, img.TileW, img.TileH)
		}
	default:
		c, err := codedOf(primary)
		if err != nil {
			return nil, err
		}
		if img.W, img.H, err = sides(primary); err != nil {
			return nil, err
		}
		img.Cols, img.Rows, img.TileW, img.TileH = 1, 1, img.W, img.H
		img.tiles = []coded{c}
	}
	for _, p := range propsOf(primary) {
		switch {
		case p.typ == "irot" && len(p.data) >= 1:
			// Anticlockwise quarter turns.
			img.Orient = img.Orient.rotate(4 - int(p.data[0]&3))
		case p.typ == "imir" && len(p.data) >= 1:
			img.Orient = img.Orient.mirror(p.data[0]&1 == 1)
		}
	}
	return img, nil
}

func readIloc(b []byte, locs map[int64]location) error {
	v, _, r := full(b)
	if v > 2 {
		return bad("iloc version %d", v)
	}
	s := r.u8()
	offSize, lenSize := s>>4, s&15
	s = r.u8()
	baseSize, idxSize := s>>4, 0
	if v > 0 {
		idxSize = s & 15
	}
	n := int64(r.u16())
	if v == 2 {
		n = r.u32()
	}
	if n > maxItems {
		return bad("iloc of %d items", n)
	}
	for range n {
		id := int64(r.u16())
		if v == 2 {
			id = r.u32()
		}
		method := 0
		if v > 0 {
			method = r.u16() & 15
		}
		r.u16()
		base := r.uint(baseSize)
		count := r.u16()
		var l location
		l.method = method
		for range count {
			if idxSize > 0 {
				r.uint(idxSize)
			}
			off, n := r.uint(offSize), r.uint(lenSize)
			if r.err {
				break
			}
			l.extents = append(l.extents, extent{off: base + off, n: n})
			if len(l.extents) > maxItems {
				return bad("an item of more than %d extents", maxItems)
			}
		}
		if r.err {
			return bad("iloc cut short")
		}
		locs[id] = l
	}
	return nil
}

func readIpma(b []byte, assoc map[int64][]int) error {
	v, flags, r := full(b)
	n := r.u32()
	if n > maxItems {
		return bad("ipma of %d items", n)
	}
	for range n {
		id := r.id(v)
		count := r.u8()
		for range count {
			if flags&1 != 0 {
				assoc[id] = append(assoc[id], r.u16()&0x7fff)
			} else {
				assoc[id] = append(assoc[id], r.u8()&0x7f)
			}
		}
		if r.err {
			return bad("ipma cut short")
		}
	}
	return nil
}

// hvcC is an HEVC decoder configuration's parameter sets and the size of
// its NAL units' lengths.
func hvcC(b []byte) ([][]byte, int, error) {
	r := &reader{b: b}
	r.take(21)
	lenSize := r.u8()&3 + 1
	arrays := r.u8()
	var nals [][]byte
	for range arrays {
		r.u8()
		count := r.u16()
		for range count {
			nals = append(nals, r.take(r.u16()))
		}
	}
	if r.err || lenSize == 3 || len(nals) == 0 {
		return nil, 0, bad("hvcC damaged")
	}
	return nals, lenSize, nil
}

// readLoc is an item's data of at most most bytes, in the file or idat.
func readLoc(r io.ReaderAt, size int64, l location, idat []byte, most int64) ([]byte, error) {
	var out []byte
	for _, e := range l.extents {
		n := e.n
		switch l.method {
		case 0:
			if n == 0 {
				n = size - e.off
			}
			if e.off < 0 || n < 0 || e.off > size || n > size-e.off || int64(len(out))+n > most {
				return nil, bad("an item's data out of the file")
			}
			b := make([]byte, n)
			if _, err := r.ReadAt(b, e.off); err != nil {
				return nil, bad("reading an item: %v", err)
			}
			out = append(out, b...)
		case 1:
			if n == 0 {
				n = int64(len(idat)) - e.off
			}
			if e.off < 0 || n < 0 || e.off > int64(len(idat)) || n > int64(len(idat))-e.off || int64(len(out))+n > most {
				return nil, bad("an item's data out of idat")
			}
			out = append(out, idat[e.off:e.off+n]...)
		default:
			return nil, bad("an item's data in another item")
		}
	}
	return out, nil
}

// Coded is about the size of the stream WriteStream writes.
func (im *Image) Coded() int64 {
	var n int64
	for _, t := range im.tiles {
		for _, c := range t.config {
			n += int64(len(c)) + 4
		}
		for _, e := range t.extents {
			n += e.n + 2
		}
	}
	return n
}

// WriteStream writes the image's tiles, row by row, to w as one stream a
// decoder reads alone: HEVC in Annex B (each tile its parameter sets, then
// its NAL units after start codes), AV1 as low-overhead OBUs (each tile a
// temporal unit: a temporal delimiter, its config OBUs, its OBUs). r is
// the file ParseHEIF read, of size bytes.
func (im *Image) WriteStream(w io.Writer, r io.ReaderAt, size int64) error {
	if im.Coded() > maxCoded {
		return bad("%d bytes of coded data", im.Coded())
	}
	start := []byte{0, 0, 0, 1}
	for _, t := range im.tiles {
		raw, err := readLoc(r, size, location{extents: t.extents}, nil, maxCoded)
		if err != nil {
			return err
		}
		var out []byte
		switch im.Codec {
		case HEVC:
			for _, c := range t.config {
				out = append(append(out, start...), c...)
			}
			for len(raw) > 0 {
				if len(raw) < t.lenSize {
					return bad("a NAL unit's length cut short")
				}
				var n uint64
				for _, b := range raw[:t.lenSize] {
					n = n<<8 | uint64(b)
				}
				raw = raw[t.lenSize:]
				if n > uint64(len(raw)) {
					return bad("a NAL unit of %d bytes in %d", n, len(raw))
				}
				out = append(append(out, start...), raw[:n]...)
				raw = raw[n:]
			}
		case AV1:
			out = append(out, 0x12, 0x00)
			for _, c := range t.config {
				out = append(out, c...)
			}
			out = append(out, raw...)
		}
		if _, err := w.Write(out); err != nil {
			return err
		}
	}
	return nil
}
