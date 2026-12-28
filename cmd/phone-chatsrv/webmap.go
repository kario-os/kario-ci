package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// The map page (/web-test/map/): a map of a few stops in the middle of
// Beijing on tiles this server draws (no network), for what a commuter does
// with a map in the browser: pan with the arrow keys or a finger, zoom with
// + and - (# and * on a 12-key pad), OK on the stop under the cross opens
// its card, a stop searched for by its name too, and Where am I asks the
// browser for the phone's position (navigator.geolocation), its label
// saying what the browser says the page may (navigator.permissions: "Where
// am I · ask", "· allowed", "· blocked"); the touch-only map
// (/web-test/map/touch/) is the same map panned by a finger alone. Its
// title says what it shows in at most 31 characters, the browser's title
// row on the selftest's 40-column screen:
//
//	Map <lat>,<lon> z<zoom>   the centre, to 5 decimals
//	Stop: <name>              a stop's card is open
//	Locating…                 Where am I is waiting for the position
//	You <lat>,<lon>           the map went to the position (until it moves)
//	Location: <what>          no position: denied, unavailable, timed out
//
// The arrow keys move the centre webMapStep CSS pixels whatever the zoom,
// so the centre a case waits for does not depend on the screen.
//
// The framed map (/web-test/map/framed/) is the map page of another site
// (phone-test-other.localhost) in a frame allowed the location
// (allow="geolocation"), as a page embeds a map; the phone's keys stay in
// the top page, so its own Where am I is the frame's, and it says what the
// map says:
//
//	Framed map · <may>        the map's Where am I label: ask, allowed, blocked
//	Frame: <title>            what the map's Where am I said (until the map moves)
//
// The framed touch-only map (/web-test/map/touch/framed/) is the touch-only
// map of the other site in a frame filling the page, as a page embeds a
// map a finger pans; the finger's drags are the frame's, and the page's
// title says where the map is, as the map tells it:
//
//	Framed <lat>,<lon> z<zoom>  the map's centre, to 5 decimals

// The tiles are the web's (z/x/y, 256 pixels a side, Web Mercator): streets
// a block apart, a block a park or water by a hash of where it is. A block
// is webMapBlock pixels a side at zoom webMapZ, twice that a zoom in, so a
// park stays where it was as the map zooms. Below webMapMinZ a tile is
// plain land.
const (
	webMapTile  = 256
	webMapZ     = 15
	webMapBlock = 64
	webMapMinZ  = 10
	webMapMaxZ  = 20
	webMapStep  = 64
)

var webMapPalette = color.Palette{
	color.RGBA{0xf2, 0xef, 0xe9, 0xff}, // land
	color.RGBA{0xff, 0xff, 0xff, 0xff}, // street
	color.RGBA{0xc8, 0xe6, 0xc9, 0xff}, // park
	color.RGBA{0xaa, 0xd3, 0xdf, 0xff}, // water
}

const (
	webMapLand = iota
	webMapStreet
	webMapPark
	webMapWater
)

// webMapStop is a stop on the map: its name in Chinese (for typing into the
// search field with the system's input method) and in English (the card's
// title), where it is, and what stops there.
type webMapStop struct {
	Zh    string  `json:"zh"`
	En    string  `json:"en"`
	Lat   float64 `json:"lat"`
	Lon   float64 `json:"lon"`
	Lines string  `json:"lines"`
}

// The first stop is where the map starts and where the simulated receiver
// is (location.SimLat, SimLon).
var webMapStops = []webMapStop{
	{"\u5929\u5b89\u95e8", "Tiananmen", 39.9087, 116.3975, "Buses 1, 2, 52, 120"},
	{"\u5929\u5b89\u95e8\u4e1c", "Tiananmen East", 39.9078, 116.4013, "Metro line 1 · buses 1, 2, 52"},
	{"\u5929\u5b89\u95e8\u897f", "Tiananmen West", 39.9073, 116.3916, "Metro line 1 · buses 1, 5, 52"},
	{"\u524d\u95e8", "Qianmen", 39.9002, 116.3977, "Metro line 2 · buses 2, 5, 120"},
	{"\u738b\u5e9c\u4e95", "Wangfujing", 39.9081, 116.4115, "Metro line 1 · buses 103, 104"},
	{"\u897f\u5355", "Xidan", 39.9072, 116.3743, "Metro lines 1, 4 · buses 1, 10"},
}

// webMapBlockKind is what the block bx, by (counted at webMapZ) is.
func webMapBlockKind(bx, by int64) uint8 {
	h := uint64(bx)*0x9e3779b97f4a7c15 ^ uint64(by)*0xc2b2ae3d27d4eb4f
	h ^= h >> 29
	switch h % 16 {
	case 0:
		return webMapWater
	case 1, 2:
		return webMapPark
	}
	return webMapLand
}

// webMapTileImage draws tile z/x/y as a PNG.
func webMapTileImage(z, x, y int) []byte {
	img := image.NewPaletted(image.Rect(0, 0, webMapTile, webMapTile), webMapPalette)
	if z >= webMapMinZ {
		block := webMapBlock * math.Ldexp(1, z-webMapZ)
		street := max(1, block/16)
		for py := range webMapTile {
			wy := float64(y*webMapTile + py)
			by := math.Floor(wy / block)
			for px := range webMapTile {
				wx := float64(x*webMapTile + px)
				bx := math.Floor(wx / block)
				kind := webMapBlockKind(int64(bx), int64(by))
				if wx-bx*block < street || wy-by*block < street {
					kind = webMapStreet
				}
				img.SetColorIndex(px, py, kind)
			}
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// webMapTileServe answers /web-test/map/tile/{z}/{x}/{y}.png.
func webMapTileServe(w http.ResponseWriter, r *http.Request) {
	z, errZ := strconv.Atoi(r.PathValue("z"))
	x, errX := strconv.Atoi(r.PathValue("x"))
	name, isPNG := strings.CutSuffix(r.PathValue("y"), ".png")
	y, errY := strconv.Atoi(name)
	if errZ != nil || errX != nil || errY != nil || !isPNG || z < 0 || z > webMapMaxZ || x < 0 || y < 0 || x >= 1<<z || y >= 1<<z {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(webMapTileImage(z, x, y))
}

// webMapDrawn logs what the map page says of its first screen of tiles: how
// long after the page began they had all come (the selftest's log has how
// slowly a phone paints a map at first).
func webMapDrawn(w http.ResponseWriter, r *http.Request) {
	ms, err := strconv.Atoi(r.URL.Query().Get("ms"))
	if err != nil || ms < 0 {
		http.Error(w, "ms: a number of milliseconds", http.StatusBadRequest)
		return
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("tiles"))
	log.Printf("web-test map: the first screen of tiles (%d) had come %d ms after the page began (%s)", n, ms, r.UserAgent())
	w.WriteHeader(http.StatusNoContent)
}

// webMapPage is the map page with its stops; touch: the touch-only map
// (/web-test/map/touch/), which pans under a finger and no other way.
func webMapPage(touch bool) string {
	stops, _ := json.Marshal(webMapStops)
	r := strings.NewReplacer("{{STOPS}}", string(stops), "{{STEP}}", strconv.Itoa(webMapStep), "{{TILE}}", strconv.Itoa(webMapTile),
		"{{TOUCH}}", strconv.FormatBool(touch))
	return r.Replace(webMapHTML)
}

// webMapFramed answers /web-test/map/framed/: the map page of the other
// site, on this server's port, in a frame; touch: /web-test/map/touch/framed/,
// the touch-only map's.
func webMapFramed(touch bool) http.HandlerFunc {
	html, path := webMapFramedHTML, "/web-test/map/"
	if touch {
		html, path = webMapTouchFramedHTML, "/web-test/map/touch/"
	}
	return func(w http.ResponseWriter, r *http.Request) {
		_, port, _ := net.SplitHostPort(r.Host)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(strings.ReplaceAll(html, "{{MAP}}", "http://phone-test-other.localhost:"+port+path)))
	}
}

// Where am I comes first: the first key down focuses it.
const webMapFramedHTML = `<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Framed map</title>
<style>
html,body{height:100%;margin:0}
body{font-family:sans-serif;display:flex;flex-direction:column;background:#fff}
#locate{margin:3px 4px;align-self:flex-start}
iframe{flex:1;border:0;border-top:3px solid #3f51b5}
</style></head><body>
<button id="locate" type="button">Where am I</button>
<iframe id="map" src="{{MAP}}" allow="geolocation" title="Map"></iframe>
<script>
const map = document.getElementById("map"), locate = document.getElementById("locate");
let said = "", may = "";
addEventListener("message", e => {
  const m = e.data;
  if (e.source !== map.contentWindow || !m || typeof m.said !== "string" || typeof m.may !== "string") return;
  if (m.may !== may) document.title = "Framed map" + (m.may ? " · " + m.may : "");
  if (m.said !== said) document.title = m.said ? "Frame: " + m.said : "Framed map" + (m.may ? " · " + m.may : "");
  said = m.said;
  may = m.may;
  locate.textContent = "Where am I" + (may ? " · " + may : "");
});
locate.addEventListener("click", () => map.contentWindow.postMessage("locate", "*"));
</script>
</body></html>`

const webMapTouchFramedHTML = `<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Framed map</title>
<style>
html,body{height:100%;margin:0}
iframe{display:block;width:100%;height:100%;border:0}
</style></head><body>
<iframe id="map" src="{{MAP}}" title="Map"></iframe>
<script>
const map = document.getElementById("map");
addEventListener("message", e => {
  if (e.source === map.contentWindow && e.data && typeof e.data.where === "string") document.title = "Framed " + e.data.where;
});
</script>
</body></html>`

// The map takes the keys itself (a tabindex, its own keydown): the phone's
// browser gives them to it while its focus ring is on it. A finger's drag
// pans it, as the pointer events of type touch the finger comes as in a
// phone's browser (touch-action: none: the browser pans nothing there), a
// mouse's drag too, a touchpad's scroll (wheel events) too; a tap is a
// click. The touch-only map pans by a finger's pointer events alone, not
// by the wheel, a mouse or the arrows, so that a finger it follows came as
// a touchscreen's. A stop's card is a history entry: Back closes it.
const webMapHTML = `<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Map</title>
<style>
html,body{height:100%;margin:0}
body{font-family:sans-serif;display:flex;flex-direction:column;background:#fff}
form{margin:4px}
#q{width:100%;box-sizing:border-box;font-size:15px}
#found{max-height:30%;overflow:auto}
#found button{display:block;width:100%;text-align:left;margin:1px 0}
#view{position:relative;flex:1;min-height:60px}
#map{position:absolute;left:0;top:0;right:0;bottom:0;overflow:hidden;background:#f2efe9;touch-action:none}
#tiles img{position:absolute;width:{{TILE}}px;height:{{TILE}}px;user-select:none}
.stop{position:absolute;width:36px;height:36px;margin:-18px 0 0 -18px;cursor:pointer}
.stop::before{content:"";position:absolute;left:11px;top:11px;width:10px;height:10px;border:2px solid #fff;
  border-radius:50%;background:#d32f2f}
.stop::after{content:attr(data-name);position:absolute;left:28px;top:9px;font-size:11px;white-space:nowrap;
  background:rgba(255,255,255,.8)}
#you{position:absolute;width:14px;height:14px;margin:-9px 0 0 -9px;border:2px solid #fff;border-radius:50%;
  background:#1976d2;pointer-events:none}
#cross{position:absolute;left:50%;top:50%;width:16px;height:16px;margin:-8px 0 0 -8px;pointer-events:none;
  background:linear-gradient(#333,#333) center/2px 100% no-repeat,linear-gradient(#333,#333) center/100% 2px no-repeat}
#card{position:absolute;left:0;right:0;bottom:0;background:#fff;border-top:3px solid #3f51b5;padding:4px 6px;font-size:13px}
#card b{font-size:14px}
#bar{display:flex;align-items:center;gap:6px;margin:3px 4px}
#at{flex:1;font-size:11px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
#why{margin:0 4px 3px;font-size:11px;color:#b71c1c}
</style></head><body>
<form id="find"><input id="q" type="search" placeholder="Search stops" autocomplete="off"></form>
<div id="found"></div>
<div id="view">
<div id="map" tabindex="0" role="application" aria-label="Map"><div id="tiles"></div><div id="pins"></div>
<div id="you" hidden></div><div id="cross"></div></div>
<div id="card" hidden></div>
</div>
<div id="bar"><button id="locate" type="button">Where am I</button><span id="at"></span></div>
<p id="why" hidden></p>
<script>
const STOPS = {{STOPS}}, T = {{TILE}}, STEP = {{STEP}}, ZMIN = 12, ZMAX = 18, TOUCH_ONLY = {{TOUCH}};
const $ = id => document.getElementById(id);
const map = $("map"), tiles = $("tiles"), pins = $("pins"), you = $("you"), card = $("card"), at = $("at"), why = $("why"),
  q = $("q"), found = $("found");
const size = z => T * 2 ** z;
const toPx = (lat, lon, z) => {
  const s = Math.sin(lat * Math.PI / 180);
  return [(lon + 180) / 360 * size(z), (0.5 - Math.log((1 + s) / (1 - s)) / (4 * Math.PI)) * size(z)];
};
const toLL = (x, y, z) => [Math.atan(Math.sinh(Math.PI * (1 - 2 * y / size(z)))) * 180 / Math.PI, x / size(z) * 360 - 180];
let z = 15, [cx, cy] = toPx(STOPS[0].lat, STOPS[0].lon, z), shown = -1, me = null, said = "", drawn = 0;

// The title and the line under the map say what the map shows; said is
// what Where am I said, until the map moves. In a frame the map tells the
// page above what Where am I said and says, and where the map is.
let may = "", told = "";
function say() {
  const [lat, lon] = toLL(cx, cy, z), centre = lat.toFixed(5) + "," + lon.toFixed(5), where = centre + " z" + z;
  document.title = shown >= 0 ? "Stop: " + STOPS[shown].en : said || "Map " + where;
  at.textContent = "Centre " + centre + " · zoom " + z + (me ? " · you ±" + Math.round(me.acc) + " m" : "") +
    (drawn ? " · tiles in " + drawn + " ms" : "");
  if (window !== window.top && told !== said + "\n" + may + "\n" + where) {
    told = said + "\n" + may + "\n" + where;
    parent.postMessage({ said: said, may: may, where: where }, "*");
  }
}

// Where am I says what the browser says the page may (the system's answer
// for the site, nobody asked), and again when a request learns another.
if (navigator.permissions) navigator.permissions.query({ name: "geolocation" }).then(s => {
  const shows = () => {
    may = { granted: "allowed", denied: "blocked", prompt: "ask" }[s.state] || "";
    $("locate").textContent = "Where am I" + (may ? " · " + may : "");
    say();
  };
  s.onchange = shows;
  shows();
}, () => {});
addEventListener("message", e => {
  if (e.source === parent && parent !== window && e.data === "locate") $("locate").click();
});

// The tiles under the map, those already there kept; drawn: when the first
// screenful had all come (ms after the page began), which the server logs.
const imgs = new Map();
function loaded() {
  if (drawn || ![...imgs.values()].every(i => i.complete)) return;
  drawn = Math.round(performance.now());
  say();
  if (navigator.sendBeacon) navigator.sendBeacon("/web-test/map/drawn?ms=" + drawn + "&tiles=" + imgs.size);
}
function draw() {
  const w = map.clientWidth, h = map.clientHeight, x0 = cx - w / 2, y0 = cy - h / 2, n = 2 ** z, keep = new Set();
  for (let ty = Math.floor(y0 / T); ty <= Math.floor((y0 + h) / T); ty++) {
    if (ty < 0 || ty >= n) continue;
    for (let tx = Math.floor(x0 / T); tx <= Math.floor((x0 + w) / T); tx++) {
      const key = z + "/" + tx + "/" + ty;
      let img = imgs.get(key);
      if (!img) {
        img = new Image(T, T);
        img.alt = "";
        img.draggable = false;
        img.onload = img.onerror = loaded;
        img.src = "/web-test/map/tile/" + z + "/" + ((tx % n) + n) % n + "/" + ty + ".png";
        imgs.set(key, img);
        tiles.appendChild(img);
      }
      img.style.left = Math.round(tx * T - x0) + "px";
      img.style.top = Math.round(ty * T - y0) + "px";
      keep.add(key);
    }
  }
  for (const [key, img] of imgs) if (!keep.has(key)) { img.remove(); imgs.delete(key); }
  pins.textContent = "";
  STOPS.forEach((s, i) => {
    const [x, y] = toPx(s.lat, s.lon, z), l = x - x0, t = y - y0;
    if (l < -40 || t < -40 || l > w + 40 || t > h + 40) return;
    const p = document.createElement("div");
    p.className = "stop";
    p.dataset.i = i;
    p.dataset.name = s.zh;
    p.style.left = l + "px";
    p.style.top = t + "px";
    pins.appendChild(p);
  });
  you.hidden = !me;
  if (me) {
    const [x, y] = toPx(me.lat, me.lon, z);
    you.style.left = x - x0 + "px";
    you.style.top = y - y0 + "px";
  }
  say();
}

function panTo(x, y) {
  cx = x;
  cy = Math.min(Math.max(y, 0), size(z));
  said = "";
  draw();
}
const move = (dx, dy) => panTo(cx + dx, cy + dy);
function zoom(d) {
  const to = Math.min(Math.max(z + d, ZMIN), ZMAX);
  if (to === z) return;
  cx *= 2 ** (to - z);
  cy *= 2 ** (to - z);
  z = to;
  said = "";
  draw();
}
// The stop under the cross, -1 for none.
function under() {
  let best = -1, far = 24;
  STOPS.forEach((s, i) => {
    const [x, y] = toPx(s.lat, s.lon, z), d = Math.hypot(x - cx, y - cy);
    if (d < far) { far = d; best = i; }
  });
  return best;
}

function show(i) {
  shown = i;
  card.hidden = i < 0;
  if (i >= 0) {
    const s = STOPS[i];
    card.textContent = "";
    const b = document.createElement("b");
    b.textContent = s.zh + " " + s.en;
    card.append(b, document.createElement("br"), s.lines, document.createElement("br"));
    const small = document.createElement("small");
    small.textContent = "Back or a tap closes the card";
    card.append(small);
  }
  say();
}
function openCard(i) {
  [cx, cy] = toPx(STOPS[i].lat, STOPS[i].lon, z);
  said = "";
  if (history.state && "card" in history.state) history.replaceState({ card: i }, ""); else history.pushState({ card: i }, "");
  show(i);
  draw();
}
function closeCard() {
  if (history.state && "card" in history.state) history.back(); else show(-1);
}
addEventListener("popstate", e => show(e.state && typeof e.state.card === "number" ? e.state.card : -1));

map.addEventListener("keydown", e => {
  if (e.ctrlKey || e.altKey || e.metaKey) return;
  const pan = !TOUCH_ONLY && { ArrowLeft: [-STEP, 0], ArrowRight: [STEP, 0], ArrowUp: [0, -STEP], ArrowDown: [0, STEP] }[e.key];
  const one = e.key.length === 1;
  if (pan) move(pan[0], pan[1]);
  else if (one && "+=#".includes(e.key)) zoom(1);
  else if (one && "-_*".includes(e.key)) zoom(-1);
  else if (e.key === "Enter" && under() >= 0) openCard(under());
  else if (e.key === "Escape" && shown >= 0) closeCard();
  else return;
  e.preventDefault();
});
map.addEventListener("wheel", e => {
  e.preventDefault();
  if (TOUCH_ONLY) return;
  if (e.ctrlKey) { zoom(e.deltaY < 0 ? 1 : -1); return; }
  const f = e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? map.clientHeight : 1;
  move(e.deltaX * f, e.deltaY * f);
}, { passive: false });
// The map follows the pointer from where it came down, the centre as far
// from the centre then. Its moves are the window's: a finger's go to what
// is under it, off the map once it leaves.
let drag = null, dragged = false;
map.addEventListener("pointerdown", e => {
  dragged = false;
  if (!e.isPrimary || e.button !== 0 || !(e.pointerType === "touch" || e.pointerType === "mouse" && !TOUCH_ONLY)) return;
  drag = { id: e.pointerId, x: e.clientX, y: e.clientY, cx, cy };
});
addEventListener("pointermove", e => {
  if (!drag || e.pointerId !== drag.id) return;
  const dx = e.clientX - drag.x, dy = e.clientY - drag.y;
  if (!dragged && Math.abs(dx) + Math.abs(dy) <= 4) return;
  dragged = true;
  panTo(drag.cx - dx, drag.cy - dy);
});
addEventListener("pointerup", () => { drag = null; });
addEventListener("pointercancel", () => { drag = null; });
// A tap on a stop opens its card, on the stop whose card is open, on the
// card or on the map beside the stops closes it.
map.addEventListener("click", e => {
  if (dragged) { dragged = false; return; }
  const p = e.target.closest(".stop");
  if (p && +p.dataset.i !== shown) openCard(+p.dataset.i);
  else if (shown >= 0) closeCard();
});
card.addEventListener("click", closeCard);

function list() {
  const v = q.value.trim().toLowerCase();
  found.textContent = "";
  if (!v) return;
  const hits = STOPS.map((s, i) => [s, i]).filter(([s]) => s.zh.includes(v) || s.en.toLowerCase().includes(v));
  if (!hits.length) { found.textContent = "No stop called " + q.value.trim(); return; }
  for (const [s, i] of hits) {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = s.zh + " " + s.en;
    b.onclick = () => openCard(i);
    found.appendChild(b);
  }
}
q.addEventListener("input", list);
$("find").addEventListener("submit", e => { e.preventDefault(); list(); });

$("locate").addEventListener("click", () => {
  why.hidden = true;
  if (!navigator.geolocation) { said = "Location: none in this browser"; say(); return; }
  said = "Locating…";
  say();
  navigator.geolocation.getCurrentPosition(p => {
    me = { lat: p.coords.latitude, lon: p.coords.longitude, acc: p.coords.accuracy };
    [cx, cy] = toPx(me.lat, me.lon, z);
    if (shown >= 0) closeCard();
    draw();
    said = "You " + me.lat.toFixed(5) + "," + me.lon.toFixed(5);
    say();
  }, e => {
    said = "Location: " + ({ 1: "denied", 2: "unavailable", 3: "timed out" }[e.code] || "error " + e.code);
    why.textContent = e.message;
    why.hidden = false;
    say();
  }, { enableHighAccuracy: true, timeout: 30000, maximumAge: 0 });
});

new ResizeObserver(draw).observe(map);
draw();
</script>
</body></html>`
