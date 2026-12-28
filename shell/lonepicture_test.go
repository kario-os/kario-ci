package shell

import (
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/ui"
)

// closedSurface: s's memfd is closed in the Shell.
func closedSurface(s *media.Surface) bool {
	_, err := s.File().Stat()
	return errors.Is(err, os.ErrClosed)
}

// A lone copy counts in the app's ui.ImageBytesMax with its picture: 3
// bytes a pixel of it (its RGB in shared memory, which no frame carries)
// beside the 7 of the picture's ui.ImageSide pixels. Where the app's
// pictures have no room for it the picture is kept without it, as before
// (an app is refused nothing it was given before); where they have no
// room for the picture either, or ui.ImagesMax are kept, the put is
// refused as any. Its shared memory goes with the picture (put again, let
// go, its page gone, the app ended), and a background app's goes when
// memory is short, its picture drawn from its ui.ImageSide pixels.
func TestLonePictureBudget(t *testing.T) {
	c, a, b := pictureCore(t)
	onPanel(t, c, "bar-t9")
	pic := picturePNG(1600, 1000)
	small := imagePixelBytes * ui.ImageSide * 150
	lone := small + lonePixelBytes*456*285
	put := func(x *App, id string) (*appImage, error) {
		t.Helper()
		c.appMsg(x, ui.Msg{T: ui.MsgPush, Screen: lonePage(id)})
		r := putPicture(t, c, x, ui.ImagePutArgs{ID: id, Screen: "view." + id}, memPicture(t, pic))
		return x.images.byID[id], r.err
	}
	p, err := put(a, "big")
	if err != nil || p == nil || p.lone == nil || p.cost() != lone || a.images.bytes != lone {
		t.Fatalf("kept %+v, %d bytes (%v), want %d", p, a.images.bytes, err, lone)
	}
	first := p.lone
	if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "big", Screen: "view.big"}, memPicture(t, pic)); r.err != nil || !closedSurface(first) || a.images.bytes != lone {
		t.Fatalf("put again: %v, the first copy closed %v, %d bytes", r.err, closedSurface(first), a.images.bytes)
	}
	second := a.images.byID["big"].lone
	var d answer
	c.dropImage(a, req(ui.CapImageDrop, ui.ImageDropArgs{ID: "big"}), d.reply)
	if d.err != nil || !closedSurface(second) || a.images.bytes != 0 {
		t.Fatalf("let go: %v, its copy closed %v, %d bytes", d.err, closedSurface(second), a.images.bytes)
	}
	if p, err = put(a, "gone"); err != nil || p.lone == nil {
		t.Fatalf("for page view.gone: %+v %v", p, err)
	}
	gone := p.lone
	c.appMsg(a, ui.Msg{T: ui.MsgPop})
	if !closedSurface(gone) || a.images.byID["gone"] != nil || a.images.bytes != 0 {
		t.Fatalf("its page gone: copy closed %v, %d bytes kept", closedSurface(gone), a.images.bytes)
	}

	// Twenty pictures of ui.ImageSide square leave room for the picture,
	// not for its lone copy; with it, room for neither.
	full := picturePNG(ui.ImageSide, ui.ImageSide)
	for i := range 20 {
		if r := putPicture(t, c, a, ui.ImagePutArgs{ID: fmt.Sprint("p", i)}, memPicture(t, full)); r.err != nil {
			t.Fatalf("picture %d: %v", i, r.err)
		}
	}
	if p, err := put(a, "tight"); err != nil || p.lone != nil || p.cost() != small || a.images.bytes > ui.ImageBytesMax {
		t.Fatalf("no room for the lone copy: %+v %v (%d bytes)", p, err, a.images.bytes)
	}
	if img := frameBody(t, c)[0].Image; img == nil || img.Surface != "" || img.W != ui.ImageSide {
		t.Fatalf("kept without its lone copy, drawn as %+v", img)
	}
	if _, err := put(a, "over"); err == nil || !strings.HasPrefix(err.Error(), "the pictures would take") || a.images.bytes > ui.ImageBytesMax {
		t.Fatalf("past %d KB: %v (%d bytes)", ui.ImageBytesMax>>10, err, a.images.bytes)
	}
	c.appExited(a, nil)
	if len(a.images.byID) != 0 || a.images.bytes != 0 {
		t.Fatalf("an ended app keeps %d pictures", len(a.images.byID))
	}

	c, a, _ = pictureCore(t)
	onPanel(t, c, "bar-t9")
	tiny := picturePNG(2, 2)
	for i := range ui.ImagesMax {
		if r := putPicture(t, c, a, ui.ImagePutArgs{ID: fmt.Sprint("p", i)}, memPicture(t, tiny)); r.err != nil {
			t.Fatalf("picture %d: %v", i, r.err)
		}
	}
	if _, err := put(a, "many"); err == nil || !strings.HasPrefix(err.Error(), fmt.Sprintf("too many pictures: %d at most", ui.ImagesMax)) {
		t.Fatalf("picture %d: %v", ui.ImagesMax+1, err)
	}

	c, a, b = pictureCore(t)
	onPanel(t, c, "bar-t9")
	front, err := put(a, "front")
	if err != nil {
		t.Fatal(err)
	}
	back, err := put(b, "back")
	if err != nil || back.lone == nil {
		t.Fatalf("a background app's: %+v %v", back, err)
	}
	copyOf := back.lone
	if n := c.dropLonePictures(); n != lone-small || !closedSurface(copyOf) || back.lone != nil || b.images.bytes != small || front.lone == nil || a.images.bytes != lone {
		t.Fatalf("short of memory: freed %d of %d, the app in front kept %v (%d bytes), the other %d bytes", n, lone-small, front.lone != nil, a.images.bytes, b.images.bytes)
	}
	c.fg = b
	if img := frameBody(t, c)[0].Image; img == nil || img.Surface != "" || img.W != ui.ImageSide {
		t.Fatalf("the background app's picture back in front: %+v", img)
	}
}

// procKB is the line of /proc/self/status named field, in kB.
func procKB(t *testing.T, field string) int {
	t.Helper()
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(raw), "\n") {
		if v, ok := strings.CutPrefix(l, field+":"); ok {
			n, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(v), " kB"))
			return n
		}
	}
	return 0
}

// What a picture shown alone costs the Shell on each form factor, the
// largest one: a picture of its place's shape, larger than the panel. Its
// lone copy is its place's panel pixels, 3 bytes each in shared memory,
// which is what the Shell's RSS grows by (RssShmem) and gives back when
// it goes; with the picture's ui.ImageSide pixels it stays within the
// app's ui.ImageBytesMax. Logged per form factor for the report.
func TestLonePictureMemory(t *testing.T) {
	if !alone(t) {
		return
	}
	for _, tc := range []struct {
		dev, name string
		w, h      int
	}{
		{"bar-t9", "bar-t9 (ref-t9, ref-flip inner) 480x640", 456, 368},
		{"bar-qwerty", "bar-qwerty (ref-qwerty, business QWERTY) 640x480", 616, 253},
		{"communicator", "communicator 800x352", 780, 179},
		{"bar-t9:1080x2180@4.5", "OnePlus 6T as its SKU draws it 1080x2180", 1026, 1362},
		{"bar-t9:1080x2340@4.5", "OnePlus 6T whole panel 1080x2340", 1026, 1477},
	} {
		c, a, _ := pictureCore(t)
		onPanel(t, c, tc.dev)
		pic := picturePNG(2*tc.w, 2*tc.h)
		c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: lonePage("big")})
		debug.FreeOSMemory()
		rss, shm := procKB(t, "VmRSS"), procKB(t, "RssShmem")
		if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "big", Screen: "view.big"}, memPicture(t, pic)); r.err != nil {
			t.Fatalf("%s: %v", tc.name, r.err)
		}
		debug.FreeOSMemory()
		rss2, shm2 := procKB(t, "VmRSS"), procKB(t, "RssShmem")
		p := a.images.byID["big"]
		if p == nil || p.lone == nil || p.lone.W != tc.w || p.lone.H != tc.h || a.images.bytes > ui.ImageBytesMax {
			t.Fatalf("%s: kept %+v (%d bytes)", tc.name, p, a.images.bytes)
		}
		copyKB, costKB := lonePixelBytes*tc.w*tc.h>>10, p.cost()>>10
		if shm2-shm < copyKB-8 {
			t.Errorf("%s: shared memory grew by %d kB, the copy is %d kB", tc.name, shm2-shm, copyKB)
		}
		var d answer
		c.dropImage(a, req(ui.CapImageDrop, ui.ImageDropArgs{ID: "big"}), d.reply)
		debug.FreeOSMemory()
		rss3, shm3 := procKB(t, "VmRSS"), procKB(t, "RssShmem")
		if shm3-shm > 8 {
			t.Errorf("%s: %d kB of shared memory kept after the picture went", tc.name, shm3-shm)
		}
		t.Logf("%s: lone copy %dx%d = %d kB in shared memory, the picture's %d of the app's %d kB; the Shell's RSS %d -> %d kB (+%d, shared +%d), %d kB once it went",
			tc.name, tc.w, tc.h, copyKB, costKB, ui.ImageBytesMax>>10, rss, rss2, rss2-rss, shm2-shm, rss3)
	}
}
