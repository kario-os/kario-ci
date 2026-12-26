// Package formatpage is the web view's formats page (40-testing.md §16):
// the test media's clips (media/testmedia), read from the directory a
// selftest machine has them in (testmedia.GuestDir), each played muted in
// turn in a video or an audio element. What each must do is the image's
// codecs' (testmedia.Clip.Want), written into the page by the server:
// play half a second (a video's picture among it), or not play. A
// royalty-free picture whose sound the image leaves out may do either:
// WebKit plays the picture alone or refuses the file. Then the test
// photos the web view shows (testmedia.Pictures: AVIF), embedded in the
// server, each in an img element: it must load at the photo's size, with
// each of its quarter points (a canvas's pixel) its corner's colour.
//
// The page's title says, within the 31 characters the selftest's title
// row shows, "Formats <k>/<n>" while it plays, then "Formats: all <n> as
// expected" or "Formats: <m> wrong: <the first one's name and what it
// did>". Each clip's and photo's line goes to the server too (POST
// result), which logs it: the web view keeps no page's console. A
// failure's line has the media element's message (WebKit's: GStreamer's
// error) where it has one.
package formatpage

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/media/testmedia"
)

// entry is a clip or a photo as the page has it; Want is play, refuse or
// either for a clip, show for a photo.
type entry struct {
	Name    string   `json:"name"`
	Video   bool     `json:"video"`
	Want    string   `json:"want"`
	Picture *picture `json:"picture,omitempty"`
}

// picture is what a photo must show: its size, and at each of its quarter
// points its corner's colour, each channel within slack.
type picture struct {
	W       int              `json:"w"`
	H       int              `json:"h"`
	Points  [4][2]int        `json:"points"`
	Corners [4]testmedia.RGB `json:"corners"`
	Slack   int              `json:"slack"`
}

// Handler serves the page at / (with ?only=<part of a name>, those clips
// and photos alone), the clips the manifest in dir names at /clip/<name>,
// by their type and in byte ranges, the test photos at /picture/<name>,
// and takes the page's lines at /result, which logf logs.
func Handler(dir string, logf func(format string, args ...any)) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		clips, err := testmedia.Read(dir)
		if err != nil {
			http.Error(w, "no test media here (make testmedia, 40-testing.md §16)", http.StatusNotFound)
			return
		}
		pictures := slices.Clone(testmedia.Pictures)
		if only := r.URL.Query().Get("only"); only != "" {
			clips = slices.DeleteFunc(clips, func(c testmedia.Clip) bool { return !strings.Contains(c.Name, only) })
			pictures = slices.DeleteFunc(pictures, func(p testmedia.Picture) bool { return !strings.Contains(p.Name, only) })
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, Page(clips, pictures))
	})
	mux.HandleFunc("GET /picture/{name}", func(w http.ResponseWriter, r *http.Request) {
		p, ok := testmedia.PictureByName(r.PathValue("name"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		raw, err := testmedia.PictureFile(p.Name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", p.Mime)
		http.ServeContent(w, r, p.Name, time.Time{}, bytes.NewReader(raw))
	})
	mux.HandleFunc("GET /clip/{name}", func(w http.ResponseWriter, r *http.Request) {
		clips, err := testmedia.Read(dir)
		name := r.PathValue("name")
		i := slices.IndexFunc(clips, func(c testmedia.Clip) bool { return c.Name == name })
		if err != nil || i < 0 || name != filepath.Base(name) {
			http.NotFound(w, r)
			return
		}
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", clips[i].Mime)
		http.ServeContent(w, r, name, time.Time{}, f)
	})
	mux.HandleFunc("POST /result", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 300))
		logf("web-test formats: %s", strings.ToValidUTF8(strings.ReplaceAll(string(b), "\n", " "), "?"))
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

// Page is the page for clips and then photos, with what the image must do
// with each; a clip the web view does not play (MIDI) and a photo it does
// not show (HEIC) are left out. Every photo it shows must show: none is
// behind the patent switch.
func Page(clips []testmedia.Clip, pictures []testmedia.Picture) string {
	list := []entry{}
	for _, c := range clips {
		if c.NoWeb {
			continue
		}
		want := string(c.Want())
		if c.Want() == testmedia.Silent {
			want = "either"
		}
		list = append(list, entry{Name: c.Name, Video: c.IsVideo(), Want: want})
	}
	for _, p := range pictures {
		if p.NoWeb || p.Damaged {
			continue
		}
		list = append(list, entry{Name: p.Name, Want: "show", Picture: &picture{W: p.W, H: p.H,
			Points: testmedia.Quarters(p.W, p.H), Corners: p.Corners, Slack: testmedia.CornerSlack}})
	}
	raw, _ := json.Marshal(list)
	return strings.Replace(page, "{{CLIPS}}", string(raw), 1)
}

// page is the page, its clips and photos at {{CLIPS}}. Its LIMIT is how
// long a clip may take to play its half second, or a photo to load, in
// ms: under QEMU's emulation a web process starts a clip's pipeline in
// seconds.
const page = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Formats page</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<h2>The formats phones play</h2>
<p>Each clip of the test media plays muted in turn, as the phone's image should play it, then each test photo shows.</p>
<div id="box" style="height:130px"></div>
<ol id="list"></ol>
<script>
const clips = {{CLIPS}}, LIMIT = 60000;
const box = document.getElementById("box"), list = document.getElementById("list");
let i = 0;
const wrong = [];
function judge(c, what) {
  const done = what == (c.picture ? "shown" : "played");
  const ok = c.want == "either" || done == (c.want != "refuse");
  const line = c.name + ": " + what + (ok ? "" : ", want " + c.want);
  fetch("result", {method: "POST", body: line, keepalive: true}).catch(() => {});
  const li = document.createElement("li");
  li.textContent = line;
  list.append(li);
  if (!ok) wrong.push(c.name + " " + what);
}
function next() {
  if (i == clips.length) {
    document.title = wrong.length ? "Formats: " + wrong.length + " wrong: " + wrong[0] : "Formats: all " + clips.length + " as expected";
    return;
  }
  const c = clips[i++];
  document.title = "Formats " + i + "/" + clips.length;
  if (c.picture) return show(c);
  const e = document.createElement(c.video ? "video" : "audio");
  e.muted = true;
  e.preload = "auto";
  e.style.width = "160px";
  let from = -1, over = false;
  const end = what => {
    if (over) return;
    over = true;
    clearTimeout(limit);
    clearInterval(poll);
    e.pause();
    e.removeAttribute("src");
    e.load();
    e.remove();
    judge(c, what);
    setTimeout(next, 0);
  };
  const limit = setTimeout(() => end(from < 0 ? "timeout" : "stalled at " + e.currentTime.toFixed(1) + " s"), LIMIT);
  const poll = setInterval(() => {
    if (from >= 0 && e.currentTime - from > 0.5 && e.readyState >= 2 && (!c.video || e.videoWidth > 0)) end("played");
  }, 100);
  e.addEventListener("playing", () => { if (from < 0) from = e.currentTime }); // const-check: ok (the media element's event, not ui.PlayPlaying)
  const why = () => e.error && e.error.message ? " (" + e.error.message + ")" : "";
  e.addEventListener("error", () => end("error " + (e.error ? e.error.code : "") + why()));
  e.addEventListener("ended", () => end(from >= 0 && (!c.video || e.videoWidth > 0) ? "played" : "ended"));
  box.append(e);
  e.src = "clip/" + encodeURIComponent(c.name);
  e.play().catch(err => { if (err.name != "AbortError") end("refused " + err.name + why()) });
}
function show(c) {
  const p = c.picture, e = new Image();
  let over = false;
  const end = what => {
    if (over) return;
    over = true;
    clearTimeout(limit);
    e.remove();
    judge(c, what);
    setTimeout(next, 0);
  };
  const limit = setTimeout(() => end("timeout"), LIMIT);
  e.addEventListener("error", () => end("not shown"));
  e.addEventListener("load", () => {
    if (e.naturalWidth != p.w || e.naturalHeight != p.h) {
      end("shown " + e.naturalWidth + " x " + e.naturalHeight + ", not " + p.w + " x " + p.h);
      return;
    }
    const canvas = document.createElement("canvas");
    canvas.width = p.w;
    canvas.height = p.h;
    const g = canvas.getContext("2d");
    g.drawImage(e, 0, 0);
    const bad = [];
    p.points.forEach(([x, y], k) => {
      const got = g.getImageData(x, y, 1, 1).data;
      if (p.corners[k].some((v, ch) => Math.abs(got[ch] - v) > p.slack)) {
        bad.push("(" + x + ", " + y + ") is " + got[0] + " " + got[1] + " " + got[2] + ", not " + p.corners[k].join(" "));
      }
    });
    end(bad.length ? "wrong colours " + bad.join("; ") : "shown");
  });
  box.append(e);
  e.src = "picture/" + encodeURIComponent(c.name);
}
next();
</script>
</body></html>`
