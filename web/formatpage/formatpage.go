// Package formatpage is the web view's formats page (40-testing.md §16):
// the test media's clips (media/testmedia), read from the directory a
// selftest machine has them in (testmedia.GuestDir), each played muted in
// turn in a video or an audio element. What each must do is the image's
// codecs' (testmedia.Clip.Want), written into the page by the server:
// play half a second (a video's picture among it), or not play. A
// royalty-free picture whose sound the image leaves out may do either:
// WebKit plays the picture alone or refuses the file.
//
// The page's title says, within the 31 characters the selftest's title
// row shows, "Formats <k>/<n>" while it plays, then "Formats: all <n> as
// expected" or "Formats: <m> wrong: <the first one's name and what it
// did>". Each clip's line goes to the server too (POST result), which
// logs it: the web view keeps no page's console.
package formatpage

import (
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

// entry is a clip as the page has it; Want is play, refuse or either.
type entry struct {
	Name  string `json:"name"`
	Video bool   `json:"video"`
	Want  string `json:"want"`
}

// Handler serves the page at /, the clips the manifest in dir names at
// /clip/<name>, by their type and in byte ranges, and takes the page's
// lines at /result, which logf logs.
func Handler(dir string, logf func(format string, args ...any)) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		clips, err := testmedia.Read(dir)
		if err != nil {
			http.Error(w, "no test media here (make testmedia, 40-testing.md §16)", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, Page(clips))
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

// Page is the page for clips, with what the image must do with each.
func Page(clips []testmedia.Clip) string {
	list := make([]entry, len(clips))
	for i, c := range clips {
		want := string(c.Want())
		if c.Want() == testmedia.Silent {
			want = "either"
		}
		list[i] = entry{Name: c.Name, Video: c.IsVideo(), Want: want}
	}
	raw, _ := json.Marshal(list)
	return strings.Replace(page, "{{CLIPS}}", string(raw), 1)
}

// page is the page, its clips at {{CLIPS}}. Its LIMIT is how long a clip
// may take to play its half second, in ms: under QEMU's emulation a web
// process starts a clip's pipeline in seconds.
const page = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Formats page</title></head>
<body style="font-family:sans-serif;margin:8px;background:#fff">
<h2>The formats phones play</h2>
<p>Each clip of the test media plays muted in turn, as the phone's image should play it.</p>
<div id="box" style="height:130px"></div>
<ol id="list"></ol>
<script>
const clips = {{CLIPS}}, LIMIT = 60000;
const box = document.getElementById("box"), list = document.getElementById("list");
let i = 0;
const wrong = [];
function judge(c, what) {
  const ok = c.want == "either" || (what == "played") == (c.want == "play");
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
  e.addEventListener("error", () => end("error " + (e.error ? e.error.code : "")));
  e.addEventListener("ended", () => end(from >= 0 && (!c.video || e.videoWidth > 0) ? "played" : "ended"));
  box.append(e);
  e.src = "clip/" + encodeURIComponent(c.name);
  e.play().catch(err => { if (err.name != "AbortError") end("refused " + err.name) });
}
next();
</script>
</body></html>`
