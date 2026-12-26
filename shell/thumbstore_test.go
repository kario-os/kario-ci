package shell

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/media"
)

// noisyPicture is a w×h picture of random pixels.
func noisyPicture(w, h int, seed uint64) *image.RGBA {
	r := rand.New(rand.NewPCG(seed, 1))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: uint8(r.Uint32()), G: uint8(r.Uint32()), B: uint8(r.Uint32()), A: 255})
		}
	}
	return img
}

// A stored thumbnail reads back as it was written, and one damaged, cut
// short, of another version or too large reads as none.
func TestThumbFormatRoundTrip(t *testing.T) {
	f := rgbFrame(noisyPicture(thumbSide, 180, 1))
	b := encodeThumb(f)
	if len(b) != thumbHeader+3*thumbSide*180 || string(b[:6]) != "KTHUMB" || binary.LittleEndian.Uint16(b[6:]) != 1 {
		t.Fatalf("the header: % x", b[:thumbHeader])
	}
	got, err := decodeThumb(b)
	if err != nil || got.W != thumbSide || got.H != 180 || !bytes.Equal(got.Pix, f.Pix) {
		t.Fatalf("read back: %v, %dx%d", err, got.W, got.H)
	}
	damage := map[string]func([]byte) []byte{
		"a pixel changed": func(b []byte) []byte { b[thumbHeader+100] ^= 1; return b },
		"cut short":       func(b []byte) []byte { return b[:len(b)-3] },
		"a byte more":     func(b []byte) []byte { return append(b, 0) },
		"version 2":       func(b []byte) []byte { b[6] = 2; return b },
		"not a thumbnail": func(b []byte) []byte { copy(b, "\x89PNG\r\n\x1a\n"); return b },
		"no pixels":       func(b []byte) []byte { return b[:thumbHeader] },
		"header only":     func(b []byte) []byte { return b[:10] },
	}
	dir := t.TempDir()
	for name, d := range damage {
		bad := d(bytes.Clone(b))
		if _, err := decodeThumb(bad); err == nil {
			t.Errorf("%s: read", name)
		}
		p := filepath.Join(dir, "bad"+thumbExt)
		_ = os.WriteFile(p, bad, 0o600)
		if _, err := readThumb(p); err == nil {
			t.Errorf("%s: read from the file", name)
		}
	}
	p := filepath.Join(dir, "big"+thumbExt)
	_ = os.WriteFile(p, encodeThumb(rgbFrame(noisyPicture(2*thumbSide, thumbSide, 2))), 0o600)
	if _, err := readThumb(p); err == nil {
		t.Error("a file larger than a thumbnail read")
	}
	p = filepath.Join(dir, "p1"+thumbExt)
	thumbWrite{path: p, f: f}.do()
	if got, err := readThumb(p); err != nil || !bytes.Equal(got.Pix, f.Pix) {
		t.Errorf("written and read: %v", err)
	}
}

// A thumbnail stored as a PNG before is moved over when first read: the
// same pixels (cut to the side it is stored at), stored in this form, the
// PNG gone, and the photo not decoded. One narrower than a thumbnail is
// now is made again from the photo, the PNG gone too; without either
// nothing is shown.
func TestThumbsMoveOverFromPNG(t *testing.T) {
	dir := t.TempDir()
	thumb, photo := filepath.Join(dir, "p1"+thumbExt), filepath.Join(dir, "p1.jpg")
	old := noisyPicture(thumbSide, thumbSide, 3)
	png, _ := encodePNG(old)
	for _, side := range []int{thumbSide, 160} {
		_ = os.WriteFile(legacyThumb(thumb), png, 0o600)
		_ = os.Remove(thumb)
		want := scaleCropRGB(rgbFrame(old), side, side)
		f := loadThumb(thumb, photo, nil, side, side)
		if f == nil || f.W != side || !bytes.Equal(f.Pix, want.Pix) {
			t.Fatalf("stored at %d: the PNG's thumbnail is not the PNG's pixels", side)
		}
		if _, err := os.Stat(legacyThumb(thumb)); err == nil {
			t.Errorf("stored at %d: the PNG kept", side)
		}
		if got, err := readThumb(thumb); err != nil || !bytes.Equal(got.Pix, f.Pix) {
			t.Errorf("stored at %d: not moved over: %v", side, err)
		}
	}

	small, _ := encodePNG(noisyPicture(96, 96, 4))
	_ = os.WriteFile(legacyThumb(thumb), small, 0o600)
	_ = os.Remove(thumb)
	_ = os.WriteFile(photo, testJPEG(t, 640, 480), 0o600)
	f := loadThumb(thumb, photo, nil, thumbSide, thumbSide)
	if f == nil || f.W != thumbSide || f.H != thumbSide {
		t.Fatalf("a small PNG not made again from the photo: %+v", f)
	}
	if _, err := os.Stat(legacyThumb(thumb)); err == nil {
		t.Error("the small PNG kept")
	}
	if got, err := readThumb(thumb); err != nil || !bytes.Equal(got.Pix, f.Pix) {
		t.Errorf("the one made again not stored: %v", err)
	}
	_ = os.Remove(thumb)
	_ = os.Remove(photo)
	if f := loadThumb(thumb, photo, nil, thumbSide, thumbSide); f != nil {
		t.Error("a thumbnail out of nothing")
	}
}

// The loader moves a PNG over too, its write on the writer's goroutine,
// and the library's photos and videos are stored in this form.
func TestLoaderMovesThumbsOver(t *testing.T) {
	c := loopCore(t, t.TempDir())
	var it, still *mediaItem
	jpg := testJPEG(t, 640, 480)
	if err := c.onLoop(func() error {
		var err error
		if it, err = c.media.add(jpg, "a.jpg", time.Now()); err != nil {
			return err
		}
		still = &mediaItem{ID: "p99", Ext: "webm"}
		c.media.storeThumb(still.ID, noisyPicture(320, 180, 5))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	addedThumbsMade(t, c.media)
	for _, id := range []string{it.ID, still.ID} {
		if f, err := readThumb(c.media.thumb(id)); err != nil || f.W != thumbSide || f.H != thumbSide {
			t.Fatalf("%s: stored %v", id, err)
		}
	}
	stored, _ := readThumb(c.media.thumb(it.ID))
	png, _ := encodePNG(frameRGBA(stored))
	_ = os.Remove(c.media.thumb(it.ID))
	_ = os.WriteFile(legacyThumb(c.media.thumb(it.ID)), png, 0o600)
	var l thumbLoader
	woke := make(chan struct{}, 1)
	l.want(thumbJob{key: "thumb:a", thumb: c.media.thumb(it.ID), photo: c.media.path(it), minW: 160, side: 160, store: thumbSide}, func() { woke <- struct{}{} })
	<-woke
	l.flush(10 * time.Second)
	if f, err := readThumb(c.media.thumb(it.ID)); err != nil || !bytes.Equal(f.Pix, stored.Pix) {
		t.Errorf("not moved over: %v", err)
	}
	if _, err := os.Stat(legacyThumb(c.media.thumb(it.ID))); err == nil {
		t.Error("the PNG kept")
	}
	surf := l.get("thumb:a")
	if surf == nil {
		t.Fatal("no surface")
	}
	if got := surf.Latest(); got == nil || !bytes.Equal(got.Pix, scaleCropRGB(stored, 160, 160).Pix) {
		t.Error("the surface is not the thumbnail cut to the cell")
	}
}

// A cell cut from a stored thumbnail has the pixels it had when it was
// cut from the PNG: pixel snapshots of grids do not change. The division
// by multiplying is exact for the cells' pixel counts below 4096; larger
// ones (a big picture cut small) divide.
func TestScaleCropRGBIsScaleCrop(t *testing.T) {
	big := image.NewRGBA(image.Rect(0, 0, 2200, 2100))
	for i := range big.Pix {
		big.Pix[i] = uint8(i*7 + i/8800)
	}
	pics := []*image.RGBA{noisyPicture(thumbSide, thumbSide, 6), noisyPicture(320, 200, 7), noisyPicture(97, 131, 8), big}
	for _, p := range sampleThumbs(t)[:2] {
		pics = append(pics, p)
	}
	for n := uint64(1); n < 4096; n++ {
		m := 1<<32/n + 1
		for v := uint64(0); v <= 255*n; v += 1 + n/16 {
			if v*m>>32 != v/n || 255*n*m>>32 != 255 {
				t.Fatalf("%d / %d", v, n)
			}
		}
	}
	for _, img := range pics {
		f := rgbFrame(img)
		for _, side := range [][2]int{{240, 240}, {160, 160}, {120, 120}, {96, 96}, {216, 216}, {80, 60}, {300, 300}, {32, 32}} {
			want := rgbFrame(scaleCrop(img, side[0], side[1]))
			if got := scaleCropRGB(f, side[0], side[1]); got.W != want.W || got.H != want.H || !bytes.Equal(got.Pix, want.Pix) {
				t.Errorf("%v to %dx%d: not scaleCrop's pixels", img.Rect.Size(), side[0], side[1])
			}
		}
	}
	f := &media.Frame{W: 2, H: 1, Pix: []byte{1, 2, 3, 4, 5, 6}}
	if !bytes.Equal(frameRGBA(f).Pix, []byte{1, 2, 3, 255, 4, 5, 6, 255}) {
		t.Error("frameRGBA")
	}
}

// On a screen 480 px wide thumbnails are stored for its grids' 160 px
// cells, cut from the 240 px one, and show uncut. A wider cell (a grid
// of two columns) has a wider one made again from the photo, which a
// 160 px cell then takes cut: no file goes back and forth. While the
// screen is not known, and on a wide one, they are 240 px.
func TestThumbsStoredAtTheCell(t *testing.T) {
	c := loopCore(t, t.TempDir())
	jpg := testJPEG(t, 640, 480)
	img, _, _, err := decodeAlbum(bytes.NewReader(jpg), thumbSide, thumbSide)
	if err != nil {
		t.Fatal(err)
	}
	var it *mediaItem
	var store, unknown, wide int
	var small, wider thumbJob
	if failed := c.onLoop(func() error {
		unknown = c.thumbStore()
		c.screenDev = Device{Width: 1080, Height: 2340, Scale: 4.5}
		wide = c.thumbStore()
		c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
		store = c.thumbStore()
		if it, err = c.media.add(jpg, "a.jpg", time.Now()); err != nil {
			return err
		}
		small, wider = c.thumbJob(it, 3, false), c.thumbJob(it, 2, false)
		return nil
	}); failed != nil {
		t.Fatal(failed)
	}
	addedThumbsMade(t, c.media)
	if unknown != thumbSide || wide != thumbSide || store != 160 {
		t.Fatalf("stored at %d, %d on a screen 1080 px wide, %d on one 480 px wide", unknown, wide, store)
	}
	want := scaleCropRGB(rgbFrame(scaleCrop(img, thumbSide, thumbSide)), 160, 160)
	stored, err := readThumb(c.media.thumb(it.ID))
	if err != nil || stored.W != 160 || !bytes.Equal(stored.Pix, want.Pix) {
		t.Fatalf("stored %v: not the 240 px thumbnail cut to 160", err)
	}
	if small.side != 160 || small.store != 160 || wider.side != thumbSide || wider.store != thumbSide {
		t.Fatalf("jobs %+v, %+v", small, wider)
	}
	if f, w := findThumb(small.thumb, small.photo, small.fails, small.minW, small.store); f == nil || w != nil || scaleCropRGB(f, 160, 160) != f {
		t.Error("a 160 px cell does not take the stored thumbnail as it is")
	}
	f := loadThumb(wider.thumb, wider.photo, wider.fails, wider.minW, wider.store)
	if got, err := readThumb(wider.thumb); f == nil || f.W != thumbSide || err != nil || got.W != thumbSide {
		t.Fatalf("a 240 px cell: %v, stored %v", f, err)
	}
	if f, w := findThumb(small.thumb, small.photo, small.fails, small.minW, small.store); f == nil || w != nil || !bytes.Equal(scaleCropRGB(f, 160, 160).Pix, want.Pix) {
		t.Error("a 160 px cell after a wider one: written again, or other pixels")
	}
}

// On a landscape screen the picker has more columns than Gallery's
// three: a photo taken there is stored at 240 px, so the cells of both
// grids are cut from the 240 px one and keep the pixels they had.
func TestThumbsOnALandscapeScreen(t *testing.T) {
	c := loopCore(t, t.TempDir())
	jpg := testJPEG(t, 640, 480)
	img, _, _, err := decodeAlbum(bytes.NewReader(jpg), thumbSide, thumbSide)
	if err != nil {
		t.Fatal(err)
	}
	var it *mediaItem
	var store int
	var gallery, picker thumbJob
	if failed := c.onLoop(func() error {
		c.screenDev = Device{Width: 640, Height: 480, Scale: 2}
		store = c.thumbStore()
		if it, err = c.media.add(jpg, "a.jpg", time.Now()); err != nil {
			return err
		}
		gallery, picker = c.thumbJob(it, storeColumns, false), c.thumbJob(it, c.menuColumns(), false)
		return nil
	}); failed != nil {
		t.Fatal(failed)
	}
	addedThumbsMade(t, c.media)
	if store != thumbSide || picker.side == gallery.side {
		t.Fatalf("stored at %d; cells %d (Gallery) and %d (picker)", store, gallery.side, picker.side)
	}
	big := rgbFrame(scaleCrop(img, thumbSide, thumbSide))
	for _, j := range []thumbJob{gallery, picker} {
		f := loadThumb(j.thumb, j.photo, j.fails, j.minW, j.store)
		if f == nil || !bytes.Equal(scaleCropRGB(f, j.side, j.side).Pix, scaleCropRGB(big, j.side, j.side).Pix) {
			t.Errorf("a %d px cell: not the 240 px thumbnail cut to it", j.side)
		}
	}
}
