// Package smooth is the pages the web view's smoothness is measured on
// (14-tui-route-and-app-framework.md §5, smoothness): the kinds a video site
// has, a feed of covers, a long comment list, an article, search results and
// an animation, with their pictures, all served from here so that they need
// no network. The Shell's TestWebSandboxSmooth serves them in make
// web-sandbox-test's container, phone-chatsrv on the phone under
// /web-test/smooth/ (45-6t-checklist.md §14.128).
package smooth

import (
	"bytes"
	"cmp"
	"fmt"
	"image"
	"image/jpeg"
	"math/rand"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Pages are the pages' names, in the order they are measured.
var Pages = []string{"feed", "comments", "news", "search", "anim"}

// Names are the pages' names in the order they are measured: Pages, then
// the page of each of videos.
func Names(videos ...string) []string {
	names := slices.Clip(Pages)
	for _, f := range videos {
		names = append(names, videoName(f))
	}
	return names
}

// videoName is the name of the page playing the file f:
// video-<its name without the extension>.
func videoName(f string) string {
	base := filepath.Base(f)
	return "video-" + strings.TrimSuffix(base, filepath.Ext(base))
}

// Handler serves each page at /<name>, their pictures at /img/<kind><n>.jpg
// and links to the pages at /. Each of videos, a file's path, is served at
// /clip/<its file name> with its type, and played by its page (Names). The
// pages and the pictures are made at the first request and kept.
func Handler(videos ...string) http.Handler {
	return &handler{videos: videos}
}

type handler struct {
	videos []string
	once   sync.Once
	pics   map[string][][]byte
	pages  map[string]string
	clips  map[string]string // the videos' paths by the name each is served at
}

var picPath = regexp.MustCompile(`^/img/([a-z]+)(\d+)\.jpg$`)

func (h *handler) make() {
	sizes := map[string][2]int{"banner": {960, 420}, "card": {480, 270}, "avatar": {96, 96}, "figure": {1280, 720}, "thumb": {320, 180}}
	h.pics = map[string][][]byte{}
	for kind, wh := range sizes {
		for k := 0; k < 6; k++ {
			h.pics[kind] = append(h.pics[kind], picture(wh[0], wh[1], int64(len(kind)*100+k)))
		}
	}
	h.pages = map[string]string{
		"feed":     feed(rand.New(rand.NewSource(1))),
		"comments": comments(rand.New(rand.NewSource(2))),
		"news":     news(rand.New(rand.NewSource(3))),
		"search":   search(rand.New(rand.NewSource(4))),
		"anim":     anim,
	}
	h.clips = map[string]string{}
	for _, f := range h.videos {
		base := filepath.Base(f)
		h.clips[base] = f
		h.pages[videoName(f)] = strings.Replace(videoPage, "SRC", "clip/"+url.PathEscape(base), 1)
	}
	h.pages[""] = h.index()
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.once.Do(h.make)
	w.Header().Set("Cache-Control", "max-age=3600")
	if m := picPath.FindStringSubmatch(r.URL.Path); m != nil && h.pics[m[1]] != nil {
		n, _ := strconv.Atoi(m[2])
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(h.pics[m[1]][n%len(h.pics[m[1]])])
		return
	}
	if f, ok := h.clips[strings.TrimPrefix(r.URL.Path, "/clip/")]; ok {
		w.Header().Set("Content-Type", cmp.Or(videoTypes[filepath.Ext(f)], "application/octet-stream"))
		http.ServeFile(w, r, f)
		return
	}
	page, ok := h.pages[strings.TrimPrefix(r.URL.Path, "/")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(page))
}

// index links the pages, the first link first: the first key down focuses
// it.
func (h *handler) index() string {
	var b strings.Builder
	b.WriteString(head("Kario smoothness pages", `a{display:block;margin:8px;padding:12px 8px;border-radius:6px;background:#fff;color:#00699d;font-size:18px}p{margin:8px}`))
	for _, p := range Names(h.videos...) {
		fmt.Fprintf(&b, "<a href=%s>%s</a>", p, p)
	}
	b.WriteString("<p>Each page needs no network: the phone serves it itself. Scrolled with the keys or flung with a finger, the web view writes how smoothly its frames came to its log.</p></body></html>")
	return b.String()
}

// picture is a picture JPEG keeps about as big and as slow to decode as a
// photo's: gradients under noise.
func picture(w, h int, seed int64) []byte {
	rnd := rand.New(rand.NewSource(seed))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	base := [3]int{rnd.Intn(256), rnd.Intn(256), rnd.Intn(256)}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			o := img.PixOffset(x, y)
			for c := 0; c < 3; c++ {
				v := base[c] + (x*(c+1)*97/w+y*(3-c)*61/h)%128 + rnd.Intn(40) - 20
				img.Pix[o+c] = uint8(min(255, max(0, v)))
			}
			img.Pix[o+3] = 255
		}
	}
	var b bytes.Buffer
	_ = jpeg.Encode(&b, img, &jpeg.Options{Quality: 80})
	return b.Bytes()
}

// text is n characters of a Chinese site's text: CJK ideographs with Latin
// words and full stops among them.
func text(rnd *rand.Rand, n int) string {
	var b strings.Builder
	for k := 0; k < n; k++ {
		switch d := rnd.Intn(24); {
		case d == 0:
			b.WriteString(" Kario 4G ")
		case d == 1:
			b.WriteRune(0x3002)
		default:
			b.WriteRune(rune(0x4e00 + rnd.Intn(0x2000)))
		}
	}
	return b.String()
}

func head(title, css string) string {
	return `<!doctype html><html><head><meta charset=utf-8><meta name=viewport content="width=device-width,initial-scale=1"><title>` + title +
		`</title><style>body{margin:0;font:14px sans-serif;background:#f1f2f3;color:#18191c}` + css + `</style></head><body>`
}

// feed is a video site's home page: a sticky blurred header, a sliding
// banner and 240 covers in two columns, loaded as they come near.
func feed(rnd *rand.Rand) string {
	var b strings.Builder
	b.WriteString(head("feed", `header{position:sticky;top:0;z-index:2;height:44px;display:flex;align-items:center;padding:0 8px;background:rgba(255,255,255,.8);backdrop-filter:blur(8px);box-shadow:0 1px 4px rgba(0,0,0,.15)}
header i{flex:1;height:28px;border-radius:14px;background:#e3e5e7}
.banner{overflow:hidden;margin:8px;border-radius:8px}
.banner div{display:flex;width:400%;animation:slide 12s infinite}
.banner img{width:25%;aspect-ratio:16/7;object-fit:cover}
@keyframes slide{0%,20%{transform:none}25%,45%{transform:translateX(-25%)}50%,70%{transform:translateX(-50%)}75%,95%{transform:translateX(-75%)}100%{transform:none}}
.grid{display:grid;grid-template-columns:1fr 1fr;gap:8px;padding:0 8px}
.card{position:relative;background:#fff;border-radius:6px;overflow:hidden;box-shadow:0 1px 3px rgba(0,0,0,.12)}
.card img{width:100%;aspect-ratio:16/9;display:block;object-fit:cover}
.card em{position:absolute;right:4px;top:4px;padding:0 4px;border-radius:3px;background:rgba(0,0,0,.6);color:#fff;font:11px sans-serif}
.card p{margin:4px 6px;display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;line-height:1.4}
.card small{display:block;margin:0 6px 6px;color:#9499a0}`))
	b.WriteString("<header><i></i></header><div class=banner><div>")
	for k := 0; k < 4; k++ {
		fmt.Fprintf(&b, "<img src=img/banner%d.jpg>", k)
	}
	b.WriteString("</div></div><div class=grid>")
	for k := 0; k < 240; k++ {
		fmt.Fprintf(&b, "<div class=card><img loading=lazy src=img/card%d.jpg><em>%d:%02d</em><p>%s</p><small>%s %d.%d</small></div>",
			k, rnd.Intn(20), rnd.Intn(60), text(rnd, 10+rnd.Intn(30)), text(rnd, 4), rnd.Intn(100), rnd.Intn(10))
	}
	b.WriteString("</div></body></html>")
	return b.String()
}

// comments is a video's comments: 1500 with round avatars, every fourth
// with replies.
func comments(rnd *rand.Rand) string {
	var b strings.Builder
	b.WriteString(head("comments", `.c{display:flex;padding:10px 8px;border-bottom:1px solid #e3e5e7;background:#fff}
.c img{width:36px;height:36px;border-radius:50%;margin-right:8px;flex:none}
.c b{color:#fb7299;font-size:13px}.c p{margin:4px 0;line-height:1.5}.c small{color:#9499a0}
.r{margin-top:6px;background:#f6f7f8;border-radius:4px;padding:6px;font-size:13px}`))
	for k := 0; k < 1500; k++ {
		fmt.Fprintf(&b, "<div class=c><img loading=lazy src=img/avatar%d.jpg><div><b>user%d</b><p>%s</p><small>%d-%02d %d</small>",
			k, k, text(rnd, 20+rnd.Intn(130)), 1+rnd.Intn(12), 1+rnd.Intn(28), rnd.Intn(5000))
		if k%4 == 0 {
			b.WriteString("<div class=r>")
			for j := 0; j < 2+rnd.Intn(2); j++ {
				fmt.Fprintf(&b, "<p><b>user%d</b> %s</p>", rnd.Intn(9999), text(rnd, 10+rnd.Intn(50)))
			}
			b.WriteString("</div>")
		}
		b.WriteString("</div></div>")
	}
	b.WriteString("</body></html>")
	return b.String()
}

// news is a long article with a picture every seventh paragraph.
func news(rnd *rand.Rand) string {
	var b strings.Builder
	b.WriteString(head("news", `article{background:#fff;padding:8px 12px}h1{font-size:22px;line-height:1.3}
p{line-height:1.7;font-size:16px}figure{margin:12px 0}figure img{width:100%;display:block;border-radius:4px}figcaption{color:#61666d;font-size:12px}`))
	fmt.Fprintf(&b, "<article><h1>%s</h1>", text(rnd, 24))
	for k := 0; k < 100; k++ {
		fmt.Fprintf(&b, "<p>%s</p>", text(rnd, 60+rnd.Intn(140)))
		if k%7 == 3 {
			fmt.Fprintf(&b, "<figure><img loading=lazy src=img/figure%d.jpg><figcaption>%s</figcaption></figure>", k, text(rnd, 16))
		}
	}
	b.WriteString("</article></body></html>")
	return b.String()
}

// search is 80 results: a cover, the title with the words found marked,
// two lines of text and tags.
func search(rnd *rand.Rand) string {
	var b strings.Builder
	b.WriteString(head("search", `.s{display:flex;gap:8px;padding:8px;background:#fff;border-bottom:1px solid #e3e5e7}
.s img{width:40%;aspect-ratio:16/9;border-radius:4px;flex:none;object-fit:cover}
.s h3{margin:0;font-size:14px;font-weight:normal;line-height:1.4}.s em{color:#f25d8e;font-style:normal}
.s p{margin:4px 0;color:#61666d;font-size:12px;display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden}
.s span{display:inline-block;margin:2px 4px 0 0;padding:0 6px;border-radius:9px;background:#f1f2f3;font-size:11px}`))
	for k := 0; k < 80; k++ {
		fmt.Fprintf(&b, "<div class=s><img loading=lazy src=img/thumb%d.jpg><div><h3>%s<em>%s</em>%s</h3><p>%s</p>", k,
			text(rnd, 6), text(rnd, 3), text(rnd, 12), text(rnd, 80))
		for j := 0; j < 3; j++ {
			fmt.Fprintf(&b, "<span>%s</span>", text(rnd, 3))
		}
		b.WriteString("</div></div>")
	}
	b.WriteString("</body></html>")
	return b.String()
}

// anim draws 150 moving discs on a canvas the page's size every animation
// frame, and puts how many frames it drew in the last second in its title:
// a page that changes all over all the time, as a video does.
const anim = `<!doctype html><html><head><meta name=viewport content="width=device-width,initial-scale=1"><title>anim</title>
<style>body{margin:0}canvas{display:block;width:100vw;height:100vh}</style></head><body><canvas></canvas><script>
const c = document.querySelector('canvas'), g = c.getContext('2d'), d = devicePixelRatio
c.width = innerWidth * d; c.height = innerHeight * d
const b = Array.from({length: 150}, (_, i) => ({x: Math.random() * c.width, y: Math.random() * c.height, vx: Math.random() * 8 - 4, vy: Math.random() * 8 - 4, h: i * 7 % 360}))
let n = 0, t0 = performance.now()
function f(t) {
  g.fillStyle = '#102030'; g.fillRect(0, 0, c.width, c.height)
  for (const o of b) {
    o.x = (o.x + o.vx * d + c.width) % c.width; o.y = (o.y + o.vy * d + c.height) % c.height
    g.fillStyle = 'hsl(' + o.h + ',80%,60%)'; g.beginPath(); g.arc(o.x, o.y, 12 * d, 0, 7); g.fill()
  }
  n++
  if (t - t0 >= 1000) { document.title = 'anim ' + n; n = 0; t0 = t }
  requestAnimationFrame(f)
}
requestAnimationFrame(f)
</script></body></html>`

// videoTypes are the videos' types as a site serves them.
var videoTypes = map[string]string{".webm": "video/webm", ".mp4": "video/mp4", ".mkv": "video/x-matroska", ".ogv": "video/ogg"}

// videoPage plays SRC muted in a loop, as a site's page does, and puts in
// its title every second its size, how far it played, the frames it played
// and dropped and (where the engine says) handed on to be shown, or the
// error that stopped it ("video: no media" where media is off).
const videoPage = `<!doctype html><html><head><meta name=viewport content="width=device-width,initial-scale=1"><title>video</title>
<style>body{margin:0;background:#000}video{width:100%;display:block}</style></head><body><video src="SRC" autoplay muted loop playsinline></video>
<p style="color:#fff;height:2000px">-</p><script>
const v = document.querySelector('video')
let shown = -1
if (v.requestVideoFrameCallback) {
  const f = (t, m) => { shown = m.presentedFrames; v.requestVideoFrameCallback(f) }
  v.requestVideoFrameCallback(f)
}
const say = () => {
  if (!('canPlayType' in v)) { document.title = 'video: no media'; return }
  if (v.error) { document.title = 'video error ' + v.error.code + ': ' + v.error.message; return }
  const q = v.getVideoPlaybackQuality ? v.getVideoPlaybackQuality() : null
  document.title = 'video ' + v.videoWidth + 'x' + v.videoHeight + ', ' + v.currentTime.toFixed(1) + ' s, ' +
    (q ? q.totalVideoFrames + ' frames, ' + q.droppedVideoFrames + ' dropped' : 'frames not counted') + (shown >= 0 ? ', ' + shown + ' presented' : '')
}
v.addEventListener('error', say)
setInterval(say, 1000)
</script></body></html>`
