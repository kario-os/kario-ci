package shell

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// A damaged photo, whose thumbnail cannot be made, is read once and not
// again while its file is the same (size, modification time): its tile
// stays the empty cell it was, and the file mended fills it in. Before,
// each frame showing it had the whole file read and its decode fail
// again: off the loop for a renderer taking surfaces, on it for one
// without and for an image node naming it (twice a frame), so a gallery
// with one broken picture cost a file read each frame.
func TestDamagedPhotoIsReadOnceUntilItChanges(t *testing.T) {
	c := loopCore(t, t.TempDir())
	var photo *mediaItem
	jpg := testJPEG(t, 64, 48)
	_ = c.onLoop(func() error {
		var err error
		if photo, err = c.media.add(jpg, "damaged", time.Now()); err != nil {
			t.Error(err)
		}
		c.booted = time.Now().Add(-bootDuration)
		c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
		return nil
	})
	if photo == nil {
		t.FailNow()
	}
	addedThumbsMade(t, c.media)
	path := c.media.path(photo)
	if err := os.Remove(c.media.thumb(photo.ID)); err != nil {
		t.Fatal(err)
	}
	opens := watchOpens(t, path)
	write := func(raw []byte) {
		t.Helper()
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		opens.take(t)
	}
	grid := newView(ui.Screen{ID: "grid", Title: "Photos", Columns: 3, Body: []ui.Node{
		{Kind: ui.KindItem, Style: ui.StyleTile, ID: photo.ID, Title: photo.Name, Src: ui.MediaPrefix + photo.ID, Actions: pick}}})
	shown := newView(ui.Screen{ID: "view", Title: "Photo", Body: []ui.Node{{Kind: ui.KindImage, Src: ui.MediaPrefix + photo.ID, Rows: 14}}})
	tile := func(f *Frame) (*FrameImage, bool) {
		for _, n := range f.Body {
			if n.Kind == "grid" && len(n.Tiles) == 1 {
				return n.Tiles[0].Pixels, n.Tiles[0].Photo
			}
		}
		t.Fatal("no grid of the photo in the frame")
		return nil, false
	}
	picture := func(f *Frame) (*FrameImage, bool) {
		for _, n := range f.Body {
			if n.Kind == ui.KindImage {
				return n.Image, true
			}
		}
		t.Fatal("no image node in the frame")
		return nil, false
	}
	paths := []struct {
		name     string
		features []string
		view     *View
		pixels   func(*Frame) (*FrameImage, bool)
	}{
		{"surfaces", []string{"shm"}, grid, tile},
		{"inline pixels", nil, grid, tile},
		{"an image node", nil, shown, picture},
	}
	show := func(v *View) func() { return func() { c.sys.stack = append(c.sys.stack[:1], v) } }
	const frames = 3
	for i, p := range paths {
		// Damaged anew, a file of a size of its own: each path reads it once.
		write(bytes.Repeat([]byte("not a picture "), i+1))
		_ = c.onLoop(func() error { c.renderer = &RendererInfo{Features: p.features}; return nil })
		n := 0
		for k := range frames {
			got, ok := p.pixels(frameNow(c, show(p.view)))
			c.thumbs.settle(raceScale * 10 * time.Second)
			// Taken each frame: the opens of several frames, not read
			// yet, may count as one (fileOpens).
			n += opens.take(t)
			if got != nil || !ok {
				t.Errorf("%s, frame %d: the damaged photo's pixels %+v (a photo cell: %v); want an empty photo cell", p.name, k, got, ok)
			}
		}
		if n > 1 {
			t.Errorf("%s: the damaged photo's file was opened %d times in %d frames", p.name, n, frames)
		}
	}

	write(testJPEG(t, 96, 72))
	for _, p := range paths {
		_ = c.onLoop(func() error { c.renderer = &RendererInfo{Features: p.features}; return nil })
		for end := time.Now().Add(raceScale * 10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if got, _ := p.pixels(frameNow(c, show(p.view))); got != nil && (got.Surface != "" || got.RGB != "") {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("%s: no pixels after the photo was mended", p.name)
			}
		}
	}
}

// What is remembered of a damaged photo goes with it (deleted, a
// thumbnail stored for it) and stays within maxPhotoFails.
func TestPhotoFailsAreForgottenAndBounded(t *testing.T) {
	m := openMedia(t.TempDir(), "", t.Logf)
	jpg := testJPEG(t, 64, 48)
	img, _, _, err := decodePhoto(jpg)
	if err != nil {
		t.Fatal(err)
	}
	it, err := m.add(jpg, "damaged", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	addedThumbsMade(t, m)
	damage := func() {
		t.Helper()
		_ = os.WriteFile(m.path(it), []byte("not a picture"), 0o600)
		if _, err := m.fails.decode(m.path(it), 0, 0); err == nil || len(m.fails.files) != 1 {
			t.Fatalf("a damaged photo: %v, %d remembered", err, len(m.fails.files))
		}
	}
	damage()
	if m.storeThumb(it.ID, img); len(m.fails.files) != 0 {
		t.Error("remembered after a thumbnail was stored for it")
	}
	damage()
	if m.remove(it); len(m.fails.files) != 0 {
		t.Error("remembered after it was deleted")
	}
	dir := t.TempDir()
	for i := range maxPhotoFails + 1 {
		path := filepath.Join(dir, fmt.Sprint(i))
		_ = os.WriteFile(path, nil, 0o600)
		if _, err := m.fails.decode(path, 0, 0); err == nil || len(m.fails.files) > maxPhotoFails {
			t.Fatalf("file %d: %v, %d remembered", i, err, len(m.fails.files))
		}
	}
}
