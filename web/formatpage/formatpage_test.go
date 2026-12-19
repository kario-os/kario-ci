package formatpage

import (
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

	"github.com/kario-os/kario/media/codecs"
	"github.com/kario-os/kario/media/testmedia"
)

// The page has each clip of the manifest with what the image must do
// with it: everything plays where the image decodes every codec; without
// the patented ones a clip of a patented picture (or of patented sound
// alone) must not, and a royalty-free picture with patented sound may do
// either. The clips are served by their type and in byte ranges, those
// of the manifest only; the page's lines are logged.
func TestHandler(t *testing.T) {
	dir := t.TempDir()
	names := []string{"h264-aac.mp4", "vp9-aac.mp4", "vp9-opus.webm", "aac-lc.m4a", "opus.opus"}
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
	wants := func() map[string]string {
		page := do("GET", "/", "", "")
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
		}
		return out
	}
	for name, want := range wants() {
		if want != "play" {
			t.Errorf("every codec: %s: %s", name, want)
		}
	}
	undo := codecs.Pretend(nil)
	got := wants()
	undo()
	for name, want := range map[string]string{"h264-aac.mp4": "refuse", "vp9-aac.mp4": "either", "vp9-opus.webm": "play", "aac-lc.m4a": "refuse", "opus.opus": "play"} {
		if got[name] != want {
			t.Errorf("royalty-free: %s: %q, want %q", name, got[name], want)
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
