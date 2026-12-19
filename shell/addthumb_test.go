package shell

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/tools/prebuilt"
)

// addTo adds n copies of jpg to c's album, booted, its screen a phone's
// and its renderer one taking surfaces.
func addTo(t *testing.T, c *Core, jpg []byte, n int) []*mediaItem {
	t.Helper()
	var its []*mediaItem
	if err := c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		c.renderer = &RendererInfo{Features: []string{"shm"}}
		c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
		for range n {
			it, err := c.media.add(jpg, fmt.Sprintf("p%d", len(c.media.items)), time.Now())
			if err != nil {
				return err
			}
			its = append(its, it)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return its
}

// tileFilled waits for the frame's tile of the grid of one photo to have
// its thumbnail.
func tileFilled(t *testing.T, c *Core, grid *View) {
	t.Helper()
	for end := time.Now().Add(raceScale * 10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		px, _ := photoTile(t, frameNow(c, func() { c.sys.stack = append(c.sys.stack[:1], grid) }))
		if px != nil && (px.Surface != "" || px.RGB != "") {
			return
		}
		if time.Now().After(end) {
			t.Fatal("the tile has no thumbnail")
		}
	}
}

// Photos copied in or brought back at once (USB, a backup's restore) wait
// for their thumbnails as paths, not pictures: 31 of 1920 × 1440 waiting
// hold under 2 MB more of the heap, where their decodes for thumbnails
// would hold 8. They are made one at a time, the newest first, and the
// one a grid shows goes next (the thumbnail loader waits for it).
func TestAddedThumbnailsWaitAsPathsNewestFirst(t *testing.T) {
	c := loopCore(t, t.TempDir())
	held := holdAddedThumbs(t, c.media)
	jpg := photoJPEG(t, 1920, 1440)
	its := addTo(t, c, jpg, 1)
	if got := held.waitStarted(t); got != c.media.path(its[0]) {
		t.Fatalf("the thumbnail of %s being made", got)
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	its = append(its, addTo(t, c, jpg, 31)...)
	runtime.GC()
	runtime.ReadMemStats(&after)
	if grew := int64(after.HeapAlloc) - int64(before.HeapAlloc); grew > 2<<20 {
		t.Errorf("31 photos waiting for their thumbnails hold %.1f MB more of the heap", float64(grew)/(1<<20))
	}

	shown := its[5]
	grid := oneTileGrid(shown)
	frameNow(c, func() { c.sys.stack = append(c.sys.stack[:1], grid) })
	for end := time.Now().Add(raceScale * 10 * time.Second); ; time.Sleep(time.Millisecond) {
		c.media.added.mu.Lock()
		q := c.media.added.queue
		next := len(q) > 0 && q[len(q)-1].photo == c.media.path(shown)
		c.media.added.mu.Unlock()
		if next {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the photo the grid shows is not made next")
		}
	}
	held.let()
	addedThumbsMade(t, c.media)
	want := []string{c.media.path(its[0]), c.media.path(shown)}
	for i := len(its) - 1; i > 0; i-- {
		if its[i] != shown {
			want = append(want, c.media.path(its[i]))
		}
	}
	if got := held.decoded(); !slices.Equal(got, want) {
		t.Errorf("made in the order\n%q\nwant the first, the one shown, then the newest first\n%q", got, want)
	}
	for _, it := range its {
		if _, err := readThumb(c.media.thumb(it.ID)); err != nil {
			t.Errorf("%s: no thumbnail: %v", it.Name, err)
		}
	}
	tileFilled(t, c, grid)
}

// media.add still refuses on the call what the album cannot show by its
// header (format, sides) or size, writing nothing and allocating no
// pixels. Past the header nothing is decoded on the call, so a JPEG
// damaged after it is taken, a damaged photo of the library: no thumbnail
// is made, its file is remembered as no picture (read once, photoFails)
// and its tile is a photo cell without pixels, as for a photo damaged on
// the disk. Before, its decode on the loop refused it.
func TestPhotoAddChecksTheHeaderOnTheCall(t *testing.T) {
	c := loopCore(t, t.TempDir())
	jpg := testJPEG(t, 64, 48)
	big := make([]byte, maxAlbumBytes+1)
	copy(big, jpg)
	files := func() int {
		ents, err := os.ReadDir(c.media.dir)
		if err != nil {
			t.Fatal(err)
		}
		return len(ents)
	}
	had := files()
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"a baseline JPEG 8193 wide", sofAt(t, jpg, 0xc0, 8193, 100)},
		{"a baseline JPEG of 30000 × 30000", sofAt(t, jpg, 0xc0, 30000, 30000)},
		{"a progressive JPEG 4097 wide", sofAt(t, jpg, 0xc2, 4097, 3000)},
		{"a PNG 4097 wide", pngHeader(4097, 10)},
		{"a GIF 4097 wide", []byte("GIF89a\x01\x10\x0a\x00\x00\x00\x00;")},
		{"no picture", []byte("not a picture")},
		{"a JPEG without a frame header", []byte("\xff\xd8\xff\xd9")},
		{"over 32 MB", big},
	} {
		var added int
		var grew uint64
		err := c.onLoop(func() error {
			n := len(c.media.items)
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			_, err := c.media.add(tc.raw, tc.name, time.Now())
			runtime.ReadMemStats(&after)
			grew, added = after.TotalAlloc-before.TotalAlloc, len(c.media.items)-n
			return err
		})
		if err == nil || added != 0 {
			t.Errorf("%s: taken (%d added), %v", tc.name, added, err)
		}
		if grew > 1<<20 {
			t.Errorf("%s: %d KB allocated before it was refused", tc.name, grew>>10)
		}
	}
	if n := files(); n != had {
		t.Errorf("%d files in the library after the refusals, were %d", n, had)
	}

	cut := addTo(t, c, jpg[:len(jpg)*2/3], 1)[0]
	addedThumbsMade(t, c.media)
	if _, err := os.Stat(c.media.thumb(cut.ID)); err == nil {
		t.Error("a thumbnail made of a JPEG cut short")
	}
	if !c.media.fails.known(c.media.path(cut)) {
		t.Error("the JPEG cut short is not remembered as no picture: each frame showing it would read it")
	}
	frameNow(c, func() { c.sys.stack = append(c.sys.stack[:1], oneTileGrid(cut)) })
	c.thumbs.settle(raceScale * 10 * time.Second)
	if px, photo := photoTile(t, frameNow(c, nil)); px != nil || !photo {
		t.Errorf("its tile: %+v (a photo cell: %v); want a photo cell without pixels", px, photo)
	}
}

// Shutting down (stopWriters' "thumbnails") waits for the thumbnail being
// made, not for those of the photos not begun, which a hundred copied in
// would make half a minute: those are made from their photos when a grid
// shows them, as any thumbnail missing.
func TestAddedThumbsFlushLeavesTheRest(t *testing.T) {
	c := loopCore(t, t.TempDir())
	held := holdAddedThumbs(t, c.media)
	jpg := testJPEG(t, 640, 480)
	its := addTo(t, c, jpg, 1)
	held.waitStarted(t)
	its = append(its, addTo(t, c, jpg, 2)...)
	go func() {
		time.Sleep(20 * time.Millisecond)
		held.let()
	}()
	if !c.flushThumbs(raceScale * 10 * time.Second) {
		t.Fatal("still making a thumbnail 10 s after the flush")
	}
	if got, want := held.decoded(), []string{c.media.path(its[0])}; !slices.Equal(got, want) {
		t.Errorf("made %q; want only the one being made: %q", got, want)
	}
	if _, err := readThumb(c.media.thumb(its[0].ID)); err != nil {
		t.Errorf("the one being made: %v", err)
	}
	for _, it := range its[1:] {
		if _, err := os.Stat(c.media.thumb(it.ID)); err == nil || c.media.added.waiting(c.media.path(it)) {
			t.Errorf("%s, not begun: a thumbnail %v, waiting %v", it.Name, err == nil, c.media.added.waiting(c.media.path(it)))
		}
	}
	tileFilled(t, c, oneTileGrid(its[2]))
	c.thumbs.flush(raceScale * 10 * time.Second)
	if _, err := readThumb(c.media.thumb(its[2].ID)); err != nil {
		t.Errorf("not stored when a grid showed it: %v", err)
	}
}

// A snapshot of a grid showing a photo just taken waits for its
// thumbnail, which the added photos' worker makes (held here 300 ms):
// the loader's job for the tile waits for that one, and GUI.Snap for the
// job (the camera's photo in 36-gallery).
func TestSnapWaitsForAPhotoJustAdded(t *testing.T) {
	paint := prebuilt.Paint(t)
	dev, _ := DeviceByID("bar-t9")
	c, g, _ := paintCore(t, paint, dev)
	held := holdAddedThumbs(t, c.media)
	it, err := c.media.add(testJPEG(t, 640, 480), "camera", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		select {
		case <-held.started:
			time.Sleep(300 * time.Millisecond)
		case <-time.After(raceScale * 10 * time.Second):
		}
		held.let()
	}()
	c.sys.stack = append(c.sys.stack, oneTileGrid(it))
	r := &Runner{C: c, GUI: g, Out: io.Discard}
	if err := r.step("snap", "grid"); err != nil {
		t.Fatal(err)
	}
	var f Frame
	if err := json.Unmarshal([]byte(g.last), &f); err != nil {
		t.Fatal(err)
	}
	if px, _ := photoTile(t, &f); px == nil || px.Surface == "" {
		t.Errorf("the snapshot's tile of the photo just taken: %+v", px)
	}
	if got := held.decoded(); len(got) != 1 {
		t.Errorf("its thumbnail made %d times", len(got))
	}
}
