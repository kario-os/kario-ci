package shell

import (
	"errors"
	"image"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/kario-os/kario/media/codecs"
	"github.com/kario-os/kario/ui"
)

// The steps photo-sample and photo-shown, the computer's FFmpeg as
// phone-mediad: the HEIC grid and the AVIF are taken at their upright
// size and their thumbnail and full view show the four corners; the
// damaged HEIC is refused and the album keeps its photos. Where the image
// does not decode HEVC, a HEIC taken and not shown passes and one shown
// fails; where it says it does and phone-mediad cannot, the step fails,
// as the selftest does on an image without the decoders.
func TestPhotoSteps(t *testing.T) {
	if !alone(t) {
		return
	}
	list, err := exec.Command("ffmpeg", "-hide_banner", "-decoders").Output()
	for _, d := range []string{"hevc", "libdav1d"} {
		if err != nil || !strings.Contains(string(list), " "+d+" ") {
			t.Skipf("this computer's ffmpeg does not decode %s (%v)", d, err)
		}
	}
	c := snapCore(t)
	remote := func(d pictureDecoder) {
		c.media.fails.mu.Lock()
		c.media.fails.remote = d
		c.media.fails.mu.Unlock()
	}
	remote(decodeLikeMediad)
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	step := func(cmd, arg string) error {
		t.Helper()
		out.Reset()
		return r.step(cmd, arg)
	}
	show := func(name string, full bool) {
		t.Helper()
		var it *mediaItem
		for _, x := range c.media.items {
			if x.Name == name {
				it = x
			}
		}
		if it == nil {
			t.Fatalf("no photo %q in the album", name)
		}
		id := it.ui().ID
		n := ui.Node{Kind: ui.KindItem, Style: ui.StyleTile, ID: id, Title: name, Src: id}
		if full {
			n = ui.Node{Kind: ui.KindImage, Src: id, Rows: 14}
		}
		c.sys.stack = append(c.sys.stack, newView(ui.Screen{Title: name, Body: []ui.Node{n}}))
	}

	for _, s := range []string{"grid.heic HEIC grid", "photo.avif AVIF photo"} {
		if err := step("photo-sample", s); err != nil {
			t.Fatalf("photo-sample %s: %v", s, err)
		}
	}
	n := len(c.media.items)
	if err := step("photo-sample", "damaged.heic damaged"); err != nil || len(c.media.items) != n ||
		!strings.HasPrefix(out.String(), "PHONE-PHOTOS: damaged.heic: refused (") {
		t.Errorf("photo-sample damaged.heic: %v, %d photos of %d, %q", err, len(c.media.items), n, out.String())
	}
	for _, tc := range []struct{ file, name string }{{"grid.heic", "HEIC grid"}, {"photo.avif", "AVIF photo"}} {
		for _, full := range []bool{false, true} {
			show(tc.name, full)
			want := "PHONE-PHOTOS: " + tc.file + ": thumbnail "
			if full {
				want = "PHONE-PHOTOS: " + tc.file + ": full view "
			}
			if err := step("photo-shown", tc.file+" "+tc.name); err != nil || !strings.HasPrefix(out.String(), want) {
				t.Errorf("photo-shown %s (full %v): %v, %q", tc.file, full, err, out.String())
			}
		}
	}
	if err := step("photo-shown", "damaged.heic damaged"); err == nil {
		t.Error("photo-shown damaged.heic passed")
	}

	noHEVC := codecs.Pretend([]string{"h264", "aac"})
	show("HEIC grid", true)
	if err := step("photo-shown", "grid.heic HEIC grid"); err == nil || !strings.Contains(err.Error(), "though the image does not decode hevc") {
		t.Errorf("a HEIC shown on an image without HEVC: %v", err)
	}
	remote(func(*os.File, int, int) (image.Image, error) { return nil, errors.New("no hevc decoder") })
	for _, name := range []string{"HEIC without HEVC", "HEIC undecoded"} {
		if err := step("photo-sample", "grid.heic "+name); err != nil {
			t.Fatalf("photo-sample %s: %v", name, err)
		}
	}
	show("HEIC without HEVC", false)
	if err := step("photo-shown", "grid.heic HEIC without HEVC"); err != nil ||
		!strings.HasPrefix(out.String(), "PHONE-PHOTOS: grid.heic: thumbnail not shown, the image does not decode hevc (") {
		t.Errorf("an undecoded HEIC on an image without HEVC: %v, %q", err, out.String())
	}
	noHEVC()

	defer func(ms int) { photoShownWait = ms }(photoShownWait)
	photoShownWait = 1500
	show("HEIC undecoded", true)
	if err := step("photo-shown", "grid.heic HEIC undecoded"); err == nil || !strings.Contains(err.Error(), "full view not shown in") {
		t.Errorf("an undecoded HEIC on an image that says it decodes HEVC: %v", err)
	}
}
