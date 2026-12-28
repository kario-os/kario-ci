package shell

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"golang.org/x/sys/unix"
)

// fileOpens counts the opens of a file from now on by the test's process,
// not by another process on the machine: a virus scanner reading new
// files opens them now and then on the cloud build host. fanotify tells
// them apart as for treeWatch; where it is refused, inotify counts every
// process's opens. fanotify takes an open not read yet into the next one
// of the same file: the opens between two takes may count as one.
type fileOpens struct {
	fd  int
	fan bool
}

func watchOpens(t *testing.T, path string) fileOpens {
	t.Helper()
	w, err := fanotifyOpens(path)
	if err == nil {
		t.Cleanup(func() { unix.Close(w.fd) })
		return w
	}
	t.Logf("fanotify: %v: inotify counts every process's opens", err)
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
	return fileOpens{fd: fd}
}

func fanotifyOpens(path string) (fileOpens, error) {
	fd, err := unix.FanotifyInit(unix.FAN_CLASS_NOTIF|unix.FAN_REPORT_FID|unix.FAN_CLOEXEC|unix.FAN_NONBLOCK, unix.O_RDONLY)
	if err != nil {
		return fileOpens{}, err
	}
	if err := unix.FanotifyMark(fd, unix.FAN_MARK_ADD, unix.FAN_OPEN, unix.AT_FDCWD, path); err != nil {
		unix.Close(fd)
		return fileOpens{}, err
	}
	return fileOpens{fd: fd, fan: true}, nil
}

// take is the opens since the last take.
func (w fileOpens) take(t *testing.T) int {
	t.Helper()
	n, buf := 0, make([]byte, 4096)
	for {
		got, err := unix.Read(w.fd, buf)
		if errors.Is(err, unix.EAGAIN) {
			return n
		}
		if err != nil {
			t.Fatal(err)
		}
		if w.fan {
			n += fanOpens(t, buf[:got])
			continue
		}
		for b := buf[:got]; len(b) >= unix.SizeofInotifyEvent; b = b[unix.SizeofInotifyEvent+int(binary.NativeEndian.Uint32(b[12:])):] {
			if binary.NativeEndian.Uint32(b[4:])&unix.IN_OPEN != 0 {
				n++
			}
		}
	}
}

// fanOpens is the opens among the events in b (struct
// fanotify_event_metadata, each followed by the file's handle) that this
// process made.
func fanOpens(t *testing.T, b []byte) int {
	t.Helper()
	n := 0
	for len(b) >= 24 {
		size := int(binary.NativeEndian.Uint32(b))
		if size < 24 || size > len(b) {
			t.Fatalf("fanotify: an event of %d bytes in %d", size, len(b))
		}
		if mask, pid := binary.NativeEndian.Uint64(b[8:]), int(int32(binary.NativeEndian.Uint32(b[20:]))); mask&unix.FAN_OPEN != 0 && pid == os.Getpid() {
			n++
		}
		b = b[size:]
	}
	return n
}

// The opens counted are the test's process's. Before, cat's open below
// was counted, and TestPhotoAddDoesNotWaitForItsThumbnail failed now and
// then on the cloud build host ("decoded again"), a virus scanner having
// opened the photo it had just added.
func TestWatchOpensCountsThisProcessOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p1.jpg")
	if err := os.WriteFile(path, testJPEG(t, 64, 48), 0o600); err != nil {
		t.Fatal(err)
	}
	opens := watchOpens(t, path)
	if !opens.fan {
		t.Skip("no fanotify: inotify counts every process's opens")
	}
	if out, err := exec.Command("cat", path).Output(); err != nil || len(out) == 0 {
		t.Fatalf("cat: %d bytes, %v", len(out), err)
	}
	if n := opens.take(t); n != 0 {
		t.Errorf("another process's open counted: %d", n)
	}
	if _, err := os.ReadFile(path); err != nil {
		t.Fatal(err)
	}
	if n := opens.take(t); n != 1 {
		t.Errorf("this process's open counted %d times; want once", n)
	}
}

// A video's tile without its still (mediad's probe not answered yet) is
// the empty cell of a photo whose thumbnail cannot be made, and nothing
// reads the video's file for it; the still coming fills the tile in.
// Before, each frame showing the tile had the whole file read and decoded
// as a picture: off the loop for a renderer taking surfaces, on it for one
// without and for an image node naming the video. A user's long recording
// on a phone whose probes kept failing was a large read each frame, and on
// the loop it held up every key. (A tile shown once the tries have ended
// hands the file to mediad for one more: TestVideoShownAsksAgain.)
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
		video.probes = 1
		c.booted = time.Now().Add(-bootDuration)
		c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if damaged == nil {
		t.FailNow()
	}
	addedThumbsMade(t, c.media)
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
