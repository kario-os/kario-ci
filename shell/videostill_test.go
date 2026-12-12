package shell

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"os"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"golang.org/x/sys/unix"
)

// fileOpens counts the opens of a file from now on, whoever opens it
// (inotify).
type fileOpens int

func watchOpens(t *testing.T, path string) fileOpens {
	t.Helper()
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		t.Skipf("inotify: %v", err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	// The closes keep the opens apart: an event not read yet takes in the
	// same one after it.
	if _, err := unix.InotifyAddWatch(fd, path, unix.IN_OPEN|unix.IN_CLOSE_NOWRITE); err != nil {
		t.Fatal(err)
	}
	return fileOpens(fd)
}

// take is the opens since the last take.
func (w fileOpens) take(t *testing.T) int {
	t.Helper()
	n, buf := 0, make([]byte, 4096)
	for {
		got, err := unix.Read(int(w), buf)
		if errors.Is(err, unix.EAGAIN) {
			return n
		}
		if err != nil {
			t.Fatal(err)
		}
		for b := buf[:got]; len(b) >= unix.SizeofInotifyEvent; b = b[unix.SizeofInotifyEvent+int(binary.NativeEndian.Uint32(b[12:])):] {
			if binary.NativeEndian.Uint32(b[4:])&unix.IN_OPEN != 0 {
				n++
			}
		}
	}
}

// A video's tile without its still (mediad's probe not answered yet,
// failed or given up) is the empty cell of a photo whose thumbnail cannot
// be made, and nothing reads the video's file for it; the still coming
// fills the tile in. Before, each frame showing the tile had the whole
// file read and decoded as a picture: off the loop for a renderer taking
// surfaces, on it for one without and for an image node naming the
// video. A user's long recording on a phone whose probes kept failing was
// a large read each frame, and on the loop it held up every key.
func TestVideoTileWithoutItsStillReadsNoFile(t *testing.T) {
	c := loopCore(t, t.TempDir())
	var video, damaged *mediaItem
	jpg, src := testJPEG(t, 64, 48), videoSample(t)
	if err := c.onLoop(func() error {
		var err error
		if damaged, err = c.media.add(jpg, "damaged", time.Now()); err != nil {
			t.Error(err)
		}
		if video, err = addVideo(c, src); err != nil {
			return err
		}
		c.booted = time.Now().Add(-bootDuration)
		c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if damaged == nil {
		t.FailNow()
	}
	if err := os.WriteFile(c.media.path(damaged), []byte("not a picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(c.media.thumb(damaged.ID)); err != nil {
		t.Fatal(err)
	}
	opens := watchOpens(t, c.media.path(video))
	tile := func(it *mediaItem) ui.Node {
		return ui.Node{Kind: ui.KindItem, Style: ui.StyleTile, ID: it.ID, Title: it.Name, Src: ui.MediaPrefix + it.ID, Actions: pick}
	}
	grid := newView(ui.Screen{ID: "grid", Title: "Photos", Columns: 3, Body: []ui.Node{tile(damaged), tile(video)}})
	shown := newView(ui.Screen{ID: "view", Title: "Video", Body: []ui.Node{{Kind: ui.KindImage, Src: ui.MediaPrefix + video.ID, Rows: 14}}})
	show := func(v *View) func() { return func() { c.sys.stack = append(c.sys.stack[:1], v) } }
	tiles := func(f *Frame) (v, d FrameTile) {
		for _, n := range f.Body {
			if n.Kind == "grid" && len(n.Tiles) == 2 {
				return n.Tiles[1], n.Tiles[0]
			}
		}
		t.Fatal("no grid of the video and the photo in the frame")
		return
	}
	renderers := []struct {
		name     string
		features []string
	}{{"surfaces", []string{"shm"}}, {"inline pixels", nil}}
	const frames = 3
	for _, r := range renderers {
		_ = c.onLoop(func() error { c.renderer = &RendererInfo{Features: r.features}; return nil })
		for i := range frames {
			v, d := tiles(frameNow(c, show(grid)))
			c.thumbs.settle(raceScale * 10 * time.Second)
			if !v.Photo || v.Pixels != nil || !d.Photo || d.Pixels != nil {
				t.Errorf("%s, frame %d: the video's tile %+v, the damaged photo's %+v; want both empty photo cells", r.name, i, v, d)
			}
		}
		if n := opens.take(t); n != 0 {
			t.Errorf("%s: the video's file was opened %d times in %d frames of its tile", r.name, n, frames)
		}
	}
	for range frames {
		frameNow(c, show(shown))
	}
	if n := opens.take(t); n != 0 {
		t.Errorf("an image node naming the video: its file was opened %d times in %d frames", n, frames)
	}

	still, _, err := image.Decode(bytes.NewReader(testJPEG(t, 320, 180)))
	if err != nil {
		t.Fatal(err)
	}
	_ = c.onLoop(func() error {
		video.W, video.H, video.DurMS = 640, 360, 15000
		c.media.storeThumb(video.ID, still)
		return nil
	})
	for _, r := range renderers {
		_ = c.onLoop(func() error { c.renderer = &RendererInfo{Features: r.features}; return nil })
		for end := time.Now().Add(raceScale * 10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			v, _ := tiles(frameNow(c, show(grid)))
			if v.Pixels != nil && (v.Pixels.Surface != "" || v.Pixels.RGB != "") {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("%s: the video's tile without its still after it came", r.name)
			}
		}
	}
	if n := opens.take(t); n != 0 {
		t.Errorf("with its still: the video's file was opened %d times", n)
	}
}
