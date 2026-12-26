package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

// photoPanel shows a loopCore's photos on the panel of device id
// (DeviceByID) with a renderer that takes surfaces; with drag, on a SKU
// with a touchscreen whose renderer drags the photos beside (FrameSide).
func photoPanel(t *testing.T, c *Core, id string, drag bool) {
	t.Helper()
	d, ok := DeviceByID(id)
	if !ok {
		t.Fatalf("no device %q", id)
	}
	_ = c.onLoop(func() error {
		c.renderer, c.screenDev = &RendererInfo{Features: []string{"shm"}}, d
		if drag {
			c.gui = &GUI{c: c, in: nopWriter{}, enc: json.NewEncoder(nopWriter{}), info: RendererInfo{Features: []string{"drag"}}}
			c.SetTouchSKU(true)
		}
		return nil
	})
	if drag {
		t.Cleanup(func() { _ = c.onLoop(func() error { c.gui = nil; return nil }) })
	}
}

// photoPage is the album viewer's page of photo i of its, which ← and →
// flip to the photos beside it.
func photoPage(its []*mediaItem, i int) *View {
	k := len(its)
	src := func(j int) string { return ui.MediaPrefix + its[(j%k+k)%k].ID }
	return newView(ui.Screen{ID: "view", Title: "Photo", Layout: ui.LayoutCenter,
		Actions: []ui.Action{{ID: "prev", Label: "Previous", Key: "left"}, {ID: "next", Label: "Next", Key: "right"}},
		Body:    []ui.Node{{Kind: ui.KindImage, Src: src(i), Prev: src(i - 1), Next: src(i + 1), Rows: 14}}})
}

// showing has a loopCore's system screen show v over its first page.
func showing(c *Core, v *View) func() {
	return func() { c.sys.stack = append(c.sys.stack[:1], v) }
}

// settledPhoto is the frame once the photo decoder has made what the
// frame before it asked for (show, then nothing new).
func settledPhoto(c *Core, show func()) *Frame {
	frameNow(c, show)
	settlePhotos(c)
	return frameNow(c, nil)
}

// handedFile is the shared memory the renderer gets for surface, nil where
// it gets none.
func handedFile(c *Core, surface string) *os.File {
	var f *os.File
	_ = c.onLoop(func() error { f, _, _, _ = c.pictureFile(surface); return nil })
	return f
}

func closedFile(f *os.File) bool {
	_, err := f.Stat()
	return errors.Is(err, os.ErrClosed)
}

// framedCopies is the memory of the copies frame f names: the photo shown
// and those beside, 3 bytes a pixel each.
func framedCopies(f *Frame) (n, bytes int) {
	seen := map[string]bool{}
	imgs := []*FrameImage{}
	for _, b := range f.Body {
		imgs = append(imgs, b.Image)
	}
	if f.Drag != nil && f.Drag.Side != nil {
		imgs = append(imgs, f.Drag.Side.Prev, f.Drag.Side.Next)
	}
	for _, img := range imgs {
		if img != nil && img.Surface != "" && !seen[img.Surface] {
			seen[img.Surface] = true
			n, bytes = n+1, bytes+3*img.W*img.H
		}
	}
	return n, bytes
}

// The album viewer's photo (a page whose body is the one image node of a
// "media:" photo) is drawn on each form factor and on the OnePlus 6T's
// panel from a copy fitted into the panel pixels of its place, as
// phone-paint lays the page out, never enlarged, which the frame names in
// shared memory: photo:<photo>@<w>x<h>, "/<turn>" for one turned. Where
// that is no more pixels than its picture at 240 (a 4:3 photo on
// communicator), and with a renderer that takes no surfaces, it is drawn
// at 240 in the frame's pixels as before. Before, every photo was.
func TestLonePhotoKeepsItsPlace(t *testing.T) {
	c := loopCore(t, t.TempDir())
	wide := addPhotos(t, c, photoJPEG(t, 1600, 1000), 1)[0]
	four := addPhotos(t, c, photoJPEG(t, 1600, 1200), 1)[0]
	turned := func(it *mediaItem) *View {
		v := photoViewer(it)
		v.S.Body[0].Turn = 1
		return v
	}
	for _, tc := range []struct {
		dev  string
		view *View
		key  string
		w, h int
	}{
		{"bar-t9", photoViewer(wide), wide.ID + "@456x285", 456, 285},
		{"bar-t9", photoViewer(four), four.ID + "@456x342", 456, 342},
		{"bar-t9", turned(four), four.ID + "@276x368/1", 276, 368},
		{"bar-qwerty", photoViewer(wide), wide.ID + "@405x253", 405, 253},
		{"communicator", photoViewer(wide), wide.ID + "@286x179", 286, 179},
		{"bar-t9:1080x2180@4.5", photoViewer(wide), wide.ID + "@1026x641", 1026, 641},
	} {
		photoPanel(t, c, tc.dev, false)
		img := imageOf(t, settledPhoto(c, showing(c, tc.view)))
		if want := "photo:" + tc.key; img == nil || img.Surface != want || img.Seq == 0 || img.RGB != "" || img.W != tc.w || img.H != tc.h {
			t.Fatalf("%s: the photo shown alone is %+v, want %d×%d in surface %s", tc.dev, img, tc.w, tc.h, want)
		} else if handedFile(c, want) == nil {
			t.Fatalf("%s: the renderer gets no shared memory for %s", tc.dev, want)
		}
	}

	inline := func(what string, img *FrameImage) {
		t.Helper()
		if img == nil || img.Surface != "" || img.RGB == "" || img.W != 240 || img.H != 180 {
			t.Fatalf("%s: %+v, want 240×180 in the frame", what, img)
		}
	}
	photoPanel(t, c, "communicator", false)
	inline("a 4:3 photo on communicator", imageOf(t, settledPhoto(c, showing(c, photoViewer(four)))))
	photoPanel(t, c, "bar-t9", false)
	_ = c.onLoop(func() error { c.renderer = &RendererInfo{Features: []string{"patch"}}; return nil })
	inline("a renderer without surfaces", imageOf(t, settledPhoto(c, showing(c, photoViewer(four)))))
}

// On phone-paint (built here: make paint; skipped without it), the album
// viewer's photo keeps its own pixels on each form factor: stripes as
// wide as the page's body is on the panel, a pixel each (three on
// communicator, whose body starts between two panel pixels), are on the
// screen as stripes, not the purple of their average. Before, the photo
// came at 240 and was scaled up into its place, the stripes gone.
func TestLonePhotoPainted(t *testing.T) {
	paint := prebuilt.Paint(t)
	const h = 120
	for _, tc := range []struct {
		dev     string
		w, wide int
	}{{"bar-t9", 456, 1}, {"bar-qwerty", 616, 1}, {"communicator", 780, 3}} {
		dev, _ := DeviceByID(tc.dev)
		c, g, snaps := paintCore(t, paint, dev)
		it, err := c.media.add(stripesPNG(tc.w, h, tc.wide), "stripes", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		addedThumbsMade(t, c.media)
		c.sys.stack = append(c.sys.stack[:1], photoViewer(it))
		c.Render()
		if err := g.Snap("photo"); err != nil {
			t.Fatal(err)
		}
		img, err := readPNG(filepath.Join(snaps, "photo.png"))
		if err != nil {
			t.Fatal(err)
		}
		pure, mixed := 0, 0
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				r, g, bl, _ := img.At(x, y).RGBA()
				px := color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(bl >> 8), A: 255}
				switch {
				case nearRGB(px, pictureTop, 12) || nearRGB(px, pictureBottom, 12):
					pure++
				case px.G < 70 && px.R > 60 && px.B > 60:
					mixed++
				}
			}
		}
		if pure+mixed < tc.w*h*9/10 || pure < tc.w*h/2 {
			t.Fatalf("%s: of the %d×%d stripes %d pixels are red or blue on the screen, %d between", tc.dev, tc.w, h, pure, mixed)
		}
		t.Logf("%s: of the %d×%d stripes %d pixels are red or blue on the screen, %d between", tc.dev, tc.w, h, pure, mixed)
	}
}

// A photo's copy goes with the first frame that does not show it: the
// photo flipped past, the viewer closed. The renderer gets its shared
// memory no more and the Shell's is closed.
func TestLonePhotoGoesWithTheViewer(t *testing.T) {
	c := loopCore(t, t.TempDir())
	its := addPhotos(t, c, photoJPEG(t, 1600, 1000), 2)
	photoPanel(t, c, "bar-t9", false)
	key := func(it *mediaItem) string { return "photo:" + it.ID + "@456x285" }
	if img := imageOf(t, settledPhoto(c, showing(c, photoViewer(its[0])))); img == nil || img.Surface != key(its[0]) {
		t.Fatalf("the photo shown: %+v, want surface %s", img, key(its[0]))
	}
	first := handedFile(c, key(its[0]))
	if first == nil {
		t.Fatal("no shared memory for the photo shown")
	}
	if img := imageOf(t, settledPhoto(c, showing(c, photoViewer(its[1])))); img == nil || img.Surface != key(its[1]) {
		t.Fatalf("the photo flipped to: %+v, want surface %s", img, key(its[1]))
	}
	if !closedFile(first) || handedFile(c, key(its[0])) != nil {
		t.Fatalf("the copy of the photo flipped past: closed %v, still handed out %v", closedFile(first), handedFile(c, key(its[0])) != nil)
	}
	second := handedFile(c, key(its[1]))
	frameNow(c, func() { c.sys.stack = c.sys.stack[:1] })
	if second == nil || !closedFile(second) || handedFile(c, key(its[1])) != nil {
		t.Fatalf("the viewer closed: its copy %v, closed %v", second != nil, second != nil && closedFile(second))
	}
}

// On a renderer that drags the photos beside the one shown (FrameSide),
// those beside come from copies of their place too where the copies of
// the three fit ui.ImageBytesMax (the QCM6490's panels: about 1.4 MB): a
// photo flipped to is drawn from its copy at once, and the copy of the
// one no longer beside goes. Where they would not fit (the OnePlus 6T:
// three of 1026×1362 are 12 MB) those beside are drawn at 240 while they
// move, and the one flipped to gets its copy once it is shown, its 240
// picture drawn until then. The copies a frame names stay within
// ui.ImageBytesMax. Before, the photos beside were at 240 everywhere.
func TestLonePhotosBeside(t *testing.T) {
	for _, tc := range []struct {
		dev    string
		w, h   int
		beside bool
	}{
		{"bar-t9", 456, 285, true},
		{"bar-qwerty", 405, 253, true},
		{"bar-t9:1080x2180@4.5", 1026, 641, false},
	} {
		c := loopCore(t, t.TempDir())
		its := addPhotos(t, c, photoJPEG(t, 1600, 1000), 4)
		photoPanel(t, c, tc.dev, true)
		key := func(i int) string { return fmt.Sprintf("photo:%s@%dx%d", its[(i%4+4)%4].ID, tc.w, tc.h) }
		check := func(i int, f *Frame) {
			t.Helper()
			if img := imageOf(t, f); img == nil || img.Surface != key(i) || img.W != tc.w || img.H != tc.h {
				t.Fatalf("%s: photo %d shown as %+v, want surface %s", tc.dev, i, img, key(i))
			}
			if f.Drag == nil || f.Drag.Side == nil || f.Drag.Side.Prev == nil || f.Drag.Side.Next == nil {
				t.Fatalf("%s: photo %d, no photos beside: %+v", tc.dev, i, f.Drag)
			}
			for k, img := range map[int]*FrameImage{i - 1: f.Drag.Side.Prev, i + 1: f.Drag.Side.Next} {
				switch {
				case tc.beside && (img.Surface != key(k) || img.W != tc.w || img.H != tc.h):
					t.Fatalf("%s: photo %d beside as %+v, want surface %s", tc.dev, k, img, key(k))
				case !tc.beside && (img.Surface != "" || img.RGB == "" || img.W != 240 || img.H != 150):
					t.Fatalf("%s: photo %d beside as %+v, want 240×150 in the frame", tc.dev, k, img)
				}
			}
			if n, bytes := framedCopies(f); bytes > ui.ImageBytesMax {
				t.Fatalf("%s: photo %d, the frame names %d copies of %d kB, past %d kB", tc.dev, i, n, bytes>>10, ui.ImageBytesMax>>10)
			} else if i == 0 {
				t.Logf("%s: the photo shown %d×%d, %d copies named of %d kB (of %d kB)", tc.dev, tc.w, tc.h, n, bytes>>10, ui.ImageBytesMax>>10)
			}
		}
		check(0, settledPhoto(c, showing(c, photoPage(its, 0))))
		gone := handedFile(c, key(-1))
		f := frameNow(c, showing(c, photoPage(its, 1)))
		img := imageOf(t, f)
		switch {
		case tc.beside && (img == nil || img.Surface != key(1)):
			t.Fatalf("%s: the photo flipped to, at once: %+v, want its copy %s", tc.dev, img, key(1))
		case !tc.beside && (img == nil || img.Surface != "" || img.RGB == "" || img.W != 240):
			t.Fatalf("%s: the photo flipped to, at once: %+v, want its 240 picture", tc.dev, img)
		}
		if tc.beside && (gone == nil || !closedFile(gone)) {
			t.Fatalf("%s: the copy of the photo no longer beside is not closed (%v)", tc.dev, gone != nil)
		}
		check(1, settledPhoto(c, nil))
		check(2, settledPhoto(c, showing(c, photoPage(its, 2))))
	}
}

// The photo shown is decoded once for its copy and its other pictures
// (the text screen's), whichever the decoder makes first.
func TestLonePhotoDecodedOnce(t *testing.T) {
	c := loopCore(t, t.TempDir())
	it := addPhotos(t, c, photoJPEG(t, 1600, 1000), 1)[0]
	photoPanel(t, c, "bar-t9", false)
	held := holdDecodes(c)
	frameNow(c, showing(c, photoViewer(it)))
	held.let()
	settlePhotos(c)
	if img := imageOf(t, frameNow(c, nil)); img == nil || img.Surface != "photo:"+it.ID+"@456x285" {
		t.Fatalf("the photo shown: %+v", img)
	}
	if got := held.decoded(); len(got) != 1 {
		t.Errorf("decoded %d times (%q); want once", len(got), got)
	}
}

// A picture put for a page whose only image node shows it beside more
// keeps its bytes (in the app's ui.ImageBytesMax) until an edit leaves the
// page showing it alone: its lone copy is made from them then, in place
// of them. Before, it stayed at ui.ImageSide. A picture put that has room
// only without those bytes is kept, as before, and they go.
func TestLonePictureEditedDown(t *testing.T) {
	c, a, _ := pictureCore(t)
	onPanel(t, c, "bar-t9")
	pic := picturePNG(1600, 1000)
	small := imagePixelBytes * ui.ImageSide * 150
	lone := small + lonePixelBytes*456*285
	page := ui.Screen{ID: "view.big", Title: "Photo", Body: []ui.Node{{Kind: ui.KindImage, Src: ui.ImagePrefix + "big", Rows: 14}, {Kind: ui.KindText, Text: "At noon"}}}
	c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: &page})
	if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "big", Screen: "view.big"}, memPicture(t, pic)); r.err != nil {
		t.Fatal(r.err)
	}
	if a.images.bytes != small+len(pic) {
		t.Fatalf("put for a page with more: %d bytes, want %d of pixels and its %d bytes", a.images.bytes, small, len(pic))
	}
	if img := frameBody(t, c)[0].Image; img == nil || img.Surface != "" || img.W != ui.ImageSide {
		t.Fatalf("on a page with more: %+v", img)
	}
	c.appMsg(a, ui.Msg{T: ui.MsgUpdate, Screen: lonePage("big")})
	want := "picture:com.test.a/big"
	var img *FrameImage
	for end := time.Now().Add(30 * time.Second); ; {
		select {
		case fn := <-c.ev:
			fn()
		case <-time.After(10 * time.Millisecond):
		}
		if img = frameBody(t, c)[0].Image; img != nil && img.Surface == want || time.Now().After(end) {
			break
		}
	}
	if img == nil || img.Surface != want || img.W != 456 || img.H != 285 || a.images.bytes != lone {
		t.Fatalf("edited down to the picture: %+v, %d bytes; want %d×%d in surface %s, %d bytes", img, a.images.bytes, 456, 285, want, lone)
	}

	c, a, _ = pictureCore(t)
	onPanel(t, c, "bar-t9")
	c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: &page})
	if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "big", Screen: "view.big"}, memPicture(t, pic)); r.err != nil || a.images.bytes != small+len(pic) {
		t.Fatalf("put for a page with more: %v, %d bytes", r.err, a.images.bytes)
	}
	full := imagePixelBytes * ui.ImageSide * ui.ImageSide
	for i := range 20 {
		if r := putPicture(t, c, a, ui.ImagePutArgs{ID: fmt.Sprint("p", i)}, memPicture(t, picturePNG(ui.ImageSide, ui.ImageSide))); r.err != nil {
			t.Fatalf("picture %d: %v", i, r.err)
		}
	}
	h := (ui.ImageBytesMax - small - 20*full) / (imagePixelBytes * ui.ImageSide)
	if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "last"}, memPicture(t, picturePNG(ui.ImageSide, h))); r.err != nil || a.images.bytes != small+20*full+imagePixelBytes*ui.ImageSide*h {
		t.Fatalf("a picture with room only without the bytes kept: %v, %d bytes", r.err, a.images.bytes)
	}
}
