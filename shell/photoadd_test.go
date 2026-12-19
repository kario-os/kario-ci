package shell

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// photoTile is the pixels of the tile of the frame's grid of one photo,
// and whether the tile is a photo cell.
func photoTile(t *testing.T, f *Frame) (*FrameImage, bool) {
	t.Helper()
	for _, n := range f.Body {
		if n.Kind == "grid" && len(n.Tiles) == 1 {
			return n.Tiles[0].Pixels, n.Tiles[0].Photo
		}
	}
	t.Fatal("no grid of one photo in the frame")
	return nil, false
}

func oneTileGrid(it *mediaItem) *View {
	return newView(ui.Screen{ID: "grid", Title: "Photos", Columns: 3, Body: []ui.Node{
		{Kind: ui.KindItem, Style: ui.StyleTile, ID: it.ID, Title: it.Name, Src: ui.MediaPrefix + it.ID, Actions: pick}}})
}

// Adding a photo answers once its header is checked and its file written,
// and the loop takes the next key and makes frames before its thumbnail is
// made: that is made off the loop, a grid's tile of the photo a photo cell
// without pixels until it is stored (with surfaces and with inline
// pixels), then the tile has it, the photo's file decoded for it once.
// Before, media.add decoded the photo for its thumbnail on the loop (30 ms
// for 12 megapixels on the host, about 135 for 48, 0.3 s on the 6T) for
// the camera, USB, a backup's restore and MMS. The decode is held here
// until the key and the frames have been made.
func TestPhotoAddDoesNotWaitForItsThumbnail(t *testing.T) {
	c := loopCore(t, t.TempDir())
	jpg := photoJPEG(t, 4000, 3000)
	held := holdAddedThumbs(t, c.media)
	var it *mediaItem
	var thumbThere bool
	if err := c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
		var err error
		if it, err = c.media.add(jpg, "12mp", time.Now()); err != nil {
			return err
		}
		_, err = os.Stat(c.media.thumb(it.ID))
		thumbThere = err == nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if thumbThere {
		t.Fatal("media.add answered with the thumbnail made: it decoded the photo on the loop")
	}
	if raw, err := os.ReadFile(c.media.path(it)); err != nil || !bytes.Equal(raw, jpg) || it.W != 4000 || it.H != 3000 {
		t.Fatalf("when media.add answered: its file %d bytes of %d (%v), %d × %d", len(raw), len(jpg), err, it.W, it.H)
	}
	if got := held.waitStarted(t); got != c.media.path(it) {
		t.Fatalf("the thumbnail of %s being made, not the photo's", got)
	}
	opens := watchOpens(t, c.media.path(it))
	grid := oneTileGrid(it)
	paths := []struct {
		name     string
		features []string
	}{{"surfaces", []string{"shm"}}, {"inline pixels", nil}}
	for _, p := range paths {
		var f *Frame
		notWaiting(t, raceScale*5*time.Second, "a key and a frame with "+p.name, func() {
			f = frameNow(c, func() {
				c.renderer = &RendererInfo{Features: p.features}
				c.sys.stack = append(c.sys.stack[:1], grid)
				c.Key(Named(KeyDown))
			})
		}, held.let)
		if px, photo := photoTile(t, f); px != nil || !photo {
			t.Errorf("%s: the tile while its thumbnail is made: %+v (a photo cell: %v); want a photo cell without pixels", p.name, px, photo)
		}
	}
	if _, err := os.Stat(c.media.thumb(it.ID)); err == nil {
		t.Fatal("a thumbnail stored while its decode is held")
	}

	held.let()
	for _, p := range paths {
		for end := time.Now().Add(raceScale * 10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			px, _ := photoTile(t, frameNow(c, func() { c.renderer = &RendererInfo{Features: p.features} }))
			if px != nil && (px.Surface != "" || px.RGB != "") {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("%s: the tile has no thumbnail after it was made", p.name)
			}
		}
	}
	if th, err := readThumb(c.media.thumb(it.ID)); err != nil || th.W != 160 || th.H != 160 {
		t.Errorf("the thumbnail stored: %v", err)
	}
	if n := opens.take(t); n != 0 {
		t.Errorf("the photo's file opened %d more times after its thumbnail's decode began: decoded again", n)
	}
}

// A photo deleted before its thumbnail is made leaves none: neither one
// still waiting (not decoded at all) nor the one being made, whose
// thumbnail is removed once written. Before, media.add made the thumbnail
// before it answered.
func TestPhotoDeletedBeforeItsThumbnailLeavesNone(t *testing.T) {
	c := loopCore(t, t.TempDir())
	held := holdAddedThumbs(t, c.media)
	jpg := testJPEG(t, 640, 480)
	add := func(names ...string) []*mediaItem {
		t.Helper()
		var its []*mediaItem
		if err := c.onLoop(func() error {
			for _, name := range names {
				it, err := c.media.add(jpg, name, time.Now())
				if err != nil {
					return err
				}
				if _, err := os.Stat(c.media.thumb(it.ID)); err == nil {
					return fmt.Errorf("%s: media.add answered with its thumbnail made", name)
				}
				its = append(its, it)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return its
	}
	making := add("being made")[0]
	if got := held.waitStarted(t); got != c.media.path(making) {
		t.Fatalf("the thumbnail of %s being made", got)
	}
	rest := add("waiting", "kept")
	waiting, kept := rest[0], rest[1]
	_ = c.onLoop(func() error {
		c.media.remove(making)
		c.media.remove(waiting)
		return nil
	})
	held.let()
	addedThumbsMade(t, c.media)
	for _, it := range []*mediaItem{making, waiting} {
		for _, p := range []string{c.media.thumb(it.ID), legacyThumb(c.media.thumb(it.ID)), c.media.path(it)} {
			if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%q deleted before its thumbnail was made: %s left (%v)", it.Name, filepath.Base(p), err)
			}
		}
	}
	if _, err := readThumb(c.media.thumb(kept.ID)); err != nil {
		t.Errorf("the photo kept has no thumbnail: %v", err)
	}
	if got, want := held.decoded(), []string{c.media.path(making), c.media.path(kept)}; !slices.Equal(got, want) {
		t.Errorf("decoded %q; want the one being made and the one kept, not the one deleted as it waited: %q", got, want)
	}
}

// BenchmarkPhotoAdd is the loop's part of adding a photo to the album
// (media.add): its header checked and its file written, and before, its
// thumbnail decoded and stored as well. The thumbnail made off the loop
// is waited for between runs, the timer stopped. A 12-megapixel camera's
// photo and a 48-megapixel one's.
func BenchmarkPhotoAdd(b *testing.B) {
	for _, size := range []image.Point{{4000, 3000}, {8000, 6000}} {
		raw := photoJPEG(b, size.X, size.Y)
		b.Run(fmt.Sprintf("%dx%d", size.X, size.Y), func(b *testing.B) {
			m := openMedia(b.TempDir(), "", b.Logf)
			b.ResetTimer()
			for range b.N {
				it, err := m.add(raw, "photo", time.Now())
				b.StopTimer()
				if err != nil {
					b.Fatal(err)
				}
				addedThumbsMade(b, m)
				m.remove(it)
				b.StartTimer()
			}
			b.ReportMetric(float64(len(raw))/1e6, "MB/photo")
		})
	}
}
