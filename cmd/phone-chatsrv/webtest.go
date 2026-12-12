package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
)

// The web view's pages that need no network: the device test's
// (yocto/qemu-web.sh, 40-testing.md §15) and a tester's on a phone
// (39-oneplus-6t.md §14.29). webTestColours are what the test looks for in
// a screendump (yocto/qemu-web-drive.py has the same).
//
//	/web-test/                   text, a block of colour, a link to the form
//	/web-test/form/              a form (text field, list box, check box, button) and a PNG image
//	/web-test/image.png          that image: four squares of colour
//	/web-test/kario-debug-crash/ the first page again, which a debug run's phone-webview crashes on
//	                             (PHONE_WEBVIEW_DEBUG=crash)
var webTestColours = struct{ page, image [3]uint8 }{page: [3]uint8{0xe9, 0x1e, 0x63}, image: [3]uint8{0x00, 0x96, 0x88}}

// The link comes first: the first key down focuses it (below the fold the
// key would scroll first).
const webTestPage = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Kario web test</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<p><a href="/web-test/form/">Form and image</a></p>
<div style="background:#e91e63;height:120px"></div>
<h2>Kario web test</h2>
<p>This page needs no network: the phone serves it itself.</p>
</body></html>`

const webTestForm = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Kario form test</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<img src="/web-test/image.png" width="96" height="96" alt="four squares">
<form action="/web-test/form/" method="get">
<p><input name="q" placeholder="Text" style="width:8em"></p>
<p><select name="pick"><option>One</option><option>Two</option></select>
<label><input type="checkbox" name="ok"> OK</label></p>
<p><button>Send</button></p>
</form>
</body></html>`

func webTestImage() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 96, 96))
	squares := []color.RGBA{{0x3f, 0x51, 0xb5, 0xff}, {0xff, 0xc1, 0x07, 0xff},
		{webTestColours.image[0], webTestColours.image[1], webTestColours.image[2], 0xff}, {0xff, 0x57, 0x22, 0xff}}
	for y := range 96 {
		for x := range 96 {
			img.Set(x, y, squares[y/48*2+x/48])
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func webTest(mux *http.ServeMux) {
	page := func(body, kind string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", kind)
			_, _ = w.Write([]byte(body))
		}
	}
	const html = "text/html; charset=utf-8"
	mux.HandleFunc("GET /web-test/{$}", page(webTestPage, html))
	mux.HandleFunc("GET /web-test/kario-debug-crash/{$}", page(webTestPage, html))
	mux.HandleFunc("GET /web-test/form/{$}", page(webTestForm, html))
	mux.HandleFunc("GET /web-test/image.png", page(string(webTestImage()), "image/png"))
}
