package decoder

import (
	"bytes"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/kario-os/kario/media/imgfmt"
	"github.com/kario-os/kario/media/imgfmt/imgfmttest"
)

func TestPictureArgs(t *testing.T) {
	im := &imgfmt.Image{Codec: imgfmt.HEVC, W: 4032, H: 3024, Orient: imgfmt.Orient{Turn: 3}, Cols: 8, Rows: 6, TileW: 512, TileH: 512}
	if w, h := PictureSize(im, 240, 240); w != 240 || h != 320 {
		t.Errorf("thumbnail %d × %d", w, h)
	}
	if w, h := PictureSize(im, 0, 0); w != 3024 || h != 4032 {
		t.Errorf("whole %d × %d", w, h)
	}
	if w, h := PictureSize(&imgfmt.Image{W: 16384, H: 4096}, 0, 0); w != MaxPictureSide || h != 2048 {
		t.Errorf("a panorama %d × %d", w, h)
	}
	args := strings.Join(PictureArgs(im, 240, 240, false), " ")
	for _, want := range []string{"-f hevc -fd 3 -i fd:", "-vf tile=8x6,crop=4032:3024:0:0,transpose=cclock,scale=240:320", "-vcodec png pipe:1"} {
		if !strings.Contains(args, want) {
			t.Errorf("%q has no %q", args, want)
		}
	}
	im = &imgfmt.Image{Codec: imgfmt.AV1, W: 64, H: 48, Orient: imgfmt.Orient{Flip: true, Turn: 2}, Cols: 1, Rows: 1, TileW: 64, TileH: 48}
	args = strings.Join(PictureArgs(im, 0, 0, true), " ")
	for _, want := range []string{"-f obu -c:v libdav1d", "-vf hflip,hflip,vflip,scale=64:48", "-vcodec mjpeg pipe:1"} {
		if !strings.Contains(args, want) {
			t.Errorf("%q has no %q", args, want)
		}
	}
}

// BenchmarkPicture12MP: an iPhone's 12-megapixel HEIC (4032 × 3024, 48
// tiles of 512 × 512, turned by irot) and the same AVIF, decoded as the
// album does: its thumbnail, a screen's picture and the share sheet's
// JPEG. Each reports the decoder's peak memory (maxrss-MB).
func BenchmarkPicture12MP(b *testing.B) {
	for _, codec := range []imgfmt.Codec{imgfmt.HEVC, imgfmt.AV1} {
		raw := benchFile(b, codec)
		path := filepath.Join(b.TempDir(), "photo")
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			b.Fatal(err)
		}
		for _, use := range []struct {
			name string
			w, h int
			jpeg bool
		}{{"thumbnail", 240, 240, false}, {"screen", 720, 960, false}, {"share-jpeg", 0, 0, true}} {
			b.Run(string(codec)+"/"+use.name, func(b *testing.B) {
				var rss int64
				for b.Loop() {
					f, err := os.Open(path)
					if err != nil {
						b.Fatal(err)
					}
					im, stream, err := PictureInput(f)
					f.Close()
					if err != nil {
						b.Fatal(err)
					}
					cmd := exec.Command("ffmpeg", PictureArgs(im, use.w, use.h, use.jpeg)...)
					cmd.ExtraFiles = []*os.File{stream}
					out, err := cmd.Output()
					stream.Close()
					if err != nil || len(out) == 0 {
						b.Fatalf("ffmpeg: %v", err)
					}
					if u, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
						rss = max(rss, u.Maxrss)
					}
				}
				b.ReportMetric(float64(rss)/1024, "maxrss-MB")
			})
		}
	}
}

func benchFile(b *testing.B, codec imgfmt.Codec) []byte {
	b.Helper()
	whole := imgfmttest.Quadrants(8*512, 6*512)
	s := imgfmttest.Spec{Codec: codec, Cols: 8, Rows: 6, TileW: 512, TileH: 512, W: 4032, H: 3024, Irot: 1, Imir: -1}
	for r := range s.Rows {
		for c := range s.Cols {
			s.Tiles = append(s.Tiles, imgfmttest.Encode(b, codec, whole.SubImage(image.Rect(c*512, r*512, (c+1)*512, (r+1)*512))))
		}
	}
	raw := imgfmttest.Build(s)
	im, err := imgfmt.ParseHEIF(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || im.Cols != 8 || im.Rows != 6 || im.W != 4032 {
		b.Fatalf("sample: %v %+v", err, im)
	}
	b.Logf("%s: %d bytes", codec, len(raw))
	return raw
}
