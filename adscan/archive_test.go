package adscan

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"hash/crc32"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// zipOf is a zip of name and body pairs in method (93 zstd and 95 xz
// too).
func zipOf(t testing.TB, method uint16, pairs ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	zw.RegisterCompressor(93, zstd.ZipCompressor())
	zw.RegisterCompressor(95, func(w io.Writer) (io.WriteCloser, error) { return &xzLater{w: w}, nil })
	for i := 0; i+1 < len(pairs); i += 2 {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: pairs[i], Method: method})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(pairs[i+1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// rawZip is a zip of one member written as it is, with the header given.
func rawZip(t testing.TB, h zip.FileHeader, body string) []byte {
	t.Helper()
	h.CRC32, h.CompressedSize64, h.UncompressedSize64 = crc32.ChecksumIEEE([]byte(body)), uint64(len(body)), uint64(len(body))
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	w, err := zw.CreateRaw(&h)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(body))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func gzipOf(t testing.TB, name string, body []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	zw.Name = name
	_, _ = zw.Write(body)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// xzLater is xz for a zip member: archive/zip makes the compressor before
// it writes the member's header, and xz.NewWriter writes its own at once.
type xzLater struct {
	w  io.Writer
	xw *xz.Writer
}

func (x *xzLater) Write(p []byte) (int, error) {
	if x.xw == nil {
		xw, err := xz.NewWriter(x.w)
		if err != nil {
			return 0, err
		}
		x.xw = xw
	}
	return x.xw.Write(p)
}

func (x *xzLater) Close() error {
	if _, err := x.Write(nil); err != nil {
		return err
	}
	return x.xw.Close()
}

func xzOf(t testing.TB, body []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w, err := xz.NewWriter(&b)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(body)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// zstdOf is body as one zstd frame that says its size, or, streamed, as
// frames that do not.
func zstdOf(t testing.TB, body []byte, streamed bool) []byte {
	t.Helper()
	if !streamed {
		w, err := zstd.NewWriter(nil)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		return w.EncodeAll(body, nil)
	}
	var b bytes.Buffer
	w, err := zstd.NewWriter(&b)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(body)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func brotliOf(t testing.TB, body []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := brotli.NewWriter(&b)
	_, _ = w.Write(body)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func tarOf(t testing.TB, pairs ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for i := 0; i+1 < len(pairs); i += 2 {
		if err := tw.WriteHeader(&tar.Header{Name: pairs[i], Mode: 0o644, Size: int64(len(pairs[i+1])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(pairs[i+1]))
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// bz2Track is `track("https://hm.baidu.com/hm.js")` and a newline in
// bzip2 (made with Python's bz2: the standard library only unpacks it).
var bz2Track = []byte("\x42\x5a\x68\x39\x31\x41\x59\x26\x53\x59\xbe\xfd\x00\x8b\x00\x00\x10\xd9\x80\x00\x10\x10\x61\x80\x10\x3c\x7a\xde\x00\x20\x00\x31\x46\x8c\x81\xa3\x4c\x8d\x08\x8d\x34\x0d\x01\xa6\x24\x94\xb9\x3e\xbc\x4c\xc6\xad\xac\xea\x29\x50\x32\x2e\x20\x28\xb8\x33\x8b\x51\xfe\x2e\xe4\x8a\x70\xa1\x21\x7d\xfa\x01\x16")

// evidence is a finding as String has it, without the entry.
func evidence(found []Finding) []string {
	var out []string
	for _, f := range found {
		s := f.String()
		if i := strings.Index(s, " ["); i > 0 {
			s = s[:i]
		}
		out = append(out, s)
	}
	return out
}

// What is compressed in a package is scanned as the files it holds: a
// finding names the archive, "!", the member (a stream's file, a tar's
// files under it), and the line and column in the member. A stored
// member's bytes are reported once, as the member's.
func TestArchiveMembers(t *testing.T) {
	pad := strings.Repeat("// so that it compresses\n", 20)
	js := "x\n  https://hm.baidu.com/hm.js\n" + pad
	inner := zipOf(t, zip.Deflate, "a.js", "fetch('https://pos.baidu.com/x')\n"+pad)
	for _, c := range []struct {
		name string
		raw  []byte
		want []string
	}{
		{"pkg.zip", zipOf(t, zip.Deflate, "lib/a.js", js), []string{"pkg.zip!lib/a.js:2:11: hm.baidu.com"}},
		{"pkg.zip", zipOf(t, zip.Store, "lib/a.js", js), []string{"pkg.zip!lib/a.js:2:11: hm.baidu.com"}},
		{"main.js.gz", gzipOf(t, "", []byte(js)), []string{"main.js.gz!main.js:2:11: hm.baidu.com"}},
		{"x.gz", gzipOf(t, "dist/bundle.js", []byte(js)), []string{"x.gz!bundle.js:2:11: hm.baidu.com"}},
		{"assets.tgz", gzipOf(t, "", tarOf(t, "lib/a.js", js)), []string{"assets.tgz!assets.tar!lib/a.js:2:11: hm.baidu.com"}},
		{"track.js.bz2", bz2Track, []string{"track.js.bz2!track.js:1:16: hm.baidu.com"}},
		{"track.js.xz", xzOf(t, []byte(js)), []string{"track.js.xz!track.js:2:11: hm.baidu.com"}},
		{"assets.txz", xzOf(t, tarOf(t, "lib/a.js", js)), []string{"assets.txz!assets.tar!lib/a.js:2:11: hm.baidu.com"}},
		{"track.js.zst", zstdOf(t, []byte(js), false), []string{"track.js.zst!track.js:2:11: hm.baidu.com"}},
		{"track.js.zst", zstdOf(t, []byte(js+strings.Repeat(pad, 1000)), true), []string{"track.js.zst!track.js:2:11: hm.baidu.com"}},
		{"track.js.br", brotliOf(t, []byte(js)), []string{"track.js.br!track.js:2:11: hm.baidu.com"}},
		{"pkg.zip", zipOf(t, 93, "lib/a.js", js), []string{"pkg.zip!lib/a.js:2:11: hm.baidu.com"}},
		{"pkg.zip", zipOf(t, 95, "lib/a.js", js), []string{"pkg.zip!lib/a.js:2:11: hm.baidu.com"}},
		{"outer.zip", zipOf(t, zip.Deflate, "lib/inner.zip", string(inner)), []string{"outer.zip!lib/inner.zip!a.js:1:16: pos.baidu.com"}},
		{"sdk.zip", zipOf(t, zip.Deflate, "com/applovin/sdk/AppLovinSdk.class", ""), []string{"sdk.zip at byte 30: com.applovin", "sdk.zip at byte 47: AppLovinSdk"}},
		{"clean.zip", zipOf(t, zip.Deflate, "a.js", "let x = 1"), nil},
	} {
		if got := evidence(Default().File(c.name, c.raw)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
