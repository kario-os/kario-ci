package main

import (
	"bytes"
	"context"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/web/smooth"
	"github.com/kario-os/kario/web/videopages"
)

// The web test's pages are there, the image has the colour the device test
// looks for, the crash page is the first page under the debug run's
// marker, the form page has the text fields of each kind and shows what
// a form sent, escaped, the scroll page has its lines and its box, the
// viewport page is there with a viewport tag and without, the line end
// page has its link at the end of a right-aligned line between the first
// link and the button, the slideshow tells a page above it its slide and
// is the other site's in the framed one, which listens for no keys, the
// sign-in form tells a page above it the password's length alone and is
// the other site's in a frame between two links in the framed one, so are
// the links and the row of buttons laid out right to left, the editable
// page has its two regions between two links, the second with bold text,
// a link and a picture, and no other field, the chat page's box sends its
// text to the server, which takes it, and is emptied once it did, and the
// sound page's button, the first thing to focus, plays its Ogg (with
// ?aac, the AAC one of the MP4 pages).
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
	for _, want := range []string{"<form", "<input name=\"q\"", "<select", "type=\"checkbox\"", "<button", `src="/web-test/image.png"`,
		`type="search"`, `type="email"`, `type="url"`, `type="tel"`, `type="number"`, `inputmode="numeric"`, "<textarea", "[name=mail]').focus()"} {
		if !strings.Contains(form, want) {
			t.Errorf("/web-test/form/ lacks %s", want)
		}
	}
	if strings.Contains(form, `id="sent"`) {
		t.Error("/web-test/form/ says a form sent something")
	}
	sent, _ := get("/web-test/form/?s=kario+%E9%94%AE%E7%9B%98&mail=%3Cb%3E%40")
	if want := `<p id="sent">Sent: mail=&lt;b&gt;@, s=kario ` + "\u952e\u76d8" + `</p>`; !strings.Contains(sent, want) {
		t.Errorf("/web-test/form/ after a form was sent lacks %s", want)
	}
	if strings.Index(sent, `id="sent"`) < strings.Index(sent, `src="/web-test/image.png"`) {
		t.Error("what the form sent is above the image, which the device test looks for first")
	}
	scroll, _ := get("/web-test/scroll/")
	for _, want := range []string{"<title>Kario scroll test</title>", "<p>Line 120</p>", `id="box" style="height:160px;overflow:auto;`, "<p>Box line 40</p>", "onscroll = box.onscroll"} {
		if !strings.Contains(scroll, want) {
			t.Errorf("/web-test/scroll/ lacks %s", want)
		}
	}
	tagged, _ := get("/web-test/viewport/")
	plain, _ := get("/web-test/viewport/no-tag/")
	for path, body := range map[string]string{"/web-test/viewport/": tagged, "/web-test/viewport/no-tag/": plain} {
		for _, want := range []string{"width:100vw", "margin:12px auto", "@media (min-width:360px)", "@media (min-width:412px)",
			"/ Mobile /.test(navigator.userAgent)", "document.documentElement.scrollWidth - innerWidth", "onresize = say"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %s", path, want)
			}
		}
	}
	if !strings.Contains(tagged, `<meta name="viewport" content="width=device-width, initial-scale=1">`) || strings.Contains(plain, `name="viewport"`) {
		t.Error("the viewport page has no viewport tag, or its no-tag page has one")
	}
	if !strings.Contains(tagged, `<title>Kario viewport</title>`) || !strings.Contains(tagged, `document.title = "Viewport " + innerWidth`) ||
		!strings.Contains(plain, `<title>Kario viewport, no tag</title>`) || !strings.Contains(plain, `document.title = "No tag " + innerWidth`) {
		t.Error("the viewport pages' titles do not tell them apart")
	}
	lineEnd, _ := get("/web-test/line-end/")
	order := []string{"<title>Kario line end</title>", ">Top link</a></p>", `<p style="text-align:right">`, ">End link</a></p>", ">Button below</button>"}
	for i, at := 0, 0; i < len(order); i++ {
		n := strings.Index(lineEnd[at:], order[i])
		if n < 0 {
			t.Errorf("/web-test/line-end/ lacks %s after %s", order[i], order[max(i-1, 0)])
			break
		}
		at += n + len(order[i])
	}
	digits, _ := get("/web-test/digits/")
	order = []string{"<title>Kario digits: top</title>", ">Top link</a></p>", `<input id="n" type="number" aria-label="Number">`, "<p>Line 80</p>",
		">End link</a></p>", `document.title = "Kario digits: " + at`, "onscroll = n.oninput = say"}
	for i, at := 0, 0; i < len(order); i++ {
		n := strings.Index(digits[at:], order[i])
		if n < 0 {
			t.Errorf("/web-test/digits/ lacks %s after %s", order[i], order[max(i-1, 0)])
			break
		}
		at += n + len(order[i])
	}
	slides, _ := get("/web-test/slides/")
	if !strings.Contains(slides, "<title>Slide 1 of 3</title>") || !strings.Contains(slides, `document.addEventListener("keydown"`) ||
		!strings.Contains(slides, "if (!e.isTrusted) return;") || strings.Contains(slides, "<a ") || strings.Contains(slides, "<button") ||
		strings.Contains(slides, "tabindex") {
		t.Errorf("/web-test/slides/ lacks its title or its document's key listener, or has something to focus:\n%s", slides)
	}
	if !strings.Contains(slides, `if (parent !== window) parent.postMessage("Slide " + n + " of 3", "*");`) {
		t.Errorf("/web-test/slides/ tells no page above it the slide:\n%s", slides)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:8090/web-test/slides/framed/", nil))
	framed := rec.Body.String()
	for _, want := range []string{
		`<iframe id="slides" src="http://phone-test-other.localhost:8090/web-test/slides/" title="Slides" style="display:block;width:100%;height:80vh;border:0">`,
		`e.source === slides.contentWindow`, `document.title = "Framed: " + e.data`} {
		if rec.Code != http.StatusOK || !strings.Contains(framed, want) {
			t.Errorf("/web-test/slides/framed/: %d, lacks %s", rec.Code, want)
		}
	}
	if strings.Contains(framed, "key") || strings.Contains(framed, "<a ") || strings.Contains(framed, "<button") {
		t.Errorf("/web-test/slides/framed/ listens for keys itself or has something to focus:\n%s", framed)
	}
	signIn, _ := get("/web-test/form/frame/")
	for _, want := range []string{`<label>User <input id="u" name="user"></label>`, `<label>Password <input id="p" type="password" name="pw"></label>`,
		`tell("user " + u.value + ", pw " + p.value.length)`, `tell("sent " + u.value + ", pw " + p.value.length)`, `tell("ready")`} {
		if !strings.Contains(signIn, want) {
			t.Errorf("/web-test/form/frame/ lacks %s", want)
		}
	}
	if strings.Contains(signIn, "p.value)") || strings.Contains(signIn, "+ p.value +") {
		t.Errorf("/web-test/form/frame/ tells the page above it the password:\n%s", signIn)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:8090/web-test/form/framed/", nil))
	framedForm := rec.Body.String()
	order = []string{`<a href="#top">Top</a>`,
		`<iframe id="form" src="http://phone-test-other.localhost:8090/web-test/form/frame/" title="Sign in"`, `<a href="#end">End</a>`,
		`e.source === form.contentWindow`, `document.title = "Framed form: " + e.data.slice(6)`}
	for i, at := 0, 0; i < len(order); i++ {
		n := strings.Index(framedForm[at:], order[i])
		if rec.Code != http.StatusOK || n < 0 {
			t.Errorf("/web-test/form/framed/: %d, lacks %s after %s", rec.Code, order[i], order[max(i-1, 0)])
			break
		}
		at += n + len(order[i])
	}
	editable, _ := get("/web-test/form/editable/")
	order = []string{"<title>Editable: ready</title>", `<a href="#top">Top</a>`, `<div contenteditable="true" aria-label="Comment"`,
		`<div contenteditable="true" role="textbox" aria-label="Reply"`, `<b>Hi</b> <a href="#hi">Kario</a><img src="/web-test/image.png"`,
		`<a href="#end">End</a>`, `document.addEventListener("input"`, `" kept)"`, `document.title = "Enter in " + named(r)`, `document.title = "Sent"`}
	for i, at := 0, 0; i < len(order); i++ {
		n := strings.Index(editable[at:], order[i])
		if n < 0 {
			t.Errorf("/web-test/form/editable/ lacks %s after %s", order[i], order[max(i-1, 0)])
			break
		}
		at += n + len(order[i])
	}
	if strings.Contains(editable, "<input") || strings.Contains(editable, "<textarea") || strings.Contains(editable, "<button") {
		t.Errorf("/web-test/form/editable/ has a field or a button beside its regions:\n%s", editable)
	}
	chat, _ := get("/web-test/chat/")
	order = []string{"<title>Chat 0:</title>", `<div id="box" contenteditable="true" aria-label="Message"`, `<a href="#end">End</a>`,
		`document.title = "Typing: " + box.innerText.trim();`, `fetch("/web-test/chat/send", { method: "POST", body: text })`,
		`box.textContent = "";`, `document.title = "Chat " + ++sent + ": " + text;`, "box.focus();"}
	for i, at := 0, 0; i < len(order); i++ {
		n := strings.Index(chat[at:], order[i])
		if n < 0 {
			t.Errorf("/web-test/chat/ lacks %s after %s", order[i], order[max(i-1, 0)])
			break
		}
		at += n + len(order[i])
	}
	took, err := http.Post(ts.URL+"/web-test/chat/send", "text/plain", strings.NewReader("\u4f60\u597d"))
	if err != nil {
		t.Fatal(err)
	}
	took.Body.Close()
	if took.StatusCode != http.StatusNoContent {
		t.Errorf("/web-test/chat/send: %d, want 204", took.StatusCode)
	}
	links, _ := get("/web-test/links/frame/")
	order = []string{`<a href="#one">One</a>`, `<a href="#two">Two</a>`, `flex-direction:row-reverse;justify-content:flex-end`,
		`<button type="button">Reject</button><button type="button">Accept</button>`, `tell("pressed " + b.textContent)`, `tell("ready")`}
	for i, at := 0, 0; i < len(order); i++ {
		n := strings.Index(links[at:], order[i])
		if n < 0 {
			t.Errorf("/web-test/links/frame/ lacks %s after %s", order[i], order[max(i-1, 0)])
			break
		}
		at += n + len(order[i])
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:8090/web-test/links/framed/", nil))
	framedLinks := rec.Body.String()
	order = []string{`<a href="#top">Top</a>`,
		`<iframe id="links" src="http://phone-test-other.localhost:8090/web-test/links/frame/" title="Links"`, `<a href="#end">End</a>`,
		`e.source === links.contentWindow`, `document.title = "Framed links: " + e.data.slice(7)`}
	for i, at := 0, 0; i < len(order); i++ {
		n := strings.Index(framedLinks[at:], order[i])
		if rec.Code != http.StatusOK || n < 0 {
			t.Errorf("/web-test/links/framed/: %d, lacks %s after %s", rec.Code, order[i], order[max(i-1, 0)])
			break
		}
		at += n + len(order[i])
	}
	sound, _ := get("/web-test/sound/")
	if !strings.Contains(sound, "<title>Sound: ready</title>") || !strings.Contains(sound, `<audio id="tone" src="/web-test/sound/tone.ogg">`) ||
		!strings.Contains(sound, `<button type="button" onclick="play()">Play</button>`) || strings.Count(sound, "<button")+strings.Count(sound, "<a ") != 1 {
		t.Errorf("/web-test/sound/ lacks its title or its Ogg, or has more to focus than its button:\n%s", sound)
	}
	if ogg, kind := get("/web-test/sound/tone.ogg"); kind != "audio/ogg" || !strings.HasPrefix(ogg, "OggS") || !strings.Contains(ogg, "\x01vorbis") {
		t.Errorf("tone.ogg is %s, %d bytes, not an Ogg Vorbis", kind, len(ogg))
	}
	if !strings.Contains(sound, `if (location.search == "?aac") tone.src = "/web-test/mp4/clip/tone660.m4a";`) {
		t.Errorf("/web-test/sound/?aac does not play the AAC tone:\n%s", sound)
	}
	if m4a, kind := get("/web-test/mp4/clip/tone660.m4a"); kind != "audio/mp4" || !strings.Contains(m4a, "mp4a") {
		t.Errorf("tone660.m4a is %s, %d bytes, not an MP4 with AAC", kind, len(m4a))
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

// The smoothness pages are under /web-test/smooth/ with their pictures
// (45 §14.128): the index links each page relative to itself, each page's
// pictures are there and JPEG, and nothing else is, the video least of all.
func TestWebTestSmooth(t *testing.T) {
	mux := http.NewServeMux()
	webTest(mux)
	get := func(path string) (int, string, string) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec.Code, rec.Body.String(), rec.Header().Get("Content-Type")
	}
	code, index, _ := get("/web-test/smooth/")
	if code != http.StatusOK {
		t.Fatalf("/web-test/smooth/: %d", code)
	}
	if strings.Index(index, "<a href=feed>") > strings.Index(index, "<p>") {
		t.Errorf("the index's first link is not first:\n%s", index)
	}
	for _, p := range smooth.Pages {
		if !strings.Contains(index, "<a href="+p+">") {
			t.Errorf("the index lacks a link to %s", p)
		}
		code, page, kind := get("/web-test/smooth/" + p)
		if code != http.StatusOK || kind != "text/html; charset=utf-8" || !strings.Contains(page, "<title>"+p+"</title>") {
			t.Errorf("/web-test/smooth/%s: %d %s, title missing", p, code, kind)
		}
		for _, m := range regexp.MustCompile(`src=(img/[a-z]+\d+\.jpg)`).FindAllStringSubmatch(page, 3) {
			code, raw, kind := get("/web-test/smooth/" + m[1])
			if code != http.StatusOK || kind != "image/jpeg" {
				t.Errorf("%s's %s: %d %s", p, m[1], code, kind)
				continue
			}
			if _, err := jpeg.Decode(strings.NewReader(raw)); err != nil {
				t.Errorf("%s's %s: %v", p, m[1], err)
			}
		}
	}
	if code, feed, _ := get("/web-test/smooth/feed"); code != http.StatusOK || !strings.Contains(feed, "src=img/card239.jpg") {
		t.Error("the feed lacks its last cover")
	}
	for _, path := range []string{"/web-test/smooth/video", "/web-test/smooth/video.file", "/web-test/smooth/img/nothing0.jpg", "/web-test/smooth/feed/"} {
		if code, _, _ := get(path); code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", path, code)
		}
	}
}

// The origin test's page goes to its next page on another site of this
// server, by a redirect of its own site, and asks to share while that
// loads; the next page comes only webTestOriginDelay late, and asks to
// share too.
func TestWebTestOrigin(t *testing.T) {
	defer func(d time.Duration) { webTestOriginDelay = d }(webTestOriginDelay)
	webTestOriginDelay = 200 * time.Millisecond
	mux := http.NewServeMux()
	webTest(mux)
	get := func(path string) (int, string, time.Duration) {
		rec := httptest.NewRecorder()
		start := time.Now()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:41234"+path, nil))
		return rec.Code, rec.Body.String(), time.Since(start)
	}
	code, first, _ := get("/web-test/origin/")
	for _, want := range []string{"<title>Origin test</title>", `"/web-test/origin/go/"`,
		`location.search == "?direct" ? "http://phone-test-other.localhost:" + location.port + "/web-test/origin/next/"`,
		`phone.call('share.open'`, "location.href = next; setTimeout(ask, 1000)", `document.title = "Origin: refused"; setTimeout(ask, 100)`} {
		if code != http.StatusOK || !strings.Contains(first, want) {
			t.Errorf("/web-test/origin/: %d, lacks %s", code, want)
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:41234/web-test/origin/go/", nil))
	if want := "http://phone-test-other.localhost:41234/web-test/origin/next/"; rec.Code != http.StatusFound || rec.Header().Get("Location") != want {
		t.Errorf("/web-test/origin/go/: %d to %q, want %d to %s", rec.Code, rec.Header().Get("Location"), http.StatusFound, want)
	}
	code, next, took := get("/web-test/origin/next/")
	if code != http.StatusOK || !strings.Contains(next, "<title>Next site</title>") || !strings.Contains(next, `phone.call('share.open'`) {
		t.Errorf("/web-test/origin/next/: %d\n%s", code, next)
	}
	if took < webTestOriginDelay {
		t.Errorf("the next page came after %v, before %v", took, webTestOriginDelay)
	}
	rec = httptest.NewRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/web-test/origin/next/", nil).WithContext(ctx))
	if time.Since(start) >= webTestOriginDelay || rec.Body.Len() != 0 {
		t.Errorf("a request given up on was answered (%d bytes after %v)", rec.Body.Len(), time.Since(start))
	}
}

// The web video test's page plays its two clips, which are served as
// video/webm with byte ranges (WebKit asks for them): a VP8 one and a VP9
// one with Opus sound. Its title once both played is the one the selftest
// waits for.
func TestWebTestVideo(t *testing.T) {
	mux := http.NewServeMux()
	webTest(mux)
	get := func(path, ranges string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		if ranges != "" {
			req.Header.Set("Range", ranges)
		}
		mux.ServeHTTP(rec, req)
		return rec
	}
	page := get("/web-test/video/", "")
	for _, want := range []string{`<video src="/web-test/clip.webm" preload="auto" autoplay muted`,
		`<video src="/web-test/clip-vp9.webm" preload="auto" autoplay muted`, `'video/webm; codecs="vp9, opus"'`,
		`["AV1", 'video/webm; codecs="av01.0.05M.08"']];`, `const never = [["H.266", 'video/mp4; codecs="vvc1.1.L51.CQA.O1+3"']];`,
		"e.currentTime > 0.5 && e.readyState >= 2", `"WebM played: VP8, VP9+Opus"`} {
		if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), want) {
			t.Errorf("/web-test/video/: %d, lacks %s", page.Code, want)
		}
	}
	if strings.Contains(page.Body.String(), "avc1") || strings.Contains(page.Body.String(), "hvc1") {
		t.Error("/web-test/video/ still wants H.264 or HEVC refused, which a phone with MP4 pages plays")
	}
	for path, codecs := range map[string][]string{"/web-test/clip.webm": {"V_VP8"}, "/web-test/clip-vp9.webm": {"V_VP9", "A_OPUS"}} {
		whole := get(path, "")
		if whole.Code != http.StatusOK || whole.Header().Get("Content-Type") != "video/webm" {
			t.Errorf("%s: %d %s", path, whole.Code, whole.Header().Get("Content-Type"))
		}
		for _, c := range codecs {
			if !bytes.Contains(whole.Body.Bytes(), []byte(c)) {
				t.Errorf("%s has no %s track", path, c)
			}
		}
		part := get(path, "bytes=4-7")
		if part.Code != http.StatusPartialContent || !bytes.Equal(part.Body.Bytes(), whole.Body.Bytes()[4:8]) {
			t.Errorf("%s bytes 4-7: %d %q", path, part.Code, part.Body.Bytes())
		}
	}
}

// The MP4 pages are under /web-test/mp4/ (web/videopages): the index
// links each page relative to itself, and each page's clip is there.
func TestWebTestMP4(t *testing.T) {
	mux := http.NewServeMux()
	webTest(mux)
	get := func(path string) (int, string, string) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec.Code, rec.Body.String(), rec.Header().Get("Content-Type")
	}
	code, index, _ := get("/web-test/mp4/")
	if code != http.StatusOK {
		t.Fatalf("/web-test/mp4/: %d", code)
	}
	for _, p := range videopages.Pages {
		if !strings.Contains(index, `<a href="`+p+`/">`) {
			t.Errorf("the index lacks a link to %s", p)
		}
		if code, _, kind := get("/web-test/mp4/" + p + "/"); code != http.StatusOK || kind != "text/html; charset=utf-8" {
			t.Errorf("/web-test/mp4/%s/: %d %s", p, code, kind)
		}
	}
	if code, mp4, kind := get("/web-test/mp4/clip/bilibili-1-16.mp4"); code != http.StatusOK || kind != "video/mp4" || !strings.Contains(mp4, "avcC") {
		t.Errorf("bilibili's clip: %d %s, %d bytes", code, kind, len(mp4))
	}
}

// The commit test's page links to a page of another site of this server
// with its query, which links to the next of its site and holds its commit
// as it leaves, first telling the address in its ?held; the next page says
// hello as it comes, before its body.
func TestWebTestCommit(t *testing.T) {
	mux := http.NewServeMux()
	webTest(mux)
	for path, want := range map[string][]string{
		"/web-test/commit/?held=http://127.0.0.1:41235/commit-held": {"<title>Commit test</title>", `<body style="font-family:sans-serif;margin:8px;background:#fff">
<p><a id="hold" href="/web-test/commit/hold/">Hold page</a></p>`,
			`.href = "http://phone-test-other.localhost:" + location.port + "/web-test/commit/hold/" + location.search`},
		"/web-test/commit/hold/?held=http://127.0.0.1:41235/commit-held": {"<title>Commit hold</title>", `<body style="font-family:sans-serif;margin:8px;background:#fff">
<p><a href="/web-test/commit/next/">Next page</a></p>`,
			`const held = new URLSearchParams(location.search).get("held");
addEventListener("pagehide", () => {
  if (held) navigator.sendBeacon(held, "held");
  for (const end = Date.now() + 6000; Date.now() < end;);
});`},
		"/web-test/commit/next/": {`<script>alert("The page that came")</script></head>`},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:41234"+path, nil))
		for _, w := range want {
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), w) {
				t.Errorf("%s: %d, lacks %s", path, rec.Code, w)
			}
		}
	}
}

// The windows test's page has a link to a new window and a button opening
// one, each to a page of its own; the opener test's button opens a sign-in
// window that posts to the page that opened it and closes itself once shown.
func TestWebTestWindows(t *testing.T) {
	mux := http.NewServeMux()
	webTest(mux)
	for path, want := range map[string][]string{
		"/web-test/windows/": {"<title>Windows test</title>", `<body style="font-family:sans-serif;margin:8px;background:#fff">
<p><a href="/web-test/windows/blank/" target="_blank">Blank window</a></p>
<p><button onclick="window.open('/web-test/windows/opened/')">Open window</button></p>`},
		"/web-test/windows/blank/":  {"<title>Blank window page</title>"},
		"/web-test/windows/opened/": {"<title>Opened window page</title>"},
		"/web-test/opener/": {"<title>Opener test</title>", `<button onclick="window.open('/web-test/opener/sign-in/')">Sign in</button>`,
			`document.title = "Opener test: " + e.data`},
		"/web-test/opener/sign-in/": {"<title>Sign-in window</title>", `window.opener.postMessage("signed in", location.origin)`,
			`setTimeout(() => window.close(), 2000)`},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		for _, w := range want {
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" || !strings.Contains(rec.Body.String(), w) {
				t.Errorf("%s: %d %s, lacks %s", path, rec.Code, rec.Header().Get("Content-Type"), w)
			}
		}
	}
}

// The browser test's ad network's site takes its ad script and frame from
// its own host, and its title says whether either of them ran.
func TestVendorSite(t *testing.T) {
	mux := http.NewServeMux()
	vendorSite(mux)
	for path, want := range map[string][]string{
		"/vendor":        {`<script src="/vendor/sdk.js">`, `<iframe src="/vendor/frame"`, "window.phoneVendorAd || window.phoneVendorFrame"},
		"/vendor/sdk.js": {"window.phoneVendorAd = true"},
		"/vendor/frame":  {"parent.phoneVendorFrame = true"},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		for _, w := range want {
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), w) {
				t.Errorf("%s: %d, lacks %s", path, rec.Code, w)
			}
		}
	}
}
