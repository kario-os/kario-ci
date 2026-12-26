package formatpage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dop251/goja"

	"github.com/kario-os/kario/media/codecs"
	"github.com/kario-os/kario/media/testmedia"
)

// The page has each clip of the manifest with what the image must do
// with it: everything plays where the image decodes every codec; without
// the patented ones a clip of a patented picture (or of patented sound
// alone) must not, and a royalty-free picture with patented sound may do
// either; the MIDI clip, which the web view does not play, is not on it
// (before 2026-12-21 there was none). Then the AVIF test photo, which
// must show with or without the patented codecs, its size, quarter points
// and their colours on the page; the HEIC ones, which WebKit does not
// show, are not on it (before 2026-12-22 no photo was). ?only= keeps the
// clips and photos whose name has its text. The clips are served by their
// type and in byte ranges, those of the manifest only, the photos by
// theirs; the page's lines are logged.
func TestHandler(t *testing.T) {
	dir := t.TempDir()
	names := []string{"h264-aac.mp4", "vp9-aac.mp4", "vp9-opus.webm", "aac-lc.m4a", "opus.opus", "midi.mid"}
	var clips []testmedia.Clip
	for _, c := range testmedia.Clips() {
		if slices.Contains(names, c.Name) {
			clips = append(clips, c)
			if err := os.WriteFile(filepath.Join(dir, c.Name), []byte("clip "+c.Name), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(clips) != len(names) {
		t.Fatalf("testmedia has %d of the clips %q", len(clips), names)
	}
	raw, _ := json.Marshal(clips)
	if err := os.WriteFile(filepath.Join(dir, testmedia.Manifest), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.webm"), []byte("not a clip"), 0o644); err != nil {
		t.Fatal(err)
	}
	var logged []string
	h := Handler(dir, func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) })
	do := func(method, path, body, ranges string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if ranges != "" {
			req.Header.Set("Range", ranges)
		}
		h.ServeHTTP(rec, req)
		return rec
	}
	var avif *picture
	wants := func(path string) map[string]string {
		page := do("GET", path, "", "")
		if page.Code != http.StatusOK || page.Header().Get("Content-Type") != "text/html; charset=utf-8" {
			t.Fatalf("the page: %d %s", page.Code, page.Header().Get("Content-Type"))
		}
		m := regexp.MustCompile(`const clips = (\[.*?\]), LIMIT`).FindStringSubmatch(page.Body.String())
		if m == nil {
			t.Fatalf("the page has no clips:\n%s", page.Body.String())
		}
		var list []entry
		if err := json.Unmarshal([]byte(m[1]), &list); err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		video := map[string]bool{"h264-aac.mp4": true, "vp9-aac.mp4": true, "vp9-opus.webm": true}
		for _, e := range list {
			out[e.Name] = e.Want
			if e.Video != video[e.Name] {
				t.Errorf("%s: video %v", e.Name, e.Video)
			}
			if (e.Picture != nil) != (e.Name == "photo.avif") {
				t.Errorf("%s: picture %+v", e.Name, e.Picture)
			}
			if e.Picture != nil {
				avif = e.Picture
			}
		}
		return out
	}
	all := wants("/")
	for name, want := range all {
		if want != "play" && (name != "photo.avif" || want != "show") {
			t.Errorf("every codec: %s: %s", name, want)
		}
	}
	if _, ok := all["midi.mid"]; ok || all["photo.avif"] == "" || len(all) != len(names) {
		t.Errorf("the page has %v, want all but the MIDI clip, and photo.avif", all)
	}
	want := picture{W: 160, H: 120, Points: [4][2]int{{40, 30}, {120, 30}, {120, 90}, {40, 90}},
		Corners: [4]testmedia.RGB{testmedia.Red, testmedia.Green, testmedia.Blue, testmedia.White}, Slack: 48}
	if avif == nil || *avif != want {
		t.Errorf("photo.avif on the page: %+v, want %+v", avif, want)
	}
	if got := wants("/?only=vp9"); len(got) != 2 || got["vp9-aac.mp4"] == "" || got["vp9-opus.webm"] == "" {
		t.Errorf("?only=vp9: %v", got)
	}
	if got := wants("/?only=avif"); len(got) != 1 || got["photo.avif"] != "show" {
		t.Errorf("?only=avif: %v", got)
	}
	undo := codecs.Pretend(nil)
	got := wants("/")
	undo()
	for name, want := range map[string]string{"h264-aac.mp4": "refuse", "vp9-aac.mp4": "either", "vp9-opus.webm": "play", "aac-lc.m4a": "refuse", "opus.opus": "play",
		"photo.avif": "show"} {
		if got[name] != want {
			t.Errorf("royalty-free: %s: %q, want %q", name, got[name], want)
		}
	}
	file, _ := testmedia.PictureFile("photo.avif")
	photo := do("GET", "/picture/photo.avif", "", "")
	if photo.Code != http.StatusOK || photo.Header().Get("Content-Type") != "image/avif" || !bytes.Equal(photo.Body.Bytes(), file) {
		t.Errorf("photo.avif: %d %s, %d bytes of %d", photo.Code, photo.Header().Get("Content-Type"), photo.Body.Len(), len(file))
	}
	if part := do("GET", "/picture/photo.avif", "", "bytes=4-7"); part.Code != http.StatusPartialContent || part.Body.String() != "ftyp" {
		t.Errorf("photo.avif's bytes 4-7: %d %q", part.Code, part.Body.String())
	}
	for _, path := range []string{"/picture/other.avif", "/picture/..%2Fpictures.go", "/picture/"} {
		if rec := do("GET", path, "", ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
	clip := do("GET", "/clip/vp9-opus.webm", "", "")
	if clip.Code != http.StatusOK || clip.Header().Get("Content-Type") != "video/webm" || clip.Body.String() != "clip vp9-opus.webm" {
		t.Errorf("a clip: %d %s %q", clip.Code, clip.Header().Get("Content-Type"), clip.Body.String())
	}
	if part := do("GET", "/clip/vp9-opus.webm", "", "bytes=5-7"); part.Code != http.StatusPartialContent || part.Body.String() != "vp9" {
		t.Errorf("a clip's bytes 5-7: %d %q", part.Code, part.Body.String())
	}
	for _, path := range []string{"/clip/other.webm", "/clip/manifest.json"} {
		if rec := do("GET", path, "", ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
	if rec := do("GET", "/clip/..%2Fmanifest.json", "", ""); rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), `"name"`) {
		t.Errorf("a path out of the clips: %d %q", rec.Code, rec.Body.String())
	}
	if rec := do("POST", "/result", "vp9-opus.webm: played\nmore", ""); rec.Code != http.StatusNoContent ||
		!slices.Equal(logged, []string{"web-test formats: vp9-opus.webm: played more"}) {
		t.Errorf("a result: %d, logged %q", rec.Code, logged)
	}
	h = Handler(filepath.Join(dir, "none"), t.Logf)
	if rec := do("GET", "/", "", ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "no test media") {
		t.Errorf("without test media: %d %q", rec.Code, rec.Body.String())
	}
}

// standIn is the little of a browser the page's photos use, in goja: its
// timers run in their order at run(); an img decodes as outcome says (load
// or not, its natural size, its pixels by at), and a canvas reads them.
const standIn = `
const timers = [], posted = [], elements = {};
let now = 0, seq = 0;
function setTimeout(fn, ms) { timers.push({id: ++seq, at: now + (ms || 0), fn}); return seq; }
function clearTimeout(id) { const k = timers.findIndex(t => t.id == id); if (k >= 0) timers.splice(k, 1); }
function fetch(url, opts) { posted.push(opts.body); return Promise.resolve(); }
function makeCanvas() {
  return {getContext: () => ({drawImage(e) { this.img = e }, getImageData(x, y) { return {data: this.img.pixel(x, y)} }})};
}
const document = {title: "",
  getElementById: id => elements[id] || (elements[id] = {kids: [], append(e) { this.kids.push(e) }}),
  createElement: tag => tag == "canvas" ? makeCanvas() : {tag, remove() {}}};
class Image {
  constructor() { this.on = {} }
  addEventListener(type, fn) { this.on[type] = fn }
  remove() {}
  set src(url) { this.url = url; setTimeout(() => decode(this), 10) }
}
function decode(e) {
  if (!outcome.load) return e.on.error();
  e.naturalWidth = outcome.w;
  e.naturalHeight = outcome.h;
  e.pixel = (x, y) => outcome.at(x, y);
  e.on.load();
}
function run() {
  while (timers.length) {
    timers.sort((a, b) => a.at - b.at || a.id - b.id);
    const t = timers.shift();
    now = t.at;
    t.fn();
  }
}`

// The page's script judges a photo: one that loads at its size with its
// corners' colours shows; one the web view does not decode (an image
// without WebKit's avif), one of another size and one blank are wrong,
// and the title says which and how.
func TestPagePictures(t *testing.T) {
	p, _ := testmedia.PictureByName("photo.avif")
	_, script, _ := strings.Cut(Page(nil, []testmedia.Picture{p}), "<script>")
	script, _, _ = strings.Cut(script, "</script>")
	rgb := func(c testmedia.RGB) []int { return []int{int(c[0]), int(c[1]), int(c[2]), 255} }
	// corners is a 160 × 120 picture of four colours, clockwise from its
	// top left.
	corners := func(tl, tr, br, bl testmedia.RGB) func(x, y int) []int {
		return func(x, y int) []int {
			switch {
			case y < 60 && x < 80:
				return rgb(tl)
			case y < 60:
				return rgb(tr)
			case x >= 80:
				return rgb(br)
			}
			return rgb(bl)
		}
	}
	red, green, blue, white := testmedia.Red, testmedia.Green, testmedia.Blue, testmedia.White
	for _, c := range []struct {
		name  string
		load  bool
		w, h  int
		at    func(x, y int) []int
		title string
		line  string
	}{
		{"shown", true, 160, 120, corners(red, green, blue, white), "Formats: all 1 as expected", "photo.avif: shown"},
		{"near enough", true, 160, 120, func(x, y int) []int {
			px := corners(red, green, blue, white)(x, y)
			return []int{max(px[0]-40, 0), min(px[1]+40, 255), px[2], 255}
		}, "Formats: all 1 as expected", "photo.avif: shown"},
		{"not decoded", false, 0, 0, nil, "Formats: 1 wrong: photo.avif not shown", "photo.avif: not shown, want show"},
		{"no size", true, 0, 0, nil, "Formats: 1 wrong: photo.avif shown 0 x 0, not 160 x 120",
			"photo.avif: shown 0 x 0, not 160 x 120, want show"},
		{"blank", true, 160, 120, corners(white, white, white, white), "Formats: 1 wrong: photo.avif wrong colours (40, 30) is 255 255 255, not 230 20 20; ",
			"photo.avif: wrong colours (40, 30) is 255 255 255, not 230 20 20; (120, 30) is 255 255 255, not 20 200 20; (120, 90) is 255 255 255, not 20 20 230, want show"},
		{"turned", true, 160, 120, corners(white, red, green, blue), "Formats: 1 wrong: photo.avif wrong colours (40, 30) is 255 255 255, not 230 20 20; ",
			"photo.avif: wrong colours (40, 30) is 255 255 255, not 230 20 20; (120, 30) is 230 20 20, not 20 200 20; " +
				"(120, 90) is 20 200 20, not 20 20 230; (40, 90) is 20 20 230, not 255 255 255, want show"},
	} {
		t.Run(c.name, func(t *testing.T) {
			vm := goja.New()
			if err := vm.Set("outcome", map[string]any{"load": c.load, "w": c.w, "h": c.h, "at": c.at}); err != nil {
				t.Fatal(err)
			}
			for _, js := range []string{standIn, script, "run()"} {
				if _, err := vm.RunString(js); err != nil {
					t.Fatal(err)
				}
			}
			title := vm.Get("document").ToObject(vm).Get("title").String()
			var posted []string
			if err := vm.ExportTo(vm.Get("posted"), &posted); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(title, c.title) || !slices.Equal(posted, []string{c.line}) {
				t.Errorf("title %q, posted %q; want %q…, [%q]", title, posted, c.title, c.line)
			}
		})
	}
}
