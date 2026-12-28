package shell

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/ui"
)

// A photo's thumbnail is made off the Shell's loop: the frame that first
// shows its tile goes without it at once, and a frame after it is made
// names its surface (report 008 §1.5: decoding the rows a key brought into
// view held that key's frame 50 ms on a PC).
func TestThumbnailsAreMadeOffTheLoop(t *testing.T) {
	c := loopCore(t, t.TempDir())
	var it *mediaItem
	jpg := testJPEG(t, 1200, 800)
	if err := c.onLoop(func() error {
		var err error
		if it, err = c.media.add(jpg, "wide.jpg", time.Now()); err != nil {
			return err
		}
		c.renderer = &RendererInfo{Features: []string{"shm"}}
		c.screenDev.Width, c.frameSurfs = 480, map[string]bool{}
		if f := c.thumbFrame(it, 3); f != nil {
			t.Errorf("the first frame waited for the thumbnail: %+v", f)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	until(t, c, "the thumbnail made", func() bool {
		f := c.thumbFrame(it, 3)
		return f != nil && f.Surface != "" && c.thumbSurfs[f.Surface] != nil && f.W == 160
	})
}

// A thumbnail stored after its job looked for it (a video's still, which
// the loop stores when mediad answers), a frame asking for it meanwhile,
// is made again, and settle waits for that: a snapshot's frame asking
// for the tile then gets it. Before, the job came out empty and settle
// returned with the tile blank. The job is held past its look by a photo
// that is a FIFO, read once the stored thumbnail was not there.
func TestThumbStoredWhileItsJobRunsIsMadeAgain(t *testing.T) {
	dir := t.TempDir()
	thumb, photo := filepath.Join(dir, "v.thumb"), filepath.Join(dir, "v.jpg")
	if err := unix.Mkfifo(photo, 0o600); err != nil {
		t.Fatal(err)
	}
	l := &thumbLoader{budget: thumbCache}
	j := thumbJob{key: "thumb:v@160", thumb: thumb, photo: photo, fails: &photoFails{}, minW: 160, side: 160, store: 160}
	l.want(j, func() {})
	var w *os.File
	for end := time.Now().Add(raceScale * 10 * time.Second); w == nil; time.Sleep(time.Millisecond) {
		// Open for writing only once the job opened it to read: the
		// job's read then waits for this end to close.
		if fd, err := unix.Open(photo, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0); err == nil {
			w = os.NewFile(uintptr(fd), photo)
		} else if time.Now().After(end) {
			t.Fatalf("the job did not read the photo: %v", err)
		}
	}
	thumbWrite{path: thumb, f: thumbOf(image.NewRGBA(image.Rect(0, 0, 320, 180)), 160)}.do()
	l.want(j, func() {})
	w.Close()
	if !l.settle(raceScale * 10 * time.Second) {
		t.Error("settle: a frame made now would have nothing more")
	}
	if l.get(j.key) == nil {
		t.Fatal("no surface: the thumbnail stored while its job ran was not made again")
	}
}

// The loader makes each surface once, wakes the loop after it, hands it
// over, and with no room beyond what the frame shows closes the ones made
// for a screen gone by.
func TestThumbLoaderMakesEachOnceAndDropsWhatNoFrameWants(t *testing.T) {
	c := loopCore(t, t.TempDir())
	var job, gone thumbJob
	ja, jb := testJPEG(t, 640, 480), testJPEG(t, 640, 480)
	if err := c.onLoop(func() error {
		a, err := c.media.add(ja, "a.jpg", time.Now())
		if err != nil {
			return err
		}
		b, err := c.media.add(jb, "b.jpg", time.Now())
		if err != nil {
			return err
		}
		job = thumbJob{key: "thumb:a", thumb: c.media.thumb(a.ID), photo: c.media.path(a), minW: thumbSide, side: 64}
		gone = thumbJob{key: "thumb:b", thumb: c.media.thumb(b.ID), photo: c.media.path(b), minW: thumbSide, side: 64}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	addedThumbsMade(t, c.media)
	var l thumbLoader
	woke := make(chan struct{}, 4)
	wake := func() { woke <- struct{}{} }
	l.want(job, wake)
	l.want(job, wake)
	l.want(gone, wake)
	if !l.settle(10 * time.Second) {
		t.Fatal("settle found nothing being made")
	}
	// settle may return between a thumbnail's end and its wake.
	for i := range 2 {
		select {
		case <-woke:
		case <-time.After(10 * time.Second):
			t.Fatalf("woken %d times for two thumbnails", i)
		}
	}
	if len(woke) != 0 {
		t.Fatalf("woken %d times for two thumbnails", 2+len(woke))
	}
	l.frame(map[string]bool{job.key: true})
	s := l.get(job.key)
	if s == nil || s.W != 64 || s.H != 64 {
		t.Fatalf("the surface made: %+v", s)
	}
	if l.get(gone.key) != nil {
		t.Fatal("a surface no frame wanted kept with no room for it")
	}
	if l.settle(time.Second) {
		t.Fatal("settle waited with nothing queued")
	}
	l.frame(nil)
	if l.drop(); l.get(job.key) != nil || s.File().Fd() != ^uintptr(0) {
		t.Fatal("the surface outlived the frames that showed it")
	}
}

// A thumbnail made between the frame that asked for it and the snapshot's
// settle is one the snapshot's frame must take: under load the picker's
// last tile was made in that gap and 37b-picker-last showed its icon.
func TestSettleCountsAThumbnailMadeBeforeIt(t *testing.T) {
	c := loopCore(t, t.TempDir())
	var job thumbJob
	jpg := testJPEG(t, 640, 480)
	if err := c.onLoop(func() error {
		a, err := c.media.add(jpg, "a.jpg", time.Now())
		if err != nil {
			return err
		}
		job = thumbJob{key: "thumb:a", thumb: c.media.thumb(a.ID), photo: c.media.path(a), minW: thumbSide, side: 64}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	addedThumbsMade(t, c.media)
	var l thumbLoader
	woke := make(chan struct{}, 1)
	l.want(job, func() { woke <- struct{}{} })
	select {
	case <-woke:
	case <-time.After(10 * time.Second):
		t.Fatal("the thumbnail was not made")
	}
	if !l.settle(time.Second) {
		t.Fatal("settle said no frame would have more, with a thumbnail made that no frame took")
	}
	if l.get(job.key) == nil {
		t.Fatal("the surface made is gone")
	}
	if l.settle(time.Second) {
		t.Fatal("settle asked for another frame after the surface was taken")
	}
	ahead := job
	ahead.key, ahead.ahead = "thumb:a@ahead", true
	l.budget = 1 << 20
	l.want(ahead, func() { t.Error("woken for a thumbnail no frame shows") })
	if l.settle(time.Second) {
		t.Fatal("settle counted a thumbnail made ahead")
	}
}

// The loader keeps surfaces up to its budget, closing the least recently
// shown (or wanted ahead) first and never one a frame shows, however many
// those are.
func TestThumbCacheBoundAndEviction(t *testing.T) {
	unit := 3 * 64 * 64
	l := thumbLoader{budget: 3 * unit}
	surfs := map[string]*media.Surface{}
	keep := func(key string, shown bool) {
		s, err := media.NewSurface(64, 64)
		if err != nil {
			t.Fatal(err)
		}
		surfs[key] = s
		l.mu.Lock()
		l.keep(key, s, shown)
		l.mu.Unlock()
	}
	kept := func(want string) {
		t.Helper()
		got := ""
		for _, k := range []string{"a", "b", "c", "d", "e", "f"} {
			closed := surfs[k] != nil && surfs[k].File().Fd() == ^uintptr(0)
			switch {
			case l.kept[k] != nil && !closed:
				got += k
			case l.kept[k] != nil:
				t.Errorf("%s kept closed", k)
			case surfs[k] != nil && !closed:
				t.Errorf("%s gone but not closed", k)
			}
		}
		if got != want {
			t.Fatalf("kept %q, want %q", got, want)
		}
		if l.bytes != len(want)*unit {
			t.Fatalf("%d bytes counted for %d surfaces", l.bytes, len(want))
		}
	}
	keep("a", false)
	keep("b", false)
	keep("c", false)
	l.frame(map[string]bool{"a": true})
	keep("d", false)
	kept("acd")
	l.frame(nil)
	keep("e", false)
	kept("ade")
	l.frame(map[string]bool{"a": true, "d": true, "e": true})
	keep("f", true)
	kept("adef")
	l.frame(map[string]bool{"f": true})
	kept("def")
	if n := l.drop(); n != 2*unit {
		t.Errorf("drop freed %d bytes, want %d", n, 2*unit)
	}
	kept("f")
	keep("b", false)
	keep("a", false)
	l.want(thumbJob{key: "b", ahead: true}, func() {})
	keep("c", false)
	kept("bcf")
	t.Setenv("PHONE_THUMB_CACHE_KB", "1024")
	if thumbBudget() != 1<<20 {
		t.Errorf("PHONE_THUMB_CACHE_KB=1024: a budget of %d", thumbBudget())
	}
}

// photoGrid adds n photos to the library and is a grid of them (photos of
// a test's own colour: a library of n is slow to decode).
func photoGrid(t *testing.T, c *Core, n int) *View {
	var body []ui.Node
	jpg := testJPEG(t, 64, 48)
	if err := c.onLoop(func() error {
		for i := range n {
			it, err := c.media.add(jpg, fmt.Sprintf("p%d", i), time.Now())
			if err != nil {
				return err
			}
			body = append(body, ui.Node{Kind: ui.KindItem, Style: ui.StyleTile, ID: it.ID, Title: it.Name, Src: ui.MediaPrefix + it.ID, Actions: pick})
		}
		c.booted = time.Now().Add(-bootDuration)
		c.renderer = &RendererInfo{Features: []string{"shm"}}
		c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	addedThumbsMade(t, c.media)
	return newView(ui.Screen{ID: "grid", Title: "Photos", Columns: 3, Body: body})
}

// gridPixels is how many of the tiles near the focus of the frame's grid
// (or the photo picker's) carry pixels, and of how many.
func gridPixels(f *Frame) (have, shown int) {
	count := func(tiles []FrameTile, sel, cols int) {
		for k, tile := range tiles {
			if thumbShown(k, sel, cols) {
				shown++
				if tile.Pixels != nil && tile.Pixels.Surface != "" {
					have++
				}
			}
		}
	}
	for _, n := range f.Body {
		if n.Kind == "grid" {
			count(n.Tiles, n.Sel, n.Columns)
		}
	}
	if o := f.Overlay; o != nil && o.Kind == "picker" {
		count(o.Tiles, o.Choice, o.Columns)
	}
	return have, shown
}

// frameNow is the frame of the screen now, made on the loop.
func frameNow(c *Core, before func()) (f *Frame) {
	_ = c.onLoop(func() error {
		if before != nil {
			before()
		}
		c.Render()
		f = c.Frame(c.screenDev)
		return nil
	})
	return f
}

// settledFrame is the frame once the loader has made all it was asked
// for, the ones ahead too.
func settledFrame(t *testing.T, c *Core) *Frame {
	t.Helper()
	for end := time.Now().Add(raceScale * 10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		f := frameNow(c, nil)
		c.thumbs.mu.Lock()
		idle := !c.thumbs.running
		c.thumbs.mu.Unlock()
		if have, shown := gridPixels(f); idle && shown > 0 && have == shown {
			return f
		}
		if time.Now().After(end) {
			have, shown := gridPixels(f)
			t.Fatalf("the grid did not settle: %d of %d tiles have pixels", have, shown)
		}
	}
}

// A grid gone back to (after a photo, or another screen) has every
// thumbnail near its focus in its first frame: the surfaces were kept.
// Before, they were closed with the frame that stopped showing them and
// made again, the grid filling in over the next 70–200 ms on a PC (the
// photo picker the same).
func TestGridBackShowsWholeInItsFirstFrame(t *testing.T) {
	c := loopCore(t, t.TempDir())
	grid := photoGrid(t, c, 40)
	photo := newView(ui.Screen{ID: "view", Title: "Photo", Body: []ui.Node{{Kind: ui.KindImage, Src: grid.S.Body[0].Src, Rows: 14}}})
	frameNow(c, func() { c.sys.stack = append(c.sys.stack, grid) })
	settledFrame(t, c)
	for range 5 {
		frameNow(c, func() { c.Key(Named(KeyDown)) })
	}
	settledFrame(t, c)
	frameNow(c, func() { c.sys.stack = append(c.sys.stack, photo) })
	f := frameNow(c, func() { c.sys.stack = c.sys.stack[:len(c.sys.stack)-1] })
	if have, shown := gridPixels(f); shown == 0 || have != shown {
		t.Errorf("back on the grid: %d of %d tiles with pixels in its first frame", have, shown)
	}

	var picker *pickerOverlay
	frameNow(c, func() {
		c.sys.stack = c.sys.stack[:len(c.sys.stack)-1]
		picker = &pickerOverlay{app: &App{M: &Manifest{ID: "com.example.chat", Name: "Chat"}}, items: c.media.newestFirst(), done: func(*mediaItem) {}}
		c.pushOverlay(picker)
	})
	settledFrame(t, c)
	frameNow(c, func() { c.popOverlay(picker) })
	f = frameNow(c, func() { c.pushOverlay(picker) })
	if have, shown := gridPixels(f); shown == 0 || have != shown {
		t.Errorf("the photo picker again: %d of %d tiles with pixels in its first frame", have, shown)
	}
}

// The screen going off and low memory close the surfaces the frame does
// not show: the grid gone back to is made again.
func TestThumbsGoWithTheScreenAndLowMemory(t *testing.T) {
	c := loopCore(t, t.TempDir())
	grid := photoGrid(t, c, 12)
	photo := newView(ui.Screen{ID: "view", Title: "Photo"})
	for _, drop := range []struct {
		name string
		do   func()
	}{
		{"the screen off", func() { c.screenOff("test"); c.Wake("test") }},
		{"low memory", func() { c.SimulateLowMemory(1); c.checkMemory() }},
	} {
		frameNow(c, func() { c.sys.stack = append(c.sys.stack, grid) })
		settledFrame(t, c)
		frameNow(c, func() { c.sys.stack = append(c.sys.stack, photo) })
		if c.thumbs.bytes == 0 {
			t.Fatal("nothing kept to drop")
		}
		f := frameNow(c, func() {
			drop.do()
			c.sys.stack = c.sys.stack[:len(c.sys.stack)-1]
		})
		if have, _ := gridPixels(f); have != 0 {
			t.Errorf("%s: %d thumbnails kept", drop.name, have)
		}
		settledFrame(t, c)
		frameNow(c, func() { c.sys.stack = c.sys.stack[:len(c.sys.stack)-1] })
	}
}

// The loader makes the aheadRows rows past those shown, the way the focus
// last moved, so the frames of keys that bring them into view have them:
// down from a grid just opened, up from its last row, down from its
// first (budget for a screenful and those ahead only: what was made
// before is gone).
func TestThumbsAheadOfTheFocus(t *testing.T) {
	c := loopCore(t, t.TempDir())
	_ = c.onLoop(func() error { c.thumbs.budget = (2*thumbRows + 1 + aheadRows) * 3 * 3 * 160 * 160; return nil })
	grid := photoGrid(t, c, 3*30)
	frameNow(c, func() { c.sys.stack = append(c.sys.stack, grid) })
	settledFrame(t, c)
	press := func(k string) (have, shown int) {
		for range aheadRows {
			have, shown = gridPixels(frameNow(c, func() { c.Key(Named(k)) }))
		}
		return have, shown
	}
	if have, shown := press(KeyDown); have != shown {
		t.Errorf("%d rows down: %d of %d tiles with pixels", aheadRows, have, shown)
	}
	frameNow(c, func() { c.Key(Named(KeyLast)) })
	settledFrame(t, c)
	if have, shown := press(KeyUp); have != shown {
		t.Errorf("%d rows up from the last: %d of %d tiles with pixels", aheadRows, have, shown)
	}
	frameNow(c, func() { c.Key(Named(KeyFirst)) })
	settledFrame(t, c)
	if have, shown := press(KeyDown); have != shown {
		t.Errorf("%d rows down from the first: %d of %d tiles with pixels", aheadRows, have, shown)
	}
	c.thumbs.mu.Lock()
	n := len(c.thumbs.kept)
	c.thumbs.mu.Unlock()
	if n >= 3*30 {
		t.Errorf("all %d thumbnails made", n)
	}
}
