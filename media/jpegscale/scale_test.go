package jpegscale

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

// gradient is a JPEG of w × h without a sample near either end of the
// range, so that no inverse DCT's sample is clipped (gray: one component).
func gradient(t testing.TB, w, h int, gray bool) []byte {
	t.Helper()
	var img image.Image
	if gray {
		g := image.NewGray(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				g.Pix[y*g.Stride+x] = uint8(40 + x*120/w + y*40/h)
			}
		}
		img = g
	} else {
		m := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
		for y := range h {
			for x := range w {
				m.Y[m.YOffset(x, y)] = uint8(40 + x*120/w + y*40/h)
				m.Cb[m.COffset(x, y)] = uint8(60 + y*120/h)
				m.Cr[m.COffset(x, y)] = uint8(180 - x*100/w)
			}
		}
		img = m
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// sample is a JPEG to compare with image/jpeg; clipped: some of its
// inverse DCT's samples are clipped (a photo's).
type sample struct {
	name    string
	raw     []byte
	clipped bool
}

// samples are baseline JPEGs of odd sizes (MCUs cut by the picture's
// edge), a grayscale one, and the image's sample photos, which are
// progressive.
func samples(t *testing.T) []sample {
	var out []sample
	for _, s := range []image.Point{{1, 1}, {7, 9}, {17, 33}, {100, 75}, {641, 479}} {
		out = append(out, sample{name: fmt.Sprintf("baseline %dx%d", s.X, s.Y), raw: gradient(t, s.X, s.Y, false)})
	}
	out = append(out, sample{name: "gray 33x17", raw: gradient(t, 33, 17, true)})
	files, _ := filepath.Glob("../../examples/photos/*.jpg")
	if len(files) == 0 {
		t.Fatal("no sample photos in examples/photos")
	}
	for _, f := range files[:min(3, len(files))] {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, sample{name: "progressive " + filepath.Base(f), raw: raw, clipped: true})
	}
	return out
}

// At its own size a JPEG decodes to what image/jpeg makes of it, sample
// for sample.
func TestFullSizeIsImageJPEGs(t *testing.T) {
	for _, s := range samples(t) {
		want, err := jpeg.Decode(bytes.NewReader(s.raw))
		if err != nil {
			t.Fatalf("%s: image/jpeg: %v", s.name, err)
		}
		got, err := Decode(bytes.NewReader(s.raw), Options{})
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %T %v differs from image/jpeg's %T %v", s.name, got, got.Bounds(), want, want.Bounds())
		}
	}
}

// planes are a picture's sample planes and their strides, the samples
// past its edge included (a block's whole 8 × 8).
func planes(img image.Image) ([][]byte, []int) {
	switch m := img.(type) {
	case *image.YCbCr:
		return [][]byte{m.Y, m.Cb, m.Cr}, []int{m.YStride, m.CStride, m.CStride}
	case *image.Gray:
		return [][]byte{m.Pix}, []int{m.Stride}
	}
	return nil, nil
}

// Scaled by 1/2, 1/4 or 1/8, a sample is the mean of the n × n samples
// image/jpeg makes in its place: to within rounding where nothing is
// clipped, nearly everywhere in the sample photos.
func TestScaledIsBlockMeans(t *testing.T) {
	for _, s := range samples(t) {
		full, err := jpeg.Decode(bytes.NewReader(s.raw))
		if err != nil {
			t.Fatal(err)
		}
		fp, fs := planes(full)
		b := full.Bounds()
		for shift := uint(1); shift <= 3; shift++ {
			n := 1 << shift
			w, h := scaled(b.Dx(), shift), scaled(b.Dy(), shift)
			if shiftFor(b.Dx(), b.Dy(), w, h) != shift {
				continue // smaller than a block: 1 × 1 at every scale
			}
			got, err := Decode(bytes.NewReader(s.raw), Options{W: w, H: h})
			if err != nil {
				t.Fatalf("%s at 1/%d: %v", s.name, n, err)
			}
			if gb := got.Bounds(); gb.Dx() != w || gb.Dy() != h || reflect.TypeOf(got) != reflect.TypeOf(full) {
				t.Fatalf("%s at 1/%d: %T %v, want %T %dx%d", s.name, n, got, gb, full, w, h)
			}
			gp, gs := planes(got)
			over, worst, count := 0, 0, 0
			for i := range gp {
				for y := 0; y < len(gp[i])/gs[i] && (y+1)*n*fs[i] <= len(fp[i]); y++ {
					for x := 0; x < gs[i] && (x+1)*n <= fs[i]; x++ {
						sum := 0
						for yy := y * n; yy < (y+1)*n; yy++ {
							for _, v := range fp[i][yy*fs[i]+x*n : yy*fs[i]+(x+1)*n] {
								sum += int(v)
							}
						}
						d := int(gp[i][y*gs[i]+x]) - (sum+n*n/2)/(n*n)
						d = max(d, -d)
						worst, count = max(worst, d), count+1
						if d > 2 {
							over++
						}
					}
				}
			}
			if count == 0 || !s.clipped && worst > 2 || s.clipped && over*100 > count {
				t.Errorf("%s at 1/%d: %d of %d samples off the block's mean by more than 2, at most %d", s.name, n, over, count, worst)
			}
		}
	}
}

// The scale is the smallest of 1/1 to 1/8 that is at least the picture
// asked for.
func TestShiftFor(t *testing.T) {
	for _, c := range []struct {
		w, h, W, H int
		want       uint
	}{
		{4640, 3480, 240, 180, 3},
		{3480, 4640, 180, 240, 3},
		{8000, 6000, 1080, 810, 2},
		{1600, 1200, 240, 180, 2},
		{1600, 1200, 240, 240, 2},
		{1080, 810, 240, 180, 2},
		{480, 360, 240, 180, 1},
		{100, 75, 240, 180, 0},
		{4640, 3480, 0, 0, 0},
		{4640, 3480, 240, 0, 0},
	} {
		if got := shiftFor(c.w, c.h, c.W, c.H); got != c.want {
			t.Errorf("%dx%d for %dx%d: 1/%d, want 1/%d", c.w, c.h, c.W, c.H, 1<<got, 1<<c.want)
		}
	}
}

// sof is the offset of raw's frame header (its marker).
func sof(t *testing.T, raw []byte) int {
	t.Helper()
	for i := 2; i+9 < len(raw) && raw[i] == 0xff; i += 2 + (int(raw[i+2])<<8 | int(raw[i+3])) {
		if m := raw[i+1]; m == sof0Marker || m == sof1Marker || m == sof2Marker {
			return i
		}
	}
	t.Fatal("no frame header")
	return 0
}

// allocated is the bytes f allocates.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// Check sees the frame header before the picture is allocated, so a JPEG
// that claims a huge size, or is progressive, can be refused for what it
// would take; a large JPEG decoded small takes the memory of the picture
// made.
func TestCheckBeforeAllocating(t *testing.T) {
	raw := gradient(t, 64, 48, false)
	at := sof(t, raw)
	huge := bytes.Clone(raw)
	huge[at+5], huge[at+6], huge[at+7], huge[at+8] = 0x75, 0x30, 0x75, 0x30 // 30000 x 30000
	progressive := bytes.Clone(raw)
	progressive[at+1] = sof2Marker
	refuse := errors.New("refused")
	for _, c := range []struct {
		name string
		raw  []byte
		want Header
	}{
		{"the JPEG", raw, Header{W: 64, H: 48}},
		{"a huge one", huge, Header{W: 30000, H: 30000}},
		{"a progressive one", progressive, Header{W: 64, H: 48, Progressive: true}},
	} {
		var seen []Header
		var err error
		n := allocated(func() {
			_, err = Decode(bytes.NewReader(c.raw), Options{Check: func(h Header) error { seen = append(seen, h); return refuse }})
		})
		if err != refuse || !reflect.DeepEqual(seen, []Header{c.want}) || n > 64<<10 {
			t.Errorf("%s: %v after %+v, %d bytes allocated", c.name, err, seen, n)
		}
	}

	big := gradient(t, 3000, 2000, false)
	var img image.Image
	var err error
	n := allocated(func() { img, err = Decode(bytes.NewReader(big), Options{W: 240, H: 160}) })
	if err != nil || img.Bounds() != image.Rect(0, 0, 375, 250) || n > 1<<20 {
		t.Fatalf("3000x2000 at 1/8: %v %v, %d bytes allocated", err, img.Bounds(), n)
	}
	if n = allocated(func() { _, _ = jpeg.Decode(bytes.NewReader(big)) }); n < 8<<20 {
		t.Fatalf("image/jpeg allocated only %d bytes for 3000x2000", n)
	}
}

// FuzzDecode: no input makes the decoder fail other than with an error,
// at any scale, and at its own size it agrees with image/jpeg.
func FuzzDecode(f *testing.F) {
	f.Add(gradient(f, 17, 33, false))
	f.Add(gradient(f, 33, 17, true))
	if files, _ := filepath.Glob("../../examples/photos/*.jpg"); len(files) > 0 {
		if raw, err := os.ReadFile(files[0]); err == nil {
			f.Add(raw)
		}
	}
	small := func(h Header) error {
		if h.W*h.H > 1e6 {
			return errors.New("too large")
		}
		return nil
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		for _, side := range []int{1, 8, 32, 128} {
			_, _ = Decode(bytes.NewReader(raw), Options{W: side, H: side, Check: small})
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width*cfg.Height > 1e6 {
			return
		}
		want, err := jpeg.Decode(bytes.NewReader(raw))
		got, gerr := Decode(bytes.NewReader(raw), Options{})
		if (err == nil) != (gerr == nil) || err == nil && !reflect.DeepEqual(got, want) {
			t.Errorf("image/jpeg: %v; jpegscale: %v", err, gerr)
		}
	})
}
