package shell

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/media"
)

// webHintFrame, a page for a frame, is a link {{NAME}} and {{CONTROL}} on
// {{COLOUR}}, 50 pixels high. It tells the top page ready once it loaded,
// that its link was followed once that page loaded, and each press of its
// button.
const webHintFrame = `<!doctype html><meta charset=utf-8><title>{{NAME}}</title>
<body style="margin:0;height:50px;font:16px sans-serif;background:{{COLOUR}}">
<p style="margin:0;padding:12px 4px"><a href="next">{{NAME}}</a> {{CONTROL}}
<script>
let n = 0;
const tell = s => top.postMessage('Hint: ' + s, '*'), b = document.querySelector('button');
if (b) b.addEventListener('click', () => tell('{{NAME}} pressed ' + ++n));
addEventListener('load', () => setTimeout(() => tell(location.pathname.endsWith('/next') ? '{{NAME}} followed' : 'ready'), 0));
</script>`

// webHintFramesPage has a link of its own over three frames, {{NEAR}} of
// its own site, {{FAR}} of another and {{OUTER}} of a third holding a
// fourth's, each 50 pixels high, and a button of its own under them. Its
// title says ready once the three frames' pages loaded, then what they
// tell it and the presses of its button.
const webHintFramesPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Framed hints</title>
<body style="margin:0;font:16px sans-serif">
<a href="next" style="display:block;height:40px;background:#f0f;color:#f0f">Next</a>
<iframe src="{{NEAR}}" style="display:block;width:100%;height:50px;border:0"></iframe>
<iframe src="{{FAR}}" style="display:block;width:100%;height:50px;border:0"></iframe>
<iframe src="{{OUTER}}" style="display:block;width:100%;height:50px;border:0"></iframe>
<button id=end>End</button>
<script>
let ready = 0, ended = 0;
document.getElementById('end').addEventListener('click', () => { document.title = 'Framed hints: End pressed ' + ++ended; });
addEventListener('message', e => {
  if (typeof e.data !== 'string' || !e.data.startsWith('Hint: ')) return;
  const s = e.data.slice(6);
  if (s !== 'ready') document.title = 'Framed hints: ' + s;
  else if (++ready === 3) document.title = 'Framed hints: ready';
});
</script>`

// hintPixelsIn counts the labels' yellow within x0, y0 to x1, y1 of f.
func hintPixelsIn(f *media.Frame, x0, y0, x1, y1 int) int {
	x0, x1 = max(x0, 0), min(x1, f.W)
	n := 0
	for y := max(y0, 0); y < min(y1, f.H) && x0 < x1; y++ {
		i := (y*f.W + x0) * 3
		n += hintPixels(f.Pix[i : i+(x1-x0)*3])
	}
	return n
}

// Link hints label the links, buttons and fields in a page's frames too,
// in the page's reading order where the frame is: in a frame of the
// page's site, of another site, and of a third site inside another's,
// each drawn in its frame; Back takes them all off. A frame's label typed
// presses its button, follows its link, or focuses its field for typing,
// with the frame's labels and the page's gone; one typed before the
// labels show waits for them. The labels are as big as the zoom the Shell
// gives (Large text). The hints that only bring the focus (focus) put the
// ring on the control a label is on, in a frame or not, OK then pressing
// it; phone-webview's ready says picks, and the state that ends them says
// picked, for a frame's label the later state that says the frame's link,
// the label of the link the ring is on already too. Before, nav.js
// labelled none of a frame's controls, drew its labels one size, and had
// no hints that only bring the focus, and then no state said picked.
func TestWebSandboxFramedLinkHints(t *testing.T) {
	w := startSandboxedWeb(t)
	frame := func(name, colour, control string) http.HandlerFunc {
		page := strings.NewReplacer("{{NAME}}", name, "{{COLOUR}}", colour, "{{CONTROL}}", control).Replace(webHintFrame)
		return func(rw http.ResponseWriter, r *http.Request) {
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(rw, page)
		}
	}
	far := servePlainPages(t, frame("Far", "#0f0", "<button>Far press</button>"))
	inner := servePlainPages(t, frame("Inner", "#f80", `<input placeholder="Inner field" style="width:6em">`))
	outer := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.NewReplacer("{{INNER}}", inner+"/", "{{HEIGHT}}", "50px").Replace(webOuterFrame))
	})
	near := frame("Near", "#0ff", "<button>Near press</button>")
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/near/") {
			near(rw, r)
			return
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, strings.NewReplacer("{{NEAR}}", "/near/", "{{FAR}}", far+"/", "{{OUTER}}", outer+"/").Replace(webHintFramesPage))
	})
	if ready := w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" }); !ready.Picks {
		t.Fatal("phone-webview's ready says no picks")
	}
	w.send(w.open(1, url+"/"))

	var seen []string
	took := func(m webMsg) {
		if m.T != "state" {
			return
		}
		if m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		s := fmt.Sprintf("title %q, focus %q, link %q, edit %q, hints %v", m.Title, m.Focus, m.Link, m.Edit, m.Hints)
		if len(seen) == 0 || seen[len(seen)-1] != s {
			seen = append(seen[max(0, len(seen)-7):], s)
		}
	}
	states := func() string { return strings.Join(seen, "\n") }
	state := func(what string, ok func(webMsg) bool) {
		t.Helper()
		deadline := time.After(90 * time.Second)
		for {
			select {
			case m, open := <-w.msgs:
				if !open {
					t.Fatalf("phone-webview ended while waiting for %s", what)
				}
				took(m)
				if m.T == "state" && ok(m) {
					return
				}
			case <-deadline:
				t.Fatalf("no %s in 90s; the last states, the latest last:\n%s", what, states())
			}
		}
	}
	ask := func(focus bool, zoom float64) {
		m := map[string]any{"t": "key", "view": 1, "key": "hints"}
		if focus {
			m["focus"] = true
		}
		if zoom > 0 {
			m["zoom"] = zoom
		}
		w.send(m)
	}
	// counted waits for the page to say it labelled n controls, and for
	// its state to say they show.
	counted := func(n int) {
		t.Helper()
		said, shown := false, false
		deadline := time.After(30 * time.Second)
		for !said || !shown {
			select {
			case m, open := <-w.msgs:
				if !open {
					t.Fatal("phone-webview ended while waiting for the hints")
				}
				took(m)
				if m.T == "hints" {
					if m.N != n {
						t.Fatalf("the page labelled %d controls, want %d; the last states:\n%s", m.N, n, states())
					}
					said = true
				}
				shown = shown || m.T == "state" && m.Hints
			case <-deadline:
				t.Fatalf("no %d hints in 30s (counted %v, shown %v); the last states:\n%s", n, said, shown, states())
			}
		}
	}
	text := func(s string) {
		for _, ch := range s {
			w.send(map[string]any{"t": "key", "view": 1, "key": "text", "text": string(ch)})
		}
	}
	key := func(k string) { w.send(map[string]any{"t": "key", "view": 1, "key": k}) }

	state("the page and its frames loaded", func(m webMsg) bool { return !m.Loading && m.Title == "Framed hints: ready" })
	w.painted(1, 90*time.Second)
	colours := [][3]byte{{0xff, 0x00, 0xff}, {0x00, 0xff, 0xff}, {0x00, 0xff, 0x00}, {0xff, 0x88, 0x00}}
	names := []string{"the page's own link", "the frame of the page's site", "another site's frame", "a third site's frame in another site's"}
	w.place(1, 30*time.Second, colours...)
	var boxes [][4]int
	if f := w.surface(1).Latest(); f != nil {
		for _, c := range colours {
			x0, y0, x1, y1 := colourBox(f, c)
			boxes = append(boxes, [4]int{x0, y0, x1, y1})
		}
	}
	// yellow waits until the labels' yellow in every box is on or off,
	// and says how much there is in all, once it no longer changes.
	yellow := func(on bool, what string) int {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		before, same := -1, 0
		for {
			var in []int
			total := 0
			if f := w.surface(1).Latest(); f != nil {
				for _, b := range boxes {
					in = append(in, hintPixelsIn(f, b[0], b[1], b[2], b[3]))
				}
				total = hintPixels(f.Pix)
			}
			done := len(in) == len(boxes)
			for _, n := range in {
				done = done && (on && n >= 100 || !on && n < 10)
			}
			if done && total == before {
				if same++; same >= 2 {
					return total
				}
			} else {
				same = 0
			}
			before = total
			if time.Now().After(deadline) {
				var says []string
				for i, n := range in {
					says = append(says, fmt.Sprintf("%s %d", names[i], n))
				}
				t.Fatalf("%s: the labels' yellow in %s", what, strings.Join(says, ", "))
			}
			select {
			case m, open := <-w.msgs:
				if !open {
					t.Fatal("phone-webview ended")
				}
				took(m)
			case <-time.After(200 * time.Millisecond):
			}
		}
	}

	ask(false, 0)
	counted(8)
	small := yellow(true, "the hints")
	key("escape")
	state("Back ended them", func(m webMsg) bool { return !m.Hints })
	yellow(false, "the hints Back ended")
	ask(false, 1.4)
	counted(8)
	if big := yellow(true, "the hints at Large text's 1.4"); big < small*3/2 {
		t.Fatalf("the labels at 1.4 times are %d pixels, at 1 %d", big, small)
	}
	key("escape")
	state("Back ended the big ones", func(m webMsg) bool { return !m.Hints })
	yellow(false, "the big hints Back ended")

	ask(false, 0)
	counted(8)
	text("d")
	state("d pressed the button in the frame of the page's site", func(m webMsg) bool {
		return !m.Hints && m.Title == "Framed hints: Near pressed 1"
	})
	yellow(false, "the hints a frame's label ended")
	ask(false, 0)
	counted(8)
	text("g")
	state("g pressed the button in another site's frame", func(m webMsg) bool {
		return !m.Hints && m.Title == "Framed hints: Far pressed 1"
	})
	ask(false, 0)
	text("g")
	state("g typed before the labels showed pressed that button again", func(m webMsg) bool {
		return !m.Hints && m.Title == "Framed hints: Far pressed 2"
	})

	// picked waits for the state that says a label only brought the ring
	// (picked), and has it on focus with the hints ended.
	picked := func(what, focus string) webMsg {
		t.Helper()
		var on webMsg
		state(what, func(m webMsg) bool { on = m; return m.Picked })
		if on.Focus != focus || on.Hints {
			t.Fatalf("%s: picked with the ring on %q, hints %v; the last states:\n%s", what, on.Focus, on.Hints, states())
		}
		return on
	}
	ask(true, 0)
	counted(8)
	text("k")
	var on webMsg
	state("k with the hints that bring the focus: the state that ends them", func(m webMsg) bool { on = m; return !m.Hints })
	if on.Focus != "End" || !on.Picked {
		t.Fatalf("k with the hints that bring the focus ended them with the ring on %q, picked %v; want the page's button, picked; the last states:\n%s",
			on.Focus, on.Picked, states())
	}
	ask(true, 0)
	counted(8)
	text("f")
	on = picked("f with the hints that bring the focus: the ring on the link in another site's frame", "Far")
	if on.Link != far+"/next" || on.Title != "Framed hints: Far pressed 2" {
		t.Fatalf("the ring brought to the link in another site's frame: link %q, title %q", on.Link, on.Title)
	}
	ask(true, 0)
	counted(8)
	text("f")
	if on = picked("f again: the ring on that link already", "Far"); on.Link != far+"/next" {
		t.Fatalf("f again picked the link %q", on.Link)
	}
	key("enter")
	state("OK followed the link the hints brought the ring to", func(m webMsg) bool { return m.Title == "Framed hints: Far followed" })

	// A frame's next page says its stops after it loaded: until then the
	// page labels fewer.
	recount := func(n int) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			ask(false, 0)
			shown := false
			got := w.until(30*time.Second, "the hints' number", func(m webMsg) bool {
				took(m)
				shown = shown || m.T == "state" && m.Hints
				return m.T == "hints"
			})
			if got.N == n {
				if !shown {
					state("the hints shown", func(m webMsg) bool { return m.Hints })
				}
				return
			}
			if got.N <= 0 || time.Now().After(deadline) {
				t.Fatalf("the page labelled %d controls, want %d; the last states:\n%s", got.N, n, states())
			}
			key("escape")
			state("Back ended the hints of too few", func(m webMsg) bool { return !m.Hints })
			time.Sleep(300 * time.Millisecond)
		}
	}
	recount(8)
	text("h")
	state("h followed the link in a third site's frame in another site's", func(m webMsg) bool {
		return !m.Hints && m.Title == "Framed hints: Inner followed"
	})
	recount(8)
	text("s")
	state("s followed the link in the frame of the page's site", func(m webMsg) bool {
		return !m.Hints && m.Title == "Framed hints: Near followed"
	})
	recount(8)
	text("j")
	state("j focused the field in a third site's frame for typing", func(m webMsg) bool { return !m.Hints && m.Edit == "text" })
}
