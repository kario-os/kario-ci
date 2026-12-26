package main

import (
	"fmt"
	"image"
	"image/png"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

// The map page has what the selftest's cases press and read: the map that
// takes the keys itself, the search field, Where am I, the stops (the first
// where the simulated receiver is), and titles that fit the browser's title
// row.
func TestWebMapPage(t *testing.T) {
	mux := http.NewServeMux()
	webTest(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/web-test/map/", nil))
	page := rec.Body.String()
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("/web-test/map/: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, want := range []string{`<div id="map" tabindex="0" role="application" aria-label="Map">`,
		`<input id="q" type="search" placeholder="Search stops"`, `<button id="locate" type="button">Where am I</button>`,
		"navigator.geolocation.getCurrentPosition(", `map.addEventListener("keydown"`, `map.addEventListener("wheel"`,
		`"+=#".includes(e.key)`, `"-_*".includes(e.key)`, `img.src = "/web-test/map/tile/"`, "STEP = 64,",
		`"zh":"` + "\u524d\u95e8" + `","en":"Qianmen"`, `history.pushState({ card: i }, "")`,
		`navigator.permissions.query({ name: "geolocation" })`, `parent.postMessage({ said: said, may: may, where: where }, "*")`,
		`e.data === "locate") $("locate").click()`} {
		if !strings.Contains(page, want) {
			t.Errorf("the map page lacks %s", want)
		}
	}
	if strings.Contains(page, "{{") {
		t.Error("the map page has a placeholder left")
	}
	if s := webMapStops[0]; s.Lat != 39.9087 || s.Lon != 116.3975 {
		t.Errorf("the map starts at %v, %v, not where the simulated receiver is", s.Lat, s.Lon)
	}
	titles := []string{"Map -85.05113,-179.99999 z18", "You -85.05113,-179.99999", "Location: none in this browser"}
	for _, s := range webMapStops {
		titles = append(titles, "Stop: "+s.En)
	}
	titles = append(titles, "Framed map · allowed", "Frame: You -85.05113,-179.99999", "Frame: Location: unavailable",
		"Framed -85.05113,-179.99999 z18")
	for _, title := range titles {
		if n := utf8.RuneCountInString(title); n > 31 {
			t.Errorf("the title %q is %d characters, more than the browser's title row shows", title, n)
		}
	}
}

// The framed map is the map page of another site on the same port, in a
// frame allowed the location, with a Where am I (first, for the first key
// down) that is the frame's; the framed touch-only map is the touch-only
// map of that site in a frame filling the page, whose title says where the
// map tells it it is.
func TestWebMapFramed(t *testing.T) {
	mux := http.NewServeMux()
	webTest(mux)
	for path, wants := range map[string][]string{
		"/web-test/map/framed/": {`<button id="locate" type="button">Where am I</button>
<iframe id="map" src="http://phone-test-other.localhost:8090/web-test/map/" allow="geolocation" title="Map">`,
			`map.contentWindow.postMessage("locate", "*")`, `e.source !== map.contentWindow`},
		"/web-test/map/touch/framed/": {`<body>
<iframe id="map" src="http://phone-test-other.localhost:8090/web-test/map/touch/" title="Map">`,
			`e.source === map.contentWindow && e.data && typeof e.data.where === "string"`, `document.title = "Framed " + e.data.where`},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:8090"+path, nil))
		page := rec.Body.String()
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Header().Get("Content-Type"))
		}
		for _, want := range wants {
			if !strings.Contains(page, want) {
				t.Errorf("%s lacks %s", path, want)
			}
		}
		if strings.Contains(page, "{{") {
			t.Errorf("%s has a placeholder left", path)
		}
	}
}

// The tiles are 256-pixel PNGs with streets between the blocks; a block is
// the same at every zoom (a park twice as wide a zoom in); an address that
// is no tile is not found.
func TestWebMapTiles(t *testing.T) {
	mux := http.NewServeMux()
	webTest(mux)
	tile := func(path string) image.Image {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Header().Get("Content-Type"))
		}
		img, err := png.Decode(rec.Body)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if b := img.Bounds(); b.Dx() != webMapTile || b.Dy() != webMapTile {
			t.Fatalf("%s is %v", path, b)
		}
		return img
	}
	kind := func(img image.Image, x, y int) int {
		r, g, b, _ := img.At(x, y).RGBA()
		for i, c := range webMapPalette {
			cr, cg, cb, _ := c.RGBA()
			if r == cr && g == cg && b == cb {
				return i
			}
		}
		return -1
	}
	img := tile("/web-test/map/tile/15/26978/12416.png")
	seen := map[int]int{}
	for y := range webMapTile {
		for x := range webMapTile {
			seen[kind(img, x, y)]++
		}
	}
	if seen[webMapStreet] == 0 || seen[webMapLand] == 0 || seen[-1] != 0 {
		t.Errorf("the tile's pixels are %v (by palette index, -1 none of it): want streets and land", seen)
	}
	// A park block of the tiles at zoom 15 around 26978, 12416, and the
	// middle of that block at 15 and at 16.
	found := false
	for bx := int64(26978 * 4); bx < 26978*4+64 && !found; bx++ {
		for by := int64(12416 * 4); by < 12416*4+64 && !found; by++ {
			if webMapBlockKind(bx, by) != webMapPark {
				continue
			}
			found = true
			for z, side := range map[int]int64{15: webMapBlock, 16: 2 * webMapBlock} {
				x, y := bx*side+side/2, by*side+side/2
				path := fmt.Sprintf("/web-test/map/tile/%d/%d/%d.png", z, x/webMapTile, y/webMapTile)
				if k := kind(tile(path), int(x%webMapTile), int(y%webMapTile)); k != webMapPark {
					t.Errorf("block %d, %d: its middle at zoom %d is palette %d, want the park's %d", bx, by, z, k, webMapPark)
				}
			}
		}
	}
	if !found {
		t.Error("no park in 64 by 64 blocks")
	}
	for _, path := range []string{"/web-test/map/tile/15/32768/0.png", "/web-test/map/tile/21/0/0.png", "/web-test/map/tile/15/1/1",
		"/web-test/map/tile/z/1/1.png", "/web-test/map/tile/15/-1/1.png", "/web-test/map/tile/15/1/1.jpg"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", path, rec.Code)
		}
	}
}

// The page says how long its first screen of tiles took, which the server
// logs; anything but a number of milliseconds is refused.
func TestWebMapDrawn(t *testing.T) {
	mux := http.NewServeMux()
	webTest(mux)
	var logged strings.Builder
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	for path, want := range map[string]int{"/web-test/map/drawn?ms=412&tiles=6": http.StatusNoContent,
		"/web-test/map/drawn?ms=soon": http.StatusBadRequest, "/web-test/map/drawn?ms=-1": http.StatusBadRequest} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", path, nil))
		if rec.Code != want {
			t.Errorf("POST %s: %d, want %d", path, rec.Code, want)
		}
	}
	if want := "the first screen of tiles (6) had come 412 ms after the page began"; !strings.Contains(logged.String(), want) {
		t.Errorf("the log says %q, want %q", logged.String(), want)
	}
	if !strings.Contains(webMapPage(false), `navigator.sendBeacon("/web-test/map/drawn?ms=" + drawn`) {
		t.Error("the map page does not say when its first tiles came")
	}
}

// Both maps pan under a finger's pointer events of type touch, the browser
// panning nothing there (touch-action: none); the touch-only map
// (/web-test/map/touch/) by those alone: not by the wheel, a mouse's drag
// or the arrows.
func TestWebMapTouch(t *testing.T) {
	mux := http.NewServeMux()
	webTest(mux)
	get := func(path string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Header().Get("Content-Type"))
		}
		return rec.Body.String()
	}
	for path, only := range map[string]string{"/web-test/map/": "TOUCH_ONLY = false;", "/web-test/map/touch/": "TOUCH_ONLY = true;"} {
		page := get(path)
		for _, want := range []string{only, "touch-action:none", `e.pointerType === "touch" || e.pointerType === "mouse" && !TOUCH_ONLY`,
			`addEventListener("pointermove", e => {`, "panTo(drag.cx - dx, drag.cy - dy)", "if (TOUCH_ONLY) return;",
			"const pan = !TOUCH_ONLY && {"} {
			if !strings.Contains(page, want) {
				t.Errorf("%s lacks %s", path, want)
			}
		}
		if strings.Contains(page, "{{") {
			t.Errorf("%s has a placeholder left", path)
		}
	}
}
