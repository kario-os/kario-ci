package imgfmt_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/image/webp"

	"github.com/kario-os/kario/media/imgfmt"
	"github.com/kario-os/kario/media/imgfmt/imgfmttest"
)

func TestSniff(t *testing.T) {
	riff := append(append([]byte("RIFF"), 0, 0, 0, 0), "WEBPVP8 "...)
	bmp := append([]byte("BM"), make([]byte, 16)...)
	binary.LittleEndian.PutUint32(bmp[14:], 40)
	ftyp := func(major string, compat ...string) []byte {
		b := append([]byte{0, 0, 0, byte(16 + 4*len(compat))}, "ftyp"+major+"\x00\x00\x00\x00"...)
		for _, c := range compat {
			b = append(b, c...)
		}
		return b
	}
	for _, tc := range []struct {
		head []byte
		want imgfmt.Format
	}{
		{[]byte("\xff\xd8\xff\xe0\x00\x10JFIF"), imgfmt.JPEG},
		{[]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR"), imgfmt.PNG},
		{[]byte("GIF89a\x01\x00\x01\x00"), imgfmt.GIF},
		{riff, imgfmt.WebP},
		{bmp, imgfmt.BMP},
		{ftyp("heic", "mif1", "heic"), imgfmt.HEIF},
		{ftyp("mif1", "miaf", "MiHB", "heic"), imgfmt.HEIF},
		{ftyp("avif", "mif1", "miaf"), imgfmt.HEIF},
		{ftyp("isom", "iso2", "mp41"), ""},
		{[]byte("BM\x00\x00"), ""},
		{nil, ""},
	} {
		if got := imgfmt.Sniff(tc.head); got != tc.want {
			t.Errorf("Sniff(%q) = %q, want %q", tc.head, got, tc.want)
		}
	}
}

// TestEXIFTurnsUpright: each of EXIF's eight orientations, applied to the
// picture a camera would have stored for it, gives the upright picture
// back; imir and irot compose to the same eight.
func TestEXIFTurnsUpright(t *testing.T) {
	up := imgfmttest.Quadrants(6, 4)
	// stored[n] is what a camera stores for orientation n, the inverse of
	// what n says to do.
	inverse := map[int]imgfmt.Orient{1: {}, 2: {Flip: true}, 3: {Turn: 2}, 4: {Flip: true, Turn: 2},
		5: {Flip: true, Turn: 3}, 6: {Turn: 3}, 7: {Flip: true, Turn: 1}, 8: {Turn: 1}}
	for n := 1; n <= 8; n++ {
		stored := inverse[n].Apply(up)
		got := imgfmt.EXIF(n).Apply(stored)
		if !bytes.Equal(got.Pix, up.Pix) || got.Rect != up.Rect {
			t.Errorf("orientation %d: not upright", n)
		}
		if w, h := imgfmt.EXIF(n).Size(stored.Rect.Dx(), stored.Rect.Dy()); w != 6 || h != 4 {
			t.Errorf("orientation %d: Size %d × %d", n, w, h)
		}
	}
}

type byteOrder interface {
	binary.ByteOrder
	binary.AppendByteOrder
}

// exifJPEG is a JPEG with an EXIF orientation (bo's byte order).
func exifJPEG(t testing.TB, orientation int, bo byteOrder) []byte {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	tiff := []byte("II*\x00")
	if bo == binary.BigEndian {
		tiff = []byte("MM\x00*")
	}
	tiff = bo.AppendUint32(tiff, 8)
	tiff = bo.AppendUint16(tiff, 2)
	tiff = append(bo.AppendUint32(bo.AppendUint16(bo.AppendUint16(tiff, 0x010f), 2), 4), "Kar\x00"...)
	tiff = append(bo.AppendUint32(bo.AppendUint16(bo.AppendUint16(tiff, 0x0112), 3), 1), 0, 0, 0, 0)
	bo.PutUint16(tiff[len(tiff)-4:], uint16(orientation))
	tiff = append(tiff, 0, 0, 0, 0)
	seg := append([]byte("Exif\x00\x00"), tiff...)
	app1 := append([]byte{0xff, 0xe1, byte((len(seg) + 2) >> 8), byte(len(seg) + 2)}, seg...)
	raw := buf.Bytes()
	return append(append(append([]byte(nil), raw[:2]...), app1...), raw[2:]...)
}

func TestJPEGOrientation(t *testing.T) {
	for _, bo := range []byteOrder{binary.LittleEndian, binary.BigEndian} {
		for _, n := range []int{1, 3, 6, 8} {
			if got := imgfmt.JPEGOrientation(exifJPEG(t, n, bo)); got != n {
				t.Errorf("%v %d: %d", bo, n, got)
			}
		}
	}
	var plain bytes.Buffer
	_ = jpeg.Encode(&plain, image.NewGray(image.Rect(0, 0, 8, 8)), nil)
	if got := imgfmt.JPEGOrientation(plain.Bytes()); got != 1 {
		t.Errorf("no EXIF: %d", got)
	}
	raw := exifJPEG(t, 6, binary.BigEndian)
	for i := range len(raw) {
		imgfmt.JPEGOrientation(raw[:i])
	}
}

// fakeTile is an HEVC tile's Annex B of fake units: VPS, SPS, PPS, SEI and
// an IDR slice, the slice's payload marked with n.
func fakeTile(n byte) []byte {
	var b []byte
	for _, u := range [][]byte{{32 << 1, 1, 0xa1}, {33 << 1, 1, 0xa2}, {34 << 1, 1, 0xa3}, {39 << 1, 1, 0x05}, {19 << 1, 1, n, 0x80}} {
		b = append(append(b, 0, 0, 0, 1), u...)
	}
	return b
}

func TestParseHEIFGrid(t *testing.T) {
	spec := imgfmttest.Spec{Codec: imgfmt.HEVC, Cols: 3, Rows: 2, TileW: 512, TileH: 512, W: 1500, H: 1000, Irot: 1, Imir: -1}
	for i := range 6 {
		spec.Tiles = append(spec.Tiles, fakeTile(byte(i)))
	}
	raw := imgfmttest.Build(spec)
	im, err := imgfmt.ParseHEIF(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if im.Codec != imgfmt.HEVC || im.W != 1500 || im.H != 1000 || im.Cols != 3 || im.Rows != 2 || im.TileW != 512 || im.TileH != 512 {
		t.Fatalf("parsed %+v", *im)
	}
	if im.Orient != (imgfmt.Orient{Turn: 3}) {
		t.Errorf("irot 1 (a quarter turn anticlockwise): %+v", im.Orient)
	}
	if w, h := im.Orient.Size(im.W, im.H); w != 1000 || h != 1500 {
		t.Errorf("upright %d × %d", w, h)
	}
	var stream bytes.Buffer
	if err := im.WriteStream(&stream, bytes.NewReader(raw), int64(len(raw))); err != nil {
		t.Fatal(err)
	}
	var want []byte
	for i := range 6 {
		for _, u := range [][]byte{{32 << 1, 1, 0xa1}, {33 << 1, 1, 0xa2}, {34 << 1, 1, 0xa3}, {19 << 1, 1, byte(i), 0x80}} {
			want = append(append(want, 0, 0, 0, 1), u...)
		}
	}
	if !bytes.Equal(stream.Bytes(), want) {
		t.Errorf("stream\n%x\nwant\n%x", stream.Bytes(), want)
	}
	for i := range len(raw) {
		if _, err := imgfmt.ParseHEIF(bytes.NewReader(raw[:i]), int64(i)); err == nil {
			t.Fatalf("%d of %d bytes parsed", i, len(raw))
		}
	}
}

func TestParseHEIFMirrorAndLimits(t *testing.T) {
	spec := imgfmttest.Spec{Codec: imgfmt.AV1, Tiles: [][]byte{{0x0a, 0x01, 0x00, 0x32, 0x02, 0xaa, 0xbb}}, Cols: 1, Rows: 1, TileW: 64, TileH: 48, W: 64, H: 48, Irot: 0, Imir: 1}
	raw := imgfmttest.Build(spec)
	im, err := imgfmt.ParseHEIF(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if im.Codec != imgfmt.AV1 || im.Orient != (imgfmt.Orient{Flip: true, Turn: 2}) {
		t.Errorf("top to bottom mirror: %+v", *im)
	}
	var stream bytes.Buffer
	if err := im.WriteStream(&stream, bytes.NewReader(raw), int64(len(raw))); err != nil {
		t.Fatal(err)
	}
	if want := []byte{0x12, 0x00, 0x0a, 0x01, 0x00, 0x32, 0x02, 0xaa, 0xbb}; !bytes.HasPrefix(stream.Bytes(), want[:4]) || !bytes.HasSuffix(stream.Bytes(), want[4:]) {
		t.Errorf("AV1 stream %x", stream.Bytes())
	}
	spec.W, spec.H, spec.TileW, spec.TileH = 20000, 48, 20000, 48
	raw = imgfmttest.Build(spec)
	if _, err := imgfmt.ParseHEIF(bytes.NewReader(raw), int64(len(raw))); !errors.Is(err, imgfmt.ErrHEIF) {
		t.Errorf("a side of 20000: %v", err)
	}
}

// TestHEICDecodes: a HEIC the computer's ffmpeg coded, as a grid of
// tiles, decodes from WriteStream's stream alone, its tiles laid out as
// the grid says (ffmpeg's tile filter, as phone-mediad runs it).
func TestHEICDecodes(t *testing.T) {
	up := imgfmttest.Quadrants(128, 128)
	raw := imgfmttest.File(t, imgfmt.HEVC, up, 2, 2, 0, -1)
	im, err := imgfmt.ParseHEIF(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	in := filepath.Join(dir, "in.hevc")
	var stream bytes.Buffer
	if err := im.WriteStream(&stream, bytes.NewReader(raw), int64(len(raw))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(in, stream.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-f", "hevc", "-i", in, "-frames:v", "1", "-vf", "tile=2x2,crop=128:128:0:0",
		"-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1").Output()
	if err != nil {
		t.Fatalf("ffmpeg: %v", err)
	}
	if len(out) != 128*128*3 {
		t.Fatalf("%d bytes decoded", len(out))
	}
	for _, p := range []struct{ x, y, r, g, b int }{{20, 20, 230, 20, 20}, {108, 20, 20, 200, 20}, {108, 108, 20, 20, 230}, {20, 108, 255, 255, 255}} {
		i := 3 * (p.y*128 + p.x)
		if d := abs(int(out[i])-p.r) + abs(int(out[i+1])-p.g) + abs(int(out[i+2])-p.b); d > 40 {
			t.Errorf("(%d, %d) is %v, want about %d %d %d", p.x, p.y, out[i:i+3], p.r, p.g, p.b)
		}
	}
}

func abs(v int) int { return max(v, -v) }

// TestAnimatedWebPFirstFrame: the first frame of an animated WebP the
// computer's ffmpeg wrote (libwebp_anim) decodes as a still.
func TestAnimatedWebPFirstFrame(t *testing.T) {
	ff := imgfmttest.FFmpeg(t, "libwebp_anim")
	out := filepath.Join(t.TempDir(), "a.webp")
	cmd := exec.Command(ff, "-nostdin", "-v", "error", "-f", "lavfi", "-i", "color=c=red:s=32x24:d=0.2,format=rgba", "-f", "lavfi", "-i", "color=c=blue:s=32x24:d=0.2",
		"-filter_complex", "[0][1]concat=n=2:v=1", "-r", "10", "-c:v", "libwebp_anim", "-lossless", "1", "-loop", "0", "-y", out)
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, msg)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	w, h, animated, err := imgfmt.WebPHeader(raw)
	if err != nil || w != 32 || h != 24 || !animated {
		t.Fatalf("header %d × %d animated %v: %v", w, h, animated, err)
	}
	if _, err := webp.Decode(bytes.NewReader(raw)); err == nil {
		t.Log("x/image/webp read the animated file itself")
	}
	still, x, y, err := imgfmt.WebPFirstFrame(raw)
	if err != nil {
		t.Fatal(err)
	}
	img, err := webp.Decode(bytes.NewReader(still))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := img.At(img.Bounds().Min.X+2, img.Bounds().Min.Y+2).RGBA()
	if x != 0 || y != 0 || r>>8 < 200 || g>>8 > 60 || b>>8 > 60 {
		t.Errorf("first frame at (%d, %d), colour %d %d %d: not the red one", x, y, r>>8, g>>8, b>>8)
	}
	for i := range len(raw) {
		imgfmt.WebPFirstFrame(raw[:i])
		imgfmt.WebPHeader(raw[:i])
	}
}

func FuzzParseHEIF(f *testing.F) {
	spec := imgfmttest.Spec{Codec: imgfmt.HEVC, Cols: 2, Rows: 1, TileW: 64, TileH: 64, W: 100, H: 64, Irot: 3, Imir: 0}
	spec.Tiles = [][]byte{fakeTile(1), fakeTile(2)}
	f.Add(imgfmttest.Build(spec))
	f.Add(imgfmttest.Build(imgfmttest.Spec{Codec: imgfmt.AV1, Tiles: [][]byte{{0x0a, 0x01, 0x00, 0x32, 0x01, 0xaa}}, Cols: 1, Rows: 1, TileW: 8, TileH: 8, W: 8, H: 8, Imir: -1}))
	f.Fuzz(func(t *testing.T, raw []byte) {
		im, err := imgfmt.ParseHEIF(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			return
		}
		if im.W <= 0 || im.H <= 0 || im.W > imgfmt.MaxSide || im.H > imgfmt.MaxSide || im.Cols*im.Rows < 1 {
			t.Fatalf("parsed %+v", *im)
		}
		var b bytes.Buffer
		_ = im.WriteStream(&b, bytes.NewReader(raw), int64(len(raw)))
	})
}

func FuzzHeaders(f *testing.F) {
	f.Add(exifJPEG(f, 6, binary.BigEndian))
	f.Add([]byte("RIFF\x24\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x02\x00\x00\x00\x0f\x00\x00\x0f\x00\x00ANMF\x10\x00\x00\x00"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		_ = imgfmt.Sniff(raw)
		if n := imgfmt.JPEGOrientation(raw); n < 0 || n > 8 {
			t.Fatalf("orientation %d", n)
		}
		if w, h, _, err := imgfmt.WebPHeader(raw); err == nil && (w <= 0 || h <= 0) {
			t.Fatalf("WebP %d × %d", w, h)
		}
		if still, _, _, err := imgfmt.WebPFirstFrame(raw); err == nil && len(still) > len(raw)+64 {
			t.Fatalf("a first frame of %d bytes from %d", len(still), len(raw))
		}
	})
}
