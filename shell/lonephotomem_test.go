package shell

import (
	"runtime/debug"
	"testing"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/ui"
)

// photoCopies is the photo decoder's lone copies and their bytes.
func photoCopies(c *Core) (int, int) {
	c.photos.mu.Lock()
	defer c.photos.mu.Unlock()
	return len(c.photos.lones), c.photos.loneBytes
}

func photoCopy(c *Core, key string) *media.Surface {
	c.photos.mu.Lock()
	defer c.photos.mu.Unlock()
	return c.photos.lones[key]
}

// What the album viewer's copies cost the Shell on each form factor and
// on the OnePlus 6T, the largest photo: one of its place's shape, larger
// than the panel. The photo shown and those beside it (where they get
// copies) are their place's panel pixels, 3 bytes each in shared memory,
// which is what the Shell's RSS grows by (RssShmem) and gives back when
// the viewer closes; flipping through the album they stay within
// ui.ImageBytesMax. Logged per form factor for the report.
func TestLonePhotoMemory(t *testing.T) {
	if !alone(t) {
		return
	}
	for _, tc := range []struct {
		dev, name string
		w, h      int
		beside    bool
	}{
		{"bar-t9", "bar-t9 (ref-t9, ref-flip inner) 480x640", 456, 368, true},
		{"bar-qwerty", "bar-qwerty (ref-qwerty) 640x480", 616, 253, true},
		{"communicator", "communicator 800x352", 780, 179, true},
		{"bar-t9:1080x2180@4.5", "OnePlus 6T as its SKU draws it 1080x2180", 1026, 1362, false},
		{"bar-t9:1080x2340@4.5", "OnePlus 6T whole panel 1080x2340", 1026, 1477, false},
	} {
		c := loopCore(t, t.TempDir())
		its := addPhotos(t, c, photoJPEG(t, 2*tc.w, 2*tc.h), 5)
		photoPanel(t, c, tc.dev, true)
		copies, copyBytes := 1, lonePixelBytes*tc.w*tc.h
		if tc.beside {
			copies = 3
		}
		debug.FreeOSMemory()
		rss, shm := procKB(t, "VmRSS"), procKB(t, "RssShmem")
		most := 0
		for i := range 2 * len(its) {
			settledPhoto(c, showing(c, photoPage(its, i)))
			if n, bytes := photoCopies(c); n != copies || bytes != copies*copyBytes || bytes > ui.ImageBytesMax {
				t.Fatalf("%s: photo %d, %d copies of %d bytes kept; want %d of %d", tc.name, i, n, bytes, copies, copies*copyBytes)
			}
			most = max(most, procKB(t, "RssShmem")-shm)
		}
		debug.FreeOSMemory()
		rss2 := procKB(t, "VmRSS")
		frameNow(c, func() { c.sys.stack = c.sys.stack[:1] })
		debug.FreeOSMemory()
		if n, bytes := photoCopies(c); n != 0 || bytes != 0 {
			t.Errorf("%s: the viewer closed, %d copies of %d bytes kept", tc.name, n, bytes)
		}
		if most < copies*copyBytes>>10-8 {
			t.Errorf("%s: shared memory grew by %d kB at most, the copies are %d kB", tc.name, most, copies*copyBytes>>10)
		}
		if left := procKB(t, "RssShmem") - shm; left > 8 {
			t.Errorf("%s: %d kB of shared memory kept after the viewer closed", tc.name, left)
		}
		t.Logf("%s: place %dx%d, a copy %d kB; the photo shown and %d beside %d kB in shared memory (of %d kB); RssShmem +%d kB at most; the Shell's RSS %d -> %d kB",
			tc.name, tc.w, tc.h, copyBytes>>10, copies-1, copies*copyBytes>>10, ui.ImageBytesMax>>10, most, rss, rss2)
	}
}

// A photo's copy is the photo fitted into its place: its pixels are
// within a few levels of the photo scaled there. When memory is short
// the copies beside go and none is made beside while the viewer shows a
// copy, those beside drawn at 240; the one shown stays, as the picture of
// the app in front does. Once the viewer has left they come back.
func TestLonePhotoCopy(t *testing.T) {
	c := loopCore(t, t.TempDir())
	jpg := photoJPEG(t, 1600, 1000)
	its := addPhotos(t, c, jpg, 3)
	photoPanel(t, c, "bar-t9", true)
	key := func(it *mediaItem) string { return "photo:" + it.ID + "@456x285" }
	if img := imageOf(t, settledPhoto(c, showing(c, photoPage(its, 0)))); img == nil || img.Surface != key(its[0]) {
		t.Fatalf("the photo shown: %+v", img)
	}
	shown := photoCopy(c, key(its[0]))
	src, _, _, err := decodePhoto(jpg)
	if shown == nil || err != nil {
		t.Fatalf("no copy kept (%v)", err)
	}
	got, want := shown.Latest(), scaleCrop(src, 456, 285)
	diff := 0
	for i := range 456 * 285 {
		for k := range 3 {
			d := int(got.Pix[3*i+k]) - int(want.Pix[4*i+k])
			diff += max(d, -d)
		}
	}
	if mean := float64(diff) / (3 * 456 * 285); mean > 4 {
		t.Fatalf("the copy differs from the photo scaled to its place by %.1f levels on average", mean)
	}

	beside := []*media.Surface{photoCopy(c, key(its[1])), photoCopy(c, key(its[2]))}
	if beside[0] == nil || beside[1] == nil {
		t.Fatal("no copies of the photos beside")
	}
	var freed int
	_ = c.onLoop(func() error { freed = c.photos.dropBeside(); return nil })
	if freed != 2*lonePixelBytes*456*285 || !closedSurface(beside[0]) || !closedSurface(beside[1]) || closedSurface(shown) {
		t.Fatalf("memory short: freed %d bytes, the copies beside closed %v %v, the one shown %v", freed,
			closedSurface(beside[0]), closedSurface(beside[1]), closedSurface(shown))
	}
	f := settledPhoto(c, nil)
	if img := imageOf(t, f); img == nil || img.Surface != key(its[0]) {
		t.Fatalf("memory short, the photo shown: %+v", img)
	}
	if s := f.Drag.Side; s == nil || s.Prev == nil || s.Next == nil || s.Prev.Surface != "" || s.Next.Surface != "" || s.Prev.W != 240 {
		t.Fatalf("memory short, the photos beside: %+v", s)
	}
	if n, _ := photoCopies(c); n != 1 {
		t.Fatalf("memory short, %d copies kept", n)
	}
	frameNow(c, func() { c.sys.stack = c.sys.stack[:1] })
	settledPhoto(c, showing(c, photoPage(its, 0)))
	if n, _ := photoCopies(c); n != 3 {
		t.Fatalf("the viewer opened again, %d copies kept; want the photo shown and the two beside", n)
	}
}
