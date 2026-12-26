package shell

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/ui"
)

var photoJPEGs sync.Map

// photoJPEG is a w × h camera photo within maxPhotoBytes: a gradient with
// a little noise, 4:2:0, of the highest quality from 90 down that fits.
func photoJPEG(tb testing.TB, w, h int) []byte {
	tb.Helper()
	key := image.Pt(w, h)
	if raw, ok := photoJPEGs.Load(key); ok {
		return raw.([]byte)
	}
	src := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
	seed := uint32(1)
	for y := range h {
		row := src.Y[y*src.YStride:]
		for x := range w {
			seed = seed*1664525 + 1013904223
			row[x] = uint8(16 + x*160/w + y*40/h + int(seed>>30))
		}
	}
	for y := range (h + 1) / 2 {
		for x := range (w + 1) / 2 {
			src.Cb[y*src.CStride+x] = uint8(98 + x*120/w)
			src.Cr[y*src.CStride+x] = uint8(98 + y*120/h)
		}
	}
	var raw []byte
	for q := 90; raw == nil || len(raw) > maxPhotoBytes; q -= 10 {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: q}); err != nil || q < 30 {
			tb.Fatal("no JPEG under the Shell's limit: ", err)
		}
		raw = buf.Bytes()
	}
	photoJPEGs.Store(key, raw)
	return raw
}

// imageOf is the picture of the frame's image node.
func imageOf(t testing.TB, f *Frame) *FrameImage {
	t.Helper()
	for _, n := range f.Body {
		if n.Kind == ui.KindImage {
			return n.Image
		}
	}
	t.Fatal("no image node in the frame")
	return nil
}

// notWaiting runs do on its own goroutine and fails the test (after unstuck,
// which lets do end) when it is still running after stuckAfter: do that
// waits for what unstuck lets go waits for ever.
func notWaiting(t *testing.T, what string, do, unstuck func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { do(); close(done) }()
	select {
	case <-done:
	case <-time.After(stuckAfter(t)):
		unstuck()
		<-done
		t.Fatalf("%s waited for the photo's decode", what)
	}
}

// decodedPhoto is the photo of the frame made after before (nil: none)
// once the decoder has made it: frames are made until one has its
// pixels, each after the decoder has done with what the last asked for.
// It fails the test when the decoder made nothing for a frame (the file
// no picture, or taken for none: photoFails), or was not done after
// stuckAfter.
func decodedPhoto(t *testing.T, c *Core, path string, before func()) *FrameImage {
	t.Helper()
	end := time.Now().Add(stuckAfter(t))
	for {
		img := imageOf(t, frameNow(c, before))
		if img != nil && img.RGB != "" {
			return img
		}
		if !c.photos.settle(time.Until(end)) {
			t.Fatalf("the photo's decode made nothing (taken for no picture: %v)", c.media.fails.known(path))
		}
		if time.Now().After(end) {
			t.Fatalf("the photo's decode not done after %v", stuckAfter(t))
		}
	}
}

// A photo opened is drawn at once and decoded off the loop: the frame that
// opens it and a key after it do not wait for its file, and the photo
// fills its place in a frame once it is decoded. Before, the frame that
// showed a photo not in the cache decoded it on the loop (47 ms for 1600 ×
// 1200 on the host, 250 for 12 megapixels, 2.5 times that on the 6T) and
// nothing else ran meanwhile, for every photo opened or flipped to. The
// photo's file here is a pipe that has no writer until the frame and the
// key have been made, so a decode on the loop holds it.
//
// Fed, the pipe gives way to the photo's file: each frame asks for the
// photo at two sizes (the text screen's too) and the pipe's time changes
// as it is written, so a second decode opens it again; one that does
// while the last is written reads the end of that or nothing, and the
// pipe is taken for no picture for good (photoFails).
func TestPhotoOpenDoesNotWaitForItsDecode(t *testing.T) {
	c := loopCore(t, t.TempDir())
	jpg := testJPEG(t, 320, 240)
	var it *mediaItem
	_ = c.onLoop(func() error {
		var err error
		if it, err = c.media.add(jpg, "slow", time.Now()); err != nil {
			t.Error(err)
		}
		c.booted = time.Now().Add(-bootDuration)
		c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
		return nil
	})
	if it == nil {
		t.FailNow()
	}
	addedThumbsMade(t, c.media)
	path := c.media.path(it)
	pipe := filepath.Join(t.TempDir(), "photo")
	if err := unix.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(pipe, path); err != nil {
		t.Fatal(err)
	}
	// feed puts the photo's file in the pipe's place and writes the photo
	// to each reader of the pipe from now on: a decode that opened it
	// before.
	var once sync.Once
	stop := make(chan struct{})
	feed := func() {
		once.Do(func() {
			file := filepath.Join(filepath.Dir(pipe), "photo.jpg")
			if err := os.WriteFile(file, jpg, 0o600); err != nil {
				t.Error(err)
			}
			if err := os.Rename(file, path); err != nil {
				t.Error(err)
			}
			go func() {
				for {
					f, err := os.OpenFile(pipe, os.O_WRONLY, 0)
					if err != nil {
						return
					}
					_, _ = f.Write(jpg)
					f.Close()
					select {
					case <-stop:
						return
					default:
					}
				}
			}()
		})
	}
	t.Cleanup(func() {
		close(stop)
		// The writer or a decode left waiting for the other end.
		if r, err := os.OpenFile(pipe, os.O_RDONLY|unix.O_NONBLOCK, 0); err == nil {
			r.Close()
		}
		if w, err := os.OpenFile(pipe, os.O_WRONLY|unix.O_NONBLOCK, 0); err == nil {
			w.Close()
		}
	})

	viewer := newView(ui.Screen{ID: "view", Title: "Photo", Body: []ui.Node{{Kind: ui.KindImage, Src: ui.MediaPrefix + it.ID, Rows: 14}}})
	var f *Frame
	notWaiting(t, "the frame opening the photo", func() {
		f = frameNow(c, func() { c.sys.stack = append(c.sys.stack[:1], viewer) })
	}, feed)
	if img := imageOf(t, f); img == nil || img.RGB != "" || img.Blur == nil || img.W != 240 || img.H != 180 {
		t.Fatalf("the photo being decoded: %+v; want its thumbnail blurred in the 240 × 180 it takes", img)
	}
	notWaiting(t, "a key", func() {
		f = frameNow(c, func() { c.Key(Named(KeyDown)) })
	}, feed)
	if img := imageOf(t, f); img == nil || img.Blur == nil {
		t.Fatalf("the photo still being decoded: %+v", img)
	}

	feed()
	if img := decodedPhoto(t, c, path, nil); img.W != 240 || img.H != 180 || img.Blur != nil {
		t.Errorf("the photo decoded: %dx%d, blur %v", img.W, img.H, img.Blur != nil)
	}
}

// A 16-megapixel photo (4640 × 3480, a phone camera's), copied in from a
// computer or another phone, is taken and drawn, decoded reduced to what
// is drawn of it: its thumbnail without the 24 MB its whole decode takes.
// Before, the album refused every photo over 4096 pixels a side, so a
// 16- or 48-megapixel camera's could not be copied in.
func TestSixteenMegapixelPhotoIsTaken(t *testing.T) {
	c := loopCore(t, t.TempDir())
	jpg := photoJPEG(t, 4640, 3480)
	var it *mediaItem
	var before, after runtime.MemStats
	err := c.onLoop(func() error {
		runtime.ReadMemStats(&before)
		var err error
		it, err = c.media.add(jpg, "16mp", time.Now())
		c.booted = time.Now().Add(-bootDuration)
		c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
		return err
	})
	if err != nil {
		t.Fatalf("a 4640 × 3480 photo of %.1f MB: %v", float64(len(jpg))/1e6, err)
	}
	addedThumbsMade(t, c.media)
	runtime.ReadMemStats(&after)
	grew := after.TotalAlloc - before.TotalAlloc
	if it.W != 4640 || it.H != 3480 {
		t.Errorf("stored as %d × %d", it.W, it.H)
	}
	if grew > 8<<20 {
		t.Errorf("taking it allocated %.1f MB; decoded whole it is 24", float64(grew)/(1<<20))
	}
	if th, err := readThumb(c.media.thumb(it.ID)); err != nil || th.W != thumbSide || th.H != thumbSide {
		t.Errorf("its thumbnail: %v", err)
	}
	viewer := newView(ui.Screen{ID: "view", Title: "Photo", Body: []ui.Node{{Kind: ui.KindImage, Src: ui.MediaPrefix + it.ID, Rows: 14}}})
	img := decodedPhoto(t, c, c.media.path(it), func() { c.sys.stack = append(c.sys.stack[:1], viewer) })
	if img.W != 240 || img.H != 180 {
		t.Errorf("drawn %d × %d, want 240 × 180", img.W, img.H)
	}
}

// BenchmarkPhotoOpenFrame is the frame that opens a photo not in the
// cache, as the loop makes it (Render, then Frame): before, the photo was
// decoded in it; now its thumbnail stands in while it is decoded off the
// loop (37-motion.md §9). A sample photo's size and a 12-megapixel
// camera's.
func BenchmarkPhotoOpenFrame(b *testing.B) {
	for _, size := range []image.Point{{1600, 1200}, {4000, 3000}} {
		raw := photoJPEG(b, size.X, size.Y)
		b.Run(fmt.Sprintf("%dx%d", size.X, size.Y), func(b *testing.B) {
			c := loopCore(b, b.TempDir())
			var it *mediaItem
			if err := c.onLoop(func() error {
				var err error
				it, err = c.media.add(raw, "open", time.Now())
				c.booted = time.Now().Add(-bootDuration)
				c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
				return err
			}); err != nil {
				b.Fatal(err)
			}
			addedThumbsMade(b, c.media)
			viewer := newView(ui.Screen{ID: "view", Title: "Photo", Body: []ui.Node{{Kind: ui.KindImage, Src: ui.MediaPrefix + it.ID, Rows: 14}}})
			b.ResetTimer()
			for range b.N {
				b.StopTimer()
				settlePhotos(c)
				frameNow(c, func() { c.sys.stack = c.sys.stack[:1]; c.media.cache = map[string]*FrameImage{} })
				b.StartTimer()
				frameNow(c, func() { c.sys.stack = append(c.sys.stack[:1], viewer) })
			}
			b.StopTimer()
			settlePhotos(c)
		})
	}
}
