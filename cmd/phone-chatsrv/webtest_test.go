package main

import (
	"bytes"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The web test's pages are there, the image has the colour the device test
// looks for, and the crash page is the first page under the debug run's
// marker.
func TestWebTestPages(t *testing.T) {
	mux := http.NewServeMux()
	webTest(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	get := func(path string) (string, string) {
		res, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
		return string(body), res.Header.Get("Content-Type")
	}
	page, _ := get("/web-test/")
	if !strings.Contains(page, "#e91e63") || !strings.Contains(page, `href="/web-test/form/"`) {
		t.Errorf("/web-test/ lacks its colour or its link:\n%s", page)
	}
	if crash, _ := get("/web-test/kario-debug-crash/"); crash != page {
		t.Error("the crash page is not the first page")
	}
	form, _ := get("/web-test/form/")
	for _, want := range []string{"<form", "<input name=\"q\"", "<select", "type=\"checkbox\"", "<button", `src="/web-test/image.png"`} {
		if !strings.Contains(form, want) {
			t.Errorf("/web-test/form/ lacks %s", want)
		}
	}
	raw, kind := get("/web-test/image.png")
	if kind != "image/png" {
		t.Errorf("image.png is %s", kind)
	}
	img, err := png.Decode(bytes.NewReader([]byte(raw)))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := img.At(24, 72).RGBA()
	if got := [3]uint8{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)}; got != webTestColours.image {
		t.Errorf("the image's lower left square is %x, want %x", got, webTestColours.image)
	}
	if res, err := http.Get(ts.URL + "/web-test/nothing"); err == nil {
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("/web-test/nothing: %d, want 404", res.StatusCode)
		}
	}
}
