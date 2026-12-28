// Package videopages is the web view's MP4 pages (14-tui-route-and-app-framework.md
// §5, video): local copies of the three ways the sites' players load a
// video, with clips made for them (clips/make.sh), so that they need no
// network. bilibili's mobile page plays a progressive MP4 in a <video src>
// (H.264 High and AAC-LC, the 360p file, named as bilibili's -16.mp4);
// a DASH player feeds MSE the first video its MediaSource takes (HEVC, then
// H.264) and AAC-LC, each a file of its own read by byte ranges from the
// MPD's initialization range on, as bilibili's desktop player does; AcFun's
// mobile page plays HLS (MPEG-TS segments, H.264 Main and AAC-LC) in the
// browser's own player. The Shell's TestWebSandboxMP4Pages serves them in
// make web-sandbox-test's container, phone-chatsrv on the phone under
// /web-test/mp4/ (45-6t-checklist.md, 46-qcm6490-checklist.md).
//
// Each page plays at its Play button, or as its video is played itself (a
// keypad's OK on the video: the web view's video keys), and says in its
// title what it did,
// "<kind> <what>", within the 31 characters the selftest's title row shows:
// kind is MP4, MSE or HLS; what is "ready" (the DASH page's "loading"
// until MSE has its files), the seconds played, "played:
// <video>+AAC" once half a second played with its picture from where it
// started, "cannot play"
// when the browser takes none of its videos (then what it has of the MP4
// pages without a video decoder, "; AAC MSE HLS" or less), "error <code>"
// for another media error, "refused <name>" for a play() refused, "page
// error <message>" for a script's error. A page asks the browser for its
// video's codecs before it offers to play (canPlayType, MediaSource's
// isTypeSupported): WebKit plays a file it was not asked about anyway,
// by a type guessed from its name, and without a decoder for its picture
// plays its sound alone.
package videopages

import (
	"bytes"
	"embed"
	"net/http"
	"path"
	"strings"
	"time"
)

// The clips' sound is a tone a page of its own, so that a test hearing a
// page's sound knows it is that page's.
const (
	BilibiliHz = 440
	DASHHz     = 550
	HLSHz      = 770
	// ToneHz is tone660.m4a's: a second of the tone alone in AAC-LC,
	// which phone-chatsrv's sound page plays with ?aac.
	ToneHz = 660
)

// Pages are the pages' names, each served at /<name>/; their clips are at
// /clip/<file>.
var Pages = []string{"bilibili", "dash", "hls"}

//go:embed clips/*.mp4 clips/*.m4a clips/*.mpd clips/*.m3u8 clips/*.m2ts
var clips embed.FS

var types = map[string]string{
	".mp4": "video/mp4", ".m4a": "audio/mp4", ".mpd": "application/dash+xml",
	".m3u8": "application/vnd.apple.mpegurl", ".m2ts": "video/mp2t",
}

// Handler serves the pages, their clips and links to the pages at /.
func Handler() http.Handler {
	mux := http.NewServeMux()
	html := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(body))
		}
	}
	mux.HandleFunc("GET /{$}", html(index))
	mux.HandleFunc("GET /bilibili/{$}", html(bilibili))
	mux.HandleFunc("GET /dash/{$}", html(dash))
	mux.HandleFunc("GET /hls/{$}", html(hls))
	mux.HandleFunc("GET /clip/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		kind, ok := types[path.Ext(name)]
		b, err := clips.ReadFile("clips/" + name)
		if !ok || err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", kind)
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(b))
	})
	return mux
}

const index = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>MP4 pages</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<h2>Kario MP4 pages</h2>
<p><a href="bilibili/">bilibili's mobile page: MP4</a></p>
<p><a href="dash/">DASH over MSE</a></p>
<p><a href="hls/">HLS</a></p>
</body></html>`

// player is a page's start: its title (kind page, until its script says
// more), the player (a video with the Play button over it) and what
// follows it in the page. src is the type and codecs of the video's
// source, which the page asks the browser about; "" for a page that asks
// itself (the DASH page, each representation's).
func player(kind, src, video, rest string) string {
	return `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>` + kind + ` page</title>
<style>
body { margin: 0; font-family: sans-serif; background: #fff }
.player { position: relative; width: 100%; aspect-ratio: 16 / 9; background: #000 }
.player video { position: absolute; inset: 0; width: 100%; height: 100% }
.player button { position: absolute; inset: 0; width: 100%; border: 0; background: transparent; color: #fff; font-size: 24px }
.info { margin: 8px }
</style></head>
<body>
<div class="player">` + video + `<button type="button" onclick="play()">Play</button></div>
` + rest + `
<script>` + strings.NewReplacer("{{KIND}}", kind, "{{SRC}}", src).Replace(harness)
}

// harness is every page's script: the title, the Play button, and what
// the browser has of the MP4 pages besides H.264 and HEVC: AAC, MSE and
// HLS (an image without the patented formats, yocto/kas/
// no-patented-codecs.yml, has HLS alone of them). A page sets what
// (the video and the sound it plays) and may say cannot(). A WebKit
// without GStreamer's playback has no media elements (make web-selftest's
// container): there the video has no canPlayType, and nothing plays.
const harness = `
const v = document.querySelector("video"), aac = 'audio/mp4; codecs="mp4a.40.2"', media = typeof v.canPlayType == "function";
let said = "ready", what = "H.264+AAC", from = -1;
const has = () => media ? [v.canPlayType(aac) ? "AAC" : "", window.MediaSource && MediaSource.isTypeSupported(aac) ? "MSE" : "",
  v.canPlayType("application/vnd.apple.mpegurl") ? "HLS" : ""].filter(s => s).join(" ") : "";
const cannot = () => { const h = has(); said = "cannot play" + (h ? "; " + h : "") };
const src = '{{SRC}}';
if (!media || src && !v.canPlayType(src)) cannot();
v.addEventListener("error", () => { if (v.error.code == 4) cannot(); else said = "error " + v.error.code });
v.addEventListener("playing", () => { if (from < 0) from = v.currentTime }); // const-check: ok (the video element's event, not ui.PlayPlaying)
v.addEventListener("play", () => { if (said == "ready") said = "starting" });
addEventListener("error", e => { said = "page error " + e.message });
addEventListener("unhandledrejection", e => { said = "page error " + e.reason });
function play() {
  if (said != "ready") return;
  said = "starting";
  v.play().catch(e => { if (said == "starting") said = "refused " + e.name });
}
setInterval(() => {
  if (said == "starting" && from >= 0 && v.currentTime - from > 0.5 && v.readyState >= 2) said = "played: " + what;
  document.title = "{{KIND}} " + (said == "starting" ? v.currentTime.toFixed(1) + " s" : said);
}, 200);
`

var bilibili = player("MP4", `video/mp4; codecs="avc1.64001E, mp4a.40.2"`,
	`<video class="mplayer-video" src="../clip/bilibili-1-16.mp4" preload="metadata" playsinline webkit-playsinline x5-playsinline></video>`,
	`<div class="info"><h1 style="font-size:18px">bilibili's mobile video page, as it plays a video</h1>
<p>A progressive MP4 in the page's video element: H.264 High and AAC-LC, the 360p file (-16.mp4).</p></div>`) + `
</script>
</body></html>`

var dash = player("MSE", "", `<video playsinline></video>`,
	`<div class="info"><h1 style="font-size:18px">A DASH player over MSE</h1>
<p>HEVC or H.264, the first the browser takes, and AAC-LC, each a file read by byte ranges.</p></div>`) + `
const names = {hvc1: "HEVC", hev1: "HEVC", avc1: "H.264", avc3: "H.264"};
const type = (set, rep) => (rep.getAttribute("mimeType") || set.getAttribute("mimeType")) +
  '; codecs="' + (rep.getAttribute("codecs") || set.getAttribute("codecs")) + '"';
async function feed(ms, mpd, set, rep) {
  const sb = ms.addSourceBuffer(type(set, rep)), url = new URL(rep.querySelector("BaseURL").textContent, mpd);
  const end = +rep.querySelector("Initialization").getAttribute("range").split("-")[1];
  for (const range of ["0-" + end, (end + 1) + "-"]) {
    const r = await fetch(url, {headers: {Range: "bytes=" + range}});
    if (r.status != 206) throw "bytes " + range + ": HTTP " + r.status;
    sb.appendBuffer(await r.arrayBuffer());
    await new Promise(done => sb.addEventListener("updateend", done, {once: true}));
  }
}
async function load() {
  if (!media || !window.MediaSource) { cannot(); return }
  said = "loading";
  const mpd = new URL("../clip/dash.mpd", location);
  const doc = new DOMParser().parseFromString(await (await fetch(mpd)).text(), "application/xml");
  const picked = [...doc.querySelectorAll("AdaptationSet")].map(set =>
    [set, [...set.querySelectorAll("Representation")].find(rep => MediaSource.isTypeSupported(type(set, rep)))]);
  if (picked.some(([, rep]) => !rep)) { cannot(); return }
  const video = picked.map(([set, rep]) => (rep.getAttribute("codecs") || set.getAttribute("codecs")).slice(0, 4)).find(c => names[c]);
  what = names[video] + "+AAC";
  const ms = new MediaSource();
  v.src = URL.createObjectURL(ms);
  await new Promise(open => ms.addEventListener("sourceopen", open, {once: true}));
  await Promise.all(picked.map(([set, rep]) => feed(ms, mpd, set, rep)));
  ms.endOfStream();
  if (said == "loading") said = "ready";
}
load();
</script>
</body></html>`

var hls = player("HLS", `application/vnd.apple.mpegurl; codecs="avc1.4D401E, mp4a.40.2"`,
	`<video src="../clip/hls.m3u8" preload="metadata" playsinline></video>`,
	`<div class="info"><h1 style="font-size:18px">AcFun's mobile page, as it plays HLS</h1>
<p>MPEG-TS segments of a second, H.264 Main and AAC-LC, in the browser's own player.</p></div>`) + `
</script>
</body></html>`
