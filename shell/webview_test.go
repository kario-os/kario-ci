package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/ui"
)

// webPage puts an app showing one web node (screen "page", node "web") in
// front.
func webPage(c *Core, src string) *App {
	a := &App{M: &Manifest{ID: "com.test.web", Name: "Web"}, running: true, ready: true, out: make(chan outbound, 64)}
	a.stack = []*View{newView(ui.Screen{ID: "page", Title: "Web", Body: []ui.Node{{Kind: ui.KindWeb, ID: "web", Src: src}}})}
	c.apps = append(c.apps, a)
	c.fg = a
	return a
}

// webWaiting is what the frame's web node shows while it has no page.
func webWaiting(f *Frame) (string, error) {
	for _, n := range f.Body {
		if n.Kind == ui.KindMedia && n.Fill {
			return n.Waiting, nil
		}
	}
	return "", fmt.Errorf("no web node in %+v", f.Body)
}

// webEvents are the "web" events the app has been sent.
func webEvents(a *App) ([]ui.WebState, error) {
	var got []ui.WebState
	for len(a.out) > 0 {
		o := <-a.out
		if o.m.T != ui.MsgEvent || o.m.Event != ui.EventWeb {
			continue
		}
		var s ui.WebState
		if err := json.Unmarshal([]byte(o.m.Value), &s); err != nil {
			return got, err
		}
		got = append(got, s)
	}
	return got, nil
}

// An image without the web view (the 6T's: 39 §14.29): the page says why
// instead of "Opening the web page…" for ever, its app is told once per
// page, the cause is logged once and the start is not tried at every frame.
func TestWebViewMissingSaysWhy(t *testing.T) {
	t.Setenv("PHONE_WEBVIEW", "")
	c := loopCore(t, t.TempDir())
	dev, _ := DeviceByID("bar-t9")
	if err := c.onLoop(func() error {
		var logged bytes.Buffer
		c.log = log.New(&logged, "", 0)
		a := webPage(c, "https://bing.com")
		why := tr.T("This phone's system has no web view: web pages cannot open")
		for i := range 5 {
			got, err := webWaiting(c.Frame(dev))
			if err != nil {
				return err
			}
			if i > 0 && got != why {
				return fmt.Errorf("frame %d: the page shows %q, want %q", i, got, why)
			}
		}
		ev, err := webEvents(a)
		if err != nil {
			return err
		}
		if len(ev) != 1 || ev[0] != (ui.WebState{Screen: "page", Node: "web", URL: "https://bing.com", Error: why}) {
			return fmt.Errorf("web events %+v, want one with the reason", ev)
		}
		if n := strings.Count(logged.String(), "not started"); n != 1 || !strings.Contains(logged.String(), errNoWebView.Error()) {
			return fmt.Errorf("logged %d times:\n%s", n, logged.String())
		}
		a.top().S.Body[0].Src = "https://example.com"
		c.Frame(dev)
		if ev, err = webEvents(a); err != nil {
			return err
		}
		if len(ev) != 1 || ev[0].URL != "https://example.com" || ev[0].Error != why {
			return fmt.Errorf("another page: web events %+v", ev)
		}
		a.stack = append(a.stack, newView(ui.Screen{ID: "other", Title: "Other"}))
		c.Frame(dev)
		a.stack = a.stack[:1]
		c.Frame(dev)
		if ev, err = webEvents(a); err != nil {
			return err
		}
		if len(ev) != 1 || ev[0].Error != why {
			return fmt.Errorf("the page shown again: web events %+v", ev)
		}
		c.webFailed[a.M.ID].at = c.webFailed[a.M.ID].at.Add(-webRetry)
		c.Frame(dev)
		if n := strings.Count(logged.String(), "not started"); n != 2 {
			return fmt.Errorf("a minute on, the start was tried %d times, want 2:\n%s", n, logged.String())
		}
		if _, err := webEvents(a); err != nil {
			return err
		}
		if err := c.webControl(a, ui.WebControlArgs{Screen: "page", Node: "web", Op: ui.WebZoom, Value: 2}); err == nil || err.Error() != why {
			return fmt.Errorf("zoom: %v, want the reason", err)
		}
		if err := c.webControl(a, ui.WebControlArgs{Screen: "page", Node: "web", Op: ui.WebReload}); err != nil {
			return fmt.Errorf("reload: %v", err)
		}
		c.Frame(dev)
		if n := strings.Count(logged.String(), "not started"); n != 3 {
			return fmt.Errorf("reload tried the start %d times, want 3:\n%s", n, logged.String())
		}
		if ev, err = webEvents(a); err != nil {
			return err
		}
		if len(ev) != 1 || ev[0].Error != why {
			return fmt.Errorf("after reload: web events %+v", ev)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A web view that does not start says why too.
func TestWebViewStartFailureSaysWhy(t *testing.T) {
	t.Setenv("PHONE_WEBVIEW", "/nonexistent/phone-webview")
	c := loopCore(t, t.TempDir())
	if c.Sandboxed() {
		t.Skip("PHONE_WEBVIEW is not taken by a sandboxed Shell")
	}
	dev, _ := DeviceByID("bar-t9")
	if err := c.onLoop(func() error {
		a := webPage(c, "https://bing.com")
		c.Frame(dev)
		got, err := webWaiting(c.Frame(dev))
		if err != nil {
			return err
		}
		if prefix := tr.T("The web view could not start: %s", ""); !strings.HasPrefix(got, prefix) || got == prefix {
			return fmt.Errorf("the page shows %q", got)
		}
		ev, err := webEvents(a)
		if err != nil {
			return err
		}
		if len(ev) != 1 || ev[0].Error != got {
			return fmt.Errorf("web events %+v", ev)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A page that did not load (phone-webview's error page) is an error in the
// app's web event, and the next page that loads clears it.
func TestWebStateError(t *testing.T) {
	c := loopCore(t, t.TempDir())
	if err := c.onLoop(func() error {
		a := webPage(c, "https://bing.com")
		p := &webProc{app: a}
		c.webviews[a.M.ID+"/page/web"] = &webView{proc: p, id: 1, key: a.M.ID + "/page/web", src: "https://bing.com", loading: true}
		defer delete(c.webviews, a.M.ID+"/page/web")
		c.webMessage(p, webMsg{T: "state", View: 1, URL: "https://bing.com/", Title: "bing.com", Error: "No network"}, nil)
		c.webMessage(p, webMsg{T: "state", View: 1, URL: "https://bing.com/", Title: "Bing"}, nil)
		ev, err := webEvents(a)
		if err != nil {
			return err
		}
		if len(ev) != 2 || ev[0].Error != "No network" || ev[0].Loading || ev[1].Error != "" || ev[1].Title != "Bing" {
			return fmt.Errorf("web events %+v", ev)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A page whose web process ended says why in place of its last frame (of
// the dead page), and shows frames again once phone-webview has a new one.
func TestWebCrashShowsWhy(t *testing.T) {
	c := loopCore(t, t.TempDir())
	dev, _ := DeviceByID("bar-t9")
	s, err := media.NewSurface(8, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	f := media.NewFrame(8, 8)
	f.Seq = 1
	s.Publish(f)
	const why = "This page crashed: Reloading it…"
	var events []ui.WebState
	err = c.onLoop(func() error {
		a := webPage(c, "https://bing.com")
		key := a.M.ID + "/page/web"
		p := &webProc{app: a}
		c.webviews[key] = &webView{proc: p, id: 1, key: key, src: "https://bing.com", file: s.File(), w: 8, h: 8, visible: true}
		defer delete(c.webviews, key)
		send := func(raw string) error {
			var m webMsg
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				return err
			}
			c.webMessage(p, m, nil)
			return nil
		}
		node := func() FrameNode {
			for _, n := range c.Frame(dev).Body {
				if n.Kind == ui.KindMedia && n.Fill {
					return n
				}
			}
			return FrameNode{Waiting: "(no web node)"}
		}
		if err := errors.Join(send(`{"t":"frame","view":1,"seq":1}`),
			send(`{"t":"state","view":1,"url":"https://www.bing.com/","title":"Bing"}`)); err != nil {
			return err
		}
		if n := node(); n.Image == nil {
			return fmt.Errorf("a drawn page shows no frame: %+v", n)
		}
		if err := send(`{"t":"state","view":1,"url":"https://www.bing.com/","title":"Bing","loading":true,"error":"` + why + `","crashed":true}`); err != nil {
			return err
		}
		if n := node(); n.Image != nil || n.Waiting != why {
			return fmt.Errorf("after the crash the page shows a frame %v, %q; want %q", n.Image != nil, n.Waiting, why)
		}
		if ok, reason := c.WebPainted(); ok || !strings.Contains(reason, why) {
			return fmt.Errorf("WebPainted after the crash: %v %q", ok, reason)
		}
		for len(a.out) > 0 {
			if o := <-a.out; o.m.T == ui.MsgEvent && o.m.Event == ui.EventWeb {
				var st ui.WebState
				_ = json.Unmarshal([]byte(o.m.Value), &st)
				events = append(events, st)
			}
		}
		if err := errors.Join(send(`{"t":"frame","view":1,"seq":2}`),
			send(`{"t":"state","view":1,"url":"https://www.bing.com/","title":"Bing","loading":true}`)); err != nil {
			return err
		}
		if n := node(); n.Image == nil {
			return fmt.Errorf("the reloaded page shows no frame: %+v", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 || events[len(events)-1].Error != why {
		t.Fatalf("the app's web events %+v, want the last with error %q", events, why)
	}
}

// A view that never drew (refused, or silent) is opened again on reload;
// one showing a page or phone-webview's error page reloads in place.
func TestWebViewReloadReopens(t *testing.T) {
	c := loopCore(t, t.TempDir())
	srv, cli, err := sidePair()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	defer cli.Close()
	err = c.onLoop(func() error {
		a := webPage(c, "https://bing.com")
		p := &webProc{app: a, ctl: srv}
		key := a.M.ID + "/page/web"
		defer delete(c.webviews, key)
		reload := func() error {
			return c.webControl(a, ui.WebControlArgs{Screen: "page", Node: "web", Op: ui.WebReload})
		}
		refused := &webView{proc: p, id: 1, key: key, src: "https://bing.com", loading: true, visible: true}
		c.webviews[key] = refused
		c.webMessage(p, webMsg{T: "refused", View: 1}, nil)
		if refused.err == "" {
			return errors.New("a refused view has no error")
		}
		if err := reload(); err != nil {
			return err
		}
		if c.webviews[key] != nil {
			return errors.New("reload kept the refused view")
		}
		drawn := &webView{proc: p, id: 2, key: key, src: "https://bing.com", frames: 3, err: "an error page"}
		c.webviews[key] = drawn
		if err := reload(); err != nil {
			return err
		}
		if c.webviews[key] != drawn {
			return errors.New("reload dropped a view showing phone-webview's error page")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A view phone-webview never answers for is logged with the end of its
// log, and the page says so instead of "Opening the web page…".
func TestWebViewSilentSaysWhy(t *testing.T) {
	c := loopCore(t, t.TempDir())
	dev, _ := DeviceByID("bar-t9")
	if err := c.onLoop(func() error {
		var logged bytes.Buffer
		c.log = log.New(&logged, "", 0)
		if err := os.WriteFile(c.webLog(), []byte("== start\nphone-webview: bad view 1 (1026x1892 at 4.50)\n"), 0o600); err != nil {
			return err
		}
		a := webPage(c, "https://bing.com")
		p := &webProc{app: a}
		key := a.M.ID + "/page/web"
		wv := &webView{proc: p, id: 1, key: key, src: "https://bing.com", loading: true, visible: true}
		c.webviews[key] = wv
		defer delete(c.webviews, key)
		c.webSilentCheck(wv)
		why := tr.T("The web view did not answer in %d seconds: its log is %s", 20, c.webLog())
		got, err := webWaiting(c.Frame(dev))
		if err != nil {
			return err
		}
		if got != why {
			return fmt.Errorf("the page shows %q, want %q", got, why)
		}
		ev, err := webEvents(a)
		if err != nil {
			return err
		}
		if len(ev) != 1 || ev[0].Error != why {
			return fmt.Errorf("web events %+v", ev)
		}
		if !strings.Contains(logged.String(), "no answer from phone-webview in 20s") || !strings.Contains(logged.String(), "== start | phone-webview: bad view 1") {
			return fmt.Errorf("logged:\n%s", logged.String())
		}
		answered := &webView{proc: p, id: 2, key: key, answered: true}
		c.webviews[key] = answered
		logged.Reset()
		c.webSilentCheck(answered)
		if logged.Len() != 0 || answered.err != "" {
			return fmt.Errorf("a view that answered: %q, logged %q", answered.err, logged.String())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A page's origin is what grants are kept under and what system dialogs
// name, so only http(s) pages with a host get one; anything else is refused.
func TestWebOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://mp.weixin.qq.com/s/abc?x=1": tr.T("Web page %s", "mp.weixin.qq.com"),
		"http://127.0.0.1:8080/article":      tr.T("Web page %s", "127.0.0.1:8080"),
		"javascript:alert(1)":                "",
		"file:///etc/passwd":                 "",
		"data:text/html,hi":                  "",
		"about:blank":                        "",
		"https:///nohost":                    "",
		"":                                   "",
	} {
		if got := webOrigin(raw); got != want {
			t.Errorf("webOrigin(%q) = %q, want %q", raw, got, want)
		}
	}
}

// Pages get a short allowlist; signing keys, scanning, the camera, photos and
// files stay with apps.
// The system screen in front is redrawn twice a second; a page's prompt
// there keeps its text and stays up, while the task list follows the apps.
func TestPromptSurvivesRefresh(t *testing.T) {
	c := &Core{sys: &App{system: true}}
	prompt := newView(ui.Screen{ID: "sys.prompt", Title: tr.T("The page asks"), Body: []ui.Node{{Kind: ui.KindInput, ID: "text"}}})
	prompt.inputs["text"] = "keyboard phone"
	c.sys.stack = []*View{prompt}
	c.refreshSystemTop()
	if top := c.sys.top(); top.S.ID != "sys.prompt" || top.inputs["text"] != "keyboard phone" {
		t.Fatalf("after a refresh the prompt became %s %q", top.S.ID, top.inputs["text"])
	}
	tasks := newView(ui.Screen{ID: "sys.tasks", Title: "old"})
	c.sys.stack = []*View{tasks}
	c.refreshSystemTop()
	if tasks.S.Title != tr.T("Switch apps") {
		t.Fatalf("the task list was not redrawn: %q", tasks.S.Title)
	}
}

// F3 again, the task list still the system screen under the app switched
// to from it: the apps in their order now, at once. F3, Down, Down, OK
// pressed together landed on a row of the old order, which the refresh
// above replaced only up to half a second later.
func TestTaskListReopenedFollowsTheApps(t *testing.T) {
	app := func(id string) *App { return &App{M: &Manifest{ID: id, Name: id}} }
	a, b, d := app("a"), app("b"), app("d")
	c := &Core{sys: &App{system: true}}
	c.mru = []*App{a, b, d}
	c.openSystem("sys.tasks")
	c.mru = []*App{d, a, b}
	c.openSystem("sys.tasks")
	if len(c.sys.stack) != 1 {
		t.Fatalf("%d system screens, want the one task list", len(c.sys.stack))
	}
	var got []string
	for _, n := range c.sys.top().S.Body {
		got = append(got, n.ID)
	}
	if want := []string{"app:d", "app:a", "app:b"}; !slices.Equal(got, want) {
		t.Fatalf("the task list shows %v, want %v", got, want)
	}
}

// A web process's group has the foreground CPU weight only while its app's
// page is on screen in front, and is frozen while it has no page at all
// (closed, its process kept webIdle for a return) until a page opens in it
// again. It kept the weight it starts with and ran on: a closed page's
// WebKit went on working for the 30 s, outweighing the Shell's group (the
// renderer, and in the emulator's selftest the services under the Shell),
// and a chat reply sent just after a page closed took 34 s
// (40-testing.md §15.4).
func TestWebPageOffScreenYieldsTheCPU(t *testing.T) {
	base := t.TempDir()
	c := &Core{log: log.New(io.Discard, "", 0), cg: &cgroups{base: base, feat: cgFeatures{Freezer: true, CPU: true}}, ev: make(chan func(), 16),
		webprocs: map[string]*webProc{}, webviews: map[string]*webView{}}
	a := webPage(c, "https://example.com/")
	group := filepath.Join(base, "app."+webGroup(a))
	if err := os.MkdirAll(group, 0o755); err != nil {
		t.Fatal(err)
	}
	for file, v := range map[string]string{"cpu.weight": strconv.Itoa(cpuFG), "cgroup.freeze": "0"} {
		if err := os.WriteFile(filepath.Join(group, file), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	shell, web := webPair(t)
	go func() { _, _ = io.Copy(io.Discard, web) }()
	p := &webProc{app: a, cmd: &exec.Cmd{}, ctl: shell}
	c.webprocs[a.M.ID] = p
	page := a.top()
	key := webKey(a, page, &page.S.Body[0])
	c.webviews[key] = &webView{proc: p, id: 1, key: key, src: "https://example.com/", visible: true}
	list := newView(ui.Screen{ID: "list", Title: "List"})
	frame := func(what string, shown bool, weight int, frozen string) {
		t.Helper()
		c.wantWeb = map[string]webWant{}
		if shown {
			c.wantWeb[key] = webWant{a, "https://example.com/"}
		}
		c.reconcileWeb()
		if got := cgRead(filepath.Join(group, "cpu.weight")); got != strconv.Itoa(weight) {
			t.Errorf("%s: cpu.weight %s, want %d", what, got, weight)
		}
		if got := cgRead(filepath.Join(group, "cgroup.freeze")); got != frozen {
			t.Errorf("%s: cgroup.freeze %s, want %s", what, got, frozen)
		}
	}
	frame("the page in front", true, cpuFG, "0")
	a.stack = append(a.stack, list)
	frame("another screen of the app over the page", false, cpuBG, "0")
	a.stack = a.stack[:1]
	frame("back on the page", true, cpuFG, "0")
	c.fg = nil
	frame("the app behind", false, cpuBG, "0")
	c.fg = a
	frame("in front again", true, cpuFG, "0")
	a.stack = []*View{list}
	frame("the page closed, its process kept for a return", false, cpuBG, "1")
	if c.webprocs[a.M.ID] != p || len(c.webviews) != 0 {
		t.Fatalf("after the page closed: process %p (want %p kept), %d views", c.webprocs[a.M.ID], p, len(c.webviews))
	}
	c.freezeWeb(a, false)
	if got := cgRead(filepath.Join(group, "cgroup.freeze")); got != "1" {
		t.Errorf("the app thawed: its web process without a page thawed too (cgroup.freeze %s)", got)
	}
	a.stack = []*View{page}
	frame("a page again within the keep, in the same process", true, cpuFG, "0")
	if c.webprocs[a.M.ID] != p || len(c.webviews) != 1 {
		t.Fatalf("the page again: process %p (want %p), %d views", c.webprocs[a.M.ID], p, len(c.webviews))
	}
	stat := func(us int) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(group, "cpu.stat"), []byte(fmt.Sprintf("usage_usec %d\nuser_usec 0\n", us)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stat(4_000_000)
	a.stack = []*View{list}
	frame("the page closed again", false, cpuBG, "1")
	var logged syncBuffer
	c.log = log.New(&logged, "", 0)
	stat(4_250_000)
	c.clockSkew += webIdle
	c.reconcileWeb()
	if c.webprocs[a.M.ID] != nil {
		t.Fatalf("the web process is kept after %v without a page", webIdle)
	}
	if want := "web process for com.test.web: 30s without a page, 250ms of CPU in them"; !strings.Contains(logged.String(), want) {
		t.Errorf("the log says\n%s\nwant %q", logged.String(), want)
	}
}

func TestWebCaps(t *testing.T) {
	for _, c := range []string{ui.CapKeySign, ui.CapScanQR, ui.CapCameraCapture, ui.CapMediaList, ui.CapFilePick, ui.CapSettingsSet} {
		if webCaps[c] {
			t.Errorf("%s is open to web pages", c)
		}
	}
	for _, c := range []string{ui.CapShareOpen, ui.CapClipboardSet, ui.CapLocationGet, ui.CapAuthConfirm} {
		if !webCaps[c] {
			t.Errorf("%s is not open to web pages", c)
		}
	}
}

// A blank page (black before WebKit paints, or all white) is not painted.
func TestVaried(t *testing.T) {
	black, white := make([]byte, 30), make([]byte, 30)
	for i := range white {
		white[i] = 0xff
	}
	page := append([]byte(nil), white...)
	page[16] = 0x40
	if varied(black) || varied(white) || !varied(page) {
		t.Fatalf("varied: black %v, white %v, page %v", varied(black), varied(white), varied(page))
	}
}
