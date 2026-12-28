package shell

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// webHintsPage has ten links, a button and a field on its first screen, a
// link under its fixed bar and one far below. It counts the keys given to
// its document, where it listens for them, and the presses of its button;
// its title says those, its address's fragment, where its first link is
// and how big the document is, as they change.
const webHintsPage = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Kario hints</title>
<body style="margin:0;font:14px/20px sans-serif;background:#fff">
<div style="position:fixed;left:0;top:0;right:0;height:24px;background:#3f51b5;z-index:1"></div>
<p style="margin:0;padding:28px 4px 0"><a id=first href="#n1">1</a> <a href="#n2">2</a> <a href="#n3">3</a> <a href="#n4">4</a>
<a href="#n5">5</a> <a href="#n6">6</a> <a href="#n7">7</a> <a href="#n8">8</a> <a href="#n9">9</a> <a href="#n10">10</a>
<button id=press>Press</button> <input placeholder=Field style="width:6em"></p>
<a href="#under" style="position:absolute;left:120px;top:2px">Under</a>
<div style="height:2000px"></div>
<p><a href="#far">Far</a></p>
<script>
let keys = 0, pressed = 0;
const first = document.getElementById('first'), html = document.documentElement;
const show = () => {
  const r = first.getBoundingClientRect();
  document.title = 'Kario hints ' + (location.hash || '-') + ' keys ' + keys + ' pressed ' + pressed +
    ' at ' + Math.round(r.left) + ',' + Math.round(r.top) + ' size ' + html.scrollWidth + 'x' + html.scrollHeight;
};
document.addEventListener('keydown', () => { keys++; show(); });
document.getElementById('press').addEventListener('click', () => { pressed++; show(); });
addEventListener('hashchange', show);
setInterval(show, 100);
show();
</script>`

// hintPixels counts the pixels of the labels' yellow (nav.js's #ffd83d)
// in an RGB frame.
func hintPixels(pix []byte) int {
	n := 0
	for i := 0; i+2 < len(pix); i += 3 {
		if r, g, b := pix[i], pix[i+1], pix[i+2]; r >= 0xf0 && g >= 0xc8 && g <= 0xe8 && b >= 0x28 && b <= 0x50 {
			n++
		}
	}
	return n
}

// Link hints at the pages of the keyboard phones' forms: hints label the
// ten links, the button and the field on the screen (twelve: s to k, then
// aa to ag), not the link under the page's fixed bar nor the one below
// the screen, and none on a page with nothing to label; the labels are
// drawn over the page, which neither moves nor grows. A label's letters
// follow its link, press the button, focus the field for typing; with a
// field focused there are no hints. A letter no label goes on with, and
// Back, end them, Back going back to no page before; the page's own
// listener has none of the letters typed for labels, and the keys again
// once they ended. A page key ends them too, and then goes on as without
// them: the listener has it, and it comes back to the Shell to scroll by,
// the page not scrolled under it. With the hints that only bring the ring
// (focus) a label brings it to its link, following nothing, and the state
// that ends them says so (picked), the label of the link the ring is on
// already too; ended by a letter no label goes on with, it says none.
// Before, nav.js had no hints, then a page key left them up, and then no
// state said picked.
func TestWebSandboxLinkHints(t *testing.T) {
	for _, form := range []string{"bar-qwerty", "communicator"} {
		t.Run(form, func(t *testing.T) { linkHints(t, form) })
	}
}

func linkHints(t *testing.T, form string) {
	w := startSandboxedWeb(t)
	url := servePlainPages(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/first" {
			fmt.Fprint(rw, `<!doctype html><meta charset=utf-8><title>Kario first</title><p>First`)
			return
		}
		fmt.Fprint(rw, webHintsPage)
	})
	dev, _ := DeviceByID(form)
	pw, ph, scale := (&Core{screenDev: dev}).webSize()
	w.until(30*time.Second, "ready", func(m webMsg) bool { return m.T == "ready" })

	var last webMsg
	var seen, unused []string
	took := func(m webMsg) {
		if m.T == "unused" && m.Key != "" {
			unused = append(unused, m.Key)
		}
		if m.T != "state" {
			return
		}
		if m.Error != "" {
			t.Fatalf("the page did not load: %s", m.Error)
		}
		last = m
		s := fmt.Sprintf("title %q, focus %q, edit %q, hints %v, keys %v, listens %v", m.Title, m.Focus, m.Edit, m.Hints, m.Keys, m.Listens)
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
	// hintsFor asks for the hints, those that only bring the ring with
	// focus: the page says it labelled n controls, and with some its state
	// says they show.
	hintsFor := func(n int, focus bool) {
		t.Helper()
		m := map[string]any{"t": "key", "view": 1, "key": "hints"}
		if focus {
			m["focus"] = true
		}
		w.send(m)
		said, shown := false, n <= 0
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
	hints := func(n int) {
		t.Helper()
		hintsFor(n, false)
	}
	// ended waits for the state that ends the hints, which says picked
	// where a label only brought the ring to focus.
	ended := func(what, focus string, picked bool) {
		t.Helper()
		state(what, func(m webMsg) bool { return !m.Hints })
		if last.Picked != picked || picked && last.Focus != focus {
			t.Fatalf("%s: the state that ended the hints says picked %v, focus %q, want picked %v, focus %q; the last states:\n%s",
				what, last.Picked, last.Focus, picked, focus, states())
		}
	}
	// labels waits until the frames show the labels' yellow, or none.
	labels := func(on bool, what string) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			n := 0
			if f := w.surface(1).Latest(); f != nil {
				n = hintPixels(f.Pix)
			}
			if on && n >= 100 || !on && n < 10 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d pixels of the labels' yellow in the frame", what, n)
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
	// letBy waits for the page key k the page let by, back to the Shell.
	letBy := func(k string) {
		t.Helper()
		deadline := time.After(30 * time.Second)
		for !slices.Contains(unused, k) {
			select {
			case m, open := <-w.msgs:
				if !open {
					t.Fatal("phone-webview ended while waiting for a page key let by")
				}
				took(m)
			case <-deadline:
				t.Fatalf("no %s let by in 30s; the last states:\n%s", k, states())
			}
		}
	}
	text := func(s string) {
		for _, ch := range s {
			w.send(map[string]any{"t": "key", "view": 1, "key": "text", "text": string(ch)})
		}
	}
	open := func(path string) {
		w.send(map[string]any{"t": "open", "view": 1, "url": url + path, "w": pw, "h": ph, "scale": scale})
	}

	open("/first")
	state("the first page", func(m webMsg) bool { return !m.Loading && m.Title == "Kario first" })
	hints(0)
	open("/")
	const top = "Kario hints - keys "
	state("the page loaded", func(m webMsg) bool {
		return !m.Loading && strings.HasPrefix(m.Title, top+"0 ") && m.Listens && m.CanBack
	})
	w.painted(1, 90*time.Second)
	labels(false, "the page before the hints")
	text("q")
	state("the page's own q", func(m webMsg) bool { return strings.HasPrefix(m.Title, top+"1 pressed 0 ") })
	before := last.Title

	hints(12)
	labels(true, "the hints")
	if last.Title != before {
		t.Fatalf("with the hints up the page says %q, before %q: they moved it or made it bigger", last.Title, before)
	}
	text("ah")
	state("the letter no label goes on with ended them", func(m webMsg) bool { return !m.Hints })
	labels(false, "the hints a letter ended")

	hints(12)
	w.send(map[string]any{"t": "key", "view": 1, "key": "escape"})
	state("Back ended them", func(m webMsg) bool { return !m.Hints })
	labels(false, "the hints Back ended")
	text("w")
	state("the page's own w, Back having stayed on the page", func(m webMsg) bool {
		return strings.HasPrefix(m.Title, top+"2 pressed 0 ")
	})

	hints(12)
	w.send(map[string]any{"t": "key", "view": 1, "key": "pagedown"})
	state("Page Down ended them, the page's listener having it", func(m webMsg) bool {
		return !m.Hints && strings.HasPrefix(m.Title, top+"3 pressed 0 ")
	})
	labels(false, "the hints Page Down ended")
	letBy("pagedown")

	hints(12)
	text("as")
	state("as followed the ninth link", func(m webMsg) bool {
		return !m.Hints && strings.HasPrefix(m.Title, "Kario hints #n9 keys 3 pressed 0 ") && m.Focus == "9"
	})
	hintsFor(12, true)
	text("as")
	ended("L's as, the ring on the ninth link already", "9", true)
	if !strings.HasSuffix(last.Link, "/#n9") {
		t.Fatalf("L's as picked the link %q, want the ninth", last.Link)
	}
	hintsFor(12, true)
	text("s")
	ended("L's s, the ring brought to the first link", "1", true)
	hintsFor(12, true)
	text("ah")
	ended("L's ah, no label", "", false)
	if last.Focus != "1" || !strings.HasPrefix(last.Title, "Kario hints #n9 keys 3 pressed 0 ") {
		t.Fatalf("L's labels moved the ring and followed nothing, but the page says %q with the ring on %q", last.Title, last.Focus)
	}
	hints(12)
	text("af")
	state("af pressed the button", func(m webMsg) bool {
		return !m.Hints && strings.HasPrefix(m.Title, "Kario hints #n9 keys 3 pressed 1 ") && m.Focus == "Press"
	})
	hints(12)
	text("ag")
	state("ag focused the field for typing", func(m webMsg) bool { return !m.Hints && m.Edit == "text" && m.Focus == "Field" })
	hints(-1)
}
