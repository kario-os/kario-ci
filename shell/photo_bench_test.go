package shell

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math/rand"
	"testing"
)

// BenchmarkPhotoDecode is what a photo not in the cache costs the Shell's
// loop as the frame that opens it is made (photoImage: decoded, scaled to
// the photo's box on the 6T, 1080 pixels wide): a sample photo's size and
// a 12-megapixel camera's (37-motion.md §9).
func BenchmarkPhotoDecode(b *testing.B) {
	for _, size := range []image.Point{{1600, 1200}, {4000, 3000}} {
		src := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
		rng := rand.New(rand.NewSource(1))
		for y := 0; y < size.Y; y++ {
			for x := 0; x < size.X; x++ {
				n := uint8(rng.Intn(8))
				src.SetRGBA(x, y, color.RGBA{uint8(x*255/size.X) + n, uint8(y*255/size.Y) + n, 128 + n, 255})
			}
		}
		var raw []byte
		for q := 90; raw == nil || len(raw) > maxPhotoBytes; q -= 10 {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: q}); err != nil || q < 30 {
				b.Fatal("no JPEG under the Shell's limit: ", err)
			}
			raw = buf.Bytes()
		}
		b.Run(size.String(), func(b *testing.B) {
			b.ReportMetric(float64(len(raw))/1e6, "MB/photo")
			for b.Loop() {
				img, _, _, err := decodePhoto(raw)
				if err != nil {
					b.Fatal(err)
				}
				_ = scaleCrop(img, 1080, 1080*size.Y/size.X)
			}
		})
	}
}
