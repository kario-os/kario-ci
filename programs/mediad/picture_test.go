package mediad

import (
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/media/decoder/decodertest"
	"github.com/kario-os/kario/media/imgfmt"
	"github.com/kario-os/kario/media/imgfmt/imgfmttest"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// TestPictureDecodeInTheSandbox: picture.decode decodes a HEIC (a grid,
// turned by irot) and an AVIF in the decoders' sandbox, upright: a PNG at
// least the size asked for the album, and the whole picture as a JPEG for
// the share sheet. Before, mediad had no such method.
func TestPictureDecodeInTheSandbox(t *testing.T) {
	for _, codec := range []imgfmt.Codec{imgfmt.HEVC, imgfmt.AV1} {
		t.Run(string(codec), func(t *testing.T) {
			raw := imgfmttest.File(t, codec, imgfmttest.Quadrants(128, 64), 2, 1, 1, -1)
			useDecoders(t, decoder.Config{Launcher: decodertest.Launcher(t)})
			path := filepath.Join(t.TempDir(), "photo")
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			decode := func(args svc.PictureArgs, read func(*os.File) (image.Image, error)) (svc.PictureInfo, image.Image) {
				t.Helper()
				f, err := os.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				params, _ := json.Marshal(args)
				res, err := (&server{}).serve(svc.MediaPictureDecode, params, []*os.File{f})
				out, ok := res.(wire.Files)
				if err != nil || !ok || len(out.Files) != 1 {
					t.Fatalf("%+v: %#v %v", args, res, err)
				}
				defer out.Files[0].Close()
				img, err := read(out.Files[0])
				if err != nil {
					t.Fatalf("%+v: %v", args, err)
				}
				return out.Result.(svc.PictureInfo), img
			}
			info, img := decode(svc.PictureArgs{W: 32, H: 64}, func(f *os.File) (image.Image, error) { return png.Decode(f) })
			if b := img.Bounds(); info.W != 64 || info.H != 128 || b.Dx() != info.DecodedW || b.Dy() != info.DecodedH || b.Dx() != 32 || b.Dy() != 64 {
				t.Errorf("%+v, decoded %v", info, b)
			}
			if r, g, _, _ := img.At(4, 4).RGBA(); g>>8 < 150 || r>>8 > 80 {
				t.Errorf("top left %v, want the green of the stored top right", img.At(4, 4))
			}
			_, img = decode(svc.PictureArgs{JPEG: true}, func(f *os.File) (image.Image, error) { return jpeg.Decode(f) })
			if b := img.Bounds(); b.Dx() != 64 || b.Dy() != 128 {
				t.Errorf("JPEG %v, want the whole 64 × 128", b)
			}
		})
	}
}

// TestPictureDecodeRefusesWhatIsNoHEIF: a file that is no HEIF reaches no
// decoder.
func TestPictureDecodeRefusesWhatIsNoHEIF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photo")
	_ = os.WriteFile(path, []byte("\xff\xd8\xff\xe0 a JPEG"), 0o600)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	useDecoders(t, decoder.Config{Launcher: "/nonexistent"})
	if _, err := (&server{}).serve(svc.MediaPictureDecode, nil, []*os.File{f}); err == nil {
		t.Error("decoded")
	}
	if _, err := (&server{}).serve(svc.MediaPictureDecode, nil, nil); err == nil {
		t.Error("decoded nothing")
	}
}
