package shell

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/image/bmp"

	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/media/imgfmt"
	"github.com/kario-os/kario/media/imgfmt/imgfmttest"
)

// decodeLikeMediad is phone-mediad's picture.decode without the service
// and its sandbox: the same stream and ffmpeg arguments (media/decoder).
func decodeLikeMediad(f *os.File, w, h int) (image.Image, error) {
	im, stream, err := decoder.PictureInput(f)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	cmd := exec.Command("ffmpeg", decoder.PictureArgs(im, w, h, false)...)
	cmd.ExtraFiles = []*os.File{stream}
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return readDecoded(bytes.NewReader(out))
}

// quadCorners checks the four colours of an upright imgfmttest.Quadrants
// turned as want says (its top left, top right, bottom right, bottom left).
func quadCorners(t *testing.T, img image.Image, want [4][3]int) {
	t.Helper()
	b := img.Bounds()
	dx, dy := b.Dx()/8, b.Dy()/8
	for i, p := range []image.Point{{dx, dy}, {b.Dx() - dx, dy}, {b.Dx() - dx, b.Dy() - dy}, {dx, b.Dy() - dy}} {
		r, g, bl, _ := img.At(b.Min.X+p.X, b.Min.Y+p.Y).RGBA()
		got := [3]int{int(r >> 8), int(g >> 8), int(bl >> 8)}
		if d := abs(got[0]-want[i][0]) + abs(got[1]-want[i][1]) + abs(got[2]-want[i][2]); d > 60 {
			t.Errorf("corner %d of %v is %v, want %v", i, b, got, want[i])
		}
	}
}

var (
	quadRed   = [3]int{230, 20, 20}
	quadGreen = [3]int{20, 200, 20}
	quadBlue  = [3]int{20, 20, 230}
	quadWhite = [3]int{255, 255, 255}
)

// TestAlbumTakesHEICAndAVIF: a HEIC (an iPhone's: a grid of tiles, turned
// by irot) and an AVIF are taken by the album at their upright size, their
// thumbnail made and their picture decoded upright by phone-mediad's
// decoder. Before, the album refused both ("not a PNG or JPEG").
func TestAlbumTakesHEICAndAVIF(t *testing.T) {
	for _, tc := range []struct {
		codec     imgfmt.Codec
		ext, mime string
	}{{imgfmt.HEVC, "heic", "image/heic"}, {imgfmt.AV1, "avif", "image/avif"}} {
		t.Run(tc.ext, func(t *testing.T) {
			raw := imgfmttest.File(t, tc.codec, imgfmttest.Quadrants(128, 64), 2, 1, 1, -1)
			m := openMedia(t.TempDir(), "", t.Logf)
			m.fails.remote = decodeLikeMediad
			it, err := m.add(raw, "from another phone", time.Now())
			if err != nil {
				t.Fatalf("the album refused it: %v", err)
			}
			if it.Ext != tc.ext || it.W != 64 || it.H != 128 || it.ui().Mime != tc.mime {
				t.Errorf("stored as %s %d × %d %s, want %s 64 × 128 %s", it.Ext, it.W, it.H, it.ui().Mime, tc.ext, tc.mime)
			}
			addedThumbsMade(t, m)
			if _, err := readThumb(m.thumb(it.ID)); err != nil {
				t.Errorf("no thumbnail: %v", err)
			}
			img, err := m.fails.decode(m.path(it), 32, 64)
			if err != nil {
				t.Fatal(err)
			}
			if b := img.Bounds(); b.Dx() < 32 || b.Dy() < 64 || b.Dx()*2 != b.Dy() {
				t.Errorf("decoded %v for 32 × 64", b)
			}
			quadCorners(t, img, [4][3]int{quadGreen, quadBlue, quadWhite, quadRed})
		})
	}
}

// TestReceivedMMSHEICReachesTheAlbum: a multimedia message's HEIC picture
// goes into the album as it is. Before, its import failed (no Go decoder
// read its header).
func TestReceivedMMSHEICReachesTheAlbum(t *testing.T) {
	heic := imgfmttest.File(t, imgfmt.HEVC, imgfmttest.Quadrants(64, 64), 1, 1, 0, -1)
	got, err := libraryPicture(heic)
	if err != nil || !bytes.Equal(got, heic) {
		t.Fatalf("imported %d bytes of %d: %v", len(got), len(heic), err)
	}
	m := openMedia(t.TempDir(), "", t.Logf)
	m.fails.remote = decodeLikeMediad
	if it, err := m.add(got, "mms", time.Now()); err != nil {
		t.Errorf("the album refused it: %v", err)
	} else if it.Ext != "heic" {
		t.Errorf("stored as %s", it.Ext)
	}
	addedThumbsMade(t, m)
}

// TestHEICWithoutMediadIsAskedAgain: without phone-mediad (not started
// yet) a HEIC is taken but not decoded, and not taken for damaged: it is
// asked again after remoteRetry.
func TestHEICWithoutMediadIsAskedAgain(t *testing.T) {
	raw := imgfmttest.File(t, imgfmt.HEVC, imgfmttest.Quadrants(64, 64), 1, 1, 0, -1)
	m := openMedia(t.TempDir(), "", t.Logf)
	it, err := m.add(raw, "heic", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	addedThumbsMade(t, m)
	if _, err := m.fails.decode(m.path(it), 0, 0); err == nil || len(m.fails.files) != 0 || len(m.fails.retry) != 1 {
		t.Fatalf("no decoder: %v, %d damaged, %d to retry", err, len(m.fails.files), len(m.fails.retry))
	}
	m.fails.retry[m.path(it)] = time.Now()
	m.fails.remote = decodeLikeMediad
	if _, err := m.fails.decode(m.path(it), 0, 0); err != nil || len(m.fails.retry) != 0 {
		t.Errorf("with the decoder: %v, %d to retry", err, len(m.fails.retry))
	}
}

// TestAlbumTurnsJPEGsByTheirEXIF: a JPEG stored sideways with EXIF
// orientation 6 (most phones' portrait photo) is taken at its upright size
// and decoded upright, whole and reduced. Before, it showed on its side.
func TestAlbumTurnsJPEGsByTheirEXIF(t *testing.T) {
	stored := imgfmt.Orient{Turn: 3}.Apply(imgfmttest.Quadrants(64, 128))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, stored, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	m := openMedia(t.TempDir(), "", t.Logf)
	it, err := m.add(imgfmttest.WithOrientation(buf.Bytes(), 6), "portrait", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if it.W != 64 || it.H != 128 {
		t.Errorf("stored %d × %d, want 64 × 128", it.W, it.H)
	}
	addedThumbsMade(t, m)
	for _, side := range [][2]int{{0, 0}, {16, 32}} {
		img, err := m.fails.decode(m.path(it), side[0], side[1])
		if err != nil {
			t.Fatal(err)
		}
		if b := img.Bounds(); b.Dx()*2 != b.Dy() {
			t.Errorf("decoded %v for %v: not upright", b, side)
		}
		quadCorners(t, img, [4][3]int{quadRed, quadGreen, quadBlue, quadWhite})
	}
}

// TestAlbumTakesGIFWebPAndBMP: GIF (its first frame), WebP (still and
// animated) and BMP are taken and decoded. Before, the album refused them.
func TestAlbumTakesGIFWebPAndBMP(t *testing.T) {
	up := imgfmttest.Quadrants(40, 30)
	pics := map[string][]byte{}
	four := color.Palette{color.Black}
	for _, c := range [][3]int{quadRed, quadGreen, quadBlue, quadWhite} {
		four = append(four, color.RGBA{uint8(c[0]), uint8(c[1]), uint8(c[2]), 255})
	}
	pal := image.NewPaletted(up.Rect, four)
	draw.Draw(pal, pal.Rect, up, image.Point{}, draw.Src)
	var g, b bytes.Buffer
	if err := gif.EncodeAll(&g, &gif.GIF{Image: []*image.Paletted{pal, image.NewPaletted(up.Rect, four)}, Delay: []int{10, 10}}); err != nil {
		t.Fatal(err)
	}
	if err := bmp.Encode(&b, up); err != nil {
		t.Fatal(err)
	}
	pics["gif"], pics["bmp"] = g.Bytes(), b.Bytes()
	if ff, err := exec.LookPath("ffmpeg"); err == nil {
		dir := t.TempDir()
		in := filepath.Join(dir, "in.png")
		var p bytes.Buffer
		_ = png.Encode(&p, up)
		_ = os.WriteFile(in, p.Bytes(), 0o600)
		for name, args := range map[string][]string{"webp": {"-c:v", "libwebp", "-lossless", "1"},
			"animated webp": {"-filter_complex", "[0]split[a][b];[b]negate[n];[a][n]concat=n=2", "-c:v", "libwebp_anim", "-lossless", "1", "-loop", "0"}} {
			out := filepath.Join(dir, name+".webp")
			if err := exec.Command(ff, append(append([]string{"-nostdin", "-v", "error", "-i", in}, args...), "-y", out)...).Run(); err == nil {
				pics[name], _ = os.ReadFile(out)
			} else {
				t.Logf("no %s from this ffmpeg: %v", name, err)
			}
		}
	}
	m := openMedia(t.TempDir(), "", t.Logf)
	defer addedThumbsMade(t, m)
	for name, raw := range pics {
		it, err := m.add(raw, name, time.Now())
		if err != nil {
			t.Errorf("%s refused: %v", name, err)
			continue
		}
		if it.W != 40 || it.H != 30 || it.ui().Mime == "" {
			t.Errorf("%s stored %d × %d (%s)", name, it.W, it.H, it.ui().Mime)
		}
		img, err := m.fails.decode(m.path(it), 0, 0)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		t.Run(name, func(t *testing.T) { quadCorners(t, img, [4][3]int{quadRed, quadGreen, quadBlue, quadWhite}) })
	}
}
