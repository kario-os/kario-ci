package smooth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Each video gets a page of its own playing it from /clip/, served with its
// type, after the other pages.
func TestVideos(t *testing.T) {
	dir := t.TempDir()
	webm, mp4 := filepath.Join(dir, "a b.webm"), filepath.Join(dir, "c.mp4")
	for _, f := range []string{webm, mp4} {
		if err := os.WriteFile(f, []byte("clip "+filepath.Base(f)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := Names(webm, mp4), append(slices.Clip(Pages), "video-a b", "video-c"); !slices.Equal(got, want) {
		t.Errorf("Names: %q, want %q", got, want)
	}
	if !slices.Equal(Names(), Pages) {
		t.Errorf("Names without videos: %q, want %q", Names(), Pages)
	}
	h := Handler(webm, mp4)
	get := func(path string) (int, string, string) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec.Code, rec.Body.String(), rec.Header().Get("Content-Type")
	}
	if _, index, _ := get("/"); !strings.Contains(index, "<a href=video-c>") || strings.Index(index, "<a href=anim>") > strings.Index(index, "<a href=video-c>") {
		t.Errorf("the index lacks the videos' pages after the others:\n%s", index)
	}
	if code, page, _ := get("/video-a%20b"); code != http.StatusOK || !strings.Contains(page, `src="clip/a%20b.webm"`) {
		t.Errorf("/video-a b: %d, not playing clip/a%%20b.webm", code)
	}
	for path, want := range map[string][2]string{"/clip/a%20b.webm": {"video/webm", "clip a b.webm"}, "/clip/c.mp4": {"video/mp4", "clip c.mp4"}} {
		if code, body, kind := get(path); code != http.StatusOK || kind != want[0] || body != want[1] {
			t.Errorf("%s: %d %s %q, want %s %q", path, code, kind, body, want[0], want[1])
		}
	}
	for _, path := range []string{"/video", "/video.file", "/clip/d.webm", "/a%20b.webm"} {
		if code, _, _ := get(path); code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", path, code)
		}
	}
}
