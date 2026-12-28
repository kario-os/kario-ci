package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/png"
	"log"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/media/testmedia"
	"github.com/kario-os/kario/web/formatpage"
	"github.com/kario-os/kario/web/smooth"
	"github.com/kario-os/kario/web/videopages"
)

// The web view's pages that need no network: the device test's
// (yocto/qemu-web.sh, 40-testing.md §15) and a tester's on a phone
// (47-6t-checklist-part1.md §14.29). webTestColours are what the test looks for in
// a screendump (yocto/qemu-web-drive.py has the same).
//
//	/web-test/                   text, a block of colour, a link to the form
//	/web-test/form/              a form (text field, list box, check box, button), a PNG image, text
//	                             fields of each kind the on-screen keypad follows (45 §14.113) and
//	                             what a form sent
//	/web-test/form/framed/       a sign-in form (user name, password) of another site
//	                             (phone-test-other.localhost) in a frame between two links; its title
//	                             says what the form has, the password by its length, and what it sent
//	                             (docs/14 §5); the form alone at /web-test/form/frame/
//	/web-test/form/editable/     two editable regions (contenteditable) between two links, an empty one
//	                             and one with bold text, a link and a picture in it; its title says
//	                             what each change left in them and that the rest is still there
//	                             (docs/14 §5)
//	/web-test/chat/              a chat's message box, an editable region its script focuses: Enter sends
//	                             its text to /web-test/chat/send, and the box is emptied once the server
//	                             took it, as a chat's once its message went; its title says what the box
//	                             has as it is typed into, then the messages sent (docs/14 §5)
//	/web-test/links/framed/      two links and a row of two buttons laid out right to left of another
//	                             site (phone-test-other.localhost) in a frame between two links; its
//	                             title says the button pressed (docs/14 §5); the frame's page alone at
//	                             /web-test/links/frame/
//	/web-test/scroll/            numbered lines longer than a screen, and a box among them that
//	                             scrolls of its own, for a finger's drags (45 §14.115)
//	/web-test/viewport/          a bar 100vw wide, a box in the middle, boxes that turn green from 360
//	                             and 412 CSS px wide, and what the page knows of its viewport, in its
//	                             title too (45 §14.126); /web-test/viewport/no-tag/ the same without a
//	                             viewport tag
//	/web-test/line-end/          a link, a line ending in a link at the right, text, then a button at
//	                             the left: the keys' down arrow goes a line at a time, to the line's
//	                             link before the button
//	/web-test/digits/            a link, a number field, screens of lines, a link: its title says how
//	                             far the page is scrolled (the browser's digits, docs/14 §5) and what
//	                             the field has
//	/web-test/slides/            a slideshow that listens for keys on its document alone and takes a
//	                             keyboard's (isTrusted) only: → ← and the digits change the slide,
//	                             its title says which, and so does a message to the page above it in a
//	                             frame (docs/14 §5)
//	/web-test/slides/framed/     that slideshow of another site (phone-test-other.localhost) in a frame
//	                             most of the screen high, on a page that listens for no keys itself;
//	                             its title says the slideshow's (docs/14 §5)
//	/web-test/image.png          that image: four squares of colour
//	/web-test/kario-debug-crash/ the first page again, which a debug run's phone-webview crashes on
//	                             (PHONE_WEBVIEW_DEBUG=crash)
//	/web-test/smooth/            the heavy pages the web view's smoothness is measured on (web/smooth,
//	                             45 §14.128) and links to them
//	/web-test/origin/            a page that goes to /web-test/origin/next/ of another site
//	                             (phone-test-other.localhost, this server on the phone's loopback) by
//	                             /web-test/origin/go/, a redirect of its own site (?direct: straight
//	                             there) and, while that loads, asks to share every 0.1 s; its title
//	                             says whether the phone refused (docs/14 §5)
//	/web-test/origin/next/       that next page, webTestOriginDelay late; it asks to share itself
//	/web-test/sound/             a button that plays a second of a tone, an Ogg Vorbis (the phone's GStreamer
//	                             decodes Vorbis and Opus, in Ogg or WebM, and AAC in an image with MP4
//	                             pages); ?aac: the tone in AAC-LC (MP4) instead; the page's title says how
//	                             it ended, or that the browser has no media (docs/14 §5)
//	/web-test/video/             a VP8 WebM and a VP9 WebM with Opus sound playing muted; its title says
//	                             when both played past half a second and the phone takes WebM's codecs,
//	                             AV1 among them, and not H.266 (docs/14 §5); the clips at
//	                             /web-test/clip.webm and /web-test/clip-vp9.webm
//	/web-test/mp4/               the MP4 pages (web/videopages): bilibili's mobile page, DASH over MSE and
//	                             HLS, whose titles say whether they played half a second, or that the
//	                             phone cannot play them (docs/14 §5)
//	/web-test/formats/           the test media (web/formatpage): each clip of /run/phone-testmedia played
//	                             muted in turn, judged by the image's codecs, then the AVIF test photo
//	                             (media/testmedia), its size and colours; its title says when all did
//	                             as the image should, or how many did not (40-testing.md §16)
//	/web-test/commit/            a link to /web-test/commit/hold/ of another site
//	                             (phone-test-other.localhost), with its own query
//	/web-test/commit/hold/       a link to /web-test/commit/next/ of its site; leaving, the page holds
//	                             that page's commit 6 s (its pagehide), and first says so in a beacon
//	                             to the address in its ?held (the selftest's fetch-server): Back
//	                             meanwhile is the view's address at that commit (docs/14 §5)
//	/web-test/commit/next/       that next page, which says hello in an alert as it comes
//	/web-test/map/               a map that takes the keys itself, with a search field and Where am I
//	                             (webmap.go); its tiles at /web-test/map/tile/<z>/<x>/<y>.png; it says
//	                             at /web-test/map/drawn how long its first screen of tiles took (logged)
//	/web-test/map/framed/        that map of another site (phone-test-other.localhost) in a frame allowed
//	                             the location, and a Where am I that is the frame's (webmap.go)
//	/web-test/map/touch/         the same map panned by a finger alone, as pointer events of type touch:
//	                             not by the wheel, a mouse or the arrow keys (webmap.go)
//	/web-test/map/touch/framed/  that touch-only map of another site (phone-test-other.localhost) in a
//	                             frame filling the page, whose title says where the map is (webmap.go)
//	/web-test/site/<n>/          sample site n (1 to 9): a small web app's page holding its records in its
//	                             script's memory, ready when its title says so (sites.go)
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

// The image stays first: the device test looks for its colour on the
// page's first screen. The button focuses a field from the page's script,
// as Bing's search field is focused (report 018 §7.1).
const webTestForm = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Kario form test</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<img src="/web-test/image.png" width="96" height="96" alt="four squares">
<!--sent-->
<form action="/web-test/form/" method="get">
<p><input name="q" placeholder="Text" style="width:8em"></p>
<p><select name="pick"><option>One</option><option>Two</option></select>
<label><input type="checkbox" name="ok"> OK</label></p>
<p><button>Send</button></p>
</form>
<form action="/web-test/form/" method="get"><p><input type="search" name="s" placeholder="Search"></p></form>
<form action="/web-test/form/" method="get">
<p><input type="email" name="mail" placeholder="E-mail"></p>
<p><input type="url" name="site" placeholder="Web address"></p>
<p><input type="tel" name="tel" placeholder="Phone"></p>
<p><input type="number" name="n" placeholder="Number"></p>
<p><input name="code" inputmode="numeric" placeholder="Code"></p>
<p><textarea name="note" rows="2" placeholder="Note"></textarea></p>
</form>
<p><button type="button" onclick="document.querySelector('[name=mail]').focus()">Focus the e-mail field</button></p>
</body></html>`

// webTestLineEnd's line under the first link ends in a link at the right;
// two lines on is a button at the left, right under the first link: by
// the gap plus double the offset across, nearer than the line's link.
const webTestLineEnd = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Kario line end</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<p><a href="#top">Top link</a></p>
<p style="text-align:right">More on this: <a href="#end">End link</a></p>
<p>The text runs on under the line with the link, for two lines or more, before the button under it.</p>
<p><button type="button">Button below</button></p>
</body></html>`

// webTestSlides is a slideshow that listens for keys on its document alone,
// nothing of it to focus, and takes only a keyboard's (isTrusted): → and ←
// go a slide on and back, a digit to that slide; its title says which, and
// in a frame it tells the page above it.
const webTestSlides = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Slide 1 of 3</title></head>
<body style="font-family:sans-serif;margin:0;background:#fff">
<div id="slide" style="height:90vh;display:flex;align-items:center;justify-content:center;font-size:48px;background:#3f51b5;color:#fff">1</div>
<script>
let n = 1;
const tell = () => { if (parent !== window) parent.postMessage("Slide " + n + " of 3", "*"); };
document.addEventListener("keydown", e => {
  if (!e.isTrusted) return;
  const to = { ArrowRight: n + 1, ArrowLeft: n - 1, 1: 1, 2: 2, 3: 3 }[e.key];
  if (!to || to > 3) return;
  n = to;
  document.getElementById("slide").textContent = n;
  document.title = "Slide " + n + " of 3";
  tell();
  e.preventDefault();
});
tell();
</script></body></html>`

// webTestSlidesFramed is webTestSlides of another site in a frame most of
// the screen high, on a page that listens for no keys itself: its title
// says the slide the slideshow tells it.
const webTestSlidesFramed = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Framed slides</title></head>
<body style="font-family:sans-serif;margin:0;background:#fff">
<iframe id="slides" src="{{SLIDES}}" title="Slides" style="display:block;width:100%;height:80vh;border:0"></iframe>
<p style="margin:8px">The slideshow of another site, in a frame.</p>
<script>
const slides = document.getElementById("slides");
addEventListener("message", e => {
  if (e.source === slides.contentWindow && typeof e.data === "string" && /^Slide [1-3] of 3$/.test(e.data)) document.title = "Framed: " + e.data;
});
</script></body></html>`

// webTestSlidesFramedPage answers /web-test/slides/framed/: the slideshow
// of the other site, on this server's port, in a frame.
func webTestSlidesFramedPage(w http.ResponseWriter, r *http.Request) {
	_, port, _ := net.SplitHostPort(r.Host)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(strings.ReplaceAll(webTestSlidesFramed, "{{SLIDES}}", "http://phone-test-other.localhost:"+port+"/web-test/slides/")))
}

// webTestSignIn is a sign-in form for a frame: a user name and a password.
// It tells the page above it what it has, the password by its length
// alone, what it sent, and ready once it loaded.
const webTestSignIn = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Sign in</title></head>
<body style="font-family:sans-serif;margin:8px;background:#e8eaf6">
<form id="f"><p><label>User <input id="u" name="user"></label></p>
<p><label>Password <input id="p" type="password" name="pw"></label></p></form>
<script>
const f = document.getElementById("f"), u = document.getElementById("u"), p = document.getElementById("p");
const tell = s => { if (parent !== window) parent.postMessage("Form: " + s, "*"); };
f.addEventListener("input", () => tell("user " + u.value + ", pw " + p.value.length));
f.addEventListener("submit", e => { e.preventDefault(); tell("sent " + u.value + ", pw " + p.value.length); });
addEventListener("load", () => setTimeout(() => tell("ready"), 0));
</script></body></html>`

// webTestSignInFramed holds webTestSignIn of another site in a frame
// between two links: its title says what the form tells it.
const webTestSignInFramed = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Framed form</title></head>
<body style="font-family:sans-serif;margin:0;background:#fff">
<p style="margin:8px"><a href="#top">Top</a></p>
<iframe id="form" src="{{FORM}}" title="Sign in" style="display:block;width:100%;height:150px;border:0"></iframe>
<p style="margin:8px"><a href="#end">End</a></p>
<script>
const form = document.getElementById("form");
addEventListener("message", e => {
  if (e.source === form.contentWindow && typeof e.data === "string" && e.data.startsWith("Form: ")) document.title = "Framed form: " + e.data.slice(6);
});
</script></body></html>`

// webTestEditable is a comment form's two editable regions between two
// links: an empty Comment, and a Reply (a textbox's role) with bold text, a
// link and a picture in it. Its title says what the last change left in
// the region it came to, and of the Reply how many of the bold text, the
// link and the picture are still there; Enter in a region says so, and
// the form, which nothing is to send, Sent.
const webTestEditable = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Editable: ready</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<p><a href="#top">Top</a></p>
<form id="f">
<div contenteditable="true" aria-label="Comment" style="min-height:2em;border:1px solid #999;margin:4px 0"></div>
<div contenteditable="true" role="textbox" aria-label="Reply" style="min-height:2em;border:1px solid #999;margin:4px 0"><b>Hi</b> <a href="#hi">Kario</a><img src="/web-test/image.png" width="16" height="16" alt=""></div>
</form>
<p><a href="#end">End</a></p>
<script>
const named = r => r.getAttribute("aria-label");
document.addEventListener("input", e => {
  const r = e.target, rich = r.querySelectorAll("b,a,img").length;
  document.title = named(r) + ": " + r.innerText.replace(/\u00a0/g, " ").trim() + (named(r) === "Reply" ? " (" + rich + " kept)" : "");
});
for (const r of document.querySelectorAll("[contenteditable]")) r.addEventListener("keydown", e => { if (e.key === "Enter") document.title = "Enter in " + named(r); });
document.getElementById("f").addEventListener("submit", e => { e.preventDefault(); document.title = "Sent"; });
</script></body></html>`

// webTestChat is a chat's message box, an editable region its script
// focuses: Enter sends its text to the server, and the box is emptied
// once the server took it. Its title says what the box has as it is typed
// into, then counts the messages sent and says the last.
const webTestChat = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Chat 0:</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<div id="box" contenteditable="true" aria-label="Message" style="min-height:2em;border:1px solid #999;margin:4px 0"></div>
<p><a href="#end">End</a></p>
<script>
const box = document.getElementById("box");
let sent = 0;
box.addEventListener("input", () => { document.title = "Typing: " + box.innerText.trim(); });
box.addEventListener("keydown", e => {
  if (e.key !== "Enter") return;
  e.preventDefault();
  const text = box.innerText.trim();
  fetch("/web-test/chat/send", { method: "POST", body: text }).then(() => {
    box.textContent = "";
    document.title = "Chat " + ++sent + ": " + text;
  });
});
box.focus();
</script></body></html>`

// webTestSignInFramedPage answers /web-test/form/framed/: the sign-in form
// of the other site, on this server's port, in a frame.
func webTestSignInFramedPage(w http.ResponseWriter, r *http.Request) {
	_, port, _ := net.SplitHostPort(r.Host)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(strings.ReplaceAll(webTestSignInFramed, "{{FORM}}", "http://phone-test-other.localhost:"+port+"/web-test/form/frame/")))
}

// webTestLinks is a page for a frame: two links and a row of two buttons
// laid out right to left (Accept shows left of Reject, after it in the
// page's order). It tells the page above it the button pressed, and ready
// once it loaded.
const webTestLinks = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Links</title></head>
<body style="font-family:sans-serif;margin:8px;background:#e8eaf6">
<p style="margin:0 0 8px"><a href="#one">One</a></p>
<p style="margin:0 0 8px"><a href="#two">Two</a></p>
<p style="margin:0;display:flex;flex-direction:row-reverse;justify-content:flex-end;gap:12px"><button type="button">Reject</button><button type="button">Accept</button></p>
<script>
const tell = s => { if (parent !== window) parent.postMessage("Links: " + s, "*"); };
for (const b of document.querySelectorAll("button")) b.addEventListener("click", () => tell("pressed " + b.textContent));
addEventListener("load", () => setTimeout(() => tell("ready"), 0));
</script></body></html>`

// webTestLinksFramed holds webTestLinks of another site in a frame between
// two links: its title says what the frame tells it.
const webTestLinksFramed = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Framed links</title></head>
<body style="font-family:sans-serif;margin:0;background:#fff">
<p style="margin:8px"><a href="#top">Top</a></p>
<iframe id="links" src="{{LINKS}}" title="Links" style="display:block;width:100%;height:120px;border:0"></iframe>
<p style="margin:8px"><a href="#end">End</a></p>
<script>
const links = document.getElementById("links");
addEventListener("message", e => {
  if (e.source === links.contentWindow && typeof e.data === "string" && e.data.startsWith("Links: ")) document.title = "Framed links: " + e.data.slice(7);
});
</script></body></html>`

// webTestLinksFramedPage answers /web-test/links/framed/: the links of the
// other site, on this server's port, in a frame.
func webTestLinksFramedPage(w http.ResponseWriter, r *http.Request) {
	_, port, _ := net.SplitHostPort(r.Host)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(strings.ReplaceAll(webTestLinksFramed, "{{LINKS}}", "http://phone-test-other.localhost:"+port+"/web-test/links/frame/")))
}

// webTestScroll is the scroll page: what shows at its top right says how
// far the page and the box are scrolled, in CSS pixels.
func webTestScroll() string {
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Kario scroll test</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<div id="at" style="position:fixed;top:0;right:0;background:#ffc107;padding:2px 6px">page 0, box 0</div>
<h2>Kario scroll test</h2>
`)
	for i := 1; i <= 120; i++ {
		fmt.Fprintf(&b, "<p>Line %d</p>\n", i)
		if i == 10 {
			b.WriteString(`<div id="box" style="height:160px;overflow:auto;border:2px solid #3f51b5;background:#e8eaf6">` + "\n")
			for j := 1; j <= 40; j++ {
				fmt.Fprintf(&b, "<p>Box line %d</p>\n", j)
			}
			b.WriteString("</div>\n")
		}
	}
	b.WriteString(`<script>
const box = document.getElementById("box"), at = document.getElementById("at");
onscroll = box.onscroll = () => { at.textContent = "page " + Math.round(scrollY) + ", box " + Math.round(box.scrollTop) };
</script>
</body></html>`)
	return b.String()
}

// webTestDigits is the digits page: its title says where it is scrolled
// (its top, its bottom, or how many screens down, to a tenth) and what its
// number field has, in at most 31 characters (webTestViewport).
func webTestDigits() string {
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Kario digits: top</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<p><a href="#top">Top link</a></p>
<p><input id="n" type="number" aria-label="Number"></p>
`)
	for i := 1; i <= 80; i++ {
		fmt.Fprintf(&b, "<p>Line %d</p>\n", i)
	}
	b.WriteString(`<p><a href="#end">End link</a></p>
<script>
const n = document.getElementById("n");
const say = () => {
  const end = document.documentElement.scrollHeight - innerHeight;
  const at = scrollY < 1 ? "top" : scrollY >= end - 1 ? "bottom" : Math.round(scrollY / innerHeight * 10) / 10 + " screens";
  document.title = "Kario digits: " + at + (n.value ? ", number " + n.value : "");
};
onscroll = n.oninput = say;
</script>
</body></html>`)
	return b.String()
}

// webTestViewport is the viewport page, with a viewport tag or without:
// its title says how many CSS pixels wide it is, whether the user agent is
// a phone's, the text's size, and whether anything is wider than the page,
// in at most 31 characters: the browser's title row on the selftest's
// 40-column screen cuts a longer one before the end, where the case reads.
func webTestViewport(tag bool) string {
	meta, name, short := `<meta name="viewport" content="width=device-width, initial-scale=1">`, "Kario viewport", "Viewport"
	if !tag {
		meta, name, short = "", "Kario viewport, no tag", "No tag"
	}
	return `<!doctype html><html><head><meta charset="utf-8">` + meta + `
<title>` + name + `</title>
<style>
body{font-family:sans-serif;margin:0;background:#fff}
#bar{width:100vw;height:24px;background:#ff9800}
#box{width:200px;height:60px;margin:12px auto;background:#3f51b5}
.mq{margin:4px 8px;padding:2px 6px;background:#f44336;color:#fff}
@media (min-width:360px){#mq360{background:#4caf50}}
@media (min-width:412px){#mq412{background:#4caf50}}
p{margin:6px 8px}
</style></head><body>
<div id="bar"></div>
<div id="box"></div>
<p id="size"></p>
<p class="mq" id="mq360">360 CSS px or wider</p>
<p class="mq" id="mq412">412 CSS px or wider</p>
<p id="ua"></p>
<script>
const say = () => {
  const phone = / Mobile /.test(navigator.userAgent), font = getComputedStyle(document.body).fontSize,
    over = document.documentElement.scrollWidth - innerWidth;
  document.getElementById("size").textContent = innerWidth + " x " + innerHeight + " CSS px, " +
    devicePixelRatio.toFixed(2) + " device px each; text " + font + (over > 0 ? "; " + over + " px wider than the screen" : "");
  document.getElementById("ua").textContent = (phone ? "Phone" : "Desktop") + " user agent: " + navigator.userAgent;
  document.title = "` + short + ` " + innerWidth + "px " + (phone ? "phone" : "desktop") + " " + font + " " +
    (over > 0 ? over + "px too wide" : "fits");
};
say();
onresize = say;
</script>
</body></html>`
}

// webTestOriginDelay is how long the origin test's next page takes: the
// page before it runs on meanwhile, asking to share, and its first ask
// waits a second for the load to have started.
var webTestOriginDelay = 5 * time.Second

// WebKit gives the view the address of a load the page starts only once it
// commits, but the address a redirect goes to at once.
const webTestOrigin = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Origin test</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<h2>Origin test</h2>
<p>This page goes to a page of another site, which comes a few seconds later, and asks to share a text
every 0.1 s meanwhile. The phone must refuse: it would name the other site.</p>
<p id="said"></p>
<script>
const next = location.search == "?direct" ? "http://phone-test-other.localhost:" + location.port + "/web-test/origin/next/" :
  "/web-test/origin/go/";
function ask() {
  phone.call('share.open', {kind: "text", text: "A text of the page being left"}).then(
    () => { document.title = "Origin: shared" },
    e => { document.getElementById("said").textContent = e.message; document.title = "Origin: refused"; setTimeout(ask, 100) });
}
onload = () => { location.href = next; setTimeout(ask, 1000) };
</script>
</body></html>`

const webTestOriginNext = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Next site</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<h2>The next site</h2>
<p>The page before this one asked to share while this one loaded. This page asks to share a text of its own.</p>
<script>
onload = () => phone.call('share.open', {kind: "text", text: "A text of the next site"}).then(
  () => { document.title = "Next site: shared" }, () => { document.title = "Next site: not shared" });
</script>
</body></html>`

// webTestTone is the sound page's tone (audio/testdata/tone660.ogg).
//
//go:embed testdata/tone660.ogg
var webTestTone []byte

// The title stays within the browser's title row on the selftest's
// 40-column screen.
const webTestSound = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Sound: ready</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<p><button type="button" onclick="play()">Play</button></p>
<h2>Kario sound test</h2>
<p>The button plays a second of a tone.</p>
<audio id="tone" src="/web-test/sound/tone.ogg"></audio>
<script>
const tone = document.getElementById("tone");
if (location.search == "?aac") tone.src = "/web-test/mp4/clip/tone660.m4a";
let said = "ready";
function play() {
  if (typeof tone.play != "function") { said = "no media"; return }
  said = "starting";
  try { tone.play().catch(e => { said = "refused " + e.name }) } catch (e) { said = "error " + e.name }
}
tone.onplaying = () => { said = "under way" };
tone.onended = () => { said = "ended at " + tone.currentTime.toFixed(1) + " s" };
tone.onerror = () => { said = "error " + tone.error.code };
setInterval(() => { document.title = "Sound: " + said }, 200);
</script>
</body></html>`

// webTestVideo's title is at most 31 characters, as the viewport page's:
// "WebM played: VP8, VP9+Opus" once both clips played and the codecs are
// what the phone has (canPlayType, which asks GStreamer's elements: AV1
// too, dav1d's; not H.266, which no image and no phone's video decoder
// has, where Theora is every web image's through the base set's meta
// package), otherwise what went wrong. H.264 and HEVC are the MP4 pages'
// to say (/web-test/mp4/), every format the formats page's
// (/web-test/formats/).
const webTestVideo = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>WebM test</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<video src="/web-test/clip.webm" preload="auto" autoplay muted style="width:45%"></video>
<video src="/web-test/clip-vp9.webm" preload="auto" autoplay muted style="width:45%"></video>
<p>A VP8 WebM and a VP9 WebM with Opus sound, played muted.</p>
<script>
const v = [...document.querySelectorAll("video")];
const want = [["VP8+Vorbis", 'video/webm; codecs="vp8, vorbis"'], ["VP9+Opus", 'video/webm; codecs="vp9, opus"'], ["AV1", 'video/webm; codecs="av01.0.05M.08"']];
const never = [["H.266", 'video/mp4; codecs="vvc1.1.L51.CQA.O1+3"']];
const say = () => {
  const bad = v.find(e => e.error);
  if (bad) { document.title = "WebM error " + bad.error.code + ": " + bad.getAttribute("src").split("/").pop(); return }
  if (!v.every(e => e.currentTime > 0.5 && e.readyState >= 2)) {
    document.title = "WebM " + v.map(e => e.currentTime.toFixed(1)).join(", ") + " s"; return
  }
  const no = want.find(([, t]) => v[0].canPlayType(t) != "probably"), yes = never.find(([, t]) => v[0].canPlayType(t) != "");
  document.title = no ? "WebM: no " + no[0] : yes ? "WebM: " + yes[0] + " would play" : "WebM played: VP8, VP9+Opus";
};
v.forEach(e => e.addEventListener("error", say));
setInterval(say, 500);
</script>
</body></html>`

func webTestOriginGo(w http.ResponseWriter, r *http.Request) {
	_, port, _ := net.SplitHostPort(r.Host)
	http.Redirect(w, r, "http://phone-test-other.localhost:"+port+"/web-test/origin/next/", http.StatusFound)
}

func webTestOriginNextPage(w http.ResponseWriter, r *http.Request) {
	select {
	case <-time.After(webTestOriginDelay):
	case <-r.Context().Done():
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(webTestOriginNext))
}

// The links come first: the first key down focuses them.
const webTestCommit = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Commit test</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<p><a id="hold" href="/web-test/commit/hold/">Hold page</a></p>
<h2>Commit test</h2>
<p>The link goes to a page of another site, whose link goes to the next page of that site; leaving, that
page holds the next one back a few seconds. Press Back meanwhile: the page that comes says hello in its own
name.</p>
<script>
document.getElementById("hold").href = "http://phone-test-other.localhost:" + location.port + "/web-test/commit/hold/" + location.search;
</script>
</body></html>`

// The page's pagehide runs as the next page commits, once that page's
// answer has come; from that load's start until then Back takes the
// load's place. WebKit does not pass on a title set there, so a beacon to
// the ?held address says the hold has begun (it leaves while the page
// holds).
const webTestCommitHold = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Commit hold</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<p><a href="/web-test/commit/next/">Next page</a></p>
<h2>Commit hold</h2>
<p>The link goes to the next page of this site, which this page holds back 6 seconds as it leaves.</p>
<script>
const held = new URLSearchParams(location.search).get("held");
addEventListener("pagehide", () => {
  if (held) navigator.sendBeacon(held, "held");
  for (const end = Date.now() + 6000; Date.now() < end;);
});
</script>
</body></html>`

const webTestCommitNext = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Commit next</title>
<script>alert("The page that came")</script></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<h2>Commit next</h2>
<p>This page said hello as it came.</p>
</body></html>`

// The link and the button come first: the first keys down focus them.
const webTestWindows = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Windows test</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<p><a href="/web-test/windows/blank/" target="_blank">Blank window</a></p>
<p><button onclick="window.open('/web-test/windows/opened/')">Open window</button></p>
<h2>Windows test</h2>
<p>The link and the button each open a new window: the browser opens it in a new page, and this page stays.</p>
</body></html>`

// The button opens the sign-in window, which posts to this page as a site's
// sign-in pop-up does: its title then says what came. The window closes
// itself (window.close()) 2 s after it is first shown, so that its own title
// is seen first: it is hidden until the browser shows it.
const webTestOpener = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Opener test</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<p><button onclick="window.open('/web-test/opener/sign-in/')">Sign in</button></p>
<h2>Opener test</h2>
<p>The button opens a sign-in window, which tells this page through window.opener that it signed in.</p>
<script>
addEventListener("message", e => {
  if (e.origin == location.origin) document.title = "Opener test: " + e.data;
});
</script>
</body></html>`

const webTestOpenerSignIn = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Sign-in window</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<h2>Signed in</h2>
<p>This window tells the page that opened it, and closes itself.</p>
<script>
document.title = window.opener ? "Sign-in window with its opener" : "Sign-in window without an opener";
if (window.opener) window.opener.postMessage("signed in", location.origin);
let closing = false;
const shown = () => {
  if (closing || document.visibilityState != "visible") return;
  closing = true;
  setTimeout(() => window.close(), 2000);
};
document.addEventListener("visibilitychange", shown);
shown();
</script>
</body></html>`

func webTestWindowPage(title string) string {
	return `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>` + title + `</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<h2>` + title + `</h2>
<p>A new window of the windows test.</p>
</body></html>`
}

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
	mux.HandleFunc("GET /web-test/form/{$}", webTestFormPage)
	mux.HandleFunc("GET /web-test/form/frame/{$}", page(webTestSignIn, html))
	mux.HandleFunc("GET /web-test/form/framed/{$}", webTestSignInFramedPage)
	mux.HandleFunc("GET /web-test/form/editable/{$}", page(webTestEditable, html))
	mux.HandleFunc("GET /web-test/chat/{$}", page(webTestChat, html))
	mux.HandleFunc("POST /web-test/chat/send", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /web-test/links/frame/{$}", page(webTestLinks, html))
	mux.HandleFunc("GET /web-test/links/framed/{$}", webTestLinksFramedPage)
	mux.HandleFunc("GET /web-test/scroll/{$}", page(webTestScroll(), html))
	mux.HandleFunc("GET /web-test/viewport/{$}", page(webTestViewport(true), html))
	mux.HandleFunc("GET /web-test/viewport/no-tag/{$}", page(webTestViewport(false), html))
	mux.HandleFunc("GET /web-test/line-end/{$}", page(webTestLineEnd, html))
	mux.HandleFunc("GET /web-test/digits/{$}", page(webTestDigits(), html))
	mux.HandleFunc("GET /web-test/slides/{$}", page(webTestSlides, html))
	mux.HandleFunc("GET /web-test/slides/framed/{$}", webTestSlidesFramedPage)
	mux.HandleFunc("GET /web-test/image.png", page(string(webTestImage()), "image/png"))
	mux.Handle("GET /web-test/smooth/", http.StripPrefix("/web-test/smooth", smooth.Handler()))
	mux.Handle("GET /web-test/mp4/", http.StripPrefix("/web-test/mp4", videopages.Handler()))
	mux.Handle("/web-test/formats/", http.StripPrefix("/web-test/formats", formatpage.Handler(testmedia.GuestDir, log.Printf)))
	mux.HandleFunc("GET /web-test/origin/{$}", page(webTestOrigin, html))
	mux.HandleFunc("GET /web-test/origin/go/{$}", webTestOriginGo)
	mux.HandleFunc("GET /web-test/origin/next/{$}", webTestOriginNextPage)
	mux.HandleFunc("GET /web-test/sound/{$}", page(webTestSound, html))
	mux.HandleFunc("GET /web-test/sound/tone.ogg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/ogg")
		http.ServeContent(w, r, "tone.ogg", time.Time{}, bytes.NewReader(webTestTone))
	})
	mux.HandleFunc("GET /web-test/video/{$}", page(webTestVideo, html))
	for name, clip := range map[string][]byte{"clip.webm": testClip, "clip-vp9.webm": testClipVP9} {
		mux.HandleFunc("GET /web-test/"+name, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "video/webm")
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(clip))
		})
	}
	mux.HandleFunc("GET /web-test/commit/{$}", page(webTestCommit, html))
	mux.HandleFunc("GET /web-test/commit/hold/{$}", page(webTestCommitHold, html))
	mux.HandleFunc("GET /web-test/commit/next/{$}", page(webTestCommitNext, html))
	mux.HandleFunc("GET /web-test/windows/{$}", page(webTestWindows, html))
	mux.HandleFunc("GET /web-test/windows/blank/{$}", page(webTestWindowPage("Blank window page"), html))
	mux.HandleFunc("GET /web-test/windows/opened/{$}", page(webTestWindowPage("Opened window page"), html))
	mux.HandleFunc("GET /web-test/opener/{$}", page(webTestOpener, html))
	mux.HandleFunc("GET /web-test/opener/sign-in/{$}", page(webTestOpenerSignIn, html))
	mux.HandleFunc("GET /web-test/map/{$}", page(webMapPage(false), html))
	mux.HandleFunc("GET /web-test/map/framed/{$}", webMapFramed(false))
	mux.HandleFunc("GET /web-test/map/touch/{$}", page(webMapPage(true), html))
	mux.HandleFunc("GET /web-test/map/touch/framed/{$}", webMapFramed(true))
	mux.HandleFunc("GET /web-test/map/tile/{z}/{x}/{y}", webMapTileServe)
	mux.HandleFunc("POST /web-test/map/drawn", webMapDrawn)
	mux.HandleFunc("GET /web-test/site/{n}/{$}", webTestSite)
}

// webTestFormPage is the form page, with what a form sent under the image.
func webTestFormPage(w http.ResponseWriter, r *http.Request) {
	body := webTestForm
	if q := r.URL.Query(); len(q) > 0 {
		var sent []string
		for _, k := range slices.Sorted(maps.Keys(q)) {
			for _, v := range q[k] {
				sent = append(sent, k+"="+v)
			}
		}
		body = strings.Replace(body, "<!--sent-->", `<p id="sent">Sent: `+html.EscapeString(strings.Join(sent, ", "))+`</p>`, 1)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(body))
}
