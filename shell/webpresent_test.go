package shell

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

// presentRig is a web page in the Shell (webTapRig) with a renderer of
// features whose frames are kept, the page at its frame 1.
func presentRig(t *testing.T, features ...string) (*webTapRig, *sentLines) {
	t.Helper()
	r, w, _ := sideRig(t, features...)
	return r, w
}

// sideRig is presentRig with the renderer's end of the side channel.
func sideRig(t *testing.T, features ...string) (*webTapRig, *sentLines, *os.File) {
	t.Helper()
	r := newWebTapRig(t, features...)
	w := &sentLines{}
	side, renderer, err := sidePair()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { side.Close(); renderer.Close() })
	_ = r.c.onLoop(func() error {
		g := r.c.gui
		g.in, g.side, g.sent = w, side, map[string]string{}
		g.dev, _ = DeviceByID("bar-t9")
		r.c.renderer = &g.info
		r.wv.seq = 1
		return nil
	})
	return r, w, renderer
}

// pushed: whether Push sent the renderer a frame, and the frame's
// present marks as JSON.
func pushed(t *testing.T, r *webTapRig, w *sentLines) (bool, string) {
	t.Helper()
	n := w.count()
	if err := r.c.onLoop(func() error { return r.c.gui.Push() }); err != nil {
		t.Fatal(err)
	}
	if w.count() == n {
		return false, ""
	}
	p, _ := json.Marshal(w.last(t)["present"])
	return true, string(p)
}

// webNext is the next message the Shell sends the web process within
// wait ("" if none).
func webNext(web *net.UnixConn, wait time.Duration) string {
	buf := make([]byte, 1<<16)
	_ = web.SetReadDeadline(time.Now().Add(wait))
	n, err := web.Read(buf)
	if err != nil {
		return ""
	}
	return string(buf[:n])
}

// A frame names a web page's frame it shows for a renderer that says when
// it has (feature "presented"), once: the same frame of the page sent
// again names it no more, the page's next frame does. What the renderer
// says goes to the page's web process at once, the Shell's loop busy.
func TestAWebPagesFrameIsNamedForTheRendererToSayShown(t *testing.T) {
	r, w := presentRig(t, "shm", "presented")
	surface := "web:" + r.wv.key
	named := func(seq int) string { return `[{"seq":` + strconv.Itoa(seq) + `,"surface":"` + surface + `"}]` }
	if sent, p := pushed(t, r, w); !sent || p != named(1) {
		t.Fatalf("the page's frame 1 shown: frame sent %v, present %s, want %s", sent, p, named(1))
	}
	_ = r.c.onLoop(func() error { r.c.gui.last = nil; return nil })
	if sent, p := pushed(t, r, w); !sent || p != "null" {
		t.Errorf("the same frame sent again: frame sent %v, present %s, want none", sent, p)
	}
	_ = r.c.onLoop(func() error { r.wv.seq = 2; return nil })
	if sent, p := pushed(t, r, w); !sent || p != named(2) {
		t.Errorf("the page's frame 2 shown: frame sent %v, present %s, want %s", sent, p, named(2))
	}
	r.toWeb()

	block := make(chan struct{})
	r.c.Post(func() { <-block })
	if _, err := r.out.Write([]byte(`{"t":"presented","surface":"` + surface + `","seq":2}` + "\n")); err != nil {
		close(block)
		t.Fatal(err)
	}
	got := webNext(r.web, raceScale*2*time.Second)
	close(block)
	if want := `{"seq":2,"t":"presented","view":1}`; got != want {
		t.Errorf("the renderer showed the page's frame 2, the loop busy: the web process heard %q, want %q", got, want)
	}
	if _, err := r.out.Write([]byte(`{"t":"presented","surface":"web:other","seq":2}` + "\n")); err != nil {
		t.Fatal(err)
	}
	r.sent("a surface no frame named said shown")
}

// A renderer without the feature gets no marks, and what it says of a
// surface's frame goes nowhere.
func TestAWebPagesFrameIsNotNamedForARendererThatDoesNotSay(t *testing.T) {
	r, w := presentRig(t, "shm")
	if sent, p := pushed(t, r, w); !sent || p != "null" {
		t.Errorf("frame sent %v, present %s, want none", sent, p)
	}
	r.toWeb()
	if _, err := r.out.Write([]byte(`{"t":"presented","surface":"web:` + r.wv.key + `","seq":1}` + "\n")); err != nil {
		t.Fatal(err)
	}
	r.sent("said shown to a Shell that did not ask")
}

// A web process hears the panel's rate, the thermal cap's when lower, and
// whether the renderer says when it showed a frame (phone-webview's
// "panel"), as each changes after it opened the view: the page's frames go
// by them. A view it was never asked to open hears nothing.
func TestAWebViewIsToldThePanel(t *testing.T) {
	r, _ := presentRig(t, "shm", "presented")
	step := func(what string, change func(c *Core), want ...string) {
		t.Helper()
		_ = r.c.onLoop(func() error { change(r.c); return nil })
		r.drawn()
		r.sent(what, want...)
	}
	step("opened as the panel is", func(c *Core) { r.wv.hz, r.wv.presented, r.wv.handover = c.webPanel() })
	if r.wv.hz != 60 || !r.wv.presented || r.wv.handover {
		t.Fatalf("a renderer that says, the panel untold: told %d Hz, presented %v, handover %v; want 60 Hz, presented, no handover", r.wv.hz, r.wv.presented, r.wv.handover)
	}
	step("the panel at 120 Hz", func(c *Core) { c.display.st.Hz = 120 }, `{"handover":false,"hz":120,"presented":true,"t":"panel","view":1}`)
	step("hot", func(c *Core) { c.thermal.fps = 30 }, `{"handover":false,"hz":30,"presented":true,"t":"panel","view":1}`)
	step("cool", func(c *Core) { c.thermal.fps = 0 }, `{"handover":false,"hz":120,"presented":true,"t":"panel","view":1}`)
	step("a renderer that does not say", func(c *Core) { c.gui.info.Features = []string{"shm"} }, `{"handover":false,"hz":120,"presented":false,"t":"panel","view":1}`)
	step("no renderer, as said", func(c *Core) { c.renderer = nil })
	step("a view never opened, the panel at 90 Hz", func(c *Core) { r.wv.hz, c.display.st.Hz = 0, 90 })
}

// While the screen is dark (off, or the panel off at the face in a call)
// every web view is hidden. No frame is made then, so reconcileWeb did not
// hide them, and phone-paint says a page's frames shown at once with the
// panel off: a page that animates drew at the panel's rate for nobody. A
// frame made while dark (a screenshot's) shows none; the first frame
// after the screen lights shows those it shows, and only those.
func TestAWebViewIsHiddenWhileTheScreenIsDark(t *testing.T) {
	r, _ := presentRig(t, "shm", "presented")
	const hidden, shown = `{"t":"show","view":1,"visible":false}`, `{"t":"show","view":1,"visible":true}`
	step := func(what string, act func(c *Core), want ...string) {
		t.Helper()
		_ = r.c.onLoop(func() error { act(r.c); return nil })
		var got []string
		for m := webNext(r.web, 100*time.Millisecond); m != ""; m = webNext(r.web, 100*time.Millisecond) {
			got = append(got, m)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: the Shell sent the web process %q, want %q", what, got, want)
		}
	}
	push := func(c *Core) {
		c.Render()
		if err := c.gui.Push(); err != nil {
			t.Error(err)
		}
	}
	list := newView(ui.Screen{ID: "list", Title: "List"})
	step("the page on screen", push)
	step("the screen off", func(c *Core) { c.screenOff("test") }, hidden)
	step("a frame due while it is off", push)
	step("a screenshot while it is off", func(c *Core) { c.Render(); c.Frame(c.gui.dev) })
	step("the screen on", func(c *Core) { c.Wake("test"); push(c) }, shown)
	step("at the face in a call", func(c *Core) {
		c.screen.proxOn, c.callTouch.prox = true, proxNear
		c.followFace()
		push(c)
	}, hidden)
	step("away from the face", func(c *Core) { c.callTouch.prox = proxFar; c.followFace(); push(c) }, shown)
	step("off, the app opening another screen over the page meanwhile", func(c *Core) {
		c.screen.proxOn, c.callTouch.prox = false, proxUnknown
		c.screenOff("test")
		r.a.stack = append(r.a.stack, list)
	}, hidden)
	step("on, the other screen in front", func(c *Core) { c.Wake("test"); push(c) })
	step("back on the page", func(c *Core) { r.a.stack = r.a.stack[:len(r.a.stack)-1]; push(c) }, shown)
}

// webPaint is a Shell past its boot drawn by phone-paint, showing a 64x48
// web page the test plays as phone-webview would: the page's surface,
// its web view and its process's end of the control channel.
type webPaint struct {
	c    *Core
	g    *GUI
	wv   *webView
	surf *media.Surface
	web  *net.UnixConn
}

// newWebPaint starts phone-paint with args, the page at its frame 1.
func newWebPaint(t *testing.T, args ...string) *webPaint {
	t.Helper()
	paint := prebuilt.Paint(t)
	dev, _ := DeviceByID("bar-t9")
	apps := t.TempDir()
	_ = os.MkdirAll(filepath.Join(apps, "a"), 0o755)
	_ = os.WriteFile(filepath.Join(apps, "a", "manifest.json"), []byte(`{"id": "com.test.a", "name": "A", "exec": "true"}`), 0o644)
	run, err := os.MkdirTemp("", "webpaint-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, RunDir: run, StateDir: t.TempDir(), Log: testLog(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	g, err := StartGUI(c, paint, dev, args...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	c.booted = time.Now().Add(-bootDuration)
	if !g.info.Has("presented") || !g.info.Has("shm") {
		t.Fatalf("phone-paint's features %v: want presented and shm", g.info.Features)
	}
	surf, err := media.NewSurface(64, 48)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(surf.Close)
	shell, web := webPair(t)
	a := c.appByID("com.test.a")
	a.running, a.ready = true, true
	page := ui.Screen{ID: "page", Title: "Page", Body: []ui.Node{{Kind: ui.KindWeb, ID: "web", Src: "https://example.com/"}}}
	v := newView(page)
	a.stack = []*View{v}
	c.fg = a
	p := &webProc{app: a, cmd: &exec.Cmd{}, ctl: shell}
	c.webprocs[a.M.ID] = p
	wv := &webView{proc: p, id: 1, key: webKey(a, v, &v.S.Body[0]), src: page.Body[0].Src, url: page.Body[0].Src, visible: true, file: surf.File(), frames: 1}
	wv.w, wv.h, wv.scale = 64, 48, 1
	wv.hz, wv.presented, wv.handover = c.webPanel()
	c.webviews[wv.key] = wv
	w := &webPaint{c, g, wv, surf, web}
	w.draw(1)
	return w
}

// draw writes the page's frame seq, of a colour of its own, as
// phone-webview does, and tells the Shell.
func (w *webPaint) draw(seq uint32) {
	f := media.NewFrame(64, 48)
	for i := range f.Pix {
		f.Pix[i] = byte(seq*37 + uint32(i%3)*85)
	}
	f.Seq = seq
	w.surf.Publish(f)
	w.wv.seq = seq
}

// push sends phone-paint the frame showing the page as it is.
func (w *webPaint) push(t *testing.T) {
	t.Helper()
	w.c.Render()
	if err := w.g.Push(); err != nil {
		t.Fatal(err)
	}
}

// End to end with phone-paint (headless: a frame is on the panel once
// drawn): the web process hears that the page's frame the frame named was
// shown, and so with the page's next frame.
func TestAWebPagesFrameShownByPhonePaintIsToldItsPage(t *testing.T) {
	w := newWebPaint(t, "--headless")
	if !w.wv.presented {
		t.Fatal("a view opened with phone-paint drawing: told the renderer does not say what it showed")
	}
	heard := func(what string, want ...string) {
		t.Helper()
		w.push(t)
		var got []string
		for len(got) < len(want) {
			m := webNext(w.web, raceScale*10*time.Second)
			if m == "" {
				break
			}
			got = append(got, m)
		}
		if m := webNext(w.web, 200*time.Millisecond); m != "" {
			got = append(got, m)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: the web process heard %q, want %q", what, got, want)
		}
	}
	heard("the page's frame 1", `{"seq":1,"t":"presented","view":1}`)
	w.draw(2)
	heard("the page's frame 2", `{"seq":2,"t":"presented","view":1}`)
}

// Through phone-paint showing its frames on a 60 Hz panel whose page flips
// complete at its vertical blanks (PHONE_PAINT_HEADLESS=vblank), a page
// that draws its next frame once the last was said shown goes as the panel
// flips: each frame is said shown at a flip, a period or more after the
// one before, never faster.
func TestAWebPagesFramesGoByPhonePaintsFlips(t *testing.T) {
	t.Setenv("PHONE_PAINT_HEADLESS", "vblank")
	w := newWebPaint(t)
	var said []time.Time
	for seq := uint32(1); seq <= 40; seq++ {
		if seq > 1 {
			w.draw(seq)
		}
		w.push(t)
		want := `{"seq":` + strconv.Itoa(int(seq)) + `,"t":"presented","view":1}`
		for m := ""; m != want; {
			if m = webNext(w.web, raceScale*5*time.Second); m == "" {
				t.Fatalf("the page's frame %d was never said shown", seq)
			}
			if strings.Contains(m, `"t":"presented"`) && m != want {
				t.Fatalf("the web process heard %s, want %s", m, want)
			}
		}
		said = append(said, time.Now())
	}
	// The first frame may go up without a flip (the panel's first mode set).
	for i := 2; i < len(said); i++ {
		if gap := said[i].Sub(said[i-1]); gap < 12*time.Millisecond {
			t.Errorf("the page's frames %d and %d said shown %v apart, faster than the panel flips (16.7 ms)", i, i+1, gap)
		}
	}
	rate := float64(len(said)-2) / said[len(said)-1].Sub(said[1]).Seconds()
	t.Logf("the page's frames said shown %.1f a second on the 60 Hz panel", rate)
	if rate > 61 {
		t.Errorf("the page's frames said shown %.1f a second, faster than the 60 Hz panel", rate)
	}
}
