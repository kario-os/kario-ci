package adscan

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/pkg"
)

// The scan looks no further than its limits, and a file past one cannot
// be scanned, which refuses it as a match does: archives nested deeper
// than MaxDepth; a member that unpacks to more than MaxRatio times its
// size; more than MaxUnpacked, or more than MaxMembers members, in the
// package; members of a zip unpacking more compressed data than the zip
// has (they share it); compression the scan cannot unpack.
func TestArchiveLimits(t *testing.T) {
	if MaxUnpacked != pkg.MaxSize {
		t.Errorf("MaxUnpacked %d, a package's limit %d", MaxUnpacked, pkg.MaxSize)
	}
	zeros := string(make([]byte, 2<<20))
	deep := zipOf(t, zip.Deflate, "b.zip", string(zipOf(t, zip.Deflate, "c.js", "let x = 1")))
	for _, c := range []struct {
		name string
		raw  []byte
		want string
	}{
		{"outer.zip", zipOf(t, zip.Deflate, "a.zip", string(deep)), "outer.zip!a.zip!b.zip: cannot be scanned: a zip nested deeper than 2 archives"},
		{"bomb.zip", zipOf(t, zip.Deflate, "zeros", zeros), "bomb.zip!zeros: cannot be scanned: it unpacks to more than 100 times its size"},
		{"zeros.gz", gzipOf(t, "", []byte(zeros)), "zeros.gz: cannot be scanned: it unpacks to more than 100 times its size"},
		{"data.xz", []byte("\xfd7zXZ\x00\x00\x04\xe6\xd6\xb4\x46"), "data.xz: cannot be scanned: xz compression, which the scan cannot unpack"},
		{"data.bin", []byte{0x28, 0xb5, 0x2f, 0xfd, 0x24, 0x05, 0x29, 0x00}, "data.bin: cannot be scanned: zstd compression, which the scan cannot unpack"},
		{"main.js.br", []byte{0x1b, 0x00, 0x00, 0xff, 0x8f}, "main.js.br: cannot be scanned: brotli compression, which the scan cannot unpack"},
		{"e.zip", rawZip(t, zip.FileHeader{Name: "a.js", Flags: 1}, "\x8a\x11secret"), "e.zip!a.js: cannot be scanned: encrypted"},
		{"l.zip", rawZip(t, zip.FileHeader{Name: "a.js", Method: 14}, "\x09\x14lzma"), "l.zip!a.js: cannot be scanned: zip method 14, which the scan cannot unpack"},
	} {
		found := Default().File(c.name, c.raw)
		if len(found) != 1 || found[0].Kind != KindUnscanned || found[0].String() != c.want {
			t.Errorf("%s: %q, want %q", c.name, evidence(found), c.want)
		}
	}
	for name, raw := range map[string][]byte{
		"small.zip": zipOf(t, zip.Deflate, "zeros", zeros[:ratioFloor]),
		"notes.br":  []byte("Breton notes: no compression here"),
	} {
		if found := Default().File(name, raw); len(found) != 0 {
			t.Errorf("%s: %q", name, evidence(found))
		}
	}

	u := Default().unpacker()
	u.left = 1 << 20
	text := strings.Repeat("let a = 1;\n", 60000)
	if found := u.file("a.zip", zipOf(t, zip.Deflate, "1.js", text, "2.js", text), 0); len(found) != 1 ||
		found[0].String() != "a.zip!2.js: cannot be scanned: the package's compressed data unpacks to more than 64 MB" || u.left != 0 {
		t.Errorf("over the package's total: %q, %d left", evidence(found), u.left)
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
