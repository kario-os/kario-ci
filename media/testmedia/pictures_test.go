package testmedia_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"flag"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/media/imgfmt"
	"github.com/kario-os/kario/media/imgfmt/imgfmttest"
	"github.com/kario-os/kario/media/testmedia"
)

var update = flag.Bool("update", false, "make pictures/ anew with the computer's ffmpeg (libx265, libaom-av1)")

// pictureRecipes are how -update makes the test photos: imgfmttest's
// Quadrants of w × h cut into cols × rows tiles, each coded alone,
// turned by irot anticlockwise quarter turns. damaged.heic is grid.heic
// cut in the middle of its mdat.
var pictureRecipes = []struct {
	name             string
	codec            imgfmt.Codec
	w, h, cols, rows int
	irot             int
}{
	{"grid.heic", imgfmt.HEVC, 190, 126, 3, 2, 1},
	{"photo.avif", imgfmt.AV1, 160, 120, 1, 1, 0},
}

// maxPicture bounds a test photo's file: they are in git and in the Shell.
const maxPicture = 16 << 10

func TestPictures(t *testing.T) {
	if *update {
		makePictures(t)
	}
	grid, err := os.ReadFile(filepath.Join("pictures", "grid.heic"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range testmedia.Pictures {
		t.Run(p.Name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("pictures", p.Name))
			if err != nil {
				t.Fatal(err)
			}
			if emb, err := testmedia.PictureFile(p.Name); err != nil || !*update && !bytes.Equal(emb, raw) {
				t.Errorf("the embedded %s is not pictures/%s (%v)", p.Name, p.Name, err)
			}
			if len(raw) > maxPicture {
				t.Errorf("%d bytes, more than %d", len(raw), maxPicture)
			}
			if want := map[string]string{".heic": "image/heic", ".avif": "image/avif"}[filepath.Ext(p.Name)]; p.Mime != want {
				t.Errorf("served as %q, want %q", p.Mime, want)
			}
			im, err := imgfmt.ParseHEIF(bytes.NewReader(raw), int64(len(raw)))
			if p.Damaged {
				if err == nil {
					t.Errorf("parsed as %+v, want it refused", im)
				}
				if !bytes.HasPrefix(grid, raw) || len(raw) >= len(grid) {
					t.Errorf("not grid.heic cut short (%d bytes of its %d)", len(raw), len(grid))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if w, h := im.Orient.Size(im.W, im.H); string(im.Codec) != p.Codec || w != p.W || h != p.H {
				t.Fatalf("%s %d x %d upright, want %s %d x %d", im.Codec, w, h, p.Codec, p.W, p.H)
			}
			img := decodePicture(t, raw)
			b := img.Bounds()
			if b.Dx() != p.W || b.Dy() != p.H {
				t.Errorf("decoded %d x %d, want %d x %d", b.Dx(), b.Dy(), p.W, p.H)
			}
			at := func(x, y int) testmedia.RGB {
				r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
				return testmedia.RGB{uint8(r >> 8), uint8(g >> 8), uint8(bl >> 8)}
			}
			if err := p.Shows(b.Dx(), b.Dy(), 0, at); err != nil {
				t.Error(err)
			}
			// Turned a quarter clockwise, its corners go round by one.
			turned := func(x, y int) testmedia.RGB { return at(y, b.Dy()-1-x) }
			if err := p.Shows(b.Dy(), b.Dx(), 1, turned); err != nil {
				t.Errorf("turned: %v", err)
			}
			if p.Shows(b.Dx(), b.Dy(), 0, func(int, int) testmedia.RGB { return testmedia.White }) == nil {
				t.Error("a white picture shows it")
			}
		})
	}
}

// decodePicture is the test photo raw decoded whole by the computer's
// ffmpeg as phone-mediad decodes it (decoder.PictureArgs); the test skips
// where that ffmpeg lacks the decoder.
func decodePicture(t *testing.T, raw []byte) image.Image {
	t.Helper()
	path := filepath.Join(t.TempDir(), "photo")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	im, stream, err := decoder.PictureInput(f)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	dec := map[imgfmt.Codec]string{imgfmt.HEVC: "hevc", imgfmt.AV1: "libdav1d"}[im.Codec]
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg here to decode the test photos")
	}
	list, err := exec.Command(ff, "-hide_banner", "-decoders").Output()
	if err != nil {
		t.Skipf("ffmpeg -decoders: %v", err)
	}
	if !hasCoder(string(list), dec) {
		t.Skipf("this ffmpeg has no %s decoder", dec)
	}
	cmd := exec.Command(ff, decoder.PictureArgs(im, 0, 0, false)...)
	cmd.ExtraFiles = []*os.File{stream}
	var msg strings.Builder
	cmd.Stderr = &msg
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("ffmpeg %s: %v: %s", strings.Join(cmd.Args[1:], " "), err, msg.String())
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// hasCoder: ffmpeg's -decoders or -encoders list names name.
func hasCoder(list, name string) bool {
	for l := range strings.Lines(list) {
		if f := strings.Fields(l); len(f) >= 2 && len(f[0]) == 6 && f[1] == name {
			return true
		}
	}
	return false
}

// makePictures writes pictures/ from pictureRecipes with the computer's
// ffmpeg and logs each file's size and SHA-256.
func makePictures(t *testing.T) {
	var grid []byte
	for _, r := range pictureRecipes {
		raw := imgfmttest.File(t, r.codec, imgfmttest.Quadrants(r.w, r.h), r.cols, r.rows, r.irot, -1)
		if r.name == "grid.heic" {
			grid = raw
		}
		writePicture(t, r.name, raw)
	}
	writePicture(t, "damaged.heic", grid[:mdatMiddle(t, grid)])
}

// mdatMiddle is the offset of the middle of raw's mdat box's data.
func mdatMiddle(t *testing.T, raw []byte) int {
	for off := 0; off+8 <= len(raw); {
		n := int(binary.BigEndian.Uint32(raw[off:]))
		if string(raw[off+4:off+8]) == "mdat" {
			return off + 8 + (n-8)/2
		}
		if n < 8 {
			break
		}
		off += n
	}
	t.Fatal("no mdat box")
	return 0
}

func writePicture(t *testing.T, name string, raw []byte) {
	if err := os.WriteFile(filepath.Join("pictures", name), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("pictures/%s: %d bytes, sha256 %x", name, len(raw), sha256.Sum256(raw))
}
