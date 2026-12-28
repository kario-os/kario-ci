package shell

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

const webFullURL = "https://video.example.com/"

// webFullRig is a page with a video on the 12-key candybar's panel
// (480×640 at scale 2, its body 456×512), below it a link of the app's,
// on a renderer of features; its web process takes size unless old. The
// test plays the web process: r.web is its end.
func webFullRig(t *testing.T, old bool, features ...string) *webTapRig {
	t.Helper()
	r := &webTapRig{touchRig: newTouchRig(t, features...)}
	shell, web := webPair(t)
	r.web = web
	page := ui.Screen{ID: "page", Title: "Video", Actions: []ui.Action{{ID: "full", Label: "Full screen", Key: "z"}},
		Body: []ui.Node{{Kind: ui.KindWeb, ID: "web", Src: webFullURL}, {Kind: ui.KindItem, ID: "next", Title: "Next video"}}}
	p := &webProc{app: r.a, cmd: &exec.Cmd{}, ctl: shell, resize: !old}
	var w, h int
	var scale float64
	_ = r.c.onLoop(func() error {
		r.c.booted = time.Now().Add(-bootDuration)
		r.c.screenDev, _ = DeviceByID("bar-t9")
		r.c.renderer = &r.c.gui.info
		w, h, scale = r.c.webSize()
		return nil
	})
	surface := webMemfd(t, webSurfaceBytes(w, h), uint32(w), uint32(h), true)
	_ = r.c.onLoop(func() error {
		v := newView(page)
		r.a.stack = append(r.a.stack, v)
		r.c.webprocs[r.a.M.ID] = p
		key := webKey(r.a, v, &v.S.Body[0])
		r.wv = &webView{proc: p, id: 1, key: key, src: webFullURL, url: webFullURL, visible: true, file: surface, frames: 1}
		r.wv.w, r.wv.h, r.wv.scale = w, h, scale
		r.c.webviews[key] = r.wv
		return nil
	})
	go p.read(r.c)
	r.drawn()
	r.toWeb()
	return r
}

// fullState is the page's phone-webview saying its video is shown full
// screen, or no longer.
func (r *webTapRig) fullState(full bool) {
	r.t.Helper()
	r.says(fmt.Sprintf(`{"t":"state","view":1,"url":%q,"title":"Video","focus":"Video","fullscreen":%v}`, webFullURL, full))
}

// sizes are the sizes the Shell asked the web process to make the view,
// "WxH" each, since it was last asked.
func (r *webTapRig) sizes() []string {
	r.t.Helper()
	var out []string
	for _, s := range r.toWeb() {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			r.t.Fatalf("the Shell sent %q: %v", s, err)
		}
		if m["t"] == "size" {
			out = append(out, fmt.Sprintf("%vx%v", m["w"], m["h"]))
		}
	}
	return out
}

// surfaceOf is the web process's surface of w × h, its frames from then on
// in it.
func (r *webTapRig) surfaceOf(w, h int) {
	r.t.Helper()
	f := webMemfd(r.t, webSurfaceBytes(w, h), uint32(w), uint32(h), true)
	if err := webSend(r.web, fmt.Appendf(nil, `{"t":"surface","view":1,"w":%d,"h":%d}`, w, h), f); err != nil {
		r.t.Fatal(err)
	}
	webRigSync(r.t, r.c, r.wv, r.web)
}

// framed is how a frame shows the page: full screen or not, its title,
// soft keys and nodes, the page's surface, and the Shell's over it.
func framed(f *Frame) string {
	s := fmt.Sprintf("title %q, soft %q, %d nodes", f.Title, f.Soft, len(f.Body))
	if f.Fullscreen {
		s = "full screen: " + s
	}
	if len(f.Body) > 0 && f.Body[0].Image != nil {
		s += fmt.Sprintf(", the page %dx%d", f.Body[0].Image.W, f.Body[0].Image.H)
	}
	if f.Overlay != nil {
		s += ", over it " + f.Overlay.Kind
	}
	return s
}

// A video shown full screen (the page's requestFullscreen, the browser's
// full screen key) has the whole panel: phone-webview is asked to make the
// view the panel's size, and once its surface is, the frame shows the page
// alone, no status bar, title or soft keys (Frame.Fullscreen). Back still
// goes to the page, to end it; once it ends, the view is made the body's
// size again, and the frame is the one before, bars and all. A surface of a
// size not asked is refused. Before, the page stayed in the body, between
// the bars, the view its size for ever.
func TestWebFullscreenHasTheWholePanel(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webFullRig(t, false, "shm", "fullscreen")
	f := r.frame()
	before := framed(f)
	if f.Fullscreen || f.Title != "Video" || len(f.Body) != 2 {
		t.Fatalf("the page before: %s", before)
	}

	r.fullState(true)
	if got := r.sizes(); !slices.Equal(got, []string{"480x640"}) {
		t.Fatalf("the video full screen: the Shell asked for the view's sizes %q, want the panel's, 480x640", got)
	}
	if got := framed(r.frame()); got != before {
		t.Errorf("the view not yet the panel's size: the frame is\n%s\nwant the one before\n%s", got, before)
	}
	r.surfaceOf(480, 640)
	full := `full screen: title "", soft ["" "" ""], 1 nodes, the page 480x640`
	if got := framed(r.frame()); got != full {
		t.Fatalf("the view the panel's size: the frame is\n%s\nwant\n%s", got, full)
	}
	r.surfaceOf(456, 512)
	if got := framed(r.frame()); got != full {
		t.Errorf("a surface of a size not asked came: the frame is\n%s\nwant\n%s", got, full)
	}
	r.press(Named(KeyEsc))
	r.sent("Back on the page full screen", `{"t":"back","view":1}`)

	r.fullState(false)
	if got := r.sizes(); !slices.Equal(got, []string{"456x512"}) {
		t.Fatalf("the full screen ended: the Shell asked for the view's sizes %q, want the body's, 456x512", got)
	}
	if f := r.frame(); f.Fullscreen || f.Title != "Video" || len(f.Body) != 2 {
		t.Errorf("the full screen ended, the view still the panel's size: the frame is %s, want the bars back", framed(f))
	}
	r.surfaceOf(456, 512)
	if got := framed(r.frame()); got != before {
		t.Errorf("the view the body's size again: the frame is\n%s\nwant the one before\n%s", got, before)
	}
	r.fullState(false)
	if got := r.sizes(); len(got) != 0 {
		t.Errorf("a state not full screen again: the Shell asked for sizes %q", got)
	}
}

// Whatever of the Shell's comes over a video full screen has the frame as
// ever, bars and all, the page under it: an incoming call, the Options
// menu (the left soft key, whose label the full screen hides), the keypad
// lock; once it is gone the page has the panel again. The view keeps its
// size meanwhile.
func TestWebFullscreenGivesWayToTheShell(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webFullRig(t, false, "shm", "fullscreen")
	r.fullState(true)
	r.sizes()
	r.surfaceOf(480, 640)
	f := r.frame()
	full := framed(f)
	if !f.Fullscreen {
		t.Fatalf("the video full screen, the view the panel's size: the frame is %s", full)
	}

	ring := &incomingOverlay{app: r.a, n: ui.Notification{ID: "ring:1", Kind: "call", Title: "Zhang San"}, at: time.Now()}
	_ = r.c.onLoop(func() error { r.c.overlays = append(r.c.overlays, ring); return nil })
	if f := r.frame(); f.Fullscreen || f.Overlay == nil || f.Overlay.Kind != "incoming" || f.Title != "Video" {
		t.Errorf("a call ringing in over the video full screen: the frame is %s, want the call over the page, bars and all", framed(f))
	}
	_ = r.c.onLoop(func() error { r.c.overlays = nil; return nil })
	if got := framed(r.frame()); got != full {
		t.Errorf("the call gone: the frame is\n%s\nwant\n%s", got, full)
	}

	r.press(Named(KeyTab))
	until(t, r.c, "the Options menu", func() bool { return len(r.c.overlays) == 1 })
	if f := r.frame(); f.Fullscreen || f.Overlay == nil || f.Overlay.Kind != "menu" {
		t.Errorf("the Options menu over the video full screen: the frame is %s", framed(f))
	}
	r.press(Named(KeyEsc))
	until(t, r.c, "the menu closed", func() bool { return len(r.c.overlays) == 0 })
	if got := framed(r.frame()); got != full {
		t.Errorf("the menu closed: the frame is\n%s\nwant\n%s", got, full)
	}

	_ = r.c.onLoop(func() error { r.c.keylock = true; return nil })
	if f := r.frame(); f.Fullscreen {
		t.Errorf("the keypad locked: the frame is %s", framed(f))
	}
	_ = r.c.onLoop(func() error { r.c.keylock = false; return nil })
	if got := r.sizes(); len(got) != 0 {
		t.Errorf("the Shell asked for the view's sizes %q meanwhile", got)
	}
}

// A renderer that draws no page alone (the text renderer, an older
// phone-paint: no "fullscreen"), or a phone-webview that cannot make a view
// another size, leaves the page in the body: no size is asked and the
// frame is as before; Back still ends the full screen.
func TestWebFullscreenStaysInTheBodyWithoutTheWay(t *testing.T) {
	if !alone(t) {
		return
	}
	for _, tc := range []struct {
		what     string
		old      bool
		features []string
	}{
		{"a renderer without fullscreen", false, []string{"shm"}},
		{"a phone-webview without resize", true, []string{"shm", "fullscreen"}},
	} {
		t.Run(tc.what, func(t *testing.T) {
			r := webFullRig(t, tc.old, tc.features...)
			before := framed(r.frame())
			r.fullState(true)
			if got := r.sizes(); len(got) != 0 {
				t.Errorf("the Shell asked for the view's sizes %q", got)
			}
			if got := framed(r.frame()); got != before {
				t.Errorf("the video full screen: the frame is\n%s\nwant the one before\n%s", got, before)
			}
			r.press(Named(KeyEsc))
			r.sent("Back on the page full screen", `{"t":"back","view":1}`)
		})
	}
}
