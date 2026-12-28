package adscan

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/pkg"
)

// The scan looks no further than its limits, and a file past one cannot
// be scanned, which refuses it as a match does: archives nested deeper
// than MaxDepth; a member that unpacks to more than MaxRatio times its
// size, in any format; an xz dictionary or a zstd window over MaxUnpacked;
// more than MaxUnpacked (past which no decoder starts), or more than
// MaxMembers members, in the package;
// members of a zip unpacking more compressed data than the zip has (they
// share it); compression the scan cannot unpack. A stream that says it is
// small but has room for much is unpacked in room for what it holds.
func TestArchiveLimits(t *testing.T) {
	if MaxUnpacked != pkg.MaxSize {
		t.Errorf("MaxUnpacked %d, a package's limit %d", MaxUnpacked, pkg.MaxSize)
	}
	zeros := string(make([]byte, 2<<20))
	deep := zipOf(t, zip.Deflate, "b.zip", string(zipOf(t, zip.Deflate, "c.js", "let x = 1")))
	// Bytes made with the program each format has, then made to ask for
	// a 4 GB dictionary and a 128 MB window.
	wideXZ := xzWindow(t, xzOf(t, []byte("let x = 1")), 40)
	wideZstd := zstdWindow(27, "let x = 1")
	Default() // its list, built at the first use, is not the scan's to count
	for _, c := range []struct {
		name string
		raw  []byte
		want string
		most int
	}{
		{"outer.zip", zipOf(t, zip.Deflate, "a.zip", string(deep)), "outer.zip!a.zip!b.zip: cannot be scanned: a zip nested deeper than 2 archives", 2 << 20},
		{"bomb.zip", zipOf(t, zip.Deflate, "zeros", zeros), "bomb.zip!zeros: cannot be scanned: it unpacks to more than 100 times its size", 4 << 20},
		{"zeros.gz", gzipOf(t, "", []byte(zeros)), "zeros.gz: cannot be scanned: it unpacks to more than 100 times its size", 4 << 20},
		{"zeros.xz", xzOf(t, []byte(zeros)), "zeros.xz: cannot be scanned: it unpacks to more than 100 times its size", 8 << 20},
		{"zeros.zst", zstdOf(t, []byte(zeros), true), "zeros.zst: cannot be scanned: it unpacks to more than 100 times its size", 4 << 20},
		{"sized.zst", zstdOf(t, []byte(zeros), false), "sized.zst: cannot be scanned: it unpacks to more than 100 times its size", 4 << 20},
		{"zeros.br", brotliOf(t, []byte(zeros)), "zeros.br: cannot be scanned: it unpacks to more than 100 times its size", 8 << 20},
		{"z.zip", zipOf(t, 93, "zeros", zeros), "z.zip!zeros: cannot be scanned: it unpacks to more than 100 times its size", 4 << 20},
		{"x.zip", zipOf(t, 95, "zeros", zeros), "x.zip!zeros: cannot be scanned: it unpacks to more than 100 times its size", 8 << 20},
		{"wide.xz", wideXZ, "wide.xz: cannot be scanned: it needs a window of more than 64 MB to unpack", 2 << 20},
		{"wide.zst", wideZstd, "wide.zst: cannot be scanned: it needs a window of more than 64 MB to unpack", 2 << 20},
		{"e.zip", rawZip(t, zip.FileHeader{Name: "a.js", Flags: 1}, "\x8a\x11secret"), "e.zip!a.js: cannot be scanned: encrypted", 2 << 20},
		{"l.zip", rawZip(t, zip.FileHeader{Name: "a.js", Method: 14}, "\x09\x14lzma"), "l.zip!a.js: cannot be scanned: zip method 14, which the scan cannot unpack", 2 << 20},
	} {
		var found []Finding
		if n := allocated(func() { found = Default().File(c.name, c.raw) }); n > uint64(c.most) {
			t.Errorf("%s: %d MB allocated", c.name, n>>20)
		}
		if len(found) != 1 || found[0].Kind != KindUnscanned || found[0].String() != c.want {
			t.Errorf("%s: %q, want %q", c.name, evidence(found), c.want)
		}
	}
	for name, raw := range map[string][]byte{
		"small.zip": zipOf(t, zip.Deflate, "zeros", zeros[:ratioFloor]),
		"notes.br":  []byte("Breton notes: no compression here"),
		"a.xz":      xzWindow(t, xzOf(t, []byte("let x = 1")), 28),
		"a.zst":     zstdWindow(26, "let x = 1"),
	} {
		var found []Finding
		if n := allocated(func() { found = Default().File(name, raw) }); len(found) != 0 || n > 2<<20 {
			t.Errorf("%s: %q, %d KB allocated", name, evidence(found), n>>10)
		}
	}

	u := Default().unpacker()
	u.left = 1 << 20
	text := strings.Repeat("let a = 1;\n", 60000)
	if found := u.file("a.zip", zipOf(t, zip.Deflate, "1.js", text, "2.js", text), 0); len(found) != 1 ||
		found[0].String() != "a.zip!2.js: cannot be scanned: the package's compressed data unpacks to more than 64 MB" || u.left != 0 {
		t.Errorf("over the package's total: %q, %d left", evidence(found), u.left)
	}
	for name, raw := range map[string][]byte{"z.xz": xzOf(t, []byte(zeros)), "z.zst": zstdOf(t, []byte(zeros), true), "z.br": brotliOf(t, []byte(zeros))} {
		var found []Finding
		if n := allocated(func() { found = u.file(name, raw, 0) }); len(found) != 1 ||
			found[0].String() != name+": cannot be scanned: the package's compressed data unpacks to more than 64 MB" || n > 64<<10 {
			t.Errorf("%s once the package's total is spent: %q, %d KB allocated", name, evidence(found), n>>10)
		}
	}

	many := func(n int) []byte {
		var pairs []string
		for i := range n {
			pairs = append(pairs, fmt.Sprintf("f%d", i), "")
		}
		return zipOf(t, zip.Store, pairs...)
	}
	if found := Default().File("many.zip", many(MaxMembers+1)); len(found) != 1 || found[0].String() != "many.zip: cannot be scanned: more than 10000 archive members in the package" {
		t.Errorf("too many members: %q", evidence(found))
	}
	half := many(MaxMembers/2 + 1)
	if found := Default().Files(map[string][]byte{"a.zip": half, "b.zip": half}); len(found) != 1 || found[0].File != "b.zip" || found[0].Kind != KindUnscanned {
		t.Errorf("too many members in the package: %q", evidence(found))
	}

	broken := zipOf(t, zip.Deflate, "a.js", "fetch('https://pos.baidu.com/x')\n"+text)
	zr, _ := zip.NewReader(bytes.NewReader(broken), int64(len(broken)))
	at, _ := zr.File[0].DataOffset()
	broken[at+int64(zr.File[0].CompressedSize64)-2] ^= 0xff
	if got := evidence(Default().File("broken.zip", broken)); !slices.Equal(got, []string{"broken.zip!a.js:1:16: pos.baidu.com"}) {
		t.Errorf("a broken member: %q", got)
	}

	if found := Default().File("o.zip", overlapping(t, 3, text)); len(found) != 1 ||
		found[0].String() != "o.zip!a.js: cannot be scanned: it shares its compressed data with other members" {
		t.Errorf("members sharing their data: %q", evidence(found))
	}

	bomb := Default().File("bomb.zip", zipOf(t, zip.Deflate, "zeros", zeros))
	if err := (&Error{Findings: bomb}); !err.Unscanned() || !strings.HasPrefix(err.Error(), "it has compressed data the scan for third-party advertising or tracking cannot look into") ||
		!strings.Contains(err.Error(), Section) {
		t.Errorf("unscanned: %v", err)
	}
	if err := (&Error{Findings: append(Default().File("a.js", []byte("hm.baidu.com")), bomb...)}); err.Unscanned() || !strings.HasPrefix(err.Error(), "found third-party advertising or tracking") {
		t.Errorf("a match and an unscanned file: %v", err)
	}
}

// What starts as an archive or a compressed stream (a file, or a member of
// a zip) but cannot be opened at all, nothing of it unpacked, cannot be
// scanned either: a lenient unpacker in the app's own code might read what
// the scan cannot. One broken further on is scanned as far as it unpacks
// (TestArchiveLimits).
func TestArchiveUnopened(t *testing.T) {
	notZip := "PK\x03\x04 and then no zip"
	for _, c := range []struct {
		name string
		raw  []byte
		want string
	}{
		{"lib.zip", []byte(notZip), "lib.zip: cannot be scanned: it looks like zip but cannot be opened: zip: not a valid zip file"},
		{"main.js.gz", []byte("\x1f\x8b\x08\x00"), "main.js.gz: cannot be scanned: it looks like gzip but cannot be opened: "},
		{"data.xz", []byte("\xfd7zXZ\x00\x00\x04\xe6\xd6\xb4\x46"), "data.xz: cannot be scanned: it looks like xz but cannot be opened: "},
		{"data.bin", []byte{0x28, 0xb5, 0x2f, 0xfd, 0x24, 0x05, 0x29, 0x00}, "data.bin: cannot be scanned: it looks like zstd but cannot be opened: "},
		{"main.js.br", []byte{0x11, 0xff, 0x00}, "main.js.br: cannot be scanned: it looks like brotli but cannot be opened: "},
		{"in.zip", zipOf(t, zip.Store, "lib.zip", notZip), "in.zip!lib.zip: cannot be scanned: it looks like zip but cannot be opened: zip: not a valid zip file"},
		{"x.zip", rawZip(t, zip.FileHeader{Name: "a.js", Method: 95}, "no xz"), "x.zip!a.js: cannot be scanned: it looks like xz but cannot be opened: "},
		{"d.zip", rawZip(t, zip.FileHeader{Name: "a.js", Method: zip.Deflate}, "\xff\xff"), "d.zip!a.js: cannot be scanned: it cannot be opened: "},
	} {
		found := Default().File(c.name, c.raw)
		if len(found) != 1 || found[0].Kind != KindUnscanned || found[0].Entry != "format" || !strings.HasPrefix(found[0].String(), c.want) {
			t.Errorf("%s: %q, want %q", c.name, evidence(found), c.want)
		}
	}
}

// What xz and brotli unpack to, which they do not say the size of, is held
// in room made once for what an xz's index says it unpacks to, or else
// doubling as it comes. An index that lies or is cut off changes only the
// room, never past the limits: such an xz is scanned, or refused, as it
// unpacks.
func TestArchiveRoom(t *testing.T) {
	Default()
	text := program(16 << 20)
	for name, raw := range map[string][]byte{"data.js.xz": xzOf(t, text), "data.js.br": brotliOf(t, text)} {
		var found []Finding
		n := allocated(func() { found = Default().File(name, raw) })
		if want := name + "!data.js:2:11: hm.baidu.com"; !slices.Equal(evidence(found), []string{want}) {
			t.Errorf("%s: %q, want %q", name, evidence(found), want)
		}
		if n > 3*uint64(len(text)) {
			t.Errorf("%s: %d MB allocated to unpack %d MB", name, n>>20, len(text)>>20)
		}
	}

	js := []byte("x\n  https://hm.baidu.com/hm.js\n" + strings.Repeat("// so that it compresses\n", 20))
	zeros := make([]byte, 2<<20)
	bomb := ": cannot be scanned: it unpacks to more than 100 times its size"
	for _, c := range []struct {
		name string
		raw  []byte
		want string
		most int
	}{
		{"less.js.xz", xzIndexed(t, xzOf(t, js), 1), "less.js.xz!less.js:2:11: hm.baidu.com", 1 << 20},
		{"more.js.xz", xzIndexed(t, xzOf(t, js), 1<<40), "more.js.xz!more.js:2:11: hm.baidu.com", 2 << 20},
		{"cut.js.xz", xzIndexed(t, xzOf(t, js), -1), "cut.js.xz!cut.js:2:11: hm.baidu.com", 1 << 20},
		{"less.xz", xzIndexed(t, xzOf(t, zeros), 1), "less.xz" + bomb, 8 << 20},
		{"more.xz", xzIndexed(t, xzOf(t, zeros), 1<<40), "more.xz" + bomb, 8 << 20},
		{"cut.xz", xzIndexed(t, xzOf(t, zeros), -1), "cut.xz" + bomb, 8 << 20},
	} {
		var found []Finding
		if n := allocated(func() { found = Default().File(c.name, c.raw) }); n > uint64(c.most) {
			t.Errorf("%s: %d KB allocated", c.name, n>>10)
		}
		if got := evidence(found); !slices.Equal(got, []string{c.want}) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// An xz's index is read back from its end, through every stream in it; one
// that is cut off, broken or does not add up says nothing.
func TestXZSize(t *testing.T) {
	js := []byte("x\n  https://hm.baidu.com/hm.js\n")
	a, b := xzOf(t, js), xzOf(t, program(1<<20))
	broken := slices.Clone(a)
	broken[len(broken)-13] ^= 1
	for i, c := range []struct {
		raw  []byte
		want int64
	}{
		{a, int64(len(js))},
		{slices.Concat(a, make([]byte, 8)), int64(len(js))},
		{slices.Concat(a, make([]byte, 4), b), int64(len(js)) + 1<<20},
		{xzIndexed(t, a, 1), 1},
		{xzIndexed(t, a, 1<<40), MaxUnpacked},
		{xzIndexed(t, a, -1), -1},
		{slices.Concat(xzIndexed(t, a, -1), b), -1},
		{slices.Concat(a, make([]byte, 3)), -1},
		{slices.Concat(a, []byte("YZ")), -1},
		{broken, -1},
	} {
		if got := xzSize(c.raw, -1); got != c.want {
			t.Errorf("%d: %d, want %d", i, got, c.want)
		}
	}
}

// program is n bytes of code, hm.baidu.com on its second line: lines of a
// few kinds, which xz and brotli compress 11 to 15 times.
func program(n int) []byte {
	r := rand.New(rand.NewPCG(1, 2))
	b := []byte("x\n  https://hm.baidu.com/hm.js\n")
	for len(b) < n {
		b = fmt.Appendf(b, "  let v%d = call(v%d, %d);\n", r.IntN(8), r.IntN(8), r.IntN(4))
	}
	return b[:n]
}

// xzIndexed is an xz stream (one, as xzOf makes) whose index says each of
// its blocks unpacks to size bytes; with size negative, cut off before
// its index.
func xzIndexed(t testing.TB, raw []byte, size int64) []byte {
	t.Helper()
	foot := slices.Clone(raw[len(raw)-12:])
	at := len(raw) - 12 - (int(binary.LittleEndian.Uint32(foot[4:]))+1)*4
	if string(foot[10:]) != "YZ" || at < 12 || raw[at] != 0 {
		t.Fatal("not one xz stream ending in its index and footer")
	}
	if size < 0 {
		return slices.Clone(raw[:at])
	}
	p := raw[at+1:]
	count, k := binary.Uvarint(p)
	p = p[k:]
	index := binary.AppendUvarint([]byte{0}, count)
	for range count {
		unpadded, j := binary.Uvarint(p)
		_, k := binary.Uvarint(p[j:])
		p = p[j+k:]
		index = binary.AppendUvarint(binary.AppendUvarint(index, unpadded), uint64(size))
	}
	index = append(index, make([]byte, (4-len(index)%4)%4)...)
	index = binary.LittleEndian.AppendUint32(index, crc32.ChecksumIEEE(index))
	binary.LittleEndian.PutUint32(foot[4:], uint32(len(index)/4-1))
	binary.LittleEndian.PutUint32(foot, crc32.ChecksumIEEE(foot[4:10]))
	return slices.Concat(raw[:at], index, foot)
}

// allocated is how much f allocates.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// xzWindow is an xz stream whose first block asks for LZMA2's dictionary
// of code instead (40: 4 GB, 28: 64 MB).
func xzWindow(t testing.TB, raw []byte, code byte) []byte {
	t.Helper()
	raw = slices.Clone(raw)
	h := raw[12 : 12+(int(raw[12])+1)*4]
	if h[1] != 0 || h[2] != 0x21 || h[3] != 1 {
		t.Fatalf("not a block of one LZMA2 filter without sizes: % x", h)
	}
	h[4] = code
	binary.LittleEndian.PutUint32(h[len(h)-4:], crc32.ChecksumIEEE(h[:len(h)-4]))
	return raw
}

// zstdWindow is a zstd frame of body, one raw block, that asks for a window
// of 1<<log bytes and does not say its size.
func zstdWindow(log int, body string) []byte {
	n := len(body)
	return append([]byte{0x28, 0xb5, 0x2f, 0xfd, 0, byte(log-10) << 3, byte(n<<3 | 1), byte(n >> 5), byte(n >> 13)}, body...)
}

// overlapping is a zip of one member, a.js, whose directory names it n
// times, as a zip bomb's points every record at the same data: each one
// unpacked is that data unpacked again.
func overlapping(t *testing.T, n int, body string) []byte {
	one := zipOf(t, zip.Deflate, "a.js", body)
	end := len(one) - 22
	size, at := binary.LittleEndian.Uint32(one[end+12:]), binary.LittleEndian.Uint32(one[end+16:])
	if string(one[end:end+4]) != "PK\x05\x06" || size == 0 {
		t.Fatal("no end record where a zip without a comment has it")
	}
	raw := append([]byte(nil), one[:at]...)
	for range n {
		raw = append(raw, one[at:at+size]...)
	}
	eocd := append([]byte(nil), one[end:]...)
	binary.LittleEndian.PutUint16(eocd[8:], uint16(n))
	binary.LittleEndian.PutUint16(eocd[10:], uint16(n))
	binary.LittleEndian.PutUint32(eocd[12:], uint32(n)*size)
	return append(raw, eocd...)
}

// A match's line and column are counted on from the last match's; one
// that starts before it (a longer string ending later) is on its line.
// The spans of a zip's stored members, which may overlap, are made one.
func TestLineAt(t *testing.T) {
	raw := []byte("ab\ncd ef\ngh")
	var at lineAt
	for _, c := range [][3]int{{0, 1, 1}, {3, 2, 1}, {6, 2, 4}, {4, 2, 2}, {10, 3, 2}} {
		if line, col := at.find(raw, c[0]); line != c[1] || col != c[2] {
			t.Errorf("at %d: %d:%d, want %d:%d", c[0], line, col, c[1], c[2])
		}
	}
	spans := union([]span{{5, 9}, {0, 3}, {2, 4}, {9, 12}})
	if !slices.Equal(spans, []span{{0, 4}, {5, 12}}) {
		t.Fatalf("union: %v", spans)
	}
	for off, want := range map[int]bool{0: true, 3: true, 4: false, 5: true, 11: true, 12: false} {
		if inSpans(spans, off) != want {
			t.Errorf("%d in %v: %v", off, spans, !want)
		}
	}
}
