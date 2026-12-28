package adscan

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
	"github.com/ulikunitz/xz/lzma"
)

// The scan looks into what is compressed in a package (a zip; a gzip,
// bzip2, xz, zstd or brotli stream; a tar in one of those) within limits
// that hold for the whole package. A file past a limit, compressed in a
// way the scan cannot unpack (a zip member encrypted or in another
// method), or that starts as one of those but cannot be opened at all,
// cannot be scanned: a finding of KindUnscanned, refused as a match is.
const (
	// MaxUnpacked is what a package's compressed data may unpack to in
	// all: as much as a package may hold (pkg.MaxSize).
	MaxUnpacked = 64 << 20
	// MaxDepth is how deep archives nest: one in one in the package is
	// looked into, one more is not.
	MaxDepth = 2
	// MaxRatio is how many times its compressed size a member may unpack
	// to once it is past ratioFloor; smaller ones cost nothing.
	MaxRatio   = 100
	ratioFloor = 1 << 20
	// MaxMembers is how many members a package's archives may have in all.
	MaxMembers = 10000
)

// The entries of a finding of KindUnscanned.
const (
	unscannedLimit  = "limits"
	unscannedFormat = "format"
)

func unscanned(file, entry, why string) Finding {
	return Finding{File: file, Match: why, Entry: entry, Kind: KindUnscanned}
}

func tooMany(file string) Finding {
	return unscanned(file, unscannedLimit, fmt.Sprintf("more than %d archive members in the package", MaxMembers))
}

// unopened is a file that starts as format (a zip member: is one) but of
// which nothing can be read: a lenient unpacker might read what the scan
// cannot.
func unopened(file, format string, err error) Finding {
	if format == "" {
		return unscanned(file, unscannedFormat, fmt.Sprintf("it cannot be opened: %v", err))
	}
	return unscanned(file, unscannedFormat, fmt.Sprintf("it looks like %s but cannot be opened: %v", format, err))
}

// tooWide is the limit of an xz dictionary or a zstd window, which a
// decoder may make room for before it unpacks a byte.
var tooWide = fmt.Sprintf("it needs a window of more than %d MB to unpack", MaxUnpacked>>20)

// zipMethods are the zip methods the scan unpacks as the stream of that
// format a member's data is, beyond archive/zip's own.
var zipMethods = map[uint16]string{93: "zstd", 95: "xz"}

// unpacker is the scan of one package: what its compressed data may still
// unpack to and how many members its archives have had. seen, in tests, is
// given every piece of data the scan reads.
type unpacker struct {
	s       *Scanner
	left    int64
	members int
	seen    func(name string, data []byte)
}

func (s *Scanner) unpacker() *unpacker { return &unpacker{s: s, left: MaxUnpacked} }

// span is the bytes [lo, hi) of a file a member's data is, which the
// member's own scan covers.
type span struct{ lo, hi int }

// union is spans in order, overlapping ones (a zip's members may share
// their data) made one.
func union(spans []span) []span {
	slices.SortFunc(spans, func(a, b span) int { return a.lo - b.lo })
	var out []span
	for _, s := range spans {
		if n := len(out); n > 0 && s.lo <= out[n-1].hi {
			out[n-1].hi = max(out[n-1].hi, s.hi)
			continue
		}
		out = append(out, s)
	}
	return out
}

func inSpans(spans []span, off int) bool {
	i := sort.Search(len(spans), func(i int) bool { return spans[i].hi > off })
	return i < len(spans) && spans[i].lo <= off
}

// file scans a file and, when it is compressed, what is in it; depth is
// how many archives it is in.
func (u *unpacker) file(name string, raw []byte, depth int) []Finding {
	inner, skip := u.open(name, raw, depth)
	return u.piece(name, raw, inner, skip)
}

// piece is a piece of data's own findings, but in its members' data,
// then its members'.
func (u *unpacker) piece(name string, raw []byte, inner []Finding, skip []span) []Finding {
	if u.seen != nil {
		u.seen(name, raw)
	}
	return append(u.s.scan(name, raw, union(skip)), inner...)
}

// open looks into raw if it is compressed: the findings in it, and the
// spans of raw that are members' data as it is (stored).
func (u *unpacker) open(name string, raw []byte, depth int) ([]Finding, []span) {
	format := sniff(name, raw)
	switch {
	case format == "":
		return nil, nil
	case depth == MaxDepth:
		return []Finding{unscanned(name, unscannedLimit, fmt.Sprintf("a %s nested deeper than %d archives", format, MaxDepth))}, nil
	case format == "zip":
		return u.zip(name, raw, depth)
	}
	return u.stream(name, raw, format, depth), nil
}

// sniff is the compression raw starts with, or brotli's by the name of a
// file that is not text (brotli has no magic number); "" for none.
func sniff(name string, raw []byte) string {
	switch {
	case bytes.HasPrefix(raw, []byte("PK\x03\x04")), bytes.HasPrefix(raw, []byte("PK\x05\x06")):
		return "zip"
	case bytes.HasPrefix(raw, []byte{0x1f, 0x8b, 8}):
		return "gzip"
	case len(raw) >= 10 && string(raw[:3]) == "BZh" && '1' <= raw[3] && raw[3] <= '9' && string(raw[4:10]) == "1AY&SY":
		return "bzip2"
	case bytes.HasPrefix(raw, []byte("\xfd7zXZ\x00")):
		return "xz"
	case bytes.HasPrefix(raw, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		return "zstd"
	case strings.HasSuffix(strings.ToLower(name), ".br") && !(utf8.Valid(raw) && bytes.IndexByte(raw, 0) < 0):
		return "brotli"
	}
	return ""
}

// zip scans a zip's members. A stored member's data is the zip's bytes as
// they are, which the zip's own scan then leaves to the member's.
func (u *unpacker) zip(name string, raw []byte, depth int) ([]Finding, []span) {
	// archive/zip reads every directory header there is (the end
	// record's count holds only 16 bits), each starting PK\1\2: a bound
	// on what it makes room for, before it does.
	if u.members+bytes.Count(raw, []byte("PK\x01\x02")) > MaxMembers {
		return []Finding{tooMany(name)}, nil
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return []Finding{unopened(name, "zip", err)}, nil
	}
	u.members += len(zr.File)
	zr.RegisterDecompressor(12, func(r io.Reader) io.ReadCloser { return io.NopCloser(bzip2.NewReader(r)) })
	var out []Finding
	var skip []span
	// The members' compressed bytes, read so far: within the zip's own
	// unless members share theirs, as a zip bomb's do, whose deflate
	// unpacking to nothing (empty blocks) the limits on what is unpacked
	// never count.
	var read int64
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		member := name + "!" + clean(f.Name)
		if f.Flags&1 != 0 {
			out = append(out, unscanned(member, unscannedFormat, "encrypted"))
			continue
		}
		at, err := f.DataOffset()
		if err == nil && at > int64(len(raw)) {
			err = io.ErrUnexpectedEOF
		}
		if err != nil {
			out = append(out, unopened(member, "", err))
			continue
		}
		size := int64(min(f.CompressedSize64, uint64(int64(len(raw))-at)))
		if read += size; read > int64(len(raw)) {
			out = append(out, unscanned(member, unscannedLimit, "it shares its compressed data with other members"))
			break
		}
		data, limit, err := u.member(f, raw[at:at+size])
		switch {
		case errors.Is(err, zip.ErrAlgorithm):
			out = append(out, unscanned(member, unscannedFormat, fmt.Sprintf("zip method %d, which the scan cannot unpack", f.Method)))
			continue
		case limit != "":
			out = append(out, unscanned(member, unscannedLimit, limit))
			continue
		case err != nil && len(data) == 0:
			out = append(out, unopened(member, zipMethods[f.Method], err))
			continue
		}
		if err == nil && f.Method == zip.Store && int64(len(data)) == size {
			skip = append(skip, span{int(at), int(at + size)})
		}
		out = append(out, u.file(member, data, depth+1)...)
	}
	return out, skip
}

// member unpacks a zip member whose compressed data is in: through
// archive/zip in its methods, as a stream of the format it is in the
// scan's.
func (u *unpacker) member(f *zip.File, in []byte) ([]byte, string, error) {
	hint := int64(min(f.UncompressedSize64, MaxUnpacked))
	if format, ok := zipMethods[f.Method]; ok {
		data, _, limit, err := u.unpack(format, in, hint)
		return data, limit, err
	}
	rc, err := f.Open()
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	return u.read(rc, int64(len(in)), hint)
}

// stream scans what a compressed stream unpacks to, named for the file in
// a gzip's header or else as the stream's name less its extension.
func (u *unpacker) stream(name string, raw []byte, format string, depth int) []Finding {
	data, inner, limit, err := u.unpack(format, raw, 4*int64(len(raw)))
	switch {
	case limit != "":
		return []Finding{unscanned(name, unscannedLimit, limit)}
	case err != nil && len(data) == 0:
		return []Finding{unopened(name, format, err)}
	}
	if b := path.Base(inner); inner != "" && b != "." && b != "/" {
		inner = b
	} else {
		inner = unpackedName(path.Base(name))
	}
	inner = name + "!" + clean(inner)
	if len(data) < 512 || string(data[257:262]) != "ustar" {
		return u.file(inner, data, depth+1)
	}
	members, skip := u.tar(inner, data, depth+1)
	return u.piece(inner, data, members, skip)
}

func unpackedName(base string) string {
	low := strings.ToLower(base)
	for _, e := range [][2]string{{".tgz", ".tar"}, {".tbz2", ".tar"}, {".tbz", ".tar"}, {".txz", ".tar"}, {".tzst", ".tar"},
		{".gz", ""}, {".gzip", ""}, {".bz2", ""}, {".xz", ""}, {".zst", ""}, {".zstd", ""}, {".br", ""}} {
		if strings.HasSuffix(low, e[0]) && len(base) > len(e[0]) {
			return base[:len(base)-len(e[0])] + e[1]
		}
	}
	return base
}

// tar scans the files of a tar a stream unpacked to: their data is in it
// as it is (but a sparse file's, which the tar's own scan covers).
func (u *unpacker) tar(name string, data []byte, depth int) ([]Finding, []span) {
	br := bytes.NewReader(data)
	tr := tar.NewReader(br)
	var out []Finding
	var skip []span
	for {
		h, err := tr.Next()
		if err != nil {
			return out, skip
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != 0 || sparse(h) {
			continue
		}
		if u.members == MaxMembers {
			return append(out, tooMany(name)), skip
		}
		u.members++
		lo := len(data) - br.Len()
		hi := lo + int(min(h.Size, int64(br.Len())))
		skip = append(skip, span{lo, hi})
		out = append(out, u.file(name+"!"+clean(h.Name), data[lo:hi], depth)...)
	}
}

func sparse(h *tar.Header) bool {
	for k := range h.PAXRecords {
		if strings.HasPrefix(k, "GNU.sparse.") {
			return true
		}
	}
	return false
}

// unpack is what format's stream in raw unpacks to within the package's
// limits, which it passes (then no data), and the stream's error; inner is
// the name of the file in it if it has one (gzip's header). hint is the
// size it unpacks to as the stream's container says, if the stream does
// not say. A decoder that panics has opened nothing.
func (u *unpacker) unpack(format string, raw []byte, hint int64) (data []byte, inner, limit string, err error) {
	// A decoder's own buffers (xz's dictionary, brotli's window) come
	// before what it unpacks: none once the package's total is spent.
	if u.left <= 0 {
		return nil, "", u.past(1, int64(len(raw))), nil
	}
	defer func() {
		if p := recover(); p != nil {
			data, inner, limit, err = nil, "", "", fmt.Errorf("%s: %v", format, p)
		}
	}()
	in := bytes.NewReader(raw)
	var r io.Reader
	switch format {
	case "gzip":
		zr, err := gzip.NewReader(in)
		if err != nil {
			return nil, "", "", err
		}
		r, inner, hint = zr, zr.Name, int64(binary.LittleEndian.Uint32(raw[len(raw)-4:]))
	case "bzip2":
		r = bzip2.NewReader(in)
	case "xz":
		xr, err := xz.ReaderConfig{DictCap: MaxUnpacked}.NewReader(in)
		if err != nil {
			return nil, "", "", err
		}
		r, hint = xr, xzSize(raw, hint)
	case "brotli":
		r = brotli.NewReader(in)
	case "zstd":
		data, limit, err = u.zstd(raw)
		return data, "", limit, err
	default:
		return nil, "", "", fmt.Errorf("no decoder of %s", format)
	}
	data, limit, err = u.read(r, int64(len(raw)), hint)
	if dict := (*lzma.ErrDictSize)(nil); errors.As(err, &dict) {
		return nil, "", tooWide, nil
	}
	// ulikunitz/xz reads an xz cut short between its blocks as one that
	// ends there; only the footer, "YZ" before any padding, ends one.
	if format == "xz" && err == nil && limit == "" && !bytes.HasSuffix(bytes.TrimRight(raw, "\x00"), []byte("YZ")) {
		err = io.ErrUnexpectedEOF
	}
	return data, inner, limit, err
}

// xzSize is what an xz file's streams unpack to as their indexes say, read
// back from its end, or else size: an index cut off, broken or not
// adding up to the blocks before it says nothing. The decoder checks an
// index against the blocks only once it has unpacked them: it may lie.
func xzSize(raw []byte, size int64) int64 {
	var total uint64
	end := int64(len(raw))
	for end > 0 {
		for end >= 4 && binary.LittleEndian.Uint32(raw[end-4:]) == 0 {
			end -= 4
		}
		if end < 32 {
			return size
		}
		foot := raw[end-12 : end]
		at := end - 12 - (int64(binary.LittleEndian.Uint32(foot[4:]))+1)*4
		if string(foot[10:]) != "YZ" || binary.LittleEndian.Uint32(foot) != crc32.ChecksumIEEE(foot[4:10]) || at < 12 {
			return size
		}
		index := raw[at : end-12]
		if len(index) < 8 || index[0] != 0 || binary.LittleEndian.Uint32(index[len(index)-4:]) != crc32.ChecksumIEEE(index[:len(index)-4]) {
			return size
		}
		p := index[1 : len(index)-4]
		count, k := binary.Uvarint(p)
		if k <= 0 {
			return size
		}
		p = p[k:]
		var blocks uint64
		for ; count > 0; count-- {
			unpadded, k := binary.Uvarint(p)
			if k <= 0 || unpadded > uint64(at) {
				return size
			}
			unpacked, j := binary.Uvarint(p[k:])
			if j <= 0 {
				return size
			}
			p = p[k+j:]
			blocks += (unpadded + 3) &^ 3
			total += min(unpacked, MaxUnpacked)
		}
		start := at - 12 - int64(min(blocks, uint64(at)))
		if len(p) > 3 || len(bytes.Trim(p, "\x00")) > 0 || start < 0 ||
			!bytes.HasPrefix(raw[start:], []byte("\xfd7zXZ\x00")) || !bytes.Equal(raw[start+6:start+8], foot[8:10]) {
			return size
		}
		end = start
	}
	return int64(total)
}

// zstd is unpack's of zstd, whose stream reader makes room for a frame's
// whole window before it unpacks a byte: unpacked whole, into room for
// what its first frame says it holds or else for eight times its size,
// and again into room for what it may unpack to when that is too little.
func (u *unpacker) zstd(raw []byte) ([]byte, string, error) {
	d, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true),
		zstd.WithDecoderMaxWindow(MaxUnpacked), zstd.WithDecoderMaxMemory(MaxUnpacked), zstd.WithDecodeAllCapLimit(true))
	if err != nil {
		return nil, "", err
	}
	defer d.Close()
	in := int64(len(raw))
	most := u.most(in)
	room := min(most, max(8*in, 64<<10))
	var h zstd.Header
	if h.Decode(raw) == nil && h.HasFCS {
		room = int64(min(h.FrameContentSize, uint64(most)))
	}
	data, err := d.DecodeAll(raw, make([]byte, 0, room+1))
	if errors.Is(err, zstd.ErrDecoderSizeExceeded) && room < most {
		data, err = d.DecodeAll(raw, make([]byte, 0, most+1))
	}
	switch {
	case errors.Is(err, zstd.ErrWindowSizeExceeded):
		return nil, tooWide, nil
	case errors.Is(err, zstd.ErrDecoderSizeExceeded):
		return nil, u.past(most+1, in), nil
	}
	if limit := u.past(int64(len(data)), in); limit != "" {
		return nil, limit, nil
	}
	u.left -= int64(len(data))
	return data, "", err
}

// read unpacks r, from in bytes of compressed data, within the package's
// limits; past one it stops and says which. hint is the size it says it
// unpacks to, which may be a lie: room for it is only made within the
// limits, and room too small for what comes doubles up to them.
func (u *unpacker) read(r io.Reader, in, hint int64) ([]byte, string, error) {
	most := u.most(in)
	data := make([]byte, 0, max(0, min(hint, most))+512)
	for {
		if len(data) == cap(data) {
			grown := make([]byte, len(data), min(2*int64(cap(data)), most+512))
			copy(grown, data)
			data = grown
		}
		n, err := r.Read(data[len(data):min(cap(data), len(data)+64<<10)])
		data = data[:len(data)+n]
		if limit := u.past(int64(len(data)), in); limit != "" {
			return nil, limit, nil
		}
		if err != nil {
			u.left -= int64(len(data))
			if err == io.EOF {
				err = nil
			}
			return data, "", err
		}
	}
}

// most is what in bytes of compressed data may unpack to.
func (u *unpacker) most(in int64) int64 { return min(u.left, max(ratioFloor, MaxRatio*in)) }

// past is the limit n bytes unpacked from in pass, if they pass one, and
// then takes them from what the package may still unpack to.
func (u *unpacker) past(n, in int64) string {
	switch {
	case n > u.left:
		u.left = 0
		return fmt.Sprintf("the package's compressed data unpacks to more than %d MB", MaxUnpacked>>20)
	case n > ratioFloor && n > MaxRatio*in:
		u.left -= n
		return fmt.Sprintf("it unpacks to more than %d times its size", MaxRatio)
	}
	return ""
}

// clean is a member's name as evidence: a control character as "?".
func clean(name string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return '?'
		}
		return r
	}, name)
}
